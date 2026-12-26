---
title: Factory
---

Factory is an external Ocman plugin for planning, tracking, and delivering Work
Epics. It runs its planning and implementation sessions through Ocman's managed
session API and provides its own page, tools, and database.

Follow the [Factory plugin installation guide](https://forgejo.nousefreak.be/ocman/ocman-plugin-factory).
In Ocman, open **Settings → Plugins**, rescan, and approve and enable Factory.
Open Factory from plugin navigation. Enroll each project with **Add project to
Factory** in the command palette.

Before upgrading from the built-in Factory, finish or stop active Epics and
save the plans and worktree or pull request details you need to continue them.
The plugin cannot resume native Factory attempts.

The built-in Factory page and tools have been retired. Existing built-in Factory
records remain in the Ocman state database. The plugin reads its own database
and does not automatically import those records.
