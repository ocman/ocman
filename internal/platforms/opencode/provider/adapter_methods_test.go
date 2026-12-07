package opencode

import (
	"context"
	"testing"

	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

// These tests cover the otherwise-uncovered Adapter delegation
// methods (Sessions, Owns, Session, SessionsInactiveBefore,
// SessionChanges, NewWithPricing). They use the same
// newTestDBWithSession helper as the live-path tests so the schema
// and seed data stay in one place.

func TestAdapter_Sessions_NilDBReturnsEmpty(t *testing.T) {
	a := New(nil, nil, nil, ocapi.Auth{})
	got, err := a.Sessions(context.Background(), "", 0)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if got != nil {
		t.Errorf("Sessions on nil DB = %v, want nil", got)
	}
}
