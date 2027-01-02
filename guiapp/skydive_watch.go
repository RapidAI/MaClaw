package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// M2: proactive watch list. When the model judges a wake as "no action",
// the operator's utterance is recorded as a pending watch item so later
// wake prompts keep it in view; after a say-carrying commit a low-thought
// cleanup call prunes only the items that were just fulfilled. The list
// never gates any action: it is prompt context plus one model call.
const (
	skydiveWatchMaxItems     = 6
	skydiveWatchItemMaxRunes = 80
	skydiveWatchPromptRunes  = 120
	skydiveWatchItemTTL      = skydiveVoiceTTL
)

func skydiveWatchCleanupEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_WATCH_CLEANUP")), "off")
}

// skydiveWatchFill records the beat's snapshotted utterance as a watch
// item when the model decided not to act. Only diff-wake beats fill: voice
// and partial prompts carry no watch block, and a sentence already acted
// on by a voice/partial beat must not re-enter through a later none beat.
// The utterance and utteranceAt are snapshotted at beat start under the
// lock; re-reading skydiveRT.utterance here could pick up the next
// sentence. The actionAt guard is conservative: a preview that was later
// refused still suppresses the fill, which is safe because filling only
// adds prompt context.
func skydiveWatchFill(beat *skydiveBeat) {
	// The cleanup switch gates the whole feature, not just the cleanup
	// call: filling while cleanup is off would leave stale items in the
	// wake prompt forever.
	if !skydiveWatchCleanupEnabled() || beat == nil || beat.source != skydiveSourceWake {
		return
	}
	text := skydiveTruncateRunes(skydiveOneLine(redactCredentialText(strings.TrimSpace(beat.utterance))), skydiveWatchItemMaxRunes)
	if text == "" {
		return
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if beat.utteranceAt.IsZero() {
		return
	}
	if !skydiveRT.actionAt.IsZero() && !beat.utteranceAt.After(skydiveRT.actionAt) {
		return
	}
	for _, item := range skydiveRT.watchItems {
		if item == text {
			if skydiveRT.watchItemsAt == nil {
				skydiveRT.watchItemsAt = map[string]time.Time{}
			}
			skydiveRT.watchItemsAt[text] = skydiveNowFn()
			return
		}
	}
	skydiveRT.watchItems = append(skydiveRT.watchItems, text)
	if skydiveRT.watchItemsAt == nil {
		skydiveRT.watchItemsAt = map[string]time.Time{}
	}
	skydiveRT.watchItemsAt[text] = skydiveNowFn()
	if extra := len(skydiveRT.watchItems) - skydiveWatchMaxItems; extra > 0 {
		for _, dropped := range skydiveRT.watchItems[:extra] {
			delete(skydiveRT.watchItemsAt, dropped)
		}
		skydiveRT.watchItems = append([]string(nil), skydiveRT.watchItems[extra:]...)
	}
}

func skydivePruneExpiredWatchItemsLocked(now time.Time) {
	if len(skydiveRT.watchItems) == 0 || len(skydiveRT.watchItemsAt) == 0 {
		return
	}
	var kept []string
	for _, item := range skydiveRT.watchItems {
		if ts, ok := skydiveRT.watchItemsAt[item]; ok && !ts.IsZero() && now.Sub(ts) > skydiveWatchItemTTL {
			delete(skydiveRT.watchItemsAt, item)
			continue
		}
		kept = append(kept, item)
	}
	skydiveRT.watchItems = kept
}

func skydiveClearWatchItemsLocked() {
	skydiveRT.watchItems = nil
	skydiveRT.watchItemsAt = nil
}

// skydiveWatchItemsSnapshot returns a copy of the watch list for prompt
// and cleanup use, lazily pruning items older than skydiveWatchItemTTL.
func skydiveWatchItemsSnapshot() []string {
	now := skydiveNowFn()
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	skydivePruneExpiredWatchItemsLocked(now)
	return append([]string(nil), skydiveRT.watchItems...)
}

// skydiveWatchPromptBlock renders the pending watch items for the wake
// prompt, capped at its own rune budget. It lives in skydiveWakePrompt
// only: the check prompt reuses skydiveRecentBeatsPrompt and must not be
// polluted with watch context.
func skydiveWatchPromptBlock() string {
	if !skydiveWatchCleanupEnabled() {
		return ""
	}
	items := skydiveWatchItemsSnapshot()
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n当前监视事项（尚未履行；看到进展时继续处理）：")
	for _, item := range items {
		b.WriteString("\n- ")
		b.WriteString(item)
	}
	return skydiveTruncateRunes(b.String(), skydiveWatchPromptRunes)
}

// skydiveWatchCleanupPrompt is the independent cleanup prompt: it asks
// only which watch items the just-emitted say fulfilled. It never carries
// recent beats or the check prompt's semantics.
func skydiveWatchCleanupPrompt(items []string, say string) string {
	var b strings.Builder
	b.WriteString("你正在清理一份待履行监视事项清单。操作者刚才收到一条说明（say），请判断清单里哪些事项已被这条说明履行完毕。")
	b.WriteString("\n清单：")
	for i, item := range items {
		b.WriteString(fmt.Sprintf("\n%d. %s", i+1, item))
	}
	b.WriteString("\nsay：")
	b.WriteString(say)
	b.WriteString("\n只输出 JSON：{\"resolved_items\":[\"事项原文\"],\"remaining_active_watches\":[\"事项原文\"],\"should_keep_watching\":true}。resolved_items 只列被 say 履行的事项原文；未被履行的不要列入。")
	return b.String()
}

// skydiveWatchCleanupResult is the parsed cleanup answer. Only the
// resolved items drive the write-back; the remaining/keep fields the
// prompt also asks for are advisory and intentionally not carried here.
type skydiveWatchCleanupResult struct {
	Resolved []string
}

// parseSkydiveWatchCleanup parses a cleanup answer with its own alias
// tolerance (the cleanup JSON shape differs from the check verdict, so
// parseSkydiveCheck is not reused). First hit wins per field.
func parseSkydiveWatchCleanup(raw string) (skydiveWatchCleanupResult, bool) {
	text := strings.TrimSpace(raw)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return skydiveWatchCleanupResult{}, false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return skydiveWatchCleanupResult{}, false
	}
	var out skydiveWatchCleanupResult
	for _, key := range []string{"resolved_items", "resolved", "done_items"} {
		if list, ok := payload[key].([]any); ok {
			for _, v := range list {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
					out.Resolved = append(out.Resolved, s)
				}
			}
			break
		}
	}
	return out, true
}

// skydiveWatchCleanup runs one low-thought cleanup call after a committed
// action whose say was emitted, and prunes only the fulfilled watch items.
// Parse failures and call errors keep the list untouched; call failures
// count toward the shared model-failure backoff like the check. The call
// runs after the commit has released the inject lock and after the caption,
// still under the skydiveActorMu held by skydiveRunWakeBeat (the same as
// the beat's own skydiveCallModel and skydiveAskCheck). That is safe:
// disarm/stop take only skydiveRT.mu and cancel the actor ctx, and the
// write-back is guarded by the still-current check, mirroring
// skydiveAskCheck.
func skydiveWatchCleanup(a *App, beat *skydiveBeat, call skydiveToolCall) {
	if !skydiveWatchCleanupEnabled() || beat == nil || strings.TrimSpace(call.Say) == "" {
		return
	}
	now := skydiveNowFn()
	skydiveRT.mu.Lock()
	epochValid := skydiveRT.armed && skydiveRT.ctx != nil
	actorGen := skydiveRT.actorGen
	observeGen := skydiveRT.observeGen
	parent := skydiveRT.actorCtx
	ctx := parent
	skydivePruneExpiredWatchItemsLocked(now)
	before := append([]string(nil), skydiveRT.watchItems...)
	skydiveRT.mu.Unlock()
	if !epochValid || len(before) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prompt := skydiveWatchCleanupPrompt(before, strings.TrimSpace(call.Say))
	// The cleanup prompt needs only the items and the say; no screen text
	// or screenshot is sent on this text-only call.
	raw, _, err := skydiveAskTextModel(ctx, a, prompt, "", "", 0, 0)
	if err != nil {
		if skydiveCallFailureCounts(parent, beat, err) {
			skydiveDiagRecord(skydiveDiagEntry{Phase: "watch_cleanup", Reason: "error", CheckVerdict: "error", WatchItemsBefore: len(before), WatchItemsAfter: len(before)})
			skydiveRecordModelFailureErr(a, err)
		}
		return
	}
	result, ok := parseSkydiveWatchCleanup(raw)
	if !ok {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "watch_cleanup", Reason: "parse_failed", WatchItemsBefore: len(before), WatchItemsAfter: len(before)})
		return
	}
	skydiveRT.mu.Lock()
	stillCurrent := skydiveRT.armed && skydiveRT.actorGen == actorGen && skydiveRT.observeGen == observeGen
	if !stillCurrent {
		skydiveRT.mu.Unlock()
		return
	}
	// Only items that were in the snapshot can be removed; anything else
	// in the answer is ignored, and the list order is preserved.
	resolved := make(map[string]bool, len(result.Resolved))
	for _, item := range result.Resolved {
		resolved[item] = true
	}
	var next []string
	for _, item := range before {
		if !resolved[item] {
			next = append(next, item)
		} else if skydiveRT.watchItemsAt != nil {
			delete(skydiveRT.watchItemsAt, item)
		}
	}
	skydiveRT.watchItems = next
	after := len(next)
	skydiveRT.mu.Unlock()
	skydiveRecordModelSuccess()
	skydiveDiagRecord(skydiveDiagEntry{Phase: "watch_cleanup", CheckVerdict: "ok", WatchItemsBefore: len(before), WatchItemsAfter: after})
}
