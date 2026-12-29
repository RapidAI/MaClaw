package botmgmt

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/providerauth"
)

type cleanMemSettings struct {
	m map[string]string
}

func (c *cleanMemSettings) Get(_ context.Context, key string) (string, error) {
	if c.m == nil {
		return "", nil
	}
	return c.m[key], nil
}

func (c *cleanMemSettings) Set(_ context.Context, key, valueJSON string) error {
	if c.m == nil {
		c.m = map[string]string{}
	}
	c.m[key] = valueJSON
	return nil
}

func TestLLMOAuthManualSaveRedactsAndPreserves(t *testing.T) {
	svc := NewService(&cleanMemSettings{})
	ctx := context.Background()
	exp := time.Now().Add(time.Hour).Unix()

	view, err := svc.SaveLLMSettings(ctx, "tenant-a", "lp_oauth00001", []LLMProviderInput{{
		ID:                 "lp_oauth00001",
		Name:               "OpenAI Codex",
		AuthKind:           providerauth.AuthKindOpenAIOAuth,
		Protocol:           "openai",
		WireAPI:            "responses",
		URL:                "https://chatgpt.com/backend-api/codex",
		Model:              "gpt-5.6-luna",
		ManualAccessToken:  "at-secret-1",
		ManualRefreshToken: "rt-secret-1",
		ManualExpiresAt:    exp,
		ManualEmail:        "ops@example.com",
	}}, nil, nil)
	if err != nil {
		t.Fatalf("SaveLLMSettings failed: %v", err)
	}
	if len(view.LLM.Providers) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(view.LLM.Providers))
	}
	got := view.LLM.Providers[0]
	if got.AuthKind != providerauth.AuthKindOpenAIOAuth || !got.KeySet || !got.HasRefreshToken || !got.SupportsRefresh {
		t.Fatalf("unexpected view: %+v", got)
	}
	if got.TokenExpiresAt != exp || got.AccountLabel != "ops@example.com" {
		t.Fatalf("unexpected metadata: %+v", got)
	}
	rawView, _ := json.Marshal(view)
	if strings.Contains(string(rawView), "at-secret-1") || strings.Contains(string(rawView), "rt-secret-1") {
		t.Fatalf("view leaked OAuth tokens: %s", rawView)
	}

	// Re-save with blank manual tokens must preserve stored credentials.
	view2, err := svc.SaveLLMSettings(ctx, "tenant-a", "lp_oauth00001", []LLMProviderInput{{
		ID:       "lp_oauth00001",
		Name:     "OpenAI Codex",
		AuthKind: providerauth.AuthKindOpenAIOAuth,
		Protocol: "openai",
		WireAPI:  "responses",
		URL:      "https://chatgpt.com/backend-api/codex",
		Model:    "gpt-5.6-luna",
	}}, nil, nil)
	if err != nil {
		t.Fatalf("re-save failed: %v", err)
	}
	if !view2.LLM.Providers[0].HasRefreshToken || !view2.LLM.Providers[0].KeySet {
		t.Fatalf("re-save lost stored OAuth credentials: %+v", view2.LLM.Providers[0])
	}
}

func TestLLMOAuthHubRelayWireAndStableStamp(t *testing.T) {
	item := llmProvider{
		ID:       "lp_oauth00002",
		Name:     "Kimi Code",
		Protocol: "openai",
		URL:      "https://api.kimi.com/coding/v1",
		Key:      "at-1",
		Model:    "kimi-for-coding",
		AuthKind: providerauth.AuthKindKimiCode,
		Auth: &providerauth.Credential{
			AuthKind:     providerauth.AuthKindKimiCode,
			AccessToken:  "at-1",
			RefreshToken: "rt-1",
		},
	}
	wire := llmProviderWireForHub(item, "https://hub.example.com/api/llm/v1", "viewer-tok-99")
	if wire["url"] != "https://hub.example.com/api/llm/v1/bot-provider/lp_oauth00002" {
		t.Fatalf("relay url = %v", wire["url"])
	}
	if wire["key"] != "viewer-tok-99" {
		t.Fatalf("relay key = %v", wire["key"])
	}
	if wire["protocol"] != "openai" {
		t.Fatalf("relay protocol = %v", wire["protocol"])
	}

	// Rotating the access token must keep llmConfigStamp unchanged for relayed providers.
	s1 := llmConfigStamp(llmSettings{Current: item.ID, Providers: []llmProvider{item}})
	item.Key = "at-2-rotated"
	item.Auth.AccessToken = "at-2-rotated"
	s2 := llmConfigStamp(llmSettings{Current: item.ID, Providers: []llmProvider{item}})
	if s1 != s2 {
		t.Fatalf("expected stable stamp across OAuth token rotation: %s vs %s", s1, s2)
	}
}

func TestLLMOAuthDomainStoreIsolatesSecrets(t *testing.T) {
	rec := record{
		LLM: llmSettings{
			Current: "lp_oauth00003",
			Providers: []llmProvider{{
				ID:       "lp_oauth00003",
				Name:     "Anthropic OAuth",
				Protocol: "anthropic",
				URL:      "https://api.anthropic.com",
				Key:      "ant-at-1",
				Model:    "claude-sonnet-4-5-20250514",
				AuthKind: providerauth.AuthKindAnthropicOAuth,
				Auth: &providerauth.Credential{
					AuthKind:     providerauth.AuthKindAnthropicOAuth,
					AccessToken:  "ant-at-1",
					RefreshToken: "ant-rt-1",
					ExpiresAt:    1799999999,
				},
			}},
		},
	}
	st, err := recordToDomainState("tenant-a", rec, false)
	if err != nil {
		t.Fatalf("recordToDomainState: %v", err)
	}
	if strings.Contains(st.Meta.ExtraJSON, "ant-at-1") || strings.Contains(st.Meta.ExtraJSON, "ant-rt-1") {
		t.Fatalf("Meta.ExtraJSON leaked OAuth secrets: %s", st.Meta.ExtraJSON)
	}
	restored, err := domainStateToRecord(st)
	if err != nil {
		t.Fatalf("domainStateToRecord: %v", err)
	}
	if len(restored.LLM.Providers) != 1 || restored.LLM.Providers[0].Auth == nil {
		t.Fatalf("failed to restore OAuth auth credential: %+v", restored.LLM.Providers)
	}
	if restored.LLM.Providers[0].Auth.RefreshToken != "ant-rt-1" || restored.LLM.Providers[0].Key != "ant-at-1" {
		t.Fatalf("restored credential mismatch: %+v", restored.LLM.Providers[0].Auth)
	}
}
