package agentshare

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Relation status constants.
const (
	StatusPending  = "pending"
	StatusActive   = "active"
	StatusPaused   = "paused"
	StatusRejected = "rejected"
	StatusIgnored  = "ignored"
	StatusRevoked  = "revoked"
)

// Relation is one row in agent_share_relations.
type Relation struct {
	ID                string         `json:"id"`
	TenantID          string         `json:"tenant_id"`
	ConsumerUserID    string         `json:"consumer_user_id"`
	ConsumerContact   string         `json:"consumer_contact"`
	ConsumerName      string         `json:"consumer_name"`
	ConsumerMachineID string         `json:"consumer_machine_id,omitempty"`
	ProviderUserID    string         `json:"provider_user_id"`
	ProviderContact   string         `json:"provider_contact"`
	ProviderName      string         `json:"provider_name"`
	ProviderMachineID string         `json:"provider_machine_id"`
	Note              string         `json:"note"`
	Status            string         `json:"status"`
	TokenHash         string         `json:"-"`
	TokenCiphertext   string         `json:"-"`
	TokenPrefix       string         `json:"token_prefix,omitempty"`
	Token             string         `json:"token,omitempty"` // populated only for authorized consumer sync
	CreatedAt         int64          `json:"created_at"`
	UpdatedAt         int64          `json:"updated_at"`
	RespondedAt       int64          `json:"responded_at"`
	PausedAt          int64          `json:"paused_at"`
	RevokedAt         int64          `json:"revoked_at"`
	RevokedBy         string         `json:"revoked_by,omitempty"`
	ConsumerHubURL    string         `json:"consumer_hub_url,omitempty"`
	ProviderHubURL    string         `json:"provider_hub_url,omitempty"`
	ProviderTenantID  string         `json:"provider_tenant_id,omitempty"`
	FederationSecret  string         `json:"-"` // never exposed to clients
	Models            []ExposedModel `json:"models,omitempty"`
}

// ExposedModel is one row in agent_share_exposed_models.
type ExposedModel struct {
	ShareID         string `json:"share_id,omitempty"`
	ExposedModelID  string `json:"exposed_model_id"`
	DisplayName     string `json:"display_name,omitempty"`
	IsDefault       bool   `json:"is_default"`
	SortOrder       int    `json:"sort_order"`
	SupportsVision  bool   `json:"supports_vision"`
	ContextLength   int    `json:"context_length"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	Enabled         bool   `json:"enabled"`
	UpdatedAt       int64  `json:"updated_at,omitempty"`
}

// Store persists Agent Share relations and exposed model catalogs in SQLite.
type Store struct {
	db     *sql.DB
	encKey []byte // 32-byte AES-256 key
}

// NewStore creates a Store backed by db and derives a 32-byte AES-256 key from secret.
func NewStore(db *sql.DB, secret string) *Store {
	sum := sha256.Sum256([]byte("maclaw-agent-share-token-key:" + strings.TrimSpace(secret)))
	key := make([]byte, 32)
	copy(key, sum[:])
	return &Store{db: db, encKey: key}
}

// InitSchema creates the normalized Agent Share tables and indexes.
func (s *Store) InitSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("agentshare store: nil db")
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS agent_share_relations (
			id                  TEXT PRIMARY KEY,
			tenant_id           TEXT NOT NULL DEFAULT '',
			consumer_user_id    TEXT NOT NULL,
			consumer_contact    TEXT NOT NULL,
			consumer_name       TEXT NOT NULL DEFAULT '',
			provider_user_id    TEXT NOT NULL,
			provider_contact    TEXT NOT NULL,
			provider_name       TEXT NOT NULL DEFAULT '',
			provider_machine_id TEXT NOT NULL DEFAULT '',
			note                TEXT NOT NULL DEFAULT '',
			status              TEXT NOT NULL,
			token_hash          TEXT NOT NULL DEFAULT '',
			token_ciphertext    TEXT NOT NULL DEFAULT '',
			token_prefix        TEXT NOT NULL DEFAULT '',
			created_at          INTEGER NOT NULL,
			updated_at          INTEGER NOT NULL,
			responded_at        INTEGER NOT NULL DEFAULT 0,
			paused_at           INTEGER NOT NULL DEFAULT 0,
			revoked_at          INTEGER NOT NULL DEFAULT 0,
			revoked_by          TEXT NOT NULL DEFAULT '',
			consumer_hub_url    TEXT NOT NULL DEFAULT '',
			provider_hub_url    TEXT NOT NULL DEFAULT '',
			provider_tenant_id  TEXT NOT NULL DEFAULT '',
			federation_secret   TEXT NOT NULL DEFAULT '',
			consumer_machine_id TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_as_rel_provider_status
			ON agent_share_relations(provider_user_id, status, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_as_rel_consumer_status
			ON agent_share_relations(consumer_user_id, status, updated_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_as_rel_token_hash
			ON agent_share_relations(token_hash) WHERE token_hash != ''`,
		`CREATE TABLE IF NOT EXISTS agent_share_exposed_models (
			share_id            TEXT NOT NULL,
			exposed_model_id    TEXT NOT NULL,
			display_name        TEXT NOT NULL DEFAULT '',
			is_default          INTEGER NOT NULL DEFAULT 0,
			sort_order          INTEGER NOT NULL DEFAULT 0,
			supports_vision     INTEGER NOT NULL DEFAULT 0,
			context_length      INTEGER NOT NULL DEFAULT 0,
			max_output_tokens   INTEGER NOT NULL DEFAULT 0,
			enabled             INTEGER NOT NULL DEFAULT 1,
			updated_at          INTEGER NOT NULL,
			PRIMARY KEY (share_id, exposed_model_id),
			FOREIGN KEY (share_id) REFERENCES agent_share_relations(id) ON DELETE CASCADE
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("agentshare init schema: %w", err)
		}
	}
	// Idempotent column migrations for existing Hub databases.
	for _, alter := range []string{
		`ALTER TABLE agent_share_relations ADD COLUMN consumer_hub_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_share_relations ADD COLUMN provider_hub_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_share_relations ADD COLUMN provider_tenant_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_share_relations ADD COLUMN federation_secret TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_share_relations ADD COLUMN consumer_machine_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_share_exposed_models ADD COLUMN max_output_tokens INTEGER NOT NULL DEFAULT 0`,
	} {
		_, _ = s.db.ExecContext(ctx, alter)
	}
	return nil
}

// HashToken returns the hex SHA-256 digest of a raw share token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// EncryptToken encrypts a raw share token with AES-256-GCM.
func (s *Store) EncryptToken(raw string) (string, error) {
	block, err := aes.NewCipher(s.encKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(raw), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptToken decrypts an AES-256-GCM ciphertext stored in token_ciphertext.
func (s *Store) DecryptToken(ciphertext string) (string, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if ciphertext == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(s.encKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("invalid ciphertext")
	}
	plain, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func generateID(prefix string) (string, error) {
	buf := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func generateShareToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return "maclaw_as_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

const relationSelectCols = `
	id, tenant_id, consumer_user_id, consumer_contact, consumer_name,
	provider_user_id, provider_contact, provider_name, provider_machine_id,
	note, status, token_hash, token_ciphertext, token_prefix,
	created_at, updated_at, responded_at, paused_at, revoked_at, revoked_by,
	consumer_hub_url, provider_hub_url, provider_tenant_id, federation_secret, consumer_machine_id`

func scanRelation(row interface{ Scan(dest ...any) error }) (*Relation, error) {
	var r Relation
	err := row.Scan(
		&r.ID, &r.TenantID, &r.ConsumerUserID, &r.ConsumerContact, &r.ConsumerName,
		&r.ProviderUserID, &r.ProviderContact, &r.ProviderName, &r.ProviderMachineID,
		&r.Note, &r.Status, &r.TokenHash, &r.TokenCiphertext, &r.TokenPrefix,
		&r.CreatedAt, &r.UpdatedAt, &r.RespondedAt, &r.PausedAt, &r.RevokedAt, &r.RevokedBy,
		&r.ConsumerHubURL, &r.ProviderHubURL, &r.ProviderTenantID, &r.FederationSecret, &r.ConsumerMachineID,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) InsertRelation(ctx context.Context, rel *Relation) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO agent_share_relations (
			id, tenant_id, consumer_user_id, consumer_contact, consumer_name,
			provider_user_id, provider_contact, provider_name, provider_machine_id,
			note, status, token_hash, token_ciphertext, token_prefix,
			created_at, updated_at, responded_at, paused_at, revoked_at, revoked_by,
			consumer_hub_url, provider_hub_url, provider_tenant_id, federation_secret, consumer_machine_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rel.ID, rel.TenantID, rel.ConsumerUserID, rel.ConsumerContact, rel.ConsumerName,
		rel.ProviderUserID, rel.ProviderContact, rel.ProviderName, rel.ProviderMachineID,
		rel.Note, rel.Status, rel.TokenHash, rel.TokenCiphertext, rel.TokenPrefix,
		rel.CreatedAt, rel.UpdatedAt, rel.RespondedAt, rel.PausedAt, rel.RevokedAt, rel.RevokedBy,
		rel.ConsumerHubURL, rel.ProviderHubURL, rel.ProviderTenantID, rel.FederationSecret, rel.ConsumerMachineID,
	)
	return err
}

func (s *Store) UpdateRelation(ctx context.Context, rel *Relation) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE agent_share_relations SET
			consumer_contact = ?, consumer_name = ?,
			provider_contact = ?, provider_name = ?, provider_machine_id = ?,
			note = ?, status = ?, token_hash = ?, token_ciphertext = ?, token_prefix = ?,
			updated_at = ?, responded_at = ?, paused_at = ?, revoked_at = ?, revoked_by = ?,
			consumer_hub_url = ?, provider_hub_url = ?, provider_tenant_id = ?, federation_secret = ?, consumer_machine_id = ?
		WHERE id = ?`,
		rel.ConsumerContact, rel.ConsumerName,
		rel.ProviderContact, rel.ProviderName, rel.ProviderMachineID,
		rel.Note, rel.Status, rel.TokenHash, rel.TokenCiphertext, rel.TokenPrefix,
		rel.UpdatedAt, rel.RespondedAt, rel.PausedAt, rel.RevokedAt, rel.RevokedBy,
		rel.ConsumerHubURL, rel.ProviderHubURL, rel.ProviderTenantID, rel.FederationSecret, rel.ConsumerMachineID,
		rel.ID,
	)
	return err
}

func (s *Store) GetByID(ctx context.Context, id string) (*Relation, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+relationSelectCols+` FROM agent_share_relations WHERE id = ?`, id)
	rel, err := scanRelation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	models, err := s.ListExposedModels(ctx, rel.ID)
	if err != nil {
		return nil, err
	}
	rel.Models = models
	return rel, nil
}

func (s *Store) GetByTokenHash(ctx context.Context, tokenHash string) (*Relation, error) {
	rel, err := s.GetByTokenHashLite(ctx, tokenHash)
	if err != nil || rel == nil {
		return rel, err
	}
	models, err := s.ListExposedModels(ctx, rel.ID)
	if err != nil {
		return nil, err
	}
	rel.Models = models
	return rel, nil
}

// GetByTokenHashLite fetches the relation row by token hash without loading exposed models.
// Used on the hot chat/completions relay path where only routing and grant status are needed.
func (s *Store) GetByTokenHashLite(ctx context.Context, tokenHash string) (*Relation, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+relationSelectCols+` FROM agent_share_relations WHERE token_hash = ?`, tokenHash)
	rel, err := scanRelation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return rel, nil
}

// FindLatestPair returns the most recent non-revoked relation between consumer and provider.
func (s *Store) FindLatestPair(ctx context.Context, tenantID, consumerUserID, providerUserID string) (*Relation, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+relationSelectCols+`
		FROM agent_share_relations
		WHERE tenant_id = ? AND consumer_user_id = ? AND provider_user_id = ? AND status != ?
		ORDER BY updated_at DESC LIMIT 1`,
		tenantID, consumerUserID, providerUserID, StatusRevoked,
	)
	rel, err := scanRelation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	models, err := s.ListExposedModels(ctx, rel.ID)
	if err != nil {
		return nil, err
	}
	rel.Models = models
	return rel, nil
}

// FindLatestPairByConsumerMachine returns the most recent non-revoked relation for a
// same-account pair scoped to a specific requesting consumer machine instance.
func (s *Store) FindLatestPairByConsumerMachine(ctx context.Context, tenantID, consumerUserID, providerUserID, consumerMachineID string) (*Relation, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+relationSelectCols+`
		FROM agent_share_relations
		WHERE tenant_id = ? AND consumer_user_id = ? AND provider_user_id = ? AND consumer_machine_id = ? AND status != ?
		ORDER BY updated_at DESC LIMIT 1`,
		tenantID, consumerUserID, providerUserID, consumerMachineID, StatusRevoked,
	)
	rel, err := scanRelation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	models, err := s.ListExposedModels(ctx, rel.ID)
	if err != nil {
		return nil, err
	}
	rel.Models = models
	return rel, nil
}

// CountRecentRequests counts how many requests a consumer created since sinceMs.
func (s *Store) CountRecentRequests(ctx context.Context, tenantID, consumerUserID string, sinceMs int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM agent_share_relations
		WHERE tenant_id = ? AND consumer_user_id = ? AND created_at >= ?`,
		tenantID, consumerUserID, sinceMs,
	).Scan(&n)
	return n, err
}

func (s *Store) ListByProvider(ctx context.Context, tenantID, providerUserID, statusFilter string) ([]*Relation, error) {
	query := `SELECT ` + relationSelectCols + ` FROM agent_share_relations WHERE tenant_id = ? AND provider_user_id = ?`
	args := []any{tenantID, providerUserID}
	switch strings.TrimSpace(statusFilter) {
	case "", "all":
		query += ` AND status != ?`
		args = append(args, StatusRevoked)
	case "accepted":
		query += ` AND status IN (?, ?)`
		args = append(args, StatusActive, StatusPaused)
	default:
		query += ` AND status = ?`
		args = append(args, strings.TrimSpace(statusFilter))
	}
	query += ` ORDER BY updated_at DESC`
	return s.queryRelations(ctx, query, args...)
}

func (s *Store) ListByConsumer(ctx context.Context, tenantID, consumerUserID string) ([]*Relation, error) {
	query := `SELECT ` + relationSelectCols + `
		FROM agent_share_relations
		WHERE tenant_id = ? AND consumer_user_id = ? AND status IN (?, ?, ?)
		ORDER BY updated_at DESC`
	return s.queryRelations(ctx, query, tenantID, consumerUserID, StatusPending, StatusActive, StatusPaused)
}

func (s *Store) queryRelations(ctx context.Context, query string, args ...any) ([]*Relation, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Relation
	for rows.Next() {
		rel, err := scanRelation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]string, len(out))
	for i, rel := range out {
		ids[i] = rel.ID
	}
	modelsByShare, err := s.listExposedModelsBatch(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, rel := range out {
		rel.Models = modelsByShare[rel.ID]
	}
	return out, nil
}

func (s *Store) listExposedModelsBatch(ctx context.Context, shareIDs []string) (map[string][]ExposedModel, error) {
	if len(shareIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(shareIDs))
	args := make([]any, len(shareIDs))
	for i, id := range shareIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT share_id, exposed_model_id, display_name, is_default, sort_order,
		       supports_vision, context_length, max_output_tokens, enabled, updated_at
		FROM agent_share_exposed_models
		WHERE share_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY share_id ASC, is_default DESC, sort_order ASC, exposed_model_id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	grouped := make(map[string][]ExposedModel, len(shareIDs))
	for rows.Next() {
		var m ExposedModel
		var isDef, vis, en int
		if err := rows.Scan(
			&m.ShareID, &m.ExposedModelID, &m.DisplayName, &isDef, &m.SortOrder,
			&vis, &m.ContextLength, &m.MaxOutputTokens, &en, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		m.IsDefault = isDef != 0
		m.SupportsVision = vis != 0
		m.Enabled = en != 0
		grouped[m.ShareID] = append(grouped[m.ShareID], m)
	}
	return grouped, rows.Err()
}

func (s *Store) ReplaceExposedModels(ctx context.Context, shareID string, models []ExposedModel) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_share_exposed_models WHERE share_id = ?`, shareID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	seen := make(map[string]struct{}, len(models))
	for i, m := range models {
		id := strings.TrimSpace(m.ExposedModelID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		isDef := 0
		if m.IsDefault {
			isDef = 1
		}
		vis := 0
		if m.SupportsVision {
			vis = 1
		}
		en := 0
		if m.Enabled {
			en = 1
		}
		sortOrder := m.SortOrder
		if sortOrder == 0 {
			sortOrder = i
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent_share_exposed_models (
				share_id, exposed_model_id, display_name, is_default, sort_order,
				supports_vision, context_length, max_output_tokens, enabled, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			shareID, id, strings.TrimSpace(m.DisplayName), isDef, sortOrder, vis, m.ContextLength, m.MaxOutputTokens, en, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListExposedModels(ctx context.Context, shareID string) ([]ExposedModel, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT share_id, exposed_model_id, display_name, is_default, sort_order,
		       supports_vision, context_length, max_output_tokens, enabled, updated_at
		FROM agent_share_exposed_models
		WHERE share_id = ?
		ORDER BY is_default DESC, sort_order ASC, exposed_model_id ASC`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ExposedModel
	for rows.Next() {
		var m ExposedModel
		var isDef, vis, en int
		if err := rows.Scan(
			&m.ShareID, &m.ExposedModelID, &m.DisplayName, &isDef, &m.SortOrder,
			&vis, &m.ContextLength, &m.MaxOutputTokens, &en, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		m.IsDefault = isDef != 0
		m.SupportsVision = vis != 0
		m.Enabled = en != 0
		out = append(out, m)
	}
	return out, rows.Err()
}
