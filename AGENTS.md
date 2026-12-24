# Working on tap

## Commands

- `./x check` (the default) checks Go formatting, vet, build, race tests and release packaging without rewriting sources.
- `./x package-check` builds and verifies all four release archives and the formula tooling offline.
- `./x --help` lists targets; `./x test` and `./x build` forward Go arguments.

- `go build -o tap ./cmd/tap` builds the binary (Go 1.26 or newer).
- `go test ./...` runs the offline unit and black-box suites; TestMain builds tap and its fixture once.
- `go test -race ./...` checks concurrent registry, config and remote behavior (also run in CI).
- `go vet ./...` checks the Go code.
- `gofmt -l .` must print nothing.
- `./tap` serves MCP over stdio.
- `./tap help` prints CLI usage.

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
  arocomputer/homebrew-tap; the release workflow writes it with `.github/release/formula.sh`.
- `.github/release/`: `release.sh` (review the notes, then dispatch Actions after CI passes),
  `changelog.sh` (the release commit's notes; never edit `CHANGELOG.md` by hand),
  `package.sh` (build archives), and the formula generator, PR helper and offline tests.
- `assets/`: the logo, wordmark and lockup SVGs in black and white; see `assets/README.md`.

Release packaging needs Python 3 and `sha256sum` or `shasum` as well as Go. Run
`TAG=vX.Y.Z .github/release/package.sh [DIR]` from the root to build archives and
`checksums.txt` in `DIR` (default `dist`), without publishing. `./x package-check`
builds into a temporary directory by default; `TAG=vX.Y.Z TAP_PACKAGE_DIR=DIR
./x package-check` verifies existing artifacts instead. CI checks the exact archives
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
