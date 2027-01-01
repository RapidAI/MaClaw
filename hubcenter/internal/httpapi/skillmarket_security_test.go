package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	_ "modernc.org/sqlite"
)

type skillMarketSecurityEnv struct {
	handler http.Handler
	store   *skillmarket.Store
	users   *skillmarket.UserService
	auth    *skillmarket.AuthService
	skills  *skill.SkillStore
}

type stubHubSecrets struct {
	hubID  string
	secret string
}

func (s stubHubSecrets) VerifyHubSecret(_ context.Context, hubID, rawSecret string) error {
	if hubID == s.hubID && rawSecret == s.secret {
		return nil
	}
	return sql.ErrNoRows
}

func newSkillMarketSecurityEnv(t *testing.T) *skillMarketSecurityEnv {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := skillmarket.NewStore(db, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS sm_skill_index (
		skill_id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		tags TEXT NOT NULL DEFAULT '',
		avg_rating REAL NOT NULL DEFAULT 0,
		downloads INTEGER NOT NULL DEFAULT 0,
		price INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	users := skillmarket.NewUserService(store, nil)
	auth := skillmarket.NewAuthService(store, nil, "")
	skills := skill.NewSkillStore(t.TempDir())
	handlers := NewSkillMarketHandlers(SkillMarketConfig{
		Store:      store,
		SkillStore: skills,
		UserSvc:    users,
		CreditsSvc: skillmarket.NewCreditsService(store),
		AuthSvc:    auth,
		DataDir:    t.TempDir(),
		HubSecrets: stubHubSecrets{hubID: "hub-1", secret: "hub-secret"},
	})
	svc := newHubCenterHTTPTestServices(t)
	svc.handler = NewRouter(svc.admins, svc.hubs, svc.entry, nil, nil, svc.store.FailureLogs, nil, nil, handlers, svc.store.System, svc.store.News, nil)
	return &skillMarketSecurityEnv{handler: svc.handler, store: store, users: users, auth: auth, skills: skills}
}

func (e *skillMarketSecurityEnv) session(t *testing.T, email string, verified bool, credits int64, vouchers int) (*skillmarket.SkillMarketUser, string) {
	t.Helper()
	ctx := context.Background()
	user, err := e.users.EnsureAccount(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	if verified {
		if err := e.store.UpdateUserStatus(ctx, user.ID, "verified", "email"); err != nil {
			t.Fatal(err)
		}
	}
	if credits > 0 {
		if _, err := e.store.DB().Exec(`UPDATE sm_users SET credits = ? WHERE id = ?`, credits, user.ID); err != nil {
			t.Fatal(err)
		}
	}
	if vouchers > 0 {
		if err := e.store.UpdateUserVoucher(ctx, user.ID, vouchers); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.DB().Exec(`UPDATE sm_users SET voucher_expires_at = ? WHERE id = ?`, time.Now().Add(24*time.Hour).Format(time.RFC3339), user.ID); err != nil {
			t.Fatal(err)
		}
	}
	user, err = e.store.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.auth.CreateSessionForUser(ctx, user.ID, user.Email)
	if err != nil {
		t.Fatal(err)
	}
	return user, sess.Token
}

func (e *skillMarketSecurityEnv) publish(t *testing.T, id string, price int64) {
	t.Helper()
	if err := e.skills.Publish(skill.HubSkillFull{
		HubSkillMeta: skill.HubSkillMeta{ID: id, Name: id, Visible: true, Author: "seller@example.test", UploaderEmail: "seller@example.test"},
		AgentSkillMD: "# " + id,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.DB().Exec(`INSERT OR REPLACE INTO sm_skill_index (skill_id, name, price) VALUES (?, ?, ?)`, id, id, price); err != nil {
		t.Fatal(err)
	}
}

func TestSkillMarketDownloadRejectsAnonymousAndForeignEmail(t *testing.T) {
	env := newSkillMarketSecurityEnv(t)
	env.publish(t, "paid-skill", 50)
	_, token := env.session(t, "buyer@example.test", true, 0, 0)

	anon := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/skillmarket/paid-skill/download?email=fresh@example.test&format=agent_skill", nil, "")
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous download status=%d body=%s", anon.Code, anon.Body.String())
	}
	if _, err := env.store.GetUserByEmail(context.Background(), "fresh@example.test"); err == nil {
		t.Fatal("anonymous download created an account")
	}
	head := doJSONRequest(t, env.handler, http.MethodHead, "/api/v1/skillmarket/paid-skill/download?email=fresh@example.test", nil, "")
	if head.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous HEAD status=%d body=%s", head.Code, head.Body.String())
	}
	cap := doJSONRequest(t, env.handler, http.MethodGet, "/api/capability-market/capabilities/paid-skill/download?email=fresh@example.test&format=agent_skill", nil, "")
	if cap.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous capability download status=%d body=%s", cap.Code, cap.Body.String())
	}
	foreign := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/skillmarket/paid-skill/download?email=other@example.test&format=agent_skill", nil, token)
	if foreign.Code != http.StatusForbidden {
		t.Fatalf("foreign email status=%d body=%s", foreign.Code, foreign.Body.String())
	}
}

func TestSkillMarketAccountEndpointsRequireOwnerSession(t *testing.T) {
	env := newSkillMarketSecurityEnv(t)
	_, token := env.session(t, "owner@example.test", true, 12, 0)
	env.session(t, "other@example.test", true, 99, 0)

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/account/ensure", map[string]any{"email": "owner@example.test"}},
		{http.MethodGet, "/api/v1/account/owner@example.test", nil},
		{http.MethodGet, "/api/v1/account/owner@example.test/tier", nil},
	} {
		rec := doJSONRequest(t, env.handler, tc.method, tc.path, tc.body, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s anonymous status=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if _, err := env.store.GetUserByEmail(context.Background(), "minted@example.test"); err == nil {
		t.Fatal("anonymous ensure created an account")
	}
	anonEnsure := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/account/ensure", map[string]any{"email": "minted@example.test"}, "")
	if anonEnsure.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous ensure mint status=%d body=%s", anonEnsure.Code, anonEnsure.Body.String())
	}
	if _, err := env.store.GetUserByEmail(context.Background(), "minted@example.test"); err == nil {
		t.Fatal("anonymous ensure minted an unverified account")
	}

	cross := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/account/other@example.test", nil, token)
	if cross.Code != http.StatusForbidden {
		t.Fatalf("cross-user account status=%d body=%s", cross.Code, cross.Body.String())
	}
	crossEnsure := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/account/ensure", map[string]any{"email": "other@example.test"}, token)
	if crossEnsure.Code != http.StatusForbidden {
		t.Fatalf("cross-user ensure status=%d body=%s", crossEnsure.Code, crossEnsure.Body.String())
	}

	ok := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/account/owner@example.test", nil, token)
	if ok.Code != http.StatusOK {
		t.Fatalf("owner account status=%d body=%s", ok.Code, ok.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(ok.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["email"] != "owner@example.test" {
		t.Fatalf("owner payload=%v", payload)
	}
	if _, minted := payload["voucher_count"]; !minted {
		t.Fatalf("owner response missing voucher_count: %v", payload)
	}
}

func TestSkillMarketVoucherBypassRejectedForUnverifiedAndAnonymous(t *testing.T) {
	env := newSkillMarketSecurityEnv(t)
	env.publish(t, "voucher-skill", 40)
	user, token := env.session(t, "unverified@example.test", false, 0, 3)

	rec := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/skillmarket/voucher-skill/download?email=unverified@example.test&format=agent_skill", nil, token)
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("unverified voucher download status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, err := env.store.GetUserByID(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.VoucherCount != 3 {
		t.Fatalf("voucher spent by unverified account: %d", got.VoucherCount)
	}
}

func TestSkillMarketVerifiedBuyerCanPayOrRedeemVoucher(t *testing.T) {
	env := newSkillMarketSecurityEnv(t)
	env.publish(t, "free-skill", 0)
	env.publish(t, "credit-skill", 25)
	env.publish(t, "voucher-skill", 25)
	_, freeToken := env.session(t, "free@example.test", true, 0, 0)
	creditUser, creditToken := env.session(t, "credit@example.test", true, 25, 0)
	voucherUser, voucherToken := env.session(t, "voucher@example.test", true, 0, 2)

	free := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/skillmarket/free-skill/download?format=agent_skill", nil, freeToken)
	if free.Code != http.StatusOK {
		t.Fatalf("free download status=%d body=%s", free.Code, free.Body.String())
	}
	paid := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/skillmarket/credit-skill/download?email=credit@example.test&format=agent_skill", nil, creditToken)
	if paid.Code != http.StatusOK {
		t.Fatalf("credit download status=%d body=%s", paid.Code, paid.Body.String())
	}
	after, err := env.store.GetUserByID(context.Background(), creditUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Credits != 0 {
		t.Fatalf("credits after purchase=%d, want 0", after.Credits)
	}
	voucher := doJSONRequest(t, env.handler, http.MethodGet, "/api/v1/skillmarket/voucher-skill/download?format=agent_skill", nil, voucherToken)
	if voucher.Code != http.StatusOK {
		t.Fatalf("voucher download status=%d body=%s", voucher.Code, voucher.Body.String())
	}
	left, err := env.store.GetUserByID(context.Background(), voucherUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if left.VoucherCount != 1 {
		t.Fatalf("voucher_count=%d, want 1", left.VoucherCount)
	}
}

func TestSkillMarketHubSecretCanPurchaseWithoutVoucher(t *testing.T) {
	env := newSkillMarketSecurityEnv(t)
	env.publish(t, "hub-skill", 15)
	user, err := env.users.EnsureAccount(context.Background(), "hub-admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.DB().Exec(`UPDATE sm_users SET credits = 15 WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/capability-market/capabilities/hub-skill/download?email=hub-admin@example.test&format=agent_skill", nil)
	req.Header.Set("X-Hub-ID", "hub-1")
	req.Header.Set("Authorization", "Bearer hub-secret")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("hub purchase status=%d body=%s", rec.Code, rec.Body.String())
	}

	bad := httptest.NewRequest(http.MethodGet, "/api/capability-market/capabilities/hub-skill/download?email=hub-admin@example.test&format=agent_skill", nil)
	bad.Header.Set("X-Hub-ID", "hub-1")
	bad.Header.Set("Authorization", "Bearer wrong")
	badRec := httptest.NewRecorder()
	env.handler.ServeHTTP(badRec, bad)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad hub secret status=%d body=%s", badRec.Code, badRec.Body.String())
	}
}

func TestSkillMarketSiblingMutationsRequireOwnerSession(t *testing.T) {
	env := newSkillMarketSecurityEnv(t)
	env.publish(t, "owned-skill", 0)
	if err := env.skills.PublishSuite(skill.SkillSuiteFull{
		SkillSuiteMeta: skill.SkillSuiteMeta{ID: "suite-1", Name: "Suite", Visible: true, Price: 10, Members: []skill.SkillSuiteMember{{SkillID: "owned-skill", Name: "owned"}}},
	}); err != nil {
		t.Fatal(err)
	}
	_, ownerToken := env.session(t, "seller@example.test", true, 0, 0)
	_, otherToken := env.session(t, "other@example.test", true, 100, 0)

	rateAnon := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/rate", map[string]any{"email": "seller@example.test", "score": 1}, "")
	if rateAnon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous rate status=%d body=%s", rateAnon.Code, rateAnon.Body.String())
	}
	rateCross := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/rate", map[string]any{"email": "seller@example.test", "score": 1}, otherToken)
	if rateCross.Code != http.StatusForbidden {
		t.Fatalf("cross-user rate status=%d body=%s", rateCross.Code, rateCross.Body.String())
	}

	withdrawAnon := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/withdraw", map[string]any{"email": "seller@example.test"}, "")
	if withdrawAnon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous withdraw status=%d body=%s", withdrawAnon.Code, withdrawAnon.Body.String())
	}
	withdrawCross := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/withdraw", map[string]any{"email": "seller@example.test"}, otherToken)
	if withdrawCross.Code != http.StatusForbidden {
		t.Fatalf("cross-user withdraw status=%d body=%s", withdrawCross.Code, withdrawCross.Body.String())
	}
	withdrawOwner := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/withdraw", map[string]any{"email": "other@example.test"}, ownerToken)
	if withdrawOwner.Code != http.StatusForbidden {
		t.Fatalf("owner withdraw with foreign email status=%d body=%s", withdrawOwner.Code, withdrawOwner.Body.String())
	}

	keysAnon := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/apikeys/upload", map[string]any{"env_name": "KEY", "keys": []string{"abc"}}, "")
	if keysAnon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous apikey upload status=%d body=%s", keysAnon.Code, keysAnon.Body.String())
	}
	keysCross := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/owned-skill/apikeys/upload", map[string]any{"env_name": "KEY", "keys": []string{"abc"}}, otherToken)
	if keysCross.Code != http.StatusForbidden {
		t.Fatalf("cross-user apikey upload status=%d body=%s", keysCross.Code, keysCross.Body.String())
	}

	suiteAnon := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/suites/suite-1/purchase?email=other@example.test", nil, "")
	if suiteAnon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous suite purchase status=%d body=%s", suiteAnon.Code, suiteAnon.Body.String())
	}
	suiteCross := doJSONRequest(t, env.handler, http.MethodPost, "/api/v1/skillmarket/suites/suite-1/purchase?email=seller@example.test", nil, otherToken)
	if suiteCross.Code != http.StatusForbidden {
		t.Fatalf("cross-user suite purchase status=%d body=%s", suiteCross.Code, suiteCross.Body.String())
	}
}
