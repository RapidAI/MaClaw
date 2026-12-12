package oauth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestRefreshProviderTokenForTurnSkipsRowsWithoutDueRefresh(t *testing.T) {
	now := time.Now().Unix()
	cases := []struct {
		note     string
		provider corelib.MaclawLLMProvider
	}{
		{"fresh grant", corelib.MaclawLLMProvider{Name: "xAI-Grok", AuthType: "oauth", RefreshToken: "r", TokenExpiresAt: now + 3600}},
		{"no expiry info", corelib.MaclawLLMProvider{Name: "xAI-Grok", AuthType: "oauth", RefreshToken: "r", TokenExpiresAt: 0}},
		{"not oauth", corelib.MaclawLLMProvider{Name: "xAI-Grok", AuthType: "api_key", RefreshToken: "r", TokenExpiresAt: now - 10}},
	}
	for _, tc := range cases {
		got, refreshed, err := RefreshProviderTokenForTurn(context.Background(), tc.provider)
		if err != nil || refreshed {
			t.Fatalf("%s: refreshed=%v err=%v", tc.note, refreshed, err)
		}
		if got.Name != tc.provider.Name || got.RefreshToken != tc.provider.RefreshToken {
			t.Fatalf("%s: row changed: %+v", tc.note, got)
		}
	}
}

func TestRefreshProviderTokenForTurnRejectsEmptyRefreshToken(t *testing.T) {
	provider := corelib.MaclawLLMProvider{Name: "xAI-Grok", AuthType: "oauth", TokenExpiresAt: time.Now().Unix() - 10}
	_, _, err := RefreshProviderTokenForTurn(context.Background(), provider)
	if err == nil || !strings.Contains(err.Error(), "re-login") {
		t.Fatalf("error = %v, want a re-login hint", err)
	}
}

func TestRefreshProviderTokenForTurnRefusesDesktopOwnedProviders(t *testing.T) {
	// Kimi Code's refresh token is single-use and rotating: only the desktop
	// credential store may spend it. A remote machine must refuse.
	provider := corelib.MaclawLLMProvider{Name: "Kimi Code", AuthType: "oauth", RefreshToken: "r", TokenExpiresAt: time.Now().Unix() - 10}
	_, _, err := RefreshProviderTokenForTurn(context.Background(), provider)
	if err == nil || !strings.Contains(err.Error(), "not available on this machine") {
		t.Fatalf("error = %v, want a desktop-owned refusal", err)
	}
}
