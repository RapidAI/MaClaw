package mcp

import (
	"encoding/json"
	"testing"
)

func TestToolsFromListResultKeepsReadOnlyHint(t *testing.T) {
	tools := ToolsFromListResult(json.RawMessage(`{"tools":[
		{"name":"write","description":"changes","annotations":{"readOnlyHint":false}},
		{"name":"read","annotations":{"readOnly":true}},
		{"name":"plain","description":"unspecified"}
	]}`))
	if len(tools) != 3 {
		t.Fatalf("tools %#v", tools)
	}
	if tools[0].ReadOnly == nil || *tools[0].ReadOnly {
		t.Fatalf("write %#v", tools[0].ReadOnly)
	}
	if tools[1].ReadOnly == nil || !*tools[1].ReadOnly {
		t.Fatalf("read %#v", tools[1].ReadOnly)
	}
	if tools[2].ReadOnly != nil {
		t.Fatalf("plain %#v", tools[2].ReadOnly)
	}
	both := ToolsFromListResult(json.RawMessage(`{"tools":[{"name":"both","annotations":{"readOnlyHint":false,"readOnly":true}}]}`))
	if len(both) != 1 || both[0].ReadOnly == nil || *both[0].ReadOnly {
		t.Fatalf("hint should win %#v", both)
	}
}
