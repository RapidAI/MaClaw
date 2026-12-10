package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The run event stream stays open for the whole run: it polls the event
// outbox every 300ms and ends when the run leaves the running state. The
// server write deadline is absolute (120s from the request headers) and
// writing frames does not move it, so a run that worked longer than the
// deadline lost its stream in the middle - the same cut the platform
// runtime SSE hit on 2026-12-10. The handler extends the deadline, the way
// the platform runtime SSE and the synchronous /messages path do.
func TestRunEventsStreamOutlivesServerWriteTimeout(t *testing.T) {
	executor := &blockingExecutor{started: make(chan string, 1), release: make(chan struct{})}
	svc, err := agentservice.NewService(agentservice.Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345"}, agentservice.NewMemoryStore(), executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(context.Background(), agentservice.CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(context.Background(), agentservice.CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(context.Background(), principal, testLLMConfig()); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(context.Background(), principal, agentservice.CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	token, _, err := agentservice.NewTokenManager("test-token-secret-0123456789012345", time.Hour).Issue(principal)
	if err != nil {
		t.Fatalf("Issue token: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	defer server.Close()

	// A real server, not httptest.NewServer: only a server that carries a
	// write timeout can show the deadline cutting the stream.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:           server.Handler(),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      500 * time.Millisecond,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		_, _, _, _ = svc.SendMessage(context.Background(), principal, inst.ID, agentservice.SendMessageInput{Content: "please stream"})
	}()
	released := false
	t.Cleanup(func() {
		if !released {
			close(executor.release)
		}
		<-sendDone
	})

	select {
	case <-executor.started:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for executor start")
	}

	runID := ""
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := svc.ListRuns(context.Background(), principal, inst.ID, agentservice.ListRunsInput{})
		if err == nil && len(runs) > 0 {
			runID = runs[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatalf("expected run id")
	}

	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/instances/"+inst.ID+"/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	readEnvelope := func() (string, string) {
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("the write deadline cut the run event stream: %v", err)
			}
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var envelope struct {
				Type     string `json:"type"`
				Snapshot struct {
					Run struct {
						Status string `json:"status"`
					} `json:"run"`
				} `json:"snapshot"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data: "))), &envelope); err != nil {
				t.Fatalf("unmarshal envelope: %v", err)
			}
			return envelope.Type, envelope.Snapshot.Run.Status
		}
	}

	if kind, status := readEnvelope(); kind != "snapshot" || status != string(agentservice.RunStatusRunning) {
		t.Fatalf("expected a running snapshot first, got %q/%q", kind, status)
	}
	// Let the write deadline expire while the run is still working, then
	// let the run finish: the completion frames are written after the
	// deadline, which is exactly where the unfixed stream died.
	time.Sleep(900 * time.Millisecond)
	released = true
	close(executor.release)

	for {
		kind, status := readEnvelope()
		if kind == "done" {
			if status != string(agentservice.RunStatusSucceeded) {
				t.Fatalf("expected a succeeded done snapshot, got %q", status)
			}
			break
		}
	}
}
