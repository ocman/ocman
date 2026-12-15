package sessionhandoff

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
)

// PR links move in the switch transaction. A link write that fails refuses the
// switch, so links never stay under a key that lookups no longer read.
func TestSwitchMovesPRLinksAtomically(t *testing.T) {
	for _, fail := range []bool{true, false} {
		t.Run(fmt.Sprint("fail=", fail), func(t *testing.T) {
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
			if _, err := f.store.SQL().Exec(`INSERT INTO session_pull_request VALUES('codex',?,'forge','o/r',7,?)`, switchRoot, payload); err != nil {
				t.Fatal(err)
			}
			if fail {
				if _, err := f.store.SQL().Exec(`CREATE TRIGGER fail_link_write BEFORE INSERT ON session_pull_request BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
					t.Fatal(err)
				}
			}
			f.m.Switched = prworkflow.New(prworkflow.Deps{DB: f.store}).RebindTx
			var confirm platforms.SwitchConfirmation
			if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", ""); json.Unmarshal(w.Body.Bytes(), &confirm) != nil || confirm.Token == "" {
				t.Fatalf("inventory: %d %s", w.Code, w.Body.String())
			}
			w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token)
			if fail != (w.Code != http.StatusOK) {
				t.Fatalf("switch: %d %s", w.Code, w.Body.String())
			}
			var key string
			if err := f.store.SQL().QueryRow(`SELECT platform||'/'||session_id FROM session_pull_request`).Scan(&key); err != nil {
				t.Fatal(err)
			}
			a, err := f.m.Active(t.Context(), switchRoot)
			if err != nil {
				t.Fatal(err)
			}
			if fail {
				// Nothing committed: the binding, queue and link all stay put.
				if a.Root != "" || key != "codex/"+switchRoot || !slices.Equal(f.queued(t, "codex", switchRoot), []string{"then deploy"}) {
					t.Fatalf("partial switch: active %+v, link %s", a, key)
				}
				return
			}
			if a.Platform != "future" || key != "future/"+switchRoot {
				t.Fatalf("active %+v, link %s", a, key)
			}
		})
	}
}
