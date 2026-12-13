package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// A step that timed out on a private address says the probe took the wrong
// route: a cloud desktop can never open 192.168.x.x by itself, so the
// timeout says nothing about the machine at the other end.
func TestDesktopMachineConditionNamesTheUnreachablePrivateAddress(t *testing.T) {
	if got := desktopMachineConditionForStep("bash", "192.168.1.155 22 TIMEOUT after 15s"); got != desktopMachineConditionClass {
		t.Fatalf("class = %q, want %q", got, desktopMachineConditionClass)
	}
	if got := desktopMachineConditionForStep("bash", "connect to 10.0.0.5:445 超时"); got != desktopMachineConditionClass {
		t.Fatalf("class = %q, want %q", got, desktopMachineConditionClass)
	}
	if got := desktopMachineConditionForStep("bash", "192.168.1.1 80 Connection refused"); got != "" {
		t.Fatalf("a refused connection means the host answered: class = %q", got)
	}
	if got := desktopMachineConditionForStep("navigate", "192.168.1.155 22 TIMEOUT"); got != "" {
		t.Fatalf("only a shell probe names the machine condition: class = %q", got)
	}
	if got := desktopMachineConditionForStep("bash", "8.8.8.8 53 ok"); got != "" {
		t.Fatalf("a public address is not the person's network: class = %q", got)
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
