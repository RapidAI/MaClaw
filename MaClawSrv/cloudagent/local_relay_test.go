package cloudagent

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// relayActionEnum reads the action list the model is shown.
func relayActionEnum(t *testing.T, def map[string]interface{}) []string {
	t.Helper()
	fn, _ := def["function"].(map[string]interface{})
	if fn == nil {
		t.Fatal("the tool has no function part")
	}
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	action, _ := props["action"].(map[string]interface{})
	switch v := action["enum"].(type) {
	case []string:
		return v
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, _ := item.(string)
			out = append(out, s)
		}
		return out
	}
	t.Fatalf("the tool has no action list: %+v", action)
	return nil
}

func relayHasAction(actions []string, want string) bool {
	for _, a := range actions {
		if a == want {
			return true
		}
	}
	return false
}

// The general proxy is the instance capability. It is only listed when the
// instance may open it: a tool that is always refused costs the model a
// round of guessing.
func TestTheProxyActionNeedsTheInstanceBit(t *testing.T) {
	if relayHasAction(localRelayActions(false), "socks_open") {
		t.Fatalf("the proxy was listed without the bit: %v", localRelayActions(false))
	}
	if !relayHasAction(localRelayActions(true), "socks_open") {
		t.Fatalf("the proxy was not listed with the bit: %v", localRelayActions(true))
	}
	for _, want := range []string{"status", "find_host", "list", "upload", "download", "lan_copy", "tunnel_open", "tunnel_list", "tunnel_close"} {
		if !relayHasAction(localRelayActions(true), want) {
			t.Fatalf("%s is missing from the tool: %v", want, localRelayActions(true))
		}
	}
	if got := relayActionEnum(t, localRelayToolDef(false)); relayHasAction(got, "socks_open") {
		t.Fatalf("the tool offered the proxy without the bit: %v", got)
	}
	if got := relayActionEnum(t, localRelayToolDef(true)); !relayHasAction(got, "socks_open") {
		t.Fatalf("the tool did not offer the proxy with the bit: %v", got)
	}
}

// The workspace tools carry the bridge and the ssh tool: the cloud agent
// reaches the person own computer with them.
func TestWorkspaceToolsCarryTheBridgeAndSSH(t *testing.T) {
	h := &agentHost{}
	names := map[string]bool{}
	for _, tool := range h.workspaceTools() {
		fn, _ := tool["function"].(map[string]interface{})
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		names[name] = true
	}
	if !names[localRelayToolName] {
		t.Fatalf("the local bridge is not in the tool list: %v", names)
	}
	if !names[sshToolName] {
		t.Fatalf("ssh is not in the tool list: %v", names)
	}
}

// The person computer being offline is a normal state, not a fault: the
// model has to park the work instead of retrying it.
func TestAnOfflineComputerParksTheWork(t *testing.T) {
	msg := relayFailure(&localrelay.Err{Code: localrelay.CodeOffline, Message: "no computer is online"})
	if !strings.Contains(msg, "挂起") || !strings.Contains(msg, "不要反复重试") {
		t.Fatalf("the offline wording does not park the work: %q", msg)
	}
	msg = relayFailure(&localrelay.Err{Code: localrelay.CodeTimeout, Message: "nobody answered"})
	if !strings.Contains(msg, "挂起") {
		t.Fatalf("the timeout wording does not park the work: %q", msg)
	}
	msg = relayFailure(&localrelay.Err{Code: localrelay.CodeDenied, Message: "the person declined this on their computer"})
	if !strings.Contains(msg, "拒绝了") {
		t.Fatalf("the refusal wording is missing: %q", msg)
	}
}
