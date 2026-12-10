package agent

import (
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// The tool-surface receipt compares the sealed manifest policy with the
// policy observed on the wire. A conservative upstream (CodeGen) drops a
// non-explicit tool_choice, so a manifest that sealed "auto" for such a
// request rejected every desktop finish step before a byte was sent and the
// turn retried forever.
func TestSealedInvocationPolicyMatchesTheConservativeProviderWire(t *testing.T) {
	cases := []struct {
		name string
		cfg  corelib.MaclawLLMConfig
		host ToolSurfaceInvocationPolicy
	}{
		{
			name: "codegen flash desktop finish",
			cfg:  corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "vendor/deepseek-v4-flash"},
			host: ToolSurfaceInvocationPolicy{
				Envelope:          ToolSurfaceEnvelopeOpenAIChat,
				ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "desktop"},
				ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false},
			},
		},
		{
			name: "codegen flash required choice",
			cfg:  corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "vendor/deepseek-v4-flash"},
			host: ToolSurfaceInvocationPolicy{
				Envelope:          ToolSurfaceEnvelopeOpenAIChat,
				ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceRequired},
				ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false},
			},
		},
		{
			name: "codegen model with an explicit named choice",
			cfg:  corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "vendor/qwen3-max"},
			host: ToolSurfaceInvocationPolicy{
				Envelope:          ToolSurfaceEnvelopeOpenAIChat,
				ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "desktop"},
				ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false},
			},
		},
		{
			name: "ordinary provider with a flash checkpoint",
			cfg:  corelib.MaclawLLMConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-v4-flash"},
			host: ToolSurfaceInvocationPolicy{
				Envelope:          ToolSurfaceEnvelopeOpenAIChat,
				ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "desktop"},
				ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false},
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			sealed := projectWireInvocationPolicy(testCase.cfg, testCase.host)
			choice, parallel := toolSurfacePolicyRequestOptions(sealed)
			_, body, err := llm.BuildOpenAIChatRequestData(testCase.cfg,
				[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
				llm.OpenAIChatRequestOptions{
					Stream:                  false,
					ExplicitToolReplacement: true,
					Tools: []map[string]interface{}{{
						"type":     "function",
						"function": map[string]interface{}{"name": "desktop", "parameters": map[string]interface{}{"type": "object"}},
					}},
					ToolChoice:        choice,
					ParallelToolCalls: parallel,
				})
			if err != nil {
				t.Fatalf("BuildOpenAIChatRequestData: %v", err)
			}
			var payload map[string]interface{}
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			observed, err := toolSurfaceInvocationPolicyFromPayload(payload, ToolSurfaceEnvelopeOpenAIChat)
			if err != nil {
				t.Fatalf("observe policy: %v", err)
			}
			if observed != sealed {
				t.Fatalf("sealed %#v but the wire observed %#v", sealed, observed)
			}
		})
	}
}
