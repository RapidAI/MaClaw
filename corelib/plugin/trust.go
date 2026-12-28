package plugin

import (
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// TrustConfirmFunc is a callback that asks the user whether to trust a
// project-level plugin. It receives the plugin name and its directory.
type TrustConfirmFunc func(pluginName, pluginDir string) bool

// TrustStore manages trusted plugins in SQLite (normalized relational tables).
type TrustStore struct {
	mu       sync.Mutex
	trusted  map[string]bool // plugin name → trusted (non-go_module)
	records  []TrustRecord
	filePath string
	confirm  TrustConfirmFunc
}

// TrustRecord is a hash-bound grant for one go_module install.
// A legacy name in Trusted does not satisfy this record.
type TrustRecord struct {
	Name           string   `json:"name"`
	Scope          string   `json:"scope"`
	SourceSHA256   string   `json:"source_sha256"`
	Channel        string   `json:"channel"` // local or catalog
	AdvancedGrants []string `json:"advanced_grants"`
	GrantedAt      string   `json:"granted_at"`
}

func normalizeTrustDBPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return filepath.Join(corelib.MaclawDataDir(), trustDBFileName)
	}
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		return strings.TrimSuffix(path, filepath.Ext(path)) + ".db"
	}
	return path
}

// OpenTrustStore loads a SQLite trust database at dbPath.
func OpenTrustStore(dbPath string) *TrustStore {
	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: normalizeTrustDBPath(dbPath),
	}
	ts.load()
	return ts
}

// OpenTrustFile loads a SQLite trust store mapped from path.
// Kept as an alias so existing callers passing a temp file path work seamlessly.
func OpenTrustFile(path string) *TrustStore {
	return OpenTrustStore(path)
}

// NewTrustStore creates a TrustStore with the given confirmation callback and
// loads any previously trusted plugins from ~/.maclaw/data/plugin_trust.db.
func NewTrustStore(confirm TrustConfirmFunc) *TrustStore {
	dbPath := filepath.Join(corelib.MaclawDataDir(), trustDBFileName)
	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: dbPath,
		confirm:  confirm,
	}
	ts.load()
	return ts
}

// IsTrusted reports whether the named plugin has already been trusted.
func (ts *TrustStore) IsTrusted(name string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.trusted[name]
}

// CheckTrust returns true if the plugin is already trusted. Otherwise it
// invokes the confirm callback; if the user confirms, the plugin is added to
// the trusted set and persisted to SQLite.
func (ts *TrustStore) CheckTrust(name, dir string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.trusted[name] {
		return true
	}

	if ts.confirm != nil && ts.confirm(name, dir) {
		ts.trusted[name] = true
		ts.saveLegacyTrust(name)
		return true
	}
	return false
}

func (ts *TrustStore) withDB(create bool, fn func(db *sql.DB) error) error {
	dbPath := normalizeTrustDBPath(ts.filePath)
	if !create {
		if _, err := os.Stat(dbPath); err != nil {
			return err
		}
	}
	db, err := openSQLiteDB(dbPath, create)
	if err != nil {
		return err
	}
	defer db.Close()
	if create {
		if err := ensureTrustSchema(db); err != nil {
			return err
		}
	}
	return fn(db)
}

// load reads trust records from SQLite into memory.
func (ts *TrustStore) load() {
	_ = ts.withDB(false, func(db *sql.DB) error {
		rows, err := db.Query(`SELECT name FROM plugin_legacy_trust`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err == nil && name != "" {
				ts.trusted[name] = true
			}
		}
		rows.Close()

		recRows, err := db.Query(`
			SELECT scope, name, source_sha256, channel, granted_at
			FROM plugin_trust_records
			ORDER BY scope ASC, name ASC
		`)
		if err != nil {
			return err
		}
		var recs []TrustRecord
		for recRows.Next() {
			var rec TrustRecord
			if err := recRows.Scan(&rec.Scope, &rec.Name, &rec.SourceSHA256, &rec.Channel, &rec.GrantedAt); err != nil {
				recRows.Close()
				return err
			}
			recs = append(recs, rec)
		}
		recRows.Close()

		for i := range recs {
			gRows, err := db.Query(`
				SELECT grant_name FROM plugin_trust_grants
				WHERE scope = ? AND name = ?
				ORDER BY ord ASC, grant_name ASC
			`, recs[i].Scope, recs[i].Name)
			if err != nil {
				return err
			}
			for gRows.Next() {
				var g string
				if err := gRows.Scan(&g); err == nil && g != "" {
					recs[i].AdvancedGrants = append(recs[i].AdvancedGrants, g)
				}
			}
			gRows.Close()
		}
		ts.records = recs
		return nil
	})
}

// GoModuleTrusted reports whether scope+name is trusted for this exact source hash.
// A legacy name-only entry does not count.
func (ts *TrustStore) GoModuleTrusted(scope, name, sourceSHA256 string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name && rec.SourceSHA256 == sourceSHA256 && sourceSHA256 != "" {
			return true
		}
	}
	return false
}

// GrantLocal records that the person at this computer accepted the declared
// advanced names for this source hash. Channel is always local.
func (ts *TrustStore) GrantLocal(scope, name, sourceSHA256 string, advanced []string) {
	ts.putRecord(TrustRecord{
		Name:           name,
		Scope:          scope,
		SourceSHA256:   sourceSHA256,
		Channel:        "local",
		AdvancedGrants: append([]string(nil), advanced...),
		GrantedAt:      time.Now().UTC().Format(time.RFC3339),
	})
}

// GrantCatalog records the intersection frozen by a catalog listing.
// A local trust dialog must not call this.
func (ts *TrustStore) GrantCatalog(scope, name, sourceSHA256 string, advanced []string) {
	ts.putRecord(TrustRecord{
		Name:           name,
		Scope:          scope,
		SourceSHA256:   sourceSHA256,
		Channel:        "catalog",
		AdvancedGrants: append([]string(nil), advanced...),
		GrantedAt:      time.Now().UTC().Format(time.RFC3339),
	})
}

// NamedRecord returns the grant stored for scope+name, whatever the hash.
func (ts *TrustStore) NamedRecord(scope, name string) (TrustRecord, bool) {
	if ts == nil || name == "" {
		return TrustRecord{}, false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name {
			return rec, true
		}
	}
	return TrustRecord{}, false
}

// Record returns the hash-bound grant for scope+name+hash.
func (ts *TrustStore) Record(scope, name, sourceSHA256 string) (TrustRecord, bool) {
	if ts == nil || sourceSHA256 == "" {
		return TrustRecord{}, false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name && rec.SourceSHA256 == sourceSHA256 {
			return rec, true
		}
	}
	return TrustRecord{}, false
}

// AdvancedGrants returns the granted advanced names for a matching record.
func (ts *TrustStore) AdvancedGrants(scope, name, sourceSHA256 string) []string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name && rec.SourceSHA256 == sourceSHA256 {
			return append([]string(nil), rec.AdvancedGrants...)
		}
	}
	return nil
}

// ForgetGoModule removes hash-bound records for scope+name.
func (ts *TrustStore) ForgetGoModule(scope, name string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	kept := ts.records[:0]
	for _, rec := range ts.records {
		if rec.Scope == scope && rec.Name == name {
			continue
		}
		kept = append(kept, rec)
	}
	ts.records = kept
	ts.deleteRecord(scope, name)
}

func (ts *TrustStore) putRecord(rec TrustRecord) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	replaced := false
	for i, old := range ts.records {
		if old.Scope == rec.Scope && old.Name == rec.Name {
			ts.records[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		ts.records = append(ts.records, rec)
	}
	ts.saveRecord(rec)
}

func (ts *TrustStore) saveLegacyTrust(name string) {
	err := ts.withDB(true, func(db *sql.DB) error {
		now := time.Now().UTC().Format(time.RFC3339)
		_, err := db.Exec(`
			INSERT INTO plugin_legacy_trust (name, trusted_at) VALUES (?, ?)
			ON CONFLICT(name) DO UPDATE SET trusted_at = excluded.trusted_at
		`, name, now)
		return err
	})
	if err != nil {
		log.Printf("WARN: trust store: sqlite save legacy trust failed: %v", err)
	}
}

func (ts *TrustStore) saveRecord(rec TrustRecord) {
	err := ts.withDB(true, func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		if _, err := tx.Exec(`
			INSERT INTO plugin_trust_records (scope, name, source_sha256, channel, granted_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(scope, name) DO UPDATE SET
				source_sha256 = excluded.source_sha256,
				channel = excluded.channel,
				granted_at = excluded.granted_at
		`, rec.Scope, rec.Name, rec.SourceSHA256, rec.Channel, rec.GrantedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM plugin_trust_grants WHERE scope = ? AND name = ?`, rec.Scope, rec.Name); err != nil {
			return err
		}
		seen := map[string]bool{}
		for idx, g := range rec.AdvancedGrants {
			g = strings.TrimSpace(g)
			if g == "" || seen[g] {
				continue
			}
			seen[g] = true
			if _, err := tx.Exec(`
				INSERT INTO plugin_trust_grants (scope, name, grant_name, ord)
				VALUES (?, ?, ?, ?)
			`, rec.Scope, rec.Name, g, idx); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	if err != nil {
		log.Printf("WARN: trust store: sqlite save record failed: %v", err)
	}
}

func (ts *TrustStore) deleteRecord(scope, name string) {
	err := ts.withDB(false, func(db *sql.DB) error {
		_, err := db.Exec(`DELETE FROM plugin_trust_records WHERE scope = ? AND name = ?`, scope, name)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		log.Printf("WARN: trust store: sqlite delete record failed: %v", err)
	}
}
