package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"gopkg.in/yaml.v3"
)

// `copilot help config` documents these files of a session's directory.
const (
	eventsFile    = "events.jsonl"
	workspaceFile = "workspace.yaml"
)

// historyReader reads the sessions of one Copilot home. It starts no Copilot
// and needs no sign-in.
type historyReader struct {
	home, root string // as configured, and without symlinks
	stateDir   string
}

// Close has nothing to stop.
func (*historyReader) Close() error { return nil }

func sessionsDir(root string) string    { return filepath.Join(root, "session-state") }
func sessionDir(root, id string) string { return filepath.Join(sessionsDir(root), id) }

func (r *historyReader) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: ID, SourceKey: r.home, Name: platforms.DisplayName(ID)}, nil
}

// sessionDirs lists what is in the sessions directory, which Copilot creates with
// the first session. A missing home is an error, not a home without sessions.
func (r *historyReader) sessionDirs() ([]os.DirEntry, error) {
	dirs, err := os.ReadDir(sessionsDir(r.root))
	if errors.Is(err, fs.ErrNotExist) {
		_, err = os.Stat(r.root)
	}
	if err != nil {
		return nil, unavailable(err)
	}
	return dirs, nil
}

// HistoryInventory lists the sessions with a record, and the ones Ocman started
// that wait for their first prompt.
func (r *historyReader) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	dirs, err := r.sessionDirs()
	if err != nil {
		return nil, err
	}
	managed, err := r.managed()
	if err != nil {
		return nil, unavailable(err)
	}
	entries := make([]db.HistoryEntry, 0, len(dirs))
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !dir.IsDir() || !acpbackend.ValidID(dir.Name()) {
			continue
		}
		version, err := r.version(ctx, dir.Name())
		if _, own := managed[dir.Name()]; errors.Is(err, fs.ErrNotExist) && own {
			version, err = unprompted, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, unavailable(err)
		}
		entries = append(entries, db.HistoryEntry{ID: dir.Name(), Version: version})
	}
	return entries, nil
}

// unprompted is the version of a session without a record.
const unprompted = "copilot:new"

// version changes with the record, and with the title and directory that
// Copilot keeps next to it. A helper's session counts as one without a record.
func (r *historyReader) version(ctx context.Context, id string) (string, error) {
	events, err := os.Stat(filepath.Join(sessionDir(r.root, id), eventsFile))
	if err != nil {
		return "", err
	}
	if helper, err := isHelper(ctx, r.root, id); err == nil && helper {
		return "", fs.ErrNotExist
	}
	workspace, err := os.Stat(filepath.Join(sessionDir(r.root, id), workspaceFile))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("copilot:%d:%d", events.Size(), events.ModTime().UnixNano()), nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("copilot:%d:%d:%d:%d", events.Size(), events.ModTime().UnixNano(), workspace.Size(), workspace.ModTime().UnixNano()), nil
}

func (r *historyReader) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	if !acpbackend.ValidID(id) {
		return nil, platforms.ErrNotFound
	}
	managed, err := r.managed()
	if err != nil {
		return nil, unavailable(err)
	}
	own, isOwn := managed[id]
	// Taken before reading, so content written meanwhile is read again.
	version, err := r.version(ctx, id)
	if errors.Is(err, fs.ErrNotExist) {
		if _, dirErr := os.Stat(sessionDir(r.root, id)); isOwn && dirErr == nil {
			return &db.HistorySnapshot{Session: own, Partial: true, ProjectDirectory: own.Directory, Version: unprompted}, nil
		}
		return nil, platforms.ErrNotFound
	}
	if err != nil {
		return nil, unavailable(err)
	}
	rec, err := readRecord(ctx, r.root, id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, platforms.ErrNotFound
	}
	if err != nil {
		return nil, unavailable(err)
	}
	// The supervisor shows a running turn of Ocman's own sessions and has yet to
	// settle it, so a part of that turn must not be stored.
	if isOwn && held(r.root, id) {
		return nil, fmt.Errorf("%w: the session is open", db.ErrHistoryChanged)
	}
	session, err := r.session(id, rec)
	if err != nil {
		return nil, unavailable(err)
	}
	if isOwn {
		session.Directory = own.Directory
	}
	messages, parts := rec.build()
	return &db.HistorySnapshot{
		Session: *session, Messages: messages, Parts: parts, Partial: len(messages) == 0,
		EstimatedCreatedAt: rec.started == 0, ProjectDirectory: session.Directory, Version: version,
	}, nil
}

// workspace is the part of workspace.yaml that Ocman reads.
type workspace struct {
	CWD  string `yaml:"cwd"`
	Name string `yaml:"name"`
}

func readWorkspace(root, id string) (workspace, error) {
	var w workspace
	data, err := os.ReadFile(filepath.Join(sessionDir(root, id), workspaceFile))
	if errors.Is(err, fs.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	if err := yaml.Unmarshal(data, &w); err != nil {
		return w, fmt.Errorf("reading %s: %w", workspaceFile, err)
	}
	return w, nil
}

func (r *historyReader) session(id string, rec *record) (*db.Session, error) {
	w, err := readWorkspace(r.root, id)
	if err != nil {
		return nil, err
	}
	s := &db.Session{ID: id, Platform: ID, Title: w.Name, Directory: w.CWD, TimeCreated: rec.started, TimeUpdated: rec.updated}
	if s.Title == "" {
		s.Title = rec.title
	}
	if !filepath.IsAbs(s.Directory) {
		s.Directory = rec.cwd
	}
	if !filepath.IsAbs(s.Directory) {
		return nil, errors.New("the session has no absolute working directory")
	}
	s.Directory = filepath.Clean(s.Directory)
	if s.TimeCreated == 0 {
		s.TimeCreated = rec.updated
	}
	return s, nil
}

// SessionIdentityMetadata describes a session with a record.
func (r *historyReader) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	if !acpbackend.ValidID(id) {
		return nil, platforms.ErrNotFound
	}
	if helper, err := isHelper(ctx, r.root, id); err == nil && helper {
		return nil, platforms.ErrNotFound
	}
	rec, err := readRecord(ctx, r.root, id)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, platforms.ErrNotFound
	}
	if err != nil {
		return nil, unavailable(err)
	}
	session, err := r.session(id, rec)
	if err != nil {
		return nil, unavailable(err)
	}
	return session, nil
}

// AgentSessions lists where the sessions in the Copilot home run. One without a
// record only counts while a Copilot has it open, since it can't be resumed. A
// helper's session is private and runs in a directory of its own.
func (r *historyReader) AgentSessions(ctx context.Context) ([]db.Session, error) {
	dirs, err := r.sessionDirs()
	if err != nil {
		return nil, err
	}
	var rows []db.Session
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := dir.Name()
		if !dir.IsDir() || !acpbackend.ValidID(id) {
			continue
		}
		_, err := os.Stat(filepath.Join(sessionDir(r.root, id), eventsFile))
		recorded := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, unavailable(err)
		}
		if !recorded {
			// First, so that nothing an abandoned one left behind is an error.
			pids, err := holders(r.root, id)
			if err != nil {
				return nil, unavailable(err)
			}
			if len(pids) == 0 {
				continue
			}
		}
		w, err := readWorkspace(r.root, id)
		if err != nil {
			return nil, unavailable(err)
		}
		row := db.Session{ID: id, Platform: ID, Title: w.Name, Directory: w.CWD}
		if recorded && !filepath.IsAbs(w.CWD) { // only the record tells
			if row.Directory, err = recordedDirectory(ctx, r.root, id); err != nil {
				return nil, unavailable(err)
			}
		}
		if filepath.IsAbs(row.Directory) && helperName(row.Directory) == "" {
			row.Directory = filepath.Clean(row.Directory)
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// OpenCheckouts lists where the sessions run that a Copilot has open now. One
// that Ocman started and that waits for its first prompt is not in use.
func (p *Platform) OpenCheckouts(ctx context.Context) ([]string, error) {
	return p.history.openCheckouts(ctx)
}

func (r *historyReader) openCheckouts(ctx context.Context) ([]string, error) {
	dirs, err := os.ReadDir(sessionsDir(r.root))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailable(err)
	}
	managed, err := r.managed()
	if err != nil {
		return nil, unavailable(err)
	}
	var out []string
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id := dir.Name()
		if !dir.IsDir() || !acpbackend.ValidID(id) {
			continue
		}
		pids, err := holders(r.root, id)
		if err != nil {
			return nil, unavailable(err)
		}
		if len(pids) == 0 {
			continue
		}
		_, err = os.Stat(filepath.Join(sessionDir(r.root, id), eventsFile))
		own, isOwn := managed[id]
		if isOwn && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if isOwn {
			out = append(out, own.Directory)
		}
		cwd, err := workingDirectory(ctx, r.root, id)
		if err != nil {
			return nil, unavailable(err)
		}
		if cwd != "" {
			out = append(out, cwd)
		}
	}
	return out, nil
}

// workingDirectory is where a session runs, or empty when Copilot has not
// written that yet.
func workingDirectory(ctx context.Context, root, id string) (string, error) {
	w, err := readWorkspace(root, id)
	if err == nil && filepath.IsAbs(w.CWD) {
		return filepath.Clean(w.CWD), nil
	}
	cwd, recErr := recordedDirectory(ctx, root, id)
	if recErr == nil && filepath.IsAbs(cwd) {
		return filepath.Clean(cwd), nil
	}
	if errors.Is(recErr, fs.ErrNotExist) {
		recErr = nil
	}
	return "", errors.Join(err, recErr)
}

// managed returns the sessions Ocman started or claimed.
func (r *historyReader) managed() (map[string]db.Session, error) {
	rows, err := acpbackend.ManagedSessions(ID, r.stateDir, r.root)
	if err != nil {
		return nil, err
	}
	out := make(map[string]db.Session, len(rows))
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

// readStored gives the supervisor the record of a finished turn.
func readStored(ctx context.Context, root, id string) (acpbackend.Stored, error) {
	rec, err := readRecord(ctx, root, id)
	if err != nil {
		return acpbackend.Stored{}, err
	}
	return acpbackend.Stored{ReplayConverter: rec.conv, Failure: rec.failure, FailureID: rec.failureID}, nil
}

func unavailable(err error) error {
	return fmt.Errorf("%w: %w", platforms.ErrHistoryUnavailable, err)
}

// build adds the models to the converted messages.
func (r *record) build() ([]db.Message, []db.Part) {
	messages, parts, _, _ := r.conv.Build()
	for i := range messages {
		var data db.MessageData
		model := r.models[messages[i].ID]
		if model == "" || json.Unmarshal(messages[i].Data, &data) != nil {
			continue
		}
		data.ProviderID, data.ModelID = ID, model
		if raw, err := json.Marshal(data); err == nil {
			messages[i].Data = raw
		}
	}
	return messages, parts
}
