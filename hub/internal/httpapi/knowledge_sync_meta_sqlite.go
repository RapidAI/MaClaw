package httpapi

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const knowledgeSyncMetaDBFile = "knowledge_sync_meta.db"

const knowledgeSyncMetaSchema = `
CREATE TABLE IF NOT EXISTS knowledge_sync_meta (
	user_dir TEXT PRIMARY KEY,
	owner_user_id TEXT NOT NULL DEFAULT '',
	owner_user_email TEXT NOT NULL DEFAULT '',
	tenant_id TEXT NOT NULL DEFAULT '',
	package_id TEXT NOT NULL DEFAULT '',
	package_version INTEGER NOT NULL DEFAULT 0,
	compressed_size_bytes INTEGER NOT NULL DEFAULT 0,
	stored_size_bytes INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL DEFAULT '',
	official_expired_at TEXT NOT NULL DEFAULT '',
	service_status TEXT NOT NULL DEFAULT '',
	readonly_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_knowledge_sync_meta_expires ON knowledge_sync_meta(expires_at) WHERE expires_at != '';
CREATE INDEX IF NOT EXISTS idx_knowledge_sync_meta_status ON knowledge_sync_meta(service_status, official_expired_at);

CREATE TABLE IF NOT EXISTS knowledge_sync_meta_kv (
	user_dir TEXT NOT NULL,
	section TEXT NOT NULL,
	k TEXT NOT NULL,
	v_type TEXT NOT NULL DEFAULT 'string',
	v_text TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (user_dir, section, k)
);
`

var (
	knowledgeSyncDBMu   sync.Mutex
	knowledgeSyncDBPool = map[string]*sql.DB{}
)

func openKnowledgeSyncMetaDB(baseDir string, create bool) (*sql.DB, error) {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return nil, os.ErrInvalid
	}
	dbPath := filepath.Join(filepath.Clean(baseDir), knowledgeSyncMetaDBFile)
	knowledgeSyncDBMu.Lock()
	defer knowledgeSyncDBMu.Unlock()
	if !testing.Testing() {
		if db, ok := knowledgeSyncDBPool[dbPath]; ok && db != nil {
			return db, nil
		}
	}
	if !create {
		if _, err := os.Stat(dbPath); err != nil {
			return nil, err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, err
		}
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
	if _, err := db.Exec(knowledgeSyncMetaSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !testing.Testing() {
		knowledgeSyncDBPool[dbPath] = db
	}
	return db, nil
}

func knowledgeSyncUserDirKey(baseDir, dir string) string {
	rel, err := filepath.Rel(filepath.Clean(baseDir), filepath.Clean(dir))
	if err != nil {
		return filepath.ToSlash(filepath.Clean(dir))
	}
	return filepath.ToSlash(rel)
}

func saveKnowledgeSyncMetaSQLite(baseDir, dir string, meta *knowledgeSyncMeta) error {
	if meta == nil {
		return nil
	}
	db, err := openKnowledgeSyncMetaDB(baseDir, true)
	if err != nil {
		return err
	}
	key := knowledgeSyncUserDirKey(baseDir, dir)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO knowledge_sync_meta(
		user_dir, owner_user_id, owner_user_email, tenant_id, package_id, package_version,
		compressed_size_bytes, stored_size_bytes, created_at, updated_at, expires_at,
		official_expired_at, service_status, readonly_reason
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		key, meta.OwnerUserID, meta.OwnerUserEmail, meta.TenantID, meta.PackageID, meta.PackageVersion,
		meta.CompressedSizeBytes, meta.StoredSizeBytes, meta.CreatedAt, meta.UpdatedAt, meta.ExpiresAt,
		meta.OfficialExpiredAt, meta.ServiceStatus, meta.ReadonlyReason); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM knowledge_sync_meta_kv WHERE user_dir = ?`, key); err != nil {
		return err
	}
	insertMap := func(section string, m map[string]any) error {
		if len(m) == 0 {
			return nil
		}
		stmt, err := tx.Prepare(`INSERT INTO knowledge_sync_meta_kv(user_dir, section, k, v_type, v_text) VALUES(?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for k, v := range m {
			vType := "json"
			var vText string
			switch tv := v.(type) {
			case string:
				vType = "string"
				vText = tv
			default:
				raw, err := json.Marshal(v)
				if err != nil {
					return err
				}
				vText = string(raw)
			}
			if _, err := stmt.Exec(key, section, k, vType, vText); err != nil {
				return err
			}
		}
		return nil
	}
	if err := insertMap("encryption", meta.Encryption); err != nil {
		return err
	}
	if err := insertMap("password_verifier", meta.PasswordVerifier); err != nil {
		return err
	}
	return tx.Commit()
}

func loadKnowledgeSyncMetaSQLite(baseDir, dir string) (*knowledgeSyncMeta, bool) {
	db, err := openKnowledgeSyncMetaDB(baseDir, false)
	if err != nil {
		return nil, false
	}
	key := knowledgeSyncUserDirKey(baseDir, dir)
	var m knowledgeSyncMeta
	err = db.QueryRow(`SELECT owner_user_id, owner_user_email, tenant_id, package_id, package_version,
		compressed_size_bytes, stored_size_bytes, created_at, updated_at, expires_at,
		official_expired_at, service_status, readonly_reason
		FROM knowledge_sync_meta WHERE user_dir = ?`, key).Scan(
		&m.OwnerUserID, &m.OwnerUserEmail, &m.TenantID, &m.PackageID, &m.PackageVersion,
		&m.CompressedSizeBytes, &m.StoredSizeBytes, &m.CreatedAt, &m.UpdatedAt, &m.ExpiresAt,
		&m.OfficialExpiredAt, &m.ServiceStatus, &m.ReadonlyReason)
	if err != nil {
		return nil, false
	}
	rows, err := db.Query(`SELECT section, k, v_type, v_text FROM knowledge_sync_meta_kv WHERE user_dir = ?`, key)
	if err == nil {
		for rows.Next() {
			var section, k, vType, vText string
			if rows.Scan(&section, &k, &vType, &vText) != nil {
				continue
			}
			var val any = vText
			if vType != "string" {
				var decoded any
				if json.Unmarshal([]byte(vText), &decoded) == nil {
					val = decoded
				}
			}
			switch section {
			case "encryption":
				if m.Encryption == nil {
					m.Encryption = make(map[string]any)
				}
				m.Encryption[k] = val
			case "password_verifier":
				if m.PasswordVerifier == nil {
					m.PasswordVerifier = make(map[string]any)
				}
				m.PasswordVerifier[k] = val
			}
		}
		_ = rows.Close()
	}
	return &m, true
}

func deleteKnowledgeSyncMetaSQLite(baseDir, dir string) {
	db, err := openKnowledgeSyncMetaDB(baseDir, false)
	if err != nil {
		return
	}
	key := knowledgeSyncUserDirKey(baseDir, dir)
	tx, err := db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`DELETE FROM knowledge_sync_meta_kv WHERE user_dir = ?`, key)
	_, _ = tx.Exec(`DELETE FROM knowledge_sync_meta WHERE user_dir = ?`, key)
	_ = tx.Commit()
}

func cleanupKnowledgeSyncPackagesSQLite(baseDir string, now time.Time) {
	db, err := openKnowledgeSyncMetaDB(baseDir, false)
	if err != nil {
		return
	}
	rows, err := db.Query(`SELECT user_dir, expires_at, service_status, official_expired_at
		FROM knowledge_sync_meta
		WHERE expires_at != '' OR lower(service_status) = 'official_expired'`)
	if err != nil {
		return
	}
	var expiredDirs []string
	for rows.Next() {
		var userDir, expiresAt, status, officialExpiredAt string
		if rows.Scan(&userDir, &expiresAt, &status, &officialExpiredAt) != nil {
			continue
		}
		meta := &knowledgeSyncMeta{
			ExpiresAt:         expiresAt,
			ServiceStatus:     status,
			OfficialExpiredAt: officialExpiredAt,
		}
		if knowledgeSyncMetaExpired(meta, now) {
			expiredDirs = append(expiredDirs, userDir)
		}
	}
	_ = rows.Close()
	if len(expiredDirs) == 0 {
		return
	}
	for _, rel := range expiredDirs {
		fullDir := filepath.Join(filepath.Clean(baseDir), filepath.FromSlash(rel))
		_ = os.RemoveAll(fullDir)
	}
	tx, err := db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	kvStmt, err := tx.Prepare(`DELETE FROM knowledge_sync_meta_kv WHERE user_dir = ?`)
	if err != nil {
		return
	}
	metaStmt, err := tx.Prepare(`DELETE FROM knowledge_sync_meta WHERE user_dir = ?`)
	if err != nil {
		_ = kvStmt.Close()
		return
	}
	for _, rel := range expiredDirs {
		_, _ = kvStmt.Exec(rel)
		_, _ = metaStmt.Exec(rel)
	}
	_ = metaStmt.Close()
	_ = kvStmt.Close()
	_ = tx.Commit()
}
