package agent

import (
	"log"
	"strings"
)

const (
	handoffChatKeepGroups   = 4
	handoffChatThresholdPct = 40
	handoffTailTokenMax     = 8000
)

// HandoffChatThresholdPct is the chat checkpoint line. The comparison stays
// "below when before*100 < budget*threshold", so 40 fires at or above 40%.
func HandoffChatThresholdPct() int { return handoffChatThresholdPct }

// HandoffTailTokenCap is min(8000, 12% of the message budget). The budget
// floor is 4000, matching CheckpointConversation.
func HandoffTailTokenCap(budget int) int {
	if budget < 4000 {
		budget = 4000
	}
	cap := budget * 12 / 100
	if cap > handoffTailTokenMax {
		cap = handoffTailTokenMax
	}
	if cap < 1 {
		cap = 1
	}
	return cap
}

// HandoffPinnedGroupFlags marks groups that the oldest-drop must skip.
// A user whose text starts with [系统续轮] pins that group and the following
// groups until the next user. A user whose text equals keepEquals pins that
// one group. plain[i] is false when the group is not a plain string user.
func HandoffPinnedGroupFlags(roles, texts []string, plain []bool, keepEquals []string) []bool {
	n := len(roles)
	pinned := make([]bool, n)
	for i := 0; i < n; i++ {
		if i >= len(texts) || i >= len(plain) || roles[i] != "user" || !plain[i] {
			continue
		}
		text := strings.TrimSpace(texts[i])
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, SessionRoundPrefix) {
			pinned[i] = true
			for j := i + 1; j < n; j++ {
				if roles[j] == "user" {
					break
				}
				pinned[j] = true
			}
			continue
		}
		for _, eq := range keepEquals {
			if text == strings.TrimSpace(eq) {
				pinned[i] = true
				break
			}
		}
	}
	return pinned
}

// SelectHandoffKeep keeps the newest groups, at most four, whose tokens fit
// in cap. The newest group stays even when it alone exceeds cap. Pinned
// groups stay in addition to that window, including a wave that alone
// exceeds the budget.
func SelectHandoffKeep(costs []int, pinned []bool, cap int) []bool {
	n := len(costs)
	keep := make([]bool, n)
	if n == 0 {
		return keep
	}
	if cap < 1 {
		cap = 1
	}
	running := 0
	count := 0
	for i := n - 1; i >= 0 && count < handoffChatKeepGroups; i-- {
		if count >= 1 && running+costs[i] > cap {
			break
		}
		keep[i] = true
		running += costs[i]
		count++
	}
	for i := range pinned {
		if i < n && pinned[i] {
			keep[i] = true
		}
	}
	return keep
}

// LastMemoInMessages returns the last parseable memo in msgs.
func LastMemoInMessages(msgs []interface{}) (HandoffMemo, bool) {
	var found HandoffMemo
	ok := false
	for _, msg := range msgs {
		_, content := ExtractRoleContent(msg)
		if !strings.Contains(content, handoffOpen) {
			continue
		}
		parsed, parsedOK := ParseHandoffMemo(content)
		if parsedOK {
			found = parsed
			ok = true
		}
	}
	return found, ok
}

// ResolveCoveredMemo builds one memo for messages that are leaving context.
// A summary is used only when the span does not already contain a memo and
// the summary parses into a usable memo. hadPrior means the caller must not
// summarize this span again.
func ResolveCoveredMemo(msgs []interface{}, summary string, summaryOK bool) (HandoffMemo, bool) {
	prior, hadPrior := LastMemoInMessages(msgs)
	memo := MemoFromDroppedProjects(msgs, prior, false)
	if hadPrior || !summaryOK {
		return memo, hadPrior
	}
	parsed, ok := ParseHandoffMemo(summary)
	if ok && parsed.Usable() {
		return parsed, false
	}
	return memo, false
}

// NoteCoveredMemo records one outcome. fromLLM is true only when the memo
// that replaced the span parsed from the summarizer. A deterministic fill,
// including a usable one, is a fallback. keptExtra is the additional recent
// group. The log line is lengths only.
func NoteCoveredMemo(memo HandoffMemo, fromLLM, keptExtra bool) {
	if fromLLM && memo.Usable() {
		NoteHandoffApplied()
	} else {
		NoteHandoffFallback()
	}
	if keptExtra {
		NoteHandoffKeptExtraGroup()
	}
	log.Printf("[handoff-memo] %s", memo.LengthNote())
}

// CompactionRecoveryLead is the first line of the chat four-section handoff.
// The deterministic trim note uses a different sentence and is not this lead.
const CompactionRecoveryLead = "[上下文恢复] 之前的对话因长度限制被压缩为以下交接摘要。"

const compactionRecoverySummaryMark = "以下是之前模型产出的交接摘要:"

// RecoveryHandoffProgress is the old four-section body under the compaction
// recovery prefix. A memo tag means the body was already kept once, so this
// returns empty.
func RecoveryHandoffProgress(text string) string {
	if strings.Contains(text, handoffOpen) {
		return ""
	}
	i := strings.Index(text, CompactionRecoveryLead)
	if i < 0 {
		return ""
	}
	body := text[i+len(CompactionRecoveryLead):]
	if j := strings.Index(body, compactionRecoverySummaryMark); j >= 0 {
		body = body[j+len(compactionRecoverySummaryMark):]
	}
	body = strings.TrimSpace(body)
	if body == "" || !strings.Contains(body, "当前进度") {
		return ""
	}
	return body
}

func recoveryHandoffProgressFrom(msgs []interface{}) string {
	found := ""
	for _, msg := range msgs {
		_, content := ExtractRoleContent(msg)
		if progress := RecoveryHandoffProgress(content); progress != "" {
			found = progress
		}
	}
	return found
}

// PreservePriorProgress keeps a measurement that lives only in the covering
// memo. The retained progress is the capped tail, with the measurement at
// the end. The uncut prior body is not prepended, and the render cap is
// applied after the merge.
func PreservePriorProgress(memo *HandoffMemo, prior HandoffMemo) {
	if memo == nil {
		return
	}
	measurement := progressMeasurement(prior.Progress)
	if measurement == "" {
		measurement = progressMeasurement(memo.Progress)
	}
	current := strings.TrimSpace(memo.Progress)
	if measurement != "" && strings.Contains(current, measurement) && runeLen(current) <= handoffProgressRunes {
		memo.Progress = current
	} else {
		memo.Progress = capProgressKeepingMeasurement(strings.TrimSpace(current + "\n" + prior.Progress))
	}
	if HandoffTextEmpty(memo.Progress) {
		memo.Progress = ""
	}
	// A parsed summary can carry a field larger than its schema cap and still
	// pass the 5000-rune summary check. Cap those fields before the render
	// shrink, so the shrink does not have to erase progress to fit.
	memo.capFieldsToSchema()
	memo.shrinkToRenderCap()
}

// memoForCoveredSpan returns the memo for messages that are leaving context.
// fromLLM is true only when summary itself parsed into a usable memo and the
// span does not already contain one. Otherwise the deterministic fill keeps
// the prior memo, including progress that is not in the dropped slice.
func MemoForCoveredSpan(scope, dropped []interface{}, summary string, summaryOK bool) (HandoffMemo, bool) {
	prior, hadPrior := LastMemoInMessages(scope)
	if !hadPrior {
		if progress := recoveryHandoffProgressFrom(scope); progress != "" {
			prior.Progress = progress
		}
	}
	if !hadPrior && summaryOK {
		if parsed, ok := ParseHandoffMemo(summary); ok && parsed.Usable() {
			PreservePriorProgress(&parsed, prior)
			return parsed, true
		}
	}
	memo := MemoFromDroppedProjects(dropped, prior, false)
	PreservePriorProgress(&memo, prior)
	return memo, false
}

// FitHandoffPreview shrinks a memo until its block is within byteLimit.
// Shelf handles, dead ends, and file paths go first. Progress padding goes
// next, but an anchored measurement at the end stays while task and next
// can still shrink. Cuts are sized to the overflow, not one rune at a time.
func FitHandoffPreview(memo HandoffMemo, byteLimit int) string {
	if byteLimit < len(handoffOpen)+len(handoffClose)+2 {
		byteLimit = len(handoffOpen) + len(handoffClose) + 2
	}
	fitted := memo
	measurement := progressMeasurement(fitted.Progress)
	for {
		block := fitted.RenderBlock()
		over := len(block) - byteLimit
		if over <= 0 {
			return block
		}
		switch {
		case len(fitted.ShelfHandles) > 0:
			fitted.ShelfHandles = fitted.ShelfHandles[1:]
		case len(fitted.DeadEnds) > 0:
			fitted.DeadEnds = fitted.DeadEnds[1:]
		case len(fitted.FilesRead) > 0:
			fitted.FilesRead = fitted.FilesRead[1:]
		case len(fitted.FilesModified) > 0:
			fitted.FilesModified = fitted.FilesModified[1:]
		case len(fitted.FilesCreated) > 0:
			fitted.FilesCreated = fitted.FilesCreated[1:]
		default:
			if next, ok := trimHeadBytes(fitted.Progress, measurement, over); ok {
				fitted.Progress = next
				continue
			}
			if next, ok := trimHeadBytes(fitted.Task, "", over); ok {
				fitted.Task = next
				continue
			}
			if next, ok := trimTailBytes(fitted.Next, over); ok {
				fitted.Next = next
				continue
			}
			// The byte budget cannot hold the whole measurement. Shave its
			// head and keep the trailing number. Do not blank the field.
			if next, ok := trimHeadBytes(fitted.Progress, "", over); ok {
				fitted.Progress = next
				measurement = progressMeasurement(fitted.Progress)
				continue
			}
			fitted.Progress = ""
			fitted.Task = ""
			fitted.Next = ""
			return fitted.RenderBlock()
		}
	}
}

// MessageContainsOpaque reports an image block that must stay inline.
func MessageContainsOpaque(message interface{}) bool {
	return checkpointContainsOpaqueContent([]interface{}{message})
}

// EntriesHavePendingAsk is the history-entry form of ConversationHasPendingAsk.
func EntriesHavePendingAsk(entries []ConversationEntry) bool {
	msgs := make([]interface{}, len(entries))
	for i, entry := range entries {
		msgs[i] = entry.ToMessage()
	}
	return conversationHasPendingAsk(msgs)
}

// FoldHandoffUser joins the preview at previewIndex into an adjacent
// unpinned plain-string user. The pin is judged on the text before the
// fold. A system message, a [系统续轮] user, a keepEquals user, and a
// non-string content stay as they are. The preview stays its own user when
// neither neighbor can take it.
func FoldHandoffUser(messages []interface{}, previewIndex int, keepEquals []string) []interface{} {
	if previewIndex <= 0 || previewIndex >= len(messages) {
		return messages
	}
	memoText, ok := plainStringContent(messages[previewIndex])
	if !ok || !strings.Contains(memoText, handoffOpen) {
		return messages
	}
	parsed, parsedOK := ParseHandoffMemo(memoText)
	inner := ""
	if parsedOK {
		inner = parsed.Render()
	}
	prevText, prevOK := foldableUser(messages[previewIndex-1], keepEquals)
	nextText := ""
	nextOK := false
	if previewIndex+1 < len(messages) {
		nextText, nextOK = foldableUser(messages[previewIndex+1], keepEquals)
	}
	if inner == "" {
		inner = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(memoText, handoffOpen), handoffClose))
	}
	switch {
	case prevOK && nextOK:
		base := strings.TrimSpace(HandoffOutside(prevText) + "\n\n" + HandoffOutside(nextText))
		out := append([]interface{}(nil), messages...)
		out[previewIndex-1] = withPlainContent(out[previewIndex-1], ReplaceHandoffBlock(base, inner))
		return removeMessages(out, previewIndex, previewIndex+1)
	case prevOK:
		out := append([]interface{}(nil), messages...)
		out[previewIndex-1] = withPlainContent(out[previewIndex-1], ReplaceHandoffBlock(prevText, inner))
		return removeMessages(out, previewIndex)
	case nextOK:
		out := append([]interface{}(nil), messages...)
		out[previewIndex+1] = withPlainContent(out[previewIndex+1], ReplaceHandoffBlock(nextText, inner))
		return removeMessages(out, previewIndex)
	default:
		return messages
	}
}

func foldableUser(msg interface{}, keepEquals []string) (string, bool) {
	if MsgRole(msg) != "user" {
		return "", false
	}
	text, ok := plainStringContent(msg)
	if !ok {
		return "", false
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, SessionRoundPrefix) {
		return "", false
	}
	for _, eq := range keepEquals {
		if trimmed == strings.TrimSpace(eq) && trimmed != "" {
			return "", false
		}
	}
	return text, true
}

func plainStringContent(msg interface{}) (string, bool) {
	switch m := msg.(type) {
	case map[string]string:
		return m["content"], true
	case map[string]interface{}:
		text, ok := m["content"].(string)
		return text, ok
	case ConversationEntry:
		text, ok := m.Content.(string)
		return text, ok
	default:
		return "", false
	}
}

// withPlainContent returns a shallow copy of a plain-string message with its
// content updated so callers' original message maps are never mutated in place.
func withPlainContent(msg interface{}, content string) interface{} {
	switch m := msg.(type) {
	case map[string]string:
		cp := make(map[string]string, len(m))
		for k, v := range m {
			cp[k] = v
		}
		cp["content"] = content
		return cp
	case map[string]interface{}:
		cp := make(map[string]interface{}, len(m))
		for k, v := range m {
			cp[k] = v
		}
		cp["content"] = content
		return cp
	case ConversationEntry:
		m.Content = content
		return m
	default:
		return msg
	}
}

func removeMessages(messages []interface{}, indexes ...int) []interface{} {
	drop := map[int]bool{}
	for _, idx := range indexes {
		drop[idx] = true
	}
	out := make([]interface{}, 0, len(messages))
	for i, msg := range messages {
		if drop[i] {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// StripExtraHandoffMemos leaves one memo block. primary is the message that
// keeps it. Other plain-string messages lose the block and keep the rest.
func StripExtraHandoffMemos(messages []interface{}, primary int) []interface{} {
	var out []interface{}
	for i, msg := range messages {
		if i == primary {
			continue
		}
		text, ok := plainStringContent(msg)
		if !ok || !strings.Contains(text, handoffOpen) {
			continue
		}
		if out == nil {
			out = append([]interface{}(nil), messages...)
		}
		out[i] = withPlainContent(msg, HandoffOutside(text))
	}
	if out != nil {
		return out
	}
	return messages
}

// trimHistoryWithMemo is the flag-all TrimHistory. The turn and token
// triggers stay MaxConversationTurns and MaxMemoryTokenEstimate. The note
// is one memo, pins are not dropped, and a pending ask is left untouched.
func trimHistoryWithMemo(entries []ConversationEntry) []ConversationEntry {
	if EntriesHavePendingAsk(entries) {
		return entries
	}
	if len(entries) <= MaxConversationTurns && EstimateConversationEntryTokens(entries) <= MaxMemoryTokenEstimate {
		return entries
	}
	groups := BuildEntryGroups(entries)
	if len(groups) <= 1 {
		return entries
	}
	drop := handoffHistoryDrop(entries, groups)
	var dropped, kept []ConversationEntry
	for i, group := range groups {
		part := entries[group.Start:group.End]
		if drop[i] {
			dropped = append(dropped, part...)
			continue
		}
		kept = append(kept, part...)
	}
	// A plain orphan tool cannot lead the kept tail. A memo in front of it
	// breaks tool pairing, and returning the tail alone drops the covered
	// prefix. Fold those tools into the span. An opaque tool stays so an
	// image block is not discarded; there is then no valid place for the
	// memo, and the tail is returned as it was.
	dropped, kept = coverLeadingOrphanTools(dropped, kept)
	if len(dropped) == 0 || len(kept) == 0 || kept[0].Role == "tool" {
		if len(kept) == 0 {
			return entries
		}
		return kept
	}
	return prependHandoffMemo(dropped, kept)
}

// coverLeadingOrphanTools moves a leading run of non-opaque tool entries
// from kept into dropped. Those entries are covered material, not a
// transcript head. An image tool stays in kept.
func coverLeadingOrphanTools(dropped, kept []ConversationEntry) ([]ConversationEntry, []ConversationEntry) {
	for len(kept) > 0 && kept[0].Role == "tool" && !MessageContainsOpaque(kept[0].ToMessage()) {
		dropped = append(dropped, kept[0])
		kept = kept[1:]
	}
	return dropped, kept
}

func handoffHistoryDrop(entries []ConversationEntry, groups []EntryGroup) []bool {
	pinned := entryGroupPins(entries, groups, nil)
	drop := make([]bool, len(groups))
	for {
		var kept []ConversationEntry
		keptGroups := 0
		for i, group := range groups {
			if drop[i] {
				continue
			}
			keptGroups++
			kept = append(kept, entries[group.Start:group.End]...)
		}
		overTurns := len(kept) > MaxConversationTurns
		overTokens := EstimateConversationEntryTokens(kept) > MaxMemoryTokenEstimate
		if !overTurns && !overTokens {
			return drop
		}
		idx := -1
		for i := range groups {
			if !drop[i] && !pinned[i] {
				idx = i
				break
			}
		}
		if idx < 0 || keptGroups <= 1 {
			return drop
		}
		drop[idx] = true
	}
}

func entryGroupPins(entries []ConversationEntry, groups []EntryGroup, keepEquals []string) []bool {
	n := len(groups)
	roles := make([]string, n)
	texts := make([]string, n)
	plain := make([]bool, n)
	pinned := make([]bool, n)
	for i, group := range groups {
		if group.Start < 0 || group.End > len(entries) || group.Start >= group.End {
			continue
		}
		entry := entries[group.Start]
		roles[i] = entry.Role
		if text, ok := entry.Content.(string); ok && entry.Role == "user" {
			texts[i] = text
			plain[i] = true
		}
		for j := group.Start; j < group.End; j++ {
			if MessageContainsOpaque(entries[j].ToMessage()) {
				pinned[i] = true
			}
		}
	}
	for i, on := range HandoffPinnedGroupFlags(roles, texts, plain, keepEquals) {
		if on {
			pinned[i] = true
		}
	}
	return pinned
}

func prependHandoffMemo(dropped, kept []ConversationEntry) []ConversationEntry {
	scope := append(entriesToMessages(dropped), entriesToMessages(kept)...)
	memo, fromLLM := MemoForCoveredSpan(scope, entriesToMessages(dropped), "", false)
	keptExtra := false
	if !memo.Usable() {
		extra := newestEntryGroup(dropped)
		// Restoring a plain orphan tool would put it back at the head.
		if len(extra) > 0 && extra[0].Role == "tool" && !MessageContainsOpaque(extra[0].ToMessage()) {
			extra = nil
		}
		if len(extra) > 0 && len(extra) < len(dropped) {
			dropped = dropped[:len(dropped)-len(extra)]
			kept = append(append([]ConversationEntry{}, extra...), kept...)
			keptExtra = true
			scope = append(entriesToMessages(dropped), entriesToMessages(kept)...)
			memo, fromLLM = MemoForCoveredSpan(scope, entriesToMessages(dropped), "", false)
		} else if len(extra) > 0 && len(dropped) == len(extra) {
			NoteCoveredMemo(memo, false, true)
			return append(append([]ConversationEntry{}, extra...), kept...)
		}
	}
	NoteCoveredMemo(memo, fromLLM, keptExtra)
	if !memo.Usable() {
		return kept
	}
	for i := range kept {
		text, ok := kept[i].Content.(string)
		if !ok || !strings.Contains(text, handoffOpen) {
			continue
		}
		kept[i].Content = ReplaceHandoffBlock(text, memo.Render())
		return kept
	}
	block := memo.RenderBlock()
	if len(kept) > 0 {
		if text, ok := kept[0].Content.(string); ok && kept[0].Role == "user" {
			if _, fold := foldableUser(kept[0].ToMessage(), nil); fold {
				kept[0].Content = ReplaceHandoffBlock(text, memo.Render())
				return kept
			}
		}
	}
	handoff := ConversationEntry{Role: "user", Content: block}
	return append([]ConversationEntry{handoff}, kept...)
}

func historyHandoffMemoEntry(dropped []ConversationEntry) ConversationEntry {
	if len(dropped) == 0 {
		return ConversationEntry{}
	}
	memo, _ := ResolveCoveredMemo(entriesToMessages(dropped), "", false)
	if !memo.Usable() {
		return ConversationEntry{}
	}
	return ConversationEntry{Role: "user", Content: memo.RenderBlock()}
}

func newestEntryGroup(entries []ConversationEntry) []ConversationEntry {
	groups := BuildEntryGroups(entries)
	if len(groups) == 0 {
		return nil
	}
	last := groups[len(groups)-1]
	if last.Start < 0 || last.End > len(entries) || last.Start >= last.End {
		return nil
	}
	return entries[last.Start:last.End]
}

func entriesToMessages(entries []ConversationEntry) []interface{} {
	return MessagesForHandoff(entries)
}

// MessagesForHandoff is the memo-filler view of history. ToMessage stays the
// model payload and does not carry the host tool outcome. This copy does,
// so a covered span can tell a real failure from a body that merely says
// "error".
func MessagesForHandoff(entries []ConversationEntry) []interface{} {
	msgs := make([]interface{}, len(entries))
	for i, entry := range entries {
		msgs[i] = messageForHandoff(entry)
	}
	return msgs
}

func messageForHandoff(entry ConversationEntry) interface{} {
	msg := entry.ToMessage()
	typed, ok := msg.(map[string]interface{})
	if !ok || entry.Role != "tool" {
		return msg
	}
	if name := strings.TrimSpace(entry.ToolName); name != "" {
		if existing, _ := typed["name"].(string); strings.TrimSpace(existing) == "" {
			typed["name"] = name
		}
	}
	if outcome := strings.TrimSpace(entry.ToolOutcome); outcome != "" {
		typed["tool_outcome"] = outcome
	}
	return typed
}

// trimConversationHandoff replaces the covered prefix of a loop transcript
// with one memo. msgBudget is the message budget already computed by
// TrimConversation. The live tail is four groups inside the tail cap, plus
// pins. The Chinese omission note is not used.
func trimConversationHandoff(msgs []interface{}, msgBudget int, summarize func(string) string) []interface{} {
	if len(msgs) <= 1 {
		return msgs
	}
	systemCount := 0
	if MsgRole(msgs[0]) == "system" {
		systemCount = 1
	}
	tail := msgs[systemCount:]
	groups, inlineOK := buildCheckpointGroups(tail)
	if len(groups) <= 1 {
		return msgs
	}
	costs := make([]int, len(groups))
	for i, group := range groups {
		for j := group.Start; j < group.End && j < len(tail); j++ {
			costs[i] += estimateCheckpointMessageTokens(tail[j])
		}
	}
	budget := msgBudget
	if budget < 4000 {
		budget = 4000
	}
	n := len(groups)
	roles := make([]string, n)
	texts := make([]string, n)
	plain := make([]bool, n)
	pinned := make([]bool, n)
	for i, group := range groups {
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		msgs := tail[group.Start:group.End]
		roles[i] = MsgRole(msgs[0])
		if text, ok := plainStringContent(msgs[0]); ok && roles[i] == "user" {
			texts[i] = text
			plain[i] = true
		}
		if checkpointContainsOpaqueContent(msgs) {
			pinned[i] = true
		}
	}
	for i, on := range HandoffPinnedGroupFlags(roles, texts, plain, nil) {
		if on {
			pinned[i] = true
		}
	}
	keep := SelectHandoffKeep(costs, pinned, HandoffTailTokenCap(budget))
	drop := make([]bool, n)
	for i, group := range groups {
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		part := tail[group.Start:group.End]
		if checkpointContainsOpaqueContent(part) {
			continue
		}
		broken := i < len(inlineOK) && !inlineOK[i]
		if (broken && !pinned[i]) || !keep[i] {
			drop[i] = true
		}
	}
	dropped := collectCheckpointDropped(tail, groups, drop)
	if len(dropped) == 0 {
		return msgs
	}
	summary := ""
	summaryOK := false
	_, hadPrior := LastMemoInMessages(tail)
	if summarize != nil && !hadPrior {
		if input := droppedMessagesForSummary(dropped); input != "" {
			summary = summarize(input)
			summaryOK = summaryAccepted(summary)
		}
	}
	memo, fromLLM := MemoForCoveredSpan(tail, dropped, summary, summaryOK)
	keptExtra := false
	if !memo.Usable() {
		for i := n - 1; i >= 0; i-- {
			if !drop[i] {
				continue
			}
			group := groups[i]
			part := tail[group.Start:group.End]
			if checkpointContainsOpaqueContent(part) || (i < len(inlineOK) && !inlineOK[i]) {
				continue
			}
			drop[i] = false
			keptExtra = true
			break
		}
		dropped = collectCheckpointDropped(tail, groups, drop)
		memo, fromLLM = MemoForCoveredSpan(tail, dropped, "", false)
	}
	NoteCoveredMemo(memo, fromLLM, keptExtra)
	content := ""
	if memo.Usable() {
		content = memo.RenderBlock()
	}
	hasKeptMemo := false
	if content != "" {
		for i, group := range groups {
			if i < len(drop) && drop[i] {
				continue
			}
			if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
				continue
			}
			if _, ok := LastMemoInMessages(tail[group.Start:group.End]); ok {
				hasKeptMemo = true
				break
			}
		}
	}
	next := make([]interface{}, 0, len(msgs))
	if systemCount == 1 {
		next = append(next, msgs[0])
	}
	inserted := false
	replaced := false
	for i, group := range groups {
		if i < len(drop) && drop[i] {
			if !hasKeptMemo && !inserted && content != "" {
				next = append(next, map[string]string{"role": "user", "content": content})
				inserted = true
			}
			continue
		}
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		part := tail[group.Start:group.End]
		if hasKeptMemo && !replaced {
			for j, msg := range part {
				text, ok := plainStringContent(msg)
				if !ok || !strings.Contains(text, handoffOpen) {
					continue
				}
				copied := append([]interface{}(nil), part...)
				copied[j] = withPlainContent(msg, ReplaceHandoffBlock(text, memo.Render()))
				part = copied
				replaced = true
				break
			}
		}
		next = append(next, part...)
	}
	if content != "" {
		if !hasKeptMemo {
			if idx := indexOfExactContent(next, content); idx >= 0 {
				next = FoldHandoffUser(next, idx, nil)
			}
		}
		primary := -1
		for i, msg := range next {
			text, ok := plainStringContent(msg)
			if ok && strings.Contains(text, handoffOpen) {
				primary = i
				break
			}
		}
		if primary >= 0 {
			next = StripExtraHandoffMemos(next, primary)
		}
	}
	return next
}

func conversationHasToolLoop(msgs []interface{}) bool {
	for _, msg := range msgs {
		if MsgRole(msg) == "tool" || MsgHasToolCalls(msg) {
			return true
		}
	}
	return false
}

func indexOfExactContent(messages []interface{}, content string) int {
	for i, msg := range messages {
		text, ok := plainStringContent(msg)
		if ok && text == content {
			return i
		}
	}
	return -1
}
