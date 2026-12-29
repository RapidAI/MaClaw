package llmservice

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
)

func TestUnifiedOAuthRoundTripAndMerge(t *testing.T) {
	svc := NewService(nil)
	p := llmpool.ProviderConfig{
		ID:                "openai-codex-1",
		Name:              "OpenAI Codex",
		AuthKind:          llmpool.ProviderAuthOpenAIOAuth,
		APIKey:            "at-1",
		OAuthRefreshToken: "rt-1",
		OAuthExpiresAt:    1800000000,
		OAuthEmail:        "admin@example.com",
	}
	if err := svc.ApplyOAuthLogin(&p, true); err != nil {
		t.Fatalf("ApplyOAuthLogin manual failed: %v", err)
	}
	if p.APIURL == "" || p.Protocol != "openai" || p.WireAPI != "responses" {
		t.Fatalf("preset defaults not applied: url=%q proto=%q wire=%q", p.APIURL, p.Protocol, p.WireAPI)
	}

	cred := ProviderToCredential(p)
	if cred == nil || cred.RefreshToken != "rt-1" || cred.AccessToken != "at-1" || cred.AuthKind != providerauth.AuthKindOpenAIOAuth {
		t.Fatalf("unexpected credential: %+v", cred)
	}

	// Updating without resending tokens must preserve stored OAuth tokens.
	incoming := llmpool.ProviderConfig{
		ID:       p.ID,
		Name:     "OpenAI Codex Renamed",
		AuthKind: llmpool.ProviderAuthOpenAIOAuth,
	}
	merged := mergeVendorAuth(p, incoming)
	if merged.APIKey != "at-1" || merged.OAuthRefreshToken != "rt-1" || merged.OAuthExpiresAt != 1800000000 {
		t.Fatalf("mergeVendorAuth lost OAuth tokens: %+v", merged)
	}

	// Switching to explicit api_key must clear OAuth secrets.
	switched := mergeVendorAuth(p, llmpool.ProviderConfig{
		ID:       p.ID,
		Name:     "Switched",
		AuthKind: llmpool.ProviderAuthAPIKey,
		APIKey:   "sk-static",
	})
	if switched.OAuthRefreshToken != "" || switched.OAuthExpiresAt != 0 {
		t.Fatalf("expected OAuth secrets cleared on switch to api_key: %+v", switched)
	}
}
