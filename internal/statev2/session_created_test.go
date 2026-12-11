package statev2

import "testing"

func TestPartialBatchKeepsKnownSessionCreation(t *testing.T) {
	for name, tc := range map[string]struct {
		complete bool
		preserve bool
		incoming int64
		want     int64
	}{
		"complete overwrites later":        {complete: true, incoming: 30, want: 30},
		"complete estimated keeps earlier": {complete: true, preserve: true, incoming: 30, want: 10},
		"complete estimated takes earlier": {complete: true, preserve: true, incoming: 5, want: 5},
		"partial unknown keeps known":      {incoming: 0, want: 10},
		"partial later keeps earlier":      {incoming: 30, want: 10},
		"partial earlier takes earlier":    {incoming: 5, want: 5},
	} {
		t.Run(name, func(t *testing.T) {
			d := openTestDB(t)
			first := fixture("first")
			first.Complete = true
			commit(t, d, first)
			next := fixture("first")
			next.Complete = tc.complete
			next.PreserveEarlierCreatedAt = tc.preserve
			next.ExpectedRevision = 1
			next.Checkpoint = &CheckpointUpdate{Stream: "runtime/generation", Cursor: "2", ExpectedCursor: "1"}
			next.Session.CreatedAt = tc.incoming
			commit(t, d, next)
			got, err := d.SessionState(t.Context(), first.Session.Key)
			if err != nil {
				t.Fatal(err)
			}
			if got.CreatedAt != tc.want {
				t.Fatalf("created_at = %d, want %d", got.CreatedAt, tc.want)
			}
		})
	}
}
