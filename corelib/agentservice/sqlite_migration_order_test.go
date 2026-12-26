package agentservice

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestSQLiteStoreOpenPreRelationalDBWithPendingHotpathBackfill(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "agentservice.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	defer raw.Close()

	// Construct the exact pre-relational (pre-7e7fae06) schema where as_sessions
	// and as_messages lack metadata_json / role columns and hotpath_backfill = 0.
	legacySchema := `
CREATE TABLE as_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	format_version INTEGER NOT NULL,
	write_seq INTEGER NOT NULL,
	pruned_upto INTEGER NOT NULL DEFAULT 0,
	migrated_at TEXT NOT NULL DEFAULT '',
	scope_backfill INTEGER NOT NULL DEFAULT 0,
	hotpath_backfill INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE as_tenants (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_users (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_credentials (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, credential_id TEXT NOT NULL DEFAULT '', v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_user_configs (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_instances (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_sessions (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, client_session_key TEXT NOT NULL DEFAULT '', v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_runs (k TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, instance_id TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '', user_message_id TEXT NOT NULL DEFAULT '', v BLOB NOT NULL) WITHOUT ROWID;
CREATE TABLE as_messages (session_id TEXT NOT NULL, idx INTEGER NOT NULL, id TEXT NOT NULL, client_message_id TEXT NOT NULL DEFAULT '', v BLOB NOT NULL, PRIMARY KEY (session_id, idx)) WITHOUT ROWID;
CREATE TABLE as_run_events (scope TEXT NOT NULL, seq INTEGER NOT NULL, tenant_id TEXT NOT NULL DEFAULT '', user_id TEXT NOT NULL DEFAULT '', run_id TEXT NOT NULL DEFAULT '', id TEXT NOT NULL, v BLOB NOT NULL, PRIMARY KEY (scope, seq)) WITHOUT ROWID;
CREATE TABLE as_audit_events (idx INTEGER PRIMARY KEY, tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, v BLOB NOT NULL);
CREATE TABLE as_changes (wseq INTEGER NOT NULL, coll TEXT NOT NULL, k TEXT NOT NULL);
INSERT INTO as_meta(id, format_version, write_seq, scope_backfill, hotpath_backfill) VALUES(1, 2, 1, 1, 0);
INSERT INTO as_sessions(k, tenant_id, user_id, instance_id, v) VALUES('sess-1', 't1', 'u1', 'i1', '{"id":"sess-1","tenant_id":"t1","user_id":"u1","instance_id":"i1","metadata":{"client_session_key":"ck-1"}}');
INSERT INTO as_messages(session_id, idx, id, v) VALUES('sess-1', 0, 'msg-1', '{"id":"msg-1","session_id":"sess-1","tenant_id":"t1","user_id":"u1","instance_id":"i1","role":"user","content":"hi","metadata":{"client_message_id":"cm-1"}}');
`
	if _, err := raw.Exec(legacySchema); err != nil {
		t.Fatalf("seed legacy schema: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}

	store, err := newSQLiteStore(dbPath, "")
	if err != nil {
		t.Fatalf("newSQLiteStore on pre-relational db with pending hotpath_backfill: %v", err)
	}
	defer store.Close()

	var clientSessionKey string
	if err := store.db.QueryRow(`SELECT client_session_key FROM as_sessions WHERE k='sess-1'`).Scan(&clientSessionKey); err != nil {
		t.Fatalf("query client_session_key: %v", err)
	}
	if clientSessionKey != "ck-1" {
		t.Fatalf("client_session_key = %q, want %q", clientSessionKey, "ck-1")
	}

	var clientMsgID string
	if err := store.db.QueryRow(`SELECT client_message_id FROM as_messages WHERE session_id='sess-1' AND idx=0`).Scan(&clientMsgID); err != nil {
		t.Fatalf("query client_message_id: %v", err)
	}
	if clientMsgID != "cm-1" {
		t.Fatalf("client_message_id = %q, want %q", clientMsgID, "cm-1")
	}
}
