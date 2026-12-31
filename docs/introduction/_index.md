---
title: Introduction
weight: 1
---

Ocman is a web dashboard for browsing and driving your coding-agent
sessions across [OpenCode](../platforms/opencode.md),
[Claude Code](../platforms/claude-code.md), [Codex](../platforms/codex.md),
[Antigravity](../platforms/antigravity.md), [Grok](../platforms/grok.md), [Junie](../platforms/junie.md), [Kiro](../platforms/kiro.md) and [GitHub Copilot](../platforms/copilot.md). Platform adapters import saved conversations
into ocman’s own history database and route live actions to the owning CLI or
server. OpenCode’s source database is opened read-only; ocman keeps its own
state and retained history separately.

One binary (pure-Go SQLite), listening on `127.0.0.1:8228` by default.

## Requirements

Ocman checks these on startup (`GET /api/doctor`). A missing required item
shows a setup panel; a missing optional one shows a dismissable banner and
hides only the feature it unlocks.

Required:

- **OpenCode, Claude Code, Codex, Antigravity, Grok, Junie, Kiro or GitHub Copilot** for their respective actions.
  For OpenCode, install https://opencode.ai and run it once to create its
  database. For Claude Code, install the `claude` CLI and log in. A new
  installation starts without a platform; the welcome screen lets you choose. For Codex, install the
  `codex` CLI, Node.js 22+ and `codex-acp`, sign in, and enable it in
  Settings → Platform connections. Settings shows the adapter install command, and setup
  checks the Codex CLI and adapter when Codex is enabled. See
  [Codex setup](../platforms/codex.md#setup). For Antigravity, install `agy` and tmux,
  sign in and [enable the connection](../platforms/antigravity.md#setup).
  For Grok, install the Grok CLI and tmux, sign in and
  [add the connection](../platforms/grok.md#setup). For Junie, install the Junie
  CLI and tmux, sign in and [add the connection](../platforms/junie.md#setup). For GitHub Copilot, install the
  Copilot CLI and tmux, sign in and [add the connection](../platforms/copilot.md#setup).
  For Kiro, install the Kiro CLI and tmux, sign in and
  [add the connection](../platforms/kiro.md#setup).
- **git**: `brew install git`.
- **tmux and Node.js** must be on Ocman’s PATH before onboarding. On macOS,
  use `brew install tmux node`.

Optional:

| Tool | Unlocks | Hint |
|------|---------|------|
| OpenCode database | OpenCode history import and live actions | Run OpenCode once to create its database, then restart ocman. |
| Current Codex adapter | Newer Codex usage details | Shown when ocman could not [upgrade the adapter](../platforms/codex.md#adapter-upgrades). |

A missing or empty OpenCode database does not prevent using the dashboard,
even when OpenCode is the only selected platform. OpenCode actions stay
unavailable until its database has a usable schema and ocman is restarted.

Apps launched from Finder get a minimal PATH. Ocman merges in your login
shell's PATH at startup; when that fails (the shell exits with an error or
takes longer than 10 seconds) the Setup chip in the header shows the reason. Fix the
shell or install tools in /usr/local/bin or /opt/homebrew/bin, then restart
ocman.

## Install

Install the latest stable release on macOS or Linux with Homebrew 7.0.11 or newer:

```sh
brew tap ocman/tap
brew install --cask ocman/tap/ocman
ocman
# Open http://localhost:8228
```

Homebrew does not run ocman in the background or install `ocman-ctl`. See
[Homebrew](installation.md#homebrew) for updates and switching channels.
On an Apple Silicon Mac, install the desktop app instead with
`brew install --cask ocman/tap/ocman-desktop`. See
[Desktop app](installation.md#desktop-app).

Or use the shell installer:

```sh
curl -fsSL https://raw.githubusercontent.com/ocman/ocman/main/install.sh | bash -s -- install
# Open http://localhost:8228
```

Use `install nightly` or `install v0.274.0` to choose a channel or pin a
version. The installer prefers a GitHub binary and falls back to building
the same tag locally. See [Installation](installation.md) for updates,
requirements, service commands and overrides.

Prebuilt binaries, including a macOS `.dmg` desktop build, are on the
[releases page](https://github.com/ocman/ocman/releases). To build
from source, use the Go version in `go.mod` and Node.js and pnpm versions in
`mise.toml` (see [Contributing](../other/contributing.md#requirements)):

```sh
make build && ./ocman
```

{{< callout type="info" >}}
The macOS DMG is not signed or notarized. Right-click `ocman.app` and choose
**Open** on first launch, or run
`xattr -dr com.apple.quarantine /Applications/ocman.app`.
{{< /callout >}}

## Your first session

The sidebar shows recent sessions. You can search them, filter by project, and
open them to replay the conversation. Search on the **Sessions** page looks
for active conversations by default. Use the filters to include plugin,
routine, or Factory sessions. To get an *interactive* session (composer,
permission replies, abort), let ocman launch it:

1. Press <kbd>Option/Alt+N</kbd> and pick a project.
2. Keep **New worktree** as the target to work in a separate git worktree, or
   choose the current checkout, then send your first prompt.

Ocman requires OpenCode v2 or later. It runs one managed OpenCode server for
the whole machine and connects to it automatically, so parallel worktree
sessions get isolated files and staging areas without a process per worktree
(see [Configuration](../configuration#managed-opencode-server)). Start
conversations through ocman to use its managed server. Instances you start yourself are never
discovered or adopted. Saved sessions remain visible from the database;
interactive controls require a connection to an ocman-managed instance.

## Where to next

{{< cards >}}
  {{< card link="../features" title="Features" subtitle="What ocman can do." >}}
  {{< card link="../configuration" title="Configuration" subtitle="Flags, env vars, auth." >}}
  {{< card link="../faq" title="FAQ" subtitle="Quick answers." >}}
{{< /cards >}}
