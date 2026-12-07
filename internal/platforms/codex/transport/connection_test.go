package codextransport

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/platformconnections"
)

func storedConnection(t *testing.T, r *rig, home string) *ConnectionConfig {
	t.Helper()
	s := platformconnections.New(r.store)
	if _, err := s.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(t.Context(), platformconnections.Input{Kind: "codex", Name: "Test account", Configuration: "isolated", Directory: canonical, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return &ConnectionConfig{ID: c.ID, Home: home}
}

func TestNamedConnectionNeverFallsBack(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct {
		name, id, home, data string
	}{
		{"missing-home", "cnx_" + uuid.NewString(), "", r.data},
		{"relative-home", "cnx_" + uuid.NewString(), "relative", r.data},
		{"missing-id", "", t.TempDir(), r.data},
		{"name-as-id", "Codex Work", t.TempDir(), r.data},
		{"traversal-id", "../other", t.TempDir(), r.data},
		{"missing-data", "cnx_" + uuid.NewString(), t.TempDir(), ""},
		{"relative-data", "cnx_" + uuid.NewString(), t.TempDir(), "relative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p, err := newPlatform(ctx, Config{DataDir: tc.data, Connection: &ConnectionConfig{ID: tc.id, Home: tc.home}}, launcher{exe: r.exe, cli: r.exe, acp: r.exe})
			if p != nil {
				p.Close()
			}
			if err == nil || p != nil {
				t.Fatal("invalid named connection fell back to the machine account")
			}
		})
	}
}

func TestLegacyCodexWithoutStateKeepsNilProviderStore(t *testing.T) {
	r := newRig(t)
	p, err := newPlatform(t.Context(), Config{DataDir: r.data}, launcher{exe: r.exe, cli: r.exe, acp: r.exe})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.mgr.State != nil {
		t.Fatal("nil owner DB became a non-nil provider state interface")
	}
}
