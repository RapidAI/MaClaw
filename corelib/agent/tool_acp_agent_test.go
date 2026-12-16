package agent

import (
	"strings"
	"testing"
)

func TestACPAgentToolDescriptionAndTargetParam(t *testing.T) {
	desc := ACPAgentToolDescription()
	for _, want := range []string{
		"local_computer action=status",
		"acp_targets",
		"不要用 local_task",
		"working_dir",
		"先问用户",
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("acp_agent description missing %q: %s", want, desc)
		}
	}
	props := ACPAgentToolProperties()
	target, ok := props["target"].(map[string]string)
	if !ok || target["type"] != "string" || !strings.Contains(target["description"], "acp_targets") {
		t.Fatalf("acp_agent target property = %#v", props["target"])
	}
	if _, ok := props["working_dir"].(map[string]string); !ok {
		t.Fatalf("acp_agent working_dir property missing: %#v", props)
	}
	required := ACPAgentToolRequired()
	if len(required) != 1 || required[0] != "task" {
		t.Fatalf("acp_agent required = %#v, want only task", required)
	}
	if !strings.Contains(ACPAgentNotConfiguredMessage, "localrelay") {
		t.Fatalf("not-configured message = %q", ACPAgentNotConfiguredMessage)
	}
}
