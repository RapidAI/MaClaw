package browser

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	_ "modernc.org/sqlite"
)

const recordedFlowsDBFile = "recorded_flows.db"

const recordedFlowsSchema = `
CREATE TABLE IF NOT EXISTS recorded_flows (
	safe_name TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	recorded_at TEXT NOT NULL DEFAULT '',
	start_url TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS recorded_flow_steps (
	flow_safe_name TEXT NOT NULL,
	seq INTEGER NOT NULL,
	action TEXT NOT NULL DEFAULT '',
	selector TEXT NOT NULL DEFAULT '',
	coord_x INTEGER NOT NULL DEFAULT 0,
	coord_y INTEGER NOT NULL DEFAULT 0,
	text TEXT NOT NULL DEFAULT '',
	text_len INTEGER NOT NULL DEFAULT 0,
	content_format TEXT NOT NULL DEFAULT '',
	redacted INTEGER NOT NULL DEFAULT 0,
	url TEXT NOT NULL DEFAULT '',
	timestamp_ns INTEGER NOT NULL DEFAULT 0,
	has_snapshot INTEGER NOT NULL DEFAULT 0,
	snapshot_url TEXT NOT NULL DEFAULT '',
	snapshot_title TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (flow_safe_name, seq)
);
CREATE TABLE IF NOT EXISTS recorded_flow_criteria (
	flow_safe_name TEXT NOT NULL,
	seq INTEGER NOT NULL,
	type TEXT NOT NULL DEFAULT '',
	selector TEXT NOT NULL DEFAULT '',
	pattern TEXT NOT NULL DEFAULT '',
	tab_id TEXT NOT NULL DEFAULT '',
	frame_id TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (flow_safe_name, seq)
);
`

// BrowserRecorder records user browser operations via CDP events.
type BrowserRecorder struct {
	mu        sync.Mutex
	dbMu      sync.Mutex
	db        *sql.DB
	recording bool
	startTime time.Time
	startURL  string
	steps     []RecordedStep
	flowDir   string // <MaclawBaseDir>/browser_flows/
	sessionFn func() (*Session, error)
	logger    func(string)
}

// NewBrowserRecorder creates a recorder.
func NewBrowserRecorder(sessionFn func() (*Session, error), logger func(string)) *BrowserRecorder {
	return &BrowserRecorder{
		flowDir:   filepath.Join(corelib.MaclawBaseDir(), "browser_flows"),
		sessionFn: sessionFn,
		logger:    logger,
	}
}

// Start begins recording browser operations.
// It captures the current page URL as the start point and enables CDP event listeners.
func (r *BrowserRecorder) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.recording {
		return fmt.Errorf("already recording")
	}

	sess, err := r.sessionFn()
	if err != nil {
		return fmt.Errorf("browser session: %w", err)
	}

	info, _ := sess.Info()
	r.startURL = ""
	if info != nil {
		r.startURL = SafeURLForLog(info.URL)
	}

	r.recording = true
	r.startTime = time.Now()
	r.steps = nil

	r.log("recording started from %s", r.startURL)
	return nil
}

// RecordStep manually adds a step to the recording.
// This is called by the agent or tool handlers when they perform browser actions.
func (r *BrowserRecorder) RecordStep(action, selector, text, url string, coords [2]int, contentFormat ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.recording {
		return
	}

	step := RecordedStep{
		Action:    action,
		Selector:  selector,
		URL:       SafeURLForLog(url),
		Coords:    coords,
		Timestamp: time.Since(r.startTime),
	}
	if strings.TrimSpace(text) != "" {
		step.TextLen = len([]rune(text))
		step.Redacted = true
	}
	if strings.EqualFold(action, "type") && len(contentFormat) > 0 {
		step.ContentFormat = normalizeBrowserContentFormat(contentFormat[0])
	}

	// Capture snapshot
	if sess, err := r.sessionFn(); err == nil {
		if info, err := sess.Info(); err == nil && info != nil {
			step.Snapshot = &RecordedSnapshot{URL: SafeURLForLog(info.URL), Title: ""}
		}
	}

	r.steps = append(r.steps, step)
}

// Stop stops recording and saves the flow to disk.
func (r *BrowserRecorder) Stop(name, description string) (*RecordedFlow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.recording {
		return nil, fmt.Errorf("not recording")
	}

	r.recording = false

	flow := &RecordedFlow{
		Name:        name,
		Description: description,
		RecordedAt:  r.startTime,
		StartURL:    r.startURL,
		Steps:       r.steps,
	}

	// Save to SQLite
	safeName := sanitizeFlowName(name)
	if err := r.saveFlowSQLite(safeName, flow); err != nil {
		return flow, fmt.Errorf("write flow: %w", err)
	}

	r.log("recording saved: %s (%d steps)", safeName, len(r.steps))
	r.steps = nil
	return flow, nil
}

// Close releases the underlying SQLite handle if open.
func (r *BrowserRecorder) Close() error {
	if r == nil {
		return nil
	}
	r.dbMu.Lock()
	db := r.db
	r.db = nil
	r.dbMu.Unlock()
	if db == nil {
		return nil
	}
	return db.Close()
}

func (r *BrowserRecorder) openFlowDB(create bool) (*sql.DB, error) {
	r.dbMu.Lock()
	defer r.dbMu.Unlock()
	if r.db != nil {
		return r.db, nil
	}
	dbPath := filepath.Join(r.flowDir, recordedFlowsDBFile)
	if !create {
		if _, err := os.Stat(dbPath); err != nil {
			return nil, err
		}
	} else {
		if err := os.MkdirAll(r.flowDir, 0o755); err != nil {
			return nil, fmt.Errorf("create flow dir: %w", err)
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
	if _, err := db.Exec(recordedFlowsSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	r.db = db
	return db, nil
}

func (r *BrowserRecorder) saveFlowSQLite(safeName string, flow *RecordedFlow) error {
	db, err := r.openFlowDB(true)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	recordedAt := ""
	if !flow.RecordedAt.IsZero() {
		recordedAt = flow.RecordedAt.UTC().Format(time.RFC3339Nano)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO recorded_flows(safe_name, name, description, recorded_at, start_url) VALUES(?,?,?,?,?)`,
		safeName, flow.Name, flow.Description, recordedAt, flow.StartURL); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM recorded_flow_steps WHERE flow_safe_name = ?`, safeName); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM recorded_flow_criteria WHERE flow_safe_name = ?`, safeName); err != nil {
		return err
	}
	if len(flow.Steps) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO recorded_flow_steps(
			flow_safe_name, seq, action, selector, coord_x, coord_y, text, text_len, content_format,
			redacted, url, timestamp_ns, has_snapshot, snapshot_url, snapshot_title
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, st := range flow.Steps {
			redacted := 0
			if st.Redacted {
				redacted = 1
			}
			hasSnap := 0
			snapURL, snapTitle := "", ""
			if st.Snapshot != nil {
				hasSnap = 1
				snapURL = st.Snapshot.URL
				snapTitle = st.Snapshot.Title
			}
			if _, err := stmt.Exec(safeName, i, st.Action, st.Selector, st.Coords[0], st.Coords[1],
				st.Text, st.TextLen, st.ContentFormat, redacted, st.URL, int64(st.Timestamp),
				hasSnap, snapURL, snapTitle); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	if len(flow.SuccessCriteria) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO recorded_flow_criteria(flow_safe_name, seq, type, selector, pattern, tab_id, frame_id) VALUES(?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for i, c := range flow.SuccessCriteria {
			if _, err := stmt.Exec(safeName, i, c.Type, c.Selector, c.Pattern, c.TabID, c.FrameID); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

func (r *BrowserRecorder) migrateLegacyJSONFlows() {
	entries, err := os.ReadDir(r.flowDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(r.flowDir, e.Name())
		flow, err := r.loadFlowFile(path)
		if err != nil {
			continue
		}
		safeName := strings.TrimSuffix(e.Name(), ".json")
		if r.saveFlowSQLite(safeName, flow) == nil {
			_ = os.Rename(path, path+".migrated")
		}
	}
}

func (r *BrowserRecorder) loadFlowChildrenSQLite(db *sql.DB, safeName string, flow *RecordedFlow) error {
	stepRows, err := db.Query(`SELECT action, selector, coord_x, coord_y, text, text_len, content_format,
		redacted, url, timestamp_ns, has_snapshot, snapshot_url, snapshot_title
		FROM recorded_flow_steps WHERE flow_safe_name = ? ORDER BY seq ASC`, safeName)
	if err != nil {
		return err
	}
	defer stepRows.Close()
	for stepRows.Next() {
		var st RecordedStep
		var redacted, hasSnap int
		var tsNS int64
		var snapURL, snapTitle string
		if err := stepRows.Scan(&st.Action, &st.Selector, &st.Coords[0], &st.Coords[1], &st.Text,
			&st.TextLen, &st.ContentFormat, &redacted, &st.URL, &tsNS, &hasSnap, &snapURL, &snapTitle); err != nil {
			return err
		}
		st.Redacted = redacted != 0
		st.Timestamp = time.Duration(tsNS)
		if hasSnap != 0 {
			st.Snapshot = &RecordedSnapshot{URL: snapURL, Title: snapTitle}
		}
		flow.Steps = append(flow.Steps, st)
	}
	if err := stepRows.Err(); err != nil {
		return err
	}
	critRows, err := db.Query(`SELECT type, selector, pattern, tab_id, frame_id
		FROM recorded_flow_criteria WHERE flow_safe_name = ? ORDER BY seq ASC`, safeName)
	if err != nil {
		return err
	}
	defer critRows.Close()
	for critRows.Next() {
		var c CriterionSpec
		if err := critRows.Scan(&c.Type, &c.Selector, &c.Pattern, &c.TabID, &c.FrameID); err != nil {
			return err
		}
		flow.SuccessCriteria = append(flow.SuccessCriteria, c)
	}
	return critRows.Err()
}

// IsRecording returns true if currently recording.
func (r *BrowserRecorder) IsRecording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}

// ListFlows returns all saved flows.
func (r *BrowserRecorder) ListFlows() ([]RecordedFlow, error) {
	r.migrateLegacyJSONFlows()
	db, err := r.openFlowDB(false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	rows, err := db.Query(`SELECT safe_name, name, description, recorded_at, start_url FROM recorded_flows ORDER BY recorded_at DESC, safe_name ASC`)
	if err != nil {
		return nil, err
	}
	type namedFlow struct {
		safeName string
		flow     RecordedFlow
	}
	var list []namedFlow
	for rows.Next() {
		var nf namedFlow
		var recAt string
		if err := rows.Scan(&nf.safeName, &nf.flow.Name, &nf.flow.Description, &recAt, &nf.flow.StartURL); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339Nano, recAt); err == nil {
			nf.flow.RecordedAt = t
		}
		list = append(list, nf)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	flows := make([]RecordedFlow, 0, len(list))
	for i := range list {
		if err := r.loadFlowChildrenSQLite(db, list[i].safeName, &list[i].flow); err != nil {
			return nil, err
		}
		flows = append(flows, list[i].flow)
	}
	return flows, nil
}

// LoadFlow loads a specific flow by name.
func (r *BrowserRecorder) LoadFlow(name string) (*RecordedFlow, error) {
	safeName := sanitizeFlowName(name)
	legacyPath := filepath.Join(r.flowDir, safeName+".json")
	if _, err := os.Stat(legacyPath); err == nil {
		if flow, lerr := r.loadFlowFile(legacyPath); lerr == nil {
			if r.saveFlowSQLite(safeName, flow) == nil {
				_ = os.Rename(legacyPath, legacyPath+".migrated")
			}
		}
	}
	db, err := r.openFlowDB(false)
	if err != nil {
		return nil, err
	}
	var flow RecordedFlow
	var recAt string
	err = db.QueryRow(`SELECT name, description, recorded_at, start_url FROM recorded_flows WHERE safe_name = ?`, safeName).
		Scan(&flow.Name, &flow.Description, &recAt, &flow.StartURL)
	if err != nil {
		return nil, err
	}
	if t, perr := time.Parse(time.RFC3339Nano, recAt); perr == nil {
		flow.RecordedAt = t
	}
	if err := r.loadFlowChildrenSQLite(db, safeName, &flow); err != nil {
		return nil, err
	}
	return &flow, nil
}

func (r *BrowserRecorder) loadFlowFile(path string) (*RecordedFlow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var flow RecordedFlow
	if err := json.Unmarshal(data, &flow); err != nil {
		return nil, err
	}
	return &flow, nil
}

func (r *BrowserRecorder) log(format string, args ...interface{}) {
	if r.logger != nil {
		r.logger(fmt.Sprintf("[recorder] "+format, args...))
	}
}

func sanitizeFlowName(name string) string {
	// Replace unsafe chars with underscore
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_",
		"?", "_", "\"", "_", "<", "_", ">", "_", "|", "_",
		" ", "_",
	)
	s := replacer.Replace(name)
	if s == "" {
		s = "unnamed"
	}
	return s
}
