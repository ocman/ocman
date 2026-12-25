package server

import (
	"path/filepath"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/promptsuggestmod"
)

func (s *Server) promptSuggestionsModule() *promptsuggestmod.Module {
	return s.promptSuggestionsMod.get(func() *promptsuggestmod.Module {
		d := promptsuggestmod.Deps{Publish: func(enabled bool) error {
			if s.mcpTokenFile == "" {
				return nil // no data directory is shared with supervisors
			}
			return promptsuggest.Write(promptsuggest.Path(filepath.Dir(s.mcpTokenFile)), enabled)
		}}
		if s.stateDB != nil {
			d.Store = s.stateDB // untyped nil otherwise
		}
		return promptsuggestmod.NewModule(d)
	})
}
