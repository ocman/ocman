package server

import (
	"testing"

	"github.com/ocman/ocman/internal/statev2"
)

func TestCanonicalHistoryDoesNotInstallNativeLegacyIndexer(t *testing.T) {
	s, id := canonicalHTTPFixture(t)
	if err := s.registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s.WithConversationHistory(s.historyAnalytics.Store, "owner")
	for _, feature := range s.modules() {
		if feature.Name() == "session-catalogue" {
			t.Fatal("canonical history startup installed native legacy indexer")
		}
	}
	if got, err := s.historySessionPublicID(t.Context(), "fixture", id); err == nil && got == id {
		t.Fatal("canonical history identity bypassed physical-source validation")
	}
}

func TestHelperUsageLinksToItsConversation(t *testing.T) {
	s, id := canonicalHTTPFixture(t)
	if err := s.registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s.WithConversationHistory(s.historyAnalytics.Store, "owner")
	helper := "ocm_11111111-1111-4111-8111-111111111111"
	if err := s.historyAnalytics.Store.RecordHelperUsage(t.Context(), "owner", statev2.HelperUsage{ID: helper, SessionID: id,
		Models: []statev2.HelperModelUsage{{Model: "m", Input: 1}}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.historySessionPublicID(t.Context(), statev2.HelperInstanceID("owner"), helper); err != nil || got != id {
		t.Fatalf("helper usage links to %q, %v", got, err)
	}
}
