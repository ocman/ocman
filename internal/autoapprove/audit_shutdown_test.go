package autoapprove

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
)

// slowAuditStore holds every audit write until released.
type slowAuditStore struct {
	lifecycleStore
	entered, release chan struct{}
	written          chan error
}

func (s *slowAuditStore) write(ctx context.Context) error {
	s.entered <- struct{}{}
	<-s.release
	s.written <- ctx.Err()
	return ctx.Err()
}

func (s *slowAuditStore) UpsertPermissionLifecycle(ctx context.Context, _ state.PermissionLifecycle) error {
	return s.write(ctx)
}

func (s *slowAuditStore) RecordApprovedPermission(ctx context.Context, _, _ string, _ state.ApprovedPermission) error {
	return s.write(ctx)
}

// state.db closes once the module stops, so an admitted audit write has to
// finish first, on a context the stop does not cancel.
func TestShutdownJoinsAuditWrites(t *testing.T) {
	asked := askedPermission{platformID: "fake", permission: "bash", lifecycleEnabled: true}
	for name, start := range map[string]func(ctx context.Context, s *Service, permissionID string){
		"lifecycle": func(_ context.Context, s *Service, permissionID string) {
			s.persistLifecycle(asked, "ses", permissionID, state.PermissionLifecycle{})
		},
		"user approval": func(ctx context.Context, s *Service, permissionID string) {
			s.scheduleUserReplyCapture(ctx, "ses", permissionID, "once")
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := &slowAuditStore{entered: make(chan struct{}, 2), release: make(chan struct{}), written: make(chan error, 2)}
			s := NewService(Deps{Store: store})
			for _, permissionID := range []string{"per", "late"} {
				s.askedCache[autoApproveKey("ses", permissionID)] = asked
			}
			ctx, cancel := context.WithCancel(t.Context())
			s.Bind(ctx)
			start(ctx, s, "per")
			<-store.entered

			cancel()
			stopped := make(chan struct{})
			go func() { s.Shutdown(); close(stopped) }()
			select {
			case <-stopped:
				t.Error("Shutdown returned while an audit write still ran")
			case <-time.After(100 * time.Millisecond):
			}
			close(store.release)
			if err := <-store.written; err != nil {
				t.Errorf("audit write cancelled by shutdown: %v", err)
			}
			<-stopped

			// A request still draining keeps its audit row, written before its
			// handler returns.
			start(ctx, s, "late")
			select {
			case err := <-store.written:
				if err != nil {
					t.Fatalf("late audit write: %v", err)
				}
			default:
				t.Fatal("late audit write left running after the caller returned")
			}
		})
	}
}
