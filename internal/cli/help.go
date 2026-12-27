package cli

import (
	"fmt"
	"io"
	"os"
)

const (
	docs   = "https://github.com/arocomputer/tap/tree/main/docs"
	issues = "https://github.com/arocomputer/tap/issues"
)

// topic is the help for one command: how to call it, what it does, examples first and then
// its flags. group places it in the full help; page is its page in the docs.
type topic struct {
	name, group, summary, page string
	usage                      []string
	about                      string
	examples                   []string
	flags                      [][2]string
}

// topics lists the commands in the order the full help shows them.
var topics = []topic{
	{name: "connect", group: "Servers", summary: "point your coding agents at tap", page: "install.md#connect-your-agent",
		usage: []string{"tap connect [AGENT...]"},
		about: "Runs each coding agent's own command to add tap as an MCP server, and reports what\n" +
			"it found. With no AGENT it connects every agent it finds on this machine; AGENT is\n" +
			"claude, codex, opencode, copilot or vscode, or several of them. Only the agent's own command writes the\n" +
			"agent's config, and an agent that already has tap is left as it is.",
		examples: []string{"tap connect                 # every agent on this machine", "tap connect claude", "tap connect codex opencode"}},
	{name: "import", group: "Servers", summary: "bring over the servers your agents already have", page: "servers.md#bringing-over-an-agents-servers",
		usage: []string{"tap import [SOURCE...] [--dry-run] [--force]"},
		about: "Reads the MCP servers that coding agents keep in their own configs and adds them to tap.\n" +
			"With no SOURCE it looks in every place it knows. SOURCE is claude, codex, opencode, copilot,\n" +
			"cursor, vscode, or the path of a config file. The agents' files are only read, never changed.\n" +
			"Check the servers with tap list, then take them out of the agents' configs and leave tap.",
		examples: []string{"tap import --dry-run        # see what would be added", "tap import                  # add them", "tap import codex", "tap import ./team/mcp.json"},
		flags: [][2]string{{"-n, --dry-run", "show what would be added and add nothing"}, {"-f, --force", "replace servers tap already has under the same name"},
			{"    --json", "print what was found as JSON"}}},
	{name: "add", group: "Servers", summary: "add a server", page: "servers.md#adding-servers",
		usage: []string{"tap add NAME URL [--header KEY=VALUE]... [--bearer-token-env VARIABLE]", "tap add NAME [--env KEY=VALUE]... [--cwd DIR] -- COMMAND [ARGUMENT...]"},
		about: "Adds a server by its address, or by the command that starts it: everything after -- is\n" +
			"the command. Adding a name tap already has replaces that server. ${NAME} in a header or\n" +
			"a variable is read from the environment of the agent that uses the server.",
		examples: []string{"tap add docs https://docs.example.com/mcp", "tap add issues https://issues.example.com/mcp --bearer-token-env ISSUES_TOKEN",
			"tap add files -- npx -y @modelcontextprotocol/server-filesystem ~/notes", "tap add db --env DATABASE_URL='${DATABASE_URL}' --cwd ~/code/app -- node mcp/server.mjs"},
		flags: [][2]string{{"    --about TEXT", "tell agents what it is for (default: tap works it out)"},
			{"    --header KEY=VALUE", "send this header with every request; repeat for more"},
			{"    --bearer-token-env VARIABLE", "send the token held in this environment variable"},
			{"    --env KEY=VALUE", "set this variable for the command; repeat for more"}, {"    --cwd DIR", "start the command in this directory (default: the agent's)"},
			{"    --shared", "let all agents use one process of the command"},
			{"    --keep-running", "start it before it is needed and never stop it for being idle"},
			{"    --idle-timeout-ms N", "stop the command after this long unused; it starts again when needed"},
			{"    --allow-tool PATTERN", "offer only matching tools; quote globs like 'read_*'; repeat for more"},
			{"    --deny-tool PATTERN", "never offer the tools that match; repeat for more"}}},
	{name: "remove", group: "Servers", summary: "remove a server", page: "servers.md#adding-servers",
		usage: []string{"tap remove NAME"}, about: "Removes a server from tap, with any sign-in saved for it.",
		examples: []string{"tap remove docs"}},
	{name: "list", group: "Servers", summary: "check the servers: their tools, purpose and problems", page: "cli.md#list",
		usage: []string{"tap list [NAME] [--cached] [--json]"},
		about: "Asks every server for its tools and prints how many it has and what agents are told it\n" +
			"is for, or why it could not be used. It says when a server changed what a tool does.",
		examples: []string{"tap list", "tap list github", "tap list --cached   # what tap last saw, without asking"},
		flags:    [][2]string{{"    --cached", "print what tap has saved, without asking the servers"}, {"    --json", "print the servers as JSON"}}},
	{name: "describe", group: "Servers", summary: "say what a server is for, in your words", page: "servers.md#descriptions",
		usage: []string{"tap describe NAME [TEXT]", "tap describe NAME --clear"},
		about: "Every session begins with a line for each server that tells the agent what it is for. tap\n" +
			"takes it from the server, or from the names of its tools. TEXT replaces that; --clear\n" +
			"goes back to it. With only NAME, prints the line as it is.",
		examples: []string{"tap describe linear \"issues and projects of the app team\"", "tap describe linear --clear"},
		flags:    [][2]string{{"    --clear", "use tap's own description again"}}},
	{name: "auth", group: "Servers", summary: "sign in to a server", page: "servers.md#signing-in",
		usage: []string{"tap auth NAME [--client-id ID] [--port PORT] [--no-browser] [--local]", "tap auth NAME --remove [--local]"},
		about: "Signs in to a server through your browser and saves the result, so your agents can use\n" +
			"the server without asking again. tap renews the sign-in by itself while it can. With a\n" +
			"remote selected, the browser opens here and the remote keeps the sign-in.",
		examples: []string{"tap auth linear", "tap auth linear --no-browser", "tap auth github --client-id Iv1.abc123 --port 8765", "tap auth linear --remove"},
		flags: [][2]string{{"    --client-id ID", "an app you registered with the provider, for those that need one"},
			{"    --client-secret-file FILE", "that app's secret, read from a file (- for standard input)"},
			{"-p, --port PORT", "the callback port (for providers that need a registered address)"},
			{"    --no-browser", "print the page's address instead of opening it"},
			{"    --remove", "forget the sign-in"}}},
	{name: "search", group: "Tools", summary: "preview the tool search your agent gets", page: "cli.md#search",
		usage: []string{"tap search QUERY... [--server NAME] [--limit N] [--json]", "tap search --server NAME"},
		about: "Prints the tools that best match the query, with the id to call each by. With --server\n" +
			"and no query, it lists that server's tools. It answers from the tool lists tap has saved.",
		examples: []string{"tap search create issue", "tap search screenshot --limit 3", "tap search --server github", "tap search read file --json   # exactly what an agent gets"},
		flags: [][2]string{{"    --server NAME", "look only in this server"}, {"    --limit N", "how many tools to print, up to 25 (default 8)"},
			{"    --refresh", "ask the servers for their tools first"}, {"    --json", "print what an agent gets, as JSON"}}},
	{name: "inspect", group: "Tools", summary: "print one tool's whole contract", page: "cli.md#search",
		usage: []string{"tap inspect SERVER.TOOL"}, about: "Prints a tool's description and its input and output schemas, as JSON.",
		examples: []string{"tap inspect github.issue_write"}},
	{name: "call", group: "Tools", summary: "call a tool", page: "cli.md#call",
		usage: []string{"tap call SERVER.TOOL [KEY=VALUE]... [--args JSON] [--json]"},
		about: "Calls a tool by the id that search prints. Give arguments as KEY=VALUE strings, as JSON\n" +
			"with --args, or both: a KEY=VALUE replaces the same key in the JSON. Use JSON for\n" +
			"numbers, booleans, arrays and objects.",
		examples: []string{`tap call files.read_text_file path="$HOME/notes/todo.md"`, `tap call issues.create --args '{"title": "Login fails", "labels": ["bug"]}'`, "tap call db.query --args - < query.json"},
		flags:    [][2]string{{"    --args JSON", "the arguments as a JSON object (- reads standard input)"}, {"    --json", "print the tool's whole result as JSON"}}},
	{name: "pin", group: "Tools", summary: "give agents a tool directly, beside search and call", page: "servers.md#pinned-tools",
		usage: []string{"tap pin [SERVER.TOOL...]"},
		about: "Offers tools to this machine's agents under names of their own, for the few that are used\n" +
			"all the time or that your agent should ask about by name. Each one's schema is loaded into\n" +
			"every session. With no tool, lists the ones that are pinned.",
		examples: []string{"tap pin github.issue_write", "tap pin"}},
	{name: "unpin", group: "Tools", summary: "leave a tool to search and call again", page: "servers.md#pinned-tools",
		usage: []string{"tap unpin SERVER.TOOL..."}, about: "Stops offering tools directly. Agents still find them with search.",
		examples: []string{"tap unpin github.issue_write"}},
	{name: "remote", group: "More than one machine", summary: "use one machine's servers from others", page: "remote.md",
		usage: []string{"tap remote serve [--addr HOST:PORT] [--tls-cert FILE --tls-key FILE]", "tap remote devices", "tap remote revoke DEVICE",
			"tap remote pair NAME https://HOST:PORT [--role execution|admin]", "tap remote use NAME", "tap remote off", "tap remote status", "tap remote list", "tap remote remove NAME"},
		about: "On the machine that has the servers, serve lets paired devices use them for as long as it\n" +
			"runs; devices and revoke manage who may. On another machine, pair trusts that one: compare\n" +
			"the fingerprint it shows, then type its code. Pairing also selects it; use, off and status\n" +
			"choose between remotes and this machine's own servers. An execution device can use tools;\n" +
			"an admin device can also change servers and sign in to them.",
		examples: []string{"tap remote serve --addr 0.0.0.0:8443", "tap remote pair home https://tap-host:8443", "tap remote off", "tap remote use home"},
		flags: [][2]string{{"    --addr HOST:PORT", "where serve listens (default 127.0.0.1:8443, this machine only)"}, {"    --tls-cert FILE, --tls-key FILE", "serve with this certificate; devices trust exactly it"},
			{"    --role execution|admin", "what the paired device may do (default execution)"}}},
	{name: "daemon", group: "Other", summary: "show or stop the process agents share", page: "how-it-works.md#the-daemon",
		usage: []string{"tap daemon status [--json]", "tap daemon stop"},
		about: "Agents share connections and tool lists through one background process. It starts with the\n" +
			"first agent and ends five minutes after the last. Stopping it is safe between calls: the\n" +
			"next search or call starts it again. \"tap config set daemon off\" does without it.",
		examples: []string{"tap daemon status", "tap daemon stop"}, flags: [][2]string{{"    --json", "print the status as JSON"}}},
	{name: "config", group: "Other", summary: "show or change tap's settings", page: "settings.md",
		usage: []string{"tap config [NAME] [--json]", "tap config set NAME VALUE", "tap config unset NAME"},
		about: "Shows each setting, its value and where the value comes from. set keeps a value in the\n" +
			"config; unset goes back to the default. Settings are this machine's, not a remote's.",
		examples: []string{"tap config", "tap config set callLog on", "tap config unset callLog"},
		flags:    [][2]string{{"    --json", "print the settings as JSON"}}},
	{name: "path", group: "Other", summary: "print the config file tap reads", usage: []string{"tap path"}, page: "servers.md#the-config-file",
		about: "Prints the config file. Set TAP_CONFIG to use another."},
	{name: "version", group: "Other", summary: "print the version", usage: []string{"tap version"}, page: "install.md"},
	{name: "help", group: "Other", summary: "show help for tap or one command", usage: []string{"tap help [COMMAND]"}, page: "cli.md"},
}

func find(name string) *topic {
	for i := range topics {
		if topics[i].name == name {
			return &topics[i]
		}
	}
	return nil
}

type printer struct {
	w    io.Writer
	bold bool
}

func styled(w io.Writer) bool {
	return terminal(w) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

func (p printer) heading(text string) {
	if p.bold {
		text = "\033[1m" + text + "\033[0m"
	}
	fmt.Fprintln(p.w, text)
}

func (p printer) rows(rows [][2]string) {
	width := 0
	for _, row := range rows {
		width = max(width, len(row[0]))
	}
	for _, row := range rows {
		fmt.Fprintf(p.w, "  %-*s  %s\n", width, row[0], row[1])
	}
}

const pitch = "one MCP server that stands in for all of yours."

// brief is what tap prints when a person runs it bare in a terminal: what it is, how to
// start, and where the rest is.
func brief(w io.Writer, version string) {
	p := printer{w, styled(w)}
	fmt.Fprintf(w, "tap %s: %s\n\n", version, pitch)
	fmt.Fprint(w, "Your agent starts tap and loads two tools, search and call, instead of every\n"+
		"tool from every server. Started by an agent, tap serves MCP. Here, it shows this.\n\n")
	p.heading("Start here")
	p.rows([][2]string{
		{"tap connect", "point your coding agents at tap"},
		{"tap import", "bring over the servers your agents already have"},
		{"tap add docs https://docs.example.com/mcp", "or add one yourself"},
		{"tap list", "check that they connect"},
		{"tap search create issue", "see what your agent would find"},
	})
	fmt.Fprintln(w, "\nImport copies servers without changing agent configs. Check them with tap list, then\nremove their original agent entries and start a new session to load tap.")
	fmt.Fprintf(w, "\nRun \"tap help\" for every command, or \"tap help COMMAND\" for one.\nDocs: %s\n", docs)
}

// full is the whole reference: every command by group, the flags they share, and the
// environment tap reads.
func full(w io.Writer, version string) {
	p := printer{w, styled(w)}
	fmt.Fprintf(w, "tap %s: %s\n\n", version, pitch)
	p.heading("Usage")
	p.rows([][2]string{{"tap", "serve MCP over stdio; this is what an agent starts"}, {"tap COMMAND [ARGUMENT...] [FLAG...]", "everything else"}})
	fmt.Fprintln(w)
	p.heading("Examples")
	for _, example := range []string{"tap connect", "tap import", "tap add docs https://docs.example.com/mcp", "tap add files -- npx -y @modelcontextprotocol/server-filesystem ~/notes",
		"tap list", "tap search create issue", `tap call files.read_text_file path="$HOME/notes/todo.md"`} {
		fmt.Fprintln(w, "  "+example)
	}
	group := ""
	rows := [][2]string{}
	flush := func() {
		if len(rows) > 0 {
			fmt.Fprintln(w)
			p.heading(group)
			p.rows(rows)
			rows = rows[:0]
		}
	}
	for _, t := range topics {
		if t.group != group {
			flush()
			group = t.group
		}
		rows = append(rows, [2]string{t.name, t.summary})
	}
	flush()
	fmt.Fprintln(w)
	p.heading("Flags")
	p.rows([][2]string{{"-h, --help", "show help for tap or for a command"}, {"    --version", "print the version"},
		{"    --json", "print JSON instead of text (import, list, search, call, daemon, config)"},
		{"    --local", "use this machine's servers while a remote is selected"}})
	fmt.Fprintln(w)
	p.heading("Environment")
	p.rows([][2]string{{"TAP_CONFIG", "the config file (default ~/.tap/servers.json)"},
		{"TAP_DAEMON", "off to run servers in each agent's own tap"}, {"NO_COLOR", "set to print help without bold headings"}})
	fmt.Fprintf(w, "\nRun \"tap help COMMAND\" for a command's examples and flags.\nDocs:   %s\nIssues: %s\n", docs, issues)
}

func explain(w io.Writer, t *topic) {
	p := printer{w, styled(w)}
	p.heading("Usage")
	for _, line := range t.usage {
		fmt.Fprintln(w, "  "+line)
	}
	if t.about != "" {
		fmt.Fprintln(w, "\n"+t.about)
	}
	if len(t.examples) > 0 {
		fmt.Fprintln(w)
		p.heading("Examples")
		for _, example := range t.examples {
			fmt.Fprintln(w, "  "+example)
		}
	}
	if len(t.flags) > 0 {
		fmt.Fprintln(w)
		p.heading("Flags")
		p.rows(t.flags)
	}
	fmt.Fprintf(w, "\nDocs: %s/%s\n", docs, t.page)
}

// nearest returns the candidate closest to word, if one is close enough to be what was meant.
func nearest(word string, candidates []string) string {
	best, score := "", max(1, len(word)/3)+1
	for _, candidate := range candidates {
		if d := distance(word, candidate); d < score {
			best, score = candidate, d
		}
	}
	return best
}

// distance is the number of single-character edits between two words.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		previous := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			previous, row[j] = row[j], min(row[j]+1, row[j-1]+1, previous+cost)
		}
	}
	return row[len(b)]
}
