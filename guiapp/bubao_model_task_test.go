package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	coreconfig "github.com/RapidAI/CodeClaw/corelib/config"
)

// 布宝按任务选模型：一件活可以自己挑模型，挑不动就回落并且说清楚。
//
// 分界线只有两条：**挑的那个服务商真的被用上了**，以及**没挑成的时候
// 不许静默** —— 板面必须能说清「你选的那个没赶上，它跑的是哪个」。

// bubaoModelTaskCatalog is the provider list the model tests resolve
// against: the official service plus one ordinary provider.
func bubaoModelTaskCatalog() []corelib.MaclawLLMProvider {
	return []corelib.MaclawLLMProvider{
		{
			ID: "official", Name: "MaClaw官方", Model: "auto",
			Models: []string{"auto", "high"}, IsHubService: true, ConnectionTestPassed: true,
		},
		{
			ID: "deepseek", Name: "DeepSeek", Model: "deepseek-chat",
			Models: []string{"deepseek-chat", "deepseek-reasoner"}, ConnectionTestPassed: true,
		},
	}
}

// newBubaoModelTaskApp fakes the provider catalog and the create call so
// the "pick a model → create the task" half can be exercised offline.
func newBubaoModelTaskApp(t *testing.T) (*App, *mcpCreateArgs) {
	t.Helper()
	prevCatalog, prevCreate := bubaoProviderCatalogFunc, bubaoCreateTaskFn
	prevPairing := bubaoTaskModelPairingFunc
	t.Cleanup(func() {
		bubaoProviderCatalogFunc = prevCatalog
		bubaoCreateTaskFn = prevCreate
		bubaoTaskModelPairingFunc = prevPairing
	})
	bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
		return bubaoModelTaskCatalog(), "MaClaw官方"
	}
	bubaoTaskModelPairingFunc = func(a *App) corelib.BubaoModelPairingConfig {
		return corelib.BubaoModelPairingConfig{}
	}
	got := &mcpCreateArgs{}
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		*got = args
		view := mcpTaskView{ProjectPath: "D:/work/tasks/model-pick", Status: "running", Name: args.Name}
		// 真 create 会把解析出来的那一对盖在 view 上（mcpStampResolvedModels）。
		if args.Provider != "" && args.Model != "" {
			view.Provider = args.Provider
			view.Model = args.Model
			view.ProviderRequested = args.Provider
			view.ModelRequested = args.Model
			view.ProviderEffective = args.Provider
			view.ModelEffective = args.Model
		}
		return view, nil
	}
	return &App{}, got
}

// 挑得到：那个服务商真的被送进 create，板面拿得到生效的那一对。
func TestBubaoCreateRoutedTaskCarriesTheModelPick(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
		Provider: "DeepSeek", Model: "deepseek-reasoner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "DeepSeek" || got.Model != "deepseek-reasoner" {
		t.Fatalf("create args = %+v", got)
	}
	if result["provider"] != "DeepSeek" || result["model"] != "deepseek-reasoner" {
		t.Fatalf("effective model = %#v", result)
	}
	if result["provider_requested"] != "DeepSeek" || result["model_requested"] != "deepseek-reasoner" {
		t.Fatalf("requested model = %#v", result)
	}
	if result["model_fell_back"] != false {
		t.Fatalf("a honored pick must not be marked as fallen back: %#v", result)
	}
}

// 没挑：任务照旧走它自己的默认，板上不留「挑过」的痕迹。
func TestBubaoCreateRoutedTaskWithoutAPickStaysDefault(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "" || got.Model != "" {
		t.Fatalf("an unpicked task must not carry a model: %+v", got)
	}
	if _, ok := result["model_fell_back"]; ok {
		t.Fatalf("an unpicked task must not be marked: %#v", result)
	}
	if result["provider"] != "" || result["model"] != "" {
		t.Fatalf("an unpicked task has no model to show: %#v", result)
	}
}

// 挑不动（服务商没了）：活照样建起来，跑默认那个，并且**明说**回落了。
func TestBubaoCreateRoutedTaskFallsBackWhenTheProviderIsGone(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
		Provider: "已经没了的服务商", Model: "some-model",
	})
	if err != nil {
		t.Fatalf("an unusable pick must not fail the task: %v", err)
	}
	if got.Provider != "MaClaw官方" || got.Model != "auto" {
		t.Fatalf("the task must fall back to the default pair: %+v", got)
	}
	if result["model_fell_back"] != true {
		t.Fatalf("the fallback must be marked: %#v", result)
	}
	if reason, _ := result["model_fell_back_reason"].(string); reason == "" {
		t.Fatalf("the fallback must say why: %#v", result)
	}
	// 挑的那个要留着：板面得说清「你选的是它，实际跑的是另一个」。
	if result["provider_requested"] != "已经没了的服务商" {
		t.Fatalf("the requested pair must survive the fallback: %#v", result)
	}
	if result["provider"] != "MaClaw官方" || result["model"] != "auto" {
		t.Fatalf("the effective pair must be the default: %#v", result)
	}
}

// 挑得到服务商、挑不到那个模型：同样回落，同样明说。
func TestBubaoCreateRoutedTaskFallsBackWhenTheModelIsGone(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
		Provider: "DeepSeek", Model: "已经下线的模型",
	})
	if err != nil {
		t.Fatalf("an unusable model must not fail the task: %v", err)
	}
	if got.Provider != "MaClaw官方" || got.Model != "auto" {
		t.Fatalf("the task must fall back to the default pair: %+v", got)
	}
	if result["model_fell_back"] != true {
		t.Fatalf("the fallback must be marked: %#v", result)
	}
	if reason, _ := result["model_fell_back_reason"].(string); !strings.Contains(reason, "模型") {
		t.Fatalf("the reason must name the model problem: %q", reason)
	}
}

// 附件那一路也要带着模型：先建再送，首条指令跑的还是它。
func TestBubaoCreateRoutedTaskWithAttachmentsKeepsTheModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	prevCreate, prevSend := bubaoCreateTaskFn, bubaoSendCommandFn
	prevMkdir, prevUpload := bubaoCloudMkdirFn, bubaoCloudUploadFileFn
	prevCatalog := bubaoProviderCatalogFunc
	t.Cleanup(func() {
		bubaoCreateTaskFn, bubaoSendCommandFn = prevCreate, prevSend
		bubaoCloudMkdirFn, bubaoCloudUploadFileFn = prevMkdir, prevUpload
		bubaoProviderCatalogFunc = prevCatalog
	})
	bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
		return bubaoModelTaskCatalog(), "MaClaw官方"
	}
	var created mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		created = args
		return mcpTaskView{ProjectPath: "cloud-agent/cag_1/task_1", Location: mcpLocationCloud, Status: mcpStatusIdle, Name: args.Name}, nil
	}
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error { return nil }
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		return nil
	}
	bubaoSendCommandFn = func(a *App, projectPath, command string) (mcpTaskView, error) {
		// 送出去的那一轮不重说模型：钉在任务上的那对就是它跑的那一对。
		return mcpTaskView{ProjectPath: projectPath, Location: mcpLocationCloud, Status: mcpStatusRunning, Name: "整理"}, nil
	}
	result, err := (&App{}).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理", Prompt: "整理 " + path, Mode: "chat", Location: "cloud",
		CloudAgentID: "cag_1", Attachments: []string{path},
		Provider: "DeepSeek", Model: "deepseek-reasoner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Provider != "DeepSeek" || created.Model != "deepseek-reasoner" {
		t.Fatalf("create args = %+v", created)
	}
	if result["provider"] != "DeepSeek" || result["model"] != "deepseek-reasoner" {
		t.Fatalf("the model must survive the attachment path: %#v", result)
	}
	if result["model_fell_back"] != false {
		t.Fatalf("an honored pick must not be marked as fallen back: %#v", result)
	}
}

// 纯解析那一层：不落任务，只看「挑的 → 跑的」这一对。
func TestBubaoResolveTaskModelFromKeepsThePick(t *testing.T) {
	pick := bubaoResolveTaskModelFrom(bubaoModelTaskCatalog(), "MaClaw官方", "DeepSeek", "deepseek-reasoner")
	if pick.FellBack {
		t.Fatalf("a usable pick must not fall back: %+v", pick)
	}
	if pick.Provider != "DeepSeek" || pick.Model != "deepseek-reasoner" {
		t.Fatalf("resolved pair = %+v", pick)
	}
	if pick.RequestedProvider != "DeepSeek" || pick.RequestedModel != "deepseek-reasoner" {
		t.Fatalf("requested pair = %+v", pick)
	}
}

// 只挑服务商、不挑模型：那个服务商的默认模型顶上。
func TestBubaoResolveTaskModelFromFillsTheProvidersDefault(t *testing.T) {
	pick := bubaoResolveTaskModelFrom(bubaoModelTaskCatalog(), "MaClaw官方", "DeepSeek", "")
	if pick.FellBack {
		t.Fatalf("a provider-only pick must not fall back: %+v", pick)
	}
	if pick.Provider != "DeepSeek" || pick.Model != "deepseek-chat" {
		t.Fatalf("resolved pair = %+v", pick)
	}
}

// 没挑就是没挑：不解析、不标记、不回落。
func TestBubaoResolveTaskModelFromWithoutAPickDoesNothing(t *testing.T) {
	pick := bubaoResolveTaskModelFrom(bubaoModelTaskCatalog(), "MaClaw官方", "", "")
	if pick.Provider != "" || pick.Model != "" || pick.FellBack {
		t.Fatalf("an empty pick must stay empty: %+v", pick)
	}
}

// --- P1-1 模型搭配预设 + 全局默认任务模型 ---

func withBubaoPairing(t *testing.T, pairing corelib.BubaoModelPairingConfig) {
	t.Helper()
	prev := bubaoTaskModelPairingFunc
	bubaoTaskModelPairingFunc = func(a *App) corelib.BubaoModelPairingConfig { return pairing }
	t.Cleanup(func() { bubaoTaskModelPairingFunc = prev })
}

// 配置字段按最新 Schema 规则落地：反射 Schema 元数据齐备、面板归属明确、
// 结构化显式 case 与 schemaConfigStructuredSwitchKeys 成对存在。
func TestBubaoModelPairingConfigPatchValidatesAndPersists(t *testing.T) {
	meta, ok := bubaoConfigSchemaFieldMap()["bubao_model_pairing"]
	if !ok {
		t.Fatal("bubao_model_pairing missing from reflected schema")
	}
	if meta.Type != "object" || !meta.Mutable || meta.Secret || meta.RestartRequired {
		t.Fatalf("schema metadata = %+v", meta)
	}
	if meta.Scope != coreconfig.AppConfigScopeGUIOnly || meta.Title == "" || meta.Description == "" || meta.HeadlessSupport || meta.UserWebVisible {
		t.Fatalf("schema ownership/labels = %+v", meta)
	}
	if coreconfig.IsAvailableInMaClawSrv("bubao_model_pairing") || coreconfig.IsUserWebVisibleField("bubao_model_pairing") {
		t.Fatal("bubao_model_pairing is a desktop workbench setting")
	}
	if !bubaoConfigFieldPatchable("bubao_model_pairing") || !schemaConfigStructuredSwitchKeys["bubao_model_pairing"] {
		t.Fatal("structured switch registration and patchable flag must be paired")
	}

	app := &App{testHomeDir: t.TempDir()}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	// 非法枚举值走显式分支被拒，而不是被通用 Schema 分支整块覆盖。
	_, err := app.PatchConfigFields(map[string]interface{}{"bubao_model_pairing": map[string]interface{}{
		"preset":    "turbo",
		"assistant": map[string]interface{}{"provider": "MaClaw官方", "model": "auto"},
		"task":      map[string]interface{}{"provider": "MaClaw官方", "model": "high"},
	}})
	if err == nil || !strings.Contains(err.Error(), "quick|balanced|max|custom") {
		t.Fatalf("invalid preset must be rejected by the explicit branch, err = %v", err)
	}
	if saved, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig after rejected patch: %v", err)
	} else if saved.BubaoModelPairing.Assigned() {
		t.Fatalf("rejected patch must not persist: %+v", saved.BubaoModelPairing)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_model_pairing": map[string]interface{}{
		"preset":    "balanced",
		"assistant": map[string]interface{}{"provider": "MaClaw官方", "model": "auto"},
		"task":      map[string]interface{}{"provider": "DeepSeek", "model": "deepseek-reasoner"},
	}}); err != nil {
		t.Fatalf("PatchConfigFields(valid): %v", err)
	}
	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig after patch: %v", err)
	}
	if saved.BubaoModelPairing.Preset != "balanced" ||
		saved.BubaoModelPairing.Assistant.Provider != "MaClaw官方" ||
		saved.BubaoModelPairing.Assistant.Model != "auto" ||
		saved.BubaoModelPairing.Task.Provider != "DeepSeek" ||
		saved.BubaoModelPairing.Task.Model != "deepseek-reasoner" {
		t.Fatalf("saved pairing = %+v", saved.BubaoModelPairing)
	}

	// config.schema 读模型必须把该键标成 patchable 并给出面板归属。
	out, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "config.schema"})
	if err != nil {
		t.Fatalf("config.schema: %v", err)
	}
	items, _ := out["items"].([]map[string]interface{})
	var schemaItem map[string]interface{}
	for _, item := range items {
		if item["key"] == "bubao_model_pairing" {
			schemaItem = item
			break
		}
	}
	if schemaItem == nil {
		t.Fatal("bubao_model_pairing missing from config.schema")
	}
	if patchable, _ := schemaItem["patchable"].(bool); !patchable {
		t.Fatalf("config.schema must mark bubao_model_pairing patchable: %#v", schemaItem)
	}
	if schemaItem["tab"] != "llm" {
		t.Fatalf("config.schema tab = %#v, want llm", schemaItem["tab"])
	}

	// 空对象 = 清空搭配，回到缺失字段的老行为。
	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_model_pairing": map[string]interface{}{}}); err != nil {
		t.Fatalf("PatchConfigFields(clear): %v", err)
	}
	if saved, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig after clear: %v", err)
	} else if saved.BubaoModelPairing.Assigned() {
		t.Fatalf("empty pairing must clear the saved value: %+v", saved.BubaoModelPairing)
	}
}

// 没临时挑模型时新任务沿用保存的搭配任务半；落盘的是实际生效的那一对。
func TestBubaoCreateRoutedTaskUsesPairingWhenNoPick(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	withBubaoPairing(t, corelib.BubaoModelPairingConfig{
		Preset:    "balanced",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-reasoner"},
	})
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "DeepSeek" || got.Model != "deepseek-reasoner" {
		t.Fatalf("create args = %+v", got)
	}
	if result["provider"] != "DeepSeek" || result["model"] != "deepseek-reasoner" {
		t.Fatalf("effective model = %#v", result)
	}
	if result["model_fell_back"] != false {
		t.Fatalf("a usable pairing must not be marked fallen back: %#v", result)
	}
}

// 输入区临时挑模型只影响下一件活：盖过搭配，不动保存的搭配。
func TestBubaoCreateRoutedTaskExplicitPickOverridesPairing(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	pairing := corelib.BubaoModelPairingConfig{
		Preset:    "balanced",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-chat"},
	}
	withBubaoPairing(t, pairing)
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
		Provider: "MaClaw官方", Model: "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "MaClaw官方" || got.Model != "high" {
		t.Fatalf("explicit pick must win: %+v", got)
	}
	if result["provider_requested"] != "MaClaw官方" || result["model_requested"] != "high" {
		t.Fatalf("requested pair = %#v", result)
	}
	if pairing.Task.Provider != "DeepSeek" || pairing.Task.Model != "deepseek-chat" {
		t.Fatalf("stored pairing mutated: %+v", pairing)
	}
}

// 搭配里的服务商不可用：任务回落并显式标「已回落」，不静默。
func TestBubaoCreateRoutedTaskPairingFallbackIsExplicit(t *testing.T) {
	app, got := newBubaoModelTaskApp(t)
	withBubaoPairing(t, corelib.BubaoModelPairingConfig{
		Preset:    "custom",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "已经没了的服务商", Model: "some-model"},
	})
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "写海报", Prompt: "写海报", Mode: "chat", Location: "local",
	})
	if err != nil {
		t.Fatalf("an unusable pairing must not fail the task: %v", err)
	}
	if got.Provider != "MaClaw官方" || got.Model != "auto" {
		t.Fatalf("the task must fall back to the default pair: %+v", got)
	}
	if result["model_fell_back"] != true {
		t.Fatalf("pairing fallback must be marked: %#v", result)
	}
	if reason, _ := result["model_fell_back_reason"].(string); reason == "" {
		t.Fatalf("pairing fallback must say why: %#v", result)
	}
	if result["provider_requested"] != "已经没了的服务商" || result["model_requested"] != "some-model" {
		t.Fatalf("requested pair must survive fallback: %#v", result)
	}
}

// 附件路径同样沿用搭配：先建再送，建出来的任务钉的是搭配那一对。
func TestBubaoCreateRoutedTaskWithAttachmentsUsesPairing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	prevCreate, prevSend := bubaoCreateTaskFn, bubaoSendCommandFn
	prevMkdir, prevUpload := bubaoCloudMkdirFn, bubaoCloudUploadFileFn
	prevCatalog := bubaoProviderCatalogFunc
	t.Cleanup(func() {
		bubaoCreateTaskFn, bubaoSendCommandFn = prevCreate, prevSend
		bubaoCloudMkdirFn, bubaoCloudUploadFileFn = prevMkdir, prevUpload
		bubaoProviderCatalogFunc = prevCatalog
	})
	bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
		return bubaoModelTaskCatalog(), "MaClaw官方"
	}
	withBubaoPairing(t, corelib.BubaoModelPairingConfig{
		Preset:    "balanced",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-reasoner"},
	})
	var created mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		created = args
		return mcpTaskView{ProjectPath: "cloud-agent/cag_1/task_1", Location: mcpLocationCloud, Status: mcpStatusIdle, Name: args.Name}, nil
	}
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error { return nil }
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		return nil
	}
	bubaoSendCommandFn = func(a *App, projectPath, command string) (mcpTaskView, error) {
		return mcpTaskView{ProjectPath: projectPath, Location: mcpLocationCloud, Status: mcpStatusRunning, Name: "整理"}, nil
	}
	result, err := (&App{}).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理", Prompt: "整理 " + path, Mode: "chat", Location: "cloud",
		CloudAgentID: "cag_1", Attachments: []string{path},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Provider != "DeepSeek" || created.Model != "deepseek-reasoner" {
		t.Fatalf("attachment path must use the pairing: %+v", created)
	}
	if result["provider"] != "DeepSeek" || result["model"] != "deepseek-reasoner" || result["model_fell_back"] != false {
		t.Fatalf("stamped model = %#v", result)
	}
}

// 助手模型优先级：pairing.assistant → 原 pin → 官方 auto；不可用显式回落。
func TestBubaoPairingAssistantPriority(t *testing.T) {
	providers := bubaoModelTaskCatalog()
	pin := &corelib.MaclawLLMProfile{ProviderID: "deepseek", Model: "deepseek-chat"}

	pairing := corelib.BubaoModelPairingConfig{
		Preset:    "balanced",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-reasoner"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-chat"},
	}
	chosen := ResolveBubaoPairingAssistantModel(pairing, pin, providers, "ready")
	if chosen.Official || chosen.FellBack || chosen.Model != "deepseek-reasoner" || chosen.ProviderID == "" {
		t.Fatalf("pairing assistant must win over the pin: %+v", chosen)
	}

	hubPairing := corelib.BubaoModelPairingConfig{
		Preset:    "max",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "high"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "high"},
	}
	hubChoice := ResolveBubaoPairingAssistantModel(hubPairing, pin, providers, "rate_limited")
	if !hubChoice.Official || hubChoice.FellBack || hubChoice.Model != "high" {
		t.Fatalf("hub band pairing = %+v", hubChoice)
	}

	gone := corelib.BubaoModelPairingConfig{
		Preset:    "custom",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "已经没了的服务商", Model: "x"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
	}
	fell := ResolveBubaoPairingAssistantModel(gone, pin, providers, "ready")
	if !fell.Official || !fell.FellBack || fell.Model != "auto" {
		t.Fatalf("missing pairing provider must fall back explicitly: %+v", fell)
	}

	base := ResolveBubaoPairingAssistantModel(corelib.BubaoModelPairingConfig{}, pin, providers, "ready")
	if base.Official || base.Model != "deepseek-chat" {
		t.Fatalf("without a pairing the pin must still be used: %+v", base)
	}
}

// 设置读模型：解析实际组合、不可用标失效、三档预设给出具体组合。
func TestBubaoModelPairingViewResolvesAndMarksUnavailable(t *testing.T) {
	providers := bubaoModelTaskCatalog()
	view := bubaoModelPairingView(corelib.BubaoModelPairingConfig{
		Preset:    "balanced",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-reasoner"},
	}, nil, providers, "MaClaw官方", "")
	if view["saved"] != true || view["available"] != true {
		t.Fatalf("usable pairing view = %#v", view)
	}
	task, _ := view["task"].(map[string]any)
	if task["provider"] != "DeepSeek" || task["model"] != "deepseek-reasoner" || task["fell_back"] != false {
		t.Fatalf("resolved task = %#v", task)
	}
	presets, _ := view["presets"].([]map[string]any)
	if len(presets) != 3 {
		t.Fatalf("presets = %#v", presets)
	}
	wantPresets := []string{"quick", "balanced", "max"}
	for i, preset := range presets {
		if preset["preset"] != wantPresets[i] {
			t.Fatalf("preset[%d] = %#v", i, preset)
		}
		taskEntry, _ := preset["task"].(corelib.BubaoModelPairingEntry)
		if !taskEntry.Assigned() {
			t.Fatalf("preset %v missing task combo: %#v", preset["preset"], preset)
		}
	}
	maxTask, _ := presets[2]["task"].(corelib.BubaoModelPairingEntry)
	if maxTask.Model != "high" || maxTask.Provider != "MaClaw官方" {
		t.Fatalf("max preset should pick the official high band from the catalog: %+v", maxTask)
	}

	bad := bubaoModelPairingView(corelib.BubaoModelPairingConfig{
		Preset:    "custom",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "MaClaw官方", Model: "auto"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "已经没了的服务商", Model: "some-model"},
	}, nil, providers, "MaClaw官方", "")
	if bad["available"] != false {
		t.Fatalf("unusable pairing must be marked unavailable: %#v", bad)
	}
	badTask, _ := bad["task"].(map[string]any)
	if badTask["fell_back"] != true || badTask["model_fell_back_reason"] == "" {
		t.Fatalf("unusable task must say it fell back: %#v", badTask)
	}
	if badTask["provider"] != "MaClaw官方" || badTask["model"] != "auto" {
		t.Fatalf("fallback task pair = %#v", badTask)
	}

	deadProviders := append([]corelib.MaclawLLMProvider{}, providers...)
	deadProviders = append(deadProviders, corelib.MaclawLLMProvider{
		ID: "dead", Name: "Dead", Model: "d1", Models: []string{"d1"}, ConnectionTestPassed: false,
	})
	deadView := bubaoModelPairingView(corelib.BubaoModelPairingConfig{
		Preset:    "custom",
		Assistant: corelib.BubaoModelPairingEntry{Provider: "Dead", Model: "d1"},
		Task:      corelib.BubaoModelPairingEntry{Provider: "DeepSeek", Model: "deepseek-reasoner"},
	}, nil, deadProviders, "MaClaw官方", "")
	deadAssistant, _ := deadView["assistant"].(map[string]any)
	if deadAssistant["fell_back"] != true || deadAssistant["official"] != true {
		t.Fatalf("unavailable assistant provider must fall back explicitly: %#v", deadAssistant)
	}
	if deadView["available"] != false {
		t.Fatalf("view with a dead assistant provider must be unavailable: %#v", deadView)
	}

	if _, err := (*App)(nil).ResolveBubaoModelPairing(); err != nil {
		t.Fatalf("nil app resolve: %v", err)
	}
}
