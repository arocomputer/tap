# Install

tap is a single binary for macOS and Linux, on `amd64` (x86-64) and `arm64`. Servers that you run
as commands may need Node or another runtime of their own.

## Install with the script

```sh
curl -fsSL https://get.aro.computer/tap/install.sh | sh
```

It downloads the release for this computer, checks it against the release's `checksums.txt`,
and installs into `~/.local/bin`. Run it again to update. It takes `--version vX.Y.Z` to install
one release and `--dir DIR` for another folder. Pass options to the piped script with `sh -s --`:

```sh
curl -fsSL https://get.aro.computer/tap/install.sh | sh -s -- --version vX.Y.Z
curl -fsSL https://get.aro.computer/tap/install.sh | sh -s -- --dir "$HOME/bin"
```

Replace `vX.Y.Z` with an existing release tag. Make sure the install directory is on your
`PATH`, for example `export PATH="$HOME/.local/bin:$PATH"` in your shell's startup file.

## Install with Homebrew

```sh
brew install arocomputer/tap/tap
```

The formula lives in [arocomputer/homebrew-tap](https://github.com/arocomputer/homebrew-tap),
and each release updates it, so `brew upgrade arocomputer/tap/tap` brings the latest.

If you installed tap from `fschrhunt/tap` before, that formula no longer gets updates. Swap it
for the new one; your configuration stays where it is:

```sh
brew uninstall tap
brew untap fschrhunt/tap
brew install arocomputer/tap/tap
```

## Install from Releases

Download the `linux` or `darwin` archive for `amd64` or `arm64` from
[Releases](https://github.com/arocomputer/tap/releases), along with `checksums.txt` from the same
release. Verify the archive **before** extracting or running it, then install the binary:

```sh
sha256sum tap_vVERSION_linux_amd64.tar.gz
# On macOS: shasum -a 256 tap_vVERSION_darwin_arm64.tar.gz
# Compare the digest with this archive's entry in checksums.txt; stop if it differs.
tar -xzf tap_vVERSION_linux_amd64.tar.gz
mkdir -p ~/.local/bin
install -m 755 tap ~/.local/bin/tap
```

Use the filename of the release you downloaded. Make sure `~/.local/bin` is on your `PATH`.

## Install with Go

With Go 1.26 or newer:

```sh
go install github.com/arocomputer/tap/v2/cmd/tap@latest
```

Make sure Go's binary directory (normally `~/go/bin`) is on your `PATH`.

## Build from source

Requires Go 1.26 or newer:

```sh
git clone https://github.com/arocomputer/tap.git
cd tap
go build -o tap ./cmd/tap
mkdir -p ~/.local/bin
install -m 755 tap ~/.local/bin/tap
```

Release builds embed the tag in `tap version`. Go installs and local builds report `dev` unless
built with `-ldflags "-X main.version=VERSION"`.

## Update

Run the install script again to move to the latest release, or replace the binary with a newer
release from [Releases](https://github.com/arocomputer/tap/releases), or repeat `go install` above.
For a source checkout:

```sh
git pull
go build -o tap ./cmd/tap
install -m 755 tap ~/.local/bin/tap
```

## Connect your agent

First confirm that your shell can find tap:

```sh
tap version
```

If your agents already have servers, preview and copy them before removing any original entries:

```sh
tap import --dry-run
tap import
tap list
```

Sign in with `tap auth NAME` if a server asks for it. Import reads your agents' configs but
never changes them; see [Servers](servers.md#bringing-over-an-agents-servers).

Then register tap with the agents it finds on this machine:

```sh
tap connect             # every agent tap finds
tap connect claude      # one of them: claude, codex, opencode, copilot or vscode
```

It runs the agent's own command, such as `claude mcp add` or `code --add-mcp`, and reports each
agent as `connected`, or `has tap already` when its config has tap in it already.
Only the agent's own command writes the agent's config. After verifying the copied servers,
remove their original entries from each agent's config, leaving tap. Start a new agent session
so it loads the new setup. Otherwise the agent may load both tap and the original servers.

To connect by hand, or to connect any other MCP client, add `tap` yourself:

**Claude Code:**

```sh
claude mcp add --scope user tap -- tap
```

**Codex**, in `~/.codex/config.toml`:

```toml
[mcp_servers.tap]
command = "tap"
```

**OpenCode**, in `~/.config/opencode/opencode.jsonc` for all projects, or `opencode.jsonc`
for one project. Merge this entry into the existing config rather than replacing the file:

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "tap": { "type": "local", "command": ["tap"] }
    }
  }
}
```

**VS Code:**

```sh
code --add-mcp '{"name":"tap","type":"stdio","command":"tap"}'
```

**Copilot**, in `~/.copilot/mcp-config.json`. `copilot mcp add tap -- tap` writes the entry without
`deferTools`, which keeps tap's two tools in view when Copilot puts others away; add it by hand:

```json
{
  "mcpServers": {
    "tap": { "command": "tap", "args": [], "tools": ["*"], "deferTools": "never" }
  }
}
```

**Cursor**, in `~/.cursor/mcp.json`, **and any other MCP client:**

```json
{
  "mcpServers": {
    "tap": { "command": "tap" }
  }
}
```

tap offers two tools, `search` and `call`, however many servers you add. It passes on tools, not
resources or prompts. Connect a server directly if you need those.

To use one machine's servers from others, see [Remote](remote.md).

## Troubleshooting setup

- **Codex refuses `call`:** Codex asks before a tool that can change things, and `codex exec` cannot
  ask. Run Codex with full access, or add `default_tools_approval_mode = "approve"` under
  `[mcp_servers.tap]` to let it use every tool tap offers.
- **`tap: command not found`:** add the install directory to `PATH` and open a new shell.
  If an agent cannot find tap, use the binary's absolute path in its MCP config; GUI apps
  may not inherit your shell's `PATH`.
- **A server is unavailable:** run `tap list`, then `tap auth NAME` if it asks for sign-in.
  Check the endpoint, command and required runtime. Example addresses are placeholders.
- **Tools are missing:** run `tap list NAME`, then `tap search --server NAME`. The server's
  [policy](servers.md#limiting-tools) may leave them out.
- **A server needs a variable it does not get:** variables come from the environment of the agent.
  An app started from a menu may not have the ones your shell sets.
- **Something odd in the background:** `tap daemon status` names the log. `tap daemon stop` is safe
  between calls; the next request starts it again.
- **Duplicate tools:** remove the imported servers' original agent entries and start a new session.
- **Unexpected config or target:** run `tap path` and `tap remote status`.

## Uninstall

Take tap out of each agent's config, for example `claude mcp remove tap`, and put back any
servers you still want there. Run `tap daemon stop`. Remove a Homebrew installation
with `brew uninstall arocomputer/tap/tap`; for a script or Go install, remove the installed binary:

```sh
rm ~/.local/bin/tap      # or ~/go/bin/tap
```

Optionally remove `~/.tap` after backing up any server definitions you want to keep. This
deletes saved sign-ins, tool lists, remote profiles, pairing credentials and the host identity.
If you used `TAP_CONFIG`, check that location and its sidecar files too. Deleting local files
does not revoke provider tokens or a device's access to a remote. To revoke access, revoke
OAuth grants at the provider and run `tap remote revoke DEVICE_ID` on the remote host before
deleting local files. `tap auth NAME --remove` only forgets tap's saved sign-in; it does not
revoke tokens at the provider.
