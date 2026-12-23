package guiapp

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestSemanticPetitionedKeepUnionsAllPetitionedLabels(t *testing.T) {
	// Simulate a second petition (LabelSearch) after an earlier LabelFileWrite
	// petition on a SlimOffice turn: both labels' template capabilities must stay.
	ctx := withSemanticPetitionedLabel(context.Background(), intent.LabelSearch)
	ctx = withSemanticPetitionedLabels(ctx, []intent.IntentLabel{intent.LabelFileWrite, intent.LabelSearch})

	keep := semanticPetitionedKeep(ctx)
	if !keep[tool.CapabilityFSWriteLocal] {
		t.Fatalf("expected earlier petitioned capability %s to be kept, got %#v", tool.CapabilityFSWriteLocal, keep)
	}
	if !keep[tool.CapabilityID("information.search.web")] {
		t.Fatalf("expected latest petitioned capability information.search.web to be kept, got %#v", keep)
	}

	// Simulate failure replan where only semanticPetitionedLabels is populated.
	replanCtx := withSemanticPetitionedLabels(context.Background(), []intent.IntentLabel{intent.LabelFileWrite})
	replanKeep := semanticPetitionedKeep(replanCtx)
	if !replanKeep[tool.CapabilityFSWriteLocal] {
		t.Fatalf("expected replan context to keep %s, got %#v", tool.CapabilityFSWriteLocal, replanKeep)
	}
}

func TestSemanticHostRejectResponseForKnownPlanErrors(t *testing.T) {
	pinnedResp := semanticHostRejectResponseForManagedSurfaceFailure(semanticPinnedProviderUnavailableError{
		Providers: []string{"calibre"},
	})
	if pinnedResp == nil || pinnedResp.Error != "semantic_pinned_provider_unavailable" {
		t.Fatalf("expected semantic_pinned_provider_unavailable, got %#v", pinnedResp)
	}

	confirmResp := semanticHostRejectResponseForManagedSurfaceFailure(errSemanticAwaitingConfirmation)
	if confirmResp == nil || confirmResp.Error != "semantic_awaiting_confirmation" {
		t.Fatalf("expected semantic_awaiting_confirmation, got %#v", confirmResp)
	}
}

func TestToolRouterLazilySyncsRegistryVersion(t *testing.T) {
	reg := NewToolRegistry()
	router := NewToolRouter(nil)
	router.SetRegistry(reg)

	if err := reg.Register(RegisteredTool{
		Name:        "dynamic_mcp_demo",
		Description: "demo tool",
		Category:    ToolCategoryMCP,
		Tags:        []string{"demo"},
		Status:      RegToolAvailable,
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	router.syncRegistryIfNeeded()
	snapVer := router.syncedRegistryVersion
	if snapVer != reg.Version() {
		t.Fatalf("syncedRegistryVersion=%d, want %d", snapVer, reg.Version())
	}

	reg.Unregister("dynamic_mcp_demo")
	router.syncRegistryIfNeeded()
	if router.syncedRegistryVersion != reg.Version() {
		t.Fatalf("syncedRegistryVersion=%d after unregister, want %d", router.syncedRegistryVersion, reg.Version())
	}
}
