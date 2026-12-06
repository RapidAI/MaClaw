package httpapi

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// Two computers of one person are online. A knowledge search that names the
// computer the person is talking on is answered by that computer. Without the
// name the newest computer answers, and the bot then reads THAT computer's
// library and tells the person it has no such note.
func TestLocalRelayMCPAnswersTheNamedComputer(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "relay-test-token")
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	h := PostLocalRelayHandler(nil)

	key := localRelayKey("t1", "u1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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
		go localRelay.Attach(ctx, key, machine, hubSide)
	}
	attach("m_old", `{"ok":true,"results":[{"card_title":"OLD COMPUTER"}]}`)
	attach("m_new", `{"ok":true,"results":[{"card_title":"NEW COMPUTER"}]}`)

	deadline := time.Now().Add(3 * time.Second)
	for {
		if on, _, _ := localRelay.Online(key); on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("link did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Both computers must be up before the order means anything.
	time.Sleep(150 * time.Millisecond)

	body := map[string]any{
		"tenant_id": "t1", "user_id": "u1", "instance_id": "bot-a",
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
