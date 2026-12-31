# Embed requested files directly

Users asking to see generated files should receive a viewable embed in the
same reply. Agents can already read temporary files from their terminals, but
have treated their location outside the checkout as a reason to wait for
another request.

## Decision

The MCP tool description and bundled session skill tell agents to embed
requested files directly using their absolute paths on the session host,
including `/tmp` and macOS `/private/tmp`. The tool serves a signed URL for a
regular file and returns the Markdown the agent should include in its reply.

## Consequences

An embed depends on the source file remaining available. Publish an artifact
when the user needs a durable copy. See [Embedding generated assets](../features/mcp.md#embedding-generated-assets).
