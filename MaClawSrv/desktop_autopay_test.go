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
	// 1) Sanctioned secure cards: PAYMENT_PASSWORD and per-site PAYMENT_PASSWORD_<SITE>
	for _, name := range []string{"PAYMENT_PASSWORD", "PAYMENT_PASSWORD_JD_COM", "PAYMENT_PASSWORD_TAOBAO_COM"} {
		res := agent.ToolAskUser(map[string]any{
			"question":    "请通过下方安全卡片输入支付密码",
			"input_type":  "secret",
			"secret_name": name,
		})
		if strings.HasPrefix(res, "错误:") {
			t.Fatalf("expected secure %s secret card to be allowed, got: %s", name, res)
		}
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

	// Step 1: Semantic BotIntake classifies shopping intent + site (works in any language, no keywords).
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:           "new",
		ShoppingIntent: true,
		ShoppingSite:   "jd.com",
	})
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "Buy me the cheapest drink on JD", nil)
	marker, hold := desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "是否开启本次自动支付") || !strings.Contains(marker, desktopAutoPayConfirmContext) {
		t.Fatalf("expected auto-pay confirm ask with context, got hold=%v marker=%s", hold, marker)
	}

	// Step 2: User confirms auto-pay in any language (classified semantically by BotIntake) -> PAYMENT_PASSWORD_JD_COM card.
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
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:          "continue",
		AutoPayChoice: "enable",
	})
	desktopInitTurnAutoPay(scope, reqConfirm, "Yes, enable auto pay please", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "PAYMENT_PASSWORD_JD_COM") || !strings.Contains(marker, desktopAutoPaySecretContext) {
		t.Fatalf("expected PAYMENT_PASSWORD_JD_COM secret card ask with context, got hold=%v marker=%s", hold, marker)
	}

	// Step 3: User submits password via guiapp metadata (bot_secret_name=PAYMENT_PASSWORD_JD_COM)
	// -> stored strictly under jd.com in vault, stripped from meta, next action MUST ask retention.
	meta := map[string]string{
		"bot_secret_name":  "PAYMENT_PASSWORD_JD_COM",
		"bot_secret_value": "654321",
	}
	if !desktopCapturePayVaultSecretFromMeta(scope, meta) {
		t.Fatalf("expected desktopCapturePayVaultSecretFromMeta to capture PAYMENT_PASSWORD_JD_COM")
	}
	if meta["bot_secret_value"] != "" || meta["bot_secret_name"] != "" {
		t.Fatalf("expected PAYMENT_PASSWORD_JD_COM to be stripped from meta, got %+v", meta)
	}
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "已在本机保存 PAYMENT_PASSWORD_JD_COM。", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "密码保留多久") || !strings.Contains(marker, desktopAutoPayRetentionContext) {
		t.Fatalf("expected retention ask with context, got hold=%v marker=%s", hold, marker)
	}

	// Step 4: User answers retention in Japanese (classified semantically by BotIntake -> "week") -> pass through!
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
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:         "continue",
		PayRetention: "week",
	})
	desktopInitTurnAutoPay(scope, reqRetention, "1週間保存してください", nil)
	if marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected pass-through after retention set, got hold=%v marker=%s", hold, marker)
	}

	// Step 5: Brand-new shopping turn on JD later -> MUST ask auto-pay again (reusing JD's stored password).
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:           "new",
		ShoppingIntent: true,
		ShoppingSite:   "jd.com",
	})
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "Order a carton of milk from JD again", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "京东") || !strings.Contains(marker, "已有该网站有效支付密码") || !strings.Contains(marker, "是否开启本次自动支付") {
		t.Fatalf("expected auto-pay re-confirm with existing JD password note, got hold=%v marker=%s", hold, marker)
	}
	// Exact UI choice button click also works without intake round-trip.
	desktopInitTurnAutoPay(scope, reqConfirm, "开启自动支付", nil)
	if marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected direct pass-through when valid JD password already exists, got hold=%v marker=%s", hold, marker)
	}

	// Step 6: Shopping turn WITHOUT site yet -> waits until site is confirmed (e.g. navigate to Taobao),
	// then IMMEDIATELY asks auto-pay for Taobao and prompts for Taobao's own password (JD's password does NOT apply).
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:           "new",
		ShoppingIntent: true,
	})
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "Get me a box of apples", nil)
	if _, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected no auto-pay prompt before shopping site is confirmed")
	}
	marker, hold = desktopAutoPayPrecheck(scope, "navigate", map[string]any{"url": "https://www.taobao.com"})
	if !hold || !strings.Contains(marker, "淘宝/天猫") || !strings.Contains(marker, "是否开启本次自动支付") {
		t.Fatalf("expected immediate Taobao auto-pay prompt on site confirmation, got hold=%v marker=%s", hold, marker)
	}
	desktopInitTurnAutoPay(scope, reqConfirm, "开启自动支付", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "navigate", map[string]any{"url": "https://www.taobao.com"})
	if !hold || !strings.Contains(marker, "淘宝/天猫") || !strings.Contains(marker, "PAYMENT_PASSWORD_TAOBAO_COM") {
		t.Fatalf("expected Taobao-specific PAYMENT_PASSWORD_TAOBAO_COM prompt (isolated from JD), got hold=%v marker=%s", hold, marker)
	}
	// If the user skips/continues without saving a password, we must NOT loop-prompt
	// for the password a second time in the same turn — even if shop_autopay(set_turn, enabled=true)
	// is called redundantly.
	desktopSetInstanceAutoPay(scope.InstanceID, true)
	if marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected no second password prompt in same turn, got hold=%v marker=%s", hold, marker)
	}

	// Step 7: Site without payment password (e.g. dangdang.com) -> user says no password needed
	// (semantic BotIntake auto_pay_choice="enable_no_password") -> passes straight through without forcing a password card!
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:           "new",
		ShoppingIntent: true,
		ShoppingSite:   "dangdang.com",
	})
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "在当当买本书", nil)
	marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil)
	if !hold || !strings.Contains(marker, "dangdang.com") || !strings.Contains(marker, "无需支付密码") {
		t.Fatalf("expected dangdang auto-pay card with no-password option, got hold=%v marker=%s", hold, marker)
	}
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:          "continue",
		AutoPayChoice: "enable_no_password",
	})
	desktopInitTurnAutoPay(scope, reqConfirm, "当当没有支付密码，直接下单，需要扫码再找我", nil)
	if marker, hold = desktopAutoPayPrecheck(scope, "open_screen", nil); hold {
		t.Fatalf("expected no-password auto-order mode to pass straight through, got hold=%v marker=%s", hold, marker)
	}
	if !desktopAutoPayActive(scope) || !desktopAutoPayNoPassword(scope) {
		t.Fatalf("expected auto-pay active with NoPassword=true")
	}
	if _, err := desktopShopPayAction(context.Background(), scope, nil, "", nil); err == nil || !strings.Contains(err.Error(), "无需支付密码模式") {
		t.Fatalf("expected shop_pay in no-password mode to guide alternative payment methods, got err=%v", err)
	}
}

func TestPayVaultRegistrableDomainNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://checkoutb.dangdang.com/checkout.aspx?id=1", "dangdang.com"},
		{"https://product.dangdang.com/29881234.html", "dangdang.com"},
		{"https://www.rakuten.co.jp/item/1", "rakuten.co.jp"},
		{"https://item.jd.com/10001.html", "jd.com"},
		{"https://mobile.yangkeduo.com/order_checkout.html", "pinduoduo.com"},
		{"https://cart.taobao.com/cart.htm", "taobao.com"},
		{"https://detail.tmall.com/item.htm", "taobao.com"},
		{"https://www.amazon.co.uk/dp/B001", "amazon.com"},
		{"https://shop.argos.co.uk/product/1", "argos.co.uk"},
		{"chrome://newtab", ""},
		{"about:blank", ""},
		{"http://127.0.0.1:8080/test", ""},
		{"http://localhost:3000/shop", ""},
	}
	for _, tc := range cases {
		if got := normalizePayVaultSite(tc.in); got != tc.want {
			t.Errorf("normalizePayVaultSite(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDesktopAutoPayShoppingIntentPersistsAcrossReload(t *testing.T) {
	dir := t.TempDir()
	oldDir := desktopPayVaultDir
	desktopPayVaultDir = dir
	t.Cleanup(func() {
		desktopPayVaultDir = oldDir
		desktopAutoPayMu.Lock()
		desktopAutoPayLoadedDir = ""
		desktopAutoPayMu.Unlock()
	})

	instID := "inst-persist-reload-1"
	desktopSetInstanceShoppingIntent(instID, true)
	desktopSetInstanceShoppingSite(instID, "https://checkoutb.dangdang.com/checkout.aspx")
	desktopSetInstanceAutoPayMode(instID, true, true)

	// Simulate process restart by clearing in-memory maps and reload sentinel.
	desktopAutoPayMu.Lock()
	delete(desktopAutoPayShoppingByInst, instID)
	delete(desktopAutoPaySiteByInst, instID)
	delete(desktopAutoPayByInst, instID)
	desktopAutoPayLoadedDir = ""
	desktopAutoPayMu.Unlock()

	if !desktopInstanceHasShoppingIntent(instID) {
		t.Fatalf("expected shopping intent to persist across reload")
	}
	if got := desktopInstanceShoppingSite(instID); got != "dangdang.com" {
		t.Fatalf("expected persisted normalized site dangdang.com, got %q", got)
	}
	scope := agentruntime.Scope{InstanceID: instID}
	if !desktopAutoPayActive(scope) || !desktopAutoPayNoPassword(scope) {
		t.Fatalf("expected auto-pay grant with NoPassword=true to persist across reload")
	}
}

func TestDesktopAutoPayNavigateWithoutShoppingIntentDoesNotPrompt(t *testing.T) {
	dir := t.TempDir()
	oldDir := desktopPayVaultDir
	desktopPayVaultDir = dir
	t.Cleanup(func() { desktopPayVaultDir = oldDir })

	scope := agentruntime.Scope{
		TenantID:   "t1",
		UserID:     "u1",
		InstanceID: "inst-browse-only-1",
		RunID:      "run-browse-only-1",
	}
	desktopResetInstanceAutoPay(scope.InstanceID)

	// User only asked to open Taobao (no shopping/checkout intent).
	desktopRecordIntakeAutoPay(agentservice.Principal{TenantID: "t1", UserID: "u1"}, scope.InstanceID, agentservice.BotIntake{
		Kind:           "new",
		ShoppingIntent: false,
		ShoppingSite:   "taobao.com",
	})
	desktopInitTurnAutoPay(scope, agentruntime.TurnRequest{}, "打开淘宝网站", nil)

	if marker, hold := desktopAutoPayPrecheck(scope, "navigate", map[string]any{"url": "https://www.taobao.com"}); hold {
		t.Fatalf("bare navigate to taobao.com without shopping intent must not prompt auto-pay, got marker=%s", marker)
	}
	if desktopInstanceHasShoppingIntent(scope.InstanceID) {
		t.Fatalf("bare navigate to taobao.com must not flip ShoppingIntent to true")
	}

	// Explicit shopping/checkout action STILL triggers auto-pay precheck.
	marker, hold := desktopAutoPayPrecheck(scope, "shop_buy", map[string]any{"site": "taobao.com"})
	if !hold || !strings.Contains(marker, "淘宝/天猫") || !strings.Contains(marker, "是否开启本次自动支付") {
		t.Fatalf("expected explicit shop_buy action to trigger Taobao auto-pay precheck, got hold=%v marker=%s", hold, marker)
	}
}
