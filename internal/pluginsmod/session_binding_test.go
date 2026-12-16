package pluginsmod

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// switched maps the public conversation platform/ses to its active
// execution next/ses-2, as a completed switch does.
func switched(_ context.Context, platform, session string) (SessionBinding, error) {
	if (platform == "platform" && session == "ses") || (platform == "next" && session == "ses-2") {
		return SessionBinding{PublicPlatform: "platform", PublicSession: "ses", Platform: "next", Session: "ses-2"}, nil
	}
	return SessionBinding{PublicPlatform: platform, PublicSession: session, Platform: platform, Session: session}, nil
}

func switchedModule(t *testing.T, adapter platforms.Platform, reads *[][2]string) *Module {
	t.Helper()
	m, store := staleModule(t, adapter)
	m.deps.Binding = switched
	m.deps.Adapter = func(_ context.Context, platform, session string) (platforms.Platform, bool) {
		*reads = append(*reads, [2]string{platform, session})
		return adapter, true
	}
	_ = store
	return m
}

func TestConversationReplyFollowsActiveBinding(t *testing.T) {
	var reads [][2]string
	m := switchedModule(t, &stalePlatform{current: true}, &reads)
	key := linkConversation(t, m.store)
	m.ReplyToConversation(t.Context(), "next", "ses-2")
	if has, err := m.store.HasPluginConversationReply(t.Context(), key, "ses-2:m2"); err != nil || !has {
		t.Fatalf("reply after switch not recorded: %v %v", has, err)
	}
	for _, r := range reads {
		if r != [2]string{"next", "ses-2"} {
			t.Fatalf("read the old binding: %v", reads)
		}
	}
}

func TestSessionCompletionFollowsActiveBindingUnderPublicID(t *testing.T) {
	var reads [][2]string
	m := switchedModule(t, &stalePlatform{current: true}, &reads)
	if err := m.plugins.LinkPluginSession(t.Context(), "platform", "ses", "plugin"); err != nil {
		t.Fatal(err)
	}
	m.ReplyToSession(t.Context(), "next", "ses-2")
	rows, err := m.plugins.ClaimPluginSessionCompletions(t.Context(), 10)
	if err != nil || len(rows) != 1 || rows[0].Text != "answer" {
		t.Fatalf("completion after switch not recorded: %+v %v", rows, err)
	}
	if rows[0].PlatformID != "platform" || rows[0].SessionID != "ses" {
		t.Fatalf("completion left the public session: %+v", rows[0])
	}
	for _, r := range reads {
		if r != [2]string{"next", "ses-2"} {
			t.Fatalf("read the old binding: %v", reads)
		}
	}
}

func TestSessionFollowupReadsActiveBindingAndSendsPublicSession(t *testing.T) {
	m, p, after, sent := followupFixture(t)
	m.deps.Binding = func(_ context.Context, platform, session string) (SessionBinding, error) {
		return SessionBinding{PublicPlatform: "test", PublicSession: "session-a", Platform: "next", Session: "session-b"}, nil
	}
	var active bool
	m.deps.Adapter = func(_ context.Context, platform, session string) (platforms.Platform, bool) {
		active = active || platform == "next" && session == "session-b"
		return p, true
	}
	id, err := m.sendSession(t.Context(), "plugin-a", plugins.SessionSendParams{After: after, Prompt: "more"}, "op")
	if err != nil || id != "session-a" || len(*sent) != 1 || (*sent)[0].SessionID != "session-a" {
		t.Fatalf("follow-up after switch: id=%s sent=%+v err=%v", id, *sent, err)
	}
	if !active {
		t.Fatal("follow-up validated the old binding")
	}
}
