package guiapp

import (
	"log"
	"strings"
	"sync"
)

var bubaoChatStateMu sync.Mutex

// 布宝工作台的聊天记录持久化。
//
// 前端的 bubaoChat store（模块级）是这份状态的权威：谁说了什么、哪些
// 汇报已经说过了、用户清没清屏。这里只负责把它落进 bubao_chat_state.db
// 和读回来 —— 载荷就是前端给的 JSON 形状，字段名与 BubaoChatMessage /
// BubaoChatReport 一一对上，不做任何改写。
//
// 写者是前端（SaveBubaoChatState 防抖调用），读者也是前端（宿主挂载时
// LoadBubaoChatState 水合）。后端自己不写：汇报事件先经过前端 store
// 去重、合并、改写，写库只写最终样子。

const (
	// bubaoChatPersistHotCap mirrors BUBAO_CHAT_HOT_MESSAGES.
	bubaoChatPersistHotCap = 40
	// bubaoChatPersistArchiveCap mirrors BUBAO_CHAT_ARCHIVED_CAP.
	bubaoChatPersistArchiveCap = 200
	// bubaoChatPersistSpokenKeysCap mirrors SPOKEN_REPORT_KEYS_CAP: a
	// cleared bubble must never come back from a late enriched report,
	// so the dedup keys outlive the clear.
	bubaoChatPersistSpokenKeysCap = 200
	// bubaoChatPersistTextMaxRunes bounds one bubble. The transcript is
	// rewritten whole on every save, so a runaway report body must not
	// turn every change into megabytes of writes. The limit is far above
	// a real bubble.
	bubaoChatPersistTextMaxRunes = 64 * 1024
	// bubaoChatPersistAttachmentsCap bounds a report's file list. The
	// backend caps its own reports at bubaoReportMaxAttachments; this is
	// the store's guard against a hand-crafted or buggy payload turning
	// one row into thousands of marshaled file entries.
	bubaoChatPersistAttachmentsCap = 32
	// bubaoChatPersistNameMaxRunes bounds one file name / path inside an
	// attachment entry. A path is short; anything longer is a payload,
	// not a location.
	bubaoChatPersistNameMaxRunes = 512
)

// bubaoChatKnownRoles are the roles a transcript bubble may carry. The
// workbench renders only these two: an unknown role stays out of the
// transcript instead of landing in it as a bubble nobody can read.
var bubaoChatKnownRoles = map[string]bool{"user": true, "assistant": true}

// BubaoChatReportRow mirrors the frontend BubaoChatReport (camelCase wire
// keys). It is stored verbatim; the workbench card reads its own shape back.
type BubaoChatReportRow struct {
	Reason      string               `json:"reason,omitempty"`
	ProjectPath string               `json:"projectPath,omitempty"`
	Key         string               `json:"key,omitempty"`
	Name        string               `json:"name,omitempty"`
	Location    string               `json:"location,omitempty"`
	BotName     string               `json:"botName,omitempty"`
	Text        string               `json:"text,omitempty"`
	Conclusion  string               `json:"conclusion,omitempty"`
	Body        string               `json:"body,omitempty"`
	Attachments []BubaoAttachmentRow `json:"attachments,omitempty"`
	Total       int                  `json:"attachmentsTotal,omitempty"`
	Truncated   bool                 `json:"attachmentsTruncated,omitempty"`
}

// BubaoAttachmentRow mirrors the frontend StewardAttachment.
type BubaoAttachmentRow struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Remote bool   `json:"remote,omitempty"`
}

// BubaoChatMessageRow is one chat bubble. Composing is deliberately absent:
// it is an in-flight rewording state, and a restored transcript has no
// rewording in progress — the host sentence it carries stands as final.
type BubaoChatMessageRow struct {
	ID     int64               `json:"id"`
	Role   string              `json:"role"`
	Text   string              `json:"text"`
	Report *BubaoChatReportRow `json:"report,omitempty"`
	// Briefing is the profile card 布宝 posts at startup: the read of the
	// operator's projects and the things it proposes out of it. It rides
	// along as a bubble so the operator sees it in the transcript, and it
	// survives a restart the same way a report does.
	Briefing *BubaoProfileBriefing `json:"briefing,omitempty"`
	// TaskKey says which task this bubble belongs to. Empty = a global
	// line of talk. It is what the workbench filters on, so it has to
	// survive a restart — otherwise every thread empties on relaunch.
	TaskKey string `json:"taskKey,omitempty"`
}

// BubaoChatState is the whole persisted transcript. The frontend owns the
// caps; the store re-applies them on write so a runaway payload cannot
// outgrow the in-memory contract.
type BubaoChatState struct {
	Messages   []BubaoChatMessageRow `json:"messages"`
	Archived   []BubaoChatMessageRow `json:"archived"`
	SpokenKeys []string              `json:"spokenKeys,omitempty"`
	Cleared    bool                  `json:"cleared,omitempty"`
	LastSeq    int64                 `json:"lastSeq,omitempty"`
}

// LoadBubaoChatState reads the persisted transcript back. An empty database
// is not an error: a fresh install starts from a blank conversation.
func (a *App) LoadBubaoChatState() (BubaoChatState, error) {
	path := a.bubaoChatStateDBPath()
	bubaoChatStateMu.Lock()
	state, err := a.loadBubaoChatStateLocked()
	bubaoChatStateMu.Unlock()
	if err != nil {
		return BubaoChatState{Messages: []BubaoChatMessageRow{}, Archived: []BubaoChatMessageRow{}}, err
	}
	log.Printf("[bubao] chat state load path=%q hot=%d archived=%d cleared=%v keys=%d seq=%d",
		path, len(state.Messages), len(state.Archived), state.Cleared, len(state.SpokenKeys), state.LastSeq)
	return state, nil
}

// SaveBubaoChatState replaces the whole persisted transcript. The frontend
// calls it debounced; a failed save only costs the last few hundred
// milliseconds, so the error is logged, never surfaced into the chat.
func (a *App) SaveBubaoChatState(state BubaoChatState) error {
	bubaoChatStateMu.Lock()
	defer bubaoChatStateMu.Unlock()
	if err := a.saveBubaoChatStateLocked(state); err != nil {
		// 前端把失败静默吞掉（聊天照旧活着），后端必须留一笔：
		// 「重启后记录丢了」这类现场只能靠这条日志查。
		log.Printf("[bubao] chat state save: %v", err)
		return err
	}
	return nil
}

// normalizeBubaoChatState enforces the same caps the frontend store keeps,
// so the database stays bounded even when the sender does not.
func normalizeBubaoChatState(state BubaoChatState) BubaoChatState {
	state.Messages = normalizeBubaoChatRows(state.Messages, bubaoChatPersistHotCap)
	state.Archived = normalizeBubaoChatRows(state.Archived, bubaoChatPersistArchiveCap)
	// 去重键名册照前端的 Set 语义：同键只留一条，留最早出现的那个。
	seen := make(map[string]bool, len(state.SpokenKeys))
	keys := make([]string, 0, len(state.SpokenKeys))
	for _, key := range state.SpokenKeys {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	if len(keys) > bubaoChatPersistSpokenKeysCap {
		keys = keys[len(keys)-bubaoChatPersistSpokenKeysCap:]
	}
	state.SpokenKeys = keys
	if state.LastSeq < 0 {
		state.LastSeq = 0
	}
	return state
}

func normalizeBubaoChatRows(rows []BubaoChatMessageRow, limit int) []BubaoChatMessageRow {
	out := make([]BubaoChatMessageRow, 0, len(rows))
	for _, row := range rows {
		row.Role = strings.TrimSpace(row.Role)
		if !bubaoChatKnownRoles[row.Role] {
			continue
		}
		row.Text = strings.TrimRight(row.Text, "\x00")
		row.Text = truncateBubaoChatText(row.Text)
		if row.Report != nil {
			// The report is a copy: the caller keeps its own struct.
			report := *row.Report
			report.Text = truncateBubaoChatText(report.Text)
			report.Conclusion = truncateBubaoChatText(report.Conclusion)
			report.Body = truncateBubaoChatText(report.Body)
			report.Attachments = normalizeBubaoChatAttachments(report.Attachments)
			row.Report = &report
		}
		if row.Briefing != nil {
			// The card is a copy: the caller keeps its own struct. The
			// suggestions slice is copied too — a shallow copy would truncate
			// the caller's own entries behind its back.
			briefing := *row.Briefing
			briefing.Greeting = truncateBubaoChatText(briefing.Greeting)
			suggestions := make([]BubaoProfileSuggestion, len(row.Briefing.Suggestions))
			copy(suggestions, row.Briefing.Suggestions)
			for i := range suggestions {
				suggestions[i].Title = truncateBubaoChatText(suggestions[i].Title)
				suggestions[i].Why = truncateBubaoChatText(suggestions[i].Why)
				suggestions[i].Prompt = truncateBubaoChatText(suggestions[i].Prompt)
			}
			briefing.Suggestions = suggestions
			row.Briefing = &briefing
		}
		out = append(out, row)
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// normalizeBubaoChatAttachments caps a report's file list and trims the
// file names and paths. A fresh slice, so the caller's own array and
// entries stay untouched.
func normalizeBubaoChatAttachments(attachments []BubaoAttachmentRow) []BubaoAttachmentRow {
	if len(attachments) == 0 {
		return attachments
	}
	if len(attachments) > bubaoChatPersistAttachmentsCap {
		attachments = attachments[:bubaoChatPersistAttachmentsCap]
	}
	out := make([]BubaoAttachmentRow, 0, len(attachments))
	for _, attachment := range attachments {
		attachment.Name = clipBubaoChatRunes(attachment.Name, bubaoChatPersistNameMaxRunes)
		attachment.Path = clipBubaoChatRunes(attachment.Path, bubaoChatPersistNameMaxRunes)
		out = append(out, attachment)
	}
	return out
}

// clipBubaoChatRunes bounds a string by rune count, without the ellipsis:
// a file name or path is metadata, not prose a user reads through.
func clipBubaoChatRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

// truncateBubaoChatText keeps one bubble within bounds. A long body is cut
// in the middle: the head says what happened, the tail says what came out
// of it.
func truncateBubaoChatText(text string) string {
	runes := []rune(text)
	if len(runes) <= bubaoChatPersistTextMaxRunes {
		return text
	}
	head := bubaoChatPersistTextMaxRunes / 2
	tail := bubaoChatPersistTextMaxRunes - head
	return string(runes[:head]) + "\n…（中间省略）…\n" + string(runes[len(runes)-tail:])
}
