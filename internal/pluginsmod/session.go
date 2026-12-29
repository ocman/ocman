package pluginsmod

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/worker"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

type sessionJob struct {
	pluginID string
	request  plugins.Request
}

// key orders a plugin's jobs. Control and microphone calls have their own lanes,
// so they do not wait for a run that is still launching.
func (j sessionJob) key() string {
	if j.request.Call.Capability == plugins.MicrophoneCapability.Name {
		return j.pluginID + "\x00microphone"
	}
	if plugins.IsSessionControl(j.request.Call) {
		return j.pluginID + "\x00control"
	}
	return j.pluginID
}

// SessionBroker is the grant-scoped seam between a session.v1 plugin and
// ocman's session orchestration.
func (m *Module) SessionBroker() *plugins.SessionBroker {
	m.sessionOnce.Do(m.buildSessions)
	return m.sessionBroker
}

func (m *Module) sessionWorker() *worker.Worker[sessionJob] {
	m.sessionOnce.Do(m.buildSessions)
	return m.sessionJobs
}

func (m *Module) sessionDeliveryWorker() *worker.Worker[PluginSessionCompletion] {
	m.sessionOnce.Do(m.buildSessions)
	return m.sessionDeliveries
}

func (m *Module) buildSessions() {
	m.sessionBroker = plugins.NewSessionBroker(
		func(ctx context.Context, id string, use func(plugins.Description, []string, plugins.Config) error) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.store == nil || m.stopping {
				return plugins.ErrUnavailable
			}
			return m.store.WithPluginConversation(ctx, id, use)
		}, m.startSession,
		func(ctx context.Context, id string, call plugins.Call) (<-chan plugins.Reply, error) {
			p := m.processes[id]
			if p == nil {
				return nil, plugins.ErrUnavailable
			}
			return p.Call(ctx, call)
		})
	m.sessionBroker.ResolveProject = m.deps.ProjectDirectory
	m.sessionBroker.ResolveWorkspace = m.pluginModelWorkspace
	m.sessionBroker.Continue = m.sendSession
	m.sessionBroker.StopTools = m.stopSessionTools
	m.sessionBroker.Controls = sessionControl{m}
	m.sessionJobs = worker.NewKeyed(m.runSessionJob, sessionJob.key)
	m.sessionDeliveries = worker.NewKeyed(func(c PluginSessionCompletion) {
		module.RunWithRecover("plugin-session-delivery", func() { m.DeliverSessionCompletion(c) })
	}, PluginSessionCompletion.Group)
}

func (m *Module) runSessionJob(job sessionJob) {
	r := job.request
	if r.Call.Capability == plugins.MicrophoneCapability.Name {
		result, err := m.microphoneStatus(r.Context, job.pluginID, r.Call)
		value, _ := json.Marshal(result)
		r.Respond(value, err)
		return
	}
	if plugins.IsSessionControl(r.Call) {
		result, err := m.SessionBroker().Control(r.Context, job.pluginID, r.Call)
		value, _ := json.Marshal(result)
		r.Respond(value, err)
		return
	}
	result, err := m.SessionBroker().Run(r.Context, job.pluginID, r.Call)
	value, _ := json.Marshal(result)
	r.Respond(value, err)
}

// sessionDirectory resolves symlinks before the first session side effect.
// The resolved directory, rather than the plugin's symlink path, is passed on.
func sessionDirectory(project, subpath string) (string, bool) {
	directory, ok := plugins.SessionDirectoryFor(project, subpath)
	if !ok || !filepath.IsAbs(project) {
		return "", false
	}
	root, err := filepath.EvalSymlinks(project)
	if err != nil {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	info, err := os.Stat(dir)
	return dir, err == nil && info.IsDir()
}

func (m *Module) startSession(ctx context.Context, pluginID string, config plugins.Config, params plugins.SessionRunParams, directory, operationID string) (string, error) {
	type result struct {
		id  string
		err error
	}
	done := make(chan result, 1)
	if !m.workers.Go(func(lifetime context.Context) {
		callCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		defer cancel()
		if lifetime.Err() != nil {
			cancel()
		}
		id, err := m.startSessionRun(callCtx, pluginID, config, params, directory, operationID)
		done <- result{id, err}
	}) {
		return "", plugins.ErrUnavailable
	}
	select {
	case r := <-done:
		return r.id, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (m *Module) startSessionRun(ctx context.Context, pluginID string, config plugins.Config, params plugins.SessionRunParams, directory, operationID string) (sessionID string, runErr error) {
	dir, ok := sessionDirectory(config.Project, params.Subpath)
	if !ok {
		return "", &plugins.WireError{Category: plugins.ErrorPermissionDenied}
	}
	if m.store == nil {
		return "", plugins.ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var platformID, platformBase, parentID string
	var ensured *hostsvc.EnsureRuntimeResult
	ensure := func() error {
		host := m.deps.Local()
		id, base, err := m.sessionRunPlatform(ctx, host, params.Model)
		if err != nil {
			return err
		}
		platformID, platformBase = id, base
		parentID, err = m.pluginRunParent(ctx, pluginID, platformID, dir, params.ParentRun)
		if err != nil {
			return err
		}
		ensured, err = host.EnsureRuntime(ctx, base, filepath.Clean(config.Project))
		return err
	}
	var prepare func() error
	if params.Tools != nil && m.deps.CheckToolRuntime != nil {
		prepare = func() error {
			if err := m.plugins.PluginSessionBacklogFull(ctx, pluginID); err != nil {
				return plugins.ErrUnavailable
			}
			if err := ensure(); err != nil {
				return err
			}
			if err := m.deps.CheckToolRuntime(ctx, platformID, ensured.Endpoint, dir); err != nil {
				log.WithError(err).WithFields(log.Fields{"plugin_id": pluginID, "operation_id": operationID}).Warn("plugin session tool transport not ready")
				return plugins.ErrUnavailable
			}
			return nil
		}
	}
	id, claimed, err := m.plugins.reservePreparedSessionRun(ctx, pluginID, operationID, config.Project, params, prepare)
	if err != nil || !claimed {
		if err != nil {
			return id, err
		}
		platformID, err := m.plugins.pluginSessionPlatform(ctx, pluginID, id)
		if err != nil {
			return "", err
		}
		return m.pluginWireSession(ctx, platformID, id)
	}
	defer func() {
		if err := m.plugins.finishSessionRun(ctx, pluginID, operationID, sessionID, runErr); err != nil {
			sessionID, runErr = "", err
		}
	}()
	if err := m.plugins.PluginSessionBacklogFull(ctx, pluginID); err != nil {
		return "", plugins.ErrUnavailable
	}
	var rules []platforms.PermissionRule
	if params.PermissionProfile != "" {
		resolved, err := m.plugins.ResolvePermissionProfile(ctx, params.PermissionProfile)
		if errors.Is(err, ErrPermissionProfileNotFound) {
			return "", &plugins.WireError{Category: plugins.ErrorNotFound}
		}
		if err != nil {
			return "", plugins.ErrUnavailable
		}
		rules = resolved
	}
	if params.NoTools {
		rules = []platforms.PermissionRule{{Permission: "*", Pattern: "*", Action: "deny"}}
	}
	if params.Tools != nil {
		rules = toolSessionRules()
	}
	if len(params.PermissionRules) > 0 {
		rules = pluginSessionRules(params.PermissionRules)
	}
	if params.ReadOnly {
		rules, err = sourceSessionRules(ctx, dir)
		if err != nil {
			return "", &plugins.WireError{Category: plugins.ErrorPermissionDenied}
		}
	}
	if ensured == nil {
		if err := ensure(); err != nil {
			return "", err
		}
	}
	var association *sessionProjectReservation
	if config.AssociatedProject != "" {
		association, err = m.plugins.reserveSessionProject(ctx, pluginID, operationID, dir, filepath.Clean(config.AssociatedProject))
		if err != nil {
			return "", err
		}
	}
	creationMayExist := false
	defer func() {
		if !creationMayExist {
			if err := association.release(ctx); err != nil {
				log.WithError(err).WithFields(log.Fields{"plugin_id": pluginID, "operation_id": operationID}).Warn("releasing plugin project association")
			}
		}
	}()
	title := "plugin:" + pluginID + ":" + operationID
	identity := &platforms.CreationIdentity{
		RequestKey: title, Origin: string(sessioncatalog.Plugin), OriginID: pluginID, Archived: params.Archived, ParentID: parentID,
	}
	var createdID string
	if params.Worktree != nil {
		createdID, err = m.createWorktreeSession(ctx, platformBase, config.Project, title, params.Worktree, identity, rules)
	} else {
		var created *platforms.CreateSessionResponse
		created, err = m.deps.Sessions.CreateConfigured(ctx, platformID, platforms.CreateSessionRequest{
			Directory: dir, Title: title, Port: ensured.Port(), Creation: identity,
		}, rules)
		if err == nil {
			createdID = created.ID
		}
	}
	if err != nil {
		creationMayExist = uncertainSessionCreation(err)
		return "", err
	}
	creationMayExist = true
	if err := association.commit(ctx); err != nil {
		return "", err
	}
	if err := m.plugins.LinkPluginSession(ctx, platformID, createdID, pluginID); err != nil {
		log.WithError(err).WithFields(log.Fields{"plugin_id": pluginID, "session_id": createdID}).
			Error("linking plugin session; its completed turns will not be delivered")
		return "", err
	}
	if params.Tools != nil {
		prompt, err := m.openSessionTools(pluginID, platformID, createdID, params.Tools)
		if err != nil {
			return "", err
		}
		params.Prompt += prompt
		defer func() {
			if runErr != nil {
				_ = m.stopSessionTools(context.WithoutCancel(ctx), pluginID, params.Tools.Context)
			}
		}()
	}
	stopPreview := m.watchSessionPreview(ctx, pluginID, platformID, createdID, nil, params.Stream)
	if err := m.deps.Enqueue(ctx, platformID, false, platforms.SendMessageRequest{
		SessionID: createdID, Message: params.Prompt, Agent: params.Agent, Model: params.Model, Reasoning: params.Reasoning,
	}); err != nil {
		stopPreview()
		return "", err
	}
	return createdID, nil
}

// sessionRunPlatform resolves the run's platform from its model reference,
// else the owner's default, exactly as other session creators do. The model
// keeps its platform prefix; an unregistered platform, or a model the
// resolved platform cannot run, is refused before any session exists.
func (m *Module) sessionRunPlatform(ctx context.Context, host hostsvc.Host, model string) (id, base string, err error) {
	if m.deps.CreatePlatform == nil || m.deps.Platform == nil {
		return "", "", plugins.ErrUnavailable
	}
	id, base, err = m.deps.CreatePlatform(ctx, host, "", model)
	if err != nil {
		log.WithError(err).WithField("model", model).Warn("resolving plugin session platform")
		return "", "", plugins.ErrUnavailable
	}
	if _, ok := m.deps.Platform(id); !ok {
		return "", "", plugins.ErrUnavailable
	}
	if _, err := platforms.ModelFor(platforms.ID(base), model); err != nil {
		return "", "", &plugins.WireError{Category: plugins.ErrorInvalidArgument}
	}
	return id, base, nil
}
