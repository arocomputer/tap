package tap_test

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCLI ports each original CLI behavior without weakening its assertions.
func TestCLI(t *testing.T) {
	t.Run("version reads binary version", func(t *testing.T) { equal(t, output(t, sandbox(t).run("version")), "dev") })
	t.Run("path honors TAP_CONFIG", func(t *testing.T) { b := sandbox(t); equal(t, output(t, b.run("path")), b.config) })
	t.Run("add stores an HTTP server with headers and bearerTokenEnv", func(t *testing.T) {
		b := sandbox(t)
		output(t, b.run("add", "remote", "https://example.invalid/mcp", "--header", "X-Trace=on", "--bearer-token-env", "TEST_TOKEN"))
		equal(t, b.read(), decode(t, `{"servers":{"remote":{"type":"http","url":"https://example.invalid/mcp","headers":{"X-Trace":"on"},"bearerTokenEnv":"TEST_TOKEN"}}}`))
	})
	t.Run("add stores a stdio command, environment, and cwd", func(t *testing.T) {
		b := sandbox(t)
		output(t, b.run("add", "fixture", "--env", "MODE=test", "--cwd", ".", "--", fixtureBin, "--serve"))
		equal(t, b.read(), decode(t, `{"servers":{"fixture":{"type":"stdio","command":["`+fixtureBin+`","--serve"],"env":{"MODE":"test"},"cwd":"."}}}`))
	})
	t.Run("add rejects dots because tool ids use server.tool", func(t *testing.T) {
		r := sandbox(t).run("add", "bad.name", "https://example.invalid/mcp")
		equal(t, r.status, 2)
		contains(t, r.stderr, "a server name cannot hold a dot: tool ids are server.tool")
	})
	t.Run("saved configs are owner-only", func(t *testing.T) {
		b := sandbox(t)
		output(t, b.run("add", "remote", "https://example.invalid/mcp"))
		st, err := os.Stat(b.config)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, st.Mode().Perm(), os.FileMode(0600))
	})
	t.Run("remove deletes the named server", func(t *testing.T) {
		b := sandbox(t)
		output(t, b.run("add", "remote", "https://example.invalid/mcp"))
		equal(t, output(t, b.run("remove", "remote")), "removed remote")
		equal(t, b.read(), decode(t, `{"servers":{}}`))
	})
	t.Run("list reports fixture tools", func(t *testing.T) {
		b := sandbox(t)
		output(t, b.run("add", "fixture", "--", fixtureBin, "--serve"))
		r := decode(t, output(t, b.run("list", "--json"))).(map[string]any)
		equal(t, r["servers"].([]any)[0].(map[string]any)["tools"], 3.0)
	})
	for _, command := range []string{"list", "search", "call"} {
		t.Run(command+" drains server stderr", func(t *testing.T) {
			b := sandbox(t)
			output(t, b.run("add", "fixture", "--", fixtureBin, "--serve", "--noisy"))
			args := []string{command}
			if command == "search" {
				args = append(args, "echo")
			}
			if command == "call" {
				args = append(args, "fixture.echo", "message=hello")
			}
			r := b.run(append(args, "--json")...)
			body := decode(t, output(t, r)).(map[string]any)
			equal(t, r.stderr, "")
			if command == "search" {
				equal(t, ids(body), []string{"fixture.echo"})
			}
		})
	}
	for _, alias := range []string{"serve", "mcp"} {
		t.Run(alias+" is rejected as an unknown command", func(t *testing.T) {
			r := sandbox(t).run(alias)
			equal(t, r.status, 2)
			equal(t, r.stdout, "")
			contains(t, r.stderr, `there is no "`+alias+`" command`)
		})
	}
	t.Run("one wrong definition costs one server", func(t *testing.T) {
		b := sandbox(t)
		typo := map[string]any{"url": "https://example.invalid/mcp", "bearerTokenEvn": "TOKEN"}
		b.servers(map[string]any{"fixture": definition(), "typo": typo})
		r := output(t, b.run("list"))
		contains(t, r, "fixture  3 tools")
		contains(t, r, `typo     unavailable: its definition is wrong: unknown field "bearerTokenEvn"`)
	})
	t.Run("corrupt config errors name the file", func(t *testing.T) {
		b := sandbox(t)
		if err := os.WriteFile(b.config, []byte("{ invalid"), 0600); err != nil {
			t.Fatal(err)
		}
		r := b.run("list")
		equal(t, r.status, 1)
		contains(t, r.stderr, b.config)
	})
	t.Run("add keeps everything after -- as the server command", func(t *testing.T) {
		b := sandbox(t)
		output(t, b.run("add", "fs", "--", "some-server", "--cwd", "/srv", "--json"))
		equal(t, b.read(), decode(t, `{"servers":{"fs":{"type":"stdio","command":["some-server","--cwd","/srv","--json"]}}}`))
	})
}

// TestConfigSymlink protects write-through and exact owner-only config serialization.
func TestConfigSymlink(t *testing.T) {
	b := sandbox(t)
	target := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(target, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, b.config); err != nil {
		t.Fatal(err)
	}
	output(t, b.run("add", "remote", "https://example.invalid/mcp"))
	st, err := os.Lstat(b.config)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("config symlink was replaced")
	}
	data, _ := os.ReadFile(target)
	equal(t, string(data), "{\n  \"servers\": {\n    \"remote\": {\n      \"type\": \"http\",\n      \"url\": \"https://example.invalid/mcp\"\n    }\n  }\n}\n")
	output(t, b.run("remove", "remote"))
	data, _ = os.ReadFile(target)
	equal(t, string(data), "{\n  \"servers\": {}\n}\n")
}

// TestCLIArguments protects merging JSON input with string overrides.
func TestCLIArguments(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition()})
	equal(t, output(t, b.run("call", "fixture.echo", "--args", `{"message":"json"}`, "message=override")), "override")
}

// TestToolErrorExitCode pins that a tool's own error fails the command, with what it said on stdout.
func TestToolErrorExitCode(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition()})
	equal(t, b.run("call", "fixture.fail"), result{1, "fixture failure\n", "tap: fixture.fail reported an error\n"})
}

// TestBrokenJSON pins that broken JSON is located, in the config and in arguments, without
// repeating what may be a credential.
func TestBrokenJSON(t *testing.T) {
	b := sandbox(t)
	if err := os.WriteFile(b.config, []byte("{\"servers\": {\n  \"token\": secret}}"), 0600); err != nil {
		t.Fatal(err)
	}
	equal(t, b.run("list"), result{1, "", "tap: " + b.config + " is not valid JSON: line 2, column 12: invalid character 's' looking for beginning of value\n"})
	r := b.run("call", "fixture.echo", "--args", "{1")
	equal(t, r.status, 2)
	contains(t, r.stderr, "tap: --args is not valid JSON: line 1, column 2: ")
}

// TestCLISearch pins what a person sees of a search.
func TestCLISearch(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition()})
	equal(t, output(t, b.run("search", "structured", "tool", "--limit", "1")), "fixture.data\n  Return structured data.\n(1 more; use other words or a higher --limit)")
	for _, limit := range []string{"-1", "26", "nonsense"} {
		equal(t, b.run("search", "fixture", "--limit", limit).status, 2)
	}
}

// TestCLIConfig pins tap config: a set value is kept, one the setting does not take is refused
// without changing anything, and the settings of tap 1 that are gone do not stop it.
func TestCLIConfig(t *testing.T) {
	b := sandbox(t)
	b.write(map[string]any{"servers": map[string]any{"fixture": map[string]any{"command": []string{"x"}, "start": "start", "policy": map[string]any{"referenceTo": []string{"y"}}}},
		"settings": map[string]any{"references": true, "searchLimit": 5, "deadlineMs": 700}})
	equal(t, output(t, b.run("config", "deadlineMs")), "700")
	refused := b.run("config", "set", "deadlineMs", "soon")
	equal(t, refused.status, 2)
	contains(t, refused.stderr, "deadlineMs takes a whole number from 1 to")
	equal(t, b.run("config", "sett", "deadlineMs", "1").status, 2)
	equal(t, output(t, b.run("config", "set", "callLog", "on")), "callLog is now on")
	equal(t, output(t, b.run("config", "unset", "deadlineMs")), "deadlineMs is now 5000")
	equal(t, b.read(), decode(t, `{"servers":{"fixture":{"command":["x"],"keepRunning":true,"policy":{}}},"settings":{"callLog":true}}`))
	all := decode(t, output(t, b.run("config", "--json"))).(map[string]any)
	equal(t, all["callLog"], map[string]any{"value": true, "from": "config"})
}

// TestLiteralUnicodeEscape protects JSON serialization of text containing literal escape syntax.
func TestLiteralUnicodeEscape(t *testing.T) {
	b := sandbox(t)
	b.servers(map[string]any{"fixture": definition()})
	r := decode(t, output(t, b.run("call", "fixture.echo", `message=\u2028`, "--json"))).(map[string]any)
	equal(t, r["content"], []any{map[string]any{"type": "text", "text": `\u2028`}})
}

// TestHelp pins the documented CLI surface, including scoped discovery and policy flags.
func TestHelp(t *testing.T) {
	data, err := os.ReadFile("testdata/help.txt")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, sandbox(t).run("help"), result{0, string(data), ""})
}

// TestMisuseSaysWhatToTypeInstead pins how a wrongly called command answers: the mistake,
// the command's usage and where its examples are, on stderr, with exit code 2.
func TestMisuseSaysWhatToTypeInstead(t *testing.T) {
	b := sandbox(t)
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"serach", "x"}, `there is no "serach" command. Did you mean "search"?`},
		{[]string{"list", "--jsno"}, "list has no flag --jsno. Did you mean --json?"},
		{[]string{"add", "docs", "https://example.invalid/mcp", "--bearer-token-env"}, "--bearer-token-env needs a value"},
		{[]string{"add", "docs", "example.invalid"}, `"example.invalid" is not an http or https address`},
		{[]string{"search"}, "search needs something to look for, or --server to list one server's tools\n\nUsage: tap search QUERY... [--server NAME] [--limit N] [--json]\n       tap search --server NAME\nRun \"tap help search\" for examples."},
		{[]string{"call", "echo"}, `"echo" is not a tool id`},
	} {
		r := b.run(c.args...)
		equal(t, r.status, 2)
		equal(t, r.stdout, "")
		contains(t, r.stderr, c.says)
	}
	if _, err := os.Stat(b.config); err == nil {
		t.Fatal("a refused command wrote the config")
	}
}

// TestHelpFlagShowsACommandsHelpWithoutRunningIt pins that help aliases before -- match
// the help subcommand without running the requested command.
func TestHelpFlagShowsACommandsHelpWithoutRunningIt(t *testing.T) {
	b := sandbox(t)
	help := b.run("help", "add")
	equal(t, help.status, 0)
	contains(t, help.stdout, "tap add files -- npx -y @modelcontextprotocol/server-filesystem ~/notes")
	for _, args := range [][]string{{"add", "docs", "https://example.invalid/mcp", "--help"}, {"add", "-h"}} {
		r := b.run(args...)
		equal(t, r, help)
	}
	if _, err := os.Stat(b.config); err == nil {
		t.Fatal("asking for help added a server")
	}
}

// TestStateChangesAreSaidAndMissingOnesFail pins what add and remove report.
func TestStateChangesAreSaidAndMissingOnesFail(t *testing.T) {
	b := sandbox(t)
	equal(t, output(t, b.run("add", "docs", "https://example.invalid/mcp")), "added docs (http)")
	equal(t, output(t, b.run("add", "docs", "--", "some-server")), "replaced docs (stdio)")
	equal(t, output(t, b.run("remove", "docs")), "removed docs")
	r := b.run("remove", "docs")
	equal(t, r.status, 1)
	contains(t, r.stderr, `there is no server named "docs"`)
}

// TestListExplainsUnavailableServers pins the reasons a person reads, without the layers
// an error passed through.
func TestListExplainsUnavailableServers(t *testing.T) {
	b := sandbox(t)
	b.write(map[string]any{"servers": map[string]any{"fixture": definition(), "missing": map[string]any{"type": "stdio", "command": []string{"/nonexistent/tap-test-server"}}}})
	equal(t, output(t, b.run("list")), "fixture  3 tools  Return structured data\nmissing  unavailable: its command was not found: /nonexistent/tap-test-server")
}

// TestImport pins that an agent's servers are added once, what is left behind is explained,
// and a dry run changes nothing.
func TestImport(t *testing.T) {
	b := sandbox(t)
	source := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(source, []byte(`{"mcpServers":{
		"files":{"command":"`+fixtureBin+`","args":["--serve"]},
		"docs":{"type":"http","url":"https://docs.example.invalid/mcp"},
		"old":{"type":"sse","url":"https://old.example.invalid/sse"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	dry := output(t, b.run("import", source, "--dry-run"))
	contains(t, dry, "would add files (stdio)")
	if _, err := os.Stat(b.config); err == nil {
		t.Fatal("a dry run wrote the config")
	}
	added := output(t, b.run("import", source))
	contains(t, added, "added files (stdio)")
	contains(t, added, "added docs (http)")
	contains(t, added, "skipped old: it uses the sse transport")
	equal(t, b.read(), decode(t, `{"servers":{"files":{"type":"stdio","command":["`+fixtureBin+`","--serve"]},"docs":{"type":"http","url":"https://docs.example.invalid/mcp"}}}`))
	contains(t, output(t, b.run("import", source)), "has files already")
	output(t, b.run("add", "docs", "https://other.example.invalid/mcp"))
	contains(t, output(t, b.run("import", source)), "skipped docs: tap has another server by that name; --force replaces it")
	contains(t, output(t, b.run("import", source, "--force")), "added docs (http)")
}

// TestImportUsesTheAgentsOwnHome pins that the variables agents keep their configs by are followed.
func TestImportUsesTheAgentsOwnHome(t *testing.T) {
	b := sandbox(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.\"my db\"]\ncommand = \"db\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b.env = []string{"CODEX_HOME=" + home}
	contains(t, output(t, b.run("import", "codex", "--dry-run")), "would add my-db (stdio), renamed from my db")
}

// TestBrokenRemoteLeavesLocalUsable pins that a selected remote tap cannot use stops the
// commands meant for it, instead of having them act here, and no others.
func TestBrokenRemoteLeavesLocalUsable(t *testing.T) {
	b := sandbox(t)
	b.write(map[string]any{"servers": map[string]any{"files": definition()}, "remotes": map[string]any{"work": map[string]any{"url": "https://example.invalid/mcp"}}, "selectedRemote": "work"})
	contains(t, b.run("list").stderr, "the remote work cannot be used")
	equal(t, b.run("remove", "files").status, 1)
	equal(t, output(t, b.run("remove", "files", "--local")), "removed files")
	equal(t, output(t, b.run("remote", "off")), "using this machine's own servers")
	equal(t, b.run("list").status, 0)
}
