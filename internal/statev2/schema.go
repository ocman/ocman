package statev2

// Migrations are append-only. Projection-era databases (v5+) upgrade in place;
// summaries are backfilled from the retained compact projections, not platforms.
// Unsupported schemas fail closed. Stored history is never disposable.
var migrations = []string{`
CREATE TABLE instance (
	id TEXT PRIMARY KEY CHECK(id <> ''),
	owner_id TEXT NOT NULL CHECK(owner_id <> ''),
	platform TEXT NOT NULL CHECK(platform <> ''),
	source_key TEXT NOT NULL CHECK(source_key <> ''),
	name TEXT NOT NULL,
	UNIQUE(owner_id, platform, source_key)
);
CREATE TABLE session (
	instance_id TEXT NOT NULL REFERENCES instance(id),
	id TEXT NOT NULL CHECK(id <> ''),
	title TEXT NOT NULL, directory TEXT NOT NULL,
	created_at INTEGER NOT NULL CHECK(created_at >= 0),
	updated_at INTEGER NOT NULL CHECK(updated_at >= 0),
	source_deleted INTEGER NOT NULL CHECK(source_deleted IN (0,1)),
	revision INTEGER NOT NULL CHECK(revision > 0),
	extensions TEXT NOT NULL CHECK(json_valid(extensions)),
	PRIMARY KEY(instance_id, id)
);
CREATE TABLE message (
	instance_id TEXT NOT NULL, session_id TEXT NOT NULL,
	id TEXT NOT NULL CHECK(id <> ''),
	position INTEGER NOT NULL CHECK(position >= 0),
	role TEXT NOT NULL CHECK(role <> ''), model TEXT NOT NULL,
	created_at INTEGER NOT NULL CHECK(created_at >= 0),
	completed_at INTEGER NOT NULL CHECK(completed_at >= 0),
	source_deleted INTEGER NOT NULL CHECK(source_deleted IN (0,1)),
	extensions TEXT NOT NULL CHECK(json_valid(extensions)),
	PRIMARY KEY(instance_id, session_id, id),
	FOREIGN KEY(instance_id, session_id) REFERENCES session(instance_id, id) ON DELETE CASCADE
);
CREATE INDEX message_page ON message(instance_id, session_id, position, id);
CREATE TABLE part (
	instance_id TEXT NOT NULL, session_id TEXT NOT NULL, message_id TEXT NOT NULL,
	id TEXT NOT NULL CHECK(id <> ''),
	position INTEGER NOT NULL CHECK(position >= 0),
	kind TEXT NOT NULL CHECK(kind <> ''), text TEXT NOT NULL,
	source_deleted INTEGER NOT NULL CHECK(source_deleted IN (0,1)),
	extensions TEXT NOT NULL CHECK(json_valid(extensions)),
	PRIMARY KEY(instance_id, session_id, message_id, id),
	FOREIGN KEY(instance_id, session_id, message_id)
		REFERENCES message(instance_id, session_id, id) ON DELETE CASCADE
);
CREATE TABLE checkpoint (
	instance_id TEXT NOT NULL REFERENCES instance(id),
	stream TEXT NOT NULL CHECK(stream <> ''), cursor TEXT NOT NULL CHECK(cursor <> ''),
	PRIMARY KEY(instance_id, stream)
);
CREATE TABLE purged_session (
	instance_id TEXT NOT NULL REFERENCES instance(id),
	session_id TEXT NOT NULL CHECK(session_id <> ''),
	PRIMARY KEY(instance_id, session_id)
);
CREATE TABLE change_outbox (
	sequence INTEGER PRIMARY KEY AUTOINCREMENT,
	instance_id TEXT NOT NULL REFERENCES instance(id), session_id TEXT NOT NULL,
	revision INTEGER NOT NULL,
	kind TEXT NOT NULL CHECK(kind IN ('updated', 'purged'))
);
`, `
CREATE TABLE source_state (
	instance_id TEXT NOT NULL REFERENCES instance(id),
	key TEXT NOT NULL CHECK(key <> ''),
	value TEXT NOT NULL,
	PRIMARY KEY(instance_id, key)
);
`, `
ALTER TABLE session ADD COLUMN parent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN project_id TEXT NOT NULL DEFAULT '';
ALTER TABLE message ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE message ADD COLUMN cost REAL NOT NULL DEFAULT 0;
ALTER TABLE message ADD COLUMN tokens_input INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message ADD COLUMN tokens_output INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message ADD COLUMN tokens_reasoning INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message ADD COLUMN tokens_cache_read INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message ADD COLUMN tokens_cache_write INTEGER NOT NULL DEFAULT 0;
ALTER TABLE message ADD COLUMN finish TEXT NOT NULL DEFAULT '';
ALTER TABLE message ADD COLUMN has_error INTEGER NOT NULL DEFAULT 0 CHECK(has_error IN (0,1));
ALTER TABLE message ADD COLUMN error_name TEXT NOT NULL DEFAULT '';
CREATE INDEX message_created ON message(created_at);
CREATE INDEX message_model ON message(instance_id, model, created_at);
CREATE INDEX session_parent ON session(instance_id, parent_id);
CREATE INDEX session_project ON session(instance_id, project_id);
`, `
ALTER TABLE message ADD COLUMN agent TEXT NOT NULL DEFAULT '';
CREATE INDEX message_role ON message(instance_id, role, created_at);
CREATE INDEX session_created ON session(instance_id, created_at);
`, `
CREATE TABLE analytics_message (
	instance_id TEXT NOT NULL, session_id TEXT NOT NULL, id TEXT NOT NULL,
	time_created INTEGER NOT NULL, settled INTEGER NOT NULL,
	data TEXT NOT NULL CHECK(json_valid(data)),
	PRIMARY KEY(instance_id,session_id,id),
	FOREIGN KEY(instance_id,session_id) REFERENCES session(instance_id,id) ON DELETE CASCADE
);
CREATE INDEX analytics_message_time ON analytics_message(instance_id,time_created);
CREATE INDEX analytics_message_session ON analytics_message(instance_id,session_id,time_created,id);
CREATE INDEX analytics_message_role ON analytics_message(instance_id,json_extract(data,'$.role'),time_created);
CREATE TABLE analytics_part (
	instance_id TEXT NOT NULL, session_id TEXT NOT NULL, message_id TEXT NOT NULL, id TEXT NOT NULL,
	data TEXT NOT NULL CHECK(json_valid(data)),
	PRIMARY KEY(instance_id,session_id,message_id,id),
	FOREIGN KEY(instance_id,session_id) REFERENCES session(instance_id,id) ON DELETE CASCADE
);
CREATE INDEX analytics_part_message ON analytics_part(instance_id,message_id);
`, analyticsSummarySchema, analyticsIdentitySchema, conversationSchema, sessionSubagentSchema, projectsCacheSchema, sidebarSchema, sidebarStreamRepair, sidebarAttentionSchema, analyticsIncrementalSchema, preparationSchema, contextTokensSchema, sidebarBackgroundSchema, sidebarAttentionTerminalRepair, analyticsDashboardSchema, retirePurgedSessionSchema, sidebarBackgroundCompletionSchema, sidebarGlobalRecencySchema, sidebarDirectoryRecencySchema, searchIndexSchema, rawReplaySchema, rawSweepProgressSchema, outboxRetentionSchema, sidebarModelSchema, reportedUsageSchema, sessionPlanSchema, sessionCompactionSchema, retryIndexSchema, toolSweepSchema,
	// v34 repairs stores where an early v32 build installed only tool_sweep_progress.
	retryIndexSchema,
	// v35 keys session observations by Ocman session ID.
	sessionObservationKeySchema,
	// v36 indexes text with an early NUL.
	searchIndexNULSchema,
	// v37 stores each session's message count.
	sessionMessagesSchema,
}

// A sparse covering index keeps analytics independent of part text and extensions.
const retryIndexSchema = `CREATE INDEX IF NOT EXISTS analytics_retry_events ON part(instance_id,session_id,message_id) WHERE source_deleted=0 AND kind='retry';`

// Sparse conflict markers make strict reader validation independent of history
// size. Triggers keep them atomic through refreshes, cascade purges and repairs.
// Markers include retained/deleted sources; readers check active selected owners.
// A message marker alone does not imply corruption: native subagent transcripts
// can reuse a parent's API message ID in a different session.
const analyticsIdentitySchema = `
CREATE TABLE analytics_conflict (kind TEXT NOT NULL,id TEXT NOT NULL,PRIMARY KEY(kind,id)) WITHOUT ROWID;
INSERT INTO analytics_conflict SELECT 'session',id FROM analytics_session GROUP BY id HAVING count(*)>1;
INSERT INTO analytics_conflict SELECT 'message',id FROM analytics_fact GROUP BY id HAVING count(*)>1;
CREATE TRIGGER analytics_session_insert AFTER INSERT ON analytics_session BEGIN
 INSERT OR IGNORE INTO analytics_conflict SELECT 'session',NEW.id
 WHERE EXISTS(SELECT 1 FROM analytics_session WHERE id=NEW.id LIMIT 1 OFFSET 1);
END;
CREATE TRIGGER analytics_session_delete AFTER DELETE ON analytics_session BEGIN
 DELETE FROM analytics_conflict WHERE kind='session' AND id=OLD.id
 AND NOT EXISTS(SELECT 1 FROM analytics_session WHERE id=OLD.id LIMIT 1 OFFSET 1);
END;
CREATE TRIGGER analytics_fact_insert AFTER INSERT ON analytics_fact BEGIN
 INSERT OR IGNORE INTO analytics_conflict SELECT 'message',NEW.id
 WHERE EXISTS(SELECT 1 FROM analytics_fact WHERE id=NEW.id LIMIT 1 OFFSET 1);
END;
CREATE TRIGGER analytics_fact_delete AFTER DELETE ON analytics_fact BEGIN
 DELETE FROM analytics_conflict WHERE kind='message' AND id=OLD.id
 AND NOT EXISTS(SELECT 1 FROM analytics_fact WHERE id=OLD.id LIMIT 1 OFFSET 1);
END;
`

const analyticsIncrementalSchema = `
ALTER TABLE analytics_session ADD COLUMN is_subagent INTEGER NOT NULL DEFAULT 0 CHECK(is_subagent IN (0,1));
UPDATE analytics_session SET is_subagent=(SELECT s.is_subagent FROM session s WHERE s.instance_id=analytics_session.instance_id AND s.id=analytics_session.id);
CREATE INDEX analytics_fact_hour ON analytics_fact(instance_id,session_id,(time_created/3600000)*3600000);
`

// A stored count spares the projects index one lookup per session.
const sessionMessagesSchema = `
ALTER TABLE analytics_session ADD COLUMN messages INTEGER NOT NULL DEFAULT 0;
UPDATE analytics_session SET messages=(SELECT count(*) FROM analytics_fact f WHERE f.instance_id=analytics_session.instance_id AND f.session_id=analytics_session.id);
`

// Restore current-request context from retained messages. Older compact
// projections kept only turn-wide token totals, which are not context sizes.
const contextTokensSchema = `
UPDATE analytics_message AS a
SET data=json_set(a.data,'$.contextTokens',COALESCE(
	json_extract(m.extensions,'$.metadata.contextTokens'),
	json_extract(m.extensions,'$.contextTokens')))
FROM message AS m
WHERE m.instance_id=a.instance_id AND m.session_id=a.session_id AND m.id=a.id
	AND COALESCE(json_extract(m.extensions,'$.metadata.contextTokens'),
		json_extract(m.extensions,'$.contextTokens'))>=0;
`

// retirePurgedSessionSchema drops a table no release ever wrote: statev2 has
// no purge operation. change_outbox keeps its 'purged' kind check because
// rebuilding the outbox would rewrite every commit row for no benefit.
const retirePurgedSessionSchema = `DROP TABLE IF EXISTS purged_session;`

const sidebarSelect = `SELECT s.instance_id,s.id,s.title,s.directory,s.project_id,s.parent_id,
 s.created_at,max(s.updated_at,COALESCE(m.created_at,0)),COALESCE(m.created_at,0),s.source_deleted,s.is_subagent,
 COALESCE(json_extract(s.extensions,'$.SourceChild'),s.parent_id!=''),
 COALESCE(json_extract(s.extensions,'$.ProjectDirectory'),''),
 COALESCE(json_extract(s.extensions,'$.InferredStatus'),''),
 COALESCE(m.role,''),COALESCE(m.finish,''),COALESCE(NULLIF(m.error_name,''),CASE WHEN m.has_error=1 THEN 'error' ELSE '' END)
 FROM session s LEFT JOIN message m ON m.instance_id=s.instance_id AND m.session_id=s.id AND m.id=(
 SELECT id FROM message WHERE instance_id=s.instance_id AND session_id=s.id AND source_deleted=0 AND conversation_visible=1 ORDER BY position DESC,id DESC LIMIT 1)`

const sidebarSchema = `
CREATE TABLE session_sidebar (
 instance_id TEXT NOT NULL,id TEXT NOT NULL,title TEXT NOT NULL,directory TEXT NOT NULL,
 project_id TEXT NOT NULL,parent_id TEXT NOT NULL,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,
 last_message_at INTEGER NOT NULL,source_deleted INTEGER NOT NULL,is_subagent INTEGER NOT NULL,
 source_child INTEGER NOT NULL,project_directory TEXT NOT NULL,inferred_status TEXT NOT NULL,
 last_role TEXT NOT NULL,last_finish TEXT NOT NULL,last_error TEXT NOT NULL,
 PRIMARY KEY(instance_id,id),FOREIGN KEY(instance_id,id) REFERENCES session(instance_id,id) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX sidebar_recency ON session_sidebar(instance_id,updated_at DESC,id);
CREATE INDEX sidebar_directory ON session_sidebar(instance_id,directory,updated_at DESC,id);
CREATE TRIGGER sidebar_source_deleted AFTER UPDATE OF source_deleted ON session BEGIN
 UPDATE session_sidebar SET source_deleted=NEW.source_deleted WHERE instance_id=NEW.instance_id AND id=NEW.id;
END;
CREATE INDEX message_unread_range ON message(instance_id,session_id,source_deleted,created_at);
CREATE TABLE sidebar_branch (
 owner_id TEXT NOT NULL,directory TEXT NOT NULL,branch TEXT NOT NULL,observed_at INTEGER NOT NULL,
 PRIMARY KEY(owner_id,directory)
) WITHOUT ROWID;
CREATE TABLE sidebar_connection (
 owner_id TEXT NOT NULL,platform TEXT NOT NULL,source_key TEXT NOT NULL,generation TEXT NOT NULL,expires_at INTEGER NOT NULL,
 PRIMARY KEY(owner_id,platform,source_key)
) WITHOUT ROWID;
CREATE TABLE sidebar_observation (
 owner_id TEXT NOT NULL,platform TEXT NOT NULL,source_key TEXT NOT NULL,native_id TEXT NOT NULL,
 generation TEXT NOT NULL,status TEXT NOT NULL,resets_at INTEGER NOT NULL,pending_permission INTEGER NOT NULL,pending_question INTEGER NOT NULL,
 PRIMARY KEY(owner_id,platform,source_key,native_id)
) WITHOUT ROWID;
INSERT INTO session_sidebar ` + sidebarSelect + `;`

// v11 was deployed before stream deltas maintained the projection. Rebuild
// only derived browsing rows; retained history and checkpoints are untouched.
const sidebarStreamRepair = `DELETE FROM session_sidebar;
INSERT INTO session_sidebar ` + sidebarSelect + `;`

const sidebarBackgroundSchema = `
ALTER TABLE sidebar_observation ADD COLUMN background_tasks INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sidebar_observation ADD COLUMN background_services INTEGER NOT NULL DEFAULT 0;
`

// Browser pages span instances. The per-instance recency index cannot satisfy
// their global order, forcing every retained row through joins and a temp sort.
const sidebarGlobalRecencySchema = `CREATE INDEX IF NOT EXISTS sidebar_global_recency ON session_sidebar(updated_at DESC,id);`

// Directory pages span instances, so the instance-prefixed directory index
// cannot stream their shared recency order without scanning unrelated history.
const sidebarDirectoryRecencySchema = `CREATE INDEX IF NOT EXISTS sidebar_directory_recency ON session_sidebar(directory,updated_at DESC,id);`
