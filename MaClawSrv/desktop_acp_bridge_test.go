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

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestDesktopACPBridgeMintsGrantAndOpensStream(t *testing.T) {
	var mu sync.Mutex
	var body map[string]any
	var grantToken, connectToken, authHeader string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/desktop-services/relay", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		authHeader = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&body)
		grantToken = "grant-token"
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{\"ok\":true,\"token\":\"grant-token\",\"kind\":\"acp\"}")
	})
	mux.HandleFunc("/api/v1/desktop-services/relay/connect", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		connectToken = r.Header.Get("X-Relay-Token")
		mu.Unlock()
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
	conn, err := desktopACPBridgeDial(ctx, agentservice.ACPBridgeRequest{
		TenantID: "t1", UserID: "u1", InstanceID: "inst-1", RunID: "run-1", Machine: "m1",
	})
	if err != nil {
		t.Fatalf("desktopACPBridgeDial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "ping" {
		t.Fatalf("stream echoed %q, want ping", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if authHeader != "Bearer srv-token" {
		t.Fatalf("Hub auth header = %q", authHeader)
	}
	if grantToken != "grant-token" || connectToken != "grant-token" {
		t.Fatalf("tokens: grant=%q connect=%q", grantToken, connectToken)
	}
	if body["op"] != "acp_grant" || body["tenant_id"] != "t1" || body["user_id"] != "u1" ||
		body["instance_id"] != "inst-1" || body["run_id"] != "run-1" || body["machine"] != "m1" {
		t.Fatalf("acp_grant body = %#v", body)
	}
}

func TestDesktopACPBridgeNeedsHubAndIdentity(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "")
	t.Setenv(desktopHubTokenEnv, "")
	_, err := desktopACPBridgeDial(context.Background(), agentservice.ACPBridgeRequest{
		TenantID: "t1", UserID: "u1", InstanceID: "inst-1",
	})
	if err == nil || !strings.Contains(err.Error(), "not connected to Hub") {
		t.Fatalf("unconfigured bridge error = %v", err)
	}

	t.Setenv(desktopHubURLEnv, "http://127.0.0.1:1")
	t.Setenv(desktopHubTokenEnv, "srv-token")
	_, err = desktopACPBridgeDial(context.Background(), agentservice.ACPBridgeRequest{})
	if err == nil || !strings.Contains(err.Error(), "not bound to a Hub person") {
		t.Fatalf("missing identity error = %v", err)
	}
}
