package oauth

import (
	"context"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// RefreshProviderTokenForTurn refreshes one provider row's OAuth grant when it
// is at or past the refresh margin (NeedsRefresh). It returns the row
// unchanged when no refresh is due.
//
// The dispatch covers only the providers whose refresh needs nothing but the
// refresh token on the row. The rest of the managed logins (Kimi Code,
// MiniMax Code, Qoder, Trae, WorkBuddy, LobsterAI, Cursor) keep per-machine
// state or rotate single-use refresh tokens, so the desktop stays their
// refresher of record and re-pushes rotated pairs; a remote machine must not
// spend those grants.
func RefreshProviderTokenForTurn(ctx context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
	if !NeedsRefresh(provider) {
		return provider, false, nil
	}
	refreshToken := strings.TrimSpace(provider.RefreshToken)
	if refreshToken == "" {
		return provider, false, fmt.Errorf("provider %s oauth token expired but refresh_token is empty, please re-login on the desktop", strings.TrimSpace(provider.Name))
	}
	name := strings.TrimSpace(provider.Name)
	var result *TokenResult
	var err error
	switch {
	case strings.EqualFold(name, "xAI-Grok"):
		result, err = RefreshXAIToken(ctx, refreshToken)
	case strings.EqualFold(name, "Anthropic"):
		result, err = RefreshAnthropicTokenCtx(ctx, refreshToken)
	case strings.EqualFold(name, "OpenAI"):
		result, err = RefreshAccessTokenCtx(ctx, DefaultConfig(), refreshToken)
	default:
		return provider, false, fmt.Errorf("provider %s oauth refresh is not available on this machine; the desktop re-pushes its rotated tokens", name)
	}
	if err != nil {
		return provider, false, err
	}
	return ApplyTokenResult(provider, result), true, nil
}
