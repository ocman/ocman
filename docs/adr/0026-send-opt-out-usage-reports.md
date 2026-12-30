# Send opt-out usage reports

We want to know how many installations are active and which models people use, to decide where to improve ocman. Ocman runs on the user's machine and handles private code, so the reports must not reveal who the user is or what they work on.

## Decision

Ocman sends small daily reports by default: activity, model usage and health counts. One setting turns them all off, and it can be set in the configuration file before first use.

- **Only counts leave the machine.** Reports contain no prompts, responses, code, paths, repository names, account IDs or session IDs. Model names come from an allowlist, and any other model is reported as `other`.
- **The installation ID changes every week.** It is derived from a random local secret and the week's Monday, so the ID does not link reports across weeks. Health reports carry no installation ID.
- **Reports never get in the way.** Failures are silent, no work waits for a report, and old dates are dropped instead of sent late.
- **They go through the share relay,** which validates them and forwards them to a log backend without storing them.

## Considered and left out

- **A permanent installation ID.** Earlier versions sent one. It allowed an installation to be followed over time, so it was replaced and is never sent again.
- **Separate consent for model reports.** They were opt-in at first and now follow the one usage setting.
- **Sending past activity after opting back in.** Days on which reporting was off are not reported.

## Consequences

The reports are pseudonymous, not anonymous, and the documentation says so. Weekly IDs make monthly unique counts and retention impossible to measure. The relay sees the sender's address and can export it in separate security events. Someone with access to both streams can match them by arrival time, also across weeks, so the reports are not unlinkable. New report types must reach the collector and relay before clients send them. The exact fields are in [Privacy and usage reports](../features/usage-collection.md).
