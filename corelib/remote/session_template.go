package remote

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

	_ "modernc.org/sqlite"
)

// SessionTemplate represents a reusable session launch configuration.
type SessionTemplate struct {
	Name        string            `json:"name"`
	Tool        string            `json:"tool"`
	ProjectPath string            `json:"project_path"`
	ModelConfig string            `json:"model_config"`
	YoloMode    bool              `json:"yolo_mode"`
	EnvVars     map[string]string `json:"env_vars,omitempty"`
	CreatedAt   string            `json:"created_at"`
}

// SessionTemplateManager manages CRUD operations for session templates
// with relational SQLite persistence.
type SessionTemplateManager struct {
	mu        sync.RWMutex
	templates []SessionTemplate
	path      string
	dbPath    string
	db        *sql.DB
}

func sessionTemplateDBPath(path string) string {
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".json") {
		return path[:len(path)-5] + ".db"
	}
	if strings.HasSuffix(lower, ".db") || strings.HasSuffix(lower, ".sqlite") {
		return path
	}
	return path + ".db"
}

const sessionTemplateSchema = `
CREATE TABLE IF NOT EXISTS session_templates (
	seq INTEGER NOT NULL,
	name TEXT PRIMARY KEY,
	tool TEXT NOT NULL DEFAULT '',
	project_path TEXT NOT NULL DEFAULT '',
	model_config TEXT NOT NULL DEFAULT '',
	yolo_mode INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS session_template_env_vars (
	template_name TEXT NOT NULL,
	env_key TEXT NOT NULL,
	env_val TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (template_name, env_key)
);
`

// NewSessionTemplateManager creates a SessionTemplateManager that persists
// to SQLite alongside the given path (auto-migrating any legacy .json file).
func NewSessionTemplateManager(path string) (*SessionTemplateManager, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("session_template: resolve path: %w", err)
	}
	m := &SessionTemplateManager{
		templates: make([]SessionTemplate, 0),
		path:      absPath,
		dbPath:    sessionTemplateDBPath(absPath),
	}
	if err := m.openDB(); err != nil {
		return nil, err
	}
	if err := m.load(); err != nil {
		_ = m.Close()
		return nil, err
	}
	return m, nil
}

// Close releases the underlying SQLite handle.
func (m *SessionTemplateManager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	db := m.db
	m.db = nil
	m.mu.Unlock()
	if db == nil {
		return nil
	}
	return db.Close()
}

func (m *SessionTemplateManager) openDB() error {
	if err := os.MkdirAll(filepath.Dir(m.dbPath), 0o755); err != nil {
		return fmt.Errorf("session_template: create dir: %w", err)
	}
	dsn := m.dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("session_template: open db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(sessionTemplateSchema); err != nil {
		_ = db.Close()
		return fmt.Errorf("session_template: init schema: %w", err)
	}
	m.db = db
	return nil
}

// Create adds a new template.
func (m *SessionTemplateManager) Create(tpl SessionTemplate) error {
	if tpl.Name == "" {
		return fmt.Errorf("session_template: name is required")
	}
	if tpl.Tool == "" {
		return fmt.Errorf("session_template: tool is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.templates {
		if t.Name == tpl.Name {
			return fmt.Errorf("session_template: template %q already exists", tpl.Name)
		}
	}
	tpl.CreatedAt = time.Now().Format(time.RFC3339)
	m.templates = append(m.templates, tpl)
	return m.save()
}

// Get returns the template with the given name.
func (m *SessionTemplateManager) Get(name string) (*SessionTemplate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := range m.templates {
		if m.templates[i].Name == name {
			tpl := m.templates[i]
			return &tpl, nil
		}
	}
	return nil, fmt.Errorf("session_template: template %q not found", name)
}

// List returns all templates.
func (m *SessionTemplateManager) List() []SessionTemplate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]SessionTemplate, len(m.templates))
	copy(result, m.templates)
	return result
}

// Delete removes the template with the given name.
func (m *SessionTemplateManager) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.templates {
		if t.Name == name {
			m.templates = append(m.templates[:i], m.templates[i+1:]...)
			return m.save()
		}
	}
	return fmt.Errorf("session_template: template %q not found", name)
}

// MarshalTemplate serializes a SessionTemplate to JSON.
func MarshalTemplate(tpl SessionTemplate) ([]byte, error) {
	return json.Marshal(tpl)
}

// UnmarshalTemplate deserializes JSON into a SessionTemplate.
func UnmarshalTemplate(data []byte) (SessionTemplate, error) {
	var tpl SessionTemplate
	if err := json.Unmarshal(data, &tpl); err != nil {
		return SessionTemplate{}, fmt.Errorf("session_template: unmarshal: %w", err)
	}
	if tpl.Name == "" {
		return SessionTemplate{}, fmt.Errorf("name is required")
	}
	if tpl.Tool == "" {
		return SessionTemplate{}, fmt.Errorf("tool is required")
	}
	return tpl, nil
}

func (m *SessionTemplateManager) load() error {
	if m.path != m.dbPath {
		if data, err := os.ReadFile(m.path); err == nil {
			if len(data) > 0 {
				var legacy []SessionTemplate
				if uerr := json.Unmarshal(data, &legacy); uerr != nil {
					return fmt.Errorf("session_template: unmarshal: %w", uerr)
				}
				m.templates = legacy
				if serr := m.save(); serr != nil {
					return serr
				}
			}
			_ = os.Rename(m.path, m.path+".migrated")
			return nil
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("session_template: read file: %w", err)
		}
	}
	rows, err := m.db.Query(`SELECT name, tool, project_path, model_config, yolo_mode, created_at FROM session_templates ORDER BY seq ASC`)
	if err != nil {
		return fmt.Errorf("session_template: query: %w", err)
	}
	defer rows.Close()
	byName := make(map[string]int)
	var loaded []SessionTemplate
	for rows.Next() {
		var tpl SessionTemplate
		var yolo int
		if err := rows.Scan(&tpl.Name, &tpl.Tool, &tpl.ProjectPath, &tpl.ModelConfig, &yolo, &tpl.CreatedAt); err != nil {
			return fmt.Errorf("session_template: scan: %w", err)
		}
		tpl.YoloMode = yolo != 0
		byName[tpl.Name] = len(loaded)
		loaded = append(loaded, tpl)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("session_template: iterate: %w", err)
	}
	_ = rows.Close()
	envRows, err := m.db.Query(`SELECT template_name, env_key, env_val FROM session_template_env_vars`)
	if err != nil {
		return fmt.Errorf("session_template: query env: %w", err)
	}
	defer envRows.Close()
	for envRows.Next() {
		var name, k, v string
		if err := envRows.Scan(&name, &k, &v); err != nil {
			return fmt.Errorf("session_template: scan env: %w", err)
		}
		if idx, ok := byName[name]; ok {
			if loaded[idx].EnvVars == nil {
				loaded[idx].EnvVars = make(map[string]string)
			}
			loaded[idx].EnvVars[k] = v
		}
	}
	if err := envRows.Err(); err != nil {
		return fmt.Errorf("session_template: iterate env: %w", err)
	}
	if loaded == nil {
		loaded = make([]SessionTemplate, 0)
	}
	m.templates = loaded
	return nil
}

func (m *SessionTemplateManager) save() error {
	if m.db == nil {
		if err := m.openDB(); err != nil {
			return err
		}
	}
	tx, err := m.db.Begin()
	if err != nil {
		return fmt.Errorf("session_template: begin tx: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM session_template_env_vars`); err != nil {
		return fmt.Errorf("session_template: clear env: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM session_templates`); err != nil {
		return fmt.Errorf("session_template: clear templates: %w", err)
	}
	if len(m.templates) > 0 {
		tplStmt, err := tx.Prepare(`INSERT INTO session_templates(seq, name, tool, project_path, model_config, yolo_mode, created_at) VALUES(?,?,?,?,?,?,?)`)
		if err != nil {
			return fmt.Errorf("session_template: prepare insert: %w", err)
		}
		envStmt, err := tx.Prepare(`INSERT INTO session_template_env_vars(template_name, env_key, env_val) VALUES(?,?,?)`)
		if err != nil {
			_ = tplStmt.Close()
			return fmt.Errorf("session_template: prepare env insert: %w", err)
		}
		for i, tpl := range m.templates {
			yolo := 0
			if tpl.YoloMode {
				yolo = 1
			}
			if _, err := tplStmt.Exec(i, tpl.Name, tpl.Tool, tpl.ProjectPath, tpl.ModelConfig, yolo, tpl.CreatedAt); err != nil {
				_ = envStmt.Close()
				_ = tplStmt.Close()
				return fmt.Errorf("session_template: insert: %w", err)
			}
			for k, v := range tpl.EnvVars {
				if _, err := envStmt.Exec(tpl.Name, k, v); err != nil {
					_ = envStmt.Close()
					_ = tplStmt.Close()
					return fmt.Errorf("session_template: insert env: %w", err)
				}
			}
		}
		_ = envStmt.Close()
		_ = tplStmt.Close()
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("session_template: commit: %w", err)
	}
	return nil
}
