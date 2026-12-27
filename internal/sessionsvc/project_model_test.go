package sessionsvc

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// dirPlatform serves a session detail rooted at dir and counts lookups.
type dirPlatform struct {
	*fakePlatform
	dir     string
	lookups int
}

func (p *dirPlatform) Session(_ context.Context, id string, _, _ int) (*platforms.SessionDetail, error) {
	p.lookups++
	return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: p.dir}}, nil
}

func newProjectModelService(lists map[string][]string) (*Service, *dirPlatform) {
	return newFallthroughService(lists, false)
}

func newFallthroughService(lists map[string][]string, off bool) (*Service, *dirPlatform) {
	p := &dirPlatform{fakePlatform: &fakePlatform{id: "opencode", available: true}, dir: "/repo"}
	reg := &fakeRegistry{byID: map[platforms.ID]platforms.Platform{"opencode": p}, owner: p}
	return New(reg, Hooks{ProjectModels: func(_ context.Context, dir string) ([]string, bool) { return lists[dir], off }}), p
}

func TestSendMessageSkipsCooledProvider(t *testing.T) {
	ctx := context.Background()
	list := map[string][]string{"/repo": {"a/1", "a/2", "b/1", "c/1"}}
	for _, tc := range []struct {
		name, model, want string
		cooled            []string
		off               bool
	}{
		{"nothing cooled keeps pick", "a/2", "a/2", nil, false},
		{"cooled default walks to next provider", "", "b/1", []string{"a"}, false},
		{"explicit pick overridden", "a/2", "b/1", []string{"a"}, false},
		{"walk skips every cooled provider", "a/1", "c/1", []string{"a", "b"}, false},
		{"pick outside list replaced", "x/9", "a/1", []string{"x"}, false},
		{"uncooled pick outside list kept", "x/9", "x/9", []string{"a"}, false},
		{"nothing usable leaves request untouched", "b/1", "b/1", []string{"a", "b", "c"}, false},
		{"off disables substitution", "a/1", "a/1", []string{"a"}, true},
		{"off still fills the default", "", "a/1", []string{"a"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, p := newFallthroughService(list, tc.off)
			for _, prov := range tc.cooled {
				svc.RecordCooldown(ctx, prov, time.Hour)
			}
			if err := svc.SendMessage(ctx, "opencode", platforms.SendMessageRequest{SessionID: "s1", Message: "hi", Model: tc.model}); err != nil {
				t.Fatal(err)
			}
			if got := p.sent[0].Model; got != tc.want {
				t.Fatalf("model = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRecordCooldownClampAndExpiry(t *testing.T) {
	ctx := context.Background()
	patience, fallback := 5*time.Minute, 15*time.Minute
	for _, tc := range []struct {
		name      string
		requested time.Duration
		lasts     time.Duration
	}{
		{"short request floored at patience", time.Second, patience},
		{"zero uses fallback", 0, fallback},
		{"negative uses fallback", -time.Minute, fallback},
		{"long request kept", time.Hour, time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := New(&fakeRegistry{}, Hooks{CooldownTimes: func(context.Context) (time.Duration, time.Duration) { return patience, fallback }})
			now := time.Unix(1_000, 0)
			svc.cooldowns.now = func() time.Time { return now }
			svc.RecordCooldown(ctx, "a", tc.requested)
			now = now.Add(tc.lasts - time.Nanosecond)
			if svc.cooldowns.active("a").IsZero() {
				t.Fatal("cooldown ended early")
			}
			now = now.Add(time.Nanosecond)
			if !svc.cooldowns.active("a").IsZero() {
				t.Fatal("expired cooldown still applies")
			}
		})
	}
}

// A model reference carries its platform: the session's own prefix is
// stripped, another platform's is refused, and a project model for another
// platform leaves the session on its own default.
func TestSessionModelPlatformPrefix(t *testing.T) {
	ctx := context.Background()
	svc, oc := newProjectModelService(map[string][]string{"/repo": {"claudecode:anthropic/sonnet"}})
	if m, err := svc.sessionModel(ctx, oc, "s", ""); err != nil || m != "" {
		t.Fatalf("foreign project model = %q %v", m, err)
	}
	if _, err := svc.sessionModel(ctx, oc, "s", "claudecode:anthropic/sonnet"); err == nil {
		t.Fatal("foreign prefix accepted")
	}
	oc.id = "r-box:claudecode"
	if m, err := svc.sessionModel(ctx, oc, "s", "claudecode:anthropic/sonnet"); err != nil || m != "anthropic/sonnet" {
		t.Fatalf("own prefix = %q %v", m, err)
	}
}
