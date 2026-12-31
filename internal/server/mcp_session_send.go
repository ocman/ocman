package server

import (
	"context"
	"errors"
	"strings"

	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/sessionhandoff"
)

var errSessionMutationInProgress = errors.New("session mutation in progress; retry shortly")

const (
	agentMessageHead = "<agent-message from=\"ocman.sessions\">\n" +
		"[Agent message] Sent by an agent through ocman.sessions, not the user. The message follows:\n"
	agentMessageTail = "\n</agent-message>"
)

// agentMessage marks a prompt as sent by an agent, without user authority.
func agentMessage(prompt string) string { return agentMessageHead + prompt + agentMessageTail }

// SendSessionMessage uses the composer's direct-send path, never the held queue.
// Keep MCP agent delivery distinct from human input in native history and the UI.
func (s sessionMCPService) SendSessionMessage(ctx context.Context, platform, id, prompt string) (internalmcp.SentSession, error) {
	ctx, platform, id, public, release, err := s.activeBinding(ctx, platform, id)
	if err != nil {
		return internalmcp.SentSession{}, err
	}
	defer release()
	platform, id, _, err = s.resolveTarget(ctx, platform, id)
	if err != nil {
		return internalmcp.SentSession{}, err
	}
	if public == "" {
		public = id
	}
	if s.server.queueModule().External(ctx, platform, id) {
		return internalmcp.SentSession{}, platforms.ErrUserMustContinue
	}
	if err := s.server.sendNow(ctx, platform, platforms.SendMessageRequest{SessionID: id, Message: agentMessage(prompt), Automatic: true}); err != nil {
		return internalmcp.SentSession{}, err
	}
	return internalmcp.SentSession{Platform: platform, SessionID: public, Sent: true}, nil
}

// activeBinding routes a send for a switched conversation to its active
// execution, as withOwnedSessionPath does for HTTP. Agent messages carry no
// model, so a stale platform hint on the same owner is rebound; another owner
// fails closed. The returned release ends the conversation's mutation lock.
func (s sessionMCPService) activeBinding(ctx context.Context, platform, id string) (context.Context, string, string, string, func(), error) {
	release := func() {}
	if !identity.IsSessionID(id) {
		return ctx, platform, id, "", release, nil
	}
	m := s.server.handoffModule()
	unlock, ok := m.Lock(id)
	if !ok {
		return ctx, "", "", "", release, errSessionMutationInProgress
	}
	a, err := m.Active(ctx, id)
	if err != nil {
		unlock()
		return ctx, "", "", "", release, err
	}
	if a.Root == "" {
		return ctx, platform, id, "", unlock, nil
	}
	owner, _ := platforms.SplitPlatformID(platform)
	activeOwner, _ := platforms.SplitPlatformID(a.Platform)
	if a.Root != id || platform != "" && owner != activeOwner {
		unlock()
		return ctx, "", "", "", release, platforms.ErrNotFound
	}
	return sessionhandoff.WithSegment(ctx, a), a.Platform, a.Binding, a.Root, unlock, nil
}

// resolveTarget resolves a session an MCP action mutates. An explicit
// platform is checked without falling back to another owner, so a
// disconnected remote fails closed; an omitted one searches every adapter.
func (s sessionMCPService) resolveTarget(ctx context.Context, platform, id string) (string, string, *platforms.SessionDetail, error) {
	if strings.HasPrefix(id, "ocm_") || s.server.sessions.CanonicalSessionReferences(platform) {
		info, err := s.server.sessions.LookupSessionReference(ctx, platform, id)
		if err != nil {
			return "", "", nil, err
		}
		platform, id = s.identityPlatform(ctx, info), s.server.sessions.CoreSessionReference(info)
	}
	if platform == "" {
		adapter, detail, err := s.findSession(ctx, id, 0)
		if err != nil {
			return "", "", nil, err
		}
		return string(adapter.ID()), id, detail, nil
	}
	detail, err := s.readTarget(ctx, platform, id)
	return platform, id, detail, err
}

func (s sessionMCPService) readTarget(ctx context.Context, platform, id string) (*platforms.SessionDetail, error) {
	adapter, ok := s.server.registry.Get(platforms.ID(platform))
	if !ok {
		return nil, platforms.ErrNotFound
	}
	detail, err := adapter.Session(ctx, id, 0, 0)
	if err != nil {
		return nil, err
	}
	if detail == nil || detail.Session == nil {
		return nil, platforms.ErrNotFound
	}
	return detail, nil
}
