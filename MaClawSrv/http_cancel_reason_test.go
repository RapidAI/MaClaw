package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The cancel route takes an optional reason. A client with nothing to say
// about the stop sends no body and the run keeps the bare wording; a client
// that says why gets that reason on the run. A body that cannot be read must
// not keep the run going (2026-12-07, Bot 2's cancelled run reached nobody).
func TestCancelRunRouteTakesAnOptionalReason(t *testing.T) {
	store := agentservice.NewMemoryStore()
	executor := &blockingExecutor{started: make(chan string, 1)}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, store, executor)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "T"})
	user, _ := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "U"})
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatal(err)
	}
	inst, _ := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "I"})
	token, _, _ := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	server := NewHTTPServer(svc, "admin-secret", nil)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
	}
	seen := map[string]bool{}
	drain := func() {
		for {
			select {
			case <-executor.started:
			default:
				return
			}
		}
	}
	startRun := func() string {
		drain()
		go do(http.MethodPost, "/api/v1/instances/"+inst.ID+"/messages", `{"content":"please block"}`)
		select {
		case <-executor.started:
		case <-time.After(5 * time.Second):
			t.Fatal("executor not started")
		}
		for i := 0; i < 300; i++ {
			runs, _ := store.ListRuns(tenant.ID, user.ID, inst.ID)
			for _, r := range runs {
				if !seen[r.ID] {
					seen[r.ID] = true
					return r.ID
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("no run was recorded")
		return ""
	}
	cancel := func(runID, body string) agentservice.Run {
		rec := do(http.MethodPost, "/api/v1/instances/"+inst.ID+"/runs/"+runID+"/cancel", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel %d %s", rec.Code, rec.Body.String())
		}
		var run agentservice.Run
		if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
			t.Fatalf("decode run: %v body = %s", err, rec.Body.String())
		}
		return run
	}

	run := cancel(startRun(), `{"reason":"用户要求停止这轮任务"}`)
	if !strings.Contains(run.Error, "用户要求停止这轮任务") {
		t.Fatalf("run.Error = %q, want the reason", run.Error)
	}
	run = cancel(startRun(), "")
	if run.Error != "run cancelled" {
		t.Fatalf("run.Error = %q, want the bare wording", run.Error)
	}
	run = cancel(startRun(), `{bad`)
	if run.Status != agentservice.RunStatusCancelled {
		t.Fatalf("an unreadable body must not keep the run going: %+v", run)
	}
}
