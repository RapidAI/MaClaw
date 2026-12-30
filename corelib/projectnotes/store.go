package projectnotes

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

const (
	ScopeProject = "project"
	ScopeBot     = "bot"

	AliasRepo         = "repo"
	AliasName         = "name"
	AliasWorkspaceDir = "workspace_dir"

	CategoryRule      = "rule"
	CategoryDecision  = "decision"
	CategoryPitfall   = "pitfall"
	CategoryReference = "reference"

	StatusActive     = "active"
	StatusSuperseded = "superseded"
	StatusArchived   = "archived"

	EditedByBot  = "bot"
	EditedByUser = "user"

	NoteSourceKind = "mbot_project_note"

	MaxTitleRunes       = 120
	MaxSummaryRunes     = 200
	MaxContentBytes     = 8 * 1024
	MaxWritesPerRun     = 5
	SoftMaxActiveNotes  = 200
	L1MaxNotes          = 15
	L1MaxApproxTokens   = 1500
	RestoreWindowDays   = 30
	MaxProjectDirListed = 20
)

var (
	ErrNotFound          = errors.New("project note not found")
	ErrVersionConflict   = errors.New("project note version conflict")
	ErrProtectedUserNote = errors.New("pinned user-edited note cannot be overwritten or deleted by bot without confirmation")
	ErrCredentialRefused = errors.New("project note must not contain plaintext credentials or secrets")
	ErrRunWriteLimit     = errors.New("per-run project note write limit reached")
)

// OwnerKey encodes (tenantID, userID) as a human-readable, collision-free key
// for corelib/knowledge owner_user isolation without NUL bytes.
func OwnerKey(tenantID, userID string) string {
	return url.PathEscape(strings.TrimSpace(tenantID)) + "/" + url.PathEscape(strings.TrimSpace(userID))
}

// Project represents one logical project shared across all MBot instances of a user.
type Project struct {
	ID           string   `json:"id"`
	TenantID     string   `json:"tenant_id"`
	UserID       string   `json:"user_id"`
	DisplayName  string   `json:"display_name"`
	CollectionID string   `json:"collection_id"`
	PrimaryRepo  string   `json:"primary_repo"`
	Aliases      []Alias  `json:"aliases,omitempty"`
	ActiveNotes  int      `json:"active_notes,omitempty"`
	CreatedAt    int64    `json:"created_at"`
	UpdatedAt    int64    `json:"updated_at"`
}

// Alias binds a repo slug, human project name, or workspace directory to a Project.
type Alias struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	CreatedAt int64  `json:"created_at"`
}

// Note represents one persisted project or bot note entry.
type Note struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenant_id"`
	UserID       string `json:"user_id"`
	ScopeType    string `json:"scope_type"`
	ScopeID      string `json:"scope_id"`
	SourceID     string `json:"source_id"`
	Category     string `json:"category"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	Content      string `json:"content"`
	Pinned       bool   `json:"pinned"`
	Status       string `json:"status"`
	SupersededBy string `json:"superseded_by,omitempty"`
	Version      int    `json:"version"`
	EditedBy     string `json:"edited_by"`
	SourceBotID  string `json:"source_bot_id,omitempty"`
	SourceRunID  string `json:"source_run_id,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

// SaveInput creates a new note.
type SaveInput struct {
	TenantID    string
	UserID      string
	ScopeType   string
	ScopeID     string // project_id or bot_id
	Category    string
	Title       string
	Summary     string
	Content     string
	Pinned      bool
	EditedBy    string // 'bot' or 'user'
	SourceBotID string
	SourceRunID string
}

// SaveResult returns either the created note or an existing duplicate hint.
type SaveResult struct {
	Note            Note   `json:"note"`
	DuplicateOf     *Note  `json:"duplicate_of,omitempty"`
	SoftCapWarning  string `json:"soft_cap_warning,omitempty"`
}

// UpdateInput modifies an existing note.
type UpdateInput struct {
	TenantID        string
	UserID          string
	NoteID          string
	ExpectedVersion int // 0 skips optimistic lock check
	Title           string
	Summary         string
	Content         string
	HasContent      bool
	Category        string
	Pinned          *bool
	Actor           string // 'bot' or 'user'
	SourceBotID     string
	SourceRunID     string
}

// ListFilter queries notes.
type ListFilter struct {
	TenantID  string
	UserID    string
	ScopeType string
	ScopeID   string
	Status    string // default 'active'; 'all' returns active+superseded+archived
	Limit     int
}

// Store co-locates MBot project-note relational tables inside corelib/knowledge's
// SQLite database so metadata and FTS/vector retrieval stay in one DB file.
type Store struct {
	kb     *knowledge.SQLiteStore
	db     *sql.DB
	ownsKB bool

	runWritesMu sync.Mutex
	runWrites   map[string]int
}

// Open opens (or creates) a shared knowledge.db and initializes project-notes tables.
func Open(dbPath string) (*Store, error) {
	kb, err := knowledge.NewSQLiteStore(dbPath)
	if err != nil {
		return nil, err
	}
	s, err := New(kb)
	if err != nil {
		_ = kb.Close()
		return nil, err
	}
	s.ownsKB = true
	return s, nil
}

// New attaches project-notes tables onto an existing knowledge.SQLiteStore.
func New(kb *knowledge.SQLiteStore) (*Store, error) {
	if kb == nil || kb.DB() == nil {
		return nil, fmt.Errorf("projectnotes: knowledge store is nil")
	}
	s := &Store{
		kb:        kb,
		db:        kb.DB(),
		runWrites: map[string]int{},
	}
	if err := s.ensureSchema(context.Background()); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	if s.ownsKB && s.kb != nil {
		return s.kb.Close()
	}
	return nil
}

func (s *Store) KnowledgeStore() *knowledge.SQLiteStore {
	if s == nil {
		return nil
	}
	return s.kb
}

func (s *Store) ensureSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS mbot_projects (
			id              TEXT PRIMARY KEY,
			tenant_id       TEXT NOT NULL,
			user_id         TEXT NOT NULL,
			display_name    TEXT NOT NULL,
			collection_id   TEXT NOT NULL,
			primary_repo    TEXT NOT NULL DEFAULT '',
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_mbot_projects_owner
			ON mbot_projects(tenant_id, user_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS mbot_project_aliases (
			id              TEXT PRIMARY KEY,
			project_id      TEXT NOT NULL,
			tenant_id       TEXT NOT NULL,
			user_id         TEXT NOT NULL,
			alias_kind      TEXT NOT NULL,
			alias_norm      TEXT NOT NULL,
			alias_raw       TEXT NOT NULL,
			created_at      INTEGER NOT NULL,
			FOREIGN KEY (project_id) REFERENCES mbot_projects(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_mbot_project_aliases_unique
			ON mbot_project_aliases(tenant_id, user_id, alias_kind, alias_norm)`,
		`CREATE INDEX IF NOT EXISTS idx_mbot_project_aliases_project
			ON mbot_project_aliases(project_id)`,
		`CREATE TABLE IF NOT EXISTS mbot_session_projects (
			session_id      TEXT PRIMARY KEY,
			tenant_id       TEXT NOT NULL,
			user_id         TEXT NOT NULL,
			project_id      TEXT NOT NULL,
			bound_by        TEXT NOT NULL,
			updated_at      INTEGER NOT NULL,
			FOREIGN KEY (project_id) REFERENCES mbot_projects(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS mbot_note_entries (
			id              TEXT PRIMARY KEY,
			tenant_id       TEXT NOT NULL,
			user_id         TEXT NOT NULL,
			scope_type      TEXT NOT NULL,
			scope_id        TEXT NOT NULL,
			source_id       TEXT NOT NULL,
			category        TEXT NOT NULL,
			title           TEXT NOT NULL,
			title_norm      TEXT NOT NULL,
			summary         TEXT NOT NULL,
			content         TEXT NOT NULL DEFAULT '',
			pinned          INTEGER NOT NULL DEFAULT 0,
			status          TEXT NOT NULL DEFAULT 'active',
			superseded_by   TEXT NOT NULL DEFAULT '',
			version         INTEGER NOT NULL DEFAULT 1,
			edited_by       TEXT NOT NULL DEFAULT 'bot',
			source_bot_id   TEXT NOT NULL DEFAULT '',
			source_run_id   TEXT NOT NULL DEFAULT '',
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_mbot_note_entries_scope_active
			ON mbot_note_entries(tenant_id, user_id, scope_type, scope_id, status, pinned DESC, created_at ASC)`,
		`CREATE INDEX IF NOT EXISTS idx_mbot_note_entries_title
			ON mbot_note_entries(tenant_id, user_id, scope_type, scope_id, status, title_norm)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("projectnotes schema: %w", err)
		}
	}
	return nil
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func normalizeCategory(cat string) string {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case CategoryRule:
		return CategoryRule
	case CategoryDecision:
		return CategoryDecision
	case CategoryPitfall:
		return CategoryPitfall
	case CategoryReference:
		return CategoryReference
	default:
		return CategoryRule
	}
}

func normalizeAliasKind(kind string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case AliasRepo:
		return AliasRepo, nil
	case AliasName:
		return AliasName, nil
	case AliasWorkspaceDir:
		return AliasWorkspaceDir, nil
	default:
		return "", fmt.Errorf("invalid alias kind %q", kind)
	}
}

// Credential detection uses protocol/runtime fixed token formats only (never natural-language word lists).
var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`(?i)\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`(?i)\bglpat-[A-Za-z0-9\-_]{16,}\b`),
	regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9\-_]{20,}\b`),
	regexp.MustCompile(`(?i)\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)(?:api[_-]?key|access[_-]?token|secret[_-]?key|password|passwd|bearer)\s*[:=]\s*["']?[A-Za-z0-9_\-\.\/\+]{12,}`),
}

// ContainsPlaintextCredential reports whether text carries a fixed-format secret
// token, private key block, or inline credential assignment.
func ContainsPlaintextCredential(texts ...string) bool {
	for _, text := range texts {
		for _, re := range credentialPatterns {
			if re.MatchString(text) {
				return true
			}
		}
	}
	return false
}

func validateNoteFields(title, summary, content string) (string, string, string, error) {
	title = strings.TrimSpace(title)
	summary = strings.TrimSpace(summary)
	content = strings.TrimSpace(content)
	if title == "" {
		return "", "", "", fmt.Errorf("title is required")
	}
	if summary == "" {
		summary = title
	}
	if content == "" {
		content = summary
	}
	if utf8.RuneCountInString(title) > MaxTitleRunes {
		return "", "", "", fmt.Errorf("title exceeds %d characters", MaxTitleRunes)
	}
	if utf8.RuneCountInString(summary) > MaxSummaryRunes {
		return "", "", "", fmt.Errorf("summary exceeds %d characters", MaxSummaryRunes)
	}
	if len(content) > MaxContentBytes {
		return "", "", "", fmt.Errorf("content exceeds %d bytes", MaxContentBytes)
	}
	if ContainsPlaintextCredential(title, summary, content) {
		return "", "", "", ErrCredentialRefused
	}
	return title, summary, content, nil
}

func (s *Store) checkRunWriteQuota(actor, runID string) error {
	if actor == EditedByUser {
		return nil
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil
	}
	s.runWritesMu.Lock()
	defer s.runWritesMu.Unlock()
	if s.runWrites[runID] >= MaxWritesPerRun {
		return ErrRunWriteLimit
	}
	return nil
}

func (s *Store) bumpRunWriteQuota(actor, runID string) {
	if actor == EditedByUser {
		return
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	s.runWritesMu.Lock()
	defer s.runWritesMu.Unlock()
	if len(s.runWrites) > 2048 {
		s.runWrites = map[string]int{}
	}
	s.runWrites[runID]++
}

// ResolveProject finds an existing logical project by ID, repo, name, or workspace_dir.
func (s *Store) ResolveProject(ctx context.Context, tenantID, userID, query string) (*Project, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, ErrNotFound
	}
	if p, err := s.GetProject(ctx, tenantID, userID, query); err == nil {
		return p, nil
	}
	norm := normalizeKey(query)
	var projectID string
	err := s.db.QueryRowContext(ctx,
		`SELECT project_id FROM mbot_project_aliases
		 WHERE tenant_id = ? AND user_id = ? AND alias_norm = ?
		 ORDER BY CASE alias_kind WHEN 'repo' THEN 0 WHEN 'name' THEN 1 ELSE 2 END
		 LIMIT 1`,
		tenantID, userID, norm,
	).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetProject(ctx, tenantID, userID, projectID)
}

// ResolveOrCreateProject resolves an existing project by alias or creates a new one.
func (s *Store) ResolveOrCreateProject(ctx context.Context, tenantID, userID, aliasKind, rawValue, displayName string) (*Project, error) {
	kind, err := normalizeAliasKind(aliasKind)
	if err != nil {
		return nil, err
	}
	rawValue = strings.TrimSpace(rawValue)
	if rawValue == "" {
		return nil, fmt.Errorf("project identifier is required")
	}
	if p, err := s.ResolveProject(ctx, tenantID, userID, rawValue); err == nil {
		if kind == AliasRepo && strings.TrimSpace(p.PrimaryRepo) == "" {
			_, _ = s.db.ExecContext(ctx,
				`UPDATE mbot_projects SET primary_repo = ?, updated_at = ? WHERE id = ?`,
				rawValue, time.Now().Unix(), p.ID,
			)
			p.PrimaryRepo = rawValue
		}
		_ = s.AddAlias(ctx, tenantID, userID, p.ID, kind, rawValue)
		return p, nil
	}
	if strings.TrimSpace(displayName) == "" {
		displayName = rawValue
	}
	owner := OwnerKey(tenantID, userID)
	col, err := s.kb.CreateManualCollection(ctx, owner, "project:"+displayName)
	if err != nil {
		return nil, fmt.Errorf("create knowledge collection: %w", err)
	}
	now := time.Now().Unix()
	p := &Project{
		ID:           newID("proj"),
		TenantID:     strings.TrimSpace(tenantID),
		UserID:       strings.TrimSpace(userID),
		DisplayName:  strings.TrimSpace(displayName),
		CollectionID: col.ID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if kind == AliasRepo {
		p.PrimaryRepo = rawValue
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO mbot_projects(id, tenant_id, user_id, display_name, collection_id, primary_repo, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.TenantID, p.UserID, p.DisplayName, p.CollectionID, p.PrimaryRepo, now, now,
	); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO mbot_project_aliases(id, project_id, tenant_id, user_id, alias_kind, alias_norm, alias_raw, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		newID("palias"), p.ID, p.TenantID, p.UserID, kind, normalizeKey(rawValue), rawValue, now,
	); err != nil {
		return nil, err
	}
	if kind != AliasName && normalizeKey(displayName) != normalizeKey(rawValue) {
		_, _ = tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO mbot_project_aliases(id, project_id, tenant_id, user_id, alias_kind, alias_norm, alias_raw, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			newID("palias"), p.ID, p.TenantID, p.UserID, AliasName, normalizeKey(displayName), displayName, now,
		)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetProject(ctx, tenantID, userID, p.ID)
}

func (s *Store) GetProject(ctx context.Context, tenantID, userID, projectID string) (*Project, error) {
	var p Project
	err := s.db.QueryRowContext(ctx,
		`SELECT id, tenant_id, user_id, display_name, collection_id, primary_repo, created_at, updated_at
		 FROM mbot_projects WHERE id = ? AND tenant_id = ? AND user_id = ?`,
		strings.TrimSpace(projectID), strings.TrimSpace(tenantID), strings.TrimSpace(userID),
	).Scan(&p.ID, &p.TenantID, &p.UserID, &p.DisplayName, &p.CollectionID, &p.PrimaryRepo, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, alias_kind, alias_raw, created_at
		 FROM mbot_project_aliases WHERE project_id = ? ORDER BY created_at ASC`, p.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var a Alias
			if rows.Scan(&a.ID, &a.ProjectID, &a.Kind, &a.Value, &a.CreatedAt) == nil {
				p.Aliases = append(p.Aliases, a)
			}
		}
	}
	_ = s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM mbot_note_entries
		 WHERE tenant_id = ? AND user_id = ? AND scope_type = ? AND scope_id = ? AND status = ?`,
		p.TenantID, p.UserID, ScopeProject, p.ID, StatusActive,
	).Scan(&p.ActiveNotes)
	return &p, nil
}

func (s *Store) ListProjects(ctx context.Context, tenantID, userID string, limit int) ([]Project, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, tenant_id, user_id, display_name, collection_id, primary_repo, created_at, updated_at
		 FROM mbot_projects WHERE tenant_id = ? AND user_id = ?
		 ORDER BY updated_at DESC, id ASC LIMIT ?`,
		strings.TrimSpace(tenantID), strings.TrimSpace(userID), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.TenantID, &p.UserID, &p.DisplayName, &p.CollectionID, &p.PrimaryRepo, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	for i := range out {
		_ = s.db.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM mbot_note_entries
			 WHERE tenant_id = ? AND user_id = ? AND scope_type = ? AND scope_id = ? AND status = ?`,
			out[i].TenantID, out[i].UserID, ScopeProject, out[i].ID, StatusActive,
		).Scan(&out[i].ActiveNotes)
	}
	return out, nil
}

func (s *Store) AddAlias(ctx context.Context, tenantID, userID, projectID, kind, rawValue string) error {
	normKind, err := normalizeAliasKind(kind)
	if err != nil {
		return err
	}
	rawValue = strings.TrimSpace(rawValue)
	if rawValue == "" {
		return fmt.Errorf("alias value is required")
	}
	if _, err := s.GetProject(ctx, tenantID, userID, projectID); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO mbot_project_aliases(id, project_id, tenant_id, user_id, alias_kind, alias_norm, alias_raw, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		newID("palias"), projectID, strings.TrimSpace(tenantID), strings.TrimSpace(userID), normKind, normalizeKey(rawValue), rawValue, time.Now().Unix(),
	)
	if err == nil && normKind == AliasRepo {
		_, _ = s.db.ExecContext(ctx,
			`UPDATE mbot_projects SET primary_repo = CASE WHEN primary_repo = '' THEN ? ELSE primary_repo END, updated_at = ?
			 WHERE id = ?`, rawValue, time.Now().Unix(), projectID,
		)
	}
	return err
}

// MergeProjects moves all aliases, notes, session bindings, and knowledge collection
// members from fromID into intoID inside a single SQLite transaction.
func (s *Store) MergeProjects(ctx context.Context, tenantID, userID, fromID, intoID string) (*Project, error) {
	fromID = strings.TrimSpace(fromID)
	intoID = strings.TrimSpace(intoID)
	if fromID == "" || intoID == "" || fromID == intoID {
		return nil, fmt.Errorf("from_project_id and into_project_id must be distinct non-empty IDs")
	}
	fromProj, err := s.GetProject(ctx, tenantID, userID, fromID)
	if err != nil {
		return nil, err
	}
	intoProj, err := s.GetProject(ctx, tenantID, userID, intoID)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`UPDATE mbot_project_aliases SET project_id = ? WHERE project_id = ? AND tenant_id = ? AND user_id = ?`,
		intoID, fromID, tenantID, userID,
	); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE mbot_note_entries SET scope_id = ?, updated_at = ?
		 WHERE tenant_id = ? AND user_id = ? AND scope_type = ? AND scope_id = ?`,
		intoID, now, tenantID, userID, ScopeProject, fromID,
	); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE mbot_session_projects SET project_id = ?, updated_at = ?
		 WHERE tenant_id = ? AND user_id = ? AND project_id = ?`,
		intoID, now, tenantID, userID, fromID,
	); err != nil {
		return nil, err
	}
	// Migrate knowledge_collection_members and knowledge_sources.project_path into the target project
	// so L2 semantic search under intoID immediately finds migrated notes.
	_, _ = tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO knowledge_collection_members(collection_id, source_id, added_by, created_at)
		 SELECT ?, source_id, added_by, created_at FROM knowledge_collection_members WHERE collection_id = ?`,
		intoProj.CollectionID, fromProj.CollectionID,
	)
	_, _ = tx.ExecContext(ctx,
		`DELETE FROM knowledge_collection_members WHERE collection_id = ?`,
		fromProj.CollectionID,
	)
	_, _ = tx.ExecContext(ctx,
		`UPDATE knowledge_sources SET project_path = ? WHERE project_path = ? AND owner_id = ?`,
		ScopeProject+":"+intoID, ScopeProject+":"+fromID, OwnerKey(tenantID, userID),
	)
	_, _ = tx.ExecContext(ctx,
		`UPDATE knowledge_cards SET project_path = ? WHERE project_path = ? AND owner_id = ?`,
		ScopeProject+":"+intoID, ScopeProject+":"+fromID, OwnerKey(tenantID, userID),
	)
	if intoProj.PrimaryRepo == "" && fromProj.PrimaryRepo != "" {
		_, _ = tx.ExecContext(ctx, `UPDATE mbot_projects SET primary_repo = ?, updated_at = ? WHERE id = ?`, fromProj.PrimaryRepo, now, intoID)
	} else {
		_, _ = tx.ExecContext(ctx, `UPDATE mbot_projects SET updated_at = ? WHERE id = ?`, now, intoID)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mbot_projects WHERE id = ? AND tenant_id = ? AND user_id = ?`, fromID, tenantID, userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetProject(ctx, tenantID, userID, intoID)
}

func (s *Store) BindSessionProject(ctx context.Context, tenantID, userID, sessionID, projectID, boundBy string) error {
	sessionID = strings.TrimSpace(sessionID)
	projectID = strings.TrimSpace(projectID)
	if sessionID == "" || projectID == "" {
		return fmt.Errorf("session_id and project_id are required")
	}
	if strings.TrimSpace(boundBy) == "" {
		boundBy = "note_tool"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO mbot_session_projects(session_id, tenant_id, user_id, project_id, bound_by, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id) DO UPDATE SET project_id = excluded.project_id, bound_by = excluded.bound_by, updated_at = excluded.updated_at`,
		sessionID, strings.TrimSpace(tenantID), strings.TrimSpace(userID), projectID, boundBy, time.Now().Unix(),
	)
	return err
}

func (s *Store) SessionProject(ctx context.Context, tenantID, userID, sessionID string) (*Project, error) {
	var projectID string
	err := s.db.QueryRowContext(ctx,
		`SELECT project_id FROM mbot_session_projects WHERE session_id = ? AND tenant_id = ? AND user_id = ?`,
		strings.TrimSpace(sessionID), strings.TrimSpace(tenantID), strings.TrimSpace(userID),
	).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetProject(ctx, tenantID, userID, projectID)
}

func (s *Store) indexNoteInKnowledge(ctx context.Context, note Note, collectionID string) (string, error) {
	owner := OwnerKey(note.TenantID, note.UserID)
	sourceID := strings.TrimSpace(note.SourceID)
	if sourceID == "" {
		sourceID = "mnote_" + note.ID
	}
	_ = s.kb.DeleteSource(ctx, sourceID)
	body := fmt.Sprintf("# %s\n\n%s\n\n%s", note.Title, note.Summary, note.Content)
	src, err := s.kb.SaveText(ctx, knowledge.TextSaveRequest{
		Text:        body,
		Title:       note.Title,
		Kind:        knowledge.SourceKindText,
		OwnerID:     owner,
		TenantID:    note.TenantID,
		ProjectPath: note.ScopeType + ":" + note.ScopeID,
		SaveScope:   knowledge.SaveScopeProject,
		Labels:      []string{NoteSourceKind, note.ScopeType, note.Category},
		ForceID:     sourceID,
	})
	if err != nil {
		return "", err
	}
	if collectionID != "" {
		_ = s.kb.AddCollectionMember(ctx, owner, collectionID, src.ID, knowledge.CollectionAddedByProject)
	}
	return src.ID, nil
}

func (s *Store) collectionIDForScope(ctx context.Context, tenantID, userID, scopeType, scopeID string) string {
	if scopeType == ScopeProject {
		if p, err := s.GetProject(ctx, tenantID, userID, scopeID); err == nil {
			return p.CollectionID
		}
	}
	return ""
}

// SaveNote inserts a new active note, enforcing credential checks, size limits,
// per-run write caps, and same-title deduplication hints.
func (s *Store) SaveNote(ctx context.Context, in SaveInput) (SaveResult, error) {
	scopeType := strings.ToLower(strings.TrimSpace(in.ScopeType))
	if scopeType != ScopeProject && scopeType != ScopeBot {
		return SaveResult{}, fmt.Errorf("scope_type must be project or bot")
	}
	scopeID := strings.TrimSpace(in.ScopeID)
	if scopeID == "" {
		return SaveResult{}, fmt.Errorf("scope_id is required")
	}
	actor := strings.ToLower(strings.TrimSpace(in.EditedBy))
	if actor != EditedByUser {
		actor = EditedByBot
	}
	if err := s.checkRunWriteQuota(actor, in.SourceRunID); err != nil {
		return SaveResult{}, err
	}
	title, summary, content, err := validateNoteFields(in.Title, in.Summary, in.Content)
	if err != nil {
		return SaveResult{}, err
	}
	titleNorm := normalizeKey(title)
	if existing, err := s.findActiveByTitle(ctx, in.TenantID, in.UserID, scopeType, scopeID, titleNorm); err == nil {
		return SaveResult{Note: *existing, DuplicateOf: existing}, nil
	}

	now := time.Now().Unix()
	note := Note{
		ID:          newID("note"),
		TenantID:    strings.TrimSpace(in.TenantID),
		UserID:      strings.TrimSpace(in.UserID),
		ScopeType:   scopeType,
		ScopeID:     scopeID,
		Category:    normalizeCategory(in.Category),
		Title:       title,
		Summary:     summary,
		Content:     content,
		Pinned:      in.Pinned,
		Status:      StatusActive,
		Version:     1,
		EditedBy:    actor,
		SourceBotID: strings.TrimSpace(in.SourceBotID),
		SourceRunID: strings.TrimSpace(in.SourceRunID),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	colID := s.collectionIDForScope(ctx, note.TenantID, note.UserID, note.ScopeType, note.ScopeID)
	sourceID, err := s.indexNoteInKnowledge(ctx, note, colID)
	if err != nil {
		return SaveResult{}, err
	}
	note.SourceID = sourceID

	pinnedInt := 0
	if note.Pinned {
		pinnedInt = 1
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO mbot_note_entries(
			id, tenant_id, user_id, scope_type, scope_id, source_id, category,
			title, title_norm, summary, content, pinned, status, superseded_by,
			version, edited_by, source_bot_id, source_run_id, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 1, ?, ?, ?, ?, ?)`,
		note.ID, note.TenantID, note.UserID, note.ScopeType, note.ScopeID, note.SourceID, note.Category,
		note.Title, titleNorm, note.Summary, note.Content, pinnedInt, StatusActive,
		note.EditedBy, note.SourceBotID, note.SourceRunID, now, now,
	); err != nil {
		_ = s.kb.DeleteSource(ctx, sourceID)
		return SaveResult{}, err
	}
	if scopeType == ScopeProject {
		_, _ = s.db.ExecContext(ctx, `UPDATE mbot_projects SET updated_at = ? WHERE id = ?`, now, scopeID)
	}
	s.bumpRunWriteQuota(actor, in.SourceRunID)

	res := SaveResult{Note: note}
	var activeCount int
	if s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM mbot_note_entries WHERE tenant_id = ? AND user_id = ? AND scope_type = ? AND scope_id = ? AND status = ?`,
		note.TenantID, note.UserID, note.ScopeType, note.ScopeID, StatusActive,
	).Scan(&activeCount) == nil && activeCount >= (SoftMaxActiveNotes*80)/100 {
		res.SoftCapWarning = fmt.Sprintf("active notes (%d/%d) approaching soft limit; consider merging or archiving stale notes", activeCount, SoftMaxActiveNotes)
	}
	return res, nil
}

func (s *Store) findActiveByTitle(ctx context.Context, tenantID, userID, scopeType, scopeID, titleNorm string) (*Note, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, tenant_id, user_id, scope_type, scope_id, source_id, category, title, summary, content,
		        pinned, status, superseded_by, version, edited_by, source_bot_id, source_run_id, created_at, updated_at
		 FROM mbot_note_entries
		 WHERE tenant_id = ? AND user_id = ? AND scope_type = ? AND scope_id = ? AND status = ? AND title_norm = ?
		 LIMIT 1`,
		strings.TrimSpace(tenantID), strings.TrimSpace(userID), scopeType, scopeID, StatusActive, titleNorm,
	)
	return scanNote(row)
}

func (s *Store) GetNote(ctx context.Context, tenantID, userID, noteID string) (*Note, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, tenant_id, user_id, scope_type, scope_id, source_id, category, title, summary, content,
		        pinned, status, superseded_by, version, edited_by, source_bot_id, source_run_id, created_at, updated_at
		 FROM mbot_note_entries
		 WHERE id = ? AND tenant_id = ? AND user_id = ?`,
		strings.TrimSpace(noteID), strings.TrimSpace(tenantID), strings.TrimSpace(userID),
	)
	return scanNote(row)
}

func (s *Store) UpdateNote(ctx context.Context, in UpdateInput) (*Note, error) {
	actor := strings.ToLower(strings.TrimSpace(in.Actor))
	if actor != EditedByUser {
		actor = EditedByBot
	}
	if err := s.checkRunWriteQuota(actor, in.SourceRunID); err != nil {
		return nil, err
	}
	cur, err := s.GetNote(ctx, in.TenantID, in.UserID, in.NoteID)
	if err != nil {
		return nil, err
	}
	if actor == EditedByBot && cur.EditedBy == EditedByUser && cur.Pinned {
		return nil, ErrProtectedUserNote
	}
	if in.ExpectedVersion > 0 && cur.Version != in.ExpectedVersion {
		return nil, ErrVersionConflict
	}
	title := cur.Title
	if strings.TrimSpace(in.Title) != "" {
		title = in.Title
	}
	summary := cur.Summary
	if strings.TrimSpace(in.Summary) != "" {
		summary = in.Summary
	}
	content := cur.Content
	if in.HasContent {
		content = in.Content
	}
	title, summary, content, err = validateNoteFields(title, summary, content)
	if err != nil {
		return nil, err
	}
	cat := cur.Category
	if strings.TrimSpace(in.Category) != "" {
		cat = normalizeCategory(in.Category)
	}
	pinned := cur.Pinned
	if in.Pinned != nil {
		pinned = *in.Pinned
	}
	updated := *cur
	updated.Title = title
	updated.Summary = summary
	updated.Content = content
	updated.Category = cat
	updated.Pinned = pinned
	updated.Version = cur.Version + 1
	updated.EditedBy = actor
	updated.UpdatedAt = time.Now().Unix()

	if updated.Status == StatusActive {
		colID := s.collectionIDForScope(ctx, updated.TenantID, updated.UserID, updated.ScopeType, updated.ScopeID)
		srcID, err := s.indexNoteInKnowledge(ctx, updated, colID)
		if err != nil {
			return nil, err
		}
		updated.SourceID = srcID
	}

	pinnedInt := 0
	if updated.Pinned {
		pinnedInt = 1
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE mbot_note_entries
		 SET title = ?, title_norm = ?, summary = ?, content = ?, category = ?, pinned = ?,
		     source_id = ?, version = ?, edited_by = ?, updated_at = ?
		 WHERE id = ? AND tenant_id = ? AND user_id = ? AND version = ?`,
		updated.Title, normalizeKey(updated.Title), updated.Summary, updated.Content, updated.Category, pinnedInt,
		updated.SourceID, updated.Version, updated.EditedBy, updated.UpdatedAt,
		updated.ID, updated.TenantID, updated.UserID, cur.Version,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrVersionConflict
	}
	s.bumpRunWriteQuota(actor, in.SourceRunID)
	return &updated, nil
}

// SupersedeNote marks oldNoteID as superseded, removes it from active L2 retrieval,
// and saves the replacement note in the same scope.
func (s *Store) SupersedeNote(ctx context.Context, oldNoteID string, replacement SaveInput) (*Note, error) {
	actor := strings.ToLower(strings.TrimSpace(replacement.EditedBy))
	if actor != EditedByUser {
		actor = EditedByBot
	}
	old, err := s.GetNote(ctx, replacement.TenantID, replacement.UserID, oldNoteID)
	if err != nil {
		return nil, err
	}
	if actor == EditedByBot && old.EditedBy == EditedByUser && old.Pinned {
		return nil, ErrProtectedUserNote
	}
	if err := s.checkRunWriteQuota(actor, replacement.SourceRunID); err != nil {
		return nil, err
	}
	if _, _, _, err := validateNoteFields(replacement.Title, replacement.Summary, replacement.Content); err != nil {
		return nil, err
	}
	if replacement.ScopeType == "" {
		replacement.ScopeType = old.ScopeType
	}
	if replacement.ScopeID == "" {
		replacement.ScopeID = old.ScopeID
	}
	// First mark old as superseded so the replacement can reuse the exact same title if needed.
	now := time.Now().Unix()
	if _, err := s.db.ExecContext(ctx,
		`UPDATE mbot_note_entries SET status = ?, updated_at = ? WHERE id = ? AND tenant_id = ? AND user_id = ?`,
		StatusSuperseded, now, old.ID, old.TenantID, old.UserID,
	); err != nil {
		return nil, err
	}
	if old.SourceID != "" {
		_ = s.kb.DeleteSource(ctx, old.SourceID)
	}
	saved, err := s.SaveNote(ctx, replacement)
	if err != nil || saved.DuplicateOf != nil {
		// Roll back old status on save failure or collision with another active note.
		_, _ = s.db.ExecContext(ctx,
			`UPDATE mbot_note_entries SET status = ?, updated_at = ? WHERE id = ? AND tenant_id = ? AND user_id = ?`,
			StatusActive, now, old.ID, old.TenantID, old.UserID,
		)
		colID := s.collectionIDForScope(ctx, old.TenantID, old.UserID, old.ScopeType, old.ScopeID)
		_, _ = s.indexNoteInKnowledge(ctx, *old, colID)
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("replacement title conflicts with existing active note %s", saved.DuplicateOf.ID)
	}
	_, _ = s.db.ExecContext(ctx,
		`UPDATE mbot_note_entries SET superseded_by = ?, updated_at = ? WHERE id = ? AND tenant_id = ? AND user_id = ?`,
		saved.Note.ID, now, old.ID, old.TenantID, old.UserID,
	)
	return &saved.Note, nil
}

// DeleteNote archives a note (keeping 30-day restore history) and removes its
// active search index from corelib/knowledge.
func (s *Store) DeleteNote(ctx context.Context, tenantID, userID, noteID, actor string) error {
	actor = strings.ToLower(strings.TrimSpace(actor))
	if actor != EditedByUser {
		actor = EditedByBot
	}
	cur, err := s.GetNote(ctx, tenantID, userID, noteID)
	if err != nil {
		return err
	}
	if actor == EditedByBot && cur.EditedBy == EditedByUser && cur.Pinned {
		return ErrProtectedUserNote
	}
	if cur.SourceID != "" {
		_ = s.kb.DeleteSource(ctx, cur.SourceID)
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE mbot_note_entries SET status = ?, updated_at = ? WHERE id = ? AND tenant_id = ? AND user_id = ?`,
		StatusArchived, time.Now().Unix(), cur.ID, cur.TenantID, cur.UserID,
	)
	return err
}

// RestoreNote revives an archived or superseded note within the 30-day window
// and re-indexes it in corelib/knowledge.
func (s *Store) RestoreNote(ctx context.Context, tenantID, userID, noteID string) (*Note, error) {
	cur, err := s.GetNote(ctx, tenantID, userID, noteID)
	if err != nil {
		return nil, err
	}
	if cur.Status == StatusActive {
		return cur, nil
	}
	cutoff := time.Now().Add(-RestoreWindowDays * 24 * time.Hour).Unix()
	if cur.UpdatedAt < cutoff {
		return nil, fmt.Errorf("note is older than %d-day restore window", RestoreWindowDays)
	}
	cur.Status = StatusActive
	cur.SupersededBy = ""
	cur.Version++
	cur.UpdatedAt = time.Now().Unix()
	colID := s.collectionIDForScope(ctx, cur.TenantID, cur.UserID, cur.ScopeType, cur.ScopeID)
	srcID, err := s.indexNoteInKnowledge(ctx, *cur, colID)
	if err != nil {
		return nil, err
	}
	cur.SourceID = srcID
	_, err = s.db.ExecContext(ctx,
		`UPDATE mbot_note_entries SET status = ?, superseded_by = '', source_id = ?, version = ?, updated_at = ?
		 WHERE id = ? AND tenant_id = ? AND user_id = ?`,
		StatusActive, cur.SourceID, cur.Version, cur.UpdatedAt, cur.ID, cur.TenantID, cur.UserID,
	)
	if err != nil {
		return nil, err
	}
	return cur, nil
}

func (s *Store) ListNotes(ctx context.Context, filter ListFilter) ([]Note, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	status := strings.ToLower(strings.TrimSpace(filter.Status))
	if status == "" {
		status = StatusActive
	}
	var conds []string
	var args []any
	conds = append(conds, "tenant_id = ?", "user_id = ?")
	args = append(args, strings.TrimSpace(filter.TenantID), strings.TrimSpace(filter.UserID))
	if st := strings.TrimSpace(filter.ScopeType); st != "" {
		conds = append(conds, "scope_type = ?")
		args = append(args, st)
	}
	if sid := strings.TrimSpace(filter.ScopeID); sid != "" {
		conds = append(conds, "scope_id = ?")
		args = append(args, sid)
	}
	if status != "all" {
		conds = append(conds, "status = ?")
		args = append(args, status)
	}
	args = append(args, limit)
	q := `SELECT id, tenant_id, user_id, scope_type, scope_id, source_id, category, title, summary, content,
	             pinned, status, superseded_by, version, edited_by, source_bot_id, source_run_id, created_at, updated_at
	      FROM mbot_note_entries
	      WHERE ` + strings.Join(conds, " AND ") + `
	      ORDER BY pinned DESC, created_at ASC, id ASC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Note
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, nil
}

// SearchNotes performs FTS/vector semantic retrieval over active notes via corelib/knowledge.
func (s *Store) SearchNotes(ctx context.Context, tenantID, userID, scopeType, scopeID, query string, limit int) ([]Note, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return s.ListNotes(ctx, ListFilter{TenantID: tenantID, UserID: userID, ScopeType: scopeType, ScopeID: scopeID, Status: StatusActive, Limit: limit})
	}
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	opts := knowledge.SearchOptions{
		Query:       query,
		OwnerID:     OwnerKey(tenantID, userID),
		TenantID:    strings.TrimSpace(tenantID),
		SourceKinds: []string{knowledge.SourceKindText},
		Labels:      []string{NoteSourceKind},
		Limit:       limit * 2,
	}
	if scopeType != "" && scopeID != "" {
		opts.ProjectPath = scopeType + ":" + scopeID
		if colID := s.collectionIDForScope(ctx, tenantID, userID, scopeType, scopeID); colID != "" {
			opts.CollectionIDs = []string{colID}
		}
	}
	hits, err := s.kb.Search(ctx, opts)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Note
	for _, hit := range hits {
		srcID := strings.TrimSpace(hit.Source.ID)
		if srcID == "" || seen[srcID] {
			continue
		}
		seen[srcID] = true
		row := s.db.QueryRowContext(ctx,
			`SELECT id, tenant_id, user_id, scope_type, scope_id, source_id, category, title, summary, content,
			        pinned, status, superseded_by, version, edited_by, source_bot_id, source_run_id, created_at, updated_at
			 FROM mbot_note_entries
			 WHERE tenant_id = ? AND user_id = ? AND source_id = ? AND status = ?
			 LIMIT 1`,
			strings.TrimSpace(tenantID), strings.TrimSpace(userID), srcID, StatusActive,
		)
		if n, err := scanNote(row); err == nil {
			if scopeType != "" && n.ScopeType != scopeType {
				continue
			}
			if scopeID != "" && n.ScopeID != scopeID {
				continue
			}
			out = append(out, *n)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// BuildL1PromptBlock renders deterministic, token-bounded L1 project & bot notes
// for injection into the dynamic context slot (never into the stable prefix).
func (s *Store) BuildL1PromptBlock(ctx context.Context, tenantID, userID, sessionID, botID string) string {
	if s == nil {
		return ""
	}
	var sections []string
	var proj *Project
	if strings.TrimSpace(sessionID) != "" {
		if p, err := s.SessionProject(ctx, tenantID, userID, sessionID); err == nil {
			proj = p
		}
	}

	var rules []Note
	if proj != nil {
		pNotes, err := s.ListNotes(ctx, ListFilter{
			TenantID:  tenantID,
			UserID:    userID,
			ScopeType: ScopeProject,
			ScopeID:   proj.ID,
			Status:    StatusActive,
			Limit:     L1MaxNotes * 2,
		})
		if err == nil {
			for _, n := range pNotes {
				if n.Pinned || n.Category == CategoryRule || n.Category == CategoryDecision {
					rules = append(rules, n)
				}
			}
		}
	}
	if strings.TrimSpace(botID) != "" {
		bNotes, err := s.ListNotes(ctx, ListFilter{
			TenantID:  tenantID,
			UserID:    userID,
			ScopeType: ScopeBot,
			ScopeID:   botID,
			Status:    StatusActive,
			Limit:     L1MaxNotes,
		})
		if err == nil {
			for _, n := range bNotes {
				if n.Pinned || n.Category == CategoryRule || n.Category == CategoryDecision {
					rules = append(rules, n)
				}
			}
		}
	}

	if len(rules) > 0 {
		var b strings.Builder
		if proj != nil {
			fmt.Fprintf(&b, "Active Project Notes (project=%s, id=%s; explicit project notes override implicit memory when conflicting):\n", proj.DisplayName, proj.ID)
		} else {
			b.WriteString("Active Bot Notes (explicit notes override implicit memory when conflicting):\n")
		}
		usedTokens := 30
		shown := 0
		for _, n := range rules {
			if shown >= L1MaxNotes {
				break
			}
			line := fmt.Sprintf("- [%s] (%s) %s: %s\n", n.ID, n.Category, n.Title, n.Summary)
			est := estimateTokens(line)
			if usedTokens+est > L1MaxApproxTokens && shown > 0 {
				break
			}
			b.WriteString(line)
			usedTokens += est
			shown++
		}
		b.WriteString("Use project_note(action=\"search\") for detailed pitfalls/references, and project_note(action=\"save\"|\"update\"|\"supersede\") when the user establishes or changes a reusable rule.")
		sections = append(sections, b.String())
	}
	if proj == nil {
		// Cold-start directory so non-repo bots (e.g. mobile QA bot) can bind
		// semantically via project_note(action="bind") even if the bot has personal notes.
		projects, err := s.ListProjects(ctx, tenantID, userID, MaxProjectDirListed)
		if err == nil && len(projects) > 0 {
			var b strings.Builder
			b.WriteString("Known user projects (call project_note(action=\"bind\", project=\"<id or name>\") if this turn works on one of them):\n")
			for _, p := range projects {
				if p.PrimaryRepo != "" {
					fmt.Fprintf(&b, "- %s (id=%s, repo=%s, notes=%d)\n", p.DisplayName, p.ID, p.PrimaryRepo, p.ActiveNotes)
				} else {
					fmt.Fprintf(&b, "- %s (id=%s, notes=%d)\n", p.DisplayName, p.ID, p.ActiveNotes)
				}
			}
			sections = append(sections, strings.TrimSpace(b.String()))
		}
	}
	return strings.Join(sections, "\n\n")
}

func estimateTokens(s string) int {
	// Conservative multilingual estimate (~1.5 runes per token for CJK/ASCII mix).
	r := utf8.RuneCountInString(s)
	return (r*2)/3 + 1
}

type noteScanner interface {
	Scan(dest ...any) error
}

func scanNote(row noteScanner) (*Note, error) {
	var n Note
	var pinnedInt int
	err := row.Scan(
		&n.ID, &n.TenantID, &n.UserID, &n.ScopeType, &n.ScopeID, &n.SourceID, &n.Category,
		&n.Title, &n.Summary, &n.Content, &pinnedInt, &n.Status, &n.SupersededBy,
		&n.Version, &n.EditedBy, &n.SourceBotID, &n.SourceRunID, &n.CreatedAt, &n.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	n.Pinned = pinnedInt != 0
	return &n, nil
}
