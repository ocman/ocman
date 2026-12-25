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

// Write publishes the setting to the supervisors sharing dataDir.
func Write(dataDir string, enabled bool) error {
	return mcpauth.WritePrivateFile(filepath.Join(dataDir, fileName), []byte(strconv.FormatBool(enabled)))
}

// Enabled reads the published setting for the data directory that holds
// tokenFile, the path every supervisor already receives. Anything unreadable
// means off.
func Enabled(tokenFile string) bool {
	if tokenFile == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(tokenFile), fileName))
	return err == nil && string(data) == "true"
}
