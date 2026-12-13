package botmgmt

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// convPreviewMax is how much of a message the robot list shows. The list is
// a summary, not a transcript: a long answer is cut with an ellipsis.
const convPreviewMax = 160

// BotOverviewItem is the last line of one robot: enough for the list to
// show what was said and to tell whether the person has read it.
//
// Seq is the display sequence of that line (the number the message keeps
// when it is edited), so the same number can be compared with the one the
// conversation poll hands out. It only moves when a new message arrives.
type BotOverviewItem struct {
	BotID string `json:"bot_id"`
	Seq   int64  `json:"seq"`
	At    string `json:"at"`
	Role  string `json:"role,omitempty"`
	Text  string `json:"text,omitempty"`
}

// BotOverview is every robot of this person with its last message. The
// robot list reads it to show "who spoke last" and to mark the robots the
// person has not looked at yet.
//
// Head is the journal head. A client that sends it back with after= waits
// for the journal to move instead of asking again in a loop.
type BotOverview struct {
	Items []BotOverviewItem `json:"items"`
	Head  int64             `json:"head"`
	// Reset means the client was holding a cursor this journal does not
	// have (a hub that lost its journal). The client starts over.
	Reset bool `json:"reset,omitempty"`
}

// convOverviewData is the readable part of a journal entry. The hub keeps
// the entries opaque, so only the fields the list needs are named here.
type convOverviewData struct {
	Role       string `json:"role"`
	Kind       string `json:"kind"`
	Content    string `json:"content"`
	Text       string `json:"text"`
	ToolName   string `json:"tool_name"`
	ToolName2  string `json:"toolName"`
	ToolCalls  any    `json:"toolCalls"`
	ToolCalls2 any    `json:"tool_calls"`
}

// convOverviewText pulls the readable line out of an entry. A tool row is
// not a line of the conversation, so it is left out of the preview.
func convOverviewText(e ConversationEntry) (role string, text string, ok bool) {
	if e.Kind != convKindMessage {
		return "", "", false
	}
	if len(e.Data) == 0 {
		return "", "", false
	}
	var data convOverviewData
	if err := json.Unmarshal(e.Data, &data); err != nil {
		return "", "", false
	}
	if data.Role == "tool" || data.Kind == "tool" || data.ToolName != "" || data.ToolName2 != "" || data.ToolCalls != nil || data.ToolCalls2 != nil {
		return "", "", false
	}
	text = data.Content
	if text == "" {
		text = data.Text
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", false
	}
	return data.Role, text, true
}

// convPreviewText cuts a message down to a line for the list.
func convPreviewText(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= convPreviewMax {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[:convPreviewMax])) + "…"
}

// convOverviewItems picks the last message of every robot this person
// owns. The newest line wins by display sequence, so an edited message
// keeps its place and still shows its new text.
func (s *Service) convOverviewItems(rec *record, userID string, lg *convLog) []BotOverviewItem {
	type preview struct {
		item BotOverviewItem
		seq  int64
	}
	best := map[string]preview{}
	for _, e := range lg.entries {
		if !s.ownedBot(rec, userID, e.BotID) {
			continue
		}
		role, text, ok := convOverviewText(e)
		if !ok {
			continue
		}
		seq := convDisplaySeq(e)
		cur, seen := best[e.BotID]
		if seen && seq <= cur.seq {
			continue
		}
		best[e.BotID] = preview{
			item: BotOverviewItem{BotID: e.BotID, Seq: seq, At: e.At, Role: role, Text: convPreviewText(text)},
			seq:  seq,
		}
	}
	items := make([]BotOverviewItem, 0, len(best))
	for _, p := range best {
		items = append(items, p.item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Seq != items[j].Seq {
			return items[i].Seq < items[j].Seq
		}
		return items[i].BotID < items[j].BotID
	})
	return items
}

// ReadBotOverview returns the last message of every robot of this person.
//
// after is the journal head the client already knows. When the journal has
// not moved since then and wait is positive, the call holds until a message
// is written or the wait runs out, the same way the conversation poll does.
// The client then asks again with the new head.
func (s *Service) ReadBotOverview(ctx context.Context, tenantID, userID string, after int64, wait time.Duration) (BotOverview, error) {
	if s == nil {
		return BotOverview{}, ErrSettingsUnavailable
	}
	userID = strings.TrimSpace(userID)
	if wait > convWaitMax {
		wait = convWaitMax
	}
	if wait < 0 {
		wait = 0
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return BotOverview{}, err
	}
	deadline := time.Now().Add(wait)
	h := s.conv()
	for {
		h.mu.Lock()
		lg, err := s.convLogLocked(ctx, h, tenantID, userID)
		if err != nil {
			h.mu.Unlock()
			return BotOverview{}, err
		}
		head := lg.head
		reset := after > head
		if reset {
			after = 0
		}
		items := s.convOverviewItems(&rec, userID, lg)
		wake := lg.wake
		h.mu.Unlock()
		// 日志动过了就立刻回；没动就挂住，等有人写新消息。
		// （第一次来时 after=0：日志是空的也一样等，反正没什么可显示。）
		if reset || head > after || wait <= 0 || !time.Now().Before(deadline) {
			return BotOverview{Items: items, Head: head, Reset: reset}, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return BotOverview{Items: items, Head: head}, nil
		}
		timer := time.NewTimer(left)
		select {
		case <-ctx.Done():
			timer.Stop()
			return BotOverview{Items: items, Head: head}, nil
		case <-timer.C:
		case <-wake:
			timer.Stop()
		}
	}
}