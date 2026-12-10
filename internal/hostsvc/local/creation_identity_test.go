package local

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionsvc"
)

func TestWorktreeCreationCarriesIdentityAndPreservesUncertainExecution(t *testing.T) {
	for _, uncertain := range []bool{true, false} {
		t.Run(map[bool]string{true: "uncertain", false: "rejected"}[uncertain], func(t *testing.T) {
			repo := initRepo(t)
			var directory string
			creation := &platforms.CreationIdentity{RequestKey: "run", Origin: "routine", OriginID: "rt"}
			h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
				CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
					directory = req.Directory
					if !reflect.DeepEqual(req.Creation, creation) {
						t.Fatalf("creation intent lost: %+v", req.Creation)
					}
					cause := errors.New("creation failed")
					if uncertain {
						return nil, &platforms.CreationPendingError{SessionID: "ocm_owned", Err: cause}
					}
					return nil, cause
				}})
			_, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "identity", NewBranch: true, MustCreateBranch: true, BaseRef: "main", Creation: creation})
			if err == nil || directory == "" {
				t.Fatalf("creation did not run: %v", err)
			}
			_, statErr := os.Stat(directory)
			if uncertain && statErr != nil {
				t.Fatalf("uncertain execution workspace removed: %v", statErr)
			}
			if !uncertain && !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("definite rejection workspace not rolled back: %v", statErr)
			}
		})
	}
}

func TestWorktreeRetainsWorkspaceAfterFailedNativeDisposal(t *testing.T) {
	repo := initRepo(t)
	var directory string
	h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			directory = req.Directory
			return nil, &sessionsvc.ConfiguredSessionCleanupError{SessionID: "still-live", Err: errors.New("disposal failed")}
		}})
	_, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "cleanup", NewBranch: true, MustCreateBranch: true, BaseRef: "main"})
	if err == nil || directory == "" {
		t.Fatalf("creation did not run: %v", err)
	}
	if _, err := os.Stat(directory); err != nil {
		t.Fatalf("workspace removed while native execution may still exist: %v", err)
	}
}

func TestWorktreeChecksInheritedModelInNewCheckoutBeforeAllocation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		available bool
		err       error
	}{
		{name: "available", available: true},
		{name: "unavailable"},
		{name: "catalog error", err: errors.New("inventory unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := initRepo(t)
			var checkedDir string
			creation := &platforms.CreationIdentity{Origin: "user", Model: "p/default", Agent: "plan"}
			wantModel := creation.Model
			if tc.available {
				wantModel = "p/caller"
			}
			h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
				ModelAvailable: func(_ context.Context, platform string, req platforms.DirectoryCatalogRequest, model string) (bool, error) {
					if req.Directory == repo || !req.ModelsOnly || req.Port != "4242" || platform != "opencode" || model != "p/caller" {
						t.Fatalf("wrong model lookup: %q, %+v, %q", platform, req, model)
					}
					if _, err := os.Stat(req.Directory); err != nil {
						t.Fatalf("checkout not ready for lookup: %v", err)
					}
					checkedDir = req.Directory
					return tc.available, tc.err
				},
				CreatePlatformSession: func(_ context.Context, _ string, req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
					if req.Directory != checkedDir || req.Creation.Model != wantModel || req.Creation.Agent != "plan" {
						t.Fatalf("allocation = %+v, %+v; checked %q, want model %q", req, req.Creation, checkedDir, wantModel)
					}
					return &platforms.CreateSessionResponse{ID: "child"}, nil
				},
			})
			res, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{
				ProjectDir: repo, Branch: "inherit", NewBranch: true, BaseRef: "main", Creation: creation, InheritModel: "p/caller",
			})
			if err != nil || res.WorktreePath != checkedDir || res.InheritedModelApplied != tc.available || creation.Model != "p/default" {
				t.Fatalf("worktree result = %+v, %v; original intent %+v", res, err, creation)
			}
		})
	}
}
