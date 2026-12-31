package server

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/ocman/ocman/internal/analytics"
	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
)

// WithHistoryPricing configures pricing for retained history with no registered adapter.
func (s *Server) WithHistoryPricing(prices db.CostCalculator) *Server {
	s.historyPricing = prices
	return s
}

// WithConversationHistory installs owner-local ingestion before modules
// are built. The caller owns the database lifetime and closes it only after
// Start returns, when the module's independent workers have all been joined.
// A nil store leaves historical readers unavailable, never platform-backed.
func (s *Server) WithConversationHistory(store *statev2.DB, ownerID string) *Server {
	if store == nil {
		return s
	}
	s.historyOwner = ownerID
	s.historyCommits = newHistoryCommits()
	store.OnCommitted(s.historyCommits.observe)
	deps := conversationingest.Deps{Store: store, OwnerID: ownerID,
		OnError: func(platform, instanceID, sessionID string, err error) {
			log.WithError(err).WithFields(log.Fields{"platform": platform, "instance_id": instanceID, "session_id": sessionID}).Warn("conversation history repair failed; will retry")
		}}
	if s.stateDB != nil {
		deps.OnInitialImport = s.autoArchiveModule().InitialImport
		deps.Tasks = s.taskManager()
		catalogue, _ := sessioncatalog.New(s.stateDB)
		s.sessions.WithSessionCatalogue(catalogue, ownerID)
	}
	for _, entry := range s.registry.Entries() {
		adapter := entry.Platform
		if remoteID, _ := platforms.SplitPlatformID(string(entry.Key)); remoteID != "" {
			continue
		}
		if reader, ok := adapter.(platforms.HistoryReader); ok {
			deps.Sources = append(deps.Sources, conversationingest.Source{AdapterID: string(entry.Key), Label: adapter.DisplayName(), Reader: reader})
		}
	}
	s.historyIngest = conversationingest.NewModule(deps)
	for _, entry := range s.registry.Entries() {
		adapter := entry.Platform
		if binder, ok := adapter.(platforms.StoredHistoryBinder); ok {
			binder.BindStoredHistory(platforms.StoredHistoryHooks{
				Notify: func(id string) { s.historyIngest.Notify(string(entry.Key), id) },
				Await: func(ctx context.Context, id string) bool {
					return s.historyIngest.AwaitStored(ctx, string(entry.Key), id)
				},
				Refresh: func(ctx context.Context, id string) error {
					return s.historyIngest.RefreshStored(ctx, string(entry.Key), id)
				},
			})
		}
	}
	s.historyAnalytics = &analytics.HistoryAnalytics{Store: store, Helpers: statev2.HelperInstanceID(ownerID), CheckedAt: s.historyIngest.LastCheckedAt, Instances: func() ([]string, bool) {
		ids, complete := s.historyIngest.AnalyticsInstances()
		// Only local adapters contribute to owner-local history. Remote
		// discovery must not invalidate an otherwise completed local import.
		for _, entry := range s.registry.Entries() {
			if remoteID, _ := platforms.SplitPlatformID(string(entry.Key)); remoteID != "" {
				continue
			}
			found := false
			for _, source := range deps.Sources {
				found = found || source.AdapterID == string(entry.Key)
			}
			if !found {
				return ids, false
			}
		}
		return ids, complete
	}}
	return s
}

func (s *Server) observeHistoryChange(event string, data []byte) {
	if s.historyIngest == nil {
		return
	}
	switch event {
	case "ocman.session.changed", "ocman.session.activity", "ocman.session.idle", "ocman.session.status":
	default:
		return
	}
	var change struct {
		Platform  string `json:"platform"`
		SessionID string `json:"sessionID"`
		Session   struct {
			Platform string `json:"platform"`
		} `json:"session"`
	}
	if json.Unmarshal(data, &change) != nil {
		return
	}
	// A creation event names its platform only in the session it carries.
	platform := cmp.Or(change.Platform, change.Session.Platform)
	if _, ok := s.registry.Get(platforms.ID(platform)); !ok {
		// Workers are per connection, and events may name only the kind. A hint
		// left without a platform reaches every source, and those that do not
		// own the session fail to read it.
		platform = s.sessionRoute(platform, change.SessionID)
	}
	s.historyIngest.Observe(platform, change.SessionID)
}
