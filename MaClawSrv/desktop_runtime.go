package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
	"github.com/RapidAI/CodeClaw/corelib/demoskill"
	"image/jpeg"
	"image/png"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

const desktopRuntimeModuleID = "maclawsrv.desktop"
const desktopToolName = "desktop"
const desktopCDPEnv = "MACLAW_DESKTOP_CDP"
const desktopContainerEnv = "MACLAW_DESKTOP_CONTAINER"
const desktopSessionOwner = "maclawsrv-desktop"

// The desktop tool's action vocabulary is one list. Plan and execute advertise
// that same list. The plan allow-list is only the phase gate: a mutating call
// stays in the schema and returns the next-step sentence.
var desktopExecuteActions = []string{"batch", "rich_fill", "speculate", "navigate", "probe", "click", "type", "press", "task_run", "script", "upload", "publish", "skill_list", "skill_run", "cap_list", "cap_skill", "cap_search", "cap_mcp", "cap_install", "cap_remove", "app_list", "app_run", "app_open", "install", "screenshot", "deliver", "file_read", "file_write", "file_edit", "file_list", "bash", "open_screen", "job_status", "job_list", "computer", "app_probe", "clipboard_get", "clipboard_set", "window_list", "window", "screen_info", "android_input", "android_app", "wait", "verify_state", "wait_until", "request_takeover", "request_scan", "notify_main", "report", "say", "check_inbox", "delegate", "list_assignments", "accept_result", "return_result", "shop_autopay", "shop_pick", "shop_buy", "shop_checkout", "shop_submit", "shop_pay", "shop_readback", "shop_compare_offers", "proxy_mode", "recover", "goal_check", "finish"}

var desktopPlanActions = []string{"probe", "screenshot", "speculate", "app_list", "file_read", "file_list", "skill_list", "cap_list", "cap_skill", "cap_search", "app_probe", "window_list", "screen_info", "clipboard_get", "wait", "verify_state", "wait_until", "notify_main", "report", "check_inbox", "list_assignments", "shop_readback", "shop_compare_offers", "proxy_mode", "job_status", "job_list", "recover", "goal_check", "finish"}

func desktopActionAllowed(action string) bool {
	for _, allowed := range desktopExecuteActions {
		if action == allowed {
			return true
		}
	}
	return false
}

func desktopPlanActionAllowed(action string) bool {
	for _, allowed := range desktopPlanActions {
		if action == allowed {
			return true
		}
	}
	return false
}

// desktopRuntimeModule exposes a virtual desktop to MaClawSrv turns.
// Every bot belonging to one user shares that user's desktop. A different
// user gets a different display, browser profile, and CDP endpoint.
type desktopRuntimeModule struct{}

func (desktopRuntimeModule) Descriptor() agentruntime.ModuleDescriptor {
	return agentruntime.ModuleDescriptor{
		ModuleID:        desktopRuntimeModuleID,
		Version:         "1.0.0",
		HeadlessSupport: true,
	}
}

// desktopRoomSayTool is the only desktop call a bot without a cloud
// desktop can make. The group transcript shows action=say, and that call
// does not open a computer. The rest of the desktop manual stays off this
// turn so the model is not offered a machine it does not have.
func desktopRoomSayTool() agentruntime.ToolDefinition {
	return agentruntime.ToolDefinition{
		Name: desktopToolName,
		// The call posts a reply. The desktop name is a continuous tool,
		// and an unclassified success is recorded as a look. This post is
		// a change, so a second identical say still stops.
		ChangesState: func(map[string]any) bool { return true },
		Description:  "Post this turn's reply into the group room. Call action=say once. room is the room id in the person's message. message is your own short first-person reply. The room shows only this call. Ending text is not posted. Do not call any other action.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":  map[string]any{"type": "string", "description": "say", "enum": []string{"say"}},
				"message": map[string]any{"type": "string", "description": "Your short first-person reply. The room shows only this text."},
				"room":    map[string]any{"type": "string", "description": "Room id from the person's message. The group transcript shows only this call."},
			},
			"required": []string{"action", "message"},
		},
	}
}

// desktopCallIsObservation reports whether one desktop call only looked at
// the world. The desktop tool carries reads and writes in one call
// (action=navigate reads a page, action=publish posts), and the drift
// guard has to know which one it was: an identical read is a
// re-observation, and ending the whole turn on it threw away a run whose
// work was already done (Bot 5, 2026-12-06: three posts were published
// and the turn was killed by a repeated action=navigate).
//
// The restart ledger's non-mutating set is the authority for an action
// name. A second, shorter list here used to omit shop_readback and the
// other reads, so three identical reads were classified as a second commit
// and the turn stopped. navigate and open_screen stay looks as well: the
// same page or the same display is a re-observation, while a restart must
// not replay them. script and cap_mcp stay looks because one action name
// covers both a read and a write, and the guard cannot tell them apart.
//
// bash, computer, app_run, and publish are names execution already splits
// per call. A shell command is a look only when SideEffect says that
// command may run again. A step batch is a look only when none of its
// steps click, type, or press. explore and check_posted are the recovery
// gate's reads: they return before a fill or a submit. The action names
// themselves stay side-effecting, so a restart and an impaired run do not
// treat every bash, computer, or publish call as safe.
func desktopCallIsObservation(args map[string]any) bool {
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if desktopObserveActions[action] {
		return true
	}
	switch action {
	case "navigate", "open_screen", "script", "cap_mcp":
		return true
	case "bash":
		return !desktopbot.SideEffect("bash", desktopArg(args, "command"))
	case "computer", "app_run":
		return desktopStepBatchOnlyLooks(action, args)
	case "publish":
		return desktopPublishOnlyLooks(args)
	}
	return false
}

// desktopPublishOnlyLooks follows desktopRecoveryBefore. explore probes the
// editor and check_posted reads the post list; both return before anything
// is filled or submitted. A post, a retry, or a republish stays a change.
// The same boolean reader is used, so a value execution ignores stays a change.
func desktopPublishOnlyLooks(args map[string]any) bool {
	if args == nil {
		return false
	}
	return desktopArgBool(args, "explore") || desktopArgBool(args, "check_posted")
}

// desktopStepBatchOnlyLooks classifies the batch this action will run.
// computer reads actions, steps, or one computer_action. app_run reads
// steps only, which is the batch operateDesktop runs. A batch that does
// not parse is a change: the caller did not show a read.
func desktopStepBatchOnlyLooks(action string, args map[string]any) bool {
	var raw any
	switch action {
	case "computer":
		raw = desktopComputerActions(args)
	default:
		if args != nil {
			raw = args["steps"]
		}
	}
	steps, err := computeruse.ParseSteps(raw)
	if err != nil || len(steps) == 0 {
		return false
	}
	return computeruse.StepsOnlyObserve(steps)
}

func (desktopRuntimeModule) Tools(_ context.Context, request agentruntime.TurnRequest) ([]agentruntime.ToolDefinition, error) {
	if !desktopAvailable() {
		return nil, nil
	}
	if !desktopTurnUsesContainer(request) {
		if desktopRoomWake(request) && desktopTurnHasNoDesktop(request) {
			return []agentruntime.ToolDefinition{desktopRoomSayTool()}, nil
		}
		return nil, nil
	}
	// Plan and execute publish this same definition. A plan turn that calls a
	// mutating action gets the next-step sentence. The action stays listed.
	description := "Operate this user's cloud desktop. "
	def := agentruntime.ToolDefinition{
		Name: desktopToolName,
		// The drift guard asks what one call did before it counts an
		// identical repeat as a dead loop.
		Observation: desktopCallIsObservation,
		Description: description +
			desktopReplyLead(request) +
			"When the user asked for a file, action=deliver. A file already on this desktop, including a pdf, uses path, and the chat receives that file. name and content send the supplied text under that name. A name ending in .docx is a Word file built from that text. Say that it is attached to this message, or say what failed. Do not ask the user to choose a delivery method or to save the file themselves. Do not refuse a file because of its type. Any size is delivered as is (a large file reaches the person as a download from the server, up to 2 GB); never shrink or re-render a file to get it delivered. Check a generated document by its text and size (pdftotext, ls -l), not by opening it on screen or taking screenshots, unless the person asked about how it looks. " +
			desktopInboundDeliverHint +
			"Do not paste the document into the chat, and do not tell the user to copy it into Word. " +
			desktopReplyCard(request) +
			"Do the work in this turn. Do not stop to ask for another confirmation. At the payment step do not stop and do not write your own payment message: first check on the page that the items, the quantity, the delivery address and the total are right, then click the submit-order or pay control itself — that click is intercepted and the person is asked to confirm with one structured question, so your own explanation only confuses. Do not claim the step cannot be done, that conditions are not ready, or that the person need not care; if something truly blocks payment (no payment method, a missing address) name that one fact in one short sentence. A cookie notice is accepted in the script. A password, verification code, or payment credential is never collected in this chat or typed by you. Stop and hand the desktop to the person for that step; after they finish, continue from the same page. A page that already says payment/order success or waiting for shipment is a finished purchase state, not a login or verification wall: never hand it back for login again. Before finishing a purchase, call shop_readback on the payment-success or order page and report a compact Markdown table with order id, payment/fulfillment status, delivery address exactly as shown, item title/quantity/price rows, and total. If the page does not show a field, write 未显示 instead of inventing it. After they hand it back, continue the same task on the page that is already open. Do not open another tab of that page. " +
			desktopTeamPrompt(request) +
			"Other users cannot see this desktop. " +
			"For web pages use the browser inside that desktop: action=probe once, then action=script. " +
			"Auto-shopping and auto-pay flow (MUST follow when the user intends to buy something): " +
			"1) Whenever you detect a shopping/purchase intent in a normal chat turn (NOT a pre-authorized scheduled run), BEFORE opening the store or placing an order, call desktop(action=\"shop_autopay\", mode=\"status\") first. Even if a valid payment password is already stored, every new interactive purchase intent MUST ask the user via ask_user(input_type=\"choice\", options=[\"开启自动支付\", \"手动支付（下单前让我确认）\"]) whether to enable auto-pay for this purchase. " +
			"2) After the user answers, call desktop(action=\"shop_autopay\", mode=\"set_turn\", enabled=true|false). If enabled=true and has_password=false, let the host precheck show the site-scoped PAYMENT_PASSWORD_<SITE> secret card (e.g. PAYMENT_PASSWORD_JD_COM) — NEVER ask them to type the password in plain chat. " +
			"3) As soon as the password is submitted (needs_retention=true), immediately ask how long to retain it using ask_user(input_type=\"choice\", options=[\"一次\", \"一天\", \"一周\", \"一月\"], question=\"支付密码已加密安全存储。请问密码保留多久？\"), then call desktop(action=\"shop_autopay\", mode=\"set_retention\", retention=\"once\"|\"day\"|\"week\"|\"month\"). If a valid password already exists (has_password=true and needs_retention=false), do NOT ask for password or retention again. " +
			"4) When auto-pay is enabled and ready, proceed to shop, call shop_submit to place/pay the order automatically, and when a payment password box appears on the cashier page call desktop(action=\"shop_pay\") (optionally with x,y or ref/selector if needed) so the host securely fills the stored password without exposing it. Then wait 2-3s and call shop_readback to verify. " +
			"5) For a SCHEDULED shopping task: BEFORE calling bot_schedule(action=\"create\"), ask the user whether to enable auto-pay for that scheduled task (and if yes and no valid password is stored, collect PAYMENT_PASSWORD and its retention first), then pass auto_pay=true to bot_schedule. When the scheduled task later runs with auto-pay pre-authorized, do NOT ask the user again — directly buy, shop_submit, shop_pay, and shop_readback. " +
			"On a shopping search/list page, call action=shop_pick once with query set to the item phrase (for example 饮料 单瓶); it chooses the matching product card and opens it. Do not spend repeated script turns parsing cards. On the product page call action=shop_buy once: it reads the title/price and clicks the buy bar itself. For a single item always use the default mode=buy_now/立即购买: it skips the cart and lands on the order page, so pre-existing cart goods physically cannot ride into this order. Use mode=add_cart only when the person explicitly wants several products merged in one cart order; never use the cart as a single-item detour. If shop_buy reports unchosen spec groups, click one option text on the page and call shop_buy again. Never write page scripts for 加入购物车 or 立即购买. When a deliberate multi-item cart is ready, call action=shop_checkout once; it clicks only 去结算/proceed-to-checkout and stops on the order-review page. Never use shop_buy again after the cart or order page is open, never use a script or batch for settlement, and never go back to the cart once the order-review page exists. On the order-review page verify item, quantity, address and total with one shop_readback, then call action=shop_submit once: it finds and clicks the final 提交订单/pay control itself (when auto-pay is enabled it submits directly; otherwise the person is asked to confirm) — never hunt for that control with probe/click/screenshot refs and never write scripts for it. " +
			"The script is statements that click, type, select, press, scroll, and waitFor every control that probe listed. Do not probe or click one control per turn. " +
			"click(\"保存\") or click(\"button.primary\") clicks. type(\"#q\", \"weather\") types. select(\"状态\", \"完成\") chooses an option. press(\"Enter\"), scroll(600), and waitFor(\"下一步\", 3000) stay in that same script. " +
			"The script must not read cookies, storage, or passwords, and it must not type into a password or card field. " +
			"Pass name as kebab-case, such as save-draft, to keep a script that worked. action=skill_list shows saved scripts. action=skill_run with that name runs one again without another probe. " +
			"action=cap_list shows the MCP servers and skills turned on for every bot of this user. action=cap_skill name= reads one skill; follow that text. action=cap_mcp calls one MCP tool (mcp_server, mcp_tool, mcp_arguments). Leave mcp_tool empty to list that server's tools. An http server is called from here. A stdio server runs in this cloud desktop from the command and env saved for this account, so the person's own computer can be off. Every MCP server is self-describing: a call that starts or changes work is followed through that server's own read or status tools, whose result names the state and the next operation — drive that loop yourself instead of handing the next step back to the person, and watch work that outlasts this turn with bot_schedule. The call that started the work also names that server's own tools. action=cap_search with query= finds MCP servers and skills the same way the main agent does. action=cap_install with cap_kind=mcp|skill and spec= adds one you define (spec is the stored object: for mcp {name, transport stdio|http, command, args, env, url, headers, auth_secret}; for skill {name, description, body}). action=cap_install with skill_id= or mcp_id=, source=, and install_ref= when the search row prints one, installs that result. Use the install line from the search result as the call. action=cap_remove with cap_kind and name removes one. When the person asks for a capability you do not have, search and install it instead of declining — the install shows in the person's MBot settings and can be used right away. " +
			"action=task_run remains for a short ref sequence. Do not click the browser window with pixels. " +
			"A probe with no filter that finds no element ref includes one desktop image so you can see the page. If a filter matches nothing, probe again without it. The next web step is still an element ref, not a pixel click. " +
			"For other applications, action=app_open with program starts that program in a window on this desktop. xfce4-terminal is already installed. xterm is another terminal when it is installed. app_open is not a shell. The new window does not use the Chinese input method, so ASCII typed into it is literal. Then action=app_list, then action=app_run with steps focus, type, key, or click. One type step can contain several lines. The terminal is a shell, so write the source as a heredoc in that step and compile on the next line. app_run focus only activates a window that is already open. exit status 1 from focus means that window is not open; start it with app_open. " +
			"action=install with packages installs those Debian packages in this desktop container. " +
			"action=file_read, file_write, file_edit, and file_list use a path inside this container. Each run has its own project folder (named in the first file or bash result): bash starts there and a relative path such as a.c resolves there. Keep code, logs and temporary files in it; the Desktop and the home folder are the person's, so write there only when the person asked for that place (user_location=true). action=bash runs one command in this container and returns its output. Set needs_screen true for a GUI or X program: that opens the screen and gives the command DISPLAY. Omit it otherwise. A result whose code is screen_required means the command tried to connect to X: retry that same command with needs_screen true. A one-off script is file_write, then bash. " +
			"A job expected to run for minutes or more (training, a remote compile, a large download, anything started with nohup or background=true) must be started in the background: action=bash with background=true (or the same command you would have waited on). That starts it detached, stores its status, and a watcher polls pid, logs and metrics on a timer; this turn then ends. Do not block this run waiting for it to finish. Progress, stalls, failures and completion are sent to this chat with evidence from the last poll. action=job_status (optional job_id=) and job_list look at that state without waiting. " +
			"A machine outside this desktop uses the ssh tool: connect, then exec or exec_background. A command that should keep running uses exec_background, then check_task. action=bash stays inside this container. " +
			"When the person asks you to develop, fix a bug, or ship, use the repo tool. To create a new repository under the authorized account or organization, call repo action=create_repo (pass repo=owner/name or name, optional private, description, auto_init=false). Read the issue, clone, reproduce with desktop bash, then action=branch, edit, run the project's tests, commit, and action=pr (it pushes that branch and opens the pull or merge request; an open request for that branch is kept). Then action=runs with ref set to that branch. A failed run uses action=run_log, then fix, commit, and action=push onto the same branch. action=request reads that pull or merge request: whether it can merge, and the review comments. Address those comments, commit, and push. If it is behind or conflicting, action=sync fetches the base branch and merges it here without pushing; conflict markers stay in the files, so edit them, commit, and push. When it can merge and the person wants it on the default branch, action=merge. action=diff is the change. Package with the project's own command, then action=release with asset set to that file (up to 64MB). Do not browse github.com or gitlab.com yourself. If this bot is not authorized, action=connect and send the person that link. They approve organizations and the listed scopes on that page. Then action=repos, they choose repositories, and action=grant saves the choice. Do not ask them to paste a token. A self-hosted GitLab still uses the saved GITLAB_HOST. create_repo, push, pr, merge, dispatch, and release wait for 确认. To keep watching issues, call bot_schedule with an instruction that uses repo action=issues (with since/labels), action=issue (checks comments and timestamps so you never duplicate replies), action=search_issues, action=create_issue, action=update_issue (close/reopen/labels/assignees), action=comment, action=edit_comment, and action=react. " +
			"The screen stays off until action=open_screen. Call open_screen only when this task needs a visible desktop: a browser, a screenshot, a window, or clicking and typing on screen. Do not call it for ssh, training, compiling, files, or any command that only needs a shell. One open_screen is enough for the task. A screen step before that fails and tells you to call it. " +
			"action=screenshot returns an image of the whole desktop as it is now and does not open or raise the browser; its pixel coordinates are the ones app_run click uses. A game or other SDL/OpenGL window is black from import -window or xwd; set window to that window's id or title and the shot raises it and crops the composited screen. " +
			desktopScreenVisionPrompt(desktopTurnSeesImages(request)) +
			"To put that image on the desktop, set name to one file name ending in .png. The file is written to /home/desktop/Desktop and the result says Saved with that path. Without name, nothing is written. Do not invent a file path. " +
			"After an app_run that clicks, types, or sends a key, the result includes one fresh unscaled desktop image. app_run click uses those pixels. " +
			"Single browser actions navigate, click, type, and press remain available. " +
			"Publishing a post/article on any site (editor page already open): ONE call action=publish with title=, body= (full text), files=[images] if the post needs them, submit_texts=[the exact publish button text] and verify_url= (a page where the new post is listed, if known). It uploads, fills title and body, reads them back, clicks publish (shadow DOM included), opens the result and verifies; each step has its own check and time budget. On failure it names the stuck step: fix only that parameter (e.g. title_selector, body_selector, upload_trigger) and call publish again; never re-fill by hand. " +
			"File upload on any site: action=upload with files=[absolute paths] (and text= or ref= of the page's upload button when the file input only appears after a click). It sets the files on the page's file input over CDP (shadow DOM and frames included) and never opens the OS file chooser; use it instead of clicking an upload button and typing a path into a dialog. " +
			"For non-browser windows: action=app_probe lists the accessible elements (role, name, states, bounds) of the focused window with numbered ids; app_run or computer steps then target {\"id\":N} (click, focus, set_text). marks=true adds a screenshot with those numbers drawn. " +
			"action=computer runs a batch of computer-use actions (Anthropic or OpenAI names) and reports each step; it stops at the first failure. " +
			"Batch mode (DEFAULT for any multi-step browser/form flow on every site): observe once (one probe or one script that reads the page), then ONE action=batch whose plan is the whole sequence as desktop steps, e.g. [{action:script,script:fill title},{action:rich_fill,text:BODY},{action:script,script:set topics},{action:script,script:click 发布}], then ONE read-back script on the result page. batch runs the steps in order through the same guards, stops at the first failure and reports each step; only then fix the failed step alone. " +
			"An article or post body is always written in paragraphs (blank line between paragraphs, a heading per section), never one block of text. For a rich-text editor body on any site use ONE action=rich_fill with the full text (replace=true to overwrite); it focuses the page's main editor itself (ref, or x,y in SCREEN pixels, only for a different editor), raises the browser, pastes with a real Ctrl+V and reads back what the field now holds (len, has=yes/no). For a title use rich_fill with selector=<title input>. Once title and body read back has=yes, the next step is the submit/publish click, not more fills or probes. Coordinates a page script reports are viewport/CSS pixels, not screen pixels: click page elements by ref, never by script coordinates. " +
			"action=clipboard_set then a paste step (or app_run paste{text}) inserts long or Chinese text without the input method. clipboard_get reads it. window_list, window (activate, maximize, minimize, restore, move, resize, close), screen_info, and wait (for screen change or a window) manage windows. screen_info also reports the device (Linux 电脑桌面, Android 平板, or 手机) and whether it is 横屏 or 竖屏; after a rotation, call it again before the next coordinate. On an Android device action=android_input touches that device's own screen (input=tap with x,y; input=swipe with x1,y1,x2,y2; input=text with text; input=key with key=back|home|enter|... or code=<keyevent number>), with x,y taken from the last screenshot; action=android_app installs/launches/stops/lists APKs on that Android device (op=install with path=<container .apk path> and optional package; op=launch with package and optional activity; op=stop with package; op=list); the device has no browser of its own, so a web task on it is screenshot and tap. " +
			"action=screenshot accepts region (zoom), window (id or title; composited crop, not the X pixmap), format jpeg/webp, quality, and cursor. Full screenshots always come at one fixed size, so coordinates keep the same scale from shot to shot. " +
			"navigate to another site keeps the current tab and opens the target in its own tab (or switches to a tab already on that site); do not retry a navigate that was refused, and do not detour through redirect links. " +
			desktopAXFirstPrompt() +
			"Rich-text editors (Zhihu, WeChat, Xiaohongshu, Draft.js/ProseMirror boxes): script- or DOM-set text and synthetic paste are often ignored. Click inside the editor first, put the text on the clipboard with clipboard_set, then paste with a real key event (app_run steps [click{x,y}, key{key:\"ctrl+v\"}] or paste{text}), then check that the text shows and that the publish (发布) button is enabled. If the same method fails twice, switch to another method instead of retrying it. " +
			"When a site needs a login, password, 2FA/SMS code, or a captcha, do not type it and do not try to get past it. Stop and tell the person what to do on this desktop; the keyboard is handed to them, and you resume when they are done. Do not tell them to press 交还. A control you cannot find is usually under a site popup or overlay, so press Escape or click its close/我知道了 and probe again. Typing # or @ (hashtags, topics, mentions) opens a dropdown that covers buttons: choose the entry from it or press Escape / click a blank area before locating the next button. After a hand back or a slow step, never navigate to or reload the page you were filling: probe the current page and continue from what is already there. " +
			"action=notify_main with kind and message tells the account's main bot (or target, another bot) something mid-task: a milestone (progress), a question, being blocked, a file ready (artifact, with paths), or done. It does not end your turn and does not wait for an answer; keep working. Use it sparingly: at most a few per task, never to acknowledge. action=check_inbox reads new messages other bots left for you on Hub (answers to your question, new instructions); messages that arrived before this turn are already in the instructions. action=delegate with target (a teammate bot's name) and message hands a task to that bot; any of the owner's bots can delegate to a teammate, not just the main bot — delegate directly instead of asking the main bot to relay. Hub starts it and its result comes back to your mailbox. For delegate, message is the complete execution order and brief is one short human-facing line (always include it); the person sees only that brief unless they open the collaboration details. When the task needs files from this desktop, list them in paths: they travel with the order and Hub copies them onto the teammate's own desktop; never tell a teammate to open a path on your desktop. A delegate or notify_main message is an internal brief between bots, never shown raw in the conversation: make message detailed and self-contained (goal, context, the specifics it needs, what counts as done, what to report back). To have a teammate talk to the person, brief it on what to get across; it speaks to them in its own voice." + desktopRoomSpeechHint(request),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":             map[string]any{"type": "string", "description": "probe, speculate (safe precheck only: check_login/check_posted/prepare_draft/snapshot_page; stays quiet when nothing useful; never publish/pay/delete), script, upload, skill_list, skill_run, cap_list, cap_skill, cap_search, cap_mcp, cap_install, cap_remove, task_run, app_list, app_run, app_open, install, screenshot, navigate, click, type, press, deliver, file_read, file_write, file_edit, file_list, bash, open_screen (start this bot's visible screen only when the task needs a browser, screenshot, window, or clicks; never for ssh, training, compile, or shell-only work), computer, app_probe, clipboard_get, clipboard_set, window_list, window, screen_info, wait, verify_state (assert a window exists, is gone, sits at a frame, or a named control is enabled/selected/holds a value; no model turn), wait_until (block until a window appears or disappears; no model turn while it waits), request_takeover, notify_main, check_inbox, delegate, shop_pick (choose a product card on a shopping search/list page and open it; query=item phrase, index=1-based alternative, prefer=first|sales|cheapest|single), shop_buy (click the product page buy bar once; mode=buy_now|add_cart, default buy_now; use buy_now/立即购买 for single-item purchases because it skips the cart, and add_cart only for a deliberate multi-item merged order; reports unchosen spec groups instead of guessing), shop_checkout (move from the cart to the order-review page once; never submits/pays), shop_submit (click the final submit-order/pay control on the order-review or cashier page once; the person is asked to confirm first), shop_readback (read-only cart/orders/tracking summary of the current shopping page), or shop_compare_offers (rank offers[] by price+shipping), or proxy_mode (read-only: this desktop's network mode). On an Android tablet or phone (screen_info names the device), action=android_input touches that device's own screen: input=tap with x,y; input=swipe with x1,y1,x2,y2; input=text with text; input=key with key=back|home|enter|... (or code=<keyevent number>). The x,y are pixels of the last screenshot, the same pixels a click uses, so take them from a screenshot and never from a guess. An Android device has no browser of its own, so a web task on it is screenshot and tap. On an Android device, action=android_app installs/launches/stops/lists APKs on that device (op=install with path=<container .apk path> and optional package/activity; op=launch with package; op=stop with package; op=list). Posting to a site: prepare the title, body and pictures with bash in this run's own scratch folder ($TMPDIR when set, else /tmp), open the editor, then call action=publish (it uploads, fills, submits and reads back); a publish task follows a fixed plan and refuses steps outside its phase", "enum": desktopExecuteActions},
				"kind":               map[string]any{"type": "string", "description": "notify_main: done, blocked, progress, question, artifact, info, or reply.", "enum": []string{"done", "blocked", "progress", "question", "artifact", "info", "reply"}},
				"message":            map[string]any{"type": "string", "description": "say: the reply the person sees. notify_main: one or two sentences for the main bot. delegate: the complete self-contained execution order."},
				"brief":              map[string]any{"type": "string", "description": "delegate: one short human-facing line summarizing the handoff; never machine details, paths, or a checklist."},
				"target":             map[string]any{"type": "string", "description": "notify_main: empty (the main bot) or another bot's name or id. delegate: the teammate bot's name or id. A partial name or number works (\"5\" or \"5号\" finds \"Bot 5\", \"写作\" finds \"写作助手\"); if several bots fit, or none, the error lists the names: ask the person which one."},
				"paths":              map[string]any{"type": "array", "description": "notify_main/delegate: desktop file paths you hand over. For delegate they are copied onto the teammate's own desktop.", "items": map[string]any{"type": "string"}},
				"reply_to":           map[string]any{"type": "string", "description": "notify_main/report: id of the message (or assignment) you answer."},
				"state":              map[string]any{"type": "string", "description": "report: progress, completed, blocked, failed, waiting_human, or needs_login (the site wants the person to sign in).", "enum": []string{"progress", "completed", "blocked", "failed", "waiting_human", "needs_login"}},
				"room":               map[string]any{"type": "string", "description": "say: room id. Empty speaks to the person directly. On a group-room turn that already names one room, that room is used and this field cannot point somewhere else. The group transcript shows only this call."},
				"expects_reply":      map[string]any{"type": "boolean", "description": "report: true when you need an answer; then end the turn."},
				"answer_to":          map[string]any{"type": "string", "description": "report: id of the question you answer."},
				"assignment_id":      map[string]any{"type": "string", "description": "accept_result/return_result: the assignment id from list_assignments."},
				"note":               map[string]any{"type": "string", "description": "return_result: what to fix. accept_result: optional. action=finish: a note for you (a rule you followed). It is not shown to the person."},
				"parent_id":          map[string]any{"type": "string", "description": "delegate: the assignment this one follows from."},
				"reviewer":           map[string]any{"type": "string", "description": "delegate: a teammate bot that reviews the result (name, partial name or id)."},
				"reason":             map[string]any{"type": "string", "description": "request_takeover: one short sentence for the person, what they need to do on this desktop (log in, enter the 2FA code, solve the captcha, handle a system/permission dialog, or pay)."},
				"takeover_kind":      map[string]any{"type": "string", "description": "request_takeover: structured category of why the person must step in — login_wall, login_qr, captcha_widget, mfa, payment_confirm, consent_dialog (native browser/OS permission or system dialog), or computer_takeover.", "enum": []string{"login_wall", "login_qr", "captcha_widget", "mfa", "payment_confirm", "consent_dialog", "computer_takeover"}},
				"path":               map[string]any{"type": "string", "description": "Container path. file_read, file_write, file_edit, and file_list use it as the file; a relative path is inside this run's project folder. action=deliver attaches that existing file, such as report.pdf in the project folder. ~/x is /home/desktop/x."},
				"user_location":      map[string]any{"type": "boolean", "description": "file_write: true only when the person asked for the file at that place (for example on their Desktop). Otherwise a write to the Desktop or home folder goes to this run's project folder."},
				"output":             map[string]any{"type": "boolean", "description": "file_write and file_edit: set true when this file is a result for the person. The reply delivers that file. Omit it for notes, logs, and scratch files. A path named only in the reply text is not delivered."},
				"old_string":         map[string]any{"type": "string", "description": "Exact passage file_edit replaces. It must occur once."},
				"new_string":         map[string]any{"type": "string", "description": "Replacement text for file_edit."},
				"command":            map[string]any{"type": "string", "description": "Command for action=bash. It runs in this container and the result is its output. A minutes-long job uses background=true so this turn does not wait."},
				"needs_screen":       map[string]any{"type": "boolean", "description": "action=bash: set true for a GUI or X program. When true, the bot screen is opened and this command gets DISPLAY. When false or omitted, no screen is opened. A result of screen_required means the command tried to connect to X: retry the same command with needs_screen true."},
				"background":         map[string]any{"type": "boolean", "description": "action=bash: start the command detached and let the watcher poll it. Use this for training, a compile, a download, or any job expected to run minutes or more."},
				"keep_running":       map[string]any{"type": "boolean", "description": "action=bash: true only when the started process is itself the result the person asked to leave running (a game, a demo, a local server, the app window). It starts detached, is not watched, and the task can finish once that is delivered. Default false: training, builds, downloads and any other job whose end is the result stay watched."},
				"secrets":            map[string]any{"type": "array", "description": "action=bash: environment names this command needs, such as SSH_PASSWORD. Only these are injected, then unset. Omit to inject none. A background or keep_running job gets them only when they are listed here.", "items": map[string]any{"type": "string"}},
				"outcome":            map[string]any{"type": "string", "description": "action=finish: done, ask_user, or failed. ask_user counts only when this turn called the ask_user tool. A turn that does not finish with done is not done.", "enum": []string{"done", "ask_user", "failed"}},
				"expect_minutes":     map[string]any{"type": "integer", "description": "action=bash: how many minutes the command is expected to run. 2 or more starts it in the background."},
				"job_id":             map[string]any{"type": "string", "description": "action=job_status: the background job to inspect. Default is this bot's latest job."},
				"next_check_minutes": map[string]any{"type": "number", "description": "action=bash (background) or job_status: when the watcher should next look at the job, in minutes (2 to 360), from your own estimate, e.g. time per epoch × epochs left. Without it the watcher estimates from the log's progress."},
				"check_reason":       map[string]any{"type": "string", "description": "With next_check_minutes: one short reason for that estimate."},
				"program":            map[string]any{"type": "string", "description": "Program for action=app_open. One name or an absolute path, such as xfce4-terminal. Not a shell and not a browser."},
				"args":               map[string]any{"type": "array", "description": "Arguments for action=app_open. Not a shell command.", "items": map[string]any{"type": "string"}},
				"packages":           map[string]any{"type": "array", "description": "Debian package names for action=install, such as libreoffice", "items": map[string]any{"type": "string"}},
				"item_id":            map[string]any{"type": "string", "description": "action=deliver, publish, finish, notify_main, or report: the checklist item id this call satisfies. action=finish may instead pass item_ids. The same bytes or the same post cannot satisfy a second item. Workers hand files over with notify_main/report (not deliver) and should pass item_id when the checklist names a file item."},
				"item_ids":           map[string]any{"type": "array", "description": "action=finish: checklist item ids of kind text that this sentence satisfies. Each id once.", "items": map[string]any{"type": "string"}},
				"name":               map[string]any{"type": "string", "description": "Download name for action=deliver. Any ordinary file name. When path is empty, the chat receives the text in content under this name. action=screenshot: ends in .png and is written to /home/desktop/Desktop. action=script stores the script under a kebab-case name, such as save-draft, when it succeeds. action=skill_run runs that saved script."},
				"content":            map[string]any{"type": "string", "description": "Text for action=deliver when path is empty, or the full file text for action=file_write. A file already on the desktop uses path."},
				"url":                map[string]any{"type": "string", "description": "URL for navigate"},
				"ref":                map[string]any{"type": "string", "description": "Element ref from probe, such as e3"},
				"snapshot_id":        map[string]any{"type": "string", "description": "snapshot_id returned with the ref"},
				"text":               map[string]any{"type": "string", "description": "Text for type, or visible text for click when ref is empty. action=android_input text: the text to type into the focused field. action=finish: the person-facing result or report; include every fact the user explicitly asked for."},
				"replace":            map[string]any{"type": "boolean", "description": "rich_fill: select all in the editor first so the text replaces it"},
				"selector":           map[string]any{"type": "string", "description": "rich_fill: CSS selector of the field to fill when it is not the page's main editor, e.g. the title input (input/textarea/contenteditable)"},
				"key":                map[string]any{"type": "string", "description": "Key for press. action=android_input key: a device key name, one of " + strings.Join(desktop.AndroidKeyNames(), ", ") + "."},
				"query":              map[string]any{"type": "string", "description": "Optional probe filter; for shop_pick, the item phrase to match on a shopping list page. Leave it empty to list every control. cap_search: words to find an MCP server or a skill."},
				"index":              map[string]any{"type": "integer", "description": "shop_pick: optional 1-based alternative from the ranked product cards; default is the best match"},
				"prefer":             map[string]any{"type": "string", "description": "shop_pick ranking preference", "enum": []string{"first", "sales", "cheapest", "single"}},
				"mode":               map[string]any{"type": "string", "description": "shop_buy: buy_now (default and preferred for a single item; skips the cart and lands on the order page) or add_cart (only for a deliberate multi-item merged cart order)", "enum": []string{"buy_now", "add_cart"}},
				"script":             map[string]any{"type": "string", "description": "Statements for action=script. click(\"保存\") or click(\"button.primary\") clicks. type(\"#q\", \"weather\") types. select(\"状态\", \"完成\") chooses an option. press(\"Enter\"), scroll(600), and waitFor(\"下一步\", 3000) run in the same script. Do not read cookies, storage, or passwords."},
				"files":              map[string]any{"type": "array", "description": "upload: absolute file paths on the desktop to put into the page's file input. publish: the pictures, in the order the body's [[img:N]] anchors name them", "items": map[string]any{"type": "string"}},
				"body":               map[string]any{"type": "string", "description": "publish: full body. Write it in PARAGRAPHS: 2-4 sentences each, a blank line (\\n\\n) between paragraphs, never one block. Structure it in light Markdown: ## headings per section, **bold** on each key point and number, - lists, > quotes. Put each picture on its own line where it belongs: [[img:N|caption]] places files[N-1] there (rich editors get formatted text with every picture at its anchor; note sites with a picture gallery get plain text with bold as 【…】). The read-back fails the publish if a picture is missing or out of place or the formatting is lost."},
				"body_file":          map[string]any{"type": "string", "description": "publish: absolute path of a text/Markdown file on the desktop holding the full body (instead of body=). Never pass a shell expression like $(cat …) as body"},
				"summary":            map[string]any{"type": "string", "description": "publish: concise article summary for sites whose publish settings require one (CSDN). Prefer a deliberate 1-2 sentence summary; empty derives from the body's first prose"},
				"title_selector":     map[string]any{"type": "string", "description": "publish: CSS selector of the title field if not auto-found"},
				"body_selector":      map[string]any{"type": "string", "description": "publish: CSS selector of the body editor if not auto-found"},
				"upload_selector":    map[string]any{"type": "string", "description": "publish: CSS selector of the file input"},
				"check":              map[string]any{"type": "string", "description": "speculate: check_login, check_posted, prepare_draft, or snapshot_page. Safe prechecks only; never publish, pay, or delete. Empty/useless results stay quiet.", "enum": []string{"check_login", "check_posted", "prepare_draft", "snapshot_page"}},
				"hypothesis":         map[string]any{"type": "string", "description": "recover: the cause you suspect, from the facts (a guess until its test shows the expected facts)"},
				"uncertainty":        map[string]any{"type": "string", "description": "recover: what you are not sure about"},
				"strategy":           map[string]any{"type": "string", "description": "recover: what will be done differently from every strategy that failed"},
				"params":             map[string]any{"type": "object", "description": "recover (publish goals): declarative strategy params: insert_prep_keys (\"ctrl+End,Enter\": native caret keys before each picture), insert_settle_ms, body_selector, title_selector, upload_selector, upload_trigger"},
				"test":               map[string]any{"type": "string", "description": "recover: the smallest safe attempt that would show the hypothesis (publish: trial_pictures=N, never submits)"},
				"expect":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "recover: facts the test must show, e.g. [\"pictures_kept>=2\"]"},
				"goal":               map[string]any{"type": "string", "description": "goal_check: short name of the result being checked; recover: the goal named in RECOVERY_REQUIRED"},
				"criteria":           map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "goal_check: success criteria from the person's request, pinned on first use: {kind: file_exists|file_min_lines|file_min_bytes|file_contains|json_min_items, path, value}"},
				"insert_prep_keys":   map[string]any{"type": "string", "description": "publish: native key chords pressed in the editor before each picture, e.g. \"ctrl+End,Enter\" (caret keys, Enter and Escape only)"},
				"insert_settle_ms":   map[string]any{"type": "integer", "description": "publish: wait before each picture, ms (≤20000)"},
				"trial_pictures":     map[string]any{"type": "integer", "description": "publish: a test: fill title and body and insert the first N (1-3) pictures, never submit"},
				"reuse_draft":        map[string]any{"type": "boolean", "description": "publish: write on the draft the tab shows (only when the person asked to continue that draft); a retry of this run's failed publish resumes its own draft automatically instead of opening another editor"},
				"check_posted":       map[string]any{"type": "boolean", "description": "publish: first look (read-only) in the post list at verify_url for this title; if it is already there nothing is filled or posted. Use it after the person was handed the editor to publish"},
				"retry_unconfirmed":  map[string]any{"type": "boolean", "description": "publish: retry one submit only after check_posted read the account's post list and did not find this title; pass the same draft_url and every planned file. Without that negative check this flag is refused"},
				"republish":          map[string]any{"type": "boolean", "description": "publish: only when the person explicitly asked to post the same article again; otherwise a post already on record is never repeated"},
				"explore":            map[string]any{"type": "boolean", "description": "publish: read-only probe of the editor (fields, frames, file inputs, publish buttons, notices); types, uploads and clicks nothing. Use it on a new site before the real publish"},
				"upload_trigger":     map[string]any{"type": "string", "description": "publish: visible text of the upload button when there is no file input yet"},
				"submit_texts":       map[string]any{"type": "array", "description": "publish: exact text of the publish button(s), e.g. [\"发布\"]", "items": map[string]any{"type": "string"}},
				"confirm_texts":      map[string]any{"type": "array", "description": "publish: exact text of a second confirm button if the site asks", "items": map[string]any{"type": "string"}},
				"verify_url":         map[string]any{"type": "string", "description": "publish: page to open after submit where the new post must be listed"},
				"editor_url":         map[string]any{"type": "string", "description": "publish: the site's editor page; publish opens it itself (known sites need none)"},
				"draft_url":          map[string]any{"type": "string", "description": "publish: existing draft editor page to continue, e.g. a /p/<id>/edit link the person or an earlier attempt named; publish opens it instead of starting another draft"},
				"edit_url":           map[string]any{"type": "string", "description": "publish: edit page of a published post ({url} = post URL), used to put back a lost picture"},
				"verify_api":         map[string]any{"type": "string", "description": "publish: JSON endpoint listing the account's posts (read with the page's session); the title found there is publish evidence"},
				"tags":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "publish: tags for a publish settings panel that requires them"},
				"category":           map[string]any{"type": "string", "description": "publish: category for a publish settings panel that requires one"},
				"plan":               map[string]any{"type": "array", "description": "batch: desktop steps run in order in one call, each an object with its own action (script, rich_fill, navigate, probe, click, type, press, wait) and that action's fields; stops at the first failure", "items": map[string]any{"type": "object"}},
				"offers":             desktopShopOffersSchema(),
				"steps":              map[string]any{"type": "array", "description": "task_run or app_run steps. Browser step: {action, params:{url,ref,text,key}}. App step: {action, ...} with action focus{name|id}, type{text}, key{key, repeat}, click{x,y | id, button left|right|middle, clicks 1-3, modifiers \"ctrl+shift\"}, right_click, double_click, triple_click, middle_click, move{x,y}, mouse_down, mouse_up, drag{from_x,from_y,to_x,to_y}, scroll{x,y,direction up|down|left|right, amount}, cursor_position, wait{duration}, hold_key{key,duration}, paste{text} (clipboard + Ctrl+V, best for long or Chinese text), set_text{id,text}, screenshot, zoom{region:[x0,y0,x1,y1]}. x,y are pixels of the last screenshot.", "items": map[string]any{"type": "object"}},
				"actions":            map[string]any{"type": "array", "description": "action=computer: a batch run in order that stops at the first failure. Each item is an Anthropic computer-use action ({action:left_click, coordinate:[x,y], text:modifiers}, left_click_drag with start_coordinate, scroll with scroll_direction/scroll_amount, key/hold_key with text, type, cursor_position, wait, screenshot, zoom with region), an OpenAI computer-use action ({type:click|double_click|scroll|type|keypress|wait|screenshot|move|drag, x, y, button, scroll_x, scroll_y, keys, path}), or an app_run step. A click may give target (words, e.g. \"the blue 发送 button\") instead of x,y as the first step of a batch: a grounding model places it when one is configured; otherwise give x,y.", "items": map[string]any{"type": "object"}},
				"max_width":          map[string]any{"type": "integer", "description": "Ignored for full screenshots, which use one fixed size (MACLAW_DESKTOP_SHOT_WIDTH, default native). Kept for compatibility."},
				"max_height":         map[string]any{"type": "integer", "description": "Like max_width for the height."},
				"format":             map[string]any{"type": "string", "description": "Screenshot format: png (default), jpeg, or webp.", "enum": []string{"png", "jpeg", "webp"}},
				"quality":            map[string]any{"type": "integer", "description": "jpeg/webp quality 1-100 (default 80)."},
				"cursor":             map[string]any{"type": "boolean", "description": "Draw the mouse pointer on the screenshot."},
				"marks":              map[string]any{"type": "boolean", "description": "app_probe or screenshot: draw numbered boxes of the last app_probe elements."},
				"region":             map[string]any{"type": "array", "description": "action=screenshot zoom: [x0,y0,x1,y1] in pixels of the last full screenshot.", "items": map[string]any{"type": "number"}},
				"window":             map[string]any{"type": "string", "description": "action=screenshot: X window id (0x1a2b) or plain title. Raises that window and crops the composited screen. Do not use import -window or xwd for an SDL/OpenGL window; those read an empty pixmap and come back black. action=app_probe: focused (default), all, or part of a window title."},
				"max_nodes":          map[string]any{"type": "integer", "description": "app_probe: most elements to list (default 120, at most 400)."},
				"do":                 map[string]any{"type": "string", "description": "action=window: activate, maximize, minimize, restore, move, resize, move_resize, or close."},
				"window_id":          map[string]any{"type": "string", "description": "action=window: id from window_list. title also selects a window."},
				"title":              map[string]any{"type": "string", "description": "action=window or wait: part of a window title. publish: the full post title."},
				"x":                  map[string]any{"type": "number", "description": "action=window move: left edge in screenshot pixels. action=android_input tap: the x pixel of the touch, in screenshot pixels."},
				"y":                  map[string]any{"type": "number", "description": "action=window move: top edge in screenshot pixels. action=android_input tap: the y pixel of the touch, in screenshot pixels."},
				"input":              map[string]any{"type": "string", "description": "action=android_input: what to do on this bot's own Android screen. tap needs x and y; swipe needs x1,y1,x2,y2; text needs text; key needs key or code.", "enum": desktop.AndroidInputActions},
				"x1":                 map[string]any{"type": "number", "description": "action=android_input swipe: the x the finger starts at, in screenshot pixels."},
				"y1":                 map[string]any{"type": "number", "description": "action=android_input swipe: the y the finger starts at, in screenshot pixels."},
				"x2":                 map[string]any{"type": "number", "description": "action=android_input swipe: the x the finger ends at, in screenshot pixels."},
				"y2":                 map[string]any{"type": "number", "description": "action=android_input swipe: the y the finger ends at, in screenshot pixels."},
				"duration_ms":        map[string]any{"type": "number", "description": "action=android_input swipe: how long the finger travels, in ms. Default 300."},
				"code":               map[string]any{"type": "integer", "description": "action=android_input key: the raw Android keyevent number, for a key the tool does not name."},
				"op":                 map[string]any{"type": "string", "description": "action=android_app: install (installs an .apk from the container onto this Android device; pass path and optional package/activity), launch (starts an installed Android app; pass package and optional activity), stop (force-stops package), or list (lists third-party installed packages).", "enum": desktop.AndroidAppActions},
				"package":            map[string]any{"type": "string", "description": "action=android_app: Android applicationId / package name (e.g. com.example.game)."},
				"activity":           map[string]any{"type": "string", "description": "action=android_app: optional Android Activity class name (e.g. .MainActivity) for launch."},
				"width":              map[string]any{"type": "number", "description": "action=window resize: width in screenshot pixels."},
				"height":             map[string]any{"type": "number", "description": "action=window resize: height in screenshot pixels."},
				"for":                map[string]any{"type": "string", "description": "action=wait: change (the screen changes) or window (a window with title appears; gone=true waits for it to close)."},
				"timeout":            map[string]any{"type": "number", "description": "action=wait: seconds, at most 60."},
				"mcp_server":         map[string]any{"type": "string", "description": "action=cap_mcp: MCP id from cap_list."},
				"mcp_tool":           map[string]any{"type": "string", "description": "action=cap_mcp: tool name on that server. Empty lists the tools."},
				"mcp_arguments":      map[string]any{"type": "object", "description": "action=cap_mcp: arguments object for that tool."},
				"cap_kind":           map[string]any{"type": "string", "description": "cap_install/cap_remove: mcp or skill.", "enum": []string{"mcp", "skill"}},
				"spec":               map[string]any{"type": "object", "description": "cap_install: the capability definition. MCP: {name, transport stdio|http, command, args[], env{}, url, headers{}, auth_secret} — stdio runs the command in this cloud desktop, http is called from the cloud. Skill: {name, description, body} — body is the instruction text the bot follows. A spec is used as given when skill_id or mcp_id is also set."},
				"skill_id":           map[string]any{"type": "string", "description": "cap_install: id from a cap_search skill row. When that row has no market id, this is the locator the row printed. Installs that skill into MBot settings."},
				"mcp_id":             map[string]any{"type": "string", "description": "cap_install: id from a cap_search MCP row. Installs that server into MBot settings."},
				"source":             map[string]any{"type": "string", "description": "cap_install: source named by the cap_search row for skill_id or mcp_id."},
				"install_ref":        map[string]any{"type": "string", "description": "cap_install: the install_ref printed on a cap_search skill row. Pass it through unchanged together with skill_id and source."},
				"enabled":            map[string]any{"type": "boolean", "description": "shop_autopay mode=set_turn: whether auto-pay is enabled for this shopping turn."},
				"retention":          map[string]any{"type": "string", "description": "shop_autopay mode=set_retention: once (一次), day (一天), week (一周), or month (一月)."},
				"submit":             map[string]any{"type": "boolean", "description": "shop_pay: whether to submit after filling the payment password (default true)."},
			},
			"required": []string{"action"},
		},
	}
	if desktopMainAgentTurn(request) {
		def = desktopStripMainDriving(def)
	}
	def.ChangesState = desktopCallChangesState
	return []agentruntime.ToolDefinition{def}, nil
}

// desktopScreenAffectingActions are the actions that can change what is
// on the display. After one of them the cached screen OCR describes the
// past, so the next payment-boundary judgement must not read it.
var desktopScreenAffectingActions = map[string]bool{
	"navigate": true, "click": true, "type": true, "press": true,
	"script": true, "batch": true, "rich_fill": true, "upload": true,
	"publish": true, "shop_pick": true, "shop_buy": true,
	"shop_checkout": true, "shop_submit": true, "shop_pay": true, "app_open": true,
	"app_run": true, "open_screen": true, "computer": true,
	"android_input": true,
	"android_app":   true,
	"wait":          true, "wait_until": true,
}

// desktopScreenAffectingAction reports whether this action can change the
// display, and therefore whether the cached screen OCR may still stand for
// the screen as it is now.
func desktopScreenAffectingAction(action string) bool {
	return desktopScreenAffectingActions[strings.ToLower(strings.TrimSpace(action))]
}

func desktopCallChangesState(args map[string]any) bool {
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if action == "" {
		return true
	}
	return !desktopObserveActions[action]
}

// InvokeTool runs one desktop tool call under the run watchdog
// (desktop_watchdog.go), which sees every call whatever guard answers it.
func (m desktopRuntimeModule) InvokeTool(ctx context.Context, request agentruntime.TurnRequest, name string, args map[string]any) (string, error) {
	scope, _, scopeErr := desktopScopeForTurn(request)
	if scopeErr != nil || strings.TrimSpace(name) != desktopToolName {
		return m.invokeDesktopTool(ctx, request, name, args)
	}
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		// The person stopped or cancelled the run: no step runs after it.
		desktopWatchdogStopByUser(scope.RunID)
		return "", errWatchdogStop
	}
	// The screen is not opened here. The model calls action=open_screen when
	// the task needs a visible desktop. Shell, files, and training do not.
	warn, stop := desktopWatchdogBefore(scope, action, args)
	if stop != nil {
		return "", stop
	}
	// A screen or browser step waits here while another task of the same
	// screen has it (desktop_screen_lease.go); other steps never wait.
	// A new lease also waits while the container is over the memory line.
	// The run that already holds the screen keeps going.
	// Shell, ssh and training (bash that does not start a window) do not
	// open a desktop. Opening a screen happens only after the memory gate,
	// and only for an action that draws on the screen.
	screenKey := desktopScreenKey(scope)
	needsScreen := desktopScreenLeaseNeeded(action, args)
	readOnlyQuery := desktopScreenReadOnlyQuery(action, args)
	needsDisplay := needsScreen || readOnlyQuery
	if desktopScreenLeaseEnabled() && needsDisplay && !desktopScreenLeases.heldBy(screenKey, scope.RunID) && !(readOnlyQuery && desktopScreenLeases.hasHolder(screenKey)) {
		if err := waitDesktopMemory(ctx, scope.TenantID, scope.UserID, scope.RunID); err != nil {
			return "", err
		}
	}
	if needsDisplay {
		if err := ensureBotScreen(ctx, scope, false); err != nil {
			desktopWatchdogAfter(scope, err)
			desktopWatchdogResult(scope, action, args, "", err)
			return "", err
		}
	}
	release, leaseNote, leaseErr := desktopScreenLeaseStep(ctx, screenKey, scope.RunID, action, args)
	if leaseErr != nil {
		desktopWatchdogAfter(scope, leaseErr)
		desktopWatchdogResult(scope, action, args, "", leaseErr)
		return "", leaseErr
	}
	out, err := m.invokeDesktopTool(ctx, request, name, args)
	release()
	isAskMarker := err == nil && strings.HasPrefix(out, "__ASK_USER__")
	if err == nil && leaseNote != "" && !isAskMarker {
		out = leaseNote + out
	}
	desktopWatchdogAfter(scope, err)
	desktopWatchdogResult(scope, action, args, out, err)
	if err == nil && !isAskMarker {
		out += warn
	} else if err != nil && warn != "" {
		err = fmt.Errorf("%w%s", err, warn)
	}
	return out, err
}

func (desktopRuntimeModule) invokeDesktopTool(ctx context.Context, request agentruntime.TurnRequest, name string, args map[string]any) (string, error) {
	if strings.TrimSpace(name) != desktopToolName {
		return "", fmt.Errorf("unknown desktop tool %s", name)
	}
	if msg, blocked := desktopRoomFinishBlocked(request); blocked && strings.EqualFold(strings.TrimSpace(desktopArg(args, "action")), "finish") {
		return msg, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// A missing phase is not execution. Direct operateDesktop calls omit this
	// key and keep today's behavior; a bot turn always sets it.
	ctx = context.WithValue(ctx, desktopPhaseKey{}, desktopTurnPhase(request))
	ctx = context.WithValue(ctx, desktopLLMSeesImagesKey{}, desktopTurnSeesImages(request))
	ctx = context.WithValue(ctx, desktopVisionCacheKey{}, desktopVisionKey(request))
	ctx = context.WithValue(ctx, desktopComputerHelperKey{}, strings.TrimSpace(desktopMessageMeta(request)["computer_helper"]) == "1")
	ctx = context.WithValue(ctx, desktopPublishApprovedKey{}, desktopTurnPublishApproved(request))
	if cfg, ok := turnAppConfig(request); ok {
		ctx = context.WithValue(ctx, desktopAppConfigKey{}, cfg)
	}
	if inst, ok := turnInstance(request); ok {
		ctx = context.WithValue(ctx, desktopHubIdentityKey{}, desktopHubIdentity{
			tenantID:   strings.TrimSpace(inst.Metadata["hub_tenant_id"]),
			userID:     strings.TrimSpace(inst.Metadata["hub_user_id"]),
			instanceID: strings.TrimSpace(inst.ID),
		})
	}
	scope, cloud, err := desktopScopeForTurn(request)
	if err != nil {
		return "", err
	}
	// One overlay per run. A new context value on every call used to drop the
	// document cap_install had just written, and the search rows the next
	// cap_install needs. A nested call keeps the overlay already on ctx.
	ctx = desktopBindCapabilityOverlay(ctx, scope)
	noteDesktopRunStart(scope.RunID)
	if strings.TrimSpace(desktopMessageMeta(request)["bot_origin"]) == "schedule" {
		ctx = context.WithValue(ctx, desktopScheduleTurnKey{}, true)
		desktopMarkScheduleRun(scope.RunID)
	}
	if dir := desktopTurnDataDir(request); dir != "" {
		ctx = context.WithValue(ctx, desktopDataDirKey{}, dir)
	}
	// The person's negative checkout answer is a transaction-control event,
	// not merely text for the model to interpret.
	desktopPaymentCancelOnTurn(request, scope)
	// The person's "done" in the chat is the hand-back (desktop_handback_turn.go).
	desktopHandBackOnDoneTurn(ctx, request, scope)
	// The person's 确认 / 拒绝 (button or typed) answers this bot's held command.
	desktopDangerAnswerTurn(ctx, request, scope)
	if turnMsg, meta := desktopTurnMessage(request); turnMsg != "" {
		if strings.TrimSpace(turnMsg) == "服务刚重启，这项任务接着做。" {
			if orig := strings.TrimSpace(meta["bot_task"]); orig != "" {
				turnMsg = orig
			}
		}
		ctx = withDesktopTurnText(ctx, turnMsg)
	}
	// A supplement queued for the next iteration means the person changed the
	// task. Defer every action branch below — including the ones that skip
	// operateDesktopBody (say/delegate/batch/notify) — so a stale message or
	// hand-off cannot run before the new instruction reaches the model.
	if !desktopLongJobInternal(ctx) && desktopSupplementPending(scope) {
		return desktopSupplementGuardNote, nil
	}
	if a := strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))); a == "notify_main" || a == "report" {
		return desktopNotifyMain(ctx, request, args)
	}
	if strings.EqualFold(strings.TrimSpace(desktopArg(args, "action")), "say") {
		return desktopSay(ctx, request, args)
	}
	if a := strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))); a == "list_assignments" || a == "accept_result" || a == "return_result" {
		return desktopAssignmentAction(ctx, request, a, args)
	}
	if strings.EqualFold(strings.TrimSpace(desktopArg(args, "action")), "delegate") {
		return desktopDelegate(ctx, request, args)
	}
	if strings.EqualFold(strings.TrimSpace(desktopArg(args, "action")), "check_inbox") {
		if text := desktopInboxText(ctx, request); text != "" {
			return text, nil
		}
		return "No new messages from other bots.", nil
	}
	if a := strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))); a == "recover" || a == "goal_check" {
		// Self-correction bookkeeping (desktop_recovery.go): no side effect
		// beyond the person's own result files' last-good copy.
		var out string
		var err error
		if a == "recover" {
			out, err = desktopRecover(request, scope, args)
		} else {
			out, err = desktopGoalCheck(ctx, request, scope, args)
		}
		log.Print(desktopStepLogLine(scope.UserID, args, out, err, 0) + " model=" + desktopModelLabel(request))
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), out, err, 0, "")
		return out, err
	}
	if strings.EqualFold(strings.TrimSpace(desktopArg(args, "action")), "batch") {
		ctx = context.WithValue(ctx, desktopInsideBatchKey{}, true)
		desktopMarkBatchStarted(desktopOwner(scope))
		return desktopRuntimeModule{}.invokePlan(ctx, request, name, args)
	}
	if inst, ok := turnInstance(request); ok && inst.Metadata != nil {
		if folder := strings.TrimSpace(inst.Metadata[desktopMaterialsMetadataKey]); folder != "" {
			ctx = context.WithValue(ctx, desktopMaterialsFolderKey{}, folder)
		}
	}
	if cloud {
		ctx = context.WithValue(ctx, desktopCloudKey{}, true)
		ctx = context.WithValue(ctx, desktopPersonKey{}, desktopAccount{TenantID: scope.TenantID, UserID: scope.UserID})
	}
	if fixed, ok := desktopBrowserOpenAsNavigate(args); ok {
		log.Printf("[desktop-step] app_open of the browser with a URL runs as navigate")
		args = fixed
	}
	if fixed, ok := recoverDesktopLeakedArgs(args); ok {
		log.Printf("[desktop-step] recovered leaked tool-call markup into action=%s", desktopArg(fixed, "action"))
		args = fixed
	}
	if desktopMainAgentTurn(request) && desktopbot.MainDropsTool(strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))) {
		return "", fmt.Errorf("这一步由操作电脑的帮手做")
	}
	tidyAction := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if desktopScreenLeaseNeeded(tidyAction, args) {
		desktopTidyOnce(ctx, desktopOwner(scope), tidyAction)
	}
	if err := desktopBudgetCheck(desktopOwner(scope), strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))); err != nil {
		err = desktopGuardRefused(desktopOwner(scope), err)
		log.Print(desktopStepLogLine(scope.UserID, args, "", err, 0) + " model=" + desktopModelLabel(request) + " " + desktopBudgetLogFields(desktopOwner(scope)))
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), "", err, 0, "budget")
		return "", err
	}
	repeatWarn, repeatErr := desktopRepeatCheck(desktopOwner(scope), strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))), args)
	if repeatErr != nil {
		repeatErr = desktopGuardRefused(desktopOwner(scope), repeatErr)
		log.Print(desktopStepLogLine(scope.UserID, args, "", repeatErr, 0) + " model=" + desktopModelLabel(request) + " " + desktopBudgetLogFields(desktopOwner(scope)) + " repeat=refused")
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), "", repeatErr, 0, "refused")
		return "", repeatErr
	}
	// An impaired run may always observe or hand the step to the person
	// (desktop_escape.go): the guards below never refuse those.
	escapeOK := false
	if a := strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))); desktopEscapeAction(a) {
		escapeOK, _ = desktopRunImpaired(desktopOwner(scope))
	}
	if pubErr := desktopPublishSideCheck(ctx, strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))), args); pubErr != nil {
		pubErr = desktopGuardRefused(desktopOwner(scope), pubErr)
		log.Print(desktopStepLogLine(scope.UserID, args, "", pubErr, 0) + " model=" + desktopModelLabel(request) + " publish=refused")
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), "", pubErr, 0, "guard")
		return "", pubErr
	}
	if desktopPublishAllowed(ctx) {
		desktopClearPublishConfirmBlock(desktopOwner(scope))
	}
	if failErr := desktopFailClassCheck(desktopOwner(scope), strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))), args); failErr != nil && !escapeOK {
		failErr = desktopGuardRefused(desktopOwner(scope), failErr)
		log.Print(desktopStepLogLine(scope.UserID, args, "", failErr, 0) + " model=" + desktopModelLabel(request) + " " + desktopBudgetLogFields(desktopOwner(scope)) + " failclass=refused")
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), "", failErr, 0, "guard")
		return "", failErr
	}
	started := time.Now()
	// The step's site is the page this action is for, not whatever page the
	// previous step left open. A publish names it with editor_url; a
	// navigate names it with url.
	if site := desktopActionSite(desktopArg(args, "action"), args); site != "" {
		desktopRunNoteSite(desktopOwner(scope), site)
	}
	desktopEmitStepStart(scope, desktopOwner(scope), args, desktopModelLabel(request))
	actionName := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	npErr := desktopNoProgressCheckStep(ctx, desktopOwner(scope), actionName, args)
	if npErr == nil {
		npErr = desktopBatchDefaultCheck(ctx, desktopOwner(scope), actionName)
	}
	if npErr == nil {
		npErr = desktopAfterPublishCheck(desktopOwner(scope), actionName, args)
	}
	desktopNoteTaskSpec(scope.RunID, desktopTaskRequestText(request))
	desktopSeedEarlierPosts(request, scope)
	if npErr == nil {
		npErr = desktopDriftCheck(desktopOwner(scope), actionName, args, desktopMessageText(request))
	}
	if npErr == nil && actionName == "deliver" {
		npErr = desktopAfterPublishDeliverCheck(desktopOwner(scope), desktopMessageText(request))
	}
	if npErr != nil && escapeOK {
		log.Printf("[desktop-guard] escape: %s permitted on an impaired run (refusal was: %s)", actionName, desktopRuneHead(npErr.Error(), 160))
		npErr = nil
	}
	if npErr != nil {
		npErr = desktopGuardRefused(desktopOwner(scope), npErr)
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), "", npErr, 0, "guard")
		return "", npErr
	}
	recAtt, recErr := desktopRecoveryBefore(request, scope, actionName, args)
	if recErr != nil {
		recErr = desktopGuardRefused(desktopOwner(scope), recErr)
		log.Print(desktopStepLogLine(scope.UserID, args, "", recErr, 0) + " model=" + desktopModelLabel(request) + " recovery=refused")
		desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), "", recErr, 0, "guard")
		return "", recErr
	}
	opArgs, opCtx := args, ctx
	if recAtt != nil && recAtt.deadline > 0 && !(actionName == "bash" && desktopLongJobShouldStart(args)) {
		// A step under a check goal may only use the time its goals
		// reserved for it; the reservation is settled at the step's real
		// end, even when that is after this call stopped waiting.
		// A background long job is handed off; its process is not that reservation.
		stepStart := time.Now()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, recAtt.deadline)
		defer cancel()
		opCtx = withDesktopStepEnd(ctx, func() { recAtt.settle(time.Since(stepStart)) })
		if actionName == "bash" && !desktopLongJobShouldStart(args) {
			opArgs = make(map[string]any, len(args))
			for k, v := range args {
				opArgs[k] = v
			}
			opArgs["command"] = desktopRecBoundCommand(desktopArg(args, "command"), recAtt.deadline)
		}
	}
	var out string
	if actionName == "rich_fill" {
		out, err = desktopRichFill(ctx, scope, args)
		desktopStepEnded(opCtx) // rich_fill returns at its real end
	} else {
		out, err = operateDesktopWithTimeout(opCtx, scope, opArgs)
		if err != nil && ctx.Err() == nil && desktopHealAllowed(desktopOwner(scope), actionName, err) {
			// The step never reached the browser: heal the route and run
			// it once more before the failure counts (desktop_heal.go).
			first := err
			did := desktopHealTransport(ctx, scope)
			log.Printf("[desktop-heal] run=%s action=%s after %q: %s; retrying once", scope.RunID, actionName, desktopClipWhy(first.Error()), did)
			desktopEmitNote(scope, "transport_heal", "bot", did)
			out, err = operateDesktopWithTimeout(opCtx, scope, opArgs)
			if err == nil {
				out = "(the browser connection had dropped; it was reconnected and this step ran again)\n" + out
			} else if desktopTransportFailure(err) {
				err = fmt.Errorf("%w (the connection was reset and the desktop session requested again; it still fails, so this is the infrastructure)", err)
			}
		}
		if err != nil && ctx.Err() == nil && desktopColdStart(err) {
			// The screen stays closed until the model calls open_screen.
			// Opening it here would start a display for a shell-only task.
			err = desktopOpenScreenFirst(err)
		}
		if err != nil && ctx.Err() == nil && desktopOutageAllowed(desktopOwner(scope), actionName, err) {
			// The call never reached the desktop (Hub restarting, or this
			// bot's screen still opening): wait for the service and run the
			// step again before the failure counts (desktop_outage.go).
			out, err = desktopRideOutOutage(ctx, scope, actionName, err, func() (string, error) {
				return operateDesktopWithTimeout(opCtx, scope, opArgs)
			})
		}
	}
	if err == nil && desktopOutageTakeSeen(scope.RunID) {
		// The service is back: blocks the outage caused are lifted.
		desktopClearInfraBlocks(desktopOwner(scope))
	}
	// Blocks the dead route caused are lifted once a step reaches the
	// browser again; a slow page's or site's timeouts stay.
	routeWasDown := desktopRouteDown(scope.RunID)
	desktopNoteRoute(scope.RunID, actionName, err)
	desktopNoteProgressAfterAsk(scope, actionName, err)
	if err == nil && routeWasDown && desktopReachesBrowser(actionName) {
		desktopClearInfraBlocks(desktopOwner(scope))
	}
	if recAtt != nil && recAtt.deadline > 0 && errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("desktop %s stopped at the attempt time its goal had left (%s); run goal_check to measure what was reached", actionName, recAtt.deadline.Round(time.Second))
	}
	noteDesktopPageNeed(scope, out)
	err = desktopDeliverSizeHint(args, err)
	err = desktopbot.ModelFacingError(err)
	took := time.Since(started)
	if err == nil && strings.EqualFold(strings.TrimSpace(desktopArg(args, "action")), "clipboard_set") {
		desktopNoteClipboard(desktopOwner(scope), args)
	}
	desktopRecordStep(ctx, desktopOwner(scope), args, out, err, took)
	if err == nil {
		desktopObservePublishEvidence(desktopOwner(scope), actionName, out)
	}
	desktopNoteStepResult(desktopOwner(scope), err)
	desktopNoteWorkStep(desktopOwner(scope), actionName, err)
	desktopRunProgressSay(desktopOwner(scope), actionName, out, err)
	desktopExperienceRecord(scope, desktopRunSite(desktopOwner(scope)), strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))), args, out, err)
	failWarn := desktopFailClassRecord(desktopOwner(scope), strings.ToLower(strings.TrimSpace(desktopArg(args, "action"))), args, out, err)
	desktopNotePublishAttempt(desktopOwner(scope), actionName, args)
	desktopNoteMedia(scope, actionName, args, out, err)
	desktopRecordBatchDefault(desktopOwner(scope), actionName, out, err)
	desktopRecipeObserve(desktopOwner(scope), actionName, args, out, err)
	if err == nil && (actionName == "deliver" || strings.Contains(out, desktopAppliedMarker)) {
		// Generic verified outcome: a delivered file, or any write that a
		// read-back confirmed (every site), validates the gathering recipe.
		desktopRecipeValidate(desktopOwner(scope))
	}
	recNote := desktopRecoveryAfter(scope, recAtt, out, err, took)
	coach := desktopProgressNote(desktopOwner(scope), actionName, out, err)
	if err == nil && !strings.HasPrefix(out, "__ASK_USER__") {
		if (actionName == "shop_buy" || actionName == "shop_checkout") && desktopAutoPayActive(desktopOwner(scope)) {
			desktopNoteAutoPayCashierReady(desktopOwner(scope).RunID)
		}
		out = spillDesktopToolText(ctx, scope, out, actionName)
		out += recNote + repeatWarn + failWarn + coach + desktopConsumeAutoPayCashierNudge(scope.RunID, actionName)
	} else if failWarn != "" || recNote != "" {
		err = fmt.Errorf("%w%s%s", err, recNote, failWarn)
	}
	log.Print(desktopStepLogLine(scope.UserID, args, out, err, took) + " model=" + desktopModelLabel(request) + " " + desktopBudgetLogFields(desktopOwner(scope)))
	desktopEmitStep(scope, desktopOwner(scope), args, desktopModelLabel(request), out, err, took, "")
	return out, err
}

// spillDesktopToolText writes a long desktop result into the container and
// leaves the path plus one line in the conversation. A failed write keeps the
// original text. The executor then sees a short string and does not spill again.
func spillDesktopToolText(ctx context.Context, scope agentruntime.Scope, body string, action string) string {
	if utf8.RuneCountInString(body) <= desktopSpillLimit(action) {
		return body
	}
	// A deliver record stays whole in the conversation: the outcome check
	// reads it to know a file already reached the person.
	if strings.HasPrefix(strings.TrimSpace(body), "Delivered ") {
		return body
	}
	taskID := strings.TrimSpace(scope.SessionID)
	if taskID == "" {
		taskID = strings.TrimSpace(scope.RunID)
	}
	if taskID == "" {
		taskID = strings.TrimSpace(scope.InstanceID)
	}
	seq := desktopbot.NextSpillSeq(scope.InstanceID, taskID)
	path := desktopbot.ToolResultPath(taskID, seq)
	payload := body
	if len(payload) > desktop.FileContentMax {
		payload = truncateDesktopSpill(payload, desktop.FileContentMax)
	}
	if _, err := desktopContainerFile(ctx, scope, "file_write", map[string]any{"path": path, "content": payload}); err != nil {
		return body
	}
	return desktopbot.ToolResultShown(path, body)
}

// desktopSpillLimit: gathered material (bash/file_read/script output) stays
// inline up to a larger cap. With the 4000-rune cap a 8 KB source dump was
// spilled to a file, and reading that file spilled again, so the model paged
// it with head/sed/file_read for many steps (RUN30/RUN31). Screen/page
// results keep the small cap.
func desktopSpillLimit(action string) int {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "bash", "file_read", "script":
		return desktopbot.ToolResultSpillRunes * 6
	case "probe", "shop_readback", "screenshot", "app_probe", "app_list":
		return desktopbot.ToolResultSpillRunes * 3
	}
	return desktopbot.ToolResultSpillRunes
}

func truncateDesktopSpill(s string, max int) string {
	if len(s) <= max || max <= 0 {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func (desktopRuntimeModule) ContributePrompt(ctx context.Context, request agentruntime.TurnRequest) (string, error) {
	if !desktopAvailable() {
		return "", nil
	}
	if !desktopTurnUsesContainer(request) {
		// Same gate as Tools: a room turn on a bot with no computer still
		// has to hear that action=say is the transcript. The desktop
		// operating manual is not part of that answer.
		if desktopRoomWake(request) && desktopTurnHasNoDesktop(request) {
			return desktopRoomReplyLead + desktopRoomPromptCloser(request), nil
		}
		// A bot without a cloud desktop still has a character, and the
		// owner wrote it in the app. An IM line to that bot must not be
		// answered by a stranger while the web front-end knows its soul.
		if desktopHubBotTurn(request) && desktopTurnCarriesStyle(request) {
			return desktopStylePrompt(request, promptparts.Voice, promptparts.Facts, promptparts.Honesty, promptparts.Progress, promptparts.Quiet), nil
		}
		return "", nil
	}
	if desktopTurnPhase(request) == "plan" {
		return desktopStylePrompt(request, promptparts.Voice, promptparts.Honesty) +
			desktopAndroidDevicePrompt(request) +
			"The current user has one cloud desktop through the desktop tool. " +
			"This turn only inspects it. " +
			"The computer wakes by itself when a step needs it. Never ask the person to start, wake, or confirm starting the desktop. Do not use ask_user for permission to proceed in this phase. " +
			"Use only probe, screenshot, app_list, file_read, file_list, skill_list, cap_list, or cap_skill. That limit is this turn only. " +
			"action=skill_list shows browser scripts already saved. This turn does not run them. " +
			"action=cap_list and action=cap_skill read this account's MCP servers and skills. action=cap_mcp with only mcp_server lists tools. Calling a tool waits until execute. " +
			"Judge whether this turn already finished the request. A finished look or screenshot is the result: say it is done, and do not leave an arrangement. " +
			"If work remains, the reply is one arrangement. Do not ask the user to choose a method, reply with a number, grant a permission, or carry out the work. The confirm control is the approval. " +
			"Installing software belongs in the arrangement: name the Debian packages. This turn does not run apt-get. " +
			"Starting a program belongs in the arrangement. This turn does not start it. " +
			"file_read and file_list read files in this container. Writing a file or running a command belongs in the arrangement. This turn does not write it or run it. " +
			"A machine outside this desktop uses the ssh tool. This turn may list its sessions. Connecting or running a command there belongs in the arrangement. This turn does not connect or run it. " +
			"GitHub and GitLab use the repo tool. This turn may call whoami, issues, issue, status, diff, log, runs, run_log, request, connect, repos, and grant. Cloning, branching, committing, pushing, updating a branch from its base, opening a pull request, merging, dispatching CI, and releasing belong in the arrangement. " +
			"A document the user asked for belongs in that arrangement. This turn does not create the file. After confirmation the chat receives the file, or that turn reports the failure. " +
			"Do not paste the document into the chat, and do not tell the user to copy it into Word. " +
			"The user message is the task order for this turn. Follow it. " +
			"The screenshot is the front window on this desktop, the same one the person is watching. " +
			desktopScreenVisionPrompt(desktopTurnSeesImages(request)) +
			"app_list, probe, and screenshot also list every open browser page, including tabs behind that window. probe reads only the attached page. " +
			"If the page needs a password, verification code, or payment credential, never collect it in chat. A cookie notice is accepted while carrying out the work. The person finishes that secret or payment step on this computer. Describe that and stop. Do not keep looking. " +
			desktopTeamPrompt(request) +
			"Other users have separate desktops. " +
			desktopCapabilityPrompt(request), nil
	}
	prompt := desktopAndroidDevicePrompt(request) +
		"The current user has one cloud desktop through the desktop tool. " +
		"The computer wakes by itself when a step needs it. Never ask the person to start, wake, or confirm starting the desktop. " +
		desktopCapabilityPrompt(request)
	if scope, _, err := desktopScopeForTurn(request); err == nil {
		msgText, handBackMeta := desktopTurnMessage(request)
		desktopInitTurnAutoPay(scope, request, msgText, handBackMeta)
		prompt += desktopAutoPayPromptNote(scope)
		desktopAdoptPaymentHandBackClaim(scope, desktopPaymentHandBackClaimToken(handBackMeta))
		desktopAdoptPaymentVerification(scope)
		// A cancellation is turn-control input, so it must transition before
		// prompt construction even if the model never invokes the desktop tool.
		desktopPaymentCancelOnTurn(request, scope)
		if content, _ := desktopTurnMessage(request); desktop.IsReturnControlMessage(content) {
			// The hand-back message is the payment episode's explicit user
			// transition. Move it before prompt construction so this run is
			// told it is verification, not merely continuation.
			desktopMarkPaymentHandBack(scope)
		} else if desktopPaymentRecheckMessage(content) {
			// Likewise, an explicit payment-recheck request reopens an
			// unverified episode before its prompt is assembled.
			desktopMarkPaymentRecheck(scope)
		}
		prompt += desktopUnwatchedJobsPrompt(scope)
		prompt += desktopExperienceText(scope, "")
		prompt += desktopLedgerPromptText(scope)
		task := desktopTurnTask(request)
		desktopRecipeBegin(scope, task)
		prompt += desktopRecipeText(scope, task)
		prompt += desktopRecoveryPrompt()
	}
	prompt += desktopInboxText(ctx, request)
	if desktopHubBotTurn(request) {
		// A Hub bot's turn text is the person's message (chat reply, feed
		// report, or mailbox wake), so it gets the person-facing voice.
		prompt += desktopStylePrompt(request, promptparts.Voice, promptparts.Facts, promptparts.Honesty, promptparts.Progress, promptparts.Quiet)
	} else {
		prompt += desktopStylePrompt(request, promptparts.Facts, promptparts.Honesty, promptparts.Progress, promptparts.Quiet)
	}
	publishApprovedPrompt := ""
	if desktopTurnPublishApproved(request) {
		publishApprovedPrompt = "Publishing is already explicitly approved by the user in this task. Do NOT call ask_user or request_takeover to ask for publish confirmation, review before publishing, or permission to publish — call action=publish directly once the draft is ready. Follow the principle of not disturbing the user unless there is a genuine blocker (login, captcha, 2FA, payment, or an unrecoverable error). "
		if desktopTaskSpecOf(desktopTaskRequestText(request)).namesASite() {
			publishApprovedPrompt += "This desktop has a real browser with action=publish for the requested sites — never treat it as lacking a publish channel, and never stop after writing local draft files or calling action=deliver. Open the screen and publish to every requested site with action=publish directly. "
		}
	}
	return prompt +
		desktopReplyLead(request) +
		"When the user asked for a file, action=deliver. A file already on this desktop, including a pdf, uses path, and the chat receives that file. name and content send the supplied text under that name. A name ending in .docx is a Word file built from that text. Say that it is attached to this message, or say what failed. Do not ask the user to choose a delivery method or to save the file themselves. Do not refuse a file because of its type. Any size is delivered as is (a large file reaches the person as a download from the server, up to 2 GB); never shrink or re-render a file to get it delivered. Check a generated document by its text and size (pdftotext, ls -l), not by opening it on screen or taking screenshots, unless the person asked about how it looks. " +
		desktopInboundDeliverHint +
		"Do not paste the document into the chat, and do not tell the user to copy it into Word. " +
		desktopReplyCard(request) +
		publishApprovedPrompt +
		"When this phase is already execute, wording left in that order such as 本回合不要, 只说明, 等你点头, 确认后, or 下一轮 is leftover arrangement wording, so carry out the actions and do not ask for confirmation again. " +
		"Do the work in this turn. Do not stop to ask for another confirmation. At the payment step do not stop and do not write your own payment message: first check on the page that the items, the quantity, the delivery address and the total are right, then click the submit-order or pay control itself — that click is intercepted and the person is asked to confirm with one structured question, so your own explanation only confuses. Do not claim the step cannot be done, that conditions are not ready, or that the person need not care; if something truly blocks payment (no payment method, a missing address) name that one fact in one short sentence. A cookie notice is accepted in the script. A password, verification code, or payment credential is never collected in this chat or typed by you. Stop and hand the desktop to the person for that step; after they finish, continue from the same page. After they hand it back, continue the same task on the page that is already open. Do not open another tab of that page. " +
		"The person and this agent share that desktop's browser window, so a login or verification finished by the person stays in this browser. " +
		"A window that only shows a network error is not that session when another page has already loaded. " +
		"app_list, probe, and screenshot list every open browser page, including tabs that are not in front. probe reads only the attached page. " +
		"After they hand it back, continue the original task in this browser. Other pages of this site keep the website login. If this site opens a window, continue there. Do not open another site, profile, or private session. " +
		"web_search and web_fetch use this desktop's network. A site the user may have signed into stays in this desktop browser, because those two tools do not see that login. " +
		"When web_search fails, say which engine failed and why. Do not open google.com, bing.com or baidu.com in this browser to search by hand: the engines the person configured are the ones that search, and a failed engine is a fact to report, not a step to work around. " +
		"Files and commands use action=file_read, file_write, file_edit, file_list, and action=bash inside this container. " +
		"A machine outside this desktop uses the ssh tool: connect, then exec or exec_background. A command that should keep running uses exec_background, then check_task. action=bash stays inside this container. " +
		"When the person asks you to develop, fix a bug, or ship, use the repo tool. To create a new repository under the authorized account or organization, call repo action=create_repo (pass repo=owner/name or name, optional private, description, auto_init=false). Read the issue, clone, reproduce with desktop bash, then action=branch, edit, run the project's tests, commit, and action=pr (it pushes that branch and opens the pull or merge request; an open request for that branch is kept). Then action=runs with ref set to that branch. A failed run uses action=run_log, then fix, commit, and action=push onto the same branch. action=request reads that pull or merge request: whether it can merge, and the review comments. Address those comments, commit, and push. If it is behind or conflicting, action=sync fetches the base branch and merges it here without pushing; conflict markers stay in the files, so edit them, commit, and push. When it can merge and the person wants it on the default branch, action=merge. action=diff is the change. Package with the project's own command, then action=release with asset set to that file (up to 64MB). Do not browse github.com or gitlab.com yourself. If this bot is not authorized, action=connect and send the person that link. They approve organizations and the listed scopes on that page. Then action=repos, they choose repositories, and action=grant saves the choice. Do not ask them to paste a token. A self-hosted GitLab still uses the saved GITLAB_HOST. create_repo, push, pr, merge, dispatch, and release wait for 确认. To keep watching issues, call bot_schedule with an instruction that uses repo action=issues (with since/labels), action=issue (checks comments and timestamps so you never duplicate replies), action=search_issues, action=create_issue, action=update_issue (close/reopen/labels/assignees), action=comment, action=edit_comment, and action=react. " +
		"The screen stays off until action=open_screen. Call open_screen only when this task needs a visible desktop: a browser, a screenshot, a window, or clicking and typing on screen. Do not call it for ssh, training, compiling, files, or any command that only needs a shell. One open_screen is enough for the task. A screen step before that fails and tells you to call it. " +
		desktopTeamPrompt(request) +
		"Other users have separate desktops. " +
		"Web pages: probe once. When the controls are listed, one action=script clicks, types, selects, presses, and scrolls them, including a cookie accept button. Do not probe again between those steps. name on that script keeps it. skill_list then skill_run repeats a saved script without another probe. A password, verification code, or payment credential is never collected in this chat or typed by you. Hand the desktop to the person for that step and resume after they finish. Navigate only to another page of this site. Do not pixel-click the browser. " +
		"A probe with no filter that finds no element ref includes one desktop image so you can see the page. If a filter matches nothing, probe again without it. The next web step is still an element ref, not a pixel click. " +
		"Other apps: action=app_open with program starts a window. xfce4-terminal is already installed. app_open is not a shell. That window does not use the Chinese input method, so ASCII typed into it is literal. app_run focus only activates a window that is already open; exit status 1 means that window is not open. One type step can contain several lines. The terminal is a shell, so a line break runs that line. Write the source as a heredoc in that step, then compile on the next line. Then app_list and one app_run. After click, type, or key, that result includes one fresh desktop image. app_run click uses those pixels. " + desktopScreenVisionClickPrompt(desktopTurnSeesImages(request)) + desktopScreenCheckPrompt(desktopTurnSeesImages(request)) + "Use screenshot when app_list is not enough, or to check a result before any input. screenshot shows the desktop as it is and does not open or raise the browser. For one application window set window to its id or title; import -window and xwd are black for SDL and OpenGL. " +
		"To put a screenshot on the desktop, action=screenshot with name set to one .png file name. The result line Saved is the file that was written under /home/desktop/Desktop. If the result says the screenshot was not written, the desktop folder has no new file. Do not invent a path. " +
		desktopDocumentPrompt +
		"To install software, action=install with packages set to Debian package names. That runs apt-get update and apt-get install -y in this desktop container. " +
		"Do not claim the screen changed until the tool result shows the new page or window. " +
		"Never tell the person that you followed a system rule, a proxy setting, or a URL-tool policy. That is not part of the result." +
		desktopRoomPromptCloser(request), nil
}

// desktopAndroidDevicePrompt tells an android_tablet / android_phone bot what
// device it is on and how to build, install, launch, and test Android apps on
// its own Android screen. Without this, ContributePrompt describes only a
// Linux desktop and bash exposes the owner's Linux $DISPLAY, so an Android
// bot builds Web/Linux binaries instead of APKs.
func desktopAndroidDevicePrompt(request agentruntime.TurnRequest) string {
	kind := ""
	if inst, ok := turnInstance(request); ok {
		if inst.Metadata != nil {
			kind = strings.TrimSpace(inst.Metadata[desktop.BotDesktopTypeMetadataKey])
		}
		if kind == "" && strings.TrimSpace(inst.ID) != "" {
			kind = desktopTurnDeviceKind(agentruntime.Scope{InstanceID: inst.ID})
		}
	}
	if !desktop.BotDesktopTypeIsAndroid(kind) {
		return ""
	}
	deviceName := desktop.BotDesktopTypeName(kind)
	if deviceName == "" {
		deviceName = kind
	}
	return fmt.Sprintf(
		"[Android Device Identity] This bot's own remote desktop is an %s (%s), NOT a Linux desktop. "+
			"action=bash and file_* run in the Linux build/work container (use them to write code, run tests, and build Android .apk files), "+
			"while this bot's visible screen is the %s (no Linux browser, no X11 window manager). "+
			"When developing or testing an app or game on this bot, target Android (build a universal or x86_64 .apk, e.g. default flutter build apk without restricting to arm64-only, or ./gradlew assembleDebug) "+
			"unless the user explicitly asks for another platform; NEVER build a Linux desktop binary or launch an X11 window on $DISPLAY as a substitute for testing on this Android device. "+
			"To test an APK on your own %s: call action=open_screen, then action=android_app with op=install and path=<container .apk path> (optionally with package=<applicationId> to launch right away), "+
			"or op=launch with package=<applicationId>; then use action=screenshot and action=android_input (tap/swipe/text/key) to inspect and interact with the running Android app on screen, "+
			"and action=deliver with path=<container .apk path> to send the APK to the user. ",
		deviceName, kind, deviceName, deviceName,
	)
}

// desktopDocumentPrompt steers Office/document tasks to the fast, reliable
// path. Seen live: a "write an illustrated Office document" task spent 30+
// model rounds re-editing a generator script and never reached a file.
const desktopDocumentPrompt = "Office documents (Word, report, illustrated document): build the file in one action=bash step with python3 and python-docx (installed), or write ODT/HTML and convert with soffice --headless --convert-to docx. " +
	"To check a downloaded picture, use ImageMagick identify (installed); older desktops may lack file and xxd. " +
	"Save it under /home/desktop/Desktop with a fixed name, insert pictures with their file paths (add_picture), and print the saved path and size in the same step. " +
	"If that step fails, fix the error it printed and run it again; do not rewrite the whole script for each small change. " +
	"For a PDF, prefer the bot_generate_pdf tool when it is offered: it renders Markdown straight to the page and never adds a cover. A picture goes in that Markdown as its own line ![caption](https://public-image); public PNG, JPEG, GIF, WebP, and BMP are downloaded and embedded. If you build a PDF on the desktop instead (for example with local images), build a .docx via python-docx with explicit add_picture(path, width=Inches(6.0)) and convert with soffice --headless --convert-to pdf — do NOT rely on HTML CSS max-width:100% with LibreOffice, because LibreOffice ignores CSS max-width on <img> and renders raw pixels (1px = 0.75pt) which overflows A4 pages; if you must convert HTML with LibreOffice, set explicit HTML width/height attributes on every <img> (width <= 600, keeping aspect ratio) and flatten transparent PNGs onto a white background. Do not put a page break, a blank paragraph, or an empty first section before the body text, and a LibreOffice export must not start on a title page. After exporting, run pdftotext -f 1 -l 1 on the file and confirm the first page has text; a PDF that opens on an empty page or has images overflowing the page is refused at deliver. " +
	"Do not type the document into the LibreOffice window key by key, and do not drive its Save As dialog. " +
	"Before reporting, app_open with program libreoffice and the saved path so the front window shows the finished document: the result check compares your report with that screen, and a run whose screen still shows an older page is sent back. " +
	"deliver attaches a file of any size up to 8 MB as it is, so insert pictures at a readable size (about 1600 px source resolution is plenty, with display width still fitted to the page) and never shrink a finished document just to deliver it. " +
	"Do not write your own CDP/DevTools or headless-browser scripts in bash to read or screenshot pages; use navigate, probe, script, and screenshot, which work on the visible browser and are faster. " +
	"The person watches this desktop: when you write or edit a document, open it visibly in its program (app_open, e.g. lowriter ~/Desktop/file.docx) so its window is in front, and keep the browser behind unless the step is a browser step; headless conversion is only for the final export. " +
	"If LibreOffice shows a document-recovery, tip, or first-start dialog, answer that dialog; never delete ~/.config/libreoffice or other profile folders, which hold the person's settings. " +
	"Then action=deliver with that path. Chinese text goes into the file content or through clipboard_set, never through typed keystrokes. " +
	"For a dialog or button in a non-browser window, use app_probe and its element ids before pixel clicks; keyboard shortcuts (ctrl+s, ctrl+o, alt+f4 only on windows you opened) beat menus. "

// srvDesktopRuntimeModules is the module set of the srv composition root.
//
// Every module is registered for the whole process, regardless of whether the
// desktop is configured at startup. The registry is built once (main.go) while
// the Hub identity — MACLAW_HUB_URL and MACLAW_DESKTOP_API_TOKEN — can arrive
// later: a node's srv starts before Hub pushes the pairing through
// PUT /api/v1/admin/service-config/hub-identity, which only sets the running
// process environment (os.Setenv) and does not restart the process or rebuild
// the registry. Returning only botPDFModule when desktopAvailable() was false
// at startup therefore hid desktopRuntimeModule and localRelayModule for the
// life of the process on every node that enrolled before the push landed: the
// bot turns ran without the desktop tool and never woke or drove the isolated
// screen. Each module gates its own Tools/ContributePrompt per turn
// (desktopAvailable, localTaskAvailable, localRelayAvailable), so an
// unconfigured srv still exposes only the PDF tool.
func srvDesktopRuntimeModules() []agentruntime.Module {
	return []agentruntime.Module{desktopRuntimeModule{}, localRelayModule{}, botPDFModule{}}
}

func desktopCDPAddr() string {
	return strings.TrimRight(strings.TrimSpace(os.Getenv(desktopCDPEnv)), "/")
}

func desktopAvailable() bool {
	return desktopCDPAddr() != "" || desktopRemoteSession != nil || desktopHubConfigured()
}

type desktopEndpoint struct {
	CDP     string
	Display string
	// Device is the screen the round drives: android_tablet or
	// android_phone for a redroid container, empty for a Linux desktop
	// and for the computer's own screen.
	Device string
	// HostKind is "gui" when this endpoint is the computer's own screen.
	// The bot record's desktop_type is not copied here.
	HostKind string
	// Capabilities is the session's advertised capability set (optional for
	// older nodes; EffectiveCapabilities falls back to desktop_type/host_kind).
	Capabilities *desktop.SessionCapabilities
}

func (ep desktopEndpoint) EffectiveCapabilities() desktop.SessionCapabilities {
	if ep.Capabilities != nil {
		return *ep.Capabilities
	}
	return desktop.SessionCapabilitiesForDesktop(ep.Device, ep.HostKind, ep.Display)
}

// desktopRunSessionCapabilities returns the bound session capabilities for the
// run, defaulting to Linux container capabilities when no endpoint is bound yet.
func desktopRunSessionCapabilities(scope agentruntime.Scope) desktop.SessionCapabilities {
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" {
		return desktop.DefaultLinuxSessionCapabilities()
	}
	v, ok := desktopRoundWakes.Load(runID)
	if !ok {
		return desktop.DefaultLinuxSessionCapabilities()
	}
	wake, ok := v.(*desktopRoundWake)
	if !ok || wake == nil {
		return desktop.DefaultLinuxSessionCapabilities()
	}
	wake.mu.Lock()
	have := wake.have
	ep := wake.endpoint
	wake.mu.Unlock()
	if !have {
		return desktop.DefaultLinuxSessionCapabilities()
	}
	return ep.EffectiveCapabilities()
}

type desktopBinding struct {
	mu      sync.Mutex
	session *browser.BrowserAgentSession
	addr    string
}

var (
	desktopBindings   sync.Map
	desktopRoundWakes sync.Map
	desktopEnsureFn   = ensureUserDesktop
)

// desktopRoundWake is one round's machine wake. The first tool that needs
// the machine fills it. Later tools in that round reuse it.
type desktopRoundWake struct {
	mu       sync.Mutex
	woken    bool
	have     bool
	endpoint desktopEndpoint
	// userKey is the desktop (owner, or owner plus bot when isolated) whose
	// browser binding this round used. finishDesktopRound drops only that one.
	userKey string
	// scope is the step scope that woke this round (its desktop user names
	// the bot's own display), so the run's end can look at that screen.
	scope agentruntime.Scope
}

func desktopBlockedByPerson(scope agentruntime.Scope) error {
	if person, ok := desktopPersonInstanceID(scope); ok && (person != strings.TrimSpace(scope.InstanceID) || desktopUnattended(scope.InstanceID)) {
		// The person is at the keyboard: the host knows why the step
		// stopped, and the delivery says so in the host's own words.
		desktopNoteReasonCode(scope.RunID, desktopReasonPersonBusy, "the person is signing in on the desktop")
		return fmt.Errorf("用户正在这个桌面里登录或验证，请等这次完成后再操作")
	}
	return nil
}

func operateDesktop(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	command := desktopArg(args, "command")
	// cap_mcp calls an arbitrary MCP tool and may carry a real side effect, so
	// it shares the desktop step journal with send/install/push instead of a
	// separate write path.
	journaled := desktopbot.SideEffect(action, command) || action == "cap_mcp" || action == "cap_install" || action == "cap_remove"
	if !journaled {
		return operateDesktopBody(ctx, scope, args)
	}
	steps := currentDesktopSteps()
	if steps == nil {
		return operateDesktopBody(ctx, scope, args)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The first attempt still enters the body, so an install, git push, or
	// compose up still asks. A key that already succeeded returns here.
	legacyKey := desktopStepKey(scope.RunID, agentruntime.ToolCallID(ctx))
	semanticKey := desktopSemanticStepKey(scope.RunID, desktopbot.EffectName(action, command), args)
	key := semanticKey
	if key == "" {
		key = legacyKey
	}
	var compatKeys []string
	if legacyKey != "" && legacyKey != key {
		compatKeys = []string{legacyKey}
	}
	step := desktopbot.Step{
		RunID:      scope.RunID,
		Tool:       action,
		Key:        key,
		CompatKeys: compatKeys,
		Journaled:  action == "cap_mcp" || action == "cap_install" || action == "cap_remove",
		// A delivery lives on the reply that is published. The journal row
		// still records it for the recovery brief, but a committed row must
		// not suppress the body: the bytes have to be attached to the reply
		// this turn publishes.
		Materialized: desktopbot.MaterializedEffect(action),
	}
	text, _, err := steps.RunDesktopStep(step, command, func() (string, error) {
		return operateDesktopBody(ctx, scope, args)
	})
	return text, err
}

// desktopSemanticStepKey fingerprints the logical desktop effect rather than
// the model call id. json.Marshal orders map keys, and args come from the
// canonical tool payload, so the same operation repeated by a recovery turn
// with a fresh tool_call_id lands on the same journal row. The hash never
// exposes argument secrets in the key itself.
func desktopSemanticStepKey(runID, effect string, args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	canonical, err := json.Marshal(args)
	if err != nil || len(canonical) == 0 {
		return ""
	}
	return desktopbot.SemanticStepKey(runID, effect, string(canonical))
}

// desktopStepKey is the journal key of one side effect. The journal table is
// keyed by this string alone, across runs. A tool_call_id by itself is not
// unique there: local models and recovered tool-call markup reuse ids such as
// call_0, so a later run's install or git push would get the earlier run's
// result without running. The run id scopes it. No call id, no journal.
func desktopStepKey(runID, toolCallID string) string {
	toolCallID = strings.TrimSpace(toolCallID)
	if toolCallID == "" {
		return ""
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return desktopbot.StepKey("", toolCallID, 0)
	}
	return runID + ":" + toolCallID
}

func operateDesktopBody(ctx context.Context, scope agentruntime.Scope, args map[string]any) (out string, err error) {
	principal := scope
	scope = desktopOwner(scope)
	defer func() {
		if err != nil || strings.TrimSpace(out) == "" || strings.HasPrefix(out, "__ASK_USER__") {
			return
		}
		if note := desktopConsumeScreenPaymentNote(scope.RunID); note != "" {
			out += "\n" + note
		}
	}()
	if person, pinned := desktopPinnedPerson(ctx); pinned {
		scope.UserID = person.UserID
		if person.TenantID != "" {
			scope.TenantID = person.TenantID
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	action := strings.ToLower(strings.TrimSpace(desktopArg(args, "action")))
	if !desktopActionAllowed(action) {
		return "", desktopUnknownActionError(action)
	}
	// A supplement the person just sent is still queued for the next loop
	// iteration. Executing the old step now would race that update: the
	// action could press pay, ask for a takeover, or finish the run before
	// the next TransformConversation folds the new instruction in. Postpone
	// this step with a plain note so the model re-plans on the next request.
	// Internal long-job scripts ride their own step and must not be refused.
	if !desktopLongJobInternal(ctx) && desktopSupplementPending(scope) {
		return desktopSupplementGuardNote, nil
	}
	if action == "cap_list" || action == "cap_skill" || action == "cap_search" || action == "cap_mcp" || action == "cap_install" || action == "cap_remove" {
		return desktopCapability(ctx, scope, action, args)
	}
	// Deliver attaches one file to this chat. A path reads that file from the
	// desktop. A name and content build the file here. A login in progress
	// must not turn "send me the file" into another question.
	if action == "finish" {
		return desktopFinishTurn(scope, args)
	}
	if action == "deliver" {
		if phase, keyed := desktopPhase(ctx); keyed && phase != "execute" {
			return "", fmt.Errorf("%s", desktopbot.PlanPhaseNextStep)
		}
		defer beginDesktopActivity(scope.RunID, "正在交付")()
		// A relative or moved path is the one this run's folder holds.
		_ = desktopApplyWorkdir(scope, action, args)
		return deliverDesktopDocument(ctx, scope, args)
	}
	if action == "request_takeover" {
		return requestDesktopTakeoverWithKind(ctx, scope, desktopArg(args, "reason"), desktopArg(args, "takeover_kind"))
	}
	if action == "request_scan" {
		return requestDesktopQRScan(ctx, scope, desktopArg(args, "reason"), desktopArg(args, "direction"))
	}
	if action == "speculate" {
		return operateDesktopSpeculate(ctx, scope, args)
	}
	if err := desktopBlockedByPerson(scope); err != nil {
		return "", err
	}
	if desktopPlanActionAllowed(action) {
		// Pure observation (probe, shop_readback, screenshot, window_list …)
		// never disturbs the person on the display: it is CDP eval or a
		// screen read, not input. It must not wait for them either —
		// payment verification otherwise deadlocks behind a takeover flag
		// that never cleared while the success page is already visible
		// (JD bot1 run_83dbd165, 2026-12-03). The yield call still runs for
		// its lease/auto-handback notes; its blocking error is dropped.
		_ = desktopBotYield(ctx, scope)
	} else if demoskill.Enabled() && action != "screenshot" {
		if note, err := desktopWaitForPerson(ctx, scope); err != nil || note != "" {
			return note, err
		}
	} else if err := desktopBotYield(ctx, scope); err != nil {
		return "", err
	}
	// The payment boundary is evaluated once per round here, not inside the
	// commit gate: the gate only runs for browser/app actions, and a model
	// that falls into a bash OCR loop otherwise idles on the cashier page
	// with money one click away and the person never told (JD bot3
	// run_96cc4efd, 2026-12-03). Reads only the already-attached browser;
	// it never attaches or raises Chromium for a shell round.
	if ask, hold := desktopProactivePaymentHold(ctx, scope); hold {
		return desktopCheckoutPause(scope, ask)
	}
	if marker, hold := desktopAutoPayPrecheck(scope, action, args); hold {
		return marker, nil
	}
	if marker, hold := desktopProactiveSystemDialogHold(ctx, scope, action); hold {
		return marker, nil
	}
	// An action that can change the display invalidates the cached screen
	// OCR: the next round's boundary judgement must read the screen as it
	// is then, not as it was before this action (JD 2026-12-03 04:08:54:
	// the order page became a payment page while the cached OCR text still
	// showed the product page, so the boundary was judged false three more
	// times and the first handoff never fired).
	if desktopScreenAffectingAction(action) {
		defer desktopRefreshScreenScanAsync(scope)
	}
	if action == "navigate" && desktopArg(args, "url") == "" {
		return "", fmt.Errorf("desktop navigate requires url")
	}
	if action == "click" && desktopArg(args, "ref") == "" && desktopArg(args, "text") == "" {
		return "", fmt.Errorf("desktop click requires ref or text")
	}
	if action == "type" && desktopArg(args, "text") == "" {
		return "", fmt.Errorf("desktop type requires text")
	}
	if action == "press" && desktopArg(args, "key") == "" {
		return "", fmt.Errorf("desktop press requires key")
	}
	if phase, keyed := desktopPhase(ctx); keyed && phase != "execute" {
		// Plan may only observe. Every action outside the plan vocabulary is
		// blocked by derivation, so adding an action to the execute list
		// decides its plan-phase posture in the same stroke.
		if !desktopPlanActionAllowed(action) {
			return "", fmt.Errorf("%s", desktopbot.PlanPhaseNextStep)
		}
	}
	if action == "open_screen" {
		defer beginDesktopActivity(scope.RunID, "正在打开屏幕")()
		return openDesktopScreen(ctx, scope)
	}
	if action == "script" {
		if desktopArg(args, "script") == "" {
			return "", fmt.Errorf("desktop script requires script")
		}
		if err := browser.ValidatePageScript(desktopArg(args, "script")); err != nil {
			return "", err
		}
		if name := desktopArg(args, "name"); name != "" {
			if _, err := desktopSkillName(name); err != nil {
				return "", err
			}
		}
	}
	if action == "skill_run" && desktopArg(args, "name") == "" {
		return "", fmt.Errorf("desktop skill_run requires name")
	}
	if action == "job_status" {
		defer beginDesktopActivity(scope.RunID, "正在查看后台任务")()
		out, err := desktopLongJobStatus(ctx, scope, args)
		if err == nil {
			out += desktopRoundNote(scope, "", "", false)
		}
		return out, err
	}
	if action == "job_list" {
		return desktopLongJobList(scope), nil
	}
	if action == "bash" {
		// import -window <id> and xwd -id read an empty pixmap for SDL and
		// OpenGL (snake task: a 214-byte black PNG). The screenshot action
		// raises that window and crops the composited root.
		if err := desktopRefuseWindowPixmap(desktopArg(args, "command")); err != nil {
			return "", err
		}
		if err := desktopRefuseInputInjection(desktopArg(args, "command")); err != nil {
			return "", err
		}
		if err := desktopRefuseBrowserLaunch(desktopArg(args, "command")); err != nil {
			return "", err
		}
	}
	if action == "bash" && !desktopLongJobInternal(ctx) && desktopLongJobShouldStart(args) {
		ctx = withDesktopBashSecrets(ctx, desktopBashSecretNames(args))
		defer beginDesktopActivity(scope.RunID, "正在后台启动任务")()
		out, err := desktopLongJobStart(ctx, scope, principal, args)
		if err == nil {
			cmd := desktopArg(args, "command")
			out += desktopRoundNote(scope, cmd, out, desktopRoundTrainRe.MatchString(cmd))
		}
		return out, err
	}
	if action == "bash" && desktopBashNeedsScreen(args) {
		return operateDesktopBashGUI(ctx, scope, args)
	}
	if action == "proxy_mode" {
		return desktopProxyModeText(ctx, scope.TenantID, scope.UserID)
	}
	if action == "shop_autopay" {
		return desktopShopAutoPayAction(scope, args)
	}
	if action == "file_read" || action == "file_write" || action == "file_edit" || action == "file_list" || action == "bash" {
		if err := refuseDesktopFileBeforeWake(action, args); err != nil {
			return "", err
		}
		if action == "bash" {
			if err := refuseDesktopDanger(ctx, scope, action, args); err != nil {
				return "", err
			}
		}
		workNote := desktopApplyWorkdir(scope, action, args)
		if action == "bash" {
			// This run's own TMPDIR (desktop_scratch.go), on the Hub path
			// and the local container path alike.
			workNote = desktopBotScratch(scope, args) + workNote
		}
		withNote := func(text string, err error) (string, error) {
			if err == nil && workNote != "" {
				text = workNote + text
			}
			return text, err
		}
		// The row names this step on the Hub path too; without it the row kept
		// whatever the last screen step or wake said.
		defer beginDesktopActivity(scope.RunID, desktopContainerPhrase(action))()
		bashNotes := func(out string, err error) (string, error) {
			if err == nil && action == "bash" && !desktopLongJobInternal(ctx) {
				cmd := desktopArg(args, "command")
				out += desktopWaitPollNote(scope, cmd) + desktopRoundNote(scope, cmd, out, false)
			}
			return out, err
		}
		recordOutput := func(text string, err error) (string, error) {
			if err == nil && (action == "file_write" || action == "file_edit") && desktopBoolArg(args, "output") {
				noteDesktopOutput(ctx, desktopArg(args, "path"))
			}
			return text, err
		}
		if desktopHubExecutesTool() {
			return recordOutput(bashNotes(withNote(runDesktopHubTool(ctx, scope, action, args))))
		}
		userKey, keyErr := desktopUserKey(scope)
		if keyErr != nil {
			return "", keyErr
		}
		if _, err := ensureDesktopRound(ctx, scope, userKey, false); err != nil {
			return "", err
		}
		return recordOutput(bashNotes(withNote(operateDesktopContainer(ctx, scope, action, args))))
	}
	var installPackages []string
	if action == "install" {
		names, nameErr := desktop.PackageNames(args["packages"])
		if nameErr != nil {
			return "", fmt.Errorf("desktop install rejected the package list: %w", nameErr)
		}
		installPackages = names
	}
	var openProgram string
	var openArgs []string
	browserOpen := action == "app_open" && desktopIsBrowserProgram(desktopArg(args, "program"))
	if action == "app_open" && !browserOpen {
		parsed, argErr := desktop.ProgramArgs(args["args"])
		if argErr != nil {
			return "", fmt.Errorf("desktop app_open rejected the program: %w", argErr)
		}
		argv, openErr := desktop.OpenArgv(desktopArg(args, "program"), parsed)
		if openErr != nil {
			return "", fmt.Errorf("desktop app_open rejected the program: %w", openErr)
		}
		openProgram = argv[0]
		openArgs = argv[1:]
	}
	// Refuse before a session exists when this command would type into the
	// control that is already focused. A ref, or a click before the text,
	// is checked again at that target. The error is only the code.
	if desktopInsertsIntoFocusedControl(action, args) && desktopPasswordFocused(scope, nil) {
		return "", fmt.Errorf("not_password_field")
	}
	userKey, err := desktopUserKey(scope)
	if err != nil {
		return "", err
	}
	if action == "shop_compare_offers" {
		return desktopShopCompareOffers(args)
	}
	if action == "skill_list" {
		defer beginDesktopActivity(scope.RunID, "正在查看")()
		return listDesktopBrowserSkills(userKey)
	}
	// Only a call with no worker-side guard goes to Hub as one machine call.
	// Screen actions keep the round's display (an isolated bot's own screen),
	// the window raise after app_open, the paste guard, the captcha/page-need
	// read, and the browser session. Those run here and reach the computer
	// through Hub's session, app, open, ctl, and screenshot routes below.
	if desktopHubExecutesTool() && desktopHubRPCDirect(action) {
		if action == "install" {
			if err := refuseDesktopDanger(ctx, scope, action, args); err != nil {
				return "", err
			}
		}
		return runDesktopHubTool(ctx, scope, action, args)
	}
	if err := desktopBotMustOpenScreen(scope, action, args); err != nil {
		return "", err
	}
	endpoint, err := ensureDesktopRound(ctx, scope, userKey, true)
	if err != nil {
		return "", err
	}
	if err := validateDesktopEndpoint(endpoint); err != nil {
		return "", err
	}
	// A phone or tablet has no browser and no X display. Its screen is read
	// over adb. Every other action needs the Linux desktop, and saying so is
	// better than driving the owner's screen by mistake.
	if desktopEndpointIsAndroid(endpoint) && !desktopAndroidActionAllowed(action) {
		return "", desktopAndroidRefuse(action)
	}
	// android_input and android_app act on one Android device and on nothing
	// else. On a Linux desktop there is no Android device, and the op must
	// not fall through to the supervisor, which knows nothing about it.
	if (action == "android_input" || action == "android_app") && !desktopEndpointIsAndroid(endpoint) {
		return "", fmt.Errorf("desktop %s needs an Android device: this bot's screen is a Linux computer desktop", action)
	}
	if action == "install" {
		if err := refuseDesktopDanger(ctx, scope, action, args); err != nil {
			return "", err
		}
		defer beginDesktopActivity(scope.RunID, "正在安装")()
		text, installErr := installDesktopPackages(ctx, scope, installPackages)
		if installErr != nil {
			if strings.TrimSpace(text) == "" {
				return "", installErr
			}
			return trimDesktopText(text), installErr
		}
		return trimDesktopText(text), nil
	}
	binding := desktopBindingFor(userKey)
	binding.mu.Lock()
	defer binding.mu.Unlock()
	// The login may have been decided while this bot waited for the browser.
	// The check above ran before that. Acting now would switch the page.
	if err := desktopBlockedByPerson(scope); err != nil {
		return "", err
	}
	if browserOpen {
		defer beginDesktopActivity(scope.RunID, "正在打开")()
		return desktopActivateBrowser(ctx, scope, endpoint.Display)
	}
	if action == "app_open" {
		defer beginDesktopActivity(scope.RunID, "正在打开")()
		before, listErr := desktopWindowsNow(ctx, scope, endpoint.Display)
		text, openErr := operateDesktopOpen(ctx, scope, endpoint.Display, openProgram, openArgs)
		if openErr != nil || listErr != nil {
			return text, openErr
		}
		if note := desktopRaiseNewWindow(ctx, scope, endpoint.Display, desktopWindowIDs(before), desktopProgramHint(openProgram)); note != "" {
			text = strings.TrimSpace(text + "\n" + note)
		}
		return text, nil
	}
	if action == "verify_state" || action == "wait_until" {
		// Deterministic checks and event waits run on the Cua Driver and
		// never touch this desktop's input.
		if action == "verify_state" {
			return operateDesktopVerifyState(ctx, scope, args)
		}
		return operateDesktopWaitUntil(ctx, scope, args)
	}
	if desktopCtlAction(action) {
		return operateDesktopCtl(ctx, scope, endpoint.Display, action, args)
	}
	if action == "app_list" || action == "app_run" || action == "computer" {
		// A click is delivered before the next type or character key. The
		// focused control is read after that click returns, so a click into
		// a password field is not in the same xdotool command as the text.
		// The typed text is not part of the error. The read attaches the
		// browser and raises Chromium. A named window is focused again
		// after that read. A text step with no named window records the
		// active window before that read only when the read will raise
		// Chromium, then activates the id. key uses the search window
		// stack when one is present, and the terminal ignores those
		// events, so the typing call does not include the search. A failed
		// attach does not block a terminal or another non-browser window.
		var beforeInsert func() error
		stepsArg := args["steps"]
		if action == "computer" {
			stepsArg = desktopComputerActions(args)
		}
		if (action == "app_run" || action == "computer") && appStepsIncludeType(stepsArg) {
			beforeInsert = func() error {
				session, serr := desktopBrowserSession(binding, scope, userKey, endpoint.CDP)
				if serr != nil {
					return serr
				}
				if desktopPasswordFocused(scope, session) {
					return fmt.Errorf("not_password_field")
				}
				return nil
			}
		}
		if action == "app_list" {
			defer beginDesktopActivity(scope.RunID, "正在查看")()
			if desktopEndpointIsHostScreen(endpoint) {
				out, listErr := computeruse.CtlOK(desktopCtlCall(ctx, scope, endpoint.Display, map[string]any{"op": desktop.CtlWindows}))
				if listErr != nil {
					return "", fmt.Errorf("desktop app_list: %w", listErr)
				}
				return desktopCtlResultText("window_list", out, desktop.Shot{}), nil
			}
			text, listErr := operateDesktopApp(ctx, scope, endpoint.Display, action, args, nil)
			attached := ""
			if binding.session != nil && binding.addr == endpoint.CDP && desktopSessionConnected(binding.session) {
				attached = binding.session.TargetID
			}
			return withDesktopPages(text, listErr, endpoint.CDP, attached)
		}
		// Steps replace this with the verb they are actually performing.
		// The shot after an input step says the screen is being read.
		// When the whole command returns, the run is choosing its next step.
		defer beginDesktopActivity(scope.RunID, "正在查看")()
		browserRaises := func() bool {
			return desktopAppBrowserRaises(binding, scope, endpoint.CDP)
		}
		verifySession := func() *browser.BrowserAgentSession {
			// Only a browser already attached is read; verifying must not
			// attach (and raise) Chromium over the window that was typed in.
			if binding == nil || binding.session == nil || binding.addr != endpoint.CDP || !desktopSessionConnected(binding.session) {
				return nil
			}
			if site := binding.session.PageHost(); site != "" {
				desktopRunNoteSite(desktopOwner(scope), site)
			}
			return binding.session
		}
		var attached *browser.BrowserAgentSession
		if binding != nil && binding.session != nil && binding.addr == endpoint.CDP && desktopSessionConnected(binding.session) {
			attached = binding.session
			attached.SetCheckoutOwner(desktopCheckoutOwner(scope))
		}
		if ask, hold := desktopHoldCheckoutForExecution(ctx, scope, attached, endpoint.Display, action, args, false); hold {
			return desktopCheckoutPause(scope, ask)
		}
		if label, hit := desktopClickHitsPublish(ctx, scope, endpoint.Display, stepsArg); hit {
			log.Printf("[desktop-guard] refused publish_needs_confirmation (coordinate click on %q)", label)
			return "", fmt.Errorf("%s (That point is the %q button.)", desktopPublishRefusal, label)
		}
		// The page already needs the person. Do not click or type it.
		if held, heldText, heldErr := desktopHoldForPage(ctx, scope, attached); held {
			return heldText, heldErr
		}
		hostScreen := desktopEndpointIsHostScreen(endpoint)
		if action == "computer" || hostScreen || !desktopAppStepsLegacy(scope, endpoint.Display, args["steps"]) {
			var insert func() error
			if hostScreen {
				insert = nil
			} else {
				insert = beforeInsert
			}
			text, stepErr := operateDesktopSteps(ctx, scope, endpoint.Display, action, args, stepsArg, insert, browserRaises, hostScreen)
			text, stepErr = desktopVerifySteps(ctx, scope, endpoint.Display, stepsArg, verifySession, text, stepErr)
			text, stepErr = desktopVerifyRichBody(desktopOwner(scope), verifySession(), action, args, text, stepErr)
			return desktopFinishObserved(ctx, scope, verifySession(), text, stepErr)
		}
		text, appErr := desktopAppRun(ctx, scope, endpoint.Display, action, args, beforeInsert, browserRaises)
		if appErr != nil || !appStepsIncludeInput(args["steps"]) {
			return desktopFinishObserved(ctx, scope, verifySession(), text, appErr)
		}
		setDesktopActivity(scope.RunID, "正在看屏幕")
		text, appErr = desktopAppRunWithShot(ctx, scope, endpoint.Display, text)
		text, appErr = desktopVerifySteps(ctx, scope, endpoint.Display, stepsArg, verifySession, text, appErr)
		text, appErr = desktopVerifyRichBody(desktopOwner(scope), verifySession(), action, args, text, appErr)
		return desktopFinishObserved(ctx, scope, verifySession(), text, appErr)
	}
	if action == "screenshot" {
		// The shot is the display as it is. Raising the browser here used to
		// cover a game or document with Chromium (snake task, 2026-11-14).
		// Only a network-error document that is the focused page is raised,
		// so the loaded page behind that error is what gets captured.
		name := strings.TrimSpace(desktopArg(args, "name"))
		if name != "" {
			if phase, keyed := desktopPhase(ctx); keyed && phase != "execute" {
				return "", fmt.Errorf("%s", desktopbot.PlanPhaseNextStep)
			}
			if _, err := desktop.DesktopShotFileName(name); err != nil {
				return "", err
			}
		}
		defer beginDesktopActivity(scope.RunID, "正在看屏幕")()
		// Do not call desktopOpenBrowser here. That attaches with
		// StartSharedDesktopSession, which activates the current tab and
		// raises Chromium. After a process restart the binding is empty, so
		// the first screenshot of a resumed game would cover the window it
		// is supposed to show. A session already attached by a browser step
		// may still uncover a page sitting behind a network-error document.
		session := desktopShotBrowser(binding, endpoint.CDP)
		attached := ""
		pageAddr := ""
		if session != nil {
			_ = desktopRaisePageBehindError(session)
			attached = session.TargetID
			pageAddr = endpoint.CDP
		}
		frame, base := desktopFrameFor(scope, endpoint.Display).get()
		opts, _, optErr := computeruse.ShotOptionsFromArgs(args, frame, base)
		if optErr != nil {
			return "", optErr
		}
		opts = desktopPinShotSize(opts)
		// The accessibility list is read before the capture so the screen
		// YOLO gate knows how many elements it already has.
		axBlock, shotCtx := "", ctx
		// A window crop is not the focused window yet; listing that window's
		// elements would describe whatever is in front before the raise.
		if name == "" && opts.Region.Empty() && opts.Window == "" {
			axBlock = desktopAXFirstElements(ctx, scope, endpoint.Display)
			shotCtx = withDesktopVisionHints(ctx, desktopVisionHints{AXCount: desktopAXElementCount(axBlock)})
		}
		shot, _, shotErr := desktopCaptureShot(shotCtx, scope, endpoint.Display, name, opts, opts.Region.Empty() && opts.Window == "")
		if shotErr != nil {
			return "", shotErr
		}
		shot = axBlock + shot
		shot, shotErr = withDesktopPages(shot, nil, pageAddr, attached)
		return desktopFinishObserved(ctx, scope, session, shot, shotErr)
	}

	session, err := desktopBrowserSession(binding, scope, userKey, endpoint.CDP)
	if err != nil {
		return "", err
	}
	if ask, hold := desktopHoldCheckout(ctx, scope, session, endpoint.Display, action, args); hold {
		return desktopCheckoutPause(scope, ask)
	}
	specNote := desktopSpeculateAutoOnce(scope, session)
	defer func() {
		// Registered first so it runs after the disarm below, which waits briefly for a late chooser.
		if session != nil && session.FileChooserBlocked() > 0 {
			if err != nil {
				err = fmt.Errorf("%w (%s)", err, desktopChooserBlockedNote)
			} else {
				out = strings.TrimRight(out, "\n") + "\n" + desktopChooserBlockedNote
			}
		}
	}()
	defer desktopArmChooserForRun(scope, action, session)()
	// Extra copies of the same URL hide the control the next click needs.
	// Close them before this step reads or changes the page.
	switch action {
	case "navigate", "probe", "task_run", "script", "skill_run", "shop_pick", "shop_checkout", "shop_submit":
		_ = session.PruneDuplicatePages()
	}
	// Same rule after attach. A type that names a ref is decided by that
	// ref, not by whichever control happens to be focused.
	if desktopInsertsIntoFocusedControl(action, args) && desktopPasswordFocused(scope, session) {
		return "", fmt.Errorf("not_password_field")
	}
	if err := desktopRichPreCheck(ctx, session, action, args); err != nil {
		return "", err
	}
	// The working row names the site and the step (正在登录 CSDN), not the tool.
	if action == "navigate" {
		desktopNoteActivityPage(scope.RunID, desktopArg(args, "url"))
	} else {
		desktopNoteActivityPage(scope.RunID, session.CurrentURL())
	}
	// A page that already needs the person is not clicked or typed. Opening
	// another site is allowed. Opening another page of this same site is
	// not: that is how a sign-in page gets abandoned without the person.
	if action == "navigate" {
		if desktopSameSite(session.CurrentURL(), desktopArg(args, "url")) {
			if held, heldText, heldErr := desktopHoldForPage(ctx, scope, session); held {
				return heldText, heldErr
			}
		}
	} else if desktopNeedsClearPage(action) {
		if held, heldText, heldErr := desktopHoldForPage(ctx, scope, session); held {
			return heldText, heldErr
		}
	}
	var text string
	switch action {
	case "navigate":
		defer beginDesktopActivity(scope.RunID, "正在打开网页")()
		result, callErr := session.Navigate(desktopArg(args, "url"))
		text, err = desktopActionText(scope, result, callErr)
	case "probe":
		probePhrase := "正在看屏幕"
		if desktopArg(args, "query") != "" {
			probePhrase = "正在查找"
		}
		defer beginDesktopActivity(scope.RunID, probePhrase)()
		obs, callErr := session.Probe(desktopArg(args, "query"))
		text, err = desktopObservationText(ctx, scope, endpoint.Display, desktopArg(args, "query"), obs, callErr)
		text, err = withDesktopPages(text, err, endpoint.CDP, session.TargetID)
	case "task_run":
		steps, stepErr := desktopBrowserSteps(args["steps"])
		if stepErr != nil {
			return "", stepErr
		}
		defer beginDesktopActivity(scope.RunID, desktopBrowserStepsPhrase(steps))()
		state, callErr := browser.RunAgentFastBatchUntilPerson(session, steps, desktopArg(args, "text"))
		if state != nil {
			if flags, ok := desktopPageFlagsFromData(state.ObservationData); ok {
				desktopObservePaymentPageFlags(scope, flags)
			}
		}
		text, err = desktopTaskText(state, callErr)
	case "click":
		defer beginDesktopActivity(scope.RunID, desktopWebStepPhrase(scope.RunID, "正在点击"))()
		var result *browser.BrowserActionResult
		var callErr error
		if ref := desktopArg(args, "ref"); ref != "" {
			result, callErr = session.Click(desktopArg(args, "snapshot_id"), ref, "")
		} else {
			result, callErr = session.ClickText(desktopArg(args, "snapshot_id"), desktopArg(args, "text"))
		}
		text, err = desktopActionText(scope, result, callErr)
	case "type":
		defer beginDesktopActivity(scope.RunID, desktopWebStepPhrase(scope.RunID, "正在输入"))()
		result, callErr := session.Type(desktopArg(args, "snapshot_id"), desktopArg(args, "ref"), "", desktopArg(args, "text"))
		text, err = desktopActionText(scope, result, callErr)
		text, err = desktopVerifyBrowserType(session, desktopArg(args, "text"), text, err)
		desktopNoteAppliedProgress(scope, session, desktopArg(args, "text"), text, err)
	case "press":
		defer beginDesktopActivity(scope.RunID, desktopWebStepPhrase(scope.RunID, desktopKeyPhrase(desktopArg(args, "key"))))()
		result, callErr := session.Press(desktopArg(args, "key"))
		text, err = desktopActionText(scope, result, callErr)
	case "script":
		defer beginDesktopActivity(scope.RunID, desktopScriptPhrase(desktopArg(args, "script")))()
		result, callErr := browser.RunPageScriptBatch(session, desktopArg(args, "script"), desktopArg(args, "name"), userKey, desktopBrowserSkillRoot)
		text, err = desktopActionText(scope, result, callErr)
		text, err = desktopVerifyBrowserScript(session, desktopArg(args, "script"), text, err)
		desktopNoteAppliedProgress(scope, session, browser.ScriptWrittenText(desktopArg(args, "script")), text, err)
		text, err = desktopVerifyRichBody(desktopOwner(scope), session, action, args, text, err)
		if err != nil && desktopScriptErrIsNavigation(err) {
			// The page navigated (e.g. after a submit) while the script ran.
			// That is a page change, not a failure: report where it went so
			// the model does not retry or wait (RUN33). A sign-in page
			// still hands the desktop over instead of telling the model to
			// read it and continue.
			pages, _ := withDesktopPages("", nil, endpoint.CDP, session.TargetID)
			return desktopFinishObserved(ctx, scope, session, "script ended because the page navigated (a submit or link took effect). Do not rerun it; read the new page.\n"+strings.TrimSpace(pages), nil)
		}
		if scriptErr := err; scriptErr != nil {
			// A script that threw did not do its job; withDesktopPages would
			// turn it into an ok result with a page list.
			pages, _ := withDesktopPages("", nil, endpoint.CDP, session.TargetID)
			return desktopFinishObserved(ctx, scope, session, "", fmt.Errorf("page script failed: %s\n%s", desktopStepClip(scriptErr.Error(), 300), strings.TrimSpace(pages)))
		}
		text, err = withDesktopPages(text, err, endpoint.CDP, session.TargetID)
	case "upload":
		defer beginDesktopActivity(scope.RunID, "正在上传文件")()
		text, err = desktopUpload(session, args)
		text, err = withDesktopPages(text, err, endpoint.CDP, session.TargetID)
	case "publish":
		defer beginDesktopActivity(scope.RunID, "正在发布")()
		if err = desktopResolvePublishBody(ctx, scope, args); err == nil {
			text, err = desktopPublish(desktopOwner(scope), session, args)
		}
	case "shop_pick":
		defer beginDesktopActivity(scope.RunID, "正在选择商品")()
		if text = desktopPaymentBuyRefusal(scope); text != "" {
			break
		}
		result, pick, callErr := session.ShopPick(desktopArg(args, "query"), desktopArg(args, "prefer"), desktopIntArg(args, "index"))
		text, err = desktopActionText(scope, result, callErr)
		if pick.Picked.URL != "" {
			title := strings.TrimSpace(pick.Picked.Title)
			if title == "" {
				title = strings.TrimSpace(pick.Picked.Text)
			}
			desktopRememberPickedProduct(scope.RunID, title, pick.Picked.Price)
			text = strings.TrimSpace(desktopShopPickText(pick) + "\n" + text)
		}
	case "shop_buy":
		defer beginDesktopActivity(scope.RunID, "正在下单购买")()
		if text = desktopPaymentBuyRefusal(scope); text != "" {
			break
		}
		result, buy, callErr := session.ShopBuy(desktopArg(args, "mode"))
		desktopRememberBoughtProduct(scope.RunID, buy.Product, buy.Price)
		if callErr != nil || result != nil {
			// ShopBuy reports through ShopBuyResult and returns a nil action
			// result on success — the empty-result guard does not apply.
			text, err = desktopActionText(scope, result, callErr)
		}
		if buy.Clicked != "" || buy.NeedSpec || len(buy.Found) > 0 {
			text = strings.TrimSpace(desktopShopBuyText(buy) + "\n" + text)
		}
	case "shop_checkout":
		defer beginDesktopActivity(scope.RunID, "正在进入结算")()
		if text = desktopPaymentBuyRefusal(scope); text != "" {
			break
		}
		result, checkout, callErr := session.ShopCheckout()
		if callErr != nil || result != nil {
			// ShopCheckout reports through ShopCheckoutResult and returns a nil
			// action result on success, like shop_buy.
			text, err = desktopActionText(scope, result, callErr)
		}
		if checkout.Clicked != "" || checkout.State != "" || len(checkout.Found) > 0 {
			text = strings.TrimSpace(desktopShopCheckoutText(checkout) + "\n" + text)
		}
	case "shop_submit":
		defer beginDesktopActivity(scope.RunID, "正在提交订单")()
		if text = desktopPaymentBuyRefusal(scope); text != "" {
			break
		}
		result, submit, callErr := session.ShopSubmit()
		if callErr != nil || result != nil {
			// ShopSubmit reports through ShopSubmitResult and returns a nil
			// action result on success, like shop_checkout.
			text, err = desktopActionText(scope, result, callErr)
		}
		if submit.Clicked != "" || submit.State != "" || len(submit.Found) > 0 {
			text = strings.TrimSpace(desktopShopSubmitText(submit) + "\n" + text)
		}
	case "shop_pay":
		defer beginDesktopActivity(scope.RunID, "正在自动输入支付密码")()
		text, err = desktopShopPayAction(ctx, scope, session, endpoint.Display, args)
	case "shop_readback":
		defer beginDesktopActivity(scope.RunID, "正在查看")()
		text, err = desktopShopReadback(scope, session)
	case "skill_run":
		defer beginDesktopActivity(scope.RunID, desktopWebStepPhrase(scope.RunID, "正在操作网页"))()
		result, callErr := browser.RunSavedPageScript(session, userKey, desktopArg(args, "name"), desktopBrowserSkillRoot)
		text, err = desktopActionText(scope, result, callErr)
		text, err = withDesktopPages(text, err, endpoint.CDP, session.TargetID)
	default:
		return "", fmt.Errorf("desktop action must be navigate, probe, click, type, or press")
	}
	if site := desktopSiteOf(action, args, session); site != "" {
		desktopRunNoteSite(desktopOwner(scope), site)
		desktopExperienceNoteSite(scope, site)
		if err == nil {
			if lesson := desktopExperienceOnFirstVisit(scope, site); lesson != "" {
				text = strings.TrimRight(text, "\n") + "\n" + lesson
			}
		}
	}
	phase := "execute"
	if value, keyed := desktopPhase(ctx); keyed {
		phase = value
	}
	if specNote != "" && err == nil {
		text = strings.TrimRight(specNote, "\n") + "\n" + strings.TrimLeft(text, "\n")
	}
	if err == nil {
		desktopNoteOrderSnapshot(scope, session, text)
	}
	return finishDesktopActionPhase(scope, text, err, phase)
}

// finishDesktopAction stops the turn when the desktop is waiting for a person.
// The agent loop treats the ask-user marker as a pause, so it does not keep
// clicking. The same instance continues when the user sends the next command.
const desktopLoginQuestion = "这一步需要你在当前桌面的浏览器里完成登录或验证。登录状态会留在这个浏览器里，完成后这个 MBot 会接着操作。"

func finishDesktopAction(scope agentruntime.Scope, text string, err error) (string, error) {
	return finishDesktopActionPhase(scope, text, err, "execute")
}

// desktopAnnotateOrderEvidence scopes the order_success page flag to the run
// reading it. The flag is stateless — it only says what the page shows, not
// whose work that page is. A shopping task that opens on the previous order's
// success page (the browser simply stayed there) used to read it as its own
// completion and stop before it ever searched (11-28: the fresh drink order
// never started). Only a run that committed an order submit or payment itself
// may treat the page as its own evidence; for every other run the note says
// exactly whose page this is and what it may be used for.
func desktopAnnotateOrderEvidence(scope agentruntime.Scope, text string) string {
	if !strings.Contains(text, "order_success") || browser.RunHasCheckoutCommit(scope.RunID) {
		return text
	}
	note := "ORDER_EVIDENCE: 这个订单成功/待发货页面不是本次任务产生的（本次任务还没有完成过任何提交订单或支付动作）。它只是之前任务或人工操作留下的页面：核对旧订单时可以引用其中的订单号、地址、金额；但如果本次任务是新的购买，它不能算完成证据——必须离开这个页面，重新搜索、加购、结算、支付。"
	return strings.TrimSpace(text) + "\n" + note
}

// desktopPaymentVerificationNote is the verification owner's scoped briefing.
// Without a scope the model dropped onto the order-list page reads every
// order it can see and reports them all — the 2026-12-05 JD summary listed
// the whole order history (even an address row as a ¥28.91 "item") before
// the real order. The episode's creation time is the mechanical line
// between "this purchase" and history, and a terminal episode already
// carries the mechanical verdict, which turns verification from open
// exploration into a short confirmation.
func desktopPaymentVerificationNote(scope agentruntime.Scope) string {
	note := "PAYMENT_VERIFICATION: 用户已经确认支付并交还桌面；当前 continuation 的职责是核验这次支付episode的结果，不是继续购物。残留的 payment_confirm 页面标记不得再次交还同一支付步骤。读取订单页/shop_readback，机械核对订单号、商品明细、数量、收货地址、实付金额和支付/发货状态；然后明确汇报购物成功或失败。只有出现明确的新支付提交动作时才创建新的支付确认episode。" +
		"汇报只含本次这一笔订单：不得罗列购物车内容、其它历史订单或候选商品；订单列表页上的其它订单不是本次任务的结果，看一眼就够，不要抄进汇报。"
	if episode, ok := desktopPaymentEpisodeFor(scope); ok {
		if !episode.CreatedAt.IsZero() {
			note += "本次支付发起时间约为 " + episode.CreatedAt.Local().Format("2006-01-02 15:04") + "；只有下单时间在此之后一两分钟内的订单才可能是本次订单，更早的一定不是。"
		}
		switch episode.State {
		case desktopPaymentSucceeded:
			note += "机械证据已经确认本次支付成功（" + strings.TrimSpace(episode.Evidence) + "）；你的任务是打开订单详情核对订单号、商品、金额、地址并简要汇报这一笔，不需要翻遍订单列表。"
		case desktopPaymentFailed:
			note += "机械证据已经确认本次支付失败（" + strings.TrimSpace(episode.Evidence) + "）；核对后如实汇报失败，不要重新发起支付。"
		case desktopPaymentUnverified:
			note += "之前的核验未能确认支付结果；这次请直接打开本次订单的详情页核对。"
		}
	}
	return note
}

// finishDesktopActionPhase hands the desktop to a person only during execution.
// A plan probe that sees a login wall returns the observation and does not
// record a handoff or the login question.
func finishDesktopActionPhase(scope agentruntime.Scope, text string, err error, phase string) (string, error) {
	text = desktopAnnotateOrderEvidence(scope, text)
	reason := desktopAttentionReason(text)
	if reason == "" {
		return text, err
	}
	if phase != "execute" {
		return text, err
	}
	// The person changed the task while this step ran. Do not record a
	// handoff, payment episode or ask-user pause for the old task: leave the
	// observation and a plain note so the next iteration re-plans with the
	// supplement instead of pausing the run and reaping it as missed.
	if desktopSupplementPending(scope) {
		return desktopWithSupplementGuard(text), err
	}
	if reason == "payment_confirm" && desktopAutoPayActive(scope) {
		desktopNoteAutoPayCashierReady(scope.RunID)
		return text, err
	}
	if reason == "payment_confirm" && !desktopUnattended(scope.InstanceID) {
		if turnState, _ := desktopAutoPayTurnState(scope); turnState == "unset" {
			site := desktopCurrentShoppingSite(scope, "probe", nil)
			if site != "" {
				desktopSetInstanceShoppingIntent(scope.InstanceID, true)
				desktopSetInstanceShoppingSite(scope.InstanceID, site)
				if ask, ok := desktopAutoPayPrecheck(scope, "probe", nil); ok {
					return ask, nil
				}
			}
		}
	}
	if reason == "payment_confirm" && desktopPaymentVerificationOpen(scope) {
		return strings.TrimSpace(text + "\n" + desktopPaymentVerificationNote(scope)), err
	}
	if reason == "login_wall" || reason == "mfa" {
		desktopNoteRunBlocker(scope.RunID, reason)
		desktopNoteReasonCode(scope.RunID, desktopReasonLoginWall, reason)
	}
	if reason == "payment_confirm" {
		// 刚刚才问过这一笔支付，就不要再问一次：主动路径早有这个宽限
		// 窗口，page-flag 路径没有，每一回合看到支付页都会再问一遍。
		if desktopPaymentAskOnCooldown(scope) {
			return strings.TrimSpace(text + "\nPAYMENT_ASK_OPEN: 这一步的接管请求刚刚已经发出，正在等这个人处理；不要再重复交还同一笔支付。"), err
		}
		desktopBeginPaymentEpisode(scope)
		if !desktopPaymentNeedsUser(scope) {
			return strings.TrimSpace(text + "\nPAYMENT_EPISODE_CLOSED: 这个 payment_confirm 页面属于已经关闭或正在核验的支付 episode，不得再次交还。根据 episode 终态汇报支付成功/失败/未能核验；只有明确的新支付提交动作才允许创建新的支付确认 episode。"), err
		}
		desktopNoteRunBlocker(scope.RunID, reason)
	}
	// Remember the page even when nobody is here to take the keyboard, so a
	// later computer batch does not type the password or the code.
	noteDesktopPageNeed(scope, "page flags: "+reason)
	// A login wall, a verification code, a QR code, a captcha, or a payment
	// is the person's step on this desktop. The bot does not collect the
	// password or the code and type it.
	if desktopUnattended(scope.InstanceID) {
		return strings.TrimSpace(text + "\n这次是自动任务，没有人在桌面旁完成登录或验证。"), fmt.Errorf("desktop needs a person")
	}
	noteDesktopHandoffReason(scope.TenantID, scope.UserID, scope.InstanceID, reason, scope.RunID)
	noteDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID, reason, scope.RunID)
	noteDesktopResume(scope)
	question := desktopLoginQuestion
	// The payment step is not a chat answer: the money moves on the person's
	// screen and the checkout gate owns that step, so it gets no invented
	// buttons. A login or a verification has exactly two answers — the
	// person did it, or the step is not theirs to do — and the task list
	// offers those as buttons instead of an empty text box.
	handoffAnswers := true
	if reason == "payment_confirm" {
		question = "这一步是支付。请先点「人类接管」，在当前桌面的浏览器里核对订单和金额并完成支付；支付后再点「交还给 MBot」，MBot 会接着核验结果。"
		handoffAnswers = false
	}
	return agent.AskUserResultMarker(&agent.AskUserRequest{
		Question:       question,
		InputType:      "text",
		Takeover:       true,
		HandoffAnswers: handoffAnswers,
	}), nil
}

// desktopReadPageFlags reads the attached page. Tests replace it.
var desktopReadPageFlags = func(session *browser.BrowserAgentSession) (browser.BrowserPageFlags, error) {
	if session == nil {
		return browser.BrowserPageFlags{}, fmt.Errorf("no page")
	}
	return session.PeekPageFlags()
}

// desktopNeedsClearPage is an action that changes the current page. Probe
// and shop_readback only look. Navigate is decided separately: another
// site may be opened, this site may not.
func desktopNeedsClearPage(action string) bool {
	switch action {
	case "click", "type", "press", "script", "skill_run", "task_run", "upload", "publish", "shop_pick", "shop_buy", "shop_checkout", "shop_submit":
		return true
	default:
		return false
	}
}

// desktopSameSite reports whether target stays on the page's site. An empty
// address stays: it is not a request to leave. accounts.google.com and
// google.com are one site; a sign-in host is not a way off the login page.
func desktopSameSite(currentURL, targetURL string) bool {
	current := desktopSiteRoot(desktopURLHost(currentURL))
	target := desktopSiteRoot(desktopURLHost(targetURL))
	if current == "" || target == "" {
		return true
	}
	return current == target
}

// desktopMultiPartSuffix is a public suffix that needs one more label
// (amazon.co.uk, not co.uk).
var desktopMultiPartSuffix = map[string]bool{
	"co.uk": true, "org.uk": true, "ac.uk": true,
	"com.cn": true, "net.cn": true, "org.cn": true,
	"com.au": true, "co.jp": true, "com.hk": true, "com.tw": true,
	"com.sg": true, "co.kr": true, "com.br": true, "co.nz": true,
	"co.in": true, "com.mx": true,
}

func desktopSiteRoot(host string) string {
	host = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "www.")
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return host
	}
	suffix := parts[len(parts)-2] + "." + parts[len(parts)-1]
	if desktopMultiPartSuffix[suffix] && len(parts) >= 3 {
		return parts[len(parts)-3] + "." + suffix
	}
	return suffix
}

func desktopURLHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// desktopHoldForPage stops a computer or app step before it clicks or types
// a page that already needs the person. A page that no longer does clears
// the earlier stop, so the next step can run.
func desktopHoldForPage(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession) (bool, string, error) {
	if phase, keyed := desktopPhase(ctx); keyed && phase != "execute" {
		return false, "", nil
	}
	if session == nil {
		return false, "", nil
	}
	flags, err := desktopReadPageFlags(session)
	if err != nil {
		return false, "", nil
	}
	text := appendDesktopPageFlags("page", map[string]interface{}{"page_flags": flags})
	if desktopAttentionReason(text) == "" {
		noteDesktopPageNeed(scope, "page flags: none")
		return false, "", nil
	}
	out, outErr := finishDesktopActionPhase(scope, text, nil, "execute")
	return true, out, outErr
}

// desktopFinishObserved applies the same person-gate to a screenshot or a
// computer batch, whose own result does not carry page flags.
func desktopFinishObserved(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, text string, err error) (string, error) {
	phase := "execute"
	if value, keyed := desktopPhase(ctx); keyed {
		phase = value
	}
	if session != nil && !strings.Contains(desktopAttentionText(text), "page flags:") && !strings.Contains(desktopAttentionText(text), browser.LoginWallMarker) {
		if flags, peekErr := desktopReadPageFlags(session); peekErr == nil {
			desktopObservePaymentPageFlags(scope, flags)
			// The screenshot is appended after the observation. A flag line
			// after it is invisible: the person-gate ignores screen text.
			text = desktopInsertBeforeVision(text, desktopFlagLine(flags))
		}
	}
	return finishDesktopActionPhase(scope, text, err, phase)
}

func desktopFlagLine(flags browser.BrowserPageFlags) string {
	noted := appendDesktopPageFlags("observed", map[string]interface{}{"page_flags": flags})
	index := strings.Index(noted, "page flags:")
	if index < 0 {
		return ""
	}
	return noted[index:]
}

// desktopInsertBeforeVision puts a page-flag line where the person-gate
// reads it: before screen_vision and before the screenshot image.
func desktopInsertBeforeVision(text, line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return text
	}
	cut := len(text)
	for _, mark := range []string{"\nscreen_vision:", "\x00[maclaw-model-image "} {
		if index := strings.Index(text, mark); index >= 0 && index < cut {
			cut = index
		}
	}
	if cut == 0 || strings.HasPrefix(text, "screen_vision:") || strings.HasPrefix(text, "\x00[maclaw-model-image ") {
		if text == "" {
			return line
		}
		return line + "\n" + text
	}
	if cut == len(text) {
		return text + "\n" + line
	}
	return text[:cut] + "\n" + line + text[cut:]
}

func desktopNeedsPerson(text string) bool {
	return desktopAttentionReason(text) != ""
}

// desktopReplyNeedsComputer is the person's step when the reply itself says
// so. A QR login often has no password field, so the page-flag handoff never
// fires and the turn ends as an ordinary sentence.
func desktopReplyNeedsComputer(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if strings.Contains(text, "接管电脑") || strings.Contains(text, "请接管") || strings.Contains(text, "需要你接管") {
		return "computer_takeover"
	}
	// 尚未登录 contains 未登录, not 已登录. A finished scan is a report.
	succeeded := (strings.Contains(text, "已登录") || strings.Contains(text, "登录成功") || strings.Contains(text, "扫码成功") || strings.Contains(text, "已通过扫码登录")) &&
		!strings.Contains(text, "尚未登录") && !strings.Contains(text, "未登录")
	asks := strings.Contains(text, "缺少") || strings.Contains(text, "需要你") || strings.Contains(text, "请你") || strings.Contains(text, "请在") || strings.Contains(text, "尚未登录") || strings.Contains(text, "未登录")
	if succeeded && !asks {
		return ""
	}
	qrAsk := strings.Contains(text, "扫描二维码") || strings.Contains(text, "扫码登录") || strings.Contains(text, "二维码登录")
	if qrAsk && asks && !succeeded {
		return "login_wall"
	}
	// The takeover button opens THIS desktop's screen, so a prose-inferred
	// wall only makes sense when the login is something a person can do on
	// that screen — a web page, the browser, the desktop itself. A reply
	// about logging into a remote machine's SSH, an app on another computer,
	// or a LAN device (run_c95d2b44: 「登录 MaClaw 应用」「远程登录 SSH」 for
	// a Mac mini) has nothing to take over: the cloud desktop shows no such
	// login page and the button is a dead end.
	onThisDesktop := strings.Contains(text, "桌面") || strings.Contains(text, "浏览器") ||
		strings.Contains(text, "页面") || strings.Contains(text, "网页") || strings.Contains(text, "网站")
	if asks && !succeeded && onThisDesktop && (strings.Contains(text, "登录") || strings.Contains(text, "验证码") || strings.Contains(text, "人机验证")) {
		return "login_wall"
	}
	return ""
}

// noteDesktopReplyHandoff records a computer handoff from the finished reply
// when the tool path did not already see a login wall. A scheduled run has
// nobody at the desktop, so it does not hold the keyboard.
func noteDesktopReplyHandoff(tenantID, userID, instanceID, text string, runID ...string) {
	if desktopUnattended(instanceID) {
		return
	}
	// The host knows why the step stopped, and a wait is not a handoff.
	// The person using the desktop, a route without the desktop tool and a
	// spent budget are waits: the reply must not turn them into a hand-back
	// by wording, and a hand-back there asks the person for a click they do
	// not have to make (the hand back is automatic).
	switch code, _ := desktopReasonCodeOf(desktopFlagRunID(runID)); code {
	case desktopReasonPersonBusy, desktopReasonTakeoverPending, desktopReasonRouteSubset, desktopReasonBudgetSpent:
		return
	}
	// The tool path already held the desktop for this turn. A second note
	// would count the hold twice and could replace a more specific reason.
	// A flag left over from another run is not this turn's hold: it must not
	// silence a handoff this turn is asking for.
	if desktopHandoffBelongsTo(tenantID, userID, instanceID, runID...) {
		return
	}
	reason := desktopReplyNeedsComputer(text)
	if reason == "" {
		return
	}
	noteDesktopHandoffReason(tenantID, userID, instanceID, reason, desktopFlagRunID(runID))
	noteDesktopAttention(tenantID, userID, instanceID, reason, desktopFlagRunID(runID))
	noteDesktopResume(agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID})
}

func desktopAttentionReason(text string) string {
	// The screenshot and its screen_vision are appended after the page
	// observation. Words in that reading, including "page flags:" and
	// "captcha challenge", are on-screen text, not a handoff signal.
	text = desktopAttentionText(text)
	if strings.Contains(text, "handoff=captcha") || strings.Contains(text, "captcha challenge") {
		return "captcha_widget"
	}
	flags := desktopPageFlagsLine(text)
	if flags != "" {
		for _, name := range []string{"captcha_widget", "login_qr", "payment_confirm", "login_wall", "mfa"} {
			if strings.Contains(flags, name) {
				return name
			}
		}
	}
	// Navigate names a sign-in URL even when the first screen has no
	// password field yet (Amazon "Sign in or create account"). A blank
	// page uses the same marker and is not a login.
	if strings.Contains(text, browser.LoginWallMarker+" captcha") {
		return "captcha_widget"
	}
	if strings.Contains(text, browser.LoginWallMarker+" login_url") || strings.Contains(text, browser.LoginWallMarker+" login_form") {
		return "login_wall"
	}
	return ""
}

func desktopAttentionText(text string) string {
	cut := len(text)
	for _, mark := range []string{"\nscreen_vision:", "\x00[maclaw-model-image "} {
		if i := strings.Index(text, mark); i >= 0 && i < cut {
			cut = i
		}
	}
	if strings.HasPrefix(text, "screen_vision:") {
		return ""
	}
	return text[:cut]
}

func desktopPageFlagsLine(text string) string {
	index := strings.Index(text, "page flags:")
	if index < 0 {
		return ""
	}
	flags := text[index:]
	if end := strings.IndexByte(flags, '\n'); end >= 0 {
		flags = flags[:end]
	}
	return flags
}

type desktopPhaseKey struct{}

type desktopScheduleTurnKey struct{}
type desktopDataDirKey struct{}

func desktopTurnDataDir(request agentruntime.TurnRequest) string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return strings.TrimSpace(input.DataDir)
	case *agentservice.ExecuteRequest:
		if input == nil {
			return ""
		}
		return strings.TrimSpace(input.DataDir)
	default:
		return ""
	}
}

type desktopInsideBatchKey struct{}

type desktopCloudKey struct{}

type desktopPersonKey struct{}

func desktopPhase(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	value, ok := ctx.Value(desktopPhaseKey{}).(string)
	return value, ok
}

// desktopHubBotTurn is a turn of a Hub bot instance. Its final text reaches
// the person: a chat reply, a delegate report in the feed, or a wake run.
func desktopHubBotTurn(request agentruntime.TurnRequest) bool {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return strings.TrimSpace(input.Instance.Metadata["hub_bot"]) == "1"
	case *agentservice.ExecuteRequest:
		return input != nil && strings.TrimSpace(input.Instance.Metadata["hub_bot"]) == "1"
	default:
		return false
	}
}

// desktopWakeTurn is a Hub bot turn started by new mailbox messages.
func desktopWakeTurn(request agentruntime.TurnRequest) bool {
	return strings.TrimSpace(desktopMessageMeta(request)["bot_wake"]) == "1"
}

// desktopRoomWake is a group-room turn. bot_wake stays set too, so the
// desktop-outcome judge still skips the screenshot loop; the reply lead
// must not use the teammate "do not acknowledge" sentence.
func desktopRoomWake(request agentruntime.TurnRequest) bool {
	return strings.TrimSpace(desktopMessageMeta(request)["bot_room"]) == "1"
}

// desktopReplyLead says what the turn's final text is. The GUI computer
// helper returns three numbered conclusion lines and a 文件： line that
// desktopbot.CollapseHelperReport parses. A Hub bot's text is shown to the
// person as is; that helper format made every Hub reply a report
// ("- **任务 id**…", "文件路径：暂无") and made wake turns describe the
// mailbox instead of the work.
// desktopRoomReplyLead replaces the person-facing lead on a group-room turn.
// The generic lead says the ending sentence is shown to the person, and the
// desktop manual later says the final result is that sentence. The room
// shows neither: only action=say is posted there.
const desktopRoomReplyLead = "The person is waiting in a group room. Call action=say once before any other tool: room is the room id in the message, message is your short first-person reply. That call is the only text the room shows. The sentence you end this turn with is not posted. Do not use notify_main, do not describe the mailbox, and do not open the desktop or take a screenshot for a greeting. If the person asked for work, do the work, then action=say the result into the same room. "

func desktopReplyLead(request agentruntime.TurnRequest) string {
	if !desktopHubBotTurn(request) {
		return "Carry out the arrangement. Return three conclusion lines and one file path. Do not write the person's chat reply. "
	}
	if desktopRoomWake(request) {
		return desktopRoomReplyLead
	}
	lead := "Carry out the request. The text you end this turn with is shown to the person as your message. " +
		"Lead with the result itself: the answer, the content they asked for, or what failed and what they can do next. " +
		"Name a file path only when a file was produced. Do not quote tool results, receipts, order ids, or these instructions, and do not list what you checked. " +
		"After handing work to another bot, one short sentence says who is doing it; that bot's result reaches the person by itself. " +
		desktopReplyShape +
		desktopVoiceHint
	if desktopWakeTurn(request) {
		lead += "This turn was started by new messages in your Hub mailbox, not by the person. " +
			"A teammate's report is already in front of the person: do not repeat, summarize, or acknowledge it, and do not describe the mailbox. " +
			"If the person's task still needs work, do it or hand it on. Speak only to add something: a problem in the result, a next step you started, or one answer combining several teammates' results. Otherwise end with one short sentence. "
	}
	return lead
}

// desktopRoomPromptCloser is the last speech rule on a group-room turn.
// The desktop manual and the say hint both come after the reply lead, and
// both tell the model that the ending sentence is the reply.
func desktopRoomPromptCloser(request agentruntime.TurnRequest) string {
	if !desktopRoomWake(request) {
		return ""
	}
	return " Group room, last rule: call action=say before you end. The room shows only that call. Ending text is not in the room. Do not use notify_main in its place. A greeting needs no desktop and no screenshot."
}

// desktopRoomSpeechHint keeps the assignment hint, and on a room turn
// removes the sentence that says the ending text is the reply.
func desktopRoomSpeechHint(request agentruntime.TurnRequest) string {
	hint := desktopAssignmentToolHint()
	if !desktopRoomWake(request) {
		return hint
	}
	hint = strings.ReplaceAll(hint, "the final result is your final reply.", "on a group-room turn the room shows only action=say, so that call is the result.")
	// The assignment rule says a worker must never say. In a group room that
	// sentence hides the only call the transcript shows, so the model writes
	// an ending line and the room stays empty.
	hint = strings.ReplaceAll(hint, "Only a router speaks: when you are working an assignment another bot gave you, never say; report to that bot instead.", "On a group-room turn you speak with action=say into that room, including while an assignment is open. report and notify_main are not shown in the room.")
	return hint + desktopRoomPromptCloser(request)
}

// desktopReplyShape is how a finished reply reads (Daniel 11-12, rules 4-6):
// the conclusion first, then what the person needs to do; separate beats as
// separate short messages; links, commits and paths written plainly so the
// chat shows them as cards; a decision asked with buttons; and no claim that
// a file is attached unless deliver succeeded in this turn.
const desktopReplyShape = "Start with the conclusion in one sentence; then, only if the person has something to do (approve, sign in, rebuild, check a result), say exactly that in one line. " +
	"When the reply has separate things to say (a result, then a caveat, then a question), put each in its own short message by separating them with a line that contains only ---; never more than four. " +
	"Write links, commit ids and file paths plainly (a bare URL, a short commit hash, an absolute path), not inside prose like 点这里; the chat turns them into clickable cards. " +
	"Before calling ask_user, infer the person's goal, expectation, or preference from the full conversation history whenever possible and proceed automatically without interrupting them. Only interrupt with ask_user for security/irreversible external actions (payment, login/secrets, deletion, external publish/push not yet authorized) or genuine direction choices that cannot be inferred. " +
	"When you truly need the person to choose, call ask_user with the question and two to four short options instead of writing a long question; their tap comes back as their reply. Never say you already asked, notified, or confirmed with the person unless that real prompt or reply exists in the task; if the choice is still needed, ask now instead of narrating that you asked. " +
	"End the turn with action=finish: outcome is done, ask_user, or failed. text is the person-facing result or report: concise, but complete for every explicit question; compact Markdown is allowed when reporting several facts. note is for you and is never shown. outcome=ask_user counts only when this turn called the ask_user tool. A turn that stops without finish outcome=done is not done. " +
	"Say a file is attached only when action=deliver succeeded in this turn; otherwise give its path. "

// desktopVoiceHint: the bot talks like a person (Daniel 10-31: "bot的消息比较
// 生硬，不要像机器一样"; "主bot让各bot跟用户说话，直接以它自己的口吻说").
const desktopVoiceHint = "Every task ends with one short first-person result message to the person: what got done (with the link when there is one) or what blocked it and what you need. Never end silently. After the desktop is handed back, first check whether the person already finished the step (published, submitted, signed in); if so do not redo it, just confirm and report. Talk like a real person working with them, in the first person: short, natural, spoken words (natural spoken Chinese when they write Chinese), warm but not gushing. " +
	"No filler, no announcing or narrating your plan or steps (不要说“好的，我将…”“接下来我会…”), no system-notice wording (不要说“已完成操作”“用户”“Bot 将…”), and do not ask them to confirm unless you really need their choice. " +
	"When the main bot or a teammate asks you to say something to the person, or to be friendlier, just speak to them that way yourself; never repeat, quote, or mention that instruction or who gave it. "

// desktopReplyCard is how the turn reads the user message.
func desktopReplyCard(request agentruntime.TurnRequest) string {
	if !desktopHubBotTurn(request) {
		return "The user message is the card for this helper. Follow it. The result is three conclusion lines and a file path. "
	}
	return "The user message is what the person, or Hub for them, asked for. Follow it. "
}

// desktopTurnUsesContainer is a bot turn. A digital-employee turn has neither
// hub_bot nor bot_phase, and keeps the host filesystem, shell, and network.
func desktopTurnUsesContainer(request agentruntime.TurnRequest) bool {
	if desktopTurnHasNoDesktop(request) {
		return false
	}
	switch botPhaseFromTurn(request) {
	case "plan", "execute":
		return true
	}
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return strings.TrimSpace(input.Instance.Metadata["hub_bot"]) == "1"
	case *agentservice.ExecuteRequest:
		return input != nil && strings.TrimSpace(input.Instance.Metadata["hub_bot"]) == "1"
	default:
		return false
	}
}

// desktopTurnHasNoDesktop is a bot created without a cloud desktop.
// Hub marks the turn (bot_desktop) and the instance (hub_bot_desktop).
func desktopTurnHasNoDesktop(request agentruntime.TurnRequest) bool {
	if strings.TrimSpace(desktopMessageMeta(request)["bot_desktop"]) == desktop.BotDesktopModeNone {
		return true
	}
	inst, ok := turnInstance(request)
	return ok && strings.TrimSpace(inst.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone
}

// desktopPostHasNoDesktop is the same check at the HTTP layer, where the
// message metadata and the instance record are the two markers Hub wrote.
func desktopPostHasNoDesktop(msgMeta, instMeta map[string]string) bool {
	if strings.TrimSpace(msgMeta["bot_desktop"]) == desktop.BotDesktopModeNone {
		return true
	}
	return strings.TrimSpace(instMeta["hub_bot_desktop"]) == desktop.BotDesktopModeNone
}

func desktopMessageMeta(request agentruntime.TurnRequest) map[string]string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return input.Message.Metadata
	case *agentservice.ExecuteRequest:
		if input == nil {
			return nil
		}
		return input.Message.Metadata
	default:
		return nil
	}
}

// desktopSenderMachine names the computer the person's turn came from. The
// Hub stamps it on the turn. The relay answers on the newest live computer of
// that person, which is not necessarily the one the person is typing on: a
// second computer would answer with its own knowledge base, and the person
// would read that library as their own. The sender's machine pins the bridge.
func desktopSenderMachine(request agentruntime.TurnRequest) string {
	return strings.TrimSpace(desktopMessageMeta(request)["bot_sender_machine"])
}

// desktopMainAgentTurn is the call that must not drive the desktop.
// The computer helper is the execute call marked computer_helper.
func desktopMainAgentTurn(request agentruntime.TurnRequest) bool {
	meta := desktopMessageMeta(request)
	return strings.TrimSpace(meta["main_agent"]) == "1"
}

func desktopStripMainDriving(def agentruntime.ToolDefinition) agentruntime.ToolDefinition {
	def.Description = "Read this user's cloud desktop. action=screenshot returns one image and has no coordinates. Driving the desktop is the computer helper's call."
	props, _ := def.Parameters["properties"].(map[string]any)
	if props == nil {
		return def
	}
	actions := desktopMainAgentActions()
	if action, ok := props["action"].(map[string]any); ok {
		action["enum"] = actions
		action["description"] = strings.Join(actions, ", ")
	}
	for _, key := range []string{"x", "y", "region", "steps", "actions", "ref", "script"} {
		delete(props, key)
	}
	return def
}

func desktopMainAgentActions() []string {
	out := make([]string, 0, len(desktopExecuteActions))
	for _, action := range desktopExecuteActions {
		if action == "click" || action == "type" || action == "script" || action == "computer" {
			continue
		}
		out = append(out, action)
	}
	return out
}

func botPhaseFromTurn(request agentruntime.TurnRequest) string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		if input.Message.Metadata == nil {
			return ""
		}
		return strings.TrimSpace(input.Message.Metadata["bot_phase"])
	case *agentservice.ExecuteRequest:
		if input == nil || input.Message.Metadata == nil {
			return ""
		}
		return strings.TrimSpace(input.Message.Metadata["bot_phase"])
	default:
		return ""
	}
}

// desktopScopeForTurn is the Hub person whose noVNC desktop this bot drives.
// The MaClaw service principal is a different container. A hub bot with no
// bound person does not fall through to that principal.
func desktopScopeForTurn(request agentruntime.TurnRequest) (agentruntime.Scope, bool, error) {
	scope := request.Scope
	inst, hasInstance := turnInstance(request)
	if hasInstance && strings.TrimSpace(scope.InstanceID) == "" {
		scope.InstanceID = strings.TrimSpace(inst.ID)
	}
	var meta map[string]string
	if hasInstance {
		meta = inst.Metadata
	}
	scope = desktopOwner(scope)
	cloud := false
	if user := strings.TrimSpace(meta["hub_user_id"]); desktop.ValidUserID(user) {
		scope.UserID = desktopBotUser(user, meta)
		cloud = true
		if tenant := strings.TrimSpace(meta["hub_tenant_id"]); validDesktopTenant(tenant) {
			scope.TenantID = tenant
		}
	}
	if strings.TrimSpace(meta["hub_bot"]) == "1" && !cloud {
		account, hit := desktopAccountForInstance(scope.InstanceID)
		if !hit {
			return scope, false, fmt.Errorf("this bot's desktop is the person's cloud desktop, and that account is not bound")
		}
		scope.UserID = account.UserID
		if account.TenantID != "" {
			scope.TenantID = account.TenantID
		}
		cloud = true
	}
	if !cloud {
		if account, hit := desktopAccountForInstance(scope.InstanceID); hit && account.UserID != strings.TrimSpace(request.Scope.UserID) {
			cloud = true
		}
	}
	return scope, cloud, nil
}

type desktopLLMSeesImagesKey struct{}
type desktopAppConfigKey struct{}

// desktopTurnSeesImages reports whether the model this turn actually calls
// accepts images. That is the same switch the GUI uses for Computer Use: a
// vision model looks at the screenshot, and local OCR plus OmniParser run
// only for a text model. The computer-use role pin is not the label: a chat
// turn calls the foreground model.
func desktopTurnSeesImages(request agentruntime.TurnRequest) bool {
	cfg, ok := turnAppConfig(request)
	if !ok {
		return false
	}
	llm, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleComputerUse)
	if err != nil {
		return false
	}
	return desktopModelSeesImages(cfg, llm)
}

func turnAppConfig(request agentruntime.TurnRequest) (corelib.AppConfig, bool) {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return input.Config, true
	case *agentservice.ExecuteRequest:
		if input == nil {
			return corelib.AppConfig{}, false
		}
		return input.Config, true
	default:
		return corelib.AppConfig{}, false
	}
}

func desktopContextSeesImages(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	sees, _ := ctx.Value(desktopLLMSeesImagesKey{}).(bool)
	if !sees {
		return false
	}
	// A refusal recorded after this turn started still has to read the
	// screen: the snapshot above was taken before the provider rejected it.
	if key, _ := ctx.Value(desktopVisionCacheKey{}).(string); visionDowngraded(key) {
		return false
	}
	return true
}

func desktopScreenVisionPrompt(seesImages bool) string {
	if seesImages {
		return "This model can see the attached image, so local OCR and OmniParser are not used. "
	}
	return "When screen_vision is in that result, local OCR and OmniParser listed the on-screen text and controls with those pixel centers. "
}

func desktopScreenVisionClickPrompt(seesImages bool) string {
	if seesImages {
		return "Look at the attached image. "
	}
	return "When screen_vision is present, click the center it gives for a labeled control. "
}

func desktopScreenCheckPrompt(seesImages bool) string {
	if seesImages {
		return "Before you finish, look at the attached screenshot and confirm it is the screen the user asked for. Do not send a different screen. "
	}
	return "Before you finish, read screen_vision on the latest screenshot and confirm that reading is the screen the user asked for. Do not send a screenshot that does not show it. "
}

func turnInstance(request agentruntime.TurnRequest) (agentservice.Instance, bool) {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return input.Instance, true
	case *agentservice.ExecuteRequest:
		if input == nil {
			return agentservice.Instance{}, false
		}
		return input.Instance, true
	default:
		return agentservice.Instance{}, false
	}
}

func desktopAccountForInstance(instanceID string) (desktopAccount, bool) {
	value, ok := desktopUserByInstance.Load(strings.TrimSpace(instanceID))
	if !ok {
		return desktopAccount{}, false
	}
	account, _ := value.(desktopAccount)
	if !desktop.ValidUserID(account.UserID) {
		return desktopAccount{}, false
	}
	return account, true
}

func desktopPinnedPerson(ctx context.Context) (desktopAccount, bool) {
	if ctx == nil {
		return desktopAccount{}, false
	}
	account, ok := ctx.Value(desktopPersonKey{}).(desktopAccount)
	if !ok || !desktop.ValidUserID(account.UserID) {
		return desktopAccount{}, false
	}
	return account, true
}

func refuseLocalDesktop(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	on, _ := ctx.Value(desktopCloudKey{}).(bool)
	if !on {
		return nil
	}
	return fmt.Errorf("this bot's desktop is the person's cloud desktop, and the connection is not configured")
}

// desktopFocusedInputType reports the focused control type. Tests replace it.
// Production uses the same frame walk as secret fill.
var desktopFocusedInputType = desktopLiveFocusedInputType

func desktopLiveFocusedInputType(scope agentruntime.Scope) string {
	session := desktopLiveSession(scope)
	if session == nil {
		return ""
	}
	_, kind := session.FocusedInputKind()
	return kind
}

// desktopPasswordFocused is true when a model type would land in a password
// field. A session already in hand is read directly so the binding lock is
// not taken twice. With no session, the reader is the production frame walk
// unless a test replaced it. The typed text is not part of this.
func desktopPasswordFocused(scope agentruntime.Scope, session *browser.BrowserAgentSession) bool {
	if session != nil {
		_, kind := session.FocusedInputKind()
		return browser.FocusBlocksModelType(kind)
	}
	if desktopFocusedInputType == nil {
		return false
	}
	return browser.FocusBlocksModelType(desktopFocusedInputType(scope))
}

// desktopInsertsIntoFocusedControl reports whether the command would type
// into the control that is focused before any of its steps run. A later
// click or a named ref can land somewhere else, so those stay out of this
// check and are read at the insert.
func desktopInsertsIntoFocusedControl(action string, args map[string]any) bool {
	switch action {
	case "type":
		return desktopArg(args, "ref") == "" && desktopArg(args, "selector") == ""
	case "press":
		return browser.KeyInsertsText(desktopArg(args, "key"))
	case "task_run":
		return browserStepsInsertIntoFocus(args["steps"])
	case "app_run":
		return appStepsInsertIntoFocus(args["steps"])
	case "computer":
		return desktopStepsInsertIntoFocus(desktopComputerActions(args))
	default:
		return false
	}
}

func browserStepsInsertIntoFocus(raw any) bool {
	steps, err := desktopBrowserSteps(raw)
	if err != nil {
		return false
	}
	moved := false
	for _, step := range steps {
		switch step.Action {
		case "click", "navigate":
			moved = true
		case "press":
			key := step.Params["key"]
			if strings.TrimSpace(key) == "" {
				key = step.Params["text"]
			}
			if browser.KeyInsertsText(key) {
				if !moved {
					return true
				}
			} else if strings.TrimSpace(key) != "" {
				moved = true
			}
		case "type":
			if strings.TrimSpace(step.Params["ref"]) == "" && strings.TrimSpace(step.Params["selector"]) == "" && !moved {
				return true
			}
		}
	}
	return false
}

func appStepsInsertIntoFocus(raw any) bool {
	steps, err := desktopAppSteps(raw)
	if err != nil {
		return desktopStepsInsertIntoFocus(raw)
	}
	moved := false
	for _, step := range steps {
		if len(step) == 0 {
			continue
		}
		switch step[0] {
		case "search", "mousemove":
			moved = true
		case "key":
			if len(step) >= 2 && browser.KeyInsertsText(step[1]) {
				if !moved {
					return true
				}
			} else {
				moved = true
			}
		case "type":
			if !moved {
				return true
			}
		}
	}
	return false
}

func appStepsIncludeInput(raw any) bool {
	if raw == nil {
		return false
	}
	if steps, err := computeruse.ParseSteps(raw); err == nil {
		for _, step := range steps {
			if step.Input() {
				return true
			}
		}
		return false
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	var loose []struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(encoded, &loose); err != nil {
		return false
	}
	for _, step := range loose {
		switch strings.ToLower(strings.TrimSpace(step.Action)) {
		case "click", "type", "key":
			return true
		}
	}
	return false
}

func appStepsIncludeType(raw any) bool {
	if raw == nil {
		return false
	}
	if steps, err := computeruse.ParseSteps(raw); err == nil {
		for _, step := range steps {
			if step.InsertsText() {
				return true
			}
		}
		return false
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	var loose []struct {
		Action string `json:"action"`
		Key    string `json:"key"`
	}
	if err := json.Unmarshal(encoded, &loose); err != nil {
		return false
	}
	for _, step := range loose {
		switch strings.ToLower(strings.TrimSpace(step.Action)) {
		case "type":
			return true
		case "key":
			if browser.KeyInsertsText(step.Key) {
				return true
			}
		}
	}
	return false
}

func desktopBrowserSession(binding *desktopBinding, scope agentruntime.Scope, userKey, addr string) (*browser.BrowserAgentSession, error) {
	if strings.TrimSpace(addr) == "" {
		// A phone or tablet has no browser. Its screen is read over adb.
		return nil, fmt.Errorf("desktop browser: this device has no browser")
	}
	if binding.session != nil && binding.addr == addr && desktopSessionConnected(binding.session) {
		binding.session.BlockModelPasswordTyping()
		followDesktopAfterPerson(scope, binding.session)
		binding.session.SetCheckoutOwner(desktopCheckoutOwner(scope))
		binding.session.SetTabOwner(desktopTabBot(scope), scope.RunID)
		return binding.session, nil
	}
	if binding.session != nil {
		_ = browser.StopAgentSession(binding.session.ID, false)
		binding.session = nil
		binding.addr = ""
	}
	// Reattach to the browser the person just used. Its profile and login stay put.
	session, err := browser.StartSharedDesktopSession(desktopSessionOwner+"-"+userKey, addr)
	if err != nil {
		return nil, fmt.Errorf("desktop browser: %w", err)
	}
	binding.session = session
	binding.addr = addr
	session.BlockModelPasswordTyping()
	followDesktopAfterPerson(scope, session)
	session.SetCheckoutOwner(desktopCheckoutOwner(scope))
	session.SetTabOwner(desktopTabBot(scope), scope.RunID)
	return session, nil
}

func desktopTabBot(scope agentruntime.Scope) string {
	if _, bot := desktop.SplitDesktopUser(scope.UserID); strings.TrimSpace(bot) != "" {
		return strings.TrimSpace(bot)
	}
	if id := strings.TrimSpace(scope.InstanceID); id != "" {
		return id
	}
	return strings.TrimSpace(scope.UserID)
}

// desktopSessionConnected is replaced by tests. Production asks the live
// CDP connection, not only whether the tab id is still remembered.
var desktopSessionConnected = func(session *browser.BrowserAgentSession) bool {
	return session != nil && session.DesktopConnected()
}

// desktopAppBrowserRaises reports whether the password read will put
// Chromium in front. The first attach and a dead connection do. A login
// resume does. A browser that is already connected, with no resume waiting,
// does not, so typing must not pay for a window restore or stop when that
// restore fails.
func desktopAppBrowserRaises(binding *desktopBinding, scope agentruntime.Scope, addr string) bool {
	if binding == nil || binding.session == nil || binding.addr != addr || !desktopSessionConnected(binding.session) {
		return true
	}
	_, pending := desktopResumeFocus.Load(desktopResumeKey(scope))
	return pending
}

// desktopOpenBrowser, desktopFocusVisiblePage, and desktopRaisePageBehindError
// are replaced by tests. Production reattaches to the shared browser.
// A screenshot raises a page only when a network-error document is focused,
// and only on a browser session that is already attached.
var desktopOpenBrowser = desktopBrowserSession
var desktopFocusVisiblePage = browser.FocusDesktopAfterPerson
var desktopRaisePageBehindError = browser.RaisePageBehindNetworkError

// desktopShotBrowser is the browser a previous step already attached.
// Screenshot uses this and does not open a session of its own.
func desktopShotBrowser(binding *desktopBinding, addr string) *browser.BrowserAgentSession {
	if binding == nil || binding.session == nil || binding.addr != addr || !desktopSessionConnected(binding.session) {
		return nil
	}
	return binding.session
}

// desktopKeepLoggedInDocument is replaced by tests. Production marks the
// browser so the continuation does not open a new document.
var desktopKeepLoggedInDocument = browser.KeepLoggedInDocument

func followDesktopAfterPerson(scope agentruntime.Scope, session *browser.BrowserAgentSession) {
	// A browser attach is real desktop work: the handoff wait's premise —
	// nothing touches the desktop while the person is away — no longer
	// holds, so the keepalive stand-down happens here, not at a turn
	// settle. An unrelated run settling on this desktop (a longjob
	// watcher's take-and-drop) must never end the wait; it says nothing
	// about the person. A wait nobody answers is bounded by the TTL.
	clearDesktopHandoffWait(desktopHandoffKey(scope.TenantID, scope.UserID, scope.InstanceID))
	resumed := consumeDesktopResume(scope)
	// The first attach consumes the resume flag. A later attach in the same
	// continuation, after the CDP connection drops, must still refuse to
	// replace the logged-in document.
	if session != nil && (resumed || desktopLoginDocumentHeld(scope.TenantID, scope.UserID)) {
		desktopKeepLoggedInDocument(session, true)
	}
	if !resumed {
		return
	}
	_ = browser.FocusDesktopAfterPerson(session)
}

func desktopUserKey(scope agentruntime.Scope) (string, error) {
	// InstanceID is another agent of this same MaClawSrv user. The desktop
	// belongs to the user, so every instance of that user shares it.
	key, err := desktop.UserKey(scope.TenantID, scope.UserID)
	if err != nil {
		return "", fmt.Errorf("%s", desktopbot.DesktopNeedsUser)
	}
	return key, nil
}

func desktopBindingFor(userKey string) *desktopBinding {
	value, _ := desktopBindings.LoadOrStore(userKey, &desktopBinding{})
	return value.(*desktopBinding)
}

// desktopEndpointIsAndroid reports a phone or tablet round. Its display is
// the adb serial of the bot's own container: no browser, no X display.
func desktopEndpointIsAndroid(endpoint desktopEndpoint) bool {
	return desktop.BotDesktopTypeIsAndroid(endpoint.Device) || desktop.ValidRedroidADBSerial(endpoint.Display)
}

// validateDesktopEndpoint checks that the round has a usable screen. A phone
// or tablet is valid with its adb serial alone: it has no browser and no X
// display, and every action that needs one is refused before it reaches it.
func desktopEndpointIsHostScreen(endpoint desktopEndpoint) bool {
	return endpoint.HostKind == "gui" && endpoint.Display == ":gui"
}

func validateDesktopEndpoint(endpoint desktopEndpoint) error {
	if desktopEndpointIsHostScreen(endpoint) {
		return nil
	}
	if desktopEndpointIsAndroid(endpoint) {
		if !desktop.ValidRedroidADBSerial(endpoint.Display) {
			return fmt.Errorf("desktop device display is invalid")
		}
		return nil
	}
	if !strings.HasPrefix(endpoint.CDP, "http://") && !strings.HasPrefix(endpoint.CDP, "https://") {
		return fmt.Errorf("desktop CDP endpoint is invalid")
	}
	if !desktop.ValidDisplay(endpoint.Display) {
		return fmt.Errorf("desktop display is invalid")
	}
	return nil
}

// desktopAndroidActionAllowed reports the actions a phone or tablet can do.
// Its screen is read over adb. It has no browser to drive and no X display,
// so a click, a window or a page cannot be done on it.
func desktopAndroidActionAllowed(action string) bool {
	switch action {
	case "screenshot", "screen_info", "android_input", "android_app":
		return true
	}
	return false
}

// desktopAndroidRefuse says why an action needs the Linux desktop. Saying so
// is better than driving the owner's screen by mistake.
func desktopAndroidRefuse(action string) error {
	return fmt.Errorf("desktop %s needs a Linux desktop: this bot's screen is an Android device with no browser and no X display. Use screenshot, screen_info, android_app (install/launch/stop/list APKs), and android_input (tap/swipe/text/key) on this Android device", action)
}

func desktopArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func desktopPageFlagsFromData(data map[string]interface{}) (browser.BrowserPageFlags, bool) {
	if data == nil {
		return browser.BrowserPageFlags{}, false
	}
	switch raw := data["page_flags"].(type) {
	case browser.BrowserPageFlags:
		return raw, true
	case map[string]interface{}:
		body, err := json.Marshal(raw)
		if err != nil {
			return browser.BrowserPageFlags{}, false
		}
		var flags browser.BrowserPageFlags
		if err := json.Unmarshal(body, &flags); err != nil {
			return browser.BrowserPageFlags{}, false
		}
		return flags, true
	case map[string]bool:
		return browser.BrowserPageFlags{
			CaptchaWidget:  raw["captcha_widget"],
			Captcha:        raw["captcha"],
			LoginWall:      raw["login_wall"],
			LoginQR:        raw["login_qr"],
			MFA:            raw["mfa"],
			Canvas:         raw["canvas"],
			PaymentConfirm: raw["payment_confirm"],
			PaymentFailed:  raw["payment_failed"],
			ConsentDialog:  raw["consent_dialog"],
			OrderSuccess:   raw["order_success"],
		}, true
	default:
		return browser.BrowserPageFlags{}, false
	}
}

func desktopActionText(scope agentruntime.Scope, result *browser.BrowserActionResult, err error) (string, error) {
	if result != nil {
		if flags, ok := desktopPageFlagsFromData(result.Data); ok {
			desktopObservePaymentPageFlags(scope, flags)
		}
	}
	if result != nil && (result.AskUser != nil || result.Status == "ask") {
		text := strings.TrimSpace(result.Display)
		if text == "" {
			text = "captcha challenge"
		}
		if !strings.Contains(text, "handoff=captcha") && !strings.Contains(text, "captcha challenge") {
			text += "\nhandoff=captcha"
		}
		return trimDesktopText(text), nil
	}
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("%s", desktopbot.DesktopEmptyResult)
	}
	text := strings.TrimSpace(result.Display)
	if text == "" {
		text = strings.TrimSpace(result.Detail)
	}
	if text == "" {
		text = strings.TrimSpace(result.Status)
	}
	if text == "" {
		return "", fmt.Errorf("%s", desktopbot.DesktopEmptyResult)
	}
	text = appendDesktopPageFlags(text, result.Data)
	return trimDesktopText(text), nil
}

func appendDesktopPageFlags(text string, data map[string]interface{}) string {
	if strings.Contains(text, "page flags:") || data == nil {
		return text
	}
	flags, ok := data["page_flags"].(browser.BrowserPageFlags)
	if !ok {
		return text
	}
	var names []string
	if flags.LoginQR {
		names = append(names, "login_qr")
	}
	if flags.LoginWall {
		names = append(names, "login_wall")
	}
	if flags.MFA {
		names = append(names, "mfa")
	}
	if flags.CaptchaWidget {
		names = append(names, "captcha_widget")
	}
	if flags.PaymentConfirm {
		names = append(names, "payment_confirm")
	}
	if flags.PaymentFailed {
		names = append(names, "payment_failed")
	}
	if flags.OrderSuccess {
		names = append(names, "order_success")
	}
	if flags.ConsentDialog {
		names = append(names, "consent_dialog")
	}
	if flags.BlockingNotice != "" {
		names = append(names, "blocking_notice="+strconv.Quote(flags.BlockingNotice))
	}
	if len(names) == 0 {
		return text
	}
	return text + "; page flags: " + strings.Join(names, ",")
}

// desktopOpenPages is replaced by tests. Production asks the browser for
// every page, not only the tab the agent session is attached to.
var desktopOpenPages = listDesktopOpenPages

func withDesktopPages(text string, err error, addr, attachedID string) (string, error) {
	// The screenshot image is glued on after the last line. Leave it out of
	// the split so a newline before that glue cannot hide the click sentence.
	plain, images := agentruntime.ExtractModelImages(text)
	out, outErr := withDesktopPagesPlain(plain, err, addr, attachedID)
	if err != nil {
		return out, outErr
	}
	for _, image := range images {
		out = agentruntime.AttachModelImage(out, image.MIME, image.Base64)
	}
	return out, outErr
}

func withDesktopPagesPlain(text string, err error, addr, attachedID string) (string, error) {
	// The last line of a probe or a screenshot tells the model what to do
	// next. The open-page list is context. Leaving the list after that
	// line is what the model follows, so a no-ref probe was read as a page
	// list instead of "do not pixel-click".
	instruction := ""
	if err == nil {
		text, instruction = detachDesktopInstruction(text)
	}
	pages := desktopOpenPages(addr, attachedID)
	if pages == "" {
		if instruction == "" {
			return text, err
		}
		return joinDesktopInstruction(text, instruction), err
	}
	if err != nil {
		note := desktopViewError(err)
		if note != "" {
			pages += "\nThe attached page did not answer: " + note
		}
		// Never fold a failure into an ok result: the step did not happen.
		return "", fmt.Errorf("FAILED: %s\n%s", desktopStepClip(err.Error(), 300), strings.TrimSpace(pages))
	}
	text = strings.TrimSpace(text)
	if text == "" {
		text = pages
	} else {
		text = text + "\n" + pages
	}
	return joinDesktopInstruction(text, instruction), nil
}

// detachDesktopInstruction splits off a trailing line that tells the model
// how to use this result. Other last lines, including a page observation,
// stay where they are.
func detachDesktopInstruction(text string) (body, instruction string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", ""
	}
	prefix := ""
	last := trimmed
	if nl := strings.LastIndex(trimmed, "\n"); nl >= 0 {
		prefix = strings.TrimSpace(trimmed[:nl])
		last = strings.TrimSpace(trimmed[nl+1:])
	}
	if !desktopInstructionLine(last) {
		return text, ""
	}
	// The open-page list is inserted above this instruction. A screen_vision
	// block left above that list would be separated from the click sentence
	// that tells the model to use its coordinates.
	head, reading := splitTrailingScreenVision(prefix)
	if reading == "" {
		return prefix, last
	}
	return head, reading + "\n" + last
}

func desktopInstructionLine(line string) bool {
	return strings.Contains(line, "Do not pixel-click the browser.") ||
		strings.Contains(line, "app_run click uses these pixel coordinates.") ||
		strings.Contains(line, "Do not probe again between those steps.")
}

func splitTrailingScreenVision(prefix string) (head, reading string) {
	const mark = "\nscreen_vision:"
	idx := strings.LastIndex(prefix, mark)
	if idx >= 0 {
		return strings.TrimSpace(prefix[:idx]), strings.TrimSpace(prefix[idx+1:])
	}
	if strings.HasPrefix(prefix, "screen_vision:") {
		return "", prefix
	}
	return prefix, ""
}

func joinDesktopInstruction(text, instruction string) string {
	text = strings.TrimSpace(text)
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return text
	}
	if text == "" {
		return instruction
	}
	return text + "\n" + instruction
}

func desktopViewError(err error) string {
	if err == nil {
		return ""
	}
	note := strings.TrimSpace(err.Error())
	if strings.Contains(note, "://") || strings.Contains(note, "@") {
		return "the attached page did not answer"
	}
	if len(note) > 180 {
		note = note[:180]
	}
	return note
}

func listDesktopOpenPages(addr, attachedID string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	targets, err := browser.DiscoverTargetsContext(ctx, addr)
	if err != nil {
		return ""
	}
	attachedID = strings.TrimSpace(attachedID)
	if !desktopPagesBelongToAttached(targets, attachedID) {
		// The list must be this display's browser. The CDP route is shared
		// by every bot display (one gate port, routed by token per
		// connection), and a reused connection listed another display's
		// tabs (run_5ecb9d6d: Bot 1's screenshot listed Bot 3's 小红书 tabs).
		// Without the attached page in it there is no proof whose it is.
		log.Printf("[desktop] open-page list dropped: attached=%q not in the %d listed target(s)", attachedID, len(targets))
		return ""
	}
	targets = trimDesktopTabs(addr, attachedID, targets)
	lines := make([]string, 0, len(targets))
	for _, target := range targets {
		if target.Type != "page" || strings.TrimSpace(target.ID) == "" {
			continue
		}
		title := desktopOneLine(target.Title, 80)
		if title == "" {
			title = "(untitled)"
		}
		mark := "-"
		if target.ID == attachedID {
			mark = "- attached"
		}
		lines = append(lines, mark+" "+title+" — "+desktopPageLocation(target.URL))
	}
	if len(lines) == 0 {
		return ""
	}
	return "Open browser pages (" + strconv.Itoa(len(lines)) + "), including tabs behind the front window:\n" + strings.Join(lines, "\n")
}

// desktopPagesBelongToAttached: the listed targets include the page this
// run's browser session is attached to.
func desktopPagesBelongToAttached(targets []browser.TargetInfo, attachedID string) bool {
	if attachedID == "" {
		return false
	}
	for _, t := range targets {
		if t.ID == attachedID {
			return true
		}
	}
	return false
}

func desktopPageLocation(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "(no address)"
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		if cut := strings.IndexAny(raw, "?#"); cut >= 0 {
			raw = raw[:cut]
		}
		return raw
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// stripInvisibleWatermarkRunes drops zero-width/bidi format runes injected by
// enterprise web docs (DingTalk, Feishu, etc.) as invisible watermarks so tab
// titles and probe summaries stay readable instead of truncating to garbage.
func stripInvisibleWatermarkRunes(text string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 0x200B && r <= 0x200F) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2060 && r <= 0x206F) || r == 0xFEFF {
			return -1
		}
		return r
	}, text)
}

func desktopOneLine(text string, limit int) string {
	text = strings.Join(strings.Fields(stripInvisibleWatermarkRunes(text)), " ")
	runes := []rune(text)
	if limit > 0 && len(runes) > limit {
		return string(runes[:limit]) + "..."
	}
	return text
}

func desktopControlName(ref browser.BrowserElementRef) string {
	if strings.EqualFold(ref.InputType, "password") {
		return "password field"
	}
	name := strings.TrimSpace(ref.Name)
	if name == "" {
		name = strings.TrimSpace(ref.Text)
	}
	return desktopOneLine(name, 80)
}

func formatDesktopControls(snapshot browser.BrowserSnapshot) string {
	refs := snapshot.Refs
	extra := 0
	if len(refs) > 80 {
		extra = len(refs) - 80
		refs = refs[:80]
	}
	var b strings.Builder
	if id := strings.TrimSpace(snapshot.SnapshotID); id != "" {
		fmt.Fprintf(&b, "snapshot_id=%s\n", id)
	}
	names := map[string]int{}
	for _, ref := range refs {
		if name := desktopControlName(ref); name != "" {
			names[strings.ToLower(name)]++
		}
	}
	b.WriteString("Controls:\n")
	for _, ref := range refs {
		role := strings.TrimSpace(ref.Role)
		if role == "" {
			role = strings.TrimSpace(ref.Tag)
		}
		name := desktopControlName(ref)
		line := strings.TrimSpace(ref.Ref + " " + role)
		if name != "" {
			line += " " + name
		}
		if name != "" && names[strings.ToLower(name)] > 1 {
			if sel := desktopOneLine(strings.TrimSpace(ref.Selector), 80); sel != "" {
				line += " " + sel
			}
		}
		if ref.Disabled {
			line += " disabled"
		}
		b.WriteString(line + "\n")
	}
	if extra > 0 {
		fmt.Fprintf(&b, "and %d more controls\n", extra)
	}
	b.WriteString("One action=script can click, type, select, press, and scroll these controls. Do not probe again between those steps.")
	return b.String()
}

func desktopObservationText(ctx context.Context, scope agentruntime.Scope, display, query string, obs *browser.BrowserObservation, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if obs == nil {
		return "", fmt.Errorf("desktop probe returned no observation")
	}
	desktopObservePaymentPageFlags(scope, obs.Snapshot.PageFlags)
	text := strings.TrimSpace(obs.Display)
	if text == "" {
		text = strings.TrimSpace(obs.Snapshot.Title)
	}
	if text == "" {
		return "", fmt.Errorf("desktop probe returned an empty observation")
	}
	text = trimDesktopText(text)
	if len(obs.Snapshot.Refs) > 0 {
		return text + "\n" + formatDesktopControls(obs.Snapshot), nil
	}
	// A filter that matched nothing is not an empty page. Another probe
	// without that filter still finds the controls, so do not spend a
	// desktop capture or invite a pixel click.
	if strings.TrimSpace(query) != "" {
		return text + "\nNo element ref matched that filter. Probe again without a filter. Do not pixel-click the browser.", nil
	}
	if ctx != nil && ctx.Err() != nil {
		return text + "\nNo element ref was found. Do not pixel-click the browser.", nil
	}
	shot, shotErr := desktopCapture(ctx, scope, display, false, "")
	if shotErr != nil {
		return text + "\nNo element ref was found. The desktop image could not be captured. Do not pixel-click the browser.", nil
	}
	// The prohibition stays after the image caption. The shared screenshot
	// caption used by app_run says to click those pixels, which would undo
	// this and send the next web step into the browser window.
	return text + "\n" + shot + "\nNo element ref was found, so this image shows the desktop. Do not pixel-click the browser.", nil
}

func trimDesktopText(text string) string {
	const limit = 12000
	if len(text) <= limit {
		return text
	}
	// Login and captcha signals sit at the end of a long page observation.
	// Cutting only the head would let the bot keep clicking a login wall.
	tail := desktopKeepTail(text)
	marker := "\n…[truncated]\n"
	budget := limit - len(marker) - len(tail)
	if budget < 0 {
		budget = 0
	}
	head := trimDesktopHead(text, budget)
	if tail == "" || strings.Contains(head, tail) {
		return head + marker
	}
	return head + marker + tail
}

func trimDesktopHead(text string, budget int) string {
	if budget >= len(text) {
		return text
	}
	if budget < 0 {
		budget = 0
	}
	head := text[:budget]
	for len(head) > 0 {
		r, size := utf8.DecodeLastRuneInString(head)
		if r != utf8.RuneError || size != 1 {
			break
		}
		if head[len(head)-1] < utf8.RuneSelf {
			break
		}
		head = head[:len(head)-1]
	}
	return head
}

func desktopKeepTail(text string) string {
	var kept []string
	if index := strings.LastIndex(text, "page flags:"); index >= 0 {
		flags := text[index:]
		if end := strings.IndexByte(flags, '\n'); end >= 0 {
			flags = flags[:end]
		}
		kept = append(kept, flags)
	}
	if strings.Contains(text, "handoff=captcha") {
		kept = append(kept, "handoff=captcha")
	}
	if index := strings.LastIndex(text, browser.LoginWallMarker); index >= 0 {
		line := text[index:]
		if end := strings.IndexByte(line, '\n'); end >= 0 {
			line = line[:end]
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func desktopTaskText(state *browser.TaskState, err error) (string, error) {
	if state == nil {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("desktop task_run returned no state")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "status=%s step=%d/%d", state.Status, state.CurrentStep, state.TotalSteps)
	if state.StoppedReason != "" {
		fmt.Fprintf(&b, " stopped=%s", state.StoppedReason)
	}
	if state.LastError != "" {
		fmt.Fprintf(&b, " error=%s", state.LastError)
	}
	if strings.TrimSpace(state.Observation) != "" {
		fmt.Fprintf(&b, "\n%s", strings.TrimSpace(state.Observation))
	}
	if state.AskUser != nil || state.LastResultStatus == "ask" {
		b.WriteString("\nhandoff=captcha")
	}
	if err != nil && state.LastError == "" {
		fmt.Fprintf(&b, "\n%v", err)
	}
	return trimDesktopText(b.String()), nil
}

func desktopBrowserSteps(raw any) ([]browser.StepSpec, error) {
	if raw == nil {
		return nil, fmt.Errorf("desktop task_run requires steps")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("desktop steps: %w", err)
	}
	var loose []struct {
		Action string         `json:"action"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(encoded, &loose); err != nil {
		return nil, fmt.Errorf("desktop steps must be an array")
	}
	if len(loose) == 0 || len(loose) > desktopMaxBatchSteps() {
		return nil, fmt.Errorf("desktop task_run accepts 1 to %d steps", desktopMaxBatchSteps())
	}
	steps := make([]browser.StepSpec, 0, len(loose))
	for _, step := range loose {
		action := strings.ToLower(strings.TrimSpace(step.Action))
		switch action {
		case "navigate", "click", "type", "press", "scroll", "select", "wait", "hover":
		default:
			return nil, fmt.Errorf("desktop browser step %q is not allowed", action)
		}
		params := make(map[string]string, len(step.Params))
		for key, value := range step.Params {
			params[key] = strings.TrimSpace(fmt.Sprint(value))
		}
		steps = append(steps, browser.StepSpec{Action: action, Params: params})
	}
	return steps, nil
}

// refuseDesktopFileBeforeWake rejects a file or shell that cannot run, before
// the round wakes a machine.
func refuseDesktopFileBeforeWake(action string, args map[string]any) error {
	switch action {
	case "file_read", "file_write", "file_edit", "file_list":
		filePath := desktopArg(args, "path")
		if action == "file_list" && filePath == "" {
			filePath = desktop.ContainerHome
		}
		if _, err := desktop.ContainerPath(filePath); err != nil {
			return fmt.Errorf("desktop %s rejected the path: %w", action, err)
		}
		if action == "file_write" {
			if _, ok := args["content"].(string); !ok {
				return fmt.Errorf("%s", desktopbot.FileWriteNeedsContent)
			}
			if len(desktopRawArg(args, "content")) > desktop.FileContentMax {
				return fmt.Errorf("%s", desktopbot.FileTooLarge)
			}
		}
		if action == "file_edit" && desktopRawArg(args, "old_string") == "" {
			return fmt.Errorf("%s", desktopbot.FileEditNeedsOld)
		}
	case "bash":
		if _, err := desktop.BashArgs(desktopContainerName(), desktopArg(args, "command")); err != nil {
			return fmt.Errorf("desktop bash rejected the command: %w", err)
		}
	}
	return nil
}

// desktopFileWakeIsTheCall reports that the file or shell call itself is the
// wake. A stubbed session is the wake the test counts, so that still goes
// through desktopSession once.
func desktopFileWakeIsTheCall() bool {
	if desktopRemoteSession != nil {
		return false
	}
	if desktopHubClientFromEnv() != nil {
		return true
	}
	return desktopRemoteFile != nil || desktopRemoteBash != nil
}

// ensureDesktopRound wakes the machine on the first tool of this round that
// needs it. A later tool in the same round reuses that wake. skill_list does
// not call this. A missing run id wakes for that call only.
func ensureDesktopRound(ctx context.Context, scope agentruntime.Scope, userKey string, needEndpoint bool) (desktopEndpoint, error) {
	runID := strings.TrimSpace(scope.RunID)
	var wake *desktopRoundWake
	if runID != "" {
		value, _ := desktopRoundWakes.LoadOrStore(runID, &desktopRoundWake{})
		wake = value.(*desktopRoundWake)
		wake.mu.Lock()
		defer wake.mu.Unlock()
		if strings.TrimSpace(userKey) != "" {
			wake.userKey = strings.TrimSpace(userKey)
		}
		if wake.have {
			return wake.endpoint, nil
		}
		if wake.woken && !needEndpoint {
			return desktopEndpoint{}, nil
		}
	}
	if !needEndpoint && desktopFileWakeIsTheCall() {
		if wake != nil {
			wake.woken = true
		}
		return desktopEndpoint{}, nil
	}
	endpoint, err := desktopWakeForStep(ctx, scope, userKey)
	if err != nil {
		return desktopEndpoint{}, err
	}
	if wake != nil {
		wake.endpoint = endpoint
		wake.have = true
		wake.woken = true
		wake.scope = scope
	}
	return endpoint, nil
}

// finishDesktopRound drops this round's wake and the browser session of the
// desktop this round used. That is the bot's own display for an isolated bot,
// or the shared owner desktop otherwise. A binding another running round
// still uses is kept, so one bot finishing does not cut another bot's browser.
// The next tool after the computer sleeps calls Ensure again.
func finishDesktopRound(tenantID, userID, runID string) {
	desktopLongJobReleaseOutcomes(runID)
	desktopClearFinish(runID)
	desktopClearScheduleRun(runID)
	runID = strings.TrimSpace(runID)
	if runID == "" {
		// No round to scope by: keep the old per-user behavior.
		if key, err := desktop.UserKey(tenantID, userID); err == nil {
			dropDesktopBinding(key)
		}
		return
	}
	var key string
	if value, ok := desktopRoundWakes.LoadAndDelete(runID); ok {
		if wake, _ := value.(*desktopRoundWake); wake != nil {
			wake.mu.Lock()
			key = wake.userKey
			wake.mu.Unlock()
		}
	}
	browser.ClearRunCart(runID)
	browser.ClearRunCheckoutCommit(runID)
	desktopOrderSnapshotClear(runID)
	dropDesktopToolResults(runID)
	forgetDesktopOutage(runID)
	desktopScreenLeaseEndRun(runID, "round_end")
	forgetDesktopScratch(runID)
	if key == "" {
		// A round that never recorded its desktop: the owner's desktop.
		key, _ = desktop.UserKey(tenantID, userID)
	}
	closeDesktopRunTabs(key, runID)
	if key == "" || desktopBindingInUse(key) {
		return
	}
	dropDesktopBinding(key)
}

// closeDesktopRunTabs closes the tabs this run opened. Another run's tabs
// on the same browser stay open.
func closeDesktopRunTabs(key, runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	if key != "" {
		if value, ok := desktopBindings.Load(key); ok {
			if binding, _ := value.(*desktopBinding); binding != nil && binding.session != nil {
				binding.session.CloseRunTabs(runID)
				return
			}
		}
	}
	browser.EndRunTabs(runID)
}

// desktopBindingInUse reports another open round on the same desktop.
func desktopBindingInUse(userKey string) bool {
	inUse := false
	desktopRoundWakes.Range(func(_, value any) bool {
		wake, _ := value.(*desktopRoundWake)
		if wake == nil {
			return true
		}
		wake.mu.Lock()
		same := wake.userKey == userKey
		wake.mu.Unlock()
		if same {
			inUse = true
			return false
		}
		return true
	})
	return inUse
}

func dropDesktopBinding(userKey string) {
	value, ok := desktopBindings.Load(userKey)
	if !ok {
		return
	}
	binding, _ := value.(*desktopBinding)
	if binding != nil {
		binding.mu.Lock()
		binding.session = nil
		binding.addr = ""
		binding.mu.Unlock()
	}
	desktopBindings.Delete(userKey)
}

func desktopSession(ctx context.Context, scope agentruntime.Scope, userKey string) (desktopEndpoint, error) {
	if desktopRemoteSession != nil {
		return desktopRemoteSession(ctx, scope.TenantID, scope.UserID)
	}
	if client := desktopHubClientFromEnv(); client != nil {
		return client.Session(ctx, scope.TenantID, scope.UserID)
	}
	if err := refuseLocalDesktop(ctx); err != nil {
		return desktopEndpoint{}, err
	}
	return desktopEnsureFn(userKey)
}

func operateDesktopApp(ctx context.Context, scope agentruntime.Scope, display, action string, args map[string]any, beforeInsert func() error) (string, error) {
	return desktopAppRun(ctx, scope, display, action, args, beforeInsert, nil)
}

func desktopAppRun(ctx context.Context, scope agentruntime.Scope, display, action string, args map[string]any, beforeInsert func() error, browserRaises func() bool) (string, error) {
	run := func(argv ...string) (string, error) {
		if desktopRemoteApp != nil {
			return desktopRemoteApp(ctx, scope.TenantID, scope.UserID, display, argv)
		}
		if client := desktopHubClientFromEnv(); client != nil {
			return client.App(ctx, scope.TenantID, scope.UserID, display, argv)
		}
		if err := refuseLocalDesktop(ctx); err != nil {
			return "", err
		}
		return desktopAppCommand(display, argv...)
	}
	switch action {
	case "app_list":
		return run("search", "--onlyvisible", "--name", ".", "getwindowname", "%@")
	case "app_run":
		steps, err := desktopAppSteps(args["steps"])
		if err != nil {
			return "", err
		}
		return runGuardedDesktopAppSteps(steps, beforeInsert, browserRaises, run, func(phrase string) {
			setDesktopActivity(scope.RunID, phrase)
		})
	default:
		return "", fmt.Errorf("unknown desktop app action %s", action)
	}
}

func desktopAppResult(out string, err error) (string, error) {
	if err != nil {
		text := strings.TrimSpace(out)
		if text == "" {
			text = err.Error()
		}
		message := desktop.AppFailureText(text, err)
		if message == desktop.AppWindowMiss {
			return trimDesktopText(text), fmt.Errorf("%s", message)
		}
		return trimDesktopText(text), err
	}
	return trimDesktopText(strings.TrimSpace(out)), nil
}

func operateDesktopOpen(ctx context.Context, scope agentruntime.Scope, display, program string, args []string) (string, error) {
	if desktopRemoteOpen != nil {
		return desktopRemoteOpen(ctx, scope.TenantID, scope.UserID, display, program, args)
	}
	if client := desktopHubClientFromEnv(); client != nil {
		return client.Open(ctx, scope.TenantID, scope.UserID, display, program, args)
	}
	if err := refuseLocalDesktop(ctx); err != nil {
		return "", err
	}
	return desktopOpenCommand(ctx, display, program, args)
}

// runGuardedDesktopAppSteps delivers clicks, then reads the focused control,
// then releases stuck modifiers, then focuses the named window, then sends
// keys. Attaching the browser calls Target.activateTarget and raises
// Chromium, so the focus happens after that read. The release is also
// before that focus: a keyup between windowactivate and the typing
// process can move the window, and the typing process would then miss it.
// The typing process starts with an empty window stack. key uses the stack
// left by search and then sends XSendEvent, which the terminal ignores, so
// search stays in the focus process. A line and its Enter share the typing
// process. Nothing else runs between focus and that process.
// Super keyup opens the modal Whisker Menu. windowactivate --sync polls for
// up to 15s and then returns success even when that menu still holds the
// active window, so the click would wait and still land on the menu. The
// plugin's untranslated title is "Whisker Menu". XUnmapWindow is not
// gtk_widget_hide: the widget stays visible, and the next focus change
// calls gtk_window_present and puts the menu back. After the release, a
// visible menu is closed with key Escape on its own process, which is the
// handler that hides it. A search miss does not send Escape. The popup
// command toggles and drops the first event after the shortcut that opened
// the menu, so it is not used. The recorded window's name is read with
// getwindowname. A Whisker Menu id is not activated. A click records that
// window before the release and activates it before the click. A failed
// activate does not click. A later click does not record again. A text
// step with no named window records the active window before a password
// read that will raise Chromium. When the modifier release has not already
// run, that record happens before the release and the window is activated
// after the menu is closed, including a warm browser and a bare Return. A
// later key does not record again. A named focus still wins. The id is not
// the tool result. browserRaises nil means the read might raise.
func runGuardedDesktopAppSteps(steps [][]string, beforeInsert func() error, browserRaises func() bool, run func(...string) (string, error), onStep func(string)) (string, error) {
	if onStep == nil {
		onStep = func(string) {}
	}
	var pending [][]string
	var lastFocus []string
	focusPending := false
	released := false
	var last string
	// xdotool stops the rest of one process when keyup cannot resolve a
	// keysym, so the release is its own call and its error is ignored.
	// One release covers the whole app_run: a stuck modifier comes from
	// the viewer losing focus, not from each line this bot types.
	releaseOnce := func() bool {
		if released {
			return false
		}
		released = true
		argv := make([]string, len(desktopModifierRelease))
		copy(argv, desktopModifierRelease)
		_, _ = run(argv...)
		return true
	}
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		release := false
		argv := make([]string, 0, 8)
		for _, step := range pending {
			if len(step) > 0 && step[0] == "mousemove" {
				release = true
			}
			argv = append(argv, step...)
		}
		pending = nil
		// Super keyup opens the modal Whisker Menu. Record the window
		// first, release, close that menu, then activate before the
		// click. A Whisker Menu id is not restored. A failed activate
		// must not click. A non-numeric id is ignored. None of those
		// outputs is the tool result. A later click in this app_run
		// already released, so it does not record. The click phrase
		// waits until that activate returns: the poll can sit for
		// about 15s, and that wait is a window change, not a click.
		if release && !released {
			restore := desktopReadActiveWindow(run)
			if releaseOnce() {
				dismissDesktopWhisker(run)
			}
			if restore != "" {
				onStep(desktopArgvPhrase([]string{"windowactivate"}))
				activated, activateErr := run("windowactivate", "--sync", restore)
				if activateErr != nil {
					if strings.TrimSpace(activated) != "" {
						last = activated
					}
					return activateErr
				}
			}
		} else if release {
			releaseOnce()
		}
		onStep(desktopClickPhrase(argv))
		out, err := run(argv...)
		if strings.TrimSpace(out) != "" {
			last = out
		}
		return err
	}
	for _, step := range steps {
		if desktopArgvSendsKeys(step) {
			kept := make([][]string, 0, len(pending))
			for _, earlier := range pending {
				if windowActivateStep(earlier) {
					continue
				}
				kept = append(kept, earlier)
			}
			pending = kept
			if err := flush(); err != nil {
				return desktopAppResult(last, err)
			}
			// Record the focused window before something in this step moves
			// it. The password read does, when it will raise Chromium.
			// Otherwise the modifier release does, and only the first
			// time. A click already recorded its window and activated it
			// before the click. A named window is activated below instead.
			// A non-numeric reply is not restored. This output is not the
			// tool result.
			restoreID := ""
			unnamed := len(lastFocus) == 0
			// Text going to a focused non-browser window (editor, Office,
			// file manager) cannot land in a browser password field. Skip
			// the browser read there: attaching CDP raised Chromium, and
			// the windowactivate --sync back to the target made a Chinese
			// paste into Mousepad take ~17s.
			stepGuard := beforeInsert
			if unnamed && stepGuard != nil && desktopArgvInsertsText(step) && desktopFocusedWindowOutsideBrowser(run) {
				stepGuard = nil
			}
			raiseSteals := unnamed && desktopArgvInsertsText(step) && stepGuard != nil && (browserRaises == nil || browserRaises())
			releaseSteals := unnamed && !released && !raiseSteals
			if raiseSteals || releaseSteals {
				restoreID = desktopReadActiveWindow(run)
			}
			// The password read runs before the keystrokes. Its failure is
			// kept until the target window is focused. A terminal's class is
			// not a browser, so a dead debug socket does not eat the command.
			// A browser class, or a class that cannot be read, still stops
			// here and the text is not typed.
			var insertErr error
			if desktopArgvInsertsText(step) && stepGuard != nil {
				insertErr = stepGuard()
				focusPending = len(lastFocus) > 0
			}
			// No window is waiting to be focused, and the active window was
			// not recorded. The class cannot show that the keystrokes leave
			// the browser, so the read's error stops the type before any key.
			if insertErr != nil && desktopRaiseFileDialog(run) && desktopFocusedWindowOutsideBrowser(run) {
				// The refusal read the page behind an open native file
				// chooser; the text goes to that dialog (a path), raised now.
				insertErr = nil
				focusPending, restoreID = false, ""
			}
			if insertErr != nil && !focusPending && restoreID == "" {
				return "", insertErr
			}
			if releaseOnce() {
				// Close the menu before focus. --sync would otherwise
				// wait out its 15s poll while the modal menu stays up,
				// and a later activate would present a menu that had
				// only been unmapped.
				dismissDesktopWhisker(run)
			}
			activatedTarget := false
			if focusPending {
				onStep(desktopArgvPhrase(lastFocus))
				out, err := run(lastFocus...)
				if err != nil {
					return desktopAppResult(out, err)
				}
				if strings.TrimSpace(out) != "" {
					last = out
				}
				focusPending = false
				activatedTarget = true
			} else if restoreID != "" {
				// Activate by id, not search. A failed activate must not
				// type: the browser is the focused window then. The poll
				// can sit for about 15s, so the row says the window is
				// changing until that call returns.
				onStep(desktopArgvPhrase([]string{"windowactivate"}))
				out, err := run("windowactivate", "--sync", restoreID)
				if err != nil {
					return desktopAppResult(out, err)
				}
				activatedTarget = true
			}
			if insertErr != nil {
				if !activatedTarget || !desktopFocusedWindowOutsideBrowser(run) {
					return "", insertErr
				}
			}
			calls := [][]string{step}
			if step[0] == "type" {
				expanded, expandErr := expandTypeStep(step)
				if expandErr != nil {
					return "", expandErr
				}
				calls = expanded
			}
			for _, call := range calls {
				onStep(desktopArgvPhrase(call))
				out, err := run(call...)
				if err != nil {
					return desktopAppResult(out, err)
				}
				if strings.TrimSpace(out) != "" {
					last = out
				}
			}
			continue
		}
		if windowActivateStep(step) {
			lastFocus = append([]string{}, step...)
			focusPending = true
		} else if len(step) > 0 && step[0] == "mousemove" {
			lastFocus = nil
			focusPending = false
		}
		pending = append(pending, step)
	}
	if err := flush(); err != nil {
		return desktopAppResult(last, err)
	}
	return trimDesktopText(strings.TrimSpace(last)), nil
}

// desktopWhiskerMenuTitle is the untranslated title set with
// gtk_window_set_title so a window manager can identify the menu.
// desktopWhiskerMenuName is that title as an xdotool search regex.
const desktopWhiskerMenuTitle = "Whisker Menu"
const desktopWhiskerMenuName = "^Whisker Menu$"

// desktopActiveWindowRead prints the focused X11 id and then its name.
// getwindowname sees _NET_WM_NAME, which search --name on this xdotool
// does not. The two commands share one process so the id stays %1.
var desktopActiveWindowRead = []string{"getactivewindow", "getwindowname"}

// desktopWindowClassRead prints the WM_CLASS class of the focused window.
// It is its own process so a preceding search does not replace the active
// window with the search stack.
var desktopWindowClassRead = []string{"getactivewindow", "getwindowclassname"}

// desktopWindowIsBrowser reports whether this WM_CLASS can hold a browser
// password field. A terminal class is not in this set.
func desktopWindowIsBrowser(class string) bool {
	switch strings.ToLower(strings.TrimSpace(class)) {
	case "chromium", "chromium-browser", "chrome", "google-chrome", "google-chrome-stable",
		"firefox", "firefox-esr", "navigator", "epiphany", "microsoft-edge", "msedge":
		return true
	default:
		return false
	}
}

// desktopFocusedWindowOutsideBrowser reads the focused window's class.
// True means the keystrokes land outside the browser, so a dead debug
// socket must not discard them. A failed read, an empty class, or a
// browser class is false and the password gate stays closed.
func desktopFocusedWindowOutsideBrowser(run func(...string) (string, error)) bool {
	argv := make([]string, len(desktopWindowClassRead))
	copy(argv, desktopWindowClassRead)
	out, err := run(argv...)
	if err != nil {
		return false
	}
	class := strings.TrimSpace(out)
	if i := strings.IndexAny(class, "\r\n"); i >= 0 {
		class = strings.TrimSpace(class[:i])
	}
	if class == "" {
		return false
	}
	if desktopWindowIsBrowser(class) {
		// The browser's own native file chooser (GTK "Open File") has the
		// browser class but holds no web page, so no password field: text
		// typed there is a file path. Every site's upload uses it.
		nameOut, nerr := run("getactivewindow", "getwindowname")
		return nerr == nil && desktopFileDialogTitleRe.MatchString(strings.TrimSpace(nameOut))
	}
	return true
}

var desktopFileDialogTitleRe = regexp.MustCompile(`(?i)^(open|open files?|save|save files?|save as|select files?|choose files?|file upload|upload files?|打开|打开文件|保存|保存文件|另存为|选择文件|上传文件)$`)

// desktopWhiskerDismiss finds the menu when Super keyup opened it. search
// with no match returns non-zero. That is the menu-not-open case.
var desktopWhiskerDismiss = []string{
	"search", "--onlyvisible", "--name", desktopWhiskerMenuName,
}

func dismissDesktopWhisker(run func(...string) (string, error)) {
	argv := make([]string, len(desktopWhiskerDismiss))
	copy(argv, desktopWhiskerDismiss)
	out, err := run(argv...)
	if err != nil || desktopXWindowID(out) == "" {
		return
	}
	// The plugin hides on Escape when the search entry is empty, which
	// is gtk_widget_hide. This call is its own process: key after search
	// would use the window stack and XSendEvent, and this GTK window
	// ignores that. A failed Escape must not cancel the click or type.
	_, _ = run("key", "Escape")
}

// desktopModifierRelease drops modifiers a noVNC viewer can leave held
// after it loses focus. Both sides are named. --delay 0 skips the default
// 12ms gap between those keys. A focus-only command does not send this.
var desktopModifierRelease = []string{
	"keyup", "--delay", "0",
	"Alt_L", "Alt_R",
	"Control_L", "Control_R",
	"Shift_L", "Shift_R",
	"Super_L", "Super_R",
}

// desktopAppSettle lets the window draw the click, type, or key before the
// screenshot. Those pixels are the ones a later app_run click uses.
const desktopAppSettle = 500 * time.Millisecond

// desktopAppWait sleeps, and returns early when the turn is cancelled.
// Tests replace it and check the duration.
var desktopAppWait = func(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	if ctx == nil {
		<-timer.C
		return
	}
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func desktopAppRunWithShot(ctx context.Context, scope agentruntime.Scope, display, actionText string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return actionText, nil
	}
	desktopAppWait(ctx, desktopAppSettle)
	if ctx != nil && ctx.Err() != nil {
		return actionText, nil
	}
	_, opts := desktopFrameFor(scope, display).get()
	shot, _, shotErr := desktopCaptureShot(ctx, scope, display, "", opts, true)
	if shotErr != nil {
		return actionText, nil
	}
	actionText = strings.TrimSpace(actionText)
	if actionText == "" {
		return shot, nil
	}
	return actionText + "\n" + shot, nil
}

func windowActivateStep(step []string) bool {
	for _, arg := range step {
		if arg == "windowactivate" {
			return true
		}
	}
	return false
}

// desktopXWindowID is the decimal X11 id printed by xdotool getactivewindow.
// A stub reply, a name, or zero is not a window to restore.
func desktopXWindowID(raw string) string {
	id := strings.TrimSpace(raw)
	if desktopXWindowIDPattern.MatchString(id) {
		return id
	}
	return ""
}

// desktopReadActiveWindow records the focused window before Super keyup can
// open the Whisker Menu. The menu's own id is not restored: activating it
// raises the menu again. A failed read is ignored and is not the tool result.
func desktopReadActiveWindow(run func(...string) (string, error)) string {
	argv := make([]string, len(desktopActiveWindowRead))
	copy(argv, desktopActiveWindowRead)
	out, err := run(argv...)
	if err != nil {
		return ""
	}
	return desktopRestoreWindowID(out)
}

// desktopRestoreWindowID parses "id\nname" from getactivewindow getwindowname.
// A missing name still restores the id. The Whisker Menu id does not.
func desktopRestoreWindowID(raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) == 0 {
		return ""
	}
	id := desktopXWindowID(lines[0])
	if id == "" {
		return ""
	}
	if len(lines) > 1 && strings.TrimSpace(lines[1]) == desktopWhiskerMenuTitle {
		return ""
	}
	return id
}

var desktopXWindowIDPattern = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)

func desktopArgvSendsKeys(step []string) bool {
	return len(step) > 0 && (step[0] == "type" || step[0] == "key")
}

func desktopArgvInsertsText(step []string) bool {
	if len(step) == 0 {
		return false
	}
	switch step[0] {
	case "type":
		return true
	case "key":
		// key [--repeat N] [--delay N] [--clearmodifiers] K...: any K counts.
		for i := 1; i < len(step); i++ {
			switch step[i] {
			case "--repeat", "--delay", "--window":
				i++
				continue
			case "--clearmodifiers", "--sync":
				continue
			}
			if browser.KeyInsertsText(step[i]) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// desktopTypeMaxBytes keeps one xdotool type inside the two-minute app
// client. Each character waits 20ms.
const desktopTypeMaxBytes = 4000

// desktopTypeText checks one type step. Newlines stay in the text.
// expandTypeStep sends each line and its Enter in one xdotool call.
// xdotool type turns a newline into Linefeed, which the terminal does
// not treat as Enter, and a carriage return is not the Return key.
func desktopTypeText(text string) (string, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if strings.TrimSpace(text) == "" || strings.ContainsRune(text, '\x00') {
		return "", fmt.Errorf("desktop app type requires text")
	}
	if len(text) > desktopTypeMaxBytes {
		return "", fmt.Errorf("desktop app type text is too long")
	}
	return text, nil
}

// expandTypeStep splits a type step into xdotool calls. A line and its
// break are one call: type the line, then key Return. Debian 12 xdotool
// stops type after --args N, so Return is a key in that same process
// and still sees an empty window stack. Without --args, type consumes
// key and types those letters. The man page says type always consumes
// the rest. "--" keeps a line that starts with "-" from being an option.
// A whitespace-only line is a blank line. desktopd rejects that
// argument, so the call is only key Return.
func expandTypeStep(step []string) ([][]string, error) {
	if len(step) < 2 {
		return nil, fmt.Errorf("desktop app type requires text")
	}
	text := step[len(step)-1]
	prefix := append(append([]string{}, step[:len(step)-1]...), "--args", "1", "--")
	parts := strings.Split(text, "\n")
	calls := make([][]string, 0, len(parts))
	for i, part := range parts {
		var call []string
		if strings.TrimSpace(part) != "" {
			call = append(append([]string{}, prefix...), part)
		}
		if i < len(parts)-1 {
			if len(call) == 0 {
				call = []string{"key", "Return"}
			} else {
				call = append(call, "key", "Return")
			}
		}
		if len(call) > 0 {
			calls = append(calls, call)
		}
	}
	if len(calls) == 0 {
		return nil, fmt.Errorf("desktop app type requires text")
	}
	return calls, nil
}

// desktopScreenshotMaxBase64 is the largest screenshot placed on a model
// call or a chat reply. Hub and the GUI add one mebibyte to this when they
// read a message response. A larger body is cut mid-JSON, and the chat
// loses the text as well as the picture.
const desktopScreenshotMaxBase64 = 1_200_000

// desktopScreenshot captures the user's desktop. The text tells every model
// what was captured. The image is attached for vision models and never
// appears in the text, history, or logs (see agentruntime.AttachModelImage).
// The same image is kept on this request and copied onto the chat reply.
func desktopScreenshot(ctx context.Context, scope agentruntime.Scope, display string) (string, error) {
	return desktopCapture(ctx, scope, display, true, "")
}

func desktopScreenshotNamed(ctx context.Context, scope agentruntime.Scope, display, name string) (string, error) {
	return desktopCapture(ctx, scope, display, true, name)
}

// desktopCapture records one unscaled desktop image. clickPixels is set for
// action=screenshot and for the shot after an app_run input, where those
// pixels are the next click. A probe that found no element ref passes false:
// that image is only so the page can be seen, and a click sentence would
// tell the model to pixel-click the browser.
func desktopCapture(ctx context.Context, scope agentruntime.Scope, display string, clickPixels bool, name string) (string, error) {
	name = strings.TrimSpace(name)
	var data []byte
	var saved string
	var err error
	switch {
	case desktopRemoteScreenshot != nil:
		data, err = desktopRemoteScreenshot(ctx, scope.TenantID, scope.UserID, display)
		if err == nil && name != "" && desktopRemoteSavedPath != nil {
			saved = desktopRemoteSavedPath(name)
		}
	case desktopHubClientFromEnv() != nil:
		data, saved, err = desktopHubClientFromEnv().screenshot(ctx, scope.TenantID, scope.UserID, display, name)
	default:
		if err = refuseLocalDesktop(ctx); err != nil {
			return "", err
		}
		data, saved, err = desktopLocalScreenshotNamed(display, name)
	}
	if err != nil {
		return "", err
	}
	if name != "" && saved != desktop.DesktopShotPath(name) {
		saved = ""
	}
	if !desktop.IsPNG(data) {
		return "", fmt.Errorf("desktop screenshot is not a PNG image")
	}
	config, decodeErr := png.DecodeConfig(bytes.NewReader(data))
	if decodeErr != nil {
		return "", fmt.Errorf("desktop screenshot is not a PNG image")
	}
	if desktopPixelsTooLarge(config.Width, config.Height) {
		return "", fmt.Errorf("desktop screenshot is too large")
	}
	mime, encoded, fits := desktopScreenshotEncode(data)
	shown := fits && noteDesktopShot(ctx, mime, encoded)
	visible := "The image could not be attached."
	if encoded != "" {
		visible = "The image is attached for models that can see images."
	}
	if shown {
		visible = "The image is attached for models that can see images and is shown in the chat."
	}
	kind := mime
	if kind == "" {
		kind = "image/png"
	}
	size := len(data)
	if encoded != "" {
		size = len(encoded)*3/4 + 1023
	}
	next := "If no image is visible to you, use probe for web pages and app_list for windows instead."
	if clickPixels {
		next = "app_run click uses these pixel coordinates. " + next
	}
	text := fmt.Sprintf("Desktop screenshot of display %s: %dx%d pixels (%s, %d KB). %s %s",
		strings.TrimSpace(display), config.Width, config.Height, kind, size/1024, visible, next)
	// Saved stays on the caption line. screen_vision is a block whose last
	// line is the click instruction; a note after that block would keep the
	// open-page list from being followed by that instruction.
	if saved != "" {
		text += " Saved " + saved + ". That is the only file this action wrote. Report this path."
		noteDesktopSavedPath(ctx, saved)
	} else if name != "" {
		text += " The screenshot was not written to the desktop. Do not tell the user a file path."
	}
	if ctx != nil && mime == "image/png" && encoded != "" {
		ctx = context.WithValue(ctx, desktopVisionEncodedKey{}, encoded)
	}
	if vision := desktopVisionText(desktopEnsureVisionHints(ctx, scope, display), data, clickPixels); vision != "" {
		// The vision block ends with the same click sentence. Leaving a
		// second copy on the caption puts that order above the page list.
		text = strings.Replace(text, "app_run click uses these pixel coordinates. ", "", 1)
		text += "\n" + vision
	}
	if encoded == "" {
		return text, nil
	}
	return agentruntime.AttachModelImage(text, mime, encoded), nil
}

// desktopShotSlot is this request's screenshot. The tool writes it and the
// message handler reads it. A later request has its own slot, so a picture
// cannot move onto the next reply or onto another instance's reply.
type desktopShotSlot struct {
	mu    sync.Mutex
	shot  agent.MessageAttachment
	ready bool
	// files are this request's delivered files in order. Their encoded
	// total stays within desktop.FileDeliverBase64Max: the reply body Hub and
	// the GUI read is sized for one screenshot plus that much.
	files []agent.MessageAttachment
	// publishedFiles are the files this turn delivered that the person
	// already has from an earlier message of the same run. The reply must
	// not claim they are attached here, and must not say they stayed on the
	// computer either: they went out with a published reply.
	publishedFiles []string
	savedPath      string
	// outputs are files this run wrote or edited and declared with output=true.
	outputs []string
	// request is the person's message, so the run's end knows whether a
	// picture was asked for (desktop_deliverable.go).
	request string
	// shotMissing says why a requested picture is not on the reply.
	shotMissing string
	// measures caches size and hash of files compared with this turn's
	// attachments, so a later deliver does not stat them again.
	// origins is the attachment as it was at the start of the turn. A later
	// overwrite or move must not replace that identity.
	measures     map[string]desktopMeasuredFile
	origins      map[string]desktopMeasuredFile
	originsReady bool
}

type desktopShotSlotKey struct{}

func withDesktopShotSlot(ctx context.Context) (context.Context, *desktopShotSlot) {
	if ctx == nil {
		ctx = context.Background()
	}
	slot := &desktopShotSlot{}
	return context.WithValue(ctx, desktopShotSlotKey{}, slot), slot
}

func desktopShotSlotFrom(ctx context.Context) *desktopShotSlot {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(desktopShotSlotKey{}).(*desktopShotSlot)
	return slot
}

func noteDesktopSavedPath(ctx context.Context, path string) {
	path = strings.TrimSpace(path)
	slot := desktopShotSlotFrom(ctx)
	if slot == nil || path == "" {
		return
	}
	slot.mu.Lock()
	slot.savedPath = path
	slot.mu.Unlock()
}

func desktopSavedPath(slot *desktopShotSlot) string {
	if slot == nil {
		return ""
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.savedPath
}

// correctDesktopPathClaim keeps a desktop file path in the reply only when
// this turn's screenshot save wrote that path. A path the tool did not write
// is removed, and the reply says the folder has no new file.
func correctDesktopPathClaim(text, saved string) string {
	saved = strings.TrimSpace(saved)
	if saved != "" {
		lines := strings.Split(text, "\n")
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			if (strings.Contains(line, "~/Desktop/") || strings.Contains(line, "/Desktop/")) && !strings.Contains(line, saved) {
				continue
			}
			kept = append(kept, line)
		}
		body := strings.TrimSpace(strings.Join(kept, "\n"))
		if strings.Contains(body, saved) {
			return body
		}
		if body == "" {
			return "文件已写到 " + saved + "。"
		}
		return body + "\n文件已写到 " + saved + "。"
	}
	if !strings.Contains(text, "~/Desktop/") && !strings.Contains(text, "/Desktop/") {
		return text
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	claimedShot := false
	for _, line := range lines {
		if strings.Contains(line, "~/Desktop/") || strings.Contains(line, "/Desktop/") || strings.Contains(line, "保存到桌面") {
			low := strings.ToLower(line)
			claimedShot = claimedShot || strings.Contains(line, "截图") || strings.Contains(low, "screenshot")
			continue
		}
		kept = append(kept, line)
	}
	body := strings.TrimSpace(strings.Join(kept, "\n"))
	if !claimedShot && body != "" {
		// Working paths in a reply about other work (a published post)
		// are dropped quietly: a screenshot note there is noise.
		return body
	}
	const note = "截图没有写到桌面文件夹。"
	if body == "" {
		return note
	}
	return body + "\n" + note
}

func publishDesktopReply(msg *agentservice.Message, slot *desktopShotSlot) (images, files int) {
	images = attachDesktopShot(msg, slot)
	files = attachDesktopFile(msg, slot)
	if msg != nil {
		msg.Content = correctDesktopPathClaim(msg.Content, desktopSavedPath(slot))
		msg.Content = replaceLeakedMonologue(msg.Content)
		msg.Content = correctDesktopAttachClaim(msg.Content, len(msg.Attachments))
	}
	return images, files
}

var desktopMonologueMarkers = []string{"Let me ", "I need ", "Hmm", "Idea:", "Maybe ", "Actually ", "So probe", "I can't attach", "Alternative approach", "Let's try", "I should "}

// replaceLeakedMonologue swaps a reply that is the model's own working notes
// (English think-aloud, no user-facing result) for a short honest status.
func replaceLeakedMonologue(text string) string {
	t := strings.TrimSpace(text)
	if t == "" || strings.Contains(t, "http") {
		return text
	}
	n := 0
	for _, m := range desktopMonologueMarkers {
		n += strings.Count(t, m)
	}
	cjk := 0
	for _, r := range t {
		if r >= 0x4e00 && r <= 0x9fff {
			cjk++
		}
	}
	if n < 3 || cjk*10 > len([]rune(t)) {
		return text
	}
	return "这次没有完成：浏览器页面卡住了，我没能把任务做完，也没有发布任何内容。可以让我再试一次。"
}

func noteDesktopShot(ctx context.Context, mime, data string) bool {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		return false
	}
	mime = strings.ToLower(strings.TrimSpace(mime))
	data = strings.TrimSpace(data)
	if (mime != "image/png" && mime != "image/jpeg") || !desktopShotData(data) {
		return false
	}
	shot := agent.MessageAttachment{
		Type:     "image",
		FileName: desktopShotName(mime),
		MimeType: mime,
		Data:     data,
	}
	slot.mu.Lock()
	slot.shot = shot
	slot.ready = true
	slot.mu.Unlock()
	return true
}

func desktopShotName(mime string) string {
	if mime == "image/jpeg" {
		return "desktop.jpg"
	}
	return "desktop.png"
}

func deliverDesktopDocument(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	itemID := desktopArg(args, "item_id")
	if filePath := desktopArg(args, "path"); filePath != "" {
		return deliverDesktopPath(ctx, scope, filePath, desktopArg(args, "name"), itemID)
	}
	name, mime, raw, err := desktopDocument(desktopArg(args, "name"), desktopArg(args, "content"))
	if err != nil {
		return "", err
	}
	return deliverHeldBytes(ctx, scope, name, mime, raw, itemID, "")
}

// deliverHeldBytes sends bytes that are already in hand. A timer firing has
// no reply slot and uses its own message. A turn continued after a restart
// does have a slot, and that path used to skip the identical-bytes check, so
// the resumed weather turn handed over the same PDF again.
// filePath is set when those bytes were read from a desktop file. The path
// is the file; name is only the download label.
func deliverHeldBytes(ctx context.Context, scope agentruntime.Scope, name, mime string, raw []byte, itemID, filePath string) (string, error) {
	if text, skip := desktopSkipInboundDeliver(ctx, scope, name, filePath, raw, true); skip {
		return text, nil
	}
	if err := desktopRefuseBrokenPDF(name, raw); err != nil {
		return "", err
	}
	if desktopShotSlotFrom(ctx) == nil {
		return deliverFileOnItsOwnFrom(ctx, scope, name, raw, itemID, filePath)
	}
	if err := desktopRefuseRepeatScheduleFile(ctx, scope, name, raw); err != nil {
		return "", err
	}
	if desktopDeliveryAlreadyPublished(scope, raw) {
		// The bytes already reached the person in this run. Attaching them
		// again would send the same file twice, so the reply says where it
		// went instead.
		noteDesktopPublishedFile(ctx, name)
		return desktopDeliveryAlreadyPublishedText(name), nil
	}
	if desktopSlotAlreadyCarries(ctx, name) {
		// This reply already carries a file under this name. Two files with
		// one name in one message is the repeated output again, one step
		// earlier.
		return desktopDeliverySameReplyText(name), nil
	}
	if published, _ := desktopDeliverySameNameInSession(scope, name); published {
		// This chat already received a file under this name. A second copy
		// under the same name is the repeated output the person complained
		// about: the report was rebuilt from scratch and handed over again
		// with different bytes. The first copy is in the chat.
		return desktopDeliverySameNameText(name, ""), nil
	}
	var text string
	var err error
	if base64.StdEncoding.EncodedLen(len(raw)) > desktopHubReplyFileMax {
		text, err = desktopSayFile(ctx, scope, name, raw)
		if err == nil {
			desktopNoteFileClaim(scope.RunID, itemID, raw, name)
			// The file went out as its own message: it reached the
			// person already.
			noteDesktopDeliveryPublished(scope, raw, name, filePath)
		}
	} else if err = noteDesktopFileItem(ctx, name, mime, raw, itemID); err != nil {
		return "", err
	} else {
		text = desktopDeliveredWithEvidence(name, len(raw), raw)
	}
	if err != nil {
		return "", err
	}
	// The file is on the desktop and the reply carries it. Where it is
	// belongs in the ledger, not in the reply: a cloud path in a person
	// facing reply is a path the person cannot open.
	noteDesktopDeliveryPrepared(scope, raw, name, filePath)
	desktopNoteScheduleDelivered(ctx, scope, name, raw)
	return text, nil
}

// deliverDesktopPath attaches the file that is already on the desktop.
// The bytes are that file, including a pdf. The download name is its base
// name unless name is set.
// A schedule firing was delivering the PDF left by the previous slot
// (Bot 4, 14:39: bash only announced the scratch folder, then deliver
// sent the same 43KB 北京天气报告.pdf). Two minutes covers clock skew
// between this process and the container. A file this run writes is newer.
const desktopScheduleFileSkew = 2 * time.Minute

var desktopRunStarted sync.Map // run id -> time.Time

func noteDesktopRunStart(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	if _, ok := desktopRunStarted.Load(runID); ok {
		return
	}
	desktopRunStarted.LoadOrStore(runID, time.Now())
	n := 0
	desktopRunStarted.Range(func(_, _ any) bool {
		n++
		return n < 4096
	})
	if n >= 4096 {
		desktopRunStarted = sync.Map{}
		desktopRunStarted.Store(runID, time.Now())
	}
}

func desktopRunStartedAt(runID string) time.Time {
	v, ok := desktopRunStarted.Load(strings.TrimSpace(runID))
	if !ok {
		return time.Time{}
	}
	t, _ := v.(time.Time)
	return t
}

func desktopScheduleFileIsStale(fileMTime, runStart time.Time) bool {
	if fileMTime.IsZero() || runStart.IsZero() {
		return false
	}
	return fileMTime.Before(runStart.Add(-desktopScheduleFileSkew))
}

func desktopFileMTime(ctx context.Context, scope agentruntime.Scope, resolved string) (time.Time, error) {
	text, err := desktopContainerBash(ctx, scope, "stat -c %Y "+bashSingleQuote(resolved))
	if err != nil {
		return time.Time{}, err
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return time.Time{}, fmt.Errorf("stat returned nothing")
	}
	sec, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(sec, 0), nil
}

func desktopRefuseStaleScheduleFile(ctx context.Context, scope agentruntime.Scope, resolved string) error {
	if !desktopScheduleTurn(ctx) {
		return nil
	}
	mtime, err := desktopFileMTime(ctx, scope, resolved)
	if err != nil {
		return nil
	}
	if !desktopScheduleFileIsStale(mtime, desktopRunStartedAt(scope.RunID)) {
		return nil
	}
	return fmt.Errorf("这份文件在这一轮开始之前就在了，不是这一轮生成的。先查询并重新生成，再交付。不要把上一轮的文件再发一次")
}

func desktopScheduleTurn(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(desktopScheduleTurnKey{}).(bool)
	return v
}

func deliverDesktopPath(ctx context.Context, scope agentruntime.Scope, filePath, name, itemID string) (string, error) {
	resolved, err := desktop.ContainerPath(filePath)
	if err != nil {
		return "", fmt.Errorf("desktop deliver rejected the path: %w", err)
	}
	if name == "" {
		name = path.Base(resolved)
	}
	if text, skip := desktopSkipInboundDeliver(ctx, scope, name, resolved, nil, false); skip {
		return text, nil
	}
	name, err = desktopDeliverName(name)
	if err != nil {
		return "", err
	}
	if err := desktopRefuseStaleScheduleFile(ctx, scope, resolved); err != nil {
		return "", err
	}
	encoded, err := desktopContainerFile(ctx, scope, "file_bytes", map[string]any{"path": resolved})
	if err != nil {
		if strings.Contains(err.Error(), "file is too large") {
			// The desktop service refuses a file over the reply's inline
			// budget; it goes as its own message instead.
			if desktopShotSlotFrom(ctx) == nil {
				return deliverLargeOnItsOwnItem(ctx, scope, resolved, name, itemID)
			}
			return deliverDesktopLargeItem(ctx, scope, resolved, name, itemID)
		}
		return "", err
	}
	raw, err := desktop.DecodeFileBytes(encoded)
	if err != nil {
		if strings.Contains(err.Error(), "too large") {
			if desktopShotSlotFrom(ctx) == nil {
				return deliverLargeOnItsOwnItem(ctx, scope, resolved, name, itemID)
			}
			return deliverDesktopLargeItem(ctx, scope, resolved, name, itemID)
		}
		if strings.Contains(err.Error(), "empty") {
			return "", fmt.Errorf("desktop deliver file is empty")
		}
		return "", fmt.Errorf("desktop file could not be read")
	}
	return deliverHeldBytes(ctx, scope, name, desktopDeliverMIME(name), raw, itemID, resolved)
}

// deliverLargeOnItsOwn sends a file the reply cannot carry, when the bytes
// were not already read. The result never tells the model to hand out the
// cloud path.
func deliverLargeOnItsOwn(ctx context.Context, scope agentruntime.Scope, resolved, name string) (string, error) {
	return deliverLargeOnItsOwnItem(ctx, scope, resolved, name, "")
}

func deliverLargeOnItsOwnItem(ctx context.Context, scope agentruntime.Scope, resolved, name, itemID string) (string, error) {
	text, err := deliverDesktopLargeItem(ctx, scope, resolved, name, itemID)
	if err != nil {
		return "", deliverOwnError(err)
	}
	return deliverOwnText(text), nil
}

// deliverFileOnItsOwn sends bytes the reply itself cannot carry. The bytes
// already read are what is sent: the container file is not read again. The
// person's app saves the file in this bot's folder. The cloud path is not
// what they open.
func deliverFileOnItsOwn(ctx context.Context, scope agentruntime.Scope, name string, raw []byte, itemID string) (string, error) {
	return deliverFileOnItsOwnFrom(ctx, scope, name, raw, itemID, "")
}

// deliverFileOnItsOwnFrom sends the file as its own chat message and knows
// where the file is. The path is recorded with the delivery so a later turn
// can hand the same file over again instead of building a second copy under
// the same name.
func deliverFileOnItsOwnFrom(ctx context.Context, scope agentruntime.Scope, name string, raw []byte, itemID, path string) (string, error) {
	if text, skip := desktopSkipInboundDeliver(ctx, scope, name, "", raw, true); skip {
		return text, nil
	}
	if err := desktopRefuseRepeatScheduleFile(ctx, scope, name, raw); err != nil {
		return "", err
	}
	if published, _ := desktopDeliverySameNameInSession(scope, name); published {
		return desktopDeliverySameNameText(name, ""), nil
	}
	ref, err := desktopSayUploadBytes(ctx, scope, name, desktopDeliverMIME(name), raw)
	if err == nil {
		text, sayErr := desktopSayFileRef(ctx, scope, name, ref, int64(len(raw)))
		if sayErr != nil {
			return "", deliverOwnError(sayErr)
		}
		desktopNoteScheduleDelivered(ctx, scope, name, raw)
		desktopNoteFileClaim(scope.RunID, itemID, raw, name)
		noteDesktopDeliveryPublished(scope, raw, name, path)
		return desktopAppendDeliverEvidence(deliverOwnText(desktopDeliveredAsOwnMessage(name, len(raw), text)), name, raw), nil
	}
	if !saidFileFitsInbox(name, desktopDeliverMIME(name), len(raw)) {
		return "", deliverOwnError(fmt.Errorf("desktop document (%d bytes) could not be sent: %v. Do not shrink it", len(raw), err))
	}
	if _, sayErr := desktopSayFile(ctx, scope, name, raw); sayErr != nil {
		return "", deliverOwnError(sayErr)
	}
	desktopNoteScheduleDelivered(ctx, scope, name, raw)
	desktopNoteFileClaim(scope.RunID, itemID, raw, name)
	noteDesktopDeliveryPublished(scope, raw, name, path)
	return desktopAppendDeliverEvidence(deliverOwnText(desktopDeliveredAsOwnMessage(name, len(raw), "")), name, raw), nil
}

// desktopDeliveredAsOwnMessage is the receipt of a file that went out as its
// own chat message.
func desktopDeliveredAsOwnMessage(name string, size int, tail string) string {
	text := fmt.Sprintf("Delivered %s (%d bytes) as its own chat message. The person's MaClaw app has the file. Say that it was sent as a separate message.", name, size)
	if t := strings.TrimSpace(tail); t != "" {
		if strings.HasPrefix(t, "Delivered ") {
			// The tail is another delivery receipt. Keep what it says
			// after it, so the record carries one receipt and not two.
			if end := strings.Index(t, ". "); end > 0 {
				t = strings.TrimSpace(t[end+2:])
			}
		}
		text = text + " " + t
	}
	return text
}

// A schedule firing was handing the person the same PDF again. Touching the
// file makes its mtime look new, and the bytes were the copy already saved
// on their computer (Bot 4, 14:59, after the mtime check was live).
var (
	desktopScheduleDeliverMu     sync.Mutex
	desktopScheduleDelivered     = map[string]string{}
	desktopScheduleDeliverLoaded bool
	desktopScheduleDeliverFile   string
	desktopScheduleDeliverPath   = func() string { return filepath.Join(corelib.MaclawDataDir(), "schedule-delivered.json") }
)

func desktopScheduleDeliverFilePath(ctx context.Context) string {
	if ctx != nil {
		if dir, _ := ctx.Value(desktopDataDirKey{}).(string); strings.TrimSpace(dir) != "" {
			return filepath.Join(strings.TrimSpace(dir), "schedule-delivered.json")
		}
	}
	return desktopScheduleDeliverPath()
}

func desktopScheduleDeliverKey(scope agentruntime.Scope, name string) string {
	who := strings.TrimSpace(scope.UserID)
	if who == "" {
		who = strings.TrimSpace(scope.InstanceID)
	}
	return who + "\n" + path.Base(strings.TrimSpace(name))
}

func desktopScheduleDeliverSHA(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func desktopScheduleDeliverLoadLocked(file string) {
	if desktopScheduleDeliverLoaded && desktopScheduleDeliverFile == file {
		return
	}
	desktopScheduleDeliverLoaded = true
	desktopScheduleDeliverFile = file
	desktopScheduleDelivered = map[string]string{}
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) == 0 {
		return
	}
	_ = json.Unmarshal(raw, &desktopScheduleDelivered)
	if desktopScheduleDelivered == nil {
		desktopScheduleDelivered = map[string]string{}
	}
}

func desktopScheduleDeliverFlushLocked(file string) {
	if len(desktopScheduleDelivered) > 512 {
		n := 0
		for k := range desktopScheduleDelivered {
			delete(desktopScheduleDelivered, k)
			n++
			if n >= 128 {
				break
			}
		}
	}
	raw, err := json.Marshal(desktopScheduleDelivered)
	if err != nil {
		log.Printf("[desktop-schedule] remember deliver: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		log.Printf("[desktop-schedule] remember deliver: %v", err)
		return
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		log.Printf("[desktop-schedule] remember deliver: %v", err)
		return
	}
	if err := os.Rename(tmp, file); err != nil {
		log.Printf("[desktop-schedule] remember deliver: %v", err)
	}
}

func desktopRefuseRepeatScheduleFile(ctx context.Context, scope agentruntime.Scope, name string, raw []byte) error {
	if !desktopScheduleTurn(ctx) || len(raw) == 0 || strings.TrimSpace(name) == "" {
		return nil
	}
	key := desktopScheduleDeliverKey(scope, name)
	sum := desktopScheduleDeliverSHA(raw)
	desktopScheduleDeliverMu.Lock()
	desktopScheduleDeliverLoadLocked(desktopScheduleDeliverFilePath(ctx))
	prev := desktopScheduleDelivered[key]
	desktopScheduleDeliverMu.Unlock()
	if prev == "" || prev != sum {
		return nil
	}
	return fmt.Errorf("这份文件和上一轮交给这个人的是同一份，不是这一轮新生成的。先查询并重新生成，再交付。不要把上一轮的文件再发一次")
}

func desktopNoteScheduleDelivered(ctx context.Context, scope agentruntime.Scope, name string, raw []byte) {
	if !desktopScheduleTurn(ctx) || len(raw) == 0 || strings.TrimSpace(name) == "" {
		return
	}
	key := desktopScheduleDeliverKey(scope, name)
	sum := desktopScheduleDeliverSHA(raw)
	file := desktopScheduleDeliverFilePath(ctx)
	desktopScheduleDeliverMu.Lock()
	desktopScheduleDeliverLoadLocked(file)
	desktopScheduleDelivered[key] = sum
	desktopScheduleDeliverFlushLocked(file)
	desktopScheduleDeliverMu.Unlock()
}

// deliverOwnText is the tool result for a file sent on its own. The cloud
// path is not a file the person can open.
func deliverOwnText(text string) string {
	if strings.Contains(text, "cloud path") {
		return text
	}
	return strings.TrimRight(text, ". ") + ". Do not give the cloud path as the file to open."
}

// deliverOwnError drops the instruction to paste the computer's path. That
// path is on the bot's computer; the chat cannot open it.
func deliverOwnError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.NewReplacer(
		"Tell the person its path on the computer in your final reply", "Do not give the cloud path as the file to open",
		"tell the person its path on the computer in your final reply", "do not give the cloud path as the file to open",
		"tell the person the file's path on the computer and its size in your final reply", "do not give the cloud path as the file to open",
	).Replace(err.Error())
	if !strings.Contains(msg, "cloud path") {
		msg = strings.TrimRight(msg, ". ") + ". Do not give the cloud path as the file to open"
	}
	return errors.New(msg)
}

func desktopDelivered(name string, size int) string {
	return fmt.Sprintf("Delivered %s (%d bytes) on this chat reply. Tell the user the file is attached to this message. Do not ask them to choose another way to receive it.", name, size)
}
func desktopDeliveredWithEvidence(name string, size int, raw []byte) string {
	return desktopAppendDeliverEvidence(desktopDelivered(name, size), name, raw)
}

// desktopAppendDeliverEvidence records what the server itself verified in
// the delivered bytes. The outcome checker otherwise sees only "Delivered"
// and cannot tell whether an attached PDF carries the requested content;
// that mismatch made a real weather PDF report itself unconfirmed.
func desktopAppendDeliverEvidence(text, name string, raw []byte) string {
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") || len(raw) == 0 {
		return text
	}
	pages, err := agent.PDFSelectableText(raw, []int{1})
	if err != nil {
		return text
	}
	return desktopAppendPDFTextEvidence(text, pages[1])
}

func desktopAppendPDFTextEvidence(text, body string) string {
	body = strings.Join(strings.Fields(body), " ")
	if body == "" {
		return text
	}
	runes := []rune(body)
	if len(runes) > 500 {
		body = string(runes[:500]) + "…"
	}
	return text + " Server-checked PDF first-page text: " + body
}

// desktopDeliveryAlreadyPublished reports that this exact file already
// reached the person in this run. A delivery is materialized on the reply
// that is published, so a turn continued after a restart delivers it again;
// when the earlier reply did reach the person, the file must not arrive
// twice.
func desktopDeliveryAlreadyPublished(scope agentruntime.Scope, raw []byte) bool {
	steps := currentDesktopSteps()
	ledger, ok := steps.(agentservice.DesktopDeliveryLedger)
	if !ok || ledger == nil {
		return false
	}
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" {
		return false
	}
	published, err := ledger.DesktopDeliveryPublished(runID, desktopDeliveryFingerprint(raw))
	return err == nil && published
}

// noteDesktopPublishedFile records that this turn delivered a file the
// person already has. The reply correction uses it: such a file is not
// attached to this message and not left on the computer either.
func noteDesktopPublishedFile(ctx context.Context, name string) {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	for _, have := range slot.publishedFiles {
		if have == name {
			return
		}
	}
	slot.publishedFiles = append(slot.publishedFiles, name)
}

// desktopDeliveryFingerprint identifies the bytes of a delivered file. The
// base64 form is the identity the reply carries, so the delivery and the
// published record hash the same string.
func desktopDeliveryFingerprint(raw []byte) string {
	return fileFingerprint(base64.StdEncoding.EncodeToString(raw))
}

// desktopDeliveryAlreadyPublishedText tells the model what to say when the
// file is already with the person. It must not claim the file is on this
// message: it is on an earlier one.
func desktopDeliveryAlreadyPublishedText(name string) string {
	return fmt.Sprintf("%s 已经随本轮前面的一条消息发出去了，不要再发一遍。请在回复里说明它已经发过了，并给出它的路径或内容要点。", name)
}

// noteDesktopDeliveryPublished records that this file reached the person in
// this run, even when it went out as its own message instead of an
// attachment on the reply. A turn continued after a restart must not send
// the same file twice.
func noteDesktopDeliveryPublished(scope agentruntime.Scope, raw []byte, name, path string) {
	steps := currentDesktopSteps()
	ledger, ok := steps.(agentservice.DesktopDeliveryLedger)
	if !ok || ledger == nil {
		return
	}
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" {
		return
	}
	if rich, ok := ledger.(agentservice.DesktopDeliveryPathLedger); ok {
		if err := rich.RecordDesktopDeliveryPublishedPath(runID, desktopDeliveryFingerprint(raw), name, path, scope.SessionID); err != nil {
			log.Printf("[desktop-delivery] run=%s record %s: %v", runID, name, err)
		}
		return
	}
	if err := ledger.RecordDesktopDelivery(runID, desktopDeliveryFingerprint(raw), name); err != nil {
		log.Printf("[desktop-delivery] run=%s record %s: %v", runID, name, err)
	}
}

// noteDesktopDeliveryPrepared remembers a delivery whose reply has not gone
// out yet: the file is on the desktop, the bytes are not with the person.
// The path is kept here so a continuation can hand the same file over again
// instead of building a second copy under the same name.
func noteDesktopDeliveryPrepared(scope agentruntime.Scope, raw []byte, name, path string) {
	steps := currentDesktopSteps()
	ledger, ok := steps.(agentservice.DesktopDeliveryPathLedger)
	if !ok || ledger == nil {
		return
	}
	runID := strings.TrimSpace(scope.RunID)
	if runID == "" {
		return
	}
	if err := ledger.RecordDesktopDeliveryPath(runID, desktopDeliveryFingerprint(raw), name, path, scope.SessionID); err != nil {
		log.Printf("[desktop-delivery] run=%s prepare %s: %v", runID, name, err)
	}
}

// desktopDeliverySameNameInSession reports that this chat already received
// a file under this name, and where that file is. A report delivered under
// one name is one report: handing over a second copy under the same name
// is the repeated output the person complained about, and the second copy is
// always a rebuilt file with different bytes.
func desktopDeliverySameNameInSession(scope agentruntime.Scope, name string) (bool, string) {
	steps := currentDesktopSteps()
	ledger, ok := steps.(agentservice.DesktopDeliveryPathLedger)
	if !ok || ledger == nil {
		return false, ""
	}
	sessionID := strings.TrimSpace(scope.SessionID)
	if sessionID == "" {
		return false, ""
	}
	found, path, err := ledger.DesktopDeliveryPublishedInSession(sessionID, strings.TrimSpace(name))
	if err != nil {
		log.Printf("[desktop-delivery] session lookup %s: %v", name, err)
		return false, ""
	}
	return found, path
}

// desktopSlotAlreadyCarries reports that this reply already carries a file
// under this name.
func desktopSlotAlreadyCarries(ctx context.Context, name string) bool {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	for _, file := range slot.files {
		if strings.TrimSpace(file.FileName) == name {
			return true
		}
	}
	return false
}

// desktopDeliverySameReplyText tells the model that this message already
// carries the file.
func desktopDeliverySameReplyText(name string) string {
	return fmt.Sprintf("%s 这条消息里已经带了一个同名文件，不要再附第二份。在回复里说明它已经随这条消息发出去了。", name)
}

// desktopDeliverySameNameText tells the model what to do when the chat
// already has this file. It must not rebuild it: a rebuilt file is a
// different file under the same name.
//
// The path is not in this text on purpose. This text ends up in the
// person's chat, and a cloud path is a path the person cannot open.
func desktopDeliverySameNameText(name, path string) string {
	return fmt.Sprintf("%s 这份文件在这个聊天里已经交付过一次了。不要重新生成、也不要再交付第二份同名文件：如果人确实没收到，就在回复里说明它之前已经发过；如果人明确要再要一份，交付之前那个文件本身，不要重新生成同名的新文件。", name)
}

// noteDesktopPublishedDeliveries records the files this reply carried to the
// person. The record is durable and run-scoped: a turn continued after a
// restart must not send the same file twice, and a delivery whose reply was
// never published leaves no record and is delivered again.
func noteDesktopPublishedDeliveries(run *agentservice.Run, msg *agentservice.Message) {
	if run == nil || msg == nil {
		return
	}
	steps := currentDesktopSteps()
	ledger, ok := steps.(agentservice.DesktopDeliveryLedger)
	if !ok || ledger == nil {
		return
	}
	runID := strings.TrimSpace(run.ID)
	if runID == "" {
		return
	}
	// The reply carries the bytes, not their path. The delivery step knows
	// where the file is, so the path is taken from there: it is what lets a
	// later turn hand the same file over again.
	paths := map[string]string{}
	if arts, ok := steps.(agentservice.DesktopDeliveredArtifacts); ok {
		if found, err := arts.DesktopDeliveredArtifactPaths(runID); err == nil {
			paths = found
		}
	}
	for _, item := range msg.Attachments {
		if item.Delivery != agent.AttachmentDeliveryFile || strings.TrimSpace(item.Data) == "" {
			continue
		}
		name := strings.TrimSpace(item.FileName)
		fingerprint := fileFingerprint(item.Data)
		if rich, ok := ledger.(agentservice.DesktopDeliveryPathLedger); ok {
			// The reply carries the bytes, not their path. The delivery
			// step knows where the file is, so the path is taken from
			// there: it is what lets a later turn hand the same file
			// over again.
			path := paths[name]
			if path == "" {
				if found, ok, err := rich.DesktopDeliveryPath(runID, fingerprint); err == nil && ok {
					path = found
				}
			}
			if err := rich.RecordDesktopDeliveryPublishedPath(runID, fingerprint, name, path, run.SessionID); err != nil {
				log.Printf("[desktop-delivery] run=%s record %s: %v", runID, name, err)
			}
			continue
		}
		if err := ledger.RecordDesktopDelivery(runID, fingerprint, item.FileName); err != nil {
			log.Printf("[desktop-delivery] run=%s record %s: %v", runID, item.FileName, err)
		}
	}
}

func noteDesktopFile(ctx context.Context, name, mime string, raw []byte) error {
	return noteDesktopFileItem(ctx, name, mime, raw, "")
}

func noteDesktopFileItem(ctx context.Context, name, mime string, raw []byte, itemID string) error {
	slot := desktopShotSlotFrom(ctx)
	if slot == nil {
		// A turn the server started itself (a background-job check or
		// resume) has no reply to carry files: papers 11-12 01:09-01:11,
		// Bot 1 retried deliver with REPORT.md, a .docx and a .txt probe.
		// Watcher/resume turns have their own slot now (desktop_longjob_files.go);
		// only a caller with no reply at all lands here.
		return fmt.Errorf("desktop document could not be attached: this turn has no reply that can carry files. Do not retry deliver or probe other file types; give the file's path and its key content in your final reply instead")
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	if !desktopBoundedData(encoded, desktop.FileDeliverBase64Max) {
		return fmt.Errorf("desktop document is too large to send")
	}
	mime = strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if !desktopMIMEOK(mime) {
		return fmt.Errorf("desktop document could not be attached to this reply")
	}
	file := agent.MessageAttachment{
		Type:     "file",
		FileName: name,
		MimeType: mime,
		Data:     encoded,
		Size:     int64(len(raw)),
		Delivery: agent.AttachmentDeliveryFile,
		ItemID:   strings.TrimSpace(itemID),
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	// A second deliver used to replace the first: four snake screenshots
	// delivered one by one reached the chat as one (Nov 11). Each file is
	// kept; the same name delivered again replaces its earlier copy.
	kept := make([]agent.MessageAttachment, 0, len(slot.files)+1)
	total := len(encoded)
	for _, f := range slot.files {
		if f.FileName == name {
			continue
		}
		kept = append(kept, f)
		total += len(f.Data)
	}
	if total > desktop.FileDeliverBase64Max {
		return fmt.Errorf("desktop document is too large to send together with the %d file(s) already attached to this reply; send fewer or smaller files", len(kept))
	}
	slot.files = append(kept, file)
	return nil
}

func desktopShotData(data string) bool {
	return desktopBoundedData(data, desktopScreenshotMaxBase64)
}

func desktopBoundedData(data string, max int) bool {
	if data == "" || len(data) > max || len(data)%4 != 0 {
		return false
	}
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == '=' {
			if i < len(data)-2 {
				return false
			}
			continue
		}
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
			return false
		}
	}
	return true
}

// attachDesktopShot moves this request's screenshot onto the reply. The
// stored message is already a copy, so the image is only on the HTTP
// response. The slot is emptied either way, including when the reply has
// no message.
func attachDesktopShot(msg *agentservice.Message, slot *desktopShotSlot) int {
	if slot == nil {
		return 0
	}
	slot.mu.Lock()
	shot, ok := slot.shot, slot.ready
	slot.shot = agent.MessageAttachment{}
	slot.ready = false
	slot.mu.Unlock()
	if !ok || msg == nil || shot.Data == "" {
		return 0
	}
	if desktopMessageIsAutoPayAsk(msg) {
		return 0
	}
	// A working screenshot is display only. It is not delivery-tool evidence
	// and cannot settle the task, whatever the request text says.
	shot.Delivery = ""
	next := make([]agent.MessageAttachment, len(msg.Attachments)+1)
	copy(next, msg.Attachments)
	next[len(msg.Attachments)] = shot
	msg.Attachments = next
	return 1
}

// attachDesktopFile moves this request's documents onto the reply. The slot
// is emptied either way, including when the reply has no message.
func attachDesktopFile(msg *agentservice.Message, slot *desktopShotSlot) int {
	if slot == nil {
		return 0
	}
	slot.mu.Lock()
	files := slot.files
	slot.files = nil
	slot.mu.Unlock()
	if msg == nil {
		return 0
	}
	n := 0
	for _, file := range files {
		if file.Data == "" {
			continue
		}
		msg.Attachments = append(append([]agent.MessageAttachment(nil), msg.Attachments...), file)
		n++
	}
	return n
}

// desktopScreenshotEncode keeps the display's pixel grid. app_run clicks use
// those coordinates, so a screenshot is never scaled down. A PNG that fits
// stays a PNG. A larger one is re-encoded as JPEG at a lower quality until
// it fits the reply limit. The bool is false when the smallest full-size
// JPEG still exceeds that limit: the model can still see it, and the chat
// reply must not carry it.
func desktopScreenshotEncode(data []byte) (string, string, bool) {
	encoded := base64.StdEncoding.EncodeToString(data)
	if len(encoded) <= desktopScreenshotMaxBase64 {
		return "image/png", encoded, true
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return "", "", false
	}
	var best []byte
	for _, quality := range []int{80, 60, 45, 30, 20, 12} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			continue
		}
		if buf.Len() >= len(data) {
			continue
		}
		if best == nil || buf.Len() < len(best) {
			best = append([]byte(nil), buf.Bytes()...)
		}
		encoded = base64.StdEncoding.EncodeToString(buf.Bytes())
		if len(encoded) <= desktopScreenshotMaxBase64 {
			return "image/jpeg", encoded, true
		}
	}
	if best == nil {
		return "", "", false
	}
	return "image/jpeg", base64.StdEncoding.EncodeToString(best), false
}

// desktopLocalScreenshotRunner is set by tests.
var desktopLocalScreenshotRunner func(display string) (string, error)

// desktopLocalScreenshot captures the local desktop container (no Hub).
func desktopLocalScreenshot(display string) ([]byte, error) {
	data, _, err := desktopLocalScreenshotNamed(display, "")
	return data, err
}

// desktopLocalScreenshotNamed captures the display. A file name copies the PNG
// to /home/desktop/Desktop inside the same command. The test runner does not execute
// that copy, so a name then returns no path.
func desktopLocalScreenshotNamed(display, name string) ([]byte, string, error) {
	if !desktop.ValidDisplay(display) {
		return nil, "", fmt.Errorf("desktop display is invalid")
	}
	script, err := desktop.ScreenshotScriptFor(name)
	if err != nil {
		return nil, "", err
	}
	var out string
	if desktopLocalScreenshotRunner != nil {
		text, err := desktopLocalScreenshotRunner(display)
		if err != nil {
			return nil, "", err
		}
		out = text
	} else {
		raw, err := exec.Command("docker", "exec", "-e", "DISPLAY="+display, desktopContainerName(), "sh", "-c", script).Output()
		if err != nil {
			return nil, "", fmt.Errorf("desktop screenshot failed: %s", err.Error())
		}
		out = string(raw)
	}
	data, err := desktop.DecodeScreenshot(out)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(name) == "" || desktopLocalScreenshotRunner != nil {
		return data, "", nil
	}
	return data, desktop.DesktopShotPath(name), nil
}

func desktopAppSteps(raw any) ([][]string, error) {
	if raw == nil {
		return nil, fmt.Errorf("desktop app_run requires steps")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var loose []struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		Text   string `json:"text"`
		Key    string `json:"key"`
		X      any    `json:"x"`
		Y      any    `json:"y"`
	}
	if err := json.Unmarshal(encoded, &loose); err != nil {
		return nil, fmt.Errorf("desktop app steps must be an array")
	}
	if len(loose) == 0 || len(loose) > desktopMaxBatchSteps() {
		return nil, fmt.Errorf("desktop app_run accepts 1 to %d steps", desktopMaxBatchSteps())
	}
	steps := make([][]string, 0, len(loose))
	for _, step := range loose {
		switch strings.ToLower(strings.TrimSpace(step.Action)) {
		case "focus":
			name := strings.TrimSpace(step.Name)
			if name == "" || strings.ContainsAny(name, "\r\n") {
				return nil, fmt.Errorf("desktop app focus requires a window name")
			}
			// --sync returns only after the window manager has focused this
			// window. The following type is a separate xdotool call.
			steps = append(steps, []string{"search", "--onlyvisible", "--name", name, "windowactivate", "--sync"})
		case "type":
			text, textErr := desktopTypeText(step.Text)
			if textErr != nil {
				return nil, textErr
			}
			// The text stays one argument. expandTypeStep adds --args and
			// "--", and puts key Return in that same call, when it runs.
			steps = append(steps, []string{"type", "--delay", "20", text})
		case "key":
			key := strings.TrimSpace(step.Key)
			if !desktopKeyPattern.MatchString(key) {
				return nil, fmt.Errorf("desktop app key %q is not allowed", key)
			}
			steps = append(steps, []string{"key", key})
		case "click":
			if !desktopCoordPresent(step.X) || !desktopCoordPresent(step.Y) {
				return nil, fmt.Errorf("desktop app click requires x and y")
			}
			x, xOK := desktopCoord(step.X)
			y, yOK := desktopCoord(step.Y)
			if !xOK || !yOK {
				return nil, fmt.Errorf("desktop app click coordinate is outside 0..%d", desktopClickMax)
			}
			steps = append(steps, []string{"mousemove", "--sync", strconv.Itoa(x), strconv.Itoa(y), "click", "1"})
		default:
			return nil, fmt.Errorf("desktop app step %q is not allowed", step.Action)
		}
	}
	return steps, nil
}

func desktopAppArgv(steps [][]string) []string {
	var argv []string
	for _, step := range steps {
		argv = append(argv, step...)
	}
	return argv
}

var desktopKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,40}$`)

// desktopClickMax is the farthest pixel app_run click accepts. A 4K desktop
// and a side-by-side pair of them stay inside it. A larger number is not a
// coordinate the screenshot can show.
const desktopClickMax = 16384

func desktopCoordPresent(value any) bool {
	if value == nil {
		return false
	}
	text, ok := value.(string)
	return !ok || strings.TrimSpace(text) != ""
}

func desktopCoord(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return desktopCoordFloat(typed)
	case string:
		text := strings.TrimSpace(typed)
		if n, err := strconv.Atoi(text); err == nil {
			return desktopCoordInt(n)
		}
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return 0, false
		}
		return desktopCoordFloat(parsed)
	default:
		return 0, false
	}
}

func desktopCoordFloat(value float64) (int, bool) {
	if value < 0 || value > desktopClickMax {
		return 0, false
	}
	return int(value), true
}

func desktopCoordInt(value int) (int, bool) {
	if value < 0 || value > desktopClickMax {
		return 0, false
	}
	return value, true
}

func desktopContainerName() string {
	if name := strings.TrimSpace(os.Getenv(desktopContainerEnv)); name != "" {
		return name
	}
	return "maclaw-gui"
}

var desktopAppRunner func(display string, args ...string) (string, error)

func installDesktopPackages(ctx context.Context, scope agentruntime.Scope, packages []string) (string, error) {
	if desktopRemoteInstall != nil {
		return desktopRemoteInstall(ctx, scope.TenantID, scope.UserID, packages)
	}
	if client := desktopHubClientFromEnv(); client != nil {
		return client.Install(ctx, scope.TenantID, scope.UserID, packages)
	}
	if err := refuseLocalDesktop(ctx); err != nil {
		return "", err
	}
	return desktopInstallCommand(ctx, packages)
}

// desktopInstallRunner is set by tests. Production runs apt-get in the local
// desktop container when Hub is not configured.
var desktopInstallRunner func(ctx context.Context, packages []string) (string, error)

func desktopInstallCommand(ctx context.Context, packages []string) (string, error) {
	if desktopInstallRunner != nil {
		return desktopInstallRunner(ctx, packages)
	}
	ctx, cancel := desktop.BoundInstall(ctx)
	defer cancel()
	container := desktopContainerName()
	// The session ensure starts apt-mirror in the background before that
	// process takes the lock. Wait configures the sources.
	// A wait failure still falls through.
	wait := exec.CommandContext(ctx, "docker", desktop.AptMirrorWaitArgs(container)...)
	_, _ = wait.CombinedOutput()
	if stop := desktop.InstallStopError(ctx); stop != nil {
		return "", stop
	}
	text, err := desktop.RunPackageInstall(ctx, func(args []string) (string, error) {
		cmd := exec.CommandContext(ctx, "docker", args...)
		raw, runErr := cmd.CombinedOutput()
		return strings.TrimSpace(string(raw)), runErr
	}, container, packages)
	if err != nil {
		if stop := desktop.InstallStopError(ctx); stop != nil {
			return "", stop
		}
		reason := desktop.AptFailureText(text, err)
		return reason, fmt.Errorf("desktop install failed: %s", reason)
	}
	return "installed: " + strings.Join(packages, " ") + "\n" + text, nil
}

// desktopOpenRunner is set by tests. Production starts the program in the
// local desktop container when Hub is not configured.
var desktopOpenRunner func(ctx context.Context, display, program string, args []string) (string, error)

func desktopOpenCommand(ctx context.Context, display, program string, args []string) (string, error) {
	if desktopOpenRunner != nil {
		return desktopOpenRunner(ctx, display, program, args)
	}
	argv, err := desktop.OpenExecArgs(desktopContainerName(), display, program, args)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "docker", argv...)
	out, runErr := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if runErr != nil {
		return text, fmt.Errorf("%s", desktop.OpenFailureText(program, text, runErr))
	}
	if text == "" {
		return desktop.OpenedText(program), nil
	}
	return text, nil
}

func desktopAppCommand(display string, args ...string) (string, error) {
	if desktopAppRunner != nil {
		return desktopAppRunner(display, args...)
	}
	if len(args) == 0 {
		return "", fmt.Errorf("desktop app command is empty")
	}
	if !desktop.ValidDisplay(display) {
		return "", fmt.Errorf("desktop display is invalid")
	}
	cmd := exec.Command("docker", append([]string{"exec", "-e", "DISPLAY=" + display, desktopContainerName(), "xdotool"}, args...)...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, fmt.Errorf("desktop app command failed: %s", text)
	}
	return text, nil
}

func ensureUserDesktop(userKey string) (desktopEndpoint, error) {
	if !desktop.ValidUserKey(userKey) {
		return desktopEndpoint{}, fmt.Errorf("desktop user is invalid")
	}
	cmd := exec.Command("docker", "exec", desktopContainerName(), "python3", "/desktop_supervisor.py", "ensure", userKey)
	out, err := cmd.CombinedOutput()
	payload, parseErr := desktop.ParseEnsure(string(out))
	if err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return desktopEndpoint{}, fmt.Errorf("desktop for this user is unavailable: %s", detail)
	}
	if parseErr != nil {
		return desktopEndpoint{}, parseErr
	}
	ip, err := desktopContainerIP()
	if err != nil {
		return desktopEndpoint{}, err
	}
	// The supervisor's CDP gate requires this bearer token; it travels as URL
	// userinfo and the browser client turns it into an Authorization header.
	cdp := "http://" + ip + ":" + strconv.Itoa(payload.CDPPort)
	if payload.Token != "" {
		cdp = "http://desktop:" + payload.Token + "@" + ip + ":" + strconv.Itoa(payload.CDPPort)
	}
	return desktopEndpoint{CDP: cdp, Display: payload.Display}, nil
}

func desktopContainerIP() (string, error) {
	cmd := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", desktopContainerName())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("desktop container address is unavailable")
	}
	for _, field := range strings.Fields(string(out)) {
		if desktopIPv4Pattern.MatchString(field) {
			return field, nil
		}
	}
	return "", fmt.Errorf("desktop container address is unavailable")
}

var desktopIPv4Pattern = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,3}){3}$`)

// desktopBatchStepActions may run inside one plan call. Each step goes through the
// normal InvokeTool path (guards, coach, step records).
var desktopBatchStepActions = map[string]bool{"upload": true, "script": true, "rich_fill": true, "navigate": true, "probe": true, "click": true, "type": true, "press": true, "wait": true, "clipboard_set": true}

const desktopPlanMaxSteps = 12

// invokePlan runs a planned browser sequence in one model step: observe once,
// act in one shot, read back once. Only CDP, page scripts and real OS input
// are used (the browser is stock Chromium).
func (m desktopRuntimeModule) invokePlan(ctx context.Context, request agentruntime.TurnRequest, name string, args map[string]any) (string, error) {
	raw, _ := args["plan"].([]any)
	if raw == nil {
		raw, _ = args["steps"].([]any)
	}
	if len(raw) == 0 || len(raw) > desktopPlanMaxSteps {
		return "", fmt.Errorf("plan needs 1 to %d steps, each {action:..., ...}", desktopPlanMaxSteps)
	}
	var lines []string
	last := ""
	for i, item := range raw {
		step, ok := item.(map[string]any)
		if !ok {
			return "", fmt.Errorf("plan step %d is not an object", i+1)
		}
		act := strings.ToLower(strings.TrimSpace(desktopArg(step, "action")))
		if !desktopBatchStepActions[act] {
			return "", fmt.Errorf("plan step %d: action %q is not allowed in a plan (use script, rich_fill, navigate, probe, click, type, press, wait, clipboard_set)", i+1, act)
		}
		out, err := m.InvokeTool(ctx, request, name, step)
		if err != nil {
			lines = append(lines, fmt.Sprintf("%d. %s: FAILED: %v", i+1, act, err))
			return strings.Join(lines, "\n") + fmt.Sprintf("\nplan stopped at step %d of %d; steps before it are done — fix only that step, then continue with the rest.", i+1, len(raw)), nil
		}
		lines = append(lines, fmt.Sprintf("%d. %s: ok: %s", i+1, act, desktopPlanSummary(out)))
		last = out
	}
	settle := ""
	if lastAct := strings.ToLower(strings.TrimSpace(desktopArg(raw[len(raw)-1].(map[string]any), "action"))); lastAct == "script" || lastAct == "click" || lastAct == "press" {
		// The last step often submits a form and the page moves on its own.
		// Report where the page settled so the model does not spend a
		// wait/probe call (or fail a "screen changed" wait) to learn it.
		if out, err := m.InvokeTool(ctx, request, name, map[string]any{"action": "script", "script": desktopPlanSettleScript}); err == nil {
			settle = "\npage after plan: " + desktopPlanSummary(out)
		}
	}
	return strings.Join(lines, "\n") + fmt.Sprintf("\nplan done (%d steps). Last step result:\n%s", len(raw), last) + settle, nil
}

// desktopPlanSettleScript waits briefly for a navigation the plan started,
// then reports the page it landed on.
const desktopPlanSettleScript = `const u0=location.href; for (let i=0;i<10;i++){ await new Promise(r=>setTimeout(r,300)); if (location.href!==u0) break; } await new Promise(r=>setTimeout(r,500)); return 'url '+location.href+' ; title '+document.title`

func desktopPlanSummary(out string) string {
	out = strings.Join(strings.Fields(out), " ")
	if i := strings.Index(out, " Open browser pages"); i > 0 {
		out = out[:i]
	}
	if r := []rune(out); len(r) > 300 {
		out = string(r[:300]) + "…"
	}
	return out
}

// desktopTaskRequestText is the person's ask. After a restart or on a
// continuation turn ("确认发布", "重试", "继续"), it resolves back to the
// session's active publish request so multi-site specs and recovery lineage
// stay intact across turns.
func desktopTaskRequestText(request agentruntime.TurnRequest) string {
	return desktopTaskSpecForTurn(request)
}

func desktopMessageText(request agentruntime.TurnRequest) string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return input.Message.Content
	case *agentservice.ExecuteRequest:
		if input != nil {
			return input.Message.Content
		}
	}
	return ""
}

func desktopScriptErrIsNavigation(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "inspected target navigated") || strings.Contains(m, "execution context was destroyed") || strings.Contains(m, "cannot find context with specified id")
}

func desktopTurnTask(request agentruntime.TurnRequest) string {
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		return input.Message.Content
	case *agentservice.ExecuteRequest:
		if input != nil {
			return input.Message.Content
		}
	}
	return ""
}

// desktopRaiseFileDialog: a browser's native file chooser is a separate
// window that is often not the focused one (XHS-3: Chromium stayed active,
// so the password read of the page refused the path as a password). When
// such a dialog is open and this app_run types, raise it first; the
// class+title rule then knows the text goes to a file dialog, not a page.
func desktopRaiseFileDialog(run func(...string) (string, error)) bool {
	if run == nil {
		return false
	}
	out, err := run("search", "--onlyvisible", "--name", desktopFileDialogSearchPattern)
	if err != nil {
		return false
	}
	for _, id := range strings.Fields(out) {
		if _, convErr := strconv.ParseUint(id, 10, 64); convErr == nil {
			_, aerr := run("windowactivate", "--sync", id)
			return aerr == nil
		}
	}
	return false
}

const desktopFileDialogSearchPattern = `^(Open|Open Files?|Save|Save Files?|Save As|Select Files?|Choose Files?|File Upload|Upload Files?|打开|打开文件|保存|保存文件|另存为|选择文件|上传文件)$`

// desktopMaxTabs bounds the open pages: every run opens a few, and a browser
// with a dozen heavy editor tabs hangs (XHS-22 ended on a blank tab with 12
// open). Closing a tab keeps cookies and logins.
const desktopMaxTabs = 6

var desktopCloseTab = func(addr, id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return browser.CloseTargetHTTP(ctx, addr, id)
}

// trimDesktopTabs closes the oldest pages beyond desktopMaxTabs, never the
// attached one. DevTools lists the most recently used pages first.
func trimDesktopTabs(addr, attachedID string, targets []browser.TargetInfo) []browser.TargetInfo {
	pages := 0
	out := make([]browser.TargetInfo, 0, len(targets))
	for _, t := range targets {
		if t.Type != "page" || strings.TrimSpace(t.ID) == "" {
			out = append(out, t)
			continue
		}
		pages++
		if pages > desktopMaxTabs && t.ID != attachedID {
			if err := desktopCloseTab(addr, t.ID); err == nil {
				log.Printf("[desktop] closed extra tab %s (%d open > %d)", desktopPageLocation(t.URL), pages, desktopMaxTabs)
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// desktopStylePrompt is the bot's character (the owner's SOUL and MEMORY
// carried in the turn's metadata, or the default) and the named style
// parts with the owner's overrides. "" when MACLAW_STYLE_LAYER=off.
func desktopStylePrompt(request agentruntime.TurnRequest, ids ...promptparts.ID) string {
	st := promptparts.StyleFromMeta(desktopMessageMeta(request))
	return st.Character() + promptparts.Render(st.Overrides(), ids...)
}

// desktopTurnCarriesStyle reports whether this turn brings a personality.
//
// A turn with no soul and no memory has nothing to say about who the bot is,
// so the default character is not forced onto it.
func desktopTurnCarriesStyle(request agentruntime.TurnRequest) bool {
	meta := desktopMessageMeta(request)
	return meta[promptparts.MetaSoul] != "" || meta[promptparts.MetaMemory] != "" || meta[promptparts.MetaParts] != ""
}

// desktopWakeLabelAfter is how long a wake may take before the row says so.
var desktopWakeLabelAfter = 3 * time.Second

// desktopWakeForStep is the one place a step wakes the computer: the row
// reads 正在唤醒电脑 while it starts, and a failure comes back in words the
// bot can pass on (the raw cause stays in the log).
func desktopWakeForStep(ctx context.Context, scope agentruntime.Scope, userKey string) (desktopEndpoint, error) {
	// The row says 正在唤醒电脑 only when the computer is really slow to
	// answer: a session that is already open returns at once, and showing
	// the wake label for it left 「正在唤醒电脑」 on a bot whose live screen
	// was already streaming (papers 11-11 21:56, three bots of one owner
	// queueing on the gate below). The step's own label comes back after.
	prev := loadDesktopActivity(scope.RunID)
	labelled := make(chan struct{})
	label := func() {
		setDesktopActivity(scope.RunID, "正在唤醒电脑")
		close(labelled)
	}
	var timer *time.Timer
	if desktopWakeLabelAfter <= 0 {
		label()
	} else {
		timer = time.AfterFunc(desktopWakeLabelAfter, label)
	}
	// Same gate the run admission holds: a wake never races a stop that is
	// still writing the website login.
	owner := desktopOwner(scope)
	gate := desktopUserGate(desktopRunKey(owner.TenantID, owner.UserID))
	gate.Lock()
	endpoint, err := desktopSession(ctx, scope, userKey)
	gate.Unlock()
	if timer == nil || !timer.Stop() {
		<-labelled
		if prev == "" || prev == "正在唤醒电脑" {
			prev = desktopActivityThinking
		}
		setDesktopActivity(scope.RunID, prev)
	}
	if err != nil {
		log.Printf("[desktop] wake failed run=%s: %v", scope.RunID, err)
		return desktopEndpoint{}, desktopWakeError{cause: err}
	}
	return endpoint, nil
}

type desktopWakeError struct{ cause error }

func (e desktopWakeError) Error() string {
	// A missing binding or an unconfigured Hub is not a power failure: the
	// caller still needs that sentence. A machine that did not wake is a
	// system fault. The raw cause stays in the log from desktopWakeForStep.
	if e.cause != nil && !machineWakeFailure(e.cause) {
		return e.cause.Error()
	}
	return desktopbot.WakeSystemFault
}

func machineWakeFailure(err error) bool {
	return desktopbot.IsDesktopAsleep(err) || desktopbot.IsWaking(err)
}

func (e desktopWakeError) Unwrap() error { return e.cause }

// desktopRoundAwake returns this round's endpoint only when a step already
// woke the computer; it never wakes it.
func desktopRoundAwake(scope agentruntime.Scope) (desktopEndpoint, bool) {
	value, ok := desktopRoundWakes.Load(strings.TrimSpace(scope.RunID))
	if !ok {
		return desktopEndpoint{}, false
	}
	wake, _ := value.(*desktopRoundWake)
	if wake == nil {
		return desktopEndpoint{}, false
	}
	wake.mu.Lock()
	defer wake.mu.Unlock()
	return wake.endpoint, wake.have
}
