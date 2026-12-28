package main

import (
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"log"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// Failure-class guard. The repeat guard only sees identical calls; a stuck
// model also varies the arguments while using the same broken method (a
// different script that the editor ignores again, another cross-origin
// navigate). The same intent class failing with the same error class twice
// in a run blocks that intent class for the rest of the run: the second
// failure carries a warning, later calls of that class are refused with
// guidance to switch interface or request a takeover.

const desktopFailClassLimit = 2

// desktopIntentClass groups calls that use the same method.
func desktopIntentClass(action string, args map[string]any) string {
	switch action {
	case "app_run", "computer":
		raw := args["steps"]
		if action == "computer" {
			raw = desktopComputerActions(args)
		}
		if desktopStepsInsertedText(raw) != "" {
			return action + ":text_input"
		}
		return action
	case "navigate":
		// A navigate timeout reopens the tab, and one site hanging says
		// nothing about another: block per host, so a run whose first site
		// hung can still open the next one (XHS-22 was left on a dead tab).
		if u, err := url.Parse(desktopArg(args, "url")); err == nil && u.Host != "" {
			return "navigate:" + strings.TrimPrefix(u.Host, "www.")
		}
		return action
	case "click":
		if desktopArg(args, "ref") != "" {
			return "click:ref"
		}
		return "click:text"
	}
	return action
}

// desktopInfraErrRe: the browser, the desktop or the network did not answer
// (run_854d0758: "cdp timeout: Page.navigate", "could not open the editor").
var desktopInfraErrRe = regexp.MustCompile(`cdp timeout|cdp dial|cdp websocket connection failed|discover targets:|bad handshake|i/o timeout|page\.navigate \(id=|could not open the editor|verify page did not load|websocket: |target closed|no such target|connection (refused|reset)|browser is not (running|reachable)`)

// desktopBadArgsErrRe: the call was refused because its arguments did not
// match the action's schema — a step without "action", an action that does
// not exist, a field the action does not take. The tool's own message says
// how to rewrite the call, but a model that keeps the same method and only
// reshapes the arguments gets the same error again. The failure therefore
// needs a class of its own: without one the run counts it as a method that
// might still work and keeps going (run_9c232bcd sent seven malformed
// app_run calls, each shaped a little differently, and never got told to
// stop using that method).
var desktopBadArgsErrRe = regexp.MustCompile(`each step needs "action"|action type ".*" is not allowed|desktop steps must be an array|desktop steps accept |desktop key ".*" is not allowed|requires (x and y|a coordinate|start_coordinate|key or text|text|keys|a window name|an element id|a path of)|direction must be up, down, left, or right|amount must be 1 to |duration must be above 0 and at most|repeat must be 0 to 50|text is too long or invalid`)

// desktopIntentClassFor is desktopIntentClass with publish blocked per target
// site: one site timing out says nothing about the others of a multi-site
// task (run_854d0758 had publish blocked for 知乎, CSDN and 小红书 alike by two
// 知乎 timeouts).
func desktopIntentClassFor(scope agentruntime.Scope, action string, args map[string]any) string {
	if action == "publish" {
		return "publish:" + desktopPublishSiteFor(scope, args)
	}
	return desktopIntentClass(action, args)
}

// desktopErrorClass names the failure a step ended with, or "".
func desktopErrorClass(out string, err error) string {
	msg := ""
	if err != nil {
		msg = strings.ToLower(err.Error())
	}
	switch {
	case strings.Contains(out, browser.LoginWallMarker) || strings.Contains(msg, strings.ToLower(browser.LoginWallMarker)):
		return "login_wall"
	case strings.Contains(out, desktopNotAppliedMarker) || strings.Contains(msg, "not applied") || strings.Contains(msg, "未生效"):
		return "not_applied"
	case strings.Contains(msg, "cross-origin") || strings.Contains(msg, "cross_origin"):
		return "cross_origin_block"
	case err == nil:
		return ""
	case desktopBadArgsErrRe.MatchString(msg):
		// The arguments never matched the action's schema, so nothing ran.
		// Reshaping them again fails the same way: the class blocks the
		// intent after the second time instead of counting it as a method
		// that might still work.
		return "bad_args"
	case desktopIsNodeOfflineError(err.Error()):
		return "desktop_node_offline"
	case strings.Contains(msg, "no docker service is assigned") || strings.Contains(msg, "desktop service was not recorded") ||
		desktopSupervisorWarmRe.MatchString(msg):
		return "desktop_unavailable"
	case desktopInfraErrRe.MatchString(msg):
		// The browser or the network did not answer: not a lesson about
		// the method (no "avoid" experience), blocked per site.
		return "infra_timeout"
	case strings.Contains(msg, "rich_text_dom_write"):
		return "rich_text_dom_write"
	case strings.Contains(msg, "publish_needs_confirmation"):
		return "publish_needs_confirmation"
	case strings.Contains(msg, "page script failed"):
		return "script_error"
	case strings.Contains(msg, "is stale") || strings.Contains(msg, "not found") || strings.Contains(msg, "no element") ||
		strings.Contains(msg, "no match") || strings.Contains(msg, "找不到") || strings.Contains(msg, "未找到"):
		return "element_not_found"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "timed out") || strings.Contains(msg, "超时"):
		return "timeout"
	}
	return ""
}

// desktopClearPublishConfirmBlock lifts any publish_needs_confirmation method
// block once the person has approved publishing, so a policy refusal before
// approval never permanently bans action=publish afterwards.
func desktopClearPublishConfirmBlock(scope agentruntime.Scope) {
	st := desktopRunFor(scope)
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for intent, class := range st.blocked {
		if class == "publish_needs_confirmation" {
			delete(st.blocked, intent)
			delete(st.blockedAt, intent)
		}
	}
	for key := range st.failures {
		if strings.HasSuffix(key, "|publish_needs_confirmation") {
			delete(st.failures, key)
		}
	}
}

// desktopFailClassCheck refuses a call whose intent class is blocked.
func desktopFailClassCheck(scope agentruntime.Scope, action string, args map[string]any) error {
	st := desktopRunFor(scope)
	if st == nil || desktopRepeatExempt[action] {
		return nil
	}
	intent := desktopIntentClassFor(scope, action, args)
	st.mu.Lock()
	class := st.blocked[intent]
	if class == "infra_timeout" {
		if at, ok := st.blockedAt[intent]; ok && time.Since(at) >= desktopInfraBlockTTL {
			// Infrastructure blocks expire: the service may well be back.
			delete(st.blocked, intent)
			delete(st.blockedAt, intent)
			for key := range st.failures {
				if strings.HasPrefix(key, intent+"|") && strings.HasSuffix(key, "|infra_timeout") {
					delete(st.failures, key)
				}
			}
			class = ""
			log.Printf("[desktop-guard] intent=%s infra block expired after %s", intent, desktopInfraBlockTTL)
		}
	}
	st.mu.Unlock()
	if class == "" {
		return nil
	}
	if class == "infra_timeout" && desktopOutageWasSeen(scope.RunID) && desktopHealTake(scope.RunID) {
		// The block came from a desktop service outage, not from this
		// method: the call itself waits for the service (desktop_outage.go).
		log.Printf("[desktop-guard] intent=%s infra-blocked during a desktop service outage: let through", intent)
		return nil
	}
	if class == "infra_timeout" && desktopHealActions[action] && desktopRouteEverFailed(scope.RunID) && desktopHealTake(scope.RunID) {
		// The route to the browser is healed by the call itself before it
		// counts again (desktop_heal.go); refusing it would leave the run
		// no way to find out the browser is back.
		log.Printf("[desktop-guard] intent=%s infra-blocked: let through to heal the browser route", intent)
		return nil
	}
	log.Printf("[desktop-guard] refused intent=%s after error_class=%s x%d", intent, class, desktopFailClassLimit)
	return fmt.Errorf("refused: method %s already failed with %s %d times in this run, so it is blocked. %s", intent, class, desktopFailClassLimit, desktopFailClassAdvice(class))
}

// desktopFailClassRecord counts a finished call and returns a warning to add
// when it just blocked its intent class.
func desktopFailClassRecord(scope agentruntime.Scope, action string, args map[string]any, out string, err error) string {
	st := desktopRunFor(scope)
	if st == nil || desktopRepeatExempt[action] {
		return ""
	}
	if action == "navigate" && desktopErrorClass(out, err) == "" {
		if err == nil {
			desktopClearRunBlockerClasses(scope.RunID, "desktop_node_offline", "desktop_unavailable")
		}
		// A new page is a new place: a script or ref that failed on the
		// editor says nothing about the published article page. run_ebb07460
		// had two topic scripts fail on /edit, so the read-back script on
		// /p/<id> was refused and the reply had no read-back.
		st.mu.Lock()
		for key := range st.failures {
			if desktopPageBoundIntent(strings.SplitN(key, "|", 2)[0]) {
				delete(st.failures, key)
			}
		}
		for intent := range st.blocked {
			if desktopPageBoundIntent(intent) {
				delete(st.blocked, intent)
			}
		}
		st.mu.Unlock()
		return ""
	}
	class := desktopErrorClass(out, err)
	machineClass, machineTarget := desktopMachineConditionForStep(action, out, err)
	if machineClass != "" && (class == "" || class == "timeout" || class == "infra_timeout") {
		// A step that could not reach a private address names a machine
		// condition, not a fault of the method: the probe took a route
		// that cannot reach the person's network. It outranks the
		// generic timeout class, or the condition is never named and the
		// duty keeps waiting for the person (2026-12-13: the probe timed
		// out on 192.168.1.155 and the duty parked on 「waiting for
		// your answer」 for hours).
		class = machineClass
		desktopNoteRunMachineTarget(scope.RunID, machineTarget)
	}
	if class != "" {
		desktopNoteRunBlocker(scope.RunID, class)
	}
	if class == "" {
		if err == nil {
			desktopClearRunBlockerClasses(scope.RunID, "desktop_node_offline", "desktop_unavailable")
		}
		return ""
	}
	if desktopColdStart(err) {
		// The bot's screen was still opening: nothing about the method.
		return ""
	}
	intent := desktopIntentClassFor(scope, action, args)
	st.mu.Lock()
	if st.failures == nil {
		st.failures = map[string]int{}
		st.blocked = map[string]string{}
	}
	key := intent + "|" + class
	st.failures[key]++
	n := st.failures[key]
	if n >= desktopFailClassLimit {
		st.blocked[intent] = class
		if class == "infra_timeout" {
			if st.blockedAt == nil {
				st.blockedAt = map[string]time.Time{}
			}
			st.blockedAt[intent] = time.Now()
		}
	}
	st.mu.Unlock()
	log.Printf("[desktop-guard] intent=%s error_class=%s count=%d", intent, class, n)
	if class == "login_wall" {
		// A wall is not fixed by retrying: ask for the person at once.
		return "\n\nLogin wall: " + desktopFailClassAdvice(class)
	}
	if n < desktopFailClassLimit {
		return ""
	}
	return fmt.Sprintf("\n\nMethod blocked: %s has now failed with %s %d times in this run. Further %s calls will be refused. %s", intent, class, n, intent, desktopFailClassAdvice(class))
}

// desktopPageBoundIntent is a method whose failures belong to one page.
func desktopPageBoundIntent(intent string) bool {
	switch intent {
	case "script", "probe", "type", "press", "click:ref", "click:text", "rich_fill":
		return true
	}
	return false
}

func desktopFailClassAdvice(class string) string {
	switch class {
	case "not_applied":
		return "Switch interface: click into the editor and use real input (clipboard_set then app_run key ctrl+v, or app_run type), then verify with probe/screenshot — or call request_takeover."
	case "cross_origin_block":
		return "Switch interface: navigate explicitly to the target site in its own tab (navigate with the full URL), use the site's own link/button, or call request_takeover."
	case "element_not_found":
		return "Switch interface: probe again for fresh refs, use a screenshot and click by position (app_run/computer), or the accessibility tree — or call request_takeover."
	case "login_wall":
		return "The site shows a sign-in form, a captcha/安全验证 check, or stays blank. Do not wait or retry: call request_takeover so the person signs in or passes the check, then continue."
	case "infra_timeout":
		return "The browser or the site did not respond: this is the infrastructure, not your method. Take a screenshot or probe to see the real state, continue with the other parts of the task, call request_takeover, or report this part as blocked with the error."
	case "desktop_unavailable":
		return "This bot has no usable computer. Do not retry desktop actions or request a takeover: finish as failed and say the bot must be moved to a node with desktop service or use the cloud computer."
	case "timeout":
		return "Switch interface: take a screenshot to see the real state and use a different action, or call request_takeover."
	case "bad_args":
		return "Switch interface: the arguments were rejected before anything ran, so sending this action again with reshaped arguments fails the same way. Do not send this action again with reshaped arguments. Use a different action instead (a single click or key step, a screenshot, or bash), or call request_takeover."
	case desktopMachineConditionClass:
		return "The machine you need is on the person's own network and this cloud desktop cannot open it directly. Reach it through the relay (local_computer action=find_host, then action=tunnel_open and use the returned 127.0.0.1 port), and if the relay says their computer is offline, park this step instead of reporting that the other machine is off."
	}
	return "Use a different method or call request_takeover."
}
