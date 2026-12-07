package v1map

import (
	"fmt"
	"testing"

	"github.com/ocman/ocman/internal/convevents"
)

func TestBackgroundEventsStayInTheirSession(t *testing.T) {
	// Directory-wide streams feed all three subscriptions. Even a known child
	// must not overwrite its parent's aggregate background-work snapshot.
	for _, page := range []string{"unrelated", "parent", "child"} {
		m := newTestMapper(Options{SessionID: page, Descendant: func(id string) bool { return id == "child" }})
		for _, owner := range []string{"unrelated", "parent", "child"} {
			for _, count := range []int{1, 0} {
				payload := fmt.Sprintf(`{"directory":"/repo","payload":{"type":"ocman.session.background","properties":{"sessionID":%q,"count":%d,"tasks":[{"id":"nested","description":"Review","kind":"agent"}]}}}`, owner, count)
				events := m.Map(frame(payload)).Events
				if owner != page {
					if len(events) != 0 {
						t.Errorf("%s received %s's background update: %+v", page, owner, events)
					}
					continue
				}
				if len(events) != 1 {
					t.Fatalf("%s lost its own background update: %+v", page, events)
				}
				if got := events[0].(convevents.BackgroundChanged); got.Count != count {
					t.Errorf("%s count = %d, want %d", page, got.Count, count)
				}
			}
		}
	}
}
