package guiapp

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	_ "modernc.org/sqlite"
)

// guiapp_misc_stores_sqlite.go consolidates 4 previously scattered JSON files
// (bubao_incidents.json, bubao_patrol_state.json, bot_files_saved.json,
// bot_relay_files.json) into pure-relational SQLite tables with automatic
// one-time migration from legacy .json files (zero JSON blob columns).

const guiappMiscStoresSchema = `
CREATE TABLE IF NOT EXISTS bubao_incidents (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT '',
	target TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	first_at TEXT NOT NULL DEFAULT '',
	last_at TEXT NOT NULL DEFAULT '',
	resolved_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bubao_incidents_status ON bubao_incidents(status, last_at);

CREATE TABLE IF NOT EXISTS bubao_patrol_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last_slot TEXT NOT NULL DEFAULT '',
	day TEXT NOT NULL DEFAULT '',
	model_calls INTEGER NOT NULL DEFAULT 0,
	last_asked_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS bubao_patrol_observations (
	seq INTEGER PRIMARY KEY,
	observation TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bubao_patrol_suggestions (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	goal TEXT NOT NULL DEFAULT '',
	project_name TEXT NOT NULL DEFAULT '',
	project_path TEXT NOT NULL DEFAULT '',
	task_id TEXT NOT NULL DEFAULT '',
	task_path TEXT NOT NULL DEFAULT '',
	task_name TEXT NOT NULL DEFAULT '',
	command TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	result TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS bot_saved_files (
	ref TEXT PRIMARY KEY,
	local_path TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bot_relay_files (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	bot_id TEXT NOT NULL DEFAULT '',
	bot_name TEXT NOT NULL DEFAULT '',
	run_id TEXT NOT NULL DEFAULT '',
	direction TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	local_path TEXT NOT NULL DEFAULT '',
	remote TEXT NOT NULL DEFAULT '',
	size INTEGER NOT NULL DEFAULT 0,
	done INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL DEFAULT '',
	error_text TEXT NOT NULL DEFAULT '',
	at TEXT NOT NULL DEFAULT '',
	missing INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_bot_relay_files_bot_seq ON bot_relay_files(bot_id, seq);

CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_settings (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	enabled INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	version INTEGER NOT NULL DEFAULT 1,
	machine_id TEXT NOT NULL DEFAULT '',
	last_reconcile_at TEXT NOT NULL DEFAULT '',
	last_sync_at TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	last_error_at TEXT NOT NULL DEFAULT '',
	pending_push INTEGER NOT NULL DEFAULT 0,
	pending_delete INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_mappings (
	local_id TEXT PRIMARY KEY,
	cloud_id TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT '',
	pushed_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_holds (
	local_id TEXT PRIMARY KEY,
	content_hash TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS knowledge_cloud_sync_tombstones (
	cloud_id TEXT PRIMARY KEY,
	local_id TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS aux_migrations (
	name TEXT PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS cloud_srv_nodes (
	seq INTEGER NOT NULL,
	node_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	host TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	user_name TEXT NOT NULL DEFAULT '',
	host_key TEXT NOT NULL DEFAULT '',
	hub_url TEXT NOT NULL DEFAULT '',
	task_path TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS schedule_dispatch_bindings (
	task_id TEXT PRIMARY KEY,
	channel_scope TEXT NOT NULL DEFAULT '',
	destination_id TEXT NOT NULL DEFAULT '',
	principal_id TEXT NOT NULL DEFAULT '',
	bound_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS skill_upload_queue_items (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	skill_name TEXT NOT NULL DEFAULT '',
	skill_dir TEXT NOT NULL DEFAULT '',
	local_hash TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	runtime_status TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	submission_id TEXT NOT NULL DEFAULT '',
	quality_score INTEGER NOT NULL DEFAULT 0,
	require_runtime INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS skill_upload_queue_targets (
	item_id TEXT NOT NULL,
	target_key TEXT NOT NULL,
	target_val TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (item_id, target_key)
);

CREATE TABLE IF NOT EXISTS bot_nodes (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	host TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	user_name TEXT NOT NULL DEFAULT '',
	host_key TEXT NOT NULL DEFAULT '',
	can_sudo INTEGER NOT NULL DEFAULT 0,
	with_srv INTEGER NOT NULL DEFAULT 0,
	srv_source TEXT NOT NULL DEFAULT '',
	srv_version TEXT NOT NULL DEFAULT '',
	hub_url TEXT NOT NULL DEFAULT '',
	is_public INTEGER NOT NULL DEFAULT 0,
	public_url TEXT NOT NULL DEFAULT '',
	node_id TEXT NOT NULL DEFAULT '',
	admin_user TEXT NOT NULL DEFAULT '',
	admin_ready INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	task_path TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	job_started_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS desktop_nodes (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	mode TEXT NOT NULL DEFAULT '',
	host TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	user_name TEXT NOT NULL DEFAULT '',
	host_key TEXT NOT NULL DEFAULT '',
	deploy_dir TEXT NOT NULL DEFAULT '',
	desktopd_port INTEGER NOT NULL DEFAULT 0,
	desktopd_addr TEXT NOT NULL DEFAULT '',
	desktopd_url TEXT NOT NULL DEFAULT '',
	token TEXT NOT NULL DEFAULT '',
	hub_url TEXT NOT NULL DEFAULT '',
	node_id TEXT NOT NULL DEFAULT '',
	server_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	task_path TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	with_srv INTEGER NOT NULL DEFAULT 0,
	srv_token_set INTEGER NOT NULL DEFAULT 0,
	last_kind TEXT NOT NULL DEFAULT '',
	last_result TEXT NOT NULL DEFAULT '',
	last_at TEXT NOT NULL DEFAULT '',
	job_started_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS hub_deploys (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	host TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	user_name TEXT NOT NULL DEFAULT '',
	host_key TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	public_url TEXT NOT NULL DEFAULT '',
	center_urls TEXT NOT NULL DEFAULT '',
	admin_user TEXT NOT NULL DEFAULT '',
	admin_password TEXT NOT NULL DEFAULT '',
	hub_id TEXT NOT NULL DEFAULT '',
	pending INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	task_path TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	job_started_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS local_acp_targets (
	seq INTEGER NOT NULL,
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT '',
	builtin INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 0,
	command TEXT NOT NULL DEFAULT '',
	cwd TEXT NOT NULL DEFAULT '',
	allow_cloud_bots INTEGER NOT NULL DEFAULT 0,
	auto_approve INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS local_acp_target_args (
	target_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	arg_val TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (target_id, seq)
);

CREATE TABLE IF NOT EXISTS local_acp_target_env (
	target_id TEXT NOT NULL,
	env_key TEXT NOT NULL,
	env_val TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (target_id, env_key)
);

CREATE TABLE IF NOT EXISTS local_acp_target_roots (
	target_id TEXT NOT NULL,
	seq INTEGER NOT NULL,
	root_path TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (target_id, seq)
);

CREATE TABLE IF NOT EXISTS local_acp_dismissed_ids (
	id TEXT PRIMARY KEY
);
`

var (
	guiappMiscDBMu   sync.Mutex
	guiappMiscDBPool = map[string]*sql.DB{}
)

func openGuiappMiscDB(dir string) (*sql.DB, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, os.ErrInvalid
	}
	dbPath := filepath.Clean(filepath.Join(dir, "guiapp_aux_state.db"))
	guiappMiscDBMu.Lock()
	defer guiappMiscDBMu.Unlock()
	if !testing.Testing() {
		if db, ok := guiappMiscDBPool[dbPath]; ok && db != nil {
			return db, nil
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(guiappMiscStoresSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !testing.Testing() {
		guiappMiscDBPool[dbPath] = db
	}
	return db, nil
}

// --- bubao_incidents ---

func readBubaoIncidentsSQLite(db *sql.DB) ([]BubaoIncident, error) {
	rows, err := db.Query(`SELECT id, kind, target, title, detail, status, attempts, first_at, last_at, resolved_at FROM bubao_incidents ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BubaoIncident
	for rows.Next() {
		var it BubaoIncident
		if err := rows.Scan(&it.ID, &it.Kind, &it.Target, &it.Title, &it.Detail, &it.Status, &it.Attempts, &it.FirstAt, &it.LastAt, &it.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func writeBubaoIncidentsSQLite(db *sql.DB, items []BubaoIncident) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bubao_incidents`); err != nil {
		return err
	}
	if len(items) > 0 {
		stmt, err := tx.Prepare(`INSERT OR REPLACE INTO bubao_incidents(seq, id, kind, target, title, detail, status, attempts, first_at, last_at, resolved_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, it := range items {
			if _, err := stmt.Exec(i, it.ID, it.Kind, it.Target, it.Title, it.Detail, it.Status, it.Attempts, it.FirstAt, it.LastAt, it.ResolvedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// --- bubao_patrol_state ---

func readBubaoPatrolStateSQLite(db *sql.DB) (bubaoPatrolState, error) {
	var st bubaoPatrolState
	_ = db.QueryRow(`SELECT last_slot, day, model_calls, last_asked_at FROM bubao_patrol_meta WHERE id = 1`).Scan(
		&st.LastSlot, &st.Day, &st.ModelCalls, &st.LastAskedAt)
	oRows, err := db.Query(`SELECT observation FROM bubao_patrol_observations ORDER BY seq ASC`)
	if err != nil {
		return st, err
	}
	for oRows.Next() {
		var obs string
		if err := oRows.Scan(&obs); err == nil {
			st.Observations = append(st.Observations, obs)
		}
	}
	_ = oRows.Close()

	sRows, err := db.Query(`SELECT id, kind, name, goal, project_name, project_path, task_id, task_path, task_name, command, status, result, created_at FROM bubao_patrol_suggestions ORDER BY seq ASC`)
	if err != nil {
		return st, err
	}
	for sRows.Next() {
		var sug BubaoPatrolSuggestion
		if err := sRows.Scan(&sug.ID, &sug.Kind, &sug.Name, &sug.Goal, &sug.ProjectName, &sug.ProjectPath,
			&sug.TaskID, &sug.TaskPath, &sug.TaskName, &sug.Command, &sug.Status, &sug.Result, &sug.CreatedAt); err == nil {
			st.Suggestions = append(st.Suggestions, sug)
		}
	}
	_ = sRows.Close()
	return st, nil
}

func writeBubaoPatrolStateSQLite(db *sql.DB, st bubaoPatrolState) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO bubao_patrol_meta(id, last_slot, day, model_calls, last_asked_at) VALUES(1,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET last_slot=excluded.last_slot, day=excluded.day, model_calls=excluded.model_calls, last_asked_at=excluded.last_asked_at`,
		st.LastSlot, st.Day, st.ModelCalls, st.LastAskedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_patrol_observations`); err != nil {
		return err
	}
	if len(st.Observations) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO bubao_patrol_observations(seq, observation) VALUES(?,?)`)
		if err != nil {
			return err
		}
		for i, obs := range st.Observations {
			if _, err := stmt.Exec(i, obs); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	if _, err := tx.Exec(`DELETE FROM bubao_patrol_suggestions`); err != nil {
		return err
	}
	if len(st.Suggestions) > 0 {
		stmt, err := tx.Prepare(`INSERT OR REPLACE INTO bubao_patrol_suggestions(
			seq, id, kind, name, goal, project_name, project_path, task_id, task_path, task_name, command, status, result, created_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, sug := range st.Suggestions {
			if _, err := stmt.Exec(i, sug.ID, sug.Kind, sug.Name, sug.Goal, sug.ProjectName, sug.ProjectPath,
				sug.TaskID, sug.TaskPath, sug.TaskName, sug.Command, sug.Status, sug.Result, sug.CreatedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// --- bot_saved_files ---

func readBotSavedFilesSQLite(db *sql.DB) (map[string]string, error) {
	rows, err := db.Query(`SELECT ref, local_path FROM bot_saved_files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var ref, path string
		if err := rows.Scan(&ref, &path); err != nil {
			return nil, err
		}
		out[ref] = path
	}
	return out, rows.Err()
}

func upsertBotSavedFileSQLite(db *sql.DB, ref, path string) error {
	_, err := db.Exec(`INSERT INTO bot_saved_files(ref, local_path) VALUES(?,?) ON CONFLICT(ref) DO UPDATE SET local_path=excluded.local_path`, ref, path)
	return err
}

func writeBotSavedFilesSQLite(db *sql.DB, idx map[string]string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bot_saved_files`); err != nil {
		return err
	}
	if len(idx) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO bot_saved_files(ref, local_path) VALUES(?,?)`)
		if err != nil {
			return err
		}
		for ref, p := range idx {
			if _, err := stmt.Exec(ref, p); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// --- bot_relay_files ---

func readBotRelayFilesSQLite(db *sql.DB) ([]DesktopBotRelayFile, error) {
	rows, err := db.Query(`SELECT id, bot_id, bot_name, run_id, direction, name, local_path, remote, size, done, state, error_text, at, missing FROM bot_relay_files ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DesktopBotRelayFile
	for rows.Next() {
		var it DesktopBotRelayFile
		var missing int
		if err := rows.Scan(&it.ID, &it.BotID, &it.BotName, &it.RunID, &it.Direction, &it.Name,
			&it.LocalPath, &it.Remote, &it.Size, &it.Done, &it.State, &it.Error, &it.At, &missing); err != nil {
			return nil, err
		}
		it.Missing = missing != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

func writeBotRelayFilesSQLite(db *sql.DB, items []DesktopBotRelayFile) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bot_relay_files`); err != nil {
		return err
	}
	if len(items) > 0 {
		stmt, err := tx.Prepare(`INSERT OR REPLACE INTO bot_relay_files(
			seq, id, bot_id, bot_name, run_id, direction, name, local_path, remote, size, done, state, error_text, at, missing
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, it := range items {
			missing := 0
			if it.Missing {
				missing = 1
			}
			if _, err := stmt.Exec(i, it.ID, it.BotID, it.BotName, it.RunID, it.Direction, it.Name,
				it.LocalPath, it.Remote, it.Size, it.Done, it.State, it.Error, it.At, missing); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// --- knowledge_cloud_sync ---

func formatAuxTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseAuxTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Time{}
}

func readKnowledgeCloudSyncSettingsSQLite(db *sql.DB) (knowledgeCloudSyncSettings, bool) {
	var enabled int
	if err := db.QueryRow(`SELECT enabled FROM knowledge_cloud_sync_settings WHERE id = 1`).Scan(&enabled); err != nil {
		return knowledgeCloudSyncSettings{Enabled: true}, false
	}
	return knowledgeCloudSyncSettings{Enabled: enabled != 0}, true
}

func writeKnowledgeCloudSyncSettingsSQLite(db *sql.DB, s knowledgeCloudSyncSettings) error {
	v := 0
	if s.Enabled {
		v = 1
	}
	_, err := db.Exec(`INSERT INTO knowledge_cloud_sync_settings(id, enabled) VALUES(1, ?) ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled`, v)
	return err
}

func readKnowledgeCloudSyncStateSQLite(db *sql.DB) (knowledgeCloudSyncState, error) {
	st := knowledgeCloudSyncState{
		Version:  knowledgeCloudSyncStateVersion,
		Mappings: map[string]knowledgeCloudMapping{},
	}
	var lastRec, lastSync, lastErrAt string
	_ = db.QueryRow(`SELECT version, machine_id, last_reconcile_at, last_sync_at, last_error, last_error_at, pending_push, pending_delete FROM knowledge_cloud_sync_meta WHERE id = 1`).Scan(
		&st.Version, &st.MachineID, &lastRec, &lastSync, &st.LastError, &lastErrAt, &st.PendingPush, &st.PendingDelete)
	if st.Version == 0 {
		st.Version = knowledgeCloudSyncStateVersion
	}
	st.LastReconcileAt = parseAuxTime(lastRec)
	st.LastSyncAt = parseAuxTime(lastSync)
	st.LastErrorAt = parseAuxTime(lastErrAt)

	mRows, err := db.Query(`SELECT local_id, cloud_id, content_hash, pushed_at FROM knowledge_cloud_sync_mappings`)
	if err != nil {
		return st, err
	}
	for mRows.Next() {
		var localID, pushedAt string
		var m knowledgeCloudMapping
		if err := mRows.Scan(&localID, &m.CloudID, &m.ContentHash, &pushedAt); err == nil {
			m.PushedAt = parseAuxTime(pushedAt)
			st.Mappings[localID] = m
		}
	}
	_ = mRows.Close()

	hRows, err := db.Query(`SELECT local_id, content_hash FROM knowledge_cloud_sync_holds`)
	if err != nil {
		return st, err
	}
	for hRows.Next() {
		var localID, hash string
		if err := hRows.Scan(&localID, &hash); err == nil {
			if st.Holds == nil {
				st.Holds = map[string]knowledgeCloudHold{}
			}
			st.Holds[localID] = knowledgeCloudHold{ContentHash: hash}
		}
	}
	_ = hRows.Close()

	tRows, err := db.Query(`SELECT cloud_id, local_id, content_hash FROM knowledge_cloud_sync_tombstones`)
	if err != nil {
		return st, err
	}
	for tRows.Next() {
		var cloudID, localID, hash string
		if err := tRows.Scan(&cloudID, &localID, &hash); err == nil {
			if st.LastCloud == nil {
				st.LastCloud = map[string]knowledgeCloudTombstone{}
			}
			st.LastCloud[cloudID] = knowledgeCloudTombstone{LocalID: localID, ContentHash: hash}
		}
	}
	_ = tRows.Close()
	return st, nil
}

func writeKnowledgeCloudSyncStateSQLite(db *sql.DB, st knowledgeCloudSyncState) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO knowledge_cloud_sync_meta(
		id, version, machine_id, last_reconcile_at, last_sync_at, last_error, last_error_at, pending_push, pending_delete
	) VALUES(1,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		version=excluded.version, machine_id=excluded.machine_id,
		last_reconcile_at=excluded.last_reconcile_at, last_sync_at=excluded.last_sync_at,
		last_error=excluded.last_error, last_error_at=excluded.last_error_at,
		pending_push=excluded.pending_push, pending_delete=excluded.pending_delete`,
		knowledgeCloudSyncStateVersion, st.MachineID,
		formatAuxTime(st.LastReconcileAt), formatAuxTime(st.LastSyncAt),
		st.LastError, formatAuxTime(st.LastErrorAt), st.PendingPush, st.PendingDelete); err != nil {
		return err
	}
	for _, stmt := range []string{
		`DELETE FROM knowledge_cloud_sync_mappings`,
		`DELETE FROM knowledge_cloud_sync_holds`,
		`DELETE FROM knowledge_cloud_sync_tombstones`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if len(st.Mappings) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO knowledge_cloud_sync_mappings(local_id, cloud_id, content_hash, pushed_at) VALUES(?,?,?,?)`)
		if err != nil {
			return err
		}
		for lid, m := range st.Mappings {
			if _, err := stmt.Exec(lid, m.CloudID, m.ContentHash, formatAuxTime(m.PushedAt)); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	if len(st.Holds) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO knowledge_cloud_sync_holds(local_id, content_hash) VALUES(?,?)`)
		if err != nil {
			return err
		}
		for lid, h := range st.Holds {
			if _, err := stmt.Exec(lid, h.ContentHash); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	if len(st.LastCloud) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO knowledge_cloud_sync_tombstones(cloud_id, local_id, content_hash) VALUES(?,?,?)`)
		if err != nil {
			return err
		}
		for cid, tb := range st.LastCloud {
			if _, err := stmt.Exec(cid, tb.LocalID, tb.ContentHash); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

func auxMigratedOnce(db *sql.DB, name string) bool {
	var found int
	return db.QueryRow(`SELECT 1 FROM aux_migrations WHERE name = ?`, name).Scan(&found) == nil
}

func markAuxMigrated(db *sql.DB, name string) {
	_, _ = db.Exec(`INSERT OR IGNORE INTO aux_migrations(name) VALUES(?)`, name)
}

// ── CloudSrvNodes ────────────────────────────────────────────────────────────

func loadCloudSrvNodesSQLite(dataDir, legacyJSONPath string) ([]CloudSrvNodeRecord, error) {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return nil, err
	}
	if legacyJSONPath != "" {
		if raw, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(raw) > 0 {
			var file cloudSrvNodesFileBody
			if json.Unmarshal(raw, &file) == nil && len(file.Nodes) > 0 {
				if serr := saveCloudSrvNodesSQLite(dataDir, file.Nodes); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT node_id, name, host, port, user_name, host_key, hub_url, task_path, created_at, updated_at
		FROM cloud_srv_nodes ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CloudSrvNodeRecord
	for rows.Next() {
		var r CloudSrvNodeRecord
		if err := rows.Scan(&r.NodeID, &r.Name, &r.Host, &r.Port, &r.User, &r.HostKey, &r.HubURL, &r.TaskPath, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func saveCloudSrvNodesSQLite(dataDir string, records []CloudSrvNodeRecord) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM cloud_srv_nodes`); err != nil {
		return err
	}
	if len(records) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO cloud_srv_nodes(seq, node_id, name, host, port, user_name, host_key, hub_url, task_path, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, r := range records {
			if _, err := stmt.Exec(i, r.NodeID, r.Name, r.Host, r.Port, r.User, r.HostKey, r.HubURL, r.TaskPath, r.CreatedAt, r.UpdatedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// ── ScheduleDispatchBindings ─────────────────────────────────────────────────

func loadScheduleDispatchBindingsSQLite(dataDir, legacyJSONPath string) (map[string]scheduleDispatchBinding, error) {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return nil, err
	}
	if legacyJSONPath != "" {
		if data, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(data) > 0 {
			var loaded map[string]scheduleDispatchBinding
			if json.Unmarshal(data, &loaded) == nil && len(loaded) > 0 {
				if serr := saveScheduleDispatchBindingsSQLite(dataDir, loaded); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT task_id, channel_scope, destination_id, principal_id, bound_at FROM schedule_dispatch_bindings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]scheduleDispatchBinding)
	for rows.Next() {
		var b scheduleDispatchBinding
		var boundAt string
		if err := rows.Scan(&b.TaskID, &b.ChannelScope, &b.DestinationID, &b.PrincipalID, &boundAt); err != nil {
			return nil, err
		}
		b.BoundAt = parseAuxTime(boundAt)
		out[b.TaskID] = b
	}
	return out, rows.Err()
}

func saveScheduleDispatchBindingsSQLite(dataDir string, bindings map[string]scheduleDispatchBinding) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM schedule_dispatch_bindings`); err != nil {
		return err
	}
	if len(bindings) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO schedule_dispatch_bindings(task_id, channel_scope, destination_id, principal_id, bound_at) VALUES(?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for taskID, b := range bindings {
			id := strings.TrimSpace(b.TaskID)
			if id == "" {
				id = strings.TrimSpace(taskID)
			}
			if _, err := stmt.Exec(id, b.ChannelScope, b.DestinationID, b.PrincipalID, formatAuxTime(b.BoundAt)); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// ── SkillUploadQueue ─────────────────────────────────────────────────────────

func loadSkillUploadQueueSQLite(dataDir, legacyJSONPath string) (skillUploadQueueFile, error) {
	var q skillUploadQueueFile
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return q, err
	}
	if legacyJSONPath != "" {
		if data, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(data) > 0 {
			var legacy skillUploadQueueFile
			if json.Unmarshal(data, &legacy) == nil && len(legacy.Items) > 0 {
				if serr := saveSkillUploadQueueSQLite(dataDir, legacy); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT id, skill_name, skill_dir, local_hash, reason, status, runtime_status,
		attempts, last_error, next_attempt_at, created_at, updated_at, submission_id, quality_score, require_runtime
		FROM skill_upload_queue_items ORDER BY seq ASC`)
	if err != nil {
		return q, err
	}
	defer rows.Close()
	byID := make(map[string]int)
	for rows.Next() {
		var item SkillUploadQueueItem
		var status, runtimeStatus string
		var reqRuntime int
		if err := rows.Scan(&item.ID, &item.SkillName, &item.SkillDir, &item.LocalHash, &item.Reason,
			&status, &runtimeStatus, &item.Attempts, &item.LastError, &item.NextAttemptAt,
			&item.CreatedAt, &item.UpdatedAt, &item.SubmissionID, &item.QualityScore, &reqRuntime); err != nil {
			return q, err
		}
		item.Status = skillUploadStatus(status)
		item.RuntimeStatus = agentruntime.JobStatus(runtimeStatus)
		item.RequireRuntime = reqRuntime != 0
		byID[item.ID] = len(q.Items)
		q.Items = append(q.Items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return q, err
	}
	_ = rows.Close()
	tRows, err := db.Query(`SELECT item_id, target_key, target_val FROM skill_upload_queue_targets`)
	if err != nil {
		return q, err
	}
	defer tRows.Close()
	for tRows.Next() {
		var itemID, k, v string
		if err := tRows.Scan(&itemID, &k, &v); err != nil {
			return q, err
		}
		if idx, ok := byID[itemID]; ok {
			if q.Items[idx].UploadedTargets == nil {
				q.Items[idx].UploadedTargets = make(map[string]string)
			}
			q.Items[idx].UploadedTargets[k] = v
		}
	}
	return q, tRows.Err()
}

func saveSkillUploadQueueSQLite(dataDir string, q skillUploadQueueFile) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM skill_upload_queue_targets`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM skill_upload_queue_items`); err != nil {
		return err
	}
	if len(q.Items) > 0 {
		itemStmt, err := tx.Prepare(`INSERT INTO skill_upload_queue_items(
			seq, id, skill_name, skill_dir, local_hash, reason, status, runtime_status,
			attempts, last_error, next_attempt_at, created_at, updated_at, submission_id, quality_score, require_runtime
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		targetStmt, err := tx.Prepare(`INSERT INTO skill_upload_queue_targets(item_id, target_key, target_val) VALUES(?,?,?)`)
		if err != nil {
			_ = itemStmt.Close()
			return err
		}
		for i, item := range q.Items {
			reqRuntime := 0
			if item.RequireRuntime {
				reqRuntime = 1
			}
			if _, err := itemStmt.Exec(i, item.ID, item.SkillName, item.SkillDir, item.LocalHash, item.Reason,
				string(item.Status), string(item.RuntimeStatus), item.Attempts, item.LastError, item.NextAttemptAt,
				item.CreatedAt, item.UpdatedAt, item.SubmissionID, item.QualityScore, reqRuntime); err != nil {
				_ = targetStmt.Close()
				_ = itemStmt.Close()
				return err
			}
			for k, v := range item.UploadedTargets {
				if _, err := targetStmt.Exec(item.ID, k, v); err != nil {
					_ = targetStmt.Close()
					_ = itemStmt.Close()
					return err
				}
			}
		}
		_ = targetStmt.Close()
		_ = itemStmt.Close()
	}
	return tx.Commit()
}

// Keep json import used for legacy one-time migration helpers in callers.
var _ = json.Unmarshal

func auxBoolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ── BotNodes ─────────────────────────────────────────────────────────────────

func loadBotNodesSQLite(dataDir, legacyJSONPath string) ([]BotNodeRecord, error) {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return nil, err
	}
	if legacyJSONPath != "" {
		if raw, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(strings.TrimSpace(string(raw))) > 0 {
			var legacy []BotNodeRecord
			if json.Unmarshal(raw, &legacy) == nil && len(legacy) > 0 {
				if serr := saveBotNodesSQLite(dataDir, legacy); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT id, name, host, port, user_name, host_key, can_sudo, with_srv,
		srv_source, srv_version, hub_url, is_public, public_url, node_id, admin_user, admin_ready,
		status, message, task_path, created_at, updated_at, job_started_at
		FROM bot_nodes ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotNodeRecord
	for rows.Next() {
		var r BotNodeRecord
		var canSudo, withSrv, isPublic, adminReady int
		if err := rows.Scan(&r.ID, &r.Name, &r.Host, &r.Port, &r.User, &r.HostKey,
			&canSudo, &withSrv, &r.SrvSource, &r.SrvVersion, &r.HubURL, &isPublic, &r.PublicURL,
			&r.NodeID, &r.AdminUser, &adminReady, &r.Status, &r.Message, &r.TaskPath,
			&r.CreatedAt, &r.UpdatedAt, &r.JobStartedAt); err != nil {
			return nil, err
		}
		r.CanSudo = canSudo != 0
		r.WithSrv = withSrv != 0
		r.Public = isPublic != 0
		r.AdminReady = adminReady != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func saveBotNodesSQLite(dataDir string, records []BotNodeRecord) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM bot_nodes`); err != nil {
		return err
	}
	if len(records) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO bot_nodes(
			seq, id, name, host, port, user_name, host_key, can_sudo, with_srv,
			srv_source, srv_version, hub_url, is_public, public_url, node_id, admin_user, admin_ready,
			status, message, task_path, created_at, updated_at, job_started_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, r := range records {
			if _, err := stmt.Exec(i, r.ID, r.Name, r.Host, r.Port, r.User, r.HostKey,
				auxBoolToInt(r.CanSudo), auxBoolToInt(r.WithSrv), r.SrvSource, r.SrvVersion,
				r.HubURL, auxBoolToInt(r.Public), r.PublicURL, r.NodeID, r.AdminUser,
				auxBoolToInt(r.AdminReady), r.Status, r.Message, r.TaskPath,
				r.CreatedAt, r.UpdatedAt, r.JobStartedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// ── DesktopNodes ─────────────────────────────────────────────────────────────

func loadDesktopNodesSQLite(dataDir, legacyJSONPath string) ([]DesktopNodeRecord, error) {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return nil, err
	}
	if legacyJSONPath != "" {
		if raw, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(raw) > 0 {
			var file struct {
				Nodes []DesktopNodeRecord `json:"nodes"`
			}
			if json.Unmarshal(raw, &file) == nil && len(file.Nodes) > 0 {
				if serr := saveDesktopNodesSQLite(dataDir, file.Nodes); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT id, name, mode, host, port, user_name, host_key, deploy_dir,
		desktopd_port, desktopd_addr, desktopd_url, token, hub_url, node_id, server_id,
		status, message, task_path, created_at, updated_at, with_srv, srv_token_set,
		last_kind, last_result, last_at, job_started_at
		FROM desktop_nodes ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DesktopNodeRecord
	for rows.Next() {
		var r DesktopNodeRecord
		var withSrv, srvTokenSet int
		if err := rows.Scan(&r.ID, &r.Name, &r.Mode, &r.Host, &r.Port, &r.User, &r.HostKey,
			&r.DeployDir, &r.DesktopdPort, &r.DesktopdAddr, &r.DesktopdURL, &r.Token,
			&r.HubURL, &r.NodeID, &r.ServerID, &r.Status, &r.Message, &r.TaskPath,
			&r.CreatedAt, &r.UpdatedAt, &withSrv, &srvTokenSet,
			&r.LastKind, &r.LastResult, &r.LastAt, &r.JobStartedAt); err != nil {
			return nil, err
		}
		r.WithSrv = withSrv != 0
		r.SrvTokenSet = srvTokenSet != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func saveDesktopNodesSQLite(dataDir string, records []DesktopNodeRecord) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM desktop_nodes`); err != nil {
		return err
	}
	if len(records) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO desktop_nodes(
			seq, id, name, mode, host, port, user_name, host_key, deploy_dir,
			desktopd_port, desktopd_addr, desktopd_url, token, hub_url, node_id, server_id,
			status, message, task_path, created_at, updated_at, with_srv, srv_token_set,
			last_kind, last_result, last_at, job_started_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, r := range records {
			if _, err := stmt.Exec(i, r.ID, r.Name, r.Mode, r.Host, r.Port, r.User, r.HostKey,
				r.DeployDir, r.DesktopdPort, r.DesktopdAddr, r.DesktopdURL, r.Token,
				r.HubURL, r.NodeID, r.ServerID, r.Status, r.Message, r.TaskPath,
				r.CreatedAt, r.UpdatedAt, auxBoolToInt(r.WithSrv), auxBoolToInt(r.SrvTokenSet),
				r.LastKind, r.LastResult, r.LastAt, r.JobStartedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

// ── HubDeploys ───────────────────────────────────────────────────────────────

func loadHubDeploysSQLite(dataDir, legacyJSONPath string) ([]HubDeployRecord, error) {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return nil, err
	}
	if legacyJSONPath != "" {
		if raw, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(strings.TrimSpace(string(raw))) > 0 {
			var legacy []HubDeployRecord
			if json.Unmarshal(raw, &legacy) == nil && len(legacy) > 0 {
				if serr := saveHubDeploysSQLite(dataDir, legacy); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT id, host, port, user_name, host_key, email, public_url, center_urls,
		admin_user, admin_password, hub_id, pending, status, message, task_path, created_at, updated_at, job_started_at
		FROM hub_deploys ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HubDeployRecord
	for rows.Next() {
		var r HubDeployRecord
		var pending int
		if err := rows.Scan(&r.ID, &r.Host, &r.Port, &r.User, &r.HostKey, &r.Email, &r.PublicURL,
			&r.CenterURLs, &r.AdminUser, &r.AdminPassword, &r.HubID, &pending, &r.Status,
			&r.Message, &r.TaskPath, &r.CreatedAt, &r.UpdatedAt, &r.JobStartedAt); err != nil {
			return nil, err
		}
		r.Pending = pending != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func saveHubDeploysSQLite(dataDir string, records []HubDeployRecord) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM hub_deploys`); err != nil {
		return err
	}
	if len(records) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO hub_deploys(
			seq, id, host, port, user_name, host_key, email, public_url, center_urls,
			admin_user, admin_password, hub_id, pending, status, message, task_path, created_at, updated_at, job_started_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, r := range records {
			if _, err := stmt.Exec(i, r.ID, r.Host, r.Port, r.User, r.HostKey, r.Email, r.PublicURL,
				r.CenterURLs, r.AdminUser, r.AdminPassword, r.HubID, auxBoolToInt(r.Pending),
				r.Status, r.Message, r.TaskPath, r.CreatedAt, r.UpdatedAt, r.JobStartedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}


// ── LocalACPTargets ──────────────────────────────────────────────────────────

func loadLocalACPTargetsFileSQLite(dataDir, legacyJSONPath string) (localACPTargetsFile, error) {
	var out localACPTargetsFile
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return out, err
	}
	if legacyJSONPath != "" {
		if raw, rerr := os.ReadFile(legacyJSONPath); rerr == nil && len(raw) > 0 {
			var legacy localACPTargetsFile
			if json.Unmarshal(raw, &legacy) == nil {
				if serr := saveLocalACPTargetsFileSQLite(dataDir, legacy); serr == nil {
					_ = os.Rename(legacyJSONPath, legacyJSONPath+".migrated")
				}
			}
		}
	}
	rows, err := db.Query(`SELECT id, name, kind, builtin, enabled, command, cwd, allow_cloud_bots, auto_approve
		FROM local_acp_targets ORDER BY seq ASC`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	byID := make(map[string]int)
	for rows.Next() {
		var t LocalACPTarget
		var builtin, enabled, allowCloud, autoApprove int
		if err := rows.Scan(&t.ID, &t.Name, &t.Kind, &builtin, &enabled, &t.Command, &t.Cwd, &allowCloud, &autoApprove); err != nil {
			return out, err
		}
		t.Builtin = builtin != 0
		t.Enabled = enabled != 0
		t.AllowCloudBots = allowCloud != 0
		t.AutoApprove = autoApprove != 0
		byID[t.ID] = len(out.Targets)
		out.Targets = append(out.Targets, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return out, err
	}
	_ = rows.Close()
	if argRows, err := db.Query(`SELECT target_id, arg_val FROM local_acp_target_args ORDER BY target_id ASC, seq ASC`); err == nil {
		for argRows.Next() {
			var tid, val string
			if argRows.Scan(&tid, &val) == nil {
				if idx, ok := byID[tid]; ok {
					out.Targets[idx].Args = append(out.Targets[idx].Args, val)
				}
			}
		}
		_ = argRows.Close()
	}
	if envRows, err := db.Query(`SELECT target_id, env_key, env_val FROM local_acp_target_env`); err == nil {
		for envRows.Next() {
			var tid, k, v string
			if envRows.Scan(&tid, &k, &v) == nil {
				if idx, ok := byID[tid]; ok {
					if out.Targets[idx].Env == nil {
						out.Targets[idx].Env = make(map[string]string)
					}
					out.Targets[idx].Env[k] = v
				}
			}
		}
		_ = envRows.Close()
	}
	if rootRows, err := db.Query(`SELECT target_id, root_path FROM local_acp_target_roots ORDER BY target_id ASC, seq ASC`); err == nil {
		for rootRows.Next() {
			var tid, root string
			if rootRows.Scan(&tid, &root) == nil {
				if idx, ok := byID[tid]; ok {
					out.Targets[idx].AllowedRoots = append(out.Targets[idx].AllowedRoots, root)
				}
			}
		}
		_ = rootRows.Close()
	}
	if disRows, err := db.Query(`SELECT id FROM local_acp_dismissed_ids ORDER BY id ASC`); err == nil {
		for disRows.Next() {
			var id string
			if disRows.Scan(&id) == nil {
				out.DismissedIDs = append(out.DismissedIDs, id)
			}
		}
		_ = disRows.Close()
	}
	out.Version = 1
	return out, nil
}

func saveLocalACPTargetsFileSQLite(dataDir string, file localACPTargetsFile) error {
	db, err := openGuiappMiscDB(dataDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM local_acp_target_args`,
		`DELETE FROM local_acp_target_env`,
		`DELETE FROM local_acp_target_roots`,
		`DELETE FROM local_acp_targets`,
		`DELETE FROM local_acp_dismissed_ids`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if len(file.Targets) > 0 {
		tStmt, err := tx.Prepare(`INSERT INTO local_acp_targets(seq, id, name, kind, builtin, enabled, command, cwd, allow_cloud_bots, auto_approve) VALUES(?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		aStmt, err := tx.Prepare(`INSERT INTO local_acp_target_args(target_id, seq, arg_val) VALUES(?,?,?)`)
		if err != nil {
			_ = tStmt.Close()
			return err
		}
		eStmt, err := tx.Prepare(`INSERT INTO local_acp_target_env(target_id, env_key, env_val) VALUES(?,?,?)`)
		if err != nil {
			_ = aStmt.Close()
			_ = tStmt.Close()
			return err
		}
		rStmt, err := tx.Prepare(`INSERT INTO local_acp_target_roots(target_id, seq, root_path) VALUES(?,?,?)`)
		if err != nil {
			_ = eStmt.Close()
			_ = aStmt.Close()
			_ = tStmt.Close()
			return err
		}
		for i, t := range file.Targets {
			if _, err := tStmt.Exec(i, t.ID, t.Name, t.Kind, auxBoolToInt(t.Builtin), auxBoolToInt(t.Enabled), t.Command, t.Cwd, auxBoolToInt(t.AllowCloudBots), auxBoolToInt(t.AutoApprove)); err != nil {
				_ = rStmt.Close()
				_ = eStmt.Close()
				_ = aStmt.Close()
				_ = tStmt.Close()
				return err
			}
			for j, arg := range t.Args {
				if _, err := aStmt.Exec(t.ID, j, arg); err != nil {
					_ = rStmt.Close()
					_ = eStmt.Close()
					_ = aStmt.Close()
					_ = tStmt.Close()
					return err
				}
			}
			for k, v := range t.Env {
				if _, err := eStmt.Exec(t.ID, k, v); err != nil {
					_ = rStmt.Close()
					_ = eStmt.Close()
					_ = aStmt.Close()
					_ = tStmt.Close()
					return err
				}
			}
			for j, root := range t.AllowedRoots {
				if _, err := rStmt.Exec(t.ID, j, root); err != nil {
					_ = rStmt.Close()
					_ = eStmt.Close()
					_ = aStmt.Close()
					_ = tStmt.Close()
					return err
				}
			}
		}
		_ = rStmt.Close()
		_ = eStmt.Close()
		_ = aStmt.Close()
		_ = tStmt.Close()
	}
	if len(file.DismissedIDs) > 0 {
		dStmt, err := tx.Prepare(`INSERT OR IGNORE INTO local_acp_dismissed_ids(id) VALUES(?)`)
		if err != nil {
			return err
		}
		for _, id := range file.DismissedIDs {
			if _, err := dStmt.Exec(id); err != nil {
				_ = dStmt.Close()
				return err
			}
		}
		_ = dStmt.Close()
	}
	return tx.Commit()
}
