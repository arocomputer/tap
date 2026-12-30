// Package remote shares one machine's servers with others. The host is that machine's daemon,
// listening on an address as well; a device pairs with it once, by comparing the certificate
// it shows and typing a code, and is trusted by its token from then on.
package remote

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/arocomputer/tap/v2/internal/api"
	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/registry"
)

// Client uses a host's servers as a registry.Backend, and administers them.
type Client struct {
	*api.Client
	// Name is what the person calls the remote.
	Name string
	path string
}

// Open gives the client for the remote selected in the config at path, or nil when there is
// none. It contacts nothing yet. The remote's address is read again whenever a session is
// opened, so one that moved is found without restarting the agent.
func Open(path string) (*Client, error) {
	f, err := config.Load(path)
	if err != nil || f.Selected == "" {
		return nil, err
	}
	c := &Client{Name: f.Selected, path: path}
	c.Client = api.NewClient("the remote "+c.Name, registry.Caller{}, func(context.Context) (api.Target, error) { return c.target() })
	return c, nil
}

func (c *Client) target() (api.Target, error) {
	f, err := config.Load(c.path)
	if err != nil {
		return api.Target{}, err
	}
	r, ok := f.Remotes[c.Name]
	if !ok {
		return api.Target{}, &registry.Failure{Code: "unreachable", Message: "the remote " + c.Name + " is no longer in tap's config"}
	}
	if err := r.Check(); err != nil {
		return api.Target{}, &registry.Failure{Code: "unreachable", Message: "the remote " + c.Name + " cannot be used: " + err.Error()}
	}
	base, _ := config.RemoteURL(r.URL)
	token, err := config.RemoteToken(c.path, r)
	if err != nil {
		return api.Target{}, &registry.Failure{Code: "unreachable", Message: err.Error()}
	}
	return api.Target{Base: base, HTTP: pinned(r.Fingerprint, token)}, nil
}

// pinned accepts only the certificate with this fingerprint, follows no redirect, and opens a
// connection for each request: one kept through a laptop's sleep would hang.
func pinned(fingerprint, token string) *http.Client {
	want, _ := hex.DecodeString(fingerprint)
	transport := &http.Transport{DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
			got := sha256.Sum256(state.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(got[:], want) != 1 {
				return api.ErrIdentity
			}
			return nil
		}}}
	return &http.Client{Transport: bearer{token, transport}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.token != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.next.RoundTrip(r)
}

// Inspect asks an address which machine it is. Nothing about the answer is verified: a person
// compares the fingerprint with the one the host shows.
func Inspect(ctx context.Context, base string) (*Identity, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/identity", nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("nothing answers at %s", base)
	}
	defer resp.Body.Close()
	seen := &Identity{}
	if resp.StatusCode != http.StatusOK || api.Decode(resp.Body, seen) != nil {
		return nil, fmt.Errorf("%s is not a machine running \"tap remote serve\"", base)
	}
	// What counts is the certificate this connection really used.
	seen.Fingerprint = fingerprint(resp.TLS.PeerCertificates[0].Raw)
	return seen, nil
}

// Pair trades a code for this device's credential, over a connection to exactly the machine
// whose fingerprint was compared, and saves and selects the remote.
func Pair(ctx context.Context, path, name, base, print, code, device, role string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var reply pairReply
	status, err := api.Target{HTTP: pinned(print, ""), Base: base}.Post(ctx, "/pair", pairRequest{Code: code, Name: device, Role: role}, &reply)
	switch {
	case errors.Is(err, api.ErrIdentity):
		return err
	case err != nil:
		return fmt.Errorf("%s did not answer", base)
	case status != http.StatusOK || reply.Token == "":
		return errors.New("the code was not accepted. Codes work once, for the role they are for, and for 15 minutes; run \"tap remote serve\" again for new ones")
	}
	return config.PutRemote(path, name, config.Remote{URL: base, Device: reply.ID, Fingerprint: print}, reply.Token)
}

// post sends one administrative request.
func (c *Client) post(ctx context.Context, path string, in, out any) error {
	at, err := c.target()
	if err != nil {
		return err
	}
	status, err := at.Post(ctx, path, in, out)
	if err != nil {
		return c.Unreachable(err)
	}
	if status != http.StatusOK {
		return c.Refused(status)
	}
	return nil
}

// Check reports whether the remote answers and knows this device.
func (c *Client) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := c.List(ctx, registry.ListRequest{Saved: true})
	return err
}

// Edit changes a server on the remote and reports whether it was there before.
func (c *Client) Edit(ctx context.Context, edit Edit) (existed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var reply editReply
	err = c.post(ctx, "/admin/edit", edit, &reply)
	return reply.Existed, err
}

// SignOut forgets the remote's sign-in to a server and reports whether there was one.
func (c *Client) SignOut(ctx context.Context, name string) (had bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var reply editReply
	err = c.post(ctx, "/admin/signout", Edit{Name: name}, &reply)
	return reply.Existed, err
}

// SignIn signs the remote in to a server through a browser on this machine. open shows the
// page; it may be nil.
func (c *Client) SignIn(ctx context.Context, name, clientID, clientSecret string, port int, open func(string) error, say io.Writer) (*auth.Result, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("cannot listen on 127.0.0.1:%d for the browser to come back to", port)
	}
	landed := make(chan url.Values, 1)
	web := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" || r.URL.Query().Get("state") == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "Go back to your terminal to see how the sign-in went. You can close this tab.\n")
		select {
		case landed <- r.URL.Query():
		default:
		}
	})}
	go func() { _ = web.Serve(listener) }()
	defer web.Close()
	var reply signInReply
	if err = c.post(ctx, "/admin/signin/start", signInRequest{Name: name, Redirect: "http://" + listener.Addr().String() + "/callback", ClientID: clientID, ClientSecret: clientSecret}, &reply); err != nil {
		return nil, err
	}
	if reply.Page != "" {
		// The remote names the page, and a browser opens whatever it is given.
		if !strings.HasPrefix(reply.Page, "https://") && !strings.HasPrefix(reply.Page, "http://") {
			return nil, errors.New("the remote gave a sign-in page that is not a web address")
		}
		fmt.Fprintf(say, "Open this page to sign in to %s:\n\n  %s\n\n", name, reply.Page)
		if open != nil && open(reply.Page) == nil {
			fmt.Fprintln(say, "If a browser opened, finish signing in there.")
		}
		var query url.Values
		select {
		case query = <-landed:
		case <-ctx.Done():
			return nil, errors.New("stopped before the sign-in finished")
		}
		id := reply.ID
		reply = signInReply{}
		if err = c.post(ctx, "/admin/signin/finish", callback{ID: id, Query: query.Encode()}, &reply); err != nil {
			return nil, err
		}
	}
	if reply.Error != "" || reply.Result == nil {
		return nil, errors.New(reply.Error)
	}
	return reply.Result, nil
}
