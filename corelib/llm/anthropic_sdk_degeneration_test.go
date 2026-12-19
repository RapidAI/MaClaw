package llm

import "testing"

func TestEmitAnthropicSDKDeltasGuardsWithoutCallbacks(t *testing.T) {
	contentGuard := newStreamDegenerationGuard()
	reasoningGuard := newStreamDegenerationGuard()
	textEvent := `{"type":"content_block_delta","delta":{"type":"text_delta","text":"重复片段。"}}`
	halted := false
	for i := 0; i < 200; i++ {
		if emitAnthropicSDKDeltas(textEvent, nil, nil, contentGuard, reasoningGuard) {
			halted = true
			break
		}
	}
	if !halted || !contentGuard.Halted() {
		t.Fatal("content guard did not halt a callback-free stream")
	}

	reasoningGuard = newStreamDegenerationGuard()
	thinkingEvent := `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"反复思考。"}}`
	halted = false
	for i := 0; i < 200; i++ {
		if emitAnthropicSDKDeltas(thinkingEvent, nil, nil, contentGuard, reasoningGuard) {
			halted = true
			break
		}
	}
	if !halted || !reasoningGuard.Halted() {
		t.Fatal("reasoning guard did not halt a callback-free stream")
	}
}
