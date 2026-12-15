package sessionhandoff

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

type Deps struct {
	Store  *state.DB
	Lookup func(platforms.ID) (platforms.Platform, bool)
	// Retained reads a local segment from stored history when its platform is
	// no longer registered.
	Retained func(ctx context.Context, platform, id string, limit, offset int) (*platforms.SessionDetail, error)
	Queued   func(context.Context, string, string) (bool, error)
	// Switched moves conversation-owned links to the active execution. A
	// failure is logged; the next switch retries with every binding.
	Switched func(ctx context.Context, root, platform string, bindings []string) error
	Create   func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error)
}

func (*Module) Name() string { return "sessionhandoff" }
func (m *Module) Routes(r module.Router) {
	r.Local("POST /api/session/{id}/switch-platform", m.switchPlatform)
}

// ErrRetired refuses work for an execution the conversation switched away from.
var ErrRetired = errors.New("platform changed; this execution no longer belongs to the conversation")

type contextKey struct{}

func WithSegment(ctx context.Context, a Segment) context.Context {
	return context.WithValue(ctx, contextKey{}, a)
}
func Current(ctx context.Context) Segment { a, _ := ctx.Value(contextKey{}).(Segment); return a }

func (m *Module) settled(ctx context.Context, route string, d *platforms.SessionDetail) (bool, error) {
	if d == nil || d.Session == nil {
		return false, nil
	}
	row := d.Session
	if row.Status == db.StatusBusy || row.PendingPermission || row.PendingQuestion || row.BackgroundTaskCount > 0 || row.BackgroundServiceCount > 0 {
		return false, nil
	}
	held, err := m.Queued(ctx, route, row.ID)
	return !held && err == nil, err
}

func (m *Module) switchPlatform(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Platform string `json:"platform"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	source := r.URL.Query().Get("platform")
	owner, _ := platforms.SplitPlatformID(source)
	targetOwner, _ := platforms.SplitPlatformID(req.Platform)
	if !identity.IsSessionID(id) || owner != targetOwner || m.Store == nil {
		http.Error(w, "Switching requires an Ocman session on the same machine", http.StatusBadRequest)
		return
	}
	from, ok := m.Lookup(platforms.ID(source))
	to, found := m.Lookup(platforms.ID(req.Platform))
	if !ok || !found || !to.Capabilities().Composer {
		http.Error(w, "Platform unavailable", http.StatusServiceUnavailable)
		return
	}
	a := Current(ctx)
	if a.Root == "" {
		a = Segment{Root: id, Binding: id, Platform: source}
	}
	reply := map[string]string{"id": a.Root, "platform": req.Platform}
	if req.Platform == source {
		httpx.WriteJSON(w, reply)
		return
	}
	const window = 100
	d, err := from.Session(ctx, id, window, 0)
	if err != nil {
		httpx.WritePlatformError(w, "reading conversation", err)
		return
	}
	ready, err := m.settled(ctx, source, d)
	if err != nil {
		http.Error(w, "Could not check the current queue. Retry the switch when connected.", http.StatusServiceUnavailable)
		return
	}
	if !ready || d.Session.ParentID != "" || d.Session.Directory == "" || d.TotalMessages < a.Start {
		http.Error(w, "Finish active work, resolve prompts and empty the queue before switching a root session", http.StatusConflict)
		return
	}
	count := d.TotalMessages
	history, err := m.closed(ctx, a.Root)
	if err != nil {
		httpx.ServerError(w, "reading session bindings", err)
		return
	}
	next := Segment{Platform: req.Platform}
	after := -1
	for _, prev := range history {
		if prev.Platform != req.Platform {
			continue
		}
		prior, err := to.Session(ctx, prev.Binding, 1, 0)
		if err != nil {
			httpx.WritePlatformError(w, "checking previous session", err)
			return
		}
		ready, err := m.settled(ctx, req.Platform, prior)
		if err != nil {
			http.Error(w, "Could not check the destination queue. Retry the switch when connected.", http.StatusServiceUnavailable)
			return
		}
		if !ready || prior.Session.Directory != d.Session.Directory || prior.TotalMessages != int(prev.End.Int64) {
			http.Error(w, "Previous platform session is busy or changed independently", http.StatusConflict)
			return
		}
		next.Binding = prev.Binding
		next.Start = prior.TotalMessages
		// Selecting a platform does not mean it received the handoff.
		for _, past := range history {
			if past.Binding == next.Binding && past.Confirmed {
				after = past.Seq
				break
			}
		}
		break
	}
	if err := m.Merge(ctx, a, d, window, 0, after); err != nil {
		httpx.WritePlatformError(w, "building conversation history", err)
		return
	}
	if d.HistoryRetryOffset != nil {
		httpx.WritePlatformError(w, "building conversation history", platforms.ErrHistoryUnavailable)
		return
	}
	next.Pending = prompt(d)
	if next.Binding == "" {
		created, err := m.Create(w, r, req.Platform, platforms.CreateSessionRequest{Directory: d.Session.Directory, Title: d.Session.Title, Creation: &platforms.CreationIdentity{Origin: "user", RequestKey: fmt.Sprintf("handoff:%s:%d:%s", a.Root, a.Seq+1, req.Platform)}})
		if err != nil {
			httpx.WritePlatformError(w, "starting destination", err)
			return
		}
		if created == nil {
			return
		}
		if !identity.IsSessionID(created.ID) || created.ID == a.Root {
			http.Error(w, "Invalid destination identity", http.StatusConflict)
			return
		}
		next.Binding = created.ID
	}
	if err := m.commit(ctx, a, next, count); err != nil {
		httpx.ServerError(w, "saving platform switch", err)
		return
	}
	if m.Switched != nil {
		bindings := []string{a.Root, a.Binding, next.Binding}
		for _, prev := range history {
			bindings = append(bindings, prev.Binding)
		}
		if err := m.Switched(context.WithoutCancel(ctx), a.Root, req.Platform, bindings); err != nil {
			log.WithError(err).WithField("session_id", a.Root).Error("moving conversation links after a platform switch")
		}
	}
	httpx.WriteJSON(w, reply)
}
