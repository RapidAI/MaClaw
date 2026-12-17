package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/center"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const onlineHelpLLMCredentialKey = "online_help_llm_credential"

// onlineHelpLLMApplyError is the operator-facing sentence when the help
// user's service-group key was not stored. It contains no token.
const onlineHelpLLMApplyError = "help llm service group was not applied"

// onlineHelpLLMIssuer mints the Hub credential for one service group. The
// raw token is returned once. Nil means enable still succeeds and only the
// group id is stored.
type onlineHelpLLMIssuer func(ctx context.Context, tenantSystem store.SystemSettingsRepository, tenantID, groupID string) (endpoint, apiKey, keyID string, err error)

type onlineHelpLLMCredential struct {
	ServiceGroupID string `json:"service_group_id"`
	Endpoint       string `json:"endpoint"`
	APIKey         string `json:"api_key"`
	KeyID          string `json:"key_id"`
}

func loadOnlineHelpLLMCredential(ctx context.Context, system store.SystemSettingsRepository) onlineHelpLLMCredential {
	if system == nil {
		return onlineHelpLLMCredential{}
	}
	raw, err := system.Get(ctx, onlineHelpLLMCredentialKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return onlineHelpLLMCredential{}
	}
	var stored onlineHelpLLMCredential
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return onlineHelpLLMCredential{}
	}
	stored.ServiceGroupID = strings.TrimSpace(stored.ServiceGroupID)
	stored.Endpoint = strings.TrimSpace(stored.Endpoint)
	stored.APIKey = strings.TrimSpace(stored.APIKey)
	stored.KeyID = strings.TrimSpace(stored.KeyID)
	return stored
}

func saveOnlineHelpLLMCredential(ctx context.Context, system store.SystemSettingsRepository, cred onlineHelpLLMCredential) error {
	if system == nil {
		return botmgmt.ErrSettingsUnavailable
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	return system.Set(ctx, onlineHelpLLMCredentialKey, string(raw))
}

// newOnlineHelpLLMIssuer binds MaClaw Help to a service-group API key. That
// key forces the group, including groups other than system-free. Usage is
// filed on the tenant sys_user, which is the system-free account.
// NewOnlineHelpLLMIssuer builds the service-group key issuer used by the
// background attach/reconcile path at startup.
func NewOnlineHelpLLMIssuer(identity *auth.IdentityService, centerSvc *center.Service, system store.SystemSettingsRepository) onlineHelpLLMIssuer {
	return newOnlineHelpLLMIssuer(identity, centerSvc, system)
}

func newOnlineHelpLLMIssuer(identity *auth.IdentityService, centerSvc *center.Service, system store.SystemSettingsRepository) onlineHelpLLMIssuer {
	if identity == nil {
		return nil
	}
	return func(ctx context.Context, tenantSystem store.SystemSettingsRepository, tenantID, groupID string) (string, string, string, error) {
		if centerSvc == nil {
			return "", "", "", errors.New("hub public url is not configured")
		}
		endpoint := hubPublicLLMEndpoint(centerSvc.GetPublicBaseURL(ctx))
		return issueOnlineHelpServiceGroupKey(ctx, identity, system, tenantSystem, tenantID, groupID, endpoint)
	}
}

// issueOnlineHelpServiceGroupKey creates one endpoint key for groupID and
// returns the raw token. system-free is created when the registry does not
// have it yet. The token is not stored in the key list; the caller keeps it.
func issueOnlineHelpServiceGroupKey(ctx context.Context, identity *auth.IdentityService, system, tenantSystem store.SystemSettingsRepository, tenantID, groupID, endpoint string) (string, string, string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return "", "", "", errors.New("hub public url is not configured")
	}
	groupID = botmgmt.NormalizeOnlineHelpServiceGroup(groupID)
	if _, err := ensureHubSystemLLMUser(ctx, identity, tenantID); err != nil {
		return "", "", "", err
	}
	// Hold the registry lock only around the system-free ensure. Key minting
	// takes the endpoint-key lock, and that lock must not nest under this one.
	var reg *llmservice.Registry
	err := llmservice.WithServiceRegistryMutation(func() error {
		loaded, loadErr := llmservice.LoadRegistry(ctx, tenantSystem)
		if loadErr != nil {
			return loadErr
		}
		if loaded == nil {
			loaded = &llmservice.Registry{}
		}
		if llmservice.IsSystemFreeServiceGroup(groupID) && loaded.FindModelServiceGroup(groupID) == nil {
			if llmservice.EnsureSystemFreeServiceGroup(loaded) {
				if saveErr := llmservice.SaveRegistry(ctx, tenantSystem, loaded); saveErr != nil {
					return saveErr
				}
				reloaded, reloadErr := llmservice.LoadRegistry(ctx, tenantSystem)
				if reloadErr != nil {
					return reloadErr
				}
				loaded = reloaded
			}
			groupID = llmservice.SystemFreeServiceGroupID
		}
		reg = loaded
		return nil
	})
	if err != nil {
		return "", "", "", err
	}
	if reg == nil || reg.FindModelServiceGroup(groupID) == nil {
		return "", "", "", fmt.Errorf("service group %q is not configured", groupID)
	}
	group := reg.FindModelServiceGroup(groupID)
	rawToken, err := newLLMEndpointAPIKeyToken()
	if err != nil {
		return "", "", "", err
	}
	adminID := ""
	if admin := AdminFromContext(ctx); admin != nil {
		adminID = strings.TrimSpace(admin.ID)
	}
	key := llmEndpointAPIKey{
		ID:               llmservice.NewID("llmk"),
		TenantID:         store.NormalizeTenantID(tenantID),
		Name:             truncateLLMEndpointAPIKeyName("maclaw-help"),
		ServiceGroupID:   group.ID,
		TokenHash:        hashLLMEndpointAPIKey(rawToken),
		TokenPrefix:      llmEndpointAPIKeyDisplayPrefix(rawToken),
		CreatedByAdminID: adminID,
		CreatedAt:        time.Now().UTC(),
	}
	if err := saveCreatedLLMEndpointAPIKey(ctx, system, tenantSystem, key); err != nil {
		return "", "", "", err
	}
	return endpoint, rawToken, key.ID, nil
}

func sameOnlineHelpLLMGroup(stored, want string) bool {
	return strings.EqualFold(botmgmt.NormalizeOnlineHelpServiceGroup(stored), botmgmt.NormalizeOnlineHelpServiceGroup(want))
}

// bindOnlineHelpLLM pushes the help user's Hub LLM config for groupID.
// A nil issuer does nothing. The credential is saved before MaClawSrv is
// updated, so a failed save leaves the previous key in place. A failed push
// restores that credential and drops only the key minted for this attempt.
// The caller decides whether that failure fails the HTTP request.
func bindOnlineHelpLLM(ctx context.Context, svc *botmgmt.Service, tenantSystem store.SystemSettingsRepository, tenantID string, user botmgmt.HelpUserResult, groupID string, issuer onlineHelpLLMIssuer) error {
	if issuer == nil || svc == nil || strings.TrimSpace(user.UserID) == "" {
		return nil
	}
	groupID = botmgmt.NormalizeOnlineHelpServiceGroup(groupID)
	stored := loadOnlineHelpLLMCredential(ctx, tenantSystem)
	endpoint, apiKey, keyID := stored.Endpoint, stored.APIKey, stored.KeyID
	minted := ""
	if !sameOnlineHelpLLMGroup(stored.ServiceGroupID, groupID) || endpoint == "" || apiKey == "" {
		var err error
		endpoint, apiKey, keyID, err = issuer(ctx, tenantSystem, tenantID, groupID)
		if err != nil {
			return err
		}
		endpoint = strings.TrimSpace(endpoint)
		apiKey = strings.TrimSpace(apiKey)
		keyID = strings.TrimSpace(keyID)
		if endpoint == "" || apiKey == "" || keyID == "" {
			dropOnlineHelpLLMKey(ctx, tenantSystem, tenantID, keyID)
			return errors.New(onlineHelpLLMApplyError)
		}
		minted = keyID
	}
	next := onlineHelpLLMCredential{
		ServiceGroupID: groupID,
		Endpoint:       endpoint,
		APIKey:         apiKey,
		KeyID:          keyID,
	}
	if next != stored {
		if err := saveOnlineHelpLLMCredential(ctx, tenantSystem, next); err != nil {
			if minted != "" {
				dropOnlineHelpLLMKey(ctx, tenantSystem, tenantID, minted)
			}
			return err
		}
	}
	if err := svc.PushHelpUserLLM(ctx, tenantID, user, endpoint, apiKey); err != nil {
		if minted != "" {
			if saveErr := saveOnlineHelpLLMCredential(ctx, tenantSystem, stored); saveErr == nil {
				// Drop the new key only after the previous key is back on
				// MaClawSrv. A failed compensating push can mean the new key
				// already landed; deleting it would revoke the only token
				// the help turn can send.
				restored := stored.Endpoint == "" || stored.APIKey == ""
				if !restored {
					restored = svc.PushHelpUserLLM(ctx, tenantID, user, stored.Endpoint, stored.APIKey) == nil
				}
				if restored {
					dropOnlineHelpLLMKey(ctx, tenantSystem, tenantID, minted)
				}
			}
		}
		return err
	}
	if stored.KeyID != "" && stored.KeyID != keyID {
		dropOnlineHelpLLMKey(ctx, tenantSystem, tenantID, stored.KeyID)
	}
	return nil
}

func dropOnlineHelpLLMKey(ctx context.Context, tenantSystem store.SystemSettingsRepository, tenantID, keyID string) {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" || tenantSystem == nil {
		return
	}
	_, _ = deleteLLMEndpointAPIKey(ctx, globalSystemSettings(tenantSystem), tenantSystem, store.NormalizeTenantID(tenantID), keyID)
}
