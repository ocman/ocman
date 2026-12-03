package sessionsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/srvtiming"
)

// CreatedSession is the I/O-free projection passed to the creation hook.
// Directory and title may be empty when only the moved session's ID is known.
type CreatedSession struct {
	ID        string
	Platform  string
	Directory string
	Title     string
	RoutineID string
	Archived  bool
	Origin    string
	OriginID  string
}

// Create creates a session, auto-picking the only available platform when empty.
func (s *Service) Create(ctx context.Context, platformID string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	return s.create(ctx, platformID, req, nil, routineCreation{})
}

// CreateConfigured applies permission rules before publishing the session.
func (s *Service) CreateConfigured(ctx context.Context, platformID string, req platforms.CreateSessionRequest, rules []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
	if err := normalizePermissionRules(rules); err != nil {
		return nil, err
	}
	return s.create(ctx, platformID, req, rules, routineCreation{})
}

// CreateRoutine links filter metadata before publishing a configured session.
// The normal creation hook then publishes a row carrying the routine identity.
func (s *Service) CreateRoutine(ctx context.Context, platformID string, req platforms.CreateSessionRequest, rules []platforms.PermissionRule, routineID string, link func(string) error) (*platforms.CreateSessionResponse, error) {
	if rules == nil {
		rules = []platforms.PermissionRule{}
	}
	if err := normalizePermissionRules(rules); err != nil {
		return nil, err
	}
	finish := s.routinePublication.begin()
	defer finish()
	return s.create(ctx, platformID, req, rules, routineCreation{id: routineID, link: link})
}

type routineCreation struct {
	id   string
	link func(string) error
}

// pickAdapter auto-picks when exactly one platform is available.
func (s *Service) pickAdapter(ctx context.Context, platformID string) (platforms.Platform, error) {
	if s.connections != nil && localConnectionScope(platformID) {
		route, err := s.connections.router.Resolve(ctx, connectionReference(platformID))
		return route.Platform, connectionDispatchError(err)
	}
	if platformID != "" {
		p, ok := s.registry.Get(platforms.ID(platformID))
		if !ok {
			return nil, validation("unknown platform")
		}
		return p, nil
	}
	var adapter platforms.Platform
	for _, p := range s.registry.Platforms() {
		if !p.Available(ctx) {
			continue
		}
		if adapter != nil {
			return nil, validation("multiple platforms available — specify ?platform=<id>")
		}
		adapter = p
	}
	if adapter == nil {
		return nil, ErrNoPlatformAvailable
	}
	return adapter, nil
}

// ResolvePlatformID returns the platform Create would use.
func (s *Service) ResolvePlatformID(ctx context.Context, platformID string) (string, error) {
	_, id, err := s.catalogAdapter(ctx, platformID)
	return id, err
}

// DirectoryCatalog resolves the platform the same way Create does. A catalog
// can omit the directory to read the owner's default location before a clone.
func (s *Service) DirectoryCatalog(ctx context.Context, platformID string, req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, string, error) {
	adapter, routeID, err := s.catalogAdapter(ctx, platformID)
	if err != nil {
		return nil, "", err
	}
	catalog, err := adapter.DirectoryCatalog(ctx, req)
	return catalog, routeID, err
}

func (s *Service) create(ctx context.Context, platformID string, req platforms.CreateSessionRequest, rules []platforms.PermissionRule, routine routineCreation) (_ *platforms.CreateSessionResponse, resultErr error) {
	if req.Directory == "" {
		return nil, validation("directory is required")
	}
	if err := prepareCreationIdentity(&req, routine.id); err != nil {
		return nil, err
	}
	if rules == nil && req.Creation.Configured {
		rules = req.Creation.PermissionRules
		if rules == nil {
			rules = []platforms.PermissionRule{}
		}
	}
	if err := normalizePermissionRules(rules); err != nil {
		return nil, err
	}
	if rules != nil {
		req.Creation.Configured, req.Creation.PermissionRules = true, rules
	}
	adapter, err := s.creationAdapter(ctx, platformID, &req)
	if err != nil {
		return nil, err
	}
	model, err := s.modelForAdapter(adapter, req.Creation.Model)
	if err != nil {
		return nil, validation(err.Error())
	}
	if prefix, _ := platforms.SplitModel(req.Creation.Model); strings.HasPrefix(string(prefix), "cnx_") {
		req.Creation.Model = model
	}
	if s.hooks.BeginDirectory != nil {
		activityCtx, done, err := s.hooks.BeginDirectory(ctx, adapter, req.Directory)
		if err != nil {
			return nil, err
		}
		defer done()
		ctx = activityCtx
	}
	unlock, err := s.lockCreation(ctx, adapter.ID(), req.Creation.RequestKey)
	if err != nil {
		return nil, err
	}
	defer unlock()
	finish, err := s.admit(ctx, adapter, req.Creation.SessionID)
	if err != nil {
		return nil, err
	}
	defer finish()
	archive := req.Creation.Archived
	if archive && s.hooks.ArchiveCreated == nil {
		return nil, platforms.ErrUnsupported
	}
	var disposer platforms.SessionDisposer
	if rules != nil || archive {
		var ok bool
		disposer, ok = adapter.(platforms.SessionDisposer)
		if !ok {
			return nil, platforms.ErrUnsupported
		}
	}
	createPhase := srvtiming.Begin(ctx, "create_session")
	replayed := false
	if observe := s.hooks.CreateOutcome; observe != nil {
		defer func() {
			if !replayed {
				observe(adapter, resultErr)
			}
		}()
	}
	resp, err := adapter.CreateSession(ctx, req)
	createPhase.EndWithDesc("adapter.CreateSession")
	if err != nil {
		return nil, err
	}
	if resp == nil || strings.TrimSpace(resp.ID) == "" {
		return nil, fmt.Errorf("platform %s returned no session", adapter.ID())
	}
	if _, canonical := adapter.(platforms.SessionCreationCommitter); canonical && resp.Replayed {
		replayed = true
		return resp, nil
	}
	if rules != nil && !resp.ConfigurationApplied {
		err = adapter.SetPermissionRules(ctx, platforms.SetPermissionRulesRequest{SessionID: resp.ID, Rules: rules})
	}
	if err == nil && routine.link != nil {
		err = routine.link(resp.ID)
	}
	// An archived request is part of creation: a session that cannot be hidden
	// is disposed rather than published and prompted visibly.
	if err == nil && archive {
		err = s.hooks.ArchiveCreated(context.WithoutCancel(ctx), string(adapter.ID()), resp.ID)
	}
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		cleanupErr := disposer.DisposeSession(cleanupCtx, platforms.DisposeSessionRequest{SessionID: resp.ID, Port: req.Port})
		if cleanupErr != nil {
			return nil, &ConfiguredSessionCleanupError{SessionID: resp.ID, Err: errors.Join(err, cleanupErr)}
		}
		return nil, err
	}
	if err := commitCreation(ctx, adapter, resp.ID); err != nil {
		return nil, err
	}
	copy := *resp
	resp = &copy
	resp.ConfigurationApplied = resp.ConfigurationApplied || rules != nil
	// The first send looks up project defaults by directory; we already know it.
	s.sessionDirs.Store(sessionCacheKey{adapter.ID(), resp.ID}, req.Directory)
	s.rememberFirstPrompt(adapter, resp.ID, req.Directory, req.Title)
	if s.hooks.SessionCreated != nil {
		routineID := routine.id
		if routineID == "" && req.Creation.Origin == "routine" {
			routineID = req.Creation.OriginID
		}
		s.hooks.SessionCreated(CreatedSession{
			ID: resp.ID, Platform: string(adapter.ID()), Directory: req.Directory,
			Title: req.Title, RoutineID: routineID, Archived: archive,
			Origin: req.Creation.Origin, OriginID: req.Creation.OriginID,
		})
	}
	return resp, nil
}
