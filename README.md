# ocman

[![CI](https://forgejo.nousefreak.be/dries/ocman/actions/workflows/ci.yml/badge.svg)](https://forgejo.nousefreak.be/dries/ocman/actions?workflow=ci.yml)
[![Release](https://github.com/ocman/ocman/actions/workflows/release.yml/badge.svg)](https://github.com/ocman/ocman/actions/workflows/release.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A web dashboard for browsing and driving your coding-agent sessions.
Supports [OpenCode](docs/platforms/opencode.md) and [Claude Code](docs/platforms/claude-code.md) by default.
You can also enable [Codex](docs/platforms/codex.md) and [Antigravity](docs/platforms/antigravity.md).

![ocman dashboard](docs/sessions.png)

## Features

- **Session browser.** List, search, archive, and replay every session. Sessions are grouped by project, with status indicators and a `+` button to start new ones.
- **Live composer.** Send messages, answer permission prompts, abort, and compact a running session from the browser. Streaming output renders live.
- **Bash mode.** Prefix a message with `!` to run a shell command in the session's working directory and capture the output.
- **Command palette.** One ⌘K palette for jumping between sessions, settings, and actions, with in-app notifications.
- **Slash commands.** `/new [title]` creates a session, `/clear` archives the current one and starts fresh. Renaming a session is keyboard-driven too.
- **Tmux integration.** Launch or auto-launch an OpenCode instance inside tmux from the UI.
- **Routines.** Run a saved prompt now, on a schedule, or when a webhook arrives. A routine can start or continue a session. Run history shows the result and links to the session. See [Routines](docs/features/routines.md).
- **Remote machines.** Attach other Ocman instances and manage their sessions from one dashboard. A host badge identifies the owning machine. See [Remote machines](docs/features/multi-remote.md).
- **Diff and changes view.** Syntax-highlighted diffs inline in the thread, plus a *Changes* sidebar that combines session edits with the working-tree `git` diff.
- **Analytics.** Compare session concurrency, response and tool time, token usage, and estimated costs. **Activity** shows live background tasks and process resources.
- **Model picker.** Per-platform favorites and a refreshable catalog, so new models appear without a restart.
- **Auth.** Optional password gate with rate-limited logins and persistent signed cookies. Off by default for localhost.
- **PWA.** Installable as a Progressive Web App.

## Quick start

### Homebrew

```sh
brew tap ocman/tap
brew install --cask ocman/tap/ocman-nightly
ocman
```

This installs the GitHub binary for macOS or Linux, on Apple Silicon/arm64
or Intel/amd64. Use `brew upgrade` for updates. The stable cask,
`ocman/tap/ocman`, becomes available after the first stable GitHub release.
See [Installation](docs/introduction/installation.md#homebrew) for channel switching.

### Shell installer

```sh
curl -fsSL https://forgejo.nousefreak.be/dries/ocman/raw/branch/main/install.sh | bash -s -- install
# Open http://localhost:8228
```

The installer downloads the latest stable GitHub binary for macOS or Linux,
on amd64 or arm64. If the binary is unavailable, it builds that same version
locally using git, Go, Node.js and pnpm. It installs to `~/.local/bin/ocman`
and starts in the background. Add `~/.local/bin` to your PATH.

Choose a channel or version by adding it after `install`:

```sh
# Use the same curl command above with one of these arguments:
# bash -s -- install nightly
# bash -s -- install v0.274.0
# bash -s -- install stable --no-start
```

The script also installs `ocman-ctl`:

```sh
ocman-ctl status | start | stop | restart | logs
ocman-ctl update              # update the saved channel, or reinstall a pinned version
ocman-ctl update nightly      # switch to nightly
ocman-ctl update v0.274.0     # pin a specific version
ocman-ctl uninstall           # add --purge to also delete state.db
ocman-ctl doctor              # dependency check only
```

Use `--no-start` to install without launching, or `--source` to force a local
build. See [Installation](docs/introduction/installation.md) for requirements,
updates and path overrides.

Alternatively, download the latest binary from the
[releases page](https://github.com/ocman/ocman/releases), or build
from source with `make build`. Use the Go version required by [go.mod](go.mod)
and the Node.js and pnpm versions pinned in [mise.toml](mise.toml).

### macOS desktop app

The releases page also ships `ocman-darwin-arm64.dmg`, a drag-to-Applications
installer for the native desktop build. The DMG is not signed or notarized, so
Gatekeeper refuses to open the app on first launch with a "cannot be opened
because the developer cannot be verified" warning.

To get past it:

1. Open the DMG and drag `ocman.app` to `/Applications`.
2. In Finder, right-click (or Control-click) `ocman.app` and choose **Open**.
3. Confirm **Open** in the dialog. macOS remembers the choice and later
   launches work normally.

Or strip the quarantine attribute from a terminal:

```sh
xattr -dr com.apple.quarantine /Applications/ocman.app
```

The easiest way to get interactive sessions (composer, permission replies, abort) is to launch
them from ocman itself, using the command palette (`/wt` for worktrees) or the per-project
Worktrees view. Ocman requires OpenCode v2 or later. The default OpenCode
configuration shares a server across projects on the same machine and can reuse
OpenCode's registered background service. A separate platform connection can use
its own server.
Ocman does not discover or adopt other OpenCode instances, even with an explicit
port. Their saved sessions remain readable through ocman’s retained history.
See [Configuration](docs/configuration/_index.md#managed-opencode-server).

## Configuration

```sh
./ocman                              # default: listens on 127.0.0.1:8228
./ocman -addr localhost:9090         # custom listen address
./ocman -db /path/to/opencode.db     # custom OpenCode database path
./ocman -platforms opencode,claudecode   # enable OpenCode and Claude Code
./ocman -platforms claudecode            # Claude Code only, no OpenCode needed
./ocman -platforms codex                 # opt-in Codex only
```

See [Configuration](docs/configuration/_index.md) for the full flag and environment variable reference, including authentication setup.

## Optional agent integration

You don't need any of this to use ocman as a dashboard. It also embeds an
optional, localhost-only MCP server exposing Factory, Inbox, routine, session
inspection, creation and messaging, and file-embedding tools.

Point your OpenCode config at the dedicated listener,
`http://127.0.0.1:8227/mcp`, in development and production, sending the bearer
token from `~/.local/share/ocman/mcp-token`. See the
[MCP integration guide](docs/features/mcp.md) for setup and the full tool list.

## Managing sessions across machines

Run ocman on several machines and manage them all from one hub. On each
machine you want to manage remotely, start ocman with a gRPC listen
address:

```sh
ocman -remote-listen 0.0.0.0:8230 \
  -remote-tls-cert cert.pem -remote-tls-key key.pem
```

Then on the hub, open **Settings → Remotes → Attach a remote**, paste the
remote's address and its access token (revealed from the remote's own
**Settings → Remotes** page), and its sessions join the unified list with
a host badge. Opening, driving, and creating sessions all route to the
owning machine automatically.

This is off by default. A plain `./ocman` with no remotes is unchanged.
See the [remote machines guide](docs/features/multi-remote.md) for TLS,
security notes, and troubleshooting.

## Documentation

`docs/` mirrors the site structure: five chapters, same layout in the repo
and on the rendered site (`make docs`).

- [Glossary](GLOSSARY.md): application terms and naming overlaps.
- Introduction: [what ocman is, install, first session](docs/introduction/_index.md)
- Features: [overview](docs/features/_index.md) ·
  [remote machines](docs/features/multi-remote.md) ·
  [MCP integration](docs/features/mcp.md) ·
  [routines](docs/features/routines.md)
- Configuration: [flags, env vars, authentication](docs/configuration/_index.md)
- FAQ: [short answers](docs/faq/_index.md)
- Other: [architecture](docs/other/architecture.md) ·
  [contributing](docs/other/contributing.md) ·
  [profiling](docs/other/profiling.md) ·
  [releases](docs/other/releases.md)

## License

MIT. See [LICENSE](LICENSE).
