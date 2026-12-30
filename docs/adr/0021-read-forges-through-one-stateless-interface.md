# Read forges through one stateless interface

Projects live on GitHub and on self-hosted Forgejo servers. The pull request and issue views should not repeat their logic for each, and more forges may follow.

## Decision

Handlers use the `forge.Forge` interface. The GitHub and Forgejo clients implement it, and everything above them is forge-agnostic.

- **Each client finds its own token.** Environment variables come first, then the forge's CLI: `gh` or the `tea` configuration. Token sources differ too much to share useful code.
- **Forgejo hosts come from the `tea` configuration,** even when the token comes from the environment, because a token does not say which server it belongs to.
- **Pull request and issue lists are not stored in the state database.** The forge remains the source of truth. Only the prompt templates for starting work are saved.
- **Each Git remote is a separate request.** Its errors, paging and rate limits stay in its own group while the others keep working.
- **Forge reads use the hub's credentials; Git work runs on the owner.** Starting work on a pull request revalidates the repository and fetches on the machine that owns the checkout.
- **A pull request from a fork is fetched into `ocman/pr-<n>`** after the user confirms. The fixed name makes a second launch reuse the branch, and the prefix keeps it apart from the user's own branches.

## Considered and left out

- **Branching on the forge in handlers.** Most of the feature is handler code, so it would be repeated for each forge.
- **A Gitea or Forgejo SDK.** Ocman needs a small part of the API and already has a lean HTTP client.
- **A separate setting for the Forgejo URL.** `tea` users have already configured it.
- **Checking out a fork's commit without a branch.** Worktree creation expects a branch, and a second launch would not find the first.

## Consequences

A Forgejo server without a `tea` login is not recognized. Saved links between sessions and pull requests, and the Pull requests page built from them, are separate from these live lists. The full design is in [spec/pr-issue-sidebar](../../spec/pr-issue-sidebar/architecture.md).
