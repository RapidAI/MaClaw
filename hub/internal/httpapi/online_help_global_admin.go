package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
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

// onlineHelpGlobalSettings is the global half of MaClaw Help configuration:
// the feature switch. Employee identity (name, description, avatar) and the
// model service group belong to each tenant; every tenant configures its own
// help employee on its online-help page, together with its own knowledge
// library and MaClawSrv connection.
type onlineHelpGlobalSettings struct {
	Enabled bool `json:"enabled"`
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
	return settings, true
}

func saveOnlineHelpGlobalSettings(ctx context.Context, system store.SystemSettingsRepository, settings onlineHelpGlobalSettings) error {
	system = globalSystemSettings(system)
	if system == nil {
		return botmgmt.ErrSettingsUnavailable
	}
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
	// First run after the global switch was introduced: keep the feature on
	// when any tenant's help employee is enabled instead of flipping the
	// switch off on the first global save. Identity fields are not harvested
	// here — they were always tenant-owned copies.
	out := onlineHelpGlobalSettings{}
	for _, tenantID := range onlineHelpTenantIDs(ctx, tenants) {
		scoped := scopedSystemSettingsForTenant(tenantID, system)
		tenant := loadOnlineHelpSettings(ctx, scoped)
		if tenant.Enabled {
			out.Enabled = true
			break
		}
	}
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
		// The sync state carries no timestamp, so keep the tenant-derived
		// last_sync_at: blanking it would erase the only "when" on the
		// status line the first time a sync state is saved.
	}

	view := map[string]any{
		"enabled":               global.Enabled,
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

// PutOnlineHelpGlobalAdminHandler saves the shared source/documentation
// repository settings and the feature switch. Employee identity fields in the
// body (description, avatar, display name, service group) are ignored: they
// belong to each tenant's own online-help page. No machine events or LLM
// binds run here — nothing in the shared half touches an employee.
func PutOnlineHelpGlobalAdminHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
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
			// The tenant-side copies mirror the shared schedule for the form.
			// A save that changed no shared value leaves them alone.
			applyGlobalOnlineHelpToTenants(r.Context(), baseSystem, tenants, shared)
		}
		writeJSON(w, http.StatusOK, onlineHelpGlobalView(r.Context(), baseSystem, tenants))
	}
}

func applyGlobalOnlineHelpToTenants(ctx context.Context, baseSystem store.SystemSettingsRepository, tenants store.TenantRepository, shared helpSharedSourceSettings) {
	// Only the shared mirrors fan out here. Identity fields stay untouched:
	// each tenant's help employee carries its own name, description, avatar,
	// and service group now.
	gitTokenSet := loadHelpSharedToken(ctx, baseSystem, helpSharedGitTokenKey) != ""
	docGitTokenSet := loadHelpSharedToken(ctx, baseSystem, helpSharedDocGitTokenKey) != ""
	for _, tenantID := range onlineHelpTenantIDs(ctx, tenants) {
		scoped := scopedSystemSettingsForTenant(tenantID, baseSystem)
		settings := loadOnlineHelpSettings(ctx, scoped)
		settings.GitURL = shared.GitURL
		settings.GitBranch = shared.GitBranch
		settings.DocGitURL = shared.DocGitURL
		settings.DocGitBranch = shared.DocGitBranch
		settings.GitTokenSet = gitTokenSet
		settings.DocGitTokenSet = docGitTokenSet
		settings.touch(onlineHelpTouchGitURL | onlineHelpTouchGitBranch | onlineHelpTouchDocGitURL | onlineHelpTouchDocGitBranch |
			onlineHelpTouchGitTokenSet | onlineHelpTouchDocGitTokenSet)
		if err := saveOnlineHelpSettings(ctx, scoped, &settings); err != nil {
			log.Printf("[online-help] global config save failed hub_tenant_id=%s", tenantID)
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
			if err := enableOnlineHelpForTenant(r.Context(), baseSystem, sender, issuer, tenantID, shared); err != nil {
				log.Printf("[online-help] global enable skipped hub_tenant_id=%s: %v", tenantID, err)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "employee_id": onlineHelpEmployeeID})
	}
}

func enableOnlineHelpForTenant(ctx context.Context, baseSystem store.SystemSettingsRepository, sender veMachineEventSender, issuer onlineHelpLLMIssuer, tenantID string, shared helpSharedSourceSettings) error {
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
	// Identity (name, description, avatar) and the service group stay the
	// tenant's own. A blank group is the reserved free group.
	settings.ServiceGroupID = botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID)
	gitURL, gitBranch, docURL, docBranch := helpSharedSourceEffective(shared)
	settings.GitURL = gitURL
	settings.GitBranch = gitBranch
	settings.DocGitURL = docURL
	settings.DocGitBranch = docBranch
	settings.touch(onlineHelpTouchServiceGroup |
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

// syncOnlineHelpSharedMirrors is the shared half of "sync now": persist the
// effective remotes, push the schedule to every distinct help server, and
// fetch the shared source and docs mirrors now. The fetch itself runs on
// MaClawSrv and can keep running after this returns; the saved sync state
// carries sync_pending and the admin view settles it from the server rows.
// ok is false when at least one server reported an error; err is a settings
// store failure that aborted the run.
func syncOnlineHelpSharedMirrors(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository) (ok bool, lastError string, state onlineHelpGlobalSyncState, err error) {
	baseSystem := globalSystemSettings(system)
	shared := loadHelpSharedSource(ctx, baseSystem)
	gitURL, gitBranch, docURL, docBranch := helpSharedSourceEffective(shared)
	changed := strings.TrimSpace(shared.GitURL) == "" || strings.TrimSpace(shared.GitBranch) == "" ||
		strings.TrimSpace(shared.DocGitURL) == "" || strings.TrimSpace(shared.DocGitBranch) == ""
	shared.GitURL = gitURL
	shared.GitBranch = gitBranch
	shared.DocGitURL = docURL
	shared.DocGitBranch = docBranch
	if changed {
		if err = saveHelpSharedSource(ctx, baseSystem, shared); err != nil {
			return false, "", state, err
		}
	}
	rows := pushHelpSharedSource(ctx, baseSystem, tenants, shared, true, false, false)
	state = onlineHelpGlobalSyncStateFromRows(rows)
	ok = true
	for _, row := range rows {
		if row.LastError != "" {
			ok = false
			if lastError == "" {
				lastError = row.LastError
			}
		}
	}
	if prev, hasPrev := loadOnlineHelpGlobalSyncState(ctx, baseSystem); hasPrev {
		state = mergeOnlineHelpGlobalSyncState(prev, state, !ok)
	}
	_ = saveOnlineHelpGlobalSyncState(ctx, baseSystem, state)
	return ok, lastError, state, nil
}

// PostOnlineHelpGlobalSyncHandler fetches the shared source and docs mirrors
// now. Defaults are persisted so the same remotes appear after the first save.
func PostOnlineHelpGlobalSyncHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		ok, lastError, state, err := syncOnlineHelpSharedMirrors(r.Context(), system, tenants)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
			return
		}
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
