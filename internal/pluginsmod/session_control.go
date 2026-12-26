package pluginsmod

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// sessionControl serves session 1.10 status, abort and respond. A run is named
// by its operation ID and resolved through the plugin's own receipt, so a
// plugin can never reach a session it did not start.
type sessionControl struct{ m *Module }

// target resolves a run to the execution its conversation uses now.
func (c sessionControl) target(ctx context.Context, pluginID, run string) (SessionBinding, platforms.Platform, error) {
	m := c.m
	if m.plugins == nil || m.deps.Adapter == nil {
		return SessionBinding{}, nil, plugins.ErrUnavailable
	}
	platformID, sessionID, err := m.plugins.pluginRunSession(ctx, pluginID, run)
	if err != nil {
		return SessionBinding{}, nil, err
	}
	b, err := m.binding(ctx, platformID, sessionID)
	if err != nil {
		return SessionBinding{}, nil, plugins.ErrUnavailable
	}
	adapter, ok := m.deps.Adapter(ctx, b.Platform, b.Session)
	if !ok {
		return SessionBinding{}, nil, plugins.ErrUnavailable
	}
	return b, adapter, nil
}

func (c sessionControl) Status(ctx context.Context, pluginID, run string) (plugins.SessionStatus, error) {
	b, adapter, err := c.target(ctx, pluginID, run)
	if err != nil {
		return plugins.SessionStatus{}, err
	}
	id, err := c.m.pluginWireSession(ctx, b.PublicPlatform, b.PublicSession)
	if err != nil {
		return plugins.SessionStatus{}, err
	}
	row, err := platforms.ReadSessionMetadata(ctx, adapter, b.Session)
	if err != nil || row == nil {
		return plugins.SessionStatus{}, plugins.ErrUnavailable
	}
	state := row.Status
	if lifecycle, ok := adapter.(platforms.LifecycleReader); ok {
		live, err := lifecycle.SessionLifecycle(ctx, b.Session)
		switch {
		case errors.Is(err, platforms.ErrUnsupported):
		case err != nil || live == nil:
			return plugins.SessionStatus{}, plugins.ErrUnavailable
		default:
			state = live.Status
		}
	}
	status := plugins.SessionStatus{SessionID: id, Directory: row.Directory, State: sessionControlState(state), UpdatedAt: row.TimeUpdated}
	activity, err := platforms.ReadSessionActivity(ctx, adapter, b.Session)
	if err != nil {
		return plugins.SessionStatus{}, plugins.ErrUnavailable
	}
	status.UpdatedAt = max(status.UpdatedAt, activity)
	permissions, err := pendingPermissions(ctx, adapter, b.Session)
	// A settled turn whose process is gone waits for nobody. Any other read
	// failure could hide a prompt.
	if errors.Is(err, platforms.ErrNotRunning) && state != db.StatusBusy && state != db.StatusLimited {
		return status, nil
	}
	if err != nil {
		return plugins.SessionStatus{}, plugins.ErrUnavailable
	}
	questions, err := adapter.ListQuestions(ctx, b.Session)
	if err != nil {
		return plugins.SessionStatus{}, plugins.ErrUnavailable
	}
	status.NeedsUser = len(permissions)+len(questions) > 0
	for _, prompt := range permissions {
		status.Permissions = append(status.Permissions, plugins.SessionPermission{
			ID: prompt.StringField("id"), Permission: prompt.StringField("permission"), Patterns: prompt.StringsField("patterns"),
		})
	}
	return status, nil
}

func (c sessionControl) Abort(ctx context.Context, pluginID, run string) error {
	b, _, err := c.target(ctx, pluginID, run)
	if err != nil {
		return err
	}
	return c.m.deps.Sessions.Abort(ctx, b.Platform, platforms.AbortRequest{SessionID: b.Session})
}

// Respond answers only a prompt that is pending in the run's own session. The
// session service cancels an auto-approve verdict still in flight.
func (c sessionControl) Respond(ctx context.Context, pluginID, run, permissionID, reply string) error {
	b, adapter, err := c.target(ctx, pluginID, run)
	if err != nil {
		return err
	}
	prompts, err := pendingPermissions(ctx, adapter, b.Session)
	if err != nil {
		return plugins.ErrUnavailable
	}
	i := slices.IndexFunc(prompts, func(p platforms.LivePrompt) bool { return p.StringField("id") == permissionID })
	if i < 0 {
		return &plugins.WireError{Category: plugins.ErrorNotFound}
	}
	// A subagent's prompt belongs to the subagent's session.
	asker := cmp.Or(prompts[i].StringField("sessionID"), b.Session)
	err = c.m.deps.Sessions.RespondPermission(ctx, b.Platform, platforms.RespondPermissionRequest{
		SessionID: asker, PermissionID: permissionID, Reply: reply, ByPlugin: true, Prompt: prompts[i],
	})
	if platforms.IsMissing(err) {
		// Answered or aborted since the check above.
		return &plugins.WireError{Category: plugins.ErrorNotFound}
	}
	return err
}

// pendingPermissions asks the running instance where it can: the cache of
// observed prompts starts empty after a restart.
func pendingPermissions(ctx context.Context, adapter platforms.Platform, sessionID string) ([]platforms.LivePrompt, error) {
	if live, ok := adapter.(platforms.PermissionRefresher); ok {
		return live.RefreshPermissions(ctx, sessionID)
	}
	return adapter.ListPermissions(ctx, sessionID)
}

// sessionControlState keeps ocman's internal status names off the wire.
func sessionControlState(status db.SessionStatus) string {
	switch status {
	case db.StatusBusy, db.StatusLimited, db.StatusError, db.StatusInterrupted:
		return string(status)
	default:
		return "idle"
	}
}

// pluginRunSession resolves a successful run of this plugin to its session.
func (d *Store) pluginRunSession(ctx context.Context, pluginID, run string) (platformID, sessionID string, err error) {
	var category plugins.ErrorCategory
	var settled bool
	err = d.db.QueryRowContext(ctx, `SELECT r.settled,r.error_category,r.session_id,COALESCE(s.platform_id,'')
		FROM plugin_session_run r
		LEFT JOIN plugin_session s ON s.session_id=r.session_id AND s.plugin_id=r.plugin_id
		WHERE r.plugin_id=? AND r.operation_id=?`, pluginID, run).Scan(&settled, &category, &sessionID, &platformID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", "", &plugins.WireError{Category: plugins.ErrorNotFound}
	case err != nil, !settled:
		return "", "", plugins.ErrUnavailable
	case category != "" || platformID == "":
		return "", "", &plugins.WireError{Category: plugins.ErrorNotFound}
	}
	return platformID, sessionID, nil
}
