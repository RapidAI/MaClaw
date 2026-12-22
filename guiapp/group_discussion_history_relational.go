package guiapp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/a2a"
)

const groupDiscussionRelationalExtraSchema = `
CREATE TABLE IF NOT EXISTS group_discussion_participants (
    discussion_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    participant_id TEXT NOT NULL,
    PRIMARY KEY (discussion_id, position)
);
CREATE INDEX IF NOT EXISTS idx_group_discussion_participants_pid ON group_discussion_participants(participant_id);
CREATE TABLE IF NOT EXISTS group_discussion_detail_meta (
    discussion_id TEXT PRIMARY KEY,
    has_session INTEGER NOT NULL DEFAULT 0,
    has_decision INTEGER NOT NULL DEFAULT 0,
    last_synced_at TEXT NOT NULL DEFAULT '',
    sync_state TEXT NOT NULL DEFAULT 'synced',
    last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS group_discussion_messages (
    discussion_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    position INTEGER NOT NULL,
    message_id TEXT NOT NULL DEFAULT '',
    sender_id TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (discussion_id, scope, position)
);
CREATE TABLE IF NOT EXISTS group_discussion_message_fields (
    discussion_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    message_position INTEGER NOT NULL,
    field_path TEXT NOT NULL,
    value_type TEXT NOT NULL,
    value_text TEXT,
    value_number REAL,
    value_bool INTEGER,
    PRIMARY KEY (discussion_id, scope, message_position, field_path)
);
CREATE TABLE IF NOT EXISTS group_discussion_detail_fields (
    discussion_id TEXT NOT NULL,
    section TEXT NOT NULL,
    field_path TEXT NOT NULL,
    value_type TEXT NOT NULL,
    value_text TEXT,
    value_number REAL,
    value_bool INTEGER,
    PRIMARY KEY (discussion_id, section, field_path)
);
DROP INDEX IF EXISTS idx_group_discussion_messages_lookup;
DROP INDEX IF EXISTS idx_group_discussion_message_fields_lookup;
DROP INDEX IF EXISTS idx_group_discussion_detail_fields_lookup;
`

func sqliteColumnExists(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func parseOptionalTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts
	}
	return time.Time{}
}

func migrateLegacyGroupDiscussionBlobs(db *sql.DB) error {
	// 1. Backfill relational summary columns & participants from legacy summary_json
	//    and rebuild group_discussion_summaries without JSON blob columns.
	hasSummaryJSON, err := sqliteColumnExists(db, "group_discussion_summaries", "summary_json")
	if err != nil {
		return err
	}
	hasParticipantsJSON, err := sqliteColumnExists(db, "group_discussion_summaries", "participant_ids_json")
	if err != nil {
		return err
	}
	if hasSummaryJSON || hasParticipantsJSON {
		if err := migrateLegacyGroupDiscussionSummariesTable(db, hasSummaryJSON, hasParticipantsJSON); err != nil {
			return err
		}
	}

	// 2. Migrate legacy group_discussion_details(detail_json) into normalized
	//    group_discussion_detail_meta / group_discussion_messages / group_discussion_detail_fields
	//    and drop the legacy blob table.
	hasLegacyDetails, err := sqliteTableExists(db, "group_discussion_details")
	if err != nil {
		return err
	}
	if hasLegacyDetails {
		if err := migrateLegacyGroupDiscussionDetailsTable(db); err != nil {
			return err
		}
	}
	return nil
}

func migrateLegacyGroupDiscussionSummariesTable(db *sql.DB, hasSummaryJSON, hasParticipantsJSON bool) error {
	selectCols := `discussion_id, role, local_relation, readonly, status, topic, question, result_summary,
		message_count, answer_count, expected_answer_count, ready_to_summarize, readiness_reason,
		created_at, updated_at, hub_updated_at, last_synced_at, local_visibility, hidden_at,
		sync_state, last_error, attachment_local_root`
	if hasSummaryJSON {
		selectCols += `, COALESCE(summary_json, '')`
	} else {
		selectCols += `, ''`
	}
	if hasParticipantsJSON {
		selectCols += `, COALESCE(participant_ids_json, '[]')`
	} else {
		selectCols += `, '[]'`
	}

	type legacyRow struct {
		summary             a2a.HubDiscussionSummary
		hubUpdatedAt        string
		lastSyncedAt        string
		localVisibility     string
		hiddenAt            string
		syncState           string
		lastError           string
		attachmentLocalRoot string
	}
	var migrated []legacyRow
	rows, err := db.Query(`SELECT ` + selectCols + ` FROM group_discussion_summaries`)
	if err != nil {
		return fmt.Errorf("group discussion history store: read legacy summaries: %w", err)
	}
	for rows.Next() {
		var r legacyRow
		var readonlyInt, readyInt int
		var createdAtStr, updatedAtStr, summaryJSON, participantsJSON string
		if err := rows.Scan(
			&r.summary.ID, &r.summary.Role, &r.summary.LocalRelation, &readonlyInt,
			&r.summary.Status, &r.summary.Topic, &r.summary.Question, &r.summary.ResultSummary,
			&r.summary.MessageCount, &r.summary.AnswerCount, &r.summary.ExpectedAnswerCount,
			&readyInt, &r.summary.ReadinessReason, &createdAtStr, &updatedAtStr,
			&r.hubUpdatedAt, &r.lastSyncedAt, &r.localVisibility, &r.hiddenAt,
			&r.syncState, &r.lastError, &r.attachmentLocalRoot,
			&summaryJSON, &participantsJSON,
		); err != nil {
			_ = rows.Close()
			return err
		}
		r.summary.Readonly = readonlyInt != 0
		r.summary.ReadyToSummarize = readyInt != 0
		r.summary.CreatedAt = parseOptionalTime(createdAtStr)
		r.summary.UpdatedAt = parseOptionalTime(updatedAtStr)
		if strings.TrimSpace(participantsJSON) != "" && participantsJSON != "[]" {
			_ = json.Unmarshal([]byte(participantsJSON), &r.summary.ParticipantIDs)
		}
		if strings.TrimSpace(summaryJSON) != "" && summaryJSON != "{}" {
			var decoded a2a.HubDiscussionSummary
			if json.Unmarshal([]byte(summaryJSON), &decoded) == nil {
				if r.summary.Role == "" {
					r.summary.Role = decoded.Role
				}
				if r.summary.LocalRelation == "" {
					r.summary.LocalRelation = decoded.LocalRelation
				}
				if r.summary.Status == "" {
					r.summary.Status = decoded.Status
				}
				if r.summary.Topic == "" {
					r.summary.Topic = decoded.Topic
				}
				if r.summary.Question == "" {
					r.summary.Question = decoded.Question
				}
				if r.summary.ResultSummary == "" {
					r.summary.ResultSummary = decoded.ResultSummary
				}
				if len(r.summary.ParticipantIDs) == 0 && len(decoded.ParticipantIDs) > 0 {
					r.summary.ParticipantIDs = decoded.ParticipantIDs
				}
				if r.summary.MessageCount == 0 {
					r.summary.MessageCount = decoded.MessageCount
				}
				if r.summary.AnswerCount == 0 {
					r.summary.AnswerCount = decoded.AnswerCount
				}
				if r.summary.ExpectedAnswerCount == 0 {
					r.summary.ExpectedAnswerCount = decoded.ExpectedAnswerCount
				}
				if !r.summary.ReadyToSummarize {
					r.summary.ReadyToSummarize = decoded.ReadyToSummarize
				}
				if r.summary.ReadinessReason == "" {
					r.summary.ReadinessReason = decoded.ReadinessReason
				}
				if r.summary.CreatedAt.IsZero() {
					r.summary.CreatedAt = decoded.CreatedAt
				}
				if r.summary.UpdatedAt.IsZero() {
					r.summary.UpdatedAt = decoded.UpdatedAt
				}
			}
		}
		r.summary = normalizeHistorySummaryForCache(r.summary)
		migrated = append(migrated, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DROP TABLE group_discussion_summaries`); err != nil {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE group_discussion_summaries (
		discussion_id TEXT PRIMARY KEY,
		role TEXT NOT NULL DEFAULT '',
		local_relation TEXT NOT NULL DEFAULT '',
		readonly INTEGER NOT NULL DEFAULT 1,
		status TEXT NOT NULL DEFAULT '',
		topic TEXT NOT NULL DEFAULT '',
		question TEXT NOT NULL DEFAULT '',
		result_summary TEXT NOT NULL DEFAULT '',
		message_count INTEGER NOT NULL DEFAULT 0,
		answer_count INTEGER NOT NULL DEFAULT 0,
		expected_answer_count INTEGER NOT NULL DEFAULT 0,
		ready_to_summarize INTEGER NOT NULL DEFAULT 0,
		readiness_reason TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT '',
		hub_updated_at TEXT NOT NULL DEFAULT '',
		last_synced_at TEXT NOT NULL DEFAULT '',
		local_visibility TEXT NOT NULL DEFAULT 'visible',
		hidden_at TEXT NOT NULL DEFAULT '',
		sync_state TEXT NOT NULL DEFAULT 'synced',
		last_error TEXT NOT NULL DEFAULT '',
		attachment_local_root TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		return err
	}
	for _, r := range migrated {
		if strings.TrimSpace(r.summary.ID) == "" {
			continue
		}
		vis := r.localVisibility
		if vis == "" {
			vis = "visible"
		}
		syncState := r.syncState
		if syncState == "" {
			syncState = "synced"
		}
		if _, err := tx.Exec(`INSERT INTO group_discussion_summaries (
			discussion_id, role, local_relation, readonly, status, topic, question, result_summary,
			message_count, answer_count, expected_answer_count, ready_to_summarize, readiness_reason,
			created_at, updated_at, hub_updated_at, last_synced_at, local_visibility, hidden_at,
			sync_state, last_error, attachment_local_root
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.summary.ID, r.summary.Role, r.summary.LocalRelation, boolToInt(r.summary.Readonly),
			r.summary.Status, r.summary.Topic, r.summary.Question, r.summary.ResultSummary,
			r.summary.MessageCount, r.summary.AnswerCount, r.summary.ExpectedAnswerCount,
			boolToInt(r.summary.ReadyToSummarize), r.summary.ReadinessReason,
			formatOptionalTime(r.summary.CreatedAt), formatOptionalTime(r.summary.UpdatedAt),
			r.hubUpdatedAt, r.lastSyncedAt, vis, r.hiddenAt, syncState, r.lastError, r.attachmentLocalRoot,
		); err != nil {
			return err
		}
		if err := replaceGroupDiscussionParticipantsTx(context.Background(), tx, r.summary.ID, r.summary.ParticipantIDs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func migrateLegacyGroupDiscussionDetailsTable(db *sql.DB) error {
	type legacyDetailRow struct {
		discussionID string
		detailJSON   string
		lastSyncedAt string
		syncState    string
		lastError    string
	}
	var legacy []legacyDetailRow
	rows, err := db.Query(`SELECT discussion_id, detail_json, last_synced_at, sync_state, last_error FROM group_discussion_details`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r legacyDetailRow
		if scanErr := rows.Scan(&r.discussionID, &r.detailJSON, &r.lastSyncedAt, &r.syncState, &r.lastError); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		legacy = append(legacy, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, r := range legacy {
		var detail a2a.HubDiscussionDetail
		if json.Unmarshal([]byte(r.detailJSON), &detail) != nil {
			continue
		}
		if err := writeGroupDiscussionDetailTx(context.Background(), tx, r.discussionID, detail, r.lastSyncedAt, r.syncState, r.lastError); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DROP TABLE IF EXISTS group_discussion_details`); err != nil {
		return err
	}
	return tx.Commit()
}

type groupDiscussionParticipantWriter struct {
	tx      *sql.Tx
	delStmt *sql.Stmt
	insStmt *sql.Stmt
}

func (w *groupDiscussionParticipantWriter) close() {
	if w.delStmt != nil {
		_ = w.delStmt.Close()
		w.delStmt = nil
	}
	if w.insStmt != nil {
		_ = w.insStmt.Close()
		w.insStmt = nil
	}
}

func (w *groupDiscussionParticipantWriter) replace(ctx context.Context, discussionID string, participants []string) error {
	if w.delStmt == nil {
		stmt, err := w.tx.PrepareContext(ctx, `DELETE FROM group_discussion_participants WHERE discussion_id = ?`)
		if err != nil {
			return err
		}
		w.delStmt = stmt
	}
	if _, err := w.delStmt.ExecContext(ctx, discussionID); err != nil {
		return err
	}
	if len(participants) == 0 {
		return nil
	}
	if w.insStmt == nil {
		stmt, err := w.tx.PrepareContext(ctx, `INSERT INTO group_discussion_participants (discussion_id, position, participant_id) VALUES (?, ?, ?)`)
		if err != nil {
			return err
		}
		w.insStmt = stmt
	}
	for pos, pid := range participants {
		if _, err := w.insStmt.ExecContext(ctx, discussionID, pos, pid); err != nil {
			return err
		}
	}
	return nil
}

func replaceGroupDiscussionParticipantsTx(ctx context.Context, tx *sql.Tx, discussionID string, participants []string) error {
	w := groupDiscussionParticipantWriter{tx: tx}
	defer w.close()
	return w.replace(ctx, discussionID, participants)
}

func loadGroupDiscussionParticipantsMap(ctx context.Context, db *sql.DB, ids []string) (map[string][]string, error) {
	result := make(map[string][]string, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	const chunkSize = 300
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk))
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := db.QueryContext(ctx, `SELECT discussion_id, participant_id FROM group_discussion_participants
			WHERE discussion_id IN (`+placeholders+`) ORDER BY discussion_id ASC, position ASC`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var discID, pid string
			if err := rows.Scan(&discID, &pid); err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[discID] = append(result[discID], pid)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func queryGroupDiscussionSummariesRelational(ctx context.Context, db *sql.DB, where, orderLimit string, args ...any) ([]a2a.HubDiscussionSummary, error) {
	query := `SELECT discussion_id, role, local_relation, readonly, status, topic, question, result_summary,
		message_count, answer_count, expected_answer_count, ready_to_summarize, readiness_reason,
		created_at, updated_at
		FROM group_discussion_summaries` + where + orderLimit
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []a2a.HubDiscussionSummary{}
	ids := []string{}
	for rows.Next() {
		var s a2a.HubDiscussionSummary
		var readonlyInt, readyInt int
		var createdAtStr, updatedAtStr string
		if err := rows.Scan(
			&s.ID, &s.Role, &s.LocalRelation, &readonlyInt,
			&s.Status, &s.Topic, &s.Question, &s.ResultSummary,
			&s.MessageCount, &s.AnswerCount, &s.ExpectedAnswerCount,
			&readyInt, &s.ReadinessReason, &createdAtStr, &updatedAtStr,
		); err != nil {
			return nil, err
		}
		s.Readonly = readonlyInt != 0
		s.ReadyToSummarize = readyInt != 0
		s.CreatedAt = parseOptionalTime(createdAtStr)
		s.UpdatedAt = parseOptionalTime(updatedAtStr)
		if strings.TrimSpace(s.ID) == "" {
			continue
		}
		ids = append(ids, s.ID)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	participantsByID, err := loadGroupDiscussionParticipantsMap(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if pids := participantsByID[out[i].ID]; len(pids) > 0 {
			out[i].ParticipantIDs = pids
		}
		out[i] = normalizeHistorySummaryForCache(out[i])
	}
	return out, nil
}

type groupDiscussionDetailWriter struct {
	tx              *sql.Tx
	msgStmt         *sql.Stmt
	msgFieldStmt    *sql.Stmt
	detailFieldStmt *sql.Stmt
}

func (w *groupDiscussionDetailWriter) close() {
	if w.msgStmt != nil {
		_ = w.msgStmt.Close()
		w.msgStmt = nil
	}
	if w.msgFieldStmt != nil {
		_ = w.msgFieldStmt.Close()
		w.msgFieldStmt = nil
	}
	if w.detailFieldStmt != nil {
		_ = w.detailFieldStmt.Close()
		w.detailFieldStmt = nil
	}
}

func (w *groupDiscussionDetailWriter) insertSectionFields(ctx context.Context, discussionID, section string, value interface{}) error {
	if value == nil {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var normalized interface{}
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return err
	}
	fields, err := flattenSQLiteValueFields(map[string]interface{}{"v": normalized})
	if err != nil {
		return err
	}
	if len(fields) == 0 {
		return nil
	}
	if w.detailFieldStmt == nil {
		stmt, err := w.tx.PrepareContext(ctx, `INSERT INTO group_discussion_detail_fields (discussion_id, section, field_path, value_type, value_text, value_number, value_bool)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		w.detailFieldStmt = stmt
	}
	for _, f := range fields {
		if f.Path == "" {
			continue
		}
		var textArg, numArg, boolArg any
		switch f.Kind {
		case "s":
			textArg = f.Text
		case "n":
			numArg = f.Number
		case "b":
			if f.Bool {
				boolArg = 1
			} else {
				boolArg = 0
			}
		}
		if _, err := w.detailFieldStmt.ExecContext(ctx, discussionID, section, f.Path, f.Kind, textArg, numArg, boolArg); err != nil {
			return err
		}
	}
	return nil
}

func (w *groupDiscussionDetailWriter) insertMessages(ctx context.Context, discussionID, scope string, messages []a2a.Message) error {
	if len(messages) == 0 {
		return nil
	}
	if w.msgStmt == nil {
		stmt, err := w.tx.PrepareContext(ctx, `INSERT INTO group_discussion_messages (discussion_id, scope, position, message_id, sender_id, kind, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		w.msgStmt = stmt
	}
	if w.msgFieldStmt == nil {
		stmt, err := w.tx.PrepareContext(ctx, `INSERT INTO group_discussion_message_fields (discussion_id, scope, message_position, field_path, value_type, value_text, value_number, value_bool)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		w.msgFieldStmt = stmt
	}
	for pos, msg := range messages {
		if _, err := w.msgStmt.ExecContext(ctx, discussionID, scope, pos, msg.ID, msg.FromID, string(msg.Kind), msg.Content, formatOptionalTime(msg.CreatedAt)); err != nil {
			return err
		}
		raw, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		var obj map[string]interface{}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return err
		}
		fields, err := flattenSQLiteValueFields(obj)
		if err != nil {
			return err
		}
		for _, f := range fields {
			if f.Path == "" {
				continue
			}
			var textArg, numArg, boolArg any
			switch f.Kind {
			case "s":
				textArg = f.Text
			case "n":
				numArg = f.Number
			case "b":
				if f.Bool {
					boolArg = 1
				} else {
					boolArg = 0
				}
			}
			if _, err := w.msgFieldStmt.ExecContext(ctx, discussionID, scope, pos, f.Path, f.Kind, textArg, numArg, boolArg); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeGroupDiscussionDetailTx(ctx context.Context, tx *sql.Tx, discussionID string, detail a2a.HubDiscussionDetail, syncedAt, syncState, lastError string) error {
	if syncState == "" {
		syncState = "synced"
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_discussion_messages WHERE discussion_id = ?`, discussionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_discussion_message_fields WHERE discussion_id = ?`, discussionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_discussion_detail_fields WHERE discussion_id = ?`, discussionID); err != nil {
		return err
	}

	w := groupDiscussionDetailWriter{tx: tx}
	defer w.close()

	if err := w.insertMessages(ctx, discussionID, "detail", detail.Messages); err != nil {
		return err
	}
	hasSession := 0
	if detail.Session != nil {
		hasSession = 1
		if err := w.insertMessages(ctx, discussionID, "session", detail.Session.Messages); err != nil {
			return err
		}
		sessionCopy := *detail.Session
		sessionCopy.Messages = nil
		if err := w.insertSectionFields(ctx, discussionID, "session", sessionCopy); err != nil {
			return err
		}
	}
	if len(detail.Proposals) > 0 {
		if err := w.insertSectionFields(ctx, discussionID, "proposals", detail.Proposals); err != nil {
			return err
		}
	}
	if len(detail.Reviews) > 0 {
		if err := w.insertSectionFields(ctx, discussionID, "reviews", detail.Reviews); err != nil {
			return err
		}
	}
	if len(detail.ReviewSummaries) > 0 {
		if err := w.insertSectionFields(ctx, discussionID, "review_summaries", detail.ReviewSummaries); err != nil {
			return err
		}
	}
	hasDecision := 0
	if detail.Decision != nil {
		hasDecision = 1
		if err := w.insertSectionFields(ctx, discussionID, "decision", detail.Decision); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO group_discussion_detail_meta (discussion_id, has_session, has_decision, last_synced_at, sync_state, last_error)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(discussion_id) DO UPDATE SET
			has_session = excluded.has_session,
			has_decision = excluded.has_decision,
			last_synced_at = excluded.last_synced_at,
			sync_state = excluded.sync_state,
			last_error = excluded.last_error`,
		discussionID, hasSession, hasDecision, syncedAt, syncState, lastError); err != nil {
		return err
	}
	return nil
}

func loadGroupDiscussionMessagesRelational(ctx context.Context, db *sql.DB, discussionID, scope string, limit, offset int) ([]a2a.Message, error) {
	query := `SELECT position FROM group_discussion_messages WHERE discussion_id = ? AND scope = ? ORDER BY position ASC`
	args := []any{discussionID, scope}
	if limit > 0 {
		if offset < 0 {
			offset = 0
		}
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	posRows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var positions []int
	for posRows.Next() {
		var pos int
		if err := posRows.Scan(&pos); err != nil {
			_ = posRows.Close()
			return nil, err
		}
		positions = append(positions, pos)
	}
	_ = posRows.Close()
	if err := posRows.Err(); err != nil {
		return nil, err
	}
	if len(positions) == 0 {
		return nil, nil
	}

	minPos, maxPos := positions[0], positions[len(positions)-1]
	indexByPos := make(map[int]int, len(positions))
	for i, pos := range positions {
		indexByPos[pos] = i
	}
	out := make([]a2a.Message, len(positions))
	fieldRows, err := db.QueryContext(ctx, `SELECT message_position, field_path, value_type, value_text, value_number, value_bool
		FROM group_discussion_message_fields
		WHERE discussion_id = ? AND scope = ? AND message_position >= ? AND message_position <= ?
		ORDER BY message_position ASC, field_path ASC`, discussionID, scope, minPos, maxPos)
	if err != nil {
		return nil, err
	}
	defer fieldRows.Close()
	flushPos := func(pos int, fields []sqliteValueField) error {
		if len(fields) == 0 {
			return nil
		}
		idx, ok := indexByPos[pos]
		if !ok {
			return nil
		}
		obj, err := unflattenSQLiteValueFields(fields)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		var msg a2a.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			return err
		}
		out[idx] = msg
		return nil
	}
	var currentPos int
	var currentFields []sqliteValueField
	for fieldRows.Next() {
		var pos int
		var f sqliteValueField
		var textVal sql.NullString
		var numVal sql.NullFloat64
		var boolVal sql.NullInt64
		if err := fieldRows.Scan(&pos, &f.Path, &f.Kind, &textVal, &numVal, &boolVal); err != nil {
			return nil, err
		}
		if len(currentFields) > 0 && pos != currentPos {
			if err := flushPos(currentPos, currentFields); err != nil {
				return nil, err
			}
			currentFields = currentFields[:0]
		}
		currentPos = pos
		if textVal.Valid {
			f.Text = textVal.String
		}
		if numVal.Valid {
			f.Number = numVal.Float64
		}
		if boolVal.Valid {
			f.Bool = boolVal.Int64 != 0
		}
		currentFields = append(currentFields, f)
	}
	if err := fieldRows.Err(); err != nil {
		return nil, err
	}
	if err := flushPos(currentPos, currentFields); err != nil {
		return nil, err
	}
	return out, nil
}

func decodeGroupDiscussionDetailSection(fields []sqliteValueField, dst interface{}) (bool, error) {
	if len(fields) == 0 {
		return false, nil
	}
	root, err := unflattenSQLiteValueFields(fields)
	if err != nil {
		return false, err
	}
	val, ok := root["v"]
	if !ok {
		return false, nil
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, err
	}
	return true, nil
}

func loadGroupDiscussionDetailSections(ctx context.Context, db *sql.DB, discussionID string) (map[string][]sqliteValueField, error) {
	rows, err := db.QueryContext(ctx, `SELECT section, field_path, value_type, value_text, value_number, value_bool
		FROM group_discussion_detail_fields
		WHERE discussion_id = ?
		ORDER BY section ASC, field_path ASC`, discussionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sections := make(map[string][]sqliteValueField)
	for rows.Next() {
		var section string
		var f sqliteValueField
		var textVal sql.NullString
		var numVal sql.NullFloat64
		var boolVal sql.NullInt64
		if err := rows.Scan(&section, &f.Path, &f.Kind, &textVal, &numVal, &boolVal); err != nil {
			return nil, err
		}
		if textVal.Valid {
			f.Text = textVal.String
		}
		if numVal.Valid {
			f.Number = numVal.Float64
		}
		if boolVal.Valid {
			f.Bool = boolVal.Int64 != 0
		}
		sections[section] = append(sections[section], f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sections, nil
}

// CachedDetailMessagesPage loads a paginated slice of messages for one
// discussion directly from SQLite without loading the rest of the discussion.
func (s *GroupDiscussionHistoryStore) CachedDetailMessagesPage(ctx context.Context, discussionID string, limit, offset int) ([]a2a.Message, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	discussionID = strings.TrimSpace(discussionID)
	if discussionID == "" {
		return nil, nil
	}
	return loadGroupDiscussionMessagesRelational(ctx, s.db, discussionID, "detail", limit, offset)
}
