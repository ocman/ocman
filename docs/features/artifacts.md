---
title: Artifacts
weight: 6
---

Artifacts are the reports, screenshots, generated files, and links a session
produces that are worth keeping after the conversation scrolls away. Each
artifact belongs to a project and, optionally, to the session that made it.

## Publishing from an agent

Agents publish through the `artifacts` MCP tool (see [MCP](mcp.md#tools)) and
the installed `ocman-artifacts` skill. The tool has four actions: `help`,
`create`, `list`, and `get`. Agents cannot delete artifacts.

```json
{"action":"create","directory":"/repo","platform":"opencode","session_id":"ses_1",
 "title":"Coverage report",
 "files":[{"path":"/repo/coverage.html"},{"name":"notes.md","content":"# Notes"}],
 "links":[{"url":"https://example.com/pr/1","label":"PR"}]}
```

- `directory` must be an absolute path inside a project ocman knows about,
  including its worktrees. It is stored as the project root.
- Files are an absolute `path`, copied at publish time, or an inline `name` +
  `content`. The MIME type comes from `mime`, the file extension, or a content
  sniff, in that order.
- Links must be `http` or `https`.
- `create` returns the artifact `id`, its ocman `url`, per-item URLs, and a
  markdown snippet the agent can paste into its reply. The transcript renders
  the tool call as an artifact card.

Artifacts are immutable. Publish a new one instead of editing an old one.

## Reading from an agent

Use the `artifacts` MCP tool, usually exposed as `ocman_artifacts`, to find
published artifacts. Do not search their original folders or old worktrees.
Uploaded files are immutable copies, and their source paths may no longer exist.

1. Call `{"action":"list","directory":"/repo"}` with the stored absolute
   project root, not a worktree path. If you don't know it, list without
   `directory` and identify the project using the returned `directory` fields.
   Omit `platform` and `session_id` to include other sessions
   in the project. Pass a nonempty `next_cursor` as `cursor` for the next page.
2. Select an artifact by its title, description, and items, then call
   `{"action":"get","artifact_id":"art_1"}` for its metadata and file URLs.
3. Resolve a file's root-relative `items[].url` against the known dashboard
   origin to fetch its contents, not against the MCP listener's port. Ask for
   the dashboard origin if it is unknown. Keep URLs relative in user-facing
   Markdown so links stay on the viewer's current domain. External links stay
   absolute. When password auth is enabled, `create`, `list`, and `get` return
   signed file URLs valid for five minutes, without a login cookie. Call `get`
   again if a URL expires.

The top-level `url` opens the browser page and still requires login when
password auth is enabled; it is not file content. A signed URL grants only
GET access to its one file, not metadata, other files, or interactive previews.
Deleting the artifact invalidates its file URLs immediately. The MCP
listener's port is not the file server. Items with `kind: "link"` point to
external URLs. Use each file's `name`, `mime`, and `size` to choose a reader,
downloading images or PDFs if the reader requires a local file. If fetching
fails or requires authentication, report that error instead of substituting
a file from the original source directory.

File URLs contain no domain or port. Agents fetching files must resolve these
paths against a reachable dashboard origin, not the MCP listener. Ask for that
origin if it is unknown. Treat signed URLs as temporary credentials.

## Storage

Artifact metadata lives in `state.db`. File bytes live next to it in
`artifacts/blobs/` (by default `~/.local/share/ocman/artifacts/blobs/`), named
by SHA-256, so identical content is stored once. The directory is created
with mode `0700`.

Each file may be at most **50 MB**. Larger files are rejected at publish
time.

## Browsing

- **Artifacts** in the main navigation (`/artifacts`) lists every artifact
  newest first, with a project filter, search, a count of stored bytes, and
  pagination. The command palette opens the same page.
- An artifact's page (`/artifacts/<id>`) previews its files, lists its links,
  links back to the originating session, and offers download, share, and
  delete. Video files (`video/*`) play in an inline player. HTML files
  (`text/html`) render in a sandboxed frame with scripts disabled; **Run scripts** opts that one file into an interactive preview
  (see below).
- If the artifact fails to load, **Retry** requests it again from the same
  owner without reloading the page. **Back to artifacts** returns to the
  previous filtered list when you opened the artifact from there. From a
  direct link or a session, it opens the list with the owner scope in the URL.
- The **Artifacts** tab in the session sidebar shows artifacts from this
  session and its subagents, or from the whole project. New artifacts appear
  live through the `ocman.artifact.created` event.

Before deleting, the confirmation names the artifact and explains that deleting
it revokes any live share links. The dialog starts with **Cancel** focused.

### Remote sessions

Artifacts remain stored on the machine that published them. A remote session's
artifact cards, sidebar, file previews and downloads resolve through the hub to
that owner over authenticated gRPC, as do files embedded with `embed_file`.
Expired embedded-file links are refreshed by their owner, not by the hub.
Disconnected owners show an error; the hub never substitutes a local file or
artifact. Remote artifact pages are read-only: sharing and deletion must be done
on the owning instance. The main Artifacts page defaults to this machine; links
from remote artifact pages retain their `remoteId` filter.

### STL previews

On an artifact's detail page, choose **Preview 3D** on an ASCII or binary STL.
Drag to rotate, scroll or pinch to zoom, and choose **Reset view** to return to
the starting angle. With the model focused, use the arrow keys to rotate and
the plus and minus keys to zoom. The preview is read-only and does not infer physical units.
Files over 16 MiB or 300,000 triangles, and browsers without WebGL 2, can still
download the original. Public share pages offer download without the 3D preview.

STL files embedded with `embed_file` also offer **Preview 3D** in the
conversation. The original file link remains beside the preview control.

The browser fetches artifact previews through the owner-routed artifact file
endpoint and conversation embeds through the owner-routed signed-file endpoint,
only after the click. It loads a separate Three.js viewer chunk and
parses geometry in a dedicated worker. Closing the preview releases the worker
and graphics resources. No CAD tools are required on the machine storing the file.

```mermaid
flowchart LR
  Detail[Artifact detail] -->|Preview 3D click| Viewer[Lazy Three.js viewer]
  Viewer -->|Read STL| File[Owner-routed artifact file]
  File -->|Bounded bytes| Viewer
  Viewer -->|Transfer buffer| Worker[STL parser worker]
  Worker -->|Transfer positions| Viewer
  Viewer --> Canvas[WebGL canvas]
```

### HTML previews

Artifact HTML is treated as untrusted, even when an agent wrote it.

- **Static (default).** The file is served with a sandbox CSP and
  `default-src 'none'`, and framed with an empty `sandbox` attribute: an opaque
  origin, no script, no external subresources or forms. Markup, inline CSS and
  embedded `data:`/`blob:` media render, so
  pre-rendered pages are readable; pages that build their DOM in JavaScript
  stay blank, and controls driven by script do nothing.
- **Interactive (opt-in, artifact page only).** **Run scripts** reloads the
  frame from `/api/artifacts/<id>/files/<n>/interactive`. Only that route
  sends `sandbox allow-scripts` plus a preview CSP (`default-src 'none'`,
  inline script and style, `data:`/`blob:` images, fonts and media,
  `form-action 'none'`, `base-uri 'none'`, `frame-ancestors 'self'`), and the
  frame grants the same single `allow-scripts` token. `allow-same-origin` is
  never granted, so the page runs on an opaque origin: it cannot read ocman's
  DOM, cookies or storage, and cannot fetch, open WebSockets, load external
  scripts, styles or images, open popups, submit forms, or navigate the ocman
  window. The opt-in is per file and remembered in this browser until
  **Stop scripts**. The
  route is a path segment, so a page that navigates itself with `?page=…`
  stays interactive.
- **Shared views and the session sidebar** stay static and say so; download
  the file to use it interactively. Downloads (`?download=1`) carry the
  original bytes; response headers, including the sandbox, are not saved
  with the file, so it runs normally when opened locally.

Residual risks of the interactive preview:

- The page can navigate its own frame anywhere, including an external URL
  carrying data it holds (its own content, or what the user typed into it).
  No shipping CSP directive prevents this. It cannot reach ocman data, so
  that data is limited to the artifact.
- It can use CPU or memory until the user stops it or leaves the page.
- Script-started downloads are blocked by the sandbox (no `allow-downloads`);
  the e2e suite checks this in Chromium and WebKit only.
- Self-contained pages only: external scripts, stylesheets, fonts, images and
  CDNs are blocked.

## Sharing

**Share** on an artifact page publishes an encrypted copy to the share relay
(the same `ocman-relay` used for conversation shares). Anyone with the link can
view and download it; the key stays in the URL fragment, so the relay only
stores ciphertext. Before creating a link, the dialog lists every link URL that
will become visible and every file with its size.

- A share is a snapshot written once. It does not follow later changes,
  and artifacts do not change anyway.
- The relay caps the encrypted size of each share (32 MiB by default) and the
  number of chunks. Ocman checks the artifact against the limits the relay
  reports before uploading and refuses the share rather than leaving a partial
  one. So a single 50 MB file can be stored locally but not shared through a
  default relay.
- **Revoke** deletes the share from the relay immediately. The link stops
  working; the local artifact stays.
- Sharing needs a configured relay (`-relay-url`, `OCMAN_RELAY_URL`, or the
  built-in default). Share management is localhost-only because it hands out
  decryption keys.

## Limitations

Artifacts are local to the ocman instance that stored them. A hub does not see
artifacts published on a connected remote, and an agent publishing through the
hub's MCP server can only target projects on the hub's machine.
