package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func primaryFixture(t *testing.T, bots []Bot) *Service {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots:   bots,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	return svc
}

func TestPrimaryBotIsEarliestCreatedUntilSet(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_late", Name: "晚", OwnerUserID: "alice", InstanceID: "inst_late", CreatedAt: "2026-01-01T18:00:00Z"},
		{ID: "bot_early", Name: "早", OwnerUserID: "alice", InstanceID: "inst_early", CreatedAt: "2026-01-02T00:00:00+08:00"},
		{ID: "bot_bad", Name: "坏", OwnerUserID: "alice", InstanceID: "inst_bad", CreatedAt: "not-a-time"},
		{ID: "bot_bob", Name: "别人", OwnerUserID: "bob", InstanceID: "inst_bob", CreatedAt: "2020-01-01T00:00:00Z"},
	})
	items, err := svc.ListBotsForUser(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %#v", items)
	}
	primary := 0
	var marked string
	for _, item := range items {
		if item.Primary {
			primary++
			marked = item.ID
		}
	}
	if primary != 1 || marked != "bot_early" {
		t.Fatalf("primary count=%d id=%s items=%#v", primary, marked, items)
	}
	raw, err := svc.System.Get(context.Background(), storageKey("tenant-a"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, `"primary"`) {
		t.Fatalf("primary was written onto the bot row: %s", raw)
	}

	if err := svc.SetPrimaryBot(context.Background(), "tenant-a", "alice", "bot_late"); err != nil {
		t.Fatal(err)
	}
	items, err = svc.ListBotsForUser(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	primary = 0
	marked = ""
	for _, item := range items {
		if item.Primary {
			primary++
			marked = item.ID
		}
	}
	if primary != 1 || marked != "bot_late" {
		t.Fatalf("after set primary count=%d id=%s", primary, marked)
	}
	raw, err = svc.System.Get(context.Background(), storageKey("tenant-a"))
	if err != nil || !strings.Contains(raw, `"primary_bot":{"alice":"bot_late"}`) {
		t.Fatalf("stored primary = %s err=%v", raw, err)
	}
}

func TestDeletePrimaryClearsTheSlotAndCreateDoesNotWriteIt(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_old", Name: "旧", OwnerUserID: "alice", InstanceID: "inst_old", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_new", Name: "新", OwnerUserID: "alice", InstanceID: "inst_new", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	if err := svc.SetPrimaryBot(context.Background(), "tenant-a", "alice", "bot_new"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_new"); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.System.Get(context.Background(), storageKey("tenant-a"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "bot_new") {
		t.Fatalf("deleted bot still stored: %s", raw)
	}
	var rec record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.PrimaryBot["alice"] != "" {
		t.Fatalf("primary slot = %#v", rec.PrimaryBot)
	}
	items, err := svc.ListBotsForUser(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || !items[0].Primary || items[0].ID != "bot_old" {
		t.Fatalf("remaining primary = %#v", items)
	}
}

func TestNonPrimaryCrossTalkReachesTheMainBotAndAResultKeepsTheStoredSender(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_other", Name: "次", OwnerUserID: "alice", InstanceID: "inst_other", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	// A non-primary bot messages the main bot directly now: peer traffic no
	// longer has to ride the main bot's turn.
	if _, err := svc.PostBotCrossTalk(context.Background(), "tenant-a", "alice", "bot_other", BotCrossNote{
		Kind: "notify", Target: "bot_main", Text: "看一下",
	}); err != nil {
		t.Fatalf("non-primary notify err = %v", err)
	}
	note, err := svc.PostBotCrossTalk(context.Background(), "tenant-a", "alice", "bot_main", BotCrossNote{
		Kind: "delegate", Target: "bot_other", Text: "装这个", Order: "在这台云桌面里装这个软件",
	})
	if err != nil {
		t.Fatal(err)
	}
	if note.Kind != "delegate" || note.From != "bot_main" || note.RunID != "" {
		t.Fatalf("note = %#v", note)
	}
	first, claimed, err := svc.ClaimBotCrossStart(context.Background(), "tenant-a", "alice", "bot_other", note.ID)
	if err != nil || !claimed || first.StartedAt == "" {
		t.Fatalf("first claim claimed=%v note=%#v err=%v", claimed, first, err)
	}
	second, claimed, err := svc.ClaimBotCrossStart(context.Background(), "tenant-a", "alice", "bot_other", note.ID)
	if err != nil || claimed || second.StartedAt != first.StartedAt {
		t.Fatalf("second claim claimed=%v started=%q first=%q err=%v", claimed, second.StartedAt, first.StartedAt, err)
	}
	if err := svc.SetPrimaryBot(context.Background(), "tenant-a", "alice", "bot_other"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_main"); err != nil {
		t.Fatal(err)
	}
	result, err := svc.PostBotCrossTalk(context.Background(), "tenant-a", "alice", "bot_other", BotCrossNote{
		Kind: "result", ReplyTo: note.ID, Text: "装好了。",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Kind != "result" || result.From != "bot_main" || result.Target != "bot_other" || result.ReplyTo != note.ID {
		t.Fatalf("result = %#v", result)
	}
}

func TestStaleCrossClaimCanBeTakenAgain(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_other", Name: "次", OwnerUserID: "alice", InstanceID: "inst_other", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	note, err := svc.PostBotCrossTalk(context.Background(), "tenant-a", "alice", "bot_main", BotCrossNote{
		Kind: "delegate", Target: "bot_other", Text: "打开页面", Order: "打开示例网站",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(context.Background(), "tenant-a", "alice", "bot_other", note.ID); err != nil || !claimed {
		t.Fatalf("claim claimed=%v err=%v", claimed, err)
	}
	svc.Now = func() time.Time { return time.Now().Add(31 * time.Second) }
	again, claimed, err := svc.ClaimBotCrossStart(context.Background(), "tenant-a", "alice", "bot_other", note.ID)
	if err != nil || !claimed || again.StartedAt == "" {
		t.Fatalf("stale claim claimed=%v note=%#v err=%v", claimed, again, err)
	}
}

func TestAnyBotReportsToPrimaryWithDedupeAndRateLimit(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
		{ID: "bot_x", Name: "X", OwnerUserID: "bob", InstanceID: "inst_x", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	note, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "done", Text: "发好了", Artifacts: []string{"/home/desktop/Desktop/shot.png"}, RunID: "run_1"})
	if err != nil {
		t.Fatal(err)
	}
	if note.Kind != "report" || note.From != "bot_pub" || note.Target != "bot_main" || note.Topic != "done" || note.RunID != "run_1" || len(note.Artifacts) != 1 {
		t.Fatalf("note = %#v", note)
	}
	dup, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "done", Text: "发好了", Artifacts: []string{"/home/desktop/Desktop/shot.png"}})
	if err != nil || !dup.Duplicate || dup.ID != note.ID {
		t.Fatalf("dup = %#v err=%v", dup, err)
	}
	// A non-primary bot reports through the user route too (no ErrNotPrimary).
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_pub", BotCrossNote{Kind: "report", Target: "main", Topic: "question", Text: "用哪个标题？"}); err != nil {
		t.Fatal(err)
	}
	// Primary reports to a peer.
	if n, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "report", Target: "bot_pub", Topic: "reply", Text: "用第一个"}); err != nil || n.Target != "bot_pub" {
		t.Fatalf("peer report %v %#v", err, n)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_x", BotCrossNote{Text: "hi"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner's instance err = %v", err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Text: "self"}); !errors.Is(err, ErrNoSuchBot) {
		t.Fatalf("self report err = %v", err)
	}
	for i := 0; i < reportPerHour; i++ {
		_, err = svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "progress", Text: "step " + time.Duration(i).String()})
		if err != nil {
			break
		}
	}
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate limit err = %v", err)
	}
	notes, err := svc.ListBotCrossNotes(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		if n.Duplicate {
			t.Fatal("duplicate flag must not be stored")
		}
	}
}

func TestBotMailboxReplaysUntilAcked(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	a, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "done", Text: "发好了"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{Topic: "question", Text: "标题?"})
	// Nobody read yet (GUI closed): both stay, read twice.
	for i := 0; i < 2; i++ {
		items, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
		if err != nil || len(items) != 2 || items[0].ID != a.ID {
			t.Fatalf("items=%v err=%v", items, err)
		}
	}
	items, _ := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_main", []string{a.ID}, false)
	if len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("after ack: %v", items)
	}
	all, _ := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, true)
	if len(all) != 2 || all[0].AckedAt == "" {
		t.Fatalf("all: %v", all)
	}
	// The peer reads its own mail through its instance.
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "report", Target: "bot_pub", Topic: "reply", Text: "用第一个", ReplyTo: b.ID}); err != nil {
		t.Fatal(err)
	}
	mine, err := svc.BotMailboxForInstance(ctx, "tenant-a", "alice", "inst_pub", nil)
	if err != nil || len(mine) != 1 || mine[0].Text != "用第一个" {
		t.Fatalf("peer mailbox %v %v", mine, err)
	}
	if mine, _ = svc.BotMailboxForInstance(ctx, "tenant-a", "alice", "inst_pub", []string{mine[0].ID}); len(mine) != 0 {
		t.Fatalf("acked mail replayed: %v", mine)
	}
}

func TestDelegatedRunEndReportsToPrimaryMailbox(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "导出订单", Order: "导出本月订单"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_42"); err != nil {
		t.Fatal(err)
	}
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_42", "succeeded", Reply{Text: "导出好了", TaskOutcome: "done", Files: []ReplyFile{{Name: "orders.csv"}}}, nil)
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_other", "succeeded", Reply{Text: "not delegated"}, nil)
	items, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%v err=%v", items, err)
	}
	if n := items[0]; n.Topic != "done" || n.From != "bot_pub" || n.ReplyTo != d.ID || n.RunID != "run_42" || len(n.Artifacts) != 1 || n.Artifacts[0] != "orders.csv" {
		t.Fatalf("report = %#v", n)
	}
}

func TestListBotsForUserIncludesResolvedLLMProvider(t *testing.T) {
	ctx := context.Background()
	writeRec := func(t *testing.T, rec record) *Service {
		t.Helper()
		rec.BaseURL = "http://example.invalid"
		rec.AccessToken = "tok"
		rec.AdminSecret = "adm"
		rec.Principals = []ownerPrincipal{{HubUserID: "alice", TenantID: "t", UserID: "u_alice"}}
		rec.Grants = []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}}
		rec.Bots = []Bot{{ID: "bot_1", Name: "一号", OwnerUserID: "alice", InstanceID: "inst_1", CreatedAt: "2026-01-01T00:00:00Z"}}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		settings := &memSettings{}
		if err := settings.Set(ctx, storageKey("tenant-a"), string(raw)); err != nil {
			t.Fatal(err)
		}
		return NewService(settings)
	}

	t.Run("default official service", func(t *testing.T) {
		svc := writeRec(t, record{})
		items, err := svc.ListBotsForUser(ctx, "tenant-a", "alice")
		if err != nil || len(items) != 1 {
			t.Fatalf("items=%#v err=%v", items, err)
		}
		if !items[0].LLMProviderOfficial || items[0].LLMProvider != "" {
			t.Fatalf("got provider=%q official=%v, want official=true", items[0].LLMProvider, items[0].LLMProviderOfficial)
		}
	})

	t.Run("default tenant provider", func(t *testing.T) {
		svc := writeRec(t, record{
			LLM: llmSettings{
				Current:   "p1",
				Providers: []llmProvider{{ID: "p1", Name: "DeepSeek", Key: "sk-test", Model: "deepseek-chat"}},
			},
		})
		items, err := svc.ListBotsForUser(ctx, "tenant-a", "alice")
		if err != nil || len(items) != 1 {
			t.Fatalf("items=%#v err=%v", items, err)
		}
		if items[0].LLMProvider != "DeepSeek" || items[0].LLMProviderOfficial {
			t.Fatalf("got provider=%q official=%v, want DeepSeek", items[0].LLMProvider, items[0].LLMProviderOfficial)
		}
	})

	t.Run("owner custom provider overrides tenant default", func(t *testing.T) {
		svc := writeRec(t, record{
			LLM: llmSettings{
				Current:   "p1",
				Providers: []llmProvider{{ID: "p1", Name: "DeepSeek", Key: "sk-test", Model: "deepseek-chat"}},
			},
			OwnerBotLLMs: map[string]*ownerBotLLM{
				"alice": {
					Mode:       "custom",
					Foreground: &ownerLLMOverride{Name: "我的OpenAI", Key: "sk-own", Model: "gpt-4o"},
				},
			},
		})
		items, err := svc.ListBotsForUser(ctx, "tenant-a", "alice")
		if err != nil || len(items) != 1 {
			t.Fatalf("items=%#v err=%v", items, err)
		}
		if items[0].LLMProvider != "我的OpenAI" || items[0].LLMProviderOfficial {
			t.Fatalf("got provider=%q official=%v, want 我的OpenAI", items[0].LLMProvider, items[0].LLMProviderOfficial)
		}
	})

	t.Run("custom foreground inherit falls back to service default not background", func(t *testing.T) {
		svc := writeRec(t, record{
			LLM: llmSettings{
				Current:   "p1",
				Providers: []llmProvider{{ID: "p1", Name: "DeepSeek", Key: "sk-test", Model: "deepseek-chat"}},
			},
			OwnerBotLLMs: map[string]*ownerBotLLM{
				"alice": {
					Mode:       "custom",
					Background: &ownerLLMOverride{Name: "MyBG", Key: "sk-bg", Model: "gpt-4o-mini"},
				},
			},
		})
		items, err := svc.ListBotsForUser(ctx, "tenant-a", "alice")
		if err != nil || len(items) != 1 {
			t.Fatalf("items=%#v err=%v", items, err)
		}
		if items[0].LLMProvider != "DeepSeek" || items[0].LLMProviderOfficial {
			t.Fatalf("got provider=%q official=%v, want DeepSeek", items[0].LLMProvider, items[0].LLMProviderOfficial)
		}
	})

	t.Run("tenant pinned foreground role wins over current", func(t *testing.T) {
		svc := writeRec(t, record{
			LLM: llmSettings{
				Current: "p1",
				Providers: []llmProvider{
					{ID: "p1", Name: "DeepSeek", Key: "sk-1", Model: "deepseek-chat"},
					{ID: "p2", Name: "Qwen", Key: "sk-2", Model: "qwen-max"},
				},
				Roles: LLMRoles{
					Foreground: LLMRoleAssignment{Mode: "pin", Provider: "p2"},
				},
			},
		})
		items, err := svc.ListBotsForUser(ctx, "tenant-a", "alice")
		if err != nil || len(items) != 1 {
			t.Fatalf("items=%#v err=%v", items, err)
		}
		if items[0].LLMProvider != "Qwen" || items[0].LLMProviderOfficial {
			t.Fatalf("got provider=%q official=%v, want Qwen", items[0].LLMProvider, items[0].LLMProviderOfficial)
		}
	})

	t.Run("owner custom official foreground overrides tenant provider", func(t *testing.T) {
		svc := writeRec(t, record{
			LLM: llmSettings{
				Current:   "p1",
				Providers: []llmProvider{{ID: "p1", Name: "DeepSeek", Key: "sk-test", Model: "deepseek-chat"}},
			},
			OwnerBotLLMs: map[string]*ownerBotLLM{
				"alice": {
					Mode:       "custom",
					Foreground: &ownerLLMOverride{Official: true, Model: "hub-default"},
				},
			},
		})
		items, err := svc.ListBotsForUser(ctx, "tenant-a", "alice")
		if err != nil || len(items) != 1 {
			t.Fatalf("items=%#v err=%v", items, err)
		}
		if !items[0].LLMProviderOfficial || items[0].LLMProvider != "" {
			t.Fatalf("got provider=%q official=%v, want official=true", items[0].LLMProvider, items[0].LLMProviderOfficial)
		}
	})
}
