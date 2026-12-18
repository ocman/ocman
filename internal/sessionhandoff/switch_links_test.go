package sessionhandoff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
)

// PR links are keyed by the conversation, so a switch leaves them untouched.
// The switch announces the new execution only once it has committed.
func TestSwitchLeavesPRLinksAndAnnouncesAfterCommit(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
	tx, err := f.store.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, migrate := range prworkflow.Schema.Migrations {
		if err := migrate(tx); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"platform":"codex","sessionId":%q,"remote":{"host":"forge","repo":"o/r"},"number":7,"watching":true}`, switchRoot)
	if _, err := f.store.SQL().Exec(`INSERT INTO session_pull_request VALUES(?,'forge','o/r',7,?)`, switchRoot, payload); err != nil {
		t.Fatal(err)
	}
	var announced []string
	f.m.Switched = func(ctx context.Context, root, platform, binding string) {
		a, err := f.m.Active(ctx, root)
		announced = append(announced, fmt.Sprint(root, platform, binding == a.Binding && a.Platform == platform, err))
	}
	var confirm platforms.SwitchConfirmation
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", ""); json.Unmarshal(w.Body.Bytes(), &confirm) != nil || confirm.Token == "" {
		t.Fatalf("inventory: %d %s", w.Code, w.Body.String())
	}
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token); w.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	if want := fmt.Sprint(switchRoot, "future", true, nil); len(announced) != 1 || announced[0] != want {
		t.Fatalf("announced %q, want %q", announced, want)
	}
	var key, stored string
	if err := f.store.SQL().QueryRow(`SELECT session_id, payload FROM session_pull_request`).Scan(&key, &stored); err != nil {
		t.Fatal(err)
	}
	if key != switchRoot || stored != payload {
		t.Fatalf("switch changed the link: %s %s", key, stored)
	}
}
