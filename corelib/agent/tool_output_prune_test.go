package agent

import (
	"strings"
	"testing"
)

func TestFoldOldToolOutputs_PreservesRecentGroupsAndReasoningContent(t *testing.T) {
	msgs := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "fix bug"},
	}
	for i := 0; i < 8; i++ {
		id := "call-" + string(rune('a'+i))
		msgs = append(msgs,
			map[string]interface{}{
				"role":              "assistant",
				"content":           "checking file",
				"reasoning_content": "deep reasoning chain",
				"tool_calls": []interface{}{
					map[string]interface{}{
						"id":   id,
						"type": "function",
						"function": map[string]interface{}{
							"name":      "read_file",
							"arguments": `{"path":"src/file.go"}`,
						},
					},
				},
			},
			map[string]interface{}{
				"role":         "tool",
				"tool_call_id": id,
				"content":      strings.Repeat("line of code\n", 200),
			},
		)
	}

	folded, changed := FoldOldToolOutputs(msgs, FoldToolOutputsOptions{KeepRecentGroups: 4, MinPayloadBytes: 512})
	if !changed {
		t.Fatal("expected old tool outputs to be folded")
	}

	// First 4 tool outputs should be folded, last 4 should stay verbatim.
	foldedCount := 0
	verbatimCount := 0
	for _, m := range folded {
		mm := m.(map[string]interface{})
		switch mm["role"] {
		case "assistant":
			if mm["reasoning_content"] != "deep reasoning chain" {
				t.Fatalf("reasoning_content must be preserved, got %v", mm["reasoning_content"])
			}
		case "tool":
			c := mm["content"].(string)
			if strings.HasPrefix(c, MicroCompactedToolPrefix) {
				foldedCount++
				if !strings.Contains(c, "path=src/file.go") {
					t.Fatalf("expected path metadata in stub, got %q", c)
				}
			} else if len(c) > 1000 {
				verbatimCount++
			}
		}
	}
	if foldedCount != 4 || verbatimCount != 4 {
		t.Fatalf("expected 4 folded and 4 verbatim tool outputs, got folded=%d verbatim=%d", foldedCount, verbatimCount)
	}

	// Idempotency check.
	folded2, changed2 := FoldOldToolOutputs(folded, FoldToolOutputsOptions{KeepRecentGroups: 4, MinPayloadBytes: 512})
	if changed2 || len(folded2) != len(folded) {
		t.Fatalf("expected FoldOldToolOutputs to be idempotent, changed2=%v", changed2)
	}
}

func TestFoldOldToolOutputs_BashKeepsTailAndHandle(t *testing.T) {
	msgs := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "run tests"},
		map[string]interface{}{
			"role": "assistant",
			"tool_calls": []interface{}{
				map[string]interface{}{
					"id":   "b1",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "bash",
						"arguments": `{"command":"go test ./..."}`,
					},
				},
			},
		},
		map[string]interface{}{
			"role":         "tool",
			"tool_call_id": "b1",
			"content":      strings.Repeat("ok pkg/a\n", 200) + "FAIL pkg/b: assertion failed\nexit status 1\n[tool_result_handle]\nid: h-bash-1\ntool: bash\n",
		},
		map[string]interface{}{"role": "assistant", "content": "next step"},
		map[string]interface{}{"role": "user", "content": "ok"},
		map[string]interface{}{"role": "assistant", "content": "final"},
	}

	folded, changed := FoldOldToolOutputs(msgs, FoldToolOutputsOptions{KeepRecentGroups: 2, MinPayloadBytes: 256})
	if !changed {
		t.Fatal("expected bash output to be folded")
	}
	toolContent := folded[3].(map[string]interface{})["content"].(string)
	if !strings.Contains(toolContent, "handle=h-bash-1") || !strings.Contains(toolContent, "FAIL pkg/b") {
		t.Fatalf("expected handle and error tail in bash stub, got %q", toolContent)
	}
}

func TestCheckpointConversation_Stage1DryRunDoesNotMutate(t *testing.T) {
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "inspect files"},
	}
	for i := 0; i < 12; i++ {
		id := "dry-" + string(rune('a'+i))
		conv = append(conv,
			map[string]interface{}{
				"role": "assistant",
				"tool_calls": []interface{}{
					map[string]interface{}{
						"id":   id,
						"type": "function",
						"function": map[string]interface{}{
							"name":      "read_file",
							"arguments": `{"path":"a.go"}`,
						},
					},
				},
			},
			map[string]interface{}{
				"role":         "tool",
				"tool_call_id": id,
				"content":      strings.Repeat("payload line\n", 400),
			},
		)
	}
	res := CheckpointConversation(conv, ContextCheckpointOptions{
		ContextLimit: 25_000,
		SessionKey:   "dry-run-stage1",
		Tools:        []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "read_tool_result"}}},
		DryRun:       true,
	})
	if res.Reason == "micro_compacted" {
		t.Fatalf("DryRun must not perform Stage 1 micro-compaction, got reason=%q", res.Reason)
	}
	for _, m := range res.Conversation {
		if mm, ok := m.(map[string]interface{}); ok && mm["role"] == "tool" {
			if strings.HasPrefix(mm["content"].(string), MicroCompactedToolPrefix) {
				t.Fatal("DryRun mutated tool output in place")
			}
		}
	}
}
