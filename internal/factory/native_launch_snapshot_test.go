package factory

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/factory/model"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type launchInterleavingStore struct {
	*state.DB
	beforeClaim func()
	afterClaim  func(*model.FactoryAttempt)
}

func (s *launchInterleavingStore) ClaimFactoryImplementation(ctx context.Context, epic, work, profile string, at time.Time) (model.NativeEpic, model.FactoryAttempt, error) {
	if s.beforeClaim != nil {
		callback := s.beforeClaim
		s.beforeClaim = nil
		callback()
	}
	claimedEpic, attempt, err := s.DB.ClaimFactoryImplementation(ctx, epic, work, profile, at)
	if err == nil && s.afterClaim != nil {
		s.afterClaim(&attempt)
	}
	return claimedEpic, attempt, err
}

func TestDispatchFailsUnusableClaimSnapshot(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(map[bool]string{true: "missing issue", false: "corrupt ancestry"}[missing], func(t *testing.T) {
			db := statetest.Open(t)
			planner := NewNativeWithExecution(db, testProjectResolver{root: "/repo"}, &fakePlanningLauncher{}, nil)
			epic := createPouredWorkEpic(t, planner, "Unusable claim")
			approveProposal(t, planner, SubmitProposalRequest{Import: true, EpicID: epic.ID, Manifest: ProposalManifest{EpicID: epic.ID, MolID: pouredIssueID(t, planner, epic.ID, "mol"), Project: "/repo", Nodes: []ManifestNode{{Key: "work", Type: "implementation", Requirement: "required", AcceptanceCriteria: []string{"done"}}}}})
			store := &launchInterleavingStore{DB: db, afterClaim: func(attempt *model.FactoryAttempt) {
				if missing {
					attempt.LaunchIssues = nil
				} else {
					attempt.LaunchIssues = []model.NativeIssue{{ID: attempt.WorkID, ParentID: "missing"}}
				}
			}}
			launcher := &fakeImplementationLauncher{store: db}
			dispatcher := NewNativeWithExecution(store, testProjectResolver{root: "/repo"}, &fakePlanningLauncher{}, launcher)
			if err := dispatcher.Dispatch(t.Context()); err != nil {
				t.Fatal(err)
			}
			attempts, err := db.ListFactoryAttempts(t.Context(), epic.ID)
			if err != nil || len(attempts) != 1 || attempts[0].Phase != model.FactoryAttemptTerminal || attempts[0].Failure.Type != "launch_failed" || len(launcher.prompts) != 0 {
				t.Fatalf("unusable context launched: %#v, %v", attempts, err)
			}
		})
	}
}
