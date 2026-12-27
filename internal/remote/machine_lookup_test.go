package remote

import "testing"

func TestInventoryLoaded(t *testing.T) {
	m := newInvManager(t)
	m.inventory["empty"] = nil
	if !m.InventoryLoaded("empty") || m.InventoryLoaded("pending") {
		t.Fatal("a read empty inventory must differ from an unread one")
	}
}

func TestRemotePlatformSelectable(t *testing.T) {
	conn := connectedConn("box", "box")
	conn.connectionPlatforms = []ConnectionPlatformMetadata{
		{ID: "cnx_ready", Kind: "claudecode", Selectable: true},
		{ID: "cnx_disabled", Kind: "claudecode"},
		{ID: "opencode", Kind: "opencode"}, // older owners report no state
	}
	for base, want := range map[string]bool{"cnx_ready": true, "cnx_disabled": false, "opencode": true, "gone": false} {
		if got := newRemotePlatform(conn, base, nil).Selectable(); got != want {
			t.Errorf("%s selectable = %v", base, got)
		}
	}
}
