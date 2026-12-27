#!/bin/sh
# Repository checks shared by contributors and CI; check never rewrites sources.
set -eu
cd "$(dirname "$0")"

# Print supported targets and their argument contracts.
usage() {
    cat <<'EOF'
usage: ./x [command] [args...]
  setup              Point Git at the hooks in .githooks, once per clone
  check              Default; Go formatting, vet, build, race and release tests
  format [--check]   Format Go sources, or check without writing
  package            Build and verify release archives and formula tooling (offline)
  lint               Run go vet
  test [args...]     Forward arguments to go test (default: ./...)
  build [args...]    Forward arguments to go build (default: ./...)
  help | --help | -h Show this help
EOF
}

# Reject invalid arguments before running any command that could write files.
invalid() { usage >&2; exit 2; }

# Hooks are installed per clone, so say when a check runs without them.
hooks_hint() {
    [ -n "${CI-}" ] || [ "$(git config core.hooksPath 2> /dev/null)" = .githooks ] ||
        echo "x: this clone's Git hooks aren't installed; run ./x setup." >&2
}

command=${1-check}
if [ "$#" -gt 0 ]; then shift; fi

case "$command" in
    check|lint|setup|package) [ "$#" -eq 0 ] || invalid ;;
    format)
        [ "$#" -eq 0 ] || { [ "$#" -eq 1 ] && [ "$1" = "--check" ]; } || invalid
        ;;
    help|--help|-h) [ "$#" -eq 0 ] || invalid; usage; exit 0 ;;
esac

case "$command" in
    check)
        hooks_hint
        ./x format --check
        ./x lint
        ./x build
        ./x test -race ./...
        ./x package
        ;;
    package)
        python3 -m unittest discover -s scripts/release -p "test_*.py"
        ;;
    format)
        if [ "${1:-}" = "--check" ]; then
            unformatted=$(gofmt -l .)
            if [ -n "$unformatted" ]; then
                printf 'format these with: gofmt -w %s\n' "$unformatted" >&2
                exit 1
            fi
        else
            gofmt -l -w .
        fi
        ;;
    setup) git config core.hooksPath .githooks; printf 'Hooks installed from .githooks.\n' ;;
    lint) go vet ./... ;;
    test)
        if [ "$#" -eq 0 ]; then set -- ./...; fi
        go test "$@"
        ;;
    build)
        if [ "$#" -eq 0 ]; then set -- ./...; fi
        go build "$@"
        ;;
    *) invalid ;;
esac
