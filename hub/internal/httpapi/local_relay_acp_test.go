package httpapi

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

func TestLocalRelayACPGrantOpensLocalACPStream(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	broker := &localrelay.Broker{}
	localRelay = broker
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	home := t.TempDir()
	var prompts atomic.Int32
	hosts := make(chan net.Conn, 2)
	agent := &localrelay.Agent{
		Home: home,
		Load: func() localrelay.Settings {
			s := localrelay.DefaultSettings(home)
			s.Permission = localrelay.PermissionAsk
			return s
		},
		Ask: func(ctx context.Context, p localrelay.Prompt) localrelay.Answer {
			prompts.Add(1)
			if p.Kind != "acp" {
				t.Errorf("prompt kind = %q, want acp", p.Kind)
			}
			return localrelay.AnswerOnce
		},
		ACP: func(ctx context.Context) (net.Conn, error) {
			host, agentSide := net.Pipe()
			hosts <- host
			return agentSide, nil
		},
	}
	hubSide, guiSide := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go agent.ServeGUI(ctx, guiSide)
	go broker.Attach(ctx, key, "m1", hubSide)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if on, _, _ := broker.Online(key); on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("link did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}

	out := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "acp_grant",
	})
	if out["ok"] != true {
		t.Fatalf("acp_grant: %v", out)
	}
	token, _ := out["token"].(string)
	if strings.TrimSpace(token) == "" {
		t.Fatalf("acp_grant returned no token: %v", out)
	}
	if out["kind"] != localrelay.KindACP || out["machine"] != "m1" {
		t.Fatalf("acp_grant kind/machine: %v", out)
	}
	if prompts.Load() != 1 {
		t.Fatalf("acp_grant asked %d times, want 1", prompts.Load())
	}
	checkHost := <-hosts
	_ = checkHost.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := checkHost.Read(make([]byte, 1)); err == nil || n != 0 {
		t.Fatalf("the check connection stayed open: n=%d err=%v", n, err)
	}
	_ = checkHost.Close()

	grants := broker.List(key, "bot-a")
	if len(grants) != 1 || grants[0].Kind != localrelay.KindACP || grants[0].Machine != "m1" {
		t.Fatalf("grants = %+v, want one acp grant on m1", grants)
	}

	// The grant opens a raw stream to the local ACP host.
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+localrelay.ConnectPath, localRelay.ServeConnect)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dialer := &localrelay.ConnDialer{HubURL: srv.URL, Token: token}
	conn, err := dialer.Dial(ctx)
	if err != nil {
		t.Fatalf("dial local relay: %v", err)
	}
	defer conn.Close()
	host := <-hosts
	defer host.Close()
	initLine := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n"
	if _, err := io.WriteString(conn, initLine); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(host).ReadString('\n')
	if err != nil {
		t.Fatalf("host read: %v", err)
	}
	if got != initLine {
		t.Fatalf("host received %q, want %q", got, initLine)
	}
	reply := "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":true}}\n"
	if _, err := io.WriteString(host, reply); err != nil {
		t.Fatal(err)
	}
	back, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("relay read: %v", err)
	}
	if back != reply {
		t.Fatalf("relay received %q, want %q", back, reply)
	}
	// The remembered approval covers the stream; no second question.
	if prompts.Load() != 1 {
		t.Fatalf("acp_grant + stream asked %d times, want 1", prompts.Load())
	}
}
