# Export diagnostics only when asked

To find out why ocman is slow or fails, its traces, metrics and logs are useful. They also describe the user's work, so they must not leave the machine unnoticed. But most users have no collector, and still need a way to give a maintainer enough to help them.

## Decision

Ocman exports diagnostics only to a collector that the user configures. Without one, it exports nothing. A user with a problem can download a report and decide what to do with it.

### Export

- **It uses OpenTelemetry,** so the user can choose the collector.
- **A setting can stop the export,** even when a collector is configured. It is separate from usage reports ([ADR 0026](0026-send-opt-out-usage-reports.md)).
- **Only HTTP is supported.** An address for gRPC is converted, with a warning.
- **Content stays out of metric labels.** Commands, prompts, paths, session IDs and credentials are never used there.
- **Go profiles have a separate switch.** They show which code uses the processor and memory, which the macOS tools cannot show well for Go. They are off by default, available only on the local machine and refuse requests from web pages.

### Report

- **It is one text file,** made when the user downloads it from Application health. It has the version, setup checks, platforms, the state of remote machines and the newest log lines. Ocman does not send it.
- **It hides remote machines and credentials.** The names and addresses of the configured remotes are replaced by a number, also inside error messages in the log. If the list of remotes cannot be read, they are not replaced, and the report says so. Network addresses in other connection errors and known credential formats are removed too. Log lines can still name projects, sessions and machines that are no longer configured, so the file and the page ask the user to read it first.
- **It gives the type of every platform ID.** A connection has an ID that only the user's database explains. The report lists each one with its type and state, also when it is disabled, removed or disconnected, and adds the type to IDs in the log lines. It leaves out the name, because the user chose it.
- **It covers one machine.** Each remote has its own log and its own report.

### Log

- **Everything that fails reaches one file:** server errors, handler panics, messages from libraries, errors in the browser and the report of a crash. A desktop app has no terminal in which to see them. Benign browser `ResizeObserver` loop notices (`ResizeObserver loop completed with undelivered notifications.` and `ResizeObserver loop limit exceeded`) are dropped by the global window error listener only when the event carries no error object, because the browser delivers the remaining notifications on the next frame and these notices otherwise flood the log; a thrown error with the same message still reaches the file.
- **Its size is limited while ocman runs.** At 10 MB the file is moved aside, and one older file is kept. Ocman processes that share the file coordinate this, so that they do not lose the older one.
- **The level can be changed** at startup, to get more detail when a problem can be repeated.
- **Every request has an ID.** A response that hides its cause shows the ID, the log lines about the request name it, and it goes along to agent tools and remote machines. Plugin pages receive it with a failed call. The server makes the ID, because one from a client could be forged.
- **Browsers on other machines can report errors only after a login.** Without a password only local browsers can, so that an anonymous client cannot fill the log.

## Consequences

The profile address has no login, so any user on the machine can read profiles while it is on. The export, profiles and log level need a restart to change. Removing credentials works by their shape, so it cannot promise to find every one. Setup is described in [Configuration](../configuration/_index.md#opentelemetry-optional) and [Profiling](../other/profiling.md), and reporting a problem in [Troubleshooting](../faq/troubleshooting.md).
