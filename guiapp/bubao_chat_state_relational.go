package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"strings"
)

const bubaoChatCurrentScope = "current"

func bubaoChatLocationScope(location int) string {
	if location == bubaoChatArchiveLocation {
		return "archive"
	}
	return "hot"
}

func bubaoChatSessionScope(sessionID string) string {
	return "session:" + sessionID
}

// migrateBubaoChatRelationalSchema upgrades legacy bubao_chat_state.db tables
// (which stored report_json, briefing_json, spoken_keys_json, meta spoken_keys,
// and digest payload_json) into normalized relational tables and rebuilds the
// parent tables without JSON blob columns.
func migrateBubaoChatRelationalSchema(db *sql.DB) error {
	if err := migrateBubaoChatMetaSpokenKeys(db); err != nil {
		return err
	}
	if err := migrateBubaoChatMessagesTable(db); err != nil {
		return err
	}
	if err := migrateBubaoChatSessionsTable(db); err != nil {
		return err
	}
	if err := migrateBubaoChatSessionMessagesTable(db); err != nil {
		return err
	}
	if err := migrateBubaoChatDigestTableSchema(db); err != nil {
		return err
	}
	return nil
}

func migrateBubaoChatMetaSpokenKeys(db *sql.DB) error {
	var raw string
	err := db.QueryRow(`SELECT value FROM bubao_chat_meta WHERE key='spoken_keys'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var keys []string
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			log.Printf("[bubao] chat state legacy spoken keys unreadable: %v", err)
		}
	}
	if err := writeBubaoChatSpokenKeysTx(tx, bubaoChatCurrentScope, keys); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_meta WHERE key='spoken_keys'`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateBubaoChatMessagesTable(db *sql.DB) error {
	hasReportJSON, err := sqliteColumnExists(db, "bubao_chat_messages", "report_json")
	if err != nil {
		return err
	}
	hasBriefingJSON, err := sqliteColumnExists(db, "bubao_chat_messages", "briefing_json")
	if err != nil {
		return err
	}
	hasTaskKey, err := sqliteColumnExists(db, "bubao_chat_messages", "task_key")
	if err != nil {
		return err
	}
	if !hasReportJSON && !hasBriefingJSON && hasTaskKey {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	taskExpr := "''"
	if hasTaskKey {
		taskExpr = "task_key"
	}
	reportExpr := "NULL"
	if hasReportJSON {
		reportExpr = "report_json"
	}
	briefingExpr := "NULL"
	if hasBriefingJSON {
		briefingExpr = "briefing_json"
	}

	type legacyMsg struct {
		location     int
		position     int
		messageID    int64
		role         string
		content      string
		taskKey      string
		reportJSON   sql.NullString
		briefingJSON sql.NullString
	}
	rows, err := tx.Query(fmt.Sprintf(`SELECT location, position, message_id, role, content, %s, %s, %s FROM bubao_chat_messages ORDER BY location, position`,
		taskExpr, reportExpr, briefingExpr))
	if err != nil {
		return err
	}
	var items []legacyMsg
	for rows.Next() {
		var item legacyMsg
		if err := rows.Scan(&item.location, &item.position, &item.messageID, &item.role, &item.content, &item.taskKey, &item.reportJSON, &item.briefingJSON); err != nil {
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
		if item.reportJSON.Valid && strings.TrimSpace(item.reportJSON.String) != "" {
			report := &BubaoChatReportRow{}
			if err := json.Unmarshal([]byte(item.reportJSON.String), report); err == nil {
				if err := writeBubaoChatMessageReportTx(tx, bubaoChatLocationScope(item.location), item.position, report); err != nil {
					return err
				}
			} else {
				log.Printf("[bubao] chat state legacy report dropped: %v", err)
			}
		}
		if item.briefingJSON.Valid && strings.TrimSpace(item.briefingJSON.String) != "" {
			briefing := &BubaoProfileBriefing{}
			if err := json.Unmarshal([]byte(item.briefingJSON.String), briefing); err == nil {
				if err := writeBubaoChatMessageBriefingTx(tx, item.location, item.position, briefing); err != nil {
					return err
				}
			} else {
				log.Printf("[bubao] chat state legacy briefing dropped: %v", err)
			}
		}
	}

	if _, err := tx.Exec(`CREATE TABLE bubao_chat_messages_v2 (
		location INTEGER NOT NULL,
		position INTEGER NOT NULL,
		message_id INTEGER NOT NULL,
		role TEXT NOT NULL,
		content TEXT NOT NULL DEFAULT '',
		task_key TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(location, position)
	)`); err != nil {
		return err
	}
	for _, item := range items {
		if _, err := tx.Exec(`INSERT INTO bubao_chat_messages_v2(location, position, message_id, role, content, task_key) VALUES(?,?,?,?,?,?)`,
			item.location, item.position, item.messageID, item.role, item.content, item.taskKey); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DROP TABLE bubao_chat_messages`); err != nil {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE bubao_chat_messages_v2 RENAME TO bubao_chat_messages`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateBubaoChatSessionsTable(db *sql.DB) error {
	hasSpokenJSON, err := sqliteColumnExists(db, "bubao_chat_sessions", "spoken_keys_json")
	if err != nil || !hasSpokenJSON {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type legacySession struct {
		sessionID string
		raw       string
	}
	rows, err := tx.Query(`SELECT session_id, spoken_keys_json FROM bubao_chat_sessions`)
	if err != nil {
		return err
	}
	var items []legacySession
	for rows.Next() {
		var item legacySession
		if err := rows.Scan(&item.sessionID, &item.raw); err != nil {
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
		var keys []string
		if strings.TrimSpace(item.raw) != "" {
			_ = json.Unmarshal([]byte(item.raw), &keys)
		}
		if err := writeBubaoChatSpokenKeysTx(tx, item.sessionID, keys); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE TABLE bubao_chat_sessions_v2 (
		session_id TEXT PRIMARY KEY,
		started_at TEXT NOT NULL DEFAULT '',
		ended_at TEXT NOT NULL DEFAULT '',
		message_count INTEGER NOT NULL DEFAULT 0,
		summary TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO bubao_chat_sessions_v2(session_id, started_at, ended_at, message_count, summary)
		SELECT session_id, started_at, ended_at, message_count, summary FROM bubao_chat_sessions`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DROP TABLE bubao_chat_sessions`); err != nil {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE bubao_chat_sessions_v2 RENAME TO bubao_chat_sessions`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateBubaoChatSessionMessagesTable(db *sql.DB) error {
	hasReportJSON, err := sqliteColumnExists(db, "bubao_chat_session_messages", "report_json")
	if err != nil {
		return err
	}
	hasBriefingJSON, err := sqliteColumnExists(db, "bubao_chat_session_messages", "briefing_json")
	if err != nil {
		return err
	}
	if !hasReportJSON && !hasBriefingJSON {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if hasReportJSON {
		type legacyRow struct {
			sessionID  string
			position   int
			reportJSON sql.NullString
		}
		rows, err := tx.Query(`SELECT session_id, position, report_json FROM bubao_chat_session_messages WHERE report_json IS NOT NULL AND report_json <> ''`)
		if err != nil {
			return err
		}
		var items []legacyRow
		for rows.Next() {
			var item legacyRow
			if err := rows.Scan(&item.sessionID, &item.position, &item.reportJSON); err != nil {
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
			report := &BubaoChatReportRow{}
			if err := json.Unmarshal([]byte(item.reportJSON.String), report); err == nil {
				if err := writeBubaoChatMessageReportTx(tx, bubaoChatSessionScope(item.sessionID), item.position, report); err != nil {
					return err
				}
			}
		}
	}
	if _, err := tx.Exec(`CREATE TABLE bubao_chat_session_messages_v2 (
		session_id TEXT NOT NULL,
		position INTEGER NOT NULL,
		message_id INTEGER NOT NULL,
		role TEXT NOT NULL,
		content TEXT NOT NULL DEFAULT '',
		task_key TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(session_id, position)
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO bubao_chat_session_messages_v2(session_id, position, message_id, role, content, task_key)
		SELECT session_id, position, message_id, role, content, task_key FROM bubao_chat_session_messages`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DROP TABLE bubao_chat_session_messages`); err != nil {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE bubao_chat_session_messages_v2 RENAME TO bubao_chat_session_messages`); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateBubaoChatDigestTableSchema(db *sql.DB) error {
	hasPayloadJSON, err := sqliteColumnExists(db, "bubao_chat_digest", "payload_json")
	if err != nil || !hasPayloadJSON {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type legacyDigest struct {
		sessionID string
		raw       string
	}
	rows, err := tx.Query(`SELECT session_id, payload_json FROM bubao_chat_digest`)
	if err != nil {
		return err
	}
	var items []legacyDigest
	for rows.Next() {
		var item legacyDigest
		if err := rows.Scan(&item.sessionID, &item.raw); err != nil {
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

	if _, err := tx.Exec(`CREATE TABLE bubao_chat_digest_v2 (
		session_id TEXT PRIMARY KEY,
		from_id INTEGER NOT NULL DEFAULT 0,
		to_id INTEGER NOT NULL DEFAULT 0,
		rev INTEGER NOT NULL DEFAULT 0,
		prompt_version TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DROP TABLE bubao_chat_digest`); err != nil {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE bubao_chat_digest_v2 RENAME TO bubao_chat_digest`); err != nil {
		return err
	}
	for _, item := range items {
		if strings.TrimSpace(item.raw) == "" {
			continue
		}
		var digest BubaoChatDigest
		if err := json.Unmarshal([]byte(item.raw), &digest); err != nil {
			log.Printf("[bubao] chat digest legacy payload dropped session=%s: %v", item.sessionID, err)
			continue
		}
		digest.SessionID = item.sessionID
		if err := saveBubaoChatDigestTx(tx, digest); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- Spoken keys ----------

func loadBubaoChatSpokenKeys(db *sql.DB, scope string) ([]string, error) {
	rows, err := db.Query(`SELECT spoken_key FROM bubao_chat_spoken_keys WHERE scope=? ORDER BY position ASC`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

func writeBubaoChatSpokenKeysTx(tx *sql.Tx, scope string, keys []string) error {
	rows, err := tx.Query(`SELECT position, spoken_key FROM bubao_chat_spoken_keys WHERE scope=? ORDER BY position ASC`, scope)
	if err != nil {
		return err
	}
	existing := make(map[int]string)
	maxPos := -1
	for rows.Next() {
		var pos int
		var k string
		if scanErr := rows.Scan(&pos, &k); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		existing[pos] = k
		if pos > maxPos {
			maxPos = pos
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if len(keys) == 0 {
		if len(existing) == 0 {
			return nil
		}
		_, err := tx.Exec(`DELETE FROM bubao_chat_spoken_keys WHERE scope=?`, scope)
		return err
	}

	var upsertStmt *sql.Stmt
	defer func() {
		if upsertStmt != nil {
			_ = upsertStmt.Close()
		}
	}()
	for pos, key := range keys {
		if prev, ok := existing[pos]; ok && prev == key {
			continue
		}
		if upsertStmt == nil {
			upsertStmt, err = tx.Prepare(`INSERT INTO bubao_chat_spoken_keys(scope, position, spoken_key) VALUES(?,?,?)
				ON CONFLICT(scope, position) DO UPDATE SET spoken_key = excluded.spoken_key`)
			if err != nil {
				return err
			}
		}
		if _, err := upsertStmt.Exec(scope, pos, key); err != nil {
			return err
		}
	}
	if maxPos >= len(keys) {
		if _, err := tx.Exec(`DELETE FROM bubao_chat_spoken_keys WHERE scope=? AND position>=?`, scope, len(keys)); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Batched row writer (reuses prepared statements across a tx) ----------

type bubaoChatRowWriter struct {
	tx                   *sql.Tx
	reportUpsertStmt     *sql.Stmt
	reportDelStmt        *sql.Stmt
	reportAttDelStmt     *sql.Stmt
	reportAttInsStmt     *sql.Stmt
	briefingUpsertStmt   *sql.Stmt
	briefingDelStmt      *sql.Stmt
	briefingPathDelStmt  *sql.Stmt
	briefingPathInsStmt  *sql.Stmt
	briefingFieldDelStmt *sql.Stmt
	briefingFieldInsStmt *sql.Stmt
}

func newBubaoChatRowWriter(tx *sql.Tx) *bubaoChatRowWriter {
	return &bubaoChatRowWriter{tx: tx}
}

func (w *bubaoChatRowWriter) close() {
	stmts := []*sql.Stmt{
		w.reportUpsertStmt,
		w.reportDelStmt,
		w.reportAttDelStmt,
		w.reportAttInsStmt,
		w.briefingUpsertStmt,
		w.briefingDelStmt,
		w.briefingPathDelStmt,
		w.briefingPathInsStmt,
		w.briefingFieldDelStmt,
		w.briefingFieldInsStmt,
	}
	for _, s := range stmts {
		if s != nil {
			_ = s.Close()
		}
	}
}

func (w *bubaoChatRowWriter) prepare(slot **sql.Stmt, query string) (*sql.Stmt, error) {
	if *slot != nil {
		return *slot, nil
	}
	stmt, err := w.tx.Prepare(query)
	if err != nil {
		return nil, err
	}
	*slot = stmt
	return stmt, nil
}

func (w *bubaoChatRowWriter) writeReport(scope string, position int, report *BubaoChatReportRow) error {
	if report == nil {
		delStmt, err := w.prepare(&w.reportDelStmt, `DELETE FROM bubao_chat_message_reports WHERE scope=? AND position=?`)
		if err != nil {
			return err
		}
		if _, err := delStmt.Exec(scope, position); err != nil {
			return err
		}
		attDelStmt, err := w.prepare(&w.reportAttDelStmt, `DELETE FROM bubao_chat_message_report_attachments WHERE scope=? AND position=?`)
		if err != nil {
			return err
		}
		if _, err := attDelStmt.Exec(scope, position); err != nil {
			return err
		}
		return nil
	}
	truncInt := 0
	if report.Truncated {
		truncInt = 1
	}
	upsertStmt, err := w.prepare(&w.reportUpsertStmt, `INSERT INTO bubao_chat_message_reports(
		scope, position, reason, project_path, report_key, name, location_text,
		bot_name, text, conclusion, body, attachments_total, attachments_truncated
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(scope, position) DO UPDATE SET
		reason=excluded.reason, project_path=excluded.project_path, report_key=excluded.report_key,
		name=excluded.name, location_text=excluded.location_text, bot_name=excluded.bot_name,
		text=excluded.text, conclusion=excluded.conclusion, body=excluded.body,
		attachments_total=excluded.attachments_total, attachments_truncated=excluded.attachments_truncated
	WHERE bubao_chat_message_reports.reason <> excluded.reason
		OR bubao_chat_message_reports.project_path <> excluded.project_path
		OR bubao_chat_message_reports.report_key <> excluded.report_key
		OR bubao_chat_message_reports.name <> excluded.name
		OR bubao_chat_message_reports.location_text <> excluded.location_text
		OR bubao_chat_message_reports.bot_name <> excluded.bot_name
		OR bubao_chat_message_reports.text <> excluded.text
		OR bubao_chat_message_reports.conclusion <> excluded.conclusion
		OR bubao_chat_message_reports.body <> excluded.body
		OR bubao_chat_message_reports.attachments_total <> excluded.attachments_total
		OR bubao_chat_message_reports.attachments_truncated <> excluded.attachments_truncated`)
	if err != nil {
		return err
	}
	if _, err := upsertStmt.Exec(
		scope, position, report.Reason, report.ProjectPath, report.Key, report.Name, report.Location,
		report.BotName, report.Text, report.Conclusion, report.Body, report.Total, truncInt); err != nil {
		return err
	}
	attDelStmt, err := w.prepare(&w.reportAttDelStmt, `DELETE FROM bubao_chat_message_report_attachments WHERE scope=? AND position=?`)
	if err != nil {
		return err
	}
	if _, err := attDelStmt.Exec(scope, position); err != nil {
		return err
	}
	if len(report.Attachments) > 0 {
		attStmt, err := w.prepare(&w.reportAttInsStmt, `INSERT INTO bubao_chat_message_report_attachments(scope, position, attachment_index, name, path, remote) VALUES(?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for idx, att := range report.Attachments {
			remoteInt := 0
			if att.Remote {
				remoteInt = 1
			}
			if _, err := attStmt.Exec(scope, position, idx, att.Name, att.Path, remoteInt); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *bubaoChatRowWriter) writeBriefing(location, position int, briefing *BubaoProfileBriefing) error {
	if briefing == nil {
		delStmt, err := w.prepare(&w.briefingDelStmt, `DELETE FROM bubao_chat_message_briefings WHERE location=? AND position=?`)
		if err != nil {
			return err
		}
		if _, err := delStmt.Exec(location, position); err != nil {
			return err
		}
		pathDelStmt, err := w.prepare(&w.briefingPathDelStmt, `DELETE FROM bubao_chat_message_briefing_picked_paths WHERE location=? AND position=?`)
		if err != nil {
			return err
		}
		if _, err := pathDelStmt.Exec(location, position); err != nil {
			return err
		}
		fieldDelStmt, err := w.prepare(&w.briefingFieldDelStmt, `DELETE FROM bubao_chat_message_briefing_fields WHERE location=? AND position=?`)
		if err != nil {
			return err
		}
		if _, err := fieldDelStmt.Exec(location, position); err != nil {
			return err
		}
		return nil
	}
	freeTextInt, legacyInt, skippedInt := 0, 0, 0
	if briefing.FreeTextUsed {
		freeTextInt = 1
	}
	if briefing.PickedLegacy {
		legacyInt = 1
	}
	if briefing.Skipped {
		skippedInt = 1
	}
	day := strings.TrimSpace(briefing.Day)
	if day == "" {
		day = bubaoProfileKeyDay(briefing.Key)
	}
	upsertStmt, err := w.prepare(&w.briefingUpsertStmt, `INSERT INTO bubao_chat_message_briefings(
		location, position, briefing_key, day, picked, free_text_used, picked_legacy, skipped
	) VALUES(?,?,?,?,?,?,?,?)
	ON CONFLICT(location, position) DO UPDATE SET
		briefing_key=excluded.briefing_key, day=excluded.day, picked=excluded.picked,
		free_text_used=excluded.free_text_used, picked_legacy=excluded.picked_legacy,
		skipped=excluded.skipped
	WHERE bubao_chat_message_briefings.briefing_key <> excluded.briefing_key
		OR bubao_chat_message_briefings.day <> excluded.day
		OR bubao_chat_message_briefings.picked <> excluded.picked
		OR bubao_chat_message_briefings.free_text_used <> excluded.free_text_used
		OR bubao_chat_message_briefings.picked_legacy <> excluded.picked_legacy
		OR bubao_chat_message_briefings.skipped <> excluded.skipped`)
	if err != nil {
		return err
	}
	if _, err := upsertStmt.Exec(location, position, briefing.Key, day, briefing.Picked, freeTextInt, legacyInt, skippedInt); err != nil {
		return err
	}
	pathDelStmt, err := w.prepare(&w.briefingPathDelStmt, `DELETE FROM bubao_chat_message_briefing_picked_paths WHERE location=? AND position=?`)
	if err != nil {
		return err
	}
	if _, err := pathDelStmt.Exec(location, position); err != nil {
		return err
	}
	if len(briefing.PickedPaths) > 0 {
		pathStmt, err := w.prepare(&w.briefingPathInsStmt, `INSERT INTO bubao_chat_message_briefing_picked_paths(location, position, path_index, path) VALUES(?,?,?,?)`)
		if err != nil {
			return err
		}
		for idx, path := range briefing.PickedPaths {
			if _, err := pathStmt.Exec(location, position, idx, path); err != nil {
				return err
			}
		}
	}
	raw, err := json.Marshal(briefing)
	if err != nil {
		return fmt.Errorf("encode bubao chat briefing: %w", err)
	}
	var generic map[string]interface{}
	if err := json.Unmarshal(raw, &generic); err != nil {
		return fmt.Errorf("normalize bubao chat briefing: %w", err)
	}
	fields, err := flattenSQLiteValueFields(generic)
	if err != nil {
		return err
	}
	fieldDelStmt, err := w.prepare(&w.briefingFieldDelStmt, `DELETE FROM bubao_chat_message_briefing_fields WHERE location=? AND position=?`)
	if err != nil {
		return err
	}
	if _, err := fieldDelStmt.Exec(location, position); err != nil {
		return err
	}
	if len(fields) > 0 {
		fieldStmt, err := w.prepare(&w.briefingFieldInsStmt, `INSERT INTO bubao_chat_message_briefing_fields(location, position, field_path, value_type, value_text, value_number, value_bool)
			VALUES(?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		for _, f := range fields {
			boolInt := 0
			if f.Bool {
				boolInt = 1
			}
			if _, err := fieldStmt.Exec(location, position, f.Path, f.Kind, f.Text, f.Number, boolInt); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------- Message reports ----------

func writeBubaoChatMessageReportTx(tx *sql.Tx, scope string, position int, report *BubaoChatReportRow) error {
	w := newBubaoChatRowWriter(tx)
	defer w.close()
	return w.writeReport(scope, position, report)
}

func loadBubaoChatMessageReports(db *sql.DB, scope string, minPos, maxPos int) (map[int]*BubaoChatReportRow, error) {
	rows, err := db.Query(`SELECT position, reason, project_path, report_key, name, location_text,
		bot_name, text, conclusion, body, attachments_total, attachments_truncated
		FROM bubao_chat_message_reports WHERE scope=? AND position>=? AND position<=?`, scope, minPos, maxPos)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]*BubaoChatReportRow{}
	for rows.Next() {
		var pos, truncInt int
		r := &BubaoChatReportRow{}
		if err := rows.Scan(&pos, &r.Reason, &r.ProjectPath, &r.Key, &r.Name, &r.Location,
			&r.BotName, &r.Text, &r.Conclusion, &r.Body, &r.Total, &truncInt); err != nil {
			return nil, err
		}
		r.Truncated = truncInt != 0
		out[pos] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	aRows, err := db.Query(`SELECT position, name, path, remote
		FROM bubao_chat_message_report_attachments
		WHERE scope=? AND position>=? AND position<=?
		ORDER BY position ASC, attachment_index ASC`, scope, minPos, maxPos)
	if err != nil {
		return nil, err
	}
	defer aRows.Close()
	for aRows.Next() {
		var pos, remoteInt int
		var att BubaoAttachmentRow
		if err := aRows.Scan(&pos, &att.Name, &att.Path, &remoteInt); err != nil {
			return nil, err
		}
		att.Remote = remoteInt != 0
		if r := out[pos]; r != nil {
			r.Attachments = append(r.Attachments, att)
		}
	}
	return out, aRows.Err()
}

// ---------- Message briefings ----------

func writeBubaoChatMessageBriefingTx(tx *sql.Tx, location, position int, briefing *BubaoProfileBriefing) error {
	w := newBubaoChatRowWriter(tx)
	defer w.close()
	return w.writeBriefing(location, position, briefing)
}

func loadBubaoChatMessageBriefings(db *sql.DB, location, minPos, maxPos int) (map[int]*BubaoProfileBriefing, error) {
	rows, err := db.Query(`SELECT position, field_path, value_type, value_text, value_number, value_bool
		FROM bubao_chat_message_briefing_fields
		WHERE location=? AND position>=? AND position<=?
		ORDER BY position ASC, field_path ASC`, location, minPos, maxPos)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]*BubaoProfileBriefing{}
	flushPos := func(pos int, fields []sqliteValueField) {
		if len(fields) == 0 {
			return
		}
		m, err := unflattenSQLiteValueFields(fields)
		if err != nil {
			log.Printf("[bubao] chat state unreadable briefing dropped: %v", err)
			return
		}
		raw, err := json.Marshal(m)
		if err != nil {
			log.Printf("[bubao] chat state unreadable briefing dropped: %v", err)
			return
		}
		b := &BubaoProfileBriefing{}
		if err := json.Unmarshal(raw, b); err != nil {
			log.Printf("[bubao] chat state unreadable briefing dropped: %v", err)
			return
		}
		out[pos] = b
	}
	var currentPos int
	var currentFields []sqliteValueField
	for rows.Next() {
		var pos, boolInt int
		var f sqliteValueField
		if err := rows.Scan(&pos, &f.Path, &f.Kind, &f.Text, &f.Number, &boolInt); err != nil {
			return nil, err
		}
		if len(currentFields) > 0 && pos != currentPos {
			flushPos(currentPos, currentFields)
			currentFields = currentFields[:0]
		}
		currentPos = pos
		f.Bool = boolInt != 0
		currentFields = append(currentFields, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	flushPos(currentPos, currentFields)
	return out, nil
}
