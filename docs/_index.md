---
title: Documentation
weight: 1
sidebar:
  open: true
toc: false
---

Manage coding-agent sessions with ocman, a local dashboard for [OpenCode](platforms/opencode.md),
[Claude Code](platforms/claude-code.md), [Codex](platforms/codex.md), [Antigravity](platforms/antigravity.md), [Grok](platforms/grok.md), [Junie](platforms/junie.md), [Kiro](platforms/kiro.md) and [GitHub Copilot](platforms/copilot.md). Start with installation, or jump to the task
you need to finish.

## Get up and running

{{< cards >}}
  {{< card link="introduction" title="First steps" subtitle="Check requirements, install ocman and launch your first session." >}}
  {{< card link="introduction/installation" title="Installation and updates" subtitle="Install with Homebrew or the shell installer, choose a release and update." >}}
{{< /cards >}}

## What do you want to do?

| Task | Guide |
| --- | --- |
| Set up a coding-agent platform or a separate account | [Platform connections](platforms/platform-connections.md) |
| Work on several tasks at once | [Worktrees and parallel work](features/#worktrees-and-parallel-work) |
| Review and follow a pull request | [Pull requests](features/pull-requests.md) |
| Manage sessions on another machine | [Remote machines](features/multi-remote.md) |
| Schedule a recurring prompt | [Routines](features/routines.md) |
| Give an agent access to ocman tools | [MCP server](features/mcp.md) |
| Access ocman over a network | [Authentication](configuration/#authentication) |

## Reference and help

{{< cards >}}
  {{< card link="features" title="Feature guide" subtitle="Session controls, worktrees, integrations and workflow guides." >}}
  {{< card link="configuration" title="Configuration" subtitle="Settings, flags, environment variables and security." >}}
  {{< card link="faq" title="Troubleshooting and FAQ" subtitle="Disabled controls, missing tools, platform support and data storage." >}}
  {{< card link="other" title="Development" subtitle="Architecture, contributing, profiling and the release process." >}}
{{< /cards >}}
