package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/cloudagent"
	_ "modernc.org/sqlite"
)

func TestCloudAgentProfileEndpointServesSyncedOwnerProfile(t *testing.T) {
	db, err := sql.Open("sqlite", "file:cloud_agent_profile_test?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	const (
		tenant = "tenant-prof"
		userID = "user-prof"
		email  = "alice@example.com"
		agent  = "cag_abcdef0123456789abcdef0123456789"
		secret = "srv-secret-42"
	)
	settings := streamSettings{
		cloudagent.SrvSettingsKey(tenant): `{"base_url":"http://127.0.0.1:9","admin_secret":"` + secret + `"}`,
	}
	svc := cloudagent.New(db, settings)
	if svc == nil {
		t.Fatal("cloud agent service did not open")
	}
	if _, err := db.Exec(`INSERT INTO cloud_agents (
		id, tenant_id, owner_user_id, name, kind, llm_mode, llm_label, llm_model, status, cloud_workspace_id, created_at, updated_at, deleted_at
	) VALUES (?, ?, ?, '会话', 'session', 'official', '', '', 'idle', '', 't', 't', '')`, agent, tenant, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id TEXT, tenant_id TEXT, email TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, tenant_id, email) VALUES (?, ?, ?)`, userID, tenant, email); err != nil {
		t.Fatal(err)
	}

	baseDir := t.TempDir()
	handler := cloudAgentProfile(db, svc, baseDir)

	// 1. Missing profile -> 404
	req := httptest.NewRequest(http.MethodGet, "/api/internal/cloud-agents/profile?scope=desktop-user", nil)
	req.RemoteAddr = "127.0.0.1:51234"
	req.Header.Set("X-MaClaw-Cloud-Agent", agent)
	req.Header.Set("X-MaClaw-Admin-Secret", secret)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing profile status = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	// 2. Bad secret -> 401
	badReq := httptest.NewRequest(http.MethodGet, "/api/internal/cloud-agents/profile", nil)
	badReq.RemoteAddr = "127.0.0.1:51234"
	badReq.Header.Set("X-MaClaw-Cloud-Agent", agent)
	badReq.Header.Set("X-MaClaw-Admin-Secret", "wrong")
	badRec := httptest.NewRecorder()
	handler(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad secret status = %d, want 401", badRec.Code)
	}

	// 3. Seed synced profile document for owner -> 200 with payload
	principal := &auth.ViewerPrincipal{TenantID: tenant, UserID: userID, Email: email}
	raw := []byte(`{"scope":"desktop-user","dimensions":{"communication_style":{"value":"先给结论","confidence":0.9,"user_confirmed":true}}}`)
	meta := &profileSyncMeta{
		OwnerUserID:    userID,
		OwnerUserEmail: email,
		TenantID:       tenant,
		Scope:          "desktop-user",
		Revision:       profileSyncRevisionOf(raw),
		DimensionCount: 1,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	if err := saveProfileSyncDocument(baseDir, principal, "desktop-user", raw, meta); err != nil {
		t.Fatalf("saveProfileSyncDocument: %v", err)
	}

	okReq := httptest.NewRequest(http.MethodGet, "/api/internal/cloud-agents/profile?scope=desktop-user", nil)
	okReq.RemoteAddr = "127.0.0.1:51234"
	okReq.Header.Set("X-MaClaw-Cloud-Agent", agent)
	okReq.Header.Set("X-MaClaw-Admin-Secret", secret)
	okRec := httptest.NewRecorder()
	handler(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("existing profile status = %d, want 200: %s", okRec.Code, okRec.Body.String())
	}
	if !bytes.Equal(bytes.TrimSpace(okRec.Body.Bytes()), raw) {
		t.Fatalf("unexpected profile body: %s", okRec.Body.String())
	}
	if okRec.Header().Get("X-Profile-Revision") == "" {
		t.Fatal("expected X-Profile-Revision header")
	}
}

func TestResolveProfileBudgetDayWindow(t *testing.T) {
	utcToday := time.Now().UTC()
	todayStr := utcToday.Format("2006-01-02")
	tomorrowStr := utcToday.Add(24 * time.Hour).Format("2006-01-02")
	yesterdayStr := utcToday.Add(-24 * time.Hour).Format("2006-01-02")
	farPast := utcToday.Add(-72 * time.Hour).Format("2006-01-02")

	if got := resolveProfileBudgetDay(""); got != todayStr {
		t.Fatalf("empty day = %q, want %q", got, todayStr)
	}
	if got := resolveProfileBudgetDay(tomorrowStr); got != tomorrowStr {
		t.Fatalf("+1d day = %q, want %q", got, tomorrowStr)
	}
	if got := resolveProfileBudgetDay(yesterdayStr); got != yesterdayStr {
		t.Fatalf("-1d day = %q, want %q", got, yesterdayStr)
	}
	if got := resolveProfileBudgetDay(farPast); got != todayStr {
		t.Fatalf("out-of-window day = %q, want fallback %q", got, todayStr)
	}

	// Verify claimProfileModelCallsForDay persists under the resolved day.
	baseDir := t.TempDir()
	principal := &auth.ViewerPrincipal{TenantID: "t1", UserID: "u1", Email: "u1@example.com"}
	view, err := claimProfileModelCallsForDay(baseDir, principal, 2, tomorrowStr)
	if err != nil {
		t.Fatalf("claimProfileModelCallsForDay: %v", err)
	}
	if view.Day != tomorrowStr || view.Used != 2 || view.Granted != 2 {
		b, _ := json.Marshal(view)
		t.Fatalf("unexpected budget view: %s", b)
	}
	if used := profileModelCallsUsedForDay(baseDir, principal, tomorrowStr); used != 2 {
		t.Fatalf("profileModelCallsUsedForDay = %d, want 2", used)
	}
	viewForTomorrow := profileSyncViewFromMetaForDay(nil, false, principal, "desktop-user", baseDir, tomorrowStr)
	if viewForTomorrow.ModelCallsToday != 2 {
		t.Fatalf("profileSyncViewFromMetaForDay(tomorrow) ModelCallsToday = %d, want 2", viewForTomorrow.ModelCallsToday)
	}
}
