package main

import (
	"context"
	"encoding/base64"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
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
const desktopScreenScanInterval = 25 * time.Second

type desktopScreenScanEntry struct {
	at   time.Time
	text string
	png  []byte
}

var desktopScreenScans sync.Map // desktop user key -> desktopScreenScanEntry

// desktopScreenScanText is a var so tests replace the capture/OCR plumbing.
var desktopScreenScanText = func(ctx context.Context, scope agentruntime.Scope) string {
	text, _ := desktopScreenScanCapture(ctx, scope)
	return text
}

// desktopScreenScanCapture is the cadence-limited scan returning both the
// OCR text and the screenshot bytes the text came from — the vision
// classifier judges the same image instead of a second capture. It is a var
// so tests replace the capture/OCR plumbing.
var desktopScreenScanCapture = func(ctx context.Context, scope agentruntime.Scope) (string, []byte) {
	if desktopOCRLines == nil {
		return "", nil
	}
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return "", nil
	}
	if ent, ok := desktopScreenScans.Load(key); ok {
		if entry, yes := ent.(desktopScreenScanEntry); yes && time.Since(entry.at) < desktopScreenScanInterval {
			return entry.text, entry.png
		}
	}
	text, png := desktopScreenCaptureOCRText(ctx, scope)
	desktopScreenScans.Store(key, desktopScreenScanEntry{at: time.Now(), text: text, png: png})
	return text, png
}

// desktopScreenCaptureOCRText is the capture seam under the cache, so tests
// can drive the cache without a display.
var desktopScreenCaptureOCRText = desktopCaptureScreenOCRText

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
	var shot desktop.Shot
	var err error
	switch {
	case desktopRemoteShot != nil:
		shot, err = desktopRemoteShot(ctx, scope.TenantID, scope.UserID, display, desktop.ShotOptions{})
	case desktopHubClientFromEnv() != nil:
		shot, _, err = desktopHubClientFromEnv().screenshotWith(ctx, scope.TenantID, scope.UserID, display, "", desktop.ShotOptions{})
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
	Waiting bool // payment/checkout page awaiting payment on screen
	Success bool // payment-completed page on screen
	OK      bool // the classifier answered at all
}

// desktopScreenClassify is the live vision call. Tests replace it.
var desktopScreenClassify = func(ctx context.Context, cfg corelib.MaclawLLMConfig, png []byte) desktopScreenVerdict {
	if len(png) == 0 {
		return desktopScreenVerdict{}
	}
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	prompt := "This is a screenshot of a computer screen. Answer with exactly one word: " +
		"PAYWAIT if the screen shows a checkout or payment page that is waiting to be paid (a pay button or payment amount is visible), " +
		"PAYSUCCESS if the screen shows a payment-completed or payment-success page, " +
		"OTHER in every other case. Answer with that one word and nothing else."
	messages := []interface{}{map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": prompt},
			map[string]interface{}{
				"type":      "image_url",
				"image_url": map[string]interface{}{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)},
			},
		},
	}}
	client := &http.Client{Timeout: 25 * time.Second}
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
		log.Printf("[screen-scan] vision classify err=%v", err)
		return desktopScreenVerdict{}
	}
	answer := strings.ToUpper(resp.Choices[0].Message.Content)
	out := desktopScreenVerdict{OK: true}
	switch {
	case strings.Contains(answer, "PAYWAIT"):
		out.Waiting = true
	case strings.Contains(answer, "PAYSUCCESS"):
		out.Success = true
	}
	return out
}

// desktopScreenVisionVerdict classifies the scan's screenshot with the
// user's own vision-capable turn model. It is skipped unless the recorded
// config is known to accept images — a text-only model would burn the call
// for nothing.
func desktopScreenVisionVerdict(ctx context.Context, scope agentruntime.Scope, png []byte) desktopScreenVerdict {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" || len(png) == 0 {
		return desktopScreenVerdict{}
	}
	value, ok := desktopScanVisionConfigs.Load(key)
	if !ok {
		return desktopScreenVerdict{}
	}
	cfg, _ := value.(corelib.MaclawLLMConfig)
	if strings.TrimSpace(cfg.URL) == "" {
		return desktopScreenVerdict{}
	}
	if sees, known := desktopCachedVision(cfg); known && !sees {
		return desktopScreenVerdict{}
	}
	return desktopScreenClassify(ctx, cfg, png)
}
