# Analytics investigation

The existing routes share query state. A chart day becomes an inclusive `from`
and `to` pair, interpreted as calendar dates on the hub. `compare=off` disables
the preceding equal-length period. The current day can be incomplete. Custom
ranges override rolling `days`. The API applies an exclusive upper cutoff
before grouping, computing percentiles and paginating requests. Machine and
scope parameters survive navigation; the analytics store determines the
available history. A source instance is not a machine.

## Configuration and measurement

- Customize dashboard stores a USD budget for the filtered view, forecast
  and spike visibility, and the number of contributors in the URL.
- The forecast repeats seven consecutive completed dates with recorded spend.
  A spike exceeds the prior seven-day mean by both 25% and two standard
  deviations. Estimates depend on available pricing.
- Machine rows group by owner ID. Session origins come from owner-qualified
  catalogue entries. Subagents take precedence. External, unclassified and
  other automation count as Other. Retry markers depend on provider retention.
- Settings → System → Application health contains the instance inventory,
  foreground usage and database-size history.
