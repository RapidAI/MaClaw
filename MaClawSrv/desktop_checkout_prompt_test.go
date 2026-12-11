package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The payment step has one confirmation point: the checkout gate. The bot
// clicks the submit-order or pay control itself, that click is intercepted,
// and the person is asked to confirm with one structured question. A second,
// parallel payment script written by the bot only confuses the person, so
// the old wording ("except before submitting an order or paying") is gone.
func TestDesktopPromptRoutesPaymentThroughTheCheckoutGate(t *testing.T) {
	t.Setenv(desktopCDPEnv, "http://127.0.0.1:9222/")
	execute := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}},
	}
	prompt, err := desktopRuntimeModule{}.ContributePrompt(context.Background(), execute)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := desktopRuntimeModule{}.Tools(context.Background(), execute)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools %v %v", tools, err)
	}
	for name, text := range map[string]string{"prompt": prompt, "tool": tools[0].Description} {
		if !strings.Contains(text, "do not write your own payment message") {
			t.Fatalf("%s lets the bot write its own payment message: %s", name, text)
		}
		if !strings.Contains(text, "that click is intercepted and the person is asked to confirm") {
			t.Fatalf("%s does not route the payment click through the checkout gate: %s", name, text)
		}
		if strings.Contains(text, "except before submitting an order or paying") {
			t.Fatalf("%s still carries the removed checkout exception: %s", name, text)
		}
	}
}
