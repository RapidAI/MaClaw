package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

func checkpointReaderTool() map[string]interface{} {
	return tooldef.BuildToolDef("read_tool_result", "read", map[string]interface{}{"type": "object"})
}

func TestCheckpointConversationIsLosslessAndPreservesGroups(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "system policy"}}
	for i := 0; i < 8; i++ {
		id := "tc" + string(rune('a'+i))
		conversation = append(conversation,
			map[string]string{"role": "user", "content": "user constraint " + strings.Repeat("x", 500)},
			map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}}},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("result ", 400)},
		)
	}
	root := t.TempDir()
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 5000,
		SessionKey:   "owner-a",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   6,
		Root:         root,
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("checkpoint not applied: %+v", result)
	}
	if result.AfterTokens >= result.BeforeTokens {
		t.Fatalf("checkpoint did not save tokens: %+v", result)
	}
	if !strings.Contains(result.Conversation[1].(map[string]string)["content"], "[tool_result_handle]") {
		t.Fatal("checkpoint omitted lossless handle")
	}
	if MsgRole(result.Conversation[1]) != "user" {
		t.Fatalf("checkpoint role = %q, want user to avoid creating a second system prompt", MsgRole(result.Conversation[1]))
	}
	// context_checkpoint 的 spill 在落盘时被强制 AES-256-GCM 加密
	// （toolresult.isEncryptedToolResult），必须经 toolresult.Read 解密读取，
	// 直接读原始字节会得到密文。
	stored, err := toolresult.Read(toolresult.ReadOptions{
		ID:         result.Handle.ID,
		SessionKey: "owner-a",
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	var dropped []interface{}
	if err := json.Unmarshal([]byte(stored.Content), &dropped); err != nil || len(dropped) != result.DroppedCount {
		t.Fatalf("stored dropped messages invalid: err=%v count=%d want=%d", err, len(dropped), result.DroppedCount)
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestCheckpointConversationFailsClosedWithoutReaderOrWritableStore(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	for i := 0; i < 20; i++ {
		conversation = append(conversation, map[string]string{"role": "user", "content": strings.Repeat("payload", 200)})
	}
	withoutReader := CheckpointConversation(conversation, ContextCheckpointOptions{ContextLimit: 4000, Tools: nil, KeepGroups: 2})
	if withoutReader.Applied || len(withoutReader.Conversation) != len(conversation) {
		t.Fatalf("checkpoint changed conversation without reader: %+v", withoutReader)
	}
	rootFile := t.TempDir() + "/occupied"
	if err := os.WriteFile(rootFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	failedStore := CheckpointConversation(conversation, ContextCheckpointOptions{ContextLimit: 4000, Tools: []map[string]interface{}{checkpointReaderTool()}, KeepGroups: 2, Root: rootFile})
	if failedStore.Applied || len(failedStore.Conversation) != len(conversation) {
		t.Fatalf("checkpoint changed conversation after spill failure: %+v", failedStore)
	}
}

func TestCheckpointConversationKeepsOpaqueMultimodalContentInContext(t *testing.T) {
	root := t.TempDir()
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	conversation = append(conversation, map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": strings.Repeat("inspect ", 1000)},
			map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,AAA"}},
		},
	})
	for i := 0; i < 20; i++ {
		conversation = append(conversation, map[string]string{"role": "user", "content": strings.Repeat("payload ", 200)})
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 4000,
		SessionKey:   "owner-image",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   2,
		Root:         root,
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("text around an image must still checkpoint, got %+v", result)
	}
	foundImage := false
	for _, message := range result.Conversation {
		mm, ok := message.(map[string]interface{})
		if !ok {
			continue
		}
		blocks, ok := mm["content"].([]interface{})
		if !ok {
			continue
		}
		for _, block := range blocks {
			bm, ok := block.(map[string]interface{})
			if !ok {
				continue
			}
			if kind, _ := bm["type"].(string); kind == "image_url" {
				foundImage = true
			}
		}
	}
	if !foundImage {
		t.Fatal("image was removed from the inline conversation")
	}
	stored, err := toolresult.Read(toolresult.ReadOptions{
		ID:         result.Handle.ID,
		SessionKey: "owner-image",
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored.Content, "payload ") {
		t.Fatal("spilled checkpoint lost the text around the image")
	}
	if strings.Contains(stored.Content, "image_url") {
		t.Fatal("image was spilled instead of staying inline")
	}
}

func TestCheckpointConversationSpillsMismatchedToolIDsInThePrefix(t *testing.T) {
	root := t.TempDir()
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	conversation = append(conversation,
		map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []interface{}{
			map[string]interface{}{"id": "declared", "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}},
		}},
		map[string]interface{}{"role": "tool", "tool_call_id": "different", "content": strings.Repeat("result ", 700)},
	)
	for i := 0; i < 15; i++ {
		conversation = append(conversation, map[string]string{"role": "user", "content": strings.Repeat("payload ", 200)})
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 4000,
		SessionKey:   "owner-a",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   2,
		Root:         root,
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("a mismatched pair in the prefix must still checkpoint, got %+v", result)
	}
	for _, message := range result.Conversation {
		if MsgRole(message) == "tool" {
			t.Fatalf("broken tool pair stayed inline: %#v", message)
		}
	}
	stored, err := toolresult.Read(toolresult.ReadOptions{
		ID:         result.Handle.ID,
		SessionKey: "owner-a",
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored.Content, "different") {
		t.Fatal("spilled checkpoint dropped the mismatched tool id")
	}
}

func TestCheckpointConversationSpillsMismatchedToolIDsInTheKeptTail(t *testing.T) {
	root := t.TempDir()
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	for i := 0; i < 8; i++ {
		conversation = append(conversation, map[string]string{"role": "user", "content": strings.Repeat("payload ", 400)})
	}
	conversation = append(conversation, map[string]string{"role": "user", "content": "CURRENT_QUESTION"})
	conversation = append(conversation,
		map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []interface{}{
			map[string]interface{}{"id": "declared", "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}},
		}},
		map[string]interface{}{"role": "tool", "tool_call_id": "different", "content": "result"},
	)
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 4000,
		SessionKey:   "owner-kept-mismatch",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   4,
		Root:         root,
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("a mismatched pair in the kept tail must be spilled, got %+v", result)
	}
	for _, message := range result.Conversation {
		if MsgRole(message) == "tool" {
			t.Fatalf("broken tool pair stayed inline: %#v", message)
		}
	}
	stored, err := toolresult.Read(toolresult.ReadOptions{
		ID:         result.Handle.ID,
		SessionKey: "owner-kept-mismatch",
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored.Content, "different") || !strings.Contains(stored.Content, "payload ") {
		t.Fatal("spilled checkpoint dropped the broken pair or the valid prefix")
	}
	foundQuestion := false
	for _, message := range result.Conversation {
		_, content := ExtractRoleContent(message)
		if strings.Contains(content, "CURRENT_QUESTION") {
			foundQuestion = true
		}
	}
	if !foundQuestion {
		t.Fatal("the valid message beside the broken pair left the inline conversation")
	}
}

func TestCheckpointConversationPreservesNestedToolResultHandle(t *testing.T) {
	root := t.TempDir()
	const owner = "owner-nested"
	original := "exact nested tool output\n" + strings.Repeat("detail ", 700)
	projection, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:   "bash",
		SessionKey: owner,
		Content:    original,
		Limit:      700,
		Root:       root,
		ForceSpill: true,
	})
	if err != nil || projection.Handle == nil {
		t.Fatalf("project nested tool result: handle=%#v err=%v", projection.Handle, err)
	}

	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
		map[string]string{"role": "user", "content": "retain every exact tool detail"},
	}
	for i := 0; i < 6; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("old requirement %d %s", i, strings.Repeat("constraint ", 180)),
		})
	}
	conversation = append(conversation,
		map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []interface{}{
			map[string]interface{}{"id": "nested-call", "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}},
		}},
		map[string]interface{}{"role": "tool", "tool_call_id": "nested-call", "content": projection.Preview},
	)
	for i := 0; i < 8; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("later progress %d %s", i, strings.Repeat("payload ", 120)),
		})
	}

	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 4000,
		SessionKey:   owner,
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   8,
		Root:         root,
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("checkpoint not applied: %+v", result)
	}
	checkpoint := result.Conversation[1].(map[string]string)["content"]
	if !strings.Contains(checkpoint, "older_lossless_tool_handles:") || !strings.Contains(checkpoint, projection.Handle.ID) {
		t.Fatalf("checkpoint preview omitted nested handle %q:\n%s", projection.Handle.ID, checkpoint)
	}

	stored, err := toolresult.Read(toolresult.ReadOptions{
		ID:         result.Handle.ID,
		SessionKey: owner,
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Truncated || !strings.Contains(stored.Content, "[tool_result_handle]") || !strings.Contains(stored.Content, projection.Handle.ID) {
		t.Fatalf("stored checkpoint did not preserve complete nested footer: %+v", stored)
	}
	nested, err := toolresult.Read(toolresult.ReadOptions{
		ID:         projection.Handle.ID,
		SessionKey: owner,
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil || nested.Truncated || nested.Content != original {
		t.Fatalf("nested handle is not exactly readable: err=%v truncated=%v content_match=%v", err, nested.Truncated, nested.Content == original)
	}
}

func TestCheckpointConversationCanRepeatWithoutNestingCheckpointAsUserGoal(t *testing.T) {
	root := t.TempDir()
	const owner = "owner-repeat"
	conversation := []interface{}{map[string]string{"role": "system", "content": "system policy"}}
	for i := 0; i < 18; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("original goal %d %s", i, strings.Repeat("约束🙂 ", 120)),
		})
	}
	opts := ContextCheckpointOptions{
		ContextLimit: 4000,
		SessionKey:   owner,
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   3,
		Root:         root,
	}
	first := CheckpointConversation(conversation, opts)
	if !first.Applied || first.Handle == nil {
		t.Fatalf("first checkpoint not applied: %+v", first)
	}
	if quiet := CheckpointConversation(first.Conversation, opts); quiet.Applied {
		t.Fatal("a checkpoint that already left headroom was immediately rewritten")
	}
	secondInput := append([]interface{}{}, first.Conversation...)
	for i := 0; i < 12; i++ {
		secondInput = append(secondInput, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("new progress %d %s", i, strings.Repeat("payload ", 180)),
		})
	}
	second := CheckpointConversation(secondInput, opts)
	if !second.Applied || second.Handle == nil {
		t.Fatalf("second checkpoint not applied: %+v", second)
	}
	preview, ok := second.Conversation[1].(map[string]string)
	if !ok {
		t.Fatalf("second checkpoint type=%T", second.Conversation[1])
	}
	if strings.Contains(preview["content"], "- [context_checkpoint]") {
		t.Fatalf("prior checkpoint was nested as a user goal:\n%s", preview["content"])
	}
	if !strings.Contains(preview["content"], first.Handle.ID) {
		t.Fatalf("prior lossless checkpoint handle %q not retained:\n%s", first.Handle.ID, preview["content"])
	}
	secondStored, err := toolresult.Read(toolresult.ReadOptions{ID: second.Handle.ID, SessionKey: owner, Root: root, Limit: toolresult.MaxReadLimit})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(secondStored.Content, "context_checkpoint_ref") || !strings.Contains(secondStored.Content, first.Handle.ID) {
		t.Fatalf("second checkpoint did not preserve the prior handle by reference:\n%s", secondStored.Content)
	}
	if strings.Contains(secondStored.Content, "[context_checkpoint]\ndropped_messages:") {
		t.Fatalf("second checkpoint nested the complete prior preview:\n%s", secondStored.Content)
	}
	for _, handle := range []*toolresult.Handle{first.Handle, second.Handle} {
		page, err := toolresult.Read(toolresult.ReadOptions{ID: handle.ID, SessionKey: owner, Root: root, Limit: toolresult.MaxReadLimit})
		if err != nil || page.Content == "" {
			t.Fatalf("checkpoint %q is not readable: err=%v", handle.ID, err)
		}
	}
	assertNoOrphanedCheckpointToolMessages(t, second.Conversation)
}

func TestCompactCheckpointTextPreservesUTF8AndLimit(t *testing.T) {
	content := strings.Repeat("甲🙂乙", 100)
	for _, limit := range []int{1, 2, 3, 4, 7, 31, 128} {
		got := compactCheckpointText(content, limit)
		if !utf8.ValidString(got) {
			t.Fatalf("limit=%d returned invalid UTF-8: %x", limit, []byte(got))
		}
		if len(got) > limit {
			t.Fatalf("limit=%d returned %d bytes", limit, len(got))
		}
	}
}

func TestCheckpointConversationDryRunDoesNotPersistOrFlush(t *testing.T) {
	root := t.TempDir()
	conversation := []interface{}{map[string]string{"role": "system", "content": "system policy"}}
	for i := 0; i < 20; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("goal %d %s", i, strings.Repeat("payload ", 160)),
		})
	}
	flushes := 0
	before := CurrentContextCheckpointStats()
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 4000,
		SessionKey:   "owner-shadow",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   3,
		Root:         root,
		DryRun:       true,
		BeforeCompress: func() error {
			flushes++
			return nil
		},
	})
	if result.Applied || !result.WouldApply || result.Handle != nil || result.Reason != "dry_run" {
		t.Fatalf("unexpected dry-run result: %+v", result)
	}
	if flushes != 0 {
		t.Fatalf("dry run flushed durable memory %d times", flushes)
	}
	if len(result.Conversation) != len(conversation) {
		t.Fatalf("dry run changed conversation: before=%d after=%d", len(conversation), len(result.Conversation))
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("dry run persisted %d entries", len(entries))
	}
	after := CurrentContextCheckpointStats()
	if after.ShadowEvaluated != before.ShadowEvaluated+1 || after.ShadowEligible != before.ShadowEligible+1 {
		t.Fatalf("shadow telemetry did not advance: before=%+v after=%+v", before, after)
	}
}

func TestCheckpointConversationNoSavingsRemovesUnexposedHandle(t *testing.T) {
	root := t.TempDir()
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
		map[string]string{"role": "user", "content": strings.Repeat("a", 100)},
		map[string]string{"role": "assistant", "content": strings.Repeat("b", 100)},
		map[string]string{"role": "user", "content": strings.Repeat("c", 100)},
		map[string]string{"role": "assistant", "content": strings.Repeat("d", 20000)},
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 4000,
		ThresholdPct: 1,
		SessionKey:   "owner-no-savings",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   1,
		PreviewLimit: 4096,
		Root:         root,
	})
	if result.Applied || result.Reason != "no_savings" || result.Handle != nil {
		t.Fatalf("unexpected result: %+v", result)
	}
	var files int
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		// 加密 spill 会在 store root 创建持久的密钥文件（toolresult .store.key），
		// 它是存储设施而非孤儿 handle，不计入。
		if err == nil && !entry.IsDir() && filepath.Base(path) != ".store.key" {
			files++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if files != 0 {
		t.Fatalf("no-savings fallback left %d orphan handles", files)
	}
}

func TestCheckpointConversationKeepsFittingTail(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	for i := 0; i < 20; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("old %d %s", i, strings.Repeat("x", 2000)),
		})
	}
	for i := 0; i < 4; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("recent %d", i),
		})
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 8000,
		SessionKey:   "owner-tail",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   4,
		Root:         t.TempDir(),
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("a fitting recent window must still checkpoint the prefix, got %+v", result)
	}
	// system + checkpoint preview + the four recent groups.
	if len(result.Conversation) != 6 {
		t.Fatalf("inline len = %d, want 6 (prefix should be the handle, not extra groups)", len(result.Conversation))
	}
	for i := 0; i < 4; i++ {
		_, content := ExtractRoleContent(result.Conversation[2+i])
		want := fmt.Sprintf("recent %d", i)
		if content != want {
			t.Fatalf("inline message %d = %q, want %q", i, content, want)
		}
	}
}

func TestCheckpointMessageTokenEstimateStaysNearJSON(t *testing.T) {
	msgs := []interface{}{
		map[string]interface{}{
			"role":    "tool",
			"content": strings.Repeat("payload ", 5000),
			"tool_calls": []interface{}{map[string]interface{}{
				"id": "call-1",
				"function": map[string]interface{}{
					"name":      "bash",
					"arguments": strings.Repeat("echo ", 2000),
				},
			}},
		},
		map[string]interface{}{
			"role":    "assistant",
			"content": strings.Repeat("note ", 1000),
			"tool_calls": []llm.ToolCall{{
				ID:   "call-2",
				Type: "function",
				Function: llm.ToolCallFunction{
					Name:      "bash",
					Arguments: strings.Repeat("echo ", 2000),
				},
			}},
		},
	}
	for i, msg := range msgs {
		got := estimateCheckpointMessageTokens(msg)
		want := EstimateConversationTokens([]interface{}{msg})
		if got < want/2 || got > want*2 {
			t.Fatalf("message %d length estimate %d is too far from the json estimate %d", i, got, want)
		}
	}
}

func TestCheckpointConversationShrinksFewHugeGroups(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	for i := 0; i < 4; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": strings.Repeat("archived source ", 2000),
		})
	}
	conversation = append(conversation, map[string]string{"role": "user", "content": "CURRENT"})
	root := t.TempDir()
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 8000,
		SessionKey:   "owner-shrink",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         root,
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("a handful of over-budget groups must checkpoint, got %+v", result)
	}
	if result.AfterTokens >= result.BeforeTokens {
		t.Fatalf("shrink did not save tokens: %+v", result)
	}
	last, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || last["content"] != "CURRENT" {
		t.Fatalf("current turn was not kept inline: %#v", result.Conversation[len(result.Conversation)-1])
	}
	stored, err := toolresult.Read(toolresult.ReadOptions{
		ID:         result.Handle.ID,
		SessionKey: "owner-shrink",
		Root:       root,
		Limit:      toolresult.MaxReadLimit,
	})
	if err != nil || !strings.Contains(stored.Content, "archived source") {
		t.Fatalf("dropped source was not stored: err=%v truncated=%v", err, stored.Truncated)
	}
}

func TestCheckpointConversationKeepsFittingWindowInline(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	for i := 0; i < 3; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": strings.Repeat("x", 4500),
		})
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 8000,
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         t.TempDir(),
	})
	if result.Applied || (result.Reason != "protected_window" && result.Reason != "below_threshold") {
		t.Fatalf("a window that fits the budget must stay inline, got %+v", result)
	}
}

func TestCheckpointConversationKeepsFittingManyGroupsInline(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "sys"}}
	for i := 0; i < 15; i++ {
		conversation = append(conversation, map[string]string{
			"role":    "user",
			"content": strings.Repeat("x", 800),
		})
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 8000,
		SessionKey:   "owner-many-fit",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		KeepGroups:   4,
		Root:         t.TempDir(),
	})
	if result.Applied || (result.Reason != "protected_window" && result.Reason != "below_threshold") {
		t.Fatalf("a transcript inside the budget must stay inline even with more groups than the keep window, got %+v", result)
	}
	if len(result.Conversation) != len(conversation) {
		t.Fatalf("inline len = %d, want %d", len(result.Conversation), len(conversation))
	}
}

func TestCheckpointKeepCountLeavesHeadroom(t *testing.T) {
	costs := []int{300, 300, 300, 300, 300, 300, 300, 300, 300, 300, 300, 300}
	// At 80% of a 4000-token budget, system+preview consumes 600,
	// leaving room for 11 groups rather than the full 12-group window.
	if got := checkpointKeepCount(100, costs, 12, 4000, 1500, 6000); got != 11 {
		t.Fatalf("keep count = %d, want 11 groups with subsequent-round headroom", got)
	}
}

func TestCheckpointConversationCapsLargeContextWindowWorkingHistory(t *testing.T) {
	// Simulate an 800K-context model (EffectiveContextTokens = 640K) whose
	// long SSH/tool deployment loop has accumulated ~70K tokens of history.
	// Structured auto-compaction must fire well before 50% of 640K (320K) and
	// shrink the conversation down to a lean working tail.
	conversation := []interface{}{
		map[string]string{"role": "system", "content": strings.Repeat("system policy ", 400)},
	}
	for i := 0; i < 42; i++ {
		id := fmt.Sprintf("ssh_%d", i)
		conversation = append(conversation,
			map[string]string{"role": "user", "content": fmt.Sprintf("deploy step %d on 192.168.1.201", i)},
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("Checking cluster node step %d.", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "ssh_exec", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("node log output line ", 400)},
		)
	}
	root := t.TempDir()
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-800k",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         root,
	})
	if !result.Applied && result.Reason != "micro_compacted" {
		t.Fatalf("expected proactive compaction on 800K window, got applied=%v reason=%q before=%d", result.Applied, result.Reason, result.BeforeTokens)
	}
	if result.BeforeTokens < DefaultMicroCompactTriggerTokenCap {
		t.Fatalf("test fixture too small: before=%d", result.BeforeTokens)
	}
	if result.AfterTokens >= result.BeforeTokens/2 {
		t.Fatalf("compaction did not substantially shrink large-window history: before=%d after=%d", result.BeforeTokens, result.AfterTokens)
	}
	if result.Applied {
		if preview, ok := result.Conversation[1].(map[string]string); !ok || !strings.Contains(preview["content"], "tools_called: ssh_exec×") {
			t.Fatalf("structured checkpoint missing tools_called summary: %#v", result.Conversation[1])
		}
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestCompressionHookWithCheckpointTriggersProactivelyOn800KWindow(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{ContextLength: 800_000}
	root := t.TempDir()
	hook := NewCompressionHook(func() corelib.MaclawLLMConfig { return cfg }, nil)
	hook.Checkpoint = &ContextCheckpointOptions{
		SessionKey: "owner-hook-800k",
		Tools:      []map[string]interface{}{checkpointReaderTool()},
		Root:       root,
	}

	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
	}
	for i := 0; i < 42; i++ {
		id := fmt.Sprintf("call_%d", i)
		conversation = append(conversation,
			map[string]string{"role": "user", "content": fmt.Sprintf("step %d", i)},
			map[string]interface{}{
				"role":       "assistant",
				"content":    "",
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("command output line ", 400)},
		)
	}
	before := EstimateConversationTokens(conversation)
	if before < defaultCheckpointTriggerTokenCap || before >= cfg.EffectiveContextTokens()/2 {
		t.Fatalf("fixture tokens = %d, want in [%d, %d)", before, defaultCheckpointTriggerTokenCap, cfg.EffectiveContextTokens()/2)
	}
	out := hook.TransformConversation(conversation)
	if out == nil {
		t.Fatalf("CompressionHook did not compact proactively on 800K window (before=%d)", before)
	}
	if after := EstimateConversationTokens(out); after >= before/2 {
		t.Fatalf("CompressionHook did not shrink conversation enough: before=%d after=%d", before, after)
	}
	assertNoOrphanedCheckpointToolMessages(t, out)
}

func TestCheckpointConversationPreservesLargeCurrentUserInputWhileCompactingOldHistory(t *testing.T) {
	// Simulate an 800K-context model with older tool history (~35K tokens) plus
	// a huge current user input document (~60K tokens). Old history must be
	// compacted into a structured checkpoint while the current user input stays
	// 100% intact inline.
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
	}
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("old_%d", i)
		conversation = append(conversation,
			map[string]string{"role": "user", "content": fmt.Sprintf("old question %d", i)},
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("old answer %d", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("old tool output ", 500)},
		)
	}
	largeInput := "LARGE_USER_DOCUMENT_HEAD " + strings.Repeat("important document paragraph ", 6000) + " LARGE_USER_DOCUMENT_TAIL"
	conversation = append(conversation, map[string]string{"role": "user", "content": largeInput})

	root := t.TempDir()
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-large-input",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         root,
	})
	if !result.Applied && result.Reason != "micro_compacted" {
		t.Fatalf("expected old history to compact around large user input, got applied=%v reason=%q", result.Applied, result.Reason)
	}
	last, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || !strings.Contains(last["content"], "LARGE_USER_DOCUMENT_HEAD") || !strings.Contains(last["content"], "LARGE_USER_DOCUMENT_TAIL") {
		t.Fatalf("large current user input was not preserved intact")
	}
	if result.AfterTokens >= result.BeforeTokens {
		t.Fatalf("expected token reduction from compacting old history: before=%d after=%d", result.BeforeTokens, result.AfterTokens)
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestCheckpointConversationKeepsLargeCurrentUserInputAcrossMidTurnToolRounds(t *testing.T) {
	// End-to-end multi-round lifecycle for a large user input on an 800K window:
	//   Round 0: huge user document stays inline while older turns compact
	//   Round 1: 1 small tool round does NOT evict the current user document
	//   Next turn: once the user sends a new prompt, the old huge document compacts
	largeInput := "CURRENT_DOC_START " + strings.Repeat("detailed specification paragraph ", 10000) + " CURRENT_DOC_END"
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
	}
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("pre_%d", i)
		conversation = append(conversation,
			map[string]string{"role": "user", "content": fmt.Sprintf("prior task %d", i)},
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("prior work %d", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("old log line ", 500)},
		)
	}
	conversation = append(conversation, map[string]string{"role": "user", "content": largeInput})

	root := t.TempDir()
	opts := ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-midturn-doc",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         root,
	}

	// Round 0: old history compacts, large user document stays intact.
	r0 := CheckpointConversation(conversation, opts)
	if !r0.Applied && r0.Reason != "micro_compacted" {
		t.Fatalf("round 0 did not compact old history: %+v", r0)
	}

	// Round 1: model runs one small tool call in the same turn.
	round1 := append([]interface{}{}, r0.Conversation...)
	round1 = append(round1,
		map[string]interface{}{
			"role":       "assistant",
			"content":    "",
			"tool_calls": []interface{}{map[string]interface{}{"id": "mid_1", "type": "function", "function": map[string]interface{}{"name": "read_file", "arguments": "{}"}}},
		},
		map[string]interface{}{"role": "tool", "tool_call_id": "mid_1", "content": "small verification result"},
	)
	r1 := CheckpointConversation(round1, opts)
	if r1.Applied {
		t.Fatalf("round 1 must not evict current user input after a tiny tool call: reason=%q before=%d after=%d", r1.Reason, r1.BeforeTokens, r1.AfterTokens)
	}

	// Next turn: user sends a new follow-up message; old huge document is now
	// previous-turn history and must compact away cleanly.
	nextTurn := append([]interface{}{}, round1...)
	nextTurn = append(nextTurn,
		map[string]string{"role": "assistant", "content": "Finished analyzing the specification."},
		map[string]string{"role": "user", "content": "Now start the next task."},
	)
	rNext := CheckpointConversation(nextTurn, opts)
	if !rNext.Applied {
		t.Fatalf("next turn did not compact previous turn's large document: %+v", rNext)
	}
	if rNext.AfterTokens >= rNext.BeforeTokens/2 {
		t.Fatalf("next turn did not substantially drop previous large document: before=%d after=%d", rNext.BeforeTokens, rNext.AfterTokens)
	}
	last, ok := rNext.Conversation[len(rNext.Conversation)-1].(map[string]string)
	if !ok || last["content"] != "Now start the next task." {
		t.Fatalf("new user prompt not preserved: %#v", rNext.Conversation[len(rNext.Conversation)-1])
	}
	assertNoOrphanedCheckpointToolMessages(t, rNext.Conversation)
}

func TestCheckpointConversationCompactsMidTurnToolBloatWhileKeepingLargeUserDoc(t *testing.T) {
	largeDoc := "USER_SPEC_BEGIN " + strings.Repeat("spec requirement detail ", 5500) + " USER_SPEC_END"
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
		map[string]string{"role": "user", "content": largeDoc},
	}
	// First check: CompressionHook returns nil (no-op) when only the current
	// large user doc exists with no compactable old history.
	cfg := corelib.MaclawLLMConfig{ContextLength: 800_000}
	root := t.TempDir()
	hook := NewCompressionHook(func() corelib.MaclawLLMConfig { return cfg }, nil)
	hook.Checkpoint = &ContextCheckpointOptions{
		SessionKey: "owner-midturn-bloat",
		Tools:      []map[string]interface{}{checkpointReaderTool()},
		Root:       root,
	}
	if got := hook.TransformConversation(conversation); got != nil {
		t.Fatalf("expected nil no-op when only large current user doc is present, got len=%d", len(got))
	}

	// Now pile up 25 heavy mid-turn tool rounds after the user doc.
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("mt_%d", i)
		conversation = append(conversation,
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("Inspecting node %d.", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "ssh_exec", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("cluster output line ", 400)},
		)
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-midturn-bloat",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         root,
	})
	if !result.Applied && result.Reason != "micro_compacted" {
		t.Fatalf("expected mid-turn tool bloat to compact: %+v", result)
	}
	// User doc must stay inline intact, AND older mid-turn tool rounds must be compacted.
	foundDoc := false
	for _, msg := range result.Conversation {
		_, content := ExtractRoleContent(msg)
		if strings.Contains(content, "USER_SPEC_BEGIN") && strings.Contains(content, "USER_SPEC_END") {
			foundDoc = true
			break
		}
	}
	if !foundDoc {
		t.Fatal("large current user doc was dropped during mid-turn tool compaction")
	}
	if result.Applied && result.DroppedCount < 10 {
		t.Fatalf("expected older mid-turn tool rounds to be compacted, dropped=%d", result.DroppedCount)
	}
	if result.Reason == "micro_compacted" && result.AfterTokens >= result.BeforeTokens {
		t.Fatalf("expected micro-compaction to shrink mid-turn tool bloat: before=%d after=%d", result.BeforeTokens, result.AfterTokens)
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestLatestRealUserCheckpointGroupSkipsSyntheticMessages(t *testing.T) {
	tail := []interface{}{
		map[string]string{"role": "user", "content": "real user request"},
		map[string]string{"role": "assistant", "content": "working"},
		map[string]string{"role": "user", "content": "[上下文恢复] 之前的对话因长度限制被压缩"},
		map[string]string{"role": "user", "content": "[context_checkpoint]\ndropped_messages: 10"},
	}
	groups, inlineOK := buildCheckpointGroups(tail)
	if got := latestRealUserCheckpointGroup(tail, groups, inlineOK); got != 0 {
		t.Fatalf("latestRealUserCheckpointGroup = %d, want 0 (skip synthetic compaction messages)", got)
	}

	// Multimodal user turn (image block + caption) is recognized directly as the
	// newest real user turn rather than falling back to Turn 1.
	tailMultimodal := append(append([]interface{}{}, tail...),
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,AAAA"}},
			},
		},
	)
	mmGroups, mmInline := buildCheckpointGroups(tailMultimodal)
	if got := latestRealUserCheckpointGroup(tailMultimodal, mmGroups, mmInline); got != len(mmGroups)-1 {
		t.Fatalf("multimodal latestRealUserCheckpointGroup = %d, want %d", got, len(mmGroups)-1)
	}
}

func TestCheckpointHandoffAllKeepsLargeCurrentUserInputOn800KWindow(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	largeDoc := "HANDOFF_SPEC_HEAD " + strings.Repeat("architecture requirement line ", 5500) + " HANDOFF_SPEC_TAIL"
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
		map[string]string{"role": "user", "content": largeDoc},
	}
	for i := 0; i < 35; i++ {
		id := fmt.Sprintf("ho_%d", i)
		conversation = append(conversation,
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("Working step %d.", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("step output line ", 400)},
		)
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-handoff-800k",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         t.TempDir(),
	})
	if !result.Applied && result.Reason != "micro_compacted" {
		t.Fatalf("expected handoff-all compaction on 800K window: %+v", result)
	}
	foundDoc := false
	for _, msg := range result.Conversation {
		_, content := ExtractRoleContent(msg)
		if strings.Contains(content, "HANDOFF_SPEC_HEAD") && strings.Contains(content, "HANDOFF_SPEC_TAIL") {
			foundDoc = true
			break
		}
	}
	if !foundDoc {
		t.Fatal("handoff-all mode evicted large current user document mid-turn")
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestCheckpointMidTurnSplitDropPlacesPreviewAfterPinnedUser(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	// Turn 1: earlier conversation that will be evicted.
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
		map[string]string{"role": "user", "content": "turn 1 initial request"},
		map[string]string{"role": "assistant", "content": strings.Repeat("turn 1 analysis output ", 800)},
	}
	// Turn 2: current turn with a large user spec document + many tool rounds
	// with non-prunable custom tool outputs so Stage 2 split-drop triggers.
	largeDoc := "TURN2_PINNED_HEAD " + strings.Repeat("deployment topology constraint ", 4500) + " TURN2_PINNED_TAIL"
	conversation = append(conversation, map[string]string{"role": "user", "content": largeDoc})
	for i := 0; i < 42; i++ {
		id := fmt.Sprintf("split_%d", i)
		conversation = append(conversation,
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("Step %d executing.", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "custom_deploy_probe", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("cluster log output ", 400)},
		)
	}

	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-split-drop",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         t.TempDir(),
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("expected split-drop compaction to apply: %+v", result)
	}
	if len(result.Conversation) < 4 {
		t.Fatalf("unexpected short conversation: %d", len(result.Conversation))
	}
	// [system, pinnedUser(Turn 2), user([context_checkpoint]), recent tool rounds...]
	_, msg1 := ExtractRoleContent(result.Conversation[1])
	_, msg2 := ExtractRoleContent(result.Conversation[2])
	if !strings.Contains(msg1, "TURN2_PINNED_HEAD") || !strings.Contains(msg1, "TURN2_PINNED_TAIL") {
		t.Fatalf("expected pinned current user doc at index 1 for chronological & KV-cache stability, got: %.120q", msg1)
	}
	if !strings.HasPrefix(strings.TrimSpace(msg2), "[context_checkpoint]") {
		t.Fatalf("expected [context_checkpoint] immediately after pinned user at index 2, got: %.120q", msg2)
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestCheckpointPreInputOnlyTriggerCompacts15KOldHistoryWithoutDeadBand(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	// Pre-turn history is ~15K tokens (inside the old [12K..21.6K] dead band),
	// and the new user message brings a ~42K document pushing BeforeTokens > 48K.
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "system policy"},
		map[string]string{"role": "user", "content": "old turn 1 question"},
		map[string]string{"role": "assistant", "content": strings.Repeat("old turn 1 detailed output ", 2600)},
		map[string]string{"role": "user", "content": "NEW_DOC_START " + strings.Repeat("incoming user document payload ", 11000) + " NEW_DOC_END"},
	}
	result := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 640_000,
		SessionKey:   "owner-preinput-15k",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         t.TempDir(),
	})
	if !result.Applied || result.Handle == nil {
		t.Fatalf("expected ~15K pre-turn history to compact behind large new user input, got: %+v", result)
	}
	if result.DroppedCount != 2 {
		t.Fatalf("expected 2 old turn-1 messages dropped, got %d", result.DroppedCount)
	}
	// [system, user([context_checkpoint]), user(NEW_DOC)]
	_, lastContent := ExtractRoleContent(result.Conversation[len(result.Conversation)-1])
	if !strings.Contains(lastContent, "NEW_DOC_START") || !strings.Contains(lastContent, "NEW_DOC_END") {
		t.Fatalf("large new user doc was not preserved intact: %.120q", lastContent)
	}
	assertNoOrphanedCheckpointToolMessages(t, result.Conversation)
}

func TestBuildContextCheckpointPreviewFiltersSyntheticUsersAndPreservesRecoveryHandle(t *testing.T) {
	dropped := []interface{}{
		map[string]string{"role": "user", "content": "Deploy DeepSeek 4.1 Flash"},
		map[string]string{"role": "user", "content": "[Recover 阶段] 请先检查失败原因"},
		map[string]string{"role": "user", "content": "[上下文恢复] 早期历史已压缩\n\n" + toolresult.HandleFooterMarker + "\ntool: context_checkpoint\nid: 20261215T000000_context_checkpoint_prev123\n"},
		map[string]string{"role": "user", "content": "[用户补充] 仅使用 201 和 202 两台机器"},
	}
	preview := buildContextCheckpointPreview(dropped)
	if !strings.Contains(preview, "Deploy DeepSeek 4.1 Flash") {
		t.Fatalf("missing real user goal in preview:\n%s", preview)
	}
	if !strings.Contains(preview, "[用户补充] 仅使用 201 和 202 两台机器") {
		t.Fatalf("missing user supplement in preview:\n%s", preview)
	}
	if strings.Contains(preview, "[Recover 阶段]") || strings.Contains(preview, "[上下文恢复]") {
		t.Fatalf("synthetic harness/recovery user message leaked into preview goals:\n%s", preview)
	}
	if !strings.Contains(preview, "tool=context_checkpoint id=20261215T000000_context_checkpoint_prev123") {
		t.Fatalf("recovery handle footer was not carried forward into older_lossless_tool_handles:\n%s", preview)
	}
}

func TestFoldHandoffUserDoesNotMutateCallerMessageMaps(t *testing.T) {
	origUser := map[string]interface{}{"role": "user", "content": "original user prompt"}
	origMemo := map[string]string{"role": "user", "content": handoffOpen + "\ntask: prior work\n" + handoffClose}
	msgs := []interface{}{
		map[string]string{"role": "system", "content": "sys"},
		origMemo,
		origUser,
	}
	folded := FoldHandoffUser(msgs, 1, nil)
	if len(folded) != 2 {
		t.Fatalf("expected 2 messages after fold, got %d", len(folded))
	}
	if origUser["content"] != "original user prompt" {
		t.Fatalf("FoldHandoffUser mutated caller map in place: %q", origUser["content"])
	}
	_, foldedText := ExtractRoleContent(folded[1])
	if !strings.Contains(foldedText, "original user prompt") || !strings.Contains(foldedText, handoffOpen) {
		t.Fatalf("folded message missing expected content: %q", foldedText)
	}
}

func assertNoOrphanedCheckpointToolMessages(t *testing.T, conversation []interface{}) {
	t.Helper()
	for i := 0; i < len(conversation); i++ {
		msg := conversation[i]
		if MsgRole(msg) == "tool" {
			t.Fatalf("orphaned tool at %d: %#v", i, msg)
		}
		if MsgRole(msg) != "assistant" || !MsgHasToolCalls(msg) {
			continue
		}
		declared := checkpointToolCallIDs(t, msg)
		actual := make(map[string]int, len(declared))
		j := i + 1
		for ; j < len(conversation) && MsgRole(conversation[j]) == "tool"; j++ {
			toolMessage, ok := conversation[j].(map[string]interface{})
			if !ok {
				t.Fatalf("tool result at %d has unexpected type %T", j, conversation[j])
			}
			id, _ := toolMessage["tool_call_id"].(string)
			if id == "" {
				t.Fatalf("tool result at %d has no tool_call_id: %#v", j, toolMessage)
			}
			actual[id]++
		}
		if len(declared) != len(actual) {
			t.Fatalf("assistant tool IDs and result IDs differ at %d: declared=%v actual=%v", i, declared, actual)
		}
		for id, count := range declared {
			if count != 1 || actual[id] != 1 {
				t.Fatalf("tool ID %q pairing mismatch at %d: declared=%d actual=%d", id, i, count, actual[id])
			}
		}
		i = j - 1
	}
}

func checkpointToolCallIDs(t *testing.T, msg interface{}) map[string]int {
	t.Helper()
	mm, ok := msg.(map[string]interface{})
	if !ok {
		t.Fatalf("assistant tool-call message has unexpected type %T", msg)
	}
	calls, ok := mm["tool_calls"].([]interface{})
	if !ok || len(calls) == 0 {
		t.Fatalf("assistant has invalid tool_calls: %#v", mm["tool_calls"])
	}
	ids := make(map[string]int, len(calls))
	for _, call := range calls {
		cm, ok := call.(map[string]interface{})
		if !ok {
			t.Fatalf("tool call has unexpected type %T", call)
		}
		id, _ := cm["id"].(string)
		if id == "" {
			t.Fatalf("tool call has no id: %#v", cm)
		}
		ids[id]++
	}
	return ids
}

func TestCheckpointConversationReportsSystemTokens(t *testing.T) {
	sysContent := strings.Repeat("system prompt directive ", 200)
	conversation := []interface{}{
		map[string]string{"role": "system", "content": sysContent},
		map[string]string{"role": "user", "content": "first question " + strings.Repeat("a", 8000)},
		map[string]string{"role": "assistant", "content": "first answer " + strings.Repeat("b", 8000)},
		map[string]string{"role": "user", "content": "latest question"},
	}
	res := CheckpointConversation(conversation, ContextCheckpointOptions{
		ContextLimit: 5000,
		SessionKey:   "sys-tokens-test",
		Tools:        []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "read_tool_result"}}},
		Root:         t.TempDir(),
	})
	wantSys := estimateCheckpointMessageTokens(conversation[0])
	if res.SystemTokens != wantSys || res.SystemTokens <= 0 {
		t.Fatalf("SystemTokens=%d, want %d", res.SystemTokens, wantSys)
	}
	if !res.Applied {
		t.Fatalf("expected checkpoint to apply, got reason=%q", res.Reason)
	}
}

func TestCheckpointMediumWindowLeavesHysteresisHeadroomNoThrash(t *testing.T) {
	// Reproduces Bot 2 (hub.mypapers.top, 2026-12-25): a medium-window model
	// (budget ~67.4K, 50% trigger ~33.7K, system ~11.5K) used to land at ~32.5K
	// after every checkpoint (<1K below the 33.7K trigger) because fitBudget
	// was min(budget*80%, system+20K+preview) ≈ 33.1K. Every subsequent tool
	// call immediately re-triggered another mid-loop checkpoint, busting prompt
	// caches and causing an amnesia loop.
	sysContent := strings.Repeat("system instruction block ", 1850) // ~11.5K tokens
	conversation := []interface{}{
		map[string]string{"role": "system", "content": sysContent},
		map[string]string{"role": "user", "content": "fetch 42 papers and write a detailed review PDF"},
	}
	for i := 0; i < 42; i++ {
		id := fmt.Sprintf("step_%d", i)
		conversation = append(conversation,
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("Reading paper batch %d.", i),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "desktop", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("paper abstract and findings ", 130)},
		)
	}
	opts := ContextCheckpointOptions{
		ContextLimit: 80_000,
		ToolsTokens:  12_600, // budget = 67,400 -> 50% trigger = 33,700
		SessionKey:   "medium-window-hysteresis",
		Tools:        []map[string]interface{}{checkpointReaderTool()},
		Root:         t.TempDir(),
	}
	res := CheckpointConversation(conversation, opts)
	if !res.Applied {
		t.Fatalf("expected initial checkpoint to apply: %+v", res)
	}
	trigger := (opts.ContextLimit - opts.ToolsTokens) * defaultCheckpointThresholdPct / 100
	headroom := trigger - res.AfterTokens
	if headroom < 6_000 {
		t.Fatalf("insufficient hysteresis headroom after medium-window checkpoint: trigger=%d after=%d headroom=%d (want >=6000)",
			trigger, res.AfterTokens, headroom)
	}
	// Four consecutive ~1.2K-token tool rounds must NOT immediately re-trigger
	// compaction.
	cur := res.Conversation
	for r := 0; r < 4; r++ {
		id := fmt.Sprintf("post_%d", r)
		cur = append(cur,
			map[string]interface{}{
				"role":       "assistant",
				"content":    fmt.Sprintf("Next step %d", r),
				"tool_calls": []interface{}{map[string]interface{}{"id": id, "type": "function", "function": map[string]interface{}{"name": "desktop", "arguments": "{}"}}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": strings.Repeat("tool output data ", 150)},
		)
		next := CheckpointConversation(cur, opts)
		if next.Applied {
			t.Fatalf("round %d re-triggered checkpoint immediately (thrashing): before=%d after=%d trigger=%d",
				r, next.BeforeTokens, next.AfterTokens, trigger)
		}
	}
	assertNoOrphanedCheckpointToolMessages(t, cur)
}
