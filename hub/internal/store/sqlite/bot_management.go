package sqlite

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	botSecretsEnvKey      = "MACLAW_BOT_SECRETS_KEY"
	botSecretsCipherPref  = "enc:v1:"
	botSecretsKeyVersion  = 1
	botSecretsDefaultSeed = "maclaw-hub-bot-secrets-v1-default"
)

var (
	botSecretsKeyMu sync.RWMutex
	botSecretsKey   []byte
	botSecretsSeed  string
)

func resolveBotSecretsKey() []byte {
	seed := strings.TrimSpace(os.Getenv(botSecretsEnvKey))
	if seed == "" {
		seed = botSecretsDefaultSeed
	}
	botSecretsKeyMu.RLock()
	if len(botSecretsKey) == 32 && botSecretsSeed == seed {
		out := botSecretsKey
		botSecretsKeyMu.RUnlock()
		return out
	}
	botSecretsKeyMu.RUnlock()

	h := sha256.Sum256([]byte("maclaw-bot-secrets-v1:" + seed))
	key := make([]byte, 32)
	copy(key, h[:])

	botSecretsKeyMu.Lock()
	botSecretsSeed = seed
	botSecretsKey = key
	botSecretsKeyMu.Unlock()
	return key
}

func botSecretAAD(tenantID, kind, key string) []byte {
	return []byte(tenantID + "|" + kind + "|" + key)
}

func encryptBotSecret(tenantID, kind, secretKey, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	block, err := aes.NewCipher(resolveBotSecretsKey())
	if err != nil {
		return "", fmt.Errorf("bot secret cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("bot secret gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("bot secret nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), botSecretAAD(tenantID, kind, secretKey))
	return botSecretsCipherPref + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptBotSecret(tenantID, kind, secretKey, ciphertext string) (string, error) {
	ciphertext = strings.TrimSpace(ciphertext)
	if ciphertext == "" {
		return "", nil
	}
	if !strings.HasPrefix(ciphertext, botSecretsCipherPref) {
		return "", fmt.Errorf("bot secret %s/%s: unsupported ciphertext format", kind, secretKey)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ciphertext, botSecretsCipherPref))
	if err != nil {
		return "", fmt.Errorf("bot secret %s/%s decode: %w", kind, secretKey, err)
	}
	block, err := aes.NewCipher(resolveBotSecretsKey())
	if err != nil {
		return "", fmt.Errorf("bot secret cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("bot secret gcm: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize+gcm.Overhead() {
		return "", fmt.Errorf("bot secret %s/%s: truncated ciphertext", kind, secretKey)
	}
	nonce, body := raw[:nonceSize], raw[nonceSize:]
	plain, err := gcm.Open(nil, nonce, body, botSecretAAD(tenantID, kind, secretKey))
	if err != nil {
		return "", fmt.Errorf("bot secret %s/%s decrypt: %w", kind, secretKey, err)
	}
	return string(plain), nil
}

type botManagementRepo struct {
	db     *sql.DB
	readDB *sql.DB
}

// NewBotManagementRepository returns the SQLite-backed domain-split
// bot_management repository.
func NewBotManagementRepository(db, readDB *sql.DB) store.BotManagementRepository {
	if readDB == nil {
		readDB = db
	}
	return &botManagementRepo{db: db, readDB: readDB}
}

func (r *botManagementRepo) Load(ctx context.Context, tenantID string) (*store.BotManagementState, bool, error) {
	if r == nil || r.readDB == nil {
		return nil, false, errors.New("bot management repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	tx, err := r.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var meta store.BotManagementMeta
	meta.TenantID = tenantID
	var defLimit, keepalive sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT version, base_url, maclaw_tenant_id, default_desktop_bot_limit, desktop_keepalive_minutes, extra_json, updated_at
		FROM bot_management_meta
		WHERE tenant_id = ?`, tenantID).Scan(
		&meta.Version,
		&meta.BaseURL,
		&meta.MaClawTenantID,
		&defLimit,
		&keepalive,
		&meta.ExtraJSON,
		&meta.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if defLimit.Valid {
		v := int(defLimit.Int64)
		meta.DefaultDesktopBotLimit = &v
	}
	if keepalive.Valid {
		v := int(keepalive.Int64)
		meta.DesktopKeepaliveMinutes = &v
	}

	bots, err := queryBotManagementBots(ctx, tx, tenantID)
	if err != nil {
		return nil, false, err
	}
	grants, err := queryBotManagementGrants(ctx, tx, tenantID)
	if err != nil {
		return nil, false, err
	}
	secrets, err := queryBotManagementSecrets(ctx, tx, tenantID)
	if err != nil {
		return nil, false, err
	}
	desktop, _, err := queryBotManagementDesktopState(ctx, tx, tenantID)
	if err != nil {
		return nil, false, err
	}

	return &store.BotManagementState{
		Version:      meta.Version,
		Meta:         meta,
		Bots:         bots,
		Grants:       grants,
		DesktopState: desktop,
		Secrets:      secrets,
	}, true, nil
}

// LoadSrvVersion performs a single primary-key lookup of bot_management_meta's
// monotonic version so callers can validate cached srv connections without
// reading extra_json or decrypting secrets.
func (r *botManagementRepo) LoadSrvVersion(ctx context.Context, tenantID string) (int64, bool, error) {
	if r == nil || r.readDB == nil {
		return 0, false, errors.New("bot management repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	var ver int64
	err := r.readDB.QueryRowContext(ctx, `SELECT version FROM bot_management_meta WHERE tenant_id = ?`, tenantID).Scan(&ver)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return ver, true, nil
}

// LoadSrvState loads only the tenant's maclawsrv connection metadata and the
// srv-related secrets (admin_secret, node_link_secret, srv_link_secret),
// avoiding reads/decrypts of bots, grants, desktop_state, and unrelated secrets.
func (r *botManagementRepo) LoadSrvState(ctx context.Context, tenantID string) (*store.BotManagementSrvState, bool, error) {
	if r == nil || r.readDB == nil {
		return nil, false, errors.New("bot management repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	tx, err := r.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var out store.BotManagementSrvState
	err = tx.QueryRowContext(ctx, `
		SELECT version, base_url, extra_json
		FROM bot_management_meta
		WHERE tenant_id = ?`, tenantID).Scan(
		&out.Version,
		&out.BaseURL,
		&out.ExtraJSON,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT secret_kind, secret_key, ciphertext
		FROM bot_management_secrets
		WHERE tenant_id = ?
		  AND secret_kind IN (?, ?, ?)
		ORDER BY secret_kind ASC, secret_key ASC`,
		tenantID,
		store.BotSecretKindAdminSecret,
		store.BotSecretKindNodeLinkSecret,
		store.BotSecretKindSrvLinkSecret,
	)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, key, ct string
		if err := rows.Scan(&kind, &key, &ct); err != nil {
			return nil, false, err
		}
		plain, err := decryptBotSecret(tenantID, kind, key, ct)
		if err != nil {
			return nil, false, err
		}
		out.Secrets = append(out.Secrets, store.BotManagementSecretRow{
			SecretKind: kind,
			SecretKey:  key,
			Plaintext:  plain,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return &out, true, nil
}

func queryBotManagementBots(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, tenantID string) ([]store.BotManagementBotRow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT bot_id, position, name, description, instance_id, owner_user_id,
		       desktop_mode, node_id, computer_node_id, desktop_type, orientation,
		       color, shape, network_json, created_at, updated_at
		FROM bot_management_bots
		WHERE tenant_id = ?
		ORDER BY position ASC, bot_id ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.BotManagementBotRow{}
	for rows.Next() {
		var row store.BotManagementBotRow
		row.TenantID = tenantID
		if err := rows.Scan(
			&row.BotID, &row.Position, &row.Name, &row.Description, &row.InstanceID, &row.OwnerUserID,
			&row.DesktopMode, &row.NodeID, &row.ComputerNodeID, &row.DesktopType, &row.Orientation,
			&row.Color, &row.Shape, &row.NetworkJSON, &row.CreatedAt, &row.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func queryBotManagementGrants(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, tenantID string) ([]store.BotManagementGrantRow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT grant_id, position, scope, target_id, desktop_bot_limit, updated_at
		FROM bot_management_grants
		WHERE tenant_id = ?
		ORDER BY position ASC, grant_id ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.BotManagementGrantRow{}
	for rows.Next() {
		var row store.BotManagementGrantRow
		var limit sql.NullInt64
		row.TenantID = tenantID
		if err := rows.Scan(&row.GrantID, &row.Position, &row.Scope, &row.TargetID, &limit, &row.UpdatedAt); err != nil {
			return nil, err
		}
		if limit.Valid {
			v := int(limit.Int64)
			row.DesktopBotLimit = &v
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func queryBotManagementSecrets(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, tenantID string) ([]store.BotManagementSecretRow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT secret_kind, secret_key, ciphertext
		FROM bot_management_secrets
		WHERE tenant_id = ?
		ORDER BY secret_kind ASC, secret_key ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.BotManagementSecretRow{}
	for rows.Next() {
		var kind, key, ct string
		if err := rows.Scan(&kind, &key, &ct); err != nil {
			return nil, err
		}
		plain, err := decryptBotSecret(tenantID, kind, key, ct)
		if err != nil {
			return nil, err
		}
		out = append(out, store.BotManagementSecretRow{
			SecretKind: kind,
			SecretKey:  key,
			Plaintext:  plain,
		})
	}
	return out, rows.Err()
}

func queryBotManagementDesktopState(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, tenantID string) (*store.BotManagementDesktopStateRow, bool, error) {
	var row store.BotManagementDesktopStateRow
	row.TenantID = tenantID
	err := q.QueryRowContext(ctx, `
		SELECT version, pins_json, views_json, viewed_json, userviewed_json,
		       tasks_json, queues_json, ask_json, server_run_claims_json, updated_at
		FROM bot_management_desktop_state
		WHERE tenant_id = ?`, tenantID).Scan(
		&row.Version,
		&row.PinsJSON,
		&row.ViewsJSON,
		&row.ViewedJSON,
		&row.UserviewedJSON,
		&row.TasksJSON,
		&row.QueuesJSON,
		&row.AskJSON,
		&row.ServerRunClaimsJSON,
		&row.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &row, true, nil
}

func (r *botManagementRepo) SaveCAS(ctx context.Context, tenantID string, expectedVersion int64, state *store.BotManagementState) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("bot management repository is not available")
	}
	if state == nil {
		return 0, errors.New("bot management state is nil")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	var currentVersion int64
	err = conn.QueryRowContext(ctx, `SELECT version FROM bot_management_meta WHERE tenant_id = ?`, tenantID).Scan(&currentVersion)
	exists := true
	if errors.Is(err, sql.ErrNoRows) {
		exists = false
		currentVersion = 0
	} else if err != nil {
		return 0, err
	}
	if expectedVersion != currentVersion {
		return currentVersion, fmt.Errorf("%w: tenant=%s expected=%d actual=%d", store.ErrBotManagementVersionConflict, tenantID, expectedVersion, currentVersion)
	}

	nextVersion := currentVersion + 1
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := writeBotManagementDomains(ctx, conn, tenantID, nextVersion, now, exists, state); err != nil {
		return 0, err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	return nextVersion, nil
}

func (r *botManagementRepo) ImportFromLegacy(ctx context.Context, tenantID, legacyKey string, state *store.BotManagementState) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("bot management repository is not available")
	}
	if state == nil {
		return 0, errors.New("bot management state is nil")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	var existingVersion int64
	err = conn.QueryRowContext(ctx, `SELECT version FROM bot_management_meta WHERE tenant_id = ?`, tenantID).Scan(&existingVersion)
	if err == nil {
		// Already migrated by a concurrent reader/writer; clean up legacy key if still present.
		if strings.TrimSpace(legacyKey) != "" {
			_, _ = conn.ExecContext(ctx, `DELETE FROM system_settings WHERE key = ?`, legacyKey)
		}
		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			return 0, err
		}
		committed = true
		return existingVersion, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	stateCopy := *state
	stateCopy.IncludeDesktopState = state.DesktopState != nil
	if err := writeBotManagementDomains(ctx, conn, tenantID, 1, now, false, &stateCopy); err != nil {
		return 0, err
	}
	if strings.TrimSpace(legacyKey) != "" {
		if _, err := conn.ExecContext(ctx, `DELETE FROM system_settings WHERE key = ?`, legacyKey); err != nil {
			return 0, err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	return 1, nil
}

func writeBotManagementDomains(ctx context.Context, conn *sql.Conn, tenantID string, nextVersion int64, now string, exists bool, state *store.BotManagementState) error {
	extraJSON := strings.TrimSpace(state.Meta.ExtraJSON)
	if extraJSON == "" {
		extraJSON = "{}"
	}
	var defLimit any
	if state.Meta.DefaultDesktopBotLimit != nil {
		defLimit = *state.Meta.DefaultDesktopBotLimit
	}
	var keepalive any
	if state.Meta.DesktopKeepaliveMinutes != nil {
		keepalive = *state.Meta.DesktopKeepaliveMinutes
	}
	if exists {
		res, err := conn.ExecContext(ctx, `
			UPDATE bot_management_meta
			SET version = ?, base_url = ?, maclaw_tenant_id = ?,
			    default_desktop_bot_limit = ?, desktop_keepalive_minutes = ?,
			    extra_json = ?, updated_at = ?
			WHERE tenant_id = ? AND version = ?`,
			nextVersion, state.Meta.BaseURL, state.Meta.MaClawTenantID,
			defLimit, keepalive, extraJSON, now, tenantID, nextVersion-1,
		)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return fmt.Errorf("%w: tenant=%s", store.ErrBotManagementVersionConflict, tenantID)
		}
	} else {
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO bot_management_meta
			(tenant_id, version, base_url, maclaw_tenant_id, default_desktop_bot_limit, desktop_keepalive_minutes, extra_json, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			tenantID, nextVersion, state.Meta.BaseURL, state.Meta.MaClawTenantID,
			defLimit, keepalive, extraJSON, now,
		); err != nil {
			return err
		}
	}

	// Replace Bots domain rows for this tenant.
	if _, err := conn.ExecContext(ctx, `DELETE FROM bot_management_bots WHERE tenant_id = ?`, tenantID); err != nil {
		return err
	}
	for i, b := range state.Bots {
		if strings.TrimSpace(b.BotID) == "" {
			continue
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT OR REPLACE INTO bot_management_bots
			(tenant_id, bot_id, position, name, description, instance_id, owner_user_id,
			 desktop_mode, node_id, computer_node_id, desktop_type, orientation,
			 color, shape, network_json, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tenantID, b.BotID, i, b.Name, b.Description, b.InstanceID, b.OwnerUserID,
			b.DesktopMode, b.NodeID, b.ComputerNodeID, b.DesktopType, b.Orientation,
			b.Color, b.Shape, b.NetworkJSON, b.CreatedAt, now,
		); err != nil {
			return err
		}
	}

	// Replace Grants domain rows for this tenant.
	if _, err := conn.ExecContext(ctx, `DELETE FROM bot_management_grants WHERE tenant_id = ?`, tenantID); err != nil {
		return err
	}
	for i, g := range state.Grants {
		if strings.TrimSpace(g.GrantID) == "" {
			continue
		}
		var gLimit any
		if g.DesktopBotLimit != nil {
			gLimit = *g.DesktopBotLimit
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT OR REPLACE INTO bot_management_grants
			(tenant_id, grant_id, position, scope, target_id, desktop_bot_limit, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			tenantID, g.GrantID, i, g.Scope, g.TargetID, gLimit, now,
		); err != nil {
			return err
		}
	}

	// Replace encrypted Secrets domain rows for this tenant.
	if _, err := conn.ExecContext(ctx, `DELETE FROM bot_management_secrets WHERE tenant_id = ?`, tenantID); err != nil {
		return err
	}
	for _, sec := range state.Secrets {
		kind := strings.TrimSpace(sec.SecretKind)
		if kind == "" || sec.Plaintext == "" {
			continue
		}
		ct, err := encryptBotSecret(tenantID, kind, sec.SecretKey, sec.Plaintext)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT OR REPLACE INTO bot_management_secrets
			(tenant_id, secret_kind, secret_key, ciphertext, key_version, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			tenantID, kind, sec.SecretKey, ct, botSecretsKeyVersion, now,
		); err != nil {
			return err
		}
	}

	// Optionally update DesktopState when caller explicitly included it (e.g.
	// legacy import or removeBot cleanup). Normal meta/bot/grant writes leave
	// bot_management_desktop_state untouched.
	if state.IncludeDesktopState {
		if err := upsertDesktopStateRow(ctx, conn, tenantID, state.DesktopState, now); err != nil {
			return err
		}
	}
	return nil
}

func upsertDesktopStateRow(ctx context.Context, conn *sql.Conn, tenantID string, row *store.BotManagementDesktopStateRow, now string) error {
	if row == nil {
		_, err := conn.ExecContext(ctx, `DELETE FROM bot_management_desktop_state WHERE tenant_id = ?`, tenantID)
		return err
	}
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" {
			return "{}"
		}
		return s
	}
	_, err := conn.ExecContext(ctx, `
		INSERT INTO bot_management_desktop_state
		(tenant_id, version, pins_json, views_json, viewed_json, userviewed_json,
		 tasks_json, queues_json, ask_json, server_run_claims_json, updated_at)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id) DO UPDATE SET
			version = bot_management_desktop_state.version + 1,
			pins_json = excluded.pins_json,
			views_json = excluded.views_json,
			viewed_json = excluded.viewed_json,
			userviewed_json = excluded.userviewed_json,
			tasks_json = excluded.tasks_json,
			queues_json = excluded.queues_json,
			ask_json = excluded.ask_json,
			server_run_claims_json = excluded.server_run_claims_json,
			updated_at = excluded.updated_at`,
		tenantID,
		norm(row.PinsJSON), norm(row.ViewsJSON), norm(row.ViewedJSON), norm(row.UserviewedJSON),
		norm(row.TasksJSON), norm(row.QueuesJSON), norm(row.AskJSON), norm(row.ServerRunClaimsJSON),
		now,
	)
	return err
}

func (r *botManagementRepo) LoadDesktopState(ctx context.Context, tenantID string) (*store.BotManagementDesktopStateRow, bool, error) {
	if r == nil || r.readDB == nil {
		return nil, false, errors.New("bot management repository is not available")
	}
	return queryBotManagementDesktopState(ctx, r.readDB, normalizeTenantID(tenantID))
}

func (r *botManagementRepo) SaveDesktopStateCAS(ctx context.Context, tenantID string, expectedVersion int64, row *store.BotManagementDesktopStateRow) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("bot management repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	var currentVersion int64
	err = conn.QueryRowContext(ctx, `SELECT version FROM bot_management_desktop_state WHERE tenant_id = ?`, tenantID).Scan(&currentVersion)
	exists := true
	if errors.Is(err, sql.ErrNoRows) {
		exists = false
		currentVersion = 0
	} else if err != nil {
		return 0, err
	}
	if expectedVersion >= 0 && expectedVersion != currentVersion {
		return currentVersion, fmt.Errorf("%w: desktop_state tenant=%s expected=%d actual=%d", store.ErrBotManagementVersionConflict, tenantID, expectedVersion, currentVersion)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	nextVersion := currentVersion + 1
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" {
			return "{}"
		}
		return s
	}
	if row == nil {
		row = &store.BotManagementDesktopStateRow{}
	}
	if exists {
		res, err := conn.ExecContext(ctx, `
			UPDATE bot_management_desktop_state
			SET version = ?, pins_json = ?, views_json = ?, viewed_json = ?, userviewed_json = ?,
			    tasks_json = ?, queues_json = ?, ask_json = ?, server_run_claims_json = ?, updated_at = ?
			WHERE tenant_id = ? AND version = ?`,
			nextVersion,
			norm(row.PinsJSON), norm(row.ViewsJSON), norm(row.ViewedJSON), norm(row.UserviewedJSON),
			norm(row.TasksJSON), norm(row.QueuesJSON), norm(row.AskJSON), norm(row.ServerRunClaimsJSON),
			now, tenantID, currentVersion,
		)
		if err != nil {
			return 0, err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return currentVersion, fmt.Errorf("%w: desktop_state tenant=%s", store.ErrBotManagementVersionConflict, tenantID)
		}
	} else {
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO bot_management_desktop_state
			(tenant_id, version, pins_json, views_json, viewed_json, userviewed_json,
			 tasks_json, queues_json, ask_json, server_run_claims_json, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tenantID, nextVersion,
			norm(row.PinsJSON), norm(row.ViewsJSON), norm(row.ViewedJSON), norm(row.UserviewedJSON),
			norm(row.TasksJSON), norm(row.QueuesJSON), norm(row.AskJSON), norm(row.ServerRunClaimsJSON),
			now,
		); err != nil {
			return 0, err
		}
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	return nextVersion, nil
}
