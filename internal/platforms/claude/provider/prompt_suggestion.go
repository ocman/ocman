package claudeprovider

import (
	"encoding/json"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// suggestPrompt publishes the CLI's predicted next prompt. It arrives after
// the turn's idle edge, so a turn accepted meanwhile makes it stale. A child
// kept alive by a task can still suggest after the owner opted out.
func (l *live) suggestPrompt(p *proc, raw []byte) {
	var m struct {
		Suggestion string `json:"suggestion"`
	}
	_ = json.Unmarshal(raw, &m)
	text := strings.TrimSpace(m.Suggestion)
	if text == "" || len(text) > providerprotocol.MaxPromptSuggestionBytes || !promptsuggest.Enabled(l.opts.PromptSuggestionsPath) {
		return
	}
	_, err := l.sup.PublishIf(func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.procs[p.id] == p && !p.busy && len(l.waits[p.id]) == 0
	}, func(providerprotocol.Event) {}, providerprotocol.PromptSuggestion{SessionID: p.id, Text: text}.Event())
	if err != nil {
		// A hint never fails the settled turn it follows.
		log.WithError(err).WithField("native_session_id", p.id).Warn("claude: publishing a suggested prompt")
	}
}
