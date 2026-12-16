package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestPullDesktopBotDeliveriesSkipsTheRunThisProcessIsWaitingOn(t *testing.T) {
	var payloads []string
	var acks []string
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		switch {
		case method == http.MethodGet && strings.HasSuffix(path, "/pending"):
			fillDesktopBotDest(t, dest, map[string]any{
				"items": []map[string]any{
					{"bot_id": "bot_1", "run_id": "run_live", "task": "还在这台机器上等", "status": "succeeded", "reply": map[string]any{"text": "不该再推一次"}},
					{"bot_id": "bot_1", "run_id": "run_done", "task": "下载报表", "status": "succeeded", "client_message_id": "desktop-bot-turn-done", "session": "bot_1", "reply": map[string]any{"text": "下载过程写在这里", "send_to_user": "报表已下载"}},
				},
			})
			return http.StatusOK, nil
		case method == http.MethodPost && strings.Contains(path, "/ack"):
			acks = append(acks, path)
			return http.StatusOK, nil
		default:
			t.Fatalf("unexpected %s %s", method, path)
			return 0, nil
		}
	}
	app := &App{}
	app.registerActiveDesktopRun("bot_1", "req-live", "local:bot_1", "还在这台机器上等", "execute")
	app.setActiveDesktopRunID("bot_1", "req-live", "run_live")
	t.Cleanup(func() {
		desktopBotReportSink = nil
		desktopBotExchangeOverride = nil
		unregisterActiveDesktopRun("bot_1", "req-live", "run_live")
		activeDesktopRunsMu.Lock()
		delete(shownDesktopRuns, desktopRunKey("bot_1", "run_done"))
		delete(ackedDesktopRuns, desktopRunKey("bot_1", "run_done"))
		activeDesktopRunsMu.Unlock()
	})

	if err := app.PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 || !strings.Contains(payloads[0], `"delivery_report":true`) || !strings.Contains(payloads[0], `"send_to_user":"报表已下载"`) || strings.Contains(payloads[0], "不该再推一次") || strings.Contains(payloads[0], "下载过程") || strings.Contains(payloads[0], `"text"`) {
		t.Fatalf("payloads = %#v", payloads)
	}
	if !strings.Contains(payloads[0], `"request_id":"desktop-bot-deliver-run_done"`) || !strings.Contains(payloads[0], `"client_message_id":"desktop-bot-turn-done"`) || !strings.Contains(payloads[0], `"conversation":"bot_1"`) {
		t.Fatalf("payload = %s", payloads[0])
	}
	if len(acks) != 0 {
		t.Fatalf("pull acked before frontend confirmation: %#v", acks)
	}
	if err := app.PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 || len(acks) != 0 {
		t.Fatalf("unconfirmed pull repeated a shown run: payloads=%d acks=%#v", len(payloads), acks)
	}
	// The reservation is a confirmation window, not consumption. Once it ages
	// out the same Hub pending item is offered again until the frontend acks.
	activeDesktopRunsMu.Lock()
	shownDesktopRuns[desktopRunKey("bot_1", "run_done")] = time.Now().Add(-desktopDeliveryReemitAfter - time.Second)
	activeDesktopRunsMu.Unlock()
	if err := app.PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 2 || len(acks) != 0 {
		t.Fatalf("expired unconfirmed pull was not re-emitted: payloads=%d acks=%#v", len(payloads), acks)
	}
	if err := app.AckDesktopBotDelivery("bot_1", "run_done"); err != nil {
		t.Fatal(err)
	}
	if len(acks) != 1 || !strings.Contains(acks[0], "/bots/bot_1/runs/run_done/ack") {
		t.Fatalf("frontend confirmation acks = %#v", acks)
	}
	if err := app.PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 2 || len(acks) != 1 {
		t.Fatalf("acked pull repeated a run: payloads=%d acks=%#v", len(payloads), acks)
	}
}

func TestDesktopBotDeliveryKeepsChoicesWithoutAQuestion(t *testing.T) {
	var payloads []string
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	t.Cleanup(func() { desktopBotReportSink = nil })
	app := &App{}
	kept := desktopBotDelivery{BotID: "bot_1", RunID: "run_choices", Status: "succeeded", Phase: "execute"}
	kept.Reply.Text = "无变化"
	kept.Reply.AskUserOptionsJSON = `["继续","停下"]`
	if !app.emitDesktopBotDelivery("local", kept) {
		t.Fatal("emit choices")
	}
	if len(payloads) != 1 || !strings.Contains(payloads[0], "ask_user_options_json") || !strings.Contains(payloads[0], "继续") || !strings.Contains(payloads[0], "停下") || !strings.Contains(payloads[0], `"phase":"execute"`) || strings.Contains(payloads[0], "无变化") || strings.Contains(payloads[0], `"text"`) {
		t.Fatalf("choices payload = %s", payloads)
	}
	payloads = nil
	skipped := desktopBotDelivery{BotID: "bot_1", RunID: "run_filler_choices", Status: "succeeded"}
	skipped.Reply.AskUserOptionsJSON = `["无变化", " "]`
	if !app.emitDesktopBotDelivery("local", skipped) {
		t.Fatal("emit filler choices")
	}
	if len(payloads) != 1 || strings.Contains(payloads[0], "ask_user_options_json") || strings.Contains(payloads[0], "无变化") {
		t.Fatalf("filler choices payload = %s", payloads)
	}
}

func TestPullDesktopBotDeliveryMarksFailure(t *testing.T) {
	var payloads []string
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && strings.HasSuffix(path, "/pending") {
			fillDesktopBotDest(t, dest, map[string]any{
				"items": []map[string]any{
					{"bot_id": "bot_1", "run_id": "run_fail", "task": "打开页面", "status": "failed", "reply": map[string]any{"text": "打不开页面"}, "error": "打不开页面"},
				},
			})
			return http.StatusOK, nil
		}
		if method == http.MethodPost && strings.Contains(path, "/ack") {
			return http.StatusOK, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return 0, nil
	}
	t.Cleanup(func() {
		desktopBotReportSink = nil
		desktopBotExchangeOverride = nil
		activeDesktopRunsMu.Lock()
		delete(shownDesktopRuns, desktopRunKey("bot_1", "run_fail"))
		delete(ackedDesktopRuns, desktopRunKey("bot_1", "run_fail"))
		activeDesktopRunsMu.Unlock()
	})
	if err := (&App{}).PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 || strings.Contains(payloads[0], `"text"`) || !strings.Contains(payloads[0], `"error"`) || !strings.Contains(payloads[0], "打不开页面") {
		t.Fatalf("payload = %#v", payloads)
	}
}

func TestPullDesktopBotDeliveryUsesSendToUserWhenTheRunFailed(t *testing.T) {
	var payloads []string
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && strings.HasSuffix(path, "/pending") {
			fillDesktopBotDest(t, dest, map[string]any{
				"items": []map[string]any{
					{
						"bot_id": "bot_1",
						"run_id": "run_fail_sentence",
						"task":   "打开首页",
						"status": "failed",
						"reply":  map[string]any{"text": "无变化", "send_to_user": "首页没打开。"},
						"error":  "",
					},
				},
			})
			return http.StatusOK, nil
		}
		if method == http.MethodPost && strings.Contains(path, "/ack") {
			return http.StatusOK, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return 0, nil
	}
	t.Cleanup(func() {
		desktopBotReportSink = nil
		desktopBotExchangeOverride = nil
		activeDesktopRunsMu.Lock()
		delete(shownDesktopRuns, desktopRunKey("bot_1", "run_fail_sentence"))
		delete(ackedDesktopRuns, desktopRunKey("bot_1", "run_fail_sentence"))
		activeDesktopRunsMu.Unlock()
	})
	if err := (&App{}).PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 {
		t.Fatalf("payloads = %#v", payloads)
	}
	raw := payloads[0]
	if !strings.Contains(raw, `"send_to_user":"首页没打开。"`) || strings.Contains(raw, "无变化") || strings.Contains(raw, `"text"`) || strings.Contains(raw, `"error"`) {
		t.Fatalf("payload = %s", raw)
	}
}

func TestPullDesktopBotDeliveryKeepsAScreenshotWithoutCaption(t *testing.T) {
	base := t.TempDir()
	prev := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(filepath.Join(base, ".maclaw"))
	t.Cleanup(func() { corelib.SetMaclawBaseDir(prev) })
	app := &App{testHomeDir: base}
	var payloads []string
	shot := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && strings.HasSuffix(path, "/pending") {
			fillDesktopBotDest(t, dest, map[string]any{
				"items": []map[string]any{
					{"bot_id": "bot_test_shot", "run_id": "run_shot", "task": "截个图", "status": "succeeded", "reply": map[string]any{
						"text":   "",
						"images": []map[string]any{{"mime": "image/png", "data": shot, "attachment_id": "shot-1"}},
					}},
				},
			})
			return http.StatusOK, nil
		}
		if method == http.MethodPost && strings.Contains(path, "/ack") {
			return http.StatusOK, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return 0, nil
	}
	t.Cleanup(func() {
		desktopBotReportSink = nil
		desktopBotExchangeOverride = nil
		activeDesktopRunsMu.Lock()
		delete(shownDesktopRuns, desktopRunKey("bot_test_shot", "run_shot"))
		delete(ackedDesktopRuns, desktopRunKey("bot_test_shot", "run_shot"))
		activeDesktopRunsMu.Unlock()
	})
	if err := app.PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 || strings.Contains(payloads[0], `"send_to_user":"截个图`) || strings.Contains(payloads[0], `"error"`) || strings.Contains(payloads[0], `"send_to_user"`) || strings.Contains(payloads[0], `"text"`) {
		t.Fatalf("payload = %#v", payloads)
	}
	shotPath := desktopBotPayloadPath(t, payloads[0], "desktop_shot_paths")
	if !strings.HasSuffix(shotPath, "screenshot.png") || strings.Contains(payloads[0], shot) {
		t.Fatalf("screenshot was not saved locally: %s", payloads[0])
	}
	if _, err := os.Stat(shotPath); err != nil {
		t.Fatalf("screenshot file: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(shotPath)) })
}

func TestPullDesktopBotDeliveryKeepsFileAndScreenshotWithTheSentence(t *testing.T) {
	base := t.TempDir()
	prev := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(filepath.Join(base, ".maclaw"))
	t.Cleanup(func() { corelib.SetMaclawBaseDir(prev) })
	app := &App{testHomeDir: base}
	var payloads []string
	shot := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	doc := base64.StdEncoding.EncodeToString([]byte("doc-bytes"))
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if method == http.MethodGet && strings.HasSuffix(path, "/pending") {
			fillDesktopBotDest(t, dest, map[string]any{
				"items": []map[string]any{
					{"bot_id": "bot_test_both", "run_id": "run_both", "task": "截个图", "status": "succeeded", "reply": map[string]any{
						"text":         "过程记录",
						"send_to_user": "文件和截图都在。",
						"images":       []map[string]any{{"mime": "image/png", "data": shot, "attachment_id": "shot-1"}},
						"files":        []map[string]any{{"name": "note.docx", "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "data": doc, "attachment_id": "file-1"}},
					}},
				},
			})
			return http.StatusOK, nil
		}
		if method == http.MethodPost && strings.Contains(path, "/ack") {
			return http.StatusOK, nil
		}
		t.Fatalf("unexpected %s %s", method, path)
		return 0, nil
	}
	t.Cleanup(func() {
		desktopBotReportSink = nil
		desktopBotExchangeOverride = nil
		activeDesktopRunsMu.Lock()
		delete(shownDesktopRuns, desktopRunKey("bot_test_both", "run_both"))
		delete(ackedDesktopRuns, desktopRunKey("bot_test_both", "run_both"))
		activeDesktopRunsMu.Unlock()
	})
	if err := app.PullDesktopBotDeliveries(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 {
		t.Fatalf("payloads = %#v", payloads)
	}
	raw := payloads[0]
	shotPath := desktopBotPayloadPath(t, raw, "desktop_shot_paths")
	docPath := desktopBotPayloadPath(t, raw, "local_file_paths")
	if !strings.Contains(raw, `"send_to_user":"文件和截图都在。"`) || !strings.HasSuffix(shotPath, "screenshot.png") || filepath.Base(docPath) != "note.docx" || strings.Contains(raw, shot) || strings.Contains(raw, doc) {
		t.Fatalf("payload = %s", raw)
	}
	if _, err := os.Stat(shotPath); err != nil {
		t.Fatalf("screenshot file: %v", err)
	}
	if _, err := os.Stat(docPath); err != nil {
		t.Fatalf("document file: %v", err)
	}
	if strings.Contains(raw, `"send_to_user":"截个图`) || strings.Contains(raw, `"error"`) || strings.Contains(raw, "过程记录") || strings.Contains(raw, `"text"`) {
		t.Fatalf("payload = %s", raw)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(shotPath)) })
}

func desktopBotPayloadPath(t *testing.T, raw, key string) string {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	items, _ := payload[key].([]any)
	if len(items) == 0 {
		t.Fatalf("no %s in %s", key, raw)
	}
	path, _ := items[0].(string)
	if path == "" {
		t.Fatalf("empty %s in %s", key, raw)
	}
	return path
}

func TestDesktopBotDeliveryCarriesItsOwnTask(t *testing.T) {
	var payloads []string
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	t.Cleanup(func() { desktopBotReportSink = nil })
	app := &App{}
	item := desktopBotDelivery{BotID: "bot_1", RunID: "run_tea", Task: "怎么泡茶", Status: "succeeded", Phase: "execute"}
	item.Reply.SendToUser = "水温80度。"
	if !app.emitDesktopBotDelivery("local", item) {
		t.Fatal("emit")
	}
	if len(payloads) != 1 || !strings.Contains(payloads[0], `"task":"怎么泡茶"`) || !strings.Contains(payloads[0], `"run_id":"run_tea"`) {
		t.Fatalf("delivery must name the request it answers: %s", payloads)
	}
}

func TestDesktopBotDeliveryDropsContinuationTask(t *testing.T) {
	var payloads []string
	desktopBotReportSink = func(raw string) { payloads = append(payloads, raw) }
	t.Cleanup(func() { desktopBotReportSink = nil })
	app := &App{}
	item := desktopBotDelivery{BotID: "bot_1", RunID: "run_cont", Task: "我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。", Status: "succeeded", Continuation: true}
	item.Reply.SendToUser = "做成了。"
	if !app.emitDesktopBotDelivery("local", item) {
		t.Fatal("emit continuation")
	}
	if len(payloads) != 1 || strings.Contains(payloads[0], `"task"`) || strings.Contains(payloads[0], "交还给你") {
		t.Fatalf("continuation payload = %s", payloads)
	}
	payloads = nil
	machine := desktopBotDelivery{BotID: "bot_1", RunID: "run_outcome", Task: "后台任务完成汇报", Status: "succeeded", ControlInput: true}
	machine.Reply.SendToUser = "做成了。"
	if !app.emitDesktopBotDelivery("local", machine) {
		t.Fatal("emit control input")
	}
	if len(payloads) != 1 || strings.Contains(payloads[0], `"task"`) {
		t.Fatalf("control-input payload must not quote the input either: %s", payloads)
	}
	payloads = nil
	plain := desktopBotDelivery{BotID: "bot_1", RunID: "run_plain", Task: "发小红书", Status: "succeeded"}
	plain.Reply.SendToUser = "发好了。"
	if !app.emitDesktopBotDelivery("local", plain) {
		t.Fatal("emit plain")
	}
	if len(payloads) != 1 || !strings.Contains(payloads[0], `"task":"发小红书"`) {
		t.Fatalf("plain payload = %s", payloads)
	}
}

func TestDeliveryPullSuccessDoesNotOpenAPendingBotLog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MACLAW_BOT_LOG_DIR", dir)
	app := &App{}
	app.logDesktopBotCall("pending", http.MethodGet, "/api/v1/bots/pending", "hub.example", 200, time.Millisecond, nil)
	if _, err := os.Stat(filepath.Join(dir, "pending.log")); !os.IsNotExist(err) {
		t.Fatalf("a successful pull wrote pending.log: %v", err)
	}
	app.logDesktopBotCall("pending", http.MethodGet, "/api/v1/bots/pending", "hub.example", 0, time.Millisecond, errors.New("dial failed"))
	if _, err := os.Stat(filepath.Join(dir, "pending.log")); err != nil {
		t.Fatal("a failed pull must still be recorded")
	}
}

func TestMailboxPollSuccessDoesNotOpenABotLog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MACLAW_BOT_LOG_DIR", dir)
	app := &App{}
	app.logDesktopBotCall("main", http.MethodPost, "/api/v1/bots/main/inbox", "hub.example", 200, time.Millisecond, nil)
	if _, err := os.Stat(filepath.Join(dir, "main.log")); !os.IsNotExist(err) {
		t.Fatalf("a successful mailbox poll wrote main.log: %v", err)
	}
	app.logDesktopBotCall("main", http.MethodPost, "/api/v1/bots/main/inbox/", "hub.example", 200, time.Millisecond, nil)
	if _, err := os.Stat(filepath.Join(dir, "main.log")); !os.IsNotExist(err) {
		t.Fatalf("a trailing-slash mailbox poll wrote main.log: %v", err)
	}
	app.logDesktopBotCall("main", http.MethodGet, "/api/v1/bots/main/inbox/n1/files/shot.png", "hub.example", 200, time.Millisecond, nil)
	if _, err := os.Stat(filepath.Join(dir, "main.log")); err != nil {
		t.Fatal("a mail file fetch must still be recorded")
	}

	failed := t.TempDir()
	t.Setenv("MACLAW_BOT_LOG_DIR", failed)
	app.logDesktopBotCall("main", http.MethodPost, "/api/v1/bots/main/inbox", "hub.example", 0, time.Millisecond, errors.New("dial failed"))
	if _, err := os.Stat(filepath.Join(failed, "main.log")); err != nil {
		t.Fatal("a failed mailbox poll must still be recorded")
	}
}

// Hub sends the waiting contract with the pending ask; the GUI decodes Hub's
// response through DesktopBotActiveRun, so these fields must survive that
// decode or the task row cannot show the default badge or countdown.
func TestDesktopBotPendingAskDecodesWaitingContract(t *testing.T) {
	raw := `{"items":[{"run_id":"run_1","bot_id":"bot_1","source":"desktop","status":"running","task":"整理周报","step":"","next_step":"","phase":"","waiting_for_user":true,"stale":false,"started_at":"","commitment_id":"c_1","commitment_status":"waiting","commitment_wait_reason":"user_input","commitment_open_question":"这次用哪个路径？","commitment_pending_ask":{"question":"这次用哪个路径？","input_type":"choice","options":["继续用 InferX","先观察"],"requirement":"defaultable","default_answer":"继续用 InferX","asked_at":"2026-12-16T01:00:00Z","default_apply_at":"2026-12-16T01:10:00Z"}}]}`
	var out struct {
		Items []DesktopBotActiveRun `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode active runs: %v", err)
	}
	if len(out.Items) != 1 || out.Items[0].CommitmentPendingAsk == nil {
		t.Fatalf("decoded items = %#v, want one pending ask", out.Items)
	}
	ask := out.Items[0].CommitmentPendingAsk
	if ask.Requirement != "defaultable" || ask.DefaultAnswer != "继续用 InferX" {
		t.Fatalf("ask policy = (%q,%q), want defaultable with the default option", ask.Requirement, ask.DefaultAnswer)
	}
	if ask.AskedAt == "" || ask.DefaultApplyAt == "" || ask.AskedAt == ask.DefaultApplyAt {
		t.Fatalf("ask times = asked:%q apply:%q, want both distinct timestamps", ask.AskedAt, ask.DefaultApplyAt)
	}
}
