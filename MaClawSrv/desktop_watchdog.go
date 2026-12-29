package main

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/llmreason"
)

// Independent run watchdog (Super-agent prototype: a supervisor outside the
// worker that sees every step). The per-step guards each refuse one kind of
// bad call; the watchdog looks at the run as a whole and intervenes when it
// is looping, keeps failing, keeps being refused, has stalled, or has run
// past its budget: first a warning in the tool result, then it ends the run
// at the next step boundary with an honest first-person result, so a stuck
// run never ends silently or loops until the hard limit.

const (
	watchdogLoopWarn    = 4 // same call with the same result this many times in the window: warn
	watchdogLoopStop    = 6 // ... and stop
	watchdogLoopWindow  = 12
	watchdogErrStop     = 8 // consecutive failed steps
	watchdogRefuseStop  = 10
	watchdogSweepPeriod = time.Minute
)

// A run is not stopped by the clock while it is making real progress
// (Daniel, Nov 11 16:32: 只要在推进就可以不停，除非用户主动要求). It stops on a
// genuine stall (no measurable progress for watchdogStallAfter), a loop,
// repeated failures, the person's stop, or — only as a runaway guard — the
// very high ceilings below. All three are configurable.
var (
	watchdogStallAfter = desktopEnvMinutes("MACLAW_RUN_STALL_MINUTES", 20*time.Minute)
	watchdogMaxWall    = desktopEnvMinutes("MACLAW_RUN_MAX_MINUTES", 12*time.Hour)
	watchdogMaxSteps   = desktopEnvInt("MACLAW_RUN_MAX_STEPS", 2000, 50, 1000000)
	// watchdogWeakOnly: clicks that succeed and screens that change are
	// progress, but a run with only those (no file, goal check, log line
	// or metric) for this long is wandering, not working.
	watchdogWeakOnly = desktopEnvMinutes("MACLAW_RUN_WEAK_PROGRESS_MINUTES", time.Hour)
	// watchdogNow is the clock; tests move it.
	watchdogNow = time.Now
)

func desktopEnvMinutes(name string, def time.Duration) time.Duration {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && v > 0 {
		return time.Duration(v) * time.Minute
	}
	return def
}

type watchdogRun struct {
	started  time.Time
	lastStep time.Time
	steps    int
	sigs     []string
	errRun   int
	refused  int
	warned   map[string]bool
	stop     string // why the run is to end ("" = keep going)
	// graced: the model already had its one turn after the stop to say
	// what it reached (see desktopWatchdogVerdict).
	graced bool
	// wrote: desktop files this run wrote or edited, for the stop reply.
	wrote []string
	// ok: steps that succeeded.
	ok int
	// lastProgress is when a step last changed something measurable
	// (state, a file, a goal check, a log or metric, the screen after an
	// action); progressWhy says what. A run is stalled when it has not
	// progressed for watchdogStallAfter, whatever its age.
	lastProgress time.Time
	lastStrong   time.Time
	progressWhy  string
	progressN    int
	// stageN/stageWhy: meaningful progress the person hears about — a new
	// measured metric/epoch line or a changed goal check, not a step count,
	// a new screen or new command output.
	stageN   int
	stageWhy string
	// seen: normalized results already observed in this run.
	seen        map[string]bool
	lastMetrics string
	lastGoal    string
	lastAction  string
	lastLook    bool
	// pending: the call Before saw whose result has not been reported.
	pending  string
	inflight bool
	// still: the last few steps that changed nothing, for the stall reply.
	still []string
	// lastErr is the last step error of this run. A run that stalls while
	// the model keeps being refused has no failed tool step to show, so the
	// receipt would say "很久没有可测的进展" and hide the refusal that
	// caused it.
	lastErr string
	scope   agentruntime.Scope
}

var (
	watchdogMu    sync.Mutex
	watchdogRuns  = map[string]*watchdogRun{}
	watchdogSweep sync.Once
)

func watchdogSig(action string, args map[string]any) string {
	clean := map[string]any{}
	for k, v := range args {
		if k == "reason" || k == "note" {
			continue
		}
		clean[k] = v
	}
	raw, _ := json.Marshal(clean) // map keys are sorted
	sum := sha1.Sum(append([]byte(action+"|"), raw...))
	return hex.EncodeToString(sum[:8])
}

func watchdogGet(runID string) *watchdogRun {
	w, ok := watchdogRuns[runID]
	if !ok {
		now := watchdogNow()
		w = &watchdogRun{started: now, lastStep: now, lastProgress: now, lastStrong: now, warned: map[string]bool{}, seen: map[string]bool{}}
		watchdogRuns[runID] = w
	}
	return w
}

// desktopWatchdogBefore sees a step before it runs. It returns a warning to
// add to that step's result, or an error that refuses it.
func desktopWatchdogBefore(scope agentruntime.Scope, action string, args map[string]any) (string, error) {
	if scope.RunID == "" {
		return "", nil
	}
	watchdogSweep.Do(func() { go desktopWatchdogLoop() })
	sig := watchdogSig(action, args)
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w := watchdogGet(scope.RunID)
	w.scope = scope
	now := watchdogNow()
	if w.lastProgress.IsZero() {
		w.lastProgress = w.started
	}
	if w.lastStrong.IsZero() {
		w.lastStrong = w.started
	}
	if w.pending != "" {
		// The last call never reported a result: it moved nothing.
		watchdogPushSig(w, w.pending)
	}
	w.steps++
	w.lastStep = now
	w.pending, w.inflight = sig, true
	if action == "file_write" || action == "file_edit" || action == "deliver" {
		if p := strings.TrimSpace(desktopArg(args, "path")); p != "" && len(w.wrote) < 50 {
			seen := false
			for _, x := range w.wrote {
				seen = seen || x == p
			}
			if !seen {
				w.wrote = append(w.wrote, p)
			}
		}
	}
	// same: how often this exact call already ran in the window without
	// moving anything, plus this one. A call that keeps returning new
	// output (tailing a training log) is not a loop.
	same := 1
	for _, s := range w.sigs {
		if s == sig {
			same++
		}
	}
	switch {
	case w.stop != "":
	case same >= watchdogLoopStop:
		w.stop = "loop"
	case now.Sub(w.lastProgress) >= watchdogStallAfter, now.Sub(w.lastStrong) >= watchdogWeakOnly:
		w.stop = "stalled"
	case w.steps >= watchdogMaxSteps:
		w.stop = "steps"
	case now.Sub(w.started) >= watchdogMaxWall:
		w.stop = "wall"
	}
	if w.stop != "" {
		w.pending, w.inflight = "", false
		log.Printf("[watchdog] run=%s stop=%s steps=%d since_progress=%s", scope.RunID, w.stop, w.steps, now.Sub(w.lastProgress).Round(time.Second))
		return "", errWatchdogStop
	}
	if same >= watchdogLoopWarn && !w.warned["loop:"+sig] {
		w.warned["loop:"+sig] = true
		return "\nWATCHDOG: this exact " + action + " call has now run " + itoa(same) + " times in this run with the same result. Do not repeat it: use a different method, or end the turn and say plainly what is blocking.", nil
	}
	if idle := now.Sub(w.lastProgress); idle >= watchdogStallAfter/2 && !w.warned["stall"] {
		w.warned["stall"] = true
		return "\nWATCHDOG: nothing measurable has changed for " + itoa(int(idle.Minutes())) + " minutes (no new state, file, goal-check result, log line or screen). If the task is stuck, stop and say where and why; at " + itoa(int(watchdogStallAfter.Minutes())) + " minutes without progress this run is ended.", nil
	}
	return "", nil
}

// desktopWatchdogCredit moves the run's progress clocks forward by d: time a
// step spent queued for the screen behind another task is not a stall.
func desktopWatchdogCredit(runID string, d time.Duration) {
	if runID == "" || d <= 0 {
		return
	}
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w, ok := watchdogRuns[runID]
	if !ok {
		return
	}
	now := watchdogNow()
	shift := func(t time.Time) time.Time {
		if t = t.Add(d); t.After(now) {
			return now
		}
		return t
	}
	w.lastProgress = shift(w.lastProgress)
	w.lastStrong = shift(w.lastStrong)
	w.lastStep = shift(w.lastStep)
}

func watchdogPushSig(w *watchdogRun, sig string) {
	w.sigs = append(w.sigs, sig)
	if len(w.sigs) > watchdogLoopWindow {
		w.sigs = w.sigs[len(w.sigs)-watchdogLoopWindow:]
	}
}

// desktopWatchdogStopByUser ends a run the person stopped or cancelled: no
// further step runs, whatever progress it was making.
func desktopWatchdogStopByUser(runID string) {
	if runID == "" {
		return
	}
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w := watchdogGet(runID)
	if w.stop == "" {
		w.stop = "user"
		log.Printf("[watchdog] run=%s stop=user", runID)
	}
}

// watchdogTimeRe: clock times and dates, which change in any output and are
// not progress by themselves.
var watchdogTimeRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]?|\b\d{1,2}:\d{2}(:\d{2}(\.\d+)?)?\b|\b1[6-9]\d{8}(\d{3})?\b`)

// desktopWatchdogResult judges whether a finished step made measurable
// progress. Progress: a successful step whose result is new in this run
// (changed state), a new or changed file, a changed goal check, a new
// measured log/metric line, or a new screen right after an action.
func desktopWatchdogResult(scope agentruntime.Scope, action string, args map[string]any, out string, err error) {
	if scope.RunID == "" {
		return
	}
	action = strings.ToLower(strings.TrimSpace(action))
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w := watchdogGet(scope.RunID)
	sig := w.pending
	w.pending, w.inflight = "", false
	if sig == "" {
		sig = watchdogSig(action, args)
	}
	why, strong := "", false
	if err == nil {
		// A screenshot carries a fresh encoded image attachment even when the
		// pixels on screen are unchanged. Judge state from the textual
		// observation only; image bytes are transport noise, not progress.
		plainOut, _ := agentruntime.ExtractModelImages(out)
		norm := watchdogTimeRe.ReplaceAllString(plainOut, "#")
		sum := sha1.Sum([]byte(action + "|" + norm))
		h := hex.EncodeToString(sum[:8])
		fresh := !w.seen[h]
		if len(w.seen) < 8192 {
			w.seen[h] = true
		}
		look := desktopLookActions[action]
		switch {
		case action == "file_write" || action == "file_edit" || action == "deliver":
			ps := sha1.Sum([]byte(action + "|" + desktopArg(args, "path") + "|" + desktopArg(args, "content") + "|" + desktopArg(args, "new_text")))
			k := "w:" + hex.EncodeToString(ps[:8])
			if !w.seen[k] {
				w.seen[k] = true
				why, strong = "写出文件 "+desktopRuneHead(strings.TrimSpace(desktopArg(args, "path")), 80), true
			}
		case action == "goal_check":
			if g := strings.TrimSpace(norm); g != "" && g != w.lastGoal {
				w.lastGoal = g
				why, strong = "目标检查结果有变化", true
				w.stageN++
				w.stageWhy = why
			}
		case action == "bash" || action == "job_status":
			if m := desktopRunProgressLines(out); m != "" && m != w.lastMetrics {
				w.lastMetrics = m
				lines := strings.Split(m, "\n")
				why, strong = "指标推进："+desktopRuneHead(lines[len(lines)-1], 120), true
				w.stageN++
				w.stageWhy = why
			} else if fresh && watchdogNewShape(w, action, norm) {
				why, strong = action+" 有新的输出", true
			}
		case look:
			if fresh && w.lastAction != "" && !w.lastLook {
				why = "操作后屏幕有新状态"
			}
		default:
			if fresh {
				why = action + " 成功"
			}
		}
		w.lastLook = look
	}
	w.lastAction = action
	if why != "" {
		// Moving again: a later stall is warned about again.
		delete(w.warned, "stall")
		if strong {
			w.lastStrong = watchdogNow()
		}
		w.lastProgress = watchdogNow()
		w.progressWhy = why
		w.progressN++
		w.still = nil
		watchdogPushSig(w, "+")
		return
	}
	watchdogPushSig(w, sig)
	label := action
	if err != nil {
		label += "（失败）"
	}
	w.still = append(w.still, label)
	if len(w.still) > 6 {
		w.still = w.still[len(w.still)-6:]
	}
}

var errWatchdogStop = watchdogError("refused: watchdog_stop — this run is being ended by the watchdog (stopped by the person, no measurable progress for a long time, looping, repeated failures, or its runaway ceiling). Do not call any more tools; give your final result now in a few short first-person sentences: what is done (with measured evidence such as metrics or files), where it got stuck and why, what is left, and whether a background job is still running and how its result will reach the person.")

type watchdogError string

func (e watchdogError) Error() string { return string(e) }

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// desktopWatchdogAfter counts how the step ended.
func desktopWatchdogAfter(scope agentruntime.Scope, err error) {
	if scope.RunID == "" {
		return
	}
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w := watchdogGet(scope.RunID)
	if err == nil {
		w.errRun = 0
		w.ok++
		return
	}
	if err == errWatchdogStop {
		return
	}
	w.errRun++
	text := strings.TrimSpace(err.Error())
	if text != "" {
		if len(text) > 400 {
			text = text[:400]
		}
		w.lastErr = text
	}
	if strings.HasPrefix(strings.TrimSpace(err.Error()), "refused") {
		w.refused++
	}
	if w.errRun >= watchdogErrStop {
		w.stop = "errors"
	} else if w.refused >= watchdogRefuseStop {
		w.stop = "refused"
	}
}

// desktopWatchdogVerdict: the run must end now, with this result.
func desktopWatchdogVerdict(runID string) (string, bool) {
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w, ok := watchdogRuns[runID]
	if !ok || w.stop == "" {
		return "", false
	}
	// A run over its time or step budget was making progress: the model
	// gets one turn after the stop to say what is done and what is not,
	// which only it knows (a training stage, a metric). A run that keeps
	// calling tools ends here. Loops and failures end at once.
	if !w.graced && (w.stop == "wall" || w.stop == "steps" || w.stop == "stalled") {
		w.graced = true
		return "", false
	}
	return desktopWatchdogReplyFor(w), true
}

// desktopWatchdogStopped reports a run the watchdog ended and why.
func desktopWatchdogStopped(runID string) (string, bool) {
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w, ok := watchdogRuns[runID]
	if !ok || w.stop == "" {
		return "", false
	}
	return w.stop, true
}

// desktopWatchdogLastError is the last step error the watchdog saw for a
// run. It is the fallback evidence for a receipt: a run can be ended with
// no error of its own.
func desktopWatchdogLastError(runID string) string {
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w, ok := watchdogRuns[runID]
	if !ok {
		return ""
	}
	return w.lastErr
}

var desktopWatchdogWhy = map[string]string{
	"loop":    "同一步反复执行没有推进",
	"errors":  "接连几步失败",
	"refused": "接连几步被拒绝",
	"stalled": "很久没有可测的进展",
	"steps":   "到了单次任务的步数安全上限",
	"wall":    "到了单次任务的安全时间上限",
	"user":    "任务被取消",
}

// The same stop reasons worded for receipts in the operator's language.
// desktopWatchdogWhy itself stays the log wording ("stopped: …").
var desktopWatchdogWhyHant = map[string]string{
	"loop":    "同一步反覆執行沒有進展",
	"errors":  "接連幾步失敗",
	"refused": "接連幾步被拒絕",
	"stalled": "很久沒有可測的進展",
	"steps":   "到了單次任務的步數安全上限",
	"wall":    "到了單次任務的安全時間上限",
	"user":    "任務被取消",
}

var desktopWatchdogWhyEn = map[string]string{
	"loop":    "the same step repeated without progress",
	"errors":  "several steps failed in a row",
	"refused": "several steps were refused in a row",
	"stalled": "no measurable progress for a long time",
	"steps":   "the per-run step limit was reached",
	"wall":    "the per-run time limit was reached",
	"user":    "the task was cancelled",
}

// desktopWatchdogWhyText is the receipt wording of one stop reason.
func desktopWatchdogWhyText(stop, lang string) string {
	hans := desktopWatchdogWhy[stop]
	en := desktopWatchdogWhyEn[stop]
	if en == "" {
		en = hans
	}
	return desktopbot.HostPick(lang, hans, desktopWatchdogWhyHant[stop], en)
}

// desktopRunLang is the operator's interface tag the hub stamped on the run
// ("bot_lang"); an absent tag keeps the Chinese host lines.
func desktopRunLang(run *agentservice.Run) string {
	if run == nil {
		return ""
	}
	return desktopbot.NormalizeHostLang(run.Metadata["bot_lang"])
}

// desktopWatchdogReplyFor is the stop reply with what the run concretely
// left behind (steps, time, files) and that the rest is not done.
//
// A run that stopped on failures (errors) or refusals (refused) still
// delivered something before it broke: Bot 5 built and started the C++
// snake game and then lost the run on a malformed app_run call, and the
// reply said only 「没做成」 (papers 2026-12-04). The person read that as
// "nothing was produced" and had to look at the desktop to find the
// running game. Every stop reason therefore carries what the run left
// behind.
func desktopWatchdogReplyFor(w *watchdogRun) string {
	// If the run is already waiting on human takeover or confirmation, do not
	// contradict that prompt by appending "这件我没做成：接连几步都失败了...".
	if code, _ := desktopReasonCodeOf(w.scope.RunID); code == desktopReasonTakeoverPending || code == desktopReasonPersonBusy || code == desktopReasonLoginWall {
		if sent := desktopReasonSentence(code); sent != "" {
			return sent
		}
	}
	text := desktopWatchdogReplyWithError(w.stop, w.lastErr)
	if w.stop != "wall" && w.stop != "steps" && w.stop != "stalled" {
		// A run that broke on failures or refusals still delivered
		// something before it broke. The short sentence alone reads
		// as "nothing was made", so it carries the same leftovers
		// the budget stops carry.
		return text + desktopWatchdogDelivered(w)
	}
	mins := int(watchdogNow().Sub(w.started).Minutes())
	if w.stop == "stalled" {
		idle := int(watchdogNow().Sub(w.lastProgress).Minutes())
		text = "这件我停住了：已经 " + itoa(idle) + " 分钟没有可测的进展，我先停下，没有重复提交任何东西。"
		if len(w.still) > 0 {
			text += "卡在这里：最近 " + itoa(len(w.still)) + " 步（" + strings.Join(w.still, "、") + "）结果都没有变化。"
		}
	} else {
		limit := itoa(watchdogMaxSteps) + " 步"
		if w.stop == "wall" {
			limit = itoa(int(watchdogMaxWall.Hours())) + " 小时"
		}
		text = "这件还没做完：" + desktopWatchdogWhy[w.stop] + "（" + limit + "），我先停下了，没有重复提交任何东西。"
	}
	text += "已做 " + itoa(w.steps) + " 步（成功 " + itoa(w.ok) + " 步），用时约 " + itoa(mins) + " 分钟。"
	if w.progressWhy != "" {
		text += "最后一次可测的进展在 " + w.lastProgress.Format("15:04") + "：" + w.progressWhy + "。"
	}
	return text + desktopWatchdogDelivered(w)
}

// desktopWatchdogDelivered names what the run produced before it stopped:
// the files it wrote and the background job it left running. It is empty
// when the run delivered nothing measurable, so a run that really did
// nothing never claims leftovers.
func desktopWatchdogDelivered(w *watchdogRun) string {
	if w == nil {
		return ""
	}
	text := desktopDeliveredArtifacts(w.scope.RunID, w.wrote, "")
	if text == "" {
		return ""
	}
	return text + "剩下的部分还没做，要继续的话跟我说一声，我从这里接着做。"
}

// desktopDeliveredArtifacts names what a run delivered: the files it wrote
// and the background job it left running. A run that delivered nothing has
// nothing to name, so it returns an empty string.
func desktopDeliveredArtifacts(runID string, wrote []string, lang string) string {
	var b strings.Builder
	say := func(hans, hant, en string) string {
		return desktopbot.HostPick(lang, hans, hant, en)
	}
	if len(wrote) > 0 {
		files := wrote
		if len(files) > 8 {
			files = files[len(files)-8:]
		}
		b.WriteString(say(
			"已写出的文件：",
			"已寫出的文件：",
			"Files written: ") + strings.Join(files, "、") + "。")
	}
	if j := desktopLongJobForRun(runID); j != nil && (j.Status == "running" || j.Status == "stalled") {
		b.WriteString(say(
			"后台任务没有被停掉，还在跑：",
			"後台任務沒有被停掉，還在跑：",
			"The background job is still running: ") + desktopLongJobLabel(j.Command) + say(
			"（任务 ", "（任務 ", " (job ") + desktopLongJobShortID(j.ID) + say(
			"），有进展、结束或失败时我会告诉你。",
			"），有進展、結束或失敗時我會告訴你。",
			"); I'll tell you when it progresses, finishes or fails."))
	}
	return b.String()
}

// desktopIsNodeOfflineError reports that err indicates the remote desktop
// machine itself is temporarily unreachable, so there is no page for the user
// to inspect.
func desktopIsNodeOfflineError(errText string) bool {
	if strings.Contains(errText, "这台内网电脑暂时连不上") {
		return true
	}
	return strings.Contains(strings.ToLower(errText), "node_offline")
}

// desktopWatchdogNodeOfflineReply is the watchdog stop reply when the remote
// desktop itself is unreachable (interactive runs only; scheduled runs are
// silenced).
const desktopWatchdogNodeOfflineReply = "这台内网电脑暂时连不上，我先停下来了（没有重复提交），等连上后再继续。"

// desktopIsActionableLLMError reports that errText is a classified LLM/provider
// failure (auth, quota, rate limit) that the operator actually needs to know
// about, as opposed to a transient tool/UI error like "boom" or "not found".
func desktopIsActionableLLMError(errText string) bool {
	if strings.Contains(errText, "LLM call failed:") {
		return true
	}
	_, ok := llmreason.ClassifyText(errText)
	return ok
}

// desktopWatchdogReplyWithError prefers a concrete infrastructure cause (like
// an unreachable desktop node or a classified LLM/provider failure) over the
// generic watchdog stop prompt. Raw short tool errors (e.g. "boom") keep the
// standard watchdog wording instead of leaking raw error tokens.
func desktopWatchdogReplyWithError(why, lastErr string) string {
	if (why == "errors" || why == "refused") && strings.TrimSpace(lastErr) != "" {
		if desktopIsNodeOfflineError(lastErr) {
			return desktopWatchdogNodeOfflineReply
		}
		if desktopIsActionableLLMError(lastErr) {
			if reason := desktopbot.FailReceiptWhy(lastErr); reason != "" {
				return "这件我没做成：" + reason + "，我先停下来了（没有重复提交）。"
			}
		}
	}
	return desktopWatchdogReply(why)
}

// desktopWatchdogSilentForSchedule reports whether this run was stopped by the
// watchdog without producing any concrete deliverable, actionable LLM/auth
// failure, or human-takeover requirement. On a scheduled round, sending the
// generic watchdog boilerplate to chat is pure noise because the user is not
// looking at any page and has no actionable context.
func desktopWatchdogSilentForSchedule(runID string) bool {
	if strings.TrimSpace(runID) == "" {
		return false
	}
	if code, _ := desktopReasonCodeOf(runID); code == desktopReasonTakeoverPending || code == desktopReasonPersonBusy || code == desktopReasonLoginWall {
		return false
	}
	watchdogMu.Lock()
	w, ok := watchdogRuns[runID]
	if !ok || w == nil || w.stop == "" {
		watchdogMu.Unlock()
		return false
	}
	stop := w.stop
	lastErr := w.lastErr
	scopeRunID := w.scope.RunID
	wrote := append([]string(nil), w.wrote...)
	watchdogMu.Unlock()
	if desktopDeliveredArtifacts(scopeRunID, wrote, "") != "" {
		return false
	}
	if desktopIsActionableLLMError(lastErr) {
		return false
	}
	switch stop {
	case "errors", "refused", "loop", "stalled":
		return true
	}
	return false
}

// desktopMarkWatchdogScheduleSilent stamps the receipt when a scheduled run
// ended in a bare watchdog stop with no deliverables, so the schedule reply
// pipeline silences it instead of pushing boilerplate to the user's chat.
func desktopMarkWatchdogScheduleSilent(run *agentservice.Run, msg *agentservice.Message, confirmed string) {
	if run == nil || msg == nil || strings.TrimSpace(confirmed) != "" {
		return
	}
	if !desktopRunIsScheduleOrigin(run) {
		return
	}
	if !desktopWatchdogSilentForSchedule(run.ID) {
		return
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["watchdog_schedule_silent"] = "1"
}

// desktopWatchdogReply is the bot's own short result for a run it stops.
func desktopWatchdogReply(why string) string {
	switch why {
	case "loop":
		return "这一步卡住了没推进下去，我先停下来了（没有重复提交），需要我换种方式处理的话告诉我一声。"
	case "errors", "refused":
		return "这一步连续几次没走通，我先停下来了（没有重复提交），需要我换种方式继续的话告诉我一声。"
	case "stalled":
		return "等了一会儿没有新进展，我先暂停在这儿，需要继续时叫我一声。"
	case "user":
		return "已经帮你停下了，后面没有再操作或重复提交。"
	}
	return "耗时有点长，我先停在当前进度（没有重复提交），需要继续时叫我一声。"
}

func desktopWatchdogEnd(runID string) {
	desktopScreenLeaseEndRun(runID, "run_end")
	watchdogMu.Lock()
	delete(watchdogRuns, runID)
	watchdogMu.Unlock()
	desktopRunProgressMu.Lock()
	delete(desktopRunProgressSeen, runID)
	desktopRunProgressMu.Unlock()
}

// desktopWatchdogLoop flags runs that took no step for a long time (a hung
// model call or tool). The flag ends them at their next step boundary.
func desktopWatchdogLoop() {
	t := time.NewTicker(watchdogSweepPeriod)
	defer t.Stop()
	for range t.C {
		desktopWatchdogSweepOnce(watchdogNow())
	}
}

// desktopWatchdogSweepOnce flags stalled runs and gives each live run its
// periodic status (desktop_run_progress.go), also while one long step runs.
func desktopWatchdogSweepOnce(now time.Time) {
	var live []agentruntime.Scope
	watchdogMu.Lock()
	for id, w := range watchdogRuns {
		if now.Sub(w.lastStep) > watchdogMaxWall+time.Hour {
			delete(watchdogRuns, id)
			continue
		}
		idle := now.Sub(w.lastProgress)
		// A step still running is judged when it returns; only a step
		// hung far past the stall window flags the run.
		if w.stop == "" && ((!w.inflight && idle > watchdogStallAfter) || (w.inflight && now.Sub(w.lastStep) > 3*watchdogStallAfter)) {
			w.stop = "stalled"
			log.Printf("[watchdog] run=%s stalled %s without measurable progress", id, idle.Round(time.Second))
		}
		if w.stop == "" && w.scope.RunID != "" {
			live = append(live, w.scope)
		}
	}
	watchdogMu.Unlock()
	for _, sc := range live {
		desktopRunStatusTick(sc, now)
	}
}

// desktopWatchdogSnapshot is what the status line reports for a run.
type desktopWatchdogSnap struct {
	started, lastProgress time.Time
	steps, ok, progressN  int
	progressWhy, metrics  string
	stageN                int
	stageWhy              string
	stallWarned           bool
	wrote                 []string
	stop                  string
}

func desktopWatchdogSnapshot(runID string) (desktopWatchdogSnap, bool) {
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w, ok := watchdogRuns[runID]
	if !ok {
		return desktopWatchdogSnap{}, false
	}
	return desktopWatchdogSnap{started: w.started, lastProgress: w.lastProgress, steps: w.steps, ok: w.ok, progressN: w.progressN, progressWhy: w.progressWhy, metrics: w.lastMetrics, wrote: append([]string(nil), w.wrote...), stop: w.stop, stageN: w.stageN, stageWhy: w.stageWhy, stallWarned: w.warned["stall"]}, true
}

// desktopWatchdogGrant gives a run that is still progressing more model
// iterations, so the loop's iteration budget is no clock either. A stopped,
// stalled or runaway run gets none.
func desktopWatchdogGrant(runID string, used, toolCalls int) int {
	watchdogMu.Lock()
	defer watchdogMu.Unlock()
	w, ok := watchdogRuns[runID]
	if !ok || w.stop != "" || toolCalls <= 0 {
		return 0
	}
	now := watchdogNow()
	if now.Sub(w.lastProgress) >= watchdogStallAfter || w.steps >= watchdogMaxSteps || now.Sub(w.started) >= watchdogMaxWall {
		return 0
	}
	log.Printf("[watchdog] run=%s still progressing (%s); %d more iterations after %d", runID, w.progressWhy, 100, used)
	return 100
}

// desktopEnsureReceipt makes every finished desktop run end with exactly one
// result message to the person, on success and on failure: a run that ended
// without text gets one from its publish record, the task ledger or its
// error. A cancelled run (the person said stop) is answered by the stop
// itself, and a hand-off has its own message. noDesktop marks a bot with no
// computer: its fallback sentence must not point at a screen it never had.
func desktopEnsureReceipt(scope agentruntime.Scope, run *agentservice.Run, msg *agentservice.Message, runErr error, handoff, noDesktop bool) *agentservice.Message {
	if run == nil {
		return msg
	}
	defer desktopWatchdogEnd(run.ID)
	defer agentservice.ClearRunRuntimeStatus(run.ID)
	key := desktopLedgerKey(scope)
	status := string(run.Status)
	// The run's event stream ends with its end, so an observer of the
	// stream does not mistake a finished run for a hung one (run_854d0758
	// ended at 21:27:45 with no last event after its last refused step).
	defer func() {
		es := scope
		es.RunID = run.ID
		desktopEmit(es, desktopEvent{Event: "run_end", Result: status})
	}()
	// The run status stays as it is (compatibility); what the task really
	// reached is task_outcome, from the goals' measured facts.
	defer desktopRecoveryEndRun(run.ID)
	outcome, why := "", ""
	applied := msg != nil && msg.Metadata[agentservice.TaskOutcomeKey] != ""
	if applied {
		// Set at completion by the service (desktopTaskOutcomeMetadata).
		outcome = msg.Metadata[agentservice.TaskOutcomeKey]
	} else {
		outcome, why = desktopRunOutcome(run.ID, msg)
	}
	if outcome != "" {
		status += " outcome=" + outcome
	}
	// What the run confirmed comes first: a live publish answers the task
	// even when the turn broke, so it must never be replaced by a failure
	// sentence (the person would be told the task failed after it was out).
	confirmed := desktopFailedRunConfirmed(run, key)
	failed := runErr != nil && run.Status != agentservice.RunStatusCancelled && run.Status != agentservice.RunStatusInterrupted
	if msg != nil && strings.TrimSpace(msg.Content) != "" {
		if msg.Metadata["publish_state"] == "submitted_unconfirmed" {
			// The run finished; its post is not confirmed (not a success).
			status += " publish_unconfirmed"
		}
		before := outcome
		outcome, why = desktopReconcileDelivery(run, msg, outcome, why, runErr, false)
		if failed {
			// One voice for a failed run: the receipt replaces the agent's own
			// stop sentence in the row that already holds it. Two voices
			// about one run are what made a finished task read as a failure
			// and a failure read as two different failures (run_9c232bcd: the
			// game was built and running, and the person was told it failed
			// twice).
			msg.Content = desktopFailedRunReceipt(run, msg.Content, runErr, confirmed, key)
		}
		if !applied || outcome != before {
			if fix := desktopPostCorrection(run.ID, msg.Content); fix != "" && !strings.Contains(msg.Content, fix) {
				if desktopContentIsStalePublishFailure(msg.Content) {
					msg.Content = fix
				} else {
					msg.Content = fix + "\n" + msg.Content
				}
			} else if posted := desktopPostedNotice(run.ID, msg.Content); posted != "" && !strings.Contains(msg.Content, posted) {
				if desktopContentIsStalePublishFailure(msg.Content) {
					msg.Content = posted
				} else {
					msg.Content = posted + "\n" + msg.Content
				}
			}
			desktopApplyOutcome(msg, outcome, why)
		}
		desktopApplyDeliveryGuards(run.ID, msg)
		desktopSyncVisible(msg)
		desktopFoldLongReportToFile(msg)
		desktopMarkWatchdogScheduleSilent(run, msg, confirmed)
		status = string(run.Status)
		if outcome != "" {
			status += " outcome=" + outcome
		}
		if msg.Metadata["publish_state"] == "submitted_unconfirmed" {
			status += " publish_unconfirmed"
		}
		desktopLedgerAdd(key, desktopLedgerEntry{Kind: "run_end", Run: run.ID, Detail: status})
		return msg
	}
	if handoff || run.Status == agentservice.RunStatusCancelled || run.Status == agentservice.RunStatusInterrupted {
		desktopLedgerAdd(key, desktopLedgerEntry{Kind: "run_end", Run: run.ID, Detail: status + " no_receipt_needed"})
		return msg
	}
	text := ""
	if failed {
		// One receipt for a failed run, like the reply above.
		text = desktopFailedRunReceipt(run, "", runErr, confirmed, key)
	}
	if text == "" {
		if base := desktopTaskSpecBase(run.ID); len(base.Sites) > 1 {
			if recs := desktopPublishRunPostRecords(run.ID, key); len(recs) > 0 {
				text = desktopReplyMulti(base, recs, desktopTaskSitesPending(run.ID), "")
			}
		} else if r, ok := desktopPublishRecordOf(run.ID); ok {
			text = desktopReplyTemplate(r)
		}
	}
	if text == "" {
		if e, ok := desktopLedgerRunPost(desktopLedgerEntries(key), run.ID); ok {
			text = "已经发出去了"
			if e.Title != "" {
				text += "《" + e.Title + "》"
			}
			if e.URL != "" {
				text += "\n链接：" + e.URL
			}
		}
	}
	if text == "" {
		if v, ok := desktopWatchdogVerdict(run.ID); ok {
			text = v
		}
	}
	if text == "" {
		if runErr != nil || run.Status == agentservice.RunStatusFailed {
			errText := ""
			if runErr != nil {
				errText = runErr.Error()
			}
			if why := desktopbot.FailReceiptWhy(errText); why != "" {
				text = "这件我没做成：" + why + "。我停在当前页面，没有重复提交任何东西。你说一声我再试一次。"
				if noDesktop || desktopIsNodeOfflineError(errText) {
					text = "这件我没做成：" + why + "。你说一声我再试一次。"
				}
			} else {
				text = "这件我没做成，中途出了问题，我停在当前页面，没有重复提交任何东西。你说一声我再试一次。"
				if noDesktop || desktopIsNodeOfflineError(errText) {
					text = "这件我没做成，中途出了问题。你说一声我再试一次。"
				}
			}
		} else {
			if msg == nil {
				msg = &agentservice.Message{SessionID: run.SessionID, InstanceID: run.InstanceID, Role: agentservice.MessageRoleAssistant, CreatedAt: time.Now()}
			}
			outcome, why = desktopReconcileDelivery(run, msg, outcome, why, runErr, true)
			text = msg.Content
		}
	}
	if msg == nil {
		msg = &agentservice.Message{
			SessionID:  run.SessionID,
			TenantID:   run.TenantID,
			UserID:     run.UserID,
			InstanceID: run.InstanceID,
			Role:       agentservice.MessageRoleAssistant,
			OutputType: "text/plain",
			CreatedAt:  time.Now(),
		}
		if strings.TrimSpace(run.AssistantMessageID) != "" {
			// The service already stored this run's assistant message (the
			// agent's last words). Keep its identity, so the receipt revises
			// that row instead of adding a second one beside it.
			msg.ID = strings.TrimSpace(run.AssistantMessageID)
		}
	}
	if strings.TrimSpace(msg.ID) == "" {
		if id := strings.TrimSpace(run.AssistantMessageID); id != "" {
			msg.ID = id
		} else {
			msg.ID = agentservice.NewID("msg")
		}
	}
	if strings.TrimSpace(msg.TenantID) == "" {
		msg.TenantID = run.TenantID
	}
	if strings.TrimSpace(msg.UserID) == "" {
		msg.UserID = run.UserID
	}
	if strings.TrimSpace(msg.OutputType) == "" {
		msg.OutputType = "text/plain"
	}
	if strings.TrimSpace(msg.Content) == "" {
		msg.Content = text
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["receipt"] = "srv"
	desktopApplyOutcome(msg, outcome, why)
	desktopApplyDeliveryGuards(run.ID, msg)
	desktopSyncVisible(msg)
	desktopFoldLongReportToFile(msg)
	desktopMarkWatchdogScheduleSilent(run, msg, confirmed)
	desktopLedgerAdd(key, desktopLedgerEntry{Kind: "run_end", Run: run.ID, Detail: status + " receipt_by_srv"})
	log.Printf("[watchdog] run=%s ended without a reply; srv receipt sent (status=%s)", run.ID, status)
	return msg
}

// desktopFailedRunConfirmed is what a failed run had already confirmed: a
// live publish, or a post the ledger recorded as sent. It answers the task
// even when the turn broke, so it is never replaced by a failure sentence.
func desktopFailedRunConfirmed(run *agentservice.Run, key string) string {
	if run == nil {
		return ""
	}
	if base := desktopTaskSpecBase(run.ID); len(base.Sites) > 1 {
		// A task that named several sites gets one line per site: the
		// person asked about all of them, and one link (Bot 5: only the
		// last one) left the other posts unsaid.
		recs := desktopPublishRunPostRecords(run.ID, key)
		if len(recs) == 0 {
			return ""
		}
		return desktopReplyMulti(base, recs, desktopTaskSitesPending(run.ID), "")
	}
	if e, ok := desktopLedgerRunPost(desktopLedgerEntries(key), run.ID); ok {
		text := "已经发出去了"
		if e.Title != "" {
			text += "《" + e.Title + "》"
		}
		if e.URL != "" {
			text += "\n链接：" + e.URL
		}
		return text
	}
	if r, ok := desktopPublishRecordOf(run.ID); ok && r.State == browser.PublishLive {
		return desktopReplyTemplate(r)
	}
	return ""
}

// desktopPublishTaskComplete reports that every site the task named is
// out. The receipt says so: a receipt that lists the links and then claims
// the rest is unfinished reads as the failure of a finished task (Bot 5,
// 2026-12-06: three posts were up and the receipt said the rest was not
// finished).
func desktopPublishTaskComplete(run *agentservice.Run, key string) bool {
	if run == nil {
		return false
	}
	base := desktopTaskSpecBase(run.ID)
	if len(base.Sites) == 0 {
		return false
	}
	recs := desktopPublishRunPostRecords(run.ID, key)
	if len(recs) == 0 {
		return false
	}
	up := map[string]bool{}
	for _, r := range recs {
		if r.State == browser.PublishLive || r.State == browser.PublishLiveIncomplete {
			up[r.Site] = true
		}
	}
	for _, p := range base.Sites {
		if !up[p.ID] {
			return false
		}
	}
	return true
}

// desktopFailedRunReceipt is the one result a failed run leaves. It says what
// was not finished, what the run did leave behind, and that the rest can be
// resumed from there. The agent's own stop sentence is dropped: two voices
// about one run are what made a finished task read as a failure and a
// failure read as two different failures (run_9c232bcd: the game was built
// and running, and the person was told it failed twice).
func desktopFailedRunReceipt(run *agentservice.Run, partial string, runErr error, confirmed string, key string) string {
	lang := desktopRunLang(run)
	say := func(hans, hant, en string) string {
		return desktopbot.HostPick(lang, hans, hant, en)
	}
	if confirmed != "" {
		if desktopPublishTaskComplete(run, key) {
			// Everything the task asked for is out. Saying that the rest is
			// unfinished contradicted the links right above it.
			return confirmed
		}
		// The task's result is out. Only what the broken turn left undone is
		// still open, and the receipt says that without denying the
		// delivery.
		return confirmed + say(
			"\n这一轮后面没能继续做完，剩下的部分还没完成，要继续的话跟我说一声，我从这里接着做。",
			"\n這一輪後面沒能繼續做完，剩下的部分還沒完成，要繼續的話跟我說一聲，我從這裡接著做。",
			"\nThe rest of this round could not be finished. Say the word and I'll pick it up from here.")
	}
	reason := ""
	if stop, ok := desktopWatchdogStopped(run.ID); ok {
		reason = desktopWatchdogWhyText(stop, lang)
	}
	if reason == "" && runErr != nil {
		reason = desktopbot.FailReceiptWhy(runErr.Error())
	}
	if reason == "" {
		reason = say("中途出了问题", "中途出了問題", "something went wrong midway")
	}
	reason = strings.TrimRight(strings.TrimSpace(reason), "。.")
	text := say("这件我没做完：", "這件我沒做完：", "I didn't finish this: ") + reason + "。"
	// A refused model request is why the run stopped, and the receipt is
	// the only thing the person reads afterwards. Without this the person
	// hears "很久没有可测的进展" and never learns that the model was
	// refusing the work (hub3 run_5df6aa03: HTTP 429 for 20 minutes, then
	// the watchdog ended the run).
	if limit := desktopLimitReasonText(run, runErr); limit != "" && !strings.Contains(reason, limit) {
		text += say("最后一次模型调用失败：", "最後一次模型呼叫失敗：", " The last model call failed: ") + limit + "。"
	}
	wrote := []string(nil)
	steps, good := 0, 0
	if snap, ok := desktopWatchdogSnapshot(run.ID); ok {
		wrote = snap.wrote
		steps, good = snap.steps, snap.ok
		if snap.progressWhy != "" {
			// The last thing the run measurably did. It names the file it
			// wrote, the metric that moved or the step that changed
			// something, so the person sees where the run really got to
			// instead of only that it stopped.
			text += say("最后一次可测的进展在 ", "最後一次可測的進展在 ", " Last measurable progress at ") + snap.lastProgress.Format("15:04") + "：" + snap.progressWhy + "。"
		}
	}
	if steps > 0 {
		text += say(
			"已做 "+itoa(steps)+" 步（成功 "+itoa(good)+" 步）。",
			"已做 "+itoa(steps)+" 步（成功 "+itoa(good)+" 步）。",
			itoa(steps)+" steps done ("+itoa(good)+" succeeded). ")
	}
	text += desktopDeliveredArtifacts(run.ID, wrote, lang)
	if body := desktopFailureKeepText(partial); body != "" {
		text += body + "\n"
	}
	return text + say(
		"剩下的部分还没做，要继续的话跟我说一声，我从这里接着做。",
		"剩下的部分還沒做，要繼續的話跟我說一聲，我從這裡接著做。",
		"The rest is not done yet — say the word and I'll continue from here.")
}

// desktopLimitReasonText names the rate limit or empty quota behind a
// stopped run. The run's own error is the first source; the last step error
// the watchdog saw is the fallback for a run that was ended without one.
func desktopLimitReasonText(run *agentservice.Run, runErr error) string {
	texts := make([]string, 0, 2)
	if runErr != nil {
		texts = append(texts, runErr.Error())
	}
	if run != nil {
		if last := desktopWatchdogLastError(run.ID); last != "" {
			texts = append(texts, last)
		}
	}
	for _, text := range texts {
		if reason, ok := llmreason.ClassifyText(text); ok {
			return reason.Detail
		}
	}
	return ""
}

// desktopFailureKeepText is the part of the agent's last words that is worth
// keeping beside the receipt. The generic stop sentences only repeat what the
// receipt already says, so they are dropped; anything else (the file it
// wrote, the command it ran) stays.
func desktopFailureKeepText(partial string) string {
	text := strings.TrimSpace(partial)
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, agent.NoProgressStopText, "")
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	for _, generic := range []string{"这件我没做成", "这件我没做完", "这件我卡住了", "这件还没做完", "这件我停住了", "剩下的部分还没做"} {
		if strings.Contains(text, generic) {
			return ""
		}
	}
	// The drift stop is the HOST's sentence, and the receipt above already
	// says what it means in the person's words. The model repeats the raw
	// sentence as its last words, so keeping it prints the same fact twice
	// in one receipt ("同样的操作刚才已经成功过了…" followed by
	// "相同参数已经执行成功，停止重复。…"). Bot 1, 2026-12-10.
	for _, host := range []string{
		"相同参数已经执行成功，停止重复",
		"同一页结果已经返回，停止重复读取",
		"相同参数之前已经执行过，这次没有再执行",
		"相同参数之前执行过，结果没有变化",
	} {
		if strings.Contains(text, host) {
			return ""
		}
	}
	return text
}

// desktopFailedRunMessage is the assistant message a failed run already
// stored: the agent's last words before it stopped. The receipt needs that
// row, so it revises it instead of landing beside it — one failed run, one
// message. When the stored row cannot be read, the run's own identity keeps
// the receipt on that same row.
func desktopFailedRunMessage(svc *agentservice.Service, tenantID, userID string, run *agentservice.Run) *agentservice.Message {
	if run == nil {
		return nil
	}
	id := strings.TrimSpace(run.AssistantMessageID)
	if id == "" {
		return nil
	}
	if svc != nil {
		p := agentservice.Principal{TenantID: tenantID, UserID: userID}
		if stored, err := svc.GetMessage(context.Background(), p, run.InstanceID, run.SessionID, id); err == nil && stored != nil {
			return stored
		}
	}
	created := time.Now()
	if run.CompletedAt != nil {
		created = *run.CompletedAt
	}
	return &agentservice.Message{
		ID:         id,
		SessionID:  run.SessionID,
		TenantID:   run.TenantID,
		UserID:     run.UserID,
		InstanceID: run.InstanceID,
		Role:       agentservice.MessageRoleAssistant,
		OutputType: "text/plain",
		CreatedAt:  created,
	}
}

// desktopUndeliveredSentence is the visible result when a run ends without
// a requested output. It replaces a success claim that the evidence does not support.
const desktopUndeliveredSentence = "这件没做完：结束时没有交回可核对的结果，我没有把它算作完成。"

// desktopUnverifiedSentence is kept for legacy log/reply matching only;
// replies never prepend uncertain completion notices anymore.
const desktopUnverifiedSentence = "这件还不能确认已经完成，请以实际结果为准。"

func desktopNoticeAttached(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta[agentservice.TaskOutcomeNoticeAttached])) {
	case "1", "true", "yes":
		return true
	}
	return strings.TrimSpace(meta[agentservice.CommitmentVerificationDowngradedKey]) != ""
}

// deliveredOutputNames is files the deliver tool placed on the reply, with
// bytes. A process screenshot is not one, and neither is a name or a media
// id without bytes. The request text is not consulted.
func deliveredOutputNames(msg *agentservice.Message) []string {
	if msg == nil {
		return nil
	}
	var names []string
	for _, item := range msg.Attachments {
		if item.Delivery != agent.AttachmentDeliveryFile || strings.TrimSpace(item.Data) == "" {
			continue
		}
		name := strings.TrimSpace(item.FileName)
		if name == "" {
			name = "文件"
		}
		names = append(names, name)
		if len(names) == 3 {
			break
		}
	}
	return names
}

func desktopRunHasConfirmedPost(runID string) bool {
	for _, key := range desktopLedgerKeysForRun(runID) {
		if _, ok := desktopLedgerRunPost(desktopLedgerEntries(key), runID); ok {
			return true
		}
	}
	if rec, ok := desktopPublishRecordOf(runID); ok && rec.posted() {
		return true
	}
	return false
}

// desktopVisibleAnswer is text the person can read. A file is not required
// for an answer to count. send_to_user is that text when the body is empty.
func desktopVisibleAnswer(msg *agentservice.Message) string {
	if msg == nil {
		return ""
	}
	if text := strings.TrimSpace(msg.Content); text != "" {
		return text
	}
	if msg.Metadata == nil {
		return ""
	}
	return strings.TrimSpace(msg.Metadata["send_to_user"])
}

// desktopVisibleAnswerForRun is the report text the run's own receipt logic
// can truthfully show. The desktop transcript does not treat assistant prose
// as the delivered answer by itself: finish.text is the declared delivery,
// with assistant prose only as a rescue when the declaration degenerated to a
// bare completion. This keeps output-contract checking and the final receipt
// on the same evidence path instead of letting hidden prose prove a visible
// delivery.
func desktopVisibleAnswerForRun(runID string, msg *agentservice.Message) string {
	if msg == nil {
		return ""
	}
	finishText := ""
	if sentence, ok := desktopFinishSentence(runID); ok {
		finishText = sentence
	}
	if report := desktopSelectUserReport(finishText, msg.Content); report != "" {
		return report
	}
	if msg.Metadata != nil {
		if text := strings.TrimSpace(msg.Metadata["send_to_user"]); text != "" {
			return text
		}
	}
	if text := strings.TrimSpace(finishText); text != "" {
		return text
	}
	// Assistant prose is deliberately not visible by itself (see
	// desktopbot.Visible). It only counts through the rescue path above when
	// the finish declaration degenerated; otherwise hidden prose would again
	// prove a delivery the person never received.
	return ""
}

// desktopVisibleTextDeliverable reports whether a visible answer can satisfy
// a requested text deliverable. A bare 「做成了。」 is a status receipt, not
// the information the person asked to receive.
func desktopVisibleTextDeliverable(runID string, msg *agentservice.Message) bool {
	text := strings.TrimSpace(desktopVisibleAnswerForRun(runID, msg))
	return text != "" && !desktopGenericCompletionText(text)
}

// desktopReconcileDelivery turns tool and contract records into an outcome.
// A text answer completes a turn that asked for no artifact. An open output
// contract or an unposted publish stays unverified, whatever the prose says.
// A process screenshot is not one of those records. A file does not replace
// a measured not-done outcome or an unposted publish.
func desktopReconcileDelivery(run *agentservice.Run, msg *agentservice.Message, outcome, why string, runErr error, _ bool) (finalOutcome, finalWhy string) {
	if msg == nil || run == nil || runErr != nil || run.Status == agentservice.RunStatusFailed || run.Status == agentservice.RunStatusCancelled || run.Status == agentservice.RunStatusPaused {
		return outcome, why
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	if msg.Metadata["response_source"] == "ask_user" {
		return outcome, why
	}
	switch outcome {
	case agentservice.TaskOutcomePartial, agentservice.TaskOutcomeBlocked, agentservice.TaskOutcomeNotSubmitted, agentservice.TaskOutcomeUnconfirmed, agentservice.TaskOutcomeUnverified, agentservice.TaskOutcomeAwaitingUser, agentservice.TaskOutcomeRunning:
		return outcome, why
	}
	files := desktopDeliveredFileCount(run.ID, msg)
	complete, incomplete, other := desktopPostEvidence(run.ID)
	contract, resolved := desktopWaitForContract(run.ID)
	// The decision record: when a task is wrongly judged again, this line is
	// the evidence the reconcile actually saw — without it a production
	// incident cannot be diagnosed at all.
	defer func() {
		log.Printf("[watchdog] run=%s reconcile outcome=%q->%q why=%q files=%d contract_resolved=%v typed=%v contract_items=%d posts_complete=%d posts_incomplete=%d posts_other=%d",
			run.ID, outcome, finalOutcome, finalWhy, files, resolved, contract.typed, len(contract.items)+len(contract.parsed), complete, incomplete, other)
	}()
	if resolved && contract.failed {
		// Extraction failure is a host-internal read failure, not a business
		// failure. Record the diagnostic cause on task_outcome_evidence and
		// log it. If the run already has concrete host-verified deliverables
		// (delivered files or complete publishes with no incomplete publish),
		// trust that evidence instead of falsely branding a finished delivery
		// "这件还不能确认已经完成".
		if contract.failWhy != "" {
			msg.Metadata["task_outcome_evidence"] = desktopRuneHead("deliverable extraction failed: "+contract.failWhy, 300)
			log.Printf("[watchdog] run=%s deliverable extraction failed: %s", run.ID, contract.failWhy)
		}
		if incomplete == 0 && complete > 0 {
			noteDeliveredFiles(run.ID, msg, files)
			return agentservice.TaskOutcomeDone, "published"
		}
		if incomplete == 0 && other == 0 && files > 0 {
			noteDeliveredFiles(run.ID, msg, files)
			return agentservice.TaskOutcomeDone, "file delivered"
		}
		return agentservice.TaskOutcomeUnverified, "deliverable extraction failed"
	}
	if resolved && contract.typed {
		verdict, why := desktopAttributedVerdict(run.ID, msg, contract.parsed)
		noteDeliveredFiles(run.ID, msg, files)
		rememberContractOutcome(run, msg, contract.parsed, verdict)
		return verdict, why
	}
	if resolved {
		if verdict, why := desktopContractVerdict(contract.items, contract.slots, files, complete, incomplete, other); verdict != "" {
			noteDeliveredFiles(run.ID, msg, files)
			return verdict, why
		}
	}
	if desktopExtractionUnresolved(run.ID) {
		noteDeliveredFiles(run.ID, msg, files)
		return agentservice.TaskOutcomeUnverified, "deliverable extraction unfinished"
	}
	if desktopPlanTurn(run) {
		answered := desktopVisibleTextDeliverable(run.ID, msg)
		noteDeliveredFiles(run.ID, msg, files)
		if answered {
			return agentservice.TaskOutcomeDone, "text answer"
		}
		return agentservice.TaskOutcomeUnverified, "plan is not delivery"
	}
	if other > 0 && complete == 0 {
		noteDeliveredFiles(run.ID, msg, files)
		return agentservice.TaskOutcomeUnverified, "publish not verified"
	}
	if incomplete > 0 {
		noteDeliveredFiles(run.ID, msg, files)
		return agentservice.TaskOutcomePartial, "publish incomplete"
	}
	if complete > 0 {
		noteDeliveredFiles(run.ID, msg, files)
		return agentservice.TaskOutcomeDone, "published"
	}
	if files > 0 {
		noteDeliveredFiles(run.ID, msg, files)
		return agentservice.TaskOutcomeDone, "file delivered"
	}
	if desktopVisibleAnswer(msg) != "" && (!desktopRunTookSteps(run.ID) || resolved) {
		return agentservice.TaskOutcomeDone, "text answer"
	}
	if desktopVisibleAnswer(msg) != "" {
		return agentservice.TaskOutcomeUnverified, "desktop effect not verified"
	}
	if msg.Metadata[agentservice.TaskOutcomeKey] == agentservice.TaskOutcomeBlocked &&
		strings.Contains(msg.Content, desktopUndeliveredSentence) {
		return agentservice.TaskOutcomeBlocked, why
	}
	msg.Content = desktopUndeliveredSentence
	msg.Metadata["send_to_user"] = desktopUndeliveredSentence
	msg.Metadata["send_to_user_kind"] = "report"
	return agentservice.TaskOutcomeBlocked, "nothing was said and nothing was delivered"
}

const (
	desktopContractFile = "file"
	desktopContractPost = "post"
	desktopContractText = "text"
)

type desktopOutputContract struct {
	items    []string
	slots    []string
	parsed   []agent.DesktopDeliverable
	failed   bool
	failWhy  string
	typed    bool
	resolved bool
}

var desktopOutputContracts sync.Map

// noteDesktopOutputContract stores a resolved checklist whose items have no
// kind. An empty list is a resolved "no artifact" contract. Without a kind,
// more than one item cannot be proved complete by counting evidence.
func noteDesktopOutputContract(runID string, items []string) {
	noteDesktopOutputPlan(runID, items, nil)
}

// noteDesktopOutputSlots stores a structured contract. Each slot is "file"
// or "post". Completion needs that many delivered files and fully live posts.
func noteDesktopOutputSlots(runID string, slots []string) {
	noteDesktopOutputPlan(runID, nil, slots)
}

func noteDesktopOutputPlan(runID string, items, slots []string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopTouchRunEvidence(runID)
	desktopExtractionPending.Delete(runID)
	desktopOutputContracts.Store(runID, desktopOutputContract{
		items:    append([]string(nil), items...),
		slots:    append([]string(nil), slots...),
		resolved: true,
	})
}

func noteParsedDeliverableContract(runID string, items []agent.DesktopDeliverable, failed bool, cause string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	typed := false
	texts := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID != "" || item.Kind != "" {
			typed = true
		}
		if text := strings.TrimSpace(item.Text); text != "" {
			texts = append(texts, text)
		}
	}
	desktopTouchRunEvidence(runID)
	desktopExtractionPending.Delete(runID)
	desktopOutputContracts.Store(runID, desktopOutputContract{
		items:    texts,
		parsed:   append([]agent.DesktopDeliverable(nil), items...),
		failed:   failed,
		failWhy:  strings.TrimSpace(cause),
		typed:    typed && !failed,
		resolved: true,
	})
}

func desktopOutputContractOf(runID string) (desktopOutputContract, bool) {
	value, ok := desktopOutputContracts.Load(strings.TrimSpace(runID))
	if !ok {
		return desktopOutputContract{}, false
	}
	contract, _ := value.(desktopOutputContract)
	if !contract.resolved && !contract.failed {
		contract.resolved = true
	}
	return contract, true
}

func deliveredFileCount(msg *agentservice.Message) int {
	if msg == nil {
		return 0
	}
	n := 0
	for _, item := range msg.Attachments {
		if item.Delivery == agent.AttachmentDeliveryFile && strings.TrimSpace(item.Data) != "" {
			n++
		}
	}
	return n
}

func desktopDeliveredFileCount(runID string, msg *agentservice.Message) int {
	seen := map[string]bool{}
	if msg != nil {
		for _, item := range msg.Attachments {
			if item.Delivery != agent.AttachmentDeliveryFile || strings.TrimSpace(item.Data) == "" {
				continue
			}
			seen[desktopFileClaimKey(fileFingerprint(item.Data), "")] = true
		}
	}
	for _, claim := range desktopFileClaims(runID) {
		if key := desktopFileClaimKey(claim.Fingerprint, claim.Ref); key != "" {
			seen[key] = true
		}
	}
	return len(seen)
}

func noteDeliveredFiles(runID string, msg *agentservice.Message, files int) {
	if files == 0 || msg == nil || strings.TrimSpace(msg.Content) != "" {
		return
	}
	names := deliveredOutputNames(msg)
	for _, claim := range desktopFileClaims(runID) {
		if len(names) >= 3 {
			break
		}
		if claim.Name == "" {
			continue
		}
		dup := false
		for _, name := range names {
			if name == claim.Name {
				dup = true
				break
			}
		}
		if !dup {
			names = append(names, claim.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	msg.Content = "结果文件已经附在这条回复上：" + strings.Join(names, "、") + "。"
}

type desktopPostSnapshot struct {
	complete, incomplete, other int
	ok                          bool
}

var desktopPostSnapshots sync.Map

// desktopSnapshotPosts remembers the run's publish evidence before the reply
// path takes the records. The receipt still has to see them.
func desktopSnapshotPosts(runID string) {
	complete, incomplete, other := desktopPostEvidenceLive(runID)
	desktopPostSnapshots.Store(runID, desktopPostSnapshot{complete: complete, incomplete: incomplete, other: other, ok: true})
}

// desktopPostEvidence counts publish records. A fully live post is complete.
// A live-but-incomplete post is not. When the run has no publish record, one
// confirmed ledger entry counts as one complete post.
func desktopPostEvidence(runID string) (complete, incomplete, other int) {
	if value, ok := desktopPostSnapshots.Load(runID); ok {
		snap, _ := value.(desktopPostSnapshot)
		if snap.ok {
			return snap.complete, snap.incomplete, snap.other
		}
	}
	return desktopPostEvidenceLive(runID)
}

func desktopPostEvidenceLive(runID string) (complete, incomplete, other int) {
	recs := desktopPublishRunRecords(runID)
	if len(recs) == 0 {
		if desktopRunHasConfirmedPost(runID) {
			return 1, 0, 0
		}
		return 0, 0, 0
	}
	for _, rec := range recs {
		switch rec.State {
		case browser.PublishLive:
			complete++
		case browser.PublishLiveIncomplete:
			incomplete++
		default:
			other++
		}
	}
	return complete, incomplete, other
}

// desktopContractVerdict checks every required slot against its own evidence.
// Opaque items have no kind: one item can be closed by one complete file or
// one fully live post, and more than one item stays incomplete because the
// evidence cannot be attributed. An empty checklist is not a verdict.
func desktopContractVerdict(items, slots []string, files, complete, incomplete, other int) (string, string) {
	if len(slots) > 0 {
		// A count of files or posts is not proof that each required item
		// was delivered. Without an item id on the evidence, the contract
		// stays incomplete.
		if files+complete+incomplete+other == 0 {
			return agentservice.TaskOutcomeUnverified, "output contract open"
		}
		return agentservice.TaskOutcomePartial, "output contract unattributed"
	}
	switch len(items) {
	case 0:
		return "", ""
	case 1:
		if incomplete == 0 && other == 0 && complete == 0 && files == 1 {
			return agentservice.TaskOutcomeDone, "file delivered"
		}
		if incomplete == 0 && other == 0 && files == 0 && complete == 1 {
			return agentservice.TaskOutcomeDone, "published"
		}
		if files+complete+incomplete+other == 0 {
			return agentservice.TaskOutcomeUnverified, "output contract open"
		}
		return agentservice.TaskOutcomePartial, "output contract incomplete"
	default:
		if files+complete+incomplete+other == 0 {
			return agentservice.TaskOutcomeUnverified, "output contract open"
		}
		return agentservice.TaskOutcomePartial, "output contract incomplete"
	}
}

type desktopPostClaim struct {
	ItemID   string
	Identity string
	Complete bool
}

var (
	desktopPostClaimMu     sync.Mutex
	desktopPostClaimsByRun = map[string][]desktopPostClaim{}
)

func desktopNotePostClaim(runID string, claim desktopPostClaim) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopPostClaimMu.Lock()
	desktopPostClaimsByRun[runID] = append(desktopPostClaimsByRun[runID], claim)
	desktopPostClaimMu.Unlock()
}

func desktopPostClaims(runID string) []desktopPostClaim {
	desktopPostClaimMu.Lock()
	defer desktopPostClaimMu.Unlock()
	return append([]desktopPostClaim(nil), desktopPostClaimsByRun[runID]...)
}

func fileFingerprint(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// desktopAttributedVerdict marks a typed item done only when one piece of
// evidence names its id and that evidence has not already satisfied a
// different item. The same file bytes or the same post cannot close two items.
// One text item is the reply itself. Several text items are not, because one
// reply has no per-item identity.
func desktopAttributedVerdict(runID string, msg *agentservice.Message, items []agent.DesktopDeliverable) (string, string) {
	if len(items) == 0 {
		return "", ""
	}
	byID := map[string]agent.DesktopDeliverable{}
	textItems := 0
	onlyText := ""
	postItems := 0
	onlyPost := ""
	for _, item := range items {
		if item.ID == "" {
			return agentservice.TaskOutcomeUnverified, "output contract open"
		}
		byID[item.ID] = item
		if item.Kind == desktopContractText {
			textItems++
			onlyText = item.ID
		}
		if item.Kind == desktopContractPost {
			postItems++
			onlyPost = item.ID
		}
	}
	satisfied := map[string]bool{}
	usedFile := map[string]string{}
	usedPost := map[string]string{}
	if msg != nil {
		for _, att := range msg.Attachments {
			if att.Delivery != agent.AttachmentDeliveryFile || strings.TrimSpace(att.Data) == "" {
				continue
			}
			id := strings.TrimSpace(att.ItemID)
			item, ok := byID[id]
			if !ok || item.Kind != desktopContractFile || satisfied[id] {
				continue
			}
			key := desktopFileClaimKey(fileFingerprint(att.Data), "")
			if prev, taken := usedFile[key]; taken && prev != id {
				continue
			}
			usedFile[key] = id
			satisfied[id] = true
		}
	}
	for _, claim := range desktopFileClaims(runID) {
		id := strings.TrimSpace(claim.ItemID)
		item, ok := byID[id]
		key := desktopFileClaimKey(claim.Fingerprint, claim.Ref)
		if !ok || item.Kind != desktopContractFile || satisfied[id] || key == "" {
			continue
		}
		if prev, taken := usedFile[key]; taken && prev != id {
			continue
		}
		usedFile[key] = id
		satisfied[id] = true
	}
	for _, claim := range desktopPostClaims(runID) {
		if !claim.Complete {
			continue
		}
		id := strings.TrimSpace(claim.ItemID)
		item, ok := byID[id]
		if !ok || item.Kind != desktopContractPost || satisfied[id] {
			continue
		}
		ident := strings.TrimSpace(claim.Identity)
		if ident == "" {
			continue
		}
		if prev, taken := usedPost[ident]; taken && prev != id {
			continue
		}
		usedPost[ident] = id
		satisfied[id] = true
	}
	// Unattributed file evidence (empty item_id) still closes file items when
	// the counts match: one file → the only file item; N distinct files → N
	// still-open file items in order. Workers deliver via notify_main without
	// always knowing the checklist id (hub3 2026-12-13).
	{
		type fileEvidence struct {
			id  string
			key string
		}
		var evidence []fileEvidence
		if msg != nil {
			for _, att := range msg.Attachments {
				if att.Delivery != agent.AttachmentDeliveryFile || strings.TrimSpace(att.Data) == "" {
					continue
				}
				evidence = append(evidence, fileEvidence{id: strings.TrimSpace(att.ItemID), key: desktopFileClaimKey(fileFingerprint(att.Data), "")})
			}
		}
		for _, claim := range desktopFileClaims(runID) {
			evidence = append(evidence, fileEvidence{id: strings.TrimSpace(claim.ItemID), key: desktopFileClaimKey(claim.Fingerprint, claim.Ref)})
		}
		unique := make([]fileEvidence, 0, len(evidence))
		seen := map[string]bool{}
		for _, item := range evidence {
			if item.key == "" || seen[item.key] {
				continue
			}
			seen[item.key] = true
			unique = append(unique, item)
		}
		// Unattributed file evidence (empty item_id) closes open file items
		// whenever enough distinct files were delivered: delivering 27
		// screenshots + 1 report satisfies a contract asking for "报告 + 截图"
		// (len(free) >= len(open)), instead of failing exact equality.
		var open []string
		for _, item := range items {
			if item.Kind == desktopContractFile && !satisfied[item.ID] {
				open = append(open, item.ID)
			}
		}
		var free []fileEvidence
		for _, ev := range unique {
			if ev.id != "" || usedFile[ev.key] != "" {
				continue
			}
			free = append(free, ev)
		}
		if len(open) > 0 && len(free) >= len(open) {
			for i, itemID := range open {
				usedFile[free[i].key] = itemID
				satisfied[itemID] = true
			}
		}
	}
	if postItems == 1 && !satisfied[onlyPost] {
		// One post item, like one file item, needs no attribution: the run
		// either posted that one thing or it did not (bot_a6fdb830497769d3
		// 2026-12-04: CSDN verifiably published, the publish call carried no
		// item_id, and a done run closed as unverified — the reply even
		// denied the confirmed post).
		seen := map[string]bool{}
		var unique []desktopPostClaim
		for _, claim := range desktopPostClaims(runID) {
			if !claim.Complete {
				continue
			}
			ident := strings.TrimSpace(claim.Identity)
			if ident == "" || seen[ident] {
				continue
			}
			seen[ident] = true
			unique = append(unique, claim)
		}
		if len(unique) == 1 && strings.TrimSpace(unique[0].ItemID) == "" {
			usedPost[strings.TrimSpace(unique[0].Identity)] = onlyPost
			satisfied[onlyPost] = true
		}
	} else if postItems > 1 {
		// Multi-site publish tasks (e.g. 小红书 + CSDN + 知乎) often omit
		// item_id on each publish call. Mirror the fileItems > 1 1-to-1
		// matching: pair each unused verified complete post with an open post
		// item when every requested site is settled, so a 3-for-3 verified
		// multi-site publish closes as done instead of unverified.
		var open []string
		for _, item := range items {
			if item.Kind == desktopContractPost && !satisfied[item.ID] {
				open = append(open, item.ID)
			}
		}
		seen := map[string]bool{}
		var free []desktopPostClaim
		for _, claim := range desktopPostClaims(runID) {
			if !claim.Complete {
				continue
			}
			ident := strings.TrimSpace(claim.Identity)
			if ident == "" || seen[ident] || strings.TrimSpace(claim.ItemID) != "" || usedPost[ident] != "" {
				continue
			}
			seen[ident] = true
			free = append(free, claim)
		}
		if len(free) > 0 && len(open) > 0 && (len(free) < len(open) || len(desktopTaskSitesPending(runID)) == 0) {
			n := len(free)
			if len(open) < n {
				n = len(open)
			}
			for i := 0; i < n; i++ {
				usedPost[strings.TrimSpace(free[i].Identity)] = open[i]
				satisfied[open[i]] = true
			}
		}
	}
	if textItems == 1 && desktopVisibleTextDeliverable(runID, msg) {
		satisfied[onlyText] = true
	}
	if desktopVisibleTextDeliverable(runID, msg) {
		for _, id := range desktopTextClaims(runID) {
			item, ok := byID[id]
			if ok && item.Kind == desktopContractText {
				satisfied[id] = true
			}
		}
	}
	if len(satisfied) == len(items) {
		return agentservice.TaskOutcomeDone, "outputs delivered"
	}
	if len(satisfied) == 0 {
		return agentservice.TaskOutcomeUnverified, "output contract open"
	}
	return agentservice.TaskOutcomePartial, "output contract incomplete"
}

func rememberContractOutcome(run *agentservice.Run, msg *agentservice.Message, items []agent.DesktopDeliverable, outcome string) {
	payload, err := json.Marshal(items)
	if err != nil {
		return
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["output_contract"] = string(payload)
	msg.Metadata["output_contract_outcome"] = outcome
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	run.Metadata["output_contract"] = string(payload)
	run.Metadata["output_contract_outcome"] = outcome
}

var desktopExtractionPending sync.Map

// desktopContractWait is how long a receipt waits for an extraction that
// already started. A lone file is not completion while that read is open.
var desktopContractWait = 5 * time.Second

func noteDesktopExtractionPending(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopTouchRunEvidence(runID)
	desktopExtractionPending.Store(runID, struct{}{})
}

func desktopExtractionUnresolved(runID string) bool {
	if _, pending := desktopExtractionPending.Load(runID); !pending {
		return false
	}
	_, resolved := desktopOutputContractOf(runID)
	return !resolved
}

func desktopWaitForContract(runID string) (desktopOutputContract, bool) {
	if contract, ok := desktopOutputContractOf(runID); ok {
		return contract, true
	}
	if _, pending := desktopExtractionPending.Load(runID); !pending {
		return desktopOutputContract{}, false
	}
	deadline := time.Now().Add(desktopContractWait)
	for time.Now().Before(deadline) {
		if contract, ok := desktopOutputContractOf(runID); ok {
			return contract, true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return desktopOutputContract{}, false
}

func desktopPlanTurn(run *agentservice.Run) bool {
	return run != nil && run.Metadata != nil && strings.TrimSpace(run.Metadata["bot_phase"]) == "plan"
}

// desktopRunEvidenceTTL bounds how long per-run delivery evidence (file
// and text claims, output contracts, extraction markers) stays in memory.
// Receipts are finalized minutes after the last write and repeat finalizes
// land inside the same window, so twelve hours is far beyond every real
// consumer while keeping a long-running server's memory bounded. It is a
// var so tests can shrink it.
var desktopRunEvidenceTTL = 12 * time.Hour

var (
	desktopEvidenceAtMu sync.Mutex
	desktopEvidenceAt   = map[string]time.Time{}
)

func desktopRunFinishRecordExists(runID string) bool {
	_, err := os.Stat(desktopRunFinishRecordPath(runID))
	return err == nil
}

// desktopTouchRunEvidence refreshes a run's evidence clock and sweeps old
// evidence only after that run's finish record is durable. Age alone is not
// enough: a long-running task may write a deliverable and then continue for
// longer than the TTL, and deleting that evidence would turn its final
// receipt into a false missing-deliverable outcome. The sweep runs before
// the new write in the note functions, so even a zero TTL cannot delete the
// write that triggered it.
func desktopTouchRunEvidence(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	now := time.Now()
	desktopEvidenceAtMu.Lock()
	desktopEvidenceAt[runID] = now
	var expired []string
	for id, at := range desktopEvidenceAt {
		if id != runID && now.Sub(at) > desktopRunEvidenceTTL && desktopRunFinishRecordExists(id) {
			expired = append(expired, id)
			delete(desktopEvidenceAt, id)
		}
	}
	desktopEvidenceAtMu.Unlock()
	for _, id := range expired {
		desktopFileClaimMu.Lock()
		delete(desktopFileClaimsByRun, id)
		desktopFileClaimMu.Unlock()
		desktopTextClaimMu.Lock()
		delete(desktopTextClaimsByRun, id)
		desktopTextClaimMu.Unlock()
		desktopOutputContracts.Delete(id)
		desktopExtractionPending.Delete(id)
	}
}

var (
	desktopTextClaimMu     sync.Mutex
	desktopTextClaimsByRun = map[string][]string{}
)

type desktopFileClaim struct {
	ItemID      string
	Fingerprint string
	Ref         string
	Name        string
}

var (
	desktopFileClaimMu     sync.Mutex
	desktopFileClaimsByRun = map[string][]desktopFileClaim{}
)

func desktopNoteFileClaim(runID, itemID string, raw []byte, names ...string) {
	runID = strings.TrimSpace(runID)
	itemID = strings.TrimSpace(itemID)
	if runID == "" || len(raw) == 0 {
		return
	}
	fp := fileFingerprint(base64.StdEncoding.EncodeToString(raw))
	desktopTouchRunEvidence(runID)
	desktopFileClaimMu.Lock()
	desktopFileClaimsByRun[runID] = append(desktopFileClaimsByRun[runID], desktopFileClaim{ItemID: itemID, Fingerprint: fp, Name: firstDesktopFileClaimName(names)})
	desktopFileClaimMu.Unlock()
}

func firstDesktopFileClaimName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimSpace(names[0])
}

func desktopNoteFileRefClaim(runID, itemID, ref, name string) {
	runID = strings.TrimSpace(runID)
	itemID = strings.TrimSpace(itemID)
	ref = strings.TrimSpace(ref)
	if runID == "" || ref == "" {
		return
	}
	desktopTouchRunEvidence(runID)
	desktopFileClaimMu.Lock()
	desktopFileClaimsByRun[runID] = append(desktopFileClaimsByRun[runID], desktopFileClaim{ItemID: itemID, Ref: ref, Name: strings.TrimSpace(name)})
	desktopFileClaimMu.Unlock()
}

func desktopFileClaimKey(fingerprint, ref string) string {
	if strings.TrimSpace(fingerprint) != "" {
		return "bytes:" + strings.TrimSpace(fingerprint)
	}
	if strings.TrimSpace(ref) != "" {
		return "ref:" + strings.TrimSpace(ref)
	}
	return ""
}

func desktopFileClaims(runID string) []desktopFileClaim {
	desktopFileClaimMu.Lock()
	defer desktopFileClaimMu.Unlock()
	return append([]desktopFileClaim(nil), desktopFileClaimsByRun[strings.TrimSpace(runID)]...)
}

// desktopDeliveryVerificationFacts turns the host's own delivery records
// into verification evidence. These are not model claims: an attachment is
// already on the assistant reply, and desktopFileClaims are written only
// after the separate-message transport accepted the file. Counting them as
// message delivery is what prevents a missing inspection tool (for example
// pdftotext) from contradicting a file the server had already handed over.
func desktopDeliveryVerificationFacts(runID string, msg *agentservice.Message) []agentservice.VerificationFact {
	seen := map[string]bool{}
	var facts []agentservice.VerificationFact
	add := func(key, summary string) {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] || strings.TrimSpace(summary) == "" {
			return
		}
		seen[key] = true
		facts = append(facts, agentservice.VerificationFact{Kind: "message_sent_confirmed", Source: "desktop_deliver", Summary: summary})
	}
	if msg != nil {
		for _, att := range msg.Attachments {
			if (att.Delivery != agent.AttachmentDeliveryFile && att.Delivery != agent.AttachmentDeliveryShot) || strings.TrimSpace(att.Data) == "" {
				continue
			}
			name := strings.TrimSpace(att.FileName)
			if name == "" {
				name = "附件"
			}
			add("attachment:"+desktopFileClaimKey(fileFingerprint(att.Data), ""), fmt.Sprintf("文件 %s 已随回复发送（%d 字节）", name, att.Size))
		}
	}
	for _, claim := range desktopFileClaims(runID) {
		name := strings.TrimSpace(claim.Name)
		if name == "" {
			name = "文件"
		}
		key := desktopFileClaimKey(claim.Fingerprint, claim.Ref)
		add("claim:"+key, fmt.Sprintf("文件 %s 已作为独立聊天消息发送（%s）", name, desktopRuneHead(key, 80)))
	}
	return facts
}

func desktopNoteTextClaims(runID string, ids []string) {
	runID = strings.TrimSpace(runID)
	if runID == "" || len(ids) == 0 {
		return
	}
	desktopTouchRunEvidence(runID)
	desktopTextClaimMu.Lock()
	defer desktopTextClaimMu.Unlock()
	seen := map[string]bool{}
	for _, id := range desktopTextClaimsByRun[runID] {
		seen[id] = true
	}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		desktopTextClaimsByRun[runID] = append(desktopTextClaimsByRun[runID], id)
	}
}

func desktopTextClaims(runID string) []string {
	desktopTextClaimMu.Lock()
	defer desktopTextClaimMu.Unlock()
	return append([]string(nil), desktopTextClaimsByRun[strings.TrimSpace(runID)]...)
}

func desktopRunTookSteps(runID string) bool {
	desktopRecStateMu.Lock()
	steps := desktopRecRunSteps[runID]
	desktopRecStateMu.Unlock()
	return steps
}

// desktopSyncVisible copies a receipt sentence into send_to_user when that
// field is still empty. An ordinary reply with no measured outcome is left
// alone: clients show send_to_user, and this must not invent one.
func desktopSyncVisible(msg *agentservice.Message) {
	if msg == nil {
		return
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	outcome := strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey])
	if outcome == agentservice.TaskOutcomePartial {
		content := strings.TrimSpace(msg.Content)
		send := strings.TrimSpace(msg.Metadata["send_to_user"])
		// Do not short-circuit on TaskOutcomeNoticeAttached here:
		// desktopApplyOutcome sets that flag after prepending to msg.Content
		// without updating send_to_user, and this helper's job is precisely
		// to sync the noticed receipt into send_to_user.
		alreadyNoticed := strings.Contains(send, "这件还没完全做成")
		if content != "" && !alreadyNoticed {
			msg.Metadata["send_to_user"] = content
			msg.Metadata["send_to_user_kind"] = "report"
		}
		return
	}
	if strings.TrimSpace(msg.Metadata["send_to_user"]) != "" || strings.TrimSpace(msg.Content) == "" {
		return
	}
	content := strings.TrimSpace(msg.Content)
	outcome = strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey])
	receipt := outcome != "" || content == desktopUndeliveredSentence || strings.HasPrefix(content, "结果文件已经附在这条回复上：") || strings.HasPrefix(content, "这件我没做成") || strings.HasPrefix(content, "这件我没做完")
	if !receipt {
		return
	}
	msg.Metadata["send_to_user"] = content
	if strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "" {
		msg.Metadata["send_to_user_kind"] = "report"
	}
}

func desktopLedgerRunPost(entries []desktopLedgerEntry, runID string) (desktopLedgerEntry, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		// An unconfirmed submit is not "sent" (run_6840f5a1 would have
		// been answered 已经发出去了).
		if entries[i].Kind == "posted" && entries[i].Run == runID && entries[i].Detail != "submitted_unconfirmed" {
			return entries[i], true
		}
	}
	return desktopLedgerEntry{}, false
}

// desktopOutcomeSaysNotDone: the reply already tells the person it is not done.
var desktopOutcomeSaysNotDone = regexp.MustCompile(`没做成|没做完|未完成|没有完成|还没完成|还不能确认已经完成|没发出|未发布|没有发布|没发布|未提交|没有提交|未确认|还差|未执行|没有执行|没执行|没能完成|没有启动|没启动|没改成|改不了|没改成功|没成功|还没改上去|没能更新|没更新|未更新|没补上|没跑成|没能推进|做不了|无法完成|配额用完|还没落盘|被卡住的就一件`)

// desktopApplyOutcome marks a reply whose task is not done (blocked,
// partial, not_submitted, unconfirmed, awaiting_user) and, unless the reply
// already says so, starts it with one plain line and the measured evidence.
func desktopApplyOutcome(msg *agentservice.Message, outcome, why string) {
	if msg == nil || outcome == "" {
		return
	}
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["task_outcome"] = outcome
	// A machine round speaks in its own words. The model was told to say
	// what happened, and a fixed line in front of its sentence turned the
	// message into a machine receipt (2026-12-06, 小模型训练). The measured
	// state stays on the metadata for every host that reads it.
	if desktopMessageIsMachineOrigin(msg.Metadata) {
		return
	}
	if desktopNoticeAttached(msg.Metadata) {
		return
	}
	if line := desktopOutcomeNotice(outcome, why, msg.Content); line != "" {
		msg.Content = line + "\n" + msg.Content
		msg.Metadata[agentservice.TaskOutcomeNoticeAttached] = "1"
	}
}

// desktopContentIsStalePublishFailure reports a reply that only carries a
// generic/stale "missing publish proof" failure notice — when the host ledger
// already has a verified live post for this run, replacing that stale notice
// avoids printing contradictory "已确认发布" + "还缺发布成功的证据" in one bubble.
func desktopContentIsStalePublishFailure(content string) bool {
	c := strings.TrimSpace(content)
	if c == "" {
		return true
	}
	return strings.Contains(c, "还缺发布成功的证据") || strings.Contains(c, "这一步没能推进")
}

// desktopOutcomeNotice is the line put in front of a reply whose task is not
// done ("" when the reply already says so, or nothing needs saying).
func desktopOutcomeNotice(outcome, why, content string) string {
	if outcome == "awaiting_user" || outcome == "done" || desktopOutcomeSaysNotDone.MatchString(content) {
		return ""
	}
	// Do not prepend vague "这件还没完全做成" noise on top of a concrete
	// confirmed publish result, a completed QA/test report, or an explicit
	// human-action/takeover prompt.
	if outcome == "partial" && (strings.Contains(content, "已确认发布") || strings.Contains(content, "已发布") || strings.Contains(content, "桌面已经交给你") || strings.Contains(content, "桌面控制权已经交给你") || strings.Contains(content, "就差你确认") || strings.Contains(content, "请先点「人类接管」") || strings.Contains(content, "需要登录或验证") ||
		strings.Contains(content, "装好了也跑通了") || strings.Contains(content, "跑通了") || strings.Contains(content, "测完了") || strings.Contains(content, "测试完成") || strings.Contains(content, "实测通过") ||
		strings.Contains(content, "已交给") || strings.Contains(content, "已经交给") || strings.Contains(content, "结果出来会直接发到这里")) {
		return ""
	}
	// Do not prepend "后台任务还在跑" on top of a reply that already reports
	// the deliverable shipped/published/completed, states the background watcher
	// was stopped, already states in natural words that the work is running in
	// the background, or is an interactive A/B question.
	if outcome == "running" && (strings.Contains(content, "已经发上去了") || strings.Contains(content, "已发布") || strings.Contains(content, "已确认发布") || strings.Contains(content, "已经上线") || strings.Contains(content, "已上线") ||
		strings.Contains(content, "已决定停止") || strings.Contains(content, "已停止") || strings.Contains(content, "已停掉") || strings.Contains(content, "已经停掉") || strings.Contains(content, "已取消") || strings.Contains(content, "已结束") ||
		strings.Contains(content, "已做好") || strings.Contains(content, "已完成") || strings.Contains(content, "已签好") || strings.Contains(content, "可直接装机") ||
		strings.Contains(content, "正在后台") || strings.Contains(content, "后台打包") || strings.Contains(content, "后台构建") || strings.Contains(content, "后台运行") || strings.Contains(content, "后台训练") ||
		strings.Contains(content, "正在重新打包") || strings.Contains(content, "正在打包") || strings.Contains(content, "正在构建") || strings.Contains(content, "正在编译") ||
		strings.Contains(content, "重新构建") || strings.Contains(content, "还在跑") || strings.Contains(content, "出结果") ||
		strings.Contains(content, "好了我告诉你") || strings.Contains(content, "好了告诉你") || strings.Contains(content, "跑完告诉你") ||
		strings.Contains(content, "请输入：")) {
		return ""
	}
	line := map[string]string{
		"partial":       "这件还没完全做成，只完成了一部分。",
		"blocked":       "这件没做成，我已经停下，没有再重复尝试。",
		"not_submitted": "这件还没提交，内容没有发出去。",
		"unconfirmed":   "这件没做完：提交后没有拿到成功结果，我没有重复提交。",
		"running":       "后台任务还在跑，我会定时查看进度并告诉你。",
	}[outcome]
	// Internal diagnostic reasons stay on task_outcome_evidence metadata
	// instead of leaking raw English "（依据：...）" clauses into user replies.
	return line
}

// desktopRunOutcome: the measured outcome of a run's goals, or — for a run
// that worked on the desktop and ended with a question — awaiting_user. A
// question-only chat (no desktop step) has no outcome.
func desktopRunOutcome(runID string, msg *agentservice.Message) (string, string) {
	if oc, why, ok := desktopLongJobOutcome(runID); ok {
		// The work was handed off: a time-limit on this chat turn is not
		// a failure of the background job, which the watcher still polls.
		return oc, why
	}
	outcome, why := desktopRunOutcomeMeasured(runID, msg)
	// A run the watchdog ended (time or step budget, a loop, failures) is
	// not done, whatever its last step was (macmini training, Nov 11 11:09,
	// was recorded done after its time limit). A more specific not-done
	// cause found above stays.
	if stop, ok := desktopWatchdogStopped(runID); ok && (outcome == "" || outcome == agentservice.TaskOutcomeDone) {
		why := "stopped: " + desktopWatchdogWhy[stop]
		if snap, ok := desktopWatchdogSnapshot(runID); ok && snap.progressWhy != "" {
			why += "；最后一次可测的进展 " + snap.lastProgress.Format("15:04") + "：" + snap.progressWhy
		}
		if desktopRunEverWorked(runID) {
			return agentservice.TaskOutcomePartial, why
		}
		return agentservice.TaskOutcomeBlocked, why
	}
	return outcome, why
}

func desktopRunOutcomeMeasured(runID string, msg *agentservice.Message) (string, string) {
	outcome, why := desktopRecoveryOutcome(runID)
	// A post the site itself confirmed (from any step) settles the publish
	// part, whatever the publish action's own result was.
	outcome, why = desktopReconcileOutcome(runID, outcome, why)
	desktopRecStateMu.Lock()
	steps := desktopRecRunSteps[runID]
	desktopRecStateMu.Unlock()
	asked := steps && msg != nil && msg.Metadata["response_source"] == "ask_user"
	if outcome == "" && asked {
		return "awaiting_user", "waiting for the person's answer"
	}
	// A declared finish is the turn's outcome. A missing finish is not a
	// failure: the loop already offered one finish-only step, and the
	// measured result stands with evidence "undeclared".
	switch desktopDeclaredOutcome(runID) {
	case "done":
		if outcome != "" {
			break
		}
		if !steps {
			// No desktop step: this is a chat reply, not a half-finished task.
			return "", ""
		}
		if desktopRunWorked(runID) {
			return agentservice.TaskOutcomeDone, ""
		}
		return agentservice.TaskOutcomePartial, "finish said done but the run did no successful desktop work"
	case "ask_user":
		if outcome == "" && !asked {
			return agentservice.TaskOutcomeBlocked, "finish said ask_user but this turn did not call ask_user"
		}
	case "failed":
		if outcome == "" {
			return agentservice.TaskOutcomeBlocked, "the turn declared failed"
		}
	}
	if outcome == "" && steps && msg != nil && msg.Metadata["response_source"] != "ask_user" {
		// Nothing was done and the last step failed: the run stopped on a
		// failure, so it is blocked, never a quiet success (desktop_outage.go).
		if why, ok := desktopRunNeverWorked(runID); ok {
			return agentservice.TaskOutcomeBlocked, why
		}
		// Some work done, the last step failed and the reply itself says
		// it is not done: a failure reply always carries an outcome.
		if strings.TrimSpace(msg.Content) != "" && desktopOutcomeSaysNotDone.MatchString(msg.Content) && !desktopRunWorked(runID) {
			return agentservice.TaskOutcomePartial, "the last step failed"
		}
	}
	if outcome == "" && steps && msg != nil && strings.TrimSpace(msg.Content) != "" && desktopRunWorked(runID) {
		if _, stopped := desktopWatchdogStopped(runID); !stopped {
			return agentservice.TaskOutcomeDone, "undeclared"
		}
	}
	return outcome, why
}

// desktopRunWorked: the run executed desktop steps and its last one did not fail.
func desktopRunWorked(runID string) bool {
	desktopRecStateMu.Lock()
	steps := desktopRecRunSteps[runID]
	desktopRecStateMu.Unlock()
	if !steps {
		return false
	}
	if st := desktopRunForID(runID); st != nil {
		st.mu.Lock()
		failed := st.lastFailed
		st.mu.Unlock()
		return !failed
	}
	return true
}

// noDesktopTaskOutcomeMetadata measures a computerless bot's turn the way
// desktopTaskOutcomeMetadata measures a desktop one. There is no goal
// ledger and no finish action without the desktop tool, so the reply
// itself is the outcome: done when the run answered, awaiting_user when it
// stopped to ask. The stamp is what lets the service promote the reply
// into send_to_user, the sentence the feed shows (hub bot_69ee2c14,
// run_03efc35d 2026-11-16: a complete answer stored on the run never
// became a bubble, only the intake ack did).
func noDesktopTaskOutcomeMetadata(msg agentservice.Message) map[string]string {
	if strings.TrimSpace(msg.Metadata["response_source"]) == "ask_user" {
		return map[string]string{agentservice.TaskOutcomeKey: agentservice.TaskOutcomeAwaitingUser}
	}
	if strings.TrimSpace(msg.Content) != "" {
		return map[string]string{agentservice.TaskOutcomeKey: agentservice.TaskOutcomeDone}
	}
	return nil
}

// desktopTaskOutcomeMetadata is the assistant metadata the service turns
// into the run's task outcome at completion.
func desktopTaskOutcomeMetadata(runID string, msg agentservice.Message) map[string]string {
	if runID == "" {
		return nil
	}
	outcome, why := desktopRunOutcome(runID, &msg)
	if outcome == "" {
		desktopSideTake(runID)
		return nil
	}
	// The payment lifecycle is mechanical evidence, not model prose. A
	// verification run that produced no evidence closes as unverified here,
	// before the outcome is committed; a failed payment likewise cannot be a
	// done task merely because the model declared finish(done).
	desktopSettlePaymentEpisodeForOutcome(runID, outcome)
	if episode, _, ok := desktopPaymentEpisodeForRun(runID); ok && episode.ContinuationRun == strings.TrimSpace(runID) {
		switch episode.State {
		case desktopPaymentFailed:
			outcome = agentservice.TaskOutcomeBlocked
			if strings.TrimSpace(why) == "" {
				why = "payment failed"
			}
		case desktopPaymentUnverified:
			outcome = agentservice.TaskOutcomeUnverified
			if strings.TrimSpace(why) == "" {
				why = "payment result was not mechanically verified"
			}
		}
	}
	out := map[string]string{agentservice.TaskOutcomeKey: outcome}
	facts := desktopRunVerificationFacts(runID)
	facts = append(facts, desktopDeliveryVerificationFacts(runID, &msg)...)
	if len(facts) > 0 {
		out[agentservice.VerificationFactsKey] = agentservice.MarshalVerificationFacts(facts)
	}
	n := desktopOutcomeNotice(outcome, why, msg.Content)
	if outcome != agentservice.TaskOutcomeDone && outcome != "awaiting_user" {
		// The cause and what the run left behind (a draft, a click on
		// publish), even when the reply already says it is not done.
		if side := desktopSideNotice(runID); side != "" {
			n = strings.TrimSpace(n + "\n" + side)
		}
	} else {
		desktopSideTake(runID)
	}
	if fix := desktopPostCorrection(runID, msg.Content); fix != "" {
		n = strings.TrimSpace(fix + "\n" + n)
	} else if posted := desktopPostedNotice(runID, msg.Content); posted != "" {
		n = strings.TrimSpace(n + "\n" + posted)
	}
	if n != "" {
		out[agentservice.TaskOutcomeNoticeKey] = n
	}
	// The concrete extraction error (which may name a local path or a token)
	// lives in the contract store the extractor already wrote — this hook runs
	// at run completion, before the receipt reconcile, so it cannot rely on a
	// metadata key the reconcile only stamps later. Reading the contract
	// directly lands the cause in evidence while the generic `why` stays the
	// person-facing line.
	evidence := why
	if contract, ok := desktopOutputContractOf(runID); ok && contract.failed && strings.TrimSpace(contract.failWhy) != "" {
		evidence = "deliverable extraction failed: " + strings.TrimSpace(contract.failWhy)
	}
	if evidence != "" {
		out["task_outcome_evidence"] = desktopRuneHead(evidence, 300)
	}
	if fin, ok := desktopComposeRunFinish(runID, msg, outcome, why); ok {
		fin.Record = desktopRunFinishRecordPath(runID)
		if desktopStoreRunFinish(runID, msg.Content, why, fin) {
			// The TTL is a post-receipt recovery window. Start that window at
			// finalization, not at the possibly much older deliverable write.
			desktopTouchRunEvidence(runID)
			desktopClearRunFinishFacts(runID)
		}
		out["outcome_status"] = fin.Status
		out["outcome_results"] = strings.Join(fin.Results, "\n")
		out["outcome_blocker"] = fin.Blocker
		out["outcome_machine_target"] = fin.MachineTarget
		out["outcome_unblock"] = strings.Join(fin.Unblock, "\n")
		out["outcome_next"] = fin.Next
		if fin.Plan != "" {
			out["outcome_plan"] = fin.Plan
		}
		if fin.Remediated {
			out["outcome_remediated"] = "true"
		}
		if fin.Record != "" {
			out["outcome_record"] = fin.Record
		}
		out["send_to_user"] = fin.Sentence()
		if fin.Next == "ask_user" && msg.Metadata != nil {
			if question := desktopPlainResult(msg.Metadata["ask_user_question"]); question != "" {
				out["send_to_user"] = question
				out["send_to_user_kind"] = "ask"
			}
		}
		// A person-blocker escalation raised its question while this
		// finish was being composed. It reaches the client as the same
		// structured ask the ask_user tool produces, so the takeover
		// button is rendered from the bit instead of guessed from text.
		for key, value := range desktopEscalationAskMetadata(fin) {
			out[key] = value
		}
		if out["send_to_user_kind"] == "" {
			out["send_to_user_kind"] = "report"
		}
		if fin.Next != "improve" {
			desktopLongJobReconcileRun(runID, fin.Status)
		}
	} else if sentence, ok := desktopFinishSentence(runID); ok && sentence != "" {
		out["send_to_user"] = sentence
	}
	return out
}

// desktopPostedNotice names the posts this run verifiably published that the
// reply does not mention ("" when it mentions them all). A reply written
// after the run got stuck said 「三个平台都没有发布成功」 while the ledger had the
// 小红书 post as published (run_854d0758).
func desktopPostedNotice(runID, content string) string {
	if runID == "" {
		return ""
	}
	var lines []string
	seen := map[string]bool{}
	for _, key := range desktopLedgerKeysForRun(runID) {
		for _, e := range desktopLedgerEntries(key) {
			show, proved := desktopListProof(e.Host, e.URL)
			if e.Kind != "posted" || e.Run != runID || e.Detail == "submitted_unconfirmed" || !proved || seen[show] {
				continue
			}
			seen[show] = true
			if desktopReplyMentionsLink(content, show) {
				continue
			}
			siteLabel := e.Host
			if prof := browser.ProfileForURL(show); prof != nil {
				if friendly := desktopSiteName(prof); friendly != "" {
					siteLabel = friendly
				}
			}
			line := "已发布到 " + siteLabel
			if e.Title != "" {
				line += "：《" + e.Title + "》"
			}
			lines = append(lines, line+" "+show)
		}
	}
	return strings.Join(lines, "\n")
}

// desktopReplyLinkBare drops the landing query and hash. ?just_published=2
// is the same article as the path alone.
func desktopReplyLinkBare(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimRight(raw, "/")
}

// desktopConfirmedArticleLink is the public article URL without its landing
// query. A creator console is not an article, so it is not announced.
func desktopConfirmedArticleLink(raw string) string {
	pub := browser.PublicPostURL(strings.TrimSpace(raw))
	if pub == "" || browser.PublishURLIsBareOrigin(pub) {
		return ""
	}
	return desktopReplyLinkBare(pub)
}

// desktopReplyMentionsLink reports whether the reply already names this
// article. A longer path that only starts with the URL is a different link.
func desktopReplyMentionsLink(content, raw string) bool {
	raw = desktopReplyLinkBare(raw)
	if raw == "" {
		return false
	}
	rest := content
	for {
		i := strings.Index(rest, raw)
		if i < 0 {
			return false
		}
		end := i + len(raw)
		if end >= len(rest) || !desktopURLContinues(rest[end]) {
			return true
		}
		rest = rest[end:]
	}
}

func desktopURLContinues(b byte) bool {
	return b == '/' || b == '%' || b == '_' || b == '-' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

var watchdogNumberRe = regexp.MustCompile(`[0-9]+(\.[0-9]+)?`)

// watchdogNewShape reports output whose form, numbers aside, this run has
// not printed before. Re-running a check that prints the same lines with
// other numbers (a pixel diff, a pid probe, a file count) measures, it does
// not move the task: Bot 2 spent ~30 steps on "N px changed" after its
// screenshot existed, and each one counted as progress (papers 11-11
// 20:38-20:53). Measured results are judged before this, as metrics.
func watchdogNewShape(w *watchdogRun, action, norm string) bool {
	shape := watchdogNumberRe.ReplaceAllString(strings.Join(strings.Fields(norm), " "), "N")
	sum := sha1.Sum([]byte("shape|" + action + "|" + shape))
	k := "s:" + hex.EncodeToString(sum[:8])
	if w.seen[k] {
		return false
	}
	if len(w.seen) < 8192 {
		w.seen[k] = true
	}
	return true
}
