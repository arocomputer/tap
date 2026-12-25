# How it works

```text
You: "Which builds failed on Cloudflare?"
  → the agent sees "cloudflare" among tap's services
  → search({"query": "failed builds", "server": "cloudflare"})
  → call({"tool": "cloudflare.list_builds", "arguments": {"status": "failed"}})
```

## What an agent loads

An agent's session begins with tap's instructions, which name your services and what each is for,
and two tools. Together they take about 1,500 bytes with five services. The names are repeated in
the description of `search`, for agents that do not show instructions.

These texts are read once, when the session starts, and do not change during it, so an agent's
prompt cache stays good. Search always uses the current config: a server you add now is found by
sessions that are already running, though only new ones name it at the start.

Both tools ask Claude Code to keep them loaded. It otherwise puts MCP tools away until it searches
for them, which would add a search before the search.

## Search

`search` takes any of these:

| Argument | Gives |
| --- | --- |
| `query` | The tools that match best, up to `limit` (8 by default, 25 at most) |
| `server` | Only that server's tools; alone, all of them |
| `ids` | Those tools in full, with output schemas and the server's own notes on using them |
| nothing | The services, with how many tools each has and what is wrong with those that fail |

The best three matches come with their input schemas, so most of the time the next step is the
call. The rest come as one line each. A result stays under 8 KB unless you
[change that](settings.md); `more` says how many matches were left out, and a schema that does not
fit is given for `ids`, whatever its size.

Matching is by words: a tool's name, server, title, description and parameters, with plurals,
`camelCase` and one-letter typos taken care of. There is no model and nothing is sent anywhere.
It does not know that "notify the team" may mean `slack.post_message`; an agent finds that by
looking at the server.

## Call

tap checks a call before any server sees it: that the tool exists, that
[your policy](servers.md#limiting-tools) allows it, and that the arguments fit its input schema.
An agent that got the arguments wrong is told which one, and given the schema.

The result is passed on as the server gave it. `_meta.tap` adds the tool that ran and its
`readOnlyHint` and `destructiveHint`, which lets a hook in your agent tell one call from another.

**A call is made once.** When the connection fails during one, the agent is told that the outcome
is unknown and to check before trying again, because the work may have been done. The one
exception is a server that says it does not know the session, as it does after a restart: it
refused the call without looking at it, so tap opens a new session and sends the call there.

A failed call begins with one of these codes, also in `_meta.tap.code`:

| Code | Meaning |
| --- | --- |
| `unknown_server`, `unknown_tool` | There is none by that name; close ones are suggested |
| `invalid_arguments` | They do not fit; nothing was called |
| `not_allowed` | Your policy denies the tool |
| `schema_unavailable` | The tool's schema cannot be checked, for example because it refers to another address |
| `server_unavailable` | The server did not start or answer; nothing was called |
| `call_outcome_unknown` | The call was sent and no result came back |
| `input_required` | The server asked for something in the middle of the call, which tap cannot pass on |
| `too_many_tools` | The search covers too many tools; name one server |

An error that the tool itself reports is passed on as it is.

## When servers run

No server is started when an agent starts. tap remembers each server's tools, also between runs,
and searches those. A server starts when:

- one of its tools is called,
- tap has never seen its tools and a search needs them, or
- you run `tap list`, or `tap search --refresh`.

It stops after five minutes without use. `tap add --keep-running` starts a server early and leaves
it up, for one that is slow to start and used all the time.

A search waits five seconds for a server it must start, then answers without it and says so. The
server goes on starting, for up to a minute, and the next search finds it.

While a server runs, tap checks its list again when it is more than a minute old, in the
background, and at once when the server says its tools changed. The list of a server that is not
running may be out of date: a call to a tool that is missing from it, or whose arguments do not
fit it, asks the server again before failing. `tap list` says when a server changed the definition
of a tool it already had.

## The daemon

Agents do not talk to your servers directly. Each one starts `tap`, which passes its requests to
one background process: the daemon. It starts with the first agent, ends five minutes after the
last, and only your user can reach it. `tap daemon status` shows it.

What agents share is up to the kind of server:

- **Servers at an address** are shared: one connection and one sign-in for all agents that use the
  same credentials.
- **Commands** run once for each agent session, in that agent's directory and with its environment,
  and end with it. Many keep something that belongs to one user of them, such as an open browser
  page. `tap add --shared` lets all agents use one process, for a server that is safe to share.

An agent whose daemon stops starts another at its next request. Each version of tap uses a daemon
of its own, so an update does not disturb agents that are running. Where no daemon can run, tap
says why and runs the servers in its own process; `tap config set daemon off` always does that.

## Limits

- tap passes on tools, not resources, prompts, sampling or elicitation. Connect a server directly
  if you need those.
- Servers are reached over stdio or Streamable HTTP, not the older SSE transport.
- One message from a server may be 16 MiB, and so may one server's whole tool list.