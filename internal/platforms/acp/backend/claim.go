package acpbackend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// claim sends the first prompt to a session that was started outside Ocman.
// The session stays unknown here until the agent has loaded it, so a refusal
// leaves nothing behind.
func (b *backend) claim(ctx context.Context, id string, req providerprotocol.ClaimRequest) error {
	if b.opts.Agent.Replay == nil || !ValidID(id) {
		return platforms.ErrUnsupported
	}
	if !filepath.IsAbs(req.Directory) {
		return badRequest("workspace must be absolute")
	}
	b.mu.Lock()
	s, running := b.sessions[id], b.claiming[id]
	if s == nil && !running {
		b.claiming[id] = true
	}
	b.mu.Unlock()
	switch {
	case s != nil:
		return b.send(ctx, s, req.Message)
	case running:
		return platforms.ErrBusy
	}
	defer func() {
		b.mu.Lock()
		delete(b.claiming, id)
		b.mu.Unlock()
	}()
	s = &session{id: id, dir: filepath.Clean(req.Directory), status: db.StatusDone, unclaimed: true}
	err := b.send(ctx, s, req.Message)
	if s.unclaimed && s.client != nil { // nothing else refers to s
		b.closeReplay(s, s.client)
		_ = s.client.Close()
	}
	return err
}

// record writes down that a loaded session is Ocman's own. Its first turn
// publishes it, or unrecord takes it back if that turn is not admitted.
func (b *backend) record(s *session) error {
	if err := b.bind(s); err != nil {
		if !errors.Is(err, os.ErrExist) { // the record can exist without being synced
			_ = os.Remove(filepath.Join(b.bindings, s.id+".json"))
		}
		return fmt.Errorf("recording %s session %s: %w", b.opts.Agent.Name, s.id, err)
	}
	return nil
}

func (b *backend) unrecord(s *session) error {
	if err := os.Remove(filepath.Join(b.bindings, s.id+".json")); err != nil {
		return fmt.Errorf("removing the record of %s session %s: %w", b.opts.Agent.Name, s.id, err)
	}
	return nil
}

// checkDirectory refuses a session whose own directory is gone. It must not run
// anywhere else.
func checkDirectory(dir string) error {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return refused(fmt.Sprintf("the session's working directory %s is not available; restore it and try again", dir))
	}
	return nil
}

// refused is a final refusal whose reason the user sees.
func refused(message string) error {
	return providersupervisor.WithStatus(http.StatusUnprocessableEntity, fmt.Errorf("%s", message))
}

const codeAuthRequired = -32000 // from the ACP specification

// signInError explains the refusal of an agent that is not signed in, and
// returns nil for any other error.
func (b *backend) signInError(err error) error {
	var rpc *acp.RequestError
	if b.opts.Agent.Failure == nil || !errors.As(err, &rpc) || rpc.Code != codeAuthRequired {
		return nil
	}
	return refused(b.opts.Agent.Failure(err))
}
