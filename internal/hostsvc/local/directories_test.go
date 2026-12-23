package local

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
)

func TestDirectoryExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var host hostsvc.DirectoryChecker = &Host{}
	for path, want := range map[string]bool{dir: true, file: false, filepath.Join(dir, "missing"): false} {
		if got := host.DirectoryExists(t.Context(), path); got != want {
			t.Errorf("DirectoryExists(%q) = %v, want %v", path, got, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if host.DirectoryExists(ctx, dir) {
		t.Error("canceled check reported a directory")
	}
}
