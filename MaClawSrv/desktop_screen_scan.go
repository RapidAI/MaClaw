package main

import (
	"context"
	"encoding/base64"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// desktop_screen_scan.go — host-side screen OCR for the payment chokepoint.
//
// Why this exists: every deterministic payment guard reads the CDP-attached
// browser tab, but the screen is the ground truth. When the checkout escapes
// the attached tab — a new window, a second unmanaged chromium instance, a
// tab the person opened during a takeover (JD bot5 run_2ea3168e, 2026-12-03:
// the order-payment page filled the screen inside a chromium with no debug
// port while every probe reported the product page) — the CDP guards go
// blind and the bot works the payment page unchallenged. OCR of the screen
// itself cannot diverge from what the person sees, because it IS what the
// person sees.

// desktopScreenScanInterval bounds the cost: one screenshot+OCR pass per
// desktop user per interval, shared by every round that asks inside it.
const (
	desktopScreenScanInterval = 25 * time.Second
	// desktopScreenScanFailureBackoff backs off longer when the scan itself
	// timed out, avoiding repeated stalls while /v1/ocr is unhealthy.
	desktopScreenScanFailureBackoff = 60 * time.Second
)

// desktopScreenScanTimeout caps a single screenshot+OCR capture so a slow
// or hung model-service (/v1/ocr) can never consume the 90s desktop step
// budget and fail the round (observed 2026-12-23 on hub.mypapers.top when
// maclaw-models hung during idle OCR unload and stalled app_list for 90s).
// Var so tests can override with a short duration.
var desktopScreenScanTimeout = 15 * time.Second

// desktopScreenScanInlineWait caps how long a foreground desktop action waits
// for a newly started screen scan before letting it finish in the background.
// Fast paths (GPU OCR, unit-test fakes) complete well within this budget and
// return inline; slow CPU OCR (10-15s) never stalls app_list/probe/press/wait
// on the critical path, and populates the cache in the background for the
// next step. Var so tests can override it.
var desktopScreenScanInlineWait = 400 * time.Millisecond

type desktopScreenScanEntry struct {
	at      time.Time
	backoff time.Duration
	text    string
	png     []byte
}

var (
	desktopScreenScans            sync.Map // desktop user key -> desktopScreenScanEntry
	desktopScreenScanInFlight     sync.Map // desktop user key -> chan struct{}
	desktopForegroundShotInFlight sync.Map // desktop user key -> *int32
)

type desktopBackgroundShotKey struct{}

func withDesktopBackgroundShot(ctx context.Context) context.Context {
	return context.WithValue(ctx, desktopBackgroundShotKey{}, true)
}

func isDesktopBackgroundShot(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(desktopBackgroundShotKey{}).(bool)
	return v
}

func desktopForegroundShotKey(tenantID, userID string) string {
	t := strings.TrimSpace(tenantID)
	u := strings.TrimSpace(userID)
	if u == "" {
		return ""
	}
	return t + "/" + u
}

// desktopForegroundShotBegin marks a foreground screenshot in flight for this
// desktop so background screen-scan yields instead of contending on the same
// host capture/tunnel connection.
func desktopForegroundShotBegin(tenantID, userID string) func() {
	key := desktopForegroundShotKey(tenantID, userID)
	if key == "" {
		return func() {}
	}
	var zero int32
	v, _ := desktopForegroundShotInFlight.LoadOrStore(key, &zero)
	cnt := v.(*int32)
	atomic.AddInt32(cnt, 1)
	return func() {
		atomic.AddInt32(cnt, -1)
	}
}

func desktopForegroundShotActive(tenantID, userID string) bool {
	key := desktopForegroundShotKey(tenantID, userID)
	if key == "" {
		return false
	}
	v, ok := desktopForegroundShotInFlight.Load(key)
	if !ok {
		return false
	}
	return atomic.LoadInt32(v.(*int32)) > 0
}

// desktopStartScreenScan launches at most one background screenshot+OCR+verdict
// capture per desktop user. Returns the completion channel and whether this
// call started a new goroutine (false when one was already running).
func desktopStartScreenScan(scope agentruntime.Scope, key string) (chan struct{}, bool) {
	if desktopForegroundShotActive(scope.TenantID, scope.UserID) {
		return nil, false
	}
	done := make(chan struct{})
	if existing, loaded := desktopScreenScanInFlight.LoadOrStore(key, done); loaded {
		if ch, ok := existing.(chan struct{}); ok {
			return ch, false
		}
		return nil, false
	}
	go func() {
		defer func() {
			desktopScreenScanInFlight.Delete(key)
			close(done)
		}()
		scanCtx, cancel := context.WithTimeout(context.Background(), desktopScreenScanTimeout)
		defer cancel()
		text, png := desktopScreenCaptureOCRText(scanCtx, scope)
		backoff := desktopScreenScanInterval
		if scanCtx.Err() == context.DeadlineExceeded {
			backoff = desktopScreenScanFailureBackoff
			log.Printf("[screen-scan] timed out after %s run=%s; backing off %s", desktopScreenScanTimeout, scope.RunID, backoff)
		}
		desktopScreenScans.Store(key, desktopScreenScanEntry{at: time.Now(), backoff: backoff, text: text, png: png})
		// Pre-warm the LLM screen verdict off the critical path when we have
		// content and a configured model, so the next foreground step gets
		// both OCR and semantic classification in 0ms.
		if !testing.Testing() && (strings.TrimSpace(text) != "" || len(png) > 0) {
			_ = desktopScreenVisionVerdict(context.Background(), scope, text, png)
		}
	}()
	return done, true
}

// desktopRefreshScreenScanAsync invalidates the cached scan after a
// screen-affecting action and immediately starts a background refresh so
// capture+OCR+LLM-verdict runs in parallel while the main model thinks about
// the next step.
func desktopRefreshScreenScanAsync(scope agentruntime.Scope) {
	desktopInvalidateScreenScan(scope)
	if testing.Testing() || desktopOCRLines == nil || !desktopSystemDialogHasScreen(scope) {
		return
	}
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return
	}
	_, _ = desktopStartScreenScan(scope, key)
}

// desktopScreenScanText is a var so tests replace the capture/OCR plumbing.
var desktopScreenScanText = func(ctx context.Context, scope agentruntime.Scope) string {
	text, _ := desktopScreenScanCapture(ctx, scope)
	return text
}

// desktopScreenScanCapture is the cadence-limited scan returning both the
// OCR text and the screenshot bytes the text came from — the vision
// classifier judges the same image instead of a second capture. Slow CPU OCR
// finishes asynchronously off the critical path after desktopScreenScanInlineWait
// so foreground steps (probe, app_list, press, wait, etc.) stay snappy.
// It is a var so tests replace the capture/OCR plumbing.
var desktopScreenScanCapture = func(ctx context.Context, scope agentruntime.Scope) (string, []byte) {
	if desktopOCRLines == nil {
		return "", nil
	}
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return "", nil
	}
	if ent, ok := desktopScreenScans.Load(key); ok {
		if entry, yes := ent.(desktopScreenScanEntry); yes {
			ttl := entry.backoff
			if ttl <= 0 {
				ttl = desktopScreenScanInterval
			}
			if time.Since(entry.at) < ttl {
				return entry.text, entry.png
			}
		}
	}
	done, started := desktopStartScreenScan(scope, key)
	if started && done != nil && desktopScreenScanInlineWait > 0 {
		timer := time.NewTimer(desktopScreenScanInlineWait)
		select {
		case <-done:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
			// Slow OCR continues in the background and populates the cache
			// for the next step without stalling this foreground action.
		}
	}
	if ent, ok := desktopScreenScans.Load(key); ok {
		if entry, yes := ent.(desktopScreenScanEntry); yes {
			return entry.text, entry.png
		}
	}
	return "", nil
}

// desktopScreenCaptureOCRText is the capture seam under the cache, so tests
// can drive the cache without a display.
var desktopScreenCaptureOCRText = desktopCaptureScreenOCRText

// desktopScreenScanLastAt returns the timestamp of the currently cached screen
// OCR for this desktop, or zero when uncached.
func desktopScreenScanLastAt(scope agentruntime.Scope) time.Time {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return time.Time{}
	}
	if ent, ok := desktopScreenScans.Load(key); ok {
		if entry, yes := ent.(desktopScreenScanEntry); yes {
			return entry.at
		}
	}
	return time.Time{}
}

// desktopInvalidateScreenScan drops the cached screen OCR for this
// desktop. The cache exists to bound the cost of the general scan; it must
// never decide a payment boundary, because the screen changes between
// rounds and a stale text is a silent "no payment page here" (JD
// 2026-12-03 04:08:54: the order page became a payment page while the
// cached OCR text still showed the product page, so the boundary was judged
// false three more times and the first handoff never fired).
func desktopInvalidateScreenScan(scope agentruntime.Scope) {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return
	}
	desktopScreenScans.Delete(key)
	desktopScreenVerdictCache.Delete(key)
}

// desktopCaptureScreenOCRText shoots the round's display and OCRs it with
// the shared on-device weights. Anything unavailable — no remote shot path,
// no display yet, OCR weights missing — degrades to empty, never an error:
// this scan is an extra net, never a reason to fail a round.
func desktopCaptureScreenOCRText(ctx context.Context, scope agentruntime.Scope) (string, []byte) {
	display := desktopRoundDisplay(scope)
	if strings.TrimSpace(display) == "" {
		// The chokepoint runs before this round's screen action ensures the
		// wake, and a continuation round may not have taken one yet — the
		// display the previous round or the binding already ensured is still
		// the right screen. needEndpoint=false never creates a display here.
		if key, err := desktopUserKey(scope); err == nil {
			if endpoint, epErr := ensureDesktopRound(ctx, scope, key, false); epErr == nil {
				display = strings.TrimSpace(endpoint.Display)
			}
		}
	}
	if strings.TrimSpace(display) == "" {
		log.Printf("[screen-scan] skip: no display resolved run=%s", scope.RunID)
		return "", nil
	}
	if desktopForegroundShotActive(scope.TenantID, scope.UserID) {
		return "", nil
	}
	bgCtx := withDesktopBackgroundShot(ctx)
	var shot desktop.Shot
	var err error
	switch {
	case desktopRemoteShot != nil:
		shot, err = desktopRemoteShot(bgCtx, scope.TenantID, scope.UserID, display, desktop.ShotOptions{})
	case desktopHubClientFromEnv() != nil:
		shot, _, err = desktopHubClientFromEnv().screenshotWith(bgCtx, scope.TenantID, scope.UserID, display, "", desktop.ShotOptions{})
	default:
		return "", nil
	}
	if err != nil || len(shot.Data) == 0 {
		log.Printf("[screen-scan] shot failed run=%s display=%s err=%v", scope.RunID, display, err)
		return "", nil
	}
	lines := desktopOCRLines(ctx, shot.Data)
	log.Printf("[screen-scan] run=%s display=%s shot_bytes=%d ocr_lines=%d", scope.RunID, display, len(shot.Data), len(lines))
	if len(lines) == 0 {
		return "", shot.Data
	}
	var b strings.Builder
	for _, line := range lines {
		t := strings.TrimSpace(line.Text)
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(t)
	}
	return b.String(), shot.Data
}

// ── vision classifier tier ──
//
// The OCR+rules tier is the deterministic floor, but rules chase page
// variants forever (the 应付总额 label miss, JD bot5 run_bce35ab2). The
// classifier asks the vision-capable chat model one focused question about
// the screenshot — short context, single task, asked every scan rather than
// whenever the free-running agent happens to look. It runs only when the
// OCR tier found neither boundary nor evidence, so its cost is paid solely
// in the ambiguous cases rules cannot cover.

// desktopScanVisionConfigs holds the turn LLM config each desktop user last
// ran with, captured per-turn in desktopVisionKey. The classifier needs no
// config plumbing of its own: whatever model the bot runs with is the model
// that judges its screen — capability included.
var desktopScanVisionConfigs sync.Map // desktop user key -> corelib.MaclawLLMConfig

// desktopNoteScanVisionConfig records the turn's model config for the scan.
func desktopNoteScanVisionConfig(scope agentruntime.Scope, cfg corelib.MaclawLLMConfig) {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" || strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return
	}
	desktopScanVisionConfigs.Store(key, cfg)
}

type desktopScreenVerdict struct {
	Waiting      bool // payment/checkout page awaiting payment on screen
	Success      bool // payment-completed page on screen
	Failed       bool // payment-failed or cancelled-order page on screen
	SystemDialog bool // native browser permission prompt or OS system dialog
	OK           bool // the classifier answered at all
}

func parseDesktopScreenVerdict(raw string) desktopScreenVerdict {
	answer := strings.ToUpper(strings.TrimSpace(raw))
	out := desktopScreenVerdict{OK: true}
	switch {
	case strings.Contains(answer, "PAYWAIT"):
		out.Waiting = true
	case strings.Contains(answer, "PAYSUCCESS"):
		out.Success = true
	case strings.Contains(answer, "PAYFAILED"):
		out.Failed = true
	case strings.Contains(answer, "SYSDIALOG"):
		out.SystemDialog = true
	}
	return out
}

const desktopScreenClassifyPrompt = "Classify the current computer screen state with exactly one word: " +
	"PAYWAIT if the screen shows an open checkout, cashier, or payment-method selection page waiting to be paid (any site/language, even if the pay button is clipped below the fold), " +
	"PAYSUCCESS if the screen shows payment succeeded or a newly paid order awaiting shipment/delivery (any site/language, NOT an unpaid order, product page, or multi-order history list), " +
	"PAYFAILED if the screen shows a payment failure or cancelled order (any site/language), " +
	"SYSDIALOG if a native browser permission prompt (e.g. Allow/Block/Cancel) or OS authentication/keyring/system dialog is blocking the page, " +
	"OTHER in every other case (browsing, search, product details, cart, multi-order history list). Answer with that one word and nothing else."

func callDesktopScreenLLM(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, timeout time.Duration) desktopScreenVerdict {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Timeout: timeout}
	var resp *llm.Response
	var err error
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		resp, err = llm.DoAnthropicRequestWithOptions(cctx, cfg, messages, nil, client, llm.AnthropicMessagesRequestOptions{MaxTokens: 16})
	} else {
		resp, err = llm.DoOpenAIRequestWithOptions(cctx, cfg, messages, nil, client, llm.OpenAIChatRequestOptions{
			PassThrough: map[string]interface{}{"max_tokens": 16},
		})
	}
	if err != nil || resp == nil || len(resp.Choices) == 0 {
		log.Printf("[screen-scan] llm classify err=%v", err)
		return desktopScreenVerdict{}
	}
	return parseDesktopScreenVerdict(resp.Choices[0].Message.Content)
}

// desktopScreenClassify is the live vision call. Tests replace it.
var desktopScreenClassify = func(ctx context.Context, cfg corelib.MaclawLLMConfig, png []byte) desktopScreenVerdict {
	if len(png) == 0 {
		return desktopScreenVerdict{}
	}
	messages := []interface{}{map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": desktopScreenClassifyPrompt},
			map[string]interface{}{
				"type":      "image_url",
				"image_url": map[string]interface{}{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)},
			},
		},
	}}
	return callDesktopScreenLLM(ctx, cfg, messages, 20*time.Second)
}

// desktopScreenClassifyText is the site-agnostic text-LLM fallback for
// text-only turn models (e.g. deepseek-flash). It classifies the screen OCR
// text across any shopping site or language without hardcoding site keywords.
// Tests replace it.
var desktopScreenClassifyText = func(ctx context.Context, cfg corelib.MaclawLLMConfig, screenText string) desktopScreenVerdict {
	trimmed := strings.TrimSpace(screenText)
	if trimmed == "" {
		return desktopScreenVerdict{}
	}
	runes := []rune(trimmed)
	if len(runes) > 1600 {
		trimmed = string(runes[:1600])
	}
	messages := []interface{}{map[string]interface{}{
		"role":    "user",
		"content": desktopScreenClassifyPrompt + "\n\nScreen OCR text:\n" + trimmed,
	}}
	return callDesktopScreenLLM(ctx, cfg, messages, 12*time.Second)
}

type desktopScreenVerdictCacheEntry struct {
	scanAt  time.Time
	verdict desktopScreenVerdict
}

var desktopScreenVerdictCache sync.Map // desktop user key -> desktopScreenVerdictCacheEntry

func desktopCachedScreenVerdict(scope agentruntime.Scope) (desktopScreenVerdict, bool) {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return desktopScreenVerdict{}, false
	}
	scanAt := desktopScreenScanLastAt(scope)
	if scanAt.IsZero() {
		return desktopScreenVerdict{}, false
	}
	if raw, ok := desktopScreenVerdictCache.Load(key); ok {
		if ent, yes := raw.(desktopScreenVerdictCacheEntry); yes && ent.scanAt.Equal(scanAt) {
			return ent.verdict, true
		}
	}
	return desktopScreenVerdict{}, false
}

// desktopScreenVisionVerdict classifies the scan using the user's own turn
// model: vision models judge the screenshot directly, while text-only models
// judge the screen OCR text. Results are cached per screen capture timestamp
// so the classifier runs at most once per fresh capture.
func desktopScreenVisionVerdict(ctx context.Context, scope agentruntime.Scope, screenText string, png []byte) desktopScreenVerdict {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return desktopScreenVerdict{}
	}
	if cached, ok := desktopCachedScreenVerdict(scope); ok {
		return cached
	}
	value, ok := desktopScanVisionConfigs.Load(key)
	if !ok {
		return desktopScreenVerdict{}
	}
	cfg, _ := value.(corelib.MaclawLLMConfig)
	if strings.TrimSpace(cfg.URL) == "" {
		return desktopScreenVerdict{}
	}
	var verdict desktopScreenVerdict
	if sees, known := desktopCachedVision(cfg); known && !sees {
		verdict = desktopScreenClassifyText(ctx, cfg, screenText)
	} else if len(png) > 0 {
		verdict = desktopScreenClassify(ctx, cfg, png)
	} else if strings.TrimSpace(screenText) != "" {
		verdict = desktopScreenClassifyText(ctx, cfg, screenText)
	}
	// Cache the verdict (including negative/failed results unless the caller's
	// context was cancelled) for this capture's scanAt timestamp so a failing
	// vision/text classifier is not retried on every foreground bash step
	// inside the 25s scan interval. A fresh screen capture gets a new scanAt
	// and naturally re-evaluates.
	if scanAt := desktopScreenScanLastAt(scope); !scanAt.IsZero() && (verdict.OK || ctx.Err() == nil) {
		desktopScreenVerdictCache.Store(key, desktopScreenVerdictCacheEntry{scanAt: scanAt, verdict: verdict})
	}
	return verdict
}

// ── screen payment-evidence note for text-only / cross-origin models ──
//
// When JD/Taobao renders a "支付成功" modal in a cross-origin iframe over the
// product page, CDP probe/shop_readback only sees the underlying product page
// and text-only models (e.g. deepseek-flash) cannot see screenshots. Host
// screen-scan already OCRs the screen and sees payment_status="支付成功";
// surfacing a concise one-time note on the step's tool output prevents the
// model from re-buying or spinning in bash/tesseract loops and lets it
// summarize the completed purchase immediately.

type desktopScreenPaymentNote struct {
	status string
	text   string
	shown  bool
}

var desktopScreenPaymentNotes sync.Map // runID -> desktopScreenPaymentNote

func desktopClearScreenPaymentNote(runID string) {
	desktopScreenPaymentNotes.Delete(strings.TrimSpace(runID))
}

func desktopIsTerminalScreenPaymentStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case "支付成功", "待发货", "下单成功", "支付失败", "订单已取消":
		return true
	}
	return false
}

func desktopRecordScreenPaymentNote(runID, status, screenText string) {
	runID = strings.TrimSpace(runID)
	status = strings.TrimSpace(status)
	if runID == "" || !desktopIsTerminalScreenPaymentStatus(status) {
		return
	}
	if raw, ok := desktopScreenPaymentNotes.Load(runID); ok {
		if prev, yes := raw.(desktopScreenPaymentNote); yes && prev.status == status {
			return
		}
	}
	note := formatDesktopScreenPaymentNote(status, screenText)
	desktopScreenPaymentNotes.Store(runID, desktopScreenPaymentNote{status: status, text: note})
}

func formatDesktopScreenPaymentNote(status, screenText string) string {
	rb := browser.ParseShopPage("", screenText)
	var facts []string
	amount := strings.TrimSpace(rb.PayableTotal)
	if amount == "" {
		amount = strings.TrimSpace(rb.Total)
	}
	if amount == "" {
		amount = strings.TrimSpace(desktopScreenAmountRe.FindString(screenText))
	}
	if amount != "" {
		facts = append(facts, "金额："+amount)
	}
	if len(rb.OrderIDs) > 0 {
		facts = append(facts, "订单号："+rb.OrderIDs[0])
	}
	if addr := strings.TrimSpace(rb.Address); addr != "" {
		runes := []rune(addr)
		if len(runes) > 60 {
			addr = string(runes[:60]) + "…"
		}
		facts = append(facts, "收货："+addr)
	}
	detail := ""
	if len(facts) > 0 {
		detail = "（" + strings.Join(facts, "；") + "）"
	}
	switch status {
	case "支付失败", "订单已取消":
		return "[screen-ocr] 屏幕已显示「" + status + "」" + detail + "。这是屏幕/弹层画面，DOM probe 可能仍停留在底层页面；请勿盲目重复下单，直接如实向用户说明结果。"
	default:
		return "[screen-ocr] 屏幕已显示「" + status + "」" + detail + "。这是屏幕/弹层画面，DOM probe 可能仍停留在底层商品页；请勿重复下单或用 bash 跑 OCR，可直接汇总本次购物结果回复用户（如需订单号可先去订单页核对后汇总）。"
	}
}

func desktopConsumeScreenPaymentNote(runID string) string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ""
	}
	raw, ok := desktopScreenPaymentNotes.Load(runID)
	if !ok {
		return ""
	}
	note, yes := raw.(desktopScreenPaymentNote)
	if !yes || note.shown || note.text == "" {
		return ""
	}
	note.shown = true
	desktopScreenPaymentNotes.Store(runID, note)
	return note.text
}

// desktopScreenPaymentSuccessSeen reports whether host screen-scan already
// observed a terminal payment-success state (支付成功/待发货/下单成功) on
// screen during this run, so shop_buy/shop_checkout/shop_submit refuse to
// accidentally start a second purchase and steer the model back to summary.
func desktopScreenPaymentSuccessSeen(runID string) (string, bool) {
	raw, ok := desktopScreenPaymentNotes.Load(strings.TrimSpace(runID))
	if !ok {
		return "", false
	}
	note, yes := raw.(desktopScreenPaymentNote)
	if !yes {
		return "", false
	}
	switch note.status {
	case "支付成功", "待发货", "下单成功":
		return note.status, true
	}
	return "", false
}
