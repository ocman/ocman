package autoapprove

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/opencode/provider"
	log "github.com/sirupsen/logrus"
)

// streamOnce consumes one upstream connection until EOF or cancellation.
func (w *autoApproveWatcher) streamOnce(ctx context.Context, port string) error {
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	// Discovery leaves a listed port's stream alone, so a stream that
	// stops producing bytes (heartbeats included) without closing must end
	// here, or the reconnect that reseeds status and prompts never runs.
	// Armed before Do, so it also bounds the wait for headers.
	idle := platforms.NewIdleWatchdog(w.idleTimeout, cancelStream)
	defer idle.Stop()
	body, err := opencode.OpenGlobalEvents(streamCtx, w.httpClient, port)
	if err != nil {
		if idle.Expired() {
			return fmt.Errorf("connect /global/event: %w", platforms.ErrSSEIdleTimeout)
		}
		return fmt.Errorf("connect /global/event: %w", err)
	}
	defer body.Close()

	adapter := w.adapter()
	ocAdapter := platforms.OpenCodeObserver(adapter)
	portGeneration := uint64(0)
	statusGeneration := uint64(0)
	firstReconciliationFinished := make(chan struct{})
	if ocAdapter != nil {
		portGeneration = ocAdapter.PromptPortGeneration(port)
		// Seed upstream turn state before processing live events.
		statusGeneration = ocAdapter.StatusPortGeneration(port)
		directories := w.directoriesForPort(port)
		// The seed does not read the stream (one bounded read per
		// directory), so it must not count as stream silence.
		idle.Stop()
		if !ocAdapter.SeedSessionStatusFromInstance(streamCtx, port, statusGeneration, directories) {
			log.WithField("port", port).Debug("autoapprove-watcher: /session/status snapshot unavailable, turn state stays unobserved")
		}
		idle.Touch()
		onPermission := func(prompt platforms.LivePrompt) {
			w.svc.ObservePermissionPrompt(w.platformID(), "", prompt)
			if w.onPermission == nil {
				return
			}
			sessionID, _ := prompt["sessionID"].(string)
			permissionID, _ := prompt["id"].(string)
			permission, _ := prompt["permission"].(string)
			metadata, _ := prompt["metadata"].(map[string]any)
			patterns := prompt.StringsField("patterns")
			if sessionID != "" && permissionID != "" {
				w.onPermission(w.platformID(), adapter, sessionID, permissionID, permission, patterns, metadata)
				if w.svc != nil && w.engine().BroadcastSessionChanged != nil {
					w.engine().BroadcastSessionChanged(sessionID)
				}
			}
		}
		first := ocAdapter.StartPromptReconciliation(ctx, port, directories, onPermission)
		go func() {
			ok := <-first
			close(firstReconciliationFinished)
			for !ok {
				select {
				case <-streamCtx.Done():
					return
				case <-time.After(w.reconnectDelay):
				}
				ok = <-ocAdapter.StartPromptReconciliation(streamCtx, port, directories, onPermission)
			}
		}()
	} else {
		close(firstReconciliationFinished)
	}

	commitParts := make(chan terminalPart, 32)
	commitDone := make(chan struct{})
	go func() {
		defer close(commitDone)
		for part := range commitParts {
			w.recordTerminalPart(streamCtx, part)
		}
	}()

	// OpenCode emits session.status idle followed by session.idle. Keep the
	// idle notification, but consume the already-broadcast status just once.
	idleStatusBroadcast := make(map[string]bool)
	tee := &Tee{
		W: io.Discard,
		OnTurnFailure: func(raw []byte) {
			if w.svc != nil && w.engine().RecordTurnFailure != nil {
				w.engine().RecordTurnFailure(streamCtx, string(w.platformID()), raw)
			}
		},
		OnPermission: func(sessionID, permissionID, permission string, patterns []string, metadata map[string]any) {
			if w.onPermission != nil {
				w.onPermission(w.platformID(), adapter, sessionID, permissionID, permission, patterns, metadata)
			}
		},
		OnPermissionReplied: func(sessionID, permissionID, reply string) {
			if w.onPermissionReplied != nil {
				w.onPermissionReplied(sessionID, permissionID, reply)
			}
		},
		OnPromptAsked: func(directory, kind string, prompt platforms.LivePrompt) {
			if kind == "permission" {
				w.svc.ObservePermissionPrompt(w.platformID(), "", prompt)
			}
			if kind == "question" {
				// A question is never auto-answered, so asking it already
				// settles that the user has to.
				w.svc.ObserveQuestionPrompt(w.platformID(), prompt)
			}
			if ocAdapter != nil {
				ocAdapter.ObservePromptAskedFromPort(port, portGeneration, directory, kind, prompt)
			}
			sessionID, _ := prompt["sessionID"].(string)
			if sessionID != "" && w.svc != nil && w.engine().BroadcastSessionChanged != nil {
				w.engine().BroadcastSessionChanged(sessionID)
			}
			if requestID, _ := prompt["id"].(string); kind == "permission" && w.svc != nil {
				w.svc.SurfacePermissionNotification(sessionID, requestID)
			}
		},
		OnPromptResolved: func(directory, kind, sessionID, requestID string) {
			if ocAdapter != nil {
				ocAdapter.ObservePromptResolved(directory, kind, sessionID, requestID)
			}
			if sessionID != "" && w.svc != nil && w.engine().BroadcastSessionChanged != nil {
				w.engine().BroadcastSessionChanged(sessionID)
			}
		},
		OnQuestionResolved: func(sessionID, requestID, reason string) {
			if w.svc != nil {
				w.svc.broadcastQuestionResolved(w.platformID(), sessionID, requestID, reason)
			}
		},
		OnSessionStatus: func(sessionID string, status SessionStatus) {
			statusType := status.Type
			w.markSessionDirtyIfKnown(sessionID)
			if statusType == "retry" && w.svc != nil && w.engine().SessionRetry != nil {
				w.engine().SessionRetry(sessionID, status)
			}
			if statusType == "idle" {
				idleStatusBroadcast[sessionID] = true
			} else {
				delete(idleStatusBroadcast, sessionID)
			}
			if ocAdapter == nil {
				return
			}
			var notice *db.SessionNotice
			if statusType == "retry" {
				notice = opencode.RetryNotice(status.Message, status.Next, status.Attempt)
			}
			if ocAdapter.ObserveSessionStatus(port, statusGeneration, sessionID, statusType, notice) {
				w.broadcastSessionStatus(ocAdapter, port, sessionID, statusType)
			}
		},
		OnSessionIdle: func(sessionID string) {
			w.markSessionDirtyIfKnown(sessionID)
			if ocAdapter != nil && !idleStatusBroadcast[sessionID] {
				ocAdapter.ObserveSessionStatus(port, statusGeneration, sessionID, "idle")
				w.broadcastSessionStatus(ocAdapter, port, sessionID, "idle")
			}
			delete(idleStatusBroadcast, sessionID)
			if w.svc != nil && w.engine().BroadcastSessionIdle != nil {
				w.engine().BroadcastSessionIdle(string(w.platformID()), sessionID)
			}
		},
		OnSessionChanged: func(sessionID string) {
			w.handleSessionChanged(streamCtx, sessionID)
		},
		OnSessionTitle: func(sessionID, title string) {
			w.handleSessionTitle(streamCtx, sessionID, title)
		},
		OnSessionDataChanged: w.handleSessionDataChanged,
		OnUserPrompt: func(sessionID string, at int64) {
			if w.svc != nil {
				payload, _ := json.Marshal(map[string]any{"sessionID": sessionID, "platform": w.platformID(),
					"patch": map[string]any{"lastUserPromptAt": at}})
				w.svc.broadcastGlobalEvent("ocman.session.changed", payload)
			}
		},
		OnGitCommand: func(sessionID, action string) {
			if w.svc != nil && w.engine().BroadcastGitCommand != nil {
				w.engine().BroadcastGitCommand(sessionID, action)
			}
		},
		OnQueueChanged: func(sessionID string) {
			if w.svc != nil && w.engine().BroadcastQueueChanged != nil {
				w.engine().BroadcastQueueChanged(string(w.platformID()), sessionID)
			}
		},
		OnTerminalPart: func(part terminalPart) {
			select {
			case commitParts <- part:
			case <-streamCtx.Done():
			default:
				log.WithField("session_id", part.SessionID).Warn("session commit capture queue full; dropping live observation")
			}
		},
	}
	var eventWriter io.Writer = tee
	if projector, ok := adapter.(platforms.SessionEventProjector); ok {
		eventWriter = projector.SessionEventWriter(streamCtx, tee)
	}
	_, err = io.Copy(eventWriter, idle.Reader(body))
	close(commitParts)
	<-commitDone
	<-firstReconciliationFinished
	if idle.Expired() && ctx.Err() == nil {
		return fmt.Errorf("read /global/event: %w", platforms.ErrSSEIdleTimeout)
	}
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("read /global/event: %w", err)
	}
	return nil
}
