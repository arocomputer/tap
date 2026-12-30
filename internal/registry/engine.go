package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/wire"
)

// startBudget bounds how long a server may take to connect and list its tools. A caller stops
// waiting much sooner; the server goes on starting, since a first npx run downloads for a while.
const startBudget = time.Minute

// Engine holds the running servers and the tool lists for one config.
type Engine struct {
	path, version string
	stderr        io.Writer
	ctx           context.Context
	cancel        context.CancelFunc
	workers       sync.WaitGroup
	// slots bounds how many servers start or list their tools at once.
	slots chan struct{}

	loadMu sync.Mutex
	last   *snapshot
	log    callLog

	// saving is held while the lists are written, and taken before mu.
	saving sync.Mutex

	mu        sync.Mutex
	instances map[string]*instance
	catalogs  map[string]*catalog
	// unsaved means a list changed since the lists were last written.
	unsaved bool
}

// New makes an engine for the config at path. It starts nothing. What the servers print to
// their standard error goes to stderr, or nowhere when that is nil.
func New(path, version string, stderr io.Writer) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{path: path, version: version, stderr: stderr, ctx: ctx, cancel: cancel, slots: make(chan struct{}, 16),
		log: callLog{path: path + ".calls.jsonl"}, instances: map[string]*instance{}, catalogs: map[string]*catalog{}}
	e.restore()
	return e
}

// Close stops every server and waits for them to end.
func (e *Engine) Close() {
	e.mu.Lock()
	e.cancel()
	for _, i := range e.instances {
		e.retire(i)
	}
	e.mu.Unlock()
	e.workers.Wait()
}

// Running names the servers that are up, and reports whether one of them should be kept so.
func (e *Engine) Running() (names []string, keep bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	names = []string{}
	for _, i := range e.instances {
		if i.running() {
			names = append(names, i.name)
			keep = keep || i.keep
		}
	}
	slices.Sort(names)
	return names, keep
}

// snapshot is the config as one operation sees it.
type snapshot struct {
	*config.File
	// origins names each server's connection as the config defines it, with its sign-in. When
	// one changes, what was started from the old one is stopped.
	origins map[string]string
	grants  map[string]string

	file    os.FileInfo
	signIns string
}

// settled is how old a modification time must be before an unchanged one is taken to mean
// unchanged contents: longer than the coarsest clock a filesystem keeps.
const settled = 2 * time.Second

// load gives the current config. The file is read again when it changed; the sign-ins are
// checked every time, so that signing out takes effect at once.
func (e *Engine) load() (*snapshot, error) {
	e.loadMu.Lock()
	defer e.loadMu.Unlock()
	signIns, grants, err := auth.Fingerprints(e.path)
	if err != nil {
		return nil, err
	}
	file, statErr := os.Stat(e.path)
	if last := e.last; last != nil && last.signIns == signIns && statErr == nil && last.file != nil && os.SameFile(file, last.file) &&
		file.Size() == last.file.Size() && file.ModTime().Equal(last.file.ModTime()) && time.Since(file.ModTime()) > settled {
		return last, nil
	}
	loaded, err := config.Load(e.path)
	if err != nil {
		return nil, err
	}
	snap := &snapshot{File: loaded, origins: map[string]string{}, grants: grants, signIns: signIns}
	if statErr == nil {
		snap.file = file
	}
	for i := range loaded.Servers {
		s := &loaded.Servers[i]
		snap.origins[s.Name] = digest(s.Type, s.URL, s.Headers, s.BearerTokenEnv, s.Command, s.Env, s.Cwd, s.Shared, s.KeepRunning, grants[s.Name])
	}
	e.last = snap
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, i := range e.instances {
		if snap.origins[i.name] != i.origin {
			e.retire(i)
		}
	}
	return snap, nil
}

// digest names a set of values without revealing them.
func digest(values ...any) string {
	b, _ := wire.JSON(values)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// Caller is who a session is for.
type Caller struct {
	// Dir is where the agent works. A server with no cwd of its own starts there.
	Dir string `json:"dir,omitempty"`
	// Env is the agent's environment, as KEY=VALUE. ${NAME} in the config is read from it, and
	// the servers started for the agent inherit it.
	Env []string `json:"env,omitempty"`
}

// Here is a caller with this process's directory and environment.
func Here() Caller {
	dir, _ := os.Getwd()
	return Caller{Dir: dir, Env: os.Environ()}
}

// Session is one agent's use of an engine.
type Session struct {
	e   *Engine
	id  string
	dir string
	env map[string]string

	closed bool // guarded by e.mu
}

// Open starts a session, along with the servers that should be running for it.
func (e *Engine) Open(c Caller) *Session {
	s := &Session{e: e, dir: c.Dir, env: map[string]string{}}
	s.id = fmt.Sprintf("%p", s)
	for _, pair := range c.Env {
		if name, value, ok := strings.Cut(pair, "="); ok {
			s.env[name] = value
		}
	}
	if snap, err := e.load(); err == nil {
		for i := range snap.Servers {
			if server := &snap.Servers[i]; server.KeepRunning && server.Problem == nil {
				t := s.resolve(snap, server)
				e.work(func() { _, _ = s.tools(e.ctx, t, live, startBudget) })
			}
		}
	}
	return s
}

// Close stops the servers this session had to itself.
func (s *Session) Close() {
	s.e.mu.Lock()
	defer s.e.mu.Unlock()
	s.closed = true
	for _, i := range s.e.instances {
		if i.owner == s {
			s.e.retire(i)
		}
	}
}

// work runs f in the background; Close waits for it.
func (e *Engine) work(f func()) {
	e.workers.Add(1)
	go func() { defer e.workers.Done(); f() }()
}

// target is a server with its definition expanded for one session.
type target struct {
	*config.Server
	settings config.Settings
	origin   string
	headers  http.Header
	env      map[string]string
	// list names the tool list this definition has, the same for every session that expands it
	// alike. instance names the process or connection, which only a shared server shares.
	list, instance string
	owner          *Session
}

func (s *Session) getenv(name string) string { return s.env[name] }

func (s *Session) resolve(snap *snapshot, server *config.Server) *target {
	t := &target{Server: server, settings: snap.Settings, origin: snap.origins[server.Name], headers: http.Header{}, env: map[string]string{}}
	for name, value := range server.Headers {
		t.headers.Set(name, config.Expand(value, s.getenv))
	}
	if token := s.env[server.BearerTokenEnv]; token != "" {
		t.headers.Set("Authorization", "Bearer "+token)
	}
	for name, value := range server.Env {
		t.env[name] = config.Expand(value, s.getenv)
	}
	t.list = server.Name + ":" + digest(t.origin, t.headers, t.env)
	t.instance = t.list
	if server.Stdio() && !server.Shared {
		t.owner = s
		t.instance += "@" + s.id
	}
	return t
}

// pick gives the snapshot's servers, or the one named.
func (snap *snapshot) pick(name string) ([]*config.Server, error) {
	if name == "" {
		out := make([]*config.Server, len(snap.Servers))
		for i := range snap.Servers {
			out[i] = &snap.Servers[i]
		}
		return out, nil
	}
	server := snap.Server(name)
	if server == nil {
		names := make([]string, len(snap.Servers))
		for i, s := range snap.Servers {
			names[i] = s.Name
		}
		return nil, fail("unknown_server", fmt.Sprintf("there is no server named %q", name), "The servers are: "+strings.Join(names, ", ")+".")
	}
	return []*config.Server{server}, nil
}

// List describes the configured servers.
func (s *Session) List(ctx context.Context, req ListRequest) ([]Service, error) {
	snap, err := s.e.load()
	if err != nil {
		return nil, err
	}
	servers, err := snap.pick(req.Server)
	if err != nil {
		return nil, err
	}
	how, wait := known, time.Duration(snap.Settings.DeadlineMs)*time.Millisecond
	if req.Refresh {
		how, wait = live, 4*wait
	}
	out := make([]Service, len(servers))
	each(servers, func(i int, server *config.Server) {
		row := Service{Server: server.Name, About: server.About}
		defer func() { out[i] = row }()
		if server.Problem != nil {
			row.Error = "its definition is wrong: " + server.Problem.Error()
			return
		}
		t := s.resolve(snap, server)
		var l *toolList
		if req.Saved {
			l = s.e.remembered(t)
		} else {
			l, err := s.tools(ctx, t, how, wait)
			if err != nil {
				row.Error = Message(err)
			}
			row.Saved = l != nil && (err != nil || time.Since(l.seen) > listTTL)
			row.fill(server, l)
			return
		}
		row.Saved = true
		row.fill(server, l)
	})
	return out, nil
}

func (row *Service) fill(server *config.Server, l *toolList) {
	if l == nil {
		return
	}
	for _, tool := range l.Tools {
		if server.Policy.Allows(tool.Name) {
			row.Tools++
		}
	}
	if row.About == "" {
		row.About = l.About
	}
	row.Changed, row.ChangedAt = l.Changed, l.ChangedAt
}

// each calls f for every server at once and waits for all of them.
func each(servers []*config.Server, f func(int, *config.Server)) {
	var wg sync.WaitGroup
	for i, server := range servers {
		wg.Add(1)
		go func() { defer wg.Done(); f(i, server) }()
	}
	wg.Wait()
}

// Local is a session on an engine of its own, for a process that uses no daemon. Closing it
// stops everything it started.
func Local(path, version string, stderr io.Writer) Backend {
	e := New(path, version, stderr)
	return &local{e.Open(Here()), e}
}

type local struct {
	*Session
	e *Engine
}

func (l *local) Close() {
	l.Session.Close()
	l.e.Close()
}

var errClosed = errors.New("tap is shutting down")
