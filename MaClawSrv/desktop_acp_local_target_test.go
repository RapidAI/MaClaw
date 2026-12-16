package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

func TestDesktopACPBridgeSendsTargetAndRefusesOldHub(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	responseTarget := ""
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/desktop-services/relay", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		target := responseTarget
		mu.Unlock()
		resp := map[string]any{"ok": true, "token": "grant-token", "kind": "acp"}
		if target != "" {
			resp["target"] = target
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/api/v1/desktop-services/relay/connect", func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("server cannot hijack")
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: maclaw-relay\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		buf := make([]byte, 4)
		if _, err := io.ReadFull(rw, buf); err == nil {
			_, _ = rw.Write(buf)
			_ = rw.Flush()
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv(desktopHubURLEnv, srv.URL)
	t.Setenv(desktopHubTokenEnv, "srv-token")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base := agentservice.ACPBridgeRequest{
		TenantID: "t1", UserID: "u1", InstanceID: "inst-1", RunID: "run-1", Machine: "m1",
	}

	// An old Hub ignores target and answers without one: a non-default
	// target must be refused instead of silently opening the default target.
	req := base
	req.Target = "antigravity"
	_, err := desktopACPBridgeDial(ctx, req)
	if err == nil || !strings.Contains(err.Error(), "Hub 需要升级") {
		t.Fatalf("old Hub non-default target error = %v, want upgrade message", err)
	}
	mu.Lock()
	if len(bodies) != 1 || bodies[0]["target"] != "antigravity" {
		mu.Unlock()
		t.Fatalf("acp_grant body target = %+v", bodies)
	}
	responseTarget = "antigravity"
	mu.Unlock()

	conn, err := desktopACPBridgeDial(ctx, req)
	if err != nil {
		t.Fatalf("new Hub target dial: %v", err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Fatalf("stream echo = %q err=%v", got, err)
	}
	_ = conn.Close()

	// The default target keeps working against an old Hub (no target reply).
	mu.Lock()
	responseTarget = ""
	mu.Unlock()
	def := base
	conn2, err := desktopACPBridgeDial(ctx, def)
	if err != nil {
		t.Fatalf("default target dial: %v", err)
	}
	_ = conn2.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 || bodies[2]["target"] != "maclaw" {
		t.Fatalf("acp_grant default target body = %+v", bodies)
	}
}

func TestLocalRelayStatusListsLocalACPTargets(t *testing.T) {
	prev := localRelayPost
	t.Cleanup(func() { localRelayPost = prev })
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Online: true, Summary: &localrelay.Summary{
			FilesEnabled: true, NetworkEnabled: true, Permission: localrelay.PermissionAsk,
			MaxTransferMB: 200, TunnelIdleMinutes: 30,
			ACPTargets: []localrelay.ACPTarget{
				{ID: "maclaw", Name: "MaClaw AI 助手", Kind: "host", Available: true},
				{ID: "antigravity", Name: "Antigravity", Kind: "stdio", Available: false, Detail: "目标程序不存在"},
			},
		}}, nil
	}
	text, err := localRelayStatus(context.Background(), agentruntime.Scope{})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{
		"Local ACP targets",
		"use acp_agent with target=<id>",
		"do not substitute local_task",
		"- maclaw (MaClaw AI 助手, host): available",
		"- antigravity (Antigravity, stdio): unavailable (目标程序不存在)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("status missing %q:\n%s", want, text)
		}
	}
}

func TestLocalRelayStatusSaysWhenNoACPTargetsEnabled(t *testing.T) {
	prev := localRelayPost
	t.Cleanup(func() { localRelayPost = prev })
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Online: true, Summary: &localrelay.Summary{
			FilesEnabled: true, Permission: localrelay.PermissionFull, MaxTransferMB: 200, TunnelIdleMinutes: 30,
			ACPTargets: []localrelay.ACPTarget{},
		}}, nil
	}
	text, err := localRelayStatus(context.Background(), agentruntime.Scope{})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(text, "Local ACP targets: none enabled for cloud bots") || !strings.Contains(text, "do not substitute local_task") {
		t.Fatalf("empty status:\n%s", text)
	}
}

func TestLocalACPDescriptionsPointAtACP(t *testing.T) {
	computer := localComputerTool().Description
	for _, want := range []string{"acp_targets", "acp_agent with target=<id>", "do not use local_task"} {
		if !strings.Contains(computer, want) {
			t.Fatalf("local_computer description missing %q", want)
		}
	}
	task := localTaskTool().Description
	for _, want := range []string{"acp_agent instead of local_task", "is not an ACP substitute", "Antigravity"} {
		if !strings.Contains(task, want) {
			t.Fatalf("local_task description missing %q", want)
		}
	}
}
