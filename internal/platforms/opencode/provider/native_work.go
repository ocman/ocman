package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

var _ platforms.NativeWorkController = (*Adapter)(nil)

// OpenCode v2 runs two kinds of session work Ocman does not otherwise see:
// schedules (`/api/experimental/schedule`), which wake the session with a
// prompt, and image jobs (`/api/experimental/job`), which notify the session
// when they finish. Shell jobs are Ocman background tasks and subagent jobs
// are child sessions, so both are left out here.
const (
	nativeSchedulePrefix = "schedule:"
	nativeJobPrefix      = "job:"
	schedulesPath        = "/api/experimental/schedule"
	jobsPath             = "/api/experimental/job"
)

// schedulesDisabled is OpenCode's 403 message when the session's config lacks
// experimental.schedules. Its scheduler then fires nothing, so the session has
// no running schedules even though they cannot be listed.
const schedulesDisabled = "Scheduled tasks are disabled"

// schedulesForbidden reports the schedule routes' only declared 403, the
// disabled gate. OpenCode answers bad credentials with 401, but ocapi's
// transport reports both as ErrAuthentication without the body, so the 403
// status is matched there. Callers list jobs first with the same credentials,
// which rules out a credential failure.
func schedulesForbidden(err error) bool {
	if errors.Is(err, ocapi.ErrAuthentication) {
		return strings.HasSuffix(err.Error(), fmt.Sprintf("upstream HTTP %d", http.StatusForbidden))
	}
	return upstreamStatus(err) == http.StatusForbidden && strings.Contains(err.Error(), schedulesDisabled)
}

type nativeSchedule struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	TZ     string `json:"tz"`
	When   struct {
		Type  string `json:"type"`
		In    string `json:"in"`
		At    string `json:"at"`
		Every string `json:"every"`
		Cron  string `json:"cron"`
	} `json:"when"`
	Action struct {
		Type   string `json:"type"`
		Prompt string `json:"prompt"`
	} `json:"action"`
	NextDueAt *int64 `json:"nextDueAt"`
}

type nativeJob struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Path   string `json:"path"`
	Model  string `json:"model"`
	Time   struct {
		Started int64 `json:"started"`
	} `json:"time"`
}

// NativeWork lists the session's active schedules and running image jobs.
// Any failure, including an OpenCode without these routes, is an error.
func (a *Adapter) NativeWork(ctx context.Context, sessionID string) ([]platforms.NativeWork, error) {
	port, _, err := a.resolvePortCtx(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	// Jobs first: their route is ungated, so success proves the credentials.
	jobs, err := a.runningImageJobs(ctx, port, sessionID)
	if err != nil {
		return nil, err
	}
	schedules, err := a.nativeSchedules(ctx, port, sessionID)
	if err != nil {
		return nil, err
	}
	out := []platforms.NativeWork{}
	for _, s := range schedules {
		if s.Status != "active" {
			continue
		}
		out = append(out, platforms.NativeWork{
			ID: nativeSchedulePrefix + s.ID, Kind: "schedule", Description: scheduleDescription(s), When: scheduleWhen(s),
		})
	}
	for _, j := range jobs {
		out = append(out, platforms.NativeWork{
			ID: nativeJobPrefix + j.ID, Kind: "job", Description: jobDescription(j), When: jobWhen(j),
		})
	}
	return out, nil
}

// StopNativeWork pauses schedules, which keeps them for a later resume, and
// confirms image jobs have ended: OpenCode has no route to cancel them.
func (a *Adapter) StopNativeWork(ctx context.Context, sessionID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	port, _, err := a.resolvePortCtx(ctx, sessionID)
	if err != nil {
		return err
	}
	var jobIDs []string
	var errs []error
	for _, id := range ids {
		switch {
		case strings.HasPrefix(id, nativeSchedulePrefix):
			errs = append(errs, a.pauseSchedule(ctx, port, strings.TrimPrefix(id, nativeSchedulePrefix)))
		case strings.HasPrefix(id, nativeJobPrefix):
			jobIDs = append(jobIDs, strings.TrimPrefix(id, nativeJobPrefix))
		default:
			errs = append(errs, fmt.Errorf("unknown OpenCode native work %q", id))
		}
	}
	if len(jobIDs) > 0 {
		errs = append(errs, a.confirmJobsEnded(ctx, port, sessionID, jobIDs))
	}
	return errors.Join(errs...)
}

func (a *Adapter) nativeSchedules(ctx context.Context, port, sessionID string) ([]nativeSchedule, error) {
	body, err := a.requestJSON(ctx, http.MethodGet, port, schedulesPath+"?"+url.Values{"sessionID": {sessionID}}.Encode(), nil)
	if schedulesForbidden(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("listing OpenCode schedules: %w", err)
	}
	var resp struct {
		Data *[]nativeSchedule `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Data == nil {
		return nil, fmt.Errorf("decoding OpenCode schedules: unexpected response %.200q", body)
	}
	return *resp.Data, nil
}

func (a *Adapter) runningImageJobs(ctx context.Context, port, sessionID string) ([]nativeJob, error) {
	q := url.Values{"sessionID": {sessionID}, "kind": {"image"}, "status": {"running"}}
	body, err := a.requestJSON(ctx, http.MethodGet, port, jobsPath+"?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("listing OpenCode jobs: %w", err)
	}
	var resp struct {
		Data *[]nativeJob `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Data == nil {
		return nil, fmt.Errorf("decoding OpenCode jobs: unexpected response %.200q", body)
	}
	// Filter again in case a server ignores the query filters.
	out := []nativeJob{}
	for _, j := range *resp.Data {
		if j.Kind == "image" && j.Status == "running" {
			out = append(out, j)
		}
	}
	return out, nil
}

// pauseSchedule succeeds once the schedule is no longer active. A deleted
// schedule (404) no longer fires either.
func (a *Adapter) pauseSchedule(ctx context.Context, port, id string) error {
	body, err := a.requestJSON(ctx, http.MethodPost, port, schedulesPath+"/"+url.PathEscape(id)+"/pause", nil)
	if isUpstreamNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("pausing OpenCode schedule %s: %w", id, err)
	}
	var resp struct {
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("decoding paused OpenCode schedule %s: %w", id, err)
	}
	if resp.Data.Status == "" || resp.Data.Status == "active" {
		return fmt.Errorf("OpenCode schedule %s is still active after pausing", id)
	}
	return nil
}

func (a *Adapter) confirmJobsEnded(ctx context.Context, port, sessionID string, ids []string) error {
	running, err := a.runningImageJobs(ctx, port, sessionID)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var still []string
	for _, j := range running {
		if want[j.ID] {
			still = append(still, j.ID)
		}
	}
	if len(still) > 0 {
		return fmt.Errorf("OpenCode cannot cancel image jobs; wait for %s to finish", strings.Join(still, ", "))
	}
	return nil
}

func upstreamStatus(err error) int {
	var upstream *platforms.UpstreamError
	if errors.As(err, &upstream) {
		return upstream.Status
	}
	return 0
}

func scheduleDescription(s nativeSchedule) string {
	name := s.Name
	if name == "" {
		name = s.ID
	}
	if s.Action.Prompt == "" {
		return name
	}
	return fmt.Sprintf("%s: prompts %q", name, s.Action.Prompt)
}

func scheduleWhen(s nativeSchedule) string {
	var cadence string
	switch s.When.Type {
	case "in":
		cadence = "once, " + s.When.In + " after creation"
	case "at":
		cadence = "once at " + s.When.At
	case "every":
		cadence = "every " + s.When.Every
	case "cron":
		cadence = "cron " + s.When.Cron
	}
	if cadence != "" && s.TZ != "" && s.When.Type != "in" {
		cadence += " (" + s.TZ + ")"
	}
	if s.NextDueAt == nil {
		return cadence
	}
	next := "next " + time.UnixMilli(*s.NextDueAt).UTC().Format(time.RFC3339)
	if cadence == "" {
		return next
	}
	return cadence + "; " + next
}

func jobDescription(j nativeJob) string {
	subject := j.Title
	if subject == "" {
		subject = j.Path
	}
	desc := "image generation"
	if subject != "" {
		desc += fmt.Sprintf(" %q", subject)
	}
	if j.Model != "" {
		desc += " with " + j.Model
	}
	if j.Path != "" && j.Path != subject {
		desc += ", saving to " + j.Path
	}
	return desc
}

func jobWhen(j nativeJob) string {
	if j.Time.Started <= 0 {
		return "running"
	}
	return "running since " + time.UnixMilli(j.Time.Started).UTC().Format(time.RFC3339)
}
