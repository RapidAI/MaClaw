package guiapp

import (
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// 布宝工作台的聊天存档（bubao_chat_state.db）。
//
// 聊天气泡原本只活在模块级 store（bubaoChat.ts）里，盖子卸载不丢、但
// 程序重启就没了。这里落到数据目录并按关系表结构化存储：
//   - bubao_chat_meta                          标量元数据（cleared / last_seq）
//   - bubao_chat_spoken_keys                   去重键明细表（按 scope 分区）
//   - bubao_chat_messages                      热窗口与归档消息主表
//   - bubao_chat_message_reports / attachments 汇报卡片关系子表
//   - bubao_chat_message_briefings / picked_paths / fields 画像建议卡关系子表（briefing_key / day 建索引）
//   - bubao_chat_sessions / session_messages   历史场次快照表
//   - bubao_chat_digest / digest_items         逐轮长对话摘要关系表

const bubaoChatHotLocation = 0
const bubaoChatArchiveLocation = 1

const bubaoChatStateSQLiteSchema = `
CREATE TABLE IF NOT EXISTS bubao_chat_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bubao_chat_spoken_keys (
    scope TEXT NOT NULL,
    position INTEGER NOT NULL,
    spoken_key TEXT NOT NULL,
    PRIMARY KEY(scope, position)
);
CREATE TABLE IF NOT EXISTS bubao_chat_messages (
    location INTEGER NOT NULL,
    position INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    task_key TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(location, position)
);
CREATE TABLE IF NOT EXISTS bubao_chat_message_reports (
    scope TEXT NOT NULL,
    position INTEGER NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    project_path TEXT NOT NULL DEFAULT '',
    report_key TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '',
    location_text TEXT NOT NULL DEFAULT '',
    bot_name TEXT NOT NULL DEFAULT '',
    text TEXT NOT NULL DEFAULT '',
    conclusion TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    attachments_total INTEGER NOT NULL DEFAULT 0,
    attachments_truncated INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(scope, position)
);
CREATE TABLE IF NOT EXISTS bubao_chat_message_report_attachments (
    scope TEXT NOT NULL,
    position INTEGER NOT NULL,
    attachment_index INTEGER NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL DEFAULT '',
    remote INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(scope, position, attachment_index)
);
CREATE TABLE IF NOT EXISTS bubao_chat_message_briefings (
    location INTEGER NOT NULL,
    position INTEGER NOT NULL,
    briefing_key TEXT NOT NULL DEFAULT '',
    day TEXT NOT NULL DEFAULT '',
    picked TEXT NOT NULL DEFAULT '',
    free_text_used INTEGER NOT NULL DEFAULT 0,
    picked_legacy INTEGER NOT NULL DEFAULT 0,
    skipped INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(location, position)
);
CREATE INDEX IF NOT EXISTS idx_bubao_chat_briefings_key ON bubao_chat_message_briefings(briefing_key);
CREATE INDEX IF NOT EXISTS idx_bubao_chat_briefings_day ON bubao_chat_message_briefings(day);
CREATE TABLE IF NOT EXISTS bubao_chat_message_briefing_picked_paths (
    location INTEGER NOT NULL,
    position INTEGER NOT NULL,
    path_index INTEGER NOT NULL,
    path TEXT NOT NULL,
    PRIMARY KEY(location, position, path_index)
);
CREATE TABLE IF NOT EXISTS bubao_chat_message_briefing_fields (
    location INTEGER NOT NULL,
    position INTEGER NOT NULL,
    field_path TEXT NOT NULL,
    value_type TEXT NOT NULL,
    value_text TEXT NOT NULL DEFAULT '',
    value_number REAL NOT NULL DEFAULT 0,
    value_bool INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(location, position, field_path)
);
CREATE TABLE IF NOT EXISTS bubao_chat_sessions (
    session_id TEXT PRIMARY KEY,
    started_at TEXT NOT NULL DEFAULT '',
    ended_at TEXT NOT NULL DEFAULT '',
    message_count INTEGER NOT NULL DEFAULT 0,
    summary TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bubao_chat_session_messages (
    session_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    task_key TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(session_id, position)
);
CREATE TABLE IF NOT EXISTS bubao_chat_digest (
    session_id TEXT PRIMARY KEY,
    from_id INTEGER NOT NULL DEFAULT 0,
    to_id INTEGER NOT NULL DEFAULT 0,
    rev INTEGER NOT NULL DEFAULT 0,
    prompt_version TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bubao_chat_digest_items (
    session_id TEXT NOT NULL,
    section TEXT NOT NULL,
    position INTEGER NOT NULL,
    content TEXT NOT NULL,
    PRIMARY KEY(session_id, section, position)
);
`

type bubaoChatStateDatabase struct {
	db   *sql.DB
	path string
}

func (a *App) bubaoChatStateDBPath() string {
	return filepath.Join(a.GetDataDir(), "bubao_chat_state.db")
}

func (a *App) closeBubaoChatStateDBLocked() {
	if a == nil || a.bubaoChatStateDB == nil {
		return
	}
	_ = a.bubaoChatStateDB.db.Close()
	a.bubaoChatStateDB = nil
}

func (a *App) bubaoChatStateDBLocked() (*sql.DB, error) {
	if a == nil {
		return nil, os.ErrInvalid
	}
	path := a.bubaoChatStateDBPath()
	if a.bubaoChatStateDB != nil && a.bubaoChatStateDB.path != path {
		a.closeBubaoChatStateDBLocked()
	}
	if a.bubaoChatStateDB == nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if testing.Testing() {
			db.SetMaxIdleConns(0)
		} else {
			db.SetMaxIdleConns(1)
		}
		if _, err := db.Exec(bubaoChatStateSQLiteSchema); err != nil {
			_ = db.Close()
			return nil, err
		}
		if err := migrateBubaoChatRelationalSchema(db); err != nil {
			_ = db.Close()
			return nil, err
		}
		a.bubaoChatStateDB = &bubaoChatStateDatabase{db: db, path: path}
	}
	return a.bubaoChatStateDB.db, nil
}

// loadBubaoChatStateLocked 读回当前对话存档。空库不是错误：返回零值状态。
func (a *App) loadBubaoChatStateLocked() (BubaoChatState, error) {
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{},
		Archived: []BubaoChatMessageRow{},
	}
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return state, err
	}
	var cleared string
	var lastSeq int64
	err = db.QueryRow(`SELECT
		COALESCE((SELECT value FROM bubao_chat_meta WHERE key='cleared'), ''),
		COALESCE((SELECT value FROM bubao_chat_meta WHERE key='last_seq'), '0')`).Scan(&cleared, &lastSeq)
	if err != nil {
		return state, err
	}
	state.Cleared = cleared == "1"
	state.LastSeq = lastSeq
	state.SpokenKeys, err = loadBubaoChatSpokenKeys(db, bubaoChatCurrentScope)
	if err != nil {
		return state, err
	}
	state.Messages, err = loadBubaoChatMessageRows(db, bubaoChatHotLocation)
	if err != nil {
		return state, err
	}
	state.Archived, err = loadBubaoChatMessageRows(db, bubaoChatArchiveLocation)
	if err != nil {
		return state, err
	}
	return state, nil
}

// LoadBubaoChatArchivePage loads archived chat bubbles on demand using SQL LIMIT/OFFSET
// instead of fetching the entire archive into memory.
func (a *App) LoadBubaoChatArchivePage(limit, offset int) ([]BubaoChatMessageRow, error) {
	if a == nil {
		return []BubaoChatMessageRow{}, nil
	}
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return []BubaoChatMessageRow{}, err
	}
	return loadBubaoChatMessageRowsPage(db, bubaoChatArchiveLocation, limit, offset)
}

// loadBubaoChatBriefingSpentState reads what the operator already did with
// one profile card via indexed SQL lookup on bubao_chat_message_briefings
// (no full-table JSON scan).
func (a *App) loadBubaoChatBriefingSpentState(key string, day string) bubaoProfileSpent {
	key = strings.TrimSpace(key)
	day = strings.TrimSpace(day)
	spent := bubaoProfileSpent{Paths: map[string]bool{}}
	if a == nil || key == "" {
		return spent
	}
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return spent
	}
	var rows *sql.Rows
	if day != "" {
		rows, err = db.Query(`SELECT location, position, briefing_key, picked, free_text_used, picked_legacy, skipped
			FROM bubao_chat_message_briefings
			WHERE briefing_key=? OR day=?`, key, day)
	} else {
		rows, err = db.Query(`SELECT location, position, briefing_key, picked, free_text_used, picked_legacy, skipped
			FROM bubao_chat_message_briefings
			WHERE briefing_key=?`, key)
	}
	if err != nil {
		log.Printf("[bubao] chat state briefing lookup: %v", err)
		return spent
	}
	defer rows.Close()
	type matchedBriefing struct {
		location     int
		position     int
		briefingKey  string
		picked       string
		freeTextUsed bool
		pickedLegacy bool
		skipped      bool
	}
	var matches []matchedBriefing
	for rows.Next() {
		var item matchedBriefing
		var freeTextInt, legacyInt, skippedInt int
		if err := rows.Scan(&item.location, &item.position, &item.briefingKey, &item.picked, &freeTextInt, &legacyInt, &skippedInt); err != nil {
			return spent
		}
		item.freeTextUsed = freeTextInt != 0
		item.pickedLegacy = legacyInt != 0
		item.skipped = skippedInt != 0
		matches = append(matches, item)
	}
	if err := rows.Err(); err != nil {
		return spent
	}
	if len(matches) == 0 {
		return spent
	}
	type briefingLocPos struct {
		location int
		position int
	}
	pickedByKey := make(map[briefingLocPos][]string, len(matches))
	var pRows *sql.Rows
	if day != "" {
		pRows, err = db.Query(`SELECT p.location, p.position, p.path
			FROM bubao_chat_message_briefing_picked_paths p
			INNER JOIN bubao_chat_message_briefings b ON b.location=p.location AND b.position=p.position
			WHERE b.briefing_key=? OR b.day=?
			ORDER BY p.location, p.position, p.path_index ASC`, key, day)
	} else {
		pRows, err = db.Query(`SELECT p.location, p.position, p.path
			FROM bubao_chat_message_briefing_picked_paths p
			INNER JOIN bubao_chat_message_briefings b ON b.location=p.location AND b.position=p.position
			WHERE b.briefing_key=?
			ORDER BY p.location, p.position, p.path_index ASC`, key)
	}
	if err == nil {
		for pRows.Next() {
			var loc, pos int
			var p string
			if pRows.Scan(&loc, &pos, &p) == nil {
				k := briefingLocPos{location: loc, position: pos}
				pickedByKey[k] = append(pickedByKey[k], p)
			}
		}
		pRows.Close()
	}
	for _, item := range matches {
		pickedPaths := pickedByKey[briefingLocPos{location: item.location, position: item.position}]
		if trimmed := strings.TrimSpace(item.picked); trimmed != "" {
			spent.Picked = trimmed
			if len(pickedPaths) == 0 && !item.freeTextUsed {
				spent.Legacy = true
			}
		}
		if item.pickedLegacy {
			spent.Legacy = true
		}
		for _, path := range pickedPaths {
			path = strings.ToLower(strings.TrimSpace(path))
			if path == "" {
				continue
			}
			spent.Paths[path] = true
		}
		if item.freeTextUsed {
			spent.FreeText = true
		}
		if item.skipped && item.briefingKey == key {
			spent.Skipped = true
		}
	}
	return spent
}

func loadBubaoChatMessageRows(db *sql.DB, location int) ([]BubaoChatMessageRow, error) {
	return loadBubaoChatMessageRowsPage(db, location, 0, 0)
}

func loadBubaoChatMessageRowsPage(db *sql.DB, location, limit, offset int) ([]BubaoChatMessageRow, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if limit > 0 {
		if offset < 0 {
			offset = 0
		}
		rows, err = db.Query(`SELECT position, message_id, role, content, task_key
			FROM bubao_chat_messages WHERE location=? ORDER BY position ASC LIMIT ? OFFSET ?`, location, limit, offset)
	} else {
		rows, err = db.Query(`SELECT position, message_id, role, content, task_key
			FROM bubao_chat_messages WHERE location=? ORDER BY position ASC`, location)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BubaoChatMessageRow{}
	positions := []int{}
	for rows.Next() {
		var pos int
		var row BubaoChatMessageRow
		if err := rows.Scan(&pos, &row.ID, &row.Role, &row.Text, &row.TaskKey); err != nil {
			return nil, err
		}
		out = append(out, row)
		positions = append(positions, pos)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	minPos, maxPos := positions[0], positions[len(positions)-1]
	reports, err := loadBubaoChatMessageReports(db, bubaoChatLocationScope(location), minPos, maxPos)
	if err != nil {
		return nil, err
	}
	briefings, err := loadBubaoChatMessageBriefings(db, location, minPos, maxPos)
	if err != nil {
		return nil, err
	}
	for i, pos := range positions {
		if r := reports[pos]; r != nil {
			out[i].Report = r
		}
		if b := briefings[pos]; b != nil {
			out[i].Briefing = b
		}
	}
	return out, nil
}

// saveBubaoChatStateLocked 增量同步消息主表和规范化子表，再删掉尾部缩掉的位置。
func (a *App) saveBubaoChatStateLocked(state BubaoChatState) error {
	state = normalizeBubaoChatState(state)
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := writeBubaoChatMessageRows(tx, bubaoChatHotLocation, state.Messages); err != nil {
		return err
	}
	if err := writeBubaoChatMessageRows(tx, bubaoChatArchiveLocation, state.Archived); err != nil {
		return err
	}
	if err := trimBubaoChatMessagesTailTx(tx, bubaoChatHotLocation, len(state.Messages)); err != nil {
		return err
	}
	if err := trimBubaoChatMessagesTailTx(tx, bubaoChatArchiveLocation, len(state.Archived)); err != nil {
		return err
	}
	if err := writeBubaoChatSpokenKeysTx(tx, bubaoChatCurrentScope, state.SpokenKeys); err != nil {
		return err
	}
	const metaUpsertSQL = `INSERT INTO bubao_chat_meta(key, value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value WHERE bubao_chat_meta.value <> excluded.value`
	if _, err := tx.Exec(metaUpsertSQL, "cleared", boolSQLiteWord(state.Cleared)); err != nil {
		return err
	}
	if _, err := tx.Exec(metaUpsertSQL, "last_seq", strconv.FormatInt(state.LastSeq, 10)); err != nil {
		return err
	}
	return tx.Commit()
}

func trimBubaoChatMessagesTailTx(tx *sql.Tx, location, keepLen int) error {
	res, err := tx.Exec(`DELETE FROM bubao_chat_messages WHERE location=? AND position>=?`, location, keepLen)
	if err != nil {
		return err
	}
	if n, nErr := res.RowsAffected(); nErr == nil && n == 0 {
		return nil
	}
	scope := bubaoChatLocationScope(location)
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_reports WHERE scope=? AND position>=?`, scope, keepLen); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_report_attachments WHERE scope=? AND position>=?`, scope, keepLen); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_briefings WHERE location=? AND position>=?`, location, keepLen); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_briefing_picked_paths WHERE location=? AND position>=?`, location, keepLen); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_briefing_fields WHERE location=? AND position>=?`, location, keepLen); err != nil {
		return err
	}
	return nil
}

func loadBubaoChatExistingPositions(tx *sql.Tx, query string, arg any) (map[int]struct{}, error) {
	rows, err := tx.Query(query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]struct{}{}
	for rows.Next() {
		var pos int
		if err := rows.Scan(&pos); err != nil {
			return nil, err
		}
		out[pos] = struct{}{}
	}
	return out, rows.Err()
}

func writeBubaoChatMessageRows(tx *sql.Tx, location int, messages []BubaoChatMessageRow) error {
	if len(messages) == 0 {
		return nil
	}
	scope := bubaoChatLocationScope(location)
	existingReports, err := loadBubaoChatExistingPositions(tx, `SELECT position FROM bubao_chat_message_reports WHERE scope=?`, scope)
	if err != nil {
		return err
	}
	existingBriefings, err := loadBubaoChatExistingPositions(tx, `SELECT position FROM bubao_chat_message_briefings WHERE location=?`, location)
	if err != nil {
		return err
	}
	upsertStmt, err := tx.Prepare(`INSERT INTO bubao_chat_messages(
		location, position, message_id, role, content, task_key)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(location, position) DO UPDATE SET
			message_id=excluded.message_id,
			role=excluded.role,
			content=excluded.content,
			task_key=excluded.task_key
		WHERE bubao_chat_messages.message_id <> excluded.message_id
			OR bubao_chat_messages.role <> excluded.role
			OR bubao_chat_messages.content <> excluded.content
			OR bubao_chat_messages.task_key <> excluded.task_key`)
	if err != nil {
		return err
	}
	defer upsertStmt.Close()
	writer := newBubaoChatRowWriter(tx)
	defer writer.close()
	for position, row := range messages {
		if _, err := upsertStmt.Exec(location, position, row.ID, row.Role, row.Text, row.TaskKey); err != nil {
			return err
		}
		if row.Report != nil {
			if err := writer.writeReport(scope, position, row.Report); err != nil {
				return err
			}
		} else if _, had := existingReports[position]; had {
			if err := writer.writeReport(scope, position, nil); err != nil {
				return err
			}
		}
		if row.Briefing != nil {
			if err := writer.writeBriefing(location, position, row.Briefing); err != nil {
				return err
			}
		} else if _, had := existingBriefings[position]; had {
			if err := writer.writeBriefing(location, position, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func boolSQLiteWord(value bool) string {
	if value {
		return "1"
	}
	return ""
}
