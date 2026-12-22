package agent

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

const (
	// SessionJournalKind values ordered by snapshot priority.
	JournalKindUserNote = "user_note"
	JournalKindCmdError = "cmd_error"
	JournalKindFileEdit = "file_edit"
	JournalKindGit      = "git"
	JournalKindDecision = "decision"

	defaultJournalMaxEntries   = 256
	defaultJournalSummaryBytes = 240
	defaultSnapshotMaxBytes    = 2048
	defaultRecallMaxBytes      = 2400
	defaultRecallMaxEntries    = 5
	minRecallRRFScore          = 1.0 / 65.0
)

// JournalEntry is a compact chronological session event kept locally for
// post-compaction state snapshots and prompt-match recall.
type JournalEntry struct {
	Seq       int       `json:"seq"`
	Timestamp time.Time `json:"ts"`
	Kind      string    `json:"kind"`
	Summary   string    `json:"summary"`
	HandleID  string    `json:"handle_id,omitempty"`
}

// SessionJournal tracks key events inside a single session in memory with zero
// LLM calls. Entries are searched using toolresult.RankTexts so post-compaction
// turns can recall relevant facts without bloating short sessions.
type SessionJournal struct {
	mu        sync.Mutex
	nextSeq   int
	maxItems  int
	compacted bool
	entries   []JournalEntry
}

// NewSessionJournal creates a bounded in-memory session journal.
func NewSessionJournal(maxItems int) *SessionJournal {
	if maxItems <= 0 {
		maxItems = defaultJournalMaxEntries
	}
	return &SessionJournal{
		nextSeq:  1,
		maxItems: maxItems,
	}
}

const maxSessionJournals = 128

var (
	sessionJournalsMu sync.Mutex
	sessionJournals   = make(map[string]*SessionJournal)
	sessionJournalSeq = make(map[string]uint64)
	sessionJournalGen uint64
)

// SessionJournalFor returns the shared journal for sessionKey, creating it lazily.
// Returns nil when sessionKey is empty.
func SessionJournalFor(sessionKey string) *SessionJournal {
	key := strings.TrimSpace(sessionKey)
	if key == "" {
		return nil
	}
	sessionJournalsMu.Lock()
	defer sessionJournalsMu.Unlock()
	sessionJournalGen++
	sessionJournalSeq[key] = sessionJournalGen
	j, ok := sessionJournals[key]
	if !ok {
		if len(sessionJournals) >= maxSessionJournals {
			evictOldestSessionJournalLocked()
		}
		j = NewSessionJournal(defaultJournalMaxEntries)
		sessionJournals[key] = j
	}
	return j
}

func evictOldestSessionJournalLocked() {
	var oldestKey string
	var oldestSeq uint64
	first := true
	for k := range sessionJournals {
		seq := sessionJournalSeq[k]
		if first || seq < oldestSeq {
			first = false
			oldestKey = k
			oldestSeq = seq
		}
	}
	if oldestKey != "" {
		delete(sessionJournals, oldestKey)
		delete(sessionJournalSeq, oldestKey)
	}
}

// ClearSessionJournal removes the journal associated with sessionKey.
func ClearSessionJournal(sessionKey string) {
	key := strings.TrimSpace(sessionKey)
	if key == "" {
		return
	}
	sessionJournalsMu.Lock()
	delete(sessionJournals, key)
	delete(sessionJournalSeq, key)
	sessionJournalsMu.Unlock()
}

// Record appends a compact event to the journal and returns its sequence number.
func (j *SessionJournal) Record(kind, summary, handleID string) int {
	if j == nil {
		return 0
	}
	summary = compactJournalLine(summary, defaultJournalSummaryBytes)
	if summary == "" {
		return 0
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = JournalKindDecision
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	seq := j.nextSeq
	j.nextSeq++
	entry := JournalEntry{
		Seq:       seq,
		Timestamp: time.Now(),
		Kind:      kind,
		Summary:   summary,
		HandleID:  strings.TrimSpace(handleID),
	}
	j.entries = append(j.entries, entry)
	if len(j.entries) > j.maxItems {
		drop := len(j.entries) - j.maxItems
		j.entries = append([]JournalEntry(nil), j.entries[drop:]...)
	}
	return seq
}

// RecordEntries appends pre-extracted journal entries and optionally marks the
// journal as compacted.
func (j *SessionJournal) RecordEntries(events []JournalEntry, markCompacted bool) int {
	if j == nil {
		return 0
	}
	added := 0
	for _, ev := range events {
		if j.Record(ev.Kind, ev.Summary, ev.HandleID) > 0 {
			added++
		}
	}
	if markCompacted {
		j.mu.Lock()
		j.compacted = true
		j.mu.Unlock()
	}
	return added
}

// RecordDroppedMessages extracts key events from compacted messages and appends
// them linked to handleID, marking the journal as compacted.
func (j *SessionJournal) RecordDroppedMessages(msgs []interface{}, handleID string) int {
	if j == nil || len(msgs) == 0 {
		return 0
	}
	return j.RecordEntries(ExtractJournalEvents(msgs, handleID), true)
}

// MarkCompacted marks the session as having undergone context compaction.
func (j *SessionJournal) MarkCompacted() {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.compacted = true
	j.mu.Unlock()
}

// IsCompacted reports whether this session has been compacted at least once.
func (j *SessionJournal) IsCompacted() bool {
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.compacted
}

// Len returns the number of retained journal entries.
func (j *SessionJournal) Len() int {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.entries)
}

// FormatStateSnapshot renders a priority-tiered snapshot within maxBytes
// (default 2KB): user tasks -> errors -> file edits -> git -> decisions.
func (j *SessionJournal) FormatStateSnapshot(maxBytes int) string {
	if j == nil {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = defaultSnapshotMaxBytes
	}
	j.mu.Lock()
	if len(j.entries) == 0 {
		j.mu.Unlock()
		return ""
	}
	snapshot := append([]JournalEntry(nil), j.entries...)
	j.mu.Unlock()

	priority := []struct {
		kind  string
		label string
		limit int
	}{
		{JournalKindUserNote, "任务", 3},
		{JournalKindCmdError, "错误", 4},
		{JournalKindFileEdit, "改动", 5},
		{JournalKindGit, "Git", 3},
		{JournalKindDecision, "决定", 3},
	}

	var b strings.Builder
	b.WriteString("[session_state_snapshot]\n")
	wroteAny := false
	for _, tier := range priority {
		var picked []JournalEntry
		for i := len(snapshot) - 1; i >= 0 && len(picked) < tier.limit; i-- {
			if snapshot[i].Kind == tier.kind {
				picked = append(picked, snapshot[i])
			}
		}
		if len(picked) == 0 {
			continue
		}
		// Render oldest-to-newest inside each tier.
		for i := len(picked) - 1; i >= 0; i-- {
			line := formatJournalLine(tier.label, picked[i])
			if b.Len()+len(line)+1 > maxBytes {
				if wroteAny {
					return strings.TrimRight(b.String(), "\n")
				}
				return truncateUTF8Bytes(b.String()+line, maxBytes)
			}
			b.WriteString(line)
			b.WriteByte('\n')
			wroteAny = true
		}
	}
	if !wroteAny {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}

// Recall matches prompt against the session journal using toolresult.RankTexts
// and returns a compact excerpt block only when the session has been compacted
// and at least one entry clears the relevance threshold.
func (j *SessionJournal) Recall(prompt string, maxBytes int) string {
	if j == nil {
		return ""
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = defaultRecallMaxBytes
	}
	j.mu.Lock()
	if !j.compacted || len(j.entries) == 0 {
		j.mu.Unlock()
		return ""
	}
	entries := append([]JournalEntry(nil), j.entries...)
	j.mu.Unlock()

	texts := make([]string, len(entries))
	headings := make([]string, len(entries))
	for i, e := range entries {
		texts[i] = e.Summary
		headings[i] = e.Kind
	}
	hits := toolresult.RankTexts(texts, headings, []string{prompt}, defaultRecallMaxEntries)
	if len(hits) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("[session_journal_recall]\n")
	used := 0
	for _, h := range hits {
		if !h.ExactMatch && h.Score < minRecallRRFScore {
			continue
		}
		e := entries[h.Index]
		line := formatJournalLine(journalKindLabel(e.Kind), e)
		if b.Len()+len(line)+1 > maxBytes {
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		used++
	}
	if used == 0 {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}

// ExtractJournalEvents deterministically extracts key events from conversation
// messages without invoking any LLM.
func ExtractJournalEvents(msgs []interface{}, handleID string) []JournalEntry {
	var out []JournalEntry
	for _, msg := range msgs {
		role, content, toolCalls := inspectJournalMessage(msg)
		low := strings.ToLower(content)
		switch role {
		case "user":
			if content != "" && !strings.Contains(content, "[context_checkpoint]") && !strings.Contains(content, "[session_journal_recall]") {
				out = append(out, JournalEntry{
					Kind:     JournalKindUserNote,
					Summary:  compactJournalLine(content, defaultJournalSummaryBytes),
					HandleID: handleID,
				})
			}
		case "tool":
			if content != "" && looksLikeErrorText(low) {
				out = append(out, JournalEntry{
					Kind:     JournalKindCmdError,
					Summary:  compactJournalLine(content, defaultJournalSummaryBytes),
					HandleID: handleID,
				})
			}
		case "assistant":
			for _, tc := range toolCalls {
				nameLow := strings.ToLower(tc.name)
				switch {
				case strings.Contains(nameLow, "edit") || strings.Contains(nameLow, "write") || strings.Contains(nameLow, "patch"):
					out = append(out, JournalEntry{
						Kind:     JournalKindFileEdit,
						Summary:  compactJournalLine(tc.name+" "+tc.args, defaultJournalSummaryBytes),
						HandleID: handleID,
					})
				case strings.Contains(strings.ToLower(tc.args), "git "):
					out = append(out, JournalEntry{
						Kind:     JournalKindGit,
						Summary:  compactJournalLine(tc.name+" "+tc.args, defaultJournalSummaryBytes),
						HandleID: handleID,
					})
				}
			}
			if content != "" && (strings.Contains(low, "decided") || strings.Contains(content, "决定") || strings.Contains(content, "结论")) {
				out = append(out, JournalEntry{
					Kind:     JournalKindDecision,
					Summary:  compactJournalLine(content, defaultJournalSummaryBytes),
					HandleID: handleID,
				})
			}
		}
	}
	return out
}

type journalToolCall struct {
	name string
	args string
}

func inspectJournalMessage(msg interface{}) (role, content string, calls []journalToolCall) {
	switch m := msg.(type) {
	case map[string]string:
		return strings.ToLower(strings.TrimSpace(m["role"])), strings.TrimSpace(m["content"]), nil
	case map[string]interface{}:
		role, _ = m["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		if s, ok := m["content"].(string); ok {
			content = strings.TrimSpace(s)
		}
		if rawCalls, ok := m["tool_calls"].([]interface{}); ok {
			for _, rc := range rawCalls {
				cm, ok := rc.(map[string]interface{})
				if !ok {
					continue
				}
				fn, _ := cm["function"].(map[string]interface{})
				if fn == nil {
					continue
				}
				name, _ := fn["name"].(string)
				args, _ := fn["arguments"].(string)
				if name != "" {
					calls = append(calls, journalToolCall{name: name, args: args})
				}
			}
		}
		return role, content, calls
	default:
		return "", "", nil
	}
}

func looksLikeErrorText(low string) bool {
	for _, marker := range []string{"error:", "panic:", "fail", "fatal:", "timeout", "失败", "报错", "异常"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func journalKindLabel(kind string) string {
	switch kind {
	case JournalKindUserNote:
		return "任务"
	case JournalKindCmdError:
		return "错误"
	case JournalKindFileEdit:
		return "改动"
	case JournalKindGit:
		return "Git"
	default:
		return "决定"
	}
}

func formatJournalLine(label string, e JournalEntry) string {
	if e.HandleID != "" {
		return fmt.Sprintf("- [#%d %s | handle=%s] %s", e.Seq, label, e.HandleID, e.Summary)
	}
	return fmt.Sprintf("- [#%d %s] %s", e.Seq, label, e.Summary)
}

func compactJournalLine(s string, maxBytes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	return truncateUTF8Bytes(s, maxBytes)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "..."
}
