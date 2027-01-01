package claudeprovider

import (
	"testing"
	"time"
)

func TestHoldsWorkThatStoppingWouldLose(t *testing.T) {
	for name, c := range map[string]struct {
		child *proc
		want  bool
	}{
		"idle":                 {&proc{schedulesKnown: true}, false},
		"schedule":             {&proc{schedulesKnown: true, schedules: []sessionCron{{ID: "c1"}}}, true},
		"unreported schedules": {&proc{}, true},
		"background task":      {&proc{schedulesKnown: true, tasks: map[string]bool{"t": true}}, true},
	} {
		for _, retiring := range []bool{false, true} {
			l := newLive(nil, Options{IdleTimeout: time.Hour}, "2.1.289")
			if retiring {
				l.retiring = map[*proc]bool{c.child: true}
			} else {
				l.procs["s"] = c.child
			}
			if got := l.holdsWork(); got != c.want {
				t.Errorf("%s (retiring=%v): holds=%v", name, retiring, got)
			}
		}
	}
}
