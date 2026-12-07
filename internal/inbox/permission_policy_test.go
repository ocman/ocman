package inbox

import (
	"testing"
)

func TestNativeAuditTombstoneKeepsNamedInboxNavigation(t *testing.T) {
	f := newPermissionFixture(t)
	key, err := f.adapter.PermissionInboxKey(t.Context(), "opencode", f.id, "request")
	if err != nil {
		t.Fatal(err)
	}
	// An auto-approval or manual-rule path can archive before the Inbox hook.
	if err := f.store.ResolvePermissionInboxItemKey(t.Context(), key, "opencode", f.id, "request"); err != nil {
		t.Fatal(err)
	}
	f.m.NotifyPermission(f.permission(f.connection))
	items, err := f.store.ListArchivedInboxItems(t.Context())
	if err != nil || len(items) != 1 || items[0].Session.Platform != f.connection || items[0].Permission.Platform != f.connection {
		t.Fatalf("audit namespace leaked into named Inbox navigation: %+v, %v", items, err)
	}
}
