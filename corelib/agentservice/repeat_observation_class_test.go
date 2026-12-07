package agentservice

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func TestRepeatClassHostSeparatesUnclassifiedFromChange(t *testing.T) {
	cb := &coreAgentCallbacks{runtimeTools: []agentruntime.ToolDefinition{
		{Name: "ssh"},
		{
			Name: "desktop",
			Observation: func(args map[string]any) bool {
				action, _ := args["action"].(string)
				return action == "navigate"
			},
			ChangesState: func(map[string]any) bool { return true },
		},
		{Name: "pdf", ChangesState: func(map[string]any) bool { return true }},
		{Name: "status", ChangesState: func(map[string]any) bool { return false }},
	}}

	if cb.IdenticalSuccessClassified("ssh", `{"command":"hostname"}`) || cb.IdenticalSuccessIsPollArgs("ssh", `{"command":"hostname"}`) {
		t.Fatal("ssh has no classifier, so it is not a look and not a classified change")
	}
	if cb.IdenticalSuccessClassified("ssh", `{`) {
		t.Fatal("arguments that do not parse do not invent a classifier")
	}
	if !cb.IdenticalSuccessClassified("desktop", `{"action":"publish"}`) || cb.IdenticalSuccessIsPollArgs("desktop", `{"action":"publish"}`) {
		t.Fatal("publish is a classified change even when ChangesState is also set")
	}
	if !cb.IdenticalSuccessIsPollArgs("desktop", `{"action":"navigate"}`) {
		t.Fatal("navigate only looks, and Observation wins over ChangesState")
	}
	if !cb.IdenticalSuccessClassified("pdf", `{}`) || cb.IdenticalSuccessIsPollArgs("pdf", `{}`) {
		t.Fatal("ChangesState true with no Observation is a classified change")
	}
	if !cb.IdenticalSuccessClassified("pdf", `{`) || cb.IdenticalSuccessIsPollArgs("pdf", `{`) {
		t.Fatal("a parse error on a classified tool stays a non-observation")
	}
	if !cb.IdenticalSuccessClassified("status", `{}`) || !cb.IdenticalSuccessIsPollArgs("status", `{}`) {
		t.Fatal("ChangesState false is a known read")
	}
	var none *coreAgentCallbacks
	if none.IdenticalSuccessClassified("ssh", "") || none.IdenticalSuccessIsPollArgs("ssh", "") {
		t.Fatal("a nil host has no classification")
	}
}
