package httpapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/cloudagent"
	_ "modernc.org/sqlite"
)

// relayTestService opens a cloud-agent service with one instance and the
// tenant's global switch on.
func relayTestService(t *testing.T) (*cloudagent.Service, string, string, string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	const (
		tenant = "tenant-a"
		userID = "user-a"
		agent  = "cag_relaytest000000000000000000"
		secret = "sec-relay"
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
	if _, err := db.Exec(`INSERT INTO cloud_agent_limits (tenant_id, scope, target_id, max_instances, max_concurrent_turns, enabled, srv_id, updated_at)
		VALUES (?, 'global', '', 3, 1, 1, NULL, 't')`, tenant); err != nil {
		t.Fatal(err)
	}
	return svc, tenant, userID, secret
}

func relayCall(t *testing.T, svc *cloudagent.Service, id, secret, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/cloud-agents/"+id+"/relay", strings.NewReader(body))
	// The handler reads the instance id from the route, not the body.
	req.SetPathValue("id", id)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("X-MaClaw-Admin-Secret", secret)
	}
	rec := httptest.NewRecorder()
	CloudAgentRelayHandler(svc).ServeHTTP(rec, req)
	return rec
}

// The cloud agent entry is the srv's own path: it carries the srv admin
// secret, not a user token. A missing or wrong secret must not reach the
// person's computer.
func TestCloudAgentRelayRequiresTheSrvSecret(t *testing.T) {
	svc, _, _, secret := relayTestService(t)
	const agent = "cag_relaytest000000000000000000"

	if rec := relayCall(t, svc, agent, "", `{"op":"status"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing secret: %d %s", rec.Code, rec.Body.String())
	}
	if rec := relayCall(t, svc, agent, "wrong", `{"op":"status"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d %s", rec.Code, rec.Body.String())
	}
	if rec := relayCall(t, svc, agent, secret, `{"op":"status"}`); rec.Code != http.StatusOK {
		t.Fatalf("right secret: %d %s", rec.Code, rec.Body.String())
	}
}

// The owner comes from the instance, never from the body. A body naming
// another tenant must not change whose computer is reached, and an
// unknown instance must not be created by the body.
func TestCloudAgentRelayResolvesTheOwnerOnTheServer(t *testing.T) {
	svc, tenant, _, secret := relayTestService(t)
	const agent = "cag_relaytest000000000000000000"

	rec := relayCall(t, svc, agent, secret, `{"op":"status","tenant_id":"tenant-b","user_id":"user-b"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK     bool   `json:"ok"`
		BotID  string `json:"bot_id"`
		Online bool   `json:"online"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.BotID != agent {
		t.Fatalf("reply = %s", rec.Body.String())
	}
	if out.Online {
		t.Fatal("no computer is online in this test")
	}

	// An instance that does not exist stays unknown: the body cannot
	// stand in for the path.
	rec = relayCall(t, svc, "cag_missing", secret, `{"op":"status","tenant_id":"`+tenant+`","user_id":"user-a"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown instance: %d %s", rec.Code, rec.Body.String())
	}
}

// The SOCKS proxy is the instance's own capability. It is off by default,
// and the computer's policy never turns it on.
func TestCloudAgentRelaySocksNeedsTheInstanceBit(t *testing.T) {
	svc, tenant, userID, secret := relayTestService(t)
	const agent = "cag_relaytest000000000000000000"

	rec := relayCall(t, svc, agent, secret, `{"op":"capabilities"}`)
	var caps struct {
		OK    bool `json:"ok"`
		Socks bool `json:"socks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if !caps.OK || caps.Socks {
		t.Fatalf("capabilities = %s", rec.Body.String())
	}

	// The bit is off: a SOCKS grant is refused with a readable reason.
	rec = relayCall(t, svc, agent, secret, `{"op":"grant_socks"}`)
	var refused struct {
		OK    bool   `json:"ok"`
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.OK || refused.Code != "disabled" || !strings.Contains(refused.Error, "instance settings") {
		t.Fatalf("socks without the bit = %s", rec.Body.String())
	}

	// The owner turns it on, and only the owner may.
	if _, err := svc.SetRelaySocks(t.Context(), tenant, userID, agent, true); err != nil {
		t.Fatal(err)
	}
	rec = relayCall(t, svc, agent, secret, `{"op":"capabilities"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if !caps.Socks {
		t.Fatalf("capabilities after the owner turned it on = %s", rec.Body.String())
	}
	if _, err := svc.SetRelaySocks(t.Context(), tenant, "someone-else", agent, false); err == nil {
		t.Fatal("another user must not turn the instance's capability off")
	}
}
