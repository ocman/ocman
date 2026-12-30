# Prevent test coverage from dropping

Tests ran for every pull request, but nothing noticed when a change lowered the total coverage. A fixed minimum would be brittle and would not rise as coverage improves.

## Decision

CI compares each pull request with the coverage of `main` and fails if it is lower.

- **Go and the frontend each have one number,** the total line coverage, and their own check.
- **A drop of up to 0.1 percentage point is allowed,** because the measurement varies slightly.
- **The baseline follows `main`.** After a successful run on `main`, CI saves the new numbers on the separate `gh-pages` branch.
- **A missing baseline passes,** so the first run or an unreachable server does not block work.
- **The same check runs locally,** by command or before a push. The normal test commands do not measure coverage, which keeps them fast and usable offline.

## Considered and left out

- **Saving the baseline as a CI artifact.** Artifacts expire after 90 days, and reading them from another run needs an API that was not confirmed to work on this server.
- **Saving the numbers on `main`.** Every change would add a commit there.
- **A minimum for each package.** This was left out of the first version.

## Consequences

Removing well-tested code can lower the total and fail the check, even when nothing got worse. A series of small drops within the allowed margin can still lower coverage over time. The design is in [spec/ci-coverage-ratchet](../../spec/ci-coverage-ratchet/requirements.md) and the rules for contributors in [.agents/testing.md](../../.agents/testing.md).
