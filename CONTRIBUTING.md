# Contributing

Smallness is the point. Prefer the fewest moving parts that solve the problem.
Keep changes focused and write one test for each behavior worth protecting.

Use Go 1.26 or newer and Python 3.9 or newer (standard library only):

```sh
./x setup                 # once per clone: the Git hooks
./x check                 # format, vet, build, race tests and release-tool tests
./x test ./internal/config # focused package tests
./x build -o tap ./cmd/tap # build the CLI
```

`./x` defaults to `check`, which checks formatting without rewriting sources. CI on Linux and
release checks use the same command, including `go test -race ./...`. CI on macOS runs vet, the
build and the race tests, and both are skipped for a change to prose alone; `ci` is the one check `main` requires. `./x --help` lists
targets; `./x format --check`, `./x lint`, `./x test` and `./x build` run individual checks.
Test and build arguments are forwarded to Go.

Tests use local fixtures and temporary configs, without network access or your
own server config. `TestMain` builds tap and the Go MCP fixture once. The tests exercise the CLI
and MCP over stdio, with a local Streamable HTTP peer too. Release notes are written when
releasing.

Set `TAP_CONFIG` to a temporary file when trying config commands manually; never test against
your personal server registry. `TAP_TEST_RACE=1 ./x check` race-builds the black-box subprocesses too.
For CLI text changes, keep `internal/cli/help.go`, the docs and `test/testdata/help.txt` consistent.

Report issues with `tap version` and `tap list` output, what you expected, and
what happened. Remove sensitive values before sharing output.

By contributing, you agree that your contributions are licensed under this
project's MIT license.

Dependabot opens one weekly pull request for dependency and GitHub Actions updates. Review changes and required checks before merging.

## Formula updates

After publication, the release workflow writes the release's formula with
`scripts/release/formula.sh` and commits it to `Formula/tap.rb` in
[arocomputer/homebrew-tap](https://github.com/arocomputer/homebrew-tap), but only
while the release is the latest stable one, so a pre-release or an older tag
never replaces it. The tap installs, tests and audits every formula on each
change. To change the formula, change `formula.sh`; the next release brings it.
`RELEASE_TOKEN` must be able to push to arocomputer/homebrew-tap.
