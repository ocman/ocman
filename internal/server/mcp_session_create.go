package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/analyticsdata"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionsvc"
	log "github.com/sirupsen/logrus"
)

// CreateSession uses the same defaults and owner-local launch paths as the
// new-conversation composer. Explicit options win over defaults.
func (s sessionMCPService) CreateSession(ctx context.Context, in internalmcp.CreateSessionRequest) (result internalmcp.CreatedSession, createErr error) {
	stage := "target selection"
	dir, platformID := in.Directory, in.Platform
	defer func() {
		if createErr == nil {
			return
		}
		log.WithContext(ctx).WithError(createErr).WithFields(log.Fields{
			"stage": stage, "directory": dir, "platform": platformID,
			"created_session_id": result.SessionID, "created_platform": result.Platform,
		}).Error("MCP session creation failed")
		createErr = mcpCreateError(stage, result, createErr)
	}()
	exactModel := in.Model != ""
	platformID, err := platforms.PlatformForModel(in.Platform, in.Model)
	if err != nil {
		return internalmcp.CreatedSession{}, mcpSelectionError("%s", err.Error())
	}
	if in.Platform != "" && !s.server.sessions.KnownPlatform(platformID) {
		return internalmcp.CreatedSession{}, mcpSelectionError("unknown platform %q", in.Platform)
	}
	stage = "caller resolution"
	caller, err := s.createCaller(ctx, in)
	if err != nil {
		return internalmcp.CreatedSession{}, err
	}
	if caller != nil {
		if dir == "" {
			dir = projectRootForDirectory(caller.Session.Directory)
		}
		if platformID == "" {
			platformID = caller.Session.Platform
		} else if in.Platform == "" {
			kind, err := s.server.sessions.PlatformKind(ctx, caller.Session.Platform)
			if err != nil {
				return internalmcp.CreatedSession{}, err
			}
			if platformID == string(kind) {
				platformID = caller.Session.Platform
			}
		}
	}
	if dir == "" {
		return internalmcp.CreatedSession{}, fmt.Errorf("%w: directory is required", internalmcp.ErrInvalidSessionCreate)
	}
	if platformID == "" {
		var err error
		platformID, err = s.server.stateDB.DefaultPlatform(ctx)
		if err != nil {
			return internalmcp.CreatedSession{}, err
		}
	}
	stage = "target validation"
	if !s.server.sessions.KnownPlatform(platformID) {
		return internalmcp.CreatedSession{}, mcpSelectionError("unknown platform %q", platformID)
	}
	remoteID, base := platforms.SplitPlatformID(platformID)
	owner := remoteIDForPlatform(platformID)
	host, ok := s.server.router().LookupRemote(owner)
	if !ok {
		return internalmcp.CreatedSession{}, fmt.Errorf("%w: remote %s is not connected", internalmcp.ErrInvalidSessionCreate, owner)
	}
	// Only an explicit directory with worktree false asks for exactly that checkout.
	if in.Directory == "" || in.Worktree == nil || *in.Worktree {
		if dir, err = s.mergedProjectDirectory(ctx, host, owner, dir); err != nil {
			return internalmcp.CreatedSession{}, err
		}
	}
	if in.Model != "" {
		if err := s.validateCreateModel(ctx, platformID, dir, in.Model); err != nil {
			return internalmcp.CreatedSession{}, err
		}
	}
	var callerModel string
	if in.Model == "" && caller != nil {
		stage = "model inheritance"
		// Only optional model inheritance needs history. Provenance and explicit
		// targets never depend on its availability or read the conversation.
		if len(caller.Messages) == 0 && caller.DefaultModel == "" {
			if detail, readErr := s.GetSession(ctx, caller.Session.Platform, caller.Session.ID, 1); readErr == nil {
				caller.Messages, caller.DefaultModel = detail.Messages, detail.DefaultModel
			}
		}
		callerModel = mcpCallerModel(caller)
	}
	if in.Model == "" {
		// The project default only applies when it runs on this platform.
		if def := s.server.projectDefaultModel(ctx, dir); platforms.ModelPlatform(def) == platforms.ID(base) {
			in.Model = def
		}
	}
	if in.Agent == "" && s.server.stateDB != nil {
		stage = "agent defaults"
		var err error
		in.Agent, err = s.server.defaultAgent(ctx)
		if err != nil {
			return internalmcp.CreatedSession{}, err
		}
	}
	var worktree bool
	stage = "worktree eligibility"
	if in.Worktree != nil {
		worktree = *in.Worktree
	} else {
		var err error
		worktree, err = mcpWorktreeEligible(ctx, host, dir)
		if err != nil {
			return internalmcp.CreatedSession{}, err
		}
	}
	if !worktree && callerModel != "" {
		if available, _ := s.server.sessions.ModelAvailable(ctx, platformID, platforms.DirectoryCatalogRequest{Directory: dir, ModelsOnly: true}, callerModel); available {
			in.Model = callerModel
		}
	}
	created := internalmcp.CreatedSession{Platform: platformID, Directory: dir}
	creation := &platforms.CreationIdentity{Origin: "user", Model: in.Model, Agent: in.Agent}
	if worktree {
		stage = "worktree setup"
		res, err := host.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{
			Creation: creation, InheritModel: callerModel,
			Platform: base, ProjectDir: dir, AutoName: true, Prompt: in.Prompt, Title: in.Title,
		})
		if err != nil {
			return internalmcp.CreatedSession{}, err
		}
		created.SessionID, created.Directory = res.SessionID, res.WorktreePath
		if callerModel != "" && res.InheritedModelApplied {
			in.Model = callerModel
		}
	} else {
		stage = "runtime preparation"
		var port string
		ensured, err := host.EnsureRuntime(ctx, base, projectRootForDirectory(dir))
		switch {
		case err != nil && (remoteID != "" || base != string(platforms.OpenCodeID)):
			return internalmcp.CreatedSession{}, err
		case err == nil:
			port = ensured.Port()
		} // A local ensure failure falls back to port discovery, as in handleCreateSession.
		stage = "session allocation"
		resp, err := s.server.sessions.Create(ctx, platformID, platforms.CreateSessionRequest{Directory: dir, Title: in.Title, Port: port, Creation: creation})
		var ve *sessionsvc.ValidationError
		if errors.As(err, &ve) {
			return internalmcp.CreatedSession{}, fmt.Errorf("%w: %s", internalmcp.ErrInvalidSessionCreate, ve.Error())
		}
		if err != nil {
			return internalmcp.CreatedSession{}, err
		}
		created.SessionID = resp.ID
	}
	var creator *db.Session
	if caller != nil {
		creator = caller.Session
		if creator.Platform == "" {
			creator.Platform = in.Platform
		}
	}
	stage = "creator recording"
	created, err = s.finalizeCreatedSession(ctx, created, creator)
	if err != nil {
		return created, err
	}
	platformID = created.Platform
	stage = "first prompt"
	// Cold project/plugin initialization needs the same first-prompt budget as
	// the composer; the ordinary read timeout can leave only an empty session.
	if err := s.server.sendNow(ctx, platformID, platforms.SendMessageRequest{SessionID: created.SessionID, Message: in.Prompt, FirstPrompt: true, Model: in.Model, Agent: in.Agent, ExactModel: exactModel}); err != nil {
		return created, err
	}
	return created, nil
}

func mcpCallerModel(detail *platforms.SessionDetail) string {
	for _, message := range detail.Messages {
		var data analyticsdata.MessageData
		if json.Unmarshal(message.Data, &data) == nil {
			provider, model := analyticsdata.ModelProvider(data)
			if provider != "" && model != "" {
				return analyticsdata.ModelKey(provider, model)
			}
		}
	}
	return detail.DefaultModel
}

// mergedProjectDirectory returns the project that replaced dir through a saved
// merge. A linked worktree can be a merge source of its own, but holds a branch
// that the target does not, so it is kept.
func (s sessionMCPService) mergedProjectDirectory(ctx context.Context, host hostsvc.Host, owner, dir string) (string, error) {
	merges, err := s.server.stateDB.ProjectMerges(ctx)
	if err != nil {
		return "", err
	}
	target := merges.Directory(owner, dir)
	if target == dir {
		return dir, nil
	}
	trees, err := host.ListWorktrees(ctx, dir)
	if err != nil && !errors.Is(err, git.ErrNotARepo) {
		return "", err
	}
	if inLinkedWorktree(trees, dir) {
		return dir, nil
	}
	return target, nil
}

func inLinkedWorktree(trees []git.Worktree, dir string) bool {
	return slices.ContainsFunc(trees, func(tree git.Worktree) bool {
		return !tree.Main && (dir == tree.Path || strings.HasPrefix(dir, tree.Path+"/"))
	})
}

// Match the composer's eligibility rules, including manually created worktrees.
func mcpWorktreeEligible(ctx context.Context, host hostsvc.Host, dir string) (bool, error) {
	if !host.Capabilities().SessionLaunch {
		return false, nil
	}
	trees, err := host.ListWorktrees(ctx, dir)
	if errors.Is(err, git.ErrNotARepo) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if inLinkedWorktree(trees, dir) {
		return false, nil
	}
	base, err := host.WorktreeDefaultBaseRef(ctx, dir)
	return base != "", err
}

// mcpCreateError keeps the cause classifiable by the tool: validation messages
// are safe to show; anything else carries only its stage.
func mcpCreateError(stage string, result internalmcp.CreatedSession, err error) error {
	if result.SessionID != "" {
		return &internalmcp.SessionCreateStageError{Stage: stage, Err: err}
	}
	if errors.Is(err, internalmcp.ErrInvalidSessionCreate) {
		return err
	}
	var ve *sessionsvc.ValidationError
	if errors.As(err, &ve) {
		return fmt.Errorf("%w: %s; retrying the same request fails the same way. Change the request, or report this error to the user if the request is correct", internalmcp.ErrInvalidSessionCreate, ve.Error())
	}
	return &internalmcp.SessionCreateStageError{Stage: stage, Err: err}
}
