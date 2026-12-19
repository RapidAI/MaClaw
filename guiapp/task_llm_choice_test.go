package guiapp

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestCreateTaskUnifiedStoresTaskLLMPin(t *testing.T) {
	app := newTaskLLMTestApp(t)

	pinned, err := app.CreateTaskUnified(TaskCreateOptions{
		Name:          "整理周报",
		LLMProviderID: "local",
		LLMModel:      "custom:model",
	})
	if err != nil {
		t.Fatalf("CreateTaskUnified: %v", err)
	}
	if id, model := app.memoryStore.ProjectIndex().TaskLLM(pinned.ProjectPath); id != "local" || model != "custom:model" {
		t.Fatalf("stored pin = %q %q", id, model)
	}
	choice, err := app.GetTaskLLMChoice(pinned.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if choice.FollowsAssignment || choice.ProviderID != "local" || choice.Model != "custom:model" || choice.ProviderName != "Local" {
		t.Fatalf("choice = %+v", choice)
	}

	plain, err := app.CreateTaskUnified(TaskCreateOptions{Name: "再写一份"})
	if err != nil {
		t.Fatal(err)
	}
	if id, model := app.memoryStore.ProjectIndex().TaskLLM(plain.ProjectPath); id != "" || model != "" {
		t.Fatalf("empty options stored %q %q", id, model)
	}

	same, err := app.CreateTaskUnified(TaskCreateOptions{
		Name:          "跟随分配",
		LLMProviderID: "local",
		LLMModel:      "assistant-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	if id, model := app.memoryStore.ProjectIndex().TaskLLM(same.ProjectPath); id != "" || model != "" {
		t.Fatalf("assignment pair was stored as a pin: %q %q", id, model)
	}
	followed, err := app.GetTaskLLMChoice(same.ProjectPath)
	if err != nil || !followed.FollowsAssignment || followed.Model != "assistant-model" {
		t.Fatalf("followed = %+v err %v", followed, err)
	}

	if _, err := app.CreateTaskUnified(TaskCreateOptions{Name: "缺一半", LLMProviderID: "local"}); err == nil {
		t.Fatal("one-sided pin was accepted")
	}
	if _, err := app.CreateTaskUnified(TaskCreateOptions{Name: "没有这家", LLMProviderID: "missing", LLMModel: "x"}); err == nil {
		t.Fatal("unknown provider was accepted")
	}
}

func TestTaskLLMChoiceClearAndCodingAssignment(t *testing.T) {
	app := newTaskLLMTestApp(t)
	created, err := app.CreateTaskUnified(TaskCreateOptions{Name: "编程", Mode: "coding_dev", WorkingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.SetTaskLLMChoice(created.ProjectPath, "local", "pinned-model"); err != nil {
		t.Fatal(err)
	}
	choice, err := app.GetTaskLLMChoice(created.ProjectPath)
	if err != nil || choice.FollowsAssignment || choice.Model != "pinned-model" {
		t.Fatalf("pin = %+v err %v", choice, err)
	}
	if err := app.SetTaskLLMChoice(created.ProjectPath, "", ""); err != nil {
		t.Fatal(err)
	}
	choice, err = app.GetTaskLLMChoice(created.ProjectPath)
	if err != nil || !choice.FollowsAssignment || choice.ProviderID != "local" || choice.Model != "assistant-model" {
		t.Fatalf("cleared = %+v err %v", choice, err)
	}
	if err := app.SetTaskLLMChoice(created.ProjectPath, "hub", ""); err == nil {
		t.Fatal("one-sided update was accepted")
	}
}

func TestPrepareAgentLoopConfigUsesTaskLLMPin(t *testing.T) {
	app := newTaskLLMTestApp(t)
	h := &IMMessageHandler{app: app}
	path := `D:\tasks\pin-loop`
	userID := projectSessionOwnerID(path)

	pinned := h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
	if pinned.Config.Model != "assistant-model" || pinned.Config.Profile != maclawLLMRoleForeground {
		t.Fatalf("unpinned = model %q profile %q", pinned.Config.Model, pinned.Config.Profile)
	}

	app.memoryStore.ProjectIndex().SetTaskLLM(path, "local", "text-only-model")
	chat := h.prepareAgentLoopConfig(&LoopContext{
		Kind:       LoopKindChat,
		ChatTaskID: "task-1",
		UserID:     userID,
	})
	if chat.Config.Model != "text-only-model" || chat.Config.Profile != maclawLLMRoleBackground || chat.Config.ProviderID != "local" {
		t.Fatalf("chat pin = model %q profile %q provider %q", chat.Config.Model, chat.Config.Profile, chat.Config.ProviderID)
	}

	// A text-only pin still covers the desktop helper: computer use runs
	// text-primary, so the helper must not call a provider the chip does not
	// show.
	helper := h.prepareAgentLoopConfig(&LoopContext{
		Kind:                   LoopKindChat,
		UserID:                 userID,
		ComputerHelper:         true,
		ComputerUseActive:      true,
		ComputerUseGateSettled: true,
	})
	if helper.Config.Model != "text-only-model" || helper.Config.ProviderID != "local" || helper.Config.Profile != maclawLLMRoleComputerUse {
		t.Fatalf("text pin on computer use = model %q provider %q profile %q", helper.Config.Model, helper.Config.ProviderID, helper.Config.Profile)
	}

	app.memoryStore.ProjectIndex().SetTaskLLM(path, "local", "vision-model")
	seeing := h.prepareAgentLoopConfig(&LoopContext{
		Kind:                   LoopKindChat,
		UserID:                 userID,
		ComputerHelper:         true,
		ComputerUseActive:      true,
		ComputerUseGateSettled: true,
	})
	if seeing.Config.Model != "vision-model" || !seeing.Config.SupportsVision || seeing.Config.Profile != maclawLLMRoleComputerUse {
		t.Fatalf("vision pin = model %q vision %v profile %q", seeing.Config.Model, seeing.Config.SupportsVision, seeing.Config.Profile)
	}

	app.memoryStore.ProjectIndex().SetTaskLLM(path, "missing", "gone-model")
	fallen := h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
	if fallen.Config.Model != "assistant-model" || fallen.Config.Profile != maclawLLMRoleForeground {
		t.Fatalf("missing provider = model %q profile %q", fallen.Config.Model, fallen.Config.Profile)
	}

	app.memoryStore.ProjectIndex().SetTaskLLM(path, "local", "task-model")
	app.mcpRememberPin(path, "Local", "mcp-model")
	mcp := h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
	if mcp.Config.Model != "mcp-model" || mcp.Config.Profile != maclawLLMRoleForeground {
		t.Fatalf("mcp pin = model %q profile %q", mcp.Config.Model, mcp.Config.Profile)
	}
	if strings.TrimSpace(mcp.Config.RouteSource) == "" && mcp.Config.Model == "" {
		t.Fatal("mcp config was empty")
	}
}

// TestPrepareAgentLoopConfigRunsTheCodingSlotForCodingTasks pins the loop's
// model for a CODING task: the agent loop is the coding work itself, so it
// runs the coding slot. The review pin feeds only the review surfaces — it
// must not pull the main turn (or the 正在访问模型 line) onto the reviewer.
func TestPrepareAgentLoopConfigRunsTheCodingSlotForCodingTasks(t *testing.T) {
	app := newTaskLLMTestApp(t)
	h := &IMMessageHandler{app: app}
	created, err := app.CreateTaskUnified(TaskCreateOptions{
		Name:       "编程任务",
		Mode:       "coding_dev",
		WorkingDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := created.ProjectPath
	userID := projectSessionOwnerID(path)

	// A review pin alone must not move the main turn off the coding base.
	app.memoryStore.ProjectIndex().SetTaskLLM(path, "local", "pinned-coder")
	loop := h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
	if loop.Config.Model != "assistant-model" || loop.Config.Profile != maclawLLMRoleForeground {
		t.Fatalf("review pin pulled the coding loop = model %q profile %q", loop.Config.Model, loop.Config.Profile)
	}

	// The coding pin is the base the loop runs, on the loop's own role.
	app.memoryStore.ProjectIndex().SetTaskCodingLLM(path, "local", "base-coder")
	loop = h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
	if loop.Config.Model != "base-coder" || loop.Config.ProviderID != "local" || loop.Config.Profile != maclawLLMRoleForeground {
		t.Fatalf("coding pin loop = model %q provider %q profile %q", loop.Config.Model, loop.Config.ProviderID, loop.Config.Profile)
	}

	// A coding pin whose provider is gone falls through the layers to the
	// assignment's coding model — never sideways onto the review pin.
	app.memoryStore.ProjectIndex().SetTaskCodingLLM(path, "missing", "gone-coder")
	loop = h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
	if loop.Config.Model != "assistant-model" {
		t.Fatalf("missing coding provider = model %q", loop.Config.Model)
	}
}

func TestTaskLLMCodingSessionUsesPin(t *testing.T) {
	app := newTaskLLMTestApp(t)
	h := &IMMessageHandler{app: app}
	path := `D:\tasks\coding-pin`
	userID := projectSessionOwnerID(path)

	base := h.codingLLMConfigForSession(userID)
	if base.Model != "assistant-model" || base.Profile != maclawLLMProfileCoding {
		t.Fatalf("unpinned coding = model %q profile %q", base.Model, base.Profile)
	}
	if got := h.getCodingLLMConfig(); got.Model != "assistant-model" || got.Profile != maclawLLMProfileCoding {
		t.Fatalf("assignment = model %q profile %q", got.Model, got.Profile)
	}

	// The review pin is the upgradeable slot: it must NOT drag the coding
	// base (the old "coding follows review" direction is gone).
	app.memoryStore.ProjectIndex().SetTaskLLM(path, "local", "pinned-coder")
	if pinned := h.codingLLMConfigForSession(userID); pinned.Model != "assistant-model" || pinned.Profile != maclawLLMProfileCoding {
		t.Fatalf("review pin changed coding = model %q profile %q", pinned.Model, pinned.Profile)
	}
	// The lightweight classifier runs the review role, so it does pick up the
	// review pin.
	light := h.codingLightweightConfigForSession(userID)
	if light.Model != "pinned-coder" || light.ProviderID != "local" || light.Profile != maclawLLMProfileCoding {
		t.Fatalf("pinned lightweight = model %q provider %q profile %q", light.Model, light.ProviderID, light.Profile)
	}
	if h.codingLightweightConfigForSession("").Model != "assistant-model" {
		t.Fatal("unpinned lightweight used the pin")
	}
	invalidateCodingRouteCapabilitiesCache()
	t.Cleanup(invalidateCodingRouteCapabilitiesCache)
	if model := codingRouteModel(h.codingRouteCapabilities(userID), codingRoutePrefPrimary); model != "assistant-model" {
		t.Fatalf("coding route stayed on the review pin: %q", model)
	}
	if model := codingRouteModel(h.codingRouteCapabilities(""), codingRoutePrefPrimary); model != "assistant-model" {
		t.Fatalf("assignment route primary = %q", model)
	}
	if h.codingLLMConfigForSession("").Model != "assistant-model" {
		t.Fatal("a session without a task used the pin")
	}
	if h.getCodingLLMConfig().Model != "assistant-model" {
		t.Fatal("the coding assignment followed the task pin")
	}

	// The coding pin is the base: the coding session uses it, and the
	// unpinned review role (plan, advisor, lightweight) follows it. The
	// review pin from the block above is cleared first — an explicit review
	// pin would keep the review role on itself.
	app.memoryStore.ProjectIndex().SetTaskLLM(path, "", "")
	app.memoryStore.ProjectIndex().SetTaskCodingLLM(path, "local", "base-coder")
	if base := h.codingLLMConfigForSession(userID); base.Model != "base-coder" || base.ProviderID != "local" || base.Profile != maclawLLMProfileCoding {
		t.Fatalf("pinned coding = model %q provider %q profile %q", base.Model, base.ProviderID, base.Profile)
	}
	if review := h.codingPlanLLMConfigForSession(userID); review.Model != "base-coder" || review.ProviderID != "local" {
		t.Fatalf("review following the coding base = %+v", review)
	}
	if model := codingRouteModel(h.codingRouteCapabilities(userID), codingRoutePrefPrimary); model != "base-coder" {
		t.Fatalf("coding route primary = %q", model)
	}

	injected := corelib.MaclawLLMConfig{Model: "standalone-model", Profile: maclawLLMProfileCoding}
	h.standaloneConfig = &StandaloneConfig{LLMConfigFunc: func() corelib.MaclawLLMConfig { return injected }}
	if got := h.codingLLMConfigForSession(userID); got.Model != "standalone-model" {
		t.Fatalf("standalone injector = %q", got.Model)
	}
	h.standaloneConfig = nil

	// A review pin whose provider is gone cannot touch the coding base.
	app.memoryStore.ProjectIndex().SetTaskLLM(path, "missing", "gone")
	if got := h.codingLLMConfigForSession(userID); got.Model != "base-coder" || got.Profile != maclawLLMProfileCoding {
		t.Fatalf("missing provider = model %q profile %q", got.Model, got.Profile)
	}
}

func codingRouteModel(caps []codingRouteCapability, pref string) string {
	for _, cap := range caps {
		if cap.Pref == pref {
			return cap.Model
		}
	}
	return ""
}

func newTaskLLMTestApp(t *testing.T) *App {
	t.Helper()
	app := newProjectSearchTestApp(t)
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		HubRoleModels: corelib.MaclawLLMHubRoleModels{
			Foreground:  "fg-model",
			Background:  "bg-model",
			ComputerUse: "cu-model",
		},
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	app.ensureMemoryStore()
	if app.memoryStore == nil || app.memoryStore.ProjectIndex() == nil {
		t.Fatal("memory store was not initialized")
	}
	return app
}

func TestMCPSyncTaskLLMPinFeedsTheChip(t *testing.T) {
	app := newTaskLLMTestApp(t)

	created, err := app.CreateTaskUnified(TaskCreateOptions{Name: "mcp 任务"})
	if err != nil {
		t.Fatal(err)
	}
	path := created.ProjectPath
	if id, model := app.memoryStore.ProjectIndex().TaskLLM(path); id != "" || model != "" {
		t.Fatalf("fresh task stored %q %q", id, model)
	}

	// MCP names the provider the way the catalog does — by display name. The
	// pin has to resolve so GetTaskLLMChoice (the composer chip) can show it.
	app.mcpSyncTaskLLMPin(path, "Local", "mcp-chip-model")
	pinned, err := app.GetTaskLLMChoice(path)
	if err != nil || pinned.FollowsAssignment || pinned.ProviderID != "local" || pinned.ProviderName != "Local" || pinned.Model != "mcp-chip-model" {
		t.Fatalf("pinned choice = %+v err %v", pinned, err)
	}

	// The same pair as the live assignment is stored as follow, like a chip
	// write would.
	app.mcpSyncTaskLLMPin(path, "Local", "assistant-model")
	if id, model := app.memoryStore.ProjectIndex().TaskLLM(path); id != "" || model != "" {
		t.Fatalf("assignment pair stored as pin: %q %q", id, model)
	}
	followed, err := app.GetTaskLLMChoice(path)
	if err != nil || !followed.FollowsAssignment || followed.Model != "assistant-model" {
		t.Fatalf("followed = %+v err %v", followed, err)
	}

	// A half-filled pair or an unknown provider leaves the pin untouched.
	app.mcpSyncTaskLLMPin(path, "Local", "")
	app.mcpSyncTaskLLMPin(path, "没有这家", "x-model")
	app.mcpSyncTaskLLMPin("", "Local", "x-model")
	still, err := app.GetTaskLLMChoice(path)
	if err != nil || !still.FollowsAssignment || still.Model != "assistant-model" {
		t.Fatalf("no-op syncs changed the choice: %+v err %v", still, err)
	}

	// By provider id works too — send_command callers may pass either.
	app.mcpSyncTaskLLMPin(path, "local", "again-model")
	kept, err := app.GetTaskLLMChoice(path)
	if err != nil || kept.FollowsAssignment || kept.Model != "again-model" {
		t.Fatalf("id sync = %+v err %v", kept, err)
	}
}

func TestMCPCloudDirectoryCreateMapsProviderNameToID(t *testing.T) {
	app := newTaskLLMTestApp(t)
	prevDir := mcpCloudCreateFunc
	t.Cleanup(func() { mcpCloudCreateFunc = prevDir })
	var got TaskCreateOptions
	mcpCloudCreateFunc = func(a *App, opts TaskCreateOptions) (UnifiedTaskCreateResult, error) {
		got = opts
		return UnifiedTaskCreateResult{ProjectPath: `D:\tasks\cloud-dir`}, nil
	}

	view, err := app.mcpCreateCloudDirectoryTask(context.Background(), mcpCreateArgs{CloudWorkspaceID: "cws_1"}, "", "云目录任务", "Local", "mcp-chip-model", nil)
	if err != nil {
		t.Fatal(err)
	}
	// CreateTaskUnified validates the pair by ID: a display name here used to
	// fail the whole create with 找不到这个服务商.
	if got.LLMProviderID != "local" || got.LLMModel != "mcp-chip-model" {
		t.Fatalf("create opts = %q %q", got.LLMProviderID, got.LLMModel)
	}
	if id, model := app.memoryStore.ProjectIndex().TaskLLM(view.ProjectPath); id != "local" || model != "mcp-chip-model" {
		t.Fatalf("stored pin = %q %q", id, model)
	}
}

// TestCodingQuickSwitchLatchFeedsTheTaskChip pins the composer contract of
// the coding quick switch's review latch: after the switch, a pin-free coding
// task's chip reads the review row on the outgoing coding pair and the coding
// row on the new model, so the advisor (which runs on the review slot) no
// longer answers with the model the turn already runs.
func TestCodingQuickSwitchLatchFeedsTheTaskChip(t *testing.T) {
	// newProjectSearchTestApp, not newTaskLLMTestApp: the assignment probe
	// live-pings providers with ConnectionTestPassed, and this test's
	// endpoints are fake hostnames. The providers here stay probe-exempt.
	app := newProjectSearchTestApp(t)
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{ID: "assistant", Name: "Assistant", URL: "https://assistant.example.test/v1", Key: "assistant-key", Model: "assistant-a"},
			{ID: "coding", Name: "Coding", URL: "https://coding.example.test/v1", Key: "coding-key", Model: "coding-a"},
		},
		MaclawLLMCurrentProvider: "Assistant",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:         maclawLLMProfilesVersion,
			Assistant:       corelib.MaclawLLMProfile{ProviderID: "assistant", Model: "assistant-a"},
			Coding:          corelib.MaclawLLMProfile{InheritAssistant: true},
			CodingImplement: corelib.MaclawLLMProfile{ProviderID: "coding", Model: "coding-a"},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	app.ensureMemoryStore()
	if app.memoryStore == nil || app.memoryStore.ProjectIndex() == nil {
		t.Fatal("memory store was not initialized")
	}
	created, err := app.CreateTaskUnified(TaskCreateOptions{Name: "编程", Mode: "coding_dev", WorkingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	path := created.ProjectPath

	before, err := app.GetTaskLLMChoice(path)
	if err != nil || before.Model != "coding-a" || before.CodingModel != "coding-a" {
		t.Fatalf("before the switch = %+v err %v", before, err)
	}

	state, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatalf("GetMaclawLLMProfilePanelState: %v", err)
	}
	next, err := app.QuickSaveMaclawLLMProfile(maclawLLMProfileCoding, "coding", "coding-b", state.Revision)
	if err != nil {
		t.Fatalf("QuickSaveMaclawLLMProfile(coding): %v", err)
	}
	if next.Profiles.Coding.ProviderID != "coding" || next.Profiles.Coding.Model != "coding-a" || next.Profiles.Coding.InheritAssistant {
		t.Fatalf("latched review row = %#v, want (coding, coding-a) pinned", next.Profiles.Coding)
	}

	after, err := app.GetTaskLLMChoice(path)
	if err != nil {
		t.Fatal(err)
	}
	// The latched review row is an explicit upgrade over the new coding
	// model, so the chip reports it as not following.
	if after.FollowsAssignment || after.Model != "coding-a" {
		t.Fatalf("review row after the switch = %+v, want coding-a pinned", after)
	}
	// The task has no coding pin, so the coding row reports 使用模型分配
	// checked while showing the assignment's new coding model.
	if !after.CodingFollows || after.CodingModel != "coding-b" {
		t.Fatalf("coding row after the switch = %+v, want coding-b on the assignment", after)
	}
}

// TestSwitchingReviewNeverTouchesCoding pins the invariant the composer
// depends on: switching the review model stores the review pin and leaves
// the coding slot exactly as it was, pinned or not.
func TestSwitchingReviewNeverTouchesCoding(t *testing.T) {
	app := newTaskLLMTestApp(t)
	created, err := app.CreateTaskUnified(TaskCreateOptions{Name: "编程", Mode: "coding_dev", WorkingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	path := created.ProjectPath
	if err := app.SetTaskCodingLLMChoice(path, "local", "coder-a"); err != nil {
		t.Fatal(err)
	}
	if err := app.SetTaskLLMChoice(path, "local", "review-upgraded"); err != nil {
		t.Fatal(err)
	}
	if id, model := app.memoryStore.ProjectIndex().TaskCodingLLM(path); id != "local" || model != "coder-a" {
		t.Fatalf("coding pin changed: %q %q", id, model)
	}
	choice, err := app.GetTaskLLMChoice(path)
	if err != nil || choice.Model != "review-upgraded" || choice.CodingModel != "coder-a" {
		t.Fatalf("choice = %+v err %v", choice, err)
	}

	// Empty coding pin: review still never writes it, and a review pick that
	// EQUALS the follow target (the assignment coding model) stores an
	// explicit pin — the operator's pick is never silently turned into a
	// follow. Only the 与编码相同 row expresses follow.
	if err := app.SetTaskCodingLLMChoice(path, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := app.SetTaskLLMChoice(path, "local", "assistant-model"); err != nil {
		t.Fatal(err)
	}
	if id, model := app.memoryStore.ProjectIndex().TaskCodingLLM(path); id != "" || model != "" {
		t.Fatalf("coding pin written by a review switch: %q %q", id, model)
	}
	choice, err = app.GetTaskLLMChoice(path)
	if err != nil || choice.FollowsAssignment || choice.Model != "assistant-model" {
		t.Fatalf("review pick was normalized into a follow: %+v err %v", choice, err)
	}
}
