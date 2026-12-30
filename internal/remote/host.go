package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/arocomputer/tap/v2/internal/api"
	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/daemon"
	"github.com/arocomputer/tap/v2/internal/registry"
	"github.com/arocomputer/tap/v2/internal/wire"
)

// DefaultAddr is where a host listens unless told otherwise: on this machine alone, so that
// opening it to a network is a decision.
const DefaultAddr = "127.0.0.1:8443"

// HostOptions are the choices of "tap remote serve".
type HostOptions struct{ Addr, CertFile, KeyFile string }

// Serve is this machine's daemon, reachable by its paired devices as well, until ctx ends. It
// tells say what a person needs to pair one.
func Serve(ctx context.Context, path, version string, o HostOptions, say io.Writer) error {
	if o.Addr == "" {
		o.Addr = DefaultAddr
	}
	if _, _, err := net.SplitHostPort(o.Addr); err != nil {
		return errors.New("--addr takes HOST:PORT")
	}
	cert, err := identity(path, o.CertFile, o.KeyFile)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", o.Addr)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", o.Addr, err)
	}
	defer listener.Close()
	pairing := newCodes(path)
	return daemon.Run(ctx, path, version, func(ctx context.Context, e *registry.Engine) error {
		fmt.Fprintf(say, "Serving this machine's servers to paired devices on https://%s\n", reachable(listener.Addr()))
		fmt.Fprintf(say, "Certificate fingerprint, to compare on the device: %s\n", fingerprint(cert.Certificate[0]))
		fmt.Fprintf(say, "Pairing codes, good for one device each and 15 minutes:\n  execution  %s\n  admin      %s\n", pairing.byRole[Execution], pairing.byRole[Admin])
		srv := &http.Server{Handler: Handler(ctx, path, version, e, pairing, fingerprint(cert.Certificate[0])), ReadHeaderTimeout: 10 * time.Second,
			// Anyone on the network can fail a handshake; that is not worth a line each.
			ErrorLog: log.New(io.Discard, "", 0)}
		defer context.AfterFunc(ctx, func() { _ = srv.Close() })()
		return srv.Serve(tls.NewListener(listener, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}))
	})
}

// reachable is the address to type on a device. A listener on every interface has no address of
// its own, so this machine's name stands in.
func reachable(at net.Addr) string {
	host, port, _ := net.SplitHostPort(at.String())
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if name, err := os.Hostname(); err == nil {
			host = name
		}
	}
	return net.JoinHostPort(host, port)
}

func fingerprint(cert []byte) string {
	sum := sha256.Sum256(cert)
	return hex.EncodeToString(sum[:])
}

// Identity is what a host tells anyone who asks, before any trust.
type Identity struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// The bodies of the requests a host answers besides the api package's.
type (
	pairRequest struct {
		Code string `json:"code"`
		Name string `json:"name"`
		Role string `json:"role"`
	}
	pairReply struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	// Edit changes one server: Definition replaces it, About describes it, Remove deletes it.
	Edit struct {
		Name       string          `json:"name"`
		Definition json.RawMessage `json:"definition,omitempty"`
		About      *string         `json:"about,omitempty"`
		Remove     bool            `json:"remove,omitempty"`
	}
	editReply struct {
		// Existed reports whether there was such a server before.
		Existed bool `json:"existed"`
	}
	signInRequest struct {
		Name         string `json:"name"`
		Redirect     string `json:"redirect"`
		ClientID     string `json:"clientId,omitempty"`
		ClientSecret string `json:"clientSecret,omitempty"`
	}
	signInReply struct {
		// ID and Page are set while the person still has to sign in, Result once it is done.
		ID     string       `json:"id,omitempty"`
		Page   string       `json:"page,omitempty"`
		Result *auth.Result `json:"result,omitempty"`
		Error  string       `json:"error,omitempty"`
	}
	callback struct {
		ID    string `json:"id"`
		Query string `json:"query"`
	}
)

// Handler answers paired devices. Every request but the two that pair a device carries the
// token of one, and only an admin device may change servers or sign in to them.
func Handler(ctx context.Context, path, version string, e *registry.Engine, pairing *codes, print string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /identity", func(w http.ResponseWriter, _ *http.Request) {
		name, _ := os.Hostname()
		api.Write(w, Identity{Name: name, Fingerprint: print})
	})
	mux.HandleFunc("POST /pair", func(w http.ResponseWriter, r *http.Request) {
		var in pairRequest
		if !api.Read(w, r, &in) {
			return
		}
		id, token, err := pairing.enroll(in.Code, in.Name, in.Role)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		api.Write(w, pairReply{id, token})
	})
	allow := func(admin bool, next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			switch have := role(path, token); {
			case have == "":
				http.Error(w, "unknown device", http.StatusUnauthorized)
			case admin && have != Admin:
				http.Error(w, "not an admin device", http.StatusForbidden)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
	mux.Handle("/v1/", allow(false, api.Handler(e, api.Options{Hosted: true})))
	mux.Handle("GET /health", allow(false, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { api.Write(w, map[string]bool{"ok": true}) })))
	mux.Handle("POST /admin/edit", allow(true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in Edit
		if !api.Read(w, r, &in) {
			return
		}
		existed, err := Apply(path, in)
		if err != nil {
			http.Error(w, "invalid edit", http.StatusBadRequest)
			return
		}
		api.Write(w, editReply{existed})
	})))
	flows := &signIns{ctx: ctx, path: path, version: version, flows: map[string]*signIn{}}
	mux.Handle("POST /admin/signin/start", allow(true, http.HandlerFunc(flows.start)))
	mux.Handle("POST /admin/signin/finish", allow(true, http.HandlerFunc(flows.finish)))
	mux.Handle("POST /admin/signout", allow(true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in Edit
		if !api.Read(w, r, &in) {
			return
		}
		had, err := auth.Remove(path, in.Name)
		if err != nil {
			http.Error(w, "cannot change the sign-ins", http.StatusInternalServerError)
			return
		}
		api.Write(w, editReply{had})
	})))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Nothing here is for a web page, and only a browser sends an origin.
		if r.Header.Get("Origin") != "" {
			http.Error(w, "not for browsers", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Apply makes an edit in the config at path, here or for a device, and reports whether the
// server was there before.
func Apply(path string, in Edit) (existed bool, err error) {
	switch {
	case in.Remove:
		if _, err = auth.Remove(path, in.Name); err != nil {
			return false, err
		}
		return config.Remove(path, in.Name)
	case in.About != nil:
		var about any
		if *in.About != "" {
			about = *in.About
		}
		return true, config.SetKey(path, in.Name, "about", about)
	}
	definition, err := wire.Decode(in.Definition)
	if err != nil {
		return false, err
	}
	return config.Put(path, in.Name, definition)
}

// signIns are the sign-ins devices have under way. The device shows the page and receives the
// browser; the exchange and the tokens stay on this machine.
type signIns struct {
	ctx           context.Context
	path, version string
	mu            sync.Mutex
	flows         map[string]*signIn
}

type signIn struct {
	page chan string
	back chan url.Values
	done chan signInReply
}

const (
	maxSignIns = 8
	signInLife = 10 * time.Minute
)

func (s *signIns) start(w http.ResponseWriter, r *http.Request) {
	var in signInRequest
	if !api.Read(w, r, &in) {
		return
	}
	if back, err := url.Parse(in.Redirect); err != nil || back.Scheme != "http" || back.Hostname() != "127.0.0.1" || back.Path != "/callback" || back.RawQuery != "" || back.User != nil {
		http.Error(w, "invalid redirect", http.StatusBadRequest)
		return
	}
	options, err := SignInOptions(s.path, in.Name, s.version)
	if err != nil {
		api.Write(w, signInReply{Error: err.Error()})
		return
	}
	id, flow := rand.Text(), &signIn{page: make(chan string, 1), back: make(chan url.Values, 1), done: make(chan signInReply, 1)}
	options.RedirectURL, options.ClientID, options.ClientSecret = in.Redirect, in.ClientID, in.ClientSecret
	options.AuthPage, options.Callback = flow.page, flow.back
	s.mu.Lock()
	if len(s.flows) >= maxSignIns {
		s.mu.Unlock()
		http.Error(w, "too many sign-ins", http.StatusTooManyRequests)
		return
	}
	s.flows[id] = flow
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, signInLife)
		defer cancel()
		result, err := auth.Authorize(ctx, options)
		if err != nil {
			flow.done <- signInReply{Error: err.Error()}
		} else {
			flow.done <- signInReply{Result: result}
		}
		s.mu.Lock()
		delete(s.flows, id)
		s.mu.Unlock()
	}()
	select {
	case page := <-flow.page:
		api.Write(w, signInReply{ID: id, Page: page})
	case reply := <-flow.done:
		api.Write(w, reply)
	case <-r.Context().Done():
	}
}

func (s *signIns) finish(w http.ResponseWriter, r *http.Request) {
	var in callback
	if !api.Read(w, r, &in) {
		return
	}
	s.mu.Lock()
	flow := s.flows[in.ID]
	s.mu.Unlock()
	query, err := url.ParseQuery(in.Query)
	if flow == nil || err != nil {
		http.Error(w, "no such sign-in", http.StatusGone)
		return
	}
	select {
	case flow.back <- query:
	default:
		http.Error(w, "this sign-in has its answer", http.StatusConflict)
		return
	}
	select {
	case reply := <-flow.done:
		api.Write(w, reply)
	case <-r.Context().Done():
	}
}

// SignInOptions prepares a sign-in to a server in the config at path.
func SignInOptions(path, name, version string) (auth.Options, error) {
	f, err := config.Load(path)
	if err != nil {
		return auth.Options{}, err
	}
	server := f.Server(name)
	switch {
	case server == nil:
		return auth.Options{}, fmt.Errorf("there is no server named %q", name)
	case server.Problem != nil:
		return auth.Options{}, fmt.Errorf("%s is defined wrongly: %w", name, server.Problem)
	case server.Stdio():
		return auth.Options{}, fmt.Errorf("%s runs a command, and only a server with an address signs in this way", name)
	}
	headers := http.Header{}
	for key, value := range server.Headers {
		headers.Set(key, config.Expand(value, os.Getenv))
	}
	return auth.Options{ConfigPath: path, Name: name, Endpoint: server.URL, Headers: headers, Version: version}, nil
}
