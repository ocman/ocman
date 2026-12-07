package inbox

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/module/moduletest"
)

type archiveBroadcastRemotes struct {
	Remotes
	calls, failAt int
}

func (*archiveBroadcastRemotes) InboxSources() []string { return []string{"first", "second"} }

func (r *archiveBroadcastRemotes) ArchiveInboxItems(context.Context, string, []string) error {
	r.calls++
	if r.calls == r.failAt {
		return errors.New("owner read unavailable")
	}
	return nil
}

func TestArchivePublishesAfterSuccessfulOwnerWrites(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		failAt, wantStatus, calls, events int
	}{
		{"success", 0, http.StatusNoContent, 2, 1},
		{"partial success", 2, http.StatusInternalServerError, 2, 1},
		{"first write fails", 1, http.StatusInternalServerError, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remotes := &archiveBroadcastRemotes{failAt: tc.failAt}
			events := 0
			h := moduletest.Mount(NewModule(Deps{
				Remotes: func() Remotes { return remotes },
				Broadcast: func(event string, data []byte) {
					events++
					if event != "ocman.inbox.changed" || string(data) != `{}` || remotes.calls != tc.calls {
						t.Errorf("unexpected broadcast %q %q after %d calls", event, data, remotes.calls)
					}
				},
			}))
			w := moduletest.Do(h, http.MethodPost, "/api/inbox/archive", `{"items":[{"id":"a","remoteId":"first"},{"id":"b","remoteId":"second"}]}`, "")
			if w.Code != tc.wantStatus || remotes.calls != tc.calls || events != tc.events {
				t.Fatalf("got status %d, %d calls, %d events; want %d, %d, %d", w.Code, remotes.calls, events, tc.wantStatus, tc.calls, tc.events)
			}
		})
	}
}
