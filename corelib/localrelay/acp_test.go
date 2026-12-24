package localrelay

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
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
	opened := make(chan ACPOpenRequest, 4)
	r.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
		opened <- req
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
	if lastPrompt.ACPTarget != ACPTargetDefault {
		t.Fatalf("prompt target = %q, want %q", lastPrompt.ACPTarget, ACPTargetDefault)
	}
	if got := <-opened; got.Target != ACPTargetDefault || got.Kind != "host" {
		t.Fatalf("open request = %+v, want default host target", got)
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
	<-opened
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
	denied.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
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
	refused.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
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

func TestSummaryAdvertisesACPTargets(t *testing.T) {
	s := Settings{
		FilesEnabled: true, Permission: PermissionAsk,
		ACPTargets: []ACPTarget{
			{ID: "maclaw", Name: "MaClaw AI 助手", Kind: "host", Builtin: true, Enabled: true, AllowCloudBots: true, Available: true},
			{ID: "antigravity", Name: "Antigravity", Kind: "stdio", Enabled: true, AllowCloudBots: true, Available: false, Detail: "未找到命令"},
			{ID: "hidden", Name: "Hidden", Kind: "stdio", Enabled: true, AllowCloudBots: false, Available: true},
			{ID: "disabled", Name: "Disabled", Kind: "stdio", Enabled: false, AllowCloudBots: true, Available: true},
		},
	}
	a := &Agent{}
	sum := a.summary(s, Request{})
	if sum.ACPTargets == nil {
		t.Fatal("ACPTargets must be non-nil on a new GUI")
	}
	if len(sum.ACPTargets) != 2 {
		t.Fatalf("advertised targets = %+v, want maclaw and antigravity", sum.ACPTargets)
	}
	if sum.ACPTargets[0].ID != "maclaw" || !sum.ACPTargets[0].Available {
		t.Fatalf("maclaw entry = %+v", sum.ACPTargets[0])
	}
	if sum.ACPTargets[1].ID != "antigravity" || sum.ACPTargets[1].Available || sum.ACPTargets[1].Detail != "未找到命令" {
		t.Fatalf("antigravity entry = %+v", sum.ACPTargets[1])
	}
	raw, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\"acp_targets\"") {
		t.Fatalf("summary JSON has no acp_targets: %s", raw)
	}
	if strings.Contains(string(raw), "allow_cloud_bots") {
		t.Fatalf("summary leaked target exposure flag: %s", raw)
	}

	denied := s
	denied.Callers = map[string]CallerAccess{string(CallerMBot): {Files: AccessModeDenied, Network: AccessModeAsk}}
	deniedSum := a.summary(denied, Request{})
	if deniedSum.ACPTargets == nil || len(deniedSum.ACPTargets) != 0 {
		t.Fatalf("denied caller saw targets: %+v", deniedSum.ACPTargets)
	}
}

func TestAgentACPTargetRegistryGates(t *testing.T) {
	base := func() Settings {
		return Settings{
			FilesEnabled: true, Permission: PermissionAsk,
			ACPTargets: []ACPTarget{
				{ID: "maclaw", Name: "MaClaw AI 助手", Kind: "host", Builtin: true, Enabled: true, AllowCloudBots: true, Available: true},
				{ID: "antigravity", Name: "Antigravity", Kind: "stdio", Enabled: true, AllowCloudBots: true, Available: true, AllowedRoots: []string{"/proj"}},
				{ID: "hidden", Name: "Hidden", Kind: "stdio", Enabled: true, AllowCloudBots: false, Available: true},
				{ID: "disabled", Name: "Disabled", Kind: "stdio", Enabled: false, AllowCloudBots: true, Available: true},
				{ID: "broken", Name: "Broken", Kind: "stdio", Enabled: true, AllowCloudBots: true, Available: false, Detail: "命令不存在"},
			},
		}
	}

	var prompts atomic.Int32
	var lastPrompt Prompt
	var lastOpen ACPOpenRequest
	var acpCalls atomic.Int32
	settings := base()
	r := newRig(t, settings, func(ctx context.Context, p Prompt) Answer {
		prompts.Add(1)
		lastPrompt = p
		return AnswerOnce
	})
	r.agent.Load = func() Settings { return settings }
	r.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
		acpCalls.Add(1)
		lastOpen = req
		host, agent := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, host); _ = host.Close() }()
		return agent, nil
	}

	// Unknown target.
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "nope"}); CodeOf(err) != CodeNotFound {
		t.Fatalf("unknown target: %v, want not_found", err)
	}
	if prompts.Load() != 0 || acpCalls.Load() != 0 {
		t.Fatalf("unknown target prompted=%d calls=%d", prompts.Load(), acpCalls.Load())
	}

	// Disabled target.
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "disabled"}); CodeOf(err) != CodeDisabled {
		t.Fatalf("disabled target: %v, want disabled", err)
	}
	if prompts.Load() != 0 || acpCalls.Load() != 0 {
		t.Fatalf("disabled target prompted=%d calls=%d", prompts.Load(), acpCalls.Load())
	}

	// Registered but not allowed for cloud bots, even with full file access.
	full := base()
	full.Permission = PermissionFull
	settings = full
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "hidden"}); CodeOf(err) != CodeDisabled {
		t.Fatalf("not allow_cloud_bots with full access: %v, want disabled", err)
	}
	if prompts.Load() != 0 || acpCalls.Load() != 0 {
		t.Fatalf("hidden target prompted=%d calls=%d", prompts.Load(), acpCalls.Load())
	}

	// Unavailable target.
	settings = base()
	_, brokenErr := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "broken"})
	if CodeOf(brokenErr) != CodeFailed {
		t.Fatalf("unavailable target: %v, want failed", brokenErr)
	}
	if !strings.Contains(errString(brokenErr), "命令不存在") {
		t.Fatalf("unavailable detail missing: %v", brokenErr)
	}

	// Allowed external target: separate prompt class, target name, open request.
	settings = base()
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "antigravity"}); err != nil {
		t.Fatalf("antigravity check: %v", err)
	}
	if prompts.Load() != 1 || acpCalls.Load() != 1 {
		t.Fatalf("antigravity prompted=%d calls=%d, want 1/1", prompts.Load(), acpCalls.Load())
	}
	if lastPrompt.Kind != "acp" || lastPrompt.ACPTarget != "antigravity" || !strings.Contains(lastPrompt.Target, "Antigravity") {
		t.Fatalf("antigravity prompt = %+v", lastPrompt)
	}
	if lastOpen.Target != "antigravity" || lastOpen.Kind != "stdio" || lastOpen.TargetName != "Antigravity" {
		t.Fatalf("antigravity open request = %+v", lastOpen)
	}
	if len(lastOpen.AllowedRoots) != 1 || lastOpen.AllowedRoots[0] != "/proj" {
		t.Fatalf("allowed roots = %v", lastOpen.AllowedRoots)
	}

	// The default target keeps the old class: approving antigravity did not
	// approve maclaw, and vice versa.
	settings.Permission = PermissionAsk
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1"}); err != nil {
		t.Fatalf("default check: %v", err)
	}
	if prompts.Load() != 2 {
		t.Fatalf("default target prompts = %d, want 2 (separate class)", prompts.Load())
	}
	if lastPrompt.ACPTarget != ACPTargetDefault {
		t.Fatalf("default prompt target = %q", lastPrompt.ACPTarget)
	}
	// Same target again: remembered by its own class, no prompt.
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "antigravity"}); err != nil {
		t.Fatalf("antigravity repeat: %v", err)
	}
	if prompts.Load() != 2 {
		t.Fatalf("repeat prompt count = %d, want 2", prompts.Load())
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestAgentACPAutoApproveRequiresFilesFull(t *testing.T) {
	targets := []ACPTarget{{
		ID: "antigravity", Name: "Antigravity", Kind: "stdio",
		Enabled: true, AllowCloudBots: true, Available: true, AutoApprove: true,
	}}

	run := func(t *testing.T, suffix string) ACPOpenRequest {
		t.Helper()
		s := Settings{FilesEnabled: true, Permission: PermissionAsk, ACPTargets: targets}
		if suffix == "full" {
			s.Permission = PermissionFull
		}
		r := newRig(t, s, nil)
		var got ACPOpenRequest
		r.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
			got = req
			_, agent := net.Pipe()
			return agent, nil
		}
		if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "antigravity"}); err != nil {
			t.Fatalf("check %s: %v", suffix, err)
		}
		return got
	}

	if got := run(t, "ask"); got.AutoApprove || got.FilesFull {
		t.Fatalf("ask caller: %+v, want AutoApprove=false FilesFull=false", got)
	}
	if got := run(t, "full"); !got.AutoApprove || !got.FilesFull {
		t.Fatalf("full caller: %+v, want AutoApprove=true FilesFull=true", got)
	}

	// Even when the target's own AutoApprove flag is false, full control
	// on local resources lets the caller use the target without prompting.
	targets[0].AutoApprove = false
	if got := run(t, "ask"); got.AutoApprove || got.FilesFull {
		t.Fatalf("ask caller (target.AutoApprove=false): %+v, want AutoApprove=false FilesFull=false", got)
	}
	if got := run(t, "full"); !got.AutoApprove || !got.FilesFull {
		t.Fatalf("full caller (target.AutoApprove=false): %+v, want AutoApprove=true FilesFull=true", got)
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

	// The target rides the grant so the connect stream reaches the same
	// target the grant was minted for.
	settings := Settings{
		FilesEnabled: true, Permission: PermissionFull,
		ACPTargets: []ACPTarget{{ID: "antigravity", Name: "Antigravity", Kind: "stdio", Enabled: true, AllowCloudBots: true, Available: true}},
	}
	r := newRig(t, settings, nil)
	openReq := make(chan ACPOpenRequest, 1)
	r.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
		openReq <- req
		host, agent := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, host); _ = host.Close() }()
		return agent, nil
	}
	targeted := r.broker.Mint(Grant{Key: r.key, BotID: "b1", Kind: KindACP, Machine: "m1", ACPTarget: "antigravity"})
	conn, _, status, info := r.connect(t, map[string]string{"X-Relay-Token": targeted.Token})
	defer conn.Close()
	if status != 101 || !info.OK {
		t.Fatalf("connect targeted: status=%d info=%+v", status, info)
	}
	select {
	case got := <-openReq:
		if got.Target != "antigravity" {
			t.Fatalf("connect opened target %q, want antigravity", got.Target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connect did not open the ACP target")
	}
}

func TestAgentACPTargetRejectsExternalHostKind(t *testing.T) {
	var calls atomic.Int32
	r := newRig(t, Settings{
		FilesEnabled: true, Permission: PermissionFull,
		ACPTargets: []ACPTarget{{ID: "fakehost", Name: "Fake Host", Kind: "host", Enabled: true, AllowCloudBots: true, Available: true}},
	}, nil)
	r.agent.ACP = func(ctx context.Context, req ACPOpenRequest) (net.Conn, error) {
		calls.Add(1)
		host, agent := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, host); _ = host.Close() }()
		return agent, nil
	}
	_, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckACP, BotID: "b1", ACPTarget: "fakehost"})
	if CodeOf(err) != CodeDisabled {
		t.Fatalf("external host target: %v, want disabled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("external host target opened the host %d times", calls.Load())
	}
	if !strings.Contains(errString(err), "stdio") {
		t.Fatalf("error does not explain stdio-only rule: %v", err)
	}
}
