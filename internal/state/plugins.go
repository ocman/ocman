package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	plugins "github.com/ocman/ocman/sdk/protocol"
	log "github.com/sirupsen/logrus"
)

var (
	ErrPluginState    = errors.New("plugin state operation failed")
	ErrPluginNotFound = errors.New("plugin registration not found")
	ErrPluginInvalid  = errors.New("invalid plugin state")
	pluginKey         = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,127}$`)
)

func migrateToV91(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS plugin_registration (
		id TEXT PRIMARY KEY,
		description_json TEXT NOT NULL,
		executable_path TEXT NOT NULL,
		checksum TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
		removed INTEGER NOT NULL DEFAULT 0 CHECK(removed IN (0,1)),
		instances_json TEXT NOT NULL DEFAULT '[]',
		grants_json TEXT NOT NULL DEFAULT '[]',
		config_json TEXT NOT NULL DEFAULT '{}',
		secret_file TEXT NOT NULL DEFAULT '',
		working_config_json TEXT,
		working_secret_file TEXT,
		health_json TEXT NOT NULL DEFAULT '{}'
	)`)
	return err
}

// PluginInstance identifies an independently addressable capability instance.
// These are host-local identities; remote routing supplies the owner separately.
type PluginInstance struct {
	ID         string             `json:"id"`
	Capability plugins.Capability `json:"capability"`
	Scope      plugins.Scope      `json:"scope"`
}

type PluginHealth struct {
	Status       string `json:"status"`
	RestartCount int    `json:"restartCount"`
	LastError    string `json:"lastError,omitempty"`
}

// PluginConfiguration contains public values and secret presence only.
// Secret values never pass through a registration, SQL, or its telemetry.
type PluginConfiguration struct {
	Values  map[string]json.RawMessage `json:"values"`
	Secrets map[string]bool            `json:"secrets"`
}

type PluginRegistration struct {
	Approval                 string               `json:"approval"`
	CanReenable              bool                 `json:"canReenable,omitempty"`
	Description              plugins.Description  `json:"description"`
	ExecutablePath           string               `json:"executablePath"`
	Checksum                 string               `json:"checksum"`
	Enabled                  bool                 `json:"enabled"`
	Removed                  bool                 `json:"removed"`
	Instances                []PluginInstance     `json:"instances"`
	Grants                   []string             `json:"grants"`
	Configuration            PluginConfiguration  `json:"configuration"`
	LastWorkingConfiguration *PluginConfiguration `json:"lastWorkingConfiguration,omitempty"`
	Health                   PluginHealth         `json:"health"`
}

// The approval follows the same executable and declaration as discovery's identity check.
const pluginEnableIdentity = `json_array(description_json,executable_path,checksum,instances_json)`

func migratePluginEnableApproval(tx *sql.Tx) error {
	if err := addColumnIfMissing(tx, "plugin_registration", "enabled_approval", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// Disabled legacy rows cannot distinguish reviewed code from a first install
	// or a replacement with retained configuration.
	_, err := tx.Exec(`UPDATE plugin_registration SET enabled_approval=` + pluginEnableIdentity + ` WHERE enabled=1 AND removed=0`)
	return err
}

// DiscoverPlugin never enables a plugin. Changed code or declarations revoke
// approval, while rediscovery preserves configuration and private data.
func (d *DB) DiscoverPlugin(ctx context.Context, description plugins.Description, path, checksum string, instances []PluginInstance) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	decoded, err := hex.DecodeString(checksum)
	if description.Validate() != nil || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) || err != nil || len(decoded) != 32 || checksum != strings.ToLower(checksum) {
		return ErrPluginInvalid
	}
	seen := map[string]bool{}
	for _, instance := range instances {
		if !pluginKey.MatchString(instance.ID) || seen[instance.ID] || instance.Scope != description.Scope {
			return ErrPluginInvalid
		}
		seen[instance.ID] = true
		found := false
		for _, capability := range description.Capabilities {
			if capability == instance.Capability {
				found = true
			}
		}
		if !found {
			return ErrPluginInvalid
		}
	}
	desc, _ := json.Marshal(description)
	caps, _ := json.Marshal(instances)
	const unchanged = `description_json=excluded.description_json AND executable_path=excluded.executable_path AND checksum=excluded.checksum AND instances_json=excluded.instances_json AND removed=0`
	_, err = d.db.ExecContext(ctx, `INSERT INTO plugin_registration(id,description_json,executable_path,checksum,instances_json)
		VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		enabled=CASE WHEN `+unchanged+` THEN enabled ELSE 0 END,
		grants_json=CASE WHEN `+unchanged+` THEN grants_json ELSE '[]' END,
		enabled_approval=CASE WHEN `+unchanged+` THEN enabled_approval ELSE '' END,
		description_json=excluded.description_json, executable_path=excluded.executable_path,
		checksum=excluded.checksum, instances_json=excluded.instances_json, removed=0`, description.ID, string(desc), path, checksum, string(caps))
	return pluginStateError(err)
}

func pluginStateError(err error) error {
	if err != nil {
		return ErrPluginState
	}
	return nil
}

func (d *DB) pluginUpdate(ctx context.Context, query string, args ...any) error {
	result, err := d.db.ExecContext(ctx, query, args...)
	if err != nil {
		return ErrPluginState
	}
	n, err := result.RowsAffected()
	if err != nil {
		return ErrPluginState
	}
	if n == 0 {
		return ErrPluginNotFound
	}
	return nil
}

// SetPluginEnabled atomically records explicit enablement and approved grants.
// Disabling preserves grants/configuration; SetPluginGrants handles revocation.
func (d *DB) SetPluginEnabled(ctx context.Context, id string, enabled bool, grants []string) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	if !enabled {
		return d.pluginUpdate(ctx, `UPDATE plugin_registration SET enabled=0 WHERE id=?`, id)
	}
	if !validPluginGrants(grants) {
		return ErrPluginInvalid
	}
	data, _ := json.Marshal(grants)
	return d.pluginUpdate(ctx, `UPDATE plugin_registration SET enabled=1,grants_json=?,enabled_approval=`+pluginEnableIdentity+` WHERE id=? AND removed=0`, string(data), id)
}

func validPluginGrants(grants []string) bool {
	seen := map[string]bool{}
	for _, grant := range grants {
		if !pluginKey.MatchString(grant) || seen[grant] {
			return false
		}
		seen[grant] = true
	}
	return true
}

func (d *DB) SetPluginGrants(ctx context.Context, id string, grants []string) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	if !validPluginGrants(grants) {
		return ErrPluginInvalid
	}
	data, _ := json.Marshal(grants)
	return d.pluginUpdate(ctx, `UPDATE plugin_registration SET grants_json=? WHERE id=?`, string(data), id)
}

// RemovePlugin is a tombstone, not a destructive deletion.
func (d *DB) RemovePlugin(ctx context.Context, id string) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	return d.pluginUpdate(ctx, `UPDATE plugin_registration SET enabled=0,removed=1,enabled_approval='' WHERE id=?`, id)
}

// WithPluginAuthorization serializes action admission with disable, rediscovery,
// deletion and grant revocation. The callback must not call state methods taking
// pluginMu or wait for plugin results. Only public declarations cross this seam.
func (d *DB) WithPluginAuthorization(ctx context.Context, id string, use func(plugins.Description, []string) error) error {
	return d.WithPluginConversation(ctx, id, func(desc plugins.Description, approved []string, _ plugins.Config) error {
		return use(desc, approved)
	})
}

// WithPluginConversation is WithPluginAuthorization plus the plugin's one
// approved conversation project, read from the same row under the same lock so
// a reconfiguration cannot land between the grant check and the project check.
// An unset or non-string setting yields an empty project, which fails closed.
//
// The row comes from the read pool, so the check does not queue behind other
// users of the writer connection. That is not stale: every write to these
// columns holds pluginMu until it has committed.
func (d *DB) WithPluginConversation(ctx context.Context, id string, use func(plugins.Description, []string, plugins.Config) error) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	var description, grants, config string
	var enabled, removed bool
	err := d.reader().QueryRowContext(ctx, `SELECT description_json, grants_json, config_json, enabled, removed FROM plugin_registration WHERE id=?`, id).
		Scan(&description, &grants, &config, &enabled, &removed)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!enabled || removed)) {
		return plugins.ErrUnavailable
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if err != nil {
		log.WithField("plugin_id", id).WithError(err).Warn("reading plugin authorization state")
		return ErrPluginState
	}
	var desc plugins.Description
	var approved []string
	var values map[string]json.RawMessage
	var invalidField string
	switch {
	case json.Unmarshal([]byte(description), &desc) != nil:
		invalidField = "description_json"
	case json.Unmarshal([]byte(grants), &approved) != nil:
		invalidField = "grants_json"
	case json.Unmarshal([]byte(config), &values) != nil:
		invalidField = "config_json"
	}
	if invalidField != "" {
		log.WithFields(log.Fields{"plugin_id": id, log.ErrorKey: "invalid " + invalidField}).Warn("decoding plugin authorization state")
		return ErrPluginState
	}
	var project string
	_ = json.Unmarshal(values[plugins.ConversationProjectSetting], &project)
	return use(desc, approved, plugins.Config{Project: project, Values: values})
}

func (d *DB) GetPlugin(ctx context.Context, id string) (PluginRegistration, error) {
	row, err := scanPluginRow(d.db.QueryRowContext(ctx, `SELECT id,`+pluginRegistrationColumns+` FROM plugin_registration WHERE id=?`, id))
	if err != nil {
		return PluginRegistration{}, err
	}
	return d.decodePlugin(row)
}

const pluginRegistrationColumns = `description_json,executable_path,checksum,enabled,removed,instances_json,grants_json,config_json,secret_file,working_config_json,working_secret_file,health_json,enabled_approval=` + pluginEnableIdentity

type pluginRow struct {
	p                                                   PluginRegistration
	id, desc, instances, grants, config, secret, health string
	working, workingSecret                              sql.NullString
	enableApproved                                      bool
}

func scanPluginRow(scanner rowScanner) (pluginRow, error) {
	var row pluginRow
	p := &row.p
	err := scanner.Scan(&row.id, &row.desc, &p.ExecutablePath, &p.Checksum, &p.Enabled, &p.Removed, &row.instances, &row.grants, &row.config, &row.secret, &row.working, &row.workingSecret, &row.health, &row.enableApproved)
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrPluginNotFound
	}
	if err != nil {
		return row, ErrPluginState
	}
	return row, nil
}

func (d *DB) decodePlugin(row pluginRow) (PluginRegistration, error) {
	p := row.p
	for _, field := range []struct {
		data   string
		target any
	}{{row.desc, &p.Description}, {row.instances, &p.Instances}, {row.grants, &p.Grants}, {row.health, &p.Health}} {
		if json.Unmarshal([]byte(field.data), field.target) != nil {
			return PluginRegistration{}, ErrPluginState
		}
	}
	approved, _ := json.Marshal([]any{p.Description, p.ExecutablePath, p.Checksum, p.Instances})
	fingerprint := sha256.Sum256(approved)
	p.Approval = hex.EncodeToString(fingerprint[:])
	p.CanReenable = row.enableApproved && !p.Enabled && !p.Removed && p.Health.Status != "conflict" && len(p.Grants) == len(p.Description.RequestedGrants)
	for _, grant := range p.Description.RequestedGrants {
		if !slices.Contains(p.Grants, grant) {
			p.CanReenable = false
			break
		}
	}
	var err error
	p.Configuration, err = d.pluginConfiguration(row.id, row.config, row.secret)
	if err != nil {
		return PluginRegistration{}, err
	}
	if row.working.Valid {
		value, err := d.pluginConfiguration(row.id, row.working.String, row.workingSecret.String)
		if err != nil {
			return PluginRegistration{}, err
		}
		p.LastWorkingConfiguration = &value
	}
	p.Health.LastError = d.RedactPluginDiagnostics(row.id, p.Health.LastError)
	return p, nil
}

// ListPlugins includes tombstones so retained configuration remains manageable.
func (d *DB) ListPlugins(ctx context.Context) ([]PluginRegistration, error) {
	// queryAll closes rows before returning so secret redaction (which takes
	// pluginMu) never holds the writer's SQL connection.
	buffered, err := queryAll(ctx, d.db, scanPluginRow, `SELECT id,`+pluginRegistrationColumns+` FROM plugin_registration ORDER BY id`)
	if err != nil {
		return nil, ErrPluginState
	}
	out := make([]PluginRegistration, 0, len(buffered))
	for _, row := range buffered {
		p, err := d.decodePlugin(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ListPluginDeclarations returns only the registration fields needed for UI
// discovery. It never waits on the plugin lifecycle or reads secret files.
func (d *DB) ListPluginDeclarations(ctx context.Context) ([]PluginRegistration, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT id, description_json, grants_json, health_json
		FROM plugin_registration WHERE enabled=1 AND removed=0 ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("query plugin declarations: %w", err)
	}
	defer rows.Close()
	out := []PluginRegistration{}
	for rows.Next() {
		var id, description, grants, health string
		if err := rows.Scan(&id, &description, &grants, &health); err != nil {
			return nil, fmt.Errorf("scan plugin declarations: %w", err)
		}
		p := PluginRegistration{Enabled: true}
		var status struct{ Status string }
		if json.Unmarshal([]byte(description), &p.Description) != nil || p.Description.ID != id ||
			json.Unmarshal([]byte(grants), &p.Grants) != nil || json.Unmarshal([]byte(health), &status) != nil {
			log.WithError(ErrPluginState).WithField("plugin_id", id).Warn("skipping invalid plugin declaration")
			continue
		}
		p.Health.Status = status.Status
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read plugin declarations: %w", err)
	}
	return out, nil
}

func (d *DB) SetPluginHealth(ctx context.Context, id string, health PluginHealth) error {
	return d.setPluginHealth(ctx, id, health, "")
}

// SetPluginProcessHealth cannot overwrite disabled/conflicted discovery state
// when a late readiness or exit notification races an enablement change.
func (d *DB) SetPluginProcessHealth(ctx context.Context, id string, health PluginHealth) error {
	return d.setPluginHealth(ctx, id, health, " AND enabled=1 AND removed=0")
}

func (d *DB) setPluginHealth(ctx context.Context, id string, health PluginHealth, condition string) error {
	switch health.Status {
	case "unknown", "disabled", "starting", "ready", "unhealthy", "conflict", "stopped":
	default:
		return ErrPluginInvalid
	}
	if health.RestartCount < 0 {
		return ErrPluginInvalid
	}
	health.LastError = d.RedactPluginDiagnostics(id, health.LastError)
	data, _ := json.Marshal(health)
	return d.pluginUpdate(ctx, `UPDATE plugin_registration SET health_json=?,enabled_approval=CASE WHEN ? THEN '' ELSE enabled_approval END WHERE id=?`+condition, string(data), health.Status == "conflict", id)
}

func (d *DB) MarkPluginConfigurationWorking(ctx context.Context, id string) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	return d.pluginUpdate(ctx, `UPDATE plugin_registration SET working_config_json=config_json,working_secret_file=secret_file WHERE id=?`, id)
}

func (d *DB) RollbackPluginConfiguration(ctx context.Context, id string) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	return d.pluginUpdate(ctx, `UPDATE plugin_registration
		SET config_json=working_config_json,secret_file=working_secret_file,
		    health_json='{"status":"starting","restartCount":0}'
		WHERE id=? AND working_config_json IS NOT NULL`, id)
}

// RecoverPluginConfigurations restores enabled plugins whose candidate never
// reached its working checkpoint. Disabled edits remain available for enablement.
func (d *DB) RecoverPluginConfigurations(ctx context.Context) error {
	d.pluginMu.Lock()
	defer d.pluginMu.Unlock()
	_, err := d.db.ExecContext(ctx, `UPDATE plugin_registration
		SET config_json=working_config_json,secret_file=working_secret_file,
		    health_json='{"status":"starting","restartCount":0}'
		WHERE enabled=1 AND working_config_json IS NOT NULL
		AND (config_json!=working_config_json OR secret_file!=working_secret_file)`)
	return pluginStateError(err)
}
