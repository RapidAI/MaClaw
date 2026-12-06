package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// localRelayCapture remembers what one relay call carried.
type localRelayCapture struct {
	machine string
	body    map[string]any
}

// localRelayCapturePost answers every relay call and records the machine it
// carried. The answering computer is the one that was asked, unless the
// reply names another.
func localRelayCapturePost(capture *localRelayCapture, text string) func(context.Context, map[string]any) (localRelayReply, error) {
	return func(_ context.Context, body map[string]any) (localRelayReply, error) {
		capture.body = body
		capture.machine, _ = body["machine"].(string)
		return localRelayReply{OK: true, Online: true, Machine: capture.machine, Text: text, Summary: &localrelay.Summary{OS: "windows"}}, nil
	}
}

// Every local tool answers on the computer the person is talking from. That
// computer holds the library they mean and sits on the network they mean;
// another computer of the same account would answer in its place.
func TestLocalToolsAnswerOnTheSenderComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	const sender = "m_47f5d71d0cb9b98a"
	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{name: "knowledge", tool: localKnowledgeToolName, args: map[string]any{"query": "q"}},
		{name: "task", tool: localTaskToolName, args: map[string]any{"tool": "list_models"}},
		{name: "data_ask", tool: localDataAskToolName, args: map[string]any{"question": "q"}},
		{name: "computer", tool: localRelayToolName, args: map[string]any{"action": "status"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture := &localRelayCapture{}
			localRelayPost = localRelayCapturePost(capture, `{"ok":true,"query":"q","count":0,"results":[]}`)
			if _, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", sender), tc.tool, tc.args); err != nil {
				t.Fatal(err)
			}
			if capture.machine != sender {
				t.Fatalf("relay body machine = %q, want the sender %q", capture.machine, sender)
			}
		})
	}
}

// An explicit machine= names another of the person's computers: the one
// that sits on the network with the machine the bot needs.
func TestLocalToolsHonourAnExplicitMachine(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	const (
		sender = "m_47f5d71d0cb9b98a"
		named  = "m_bbbdab4208867267"
	)
	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{name: "knowledge", tool: localKnowledgeToolName, args: map[string]any{"query": "q", "machine": named}},
		{name: "task", tool: localTaskToolName, args: map[string]any{"tool": "list_models", "machine": named}},
		{name: "data_ask", tool: localDataAskToolName, args: map[string]any{"question": "q", "machine": named}},
		{name: "computer", tool: localRelayToolName, args: map[string]any{"action": "status", "machine": named}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture := &localRelayCapture{}
			localRelayPost = localRelayCapturePost(capture, `{"ok":true,"query":"q","count":0,"results":[]}`)
			if _, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", sender), tc.tool, tc.args); err != nil {
				t.Fatal(err)
			}
			if capture.machine != named {
				t.Fatalf("relay body machine = %q, want the named %q", capture.machine, named)
			}
		})
	}
}

// The knowledge answer names the computer it came from: the person may have
// several, on different networks.
func TestLocalKnowledgeSearchNamesTheAnsweringComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	const machine = "m_47f5d71d0cb9b98a"
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Online: true, Machine: machine, Text: `{"ok":true,"query":"q","count":0,"results":[]}`}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", machine), localKnowledgeToolName, map[string]any{
		"query": "q",
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		LocalMachine string `json:"local_machine"`
		Guidance     string `json:"guidance"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.LocalMachine != machine {
		t.Fatalf("local_machine = %q, want %q", payload.LocalMachine, machine)
	}
	if !strings.Contains(payload.Guidance, machine) {
		t.Fatalf("guidance = %q", payload.Guidance)
	}
}

// The local_computer result names the computer that did the work: a
// tunnel opened on one LAN is not the same as a tunnel opened on another.
func TestLocalComputerResultNamesTheAnsweringComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	const machine = "m_47f5d71d0cb9b98a"
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Online: true, Machine: machine, Summary: &localrelay.Summary{OS: "windows"}}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", machine), localRelayToolName, map[string]any{
		"action": "status",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, machine) {
		t.Fatalf("result does not name the answering computer: %q", text)
	}
}

// The task result names the computer that answered it.
func TestLocalTaskResultNamesTheAnsweringComputer(t *testing.T) {
	prevPost := localRelayPost
	t.Cleanup(func() { localRelayPost = prevPost })

	const machine = "m_47f5d71d0cb9b98a"
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Online: true, Machine: machine, Text: "task started"}, nil
	}

	text, err := (localRelayModule{}).InvokeTool(context.Background(), localKnowledgeTurn("execute", machine), localTaskToolName, map[string]any{
		"tool": "list_models",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, machine) {
		t.Fatalf("result does not name the answering computer: %q", text)
	}
}
