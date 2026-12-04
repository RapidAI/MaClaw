package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestHubBotReplyIsPersonFacingNotHelperCard(t *testing.T) {
	hub := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: agentservice.Instance{Metadata: map[string]string{"hub_bot": "1"}}}}
	if strings.Contains(desktopReplyLead(hub)+desktopReplyCard(hub), "three conclusion lines") {
		t.Fatal("hub bot turn got the GUI helper card format")
	}
	gui := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{}}
	if !strings.Contains(desktopReplyLead(gui), "three conclusion lines") {
		t.Fatal("GUI helper lost its card format")
	}
}

func TestRoomWakeLeadRequiresSayInTheRoom(t *testing.T) {
	room := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{
		Instance: agentservice.Instance{Metadata: map[string]string{"hub_bot": "1"}},
		Message:  agentservice.Message{Metadata: map[string]string{"bot_wake": "1", "bot_room": "1"}},
	}}
	lead := desktopReplyLead(room)
	if !strings.Contains(lead, "action=say") || strings.Contains(lead, "do not repeat, summarize, or acknowledge") || strings.Contains(lead, "is shown to the person") {
		t.Fatalf("room lead = %q", lead)
	}
	if closer := desktopRoomPromptCloser(room); !strings.Contains(closer, "action=say") || strings.Contains(closer, "is shown to the person") {
		t.Fatalf("room closer = %q", closer)
	}
	hint := desktopRoomSpeechHint(room)
	if strings.Contains(hint, "the final result is your final reply") || strings.Contains(hint, "never say") || !strings.Contains(hint, "action=say") {
		t.Fatalf("room speech hint = %q", hint)
	}
	wake := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{
		Instance: agentservice.Instance{Metadata: map[string]string{"hub_bot": "1"}},
		Message:  agentservice.Message{Metadata: map[string]string{"bot_wake": "1"}},
	}}
	if !strings.Contains(desktopReplyLead(wake), "do not repeat, summarize, or acknowledge") || !strings.Contains(desktopReplyLead(wake), "is shown to the person") {
		t.Fatal("teammate wake lost its lead")
	}
	if desktopRoomPromptCloser(wake) != "" || strings.Contains(desktopRoomSpeechHint(wake), "group-room turn") {
		t.Fatal("teammate wake picked up the room closer")
	}
	if !strings.Contains(desktopRoomSpeechHint(wake), "never say") {
		t.Fatal("teammate wake lost the assignment silence rule")
	}
	t.Setenv(desktopCDPEnv, "http://127.0.0.1:9/")
	tools, err := desktopRuntimeModule{}.Tools(context.Background(), room)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools %d %v", len(tools), err)
	}
	if i := strings.Index(strings.ToLower(tools[0].Description), "never say"); i >= 0 {
		t.Fatalf("room tool description still tells the model never to say: %q", snippetAround(tools[0].Description, i))
	}
	prompt, err := desktopRuntimeModule{}.ContributePrompt(context.Background(), room)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "action=say") {
		t.Fatal("room system prompt lost action=say")
	}
	if i := strings.Index(strings.ToLower(prompt), "never say"); i >= 0 {
		t.Fatalf("room system prompt still tells the model never to say: %q", snippetAround(prompt, i))
	}
}

func snippetAround(text string, at int) string {
	start := at - 90
	if start < 0 {
		start = 0
	}
	end := at + 90
	if end > len(text) {
		end = len(text)
	}
	return text[start:end]
}
