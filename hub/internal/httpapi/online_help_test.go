package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corea2a "github.com/RapidAI/CodeClaw/corelib/a2a"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	onlineHelpTestAdminSecret = "admin-secret-do-not-leak"
	onlineHelpTestGitToken    = "git-token-do-not-leak"
)

func TestOnlineHelpSyncClassPrefersConnectionReset(t *testing.T) {
	if got := onlineHelpSyncClass("read tcp: connection reset by peer"); got != "srv_unreachable" {
		t.Fatalf("connection reset class = %s", got)
	}
	if got := onlineHelpSyncClass("fatal: Could not reset index file to revision 'origin/main'"); got != "reset_rollback" {
		t.Fatalf("git reset class = %s", got)
	}
	if got := onlineHelpSyncClass("同步未能开始: git not found"); got != "no_git" {
		t.Fatalf("missing git class = %s", got)
	}
	if got := onlineHelpSyncClass("同步未能开始: free disk is below 2GB"); got != "disk" {
		t.Fatalf("low disk class = %s", got)
	}
	// MaClawSrv reports a probe failure separately from low disk; Hub must
	// still file it under disk rather than network.
	if got := onlineHelpSyncClass("同步未能开始: free disk check failed: permission denied"); got != "disk" {
		t.Fatalf("disk probe failure class = %s", got)
	}
}

// TestOnlineHelpDocStateOnlyFromAServerThatReportsIt pins the compatibility
// rule: an older MaClawSrv never mentions doc_*, so its zero value must not
// paint "docs mirror is not published"; a server that reports the mirror
// surfaces readiness, revision, and the error.
func TestOnlineHelpDocStateOnlyFromAServerThatReportsIt(t *testing.T) {
	oldView := map[string]any{}
	mergeOnlineHelpDocState(botmgmt.HelpSyncState{OK: true, MirrorReady: true}, oldView)
	if _, ok := oldView["doc_mirror_ready"]; ok {
		t.Fatalf("old server painted doc state: %+v", oldView)
	}
	view := map[string]any{}
	mergeOnlineHelpDocState(botmgmt.HelpSyncState{
		DocOK:                  true,
		DocMirrorReady:         true,
		DocLastSuccessRevision: "docs-rev",
		DocLastSyncAt:          "2026-12-05T00:00:00Z",
	}, view)
	if view["doc_mirror_ready"] != true || view["doc_last_success_revision"] != "docs-rev" || view["doc_last_error"] != "" {
		t.Fatalf("published docs state = %+v", view)
	}
	failed := map[string]any{}
	mergeOnlineHelpDocState(botmgmt.HelpSyncState{DocKeptPreviousTree: true, DocMirrorReady: true, DocLastError: "docs clone failed"}, failed)
	if failed["doc_mirror_ready"] != true || failed["doc_kept_previous_tree"] != true || failed["doc_last_error"] != "docs clone failed" {
		t.Fatalf("failed docs state = %+v", failed)
	}
}

// TestOnlineHelpSaveRejectsOversizedBody pins the PUT body budget: the
// avatar data URL is bounded, and a runaway client cannot stream an
// unbounded JSON document into the decoder.
func TestOnlineHelpSaveRejectsOversizedBody(t *testing.T) {
	repo := &testSystemSettingsRepo{}
	huge := strings.Repeat("x", int(veSettingsBodyMaxBytes)+4096)
	rr := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(repo, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{"description": huge})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}

func TestOnlineHelpSaveKeepsClearedKnowledgeDetached(t *testing.T) {
	repo := &testSystemSettingsRepo{}
	ctx := context.Background()
	marked := onlineHelpSettings{KnowledgeDetached: true}
	marked.touch(onlineHelpTouchKnowledge)
	if err := saveOnlineHelpSettings(ctx, repo, &marked); err != nil {
		t.Fatal(err)
	}
	clearHelpKnowledgeDetached(ctx, repo)
	stale := onlineHelpSettings{Description: "draft", KnowledgeDetached: true}
	stale.touch(onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(ctx, repo, &stale); err != nil {
		t.Fatal(err)
	}
	got := loadOnlineHelpSettings(ctx, repo)
	if got.KnowledgeDetached {
		t.Fatal("description save restored knowledge_detached")
	}
	if got.Description != "draft" {
		t.Fatalf("description = %q", got.Description)
	}
}

func TestOnlineHelpSaveWritesMarkedKnowledgeDetached(t *testing.T) {
	repo := &testSystemSettingsRepo{}
	ctx := context.Background()
	marked := onlineHelpSettings{Description: "kept", KnowledgeDetached: true}
	marked.touch(onlineHelpTouchKnowledge | onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(ctx, repo, &marked); err != nil {
		t.Fatal(err)
	}
	if marked.dirty != 0 {
		t.Fatal("save left the field mask set")
	}
	got := loadOnlineHelpSettings(ctx, repo)
	if !got.KnowledgeDetached {
		t.Fatal("marked save did not record knowledge_detached")
	}
	if got.Description != "kept" {
		t.Fatalf("description = %q", got.Description)
	}
}

func TestOnlineHelpSaveKeepsUntouchedFields(t *testing.T) {
	repo := &testSystemSettingsRepo{}
	ctx := context.Background()
	initial := onlineHelpSettings{
		Description:         "kept",
		ServiceGroupID:      "system-free",
		LastError:           "git fetch failed",
		MirrorReady:         true,
		LastSuccessRevision: "abcdef123456",
	}
	initial.touch(onlineHelpTouchDescription | onlineHelpTouchServiceGroup | onlineHelpTouchLastError | onlineHelpTouchMirrorReady | onlineHelpTouchLastRevision)
	if err := saveOnlineHelpSettings(ctx, repo, &initial); err != nil {
		t.Fatal(err)
	}
	syncSnapshot := onlineHelpSettings{Description: "old", LastError: "still failing", MirrorReady: true}
	syncSnapshot.touch(onlineHelpTouchLastError | onlineHelpTouchMirrorReady)
	if err := saveOnlineHelpSettings(ctx, repo, &syncSnapshot); err != nil {
		t.Fatal(err)
	}
	got := loadOnlineHelpSettings(ctx, repo)
	if got.Description != "kept" || got.ServiceGroupID != "system-free" {
		t.Fatalf("sync save changed settings %+v", got)
	}
	if got.LastError != "still failing" || !got.MirrorReady || got.LastSuccessRevision != "abcdef123456" {
		t.Fatalf("sync fields = %+v", got)
	}
	edit := onlineHelpSettings{Description: "renamed", LastError: ""}
	edit.touch(onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(ctx, repo, &edit); err != nil {
		t.Fatal(err)
	}
	got = loadOnlineHelpSettings(ctx, repo)
	if got.Description != "renamed" || got.LastError != "still failing" || !got.MirrorReady || got.KnowledgeDetached {
		t.Fatalf("description save changed settings %+v", got)
	}
}

func TestOnlineHelpEnableRejectsUnconfiguredConnection(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	rr := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	code, message := decodeAPIError(t, rr)
	if rr.Code != http.StatusConflict || code != "MACLAWSRV_NOT_CONFIGURED" || message != "save the MaClawSrv URL and admin secret first" {
		t.Fatalf("status=%d code=%s message=%q body=%s", rr.Code, code, message, rr.Body.String())
	}
	if _, ok := helpRegistryRow(settings, "tenant-a"); ok {
		t.Fatal("unconfigured enable created a digital employee row")
	}
	if loadHelpSettings(settings, "tenant-a").Enabled {
		t.Fatal("unconfigured enable turned the feature on")
	}
}

func TestOnlineHelpEnableRejectsMissingAdminSecret(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	seedBotRecord(t, settings, "tenant-a", "http://127.0.0.1:1", "")
	rr := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	code, message := decodeAPIError(t, rr)
	if rr.Code != http.StatusConflict || code != "MACLAWSRV_NOT_CONFIGURED" || message != botmgmt.AdminSecretHint {
		t.Fatalf("status=%d code=%s message=%q body=%s", rr.Code, code, message, rr.Body.String())
	}
	if _, ok := helpRegistryRow(settings, "tenant-a"); ok {
		t.Fatal("missing secret created a digital employee row")
	}
}

func TestOnlineHelpEnableRejectsFailedProbeWithoutCreatingHelp(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, true)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	rr := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	code, message := decodeAPIError(t, rr)
	if rr.Code != http.StatusConflict || code != "MACLAWSRV_NOT_CONFIGURED" || !strings.Contains(message, "probe refused") {
		t.Fatalf("status=%d code=%s message=%q body=%s", rr.Code, code, message, rr.Body.String())
	}
	if rr.Code == http.StatusBadGateway {
		t.Fatalf("probe failure was mapped to 502: %s", rr.Body.String())
	}
	if n := fake.bodiesContaining("maclaw-help+"); n != 0 {
		t.Fatalf("probe failure posted a help user %d times", n)
	}
	if _, ok := helpRegistryRow(settings, "tenant-a"); ok {
		t.Fatal("probe failure created a digital employee row")
	}
	if loadHelpSettings(settings, "tenant-a").Enabled {
		t.Fatal("probe failure turned the feature on")
	}
}

func TestOnlineHelpEnableDisableAndListPin(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	clearVEDiscoverableCache()
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enableVEDigitalEmployeeAuthorization(t, settings, 5)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	if err := saveVERegistry(context.Background(), scoped, digitalEmployeeRegistry{Employees: []digitalEmployeeEntry{{
		ID:           "ve-aaron",
		MachineID:    "machine-aaron",
		EmployeeType: veEmployeeTypeVirtual,
		Name:         "Aaron Aide",
		Status:       veStatusActive,
		OnlineStatus: veOnlineStatusOnline,
		AccessPolicy: "public",
		RegisteredAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}}}); err != nil {
		t.Fatalf("seed aaron: %v", err)
	}
	fanout := &onlineHelpFanout{}
	put := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, fanout, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "how to open a task",
		"git_url":     "https://github.com/nicedoc/maclaw",
		"git_branch":  "main",
		"git_token":   onlineHelpTestGitToken,
	})
	if put.Code != http.StatusOK {
		t.Fatalf("put settings: %d %s", put.Code, put.Body.String())
	}

	enableRR := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, fanout, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	var enabled struct {
		Enabled           bool   `json:"enabled"`
		EmployeeID        string `json:"employee_id"`
		Reused            bool   `json:"reused"`
		InstanceRecreated bool   `json:"instance_recreated"`
		ToolsReady        bool   `json:"tools_ready"`
		LastError         string `json:"last_error"`
	}
	if enableRR.Code != http.StatusOK || json.Unmarshal(enableRR.Body.Bytes(), &enabled) != nil {
		t.Fatalf("enable: %d %s", enableRR.Code, enableRR.Body.String())
	}
	if !enabled.Enabled || enabled.EmployeeID != onlineHelpEmployeeID || enabled.Reused || enabled.InstanceRecreated || enabled.ToolsReady {
		t.Fatalf("enable payload: %+v body=%s", enabled, enableRR.Body.String())
	}
	assertNoOnlineHelpSecrets(t, enableRR.Body.String())
	helpSettings := loadHelpSettings(settings, "tenant-a")
	if helpSettings.HelpUserID == "" || helpSettings.HelpInstanceID == "" || !helpSettings.GitTokenSet {
		t.Fatalf("stored help settings: %+v", helpSettings)
	}
	creates := fake.instanceCreates()
	if len(creates) != 1 {
		t.Fatalf("instance creates = %d", len(creates))
	}
	if creates[0].Bearer == "" || creates[0].Admin != "" {
		t.Fatalf("instance create auth bearer=%q admin=%q", creates[0].Bearer, creates[0].Admin)
	}
	var created struct {
		Name               string            `json:"name"`
		AllowInvalidConfig bool              `json:"allow_invalid_config"`
		Metadata           map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(creates[0].Body), &created); err != nil {
		t.Fatalf("instance body: %v %s", err, creates[0].Body)
	}
	if created.Name != onlineHelpEmployeeID || !created.AllowInvalidConfig ||
		created.Metadata["ve_employee_id"] != onlineHelpEmployeeID ||
		created.Metadata["ve_hub_tenant_id"] != "tenant-a" ||
		created.Metadata["hub_tenant_id"] != "tenant-a" ||
		created.Metadata["hub_user_id"] != helpSettings.HelpUserID ||
		created.Metadata["hub_bot"] != onlineHelpEmployeeID ||
		created.Metadata["llm_service_group_id"] != "system-free" {
		t.Fatalf("instance metadata: %+v", created)
	}
	if fake.bodiesContaining(onlineHelpTestGitToken) != 0 {
		t.Fatal("enable published the shared git token")
	}
	if fake.bodiesContaining("maclaw-help+tenant-a@help.invalid") != 1 {
		t.Fatalf("help user posts = %d", fake.bodiesContaining("maclaw-help+tenant-a@help.invalid"))
	}
	row, ok := helpRegistryRow(settings, "tenant-a")
	if !ok || row.Name != botmgmt.OnlineHelpDisplayName || row.Status != veStatusActive || row.Resident || row.MachineID != "" || row.AccessPolicy != "public" {
		t.Fatalf("registry row: ok=%v %+v", ok, row)
	}
	if !fanout.sawTenant("tenant-a", "ve:list_update") {
		t.Fatalf("fanout events: %+v sent=%+v", fanout.events, fanout.sent)
	}
	if len(fanout.sent) != 0 {
		t.Fatalf("help update was sent to a machine: %+v", fanout.sent)
	}
	for key := range settings.values {
		if strings.Contains(key, "favorite") {
			t.Fatalf("enable wrote favorites key %s", key)
		}
	}

	reg := loadVERegistry(context.Background(), scoped)
	reg.Employees = append(reg.Employees, digitalEmployeeEntry{
		ID: "ve-other-runtime", MachineID: "machine-other", EmployeeType: veEmployeeTypeVirtual,
		PlatformID: maclawSrvRuntimePlatformID, PlatformEmployeeID: "other-runtime",
		Name: "Other Runtime", Status: veStatusActive, OnlineStatus: veOnlineStatusOnline,
		AccessPolicy: "public", RegisteredAt: time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
	})
	if err := saveVERegistry(context.Background(), scoped, reg); err != nil {
		t.Fatalf("seed other runtime: %v", err)
	}
	if err := saveMacLawSrvRuntimeRegistry(context.Background(), settings, macLawSrvRuntimeRegistry{Runtimes: []macLawSrvRuntimeEntry{{
		RuntimeID: maclawSrvRuntimePlatformID, BaseURL: srv.URL, AdminSecret: "runtime-secret", TenantIDs: []string{"tenant-a"},
	}}}); err != nil {
		t.Fatalf("save runtime registry: %v", err)
	}
	clearVEDiscoverableCache()
	authn := fakeVEMachineAuth{
		token: "machine-token",
		principals: map[string]*auth.MachinePrincipal{
			"machine-gui": {TenantID: "tenant-a", UserID: "user-gui", MachineID: "machine-gui"},
		},
	}
	discover := doVEMachineJSON(t, VEDiscoverableHandler(settings, authn), http.MethodGet, "/api/ve/discoverable", nil, "machine-gui", "machine-token")
	discovered := decodeEmployees(t, discover)
	if len(discovered) < 2 || discovered[0].ID != onlineHelpEmployeeID || discovered[1].ID != "ve-aaron" {
		t.Fatalf("discoverable order: %+v", idsOf(discovered))
	}
	if discovered[0].OnlineStatus != veOnlineStatusOnline || discovered[0].RuntimeMissing || discovered[0].HistoryRetained {
		t.Fatalf("discoverable help presence: %+v", discovered[0])
	}
	adminList := doTenantAdminJSON(t, VEAdminListHandler(settings, nil), http.MethodGet, "/api/ve/list", "tenant-a", nil)
	listed := decodeEmployees(t, adminList)
	if len(listed) == 0 || listed[0].ID != onlineHelpEmployeeID {
		t.Fatalf("admin list order: %+v", idsOf(listed))
	}
	helpListed := employeeByID(t, listed, onlineHelpEmployeeID)
	otherListed := employeeByID(t, listed, "ve-other-runtime")
	if helpListed.Status != veStatusActive || helpListed.OnlineStatus != veOnlineStatusOnline || helpListed.RuntimeMissing || helpListed.HistoryRetained {
		t.Fatalf("admin help presence: %+v", helpListed)
	}
	if !otherListed.RuntimeMissing || !otherListed.HistoryRetained {
		t.Fatalf("other runtime employee was not marked missing: %+v", otherListed)
	}
	gotAdmin := doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil)
	if gotAdmin.Code != http.StatusOK {
		t.Fatalf("get settings: %d %s", gotAdmin.Code, gotAdmin.Body.String())
	}
	assertNoOnlineHelpSecrets(t, gotAdmin.Body.String())

	disableVEDigitalEmployeeAuthorization(t, settings)
	clearVEDiscoverableCache()
	authOff := doVEMachineJSON(t, VEDiscoverableHandler(settings, authn), http.MethodGet, "/api/ve/discoverable", nil, "machine-gui", "machine-token")
	authOffRows := decodeEmployees(t, authOff)
	if len(authOffRows) != 1 || authOffRows[0].ID != onlineHelpEmployeeID {
		t.Fatalf("auth-off discoverable: %+v", idsOf(authOffRows))
	}
	enableVEDigitalEmployeeAuthorization(t, settings, 5)
	clearVEDiscoverableCache()

	groupSvc := NewGroupDiscussionService()
	session, err := groupSvc.CreateSession("tenant-a", CreateSessionRequest{
		Topic: "help",
		Goal:  "ask maclaw help",
		Participants: []corea2a.Participant{
			{ID: "machine-gui", RoleCode: "initiator"},
			{ID: onlineHelpEmployeeID, RoleCode: "speak"},
		},
		DecisionPolicy: corea2a.PolicyMajority,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	handler := NewGroupDiscussionHandler(groupSvc)
	handler.SetOnlineHelpSystem(settings)
	mux := http.NewServeMux()
	handler.RegisterHubRoutes(mux)
	runtimeMux := http.NewServeMux()
	handler.RegisterRuntimeRoutes(runtimeMux)

	initiate := doVEInitiate(t, settings, groupSvc, authn, "machine-gui", "machine-token")
	code, _ := decodeAPIError(t, initiate)
	if initiate.Code != http.StatusServiceUnavailable || code != "help_tools_not_ready" {
		t.Fatalf("initiate while enabled: %d %s", initiate.Code, initiate.Body.String())
	}
	consultRR := postConsultation(t, mux, session.ID, "tenant-a", map[string]any{
		"id": "m1", "from_id": "machine-gui", "kind": "statement", "content": "how do I open a task",
	})
	code, _ = decodeAPIError(t, consultRR)
	if consultRR.Code != http.StatusServiceUnavailable || code != "help_tools_not_ready" {
		t.Fatalf("message while enabled: %d %s", consultRR.Code, consultRR.Body.String())
	}
	stream := postConsultation(t, mux, session.ID, "tenant-a", map[string]any{
		"id": "m-stream", "from_id": "machine-gui", "kind": "stream_status", "content": "bad",
	})
	code, _ = decodeAPIError(t, stream)
	if stream.Code != http.StatusBadRequest || code != "MESSAGE_REJECTED" || strings.Contains(stream.Body.String(), "online_help_disabled") || strings.Contains(stream.Body.String(), "help_tools_not_ready") {
		t.Fatalf("stream status: %d %s", stream.Code, stream.Body.String())
	}
	runtimeMsg := postRuntimeMessage(t, runtimeMux, session.ID, "tenant-a", map[string]any{
		"from_id": "machine-gui", "kind": "statement", "content": "how do I open a task",
	})
	code, _ = decodeAPIError(t, runtimeMsg)
	if runtimeMsg.Code != http.StatusServiceUnavailable || code != "help_tools_not_ready" {
		t.Fatalf("runtime message while enabled: %d %s", runtimeMsg.Code, runtimeMsg.Body.String())
	}

	disableRR := doTenantAdminJSON(t, PostOnlineHelpDisableHandler(settings, fanout), http.MethodPost, "/api/admin/online-help/disable", "tenant-a", nil)
	var disabled struct {
		Enabled  bool     `json:"enabled"`
		Listed   bool     `json:"listed"`
		Retained []string `json:"retained"`
	}
	if disableRR.Code != http.StatusOK || json.Unmarshal(disableRR.Body.Bytes(), &disabled) != nil || disabled.Enabled || disabled.Listed {
		t.Fatalf("disable: %d %s", disableRR.Code, disableRR.Body.String())
	}
	for _, want := range []string{"ve_row", "mirror", "knowledge", "help_user"} {
		if !onlineHelpContains(disabled.Retained, want) {
			t.Fatalf("retained %v missing %s", disabled.Retained, want)
		}
	}
	clearVEDiscoverableCache()
	afterDisable := doVEMachineJSON(t, VEDiscoverableHandler(settings, authn), http.MethodGet, "/api/ve/discoverable", nil, "machine-gui", "machine-token")
	afterRows := decodeEmployees(t, afterDisable)
	if employeeIDsContain(afterRows, onlineHelpEmployeeID) || !employeeIDsContain(afterRows, "ve-aaron") {
		t.Fatalf("discoverable after disable: %+v", idsOf(afterRows))
	}
	adminAfter := doTenantAdminJSON(t, VEAdminListHandler(settings, nil), http.MethodGet, "/api/ve/list", "tenant-a", nil)
	adminAfterRows := decodeEmployees(t, adminAfter)
	if employeeIDsContain(adminAfterRows, onlineHelpEmployeeID) || !employeeIDsContain(adminAfterRows, "ve-aaron") {
		t.Fatalf("admin list after disable: %+v", idsOf(adminAfterRows))
	}
	kept, ok := helpRegistryRow(settings, "tenant-a")
	if !ok || kept.Status != veStatusActive || kept.Resident || kept.RuntimeMissing {
		t.Fatalf("row after disable: ok=%v %+v", ok, kept)
	}
	lock := doTenantAdminPath(t, VEAdminActionHandler(settings, "disable"), http.MethodPost, "/api/ve/maclaw-help/disable", "tenant-a", onlineHelpEmployeeID, nil)
	code, apiMessage := decodeAPIError(t, lock)
	if lock.Code != http.StatusConflict || code != "ONLINE_HELP_LOCKED" {
		t.Fatalf("disable action: %d code=%s message=%q", lock.Code, code, apiMessage)
	}
	resident := doTenantAdminPath(t, VEAdminResidentHandler(settings), http.MethodPut, "/api/ve/maclaw-help/resident", "tenant-a", onlineHelpEmployeeID, map[string]any{"resident": true})
	code, _ = decodeAPIError(t, resident)
	if resident.Code != http.StatusConflict || code != "ONLINE_HELP_LOCKED" {
		t.Fatalf("resident: %d %s", resident.Code, resident.Body.String())
	}
	kept, _ = helpRegistryRow(settings, "tenant-a")
	if kept.Status != veStatusActive || kept.Resident {
		t.Fatalf("locked actions changed the row: %+v", kept)
	}

	initiateOff := doVEInitiate(t, settings, groupSvc, authn, "machine-gui", "machine-token")
	code, apiMessage = decodeAPIError(t, initiateOff)
	if initiateOff.Code != http.StatusConflict || code != "online_help_disabled" || apiMessage != "联机帮助已关闭" {
		t.Fatalf("initiate while disabled: %d code=%s message=%q body=%s", initiateOff.Code, code, apiMessage, initiateOff.Body.String())
	}
	messageOff := postConsultation(t, mux, session.ID, "tenant-a", map[string]any{
		"id": "m2", "from_id": "machine-gui", "kind": "statement", "content": "still there?",
	})
	code, apiMessage = decodeAPIError(t, messageOff)
	if messageOff.Code != http.StatusConflict || code != "online_help_disabled" || apiMessage != "联机帮助已关闭" {
		t.Fatalf("message while disabled: %d code=%s message=%q body=%s", messageOff.Code, code, apiMessage, messageOff.Body.String())
	}

	again := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, fanout, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	var reused struct {
		Reused     bool   `json:"reused"`
		EmployeeID string `json:"employee_id"`
	}
	if again.Code != http.StatusOK || json.Unmarshal(again.Body.Bytes(), &reused) != nil || !reused.Reused || reused.EmployeeID != onlineHelpEmployeeID {
		t.Fatalf("re-enable: %d %s", again.Code, again.Body.String())
	}
	if loadHelpSettings(settings, "tenant-a").HelpUserID != helpSettings.HelpUserID {
		t.Fatalf("re-enable minted a new help user: %s", loadHelpSettings(settings, "tenant-a").HelpUserID)
	}
	if n := fake.bodiesContaining("maclaw-help+tenant-a@help.invalid"); n != 1 {
		t.Fatalf("tenant-a help user was posted %d times", n)
	}

	seedBotRecord(t, settings, "tenant-b", srv.URL, onlineHelpTestAdminSecret)
	otherTenant := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, fanout, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-b", map[string]any{})
	if otherTenant.Code != http.StatusOK {
		t.Fatalf("tenant-b enable: %d %s", otherTenant.Code, otherTenant.Body.String())
	}
	if n := fake.bodiesContaining("maclaw-help+tenant-b@help.invalid"); n != 1 {
		t.Fatalf("tenant-b help email posts = %d", n)
	}
	if loadHelpSettings(settings, "tenant-b").HelpUserID == "" || loadHelpSettings(settings, "tenant-b").HelpUserID == loadHelpSettings(settings, "tenant-a").HelpUserID {
		t.Fatalf("tenants shared a help user: a=%s b=%s", loadHelpSettings(settings, "tenant-a").HelpUserID, loadHelpSettings(settings, "tenant-b").HelpUserID)
	}
}

func TestOnlineHelpMissingRuntimeReportStaysOnline(t *testing.T) {
	clearVEDiscoverableCache()
	settings := &testSystemSettingsRepo{}
	enableVEDigitalEmployeeAuthorization(t, settings, 2)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/platform/runtime/report" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": []map[string]any{{"employee_id": "someone-else", "runtime_status": "running"}}})
	}))
	t.Cleanup(runtime.Close)
	if err := saveMacLawSrvRuntimeRegistry(context.Background(), settings, macLawSrvRuntimeRegistry{Runtimes: []macLawSrvRuntimeEntry{{
		RuntimeID: maclawSrvRuntimePlatformID, BaseURL: runtime.URL, AdminSecret: "runtime-secret", TenantIDs: []string{"tenant-a"},
	}}}); err != nil {
		t.Fatalf("save runtime registry: %v", err)
	}
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	rawSettings, _ := json.Marshal(onlineHelpSettings{Enabled: true})
	if err := scoped.Set(context.Background(), onlineHelpSettingsKey, string(rawSettings)); err != nil {
		t.Fatalf("seed online help: %v", err)
	}
	if err := saveVERegistry(context.Background(), scoped, digitalEmployeeRegistry{Employees: []digitalEmployeeEntry{
		{
			ID: onlineHelpEmployeeID, EmployeeType: veEmployeeTypeVirtual, PlatformID: maclawSrvRuntimePlatformID,
			PlatformEmployeeID: onlineHelpEmployeeID, Name: botmgmt.OnlineHelpDisplayName, Status: veStatusActive,
			OnlineStatus: veOnlineStatusOffline, AccessPolicy: "public",
		},
		{
			ID: "ve-other-runtime", MachineID: "machine-other", EmployeeType: veEmployeeTypeVirtual,
			PlatformID: maclawSrvRuntimePlatformID, PlatformEmployeeID: "other-runtime", Name: "Other Runtime",
			Status: veStatusActive, OnlineStatus: veOnlineStatusOnline, AccessPolicy: "public",
		},
	}}); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	adminList := doTenantAdminJSON(t, VEAdminListHandler(settings, nil), http.MethodGet, "/api/ve/list", "tenant-a", nil)
	listed := decodeEmployees(t, adminList)
	helpListed := employeeByID(t, listed, onlineHelpEmployeeID)
	otherListed := employeeByID(t, listed, "ve-other-runtime")
	if helpListed.Status != veStatusActive || helpListed.OnlineStatus != veOnlineStatusOnline || helpListed.RuntimeMissing || helpListed.HistoryRetained {
		t.Fatalf("help presence: %+v", helpListed)
	}
	if !otherListed.RuntimeMissing || !otherListed.HistoryRetained || otherListed.Status != veStatusDisabled {
		t.Fatalf("other runtime presence: %+v", otherListed)
	}
	authn := fakeVEMachineAuth{
		token: "machine-token",
		principals: map[string]*auth.MachinePrincipal{
			"machine-gui": {TenantID: "tenant-a", UserID: "user-gui", MachineID: "machine-gui"},
		},
	}
	discover := doVEMachineJSON(t, VEDiscoverableHandler(settings, authn), http.MethodGet, "/api/ve/discoverable", nil, "machine-gui", "machine-token")
	discovered := decodeEmployees(t, discover)
	if len(discovered) != 1 || discovered[0].ID != onlineHelpEmployeeID || discovered[0].OnlineStatus != veOnlineStatusOnline {
		t.Fatalf("discoverable: %+v", discovered)
	}
}

func TestOnlineHelpQuotaDoesNotCountHelp(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	enableVEDigitalEmployeeAuthorization(t, settings, 1)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	if err := saveVERegistry(context.Background(), scoped, digitalEmployeeRegistry{Employees: []digitalEmployeeEntry{
		{ID: onlineHelpEmployeeID, Name: botmgmt.OnlineHelpDisplayName, EmployeeType: veEmployeeTypeVirtual, Status: veStatusActive, OnlineStatus: veOnlineStatusOnline, AccessPolicy: "public"},
		{ID: "pending-1", MachineID: "machine-p1", EmployeeType: veEmployeeTypePhysical, Name: "Pending One", Status: veStatusPending, OnlineStatus: veOnlineStatusOffline},
		{ID: "pending-2", MachineID: "machine-p2", EmployeeType: veEmployeeTypePhysical, Name: "Pending Two", Status: veStatusPending, OnlineStatus: veOnlineStatusOffline},
	}}); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	first := doTenantAdminPath(t, VEAdminActionHandler(settings, "approve"), http.MethodPost, "/api/ve/pending-1/approve", "tenant-a", "pending-1", nil)
	if first.Code != http.StatusOK {
		t.Fatalf("approve first: %d %s", first.Code, first.Body.String())
	}
	reg := loadVERegistry(context.Background(), scoped)
	if countVEActiveForQuota(reg.Employees) != 1 {
		t.Fatalf("quota count = %d employees=%+v", countVEActiveForQuota(reg.Employees), reg.Employees)
	}
	second := doTenantAdminPath(t, VEAdminActionHandler(settings, "approve"), http.MethodPost, "/api/ve/pending-2/approve", "tenant-a", "pending-2", nil)
	code, _ := decodeAPIError(t, second)
	if second.Code != http.StatusConflict || code != "VE_QUOTA_EXCEEDED" {
		t.Fatalf("approve second: %d %s", second.Code, second.Body.String())
	}
}

func TestOnlineHelpForceDeleteStaysLocked(t *testing.T) {
	st, admins, cleanup := newVEAdminForceDeleteTestServices(t)
	defer cleanup()
	ctx := context.Background()
	if _, err := admins.CreateTenantAdmin(ctx, "tenant-a", "tenant-admin", "correct-password", "tenant-admin@example.com", "Tenant Admin", "tenant_admin"); err != nil {
		t.Fatalf("create tenant admin: %v", err)
	}
	tenantSystem := scopedSystemSettingsForTenant("tenant-a", st.System)
	if err := saveVERegistry(ctx, tenantSystem, digitalEmployeeRegistry{Employees: []digitalEmployeeEntry{{
		ID: onlineHelpEmployeeID, Name: botmgmt.OnlineHelpDisplayName, EmployeeType: veEmployeeTypeVirtual,
		Status: veStatusActive, OnlineStatus: veOnlineStatusOnline, AccessPolicy: "public",
	}}}); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/ve/maclaw-help/force-delete", strings.NewReader(`{"admin_password":"correct-password"}`))
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{
		ID: "admin-tenant", Username: "tenant-admin", Scope: "tenant", TenantID: "tenant-a",
	}))
	req.SetPathValue("id", onlineHelpEmployeeID)
	rec := httptest.NewRecorder()
	VEAdminForceDeleteHandler(st.System, NewGroupDiscussionService(), admins).ServeHTTP(rec, req)
	code, _ := decodeAPIError(t, rec)
	if rec.Code != http.StatusConflict || code != "ONLINE_HELP_LOCKED" {
		t.Fatalf("force delete: %d %s", rec.Code, rec.Body.String())
	}
	reg := loadVERegistry(ctx, tenantSystem)
	if idx := reg.findByID(onlineHelpEmployeeID); idx < 0 || reg.Employees[idx].Status != veStatusActive {
		t.Fatalf("force delete changed the row: %+v", reg.Employees)
	}
}

func TestOnlineHelpServiceGroup(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	_, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)

	get := doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil)
	var view struct {
		ServiceGroupID string `json:"service_group_id"`
		ToolsReady     bool   `json:"tools_ready"`
		MaclawsrvReady bool   `json:"maclawsrv_ready"`
		GitURL         string `json:"git_url"`
		GitBranch      string `json:"git_branch"`
	}
	if get.Code != http.StatusOK || json.Unmarshal(get.Body.Bytes(), &view) != nil {
		t.Fatalf("get: %d %s", get.Code, get.Body.String())
	}
	if view.ServiceGroupID != "system-free" || view.ToolsReady || !view.MaclawsrvReady {
		t.Fatalf("default view: %+v", view)
	}
	if view.GitURL != "https://github.com/RapidAI/MaClaw.git" || view.GitBranch != "main" {
		t.Fatalf("default git: %+v", view)
	}
	assertNoOnlineHelpSecrets(t, get.Body.String())

	unknown := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "missing-group",
	})
	code, _ := decodeAPIError(t, unknown)
	if unknown.Code != http.StatusBadRequest || code != "INVALID_SERVICE_GROUP" {
		t.Fatalf("unknown group: %d %s", unknown.Code, unknown.Body.String())
	}

	for _, raw := range []string{"ve-service", ""} {
		reset := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
			"description":      "how to open a task",
			"git_url":          "https://github.com/nicedoc/maclaw",
			"git_branch":       "main",
			"service_group_id": raw,
		})
		var saved struct {
			ServiceGroupID string `json:"service_group_id"`
		}
		if reset.Code != http.StatusOK || json.Unmarshal(reset.Body.Bytes(), &saved) != nil || saved.ServiceGroupID != "system-free" {
			t.Fatalf("reset %q: %d %s", raw, reset.Code, reset.Body.String())
		}
	}
	if loadHelpSettings(settings, "tenant-a").ServiceGroupID != "system-free" {
		t.Fatalf("stored group: %+v", loadHelpSettings(settings, "tenant-a"))
	}

	registry := `{"model_service_groups":[{"id":"ops-pro","name":"Ops"}]}`
	if err := scoped.Set(context.Background(), "llm_service_registry", registry); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	chosen := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "ops-pro",
	})
	var chosenView struct {
		ServiceGroupID string `json:"service_group_id"`
	}
	if chosen.Code != http.StatusOK || json.Unmarshal(chosen.Body.Bytes(), &chosenView) != nil || chosenView.ServiceGroupID != "ops-pro" {
		t.Fatalf("choose group: %d %s", chosen.Code, chosen.Body.String())
	}
	if loadHelpSettings(settings, "tenant-a").ServiceGroupID != "ops-pro" {
		t.Fatalf("stored chosen group: %+v", loadHelpSettings(settings, "tenant-a"))
	}
	assertNoOnlineHelpSecrets(t, chosen.Body.String())
}

func TestOnlineHelpTenantSaveWritesDisplayName(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	_, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	put := func(body map[string]any) *httptest.ResponseRecorder {
		return doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", body)
	}

	// A blank stored name resolves to the default in the view.
	get := doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil)
	var def struct {
		DisplayName string `json:"display_name"`
	}
	if get.Code != http.StatusOK || json.Unmarshal(get.Body.Bytes(), &def) != nil || def.DisplayName != botmgmt.OnlineHelpDisplayName {
		t.Fatalf("default view: %d %s %+v", get.Code, get.Body.String(), def)
	}

	saved := put(map[string]any{"display_name": "  技术支持小助手  ", "description": "help desk"})
	var savedView struct {
		DisplayName string `json:"display_name"`
	}
	if saved.Code != http.StatusOK || json.Unmarshal(saved.Body.Bytes(), &savedView) != nil || savedView.DisplayName != "技术支持小助手" {
		t.Fatalf("save name: %d %s %+v", saved.Code, saved.Body.String(), savedView)
	}
	if got := loadHelpSettings(settings, "tenant-a"); got.DisplayName != "技术支持小助手" {
		t.Fatalf("stored name: %+v", got)
	}

	// An older client that does not send the field keeps the stored name.
	legacy := put(map[string]any{"description": "help desk again"})
	var legacyView struct {
		DisplayName string `json:"display_name"`
	}
	if legacy.Code != http.StatusOK || json.Unmarshal(legacy.Body.Bytes(), &legacyView) != nil || legacyView.DisplayName != "技术支持小助手" {
		t.Fatalf("legacy save kept name: %d %s %+v", legacy.Code, legacy.Body.String(), legacyView)
	}
	if got := loadHelpSettings(settings, "tenant-a"); got.DisplayName != "技术支持小助手" {
		t.Fatalf("legacy save changed stored name: %+v", got)
	}

	// An explicit empty string resets the public name to the default.
	reset := put(map[string]any{"display_name": "", "description": "help desk"})
	var resetView struct {
		DisplayName string `json:"display_name"`
	}
	if reset.Code != http.StatusOK || json.Unmarshal(reset.Body.Bytes(), &resetView) != nil || resetView.DisplayName != botmgmt.OnlineHelpDisplayName {
		t.Fatalf("reset name: %d %s %+v", reset.Code, reset.Body.String(), resetView)
	}
	if got := loadHelpSettings(settings, "tenant-a"); got.DisplayName != "" {
		t.Fatalf("reset stored name: %+v", got)
	}

	// A too-long name is refused before anything is written.
	long := strings.Repeat("名", botmgmt.OnlineHelpDisplayNameMaxRunes+1)
	rejected := put(map[string]any{"display_name": long})
	code, _ := decodeAPIError(t, rejected)
	if rejected.Code != http.StatusBadRequest || code != "INVALID_DISPLAY_NAME" {
		t.Fatalf("long name: %d %s", rejected.Code, rejected.Body.String())
	}
	assertNoOnlineHelpSecrets(t, saved.Body.String())
}

func TestOnlineHelpRelockCarriesCustomDisplayName(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	_, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	// An existing help row makes the tenant PUT relock and push the update.
	registry := digitalEmployeeRegistry{Employees: []digitalEmployeeEntry{{ID: onlineHelpEmployeeID, EmployeeType: veEmployeeTypeVirtual, Status: veStatusActive, Name: botmgmt.OnlineHelpDisplayName}}}
	if err := saveVERegistry(context.Background(), scoped, registry); err != nil {
		t.Fatal(err)
	}
	stored := loadHelpSettings(settings, "tenant-a")
	stored.DisplayName = "客服帮手"
	stored.Description = "answers questions"
	stored.touch(onlineHelpTouchDisplayName | onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &stored); err != nil {
		t.Fatal(err)
	}

	saved := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"display_name": "客服帮手",
		"description":  "answers questions",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	row, ok := helpRegistryRow(settings, "tenant-a")
	if !ok {
		t.Fatal("help row vanished")
	}
	if row.Name != "客服帮手" || row.SkillDescription != "answers questions" {
		t.Fatalf("help row identity = %+v", row)
	}

	// Resetting the name relocks the row back onto the default.
	reset := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"display_name": "",
		"description":  "answers questions",
	})
	if reset.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", reset.Code, reset.Body.String())
	}
	row, _ = helpRegistryRow(settings, "tenant-a")
	if row.Name != botmgmt.OnlineHelpDisplayName {
		t.Fatalf("reset row name = %q", row.Name)
	}
}

// The tenant page loads its identity form from this GET, so a MaClawSrv
// outage must not hide the stored settings: they degrade into the view the
// same way the gate errors do.
func TestOnlineHelpGetDegradesWhenServerIsDown(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	stored := loadHelpSettings(settings, "tenant-a")
	stored.DisplayName = "客服帮手"
	stored.Description = "answers questions"
	stored.touch(onlineHelpTouchDisplayName | onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &stored); err != nil {
		t.Fatal(err)
	}

	got := doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil)
	if got.Code != http.StatusOK {
		t.Fatalf("outage must degrade, not fail: %d %s", got.Code, got.Body.String())
	}
	var view struct {
		DisplayName    string `json:"display_name"`
		Description    string `json:"description"`
		MaclawsrvReady bool   `json:"maclawsrv_ready"`
		Message        string `json:"message"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.DisplayName != "客服帮手" || view.Description != "answers questions" {
		t.Fatalf("stored identity missing during outage: %+v", view)
	}
	if view.MaclawsrvReady || view.Message == "" {
		t.Fatalf("outage not reported in the view: %+v", view)
	}
	assertNoOnlineHelpSecrets(t, got.Body.String())
}

type helpFakeCall struct {
	Method string
	Path   string
	Body   string
	Bearer string
	Admin  string
}

type helpFakeUser struct {
	ID    string
	Email string
	Name  string
}

type helpFake struct {
	failProbe     bool
	missSchedule  bool
	scheduleArmed bool
	failSkipSync  bool
	// pendingSync makes the sync POST answer sync_pending, the way MaClawSrv
	// answers while a first clone still runs detached.
	pendingSync bool
	// scheduleGETAnswer, when set, replaces the schedule GET answer so a test
	// can script MaClawSrv's live mirror status.
	scheduleGETAnswer string
	mu                sync.Mutex
	calls             []helpFakeCall
	users             map[string]helpFakeUser
	instances         map[string]string
	configs           map[string]string
	keyOwner          map[string]string
	userN             int
	credN             int
	instN             int
}

func newHelpFake(t *testing.T, failProbe bool) (*helpFake, *httptest.Server) {
	t.Helper()
	fake := &helpFake{
		failProbe: failProbe,
		users:     map[string]helpFakeUser{},
		instances: map[string]string{},
		configs:   map[string]string{},
		keyOwner:  map[string]string{},
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return fake, srv
}

func (f *helpFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	authz := r.Header.Get("Authorization")
	bearer := ""
	if strings.HasPrefix(authz, "Bearer ") {
		bearer = strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	}
	call := helpFakeCall{
		Method: r.Method,
		Path:   r.URL.Path,
		Body:   string(raw),
		Bearer: bearer,
		Admin:  r.Header.Get("X-MaClaw-Admin-Secret"),
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	status, payload := f.answerLocked(r, call)
	f.mu.Unlock()
	if len(payload) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func (f *helpFake) answerLocked(r *http.Request, call helpFakeCall) (int, []byte) {
	path := r.URL.Path
	if f.failProbe && r.Method == http.MethodGet && path == "/api/v1/admin/tenants" {
		return http.StatusInternalServerError, []byte(`{"error":"probe refused"}`)
	}
	switch {
	case r.Method == http.MethodGet && path == "/api/v1/admin/tenants":
		return http.StatusOK, []byte(`{"items":[{"id":"srv-1"}]}`)
	case r.Method == http.MethodGet && path == "/api/v1/me":
		return http.StatusOK, []byte(`{"tenant_id":"srv-1"}`)
	case r.Method == http.MethodPost && path == "/api/v1/auth/token":
		var in struct {
			APIKey string `json:"api_key"`
		}
		_ = json.Unmarshal([]byte(call.Body), &in)
		userID := f.keyOwner[in.APIKey]
		if userID == "" {
			return http.StatusUnauthorized, []byte(`{"error":"bad key"}`)
		}
		return http.StatusOK, []byte(`{"access_token":"tok-` + userID + `","principal":{"user_id":"` + userID + `"}}`)
	case r.Method == http.MethodGet && path == "/api/v1/instances":
		return http.StatusOK, []byte(`{"items":[]}`)
	case r.Method == http.MethodPost && path == "/api/v1/instances":
		f.instN++
		id := "inst-" + itoa(f.instN)
		f.instances[id] = call.Body
		return http.StatusOK, []byte(`{"id":"` + id + `"}`)
	case strings.HasPrefix(path, "/api/v1/instances/"):
		id := strings.TrimPrefix(path, "/api/v1/instances/")
		if _, ok := f.instances[id]; !ok {
			return http.StatusNotFound, nil
		}
		return http.StatusOK, []byte(`{"id":"` + id + `"}`)
	case r.Method == http.MethodGet && path == "/api/v1/admin/help-source/ready":
		return http.StatusNotFound, nil
	case r.Method == http.MethodGet && path == "/api/v1/knowledge/sources":
		return http.StatusOK, []byte(`{"sources":[]}`)
	case path == "/api/v1/admin/help-source/shared" || strings.HasPrefix(path, "/api/v1/admin/help-source/shared/") || strings.HasPrefix(path, "/api/v1/admin/help-source/schedules/"):
		if r.Method == http.MethodDelete {
			return http.StatusOK, []byte(`{}`)
		}
		if r.Method == http.MethodGet && f.scheduleGETAnswer != "" {
			return http.StatusOK, []byte(f.scheduleGETAnswer)
		}
		// A sync refreshes the schedule before it fetches. On a moved server
		// that put still names the previous instance, and it must not arm the
		// missing schedule or the following sync would look successful.
		if r.Method == http.MethodPut {
			var in struct {
				InstanceID string `json:"instance_id"`
			}
			_ = json.Unmarshal([]byte(call.Body), &in)
			if id := strings.TrimSpace(in.InstanceID); id != "" {
				if _, ok := f.instances[id]; !ok {
					return http.StatusNotFound, []byte(`{"error":"instance not found"}`)
				}
			}
			if f.failSkipSync && strings.Contains(call.Body, `"sync":false`) {
				return http.StatusBadGateway, []byte(`{"error":"schedule write failed"}`)
			}
		}
		if f.missSchedule && !f.scheduleArmed && (r.Method == http.MethodGet || (r.Method == http.MethodPost && strings.HasSuffix(path, "/sync"))) {
			return http.StatusNotFound, []byte(`{"error":"schedule not found"}`)
		}
		if f.pendingSync && (r.Method == http.MethodGet || (r.Method == http.MethodPost && strings.HasSuffix(path, "/sync"))) {
			return http.StatusOK, []byte(`{"ok":false,"mirror_ready":false,"sync_pending":true,"last_error":""}`)
		}
		if f.missSchedule && r.Method == http.MethodPut {
			f.scheduleArmed = true
			return http.StatusOK, []byte(`{"ok":true,"mirror_ready":true,"sync_pending":false,"last_success_revision":"rev-rebind","last_sync_at":"2026-12-02T00:00:00Z"}`)
		}
		return http.StatusOK, []byte(`{"ok":true,"mirror_ready":false,"sync_pending":false}`)
	case r.Method == http.MethodGet && path == "/api/platform/runtime/report":
		return http.StatusOK, []byte(`{"users":[{"employee_id":"someone-else","runtime_status":"running"}]}`)
	}
	const prefix = "/api/v1/admin/tenants/"
	if strings.HasPrefix(path, prefix) {
		parts := strings.Split(strings.Trim(strings.TrimPrefix(path, prefix), "/"), "/")
		if len(parts) >= 2 && parts[1] == "users" {
			return f.answerUsersLocked(r, call, parts)
		}
	}
	return http.StatusNotFound, nil
}

func (f *helpFake) answerUsersLocked(r *http.Request, call helpFakeCall, parts []string) (int, []byte) {
	switch {
	case r.Method == http.MethodGet && len(parts) == 2:
		email := r.URL.Query().Get("email")
		items := make([]map[string]string, 0)
		for _, user := range f.users {
			if email == "" || user.Email == email {
				items = append(items, map[string]string{"id": user.ID})
			}
		}
		raw, _ := json.Marshal(map[string]any{"items": items})
		return http.StatusOK, raw
	case r.Method == http.MethodPost && len(parts) == 2:
		var in struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		}
		_ = json.Unmarshal([]byte(call.Body), &in)
		f.userN++
		id := "user-" + itoa(f.userN)
		f.users[id] = helpFakeUser{ID: id, Email: in.Email, Name: in.Name}
		return http.StatusOK, []byte(`{"id":"` + id + `"}`)
	case r.Method == http.MethodGet && len(parts) == 3:
		user, ok := f.users[parts[2]]
		if !ok {
			return http.StatusNotFound, nil
		}
		return http.StatusOK, []byte(`{"id":"` + user.ID + `","email":"` + user.Email + `"}`)
	case len(parts) == 4 && parts[3] == "config":
		id := parts[2]
		if r.Method == http.MethodGet {
			raw := f.configs[id]
			if raw == "" {
				raw = `{"app_config":{}}`
			}
			return http.StatusOK, []byte(raw)
		}
		if r.Method == http.MethodPut {
			if f.configs == nil {
				f.configs = map[string]string{}
			}
			f.configs[id] = call.Body
			return http.StatusOK, []byte(`{"app_config":{}}`)
		}
		return http.StatusMethodNotAllowed, nil
	case r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "credentials":
		user, ok := f.users[parts[2]]
		if !ok {
			return http.StatusNotFound, nil
		}
		f.credN++
		key := "k-" + user.ID + "-" + itoa(f.credN)
		secret := "s-" + user.ID + "-" + itoa(f.credN)
		f.keyOwner[key] = user.ID
		raw, _ := json.Marshal(map[string]string{"id": "cred-" + key, "api_key": key, "api_secret": secret})
		return http.StatusOK, raw
	default:
		return http.StatusNotFound, nil
	}
}

func (f *helpFake) bodiesContaining(fragment string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if strings.Contains(call.Body, fragment) {
			n++
		}
	}
	return n
}

func (f *helpFake) instanceCreates() []helpFakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]helpFakeCall, 0)
	for _, call := range f.calls {
		if call.Method == http.MethodPost && call.Path == "/api/v1/instances" {
			out = append(out, call)
		}
	}
	return out
}

func itoa(n int) string {
	return strings.TrimPrefix(strings.ReplaceAll(jsonNumber(n), ",", ""), "+")
}

func jsonNumber(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

type onlineHelpFanoutEvent struct {
	tenantID string
	msg      map[string]any
}

type onlineHelpFanout struct {
	mu     sync.Mutex
	events []onlineHelpFanoutEvent
	sent   []string
}

func (f *onlineHelpFanout) SendToMachine(machineID string, msg any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, machineID)
	_ = msg
	return nil
}

func (f *onlineHelpFanout) FanoutControlEvent(tenantID string, msg any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	mapped, _ := msg.(map[string]any)
	f.events = append(f.events, onlineHelpFanoutEvent{tenantID: tenantID, msg: mapped})
	return nil
}

func (f *onlineHelpFanout) sawTenant(tenantID, eventType string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, event := range f.events {
		if event.tenantID == tenantID && event.msg["type"] == eventType {
			return true
		}
	}
	return false
}

func zeroOnlineHelpSyncWait(t *testing.T) {
	t.Helper()
	previous := onlineHelpSyncWait
	onlineHelpSyncWait = 0
	t.Cleanup(func() { onlineHelpSyncWait = previous })
}

func seedBotRecord(t *testing.T, settings *testSystemSettingsRepo, tenantID, baseURL, secret string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"base_url": baseURL, "admin_secret": secret, "bots": []any{}})
	if err != nil {
		t.Fatalf("marshal bot record: %v", err)
	}
	key := "bot_management"
	if tenantID != "" && tenantID != store.DefaultTenantID {
		key = "tenant:" + tenantID + ":" + key
	}
	if err := settings.Set(context.Background(), key, string(raw)); err != nil {
		t.Fatalf("seed bot record: %v", err)
	}
}

func loadHelpSettings(settings *testSystemSettingsRepo, tenantID string) onlineHelpSettings {
	return loadOnlineHelpSettings(context.Background(), scopedSystemSettingsForTenant(tenantID, settings))
}

func helpRegistryRow(settings *testSystemSettingsRepo, tenantID string) (digitalEmployeeEntry, bool) {
	reg := loadVERegistry(context.Background(), scopedSystemSettingsForTenant(tenantID, settings))
	idx := reg.findByID(onlineHelpEmployeeID)
	if idx < 0 {
		return digitalEmployeeEntry{}, false
	}
	return reg.Employees[idx], true
}

func doTenantAdminJSON(t *testing.T, handler http.Handler, method, target, tenantID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return doTenantAdminPath(t, handler, method, target, tenantID, "", body)
}

func doTenantAdminPath(t *testing.T, handler http.Handler, method, target, tenantID, id string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(tenantAdminContext(req.Context(), tenantID))
	if id != "" {
		req.SetPathValue("id", id)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func doVEInitiate(t *testing.T, settings *testSystemSettingsRepo, groupSvc *GroupDiscussionService, authn fakeVEMachineAuth, machineID, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/ve/"+onlineHelpEmployeeID+"/initiate", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Machine-ID", machineID)
	req.Header.Set("Authorization", "Bearer "+token)
	req.SetPathValue("id", onlineHelpEmployeeID)
	rr := httptest.NewRecorder()
	VEInitiateHandler(settings, groupSvc, authn).ServeHTTP(rr, req)
	return rr
}

func postConsultation(t *testing.T, handler http.Handler, sessionID, tenantID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/a2a/consultations/"+sessionID+"/messages", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(WithRequestTenant(req.Context(), tenantID))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func postRuntimeMessage(t *testing.T, handler http.Handler, sessionID, tenantID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal runtime message: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/runtime/a2a/sessions/"+sessionID+"/messages", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(WithRequestTenant(req.Context(), tenantID))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func decodeAPIError(t *testing.T, rr *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error: %v body=%s", err, rr.Body.String())
	}
	return body.Code, body.Message
}

func decodeEmployees(t *testing.T, rr *httptest.ResponseRecorder) []digitalEmployeeEntry {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rr.Code, rr.Body.String())
	}
	var body struct {
		Employees []digitalEmployeeEntry `json:"employees"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode employees: %v body=%s", err, rr.Body.String())
	}
	return body.Employees
}

func employeeByID(t *testing.T, employees []digitalEmployeeEntry, id string) digitalEmployeeEntry {
	t.Helper()
	for _, entry := range employees {
		if entry.ID == id {
			return entry
		}
	}
	t.Fatalf("missing employee %s in %+v", id, idsOf(employees))
	return digitalEmployeeEntry{}
}

func idsOf(employees []digitalEmployeeEntry) []string {
	ids := make([]string, 0, len(employees))
	for _, entry := range employees {
		ids = append(ids, entry.ID)
	}
	return ids
}

func employeeIDsContain(employees []digitalEmployeeEntry, id string) bool {
	for _, entry := range employees {
		if entry.ID == id {
			return true
		}
	}
	return false
}

func onlineHelpContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestOnlineHelpEnablePushesSystemFreeLLM(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	const token = "sk-help-system-free"
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, tenantID, groupID string) (string, string, string, error) {
		if tenantID != "tenant-a" || groupID != "system-free" {
			t.Fatalf("issuer tenant=%s group=%s", tenantID, groupID)
		}
		return "https://hub.example/api/llm/v1", token, "llmk-free", nil
	}
	rr := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, issuer), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if rr.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), token) {
		t.Fatalf("enable response contains the llm key")
	}
	body := fake.configPutBody()
	for _, want := range []string{token, "https://hub.example/api/llm/v1", `"is_hub_service":true`, `"model":"auto"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("config body missing %s: %s", want, body)
		}
	}
	get := doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil)
	if strings.Contains(get.Body.String(), token) || strings.Contains(get.Body.String(), "llmk-free") {
		t.Fatalf("admin get contains the llm credential: %s", get.Body.String())
	}
}

func TestOnlineHelpSyncKeepsLLMBindError(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	_, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	seed := onlineHelpSettings{Description: "kept"}
	seed.touch(onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &seed); err != nil {
		t.Fatalf("seed description: %v", err)
	}
	issuer := func(context.Context, store.SystemSettingsRepository, string, string) (string, string, string, error) {
		return "", "", "", errors.New("no public url")
	}
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, issuer), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	synced := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, nil), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	var reported struct {
		LastError string `json:"last_error"`
	}
	if json.Unmarshal(synced.Body.Bytes(), &reported) != nil || reported.LastError != onlineHelpLLMApplyError {
		t.Fatalf("sync response: %s", synced.Body.String())
	}
	got := loadHelpSettings(settings, "tenant-a")
	if got.LastError != onlineHelpLLMApplyError || got.Description != "kept" || !got.Enabled {
		t.Fatalf("sync stored: %+v", got)
	}
	got.LastError = "git fetch failed"
	got.touch(onlineHelpTouchLastError)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &got); err != nil {
		t.Fatalf("seed sync error: %v", err)
	}
	cleared := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, nil), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if cleared.Code != http.StatusOK {
		t.Fatalf("clearing sync: %d %s", cleared.Code, cleared.Body.String())
	}
	got = loadHelpSettings(settings, "tenant-a")
	if got.LastError != "" || got.Description != "kept" {
		t.Fatalf("success left the mirror error: %+v", got)
	}
}

// TestOnlineHelpSyncReportsPendingWhileFetchRuns pins the accepted answer for
// a sync MaClawSrv is still running: ok:true with sync_pending, never
// mirror_sync_failed — a healthy first clone must not read as broken.
func TestOnlineHelpSyncReportsPendingWhileFetchRuns(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	fake.mu.Lock()
	fake.pendingSync = true
	fake.mu.Unlock()

	synced := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, nil), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	var reported struct {
		OK          bool   `json:"ok"`
		SyncPending bool   `json:"sync_pending"`
		Code        string `json:"code"`
		LastError   string `json:"last_error"`
	}
	if json.Unmarshal(synced.Body.Bytes(), &reported) != nil {
		t.Fatalf("decode sync: %s", synced.Body.String())
	}
	if !reported.OK || !reported.SyncPending || reported.Code != "" || reported.LastError != "" {
		t.Fatalf("pending sync response: %s", synced.Body.String())
	}
	assertNoOnlineHelpSecrets(t, synced.Body.String())
}

// TestOnlineHelpViewMergesLiveMirrorState pins the settings GET overlay: a
// detached sync that finished (or started, or failed) after the last admin
// action must show on the page instead of a stale stored row.
func TestOnlineHelpViewMergesLiveMirrorState(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	type viewRow struct {
		MirrorReady bool   `json:"mirror_ready"`
		SyncPending bool   `json:"sync_pending"`
		LastError   string `json:"last_error"`
		LastSyncAt  string `json:"last_sync_at"`
		Revision    string `json:"last_success_revision"`
	}
	decode := func(t *testing.T, rr *httptest.ResponseRecorder) viewRow {
		t.Helper()
		var view viewRow
		if json.Unmarshal(rr.Body.Bytes(), &view) != nil {
			t.Fatalf("decode view: %s", rr.Body.String())
		}
		return view
	}

	fake.mu.Lock()
	fake.scheduleGETAnswer = `{"ok":true,"mirror_ready":true,"sync_pending":false,"last_success_revision":"rev-live","last_sync_at":"2026-12-03T00:00:00Z"}`
	fake.mu.Unlock()
	view := decode(t, doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil))
	if !view.MirrorReady || view.SyncPending || view.LastError != "" {
		t.Fatalf("finished live sync did not clear the view: %+v", view)
	}
	if view.LastSyncAt != "2026-12-03T00:00:00Z" || view.Revision != "rev-live" {
		t.Fatalf("live stamp and revision did not reach the view: %+v", view)
	}

	fake.mu.Lock()
	fake.scheduleGETAnswer = `{"ok":false,"mirror_ready":false,"sync_pending":true,"last_error":""}`
	fake.mu.Unlock()
	view = decode(t, doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil))
	if !view.SyncPending {
		t.Fatalf("running live sync did not reach the view: %+v", view)
	}

	failedStored := loadHelpSettings(settings, "tenant-a")
	failedStored.MirrorReady = true
	failedStored.touch(onlineHelpTouchMirrorReady)
	if err := saveOnlineHelpSettings(context.Background(), scopedSystemSettingsForTenant("tenant-a", settings), &failedStored); err != nil {
		t.Fatalf("seed published row: %v", err)
	}
	fake.mu.Lock()
	fake.scheduleGETAnswer = `{"ok":false,"mirror_ready":false,"sync_pending":false,"last_error":"git fetch failed"}`
	fake.mu.Unlock()
	view = decode(t, doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil))
	if view.MirrorReady || view.LastError != "git fetch failed" {
		t.Fatalf("live failure did not reach the view: %+v", view)
	}

	// The LLM-bind sentence is not a sync failure: a finished mirror keeps it.
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	stored := loadHelpSettings(settings, "tenant-a")
	stored.LastError = onlineHelpLLMApplyError
	stored.touch(onlineHelpTouchLastError)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &stored); err != nil {
		t.Fatalf("seed llm error: %v", err)
	}
	fake.mu.Lock()
	fake.scheduleGETAnswer = `{"ok":true,"mirror_ready":true,"sync_pending":false,"last_success_revision":"rev-live"}`
	fake.mu.Unlock()
	view = decode(t, doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil))
	if !view.MirrorReady || view.LastError != onlineHelpLLMApplyError {
		t.Fatalf("llm bind sentence was cleared by a live sync: %+v", view)
	}
}

func TestOnlineHelpEnableKeepsWorkingWhenLLMIssuerFails(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	_, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	issuer := func(context.Context, store.SystemSettingsRepository, string, string) (string, string, string, error) {
		return "", "", "", errors.New("no public url")
	}
	rr := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, issuer), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if rr.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", rr.Code, rr.Body.String())
	}
	var view struct {
		Enabled bool `json:"enabled"`
	}
	if json.Unmarshal(rr.Body.Bytes(), &view) != nil || !view.Enabled {
		t.Fatalf("enabled body: %s", rr.Body.String())
	}
	var reported struct {
		LastError string `json:"last_error"`
	}
	if json.Unmarshal(rr.Body.Bytes(), &reported) != nil || reported.LastError != onlineHelpLLMApplyError {
		t.Fatalf("enable last_error: %s", rr.Body.String())
	}
}

func TestOnlineHelpServiceGroupSwitchPushesLLM(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	if err := scoped.Set(context.Background(), "llm_service_registry", `{"model_service_groups":[{"id":"ops-pro","name":"Ops"},{"id":"ops-other","name":"Other"}]}`); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	tokens := map[string]string{"system-free": "sk-help-free", "ops-pro": "sk-help-ops", "ops-other": "sk-help-other"}
	failGroup := ""
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, _, groupID string) (string, string, string, error) {
		if groupID == failGroup {
			return "", "", "", errors.New("issuer down")
		}
		token := tokens[groupID]
		if token == "" {
			t.Fatalf("unexpected group %s", groupID)
		}
		return "https://hub.example/api/llm/v1", token, "llmk-" + groupID, nil
	}
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, issuer), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	chosen := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, issuer), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "ops-pro",
	})
	if chosen.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", chosen.Code, chosen.Body.String())
	}
	if !strings.Contains(fake.configPutBody(), "sk-help-ops") {
		t.Fatalf("switched config: %s", fake.configPutBody())
	}
	if strings.Contains(chosen.Body.String(), "sk-help-ops") {
		t.Fatalf("switch response contains the llm key")
	}
	if loadHelpSettings(settings, "tenant-a").ServiceGroupID != "ops-pro" {
		t.Fatalf("stored group: %+v", loadHelpSettings(settings, "tenant-a"))
	}
	failGroup = "ops-other"
	failed := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, issuer), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "ops-other",
	})
	code, _ := decodeAPIError(t, failed)
	if failed.Code != http.StatusBadGateway || code != "MACLAWSRV_REQUEST_FAILED" {
		t.Fatalf("failed switch: %d %s", failed.Code, failed.Body.String())
	}
	if strings.Contains(failed.Body.String(), "sk-help") {
		t.Fatalf("failed switch contains a key: %s", failed.Body.String())
	}
	if loadHelpSettings(settings, "tenant-a").ServiceGroupID != "ops-pro" {
		t.Fatalf("failed switch stored group: %+v", loadHelpSettings(settings, "tenant-a"))
	}
}

func TestOnlineHelpIssueServiceGroupKeyMintsSystemFree(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	endpoint, token, id, err := issueOnlineHelpServiceGroupKey(context.Background(), nil, settings, settings, "tenant-a", "", "https://hub.example/api/llm/v1")
	if err != nil {
		t.Fatalf("mint system-free: %v", err)
	}
	if endpoint != "https://hub.example/api/llm/v1" || !strings.HasPrefix(token, "sk-llmg-") || id == "" {
		t.Fatalf("mint result endpoint=%q id=%q prefix=%t", endpoint, id, strings.HasPrefix(token, "sk-llmg-"))
	}
	if _, _, _, err := issueOnlineHelpServiceGroupKey(context.Background(), nil, settings, settings, "tenant-a", "missing-group", endpoint); err == nil {
		t.Fatal("missing group was minted")
	}
	raw, err := settings.Get(context.Background(), llmEndpointAPIKeysKey)
	if err != nil || strings.Contains(raw, token) {
		t.Fatalf("stored keys contain the raw token or could not be read: %v", err)
	}
}

func TestOnlineHelpSaveRetriesFailedLLMBind(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	calls := 0
	fail := true
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, _, groupID string) (string, string, string, error) {
		calls++
		if groupID != "system-free" {
			t.Fatalf("issuer group = %s", groupID)
		}
		if fail {
			return "", "", "", errors.New("no public url")
		}
		return "https://hub.example/api/llm/v1", "sk-help-retry", "llmk-retry", nil
	}
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, issuer), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK || fake.configPutBody() != "" {
		t.Fatalf("enable: %d config=%s body=%s", enable.Code, fake.configPutBody(), enable.Body.String())
	}
	fail = false
	saved := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, issuer), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "system-free",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	if !strings.Contains(fake.configPutBody(), "sk-help-retry") {
		t.Fatalf("retried config: %s", fake.configPutBody())
	}
	if calls != 2 {
		t.Fatalf("issuer calls = %d, want 2", calls)
	}
	var view struct {
		LastError string `json:"last_error"`
	}
	if json.Unmarshal(saved.Body.Bytes(), &view) != nil || view.LastError != "" {
		t.Fatalf("cleared last_error: %s", saved.Body.String())
	}
	before := calls
	again := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, issuer), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "SYSTEM-FREE",
	})
	if again.Code != http.StatusOK || calls != before {
		t.Fatalf("repeat save calls=%d status=%d body=%s", calls, again.Code, again.Body.String())
	}
	if loadHelpSettings(settings, "tenant-a").ServiceGroupID != "system-free" {
		t.Fatalf("stored group: %+v", loadHelpSettings(settings, "tenant-a"))
	}
}

type onlineHelpFailSetRepo struct {
	base              store.SystemSettingsRepository
	failValueContains string
}

func (r onlineHelpFailSetRepo) Set(ctx context.Context, key, valueJSON string) error {
	if r.failValueContains != "" && strings.Contains(key, onlineHelpLLMCredentialKey) && strings.Contains(valueJSON, r.failValueContains) {
		return errors.New("credential save failed")
	}
	return r.base.Set(ctx, key, valueJSON)
}

func (r onlineHelpFailSetRepo) Get(ctx context.Context, key string) (string, error) {
	return r.base.Get(ctx, key)
}

func TestOnlineHelpGroupSwitchKeepsPreviousKeyWhenCredentialSaveFails(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	if err := scoped.Set(context.Background(), "llm_service_registry", `{"model_service_groups":[{"id":"ops-pro","name":"Ops"}]}`); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, _, groupID string) (string, string, string, error) {
		token := "sk-help-" + groupID
		return "https://hub.example/api/llm/v1", token, "llmk-" + groupID, nil
	}
	repo := onlineHelpFailSetRepo{base: settings, failValueContains: "sk-help-ops-pro"}
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(repo, nil, issuer), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK || !strings.Contains(fake.configPutBody(), "sk-help-system-free") {
		t.Fatalf("enable: %d config=%s", enable.Code, fake.configPutBody())
	}
	failed := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(repo, nil, issuer), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":      "how to open a task",
		"git_url":          "https://github.com/nicedoc/maclaw",
		"git_branch":       "main",
		"service_group_id": "ops-pro",
	})
	code, message := decodeAPIError(t, failed)
	if failed.Code != http.StatusBadGateway || code != "MACLAWSRV_REQUEST_FAILED" || message != onlineHelpLLMApplyError {
		t.Fatalf("failed switch: %d %s", failed.Code, failed.Body.String())
	}
	if strings.Contains(fake.configPutBody(), "sk-help-ops-pro") {
		t.Fatalf("failed switch pushed the unsaved key: %s", fake.configPutBody())
	}
	if loadHelpSettings(settings, "tenant-a").ServiceGroupID != "system-free" {
		t.Fatalf("stored group: %+v", loadHelpSettings(settings, "tenant-a"))
	}
	raw, err := scoped.Get(context.Background(), onlineHelpLLMCredentialKey)
	if err != nil || !strings.Contains(raw, "sk-help-system-free") || strings.Contains(raw, "sk-help-ops-pro") {
		t.Fatalf("credential after failed switch: %s err=%v", raw, err)
	}
}

func TestOnlineHelpKnowledgeDetachedWhenHelpUserIsGone(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	stored := loadHelpSettings(settings, "tenant-a")
	if stored.HelpUserID == "" || stored.KnowledgeDetached {
		t.Fatalf("first enable should keep an empty knowledge notice: %+v", stored)
	}
	fake.mu.Lock()
	delete(fake.users, stored.HelpUserID)
	fake.mu.Unlock()
	again := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if again.Code != http.StatusOK {
		t.Fatalf("re-enable: %d %s", again.Code, again.Body.String())
	}
	got := doTenantAdminJSON(t, GetOnlineHelpAdminHandler(settings), http.MethodGet, "/api/admin/online-help", "tenant-a", nil)
	var view struct {
		KnowledgeDetached bool   `json:"knowledge_detached"`
		HelpUserID        string `json:"help_user_id"`
	}
	if json.Unmarshal(got.Body.Bytes(), &view) != nil || !view.KnowledgeDetached || view.HelpUserID == "" || view.HelpUserID == stored.HelpUserID {
		t.Fatalf("replaced user view: %s", got.Body.String())
	}
	assertNoOnlineHelpSecrets(t, got.Body.String())
}

func TestOnlineHelpRebindKnowledgeDropsStaleMirror(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	_, oldSrv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", oldSrv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	stored := loadHelpSettings(settings, "tenant-a")
	if stored.HelpUserID == "" || stored.HelpInstanceID == "" {
		t.Fatalf("enable binding: %+v", stored)
	}
	stored.MirrorReady = true
	stored.Description = "kept"
	stored.touch(onlineHelpTouchMirrorReady | onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(context.Background(), scopedSystemSettingsForTenant("tenant-a", settings), &stored); err != nil {
		t.Fatalf("seed mirror: %v", err)
	}
	same := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", nil)
	if same.Code != http.StatusOK || !strings.Contains(same.Body.String(), `"items":[]`) {
		t.Fatalf("same server list: %d %s", same.Code, same.Body.String())
	}
	kept := loadHelpSettings(settings, "tenant-a")
	if kept.HelpUserID != stored.HelpUserID || kept.HelpInstanceID != stored.HelpInstanceID || !kept.MirrorReady || kept.KnowledgeDetached || kept.Description != "kept" {
		t.Fatalf("same server should keep the mirror: %+v", kept)
	}

	_, newSrv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", newSrv.URL, onlineHelpTestAdminSecret)
	moved := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", nil)
	if moved.Code != http.StatusOK || !strings.Contains(moved.Body.String(), `"items":[]`) {
		t.Fatalf("moved list: %d %s", moved.Code, moved.Body.String())
	}
	got := loadHelpSettings(settings, "tenant-a")
	if !got.KnowledgeDetached || got.HelpUserID == "" || got.HelpUserID == stored.HelpUserID {
		t.Fatalf("moved user: %+v", got)
	}
	if got.HelpInstanceID != "" || got.MirrorReady {
		t.Fatalf("moved mirror should be unpublished: %+v", got)
	}
	if strings.TrimRight(got.HelpBaseURL, "/") != strings.TrimRight(newSrv.URL, "/") || got.Description != "kept" {
		t.Fatalf("moved base: %+v", got)
	}
}

func TestOnlineHelpRebindSyncArmsMissingSchedule(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	_, oldSrv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", oldSrv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	stored := loadHelpSettings(settings, "tenant-a")
	stored.Description = "kept"
	stored.MirrorReady = true
	stored.touch(onlineHelpTouchDescription | onlineHelpTouchMirrorReady)
	if err := saveOnlineHelpSettings(context.Background(), scopedSystemSettingsForTenant("tenant-a", settings), &stored); err != nil {
		t.Fatalf("seed: %v", err)
	}
	next, newSrv := newHelpFake(t, false)
	next.missSchedule = true
	seedBotRecord(t, settings, "tenant-a", newSrv.URL, onlineHelpTestAdminSecret)
	const token = "sk-help-system-free"
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, tenantID, groupID string) (string, string, string, error) {
		if tenantID != "tenant-a" || groupID != "system-free" {
			t.Fatalf("issuer tenant=%s group=%s", tenantID, groupID)
		}
		return "https://hub.example/api/llm/v1", token, "llmk-rebind", nil
	}
	synced := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, issuer), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), `"ok":true`) || !strings.Contains(synced.Body.String(), `"mirror_ready":true`) {
		t.Fatalf("sync rearm: %d %s", synced.Code, synced.Body.String())
	}
	got := loadHelpSettings(settings, "tenant-a")
	if !got.Enabled || got.Description != "kept" || !got.KnowledgeDetached || got.LastError != "" {
		t.Fatalf("sync kept the switch and the description: %+v", got)
	}
	if got.HelpUserID == "" || got.HelpInstanceID == "" || !got.MirrorReady || strings.TrimRight(got.HelpBaseURL, "/") != strings.TrimRight(newSrv.URL, "/") {
		t.Fatalf("sync mirror: %+v", got)
	}
	// The fake numbers users and instances from 1 on every server, so the new
	// ids can match the old strings. The new server's own maps are the proof.
	next.mu.Lock()
	user, userOK := next.users[got.HelpUserID]
	_, instanceOK := next.instances[got.HelpInstanceID]
	config := next.configs[got.HelpUserID]
	createdUser := false
	createdInstance := false
	armed := false
	for _, call := range next.calls {
		if call.Method == http.MethodPost && strings.Contains(call.Path, "/users") && strings.Contains(call.Body, botmgmt.OnlineHelpDisplayName) {
			createdUser = true
		}
		if call.Method == http.MethodPost && call.Path == "/api/v1/instances" {
			createdInstance = true
		}
		if call.Method == http.MethodPut && call.Path == "/api/v1/admin/help-source/shared" {
			armed = true
		}
	}
	next.mu.Unlock()
	if !userOK || user.Email != botmgmt.HelpUserEmail("tenant-a") || !instanceOK || !createdUser || !createdInstance || armed {
		t.Fatalf("new server binding user=%+v ok=%v instance=%v createdUser=%v createdInstance=%v armed=%v", user, userOK, instanceOK, createdUser, createdInstance, armed)
	}
	for _, want := range []string{token, "https://hub.example/api/llm/v1", `"name":"hub-llm"`, `"is_hub_service":true`} {
		if !strings.Contains(config, want) {
			t.Fatalf("help user config missing %s: %s", want, config)
		}
	}
	if strings.Contains(synced.Body.String(), token) || strings.Contains(synced.Body.String(), "llmk-rebind") {
		t.Fatalf("sync response contains the llm credential: %s", synced.Body.String())
	}
	assertNoOnlineHelpSecrets(t, synced.Body.String())
}

func TestOnlineHelpRebindSyncPushesLLMAfterPageOpen(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	_, oldSrv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", oldSrv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	next, newSrv := newHelpFake(t, false)
	next.missSchedule = true
	seedBotRecord(t, settings, "tenant-a", newSrv.URL, onlineHelpTestAdminSecret)
	listed := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("knowledge: %d %s", listed.Code, listed.Body.String())
	}
	opened := loadHelpSettings(settings, "tenant-a")
	if opened.HelpUserID == "" || opened.HelpInstanceID != "" || opened.MirrorReady {
		t.Fatalf("page open should create the user and drop the old mirror: %+v", opened)
	}
	const token = "sk-help-system-free"
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, tenantID, groupID string) (string, string, string, error) {
		if tenantID != "tenant-a" || groupID != "system-free" {
			t.Fatalf("issuer tenant=%s group=%s", tenantID, groupID)
		}
		return "https://hub.example/api/llm/v1", token, "llmk-page", nil
	}
	synced := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, issuer), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), `"ok":true`) {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	got := loadHelpSettings(settings, "tenant-a")
	if got.HelpUserID != opened.HelpUserID || got.HelpInstanceID == "" || !got.MirrorReady || got.LastError != "" {
		t.Fatalf("sync reused the page-open user: %+v", got)
	}
	next.mu.Lock()
	config := next.configs[got.HelpUserID]
	helpUsers := 0
	for _, call := range next.calls {
		if call.Method == http.MethodPost && strings.Contains(call.Path, "/users") && strings.Contains(call.Body, botmgmt.OnlineHelpDisplayName) {
			helpUsers++
		}
	}
	next.mu.Unlock()
	if helpUsers != 1 {
		t.Fatalf("page open already created the help user, sync minted %d", helpUsers)
	}
	for _, want := range []string{token, "https://hub.example/api/llm/v1", `"name":"hub-llm"`} {
		if !strings.Contains(config, want) {
			t.Fatalf("help user config missing %s: %s", want, config)
		}
	}
	if strings.Contains(synced.Body.String(), token) || strings.Contains(synced.Body.String(), "llmk-page") {
		t.Fatalf("sync response contains the llm credential: %s", synced.Body.String())
	}
	assertNoOnlineHelpSecrets(t, synced.Body.String())
}

func TestOnlineHelpRebindSyncReportsLLMBindFailure(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	_, oldSrv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", oldSrv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	next, newSrv := newHelpFake(t, false)
	next.missSchedule = true
	seedBotRecord(t, settings, "tenant-a", newSrv.URL, onlineHelpTestAdminSecret)
	issuer := func(context.Context, store.SystemSettingsRepository, string, string) (string, string, string, error) {
		return "", "", "", errors.New("no public url")
	}
	synced := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, issuer), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), `"ok":true`) {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	var reported struct {
		LastError string `json:"last_error"`
	}
	if json.Unmarshal(synced.Body.Bytes(), &reported) != nil || reported.LastError != onlineHelpLLMApplyError {
		t.Fatalf("sync response: %s", synced.Body.String())
	}
	if strings.Contains(synced.Body.String(), "no public url") {
		t.Fatalf("sync response contains the issuer error: %s", synced.Body.String())
	}
	got := loadHelpSettings(settings, "tenant-a")
	if !got.Enabled || !got.MirrorReady || got.LastError != onlineHelpLLMApplyError {
		t.Fatalf("stored after failed bind: %+v", got)
	}
	if next.configPutBody() != "" {
		t.Fatalf("failed bind pushed a config: %s", next.configPutBody())
	}
	assertNoOnlineHelpSecrets(t, synced.Body.String())
}

func TestOnlineHelpSavePushesChangedGitRemote(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	before := fake.schedulePutBodies()
	for _, body := range before {
		if strings.Contains(body, `"sync":false`) {
			t.Fatalf("enable fetched with skip-sync: %s", body)
		}
	}
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	stored := loadHelpSettings(settings, "tenant-a")
	stored.LastError = "origin reset failed"
	stored.touch(onlineHelpTouchLastError)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &stored); err != nil {
		t.Fatal(err)
	}
	const remote = "https://example.com/help.git"
	saved := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "how to open a task",
		"git_url":     remote,
		"git_branch":  "main",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	var view struct {
		LastError string `json:"last_error"`
		GitURL    string `json:"git_url"`
		Enabled   bool   `json:"enabled"`
	}
	if json.Unmarshal(saved.Body.Bytes(), &view) != nil || view.LastError != "origin reset failed" || view.GitURL != remote || !view.Enabled {
		t.Fatalf("save view: %s", saved.Body.String())
	}
	assertNoOnlineHelpSecrets(t, saved.Body.String())
	puts := fake.schedulePutBodies()
	if len(puts) != len(before) {
		t.Fatalf("tenant save wrote the shared schedule: %v", puts)
	}
	quiet := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "renamed only",
		"git_url":     remote,
		"git_branch":  "main",
	})
	if quiet.Code != http.StatusOK || !strings.Contains(quiet.Body.String(), "renamed only") {
		t.Fatalf("description save: %d %s", quiet.Code, quiet.Body.String())
	}
	if len(fake.schedulePutBodies()) != len(puts) {
		t.Fatalf("description save pushed the schedule: %v", fake.schedulePutBodies())
	}
	withToken := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "renamed only",
		"git_url":     remote,
		"git_branch":  "main",
		"git_token":   onlineHelpTestGitToken,
	})
	if withToken.Code != http.StatusOK || !strings.Contains(withToken.Body.String(), `"git_token_set":true`) {
		t.Fatalf("token save: %d %s", withToken.Code, withToken.Body.String())
	}
	assertNoOnlineHelpSecrets(t, withToken.Body.String())
	cleared := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "renamed only",
		"git_url":     remote,
		"git_branch":  "main",
		"git_token":   "",
	})
	if cleared.Code != http.StatusOK || !strings.Contains(cleared.Body.String(), `"git_token_set":false`) {
		t.Fatalf("clear token: %d %s", cleared.Code, cleared.Body.String())
	}
	assertNoOnlineHelpSecrets(t, cleared.Body.String())
	after := fake.schedulePutBodies()
	if len(after) != len(puts) {
		t.Fatalf("token saves wrote the shared schedule: %v", after)
	}
	if loadHelpSettings(settings, "tenant-a").LastError != "origin reset failed" {
		t.Fatalf("save cleared the earlier sync error: %+v", loadHelpSettings(settings, "tenant-a"))
	}
	page := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "page save",
	})
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "page save") || !strings.Contains(page.Body.String(), remote) {
		t.Fatalf("tenant page save without a repository: %d %s", page.Code, page.Body.String())
	}
	if got := loadHelpSettings(settings, "tenant-a"); got.GitURL != remote || got.GitBranch != "main" {
		t.Fatalf("page save cleared the stored remote: %+v", got)
	}
}

// TestOnlineHelpSavePushesChangedDocRemote pins the configurable docs mirror:
// a changed docs remote reaches the armed schedule without a fetch, the save
// response exposes the effective values without the token, and clearing the
// docs token sends an empty one so MaClawSrv deletes the file.
func TestOnlineHelpSavePushesChangedDocRemote(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	const remote = "https://example.com/help.git"
	const docsRemote = "https://docs.example.com/maclaw-doc.git"
	before := len(fake.schedulePutBodies())
	saved := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":    "docs moved",
		"git_url":        remote,
		"git_branch":     "main",
		"doc_git_url":    docsRemote,
		"doc_git_branch": "docs-main",
		"doc_git_token":  onlineHelpTestGitToken,
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	var view struct {
		DocGitURL      string `json:"doc_git_url"`
		DocGitBranch   string `json:"doc_git_branch"`
		DocGitTokenSet bool   `json:"doc_git_token_set"`
	}
	if err := json.Unmarshal(saved.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.DocGitURL != docsRemote || view.DocGitBranch != "docs-main" || !view.DocGitTokenSet {
		t.Fatalf("docs view = %+v body = %s", view, saved.Body.String())
	}
	assertNoOnlineHelpSecrets(t, saved.Body.String())
	puts := fake.schedulePutBodies()
	if len(puts) != before {
		t.Fatalf("docs save wrote the shared schedule: %v", puts)
	}

	cleared := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description":    "docs moved",
		"git_url":        remote,
		"git_branch":     "main",
		"doc_git_url":    docsRemote,
		"doc_git_branch": "docs-main",
		"doc_git_token":  "",
	})
	if cleared.Code != http.StatusOK || !strings.Contains(cleared.Body.String(), `"doc_git_token_set":false`) {
		t.Fatalf("clear docs token: %d %s", cleared.Code, cleared.Body.String())
	}
	assertNoOnlineHelpSecrets(t, cleared.Body.String())
	after := fake.schedulePutBodies()
	if len(after) != len(puts) {
		t.Fatalf("clear wrote the shared schedule: %v", after)
	}

	// A client that predates the docs fields leaves the configured docs
	// remote alone (no accidental reset to the deployment default).
	quiet := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "renamed only",
		"git_url":     remote,
		"git_branch":  "main",
	})
	if quiet.Code != http.StatusOK || !strings.Contains(quiet.Body.String(), docsRemote) {
		t.Fatalf("old-client save: %d %s", quiet.Code, quiet.Body.String())
	}
	if len(fake.schedulePutBodies()) != len(after) {
		t.Fatalf("old-client save pushed the schedule: %v", fake.schedulePutBodies())
	}
}

func TestOnlineHelpSaveKeepsPageWhenSchedulePushFails(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	fake.failSkipSync = true
	const remote = "https://example.com/help.git"
	saved := doTenantAdminJSON(t, PutOnlineHelpAdminHandler(settings, nil, nil), http.MethodPut, "/api/admin/online-help", "tenant-a", map[string]any{
		"description": "kept",
		"git_url":     remote,
		"git_branch":  "main",
	})
	if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), `"enabled":true`) || strings.Contains(saved.Body.String(), "schedule write failed") {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	got := loadHelpSettings(settings, "tenant-a")
	if !got.Enabled || got.GitURL != remote || strings.Contains(got.LastError, "schedule write failed") {
		t.Fatalf("stored after tenant save: %+v", got)
	}
	if len(fake.schedulePutBodies()) != 0 {
		t.Fatalf("tenant save wrote the shared schedule: %v", fake.schedulePutBodies())
	}
	assertNoOnlineHelpSecrets(t, saved.Body.String())
}

func TestOnlineHelpSyncReadsSharedStateWithoutFetching(t *testing.T) {
	zeroOnlineHelpSyncWait(t)
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	enable := doTenantAdminJSON(t, PostOnlineHelpEnableHandler(settings, nil, nil), http.MethodPost, "/api/admin/online-help/enable", "tenant-a", map[string]any{})
	if enable.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	if err := scoped.Set(context.Background(), onlineHelpGitTokenKey, onlineHelpTestGitToken); err != nil {
		t.Fatal(err)
	}
	stored := loadHelpSettings(settings, "tenant-a")
	const remote = "https://example.com/refreshed.git"
	stored.GitURL = remote
	stored.GitBranch = "main"
	stored.touch(onlineHelpTouchGitURL | onlineHelpTouchGitBranch)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &stored); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.calls = nil
	fake.mu.Unlock()
	synced := doTenantAdminJSON(t, PostOnlineHelpSyncHandler(settings, nil), http.MethodPost, "/api/admin/online-help/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), `"ok":true`) {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	assertNoOnlineHelpSecrets(t, synced.Body.String())
	fake.mu.Lock()
	defer fake.mu.Unlock()
	read := false
	for _, call := range fake.calls {
		if call.Method == http.MethodPut && call.Path == "/api/v1/admin/help-source/shared" {
			t.Fatalf("tenant sync wrote the shared schedule: %s", call.Body)
		}
		if call.Method == http.MethodPost && strings.HasSuffix(call.Path, "/sync") {
			t.Fatalf("tenant sync started a clone: %s", call.Path)
		}
		if call.Method == http.MethodGet && call.Path == "/api/v1/admin/help-source/shared" {
			read = true
		}
	}
	if !read {
		t.Fatalf("sync did not read the shared tree: %#v", fake.calls)
	}
}

func TestOnlineHelpKnowledgeListStaysQuietBeforeConnection(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	empty := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", nil)
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), `"items":[]`) {
		t.Fatalf("unconfigured list: %d %s", empty.Code, empty.Body.String())
	}
	if len(settings.values) != 0 {
		t.Fatalf("unconfigured list wrote settings: %+v", settings.values)
	}

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "should not dial", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	raw, err := json.Marshal(map[string]any{"base_url": srv.URL, "bots": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), "tenant:tenant-b:bot_management", string(raw)); err != nil {
		t.Fatal(err)
	}
	noSecret := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-b", nil)
	if noSecret.Code != http.StatusOK || !strings.Contains(noSecret.Body.String(), `"items":[]`) || hits != 0 {
		t.Fatalf("url without a credential dialed or failed: status=%d hits=%d body=%s", noSecret.Code, hits, noSecret.Body.String())
	}
	if _, ok := settings.values["tenant:tenant-b:online_help"]; ok {
		t.Fatalf("url without a credential stored a help user: %+v", settings.values)
	}
}

func TestOnlineHelpKnowledgeListReportsOutageWhenConnectionIsRecorded(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	got := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", nil)
	if got.Code == http.StatusOK || strings.Contains(got.Body.String(), `"items":[]`) {
		t.Fatalf("outage looked like an empty library: %d %s", got.Code, got.Body.String())
	}
	code, _ := decodeAPIError(t, got)
	if got.Code != http.StatusBadGateway || code != "MACLAWSRV_REQUEST_FAILED" {
		t.Fatalf("outage: %d %s", got.Code, got.Body.String())
	}
}

func TestOnlineHelpKnowledgeListReadsTenantWithAdminSecret(t *testing.T) {
	var meHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/me" {
			meHits++
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		admin := r.Header.Get("X-MaClaw-Admin-Secret") == onlineHelpTestAdminSecret
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tenants" && admin:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"srv-1"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/tenants/srv-1/users" && admin:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"user-1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/tenants/srv-1/users/user-1/credentials" && admin:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"api_key":"help-key","api_secret":"help-secret"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok-user-1","principal":{"user_id":"user-1"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/knowledge/sources" && r.Header.Get("Authorization") == "Bearer tok-user-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sources":[{"id":"src-1","kind":"text","title":"note","updated_at":"2026-12-02T00:00:00Z"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &testSystemSettingsRepo{}
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	got := doTenantAdminJSON(t, GetOnlineHelpKnowledgeHandler(settings), http.MethodGet, "/api/admin/online-help/knowledge", "tenant-a", nil)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"id":"src-1"`) || meHits != 0 {
		t.Fatalf("admin-secret list: status=%d me=%d body=%s", got.Code, meHits, got.Body.String())
	}
	stored, err := settings.Get(context.Background(), "tenant:tenant-a:bot_management")
	if err != nil || !strings.Contains(stored, `"maclaw_tenant_id":"srv-1"`) {
		t.Fatalf("tenant was not stored: %s err=%v", stored, err)
	}
}

func TestOnlineHelpUploadTooBigRecognizesMaxBytes(t *testing.T) {
	if !onlineHelpUploadTooBig(&http.MaxBytesError{Limit: knowledge.DefaultMaxUploadBytes}) {
		t.Fatal("max-bytes error was not treated as too large")
	}
	if onlineHelpUploadTooBig(errors.New("file field is required")) {
		t.Fatal("a missing file was treated as too large")
	}
}

func TestOnlineHelpKnowledgeFileAboveOneMiBIsNotRejected(t *testing.T) {
	if knowledge.DefaultMaxUploadBytes != 50<<20 {
		t.Fatalf("upload cap = %d, want the knowledge importer default", knowledge.DefaultMaxUploadBytes)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	settings := &testSystemSettingsRepo{}
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", "guide.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(bytes.Repeat([]byte("a"), (1<<20)+1)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/online-help/knowledge", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req = req.WithContext(tenantAdminContext(req.Context(), "tenant-a"))
	rr := httptest.NewRecorder()
	PostOnlineHelpKnowledgeHandler(settings).ServeHTTP(rr, req)
	if rr.Code == http.StatusBadRequest || strings.Contains(rr.Body.String(), "file is too large") {
		t.Fatalf("1MiB+1 help file was rejected before MaClawSrv: %d %s", rr.Code, rr.Body.String())
	}
}

func (f *helpFake) schedulePutBodies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, call := range f.calls {
		if call.Method == http.MethodPut && call.Path == "/api/v1/admin/help-source/shared" {
			out = append(out, call.Body)
		}
	}
	return out
}

func (f *helpFake) configPutBody() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	body := ""
	for _, call := range f.calls {
		if call.Method == http.MethodPut && strings.HasSuffix(call.Path, "/config") {
			body = call.Body
		}
	}
	return body
}

func assertNoOnlineHelpSecrets(t *testing.T, body string) {
	t.Helper()
	for _, secret := range []string{onlineHelpTestAdminSecret, onlineHelpTestGitToken, "api_secret", "api_key"} {
		if strings.Contains(body, secret) {
			t.Fatalf("admin payload contains %q: %s", secret, body)
		}
	}
}
