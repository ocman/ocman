// Package queuemod owns follow-up delivery and model quota coordination.
package queuemod

import (
	"context"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/worker"
)

type Sessions interface {
	SendMessage(context.Context, string, platforms.SendMessageRequest) error
	Fallthrough(context.Context, string, string) (string, time.Time, bool)
	Abort(context.Context, string, platforms.AbortRequest) error
	RecordCooldown(context.Context, string, time.Duration)
}

type Store interface {
	queuesvc.Store
	GetSetting(context.Context, string) (string, bool, error)
	SetSetting(context.Context, string, string) error
	GetProjectSettings(context.Context, string) (state.ProjectSettings, error)
}

type Deps struct {
	Store       Store
	Sessions    func() Sessions
	Adapter     func(context.Context, string, string) (platforms.Platform, bool)
	SendNow     func(context.Context, string, platforms.SendMessageRequest) error
	PrepareSend func(context.Context, string, platforms.SendMessageRequest) (func(context.Context) error, error)
	// HoldHere reports a message only ocman can complete when it is sent, so a
	// platform's own queue must not take it early.
	HoldHere func(platforms.SendMessageRequest) bool
	// Recover restarts a session's stopped runtime on its owner and reports
	// whether it is reachable again.
	Recover        func(ctx context.Context, platformID, sessionID string) bool
	Broadcast      func(string, []byte)
	SessionChanged func(platformID, sessionID string)
	// FlushScope picks the platform scope whose held messages an idle edge
	// drains; nil means the edge's own. Cooldowns and continuations always
	// belong to the edge's platform.
	FlushScope func(ctx context.Context, platformID, sessionID string) string
}

type Module struct {
	d                                   Deps
	projectModels                       projectModelCache
	queue                               *queuesvc.Service
	workerOnce                          sync.Once
	worker                              *worker.Worker[queueFlush]
	retryNext, fallAborted, fallNotices sync.Map
	mu                                  sync.Mutex
	ctx                                 context.Context
	stopped                             bool
	idleHandlers                        sync.WaitGroup
	continuationMu                      sync.Mutex
	continuations                       map[string]continuation
}

func NewModule(d Deps) *Module {
	m := &Module{d: d, ctx: context.Background()}
	m.queue = queuesvc.New(d.Store, m, m, m.BroadcastQueueUpdated)
	return m
}

func (m *Module) Name() string               { return "queue" }
func (m *Module) Service() *queuesvc.Service { return m.queue }

func (m *Module) Routes(r module.Router) {
	r.Handle("GET /api/session/{id}/queue", m.List)
	r.Handle("DELETE /api/session/{id}/queue/{qmid}", m.Delete)
	r.Handle("POST /api/session/{id}/queue/{qmid}/move", m.Move)
	m.Settings().Mount(r.Setting, "/api/settings/model-fallthrough")
}

func (m *Module) Start(ctx context.Context) error {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	return nil
}

// Run joins all admitted idle work before returning to the database owner.
func (m *Module) Run(ctx context.Context) {
	m.runQueueSweep(ctx)
	m.mu.Lock()
	m.stopped = true
	m.mu.Unlock()
	m.idleHandlers.Wait()
	m.mu.Lock()
	w := m.worker
	m.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (m *Module) Drain(ctx context.Context) error {
	m.mu.Lock()
	w := m.worker
	m.mu.Unlock()
	if w == nil {
		return nil
	}
	return w.Drain(ctx)
}
