package sessionlifecycle

import (
	"context"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/srvtiming"
	log "github.com/sirupsen/logrus"
)

func (m *Module) deliverFirst(ctx context.Context, req startRequest, platform, sessionID string) error {
	promptPhase := srvtiming.Begin(ctx, "first_prompt")
	defer promptPhase.End()
	hostsvc.ReportProgress(ctx, hostsvc.StepPrompt, hostsvc.StepActive)
	if req.DraftID != "" && m.d.DB != nil && m.d.RecordDraftCreator != nil {
		if err := m.recordDraftCreator(ctx, platform, sessionID); err != nil {
			hostsvc.FinishStep(ctx, hostsvc.StepPrompt, err)
			return err
		}
	}
	var err error
	switch {
	case req.Command != nil:
		err = m.d.Sessions().ExecuteCommand(ctx, platform, platforms.ExecuteCommandRequest{SessionID: sessionID, Command: req.Command.Command, Arguments: req.Command.Arguments, Model: req.Send.Model, Agent: req.Send.Agent, Reasoning: req.Send.Reasoning})
	case req.Shell != nil:
		err = m.d.Sessions().RunShell(ctx, platform, platforms.RunShellRequest{SessionID: sessionID, Command: req.Shell.Command, Agent: req.Send.Agent})
	default:
		images := make([]platforms.ImageAttachment, 0, len(req.Send.Images))
		for _, img := range req.Send.Images {
			images = append(images, platforms.ImageAttachment{URL: img.URL, Mime: img.Mime})
		}
		err = m.d.SendNow(ctx, platform, platforms.SendMessageRequest{SessionID: sessionID, Message: req.Send.Message, Images: images, FirstPrompt: true,
			Model: req.Send.Model, Agent: req.Send.Agent, Reasoning: req.Send.Reasoning})
	}
	hostsvc.FinishStep(ctx, hostsvc.StepPrompt, err)
	return err
}

func (m *Module) recordDraftCreator(ctx context.Context, platform, sessionID string) error {
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	parent, err := (draftStore{m.d.DB}).parent(write, sessionID)
	if err == nil && parent.SessionID != "" {
		err = m.d.RecordDraftCreator(write, platform, sessionID, parent)
	}
	if err != nil {
		log.WithContext(ctx).WithFields(log.Fields{"session_id": sessionID, "platform": platform}).WithError(err).Error("recording session lineage")
		return errors.New("could not record session lineage; retry first delivery")
	}
	return nil
}
