package owned

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

type renamePlatform struct {
	*nativePlatform
	err error
}

func (p *renamePlatform) RenameSession(context.Context, platforms.RenameSessionRequest) error {
	return p.err
}

// A running turn can postpone ingestion, so the list must not wait for it.
func TestRenameIsReadableBeforeIngestion(t *testing.T) {
	failed := errors.New("rename failed")
	for _, tc := range []struct {
		name, want string
		auto       bool
		err        error
	}{
		{name: "manual", want: "Mine"},
		// The platform may have kept the user's title, so only it knows the result.
		{name: "automatic", auto: true},
		{name: "failed", err: failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, native, _ := fixture(t)
			publish(t, a, native.rows...)
			a.native = &renamePlatform{nativePlatform: native, err: tc.err}
			var notified []string
			a.historyNotify = func(id string) { notified = append(notified, id) }
			rows, err := a.Sessions(t.Context(), "", 0)
			if err != nil || len(rows) != 1 {
				t.Fatalf("sessions = %+v %v", rows, err)
			}
			id := rows[0].ID
			err = a.RenameSession(t.Context(), platforms.RenameSessionRequest{SessionID: id, Title: "  Mine ", OnlyIfUntitled: tc.auto})
			if !errors.Is(err, tc.err) {
				t.Fatalf("rename error = %v, want %v", err, tc.err)
			}
			rows, err = a.Sessions(t.Context(), "", 0)
			if err != nil || len(rows) != 1 || rows[0].Title != tc.want || rows[0].Directory != "/repo" {
				t.Fatalf("sessions = %+v %v, want title %q", rows, err, tc.want)
			}
			if want := tc.err == nil; (len(notified) == 1 && notified[0] == id) != want {
				t.Fatalf("ingestion notified for %v, want %v", notified, want)
			}
		})
	}
}
