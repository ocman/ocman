# Refresh old pages without losing drafts

An open page keeps running the old frontend after ocman is updated. It can then try to load a part of the application that no longer exists. Reloading solves that, but can throw away what the user is writing.

## Decision

Ocman reloads an outdated page by itself, but only when nothing can be lost.

- **The page announces a new version** and reloads after a one-minute countdown. The user can also do it at once.
- **A failed load leads to a reload only if the version really changed.** Ocman checks this first. Network errors and errors within the same version show the normal error screen.
- **Unfinished work stops the automatic reload.** This includes drafts, messages that failed to send and unsaved settings. The notice then explains why and leaves the choice to the user.
- **Reloads are limited per tab.** The page never reloads twice for the same version and at most twice a minute, so a cached old page cannot cause a loop.

## Consequences

A page with a draft can stay on the old version until the user refreshes it, and parts of it can fail in the meantime.
