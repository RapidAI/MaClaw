package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	onlineHelpGlobalSettingsKey  = "online_help_global"
	onlineHelpGlobalSyncStateKey = "online_help_global_sync_state"
)

// onlineHelpGlobalSyncState keeps the shared-mirror status seen by the global
// admin without probing every tenant MaClawSrv on every page view.
type onlineHelpGlobalSyncState struct {
	Initialized            bool   `json:"initialized,omitempty"`
	MirrorReady            bool   `json:"mirror_ready"`
	DocMirrorReady         bool   `json:"doc_mirror_ready"`
	SyncPending            bool   `json:"sync_pending"`
	LastSuccessRevision    string `json:"last_success_revision,omitempty"`
	DocLastSuccessRevision string `json:"doc_last_success_revision,omitempty"`
	HasDocState            bool   `json:"has_doc_state,omitempty"`
}

func loadOnlineHelpGlobalSyncState(ctx context.Context, system store.SystemSettingsRepository) (onlineHelpGlobalSyncState, bool) {
	system = globalSystemSettings(system)
	if system == nil {
		return onlineHelpGlobalSyncState{}, false
	}
	raw, err := system.Get(ctx, onlineHelpGlobalSyncStateKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return onlineHelpGlobalSyncState{}, false
	}
	var state onlineHelpGlobalSyncState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return onlineHelpGlobalSyncState{}, false
	}
	return state, true
}

func saveOnlineHelpGlobalSyncState(ctx context.Context, system store.SystemSettingsRepository, state onlineHelpGlobalSyncState) error {
	system = globalSystemSettings(system)
	if system == nil {
		return botmgmt.ErrSettingsUnavailable
	}
	if !state.Initialized && !state.MirrorReady && !state.DocMirrorReady && !state.SyncPending && state.LastSuccessRevision == "" && state.DocLastSuccessRevision == "" && !state.HasDocState {
		return system.Set(ctx, onlineHelpGlobalSyncStateKey, "")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return system.Set(ctx, onlineHelpGlobalSyncStateKey, string(raw))
}

func onlineHelpGlobalSyncStateFromRows(rows []helpSharedServerState) onlineHelpGlobalSyncState {
	state := onlineHelpGlobalSyncState{Initialized: true}
	for _, row := range rows {
		if row.MirrorReady {
			state.MirrorReady = true
		}
		if row.DocMirrorReady {
			state.DocMirrorReady = true
		}
		if row.SyncPending {
			state.SyncPending = true
		}
		if state.LastSuccessRevision == "" {
			state.LastSuccessRevision = strings.TrimSpace(row.LastSuccessRevision)
		}
		if state.DocLastSuccessRevision == "" {
			state.DocLastSuccessRevision = strings.TrimSpace(row.DocLastRevision)
		}
		if row.DocMirrorReady || row.DocLastRevision != "" || row.DocLastError != "" {
			state.HasDocState = true
		}
	}
	return state
}

// mergeOnlineHelpGlobalSyncState keeps the last published revision visible
// when a sync attempt fails on every server before reporting any state.
func mergeOnlineHelpGlobalSyncState(prev, next onlineHelpGlobalSyncState, hadError bool) onlineHelpGlobalSyncState {
	if !hadError && !next.SyncPending {
		return next
	}
	if next.MirrorReady || next.LastSuccessRevision != "" || next.DocMirrorReady || next.DocLastSuccessRevision != "" {
		return next
	}
	next.MirrorReady = prev.MirrorReady
	next.LastSuccessRevision = prev.LastSuccessRevision
	if prev.HasDocState {
		next.DocMirrorReady = prev.DocMirrorReady
		next.DocLastSuccessRevision = prev.DocLastSuccessRevision
		next.HasDocState = true
	}
	return next
}

// onlineHelpGlobalSettings is the global half of MaClaw Help configuration.
// Employee identity fields are shared by every tenant's help employee; each
// tenant still owns its knowledge library and its MaClawSrv connection.
type onlineHelpGlobalSettings struct {
	Enabled        bool   `json:"enabled"`
	Description    string `json:"description"`
	AvatarDataURL  string `json:"avatar_data_url"`
	ServiceGroupID string `json:"service_group_id,omitempty"`
}

func loadOnlineHelpGlobalSettings(ctx context.Context, system store.SystemSettingsRepository) (onlineHelpGlobalSettings, bool) {
	system = globalSystemSettings(system)
	if system == nil {
		return onlineHelpGlobalSettings{}, false
	}
	raw, err := system.Get(ctx, onlineHelpGlobalSettingsKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return onlineHelpGlobalSettings{}, false
	}
	var settings onlineHelpGlobalSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return onlineHelpGlobalSettings{}, false
	}
	settings.ServiceGroupID = botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID)
	return settings, true
}

func saveOnlineHelpGlobalSettings(ctx context.Context, system store.SystemSettingsRepository, settings onlineHelpGlobalSettings) error {
	system = globalSystemSettings(system)
	if system == nil {
		return botmgmt.ErrSettingsUnavailable
	}
	settings.ServiceGroupID = botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID)
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return system.Set(ctx, onlineHelpGlobalSettingsKey, string(raw))
}

func onlineHelpTenantIDs(ctx context.Context, tenants store.TenantRepository) []string {
	if tenants == nil {
		return nil
	}
	listed, err := tenants.List(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(listed))
	for _, tenant := range listed {
		if tenant == nil || tenant.DeletedAt != nil {
			continue
		}
		id := strings.TrimSpace(tenant.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func effectiveOnlineHelpGlobalSettings(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository) onlineHelpGlobalSettings {
	settings, ok := loadOnlineHelpGlobalSettings(ctx, system)
	if ok {
		return settings
	}
	// First run after the global tab was introduced: preserve an existing
	// tenant's identity fields instead of wiping them on the first global save.
	out := onlineHelpGlobalSettings{}
	for _, tenantID := range onlineHelpTenantIDs(ctx, tenants) {
		scoped := scopedSystemSettingsForTenant(tenantID, system)
		tenant := loadOnlineHelpSettings(ctx, scoped)
		if tenant.Enabled {
			out.Enabled = true
		}
		if out.Description == "" {
			out.Description = strings.TrimSpace(tenant.Description)
		}
		if out.AvatarDataURL == "" {
			out.AvatarDataURL = strings.TrimSpace(tenant.AvatarDataURL)
		}
		if out.ServiceGroupID == "" {
			out.ServiceGroupID = strings.TrimSpace(tenant.ServiceGroupID)
		}
	}
	out.ServiceGroupID = botmgmt.NormalizeOnlineHelpServiceGroup(out.ServiceGroupID)
	return out
}

func helpSharedSourceEffective(settings helpSharedSourceSettings) (gitURL, gitBranch, docURL, docBranch string) {
	gitURL = strings.TrimSpace(settings.GitURL)
	if gitURL == "" {
		gitURL = onlineHelpDefaultGitURL
	}
	gitBranch = strings.TrimSpace(settings.GitBranch)
	if gitBranch == "" {
		gitBranch = onlineHelpDefaultGitBranch
	}
	docURL = strings.TrimSpace(settings.DocGitURL)
	if docURL == "" {
		docURL = onlineHelpDefaultDocGitURL
	}
	docBranch = strings.TrimSpace(settings.DocGitBranch)
	if docBranch == "" {
		docBranch = onlineHelpDefaultDocGitBranch
	}
	return
}

func onlineHelpGlobalView(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository) map[string]any {
	global := effectiveOnlineHelpGlobalSettings(ctx, system, tenants)
	shared := loadHelpSharedSource(ctx, system)
	gitURL, gitBranch, docURL, docBranch := helpSharedSourceEffective(shared)

	mirrorReady := false
	lastRevision := ""
	lastSyncAt := ""
	for _, tenantID := range onlineHelpTenantIDs(ctx, tenants) {
		scoped := scopedSystemSettingsForTenant(tenantID, system)
		settings := loadOnlineHelpSettings(ctx, scoped)
		if settings.MirrorReady {
			mirrorReady = true
		}
		if lastRevision == "" {
			lastRevision = strings.TrimSpace(settings.LastSuccessRevision)
		}
		if lastSyncAt == "" {
			lastSyncAt = strings.TrimSpace(settings.LastSyncAt)
		}
	}
	syncState, hasSyncState := loadOnlineHelpGlobalSyncState(ctx, system)
	if hasSyncState {
		if syncState.SyncPending {
			// Only an in-flight shared sync reads the servers. A settled poll
			// clears the marker; an ordinary page load never probes them.
			rows := helpSharedServerStates(ctx, system, tenants)
			live := onlineHelpGlobalSyncStateFromRows(rows)
			hadError := false
			for _, row := range rows {
				if row.LastError != "" {
					hadError = true
					break
				}
			}
			live = mergeOnlineHelpGlobalSyncState(syncState, live, hadError)
			if !live.SyncPending {
				_ = saveOnlineHelpGlobalSyncState(ctx, system, live)
			}
			syncState = live
		}
		mirrorReady = syncState.MirrorReady
		lastRevision = syncState.LastSuccessRevision
		lastSyncAt = ""
	}

	view := map[string]any{
		"enabled":               global.Enabled,
		"description":           global.Description,
		"avatar_data_url":       global.AvatarDataURL,
		"service_group_id":      botmgmt.NormalizeOnlineHelpServiceGroup(global.ServiceGroupID),
		"git_url":               gitURL,
		"git_branch":            gitBranch,
		"doc_git_url":           docURL,
		"doc_git_branch":        docBranch,
		"git_token_set":         shared.GitTokenSet,
		"doc_git_token_set":     shared.DocGitTokenSet,
		"maclawsrv_ready":       true,
		"tools_ready":           true,
		"message":               "",
		"mirror_ready":          mirrorReady,
		"sync_pending":          hasSyncState && syncState.SyncPending,
		"last_success_revision": lastRevision,
		"last_sync_at":          lastSyncAt,
	}
	if hasSyncState && syncState.HasDocState {
		view["doc_mirror_ready"] = syncState.DocMirrorReady
		if syncState.DocLastSuccessRevision != "" {
			view["doc_last_success_revision"] = syncState.DocLastSuccessRevision
		}
	}
	return view
}

// GetOnlineHelpGlobalAdminHandler GET /api/admin/online-help for global admins.
// It reads global settings only and never probes a tenant MaClawSrv.
func GetOnlineHelpGlobalAdminHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
			return
		}
		writeJSON(w, http.StatusOK, onlineHelpGlobalView(r.Context(), system, tenants))
	}
}

// PutOnlineHelpGlobalAdminHandler saves the global online-help identity and
// the shared source/documentation repository settings, then fans the identity
// fields out to every tenant's help employee.
func PutOnlineHelpGlobalAdminHandler(system store.SystemSettingsRepository, tenants store.TenantRepository, sender veMachineEventSender, issuer onlineHelpLLMIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use PUT")
			return
		}
		var in onlineHelpPutRequest
		r.Body = http.MaxBytesReader(w, r.Body, veSettingsBodyMaxBytes)
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		if err := validateOnlineHelpAvatar(in.AvatarDataURL); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_AVATAR", err.Error())
			return
		}
		previousShared := loadHelpSharedSource(r.Context(), system)
		gitURL, gitBranch, docURL, docBranch := helpSharedSourceEffective(previousShared)
		if next := strings.TrimSpace(in.GitURL); next != "" {
			gitURL = next
		}
		if next := strings.TrimSpace(in.GitBranch); next != "" {
			gitBranch = next
		}
		if next := strings.TrimSpace(in.DocGitURL); next != "" {
			docURL = next
		}
		if next := strings.TrimSpace(in.DocGitBranch); next != "" {
			docBranch = next
		}
		if err := validateOnlineHelpGitRemote(gitURL, gitBranch); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_GIT_REMOTE", err.Error())
			return
		}
		if err := validateOnlineHelpGitRemote(docURL, docBranch); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DOC_GIT_REMOTE", err.Error())
			return
		}
		global := effectiveOnlineHelpGlobalSettings(r.Context(), system, tenants)
		if in.ServiceGroupID != nil {
			nextGroup := botmgmt.NormalizeOnlineHelpServiceGroup(*in.ServiceGroupID)
			if !globalOnlineHelpServiceGroupKnown(r.Context(), system, tenants, nextGroup) {
				writeError(w, http.StatusBadRequest, "INVALID_SERVICE_GROUP", "unknown service group")
				return
			}
			global.ServiceGroupID = nextGroup
		} else {
			global.ServiceGroupID = botmgmt.NormalizeOnlineHelpServiceGroup(global.ServiceGroupID)
		}
		global.Description = strings.TrimSpace(in.Description)
		global.AvatarDataURL = strings.TrimSpace(in.AvatarDataURL)
		if err := saveOnlineHelpGlobalSettings(r.Context(), system, global); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
			return
		}

		baseSystem := globalSystemSettings(system)
		if in.GitToken != nil {
			if err := baseSystem.Set(r.Context(), helpSharedGitTokenKey, strings.TrimSpace(*in.GitToken)); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
				return
			}
		}
		if in.DocGitToken != nil {
			if err := baseSystem.Set(r.Context(), helpSharedDocGitTokenKey, strings.TrimSpace(*in.DocGitToken)); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
				return
			}
		}
		shared := helpSharedSourceSettings{GitURL: gitURL, GitBranch: gitBranch, DocGitURL: docURL, DocGitBranch: docBranch}
		shared.GitTokenSet = loadHelpSharedToken(r.Context(), baseSystem, helpSharedGitTokenKey) != ""
		shared.DocGitTokenSet = loadHelpSharedToken(r.Context(), baseSystem, helpSharedDocGitTokenKey) != ""
		if err := saveHelpSharedSource(r.Context(), baseSystem, shared); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
			return
		}
		remoteChanged := strings.TrimSpace(previousShared.GitURL) != gitURL ||
			strings.TrimSpace(previousShared.GitBranch) != gitBranch ||
			strings.TrimSpace(previousShared.DocGitURL) != docURL ||
			strings.TrimSpace(previousShared.DocGitBranch) != docBranch
		sharedChanged := remoteChanged || in.GitToken != nil || in.DocGitToken != nil
		if remoteChanged {
			_ = saveOnlineHelpGlobalSyncState(r.Context(), baseSystem, onlineHelpGlobalSyncState{Initialized: true})
		}
		if sharedChanged {
			_ = pushHelpSharedSource(r.Context(), baseSystem, tenants, shared, false, in.GitToken != nil, in.DocGitToken != nil)
		}

		applyGlobalOnlineHelpToTenants(r.Context(), baseSystem, tenants, global, shared, sender, issuer)
		writeJSON(w, http.StatusOK, onlineHelpGlobalView(r.Context(), baseSystem, tenants))
	}
}

func globalOnlineHelpServiceGroupKnown(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository, groupID string) bool {
	if llmservice.IsSystemFreeServiceGroup(groupID) {
		return true
	}
	seenTenant := false
	for _, tenantID := range onlineHelpTenantIDs(ctx, tenants) {
		seenTenant = true
		scoped := scopedSystemSettingsForTenant(tenantID, system)
		reg, err := loadCachedLLMServiceRegistryReadOnly(ctx, scoped)
		if err == nil && reg != nil && reg.FindModelServiceGroup(groupID) != nil {
			return true
		}
	}
	if seenTenant {
		return false
	}
	reg, err := loadCachedLLMServiceRegistryReadOnly(ctx, globalSystemSettings(system))
	return err == nil && reg != nil && reg.FindModelServiceGroup(groupID) != nil
}

func applyGlobalOnlineHelpToTenants(ctx context.Context, baseSystem store.SystemSettingsRepository, tenants store.TenantRepository, global onlineHelpGlobalSettings, shared helpSharedSourceSettings, sender veMachineEventSender, issuer onlineHelpLLMIssuer) {
	svc := onlineHelpBotService(baseSystem)
	for _, tenantID := range onlineHelpTenantIDs(ctx, tenants) {
		scoped := scopedSystemSettingsForTenant(tenantID, baseSystem)
		settings := loadOnlineHelpSettings(ctx, scoped)
		prevGroup := botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID)
		nextGroup := botmgmt.NormalizeOnlineHelpServiceGroup(global.ServiceGroupID)
		if nextGroup == "" {
			nextGroup = prevGroup
		}
		settings.Description = global.Description
		settings.AvatarDataURL = global.AvatarDataURL
		settings.ServiceGroupID = nextGroup
		settings.GitURL = shared.GitURL
		settings.GitBranch = shared.GitBranch
		settings.DocGitURL = shared.DocGitURL
		settings.DocGitBranch = shared.DocGitBranch
		settings.GitTokenSet = loadHelpSharedToken(ctx, baseSystem, helpSharedGitTokenKey) != ""
		settings.DocGitTokenSet = loadHelpSharedToken(ctx, baseSystem, helpSharedDocGitTokenKey) != ""
		settings.touch(onlineHelpTouchDescription | onlineHelpTouchAvatar | onlineHelpTouchServiceGroup |
			onlineHelpTouchGitURL | onlineHelpTouchGitBranch | onlineHelpTouchDocGitURL | onlineHelpTouchDocGitBranch |
			onlineHelpTouchGitTokenSet | onlineHelpTouchDocGitTokenSet)
		if err := saveOnlineHelpSettings(ctx, scoped, &settings); err != nil {
			log.Printf("[online-help] global config save failed hub_tenant_id=%s", tenantID)
			continue
		}
		if registry := loadVERegistry(ctx, scoped); registry.findByID(onlineHelpEmployeeID) >= 0 {
			if entry, err := relockOnlineHelpEmployee(ctx, scoped, settings); err == nil {
				emitOnlineHelpListUpdate(sender, tenantID, entry)
			}
		}
		if nextGroup == prevGroup {
			continue
		}
		userID := strings.TrimSpace(settings.HelpUserID)
		if userID == "" || svc == nil {
			continue
		}
		cred := loadOnlineHelpCredential(ctx, scoped)
		user := botmgmt.HelpUserResult{UserID: userID, APIKey: cred.APIKey, APISecret: cred.APISecret}
		if strings.TrimSpace(settings.HelpInstanceID) != "" {
			if err := svc.PatchHelpInstanceServiceGroup(ctx, tenantID, user, settings.HelpInstanceID, nextGroup); err != nil {
				log.Printf("[online-help] global service group patch failed hub_tenant_id=%s", tenantID)
			}
		}
		if issuer != nil {
			if err := bindOnlineHelpLLM(ctx, svc, scoped, tenantID, user, nextGroup, issuer); err != nil {
				log.Printf("[online-help] global llm bind failed hub_tenant_id=%s group=%s", tenantID, nextGroup)
			}
		}
	}
}

// PostOnlineHelpGlobalEnableHandler sets the global switch and provisions
// each connected tenant's help employee.
func PostOnlineHelpGlobalEnableHandler(system store.SystemSettingsRepository, tenants store.TenantRepository, sender veMachineEventSender, issuer onlineHelpLLMIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		if !decodeOptionalJSONObject(w, r) {
			return
		}
		baseSystem := globalSystemSettings(system)
		global := effectiveOnlineHelpGlobalSettings(r.Context(), baseSystem, tenants)
		global.Enabled = true
		if err := saveOnlineHelpGlobalSettings(r.Context(), baseSystem, global); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
			return
		}
		shared := loadHelpSharedSource(r.Context(), baseSystem)
		for _, tenantID := range onlineHelpTenantIDs(r.Context(), tenants) {
			if err := enableOnlineHelpForTenant(r.Context(), baseSystem, sender, issuer, tenantID, global, shared); err != nil {
				log.Printf("[online-help] global enable skipped hub_tenant_id=%s: %v", tenantID, err)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "employee_id": onlineHelpEmployeeID})
	}
}

func enableOnlineHelpForTenant(ctx context.Context, baseSystem store.SystemSettingsRepository, sender veMachineEventSender, issuer onlineHelpLLMIssuer, tenantID string, global onlineHelpGlobalSettings, shared helpSharedSourceSettings) error {
	svc := onlineHelpBotService(baseSystem)
	recorded, err := svc.HelpConnectionRecorded(ctx, tenantID)
	if err != nil {
		return err
	}
	if !recorded {
		return nil
	}
	if err := svc.GateOnlineHelp(ctx, tenantID); err != nil {
		return err
	}
	scoped := scopedSystemSettingsForTenant(tenantID, baseSystem)
	settings := loadOnlineHelpSettings(ctx, scoped)
	previousUserID := strings.TrimSpace(settings.HelpUserID)
	previousBase := settings.HelpBaseURL
	cred := loadOnlineHelpCredential(ctx, scoped)
	settings.Description = global.Description
	settings.AvatarDataURL = global.AvatarDataURL
	settings.ServiceGroupID = botmgmt.NormalizeOnlineHelpServiceGroup(global.ServiceGroupID)
	gitURL, gitBranch, docURL, docBranch := helpSharedSourceEffective(shared)
	settings.GitURL = gitURL
	settings.GitBranch = gitBranch
	settings.DocGitURL = docURL
	settings.DocGitBranch = docBranch
	settings.touch(onlineHelpTouchDescription | onlineHelpTouchAvatar | onlineHelpTouchServiceGroup |
		onlineHelpTouchGitURL | onlineHelpTouchGitBranch | onlineHelpTouchDocGitURL | onlineHelpTouchDocGitBranch)
	user, err := svc.EnsureHelpUser(ctx, tenantID, previousUserID, cred)
	markHelpKnowledgeDetached(&settings, previousUserID, user.Created)
	retireHelpMirrorIfServerMoved(&settings, previousBase, user)
	if strings.TrimSpace(user.UserID) != "" {
		settings.HelpUserID = user.UserID
		settings.touch(onlineHelpTouchHelpUser)
		if strings.TrimSpace(user.BaseURL) != "" {
			settings.HelpBaseURL = user.BaseURL
			settings.touch(onlineHelpTouchHelpBase)
		}
		if strings.TrimSpace(user.APIKey) != "" && strings.TrimSpace(user.APISecret) != "" {
			cred = botmgmt.HelpCredential{APIKey: user.APIKey, APISecret: user.APISecret}
			_ = saveOnlineHelpCredential(ctx, scoped, cred)
		}
	}
	if err != nil {
		// A partial EnsureHelpUser result still names a real user; persist it
		// so the next global enable reuses that account instead of minting one.
		if strings.TrimSpace(settings.HelpUserID) != "" && settings.dirty != 0 {
			_ = saveOnlineHelpSettings(ctx, scoped, &settings)
		}
		return err
	}
	instance, err := svc.EnsureHelpInstance(ctx, tenantID, user, settings.HelpInstanceID, settings.ServiceGroupID)
	if err != nil {
		return err
	}
	settings.HelpInstanceID = instance.ID
	settings.touch(onlineHelpTouchHelpInstance)
	if strings.TrimSpace(instance.BaseURL) != "" {
		settings.HelpBaseURL = instance.BaseURL
		settings.touch(onlineHelpTouchHelpBase)
	}
	if issuer != nil {
		if err := bindOnlineHelpLLM(ctx, svc, scoped, tenantID, user, settings.ServiceGroupID, issuer); err != nil {
			log.Printf("[online-help] global enable llm bind failed hub_tenant_id=%s group=%s", tenantID, settings.ServiceGroupID)
			if strings.TrimSpace(settings.LastError) == "" {
				settings.LastError = onlineHelpLLMApplyError
				settings.touch(onlineHelpTouchLastError)
			}
		}
	}
	settings.Enabled = true
	settings.touch(onlineHelpTouchEnabled)
	if err := saveOnlineHelpSettings(ctx, scoped, &settings); err != nil {
		return err
	}
	entry, err := relockOnlineHelpEmployee(ctx, scoped, settings)
	if err != nil {
		return err
	}
	emitOnlineHelpListUpdate(sender, tenantID, entry)
	return nil
}

// PostOnlineHelpGlobalDisableHandler flips the global switch and mirrors the
// off state into every tenant. It keeps users, instances, and knowledge.
func PostOnlineHelpGlobalDisableHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		baseSystem := globalSystemSettings(system)
		global := effectiveOnlineHelpGlobalSettings(r.Context(), baseSystem, tenants)
		global.Enabled = false
		if err := saveOnlineHelpGlobalSettings(r.Context(), baseSystem, global); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
			return
		}
		for _, tenantID := range onlineHelpTenantIDs(r.Context(), tenants) {
			scoped := scopedSystemSettingsForTenant(tenantID, baseSystem)
			settings := loadOnlineHelpSettings(r.Context(), scoped)
			if !settings.Enabled {
				continue
			}
			settings.Enabled = false
			settings.touch(onlineHelpTouchEnabled)
			if err := saveOnlineHelpSettings(r.Context(), scoped, &settings); err != nil {
				log.Printf("[online-help] global disable save failed hub_tenant_id=%s", tenantID)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "employee_id": onlineHelpEmployeeID})
	}
}

// PostOnlineHelpGlobalSyncHandler fetches the shared source and docs mirrors
// now. Defaults are persisted so the same remotes appear after the first save.
func PostOnlineHelpGlobalSyncHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		baseSystem := globalSystemSettings(system)
		shared := loadHelpSharedSource(r.Context(), baseSystem)
		gitURL, gitBranch, docURL, docBranch := helpSharedSourceEffective(shared)
		changed := strings.TrimSpace(shared.GitURL) == "" || strings.TrimSpace(shared.GitBranch) == "" ||
			strings.TrimSpace(shared.DocGitURL) == "" || strings.TrimSpace(shared.DocGitBranch) == ""
		shared.GitURL = gitURL
		shared.GitBranch = gitBranch
		shared.DocGitURL = docURL
		shared.DocGitBranch = docBranch
		if changed {
			if err := saveHelpSharedSource(r.Context(), baseSystem, shared); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
				return
			}
		}
		rows := pushHelpSharedSource(r.Context(), baseSystem, tenants, shared, true, false, false)
		state := onlineHelpGlobalSyncStateFromRows(rows)
		ok := true
		lastError := ""
		for _, row := range rows {
			if row.LastError != "" {
				ok = false
				if lastError == "" {
					lastError = row.LastError
				}
			}
		}
		if prev, hasPrev := loadOnlineHelpGlobalSyncState(r.Context(), baseSystem); hasPrev {
			state = mergeOnlineHelpGlobalSyncState(prev, state, !ok)
		}
		_ = saveOnlineHelpGlobalSyncState(r.Context(), baseSystem, state)
		payload := map[string]any{
			"ok":                        ok,
			"sync_pending":              state.SyncPending,
			"last_error":                lastError,
			"last_success_revision":     state.LastSuccessRevision,
			"doc_last_success_revision": state.DocLastSuccessRevision,
		}
		if ok {
			payload["last_error"] = ""
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// GetOnlineHelpGlobalServiceGroupsHandler lists the union of model service
// groups available across tenants so the global selector can offer a group id.
func GetOnlineHelpGlobalServiceGroupsHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
			return
		}
		seen := map[string]struct{}{}
		groups := make([]map[string]string, 0)
		add := func(reg *llmservice.Registry) {
			if reg == nil {
				return
			}
			for _, group := range reg.ModelServiceGroups {
				key := strings.ToLower(strings.TrimSpace(group.ID))
				if key == "" {
					continue
				}
				if _, ok := seen[key]; ok {
					continue
				}
				seen[key] = struct{}{}
				groups = append(groups, map[string]string{"id": group.ID, "name": group.Name})
			}
		}
		tenantIDs := onlineHelpTenantIDs(r.Context(), tenants)
		if len(tenantIDs) == 0 {
			if reg, err := loadCachedLLMServiceRegistryReadOnly(r.Context(), globalSystemSettings(system)); err == nil {
				add(reg)
			}
		} else {
			for _, tenantID := range tenantIDs {
				scoped := scopedSystemSettingsForTenant(tenantID, system)
				if reg, err := loadCachedLLMServiceRegistryReadOnly(r.Context(), scoped); err == nil {
					add(reg)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"model_service_groups": groups})
	}
}
