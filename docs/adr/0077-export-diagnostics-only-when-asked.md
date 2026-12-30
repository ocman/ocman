# Export diagnostics only when asked

To find out why ocman is slow or fails, its traces, metrics and logs are useful. They also describe the user's work, so they must not leave the machine unnoticed.

## Decision

Ocman exports diagnostics only to a collector that the user configures. Without one, it exports nothing.

- **It uses OpenTelemetry,** so the user can choose the collector.
- **A setting can stop the export,** even when a collector is configured. It is separate from usage reports ([ADR 0026](0026-send-opt-out-usage-reports.md)).
- **Only HTTP is supported.** An address for gRPC is converted, with a warning.
- **Content stays out of metric labels.** Commands, prompts, paths, session IDs and credentials are never used there.
- **Go profiles have a separate switch.** They show which code uses the processor and memory, which the macOS tools cannot show well for Go. They are off by default, available only on the local machine and refuse requests from web pages.

## Consequences

The profile address has no login, so any user on the machine can read profiles while it is on. Both options need a restart to change. Setup is described in [Configuration](../configuration/_index.md#opentelemetry-optional) and [Profiling](../other/profiling.md).
