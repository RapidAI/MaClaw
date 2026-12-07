package cloudagent

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/MaClawSrv/relayservice"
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

// The model names the path, so it has to stay inside the workspace: a
// relative path with ".." must not land outside it, and no grant is
// spent on a path that is refused.
func TestRelayUploadRefusesAPathOutsideTheWorkspace(t *testing.T) {
	h := &agentHost{root: t.TempDir()}
	svc := relayservice.New(nil, "", t.TempDir())
	ident := localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: "cag_1"}
	out, failed := h.relayUpload(context.Background(), svc, ident, "notes.txt", filepath.Join("..", "..", "escaped.txt"))
	if !failed {
		t.Fatalf("the upload was allowed: %s", out)
	}
	if !strings.Contains(out, "工作区") {
		t.Fatalf("the refusal does not say why: %s", out)
	}
}

// The same for the other direction: a file outside the workspace is
// never read and never pushed to the person's computer.
func TestRelayDownloadRefusesAPathOutsideTheWorkspace(t *testing.T) {
	h := &agentHost{root: t.TempDir()}
	svc := relayservice.New(nil, "", t.TempDir())
	ident := localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: "cag_1"}
	out, failed := h.relayDownload(context.Background(), svc, ident, filepath.Join("..", "..", "secret.txt"), "", "")
	if !failed {
		t.Fatalf("the download was allowed: %s", out)
	}
}

// One tunnel serves one target: the next SSH command reuses it
// instead of opening another grant, another port and another
// goroutine.
func TestOneTunnelServesTheSameTarget(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ct := &cloudRelayTunnel{
		tunnel: &relayservice.Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22, BotID: "cag_1"},
		ln:     ln,
		ctx:    context.Background(),
	}
	cloudTunnelMu.Lock()
	cloudTunnels["t1"] = ct
	cloudTunnelMu.Unlock()
	t.Cleanup(func() {
		cloudTunnelMu.Lock()
		delete(cloudTunnels, "t1")
		cloudTunnelMu.Unlock()
	})
	ident := localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: "cag_1"}
	if findCloudTunnel(ident, "10.1.2.3", 22) == nil {
		t.Fatal("the open tunnel to the same target was not found")
	}
	if findCloudTunnel(ident, "10.1.2.4", 22) != nil {
		t.Fatal("a tunnel to another host was reused")
	}
	if findCloudTunnel(ident, "10.1.2.3", 2222) != nil {
		t.Fatal("a tunnel to another port was reused")
	}
	other := localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: "cag_2"}
	if findCloudTunnel(other, "10.1.2.3", 22) != nil {
		t.Fatal("another caller's tunnel was reused")
	}
}

// A tunnel with a connection on it is never idle: a long session must
// not be cut off by the idle sweep.
func TestTheIdleSweepLeavesALiveConnectionAlone(t *testing.T) {
	ct := &cloudRelayTunnel{
		tunnel:   &relayservice.Tunnel{ID: "t1", Kind: localrelay.KindForward, Host: "10.1.2.3", Port: 22},
		ctx:      context.Background(),
		lastUsed: time.Now().Add(-time.Hour),
	}
	ct.beginUse()
	if ct.idleFor(cloudTunnelIdle) {
		t.Fatal("a tunnel with a connection on it counts as idle")
	}
	ct.endUse()
	// The connection ended just now, so the tunnel is not idle yet.
	if ct.idleFor(cloudTunnelIdle) {
		t.Fatal("a tunnel that just carried a connection counts as idle")
	}
	// An hour later nobody used it: that is what the sweep is for.
	ct.mu.Lock()
	ct.lastUsed = time.Now().Add(-time.Hour)
	ct.mu.Unlock()
	if !ct.idleFor(cloudTunnelIdle) {
		t.Fatal("a tunnel nobody used does not count as idle")
	}
}

// The upload may name a path that does not exist yet: a new file in a
// new folder inside the workspace is fine, and only the bridge itself
// may stop it.
func TestRelayUploadAcceptsANewPathInsideTheWorkspace(t *testing.T) {
	h := &agentHost{root: t.TempDir()}
	svc := relayservice.New(nil, "", t.TempDir())
	ident := localrelay.StaticIdentity{Kind: localrelay.CallerCloudAgent, ID: "cag_1"}
	out, failed := h.relayUpload(context.Background(), svc, ident, "notes.txt", filepath.Join("out", "new.txt"))
	if !failed {
		t.Fatalf("the upload should have failed on the bridge, not on the path: %s", out)
	}
	if strings.Contains(out, "工作区") {
		t.Fatalf("a path inside the workspace was refused: %s", out)
	}
	if !strings.Contains(out, "bridge") {
		t.Fatalf("the upload did not fail on the bridge: %s", out)
	}
}

// A proxy that is carrying a request is not idle: the sweeper must not
// close it while the model is using it, and it must be free to close it
// once the request is done and nobody comes back.
func TestTheIdleSweepFollowsTheProxyConnections(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	ct := &cloudRelayTunnel{
		tunnel:   &relayservice.Tunnel{ID: "s1", Kind: localrelay.KindSocks},
		ctx:      context.Background(),
		lastUsed: time.Now().Add(-time.Hour),
	}
	ln := &countingListener{Listener: inner, onAccept: ct.beginUse, onClose: ct.endUse}
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- conn
	}()
	client, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, ok := <-accepted
	if !ok {
		t.Fatal("the listener did not accept the connection")
	}
	// The proxy is serving the request: it is not idle, however long
	// ago it was opened.
	if ct.idleFor(ct.idleWindow()) {
		t.Fatal("a proxy with a connection on it counts as idle")
	}
	conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ct.mu.Lock()
		active := ct.active
		ct.mu.Unlock()
		if active == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ct.mu.Lock()
	active := ct.active
	ct.mu.Unlock()
	if active != 0 {
		t.Fatalf("the closed connection is still counted: %d", active)
	}
	// Nobody came back: now the sweep may take the proxy.
	ct.mu.Lock()
	ct.lastUsed = time.Now().Add(-time.Hour)
	ct.mu.Unlock()
	if !ct.idleFor(ct.idleWindow()) {
		t.Fatal("a proxy nobody used does not count as idle")
	}
}
