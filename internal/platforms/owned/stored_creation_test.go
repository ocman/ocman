package owned

import (
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

func TestCreationMetadataIsStoredBeforePublicationAndNeverOverwritesIngestion(t *testing.T) {
	_, p, store := fixture(t)
	// A fresh read model: creation registers the source instance itself.
	history := statev2test.Open(t)
	a, err := New(t.Context(), p, store, history, "owner")
	if err != nil {
		t.Fatal(err)
	}
	created, err := a.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: "/new", Title: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CommitCreation(t.Context(), created.ID); err != nil {
		t.Fatal(err)
	}
	row, err := a.SessionMetadata(t.Context(), created.ID)
	if err != nil || row.Directory != "/new" || row.Title != "new" {
		t.Fatalf("creation metadata not readable from statev2: %+v %v", row, err)
	}
	instance, err := history.FindInstance(t.Context(), "owner", "test", "source")
	if err != nil || instance.ID != statev2.SourceInstanceID("owner", "test", "source") {
		t.Fatalf("source identity drift: %+v %v", instance, err)
	}
	key := statev2.Key{InstanceID: instance.ID, SessionID: created.ID}
	s, err := history.SessionState(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	s.Title = "ingested"
	s.Extensions = json.RawMessage(`{"SourceChild":false}`)
	if _, err := history.Commit(t.Context(), statev2.Batch{Session: s, ExpectedRevision: s.Revision}); err != nil {
		t.Fatal(err)
	}
	if err := a.CommitCreation(t.Context(), created.ID); err != nil {
		t.Fatal(err)
	}
	if row, err := a.SessionMetadata(t.Context(), created.ID); err != nil || row.Title != "ingested" {
		t.Fatalf("creation retry overwrote imported metadata: %+v %v", row, err)
	}
}
