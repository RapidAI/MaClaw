package localrelay

import (
	"bufio"
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentACPRequiresApprovalAndPipesStream(t *testing.T) {
	var prompts atomic.Int32
	var lastPrompt Prompt
	r := newRig(t, Settings{FilesEnabled: true, Permission: PermissionAsk}, func(ctx context.Context, p Prompt) Answer {
		prompts.Add(1)
		lastPrompt = p
		return AnswerOnce
	})
	hosts := make(chan net.Conn, 4)
	r.agent.ACP = func(ctx context.Context) (net.Conn, error) {
		host, agent := net.Pipe()
		hosts <- host
		return agent, nil
	}

	// check_acp asks once and gives an OK answer without leaving a session.
	resp, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1"})
	if err != nil || !resp.OK {
		t.Fatalf("check_acp: %+v %v", resp, err)
	}
	if prompts.Load() != 1 {
		t.Fatalf("check_acp prompted %d times, want 1", prompts.Load())
	}
	if lastPrompt.Kind != "acp" {
		t.Fatalf("prompt kind = %q, want acp", lastPrompt.Kind)
	}
	checkHost := <-hosts
	_ = checkHost.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := checkHost.Read(make([]byte, 1)); err == nil || n != 0 {
		t.Fatalf("check_acp left the local ACP connection open: n=%d err=%v", n, err)
	}
	_ = checkHost.Close()

	g := r.broker.Mint(Grant{Key: r.key, BotID: "b1", Kind: KindACP, Machine: "m1"})
	conn, br, status, info := r.connect(t, map[string]string{"X-Relay-Token": g.Token})
	defer conn.Close()
	if status != 101 || !info.OK {
		t.Fatalf("connect: status=%d info=%+v", status, info)
	}
	// The approval was remembered by the same bot and class: no second ask.
	if prompts.Load() != 1 {
		t.Fatalf("acp prompted %d times after check, want 1", prompts.Load())
	}
	host := <-hosts
	defer host.Close()
	first := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n"
	if _, err := io.WriteString(conn, first); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(host).ReadString('\n')
	if err != nil {
		t.Fatalf("host read: %v", err)
	}
	if got != first {
		t.Fatalf("host received %q, want %q", got, first)
	}
	reply := "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n"
	if _, err := io.WriteString(host, reply); err != nil {
		t.Fatal(err)
	}
	back, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("relay read: %v", err)
	}
	if back != reply {
		t.Fatalf("relay received %q, want %q", back, reply)
	}
}

func TestAgentACPRefusalsDoNotOpenTheHost(t *testing.T) {
	var acpCalls atomic.Int32
	var prompts atomic.Int32

	denied := newRig(t, Settings{
		FilesEnabled: true,
		Callers: map[string]CallerAccess{
			string(CallerMBot): {Files: AccessModeDenied, Network: AccessModeAsk},
		},
	}, func(ctx context.Context, p Prompt) Answer {
		prompts.Add(1)
		return AnswerOnce
	})
	denied.agent.ACP = func(ctx context.Context) (net.Conn, error) {
		acpCalls.Add(1)
		_, agent := net.Pipe()
		return agent, nil
	}
	if _, err := denied.broker.Call(context.Background(), denied.key, Request{Op: OpACP, BotID: "b1"}); CodeOf(err) != CodeDenied {
		t.Fatalf("denied caller: %v, want denied", err)
	}
	if prompts.Load() != 0 {
		t.Fatalf("a denied caller prompted the person %d times", prompts.Load())
	}
	if acpCalls.Load() != 0 {
		t.Fatalf("a denied caller opened the local ACP host")
	}

	refused := newRig(t, Settings{FilesEnabled: true, Permission: PermissionAsk}, func(ctx context.Context, p Prompt) Answer {
		prompts.Add(1)
		return AnswerDeny
	})
	refused.agent.ACP = func(ctx context.Context) (net.Conn, error) {
		acpCalls.Add(1)
		_, agent := net.Pipe()
		return agent, nil
	}
	if _, err := refused.broker.Call(context.Background(), refused.key, Request{Op: OpCheckACP, BotID: "b1"}); CodeOf(err) != CodeDenied {
		t.Fatalf("refused prompt: %v, want denied", err)
	}
	if refused.prompts.Load() != 1 {
		t.Fatalf("refused prompt asked %d times, want 1", refused.prompts.Load())
	}
	if acpCalls.Load() != 0 {
		t.Fatalf("a refused prompt opened the local ACP host")
	}
}

func TestBrokerMintACPGrantAllowsRepeatedStreams(t *testing.T) {
	b := &Broker{}
	g := b.Mint(Grant{Key: UserKey("t1", "u1"), BotID: "b1", Kind: KindACP})
	if g.MaxUses != 0 {
		t.Fatalf("acp grant max uses = %d, want unlimited streams", g.MaxUses)
	}
	if g.Idle != 30*time.Minute {
		t.Fatalf("acp grant idle = %s, want 30m", g.Idle)
	}
	if g.Token == "" {
		t.Fatalf("acp grant has no token")
	}
}
