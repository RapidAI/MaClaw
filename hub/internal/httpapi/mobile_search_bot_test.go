package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// fakeMobileBotRunner stands in for the bot service: it knows the bots of
// one account and answers with a fixed line.
type fakeMobileBotRunner struct {
	mu     sync.Mutex
	bots   []botmgmt.Bot
	answer string
	err    error
	calls  []mobileBotTestCall
}

type mobileBotTestCall struct {
	botID           string
	content         string
	clientMessageID string
	continueSession string
}

func (f *fakeMobileBotRunner) BotsForUser(_ context.Context, _, _ string) ([]botmgmt.Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]botmgmt.Bot(nil), f.bots...), nil
}

func (f *fakeMobileBotRunner) PostMessagePhaseIn(
	_ context.Context,
	_, _, botID, content, _, clientMessageID, continueSession string,
) (botmgmt.Reply, error) {
	f.mu.Lock()
	f.calls = append(f.calls, mobileBotTestCall{
		botID:           botID,
		content:         content,
		clientMessageID: clientMessageID,
		continueSession: continueSession,
	})
	f.mu.Unlock()
	if f.err != nil {
		return botmgmt.Reply{}, f.err
	}
	return botmgmt.Reply{Text: f.answer}, nil
}

func (f *fakeMobileBotRunner) lastCall() (mobileBotTestCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return mobileBotTestCall{}, false
	}
	return f.calls[len(f.calls)-1], true
}

func (f *fakeMobileBotRunner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// mobileBotTestFrames are the SSE frames of one answer, in order.
type mobileBotTestFrame struct {
	Event string
	Data  map[string]any
}

func mobileBotTestParseFrames(t *testing.T, body string) []mobileBotTestFrame {
	t.Helper()
	frames := make([]mobileBotTestFrame, 0, 8)
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		frame := mobileBotTestFrame{}
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event:"):
				frame.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if raw == "" || raw == "[DONE]" {
					continue
				}
				data := map[string]any{}
				if err := json.Unmarshal([]byte(raw), &data); err != nil {
					t.Fatalf("decode sse data %q: %v", raw, err)
				}
				frame.Data = data
			}
		}
		if frame.Event != "" {
			frames = append(frames, frame)
		}
	}
	return frames
}

func mobileBotTestRunner() *fakeMobileBotRunner {
	return &fakeMobileBotRunner{
		bots: []botmgmt.Bot{
			{ID: "bot-zhang", Name: "张三", OwnerUserID: "owner-1"},
			{ID: "bot-li", Name: "李四", OwnerUserID: "owner-1"},
		},
		answer: "明天多云，18 到 26 度。",
	}
}

func TestMobileSearchRoutesAQuestionToOneOfThePersonsBots(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-stream@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/search", strings.NewReader(
		`{"query":"帮我查一下明天天气","stream":true,"bot_id":"bot-zhang","session_id":"m9-bot","client_message_id":"turn-1"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileSearchHandler(identity, runner).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type=%q want text/event-stream", ct)
	}
	call, ok := runner.lastCall()
	if !ok {
		t.Fatal("the bot was never asked")
	}
	if call.botID != "bot-zhang" {
		t.Fatalf("bot id=%q want bot-zhang", call.botID)
	}
	if call.content != "帮我查一下明天天气" {
		t.Fatalf("bot content=%q want the question without the address", call.content)
	}
	// The question goes into the bot's own conversation, so the bot keeps
	// the context of the earlier questions asked from this phone.
	if call.continueSession != "bot-zhang" {
		t.Fatalf("continue session=%q want the bot id", call.continueSession)
	}
	if call.clientMessageID != "turn-1" {
		t.Fatalf("client message id=%q want turn-1", call.clientMessageID)
	}

	frames := mobileBotTestParseFrames(t, rec.Body.String())
	if len(frames) < 3 {
		t.Fatalf("frames=%d want meta, delta and done: %s", len(frames), rec.Body.String())
	}
	if frames[0].Event != "meta" {
		t.Fatalf("first frame=%q want meta", frames[0].Event)
	}
	if frames[0].Data["bot_id"] != "bot-zhang" {
		t.Fatalf("meta bot_id=%v want bot-zhang", frames[0].Data["bot_id"])
	}
	if frames[0].Data["bot_name"] != "张三" {
		t.Fatalf("meta bot_name=%v want 张三", frames[0].Data["bot_name"])
	}
	text := ""
	for _, frame := range frames {
		if frame.Event == "delta" {
			if piece, ok := frame.Data["text"].(string); ok {
				text += piece
			}
		}
	}
	if text != runner.answer {
		t.Fatalf("delta text=%q want %q", text, runner.answer)
	}
	last := frames[len(frames)-1]
	if last.Event != "done" {
		t.Fatalf("last frame=%q want done", last.Event)
	}
	if last.Data["answer"] != runner.answer {
		t.Fatalf("done answer=%v want %q", last.Data["answer"], runner.answer)
	}
}

func TestMobileSearchKeepsTheBotTurnInTheSession(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-session@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/search", strings.NewReader(
		`{"query":"帮我查一下明天天气","stream":true,"bot_id":"bot-zhang","session_id":"m9-bot"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileSearchHandler(identity, runner).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	msgsRec := mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity),
		http.MethodGet, "/api/mobile/agent/sessions/m9-bot/messages", token, "", map[string]string{"sessionId": "m9-bot"})
	if msgsRec.Code != http.StatusOK {
		t.Fatalf("messages status=%d body=%s", msgsRec.Code, msgsRec.Body.String())
	}
	var page mobileAgentSessionTestMessages
	mobileAgentSessionTestDecode(t, msgsRec, &page)
	if len(page.Messages) != 2 {
		t.Fatalf("messages=%d want the question and the answer", len(page.Messages))
	}
	question := page.Messages[0]
	if question["text"] != "帮我查一下明天天气" {
		t.Fatalf("question=%v", question["text"])
	}
	if question["bot_id"] != "bot-zhang" || question["bot_name"] != "张三" {
		t.Fatalf("question bot attribution=%v/%v", question["bot_id"], question["bot_name"])
	}
	answer := page.Messages[1]
	if answer["text"] != runner.answer {
		t.Fatalf("answer=%v want %q", answer["text"], runner.answer)
	}
	if answer["bot_id"] != "bot-zhang" {
		t.Fatalf("answer bot attribution=%v", answer["bot_id"])
	}
}

func TestMobileSearchRefusesABotOfSomebodyElse(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-foreign@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/search", strings.NewReader(
		`{"query":"删掉他的文件","stream":true,"bot_id":"bot-of-another"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileSearchHandler(identity, runner).ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404 body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "BOT_NOT_FOUND" {
		t.Fatalf("code=%v want BOT_NOT_FOUND", body["code"])
	}
	if runner.callCount() != 0 {
		t.Fatal("a bot of somebody else was asked")
	}
}

func TestMobileSearchWithoutABotRunnerAnswersTheAssistantItself(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-norunner@example.com")

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/search", strings.NewReader(
		`{"query":"你好","stream":true}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileSearchHandler(identity, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMobileSearchRefusesABotTurnWithAnAttachment(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-attachment@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/search", strings.NewReader(
		`{"query":"帮我总结这份文档","stream":true,"bot_id":"bot-zhang","document_id":"draft-1"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileSearchHandler(identity, runner).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "BOT_ATTACHMENT_UNSUPPORTED" {
		t.Fatalf("code=%v want BOT_ATTACHMENT_UNSUPPORTED", body["code"])
	}
	// The bot would never have read the document.
	if runner.callCount() != 0 {
		t.Fatal("a bot turn with an attachment still reached the bot")
	}
}

func TestMobileAgentJobRefusesABotTurnWithAnAttachment(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-job-attachment@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/agent/jobs", strings.NewReader(
		`{"query":"帮我总结这份文档","bot_id":"bot-zhang","document_id":"draft-1"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileAgentJobsHandler(identity, runner).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "BOT_ATTACHMENT_UNSUPPORTED" {
		t.Fatalf("code=%v want BOT_ATTACHMENT_UNSUPPORTED", body["code"])
	}
	if runner.callCount() != 0 {
		t.Fatal("a bot turn with an attachment still reached the bot")
	}
}

func TestMobileAgentJobRunsTheBotAndKeepsTheAnswer(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-job@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/agent/jobs", strings.NewReader(
		`{"query":"帮我查一下明天天气","bot_id":"bot-zhang","session_id":"m9-bot-job","client_message_id":"turn-9"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileAgentJobsHandler(identity, runner).ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var accepted map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	jobID, _ := accepted["job_id"].(string)
	if jobID == "" {
		t.Fatalf("no job id in %s", rec.Body.String())
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		statusRec := mobileAgentSessionDo(t, MobileAgentJobsHandler(identity, runner),
			http.MethodGet, "/api/mobile/agent/jobs/"+jobID, token, "", map[string]string{"jobId": jobID})
		if statusRec.Code != http.StatusOK {
			t.Fatalf("job status=%d body=%s", statusRec.Code, statusRec.Body.String())
		}
		var job map[string]any
		if err := json.Unmarshal(statusRec.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		switch job["status"] {
		case mobileAgentJobStatusReady:
			if job["answer"] != runner.answer {
				t.Fatalf("answer=%v want %q", job["answer"], runner.answer)
			}
			if job["bot_id"] != "bot-zhang" {
				t.Fatalf("job bot_id=%v want bot-zhang", job["bot_id"])
			}
			if job["bot_name"] != "张三" {
				t.Fatalf("job bot_name=%v want 张三", job["bot_name"])
			}
			msgsRec := mobileAgentSessionDo(t, MobileAgentSessionMessagesHandler(identity),
				http.MethodGet, "/api/mobile/agent/sessions/m9-bot-job/messages", token, "", map[string]string{"sessionId": "m9-bot-job"})
			var page mobileAgentSessionTestMessages
			mobileAgentSessionTestDecode(t, msgsRec, &page)
			if len(page.Messages) != 2 {
				t.Fatalf("messages=%d want the question and the answer", len(page.Messages))
			}
			if page.Messages[1]["bot_id"] != "bot-zhang" {
				t.Fatalf("answer bot attribution=%v", page.Messages[1]["bot_id"])
			}
			return
		case mobileAgentJobStatusFailed, mobileAgentJobStatusCancelled:
			t.Fatalf("job ended as %v: %v", job["status"], job["message"])
		}
		if time.Now().After(deadline) {
			t.Fatal("the bot job did not finish in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMobileAgentJobRefusesABotOfSomebodyElse(t *testing.T) {
	mobileAgentSessionTestState(t)
	identity, token, _ := mobileAgentSessionTestViewer(t, "m9-bot-job-foreign@example.com")
	runner := mobileBotTestRunner()

	req := httptest.NewRequest(http.MethodPost, "/api/mobile/agent/jobs", strings.NewReader(
		`{"query":"删掉他的文件","bot_id":"bot-of-another"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	MobileAgentJobsHandler(identity, runner).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404 body=%s", rec.Code, rec.Body.String())
	}
	if runner.callCount() != 0 {
		t.Fatal("a bot of somebody else was asked")
	}
}
