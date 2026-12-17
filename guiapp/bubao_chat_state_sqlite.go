package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// 布宝工作台的聊天存档（bubao_chat_state.db）。
//
// 聊天气泡原本只活在模块级 store（bubaoChat.ts）里，盖子卸载不丢、但
// 程序重启就没了。这里照 ai_assistant_ui_state.db 的先例落到数据目录，
// 让布宝说过的话和听过的汇报重启后还在。前端是唯一的写者：汇报、回复、
// 用户发言都先进前端 store，再整体落盘，所以这里没有增量写、没有签名
// 对账 —— 状态有界（活窗口 40 + 归档 200 + 去重键 200），整表重写便宜。

const bubaoChatHotLocation = 0
const bubaoChatArchiveLocation = 1

const bubaoChatStateSQLiteSchema = `
CREATE TABLE IF NOT EXISTS bubao_chat_meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS bubao_chat_messages (
    location INTEGER NOT NULL,
    position INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    report_json TEXT,
    task_key TEXT NOT NULL DEFAULT '',
    briefing_json TEXT,
    PRIMARY KEY(location, position)
);
CREATE TABLE IF NOT EXISTS bubao_chat_sessions (
    session_id TEXT PRIMARY KEY,
    started_at TEXT NOT NULL DEFAULT '',
    ended_at TEXT NOT NULL DEFAULT '',
    message_count INTEGER NOT NULL DEFAULT 0,
    summary TEXT NOT NULL DEFAULT '',
    spoken_keys_json TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS bubao_chat_session_messages (
    session_id TEXT NOT NULL,
    position INTEGER NOT NULL,
    message_id INTEGER NOT NULL,
    role TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    report_json TEXT,
    task_key TEXT NOT NULL DEFAULT '',
    briefing_json TEXT,
    PRIMARY KEY(session_id, position)
);
CREATE TABLE IF NOT EXISTS bubao_chat_digest (
    session_id TEXT PRIMARY KEY,
    payload_json TEXT NOT NULL DEFAULT ''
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
		// 老库没有 task_key 列：CREATE TABLE IF NOT EXISTS 不会给已存在的表
		// 加列，不补这一句，老存档读回来直接报错（那一屏就白了）。
		if err := migrateBubaoChatTaskKeyColumn(db); err != nil {
			_ = db.Close()
			return nil, err
		}
		// 画像建议卡是后加的一列，道理一样：老库没有这一列，不补，
		// 老存档读回来直接报错（那一屏就白了）。
		if err := migrateBubaoChatBriefingColumn(db); err != nil {
			_ = db.Close()
			return nil, err
		}
		// P1-3 摘要表：CREATE TABLE IF NOT EXISTS 本身对老库幂等，这里再显式
		// 补一次，老库打开后摘要读写不会因为缺表失败。
		if err := migrateBubaoChatDigestTable(db); err != nil {
			_ = db.Close()
			return nil, err
		}
		a.bubaoChatStateDB = &bubaoChatStateDatabase{db: db, path: path}
	}
	return a.bubaoChatStateDB.db, nil
}


// migrateBubaoChatTaskKeyColumn adds the task_key column to an older
// transcript table. It is idempotent: the column is added only when it is
// missing, so a fresh database and a migrated one look the same.
func migrateBubaoChatTaskKeyColumn(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(bubao_chat_messages)`)
	if err != nil {
		return err
	}
	missing := true
	for rows.Next() {
		var cid int
		var name string
		var ctype sql.NullString
		var notnull sql.NullInt64
		var dflt sql.NullString
		var pk sql.NullInt64
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "task_key" {
			missing = false
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !missing {
		return nil
	}
	_, err = db.Exec(`ALTER TABLE bubao_chat_messages ADD COLUMN task_key TEXT NOT NULL DEFAULT ''`)
	return err
}

// migrateBubaoChatBriefingColumn adds the briefing_json column to an older
// transcript table. It is idempotent: the column is added only when it is
// missing, so a fresh database and a migrated one look the same.
func migrateBubaoChatBriefingColumn(db *sql.DB) error {
	return ensureBubaoChatColumn(db, "briefing_json", "ALTER TABLE bubao_chat_messages ADD COLUMN briefing_json TEXT")
}

// ensureBubaoChatColumn adds one column to the transcript table when it is
// missing. CREATE TABLE IF NOT EXISTS never adds a column to a table that
// already exists, so every column added after the first release needs this.
func ensureBubaoChatColumn(db *sql.DB, name, ddl string) error {
	rows, err := db.Query(`PRAGMA table_info(bubao_chat_messages)`)
	if err != nil {
		return err
	}
	missing := true
	for rows.Next() {
		var cid int
		var columnName string
		var ctype sql.NullString
		var notnull sql.NullInt64
		var dflt sql.NullString
		var pk sql.NullInt64
		if err := rows.Scan(&cid, &columnName, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if columnName == name {
			missing = false
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !missing {
		return nil
	}
	_, err = db.Exec(ddl)
	return err
}

// migrateBubaoChatDigestTable creates the P1-3 digest table on an older
// database. It is idempotent: a fresh database already has it from the schema.
func migrateBubaoChatDigestTable(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS bubao_chat_digest (
    session_id TEXT PRIMARY KEY,
    payload_json TEXT NOT NULL DEFAULT ''
)`)
	return err
}

// loadBubaoChatStateLocked 读回整个存档。空库不是错误：返回的是零值状态，
// 前端照常从一片空白开始。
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
	err = db.QueryRow(`SELECT COALESCE((SELECT value FROM bubao_chat_meta WHERE key='cleared'), '')`).Scan(&cleared)
	if err != nil {
		return state, err
	}
	state.Cleared = cleared == "1"
	var lastSeq int64
	var spokenKeys string
	err = db.QueryRow(`SELECT
		COALESCE((SELECT value FROM bubao_chat_meta WHERE key='last_seq'), '0'),
		COALESCE((SELECT value FROM bubao_chat_meta WHERE key='spoken_keys'), '')`).Scan(&lastSeq, &spokenKeys)
	if err != nil {
		return state, err
	}
	state.LastSeq = lastSeq
	if spokenKeys != "" {
		if err := json.Unmarshal([]byte(spokenKeys), &state.SpokenKeys); err != nil {
			// 名册读不懂就当没有：只影响「清屏后不许复活」这一道保险，
			// 不该让它拖垮整个存档。记一笔，别静默。
			log.Printf("[bubao] chat state spoken keys unreadable: %v", err)
		}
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

// loadBubaoChatBriefingSpentState reads what the operator already did with
// one profile card.
//
// 只读 briefing_json 这一列：回答「这张卡用过没有」不必把整份存档拉进
// 内存（存档有热窗口与归档两段，每行还带着汇报 JSON）。按 key 精确找，
// 也不受存档封顶的影响 —— 卡片被挤出归档，也不该忘记「已经接下」。
//
// 同一天的另一张卡也算数：项目变了 → 画面变了 → 重做了一张卡。带回的是
// 目录名单；别的目录和还没写过的自写仍能接。没有目录名单、也没标过自写
// 的旧整卡才整张作废。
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
	rows, err := db.Query(`SELECT briefing_json FROM bubao_chat_messages WHERE briefing_json IS NOT NULL AND briefing_json <> ''`)
	if err != nil {
		log.Printf("[bubao] chat state briefing lookup: %v", err)
		return spent
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return spent
		}
		briefing := &BubaoProfileBriefing{}
		if err := json.Unmarshal([]byte(raw), briefing); err != nil {
			// 一张读不懂的卡不拖垮整次查询：跳过它。
			continue
		}
		if briefing.Key != key {
			// 同一天的另一张卡（项目变了，画面也变了）也要算进来。
			if day == "" || bubaoProfileKeyDay(briefing.Key) != day {
				continue
			}
		}
		if trimmed := strings.TrimSpace(briefing.Picked); trimmed != "" {
			spent.Picked = trimmed
		}
		// 旧卡只有整卡标题、没有目录名单：整张作废。自写那一次带
		// free_text_used，不把还没点的编号一起锁上。
		if trimmed := strings.TrimSpace(briefing.Picked); trimmed != "" && len(briefing.PickedPaths) == 0 && !briefing.FreeTextUsed {
			spent.Legacy = true
		}
		if briefing.PickedLegacy {
			spent.Legacy = true
		}
		for _, path := range briefing.PickedPaths {
			path = strings.ToLower(strings.TrimSpace(path))
			if path == "" {
				continue
			}
			spent.Paths[path] = true
		}
		if briefing.FreeTextUsed {
			spent.FreeText = true
		}
		// 跳过只留在被跳过的那张卡。换文案是同一键，跳过还在；
		// 项目变了是另一张卡，跳过不跟着走。
		if briefing.Skipped && briefing.Key == key {
			spent.Skipped = true
		}
	}
	return spent
}

func loadBubaoChatMessageRows(db *sql.DB, location int) ([]BubaoChatMessageRow, error) {
	rows, err := db.Query(`SELECT message_id, role, content, report_json, task_key, briefing_json
		FROM bubao_chat_messages WHERE location=? ORDER BY position`, location)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BubaoChatMessageRow{}
	for rows.Next() {
		var row BubaoChatMessageRow
		var reportJSON sql.NullString
		var briefingJSON sql.NullString
		if err := rows.Scan(&row.ID, &row.Role, &row.Text, &reportJSON, &row.TaskKey, &briefingJSON); err != nil {
			return nil, err
		}
		if briefingJSON.Valid && briefingJSON.String != "" {
			briefing := &BubaoProfileBriefing{}
			if err := json.Unmarshal([]byte(briefingJSON.String), briefing); err != nil {
				// 一条读不懂的卡不拖垮整个存档：气泡还在，卡片内容丢，
				// 记一笔。
				log.Printf("[bubao] chat state unreadable briefing dropped: %v", err)
			} else {
				row.Briefing = briefing
			}
		}
		if reportJSON.Valid && reportJSON.String != "" {
			report := &BubaoChatReportRow{}
			if err := json.Unmarshal([]byte(reportJSON.String), report); err != nil {
				// 一条读不懂的报告不拖垮整个存档：气泡还在，卡片内容丢，
				// 记一笔。整个加载失败等于一屏空白，代价远大于一张卡片。
				log.Printf("[bubao] chat state unreadable report dropped: %v", err)
			} else {
				row.Report = report
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// saveBubaoChatStateLocked 增量同步：行数有界（前端各自封顶），按
// (location, position) 只更新真正变化的行，再删掉尾部已经缩掉的位置。
// 整表 DELETE + 重插会把没变过的历史行（含 report/briefing JSON）每次重写
// 一遍；聊天的每次防抖保存通常只多了一条新气泡或尾部还在流式变长。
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
	// 顺序同步后，清掉两个分区里超出新长度的旧行。位置总是从 0 连续到 n-1，
	// 所以一条 DELETE 足以覆盖被裁剪掉的尾部。
	if _, err := tx.Exec(`DELETE FROM bubao_chat_messages WHERE location=? AND position>=?`, bubaoChatHotLocation, len(state.Messages)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_messages WHERE location=? AND position>=?`, bubaoChatArchiveLocation, len(state.Archived)); err != nil {
		return err
	}
	spokenKeys := "[]"
	if len(state.SpokenKeys) > 0 {
		raw, err := json.Marshal(state.SpokenKeys)
		if err != nil {
			return err
		}
		spokenKeys = string(raw)
	}
	for key, value := range map[string]string{
		"cleared":     boolSQLiteWord(state.Cleared),
		"last_seq":    fmt.Sprintf("%d", state.LastSeq),
		"spoken_keys": spokenKeys,
	} {
		if _, err := tx.Exec(`INSERT INTO bubao_chat_meta(key, value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value WHERE bubao_chat_meta.value <> excluded.value`, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func writeBubaoChatMessageRows(tx *sql.Tx, location int, messages []BubaoChatMessageRow) error {
	for position, row := range messages {
		var reportJSON sql.NullString
		if row.Report != nil {
			raw, err := json.Marshal(row.Report)
			if err != nil {
				return fmt.Errorf("encode bubao chat report: %w", err)
			}
			reportJSON = sql.NullString{String: string(raw), Valid: true}
		}
		var briefingJSON sql.NullString
		if row.Briefing != nil {
			raw, err := json.Marshal(row.Briefing)
			if err != nil {
				return fmt.Errorf("encode bubao chat briefing: %w", err)
			}
			briefingJSON = sql.NullString{String: string(raw), Valid: true}
		}
		if _, err := tx.Exec(`INSERT INTO bubao_chat_messages(
			location, position, message_id, role, content, report_json, task_key, briefing_json)
			VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(location, position) DO UPDATE SET
				message_id=excluded.message_id,
				role=excluded.role,
				content=excluded.content,
				report_json=excluded.report_json,
				task_key=excluded.task_key,
				briefing_json=excluded.briefing_json
			WHERE bubao_chat_messages.message_id <> excluded.message_id
				OR bubao_chat_messages.role <> excluded.role
				OR bubao_chat_messages.content <> excluded.content
				OR bubao_chat_messages.report_json IS NOT excluded.report_json
				OR bubao_chat_messages.task_key <> excluded.task_key
				OR bubao_chat_messages.briefing_json IS NOT excluded.briefing_json`,
			location, position, row.ID, row.Role, row.Text, reportJSON, row.TaskKey, briefingJSON); err != nil {
			return err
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
