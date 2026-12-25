package corelib

import "testing"

func TestGoogleInteractionsThinkingLevelClampsPerModel(t *testing.T) {
	cases := []struct {
		model  string
		mode   string
		effort string
		want   string
	}{
		// helium supports minimal..xhigh; off maps to the cheapest legal level.
		{"gemini-helium", "disabled", "", "minimal"},
		{"gemini-helium", "enabled", "minimal", "minimal"},
		{"gemini-helium", "enabled", "max", "xhigh"},
		{"gemini-helium", "enabled", "xhigh", "xhigh"},
		// hydrogen/neon support low..xhigh.
		{"gemini-4-hydrogen", "disabled", "", "low"},
		{"gemini-4-hydrogen", "enabled", "minimal", "low"},
		{"gemini-4-hydrogen", "enabled", "high", "high"},
		{"gemini-4-hydrogen", "enabled", "max", "xhigh"},
		{"gemini-4-neon", "disabled", "", "low"},
		{"gemini-4-neon", "enabled", "xhigh", "xhigh"},
		// carbon supports low..high (no xhigh).
		{"gemini-4-carbon", "disabled", "", "low"},
		{"gemini-4-carbon", "enabled", "xhigh", "high"},
		{"gemini-4-carbon", "enabled", "max", "high"},
		// flash-lite supports minimal..high.
		{"gemini-3.5-flash-lite", "disabled", "", "minimal"},
		{"gemini-3.5-flash-lite", "enabled", "minimal", "minimal"},
		{"gemini-3.5-flash-lite", "enabled", "xhigh", "high"},
		{"gemini-3.5-flash-lite", "enabled", "max", "high"},
		// Enabled with no effort defaults to medium; auto mode asks for the
		// cheapest legal level because Ultra models cannot turn thinking off.
		{"gemini-4-hydrogen", "enabled", "", "medium"},
		{"gemini-4-hydrogen", "", "", "low"},
		// An unknown effort keeps the default depth instead of falling to the
		// cheapest level; an explicit off still wins.
		{"gemini-4-hydrogen", "enabled", "turbo", "medium"},
		{"gemini-4-carbon", "", "turbo", "medium"},
		{"gemini-4-hydrogen", "disabled", "turbo", "low"},
	}
	for _, tc := range cases {
		cfg := MaclawLLMConfig{
			Model:           tc.model,
			ThinkingMode:    tc.mode,
			ReasoningEffort: tc.effort,
		}
		if got := GoogleInteractionsThinkingLevel(cfg); got != tc.want {
			t.Errorf("GoogleInteractionsThinkingLevel(%s mode=%q effort=%q) = %q, want %q", tc.model, tc.mode, tc.effort, got, tc.want)
		}
	}
}
