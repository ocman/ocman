package state

import (
	"encoding/json"
	"strings"
)

// The allowlist separates deployment/user configuration from generated keys,
// per-session policy snapshots, checkpoints and other runtime settings. Dedicated
// feature tables are not part of this first migration.
var fileSettingKeys = map[string]bool{
	"platforms.enabled":             true,
	"platform.default":              true,
	"session.default_agent":         true,
	"session.archive_resurface":     true,
	"session.prompt_suggestions":    true,
	"judge_model":                   true,
	AutoApproveDefaultSettingKey:    true,
	"judge_endpoint":                true,
	"judge_delay":                   true,
	"prompt_sections":               true,
	"auto_archive":                  true,
	"model_fallthrough":             true,
	"notifications.badge":           true,
	"projects.idle_timeout_minutes": true,
	"sharing_enabled":               true,
	"usage.collection_enabled":      true,
	"pr_prompt_template":            true,
	"issue_prompt_template":         true,
	"review_prompt_template":        true,
	"feedback_prompt_template":      true,
	"checks_prompt_template":        true,
	"conflicts_prompt_template":     true,
	"link_preview_rules":            true,
	"preview_apps":                  true,
	"webhook.relay_url":             true,
	"webhook.enrollment_token":      true,
	"webhook.enrollment_relay_url":  true,
}

// retiredFileSettingKeys no longer do anything. They stay accepted so that an
// existing config file does not stop ocman from starting after an upgrade.
var retiredFileSettingKeys = map[string]bool{
	"beta.factory":                 true,
	"worktree.inherit_permissions": true,
}

func isFileSetting(key string) bool {
	return fileSettingKeys[key] || strings.HasPrefix(key, "project:") || strings.HasPrefix(key, "project-defaults:")
}

func isFileSecret(key string) bool {
	return key == "preview_apps" || key == "webhook.enrollment_token"
}

// fileSettingValue decodes only settings whose public contract is structured
// JSON. Templates and other text remain strings even if they look like JSON.
func fileSettingValue(key, value string) any {
	structured := strings.HasPrefix(key, "project:") || strings.HasPrefix(key, "project-defaults:")
	switch key {
	case AutoApproveDefaultSettingKey:
		return value == "true"
	case "auto_archive", "model_fallthrough", "notifications.badge", "link_preview_rules", "prompt_sections":
		structured = true
	}
	if structured {
		var decoded any
		if json.Unmarshal([]byte(value), &decoded) == nil {
			switch decoded.(type) {
			case map[string]any, []any:
				return decoded
			}
		}
	}
	return value
}
