package owned

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

type sessionAccessNative struct {
	*nativePlatform
	access platforms.SessionAccess
	err    error
	asked  []string
}

type coldAccessNative struct{ *sessionAccessNative }

func (*coldAccessNative) CachedSessionAvailable() bool { return false }

func (*coldAccessNative) CachedSessionObservations() map[string]platforms.LiveState { return nil }

func (n *sessionAccessNative) SessionAccess(_ context.Context, id string) (platforms.SessionAccess, error) {
	n.asked = append(n.asked, id)
	return n.access, n.err
}

func TestConversationReportsSessionAccess(t *testing.T) {
	for _, tc := range []struct {
		name           string
		access         platforms.SessionAccess
		err            error
		live, readOnly bool
		cold           bool
	}{
		{name: "managed before attachment", cold: true, access: platforms.SessionWritable, live: true},
		{name: "standalone before attachment", cold: true, access: platforms.SessionReadOnly, readOnly: true},
		{name: "writable", access: platforms.SessionWritable, live: true},
		{name: "unavailable", access: platforms.SessionUnavailable},
		{name: "read-only", access: platforms.SessionReadOnly, readOnly: true},
		{name: "unknown fails closed", access: platforms.SessionWritable, err: errors.New("binding unreadable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, p, id := storedFixture(t)
			native := &sessionAccessNative{nativePlatform: p, access: tc.access, err: tc.err}
			a.native = native
			if tc.cold {
				a.native = &coldAccessNative{native}
			}
			detail, err := a.Session(t.Context(), id, 10, 0)
			if err != nil || detail.Session == nil {
				t.Fatalf("detail: %+v %v", detail, err)
			}
			if detail.Session.LiveConnection != tc.live || detail.Session.ReadOnly != tc.readOnly || len(native.asked) == 0 || native.asked[0] != "native" {
				t.Fatalf("live %v, read-only %v, asked %v", detail.Session.LiveConnection, detail.Session.ReadOnly, native.asked)
			}
		})
	}
}

// An offline source is not proof that a session is read-only.
func TestOfflineSourceDoesNotReportReadOnly(t *testing.T) {
	a, p, id := storedFixture(t)
	native := &sessionAccessNative{nativePlatform: p, access: platforms.SessionReadOnly}
	a.native = native
	a.unavailable = errors.New("owner source disconnected")
	detail, err := a.Session(t.Context(), id, 10, 0)
	if err != nil || detail.Session.ReadOnly || detail.Session.LiveConnection || len(native.asked) != 0 {
		t.Fatalf("offline detail: %+v %v asked %v", detail.Session, err, native.asked)
	}
}
