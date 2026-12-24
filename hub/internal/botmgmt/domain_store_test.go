package botmgmt

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestRecordDomainSplitStripsSecretsAndRoundTrips(t *testing.T) {
	limit := 4
	rec := record{
		Version:        3,
		BaseURL:        "srv-main",
		AccessToken:    "tok-access-secret",
		AdminSecret:    "adm-secret-val",
		MaClawTenantID: "mc-t1",
		Connection: &connectionCredential{
			ID:        "c1",
			TenantID:  "mc-t1",
			UserID:    "u-c",
			APIKey:    "ak-1",
			APISecret: "sk-conn-secret",
		},
		Principals: []ownerPrincipal{
			{HubUserID: "u1", TenantID: "mc-t1", UserID: "su1", APIKey: "ak-u1", APISecret: "sk-u1-secret", LLMViewerToken: "vt-u1"},
		},
		Bots: []Bot{
			{ID: "bot_1", Name: "Alpha", InstanceID: "inst_1", OwnerUserID: "u1", DesktopMode: "isolated"},
		},
		Grants: []Grant{
			{ID: "g_1", Scope: "user", TargetID: "u1", DesktopBotLimit: &limit},
		},
		LLM: llmSettings{
			Current: "lp_1",
			Providers: []llmProvider{
				{ID: "lp_1", Name: "Custom", Protocol: "openai", URL: "llm-endpoint", Key: "sk-llm-secret", Model: "gpt-4o"},
			},
		},
		OwnerWebSearchStrategy: map[string]corelib.WebSearchStrategy{
			"u1": {Engines: []corelib.WebSearchEngineConfig{{ID: "brave", APIKey: "brave-secret-123"}}},
		},
		HubIdentities: map[string]srvHubIdentity{
			"public": {HubURL: "hub-endpoint", DesktopToken: "desk-token-secret", State: "delivered"},
		},
		SrvLinks: []srvLink{
			{ID: "srv_1", Name: "Extra", BaseURL: "extra-srv", AdminSecret: "extra-srv-secret"},
		},
	}

	st, err := recordToDomainState("t1", rec, false)
	if err != nil {
		t.Fatalf("recordToDomainState: %v", err)
	}
	for _, secret := range []string{
		"tok-access-secret", "adm-secret-val", "sk-conn-secret",
		"sk-u1-secret", "vt-u1", "sk-llm-secret",
		"brave-secret-123", "desk-token-secret", "extra-srv-secret",
	} {
		if strings.Contains(st.Meta.ExtraJSON, secret) {
			t.Fatalf("secret %q leaked into ExtraJSON: %s", secret, st.Meta.ExtraJSON)
		}
	}
	if len(st.Bots) != 1 || len(st.Grants) != 1 || len(st.Secrets) < 8 {
		t.Fatalf("unexpected split counts: bots=%d grants=%d secrets=%d", len(st.Bots), len(st.Grants), len(st.Secrets))
	}

	restored, err := domainStateToRecord(st)
	if err != nil {
		t.Fatalf("domainStateToRecord: %v", err)
	}
	if restored.Version != 3 || restored.AccessToken != rec.AccessToken || restored.AdminSecret != rec.AdminSecret {
		t.Fatalf("top-level restore mismatch")
	}
	if restored.Connection == nil || restored.Connection.APISecret != "sk-conn-secret" {
		t.Fatalf("connection restore mismatch")
	}
	if len(restored.Principals) != 1 || restored.Principals[0].APISecret != "sk-u1-secret" {
		t.Fatalf("principals restore mismatch")
	}
	if len(restored.LLM.Providers) != 1 || restored.LLM.Providers[0].Key != "sk-llm-secret" {
		t.Fatalf("llm provider key restore mismatch")
	}
	if got := restored.OwnerWebSearchStrategy["u1"].Engines; len(got) != 1 || got[0].APIKey != "brave-secret-123" {
		t.Fatalf("web search secret restore mismatch: %+v", got)
	}
	if restored.HubIdentities["public"].DesktopToken != "desk-token-secret" {
		t.Fatalf("hub identity token restore mismatch")
	}
	if len(restored.SrvLinks) != 1 || restored.SrvLinks[0].AdminSecret != "extra-srv-secret" {
		t.Fatalf("srv link secret restore mismatch")
	}
}

func TestMemoryFallbackEnforcesVersionCAS(t *testing.T) {
	ctx := context.Background()
	repo := &failingSettingsRepo{}
	svc := NewService(repo)
	tenantID := "tenant_mem_cas"

	r1, err := svc.load(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	r1.BaseURL = "v1"
	if err := svc.save(ctx, tenantID, r1); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	a, err := svc.load(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.load(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	a.BaseURL = "v2-a"
	if err := svc.save(ctx, tenantID, a); err != nil {
		t.Fatalf("save a: %v", err)
	}
	b.BaseURL = "v2-b"
	if err := svc.save(ctx, tenantID, b); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale save b = %v, want ErrVersionConflict", err)
	}
}

func TestTenantShardedLockAllowsConcurrentTenants(t *testing.T) {
	svc := &Service{}
	tA := "tenant_alpha"
	tB := "tenant_beta"
	if svc.tenantLocks.shard(tA) == svc.tenantLocks.shard(tB) {
		tB = "tenant_gamma"
	}
	svc.lockTenant(tA)
	defer svc.unlockTenant(tA)

	var entered atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		svc.lockTenant(tB)
		entered.Store(true)
		svc.unlockTenant(tB)
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		if !entered.Load() {
			t.Fatal("tenant B did not enter critical section")
		}
	case <-time.After(time.Second):
		t.Fatal("tenant B was blocked by tenant A's lock")
	}
}
