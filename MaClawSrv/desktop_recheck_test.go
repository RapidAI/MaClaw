package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// A step that timed out on a private address says the probe took the wrong
// route: a cloud desktop can never open 192.168.x.x by itself, so the
// timeout says nothing about the machine at the other end. The address it
// was about is kept, because the later check asks about exactly that
// machine.
func TestDesktopMachineConditionNamesTheUnreachablePrivateAddress(t *testing.T) {
	class, target := desktopMachineConditionForStep("bash", "192.168.1.155 22 TIMEOUT after 15s", nil)
	if class != desktopMachineConditionClass {
		t.Fatalf("class = %q, want %q", class, desktopMachineConditionClass)
	}
	if target != "192.168.1.155" {
		t.Fatalf("target = %q, want the address the probe was about", target)
	}
	class, target = desktopMachineConditionForStep("bash", "connect to 10.0.0.5:445 超时", nil)
	if class != desktopMachineConditionClass || target != "10.0.0.5:445" {
		t.Fatalf("class = %q target = %q", class, target)
	}
	class, _ = desktopMachineConditionForStep("bash", "192.168.1.1 80 Connection refused", nil)
	if class != "" {
		t.Fatalf("a refused connection means the host answered: class = %q", class)
	}
	class, _ = desktopMachineConditionForStep("navigate", "192.168.1.155 22 TIMEOUT", nil)
	if class != "" {
		t.Fatalf("only a shell probe names the machine condition: class = %q", class)
	}
	class, _ = desktopMachineConditionForStep("bash", "8.8.8.8 53 ok", nil)
	if class != "" {
		t.Fatalf("a public address is not the person's network: class = %q", class)
	}
}

// The port is read from the words the shell used, so the check can dial the
// same port the failed probe used.
func TestDesktopMachineConditionReadsThePortFromTheShell(t *testing.T) {
	_, target := desktopMachineConditionForStep("bash", "ssh: connect to host 192.168.1.155 port 22: Connection timed out", nil)
	if target != "192.168.1.155:22" {
		t.Fatalf("target = %q, want host and port", target)
	}
	_, target = desktopMachineConditionForStep("bash", "connect to host 192.168.1.9 port 5900 timed out", nil)
	if target != "192.168.1.9:5900" {
		t.Fatalf("target = %q", target)
	}
}

// The generic timeout class must not win: the probe took a route that cannot
// reach the person's network, and a duty that reads it as a plain timeout
// keeps waiting for the person (2026-12-13: the Mac mini training sat on
// 「waiting for your answer」 while the machine it needed was behind the
// relay).
func TestPrivateAddressTimeoutOutranksTheGenericTimeoutClass(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-recheck-class", InstanceID: "i", RunID: "run-recheck-class"}
	out := "ssh: connect to host 192.168.1.155 port 22: Connection timed out"
	desktopFailClassRecord(scope, "bash", map[string]any{}, out, errors.New("exit status 124: timeout"))
	fact := desktopRunFactOf(scope.RunID)
	if len(fact.classes) != 1 || fact.classes[0] != desktopMachineConditionClass {
		t.Fatalf("classes = %v, want only the machine condition", fact.classes)
	}
	if fact.target != "192.168.1.155:22" {
		t.Fatalf("target = %q, want the machine the run could not reach", fact.target)
	}
}

// A timeout on a public address is an ordinary timeout: nothing about it
// names a machine on the person's network.
func TestPublicAddressTimeoutStaysATimeout(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-recheck-public", InstanceID: "i", RunID: "run-recheck-public"}
	desktopFailClassRecord(scope, "bash", map[string]any{}, "connect to 8.8.8.8:53 timeout", errors.New("timeout"))
	fact := desktopRunFactOf(scope.RunID)
	if len(fact.classes) != 1 || fact.classes[0] != "timeout" {
		t.Fatalf("classes = %v, want the plain timeout", fact.classes)
	}
	if fact.target != "" {
		t.Fatalf("target = %q, want no machine to check", fact.target)
	}
}

// One probe can touch several addresses: the gateway and the machine
// behind it. The check that comes later has to dial the one that did not
// answer, not the first one in the text.
func TestDesktopMachineConditionNamesTheAddressThatFailed(t *testing.T) {
	out := "ping 192.168.1.1 gateway ok\nssh: connect to host 192.168.1.155 port 22: Connection timed out"
	_, target := desktopMachineConditionForStep("bash", out, nil)
	if target != "192.168.1.155:22" {
		t.Fatalf("target = %q, want the address the failure named", target)
	}
}

// The blocker the person reads has to say that the duty checks itself: the
// old line made them believe they had to type something.
func TestPersonMachineBlockerSaysTheDutyChecksItself(t *testing.T) {
	kind, self := desktopBlockerKind(desktopMachineConditionClass)
	if kind != "person_machine" || self {
		t.Fatalf("kind = %q self = %v", kind, self)
	}
	if line := desktopUnblockFor(kind, self, ""); !strings.Contains(line, "我会自己复查") {
		t.Fatalf("unblock line = %q, want the line that says the duty checks itself", line)
	}
	if words := desktopBlockerWords(kind); !strings.Contains(words, "够不到") {
		t.Fatalf("blocker words = %q", words)
	}
}

// The check has to travel the route the work would: the person's own
// computer, through the relay. A cloud-side check would say the opposite of
// the truth.
func TestDesktopMachineConditionCheckAsksTheRelay(t *testing.T) {
	prev := localRelayPost
	defer func() { localRelayPost = prev }()
	localRelayPost = func(ctx context.Context, body map[string]any) (localrelay.Reply, error) {
		if op, _ := body["op"].(string); op != "status" {
			t.Fatalf("op = %q, want status", op)
		}
		if instance, _ := body["instance_id"].(string); instance != "inst_1" {
			t.Fatalf("instance = %q, want the one the duty runs on", instance)
		}
		return localrelay.Reply{OK: true, Machine: "windows"}, nil
	}
	c := agentservice.Commitment{TenantID: "t", UserID: "u", SessionID: "s"}
	ok, detail := desktopMachineConditionCleared(context.Background(), c, desktopRecheckPayload{InstanceID: "inst_1"})
	if !ok {
		t.Fatalf("the relay answered, so the machine may be back: %s", detail)
	}
}

// With the address in hand the check asks the exact question: can one of
// the person's computers dial that machine? Only a real dial answers it, so
// the duty is not woken while the machine is still off.
func TestDesktopMachineConditionCheckDialsTheMachineThroughTheRelay(t *testing.T) {
	prev := localRelayPost
	defer func() { localRelayPost = prev }()
	localRelayPost = func(ctx context.Context, body map[string]any) (localrelay.Reply, error) {
		op, _ := body["op"].(string)
		switch op {
		case "status":
			return localrelay.Reply{OK: true, Machine: "windows"}, nil
		case "reach_check":
			if host, _ := body["host"].(string); host != "192.168.1.155" {
				t.Fatalf("host = %q, want the machine the duty needed", host)
			}
			if port, _ := body["port"].(int); port != 22 {
				t.Fatalf("port = %v, want 22", body["port"])
			}
			return localrelay.Reply{OK: true, Machine: "windows", Addr: "192.168.1.155:22"}, nil
		}
		t.Fatalf("op = %q, want status or reach_check", op)
		return localrelay.Reply{}, nil
	}
	c := agentservice.Commitment{TenantID: "t", UserID: "u", SessionID: "s"}
	ok, detail := desktopMachineConditionCleared(context.Background(), c, desktopRecheckPayload{InstanceID: "inst_1", Target: "192.168.1.155:22"})
	if !ok {
		t.Fatalf("the machine answered the dial, so it is back: %s", detail)
	}
}

// The machine did not answer: the duty keeps waiting.
func TestDesktopMachineConditionCheckKeepsWaitingWhenTheMachineIsOff(t *testing.T) {
	prev := localRelayPost
	defer func() { localRelayPost = prev }()
	localRelayPost = func(ctx context.Context, body map[string]any) (localrelay.Reply, error) {
		if op, _ := body["op"].(string); op == "status" {
			return localrelay.Reply{OK: true, Machine: "windows"}, nil
		}
		return localrelay.Reply{OK: false, Code: localrelay.CodeFailed, Error: "dial 192.168.1.155:22: i/o timeout"}, nil
	}
	c := agentservice.Commitment{TenantID: "t", UserID: "u", SessionID: "s"}
	ok, detail := desktopMachineConditionCleared(context.Background(), c, desktopRecheckPayload{InstanceID: "inst_1", Target: "192.168.1.155:22"})
	if ok {
		t.Fatal("a machine that did not answer is not a back machine")
	}
	if detail == "" {
		t.Fatal("the duty must know why it still waits")
	}
}

// The person's computer is still gone: the machine is not back, and the duty
// keeps waiting.
func TestDesktopMachineConditionCheckKeepsWaitingWhenTheComputerIsGone(t *testing.T) {
	prev := localRelayPost
	defer func() { localRelayPost = prev }()
	localRelayPost = func(ctx context.Context, body map[string]any) (localrelay.Reply, error) {
		return localrelay.Reply{OK: false, Code: localrelay.CodeOffline, Error: "the MaClaw app is not connected to the server right now"}, nil
	}
	c := agentservice.Commitment{TenantID: "t", UserID: "u", SessionID: "s"}
	ok, detail := desktopMachineConditionCleared(context.Background(), c, desktopRecheckPayload{InstanceID: "inst_1"})
	if ok {
		t.Fatal("an offline computer is not a back machine")
	}
	if detail == "" {
		t.Fatal("the duty must know why it still waits")
	}
}
