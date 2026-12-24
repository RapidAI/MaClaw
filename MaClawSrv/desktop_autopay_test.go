package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

func TestDesktopPayVaultEncryptRetentionAndBurn(t *testing.T) {
	dir := t.TempDir()
	oldDir := desktopPayVaultDir
	oldNow := payVaultNow
	desktopPayVaultDir = dir
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	payVaultNow = func() time.Time { return now }
	t.Cleanup(func() {
		desktopPayVaultDir = oldDir
		payVaultNow = oldNow
	})

	owner := "tenant-a:user-1"
	if err := desktopPayVaultStore(owner, "654321", ""); err != nil {
		t.Fatalf("store pending password: %v", err)
	}
	// Verify ciphertext on disk does NOT contain plaintext password.
	raw, err := os.ReadFile(payVaultFilePath(owner))
	if err != nil {
		t.Fatalf("read vault file: %v", err)
	}
	if strings.Contains(string(raw), "654321") {
		t.Fatalf("vault file leaked plaintext password: %s", string(raw))
	}
	st := desktopPayVaultStatus(owner)
	if !st.HasPassword || !st.NeedsTTL || st.Retention != payRetentionPending {
		t.Fatalf("unexpected pending status: %+v", st)
	}

	// Set retention = once (一次): usable once, then burned immediately.
	st, err = desktopPayVaultSetRetention(owner, "一次")
	if err != nil {
		t.Fatalf("set retention once: %v", err)
	}
	if st.NeedsTTL || st.Retention != payRetentionOnce {
		t.Fatalf("unexpected once status: %+v", st)
	}
	plain, ret, err := desktopPayVaultCheckout(owner)
	if err != nil || plain != "654321" || ret != payRetentionOnce {
		t.Fatalf("checkout once failed: plain=%q ret=%q err=%v", plain, ret, err)
	}
	if burned := desktopPayVaultMarkUsed(owner); !burned {
		t.Fatalf("expected once password to burn on use")
	}
	if st := desktopPayVaultStatus(owner); st.HasPassword {
		t.Fatalf("expected burned once password to be absent, got %+v", st)
	}

	// Set retention = week (一周): reusable within 7 days, expires after 7 days.
	if err := desktopPayVaultStore(owner, "112233", "一周"); err != nil {
		t.Fatalf("store week password: %v", err)
	}
	if burned := desktopPayVaultMarkUsed(owner); burned {
		t.Fatalf("week password must not burn on first use")
	}
	now = now.Add(6 * 24 * time.Hour)
	if plain, _, err := desktopPayVaultCheckout(owner); err != nil || plain != "112233" {
		t.Fatalf("expected week password still valid on day 6: %v", err)
	}
	now = now.Add(2 * 24 * time.Hour) // day 8 -> expired
	if st := desktopPayVaultStatus(owner); st.HasPassword || !st.Expired {
		t.Fatalf("expected week password expired on day 8: %+v", st)
	}

	// Owner isolation: user-2 cannot read user-1's password.
	if err := desktopPayVaultStore(owner, "998877", "一天"); err != nil {
		t.Fatalf("store day password: %v", err)
	}
	if st := desktopPayVaultStatus("tenant-a:user-2"); st.HasPassword {
		t.Fatalf("owner isolation violated")
	}
}

func TestAskUserAllowsSecurePaymentPasswordCardOnly(t *testing.T) {
	// 1) Sanctioned secure card: input_type="secret" + secret_name="PAYMENT_PASSWORD"
	res := agent.ToolAskUser(map[string]any{
		"question":    "请通过下方安全卡片输入支付密码",
		"input_type":  "secret",
		"secret_name": "PAYMENT_PASSWORD",
	})
	if strings.HasPrefix(res, "错误:") {
		t.Fatalf("expected secure PAYMENT_PASSWORD secret card to be allowed, got: %s", res)
	}

	// 2) Plain-text chat collection of payment password must STILL be rejected.
	plain := agent.ToolAskUser(map[string]any{
		"question":   "请输入您的支付密码",
		"input_type": "text",
	})
	if !strings.HasPrefix(plain, "错误:") {
		t.Fatalf("expected plain-text payment password ask to be rejected, got: %s", plain)
	}

	// 3) CVV / OTP must STILL be rejected even with input_type="secret".
	cvv := agent.ToolAskUser(map[string]any{
		"question":    "请输入银行卡安全码 CVV",
		"input_type":  "secret",
		"secret_name": "BANK_CARD_CVV",
	})
	if !strings.HasPrefix(cvv, "错误:") {
		t.Fatalf("expected CVV ask to be rejected, got: %s", cvv)
	}
}

func TestCheckoutGateAutoPayInteractiveAndScheduled(t *testing.T) {
	oldRead := desktopReadCheckoutPage
	desktopReadCheckoutPage = func(_ *browser.BrowserAgentSession) browser.CheckoutPage {
		return browser.CheckoutPage{
			URL:     "https://cashier.jd.com/payment/pay.action",
			Context: "京东收银台 待付款 应付总额 ¥39.90 立即支付",
		}
	}
	t.Cleanup(func() { desktopReadCheckoutPage = oldRead })

	scope := agentruntime.Scope{
		TenantID:   "t1",
		UserID:     "u1",
		InstanceID: "inst-autopay-1",
		RunID:      "run-autopay-1",
	}
	desktopResetInstanceAutoPay(scope.InstanceID)
	desktopClearRunAutoPay(scope.RunID)

	// Without auto-pay, checkout gate MUST hold.
	if _, hold := desktopHoldCheckoutForExecution(context.Background(), scope, nil, "", "shop_submit", nil, false); !hold {
		t.Fatalf("expected checkout gate to hold when auto-pay is disabled")
	}

	// Enable interactive auto-pay: checkout gate allows through without pause.
	desktopSetInstanceAutoPay(scope.InstanceID, true)
	if _, hold := desktopHoldCheckoutForExecution(context.Background(), scope, nil, "", "shop_submit", nil, false); hold {
		t.Fatalf("expected checkout gate to allow when interactive auto-pay is enabled")
	}

	// Reset on new purchase intent: holds again!
	desktopResetInstanceAutoPay(scope.InstanceID)
	if _, hold := desktopHoldCheckoutForExecution(context.Background(), scope, nil, "", "shop_submit", nil, false); !hold {
		t.Fatalf("expected checkout gate to hold again after new-turn reset")
	}

	// Unattended scheduled run with auto_pay=true: allowed without asking!
	endUnattended := markDesktopUnattended(scope.InstanceID)
	defer endUnattended()
	desktopSetRunAutoPay(scope.RunID, true, true)
	defer desktopClearRunAutoPay(scope.RunID)
	if _, hold := desktopHoldCheckoutForExecution(context.Background(), scope, nil, "", "shop_submit", nil, false); hold {
		t.Fatalf("expected scheduled auto-pay run to bypass checkout gate")
	}
}

func TestSchedulerAutoPayPersistenceAndMessageMeta(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "tasks.db")
	store, err := scheduler.OpenSQLiteTaskStore(dbPath)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	mgr, err := scheduler.NewManagerFromStore(store)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	p := agentservice.Principal{TenantID: "t1", UserID: "u1"}
	out := desktopBotScheduleTool(mgr, p, "inst-1", "bot-1", map[string]any{
		"action":      "create",
		"name":        "每日买牛奶",
		"instruction": "去京东买一箱牛奶",
		"hour":        8,
		"minute":      0,
		"auto_pay":    true,
	})
	if !strings.Contains(out, "已登记") {
		t.Fatalf("unexpected schedule tool output: %s", out)
	}
	// Reload from SQLite to confirm auto_pay persisted.
	mgr2, err := scheduler.NewManagerFromStore(store)
	if err != nil {
		t.Fatalf("reload manager: %v", err)
	}
	tasks := mgr2.List()
	if len(tasks) != 1 || !tasks[0].AutoPay {
		t.Fatalf("expected persisted task with AutoPay=true, got %+v", tasks)
	}
	msg := desktopBotScheduleMessage(&tasks[0])
	if msg.Metadata["auto_pay"] != "true" {
		t.Fatalf("expected scheduled message metadata auto_pay=true, got %+v", msg.Metadata)
	}
	if !strings.Contains(msg.Content, "本定时任务已提前授权自动支付") {
		t.Fatalf("expected auto-pay instruction in scheduled turn prompt, got: %s", msg.Content)
	}
}

func TestHandleDesktopSecretFillStoresPaymentPassword(t *testing.T) {
	dir := t.TempDir()
	oldDir := desktopPayVaultDir
	desktopPayVaultDir = dir
	t.Cleanup(func() { desktopPayVaultDir = oldDir })

	s := &HTTPServer{}
	body := `{"name":"PAYMENT_PASSWORD","value":"246810"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-1/secret-fill", strings.NewReader(body))
	req.SetPathValue("instanceId", "inst-1")
	rec := httptest.NewRecorder()
	s.handleDesktopSecretFill(rec, req, agentservice.Principal{TenantID: "t1", UserID: "u1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp["stored"] != true {
		t.Fatalf("unexpected response: %s", rec.Body.String())
	}
	st := desktopPayVaultStatus("t1:u1")
	if !st.HasPassword || !st.NeedsTTL {
		t.Fatalf("expected stored pending payment password, got %+v", st)
	}
}

func TestDesktopAutoPayPrecheckFullFlow(t *testing.T) {
	dir := t.TempDir()
	oldDir := desktopPayVaultDir
	desktopPayVaultDir = dir
	t.Cleanup(func() { desktopPayVaultDir = oldDir })

	scope := agentruntime.Scope{TenantID: "t1", UserID: "u1", InstanceID: "inst-flow-1", RunID: "run-flow-1"}
	desktopResetInstanceAutoPay(scope.InstanceID)

	// Step 1: User says shopping intent -> first desktop action MUST pause to ask auto-pay.
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "帮我去京东买一瓶饮料", nil)
	marker, hold := desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "是否开启本次自动支付") {
		t.Fatalf("expected auto-pay confirm ask, got hold=%v marker=%s", hold, marker)
	}

	// Step 2: User clicks "开启自动支付" -> next desktop action MUST pause for PAYMENT_PASSWORD secret card.
	reqConfirm := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{
			Session: agentservice.Session{
				Metadata: map[string]string{
					"pending_ask_user":         "true",
					"pending_ask_user_context": desktopAutoPayConfirmContext,
				},
			},
		},
	}
	desktopInitTurnAutoPay(scope, reqConfirm, "开启自动支付", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "PAYMENT_PASSWORD") {
		t.Fatalf("expected PAYMENT_PASSWORD secret card ask, got hold=%v marker=%s", hold, marker)
	}

	// Step 3: User submits password via secret-fill -> next action MUST ask retention (一次/一天/一周/一月).
	if err := desktopPayVaultStore(desktopPayVaultScopeKey("t1:u1", "jd.com"), "654321", ""); err != nil {
		t.Fatalf("store password: %v", err)
	}
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "已完成支付密码安全提交", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "密码保留多久") {
		t.Fatalf("expected retention ask, got hold=%v marker=%s", hold, marker)
	}

	// Step 4: User clicks "一周" -> next action passes straight through!
	reqRetention := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{
			Session: agentservice.Session{
				Metadata: map[string]string{
					"pending_ask_user":         "true",
					"pending_ask_user_context": desktopAutoPayRetentionContext,
				},
			},
		},
	}
	desktopInitTurnAutoPay(scope, reqRetention, "一周", nil)
	if marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected pass-through after retention set, got hold=%v marker=%s", hold, marker)
	}

	// Step 5: Brand-new shopping turn on JD later -> MUST ask auto-pay again (reusing JD's stored password).
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "再去京东买一箱牛奶", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "京东") || !strings.Contains(marker, "已有该网站有效支付密码") || !strings.Contains(marker, "是否开启本次自动支付") {
		t.Fatalf("expected auto-pay re-confirm with existing JD password note, got hold=%v marker=%s", hold, marker)
	}
	// Confirm auto-pay -> passes straight through without asking password/retention again!
	desktopInitTurnAutoPay(scope, reqConfirm, "开启自动支付", nil)
	if marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected direct pass-through when valid JD password already exists, got hold=%v marker=%s", hold, marker)
	}

	// Step 6: Shopping turn WITHOUT site yet -> waits until site is confirmed (e.g. navigate to Taobao),
	// then IMMEDIATELY asks auto-pay for Taobao and prompts for Taobao's own password (JD's password does NOT apply).
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "帮我买一箱苹果", nil)
	if _, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected no auto-pay prompt before shopping site is confirmed")
	}
	marker, hold = desktopAutoPayPrecheck(scope, "navigate", map[string]any{"url": "https://www.taobao.com"})
	if !hold || !strings.Contains(marker, "淘宝/天猫") || !strings.Contains(marker, "是否开启本次自动支付") {
		t.Fatalf("expected immediate Taobao auto-pay prompt on site confirmation, got hold=%v marker=%s", hold, marker)
	}
	desktopInitTurnAutoPay(scope, reqConfirm, "开启自动支付", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "navigate", map[string]any{"url": "https://www.taobao.com"})
	if !hold || !strings.Contains(marker, "淘宝/天猫") || !strings.Contains(marker, "PAYMENT_PASSWORD") {
		t.Fatalf("expected Taobao-specific PAYMENT_PASSWORD prompt (isolated from JD), got hold=%v marker=%s", hold, marker)
	}
}
