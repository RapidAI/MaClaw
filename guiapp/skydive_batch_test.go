package guiapp

import (
	"sync/atomic"
	"testing"
)

func skydiveScrollCall(dy int) skydiveToolCall {
	return skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": dy}}
}

func TestSkydiveCommitBatchScrolls(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "scrolled" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	n, firstOK, _ := skydiveCommitBatch(beat, []skydiveToolCall{skydiveScrollCall(3), skydiveScrollCall(3), skydiveScrollCall(3)})
	if !firstOK || n != 3 || dispatched.Load() != 3 {
		t.Fatalf("batch: firstOK=%v n=%d dispatched=%d, want true/3/3", firstOK, n, dispatched.Load())
	}
}

func TestSkydiveCommitBatchStopsAtClick(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "done" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	calls := []skydiveToolCall{
		skydiveScrollCall(3),
		{Tool: "computer_click", Args: map[string]interface{}{"x": 1, "y": 2}},
		skydiveScrollCall(3),
	}
	n, firstOK, _ := skydiveCommitBatch(beat, calls)
	if !firstOK || n != 1 || dispatched.Load() != 1 {
		t.Fatalf("batch: firstOK=%v n=%d dispatched=%d, want true/1/1 (stop at click)", firstOK, n, dispatched.Load())
	}
}

func TestSkydiveCommitBatchOffCommitsOne(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_BATCH", "off")
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "scrolled" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	n, firstOK, _ := skydiveCommitBatch(beat, []skydiveToolCall{skydiveScrollCall(3), skydiveScrollCall(3)})
	if !firstOK || n != 1 || dispatched.Load() != 1 {
		t.Fatalf("batch off: firstOK=%v n=%d dispatched=%d, want true/1/1", firstOK, n, dispatched.Load())
	}
}

func TestSkydiveCommitBatchRespectsMax(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_BATCH_MAX", "2")
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "scrolled" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	n, _, _ := skydiveCommitBatch(beat, []skydiveToolCall{skydiveScrollCall(3), skydiveScrollCall(3), skydiveScrollCall(3), skydiveScrollCall(3)})
	if n != 2 || dispatched.Load() != 2 {
		t.Fatalf("batch max: n=%d dispatched=%d, want 2/2", n, dispatched.Load())
	}
}

func TestSkydiveBatchableTable(t *testing.T) {
	for _, tool := range []string{"computer_scroll", "computer_key", "computer_type"} {
		if !skydiveBatchable(skydiveToolCall{Tool: tool}) {
			t.Errorf("%s should be batchable", tool)
		}
	}
	for _, tool := range []string{"computer_click", "computer_focus", "computer_drag", "computer_select", "none", ""} {
		if skydiveBatchable(skydiveToolCall{Tool: tool}) {
			t.Errorf("%s should not be batchable", tool)
		}
	}
}
