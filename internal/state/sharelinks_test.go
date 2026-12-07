package state

import (
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestCreateAndGetShareLink(t *testing.T) {
	db := openTestStateDB(t)

	link, err := db.CreateShareLink(t.Context(), "opencode", "ses_123", 0)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}
	if link.Token == "" {
		t.Fatal("expected non-empty token")
	}
	if len(link.Token) < 40 {
		t.Errorf("token too short to be unguessable: %q (%d chars)", link.Token, len(link.Token))
	}
	if link.Platform != "opencode" || link.SessionID != "ses_123" {
		t.Errorf("unexpected link fields: %+v", link)
	}
	if link.CreatedAt == 0 {
		t.Error("expected createdAt to be set")
	}

	got, ok, err := db.GetActiveShareLink(t.Context(), link.Token)
	if err != nil {
		t.Fatalf("GetActiveShareLink: %v", err)
	}
	if !ok {
		t.Fatal("expected freshly created link to be active")
	}
	if got.SessionID != "ses_123" || got.Platform != "opencode" {
		t.Errorf("round-trip mismatch: %+v", got)
	}
}

func TestRevokeShareLink(t *testing.T) {
	db := openTestStateDB(t)

	link, err := db.CreateShareLink(t.Context(), "opencode", "ses_abc", 0)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	revoked, err := db.RevokeShareLink(t.Context(), "opencode", "ses_abc", link.Token)
	if err != nil {
		t.Fatalf("RevokeShareLink: %v", err)
	}
	if !revoked {
		t.Fatal("expected revoke to affect a row")
	}

	if _, ok, _ := db.GetActiveShareLink(t.Context(), link.Token); ok {
		t.Fatal("expected revoked link to be inactive")
	}

	// Revoking again is a no-op.
	revoked, err = db.RevokeShareLink(t.Context(), "opencode", "ses_abc", link.Token)
	if err != nil {
		t.Fatalf("RevokeShareLink (second): %v", err)
	}
	if revoked {
		t.Fatal("expected second revoke to affect no rows")
	}
}

func TestRevokeShareLinkScopedToSession(t *testing.T) {
	db := openTestStateDB(t)

	link, err := db.CreateShareLink(t.Context(), "opencode", "ses_owner", 0)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}

	// Wrong session must not be able to revoke it.
	revoked, err := db.RevokeShareLink(t.Context(), "opencode", "ses_other", link.Token)
	if err != nil {
		t.Fatalf("RevokeShareLink: %v", err)
	}
	if revoked {
		t.Fatal("expected revoke with mismatched session to affect no rows")
	}
	if _, ok, _ := db.GetActiveShareLink(t.Context(), link.Token); !ok {
		t.Fatal("link should still be active after a mismatched-session revoke attempt")
	}
}

func TestExpiredShareLinkIsInactive(t *testing.T) {
	db := openTestStateDB(t)

	past := time.Now().Add(-time.Hour).UnixMilli()
	link, err := db.CreateShareLink(t.Context(), "opencode", "ses_exp", past)
	if err != nil {
		t.Fatalf("CreateShareLink: %v", err)
	}
	if _, ok, _ := db.GetActiveShareLink(t.Context(), link.Token); ok {
		t.Fatal("expected expired link to be inactive")
	}
	links, _ := db.ListActiveShareLinks(t.Context(), "opencode", "ses_exp")
	if len(links) != 0 {
		t.Fatalf("expected expired link excluded from active list, got %d", len(links))
	}
}

func TestShareTokensAreUnique(t *testing.T) {
	db := openTestStateDB(t)

	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		l, err := db.CreateShareLink(t.Context(), "opencode", "ses_x", 0)
		if err != nil {
			t.Fatalf("CreateShareLink: %v", err)
		}
		if seen[l.Token] {
			t.Fatalf("duplicate token generated: %q", l.Token)
		}
		seen[l.Token] = true
	}
}
