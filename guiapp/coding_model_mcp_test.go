package guiapp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestCodingModelMCP(t *testing.T) {
	prevPrompt := mcpProgrammingPromptFunc
	t.Cleanup(func() { mcpProgrammingPromptFunc = prevPrompt })
	mcpProgrammingPromptFunc = func(*App, context.Context, AIAssistantSendRequest, AIAssistantExternalCallbacks) (*IMAgentResponse, error) {
		return &IMAgentResponse{}, nil
	}
	app := newTaskLLMTestApp(t)
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range cfg.MaclawLLMProviders {
		if cfg.MaclawLLMProviders[i].ID != "local" && cfg.MaclawLLMProviders[i].Name != "Local" {
			continue
		}
		cfg.MaclawLLMProviders[i].Models = append(cfg.MaclawLLMProviders[i].Models,
			"review-model", "coder-model", "round-review", "round-coder")
		found = true
	}
	if !found {
		t.Fatal("local provider missing")
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	app.ensureMemoryStore()
	if app.memoryStore == nil || app.memoryStore.ProjectIndex() == nil {
		t.Fatal("memory store was not initialized")
	}

	t.Run("separate pairs", func(t *testing.T) {
		work := t.TempDir()
		created, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:           "编程",
			Mode:           taskCodingDevTag,
			WorkingDir:     work,
			ReviewProvider: "Local",
			ReviewModel:    "review-model",
			CodingProvider: "Local",
			CodingModel:    "coder-model",
		})
		if err != nil {
			t.Fatal(err)
		}
		if created.Status != mcpStatusIdle {
			t.Fatalf("empty prompt started a round: %+v", created)
		}
		id, model := app.memoryStore.ProjectIndex().TaskLLM(created.ProjectPath)
		if id != "local" || model != "review-model" {
			t.Fatalf("review pin = %q %q", id, model)
		}
		cid, cmodel := app.memoryStore.ProjectIndex().TaskCodingLLM(created.ProjectPath)
		if cid != "local" || cmodel != "coder-model" {
			t.Fatalf("coding pin = %q %q", cid, cmodel)
		}
		got, err := app.mcpGetTask(context.Background(), created.ProjectPath, "")
		if err != nil {
			t.Fatal(err)
		}
		if got.Provider != "Local" || got.Model != "review-model" || got.CodingProvider != "Local" || got.CodingModel != "coder-model" || got.CodingFollows {
			t.Fatalf("read = %+v", got)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"coding_follows":false`) || !strings.Contains(string(raw), `"coding_model":"coder-model"`) {
			t.Fatalf("json %s", raw)
		}
	})

	t.Run("legacy provider becomes the coding base", func(t *testing.T) {
		created, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:       "旧编程",
			Mode:       taskCodingDevTag,
			WorkingDir: t.TempDir(),
			Provider:   "Local",
			Model:      "review-model",
		})
		if err != nil {
			t.Fatal(err)
		}
		// The legacy pair is the base the task runs on: the coding pin. The
		// review slot stays empty and follows it.
		if id, model := app.memoryStore.ProjectIndex().TaskLLM(created.ProjectPath); id != "" || model != "" {
			t.Fatalf("review pin = %q %q", id, model)
		}
		if cid, cmodel := app.memoryStore.ProjectIndex().TaskCodingLLM(created.ProjectPath); cid != "local" || cmodel != "review-model" {
			t.Fatalf("coding pin stored %q %q", cid, cmodel)
		}
		got, err := app.mcpGetTask(context.Background(), created.ProjectPath, "")
		if err != nil {
			t.Fatal(err)
		}
		if got.Provider != "Local" || got.Model != "review-model" || got.CodingProvider != "Local" || got.CodingModel != "review-model" || got.CodingFollows {
			t.Fatalf("legacy read = %+v", got)
		}
	})

	t.Run("model without provider is rejected", func(t *testing.T) {
		_, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:        "缺服务商",
			Mode:        taskCodingDevTag,
			WorkingDir:  t.TempDir(),
			ReviewModel: "review-model",
		})
		if err == nil || !strings.Contains(err.Error(), "指定模型时必须同时指定服务商") {
			t.Fatalf("model only: %v", err)
		}
	})

	t.Run("provider without model uses the default", func(t *testing.T) {
		created, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:           "默认模型",
			Mode:           taskCodingDevTag,
			WorkingDir:     t.TempDir(),
			ReviewProvider: "Local",
		})
		if err != nil {
			t.Fatal(err)
		}
		// Naming the review provider is an explicit review choice: the
		// provider's default model pins the review slot.
		if id, model := app.memoryStore.ProjectIndex().TaskLLM(created.ProjectPath); id != "local" || model != "assistant-model" {
			t.Fatalf("review pin = %q %q", id, model)
		}
		got, err := app.mcpGetTask(context.Background(), created.ProjectPath, "")
		if err != nil {
			t.Fatal(err)
		}
		if got.Provider != "Local" || got.Model != "assistant-model" || got.CodingModel != "assistant-model" || !got.CodingFollows {
			t.Fatalf("default read = %+v", got)
		}
	})

	t.Run("chat keeps one general pair", func(t *testing.T) {
		_, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:           "会话审查",
			Mode:           "chat",
			ReviewProvider: "Local",
			ReviewModel:    "review-model",
		})
		if err == nil || !strings.Contains(err.Error(), "会话任务只设置一个通用模型") {
			t.Fatalf("chat review: %v", err)
		}
		created, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:     "会话",
			Mode:     "chat",
			Provider: "Local",
			Model:    "assistant-model",
		})
		if err != nil {
			t.Fatal(err)
		}
		if created.CodingProvider != "" || created.CodingModel != "" || created.CodingFollows {
			t.Fatalf("chat create = %+v", created)
		}
		ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{CodingProvider: "Local", CodingModel: "coder-model"})
		if _, err := app.mcpSendCommand(ctx, created.ProjectPath, "换编码", "", "req-chat-coding", false); err == nil || !strings.Contains(err.Error(), "会话任务只设置一个通用模型") {
			t.Fatalf("chat send: %v", err)
		}
	})

	t.Run("cloud and remote device reject model fields", func(t *testing.T) {
		_, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:           "云端",
			Location:       "cloud",
			Mode:           "chat",
			CodingProvider: "Local",
			CodingModel:    "coder-model",
		})
		if err == nil || !strings.Contains(err.Error(), "云端 agent 的模型由云端实例决定，不要传 provider 或 model") {
			t.Fatalf("cloud create: %v", err)
		}
		_, err = app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:     "远程设备",
			Location: "remote_device",
			GrantID:  "grant-1",
			Mode:     "chat",
			Provider: "Local",
			Model:    "review-model",
		})
		if err == nil || !strings.Contains(err.Error(), "远程设备上的模型由对方电脑决定，不要传 provider 或 model") {
			t.Fatalf("remote create: %v", err)
		}
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: "cloud-task",
			Name:        "云端",
			Mode:        "chat",
			Status:      mcpStatusIdle,
			Location:    mcpLocationCloud,
			GrantID:     "grant-cloud",
		})
		ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{CodingProvider: "Local", CodingModel: "coder-model"})
		if _, err := app.mcpSendCommand(ctx, "cloud-task", "继续", "", "req-cloud-model", false); err == nil || !strings.Contains(err.Error(), "云端 agent 的模型由云端实例决定，不要传 provider 或 model") {
			t.Fatalf("cloud send: %v", err)
		}
	})

	t.Run("ssh coding create accepts both pairs before the connection", func(t *testing.T) {
		_, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:           "远端编程",
			Mode:           taskRemoteCodingDevTag,
			ReviewProvider: "Local",
			ReviewModel:    "review-model",
			CodingProvider: "Local",
			CodingModel:    "coder-model",
		})
		if err == nil || !strings.Contains(err.Error(), "远程编程需要 ssh_host") || strings.Contains(err.Error(), "服务商没有这个模型") {
			t.Fatalf("ssh create: %v", err)
		}
	})

	t.Run("later command changes only that round", func(t *testing.T) {
		created, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
			Name:           "分轮",
			Mode:           taskCodingDevTag,
			WorkingDir:     t.TempDir(),
			ReviewProvider: "Local",
			ReviewModel:    "review-model",
			CodingProvider: "Local",
			CodingModel:    "coder-model",
		})
		if err != nil {
			t.Fatal(err)
		}
		path := created.ProjectPath
		onlyModel := mcpContextWithOpts(context.Background(), mcpCallOpts{CodingModel: "round-coder"})
		if _, err := app.mcpSendCommand(onlyModel, path, "缺服务商", "", "req-half", false); err == nil || !strings.Contains(err.Error(), "指定模型时必须同时指定服务商") {
			t.Fatalf("coding model only: %v", err)
		}
		codingRound := mcpContextWithOpts(context.Background(), mcpCallOpts{CodingProvider: "Local", CodingModel: "round-coder"})
		sent, err := app.mcpSendCommand(codingRound, path, "只改这一轮编码", "", "req-coding-round", true)
		if err != nil {
			t.Fatal(err)
		}
		if sent.Provider != "Local" || sent.Model != "round-coder" || sent.CodingProvider != "Local" || sent.CodingModel != "round-coder" || sent.CodingFollows {
			t.Fatalf("coding round = %+v", sent)
		}
		// The unpinned review role follows the round's coding slot, but the
		// stored pins stay untouched.
		if id, model := app.memoryStore.ProjectIndex().TaskLLM(path); id != "local" || model != "review-model" {
			t.Fatalf("review pin changed %q %q", id, model)
		}
		if cid, cmodel := app.memoryStore.ProjectIndex().TaskCodingLLM(path); cid != "local" || cmodel != "coder-model" {
			t.Fatalf("coding pin changed %q %q", cid, cmodel)
		}
		pin, ok := app.mcpPinNames(path)
		if !ok || pin.ProviderName != "Local" || pin.Model != "review-model" || !pin.CodingSet || pin.CodingModel != "coder-model" {
			t.Fatalf("memory pin = %+v ok=%v", pin, ok)
		}
		followed, err := app.mcpSendCommand(context.Background(), path, "回到钉选", "", "req-follow-pin", true)
		if err != nil {
			t.Fatal(err)
		}
		if followed.Model != "review-model" || followed.CodingModel != "coder-model" || followed.CodingModel == "round-coder" || followed.CodingFollows {
			t.Fatalf("follow-up = %+v", followed)
		}
		reviewRound := mcpContextWithOpts(context.Background(), mcpCallOpts{ReviewProvider: "Local", ReviewModel: "round-review"})
		reviewed, err := app.mcpSendCommand(reviewRound, path, "只改这一轮审查", "", "req-review-round", true)
		if err != nil {
			t.Fatal(err)
		}
		// A review-only round no longer drags coding: the coding pin stays
		// the base and the round only upgrades the review role.
		if reviewed.Provider != "Local" || reviewed.Model != "round-review" || reviewed.CodingFollows || reviewed.CodingModel != "coder-model" {
			t.Fatalf("review round = %+v", reviewed)
		}
		if cid, cmodel := app.memoryStore.ProjectIndex().TaskCodingLLM(path); cid != "local" || cmodel != "coder-model" {
			t.Fatalf("review round rewrote the coding pin %q %q", cid, cmodel)
		}
	})

	t.Run("ssh coding command accepts a round pair", func(t *testing.T) {
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: "ssh-task",
			Name:        "远端",
			Mode:        taskRemoteCodingDevTag,
			Status:      mcpStatusIdle,
			Location:    mcpLocationLocal,
		})
		app.mcpRememberPin("ssh-task", "Local", "review-model")
		ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{
			ReviewProvider: "Local",
			ReviewModel:    "round-review",
			CodingProvider: "Local",
			CodingModel:    "round-coder",
		})
		sent, err := app.mcpSendCommand(ctx, "ssh-task", "远端这一轮", "", "req-ssh-round", true)
		if err != nil {
			t.Fatal(err)
		}
		if sent.Model != "round-review" || sent.CodingModel != "round-coder" || sent.CodingFollows {
			t.Fatalf("ssh round = %+v", sent)
		}
		pin, ok := app.mcpPinNames("ssh-task")
		if !ok || pin.Model != "review-model" || pin.CodingSet {
			t.Fatalf("ssh pin = %+v ok=%v", pin, ok)
		}
	})
}

func TestCodingModelProfilesKeepImplementEmpty(t *testing.T) {
	raw := []byte(`{"version":1,"assistant":{"provider_id":"local","model":"assistant-model"},"coding":{"provider_id":"local","model":"saved-coding"}}`)
	var profiles corelib.MaclawLLMProfiles
	if err := json.Unmarshal(raw, &profiles); err != nil {
		t.Fatal(err)
	}
	if profiles.Coding.Model != "saved-coding" || profiles.CodingImplement.ProviderID != "" || profiles.CodingImplement.Model != "" {
		t.Fatalf("legacy profiles = %+v implement %+v", profiles.Coding, profiles.CodingImplement)
	}
}
