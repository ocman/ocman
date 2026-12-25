// Package promptsuggest shares the suggested-prompts setting with provider
// supervisors. They outlive the dashboard and never open state.db, so the
// dashboard mirrors the setting into a file in the ocman data directory.
package promptsuggest

import (
	"os"
	"path/filepath"
	"strconv"

	"github.com/ocman/ocman/internal/mcpauth"
)

// SettingKey stores the instance-wide setting. Unset means off: generating
// suggestions can add platform usage.
const SettingKey = "session.prompt_suggestions"

const fileName = "prompt-suggestions"

// Path is where the owner's data directory holds the published setting.
func Path(dataDir string) string { return filepath.Join(dataDir, fileName) }

// Write publishes the setting to the supervisors that were given path.
func Write(path string, enabled bool) error {
	return mcpauth.WritePrivateFile(path, []byte(strconv.FormatBool(enabled)))
}

// Enabled reads the published setting. An empty path or anything unreadable
// means off.
func Enabled(path string) bool {
	if path == "" {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && string(data) == "true"
}
