package guiapp

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// 布宝工作台的「场次」历史（P0-2）。
//
// 一次场次 = 启动清史后到下一次启动或手动「新开一场」之间的对话。
// 快照落在同一个 bubao_chat_state.db 里（bubao_chat_sessions /
// bubao_chat_session_messages），由后端在 bubaoChatStateMu 内原子完成：
// 读取当前存档 → 过滤画像卡与空气泡 → 按 session_id 幂等写入历史表。
// 快照不写当前 meta、不改当前活跃存档 —— 前端的写路径保持不变。

const bubaoChatSessionKeep = 10

// BubaoChatRotateRequest 是快照请求：reason 是 startup 或 new。
type BubaoChatRotateRequest struct {
	Reason string `json:"reason,omitempty"`
}

// BubaoChatRotateResult 是快照结果：archived 为 false 表示这次没写新条目
// （当前场没有真实消息，或者这场已经归档过）。
type BubaoChatRotateResult struct {
	SessionID string `json:"session_id"`
	Archived  bool   `json:"archived"`
}

// BubaoChatSessionMeta 是历史场次的一行摘要。
type BubaoChatSessionMeta struct {
	SessionID    string `json:"session_id"`
	StartedAt    string `json:"started_at,omitempty"`
	EndedAt      string `json:"ended_at,omitempty"`
	MessageCount int    `json:"message_count"`
	Summary      string `json:"summary,omitempty"`
}

// BubaoChatSessionView 是一场历史场次的只读内容。
type BubaoChatSessionView struct {
	SessionID    string                `json:"session_id"`
	StartedAt    string                `json:"started_at,omitempty"`
	EndedAt      string                `json:"ended_at,omitempty"`
	MessageCount int                   `json:"message_count"`
	Summary      string                `json:"summary,omitempty"`
	Messages     []BubaoChatMessageRow `json:"messages"`
	SpokenKeys   []string              `json:"spoken_keys,omitempty"`
	// Digest is the P1-3 rolling summary archived with this session.
	Digest *BubaoChatDigest `json:"digest,omitempty"`
}

// bubaoChatSessionRealRows 挑出真正说过的话：过滤画像卡和空系统气泡，
// 归档（更早）在前，热窗口在后。
func bubaoChatSessionRealRows(state BubaoChatState) []BubaoChatMessageRow {
	all := make([]BubaoChatMessageRow, 0, len(state.Archived)+len(state.Messages))
	all = append(all, state.Archived...)
	all = append(all, state.Messages...)
	out := make([]BubaoChatMessageRow, 0, len(all))
	for _, row := range all {
		role := strings.TrimSpace(row.Role)
		if !bubaoChatKnownRoles[role] {
			continue
		}
		if row.Briefing != nil {
			continue
		}
		if strings.TrimSpace(row.Text) == "" && row.Report == nil {
			continue
		}
		out = append(out, row)
	}
	return out
}

// bubaoChatSessionID 给一场对话算一个稳定的 id：同一批消息算出来是同一个
// id，所以重复启动或反复点「新开一场」不会把同一场拆成多条。
func bubaoChatSessionID(rows []BubaoChatMessageRow) string {
	h := sha1.New()
	for _, row := range rows {
		fmt.Fprintf(h, "%d|%s|%d|", row.ID, row.Role, len([]rune(row.Text)))
		if row.Report != nil {
			fmt.Fprintf(h, "%s", strings.TrimSpace(row.Report.Key))
		}
		h.Write([]byte{10})
	}
	if len(rows) > 0 {
		fmt.Fprintf(h, "%d|%d|%d|", rows[0].ID, rows[len(rows)-1].ID, len(rows))
	}
	return "chat-" + hex.EncodeToString(h.Sum(nil))[:16]
}

// bubaoChatSessionSpokenKeys 汇总这场用过的汇报去重键（当前名册 + 行上的键）。
func bubaoChatSessionSpokenKeys(state BubaoChatState, rows []BubaoChatMessageRow) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(state.SpokenKeys))
	add := func(key string) {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, key)
	}
	for _, key := range state.SpokenKeys {
		add(key)
	}
	for _, row := range rows {
		if row.Report != nil {
			add(row.Report.Key)
		}
	}
	return out
}

// BubaoChatRotateSession 把当前场快照进历史表（只读拷贝，幂等）。
func (a *App) BubaoChatRotateSession(req BubaoChatRotateRequest) (BubaoChatRotateResult, error) {
	if a == nil {
		return BubaoChatRotateResult{}, errors.New("无法读取聊天存档")
	}
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	state, err := a.loadBubaoChatStateLocked()
	if err != nil {
		return BubaoChatRotateResult{}, err
	}
	rows := bubaoChatSessionRealRows(state)
	if len(rows) == 0 {
		return BubaoChatRotateResult{}, nil
	}
	sessionID := bubaoChatSessionID(rows)
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return BubaoChatRotateResult{}, err
	}
	var exists int
	if err := db.QueryRow(`SELECT 1 FROM bubao_chat_sessions WHERE session_id=?`, sessionID).Scan(&exists); err == nil {
		// 幂等路径也把当前摘要（若后来才生成）补进这一场，并清掉当前场摘要。
		if err := a.bubaoChatDigestArchiveCurrentLocked(db, sessionID); err != nil {
			return BubaoChatRotateResult{}, err
		}
		return BubaoChatRotateResult{SessionID: sessionID, Archived: false}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return BubaoChatRotateResult{}, err
	}
	currentDigest, hasCurrentDigest, digestErr := a.loadBubaoChatDigestLocked(db, bubaoChatDigestCurrentSessionID)
	if digestErr != nil {
		log.Printf("[bubao] chat rotate digest load: %v", digestErr)
	}
	now := time.Now().Format(time.RFC3339)
	spoken := bubaoChatSessionSpokenKeys(state, rows)
	tx, err := db.Begin()
	if err != nil {
		return BubaoChatRotateResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO bubao_chat_sessions(session_id, started_at, ended_at, message_count, summary)
		VALUES(?,?,?,?,?)`, sessionID, now, now, len(rows), ""); err != nil {
		return BubaoChatRotateResult{}, err
	}
	if err := writeBubaoChatSpokenKeysTx(tx, sessionID, spoken); err != nil {
		return BubaoChatRotateResult{}, err
	}
	scope := bubaoChatSessionScope(sessionID)
	msgStmt, err := tx.Prepare(`INSERT INTO bubao_chat_session_messages(session_id, position, message_id, role, content, task_key)
		VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return BubaoChatRotateResult{}, err
	}
	defer msgStmt.Close()
	writer := newBubaoChatRowWriter(tx)
	defer writer.close()
	for position, row := range rows {
		if _, err := msgStmt.Exec(sessionID, position, row.ID, row.Role, row.Text, row.TaskKey); err != nil {
			return BubaoChatRotateResult{}, err
		}
		if row.Report != nil {
			if err := writer.writeReport(scope, position, row.Report); err != nil {
				return BubaoChatRotateResult{}, err
			}
		}
	}
	// P1-3：摘要随快照进历史场次，并在同一事务里清掉当前场摘要。
	if err := bubaoChatDigestArchiveCurrentTx(tx, currentDigest, hasCurrentDigest, sessionID); err != nil {
		return BubaoChatRotateResult{}, err
	}
	if err := bubaoChatSessionPruneTx(tx, bubaoChatSessionKeep); err != nil {
		return BubaoChatRotateResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return BubaoChatRotateResult{}, err
	}
	return BubaoChatRotateResult{SessionID: sessionID, Archived: true}, nil
}

// bubaoChatSessionPruneTx 只留最近 keep 场（按 ended_at 淘汰最旧）。
func bubaoChatSessionPruneTx(tx *sql.Tx, keep int) error {
	if keep < 1 {
		keep = 1
	}
	rows, err := tx.Query(`SELECT session_id FROM bubao_chat_sessions ORDER BY ended_at DESC, rowid DESC LIMIT -1 OFFSET ?`, keep)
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
		stale = append(stale, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range stale {
		if err := deleteBubaoChatSessionDataTx(tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM bubao_chat_sessions WHERE session_id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

// BubaoChatListSessions 列出历史场次（新的在前）。
func (a *App) BubaoChatListSessions() []BubaoChatSessionMeta {
	if a == nil {
		return []BubaoChatSessionMeta{}
	}
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		log.Printf("[bubao] chat sessions list: %v", err)
		return []BubaoChatSessionMeta{}
	}
	rows, err := db.Query(`SELECT session_id, started_at, ended_at, message_count, summary FROM bubao_chat_sessions ORDER BY ended_at DESC, rowid DESC`)
	if err != nil {
		log.Printf("[bubao] chat sessions list query: %v", err)
		return []BubaoChatSessionMeta{}
	}
	defer rows.Close()
	out := []BubaoChatSessionMeta{}
	for rows.Next() {
		var meta BubaoChatSessionMeta
		if err := rows.Scan(&meta.SessionID, &meta.StartedAt, &meta.EndedAt, &meta.MessageCount, &meta.Summary); err != nil {
			continue
		}
		out = append(out, meta)
	}
	return out
}

// BubaoChatLoadSession 读一场历史场次的全文（只读）。
func (a *App) BubaoChatLoadSession(sessionID string) (BubaoChatSessionView, error) {
	sessionID = strings.TrimSpace(sessionID)
	if a == nil || sessionID == "" {
		return BubaoChatSessionView{}, errors.New("没有找到这场对话")
	}
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return BubaoChatSessionView{}, err
	}
	var view BubaoChatSessionView
	err = db.QueryRow(`SELECT session_id, started_at, ended_at, message_count, summary FROM bubao_chat_sessions WHERE session_id=?`, sessionID).
		Scan(&view.SessionID, &view.StartedAt, &view.EndedAt, &view.MessageCount, &view.Summary)
	if errors.Is(err, sql.ErrNoRows) {
		return BubaoChatSessionView{}, errors.New("没有找到这场对话")
	}
	if err != nil {
		return BubaoChatSessionView{}, err
	}
	view.SpokenKeys, err = loadBubaoChatSpokenKeys(db, sessionID)
	if err != nil {
		return BubaoChatSessionView{}, err
	}
	view.Digest = a.bubaoChatDigestForSessionLocked(db, sessionID)
	rows, err := db.Query(`SELECT position, message_id, role, content, task_key FROM bubao_chat_session_messages WHERE session_id=? ORDER BY position`, sessionID)
	if err != nil {
		return BubaoChatSessionView{}, err
	}
	defer rows.Close()
	view.Messages = []BubaoChatMessageRow{}
	positions := []int{}
	for rows.Next() {
		var pos int
		var row BubaoChatMessageRow
		if err := rows.Scan(&pos, &row.ID, &row.Role, &row.Text, &row.TaskKey); err != nil {
			return BubaoChatSessionView{}, err
		}
		view.Messages = append(view.Messages, row)
		positions = append(positions, pos)
	}
	if err := rows.Err(); err != nil {
		return BubaoChatSessionView{}, err
	}
	if len(positions) > 0 {
		reports, err := loadBubaoChatMessageReports(db, bubaoChatSessionScope(sessionID), positions[0], positions[len(positions)-1])
		if err != nil {
			return BubaoChatSessionView{}, err
		}
		for i, pos := range positions {
			if r := reports[pos]; r != nil {
				view.Messages[i].Report = r
			}
		}
	}
	return view, nil
}

// BubaoChatDeleteSession 删掉一场历史场次。
func (a *App) BubaoChatDeleteSession(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if a == nil || sessionID == "" {
		return errors.New("没有找到这场对话")
	}
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	db, err := a.bubaoChatStateDBLocked()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := deleteBubaoChatSessionDataTx(tx, sessionID); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM bubao_chat_sessions WHERE session_id=?`, sessionID)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return errors.New("没有找到这场对话")
	}
	return tx.Commit()
}

func deleteBubaoChatSessionDataTx(tx *sql.Tx, sessionID string) error {
	scope := bubaoChatSessionScope(sessionID)
	if _, err := tx.Exec(`DELETE FROM bubao_chat_session_messages WHERE session_id=?`, sessionID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_reports WHERE scope=?`, scope); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_message_report_attachments WHERE scope=?`, scope); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM bubao_chat_spoken_keys WHERE scope=?`, sessionID); err != nil {
		return err
	}
	return deleteBubaoChatDigestTx(tx, sessionID)
}

// 数据管理接口：历史场次的只读查看与删除。
func (a *App) bubaoDataReadChatSessionList(limit int) (map[string]interface{}, error) {
	items := a.BubaoChatListSessions()
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return map[string]interface{}{"items": items, "count": len(items)}, nil
}

func (a *App) bubaoDataReadChatSession(sessionID string) (map[string]interface{}, error) {
	view, err := a.BubaoChatLoadSession(sessionID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) bubaoDataApplyChatSessionDelete(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	if err := a.BubaoChatDeleteSession(req.ID); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{Message: "这场对话的存档删掉了。", Changed: map[string]interface{}{"deleted": strings.TrimSpace(req.ID)}}, nil
}
