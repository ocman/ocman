package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	mcplib "github.com/mark3labs/mcp-go/mcp"

	"github.com/ocman/ocman/internal/httpx"
)

// FileSigner mints a browser-reachable URL for an absolute path. The
// server package supplies it (Server.FileURL); the MCP package stays
// unaware of tokens, keys and routes.
type FileSigner func(context.Context, string) (string, error)

// fileTools holds the dependencies for the asset-embedding tool.
type fileTools struct {
	sign FileSigner
}

// embedFileTool returns the tool definition for embed_file.
func embedFileTool() mcplib.Tool {
	return mcplib.NewTool("embed_file",
		mcplib.WithDescription(
			"Show a file from disk inside the conversation. Returns a URL plus a "+
				"ready-to-paste markdown snippet — include that snippet in your reply "+
				"so the user can actually see it. Images and SVGs render inline in the "+
				"conversation, videos (MP4, WebM, MOV) as an inline player, and STL files with an interactive 3D preview; PDFs and "+
				"other types become a link the browser opens or downloads. Use this "+
				"whenever you generate or want to show a picture, diagram, SVG, video, PDF, chart or other non-text artifact — the user cannot "+
				"open a file path, only what you embed. When asked to show a file, embed it in the same reply."),
		mcplib.WithString("path",
			mcplib.Required(),
			mcplib.Description("Absolute path to the file on the session host. Temporary files under /tmp and /private/tmp are supported."),
		),
		mcplib.WithString("label",
			mcplib.Description("Optional link/alt text. Defaults to the file name."),
		),
	)
}

// handleEmbedFile handles the embed_file tool call.
func (t *fileTools) handleEmbedFile(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	path, err := req.RequireString("path")
	if err != nil {
		return mcplib.NewToolResultError("path is required"), nil
	}
	if t.sign == nil {
		return mcplib.NewToolResultError("file embedding is unavailable"), nil
	}
	if !filepath.IsAbs(path) {
		return mcplib.NewToolResultError("path must be absolute"), nil
	}
	path = filepath.Clean(path)

	info, err := os.Stat(path)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("cannot read %s: %v", path, err)), nil
	}
	if !info.Mode().IsRegular() {
		return mcplib.NewToolResultError(fmt.Sprintf("%s is not a regular file", path)), nil
	}

	url, err := t.sign(ctx, path)
	if err != nil {
		return mcplib.NewToolResultError(fmt.Sprintf("building file URL: %v", err)), nil
	}

	name := filepath.Base(path)
	label := req.GetString("label", "")
	if label == "" {
		label = name
	}

	return toolResultJSON(map[string]interface{}{
		"url":      url,
		"name":     name,
		"size":     info.Size(),
		"markdown": fileMarkdown(label, url, name),
		"hint":     "Include the markdown value verbatim in your reply to the user.",
	}), nil
}

// fileMarkdown marks images, videos and STL files for conversation previews.
// Signed URLs hide the file name, so videos and STL links carry a type title.
func fileMarkdown(label, url, name string) string {
	if ct := httpx.VideoContentType(name); ct != "" {
		return "![" + label + "](" + url + " \"" + ct + "\")"
	}
	if strings.EqualFold(filepath.Ext(name), ".stl") {
		return "[" + label + "](" + url + " \"model/stl\")"
	}
	if isInlineImage(name) {
		return "![" + label + "](" + url + ")"
	}
	return "[" + label + "](" + url + ")"
}

// isInlineImage reports whether a file name has an extension browsers
// render inside an <img> tag.
func isInlineImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".avif", ".bmp", ".ico":
		return true
	}
	return false
}
