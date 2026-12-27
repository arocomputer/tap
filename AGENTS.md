# Working on tap

## Commands

- `./x setup` installs the Git hooks, once per clone.
- `./x check` (the default) checks Go formatting, vet, build, race tests and release packaging without rewriting sources. CI runs it.
- `./x format`, `./x lint`, `./x build`, `./x test` and `./x package` are its parts; `test` and `build` forward Go arguments, and `./x --help` lists them all.
- `./x build -o tap ./cmd/tap` builds the binary (Go 1.26 or newer). `./tap` serves MCP over stdio; `./tap help` prints CLI usage.
- TestMain builds tap and its fixture once, so the tests need no build first.

Set `TAP_CONFIG` to a temporary file when exercising config commands. Never use
or modify a personal server config for tests.

## Code map

- `cmd/tap/main.go`: process entry point and the link-time version (`dev` by default).
- `internal/server/`: what an agent sees: `search`, `call`, pinned tools and the session-start text.
- `internal/registry/`: the engine: servers and their lifetime (`engine.go`, `instance.go`), tool lists
  (`catalog.go`), descriptions (`about.go`), search and calls. `api.go` holds `Backend`, which the
  engine, the daemon's client and a remote all are.
- `internal/api/`: `Backend` over HTTP, for the daemon and for remotes.
- `internal/daemon/`: the one background process per user, config and version, and its socket.
- `internal/remote/`: serving paired devices over TLS (`host.go`, `device.go`) and using such a host
  (`client.go`).
- `internal/cli/`: the commands; the help texts are in `help.go`.
- `internal/config/`: the config file: servers, settings, pins, remotes, and atomic edits.
- `internal/auth/`: the sign-in for `tap auth`, its owner-only store, and token renewal.
- `internal/agents/`: reads the MCP servers in coding agents' configs, for `tap import` and the
  detection in `tap connect`.
- `internal/discovery/`: offline field-weighted ranking of tools.
- `internal/files/`: private files, locks and atomic replacement.
- `cmd/bench/` and `bench/`: frozen retrieval evaluation and recorded-ranking comparisons.
- `internal/human/`: terminal-safe writer that escapes control characters in text for people.
- `internal/wire/`: ordered JSON, metadata that passes between hops, and inbound byte limits.
- `test/fixture/`: local stdio/HTTP fixture whose flags choose how it behaves.
- `test/*_test.go`: black-box CLI and MCP tests with temporary configs.
- `test/testdata/`: the CLI help snapshot.
- `docs/`: user docs with examples; update them with any user-visible change.
- `install.sh`: the checksum-verified installer. The Homebrew formula lives in
  arocomputer/homebrew-tap; the release workflow writes it with `scripts/release/formula.sh`.
- `scripts/release/`: `release.sh` (review the notes, then dispatch Actions after CI passes),
  `changelog.sh` (the release commit's notes; never edit `CHANGELOG.md` by hand),
  `package.sh` (build archives), and the formula generator, PR helper and offline tests.
- `assets/`: the logo, wordmark and lockup SVGs in black and white; see `assets/README.md`.

Release packaging needs Python 3 and `sha256sum` or `shasum` as well as Go. Run
`TAG=vX.Y.Z scripts/release/package.sh [DIR]` from the root to build archives and
`checksums.txt` in `DIR` (default `dist`), without publishing. `./x package`
builds into a temporary directory by default; `TAG=vX.Y.Z TAP_PACKAGE_DIR=DIR
./x package` verifies existing artifacts instead. CI checks the exact archives
before publication. Native version checks run only for the host platform.

## Conventions

Every session of every agent loads the texts in `internal/server`: `TestSurface` keeps them small.

Use the fewest moving parts. Keep Go and the official MCP Go SDK for both server and clients.
Document public contracts and non-obvious constraints or reasons, especially security
and lifecycle rationale. Omit comments that merely narrate clear names or code.
Update comments and docs when behavior changes.

Write one focused test per behavior change, using `testing`. Tests must be
hermetic and offline. Release notes are written when releasing.
Preserve unrelated changes and never expose secrets.

## Decided

Settled design choices; don't reopen one without a reason it didn't weigh.

- **Agents search tools themselves by now**, so "fewer tools in context" is not why tap exists. One
  list of servers, one sign-in, one policy and one checked call path for all of them is.
- **One daemon per user, `tap` as a thin relay.** A remote is the same daemon on another address.
- **Two tools, `search` and `call`.** Pinned tools are extra and opt-in.
- **No script runtime, no batch tool, no result references.** Harnesses with a script mode already
  fan out through it.
- **Word search, no model.** Look again only if a real catalog shows paraphrases being missed.
- **The agent owns approval; tap owns limits.** tap never asks; its policy holds whatever the agent
  allows.
- **Descriptions come from the server or its tools**, never from a list kept in tap. The user's own
  replace them.
- **A call is made once.** An unknown outcome is said to be unknown.

## Not known

- How tap compares with an agent's own tool search on the same tasks. No independent study exists.
- Sign-in with a real provider that looks clients up instead of registering them; the tests use a
  stand-in. It needs `https://aro.computer/tap/client.json` to be live.

Planned work is in the repository's issues.

## Optimize

What the `optimize` skill from [Aro's plugins](https://github.com/arocomputer/plugins/tree/main/optimize) needs to know about this repository.

- **Contracts:** the texts in `internal/server` that every agent loads, the CLI's output and help, and the config file.
- **Benchmarks:** `go test ./internal/discovery -run '^$' -bench . -benchmem` for ranking, and `go test ./test -run '^$' -bench '^BenchmarkDiscoveryCall$'` for a search and a call end to end.
- **Checks:** `./x check`.
