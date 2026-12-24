package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/ocman/ocman/internal/analyticsdata"
	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/convstream"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/transcriptbrief"
)

const (
	asideWindow      = 200 // newest messages read for a side question
	asideOrigin      = 3   // oldest messages read for the original task
	asideMinBytes    = 32_000
	asideMaxBytes    = 128_000
	asideToolCalls   = 25 // newest tool calls quoted with input and output
	asideToolInput   = 400
	asideToolOutput  = 1_000
	asideMinToolText = 1
)

// asidesModule needs a state DB to keep side questions.
func (s *Server) asidesModule() *asides.Module {
	return s.asidesMod.get(func() *asides.Module {
		if s.stateDB == nil {
			return nil
		}
		return asides.NewModule(asides.Deps{
			Store:        s.stateDB,
			Lookup:       func(id platforms.ID) (platforms.Platform, bool) { return s.registry.Get(id) },
			Conversation: s.asideConversation,
			Snapshot:     s.asideSnapshot,
			Broadcast:    s.broadcastGlobalEvent,
		})
	})
}

// RemoteAsides runs a hub's side question operation on this machine's sessions.
func (s *Server) RemoteAsides(ctx context.Context, platform string, req asides.Request) (asides.Result, error) {
	m := s.asidesModule()
	if m == nil {
		return asides.Result{}, platforms.ErrUnsupported
	}
	return m.Do(ctx, platform, req)
}

func (s *Server) asideConversation(r *http.Request) asides.Conversation {
	id, platform := r.PathValue("id"), r.URL.Query().Get("platform")
	if _, key, ok := s.resolveSessionAdapter(r.Context(), platform, id); ok {
		platform = key
	}
	return asides.Conversation{Root: cmp.Or(sessionhandoff.Current(r.Context()).Root, id), Binding: id, Platform: platform}
}

// asideSnapshot quotes the conversation as the browser shows it right now:
// stored history across platform switches plus live output it lacks.
func (s *Server) asideSnapshot(ctx context.Context, c asides.Conversation) (asides.Snapshot, error) {
	adapter, ok := s.registry.Get(platforms.ID(c.Platform))
	if !ok {
		return asides.Snapshot{}, platforms.ErrPlatformUnreachable
	}
	// The activation the route resolved to, not whichever is active by now.
	segment := sessionhandoff.Current(ctx)
	page, err := s.composedConversation(ctx, adapter, segment, c.Binding, asideWindow, 0)
	if err != nil {
		return asides.Snapshot{}, err
	}
	detail := page.SessionDetail
	var notes []string
	items := asideItems(detail)
	if total := detail.TotalMessages; total > asideWindow {
		oldest := min(asideOrigin, total-asideWindow)
		origin, err := s.asideOrigin(ctx, adapter, segment, c.Binding, oldest, total-page.live)
		if err != nil {
			return asides.Snapshot{}, err
		}
		shown := map[string]bool{}
		for _, msg := range detail.Messages {
			shown[msg.ID] = true
		}
		origin.Messages = slices.DeleteFunc(origin.Messages, func(msg db.Message) bool { return shown[msg.ID] })
		items = append(asideItems(origin), items...)
		if omitted := total - asideWindow - oldest; omitted > 0 {
			notes = append(notes, fmt.Sprintf("Earlier history omitted: %d messages.", omitted))
		}
	}
	if current, err := s.handoffModule().Active(ctx, c.Binding); err != nil {
		return asides.Snapshot{}, err
	} else if current.Root != segment.Root || current.Seq != segment.Seq {
		return asides.Snapshot{}, &asides.Refusal{Status: http.StatusConflict, Message: "This conversation just switched platforms. Ask again."}
	}
	budget := min(max(adapter.Capabilities().Handoff.MaxHistoryBytes, asideMinBytes), asideMaxBytes)
	out := asides.Snapshot{History: transcriptbrief.Render(items, budget, notes, "", ""), Model: cmp.Or(page.model, detail.DefaultModel)}
	if detail.Session != nil {
		out.Directory = detail.Session.Directory
	}
	return out, nil
}

// asideOrigin reads the oldest n messages. Offsets count stored messages only;
// when a live one was stored since stored was counted, it looks again.
func (s *Server) asideOrigin(ctx context.Context, adapter platforms.Platform, segment sessionhandoff.Segment, id string, n, stored int) (*platforms.SessionDetail, error) {
	for retried := false; ; retried = true {
		page, err := s.composedConversation(ctx, adapter, segment, id, n, max(1, stored-n))
		if err != nil || retried || page.TotalMessages == stored {
			return page.SessionDetail, err
		}
		stored = page.TotalMessages
	}
}

type composedPage struct {
	*platforms.SessionDetail
	live  int    // messages in the total that are not stored yet
	model string // newest one this binding used, if the page shows one
}

// composedConversation reads one page the way GET /api/session/{id} does.
func (s *Server) composedConversation(ctx context.Context, adapter platforms.Platform, segment sessionhandoff.Segment, id string, limit, offset int) (composedPage, error) {
	read := s.convStreamModule().Hub().BeginRead(convstream.Key{Platform: string(adapter.ID()), SessionID: id})
	defer read.End()
	detail, err := adapter.Session(ctx, id, limit, offset)
	if err != nil {
		return composedPage{}, err
	}
	if detail == nil {
		return composedPage{}, platforms.ErrNotFound
	}
	stored := detail.TotalMessages
	read.Compose(detail, limit, offset)
	// Before merging: closed segments ran on other platforms.
	out := composedPage{SessionDetail: detail, live: detail.TotalMessages - stored, model: lastModel(detail.Messages)}
	if segment.Root != "" {
		if err := s.handoffModule().MergeComposed(ctx, segment, detail, limit, offset, stored); err != nil {
			return composedPage{}, err
		}
		if detail.HistoryRetryOffset != nil { // an earlier platform's part is missing for now
			return composedPage{}, &asides.Refusal{Status: http.StatusServiceUnavailable, Message: "Earlier messages of this conversation could not be read. Try again."}
		}
	}
	return out, nil
}

// lastModel is the model of the newest message that names one. A session's
// DefaultModel can come from another conversation in the same directory.
func lastModel(messages []db.Message) string {
	for _, message := range slices.Backward(messages) {
		var data analyticsdata.MessageData
		if json.Unmarshal(message.Data, &data) == nil {
			if provider, model := analyticsdata.ModelProvider(data); provider != "" && model != "" {
				return analyticsdata.ModelKey(provider, model)
			}
		}
	}
	return ""
}

// asideItems quotes text and shortened recent tool calls. Unlike a switch
// brief, a side question is often about what a command just printed.
func asideItems(d *platforms.SessionDetail) []transcriptbrief.Item {
	calls := 0
	count := func(transcriptbrief.Tool) string { calls++; return "" }
	transcriptbrief.Items(d, transcriptbrief.Options{Tool: count})
	return transcriptbrief.Items(d, transcriptbrief.Options{Text: sessionhandoff.RequestText, Tool: func(t transcriptbrief.Tool) string {
		calls--
		if calls >= asideToolCalls {
			return transcriptbrief.ToolStatus(t)
		}
		text := fmt.Sprintf("[Tool %s: %s]", cmp.Or(t.Name, "call"), cmp.Or(t.Status, "unknown"))
		detail := t.Detail()
		if detail.Input != "" {
			text += "\nInput: " + transcriptbrief.Shorten(detail.Input, asideToolInput)
		}
		if out := cmp.Or(detail.Error, detail.Output); out != "" {
			text += "\nResult: " + transcriptbrief.Shorten(out, asideToolOutput)
		}
		return text
	}})
}

// expandAsides quotes the side questions a user's message references. shared
// records them once the message is delivered.
func (s *Server) expandAsides(ctx context.Context, platform, root string, req platforms.SendMessageRequest) (message string, shared func(context.Context), err error) {
	if !referencesAsides(req) {
		return req.Message, func(context.Context) {}, nil
	}
	m := s.asidesModule()
	if m == nil {
		return "", nil, platforms.ErrUnsupported
	}
	if _, key, ok := s.resolveSessionAdapter(ctx, platform, req.SessionID); ok {
		platform = key
	}
	return m.Expand(ctx, asides.Conversation{Root: root, Binding: req.SessionID, Platform: platform}, req.Message)
}

func referencesAsides(req platforms.SendMessageRequest) bool {
	return req.ExpandAsides && asides.HasReference(req.Message)
}

func waitsForAside(err error) bool {
	var refusal *asides.Refusal
	return errors.As(err, &refusal) && refusal.Waiting
}

// deferWaitingAside keeps a queued message until the side question it shares is
// answered. Other refusals count as failed sends, which the queue shows.
func deferWaitingAside(err error) error {
	if waitsForAside(err) {
		return queuesvc.ErrDeferred
	}
	return err
}
