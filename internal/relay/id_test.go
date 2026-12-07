package relay

import (
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/share"
)

func TestNewID_UsesUTC(t *testing.T) {
	// 00:30 on the 14th in +02:00 is 22:30 on the 13th UTC. The date
	// partition must be UTC or a share would be filed under a day the
	// sweeper computes differently.
	zone := time.FixedZone("test", 2*60*60)
	id := newID(time.Date(2026, 8, 14, 0, 30, 0, 0, zone))
	if !strings.HasPrefix(id, "20260813-") {
		t.Fatalf("id = %q, want the UTC date 20260813", id)
	}
}

func TestSplitID_Rejects(t *testing.T) {
	valid := newID(time.Now())
	_, random, _ := splitID(valid)

	tests := []struct {
		name string
		id   string
	}{
		{"empty", ""},
		{"no separator", "20260813" + random},
		{"short date", "2026813-" + random},
		{"non numeric date", "yyyymmdd-" + random},
		{"impossible date", "20261345-" + random},
		{"empty random", "20260813-"},
		{"short random", "20260813-abc"},
		{"non base64url random", strings.Repeat("!", 22)},
		{"traversal", "../../etc-passwd"},
		{"slash injection", "20260813-aa/bb"},
		// The base64 decoder skips CR/LF, so these have the right encoded
		// length but decode to fewer than idRandomBytes bytes.
		{"carriage returns", "20260813-AAAAAAAAAAAAAAAA\r\r\r\r\r\r"},
		{"newlines", "20260813-AAAAAAAAAAAAAAAAAAAA\n\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, ok := splitID(tc.id); ok {
				t.Fatalf("splitID(%q) accepted an invalid id", tc.id)
			}
			if validID(tc.id) {
				t.Fatalf("validID(%q) = true", tc.id)
			}
		})
	}
}

// TestKeysAreValidStoreKeys ties id derivation to the storage contract:
// anything prefixFor/chunkKey/metaKey produce must be accepted by the
// Store, and anything rejected as an id must never reach it.
func TestKeysAreValidStoreKeys(t *testing.T) {
	id := newID(time.Now())
	mk, ok := metaKey(id)
	if !ok {
		t.Fatal("metaKey failed for a fresh id")
	}
	if err := share.ValidateKey(mk); err != nil {
		t.Fatalf("meta key %q rejected by store: %v", mk, err)
	}
	ck, ok := chunkKey(id, 42)
	if !ok {
		t.Fatal("chunkKey failed for a fresh id")
	}
	if err := share.ValidateKey(ck); err != nil {
		t.Fatalf("chunk key %q rejected by store: %v", ck, err)
	}
	prefix, ok := prefixFor(id)
	if !ok {
		t.Fatal("prefixFor failed for a fresh id")
	}
	if err := share.ValidatePrefix(prefix); err != nil {
		t.Fatalf("prefix %q rejected by store: %v", prefix, err)
	}
}

func TestSeqFromKey(t *testing.T) {
	id := newID(time.Now())
	ck, _ := chunkKey(id, 123)
	seq, ok := seqFromKey(ck)
	if !ok || seq != 123 {
		t.Fatalf("seqFromKey(%q) = %d, %v; want 123, true", ck, seq, ok)
	}

	// The meta object shares the prefix and must never be mistaken for
	// a chunk, or it would be handed to the viewer as ciphertext.
	mk, _ := metaKey(id)
	if _, ok := seqFromKey(mk); ok {
		t.Fatalf("seqFromKey(%q) treated the meta object as a chunk", mk)
	}
	if _, ok := seqFromKey("noslash"); ok {
		t.Fatal("seqFromKey accepted a key with no prefix")
	}
}
