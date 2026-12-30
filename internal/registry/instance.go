package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/human"
	"github.com/arocomputer/tap/v2/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// instance is one running server: a process, or a connection to an address. ready is closed
// once session or err is set. The rest is guarded by Engine.mu.
type instance struct {
	key, name, origin string
	owner             *Session
	keep              bool
	idle              time.Duration
	ready             chan struct{}
	session           *mcp.ClientSession
	err               error

	users   int
	timer   *time.Timer
	retired bool
}

// running reports whether the server is up. The caller holds Engine.mu.
func (i *instance) running() bool {
	select {
	case <-i.ready:
		return i.err == nil && !i.retired
	default:
		return false
	}
}

// connect gives the server for a target, starting it when it is not running. Giving up the
// wait does not stop the start, which others may be waiting for. The caller must release it.
func (e *Engine) connect(ctx context.Context, t *target) (*instance, error) {
	e.mu.Lock()
	if e.ctx.Err() != nil || t.owner != nil && t.owner.closed {
		e.mu.Unlock()
		return nil, errClosed
	}
	i := e.instances[t.instance]
	if i == nil {
		i = &instance{key: t.instance, name: t.Name, origin: t.origin, owner: t.owner, keep: t.KeepRunning,
			idle: time.Duration(t.settings.IdleTimeoutMs) * time.Millisecond, ready: make(chan struct{})}
		if t.IdleTimeoutMs > 0 {
			i.idle = time.Duration(t.IdleTimeoutMs) * time.Millisecond
		}
		e.instances[i.key] = i
		e.work(func() { e.start(i, t) })
	}
	i.users++
	if i.timer != nil {
		i.timer.Stop()
	}
	e.mu.Unlock()
	select {
	case <-ctx.Done():
		e.release(i)
		return nil, ctx.Err()
	case <-i.ready:
		if i.err != nil {
			e.release(i)
			return nil, i.err
		}
		return i, nil
	}
}

// release ends one use, and leaves the server to stop once it has been idle for long enough.
func (e *Engine) release(i *instance) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if i.users--; i.users > 0 || i.keep || i.retired {
		return
	}
	i.timer = time.AfterFunc(i.idle, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if i.users == 0 {
			e.retire(i)
		}
	})
}

// retire takes a server out of use and stops it. The caller holds Engine.mu.
func (e *Engine) retire(i *instance) {
	if i.retired {
		return
	}
	i.retired = true
	if e.instances[i.key] == i {
		delete(e.instances, i.key)
	}
	e.work(func() {
		<-i.ready
		if i.session != nil {
			_ = i.session.Close()
		}
	})
}

// start connects to the server and watches for it to end.
func (e *Engine) start(i *instance, t *target) {
	i.session, i.err = e.dial(t, i)
	close(i.ready)
	if i.err != nil {
		e.mu.Lock()
		e.retire(i)
		e.mu.Unlock()
		return
	}
	go func() {
		_ = i.session.Wait()
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.ctx.Err() == nil {
			e.retire(i)
		}
	}()
}

// dial opens the MCP session. Servers are greeted with the handshake nearly all of them know;
// one that answers by refusing it is asked again with the newest revision, which has none.
func (e *Engine) dial(t *target, i *instance) (*mcp.ClientSession, error) {
	select {
	case e.slots <- struct{}{}:
		defer func() { <-e.slots }()
	case <-e.ctx.Done():
		return nil, errClosed
	}
	ctx, cancel := context.WithTimeout(e.ctx, startBudget)
	defer cancel()
	var refused *jsonrpc.Error
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		transport, err := e.transport(t)
		if err != nil {
			return nil, err
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "tap", Version: e.version}, &mcp.ClientOptions{
			Capabilities:           &mcp.ClientCapabilities{},
			ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { e.outdate(t.list) },
		})
		session, err := client.Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: version})
		if err == nil {
			return session, nil
		}
		if !errors.As(err, &refused) || version == "2026-07-28" {
			return nil, err
		}
	}
	return nil, refused
}

// transport prepares the command or the address a target names.
func (e *Engine) transport(t *target) (mcp.Transport, error) {
	if t.Stdio() {
		return e.command(t)
	}
	if u, err := url.Parse(t.URL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("its url is not an http or https address")
	}
	transport := &mcp.StreamableClientTransport{Endpoint: t.URL, MaxRetries: -1, MaxEventSize: wire.MaxMessageBytes, HTTPClient: &http.Client{
		Transport: headerTransport{t.headers},
		// A redirect could carry the server's credentials to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if t.headers.Get("Authorization") == "" {
		transport.OAuthHandler = auth.Handler(e.path, t.Name, t.URL)
	}
	return transport, nil
}

// command prepares a stdio server with the environment and directory of the session it is for.
func (e *Engine) command(t *target) (mcp.Transport, error) {
	s := t.owner
	dir, env := config.Home("~"), map[string]string{}
	if s != nil && s.dir != "" {
		dir = s.dir
	}
	if s != nil {
		env = s.env
	} else {
		for _, pair := range os.Environ() {
			name, value, _ := strings.Cut(pair, "=")
			env[name] = value
		}
	}
	if t.Cwd != "" {
		if cwd := config.Home(t.Cwd); filepath.IsAbs(cwd) {
			dir = cwd
		} else {
			dir = filepath.Join(dir, cwd)
		}
	}
	argv := make([]string, len(t.Command))
	for i, arg := range t.Command {
		argv[i] = config.Home(arg)
	}
	list := []string{}
	for name, value := range env {
		if _, own := t.env[name]; !own {
			list = append(list, name+"="+value)
		}
	}
	for name, value := range t.env {
		list = append(list, name+"="+value)
	}
	search := env["PATH"]
	if own, ok := t.env["PATH"]; ok {
		search = own
	}
	program, err := lookPath(argv[0], dir, search)
	if err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{Path: program, Args: argv, Dir: dir, Env: list}
	if e.stderr != nil {
		cmd.Stderr = human.Writer{W: e.stderr}
	}
	return &commandTransport{command: cmd}, nil
}

// lookPath finds a program on the session's PATH, which is not always this process's.
func lookPath(name, dir, search string) (string, error) {
	candidates := []string{name}
	if !strings.ContainsRune(name, '/') {
		candidates = candidates[:0]
		for _, entry := range filepath.SplitList(search) {
			candidates = append(candidates, filepath.Join(entry, name))
		}
	}
	for _, path := range candidates {
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Mode()&0111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("its command was not found: %s", name)
}

// headerTransport adds a server's own headers to every request and bounds what it answers.
type headerTransport struct{ headers http.Header }

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	for name, values := range t.headers {
		r.Header[name] = values
	}
	return wire.BoundResponse(http.DefaultTransport.RoundTrip(r))
}

// layers are the steps the SDK names before the error that matters.
var layers = regexp.MustCompile(`^(?:(?:calling|sending) "[^"]*": )+`)

// Message says why something failed, for a person or an agent. It leaves out addresses, which
// may hold credentials.
func Message(err error) string {
	var signIn *auth.Required
	var address *url.Error
	var answer *jsonrpc.Error
	switch {
	case errors.As(err, &signIn):
		return signIn.Error()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrClosedPipe), errors.Is(err, mcp.ErrConnectionClosed):
		return "it closed the connection before answering"
	case errors.Is(err, context.DeadlineExceeded):
		return "it did not answer in time"
	case errors.As(err, &address):
		return "its address could not be reached"
	case errors.As(err, &answer):
		return answer.Message
	}
	text := layers.ReplaceAllString(err.Error(), "")
	switch text {
	case "Unauthorized":
		return "it refused the credential it was sent"
	case "Method Not Allowed", "Not Found", "Bad Request", "Forbidden":
		return "its address did not answer as an MCP server (" + text + ")"
	}
	return text
}
