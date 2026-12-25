package promptsuggest

import (
	"path/filepath"
	"testing"
)

func TestSettingReachesSupervisorsBesideTheirTokenFile(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "mcp-token")
	if Enabled("") || Enabled(token) {
		t.Fatal("an unpublished setting must read as off")
	}
	for _, want := range []bool{true, false} {
		if err := Write(dir, want); err != nil {
			t.Fatal(err)
		}
		if got := Enabled(token); got != want {
			t.Fatalf("Enabled = %v, want %v", got, want)
		}
	}
}
