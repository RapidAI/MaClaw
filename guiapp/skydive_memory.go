package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Bounded in-memory decision memory (B3), diagnostic ring (C3) and the
// escalate hand-back helper (C2). None of these persist user text: typed text
// is never stored, screen text is never copied, and the diagnostic ring only
// carries structured fields.

const (
	// Storage keeps 12 beats so the prompt can degrade older ones to a
	// tool-name summary instead of dropping them outright (A9). Only the
	// newest skydiveRecentBeatsPromptMax beats are shown in full.
	skydiveRecentBeatsMax         = 12
	skydiveRecentBeatsPromptMax   = 6
	skydiveRecentSigsMax          = 6
	skydiveRecentBeatTextMaxRunes = 80
	skydiveRecentBeatsPromptRunes = 360
	skydiveFailedSigsMax          = 32
	skydiveDiagRingMax            = 64
)

type skydiveBeatRecord struct {
	TS          time.Time
	Source      string
	Utterance   string
	Tool        string
	ArgKeys     string
	TextLen     int
	ResultOK    bool
	DiffRatio   float64
	ChangedRect string
}

type skydiveDiagEntry struct {
	TS             string   `json:"ts"`
	Source         string   `json:"source,omitempty"`
	Phase          string   `json:"phase,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	DiffRatio      float64  `json:"diff_ratio"`
	ModelMs        int64    `json:"model_ms"`
	ImageIncluded  bool     `json:"image_included"`
	DropReason     string   `json:"image_dropped_reason,omitempty"`
	Tool           string   `json:"tool,omitempty"`
	ArgKeys        []string `json:"arg_keys,omitempty"`
	TextLen        int      `json:"text_len,omitempty"`
	ArgHash        string   `json:"arg_hash,omitempty"`
	ResultOK       bool     `json:"result_ok"`
	PartialTextLen int      `json:"partial_text_len,omitempty"`
	CheckVerdict   string   `json:"check_verdict,omitempty"`
	ChangedRect    string   `json:"changed_rect,omitempty"`

	// A1/A2/A7 metric fields. They carry no raw text: only counts,
	// durations and the small closed vocabularies the plan's indicators
	// are computed from. OnsetAt and FirstCaptionMs are RELATIVE
	// milliseconds (the front-end performance clock) and must never be
	// mixed with the absolute TS of the other fields.
	Actions        int     `json:"actions,omitempty"`
	Effect         string  `json:"effect,omitempty"`
	LocalHit       bool    `json:"local_hit,omitempty"`
	HumanIdleMs    int64   `json:"human_idle_ms,omitempty"`
	Disposition    string  `json:"disposition,omitempty"`
	OnsetAt        int64   `json:"onset_at,omitempty"`
	FirstCaptionMs int64   `json:"first_caption_ms,omitempty"`
	EndpointSource string  `json:"endpoint_source,omitempty"`
	DecodeCount    int     `json:"decode_count,omitempty"`
	DecodeMs       int64   `json:"decode_ms,omitempty"`
	DecodeAudioSec float64 `json:"decode_audio_sec,omitempty"`

	// M4/M5: measured dispatch duration, fresh-frame confirm duration
	// and the session-end outcome. Durations are int64 milliseconds;
	// zero means not measured (timing disabled or no capture).
	DispatchMs int64  `json:"dispatch_ms,omitempty"`
	ConfirmMs  int64  `json:"confirm_ms,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	// M2: watch-list sizes around a cleanup call; counts only, never
	// the item text.
	WatchItemsBefore int `json:"watch_items_before,omitempty"`
	WatchItemsAfter  int `json:"watch_items_after,omitempty"`
	// N5: marks a beat/zoom diagnostic entry that used local screenshot zoom.
	ZoomUsed bool `json:"zoom_used,omitempty"`
	// SC5: SkyCUA-inspired dual-speed observability (structured enums only).
	SpeedMode    string `json:"speed_mode,omitempty"`
	RescueReason string `json:"rescue_reason,omitempty"`
	PlanActive   bool   `json:"plan_active,omitempty"`
}

// skydiveRectString renders a nonzero changed rect as "x,y,w,h" for the
// frame metadata, diagnostic ring and bounded decision memory. Coordinates
// only: no pixels and no screen text.
func skydiveRectString(r skydiveRect) string {
	if r.W <= 0 || r.H <= 0 {
		return ""
	}
	return fmt.Sprintf("%d,%d,%d,%d", r.X, r.Y, r.W, r.H)
}

func skydiveTruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

func skydiveOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func skydiveParseReason(raw string) string {
	s := skydiveOneLine(redactCredentialText(strings.TrimSpace(raw)))
	return skydiveTruncateRunes(s, 120)
}

func skydiveArgKeysList(args map[string]interface{}) []string {
	if len(args) == 0 {
		return nil
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func skydiveArgKeysSummary(args map[string]interface{}) string {
	return strings.Join(skydiveArgKeysList(args), ",")
}

func skydiveArgTextLen(args map[string]interface{}) int {
	if args == nil {
		return 0
	}
	if s, ok := args["text"].(string); ok {
		return utf8.RuneCountInString(s)
	}
	return 0
}

// skydiveArgHash hashes only non-text arguments. A typed value is never
// hashed: a short password's digest can be dictionary-guessed.
func skydiveArgHash(args map[string]interface{}) string {
	if len(args) == 0 {
		return ""
	}
	filtered := map[string]interface{}{}
	for k, v := range args {
		if strings.EqualFold(k, "text") {
			continue
		}
		filtered[k] = v
	}
	if len(filtered) == 0 {
		return ""
	}
	raw, err := json.Marshal(filtered)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func skydiveCappedAppend[T any](list []T, item T, max int) []T {
	list = append(list, item)
	if extra := len(list) - max; extra > 0 {
		copy(list, list[extra:])
		var zero T
		for i := max; i < len(list); i++ {
			list[i] = zero
		}
		list = list[:max]
	}
	return list
}

func skydiveResetMemoryLocked() {
	skydiveRT.recentBeats = nil
	skydiveRT.recentSigs = nil
	skydiveRT.failedSigs = map[string]int{}
	skydiveRT.escalated = false
	skydiveRT.noEffectSigs = map[string]int{}
	skydiveRT.noEffectStreak = 0
	skydiveRT.lastNoEffect = false
	skydiveRT.lastOutcome = ""
	skydiveClearWatchItemsLocked()
	skydiveRT.scrollBlockedDir = ""
	skydiveRT.scrollBlockedRoot = 0
	skydiveRT.scrollBlockedFrame = skydiveFrame{}
	skydiveRT.scrollBlockedUntil = time.Time{}
	skydiveRT.protectedFrameNotified = false
	skydiveRT.userSpeaking = false
	skydiveRT.speakingSince = time.Time{}
	skydiveRT.lastFinalSeq = 0
	skydiveRT.lastModelErrAt = time.Time{}
	skydiveResetDualSpeedLocked()
}

// skydiveRecordBeatOutcome stores one dispatched action in the bounded
// memory, updates the repeat/failure bookkeeping and writes a commit entry to
// the diagnostic ring. It never stores the raw argument map, typed text, or
// the handler output: tool output can carry window titles/labels or other
// screen text, which must not enter recentBeats, prompts or escalation text.
func skydiveRecordBeatOutcome(source, utterance string, call skydiveToolCall, _ string, ok bool) {
	if strings.TrimSpace(source) == "" {
		source = skydiveSourceWake
	}
	sig := skydiveActionSig(call)
	keys := skydiveArgKeysList(call.Args)
	textLen := skydiveArgTextLen(call.Args)
	rec := skydiveBeatRecord{
		TS:        skydiveNowFn(),
		Source:    source,
		Utterance: skydiveTruncateRunes(skydiveOneLine(redactCredentialText(strings.TrimSpace(utterance))), skydiveRecentBeatTextMaxRunes),
		Tool:      call.Tool,
		ArgKeys:   strings.Join(keys, ","),
		TextLen:   textLen,
		ResultOK:  ok,
	}
	skydiveRT.mu.Lock()
	if strings.TrimSpace(rec.Utterance) == "" {
		rec.Utterance = skydiveTruncateRunes(skydiveOneLine(redactCredentialText(strings.TrimSpace(skydiveRT.utterance))), skydiveRecentBeatTextMaxRunes)
	}
	rec.DiffRatio = skydiveRT.lastDiffRatio
	rec.ChangedRect = skydiveRectString(skydiveRT.lastChangedRect)
	skydiveRT.recentBeats = skydiveCappedAppend(skydiveRT.recentBeats, rec, skydiveRecentBeatsMax)
	if sig != "" {
		if ok {
			skydiveRT.recentSigs = skydiveCappedAppend(skydiveRT.recentSigs, sig, skydiveRecentSigsMax)
			delete(skydiveRT.failedSigs, sig)
		} else {
			if skydiveRT.failedSigs == nil {
				skydiveRT.failedSigs = map[string]int{}
			}
			if _, exists := skydiveRT.failedSigs[sig]; !exists && len(skydiveRT.failedSigs) >= skydiveFailedSigsMax {
				skydiveRT.failedSigs = map[string]int{}
			}
			skydiveRT.failedSigs[sig]++
		}
	}
	// M4: take the dispatch duration measured around the dispatch and
	// clear it, so a stale value never leaks into the next entry.
	dispatchMs := skydiveRT.lastDispatchMs
	skydiveRT.lastDispatchMs = 0
	skydiveRT.mu.Unlock()
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:      "commit",
		Source:     source,
		Tool:       call.Tool,
		ArgKeys:    keys,
		TextLen:    textLen,
		ArgHash:    skydiveArgHash(call.Args),
		ResultOK:   ok,
		DispatchMs: dispatchMs,
	})
}

// skydiveRepeatedFailedSig reports a signature that already failed twice in a
// row. The commit gate refuses it with reason repeat_failed.
func skydiveRepeatedFailedSig(sig string) bool {
	if sig == "" {
		return false
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.failedSigs[sig] >= 2
}

func skydiveRecentBeatLine(i int, rec skydiveBeatRecord) string {
	status := "成功"
	if !rec.ResultOK {
		status = "失败"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d. [%s] %s", i+1, rec.Source, rec.Tool)
	if rec.ArgKeys != "" {
		b.WriteString("(")
		b.WriteString(rec.ArgKeys)
		if rec.TextLen > 0 {
			fmt.Fprintf(&b, "; 文本%d字", rec.TextLen)
		}
		b.WriteString(")")
	} else if rec.TextLen > 0 {
		fmt.Fprintf(&b, "(文本%d字)", rec.TextLen)
	}
	b.WriteString(" → ")
	b.WriteString(status)
	if rec.Utterance != "" {
		b.WriteString("；操作者说：")
		b.WriteString(skydiveTruncateRunes(rec.Utterance, 32))
	}
	return skydiveTruncateRunes(b.String(), 76)
}

// skydiveGoalEnabled reports whether the goal sentence enters the prompt
// (A9). MACLAW_SKYDIVE_GOAL=off rolls back to beats-only prompts.
func skydiveGoalEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_GOAL")), "off")
}

// skydiveDegradedBeatsLine compresses beats older than the full-display
// window into one tool-name-only summary: action shape, never arguments
// or the operator's words. Only successful beats qualify; at most four
// distinct tool names, newest first in display order.
func skydiveDegradedBeatsLine(older []skydiveBeatRecord) string {
	seen := map[string]bool{}
	var names []string
	for i := len(older) - 1; i >= 0 && len(names) < 4; i-- {
		if !older[i].ResultOK || older[i].Tool == "" || seen[older[i].Tool] {
			continue
		}
		seen[older[i].Tool] = true
		names = append(names, older[i].Tool)
	}
	if len(names) == 0 {
		return ""
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return "更早做过：" + strings.Join(names, "、")
}

// skydiveRecentBeatsPrompt builds the bounded "最近几步" prompt block.
// The goal sentence (A9) leads it, the newest few beats follow in full,
// and older successful beats degrade to a tool-name-only line. Every part
// counts toward the same 360-rune budget. Lines are structured summaries:
// no screen text and no typed text ever enters it.
func skydiveRecentBeatsPromptInner() string {
	skydiveRT.mu.Lock()
	beats := append([]skydiveBeatRecord(nil), skydiveRT.recentBeats...)
	noEffect := skydiveRT.lastNoEffect
	goal := skydiveRT.goal
	skydiveRT.mu.Unlock()
	header := "\n最近几步（结构化摘要，只供参考，不要重复已失败的动作）：\n"
	used := utf8.RuneCountInString(header)
	var parts []string
	goalOnly := false
	if skydiveGoalEnabled() && strings.TrimSpace(goal) != "" {
		line := "本轮目标：" + skydiveTruncateRunes(strings.TrimSpace(goal), 200)
		if n := utf8.RuneCountInString(line) + 1; used+n <= skydiveRecentBeatsPromptRunes {
			parts = append(parts, line)
			used += n
			goalOnly = len(beats) == 0
		}
	}
	// A2: tell the model the last action left the screen unchanged, so it
	// changes approach instead of re-issuing the same input. The fact
	// counts toward the same 360-rune budget as the beat lines.
	const noEffectFact = "上一个动作之后画面没有可见变化，请换一种方式。"
	if noEffect && used+utf8.RuneCountInString(noEffectFact)+1 <= skydiveRecentBeatsPromptRunes {
		parts = append(parts, noEffectFact)
		used += utf8.RuneCountInString(noEffectFact) + 1
		goalOnly = false
	}
	if len(beats) == 0 {
		if len(parts) == 0 {
			return ""
		}
		if goalOnly {
			// The goal alone needs no "最近几步" header.
			return parts[0]
		}
		return header + strings.Join(parts, "\n")
	}
	full := beats
	var older []skydiveBeatRecord
	if len(beats) > skydiveRecentBeatsPromptMax {
		older = beats[:len(beats)-skydiveRecentBeatsPromptMax]
		full = beats[len(beats)-skydiveRecentBeatsPromptMax:]
	}
	var lines []string
	for i, rec := range full {
		line := skydiveRecentBeatLine(i, rec)
		n := utf8.RuneCountInString(line) + 1
		if used+n > skydiveRecentBeatsPromptRunes && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		used += n
	}
	parts = append(parts, lines...)
	if degraded := skydiveDegradedBeatsLine(older); degraded != "" &&
		used+utf8.RuneCountInString(degraded)+1 <= skydiveRecentBeatsPromptRunes {
		parts = append(parts, degraded)
	}
	if len(parts) == 0 {
		return ""
	}
	return header + strings.Join(parts, "\n")
}

func skydiveRecentBeatsSummary() string {
	skydiveRT.mu.Lock()
	beats := append([]skydiveBeatRecord(nil), skydiveRT.recentBeats...)
	skydiveRT.mu.Unlock()
	if len(beats) == 0 {
		return ""
	}
	lines := make([]string, 0, len(beats))
	for i, rec := range beats {
		lines = append(lines, skydiveRecentBeatLine(i, rec))
	}
	return strings.Join(lines, "\n")
}

func skydiveCurrentDiffRatio() float64 {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.lastDiffRatio
}

func skydiveCurrentImageDropReason() string {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.imageDropReason
}

// skydiveDiagTimingEnabled gates the M4 backfill (dispatch/confirm
// durations and fresh_frame entries). The ring itself is unaffected.
func skydiveDiagTimingEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_DIAG_TIMING")), "off")
}

// skydiveDiagRecord appends one entry to the in-memory ring (capacity 64,
// evicting the oldest; Arm/Disarm do not clear it) and, only when
// MACLAW_SKYDIVE_DIAG_DIR is set, appends one JSON line there. Default is
// memory only: no directory is created.
func skydiveDiagRecord(entry skydiveDiagEntry) {
	if entry.TS == "" {
		entry.TS = skydiveNowFn().Format(time.RFC3339Nano)
	}
	skydiveRT.mu.Lock()
	skydiveRT.diagRing = skydiveCappedAppend(skydiveRT.diagRing, entry, skydiveDiagRingMax)
	skydiveRT.mu.Unlock()
	dir := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_DIAG_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "skydive-diag.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()
}

// SkydiveDiagnostics returns a memory snapshot of the diagnostic ring. It is
// read-only and never contains screenshots, screen text, typed text or raw
// tool arguments.
func (a *App) SkydiveDiagnostics() map[string]any {
	skydiveRT.mu.Lock()
	entries := append([]skydiveDiagEntry(nil), skydiveRT.diagRing...)
	lastOutcome := skydiveRT.lastOutcome
	var latest *skydiveFrame
	frameCount := len(skydiveRT.frames)
	if frameCount > 0 {
		fr := skydiveRT.frames[frameCount-1]
		latest = &fr
	}
	skydiveRT.mu.Unlock()
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"ts":                   e.TS,
			"source":               e.Source,
			"phase":                e.Phase,
			"reason":               e.Reason,
			"diff_ratio":           e.DiffRatio,
			"model_ms":             e.ModelMs,
			"image_included":       e.ImageIncluded,
			"image_dropped_reason": e.DropReason,
			"tool":                 e.Tool,
			"arg_keys":             e.ArgKeys,
			"text_len":             e.TextLen,
			"arg_hash":             e.ArgHash,
			"result_ok":            e.ResultOK,
			"partial_text_len":     e.PartialTextLen,
			"check_verdict":        e.CheckVerdict,
			"changed_rect":         e.ChangedRect,
			"actions":              e.Actions,
			"effect":               e.Effect,
			"local_hit":            e.LocalHit,
			"human_idle_ms":        e.HumanIdleMs,
			"disposition":          e.Disposition,
			"onset_at":             e.OnsetAt,
			"first_caption_ms":     e.FirstCaptionMs,
			"endpoint_source":      e.EndpointSource,
			"decode_count":         e.DecodeCount,
			"decode_ms":            e.DecodeMs,
			"decode_audio_sec":     e.DecodeAudioSec,
			"dispatch_ms":          e.DispatchMs,
			"confirm_ms":           e.ConfirmMs,
			"outcome":              e.Outcome,
			"watch_items_before":     e.WatchItemsBefore,
			"watch_items_after":      e.WatchItemsAfter,
			"zoom_used":              e.ZoomUsed,
		})
	}
	result := map[string]any{
		"capacity":     skydiveDiagRingMax,
		"count":        len(out),
		"last_outcome": lastOutcome,
		"entries":      out,
		"doctor":       skydiveDoctorForDiagnostics(a),
	}
	// B3's recent-frame thumbnail reuses the bounded frame ring; expose its
	// latest metadata here (source, time, changed rect/ratio; never pixels) so
	// the ring is read in production instead of being write-only.
	if latest != nil {
		result["latest_frame"] = map[string]any{
			"source":        latest.source,
			"at":            latest.at.Format(time.RFC3339Nano),
			"changed_ratio": latest.changedRatio,
			"changed_rect":  skydiveRectString(latest.changed),
			"frame_count":   frameCount,
		}
	}
	return result
}

// skydiveSendAssistantMessage posts the hand-back turn through the ordinary
// assistant pipeline (HostAuthored: true, mapped to the armed session's
// project path). Tests replace this seam.
var skydiveSendAssistantMessage = func(a *App, sessionKey, text string) error {
	if a == nil {
		return errors.New("skydive: app not ready")
	}
	_, err := a.SendAIAssistantMessage(AIAssistantSendRequest{
		Text:         text,
		HostAuthored: true,
		ProjectPath:  projectPathFromSessionOwnerID(sessionKey),
	})
	return err
}

func skydiveEscalationText(reason string) string {
	var b strings.Builder
	b.WriteString("Skydive 需要你接手：")
	b.WriteString(reason)
	if title := skydiveForegroundTitle(); title != "" {
		b.WriteString("\n当前前台窗口：")
		b.WriteString(title)
	}
	if summary := skydiveRecentBeatsSummary(); summary != "" {
		b.WriteString("\n最近动作：\n")
		b.WriteString(summary)
	}
	return b.String()
}

// skydiveEscalate hands the task back to the assistant. It disarms first
// (releasing the screen and microphone) and posts the turn asynchronously
// through the ordinary assistant pipeline. One sentence can escalate once.
func skydiveEscalate(a *App, reason string) bool {
	reason = skydiveParseReason(reason)
	if reason == "" {
		reason = "需要你接手这一步"
	}
	skydiveRT.mu.Lock()
	if !skydiveRT.armed || skydiveRT.escalated {
		skydiveRT.mu.Unlock()
		return false
	}
	skydiveRT.escalated = true
	key := skydiveRT.sessionKey
	skydiveRT.mu.Unlock()
	if a == nil {
		a = skydiveCurrentApp()
	}
	// Build the hand-back text before disarming: disarmCore clears the
	// bounded decision memory (recentBeats), so building it afterwards would
	// silently drop the "最近动作" summary the plan asks the assistant to see.
	text := skydiveEscalationText(reason)
	_, _ = skydiveDisarmWithReason(a, skydiveReasonEscalated)
	go func() {
		if err := skydiveSendAssistantMessage(a, key, text); err != nil {
			// The plan's C2 risk note: a failed hand-back only toasts, it is
			// never retried automatically.
			skydiveDiagRecord(skydiveDiagEntry{Phase: "escalate", Reason: "send_error"})
			if a != nil {
				a.ShowToast("Skydive：没能把问题交给助手。", "warning")
			}
		}
	}()
	return true
}
