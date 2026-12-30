---
title: Explore files
weight: 66
---

The **Explore** button above the conversation opens a searchable tree of the
session's repository in a dialog. The selected file is syntax-highlighted,
rendered as Markdown for `.md` and `.markdown`
files, or previewed for images. Markdown extensions are case-insensitive.
It is rooted at the repository or worktree root
that contains the session's directory, and for a session on another machine
it reads that machine's files.
You can also open Explore from a project-backed draft before sending the first message.

In a session conversation, `[README](docs/README.md)` opens that file in Explore.
The path starts at the repository or worktree root, not the session's working
directory. If a filename could be mistaken for a session link, use the explicit
form, for example `[README](ocman://explore/file/docs/README.md)`. The file must
be listed in the checkout. Local `file:///` links work anywhere in the session's checkout,
including when the session starts in a subdirectory. Absolute path links
without a scheme work inside the session's working directory. Links to files outside the
checkout, such as `/tmp/report.pdf`, cannot open in Explore.

Choose **Download** above the preview to save the complete file, including
binary files and files that exceed the preview limits. If the file or its
owner is unavailable, Explorer shows the error and lets you retry.

## What is shown

Explore lists what `git ls-files --cached --others --exclude-standard` lists:
every tracked file, plus untracked files that are not ignored. Ignore rules
only filter *untracked* files: an untracked `.env` or `node_modules/` never
appears, but a file that is already committed stays listed and readable even
if its name is later added to `.gitignore`. Ignore rules are not an access
control; `git rm --cached` a file to hide it.

The **Show ignored files** checkbox above the tree adds ignored files (off by default, reset
each time Explore opens). They are listed after every other file, so a large
ignored tree such as `node_modules/` is what gets cut off at the listing limit.
With it on, ignored secrets like `.env` become readable.

A file opens only if it is one of those listed names and is a regular file
reached without following a symlink. A symlink, a FIFO, a `../` path, or a
path into `.git` is refused, even when the link's own name is listed.

## Limits

- A listing stops at 100,000 files or 8 MiB of path names; the header then
  shows the count with a `+`.
- Only the first 1 MiB of a text file is shown, including rendered Markdown.
- PNG, JPEG, GIF, WebP, BMP, ICO, and SVG images are previewed up to 10 MiB.
  Larger images and images the browser cannot decode show a message instead.
  SVGs render as images, without running scripts or loading external resources.
- Other binary files (a NUL byte in the first 8 KB) are not displayed.

The Working tree review uses the same image preview for changed files, reading
the current file on the session's machine. It still shows Git diffs for text
files and does not preview deleted images. If reading a possible image fails,
Working tree shows the text diff when one is available.

```mermaid
flowchart LR
    Explore -->|Selected repository-relative path| File[Repository file API on session owner]
    Explore -->|Check availability and download| Download[Attachment stream from session owner]
    WorkingTree[Working tree] -->|Selected possible image| File
    File -->|Image bytes| Preview[Shared image preview]
    File -->|Explorer text| Text[Explorer text preview]
    WorkingTree -->|Ordinary text or preview read fails| Diff[Git text diff, if available]
```

## API

- `GET /api/git/files?dir=<abs>&remoteId=<id>` lists the files.
- `GET /api/git/file?dir=<abs>&path=<rel>&remoteId=<id>` reads one preview.
- `GET /api/git/file/download?dir=<abs>&path=<rel>&remoteId=<id>` streams the complete file as an attachment.

Add `&ignored=1` to any of these routes to include ignored files. These routes are dashboard-auth
guarded, not localhost-only: on an instance bound to a non-loopback address without a
password configured, anyone who can reach it can read listed files, `.env` included with
`&ignored=1`. Configure a password when exposing ocman beyond localhost.

Image responses set `mimeType` and return base64 bytes in `content`.
Oversized images set `truncated` and leave `content` empty.

All three need an explicit `remoteId` (`local` for the hub) and return 503 when that
remote is disconnected, and 404 for a directory outside a repository or a
refused path. A git failure is a 502.
