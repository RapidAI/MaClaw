package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botfiles"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// desktopSettingsMem is a per-key system settings store, so one pool and one
// botmgmt service can share the same record the way the running Hub does.
type desktopSettingsMem struct {
	values map[string]string
}

func newDesktopSettingsMem() *desktopSettingsMem {
	return &desktopSettingsMem{values: map[string]string{}}
}

func (m *desktopSettingsMem) Get(_ context.Context, key string) (string, error) {
	value, ok := m.values[key]
	if !ok {
		return "", context.Canceled
	}
	return value, nil
}

func (m *desktopSettingsMem) Set(_ context.Context, key, valueJSON string) error {
	m.values[key] = valueJSON
	return nil
}

func TestDesktopDelegateHandlerStoresInlineAndReferencedFiles(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desktop-token")
	oldFiles := botFiles
	botFiles = &botfiles.Store{Dir: t.TempDir()}
	t.Cleanup(func() { botFiles = oldFiles })
	large := []byte("large-video")
	meta, token, err := botFiles.Create("tenant-a", "alice", "", "", "video.mp4", "video/mp4", int64(len(large)))
	if err != nil {
		t.Fatal(err)
	}
	if meta, err = botFiles.Append(meta.ID, token, 0, bytes.NewReader(large)); err != nil {
		t.Fatal(err)
	}
	mem := &botSettingsMem{value: `{"bots":[
		{"id":"bot_main","name":"主","owner_user_id":"alice","instance_id":"inst_main","created_at":"2026-01-01T00:00:00Z"},
		{"id":"bot_test","name":"测试员","owner_user_id":"alice","instance_id":"inst_test","created_at":"2026-02-01T00:00:00Z"}
	]}`}
	svc := botmgmt.NewService(mem)
	svc.MailFileDir = t.TempDir()
	body := `{"tenant_id":"tenant-a","user_id":"alice","instance_id":"inst_main","target":"测试员","text":"核对附件","order":"核对两个附件","artifacts":["/home/desktop/orders.csv","/home/desktop/video.mp4"],"files":[{"name":"orders.csv","mime":"text/csv","data":"YSxi"},{"name":"video.mp4","ref":"` + meta.ID + `"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/delegate", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer desktop-token")
	rec := httptest.NewRecorder()
	PostDesktopDelegateHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out botmgmt.BotCrossNote
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 2 {
		t.Fatalf("files = %#v", out.Files)
	}
	if len(out.Artifacts) != 2 || out.Artifacts[0] != "/home/desktop/orders.csv" {
		t.Fatalf("sender artifact paths = %#v", out.Artifacts)
	}
	if out.Files[0].Name != "orders.csv" || len(out.Files[0].SHA) != 64 || out.Files[0].Ref != "" || out.Files[0].Size != 3 {
		t.Fatalf("inline file = %#v", out.Files[0])
	}
	if out.Files[1].Name != "video.mp4" || out.Files[1].Ref != meta.ID || out.Files[1].SHA != meta.SHA256 || out.Files[1].Size != len(large) {
		t.Fatalf("referenced file = %#v meta=%#v", out.Files[1], meta)
	}
}

func TestDesktopDelegateHandlerRejectsIncompletePreferStoreRef(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desktop-token")
	oldFiles := botFiles
	botFiles = &botfiles.Store{Dir: t.TempDir()}
	t.Cleanup(func() { botFiles = oldFiles })
	// Create without Append — SHA empty, Complete false.
	meta, _, err := botFiles.Create("tenant-a", "alice", "", "", "shot.png", "image/png", 100)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Complete || meta.SHA256 != "" {
		t.Fatalf("fixture must be incomplete: %#v", meta)
	}
	mem := &botSettingsMem{value: `{"bots":[
		{"id":"bot_main","name":"主","owner_user_id":"alice","instance_id":"inst_main","created_at":"2026-01-01T00:00:00Z"},
		{"id":"bot_test","name":"测试员","owner_user_id":"alice","instance_id":"inst_test","created_at":"2026-02-01T00:00:00Z"}
	]}`}
	svc := botmgmt.NewService(mem)
	svc.MailFileDir = t.TempDir()
	body := `{"tenant_id":"tenant-a","user_id":"alice","instance_id":"inst_main","target":"测试员","text":"看图","order":"打开图","artifacts":["/home/desktop/shot.png"],"files":[{"name":"shot.png","ref":"` + meta.ID + `"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/delegate", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer desktop-token")
	rec := httptest.NewRecorder()
	PostDesktopDelegateHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "BOT_FILE_INCOMPLETE") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestDesktopDelegateHandlerKeepsHumanTextAndOrderApart(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desktop-token")
	mem := &botSettingsMem{value: `{"bots":[
		{"id":"bot_main","name":"主","owner_user_id":"alice","instance_id":"inst_main","created_at":"2026-01-01T00:00:00Z"},
		{"id":"bot_pub","name":"发布员","owner_user_id":"alice","instance_id":"inst_pub","created_at":"2026-02-01T00:00:00Z"}
	]}`}
	svc := botmgmt.NewService(mem)
	body := `{"tenant_id":"tenant-a","user_id":"alice","instance_id":"inst_main","target":"发布员","text":"测试 TipCalc。\n第二步：安装 APK 并核对小费。","brief":"测试 TipCalc","order":"测试 TipCalc。\n第二步：安装 APK 并核对小费。"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/delegate", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer desktop-token")
	rec := httptest.NewRecorder()
	PostDesktopDelegateHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out botmgmt.BotCrossNote
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Text != "测试 TipCalc" || out.Order != "测试 TipCalc。\n第二步：安装 APK 并核对小费。" {
		t.Fatalf("text/order = %#v", out)
	}
}

// dockerDesktopFake is one Docker service that answers the desktop calls Hub
// makes. novnc is the noVNC address it reports, "" when it reports none. The
// returned counter counts the stop calls that reached it.
func dockerDesktopFake(t *testing.T, novnc string) (*httptest.Server, *int32) {
	t.Helper()
	var stops int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/desktops/ensure":
			writeJSON(w, http.StatusOK, map[string]string{"status": "running"})
		case "/v1/desktops/session":
			writeJSON(w, http.StatusOK, map[string]string{
				"cdp_url":   "http://dockerd.example:19020",
				"display":   ":1",
				"novnc_url": novnc,
			})
		case "/v1/desktops/stop":
			atomic.AddInt32(&stops, 1)
			writeJSON(w, http.StatusOK, map[string]string{"container": "desk-1", "status": "stopped"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &stops
}

// desktopPoolFake registers one Docker service for every user in tenant-a.
func desktopPoolFake(t *testing.T, system *desktopSettingsMem, baseURL string) *desktoppool.Pool {
	t.Helper()
	pool := desktoppool.New(system, nil)
	server, err := pool.CreateServer(context.Background(), "tenant-a", desktoppool.Server{Name: "srv", BaseURL: baseURL, AccessToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(context.Background(), "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	return pool
}

func adminRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	return req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{Scope: "tenant", TenantID: "tenant-a"}))
}

func desktopViewRequest(body string) *http.Request {
	return adminRequest(http.MethodPost, "/api/admin/desktop-services/desktops/view", body)
}

func TestDesktopViewAdminHandlerReturnsGatedNovnc(t *testing.T) {
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := desktopPoolFake(t, newDesktopSettingsMem(), docker.URL)
	bots := botmgmt.NewService(&botSettingsMem{})

	rec := httptest.NewRecorder()
	PostDesktopViewAdminHandler(pool, bots).ServeHTTP(rec, desktopViewRequest(`{"user_id":"alice"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Novnc string `json:"novnc_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// The Docker-side token must stay behind Hub, not reach the browser.
	if !strings.HasPrefix(out.Novnc, "/api/v1/desktop-handoff/") || strings.Contains(out.Novnc, "dockerd.example") {
		t.Fatalf("novnc_url=%q", out.Novnc)
	}
	if bots.DesktopViewURL("tenant-a", "alice") != out.Novnc {
		t.Fatalf("view not remembered: %q", bots.DesktopViewURL("tenant-a", "alice"))
	}
}

func TestDesktopViewAdminHandlerRejectsMissingNovnc(t *testing.T) {
	docker, _ := dockerDesktopFake(t, "")
	pool := desktopPoolFake(t, newDesktopSettingsMem(), docker.URL)

	rec := httptest.NewRecorder()
	PostDesktopViewAdminHandler(pool, botmgmt.NewService(&botSettingsMem{})).ServeHTTP(rec, desktopViewRequest(`{"user_id":"alice"}`))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "DESKTOP_NOVNC_UNAVAILABLE") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDesktopStopAdminHandlerForgetsNovncView(t *testing.T) {
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := desktopPoolFake(t, newDesktopSettingsMem(), docker.URL)
	bots := botmgmt.NewService(&botSettingsMem{})
	bots.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6080/vnc.html?autoconnect=1")
	if bots.DesktopViewURL("tenant-a", "alice") == "" {
		t.Fatal("view was not recorded")
	}

	rec := httptest.NewRecorder()
	PostDesktopStopAdminHandler(pool, bots).ServeHTTP(rec, adminRequest(http.MethodPost, "/api/admin/desktop-services/desktops/stop", `{"user_id":"alice"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if bots.DesktopViewURL("tenant-a", "alice") != "" {
		t.Fatalf("view survived the stop: %q", bots.DesktopViewURL("tenant-a", "alice"))
	}
}

func TestDesktopStopAdminHandlerKeepsIsolatedBotView(t *testing.T) {
	docker, stops := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := desktopPoolFake(t, newDesktopSettingsMem(), docker.URL)
	bots := botmgmt.NewService(&botSettingsMem{})
	user := "alice::desk::bot_2"
	bots.NoteDesktopView("tenant-a", user, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool.NoteBotGUIUse("tenant-a", user, "http://dockerd.example:6080/vnc.html?autoconnect=1")

	rec := httptest.NewRecorder()
	PostDesktopStopAdminHandler(pool, bots).ServeHTTP(rec, adminRequest(http.MethodPost, "/api/admin/desktop-services/desktops/stop", `{"user_id":"alice::desk::bot_2"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"idle"`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if bots.DesktopViewURL("tenant-a", user) == "" {
		t.Fatal("admin stop hid an isolated bot display that stays up")
	}
	if at, _ := pool.BotGUIUse("tenant-a", user); at.IsZero() {
		t.Fatal("admin stop cleared the bot screen record")
	}
	if got := atomic.LoadInt32(stops); got != 0 {
		t.Fatalf("docker stops=%d, a bot display is not stopped here", got)
	}
}

func TestPostDesktopStopReportsIsolatedDisplayIdle(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desktop-api-token")
	pool := desktoppool.New(newDesktopSettingsMem(), nil)
	bots := botmgmt.NewService(&botSettingsMem{})
	call := func(user string) string {
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"tenant_id":"tenant-a","user_id":"`+user+`","instance_id":"inst"}`))
		req.Header.Set("Authorization", "Bearer desktop-api-token")
		rec := httptest.NewRecorder()
		PostDesktopStopHandler(pool, bots).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("user %s status=%d body=%s", user, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := call("alice::desk::bot_2"); !strings.Contains(body, `"status":"idle"`) {
		t.Fatalf("isolated stop body=%s", body)
	}
	if body := call("alice"); !strings.Contains(body, `"status":"stopped"`) {
		t.Fatalf("owner stop body=%s", body)
	}
}

// adminCheckedDesktop runs the admin VNC check for one user and returns the
// botmgmt service that now holds the desktop.
func adminCheckedDesktop(t *testing.T, system *desktopSettingsMem, pool *desktoppool.Pool, base time.Time) *botmgmt.Service {
	t.Helper()
	bots := botmgmt.NewService(system)
	bots.Desktop = botDesktopControl{pool: pool}
	bots.Now = func() time.Time { return base }
	rec := httptest.NewRecorder()
	PostDesktopViewAdminHandler(pool, bots).ServeHTTP(rec, desktopViewRequest(`{"user_id":"alice"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	return bots
}

func TestDesktopAdminCheckKeepsTheDesktopAlive(t *testing.T) {
	base := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)
	system := newDesktopSettingsMem()
	docker, stops := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	bots := adminCheckedDesktop(t, system, desktopPoolFake(t, system, docker.URL), base)
	// A bot command finishing now must leave the watched desktop up.
	stopped, err := bots.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil || stopped {
		t.Fatalf("stopped=%v err=%v, the admin's desktop was pulled away", stopped, err)
	}
	if got := atomic.LoadInt32(stops); got != 0 {
		t.Fatalf("docker stops=%d, want 0 while an admin watches", got)
	}

	// The hold expires on its own, so an idle desktop can stop again.
	bots.Now = func() time.Time { return base.Add(botmgmt.AdminDesktopViewHold + time.Minute) }
	stopped, err = bots.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v, an expired hold must release the desktop", stopped, err)
	}
	if got := atomic.LoadInt32(stops); got != 1 {
		t.Fatalf("docker stops=%d, want 1 after the hold expired", got)
	}
}

func TestDesktopAdminCheckSurvivesHubRestart(t *testing.T) {
	base := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)
	system := newDesktopSettingsMem()
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	adminCheckedDesktop(t, system, desktopPoolFake(t, system, docker.URL), base)

	// A restart must not blank the picture the admin is still watching.
	restarted := botmgmt.NewService(system)
	restarted.Now = func() time.Time { return base.Add(time.Minute) }
	stopped, err := restarted.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil || stopped {
		t.Fatalf("stopped=%v err=%v, the admin hold did not survive a restart", stopped, err)
	}
}

func TestDesktopAdminStopEndsTheHold(t *testing.T) {
	base := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)
	system := newDesktopSettingsMem()
	docker, stops := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := desktopPoolFake(t, system, docker.URL)
	bots := adminCheckedDesktop(t, system, pool, base)

	// The admin stops the desktop on purpose: that outranks the hold.
	rec := httptest.NewRecorder()
	PostDesktopStopAdminHandler(pool, bots).ServeHTTP(rec, adminRequest(http.MethodPost, "/api/admin/desktop-services/desktops/stop", `{"user_id":"alice"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("stop status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := atomic.LoadInt32(stops); got != 1 {
		t.Fatalf("docker stops=%d, want 1 after the admin stopped it", got)
	}
}

// desktopTestUsers is an in-memory user repository for the view handler's
// authorized-user list; the tenant filter mirrors ListByTenant semantics.
type desktopTestUsers struct{ items []*store.User }

func (u desktopTestUsers) Create(context.Context, *store.User) error               { return nil }
func (u desktopTestUsers) GetByID(context.Context, string) (*store.User, error)    { return nil, nil }
func (u desktopTestUsers) GetByEmail(context.Context, string) (*store.User, error) { return nil, nil }
func (u desktopTestUsers) GetByTenantEmail(context.Context, string, string) (*store.User, error) {
	return nil, nil
}
func (u desktopTestUsers) List(context.Context) ([]*store.User, error) { return u.items, nil }
func (u desktopTestUsers) ListByTenant(_ context.Context, tenantID string) ([]*store.User, error) {
	if tenantID == "tenant-a" {
		return u.items, nil
	}
	return nil, nil
}
func (u desktopTestUsers) DeleteByEmail(context.Context, string) error               { return nil }
func (u desktopTestUsers) DeleteByTenantEmail(context.Context, string, string) error { return nil }
func (u desktopTestUsers) UpdateSmartRoute(context.Context, string, bool) error      { return nil }
func (u desktopTestUsers) MarkEmailVerified(context.Context, string, string) error   { return nil }
func (u desktopTestUsers) GetByTenantIdentity(context.Context, string, string, string) (*store.User, error) {
	return nil, nil
}
func (u desktopTestUsers) ListIdentitiesByUser(context.Context, string, string) ([]*store.UserIdentity, error) {
	return nil, nil
}
func (u desktopTestUsers) UpsertIdentity(context.Context, *store.UserIdentity) error { return nil }

// desktopUserPool builds a pool whose tenant-a assignments are exactly items.
func desktopUserPool(t *testing.T, system *desktopSettingsMem, items []desktoppool.Assignment) *desktoppool.Pool {
	t.Helper()
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := desktoppool.New(system, nil)
	server, err := pool.CreateServer(context.Background(), "tenant-a", desktoppool.Server{Name: "srv", BaseURL: docker.URL, AccessToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		item.ServerID = server.ID
		if _, err := pool.CreateAssignment(context.Background(), "tenant-a", item); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func TestDesktopServicesViewListsOnlyAuthorizedUsers(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: "alice", TenantID: "tenant-a", Email: "alice@example.com"},
		{ID: "bob", TenantID: "tenant-a", Email: "bob@example.com"},
		{ID: "llmsys", TenantID: "tenant-a", Email: "sys_user@example.com"},
	}
	system := newDesktopSettingsMem()
	users := desktopTestUsers{items: tenantUsers}

	// Both people are in 开通范围, but only alice has a Docker assignment.
	// The dropdown lists alice: bob's desktop call would fail, and the system
	// user is never a candidate.
	pool := desktopUserPool(t, system, []desktoppool.Assignment{{Scope: desktoppool.ScopeUser, TargetID: "alice"}})
	bots := grantBotScope(t, system, nil,
		botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "alice"},
		botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "bob"},
	)
	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, users, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Users []desktoppool.AuthorizedUser `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Users) != 1 || out.Users[0].ID != "alice" || out.Users[0].Label != "alice@example.com" {
		t.Fatalf("users=%s want alice only", mustJSONOrNil(out.Users))
	}
}

func TestDesktopServicesViewGlobalAssignmentCoversEveryone(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: "alice", TenantID: "tenant-a", Email: "alice@example.com"},
		{ID: "bob", TenantID: "tenant-a", Email: "bob@example.com"},
	}
	system := newDesktopSettingsMem()
	pool := desktopUserPool(t, system, []desktoppool.Assignment{{Scope: desktoppool.ScopeGlobal}})
	bots := grantBotScope(t, system, nil, botmgmt.Grant{Scope: botmgmt.ScopeGlobal})
	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Users []desktoppool.AuthorizedUser `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Users) != 2 {
		t.Fatalf("users=%s, want every tenant user", mustJSONOrNil(out.Users))
	}
}

func TestDesktopServicesViewListsOnlyBotScope(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: "alice", TenantID: "tenant-a", Email: "alice@example.com"},
		{ID: "bob", TenantID: "tenant-a", Email: "bob@example.com"},
		{ID: "carol", TenantID: "tenant-a", Email: "carol@example.com"},
		{ID: "sam", TenantID: "tenant-a", Email: "sam@example.com"},
	}
	system := newDesktopSettingsMem()
	// A global Docker assignment would otherwise list the whole tenant.
	// 开通范围 keeps alice, and carol through her parent department.
	pool := desktopUserPool(t, system, []desktoppool.Assignment{{Scope: desktoppool.ScopeGlobal}})
	dir := desktopGrantDir{
		email:   map[string]string{"alice": "alice@example.com", "carol": "carol@example.com", "sam": "sam@example.com"},
		group:   map[string]string{"alice@example.com": "eng", "carol@example.com": "eng-child", "sam@example.com": "sales"},
		parents: map[string]string{"eng-child": "eng"},
	}
	bots := grantBotScope(t, system, dir,
		botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "alice"},
		botmgmt.Grant{Scope: botmgmt.ScopeDepartment, TargetID: "eng"},
	)
	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Users []desktoppool.AuthorizedUser `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Users) != 2 || out.Users[0].ID != "alice" || out.Users[0].Label != "alice@example.com" || out.Users[1].ID != "carol" || out.Users[1].Label != "carol@example.com" {
		t.Fatalf("users=%s, want alice and carol", mustJSONOrNil(out.Users))
	}
}

func TestDesktopServicesViewTrimsUserIDBeforeScopeMatch(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: " alice ", TenantID: "tenant-a", Email: " alice@example.com "},
	}
	system := newDesktopSettingsMem()
	pool := desktopUserPool(t, system, []desktoppool.Assignment{{Scope: desktoppool.ScopeUser, TargetID: "alice"}})
	bots := grantBotScope(t, system, nil, botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "alice"})
	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Users []desktoppool.AuthorizedUser `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Users) != 1 || out.Users[0].ID != "alice" || out.Users[0].Label != "alice@example.com" {
		t.Fatalf("users=%s, want the trimmed user", mustJSONOrNil(out.Users))
	}
	if strings.Contains(rec.Body.String(), `"email"`) {
		t.Fatalf("body leaked the directory email: %s", rec.Body.String())
	}
}

func TestDesktopServicesViewDepartmentGrantUsesAdminTenant(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: "carol", TenantID: "tenant-a", Email: "carol@example.com"},
		{ID: "sam", TenantID: "tenant-a", Email: "sam@example.com"},
	}
	system := newDesktopSettingsMem()
	// The directory answers only when the security context carries tenant-a,
	// which is the admin's tenant. A raw request context would miss both.
	dir := tenantScopedDir{
		want:  "tenant-a",
		email: map[string]string{"carol": "carol@example.com", "sam": "sam@example.com"},
		group: map[string]string{"carol@example.com": "eng", "sam@example.com": "sales"},
	}
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := desktoppool.New(system, dir)
	server, err := pool.CreateServer(context.Background(), "tenant-a", desktoppool.Server{Name: "srv", BaseURL: docker.URL, AccessToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(context.Background(), "tenant-a", desktoppool.Assignment{
		Scope: desktoppool.ScopeDepartment, TargetID: "eng", ServerID: server.ID,
	}); err != nil {
		t.Fatal(err)
	}
	bots := grantBotScope(t, system, dir, botmgmt.Grant{Scope: botmgmt.ScopeDepartment, TargetID: "eng"})
	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Users []desktoppool.AuthorizedUser `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Users) != 1 || out.Users[0].ID != "carol" || out.Users[0].Label != "carol@example.com" {
		t.Fatalf("users=%s, want carol", mustJSONOrNil(out.Users))
	}
}

func TestDesktopServicesViewEmptyWhenBotScopeIsOff(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: "alice", TenantID: "tenant-a", Email: "alice@example.com"},
		{ID: "bob", TenantID: "tenant-a", Email: "bob@example.com"},
	}
	system := newDesktopSettingsMem()
	pool := desktopUserPool(t, system, []desktoppool.Assignment{{Scope: desktoppool.ScopeGlobal}})
	// A grant for someone else puts the scope into restricted mode.
	bots := botmgmt.NewService(system)
	if _, err := bots.CreateGrant(context.Background(), "tenant-a", botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "zoe"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Users   []desktoppool.AuthorizedUser `json:"users"`
		Servers []struct {
			Name string `json:"name"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Users) != 0 {
		t.Fatalf("users=%s, 开通范围 off lists nobody", mustJSONOrNil(out.Users))
	}
	if len(out.Servers) != 1 {
		t.Fatalf("servers=%s, the Docker service list stays", mustJSONOrNil(out.Servers))
	}
}

// grantBotScope records 开通范围 grants on the same settings store the pool uses.
func grantBotScope(t *testing.T, system *desktopSettingsMem, dir botmgmt.Directory, grants ...botmgmt.Grant) *botmgmt.Service {
	t.Helper()
	bots := botmgmt.NewService(system)
	bots.Directory = dir
	for _, item := range grants {
		if _, err := bots.CreateGrant(context.Background(), "tenant-a", item); err != nil {
			t.Fatal(err)
		}
	}
	return bots
}

// desktopGrantDir resolves the department chain the 开通范围 filter walks.
type desktopGrantDir struct {
	email   map[string]string
	group   map[string]string
	parents map[string]string
}

func (d desktopGrantDir) Email(_ context.Context, userID string) (string, error) {
	return d.email[userID], nil
}
func (d desktopGrantDir) GroupID(_ context.Context, email string) (string, error) {
	return d.group[email], nil
}
func (d desktopGrantDir) ParentID(_ context.Context, groupID string) (string, error) {
	return d.parents[groupID], nil
}

// tenantScopedDir is a department directory that answers only for want.
// Group rows in the security store are selected the same way.
type tenantScopedDir struct {
	want  string
	email map[string]string
	group map[string]string
}

func (d tenantScopedDir) Email(ctx context.Context, userID string) (string, error) {
	if security.TenantIDFromContext(ctx) != d.want {
		return "", nil
	}
	return d.email[userID], nil
}

func (d tenantScopedDir) GroupID(ctx context.Context, email string) (string, error) {
	if security.TenantIDFromContext(ctx) != d.want {
		return "", nil
	}
	return d.group[email], nil
}

func (d tenantScopedDir) ParentID(ctx context.Context, groupID string) (string, error) {
	if security.TenantIDFromContext(ctx) != d.want {
		return "", nil
	}
	return "", nil
}

// pinSetSettings stores the srv link, then refuses the pin write.
type pinSetSettings struct {
	values map[string]string
	sets   int
}

func (m *pinSetSettings) Get(_ context.Context, key string) (string, error) {
	value, ok := m.values[key]
	if !ok {
		return "", context.Canceled
	}
	return value, nil
}

func (m *pinSetSettings) Set(_ context.Context, key, valueJSON string) error {
	m.sets++
	if m.sets > 1 {
		return errors.New("store down")
	}
	if m.values == nil {
		m.values = map[string]string{}
	}
	m.values[key] = valueJSON
	return nil
}

func TestUserAssignmentRollsBackWhenTheNodePinIsNotStored(t *testing.T) {
	poolSettings := newDesktopSettingsMem()
	pool := desktoppool.New(poolSettings, nil)
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, store.DefaultTenantID, desktoppool.Server{
		Name: "lab", BaseURL: desktoppool.NodeBaseURL("dn_lab"), AccessToken: "tok", NodeID: "dn_lab",
	})
	if err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(&pinSetSettings{})
	if err := bots.AttachNodeSrv(ctx, store.DefaultTenantID, "dn_lab", "http://srv.dn_lab.node.invalid", "admin"); err != nil {
		t.Fatal(err)
	}
	body := `{"scope":"user","target_id":"alice","server_id":"` + server.ID + `"}`
	rec := httptest.NewRecorder()
	PostDesktopAssignmentAdminHandler(pool, bots).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/desktop-services/assignments", strings.NewReader(body)))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "NODE_PIN") {
		t.Fatalf("assign %d %s", rec.Code, rec.Body.String())
	}
	view, err := pool.View(ctx, store.DefaultTenantID)
	if err != nil || len(view.Assignments) != 0 {
		t.Fatalf("assignments = %+v err %v", view.Assignments, err)
	}
}

func TestUserAssignmentToADesktopWithoutSrvStays(t *testing.T) {
	pool := desktoppool.New(newDesktopSettingsMem(), nil)
	ctx := context.Background()
	server, err := pool.CreateServer(ctx, store.DefaultTenantID, desktoppool.Server{
		Name: "lab", BaseURL: desktoppool.NodeBaseURL("dn_lab"), AccessToken: "tok", NodeID: "dn_lab",
	})
	if err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(newDesktopSettingsMem())
	body := `{"scope":"user","target_id":"alice","server_id":"` + server.ID + `"}`
	rec := httptest.NewRecorder()
	PostDesktopAssignmentAdminHandler(pool, bots).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/admin/desktop-services/assignments", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign %d %s", rec.Code, rec.Body.String())
	}
	view, err := pool.View(ctx, store.DefaultTenantID)
	if err != nil || len(view.Assignments) != 1 {
		t.Fatalf("assignments = %+v err %v", view.Assignments, err)
	}
}

func mustJSONOrNil(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "<unserializable>"
	}
	return string(raw)
}

// guiDesktopRecorder keeps the session bodies a desktop-environment computer
// received, so a test can prove the pool named the Android bot or the
// registered computer instead of the owner's Linux screen.
type guiDesktopRecorder struct {
	mu     sync.Mutex
	bodies []map[string]any
}

// guiDesktopFake serves the two calls a desktop-environment computer
// answers: ensure (the screen is up as soon as the machine answers) and
// session. display is the adb serial for an Android bot, or a display name
// for a computer.
func guiDesktopFake(t *testing.T, novnc, display string) (*httptest.Server, *guiDesktopRecorder) {
	t.Helper()
	rec := &guiDesktopRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/desktops/ensure":
			writeJSON(w, http.StatusOK, map[string]string{"status": "running"})
		case "/v1/desktops/session":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rec.mu.Lock()
			rec.bodies = append(rec.bodies, body)
			rec.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]string{
				"cdp_url":   "http://dockerd.example:19020",
				"display":   display,
				"novnc_url": novnc,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, rec
}

func (r *guiDesktopRecorder) sessionBodies() []map[string]any {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.bodies...)
}

// nodeAwarePool is a pool whose nodes all answer as live desktop
// environments. info supplies each node's computer name, device kind, and
// host OS; every node dials the plain HTTP client, which keeps the tunnel
// out of these tests.
func nodeAwarePool(system *desktopSettingsMem, info func(nodeID string) (string, string, string, string)) *desktoppool.Pool {
	pool := desktoppool.New(system, nil)
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		// A transport is required: a nil one is how the pool detects a
		// missing tunnel.
		return &http.Client{Transport: http.DefaultTransport}
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return true }
	pool.NodeInfo = func(_ context.Context, _ string, nodeID string) (string, string, string, string) {
		if info == nil {
			return "", "", "", ""
		}
		return info(nodeID)
	}
	return pool
}

func TestDesktopServicesViewListsEveryCheckDesktop(t *testing.T) {
	tenantUsers := []*store.User{
		{ID: "alice", TenantID: "tenant-a", Email: "alice@example.com"},
		{ID: "bob", TenantID: "tenant-a", Email: "bob@example.com"},
	}
	system := newDesktopSettingsMem()
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := nodeAwarePool(system, func(nodeID string) (string, string, string, string) {
		switch nodeID {
		case "node_mac":
			return "MacBook", "gui", "macos", "macos"
		case "node_sim":
			return "MacBook", "gui", "ios_simulator", "macos"
		}
		return "", "", "", ""
	})
	ctx := context.Background()
	dockerServer, err := pool.CreateServer(ctx, "tenant-a", desktoppool.Server{Name: "dockerd", BaseURL: docker.URL, AccessToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: dockerServer.ID}); err != nil {
		t.Fatal(err)
	}
	// Bob's own computers: a Mac and the iOS simulator on it. Attaching the
	// simulator second makes it his active desktop; the Mac stays owned.
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "bob", desktoppool.Server{Name: "MacBook", BaseURL: docker.URL, NodeID: "node_mac", AccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "bob", desktoppool.Server{Name: "MacBook Sim", BaseURL: docker.URL, NodeID: "node_sim", AccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	botRecord := `{"bots":[{"id":"bot_1","name":"Bot 1","owner_user_id":"alice","instance_id":"inst_1","created_at":"2026-01-01T00:00:00Z","desktop_mode":"isolated","desktop_type":"android_phone"}],"grants":[{"id":"g1","scope":"global"}]}`
	if err := system.Set(ctx, "tenant:tenant-a:"+botmgmt.SettingsKey, botRecord); err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(system)

	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Desktops []adminCheckDesktop `json:"desktops"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]adminCheckDesktop, len(out.Desktops))
	for _, item := range out.Desktops {
		byID[item.ID] = item
	}
	alice := byID["user:alice"]
	if alice.Kind != "linux" || !alice.Start || !alice.Stop || !alice.View || !alice.Online {
		t.Fatalf("alice=%s, want a live Linux desktop with every action", mustJSONOrNil(alice))
	}
	bot := byID["bot:bot_1"]
	if bot.Kind != "android_phone" || bot.BotName != "Bot 1" || !bot.Start || bot.Stop || !bot.View {
		t.Fatalf("bot=%s, want the Android display that wakes but does not stop", mustJSONOrNil(bot))
	}
	// Bob's active desktop is the newest owned computer; the Mac remains a
	// second entry so both of his screens can be checked.
	bobPrimary := byID["user:bob"]
	if bobPrimary.Kind != "ios_simulator" || bobPrimary.NodeName != "MacBook" || bobPrimary.Platform != "macos" || !bobPrimary.View || bobPrimary.Start || bobPrimary.Stop {
		t.Fatalf("bob primary=%s, want the active iOS simulator", mustJSONOrNil(bobPrimary))
	}
	var bobEntries []adminCheckDesktop
	for _, item := range out.Desktops {
		if item.UserID == "bob" {
			bobEntries = append(bobEntries, item)
		}
	}
	if len(bobEntries) != 2 {
		t.Fatalf("bob desktops=%s, want the active simulator and the Mac", mustJSONOrNil(bobEntries))
	}
	macFound := false
	for _, item := range bobEntries {
		if item.ID != "user:bob" && item.Kind == "macos" && item.NodeName == "MacBook" && item.ServerID != "" {
			macFound = true
		}
	}
	if !macFound {
		t.Fatalf("bob desktops=%s, want the owned Mac as its own entry", mustJSONOrNil(bobEntries))
	}
}

// TestDesktopServicesViewNamesWindowsAndLinuxComputers pins the one thing a
// device kind cannot say: both a Windows PC and a Linux PC drive their own
// screen (the empty device kind), so the host platform is what names them.
func TestDesktopServicesViewNamesWindowsAndLinuxComputers(t *testing.T) {
	tenantUsers := []*store.User{{ID: "carol", TenantID: "tenant-a", Email: "carol@example.com"}}
	system := newDesktopSettingsMem()
	docker, _ := dockerDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1")
	pool := nodeAwarePool(system, func(nodeID string) (string, string, string, string) {
		switch nodeID {
		case "node_win":
			return "WorkPC", "gui", "", "windows"
		case "node_linux":
			return "BuildBox", "gui", "", "linux"
		}
		return "", "", "", ""
	})
	ctx := context.Background()
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "carol", desktoppool.Server{Name: "WorkPC", BaseURL: docker.URL, NodeID: "node_win", AccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	// Attaching the Linux box second makes it carol's active desktop; the
	// Windows PC stays listed as her other computer.
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "carol", desktoppool.Server{Name: "BuildBox", BaseURL: docker.URL, NodeID: "node_linux", AccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	bots := grantBotScope(t, system, nil, botmgmt.Grant{Scope: botmgmt.ScopeUser, TargetID: "carol"})

	rec := httptest.NewRecorder()
	GetDesktopServicesAdminHandler(pool, desktopTestUsers{items: tenantUsers}, bots).ServeHTTP(rec, adminRequest(http.MethodGet, "/api/admin/desktop-services", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Desktops []adminCheckDesktop `json:"desktops"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	platformByNode := map[string]string{}
	kindByNode := map[string]string{}
	for _, item := range out.Desktops {
		if item.UserID != "carol" || item.NodeID == "" {
			continue
		}
		platformByNode[item.NodeID] = item.Platform
		kindByNode[item.NodeID] = item.Kind
	}
	if platformByNode["node_win"] != "windows" || kindByNode["node_win"] != "host" {
		t.Fatalf("windows entry=%v/%q, want the host kind with the windows platform", platformByNode, kindByNode["node_win"])
	}
	if platformByNode["node_linux"] != "linux" || kindByNode["node_linux"] != "host" {
		t.Fatalf("linux entry=%v/%q, want the host kind with the linux platform", platformByNode, kindByNode["node_linux"])
	}
}

func TestDesktopViewAdminHandlerUsesTheBotDesktopKind(t *testing.T) {
	system := newDesktopSettingsMem()
	ctx := context.Background()
	botRecord := `{"bots":[{"id":"bot_1","name":"Bot 1","owner_user_id":"alice","instance_id":"inst_1","created_at":"2026-01-01T00:00:00Z","desktop_mode":"isolated","desktop_type":"android_phone"}],"grants":[{"id":"g1","scope":"global"}]}`
	if err := system.Set(ctx, "tenant:tenant-a:"+botmgmt.SettingsKey, botRecord); err != nil {
		t.Fatal(err)
	}
	fake, recorded := guiDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1", "127.0.0.1:5555")
	pool := desktoppool.New(system, nil)
	server, err := pool.CreateServer(ctx, "tenant-a", desktoppool.Server{Name: "dockerd", BaseURL: fake.URL, AccessToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CreateAssignment(ctx, "tenant-a", desktoppool.Assignment{Scope: desktoppool.ScopeGlobal, ServerID: server.ID}); err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(system)

	rec := httptest.NewRecorder()
	PostDesktopViewAdminHandler(pool, bots).ServeHTTP(rec, desktopViewRequest(`{"user_id":"alice","bot_id":"bot_1","desktop_type":"android_phone"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", rec.Code, rec.Body.String())
	}
	bodies := recorded.sessionBodies()
	if len(bodies) != 1 {
		t.Fatalf("session calls=%d, want one", len(bodies))
	}
	if got := bodies[0]["user_id"]; got != "alice::desk::bot_1" {
		t.Fatalf("session user=%v, want the bot's own display", got)
	}
	if got := bodies[0]["desktop_type"]; got != "android_phone" {
		t.Fatalf("session desktop_type=%v, want the bot's kind", got)
	}
	var out struct {
		Novnc string `json:"novnc_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Novnc == "" {
		t.Fatalf("novnc=%q err=%v, want the gated page", out.Novnc, err)
	}
}

func TestDesktopCreateAdminHandlerOpensARegisteredComputer(t *testing.T) {
	system := newDesktopSettingsMem()
	ctx := context.Background()
	fake, recorded := guiDesktopFake(t, "http://dockerd.example:6080/vnc.html?autoconnect=1", ":1")
	pool := nodeAwarePool(system, func(nodeID string) (string, string, string, string) {
		if nodeID == "node_mac" {
			return "MacBook", "gui", "macos", "macos"
		}
		return "", "", "", ""
	})
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "bob", desktoppool.Server{Name: "MacBook", BaseURL: fake.URL, NodeID: "node_mac", AccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(system)

	rec := httptest.NewRecorder()
	PostDesktopCreateAdminHandler(pool, bots).ServeHTTP(rec, adminRequest(http.MethodPost, "/api/admin/desktop-services/desktops", `{"user_id":"bob","node_id":"node_mac"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out desktoppool.Desktop
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != "running" || out.ServerName != "MacBook" {
		t.Fatalf("desktop=%s, want the Mac's session", mustJSONOrNil(out))
	}
	bodies := recorded.sessionBodies()
	if len(bodies) != 1 || bodies[0]["user_id"] != "bob" {
		t.Fatalf("session bodies=%v, want one call for bob", bodies)
	}
}

func TestDesktopStopRejectsADesktopThatStopsItself(t *testing.T) {
	pool := desktopUserPool(t, newDesktopSettingsMem(), []desktoppool.Assignment{{Scope: desktoppool.ScopeGlobal}})
	bots := botmgmt.NewService(newDesktopSettingsMem())
	rec := httptest.NewRecorder()
	PostDesktopStopAdminHandler(pool, bots).ServeHTTP(rec, adminRequest(http.MethodPost, "/api/admin/desktop-services/desktops/stop", `{"user_id":"alice","bot_id":"bot_1"}`))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stop status=%d body=%s, want 409", rec.Code, rec.Body.String())
	}
}

// iosSimulatorFake is one desktop-environment computer that drives a screen
// and no browser: its session has a picture but no CDP, like the iOS
// Simulator.
func iosSimulatorFake(t *testing.T, novnc, udid string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/desktops/ensure":
			writeJSON(w, http.StatusOK, map[string]string{"status": "running"})
		case "/v1/desktops/session":
			writeJSON(w, http.StatusOK, map[string]any{
				"display":       udid,
				"novnc_url":     novnc,
				"desktop_type":  "ios_simulator",
				"desktop_state": "running",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestDesktopViewAdminHandlerOpensAnIOSSimulator(t *testing.T) {
	system := newDesktopSettingsMem()
	ctx := context.Background()
	novnc := "http://127.0.0.1:28006/v1/desktops/frame/ticket/view.html"
	fake := iosSimulatorFake(t, novnc, "SIM-UDID")
	pool := nodeAwarePool(system, func(nodeID string) (string, string, string, string) {
		if nodeID == "node_sim" {
			return "MacBook", "gui", "ios_simulator", "macos"
		}
		return "", "", "", ""
	})
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "bob", desktoppool.Server{Name: "MacBook Sim", BaseURL: fake.URL, NodeID: "node_sim", AccessToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	bots := botmgmt.NewService(system)

	rec := httptest.NewRecorder()
	PostDesktopViewAdminHandler(pool, bots).ServeHTTP(rec, desktopViewRequest(`{"user_id":"bob","node_id":"node_sim"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s, want the simulator picture", rec.Code, rec.Body.String())
	}
	var out struct {
		Novnc string `json:"novnc_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Novnc == "" {
		t.Fatalf("novnc=%q err=%v, want the gated simulator page", out.Novnc, err)
	}
}

func TestDesktopEnvPlatformNormalizesTheHostOS(t *testing.T) {
	cases := map[string]string{
		"windows": "windows",
		"Windows": "windows",
		" linux ": "linux",
		"darwin":  "macos",
		"macOS":   "macos",
		"":        "",
		"freebsd": "",
	}
	for raw, want := range cases {
		if got := desktopEnvPlatform(raw); got != want {
			t.Fatalf("desktopEnvPlatform(%q)=%q, want %q", raw, got, want)
		}
	}
}
