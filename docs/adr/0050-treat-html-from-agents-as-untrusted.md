# Treat HTML from agents as untrusted

Agents publish HTML reports, and conversations contain images from other sites. Shown carelessly, that content could run scripts next to ocman's own page or make the browser contact other servers.

## Decision

Artifact HTML is untrusted, even when an agent wrote it. The browser enforces the limits.

- **Previews are static by default.** The file is shown in a sandboxed frame with its own opaque origin, without scripts, forms or external resources.
- **Scripts are opt-in per file.** **Run scripts** on the artifact page loads the file from a separate route that allows inline scripts. It never gets `allow-same-origin`, so it cannot reach ocman's page, cookies or storage.
- **An interactive page still has no network access for its resources.** Fetches, WebSockets and external scripts, styles, fonts and images are blocked.
- **Shared views and the session sidebar are always static.**
- **The dashboard has its own content security policy.** It blocks external images and limits WebSockets to the serving host and port.
- **External images in a conversation need consent for each image.** The image then loads in a separate frame without scripts. Ocman's server does not fetch it. Consent ends on reload and is not offered in public shared views.

## Consequences

Pages that build their content with JavaScript stay blank until the user runs scripts, and pages that need a CDN do not work in the preview.

Two risks remain for an interactive page. It can navigate its own frame to another site and take along the data it holds, because no available browser policy prevents that. It can also use CPU and memory until the user stops it. An external image that the user allows can still reveal their IP address or that site's cookies.

Details are in [HTML previews](../features/artifacts.md#html-previews) and [Security boundary](../features/mcp.md#security-boundary).
