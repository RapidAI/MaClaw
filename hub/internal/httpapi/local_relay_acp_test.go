package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/hashicorp/yamux"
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
	opened := make(chan localrelay.ACPOpenRequest, 2)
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
		ACP: func(ctx context.Context, req localrelay.ACPOpenRequest) (net.Conn, error) {
			opened <- req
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
	if out["kind"] != localrelay.KindACP || out["machine"] != "m1" || out["target"] != localrelay.ACPTargetDefault {
		t.Fatalf("acp_grant kind/machine/target: %v", out)
	}
	if prompts.Load() != 1 {
		t.Fatalf("acp_grant asked %d times, want 1", prompts.Load())
	}
	if got := <-opened; got.Target != localrelay.ACPTargetDefault {
		t.Fatalf("check opened target %q, want default", got.Target)
	}
	checkHost := <-hosts
	_ = checkHost.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := checkHost.Read(make([]byte, 1)); err == nil || n != 0 {
		t.Fatalf("the check connection stayed open: n=%d err=%v", n, err)
	}
	_ = checkHost.Close()

	grants := broker.List(key, "bot-a")
	if len(grants) != 1 || grants[0].Kind != localrelay.KindACP || grants[0].Machine != "m1" || grants[0].ACPTarget != localrelay.ACPTargetDefault {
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
	if got := <-opened; got.Target != localrelay.ACPTargetDefault {
		t.Fatalf("stream opened target %q, want default", got.Target)
	}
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

func TestLocalRelayACPGrantTargetPassThrough(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	broker := &localrelay.Broker{}
	localRelay = broker
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	home := t.TempDir()
	var prompts atomic.Int32
	var lastPrompt localrelay.Prompt
	opened := make(chan localrelay.ACPOpenRequest, 4)
	agent := &localrelay.Agent{
		Home: home,
		Load: func() localrelay.Settings {
			s := localrelay.DefaultSettings(home)
			s.Permission = localrelay.PermissionAsk
			s.ACPTargets = []localrelay.ACPTarget{
				{ID: "maclaw", Name: "MaClaw AI 助手", Kind: "host", Builtin: true, Enabled: true, AllowCloudBots: true, Available: true},
				{ID: "antigravity", Name: "Antigravity", Kind: "stdio", Enabled: true, AllowCloudBots: true, Available: true},
			}
			return s
		},
		Ask: func(ctx context.Context, p localrelay.Prompt) localrelay.Answer {
			prompts.Add(1)
			lastPrompt = p
			return localrelay.AnswerOnce
		},
		ACP: func(ctx context.Context, req localrelay.ACPOpenRequest) (net.Conn, error) {
			opened <- req
			host, agentSide := net.Pipe()
			go func() { _, _ = io.Copy(io.Discard, host); _ = host.Close() }()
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
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "acp_grant", "target": "antigravity",
	})
	if out["ok"] != true {
		t.Fatalf("acp_grant target: %v", out)
	}
	if out["target"] != "antigravity" {
		t.Fatalf("acp_grant returned target %v, want antigravity", out["target"])
	}
	if got := <-opened; got.Target != "antigravity" {
		t.Fatalf("check opened target %q, want antigravity", got.Target)
	}
	if prompts.Load() != 1 || lastPrompt.ACPTarget != "antigravity" || !strings.Contains(lastPrompt.Target, "Antigravity") {
		t.Fatalf("prompt = %+v (count %d), want antigravity prompt", lastPrompt, prompts.Load())
	}
	grants := broker.List(key, "bot-a")
	if len(grants) != 1 || grants[0].ACPTarget != "antigravity" {
		t.Fatalf("grant target not recorded: %+v", grants)
	}

	// The connect stream carries the target through the grant.
	token, _ := out["token"].(string)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+localrelay.ConnectPath, localRelay.ServeConnect)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	conn, err := (&localrelay.ConnDialer{HubURL: srv.URL, Token: token}).Dial(ctx)
	if err != nil {
		t.Fatalf("dial targeted grant: %v", err)
	}
	defer conn.Close()
	select {
	case got := <-opened:
		if got.Target != "antigravity" {
			t.Fatalf("stream opened target %q, want antigravity", got.Target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("targeted grant did not open the target")
	}

	// Unknown target is refused with a not-found code before any prompt.
	before := prompts.Load()
	bad := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "acp_grant", "target": "missing",
	})
	if bad["ok"] != false || bad["code"] != localrelay.CodeNotFound {
		t.Fatalf("unknown target: %v", bad)
	}
	if prompts.Load() != before {
		t.Fatalf("unknown target prompted the person")
	}
}

func TestLocalRelayACPGrantOldGUIRefusesNonDefaultTarget(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	broker := &localrelay.Broker{}
	localRelay = broker
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	// An old GUI's yamux peer answers OpPing with a Summary that has no
	// acp_targets field at all.
	hubSide, guiSide := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go broker.Attach(ctx, key, "m-old", hubSide)
	go func() {
		sess, err := yamux.Server(guiSide, localrelay.YamuxConfig())
		if err != nil {
			return
		}
		defer sess.Close()
		for {
			st, err := sess.AcceptStream()
			if err != nil {
				return
			}
			go func(st net.Conn) {
				defer st.Close()
				var req localrelay.Request
				_ = st.SetReadDeadline(time.Now().Add(2 * time.Second))
				if err := localrelay.ReadLine(st, &req); err != nil {
					return
				}
				_ = st.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if req.Op == localrelay.OpPing {
					casePermission := "ask"
					_ = localrelay.WriteLine(st, localrelay.Response{OK: true, Summary: &localrelay.Summary{
						FilesEnabled: true, Permission: casePermission,
					}})
					return
				}
				_ = localrelay.WriteLine(st, localrelay.Response{OK: true})
			}(st)
		}
	}()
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
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "acp_grant", "target": "antigravity",
	})
	if out["ok"] != false {
		t.Fatalf("old GUI accepted non-default target: %v", out)
	}
	msg, _ := out["error"].(string)
	if !strings.Contains(msg, "升级") || !strings.Contains(msg, "ACP 目标") {
		t.Fatalf("old GUI error = %q, want upgrade hint", msg)
	}
	if out["code"] != localrelay.CodeDisabled {
		t.Fatalf("old GUI code = %v, want disabled", out["code"])
	}
	if grants := broker.List(key, "bot-a"); len(grants) != 0 {
		t.Fatalf("old GUI refusal still minted a grant: %+v", grants)
	}

	// The default target still works on the old GUI (no summary check).
	def := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "acp_grant",
	})
	if def["ok"] != true {
		t.Fatalf("default target on old GUI: %v", def)
	}
}

func TestNormalizeRelayACPTarget(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "maclaw", true},
		{" Antigravity ", "antigravity", true},
		{"a.b-c_1", "a.b-c_1", true},
		{"bad target!", "", false},
		{strings.Repeat("a", 65), "", false},
	}
	for _, c := range cases {
		got, err := normalizeRelayACPTarget(c.in)
		if c.ok {
			if err != nil || got != c.want {
				t.Errorf("normalizeRelayACPTarget(%q) = %q, %v; want %q", c.in, got, err, c.want)
			}
		} else if err == nil {
			t.Errorf("normalizeRelayACPTarget(%q) succeeded, want error", c.in)
		}
	}
}

var _ = json.Marshal
