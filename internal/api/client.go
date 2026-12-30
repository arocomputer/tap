package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"github.com/arocomputer/tap/v2/internal/registry"
	"github.com/arocomputer/tap/v2/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxReply bounds what a client reads: a whole tool result, and room for its escaping.
const maxReply = 4 * wire.MaxMessageBytes

// Target is where a handler answers. HTTP carries the credentials and follows no redirect.
type Target struct {
	HTTP *http.Client
	Base string
}

// Client is a registry.Backend served elsewhere. It opens a session when it first needs one,
// and another when that one is lost, so the other side may restart under it.
type Client struct {
	// what names the other side in errors: "tap's daemon", or a remote.
	what    string
	connect func(context.Context) (Target, error)
	caller  registry.Caller
	ctx     context.Context
	cancel  context.CancelFunc

	// opening is held while a session is being opened.
	opening chan struct{}
	mu      sync.Mutex
	current *session
}

type session struct {
	Target
	id   string
	stop context.CancelFunc
}

// NewClient makes a client. connect is asked for the target each time a session is opened, and
// may start what answers there.
func NewClient(what string, caller registry.Caller, connect func(context.Context) (Target, error)) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{what: what, connect: connect, caller: caller, ctx: ctx, cancel: cancel, opening: make(chan struct{}, 1)}
}

// Close ends the session and every request under way.
func (c *Client) Close() { c.cancel() }

// List implements registry.Backend.
func (c *Client) List(ctx context.Context, req registry.ListRequest) ([]registry.Service, error) {
	var out []registry.Service
	return out, c.do(ctx, "/v1/list", req, &out)
}

// Search implements registry.Backend.
func (c *Client) Search(ctx context.Context, req registry.SearchRequest) (*registry.SearchResult, error) {
	out := &registry.SearchResult{}
	if err := c.do(ctx, "/v1/search", req, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Call implements registry.Backend.
func (c *Client) Call(ctx context.Context, req registry.CallRequest) (*mcp.CallToolResult, error) {
	out := &mcp.CallToolResult{}
	if err := c.do(ctx, callPath, req, out); err != nil {
		return nil, err
	}
	return out, nil
}

const callPath = "/v1/call"

// do sends one request. It is sent again only when the first certainly did nothing: the session
// was gone, the connection was never made, or the request changes nothing.
func (c *Client) do(ctx context.Context, path string, in, out any) error {
	body, err := wire.JSON(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.ctx, cancel)()
	for again := false; ; again = true {
		s, err := c.open(ctx)
		if err != nil {
			return err
		}
		reply := struct {
			Result json.RawMessage   `json:"result"`
			Error  *registry.Failure `json:"error"`
		}{}
		status, err := s.post(ctx, path, s.id, body, &reply)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil && status == http.StatusOK && reply.Error != nil:
			return reply.Error
		case err == nil && status == http.StatusOK:
			return json.Unmarshal(reply.Result, out)
		case err == nil && status != http.StatusGone:
			return c.Refused(status)
		}
		c.drop(s)
		var dial *net.OpError
		if !again && (err == nil || path != callPath || errors.As(err, &dial) && dial.Op == "dial") {
			continue
		}
		if path == callPath && err != nil {
			return &registry.Failure{Code: "call_outcome_unknown", Message: "the connection to " + c.what + " failed during the call",
				Recovery: "It may still have taken effect. Check before repeating it."}
		}
		return c.Unreachable(err)
	}
}

func (t Target) post(ctx context.Context, path, id string, body []byte, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.Base+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if id != "" {
		req.Header.Set(sessionHeader, id)
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, maxReply)).Decode(out)
}

// Post sends a request that needs no session, such as administration, and decodes the reply.
// It gives the status of a refusal.
func (t Target) Post(ctx context.Context, path string, in, out any) (int, error) {
	body, err := wire.JSON(in)
	if err != nil {
		return 0, err
	}
	return t.post(ctx, path, "", body, out)
}

// open gives the current session, or opens one. Callers waiting for the same one share it.
func (c *Client) open(ctx context.Context) (*session, error) {
	select {
	case c.opening <- struct{}{}:
		defer func() { <-c.opening }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	s := c.current
	c.mu.Unlock()
	if s != nil {
		return s, nil
	}
	for attempt := 1; ; attempt++ {
		t, err := c.connect(ctx)
		if err != nil {
			return nil, c.Unreachable(err)
		}
		s, err := c.start(ctx, t)
		if err == nil {
			return s, nil
		}
		// What answers may have been on its way out just then.
		gone := errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ENOENT) || errors.Is(err, io.EOF)
		if attempt == 3 || !gone {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// start opens a session at a target and keeps its request open until Close.
func (c *Client) start(ctx context.Context, t Target) (*session, error) {
	life, stop := context.WithCancel(c.ctx)
	// Until the session is open, giving up on the caller's side ends it.
	impatient := context.AfterFunc(ctx, stop)
	timer := time.AfterFunc(10*time.Second, stop)
	s := &session{Target: t, stop: stop}
	body, err := wire.JSON(c.caller)
	if err != nil {
		stop()
		return nil, err
	}
	req, err := http.NewRequestWithContext(life, http.MethodPost, t.Base+"/v1/session", bytes.NewReader(body))
	if err != nil {
		stop()
		return nil, c.Unreachable(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.HTTP.Do(req)
	if err != nil {
		stop()
		return nil, c.Unreachable(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		stop()
		return nil, c.Refused(resp.StatusCode)
	}
	var opened struct {
		Session string `json:"session"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&opened); err == nil && (opened.Session == "" || !impatient() || !timer.Stop()) {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		resp.Body.Close()
		stop()
		return nil, c.Unreachable(err)
	}
	s.id = opened.Session
	c.mu.Lock()
	c.current = s
	c.mu.Unlock()
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		c.drop(s)
	}()
	return s, nil
}

func (c *Client) drop(s *session) {
	c.mu.Lock()
	if c.current == s {
		c.current = nil
	}
	c.mu.Unlock()
	s.stop()
}

// Unreachable explains an error met before the other side answered.
func (c *Client) Unreachable(err error) error {
	var f *registry.Failure
	if errors.As(err, &f) {
		return err
	}
	why := "it did not answer"
	var dns *net.DNSError
	switch {
	case errors.Is(err, context.Canceled) && c.ctx.Err() != nil:
		return c.ctx.Err()
	case errors.As(err, &dns):
		why = "its address does not resolve"
	case errors.Is(err, syscall.ECONNREFUSED):
		why = "nothing answers at its address"
	case errors.Is(err, ErrIdentity):
		why = ErrIdentity.Error()
	}
	return &registry.Failure{Code: "unreachable", Message: fmt.Sprintf("cannot reach %s: %s", c.what, why), Recovery: "Nothing was done.", Cause: err}
}

// ErrIdentity is a remote presenting another certificate than the one it was paired with.
var ErrIdentity = errors.New("its certificate is not the one this machine paired with; check it before pairing again")

// Refused explains a status other than success.
func (c *Client) Refused(status int) error {
	f := &registry.Failure{Code: "refused", Message: fmt.Sprintf("%s refused the request (HTTP %d)", c.what, status)}
	switch status {
	case http.StatusUnauthorized:
		f.Message, f.Recovery = c.what+" does not know this device", `Pair it again with "tap remote pair".`
	case http.StatusForbidden:
		f.Message, f.Recovery = "this device may use "+c.what+" but not change it", `Pair it with "--role admin" to manage servers.`
	case http.StatusNotFound:
		f.Message, f.Recovery = c.what+" runs another version of tap", "Update tap on both machines."
	case http.StatusTooManyRequests:
		f.Message, f.Recovery = c.what+" has too many sessions open", "Try again shortly."
	}
	return f
}

// Decode reads one JSON reply.
func Decode(r io.Reader, to any) error {
	return json.NewDecoder(io.LimitReader(r, maxReply)).Decode(to)
}
