package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

type guardedHost struct {
	localStubHost
	got     hostsvc.WorktreeRemovalRequest
	removal *hostsvc.WorktreeRemoval
	err     error
}

func (h *guardedHost) InspectWorktrees(context.Context, string) ([]hostsvc.WorktreeDetail, error) {
	return []hostsvc.WorktreeDetail{{Worktree: git.Worktree{Path: "/repo", Main: true, Branch: "main"}, State: git.StateClean}}, h.err
}

func (h *guardedHost) RemoveGuardedWorktree(_ context.Context, req hostsvc.WorktreeRemovalRequest) (*hostsvc.WorktreeRemoval, error) {
	h.got = req
	return h.removal, h.err
}

func remoteHostFor(t *testing.T, owner hostsvc.Host) *remoteHost {
	t.Helper()
	server := NewServer(platforms.NewRegistry(), owner, "remote", "test")
	return newRemoteHost(&RemoteConn{client: pb.NewOcmanClient(startTestServer(t, "token", server))})
}

func TestGuardedWorktreesRoundTrip(t *testing.T) {
	owner := &guardedHost{removal: &hostsvc.WorktreeRemoval{Refusal: &git.WorktreeRefusal{Guard: git.GuardSessionBusy, Reason: "session is busy", SessionID: "ocm_1"}}}
	host := remoteHostFor(t, owner)
	entries, err := host.InspectWorktrees(t.Context(), "/repo")
	if err != nil || len(entries) != 1 || !entries[0].Main || entries[0].Path != "/repo" || entries[0].State != git.StateClean {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	req := hostsvc.WorktreeRemovalRequest{Dir: "/repo", Path: "/wt"}
	kept, err := host.RemoveGuardedWorktree(t.Context(), req)
	if err != nil || owner.got != req || kept.Removed || kept.Refusal == nil || *kept.Refusal != *owner.removal.Refusal {
		t.Fatalf("refusal = %+v, %v; owner got %+v", kept, err, owner.got)
	}
	owner.removal = &hostsvc.WorktreeRemoval{Removed: true, Branch: "kept", Head: "abc"}
	if removed, err := host.RemoveGuardedWorktree(t.Context(), req); err != nil || *removed != *owner.removal {
		t.Fatalf("removal = %+v, %v", removed, err)
	}
}

func TestGuardedWorktreesClassifyOwnerErrors(t *testing.T) {
	req := hostsvc.WorktreeRemovalRequest{Dir: "/repo", Path: "/wt"}
	for _, tc := range []struct {
		name  string
		owner hostsvc.Host
		want  error
	}{
		{"older owner", localStubHost{}, platforms.ErrUnsupported},
		{"owner without durable state", &guardedHost{err: platforms.ErrUnsupported}, platforms.ErrUnsupported},
		{"not a repository", &guardedHost{err: git.ErrNotARepo}, git.ErrNotARepo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := remoteHostFor(t, tc.owner)
			if _, err := host.RemoveGuardedWorktree(t.Context(), req); !errors.Is(err, tc.want) {
				t.Errorf("remove = %v, want %v", err, tc.want)
			}
			if tc.name == "owner without durable state" {
				return // listing needs none
			}
			if _, err := host.InspectWorktrees(t.Context(), "/repo"); !errors.Is(err, tc.want) {
				t.Errorf("inspect = %v, want %v", err, tc.want)
			}
		})
	}
	offline := newRemoteHost(&RemoteConn{})
	if _, err := offline.RemoveGuardedWorktree(t.Context(), req); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Errorf("offline remove = %v", err)
	}
	if _, err := offline.InspectWorktrees(t.Context(), "/repo"); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Errorf("offline inspect = %v", err)
	}
}
