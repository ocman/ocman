package acpbackend

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

type binding struct {
	Directory string `json:"directory"`
	Created   int64  `json:"created"`
	Model     string `json:"model,omitempty"`
}

func bindingDirectory(stateDir, nativeRoot string) (string, error) {
	if !filepath.IsAbs(stateDir) || !filepath.IsAbs(nativeRoot) {
		return "", errors.New("binding paths must be absolute")
	}
	root, err := filepath.EvalSymlinks(nativeRoot)
	if err != nil {
		return "", err
	}
	return filepath.Join(stateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(root)))), nil
}

// ManagedSession reports whether Ocman allocated id in this native root, or
// continued it after it was started elsewhere. It doesn't prove exclusivity against standalone native clients.
func ManagedSession(stateDir, nativeRoot, id string) (bool, error) {
	if !ValidID(id) {
		return false, nil
	}
	dir, err := bindingDirectory(stateDir, nativeRoot)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = readBinding(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// ManagedSessions lists the sessions ManagedSession accepts, with or without a saved conversation or a running supervisor.
func ManagedSessions(platformID, stateDir, nativeRoot string) ([]db.Session, error) {
	dir, err := bindingDirectory(stateDir, nativeRoot)
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []db.Session
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !ValidID(id) {
			continue
		}
		info, err := readBinding(dir, id)
		if err != nil {
			return nil, err
		}
		rows = append(rows, db.Session{ID: id, Platform: platformID, Directory: info.Directory, Status: db.StatusDone,
			TimeCreated: info.Created, TimeUpdated: info.Created})
	}
	return rows, nil
}

func readBinding(dir, id string) (binding, error) {
	file := filepath.Join(dir, id+".json")
	info, err := os.Lstat(file)
	if err != nil {
		return binding{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return binding{}, errors.New("invalid session binding file")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return binding{}, err
	}
	var result binding
	if json.Unmarshal(data, &result) != nil || !filepath.IsAbs(result.Directory) || result.Created <= 0 {
		return binding{}, fmt.Errorf("invalid binding for session %s", id)
	}
	return result, nil
}

func (b *backend) restore() error {
	files, err := os.ReadDir(b.bindings)
	if err != nil {
		return err
	}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !ValidID(id) {
			continue
		}
		info, err := readBinding(b.bindings, id)
		if err != nil {
			return err
		}
		b.sessions[id] = &session{id: id, dir: info.Directory, defaultModel: info.Model, created: info.Created, updated: info.Created, status: db.StatusDone}
	}
	return nil
}

func (b *backend) bind(s *session) error {
	data, err := json.Marshal(binding{Directory: s.dir, Created: s.created, Model: s.defaultModel})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(b.bindings, ".binding-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	var syncErr error
	if writeErr == nil {
		syncErr = f.Sync()
	}
	if err := errors.Join(writeErr, syncErr, f.Close()); err != nil {
		return err
	}
	// Link without replacing an earlier native ID's ownership record.
	if err := os.Link(f.Name(), filepath.Join(b.bindings, s.id+".json")); err != nil {
		return err
	}
	return syncDirectory(b.bindings)
}

// syncDirectory is a variable so a test can fail it, also as root.
var syncDirectory = func(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (b *backend) create(ctx context.Context, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	dir := req.Directory
	if dir == "" {
		dir = b.opts.Dir
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.Join(platforms.ErrCreationRejected, badRequest("workspace must be absolute"))
	}
	var defaultModel string
	if req.Creation != nil {
		model, err := b.opts.Agent.Catalog.ResolveModel(ctx, b.opts.CLI, acpexec.NormalizeModel(req.Creation.Model), req.Creation.Reasoning)
		if err != nil {
			return nil, errors.Join(platforms.ErrCreationRejected, err)
		}
		defaultModel = model
	}
	nowMs := time.Now().UnixMilli()
	s := &session{dir: filepath.Clean(dir), defaultModel: defaultModel, created: nowMs, updated: nowMs, status: db.StatusDone, fresh: true}
	client, err := b.launch(ctx, s)
	if err != nil {
		return nil, errors.Join(platforms.ErrCreationRejected, err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = client.Close()
		}
	}()
	response, err := client.CreateSession(ctx, s.dir, req.Creation)
	if signIn := b.signInError(err); signIn != nil {
		return nil, errors.Join(platforms.ErrCreationRejected, signIn)
	}
	if err != nil {
		return nil, b.busyError(err)
	}
	id := string(response.SessionId)
	if !ValidID(id) {
		return nil, fmt.Errorf("invalid native conversation ID returned by %s", b.opts.Agent.Name)
	}
	now := time.Now()
	s.client, s.used, s.freshUntil = client, now, now.Add(30*time.Second)
	b.mu.Lock()
	s.id, s.replay.open = id, true
	s.replay.unsaved = b.opts.Agent.Replay != nil && b.opts.Agent.Replay.Unsaved
	b.mu.Unlock()
	if err := b.bind(s); err != nil {
		return nil, fmt.Errorf("recording %s session %s: %w", b.opts.Agent.Name, id, err)
	}
	b.closeReplay(s, client) // its first turn loads it, unless it is unsaved
	b.mu.Lock()
	b.sessions[id] = s
	b.mu.Unlock()
	keep = true
	b.scheduleReap(time.Now(), s)
	return &platforms.CreateSessionResponse{ID: id}, nil
}

func (b *backend) ensureClient(ctx context.Context, s *session) (*acpexec.Client, error) {
	if c := s.client; c != nil {
		select {
		case <-c.Done():
			b.mu.Lock()
			if s.client == c {
				s.client = nil
				s.activeModel = ""
			}
			b.mu.Unlock()
			_ = c.Close()
		default:
			b.mu.Lock()
			s.used = time.Now()
			b.mu.Unlock()
			return c, nil
		}
	}
	c, err := b.launch(ctx, s)
	if err != nil {
		return nil, err
	}
	if b.opts.Agent.Replay == nil {
		_, err = c.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: acp.SessionId(s.id), Cwd: s.dir})
	} // otherwise openReplay loads the session
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("resuming %s session: %w", b.opts.Agent.Name, err)
	}
	b.mu.Lock()
	s.client, s.activeModel, s.used = c, "", time.Now()
	s.replay.open, s.replay.unsaved = false, false
	b.mu.Unlock()
	b.scheduleReap(time.Now(), s)
	return c, nil
}

func badRequest(message string) error {
	return providersupervisor.WithStatus(http.StatusBadRequest, errors.New(message))
}

func (b *backend) get(id string) *session {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[id]
}

func (b *backend) serve(w http.ResponseWriter, r *http.Request) {
	var replies providersupervisor.Replies
	if !b.enter() {
		replies.Reply(w, nil, platforms.ErrBusy)
		return
	}
	defer b.work.Done()
	ctx, cancel := context.WithTimeout(r.Context(), controlTimeout)
	stop := context.AfterFunc(b.ctx, cancel)
	defer stop()
	defer cancel()
	v, err := b.route(ctx, r)
	replies.Reply(w, v, err)
}

func (b *backend) route(ctx context.Context, r *http.Request) (any, error) {
	switch r.Method + " " + r.URL.Path {
	case "GET /sessions":
		if r.URL.Query().Get("runtime") == "1" || r.URL.Query().Get("live") == "1" {
			return b.inventory(r.URL.Query().Get("directory")), nil
		}
	case "GET /catalog":
		return b.opts.Agent.Catalog.DirectoryCatalog(ctx, b.opts.CLI)
	case "GET /account":
		return b.account(ctx)
	case "GET /permissions", "GET /questions":
		return b.pending(r.URL.Query().Get("sessionID"), r.URL.Path == "/questions"), nil
	case "POST /sessions":
		var req platforms.CreateSessionRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return nil, errors.Join(platforms.ErrCreationRejected, err)
		}
		return b.create(ctx, req)
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 3 {
		return nil, platforms.ErrUnsupported
	}
	if r.Method == http.MethodPost && (parts[0] == "permissions" || parts[0] == "questions") {
		return nil, b.replyInteraction(r, parts[0], parts[1], parts[2])
	}
	if parts[0] != "sessions" {
		return nil, platforms.ErrUnsupported
	}
	if r.Method == http.MethodPost && parts[2] == "claim" {
		var req providerprotocol.ClaimRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return nil, err
		}
		return nil, b.claim(ctx, parts[1], req)
	}
	s := b.get(parts[1])
	if s == nil {
		return nil, platforms.ErrNotFound
	}
	switch r.Method + " " + parts[2] {
	case "GET lifecycle":
		return b.lifecycle(s), nil
	case "POST send":
		var req platforms.SendMessageRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return nil, err
		}
		return nil, b.send(ctx, s, req)
	case "POST abort":
		var req platforms.AbortRequest
		if err := providersupervisor.Decode(r, &req); err != nil {
			return nil, err
		}
		if req.TaskID != "" {
			return nil, platforms.ErrUnsupported
		}
		return nil, b.abort(ctx, s)
	case "POST history-confirmed":
		var req providerprotocol.HistoryConfirmation
		if err := providersupervisor.Decode(r, &req); err != nil {
			return nil, err
		}
		if err := b.confirmHistory(ctx, s, req); err != nil {
			return nil, err
		}
		b.completeAck(ctx, s)
		return nil, nil
	}
	return nil, platforms.ErrUnsupported
}

func (b *backend) inventory(directory string) []db.Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	rows := []db.Session{}
	for _, s := range b.sessions {
		if directory == "" || s.dir == directory {
			updated := s.updated
			if updated < s.created {
				updated = s.created
			}
			rows = append(rows, db.Session{ID: s.id, Directory: s.dir, Status: s.status, Platform: b.opts.Agent.ID,
				TimeCreated: s.created, TimeUpdated: updated})
		}
	}
	return rows
}

func (b *backend) lifecycle(s *session) platforms.SessionLifecycle {
	b.mu.Lock()
	defer b.mu.Unlock()
	return s.lifecycle()
}

// Each resident session holds an agent child. Idle children stop after
// clientIdleTimeout, or least recently used first beyond maxResidentClients.
// A stopped session keeps its binding and resumes on its next send.
const (
	clientIdleTimeout  = 10 * time.Minute
	maxResidentClients = 8
	// unsavedKeep is how long an unsaved session without a prompt keeps its
	// child, because stopping that loses the session. Beyond maxResidentClients
	// the oldest are lost earlier, after every other idle child.
	unsavedKeep = 12 * time.Hour
)

func (b *backend) scheduleReap(now time.Time, exclude *session) {
	if !b.enter() {
		return
	}
	go func() {
		defer b.work.Done()
		b.reapClients(now, exclude)
	}()
}

func (b *backend) reapClients(now time.Time, exclude ...*session) {
	// Passes that overlap would each stop a child for the same excess, and an
	// unsaved session is lost with its child.
	b.reaping.Lock()
	defer b.reaping.Unlock()
	var protected *session
	if len(exclude) > 0 {
		protected = exclude[0]
	}
	b.mu.Lock()
	resident := 0
	var idle, unsaved []*session
	for _, s := range b.sessions {
		if s.client == nil {
			continue
		}
		resident++
		switch {
		case b.busyLocked(s) || s == protected || time.Now().Before(s.freshUntil):
			if now.After(s.used) {
				s.used = now
			}
		case s.replay.unsaved && now.Before(time.UnixMilli(s.created).Add(unsavedKeep)):
			unsaved = append(unsaved, s)
		default:
			idle = append(idle, s)
		}
	}
	leastRecent := func(x, y *session) int { return x.used.Compare(y.used) }
	slices.SortFunc(idle, leastRecent)
	slices.SortFunc(unsaved, leastRecent)
	b.mu.Unlock()
	excess := resident - maxResidentClients
	for _, s := range idle {
		if excess <= 0 && now.Sub(b.lastUsed(s)) < clientIdleTimeout {
			continue
		}
		if b.stopIdle(s) {
			excess--
		}
	}
	for _, s := range unsaved {
		if excess > 0 && b.stopIdle(s) {
			excess--
		}
	}
}

// busyLocked reports whether s has a turn or an unresolved prompt.
func (b *backend) busyLocked(s *session) bool {
	return s.turn != nil || b.prompts.HasSession(s.id)
}

func (b *backend) lastUsed(s *session) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return s.used
}

// tryLockOp atomically acquires s.op and records whether the owner is an idle
// reaper, so concurrent sends always see a coherent reaper classification.
func (b *backend) tryLockOp(s *session, reaping bool) (bool, chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.opHeld {
		return false, s.opReaping
	}
	if !s.op.TryLock() {
		return false, nil
	}
	s.opHeld = true
	if reaping {
		s.opReaping = make(chan struct{})
	}
	return true, nil
}

func (b *backend) lockOp(ctx context.Context, s *session) error {
	for {
		acquired, reaping := b.tryLockOp(s, false)
		if acquired {
			return nil
		}
		if reaping == nil {
			return platforms.ErrBusy
		}
		select {
		case <-reaping:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (b *backend) unlockOp(s *session) {
	b.mu.Lock()
	s.opHeld = false
	ch := s.opReaping
	s.opReaping = nil
	s.op.Unlock()
	b.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// stopIdle stops the child of a session that no send, abort or turn holds.
// It keeps the session fenced until the child has exited, so a send cannot
// resume the native conversation in a new child while the old one still
// writes it. Close waits for exit, killing the child after its grace period.
func (b *backend) stopIdle(s *session) bool {
	acquired, _ := b.tryLockOp(s, true)
	if !acquired {
		return false
	}
	defer b.unlockOp(s)
	if b.reaperOwned != nil {
		b.reaperOwned(s)
	}
	b.mu.Lock()
	c := s.client
	if b.busyLocked(s) || time.Now().Before(s.freshUntil) {
		c = nil
	}
	if c != nil {
		s.client = nil
		s.activeModel = ""
	}
	b.mu.Unlock()
	if c == nil {
		return false
	}
	b.closeReplay(s, c)
	_ = c.Close()
	return true
}
