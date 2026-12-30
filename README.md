<p align="center">
  <picture>
    <source srcset="assets/white/lockup.svg" media="(prefers-color-scheme: dark)">
    <source srcset="assets/black/lockup.svg" media="(prefers-color-scheme: light)">
    <img src="assets/black/lockup.svg" alt="tap" height="48">
  </picture>
</p>
<p align="center">Less noise. Better agents.</p>
<p align="center"><a href="https://github.com/arocomputer/tap/actions/workflows/ci.yml"><img src="https://github.com/arocomputer/tap/actions/workflows/ci.yml/badge.svg" alt="CI"></a></p>

---

tap is one MCP server that stands in for all of yours. You add servers and sign in to them once,
and every coding agent on your machine can use them. Each agent loads two small tools instead of
every tool from every server:

- **`search`** finds a tool in your services and gives its input schema.
- **`call`** runs it.

A session begins with a line for each service, so the agent knows what it can reach:

```text
tap connects you to these services:
- context7: up-to-date documentation and code examples for libraries
- github: issues, pull requests, repositories
- linear: issues and projects of the app team
```

tap writes those lines from what each server says about itself. You can
[replace any of them](docs/servers.md#descriptions). Agents share one background process, so
connections and tool lists are ready for the next one, and a server that is not used is not running.

## Install

One binary for macOS or Linux. The script downloads the release for your machine and checks it
against the release's checksums:

```sh
curl -fsSL https://get.aro.computer/tap/install.sh | sh
```

To keep tap current with [update](https://github.com/arocomputer/update), add its `.update` file:

```sh
curl -fsSL https://get.aro.computer/tap/tap.update -o ~/.config/update/tap.update
```

With Homebrew:

```sh
brew install arocomputer/tap/tap
```

With Go 1.26 or newer:

```sh
go install github.com/arocomputer/tap/v2/cmd/tap@latest
```

Or build from source with Go 1.26 or newer:

```sh
git clone https://github.com/arocomputer/tap.git
cd tap
go build -o tap ./cmd/tap
mkdir -p ~/.local/bin
install -m 755 tap ~/.local/bin/tap
```

Make sure the install directory is on your `PATH`, then follow the setup below.
See [Install](docs/install.md) for other clients, updates and troubleshooting.

## Use

```sh
tap import --dry-run           # see the servers your agents already have
tap import                     # copy them into tap
tap list                       # check that they connect, and what agents are told
tap connect                    # point your coding agents at tap
```

Then take the original entries out of your agents' configs, leaving tap; import never changes
those files. Start a new agent session to load tap.

To add servers yourself:

```sh
tap add linear https://mcp.linear.app/mcp
tap auth linear                # sign in through your browser
tap add files -- npx -y @modelcontextprotocol/server-filesystem ~/notes
```

See what your agent would find with `tap search create issue`. `tap help` lists every command.

## Docs

[Install](docs/install.md) · [Servers](docs/servers.md) · [Command line](docs/cli.md) · [Settings](docs/settings.md) ·
[How it works](docs/how-it-works.md) · [Remote](docs/remote.md) · [Security](SECURITY.md) · [Benchmark](bench/README.md)

## License

MIT
