package app

import (
	"bytes"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// Logins are signed with this key: they survive a restart, but a changed
// password must end them.
func TestPasswordChangeEndsExistingLogins(t *testing.T) {
	store, err := state.Open(statetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key := func(password string) []byte {
		t.Helper()
		cfg, err := authConfig(t.Context(), store, password, time.Hour, false)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.HMACKey
	}
	before := key("old")
	secret, err := store.AuthSecret(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key("old"), before) {
		t.Fatal("a restart with the same password ended logins")
	}
	if bytes.Equal(key("new"), before) {
		t.Fatal("logins survived a password change")
	}
	// Going back to an old password must not revive the logins it ended.
	if bytes.Equal(key("old"), before) {
		t.Fatal("restoring the old password revived its logins")
	}
	// Remote tokens are encrypted with this secret, so it must not rotate.
	if after, err := store.AuthSecret(t.Context()); err != nil || !bytes.Equal(after, secret) {
		t.Fatalf("password change rotated the stored secret: %v", err)
	}
}
