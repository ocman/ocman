package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

const ownerUnlinkTimeout = 15 * time.Second

// unlinkAllRequest names a PR as the overview lists it.
type unlinkAllRequest struct {
	Remote forge.Remote `json:"remote"`
	Number int          `json:"number"`
}

func readUnlinkAll(w http.ResponseWriter, r *http.Request) (string, unlinkAllRequest, bool) {
	var req unlinkAllRequest
	if !httpx.ReadJSON(w, r, 4096, &req) {
		return "", req, false
	}
	if req.Number <= 0 || req.Remote.Host == "" || !forge.ValidRepo(req.Remote.Repo) {
		http.Error(w, "A PR number, host and repository are required", http.StatusBadRequest)
		return "", req, false
	}
	httpx.AddLogFields(w, log.Fields{"number": req.Number})
	return prStatusURL(Link{Remote: req.Remote, Number: req.Number}), req, true
}

// unlinkAll removes a PR from every session linked to it, here and on connected
// machines. Unlike change it resolves no session, so the links of deleted
// sessions go too. Machines that kept their links are named in the answer.
func (m *Module) unlinkAll(w http.ResponseWriter, r *http.Request) {
	key, req, ok := readUnlinkAll(w, r)
	if !ok {
		return
	}
	var machines []Machine
	if m.d.Machines != nil && m.d.SidebarLinks != nil {
		var err error
		if machines, err = m.d.Machines(r.Context()); err != nil {
			httpx.ServerError(w, "reading connected machines", err)
			return
		}
	}
	if err := m.removeLinksTo(r.Context(), key, ""); err != nil {
		httpx.ServerError(w, "unlinking a PR from its sessions", err)
		return
	}
	httpx.WriteJSON(w, map[string][]string{"failedMachines": m.unlinkOnMachines(r.Context(), machines, key, req)})
}

// unlinkAllOperation serves a hub's unlinkAll for the sessions it sees on platform.
func (m *Module) unlinkAllOperation(w http.ResponseWriter, r *http.Request, platform string) {
	key, _, ok := readUnlinkAll(w, r)
	if !ok {
		return
	}
	if err := m.removeLinksTo(r.Context(), key, platform); err != nil {
		httpx.ServerError(w, "unlinking a PR from its sessions", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeLinksTo removes the links stored here to the PR with this prStatusURL,
// only those of platform's conversations unless it is empty.
func (m *Module) removeLinksTo(ctx context.Context, key, platform string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	links, err := m.links(ctx, "")
	if err != nil {
		return err
	}
	links = slices.DeleteFunc(links, func(l Link) bool { return prStatusURL(l) != key })
	if platform != "" {
		if links, err = m.onPlatform(ctx, links, platform); err != nil {
			return err
		}
	}
	for _, l := range links {
		if err := m.unlink(ctx, l); err != nil && !errors.Is(err, errLinkGone) {
			return err
		}
	}
	return nil
}

// unlink removes l for good. Caller holds m.mu.
func (m *Module) unlink(ctx context.Context, l Link) error {
	m.stopStarts(l)
	// First, so a failure cannot leave the PR to be linked again.
	if err := m.recordUnlinked(ctx, l); err != nil {
		return err
	}
	return m.remove(ctx, l)
}

// unlinkOnMachines asks each machine whose snapshot has the PR to remove its
// links, and returns the names of those that did not.
func (m *Module) unlinkOnMachines(ctx context.Context, machines []Machine, key string, req unlinkAllRequest) []string {
	body, err := json.Marshal(req)
	if err != nil {
		log.WithError(err).Error("encoding a PR unlink for session owners")
	}
	ctx, cancel := context.WithTimeout(ctx, ownerUnlinkTimeout)
	defer cancel()
	errs := make([]error, len(machines))
	var wg sync.WaitGroup
	for i, machine := range machines {
		wg.Go(func() {
			// Stays set if the calls panic.
			errs[i] = errors.New("unlinking did not finish")
			module.RunWithRecover("pr-unlink", func() { errs[i] = m.unlinkOnMachine(ctx, machine, key, body) })
		})
	}
	wg.Wait()
	failed := []string{}
	for i, err := range errs {
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"remote_id": machines[i].ID, "number": req.Number}).Warn("unlinking a PR on its session owner")
			failed = append(failed, machines[i].Name)
		}
	}
	return failed
}

func (m *Module) unlinkOnMachine(ctx context.Context, machine Machine, key string, body []byte) error {
	var failures []error
	for _, platform := range machine.Platforms {
		rows, _ := m.d.SidebarLinks(platform)
		if !slices.ContainsFunc(rows, func(row platforms.PullRequestSidebarLink) bool {
			return prStatusURL(Link{Remote: row.Remote, Number: row.Number}) == key
		}) {
			continue
		}
		owner, err := m.remote(Target{Platform: platform, RemoteID: machine.ID})
		if err == nil && owner == nil {
			err = platforms.ErrRemoteOffline
		}
		if err == nil {
			err = responseError(owner.PullRequestOperation(ctx, platforms.PullRequestRequest{Operation: "unlink-all", Body: body}))
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", platform, err))
		}
	}
	return errors.Join(failures...)
}
