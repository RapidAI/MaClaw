package providerauth

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestCatalogContainsOAuthAndAPIKeyPresets(t *testing.T) {
	cat := Catalog()
	if len(cat) < 20 {
		t.Fatalf("expected >= 20 presets, got %d", len(cat))
	}
	wantIDs := []string{
		"custom_api_key", "deepseek", "qwen",
		"openai_oauth", "anthropic_oauth", "github_copilot", "xai_grok",
		"kimi_code", "minimax_code_cn", "minimax_code_global",
		"workbuddy_china", "workbuddy_global", "qoder_china", "qoder_global",
		"trae_china", "trae_global", "lobsterai", "deveco_code",
		"gemini_ultra", "devin", "zhipu",
	}
	byID := map[string]Preset{}
	for _, p := range cat {
		byID[p.ID] = p
	}
	for _, id := range wantIDs {
		p, ok := byID[id]
		if !ok {
			t.Errorf("missing preset %q in catalog", id)
			continue
		}
		if p.Category == "oauth" && !p.SupportsManualToken {
			t.Errorf("oauth preset %q must support manual token entry", id)
		}
	}
}

func TestApplyManualInputAndNeedsRefresh(t *testing.T) {
	now := time.Now()
	cred := ApplyManualInput(nil, ManualInput{
		AuthKind:     "openai_oauth",
		AccessToken:  "at_1",
		RefreshToken: "rt_1",
		ExpiresAt:    now.Add(5 * time.Minute).Unix(),
	})
	if cred.AuthKind != AuthKindOpenAIOAuth {
		t.Fatalf("AuthKind = %q, want %q", cred.AuthKind, AuthKindOpenAIOAuth)
	}
	if !cred.NeedsRefresh(now) {
		t.Fatalf("expected NeedsRefresh=true when expiring in 5m (margin=15m)")
	}
	// Updating without AccessToken keeps existing AccessToken.
	cred2 := ApplyManualInput(cred, ManualInput{
		AuthKind:  "openai_oauth",
		ExpiresAt: now.Add(2 * time.Hour).Unix(),
	})
	if cred2.AccessToken != "at_1" || cred2.RefreshToken != "rt_1" {
		t.Fatalf("expected existing tokens preserved, got %+v", cred2)
	}
	if cred2.NeedsRefresh(now) {
		t.Fatalf("expected NeedsRefresh=false when expiring in 2h")
	}

	// Kimi Code short margin (6m)
	kimi := &Credential{
		AuthKind:     AuthKindKimiCode,
		AccessToken:  "k1",
		RefreshToken: "kr1",
		ExpiresAt:    now.Add(10 * time.Minute).Unix(),
	}
	if kimi.NeedsRefresh(now) {
		t.Fatalf("kimi with 10m remaining should not refresh yet (margin 6m)")
	}
	kimi.ExpiresAt = now.Add(4 * time.Minute).Unix()
	if !kimi.NeedsRefresh(now) {
		t.Fatalf("kimi with 4m remaining should refresh (margin 6m)")
	}
}

func TestKeepAlivePermanentFailureSuppressionAndReset(t *testing.T) {
	runner := NewKeepAliveRunner("test", nil)
	now := time.Now()
	fp1 := (&Credential{AuthKind: AuthKindOpenAIOAuth, RefreshToken: "rt-old"}).RefreshFingerprint()
	fp2 := (&Credential{AuthKind: AuthKindOpenAIOAuth, RefreshToken: "rt-new"}).RefreshFingerprint()

	runner.recordFailure("p1", fp1, errors.New("oauth error: invalid_grant"), now)
	if !runner.shouldSkip("p1", fp1, now.Add(24*time.Hour)) {
		t.Fatalf("expected permanent failure to suppress retries for same fingerprint")
	}
	if runner.shouldSkip("p1", fp2, now) {
		t.Fatalf("expected new refresh token fingerprint to clear permanent suppression")
	}
}

func TestRefreshGuardSkipsWhenAlreadyRotated(t *testing.T) {
	g := &RefreshGuard{}
	saved := false
	cred, rotated, err := g.EnsureFresh(
		context.Background(),
		"p1",
		"https://api.openai.com/v1",
		true,
		"old_token",
		func(context.Context) (*Credential, error) {
			return &Credential{
				AuthKind:     AuthKindOpenAIOAuth,
				AccessToken:  "new_token",
				RefreshToken: "rt_1",
				ExpiresAt:    time.Now().Add(time.Hour).Unix(),
			}, nil
		},
		func(context.Context, Credential) error {
			saved = true
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !rotated || cred.AccessToken != "new_token" || saved {
		t.Fatalf("expected deduped rotation without extra save, got rotated=%v saved=%v token=%q", rotated, saved, cred.AccessToken)
	}
}

func TestApplyAuthHeaders(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
	ApplyAuthHeaders(req, Credential{AuthKind: AuthKindAnthropicOAuth, AccessToken: "tok_ant"}, "anthropic")
	if got := req.Header.Get("Authorization"); got != "Bearer tok_ant" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := req.Header.Get("anthropic-beta"); got == "" {
		t.Fatalf("expected anthropic-beta header for Anthropic OAuth")
	}

	req2, _ := http.NewRequest(http.MethodPost, "https://api.githubcopilot.com/chat/completions", nil)
	ApplyAuthHeaders(req2, Credential{AuthKind: AuthKindGitHubCopilot, AccessToken: "gh_tok", RawAccessToken: "cop_tok"}, "openai")
	if got := req2.Header.Get("Authorization"); got != "Bearer cop_tok" {
		t.Fatalf("Copilot Authorization = %q, want Bearer cop_tok", got)
	}
	if got := req2.Header.Get("Copilot-Integration-Id"); got != "vscode-chat" {
		t.Fatalf("Copilot-Integration-Id = %q", got)
	}
}

type captureRoundTripper struct {
	lastReq *http.Request
}

func (c *captureRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	c.lastReq = req
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
}

func TestWrapClientWithAuthReplacesAnthropicAPIKeyHeader(t *testing.T) {
	capRT := &captureRoundTripper{}
	base := &http.Client{Transport: capRT}
	client := WrapClientWithAuth(base, Credential{
		AuthKind:    AuthKindAnthropicOAuth,
		AccessToken: "ant-oauth-tok",
	}, "anthropic", "https://api.anthropic.com")

	req, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
	req.Header.Set("x-api-key", "should-be-removed")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do failed: %v", err)
	}
	_ = resp.Body.Close()

	if got := capRT.lastReq.Header.Get("x-api-key"); got != "" {
		t.Fatalf("expected x-api-key removed for Anthropic OAuth, got %q", got)
	}
	if got := capRT.lastReq.Header.Get("Authorization"); got != "Bearer ant-oauth-tok" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := capRT.lastReq.Header.Get("anthropic-beta"); got == "" {
		t.Fatalf("expected anthropic-beta header")
	}
}

func TestApplyAuthHeadersWorkBuddyGlobalAccountContext(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.ai/v2/chat/completions", nil)
	ApplyAuthHeaders(req, Credential{
		AuthKind:     AuthKindWorkBuddy,
		Edition:      "global",
		AccessToken:  "wb-tok-1",
		RefreshToken: "wb-rt-1",
		UserID:       "uid-42",
		EnterpriseID: "ent-9",
		Domain:       "intl.example",
	}, "openai")
	if got := req.Header.Get("Authorization"); got != "Bearer wb-tok-1" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := req.Header.Get("X-User-Id"); got != "uid-42" {
		t.Fatalf("X-User-Id = %q, want uid-42", got)
	}
	if got := req.Header.Get("X-Enterprise-Id"); got != "ent-9" {
		t.Fatalf("X-Enterprise-Id = %q, want ent-9", got)
	}
	if got := req.Header.Get("X-Domain"); got != "intl.example" {
		t.Fatalf("X-Domain = %q, want intl.example", got)
	}
	if got := req.Header.Get("X-Product"); got == "" {
		t.Fatalf("expected X-Product header for WorkBuddy")
	}
}
