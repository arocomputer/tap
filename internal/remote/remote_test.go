package remote

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arocomputer/tap/v2/internal/api"
	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/registry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hostFixture struct {
	*httptest.Server
	path, print string
	codes       *codes
	// inner is the host's handler, and front what answers: the same unless a test changes it.
	inner http.Handler
	front atomic.Pointer[http.HandlerFunc]
}

func (h *hostFixture) answer(f http.HandlerFunc) { h.front.Store(&f) }

func newHost(t *testing.T) *hostFixture {
	t.Helper()
	h := &hostFixture{path: filepath.Join(t.TempDir(), "servers.json")}
	cert, err := identity(h.path, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h.print, h.codes = fingerprint(cert.Certificate[0]), newCodes(h.path)
	e := registry.New(h.path, "test", nil)
	ctx, cancel := context.WithCancel(context.Background())
	h.inner = Handler(ctx, h.path, "test", e, h.codes, h.print)
	h.answer(h.inner.ServeHTTP)
	h.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*h.front.Load())(w, r) }))
	h.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	h.StartTLS()
	t.Cleanup(func() { cancel(); h.CloseClientConnections(); h.Close(); e.Close() })
	return h
}

// device pairs a new config with the host and gives its client.
func (h *hostFixture) device(t *testing.T, role string) *Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "device.json")
	seen, err := Inspect(context.Background(), h.URL)
	if err != nil || seen.Fingerprint != h.print {
		t.Fatalf("%+v, %v", seen, err)
	}
	if err = Pair(context.Background(), path, "home", h.URL, seen.Fingerprint, h.codes.byRole[role], "laptop", role); err != nil {
		t.Fatal(err)
	}
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func failure(err error) string {
	var f *registry.Failure
	if errors.As(err, &f) {
		return f.Code + " " + f.Message
	}
	return ""
}

// peer is an MCP server with one tool, behind OAuth when token is set.
func peer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	tools := mcp.NewServer(&mcp.Implementation{Name: "peer", Version: "1"}, nil)
	mcp.AddTool(tools, &mcp.Tool{Name: "whoami"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "me"}}}, nil, nil
	})
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, nil)
	mux := http.NewServeMux()
	s := httptest.NewServer(mux)
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	reply := func(value any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(value)
		}
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.URL+`/.well-known/oauth-protected-resource"`)
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		stream.ServeHTTP(w, r)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", reply(map[string]any{"resource": s.URL + "/mcp", "authorization_servers": []string{s.URL}}))
	mux.HandleFunc("/.well-known/oauth-authorization-server", reply(map[string]any{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token",
		"registration_endpoint": s.URL + "/register", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}}))
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		reply(map[string]string{"client_id": "test-client"})(w, r)
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=test-code&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("/token", reply(map[string]any{"access_token": token, "token_type": "Bearer", "refresh_token": "refresh", "expires_in": 3600}))
	return s
}

func add(t *testing.T, c *Client, name, address string) error {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"url": address})
	_, err := c.Edit(context.Background(), Edit{Name: name, Definition: b})
	return err
}

// TestPairing pins what a code buys: one device, with its role, until it is revoked.
func TestPairing(t *testing.T) {
	h := newHost(t)
	code := h.codes.byRole[Execution]
	path := filepath.Join(t.TempDir(), "device.json")
	pair := func(code, name, print string) error {
		return Pair(context.Background(), path, "home", h.URL, print, code, name, Execution)
	}
	if pair("wrong", "laptop", h.print) == nil || pair(code, "", h.print) == nil {
		t.Fatal("a wrong code or an empty name was accepted")
	}
	if err := pair(code, "laptop", strings.Repeat("ab", 32)); !errors.Is(err, api.ErrIdentity) {
		t.Fatalf("another certificate: %v", err)
	}
	// None of that spent the code.
	worker := h.device(t, Execution)
	if pair(code, "second", h.print) == nil {
		t.Fatal("a code was used twice")
	}
	if err := worker.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := add(t, worker, "docs", "https://example.invalid"); !strings.HasPrefix(failure(err), "refused this device may use") {
		t.Fatalf("an execution device edited: %v", err)
	}
	devices, err := Devices(h.path)
	if err != nil || len(devices) != 1 || devices[0].Name != "laptop" || devices[0].Role != Execution {
		t.Fatalf("%+v, %v", devices, err)
	}
	if revoked, err := Revoke(h.path, devices[0].ID); err != nil || !revoked {
		t.Fatal(revoked, err)
	}
	if err := worker.Check(context.Background()); !strings.Contains(failure(err), "does not know this device") {
		t.Fatalf("a revoked device was answered: %v", err)
	}
}

// TestUseAndEdit pins that a device finds and calls what an admin just added, and is told that
// a server fails but not why, which could name things on the host.
func TestUseAndEdit(t *testing.T) {
	h := newHost(t)
	admin, worker := h.device(t, Admin), h.device(t, Execution)
	if err := add(t, admin, "people", peer(t, "").URL+"/mcp"); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"command": []string{"/secret/place/server"}})
	if _, err := admin.Edit(context.Background(), Edit{Name: "broken", Definition: b}); err != nil {
		t.Fatal(err)
	}
	found, err := worker.Search(context.Background(), registry.SearchRequest{Query: "whoami"})
	if err != nil || len(found.Tools) != 1 || found.Tools[0].ID != "people.whoami" {
		t.Fatalf("%+v, %v", found, err)
	}
	if len(found.Unavailable) != 1 || strings.Contains(found.Unavailable[0].Error, "secret") {
		t.Fatalf("%+v", found.Unavailable)
	}
	result, err := worker.Call(context.Background(), registry.CallRequest{Tool: "people.whoami"})
	if err != nil || result.Content[0].(*mcp.TextContent).Text != "me" {
		t.Fatalf("%+v, %v", result, err)
	}
	if _, err = worker.Call(context.Background(), registry.CallRequest{Tool: "broken.x"}); !strings.HasPrefix(failure(err), "server_unavailable") || strings.Contains(failure(err), "secret") {
		t.Fatalf("%v", err)
	}
	if existed, err := admin.Edit(context.Background(), Edit{Name: "people", Remove: true}); err != nil || !existed {
		t.Fatal(existed, err)
	}
	if _, err = worker.Call(context.Background(), registry.CallRequest{Tool: "people.whoami"}); !strings.HasPrefix(failure(err), "unknown_server") {
		t.Fatalf("a removed server was called: %v", err)
	}
}

// TestSignIn pins that the browser stays on the device and the sign-in on the host.
func TestSignIn(t *testing.T) {
	h := newHost(t)
	admin := h.device(t, Admin)
	address := peer(t, "signed-in").URL + "/mcp"
	if err := add(t, admin, "people", address); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rows, err := admin.List(ctx, registry.ListRequest{Refresh: true})
	if err != nil || rows[0].Error != `needs you to sign in: run "tap auth people"` {
		t.Fatalf("%+v, %v", rows, err)
	}
	result, err := admin.SignIn(ctx, "people", "", "", 0, func(page string) error {
		resp, err := http.Get(page)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}, io.Discard)
	if err != nil || !result.SignedIn || result.Tools != 1 || !auth.Has(h.path, "people", address) {
		t.Fatalf("%+v, %v", result, err)
	}
	if _, err = admin.Call(ctx, registry.CallRequest{Tool: "people.whoami"}); err != nil {
		t.Fatal(err)
	}
	if had, err := admin.SignOut(ctx, "people"); err != nil || !had {
		t.Fatal(had, err)
	}
	if _, err = admin.Call(ctx, registry.CallRequest{Tool: "people.whoami"}); err == nil {
		t.Fatal("a call was made after signing out")
	}
}

// TestLostConnections pins what a device does when the host goes away under it: a session that
// is gone is opened again, and a call that may have been made is not repeated.
func TestLostConnections(t *testing.T) {
	h := newHost(t)
	worker := h.device(t, Execution)
	ask := func() error { return worker.Check(context.Background()) }
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	h.CloseClientConnections()
	if err := ask(); err != nil {
		t.Fatalf("after losing its connections: %v", err)
	}
	var calls atomic.Int32
	h.answer(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/call" {
			calls.Add(1)
			panic(http.ErrAbortHandler)
		}
		h.inner.ServeHTTP(w, r)
	})
	if _, err := worker.Call(context.Background(), registry.CallRequest{Tool: "a.b"}); !strings.HasPrefix(failure(err), "call_outcome_unknown") || calls.Load() != 1 {
		t.Fatalf("%v after %d calls", err, calls.Load())
	}
}

// TestDeviceSendsNothingElsewhere pins that a redirect does not take a device's token anywhere,
// and that a browser gets no answer.
func TestDeviceSendsNothingElsewhere(t *testing.T) {
	h := newHost(t)
	worker := h.device(t, Execution)
	req, _ := http.NewRequest(http.MethodGet, h.URL+"/identity", nil)
	req.Header.Set("Origin", h.URL)
	resp, err := pinned(h.print, "").Do(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("%v, %v", resp, err)
	}
	var contacted atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { contacted.Store(true) }))
	defer other.Close()
	h.answer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	if err := worker.Check(context.Background()); err == nil || contacted.Load() {
		t.Fatalf("%v, contacted %v", err, contacted.Load())
	}
}
