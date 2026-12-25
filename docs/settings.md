# Settings

tap works without settings.

```text
$ tap config
deadlineMs      5000    default  how long an agent waits for a server to connect and list its tools
idleTimeoutMs   300000  default  how long a server nobody uses keeps running
searchMaxBytes  8192    default  how large a search result may be
callLog         off     default  keep a log of which tools were called, without their arguments
daemon          on      default  share servers between agents through one background process
```

```sh
tap config set callLog on
tap config unset callLog       # back to the default
```

A change applies to the next request, also in sessions that are running. `daemon` alone is read
when an agent starts.

| Setting | Takes | Notes |
| --- | --- | --- |
| `deadlineMs` | 1 or more | A server that needs longer goes on starting, and is there for the next search. A tool call has no limit |
| `idleTimeoutMs` | 0 to 86400000 | For servers started after the change. A command can have [its own](servers.md#the-config-file) |
| `searchMaxBytes` | 1024 to 16777216 | A tool looked up by id is always given whole |
| `callLog` | `on`, `off` | Written to `servers.json.calls.jsonl` beside the config: the time, tool, agent, outcome and duration of each call. Never arguments or results |
| `daemon` | `on`, `off` | Off, each agent runs its own servers. `TAP_DAEMON=off` does so for one agent |

They are kept in the config file, under `settings`:

```json
{
  "servers": {},
  "settings": { "callLog": true, "deadlineMs": 10000 }
}
```

tap refuses a config with a setting it does not know. The settings are this machine's. For the
servers of a [remote](remote.md), those of the machine that runs them apply.

## Coming from tap 1

The settings `start`, `references`, `searchLimit` and `retryAfterMs` are gone. tap ignores them in
an older config, and the next edit removes them. A server with `"start": "start"` becomes one with
`"keepRunning": true`.