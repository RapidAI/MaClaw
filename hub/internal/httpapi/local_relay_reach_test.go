package httpapi

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// Two computers of one person, on different networks. The bot asks which of
// them can reach an intranet address; the answer names the computer that
// can, and the computer that cannot says so instead of answering for the
// other one.
func TestLocalRelayReachCheckNamesTheAnsweringComputer(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	broker := &localrelay.Broker{}
	old := localRelay
	localRelay = broker
	t.Cleanup(func() { localRelay = old })
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t3", "u3")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	attach := func(machine string, reachable bool) {
		home := t.TempDir()
		agent := &localrelay.Agent{
			Home: home,
			Load: func() localrelay.Settings {
				s := localrelay.DefaultSettings(home)
				s.Permission = localrelay.PermissionFull
				return s
			},
			Dial: func(context.Context, string) (net.Conn, error) {
				if !reachable {
					return nil, errors.New("i/o timeout")
				}
				conn, peer := net.Pipe()
				// The target hangs up: a reach probe only needs the
				// connect, not the bytes.
				peer.Close()
				return conn, nil
			},
		}
		hubSide, guiSide := net.Pipe()
		go agent.ServeGUI(ctx, guiSide)
		go broker.Attach(ctx, key, machine, hubSide)
	}
	// The broker answers on the newest link and keeps the links in attach
	// order, so one computer at a time has to come up before the next one
	// attaches.
	waitFor := func(wantNewest string) {
		deadline := time.Now().Add(3 * time.Second)
		for {
			if list := broker.Machines(key); len(list) > 0 && list[0] == wantNewest {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("computer %s did not come up as the newest: %v", wantNewest, broker.Machines(key))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	attach("m-old", false)
	waitFor("m-old")
	attach("m-new", true)
	waitFor("m-new")

	out := postRelay(t, h, map[string]any{
		"tenant_id": "t3", "user_id": "u3", "instance_id": "bot-a",
		"op": "reach_check", "host": "192.168.1.155", "port": 22, "machine": "m-new",
	})
	if out["ok"] != true {
		t.Fatalf("reach_check: %v", out)
	}
	if out["machine"] != "m-new" {
		t.Fatalf("the answer did not name the computer that can reach it: %v", out)
	}
	if out["addr"] != "192.168.1.155:22" {
		t.Fatalf("addr = %v", out["addr"])
	}

	// The other computer cannot reach it, and says so: it never answers
	// with the other computer's reach.
	out = postRelay(t, h, map[string]any{
		"tenant_id": "t3", "user_id": "u3", "instance_id": "bot-a",
		"op": "reach_check", "host": "192.168.1.155", "port": 22, "machine": "m-old",
	})
	if out["ok"] != false {
		t.Fatalf("the computer that cannot reach it must not answer as if it could: %v", out)
	}
	if out["machine"] != "m-old" {
		t.Fatalf("the failure did not name the computer that could not reach it: %v", out)
	}
	if out["error"] == nil || out["error"] == "" {
		t.Fatalf("the failure did not say why: %v", out)
	}
}
