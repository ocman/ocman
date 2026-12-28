package app

import (
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestSourceResolverSeparatesMissingFromUnreadable(t *testing.T) {
	core := statetest.Open(t, platformconnections.Schema)
	resolve := sourceResolver("owner", platformconnections.New(core))
	if _, err := resolve(t.Context(), "other", "opencode", "source"); !errors.Is(err, platforms.ErrPlatformUnreachable) {
		t.Errorf("another owner: %v", err)
	}
	if _, err := resolve(t.Context(), "owner", "opencode", "source"); !errors.Is(err, platforms.ErrNotFound) {
		t.Errorf("unrecorded source: %v", err)
	}
	if err := core.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(t.Context(), "owner", "opencode", "source"); err == nil || errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrPlatformUnreachable) {
		t.Errorf("unreadable connections: %v", err)
	}
}
