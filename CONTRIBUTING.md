# Contributing to ocman

Ocman is developed at [github.com/ocman/ocman](https://github.com/ocman/ocman).
Please submit pull requests there and check its
[issue tracker](https://github.com/ocman/ocman/issues) before opening a new
issue.

The [contributing guide](docs/other/contributing.md) covers reporting bugs,
local setup, commands, tests and the pull request checklist. Coding agents and
repository contributors should also read [AGENTS.md](AGENTS.md). The
[Makefile](Makefile) is the authoritative command reference.

In a linked worktree, `make dev` keeps ocman's databases in that checkout
(`.dev/state.db` and `state_conv.db`). The main checkout keeps conversation
history in `state_conv.db` but uses the live `~/.local/share/ocman/state.db`. Native platform data, such as OpenCode's database, is not
isolated; see [database isolation](docs/other/contributing.md#database-isolation-before-startup).
