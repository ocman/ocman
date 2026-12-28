package server

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
)

func (s *Server) recordOpenCodeTurnFailure(ctx context.Context, platform string, raw []byte) {
	if f, ok := sessionfailure.Parse(raw); ok && f.EventID != "" && f.OccurredAt > 0 {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := s.recordTurnFailure(ctx, platform, f); err != nil {
			log.WithError(err).WithField("session_id", f.SessionID).Warn("could not record turn failure")
		}
	}
}

func (s *Server) recordTurnFailure(ctx context.Context, platform string, f sessionfailure.Failure) error {
	if s.stateDB == nil || isRemotePlatformID(platform) {
		return nil
	}
	added, err := s.stateDB.RecordTurnFailure(ctx, platform, f)
	if added && s.historyCommits != nil {
		// Invalidate the transcript on the owner, including its remote viewers.
		s.historyCommits.observe(statev2.Key{SessionID: f.SessionID}, f.OccurredAt)
	}
	return err
}

func (s *Server) injectTurnFailures(ctx context.Context, platform, id string, detail *platforms.SessionDetail) {
	failures, err := s.stateDB.TurnFailures(ctx, platform, id, oldestFailurePageMessage(detail))
	if err != nil {
		log.WithError(err).WithField("session_id", id).Warn("could not read turn failures")
		return
	}
	if len(failures) == 0 {
		return
	}
	for _, f := range failures {
		msg, part := convevents.TurnFailureEntries(f)
		if slices.ContainsFunc(detail.Messages, func(m db.Message) bool { return m.ID == msg.ID }) {
			continue
		}
		detail.Messages = append(detail.Messages, msg)
		detail.Parts = append(detail.Parts, part)
	}
	slices.SortStableFunc(detail.Messages, func(a, b db.Message) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
	slices.SortStableFunc(detail.Parts, func(a, b db.Part) int { return cmp.Compare(a.TimeCreated, b.TimeCreated) })
}

// sessionTurnFailures lists a local session's failures stored beside its transcript.
func (s *Server) sessionTurnFailures(ctx context.Context, platform, id string, after int64) ([]sessionfailure.Failure, error) {
	route := s.sessionRoute(platform, id)
	if s.stateDB == nil || isRemotePlatformID(route) {
		return nil, nil
	}
	return s.stateDB.TurnFailures(ctx, route, id, after)
}

func (s *Server) enrichTurnFailureHistory(ctx context.Context, route, id string, detail *platforms.SessionDetail) {
	if s.stateDB != nil && !isRemotePlatformID(route) {
		s.injectTurnFailures(ctx, route, id, detail)
	}
}

func oldestFailurePageMessage(detail *platforms.SessionDetail) (oldest int64) {
	for _, m := range detail.Messages {
		var data struct{ Role string }
		if json.Unmarshal(m.Data, &data) != nil || (data.Role != "user" && data.Role != "assistant") {
			continue
		}
		if oldest == 0 || m.TimeCreated < oldest {
			oldest = m.TimeCreated
		}
	}
	// Like approval notices, include subsequent failures so a notice between
	// two native history pages isn't lost. Stable IDs dedupe across pages.
	return oldest
}
