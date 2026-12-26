package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// mobile_state_relational.go replaces whole-struct `payload` JSON blob storage
// across all 11 mobile state SQLite tables with typed relational columns.
// Legacy databases with existing `payload` blobs are backfilled once on open
// (tracked via mobile_state_meta key `relational_v1`) and cleared so new rows
// never duplicate structs as JSON blobs.

func mobileFormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func mobileParseTime(raw string) time.Time {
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

func mobileBoolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func mobileMarshalOptJSON(v any) (string, error) {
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

var mobileRelationalAlterStmts = []string{
	// drafts
	`ALTER TABLE drafts ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN template TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN markdown TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN source_filename TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN source_content_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN source_path TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN source_size INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE drafts ADD COLUMN source_encoding TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN source_original_size INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE drafts ADD COLUMN source_content_sha256 TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE drafts ADD COLUMN images_json TEXT NOT NULL DEFAULT ''`,
	// exports
	`ALTER TABLE exports ADD COLUMN format TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE exports ADD COLUMN message TEXT NOT NULL DEFAULT ''`,
	// uploads
	`ALTER TABLE uploads ADD COLUMN filename TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN content_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN message TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN claimed_by TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN source_path TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN source_size INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE uploads ADD COLUMN source_encoding TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN source_original_size INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE uploads ADD COLUMN ocr_markdown TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN ocr_message TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN ocr_error TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE uploads ADD COLUMN uploaded_at TEXT NOT NULL DEFAULT ''`,
	// meeting_recordings
	`ALTER TABLE meeting_recordings ADD COLUMN conversation_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN purpose TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN content_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN message TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN failure_code TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE meeting_recordings ADD COLUMN process_mode TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN progress REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE meeting_recordings ADD COLUMN duration_sec REAL NOT NULL DEFAULT 0`,
	`ALTER TABLE meeting_recordings ADD COLUMN size_bytes INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE meeting_recordings ADD COLUMN sha256 TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN dir TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN transcript TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN minutes TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN speaker_segments_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN transcript_draft_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN minutes_draft_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN retention_until TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN hardware_client_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN hardware_notified_status TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE meeting_recordings ADD COLUMN hardware_notified INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE meeting_recordings ADD COLUMN document_quota_bytes INTEGER NOT NULL DEFAULT 0`,
	// digital_employee_tasks
	`ALTER TABLE digital_employee_tasks ADD COLUMN prompt TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE digital_employee_tasks ADD COLUMN task_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE digital_employee_tasks ADD COLUMN context_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE digital_employee_tasks ADD COLUMN result TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE digital_employee_tasks ADD COLUMN message TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE digital_employee_tasks ADD COLUMN claimed_by TEXT NOT NULL DEFAULT ''`,
	// push_devices
	`ALTER TABLE push_devices ADD COLUMN platform TEXT NOT NULL DEFAULT ''`,
	// push_pending
	`ALTER TABLE push_pending ADD COLUMN item_type TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE push_pending ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE push_pending ADD COLUMN body TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE push_pending ADD COLUMN item_payload TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE push_pending ADD COLUMN dedupe_key TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE push_pending ADD COLUMN data_json TEXT NOT NULL DEFAULT ''`,
	// server_profiles
	`ALTER TABLE server_profiles ADD COLUMN name TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_profiles ADD COLUMN port INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE server_profiles ADD COLUMN username TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_profiles ADD COLUMN auth_mode TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_profiles ADD COLUMN tag TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_profiles ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
	// ssh_configs
	`ALTER TABLE ssh_configs ADD COLUMN auth_mode TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE ssh_configs ADD COLUMN encrypted_secret TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE ssh_configs ADD COLUMN encrypted_passphrase TEXT NOT NULL DEFAULT ''`,
	// mobile_agent_messages
	`ALTER TABLE mobile_agent_messages ADD COLUMN text TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE mobile_agent_messages ADD COLUMN sources_json TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE mobile_agent_messages ADD COLUMN bot_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE mobile_agent_messages ADD COLUMN bot_name TEXT NOT NULL DEFAULT ''`,
}

func mobileEnsureRelationalSchema(db *sql.DB) error {
	var done string
	err := db.QueryRow(`SELECT value FROM mobile_state_meta WHERE key='relational_v1'`).Scan(&done)
	if err == nil && done == "1" {
		return nil
	}
	for _, stmt := range mobileRelationalAlterStmts {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return fmt.Errorf("mobile relational alter: %w", err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := mobileBackfillLegacyPayloadsTx(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO mobile_state_meta(key,value) VALUES('relational_v1','1') ON CONFLICT(key) DO UPDATE SET value='1'`); err != nil {
		return err
	}
	return tx.Commit()
}

func mobileBackfillLegacyPayloadsTx(tx *sql.Tx) error {
	// Backfill any pre-existing rows that only have legacy JSON in `payload`.
	if err := mobileBackfillTableTx[mobileDocumentDraftRecord](tx, `SELECT payload FROM drafts WHERE length(payload) > 0`, func(r mobileDocumentDraftRecord) error {
		return mobileWriteDraftTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillTableTx[mobileDocumentExportRecord](tx, `SELECT payload FROM exports WHERE length(payload) > 0`, func(r mobileDocumentExportRecord) error {
		return mobileWriteExportTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillTableTx[mobileDocumentUploadRecord](tx, `SELECT payload FROM uploads WHERE length(payload) > 0`, func(r mobileDocumentUploadRecord) error {
		return mobileWriteUploadTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillTableTx[mobileMeetingRecording](tx, `SELECT payload FROM meeting_recordings WHERE length(payload) > 0`, func(r mobileMeetingRecording) error {
		return mobileWriteMeetingTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillTableTx[mobileDigitalEmployeeTaskRecord](tx, `SELECT payload FROM digital_employee_tasks WHERE length(payload) > 0`, func(r mobileDigitalEmployeeTaskRecord) error {
		return mobileWriteDigitalTaskTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillPushDevicesTx(tx); err != nil {
		return err
	}
	if err := mobileBackfillPushPendingTx(tx); err != nil {
		return err
	}
	if err := mobileBackfillTableTx[mobileServerProfileRecord](tx, `SELECT payload FROM server_profiles WHERE length(payload) > 0`, func(r mobileServerProfileRecord) error {
		return mobileWriteServerProfileTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillTableTx[mobileSSHVaultRecord](tx, `SELECT payload FROM ssh_configs WHERE length(payload) > 0`, func(r mobileSSHVaultRecord) error {
		return mobileWriteSSHConfigTx(tx, r)
	}); err != nil {
		return err
	}
	if err := mobileBackfillAgentMessagesTx(tx); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE mobile_agent_sessions SET payload='' WHERE length(payload) > 0`)
	return err
}

func mobileBackfillTableTx[T any](tx *sql.Tx, query string, write func(T) error) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	var items []T
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		var item T
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range items {
		if err := write(item); err != nil {
			return err
		}
	}
	return nil
}

func mobileBackfillPushDevicesTx(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT tenant_id, owner_id, payload FROM push_devices WHERE length(payload) > 0`)
	if err != nil {
		return err
	}
	type item struct {
		tenantID, ownerID string
		rec               mobilePushDevice
	}
	var items []item
	for rows.Next() {
		var it item
		var raw string
		if err := rows.Scan(&it.tenantID, &it.ownerID, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(raw), &it.rec); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	for _, it := range items {
		if err := mobileWritePushDeviceTx(tx, it.tenantID, it.ownerID, it.rec); err != nil {
			return err
		}
	}
	return nil
}

func mobileBackfillPushPendingTx(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT tenant_id, owner_id, payload FROM push_pending WHERE length(payload) > 0`)
	if err != nil {
		return err
	}
	type item struct {
		tenantID, ownerID string
		rec               mobilePushPendingItem
	}
	var items []item
	for rows.Next() {
		var it item
		var raw string
		if err := rows.Scan(&it.tenantID, &it.ownerID, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(raw), &it.rec); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	for _, it := range items {
		if err := mobileWritePushPendingTx(tx, it.tenantID, it.ownerID, it.rec); err != nil {
			return err
		}
	}
	return nil
}

func mobileBackfillAgentMessagesTx(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT payload FROM mobile_agent_messages WHERE length(payload) > 0`)
	if err != nil {
		return err
	}
	var items []mobileAgentMessageRecord
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		var rec mobileAgentMessageRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			rows.Close()
			return err
		}
		items = append(items, rec)
	}
	rows.Close()
	for _, rec := range items {
		if err := mobileWriteAgentMessageRelTx(tx, rec); err != nil {
			return err
		}
	}
	return nil
}

// --- Relational writers (payload='' so no whole-struct JSON is stored) ---

func mobileWriteDraftRelTx(tx *sql.Tx, r mobileDocumentDraftRecord) error {
	imagesJSON, err := mobileMarshalOptJSON(r.Images)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO drafts(
		id, tenant_id, owner_id, updated_at, payload,
		title, template, markdown, source_filename, source_content_type,
		source_path, source_size, source_encoding, source_original_size, source_content_sha256, images_json
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		tenant_id=excluded.tenant_id, owner_id=excluded.owner_id, updated_at=excluded.updated_at, payload='',
		title=excluded.title, template=excluded.template, markdown=excluded.markdown,
		source_filename=excluded.source_filename, source_content_type=excluded.source_content_type,
		source_path=excluded.source_path, source_size=excluded.source_size,
		source_encoding=excluded.source_encoding, source_original_size=excluded.source_original_size,
		source_content_sha256=excluded.source_content_sha256, images_json=excluded.images_json`,
		r.ID, r.TenantID, r.OwnerID, mobileFormatTime(r.UpdatedAt), "",
		r.Title, r.Template, r.Markdown, r.SourceFilename, r.SourceContentType,
		r.SourcePath, r.SourceSize, r.SourceEncoding, r.SourceOriginalSize, r.SourceContentSHA256, imagesJSON)
	return err
}

func mobileWriteExportRelTx(tx *sql.Tx, r mobileDocumentExportRecord) error {
	_, err := tx.Exec(`INSERT INTO exports(
		id, tenant_id, owner_id, draft_id, status, created_at, payload, format, message
	) VALUES(?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		tenant_id=excluded.tenant_id, owner_id=excluded.owner_id, draft_id=excluded.draft_id,
		status=excluded.status, created_at=excluded.created_at, payload='',
		format=excluded.format, message=excluded.message`,
		r.JobID, r.TenantID, r.OwnerID, r.DraftID, r.Status, mobileFormatTime(r.CreatedAt), "", r.Format, r.Message)
	return err
}

func mobileWriteUploadRelTx(tx *sql.Tx, r mobileDocumentUploadRecord) error {
	_, err := tx.Exec(`INSERT INTO uploads(
		id, tenant_id, owner_id, draft_id, status, updated_at, payload,
		filename, content_type, message, claimed_by, source_path, source_size,
		source_encoding, source_original_size, ocr_markdown, ocr_message, ocr_error, uploaded_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		tenant_id=excluded.tenant_id, owner_id=excluded.owner_id, draft_id=excluded.draft_id,
		status=excluded.status, updated_at=excluded.updated_at, payload='',
		filename=excluded.filename, content_type=excluded.content_type, message=excluded.message,
		claimed_by=excluded.claimed_by, source_path=excluded.source_path, source_size=excluded.source_size,
		source_encoding=excluded.source_encoding, source_original_size=excluded.source_original_size,
		ocr_markdown=excluded.ocr_markdown, ocr_message=excluded.ocr_message, ocr_error=excluded.ocr_error,
		uploaded_at=excluded.uploaded_at`,
		r.TaskID, r.TenantID, r.OwnerID, r.DraftID, r.Status, mobileFormatTime(r.UpdatedAt), "",
		r.Filename, r.ContentType, r.Message, r.ClaimedBy, r.SourcePath, r.SourceSize,
		r.SourceEncoding, r.SourceOriginalSize, r.OCRMarkdown, r.OCRMessage, r.OCRError, mobileFormatTime(r.UploadedAt))
	return err
}

func mobileWriteMeetingRelTx(tx *sql.Tx, r mobileMeetingRecording) error {
	segJSON, err := mobileMarshalOptJSON(r.SpeakerSegments)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO meeting_recordings(
		id, tenant_id, owner_id, status, updated_at, payload,
		conversation_id, title, purpose, content_type, message, failure_code, retry_count,
		process_mode, progress, duration_sec, size_bytes, sha256, dir, transcript, minutes,
		speaker_segments_json, transcript_draft_id, minutes_draft_id, retention_until, created_at,
		hardware_client_id, hardware_notified_status, hardware_notified, document_quota_bytes
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		tenant_id=excluded.tenant_id, owner_id=excluded.owner_id, status=excluded.status, updated_at=excluded.updated_at, payload='',
		conversation_id=excluded.conversation_id, title=excluded.title, purpose=excluded.purpose,
		content_type=excluded.content_type, message=excluded.message, failure_code=excluded.failure_code,
		retry_count=excluded.retry_count, process_mode=excluded.process_mode, progress=excluded.progress,
		duration_sec=excluded.duration_sec, size_bytes=excluded.size_bytes, sha256=excluded.sha256, dir=excluded.dir,
		transcript=excluded.transcript, minutes=excluded.minutes, speaker_segments_json=excluded.speaker_segments_json,
		transcript_draft_id=excluded.transcript_draft_id, minutes_draft_id=excluded.minutes_draft_id,
		retention_until=excluded.retention_until, created_at=excluded.created_at,
		hardware_client_id=excluded.hardware_client_id, hardware_notified_status=excluded.hardware_notified_status,
		hardware_notified=excluded.hardware_notified, document_quota_bytes=excluded.document_quota_bytes`,
		r.ID, r.TenantID, r.OwnerID, r.Status, mobileFormatTime(r.UpdatedAt), "",
		r.ConversationID, r.Title, r.Purpose, r.ContentType, r.Message, r.FailureCode, r.RetryCount,
		r.ProcessMode, r.Progress, r.DurationSec, r.SizeBytes, r.SHA256, r.Dir, r.Transcript, r.Minutes,
		segJSON, r.TranscriptDraftID, r.MinutesDraftID, mobileFormatTime(r.RetentionUntil), mobileFormatTime(r.CreatedAt),
		r.HardwareClientID, r.HardwareNotifiedStatus, mobileBoolInt(r.HardwareNotified), r.DocumentQuotaBytes)
	return err
}

func mobileWriteDigitalTaskRelTx(tx *sql.Tx, r mobileDigitalEmployeeTaskRecord) error {
	ctxJSON, err := mobileMarshalOptJSON(r.Context)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO digital_employee_tasks(
		id, tenant_id, owner_id, employee_id, status, created_at, updated_at, payload,
		prompt, task_type, context_json, result, message, claimed_by
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		tenant_id=excluded.tenant_id, owner_id=excluded.owner_id, employee_id=excluded.employee_id,
		status=excluded.status, created_at=excluded.created_at, updated_at=excluded.updated_at, payload='',
		prompt=excluded.prompt, task_type=excluded.task_type, context_json=excluded.context_json,
		result=excluded.result, message=excluded.message, claimed_by=excluded.claimed_by`,
		r.TaskID, r.TenantID, r.OwnerID, r.EmployeeID, r.Status, mobileFormatTime(r.CreatedAt), mobileFormatTime(r.UpdatedAt), "",
		r.Prompt, r.TaskType, ctxJSON, r.Result, r.Message, r.ClaimedBy)
	return err
}

func mobileWritePushDeviceRelTx(tx *sql.Tx, tenantID, ownerID string, r mobilePushDevice) error {
	_, err := tx.Exec(`INSERT INTO push_devices(
		tenant_id, owner_id, id, device_id, updated_at, payload, platform
	) VALUES(?,?,?,?,?,?,?)
	ON CONFLICT(tenant_id, owner_id, id) DO UPDATE SET
		device_id=excluded.device_id, updated_at=excluded.updated_at, payload='', platform=excluded.platform`,
		tenantID, ownerID, r.Token, r.DeviceID, mobileFormatTime(r.UpdatedAt), "", r.Platform)
	return err
}

func mobileWritePushPendingRelTx(tx *sql.Tx, tenantID, ownerID string, r mobilePushPendingItem) error {
	dataJSON, err := mobileMarshalOptJSON(r.Data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO push_pending(
		tenant_id, owner_id, id, status, task_id, created_at, payload,
		item_type, title, body, item_payload, dedupe_key, data_json
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(tenant_id, owner_id, id) DO UPDATE SET
		status=excluded.status, task_id=excluded.task_id, created_at=excluded.created_at, payload='',
		item_type=excluded.item_type, title=excluded.title, body=excluded.body,
		item_payload=excluded.item_payload, dedupe_key=excluded.dedupe_key, data_json=excluded.data_json`,
		tenantID, ownerID, r.ID, r.Status, r.TaskID, mobileFormatTime(r.CreatedAt), "",
		r.Type, r.Title, r.Body, r.Payload, r.DedupeKey, dataJSON)
	return err
}

func mobileWriteServerProfileRelTx(tx *sql.Tx, r mobileServerProfileRecord) error {
	_, err := tx.Exec(`INSERT INTO server_profiles(
		tenant_id, owner_id, source_machine_id, id, host, updated_at, payload,
		name, port, username, auth_mode, tag, note
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(tenant_id, owner_id, source_machine_id, id) DO UPDATE SET
		host=excluded.host, updated_at=excluded.updated_at, payload='',
		name=excluded.name, port=excluded.port, username=excluded.username,
		auth_mode=excluded.auth_mode, tag=excluded.tag, note=excluded.note`,
		r.TenantID, r.OwnerID, r.SourceMachineID, r.ProfileID, r.Host, mobileFormatTime(r.UpdatedAt), "",
		r.Name, r.Port, r.Username, r.AuthMode, r.Tag, r.Note)
	return err
}

func mobileWriteSSHConfigRelTx(tx *sql.Tx, r mobileSSHVaultRecord) error {
	_, err := tx.Exec(`INSERT INTO ssh_configs(
		tenant_id, owner_id, profile_id, updated_at, payload,
		auth_mode, encrypted_secret, encrypted_passphrase
	) VALUES(?,?,?,?,?,?,?,?)
	ON CONFLICT(tenant_id, owner_id, profile_id) DO UPDATE SET
		updated_at=excluded.updated_at, payload='',
		auth_mode=excluded.auth_mode, encrypted_secret=excluded.encrypted_secret,
		encrypted_passphrase=excluded.encrypted_passphrase`,
		r.TenantID, r.OwnerID, r.ProfileID, mobileFormatTime(r.UpdatedAt), "",
		r.AuthMode, r.EncryptedSecret, r.EncryptedPassphrase)
	return err
}

func mobileWriteAgentMessageRelTx(tx *sql.Tx, r mobileAgentMessageRecord) error {
	sourcesJSON, err := mobileMarshalOptJSON(r.Sources)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO mobile_agent_messages(
		tenant_id, owner_id, id, session_id, role, created_at, payload,
		text, sources_json, bot_id, bot_name
	) VALUES(?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(tenant_id, owner_id, id) DO UPDATE SET
		session_id=excluded.session_id, role=excluded.role, created_at=excluded.created_at, payload='',
		text=excluded.text, sources_json=excluded.sources_json, bot_id=excluded.bot_id, bot_name=excluded.bot_name`,
		r.TenantID, r.OwnerID, r.ID, r.SessionID, r.Role, mobileFormatTime(r.CreatedAt), "",
		r.Text, sourcesJSON, r.BotID, r.BotName)
	return err
}

// --- Relational readers ---

func mobileReadDraftsRelDB(db *sql.DB, out map[string]mobileDocumentDraftRecord) error {
	rows, err := db.Query(`SELECT id, tenant_id, owner_id, updated_at, title, template, markdown,
		source_filename, source_content_type, source_path, source_size, source_encoding,
		source_original_size, source_content_sha256, images_json FROM drafts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileDocumentDraftRecord
		var updatedAt, imagesJSON string
		if err := rows.Scan(&r.ID, &r.TenantID, &r.OwnerID, &updatedAt, &r.Title, &r.Template, &r.Markdown,
			&r.SourceFilename, &r.SourceContentType, &r.SourcePath, &r.SourceSize, &r.SourceEncoding,
			&r.SourceOriginalSize, &r.SourceContentSHA256, &imagesJSON); err != nil {
			return err
		}
		r.UpdatedAt = mobileParseTime(updatedAt)
		if imagesJSON != "" {
			_ = json.Unmarshal([]byte(imagesJSON), &r.Images)
		}
		out[r.ID] = r
	}
	return rows.Err()
}

func mobileReadExportsRelDB(db *sql.DB, out map[string]mobileDocumentExportRecord) error {
	rows, err := db.Query(`SELECT id, tenant_id, owner_id, draft_id, status, created_at, format, message FROM exports`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileDocumentExportRecord
		var createdAt string
		if err := rows.Scan(&r.JobID, &r.TenantID, &r.OwnerID, &r.DraftID, &r.Status, &createdAt, &r.Format, &r.Message); err != nil {
			return err
		}
		r.CreatedAt = mobileParseTime(createdAt)
		out[r.JobID] = r
	}
	return rows.Err()
}

func mobileReadUploadsRelDB(db *sql.DB, out map[string]mobileDocumentUploadRecord) error {
	rows, err := db.Query(`SELECT id, tenant_id, owner_id, draft_id, status, updated_at,
		filename, content_type, message, claimed_by, source_path, source_size,
		source_encoding, source_original_size, ocr_markdown, ocr_message, ocr_error, uploaded_at FROM uploads`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileDocumentUploadRecord
		var updatedAt, uploadedAt string
		if err := rows.Scan(&r.TaskID, &r.TenantID, &r.OwnerID, &r.DraftID, &r.Status, &updatedAt,
			&r.Filename, &r.ContentType, &r.Message, &r.ClaimedBy, &r.SourcePath, &r.SourceSize,
			&r.SourceEncoding, &r.SourceOriginalSize, &r.OCRMarkdown, &r.OCRMessage, &r.OCRError, &uploadedAt); err != nil {
			return err
		}
		r.UpdatedAt = mobileParseTime(updatedAt)
		r.UploadedAt = mobileParseTime(uploadedAt)
		out[r.TaskID] = r
	}
	return rows.Err()
}

func mobileReadMeetingsRelDB(db *sql.DB, out map[string]mobileMeetingRecording) error {
	rows, err := db.Query(`SELECT id, tenant_id, owner_id, status, updated_at,
		conversation_id, title, purpose, content_type, message, failure_code, retry_count,
		process_mode, progress, duration_sec, size_bytes, sha256, dir, transcript, minutes,
		speaker_segments_json, transcript_draft_id, minutes_draft_id, retention_until, created_at,
		hardware_client_id, hardware_notified_status, hardware_notified, document_quota_bytes FROM meeting_recordings`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileMeetingRecording
		var updatedAt, segJSON, retentionUntil, createdAt string
		var hwNotified int
		if err := rows.Scan(&r.ID, &r.TenantID, &r.OwnerID, &r.Status, &updatedAt,
			&r.ConversationID, &r.Title, &r.Purpose, &r.ContentType, &r.Message, &r.FailureCode, &r.RetryCount,
			&r.ProcessMode, &r.Progress, &r.DurationSec, &r.SizeBytes, &r.SHA256, &r.Dir, &r.Transcript, &r.Minutes,
			&segJSON, &r.TranscriptDraftID, &r.MinutesDraftID, &retentionUntil, &createdAt,
			&r.HardwareClientID, &r.HardwareNotifiedStatus, &hwNotified, &r.DocumentQuotaBytes); err != nil {
			return err
		}
		r.UpdatedAt = mobileParseTime(updatedAt)
		r.RetentionUntil = mobileParseTime(retentionUntil)
		r.CreatedAt = mobileParseTime(createdAt)
		r.HardwareNotified = hwNotified != 0
		if segJSON != "" {
			_ = json.Unmarshal([]byte(segJSON), &r.SpeakerSegments)
		}
		out[r.ID] = r
	}
	return rows.Err()
}

func mobileReadDigitalTasksRelDB(db *sql.DB, out map[string]mobileDigitalEmployeeTaskRecord) error {
	rows, err := db.Query(`SELECT id, tenant_id, owner_id, employee_id, status, created_at, updated_at,
		prompt, task_type, context_json, result, message, claimed_by FROM digital_employee_tasks`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileDigitalEmployeeTaskRecord
		var createdAt, updatedAt, ctxJSON string
		if err := rows.Scan(&r.TaskID, &r.TenantID, &r.OwnerID, &r.EmployeeID, &r.Status, &createdAt, &updatedAt,
			&r.Prompt, &r.TaskType, &ctxJSON, &r.Result, &r.Message, &r.ClaimedBy); err != nil {
			return err
		}
		r.CreatedAt = mobileParseTime(createdAt)
		r.UpdatedAt = mobileParseTime(updatedAt)
		if ctxJSON != "" {
			_ = json.Unmarshal([]byte(ctxJSON), &r.Context)
		}
		out[r.TaskID] = r
	}
	return rows.Err()
}

func mobileReadPushDevicesRelDB(db *sql.DB, out map[string][]mobilePushDevice) error {
	rows, err := db.Query(`SELECT tenant_id, owner_id, id, device_id, updated_at, platform FROM push_devices ORDER BY tenant_id, owner_id, updated_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tenantID, ownerID, updatedAt string
		var r mobilePushDevice
		if err := rows.Scan(&tenantID, &ownerID, &r.Token, &r.DeviceID, &updatedAt, &r.Platform); err != nil {
			return err
		}
		r.UpdatedAt = mobileParseTime(updatedAt)
		key := mobilePushUserKey(tenantID, ownerID)
		out[key] = append(out[key], r)
	}
	return rows.Err()
}

func mobileReadPushPendingRelDB(db *sql.DB, out map[string][]mobilePushPendingItem) error {
	rows, err := db.Query(`SELECT tenant_id, owner_id, id, status, task_id, created_at,
		item_type, title, body, item_payload, dedupe_key, data_json FROM push_pending ORDER BY tenant_id, owner_id, created_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tenantID, ownerID, createdAt, dataJSON string
		var r mobilePushPendingItem
		if err := rows.Scan(&tenantID, &ownerID, &r.ID, &r.Status, &r.TaskID, &createdAt,
			&r.Type, &r.Title, &r.Body, &r.Payload, &r.DedupeKey, &dataJSON); err != nil {
			return err
		}
		r.CreatedAt = mobileParseTime(createdAt)
		if dataJSON != "" {
			_ = json.Unmarshal([]byte(dataJSON), &r.Data)
		}
		key := mobilePushUserKey(tenantID, ownerID)
		out[key] = append(out[key], r)
	}
	return rows.Err()
}

func mobileReadServerProfilesRelDB(db *sql.DB, out map[string]mobileServerProfileRecord) error {
	rows, err := db.Query(`SELECT tenant_id, owner_id, source_machine_id, id, host, updated_at,
		name, port, username, auth_mode, tag, note FROM server_profiles`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileServerProfileRecord
		var updatedAt string
		if err := rows.Scan(&r.TenantID, &r.OwnerID, &r.SourceMachineID, &r.ProfileID, &r.Host, &updatedAt,
			&r.Name, &r.Port, &r.Username, &r.AuthMode, &r.Tag, &r.Note); err != nil {
			return err
		}
		r.UpdatedAt = mobileParseTime(updatedAt)
		key := r.TenantID + "\x00" + r.OwnerID + "\x00" + r.SourceMachineID + "\x00" + r.ProfileID
		out[key] = r
	}
	return rows.Err()
}

func mobileReadSSHConfigsRelDB(db *sql.DB, out map[string]mobileSSHVaultRecord) error {
	rows, err := db.Query(`SELECT tenant_id, owner_id, profile_id, updated_at,
		auth_mode, encrypted_secret, encrypted_passphrase FROM ssh_configs`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r mobileSSHVaultRecord
		var updatedAt string
		if err := rows.Scan(&r.TenantID, &r.OwnerID, &r.ProfileID, &updatedAt,
			&r.AuthMode, &r.EncryptedSecret, &r.EncryptedPassphrase); err != nil {
			return err
		}
		r.UpdatedAt = mobileParseTime(updatedAt)
		key := mobileSSHVaultMapKey(r.TenantID, r.OwnerID, r.ProfileID)
		out[key] = r
	}
	return rows.Err()
}

func mobileScanAgentSessionRow(s interface{ Scan(...any) error }) (mobileAgentSessionRecord, error) {
	var r mobileAgentSessionRecord
	var isMain, pinned int
	var createdAt, updatedAt string
	if err := s.Scan(&r.TenantID, &r.OwnerID, &r.ID, &r.Title, &isMain, &pinned, &createdAt, &updatedAt); err != nil {
		return mobileAgentSessionRecord{}, err
	}
	r.IsMain = isMain != 0
	r.Pinned = pinned != 0
	r.CreatedAt = mobileParseTime(createdAt)
	r.UpdatedAt = mobileParseTime(updatedAt)
	return r, nil
}

func mobileScanAgentMessageRow(s interface{ Scan(...any) error }) (mobileAgentMessageRecord, error) {
	var r mobileAgentMessageRecord
	var createdAt, sourcesJSON string
	if err := s.Scan(&r.TenantID, &r.OwnerID, &r.ID, &r.SessionID, &r.Role, &createdAt, &r.Text, &sourcesJSON, &r.BotID, &r.BotName); err != nil {
		return mobileAgentMessageRecord{}, err
	}
	r.CreatedAt = mobileParseTime(createdAt)
	if sourcesJSON != "" {
		_ = json.Unmarshal([]byte(sourcesJSON), &r.Sources)
	}
	return r, nil
}

// mobileSyncPushUserTx upserts current devices/pending items and deletes only
// removed IDs instead of deleting and reinserting every row on each update.
func mobileSyncPushUserTx(tx *sql.Tx, tenantID, ownerID string, devices []mobilePushDevice, pending []mobilePushPendingItem) error {
	keepDev := make(map[string]struct{}, len(devices))
	for _, d := range devices {
		keepDev[d.Token] = struct{}{}
		if err := mobileWritePushDeviceTx(tx, tenantID, ownerID, d); err != nil {
			return err
		}
	}
	if len(keepDev) == 0 {
		if _, err := tx.Exec(`DELETE FROM push_devices WHERE tenant_id=? AND owner_id=?`, tenantID, ownerID); err != nil {
			return err
		}
	} else {
		rows, err := tx.Query(`SELECT id FROM push_devices WHERE tenant_id=? AND owner_id=?`, tenantID, ownerID)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if _, ok := keepDev[id]; !ok {
				stale = append(stale, id)
			}
		}
		rows.Close()
		for _, id := range stale {
			if _, err := tx.Exec(`DELETE FROM push_devices WHERE tenant_id=? AND owner_id=? AND id=?`, tenantID, ownerID, id); err != nil {
				return err
			}
		}
	}

	keepPend := make(map[string]struct{}, len(pending))
	for _, p := range pending {
		keepPend[p.ID] = struct{}{}
		if err := mobileWritePushPendingTx(tx, tenantID, ownerID, p); err != nil {
			return err
		}
	}
	if len(keepPend) == 0 {
		if _, err := tx.Exec(`DELETE FROM push_pending WHERE tenant_id=? AND owner_id=?`, tenantID, ownerID); err != nil {
			return err
		}
	} else {
		rows, err := tx.Query(`SELECT id FROM push_pending WHERE tenant_id=? AND owner_id=?`, tenantID, ownerID)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if _, ok := keepPend[id]; !ok {
				stale = append(stale, id)
			}
		}
		rows.Close()
		for _, id := range stale {
			if _, err := tx.Exec(`DELETE FROM push_pending WHERE tenant_id=? AND owner_id=? AND id=?`, tenantID, ownerID, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Keep errors import referenced.
var _ = errors.Is
