package botmgmt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

type memSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *memSettings) Get(_ context.Context, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.m[key]
	if !ok {
		return "", nil
	}
	return value, nil
}

func (m *memSettings) Set(_ context.Context, key, valueJSON string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]string{}
	}
	m.m[key] = valueJSON
	return nil
}

func TestBotIsMaClawSrvInstance(t *testing.T) {
	var gotAuth, gotName string
	var gotAllow bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/instances":
			var body struct {
				Name               string `json:"name"`
				AllowInvalidConfig bool   `json:"allow_invalid_config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotName = body.Name
			gotAllow = body.AllowInvalidConfig
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"inst_duty","name":"duty"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/instances/inst_duty":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"inst_duty"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_duty":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances":
			_, _ = w.Write([]byte(`{"items":[{},{}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(&memSettings{})
	svc.HTTP = srv.Client()
	ctx := context.Background()
	view, err := svc.SaveConnection(ctx, "tenant-a", srv.URL, "secret-token", true)
	if err != nil {
		t.Fatal(err)
	}
	if !view.TokenSet || view.BaseURL != srv.URL {
		t.Fatalf("view = %#v", view)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "secret-token") {
		t.Fatal("settings view returned the access token")
	}

	bot, err := svc.CreateBot(ctx, "tenant-a", "duty", "night desk")
	if err != nil {
		t.Fatal(err)
	}
	if bot.InstanceID != "inst_duty" || gotName != "duty" || !gotAllow {
		t.Fatalf("bot=%#v name=%s allow=%v", bot, gotName, gotAllow)
	}
	if gotAuth != "Bearer secret-token" {
		t.Fatalf("auth = %q", gotAuth)
	}
	updated, err := svc.UpdateBot(ctx, "tenant-a", bot.ID, "duty renamed", "day desk")
	if err != nil || updated.Name != "duty renamed" || updated.InstanceID != "inst_duty" {
		t.Fatalf("updated=%#v err=%v", updated, err)
	}
	count, err := svc.TestConnection(ctx, "tenant-a")
	if err != nil || count != 2 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if err := svc.DeleteBot(ctx, "tenant-a", bot.ID); err != nil {
		t.Fatal(err)
	}
	after, err := svc.View(ctx, "tenant-a")
	if err != nil || len(after.Bots) != 0 {
		t.Fatalf("after=%#v err=%v", after, err)
	}
}

func TestBotSettingsStayInsideTenant(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	if _, err := svc.SaveConnection(ctx, "tenant-a", "https://a.example", "token-a", true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveConnection(ctx, "tenant-b", "https://b.example", "token-b", true); err != nil {
		t.Fatal(err)
	}
	kept, err := svc.SaveConnection(ctx, "tenant-a", "https://a.example/v1", "", false)
	if err != nil || !kept.TokenSet || kept.BaseURL != "https://a.example/v1" {
		t.Fatalf("kept=%#v err=%v", kept, err)
	}
	other, err := svc.View(ctx, "tenant-b")
	if err != nil || other.BaseURL != "https://b.example" {
		t.Fatalf("other=%#v err=%v", other, err)
	}
	if _, err := svc.SaveConnection(ctx, "tenant-a", "ftp://a.example", "x", true); err == nil {
		t.Fatal("expected invalid url")
	}
	if _, err := svc.CreateBot(ctx, "tenant-c", "solo", ""); err != ErrNotConfigured {
		t.Fatalf("err=%v", err)
	}
}

type chainDir struct {
	email   map[string]string
	group   map[string]string
	parents map[string]string
}

func (d chainDir) Email(_ context.Context, userID string) (string, error) {
	return d.email[userID], nil
}
func (d chainDir) GroupID(_ context.Context, email string) (string, error) {
	return d.group[email], nil
}
func (d chainDir) ParentID(_ context.Context, groupID string) (string, error) {
	return d.parents[groupID], nil
}

type desktopCounter struct {
	mu          sync.Mutex
	open        int
	stop        int
	url         string
	openFn      func(context.Context) (string, error)
	ctlRequests []map[string]any
	ctlUsers    []string
	ctlErr      error
}

func writeInstanceSettings(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/instances/"), "/")
	_, _ = w.Write([]byte(`{"id":"` + id + `","metadata":{"llm_service_group_id":"group-1"}}`))
}

func (d *desktopCounter) Open(ctx context.Context, _, _ string) (string, error) {
	d.mu.Lock()
	d.open++
	fn := d.openFn
	url := d.url
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return url, nil
}
func (d *desktopCounter) Stop(context.Context, string, string) error {
	d.mu.Lock()
	d.stop++
	d.mu.Unlock()
	return nil
}
func (d *desktopCounter) Ctl(_ context.Context, _, user string, request map[string]any) (map[string]any, error) {
	d.mu.Lock()
	d.ctlUsers = append(d.ctlUsers, user)
	copied := map[string]any{}
	for key, value := range request {
		copied[key] = value
	}
	d.ctlRequests = append(d.ctlRequests, copied)
	err := d.ctlErr
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

type scriptedDesktop struct {
	open func() (string, error)
	stop func() error
}

func (d *scriptedDesktop) Open(context.Context, string, string) (string, error) {
	return d.open()
}
func (d *scriptedDesktop) Stop(context.Context, string, string) error {
	if d.stop == nil {
		return nil
	}
	return d.stop()
}

func TestFilterGrantedIDsFollowsBotScope(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	ids := []string{"alice", " bob ", "carol", "sam", " ", "alice"}
	// No grants stored: the feature is open to everyone by default.
	if got := strings.Join(svc.FilterGrantedIDs(ctx, "tenant-a", ids), ","); got != "alice,bob,carol,sam" {
		t.Fatalf("open by default: %#v", got)
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeUser, TargetID: "bob"}); err != nil {
		t.Fatal(err)
	}
	if got := svc.FilterGrantedIDs(ctx, "tenant-a", ids); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("user grant: %#v", got)
	}
	svc.Directory = chainDir{
		email:   map[string]string{"alice": "alice@example.com", "carol": "carol@example.com", "sam": "sam@example.com"},
		group:   map[string]string{"alice@example.com": "eng", "carol@example.com": "eng-child", "sam@example.com": "sales"},
		parents: map[string]string{"eng-child": "eng"},
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeDepartment, TargetID: "eng"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(svc.FilterGrantedIDs(ctx, "tenant-a", ids), ","); got != "alice,bob,carol" {
		t.Fatalf("department chain: %s", got)
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeGlobal}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(svc.FilterGrantedIDs(ctx, "tenant-a", []string{"zoe", "alice"}), ","); got != "zoe,alice" {
		t.Fatalf("global: %s", got)
	}
	if got := (*Service)(nil).FilterGrantedIDs(ctx, "tenant-a", ids); got != nil {
		t.Fatalf("nil service: %#v", got)
	}
}

func TestFilterGrantedAgreesWithEnabled(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	svc.Directory = chainDir{
		email:   map[string]string{"alice": "alice@example.com", "carol": "carol@example.com", "sam": "sam@example.com"},
		group:   map[string]string{"alice@example.com": "eng", "carol@example.com": "eng-child", "sam@example.com": "sales"},
		parents: map[string]string{"eng-child": "eng"},
	}
	for _, grant := range []Grant{
		{Scope: ScopeUser, TargetID: "bob"},
		{Scope: ScopeDepartment, TargetID: "eng"},
	} {
		if _, err := svc.CreateGrant(ctx, "tenant-a", grant); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{"alice", "bob", "carol", "sam"}
	listed := map[string]bool{}
	for _, id := range svc.FilterGrantedIDs(ctx, "tenant-a", ids) {
		listed[id] = true
	}
	for _, id := range ids {
		on, err := svc.Enabled(ctx, "tenant-a", id)
		if err != nil {
			t.Fatal(err)
		}
		if on != listed[id] {
			t.Fatalf("%s enabled=%v listed=%v", id, on, listed[id])
		}
	}
}

func TestFilterGrantedDepartmentCycleStillCoversBothSides(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	svc.Directory = chainDir{
		email:   map[string]string{"ann": "ann@example.com", "ben": "ben@example.com"},
		group:   map[string]string{"ann@example.com": "alpha", "ben@example.com": "beta"},
		parents: map[string]string{"alpha": "beta", "beta": "alpha"},
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeDepartment, TargetID: "alpha"}); err != nil {
		t.Fatal(err)
	}
	// ann is visited first. Her walk stops when beta points back at alpha.
	// ben still has to see alpha, or the grant would depend on list order.
	got := svc.FilterGranted(ctx, "tenant-a", []GrantSubject{
		{ID: "ann", Email: "ann@example.com"},
		{ID: "ben", Email: "ben@example.com"},
	})
	if strings.Join(got, ",") != "ann,ben" {
		t.Fatalf("cycle grant=%v", got)
	}
}

func TestFilterGrantedReusesDepartmentChain(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	dir := &countingDir{chainDir: chainDir{
		email:   map[string]string{"carol": "carol@example.com", "dave": "dave@example.com"},
		group:   map[string]string{"carol@example.com": "eng-child", "dave@example.com": "eng-child"},
		parents: map[string]string{"eng-child": "eng"},
	}}
	svc.Directory = dir
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeDepartment, TargetID: "eng"}); err != nil {
		t.Fatal(err)
	}
	got := svc.FilterGranted(ctx, "tenant-a", []GrantSubject{
		{ID: "carol", Email: "carol@example.com"},
		{ID: "dave", Email: "dave@example.com"},
	})
	if strings.Join(got, ",") != "carol,dave" {
		t.Fatalf("granted=%v", got)
	}
	if dir.emailCalls != 0 {
		t.Fatalf("email lookups=%d, known addresses should skip them", dir.emailCalls)
	}
	if dir.groupCalls != 2 {
		t.Fatalf("group lookups=%d, want one per user", dir.groupCalls)
	}
	if dir.parentCalls != 2 {
		t.Fatalf("parent lookups=%d, want the shared chain once", dir.parentCalls)
	}
}

type countingDir struct {
	chainDir
	emailCalls  int
	groupCalls  int
	parentCalls int
}

func (d *countingDir) Email(ctx context.Context, userID string) (string, error) {
	d.emailCalls++
	return d.chainDir.Email(ctx, userID)
}

func (d *countingDir) GroupID(ctx context.Context, email string) (string, error) {
	d.groupCalls++
	return d.chainDir.GroupID(ctx, email)
}

func (d *countingDir) ParentID(ctx context.Context, groupID string) (string, error) {
	d.parentCalls++
	return d.chainDir.ParentID(ctx, groupID)
}

// TestDepartmentGrantUsesSettingsTenant checks that a department grant is
// resolved in the tenant that owns the grant. The directory answers only
// for that tenant, the same way the security store filters group rows.
func TestDepartmentGrantUsesSettingsTenant(t *testing.T) {
	svc := NewService(&memSettings{})
	ctx := context.Background()
	dir := &tenantDir{
		want:   "tenant-a",
		groups: map[string]string{"carol@example.com": "eng", "sam@example.com": "sales"},
	}
	svc.Directory = dir
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeUser, TargetID: "bob"}); err != nil {
		t.Fatal(err)
	}
	on, err := svc.Enabled(ctx, "tenant-a", "bob")
	if err != nil || !on {
		t.Fatalf("user grant enabled=%v err=%v", on, err)
	}
	if dir.calls != 0 {
		t.Fatalf("user grant directory calls=%d, want none", dir.calls)
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeDepartment, TargetID: "eng"}); err != nil {
		t.Fatal(err)
	}
	got := svc.FilterGranted(ctx, "tenant-a", []GrantSubject{
		{ID: "carol", Email: "carol@example.com"},
		{ID: "sam", Email: "sam@example.com"},
	})
	if strings.Join(got, ",") != "carol" {
		t.Fatalf("granted=%v, want carol", got)
	}
	on, err = svc.Enabled(ctx, "tenant-a", "carol")
	if err != nil || !on {
		t.Fatalf("carol enabled=%v err=%v", on, err)
	}
	on, err = svc.Enabled(ctx, "tenant-a", "sam")
	if err != nil || on {
		t.Fatalf("sam enabled=%v err=%v", on, err)
	}
}

// tenantDir answers with a department only when the context carries want.
// Any other tenant, including the unset default, looks like a user with no group.
type tenantDir struct {
	want   string
	groups map[string]string
	calls  int
}

func (d *tenantDir) Email(ctx context.Context, userID string) (string, error) {
	d.calls++
	if security.TenantIDFromContext(ctx) != d.want {
		return "", nil
	}
	return userID + "@example.com", nil
}

func (d *tenantDir) GroupID(ctx context.Context, email string) (string, error) {
	d.calls++
	if security.TenantIDFromContext(ctx) != d.want {
		return "", nil
	}
	return d.groups[email], nil
}

func (d *tenantDir) ParentID(ctx context.Context, groupID string) (string, error) {
	d.calls++
	if security.TenantIDFromContext(ctx) != d.want || groupID == "" {
		return "", nil
	}
	return "", nil
}

func TestBotFeatureIsOffUntilGranted(t *testing.T) {
	var posted, instanceBody, desktopBind string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
			_, _ = w.Write([]byte(`{"id":"svc","tenant_id":"maclaw-tenant"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"user_member"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/credentials"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"api_key":"key-member","api_secret":"sec-member"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-member","principal":{"user_id":"user_member"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/instances":
			raw, _ := io.ReadAll(r.Body)
			instanceBody = string(raw)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"inst_alice"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			_, _ = w.Write([]byte(`{"id":"inst_alice","metadata":{"llm_service_group_id":"group-1","hub_user_id":"someone-else"}}`))
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			raw, _ := io.ReadAll(r.Body)
			desktopBind = string(raw)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			posted = r.URL.Path
			_, _ = w.Write([]byte(`{"message":{"content":"opened example.org"},"desktop_handoff":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(&memSettings{})
	svc.HTTP = srv.Client()
	svc.Directory = chainDir{
		email:   map[string]string{"alice": "alice@example.com", "carol": "carol@example.com"},
		group:   map[string]string{"alice@example.com": "eng", "carol@example.com": "eng-child"},
		parents: map[string]string{"eng-child": "eng"},
	}
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	ctx := context.Background()
	if _, err := svc.SaveConnection(ctx, "tenant-a", srv.URL, "secret-token", true); err != nil {
		t.Fatal(err)
	}
	on, err := svc.Enabled(ctx, "tenant-a", "alice")
	if err != nil || !on {
		t.Fatalf("default enabled=%v err=%v", on, err)
	}
	if _, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "duty", "night"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("create while open but without admin secret: %v", err)
	}
	// Once grants exist, a user they do not cover is disabled.
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeUser, TargetID: "zoe"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "duty", "night"); err != ErrDisabled {
		t.Fatalf("create while off: %v", err)
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeDepartment, TargetID: "eng"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "duty", "night"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("create without admin secret: %v", err)
	}
	if _, err := svc.SaveAdminSecret(ctx, "tenant-a", "admin-secret"); err != nil {
		t.Fatal(err)
	}
	for _, userID := range []string{"alice", "carol"} {
		if err := svc.SetOwnerDesktopModeDefault(ctx, "tenant-a", userID, "shared"); err != nil {
			t.Fatal(err)
		}
		bot, err := svc.CreateBotForUser(ctx, "tenant-a", userID, userID+" bot", "desk")
		if err != nil {
			t.Fatal(err)
		}
		if bot.OwnerUserID != userID || bot.InstanceID != "inst_alice" {
			t.Fatalf("bot=%#v", bot)
		}
	}
	alice, err := svc.BotsForUser(ctx, "tenant-a", "alice")
	if err != nil || len(alice) != 1 || alice[0].Name != "alice bot" {
		t.Fatalf("alice=%#v err=%v", alice, err)
	}
	reply, err := svc.PostMessage(ctx, "tenant-a", "alice", alice[0].ID, "open example.org")
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "opened example.org" || !reply.Handoff || !strings.HasPrefix(reply.NovncURL, "/api/v1/desktop-handoff/") || strings.Contains(reply.NovncURL, "dockerd.example") || strings.Contains(reply.NovncURL, ":6081") {
		t.Fatalf("reply=%#v", reply)
	}
	watch, control, err := svc.DesktopWatch(ctx, "tenant-a", "alice", alice[0].ID)
	if err != nil || !control || watch != reply.NovncURL {
		t.Fatalf("watch=%q control=%v reply=%q err=%v", watch, control, reply.NovncURL, err)
	}
	again, againControl, err := svc.DesktopWatch(ctx, "tenant-a", "alice", alice[0].ID)
	if err != nil || !againControl || again != watch {
		t.Fatalf("watch rotated %q -> %q control=%v err=%v", watch, again, againControl, err)
	}
	if _, _, err := svc.DesktopWatch(ctx, "tenant-a", "carol", alice[0].ID); err != ErrNotFound {
		t.Fatalf("other user watch err=%v", err)
	}
	if posted != "/api/v1/instances/inst_alice/messages" {
		t.Fatalf("posted %s", posted)
	}
	if !strings.Contains(instanceBody, `"hub_user_id":"carol"`) || !strings.Contains(instanceBody, `"hub_tenant_id":"tenant-a"`) || strings.Contains(instanceBody, "maclaw-tenant") {
		t.Fatalf("instance=%s", instanceBody)
	}
	if !strings.Contains(desktopBind, `"hub_user_id":"alice"`) || !strings.Contains(desktopBind, `"hub_tenant_id":"tenant-a"`) || !strings.Contains(desktopBind, `"llm_service_group_id":"maclaw_official_group"`) || strings.Contains(desktopBind, "someone-else") || strings.Contains(desktopBind, "group-1") {
		t.Fatalf("desktop bind=%s", desktopBind)
	}
	if desk.open != 1 || desk.stop != 0 {
		t.Fatalf("desktop open=%d stop=%d", desk.open, desk.stop)
	}
	if _, err := svc.PostMessage(ctx, "tenant-a", "bob", alice[0].ID, "no"); err != ErrDisabled {
		t.Fatalf("bob err=%v", err)
	}
}

func TestLoginHandoffKeepsTheDesktop(t *testing.T) {
	var sessionKey string
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			posts++
			switch posts {
			case 1:
				var body struct {
					SessionKey string `json:"client_session_key"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				sessionKey = body.SessionKey
				_, _ = w.Write([]byte(`{"message":{"content":""},"desktop_handoff":true}`))
			case 2, 4:
				_, _ = w.Write([]byte(`{"message":{"content":"已收到"}}`))
			default:
				http.Error(w, "down", http.StatusBadGateway)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
			{ID: "bot_other", Name: "other", InstanceID: "inst_other", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	reply, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "继续")
	if err != nil {
		t.Fatal(err)
	}
	if !reply.Handoff || !strings.HasPrefix(reply.NovncURL, "/api/v1/desktop-handoff/") || strings.Contains(reply.NovncURL, "dockerd.example") || reply.Text != "" || reply.SendToUser != "" {
		t.Fatalf("reply=%#v", reply)
	}
	if desk.open != 1 || desk.stop != 0 {
		t.Fatalf("desktop open=%d stop=%d", desk.open, desk.stop)
	}
	if sessionKey != "bot_alice" {
		t.Fatalf("session key=%q", sessionKey)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "别的 bot"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "失败"); err == nil {
		t.Fatal("other bot failure should surface")
	}
	if desk.stop != 0 {
		t.Fatalf("another bot stopped the desktop during login: %d", desk.stop)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "登录完成"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "失败"); err == nil {
		t.Fatal("failure after the handoff bot finished should surface")
	}
	if desk.open != 1 || desk.stop != 0 {
		t.Fatalf("a later message changed the desktop the handoff opened open=%d stop=%d", desk.open, desk.stop)
	}
}

func TestHandoffWithoutAPictureStillKeepsTheDesktop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "inst_other"):
			http.Error(w, "down", http.StatusBadGateway)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`{"message":{"content":""},"desktop_handoff":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
			{ID: "bot_other", Name: "other", InstanceID: "inst_other", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{}
	svc.Desktop = desk
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	reply, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开网站")
	if err != nil {
		t.Fatal(err)
	}
	if !reply.Handoff || !strings.HasPrefix(reply.NovncURL, "/api/v1/desktop-handoff/") || strings.Contains(reply.NovncURL, "dockerd.example") {
		t.Fatalf("reply=%#v", reply)
	}
	if !svc.desktopHeldByPerson("tenant-a", "alice") {
		t.Fatal("handoff cleared the login hold")
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "失败"); err == nil {
		t.Fatal("other bot failure should surface")
	}
	if desk.stop != 0 {
		t.Fatalf("missing picture stopped the desktop during login: %d", desk.stop)
	}
}

func TestLoginHoldArrivesBeforeTheReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "inst_other"):
			http.Error(w, "down", http.StatusBadGateway)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`{"message":{"content":"已收到"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
			{ID: "bot_other", Name: "other", InstanceID: "inst_other", OwnerUserID: "alice"},
			{ID: "bot_bob", Name: "bob", InstanceID: "inst_bob", OwnerUserID: "bob"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_bob"); err != ErrNotFound {
		t.Fatalf("another user's instance held the desktop: %v", err)
	}
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || !control {
		t.Fatalf("login bot did not get the keyboard: control=%v err=%v", control, err)
	}
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_other"); err != nil || control {
		t.Fatalf("another bot was given the keyboard during login: control=%v err=%v", control, err)
	}
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || control {
		t.Fatalf("continuation left the keyboard with the person: control=%v err=%v", control, err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "失败"); err == nil {
		t.Fatal("other bot failure should surface")
	}
	if desk.stop != 0 {
		t.Fatalf("another bot stopped the desktop before the login reply: %d", desk.stop)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "登录完成"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "再失败"); err == nil {
		t.Fatal("failure after the login finished should surface")
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("a later message stopped a desktop it did not open open=%d stop=%d", desk.open, desk.stop)
	}
	if svc.desktopViewURL("tenant-a", "alice") == "" {
		t.Fatal("a later failure dropped the desktop this message did not open")
	}
}

func TestFailedContinuationKeepsTheLoginDesktop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			http.Error(w, "down", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "登录完成"); err == nil {
		t.Fatal("failed continuation should surface")
	}
	if desk.stop != 0 {
		t.Fatalf("failed continuation stopped the logged-in desktop: %d", desk.stop)
	}
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || !control {
		t.Fatalf("failed continuation took the keyboard: control=%v err=%v", control, err)
	}
}

func TestFailedCommandDoesNotHandOverAViewOnlyDesktop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			http.Error(w, "down", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	svc.keepDesktopWithoutKeyboard("tenant-a", "alice", "bot_alice")
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "再试一次"); err == nil {
		t.Fatal("failed command should surface")
	}
	if desk.stop != 0 {
		t.Fatalf("failed command stopped the desktop: %d", desk.stop)
	}
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || control {
		t.Fatalf("failed command handed over the keyboard: control=%v err=%v", control, err)
	}
}

func TestIdentityWriteFailureKeepsTheLoginDesktop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			http.Error(w, "identity", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开网站"); err == nil {
		t.Fatal("identity failure should surface")
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("a fresh command opened or stopped a desktop it did not start open=%d stop=%d", desk.open, desk.stop)
	}
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "登录完成"); err == nil {
		t.Fatal("identity failure during login should surface")
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("identity failure stopped the logged-in desktop open=%d stop=%d", desk.open, desk.stop)
	}
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || !control {
		t.Fatalf("identity failure took the keyboard: control=%v err=%v", control, err)
	}
}

func TestUnreadInstanceSettingsAreNotReplaced(t *testing.T) {
	var patched, posted int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			http.Error(w, "unread", http.StatusBadGateway)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			patched++
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			posted++
			_, _ = w.Write([]byte(`{"message":{"content":"不应发出"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开网站"); err == nil {
		t.Fatal("unread instance settings should surface")
	}
	if patched != 0 || posted != 0 {
		t.Fatalf("unread settings were written patched=%d posted=%d", patched, posted)
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("a fresh command opened or stopped a desktop it did not start open=%d stop=%d", desk.open, desk.stop)
	}
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "登录完成"); err == nil {
		t.Fatal("unread settings during login should surface")
	}
	if patched != 0 || posted != 0 {
		t.Fatalf("login continuation replaced the instance patched=%d posted=%d", patched, posted)
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("unread settings stopped the logged-in desktop open=%d stop=%d", desk.open, desk.stop)
	}
	if _, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || !control {
		t.Fatalf("unread settings took the keyboard: control=%v err=%v", control, err)
	}
}

func TestDeletingTheLoginBotReleasesTheSharedDesktop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
			{ID: "bot_other", Name: "other", InstanceID: "inst_other", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err != nil {
		t.Fatal(err)
	}
	if desk.stop != 0 {
		t.Fatalf("deleting one bot stopped the desktop another bot of this user still uses: %d", desk.stop)
	}
	if svc.desktopHeldByPerson("tenant-a", "alice") {
		t.Fatal("deleted bot still holds the shared desktop")
	}
}

func TestDeletingTheOnlyLoginBotStopsTheDesktop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err != nil {
		t.Fatal(err)
	}
	if desk.stop != 1 {
		t.Fatalf("deleting the only login bot left its desktop running: %d", desk.stop)
	}
	if svc.desktopHeldByPerson("tenant-a", "alice") {
		t.Fatal("deleted bot still holds the shared desktop")
	}
}

func TestFailedCommandDoesNotStopTheDesktopAnotherBotIsUsing(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/instances/inst_other/"):
			once.Do(func() { close(started) })
			<-release
			_, _ = w.Write([]byte(`{"message":{"content":"还在这个桌面里"}}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/instances/inst_alice/"):
			http.Error(w, "down", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
			{ID: "bot_other", Name: "other", InstanceID: "inst_other", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "继续操作")
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the other bot did not open the shared desktop")
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "失败"); err == nil {
		t.Fatal("rejected message should surface")
	}
	if desk.stop != 0 {
		t.Fatalf("a failed bot stopped the desktop the other bot is using: %d", desk.stop)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the other bot did not finish")
	}
	if desk.stop != 0 {
		t.Fatalf("finishing the other bot stopped the shared desktop from Hub: %d", desk.stop)
	}
}

func TestFailedStopDoesNotCloseTheDesktopTheNextCommandIsOpening(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	aboutToLock := make(chan struct{})
	finishDone := make(chan struct{})
	var mu sync.Mutex
	var opens, stopped int
	desk := &scriptedDesktop{
		open: func() (string, error) {
			mu.Lock()
			opens++
			n := opens
			mu.Unlock()
			if n == 2 {
				close(entered)
				<-release
			}
			return "http://dockerd.example:6080/vnc.html?autoconnect=1", nil
		},
		stop: func() error {
			mu.Lock()
			stopped++
			mu.Unlock()
			return nil
		},
	}
	svc := NewService(&memSettings{})
	svc.Desktop = desk
	ctx := context.Background()
	if _, opened, err := svc.openDesktop(ctx, "tenant-a", "alice", "", ""); err != nil || !opened {
		t.Fatalf("open opened=%v err=%v", opened, err)
	}
	svc.beforeDesktopStop = func() {
		go func() {
			_, _, _ = svc.openDesktop(ctx, "tenant-a", "alice", "", "")
		}()
		<-entered
		close(aboutToLock)
	}
	go func() {
		defer close(finishDone)
		svc.finishDesktopOpen("tenant-a", "alice", "", true, true)
	}()
	select {
	case <-aboutToLock:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not reach the next open")
	}
	mu.Lock()
	if stopped != 0 {
		got := stopped
		mu.Unlock()
		t.Fatalf("stopped while the next command is opening the desktop: %d", got)
	}
	mu.Unlock()
	close(release)
	select {
	case <-finishDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not finish after the next open")
	}
	mu.Lock()
	defer mu.Unlock()
	if stopped != 0 {
		t.Fatalf("the failed command stopped the desktop the next command opened: %d", stopped)
	}
}

func TestMessageTimeoutLeavesTheDesktopUp(t *testing.T) {
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			posts++
			if posts == 1 {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			time.Sleep(200 * time.Millisecond)
			_, _ = w.Write([]byte(`{"message":{"content":"晚了"},"desktop_handoff":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.messageTimeout = 40 * time.Millisecond
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "失败"); err == nil {
		t.Fatal("rejected message should surface")
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("failed message opened or stopped a desktop it did not start open=%d stop=%d", desk.open, desk.stop)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "继续"); err == nil {
		t.Fatal("timed out message should surface")
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("timeout opened or stopped a desktop it did not start open=%d stop=%d", desk.open, desk.stop)
	}
	watch, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || watch != "" || control {
		t.Fatalf("timeout published a desktop watch=%q control=%v err=%v", watch, control, err)
	}
}

func TestTimeoutKeepsTheLoginDesktopForThisBot(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/instances/inst_alice/"):
			<-release
			_, _ = w.Write([]byte(`{"message":{"content":"晚了"}}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/instances/inst_other/"):
			http.Error(w, "down", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
			{ID: "bot_other", Name: "other", InstanceID: "inst_other", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.messageTimeout = 40 * time.Millisecond
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开网站")
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out command did not return")
	}
	watch, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || watch != "" || control {
		t.Fatalf("a slow task opened a desktop or took the keyboard watch=%q control=%v err=%v", watch, control, err)
	}
	if _, err := svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_other", "失败"); err == nil {
		t.Fatal("rejected message should surface")
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("a timed out message opened or stopped a desktop open=%d stop=%d", desk.open, desk.stop)
	}
	releaseOnce.Do(func() { close(release) })
}

func TestTimeoutDuringLoginReturnsTheKeyboard(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/messages"):
			<-release
			_, _ = w.Write([]byte(`{"message":{"content":"晚了"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.messageTimeout = 40 * time.Millisecond
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.PostMessage(context.Background(), "tenant-a", "alice", "bot_alice", "登录完成")
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out login continuation did not return")
	}
	watch, control, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || watch == "" || !control {
		t.Fatalf("timeout took the keyboard during login watch=%q control=%v err=%v", watch, control, err)
	}
	if desk.open != 0 || desk.stop != 0 {
		t.Fatalf("a timed out login opened or stopped the desktop open=%d stop=%d", desk.open, desk.stop)
	}
	releaseOnce.Do(func() { close(release) })
}

func TestStopLeavesTheDesktopWhileThePersonIsLoggingIn(t *testing.T) {
	svc := NewService(&memSettings{})
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if _, _, err := svc.openDesktop(context.Background(), "tenant-a", "alice", "", ""); err != nil {
		t.Fatal(err)
	}
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	if svc.ReleaseDesktopIfIdle("tenant-a", "alice") {
		t.Fatal("stop was allowed while the person is logging in")
	}
	if svc.desktopViewURL("tenant-a", "alice") == "" || !svc.desktopKeyboardForBot("tenant-a", "alice", "bot_alice") {
		t.Fatal("login desktop was cleared")
	}
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	if !svc.ReleaseDesktopIfIdle("tenant-a", "alice") {
		t.Fatal("an idle desktop could not be stopped")
	}
	if svc.desktopHeldByPerson("tenant-a", "alice") {
		t.Fatal("the idle pin survived the stop")
	}
}

func TestStopLeavesTheDesktopAnotherCommandAlreadyOpened(t *testing.T) {
	svc := NewService(&memSettings{})
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if _, _, err := svc.openDesktop(context.Background(), "tenant-a", "alice", "", ""); err != nil {
		t.Fatal(err)
	}
	svc.beginDesktopUse("tenant-a", "alice", "")
	stopped, err := svc.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "")
	if err != nil || stopped || desk.stop != 0 {
		t.Fatalf("stopped=%v stops=%d err=%v", stopped, desk.stop, err)
	}
	if svc.desktopViewURL("tenant-a", "alice") == "" {
		t.Fatal("the logged-in desktop was dropped")
	}
}

func TestAnotherInstanceStopLeavesTheDesktopThisCommandOpened(t *testing.T) {
	svc := NewService(&memSettings{})
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	if _, _, err := svc.openDesktop(context.Background(), "tenant-a", "alice", "inst_a", ""); err != nil {
		t.Fatal(err)
	}
	stopped, err := svc.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_b")
	if err != nil || stopped || desk.stop != 0 {
		t.Fatalf("another instance stopped the browser this command is using: stopped=%v stops=%d err=%v", stopped, desk.stop, err)
	}
	if svc.desktopViewURL("tenant-a", "alice") == "" {
		t.Fatal("the logged-in desktop was dropped")
	}
	stopped, err = svc.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_a")
	if err != nil || !stopped || desk.stop != 1 {
		t.Fatalf("the instance that finished left the desktop up: stopped=%v stops=%d err=%v", stopped, desk.stop, err)
	}
}

func TestContinueCountsTheCommandBeforeReturningTheKeyboard(t *testing.T) {
	svc := NewService(&memSettings{})
	var opening int
	var awaiting bool
	svc.Desktop = &scriptedDesktop{open: func() (string, error) {
		key := desktopViewKey("tenant-a", "alice")
		svc.mu.Lock()
		opening = svc.desktopOpening[key]
		awaiting = svc.desktopAwaiting[key]
		svc.mu.Unlock()
		return "http://dockerd.example:6081/vnc.html?autoconnect=1", nil
	}}
	svc.noteDesktopHeld("tenant-a", "alice", "bot_1")
	if _, _, err := svc.openDesktop(context.Background(), "tenant-a", "alice", "inst_a", "bot_1"); err != nil {
		t.Fatal(err)
	}
	if opening < 1 || awaiting {
		t.Fatalf("opening=%d awaiting=%v, the logged-in browser can be stopped before this command is counted", opening, awaiting)
	}
	stopped, err := svc.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_b")
	if err != nil || stopped {
		t.Fatalf("another instance stopped the browser this command is using: stopped=%v err=%v", stopped, err)
	}
}

func TestStopFinishesBeforeTheNextCommandOpensTheDesktop(t *testing.T) {
	started := make(chan struct{})
	releaseStop := make(chan struct{})
	var mu sync.Mutex
	var order []string
	svc := NewService(&memSettings{})
	svc.Desktop = &scriptedDesktop{
		open: func() (string, error) {
			mu.Lock()
			order = append(order, "open")
			mu.Unlock()
			return "http://dockerd.example:6081/vnc.html?autoconnect=1", nil
		},
		stop: func() error {
			mu.Lock()
			order = append(order, "stop")
			mu.Unlock()
			close(started)
			<-releaseStop
			return nil
		},
	}
	svc.beginDesktopUse("tenant-a", "alice", "")
	done := make(chan bool, 1)
	go func() {
		stopped, err := svc.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "")
		if err != nil {
			t.Errorf("stop: %v", err)
		}
		done <- stopped
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not start")
	}
	opened := make(chan error, 1)
	go func() {
		_, _, err := svc.openDesktop(context.Background(), "tenant-a", "alice", "", "")
		opened <- err
	}()
	select {
	case err := <-opened:
		t.Fatalf("the next command opened the desktop while the previous stop was still writing the login: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	close(releaseStop)
	select {
	case stopped := <-done:
		if !stopped {
			t.Fatal("the idle desktop was not stopped")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not finish")
	}
	select {
	case err := <-opened:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the next command did not open the desktop")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "stop" || order[1] != "open" {
		t.Fatalf("order = %v", order)
	}
}

func TestBotsOfOneUserAreThatUsersInstances(t *testing.T) {
	var mu sync.Mutex
	createdUsers := map[string]int{}
	instanceAuth := map[string]string{}
	instanceDesktopBot := map[string]string{}
	var next int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
			if r.Header.Get("Authorization") != "Bearer secret-token" {
				http.Error(w, "auth", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"id":"svc","tenant_id":"maclaw-tenant"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users":
			if r.Header.Get("X-MaClaw-Admin-Secret") != "admin-secret" {
				http.Error(w, "admin", http.StatusUnauthorized)
				return
			}
			var body struct {
				Email string `json:"email"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdUsers[body.Email]++
			id := "user_bob"
			if strings.Contains(body.Email, ownerEmail("alice")[:12]) || body.Email == ownerEmail("alice") {
				id = "user_alice"
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/credentials"):
			userID := "user_bob"
			if strings.Contains(r.URL.Path, "user_alice") {
				userID = "user_alice"
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"api_key":"key-` + userID + `","api_secret":"sec-` + userID + `"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			var body struct {
				APIKey string `json:"api_key"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			userID := strings.TrimPrefix(body.APIKey, "key-")
			_, _ = w.Write([]byte(`{"access_token":"bearer-` + userID + `","principal":{"user_id":"` + userID + `"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/instances":
			var body struct {
				Metadata map[string]string `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			next++
			id := fmt.Sprintf("inst_%d", next)
			instanceAuth[id] = r.Header.Get("Authorization")
			instanceDesktopBot[id] = body.Metadata["hub_desktop_bot"]
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			writeInstanceSettings(w, r)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`{"message":{"content":"done"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(&memSettings{})
	svc.HTTP = srv.Client()
	ctx := context.Background()
	if _, err := svc.SaveConnection(ctx, "tenant-a", srv.URL, "secret-token", true); err != nil {
		t.Fatal(err)
	}
	view, err := svc.SaveAdminSecret(ctx, "tenant-a", "admin-secret")
	if err != nil {
		t.Fatal(err)
	}
	if !view.AdminSecretSet || strings.Contains(fmt.Sprint(view), "admin-secret") {
		t.Fatalf("view leaked the admin secret: %#v", view)
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeUser, TargetID: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeUser, TargetID: "bob"}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "one", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "two", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.CreateBotForUser(ctx, "tenant-a", "bob", "other", "")
	if err != nil {
		t.Fatal(err)
	}
	if instanceAuth[first.InstanceID] != "Bearer bearer-user_alice" || instanceAuth[second.InstanceID] != "Bearer bearer-user_alice" {
		t.Fatalf("alice instances auth=%v", instanceAuth)
	}
	if instanceAuth[other.InstanceID] != "Bearer bearer-user_bob" {
		t.Fatalf("bob auth=%q", instanceAuth[other.InstanceID])
	}
	if createdUsers[ownerEmail("alice")] != 1 || createdUsers[ownerEmail("bob")] != 1 {
		t.Fatalf("created users=%v", createdUsers)
	}
	if _, err := svc.PostMessage(ctx, "tenant-a", "alice", first.ID, "go"); err != nil {
		t.Fatal(err)
	}

	// A per-owner default applies only to that owner's new bots.
	if first.DesktopMode != "isolated" || other.DesktopMode != "isolated" {
		t.Fatalf("default modes first=%q other=%q", first.DesktopMode, other.DesktopMode)
	}
	if instanceDesktopBot[first.InstanceID] != first.ID {
		t.Fatalf("isolated instance screen = %q, bot %s", instanceDesktopBot[first.InstanceID], first.ID)
	}
	if err := svc.SetOwnerDesktopModeDefault(ctx, "tenant-a", "alice", "isolated"); err != nil {
		t.Fatal(err)
	}
	third, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "three", "")
	if err != nil {
		t.Fatal(err)
	}
	bobs, err := svc.CreateBotForUser(ctx, "tenant-a", "bob", "bob two", "")
	if err != nil {
		t.Fatal(err)
	}
	if third.DesktopMode != "isolated" || bobs.DesktopMode != "isolated" {
		t.Fatalf("owner default: alice=%q bob=%q", third.DesktopMode, bobs.DesktopMode)
	}
	if mode, _ := svc.BotDesktopMode(ctx, "tenant-a", "alice", first.ID); mode != "isolated" {
		t.Fatalf("existing bot changed to %q", mode)
	}
	if err := svc.SetOwnerDesktopModeDefault(ctx, "tenant-a", "alice", "shared"); err != nil {
		t.Fatal(err)
	}
	fourth, err := svc.CreateBotForUser(ctx, "tenant-a", "alice", "four", "")
	if err != nil || fourth.DesktopMode != "shared" {
		t.Fatalf("cleared default: mode=%q err=%v", fourth.DesktopMode, err)
	}
	if instanceDesktopBot[fourth.InstanceID] != "" {
		t.Fatalf("shared instance named a screen %q", instanceDesktopBot[fourth.InstanceID])
	}
}

func TestDesktopWatchClearsWhenTheDesktopStops(t *testing.T) {
	svc := NewService(&memSettings{})
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	ctx := context.Background()
	if _, opened, err := svc.openDesktop(ctx, "tenant-a", "alice", "", ""); err != nil || !opened {
		t.Fatalf("open opened=%v err=%v", opened, err)
	}
	first := svc.desktopViewURL("tenant-a", "alice")
	if !strings.HasPrefix(first, "/api/v1/desktop-handoff/") || strings.Contains(first, "6081") {
		t.Fatalf("view=%q", first)
	}
	if _, _, err := svc.openDesktop(ctx, "tenant-a", "alice", "", ""); err != nil {
		t.Fatal(err)
	}
	if again := svc.desktopViewURL("tenant-a", "alice"); again != first {
		t.Fatalf("view rotated %q -> %q", first, again)
	}
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6099/vnc.html?autoconnect=1")
	if moved := svc.desktopViewURL("tenant-a", "alice"); moved == "" || strings.Contains(moved, "6099") {
		t.Fatalf("picture did not follow the session view=%q", moved)
	}
	if got := svc.DesktopViewRaw("tenant-a", "alice"); got != "http://dockerd.example:6099/vnc.html?autoconnect=1" {
		t.Fatalf("cached raw did not follow the session: %q", got)
	}
	if svc.desktopViewURL("tenant-a", "bob") != "" {
		t.Fatal("bob can see alice's desktop")
	}
	svc.ForgetDesktopView("tenant-a", "alice")
	if svc.desktopViewURL("tenant-a", "alice") != "" {
		t.Fatal("stopped desktop is still offered to the chat")
	}
	if _, _, err := svc.openDesktop(ctx, "tenant-a", "alice", "", ""); err != nil {
		t.Fatal(err)
	}
	if svc.desktopViewURL("tenant-a", "alice") == "" {
		t.Fatal("desktop picture did not return")
	}
	if err := svc.stopDesktop(ctx, "tenant-a", "alice"); err != nil {
		t.Fatal(err)
	}
	if svc.desktopViewURL("tenant-a", "alice") != "" {
		t.Fatal("stopped desktop is still visible")
	}
	if desk.stop != 1 {
		t.Fatalf("stop=%d", desk.stop)
	}
}

func TestStopKeepsThePictureOfAnIsolatedBotDisplay(t *testing.T) {
	svc := NewService(&memSettings{})
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	user := "alice::desk::bot_alice"
	ctx := context.Background()
	if _, opened, err := svc.openDesktop(ctx, "tenant-a", user, "", ""); err != nil || !opened {
		t.Fatalf("open opened=%v err=%v", opened, err)
	}
	if err := svc.stopDesktop(ctx, "tenant-a", user); err != nil {
		t.Fatal(err)
	}
	if svc.desktopViewURL("tenant-a", user) == "" {
		t.Fatal("run end hid an isolated bot display that is still up")
	}
	if desk.stop != 1 {
		t.Fatalf("stop=%d", desk.stop)
	}
}

func TestDesktopStateSurvivesRestart(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     "http://maclawsrv.example",
		AccessToken: "secret-token",
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}

	// First process: the desktop picture is noted and the bot hands the
	// browser to the person for a website login.
	svc1 := NewService(settings)
	svc1.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	if err := svc1.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}

	// Hub restarts. A fresh service over the same store must still see the
	// login pin, or the next stop kills the browser the person is typing in.
	svc2 := NewService(settings)
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc2.Desktop = desk
	stopped, err := svc2.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if stopped || desk.stop != 0 {
		t.Fatal("restart forgot the login pin and stopped the person's browser")
	}

	// The restored picture is still servable through its handoff token and
	// the keyboard is still bound to the login bot.
	url, control, err := svc2.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || url == "" || !control {
		t.Fatalf("restored watch broken: url=%q control=%v err=%v", url, control, err)
	}
	token, _, err := ParseHandoffPath(url)
	if err != nil {
		t.Fatalf("restored gated url is not a handoff: %v", err)
	}
	if svc2.handoffOrigin(token) == "" {
		t.Fatal("restored handoff token no longer resolves")
	}

	// The release persists too: after the login finishes, a third process is
	// allowed to stop the desktop.
	svc2.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	svc3 := NewService(settings)
	desk3 := &desktopCounter{url: ""}
	svc3.Desktop = desk3
	stopped, err = svc3.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if !stopped || desk3.stop != 1 {
		t.Fatalf("released desktop was kept after restart: stopped=%v stops=%d", stopped, desk3.stop)
	}
}

type countingSettings struct {
	memSettings
	mu   sync.Mutex
	sets int
}

func (c *countingSettings) Set(ctx context.Context, key, valueJSON string) error {
	c.mu.Lock()
	c.sets++
	c.mu.Unlock()
	return c.memSettings.Set(ctx, key, valueJSON)
}

func TestDesktopHoldPersistSkipsUnchangedState(t *testing.T) {
	settings := &countingSettings{}
	svc := NewService(settings)
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != ErrNotFound {
		t.Fatalf("expected not-found before any bot exists: %v", err)
	}
	raw, err := json.Marshal(record{
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}

	// The first hold writes the pin, the identical second hold must not.
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	settings.mu.Lock()
	afterFirst := settings.sets
	settings.mu.Unlock()
	if afterFirst == 0 {
		t.Fatal("first hold never persisted the pin")
	}
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	settings.mu.Lock()
	afterSecond := settings.sets
	settings.mu.Unlock()
	if afterSecond != afterFirst {
		t.Fatalf("unchanged hold rewrote the state: %d -> %d", afterFirst, afterSecond)
	}

	// A real change (release) still writes.
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	settings.mu.Lock()
	afterRelease := settings.sets
	settings.mu.Unlock()
	if afterRelease == afterFirst {
		t.Fatal("keyboard release did not persist")
	}
}

func TestSrvRejectionMessageKeepsStatusAndDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	svc := NewService(&memSettings{})
	svc.HTTP = srv.Client()
	ctx := context.Background()
	if _, err := svc.SaveConnection(ctx, "tenant-a", srv.URL, "bad-token", true); err != nil {
		t.Fatalf("SaveConnection: %v", err)
	}
	_, err := svc.TestConnection(ctx, "tenant-a")
	if !errors.Is(err, ErrSrv) {
		t.Fatalf("TestConnection error = %v want ErrSrv", err)
	}
	var statusErr *upstream.StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusUnauthorized {
		t.Fatalf("StatusError = %#v want 401", statusErr)
	}
	if statusErr.Detail != "unauthorized" {
		t.Fatalf("detail = %q want unauthorized", statusErr.Detail)
	}
	msg := SrvRejectionMessage(err)
	for _, want := range []string{"HTTP 401", "unauthorized", "access token"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q missing %q", msg, want)
		}
	}
}

func TestSrvRejectionMessageForNotFoundAndBareErrors(t *testing.T) {
	if msg := SrvRejectionMessage(ErrSrvNotFound); !strings.Contains(msg, "check the MaClawSrv URL") {
		t.Fatalf("404 message = %q", msg)
	}
	want := "MaClawSrv rejected the instance request"
	if msg := SrvRejectionMessage(ErrSrv); msg != want {
		t.Fatalf("bare ErrSrv message = %q", msg)
	}
	if msg := SrvRejectionMessage(nil); msg != want {
		t.Fatalf("nil message = %q", msg)
	}
}

func botViewRecordJSON(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(record{
		BaseURL:     "http://maclawsrv.example",
		AccessToken: "secret-token",
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestHoldDesktopViewDoesNotStartOrPin(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	ctx := context.Background()

	novnc, keyboard, err := svc.HoldDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if desk.open != 0 {
		t.Fatalf("open=%d, mere watch must not start the desktop", desk.open)
	}
	if novnc != "" || keyboard {
		t.Fatalf("novnc=%q keyboard=%v, idle bot must look asleep", novnc, keyboard)
	}
	stopped, err := svc.StopDesktopIfIdle(ctx, "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if !stopped || desk.stop != 1 {
		t.Fatalf("stopped=%v stop=%d, mere watch must not pin idle stop", stopped, desk.stop)
	}
}

func TestWakeDesktopViewStartsAndPinsThenHoldAttaches(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk
	ctx := context.Background()

	novnc, _, err := svc.WakeDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if desk.open != 1 {
		t.Fatalf("open=%d", desk.open)
	}
	if !strings.HasPrefix(novnc, "/api/v1/desktop-handoff/") {
		t.Fatalf("novnc=%q", novnc)
	}
	again, _, err := svc.HoldDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil || again == "" || desk.open != 1 {
		t.Fatalf("hold after wake again=%q open=%d err=%v", again, desk.open, err)
	}
	stopped, err := svc.StopDesktopIfIdle(ctx, "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if stopped || desk.stop != 0 {
		t.Fatal("wake pin should block idle stop")
	}
	svc.Now = func() time.Time { return time.Now().Add(UserDesktopViewHold + time.Minute) }
	asleep, _, err := svc.HoldDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil || asleep != "" {
		t.Fatalf("asleep=%q err=%v", asleep, err)
	}
	stopped, err = svc.StopDesktopIfIdle(ctx, "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if !stopped || desk.stop != 1 {
		t.Fatalf("stopped=%v stop=%d", stopped, desk.stop)
	}
}

// downDesktop answers that the screen is not running, so a remembered
// address is a dead picture.
type downDesktop struct {
	desktopCounter
}

func (d *downDesktop) PeekDesktopView(context.Context, string, string) (string, error) {
	return "", nil
}

// A login the person has not finished must come back when its screen has
// stopped. Returning the old address leaves a black picture, and 唤醒 used
// to return that same address.
func TestLoginHandoffWakesAStoppedScreen(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &downDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	ctx := context.Background()
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dead.example/old/vnc.html")

	novnc, _, err := svc.HoldDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if desk.open != 1 || novnc == "" || strings.Contains(novnc, "dead.example") {
		t.Fatalf("hold novnc=%q open=%d", novnc, desk.open)
	}

	// The next polls still see a stopped screen while it is starting. They
	// must not open it again.
	again, _, err := svc.HoldDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil || again == "" || strings.Contains(again, "dead.example") || desk.open != 1 {
		t.Fatalf("again=%q open=%d err=%v", again, desk.open, err)
	}
	svc.Now = func() time.Time { return time.Now().Add(desktopRecoverGap + time.Second) }
	woken, _, err := svc.WakeDesktopView(ctx, "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if desk.open != 2 || woken == "" || strings.Contains(woken, "dead.example") {
		t.Fatalf("wake novnc=%q open=%d", woken, desk.open)
	}
}

// blindDesktop is a look-up that failed, not a screen that is stopped.
type blindDesktop struct{ desktopCounter }

func (d *blindDesktop) PeekDesktopView(context.Context, string, string) (string, error) {
	return "", fmt.Errorf("desktopd did not answer")
}

// The login pin can already be gone (the short idle hand-back let the bot
// continue) while the page still has the old address. That address is a
// stopped screen. Showing it paints black, and the wake button is only
// offered when the picture is empty.
func TestStoppedScreenWithoutLoginShowsAsleep(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &downDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dead.example/old/vnc.html")

	novnc, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc != "" || desk.open != 0 {
		t.Fatalf("hold novnc=%q open=%d err=%v", novnc, desk.open, err)
	}
	woken, _, err := svc.WakeDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || woken == "" || strings.Contains(woken, "dead.example") || desk.open != 1 {
		t.Fatalf("wake novnc=%q open=%d err=%v", woken, desk.open, err)
	}
}

// liveDesktop is a screen that is still running. Its picture can be blanked
// without the address going away.
type liveDesktop struct {
	desktopCounter
	nudges int
}

func (d *liveDesktop) PeekDesktopView(context.Context, string, string) (string, error) {
	return "http://dockerd.example:6081/vnc.html?autoconnect=1", nil
}

func (d *liveDesktop) NudgeDesktopView(context.Context, string, string) error {
	d.mu.Lock()
	d.nudges++
	d.mu.Unlock()
	return nil
}

func TestLoginWatchUnblanksARunningScreen(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &liveDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")

	novnc, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc == "" || desk.open != 0 || desk.nudges != 1 {
		t.Fatalf("hold novnc=%q open=%d nudges=%d err=%v", novnc, desk.open, desk.nudges, err)
	}
	_, _, err = svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || desk.nudges != 1 || desk.open != 0 {
		t.Fatalf("second watch nudges=%d open=%d err=%v", desk.nudges, desk.open, err)
	}
	svc.Now = func() time.Time { return time.Now().Add(desktopRecoverGap + time.Second) }
	if _, _, err = svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || desk.nudges != 2 || desk.open != 0 {
		t.Fatalf("later watch nudges=%d open=%d err=%v", desk.nudges, desk.open, err)
	}
}

// backDesktop is stopped, then running again. A dropped address has to
// find the screen that came back instead of staying asleep.
type backDesktop struct {
	desktopCounter
	up bool
}

func (d *backDesktop) PeekDesktopView(context.Context, string, string) (string, error) {
	if !d.up {
		return "", nil
	}
	return "http://dockerd.example:6081/vnc.html?autoconnect=1", nil
}

func TestStoppedScreenComesBackWithoutAnotherStart(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &backDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dead.example/old/vnc.html")

	novnc, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc != "" || desk.open != 0 {
		t.Fatalf("down novnc=%q open=%d err=%v", novnc, desk.open, err)
	}
	desk.up = true
	novnc, _, err = svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc == "" || strings.Contains(novnc, "dead.example") || desk.open != 0 {
		t.Fatalf("back novnc=%q open=%d err=%v", novnc, desk.open, err)
	}
}

// computerDesktop records which computer a look or an unblank was aimed at.
type computerDesktop struct {
	desktopCounter
	node   string
	nudged string
}

func (d *computerDesktop) PeekDesktopView(ctx context.Context, _, _ string) (string, error) {
	id, ok := desktoppool.PinnedComputer(ctx)
	if !ok {
		id = "unpinned"
	}
	d.node = id
	return "http://dockerd.example:6081/vnc.html?autoconnect=1", nil
}

func (d *computerDesktop) NudgeDesktopView(ctx context.Context, _, _ string) error {
	id, _ := desktoppool.PinnedComputer(ctx)
	d.nudged = id
	return nil
}

func TestHeldScreenUnblanksAfterTheLoginWaitEnds(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &liveDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")

	novnc, keyboard, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc == "" || keyboard || desk.open != 0 || desk.nudges != 1 {
		t.Fatalf("hold novnc=%q keyboard=%v open=%d nudges=%d err=%v", novnc, keyboard, desk.open, desk.nudges, err)
	}
	if _, _, err = svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil || desk.nudges != 1 || desk.open != 0 {
		t.Fatalf("second nudges=%d open=%d err=%v", desk.nudges, desk.open, err)
	}
}

func TestLoginWatchAsksTheBotsOwnComputer(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.Bots[0].NodeID = "dn_lab"
	if err := svc.save(context.Background(), "tenant-a", rec); err != nil {
		t.Fatal(err)
	}
	desk := &computerDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")

	if _, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil {
		t.Fatal(err)
	}
	if desk.node != "dn_lab" || desk.nudged != "dn_lab" || desk.open != 0 {
		t.Fatalf("node=%q nudged=%q open=%d", desk.node, desk.nudged, desk.open)
	}
}

func TestLoginWatchDoesNotStartWhenTheLookUpFails(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &blindDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	novnc, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc != "" || desk.open != 0 {
		t.Fatalf("novnc=%q open=%d err=%v", novnc, desk.open, err)
	}
}

func TestWatchDoesNotStartWhenTheLookUpFails(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &blindDesktop{desktopCounter: desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}}
	svc.Desktop = desk
	svc.noteDesktopHeld("tenant-a", "alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	novnc, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || novnc == "" || desk.open != 0 {
		t.Fatalf("novnc=%q open=%d err=%v", novnc, desk.open, err)
	}
}

func TestWakeDesktopViewOpensOnceWhenPollsOverlap(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	desk.openFn = func(ctx context.Context) (string, error) {
		once.Do(func() { close(entered) })
		<-release
		return desk.url, nil
	}
	svc.Desktop = desk

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			_, _, err := svc.WakeDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
			errs <- err
		}()
	}
	<-entered
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	desk.mu.Lock()
	opened := desk.open
	desk.mu.Unlock()
	if opened != 1 {
		t.Fatalf("open=%d, overlapping wakes started more than one desktop", opened)
	}
}

func TestHoldDesktopViewDoesNotStartACanceledPoll(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	desk.openFn = func(context.Context) (string, error) {
		t.Fatal("canceled poll started a desktop")
		return "", nil
	}
	svc.Desktop = desk
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, _, err := svc.HoldDesktopView(ctx, "tenant-a", "alice", "bot_alice"); err == nil {
		t.Fatal("canceled poll returned ok")
	}
	if desk.open != 0 {
		t.Fatalf("open=%d", desk.open)
	}
}

func TestWakeDropsAPictureThatBelongsToAnotherComputer(t *testing.T) {
	const localPage = "http://desktopd.dn_lab.node.invalid/vnc.html?autoconnect=1"
	const cloudPage = "http://dockerd.example:6081/vnc.html?autoconnect=1"
	if !desktopPictureMatchesComputer(cloudPage, "") || desktopPictureMatchesComputer(localPage, "") {
		t.Fatal("cloud bot must keep a cloud page and drop a node page")
	}
	if !desktopPictureMatchesComputer(localPage, "dn_lab") || desktopPictureMatchesComputer(cloudPage, "dn_lab") || desktopPictureMatchesComputer(localPage, "dn_other") {
		t.Fatal("local bot must keep only its own node page")
	}

	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     "http://maclawsrv.example",
		AccessToken: "secret-token",
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &desktopCounter{url: cloudPage}
	svc.Desktop = desk
	dUser := desktop.BotDesktopUser("alice", "bot_alice")
	svc.rememberDesktopView("tenant-a", dUser, localPage)

	watched, _, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if watched != "" || strings.Contains(svc.DesktopViewRaw("tenant-a", dUser), "node.invalid") {
		t.Fatalf("watch=%q raw=%q, cloud bot still showed the local computer", watched, svc.DesktopViewRaw("tenant-a", dUser))
	}
	woken, _, err := svc.WakeDesktopView(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if desk.open != 1 || !strings.HasPrefix(woken, "/api/v1/desktop-handoff/") || strings.Contains(svc.DesktopViewRaw("tenant-a", dUser), "node.invalid") {
		t.Fatalf("wake novnc=%q open=%d raw=%q", woken, desk.open, svc.DesktopViewRaw("tenant-a", dUser))
	}

	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.Bots[0].NodeID = "dn_lab"
	if err := svc.save(context.Background(), "tenant-a", rec); err != nil {
		t.Fatal(err)
	}
	svc.rememberDesktopView("tenant-a", dUser, localPage)
	kept, _, err := svc.DesktopWatch(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil || kept == "" || !strings.Contains(svc.DesktopViewRaw("tenant-a", dUser), "dn_lab") || desk.open != 1 {
		t.Fatalf("local picture watch=%q raw=%q open=%d err=%v", kept, svc.DesktopViewRaw("tenant-a", dUser), desk.open, err)
	}
}

func TestWakeDesktopViewClosedEpochDoesNotPin(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	desk := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc.Desktop = desk

	opened, _, err := svc.WakeDesktopView(WithDesktopWatchEpoch(context.Background(), 1), "tenant-a", "alice", "bot_alice")
	if err != nil || !strings.HasPrefix(opened, "/api/v1/desktop-handoff/") {
		t.Fatalf("open novnc=%q err=%v", opened, err)
	}
	if err := svc.ReleaseUserDesktopView(WithDesktopWatchEpoch(context.Background(), 1), "tenant-a", "alice", "bot_alice"); err != nil {
		t.Fatal(err)
	}
	again, _, err := svc.WakeDesktopView(WithDesktopWatchEpoch(context.Background(), 1), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if again != "" || desk.open != 1 {
		t.Fatalf("again=%q open=%d, closed generation pinned the desktop", again, desk.open)
	}
	reopened, _, err := svc.WakeDesktopView(WithDesktopWatchEpoch(context.Background(), 2), "tenant-a", "alice", "bot_alice")
	if err != nil || !strings.HasPrefix(reopened, "/api/v1/desktop-handoff/") || desk.open != 2 {
		t.Fatalf("reopen novnc=%q open=%d err=%v", reopened, desk.open, err)
	}
}

func TestHoldDesktopViewRefusesOtherPeopleAndDisabledUsers(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	svc.CreateGrant(context.Background(), "tenant-a", Grant{Scope: ScopeUser, TargetID: "bob"})
	if _, _, err := svc.HoldDesktopView(context.Background(), "tenant-a", "bob", "bot_alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign bot err=%v", err)
	}
	if desk, ok := svc.Desktop.(*desktopCounter); !ok || desk.open != 0 {
		t.Fatal("foreign hold opened the desktop")
	}
	// tenant-b grants someone else: alice is outside every grant and disabled.
	svc.CreateGrant(context.Background(), "tenant-b", Grant{Scope: ScopeUser, TargetID: "charlie"})
	if _, _, err := svc.HoldDesktopView(context.Background(), "tenant-b", "alice", "bot_alice"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled tenant err=%v", err)
	}
}

func TestUserWakeHoldSurvivesRestartButExpires(t *testing.T) {
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc1 := NewService(settings)
	svc1.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc1.Now = func() time.Time { return time.Now() }
	if _, _, err := svc1.WakeDesktopView(context.Background(), "tenant-a", "alice", "bot_alice"); err != nil {
		t.Fatal(err)
	}

	svc2 := NewService(settings)
	desk2 := &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	svc2.Desktop = desk2
	stopped, err := svc2.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if stopped || desk2.stop != 0 {
		t.Fatal("restart forgot the user wake hold")
	}

	old := NewService(settings)
	old.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
	old.Now = func() time.Time { return time.Now().Add(time.Hour) }
	stopped, err = old.StopDesktopIfIdle(context.Background(), "tenant-a", "alice", "inst_alice")
	if err != nil {
		t.Fatal(err)
	}
	if !stopped {
		t.Fatal("a stale restored hold still pins the desktop")
	}
}

func TestDeleteBotStopsRunningRunsThenDeletes(t *testing.T) {
	var deletes, cancels int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			deletes++
			if deletes == 1 {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"instance_busy","error":"instance has running runs"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"run_busy","status":"running"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/instances/inst_alice/runs/run_busy/cancel":
			cancels++
			_, _ = w.Write([]byte(`{"id":"run_busy","status":"cancelled"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if deletes != 2 || cancels != 1 {
		t.Fatalf("deletes=%d cancels=%d, want 2 deletes after one cancel", deletes, cancels)
	}
	after, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(after.Bots) != 0 {
		t.Fatalf("bot should be gone after the running run was stopped: %#v err=%v", after, err)
	}
}

func TestDeleteBotReportsWhenRunningTaskCannotBeStopped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"instance_busy","error":"instance has running runs"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"run_busy","status":"running"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"instance_busy","error":"instance has running runs"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	err = svc.DeleteBot(context.Background(), "tenant-a", "bot_alice")
	if !errors.Is(err, ErrBotBusy) {
		t.Fatalf("err=%v, want ErrBotBusy", err)
	}
	after, viewErr := svc.View(context.Background(), "tenant-a")
	if viewErr != nil || len(after.Bots) != 1 || after.Bots[0].ID != "bot_alice" {
		t.Fatalf("bot should remain when the running task cannot be stopped: %#v err=%v", after, viewErr)
	}
}

func TestForceDeleteBotRemovesTheRowWhenTheInstanceStaysBusy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_busy":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"instance_busy","error":"instance has running runs"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_busy/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"run_busy","status":"running"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"instance_busy","error":"instance has running runs"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	onlySum := sha256.Sum256([]byte("only-busy"))
	sharedSum := sha256.Sum256([]byte("shared"))
	onlyHex := hex.EncodeToString(onlySum[:])
	sharedHex := hex.EncodeToString(sharedSum[:])
	now := time.Now()
	busyKey := desktopQueueKey("tenant-a", "alice", "bot_busy")
	keepKey := desktopQueueKey("tenant-a", "alice", "bot_keep")
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_busy", Name: "Busy", InstanceID: "inst_busy", OwnerUserID: "alice"},
			{ID: "bot_keep", Name: "Keep", InstanceID: "inst_keep", OwnerUserID: "alice"},
		},
		Styles: map[string]*botStyleRecord{
			"bot_busy": {Current: BotStyleVersion{Soul: "doomed"}},
			"bot_keep": {Current: BotStyleVersion{Soul: "stay"}},
		},
		Rooms: map[string]*BotRoom{
			"r1": {ID: "r1", Owner: "alice", Name: "group", Members: []string{"bot_busy", "bot_keep"}},
		},
		CrossNotes: []BotCrossNote{
			{ID: "n-report", Owner: "alice", From: "bot_busy", Target: "human", Kind: "report", Text: "done", Files: []BotMailFile{{Name: "a.txt", SHA: onlyHex}, {Name: "b.txt", SHA: sharedHex}}},
			{ID: "n-human", Owner: "alice", From: "human", Target: "bot_busy", Kind: "say", Text: "go"},
			{ID: "n-keep", Owner: "alice", From: "bot_keep", Target: "human", Kind: "say", Text: "stay", Files: []BotMailFile{{Name: "b.txt", SHA: sharedHex}}},
			{ID: "n-bob", Owner: "bob", From: "bot_busy", Target: "human", Kind: "report", Text: "other owner"},
		},
		Desktop: &desktopStateRecord{Queues: map[string][]*desktopQueueItem{
			busyKey: {{ClientMessageID: "q-busy", Content: "wait", EnqueuedAt: now}},
			keepKey: {{ClientMessageID: "q-keep", Content: "stay", EnqueuedAt: now}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.MailFileDir = t.TempDir()
	mailDir := svc.mailFileDir("tenant-a")
	if err := os.MkdirAll(mailDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mailDir, onlyHex), []byte("only-busy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mailDir, sharedHex), []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := svc.SaveConversation(ctx, "tenant-a", "alice", "gui", []ConversationWrite{
		{BotID: "bot_busy", ID: "m-busy", Kind: convKindMessage, Data: json.RawMessage(`{"text":"gone"}`)},
		{BotID: "bot_keep", ID: "m-keep", Kind: convKindMessage, Data: json.RawMessage(`{"text":"stay"}`)},
		{BotID: "bot_busy", ID: "a-busy", Kind: convKindActivity, Data: json.RawMessage(`{"text":"working"}`)},
	}); err != nil {
		t.Fatalf("save conversation: %v", err)
	}
	flight := &desktopQueueItem{ClientMessageID: "q-flight", Content: "fly", EnqueuedAt: now}
	svc.mu.Lock()
	svc.desktopHydrated = map[string]bool{"tenant-a": true}
	svc.desktopQueues = map[string][]*desktopQueueItem{
		busyKey: {{ClientMessageID: "q-busy", Content: "wait", EnqueuedAt: now}},
		keepKey: {{ClientMessageID: "q-keep", Content: "stay", EnqueuedAt: now}},
	}
	svc.desktopStarting = map[string]*desktopQueueItem{
		desktopStartingKey("tenant-a", "alice", "bot_busy", "q-flight"): flight,
	}
	svc.desktopAskSession = map[string]desktopAskOwner{
		desktopAdmitKey("tenant-a", "alice", "bot_busy", ""): {session: "thread-1", at: now},
	}
	svc.desktopAttention = map[string]string{
		desktopAttentionKey("tenant-a", "alice", "bot_busy"): "login",
	}
	svc.mu.Unlock()

	if _, err := svc.ForceDeleteBot(ctx, "tenant-a", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing bot err=%v", err)
	}
	if err := svc.DeleteBot(ctx, "tenant-a", "bot_busy"); !errors.Is(err, ErrBotBusy) {
		t.Fatalf("normal delete err=%v, want ErrBotBusy", err)
	}
	still, viewErr := svc.View(ctx, "tenant-a")
	if viewErr != nil || len(still.Bots) != 2 {
		t.Fatalf("normal delete should keep both bots: %#v err=%v", still.Bots, viewErr)
	}
	result, err := svc.ForceDeleteBot(ctx, "tenant-a", "bot_busy")
	if err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}
	if result.InstanceRemoved {
		t.Fatal("instance_removed should be false while the instance stays busy")
	}
	after, viewErr := svc.View(ctx, "tenant-a")
	if viewErr != nil || len(after.Bots) != 1 || after.Bots[0].ID != "bot_keep" {
		t.Fatalf("bots after force delete: %#v err=%v", after.Bots, viewErr)
	}
	svc.mu.Lock()
	rec, err := svc.load(ctx, "tenant-a")
	queues := append([]*desktopQueueItem{}, svc.desktopQueues[keepKey]...)
	_, busyQueued := svc.desktopQueues[busyKey]
	_, startingLeft := svc.desktopStarting[desktopStartingKey("tenant-a", "alice", "bot_busy", "q-flight")]
	_, askLeft := svc.desktopAskSession[desktopAdmitKey("tenant-a", "alice", "bot_busy", "")]
	attention := svc.desktopAttention[desktopAttentionKey("tenant-a", "alice", "bot_busy")]
	lg := svc.conv().logs[convKey("tenant-a", "alice")]
	var memoryBots []string
	if lg != nil {
		for _, e := range lg.entries {
			if e.BotID == "bot_busy" {
				memoryBots = append(memoryBots, e.ID)
			}
		}
	}
	svc.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if rec.Styles["bot_busy"] != nil || rec.Styles["bot_keep"] == nil || rec.Styles["bot_keep"].Current.Soul != "stay" {
		t.Fatalf("styles = %#v", rec.Styles)
	}
	for _, n := range rec.CrossNotes {
		if n.Owner == "alice" && (n.From == "bot_busy" || n.Target == "bot_busy") {
			t.Fatalf("alice note for the deleted bot still stored: %+v", n)
		}
	}
	var bob, keepNote bool
	for _, n := range rec.CrossNotes {
		if n.ID == "n-bob" {
			bob = true
		}
		if n.ID == "n-keep" {
			keepNote = true
		}
	}
	if !bob || !keepNote {
		t.Fatalf("notes = %+v", rec.CrossNotes)
	}
	if rec.Rooms["r1"] == nil || len(rec.Rooms["r1"].Members) != 1 || rec.Rooms["r1"].Members[0] != "bot_keep" {
		t.Fatalf("room = %+v", rec.Rooms["r1"])
	}
	if _, ok := rec.Desktop.Queues[busyKey]; ok || len(rec.Desktop.Queues[keepKey]) != 1 {
		t.Fatalf("stored queues = %#v", rec.Desktop.Queues)
	}
	if busyQueued || startingLeft || len(queues) != 1 || askLeft || attention != "" {
		t.Fatalf("memory queue busy=%v starting=%v keep=%d ask=%v attention=%q", busyQueued, startingLeft, len(queues), askLeft, attention)
	}
	svc.finishQueued("tenant-a", "alice", "bot_busy", flight, "running", "run-x")
	svc.pushFrontDesktopQueue("tenant-a", "alice", "bot_busy", flight)
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_busy", desktopQueueItem{ClientMessageID: "q-new", Content: "again"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("enqueue after delete err=%v", err)
	}
	svc.mu.Lock()
	_, busyQueued = svc.desktopQueues[busyKey]
	svc.mu.Unlock()
	if busyQueued {
		t.Fatal("a drain that already held the item wrote the queue back")
	}
	rec, err = svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.Desktop.Queues[busyKey]; ok {
		t.Fatalf("stored queue came back: %#v", rec.Desktop.Queues)
	}
	if len(memoryBots) != 0 {
		t.Fatalf("journal still has bot_busy entries %v", memoryBots)
	}
	journal, err := settings.Get(ctx, convKey("tenant-a", "alice"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(journal, "bot_busy") || !strings.Contains(journal, "bot_keep") {
		t.Fatalf("stored journal = %s", journal)
	}
	if _, err := os.Stat(filepath.Join(mailDir, onlyHex)); !os.IsNotExist(err) {
		t.Fatalf("unreferenced mail file err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(mailDir, sharedHex)); err != nil {
		t.Fatalf("shared mail file: %v", err)
	}
}

// settingsGate fails selected writes. The inner store keeps every other key.
type settingsGate struct {
	inner     *memSettings
	blockBot  bool
	blockConv bool
}

func (g *settingsGate) Get(ctx context.Context, key string) (string, error) {
	return g.inner.Get(ctx, key)
}

func (g *settingsGate) Set(ctx context.Context, key, value string) error {
	if g.blockConv && strings.Contains(key, convSettingsTag) {
		return errors.New("disk full")
	}
	if g.blockBot && strings.Contains(key, "bot_management") && !strings.Contains(key, convSettingsTag) {
		return errors.New("disk full")
	}
	return g.inner.Set(ctx, key, value)
}

func TestForceDeleteKeepsTheQueueWhenTheSaveFails(t *testing.T) {
	now := time.Now()
	key := desktopQueueKey("tenant-a", "alice", "bot_a")
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots: []Bot{{ID: "bot_a", Name: "A", OwnerUserID: "alice"}},
		Desktop: &desktopStateRecord{Queues: map[string][]*desktopQueueItem{
			key: {{ClientMessageID: "q", Content: "stay", EnqueuedAt: now}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(&settingsGate{inner: settings, blockBot: true})
	svc.mu.Lock()
	svc.desktopHydrated = map[string]bool{"tenant-a": true}
	svc.desktopQueues = map[string][]*desktopQueueItem{
		key: {{ClientMessageID: "q", Content: "stay", EnqueuedAt: now}},
	}
	svc.mu.Unlock()

	if _, err := svc.ForceDeleteBot(context.Background(), "tenant-a", "bot_a"); err == nil {
		t.Fatal("a failed save should fail the delete")
	}
	view, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(view.Bots) != 1 || view.Bots[0].ID != "bot_a" {
		t.Fatalf("bot after failed save: %#v err=%v", view.Bots, err)
	}
	svc.mu.Lock()
	left := len(svc.desktopQueues[key])
	svc.mu.Unlock()
	if left != 1 {
		t.Fatalf("memory queue len=%d", left)
	}
	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil || len(rec.Desktop.Queues[key]) != 1 {
		t.Fatalf("stored queue = %#v err=%v", rec.Desktop, err)
	}
}

func TestForceDeleteKeepsTheJournalWhenThePersistFails(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{Bots: []Bot{
		{ID: "bot_busy", Name: "Busy", OwnerUserID: "alice"},
		{ID: "bot_keep", Name: "Keep", OwnerUserID: "alice"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	ctx := context.Background()
	if _, err := svc.SaveConversation(ctx, "tenant-a", "alice", "gui", []ConversationWrite{
		{BotID: "bot_busy", ID: "m-busy", Kind: convKindMessage, Data: json.RawMessage(`{"text":"gone"}`)},
		{BotID: "bot_keep", ID: "m-keep", Kind: convKindMessage, Data: json.RawMessage(`{"text":"stay"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	svc.System = &settingsGate{inner: settings, blockConv: true}
	if _, err := svc.ForceDeleteBot(ctx, "tenant-a", "bot_busy"); err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}
	view, err := svc.View(ctx, "tenant-a")
	if err != nil || len(view.Bots) != 1 || view.Bots[0].ID != "bot_keep" {
		t.Fatalf("bots = %#v err=%v", view.Bots, err)
	}
	lg := svc.conv().logs[convKey("tenant-a", "alice")]
	if lg == nil {
		t.Fatal("journal missing")
	}
	var ids []string
	for _, e := range lg.entries {
		ids = append(ids, e.BotID+":"+e.ID)
	}
	if strings.Join(ids, ",") != "bot_busy:m-busy,bot_keep:m-keep" {
		t.Fatalf("memory journal = %v", ids)
	}
	journal, err := settings.Get(ctx, convKey("tenant-a", "alice"))
	if err != nil || !strings.Contains(journal, "bot_busy") || !strings.Contains(journal, "bot_keep") {
		t.Fatalf("stored journal = %s err=%v", journal, err)
	}
}

type desktopStopLog struct {
	users []string
	opens []string
}

func (d *desktopStopLog) Open(_ context.Context, _, userID string) (string, error) {
	d.opens = append(d.opens, userID)
	return "", nil
}

func (d *desktopStopLog) Stop(_ context.Context, _, userID string) error {
	d.users = append(d.users, userID)
	return nil
}

func TestForceDeleteStopsTheIsolatedDesktopAndLeavesTheOwnerPin(t *testing.T) {
	isoUser := desktop.BotDesktopUser("alice", "bot_iso")
	ownerKey := desktopViewKey("tenant-a", "alice")
	isoKey := desktopViewKey("tenant-a", isoUser)
	settings := &memSettings{}
	raw, err := json.Marshal(record{Bots: []Bot{
		{ID: "bot_iso", Name: "Iso", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeIsolated},
		{ID: "bot_shared", Name: "Shared", OwnerUserID: "alice"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	stops := &desktopStopLog{}
	svc := NewService(settings)
	svc.Desktop = stops
	svc.mu.Lock()
	svc.desktopHydrated = map[string]bool{"tenant-a": true}
	svc.desktopHeld = map[string]string{ownerKey: "bot_shared", isoKey: "bot_iso"}
	svc.desktopHoldTurn = map[string]string{ownerKey: "turn-shared", isoKey: "turn-iso"}
	svc.desktopControl = map[string]desktopControlHold{isoKey: {BotID: "bot_iso", MachineID: "m1"}}
	svc.mu.Unlock()

	if _, err := svc.ForceDeleteBot(context.Background(), "tenant-a", "bot_iso"); err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}
	if len(stops.users) != 1 || stops.users[0] != isoUser {
		t.Fatalf("stopped %#v, want %s", stops.users, isoUser)
	}
	svc.mu.Lock()
	ownerHeld := svc.desktopHeld[ownerKey]
	_, isoHeld := svc.desktopHeld[isoKey]
	ownerTurn := svc.desktopHoldTurn[ownerKey]
	_, isoTurn := svc.desktopHoldTurn[isoKey]
	_, controlLeft := svc.desktopControl[isoKey]
	svc.mu.Unlock()
	if ownerHeld != "bot_shared" || isoHeld || ownerTurn != "turn-shared" || isoTurn || controlLeft {
		t.Fatalf("held owner=%q iso=%v turn owner=%q iso=%v control=%v", ownerHeld, isoHeld, ownerTurn, isoTurn, controlLeft)
	}
	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Desktop == nil || rec.Desktop.Pins[ownerKey] == nil || rec.Desktop.Pins[ownerKey].HeldByBot != "bot_shared" {
		t.Fatalf("owner pin = %#v", rec.Desktop)
	}
	if _, ok := rec.Desktop.Pins[isoKey]; ok {
		t.Fatalf("isolated pin still stored: %#v", rec.Desktop.Pins[isoKey])
	}
}

func TestForceDeleteKeepsASharedHoldWhenTheKeyboardBotIsRemoved(t *testing.T) {
	ownerKey := desktopViewKey("tenant-a", "alice")
	settings := &memSettings{}
	raw, err := json.Marshal(record{Bots: []Bot{
		{ID: "bot_hold", Name: "Hold", OwnerUserID: "alice"},
		{ID: "bot_key", Name: "Key", OwnerUserID: "alice"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	stops := &desktopStopLog{}
	svc := NewService(settings)
	svc.Desktop = stops
	svc.mu.Lock()
	svc.desktopHydrated = map[string]bool{"tenant-a": true}
	svc.desktopHeld = map[string]string{ownerKey: "bot_hold"}
	svc.desktopKeyboardTaken = map[string]string{ownerKey: "bot_key"}
	svc.desktopKeyboardTurn = map[string]string{ownerKey: "turn-key"}
	svc.desktopHoldTurn = map[string]string{ownerKey: "turn-hold"}
	svc.mu.Unlock()

	if _, err := svc.ForceDeleteBot(context.Background(), "tenant-a", "bot_key"); err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}
	if len(stops.users) != 0 {
		t.Fatalf("stopped the shared desktop: %#v", stops.users)
	}
	svc.mu.Lock()
	held := svc.desktopHeld[ownerKey]
	_, keyboard := svc.desktopKeyboardTaken[ownerKey]
	_, keyTurn := svc.desktopKeyboardTurn[ownerKey]
	holdTurn := svc.desktopHoldTurn[ownerKey]
	svc.mu.Unlock()
	if held != "bot_hold" || keyboard || keyTurn || holdTurn != "turn-hold" {
		t.Fatalf("held=%q keyboard=%v keyTurn=%v holdTurn=%q", held, keyboard, keyTurn, holdTurn)
	}
	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	pin := rec.Desktop.Pins[ownerKey]
	if pin == nil || pin.HeldByBot != "bot_hold" || pin.KeyboardBy != "" {
		t.Fatalf("pin = %#v", pin)
	}
}

func TestForceDeleteEpochStaysAheadOfAnItemPoppedBeforeTheIdReturns(t *testing.T) {
	now := time.Now()
	key := desktopQueueKey("tenant-a", "alice", "bot_a")
	settings := &memSettings{}
	raw, err := json.Marshal(record{Bots: []Bot{{ID: "bot_a", Name: "A", OwnerUserID: "alice"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.queueDrainOff = true
	old := &desktopQueueItem{ClientMessageID: "q-old", Content: "old", EnqueuedAt: now}
	if _, err := svc.ForceDeleteBot(context.Background(), "tenant-a", "bot_a"); err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}
	// Creating the same id opens the queue and leaves the epoch advanced.
	svc.mu.Lock()
	delete(svc.desktopQueueClosed, key)
	epoch := svc.desktopQueueEpoch[key]
	svc.mu.Unlock()
	if epoch == 0 {
		t.Fatal("removal rewound the queue epoch")
	}
	svc.finishQueued("tenant-a", "alice", "bot_a", old, "running", "run-old")
	svc.pushFrontDesktopQueue("tenant-a", "alice", "bot_a", old)
	if err := svc.dispatchQueuedItem("tenant-a", "alice", "bot_a", old); err != nil {
		t.Fatalf("stale dispatch: %v", err)
	}
	fresh := &desktopQueueItem{ClientMessageID: "q-new", Content: "new", EnqueuedAt: now, queueEpoch: epoch}
	svc.finishQueued("tenant-a", "alice", "bot_a", fresh, "running", "run-new")
	svc.mu.Lock()
	items := append([]*desktopQueueItem{}, svc.desktopQueues[key]...)
	_, closed := svc.desktopQueueClosed[key]
	svc.mu.Unlock()
	if closed {
		t.Fatal("the returned id left the queue closed")
	}
	if len(items) != 1 || items[0].ClientMessageID != "q-new" {
		t.Fatalf("queue = %#v", items)
	}
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_a", desktopQueueItem{ClientMessageID: "q-park", Content: "park"}); err != nil {
		t.Fatalf("enqueue after the id returns: %v", err)
	}
}

func TestForceDeleteRefusesRuntimeWritesAfterRemoval(t *testing.T) {
	ownerKey := desktopViewKey("tenant-a", "alice")
	settings := &memSettings{}
	raw, err := json.Marshal(record{Bots: []Bot{
		{ID: "bot_a", Name: "A", OwnerUserID: "alice"},
		{ID: "bot_keep", Name: "Keep", OwnerUserID: "alice"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.queueDrainOff = true
	svc.mu.Lock()
	svc.desktopHydrated = map[string]bool{"tenant-a": true}
	svc.desktopHeld = map[string]string{ownerKey: "bot_a"}
	svc.mu.Unlock()

	if _, err := svc.ForceDeleteBot(context.Background(), "tenant-a", "bot_a"); err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_a", desktopQueueItem{ClientMessageID: "q-late", Content: "late"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("enqueue after removal: %v", err)
	}
	if _, _, err := svc.claimDesktopTurnPref("tenant-a", "alice", "bot_a", "turn-late", "task", "execute", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim after removal: %v", err)
	}
	svc.followAdmittedDesktopRun(admittedDesktopFollow{
		TenantID: "tenant-a", UserID: "alice", BotID: "bot_a", RunID: "run-late", InstanceID: "inst-late",
	})
	reply, settled, err := svc.settleAdmittedDesktopRun("tenant-a", "alice", "bot_a", "run-late", func() (Reply, error) {
		svc.noteDesktopHeld("tenant-a", "alice", "bot_a", "turn-settle")
		return Reply{Text: "still answered"}, nil
	})
	if err != nil || !settled || reply.Text != "still answered" {
		t.Fatalf("settle reply = %#v settled=%v err=%v", reply, settled, err)
	}
	svc.noteDesktopHeld("tenant-a", "alice", "bot_a", "turn-late")
	svc.keepDesktopWithoutKeyboard("tenant-a", "alice", "bot_a", "turn-late")
	isoUser := desktop.BotDesktopUser("alice", "bot_a")
	svc.noteDesktopHeld("tenant-a", isoUser, "bot_a", "turn-iso")
	svc.noteDesktopAttention("tenant-a", "alice", "bot_a", "login")
	svc.mu.Lock()
	if svc.desktopKeyboardTaken == nil {
		svc.desktopKeyboardTaken = map[string]string{}
	}
	svc.desktopKeyboardTaken[ownerKey] = "bot_keep"
	svc.mu.Unlock()
	svc.restoreDesktopKeyboard("tenant-a", "alice", "bot_a")
	svc.releaseDesktopKeyboard("tenant-a", "alice", "bot_a", "turn-late")

	startKey := desktopStartingKey("tenant-a", "alice", "bot_a", "q-new")
	stale := &desktopQueueItem{ClientMessageID: "q-old", Content: "old"}
	fresh := &desktopQueueItem{ClientMessageID: "q-new", Content: "new"}
	svc.mu.Lock()
	if svc.desktopStarting == nil {
		svc.desktopStarting = map[string]*desktopQueueItem{}
	}
	svc.desktopStarting[startKey] = fresh
	svc.mu.Unlock()
	svc.releaseDesktopStarting(startKey, stale)
	svc.mu.Lock()
	kept := svc.desktopStarting[startKey] == fresh
	held := svc.desktopHeld[ownerKey]
	_, isoHeld := svc.desktopHeld[desktopViewKey("tenant-a", isoUser)]
	keyboard := svc.desktopKeyboardTaken[ownerKey]
	admits := len(svc.desktopAdmits)
	attention := svc.desktopAttention[desktopAttentionKey("tenant-a", "alice", "bot_a")]
	svc.mu.Unlock()
	if !kept {
		t.Fatal("a stale dispatch cleared the new starting item")
	}
	svc.releaseDesktopStarting(startKey, fresh)
	svc.mu.Lock()
	_, startingLeft := svc.desktopStarting[startKey]
	svc.persistDesktopState("tenant-a")
	svc.mu.Unlock()
	if startingLeft || held != "" || isoHeld || keyboard != "bot_keep" || admits != 0 || attention != "" {
		t.Fatalf("held=%q iso=%v keyboard=%q admits=%d attention=%q starting=%v", held, isoHeld, keyboard, admits, attention, startingLeft)
	}
	rec, err := svc.load(context.Background(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Desktop != nil {
		if len(rec.Desktop.Tasks) != 0 || len(rec.Desktop.Queues) != 0 {
			t.Fatalf("desktop came back: tasks=%d queues=%d", len(rec.Desktop.Tasks), len(rec.Desktop.Queues))
		}
		if pin := rec.Desktop.Pins[ownerKey]; pin != nil && (pin.HeldByBot != "" || pin.KeyboardBy != "") {
			t.Fatalf("pin came back: %#v", pin)
		}
	}
}

func TestForceDeleteStopsTheWatcherFromWritingTheBotBack(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{Bots: []Bot{
		{ID: "bot_a", Name: "A", OwnerUserID: "alice"},
		{ID: "bot_keep", Name: "Keep", OwnerUserID: "alice"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	stops := &desktopStopLog{}
	svc := NewService(settings)
	svc.Desktop = stops
	svc.MailFileDir = t.TempDir()
	svc.queueDrainOff = true
	svc.mu.Lock()
	svc.desktopHydrated = map[string]bool{"tenant-a": true}
	svc.mu.Unlock()
	if _, err := svc.ForceDeleteBot(context.Background(), "tenant-a", "bot_a"); err != nil {
		t.Fatalf("ForceDeleteBot: %v", err)
	}

	finished := make(chan struct{})
	go func() {
		svc.watchAdmittedDesktopRun(admittedDesktopFollow{
			TenantID: "tenant-a", UserID: "alice", BotID: "bot_a", InstanceID: "inst", RunID: "run-watch",
		}, &desktopAdmitState{})
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher kept polling after the bot was removed")
	}

	if _, opened, err := svc.openDesktop(context.Background(), "tenant-a", "alice", "inst", "bot_a"); err != nil || opened || len(stops.opens) != 0 {
		t.Fatalf("open after removal: opened=%v err=%v opens=%v", opened, err, stops.opens)
	}
	svc.noteDesktopAskOwner("tenant-a", "alice", "bot_a", "thread-a", Reply{AskUserQuestion: "继续？"})
	if err := svc.keepDesktopRunMedia("tenant-a", "alice", "bot_a", "run-watch", []ReplyImage{{Data: "png"}}, nil); err != nil {
		t.Fatalf("keep media: %v", err)
	}
	if _, err := os.Stat(filepath.Join(svc.desktopRunMediaDir("tenant-a", "alice", "bot_a"), "run-watch.json")); !os.IsNotExist(err) {
		t.Fatalf("run media came back: %v", err)
	}
	svc.mu.Lock()
	_, ask := svc.desktopAskSession[desktopAdmitKey("tenant-a", "alice", "bot_a", "")]
	svc.mu.Unlock()
	if ask {
		t.Fatal("ask session came back")
	}
	// The same id, once created again, can keep a result.
	svc.mu.Lock()
	delete(svc.desktopQueueClosed, desktopQueueKey("tenant-a", "alice", "bot_a"))
	svc.mu.Unlock()
	if err := svc.keepDesktopRunMedia("tenant-a", "alice", "bot_a", "run-new", []ReplyImage{{Data: "png"}}, nil); err != nil {
		t.Fatalf("keep media after the id returns: %v", err)
	}
	if _, err := os.Stat(filepath.Join(svc.desktopRunMediaDir("tenant-a", "alice", "bot_a"), "run-new.json")); err != nil {
		t.Fatalf("media after the id returns: %v", err)
	}
}

func TestDesktopViewOpenTimeoutOutlastsRedroidBoot(t *testing.T) {
	if desktopViewOpenTimeout < desktop.RedroidFirstBootWait || desktopViewOpenTimeout != desktop.RedroidOpenBudget {
		t.Fatalf("view open timeout %s, want %s over boot %s", desktopViewOpenTimeout, desktop.RedroidOpenBudget, desktop.RedroidFirstBootWait)
	}
	ctx, cancel := desktopViewOpenContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("open context has no deadline")
	}
	if remain := time.Until(deadline); remain < desktop.RedroidFirstBootWait {
		t.Fatalf("view open remaining %s is shorter than redroid boot %s", remain, desktop.RedroidFirstBootWait)
	}
}
