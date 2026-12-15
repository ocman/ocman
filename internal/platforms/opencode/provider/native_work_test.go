package opencode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

const nativeWorkSchedules = `{"data":[
 {"id":"sch_every","sessionID":"%s","name":"check CI","when":{"type":"every","every":"5 minutes"},"tz":"Europe/Brussels",
  "action":{"type":"prompt","prompt":"Check the PR checks"},"status":"active","nextDueAt":1765800000000,"runCount":2,"time":{"created":1,"updated":2}},
 {"id":"sch_paused","name":"nightly","when":{"type":"cron","cron":"0 3 * * *"},"tz":"UTC",
  "action":{"type":"prompt","prompt":"Summarise"},"status":"paused","runCount":0,"time":{"created":1,"updated":2}},
 {"id":"sch_once","when":{"type":"in","in":"90 seconds"},"tz":"UTC",
  "action":{"type":"prompt","prompt":"Remind me"},"status":"active","nextDueAt":1765800090000,"runCount":0,"time":{"created":1,"updated":2}},
 {"id":"sch_done","name":"finished","when":{"type":"at","at":"2026-12-01T10:00"},"tz":"UTC",
  "action":{"type":"prompt","prompt":"x"},"status":"done","runCount":1,"time":{"created":1,"updated":2}}
]}`

const nativeWorkJobs = `{"data":[
 {"kind":"image","id":"image_1","sessionID":"s","status":"running","title":"a red fox","time":{"started":1765800000000},"path":"/repo/fox","model":"gpt-image-1"},
 {"kind":"image","id":"image_2","sessionID":"s","status":"completed","time":{"started":1,"completed":2},"path":"/repo/old","model":"m"}
]}`

type nativeWorkServer struct {
	mu        sync.Mutex
	schedules string
	jobs      string
	listCode  int
	listBody  string
	jobCode   int
	paused    []string
	pauseCode map[string]int
	pauseBody string
}

func (s *nativeWorkServer) handle(t *testing.T, sid string) func(w http.ResponseWriter, r *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/experimental/schedule":
			if got := r.URL.Query().Get("sessionID"); got != sid {
				t.Errorf("schedule sessionID = %q", got)
			}
			if s.listCode != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(s.listCode)
				_, _ = w.Write([]byte(s.listBody))
				return true
			}
			writeJSONBody(w, strings.Replace(s.schedules, "%s", sid, 1))
			return true
		case r.Method == http.MethodGet && r.URL.Path == "/api/experimental/job":
			q := r.URL.Query()
			if q.Get("sessionID") != sid || q.Get("kind") != "image" || q.Get("status") != "running" {
				t.Errorf("job query = %s", r.URL.RawQuery)
			}
			if s.jobCode != 0 {
				w.WriteHeader(s.jobCode)
				return true
			}
			writeJSONBody(w, s.jobs)
			return true
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/experimental/schedule/") && strings.HasSuffix(r.URL.Path, "/pause"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/experimental/schedule/"), "/pause")
			s.paused = append(s.paused, id)
			if code := s.pauseCode[id]; code != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"_tag":"Schedule.NotFoundError","message":"Schedule not found"}`))
				return true
			}
			body := s.pauseBody
			if body == "" {
				body = `{"data":{"id":"` + id + `","status":"paused"}}`
			}
			writeJSONBody(w, body)
			return true
		}
		return false
	}
}

func nativeWorkAdapter(t *testing.T, sid string, s *nativeWorkServer) *Adapter {
	t.Helper()
	f := newV2Fake(t, true, s.handle(t, sid))
	return nativeQueueAdapter(t, sid, "/tmp/proj-"+sid, f)
}

func TestNativeWork_ListsActiveSchedulesAndRunningImageJobs(t *testing.T) {
	const sid = "ses_native_list"
	a := nativeWorkAdapter(t, sid, &nativeWorkServer{schedules: nativeWorkSchedules, jobs: nativeWorkJobs})
	got, err := a.NativeWork(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	want := []platforms.NativeWork{
		{ID: "schedule:sch_every", Kind: "schedule", Description: `check CI: prompts "Check the PR checks"`,
			When: "every 5 minutes (Europe/Brussels); next 2025-12-15T12:00:00Z"},
		{ID: "schedule:sch_once", Kind: "schedule", Description: `sch_once: prompts "Remind me"`,
			When: "once, 90 seconds after creation; next 2025-12-15T12:01:30Z"},
		{ID: "job:image_1", Kind: "job", Description: `image generation "a red fox" with gpt-image-1, saving to /repo/fox`,
			When: "running since 2025-12-15T12:00:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NativeWork =\n%#v\nwant\n%#v", got, want)
	}
}

func TestNativeWork_EmptyIsNotNil(t *testing.T) {
	const sid = "ses_native_empty"
	a := nativeWorkAdapter(t, sid, &nativeWorkServer{schedules: `{"data":[]}`, jobs: `{"data":[]}`})
	got, err := a.NativeWork(context.Background(), sid)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("NativeWork = %#v, %v", got, err)
	}
}

func TestNativeWork_SchedulesDisabledMeansNoneRun(t *testing.T) {
	const sid = "ses_native_disabled"
	a := nativeWorkAdapter(t, sid, &nativeWorkServer{
		listCode: http.StatusForbidden,
		listBody: `{"_tag":"ForbiddenError","message":"Scheduled tasks are disabled; set experimental.schedules in config"}`,
		jobs:     `{"data":[]}`,
	})
	got, err := a.NativeWork(context.Background(), sid)
	if err != nil || len(got) != 0 {
		t.Fatalf("NativeWork = %#v, %v", got, err)
	}
}

func TestNativeWork_FailsClosed(t *testing.T) {
	cases := map[string]*nativeWorkServer{
		"routes missing": {listCode: http.StatusNotFound, listBody: `Not Found`, jobs: `{"data":[]}`},
		"unauthorized":   {listCode: http.StatusUnauthorized, listBody: `{"_tag":"UnauthorizedError"}`, jobs: `{"data":[]}`},
		"jobs rejected":  {listCode: http.StatusForbidden, listBody: `{"message":"Scheduled tasks are disabled"}`, jobCode: http.StatusUnauthorized},
		"server error":   {listCode: http.StatusInternalServerError, listBody: `boom`, jobs: `{"data":[]}`},
		"bad schedules":  {schedules: `{"items":[]}`, jobs: `{"data":[]}`},
		"jobs missing":   {schedules: `{"data":[]}`, jobCode: http.StatusNotFound},
		"bad jobs":       {schedules: `{"data":[]}`, jobs: `[]`},
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			sid := "ses_native_fail_" + strings.ReplaceAll(name, " ", "_")
			a := nativeWorkAdapter(t, sid, s)
			got, err := a.NativeWork(context.Background(), sid)
			if err == nil || got != nil {
				t.Fatalf("NativeWork = %#v, %v; want error and no list", got, err)
			}
		})
	}
}

func TestNativeWork_Unreachable(t *testing.T) {
	const sid, dir = "ses_native_down", "/tmp/proj-native-down"
	f := newV2Fake(t, true, nil)
	a := nativeQueueAdapter(t, sid, dir, f)
	f.server.Close()
	if got, err := a.NativeWork(context.Background(), sid); err == nil || got != nil {
		t.Fatalf("NativeWork = %#v, %v", got, err)
	}
	if err := a.StopNativeWork(context.Background(), sid, []string{"schedule:sch_x"}); err == nil {
		t.Fatal("StopNativeWork succeeded against a stopped server")
	}
}

func TestNativeWork_UnknownSession(t *testing.T) {
	a := nativeWorkAdapter(t, "ses_native_known", &nativeWorkServer{})
	if _, err := a.NativeWork(context.Background(), "missing"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if err := a.StopNativeWork(context.Background(), "missing", []string{"schedule:x"}); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestStopNativeWork_PausesSchedules(t *testing.T) {
	const sid = "ses_native_stop"
	s := &nativeWorkServer{jobs: `{"data":[]}`, pauseCode: map[string]int{"sch_gone": http.StatusNotFound}}
	a := nativeWorkAdapter(t, sid, s)
	if err := a.StopNativeWork(context.Background(), sid, []string{"schedule:sch_every", "schedule:sch_gone", "job:image_done"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"sch_every", "sch_gone"}; !reflect.DeepEqual(s.paused, want) {
		t.Fatalf("paused = %v, want %v", s.paused, want)
	}
}

func TestStopNativeWork_NoIDsIsNoop(t *testing.T) {
	a := nativeWorkAdapter(t, "ses_native_noop", &nativeWorkServer{})
	if err := a.StopNativeWork(context.Background(), "unknown-too", nil); err != nil {
		t.Fatal(err)
	}
}

func TestStopNativeWork_Failures(t *testing.T) {
	cases := map[string]struct {
		server *nativeWorkServer
		ids    []string
		want   string
	}{
		"running image job": {&nativeWorkServer{jobs: nativeWorkJobs}, []string{"job:image_1"}, "cannot cancel image jobs; wait for image_1"},
		"jobs unlistable":   {&nativeWorkServer{jobCode: http.StatusInternalServerError}, []string{"job:image_1"}, "listing OpenCode jobs"},
		"still active":      {&nativeWorkServer{pauseBody: `{"data":{"status":"active"}}`}, []string{"schedule:sch_a"}, "still active"},
		"bad pause reply":   {&nativeWorkServer{pauseBody: `nope`}, []string{"schedule:sch_a"}, "decoding paused"},
		"pause rejected":    {&nativeWorkServer{pauseCode: map[string]int{"sch_a": http.StatusForbidden}}, []string{"schedule:sch_a"}, "pausing OpenCode schedule sch_a"},
		"unknown id":        {&nativeWorkServer{}, []string{"timer:1"}, "unknown OpenCode native work"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sid := "ses_native_stopfail_" + strings.ReplaceAll(name, " ", "_")
			a := nativeWorkAdapter(t, sid, tc.server)
			err := a.StopNativeWork(context.Background(), sid, tc.ids)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestScheduleWhenFormats(t *testing.T) {
	next := int64(0)
	cases := []struct {
		s    nativeSchedule
		want string
	}{
		{nativeSchedule{TZ: "UTC"}, ""},
		{nativeSchedule{NextDueAt: &next}, "next 1970-01-01T00:00:00Z"},
	}
	cases[0].s.When.Type, cases[0].s.When.At = "at", "2026-12-20T09:00"
	cases[0].want = "once at 2026-12-20T09:00 (UTC)"
	for _, tc := range cases {
		if got := scheduleWhen(tc.s); got != tc.want {
			t.Errorf("scheduleWhen = %q, want %q", got, tc.want)
		}
	}
	if got := scheduleDescription(nativeSchedule{Name: "bare"}); got != "bare" {
		t.Errorf("description = %q", got)
	}
	if got := jobDescription(nativeJob{}); got != "image generation" {
		t.Errorf("job description = %q", got)
	}
	if got := jobWhen(nativeJob{}); got != "running" {
		t.Errorf("job when = %q", got)
	}
}

func TestSchedulesForbidden(t *testing.T) {
	cases := map[string]struct {
		err  error
		want bool
	}{
		"auth 403":     {fmt.Errorf("list: %w: upstream HTTP 403", ocapi.ErrAuthentication), true},
		"auth 401":     {fmt.Errorf("list: %w: upstream HTTP 401", ocapi.ErrAuthentication), false},
		"disabled 403": {fmt.Errorf("list: %w", &platforms.UpstreamError{Status: 403, Message: "Scheduled tasks are disabled; set experimental.schedules in config"}), true},
		"other 403":    {fmt.Errorf("list: %w", &platforms.UpstreamError{Status: 403, Message: "nope"}), false},
		"disabled 404": {fmt.Errorf("list: %w", &platforms.UpstreamError{Status: 404, Message: "Scheduled tasks are disabled"}), false},
		"plain error":  {errors.New("boom"), false},
		"no error":     {nil, false},
	}
	for name, tc := range cases {
		if got := schedulesForbidden(tc.err); got != tc.want {
			t.Errorf("%s: schedulesForbidden = %v, want %v", name, got, tc.want)
		}
	}
}
