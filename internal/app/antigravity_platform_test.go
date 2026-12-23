package app

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func TestAntigravityOnlyStartupImportsExternalSession(t *testing.T) {
	if runOcmanChild() {
		return
	}
	dir := t.TempDir()
	store := filepath.Join(dir, "native")
	const id = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
	logDir := filepath.Join(store, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := url.URL{Scheme: "file", Path: filepath.Join(store, "conversation_summaries.db")}
	conn, err := sql.Open("sqlite", path.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY, title TEXT NOT NULL, preview TEXT NOT NULL,
		last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL, last_user_input_time DATETIME NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	workspace := url.URL{Scheme: "file", Path: dir}
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES (?, 'External Antigravity conversation', '', ?, ?, '', ?)`,
		id, now.Format(time.RFC3339), `["`+workspace.String()+`"]`, now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(logDir, "transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(log)
	if err := enc.Encode(map[string]any{"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE", "created_at": now, "content": "Say hello."}); err != nil {
		log.Close()
		t.Fatal(err)
	}
	if err := enc.Encode(map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": now.Add(time.Second), "content": "Hello from Antigravity."}); err != nil {
		log.Close()
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	base, out, stop := startClaudeOcman(t, "TestAntigravityOnlyStartupImportsExternalSession", dir,
		"OCMAN_TEST_PLATFORMS=antigravity", "OCMAN_ANTIGRAVITY_DATA_DIR="+store)
	defer stop()
	identity := waitSessionIdentity(t, base, "antigravity", id)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		resp, err := http.Get(base + "/api/session/" + identity.ID)
		if err != nil {
			continue
		}
		var detail platforms.SessionDetail
		err = json.NewDecoder(resp.Body).Decode(&detail)
		resp.Body.Close()
		if err == nil && resp.StatusCode == http.StatusOK && detail.Session != nil &&
			detail.Session.Platform == connectionID(t, base, "antigravity") && slices.Contains(partTexts(detail), "Hello from Antigravity.") {
			if !slices.Contains(partTexts(detail), "Say hello.") || detail.Session.Title != "External Antigravity conversation" {
				t.Fatalf("incomplete conversation: title=%q text=%v", detail.Session.Title, partTexts(detail))
			}
			return
		}
	}
	t.Fatalf("external session never appeared in canonical conversation reads\n%s", out.String())
}
