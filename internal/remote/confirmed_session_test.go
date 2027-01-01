package remote

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// modelsPlatform has a session its listing leaves out, until it is deleted.
type modelsPlatform struct {
	*fakePlatform
	err error
}

func (p *modelsPlatform) SessionModels(context.Context, string) (*platforms.SessionModelsResponse, error) {
	return &platforms.SessionModelsResponse{}, p.err
}

func TestModelReadConfirmsAnUnlistedSessionWhileConnected(t *testing.T) {
	fp := &modelsPlatform{fakePlatform: &fakePlatform{id: "claudecode"}}
	reg := platforms.NewRegistry()
	reg.Register(fp)
	conn := NewRemoteConn(startOwnedRemote(t, "tok", "rid", reg, "claudecode"), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	rp := newRemotePlatform(conn, "claudecode", func() string { return "Box" })
	read := func(ctx context.Context, fails bool) {
		t.Helper()
		if _, err := rp.SessionModels(ctx, testSessionID); (err != nil) != fails {
			t.Fatalf("SessionModels = %v, want failure %v", err, fails)
		}
	}
	confirmed := func(want bool) {
		t.Helper()
		if got := rp.ConfirmedSession(t.Context(), testSessionID); got != want {
			t.Fatalf("confirmed = %v, want %v", got, want)
		}
	}
	confirmed(false)
	read(t.Context(), false)
	confirmed(true)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	read(cancelled, true)
	confirmed(true)
	if rp.Owns(t.Context(), testSessionID) {
		t.Fatal("a model read changed session routing")
	}
	fp.err = platforms.ErrNotFound
	read(t.Context(), true)
	confirmed(false)
	fp.err = nil
	read(t.Context(), false)
	conn.Close()
	confirmed(false)
}

func TestRemovingASessionRevokesItsConfirmation(t *testing.T) {
	fp := &identityOwnerPlatform{fakePlatform: &fakePlatform{id: "opencode"}}
	reg := platforms.NewRegistry()
	reg.Register(fp)
	conn := NewRemoteConn(startOwnedRemote(t, "tok", "rid", reg, "opencode"), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	rp := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	if _, err := rp.SessionModels(t.Context(), testSessionID); err != nil || !rp.ConfirmedSession(t.Context(), testSessionID) {
		t.Fatalf("session not confirmed: %v", err)
	}
	if err := rp.DisposeSession(t.Context(), platforms.DisposeSessionRequest{SessionID: testSessionID}); err != nil {
		t.Fatal(err)
	}
	if rp.ConfirmedSession(t.Context(), testSessionID) {
		t.Fatal("a removed session is still confirmed")
	}
}
