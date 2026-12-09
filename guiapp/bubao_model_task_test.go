package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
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
	t.Cleanup(func() {
		bubaoProviderCatalogFunc = prevCatalog
		bubaoCreateTaskFn = prevCreate
	})
	bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
		return bubaoModelTaskCatalog(), "MaClaw官方"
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
