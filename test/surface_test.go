package tap_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// TestSurface pins what an agent carries through every turn: two tools and a text that names
// the services, all small.
func TestSurface(t *testing.T) {
	b := sandbox(t)
	servers := map[string]any{}
	for _, name := range []string{"github", "linear", "docs", "browser", "files"} {
		def := definition()
		def["about"] = "issues, pull requests, repositories and code search"
		servers[name] = def
	}
	b.servers(servers)
	h := startBox(t, b)
	t.Cleanup(h.close)
	init := h.initialize()
	equal(t, init["serverInfo"].(map[string]any)["name"], "tap")
	instructions := init["instructions"].(string)
	contains(t, instructions, "- github: issues, pull requests, repositories and code search\n")
	tools := h.request("tools/list", nil)["tools"].([]any)
	size, names := len(instructions), []string{}
	for _, v := range tools {
		tool := v.(map[string]any)
		names = append(names, tool["name"].(string))
		equal(t, tool["_meta"], map[string]any{"anthropic/alwaysLoad": true})
		core, _ := json.Marshal(map[string]any{"name": tool["name"], "description": tool["description"], "input_schema": tool["inputSchema"]})
		size += len(core)
	}
	equal(t, names, []string{"call", "search"})
	contains(t, tools[1].(map[string]any)["description"].(string), "browser, docs, files, github, linear")
	if size > 1500 {
		t.Fatalf("an agent carries %d bytes with five services; it must stay under 1500", size)
	}
}

// TestDescriptions pins where the words about a service come from: what the server says of
// itself, else what its tools act on, and the user's own over both. They are known to a
// session once some session has seen the tools.
func TestDescriptions(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"said": definition("--describe", "The official MCP server for Acme that provides invoices, customers and refunds. Use it."), "fixture": definition()})
	output(t, b.run("list"))
	h := startBox(t, b)
	contains(t, h.initialize()["instructions"].(string), "- said: invoices, customers and refunds\n")
	h.close()
	output(t, b.run("describe", "said", "billing", "at", "Acme"))
	h = startBox(t, b)
	t.Cleanup(h.close)
	contains(t, h.initialize()["instructions"].(string), "- said: billing at Acme\n")
	equal(t, output(t, b.run("describe", "said", "--clear")), "said: invoices, customers and refunds")
}

// TestPins pins that a pinned tool is offered under its own name with its own schema and
// annotations, and that policy still applies to it.
func TestPins(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition()})
	contains(t, output(t, b.run("pin", "fixture.echo", "fixture.data")), "pinned fixture.echo; agents see it as fixture_echo")
	equal(t, b.run("pin", "fixture.nothing").status, 1)
	h := startBox(t, b)
	t.Cleanup(h.close)
	h.initialize()
	found := map[string]map[string]any{}
	for _, v := range h.request("tools/list", nil)["tools"].([]any) {
		found[v.(map[string]any)["name"].(string)] = v.(map[string]any)
	}
	equal(t, len(found), 4)
	equal(t, found["fixture_echo"]["inputSchema"].(map[string]any)["required"], []any{"message"})
	equal(t, found["fixture_data"]["annotations"].(map[string]any)["readOnlyHint"], true)
	equal(t, text(h.tool("fixture_echo", map[string]any{"message": "pinned"})), "pinned")
	def := definition()
	def["policy"] = map[string]any{"deny": []string{"echo"}}
	b.write(map[string]any{"servers": map[string]any{"fixture": def}, "pins": []string{"fixture.echo"}})
	refused(t, h.tool("fixture_echo", map[string]any{"message": "denied"}), "not_allowed")
	equal(t, output(t, b.run("unpin", "fixture.echo")), "unpinned fixture.echo")
	equal(t, output(t, b.run("pin")), "No tools are pinned.")
}

// TestSlowPin pins that a pinned tool whose server does not answer leaves the others in place.
func TestSlowPin(t *testing.T) {
	h := startRoot(t, map[string]any{"servers": map[string]any{"slow": definition("--hang-list"), "fixture": definition()},
		"settings": map[string]any{"deadlineMs": 5000}, "pins": []string{"slow.echo", "fixture.echo"}})
	h.initialize()
	names := []any{}
	for _, v := range h.request("tools/list", nil)["tools"].([]any) {
		names = append(names, v.(map[string]any)["name"])
	}
	equal(t, names, []any{"call", "fixture_echo", "search"})
}

// TestNewProtocolRevision pins that an agent speaking the revision without a handshake is
// served, with the results it requires.
func TestNewProtocolRevision(t *testing.T) {
	h := start(t, nil)
	meta := map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}
	equal(t, h.request("tools/list", map[string]any{"_meta": meta})["resultType"], "complete")
	r := h.request("tools/call", map[string]any{"_meta": meta, "name": "call", "arguments": map[string]any{"tool": "fixture.echo", "arguments": map[string]any{"message": "hi"}}})
	equal(t, text(r), "hi")
}

// TestMisplacedArguments pins that arguments given beside "arguments" are refused with where
// they go, and that arguments written as text are understood.
func TestMisplacedArguments(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	h := start(t, map[string]any{"fixture": definition("--trace", trace)})
	h.initialize()
	contains(t, refused(t, h.tool("call", map[string]any{"tool": "fixture.echo", "message": "hi"}), "invalid_arguments"), `unknown field "message". A tool's own arguments go in "arguments".`)
	equal(t, requests(t, trace, "tools/call"), 0)
	equal(t, text(h.tool("call", map[string]any{"tool": "fixture.echo", "arguments": `{"message":"as text"}`})), "as text")
	if s := refused(t, h.tool("search", map[string]any{"limit": "many"}), "invalid_arguments"); !strings.Contains(s, "limit takes int, not string") {
		t.Fatal(s)
	}
}
