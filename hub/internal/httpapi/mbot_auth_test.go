package httpapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	storesqlite "github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

type mbotCaptureMail struct {
	body  string
	calls int
}

func (m *mbotCaptureMail) Send(_ context.Context, _ []string, _, body string) error {
	m.calls++
	m.body = body
	return nil
}

type mbotRouteStub struct {
	allow bool
	hub   string
}

func (mbotRouteStub) SyncUserRoute(context.Context, string, ...string) error { return nil }
func (mbotRouteStub) SyncUserRouteReplaceAll(context.Context, string, ...string) error {
	return nil
}
func (s mbotRouteStub) AllowsUserRoute(context.Context, string, ...string) (bool, string, error) {
	return s.allow, s.hub, nil
}

func newMbotAuthFixture(t *testing.T) (*auth.IdentityService, *store.Store, *botmgmt.Service) {
	t.Helper()
	provider, err := storesqlite.NewProvider(storesqlite.Config{DSN: filepath.Join(t.TempDir(), "hub.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := storesqlite.RunMigrations(provider.Write); err != nil {
		t.Fatal(err)
	}
	st := storesqlite.NewStore(provider)
	identity := auth.NewIdentityService(st.Users, st.Enrollments, st.EmailBlocks, st.Machines, st.ViewerTokens, st.LoginTokens, st.System, nil, "open", true, nil, "http://127.0.0.1:8080")
	return identity, st, botmgmt.NewService(st.System)
}

func mbotCreateUser(t *testing.T, st *store.Store, id, tenant, email string) {
	t.Helper()
	now := time.Now().UTC()
	if err := st.Users.Create(context.Background(), &store.User{
		ID: id, TenantID: tenant, Email: email, SN: "sn-" + id, Status: "active", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func mbotPost(handler http.Handler, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func mbotCode(t *testing.T, body string) string {
	t.Helper()
	match := regexp.MustCompile(`\d{6}`).FindString(body)
	if match == "" {
		t.Fatalf("verification code missing from %q", body)
	}
	return match
}

func mbotErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	code, _ := payload["code"].(string)
	return code
}

func mbotJSONField(t *testing.T, rec *httptest.ResponseRecorder, field string) string {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	value, _ := payload[field].(string)
	return value
}

func mbotCookieFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == mbotSessionCookie {
			return cookie
		}
	}
	t.Fatalf("mbot_session missing, headers=%v body=%s", rec.Header(), rec.Body.String())
	return nil
}

func TestMbotEmailLoginSetsViewerCookie(t *testing.T) {
	identity, st, bots := newMbotAuthFixture(t)
	const tenant = store.DefaultTenantID
	const email = "mbot-login@example.com"
	mbotCreateUser(t, st, "user-a", tenant, email)
	if err := st.System.Set(context.Background(), botmgmt.SettingsKey, `{"bots":[{"id":"bot-a","name":"Alpha","owner_user_id":"user-a","instance_id":"inst","created_at":"2026-01-01T00:00:00Z"},{"id":"bot-b","name":"Beta","owner_user_id":"user-b","instance_id":"inst","created_at":"2026-01-01T00:00:00Z"}]}`); err != nil {
		t.Fatal(err)
	}
	mbotCreateUser(t, st, "user-b", tenant, "mbot-other@example.com")
	mailer := &mbotCaptureMail{}
	send := MbotEmailSendCodeHandler(identity, mailer)
	verify := MbotEmailVerifyHandler(identity)

	// An empty tenant resolves from the email itself. user-a lives in the
	// default tenant, so the code is keyed there and the ack names it.
	empty := mbotPost(send, `{"tenant_id":"","email":"mbot-login@example.com"}`, nil)
	if empty.Code != http.StatusOK {
		t.Fatalf("empty tenant status=%d body=%s", empty.Code, empty.Body.String())
	}
	if got := mbotJSONField(t, empty, "tenant_id"); got != store.DefaultTenantID {
		t.Fatalf("empty tenant resolved to %q body=%s", got, empty.Body.String())
	}
	deleteVerifyCode(store.DefaultTenantID, mbotVerifyCodePrefix+email)

	// An email that only exists in another workspace resolves there too.
	mbotCreateUser(t, st, "user-c", "tenant-c", "mbot-c@example.com")
	resolved := mbotPost(send, `{"tenant_id":"","email":"mbot-c@example.com"}`, nil)
	if resolved.Code != http.StatusOK {
		t.Fatalf("resolved send status=%d body=%s", resolved.Code, resolved.Body.String())
	}
	if got := mbotJSONField(t, resolved, "tenant_id"); got != "tenant-c" {
		t.Fatalf("cross-tenant email resolved to %q body=%s", got, resolved.Body.String())
	}
	deleteVerifyCode("tenant-c", mbotVerifyCodePrefix+"mbot-c@example.com")

	unknown := mbotPost(send, `{"tenant_id":"tenant_default","email":"missing@example.com"}`, nil)
	if unknown.Code != http.StatusNotFound || mbotErrorCode(t, unknown) != "ACCOUNT_NOT_FOUND" {
		t.Fatalf("unknown status=%d body=%s", unknown.Code, unknown.Body.String())
	}

	wrongTenant := mbotPost(send, `{"tenant_id":"tenant-b","email":"mbot-login@example.com"}`, nil)
	if wrongTenant.Code != http.StatusBadRequest || mbotErrorCode(t, wrongTenant) != "TENANT_MISMATCH" {
		t.Fatalf("wrong tenant status=%d body=%s", wrongTenant.Code, wrongTenant.Body.String())
	}

	first := mbotPost(send, `{"tenant_id":"tenant_default","email":"mbot-login@example.com"}`, nil)
	if first.Code != http.StatusOK {
		t.Fatalf("send status=%d body=%s", first.Code, first.Body.String())
	}
	resent := mbotPost(send, `{"tenant_id":"tenant_default","email":"mbot-login@example.com"}`, nil)
	if resent.Code != http.StatusTooManyRequests || mbotErrorCode(t, resent) != "RATE_LIMITED" {
		t.Fatalf("resend status=%d body=%s", resent.Code, resent.Body.String())
	}
	code := mbotCode(t, mailer.body)

	wrong := mbotPost(verify, `{"tenant_id":"tenant_default","email":"mbot-login@example.com","verify_code":"000000"}`, nil)
	if wrong.Code != http.StatusBadRequest || mbotErrorCode(t, wrong) != "INVALID_VERIFY_CODE" {
		t.Fatalf("wrong code status=%d body=%s", wrong.Code, wrong.Body.String())
	}
	for i := 0; i < 3; i++ {
		again := mbotPost(verify, `{"tenant_id":"tenant_default","email":"mbot-login@example.com","verify_code":"000000"}`, nil)
		if again.Code != http.StatusBadRequest {
			t.Fatalf("wrong code %d status=%d body=%s", i+2, again.Code, again.Body.String())
		}
	}
	locked := mbotPost(verify, `{"tenant_id":"tenant_default","email":"mbot-login@example.com","verify_code":"000000"}`, nil)
	if locked.Code != http.StatusTooManyRequests || mbotErrorCode(t, locked) != "VERIFY_LOCKED" {
		t.Fatalf("locked status=%d body=%s", locked.Code, locked.Body.String())
	}

	// A fresh code after the lock.
	deleteVerifyCode(tenant, mbotVerifyCodePrefix+email)
	mailer.body = ""
	// Cooldown still holds. Roll the stored send time back so a new code can be issued.
	verifyMu.Lock()
	if entry := verifyCodes[verifyCodeKey(tenant, mbotVerifyCodePrefix+email)]; entry != nil {
		entry.SentAt = time.Now().Add(-2 * verifyCooldown)
	}
	verifyMu.Unlock()
	fresh := mbotPost(send, `{"tenant_id":"tenant_default","email":"mbot-login@example.com"}`, nil)
	if fresh.Code != http.StatusOK {
		t.Fatalf("fresh send status=%d body=%s", fresh.Code, fresh.Body.String())
	}
	code = mbotCode(t, mailer.body)

	plain := mbotPost(verify, `{"tenant_id":"tenant_default","email":"mbot-login@example.com","verify_code":"`+code+`"}`, nil)
	if plain.Code != http.StatusOK {
		t.Fatalf("verify status=%d body=%s", plain.Code, plain.Body.String())
	}
	if strings.Contains(plain.Body.String(), code) {
		t.Fatal("verification code leaked into the session body")
	}
	cookie := mbotCookieFrom(t, plain)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.MaxAge != mbotSessionMaxAge {
		t.Fatalf("cookie flags httpOnly=%v sameSite=%v path=%s maxAge=%d", cookie.HttpOnly, cookie.SameSite, cookie.Path, cookie.MaxAge)
	}
	if cookie.Secure {
		t.Fatal("secure set without TLS or forwarded https")
	}
	if strings.Contains(plain.Body.String(), cookie.Value) {
		t.Fatal("session token was written into the JSON body")
	}

	secureReq := func(proto string, withTLS bool) bool {
		deleteVerifyCode(tenant, mbotVerifyCodePrefix+email)
		verifyMu.Lock()
		delete(verifyCodes, verifyCodeKey(tenant, mbotVerifyCodePrefix+email))
		verifyMu.Unlock()
		sent := mbotPost(send, `{"tenant_id":"tenant_default","email":"mbot-login@example.com"}`, nil)
		if sent.Code != http.StatusOK {
			// cooldown from the previous send
			verifyMu.Lock()
			if entry := verifyCodes[verifyCodeKey(tenant, mbotVerifyCodePrefix+email)]; entry != nil {
				entry.SentAt = time.Now().Add(-2 * verifyCooldown)
			}
			verifyMu.Unlock()
			sent = mbotPost(send, `{"tenant_id":"tenant_default","email":"mbot-login@example.com"}`, nil)
		}
		if sent.Code != http.StatusOK {
			t.Fatalf("secure send status=%d body=%s", sent.Code, sent.Body.String())
		}
		next := mbotCode(t, mailer.body)
		rec := mbotPost(verify, `{"tenant_id":"tenant_default","email":"mbot-login@example.com","verify_code":"`+next+`"}`, func(r *http.Request) {
			if proto != "" {
				r.Header.Set("X-Forwarded-Proto", proto)
			}
			if withTLS {
				r.TLS = &tls.ConnectionState{}
			}
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("secure verify proto=%q tls=%v status=%d body=%s", proto, withTLS, rec.Code, rec.Body.String())
		}
		return mbotCookieFrom(t, rec).Secure
	}
	if !secureReq("https", false) {
		t.Fatal("forwarded https did not set Secure")
	}
	if !secureReq(" https , http", false) {
		t.Fatal("first forwarded https token did not set Secure")
	}
	if secureReq("http, https", false) {
		t.Fatal("first forwarded http token set Secure")
	}
	if !secureReq("", true) {
		t.Fatal("TLS request left Secure unset")
	}

	list := ListBotsHandler(bots, identity)
	noAuth := httptest.NewRecorder()
	list.ServeHTTP(noAuth, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
	if noAuth.Code != http.StatusUnauthorized || mbotErrorCode(t, noAuth) != "MACHINE_UNAUTHORIZED" {
		t.Fatalf("no auth status=%d body=%s", noAuth.Code, noAuth.Body.String())
	}

	cookieOnly := httptest.NewRecorder()
	cookieReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	cookieReq.AddCookie(cookie)
	cookieReq.Header.Set("X-Machine-ID", "should-not-stick")
	list.ServeHTTP(cookieOnly, cookieReq)
	if cookieOnly.Code != http.StatusOK || !strings.Contains(cookieOnly.Body.String(), "bot-a") || strings.Contains(cookieOnly.Body.String(), "bot-b") {
		t.Fatalf("cookie list status=%d body=%s", cookieOnly.Code, cookieOnly.Body.String())
	}
	principal, ok := botViewerPrincipal(httptest.NewRecorder(), cookieReq, identity)
	if !ok || principal.MachineID != "" || principal.UserID != "user-a" {
		t.Fatalf("cookie principal ok=%v principal=%+v", ok, principal)
	}

	otherRaw, err := identity.IssueViewerTokenForUser(context.Background(), "user-b")
	if err != nil {
		t.Fatal(err)
	}
	bearerReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+otherRaw)
	bearerReq.AddCookie(cookie)
	bearerReq.Header.Set("X-Machine-ID", "machine-b")
	bearerRec := httptest.NewRecorder()
	list.ServeHTTP(bearerRec, bearerReq)
	if bearerRec.Code != http.StatusOK || !strings.Contains(bearerRec.Body.String(), "bot-b") || strings.Contains(bearerRec.Body.String(), "bot-a") {
		t.Fatalf("bearer ignored cookie? status=%d body=%s", bearerRec.Code, bearerRec.Body.String())
	}
	bearerPrincipal, ok := botViewerPrincipal(httptest.NewRecorder(), bearerReq, identity)
	if !ok || bearerPrincipal.UserID != "user-b" || bearerPrincipal.MachineID != "machine-b" {
		t.Fatalf("bearer principal ok=%v principal=%+v", ok, bearerPrincipal)
	}

	logout := MbotLogoutHandler(identity)
	logoutRec := httptest.NewRecorder()
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/mbot/auth/logout", nil)
	logoutReq.AddCookie(cookie)
	logoutReq.AddCookie(&http.Cookie{Name: "other_session", Value: "keep"})
	logout.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout status=%d", logoutRec.Code)
	}
	cleared := logoutRec.Header().Values("Set-Cookie")
	if len(cleared) != 1 || !strings.Contains(cleared[0], "mbot_session=") || strings.Contains(cleared[0], "other_session") {
		t.Fatalf("logout cookies=%v", cleared)
	}
	after := httptest.NewRecorder()
	afterReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	for _, c := range logoutRec.Result().Cookies() {
		if c.Name == mbotSessionCookie {
			afterReq.AddCookie(c)
		}
	}
	list.ServeHTTP(after, afterReq)
	if after.Code != http.StatusUnauthorized {
		t.Fatalf("after logout status=%d body=%s", after.Code, after.Body.String())
	}
	// Replaying the original cookie value after logout must also be rejected
	// because the server-side viewer token row was revoked.
	replay := httptest.NewRecorder()
	replayReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	replayReq.AddCookie(cookie)
	list.ServeHTTP(replay, replayReq)
	if replay.Code != http.StatusUnauthorized {
		t.Fatalf("replayed cookie after logout status=%d body=%s", replay.Code, replay.Body.String())
	}

	session := MbotSessionHandler(identity)
	sessionRec := httptest.NewRecorder()
	session.ServeHTTP(sessionRec, httptest.NewRequest(http.MethodGet, "/api/mbot/session", nil))
	if sessionRec.Code != http.StatusUnauthorized {
		t.Fatalf("session status=%d body=%s", sessionRec.Code, sessionRec.Body.String())
	}
	t.Logf("empty tenant %d resolved to %s; cross-tenant email %d resolved to %s; unknown %d %s; resend %d %s; wrong code %d %s; fifth wrong %d %s; cookie HttpOnly=%v SameSiteLax=%v Path=%s Secure=%v; X-Forwarded-Proto https with r.TLS nil sets Secure; neither TLS nor that proto leaves Secure unset; logout cookies=%s; cookie-only GET /api/v1/bots %d; no Authorization %d %s; bearer user=%s machine=%s ignores cookie",
		empty.Code, mbotJSONField(t, empty, "tenant_id"), resolved.Code, mbotJSONField(t, resolved, "tenant_id"), unknown.Code, mbotErrorCode(t, unknown), resent.Code, mbotErrorCode(t, resent),
		wrong.Code, mbotErrorCode(t, wrong), locked.Code, mbotErrorCode(t, locked),
		cookie.HttpOnly, cookie.SameSite == http.SameSiteLaxMode, cookie.Path, cookie.Secure,
		strings.Join(cleared, " | "), cookieOnly.Code, noAuth.Code, mbotErrorCode(t, noAuth),
		bearerPrincipal.UserID, bearerPrincipal.MachineID)
}

func TestMbotLoginShowsRoutedAndAmbiguousSeparately(t *testing.T) {
	identity, st, _ := newMbotAuthFixture(t)
	mbotCreateUser(t, st, "user-routed", store.DefaultTenantID, "routed@example.com")
	identity.SetUserRouteSyncer(mbotRouteStub{allow: false, hub: "hub-other"})
	mailer := &mbotCaptureMail{}
	send := MbotEmailSendCodeHandler(identity, mailer)
	routed := mbotPost(send, `{"tenant_id":"`+store.DefaultTenantID+`","email":"routed@example.com"}`, nil)
	if routed.Code != http.StatusConflict || mbotErrorCode(t, routed) != "EMAIL_ROUTED_TO_ANOTHER_HUB" {
		t.Fatalf("routed status=%d body=%s", routed.Code, routed.Body.String())
	}
	// The same rejection holds when the workspace resolves itself: resolution
	// lands on the account's own tenant, and the route check still refuses.
	emptyRouted := mbotPost(send, `{"tenant_id":"","email":"routed@example.com"}`, nil)
	if emptyRouted.Code != http.StatusConflict || mbotErrorCode(t, emptyRouted) != "EMAIL_ROUTED_TO_ANOTHER_HUB" {
		t.Fatalf("empty-tenant routed status=%d body=%s", emptyRouted.Code, emptyRouted.Body.String())
	}
	if mailer.calls != 0 {
		t.Fatal("routed account was sent a code")
	}
	t.Logf("EMAIL_ROUTED_TO_ANOTHER_HUB typed=%d empty=%d shown not followed mail_calls=%d", routed.Code, emptyRouted.Code, mailer.calls)
}

func TestMbotAmbiguousEmailIsShownAndNotFollowed(t *testing.T) {
	identity, st, _ := newMbotAuthFixture(t)
	mbotCreateUser(t, st, "user-one", "tenant-one", "shared@example.com")
	mbotCreateUser(t, st, "user-two", "tenant-two", "shared@example.com")
	mailer := &mbotCaptureMail{}
	rec := mbotPost(MbotEmailSendCodeHandler(identity, mailer), `{"tenant_id":"tenant-three","email":"shared@example.com"}`, nil)
	if rec.Code != http.StatusBadRequest || mbotErrorCode(t, rec) != "TENANT_AMBIGUOUS" {
		t.Fatalf("ambiguous status=%d body=%s", rec.Code, rec.Body.String())
	}
	if mailer.calls != 0 {
		t.Fatal("ambiguous email was sent a code")
	}
	// Empty tenant + shared email: resolution refuses loudly BEFORE any
	// verify-code state is touched, so the default-tenant key stays free.
	emptyAmbiguous := mbotPost(MbotEmailSendCodeHandler(identity, mailer), `{"tenant_id":"","email":"shared@example.com"}`, nil)
	if emptyAmbiguous.Code != http.StatusBadRequest || mbotErrorCode(t, emptyAmbiguous) != "TENANT_AMBIGUOUS" {
		t.Fatalf("empty-tenant ambiguous status=%d body=%s", emptyAmbiguous.Code, emptyAmbiguous.Body.String())
	}
	if mailer.calls != 0 {
		t.Fatal("ambiguous empty-tenant email was sent a code")
	}
	if !storeVerifyCode(store.DefaultTenantID, mbotVerifyCodePrefix+"shared@example.com", "000000") {
		t.Fatal("ambiguous resolution consumed the default-tenant cooldown")
	}
	deleteVerifyCode(store.DefaultTenantID, mbotVerifyCodePrefix+"shared@example.com")
	typed := mbotPost(MbotEmailSendCodeHandler(identity, mailer), `{"tenant_id":"tenant-one","email":"shared@example.com"}`, nil)
	if typed.Code != http.StatusOK {
		t.Fatalf("typed workspace status=%d body=%s", typed.Code, typed.Body.String())
	}
	t.Logf("TENANT_AMBIGUOUS typed=%d empty=%d shown not followed; typed tenant status=%d", rec.Code, emptyAmbiguous.Code, typed.Code)
}

// The verify stage re-resolves an empty tenant the same way send-code did, so
// the code stored under the resolved workspace is found and the session is
// issued for that workspace's user.
// A phone resolves to the workspace that owns it — through the legacy
// "phone:" account address or a phone identity — so the login never asks the
// person which workspace they belong to.
func TestMbotResolveTenantByPhone(t *testing.T) {
	identity, st, _ := newMbotAuthFixture(t)
	mbotCreateUser(t, st, "user-phone", "tenant-phone", "phone:13800001234")
	mbotCreateUser(t, st, "user-plain", "tenant-default", "plain@example.com")

	tenantID, found, ambiguous, err := identity.ResolveTenantByPhone(context.Background(), "13800001234")
	if err != nil || !found || ambiguous || tenantID != "tenant-phone" {
		t.Fatalf("phone resolve tenant=%q found=%v ambiguous=%v err=%v", tenantID, found, ambiguous, err)
	}
	tenantID, found, ambiguous, err = identity.ResolveTenantByPhone(context.Background(), " 13800001234 ")
	if err != nil || !found || ambiguous || tenantID != "tenant-phone" {
		t.Fatalf("padded phone resolve tenant=%q found=%v ambiguous=%v err=%v", tenantID, found, ambiguous, err)
	}
	_, found, ambiguous, err = identity.ResolveTenantByPhone(context.Background(), "13900000000")
	if err != nil || found || ambiguous {
		t.Fatalf("unknown phone found=%v ambiguous=%v err=%v", found, ambiguous, err)
	}
	if _, _, _, err := identity.ResolveTenantByPhone(context.Background(), ""); err == nil {
		t.Fatal("empty phone was accepted")
	}
	// An email contact is not a phone: the scan refuses it outright and
	// never answers it.
	var phoneTenant string
	phoneTenant, found, _, err = identity.ResolveTenantByPhone(context.Background(), "plain@example.com")
	if found || phoneTenant != "" {
		t.Fatalf("email leaked into the phone scan tenant=%q found=%v", phoneTenant, found)
	}
	if err == nil {
		t.Fatal("an email was accepted as a phone")
	}
	t.Logf("phone->tenant-phone resolved; unknown phone unfound; empty refused")
}

func TestMbotEmptyTenantVerifyPairsWithResolvedSend(t *testing.T) {
	identity, st, bots := newMbotAuthFixture(t)
	const email = "pair@example.com"
	mbotCreateUser(t, st, "user-pair", "tenant-pair", email)
	// Bot settings are keyed per workspace: non-default tenants read
	// "tenant:<id>:bot_management".
	if err := st.System.Set(context.Background(), "tenant:tenant-pair:"+botmgmt.SettingsKey, `{"bots":[{"id":"bot-p","name":"Pair","owner_user_id":"user-pair","instance_id":"inst","created_at":"2026-01-01T00:00:00Z"}]}`); err != nil {
		t.Fatal(err)
	}
	mailer := &mbotCaptureMail{}
	send := MbotEmailSendCodeHandler(identity, mailer)
	verify := MbotEmailVerifyHandler(identity)
	sent := mbotPost(send, `{"tenant_id":"","email":"pair@example.com"}`, nil)
	if sent.Code != http.StatusOK || mbotJSONField(t, sent, "tenant_id") != "tenant-pair" {
		t.Fatalf("send status=%d body=%s", sent.Code, sent.Body.String())
	}
	code := mbotCode(t, mailer.body)
	verified := mbotPost(verify, `{"tenant_id":"","email":"pair@example.com","verify_code":"`+code+`"}`, nil)
	if verified.Code != http.StatusOK {
		t.Fatalf("verify status=%d body=%s", verified.Code, verified.Body.String())
	}
	cookie := mbotCookieFrom(t, verified)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	ListBotsHandler(bots, identity).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "bot-p") {
		t.Fatalf("resolved session list status=%d body=%s", rec.Code, rec.Body.String())
	}
	principal, ok := botViewerPrincipal(httptest.NewRecorder(), req, identity)
	if !ok || principal.UserID != "user-pair" {
		t.Fatalf("resolved principal ok=%v principal=%+v", ok, principal)
	}
	t.Logf("empty-tenant send/verify pair on tenant-pair; cookie principal=%s bots=%d", principal.UserID, rec.Code)
}

func TestMbotMiniprogramStillReturnsJSONToken(t *testing.T) {
	identity, st, _ := newMbotAuthFixture(t)
	const email = "mini-mbot@example.com"
	mbotCreateUser(t, st, "user-mini", store.DefaultTenantID, email)
	storeVerifyCode(store.DefaultTenantID, miniprogramVerifyCodeKeyPrefix+email, "654321")
	rec := mbotPost(MiniprogramEmailVerifyHandler(identity, st.System), `{"email":"mini-mbot@example.com","verify_code":"654321"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("miniprogram status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"access_token"`) {
		t.Fatalf("miniprogram body=%s", rec.Body.String())
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == mbotSessionCookie {
			t.Fatal("miniprogram set mbot_session")
		}
	}
	t.Logf("miniprogram JSON access_token status=%d mbot_session unset", rec.Code)
}

func TestMbotAdminLoginStillSucceeds(t *testing.T) {
	_, st, _ := newMbotAuthFixture(t)
	admins := auth.NewAdminService(st.Admins, st.System, st.AdminAudit)
	if err := admins.SetupInitialAdmin(context.Background(), "root", "root-password-1", "root@example.com"); err != nil {
		t.Fatal(err)
	}
	rec := mbotPost(AdminLoginHandler(admins), `{"username":"root","password":"root-password-1"}`, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access_token"`) {
		t.Fatalf("admin status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == mbotSessionCookie {
			t.Fatal("admin login set mbot_session")
		}
	}
	t.Logf("admin login status=%d access_token present mbot_session unset", rec.Code)
}

// The mbot login code must outlive a slow SMTP hop: the ack names a ten-minute
// window, the stored entry carries it, and the bind page's shared five-minute
// default is untouched.
func TestMbotLoginCodeLivesTenMinutes(t *testing.T) {
	identity, st, _ := newMbotAuthFixture(t)
	const email = "slow-mail@example.com"
	mbotCreateUser(t, st, "user-slow", store.DefaultTenantID, email)
	mailer := &mbotCaptureMail{}
	rec := mbotPost(MbotEmailSendCodeHandler(identity, mailer), `{"email":"`+email+`"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ack map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil {
		t.Fatalf("ack body=%s", rec.Body.String())
	}
	if expires, _ := ack["expires_min"].(float64); int(expires) != 10 {
		t.Fatalf("ack expires_min=%v want 10", ack["expires_min"])
	}
	code := mbotCode(t, mailer.body)
	entry := snapshotVerifyCode(store.DefaultTenantID, mbotVerifyCodePrefix+email)
	if entry == nil {
		t.Fatal("login code not stored")
	}
	remaining := time.Until(entry.ExpiresAt)
	if remaining < 9*time.Minute || remaining > 10*time.Minute+time.Second {
		t.Fatalf("login code lives %s, want ~10m", remaining)
	}
	if got := mbotCode(t, mailer.body); got != code {
		t.Fatalf("mail body code mismatch %s vs %s", got, code)
	}
	if !strings.Contains(mailer.body, "10 分钟内有效") {
		t.Fatalf("mail body does not name the window: %q", mailer.body)
	}
	deleteVerifyCode(store.DefaultTenantID, mbotVerifyCodePrefix+email)
	// The shared default keeps its five-minute window for the bind page.
	const other = "bind-default@example.com"
	if !storeVerifyCode(store.DefaultTenantID, other, "123456") {
		t.Fatal("bind default store refused")
	}
	bindEntry := snapshotVerifyCode(store.DefaultTenantID, other)
	if bindEntry == nil {
		t.Fatal("bind default code not stored")
	}
	bindRemaining := time.Until(bindEntry.ExpiresAt)
	if bindRemaining < 4*time.Minute || bindRemaining > 5*time.Minute+time.Second {
		t.Fatalf("bind default lives %s, want ~5m", bindRemaining)
	}
	deleteVerifyCode(store.DefaultTenantID, other)
	t.Logf("login code ~10m (actual %s), bind default ~5m (actual %s), ack expires_min=10", remaining, bindRemaining)
}
