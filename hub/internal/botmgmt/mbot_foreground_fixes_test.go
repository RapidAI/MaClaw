package botmgmt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestEarlierDesktopLinesReadsNewestAndKeepsEarlierDuplicate(t *testing.T) {
	settings := &memSettings{}
	rec := record{
		Bots: []Bot{{ID: "bot_hist", OwnerUserID: "alice", Name: "Hist Bot"}},
	}
	rawRec, _ := json.Marshal(rec)
	_ = settings.Set(context.Background(), storageKey("tenant-a"), string(rawRec))
	svc := NewService(settings)
	ctx := context.Background()

	// Seed 520 conversation entries (> convPageMax=500) so reading page 1 from
	// oldest would miss the newest turns.
	writes := make([]ConversationWrite, 0, 520)
	for i := 1; i <= 520; i++ {
		role := "user"
		content := fmt.Sprintf("turn-%03d", i)
		if i%2 == 0 {
			role = "assistant"
			content = fmt.Sprintf("reply-%03d", i)
		}
		if i == 515 {
			role = "user"
			content = "继续"
		}
		if i == 519 {
			role = "user"
			content = "最新一条消息"
		}
		if i == 520 {
			role = "user"
			content = "继续"
		}
		data, _ := json.Marshal(map[string]any{"role": role, "content": content})
		writes = append(writes, ConversationWrite{
			BotID: "bot_hist",
			ID:    fmt.Sprintf("msg-%03d", i),
			Kind:  convKindMessage,
			Data:  data,
		})
	}
	for start := 0; start < len(writes); start += 20 {
		end := start + 20
		if end > len(writes) {
			end = len(writes)
		}
		if _, err := svc.WriteConversation(ctx, "tenant-a", "alice", "test", writes[start:end]); err != nil {
			t.Fatalf("WriteConversation[%d:%d]: %v", start, end, err)
		}
	}

	got := svc.earlierDesktopLines(ctx, "tenant-a", "alice", "bot_hist", "继续")
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "最新一条消息") {
		t.Fatalf("earlierDesktopLines missed newest message past convPageMax:\n%s", joined)
	}
	// Only the single trailing "继续" (entry 520) should be skipped; entry 515
	// ("继续") must remain in earlier context.
	if !strings.Contains(joined, "用户: 继续") {
		t.Fatalf("earlierDesktopLines stripped earlier identical message:\n%s", joined)
	}
}

func TestDesktopSteerPersistsPersonaAndHandles500FallbackAndSchedules(t *testing.T) {
	var (
		mu             sync.Mutex
		intakeStatus   = http.StatusOK
		intakeBody     = `{"kind":"reply","ack":"好的，以后我都用简洁风格回复你。","persona":"回复尽量简洁，结论先行"}`
		pauseStatus    = http.StatusNotImplemented
		schedulesReply = `{"items":[{"id":"sch_1","name":"早报","action":"每天早上9点整理行业新闻","interval_minutes":0,"hour":9,"minute":0,"status":"active"}]}`
		lastIntakeReq  string
	)
	base := &intakeSrv{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			lastIntakeReq = string(raw)
			status := intakeStatus
			body := intakeBody
			mu.Unlock()
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/bot-schedules"):
			mu.Lock()
			body := schedulesReply
			mu.Unlock()
			_, _ = w.Write([]byte(body))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pause"):
			mu.Lock()
			st := pauseStatus
			mu.Unlock()
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"error":"pause unsupported"}`))
		default:
			base.handle(w, r)
		}
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	ctx := context.Background()

	// 1. Persona returned by /bot-intake is persisted and returned in admission.
	adm, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "以后回复简洁一点", "chat", "turn-p1")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage persona: %v", err)
	}
	if adm.Persona != "回复尽量简洁，结论先行" {
		t.Fatalf("adm.Persona = %q, want persisted persona", adm.Persona)
	}
	mu.Lock()
	reqSent := lastIntakeReq
	mu.Unlock()
	if !strings.Contains(reqSent, `"lang"`) {
		t.Fatalf("bot-intake request missing lang field: %s", reqSent)
	}

	// 2. HTTP 500 on /bot-intake fails safe (does not start a task out of chat).
	mu.Lock()
	intakeStatus = http.StatusInternalServerError
	intakeBody = `{"error":"boom"}`
	mu.Unlock()
	greet, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "你好", "chat", "turn-p2")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage 500 fallback: %v", err)
	}
	if !greet.Settled || greet.RunID != "" || (greet.Kind != "reply" && greet.Kind != "discuss") {
		t.Fatalf("500 fallback turned greeting into %+v, want non-task reply/discuss", greet)
	}

	// 3. DesktopTaskQuery returns active schedules when asked about schedules.
	schedReply, _, err := svc.DesktopTaskQuery(ctx, "tenant-a", "alice", "bot_alice", "定时任务有哪些", "zh-Hans")
	if err != nil {
		t.Fatalf("DesktopTaskQuery: %v", err)
	}
	if !strings.Contains(schedReply, "早报") && !strings.Contains(schedReply, "行业新闻") {
		t.Fatalf("DesktopTaskQuery did not include active schedules: %q", schedReply)
	}
}

func TestBotMemoryAndKnowledgeCloudExtendedRelays(t *testing.T) {
	var (
		mu      sync.Mutex
		calls   []string
		lastPut string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token" {
			_, _ = w.Write([]byte(`{"access_token":"alice-token","token_type":"Bearer","principal":{"user_id":"user_alice"}}`))
			return
		}
		if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") != "alice-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		if r.Method == http.MethodPut || r.Method == http.MethodPatch {
			lastPut = string(raw)
		}
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory":
			_, _ = w.Write([]byte(`{"items":[{"id":"m1","content":"喜欢喝美式","category":"user_fact"}],"total":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/memory":
			_, _ = w.Write([]byte(`{"id":"m2","content":"常用Go语言","category":"user_fact"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/memory/m2":
			_, _ = w.Write([]byte(`{"id":"m2","content":"常用Go与TS"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/memory/m2":
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/search":
			_, _ = w.Write([]byte(`{"results":[{"source_id":"s1","title":"指南","snippet":"命中片段"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/stats":
			_, _ = w.Write([]byte(`{"total_sources":3}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/sources/s1":
			_, _ = w.Write([]byte(`{"id":"s1","title":"指南"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/knowledge/sources/s1":
			_, _ = w.Write([]byte(`{"id":"s1","title":"新指南"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/knowledge/sources/s1/disable":
			_, _ = w.Write([]byte(`{"id":"s1","enabled":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rec := record{BaseURL: srv.URL, AdminSecret: "admin-sec"}
	rec.Bots = []Bot{{
		ID:          "bot_1",
		OwnerUserID: "alice",
		InstanceID:  "inst_1",
		Name:        "Bot One",
	}}
	rec.Principals = []ownerPrincipal{{
		HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
		APIKey: "key-alice", APISecret: "sec-alice",
	}}
	rawRec, _ := json.Marshal(rec)
	settings := &memSettings{}
	_ = settings.Set(context.Background(), storageKey("tenant-a"), string(rawRec))
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	ctx := context.Background()

	// Bot memory CRUD
	if list, err := svc.ListBotMemories(ctx, "tenant-a", "alice", "bot_1", "", "美式", 20, 0); err != nil || list["total"] != float64(1) {
		t.Fatalf("ListBotMemories = %v %v", list, err)
	}
	if created, err := svc.CreateBotMemory(ctx, "tenant-a", "alice", "bot_1", "常用Go语言", "user_fact"); err != nil || created["id"] != "m2" {
		t.Fatalf("CreateBotMemory = %v %v", created, err)
	}
	if updated, err := svc.UpdateBotMemory(ctx, "tenant-a", "alice", "bot_1", "m2", "常用Go与TS", "user_fact"); err != nil || updated["id"] != "m2" {
		t.Fatalf("UpdateBotMemory = %v %v", updated, err)
	}
	if err := svc.DeleteBotMemory(ctx, "tenant-a", "alice", "bot_1", "m2"); err != nil {
		t.Fatalf("DeleteBotMemory: %v", err)
	}

	// Extended Cloud Knowledge relays
	if res, err := svc.SearchKnowledgeCloud(ctx, "tenant-a", "alice", json.RawMessage(`{"query":"指南","limit":10}`)); err != nil || res["results"] == nil {
		t.Fatalf("SearchKnowledgeCloud = %v %v", res, err)
	}
	if st, err := svc.KnowledgeCloudStats(ctx, "tenant-a", "alice"); err != nil || st["total_sources"] != float64(3) {
		t.Fatalf("KnowledgeCloudStats = %v %v", st, err)
	}
	if src, err := svc.GetKnowledgeSource(ctx, "tenant-a", "alice", "s1"); err != nil || src["id"] != "s1" {
		t.Fatalf("GetKnowledgeSource = %v %v", src, err)
	}
	if src, err := svc.UpdateKnowledgeSource(ctx, "tenant-a", "alice", "s1", json.RawMessage(`{"title":"新指南"}`)); err != nil || src["title"] != "新指南" {
		t.Fatalf("UpdateKnowledgeSource = %v %v", src, err)
	}
	if src, err := svc.SetKnowledgeSourceEnabled(ctx, "tenant-a", "alice", "s1", false); err != nil || src["enabled"] != false {
		t.Fatalf("SetKnowledgeSourceEnabled = %v %v", src, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(lastPut, "新指南") {
		t.Fatalf("lastPut = %q", lastPut)
	}
	if len(calls) != 9 {
		t.Fatalf("expected 9 MaClawSrv calls, got %d: %v", len(calls), calls)
	}
}
