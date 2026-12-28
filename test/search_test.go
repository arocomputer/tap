package tap_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSearch pins the common path: a query gives the id and the schema to call it with, and
// nothing about how tap came by them.
func TestSearch(t *testing.T) {
	h := start(t, nil)
	h.initialize()
	equal(t, h.search(map[string]any{"query": "echo message"}), decode(t, `{"tools":[{"id":"fixture.echo","description":"Echo the supplied message.",
		"inputSchema":{"type":"object","required":["message"],"properties":{"message":{"type":"string"}}}}]}`))
	r := h.search(map[string]any{"query": "zzzznonexistent"})
	equal(t, r["tools"], []any{})
	contains(t, r["hint"].(string), "Nothing matches")
}

// TestServicesListed pins that search with nothing to look for lists the services.
func TestServicesListed(t *testing.T) {
	h := start(t, map[string]any{"fixture": definition(), "empty": definition("--empty"), "gone": definition("--exit")})
	h.initialize()
	rows := h.search(nil)["services"].([]any)
	equal(t, rows[0], map[string]any{"server": "empty", "tools": 0.0})
	equal(t, rows[1].(map[string]any)["tools"], 3.0)
	equal(t, rows[2].(map[string]any)["error"], "it closed the connection before answering")
}

// TestDisclosure pins what a search costs: schemas for the best matches alone, summaries for
// the rest, and ids for a server too large to describe.
func TestDisclosure(t *testing.T) {
	h := startRoot(t, map[string]any{"settings": map[string]any{"searchMaxBytes": 1024},
		"servers": map[string]any{"a": definition(), "b": definition(), "c": definition("--large-schema"), "d": definition()}})
	h.initialize()
	r := h.search(map[string]any{"query": "echo"})
	equal(t, ids(r), []string{"a.echo", "b.echo", "c.echo", "d.echo"})
	for i, whole := range []bool{true, true, false, false} {
		if _, ok := r["tools"].([]any)[i].(map[string]any)["inputSchema"]; ok != whole {
			t.Fatalf("match %d has a schema: %v", i, ok)
		}
	}
	r = h.search(map[string]any{"query": "echo", "limit": 1})
	equal(t, len(ids(r)), 1)
	equal(t, r["more"], 3.0)
	schema := h.search(map[string]any{"ids": []string{"c.echo"}})["tools"].([]any)[0].(map[string]any)["inputSchema"].(map[string]any)
	equal(t, schema["description"], strings.Repeat("schema documentation ", 3000))
}

// TestLookUp pins that tools asked for by id come with everything, their server's notes once,
// and that a wrong id is answered with the right one.
func TestLookUp(t *testing.T) {
	h := start(t, map[string]any{"fixture": definition("--output-schema")})
	h.initialize()
	r := h.search(map[string]any{"ids": []string{"fixture.data", "fixture.echo"}})
	equal(t, ids(r), []string{"fixture.data", "fixture.echo"})
	equal(t, r["tools"].([]any)[0].(map[string]any)["outputSchema"].(map[string]any)["type"], "object")
	equal(t, r["serverNotes"], map[string]any{"fixture": "Fixture guidance: supply the documented fields."})
	contains(t, refused(t, h.tool("search", map[string]any{"ids": []string{"fixture.echos"}}), "unknown_tool"), "fixture.echo")
	contains(t, refused(t, h.tool("search", map[string]any{"server": "fixtur"}), "unknown_server"), "The servers are: fixture.")
}

// TestScopedSearch pins that a search for one server, however it is named, starts no other.
func TestScopedSearch(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	h := start(t, map[string]any{"fixture": definition(), "unrelated": definition("--trace", trace, "--hang-list")})
	h.initialize()
	h.search(map[string]any{"query": "echo my message", "server": "fixture"})
	h.search(map[string]any{"query": "fixture echo"})
	h.search(map[string]any{"ids": []string{"fixture.data"}})
	equal(t, requests(t, trace, "initialize"), 0)
}

// TestSavedLists pins that a search answers from the lists of an earlier run without starting
// anything, and that the file holding them is private.
func TestSavedLists(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	b := sandbox(t)
	def := definition("--trace", trace)
	def["env"] = map[string]any{"MODE": "${TAP_TEST_SECRET}"}
	b.env = []string{"TAP_TEST_SECRET=first-secret"}
	b.servers(map[string]any{"fixture": def})
	for range 2 {
		contains(t, output(t, b.run("search", "echo")), "fixture.echo")
	}
	equal(t, requests(t, trace, "initialize"), 1)
	// Another account may have other tools.
	b.env = []string{"TAP_TEST_SECRET=second-secret"}
	output(t, b.run("search", "echo"))
	equal(t, requests(t, trace, "initialize"), 2)
	st, err := os.Stat(b.config + ".tools.json")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, st.Mode().Perm(), os.FileMode(0600))
	raw, _ := os.ReadFile(b.config + ".tools.json")
	if strings.Contains(string(raw), "-secret") {
		t.Fatal("a credential was written with the tool lists")
	}
}

// TestDeadline pins that a server that hangs costs a search the deadline once, not the
// matches of the others, and that connecting and listing share it.
func TestDeadline(t *testing.T) {
	for _, modes := range [][]string{{"--hang-connect"}, {"--hang-list"}, {"--delay-connect", "--delay-list"}} {
		t.Run(strings.Join(modes, " "), func(t *testing.T) {
			h := start(t, map[string]any{"fixture": definition(), "slow": definition(modes...)})
			h.initialize()
			began := time.Now()
			r := h.search(map[string]any{"query": "echo"})
			if took := time.Since(began); took < 450*time.Millisecond || took > 3*time.Second {
				t.Fatalf("took %v", took)
			}
			equal(t, ids(r), []string{"fixture.echo"})
			equal(t, r["unavailable"], []any{map[string]any{"server": "slow", "error": "still starting after 500ms; try again shortly"}})
		})
	}
}

// TestSlowStartIsNotLost pins that a server slower than the deadline goes on starting, so the
// next search finds it.
func TestSlowStartIsNotLost(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	h := start(t, map[string]any{"fixture": definition("--delay-connect", "--delay-list", "--trace", trace)})
	h.initialize()
	h.search(map[string]any{"query": "echo"})
	eventually(t, "the server is found", func() bool { return len(ids(h.search(map[string]any{"query": "echo"}))) == 1 })
	equal(t, requests(t, trace, "initialize"), 1)
}

// TestEveryPage pins that tools beyond the first page of a list are found and called.
func TestEveryPage(t *testing.T) {
	h := start(t, map[string]any{"fixture": definition("--paged")})
	h.initialize()
	equal(t, len(ids(h.search(map[string]any{"server": "fixture"}))), 3)
}

// TestAnnouncedChange pins that the search after a server says its tools changed sees them,
// whichever protocol revision the server speaks.
func TestAnnouncedChange(t *testing.T) {
	for _, modes := range [][]string{{"--notify"}, {"--notify", "--modern-only"}} {
		t.Run(strings.Join(modes, " "), func(t *testing.T) {
			h := start(t, map[string]any{"fixture": definition(modes...)})
			h.initialize()
			h.search(map[string]any{"query": "echo"})
			h.call("data", nil)
			eventually(t, "the new definition", func() bool {
				tool := h.search(map[string]any{"ids": []string{"fixture.echo"}})["tools"].([]any)[0].(map[string]any)
				return tool["description"] == "Updated echo contract."
			})
			// The lists are saved just after the search is answered, so another process sees them soon after.
			eventually(t, "the saved change", func() bool {
				return strings.Contains(output(t, (&box{t: t, config: h.config}).run("list", "--cached")), "fixture changed the definition of echo on ")
			})
		})
	}
}

// TestTiesKeepConfigOrder pins that equal matches come in the order the user listed the servers.
func TestTiesKeepConfigOrder(t *testing.T) {
	h := start(t, map[string]any{})
	command, _ := json.Marshal([]string{fixtureBin, "--serve"})
	data := `{"servers":{"zeta":{"command":` + string(command) + `},"alpha":{"command":` + string(command) + `}}}`
	if err := os.WriteFile(h.config, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	h.initialize()
	equal(t, ids(h.search(map[string]any{"query": "echo"})), []string{"zeta.echo", "alpha.echo"})
}
