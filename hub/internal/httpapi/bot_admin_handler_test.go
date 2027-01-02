package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botfiles"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

func TestBotSettingsHandlerHidesToken(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{})
	if _, err := svc.SaveConnection(context.Background(), "tenant-a", "https://maclawsrv.example", "secret-token", true); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/bots/settings", nil)
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant-a"}))
	rec := httptest.NewRecorder()
	GetBotSettingsAdminHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret-token") || !strings.Contains(rec.Body.String(), `"token_set":true`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"grants":[]`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestBotAccessIsOpenByDefault(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{})
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-1": {TenantID: "tenant-a", UserID: "alice", MachineID: "machine-1"},
	}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/access", nil)
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-1")
	rec := httptest.NewRecorder()
	GetBotAccessHandler(svc, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) || strings.Contains(rec.Body.String(), "服务器没有开通MBot功能") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBotAccessStaysClosedForUngrantedUser(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"grants":[{"id":"g","scope":"user","target_id":"zoe"}]}`
	svc := botmgmt.NewService(mem)
	authn := fakeVEMachineAuth{token: "machine-token", principals: map[string]*auth.MachinePrincipal{
		"machine-1": {TenantID: "tenant-a", UserID: "alice", MachineID: "machine-1"},
	}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/access", nil)
	req.Header.Set("Authorization", "Bearer machine-token")
	req.Header.Set("X-Machine-ID", "machine-1")
	rec := httptest.NewRecorder()
	GetBotAccessHandler(svc, authn).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

type botSettingsMem struct {
	value string
}

func (m *botSettingsMem) Get(context.Context, string) (string, error) {
	if m.value == "" {
		return "", context.Canceled
	}
	return m.value, nil
}

func (m *botSettingsMem) Set(_ context.Context, _, valueJSON string) error {
	m.value = valueJSON
	return nil
}

// botAuditMem records what an admin action was audited as.
type botAuditMem struct {
	logs []*store.AdminAuditLog
}

func (m *botAuditMem) Create(_ context.Context, entry *store.AdminAuditLog) error {
	m.logs = append(m.logs, entry)
	return nil
}

func (m *botAuditMem) List(context.Context, store.AdminAuditLogFilter) ([]*store.AdminAuditLog, error) {
	return m.logs, nil
}

func TestAdminDesktopModeWarnsWhenTheGrantIsPassed(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[{"id":"plain","name":"plain","owner_user_id":"alice","desktop_mode":"none"}],"grants":[{"id":"g","scope":"user","target_id":"alice","desktop_bot_limit":0}]}`
	svc := botmgmt.NewService(mem)
	req := httptest.NewRequest(http.MethodPut, "/api/admin/bots/plain/desktop-mode", strings.NewReader(`{"desktop_mode":"shared"}`))
	req.SetPathValue("id", "plain")
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant-a"}))
	rec := httptest.NewRecorder()
	PutBotDesktopModeAdminHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"desktop_mode":"shared"`) || !strings.Contains(rec.Body.String(), "已经超过额度") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPut, "/api/admin/bots/plain/desktop-mode", strings.NewReader(`{"desktop_mode":"none"}`))
	req.SetPathValue("id", "plain")
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant-a"}))
	rec = httptest.NewRecorder()
	PutBotDesktopModeAdminHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "warning") {
		t.Fatalf("none status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBotSettingsSaveKeepsTheOverQuotaMark(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[{"id":"a","name":"one","owner_user_id":"alice","desktop_mode":"shared","desktop_over":true},{"id":"b","name":"two","owner_user_id":"alice","desktop_mode":"isolated"},{"id":"c","name":"plain","owner_user_id":"alice","desktop_mode":"none","desktop_over":true}],"grants":[{"id":"g","scope":"user","target_id":"alice","desktop_bot_limit":1}]}`
	svc := botmgmt.NewService(mem)
	req := httptest.NewRequest(http.MethodPut, "/api/admin/bots/settings", strings.NewReader(`{"base_url":"https://maclawsrv.example"}`))
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant-a"}))
	rec := httptest.NewRecorder()
	PutBotSettingsAdminHandler(svc, &botAuditMem{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view struct {
		Bots []botmgmt.Bot `json:"bots"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Bots) != 3 || !view.Bots[0].DesktopOver || !view.Bots[1].DesktopOver || view.Bots[2].DesktopOver {
		t.Fatalf("response bots = %+v", view.Bots)
	}
	if strings.Contains(mem.value, "desktop_over") {
		t.Fatalf("stored record kept the mark: %s", mem.value)
	}
}

func TestBotSettingsSaveIsAuditedWithoutSecrets(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{})
	audit := &botAuditMem{}
	body := `{"base_url":"https://maclawsrv.example","access_token":"secret-token","admin_secret":"root-admin-secret"}`
	req := httptest.NewRequest(http.MethodPut, "/api/admin/bots/settings", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
	rec := httptest.NewRecorder()
	PutBotSettingsAdminHandler(svc, audit).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(audit.logs) != 1 {
		t.Fatalf("audit records = %d want 1", len(audit.logs))
	}
	entry := audit.logs[0]
	if entry.Action != "bot.settings.update" || entry.AdminUserID != "admin-1" {
		t.Fatalf("audit entry = %+v", entry)
	}
	if strings.Contains(entry.PayloadJSON, "secret-token") || strings.Contains(entry.PayloadJSON, "root-admin-secret") {
		t.Fatalf("audit payload leaked a secret: %s", entry.PayloadJSON)
	}
	if !strings.Contains(entry.PayloadJSON, `"token_set":true`) || !strings.Contains(entry.PayloadJSON, `"admin_secret_set":true`) {
		t.Fatalf("audit payload = %s", entry.PayloadJSON)
	}
}

func TestBotSettingsPatchSetsTheDefaultDesktopLimit(t *testing.T) {
	mem := &botSettingsMem{}
	svc := botmgmt.NewService(mem)
	audit := &botAuditMem{}
	patch := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/admin/bots/settings", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
		rec := httptest.NewRecorder()
		PatchBotSettingsAdminHandler(svc, audit).ServeHTTP(rec, req)
		return rec
	}
	if rec := patch(`{"default_desktop_bot_limit":3}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default_desktop_bot_limit":3`) {
		t.Fatalf("set status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(mem.value, `"default_desktop_bot_limit":3`) {
		t.Fatalf("stored record = %s", mem.value)
	}
	if rec := patch(`{"default_desktop_bot_limit":null}`); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "default_desktop_bot_limit") {
		t.Fatalf("clear status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(mem.value, "default_desktop_bot_limit") {
		t.Fatalf("stored record kept the field: %s", mem.value)
	}
	if rec := patch(`{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing field status=%d", rec.Code)
	}
	if rec := patch(`{"default_desktop_bot_limit":-1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("negative status=%d", rec.Code)
	}
	if len(audit.logs) != 2 || audit.logs[0].Action != "bot.settings.update" {
		t.Fatalf("audit = %+v", audit.logs)
	}
}

func TestBotLLMSettingsSaveIsAuditedWithoutTheKey(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{})
	audit := &botAuditMem{}
	body := `{"current":"lp_abcdef0123456789","providers":[{"id":"lp_abcdef0123456789","name":"OpenAI","protocol":"openai","url":"https://api.openai.com/v1","key":"sk-live-secret","model":"gpt-4o"}],"roles":{"foreground":{"mode":"pin","provider":"lp_abcdef0123456789","model":"gpt-4o-mini"}}}`
	req := httptest.NewRequest(http.MethodPut, "/api/admin/bots/llm", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
	rec := httptest.NewRecorder()
	PutBotLLMSettingsAdminHandler(svc, audit).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-live-secret") || !strings.Contains(rec.Body.String(), `"key_set":true`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if len(audit.logs) != 1 || audit.logs[0].Action != "bot.llm.update" || audit.logs[0].AdminUserID != "admin-1" {
		t.Fatalf("audit = %+v", audit.logs)
	}
	if strings.Contains(audit.logs[0].PayloadJSON, "sk-live-secret") || !strings.Contains(audit.logs[0].PayloadJSON, `"protocol":"openai"`) {
		t.Fatalf("audit payload = %s", audit.logs[0].PayloadJSON)
	}
	// The saved per-role model override is part of the record of what the
	// administrator chose, and it carries no credential.
	if !strings.Contains(audit.logs[0].PayloadJSON, `"model":"gpt-4o-mini"`) {
		t.Fatalf("audit payload lost the role model: %s", audit.logs[0].PayloadJSON)
	}
}

func TestBotLLMModelsAdminHandlerListsProviderCatalog(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") && r.Header.Get("Authorization") == "Bearer sk-live-secret" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"m1","name":"M one"},{"id":"m2"}]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(provider.Close)

	svc := botmgmt.NewService(&botSettingsMem{})
	admin := func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
	}
	body := `{"provider_id":"","protocol":"openai","url":"` + provider.URL + `","key":"sk-live-secret"}`
	req := admin(httptest.NewRequest(http.MethodPost, "/api/admin/bots/llm/models", strings.NewReader(body)))
	rec := httptest.NewRecorder()
	PostBotLLMModelsAdminHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `{"models":[{"id":"m1","name":"M one"},{"id":"m2","name":"m2"}]}`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	bad := admin(httptest.NewRequest(http.MethodPost, "/api/admin/bots/llm/models", strings.NewReader(`{"protocol":"openai","url":"`+provider.URL+`","key":"sk-wrong"}`)))
	badRec := httptest.NewRecorder()
	PostBotLLMModelsAdminHandler(svc).ServeHTTP(badRec, bad)
	if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "llm provider key is invalid") {
		t.Fatalf("status=%d body=%s", badRec.Code, badRec.Body.String())
	}
	if strings.Contains(badRec.Body.String(), "sk-live-secret") {
		t.Fatalf("response leaked a key: %s", badRec.Body.String())
	}
}

func TestBotGrantChangesAreAudited(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{})
	audit := &botAuditMem{}
	admin := func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
	}
	create := admin(httptest.NewRequest(http.MethodPost, "/api/admin/bots/grants", strings.NewReader(`{"scope":"user","target_id":"u_alice"}`)))
	createRec := httptest.NewRecorder()
	PostBotGrantAdminHandler(svc, audit).ServeHTTP(createRec, create)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var created botmgmt.Grant
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created grant: %v body=%s", err, createRec.Body.String())
	}
	del := admin(httptest.NewRequest(http.MethodDelete, "/api/admin/bots/grants/"+created.ID, nil))
	// A bare httptest request has no mux pattern, so the wildcard the handler
	// reads has to be set here.
	del.SetPathValue("id", created.ID)
	delRec := httptest.NewRecorder()
	DeleteBotGrantAdminHandler(svc, audit).ServeHTTP(delRec, del)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	if len(audit.logs) != 2 || audit.logs[0].Action != "bot.grant.create" || audit.logs[1].Action != "bot.grant.delete" {
		t.Fatalf("audit actions = %+v", audit.logs)
	}
	if !strings.Contains(audit.logs[0].PayloadJSON, "u_alice") {
		t.Fatalf("grant audit payload = %s", audit.logs[0].PayloadJSON)
	}
}

func TestAdminBotErrorShowsUpstreamStatusButUserErrorDoesNot(t *testing.T) {
	err := &upstream.StatusError{Base: botmgmt.ErrSrv, Status: http.StatusUnauthorized, Detail: "unauthorized"}

	admin := httptest.NewRecorder()
	writeBotError(admin, err)
	if admin.Code != http.StatusBadGateway || !strings.Contains(admin.Body.String(), "HTTP 401") {
		t.Fatalf("admin status=%d body=%s", admin.Code, admin.Body.String())
	}

	user := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_x/messages", nil)
	writeBotUserError(user, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, err, "")
	if user.Code != http.StatusBadGateway ||
		strings.Contains(user.Body.String(), "401") ||
		strings.Contains(user.Body.String(), "unauthorized") ||
		!strings.Contains(user.Body.String(), "MACLAWSRV_REQUEST_FAILED") {
		t.Fatalf("user status=%d body=%s", user.Code, user.Body.String())
	}

	busy := httptest.NewRecorder()
	writeBotUserError(busy, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, botmgmt.ErrDesktopBusy, "turn-1")
	if busy.Code != http.StatusConflict ||
		!strings.Contains(busy.Body.String(), "DESKTOP_BUSY") ||
		!strings.Contains(busy.Body.String(), "这台云桌面还有一件在做。") ||
		!strings.Contains(busy.Body.String(), "turn-1") {
		t.Fatalf("busy status=%d body=%s", busy.Code, busy.Body.String())
	}

	turn := httptest.NewRecorder()
	writeBotUserError(turn, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, botmgmt.ErrNoDesktopTurn, "turn-2")
	if turn.Code != http.StatusConflict ||
		!strings.Contains(turn.Body.String(), "BOT_TURN_BUSY") ||
		!strings.Contains(turn.Body.String(), "这个 MBot 还在回答上一条。") ||
		strings.Contains(turn.Body.String(), "DESKTOP_BUSY") ||
		strings.Contains(turn.Body.String(), "这台云桌面还有一件在做。") {
		t.Fatalf("no-desktop turn status=%d body=%s", turn.Code, turn.Body.String())
	}

	offline := httptest.NewRecorder()
	writeBotUserError(offline, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, botmgmt.ErrNodeOffline, "")
	if offline.Code != http.StatusBadGateway ||
		!strings.Contains(offline.Body.String(), "NODE_OFFLINE") ||
		!strings.Contains(offline.Body.String(), "这台内网电脑暂时连不上") ||
		strings.Contains(offline.Body.String(), "MACLAWSRV_REQUEST_FAILED") {
		t.Fatalf("offline status=%d body=%s", offline.Code, offline.Body.String())
	}

	missing := httptest.NewRecorder()
	writeBotError(missing, botmgmt.ErrAdminSecretMissing)
	if missing.Code != http.StatusConflict ||
		!strings.Contains(missing.Body.String(), "系统设置") ||
		strings.Contains(missing.Body.String(), "Bot 管理") {
		t.Fatalf("admin secret hint status=%d body=%s", missing.Code, missing.Body.String())
	}

	unconfigured := httptest.NewRecorder()
	writeBotUserError(unconfigured, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, botmgmt.ErrNotConfigured, "")
	if unconfigured.Code != http.StatusBadGateway ||
		!strings.Contains(unconfigured.Body.String(), "系统设置") ||
		strings.Contains(unconfigured.Body.String(), "Bot 管理") {
		t.Fatalf("user unconfigured status=%d body=%s", unconfigured.Code, unconfigured.Body.String())
	}

	task := httptest.NewRecorder()
	writeBotUserError(task, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, botmgmt.ErrBotBusy, "")
	if task.Code != http.StatusConflict ||
		!strings.Contains(task.Body.String(), "BOT_HAS_RUNNING_TASK") ||
		!strings.Contains(task.Body.String(), "this MBot has a running task") ||
		strings.Contains(task.Body.String(), "MACLAWSRV_REQUEST_FAILED") {
		t.Fatalf("running-task status=%d body=%s", task.Code, task.Body.String())
	}

	closed := httptest.NewRecorder()
	writeBotUserError(closed, req, &auth.MachinePrincipal{TenantID: "t_demo", UserID: "u_demo"}, botmgmt.ErrCommitmentClosed, "")
	if closed.Code != http.StatusConflict ||
		!strings.Contains(closed.Body.String(), "COMMITMENT_CLOSED") ||
		strings.Contains(closed.Body.String(), "MACLAWSRV_REQUEST_FAILED") {
		t.Fatalf("closed-commitment status=%d body=%s", closed.Code, closed.Body.String())
	}
}

func TestBotSrvLinkHandlersNeverEchoTheSecret(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{})
	ctx := func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant-a"}))
	}

	put := httptest.NewRequest(http.MethodPut, "/api/admin/bots/srv-links", strings.NewReader(
		`{"name":"srv-a","base_url":"https://a.example.com","admin_secret":"top-secret"}`))
	rec := httptest.NewRecorder()
	PutBotSrvLinkAdminHandler(svc, nil).ServeHTTP(rec, ctx(put))
	if rec.Code != http.StatusOK {
		t.Fatalf("put status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "top-secret") {
		t.Fatalf("secret leaked in response: %s", rec.Body.String())
	}
	var view struct {
		ID             string `json:"id"`
		AdminSecretSet bool   `json:"admin_secret_set"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&view); err != nil || view.ID == "" || !view.AdminSecretSet {
		t.Fatalf("view=%+v err=%v", view, err)
	}

	// The settings payload lists the link without the secret.
	get := httptest.NewRequest(http.MethodGet, "/api/admin/bots/settings", nil)
	rec = httptest.NewRecorder()
	GetBotSettingsAdminHandler(svc).ServeHTTP(rec, ctx(get))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "top-secret") ||
		!strings.Contains(rec.Body.String(), `"srv_links"`) {
		t.Fatalf("settings status=%d body=%s", rec.Code, rec.Body.String())
	}

	del := ctx(httptest.NewRequest(http.MethodDelete, "/api/admin/bots/srv-links/"+view.ID, nil))
	del.SetPathValue("id", view.ID)
	rec = httptest.NewRecorder()
	DeleteBotSrvLinkAdminHandler(svc, nil).ServeHTTP(rec, del)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if links := svc.SrvLinks(context.Background(), "tenant-a"); len(links) != 0 {
		t.Fatalf("links after delete=%v", links)
	}
}

func TestForceDeleteBotAdminRemovesTheRowAndAudits(t *testing.T) {
	mem := &botSettingsMem{}
	mem.value = `{"bots":[{"id":"bot_busy","name":"Busy","owner_user_id":"alice","instance_id":"inst_busy"},{"id":"bot_keep","name":"Keep","owner_user_id":"alice","instance_id":"inst_keep"}]}`
	svc := botmgmt.NewService(mem)
	audit := &botAuditMem{}
	files := &botfiles.Store{Dir: t.TempDir()}
	t.Cleanup(func() { _ = files.Close() })
	gone, _, err := files.Create("tenant-a", "alice", "bot_busy", "Busy", "note.txt", "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	keep, _, err := files.Create("tenant-a", "alice", "bot_keep", "Keep", "stay.txt", "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	prev := botFiles
	botFiles = files
	t.Cleanup(func() { botFiles = prev })

	admin := func(id string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/bots/force-delete", strings.NewReader(`{}`))
		req.SetPathValue("id", id)
		return req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
	}
	handler := ForceDeleteBotAdminHandler(svc, audit)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, admin(" "))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_BOT_SETTINGS") {
		t.Fatalf("empty id status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, admin("missing"))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "BOT_NOT_FOUND") {
		t.Fatalf("missing status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, admin("bot_busy"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"deleted"`) || !strings.Contains(rec.Body.String(), `"instance_removed":false`) {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(mem.value, "bot_busy") || !strings.Contains(mem.value, "bot_keep") {
		t.Fatalf("stored record = %s", mem.value)
	}
	if len(audit.logs) != 1 || audit.logs[0].Action != "bot.force_delete" || audit.logs[0].AdminUserID != "admin-1" {
		t.Fatalf("audit = %+v", audit.logs)
	}
	if !strings.Contains(audit.logs[0].PayloadJSON, `"bot_id":"bot_busy"`) || !strings.Contains(audit.logs[0].PayloadJSON, `"instance_removed":false`) {
		t.Fatalf("audit payload = %s", audit.logs[0].PayloadJSON)
	}
	if _, err := files.Get("tenant-a", "alice", gone.ID); err == nil {
		t.Fatal("the deleted bot's file is still stored")
	}
	if _, err := files.Get("tenant-a", "alice", keep.ID); err != nil {
		t.Fatalf("the other bot's file: %v", err)
	}
}

func TestGetBotTasksAdminHandlerValidationAndNotFound(t *testing.T) {
	svc := botmgmt.NewService(&botSettingsMem{value: "{}"})
	handler := GetBotTasksAdminHandler(svc)
	admin := func(id, query string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/bots/"+id+"/tasks"+query, nil)
		req.SetPathValue("id", id)
		return req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{ID: "admin-1", Scope: "tenant", TenantID: "tenant-a"}))
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, admin("bot_1", "?page=0"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad page status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, admin("bot_1", "?page_size=200"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad page_size status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, admin("missing", "?page=1&page_size=20"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing bot status=%d body=%s", rec.Code, rec.Body.String())
	}
}
