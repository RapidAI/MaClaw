package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func postRelay(t *testing.T, h http.HandlerFunc, body map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/relay", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer relay-test-token")
	rec := httptest.NewRecorder()
	h(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	return out
}

func TestLocalRelayHandlerOfflineAndOnline(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	// Unauthenticated callers are refused.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/relay", bytes.NewReader([]byte(`{}`)))
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d", rec.Code)
	}

	// No GUI link: the answer says so.
	out := postRelay(t, h, map[string]any{"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "list", "path": "/tmp"})
	if out["ok"] != false || out["code"] != localrelay.CodeOffline {
		t.Fatalf("offline: %v", out)
	}

	// Attach a GUI that allows a temp folder.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o644)
	agent := &localrelay.Agent{Home: dir, Load: func() localrelay.Settings {
		return localrelay.Settings{FilesEnabled: true, Roots: []localrelay.Root{{Path: dir, Write: true}}}
	}, Ask: func(context.Context, localrelay.Prompt) localrelay.Answer { return localrelay.AnswerOnce }}
	hubSide, guiSide := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go agent.ServeGUI(ctx, guiSide)
	go localRelay.Attach(ctx, localRelayKey("t1", "u1::desk::bot-a"), "m1", hubSide)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if on, _, _ := localRelay.Online(localRelayKey("t1", "u1")); on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("link did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// An isolated bot user id (owner::desk::bot) reaches the owner's link.
	out = postRelay(t, h, map[string]any{"tenant_id": "t1", "user_id": "u1::desk::bot-a", "instance_id": "bot-a", "op": "list", "path": dir})
	if out["ok"] != true {
		t.Fatalf("list: %v", out)
	}
	entries, _ := out["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries: %v", out)
	}
	out = postRelay(t, h, map[string]any{"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "grant_to_cloud", "path": filepath.Join(dir, "a.txt")})
	if out["ok"] != true || out["token"] == "" || out["size"].(float64) != 2 {
		t.Fatalf("grant: %v", out)
	}
	// Another person never sees this link.
	out = postRelay(t, h, map[string]any{"tenant_id": "t1", "user_id": "u2", "instance_id": "bot-a", "op": "list", "path": dir})
	if out["code"] != localrelay.CodeOffline {
		t.Fatalf("other user: %v", out)
	}
}

// Closing is scoped to the calling bot: one bot of the person cannot end
// another bot's or cloud agent's grant by naming its id.
func TestLocalRelayCloseIsScopedToTheCallingBot(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	broker := &localrelay.Broker{}
	localRelay = broker
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	mine := broker.Mint(localrelay.Grant{Key: key, BotID: "bot-a", Kind: localrelay.KindForward, Host: "10.0.0.5", Port: 22})
	other := broker.Mint(localrelay.Grant{Key: key, BotID: "bot-b", Kind: localrelay.KindForward, Host: "10.0.0.5", Port: 22})

	out := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1::desk::bot-a", "instance_id": "bot-a", "op": "close", "id": other.ID,
	})
	if out["ok"] != true || out["closed"] != false {
		t.Fatalf("another bot's grant was closed: %v", out)
	}
	if len(broker.List(key, "bot-b")) != 1 {
		t.Fatal("bot-b's grant is gone")
	}
	out = postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1::desk::bot-a", "instance_id": "bot-a", "op": "close", "id": mine.ID,
	})
	if out["ok"] != true || out["closed"] != true {
		t.Fatalf("the bot could not close its own grant: %v", out)
	}
	if len(broker.List(key, "bot-a")) != 0 {
		t.Fatal("bot-a's own grant was not closed")
	}
}

func TestWireLocalRelaySSHProjectsAndClosesPort22Forward(t *testing.T) {
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	svc := &botmgmt.Service{}
	wireLocalRelaySSH(svc)
	grant := localRelay.Mint(localrelay.Grant{
		Key: localRelayKey("t1", "u1"), BotID: "bot_4", BotName: "Bot 4",
		Kind: localrelay.KindForward, Host: "192.168.1.155", Port: 22,
	})
	rows := svc.LocalRelaySSHState("t1", "u1", "bot_4")
	if len(rows) != 1 {
		t.Fatalf("rows=%v", rows)
	}
	row := rows[0]
	if row.SessionID != "relay:"+grant.ID || row.HostID != "192.168.1.155:22" || row.Status != "connected" || row.HostLabel == "" || row.LastOutput == "" {
		t.Fatalf("row=%+v", row)
	}
	if err := svc.CloseLocalRelaySSH("t1", "u1", "bot_4", row.SessionID); err != nil {
		t.Fatalf("close relay: %v", err)
	}
	if rows := svc.LocalRelaySSHState("t1", "u1", "bot_4"); len(rows) != 0 {
		t.Fatalf("relay still listed: %v", rows)
	}
}

// A SOCKS proxy resolves every host on the computer that serves it, so
// the grant stays on one computer. A computer the caller named wins over
// the newest one that is online.
// A status answer always lists the computers that are online, even when
// the caller named one that is asleep: the caller needs that list to pick
// another computer, so failing here would strand the bot.
func TestLocalRelayStatusListsComputersWhenTheNamedOneIsOffline(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	home := t.TempDir()
	agent := &localrelay.Agent{Home: home, Load: func() localrelay.Settings {
		s := localrelay.DefaultSettings(home)
		s.Permission = localrelay.PermissionFull
		return s
	}}
	hubSide, guiSide := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go agent.ServeGUI(ctx, guiSide)
	go localRelay.Attach(ctx, key, "m-online", hubSide)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if on, _, _ := localRelay.Online(key); on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("link did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}

	out := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "status", "machine": "m-asleep",
	})
	if out["ok"] != true {
		t.Fatalf("status with a sleeping computer: %v", out)
	}
	machines, _ := out["machines"].([]any)
	if len(machines) != 1 || machines[0] != "m-online" {
		t.Fatalf("machines = %v, want the computer that is online", out["machines"])
	}
	if out["machine_error"] == nil {
		t.Fatalf("status did not say why the named computer did not answer: %v", out)
	}
}

func TestLocalRelayGrantSocksStaysOnOneComputer(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	// The broker is kept in a local variable: a goroutine that reads the
	// package variable may start after another test swapped it, and would
	// then attach to that test's broker under the same key.
	broker := &localrelay.Broker{}
	localRelay = broker
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	attach := func(machine string) {
		home := t.TempDir()
		agent := &localrelay.Agent{
			Home: home,
			Load: func() localrelay.Settings {
				s := localrelay.DefaultSettings(home)
				s.Permission = localrelay.PermissionFull
				return s
			},
		}
		hubSide, guiSide := net.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go agent.ServeGUI(ctx, guiSide)
		go broker.Attach(ctx, key, machine, hubSide)
	}
	// The broker answers on the newest link and keeps the links in attach
	// order, so one computer at a time has to come up before the next one
	// attaches. Attaching both at once left the order to the scheduler: the
	// newest computer was sometimes the old one and the grant landed on it.
	// The wait names the computer that has to be the newest: a count alone
	// can be met by a link left over from another test, and then the two
	// attaches race, and the order they land in decides who answers.
	waitFor := func(wantNewest string) {
		deadline := time.Now().Add(2 * time.Second)
		for {
			if list := broker.Machines(key); len(list) > 0 && list[0] == wantNewest {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("link did not come up: %v", broker.Machines(key))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	attach("m-old")
	waitFor("m-old")
	attach("m-new")
	waitFor("m-new")

	out := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "grant_socks", "machine": "m-old",
	})
	if out["ok"] != true {
		t.Fatalf("grant_socks: %v", out)
	}
	if out["machine"] != "m-old" {
		t.Fatalf("the answer did not name the computer that gave it: %v", out)
	}
	grants := broker.List(key, "bot-a")
	if len(grants) != 1 || grants[0].Machine != "m-old" {
		t.Fatalf("named socks grant = %+v, want it bound to m-old", grants)
	}

	out = postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "grant_socks",
	})
	if out["ok"] != true {
		t.Fatalf("grant_socks without a name: %v", out)
	}
	if out["machine"] != "m-new" {
		t.Fatalf("the answer did not name the computer that gave it: %v", out)
	}
	grants = broker.List(key, "bot-a")
	if len(grants) != 2 {
		t.Fatalf("grants = %+v, want two", grants)
	}
	if grants[1].Machine != "m-new" {
		t.Fatalf("unnamed socks grant = %+v, want it bound to the newest computer", grants[1])
	}
}

func TestLocalRelayReachCheckAndTextOps(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	home := t.TempDir()
	docs := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	asked := make(chan localrelay.Prompt, 4)
	agent := &localrelay.Agent{
		Home: home,
		Load: func() localrelay.Settings { return localrelay.DefaultSettings(home) },
		Ask: func(_ context.Context, p localrelay.Prompt) localrelay.Answer {
			asked <- p
			return localrelay.AnswerOnce
		},
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
			a, b := net.Pipe()
			_ = b.Close()
			return a, nil
		},
	}
	hubSide, guiSide := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go agent.ServeGUI(ctx, guiSide)
	go localRelay.Attach(ctx, localRelayKey("t1", "u1"), "m1", hubSide)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if on, _, _ := localRelay.Online(localRelayKey("t1", "u1")); on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("link did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}

	out := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "reach_check",
		"host": "192.0.2.9", "port": 22,
	})
	if out["ok"] != true || out["addr"] != "192.0.2.9:22" {
		t.Fatalf("reach_check: %v", out)
	}
	if len(asked) != 0 {
		t.Fatalf("reach_check asked the person: %v", <-asked)
	}

	out = postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "read_text",
		"path": filepath.Join(docs, "note.txt"),
	})
	if out["ok"] != true || out["text"] != "hello" {
		t.Fatalf("read_text: %v", out)
	}
	out = postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "write_text",
		"path": "", "name": "saved.txt", "text": "saved",
	})
	if out["ok"] != true || out["name"] != "saved.txt" || out["size"].(float64) != 5 {
		t.Fatalf("write_text: %v", out)
	}
	if len(asked) != 0 {
		t.Fatalf("text ops on allowed folders asked the person: %v", <-asked)
	}
	// An oversized text is refused before it reaches a relay header line.
	out = postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "write_text",
		"path": "", "name": "big.txt", "text": strings.Repeat("a", localrelay.MaxTextBytes+1),
	})
	if out["ok"] != false || out["code"] != localrelay.CodeTooLarge {
		t.Fatalf("oversized write_text: %v", out)
	}
}
func TestLocalRelayHandlerRoutesLanCopy(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	home := t.TempDir()
	dialed := make(chan string, 1)
	agent := &localrelay.Agent{
		Home: home,
		Load: func() localrelay.Settings {
			s := localrelay.DefaultSettings(home)
			s.Permission = localrelay.PermissionFull
			return s
		},
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
			dialed <- addr
			return nil, context.Canceled
		},
	}
	hubSide, guiSide := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go agent.ServeGUI(ctx, guiSide)
	go localRelay.Attach(ctx, localRelayKey("t1", "u1"), "m1", hubSide)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if on, _, _ := localRelay.Online(localRelayKey("t1", "u1")); on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("link did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	out := postRelay(t, h, map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a", "op": "lan_copy",
		"host": "192.0.2.9", "port": 2222, "user": "tester", "password": "secret-password",
		"remote_path": "/home/tester/report.txt", "path": "", "name": "report.txt",
	})
	select {
	case got := <-dialed:
		if got != "192.0.2.9:2222" {
			t.Fatalf("dialed %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lan_copy never reached the GUI dialer")
	}
	if out["ok"] != false || out["code"] == localrelay.CodeInvalid {
		t.Fatalf("lan_copy route: %v", out)
	}
	if text, _ := out["error"].(string); bytes.Contains([]byte(text), []byte("secret-password")) {
		t.Fatalf("password leaked in relay error: %v", out)
	}
}
