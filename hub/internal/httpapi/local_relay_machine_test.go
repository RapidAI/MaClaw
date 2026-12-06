package httpapi

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// localRelayTwoComputers brings two computers of one person online: an older
// link and a newer one, so the newest wins unless a computer is named.
func localRelayTwoComputers(t *testing.T) http.HandlerFunc {
	t.Helper()
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	// The broker is held in a local variable, not read from the package
	// variable inside the attach goroutine: a goroutine that starts after
	// another test swapped the package variable would attach to that
	// test's broker, under the same key, and answer for it.
	broker := &localrelay.Broker{}
	old := localRelay
	localRelay = broker
	t.Cleanup(func() { localRelay = old })
	h := PostLocalRelayHandler(nil)

	// A key of its own, so a link left over from another test cannot be
	// mistaken for one of these two computers.
	key := localRelayKey("t2", "u2")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	attach := func(machine, answer string) {
		agent := &localrelay.Agent{
			Home: t.TempDir(),
			Load: func() localrelay.Settings { return localrelay.Settings{} },
			MCP: func(context.Context, string, string, string) (string, error) {
				return answer, nil
			},
		}
		hubSide, guiSide := net.Pipe()
		go agent.ServeGUI(ctx, guiSide)
		go broker.Attach(ctx, key, machine, hubSide)
	}
	// The broker answers on the newest link and keeps the links in attach
	// order, so one computer at a time has to come up before the next one
	// attaches: attaching both at once left the order to the scheduler and
	// the oldest computer sometimes answered as the newest.
	waitForNewest := func(want string) {
		deadline := time.Now().Add(3 * time.Second)
		for {
			if list := broker.Machines(key); len(list) > 0 && list[0] == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("computer %s did not come up as the newest: %v", want, broker.Machines(key))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	attach("m_old", `{"ok":true,"results":[{"card_title":"OLD COMPUTER"}]}`)
	waitForNewest("m_old")
	attach("m_new", `{"ok":true,"results":[{"card_title":"NEW COMPUTER"}]}`)
	waitForNewest("m_new")
	return h
}

// Two computers of one person are online. A knowledge search that names the
// computer the person is talking on is answered by that computer. Without the
// name the newest computer answers, and the bot then reads THAT computer's
// library and tells the person it has no such note.
func TestLocalRelayMCPAnswersTheNamedComputer(t *testing.T) {
	h := localRelayTwoComputers(t)

	body := map[string]any{
		"tenant_id": "t2", "user_id": "u2", "instance_id": "bot-a",
		"op": "mcp_call", "server": "maclaw", "tool": "knowledge_search",
		"args": `{"query":"macmini"}`,
	}
	out := postRelay(t, h, body)
	if out["ok"] != true {
		t.Fatalf("unnamed mcp_call: %v", out)
	}
	text, _ := out["text"].(string)
	if !strings.Contains(text, "NEW COMPUTER") {
		t.Fatalf("unnamed request did not reach the newest computer: %v", out)
	}

	body["machine"] = "m_old"
	out = postRelay(t, h, body)
	if out["ok"] != true {
		t.Fatalf("named mcp_call: %v", out)
	}
	text, _ = out["text"].(string)
	if !strings.Contains(text, "OLD COMPUTER") {
		t.Fatalf("named request did not reach that computer: %v", out)
	}
}

// The answer names the computer that gave it. The person may have several,
// on different networks, and a result without its computer cannot be told
// apart from one about the computer in front of them.
func TestLocalRelayReplyNamesTheAnsweringComputer(t *testing.T) {
	h := localRelayTwoComputers(t)

	body := map[string]any{
		"tenant_id": "t2", "user_id": "u2", "instance_id": "bot-a",
		"op": "mcp_call", "server": "maclaw", "tool": "knowledge_search",
		"args": `{"query":"macmini"}`,
	}
	out := postRelay(t, h, body)
	if out["ok"] != true {
		t.Fatalf("unnamed mcp_call: %v", out)
	}
	if out["machine"] != "m_new" {
		t.Fatalf("unnamed request answered by %v, want m_new: %v", out["machine"], out)
	}

	body["machine"] = "m_old"
	out = postRelay(t, h, body)
	if out["ok"] != true {
		t.Fatalf("named mcp_call: %v", out)
	}
	if out["machine"] != "m_old" {
		t.Fatalf("named request answered by %v, want m_old: %v", out["machine"], out)
	}
}
