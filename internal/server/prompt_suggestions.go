package server

import (
	"context"
	"path/filepath"
	"strconv"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/promptsuggest"
)

type promptSuggestionsView struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) promptSuggestionsSetting() httpx.SettingRoute[promptSuggestionsView] {
	return httpx.SettingRoute[promptSuggestionsView]{
		Name: "suggested prompts", Available: s.hasStateDB,
		Get: func(ctx context.Context) (any, error) {
			value, _, err := s.stateDB.GetSetting(ctx, promptsuggest.SettingKey)
			return promptSuggestionsView{Enabled: value == "true"}, err
		},
		Set: func(ctx context.Context, body promptSuggestionsView) error {
			if err := s.stateDB.SetSetting(ctx, promptsuggest.SettingKey, strconv.FormatBool(body.Enabled)); err != nil {
				return err
			}
			return s.publishPromptSuggestions(body.Enabled)
		},
	}
}

// syncPromptSuggestions republishes the saved setting at startup, so a setting
// edited in the config file or a deleted copy reaches the supervisors.
func (s *Server) syncPromptSuggestions(ctx context.Context) {
	if !s.hasStateDB() {
		return
	}
	value, _, err := s.stateDB.GetSetting(ctx, promptsuggest.SettingKey)
	if err == nil {
		err = s.publishPromptSuggestions(value == "true")
	}
	if err != nil {
		log.WithError(err).Error("publishing the suggested prompts setting to supervisors")
	}
}

func (s *Server) publishPromptSuggestions(enabled bool) error {
	if s.mcpTokenFile == "" {
		return nil // no data directory is shared with supervisors
	}
	return promptsuggest.Write(filepath.Dir(s.mcpTokenFile), enabled)
}
