# Calculate analytics from stored history

The analytics pages show use, cost and performance across all platforms. Each platform records these in its own way, so the pages need one source to calculate from.

## Decision

Analytics about conversations read only the history that ocman imported into `state_conv.db` ([ADR 0047](0047-keep-conversation-history-on-the-owning-machine.md)), never a platform's own files.

- **Summaries are made during import.** They are saved in the same transaction as the history they describe. Charts add up hourly summaries instead of reading messages.
- **Prices are applied when reading,** so a price change also applies to earlier use.
- **There is no fallback to another source.** When the stored history cannot be read, analytics returns an error with the reason.
- **An unfinished import does not hide the rest.** Analytics shows what has been imported so far and marks the response as partial. Usage reports ([ADR 0026](0026-send-opt-out-usage-reports.md)) do wait for a complete import.
- **Unknown stays unknown.** The `usage` MCP tool returns null for use it does not know, not zero.
- **Subscription quotas are separate.** They come live from the provider's account and are not estimated from history.
- **Results can be limited to a directory.** The filter takes a project or any directory above it, such as all projects of one organisation. The chosen directory is part of the page's URL.

## Consequences

Recent figures can lag slightly behind a running session. Totals can be too low while an import runs. The response header says so, but the dashboard does not show it. A mistake in the import also affects the totals. Tables and calculations are described in [Conversation history](../other/architecture-history.md#analytics-reads).
