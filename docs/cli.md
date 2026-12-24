# Command line

An agent runs `tap` with no arguments, and gets an MCP server. The commands are for you.

| Command | Does |
| --- | --- |
| `tap connect [AGENT...]` | Point your coding agents at tap ([Install](install.md#connect-your-agent)) |
| `tap import [SOURCE...]` | Copy the servers your agents already have ([Servers](servers.md#bringing-over-an-agents-servers)) |
| `tap add NAME URL` | Add a server at an address |
| `tap add NAME -- COMMAND [ARGUMENT...]` | Add a server that is a command |
| `tap remove NAME` | Remove a server, with its sign-in |
| `tap list [NAME]` | Check the servers |
| `tap describe NAME [TEXT]` | See or replace what agents are told a server is for |
| `tap auth NAME` | Sign in to a server |
| `tap search QUERY...` | Find tools, as an agent does |
| `tap inspect SERVER.TOOL` | Print one tool's description and schemas |
| `tap call SERVER.TOOL [KEY=VALUE]...` | Call a tool |
| `tap pin [SERVER.TOOL...]` | Give agents a tool directly, or list the ones they have |
| `tap unpin SERVER.TOOL...` | Undo that |
| `tap remote ...` | Use one machine's servers from others ([Remote](remote.md)) |
| `tap daemon status`, `tap daemon stop` | Show or stop the process agents share |
| `tap config` | Show or change the [settings](settings.md) |
| `tap path` | Print the config file tap reads |
| `tap version` | Print the version |

`tap help COMMAND` shows a command's flags and examples.

Flags go anywhere among a command's arguments, as `--flag value` or `--flag=value`. Everything
after `--` is taken as it is. With a [remote](remote.md) selected, the commands that work with
servers use the remote's; `--local` uses this machine's.

## Output

What you asked for goes to standard output, and everything else, such as errors and hints, to
standard error. Use `--json` in scripts; the text may change.

| Exit code | Meaning |
| --- | --- |
| `0` | It did what you asked |
| `1` | It failed: a server could not be reached, a tool reported an error, a name does not exist |
| `2` | It was called wrongly, and nothing was changed |

## List

`tap list` asks every server for its tools and shows how many it has and what agents are told it is
for, or why it cannot be used:

```text
$ tap list
context7  2 tools   up-to-date documentation and code examples for libraries
github    41 tools  issues, pull requests, repositories
linear    unavailable: needs you to sign in: run "tap auth linear"
```

`tap list --cached` prints what tap last saw, without asking.

## Search

```text
$ tap search library docs --limit 1
context7.query-docs
  Use this whenever you write code that uses a library, framework, SDK, API, CLI tool, or cloud service, or answer a question about one, even when you are confide…
(1 more; use other words or a higher --limit)
```

It prints one line for each tool. `--json` prints exactly what an agent gets, with input schemas.
`--server NAME` looks in one server only, and lists its tools when there is no query. Like an
agent, it answers from the lists tap has; `--refresh` asks the servers first.

## Call

```sh
tap call context7.resolve-library-id libraryName=react query="how do effects work"
tap call issues.create --args '{"title": "Login fails", "labels": ["bug"]}'
tap call db.query --args - < query.json
```

`KEY=VALUE` always gives a string. Use `--args` for numbers, booleans, lists and objects. tap does
not expand `~` in arguments; your shell expands `"$HOME/notes"`.

The tool's text is printed; `--json` prints the whole result. When the tool reports an error, its
text is still printed and the command exits 1.