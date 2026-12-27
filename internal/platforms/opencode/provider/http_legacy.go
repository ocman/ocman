package opencode

import "context"

// Package helpers retain the legacy process-default transport. Named account
// callers use the corresponding Adapter methods instead.
func InvalidateCatalogsForPort(port string) { legacyHTTP().InvalidateCatalogsForPort(port) }
func AgentNames(ctx context.Context, port, directory string) []string {
	return legacyHTTP().AgentNames(ctx, port, directory)
}
func ProjectCatalog(ctx context.Context, endpoint, directory string) (agents, models []string, err error) {
	return legacyHTTP().ProjectCatalog(ctx, endpoint, directory)
}
func WorktreeName(ctx context.Context, port, directory, prompt string) (string, error) {
	return legacyHTTP().WorktreeName(ctx, port, directory, prompt)
}
