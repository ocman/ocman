package pluginsmod

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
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

func TestSessionPreviewWatchesActiveBindingUnderPublicOwnership(t *testing.T) {
	const owner = "org.example.im"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store := openStore(t)
	d := plugins.Description{ID: owner, Name: "IM", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
		Capabilities: []plugins.Capability{plugins.StreamingSessionCapability}, RequestedGrants: []string{plugins.SessionRunGrant},
		Settings: []plugins.Setting{{Key: "project", Label: "Project", Type: "string", Required: true}}}
	if err := store.DiscoverPlugin(ctx, d, "/"+owner, strings.Repeat("a", 64), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPluginEnabled(ctx, owner, true, d.RequestedGrants); err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	ended := make(chan struct{})
	p := &previewTestPlatform{fake: platformtest.Fake{ProxyEventsFn: func(ctx context.Context, id string, _ io.Writer, flush func()) error {
		opened <- id
		flush()
		<-ctx.Done()
		close(ended)
		return ctx.Err()
	}}}
	var adapters [][2]string
	m := NewModule(Deps{Store: store, Binding: switched, Adapter: func(_ context.Context, platform, session string) (platforms.Platform, bool) {
		adapters = append(adapters, [2]string{platform, session})
		return p, true
	}})
	m.Bind(ctx)
	defer func() { cancel(); m.workers.Close() }()
	if err := m.plugins.LinkPluginSession(ctx, "platform", "ses", owner); err != nil {
		t.Fatal(err)
	}
	m.watchSessionPreview(ctx, owner, "platform", "ses", nil, true)
	select {
	case id := <-opened:
		if id != "ses-2" {
			t.Fatalf("preview watched the retired execution %q", id)
		}
	case <-ctx.Done():
		t.Fatal("preview never subscribed")
	}
	m.stopSessionPreview("platform", "ses")
	select {
	case <-ended:
	case <-ctx.Done():
		t.Fatal("public stop did not cancel the active watch")
	}
}
