// Package daemon runs one background tap per user and config, which every agent's tap uses, so
// that agents share connections, tool lists and the servers that allow it. It starts with the
// first agent and ends a while after the last. Only its user can reach it.
package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/arocomputer/tap/v2/internal/api"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/registry"
)

// linger is how long the daemon stays with no session, so that the next agent finds its
// connections and tool lists ready.
var linger = 5 * time.Minute

const (
	// startWait bounds how long an agent waits for a daemon to come up.
	startWait = 8 * time.Second
	// maxLog is when the log starts over: it is often kept in memory.
	maxLog = 1 << 20
)

// place holds the daemon's files. Its name comes from the config and from the version, so a new
// version of tap starts a daemon of its own instead of talking to an old one.
type place struct{ path, version, dir, name string }

func (p place) socket() string { return filepath.Join(p.dir, p.name+".sock") }
func (p place) log() string    { return filepath.Join(p.dir, p.name+".log") }

func find(path, version string) (place, error) {
	build := version
	if version == "dev" {
		// Every build of a working copy has the same version, so the file tells them apart.
		if program, err := os.Executable(); err == nil {
			if st, err := os.Stat(program); err == nil {
				build = fmt.Sprint(program, st.Size(), st.ModTime().UnixNano())
			}
		}
	}
	p := place{path: path, version: version, name: short(path) + "-" + short(build)}
	base := os.Getenv("XDG_RUNTIME_DIR")
	name := "tap"
	if base == "" {
		base, name = os.TempDir(), fmt.Sprintf("tap-%d", os.Getuid())
	}
	p.dir = filepath.Join(base, name)
	// A socket's address holds about 100 bytes on some systems.
	if len(p.socket()) > 100 {
		p.dir = filepath.Join("/tmp", fmt.Sprintf("tap-%d", os.Getuid()))
	}
	if err := os.Mkdir(p.dir, 0700); err != nil && !os.IsExist(err) {
		return p, err
	}
	st, err := os.Lstat(p.dir)
	if err != nil {
		return p, err
	}
	// The shared temporary directory lets another user make this one first.
	if owner, ok := st.Sys().(*syscall.Stat_t); !ok || !st.IsDir() || st.Mode().Perm() != 0700 || int(owner.Uid) != os.Getuid() {
		return p, fmt.Errorf("%s must be a directory only you can use", p.dir)
	}
	return p, nil
}

func short(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum[:6])
}

// target reaches a daemon through its socket.
func target(socket string) api.Target {
	// A connection of its own for each request: one kept from a daemon that has since ended would
	// make a call fail without telling whether it was made.
	return api.Target{Base: "http://tap", HTTP: &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}}
}

func answers(socket string) bool {
	conn, err := net.Dial("unix", socket)
	if err == nil {
		conn.Close()
	}
	return err == nil
}

// Open gives a backend served by the daemon, starting it when it is not running. When it
// cannot be started, the backend is an engine in this process and why says what went wrong.
func Open(ctx context.Context, path, version string, stderr io.Writer) (b registry.Backend, why error) {
	p, err := find(path, version)
	if err == nil {
		err = p.ensure(ctx)
	}
	if err != nil {
		return registry.Local(path, version, stderr), err
	}
	at := target(p.socket())
	return api.NewClient("tap's daemon", registry.Here(), func(ctx context.Context) (api.Target, error) { return at, p.ensure(ctx) }), nil
}

// ensure starts the daemon unless it answers already. Several agents may do so at once: the
// daemons they start settle between them which one stays.
func (p place) ensure(ctx context.Context) error {
	if answers(p.socket()) {
		return nil
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(p.log(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(program, "daemon", "run")
	cmd.Env = append(os.Environ(), "TAP_CONFIG="+p.path)
	cmd.Dir = config.Home("~")
	cmd.Stdout, cmd.Stderr = log, log
	// A session of its own keeps it from ending with the agent that happened to start it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.NewTimer(startWait)
	defer deadline.Stop()
	for wait := 5 * time.Millisecond; ; wait = min(2*wait, 100*time.Millisecond) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("the daemon did not start; see %s", p.log())
		case err := <-exited:
			if err != nil {
				return fmt.Errorf("the daemon stopped as it started; see %s", p.log())
			}
			// It left because another one is running.
			exited = nil
		case <-time.After(wait):
		}
		if answers(p.socket()) {
			return nil
		}
	}
}

// lock takes the lock a daemon holds for as long as it runs. One that is stopping still holds
// it, so this waits a little. It gives nil when another daemon is there to stay.
func (p place) lock(ctx context.Context) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(p.dir, p.name+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(startWait); ; time.Sleep(20 * time.Millisecond) {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return f, nil
		}
		if answers(p.socket()) || time.Now().After(end) || ctx.Err() != nil {
			f.Close()
			return nil, ctx.Err()
		}
	}
}

// Info describes a running daemon.
type Info struct {
	PID      int       `json:"pid"`
	Version  string    `json:"version"`
	Started  time.Time `json:"started"`
	Sessions int       `json:"sessions"`
	Servers  []string  `json:"servers"`
	Log      string    `json:"log"`
}

// Also is something else for the daemon to serve from the same engine, until ctx ends.
type Also func(ctx context.Context, e *registry.Engine) error

// Run is the daemon: it serves the config's servers until ctx ends, it is told to stop, or
// nobody has used it for a while. With also, it takes over from a daemon that is running and
// stays until ctx or also ends.
func Run(ctx context.Context, path, version string, also Also) error {
	p, err := find(path, version)
	if err != nil {
		return err
	}
	if also != nil {
		p.stop(ctx)
	}
	held, err := p.lock(ctx)
	if err != nil {
		return err
	}
	if held == nil {
		if also != nil {
			return errors.New("another tap daemon is running and does not stop")
		}
		return nil
	}
	defer held.Close()
	log, err := openLog(p.log())
	if err != nil {
		return err
	}
	defer log.f.Close()
	// Whoever holds the lock may take the socket: one that is there was left behind.
	_ = os.Remove(p.socket())
	listener, err := net.Listen("unix", p.socket())
	if err != nil {
		return err
	}
	if err = os.Chmod(p.socket(), 0600); err != nil {
		listener.Close()
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e := registry.New(path, version, log)
	defer e.Close()
	t := &tracker{stop: cancel, engine: e, stay: also != nil}
	t.wait()
	started := time.Now()
	mux := http.NewServeMux()
	mux.Handle("/", api.Handler(e, api.Options{Opened: t.opened, Closed: t.closed}))
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		names, _ := e.Running()
		api.Write(w, Info{PID: os.Getpid(), Version: version, Started: started, Sessions: t.count(), Servers: names, Log: p.log()})
	})
	mux.HandleFunc("POST /v1/stop", func(http.ResponseWriter, *http.Request) { cancel() })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	defer srv.Close()
	failed := make(chan error, 2)
	go func() { failed <- srv.Serve(own{listener}) }()
	if also != nil {
		go func() { failed <- also(ctx, e) }()
	}
	select {
	case <-ctx.Done():
		return nil
	case err = <-failed:
		return err
	}
}

// own takes connections from this user alone. The socket's directory keeps others out already;
// this holds even if its permissions are changed.
type own struct{ net.Listener }

func (l own) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uid := -1
		if raw, err := conn.(*net.UnixConn).SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) {
				if id, err := peer(int(fd)); err == nil {
					uid = id
				}
			})
		}
		if uid == os.Getuid() {
			return conn, nil
		}
		conn.Close()
	}
}

// tracker counts sessions and stops the daemon when there have been none for a while.
type tracker struct {
	stop   func()
	engine *registry.Engine
	stay   bool
	mu     sync.Mutex
	open   int
	timer  *time.Timer
}

func (t *tracker) opened() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.open++
}

func (t *tracker) closed() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open--; t.open == 0 {
		t.wait()
	}
}

func (t *tracker) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.open
}

// wait starts the time without sessions over. The caller holds mu, or is alone.
func (t *tracker) wait() {
	if t.stay {
		return
	}
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = time.AfterFunc(linger, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.open > 0 {
			return
		}
		if _, keep := t.engine.Running(); keep {
			t.wait()
			return
		}
		t.stop()
	})
}

// Status asks the daemon how it is. It gives nil when none is running.
func Status(ctx context.Context, path, version string) (*Info, error) {
	p, err := find(path, version)
	if err != nil || !answers(p.socket()) {
		return nil, err
	}
	at := target(p.socket())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at.Base+"/v1/status", nil)
	if err != nil {
		return nil, err
	}
	resp, err := at.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("the daemon did not answer")
	}
	defer resp.Body.Close()
	info := &Info{}
	return info, api.Decode(resp.Body, info)
}

// Stop ends every daemon for this config, whichever version runs it, and reports how many
// there were. Agents that are running start one again when they next need it.
func Stop(ctx context.Context, path, version string) (int, error) {
	p, err := find(path, version)
	if err != nil {
		return 0, err
	}
	sockets, _ := filepath.Glob(filepath.Join(p.dir, short(path)+"-*.sock"))
	stopped := 0
	for _, socket := range sockets {
		if answers(socket) {
			p.name = strings.TrimSuffix(filepath.Base(socket), ".sock")
			p.stop(ctx)
			stopped++
		}
	}
	return stopped, nil
}

// stop asks the daemon at this place to end and waits until it no longer answers.
func (p place) stop(ctx context.Context) {
	if !answers(p.socket()) {
		return
	}
	at := target(p.socket())
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	_, _ = at.Post(ctx, "/v1/stop", nil, nil)
	for ctx.Err() == nil && answers(p.socket()) {
		time.Sleep(10 * time.Millisecond)
	}
}

// logFile holds what the servers print. It starts over when it is full.
type logFile struct {
	mu   sync.Mutex
	f    *os.File
	size int64
}

func openLog(path string) (*logFile, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &logFile{f: f, size: st.Size()}, nil
}

func (l *logFile) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size += int64(len(b)); l.size > maxLog {
		_ = l.f.Truncate(0)
		l.size = int64(len(b))
	}
	return l.f.Write(b)
}
