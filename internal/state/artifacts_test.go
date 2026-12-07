package state

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putBlob(t *testing.T, d *DB, content string) ArtifactItem {
	t.Helper()
	sum, size, err := d.PutArtifactBlob(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	return ArtifactItem{Kind: ArtifactItemFile, Name: content + ".txt", MIME: "text/plain", Size: size, SHA256: sum}
}

func mustCreate(t *testing.T, d *DB, a Artifact) Artifact {
	t.Helper()
	got, err := d.CreateArtifact(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMigrateV101CreatesArtifactTables(t *testing.T) {
	d := openTestStateDB(t)
	for _, table := range []string{"artifact", "artifact_item", "artifact_share"} {
		var n int
		if err := d.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("table %s: n=%d err=%v", table, n, err)
		}
	}
	if _, err := d.db.Exec(`INSERT INTO artifact (id,title,directory,created_at) VALUES ('a','t','/p',1);
		INSERT INTO artifact_share (id,artifact_id,relay_id,relay_key,relay_delete_token,relay_url,created_at) VALUES ('s','a','r','k','d','u',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`INSERT INTO artifact_item (artifact_id,ordinal,kind) VALUES ('a',0,'bogus')`); err == nil {
		t.Fatal("kind check not enforced")
	}
}

func TestCreateArtifactValidation(t *testing.T) {
	d := openTestStateDB(t)
	file := putBlob(t, d, "x")
	link := ArtifactItem{Kind: ArtifactItemLink, URL: "https://example.com", Label: "ex"}
	cases := []struct {
		name string
		a    Artifact
		ok   bool
	}{
		{"file and link", Artifact{Title: "t", Directory: "/p", Items: []ArtifactItem{file, link}}, true},
		{"session pair", Artifact{Title: "t", Directory: "/p", Platform: "opencode", SessionID: "s", Items: []ArtifactItem{link}}, true},
		{"no title", Artifact{Directory: "/p", Items: []ArtifactItem{link}}, false},
		{"no directory", Artifact{Title: "t", Items: []ArtifactItem{link}}, false},
		{"no items", Artifact{Title: "t", Directory: "/p"}, false},
		{"half pair", Artifact{Title: "t", Directory: "/p", SessionID: "s", Items: []ArtifactItem{link}}, false},
		{"bad link scheme", Artifact{Title: "t", Directory: "/p", Items: []ArtifactItem{{Kind: ArtifactItemLink, URL: "javascript:alert(1)"}}}, false},
		{"missing blob", Artifact{Title: "t", Directory: "/p", Items: []ArtifactItem{{Kind: ArtifactItemFile, Name: "n", SHA256: strings.Repeat("a", 64)}}}, false},
		{"size mismatch", Artifact{Title: "t", Directory: "/p", Items: []ArtifactItem{{Kind: ArtifactItemFile, Name: "n", SHA256: file.SHA256, Size: 9}}}, false},
		{"bad kind", Artifact{Title: "t", Directory: "/p", Items: []ArtifactItem{{Kind: "x"}}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := d.CreateArtifact(context.Background(), tc.a)
			if !tc.ok {
				if !errors.Is(err, ErrArtifactInvalid) {
					t.Fatalf("err = %v, want invalid", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			back, err := d.GetArtifact(context.Background(), got.ID)
			if err != nil || back.RemoteID != "local" || len(back.Items) != len(tc.a.Items) || back.Items[0].Kind != tc.a.Items[0].Kind {
				t.Fatalf("get = %+v, %v", back, err)
			}
		})
	}
	if _, err := d.GetArtifact(context.Background(), "missing"); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("missing = %v", err)
	}
}

func TestArtifactBlobDedupAndSizeCap(t *testing.T) {
	d := openTestStateDB(t)
	a, b := putBlob(t, d, "same"), putBlob(t, d, "same")
	if a.SHA256 != b.SHA256 || a.Size != 4 {
		t.Fatalf("dedup: %+v %+v", a, b)
	}
	dir := filepath.Join(d.dataDir, "artifacts", "blobs")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("blobs = %v, %v", entries, err)
	}
	info, _ := os.Stat(filepath.Join(dir, a.SHA256))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("blob perm = %v", info.Mode().Perm())
	}
	f, err := d.OpenArtifactBlob(a.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(f)
	_ = f.Close()
	if string(data) != "same" {
		t.Fatalf("content = %q", data)
	}
	if _, err := d.OpenArtifactBlob("../state.db"); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("traversal = %v", err)
	}

	for _, tc := range []struct {
		size int64
		err  error
	}{{MaxArtifactFileBytes, nil}, {MaxArtifactFileBytes + 1, ErrArtifactTooLarge}} {
		_, got, err := d.PutArtifactBlob(io.LimitReader(zeroReader{}, tc.size))
		if !errors.Is(err, tc.err) || (err == nil && got != tc.size) {
			t.Fatalf("size %d: got %d, %v", tc.size, got, err)
		}
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("rejected upload left files: %v", entries)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestDeleteArtifactKeepsSharedBlobs(t *testing.T) {
	d := openTestStateDB(t)
	ctx := context.Background()
	shared, own := putBlob(t, d, "shared"), putBlob(t, d, "own")
	first := mustCreate(t, d, Artifact{Title: "1", Directory: "/p", Items: []ArtifactItem{shared, own}})
	second := mustCreate(t, d, Artifact{Title: "2", Directory: "/p", Items: []ArtifactItem{shared}})
	if n, err := d.TotalArtifactBytes(ctx); err != nil || n != shared.Size+own.Size {
		t.Fatalf("total = %d, %v", n, err)
	}
	if n, err := d.CountArtifacts(ctx); err != nil || n != 2 {
		t.Fatalf("count = %d, %v", n, err)
	}
	if _, err := d.db.Exec(`INSERT INTO artifact_share (id,artifact_id,relay_id,relay_key,relay_delete_token,relay_url,created_at) VALUES ('s',?,'r','k','d','u',1)`, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteArtifact(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenArtifactBlob(own.SHA256); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("own blob survived: %v", err)
	}
	f, err := d.OpenArtifactBlob(shared.SHA256)
	if err != nil {
		t.Fatalf("shared blob removed: %v", err)
	}
	_ = f.Close()
	var shares int
	_ = d.db.QueryRow(`SELECT count(*) FROM artifact_share`).Scan(&shares)
	if shares != 0 {
		t.Fatalf("shares left = %d", shares)
	}
	if err := d.DeleteArtifact(ctx, first.ID); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if err := d.DeleteArtifact(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenArtifactBlob(shared.SHA256); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("shared blob survived last delete: %v", err)
	}
	if n, _ := d.TotalArtifactBytes(ctx); n != 0 {
		t.Fatalf("total after delete = %d", n)
	}
}
