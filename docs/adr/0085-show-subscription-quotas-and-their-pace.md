# Show subscription quotas and their pace

Subscriptions limit use within a period. A percentage alone says little: 88% used is a problem on the first day and not just before the reset.

## Decision

Ocman reads the quota of each platform account and compares it with the time that has passed.

- **The provider's own numbers are used.** Ocman reads them through each platform and does not calculate them from tokens. Estimated costs are shown separately.
- **The warning follows the pace.** A bar turns yellow when the average pace would use up the quota before the reset. Early in a period, or when the period is unknown, it turns yellow above 80%. Red means used up.
- **Two forecasts.** One uses the average since the period began, and the other gives recent use more weight. The page shows one at a time.
- **History is collected every five minutes,** also when the dashboard is closed. After 30 days, one reading per hour is kept.
- **Missing readings stay gaps.** A failed reading is not shown as zero, and ocman does not average across a reset.
- **Credentials stay on the server.** The browser gets only the usage.

## Consequences

Accounts that share a subscription show the same quota, so their numbers cannot be added up. Platforms that report no usage are left out. History covers this machine only. Usage is described in [Platform connections](../platforms/platform-connections.md#view-account-usage).
