package guiapp

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// MergedBrowserToolName is the single tool name that replaces the many browser_*
// tool definitions in the LLM context.
const MergedBrowserToolName = "browser"

const mergedBrowserToolDescription = `Browser automation tool (merged entrypoint). Select behavior with action.

Session:
- session_start: start or reuse a stable browser session; returns session_id
- session_stop: stop a browser session handle without killing the browser process
- connect: alias for session_start; defaults to persistent login/cookies
- close: disconnect CDP without killing the browser
- info: current page title, URL, load state
- list_pages: list tabs
- switch_page: switch tab

Page actions:
- navigate: open URL
- probe: interactive refs only; use this before one script, or before a same-page task_run, and again after a batch stops
- observe: full snapshot with page text; use for one control when probe refs are not enough
- click: click by ref, selector, or visible text
- type: type text by ref/selector, or into current focused editable element; set content_format="markdown" for rich editors/article publishing
- hover, press, dialog: open menus, send keys, accept/dismiss JS alerts
- select, scroll, back, refresh, set_files (select/scroll/set_files accept ref)
- extract, wait
- Optional expect= url_contains:… / text:… / ref_appears:@eN / dialog. Required on a lone submit/publish click or navigate. Not required when that submit is the last task_run step; the batch stops and returns the page. Links/tabs do not need expect. A browser_challenge checking state forbids navigate/refresh/click; probe reuses the current document's wait. If page flags include captcha_widget, or the page is a QR sign-in or a passkey, call request_takeover and probe after the person finishes.
- submit_secret: password, otp, or authenticator. Pass method and ref from probe. submission is fill, enter, or click; click also needs submit_ref. Never pass the secret. The person types it on the preview card.
- request_takeover: captcha, qr, passkey, or a step the person must do on the page. reason is optional.

Batch:
- script: one page script after probe. click("保存") or click("button.primary") clicks. type("#q", "weather") types. select("状态", "完成") chooses an option. press("Enter"), scroll(600), and waitFor("下一步", 3000) stay in that same script. Optional name, kebab-case such as save-draft, stores a script that finishes. skill_list shows saved scripts. skill_run repeats one on the same site without another probe. The script must not read cookies, storage, or passwords, and must not type into a password or card field.
- task_run, task_status, task_verify, list_flows; task_run runs a short ref sequence in one call, skips a full observe between steps, and returns one snapshot at the end. It stops early on navigate, submit, dialog, a URL change, a same-URL view change, or an unchanged submit. Do not observe again before the next batch; probe. Type steps support focused editable input after click, plus params.content_format="markdown" or top-level content_format="markdown"

All page actions require session_id. First call browser(action="session_start") or browser(action="connect"). Same-page work is probe once, then one script. task_run remains for a short ref sequence. A single click or type still observes. Use persistent for normal work; isolated is clean debug only. Browser process lifetime is managed by the app, not by tool calls. eval, click_at, and screenshots are not part of the stable path. action=script is the sandboxed batch. The page stays in the MaClaw preview, not a separate window. Before paying, call browser(action="confirm_order", item, shop, address, amount) and wait; do not click pay and do not write the confirmation yourself. An ordinary login password or one-time code uses submit_secret. Captcha, QR sign-in, passkeys, and payment/bank authentication secrets use request_takeover. Do not ask for the secret in chat. After the person finishes, probe before the next action.`

var mergedBrowserInputSchema = map[string]interface{}{
	"action":         map[string]string{"type": "string", "description": "Action name"},
	"session_id":     map[string]string{"type": "string", "description": "Browser session id"},
	"url":            map[string]string{"type": "string", "description": "URL for navigate"},
	"ref":            map[string]string{"type": "string", "description": "Element ref from observe"},
	"selector":       map[string]string{"type": "string", "description": "CSS selector for click/type/extract/wait"},
	"text":           map[string]string{"type": "string", "description": "Text for type, or visible text for click"},
	"content_format": map[string]string{"type": "string", "description": "For type: plain (default) or markdown. Use markdown for rich editors so headings/lists/bold render instead of raw Markdown."},
	"value":          map[string]string{"type": "string", "description": "Value for select"},
	"delta_x":        map[string]string{"type": "number", "description": "Horizontal scroll delta"},
	"delta_y":        map[string]string{"type": "number", "description": "Scroll delta"},
	"target_id":      map[string]string{"type": "string", "description": "Tab target id"},
	"script":         map[string]string{"type": "string", "description": "Statements for action=script. click(\"保存\") or click(\"button.primary\") clicks. type(\"#q\", \"weather\") types. select(\"状态\", \"完成\") chooses an option. press(\"Enter\"), scroll(600), and waitFor(\"下一步\", 3000) run in the same script. Do not read cookies, storage, or passwords."},
	"name":           map[string]string{"type": "string", "description": "Optional kebab-case name for action=script, such as save-draft. action=skill_run runs the script stored under that name."},
	"steps":          map[string]string{"type": "array", "description": "Steps for task_run. Pass snapshot_id from probe on each ref step. Type steps may omit ref/selector to type into the currently focused editable element after a click. Type steps may set params.content_format=markdown for rich editors; top-level content_format=markdown applies to type steps that omit it."},
	"task_id":        map[string]string{"type": "string", "description": "Task id for task_status"},
	"flow_name":      map[string]string{"type": "string", "description": "Flow name for list_flows"},
	"criteria":       map[string]string{"type": "array", "description": "Criteria for task_verify"},

	"start_url":        map[string]string{"type": "string", "description": "Initial URL for session_start"},
	"reuse_existing":   map[string]string{"type": "boolean", "description": "Reuse existing session; default true"},
	"mode":             map[string]string{"type": "string", "description": "persistent (default, preserves login/cookies) / isolated / connect_user / auto (maps to persistent)"},
	"allowed_domains":  map[string]string{"type": "array", "description": "Allowed domains"},
	"blocked_domains":  map[string]string{"type": "array", "description": "Blocked domains"},
	"file_paths":       map[string]string{"type": "array", "description": "Files for set_files"},
	"duration_ms":      map[string]string{"type": "number", "description": "Wait duration in ms"},
	"success_criteria": map[string]string{"type": "string", "description": "Success criteria for task_run/task_verify"},
	"expect":           map[string]string{"type": "string", "description": "Optional post-condition: url_contains:… / text:… / ref_appears:@eN / dialog"},
	"query":            map[string]string{"type": "string", "description": "Optional observe filter on name/text/role"},
	"key":              map[string]string{"type": "string", "description": "Key for press: Enter, Escape, Tab, ArrowDown"},
	"accept":           map[string]string{"type": "boolean", "description": "For dialog: true accept, false dismiss"},
	"append":           map[string]string{"type": "boolean", "description": "For type: append instead of replacing"},
	"allow_popup":      map[string]string{"type": "boolean", "description": "session_start: allow new tabs, default false"},
	"allow_download":   map[string]string{"type": "boolean", "description": "session_start: allow downloads, default false"},
	"allow_upload":     map[string]string{"type": "boolean", "description": "session_start: allow set_files, default false"},
	"item":             map[string]string{"type": "string", "description": "confirm_order: goods the person should review, such as name and quantity"},
	"shop":             map[string]string{"type": "string", "description": "confirm_order: shop name"},
	"address":          map[string]string{"type": "string", "description": "confirm_order: ship-to address already on the page"},
	"amount":           map[string]string{"type": "string", "description": "confirm_order: payable total including shipping, such as 9.98"},
	"detail":           map[string]string{"type": "string", "description": "confirm_order: short non-secret note, such as shipping time. Never a password."},
	"snapshot_id":      map[string]string{"type": "string", "description": "Snapshot id from probe. submit_secret uses it to find ref."},
	"method":           map[string]string{"type": "string", "description": "submit_secret: password, otp, or authenticator. Never put the secret in this field."},
	"digits":           map[string]string{"type": "number", "description": "submit_secret: code length from 4 to 12. Omit it for a password, or when the page does not show a length."},
	"submission":       map[string]string{"type": "string", "description": "submit_secret: fill (default), enter, or click. click also needs submit_ref."},
	"submit_ref":       map[string]string{"type": "string", "description": "submit_secret: the login, continue, or verify button when submission is click."},
	"reason":           map[string]string{"type": "string", "description": "request_takeover: captcha, qr, passkey, or login."},
}

func dispatchMergedBrowser(registry *ToolRegistry, args map[string]interface{}) string {
	if ownerID, explicitRuntimeOwner := runtimePolicyOwnerIDFromToolArgsWithPresence(args); explicitRuntimeOwner && ownerID == "" {
		return "browser failed: runtime owner is missing; isolated runtime will not fall back to desktop owner"
	}
	actionText, _ := args["action"].(string)
	actionText = strings.TrimSpace(actionText)
	if actionText == "" {
		return "missing browser action; call browser(action=\"session_start\") first"
	}
	if strings.EqualFold(actionText, "confirm_order") {
		return presentBrowserConfirmOrder(args)
	}
	if strings.EqualFold(actionText, "submit_secret") {
		return presentBrowserSubmitSecret(args)
	}
	if strings.EqualFold(actionText, "request_takeover") {
		return presentBrowserTakeover(args)
	}

	action := normalizeBrowserToolAction(actionText)
	if action == browserToolActionSessionStart {
		args = cloneBrowserToolArgs(args)
		args["mode"] = stableBrowserSessionMode(args)
	}
	if action == browserToolActionSessionStop {
		args = cloneBrowserToolArgs(args)
		args["close_browser"] = false
	}
	if action == browserToolActionConnect {
		action = browserToolActionSessionStart
		args = cloneBrowserToolArgs(args)
		args["action"] = string(browserToolActionSessionStart)
		if _, ok := args["reuse_existing"]; !ok {
			args["reuse_existing"] = true
		}
		args["mode"] = stableBrowserSessionMode(args)
	}
	if action == browserToolActionTaskVerify {
		if _, hasCriteria := args["criteria"]; !hasCriteria {
			if successCriteria, ok := args["success_criteria"]; ok {
				args = cloneBrowserToolArgs(args)
				args["criteria"] = successCriteria
			}
		}
	}
	if action == browserToolActionObserve {
		args = cloneBrowserToolArgs(args)
		args["include_screenshot"] = false
	}
	if browserActionUnsupportedInMerged(action) {
		return fmt.Sprintf("browser action %s is not wired to the stable session path; use session_start plus normal page actions", action)
	}
	if !browserActionSupportedInMerged(action) {
		return fmt.Sprintf("unknown browser action: %s (supported: %s)", action, strings.Join(browserSupportedActionNames(), ", "))
	}
	if msg := rejectLikelyMojibakeBrowserArgs(action, args); msg != "" {
		return msg
	}
	if browserActionRequiresSession(action) && strings.TrimSpace(stringArgForMergedBrowser(args, "session_id")) == "" {
		return fmt.Sprintf("browser action %s requires session_id. First call browser(action=\"session_start\") and use the returned browser-session-*.", action)
	}

	toolName := action.ToolName()
	tool, ok := registry.Get(toolName)
	if !ok || tool.Handler == nil {
		return fmt.Sprintf("browser tool %s is not registered or has no handler", toolName)
	}
	return tool.Handler(args)
}

func browserActionSupportedInMerged(action browserToolAction) bool {
	for _, supported := range mergedBrowserSupportedActions {
		if action == supported {
			return true
		}
	}
	return false
}

func browserActionRequiresSession(action browserToolAction) bool {
	switch action {
	case browserToolActionSessionStart, browserToolActionConnect, browserToolActionListFlows:
		return false
	case browserToolActionUnknown:
		return false
	default:
		return true
	}
}

func browserActionUnsupportedInMerged(action browserToolAction) bool {
	return agentruntime.UnsupportedBrowserAction("browser_"+string(action), nil) != ""
}

func stringArgForMergedBrowser(args map[string]interface{}, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func stableBrowserSessionMode(args map[string]interface{}) string {
	mode := strings.ToLower(strings.TrimSpace(stringArgForMergedBrowser(args, "mode")))
	switch mode {
	case "", "auto":
		return "persistent"
	case "persistent", "isolated", "connect_user":
		return mode
	default:
		return "persistent"
	}
}

func cloneBrowserToolArgs(args map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	return out
}

func rejectLikelyMojibakeBrowserArgs(action browserToolAction, args map[string]interface{}) string {
	for _, key := range []string{"selector", "text", "value", "query"} {
		value := stringArgForMergedBrowser(args, key)
		if !looksLikeBrowserMojibake(value) {
			continue
		}
		return fmt.Sprintf("browser action %s arg %s looks like mojibake/wrong encoding; run probe again and use returned ref instead of Chinese text or corrupted selector", action, key)
	}
	return ""
}

func looksLikeBrowserMojibake(value string) bool {
	if strings.ContainsRune(value, '\ufffd') {
		return true
	}
	for _, marker := range []string{
		"\u9352\u638d\u68d4\u95ca",
		"\u9352\u55d5\u95ca", "\u6d63\u612d\u6c49", "\u9359\u621e\u7d11", "\u942d\u7ac0\u7bb0",
		"\u93c3\u5b2b\u7d85", "\u93ba\u509b\u7d8d", "\u9359\u621d\u7afd", "\u6d93\u5d85\u57aa",
	} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}
