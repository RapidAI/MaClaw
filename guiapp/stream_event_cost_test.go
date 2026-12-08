package guiapp

import (
	"encoding/json"
	"testing"
)

// BenchmarkAIAssistantStreamEventMarshal measures the cost of one raw
// assistant stream event becoming a JSON payload. Every token of a live turn
// pays this on the backend before it crosses the Wails event bus.
func BenchmarkAIAssistantStreamEventMarshal(b *testing.B) {
	ev := AIAssistantStreamEvent{
		RequestID:  "1f0c7a1e-8d3b-4c2a-9f11-77a5c0d9e421",
		Text:       "这是一段正在流式输出的助手回复文本，用来模拟真实的 token 增量内容。",
		SessionKey: "desktop-user:D:/projects/aicoder",
		DisplayText: "帮我看看这个仓库的性能问题",
		Sequence:   128,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		payload, err := json.Marshal(ev)
		if err != nil {
			b.Fatal(err)
		}
		if len(payload) == 0 {
			b.Fatal("empty payload")
		}
	}
}
