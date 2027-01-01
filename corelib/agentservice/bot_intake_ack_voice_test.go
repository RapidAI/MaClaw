package agentservice

import (
	"strings"
	"testing"
)

// The sentence the person reads comes out of the same call that decides the
// routing. The ack is therefore settled first, on its own terms: a routing
// label or a filing phrase would put the ticket system back in the chat.
func TestIntakeAckIsSettledBeforeTheRoutingFields(t *testing.T) {
	for _, tc := range []struct {
		name   string
		system string
	}{
		{"main", botIntakeSystemFor(false)},
		{"fallback", botIntakeFallbackSystemFor(false)},
	} {
		ack := strings.Index(tc.system, "- ack:")
		kind := strings.Index(tc.system, "- kind:")
		if ack < 0 || kind < 0 {
			t.Fatalf("the %s prompt is missing the ack or the kind field", tc.name)
		}
		if ack > kind {
			t.Fatalf("the %s prompt settles the routing before the sentence the person reads", tc.name)
		}
		if !strings.Contains(tc.system, "Settle this sentence before") {
			t.Fatalf("the %s prompt does not ask for the sentence to be settled first:\n%s", tc.name, tc.system)
		}
		instr := strings.Index(tc.system, "- instruction:")
		if instr < 0 || instr > ack {
			t.Fatalf("the %s prompt must resolve instruction before ack so brief contextual replies are grounded in the work order", tc.name)
		}
	}
}

// The two prompts carry one rule, not two copies of it: the wording lives
// in botIntakeNoRoutingVoice, so the main and the late prompt cannot drift.
func TestIntakePromptsShareTheRoutingVoiceRule(t *testing.T) {
	if !strings.Contains(botIntakeSystem, botIntakeNoRoutingVoice) {
		t.Fatal("the main prompt does not carry the shared routing rule")
	}
	if !strings.Contains(botIntakeFallbackSystem, botIntakeNoRoutingVoice) {
		t.Fatal("the late prompt does not carry the shared routing rule")
	}
}

// A routing voice is a label on the message. The person never asked for a
// label; they asked for the work.
func TestIntakeAckNeverTalksAboutTheRouting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		system string
	}{
		{"main", botIntakeSystemFor(false)},
		{"fallback", botIntakeFallbackSystemFor(false)},
	} {
		for _, want := range []string{
			"Do not talk about the routing",
			"put the message's category on display",
			"已受理",
			"including picking it back up, is not a label",
		} {
			if !strings.Contains(tc.system, want) {
				t.Fatalf("the %s prompt lacks %q:\n%s", tc.name, want, tc.system)
			}
		}
		// The earlier wording banned "a continuation" as a category name,
		// which read as a ban on saying you are continuing: exactly what a
		// continue reply has to say.
		if strings.Contains(tc.system, "no category names") {
			t.Fatalf("the %s prompt still reads as a ban on continuing:\n%s", tc.name, tc.system)
		}
	}
}
