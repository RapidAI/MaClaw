package providerauth

import (
	"context"
	"strings"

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

// ModelInfo is one upstream model returned by a vendor-native catalog API.
type ModelInfo struct {
	ID   string
	Name string
}

// ListModels queries the vendor-native model catalog for OAuth/account-login
// providers whose API does not expose a standard OpenAI/Anthropic /v1/models
// endpoint. Returns (models, true, err) when auth_kind has a native catalog
// handler, or (nil, false, nil) when the caller should fall back to standard
// OpenAI/Anthropic model listing.
func ListModels(ctx context.Context, cred Credential, baseURL string) ([]ModelInfo, bool, error) {
	kind := NormalizeAuthKind(cred.AuthKind)
	token := cred.EffectiveAccessToken()
	switch kind {
	case AuthKindMiniMaxCode:
		profile := minimaxProfileForEdition(cred.Edition, baseURL)
		apiBase := firstNonEmpty(baseURL, profile.APIBase)
		list, err := minimaxcode.ListModels(ctx, apiBase, token, nil)
		if err != nil {
			return nil, true, err
		}
		out := make([]ModelInfo, 0, len(list))
		for _, m := range list {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, ModelInfo{ID: id, Name: firstNonEmpty(m.Name, id)})
			}
		}
		return out, true, nil

	case AuthKindWorkBuddy:
		profile := workbuddyProfileForEdition(cred.Edition, baseURL)
		list, err := workbuddy.FetchModels(ctx, profile, workbuddy.AccountCredential{
			AccessToken:  token,
			RefreshToken: cred.RefreshToken,
			ExpiresAt:    cred.ExpiresAt,
			UserID:       cred.UserID,
			EnterpriseID: cred.EnterpriseID,
			Domain:       cred.Domain,
		}, nil)
		out := make([]ModelInfo, 0, len(list))
		if err == nil {
			for _, m := range list {
				if id := strings.TrimSpace(m.ID); id != "" {
					out = append(out, ModelInfo{ID: id, Name: firstNonEmpty(m.Name, id)})
				}
			}
		}
		if len(out) == 0 {
			for _, m := range workbuddy.Allowlist(profile.ID) {
				if id := strings.TrimSpace(m.ID); id != "" {
					out = append(out, ModelInfo{ID: id, Name: firstNonEmpty(m.Name, id)})
				}
			}
		}
		if len(out) == 0 && err != nil {
			return nil, true, err
		}
		return out, true, nil

	case AuthKindQoder:
		profile := qoderProfileForEdition(cred.Edition, baseURL)
		list, _, err := qoder.ListModels(ctx, profile, cred.UserID, token)
		if err != nil {
			return nil, true, err
		}
		out := make([]ModelInfo, 0, len(list))
		for _, m := range list {
			if id := strings.TrimSpace(m.Key); id != "" {
				out = append(out, ModelInfo{ID: id, Name: firstNonEmpty(m.DisplayName, id)})
			}
		}
		return out, true, nil

	case AuthKindTrae:
		profile := traeProfileForEdition(cred.Edition, baseURL)
		list, _, err := trae.ListModels(ctx, profile, token, cred.MachineID, cred.DeviceID)
		if err != nil {
			return nil, true, err
		}
		out := make([]ModelInfo, 0, len(list))
		for _, m := range list {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, ModelInfo{ID: id, Name: id})
			}
		}
		return out, true, nil

	case AuthKindLobsterAI:
		list, err := lobsterai.ListModels(ctx, token)
		if err != nil {
			return nil, true, err
		}
		out := make([]ModelInfo, 0, len(list))
		for _, m := range list {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, ModelInfo{ID: id, Name: firstNonEmpty(m.Name, id)})
			}
		}
		return out, true, nil

	case AuthKindDevEcoCode:
		list, err := devecocode.ListModels(ctx, token)
		if err != nil {
			return nil, true, err
		}
		out := make([]ModelInfo, 0, len(list))
		for _, m := range list {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, ModelInfo{ID: id, Name: id})
			}
		}
		return out, true, nil

	case AuthKindDevin:
		apiServer := firstNonEmpty(baseURL, windsurf.DefaultAPIServer)
		list, err := windsurf.ListModels(ctx, apiServer, token)
		if err != nil {
			return nil, true, err
		}
		out := make([]ModelInfo, 0, len(list))
		for _, m := range list {
			if id := strings.TrimSpace(m.ID); id != "" {
				out = append(out, ModelInfo{ID: id, Name: firstNonEmpty(m.Name, id)})
			}
		}
		return out, true, nil

	case AuthKindGeminiUltra:
		ids := googleaiultra.DefaultModels()
		out := make([]ModelInfo, 0, len(ids))
		for _, id := range ids {
			out = append(out, ModelInfo{ID: id, Name: id})
		}
		return out, true, nil

	case AuthKindKimiCode:
		// Kimi Code uses a managed coding alias if /models is unavailable;
		// return handled=false so standard /models is attempted first, and
		// callers can fall back to kimicode.DefaultModel.
		_ = kimicode.DefaultModel
		return nil, false, nil

	default:
		return nil, false, nil
	}
}
