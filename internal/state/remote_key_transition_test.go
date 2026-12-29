package state

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/mcpauth"
)

func TestSecretsSurviveEnablingPassword(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	token, err := mcpauth.Ensure(ctx, db, filepath.Join(dir, mcpauth.FileName))
	if err != nil {
		t.Fatal(err)
	}
	id, err := db.AddRemote(ctx, "example:123", "old-remote", "old")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSecretSetting(ctx, "old-secret", "old-value"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSecretSetting(ctx, "preview_apps", `[{"kind":"github","clientId":"id","clientSecret":"legacy"}]`); err != nil {
		t.Fatal(err)
	}
	if err := db.SetAuthSecret(ctx, []byte("new auth secret")); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSecretSetting(ctx, "new-secret", "new-value"); err != nil {
		t.Fatal(err)
	}
	newID, err := db.AddRemote(ctx, "example:456", "new-remote", "new")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	got, err := mcpauth.Ensure(ctx, db, filepath.Join(dir, mcpauth.FileName))
	if err != nil || got != token {
		t.Fatalf("MCP token changed or unavailable: %v", err)
	}
	if got, err := db.RemoteToken(ctx, id); err != nil || got != "old-remote" {
		t.Fatalf("old remote unavailable: %v", err)
	}
	if got, err := db.RemoteToken(ctx, newID); err != nil || got != "new-remote" {
		t.Fatalf("new remote unavailable: %v", err)
	}
	for key, want := range map[string]string{"old-secret": "old-value", "new-secret": "new-value"} {
		if got, ok, err := db.GetSecretSetting(ctx, key); err != nil || !ok || got != want {
			t.Errorf("secret %s unavailable: %v", key, err)
		}
	}
	if got := mcpauth.ReadToken(filepath.Join(dir, mcpauth.FileName)); got != token {
		t.Fatal("token file changed")
	}
	if err := db.EnableFileConfig(ctx, filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("migrating legacy preview credential: %v", err)
	}
	if got, ok, err := db.GetSecretSetting(ctx, "preview_apps"); err != nil || !ok || !strings.Contains(got, `"clientSecret":"legacy"`) {
		t.Fatalf("legacy preview credential unavailable after migration: %v", err)
	}
}

func TestDecryptTokenRejectsCorruptionWithoutReplacingSecrets(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	if err := db.SetSecretSetting(ctx, "secret", "value"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetAuthSecret(ctx, []byte("auth key")); err != nil {
		t.Fatal(err)
	}
	stored, _, err := db.GetSetting(ctx, "secret")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.RawStdEncoding.DecodeString(stored)
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)-1] ^= 1
	corrupt := base64.RawStdEncoding.EncodeToString(sealed)
	if err := db.SetSetting(ctx, "secret", corrupt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.GetSecretSetting(ctx, "secret"); err == nil {
		t.Fatal("corrupt ciphertext accepted")
	}
	if got, _, err := db.GetSetting(ctx, "secret"); err != nil || got != corrupt {
		t.Fatal("failed decryption changed stored ciphertext")
	}
	if err := db.SetSetting(ctx, remoteSecretKey, "!"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.GetSecretSetting(ctx, "secret"); err == nil || !strings.Contains(err.Error(), "decoding remote secret") {
		t.Fatalf("invalid fallback key not reported: %v", err)
	}
}
