package guiapp

import (
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	cllm "github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestCodingModelSessionResolver(t *testing.T) {
	t.Run("empty config", func(t *testing.T) {
		app := newProjectSearchTestApp(t)
		h := &IMMessageHandler{app: app}
		// A fresh file has no saved assignment. Coding follows the built-in
		// current provider, and reading it does not store a coding pair.
		want := defaultMaclawLLMProviders()[0]
		if got := app.GetCodingLLMConfig(); got.Model != want.Model || got.URL != want.URL || got.Profile != maclawLLMProfileCoding || got.RouteSource != "base" {
			t.Fatalf("empty config coding = %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(""); got.Model != want.Model || got.RouteSource == mcpCallerModelRoute {
			t.Fatalf("empty plan = %+v", got)
		}
		if got := h.codingLLMConfigForSession(""); got.Model != want.Model || got.Profile != maclawLLMProfileCoding {
			t.Fatalf("empty implementation = %+v", got)
		}
		cfg, err := app.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaclawLLMProfiles != nil && (cfg.MaclawLLMProfiles.CodingImplement.ProviderID != "" || cfg.MaclawLLMProfiles.CodingImplement.Model != "") {
			t.Fatalf("empty config stored a coding pair: %+v", cfg.MaclawLLMProfiles.CodingImplement)
		}
	})

	t.Run("unset review follows a later coding pick", func(t *testing.T) {
		app := newTaskLLMTestApp(t)
		h := &IMMessageHandler{app: app}
		if got := h.codingLLMConfigForSession(""); got.Model != "assistant-model" || got.Profile != maclawLLMProfileCoding || got.RouteSource != "base" {
			t.Fatalf("inherit coding = %+v", got)
		}
		// The coding pick is primary; an unset review follows it.
		saveCodingProfiles(t, app, corelib.MaclawLLMProfile{}, corelib.MaclawLLMProfile{ProviderID: "local", Model: "coding-model"})
		if got := h.codingLLMConfigForSession(""); got.Model != "coding-model" || got.ProviderID != "local" || got.RouteSource != "base" {
			t.Fatalf("coding change = %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(""); got.Model != "coding-model" {
			t.Fatalf("plan after coding change = %+v", got)
		}
		cfg, err := app.LoadConfig()
		if err != nil || cfg.MaclawLLMProfiles == nil {
			t.Fatal(err)
		}
		if !cfg.MaclawLLMProfiles.Coding.InheritAssistant {
			t.Fatalf("review row was materialized: %+v", cfg.MaclawLLMProfiles.Coding)
		}
		if got := app.GetCodingLLMConfig(); got.Model != "coding-model" {
			t.Fatalf("assignment chain = %+v", got)
		}
	})

	t.Run("plan keeps review and implementation uses coding", func(t *testing.T) {
		app := newTaskLLMTestApp(t)
		h := &IMMessageHandler{app: app}
		saveCodingProfiles(t, app,
			corelib.MaclawLLMProfile{ProviderID: "local", Model: "deepseek-reasoner"},
			corelib.MaclawLLMProfile{ProviderID: "local", Model: "qwen3-coder"},
		)
		plan := h.codingPlanLLMConfigForSession("")
		if plan.Model != "deepseek-reasoner" || plan.RouteSource == mcpCallerModelRoute {
			t.Fatalf("plan body = %+v", plan)
		}
		light := h.codingLightweightConfigForSession("")
		if light.Model != "deepseek-chat" {
			t.Fatalf("review lightweight = %+v", light)
		}
		impl := h.codingLLMConfigForSession("")
		if impl.Model != "qwen3-coder" || impl.Profile != maclawLLMProfileCoding || impl.RouteSource != "base" {
			t.Fatalf("implementation = %+v", impl)
		}
		if got := app.GetCodingLLMConfig(); got.Model != "qwen3-coder" {
			t.Fatalf("coding chain = %+v", got)
		}
		horizon := h.horizonModelForRole("executor", app.GetCodingLLMConfig())
		if horizon.Model != "qwen3-coder" || horizon.RouteSource == "horizon:executor" {
			t.Fatalf("empty horizon = %+v", horizon)
		}

		app.ohModules.modelRouter = cllm.NewModelRouter(map[string]cllm.ModelRoute{
			string(cllm.TaskFast): {Model: "fast-model", URL: "https://fast.example/v1", Provider: "Fast"},
		})
		if got := h.codingLightweightConfigForSession(""); got.Model != "fast-model" {
			t.Fatalf("fast lightweight = %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(""); got.Model != "deepseek-reasoner" {
			t.Fatalf("fast route replaced the plan model %+v", got)
		}
		if got := h.codingLLMConfigForSession(""); got.Model != "qwen3-coder" {
			t.Fatalf("fast route replaced implementation %+v", got)
		}

		state, err := app.GetMaclawLLMProfilePanelState()
		if err != nil {
			t.Fatal(err)
		}
		profiles := state.Profiles
		profiles.Horizon.Executor = corelib.MaclawLLMProfile{ProviderID: "local", Model: "horizon-exec"}
		if err := app.SaveMaclawLLMProfiles(profiles, state.Revision); err != nil {
			t.Fatal(err)
		}
		overridden := h.horizonModelForRole("executor", app.GetCodingLLMConfig())
		if overridden.Model != "horizon-exec" || overridden.RouteSource != "horizon:executor" {
			t.Fatalf("horizon override = %+v", overridden)
		}
	})

	t.Run("layers", func(t *testing.T) {
		app := newTaskLLMTestApp(t)
		h := &IMMessageHandler{app: app}
		saveCodingProfiles(t, app,
			corelib.MaclawLLMProfile{ProviderID: "local", Model: "review-model"},
			corelib.MaclawLLMProfile{ProviderID: "local", Model: "assignment-coder"},
		)
		path := `D:\tasks\two-model`
		userID := projectSessionOwnerID(path)

		app.memoryStore.ProjectIndex().SetTaskCodingLLM(path, "local", "only-coder")
		chat := h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
		if chat.Config.Model != "assistant-model" || chat.Config.Profile != maclawLLMRoleForeground {
			t.Fatalf("coding-only pin changed chat: model %q profile %q", chat.Config.Model, chat.Config.Profile)
		}
		if got := h.codingLLMConfigForSession(userID); got.Model != "only-coder" || got.RouteSource != "base" {
			t.Fatalf("coding-only implementation = %+v", got)
		}
		// Review has no pin, so it follows the coding base.
		if got := h.codingPlanLLMConfigForSession(userID); got.Model != "only-coder" || got.RouteSource == mcpCallerModelRoute {
			t.Fatalf("coding-only review = %+v", got)
		}

		app.memoryStore.ProjectIndex().SetTaskLLM(path, "local", "general-model")
		chat = h.prepareAgentLoopConfig(&LoopContext{Kind: LoopKindChat, UserID: userID})
		if chat.Config.Model != "general-model" || chat.Config.ProviderID != "local" {
			t.Fatalf("review pin on chat = model %q provider %q", chat.Config.Model, chat.Config.ProviderID)
		}
		if got := h.codingLLMConfigForSession(userID); got.Model != "only-coder" {
			t.Fatalf("review pin replaced coding %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(userID); got.Model != "general-model" || got.RouteSource != "base" {
			t.Fatalf("task review = %+v", got)
		}

		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: path, Status: mcpStatusRunning, RunID: "run-review",
			Provider: "Local", Model: "round-review",
			ProviderEffective: "Local", ModelEffective: "round-review",
		})
		// A review-only round no longer drags coding: coding is the base and
		// stays on its task pin.
		if got := h.codingLLMConfigForSession(userID); got.Model != "only-coder" || got.RouteSource != "base" {
			t.Fatalf("review-only round coding = %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(userID); got.Model != "round-review" || got.RouteSource != mcpCallerModelRoute {
			t.Fatalf("review-only round plan = %+v", got)
		}

		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: path, Status: mcpStatusRunning, RunID: "run-coder",
			CodingProvider: "Local", CodingModel: "round-coder",
			CodingProviderEffective: "Local", CodingModelEffective: "round-coder",
		})
		// A coding-only round pins the round's coding slot, and the review
		// role — unpinned at the task layer — follows it.
		if got := h.codingPlanLLMConfigForSession(userID); got.Model != "round-coder" || got.RouteSource != mcpCallerModelRoute {
			t.Fatalf("coding-only round review = %+v", got)
		}
		if got := h.codingLLMConfigForSession(userID); got.Model != "round-coder" || got.RouteSource != mcpCallerModelRoute {
			t.Fatalf("coding-only round implementation = %+v", got)
		}

		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: path, Status: mcpStatusRunning, RunID: "run-missing",
			Provider: "Missing", Model: "gone",
			ProviderEffective: "Missing", ModelEffective: "gone",
		})
		if got := h.codingLLMConfigForSession(userID); got.Model != "only-coder" || got.RouteSource != "base" {
			t.Fatalf("unusable round = %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(userID); got.Model != "general-model" {
			t.Fatalf("unusable review round = %+v", got)
		}

		app.mcpRememberPin(path, "Local", "pin-model")
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: path, Status: mcpStatusRunning, RunID: "run-half",
			Provider: "Local",
		})
		// The persisted review pin is already set, so the half pair falls
		// through to that pin. A memory pin fills only an empty role.
		if got := h.codingPlanLLMConfigForSession(userID); got.Model != "general-model" || got.RouteSource != "base" {
			t.Fatalf("half pair over a persisted pin = %+v", got)
		}

		fresh := `D:\tasks\memory-pin`
		freshOwner := projectSessionOwnerID(fresh)
		app.mcpRememberPin(fresh, "Local", "pin-model")
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: fresh, Status: mcpStatusRunning, RunID: "run-half-fresh",
			Provider: "Local",
		})
		// The memory pin fills the task layer's review slot, so review is
		// explicit — but it no longer feeds coding: the coding role is the
		// base and falls through to the assignment's coding model.
		if got := h.codingLLMConfigForSession(freshOwner); got.Model != "assignment-coder" || got.RouteSource != "base" {
			t.Fatalf("half pair memory pin coding = %+v", got)
		}
		if got := h.codingPlanLLMConfigForSession(freshOwner); got.Model != "pin-model" || got.RouteSource != mcpCallerModelRoute {
			t.Fatalf("half pair memory review = %+v", got)
		}
	})

	t.Run("effective coding pair stays unpinned", func(t *testing.T) {
		app := newTaskLLMTestApp(t)
		created, err := app.CreateTaskUnified(TaskCreateOptions{Name: "编程", Mode: "coding_dev", WorkingDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		path := created.ProjectPath
		if err := app.SetTaskCodingLLMChoice(path, "local", "assistant-model"); err != nil {
			t.Fatal(err)
		}
		if id, model := app.memoryStore.ProjectIndex().TaskCodingLLM(path); id != "" || model != "" {
			t.Fatalf("effective coding pair stored %q %q", id, model)
		}
		// CodingFollows now reports the empty-pin state: the coding slot has
		// no pin, so the row reads 使用模型分配 checked while the pair shows
		// the assignment coding model.
		choice, err := app.GetTaskLLMChoice(path)
		if err != nil || !choice.CodingFollows || choice.CodingModel != "assistant-model" {
			t.Fatalf("follow choice = %+v err %v", choice, err)
		}
		if err := app.SetTaskCodingLLMChoice(path, "local", "other-coder"); err != nil {
			t.Fatal(err)
		}
		if id, model := app.memoryStore.ProjectIndex().TaskCodingLLM(path); id != "local" || model != "other-coder" {
			t.Fatalf("stored coding pin = %q %q", id, model)
		}
		choice, err = app.GetTaskLLMChoice(path)
		if err != nil || choice.CodingFollows || choice.CodingModel != "other-coder" || choice.CodingProviderID != "local" {
			t.Fatalf("pinned coding choice = %+v err %v", choice, err)
		}
		// Review has no pin, so it follows the coding base: the coding pin
		// drives the review pair (and the task's main turn with it).
		if !choice.FollowsAssignment || choice.Model != "other-coder" {
			t.Fatalf("review must follow the coding pin %+v", choice)
		}
	})

	t.Run("legacy profile json", func(t *testing.T) {
		var profiles corelib.MaclawLLMProfiles
		raw := []byte(`{"version":1,"assistant":{"provider_id":"local","model":"assistant-model"},"coding":{"provider_id":"local","model":"saved-coding"}}`)
		if err := json.Unmarshal(raw, &profiles); err != nil {
			t.Fatal(err)
		}
		if profiles.Coding.Model != "saved-coding" || profiles.Coding.ProviderID != "local" {
			t.Fatalf("legacy coding = %+v", profiles.Coding)
		}
		if profiles.CodingImplement.ProviderID != "" || profiles.CodingImplement.Model != "" {
			t.Fatalf("legacy json filled coding implement %+v", profiles.CodingImplement)
		}
		app := newTaskLLMTestApp(t)
		cfg, err := app.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		cfg.MaclawLLMProfiles = &profiles
		// Write the legacy shape straight to disk: the whole-config save path
		// deliberately keeps the backend-owned on-disk profiles.
		path, err := app.getConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		app.configMu.Lock()
		app.invalidateConfigCacheLocked()
		app.configMu.Unlock()
		if err := app.commitConfigToDisk(path, cfg); err != nil {
			t.Fatal(err)
		}
		// The v1 review-first pick becomes the primary coding model; the review
		// row follows it again, so both roles keep using saved-coding.
		if got := app.GetCodingLLMConfig(); got.Model != "saved-coding" || got.ProviderID != "local" {
			t.Fatalf("loaded legacy coding chain = %+v", got)
		}
		state, err := app.GetMaclawLLMProfilePanelState()
		if err != nil {
			t.Fatal(err)
		}
		if state.Profiles.CodingImplement.Model != "saved-coding" || !state.Profiles.Coding.InheritAssistant {
			t.Fatalf("migrated panel state = %+v", state.Profiles)
		}
		// The migration is read-time: the stored config keeps the legacy rows
		// until a save persists the migrated shape.
		stored, err := app.LoadConfig()
		if err != nil || stored.MaclawLLMProfiles == nil ||
			stored.MaclawLLMProfiles.Version != 1 ||
			stored.MaclawLLMProfiles.Coding.Model != "saved-coding" ||
			stored.MaclawLLMProfiles.CodingImplement.Model != "" {
			t.Fatalf("read mutated stored profiles: %+v err %v", stored.MaclawLLMProfiles, err)
		}
	})
}

func saveCodingProfiles(t *testing.T, app *App, review, coding corelib.MaclawLLMProfile) {
	t.Helper()
	// A second SaveConfig keeps the profiles already on disk. Assignments
	// change through the profile writer, which is what the settings card uses.
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	providers := append([]corelib.MaclawLLMProvider(nil), cfg.MaclawLLMProviders...)
	for i := range providers {
		if maclawLLMProviderIDForRead(providers[i]) != "local" {
			continue
		}
		for _, model := range []string{review.Model, coding.Model} {
			if model == "" {
				continue
			}
			markMaclawLLMProviderVisionTested(&providers[i], model, false)
		}
	}
	if err := app.SaveMaclawLLMProviders(providers, cfg.MaclawLLMCurrentProvider); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	state, err := app.GetMaclawLLMProfilePanelState()
	if err != nil {
		t.Fatal(err)
	}
	profiles := state.Profiles
	profiles.Coding = review
	if review.ProviderID == "" || review.Model == "" {
		profiles.Coding = corelib.MaclawLLMProfile{InheritAssistant: true}
	} else {
		profiles.Coding.InheritAssistant = false
	}
	profiles.CodingImplement = coding
	if err := app.SaveMaclawLLMProfiles(profiles, state.Revision); err != nil {
		t.Fatalf("SaveMaclawLLMProfiles: %v", err)
	}
}
