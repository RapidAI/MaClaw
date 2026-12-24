package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestCodingSubAgentRefreshLLMSelectionAdoptsCodingSwitch(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:         maclawLLMProfilesVersion,
			Assistant:       corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			CodingImplement: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:          corelib.MaclawLLMProfile{ProviderID: "local", Model: "worker-model"},
		},
	})
	h := &IMMessageHandler{app: app}
	loopCtx := &LoopContext{Kind: LoopKindChat, UserID: "desktop-user"}
	startCfg := h.resolveCodingSessionRole(loopCtx.UserID, codingModelRoleCoding, false)
	sa := NewCodingSubAgent(h, startCfg, nil, t.TempDir(), loopCtx)
	cb := &codingSubAgentCallbacks{subagent: sa}

	if _, ok := cb.RefreshLLMSelection(cb.GetLLMConfig()); ok {
		t.Fatal("unchanged coding selection must not trigger a switch")
	}

	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	loaded.MaclawLLMProfiles.CodingImplement.Model = "vision-model"
	if err := app.SaveConfig(loaded); err != nil {
		t.Fatal(err)
	}

	next, ok := cb.RefreshLLMSelection(cb.GetLLMConfig())
	if !ok || next.Model != "vision-model" {
		t.Fatalf("expected coding subagent to adopt vision-model, ok=%v cfg=%+v", ok, next)
	}
	if !next.EnablePromptCache {
		t.Fatal("switched coding subagent config should keep EnablePromptCache=true")
	}
	if _, ok := cb.RefreshLLMSelection(next); ok {
		t.Fatal("already on vision-model, must not switch again")
	}
}

func TestCodingSubAgentRefreshLLMSelectionRespectsReviewLock(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:         maclawLLMProfilesVersion,
			Assistant:       corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			CodingImplement: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:          corelib.MaclawLLMProfile{ProviderID: "local", Model: "worker-model"},
		},
	})
	h := &IMMessageHandler{app: app}
	loopCtx := &LoopContext{Kind: LoopKindChat, UserID: "desktop-user"}
	reviewStart := h.resolveCodingSessionRole(loopCtx.UserID, codingModelRoleReview, false)
	reviewStart.RouteSource = codingReviewModelRoute
	sa := NewCodingSubAgent(h, reviewStart, nil, t.TempDir(), loopCtx)
	sa.reviewModelLocked = true
	cb := &codingSubAgentCallbacks{subagent: sa}

	// Switching only the coding slot must NOT move a review-locked subagent.
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	loaded.MaclawLLMProfiles.CodingImplement.Model = "vision-model"
	if err := app.SaveConfig(loaded); err != nil {
		t.Fatal(err)
	}
	if next, ok := cb.RefreshLLMSelection(cb.GetLLMConfig()); ok {
		t.Fatalf("review-locked subagent must ignore coding-only change, got %+v", next)
	}

	// Switching the review slot DOES move it on the next request.
	loaded.MaclawLLMProfiles.Coding.Model = "vision-model"
	if err := app.SaveConfig(loaded); err != nil {
		t.Fatal(err)
	}
	next, ok := cb.RefreshLLMSelection(cb.GetLLMConfig())
	if !ok || next.Model != "vision-model" {
		t.Fatalf("review-locked subagent should adopt review model change, ok=%v cfg=%+v", ok, next)
	}
}

func TestCodingSubAgentRefreshLLMSelectionRespectsMCPCallerPin(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:         maclawLLMProfilesVersion,
			Assistant:       corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			CodingImplement: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
		},
	})
	h := &IMMessageHandler{app: app}
	loopCtx := &LoopContext{Kind: LoopKindChat, UserID: "desktop-user"}
	callerCfg := corelib.MaclawLLMConfig{
		URL:         "https://caller.example/v1",
		Model:       "caller-pinned-model",
		RouteSource: mcpCallerModelRoute,
	}
	sa := NewCodingSubAgent(h, callerCfg, nil, t.TempDir(), loopCtx)
	cb := &codingSubAgentCallbacks{subagent: sa}

	if next, ok := cb.RefreshLLMSelection(cb.GetLLMConfig()); ok {
		t.Fatalf("MCP caller-pinned subagent must not switch on desktop change, got %+v", next)
	}
}
