package sessioncatalog

import (
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func openStore(t testing.TB) (*Store, *state.DB) {
	t.Helper()
	db := statetest.Open(t, Schema)
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func reservation() Reservation {
	return Reservation{RequestKey: "start-1", PayloadHash: strings.Repeat("ab", 32), OwnerID: "machine-1", Platform: "opencode", Directory: "/project", Title: "A session", Origin: Routine, OriginID: "routine-1"}
}

func binding() Binding {
	return Binding{OwnerID: "machine-1", Platform: "opencode", SourceKey: "source-1", NativeID: "native-1"}
}

func TestAnalyticsOriginRequiresExactOwner(t *testing.T) {
	s, _ := openStore(t)
	r := reservation()
	session, _, err := s.Reserve(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	key := [3]string{r.OwnerID, r.Platform, session.ID}
	origins, err := s.AnalyticsOrigins(t.Context(), [][3]string{key, {"wrong", r.Platform, session.ID}})
	if err != nil || len(origins) != 1 || origins[key] != "routine" {
		t.Fatalf("origins=%v err=%v", origins, err)
	}
}

func TestBindingCannotMoveOrStealIdentity(t *testing.T) {
	s, _ := openStore(t)
	r := reservation()
	r.RequestKey = "first"
	first, _, err := s.Reserve(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bind(t.Context(), first.ID, binding()); err != nil {
		t.Fatal(err)
	}
	row, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bind(t.Context(), row.ID, binding()); !errors.Is(err, ErrBindingConflict) {
		t.Fatalf("stolen binding: %v", err)
	}
	b := binding()
	b.NativeID = "different"
	if _, err := s.Bind(t.Context(), first.ID, b); !errors.Is(err, ErrTransition) {
		t.Fatalf("rebound: %v", err)
	}
	b.OwnerID = "wrong-owner"
	if _, err := s.Bind(t.Context(), row.ID, b); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner changed: %v", err)
	}
}

func TestFailedCreationIsDurableAndDoesNotAuthorizeRetry(t *testing.T) {
	s, _ := openStore(t)
	row, _, err := s.Reserve(t.Context(), reservation())
	if err != nil {
		t.Fatal(err)
	}
	failed, err := s.Fail(t.Context(), row.ID, "rejected before launch")
	if err != nil || failed.CreationState != CreationFailed {
		t.Fatalf("fail: %+v %v", failed, err)
	}
	if again, err := s.Fail(t.Context(), row.ID, failed.CreationError); err != nil || again != failed {
		t.Fatalf("failure replay: %+v %v", again, err)
	}
	replayed, created, err := s.Reserve(t.Context(), reservation())
	if err != nil || created || replayed != failed {
		t.Fatalf("failure retried: %+v %v %v", replayed, created, err)
	}
	if _, err := s.Bind(t.Context(), row.ID, binding()); !errors.Is(err, ErrTransition) {
		t.Fatalf("failed reservation bound: %v", err)
	}
	if _, err := s.Fail(t.Context(), row.ID, "different"); !errors.Is(err, ErrTransition) {
		t.Fatalf("failure changed: %v", err)
	}
}
