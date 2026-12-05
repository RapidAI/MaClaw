package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// desktopClaimUsers is an in-memory user repository for the claim path. One
// account is reachable by email and one by phone.
type desktopClaimUsers struct {
	items []*store.User
	phones map[string]string
}

func (u desktopClaimUsers) Create(context.Context, *store.User) error                 { return nil }
func (u desktopClaimUsers) GetByID(context.Context, string) (*store.User, error)      { return nil, nil }
func (u desktopClaimUsers) GetByEmail(context.Context, string) (*store.User, error)   { return nil, nil }
func (u desktopClaimUsers) List(context.Context) ([]*store.User, error)               { return u.items, nil }
func (u desktopClaimUsers) ListByTenant(context.Context, string) ([]*store.User, error) {
	return u.items, nil
}
func (u desktopClaimUsers) DeleteByEmail(context.Context, string) error                { return nil }
func (u desktopClaimUsers) DeleteByTenantEmail(context.Context, string, string) error { return nil }
func (u desktopClaimUsers) UpdateSmartRoute(context.Context, string, bool) error      { return nil }
func (u desktopClaimUsers) MarkEmailVerified(context.Context, string, string) error   { return nil }
func (u desktopClaimUsers) ListIdentitiesByUser(context.Context, string, string) ([]*store.UserIdentity, error) {
	return nil, nil
}
func (u desktopClaimUsers) UpsertIdentity(context.Context, *store.UserIdentity) error { return nil }

func (u desktopClaimUsers) GetByTenantEmail(_ context.Context, tenantID, email string) (*store.User, error) {
	for _, item := range u.items {
		if item.TenantID == tenantID && strings.EqualFold(item.Email, email) {
			return item, nil
		}
	}
	return nil, nil
}

func (u desktopClaimUsers) GetByTenantIdentity(_ context.Context, tenantID, kind, value string) (*store.User, error) {
	if kind != "phone" {
		return nil, nil
	}
	for _, item := range u.items {
		if item.TenantID == tenantID && u.phones[item.ID] == value {
			return item, nil
		}
	}
	return nil, nil
}

// desktopClaimAuth is the identity the claim handlers see.
type desktopClaimAuth struct {
	tenantID string
	userID   string
	users    desktopClaimUsers
}

func (a desktopClaimAuth) AuthenticateMachine(_ context.Context, machineID, token string) (*auth.MachinePrincipal, error) {
	if token != "tok" {
		return nil, errors.New("bad token")
	}
	return &auth.MachinePrincipal{TenantID: a.tenantID, UserID: a.userID, MachineID: machineID}, nil
}

func (a desktopClaimAuth) AuthenticateViewer(context.Context, string) (*auth.ViewerPrincipal, error) {
	return nil, errors.New("no viewer")
}

func (a desktopClaimAuth) UsersRepo() store.UserRepository { return a.users }

func (a desktopClaimAuth) BoundPhoneNumberForUser(_ context.Context, user *store.User) (string, error) {
	return a.users.phones[user.ID], nil
}

// desktopClaimMailer keeps what would have been delivered.
type desktopClaimMailer struct {
	sent []string
	body string
}

func (m *desktopClaimMailer) Send(_ context.Context, to []string, _ string, body string) error {
	m.sent = append(m.sent, to...)
	m.body = body
	return nil
}

func claimRequest(t *testing.T, handler http.HandlerFunc, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Machine-ID", "machine-1")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestDesktopEnvClaimGivesCodesForOwnAccountWithoutVerification(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	authn := desktopClaimAuth{
		tenantID: "tenant-a",
		userID:   "u-alice",
		users: desktopClaimUsers{items: []*store.User{
			{ID: "u-alice", TenantID: "tenant-a", Email: "alice@example.com"},
		}},
	}
	mailer := &desktopClaimMailer{}
	handler := PostDesktopEnvClaimHandler(authn, reg, mailer, nil, nil)
	rec := claimRequest(t, handler, "/api/v1/bots/desktop-env/claim", map[string]any{
		"account": "Alice@Example.com",
		"devices": []string{"macos", "ios_simulator"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Verified bool              `json:"verified"`
		Account  string            `json:"account"`
		Codes    map[string]string `json:"codes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Verified || out.Account != "u-alice" {
		t.Fatalf("claim response %+v", out)
	}
	if len(out.Codes) != 2 || out.Codes["macos"] == "" || out.Codes["ios_simulator"] == "" {
		t.Fatalf("one code per computer expected, got %+v", out.Codes)
	}
	if len(mailer.sent) != 0 {
		t.Fatalf("own account must not need a verification code, sent %v", mailer.sent)
	}
	// The code enrolls the machine with its own name and device kind.
	pool := desktoppool.New(settings, nil)
	enroll := PostDesktopEnvEnrollHandler(reg, pool, nil)
	body := map[string]any{
		"code": out.Codes["macos"], "account": out.Account, "tenant_id": "tenant-a",
		"desktopd_key": "key-1", "name": "Alice MacBook", "device": "macos",
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(raw))
	erec := httptest.NewRecorder()
	enroll(erec, req)
	if erec.Code != http.StatusCreated && erec.Code != http.StatusOK {
		t.Fatalf("enroll status=%d body=%s", erec.Code, erec.Body.String())
	}
	var created struct {
		NodeID string `json:"node_id"`
	}
	if err := json.Unmarshal(erec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(context.Background(), created.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.Name != "Alice MacBook" {
		t.Fatalf("node name %q", node.Name)
	}
	if node.DeviceKind != desktop.BotDeviceKindMacOS {
		t.Fatalf("node device kind %q", node.DeviceKind)
	}
	if node.OwnerUserID != "u-alice" || node.BoundAccount != "u-alice" {
		t.Fatalf("node owner=%q bound=%q", node.OwnerUserID, node.BoundAccount)
	}
	if node.HostKind != "gui" {
		t.Fatalf("node host kind %q", node.HostKind)
	}
}

func TestDesktopEnvClaimRefusesUnknownAccount(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := edgenode.NewRegistry(&edgeMemSettings{})
	authn := desktopClaimAuth{tenantID: "tenant-a", userID: "u-alice"}
	rec := claimRequest(t, PostDesktopEnvClaimHandler(authn, reg, &desktopClaimMailer{}, nil, nil),
		"/api/v1/bots/desktop-env/claim", map[string]any{"account": "nobody@example.com"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown account status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDesktopEnvClaimForAnotherAccountNeedsTheCode(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := edgenode.NewRegistry(&edgeMemSettings{})
	authn := desktopClaimAuth{
		tenantID: "tenant-a",
		userID:   "u-requester",
		users: desktopClaimUsers{items: []*store.User{
			{ID: "u-bob", TenantID: "tenant-a", Email: "bob@example.com"},
		}},
	}
	mailer := &desktopClaimMailer{}
	claim := PostDesktopEnvClaimHandler(authn, reg, mailer, nil, nil)
	rec := claimRequest(t, claim, "/api/v1/bots/desktop-env/claim", map[string]any{
		"account": "bob@example.com",
		"devices": []string{"macos"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Verified bool              `json:"verified"`
		Codes    map[string]string `json:"codes"`
		SentTo   string            `json:"sent_to"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Verified || len(out.Codes) != 0 {
		t.Fatalf("another account must not get a code yet: %+v", out)
	}
	if out.SentTo != "b***@example.com" {
		t.Fatalf("masked destination %q", out.SentTo)
	}
	if len(mailer.sent) != 1 || mailer.sent[0] != "bob@example.com" {
		t.Fatalf("verification mail %v", mailer.sent)
	}
	verify := PostDesktopEnvClaimVerifyHandler(authn, reg, nil, nil)
	bad := claimRequest(t, verify, "/api/v1/bots/desktop-env/claim/verify", map[string]any{
		"account": "bob@example.com", "code": "000000", "devices": []string{"macos"},
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("wrong code status=%d body=%s", bad.Code, bad.Body.String())
	}
	code := regexp.MustCompile(`\d{6}`).FindString(mailer.body)
	if code == "" {
		t.Fatalf("no verification code in %q", mailer.body)
	}
	good := claimRequest(t, verify, "/api/v1/bots/desktop-env/claim/verify", map[string]any{
		"account": "bob@example.com", "code": code, "devices": []string{"macos"},
	})
	if good.Code != http.StatusOK {
		t.Fatalf("verify status=%d body=%s", good.Code, good.Body.String())
	}
	var verified struct {
		Verified bool              `json:"verified"`
		Account  string            `json:"account"`
		Codes    map[string]string `json:"codes"`
	}
	if err := json.Unmarshal(good.Body.Bytes(), &verified); err != nil {
		t.Fatal(err)
	}
	if !verified.Verified || verified.Account != "u-bob" || verified.Codes["macos"] == "" {
		t.Fatalf("verified response %+v", verified)
	}
}

func TestDesktopEnvEnrollDoesNotCreateCodeBooksForUnknownTenants(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := edgenode.NewRegistry(&edgeMemSettings{})
	raw, _ := json.Marshal(map[string]any{
		"code": "AAAAAAAAAAAAAAAA", "account": "u-alice", "tenant_id": "tenant-nobody",
		"desktopd_key": "key-1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	PostDesktopEnvEnrollHandler(reg, nil, nil)(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("enroll status=%d body=%s", rec.Code, rec.Body.String())
	}
	if desktopEnvBookIfExists("tenant-nobody") != nil {
		t.Fatal("an anonymous enroll must not create a code book")
	}
}

func TestDesktopEnvClaimRateLimitStopsTheFlood(t *testing.T) {
	// The limiter is process wide, so this case uses its own requester.
	const requester = "u-rate-limit-case"
	for i := 0; i < desktopEnvClaimRateMax; i++ {
		if !desktopEnvClaimRateAllow("tenant-rate", requester) {
			t.Fatalf("request %d was refused too early", i)
		}
	}
	if desktopEnvClaimRateAllow("tenant-rate", requester) {
		t.Fatal("the rate limit did not kick in")
	}
	if !desktopEnvClaimRateAllow("tenant-rate", "u-other") {
		t.Fatal("the limit must be per requester")
	}
}

func TestDesktopEnvOwnedByIgnoresIssuedByOnContainerNodes(t *testing.T) {
	if desktopEnvOwnedBy(edgenode.Node{IssuedBy: "alice"}, "alice") {
		t.Fatal("a container node's issuer is not its owner")
	}
	if !desktopEnvOwnedBy(edgenode.Node{HostKind: "gui", IssuedBy: "alice"}, "alice") {
		t.Fatal("the machine that registered a GUI computer may remove it")
	}
}
