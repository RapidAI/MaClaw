package agentservice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func seedBotThreads(t *testing.T, svc *Service, p Principal, inst string) {
	t.Helper()
	for _, m := range []struct{ key, cmid, content string }{
		{"bot_p#t-a", "a1", "整理上周订单报表"},
		{"bot_p#t-b", "b1", "给供应商写催货邮件"},
		{"bot_p", "m1", "你好"},
		{"bot_q#t-z", "z1", "另一个 bot 的事"},
	} {
		if _, _, _, err := svc.SendMessage(context.Background(), p, inst, SendMessageInput{ClientSessionKey: m.key, ClientMessageID: m.cmid, Content: m.content}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRouteBotMessageByContent(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	seedBotThreads(t, svc, p, inst.ID)
	var prompt string
	route, err := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "把报表金额改成两位小数"},
		func(_ context.Context, _ string, user string) (string, error) {
			prompt = user
			for i, line := range strings.Split(user, "\n") {
				_ = i
				if strings.Contains(line, "整理上周订单报表") {
					return `{"task":` + line[:1] + `,"confidence":0.9,"reason":"report"}`, nil
				}
			}
			return `{"task":0,"confidence":1}`, nil
		})
	if err != nil || route.Session != "bot_p#t-a" || route.Via != "content" || route.Title != "整理上周订单报表" {
		t.Fatalf("route = %+v %v", route, err)
	}
	if strings.Contains(prompt, "另一个 bot") || strings.Contains(prompt, "你好") {
		t.Fatalf("candidates leaked main or another bot: %s", prompt)
	}
}

func TestRouteBotMessageUnsureAndTimeoutGoToMain(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	seedBotThreads(t, svc, p, inst.ID)
	for _, raw := range []string{`{"task":1,"confidence":0.5}`, `{"task":0,"confidence":0.99}`, `{"task":9,"confidence":0.99}`, `nope`} {
		raw := raw
		route, _ := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "查天气"},
			func(context.Context, string, string) (string, error) { return raw, nil })
		if route.Session != "bot_p" || route.Via != "main" {
			t.Fatalf("%s -> %+v", raw, route)
		}
	}
	prev := BotRouteBudget
	BotRouteBudget = 80 * time.Millisecond
	defer func() { BotRouteBudget = prev }()
	start := time.Now()
	route, _ := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "报表"},
		func(ctx context.Context, _, _ string) (string, error) {
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			return `{"task":1,"confidence":1}`, nil
		})
	if route.Via != "main" || route.Reason != "timeout" || time.Since(start) > time.Second {
		t.Fatalf("timeout -> %+v after %v", route, time.Since(start))
	}
}

func TestRouteBotMessageStickyWinsWithTitle(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	seedBotThreads(t, svc, p, inst.ID)
	route, err := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "x", StickySession: "bot_p#t-b"},
		func(context.Context, string, string) (string, error) {
			t.Fatal("classifier called for sticky")
			return "", nil
		})
	if err != nil || route.Session != "bot_p#t-b" || route.Via != "sticky" || route.Title != "给供应商写催货邮件" {
		t.Fatalf("route = %+v %v", route, err)
	}
	if _, err := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "telegram:1"}, nil); err != ErrBotThreadsBadBot {
		t.Fatalf("bad bot err = %v", err)
	}
}

// The registry is a view over the persisted conversations: a new Service
// on the same store (an srv restart) sees the same tasks, and another user
// sees none of them.
func TestBotThreadsSurviveRestartAndStayWithOwner(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "state", "store.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: root, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := svc.CreateTenant(context.Background(), CreateTenantInput{Name: "T"})
	user, _ := svc.CreateUser(context.Background(), CreateUserInput{TenantID: tenant.ID, Name: "U"})
	other, _ := svc.CreateUser(context.Background(), CreateUserInput{TenantID: tenant.ID, Name: "O"})
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(context.Background(), p, CreateInstanceInput{Name: "I"})
	if err != nil {
		t.Fatal(err)
	}
	seedBotThreads(t, svc, p, inst.ID)
	svc.Close()

	store2, err := NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	svc2, err := NewService(Config{DataRoot: root, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store2, &captureExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	items, err := svc2.ListBotThreads(p, inst.ID, "bot_p", BotThreadQuery{ThreadsOnly: true, ExcludeRunning: true})
	if err != nil || len(items) != 2 {
		t.Fatalf("after restart: %+v %v", items, err)
	}
	for _, it := range items {
		if it.Status != "succeeded" || it.Result == "" || it.UserID != user.ID || it.UpdatedAt.IsZero() {
			t.Fatalf("thread row = %+v", it)
		}
	}
	if _, err := svc2.ListBotThreads(Principal{TenantID: tenant.ID, UserID: other.ID}, inst.ID, "bot_p", BotThreadQuery{}); err == nil {
		t.Fatal("another user read this user's bot threads")
	}
	// Bounded: never more than the retention cap.
	if got := svc2.botThreads(p, inst.ID, "bot_p", BotThreadQuery{Limit: 1000, MaxAge: 365 * 24 * time.Hour}, time.Now().Add(8*24*time.Hour)); len(got) != 0 {
		t.Fatalf("rows older than retention returned: %+v", got)
	}
}

// Fault-injection §22.1 item 2: with three parallel task threads, a supplement
// referring to the FIRST one must route to that thread — and the supplement's
// commitment must land in that thread's session lineage, not in main or in a
// sibling task.
func TestRouteBotMessageParallelTasksSupplementLandsInCorrectCommitmentLineage(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	ctx := context.Background()
	var sessA *Session
	for _, m := range []struct{ key, cmid, content string }{
		{"bot_p#t-a", "pa1", "整理上周订单报表"},
		{"bot_p#t-b", "pb1", "给供应商写催货邮件"},
		{"bot_p#t-c", "pc1", "把桌面截图归档"},
	} {
		sess, _, _, err := svc.SendMessage(ctx, p, inst.ID, SendMessageInput{ClientSessionKey: m.key, ClientMessageID: m.cmid, Content: m.content})
		if err != nil {
			t.Fatal(err)
		}
		if m.key == "bot_p#t-a" {
			sessA = sess
		}
	}
	route, err := svc.RouteBotMessage(ctx, p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "把报表金额改成两位小数"},
		func(_ context.Context, _ string, user string) (string, error) {
			for _, line := range strings.Split(user, "\n") {
				if strings.Contains(line, "整理上周订单报表") {
					return `{"task":` + line[:1] + `,"confidence":0.95,"reason":"supplement report"}`, nil
				}
			}
			return `{"task":0,"confidence":0.9}`, nil
		})
	if err != nil || route.Session != "bot_p#t-a" || route.Via != "content" {
		t.Fatalf("route = %+v %v", route, err)
	}
	// The supplement is posted to the routed session; its commitment must carry
	// that session id, provably not the main lineage or a sibling task's.
	if _, _, _, err := svc.SendMessage(ctx, p, inst.ID, SendMessageInput{ClientSessionKey: route.Session, ClientMessageID: "sup1", Content: "把报表金额改成两位小数"}); err != nil {
		t.Fatal(err)
	}
	db, ok := svc.store.(*SQLiteStore)
	if !ok {
		t.Skip("commitments require sqlite store")
	}
	items, err := db.ListCommitments(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	var sup int
	for _, c := range items {
		if c.OriginalRequest == "把报表金额改成两位小数" {
			sup++
		}
	}
	if sup != 1 {
		t.Fatalf("supplement commitments = %d, want exactly 1", sup)
	}
	if sessA == nil {
		t.Fatal("task-a session missing")
	}
	matched := false
	for _, c := range items {
		if c.OriginalRequest == "把报表金额改成两位小数" {
			if c.SessionID == sessA.ID {
				matched = true
			} else {
				t.Fatalf("supplement landed in wrong lineage session=%s want %s: %+v", c.SessionID, sessA.ID, c)
			}
		}
	}
	if !matched {
		t.Fatal("no supplement commitment in the correct lineage")
	}
}

func TestRouteBotMessageAmbiguousReturnsClarificationCandidates(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	seedBotThreads(t, svc, p, inst.ID)
	route, err := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "继续"},
		func(context.Context, string, string) (string, error) {
			return `{"status":"ambiguous","task":0,"confidence":0.62,"candidates":[2,1,99],"reason":"two tasks fit"}`, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if route.Session != "bot_p" || route.Via != "clarify" || !route.Ambiguous {
		t.Fatalf("route = %+v", route)
	}
	if len(route.Candidates) != 2 {
		t.Fatalf("candidates = %+v", route.Candidates)
	}
	seen := map[string]string{}
	for _, c := range route.Candidates {
		seen[c.Session] = c.Title
	}
	if seen["bot_p#t-b"] != "给供应商写催货邮件" || seen["bot_p#t-a"] != "整理上周订单报表" {
		t.Fatalf("candidates = %+v", route.Candidates)
	}
}

func TestRouteBotMessageBareContinueFallsBackToClarification(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	seedBotThreads(t, svc, p, inst.ID)
	// Even a confident "new" answer is not a resolution for an object-less
	// continuation. With multiple recent tasks the route must clarify instead
	// of silently opening a new main task.
	route, err := svc.RouteBotMessage(context.Background(), p, inst.ID, BotRouteInput{BotID: "bot_p", Content: "请继续"},
		func(context.Context, string, string) (string, error) {
			return `{"status":"new","task":0,"confidence":0.99,"reason":"no object"}`, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if route.Session != "bot_p" || route.Via != "clarify" || len(route.Candidates) == 0 {
		t.Fatalf("route = %+v", route)
	}
}

func TestRouteClarificationCandidatesEnterExecutionInputOnly(t *testing.T) {
	exec := &captureExecutor{}
	svc, p, inst := setupCaptureAgentService(t, exec)
	defer svc.Close()
	metadata := map[string]string{
		"bot_route_clarification":   "1",
		"bot_route_candidates_json": `[{"session":"bot_p#t-a","title":"整理上周订单报表","goal":"整理上周订单报表"},{"session":"bot_p#t-b","title":"给供应商写催货邮件"}]`,
	}
	sess, run, _, err := svc.SendMessage(context.Background(), p, inst.ID, SendMessageInput{
		ClientSessionKey: "bot_p", ClientMessageID: "clarify-1", Content: "继续", Metadata: metadata,
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := svc.store.GetMessage(sess.ID, run.UserMessageID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Content != "继续" {
		t.Fatalf("stored user message rewritten: %q", stored.Content)
	}
	got := exec.req.Message.Content
	for _, want := range []string{"[routing clarification required]", "整理上周订单报表", "给供应商写催货邮件", "ask_user", "都不是，是新的事情", "Do not start"} {
		if !strings.Contains(got, want) {
			t.Fatalf("execution input missing %q:\n%s", want, got)
		}
	}
}

type pendingAskClarificationExecutor struct {
	req ExecuteRequest
}

func (e *pendingAskClarificationExecutor) Execute(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	_ = ctx
	e.req = req
	return &ExecuteResult{Content: "你是指哪一个？", OutputType: "text/plain", Metadata: map[string]string{
		metaResponseSource:     string(responseSourceAskUser),
		metaAskUserQuestion:    "你是指哪一个？",
		metaAskUserInputType:   "choice",
		metaAskUserOptionsJSON: `["整理上周订单报表","给供应商写催货邮件","都不是，是新的事情"]`,
	}}, nil
}

func TestRouteClarificationCandidatesSurviveIntoPendingAnswer(t *testing.T) {
	exec := &pendingAskClarificationExecutor{}
	svc, p, inst := setupCaptureAgentService(t, exec)
	defer svc.Close()
	metadata := map[string]string{
		"bot_route_clarification":   "1",
		"bot_route_candidates_json": `[{"session":"bot_p#t-a","title":"整理上周订单报表","goal":"整理上周订单报表"},{"session":"bot_p#t-b","title":"给供应商写催货邮件"}]`,
	}
	sess, _, _, err := svc.SendMessage(context.Background(), p, inst.ID, SendMessageInput{
		ClientSessionKey: "bot_p", ClientMessageID: "clarify-q", Content: "继续", Metadata: metadata,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sess.Metadata[sessionMetaPendingRouteClarification] != "1" || !strings.Contains(sess.Metadata[sessionMetaPendingRouteClarificationJSON], "整理上周订单报表") {
		t.Fatalf("pending clarification metadata missing: %+v", sess.Metadata)
	}
	if _, _, _, err := svc.SendMessage(context.Background(), p, inst.ID, SendMessageInput{
		ClientSessionKey: "bot_p", ClientMessageID: "clarify-a", Content: "1",
	}); err != nil {
		t.Fatal(err)
	}
	got := exec.req.Message.Content
	for _, want := range []string{"[routing clarification answer]", "整理上周订单报表", "给供应商写催货邮件", "都不是，是新的事情"} {
		if !strings.Contains(got, want) {
			t.Fatalf("answer execution input missing %q:\n%s", want, got)
		}
	}
}
