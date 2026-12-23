package state

import (
	"fmt"
	"testing"
)

func TestSidebarArchivesOnlyRequestedOwners(t *testing.T) {
	d := openTestStateDB(t)
	key := Key{Platform: "local", SessionID: "same"}
	other := Key{Platform: "remote:test", SessionID: "same"}
	for _, k := range []Key{key, other, {Platform: "local", SessionID: "unrelated"}} {
		if err := d.ArchiveSession(t.Context(), k.Platform, k.SessionID, 42); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.SetSetting(t.Context(), "session.archive_resurface", "activity"); err != nil {
		t.Fatal(err)
	}
	archives, mode, err := d.SidebarArchives(t.Context(), []Key{key})
	if err != nil || mode != "activity" || len(archives) != 1 || archives[key] != 42 {
		t.Fatalf("%v %q %v", archives, mode, err)
	}
	archives, _, err = d.SidebarArchives(t.Context(), nil)
	if err != nil || len(archives) != 0 {
		t.Fatalf("empty keys: %v %v", archives, err)
	}
	_ = d.Close()
	if _, _, err := d.SidebarArchives(t.Context(), []Key{key}); err == nil {
		t.Fatal("closed store accepted read")
	}
}

func BenchmarkSidebarPreferences(b *testing.B) {
	d := openTestStateDB(b)
	seedSidebarHistory(b, d)
	keys := make([]Key, 500)
	for i := range keys {
		keys[i] = Key{Platform: "local", SessionID: fmt.Sprintf("session-%d", i+1)}
	}
	for name, read := range map[string]func() error{
		"page-500-flags":   func() error { _, err := d.SidebarFlags(b.Context(), keys, nil); return err },
		"sticky":           func() error { _, err := d.SidebarSticky(b.Context()); return err },
		"watched-archives": func() error { _, _, err := d.SidebarArchives(b.Context(), keys[:1]); return err },
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := read(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
