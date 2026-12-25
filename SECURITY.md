# Security

Report vulnerabilities through [GitHub private vulnerability reporting](https://github.com/arocomputer/tap/security/advisories/new)
for `arocomputer/tap`.

tap runs the commands in its config as you. That a configured command has your permissions is how
it is meant to work, not a vulnerability. Add only servers you trust.

## What tap protects

- **Policy.** `allow` and `deny` are checked by tap on every search and call, whatever the agent
  allows. tap is not a sandbox: an agent that can run commands as you can also edit the config.
- **Approval** belongs to the agent. Allowing `call` allows every tool the policy leaves, including
  ones that destroy things. [Pin a tool](docs/servers.md#approving-calls) to approve it by itself.
  A server's own read-only and destructive hints are passed on and are only its claims.
- **What servers say** is untrusted. The words that describe a server at the start of a session are
  cut to a short phrase in plain characters, and your own replace them. Descriptions and results
  reach the agent as the server wrote them, and the agent is told that they are data. tap records
  when a server changes the definition of a tool, and `tap list` says so.
- **Calls** are checked against the tool's schema first, and an address in a schema is never
  fetched. A call that may have been made is not repeated.
- **Credentials** go only to the address they were set up for: tap follows no redirect to another
  host. Sign-ins and device tokens are in files only you can read, and tap refuses a sign-in file
  that others can. Errors do not repeat addresses or arguments, which may hold secrets.
- **The daemon** listens on a socket in a directory only your user can open.

## Files

All are beside the config, `~/.tap/servers.json` by default, and readable only by you.

| File | Holds |
| --- | --- |
| `servers.json.auth.json` | The tokens of your sign-ins. Whoever reads it can act as you on those servers |
| `servers.json.tools.json` | The servers' tool lists and descriptions, no credentials |
| `servers.json.calls.jsonl` | With `callLog` on: which tools were called and when, never arguments or results |
| `servers.json.remote-secrets.json` | The tokens of the remotes this machine is paired with |
| `servers.json.device.key`, `servers.json.device.crt`, `servers.json.devices.json` | On a machine that serves: its identity and its paired devices |

`tap auth NAME --remove` makes tap forget a sign-in at once. Revoke the tokens at the provider to
end them.

## Remotes

`tap remote serve` listens on this machine alone unless you give it another address. It speaks TLS
1.3 with a certificate that devices pin: compare the fingerprint when you pair. A pairing code
works once and for 15 minutes.

An execution device can use every tool the policy allows. An admin device can also add commands,
which run on the serving machine as the user who serves: that is a shell. Revoke a lost device with
`tap remote revoke DEVICE` on the machine that serves; removing the remote on the device does not.

A remote is for one person's machines. All devices share its servers' sign-ins, so do not pair
someone you would not give those to.