---
title: Troubleshooting
weight: 1
---

## Send a useful bug report

1. Open **Settings → System → Application health** and select **Download report**.
2. Read the file and remove anything private.
3. Attach it to an [issue](https://github.com/ocman/ocman/issues/new/choose), with
   the steps that caused the problem and the time it happened.

The report contains the ocman version, setup checks, the type and state of each
platform connection, the state of remote machines and the newest 1 MiB of the
log. Ocman makes it when you download it and does not send it anywhere. It
removes known credential formats and hides the names and addresses of your
configured remotes, but the file can still name projects, sessions, other
machines and paths. If the report says that the list of remotes could not be
read, it can name those too.

For a problem with a session on a remote machine, also download the report from
the dashboard of that machine, or copy its log file.

## An error shows a reference

A message such as `internal server error (reference k3v9q2m7x4ab)` hides the
cause. The reference finds it in the log:

```sh
grep k3v9q2m7x4ab ~/Library/Logs/ocman/ocman.log      # macOS
grep k3v9q2m7x4ab ~/.local/state/ocman/ocman.log      # Linux
```

Logs of a remote machine that took part in the request can contain the same
reference. Every response also has it in the `X-Ocman-Request-Id` header.

## Find the log file

| System | Default location |
| --- | --- |
| macOS | `~/Library/Logs/ocman/ocman.log` |
| Linux | `$XDG_STATE_HOME/ocman/ocman.log`, normally `~/.local/state/ocman/ocman.log` |

When the file passes 10 MB, ocman moves it to `ocman.log.1` and starts a new one.
Errors from the dashboard in your browser are in the same file, marked
`source=fe`. So is the report of a crash.

Use this file when ocman does not start, or while the welcome screen still covers
Settings, because you cannot download the report then.

## Log more detail

Restart ocman with a lower level, repeat the problem, then download the report:

```sh
ocman -log-level debug
# or
OCMAN_LOG_LEVEL=debug ocman
```

`startup.log-level` in the [configuration file](../configuration/file.md) works
too. Go back to `info` afterwards: `debug` adds a line for every request, so
older lines are lost sooner.

## Ocman is slow

Set up [OpenTelemetry](../configuration/_index.md#opentelemetry-optional) to see
where requests spend their time, or
[capture a Go profile](../other/profiling.md#capture-go-profiles-from-a-running-backend).

If starting a session is slow, search the [log file](#find-the-log-file) for
`session setup finished`. Each start has one line with its total `duration_ms`.
`timings` lists the phases in milliseconds. Some overlap or contain others:

| Phase | Time spent |
| --- | --- |
| `launch_wait` | Waiting for other session starts. Four run at once. |
| `worktree_session` | Everything for a new worktree, except the first message. The only worktree phase for a remote machine. |
| `worktree_admit` | Waiting for worktree cleanup that affects the project directory, and restoring that directory if cleanup removed it. |
| `worktree_lease` | Waiting for another start that uses the same worktree, then for cleanup in the same project. |
| `worktree_base` | Choosing the base commit. For a remote branch, finding and fetching it share a two-second timeout, and stopping them can take slightly longer. |
| `worktree_checkout` | Creating the worktree: mostly writing its files, but also retries when Git is locked. |
| `git_slot_wait` | Waiting for other Git commands of ocman. Eight run at once. Appears once per wait, and is part of the phase that ran the command. |
| `runtime_ready` | Starting or finding the agent. |
| `create_session` | Creating the session in the agent. |
| `first_prompt` | Handing over the first message. |

Writing the files usually takes longest in a large repository. Ocman uses four
Git processes for it. To change that, set `checkout.workers` in your Git
configuration.
