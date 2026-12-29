package guiapp

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

const desktopEnvDBFile = "desktop-env.db"

type desktopEnvSnapshotData struct {
	Prefs   desktopEnvPrefs
	Devices map[string]desktopEnvDeviceState
	Claim   desktopEnvClaimState
	Retired []desktopEnvRetiredNode
}

func (s *desktopEnvService) dbPath() string {
	base := ""
	if s != nil && s.app != nil {
		base = s.app.GetDataDir()
	}
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, desktopEnvDBFile)
}

func openDesktopEnvDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initDesktopEnvSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func initDesktopEnvSchema(db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS desktop_env_prefs (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	hub_url TEXT NOT NULL DEFAULT '',
	claim_hub TEXT NOT NULL DEFAULT '',
	claim_account TEXT NOT NULL DEFAULT '',
	claim_requested TEXT NOT NULL DEFAULT '',
	claim_pending INTEGER NOT NULL DEFAULT 0,
	claim_kind TEXT NOT NULL DEFAULT '',
	claim_sent_to TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS desktop_env_claim_devices (
	seq INTEGER PRIMARY KEY,
	device_kind TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS desktop_env_claim_codes (
	hub_kind TEXT PRIMARY KEY,
	code TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS desktop_env_registrations (
	reg_key TEXT PRIMARY KEY,
	hub_url TEXT NOT NULL,
	device_kind TEXT NOT NULL,
	node_id TEXT NOT NULL,
	node_secret TEXT NOT NULL,
	token TEXT NOT NULL,
	name TEXT NOT NULL,
	account TEXT NOT NULL,
	simulator TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS desktop_env_retired_nodes (
	hub_url TEXT NOT NULL,
	node_id TEXT NOT NULL,
	secret TEXT NOT NULL,
	PRIMARY KEY (hub_url, node_id)
);
`
	_, err := db.Exec(ddl)
	return err
}

func saveDesktopEnvSQLite(path string, snap desktopEnvSnapshotData) error {
	db, err := openDesktopEnvDB(path)
	if err != nil {
		return err
	}
	defer db.Close()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	enabledInt := 0
	if snap.Prefs.Enabled {
		enabledInt = 1
	}
	pendingInt := 0
	if snap.Claim.Pending {
		pendingInt = 1
	}
	if _, err := tx.Exec(`
INSERT INTO desktop_env_prefs (id, enabled, hub_url, claim_hub, claim_account, claim_requested, claim_pending, claim_kind, claim_sent_to)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	enabled=excluded.enabled,
	hub_url=excluded.hub_url,
	claim_hub=excluded.claim_hub,
	claim_account=excluded.claim_account,
	claim_requested=excluded.claim_requested,
	claim_pending=excluded.claim_pending,
	claim_kind=excluded.claim_kind,
	claim_sent_to=excluded.claim_sent_to
`, enabledInt, snap.Prefs.HubURL, snap.Claim.Hub, snap.Claim.Account, snap.Claim.Requested, pendingInt, snap.Claim.Kind, snap.Claim.SentTo); err != nil {
		return err
	}

	if _, err := tx.Exec(`DELETE FROM desktop_env_claim_devices`); err != nil {
		return err
	}
	for i, kind := range snap.Claim.Devices {
		if _, err := tx.Exec(`INSERT INTO desktop_env_claim_devices (seq, device_kind) VALUES (?, ?)`, i, kind); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM desktop_env_claim_codes`); err != nil {
		return err
	}
	for k, code := range snap.Claim.Codes {
		if _, err := tx.Exec(`INSERT INTO desktop_env_claim_codes (hub_kind, code) VALUES (?, ?)`, k, code); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM desktop_env_registrations`); err != nil {
		return err
	}
	now := time.Now().Unix()
	for regKey, st := range snap.Devices {
		if st.Creds.NodeID == "" && st.Token == "" {
			continue
		}
		if _, err := tx.Exec(`
INSERT INTO desktop_env_registrations (reg_key, hub_url, device_kind, node_id, node_secret, token, name, account, simulator, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, regKey, st.Creds.HubURL, desktopEnvDeviceKind(st.Device), st.Creds.NodeID, st.Creds.NodeSecret, st.Token, st.Name, st.Account, st.Simulator, now); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM desktop_env_retired_nodes`); err != nil {
		return err
	}
	for _, r := range snap.Retired {
		if r.Hub == "" || r.NodeID == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO desktop_env_retired_nodes (hub_url, node_id, secret) VALUES (?, ?, ?)`, r.Hub, r.NodeID, r.Secret); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func loadDesktopEnvSQLite(path string) (desktopEnvSnapshotData, bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return desktopEnvSnapshotData{}, false, nil
		}
		return desktopEnvSnapshotData{}, false, err
	}
	db, err := openDesktopEnvDB(path)
	if err != nil {
		return desktopEnvSnapshotData{}, false, err
	}
	defer db.Close()

	out := desktopEnvSnapshotData{
		Devices: map[string]desktopEnvDeviceState{},
	}
	var enabledInt, pendingInt int
	err = db.QueryRow(`SELECT enabled, hub_url, claim_hub, claim_account, claim_requested, claim_pending, claim_kind, claim_sent_to FROM desktop_env_prefs WHERE id = 1`).
		Scan(&enabledInt, &out.Prefs.HubURL, &out.Claim.Hub, &out.Claim.Account, &out.Claim.Requested, &pendingInt, &out.Claim.Kind, &out.Claim.SentTo)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out.Prefs.Enabled = enabledInt != 0
	out.Claim.Pending = pendingInt != 0

	if rows, err := db.Query(`SELECT device_kind FROM desktop_env_claim_devices ORDER BY seq ASC`); err == nil {
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil && k != "" {
				out.Claim.Devices = append(out.Claim.Devices, k)
			}
		}
		_ = rows.Close()
	}

	if rows, err := db.Query(`SELECT hub_kind, code FROM desktop_env_claim_codes`); err == nil {
		for rows.Next() {
			var k, code string
			if rows.Scan(&k, &code) == nil {
				if out.Claim.Codes == nil {
					out.Claim.Codes = map[string]string{}
				}
				out.Claim.Codes[k] = code
			}
		}
		_ = rows.Close()
	}

	if rows, err := db.Query(`SELECT reg_key, hub_url, device_kind, node_id, node_secret, token, name, account, simulator FROM desktop_env_registrations`); err == nil {
		for rows.Next() {
			var regKey string
			var st desktopEnvDeviceState
			if rows.Scan(&regKey, &st.Creds.HubURL, &st.Device, &st.Creds.NodeID, &st.Creds.NodeSecret, &st.Token, &st.Name, &st.Account, &st.Simulator) == nil {
				out.Devices[regKey] = st
			}
		}
		_ = rows.Close()
	}

	if rows, err := db.Query(`SELECT hub_url, node_id, secret FROM desktop_env_retired_nodes`); err == nil {
		for rows.Next() {
			var r desktopEnvRetiredNode
			if rows.Scan(&r.Hub, &r.NodeID, &r.Secret) == nil {
				out.Retired = append(out.Retired, r)
			}
		}
		_ = rows.Close()
	}

	return out, true, nil
}

// migrateLegacyDesktopEnvJSON performs a one-time read-only migration from the
// legacy desktop-env.json file into SQLite and renames the legacy file.
func migrateLegacyDesktopEnvJSON(jsonPath, dbPath string) (desktopEnvSnapshotData, bool) {
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		return desktopEnvSnapshotData{}, false
	}
	var stored struct {
		Prefs   desktopEnvPrefs                  `json:"prefs"`
		Devices map[string]desktopEnvDeviceState `json:"devices"`
		Claim   desktopEnvClaimState             `json:"claim"`
		Retired []desktopEnvRetiredNode          `json:"retired"`
		Creds   edgelink.Credentials             `json:"creds"`
		Token   string                           `json:"token"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return desktopEnvSnapshotData{}, false
	}
	snap := desktopEnvSnapshotData{
		Prefs:   stored.Prefs,
		Devices: map[string]desktopEnvDeviceState{},
		Claim:   stored.Claim,
		Retired: stored.Retired,
	}
	for key, st := range stored.Devices {
		if st.Device == "" {
			st.Device = desktopEnvDeviceKind(key)
		}
		snap.Devices[key] = st
	}
	if len(snap.Devices) == 0 && strings.TrimSpace(stored.Creds.NodeID) != "" {
		snap.Devices[desktopEnvDeviceMacOS] = desktopEnvDeviceState{
			Device: desktopEnvDeviceMacOS,
			Token:  stored.Token,
			Creds:  stored.Creds,
		}
	}
	if saveDesktopEnvSQLite(dbPath, snap) == nil {
		_ = os.Rename(jsonPath, jsonPath+".migrated")
	}
	return snap, true
}
