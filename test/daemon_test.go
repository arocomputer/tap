package tap_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runDir is a directory for sockets. They need a short path, which a test's own directory is
// not on macOS.
func runDir(t *testing.T) string {
	t.Helper()
	run, err := os.MkdirTemp("/tmp", "tap-run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	return run
}

// daemonBox is a box whose agents share a daemon, which ends with the test.
func daemonBox(t *testing.T) *box {
	t.Helper()
	b := sandbox(t)
	b.env = []string{"TAP_DAEMON=on", "XDG_RUNTIME_DIR=" + runDir(t)}
	t.Cleanup(func() { b.run("daemon", "stop") })
	return b
}

func (b *box) agent(dir string, env ...string) *harness {
	b.t.Helper()
	own := &box{t: b.t, config: b.config, dir: dir, env: append(append([]string{}, b.env...), env...)}
	h := startBox(b.t, own)
	b.t.Cleanup(h.close)
	h.initialize()
	return h
}

// TestAgentsShareTheDaemon pins what agents share and what they do not: a server's state,
// directory and environment belong to one session unless the user says it may be shared.
func TestAgentsShareTheDaemon(t *testing.T) {
	b := daemonBox(t)
	shared := definition("--inspect")
	shared["shared"] = true
	b.servers(map[string]any{"fixture": definition("--inspect"), "shared": shared})
	here, there := t.TempDir(), t.TempDir()
	one, two := b.agent(here, "AGENT=one"), b.agent(there, "AGENT=two")
	ask := func(h *harness, server string) map[string]any {
		return decode(t, text(h.tool("call", map[string]any{"tool": server + ".echo", "arguments": map[string]any{"message": ""}}))).(map[string]any)
	}
	a, c := ask(one, "fixture"), ask(two, "fixture")
	equal(t, []any{a["agent"], c["agent"]}, []any{"one", "two"})
	real, _ := filepath.EvalSymlinks(here)
	equal(t, a["cwd"], real)
	if a["pid"] == c["pid"] {
		t.Fatal("two agents were given one process")
	}
	equal(t, ask(one, "shared")["pid"], ask(two, "shared")["pid"])
	info := decode(t, output(t, b.run("daemon", "status", "--json"))).(map[string]any)
	equal(t, info["sessions"], 2.0)
	equal(t, info["servers"], []any{"fixture", "fixture", "shared"})
}

// TestSessionEndStopsItsServers pins that a server does not outlive the agent it was for.
func TestSessionEndStopsItsServers(t *testing.T) {
	b := daemonBox(t)
	closed := filepath.Join(t.TempDir(), "closed")
	b.servers(map[string]any{"fixture": definition("--exit-file", closed)})
	h := b.agent("")
	h.call("echo", map[string]any{"message": ""})
	// An agent that crashes says nothing.
	_ = h.cmd.Process.Kill()
	eventually(t, "the server stops", func() bool { _, err := os.Stat(closed); return err == nil })
}

// TestAgentsSurviveTheDaemon pins that an agent whose daemon is gone starts another.
func TestAgentsSurviveTheDaemon(t *testing.T) {
	b := daemonBox(t)
	b.servers(map[string]any{"fixture": definition()})
	h := b.agent("")
	equal(t, text(h.call("echo", map[string]any{"message": "before"})), "before")
	equal(t, output(t, b.run("daemon", "stop")), "stopped the daemon")
	equal(t, text(h.call("echo", map[string]any{"message": "after"})), "after")
}

// TestWithoutDaemon pins that tap works in its own process where a daemon cannot run.
func TestWithoutDaemon(t *testing.T) {
	b := sandbox(t)
	run := runDir(t)
	if err := os.Mkdir(filepath.Join(run, "tap"), 0755); err != nil {
		t.Fatal(err)
	}
	b.env = []string{"TAP_DAEMON=on", "XDG_RUNTIME_DIR=" + run}
	b.servers(map[string]any{"fixture": definition()})
	r := b.run("call", "fixture.echo", "message=alone")
	equal(t, output(t, r), "alone")
	contains(t, r.stderr, "must be a directory only you can use")
}

// TestServingTakesOver pins that "remote serve" becomes the daemon agents here use, so that a
// machine that shares its servers runs them once.
func TestServingTakesOver(t *testing.T) {
	b := daemonBox(t)
	shared := definition("--inspect")
	shared["shared"] = true
	b.servers(map[string]any{"fixture": shared})
	h := b.agent("")
	h.call("echo", map[string]any{"message": ""})
	cmd := exec.Command(tapBin, "remote", "serve", "--addr", "127.0.0.1:0")
	cmd.Env = b.environment()
	var said lockedBuffer
	cmd.Stderr = &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() })
	eventually(t, "serving", func() bool { return strings.Contains(said.String(), "admin  ") })
	equal(t, h.call("echo", map[string]any{"message": ""})["isError"], nil)
	info := decode(t, output(t, b.run("daemon", "status", "--json"))).(map[string]any)
	equal(t, info["pid"], float64(cmd.Process.Pid))
}
