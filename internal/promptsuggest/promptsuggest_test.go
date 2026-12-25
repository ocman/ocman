package promptsuggest

import (
	"testing"
)

func TestPublishedSetting(t *testing.T) {
	path := Path(t.TempDir())
	if Enabled("") || Enabled(path) {
		t.Fatal("an unpublished setting must read as off")
	}
	for _, want := range []bool{true, false} {
		if err := Write(path, want); err != nil {
			t.Fatal(err)
		}
		if got := Enabled(path); got != want {
			t.Fatalf("Enabled = %v, want %v", got, want)
		}
	}
}
