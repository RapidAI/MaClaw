package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestApplyExposedModelsPropagatesContextAndMaxOutputLimits(t *testing.T) {
	p := corelib.MaclawLLMProvider{
		ID:           "agentshare:as_1",
		Name:         "AgentShare - Bob",
		IsAgentShare: true,
		AgentShareID: "as_1",
	}
	applyExposedModelsToProvider(&p, []AgentShareExposedModelDTO{
		{
			ExposedModelID:  "gemini-pro",
			IsDefault:       true,
			SupportsVision:  true,
			ContextLength:   1000000,
			MaxOutputTokens: 65536,
			Enabled:         true,
		},
		{
			ExposedModelID:  "deepseek-v3",
			IsDefault:       false,
			ContextLength:   128000,
			MaxOutputTokens: 8192,
			Enabled:         true,
		},
	})

	if p.Model != "gemini-pro" {
		t.Fatalf("default model = %q, want gemini-pro", p.Model)
	}
	if p.ContextLength != 1000000 || p.MaxOutputTokens != 65536 {
		t.Fatalf("provider limits = (%d, %d), want (1000000, 65536)", p.ContextLength, p.MaxOutputTokens)
	}
	if len(p.ModelLimits) != 2 {
		t.Fatalf("ModelLimits len = %d, want 2", len(p.ModelLimits))
	}

	// Selecting the non-default model must resolve its own per-model limits.
	ctxLen, maxOut := p.EffectiveLimitsForModel("deepseek-v3")
	if ctxLen != 128000 || maxOut != 8192 {
		t.Fatalf("deepseek-v3 limits = (%d, %d), want (128000, 8192)", ctxLen, maxOut)
	}
	// Unknown model falls back to provider-level limits.
	ctxLen, maxOut = p.EffectiveLimitsForModel("unknown-model")
	if ctxLen != 1000000 || maxOut != 65536 {
		t.Fatalf("fallback limits = (%d, %d), want (1000000, 65536)", ctxLen, maxOut)
	}

	// Stale SaveMaclawLLMProviders snapshot without limits must preserve them.
	preserved := preserveAgentShareProviders(
		[]corelib.MaclawLLMProvider{{
			ID:           "agentshare:as_1",
			Name:         "AgentShare - Bob",
			IsAgentShare: true,
			AgentShareID: "as_1",
		}},
		[]corelib.MaclawLLMProvider{p},
	)
	if len(preserved) != 1 || preserved[0].ContextLength != 1000000 || preserved[0].MaxOutputTokens != 65536 || len(preserved[0].ModelLimits) != 2 {
		t.Fatalf("preserveAgentShareProviders lost limits: %+v", preserved)
	}
}

func TestCrossHubAgentShareDirectProviderHubURL(t *testing.T) {
	// Cross-Hub share routes data-plane directly to ProviderHubURL, skipping Consumer Hub hop.
	cross := buildAgentShareProvider(AgentShareRelationDTO{
		ID:             "as_fed",
		ProviderName:   "Bob",
		ProviderHubURL: "https://hub.maclaw.top/",
		Status:         "active",
		Token:          "maclaw_as_tok",
	}, "https://hub.mypapers.top")
	if cross.URL != "https://hub.maclaw.top/api/v1/agent-share/v1" {
		t.Fatalf("cross-hub URL = %q, want direct provider hub URL", cross.URL)
	}

	// Same-Hub share (empty ProviderHubURL) keeps consumer hubURL.
	same := buildAgentShareProvider(AgentShareRelationDTO{
		ID:           "as_local",
		ProviderName: "Alice",
		Status:       "active",
		Token:        "maclaw_as_tok2",
	}, "https://hub.mypapers.top/")
	if same.URL != "https://hub.mypapers.top/api/v1/agent-share/v1" {
		t.Fatalf("same-hub URL = %q, want consumer hub URL", same.URL)
	}
}

func TestSelfAgentShareConsumerRoutingAndLabel(t *testing.T) {
	cases := []struct {
		name           string
		localMachineID string
		rel            AgentShareRelationDTO
		wantSkip       bool
	}{
		{
			name:           "self-share kept on owning machine",
			localMachineID: "m-office",
			rel: AgentShareRelationDTO{
				ConsumerUserID:    "u-alice",
				ProviderUserID:    "u-alice",
				ConsumerMachineID: "m-office",
				ProviderMachineID: "m-office",
			},
			wantSkip: false,
		},
		{
			name:           "self-share skipped on another machine of same account",
			localMachineID: "m-home",
			rel: AgentShareRelationDTO{
				ConsumerUserID:    "u-alice",
				ProviderUserID:    "u-alice",
				ConsumerMachineID: "m-office",
				ProviderMachineID: "m-office",
			},
			wantSkip: true,
		},
		{
			name:           "cross-instance share skipped on provider machine",
			localMachineID: "m-office",
			rel: AgentShareRelationDTO{
				ConsumerUserID:    "u-alice",
				ProviderUserID:    "u-alice",
				ConsumerMachineID: "m-home",
				ProviderMachineID: "m-office",
			},
			wantSkip: true,
		},
		{
			name:           "cross-instance share kept on consumer machine",
			localMachineID: "m-home",
			rel: AgentShareRelationDTO{
				ConsumerUserID:    "u-alice",
				ProviderUserID:    "u-alice",
				ConsumerMachineID: "m-home",
				ProviderMachineID: "m-office",
			},
			wantSkip: false,
		},
		{
			name:           "legacy provider-only match without consumer machine skipped",
			localMachineID: "m-office",
			rel: AgentShareRelationDTO{
				ConsumerUserID:    "u-bob",
				ProviderUserID:    "u-alice",
				ProviderMachineID: "m-office",
			},
			wantSkip: true,
		},
	}
	for _, tc := range cases {
		if got := shouldSkipAsConsumer(tc.localMachineID, tc.rel); got != tc.wantSkip {
			t.Fatalf("%s: shouldSkipAsConsumer(%q, %+v) = %v, want %v", tc.name, tc.localMachineID, tc.rel, got, tc.wantSkip)
		}
	}

	selfRel := AgentShareRelationDTO{
		ID:                "as_self",
		ConsumerUserID:    "u-alice",
		ProviderUserID:    "u-alice",
		ConsumerMachineID: "m-office",
		ProviderMachineID: "m-office",
		ProviderName:      "alice@example.com",
		Status:            "active",
		Token:             "maclaw_as_self_tok",
	}
	built := buildAgentShareProvider(selfRel, "https://hub.example.com")
	if built.Name != "AgentShare - 本机 (Self)" || built.AgentSharePeerLabel != "本机 (Self)" {
		t.Fatalf("unexpected self-share built label: name=%q peer=%q", built.Name, built.AgentSharePeerLabel)
	}
	if built.URL != "https://hub.example.com/api/v1/agent-share/v1" || !built.ConnectionTestPassed {
		t.Fatalf("unexpected self-share built provider: %+v", built)
	}

	merged := mergeAgentShareProvider(corelib.MaclawLLMProvider{
		ID:                  "agentshare:as_self",
		Name:                "AgentShare - alice@example.com",
		AgentSharePeerLabel: "alice@example.com",
	}, selfRel, "https://hub.example.com", false)
	if merged.Name != "AgentShare - 本机 (Self)" || merged.AgentSharePeerLabel != "本机 (Self)" {
		t.Fatalf("unexpected self-share merged label: name=%q peer=%q", merged.Name, merged.AgentSharePeerLabel)
	}
}
