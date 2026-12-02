package main

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
)

// desktopReadCheckoutPage is the live page. Tests replace it.
var desktopReadCheckoutPage = func(session *browser.BrowserAgentSession) browser.CheckoutPage {
	if session == nil {
		return browser.CheckoutPage{}
	}
	return session.ReadCheckoutPage()
}

// desktopCheckoutElementAt is the control under a coordinate click.
// Tests replace it. Production asks the browser, then the same screen
// text a publish click already reads.
var desktopCheckoutElementAt = func(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display string, x, y float64) (string, string) {
	if session != nil {
		if name, text := session.ReadCheckoutElement(x, y); name != "" || text != "" {
			return name, text
		}
	}
	return desktopCheckoutOCR(ctx, scope, display, x, y)
}

// desktopCheckoutOwner is the confirmation capability owner. It is the
// person rather than the bot's ::desk::bot suffix, but an isolated bot also
// binds the capability to its own instance: two bots for the same person must
// not be able to spend one another's payment approval.
func desktopCheckoutOwner(scope agentruntime.Scope) string {
	tenantID := strings.TrimSpace(scope.TenantID)
	userID := desktopOwnerUserID(scope.UserID)
	owner := ""
	switch {
	case tenantID == "" && userID == "":
		return ""
	case tenantID == "":
		owner = userID
	case userID == "":
		owner = tenantID
	default:
		owner = tenantID + ":" + userID
	}
	if desktopIsolatedBot(scope) {
		return browser.CheckoutOwnerForInstance(owner, scope.InstanceID)
	}
	return owner
}

// desktopHoldCheckout stops a click, an Enter, or an app step whose target
// is an order-submit or payment commit until the person has confirmed.
// The same decision covers every action type, so picking app_run instead of
// click does not skip it.
func desktopHoldCheckout(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display, action string, args map[string]any) (desktopCheckoutApproval, bool) {
	return desktopHoldCheckoutForExecution(ctx, scope, session, display, action, args, true)
}

// desktopHoldCheckoutForExecution is the checkout gate. browserExecution is
// true only when the action will be executed through BrowserAgentSession's
// own guarded methods; OS-level desktop input must not leave a live browser
// permit behind after the gate spends the person's approval.
func desktopHoldCheckoutForExecution(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display, action string, args map[string]any, browserExecution bool) (desktopCheckoutApproval, bool) {
	page := desktopReadCheckoutPage(session)
	targets := desktopCheckoutTargets(ctx, scope, session, display, action, args, page)
	if len(targets) == 0 {
		return desktopCheckoutApproval{}, false
	}
	pre := browser.PreselectedCartItems(scope.RunID, page.Selected)
	owner := desktopCheckoutOwner(scope)
	// Amount binding uses visible page text only. URLs and focused-control
	// names carry ids and versions that are numbers but not prices.
	pageText := strings.TrimSpace(page.Context)
	for _, target := range targets {
		if browser.IsCartAdd(target.Name, target.Text) {
			browser.NoteRunCartAdd(scope.RunID, browser.CartItemFrom(page.Context, firstCheckoutLabel(target)))
		}
		if !target.Commits() {
			continue
		}
		if desktopPaymentCommitCanceled(scope) {
			return newDesktopCheckoutApproval(target, pre, pageText), true
		}
		if err := desktopCompositeCheckoutRefusal(action, args); err != nil {
			return desktopCheckoutApproval{Refusal: err}, true
		}
		if browser.CheckoutReady(owner, pageText) {
			approvalHash := desktopPaymentApprovalHash(scope)
			approvalID := desktopPaymentApprovalID(scope)
			if approvalHash == "" || approvalID == "" {
				// A confirmation without this episode's question fingerprint and
				// one-time ticket is legacy ambiguity, not a payment capability.
				// Do not spend it; ask a fresh informed question instead.
				return newDesktopCheckoutApproval(target, pre, pageText), true
			}
			var err error
			if session != nil && browserExecution {
				err = session.TakeCheckoutConfirmationForExecution(pageText, approvalHash, approvalID)
			} else {
				err = browser.TakeCheckoutConfirmationForApproval(owner, pageText, approvalHash, approvalID)
			}
			if err != nil {
				return newDesktopCheckoutApproval(target, pre, pageText), true
			}
			// The commit goes through in this run: an order-success page from
			// here on can be this run's own evidence instead of history it
			// merely walked into. The typed amount confirmation is also the
			// payment episode's transition into verification.
			browser.NoteRunCheckoutCommit(scope.RunID)
			desktopMarkPaymentCommitAuthorized(scope)
			return desktopCheckoutApproval{}, false
		}
		return newDesktopCheckoutApproval(target, pre, pageText), true
	}
	return desktopCheckoutApproval{}, false
}

func firstCheckoutLabel(target browser.CheckoutTarget) string {
	label := strings.TrimSpace(target.Name)
	if label == "" {
		label = strings.TrimSpace(target.Text)
	}
	return label
}

type desktopCheckoutApproval struct {
	Question string
	Options  []string
	Refusal  error
}

func newDesktopCheckoutApproval(target browser.CheckoutTarget, preselected []string, pageText string) desktopCheckoutApproval {
	return desktopCheckoutApproval{
		Question: browser.CheckoutConfirmQuestionForPage(firstCheckoutLabel(target), preselected, pageText),
		Options:  browser.CheckoutConfirmOptions(pageText),
	}
}

func desktopCheckoutPause(scope agentruntime.Scope, approval desktopCheckoutApproval) (string, error) {
	if approval.Refusal != nil {
		return "", approval.Refusal
	}
	if desktopPaymentCommitCanceled(scope) {
		desktopNoteRunBlocker(scope.RunID, "payment_canceled")
		return "", errDesktopCheckoutCanceled
	}
	if desktopUnattended(scope.InstanceID) {
		return "", errDesktopCheckoutUnattended
	}
	approvalID := browser.IssueCheckoutApprovalID(approval.Question)
	if approvalID == "" {
		return "", errDesktopCheckoutApprovalUnavailable
	}
	desktopRestartPaymentEpisode(scope)
	desktopNotePaymentApproval(scope, approval.Question, approvalID)
	// A typed amount confirmation is not a desktop takeover. Reserve the page
	// so no sibling bot can switch it, but leave keyboard control with the bot;
	// the person is only answering the authorization question in chat.
	noteDesktopHold(scope.TenantID, scope.UserID, scope.InstanceID)
	noteDesktopResume(scope)
	desktopNoteRunBlocker(scope.RunID, "payment_authorization")
	inputType := "text"
	if len(approval.Options) > 0 {
		inputType = "choice"
	}
	return agent.AskUserResultMarker(&agent.AskUserRequest{
		Question:  approval.Question,
		Context:   browser.CheckoutApprovalContext(approvalID),
		InputType: inputType,
		Options:   approval.Options,
	}), nil
}

type checkoutErr string

func (e checkoutErr) Error() string { return string(e) }

var errDesktopCheckoutApprovalUnavailable = checkoutErr("支付确认票据生成失败，已停止。请重试；系统不会在没有一次性票据时降级成裸金额授权。")

var errDesktopCheckoutUnattended = checkoutErr("这次是自动任务，没有人在对话里确认下单或付款。")
var errDesktopCheckoutCanceled = checkoutErr("用户已经明确取消这笔支付。不要继续提交订单或付款，直接报告已取消。")
var errDesktopCheckoutComposite = checkoutErr("已在下单/支付前停下：支付提交必须是一个可核验的单步动作。请把脚本或批量步骤拆开，先完成其他页面修改并重新核对，最后用单独的 click 或 keypress 提交。")

// desktopCompositeCheckoutRefusal refuses a payment commit hidden inside a
// composite action. A batch can mutate the order before the pay click, while a
// page script is arbitrary code; neither is the single inspectable action the
// person approved. Read-only verification can still be batched after the
// commit in a later, separate action.
func desktopCompositeCheckoutRefusal(action string, args map[string]any) error {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "type":
		raw, _ := args["text"].(string)
		if strings.Trim(raw, "\r\n") != "" {
			return errDesktopCheckoutComposite
		}
		return nil
	case "script", "skill_run":
		return errDesktopCheckoutComposite
	case "task_run":
		steps, err := desktopBrowserSteps(args["steps"])
		if err != nil || len(steps) != 1 {
			return errDesktopCheckoutComposite
		}
		switch strings.ToLower(strings.TrimSpace(steps[0].Action)) {
		case "click", "press":
			return nil
		}
		return errDesktopCheckoutComposite
	case "app_run", "computer":
		raw := args["steps"]
		if strings.EqualFold(action, "computer") {
			raw = desktopComputerActions(args)
		}
		steps, err := computeruse.ParseSteps(raw)
		if err != nil || len(steps) != 1 {
			return errDesktopCheckoutComposite
		}
		switch steps[0].Kind {
		case "click", "mouse_down":
			return nil
		case "key", "hold_key":
			if len(steps[0].Keys) == 1 {
				return nil
			}
		}
		return errDesktopCheckoutComposite
	}
	return nil
}

func desktopCheckoutTargets(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display, action string, args map[string]any, page browser.CheckoutPage) []browser.CheckoutTarget {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "click":
		return []browser.CheckoutTarget{desktopClickTarget(session, args, page)}
	case "press":
		return []browser.CheckoutTarget{{
			Name: page.Focused, Context: page.Context, URL: page.URL,
			Key: desktopArg(args, "key"), Submits: true,
		}}
	case "type":
		raw, _ := args["text"].(string)
		if !strings.ContainsAny(raw, "\r\n") {
			return nil
		}
		return []browser.CheckoutTarget{{
			Name: page.Focused, Context: page.Context, URL: page.URL,
			Key: "Return", Submits: true,
		}}
	case "script", "skill_run":
		script := desktopArg(args, "script")
		if script == "" {
			script = desktopArg(args, "name")
		}
		return []browser.CheckoutTarget{{Name: "页面脚本", Text: script, Context: page.Context, URL: page.URL, Submits: true}}
	case "navigate":
		// Typing an order-submit or cashier URL into navigate commits the
		// order without ever touching its button — JD's getOrderInfo.action
		// is the same endpoint the 提交订单 click posts to.
		if target, ok := browser.CheckoutCommitTarget(desktopArg(args, "url")); ok {
			return []browser.CheckoutTarget{target}
		}
		return nil
	case "task_run":
		return desktopTaskCheckoutTargets(session, args["steps"], page)
	case "app_run", "computer":
		raw := args["steps"]
		if action == "computer" {
			raw = desktopComputerActions(args)
		}
		return desktopAppCheckoutTargets(ctx, scope, session, display, raw, page)
	default:
		return nil
	}
}

func desktopClickTarget(session *browser.BrowserAgentSession, args map[string]any, page browser.CheckoutPage) browser.CheckoutTarget {
	text := desktopArg(args, "text")
	name := text
	role := ""
	if session != nil {
		if ref, err := session.ResolveRef(desktopArg(args, "snapshot_id"), desktopArg(args, "ref")); err == nil && ref != nil {
			if strings.TrimSpace(ref.Name) != "" {
				name = ref.Name
			}
			if strings.TrimSpace(ref.Text) != "" {
				text = ref.Text
			}
			role = ref.Role
		}
	}
	return browser.CheckoutTarget{
		Name: name, Text: text, Role: role,
		Context: page.Context, URL: page.URL, Submits: true,
	}
}

func desktopTaskCheckoutTargets(session *browser.BrowserAgentSession, raw any, page browser.CheckoutPage) []browser.CheckoutTarget {
	steps, err := desktopBrowserSteps(raw)
	if err != nil {
		return nil
	}
	var out []browser.CheckoutTarget
	for _, step := range steps {
		switch strings.ToLower(strings.TrimSpace(step.Action)) {
		case "click":
			target := desktopClickTarget(session, map[string]any{
				"text": step.Params["text"], "ref": step.Params["ref"], "snapshot_id": step.Params["snapshot_id"],
			}, page)
			if strings.TrimSpace(target.Name) == "" {
				target.Name = strings.TrimSpace(step.Params["name"])
			}
			out = append(out, target)
		case "press":
			key := step.Params["key"]
			if key == "" {
				key = step.Params["text"]
			}
			out = append(out, browser.CheckoutTarget{
				Name: page.Focused, Context: page.Context, URL: page.URL, Key: key, Submits: true,
			})
		case "type":
			if strings.ContainsAny(step.Params["text"], "\r\n") {
				out = append(out, browser.CheckoutTarget{
					Name: page.Focused, Context: page.Context, URL: page.URL, Key: "Return", Submits: true,
				})
			}
		}
	}
	return out
}

func desktopAppCheckoutTargets(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display string, raw any, page browser.CheckoutPage) []browser.CheckoutTarget {
	steps, err := computeruse.ParseSteps(raw)
	if err != nil {
		return nil
	}
	var out []browser.CheckoutTarget
	for _, step := range steps {
		switch step.Kind {
		case "click", "mouse_down":
			name, text := step.Name, step.Text
			if step.HasXY {
				if hitName, hitText := desktopCheckoutElementAt(ctx, scope, session, display, step.X, step.Y); hitName != "" || hitText != "" {
					name, text = hitName, hitText
				}
			}
			out = append(out, browser.CheckoutTarget{
				Name: name, Text: text, Context: page.Context, URL: page.URL, Submits: true,
			})
		case "key", "hold_key":
			for _, key := range step.Keys {
				out = append(out, browser.CheckoutTarget{
					Name: page.Focused, Context: page.Context, URL: page.URL, Key: key, Submits: true,
				})
			}
		case "type":
			// A type step in app_run sends the line and then Enter.
			out = append(out, browser.CheckoutTarget{
				Name: page.Focused, Context: page.Context, URL: page.URL, Key: "Return", Submits: true,
			})
		}
	}
	return out
}

// desktopCheckoutOCR reads the visible words under a coordinate click when
// the browser has no element there. The same screen read backs the publish
// guard. A missing reader means the point is not a labeled control.
func desktopCheckoutOCR(ctx context.Context, scope agentruntime.Scope, display string, x, y float64) (string, string) {
	if desktopOCRLines == nil {
		return "", ""
	}
	frame := desktopFrameFor(scope)
	_, opts := frame.get()
	shot, err := desktopGroundShot(ctx, scope, display, opts)
	if err != nil || len(shot.Data) == 0 {
		return "", ""
	}
	scale := shot.Scale
	if scale <= 0 {
		scale = 1
	}
	for _, p := range [][2]float64{{x, y}, {x * scale, y * scale}} {
		for _, line := range desktopOCRLines(ctx, shot.Data) {
			b := line.BBox
			if p[0] >= float64(b[0]-6) && p[0] <= float64(b[0]+b[2]+6) && p[1] >= float64(b[1]-6) && p[1] <= float64(b[1]+b[3]+6) {
				if strings.TrimSpace(line.Text) != "" {
					return line.Text, line.Text
				}
			}
		}
	}
	return "", ""
}

// desktopOrderSnapshots keeps the freshest order-page readback of a run that
// committed a payment itself, captured mechanically while the run was still
// operating the desktop. The finish path renders it even when the model never
// thought of summarizing: paying is a fact of the run, not of the model's
// memory. Site-agnostic: whatever ShopReadback could parse is what renders.
var desktopOrderSnapshots sync.Map // run id -> browser.ShopReadback

// desktopNoteOrderReadback keeps the structured action=shop_readback result.
// The model-facing JSON serialization is not reparsed as evidence: a script
// can print the same shape, but only this host call proves the browser was
// actually read.
func desktopNoteOrderReadback(scope agentruntime.Scope, rb browser.ShopReadback) {
	if !browser.RunHasCheckoutCommit(scope.RunID) || !desktopShopSnapshotUseful(rb) {
		return
	}
	desktopOrderSnapshots.Store(strings.TrimSpace(scope.RunID), rb)
}

func desktopNoteOrderSnapshot(scope agentruntime.Scope, session *browser.BrowserAgentSession, text string) {
	if !browser.RunHasCheckoutCommit(scope.RunID) {
		return
	}
	if !strings.Contains(text, "order_success") || session == nil {
		return
	}
	live, err := session.ShopReadback()
	if err != nil {
		return
	}
	desktopOrderSnapshots.Store(strings.TrimSpace(scope.RunID), live)
}

func desktopShopSnapshotUseful(rb browser.ShopReadback) bool {
	return strings.TrimSpace(rb.PaymentStatus) != "" || strings.TrimSpace(rb.Address) != "" || strings.TrimSpace(rb.Total) != "" || len(rb.OrderIDs) > 0 || len(rb.Lines) > 0
}

func desktopOrderSnapshotClear(runID string) {
	desktopOrderSnapshots.Delete(strings.TrimSpace(runID))
}

// desktopOrderSummaryFor renders the captured readback as a compact Markdown
// table for the person. Empty when nothing was captured.
func desktopOrderSummaryFor(runID string) string {
	v, ok := desktopOrderSnapshots.Load(strings.TrimSpace(runID))
	if !ok {
		return ""
	}
	rb := v.(browser.ShopReadback)
	var b strings.Builder
	b.WriteString("\n订单核对：\n| 项目 | 内容 |\n| --- | --- |\n")
	if len(rb.OrderIDs) > 0 {
		b.WriteString("| 订单号 | " + strings.Join(rb.OrderIDs, "、") + " |\n")
	}
	if strings.TrimSpace(rb.PaymentStatus) != "" {
		b.WriteString("| 状态 | " + strings.TrimSpace(rb.PaymentStatus) + " |\n")
	}
	if strings.TrimSpace(rb.Address) != "" {
		b.WriteString("| 收货地址 | " + strings.TrimSpace(rb.Address) + " |\n")
	}
	for _, line := range rb.Lines {
		row := strings.TrimSpace(line.Title)
		if row == "" {
			continue
		}
		if line.Qty > 0 {
			row += " ×" + strconv.Itoa(line.Qty)
		}
		if line.Price != "" {
			row += " " + line.Price
		}
		b.WriteString("| 商品 | " + row + " |\n")
	}
	if strings.TrimSpace(rb.Total) != "" {
		b.WriteString("| 总额 | " + strings.TrimSpace(rb.Total) + " |\n")
	}
	for _, tr := range rb.Tracking {
		if strings.TrimSpace(tr.Number) != "" {
			b.WriteString("| 物流 | " + strings.TrimSpace(tr.Number) + " |\n")
		}
	}
	return b.String()
}
