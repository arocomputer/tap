# Servers

tap keeps its servers in `~/.tap/servers.json`. Set `TAP_CONFIG` to use another file. With a
[remote](remote.md) selected, the commands on this page change that machine's servers, and paths
and variables are that machine's; add `--local` to work with this one's.

## Bringing over an agent's servers

If your agents already have MCP servers, `tap import` adds them to tap in one step:

```sh
tap import --dry-run     # see what would be added
tap import               # add them
```

```text
From Claude Code (/home/you/.claude.json)
  added github (http)
  added files (stdio)
  skipped legacy: it uses the sse transport, and tap speaks Streamable HTTP
From Codex (/home/you/.codex/config.toml)
  has files already
  added db (stdio)
```

With no argument it reads every place it knows:

| Agent | Files |
| --- | --- |
| Claude Code (`claude`) | `~/.claude.json`, with the servers of the project you are in, and `./.mcp.json` |
| Codex (`codex`) | `~/.codex/config.toml` |
| OpenCode (`opencode`) | `~/.config/opencode/opencode.json` or `.jsonc`, and `./opencode.json` or `.jsonc` |
| Copilot (`copilot`) | `~/.copilot/mcp-config.json` |
| Cursor (`cursor`) | `~/.cursor/mcp.json` |
| VS Code (`vscode`) | your user profile's `mcp.json`, and `./.vscode/mcp.json` |

The home-level paths follow `CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `COPILOT_HOME` and
`XDG_CONFIG_HOME` when set, as the agents themselves do.

Name one or more agents to read only those, or give the path of any config file with an
`mcpServers`, `servers` or `mcp` table: `tap import codex`, `tap import ./team/mcp.json`.
These are the locations tap checks, not every location an agent can use. For a config outside
those locations, such as a nested project config, pass the file path explicitly.

tap only reads those files. Afterwards, take the servers out of each agent's config yourself and
leave tap there (see [Install](install.md#connect-your-agent)), so the agent loads two tools.

- A server tap already has under the same name is left alone unless you pass `--force`.
- Values are copied as written, including tokens. To keep one out of tap's config, put it in an
  environment variable and write `${NAME}` in its place.
- Agent-specific substitutions such as OpenCode's `{env:NAME}` are copied unchanged, not
  translated. Change them to tap's `${NAME}` syntax in `headers` or `env` after importing.
- Saved OAuth sign-ins are not imported. Run `tap auth NAME` for servers that need sign-in;
  check custom agent options such as timeouts and tool permissions separately.
- A name with a dot is imported with a dash, since tool ids are `server.tool`.
- Servers that are turned off, that use the older SSE transport, or that are tap itself are
  skipped, each with its reason.
- With a remote selected, `tap import` needs `--local`: one machine's commands and paths would
  not work on another.

## Adding servers

A server at an address (Streamable HTTP):

```sh
tap add linear https://mcp.linear.app/mcp
tap add issues https://issues.example.com/mcp --bearer-token-env ISSUES_TOKEN
tap add search https://search.example.com/mcp --header "X-Client=tap"
```

A server that is a command: everything after `--` is the command.

```sh
tap add files -- npx -y @modelcontextprotocol/server-filesystem ~/notes
tap add db --env DATABASE_URL='${DATABASE_URL}' --cwd ~/code/app -- node mcp/server.mjs
```

The single quotes keep `${DATABASE_URL}` as it is, so tap reads the variable when it starts the
server and the secret stays out of the config. Variables come from the environment of the agent
that uses the server, not from the shell where you run `tap add`.

| Flag | Meaning |
| --- | --- |
| `--about TEXT` | What agents are told it is for; see [Descriptions](#descriptions) |
| `--header KEY=VALUE` | Send this header with every request. Repeat for more |
| `--bearer-token-env NAME` | Send the token in this variable |
| `--env KEY=VALUE` | Set this variable for the command. Repeat for more |
| `--cwd DIR` | Start the command here instead of in the agent's directory |
| `--shared` | Let all agents use one process of the command |
| `--keep-running` | Start it before it is needed, and never stop it for being idle |
| `--idle-timeout-ms N` | Stop the command after this long unused |
| `--allow-tool PATTERN`, `--deny-tool PATTERN` | See [Limiting tools](#limiting-tools) |

Adding a name tap already has replaces that server. `tap remove NAME` removes one. Names hold no
dots, since a tool's id is `server.tool`.

## Descriptions

Each session begins with a line for every server, so the agent knows what it is for:

```text
- linear: issues, projects, teams
```

tap makes the line from what the server says about itself. When it says nothing, tap uses what its
tools do or act on. `tap list` shows the lines. To replace one:

```sh
tap describe linear "issues and projects of the app team"
tap describe linear --clear        # back to tap's own
```

Yours is worth writing when you have two servers of one kind, or when the agent does not think of a
server you expect it to use. New sessions see the change.

## Signing in

Many servers have you sign in instead of pasting a token. Add the server, then sign in once:

```sh
tap add linear https://mcp.linear.app/mcp
tap auth linear
```

Your browser opens the provider's page. tap saves the sign-in and renews it while the provider
allows that. Agents that are already running can use the server at their next request.

- **No browser on this machine:** `tap auth NAME --no-browser` prints the page's address. The
  browser must be able to reach this machine at `127.0.0.1` when it is done.
- **The provider does not let tap register itself:** create an app there with the redirect address
  `http://127.0.0.1:PORT/callback`, and run `tap auth NAME --client-id ID --port PORT`. If the app
  has a secret, add `--client-secret-file FILE`.
- **Signing out:** `tap auth NAME --remove`. `tap remove NAME` does so too. Neither revokes the
  tokens at the provider.

Sign-ins are in `servers.json.auth.json` beside the config, readable only by you. Each belongs to
the address it was given for. A server with a `bearerTokenEnv` or an `Authorization` header uses
that instead.

## Pinned tools

An agent finds most tools with `search`. For the few it uses all the time, you can offer the tool
itself, next to `search` and `call`:

```sh
tap pin github.issue_write         # agents see it as github_issue_write
tap pin                            # list them
tap unpin github.issue_write
```

A pinned tool has its own name, schema and read-only or destructive hints, so your agent can ask
about it, or be told to allow it, by itself. Its schema is loaded into every new session: keep the
list short.

## Approving calls

Your agent decides when to ask you, not tap. To an agent that approves by tool name, everything
that is not pinned is one tool, `call`:

- Allow `search` and `call`, or run the agent with full access, to work without questions.
- Leave `call` to be asked about, and pin and allow the tools you trust, to be asked about the rest.

A hook in the agent can read the tool's id from the call's arguments. For what must never happen,
use a policy: it holds whatever the agent allows.

## Limiting tools

```sh
tap add issues https://issues.example.com/mcp --allow-tool 'get_*' --allow-tool 'list_*'
tap add db --deny-tool 'delete_*' -- node db-server.mjs
```

With `--allow-tool`, only the tools that match exist as far as agents can tell. The tools that match
a `--deny-tool` never do; deny wins. Patterns match the tool's name without its server and take `*`,
`?` and `[abc]`. Tools with a `/` in their name are never offered.

This limits what goes through tap. An agent with a shell and your user's permissions can edit the
config itself.

## The config file

Commands edit this file, and you can too. A change applies to the next request.

```json
{
  "servers": {
    "docs": {
      "type": "http",
      "url": "https://docs.example.com/mcp",
      "headers": { "X-Client": "tap" },
      "bearerTokenEnv": "DOCS_TOKEN",
      "about": "the handbook and the API reference"
    },
    "files": {
      "type": "stdio",
      "command": ["node", "server.mjs"],
      "cwd": "~/code/files",
      "env": { "API_KEY": "${API_KEY}" },
      "policy": { "allow": ["read_*"], "deny": ["read_secret"] }
    }
  },
  "pins": ["files.read_text"]
}
```

| Key | For | Meaning |
| --- | --- | --- |
| `type` | both | `http` or `stdio`; may be left out |
| `about` | both | What agents are told it is for |
| `keepRunning` | both | Start it early and never stop it for being idle |
| `policy` | both | `allow` and `deny`, lists of patterns |
| `url` | http | The server's address. It may not redirect |
| `headers` | http | Headers to send |
| `bearerTokenEnv` | http | The variable that holds a bearer token |
| `command` | stdio | The command and its arguments, as a list |
| `cwd` | stdio | The directory to start in |
| `env` | stdio | Variables to add |
| `shared` | stdio | One process for all agents |
| `idleTimeoutMs` | stdio | How long it runs unused, instead of the [setting](settings.md) |

`${NAME}` in `headers` and `env` is replaced by that variable, or by nothing when it is not set.
`command` and `cwd` may start with `~`.

A key tap does not know is an error, so that a misspelled `bearerTokenEnv` does not connect without
its token. A server that is defined wrongly is left out, and `tap list` says why; the others work.