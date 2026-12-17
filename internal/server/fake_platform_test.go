package server

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

// fakePlatform is the shared configurable Platform. Tests wire it into a
// Registry alongside the real OpenCode adapter to exercise cross-platform
// handler paths without a second adapter with its own data store.
type fakePlatform = platformtest.Fake

// canonicalFake is a fakePlatform that declares Ocman session IDs, standing
// in for the canonical adapter a remote owner serves.
type canonicalFake struct{ *fakePlatform }

func (canonicalFake) CanonicalSessionIDs() bool { return true }

// enableRemoteOwner completes an owner's Ocman session cutover, as startup
// does before serving; owners refuse the hub until then.
func enableRemoteOwner(t *testing.T, registry *platforms.Registry) {
	t.Helper()
	if !registry.CanonicalSessionIDs() {
		if err := registry.EnableCanonicalSessions(); err != nil {
			t.Fatal(err)
		}
	}
}

// remoteSessionID is an Ocman session ID served by a remote owner fixture.
const remoteSessionID = "ocm_00000000-0000-4000-8000-0000000000e1"
