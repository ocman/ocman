// Package mcpskills bundles instructions for using Ocman's MCP tools at runtime.
package mcpskills

import (
	_ "embed"
	"slices"
)

//go:embed skills/ocman-factory/SKILL.md
var factory []byte

//go:embed skills/ocman-routines/SKILL.md
var routines []byte

//go:embed skills/ocman-sessions/SKILL.md
var sessions []byte

//go:embed skills/ocman-inbox/SKILL.md
var inbox []byte

//go:embed skills/ocman-artifacts/SKILL.md
var artifacts []byte

// Catalog returns the bundled skills keyed by their installation names.
func Catalog() map[string][]byte {
	return map[string][]byte{
		"ocman-factory":   slices.Clone(factory),
		"ocman-routines":  slices.Clone(routines),
		"ocman-sessions":  slices.Clone(sessions),
		"ocman-inbox":     slices.Clone(inbox),
		"ocman-artifacts": slices.Clone(artifacts),
	}
}
