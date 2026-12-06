package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

// The person may have computers on different networks, and an address
// learned on one of them is unreachable from another. The bot asks which of
// their computers can reach the address before it opens a tunnel there.
func TestLocalComputerFindHostNamesTheOwningComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	var mu sync.Mutex
	var probed []string
	localRelayPost = func(_ context.Context, body map[string]any) (localRelayReply, error) {
		op, _ := body["op"].(string)
		machine, _ := body["machine"].(string)
		mu.Lock()
		if op == "reach_check" {
			probed = append(probed, machine)
		}
		mu.Unlock()
		switch op {
		case "status":
			return localRelayReply{OK: true, Online: true, Machines: []string{"m_new", "m_old"}}, nil
		case "reach_check":
			if machine == "m_new" {
				return localRelayReply{OK: true, Machine: machine, Addr: "192.168.1.155:22"}, nil
			}
			return localRelayReply{OK: false, Code: "failed", Error: "this computer could not connect to 192.168.1.155 (192.168.1.155:22): i/o timeout"}, nil
		}
		return localRelayReply{OK: true}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_new"), localRelayToolName, map[string]any{
		"action": "find_host", "host": "192.168.1.155", "port": 22,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "machine=m_new") {
		t.Fatalf("the result does not tell the bot to name the computer that reaches the address: %q", text)
	}
	if !strings.Contains(text, "m_old: CANNOT REACH") {
		t.Fatalf("the result does not say that the other computer cannot reach it: %q", text)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(probed) != 2 {
		t.Fatalf("probed %v, want every online computer", probed)
	}
}

// A computer that did not answer is not a computer that cannot reach the
// address. The bot must not be told a conclusion the probe never proved.
func TestLocalComputerFindHostDoesNotClaimTheUnanswered(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	localRelayPost = func(_ context.Context, body map[string]any) (localRelayReply, error) {
		op, _ := body["op"].(string)
		machine, _ := body["machine"].(string)
		switch op {
		case "status":
			return localRelayReply{OK: true, Online: true, Machines: []string{"m_sleepy", "m_away"}}, nil
		case "reach_check":
			if machine == "m_sleepy" {
				// The probe ran out of time: nobody said anything.
				return localRelayReply{}, context.DeadlineExceeded
			}
			return localRelayReply{OK: false, Code: "offline", Error: "the MaClaw app on that computer is not connected right now"}, nil
		}
		return localRelayReply{OK: true}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_sleepy"), localRelayToolName, map[string]any{
		"action": "find_host", "host": "192.168.1.155", "port": 22,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "cannot reach it") {
		t.Fatalf("the result claims a computer cannot reach the address, which nobody proved: %q", text)
	}
	if !strings.Contains(text, "m_sleepy: UNKNOWN") {
		t.Fatalf("the result does not say that the computer did not answer: %q", text)
	}
	if !strings.Contains(text, "the computer did not answer in time") {
		t.Fatalf("the result does not say why the probe learned nothing: %q", text)
	}
	if !strings.Contains(text, "m_away: UNKNOWN") {
		t.Fatalf("the result does not say that the other computer is offline: %q", text)
	}
	if !strings.Contains(text, "the app on that computer is not connected right now") {
		t.Fatalf("the result does not say that the other computer is offline: %q", text)
	}
	if !strings.Contains(text, "No computer said it can reach it") {
		t.Fatalf("the summary does not tell the bot that no computer claimed the address: %q", text)
	}
}

// A result that is JSON stays JSON: the computer that answered is a field
// of it, not a line of text after it.
func TestLocalRelayAnnotateMachineKeepsJSONReadable(t *testing.T) {
	out := localRelayAnnotateMachine(`{"run_id":"r_1","status":"ok"}`, "m_abc")
	var obj map[string]any
	if err := json.Unmarshal([]byte(out), &obj); err != nil {
		t.Fatalf("the annotated result is no longer JSON: %v (%q)", err, out)
	}
	if obj["answered_by_machine"] != "m_abc" {
		t.Fatalf("the annotated result does not name the computer: %#v", obj)
	}
	if obj["run_id"] != "r_1" {
		t.Fatalf("the annotated result lost its own fields: %#v", obj)
	}
	plain := localRelayAnnotateMachine("the computer answered", "m_abc")
	if !strings.Contains(plain, "m_abc") {
		t.Fatalf("a plain text result does not name the computer: %q", plain)
	}
}

// A computer the caller named is the only one asked: the caller already
// said which computer it means.
func TestLocalComputerFindHostAsksOnlyTheNamedComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	var mu sync.Mutex
	var probed []string
	localRelayPost = func(_ context.Context, body map[string]any) (localRelayReply, error) {
		op, _ := body["op"].(string)
		machine, _ := body["machine"].(string)
		mu.Lock()
		if op == "reach_check" {
			probed = append(probed, machine)
		}
		mu.Unlock()
		switch op {
		case "status":
			return localRelayReply{OK: true, Online: true, Machines: []string{"m_new", "m_old"}}, nil
		case "reach_check":
			return localRelayReply{OK: true, Machine: machine, Addr: "192.168.1.155:22"}, nil
		}
		return localRelayReply{OK: true}, nil
	}

	if _, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_new"), localRelayToolName, map[string]any{
		"action": "find_host", "host": "192.168.1.155", "port": 22, "machine": "m_old",
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(probed) != 1 || probed[0] != "m_old" {
		t.Fatalf("probed %v, want only the named computer", probed)
	}
}

// A probe that never reached the computer learned nothing: the server could
// not talk to Hub, or Hub answered with something unreadable. That is not
// the same as the address being unreachable.
func TestLocalComputerFindHostDoesNotClaimATransportFailure(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	localRelayPost = func(_ context.Context, body map[string]any) (localRelayReply, error) {
		op, _ := body["op"].(string)
		if op == "status" {
			return localRelayReply{OK: true, Online: true, Machines: []string{"m_a"}}, nil
		}
		return localRelayReply{}, errors.New("Hub is unreachable: dial tcp 10.0.0.1:443: connectex: connection refused")
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_a"), localRelayToolName, map[string]any{
		"action": "find_host", "host": "192.168.1.155", "port": 22,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "cannot reach it") {
		t.Fatalf("the result claims a computer cannot reach the address after a transport failure: %q", text)
	}
	if !strings.Contains(text, "the probe never reached the computer") {
		t.Fatalf("the result does not say that the probe never reached the computer: %q", text)
	}
}

// A JSON array has no field to put the computer in, and a line of text
// after it would make it unreadable. The result stays JSON.
func TestLocalRelayAnnotateMachineKeepsAJSONArrayReadable(t *testing.T) {
	out := localRelayAnnotateMachine(`[{"run_id":"r_1"}]`, "m_abc")
	trimmed := strings.TrimSpace(out)
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		t.Fatalf("the annotated array is no longer JSON: %q", out)
	}
	if strings.Contains(out, "answered by") {
		t.Fatalf("a line of text was appended to a JSON array: %q", out)
	}
}

// A task result can carry a 64-bit id, and the annotation must not round it
// on the way through.
func TestLocalRelayAnnotateMachineKeepsBigNumbers(t *testing.T) {
	out := localRelayAnnotateMachine(`{"task_id":9007199254740993,"done":true}`, "m_abc")
	if !strings.Contains(out, "9007199254740993") {
		t.Fatalf("the annotated result rounded the id: %q", out)
	}
}

// One computer answered and one did not. The answer is about the computer
// that answered; the other one has a third state, and the summary has to
// name it, or the bot reads "one computer can reach it" as "the other one
// cannot".
func TestLocalComputerFindHostKeepsTheUnansweredApartFromTheOwner(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	localRelayPost = func(_ context.Context, body map[string]any) (localRelayReply, error) {
		op, _ := body["op"].(string)
		machine, _ := body["machine"].(string)
		switch op {
		case "status":
			return localRelayReply{OK: true, Online: true, Machines: []string{"m_here", "m_away"}}, nil
		case "reach_check":
			if machine == "m_here" {
				return localRelayReply{OK: true, Machine: machine, Addr: "192.168.1.155:22"}, nil
			}
			return localRelayReply{OK: false, Code: "offline", Error: "the MaClaw app on that computer is not connected right now"}, nil
		}
		return localRelayReply{OK: true}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", "m_here"), localRelayToolName, map[string]any{
		"action": "find_host", "host": "192.168.1.155", "port": 22,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "m_here: CAN REACH") {
		t.Fatalf("the result does not say that the computer that answered can reach the address: %q", text)
	}
	if !strings.Contains(text, "machine=m_here") {
		t.Fatalf("the result does not tell the bot to name the computer that reaches the address: %q", text)
	}
	if !strings.Contains(text, "m_away: UNKNOWN") {
		t.Fatalf("the result does not keep the computer that did not answer apart: %q", text)
	}
	if !strings.Contains(text, "report m_away as UNKNOWN") {
		t.Fatalf("the summary does not tell the bot how to report the computer that did not answer: %q", text)
	}
	if strings.Contains(text, "m_away: CANNOT REACH") {
		t.Fatalf("the result claims the computer that did not answer cannot reach the address: %q", text)
	}
}
