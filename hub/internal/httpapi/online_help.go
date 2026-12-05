package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	onlineHelpSettingsKey         = "online_help"
	onlineHelpGitTokenKey         = "online_help_git_token"
	onlineHelpDocGitTokenKey      = "online_help_doc_git_token"
	onlineHelpCredentialKey       = "online_help_help_credential"
	onlineHelpDefaultGitURL       = "https://github.com/RapidAI/MaClaw.git"
	onlineHelpDefaultGitBranch    = "main"
	onlineHelpDefaultDocGitURL    = "https://github.com/rapidai/maclaw-doc"
	onlineHelpDefaultDocGitBranch = "main"
	onlineHelpDisabledMessage     = "联机帮助已关闭"
	onlineHelpEmployeeID          = botmgmt.OnlineHelpEmployeeID
)

// onlineHelpSyncWait is how long enable waits for a fetch that MaClawSrv
// already started. Tests set it to zero so a pending flag returns at once.
var onlineHelpSyncWait = 30 * time.Second

// onlineHelpSettings is the tenant record. The git token and the help-user
// credential live in their own keys and are never copied into this JSON.
type onlineHelpSettings struct {
	Enabled             bool   `json:"enabled"`
	Description         string `json:"description"`
	AvatarDataURL       string `json:"avatar_data_url"`
	GitURL              string `json:"git_url"`
	GitBranch           string `json:"git_branch"`
	GitTokenSet         bool   `json:"git_token_set"`
	DocGitURL           string `json:"doc_git_url"`
	DocGitBranch        string `json:"doc_git_branch"`
	DocGitTokenSet      bool   `json:"doc_git_token_set"`
	LastSyncAt          string `json:"last_sync_at"`
	LastSuccessRevision string `json:"last_success_revision"`
	LastError           string `json:"last_error"`
	MirrorReady         bool   `json:"mirror_ready"`
	HelpUserID          string `json:"help_user_id"`
	HelpInstanceID      string `json:"help_instance_id"`
	HelpBaseURL         string `json:"help_base_url"`
	ServiceGroupID      string `json:"service_group_id,omitempty"`
	// KnowledgeDetached is set when the help user that owned the library is
	// gone, or the MaClawSrv address changed and a new user was created.
	// The old rows do not move. The admin page says to upload them again.
	KnowledgeDetached bool `json:"knowledge_detached,omitempty"`
	// dirty names the fields this value intends to write. A save re-reads the
	// stored record and copies only those fields, so a sync that started
	// earlier cannot put an old description back, and a description save
	// cannot clear a sync result or the detached-knowledge flag.
	dirty onlineHelpDirty
}

type onlineHelpDirty uint32

const (
	onlineHelpTouchEnabled onlineHelpDirty = 1 << iota
	onlineHelpTouchDescription
	onlineHelpTouchAvatar
	onlineHelpTouchGitURL
	onlineHelpTouchGitBranch
	onlineHelpTouchGitTokenSet
	onlineHelpTouchDocGitURL
	onlineHelpTouchDocGitBranch
	onlineHelpTouchDocGitTokenSet
	onlineHelpTouchLastSyncAt
	onlineHelpTouchLastRevision
	onlineHelpTouchLastError
	onlineHelpTouchMirrorReady
	onlineHelpTouchHelpUser
	onlineHelpTouchHelpInstance
	onlineHelpTouchHelpBase
	onlineHelpTouchServiceGroup
	onlineHelpTouchKnowledge
)

func (s *onlineHelpSettings) touch(bits onlineHelpDirty) {
	if s == nil || bits == 0 {
		return
	}
	s.dirty |= bits
}

func (dst *onlineHelpSettings) applyTouched(src *onlineHelpSettings) {
	if dst == nil || src == nil || src.dirty == 0 {
		return
	}
	if src.dirty&onlineHelpTouchEnabled != 0 {
		dst.Enabled = src.Enabled
	}
	if src.dirty&onlineHelpTouchDescription != 0 {
		dst.Description = src.Description
	}
	if src.dirty&onlineHelpTouchAvatar != 0 {
		dst.AvatarDataURL = src.AvatarDataURL
	}
	if src.dirty&onlineHelpTouchGitURL != 0 {
		dst.GitURL = src.GitURL
	}
	if src.dirty&onlineHelpTouchGitBranch != 0 {
		dst.GitBranch = src.GitBranch
	}
	if src.dirty&onlineHelpTouchGitTokenSet != 0 {
		dst.GitTokenSet = src.GitTokenSet
	}
	if src.dirty&onlineHelpTouchDocGitURL != 0 {
		dst.DocGitURL = src.DocGitURL
	}
	if src.dirty&onlineHelpTouchDocGitBranch != 0 {
		dst.DocGitBranch = src.DocGitBranch
	}
	if src.dirty&onlineHelpTouchDocGitTokenSet != 0 {
		dst.DocGitTokenSet = src.DocGitTokenSet
	}
	if src.dirty&onlineHelpTouchLastSyncAt != 0 {
		dst.LastSyncAt = src.LastSyncAt
	}
	if src.dirty&onlineHelpTouchLastRevision != 0 {
		dst.LastSuccessRevision = src.LastSuccessRevision
	}
	if src.dirty&onlineHelpTouchLastError != 0 {
		dst.LastError = src.LastError
	}
	if src.dirty&onlineHelpTouchMirrorReady != 0 {
		dst.MirrorReady = src.MirrorReady
	}
	if src.dirty&onlineHelpTouchHelpUser != 0 {
		dst.HelpUserID = src.HelpUserID
	}
	if src.dirty&onlineHelpTouchHelpInstance != 0 {
		dst.HelpInstanceID = src.HelpInstanceID
	}
	if src.dirty&onlineHelpTouchHelpBase != 0 {
		dst.HelpBaseURL = src.HelpBaseURL
	}
	if src.dirty&onlineHelpTouchServiceGroup != 0 {
		dst.ServiceGroupID = src.ServiceGroupID
	}
	if src.dirty&onlineHelpTouchKnowledge != 0 {
		dst.KnowledgeDetached = src.KnowledgeDetached
	}
}

type onlineHelpStoredCredential struct {
	APIKey    string `json:"api_key"`
	APISecret string `json:"api_secret"`
}

type onlineHelpPutRequest struct {
	Description    string  `json:"description"`
	AvatarDataURL  string  `json:"avatar_data_url"`
	GitURL         string  `json:"git_url"`
	GitBranch      string  `json:"git_branch"`
	GitToken       *string `json:"git_token"`
	DocGitURL      string  `json:"doc_git_url"`
	DocGitBranch   string  `json:"doc_git_branch"`
	DocGitToken    *string `json:"doc_git_token"`
	ServiceGroupID *string `json:"service_group_id"`
}

func isOnlineHelpEmployeeID(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), onlineHelpEmployeeID)
}

func onlineHelpEnabled(ctx context.Context, system store.SystemSettingsRepository) bool {
	return loadOnlineHelpSettings(ctx, system).Enabled
}

func loadOnlineHelpSettings(ctx context.Context, system store.SystemSettingsRepository) onlineHelpSettings {
	if system == nil {
		return onlineHelpSettings{}
	}
	raw, err := system.Get(ctx, onlineHelpSettingsKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return onlineHelpSettings{}
	}
	var settings onlineHelpSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return onlineHelpSettings{}
	}
	return settings
}

func saveOnlineHelpSettings(ctx context.Context, system store.SystemSettingsRepository, settings *onlineHelpSettings) error {
	if settings == nil || system == nil {
		return botmgmt.ErrSettingsUnavailable
	}
	if settings.dirty != 0 {
		fresh := loadOnlineHelpSettings(ctx, system)
		fresh.applyTouched(settings)
		*settings = fresh
	} else {
		// A caller that did not name its fields still must not revive a
		// detached flag that a knowledge upload has already cleared.
		fresh := loadOnlineHelpSettings(ctx, system)
		settings.KnowledgeDetached = fresh.KnowledgeDetached
	}
	settings.dirty = 0
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return system.Set(ctx, onlineHelpSettingsKey, string(raw))
}

func loadOnlineHelpCredential(ctx context.Context, system store.SystemSettingsRepository) botmgmt.HelpCredential {
	if system == nil {
		return botmgmt.HelpCredential{}
	}
	raw, err := system.Get(ctx, onlineHelpCredentialKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return botmgmt.HelpCredential{}
	}
	var stored onlineHelpStoredCredential
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return botmgmt.HelpCredential{}
	}
	return botmgmt.HelpCredential{APIKey: strings.TrimSpace(stored.APIKey), APISecret: strings.TrimSpace(stored.APISecret)}
}

func saveOnlineHelpCredential(ctx context.Context, system store.SystemSettingsRepository, cred botmgmt.HelpCredential) error {
	if system == nil {
		return botmgmt.ErrSettingsUnavailable
	}
	raw, err := json.Marshal(onlineHelpStoredCredential{APIKey: cred.APIKey, APISecret: cred.APISecret})
	if err != nil {
		return err
	}
	return system.Set(ctx, onlineHelpCredentialKey, string(raw))
}

func loadOnlineHelpGitToken(ctx context.Context, system store.SystemSettingsRepository) string {
	if system == nil {
		return ""
	}
	raw, err := system.Get(ctx, onlineHelpGitTokenKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}

func loadOnlineHelpDocGitToken(ctx context.Context, system store.SystemSettingsRepository) string {
	if system == nil {
		return ""
	}
	raw, err := system.Get(ctx, onlineHelpDocGitTokenKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}

func onlineHelpBotService(system store.SystemSettingsRepository) *botmgmt.Service {
	return botmgmt.NewService(globalSystemSettings(system))
}

func scrubOnlineHelpText(text string, secrets ...string) string {
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}

func validateOnlineHelpGitRemote(rawURL, branch string) error {
	rawURL = strings.TrimSpace(rawURL)
	branch = strings.TrimSpace(branch)
	if rawURL == "" || branch == "" {
		return errors.New("git url and branch are required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return errors.New("git url must be http or https without userinfo")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("git url must be http or https without userinfo")
	}
	return nil
}

func validateOnlineHelpAvatar(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if len(value) > veAvatarDataURLMaxSize {
		return errors.New("avatar image is too large")
	}
	valid, tooLarge := validateVEAvatarDataURL(value)
	if tooLarge {
		return errors.New("avatar image is too large")
	}
	if !valid {
		return errors.New("avatar image must be a png, jpeg, or webp data URL")
	}
	return nil
}

func writeOnlineHelpGateError(w http.ResponseWriter, err error) bool {
	var gate *botmgmt.OnlineHelpGateError
	if errors.As(err, &gate) {
		writeError(w, http.StatusConflict, "MACLAWSRV_NOT_CONFIGURED", gate.Error())
		return true
	}
	if errors.Is(err, botmgmt.ErrSettingsUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
		return true
	}
	return false
}

func writeOnlineHelpLocked(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "ONLINE_HELP_LOCKED", "MaClaw Help is managed from online help")
}

// refuseOnlineHelpChat answers a MaClaw Help turn. Disabled wins over the
// tool-profile check. A missing ready route is not ready, so chat stays 503
// until the read-only whitelist is registered.
func refuseOnlineHelpChat(w http.ResponseWriter, r *http.Request, scoped, base store.SystemSettingsRepository, tenantID string) bool {
	if !onlineHelpEnabled(r.Context(), scoped) {
		writeError(w, http.StatusConflict, "online_help_disabled", onlineHelpDisabledMessage)
		return true
	}
	ready, _ := onlineHelpBotService(base).OnlineHelpToolsReady(r.Context(), tenantID)
	if !ready {
		writeError(w, http.StatusServiceUnavailable, "help_tools_not_ready", "help tools are not ready")
		return true
	}
	return false
}

func onlineHelpSpeakID(entry digitalEmployeeEntry) string {
	id := strings.TrimSpace(entry.MachineID)
	if isOnlineHelpEmployeeID(entry.ID) && id == "" {
		return onlineHelpEmployeeID
	}
	return id
}

func omitOnlineHelp(employees []digitalEmployeeEntry) []digitalEmployeeEntry {
	if len(employees) == 0 {
		return employees
	}
	out := make([]digitalEmployeeEntry, 0, len(employees))
	for _, entry := range employees {
		if isOnlineHelpEmployeeID(entry.ID) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func pinOnlineHelpFirst(employees []digitalEmployeeEntry) []digitalEmployeeEntry {
	idx := -1
	for i := range employees {
		if isOnlineHelpEmployeeID(employees[i].ID) {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return employees
	}
	help := employees[idx]
	copy(employees[1:idx+1], employees[:idx])
	employees[0] = help
	return employees
}

func countVEActiveForQuota(employees []digitalEmployeeEntry) int {
	count := 0
	for _, entry := range employees {
		if entry.Status == veStatusActive && !isOnlineHelpEmployeeID(entry.ID) {
			count++
		}
	}
	return count
}

type veTenantEventFanout interface {
	FanoutControlEvent(tenantID string, msg any) error
}

func emitOnlineHelpListUpdate(sender veMachineEventSender, tenantID string, entry digitalEmployeeEntry) {
	fanout, ok := sender.(veTenantEventFanout)
	if !ok || fanout == nil {
		return
	}
	_ = fanout.FanoutControlEvent(tenantID, map[string]any{
		"type": "ve:list_update",
		"ts":   time.Now().Unix(),
		"payload": map[string]any{
			"employee": publicDigitalEmployeeEntry(entry),
			"action":   "list",
		},
	})
}

func onlineHelpEffectiveGit(settings onlineHelpSettings) (string, string) {
	gitURL := strings.TrimSpace(settings.GitURL)
	if gitURL == "" {
		gitURL = onlineHelpDefaultGitURL
	}
	branch := strings.TrimSpace(settings.GitBranch)
	if branch == "" {
		branch = onlineHelpDefaultGitBranch
	}
	return gitURL, branch
}

// onlineHelpEffectiveDocGit is the documentation mirror remote. Unlike the
// source remote it may be left empty on MaClawSrv to use the deployment
// default; the Hub still paints a concrete default so the form is editable.
func onlineHelpEffectiveDocGit(settings onlineHelpSettings) (string, string) {
	gitURL := strings.TrimSpace(settings.DocGitURL)
	if gitURL == "" {
		gitURL = onlineHelpDefaultDocGitURL
	}
	branch := strings.TrimSpace(settings.DocGitBranch)
	if branch == "" {
		branch = onlineHelpDefaultDocGitBranch
	}
	return gitURL, branch
}

func onlineHelpToolsReady(ctx context.Context, system store.SystemSettingsRepository, tenantID string, maclawsrvReady bool) bool {
	if !maclawsrvReady || system == nil {
		return false
	}
	ready, _ := onlineHelpBotService(system).OnlineHelpToolsReady(ctx, tenantID)
	return ready
}

func validateOnlineHelpServiceGroup(ctx context.Context, system store.SystemSettingsRepository, groupID string) error {
	groupID = botmgmt.NormalizeOnlineHelpServiceGroup(groupID)
	if llmservice.IsSystemFreeServiceGroup(groupID) {
		return nil
	}
	reg, err := llmservice.LoadRegistry(ctx, system)
	if err != nil {
		return err
	}
	if reg == nil || reg.FindModelServiceGroup(groupID) == nil {
		return errors.New("unknown service group")
	}
	return nil
}

func onlineHelpView(ctx context.Context, system store.SystemSettingsRepository, settings onlineHelpSettings, ready bool, message string, toolsReady bool) map[string]any {
	settings.GitTokenSet = loadOnlineHelpGitToken(ctx, system) != ""
	settings.DocGitTokenSet = loadOnlineHelpDocGitToken(ctx, system) != ""
	gitURL, branch := onlineHelpEffectiveGit(settings)
	docGitURL, docGitBranch := onlineHelpEffectiveDocGit(settings)
	return map[string]any{
		"enabled":               settings.Enabled,
		"description":           settings.Description,
		"avatar_data_url":       settings.AvatarDataURL,
		"git_url":               gitURL,
		"git_branch":            branch,
		"git_token_set":         settings.GitTokenSet,
		"doc_git_url":           docGitURL,
		"doc_git_branch":        docGitBranch,
		"doc_git_token_set":     settings.DocGitTokenSet,
		"last_sync_at":          settings.LastSyncAt,
		"last_success_revision": settings.LastSuccessRevision,
		"last_error":            settings.LastError,
		"mirror_ready":          settings.MirrorReady,
		"sync_pending":          false,
		"help_user_id":          settings.HelpUserID,
		"help_instance_id":      settings.HelpInstanceID,
		"help_base_url":         settings.HelpBaseURL,
		"service_group_id":      botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID),
		"knowledge_detached":    settings.KnowledgeDetached,
		"maclawsrv_ready":       ready,
		"tools_ready":           toolsReady,
		"message":               message,
	}
}

func logOnlineHelpAction(tenantID, srvTenantID, action, class, revision string, elapsed time.Duration) {
	revision = strings.TrimSpace(revision)
	if len(revision) > 12 {
		revision = revision[:12]
	}
	log.Printf("[online-help] action=%s hub_tenant_id=%s srv_tenant_id=%s employee_id=%s class=%s revision=%s elapsed_ms=%d",
		action, strings.TrimSpace(tenantID), strings.TrimSpace(srvTenantID), onlineHelpEmployeeID, class, revision, elapsed.Milliseconds())
}

func onlineHelpSyncClass(lastError string) string {
	text := strings.ToLower(lastError)
	switch {
	case strings.Contains(text, "git not found"):
		return "no_git"
	case strings.Contains(text, "disk") || strings.Contains(text, "2gb"):
		return "disk"
	case strings.Contains(text, "connection") || strings.Contains(text, "unreachable") || strings.Contains(text, "refused") || strings.Contains(text, "timeout"):
		return "srv_unreachable"
	case strings.Contains(text, "token") || strings.Contains(text, "auth") || strings.Contains(text, "401") || strings.Contains(text, "403"):
		return "auth"
	case strings.Contains(text, "reset"):
		return "reset_rollback"
	case strings.TrimSpace(text) == "":
		return "ok"
	default:
		return "network"
	}
}

func markHelpKnowledgeDetached(settings *onlineHelpSettings, previousUserID string, created bool) {
	if settings == nil {
		return
	}
	if created && strings.TrimSpace(previousUserID) != "" {
		settings.KnowledgeDetached = true
		settings.touch(onlineHelpTouchKnowledge)
	}
}

// retireHelpMirrorIfServerMoved drops the instance and the published flag
// when the help user had to be created on a different MaClawSrv than the one
// that published the mirror. The stored base URL is compared before the
// caller overwrites it. A user that still exists is the same server reached
// by another URL, so the instance and the mirror stay.
func retireHelpMirrorIfServerMoved(settings *onlineHelpSettings, previousBase string, user botmgmt.HelpUserResult) {
	if settings == nil || !user.Created {
		return
	}
	previousBase = strings.TrimRight(strings.TrimSpace(previousBase), "/")
	nextBase := strings.TrimRight(strings.TrimSpace(user.BaseURL), "/")
	if previousBase == "" || nextBase == "" || previousBase == nextBase {
		return
	}
	settings.HelpInstanceID = ""
	settings.MirrorReady = false
	settings.touch(onlineHelpTouchHelpInstance | onlineHelpTouchMirrorReady)
}

func clearHelpKnowledgeDetached(ctx context.Context, system store.SystemSettingsRepository) {
	settings := loadOnlineHelpSettings(ctx, system)
	if !settings.KnowledgeDetached {
		return
	}
	settings.KnowledgeDetached = false
	settings.touch(onlineHelpTouchKnowledge)
	_ = saveOnlineHelpSettings(ctx, system, &settings)
}

// GetOnlineHelpAdminHandler GET /api/admin/online-help
func GetOnlineHelpAdminHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
			return
		}
		scoped := veSystemSettingsForRequest(r, system)
		settings := loadOnlineHelpSettings(r.Context(), scoped)
		ready := false
		message := ""
		svc := onlineHelpBotService(system)
		err := svc.GateOnlineHelp(r.Context(), botTenantID(r))
		if err == nil {
			ready = true
		} else if !writeOnlineHelpGateErrorWouldHide(err) {
			if writeOnlineHelpGateError(w, err) {
				return
			}
			writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", botmgmt.SrvRejectionMessage(err))
			return
		} else {
			var gate *botmgmt.OnlineHelpGateError
			if errors.As(err, &gate) {
				message = gate.Error()
			}
		}
		view := onlineHelpView(r.Context(), scoped, settings, ready, message, onlineHelpToolsReady(r.Context(), system, botTenantID(r), ready))
		if ready && settings.Enabled && strings.TrimSpace(settings.HelpInstanceID) != "" {
			mergeOnlineHelpLiveState(r.Context(), svc, botTenantID(r), settings, view)
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// mergeOnlineHelpLiveState overlays MaClawSrv's live mirror status onto the
// stored view. A detached sync that finished (or started) after the last
// admin action would otherwise leave the page reporting a stale failure
// until the next sync or enable. Read-only: nothing is persisted here, the
// stored settings converge on the next admin action.
func mergeOnlineHelpLiveState(ctx context.Context, svc *botmgmt.Service, tenantID string, settings onlineHelpSettings, view map[string]any) {
	live, err := svc.GetHelpSync(ctx, tenantID)
	if err != nil {
		return
	}
	view["sync_pending"] = live.SyncPending
	mergeOnlineHelpDocState(live, view)
	if live.OK {
		view["mirror_ready"] = true
		// A background sync that finished after the last admin action also
		// carries the fresh stamp and revision; the stored row still has the
		// previous ones until the next admin action converges it.
		if syncedAt := strings.TrimSpace(live.LastSyncAt); syncedAt != "" {
			view["last_sync_at"] = syncedAt
		}
		if revision := strings.TrimSpace(live.LastSuccessRevision); revision != "" {
			view["last_success_revision"] = revision
		}
		if text, _ := view["last_error"].(string); text != onlineHelpLLMApplyError {
			// A finished sync clears a stored sync failure from the display.
			// The LLM-bind sentence is not a sync failure; it stays.
			view["last_error"] = ""
		}
		return
	}
	if !live.SyncPending && strings.TrimSpace(live.LastError) != "" {
		view["last_error"] = live.LastError
	}
}

// mergeOnlineHelpDocState overlays the documentation mirror. It publishes
// independently from the source tree, so its failure must not be reported as
// a source failure (and vice versa). A server that predates the docs mirror
// reports none of these fields; that is "no information", not "docs missing",
// so the keys stay absent and the admin page hides the line.
func mergeOnlineHelpDocState(live botmgmt.HelpSyncState, view map[string]any) {
	if !onlineHelpStateReportsDocs(live) {
		return
	}
	view["doc_mirror_ready"] = live.DocMirrorReady
	view["doc_kept_previous_tree"] = live.DocKeptPreviousTree
	if live.DocOK {
		view["doc_last_error"] = ""
		view["doc_kept_previous_tree"] = false
		if syncedAt := strings.TrimSpace(live.DocLastSyncAt); syncedAt != "" {
			view["doc_last_sync_at"] = syncedAt
		}
		if revision := strings.TrimSpace(live.DocLastSuccessRevision); revision != "" {
			view["doc_last_success_revision"] = revision
		}
		return
	}
	if !live.SyncPending && strings.TrimSpace(live.DocLastError) != "" {
		view["doc_last_error"] = live.DocLastError
	}
}

func onlineHelpStateReportsDocs(live botmgmt.HelpSyncState) bool {
	return live.DocOK || live.DocMirrorReady || live.DocKeptPreviousTree ||
		strings.TrimSpace(live.DocLastError) != "" ||
		strings.TrimSpace(live.DocLastSuccessRevision) != "" ||
		strings.TrimSpace(live.DocLastSyncAt) != ""
}

// writeOnlineHelpGateErrorWouldHide is true when GET should still return the
// settings and put the gate text in message. A dead settings store is not
// that case: the caller cannot read the record at all.
func writeOnlineHelpGateErrorWouldHide(err error) bool {
	var gate *botmgmt.OnlineHelpGateError
	return errors.As(err, &gate)
}

// PutOnlineHelpAdminHandler PUT /api/admin/online-help
func PutOnlineHelpAdminHandler(system store.SystemSettingsRepository, sender veMachineEventSender, issuer onlineHelpLLMIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use PUT")
			return
		}
		var in onlineHelpPutRequest
		// The avatar data URL is the payload heavyweight here; the same budget
		// as the VE settings body bounds a malicious or runaway client.
		r.Body = http.MaxBytesReader(w, r.Body, veSettingsBodyMaxBytes)
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		if err := validateOnlineHelpGitRemote(in.GitURL, in.GitBranch); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_GIT_REMOTE", err.Error())
			return
		}
		// The docs remote is optional; an empty URL keeps the deployment
		// default. A non-empty one has to be a valid http(s) remote.
		if docURL := strings.TrimSpace(in.DocGitURL); docURL != "" {
			docBranch := strings.TrimSpace(in.DocGitBranch)
			if docBranch == "" {
				docBranch = onlineHelpDefaultDocGitBranch
			}
			if err := validateOnlineHelpGitRemote(docURL, docBranch); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_DOC_GIT_REMOTE", err.Error())
				return
			}
		} else if docBranch := strings.TrimSpace(in.DocGitBranch); docBranch != "" {
			if err := validateOnlineHelpGitRemote(onlineHelpDefaultDocGitURL, docBranch); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_DOC_GIT_REMOTE", err.Error())
				return
			}
		}
		if err := validateOnlineHelpAvatar(in.AvatarDataURL); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_AVATAR", err.Error())
			return
		}
		scoped := veSystemSettingsForRequest(r, system)
		settings := loadOnlineHelpSettings(r.Context(), scoped)
		// The form always paints the effective remote. Compare that, not the
		// stored empty string, or every save would look like a remote change.
		prevURL, prevBranch := onlineHelpEffectiveGit(settings)
		prevDocURL, prevDocBranch := onlineHelpEffectiveDocGit(settings)
		tokenTouched := in.GitToken != nil
		docTokenTouched := in.DocGitToken != nil
		if in.ServiceGroupID != nil {
			nextGroup := botmgmt.NormalizeOnlineHelpServiceGroup(*in.ServiceGroupID)
			if err := validateOnlineHelpServiceGroup(r.Context(), scoped, nextGroup); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_SERVICE_GROUP", err.Error())
				return
			}
			prevGroup := botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID)
			groupChanged := prevGroup != nextGroup
			userID := strings.TrimSpace(settings.HelpUserID)
			instanceID := strings.TrimSpace(settings.HelpInstanceID)
			// A save retries the bind even when the group did not change, so a
			// failed enable can pick up the key without switching away and back.
			if userID != "" || (groupChanged && instanceID != "") {
				cred := loadOnlineHelpCredential(r.Context(), scoped)
				user := botmgmt.HelpUserResult{
					UserID:    settings.HelpUserID,
					APIKey:    cred.APIKey,
					APISecret: cred.APISecret,
				}
				svc := onlineHelpBotService(system)
				if groupChanged && instanceID != "" {
					patchErr := svc.PatchHelpInstanceServiceGroup(r.Context(), botTenantID(r), user, settings.HelpInstanceID, nextGroup)
					if patchErr != nil {
						writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", scrubOnlineHelpText(botmgmt.SrvRejectionMessage(patchErr), cred.APISecret, cred.APIKey))
						return
					}
				}
				if userID != "" {
					llmErr := bindOnlineHelpLLM(r.Context(), svc, scoped, botTenantID(r), user, nextGroup, issuer)
					if llmErr != nil && groupChanged {
						if instanceID != "" {
							_ = svc.PatchHelpInstanceServiceGroup(r.Context(), botTenantID(r), user, settings.HelpInstanceID, prevGroup)
						}
						writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", onlineHelpLLMApplyError)
						return
					}
					currentError := loadOnlineHelpSettings(r.Context(), scoped).LastError
					if llmErr != nil {
						log.Printf("[online-help] llm bind failed hub_tenant_id=%s group=%s", botTenantID(r), nextGroup)
						if strings.TrimSpace(currentError) == "" {
							settings.LastError = onlineHelpLLMApplyError
							settings.touch(onlineHelpTouchLastError)
						}
					} else if currentError == onlineHelpLLMApplyError {
						settings.LastError = ""
						settings.touch(onlineHelpTouchLastError)
					}
				}
			}
			settings.ServiceGroupID = nextGroup
			settings.touch(onlineHelpTouchServiceGroup)
		}
		settings.Description = strings.TrimSpace(in.Description)
		settings.AvatarDataURL = strings.TrimSpace(in.AvatarDataURL)
		settings.GitURL = strings.TrimSpace(in.GitURL)
		settings.GitBranch = strings.TrimSpace(in.GitBranch)
		// An empty docs value means "unchanged": a client that predates the
		// docs fields must not clear a configured documentation remote. The
		// admin form always sends the effective values, so an operator can
		// still move a mirror by typing the new value.
		if next := strings.TrimSpace(in.DocGitURL); next != "" {
			settings.DocGitURL = next
		}
		if next := strings.TrimSpace(in.DocGitBranch); next != "" {
			settings.DocGitBranch = next
		}
		settings.touch(onlineHelpTouchDescription | onlineHelpTouchAvatar | onlineHelpTouchGitURL | onlineHelpTouchGitBranch |
			onlineHelpTouchDocGitURL | onlineHelpTouchDocGitBranch)
		gitChanged := settings.GitURL != prevURL || settings.GitBranch != prevBranch || tokenTouched
		nextDocURL, nextDocBranch := onlineHelpEffectiveDocGit(settings)
		docGitChanged := nextDocURL != prevDocURL || nextDocBranch != prevDocBranch || docTokenTouched
		if in.GitToken != nil {
			token := strings.TrimSpace(*in.GitToken)
			if err := scoped.Set(r.Context(), onlineHelpGitTokenKey, token); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
				return
			}
		}
		if in.DocGitToken != nil {
			token := strings.TrimSpace(*in.DocGitToken)
			if err := scoped.Set(r.Context(), onlineHelpDocGitTokenKey, token); err != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
				return
			}
		}
		settings.GitTokenSet = loadOnlineHelpGitToken(r.Context(), scoped) != ""
		settings.DocGitTokenSet = loadOnlineHelpDocGitToken(r.Context(), scoped) != ""
		settings.touch(onlineHelpTouchGitTokenSet | onlineHelpTouchDocGitTokenSet)
		if err := saveOnlineHelpSettings(r.Context(), scoped, &settings); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			return
		}
		registry := loadVERegistry(r.Context(), scoped)
		if idx := registry.findByID(onlineHelpEmployeeID); idx >= 0 {
			entry, err := relockOnlineHelpEmployee(r.Context(), scoped, settings)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "SAVE_FAILED", err.Error())
				return
			}
			emitOnlineHelpListUpdate(sender, botTenantID(r), entry)
		}
		// A saved remote or token has to reach the armed schedule, or the
		// timer and the next explicit sync keep fetching the old repository.
		// This write does not fetch. A failed write stays on the page as
		// last_error and does not fail the save. A successful write leaves
		// an earlier sync error in place, because nothing was fetched.
		if (gitChanged || docGitChanged) && settings.Enabled && strings.TrimSpace(settings.HelpInstanceID) != "" {
			pushErr := pushOnlineHelpSchedule(r.Context(), onlineHelpBotService(system), scoped, botTenantID(r), &settings, tokenTouched, docTokenTouched)
			if pushErr != nil {
				token := loadOnlineHelpGitToken(r.Context(), scoped)
				docToken := loadOnlineHelpDocGitToken(r.Context(), scoped)
				cred := loadOnlineHelpCredential(r.Context(), scoped)
				settings.LastError = scrubOnlineHelpText(botmgmt.SrvRejectionMessage(pushErr), token, docToken, cred.APISecret, cred.APIKey)
				settings.touch(onlineHelpTouchLastError)
				if err := saveOnlineHelpSettings(r.Context(), scoped, &settings); err != nil {
					writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
					return
				}
			}
		}
		err := onlineHelpBotService(system).GateOnlineHelp(r.Context(), botTenantID(r))
		ready := err == nil
		message := ""
		if !ready {
			var gate *botmgmt.OnlineHelpGateError
			if errors.As(err, &gate) {
				message = gate.Error()
			} else if err != nil {
				message = botmgmt.SrvRejectionMessage(err)
			}
		}
		view := onlineHelpView(r.Context(), scoped, settings, ready, message, onlineHelpToolsReady(r.Context(), system, botTenantID(r), ready))
		writeJSON(w, http.StatusOK, view)
	}
}

// PostOnlineHelpEnableHandler POST /api/admin/online-help/enable
func PostOnlineHelpEnableHandler(system store.SystemSettingsRepository, sender veMachineEventSender, issuer onlineHelpLLMIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		if !decodeOptionalJSONObject(w, r) {
			return
		}
		tenantID := botTenantID(r)
		svc := onlineHelpBotService(system)
		if err := svc.GateOnlineHelp(r.Context(), tenantID); err != nil {
			if writeOnlineHelpGateError(w, err) {
				return
			}
			writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", botmgmt.SrvRejectionMessage(err))
			return
		}
		scoped := veSystemSettingsForRequest(r, system)
		settings := loadOnlineHelpSettings(r.Context(), scoped)
		previousUserID := strings.TrimSpace(settings.HelpUserID)
		previousBase := settings.HelpBaseURL
		cred := loadOnlineHelpCredential(r.Context(), scoped)
		// Keep the stored user when that id still exists. A different URL for
		// the same MaClawSrv must not mint a second help user. A server that
		// 404s the id creates one, and the mirror from the previous server
		// is dropped below.
		user, err := svc.EnsureHelpUser(r.Context(), tenantID, previousUserID, cred)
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
				if saveErr := saveOnlineHelpCredential(r.Context(), scoped, cred); saveErr != nil {
					writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
					return
				}
			}
			settings.Enabled = false
			settings.touch(onlineHelpTouchEnabled)
			if saveErr := saveOnlineHelpSettings(r.Context(), scoped, &settings); saveErr != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
				return
			}
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", scrubOnlineHelpText(botmgmt.SrvRejectionMessage(err), cred.APISecret, cred.APIKey))
			return
		}
		registry := loadVERegistry(r.Context(), scoped)
		reused := registry.findByID(onlineHelpEmployeeID) >= 0
		normalizedGroup := botmgmt.NormalizeOnlineHelpServiceGroup(settings.ServiceGroupID)
		if normalizedGroup != settings.ServiceGroupID {
			settings.ServiceGroupID = normalizedGroup
			settings.touch(onlineHelpTouchServiceGroup)
		}
		instance, err := svc.EnsureHelpInstance(r.Context(), tenantID, user, settings.HelpInstanceID, settings.ServiceGroupID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", scrubOnlineHelpText(botmgmt.SrvRejectionMessage(err), cred.APISecret, cred.APIKey))
			return
		}
		settings.HelpInstanceID = instance.ID
		settings.touch(onlineHelpTouchHelpInstance)
		if strings.TrimSpace(instance.BaseURL) != "" {
			settings.HelpBaseURL = instance.BaseURL
			settings.touch(onlineHelpTouchHelpBase)
		}
		llmBindFailed := false
		if llmErr := bindOnlineHelpLLM(r.Context(), svc, scoped, tenantID, user, settings.ServiceGroupID, issuer); llmErr != nil {
			// The mirror and the employee row are already usable. A missing
			// Hub key must not roll those back or fail enable.
			llmBindFailed = true
			log.Printf("[online-help] llm bind failed hub_tenant_id=%s group=%s", tenantID, settings.ServiceGroupID)
		}
		if strings.TrimSpace(settings.GitURL) == "" || strings.TrimSpace(settings.GitBranch) == "" ||
			strings.TrimSpace(settings.DocGitURL) == "" || strings.TrimSpace(settings.DocGitBranch) == "" {
			// The in-memory copy can be empty while a save during instance
			// setup already stored a repository. Only fill the default when
			// the stored value is empty too.
			freshGit := loadOnlineHelpSettings(r.Context(), scoped)
			if strings.TrimSpace(settings.GitURL) == "" && strings.TrimSpace(freshGit.GitURL) == "" {
				settings.GitURL = onlineHelpDefaultGitURL
				settings.touch(onlineHelpTouchGitURL)
			}
			if strings.TrimSpace(settings.GitBranch) == "" && strings.TrimSpace(freshGit.GitBranch) == "" {
				settings.GitBranch = onlineHelpDefaultGitBranch
				settings.touch(onlineHelpTouchGitBranch)
			}
			if strings.TrimSpace(settings.DocGitURL) == "" && strings.TrimSpace(freshGit.DocGitURL) == "" {
				settings.DocGitURL = onlineHelpDefaultDocGitURL
				settings.touch(onlineHelpTouchDocGitURL)
			}
			if strings.TrimSpace(settings.DocGitBranch) == "" && strings.TrimSpace(freshGit.DocGitBranch) == "" {
				settings.DocGitBranch = onlineHelpDefaultDocGitBranch
				settings.touch(onlineHelpTouchDocGitBranch)
			}
		}
		settings.Enabled = true
		settings.touch(onlineHelpTouchEnabled)
		if err := saveOnlineHelpSettings(r.Context(), scoped, &settings); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			return
		}
		entry, err := relockOnlineHelpEmployee(r.Context(), scoped, settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SAVE_FAILED", err.Error())
			return
		}
		emitOnlineHelpListUpdate(sender, tenantID, entry)
		gitToken := loadOnlineHelpGitToken(r.Context(), scoped)
		docGitToken := loadOnlineHelpDocGitToken(r.Context(), scoped)
		state, scheduleErr := svc.PutHelpSchedule(r.Context(), tenantID, botmgmt.HelpScheduleInput{
			InstanceID:   instance.ID,
			GitURL:       settings.GitURL,
			GitBranch:    settings.GitBranch,
			GitToken:     gitToken,
			DocGitURL:    settings.DocGitURL,
			DocGitBranch: settings.DocGitBranch,
			DocGitToken:  docGitToken,
		})
		if scheduleErr != nil {
			if errors.Is(scheduleErr, botmgmt.ErrSrvNotFound) {
				settings.LastError = "help schedule route is not ready"
			} else {
				settings.LastError = scrubOnlineHelpText(botmgmt.SrvRejectionMessage(scheduleErr), gitToken, docGitToken, cred.APISecret, cred.APIKey)
			}
			settings.touch(onlineHelpTouchLastError)
		} else {
			if !state.MirrorReady && state.LastError == "" && !state.SyncPending && !state.OK {
				state.SyncPending = true
			}
			state = awaitOnlineHelpSync(r.Context(), svc, tenantID, state)
			settings.MirrorReady = state.MirrorReady
			settings.touch(onlineHelpTouchMirrorReady)
			settings.LastError = scrubOnlineHelpText(state.LastError, gitToken, docGitToken, cred.APISecret, cred.APIKey)
			settings.touch(onlineHelpTouchLastError)
			if revision := strings.TrimSpace(state.LastSuccessRevision); revision != "" {
				settings.LastSuccessRevision = revision
				settings.touch(onlineHelpTouchLastRevision)
			}
			if syncedAt := strings.TrimSpace(state.LastSyncAt); syncedAt != "" {
				settings.LastSyncAt = syncedAt
				settings.touch(onlineHelpTouchLastSyncAt)
			}
		}
		if llmBindFailed && strings.TrimSpace(settings.LastError) == "" {
			settings.LastError = onlineHelpLLMApplyError
			settings.touch(onlineHelpTouchLastError)
		}
		if err := saveOnlineHelpSettings(r.Context(), scoped, &settings); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			return
		}
		enableClass := "ok"
		if llmBindFailed {
			enableClass = "llm_bind"
		} else if strings.TrimSpace(settings.LastError) != "" {
			enableClass = onlineHelpSyncClass(settings.LastError)
		}
		toolsReady, _ := svc.OnlineHelpToolsReady(r.Context(), tenantID)
		if enableClass == "ok" && !toolsReady {
			enableClass = "tools_not_ready"
		}
		logOnlineHelpAction(tenantID, svc.OnlineHelpSrvTenantID(r.Context(), tenantID), "enable", enableClass, settings.LastSuccessRevision, 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":               true,
			"employee_id":           onlineHelpEmployeeID,
			"reused":                reused,
			"instance_recreated":    instance.Recreated,
			"mirror_ready":          settings.MirrorReady,
			"sync_pending":          state.SyncPending,
			"tools_ready":           toolsReady,
			"last_error":            settings.LastError,
			"last_success_revision": settings.LastSuccessRevision,
		})
	}
}

// rearmOnlineHelpSchedule creates the help user and instance on the
// connected MaClawSrv and puts the mirror schedule. Sync calls it when that
// server has no schedule file. Enable is not toggled. The returned user is
// the account the caller binds the Hub LLM key onto. This function does not
// push that key: the page that lists knowledge creates the user first, so a
// later sync often sees an existing user and must still bind.
func rearmOnlineHelpSchedule(ctx context.Context, svc *botmgmt.Service, scoped store.SystemSettingsRepository, tenantID string, settings *onlineHelpSettings) (botmgmt.HelpUserResult, botmgmt.HelpSyncState, error) {
	if svc == nil || settings == nil {
		return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, botmgmt.ErrSrv
	}
	previousUserID := strings.TrimSpace(settings.HelpUserID)
	previousBase := settings.HelpBaseURL
	cred := loadOnlineHelpCredential(ctx, scoped)
	user, err := svc.EnsureHelpUser(ctx, tenantID, previousUserID, cred)
	markHelpKnowledgeDetached(settings, previousUserID, user.Created)
	retireHelpMirrorIfServerMoved(settings, previousBase, user)
	if strings.TrimSpace(user.UserID) != "" {
		settings.HelpUserID = user.UserID
		settings.touch(onlineHelpTouchHelpUser)
		if strings.TrimSpace(user.BaseURL) != "" {
			settings.HelpBaseURL = user.BaseURL
			settings.touch(onlineHelpTouchHelpBase)
		}
		if strings.TrimSpace(user.APIKey) != "" && strings.TrimSpace(user.APISecret) != "" {
			cred = botmgmt.HelpCredential{APIKey: user.APIKey, APISecret: user.APISecret}
			if saveErr := saveOnlineHelpCredential(ctx, scoped, cred); saveErr != nil {
				return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, saveErr
			}
		}
		if saveErr := saveOnlineHelpSettings(ctx, scoped, settings); saveErr != nil {
			return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, saveErr
		}
	}
	if err != nil {
		return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, err
	}
	user.APIKey = cred.APIKey
	user.APISecret = cred.APISecret
	instance, err := svc.EnsureHelpInstance(ctx, tenantID, user, settings.HelpInstanceID, settings.ServiceGroupID)
	if err != nil {
		return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, err
	}
	settings.HelpInstanceID = instance.ID
	settings.touch(onlineHelpTouchHelpInstance)
	if strings.TrimSpace(instance.BaseURL) != "" {
		settings.HelpBaseURL = instance.BaseURL
		settings.touch(onlineHelpTouchHelpBase)
	}
	if saveErr := saveOnlineHelpSettings(ctx, scoped, settings); saveErr != nil {
		return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, saveErr
	}
	gitURL, branch := onlineHelpEffectiveGit(*settings)
	docGitURL, docBranch := onlineHelpEffectiveDocGit(*settings)
	state, err := svc.PutHelpSchedule(ctx, tenantID, botmgmt.HelpScheduleInput{
		InstanceID:   instance.ID,
		GitURL:       gitURL,
		GitBranch:    branch,
		GitToken:     loadOnlineHelpGitToken(ctx, scoped),
		DocGitURL:    docGitURL,
		DocGitBranch: docBranch,
		DocGitToken:  loadOnlineHelpDocGitToken(ctx, scoped),
	})
	if err != nil {
		return botmgmt.HelpUserResult{}, botmgmt.HelpSyncState{}, err
	}
	if !state.MirrorReady && state.LastError == "" && !state.SyncPending && !state.OK {
		state.SyncPending = true
	}
	return user, awaitOnlineHelpSync(ctx, svc, tenantID, state), nil
}

// pushOnlineHelpSchedule writes the current remotes onto the armed schedule
// without fetching. writeToken/writeDocToken also send each token, including
// an empty one, so MaClawSrv deletes a token the operator cleared. Enable and
// a missing schedule still fetch through PutHelpSchedule directly.
func pushOnlineHelpSchedule(ctx context.Context, svc *botmgmt.Service, scoped store.SystemSettingsRepository, tenantID string, settings *onlineHelpSettings, writeToken, writeDocToken bool) error {
	if svc == nil || settings == nil || strings.TrimSpace(settings.HelpInstanceID) == "" {
		return nil
	}
	gitURL, branch := onlineHelpEffectiveGit(*settings)
	docGitURL, docBranch := onlineHelpEffectiveDocGit(*settings)
	in := botmgmt.HelpScheduleInput{
		InstanceID:   settings.HelpInstanceID,
		GitURL:       gitURL,
		GitBranch:    branch,
		DocGitURL:    docGitURL,
		DocGitBranch: docBranch,
		SkipSync:     true,
	}
	if writeToken {
		in.WriteToken = true
		in.GitToken = loadOnlineHelpGitToken(ctx, scoped)
	}
	if writeDocToken {
		in.WriteDocToken = true
		in.DocGitToken = loadOnlineHelpDocGitToken(ctx, scoped)
	}
	_, err := svc.PutHelpSchedule(ctx, tenantID, in)
	return err
}

func awaitOnlineHelpSync(ctx context.Context, svc *botmgmt.Service, tenantID string, state botmgmt.HelpSyncState) botmgmt.HelpSyncState {
	if !state.SyncPending || onlineHelpSyncWait <= 0 || svc == nil {
		return state
	}
	deadline := time.Now().Add(onlineHelpSyncWait)
	for time.Now().Before(deadline) {
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			state.SyncPending = true
			return state
		case <-timer.C:
		}
		next, err := svc.GetHelpSync(ctx, tenantID)
		if err != nil {
			if strings.TrimSpace(state.LastError) == "" {
				state.LastError = err.Error()
			}
			state.SyncPending = true
			return state
		}
		state = next
		if !state.SyncPending {
			return state
		}
	}
	state.SyncPending = true
	return state
}

// PostOnlineHelpDisableHandler POST /api/admin/online-help/disable
func PostOnlineHelpDisableHandler(system store.SystemSettingsRepository, sender veMachineEventSender) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		tenantID := botTenantID(r)
		scoped := veSystemSettingsForRequest(r, system)
		settings := loadOnlineHelpSettings(r.Context(), scoped)
		settings.Enabled = false
		settings.touch(onlineHelpTouchEnabled)
		svc := onlineHelpBotService(system)
		if err := svc.DeleteHelpSchedule(r.Context(), tenantID); err != nil {
			settings.LastError = scrubOnlineHelpText(botmgmt.SrvRejectionMessage(err), loadOnlineHelpGitToken(r.Context(), scoped))
			settings.touch(onlineHelpTouchLastError)
		}
		helpUserLive := false
		if userID := strings.TrimSpace(settings.HelpUserID); userID != "" {
			exists, existsErr := svc.HelpUserExists(r.Context(), tenantID, userID)
			if existsErr == nil {
				helpUserLive = exists
				if !exists {
					settings.KnowledgeDetached = true
					settings.touch(onlineHelpTouchKnowledge)
				}
			}
		}
		if err := saveOnlineHelpSettings(r.Context(), scoped, &settings); err != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			return
		}
		registry := loadVERegistry(r.Context(), scoped)
		idx := registry.findByID(onlineHelpEmployeeID)
		retained := make([]string, 0, 4)
		if idx >= 0 {
			if err := saveVERegistry(r.Context(), scoped, registry); err != nil {
				writeError(w, http.StatusInternalServerError, "SAVE_FAILED", err.Error())
				return
			}
			emitOnlineHelpListUpdate(sender, tenantID, registry.Employees[idx])
			retained = append(retained, "ve_row")
		}
		if strings.TrimSpace(settings.HelpInstanceID) != "" {
			retained = append(retained, "mirror")
		}
		if helpUserLive {
			retained = append(retained, "knowledge", "help_user")
		}
		logOnlineHelpAction(tenantID, svc.OnlineHelpSrvTenantID(r.Context(), tenantID), "disable", "ok", settings.LastSuccessRevision, 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":     false,
			"employee_id": onlineHelpEmployeeID,
			"listed":      false,
			"retained":    retained,
		})
	}
}

// PostOnlineHelpSyncHandler POST /api/admin/online-help/sync
func PostOnlineHelpSyncHandler(system store.SystemSettingsRepository, issuer onlineHelpLLMIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		tenantID := botTenantID(r)
		scoped := veSystemSettingsForRequest(r, system)
		settings := loadOnlineHelpSettings(r.Context(), scoped)
		if !settings.Enabled {
			writeError(w, http.StatusConflict, "online_help_disabled", onlineHelpDisabledMessage)
			return
		}
		svc := onlineHelpBotService(system)
		if err := svc.GateOnlineHelp(r.Context(), tenantID); err != nil {
			if writeOnlineHelpGateError(w, err) {
				return
			}
			writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", botmgmt.SrvRejectionMessage(err))
			return
		}
		prevReady := settings.MirrorReady
		llmBindFailed := false
		syncStarted := time.Now()
		// The schedule file is what this fetch reads. Refresh the remote and
		// the token first, so a save that could not reach MaClawSrv is healed
		// and this fetch does not use the previous repository. A missing
		// instance is the moved-server case: leave it for the rearm below.
		var state botmgmt.HelpSyncState
		var err error
		if strings.TrimSpace(settings.HelpInstanceID) != "" {
			pushErr := pushOnlineHelpSchedule(r.Context(), svc, scoped, tenantID, &settings, true, true)
			if errors.Is(pushErr, botmgmt.ErrSrvNotFound) {
				pushErr = nil
			}
			err = pushErr
		}
		if err == nil {
			state, err = svc.SyncHelpMirror(r.Context(), tenantID)
		}
		if err == nil && state.SyncPending {
			// MaClawSrv answers a long fetch (a first clone takes minutes)
			// before it finishes. The wait below still lands the fast case;
			// a sync still running is reported as accepted and the page
			// polls the live view instead of seeing a failure.
			state = awaitOnlineHelpSync(r.Context(), svc, tenantID, state)
		}
		if errors.Is(err, botmgmt.ErrSrvNotFound) {
			// The schedule file lives on the connected MaClawSrv. After the
			// Hub URL changes, this server has none, so sync has to arm it
			// the way enable would. The switch stays on. The Hub key is
			// pushed onto that user even when the library page already
			// created the account: a missing key would leave the mirror up
			// and the help turn unable to call the chosen service group.
			rearmedUser, rearmed, rearmErr := rearmOnlineHelpSchedule(r.Context(), svc, scoped, tenantID, &settings)
			if rearmErr == nil {
				state = rearmed
				err = nil
				// The flag captured above can still say the previous server
				// published a mirror. Rearm already cleared that.
				prevReady = settings.MirrorReady
				if bindErr := bindOnlineHelpLLM(r.Context(), svc, scoped, tenantID, rearmedUser, settings.ServiceGroupID, issuer); bindErr != nil {
					llmBindFailed = true
					log.Printf("[online-help] llm bind failed hub_tenant_id=%s group=%s", tenantID, settings.ServiceGroupID)
				}
			} else {
				err = rearmErr
			}
		}
		syncElapsed := time.Since(syncStarted)
		srvTenantID := svc.OnlineHelpSrvTenantID(r.Context(), tenantID)
		token := loadOnlineHelpGitToken(r.Context(), scoped)
		docToken := loadOnlineHelpDocGitToken(r.Context(), scoped)
		cred := loadOnlineHelpCredential(r.Context(), scoped)
		if err != nil {
			settings.LastError = scrubOnlineHelpText(botmgmt.SrvRejectionMessage(err), token, docToken, cred.APISecret, cred.APIKey)
			settings.touch(onlineHelpTouchLastError)
			_ = saveOnlineHelpSettings(r.Context(), scoped, &settings)
			logOnlineHelpAction(tenantID, srvTenantID, "sync_not_started", onlineHelpSyncClass(settings.LastError), settings.LastSuccessRevision, syncElapsed)
			writeError(w, http.StatusBadGateway, "mirror_sync_failed", settings.LastError)
			return
		}
		if state.KeptPreviousTree && !state.MirrorReady {
			state.MirrorReady = prevReady
		}
		settings.MirrorReady = state.MirrorReady
		settings.touch(onlineHelpTouchMirrorReady)
		settings.LastError = scrubOnlineHelpText(state.LastError, token, docToken, cred.APISecret, cred.APIKey)
		settings.touch(onlineHelpTouchLastError)
		if strings.TrimSpace(state.LastSuccessRevision) != "" {
			settings.LastSuccessRevision = state.LastSuccessRevision
			settings.touch(onlineHelpTouchLastRevision)
		}
		if strings.TrimSpace(state.LastSyncAt) != "" {
			settings.LastSyncAt = state.LastSyncAt
			settings.touch(onlineHelpTouchLastSyncAt)
		}
		if state.OK {
			settings.MirrorReady = true
			// A finished mirror sync does not mean the Hub key was applied.
			// A bind that failed while rearming this server sets the sentence
			// here. The fresh load is still empty because that failure is
			// not saved yet, so reading it first would clear the sentence.
			// A sentence left by an earlier enable is kept. Any other stored
			// error belongs to an earlier sync and this success clears it.
			if llmBindFailed {
				settings.LastError = onlineHelpLLMApplyError
			} else if strings.TrimSpace(loadOnlineHelpSettings(r.Context(), scoped).LastError) == onlineHelpLLMApplyError {
				settings.LastError = onlineHelpLLMApplyError
			} else {
				settings.LastError = ""
			}
		}
		_ = saveOnlineHelpSettings(r.Context(), scoped, &settings)
		if state.SyncPending {
			// Still fetching on MaClawSrv. ok:true with sync_pending tells the
			// admin page to poll; reporting mirror_sync_failed here would
			// brand a healthy clone as broken. The stored last_error belongs
			// to the previous run, so the class is just "pending".
			logOnlineHelpAction(tenantID, srvTenantID, "sync_pending", "pending", settings.LastSuccessRevision, syncElapsed)
			payload := map[string]any{
				"ok":                    true,
				"sync_pending":          true,
				"mirror_ready":          settings.MirrorReady,
				"kept_previous_tree":    state.KeptPreviousTree,
				"last_success_revision": settings.LastSuccessRevision,
				"last_sync_at":          settings.LastSyncAt,
			}
			mergeOnlineHelpDocState(state, payload)
			writeJSON(w, http.StatusOK, payload)
			return
		}
		if !state.OK {
			logOnlineHelpAction(tenantID, srvTenantID, "sync_fail", onlineHelpSyncClass(settings.LastError), settings.LastSuccessRevision, syncElapsed)
			payload := map[string]any{
				"ok":                    false,
				"code":                  "mirror_sync_failed",
				"mirror_ready":          settings.MirrorReady,
				"kept_previous_tree":    state.KeptPreviousTree,
				"last_success_revision": settings.LastSuccessRevision,
				"last_error":            settings.LastError,
			}
			mergeOnlineHelpDocState(state, payload)
			writeJSON(w, http.StatusOK, payload)
			return
		}
		syncClass := "ok"
		if llmBindFailed {
			syncClass = "llm_bind"
		}
		logOnlineHelpAction(tenantID, srvTenantID, "sync_ok", syncClass, settings.LastSuccessRevision, syncElapsed)
		payload := map[string]any{
			"ok":                    true,
			"mirror_ready":          true,
			"last_error":            settings.LastError,
			"last_success_revision": settings.LastSuccessRevision,
			"last_sync_at":          settings.LastSyncAt,
		}
		mergeOnlineHelpDocState(state, payload)
		writeJSON(w, http.StatusOK, payload)
	}
}

func relockOnlineHelpEmployee(ctx context.Context, system store.SystemSettingsRepository, settings onlineHelpSettings) (digitalEmployeeEntry, error) {
	registry := loadVERegistry(ctx, system)
	now := time.Now().UTC().Format(time.RFC3339)
	idx := registry.findByID(onlineHelpEmployeeID)
	var entry digitalEmployeeEntry
	if idx >= 0 {
		entry = registry.Employees[idx]
	}
	entry.ID = onlineHelpEmployeeID
	entry.MachineID = ""
	entry.EmployeeType = veEmployeeTypeVirtual
	entry.PlatformID = maclawSrvRuntimePlatformID
	entry.PlatformEmployeeID = onlineHelpEmployeeID
	entry.RuntimeProviderID = maclawSrvRuntimePlatformID
	entry.Name = botmgmt.OnlineHelpDisplayName
	entry.SkillDescription = settings.Description
	entry.AvatarDataURL = settings.AvatarDataURL
	entry.AccessPolicy = "public"
	entry.Whitelist = nil
	entry.Blacklist = nil
	entry.Resident = false
	entry.Status = veStatusActive
	entry.OnlineStatus = veOnlineStatusOnline
	entry.RuntimeMissing = false
	entry.HistoryRetained = false
	entry.DisabledAt = ""
	entry.UpdatedAt = now
	if strings.TrimSpace(entry.RegisteredAt) == "" {
		entry.RegisteredAt = now
	}
	if idx >= 0 {
		registry.Employees[idx] = entry
	} else {
		registry.Employees = append(registry.Employees, entry)
	}
	if err := saveVERegistry(ctx, system, registry); err != nil {
		return digitalEmployeeEntry{}, err
	}
	return entry, nil
}

// onlineHelpKnowledgeUser is the help user this request writes as. A missing
// credential creates that user and stores the new secret. The feature switch
// is not consulted: an admin may edit the library while help is off. This
// does not create the instance or the mirror schedule.
func onlineHelpKnowledgeUser(w http.ResponseWriter, r *http.Request, system store.SystemSettingsRepository) (botmgmt.HelpUserResult, bool) {
	tenantID := botTenantID(r)
	svc := onlineHelpBotService(system)
	scoped := veSystemSettingsForRequest(r, system)
	settings := loadOnlineHelpSettings(r.Context(), scoped)
	cred := loadOnlineHelpCredential(r.Context(), scoped)
	previousUserID := strings.TrimSpace(settings.HelpUserID)
	previousBase := settings.HelpBaseURL
	user, err := svc.EnsureHelpUser(r.Context(), tenantID, settings.HelpUserID, cred)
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
			if saveErr := saveOnlineHelpCredential(r.Context(), scoped, cred); saveErr != nil {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
				return botmgmt.HelpUserResult{}, false
			}
		}
		if saveErr := saveOnlineHelpSettings(r.Context(), scoped, &settings); saveErr != nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			return botmgmt.HelpUserResult{}, false
		}
	}
	if err != nil {
		if writeOnlineHelpGateError(w, err) {
			return botmgmt.HelpUserResult{}, false
		}
		writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", scrubOnlineHelpText(botmgmt.SrvRejectionMessage(err), cred.APISecret, cred.APIKey))
		return botmgmt.HelpUserResult{}, false
	}
	user.APIKey = cred.APIKey
	user.APISecret = cred.APISecret
	return user, true
}

func writeOnlineHelpKnowledgeError(w http.ResponseWriter, err error, secrets ...string) {
	if writeOnlineHelpGateError(w, err) {
		return
	}
	if errors.Is(err, botmgmt.ErrSrvNotFound) {
		writeError(w, http.StatusNotFound, "KNOWLEDGE_NOT_FOUND", "knowledge source not found")
		return
	}
	writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", scrubOnlineHelpText(botmgmt.SrvRejectionMessage(err), secrets...))
}

func onlineHelpKnowledgePublic(items []botmgmt.HelpKnowledgeItem) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, map[string]any{
			"id":         item.ID,
			"title":      item.Title,
			"kind":       item.Kind,
			"filename":   item.Filename,
			"bytes":      item.Bytes,
			"updated_at": item.UpdatedAt,
		})
	}
	return out
}

// GetOnlineHelpKnowledgeHandler GET /api/admin/online-help/knowledge
func GetOnlineHelpKnowledgeHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET")
			return
		}
		// A list before the connection is saved must not provision a help
		// user or dial. GateOnlineHelp also probes; a failed probe would
		// hide a library that is still there.
		recorded, err := onlineHelpBotService(system).HelpConnectionRecorded(r.Context(), botTenantID(r))
		if err != nil {
			if writeOnlineHelpGateError(w, err) {
				return
			}
			writeError(w, http.StatusBadGateway, "MACLAWSRV_REQUEST_FAILED", botmgmt.SrvRejectionMessage(err))
			return
		}
		if !recorded {
			writeJSON(w, http.StatusOK, map[string]any{"items": onlineHelpKnowledgePublic(nil)})
			return
		}
		user, ok := onlineHelpKnowledgeUser(w, r, system)
		if !ok {
			return
		}
		items, err := onlineHelpBotService(system).ListHelpKnowledge(r.Context(), botTenantID(r), user)
		if err != nil {
			writeOnlineHelpKnowledgeError(w, err, user.APISecret, user.APIKey)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": onlineHelpKnowledgePublic(items)})
	}
}

type onlineHelpKnowledgeTextRequest struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// PostOnlineHelpKnowledgeHandler POST /api/admin/online-help/knowledge
// JSON saves a text note. Multipart uploads one file through the file-import
// route. An extension outside the ingest whitelist is rejected before any
// MaClawSrv call.
func PostOnlineHelpKnowledgeHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use POST")
			return
		}
		contentType := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(contentType, "multipart/form-data") {
			postOnlineHelpKnowledgeFile(w, r, system)
			return
		}
		var in onlineHelpKnowledgeTextRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		if strings.TrimSpace(in.Text) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE", "text is required")
			return
		}
		user, ok := onlineHelpKnowledgeUser(w, r, system)
		if !ok {
			return
		}
		saved, err := onlineHelpBotService(system).SaveHelpKnowledgeText(r.Context(), botTenantID(r), user, in.Title, in.Text)
		if err != nil {
			writeOnlineHelpKnowledgeError(w, err, user.APISecret, user.APIKey)
			return
		}
		clearHelpKnowledgeDetached(r.Context(), veSystemSettingsForRequest(r, system))
		writeJSON(w, http.StatusCreated, map[string]any{
			"source_id": saved.SourceID,
			"title":     saved.Title,
			"kind":      saved.Kind,
		})
	}
}

// onlineHelpUploadOverhead covers the multipart boundary, the filename,
// and an optional title field around one knowledge file.
const onlineHelpUploadOverhead int64 = 64 << 10

func onlineHelpUploadTooBig(err error) bool {
	if err == nil {
		return false
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "request body too large")
}

func postOnlineHelpKnowledgeFile(w http.ResponseWriter, r *http.Request, system store.SystemSettingsRepository) {
	// Same cap as MaClawSrv's file importer. A private 1 MiB read rejected
	// ordinary PDF and Word help documents before that route saw them.
	limit := knowledge.DefaultMaxUploadBytes
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, limit+onlineHelpUploadOverhead)
	}
	if err := r.ParseMultipartForm(int64(limit)); err != nil {
		if onlineHelpUploadTooBig(err) {
			writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "file is too large")
			return
		}
		writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "file field is required")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil || header == nil {
		writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "file field is required")
		return
	}
	defer file.Close()
	filename := strings.TrimSpace(header.Filename)
	if !botmgmt.HelpKnowledgeExtensionAllowed(filename) {
		writeError(w, http.StatusBadRequest, "UNSUPPORTED_FILE_TYPE", "file extension is not in the knowledge ingest list")
		return
	}
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "file field is required")
		return
	}
	if int64(len(content)) > limit {
		writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "file is too large")
		return
	}
	user, ok := onlineHelpKnowledgeUser(w, r, system)
	if !ok {
		return
	}
	accepted, err := onlineHelpBotService(system).ImportHelpKnowledgeFile(r.Context(), botTenantID(r), user, filename, content, r.FormValue("title"))
	if err != nil {
		writeOnlineHelpKnowledgeError(w, err, user.APISecret, user.APIKey)
		return
	}
	clearHelpKnowledgeDetached(r.Context(), veSystemSettingsForRequest(r, system))
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id":     accepted.JobID,
		"filename":   accepted.Filename,
		"file_count": accepted.FileCount,
		"status":     accepted.Status,
	})
}

// DeleteOnlineHelpKnowledgeHandler DELETE /api/admin/online-help/knowledge/{id}
func DeleteOnlineHelpKnowledgeHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use DELETE")
			return
		}
		sourceID := strings.TrimSpace(r.PathValue("id"))
		if sourceID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_KNOWLEDGE", "knowledge id is required")
			return
		}
		user, ok := onlineHelpKnowledgeUser(w, r, system)
		if !ok {
			return
		}
		if err := onlineHelpBotService(system).DeleteHelpKnowledge(r.Context(), botTenantID(r), user, sourceID); err != nil {
			writeOnlineHelpKnowledgeError(w, err, user.APISecret, user.APIKey)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
	}
}

func decodeOptionalJSONObject(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	// Enable posts an empty object; the cap only bounds a runaway client.
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	decoder := json.NewDecoder(r.Body)
	var raw map[string]json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return false
	}
	return true
}
