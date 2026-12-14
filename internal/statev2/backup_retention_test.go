package statev2

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRotateBackupsRequiresVerifiedSuccessor(t *testing.T) {
	d := openTestDB(t)
	now := time.Now()
	snapshot := func(at time.Time) string {
		path := filepath.Join(filepath.Dir(d.path), fmt.Sprintf("statev2.backup-v%d-%d.db", len(migrations), at.UnixMilli()))
		if err := writeSnapshot(d.db, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old := snapshot(now)
	latest := snapshot(now.Add(time.Hour))
	if err := d.RotateBackups(t.Context(), now.Add(6*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	later := now.Add(9 * 24 * time.Hour)
	if err := os.WriteFile(latest+"-wal", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.RotateBackups(t.Context(), later); err == nil {
		t.Fatal("accepted active backup")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(latest + "-wal"); err != nil {
		t.Fatal(err)
	}
	if err := d.RotateBackups(t.Context(), later); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old backup retained")
	}
	if _, err := os.Stat(latest); err != nil {
		t.Fatal(err)
	}
}
