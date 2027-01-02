package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Hard timeout per desktop tool call. A step that never returns (seen live
// 10-22: a navigate follow-up hung >3 min and the run stalled with no event)
// is abandoned after MACLAW_DESKTOP_STEP_TIMEOUT seconds (default 90) and
// recorded with failure class timeout. Shell, install and batch actions have
// their own limits and get MACLAW_DESKTOP_STEP_TIMEOUT_LONG (default 900).
// 0 disables the hard timeout.

const (
	desktopStepTimeoutEnv     = "MACLAW_DESKTOP_STEP_TIMEOUT"
	desktopStepTimeoutLongEnv = "MACLAW_DESKTOP_STEP_TIMEOUT_LONG"
)

var desktopStepLongActions = map[string]bool{
	"bash": true, "install": true, "task_run": true, "skill_run": true, "deliver": true,
	"app_run": true, "computer": true, "file_write": true,
}

// operateDesktopFunc is swapped in tests.
var operateDesktopFunc = operateDesktop

func desktopEnvSeconds(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return def
	}
	return time.Duration(f * float64(time.Second))
}

func desktopStepTimeout(action string) time.Duration {
	if desktopStepLongActions[action] {
		return desktopEnvSeconds(desktopStepTimeoutLongEnv, 900*time.Second)
	}
	if action == "publish" {
		// The publish pipeline bounds each of its own steps and reports
		// where it stopped (and whether submit was clicked); killing it
		// earlier reopens the tab mid-publish and loses that report.
		return desktopEnvSeconds(desktopStepTimeoutEnv+"_PUBLISH", 900*time.Second)
	}
	if action == "open_screen" {
		// Opening an Android (redroid) desktop can spend up to
		// desktop.RedroidFirstBootWait (3m) in adb connect + boot_completed,
		// and desktopHubClientFromEnv already gives Session desktop.RedroidOpenBudget (4m).
		// Cutting open_screen off at the 90s default kills a healthy cold boot mid-way.
		return desktopEnvSeconds(desktopStepTimeoutEnv+"_OPEN_SCREEN", desktop.RedroidOpenBudget+15*time.Second)
	}
	if action == "navigate" {
		// A navigate that has not returned in 45s is a hung tab; the
		// unstick path reopens it, so waiting longer only costs time.
		return desktopEnvSeconds(desktopStepTimeoutEnv, 45*time.Second)
	}
	return desktopEnvSeconds(desktopStepTimeoutEnv, 90*time.Second)
}

type desktopStepOutcome struct {
	out string
	err error
}

// desktopPersonWait records that a step is paused because the person is
// using the bot's display. The hard step timeout reads it so that the wait is
// reported as a person hold, never as a hung or slow page: no unstick, no
// timeout failure class, and no learned "avoid" lesson for a method that was
// never allowed to run.
type desktopPersonWait struct {
	mu    sync.Mutex
	held  bool
	why   string
	since time.Time
}

type desktopPersonWaitKey struct{}

func withDesktopPersonWait(ctx context.Context) (context.Context, *desktopPersonWait) {
	st := &desktopPersonWait{}
	return context.WithValue(ctx, desktopPersonWaitKey{}, st), st
}

func desktopPersonWaitFrom(ctx context.Context) *desktopPersonWait {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(desktopPersonWaitKey{}).(*desktopPersonWait)
	return st
}

func (p *desktopPersonWait) begin(why string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.held {
		p.held = true
		p.why = why
		p.since = time.Now()
	}
}

func (p *desktopPersonWait) release() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.held = false
	p.mu.Unlock()
}

func (p *desktopPersonWait) snapshot() (bool, string, time.Duration) {
	if p == nil {
		return false, "", 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.held {
		return false, "", 0
	}
	return true, p.why, time.Since(p.since)
}

func operateDesktopWithTimeout(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	limit := desktopStepTimeout(action)
	desktopNoteFormInput(scope, action)
	// The step's end is reported here, once, when the operation really
	// returns; the operation's own nested calls do not report it.
	endCtx := ctx
	ctx = withDesktopStepEnd(ctx, nil)
	if limit <= 0 {
		defer desktopStepEnded(endCtx)
		return operateDesktopFunc(ctx, scope, args)
	}
	stepCtx, cancel := context.WithTimeout(ctx, limit)
	stepCtx, personWait := withDesktopPersonWait(stepCtx)
	defer cancel()
	opFn := operateDesktopFunc
	done := make(chan desktopStepOutcome, 1)
	go func() {
		defer desktopStepEnded(endCtx) // the step's real end, also after a timeout
		defer func() {
			if r := recover(); r != nil {
				done <- desktopStepOutcome{err: fmt.Errorf("desktop %s failed: %v", action, r)}
			}
		}()
		out, err := opFn(stepCtx, scope, args)
		done <- desktopStepOutcome{out, err}
	}()
	select {
	case r := <-done:
		// The wait goroutine may return the step context's own deadline error
		// just before this select sees stepCtx.Done(): either way the step
		// ended while paused for the person, not on a hung page.
		if r.err != nil && stepCtx.Err() != nil && ctx.Err() == nil {
			if note, ok := desktopPersonHoldNote(action, scope, personWait); ok {
				return note, nil
			}
		}
		if desktopPageHung(r.out, r.err) && desktopUnstickDue(scope) {
			if note := desktopUnstickAfterTimeout(scope, action, args); note != "" {
				if r.err != nil {
					return "", fmt.Errorf("%v; %s", r.err, note)
				}
				return r.out + "\n" + note, nil
			}
		}
		if r.err == nil {
			r.out += desktopMenuAfterTypingNote(action, args)
		}
		return r.out, r.err
	case <-stepCtx.Done():
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			// The caller's deadline (a goal's reserved attempt time) expired
			// at the same tick as the hard step cap; the timer goroutine may
			// not have marked ctx.Err() yet. Attribute the stop to the
			// reservation, not the hard timeout, so recovery reports "the
			// attempt time its goal had left" deterministically.
			<-ctx.Done()
			return "", ctx.Err()
		}
		if note, ok := desktopPersonHoldNote(action, scope, personWait); ok {
			return note, nil
		}
		log.Printf("[desktop-step] action=%s timed out after %s (hard step timeout)", action, limit)
		desktopDropStuckBinding(scope)
		if note := desktopUnstickAfterTimeout(scope, action, args); note != "" {
			return "", fmt.Errorf("desktop %s timed out after %ds (hard step timeout); %s", action, int(limit.Seconds()), note)
		}
		if action == "open_screen" {
			return "", fmt.Errorf("desktop open_screen timed out after %ds (hard step timeout); the desktop service did not become ready in time", int(limit.Seconds()))
		}
		return "", fmt.Errorf("desktop %s timed out after %ds (hard step timeout); take a screenshot to see the real state, use a different action, or call request_takeover", action, int(limit.Seconds()))
	}
}

// desktopPersonHoldNote reports a step that ended while desktopWaitForPerson
// was waiting for the person to leave the bot's display. The step did not
// hang: unstick would reload a page nobody is working on, and the timeout
// failure class would block the method for the rest of the run (run_e93,
// 2026-12-15: three person holds reported as "desktop is slow", script
// blocked and the run finished blocked).
func desktopPersonHoldNote(action string, scope agentruntime.Scope, pw *desktopPersonWait) (string, bool) {
	held, why, waited := pw.snapshot()
	if !held {
		return "", false
	}
	log.Printf("[desktop-step] action=%s paused while the person holds the desktop (reason=%s, waited %s); not a page timeout", action, why, waited.Round(time.Second))
	code := desktopReasonPersonBusy
	if why == "takeover" {
		code = desktopReasonTakeoverPending
	}
	desktopNoteReasonCode(scope.RunID, code, "the person has the bot's display")
	return fmt.Sprintf(desktopStillHeldNote, int(waited.Seconds())), true
}

// desktopEmitStepStart writes a step_start event before the call runs, so a
// step that hangs is visible in the run file.
func desktopEmitStepStart(scope, owner agentruntime.Scope, args map[string]any, model string) {
	if !desktopEventsEnabled() {
		return
	}
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if !desktopActionAllowed(action) {
		action = "invalid"
	}
	ev := desktopEvent{Event: "step_start", Model: model, Action: action, Args: desktopTrajectoryArgs(args)}
	if st := desktopRunFor(owner); st != nil {
		st.mu.Lock()
		ev.Step, ev.Site = st.seq+1, st.site
		st.mu.Unlock()
	}
	desktopEmit(scope, ev)
}

// desktopUnstickFunc is swapped in tests.
var desktopUnstickFunc = func(ctx context.Context, scope agentruntime.Scope, url string) (map[string]any, error) {
	return desktopCtlCall(ctx, scope, "", map[string]any{"op": desktop.CtlBotState, "unstick": url})
}

// desktopUnstickAfterTimeout: a browser step that hit the hard timeout most
// often sits on a tab whose renderer hung (10-22: zhuanlan.zhihu.com/write
// kept loading and every later screenshot, probe and app_list timed out at
// 90 s for 8 minutes). The supervisor closes that tab through the browser's
// DevTools endpoint and opens its URL again; the model is told so.
// Isolated bot displays only. MACLAW_DESKTOP_UNSTICK=off disables it.
func desktopUnstickAfterTimeout(scope agentruntime.Scope, action string, args map[string]any) string {
	if desktopStepLongActions[action] || action == "open_screen" || !desktopIsolatedBot(scope) {
		return ""
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_DESKTOP_UNSTICK"))); v == "off" || v == "0" || v == "false" {
		return ""
	}
	if action != "navigate" && desktopRouteDown(scope.RunID) {
		log.Printf("[desktop-step] unstick after %s timeout skipped: the browser route is down", action)
		return desktopRouteDownNote
	}
	if action != "navigate" && desktopFormDirty(scope) {
		// Closing the tab would throw away what the bot (or the person)
		// typed and uploaded: papers 10-31 05:50 / 05:57 a slow screenshot on
		// the filled Xiaohongshu editor reopened an empty publish page.
		log.Printf("[desktop-step] unstick after %s timeout skipped: the page holds entered content", action)
		return "the page was slow to answer but holds content you entered, so it was NOT closed or reloaded. Wait a few seconds, then probe or screenshot the current page and continue from what is already filled; do not navigate to the page again or re-enter the content"
	}
	url := ""
	if action == "navigate" {
		url = strings.TrimSpace(desktopArg(args, "url"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := desktopUnstickFunc(ctx, scope, url)
	if err != nil {
		log.Printf("[desktop-step] unstick after %s timeout failed: %v", action, err)
		return ""
	}
	res, _ := out["unstick"].(map[string]any)
	if done, _ := res["done"].(bool); !done {
		why, _ := res["why"].(string)
		log.Printf("[desktop-step] unstick after %s timeout not done: %v", action, why)
		if strings.HasPrefix(why, "alive") {
			return desktopSlowPageNote
		}
		return ""
	}
	reopened, _ := res["reopened"].(string)
	closed, _ := res["closed"].(string)
	log.Printf("[desktop-step] unstick after %s timeout: closed=%s reopened=%s", action, closed, reopened)
	desktopEmitNote(scope, "page_unstick", "bot", "closed "+closed+" reopened "+reopened)
	return "the browser tab had stopped responding (" + closed + "); it was closed and opened again at " + reopened + " and is ready. Continue with your next page action on it (script, probe or rich_fill); no screenshot is needed and do not repeat the same navigate"
}

// desktopDropStuckBinding: the step that timed out is still running and
// still holds its desktop binding's lock (10-22 run_d28648ae / run_5c2a8086:
// a navigate hung on a CDP call that ignores the context, and every later
// screenshot, probe and app_list waited on that lock until its own 90 s
// timeout, run after run). The stuck binding is taken out of the map so the
// next step opens a fresh one; the old goroutine drops it when it returns.
func desktopDropStuckBinding(scope agentruntime.Scope) {
	userKey, err := desktopUserKey(scope)
	if err != nil {
		return
	}
	value, ok := desktopBindings.Load(userKey)
	if !ok {
		return
	}
	binding, _ := value.(*desktopBinding)
	if binding == nil {
		return
	}
	if binding.mu.TryLock() {
		binding.mu.Unlock()
		return
	}
	if desktopBindings.CompareAndDelete(userKey, value) {
		log.Printf("[desktop-step] dropped a desktop binding held by a hung step user=%s", userKey)
	}
}

// A step can come back on its own budget with the page silent (a CDP
// Runtime.evaluate timeout) before the hard step timeout fires; that is the
// same hung renderer, so the tab is reopened the same way, at most once a
// minute per desktop.
var desktopPageHungRe = regexp.MustCompile(`cdp timeout: (Runtime\.evaluate|Page\.enable)|page did not answer`)

func desktopPageHung(out string, err error) bool {
	if err != nil && desktopPageHungRe.MatchString(err.Error()) {
		return true
	}
	return desktopPageHungRe.MatchString(out)
}

var (
	desktopUnstickMu   sync.Mutex
	desktopUnstickLast = map[string]time.Time{}
)

// desktopFormInputActions put content into the page that a reload loses.
var desktopFormInputActions = map[string]bool{"rich_fill": true, "type": true, "upload": true, "batch": true, "computer": true, "clipboard_set": true}

var (
	desktopFormMu    sync.Mutex
	desktopFormInput = map[string]time.Time{}
)

const desktopFormDirtyFor = 20 * time.Minute

func desktopFormKey(scope agentruntime.Scope) string {
	return scope.TenantID + "/" + scope.UserID + "/" + scope.RunID
}

// desktopNoteFormInput: called before an input action and on a takeover;
// navigate starts a new page and clears it.
func desktopNoteFormInput(scope agentruntime.Scope, action string) {
	desktopFormMu.Lock()
	defer desktopFormMu.Unlock()
	key := desktopFormKey(scope)
	if action == "navigate" {
		delete(desktopFormInput, key)
		return
	}
	if desktopFormInputActions[action] || action == "request_takeover" {
		desktopFormInput[key] = time.Now()
	}
	for k, at := range desktopFormInput {
		if time.Since(at) > desktopFormDirtyFor {
			delete(desktopFormInput, k)
		}
	}
}

func desktopFormDirty(scope agentruntime.Scope) bool {
	desktopFormMu.Lock()
	defer desktopFormMu.Unlock()
	at, ok := desktopFormInput[desktopFormKey(scope)]
	return ok && time.Since(at) < desktopFormDirtyFor
}

func desktopUnstickDue(scope agentruntime.Scope) bool {
	key := scope.TenantID + "/" + scope.UserID
	desktopUnstickMu.Lock()
	defer desktopUnstickMu.Unlock()
	if time.Since(desktopUnstickLast[key]) < time.Minute {
		return false
	}
	desktopUnstickLast[key] = time.Now()
	return true
}

// desktopSlowPageNote: the tab answered, so the step was slow from load.
const desktopSlowPageNote = "the page is alive but the desktop is slow right now (load), so nothing was closed or reloaded. Wait 5-10 s (action=wait), then probe the current page and continue from its state; do not navigate to it again or re-enter content"

// desktopMenuTriggerRe: typed text that opens a site's topic, mention or
// autocomplete menu. 10-31 Xiaohongshu: "#话题" in the body left the topic
// dropdown open over 发布; the bot could not find the button and asked the
// person to take over.
var desktopMenuTriggerRe = regexp.MustCompile(`(^|[\s，。,.!?！？])[#＃@][^\s#＃@]`)

func desktopMenuAfterTypingNote(action string, args map[string]any) string {
	if action != "rich_fill" && action != "type" && action != "batch" {
		return ""
	}
	text := desktopArg(args, "text")
	if action == "batch" {
		if b, err := json.Marshal(args["plan"]); err == nil {
			text = string(b)
		}
	}
	if !desktopMenuTriggerRe.MatchString(text) {
		return ""
	}
	return "\nnote: the text has # or @, which opens a topic/mention dropdown on many sites (Xiaohongshu, Weibo, Douyin). Before looking for the next button: pick the topic from that menu or press Escape / click a blank area of the page to close it, then probe again; an open dropdown hides buttons such as 发布."
}
