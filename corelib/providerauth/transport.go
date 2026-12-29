package providerauth

import (
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/windsurf"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// ApplyToMaclawConfig populates vendor-specific account/device context fields
// on cfg from cred so vendor transports and header helpers (WorkBuddy, Qoder,
// Trae, LobsterAI, etc.) carry the full authenticated session identity.
func ApplyToMaclawConfig(cfg *corelib.MaclawLLMConfig, cred Credential) {
	if cfg == nil {
		return
	}
	kind := NormalizeAuthKind(cred.AuthKind)
	if IsOAuthKind(kind) {
		cfg.AuthType = "oauth"
	}
	if tok := cred.EffectiveAccessToken(); tok != "" && strings.TrimSpace(cfg.Key) == "" {
		cfg.Key = tok
	}
	switch kind {
	case AuthKindWorkBuddy:
		profile := workbuddyProfileForEdition(cred.Edition, cfg.URL)
		cfg.WorkBuddyOrigin = profile.Origin
		cfg.WorkBuddyUserID = strings.TrimSpace(cred.UserID)
		cfg.WorkBuddyEnterpriseID = strings.TrimSpace(cred.EnterpriseID)
		cfg.WorkBuddyDomain = strings.TrimSpace(cred.Domain)
		cfg.WorkBuddyRefreshToken = strings.TrimSpace(cred.RefreshToken)
	case AuthKindQoder:
		cfg.QoderMachineID = strings.TrimSpace(cred.MachineID)
		cfg.QoderUserID = strings.TrimSpace(cred.UserID)
	case AuthKindTrae:
		cfg.TraeMachineID = strings.TrimSpace(cred.MachineID)
		cfg.TraeDeviceID = strings.TrimSpace(cred.DeviceID)
		cfg.TraeUserID = strings.TrimSpace(cred.UserID)
		cfg.TraeRefreshToken = strings.TrimSpace(cred.RefreshToken)
	case AuthKindLobsterAI:
		cfg.LobsterAISessionUUID = strings.TrimSpace(cred.SessionUUID)
		cfg.LobsterAIFirstKeyfrom = strings.TrimSpace(cred.FirstKeyfrom)
		cfg.LobsterAIUserID = strings.TrimSpace(cred.UserID)
	}
}

// PrepareHTTPClient wraps base with any vendor-specific HTTP RoundTripper
// required by cred (Devin/Windsurf protobuf, Qoder signed /algo, Trae SOLO,
// LobsterAI rewrite, WorkBuddy headers).
func PrepareHTTPClient(base *http.Client, cred Credential, apiURL string) *http.Client {
	if base == nil {
		base = &http.Client{}
	}
	kind := NormalizeAuthKind(cred.AuthKind)
	cfg := corelib.MaclawLLMConfig{
		URL:      strings.TrimSpace(apiURL),
		Key:      cred.EffectiveAccessToken(),
		AuthType: "oauth",
	}
	ApplyToMaclawConfig(&cfg, cred)
	switch kind {
	case AuthKindDevin:
		return windsurf.WrapClient(base)
	case AuthKindQoder:
		return qoder.WrapClientForConfig(base, cfg)
	case AuthKindTrae:
		return trae.WrapClientForConfig(base, cfg)
	case AuthKindLobsterAI:
		return lobsterai.WrapClientForConfig(base, cfg)
	case AuthKindWorkBuddy:
		return workbuddy.WrapClient(base)
	default:
		if windsurf.MatchesProvider("", apiURL) {
			return windsurf.WrapClient(base)
		}
		return base
	}
}

// ApplyAuthHeaders sets Authorization / x-api-key and provider-specific headers
// on req for cred.
func ApplyAuthHeaders(req *http.Request, cred Credential, protocol string) {
	if req == nil {
		return
	}
	token := cred.EffectiveAccessToken()
	kind := NormalizeAuthKind(cred.AuthKind)
	proto := strings.ToLower(strings.TrimSpace(protocol))

	switch proto {
	case "anthropic":
		if kind == AuthKindAnthropicOAuth || kind == AuthKindMiniMaxCode {
			req.Header.Del("x-api-key")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			if kind == AuthKindAnthropicOAuth {
				req.Header.Set("anthropic-beta", "oauth-2025-04-20")
			}
		} else if token != "" {
			req.Header.Set("x-api-key", token)
		}
	default:
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	switch kind {
	case AuthKindGitHubCopilot:
		req.Header.Set("Copilot-Integration-Id", "vscode-chat")
		req.Header.Set("Editor-Version", "vscode/1.99.0")
		req.Header.Set("Editor-Plugin-Version", "copilot-chat/0.26.0")
		req.Header.Set("Openai-Intent", "conversation-panel")
	case AuthKindXAIGrok:
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	case AuthKindKimiCode:
		llm.ApplyProviderAuthHeaders(req, corelib.MaclawLLMConfig{
			URL:          kimicode.DefaultBaseURL,
			ProviderName: "Kimi Code",
			Key:          token,
			AuthType:     "oauth",
		})
	case AuthKindDevEcoCode:
		llm.ApplyProviderAuthHeaders(req, corelib.MaclawLLMConfig{
			URL:          devecocode.APIBase,
			ProviderName: "DevEco Code",
			Key:          token,
			AuthType:     "oauth",
		})
	case AuthKindWorkBuddy:
		wbCfg := corelib.MaclawLLMConfig{
			URL:      req.URL.String(),
			Key:      token,
			AuthType: "oauth",
		}
		ApplyToMaclawConfig(&wbCfg, cred)
		workbuddy.ApplyHeaders(req.Header, wbCfg)
	}
}

type authHeaderTransport struct {
	base     http.RoundTripper
	cred     Credential
	protocol string
}

func (t *authHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	ApplyAuthHeaders(clone, t.cred, t.protocol)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

// WrapClientWithAuth wraps base with both vendor-specific RoundTrippers
// (Devin, Qoder, Trae, LobsterAI, WorkBuddy) and automatic per-request auth
// header injection (Anthropic OAuth Bearer+beta, GitHub Copilot headers,
// xAI-Grok, Kimi Code, DevEco Code, etc.).
func WrapClientWithAuth(base *http.Client, cred Credential, protocol, apiURL string) *http.Client {
	wrapped := PrepareHTTPClient(base, cred, apiURL)
	cp := *wrapped
	cp.Transport = &authHeaderTransport{
		base:     wrapped.Transport,
		cred:     cred,
		protocol: protocol,
	}
	return &cp
}
