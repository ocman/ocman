# Release through three channels

Changes land on `main` continuously. Users need a stable version, some want new work early, and a stable release should be a build that has already been used.

## Decision

Every release is a tag on a commit of `main`, in one of three channels.

- **Dev** tags follow each push to `main` that passes CI and contains a change worth releasing. They are only tags, with no published files.
- **Nightly** publishes the nearest dev-tagged commit daily or on demand, so it always passed CI.
- **Stable** is started by hand and promotes the nearest nightly. It is refused until that nightly is published with every file, so nightly users could already run the same commit.
- **"Nearest" follows the history of `main`,** not the time of the tag, because CI runs can finish out of order.
- **Versions and notes come from the commit messages,** counted from the previous stable release. There is no release pull request.
- **Forgejo creates the tags and the GitHub mirror publishes.** Archives, checksums and the macOS app are GitHub releases.
- **Homebrew uses a separate tap** with a cask per channel, so releases never commit to this repository. The casks do not install coding agents, because users choose their own.

The shell installer can install stable, nightly or an exact tag.

## Considered and left out

- **GoReleaser's paid nightly feature.** Ordinary tagged prereleases do the same job.
- **A generator for Homebrew formulas.** GoReleaser writes the casks. Only the desktop app needs a small script, because GoReleaser cannot create a cask for a file it did not build.

## Consequences

Commit types decide versions, so a wrongly labelled commit gives a wrong version or no release. A fix reaches stable only after its nightly is published. The procedure is in [Releases](../other/releases.md).
