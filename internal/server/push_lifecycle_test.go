package server

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

func TestPushSnapshotReusesUnchangedLifecycles(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := newPushProbePlatform("r-owner:fake")
	reg.Register(p)
	now := time.Now().UnixMilli()
	for i := range 3 {
		p.SessionList = append(p.SessionList, db.Session{ID: fmt.Sprintf("s%d", i), Status: db.StatusWaiting, TimeUpdated: now - int64(i)})
	}
	snapshot := func(step string, wantReads int64, wantRows int) {
		t.Helper()
		p.lifecycleReads.Store(0)
		rows, err := s.pushSnapshot(t.Context())
		if err != nil || len(rows) != wantRows {
			t.Fatalf("%s: %d candidates, %v, want %d", step, len(rows), err, wantRows)
		}
		if reads := p.lifecycleReads.Load(); reads != wantReads {
			t.Errorf("%s: %d lifecycle reads, want %d", step, reads, wantReads)
		}
		if kept := len(s.pushCompletions.reads); kept > len(p.SessionList) {
			t.Errorf("%s: cache holds %d reads for %d rows", step, kept, len(p.SessionList))
		}
	}
	snapshot("first", 3, 3)
	snapshot("unchanged", 0, 3)

	p.SessionList[0].TimeUpdated++
	snapshot("one updated", 1, 3)
	p.SessionList[0].Status = db.StatusDone
	snapshot("one changed status", 1, 3)
	p.SessionList[0].LastMessageAt = now
	snapshot("one new message", 1, 3)

	// The row lags behind a resumed turn: never reuse the running state.
	p.life = &platforms.SessionLifecycle{Status: db.StatusBusy, LatestMessageRole: "assistant", LatestMessageID: "answer"}
	p.SessionList[0].TimeUpdated++
	snapshot("resumed", 1, 2)
	snapshot("still resumed", 1, 2)
	// A send reads the owner again, so the cached answers of s1 and s2 do not count.
	if relevant, err := s.pushRelevant(t.Context(), map[string]bool{"ocman:r-owner:fake:s1:completed:answer": true}); err != nil || len(relevant) != 0 {
		t.Errorf("resumed turn still relevant: %v, %v", relevant, err)
	}
	p.life = &platforms.SessionLifecycle{Status: db.StatusWaiting, LatestMessageRole: "assistant", LatestMessageID: "next"}
	snapshot("finished again", 1, 3)

	s.pushCompletions.forget()
	snapshot("forgotten", 3, 3)
	// An answer that no row shows yet is found by the next backstop.
	p.life = &platforms.SessionLifecycle{Status: db.StatusWaiting, LatestMessageRole: "assistant", LatestMessageID: "unlisted"}
	s.pushCompletions.forget()
	if rows, err := s.pushSnapshot(t.Context()); err != nil || len(rows) != 3 || !strings.HasSuffix(rows[0].Key, ":unlisted") {
		t.Errorf("backstop missed a new answer: %+v, %v", rows, err)
	}

	p.SessionList = p.SessionList[:1]
	snapshot("rows gone", 0, 1)
	p.SessionList = nil
	snapshot("no rows", 0, 0)
}

func TestPushSnapshotRetriesFailedLifecycle(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := newPushProbePlatform("r-owner:fake")
	p.SessionList = []db.Session{{ID: "s1", Status: db.StatusWaiting, TimeUpdated: time.Now().UnixMilli()}}
	reg.Register(p)
	p.readLife = func(context.Context, string) (*platforms.SessionLifecycle, error) {
		return nil, platforms.ErrRemoteOffline
	}
	if _, err := s.pushSnapshot(t.Context()); err == nil {
		t.Fatal("failed lifecycle read was not reported")
	}
	p.readLife = nil
	if rows, err := s.pushSnapshot(t.Context()); err != nil || len(rows) != 1 {
		t.Fatalf("recovered owner = %+v, %v", rows, err)
	}
}

// The native read can have a newer answer than the row lists. A first device
// must start from it, or that answer would be sent once the row catches up.
func TestFirstDeviceBaselineIgnoresEarlierLifecycleReads(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := newPushProbePlatform("r-owner:fake")
	p.SessionList = []db.Session{{ID: "s1", Status: db.StatusWaiting, TimeUpdated: time.Now().UnixMilli()}}
	reg.Register(p)
	if _, err := s.pushSnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"endpoint":"https://fcm.googleapis.com/fcm/send/device","keys":{"p256dh":%q,"auth":%q}}`,
		base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(make([]byte, 16)))
	p.lifecycleReads.Store(0)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "https://ocman.test/api/notifications/subscribe", strings.NewReader(body))
	r.Header.Set("Origin", "https://ocman.test")
	moduletest.Mount(s.notificationsModule()).ServeHTTP(w, r)
	if w.Code >= http.StatusBadRequest {
		t.Fatalf("subscribe: %d %s", w.Code, w.Body)
	}
	if reads := p.lifecycleReads.Load(); reads != 1 {
		t.Fatalf("baseline made %d lifecycle reads, want 1", reads)
	}
}

// An idle event can reach the hub before the list row shows the new answer. The
// check it wakes must queue that answer, not reuse the previous one.
func TestReportedChangeRereadsLaggingRow(t *testing.T) {
	const platform = "r-owner:fake"
	for _, tc := range []struct {
		name string
		fire func(*Server, platforms.SessionEventSink)
	}{
		{"idle", func(_ *Server, k platforms.SessionEventSink) { k.OnSessionIdle(platform, "s1") }},
		{"status by kind", func(_ *Server, k platforms.SessionEventSink) { k.OnSessionStatus("fake", "s1", db.StatusWaiting, 0) }},
		{"background", func(_ *Server, k platforms.SessionEventSink) { k.OnSessionBackgroundChanged(platform, "s1") }},
		{"execution", func(_ *Server, k platforms.SessionEventSink) { k.OnSessionIdle(platform, "s1-exec") }},
		// The OpenCode watcher reports these without a status it already saw.
		{"opencode idle", func(s *Server, _ platforms.SessionEventSink) {
			s.autoapproveEngineDeps().BroadcastSessionIdle("fake", "s1")
		}},
		{"opencode changed", func(s *Server, _ platforms.SessionEventSink) {
			s.autoapproveEngineDeps().BroadcastSessionChanged("s1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			p := newPushProbePlatform(platform)
			now := time.Now().UnixMilli()
			p.SessionList = []db.Session{
				{ID: "s1", ExecutionID: "s1-exec", Status: db.StatusWaiting, TimeUpdated: now},
				{ID: "s2", Status: db.StatusWaiting, TimeUpdated: now - 1},
			}
			reg.Register(p)
			sink := s.notifyingSessionEventSink(platforms.SessionEventSink{})
			answer := func(id string) {
				p.life = &platforms.SessionLifecycle{Status: db.StatusWaiting, LatestMessageRole: "assistant", LatestMessageID: id}
			}
			check := func(want string) {
				t.Helper()
				p.lifecycleReads.Store(0)
				rows, err := s.pushSnapshot(t.Context())
				if err != nil || len(rows) != 2 || !strings.HasSuffix(rows[0].Key, ":s1:completed:"+want) {
					t.Fatalf("candidates = %+v, %v, want s1 answer %q", rows, err, want)
				}
				if reads := p.lifecycleReads.Load(); reads != 1 {
					t.Errorf("%d lifecycle reads, want only the changed session", reads)
				}
			}
			if _, err := s.pushSnapshot(t.Context()); err != nil {
				t.Fatal(err)
			}
			answer("next")
			tc.fire(s, sink)
			check("next")

			// The change lands while a snapshot is still reading the old answer.
			s.pushCompletions.forgetSession("s1")
			p.readLife = func(context.Context, string) (*platforms.SessionLifecycle, error) {
				old := *p.life
				answer("last")
				tc.fire(s, sink)
				return &old, nil
			}
			check("next")
			p.readLife = nil
			check("last")
		})
	}
}
