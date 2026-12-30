# Explore session files on the owning machine

Reading a conversation often means looking up a file it mentions. The checkout can be a worktree or be on another machine, where the user's own editor does not have it open.

## Decision

The Explore dialog shows the files of a session's repository or worktree, read-only. The machine that owns the session lists and reads them.

- **Git decides what is listed:** tracked files, and untracked files that are not ignored. Ignored files appear only when the user asks for them, each time again.
- **Only listed, regular files open.** Paths outside the checkout, paths into `.git` and symlinks are refused.
- **Reading is limited.** Long listings, large text files and large images are cut off or not shown.
- **Images are only drawn.** An SVG cannot run scripts or load other files.
- **Agents can link to a file** in a conversation. The link is relative to the checkout and opens the dialog.
- **There is no fallback to another machine.** A disconnected owner gives an error.

## Consequences

Ignore rules are not access control. A committed file stays readable after it is added to `.gitignore`, and showing ignored files also shows secrets such as `.env`. Anyone who can use the dashboard can read these files, so an instance that others can reach needs a password ([ADR 0060](0060-protect-the-dashboard-with-a-password-and-local-checks.md)). Usage and limits are described in [Explore files](../features/explore.md).
