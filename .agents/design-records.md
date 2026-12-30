# Design records (ADRs)

Every feature must have an architecture decision record in `docs/adr/`. A record
describes how the feature works now and why, so keep it current. These rules
take precedence over any skill that asks for ADRs only in rare cases.

## When to write or update one

Before changing a feature, search for its record: `rg -il <word> docs/adr`.

| Change | Record |
| --- | --- |
| New feature | Add a record in the same PR |
| Changed behavior or changed way of working, whatever the commit type | Update the existing record in the same PR |
| The same, but the feature has no record yet | Add one that covers the feature as it works after the change |
| Removed feature | Keep the record and add a `Status: retired.` line saying what replaced it |
| Bug fix that restores the recorded behavior, refactor, test, docs or dependency update | None |

- One record per feature, not per PR. Extend the record that owns the feature
  instead of adding a second one that contradicts or supersedes it.
- Rewrite the text that is no longer true. Do not append a change log; Git has
  the history. When a decision is reversed, say in "Considered and left out" why
  the earlier choice was dropped.
- Take reasons and rejected alternatives only from the user, code, docs or
  commits. Ask the user when a reason is not documented; leave the section out
  rather than guess.
- Report the record you added or updated when you finish. If none was needed,
  say why.
- If a change conflicts with a recorded decision that the task did not ask to
  change, raise it with the user before rewriting the record.

## Format

Name the file `NNNN-short-imperative-title.md` with the next free number, and
renumber your own new record if `main` took that number first. Use the title as
the heading, open with the problem, then add the sections that have something to
say: `## Decision`, `## Considered and left out` and `## Consequences`. A few
paragraphs are enough for a small feature. Add a `Status: proposed.` line only
while the record is not implemented. User instructions belong in
`docs/features/`, detailed designs in `spec/`.

## Check

CI runs `scripts/check-adr.sh` on every PR, and so does the pre-push hook from
`make install-hooks`. Without the hook, run `make adr-check` after committing
and before pushing. It fails when a commit or the PR title is a `feat` or a
breaking change (`!` or a `BREAKING CHANGE:` footer) and the branch adds or edits no record. If an existing
record already describes the feature exactly as changed, name it in a commit
trailer:

```text
ADR-Unchanged: 0014 the record already covers local checkouts
```

The check cannot see behavior changes in other commit types, or whether the
right record was edited. Those remain the author's and reviewer's job. Never
relabel a feature as a fix to pass it.
