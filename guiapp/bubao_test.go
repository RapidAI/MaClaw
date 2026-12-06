package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestBubaoCreateTaskNilApp(t *testing.T) {
	_, err := (*App)(nil).BubaoCreateTask("name", "prompt", "chat", "", "")
	if err == nil || !strings.Contains(err.Error(), "MCP 任务服务还没有准备好") {
		t.Fatalf("nil create error = %v", err)
	}
}

func TestBubaoStopTaskNilApp(t *testing.T) {
	_, err := (*App)(nil).BubaoStopTask("D:/work/tasks/one")
	if err == nil || !strings.Contains(err.Error(), "没有找到这个任务") {
		t.Fatalf("nil stop error = %v", err)
	}
}

func TestBubaoSendTaskCommandNilApp(t *testing.T) {
	_, err := (*App)(nil).BubaoSendTaskCommand("D:/work/tasks/one", "继续")
	if err == nil || !strings.Contains(err.Error(), "没有找到这个任务") {
		t.Fatalf("nil command error = %v", err)
	}
}

func TestBubaoCreateTaskRecordsInProcessArgs(t *testing.T) {
	original := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = original })
	var got mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		if a != nil {
			t.Errorf("create wrapper passed a non-nil app into the swapped recorder")
		}
		got = args
		return mcpTaskView{
			ProjectPath: "D:/work/tasks/made",
			Status:      "running",
			Name:        args.Name,
			TaskID:      "task-1",
		}, nil
	}
	view, err := (*App)(nil).BubaoCreateTask("  周报  ", "整理周报", "chat", "D:/notes", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "周报" || got.Prompt != "整理周报" || got.Mode != "chat" || got.WorkingDir != "D:/notes" || got.Location != "" {
		t.Fatalf("recorded args = %+v", got)
	}
	if got.Wait || got.ClientRequestID != "" {
		t.Fatalf("create must not wait or claim a protocol request: %+v", got)
	}
	if view["project_path"] != "D:/work/tasks/made" || view["status"] != "running" || view["name"] != "周报" || view["task_id"] != "task-1" {
		t.Fatalf("view = %#v", view)
	}
}

func TestBubaoModelResolution(t *testing.T) {
	hub := corelib.MaclawLLMProvider{ID: "prov-hub", Name: "MaClaw官方", IsHubService: true, Model: "auto"}
	other := corelib.MaclawLLMProvider{ID: "prov-other", Name: "Other", Model: "gpt"}
	providers := []corelib.MaclawLLMProvider{hub, other}

	none := ResolveBubaoAssistantModel(nil, nil, "")
	if none.Model != "auto" || !none.Official || none.FellBack || none.ProviderName != "MaClaw 官方" {
		t.Fatalf("nil profile = %+v", none)
	}

	pin := &corelib.MaclawLLMProfile{ProviderID: "prov-other", Model: "gpt", InheritAssistant: true}
	before := *pin
	ready := ResolveBubaoAssistantModel(pin, providers, "ready")
	if ready.Model != "gpt" || ready.Official || ready.FellBack || ready.ProviderID != "prov-other" {
		t.Fatalf("ready custom = %+v", ready)
	}
	if *pin != before {
		t.Fatalf("ready resolution rewrote the profile: %+v", *pin)
	}

	limited := ResolveBubaoAssistantModel(pin, providers, "rate_limited")
	if limited.Model != "auto" || !limited.Official || !limited.FellBack || limited.ProviderName != "MaClaw官方" {
		t.Fatalf("rate limited = %+v", limited)
	}
	if *pin != before {
		t.Fatalf("rate-limit fallback rewrote the profile: %+v", *pin)
	}

	down := ResolveBubaoAssistantModel(pin, providers, "unavailable")
	if down.Model != "auto" || !down.Official || !down.FellBack {
		t.Fatalf("unavailable = %+v", down)
	}
	if *pin != before {
		t.Fatalf("unavailable fallback rewrote the profile: %+v", *pin)
	}

	missing := &corelib.MaclawLLMProfile{ProviderID: "gone", Model: "gpt"}
	missingBefore := *missing
	fell := ResolveBubaoAssistantModel(missing, providers, "ready")
	if fell.Model != "auto" || !fell.FellBack || !fell.Official {
		t.Fatalf("missing provider = %+v", fell)
	}
	if *missing != missingBefore {
		t.Fatalf("missing-provider fallback rewrote the profile: %+v", *missing)
	}

	hubPin := &corelib.MaclawLLMProfile{ProviderID: "prov-hub", Model: "high", InheritAssistant: true}
	hubBefore := *hubPin
	kept := ResolveBubaoAssistantModel(hubPin, providers, "rate_limited")
	if kept.Model != "high" || !kept.Official || kept.FellBack || kept.ProviderID != "prov-hub" {
		t.Fatalf("hub band = %+v", kept)
	}
	if *hubPin != hubBefore {
		t.Fatalf("hub resolution rewrote the profile: %+v", *hubPin)
	}
}

func TestBubaoNormalizeProfile(t *testing.T) {
	if normalizeBubaoProfile(nil, nil) != nil {
		t.Fatal("nil profile materialized a row")
	}
	empty := &corelib.MaclawLLMProfile{InheritAssistant: true}
	if normalizeBubaoProfile(empty, nil) != nil {
		t.Fatal("empty profile materialized a row")
	}
	if !empty.InheritAssistant {
		t.Fatal("empty normalize mutated the input")
	}
	auto := &corelib.MaclawLLMProfile{Model: "AUTO", InheritAssistant: true}
	if normalizeBubaoProfile(auto, nil) != nil {
		t.Fatal("official auto materialized a row")
	}
	hubAuto := &corelib.MaclawLLMProfile{ProviderID: "hub-llm", Model: "auto", InheritAssistant: true}
	if normalizeBubaoProfile(hubAuto, nil) != nil {
		t.Fatal("hub auto materialized a row")
	}
	if !hubAuto.InheritAssistant {
		t.Fatal("hub auto normalize mutated the input")
	}
	hubHigh := &corelib.MaclawLLMProfile{ProviderID: "hub-llm", Model: "high", InheritAssistant: true}
	kept := normalizeBubaoProfile(hubHigh, nil)
	if kept == nil || kept == hubHigh || kept.Model != "high" || kept.InheritAssistant || kept.ProviderID != "hub-llm" {
		t.Fatalf("hub high = %+v", kept)
	}
	if !hubHigh.InheritAssistant {
		t.Fatal("hub high normalize mutated the input")
	}
	custom := &corelib.MaclawLLMProfile{ProviderID: "prov-other", Model: "gpt", InheritAssistant: true}
	copied := normalizeBubaoProfile(custom, []corelib.MaclawLLMProvider{{ID: "prov-other", Name: "Other"}})
	if copied == nil || copied == custom || copied.InheritAssistant || copied.Model != "gpt" || copied.ProviderID != "prov-other" {
		t.Fatalf("custom = %+v", copied)
	}
	if !custom.InheritAssistant {
		t.Fatal("custom normalize mutated the input")
	}
}

func TestBubaoResolveMethodNilApp(t *testing.T) {
	view, err := (*App)(nil).ResolveBubaoAssistantModel("unavailable")
	if err != nil {
		t.Fatal(err)
	}
	if view["model"] != "auto" || view["official"] != true || view["fell_back"] != false {
		t.Fatalf("nil app resolve = %#v", view)
	}
}

func TestBubaoWorkingPetShowsRagdollThenRestoresPenguin(t *testing.T) {
	win := &mockFloatingWindow{}
	manager := &FloatingAssistantManager{window: win}
	cfg := corelib.AppConfig{PetSkin: "penguin", PetEnabled: false}
	manager.ApplyBubaoWorkingPet(cfg, true)
	if win.skin != "ragdoll" || win.createCalls != 1 || !win.shown {
		t.Fatalf("working pet skin=%q creates=%d shown=%v", win.skin, win.createCalls, win.shown)
	}
	if cfg.PetSkin != "penguin" || cfg.PetEnabled {
		t.Fatalf("working mutated config skin=%q enabled=%v", cfg.PetSkin, cfg.PetEnabled)
	}
	manager.ApplyBubaoWorkingPet(cfg, false)
	if win.skin != "penguin" || !win.destroyed || manager.visible {
		t.Fatalf("restored skin=%q destroyed=%v visible=%v", win.skin, win.destroyed, manager.visible)
	}
	if cfg.PetSkin != "penguin" || cfg.PetEnabled {
		t.Fatalf("restore mutated config skin=%q enabled=%v", cfg.PetSkin, cfg.PetEnabled)
	}
}

func TestBubaoWorkingPetKeepsAnAlreadyVisiblePet(t *testing.T) {
	win := &mockFloatingWindow{created: true, shown: true}
	manager := &FloatingAssistantManager{window: win, visible: true}
	cfg := corelib.AppConfig{PetSkin: "custom-cat", PetEnabled: true}
	manager.ApplyBubaoWorkingPet(cfg, true)
	if win.skin != "ragdoll" || win.createCalls != 0 || win.destroyed {
		t.Fatalf("visible override skin=%q creates=%d destroyed=%v", win.skin, win.createCalls, win.destroyed)
	}
	manager.ApplyBubaoWorkingPet(cfg, false)
	if win.skin != "custom-cat" || win.destroyed || !win.shown || !manager.visible {
		t.Fatalf("visible restore skin=%q destroyed=%v shown=%v visible=%v", win.skin, win.destroyed, win.shown, manager.visible)
	}
	if cfg.PetSkin != "custom-cat" {
		t.Fatalf("visible restore mutated config skin=%q", cfg.PetSkin)
	}
}

func TestBubaoWorkingPetSecondStartDoesNotReplaceSavedSkin(t *testing.T) {
	win := &mockFloatingWindow{}
	manager := &FloatingAssistantManager{window: win}
	manager.ApplyBubaoWorkingPet(corelib.AppConfig{PetSkin: "penguin", PetEnabled: false}, true)
	manager.ApplyBubaoWorkingPet(corelib.AppConfig{PetSkin: "fox", PetEnabled: true}, true)
	for _, skin := range win.skins {
		if skin == "fox" {
			t.Fatalf("second start pushed the new skin: %v", win.skins)
		}
	}
	manager.ApplyBubaoWorkingPet(corelib.AppConfig{PetSkin: "fox", PetEnabled: true}, false)
	if win.skin != "penguin" {
		t.Fatalf("stop restored %q, skins=%v", win.skin, win.skins)
	}
}

func TestBubaoSetPetWorkingNilAppDoesNotPanic(t *testing.T) {
	(*App)(nil).SetBubaoPetWorking(true)
	(*App)(nil).SetBubaoPetWorking(false)
}
