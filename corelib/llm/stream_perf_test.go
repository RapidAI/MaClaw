package llm

import (
	"bytes"
	"strings"
	"testing"
)

func TestLooksLikeBareJSONToolCallStreamPrefix_Cases(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"   ", true},
		{"  { \"tool\": \"bash\" }", true},
		{"\n[1,2,3]", true},
		{"`", true},
		{"```", true},
		{"```JS", true},
		{"```JSON\n{\"a\":1}", true},
		{"  ```json\n" + strings.Repeat("x", 50000), true},
		{"```python\nprint(1)", false},
		{"hello world", false},
	}
	for _, tc := range cases {
		if got := looksLikeBareJSONToolCallStreamPrefix(tc.in); got != tc.want {
			t.Errorf("looksLikeBareJSONToolCallStreamPrefix(%q) = %v, want %v", tc.in[:min(len(tc.in), 24)], got, tc.want)
		}
	}
}

func BenchmarkLooksLikeBareJSONToolCallStreamPrefix_LargeJSON(b *testing.B) {
	payload := "```json\n" + strings.Repeat(`{"key":"value","nested":[1,2,3]}`, 2000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !looksLikeBareJSONToolCallStreamPrefix(payload) {
			b.Fatal("expected true")
		}
	}
}

func BenchmarkParseSSEStreamPrefill_2000Chunks(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		sb.WriteString("data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n")
	}
	sb.WriteString("data: [DONE]\n\n")
	raw := []byte(sb.String())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := parseSSEStreamPrefill(bytes.NewReader(raw), func(string) {}, nil, nil, nil, false)
		if err != nil || len(resp.Choices) == 0 {
			b.Fatalf("unexpected err=%v resp=%v", err, resp)
		}
	}
}
