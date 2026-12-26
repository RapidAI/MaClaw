package agentservice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// sqlite_relational_rows.go implements typed relational column persistence for
// all 10 as_* control-plane tables so reads, writes, sorting, and lookups
// access individual SQLite columns instead of storing or unmarshaling whole
// entity structs as JSON blobs in v.

func formatTimeCol(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func formatTimePtrCol(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func timeNSCol(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func parseTimeCol(raw string) time.Time {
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

func parseTimePtrCol(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	t := parseTimeCol(raw)
	if t.IsZero() {
		return nil
	}
	return &t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func marshalOptionalJSON(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	s := string(b)
	if s == "null" || s == "{}" || s == "[]" {
		return "", nil
	}
	return s, nil
}

func unmarshalStringMapCol(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" || raw == "{}" {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func unmarshalAnyMapCol(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" || raw == "{}" {
		return nil, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Column list constants ---

const asTenantSelectCols = `k, name, status, quota_max_instances, quota_max_sessions, quota_max_messages, quota_max_runs, delete_protected, delete_protection_reason, created_at, updated_at`
const asUserSelectCols = `user_id, tenant_id, name, email, status, quota_max_instances, quota_max_sessions, quota_max_messages, quota_max_runs, delete_protected, delete_protection_reason, created_at, updated_at`
const asCredentialSelectCols = `credential_id, tenant_id, user_id, name, api_key, api_secret, api_key_prefix, api_key_hash, status, expires_at, token_version, secret_digest, created_at, updated_at`
const asUserConfigSelectCols = `tenant_id, user_id, app_config_json, updated_at`
const asInstanceSelectCols = `k, tenant_id, user_id, name, data_dir, runtime_dir, workspace_dir, status, ready, ready_reason, readiness_ready, readiness_reason, readiness_config_valid, readiness_has_llm_config, description, metadata_json, config_validation_valid, config_validation_issues_json, created_at, updated_at`
const asSessionSelectCols = `k, tenant_id, user_id, instance_id, agent_id, title, metadata_json, archived, archived_at, waiting_for_user, pending_ask_json, last_message_at, created_at, updated_at`
const asRunSelectCols = `k, tenant_id, user_id, instance_id, session_id, user_message_id, assistant_message_id, status, error_text, response_source, waiting_for_user, paused, duration_ms, started_at, completed_at, metadata_json`
const asMessageSelectCols = `id, session_id, tenant_id, user_id, instance_id, role, input_type, output_type, content, attachments_json, metadata_json, created_at`
const asRunEventSelectCols = `id, tenant_id, user_id, instance_id, session_id, run_id, seq, event_type, schema_version, payload_json, occurred_at`
const asAuditEventSelectCols = `id, tenant_id, user_id, actor_type, actor_tenant_id, actor_user_id, action, resource_type, resource_id, metadata_json, created_at`

// --- Scanners ---

func scanTenantRow(s interface{ Scan(...any) error }) (Tenant, error) {
	var t Tenant
	var status string
	var delProt int
	var createdAt, updatedAt string
	err := s.Scan(&t.ID, &t.Name, &status,
		&t.Quota.MaxInstances, &t.Quota.MaxSessions, &t.Quota.MaxMessages, &t.Quota.MaxRuns,
		&delProt, &t.DeleteProtectionReason, &createdAt, &updatedAt)
	if err != nil {
		return Tenant{}, err
	}
	t.Status = TenantStatus(status)
	t.DeleteProtected = delProt != 0
	t.CreatedAt = parseTimeCol(createdAt)
	t.UpdatedAt = parseTimeCol(updatedAt)
	return t, nil
}

func scanUserRow(s interface{ Scan(...any) error }) (User, error) {
	var u User
	var status string
	var delProt int
	var createdAt, updatedAt string
	err := s.Scan(&u.ID, &u.TenantID, &u.Name, &u.Email, &status,
		&u.Quota.MaxInstances, &u.Quota.MaxSessions, &u.Quota.MaxMessages, &u.Quota.MaxRuns,
		&delProt, &u.DeleteProtectionReason, &createdAt, &updatedAt)
	if err != nil {
		return User{}, err
	}
	u.Status = UserStatus(status)
	u.DeleteProtected = delProt != 0
	u.CreatedAt = parseTimeCol(createdAt)
	u.UpdatedAt = parseTimeCol(updatedAt)
	return u, nil
}

func scanCredentialRow(s interface{ Scan(...any) error }) (Credential, error) {
	var c Credential
	var status, expiresAt, createdAt, updatedAt string
	err := s.Scan(&c.ID, &c.TenantID, &c.UserID, &c.Name,
		&c.APIKey, &c.APISecret, &c.APIKeyPrefix, &c.APIKeyHash,
		&status, &expiresAt, &c.TokenVersion, &c.SecretDigest, &createdAt, &updatedAt)
	if err != nil {
		return Credential{}, err
	}
	c.Status = CredentialStatus(status)
	c.ExpiresAt = parseTimePtrCol(expiresAt)
	c.CreatedAt = parseTimeCol(createdAt)
	c.UpdatedAt = parseTimeCol(updatedAt)
	return c, nil
}

func scanUserConfigRow(s interface{ Scan(...any) error }) (UserConfig, error) {
	var c UserConfig
	var appCfgJSON, updatedAt string
	if err := s.Scan(&c.TenantID, &c.UserID, &appCfgJSON, &updatedAt); err != nil {
		return UserConfig{}, err
	}
	if strings.TrimSpace(appCfgJSON) != "" {
		if err := json.Unmarshal([]byte(appCfgJSON), &c.AppConfig); err != nil {
			return UserConfig{}, err
		}
	}
	c.UpdatedAt = parseTimeCol(updatedAt)
	return c, nil
}

func scanInstanceRow(s interface{ Scan(...any) error }) (Instance, error) {
	var inst Instance
	var status string
	var ready, rReady, rCfgValid, rHasLLM, cvValid int
	var metaJSON, cvIssuesJSON, createdAt, updatedAt string
	err := s.Scan(&inst.ID, &inst.TenantID, &inst.UserID, &inst.Name,
		&inst.DataDir, &inst.RuntimeDir, &inst.Workspace, &status,
		&ready, &inst.ReadyReason, &rReady, &inst.Readiness.Reason, &rCfgValid, &rHasLLM,
		&inst.Description, &metaJSON, &cvValid, &cvIssuesJSON, &createdAt, &updatedAt)
	if err != nil {
		return Instance{}, err
	}
	inst.Status = InstanceStatus(status)
	inst.Ready = ready != 0
	inst.Readiness.Ready = rReady != 0
	inst.Readiness.ConfigValid = rCfgValid != 0
	inst.Readiness.HasLLMConfig = rHasLLM != 0
	inst.ConfigValidation.Valid = cvValid != 0
	if inst.Metadata, err = unmarshalStringMapCol(metaJSON); err != nil {
		return Instance{}, err
	}
	if strings.TrimSpace(cvIssuesJSON) != "" && cvIssuesJSON != "null" && cvIssuesJSON != "[]" {
		if err := json.Unmarshal([]byte(cvIssuesJSON), &inst.ConfigValidation.Issues); err != nil {
			return Instance{}, err
		}
	}
	inst.CreatedAt = parseTimeCol(createdAt)
	inst.UpdatedAt = parseTimeCol(updatedAt)
	return inst, nil
}

func scanSessionRow(s interface{ Scan(...any) error }) (Session, error) {
	var sess Session
	var metaJSON, archivedAt, pendingAskJSON, lastMsgAt, createdAt, updatedAt string
	var archived, waiting int
	err := s.Scan(&sess.ID, &sess.TenantID, &sess.UserID, &sess.InstanceID,
		&sess.AgentID, &sess.Title, &metaJSON, &archived, &archivedAt,
		&waiting, &pendingAskJSON, &lastMsgAt, &createdAt, &updatedAt)
	if err != nil {
		return Session{}, err
	}
	sess.Archived = archived != 0
	sess.ArchivedAt = parseTimePtrCol(archivedAt)
	sess.WaitingForUser = waiting != 0
	if sess.Metadata, err = unmarshalStringMapCol(metaJSON); err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(pendingAskJSON) != "" && pendingAskJSON != "null" {
		var pa SessionPendingAsk
		if err := json.Unmarshal([]byte(pendingAskJSON), &pa); err != nil {
			return Session{}, err
		}
		sess.PendingAsk = &pa
	}
	sess.LastMessageAt = parseTimePtrCol(lastMsgAt)
	sess.CreatedAt = parseTimeCol(createdAt)
	sess.UpdatedAt = parseTimeCol(updatedAt)
	return sess, nil
}

func scanRunRow(s interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var status, startedAt, completedAt, metaJSON string
	var waiting, paused int
	err := s.Scan(&r.ID, &r.TenantID, &r.UserID, &r.InstanceID, &r.SessionID,
		&r.UserMessageID, &r.AssistantMessageID, &status, &r.Error, &r.ResponseSource,
		&waiting, &paused, &r.DurationMs, &startedAt, &completedAt, &metaJSON)
	if err != nil {
		return Run{}, err
	}
	r.Status = RunStatus(status)
	r.WaitingForUser = waiting != 0
	r.Paused = paused != 0
	r.StartedAt = parseTimeCol(startedAt)
	r.CompletedAt = parseTimePtrCol(completedAt)
	if r.Metadata, err = unmarshalStringMapCol(metaJSON); err != nil {
		return Run{}, err
	}
	return r, nil
}

func scanMessageRow(s interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var role, attJSON, metaJSON, createdAt string
	err := s.Scan(&m.ID, &m.SessionID, &m.TenantID, &m.UserID, &m.InstanceID,
		&role, &m.InputType, &m.OutputType, &m.Content, &attJSON, &metaJSON, &createdAt)
	if err != nil {
		return Message{}, err
	}
	m.Role = MessageRole(role)
	if strings.TrimSpace(attJSON) != "" && attJSON != "null" && attJSON != "[]" {
		var atts []agent.MessageAttachment
		if err := json.Unmarshal([]byte(attJSON), &atts); err != nil {
			return Message{}, err
		}
		m.Attachments = atts
	}
	if m.Metadata, err = unmarshalStringMapCol(metaJSON); err != nil {
		return Message{}, err
	}
	m.CreatedAt = parseTimeCol(createdAt)
	return m, nil
}

func scanRunEventRow(s interface{ Scan(...any) error }) (RunEvent, error) {
	var e RunEvent
	var payloadJSON, occurredAt string
	err := s.Scan(&e.ID, &e.TenantID, &e.UserID, &e.InstanceID, &e.SessionID,
		&e.RunID, &e.Sequence, &e.Type, &e.SchemaVersion, &payloadJSON, &occurredAt)
	if err != nil {
		return RunEvent{}, err
	}
	if e.Payload, err = unmarshalAnyMapCol(payloadJSON); err != nil {
		return RunEvent{}, err
	}
	e.OccurredAt = parseTimeCol(occurredAt)
	return e, nil
}

func scanAuditEventRow(s interface{ Scan(...any) error }) (AuditEvent, error) {
	var e AuditEvent
	var metaJSON, createdAt string
	err := s.Scan(&e.ID, &e.TenantID, &e.UserID, &e.ActorType, &e.ActorTenant, &e.ActorUser,
		&e.Action, &e.ResourceType, &e.ResourceID, &metaJSON, &createdAt)
	if err != nil {
		return AuditEvent{}, err
	}
	if e.Metadata, err = unmarshalStringMapCol(metaJSON); err != nil {
		return AuditEvent{}, err
	}
	e.CreatedAt = parseTimeCol(createdAt)
	return e, nil
}

// --- Writers (pure relational columns, v = '' so no duplicate whole-struct JSON is written) ---

func upsertTenantRow(ctx context.Context, q sqlq, v Tenant, replace bool) error {
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err := q.ExecContext(ctx, verb+` INTO as_tenants(
		k, tenant_id, user_id, instance_id, v,
		name, status, quota_max_instances, quota_max_sessions, quota_max_messages, quota_max_runs,
		delete_protected, delete_protection_reason, created_at, updated_at, created_at_ns
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		v.ID, v.ID, "", "", []byte{},
		v.Name, string(v.Status), v.Quota.MaxInstances, v.Quota.MaxSessions, v.Quota.MaxMessages, v.Quota.MaxRuns,
		boolToInt(v.DeleteProtected), v.DeleteProtectionReason, formatTimeCol(v.CreatedAt), formatTimeCol(v.UpdatedAt), timeNSCol(v.CreatedAt))
	return err
}

func upsertUserRow(ctx context.Context, q sqlq, v User, replace bool) error {
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err := q.ExecContext(ctx, verb+` INTO as_users(
		k, tenant_id, user_id, instance_id, v,
		name, email, status, quota_max_instances, quota_max_sessions, quota_max_messages, quota_max_runs,
		delete_protected, delete_protection_reason, created_at, updated_at, created_at_ns
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		composite(v.TenantID, v.ID), v.TenantID, v.ID, "", []byte{},
		v.Name, v.Email, string(v.Status), v.Quota.MaxInstances, v.Quota.MaxSessions, v.Quota.MaxMessages, v.Quota.MaxRuns,
		boolToInt(v.DeleteProtected), v.DeleteProtectionReason, formatTimeCol(v.CreatedAt), formatTimeCol(v.UpdatedAt), timeNSCol(v.CreatedAt))
	return err
}

func upsertCredentialRow(ctx context.Context, q sqlq, lookupKey string, v Credential, replace bool) error {
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err := q.ExecContext(ctx, verb+` INTO as_credentials(
		k, tenant_id, user_id, instance_id, credential_id, v,
		name, api_key, api_secret, api_key_prefix, api_key_hash, status, expires_at, token_version, secret_digest,
		created_at, updated_at, created_at_ns
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		lookupKey, v.TenantID, v.UserID, "", v.ID, []byte{},
		v.Name, v.APIKey, v.APISecret, v.APIKeyPrefix, v.APIKeyHash, string(v.Status), formatTimePtrCol(v.ExpiresAt),
		v.TokenVersion, v.SecretDigest, formatTimeCol(v.CreatedAt), formatTimeCol(v.UpdatedAt), timeNSCol(v.CreatedAt))
	return err
}

func upsertUserConfigRow(ctx context.Context, q sqlq, v UserConfig, replace bool) error {
	cfgBytes, err := json.Marshal(v.AppConfig)
	if err != nil {
		return err
	}
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err = q.ExecContext(ctx, verb+` INTO as_user_configs(
		k, tenant_id, user_id, instance_id, v, app_config_json, updated_at
	) VALUES(?,?,?,?,?,?,?)`,
		composite(v.TenantID, v.UserID), v.TenantID, v.UserID, "", []byte{}, string(cfgBytes), formatTimeCol(v.UpdatedAt))
	return err
}

func upsertInstanceRow(ctx context.Context, q sqlq, v Instance, replace bool) error {
	metaJSON, err := marshalOptionalJSON(v.Metadata)
	if err != nil {
		return err
	}
	cvIssuesJSON, err := marshalOptionalJSON(v.ConfigValidation.Issues)
	if err != nil {
		return err
	}
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err = q.ExecContext(ctx, verb+` INTO as_instances(
		k, tenant_id, user_id, instance_id, v,
		name, data_dir, runtime_dir, workspace_dir, status, ready, ready_reason,
		readiness_ready, readiness_reason, readiness_config_valid, readiness_has_llm_config,
		description, metadata_json, config_validation_valid, config_validation_issues_json,
		created_at, updated_at, created_at_ns
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		v.ID, v.TenantID, v.UserID, v.ID, []byte{},
		v.Name, v.DataDir, v.RuntimeDir, v.Workspace, string(v.Status), boolToInt(v.Ready), v.ReadyReason,
		boolToInt(v.Readiness.Ready), v.Readiness.Reason, boolToInt(v.Readiness.ConfigValid), boolToInt(v.Readiness.HasLLMConfig),
		v.Description, metaJSON, boolToInt(v.ConfigValidation.Valid), cvIssuesJSON,
		formatTimeCol(v.CreatedAt), formatTimeCol(v.UpdatedAt), timeNSCol(v.CreatedAt))
	return err
}

func upsertSessionRow(ctx context.Context, q sqlq, v Session, replace bool) error {
	metaJSON, err := marshalOptionalJSON(v.Metadata)
	if err != nil {
		return err
	}
	var paJSON string
	if v.PendingAsk != nil {
		b, err := json.Marshal(v.PendingAsk)
		if err != nil {
			return err
		}
		paJSON = string(b)
	}
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err = q.ExecContext(ctx, verb+` INTO as_sessions(
		k, tenant_id, user_id, instance_id, client_session_key, v,
		agent_id, title, metadata_json, archived, archived_at, waiting_for_user,
		pending_ask_json, last_message_at, created_at, updated_at, created_at_ns
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		v.ID, v.TenantID, v.UserID, v.InstanceID, sessionClientKey(v), []byte{},
		v.AgentID, v.Title, metaJSON, boolToInt(v.Archived), formatTimePtrCol(v.ArchivedAt), boolToInt(v.WaitingForUser),
		paJSON, formatTimePtrCol(v.LastMessageAt), formatTimeCol(v.CreatedAt), formatTimeCol(v.UpdatedAt), timeNSCol(v.CreatedAt))
	return err
}

func upsertRunRow(ctx context.Context, q sqlq, v Run, replace bool) error {
	frozen := freezeRun(v)
	metaJSON, err := marshalOptionalJSON(frozen.Metadata)
	if err != nil {
		return err
	}
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err = q.ExecContext(ctx, verb+` INTO as_runs(
		k, tenant_id, user_id, instance_id, session_id, user_message_id, v,
		assistant_message_id, status, error_text, response_source, waiting_for_user, paused,
		duration_ms, started_at, started_at_ns, completed_at, metadata_json
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		frozen.ID, frozen.TenantID, frozen.UserID, frozen.InstanceID, frozen.SessionID, frozen.UserMessageID, []byte{},
		frozen.AssistantMessageID, string(frozen.Status), frozen.Error, frozen.ResponseSource, boolToInt(frozen.WaitingForUser), boolToInt(frozen.Paused),
		frozen.DurationMs, formatTimeCol(frozen.StartedAt), timeNSCol(frozen.StartedAt), formatTimePtrCol(frozen.CompletedAt), metaJSON)
	return err
}

func insertMessageRow(ctx context.Context, q sqlq, sid string, idx int64, v Message) error {
	frozen := freezeMessage(v)
	attJSON, err := marshalOptionalJSON(frozen.Attachments)
	if err != nil {
		return err
	}
	metaJSON, err := marshalOptionalJSON(frozen.Metadata)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO as_messages(
		session_id, idx, id, client_message_id, v,
		tenant_id, user_id, instance_id, role, input_type, output_type, content, attachments_json, metadata_json, created_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sid, idx, frozen.ID, messageClientID(frozen), []byte{},
		frozen.TenantID, frozen.UserID, frozen.InstanceID, string(frozen.Role), frozen.InputType, frozen.OutputType,
		frozen.Content, attJSON, metaJSON, formatTimeCol(frozen.CreatedAt))
	return err
}

func updateMessageRow(ctx context.Context, q sqlq, v Message) (int64, error) {
	frozen := freezeMessage(v)
	attJSON, err := marshalOptionalJSON(frozen.Attachments)
	if err != nil {
		return 0, err
	}
	metaJSON, err := marshalOptionalJSON(frozen.Metadata)
	if err != nil {
		return 0, err
	}
	res, err := q.ExecContext(ctx, `UPDATE as_messages SET
		v=?, client_message_id=?, tenant_id=?, user_id=?, instance_id=?, role=?,
		input_type=?, output_type=?, content=?, attachments_json=?, metadata_json=?, created_at=?
		WHERE session_id=? AND id=?`,
		[]byte{}, messageClientID(frozen), frozen.TenantID, frozen.UserID, frozen.InstanceID, string(frozen.Role),
		frozen.InputType, frozen.OutputType, frozen.Content, attJSON, metaJSON, formatTimeCol(frozen.CreatedAt),
		frozen.SessionID, frozen.ID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func upsertRunEventRow(ctx context.Context, q sqlq, scope string, ev RunEvent, replace bool) error {
	payloadJSON, err := marshalOptionalJSON(ev.Payload)
	if err != nil {
		return err
	}
	verb := "INSERT"
	if replace {
		verb = "INSERT OR REPLACE"
	}
	_, err = q.ExecContext(ctx, verb+` INTO as_run_events(
		scope, seq, tenant_id, user_id, run_id, id, v,
		instance_id, session_id, event_type, schema_version, payload_json, occurred_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		scope, ev.Sequence, ev.TenantID, ev.UserID, ev.RunID, ev.ID, []byte{},
		ev.InstanceID, ev.SessionID, ev.Type, ev.SchemaVersion, payloadJSON, formatTimeCol(ev.OccurredAt))
	return err
}

func insertAuditEventRow(ctx context.Context, q sqlq, idx int64, v AuditEvent) error {
	metaJSON, err := marshalOptionalJSON(v.Metadata)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO as_audit_events(
		idx, tenant_id, user_id, v,
		id, actor_type, actor_tenant_id, actor_user_id, action, resource_type, resource_id, metadata_json, created_at, created_at_ns
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		idx, v.TenantID, v.UserID, []byte{},
		v.ID, v.ActorType, v.ActorTenant, v.ActorUser, v.Action, v.ResourceType, v.ResourceID,
		metaJSON, formatTimeCol(v.CreatedAt), timeNSCol(v.CreatedAt))
	return err
}

// --- Generic query helpers for typed rows ---

func sqliteOneRow[T any](ctx context.Context, q sqlq, query string, notFound error, scan func(interface{ Scan(...any) error }) (T, error), args ...any) (T, error) {
	var zero T
	row := q.QueryRowContext(ctx, query, args...)
	out, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return zero, notFound
	}
	return out, err
}

func sqliteManyRows[T any](ctx context.Context, q sqlq, query string, scan func(interface{ Scan(...any) error }) (T, error), args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0)
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, item)
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Additive relational column migration + one-time backfill from legacy v BLOB ---

var sqliteRelationalAlterStmts = []string{
	`ALTER TABLE as_meta ADD COLUMN relational_backfill INTEGER NOT NULL DEFAULT 0`,
	// as_tenants
	`ALTER TABLE as_tenants ADD COLUMN name TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_tenants ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_tenants ADD COLUMN quota_max_instances INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_tenants ADD COLUMN quota_max_sessions INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_tenants ADD COLUMN quota_max_messages INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_tenants ADD COLUMN quota_max_runs INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_tenants ADD COLUMN delete_protected INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_tenants ADD COLUMN delete_protection_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_tenants ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_tenants ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_tenants ADD COLUMN created_at_ns INTEGER NOT NULL DEFAULT 0`,
	// as_users
	`ALTER TABLE as_users ADD COLUMN name TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_users ADD COLUMN email TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_users ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_users ADD COLUMN quota_max_instances INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_users ADD COLUMN quota_max_sessions INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_users ADD COLUMN quota_max_messages INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_users ADD COLUMN quota_max_runs INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_users ADD COLUMN delete_protected INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_users ADD COLUMN delete_protection_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_users ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_users ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_users ADD COLUMN created_at_ns INTEGER NOT NULL DEFAULT 0`,
	// as_credentials
	`ALTER TABLE as_credentials ADD COLUMN name TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN api_key TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN api_secret TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN api_key_prefix TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN api_key_hash TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN expires_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN token_version INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_credentials ADD COLUMN secret_digest TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_credentials ADD COLUMN created_at_ns INTEGER NOT NULL DEFAULT 0`,
	// as_user_configs
	`ALTER TABLE as_user_configs ADD COLUMN app_config_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_user_configs ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`,
	// as_instances
	`ALTER TABLE as_instances ADD COLUMN name TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN data_dir TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN runtime_dir TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN workspace_dir TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN ready INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_instances ADD COLUMN ready_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN readiness_ready INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_instances ADD COLUMN readiness_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN readiness_config_valid INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_instances ADD COLUMN readiness_has_llm_config INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_instances ADD COLUMN description TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN metadata_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN config_validation_valid INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_instances ADD COLUMN config_validation_issues_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_instances ADD COLUMN created_at_ns INTEGER NOT NULL DEFAULT 0`,
	// as_sessions
	`ALTER TABLE as_sessions ADD COLUMN agent_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN metadata_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN archived INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_sessions ADD COLUMN archived_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN waiting_for_user INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_sessions ADD COLUMN pending_ask_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN last_message_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_sessions ADD COLUMN created_at_ns INTEGER NOT NULL DEFAULT 0`,
	// as_runs
	`ALTER TABLE as_runs ADD COLUMN assistant_message_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_runs ADD COLUMN status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_runs ADD COLUMN error_text TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_runs ADD COLUMN response_source TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_runs ADD COLUMN waiting_for_user INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_runs ADD COLUMN paused INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_runs ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_runs ADD COLUMN started_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_runs ADD COLUMN started_at_ns INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE as_runs ADD COLUMN completed_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_runs ADD COLUMN metadata_json TEXT NOT NULL DEFAULT ''`,
	// as_messages
	`ALTER TABLE as_messages ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN user_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN instance_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN role TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN input_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN output_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN content TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN attachments_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN metadata_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_messages ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	// as_run_events
	`ALTER TABLE as_run_events ADD COLUMN instance_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_run_events ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_run_events ADD COLUMN event_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_run_events ADD COLUMN schema_version TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_run_events ADD COLUMN payload_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_run_events ADD COLUMN occurred_at TEXT NOT NULL DEFAULT ''`,
	// as_audit_events
	`ALTER TABLE as_audit_events ADD COLUMN id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN actor_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN actor_tenant_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN actor_user_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN action TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN resource_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN resource_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN metadata_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE as_audit_events ADD COLUMN created_at_ns INTEGER NOT NULL DEFAULT 0`,
}

// ensureRelationalBackfill migrates any legacy rows stored as whole-struct JSON
// in v into their typed relational columns once and clears v so no duplicate
// JSON blob remains on disk.
func (s *SQLiteStore) ensureRelationalBackfill(ctx context.Context) error {
	var done int
	err := s.db.QueryRowContext(ctx, `SELECT relational_backfill FROM as_meta WHERE id=1`).Scan(&done)
	if err == nil && done == 1 {
		return nil
	}
	for _, stmt := range sqliteRelationalAlterStmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return err
		}
	}
	err = s.db.QueryRowContext(ctx, `SELECT relational_backfill FROM as_meta WHERE id=1`).Scan(&done)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && done == 1) {
		return nil
	}
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := backfillTableFromV[Tenant](ctx, tx, "as_tenants", func(k string, v Tenant) error {
		if v.ID == "" {
			v.ID = k
		}
		return upsertTenantRow(ctx, tx, v, true)
	}); err != nil {
		return err
	}
	if err := backfillTableFromV[User](ctx, tx, "as_users", func(_ string, v User) error {
		return upsertUserRow(ctx, tx, v, true)
	}); err != nil {
		return err
	}
	if err := backfillTableFromV[Credential](ctx, tx, "as_credentials", func(k string, v Credential) error {
		return upsertCredentialRow(ctx, tx, k, v, true)
	}); err != nil {
		return err
	}
	if err := backfillTableFromV[UserConfig](ctx, tx, "as_user_configs", func(_ string, v UserConfig) error {
		return upsertUserConfigRow(ctx, tx, v, true)
	}); err != nil {
		return err
	}
	if err := backfillTableFromV[Instance](ctx, tx, "as_instances", func(_ string, v Instance) error {
		return upsertInstanceRow(ctx, tx, v, true)
	}); err != nil {
		return err
	}
	if err := backfillTableFromV[Session](ctx, tx, "as_sessions", func(_ string, v Session) error {
		return upsertSessionRow(ctx, tx, v, true)
	}); err != nil {
		return err
	}
	if err := backfillTableFromV[Run](ctx, tx, "as_runs", func(_ string, v Run) error {
		return upsertRunRow(ctx, tx, v, true)
	}); err != nil {
		return err
	}
	if err := backfillMessagesFromV(ctx, tx); err != nil {
		return err
	}
	if err := backfillRunEventsFromV(ctx, tx); err != nil {
		return err
	}
	if err := backfillAuditEventsFromV(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE as_meta SET relational_backfill=1 WHERE id=1`); err != nil {
		return err
	}
	return tx.Commit()
}

func backfillTableFromV[T any](ctx context.Context, tx *sql.Tx, table string, apply func(k string, v T) error) error {
	rows, err := tx.QueryContext(ctx, `SELECT k, v FROM `+table+` WHERE length(v) > 0`)
	if err != nil {
		return err
	}
	type item struct {
		k string
		v T
	}
	var items []item
	for rows.Next() {
		var k string
		var raw []byte
		if err := rows.Scan(&k, &raw); err != nil {
			rows.Close()
			return err
		}
		var val T
		if err := json.Unmarshal(raw, &val); err != nil {
			rows.Close()
			return fmt.Errorf("backfill %s %q: %w", table, k, err)
		}
		items = append(items, item{k: k, v: val})
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	for _, it := range items {
		if err := apply(it.k, it.v); err != nil {
			return err
		}
	}
	return nil
}

func backfillMessagesFromV(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT session_id, idx, v FROM as_messages WHERE length(v) > 0`)
	if err != nil {
		return err
	}
	type item struct {
		sid string
		idx int64
		v   Message
	}
	var items []item
	for rows.Next() {
		var it item
		var raw []byte
		if err := rows.Scan(&it.sid, &it.idx, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &it.v); err != nil {
			rows.Close()
			return fmt.Errorf("backfill as_messages %q/%d: %w", it.sid, it.idx, err)
		}
		items = append(items, it)
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	for _, it := range items {
		frozen := freezeMessage(it.v)
		attJSON, err := marshalOptionalJSON(frozen.Attachments)
		if err != nil {
			return err
		}
		metaJSON, err := marshalOptionalJSON(frozen.Metadata)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE as_messages SET
			v=?, tenant_id=?, user_id=?, instance_id=?, role=?, input_type=?, output_type=?,
			content=?, attachments_json=?, metadata_json=?, created_at=?
			WHERE session_id=? AND idx=?`,
			[]byte{}, frozen.TenantID, frozen.UserID, frozen.InstanceID, string(frozen.Role),
			frozen.InputType, frozen.OutputType, frozen.Content, attJSON, metaJSON, formatTimeCol(frozen.CreatedAt),
			it.sid, it.idx); err != nil {
			return err
		}
	}
	return nil
}

func backfillRunEventsFromV(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT scope, seq, v FROM as_run_events WHERE length(v) > 0`)
	if err != nil {
		return err
	}
	type item struct {
		scope string
		seq   uint64
		v     RunEvent
	}
	var items []item
	for rows.Next() {
		var it item
		var raw []byte
		if err := rows.Scan(&it.scope, &it.seq, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &it.v); err != nil {
			rows.Close()
			return fmt.Errorf("backfill as_run_events %q/%d: %w", it.scope, it.seq, err)
		}
		items = append(items, it)
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	for _, it := range items {
		if err := upsertRunEventRow(ctx, tx, it.scope, it.v, true); err != nil {
			return err
		}
	}
	return nil
}

func backfillAuditEventsFromV(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT idx, v FROM as_audit_events WHERE length(v) > 0`)
	if err != nil {
		return err
	}
	type item struct {
		idx int64
		v   AuditEvent
	}
	var items []item
	for rows.Next() {
		var it item
		var raw []byte
		if err := rows.Scan(&it.idx, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &it.v); err != nil {
			rows.Close()
			return fmt.Errorf("backfill as_audit_events %d: %w", it.idx, err)
		}
		items = append(items, it)
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	for _, it := range items {
		metaJSON, err := marshalOptionalJSON(it.v.Metadata)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE as_audit_events SET
			v=?, id=?, actor_type=?, actor_tenant_id=?, actor_user_id=?, action=?,
			resource_type=?, resource_id=?, metadata_json=?, created_at=?, created_at_ns=?
			WHERE idx=?`,
			[]byte{}, it.v.ID, it.v.ActorType, it.v.ActorTenant, it.v.ActorUser, it.v.Action,
			it.v.ResourceType, it.v.ResourceID, metaJSON, formatTimeCol(it.v.CreatedAt), timeNSCol(it.v.CreatedAt),
			it.idx); err != nil {
			return err
		}
	}
	return nil
}

// Keep corelib import referenced for UserConfig.AppConfig.
var _ corelib.AppConfig
