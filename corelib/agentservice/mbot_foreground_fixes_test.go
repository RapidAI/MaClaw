package agentservice

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

func TestBuildSystemPromptInjectsPinnedMemoryAndRefreshesOnProfileOrStyleChange(t *testing.T) {
	memory.ResetDesktopBooks()
	t.Cleanup(memory.ResetDesktopBooks)

	storePath := filepath.Join(t.TempDir(), "mem.json")
	store, err := memory.NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Stop()

	principal := Principal{TenantID: "t1", UserID: "u1"}
	owner := botMemoryOwnerID(memoryOwnerIDForPrincipal(principal), "bot_m1")
	if err := store.Save(memory.Entry{
		Content:  "偏好结论先行，用中文简短回复",
		Category: memory.CategoryUserFact,
		Tags:     []string{"preference"},
		OwnerID:  owner,
	}); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		principal: principal,
		botID:     "bot_m1",
		session:   Session{ID: "sess_m1"},
		instance: Instance{
			ID:       "inst_m1",
			Metadata: map[string]string{"hub_bot_style_soul": "温柔务实"},
		},
		memory:      store,
		userText:    "帮我整理今天的工作",
	}

	firstPrompt := cb.BuildSystemPrompt("帮我整理今天的工作", true)
	if !strings.Contains(firstPrompt, "偏好结论先行，用中文简短回复") {
		t.Fatalf("BuildSystemPrompt did not inject pinned memory snapshot:\n%s", firstPrompt)
	}
	metaBefore := cb.promptPrefixMeta()

	// Upgrading light -> full must change promptPrefixMeta so PrepareConversationPrefix refreshes.
	cb.lastPromptProfile = agent.PromptProfileLight
	metaLight := cb.promptPrefixMeta()
	cb.forceFullPrompt = true
	cb.lastPromptProfile = agent.PromptProfileFull
	metaFull := cb.promptPrefixMeta()
	if metaLight == metaFull {
		t.Fatalf("promptPrefixMeta did not change across light->full upgrade: %+v", metaLight)
	}

	// Changing bot style metadata must also change promptPrefixMeta.
	cb.instance.Metadata["hub_bot_style_soul"] = "严谨直接，像项目经理"
	metaStyled := cb.promptPrefixMeta()
	if metaStyled == metaFull || metaStyled == metaBefore {
		t.Fatalf("promptPrefixMeta did not change after bot style edit: before=%+v full=%+v styled=%+v", metaBefore, metaFull, metaStyled)
	}
}

func TestPinModelToolsBypassesManagedSemanticAndUnifiesNoneDesktopMemoryTools(t *testing.T) {
	memory.ResetDesktopBooks()
	t.Cleanup(memory.ResetDesktopBooks)

	noneTools := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "memory"}},
		{"type": "function", "function": map[string]interface{}{"name": "web_search"}},
	}

	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		principal: Principal{TenantID: "t1", UserID: "u1"},
		botID:     "bot_none",
		session:   Session{ID: "sess_none"},
	}
	pinned := cb.PinModelTools(noneTools)
	names := make(map[string]bool)
	for _, tool := range pinned {
		fn, _ := tool["function"].(map[string]interface{})
		if n, _ := fn["name"].(string); n != "" {
			names[n] = true
		}
	}
	if names["memory"] {
		t.Fatal("PinModelTools left legacy memory tool for desktop_mode=none bot")
	}
	for _, want := range []string{"memory_write", "memory_forget", "memory_search"} {
		if !names[want] {
			t.Fatalf("PinModelTools missing unified memory tool %q: %v", want, names)
		}
	}

	// Under dynamic semantic management, per-turn opaque grant names change each
	// turn and must NOT be frozen to turn 1's tool list.
	managed := &coreAgentCallbacks{
		ctx:                    context.Background(),
		principal:              Principal{TenantID: "t1", UserID: "u1"},
		botID:                  "bot_sem",
		session:                Session{ID: "sess_sem"},
		dynamicSemanticManaged: true,
	}
	turn1 := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "grant_turn1_alpha"}},
	}
	turn2 := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "grant_turn2_beta"}},
	}
	out1 := managed.PinModelTools(turn1)
	out2 := managed.PinModelTools(turn2)
	fn1, _ := out1[0]["function"].(map[string]interface{})
	fn2, _ := out2[0]["function"].(map[string]interface{})
	if fn1["name"] != "grant_turn1_alpha" || fn2["name"] != "grant_turn2_beta" {
		t.Fatalf("PinModelTools froze dynamic semantic grant names: turn1=%v turn2=%v", fn1["name"], fn2["name"])
	}
}

func TestManageReviewedHostMemoryScopesToBotOwner(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "mem.json")
	store, err := memory.NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Stop()

	principal := Principal{TenantID: "t1", UserID: "u1"}
	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		principal: principal,
		botID:     "bot_iso",
		memory:    store,
	}
	out, err := cb.ManageReviewedHostMemory(context.Background(), principal, "这是 bot_iso 的专属长期记忆", "", "")
	if err != nil {
		t.Fatalf("ManageReviewedHostMemory save: %v", err)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatalf("unexpected empty save output")
	}

	wantOwner := botMemoryOwnerID(memoryOwnerIDForPrincipal(principal), "bot_iso")
	entries := store.List("", "")
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry in store, got %d", len(entries))
	}
	if entries[0].OwnerID != wantOwner {
		t.Fatalf("entry OwnerID = %q, want bot-scoped %q", entries[0].OwnerID, wantOwner)
	}

	// Another bot must NOT see bot_iso's memory via ManageReviewedHostMemory recall.
	otherBot := &coreAgentCallbacks{
		ctx:       context.Background(),
		principal: principal,
		botID:     "bot_other",
		memory:    store,
	}
	recalled, err := otherBot.ManageReviewedHostMemory(context.Background(), principal, "", "专属长期记忆", "")
	if err != nil {
		t.Fatalf("otherBot recall: %v", err)
	}
	if strings.Contains(recalled, "bot_iso") {
		t.Fatalf("other bot saw bot_iso's private memory: %s", recalled)
	}
}

func TestBotContainerAndKnowledgeToolClassification(t *testing.T) {
	// Container bots must not expose host-path knowledge import/export tools.
	for _, tool := range []string{
		"knowledge_import_files",
		"knowledge_import_directory",
		"knowledge_import_package",
		"knowledge_export",
		"host_knowledge_ingest_local",
	} {
		if !botHostSystemTool(tool) {
			t.Fatalf("botHostSystemTool(%q) = false, want true", tool)
		}
	}

	// desktop_mode=none and logged-in-browser guards must treat knowledge_save_urls
	// consistently with knowledge_save_url.
	if noneDesktopDropsTool("knowledge_save_urls") {
		t.Fatal("noneDesktopDropsTool(knowledge_save_urls) = true, want false")
	}
	if !desktopLeavesLoggedInBrowser("knowledge_save_urls") {
		t.Fatal("desktopLeavesLoggedInBrowser(knowledge_save_urls) = false, want true (consistent with knowledge_save_url)")
	}

	// Read-only knowledge tools must be classified read-only.
	for _, tool := range []string{
		"knowledge_list_sources",
		"knowledge_source_detail",
		"knowledge_stats",
		"knowledge_list_source_labels",
		"knowledge_list_import_batches",
		"knowledge_list_import_items",
	} {
		if !coreToolReadsOnly(tool) {
			t.Fatalf("coreToolReadsOnly(%q) = false, want true", tool)
		}
	}
}

type pagedFakeKnowledgeStore struct {
	noOpKnowledgeStore
	sources []knowledge.Source
	batches []knowledge.ImportBatch
}

func (f *pagedFakeKnowledgeStore) ListSourceLabels(_ context.Context, opts knowledge.ListSourcesOptions) ([]knowledge.SourceLabelSummary, error) {
	counts := map[string]*knowledge.SourceLabelSummary{}
	for _, src := range f.sources {
		if opts.TenantID != "" && src.TenantID != opts.TenantID {
			continue
		}
		if opts.OwnerID != "" && src.OwnerID != opts.OwnerID {
			continue
		}
		for _, lbl := range src.Labels {
			agg, ok := counts[lbl]
			if !ok {
				agg = &knowledge.SourceLabelSummary{Label: lbl}
				counts[lbl] = agg
			}
			agg.Count++
			agg.SourceIDs = append(agg.SourceIDs, src.ID)
			agg.SourceNames = append(agg.SourceNames, src.Title)
		}
	}
	out := make([]knowledge.SourceLabelSummary, 0, len(counts))
	for _, v := range counts {
		out = append(out, *v)
	}
	return out, nil
}

func (f *pagedFakeKnowledgeStore) ListImportBatches(_ context.Context, limit int) ([]knowledge.ImportBatch, error) {
	if limit > 0 && limit < len(f.batches) {
		return f.batches[:limit], nil
	}
	return f.batches, nil
}

func (f *pagedFakeKnowledgeStore) ListSources(_ context.Context, opts knowledge.ListSourcesOptions) ([]knowledge.Source, error) {
	filtered := make([]knowledge.Source, 0, len(f.sources))
	for _, src := range f.sources {
		if opts.TenantID != "" && src.TenantID != opts.TenantID {
			continue
		}
		if opts.OwnerID != "" && src.OwnerID != opts.OwnerID {
			continue
		}
		if opts.SourceID != "" && src.ID != opts.SourceID {
			continue
		}
		filtered = append(filtered, src)
	}
	if opts.Offset >= len(filtered) {
		return nil, nil
	}
	end := len(filtered)
	if opts.Limit > 0 && opts.Offset+opts.Limit < end {
		end = opts.Offset + opts.Limit
	}
	return filtered[opts.Offset:end], nil
}

func (f *pagedFakeKnowledgeStore) GetSource(_ context.Context, id string) (knowledge.Source, error) {
	for _, src := range f.sources {
		if src.ID == id {
			return src, nil
		}
	}
	return knowledge.Source{}, fmt.Errorf("source %s not found", id)
}

func TestKnowledgeToolsBridgeHubPrincipalAndPaginateStatsPast500(t *testing.T) {
	sources := make([]knowledge.Source, 0, 560)
	for i := 0; i < 550; i++ {
		sources = append(sources, knowledge.Source{
			ID:       fmt.Sprintf("src_srv_%03d", i),
			TenantID: "srv_t1",
			OwnerID:  "srv_u1",
			Title:    fmt.Sprintf("Srv Doc %d", i),
			Kind:     "text",
			Status:   "active",
		})
	}
	// Hub-uploaded source stored under Hub's tenant/user identity.
	sources = append(sources, knowledge.Source{
		ID:       "src_hub_only",
		TenantID: "hub_t9",
		OwnerID:  "hub_u9",
		Title:    "Hub 上传的产品白皮书",
		Kind:     "document",
		Status:   "active",
		Labels:   []string{"hub-release"},
	})

	fake := &pagedFakeKnowledgeStore{
		sources: sources,
		batches: []knowledge.ImportBatch{
			{ID: "batch_srv", TenantID: "srv_t1", OwnerID: "srv_u1"},
			{ID: "batch_hub", TenantID: "hub_t9", OwnerID: "hub_u9"},
			{ID: "batch_other", TenantID: "other_t", OwnerID: "other_u"},
		},
	}
	cb := &coreAgentCallbacks{
		ctx:            context.Background(),
		principal:      Principal{TenantID: "srv_t1", UserID: "srv_u1"},
		instance:       Instance{ID: "inst1", Metadata: map[string]string{"hub_tenant_id": "hub_t9", "hub_user_id": "hub_u9"}},
		knowledgeStore: fake,
	}

	// Ownership & read check must see the Hub-scoped source.
	if _, err := cb.knowledgeSourceForRead("src_hub_only"); err != nil {
		t.Fatalf("knowledgeSourceForRead failed to bridge Hub scope: %v", err)
	}

	// Stats must paginate past 500 and include both scopes (550 + 1 = 551).
	rawStats := cb.executeKnowledgeStats(map[string]interface{}{})
	var parsed struct {
		Stats struct {
			Sources int `json:"sources"`
		} `json:"stats"`
	}
	if err := json.Unmarshal([]byte(rawStats), &parsed); err != nil {
		t.Fatalf("unmarshal stats %q: %v", rawStats, err)
	}
	if parsed.Stats.Sources != 551 {
		t.Fatalf("sources = %d, want 551 (550 srv + 1 hub); raw=%s", parsed.Stats.Sources, rawStats)
	}

	// ListSourceLabels and ListImportBatches must also include the linked Hub scope
	// while still excluding unrelated users' batches.
	rawLabels := cb.executeKnowledgeListSourceLabels(map[string]interface{}{})
	if !strings.Contains(rawLabels, "hub-release") {
		t.Fatalf("executeKnowledgeListSourceLabels missed Hub label: %s", rawLabels)
	}
	rawBatches := cb.executeKnowledgeListImportBatches(map[string]interface{}{"limit": 20})
	if !strings.Contains(rawBatches, "batch_srv") || !strings.Contains(rawBatches, "batch_hub") || strings.Contains(rawBatches, "batch_other") {
		t.Fatalf("executeKnowledgeListImportBatches scope mismatch: %s", rawBatches)
	}
}

func TestIntakeFastPathNotBlockedByTimerAndPassesEarlierAndStyle(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{
		Name:     "Inst",
		Metadata: map[string]string{"hub_bot_style_soul": "像老朋友一样说话"},
	})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Register a background timer commitment (NOT a pending answer).
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-timer-1",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_st",
		SessionID: sess.ID,
		Title:     "每早9点发日报",
		Request:   "每天早上9点整理日报发我",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitTimer, c.ID); err != nil {
		t.Fatalf("park timer commitment: %v", err)
	}

	// Save bot-scoped preference and instruction memories (with a tag on one) so
	// we verify both flow into small talk and UpdateUserMemory preserves omitted tags.
	prefView, err := svc.SaveUserMemory(ctx, p, UserMemorySaveInput{
		Content:  "每次打招呼都带一点幽默感",
		Category: "preference",
		Tags:     []string{"desktop_note", "tone"},
		BotID:    "bot_st",
	})
	if err != nil {
		t.Fatalf("SaveUserMemory preference: %v", err)
	}
	editedView, err := svc.UpdateUserMemory(ctx, p, prefView.ID, UserMemorySaveInput{
		Content:  "每次打招呼都带一点幽默感，别太客套",
		Category: "preference",
		BotID:    "bot_st",
	})
	if err != nil {
		t.Fatalf("UpdateUserMemory nil tags: %v", err)
	}
	if len(editedView.Tags) != 2 || editedView.Tags[0] != "desktop_note" {
		t.Fatalf("UpdateUserMemory with nil Tags wiped existing tags: %+v", editedView.Tags)
	}
	if _, err := svc.SaveUserMemory(ctx, p, UserMemorySaveInput{
		Content:  "回复控制在两句话以内",
		Category: "instruction",
		BotID:    "bot_st",
	}); err != nil {
		t.Fatalf("SaveUserMemory instruction: %v", err)
	}

	var gotSystem, gotUser string
	got, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{
		BotID:   "bot_st",
		Content: "你好呀",
		Lang:    "zh-Hans",
		Earlier: []string{"user: 昨天聊到去杭州玩", "assistant: 杭州西湖这周天气不错"},
	}, func(_ context.Context, system, user string) (string, error) {
		gotSystem, gotUser = system, user
		return `{"kind":"reply","run":0,"instruction":"","ack":"你好呀，昨天说的杭州行程定了吗？","told":"你好呀，昨天说的杭州行程定了吗？","pace":"reply"}`, nil
	})
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	if got.Kind != "reply" {
		t.Fatalf("greeting with open timer became %+v, want reply", got)
	}
	if !IsBotIntakeDecisionPrompt(gotSystem) {
		t.Fatalf("expected unified LLM decision prompt (zero keyword bypass), got:\n%s", gotSystem)
	}
	if !strings.Contains(gotUser, "像老朋友一样说话") {
		t.Fatalf("intake prompt missing bot style persona:\n%s", gotUser)
	}
	if !strings.Contains(gotUser, "每次打招呼都带一点幽默感") {
		t.Fatalf("intake prompt missing saved preference memory:\n%s", gotUser)
	}
	if !strings.Contains(gotUser, "回复控制在两句话以内") {
		t.Fatalf("intake prompt missing saved instruction memory:\n%s", gotUser)
	}
	if !strings.Contains(gotUser, "昨天聊到去杭州玩") {
		t.Fatalf("intake prompt missing earlier conversation context:\n%s", gotUser)
	}

	// Bare continue with no live run stays kind="continue" (so Hub answers NothingRunningReply),
	// while supplement/change with no live run falls back to kind="new" preserving instruction.
	bareCont := normalizeBotIntake(BotIntake{Kind: "continue", Ack: "好"}, "继续", nil, nil, nil)
	if bareCont.Kind != "continue" || bareCont.RunID != "" {
		t.Fatalf("bare continue with no live run = %+v, want kind=continue run_id=''", bareCont)
	}
	suppEnded := normalizeBotIntake(BotIntake{Kind: "supplement", RunID: "run_gone", Instruction: "顺便导出成CSV"}, "顺便导出成CSV", nil, nil, nil)
	if suppEnded.Kind != "new" || suppEnded.Instruction != "顺便导出成CSV" {
		t.Fatalf("supplement after run ended = %+v, want kind=new with instruction preserved", suppEnded)
	}
}

func TestPromptMemorySnapshotRefreshesForNewConversationWhileKeepingActiveConversationFrozen(t *testing.T) {
	agent.ResetPromptPrefixPins()
	t.Cleanup(agent.ResetPromptPrefixPins)
	memory.ResetDesktopBooks()
	t.Cleanup(memory.ResetDesktopBooks)

	memStore, err := memory.NewStore(filepath.Join(t.TempDir(), "mem.json"))
	if err != nil {
		t.Fatalf("memory.NewStore: %v", err)
	}
	defer memStore.Stop()

	const botID = "bot_fresh_mem"
	if err := memStore.Save(memory.Entry{
		ID:       "m_initial",
		Content:  "initial preference alpha",
		Category: memory.CategoryPreference,
		OwnerID:  botID,
	}); err != nil {
		t.Fatalf("Save initial: %v", err)
	}

	makeCB := func(sessionID string) *coreAgentCallbacks {
		return &coreAgentCallbacks{
			memory: memStore,
			botID:  botID,
			instance: Instance{
				ID:       "inst_mem",
				Metadata: map[string]string{"bot_id": botID},
			},
			session: Session{
				ID: sessionID,
			},
		}
	}

	// Session 1 Turn 1 pins the initial memory snapshot.
	cb1 := makeCB("sess_1")
	snap1Turn1 := cb1.promptMemorySnapshot()
	if !strings.Contains(snap1Turn1, "initial preference alpha") {
		t.Fatalf("session 1 turn 1 missing initial memory:\n%s", snap1Turn1)
	}
	dec1 := agent.PrepareConversationPrefix(cb1.promptPrefixMeta(), agent.PromptPrefixInput{
		Segments: agent.PromptPrefixSegments{
			Tools:          "[]",
			System:         "sys",
			MemorySnapshot: snap1Turn1,
			FirstMessage:   "user: hi",
		},
		ProvideTools:  true,
		ProvideSystem: true,
		ProvideMemory: true,
		ProvideFirst:  true,
	})
	if dec1.Send.MemorySnapshot != snap1Turn1 {
		t.Fatalf("session 1 turn 1 pin mismatch")
	}

	// Simulate an external Web UI memory addition and edit while Session 1 is active.
	if err := memStore.Save(memory.Entry{
		ID:       "m_added",
		Content:  "brand new preference beta",
		Category: memory.CategoryPreference,
		OwnerID:  botID,
	}); err != nil {
		t.Fatalf("Save added: %v", err)
	}
	if err := memStore.Update("m_initial", "edited preference alpha-v2", memory.CategoryPreference, nil); err != nil {
		t.Fatalf("Update initial: %v", err)
	}

	// Session 1 Turn 2 must keep its frozen KV prefix (zero unexpected changes).
	snap1Turn2 := cb1.promptMemorySnapshot()
	if snap1Turn2 != snap1Turn1 {
		t.Fatalf("session 1 turn 2 mutated frozen snapshot:\ngot:  %s\nwant: %s", snap1Turn2, snap1Turn1)
	}
	agent.PrepareConversationPrefix(cb1.promptPrefixMeta(), agent.PromptPrefixInput{
		Segments: agent.PromptPrefixSegments{
			Tools:          "[]",
			System:         "sys",
			MemorySnapshot: snap1Turn2,
			FirstMessage:   "user: hi",
		},
		ProvideTools:  true,
		ProvideSystem: true,
		ProvideMemory: true,
		ProvideFirst:  true,
	})
	if got := agent.PromptPrefixUnexpectedTotal(agent.PromptSegmentMemorySnapshot, "", ""); got != 0 {
		t.Fatalf("unexpected memory_snapshot changes for active session = %d, want 0", got)
	}

	// Session 2 Turn 1 (brand new conversation on the SAME bot!) must immediately
	// see the newly added and edited memory without restarting the process.
	cb2 := makeCB("sess_2")
	snap2Turn1 := cb2.promptMemorySnapshot()
	if !strings.Contains(snap2Turn1, "brand new preference beta") {
		t.Fatalf("session 2 turn 1 missed newly added memory:\n%s", snap2Turn1)
	}
	if !strings.Contains(snap2Turn1, "edited preference alpha-v2") {
		t.Fatalf("session 2 turn 1 missed externally edited memory:\n%s", snap2Turn1)
	}
}
