package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestCommitmentUserAPIOwnershipCommandsAndEvents(t *testing.T) {
	ctx := context.Background()
	store, err := agentservice.NewSQLiteStore(t.TempDir() + "/service.db")
	if err != nil {
		t.Fatal(err)
	}
	const secret = "test-token-secret-0123456789012345"
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: secret}, store, agentservice.EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	c, created, err := store.CreateCommitmentIdempotent(ctx, agentservice.CreateCommitmentInput{MessageID: "msg-api-commitment", TenantID: tenant.ID, UserID: user.ID, BotID: "bot", Title: "写报告", Request: "写一份报告"})
	if err != nil || !created {
		t.Fatalf("create commitment created=%v err=%v", created, err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	tokenFor := func(userID string) string {
		token, _, err := agentservice.NewTokenManager(secret, time.Hour).Issue(agentservice.Principal{TenantID: tenant.ID, UserID: userID})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	do := func(method, path, body, token string) *httptest.ResponseRecorder {
		var reader *strings.Reader
		if body == "" {
			reader = strings.NewReader("")
		} else {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		return w
	}
	token := tokenFor(user.ID)
	w := do(http.MethodGet, "/api/v1/commitments", "", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.ID) {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	w = do(http.MethodGet, "/api/v1/commitments/"+c.ID, "", token)
	if w.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", w.Code, w.Body.String())
	}
	w = do(http.MethodGet, "/api/v1/commitments/"+c.ID+"/events", "", token)
	if w.Code != http.StatusOK {
		t.Fatalf("events status=%d body=%s", w.Code, w.Body.String())
	}
	var events struct {
		Items []agentservice.CommitmentEvent `json:"items"`
	}
	if err := json.NewDecoder(w.Body).Decode(&events); err != nil {
		t.Fatal(err)
	}
	if len(events.Items) == 0 || events.Items[0].Type != "created" {
		t.Fatalf("events=%#v", events.Items)
	}
	w = do(http.MethodPost, "/api/v1/commitments/"+c.ID+"/reprioritize", `{"priority":101}`, token)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid priority status=%d body=%s", w.Code, w.Body.String())
	}
	w = do(http.MethodPost, "/api/v1/commitments/"+c.ID+"/reprioritize", `{"priority":5}`, token)
	if w.Code != http.StatusOK {
		t.Fatalf("reprioritize status=%d body=%s", w.Code, w.Body.String())
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil || got.Priority != 5 {
		t.Fatalf("priority commitment=%#v err=%v", got, err)
	}
	otherToken := tokenFor(other.ID)
	w = do(http.MethodGet, "/api/v1/commitments/"+c.ID, "", otherToken)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-user status=%d body=%s", w.Code, w.Body.String())
	}
	w = do(http.MethodPost, "/api/v1/commitments/"+c.ID+"/cancel", `{"reason":"不需要了"}`, token)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", w.Code, w.Body.String())
	}
	got, err = store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != agentservice.CommitmentStatusClosed || got.CloseReason != "cancelled" {
		t.Fatalf("cancelled commitment=%#v", got)
	}

	c2, _, err := store.CreateCommitmentIdempotent(ctx, agentservice.CreateCommitmentInput{
		MessageID: "msg-http-2", TenantID: tenant.ID, UserID: user.ID, BotID: "bot",
		Title: "核对京东订单", Request: "核对京东订单",
	})
	if err != nil {
		t.Fatal(err)
	}
	w = do(http.MethodPost, "/api/v1/commitments/"+c2.ID+"/complete", `{"reason":"已核对完成"}`, otherToken)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-user complete status=%d body=%s", w.Code, w.Body.String())
	}
	w = do(http.MethodPost, "/api/v1/commitments/"+c2.ID+"/complete", `{"reason":"已核对完成"}`, token)
	if w.Code != http.StatusOK {
		t.Fatalf("complete status=%d body=%s", w.Code, w.Body.String())
	}
	got2, err := store.GetCommitment(ctx, c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Status != agentservice.CommitmentStatusCompleted || got2.WaitReason != agentservice.CommitmentWaitNone {
		t.Fatalf("completed commitment=%#v", got2)
	}
}
