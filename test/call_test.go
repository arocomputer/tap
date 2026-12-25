package tap_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestResults pins that a result reaches the agent as the server gave it, with the tool that
// ran named for hooks, which otherwise see only "call".
func TestResults(t *testing.T) {
	h := start(t, map[string]any{"fixture": definition("--result-meta"), "rich": definition("--rich"), "bare": definition("--structured-only")})
	h.initialize()
	r := h.call("data", nil)
	equal(t, r["structuredContent"], map[string]any{"count": 3.0})
	equal(t, r["_meta"], decode(t, `{"trace":"fixture-result","tap":{"tool":"fixture.data","annotations":{"readOnlyHint":true,"idempotentHint":false}}}`))
	r = h.call("fail", nil)
	equal(t, r["isError"], true)
	equal(t, text(r), "fixture failure")
	equal(t, h.tool("call", map[string]any{"tool": "rich.data"})["content"], decode(t, `[{"type":"image","data":"AA==","mimeType":"image/png","annotations":{"audience":["user"]},"_meta":{"extra":true}}]`))
	equal(t, text(h.tool("call", map[string]any{"tool": "bare.data"})), `{"count":3}`)
}

// TestRequestMetadata pins that an agent's own metadata goes on to the server, and the
// protocol's, which belongs to one connection, does not.
func TestRequestMetadata(t *testing.T) {
	h := start(t, map[string]any{"fixture": definition("--request-meta")})
	h.initialize()
	r := h.request("tools/call", map[string]any{"_meta": map[string]any{"trace": "agent", "progressToken": "agent-progress"}, "name": "call", "arguments": map[string]any{"tool": "fixture.data"}})
	equal(t, r["structuredContent"], map[string]any{"trace": "agent"})
}

// TestLargeNumbers pins that an id too large for a float survives both ways.
func TestLargeNumbers(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition("--arguments")})
	contains(t, output(t, b.run("call", "fixture.data", "--args", `{"id":9007199254740993}`, "--json")), `"id": 9007199254740993`)
}

// TestRefusals pins the calls that never reach a server, and that what the agent sent is not
// repeated to it, since it may be a secret.
func TestRefusals(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	limited, broken := definition("--trace", trace), definition("--trace", trace)
	limited["policy"] = map[string]any{"allow": []string{"*"}, "deny": []string{"echo"}}
	broken["policy"] = map[string]any{"allow": "echo"}
	h := start(t, map[string]any{"fixture": definition("--trace", trace), "limited": limited, "broken": broken, "foreign": definition("--remote-schema", "--trace", trace)})
	h.initialize()
	hi := map[string]any{"message": "hi"}
	refused(t, h.tool("call", map[string]any{"tool": "limited.echo", "arguments": hi}), "not_allowed")
	contains(t, refused(t, h.tool("call", map[string]any{"tool": "broken.echo", "arguments": hi}), "server_unavailable"), "policy must hold lists of tool names")
	equal(t, requests(t, trace, "initialize"), 0)
	message := refused(t, h.call("echo", map[string]any{"message": []string{"argument-secret"}}), "invalid_arguments")
	contains(t, message, "/message: expected string, received array")
	contains(t, message, `Its input schema: {`)
	if strings.Contains(message, "argument-secret") {
		t.Fatal("the arguments were repeated")
	}
	contains(t, refused(t, h.call("echo", nil), "invalid_arguments"), "/message: required field is missing")
	contains(t, refused(t, h.call("ecko", hi), "unknown_tool"), "fixture.echo")
	refused(t, h.tool("call", map[string]any{"tool": "nowhere.echo"}), "unknown_server")
	refused(t, h.tool("call", map[string]any{"tool": "foreign.echo", "arguments": hi}), "schema_unavailable")
	equal(t, requests(t, trace, "tools/call"), 0)
	for _, tool := range h.search(map[string]any{"server": "limited"})["tools"].([]any) {
		if tool.(map[string]any)["id"] == "limited.echo" {
			t.Fatal("a denied tool was offered")
		}
	}
}

// TestUnknownOutcome pins that a call that failed on the way is made once and said to be in doubt.
func TestUnknownOutcome(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	h := start(t, map[string]any{"fixture": definition("--protocol-error", "--trace", trace)})
	h.initialize()
	contains(t, refused(t, h.call("data", nil), "call_outcome_unknown"), "failed after doing the work")
	equal(t, requests(t, trace, "tools/call"), 1)
}

// TestConcurrentCalls pins that a burst starts the server once and that every answer goes to
// the request it is for.
func TestConcurrentCalls(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	h := start(t, map[string]any{"fixture": definition("--trace", trace)})
	h.initialize()
	const count = 16
	for i := range count {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 100 + i, "method": "tools/call", "params": map[string]any{"name": "call",
			"arguments": map[string]any{"tool": "fixture.echo", "arguments": map[string]any{"message": fmt.Sprint(i)}}}})
		fmt.Fprintln(h.stdin, string(raw))
	}
	seen := map[string]bool{}
	for range count {
		select {
		case msg := <-h.replies:
			answer := text(msg["result"].(map[string]any))
			equal(t, answer, fmt.Sprint(msg["id"].(float64)-100))
			seen[answer] = true
		case <-time.After(12 * time.Second):
			t.Fatal("timed out")
		}
	}
	equal(t, len(seen), count)
	equal(t, requests(t, trace, "initialize"), 1)
}

// TestCancelledCall pins that an agent giving up a call reaches the server.
func TestCancelledCall(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	h := start(t, map[string]any{"fixture": definition("--hang-call", "--trace", trace)})
	h.initialize()
	fmt.Fprintln(h.stdin, `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"call","arguments":{"tool":"fixture.data"}}}`)
	eventually(t, "the call", func() bool { return requests(t, trace, "tools/call") == 1 })
	fmt.Fprintln(h.stdin, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`)
	eventually(t, "the cancellation", func() bool { return requests(t, trace, "gave-up") == 1 })
}

// TestConfigEditsReachRunningAgents pins that a server removed or changed in the config is so
// for the next call of an agent that was already using it.
func TestConfigEditsReachRunningAgents(t *testing.T) {
	h := start(t, nil)
	h.initialize()
	h.call("echo", map[string]any{"message": "start it"})
	b := &box{t: t, config: h.config}
	def := definition("--inspect")
	def["env"] = map[string]any{"MODE": "replacement"}
	b.servers(map[string]any{"fixture": def})
	contains(t, text(h.call("echo", map[string]any{"message": ""})), `"mode":"replacement"`)
	b.servers(map[string]any{})
	refused(t, h.call("echo", map[string]any{"message": ""}), "unknown_server")
}

// TestCommandEnvironment pins what a command is given: ~ and ${NAME} expanded, an unset
// variable empty, and a program found on the PATH the definition sets.
func TestCommandEnvironment(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, "work")
	if err := os.Mkdir(work, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fixtureBin, filepath.Join(home, "tap-env-fixture")); err != nil {
		t.Fatal(err)
	}
	b := sandbox(t)
	b.env = []string{"HOME=" + home, "TAP_TEST_MODE=expanded"}
	b.servers(map[string]any{"fixture": map[string]any{"command": []string{"tap-env-fixture", "--serve", "--inspect"}, "cwd": "~/work",
		"env": map[string]any{"MODE": "${TAP_TEST_MODE}:${UNSET_TAP_TEST}", "PATH": home}}})
	got := decode(t, output(t, b.run("call", "fixture.echo", "message="))).(map[string]any)
	real, _ := filepath.EvalSymlinks(work)
	equal(t, got["cwd"], real)
	equal(t, got["mode"], "expanded:")
}

// TestHTTPServer pins the headers a server at an address is sent.
func TestHTTPServer(t *testing.T) {
	cmd := exec.Command(fixtureBin, "--serve", "--http", "--expect-header", "X-Test=expanded:", "--expect-header", "Authorization=Bearer test-token")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); cmd.Wait() })
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() {
		t.Fatal("the fixture did not say its address")
	}
	b := sandbox(t)
	b.env = []string{"TAP_TEST_HEADER=expanded", "TAP_TEST_TOKEN=test-token"}
	b.servers(map[string]any{"fixture": map[string]any{"url": scanner.Text(), "headers": map[string]any{"X-Test": "${TAP_TEST_HEADER}:${UNSET_TAP_TEST}"}, "bearerTokenEnv": "TAP_TEST_TOKEN"}})
	equal(t, output(t, b.run("call", "fixture.echo", "message=over HTTP")), "over HTTP")
	b.env = nil
	contains(t, b.run("call", "fixture.echo", "message=").stderr, "needs you to sign in")
}

// TestModernServer pins that a server that has dropped the old handshake is spoken to in the
// new revision.
func TestModernServer(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition("--modern-only")})
	equal(t, output(t, b.run("call", "fixture.echo", "message=new")), "new")
}

// TestIdleServerStops pins that an unused server is stopped, that a search does not start it
// again, and that a call does.
func TestIdleServerStops(t *testing.T) {
	dir := t.TempDir()
	trace, closed := filepath.Join(dir, "trace"), filepath.Join(dir, "closed")
	def := definition("--trace", trace, "--exit-file", closed)
	def["idleTimeoutMs"] = 100
	h := start(t, map[string]any{"fixture": def})
	h.initialize()
	h.call("data", nil)
	eventually(t, "the server stops", func() bool { _, err := os.Stat(closed); return err == nil })
	h.search(map[string]any{"server": "fixture"})
	equal(t, requests(t, trace, "initialize"), 1)
	h.call("data", nil)
	equal(t, requests(t, trace, "initialize"), 2)
}

// TestEndOfInput pins that tap ends when the agent does, with every server, even during a call.
func TestEndOfInput(t *testing.T) {
	dir := t.TempDir()
	trace, closed := filepath.Join(dir, "trace"), filepath.Join(dir, "closed")
	h := start(t, map[string]any{"fixture": definition("--hang-call", "--trace", trace, "--exit-file", closed)})
	h.initialize()
	fmt.Fprintln(h.stdin, `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"call","arguments":{"tool":"fixture.data"}}}`)
	eventually(t, "the call", func() bool { return requests(t, trace, "tools/call") == 1 })
	h.close()
	eventually(t, "the server stops", func() bool { _, err := os.Stat(closed); return err == nil })
}

// TestCallLog pins that the log names what was called and never what with.
func TestCallLog(t *testing.T) {
	h := startRoot(t, map[string]any{"servers": map[string]any{"fixture": definition()}, "settings": map[string]any{"callLog": true}})
	h.initialize()
	h.call("echo", map[string]any{"message": "a-secret"})
	h.call("fail", nil)
	raw, err := os.ReadFile(h.config + ".calls.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	first, second := decode(t, lines[0]).(map[string]any), decode(t, lines[1]).(map[string]any)
	equal(t, []any{first["tool"], first["client"], first["outcome"], second["outcome"]}, []any{"fixture.echo", "test", "ok", "tool_error"})
	if strings.Contains(string(raw), "a-secret") {
		t.Fatal("an argument was logged")
	}
}
