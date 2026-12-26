package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// CloudAgentRow is one cloud instance the task list can open.
// It is not a desktop machine and not a bot.
type CloudAgentRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	// LastTurnStatus is the newest Hub turn (finished, cancelled,
	// interrupted, running). Empty means the instance has never run.
	LastTurnStatus string `json:"last_turn_status,omitempty"`
	// LastTurnRequestID is that turn's request id. Empty when the hub
	// did not name one.
	LastTurnRequestID string `json:"last_turn_request_id,omitempty"`
	// SrvNodeID is the private node maclawsrv this instance was provisioned
	// on; empty means the official (public) cloud service.
	SrvNodeID     string    `json:"srv_node_id,omitempty"`
	RuntimeStatus string    `json:"runtime_status"`
	LLMMode       string    `json:"llm_mode"`
	LLMLabel      string    `json:"llm_label"`
	LLMModel      string    `json:"llm_model"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
}

// CloudAgentList is the signed-in user's cloud place.
// Enabled is the Hub switch. False means the new-task place does not offer 云端.
type CloudAgentList struct {
	Instances []CloudAgentRow `json:"instances"`
	Enabled   bool            `json:"enabled"`
}

// ListCloudAgents reads the signed-in user's cloud instances and the Hub switch.
func (a *App) ListCloudAgents() (CloudAgentList, error) {
	var payload CloudAgentList
	if err := a.remoteControlJSON(http.MethodGet, "/api/v1/cloud-agents", nil, &payload); err != nil {
		return CloudAgentList{}, err
	}
	if payload.Instances == nil {
		payload.Instances = []CloudAgentRow{}
	}
	return payload, nil
}

// CreateCloudAgent creates one session or coding instance.
// Kind is fixed by the Hub after this call. When the desktop has a 云端 Agent
// default model configured (设置 → 云端 Agent), it is applied to the new
// instance right after creation; a failed apply keeps the official model
// instead of failing the whole create.
func (a *App) CreateCloudAgent(name, kind string) (CloudAgentRow, error) {
	kind = strings.TrimSpace(kind)
	if kind != "session" && kind != "coding" {
		return CloudAgentRow{}, errors.New("实例类型无效")
	}
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodPost, "/api/v1/cloud-agents", map[string]string{
		"name":          strings.TrimSpace(name),
		"kind":          kind,
		"llm_mode":      "official",
		"thinking_mode": a.cloudAgentThinkingLevel(),
	}, &row)
	if err != nil {
		return row, err
	}
	if def, ok := a.cloudAgentDefaultLLMForKind(cloudAgentLLMKindFromInstanceKind(kind)); ok {
		if applied, applyErr := a.SetCloudAgentLLM(row.ID, def); applyErr != nil {
			log.Printf("[cloud-agent] apply default llm to %s: %v", row.ID, applyErr)
		} else {
			row = applied
		}
	}
	return row, nil
}

// cloudAgentDefaultLLM resolves the 云端 Agent global default model from the
// desktop config for a SESSION instance (the chat kind). The cloud rows live
// in MaclawLLMProfiles.CloudChat/CloudCodingReview/CloudCodingImplement
// (settings → 大模型配置): nil means never configured and follows the
// follow chain, InheritAssistant follows the parent explicitly, and an
// assigned row pushes that provider. Providers are matched by stable ID
// first, then by name — the legacy cloud_agent_llm_provider pair stored
// either — and hub-service rows or rows without real endpoint credentials
// are skipped, the same usability rule the settings panels apply. The second
// return reports whether a custom default should be applied at all.
func (a *App) cloudAgentDefaultLLM() (CloudLLMSet, bool) {
	return a.cloudAgentDefaultLLMForKind(cloudAgentLLMKindChat)
}

// cloudAgentLLMKind selects which per-kind cloud row a resolution serves.
// cloud tasks split into 会话/编程, and a coding instance further splits its
// model into review (the main turn) and implement (the file-editing phase).
type cloudAgentLLMKind string

const (
	cloudAgentLLMKindChat            cloudAgentLLMKind = "chat"
	cloudAgentLLMKindCodingReview    cloudAgentLLMKind = "coding-review"
	cloudAgentLLMKindCodingImplement cloudAgentLLMKind = "coding-implement"
)

// cloudAgentLLMKindFromInstanceKind maps a Hub instance kind to the cloud row
// it consumes. Unknown kinds are session rows: official instances run `auto`
// and a custom session instance keeps whatever was pushed.
func cloudAgentLLMKindFromInstanceKind(kind string) cloudAgentLLMKind {
	if strings.EqualFold(strings.TrimSpace(kind), "coding") {
		return cloudAgentLLMKindCodingReview
	}
	return cloudAgentLLMKindChat
}

// cloudAgentLLMKindRow returns the explicit per-kind row; nil means the row
// follows its parent chain (implement follows chat, review follows implement).
func cloudAgentLLMKindRow(profiles corelib.MaclawLLMProfiles, kind cloudAgentLLMKind) *corelib.MaclawLLMProfile {
	switch kind {
	case cloudAgentLLMKindCodingReview:
		return profiles.CloudCodingReview
	case cloudAgentLLMKindCodingImplement:
		return profiles.CloudCodingImplement
	default:
		return profiles.CloudChat
	}
}

// cloudAgentDefaultLLMSelectionForKind resolves the 云端 Agent default for
// one kind to a concrete usable desktop provider and model, without building
// a push payload. ok=false means the Hub official model applies. The config
// and provider loading is shared with the per-instance model switch
// (cloud_agent_model_choice.go) so the fan-out and a partial re-push read
// the same default.
func cloudAgentDefaultLLMSelectionForKind(a *App, kind cloudAgentLLMKind) (corelib.MaclawLLMProvider, string, bool) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMProvider{}, "", false
	}
	providers := cfg.MaclawLLMProviders
	if len(providers) == 0 {
		providers = defaultMaclawLLMProviders()
	}
	providers = a.materializeCloudAgentProviderKeys(providers)
	return cloudAgentLLMSelectionForKind(cfg, providers, cfg.MaclawLLMCurrentProvider, kind)
}

func (a *App) cloudAgentDefaultLLMForKind(kind cloudAgentLLMKind) (CloudLLMSet, bool) {
	provider, model, ok := cloudAgentDefaultLLMSelectionForKind(a, kind)
	if !ok {
		return CloudLLMSet{}, false
	}
	set := a.cloudLLMSetFor(provider, model)
	if kind == cloudAgentLLMKindCodingReview {
		// A coding instance carries the coding (implement) model on the same
		// push so the review/coding split reaches the srv in one write.
		if implProvider, implModel, implOK := cloudAgentDefaultLLMSelectionForKind(a, cloudAgentLLMKindCodingImplement); implOK {
			implement := a.cloudLLMSetFor(implProvider, implModel)
			set.CodingImplement = &implement
		}
	}
	return set, true
}

// cloudLLMSetFor builds the wire payload for one resolved provider and model.
func (a *App) cloudLLMSetFor(provider corelib.MaclawLLMProvider, model string) CloudLLMSet {
	authType := strings.TrimSpace(provider.AuthType)
	// Kimi Code's srv can rotate its own refresh token. MiniMax Code's
	// refresh token is single-use, so only the access deadline is pushed
	// and this desktop keeps the refresh token. Every other provider's
	// refresh token stays here too.
	refreshToken, tokenExpiresAt := "", int64(0)
	login := corelib.MaclawLLMConfig{ProviderName: provider.Name, URL: provider.URL, AuthType: authType}
	if kimicode.Matches(login) {
		refreshToken, tokenExpiresAt = strings.TrimSpace(provider.RefreshToken), provider.TokenExpiresAt
	} else if minimaxcode.Matches(login) {
		tokenExpiresAt = provider.TokenExpiresAt
	}
	return CloudLLMSet{
		URL:             provider.URL,
		Key:             provider.Key,
		Model:           model,
		Label:           provider.Name,
		Protocol:        provider.Protocol,
		WireAPI:         provider.WireAPI,
		AgentType:       provider.AgentType,
		AuthType:        authType,
		RefreshToken:    refreshToken,
		TokenExpiresAt:  tokenExpiresAt,
		ContextLength:   provider.ContextLength,
		TimeoutSec:      provider.TimeoutSec,
		MaxOutputTokens: provider.MaxOutputTokens,
		// The same global level a local coding turn is stamped with —
		// the srv applies it so cloud and local requests match.
		ThinkingMode: a.cloudAgentThinkingLevel(),
		// A known vision model keeps the flag. An unknown probe stays
		// false so a text model is not told it can see the page shot.
		SupportsVision: cloudAgentProviderSeesImages(provider, model),
	}
}

// materializeCloudAgentProviderKeys fills each managed-login row's runtime
// access token so the cloud default can select an OAuth provider whose token
// lives only in the credential store. Cloud push needs the token itself: the
// srv has no access to this desktop's credential store.
func (a *App) materializeCloudAgentProviderKeys(providers []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	if len(providers) == 0 {
		return providers
	}
	out := make([]corelib.MaclawLLMProvider, len(providers))
	copy(out, providers)
	for i := range out {
		if !normalizeMaclawLLMAuthTypeKind(out[i].AuthType).IsOAuth() {
			continue
		}
		if key := strings.TrimSpace(a.oauthRuntimeKey(out[i])); key != "" {
			out[i].Key = key
		}
	}
	return out
}

func cloudAgentProviderSeesImages(provider corelib.MaclawLLMProvider, model string) bool {
	sees, known, _ := corelib.ProviderVisionDecision(provider, model)
	return known && sees
}

// cloudAgentLLMDefaultSelection resolves the 云端 Agent default to one usable
// desktop provider and model. ok=false means the Hub official model applies
// (never configured with an unusable assistant, an explicit official pin, or
// an unusable selection). The legacy cloud_agent_llm_provider pair never
// reaches this function directly: effectiveMaclawLLMProfiles has already
// seeded it into the Cloud profile.
func cloudAgentLLMDefaultSelection(cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (corelib.MaclawLLMProvider, string, bool) {
	return cloudAgentLLMSelectionForKind(cfg, providers, current, cloudAgentLLMKindChat)
}

// cloudAgentLLMSelectionForKind resolves one cloud kind to a concrete usable
// desktop provider and model. The follow chain mirrors the local assignment:
// cloud chat follows the assistant, cloud coding implement (编码) follows cloud
// chat, and cloud coding review (审查) follows cloud coding implement. ok=false
// means the Hub official model applies (never configured with an unusable
// parent, an explicit official pin, or an unusable selection). The legacy
// cloud_agent_llm_provider pair never reaches this function directly:
// effectiveMaclawLLMProfiles has already seeded it into the chat row.
func cloudAgentLLMSelectionForKind(cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string, kind cloudAgentLLMKind) (corelib.MaclawLLMProvider, string, bool) {
	profiles, profilesErr := effectiveMaclawLLMProfiles(cfg, providers, current)
	if profilesErr != nil {
		// No provider row can resolve the assistant (an empty provider list; a
		// stale or empty legacy current name already falls back to the first
		// row). The legacy cloud_agent_llm_provider pick still applies on its
		// own whenever the provider snapshot it needs is present. Nothing
		// configured resolves to the official model.
		if cfg.MaclawLLMProfiles != nil {
			return corelib.MaclawLLMProvider{}, "", false
		}
		profiles = &corelib.MaclawLLMProfiles{Version: maclawLLMProfilesVersion}
		seedCloudAgentLegacyDefault(profiles, cfg, providers)
		if profiles.CloudChat == nil {
			return corelib.MaclawLLMProvider{}, "", false
		}
	}
	// Resolve the follow chain from the top down to the requested kind. Any
	// non-inherit row replaces what it inherits from — including the official
	// pin (non-inherit with nothing assigned, which resolves to official, not
	// to the parent). A nil or inherit row keeps the parent selection; chat
	// with no explicit row falls to the assistant profile's live selection.
	// Coding-first order (v2): chat → implement (编码) → review (审查).
	selected := corelib.MaclawLLMProfile{}
	for _, step := range []cloudAgentLLMKind{cloudAgentLLMKindChat, cloudAgentLLMKindCodingImplement, cloudAgentLLMKindCodingReview} {
		row := cloudAgentLLMKindRow(*profiles, step)
		explicit := row != nil && !row.InheritAssistant
		if step == cloudAgentLLMKindChat && !explicit {
			provider, model, err := effectiveMaclawLLMProfileSelection(maclawLLMProfileAssistant, corelib.AppConfig{MaclawLLMProfiles: profiles, MaclawLLMProviders: providers, MaclawLLMCurrentProvider: current}, providers, current, profiles)
			if err != nil {
				return corelib.MaclawLLMProvider{}, "", false
			}
			selected = corelib.MaclawLLMProfile{ProviderID: maclawLLMProviderIDForRead(provider), Model: model}
		} else if explicit {
			selected = *row
		}
		if step == kind {
			break
		}
	}
	if !maclawLLMProfileAssigned(selected) {
		return corelib.MaclawLLMProvider{}, "", false
	}
	provider, ok := resolveMaclawLLMProviderByID(providers, selected.ProviderID)
	if !ok {
		// Legacy picks stored the display name when the row had no ID yet.
		for _, candidate := range providers {
			if corelib.MaclawLLMProviderNameEqual(candidate.Name, selected.ProviderID) {
				provider, ok = candidate, true
				break
			}
		}
	}
	if !ok {
		return corelib.MaclawLLMProvider{}, "", false
	}
	if provider.IsHubService || isHubServiceProviderName(strings.TrimSpace(provider.Name)) ||
		strings.TrimSpace(provider.URL) == "" || strings.TrimSpace(provider.Key) == "" {
		return corelib.MaclawLLMProvider{}, "", false
	}
	model := strings.TrimSpace(selected.Model)
	if model == "" {
		model = strings.TrimSpace(provider.Model)
	}
	if model == "" {
		return corelib.MaclawLLMProvider{}, "", false
	}
	return provider, model, true
}

// cloudAgentLLMDefaultFingerprint is the comparable outcome of resolving the
// 云端 Agent default for one profile snapshot. Follow states resolve through
// the assistant's selection, so an assistant edit under follow counts as a
// change and re-applies the default to existing instances. The zero value is
// the Hub official model.
type cloudAgentLLMKindFingerprint struct {
	custom     bool
	providerID string
	model      string
}

// cloudAgentLLMDefaultFingerprint is the comparable outcome of resolving the
// per-kind cloud defaults for one profile snapshot. Follow states resolve
// through their parent chain's selection, so an assistant or chat edit under
// follow counts as a change and re-applies the default to existing instances.
// Each kind's zero value is the Hub official model.
type cloudAgentLLMDefaultFingerprint struct {
	chat      cloudAgentLLMKindFingerprint
	review    cloudAgentLLMKindFingerprint
	implement cloudAgentLLMKindFingerprint
}

func cloudAgentLLMKindFingerprintOf(cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string, kind cloudAgentLLMKind) cloudAgentLLMKindFingerprint {
	provider, model, ok := cloudAgentLLMSelectionForKind(cfg, providers, current, kind)
	if !ok {
		return cloudAgentLLMKindFingerprint{}
	}
	return cloudAgentLLMKindFingerprint{custom: true, providerID: maclawLLMProviderIDForRead(provider), model: strings.TrimSpace(model)}
}

func computeCloudAgentLLMDefaultFingerprint(cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) cloudAgentLLMDefaultFingerprint {
	return cloudAgentLLMDefaultFingerprint{
		chat:      cloudAgentLLMKindFingerprintOf(cfg, providers, current, cloudAgentLLMKindChat),
		review:    cloudAgentLLMKindFingerprintOf(cfg, providers, current, cloudAgentLLMKindCodingReview),
		implement: cloudAgentLLMKindFingerprintOf(cfg, providers, current, cloudAgentLLMKindCodingImplement),
	}
}

// applyCloudAgentLLMDefaultAfterProfilesChangeFn is the post-save fan-out
// entry; a func var so tests run it synchronously against their stub Hub.
var applyCloudAgentLLMDefaultAfterProfilesChangeFn = (*App).applyCloudAgentLLMDefaultAfterProfilesChange

// applyCloudAgentLLMDefaultAfterProfilesChange re-applies the 云端 Agent
// default model to every existing instance after a model-assignment save
// changed it. Follow-assistant is live: an assistant edit reaches existing
// instances the same way an explicit default edit does. Every failure is
// logged and non-fatal — the default still applies to new instances and to
// the next successful save.
func (a *App) applyCloudAgentLLMDefaultAfterProfilesChange() {
	cfg, err := a.LoadConfig()
	if err != nil {
		return
	}
	if strings.TrimSpace(cfg.RemoteMachineID) == "" {
		return // not signed in to the Hub; nothing to update
	}
	list, listErr := a.ListCloudAgents()
	if listErr != nil || !list.Enabled || len(list.Instances) == 0 {
		return
	}
	for _, row := range list.Instances {
		if _, pinned := cfg.CloudAgentModelPins[row.ID]; pinned {
			// This instance carries an explicit per-instance model choice
			// (the task-page switcher). The default must not overwrite it —
			// a switch that a later unrelated assignment save silently
			// reverts is broken.
			continue
		}
		def, defOK := a.cloudAgentDefaultLLMForKind(cloudAgentLLMKindFromInstanceKind(row.Kind))
		if defOK && row.LLMMode == "custom" && row.LLMModel == def.Model && row.LLMLabel == def.Label {
			// Already sitting on exactly this default; a repeated save must
			// not churn every instance with identical pushes.
			continue
		}
		if !defOK && row.LLMMode != "custom" {
			// Official instances already sit on the official default; a reset
			// would only churn them.
			continue
		}
		var applyErr error
		if defOK {
			_, applyErr = a.SetCloudAgentLLM(row.ID, def)
		} else {
			_, applyErr = a.ResetCloudAgentLLM(row.ID)
		}
		if applyErr != nil {
			log.Printf("[cloud-agent] apply default llm to %s after profiles change: %v", row.ID, applyErr)
		}
	}
}

// cloudAgentThinkingLevel reads the desktop's global thinking level — the
// same setting ApplyGlobalThinkingLevel consumes for local coding turns.
func (a *App) cloudAgentThinkingLevel() string {
	cfg, err := a.LoadConfig()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cfg.MaclawLLMThinkingMode)
}

// RenameCloudAgent renames an instance.
func (a *App) RenameCloudAgent(instanceID, name string) (CloudAgentRow, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentRow{}, errors.New("缺少云端实例")
	}
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodPatch, "/api/v1/cloud-agents/"+url.PathEscape(instanceID), map[string]string{
		"name": strings.TrimSpace(name),
	}, &row)
	return row, err
}

// StopCloudAgent freezes an instance. Its workspace files remain browsable.
func (a *App) StopCloudAgent(instanceID string) (CloudAgentRow, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentRow{}, errors.New("缺少云端实例")
	}
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodPost, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/stop", map[string]string{}, &row)
	return row, err
}

// ResumeCloudAgent wakes a stopped instance.
func (a *App) ResumeCloudAgent(instanceID string) (CloudAgentRow, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentRow{}, errors.New("缺少云端实例")
	}
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodPost, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/resume", map[string]string{}, &row)
	return row, err
}

// DeleteCloudAgent removes an instance that never received a task.
// A failed create uses it so a retry does not fill the instance quota.
func (a *App) DeleteCloudAgent(instanceID string) error {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return errors.New("缺少云端实例")
	}
	err := a.remoteControlJSON(http.MethodDelete, "/api/v1/cloud-agents/"+url.PathEscape(instanceID), nil, nil)
	if err == nil {
		cloudAgentGrantCache.Lock()
		delete(cloudAgentGrantCache.byID, instanceID)
		cloudAgentGrantCache.Unlock()
		// The instance is gone; its desktop-side model pin goes with it.
		a.clearCloudAgentModelPin(instanceID)
	}
	return err
}

// OpenCloudAgentGrant opens this desktop's control grant for one instance.
// The grant id is the cloud page's playback key, together with the session key.
func (a *App) OpenCloudAgentGrant(instanceID string) (string, error) {
	return a.OpenCloudAgentGrantContext(context.Background(), instanceID)
}

func (a *App) OpenCloudAgentGrantContext(ctx context.Context, instanceID string) (string, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return "", errors.New("缺少云端实例")
	}
	var payload struct {
		GrantID string `json:"grant_id"`
	}
	err := a.remoteControlJSONContextTimeout(ctx, http.MethodPost, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/control-grant", map[string]string{}, &payload, remoteControlDefaultTimeout)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(payload.GrantID) == "" {
		return "", errors.New("没有打开云端控制")
	}
	return payload.GrantID, nil
}

// CloudLLMSet is one cloud instance's custom model choice. Key (and the Kimi
// Code managed-login pair) travels only to the user's own maclawsrv; hub
// forwards it without storing. The wire fields must ride along: a provider
// like 智谱编程 is anthropic-protocol and fails every turn when the srv falls
// back to chat/completions.
type CloudLLMSet struct {
	URL       string `json:"url"`
	Key       string `json:"key"`
	Model     string `json:"model"`
	Label     string `json:"label"`
	Protocol  string `json:"protocol,omitempty"`
	WireAPI   string `json:"wire_api,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	// AuthType mirrors the desktop provider's auth kind. "oauth" marks a
	// managed login (Kimi Code and friends): the srv keeps the provider
	// identity headers on the request and refreshes the access token instead
	// of treating the pushed key as a static API key.
	AuthType string `json:"auth_type,omitempty"`
	// RefreshToken and TokenExpiresAt carry the managed-login pair. The
	// desktop is the primary refresher and re-pushes fresh pairs through
	// SetCloudAgentLLMToken; the srv keeps its own rotation only as a
	// last-resort fallback when no push arrives.
	RefreshToken    string `json:"refresh_token,omitempty"`
	TokenExpiresAt  int64  `json:"token_expires_at,omitempty"`
	ContextLength   int    `json:"context_length,omitempty"`
	TimeoutSec      int    `json:"timeout_sec,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
	// ThinkingMode carries the desktop's global thinking level so the cloud
	// coding turn requests reasoning exactly like a local turn does.
	ThinkingMode string `json:"thinking_mode,omitempty"`
	// SupportsVision tells the cloud host to attach a page shot to the model.
	// omitempty keeps a text model from adding the key.
	SupportsVision bool `json:"supports_vision,omitempty"`
	// CodingImplement rides a coding-instance push: the outer set is the
	// review model (the main coding turn), this one edits files. omitempty
	// keeps session pushes and older srv builds unchanged; a srv without
	// the split keeps serving the review model for every phase.
	CodingImplement *CloudLLMSet `json:"coding_implement,omitempty"`
}

// SetCloudAgentLLM pins a cloud instance to one of the desktop's configured
// providers. The secret is stored only on the instance's srv.
func (a *App) SetCloudAgentLLM(instanceID string, in CloudLLMSet) (CloudAgentRow, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentRow{}, errors.New("缺少云端实例")
	}
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodPost, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/llm", in, &row)
	if err == nil && strings.TrimSpace(in.Key) != "" &&
		kimicode.Matches(corelib.MaclawLLMConfig{ProviderName: in.Label, URL: in.URL, AuthType: in.AuthType}) {
		// The full-set push already carries the pair; record it so the token
		// sync loop does not deliver the same pair again on its next tick.
		noteCloudKimiTokenPushed(instanceID, strings.TrimSpace(in.Key))
	}
	return row, err
}

// CloudLLMTokenSet is a managed-login token delivery. Only the token fields
// travel; the instance keeps its provider, model and wire settings. This is
// the path the desktop uses to keep cloud Kimi Code turns alive after a local
// refresh, so the srv never has to rotate the shared refresh token itself.
type CloudLLMTokenSet struct {
	Key            string `json:"key"`
	RefreshToken   string `json:"refresh_token,omitempty"`
	TokenExpiresAt int64  `json:"token_expires_at,omitempty"`
}

// SetCloudAgentLLMToken delivers a refreshed managed-login token to one cloud
// instance. A no-op when the instance is not on that provider (the srv keeps
// its current key).
func (a *App) SetCloudAgentLLMToken(instanceID string, in CloudLLMTokenSet) error {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return errors.New("缺少云端实例")
	}
	if strings.TrimSpace(in.Key) == "" {
		return errors.New("缺少访问令牌")
	}
	return a.remoteControlJSON(http.MethodPost, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/llm/token", in, nil)
}

// ResetCloudAgentLLM returns a cloud instance to the Hub's official model.
func (a *App) ResetCloudAgentLLM(instanceID string) (CloudAgentRow, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentRow{}, errors.New("缺少云端实例")
	}
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodPatch, "/api/v1/cloud-agents/"+url.PathEscape(instanceID), map[string]string{
		"llm_mode": "official",
	}, &row)
	return row, err
}

// CloudGitConnect is the programming-instance repository form.
// The token is sent once and is not part of CloudGitPublic.
type CloudGitConnect struct {
	Service string `json:"service"`
	Origin  string `json:"origin"`
	Repo    string `json:"repo"`
	Ref     string `json:"ref,omitempty"`
	// Dir is a repository-relative subdirectory (a submodule or monorepo
	// folder). Task bindings persist it; cloud-agent connects ignore it.
	Dir string `json:"dir,omitempty"`
	// CommitPolicy controls the task commit/push/PR lifecycle:
	// "manual" | "auto_draft_pr" | "auto_pr".
	CommitPolicy string `json:"commit_policy,omitempty"`
	Token        string `json:"token,omitempty"`
	AuthorName   string `json:"author_name"`
	AuthorEmail  string `json:"author_email"`
	// Source "account" binds the instance to the signed-in GitHub/GitLab
	// account so the credential sync can refresh the token after re-login.
	// Source "credential" binds it to a virtual-repository credential chosen
	// in the create flow (CredentialID); that token is user-managed in the
	// credential store and is deliberately NOT auto-refreshed.
	Source string `json:"source,omitempty"`
	// CredentialID references the virtual-repository credential whose token
	// the backend injects when Source is "credential". Empty otherwise.
	CredentialID string `json:"credential_id,omitempty"`
}

// CloudGitPublic is the repository view without a token.
type CloudGitPublic struct {
	Connected    bool   `json:"connected"`
	Service      string `json:"service,omitempty"`
	Origin       string `json:"origin,omitempty"`
	Repo         string `json:"repo,omitempty"`
	Ref          string `json:"ref,omitempty"`
	Dir          string `json:"dir,omitempty"`
	CommitPolicy string `json:"commit_policy,omitempty"`
	AuthorName   string `json:"author_name,omitempty"`
	AuthorEmail  string `json:"author_email,omitempty"`
	Source       string `json:"source,omitempty"`
}

// ConnectCloudAgentGit posts the coding credential to the user's cloud instance.
func (a *App) ConnectCloudAgentGit(instanceID string, body CloudGitConnect) (CloudGitPublic, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudGitPublic{}, errors.New("缺少云端实例")
	}
	// Subdirectories belong to desktop task bindings. A cloud instance clones
	// the repository root; do not forward a task-only directory.
	body.Dir = ""
	if err := a.prepareCloudGitAccountConnect(&body); err != nil {
		return CloudGitPublic{}, err
	}
	return a.postCloudAgentGit(instanceID, body)
}

// postCloudAgentGit is the trusted internal write path. Exported callers go
// through ConnectCloudAgentGit first so source="account" cannot be forged
// around a manually supplied token.
func (a *App) postCloudAgentGit(instanceID string, body CloudGitConnect) (CloudGitPublic, error) {
	var view CloudGitPublic
	err := a.remoteControlJSON(http.MethodPost, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/git", body, &view)
	return view, err
}

// prepareCloudGitAccountConnect resolves source="account" and
// source="credential" inside the backend. The webview chooses a repository
// (and, for the create flow, a credential by reference) and submits no token;
// the credential stores are the only places where a GitHub/GitLab secret is
// read. This keeps the simple path independent of a live /user refresh and
// prevents token round-trips through the UI layer. Unknown source values pass
// through untouched, exactly as before.
func (a *App) prepareCloudGitAccountConnect(body *CloudGitConnect) error {
	if body == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(body.Source)) {
	case "":
		return nil
	case "account":
		return a.prepareCloudGitAccountToken(body)
	case "credential":
		return a.prepareCloudGitCredentialToken(body)
	default:
		return nil
	}
}

// prepareCloudGitAccountToken injects the signed-in settings account's token.
func (a *App) prepareCloudGitAccountToken(body *CloudGitConnect) error {
	if strings.TrimSpace(body.Token) != "" {
		return fmt.Errorf("使用已连接账号时不能同时提交手动令牌")
	}
	body.Source = "account"
	switch strings.ToLower(strings.TrimSpace(body.Service)) {
	case "github":
		cred := a.loadGitHubCredential()
		if cred == nil || strings.TrimSpace(cred.AccessToken) == "" {
			return fmt.Errorf("请先在设置中连接 GitHub")
		}
		if !oauth.GitHubScopesHaveRepo(cred.Scopes) {
			return fmt.Errorf("当前 GitHub 连接没有仓库权限，请在设置中断开 GitHub 后重新登录")
		}
		account := cloudGitHubAccountFromCredential(cred)
		body.Service = "github"
		body.Token = strings.TrimSpace(cred.AccessToken)
		if origin := strings.TrimSpace(body.Origin); origin == "" {
			body.Origin = "https://github.com"
		} else if !accountHTTPSRootOrigin(origin) {
			return fmt.Errorf("GitHub 账号令牌只能用于 github.com 的 HTTPS 站点地址；自建地址请使用手动令牌")
		} else if host := hostOfOrigin(origin); host != "github.com" && host != "www.github.com" {
			return fmt.Errorf("GitHub 账号令牌只能用于 github.com；自建地址请使用手动令牌")
		}
		if strings.TrimSpace(body.AuthorName) == "" {
			body.AuthorName = account.Name
		}
		if strings.TrimSpace(body.AuthorEmail) == "" {
			body.AuthorEmail = account.Email
		}
	case "gitlab":
		cred := a.gitlabCredential()
		if cred == nil || strings.TrimSpace(cred.AccessToken) == "" {
			return fmt.Errorf("请先在设置中连接 GitLab")
		}
		if !oauth.GitLabScopesHaveRepo(cred.Scopes) {
			return fmt.Errorf("当前 GitLab 令牌没有仓库写权限，请在设置中重新连接 GitLab")
		}
		body.Service = "gitlab"
		body.Token = strings.TrimSpace(cred.AccessToken)
		accountOrigin := strings.TrimSpace(cred.BaseURL)
		accountHost := hostOfOrigin(accountOrigin)
		if !accountHTTPSRootOrigin(accountOrigin) {
			return fmt.Errorf("GitLab 连接缺少有效的 HTTPS 站点地址，请在设置中重新连接 GitLab")
		}
		if origin := strings.TrimSpace(body.Origin); origin == "" {
			body.Origin = accountOrigin
		} else if !accountHTTPSRootOrigin(origin) {
			return fmt.Errorf("GitLab 账号令牌只能用于已连接实例的 HTTPS 站点地址；其他服务器请使用手动令牌")
		} else if hostOfOrigin(origin) != accountHost {
			return fmt.Errorf("GitLab 账号令牌只能用于已连接的实例；其他服务器请使用手动令牌")
		}
		if strings.TrimSpace(body.AuthorName) == "" {
			body.AuthorName = strings.TrimSpace(cred.DisplayName)
			if body.AuthorName == "" {
				body.AuthorName = strings.TrimSpace(cred.Login)
			}
		}
		if strings.TrimSpace(body.AuthorEmail) == "" {
			body.AuthorEmail = cloudGitLabCommitEmail(cred)
		}
	default:
		return fmt.Errorf("代码平台只支持 GitHub 或 GitLab")
	}
	return nil
}

// prepareCloudGitCredentialToken injects the token of the virtual-repository
// credential the create flow picked (source="credential" + CredentialID).
// The credential is provider- and host-restricted: the connect origin must be
// the site the token was minted for, and the author identity falls back to
// the credential's username with a provider-shaped noreply address.
func (a *App) prepareCloudGitCredentialToken(body *CloudGitConnect) error {
	if strings.TrimSpace(body.Token) != "" {
		return fmt.Errorf("使用已选凭据时不能同时提交手动令牌")
	}
	credentialID := strings.TrimSpace(body.CredentialID)
	if credentialID == "" {
		return fmt.Errorf("缺少所选凭据")
	}
	body.Source = "credential"
	resolved, err := a.gitPlatformResolveCredential(strings.ToLower(strings.TrimSpace(body.Service)), credentialID)
	if err != nil {
		return err
	}
	body.Service = resolved.service
	body.Token = resolved.token
	origin := strings.TrimSpace(body.Origin)
	if origin == "" {
		origin = resolved.origin
	}
	if !accountHTTPSRootOrigin(origin) {
		return fmt.Errorf("站点地址必须是 HTTPS 站点根地址")
	}
	if hostOfOrigin(origin) != hostOfOrigin(resolved.origin) {
		return fmt.Errorf("所选凭据只能用于 %s 的仓库", hostOfOrigin(resolved.origin))
	}
	body.Origin = origin
	if strings.TrimSpace(body.AuthorName) == "" {
		body.AuthorName = resolved.username
		if body.AuthorName == "" {
			body.AuthorName = "MaClaw"
		}
	}
	if strings.TrimSpace(body.AuthorEmail) == "" {
		if resolved.service == "github" {
			body.AuthorEmail = resolved.username + "@users.noreply.github.com"
		} else {
			body.AuthorEmail = resolved.username + "@users.noreply." + hostOfOrigin(resolved.origin)
		}
	}
	return nil
}

// accountHTTPSRootOrigin is the fail-closed origin check for account-bound
// credentials. The token may be embedded into the clone URL by the srv, so an
// account token must never ride plaintext HTTP, userinfo, query strings, or a
// non-root path even when the hostname happens to match.
func accountHTTPSRootOrigin(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	return strings.EqualFold(parsed.Scheme, "https") &&
		(parsed.Path == "" || parsed.Path == "/") &&
		parsed.RawQuery == "" && parsed.Fragment == ""
}

// GetCloudAgentGit reads the instance's git view (no token) — which repo is
// bound and whether the credential came from the signed-in account.
func (a *App) GetCloudAgentGit(instanceID string) (CloudGitPublic, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudGitPublic{}, errors.New("缺少云端实例")
	}
	var view CloudGitPublic
	err := a.remoteControlJSON(http.MethodGet, "/api/v1/cloud-agents/"+url.PathEscape(instanceID)+"/git", nil, &view)
	return view, err
}

// CloudSrvNode is one of the signed-in user's own private maclawsrv
// candidates: a registered edge node that has srv installed.
type CloudSrvNode struct {
	NodeID  string `json:"node_id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Online  bool   `json:"online"`
}

// CloudSrvState is the user's cloud-srv choice plus the private nodes they
// may pick. An empty NodeID means the public (system default) maclawsrv.
type CloudSrvState struct {
	NodeID string         `json:"node_id"`
	Nodes  []CloudSrvNode `json:"nodes"`
}

// GetCloudSrvChoice reads the signed-in user's public/private choice and
// their srv-capable private nodes.
func (a *App) GetCloudSrvChoice() (CloudSrvState, error) {
	var payload CloudSrvState
	if err := a.remoteControlJSON(http.MethodGet, "/api/v1/cloud-agents/srv", nil, &payload); err != nil {
		return CloudSrvState{}, err
	}
	if payload.Nodes == nil {
		payload.Nodes = []CloudSrvNode{}
	}
	return payload, nil
}

// SetCloudSrvChoice pins the user's cloud tasks to one private node srv, or
// back to the public maclawsrv when nodeID is empty. The hub answers the
// same payload as GetCloudSrvChoice so no refetch is needed.
func (a *App) SetCloudSrvChoice(nodeID string) (CloudSrvState, error) {
	var payload CloudSrvState
	err := a.remoteControlJSON(http.MethodPut, "/api/v1/cloud-agents/srv", map[string]string{
		"node_id": strings.TrimSpace(nodeID),
	}, &payload)
	if err != nil {
		return CloudSrvState{}, err
	}
	if payload.Nodes == nil {
		payload.Nodes = []CloudSrvNode{}
	}
	return payload, nil
}
