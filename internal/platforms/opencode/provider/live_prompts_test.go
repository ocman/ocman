package opencode

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

func TestRefreshPermissionsRequiresSuccessfulLiveSnapshot(t *testing.T) {
	const dir, sid = "/repo/inbox", "ses-inbox"
	var fail atomic.Bool
	var empty atomic.Bool
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/permission" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("directory") != dir {
			t.Errorf("wrong directory: %s", r.URL)
		}
		if fail.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if empty.Load() {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `[{"id":"perm-live","sessionID":"ses-inbox","permission":"bash"}]`)
	})
	withTestPort(t, dir, port)
	a := New(newBoundTestDBWithSession(t, sid, dir), nil, nil, ocapi.Auth{})
	prompts, err := a.RefreshPermissions(t.Context(), sid)
	if err != nil || len(prompts) != 1 || prompts[0]["id"] != "perm-live" {
		t.Fatalf("live snapshot: %+v, %v", prompts, err)
	}
	fail.Store(true)
	if _, err := a.RefreshPermissions(t.Context(), sid); err == nil {
		t.Fatal("unreachable snapshot reported success")
	}
	prompts, _ = a.ListPermissions(t.Context(), sid)
	if len(prompts) != 1 {
		t.Fatal("failed snapshot discarded cached permission")
	}
	fail.Store(false)
	empty.Store(true)
	prompts, err = a.RefreshPermissions(t.Context(), sid)
	if err != nil || len(prompts) != 0 {
		t.Fatalf("resolved snapshot: %+v, %v", prompts, err)
	}
	if _, err := a.RefreshPermissions(t.Context(), "missing-session"); err == nil {
		t.Fatal("missing session reported a live snapshot")
	}
}

func TestPromptReconciliationDoesNotRestorePromptResolvedDuringSnapshot(t *testing.T) {
	const (
		dir = "/repo/race"
		sid = "ses-race"
		pid = "perm-race"
	)
	requestStarted := make(chan struct{})
	releaseResponse := make(chan struct{})
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/permission" {
			close(requestStarted)
			<-releaseResponse
			_, _ = w.Write([]byte(`[{"id":"perm-race","sessionID":"ses-race","permission":"Bash"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})

	a := New(nil, nil, nil, ocapi.Auth{})
	a.ObservePromptAsked("", dir, "permission", platforms.LivePrompt{
		"id": pid, "sessionID": sid, "permission": "Bash",
	})
	done := a.StartPromptReconciliation(context.Background(), port, []string{dir})
	<-requestStarted
	a.ObservePromptResolved(dir, "permission", sid, pid)
	close(releaseResponse)
	<-done

	prompts, _ := a.ListPermissions(context.Background(), sid)
	if len(prompts) != 0 {
		t.Fatalf("permissions = %#v, stale snapshot restored resolved prompt", prompts)
	}
}

func TestPromptResponsesUseSessionDirectoryAndInvalidateRegistry(t *testing.T) {
	const (
		dir = "/repo/session with space"
		sid = "ses-response"
	)
	var requests atomic.Int32
	var permissionPath, permissionBody string
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("directory"); got != dir {
			t.Errorf("%s directory query = %q, want %q", r.URL.Path, got, dir)
		}
		if r.Method == http.MethodPost {
			requests.Add(1)
			if strings.HasPrefix(r.URL.Path, "/permission/") {
				permissionPath = r.URL.Path
				body, _ := io.ReadAll(r.Body)
				permissionBody = string(body)
			}
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	withTestPort(t, dir, port)

	a := New(newBoundTestDBWithSession(t, sid, dir), nil, nil, ocapi.Auth{})
	a.ObservePromptAsked("", dir, "permission", platforms.LivePrompt{"id": "perm-1", "sessionID": sid, "permission": "Bash"})
	if err := a.RespondPermission(context.Background(), platforms.RespondPermissionRequest{SessionID: sid, PermissionID: "perm-1", Reply: "once"}); err != nil {
		t.Fatalf("RespondPermission: %v", err)
	}
	a.ObservePromptAsked("", dir, "question", platforms.LivePrompt{"id": "question-1", "sessionID": sid})
	if err := a.RespondQuestion(context.Background(), platforms.RespondQuestionRequest{SessionID: sid, RequestID: "question-1"}); err != nil {
		t.Fatalf("RespondQuestion: %v", err)
	}
	a.ObservePromptAsked("", dir, "question", platforms.LivePrompt{"id": "question-2", "sessionID": sid})
	if err := a.RejectQuestion(context.Background(), platforms.RejectQuestionRequest{SessionID: sid, RequestID: "question-2"}); err != nil {
		t.Fatalf("RejectQuestion: %v", err)
	}

	permissions, _ := a.ListPermissions(context.Background(), sid)
	questions, _ := a.ListQuestions(context.Background(), sid)
	if len(permissions) != 0 || len(questions) != 0 {
		t.Fatalf("remaining prompts = permissions:%#v questions:%#v", permissions, questions)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("response requests = %d, want 3", got)
	}
	if permissionPath != "/permission/perm-1/reply" || permissionBody != `{"reply":"once"}` {
		t.Fatalf("permission response = %s %s", permissionPath, permissionBody)
	}
}

func TestV2PermissionResponseUsesSessionScopedEndpoint(t *testing.T) {
	const (
		dir = "/repo/v2"
		sid = "ses-v2"
	)
	var path, body string
	var pending atomic.Bool
	pending.Store(true)
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			path = r.URL.Path
			payload, _ := io.ReadAll(r.Body)
			body = string(payload)
			if path == "/api/session/ses-v2/permission/perm-v2/reply" {
				pending.Store(false)
			}
			return
		}
		if r.URL.Path == "/permission" && pending.Load() {
			_, _ = w.Write([]byte(`[{"id":"perm-v2","sessionID":"ses-v2","action":"bash","resources":["git status"]}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	withTestPort(t, dir, port)

	a := New(newBoundTestDBWithSession(t, sid, dir), nil, nil, ocapi.Auth{})
	a.ObservePromptAsked("", dir, "permission", platforms.LivePrompt{
		"id": "perm-v2", "sessionID": sid, "action": "bash", "resources": []string{"git status"},
	})
	if err := a.RespondPermission(context.Background(), platforms.RespondPermissionRequest{SessionID: sid, PermissionID: "perm-v2", Reply: "always"}); err != nil {
		t.Fatalf("RespondPermission: %v", err)
	}
	if path != "/api/session/ses-v2/permission/perm-v2/reply" || body != `{"reply":"always"}` {
		t.Fatalf("permission response = %s %s", path, body)
	}
	<-a.StartPromptReconciliation(context.Background(), port, []string{dir})
	prompts, _ := a.ListPermissions(context.Background(), sid)
	if len(prompts) != 0 {
		t.Fatalf("permissions after reply = %#v, prompt came back", prompts)
	}
}

func TestPromptReconciliationReportsLiveWorktreePermissionWithStaleStoredStatus(t *testing.T) {
	const (
		root     = "/repo/project"
		worktree = "/repo/.worktrees/project/feature"
	)
	ResetCaches()
	seen := make(map[string]bool)
	var mu sync.Mutex
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Query().Get("directory")] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/permission" && r.URL.Query().Get("directory") == worktree {
			_, _ = w.Write([]byte(`[{"id":"perm-worktree","sessionID":"ses-worktree","permission":"Bash"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	a := New(newTestDBWithSessions(t, []testSession{{id: "ses-worktree", directory: worktree}}), nil, nil, ocapi.Auth{})
	a.ObserveSessionStatus(port, a.StatusPortGeneration(port), "ses-worktree", "busy")
	var permissions []platforms.LivePrompt
	<-a.StartPromptReconciliation(context.Background(), port, []string{root}, func(prompt platforms.LivePrompt) {
		permissions = append(permissions, prompt)
	})

	mu.Lock()
	defer mu.Unlock()
	if !seen[worktree] {
		t.Fatalf("reconciled directories = %v, want live worktree despite stale stored status", seen)
	}
	if len(permissions) != 1 || permissions[0]["id"] != "perm-worktree" {
		t.Fatalf("reported permissions = %#v, want perm-worktree", permissions)
	}
}

func TestNewerPromptReconciliationWinsOlderSlowSnapshot(t *testing.T) {
	const dir = "/repo/reconnect-race"
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var permissionRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/permission" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if permissionRequests.Add(1) == 1 {
			close(firstStarted)
			<-releaseFirst
			_, _ = w.Write([]byte(`[{"id":"stale-permission","sessionID":"ses-race","permission":"Bash"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	a := New(nil, nil, nil, ocapi.Auth{})
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	olderDone := a.StartPromptReconciliation(context.Background(), port, []string{dir})
	<-firstStarted
	<-a.StartPromptReconciliation(context.Background(), port, []string{dir})
	close(releaseFirst)
	<-olderDone

	prompts, _ := a.ListPermissions(context.Background(), "ses-race")
	if len(prompts) != 0 {
		t.Fatalf("permissions = %#v, older snapshot overwrote newer reconciliation", prompts)
	}
}

func TestClearPromptsForPortRemovesOnlyOwnedDirectories(t *testing.T) {
	a := New(nil, nil, nil, ocapi.Auth{})
	port := fakePort(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	<-a.StartPromptReconciliation(context.Background(), port, []string{"/repo/owned"})

	a.ObservePromptAsked(port, "/repo/owned", "permission", platforms.LivePrompt{"id": "owned", "sessionID": "ses-owned"})
	a.ObservePromptAsked("other-port", "/repo/other", "permission", platforms.LivePrompt{"id": "other", "sessionID": "ses-other"})
	a.ClearPromptsForPort(port)

	owned, _ := a.ListPermissions(context.Background(), "ses-owned")
	other, _ := a.ListPermissions(context.Background(), "ses-other")
	if len(owned) != 0 || len(other) != 1 {
		t.Fatalf("after clear: owned=%#v other=%#v", owned, other)
	}
}

func TestClearPromptsForPortReclaimsResolvedMarkersAndAffinity(t *testing.T) {
	resetSessionPortAffinityForTests()
	defer resetSessionPortAffinityForTests()
	oldCatalogCache := catalogCache
	catalogCache = newHTTPCache(time.Minute)
	defer func() {
		catalogCache = oldCatalogCache
	}()

	a := New(nil, nil, nil, ocapi.Auth{})
	const (
		port = "4321"
		dir  = "/repo/owned"
		sid  = "ses-owned"
		pid  = "perm-owned"
	)
	a.ObservePromptAsked(port, dir, "permission", platforms.LivePrompt{"id": pid, "sessionID": sid})
	a.ObservePromptResolved(dir, "permission", sid, pid)
	td.rememberSessionPort(sid, port)
	catalogCache.put(port, "/agent", []byte("catalog"))

	a.ClearPromptsForPort(port)

	if len(a.prompts.changed) != 0 {
		t.Fatalf("resolved prompt markers = %d, want 0", len(a.prompts.changed))
	}
	if got := td.preferredSessionPort(sid); got != "" {
		t.Fatalf("session affinity after port removal = %q, want empty", got)
	}
	if len(catalogCache.entries) != 0 {
		t.Fatalf("HTTP cache rows after port removal = %d", len(catalogCache.entries))
	}
}

func TestPromptReconciliationMergesUnrelatedConcurrentAsk(t *testing.T) {
	const dir = "/repo/merge-race"
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/permission" {
			close(started)
			<-release
			_, _ = w.Write([]byte(`[{"id":"before","sessionID":"ses-before","permission":"Bash"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	a := New(nil, nil, nil, ocapi.Auth{})
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	done := a.StartPromptReconciliation(context.Background(), port, []string{dir})
	<-started
	a.ObservePromptAsked(port, dir, "permission", platforms.LivePrompt{"id": "during", "sessionID": "ses-during"})
	close(release)
	<-done

	before, _ := a.ListPermissions(context.Background(), "ses-before")
	during, _ := a.ListPermissions(context.Background(), "ses-during")
	if len(before) != 1 || len(during) != 1 {
		t.Fatalf("merged snapshot: before=%#v during=%#v", before, during)
	}
}

func TestListQuestionsRefreshesAuthoritativeSnapshot(t *testing.T) {
	const dir = "/repo/questions"
	const sid = "ses-questions"
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	withTestPort(t, dir, port)

	a := New(newBoundTestDBWithSession(t, sid, dir), nil, nil, ocapi.Auth{})
	a.ObservePromptAsked("", dir, "question", platforms.LivePrompt{"id": "stale", "sessionID": sid})
	prompts, err := a.ListQuestions(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 0 {
		t.Fatalf("questions=%#v, want authoritative dismissal", prompts)
	}
}

func TestReconnectReconcilesPreviouslyObservedIdleDirectory(t *testing.T) {
	const root, worktree = "/repo/main", "/repo/worktree-idle"
	port := fakePort(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})

	a := New(nil, nil, nil, ocapi.Auth{})
	<-a.StartPromptReconciliation(context.Background(), port, []string{root})
	a.ObservePromptAsked(port, worktree, "permission", platforms.LivePrompt{"id": "stale-idle", "sessionID": "ses-idle"})
	<-a.StartPromptReconciliation(context.Background(), port, []string{root})

	prompts, _ := a.ListPermissions(context.Background(), "ses-idle")
	if len(prompts) != 0 {
		t.Fatalf("idle worktree prompts=%#v, want stale prompt removed on reconnect", prompts)
	}
}

func TestClearPromptsForPortBeatsInflightSnapshot(t *testing.T) {
	const dir = "/repo/disappeared"
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/permission" {
			close(started)
			<-release
			_, _ = w.Write([]byte(`[{"id":"ghost","sessionID":"ses-ghost","permission":"Bash"}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	a := New(nil, nil, nil, ocapi.Auth{})
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	done := a.StartPromptReconciliation(context.Background(), port, []string{dir})
	<-started
	a.ClearPromptsForPort(port)
	close(release)
	<-done
	prompts, _ := a.ListPermissions(context.Background(), "ses-ghost")
	if len(prompts) != 0 {
		t.Fatalf("dead-port prompts=%#v, want empty", prompts)
	}
}

func TestClearPromptsForPortRejectsBufferedOldStreamEvent(t *testing.T) {
	a := New(nil, nil, nil, ocapi.Auth{})
	const port = "12345"
	generation := a.PromptPortGeneration(port)
	a.ClearPromptsForPort(port)
	a.ObservePromptAskedFromPort(port, generation, "/repo/dead", "permission", platforms.LivePrompt{"id": "ghost-event", "sessionID": "ses-ghost-event"})
	prompts, _ := a.ListPermissions(context.Background(), "ses-ghost-event")
	if len(prompts) != 0 {
		t.Fatalf("old-stream prompts=%#v, want empty", prompts)
	}
}

func TestListQuestionsDiscoversMissedChildDirectoryPrompt(t *testing.T) {
	parentID, childID := "ses-parent-missed", "ses-child-missed"
	parentDir, childDir := "/repo/main", "/repo/worktree-missed"
	port := fakePort(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/question" && r.URL.Query().Get("directory") == childDir {
			_, _ = w.Write([]byte(`[{"id":"missed-child-question","sessionID":"ses-child-missed","questions":[]}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	withTestPort(t, parentDir, port)

	database := newTestDBWithSessions(t, []testSession{
		{id: parentID, directory: parentDir},
		{id: childID, directory: childDir, parentID: &parentID},
	})
	a := New(database, nil, nil, ocapi.Auth{})
	a.rt.rememberSessionPort(parentID, port)
	prompts, err := a.ListQuestions(context.Background(), parentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || prompts[0]["id"] != "missed-child-question" {
		t.Fatalf("questions=%#v, want missed child prompt", prompts)
	}
}

// Only the owning host's confirmed stop proves that a session has no prompts. A
// server that survived an ocman restart is not published until it is validated.
func TestRefreshPermissionsTellsStoppedFromUnreachable(t *testing.T) {
	const dir, sid = "/repo/inbox", "ses-inbox"
	port := fakePort(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	})
	withTestPort(t, dir, port)
	database := newTestDBWithSessions(t, []testSession{{id: sid, directory: dir}, {id: "gone", directory: "/elsewhere"}})
	a := New(database, nil, nil, ocapi.Auth{})
	ambiguous := func(when, id string) {
		t.Helper()
		if _, err := a.RefreshPermissions(t.Context(), id); !errors.Is(err, platforms.ErrPlatformUnreachable) || errors.Is(err, platforms.ErrNotRunning) {
			t.Fatalf("%s: %v, want an ambiguous failure", when, err)
		}
	}
	ambiguous("instance not answering", sid)
	ambiguous("no published route", "gone")
	a.rt.SetMachineServer("")
	ambiguous("cleared route", "gone")
	a.rt.rememberSessionPort("gone", port)
	a.rt.SetMachineServerStopped(true)
	if _, err := a.RefreshPermissions(t.Context(), "gone"); !errors.Is(err, platforms.ErrNotRunning) || !errors.Is(err, platforms.ErrPlatformUnreachable) {
		t.Fatalf("stopped: %v, want ErrNotRunning", err)
	}
	a.rt.SetMachineServer(port)
	ambiguous("published again", sid)
}
