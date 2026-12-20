package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	helpSharedSourceKey      = "help_shared_source"
	helpSharedGitTokenKey    = "help_shared_git_token"
	helpSharedDocGitTokenKey = "help_shared_doc_git_token"
)

type helpSharedSourceSettings struct {
	GitURL         string `json:"git_url"`
	GitBranch      string `json:"git_branch"`
	DocGitURL      string `json:"doc_git_url"`
	DocGitBranch   string `json:"doc_git_branch"`
	GitTokenSet    bool   `json:"git_token_set"`
	DocGitTokenSet bool   `json:"doc_git_token_set"`
}

// GetHelpSharedSourceHandler GET /api/admin/help-source
func GetHelpSharedSourceHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
			return
		}
		settings := loadHelpSharedSource(r.Context(), system)
		writeJSON(w, http.StatusOK, map[string]any{
			"git_url":           settings.GitURL,
			"git_branch":        settings.GitBranch,
			"doc_git_url":       settings.DocGitURL,
			"doc_git_branch":    settings.DocGitBranch,
			"git_token_set":     settings.GitTokenSet,
			"doc_git_token_set": settings.DocGitTokenSet,
			"servers":           helpSharedServerStates(r.Context(), system, tenants),
		})
	}
}

// PutHelpSharedSourceHandler PUT /api/admin/help-source
// Saving the repositories arms the one schedule on each distinct MaClawSrv.
// It does not wait for the clone. Sync now is the separate POST.
func PutHelpSharedSourceHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use PUT")
			return
		}
		var in struct {
			GitURL       string  `json:"git_url"`
			GitBranch    string  `json:"git_branch"`
			DocGitURL    string  `json:"doc_git_url"`
			DocGitBranch string  `json:"doc_git_branch"`
			GitToken     *string `json:"git_token"`
			DocGitToken  *string `json:"doc_git_token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		settings := helpSharedSourceSettings{
			GitURL:       strings.TrimSpace(in.GitURL),
			GitBranch:    strings.TrimSpace(in.GitBranch),
			DocGitURL:    strings.TrimSpace(in.DocGitURL),
			DocGitBranch: strings.TrimSpace(in.DocGitBranch),
		}
		if settings.GitURL == "" {
			settings.GitURL = onlineHelpDefaultGitURL
		}
		if settings.GitBranch == "" {
			settings.GitBranch = onlineHelpDefaultGitBranch
		}
		if settings.DocGitURL == "" {
			settings.DocGitURL = onlineHelpDefaultDocGitURL
		}
		if settings.DocGitBranch == "" {
			settings.DocGitBranch = onlineHelpDefaultDocGitBranch
		}
		if err := validateOnlineHelpGitRemote(settings.GitURL, settings.GitBranch); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_GIT_REMOTE", err.Error())
			return
		}
		if err := validateOnlineHelpGitRemote(settings.DocGitURL, settings.DocGitBranch); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_GIT_REMOTE", err.Error())
			return
		}
		if in.GitToken != nil {
			if err := system.Set(r.Context(), helpSharedGitTokenKey, strings.TrimSpace(*in.GitToken)); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
				return
			}
		}
		if in.DocGitToken != nil {
			if err := system.Set(r.Context(), helpSharedDocGitTokenKey, strings.TrimSpace(*in.DocGitToken)); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
				return
			}
		}
		settings.GitTokenSet = loadHelpSharedToken(r.Context(), system, helpSharedGitTokenKey) != ""
		settings.DocGitTokenSet = loadHelpSharedToken(r.Context(), system, helpSharedDocGitTokenKey) != ""
		if err := saveHelpSharedSource(r.Context(), system, settings); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
			return
		}
		// A field the form left out does not clear the token. The stored token
		// is written only when that MaClawSrv reports it is missing.
		pushed := pushHelpSharedSource(r.Context(), system, tenants, settings, false, in.GitToken != nil, in.DocGitToken != nil)
		writeJSON(w, http.StatusOK, map[string]any{
			"git_url":           settings.GitURL,
			"git_branch":        settings.GitBranch,
			"doc_git_url":       settings.DocGitURL,
			"doc_git_branch":    settings.DocGitBranch,
			"git_token_set":     settings.GitTokenSet,
			"doc_git_token_set": settings.DocGitTokenSet,
			"servers":           pushed,
		})
	}
}

// PostHelpSharedSourceSyncHandler POST /api/admin/help-source/sync
func PostHelpSharedSourceSyncHandler(system store.SystemSettingsRepository, tenants store.TenantRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		settings := loadHelpSharedSource(r.Context(), system)
		// An immediate sync before the first save still publishes the
		// deployment defaults, and the page has to show those same remotes
		// afterwards. Filling them only in memory left the form blank while
		// MaClawSrv cloned the defaults.
		filled := false
		if strings.TrimSpace(settings.GitURL) == "" {
			settings.GitURL = onlineHelpDefaultGitURL
			filled = true
		}
		if strings.TrimSpace(settings.GitBranch) == "" {
			settings.GitBranch = onlineHelpDefaultGitBranch
			filled = true
		}
		if strings.TrimSpace(settings.DocGitURL) == "" {
			settings.DocGitURL = onlineHelpDefaultDocGitURL
			filled = true
		}
		if strings.TrimSpace(settings.DocGitBranch) == "" {
			settings.DocGitBranch = onlineHelpDefaultDocGitBranch
			filled = true
		}
		if filled {
			if err := saveHelpSharedSource(r.Context(), system, settings); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "settings store is unavailable")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"git_url":        settings.GitURL,
			"git_branch":     settings.GitBranch,
			"doc_git_url":    settings.DocGitURL,
			"doc_git_branch": settings.DocGitBranch,
			"servers":        pushHelpSharedSource(r.Context(), system, tenants, settings, true, false, false),
		})
	}
}

func loadHelpSharedSource(ctx context.Context, system store.SystemSettingsRepository) helpSharedSourceSettings {
	var settings helpSharedSourceSettings
	if system == nil {
		return settings
	}
	raw, err := system.Get(ctx, helpSharedSourceKey)
	if err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &settings)
	}
	settings.GitTokenSet = loadHelpSharedToken(ctx, system, helpSharedGitTokenKey) != ""
	settings.DocGitTokenSet = loadHelpSharedToken(ctx, system, helpSharedDocGitTokenKey) != ""
	return settings
}

func saveHelpSharedSource(ctx context.Context, system store.SystemSettingsRepository, settings helpSharedSourceSettings) error {
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return system.Set(ctx, helpSharedSourceKey, string(raw))
}

func loadHelpSharedToken(ctx context.Context, system store.SystemSettingsRepository, key string) string {
	if system == nil {
		return ""
	}
	raw, err := system.Get(ctx, key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}

type helpSharedServerState struct {
	BaseURL             string `json:"base_url"`
	OK                  bool   `json:"ok"`
	Armed               bool   `json:"armed"`
	MirrorReady         bool   `json:"mirror_ready"`
	SyncPending         bool   `json:"sync_pending"`
	LastSuccessRevision string `json:"last_success_revision"`
	LastError           string `json:"last_error"`
	DocMirrorReady      bool   `json:"doc_mirror_ready"`
	DocLastRevision     string `json:"doc_last_success_revision"`
	DocLastError        string `json:"doc_last_error"`
}

func helpSharedServerStates(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository) []helpSharedServerState {
	svc := onlineHelpBotService(system)
	out := make([]helpSharedServerState, 0)
	for _, target := range distinctHelpServers(ctx, svc, tenants) {
		state, err := svc.GetHelpSync(ctx, target.tenantID)
		row := helpSharedServerState{BaseURL: target.baseURL}
		if err != nil {
			row.LastError = botmgmt.SrvRejectionMessage(err)
		} else {
			row.OK = state.OK
			row.MirrorReady = state.MirrorReady
			row.SyncPending = state.SyncPending
			row.LastSuccessRevision = state.LastSuccessRevision
			row.LastError = state.LastError
			row.DocMirrorReady = state.DocMirrorReady
			row.DocLastRevision = state.DocLastSuccessRevision
			row.DocLastError = state.DocLastError
			row.Armed = state.OK || state.MirrorReady || state.SyncPending || state.LastError != ""
		}
		out = append(out, row)
	}
	return out
}

func pushHelpSharedSource(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository, settings helpSharedSourceSettings, fetch, writeToken, writeDocToken bool) []helpSharedServerState {
	svc := onlineHelpBotService(system)
	gitToken := loadHelpSharedToken(ctx, system, helpSharedGitTokenKey)
	docToken := loadHelpSharedToken(ctx, system, helpSharedDocGitTokenKey)
	out := make([]helpSharedServerState, 0)
	for _, target := range distinctHelpServers(ctx, svc, tenants) {
		row := helpSharedServerState{BaseURL: target.baseURL}
		in := botmgmt.HelpScheduleInput{
			GitURL:       settings.GitURL,
			GitBranch:    settings.GitBranch,
			DocGitURL:    settings.DocGitURL,
			DocGitBranch: settings.DocGitBranch,
			GitToken:     gitToken,
			DocGitToken:  docToken,
			SkipSync:     true,
		}
		// WriteToken sends the value even when it is empty, which deletes the
		// file on MaClawSrv. A stored token without that flag is sent only
		// when that server does not have one yet.
		if writeToken {
			in.WriteToken = true
		}
		if writeDocToken {
			in.WriteDocToken = true
		}
		state, err := svc.PutHelpSchedule(ctx, target.tenantID, in)
		if err == nil && fetch {
			state, err = svc.SyncHelpMirror(ctx, target.tenantID)
		}
		if err != nil {
			row.LastError = botmgmt.SrvRejectionMessage(err)
		} else {
			row.OK = state.OK
			row.Armed = true
			row.MirrorReady = state.MirrorReady
			row.SyncPending = state.SyncPending
			row.LastSuccessRevision = state.LastSuccessRevision
			row.LastError = state.LastError
			row.DocMirrorReady = state.DocMirrorReady
			row.DocLastRevision = state.DocLastSuccessRevision
			row.DocLastError = state.DocLastError
		}
		out = append(out, row)
	}
	return out
}

type helpServerTarget struct {
	tenantID string
	baseURL  string
}

func distinctHelpServers(ctx context.Context, svc *botmgmt.Service, tenants store.TenantRepository) []helpServerTarget {
	if svc == nil || tenants == nil {
		return nil
	}
	listed, err := tenants.List(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]helpServerTarget, 0)
	for _, tenant := range listed {
		if tenant == nil || strings.TrimSpace(tenant.ID) == "" {
			continue
		}
		view, err := svc.View(ctx, tenant.ID)
		if err != nil || strings.TrimSpace(view.BaseURL) == "" || !view.AdminSecretSet {
			continue
		}
		base := strings.TrimRight(strings.TrimSpace(view.BaseURL), "/")
		if _, ok := seen[base]; ok {
			continue
		}
		seen[base] = struct{}{}
		out = append(out, helpServerTarget{tenantID: tenant.ID, baseURL: base})
	}
	return out
}

// AttachOnlineHelpEmployee creates this tenant's MaClaw Help user and
// instance when a MaClawSrv connection exists. It does not clone. A missing
// connection or a server that is down is not an error: opening the account
// and saving the address must still succeed.
func firstOnlineHelpIssuer(issuers []onlineHelpLLMIssuer) onlineHelpLLMIssuer {
	for _, issuer := range issuers {
		if issuer != nil {
			return issuer
		}
	}
	return nil
}

func AttachOnlineHelpEmployee(ctx context.Context, system store.SystemSettingsRepository, tenantID string, issuers ...onlineHelpLLMIssuer) {
	tenantID = strings.TrimSpace(tenantID)
	if system == nil || tenantID == "" {
		return
	}
	issuer := firstOnlineHelpIssuer(issuers)
	svc := onlineHelpBotService(system)
	scoped := scopedSystemSettingsForTenant(tenantID, system)
	settings := loadOnlineHelpSettings(ctx, scoped)
	global, hasGlobal := loadOnlineHelpGlobalSettings(ctx, system)
	if hasGlobal {
		// The feature switch follows the global page. Identity (name,
		// description, avatar) and the service group stay the tenant's own.
		settings.Enabled = global.Enabled
		settings.touch(onlineHelpTouchEnabled)
	}
	hasIdentity := strings.TrimSpace(settings.HelpUserID) != "" && strings.TrimSpace(settings.HelpInstanceID) != ""
	if hasIdentity && (settings.Enabled || hasGlobal) {
		// A tenant whose employee already exists needs no probe; persist any
		// identity fields copied from the global settings. Only repair a
		// missing LLM binding when global help is on.
		if hasGlobal && settings.dirty != 0 {
			_ = saveOnlineHelpSettings(ctx, scoped, &settings)
		}
		if hasGlobal && global.Enabled && issuer != nil {
			cred := loadOnlineHelpCredential(ctx, scoped)
			llm := loadOnlineHelpLLMCredential(ctx, scoped)
			if llm.KeyID == "" || !sameOnlineHelpLLMGroup(llm.ServiceGroupID, settings.ServiceGroupID) {
				user := botmgmt.HelpUserResult{UserID: settings.HelpUserID, APIKey: cred.APIKey, APISecret: cred.APISecret}
				if err := bindOnlineHelpLLM(ctx, svc, scoped, tenantID, user, settings.ServiceGroupID, issuer); err != nil {
					log.Printf("[online-help] attach llm bind failed hub_tenant_id=%s group=%s", tenantID, settings.ServiceGroupID)
				}
			}
		}
		return
	}
	if err := svc.GateOnlineHelp(ctx, tenantID); err != nil {
		return
	}
	cred := loadOnlineHelpCredential(ctx, scoped)
	user, err := svc.EnsureHelpUser(ctx, tenantID, settings.HelpUserID, cred)
	if err != nil {
		log.Printf("[online-help] attach user failed hub_tenant_id=%s", tenantID)
		return
	}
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
	instance, err := svc.EnsureHelpInstance(ctx, tenantID, user, settings.HelpInstanceID, settings.ServiceGroupID)
	if err != nil {
		log.Printf("[online-help] attach instance failed hub_tenant_id=%s", tenantID)
		return
	}
	settings.HelpInstanceID = instance.ID
	settings.touch(onlineHelpTouchHelpInstance)
	if !hasGlobal {
		settings.Enabled = true
		settings.touch(onlineHelpTouchEnabled)
	}
	if hasGlobal && global.Enabled && issuer != nil {
		if err := bindOnlineHelpLLM(ctx, svc, scoped, tenantID, user, settings.ServiceGroupID, issuer); err != nil {
			log.Printf("[online-help] attach llm bind failed hub_tenant_id=%s group=%s", tenantID, settings.ServiceGroupID)
			if strings.TrimSpace(settings.LastError) == "" {
				settings.LastError = onlineHelpLLMApplyError
				settings.touch(onlineHelpTouchLastError)
			}
		}
	}
	if err := saveOnlineHelpSettings(ctx, scoped, &settings); err != nil {
		log.Printf("[online-help] attach save failed hub_tenant_id=%s", tenantID)
		return
	}
	if _, err := relockOnlineHelpEmployee(ctx, scoped, settings); err != nil {
		log.Printf("[online-help] attach registry failed hub_tenant_id=%s", tenantID)
	}
}

// ReconcileOnlineHelpEmployees attaches MaClaw Help for every tenant that
// already has a MaClawSrv connection and does not yet have the employee.
func ReconcileOnlineHelpEmployees(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository, issuers ...onlineHelpLLMIssuer) {
	if system == nil || tenants == nil {
		return
	}
	listed, err := tenants.List(ctx)
	if err != nil {
		log.Printf("[online-help] reconcile list failed: %v", err)
		return
	}
	for _, tenant := range listed {
		if tenant == nil {
			continue
		}
		AttachOnlineHelpEmployee(ctx, system, tenant.ID, issuers...)
	}
}

// StartOnlineHelpReconcileLoop retries attach for tenants that gained a
// connection before the employee existed. It does not clone.
func StartOnlineHelpReconcileLoop(system store.SystemSettingsRepository, tenants store.TenantRepository, issuers ...onlineHelpLLMIssuer) {
	if system == nil || tenants == nil {
		return
	}
	issuer := firstOnlineHelpIssuer(issuers)
	go func() {
		ReconcileOnlineHelpEmployees(context.Background(), system, tenants, issuer)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			ReconcileOnlineHelpEmployees(context.Background(), system, tenants, issuer)
		}
	}()
}

// onlineHelpStartupSyncDelay keeps the startup mirror sync off the critical
// boot path: MaClawSrv connections are durable records, but the settings
// store and HTTP clients settle for a moment after the process starts.
var onlineHelpStartupSyncDelay = 15 * time.Second

// StartOnlineHelpStartupSync refreshes the shared source and documentation
// mirrors once in the background after Hub starts, so every tenant's help
// employee answers from a current tree without waiting for an operator to
// press Sync now. The fetch runs on MaClawSrv; a still-running fetch is
// reported as sync_pending and the admin view settles it from the server
// rows, exactly like a manual sync. Skipped when the feature switch is off
// or no tenant has a recorded MaClawSrv connection.
func StartOnlineHelpStartupSync(system store.SystemSettingsRepository, tenants store.TenantRepository) {
	if system == nil || tenants == nil {
		return
	}
	// Read the test knob before the goroutine: tests restore the previous
	// value via t.Cleanup, and a read inside the goroutine would race that
	// write when a leftover goroutine starts after the cleanup.
	delay := onlineHelpStartupSyncDelay
	go func() {
		time.Sleep(delay)
		ctx := context.Background()
		baseSystem := globalSystemSettings(system)
		// The first-run fallback counts a tenant-enabled deployment as on, so
		// a pre-global-switch install keeps getting fresh mirrors too.
		if !effectiveOnlineHelpGlobalSettings(ctx, baseSystem, tenants).Enabled {
			return
		}
		if len(distinctHelpServers(ctx, onlineHelpBotService(baseSystem), tenants)) == 0 {
			return
		}
		ok, lastError, _, err := syncOnlineHelpSharedMirrors(ctx, system, tenants)
		switch {
		case err != nil:
			log.Printf("[online-help] startup mirror sync aborted: %v", err)
		case !ok:
			log.Printf("[online-help] startup mirror sync requested with server errors: %s", lastError)
		default:
			log.Printf("[online-help] startup mirror sync requested")
		}
	}()
}
