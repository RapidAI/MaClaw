// Package providerauth provides a unified LLM provider catalog, OAuth/account
// login session manager, credential refresh dispatcher, background keep-alive
// runner, and upstream HTTP transport helpers shared by Hub and HubCenter.
package providerauth

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/windsurf"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// Canonical auth_kind values shared across Hub, HubCenter, and frontend UIs.
const (
	AuthKindAPIKey         = "api_key"
	AuthKindOpenAIOAuth    = "openai_oauth"
	AuthKindAnthropicOAuth = "anthropic_oauth"
	AuthKindGitHubCopilot  = "github_copilot"
	AuthKindXAIGrok        = "xai_grok"
	AuthKindKimiCode       = "kimi_code"
	AuthKindMiniMaxCode    = "minimax_code"
	AuthKindWorkBuddy      = "workbuddy"
	AuthKindQoder          = "qoder"
	AuthKindTrae           = "trae"
	AuthKindLobsterAI      = "lobsterai"
	AuthKindDevEcoCode     = "deveco_code"
	AuthKindGeminiUltra    = "gemini_ultra"
	AuthKindDevin          = "devin"
	AuthKindZhipu          = "zhipu"
)

// Preset describes one built-in LLM provider template shown in Hub and HubCenter.
type Preset struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Category            string   `json:"category"` // "api_key" | "oauth"
	AuthKind            string   `json:"auth_kind"`
	Edition             string   `json:"edition,omitempty"`
	Protocol            string   `json:"protocol"` // "openai" | "anthropic" | "google_interactions"
	WireAPI             string   `json:"wire_api,omitempty"`
	DefaultURL          string   `json:"default_url"`
	DefaultModel        string   `json:"default_model,omitempty"`
	URLLocked           bool     `json:"url_locked,omitempty"`
	SupportsOAuthLogin  bool     `json:"supports_oauth_login,omitempty"`
	SupportsManualToken bool     `json:"supports_manual_token,omitempty"`
	SupportsRefresh     bool     `json:"supports_refresh,omitempty"`
	NeedsCallbackPaste  bool     `json:"needs_callback_paste,omitempty"`
	LoginMode           string   `json:"login_mode,omitempty"` // "api_key" | "device" | "browser_poll" | "pkce_paste" | "loopback_or_paste"
	SuggestedModels     []string `json:"suggested_models,omitempty"`
}

// NormalizeAuthKind maps legacy/blank/alias auth_kind values to canonical names.
func NormalizeAuthKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "api_key", "apikey", "static":
		return AuthKindAPIKey
	case "openai", "openai_oauth", "openai-oauth", "codex":
		return AuthKindOpenAIOAuth
	case "anthropic", "anthropic_oauth", "anthropic-oauth", "claude":
		return AuthKindAnthropicOAuth
	case "github_copilot", "github-copilot", "copilot":
		return AuthKindGitHubCopilot
	case "xai_grok", "xai-grok", "xai", "grok":
		return AuthKindXAIGrok
	case "kimi_code", "kimi-code":
		return AuthKindKimiCode
	case "minimax_code", "minimax-code":
		return AuthKindMiniMaxCode
	case "workbuddy":
		return AuthKindWorkBuddy
	case "qoder":
		return AuthKindQoder
	case "trae":
		return AuthKindTrae
	case "lobsterai":
		return AuthKindLobsterAI
	case "deveco_code", "deveco-code", "deveco":
		return AuthKindDevEcoCode
	case "gemini_ultra", "gemini-ultra", "google_ai_ultra":
		return AuthKindGeminiUltra
	case "devin", "windsurf":
		return AuthKindDevin
	case "zhipu", "zhipu_coding":
		return AuthKindZhipu
	default:
		return AuthKindAPIKey
	}
}

// IsOAuthKind reports whether authKind uses managed OAuth/account login
// credentials rather than a plain static API key.
func IsOAuthKind(authKind string) bool {
	kind := NormalizeAuthKind(authKind)
	return kind != "" && kind != AuthKindAPIKey
}

// SupportsAutoRefresh reports whether authKind has a refreshable token lifecycle.
func SupportsAutoRefresh(authKind string) bool {
	switch NormalizeAuthKind(authKind) {
	case AuthKindOpenAIOAuth,
		AuthKindAnthropicOAuth,
		AuthKindGitHubCopilot,
		AuthKindXAIGrok,
		AuthKindKimiCode,
		AuthKindMiniMaxCode,
		AuthKindWorkBuddy,
		AuthKindQoder,
		AuthKindTrae,
		AuthKindLobsterAI,
		AuthKindDevEcoCode,
		AuthKindGeminiUltra:
		return true
	default:
		return false
	}
}

// NeedsHubRelay reports whether a Hub MBot provider should be routed through
// Hub's relay endpoint rather than pushed directly to MaClawSrv.
// Every OAuth/account-login provider (and custom-transport provider like Devin)
// uses Hub relay so Hub remains the single refresher-of-record.
func NeedsHubRelay(authKind, apiURL string) bool {
	if IsOAuthKind(authKind) {
		return true
	}
	return windsurf.MatchesProvider("", apiURL)
}

// Catalog returns the unified list of LLM provider presets aligned with
// MaClaw GUI, grouped into OAuth/account-login providers and API Key presets.
func Catalog() []Preset {
	wbCN := workbuddy.ChinaProfile()
	wbGlobal := workbuddy.GlobalProfile()
	qoderCN := qoder.CNProfile()
	qoderGlobal := qoder.GlobalProfile()
	traeCN := trae.CNProfile()
	traeGlobal := trae.GlobalProfile()
	mmCN := minimaxcode.CN()
	mmGlobal := minimaxcode.Global()

	return []Preset{
		// --- Static API Key presets ---
		{
			ID:                  "custom_api_key",
			Name:                "自定义 API Key",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "",
			DefaultModel:        "",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "deepseek",
			Name:                "DeepSeek",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://api.deepseek.com/v1",
			DefaultModel:        "deepseek-v4-flash",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "qwen",
			Name:                "Qwen (通义千问)",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://dashscope.aliyuncs.com/compatible-mode/v1",
			DefaultModel:        "qwen3.8-flash",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "mistral",
			Name:                "Mistral AI",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://api.mistral.ai/v1",
			DefaultModel:        "mistral-large-latest",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "minimax",
			Name:                "MiniMax",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://api.minimaxi.com/v1",
			DefaultModel:        "MiniMax-M2.7",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "kimi",
			Name:                "Kimi",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://api.kimi.com/coding/v1",
			DefaultModel:        "kimi-for-coding",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "volcengine",
			Name:                "火山引擎 Agent Plan",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			WireAPI:             "responses",
			DefaultURL:          "https://ark.cn-beijing.volces.com/api/plan/v3",
			DefaultModel:        "glm-5.2",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "tencent_tokenplan",
			Name:                "腾讯TokenPlan",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://tokenhub.tencentmaas.com/plan/v3",
			DefaultModel:        "auto",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "xfyun",
			Name:                "讯飞星辰",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2",
			DefaultModel:        "astron-code-latest",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "teleai",
			Name:                "星辰大模型 (TeleAI)",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://api-maas.teleai.com.cn/v1",
			DefaultModel:        "TeleChat3-438B-A24B",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},
		{
			ID:                  "opencode",
			Name:                "OpenCode Zen",
			Category:            "api_key",
			AuthKind:            AuthKindAPIKey,
			Protocol:            "openai",
			DefaultURL:          "https://opencode.ai/zen/v1",
			DefaultModel:        "glm-5.3-flash-free",
			SupportsManualToken: true,
			LoginMode:           "api_key",
		},

		// --- OAuth / Account-Login presets ---
		{
			ID:                  "openai_oauth",
			Name:                "OpenAI (OAuth / Codex)",
			Category:            "oauth",
			AuthKind:            AuthKindOpenAIOAuth,
			Protocol:            "openai",
			WireAPI:             "responses",
			DefaultURL:          "https://chatgpt.com/backend-api/codex",
			DefaultModel:        "gpt-5.6-luna",
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "pkce_paste",
		},
		{
			ID:                  "anthropic_oauth",
			Name:                "Anthropic (Claude OAuth)",
			Category:            "oauth",
			AuthKind:            AuthKindAnthropicOAuth,
			Protocol:            "anthropic",
			DefaultURL:          "https://api.anthropic.com",
			DefaultModel:        "claude-sonnet-4-5-20250514",
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "pkce_paste",
		},
		{
			ID:                  "github_copilot",
			Name:                "GitHub Copilot",
			Category:            "oauth",
			AuthKind:            AuthKindGitHubCopilot,
			Protocol:            "openai",
			DefaultURL:          "https://api.githubcopilot.com",
			DefaultModel:        "claude-sonnet-4",
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "device",
		},
		{
			ID:                  "xai_grok",
			Name:                "xAI-Grok",
			Category:            "oauth",
			AuthKind:            AuthKindXAIGrok,
			Protocol:            "openai",
			WireAPI:             "responses",
			DefaultURL:          "https://api.x.ai/v1",
			DefaultModel:        "grok-4.7",
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "device",
		},
		{
			ID:                  "kimi_code",
			Name:                "Kimi Code",
			Category:            "oauth",
			AuthKind:            AuthKindKimiCode,
			Protocol:            "openai",
			DefaultURL:          kimicode.DefaultBaseURL,
			DefaultModel:        "kimi-for-coding",
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "device",
		},
		{
			ID:                  "minimax_code_cn",
			Name:                "MiniMax Code (国内版)",
			Category:            "oauth",
			AuthKind:            AuthKindMiniMaxCode,
			Edition:             "cn",
			Protocol:            "anthropic",
			DefaultURL:          mmCN.APIBase,
			DefaultModel:        "MiniMax-M4",
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "device",
		},
		{
			ID:                  "minimax_code_global",
			Name:                "MiniMax Code (国际版)",
			Category:            "oauth",
			AuthKind:            AuthKindMiniMaxCode,
			Edition:             "global",
			Protocol:            "anthropic",
			DefaultURL:          mmGlobal.APIBase,
			DefaultModel:        "MiniMax-M4",
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "device",
		},
		{
			ID:                  "workbuddy_china",
			Name:                "WorkBuddy (国内版)",
			Category:            "oauth",
			AuthKind:            AuthKindWorkBuddy,
			Edition:             "china",
			Protocol:            "openai",
			DefaultURL:          wbCN.ChatURL,
			DefaultModel:        wbCN.DefaultModel,
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "browser_poll",
		},
		{
			ID:                  "workbuddy_global",
			Name:                "WorkBuddy (国际版)",
			Category:            "oauth",
			AuthKind:            AuthKindWorkBuddy,
			Edition:             "global",
			Protocol:            "openai",
			DefaultURL:          wbGlobal.ChatURL,
			DefaultModel:        wbGlobal.DefaultModel,
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "browser_poll",
		},
		{
			ID:                  "qoder_china",
			Name:                "Qoder (国内版)",
			Category:            "oauth",
			AuthKind:            AuthKindQoder,
			Edition:             "china",
			Protocol:            "openai",
			DefaultURL:          qoderCN.ChatURL,
			DefaultModel:        "qwen3.8-max",
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "browser_poll",
		},
		{
			ID:                  "qoder_global",
			Name:                "Qoder (国际版)",
			Category:            "oauth",
			AuthKind:            AuthKindQoder,
			Edition:             "global",
			Protocol:            "openai",
			DefaultURL:          qoderGlobal.ChatURL,
			DefaultModel:        "qwen3.8-max",
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			LoginMode:           "browser_poll",
		},
		{
			ID:                  "trae_china",
			Name:                "Trae (国内版)",
			Category:            "oauth",
			AuthKind:            AuthKindTrae,
			Edition:             "china",
			Protocol:            "openai",
			DefaultURL:          traeCN.ChatHost,
			DefaultModel:        traeCN.DefaultModel,
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "loopback_or_paste",
		},
		{
			ID:                  "trae_global",
			Name:                "Trae (国际版)",
			Category:            "oauth",
			AuthKind:            AuthKindTrae,
			Edition:             "global",
			Protocol:            "openai",
			DefaultURL:          traeGlobal.ChatHost,
			DefaultModel:        traeGlobal.DefaultModel,
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "loopback_or_paste",
		},
		{
			ID:                  "lobsterai",
			Name:                "LobsterAI (有道龙虾)",
			Category:            "oauth",
			AuthKind:            AuthKindLobsterAI,
			Protocol:            "openai",
			DefaultURL:          lobsterai.APIBase,
			DefaultModel:        lobsterai.DefaultModel,
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "loopback_or_paste",
		},
		{
			ID:                  "deveco_code",
			Name:                "DevEco Code",
			Category:            "oauth",
			AuthKind:            AuthKindDevEcoCode,
			Protocol:            "openai",
			DefaultURL:          devecocode.APIBase,
			DefaultModel:        "glm-5",
			URLLocked:           true,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "loopback_or_paste",
		},
		{
			ID:                  "gemini_ultra",
			Name:                "Gemini Ultra",
			Category:            "oauth",
			AuthKind:            AuthKindGeminiUltra,
			Protocol:            "google_interactions",
			DefaultURL:          googleaiultra.APIBase,
			DefaultModel:        googleaiultra.DefaultModel,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     true,
			NeedsCallbackPaste:  true,
			LoginMode:           "loopback_or_paste",
		},
		{
			ID:                  "devin",
			Name:                "Devin (Windsurf)",
			Category:            "oauth",
			AuthKind:            AuthKindDevin,
			Protocol:            "openai",
			DefaultURL:          windsurf.DefaultAPIServer,
			DefaultModel:        "",
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     false,
			NeedsCallbackPaste:  true,
			LoginMode:           "loopback_or_paste",
		},
		{
			ID:                  "zhipu",
			Name:                "智谱编程",
			Category:            "oauth",
			AuthKind:            AuthKindZhipu,
			Protocol:            "anthropic",
			DefaultURL:          "https://open.bigmodel.cn/api/anthropic",
			DefaultModel:        corelib.ZhipuCodingDefaultModel,
			SupportsOAuthLogin:  true,
			SupportsManualToken: true,
			SupportsRefresh:     false,
			LoginMode:           "browser_poll",
		},
	}
}

// FindPreset looks up a preset by ID, or by (authKind, edition).
func FindPreset(id, authKind, edition string) (Preset, bool) {
	id = strings.TrimSpace(id)
	catalog := Catalog()
	if id != "" {
		for _, p := range catalog {
			if strings.EqualFold(p.ID, id) {
				return p, true
			}
		}
	}
	kind := NormalizeAuthKind(authKind)
	ed := strings.ToLower(strings.TrimSpace(edition))
	for _, p := range catalog {
		if p.AuthKind != kind {
			continue
		}
		if ed == "" || strings.EqualFold(p.Edition, ed) {
			return p, true
		}
	}
	return Preset{}, false
}
