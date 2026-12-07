package owned

import (
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestEventStatusFailsClosedWithoutPersistedHistory(t *testing.T) {
	a, p, _ := fixture(t)
	identity, err := a.historyIdentity(t.Context(), "not-ingested")
	if err != nil {
		t.Fatal(err)
	}
	a.native = &nativeEventObserver{nativePlatform: p}
	observer := platforms.OpenCodeObserver(a)
	if _, err := observer.SessionStatusOnPort(identity.ID, "port"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing history status: %v", err)
	}
	_ = a.history.Close()
	if _, err := observer.SessionStatusOnPort(identity.ID, "port"); err == nil {
		t.Fatal("closed history accepted")
	}
}
