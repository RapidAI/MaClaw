package guiapp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// bubaoCreateTaskFn is the in-process create path. Tests replace it to
// record arguments without standing up a zero App, which panics inside
// mcpCreateTaskBody. The default calls mcpCreateTask directly.
//
// The call carries 布宝's origin marker: the task runs in the background, so
// the GUI must not open its tab and pull the user out of the workbench.
var bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
	return a.mcpCreateTask(mcpContextWithBubao(context.Background()), args)
}

// bubaoSendCommandFn starts the first turn after an attachment upload. It is
// separate from mcpSendCommand so the two-step flow can be tested offline.
var bubaoSendCommandFn = func(a *App, projectPath, command string) (mcpTaskView, error) {
	return a.mcpSendCommand(mcpContextWithBubao(context.Background()), projectPath, command, "", "", false)
}

// MBot seams. They keep the routing tests offline and let a unit test prove
// which bot was chosen without a Hub.
var (
	bubaoListBotsFn = func(a *App) ([]DesktopBotInfo, error) {
		if a == nil {
			return nil, errDesktopBotUnavailable
		}
		return a.ListDesktopBots()
	}
	bubaoCreateBotFn = func(a *App, name, description string) (DesktopBotInfo, error) {
		if a == nil {
			return DesktopBotInfo{}, errDesktopBotUnavailable
		}
		bot, err := a.CreateDesktopBot(name, description, "", "")
		if err != nil {
			return DesktopBotInfo{}, err
		}
		if bot == nil {
			return DesktopBotInfo{}, errors.New("没有创建 MBot")
		}
		return *bot, nil
	}
	bubaoSendBotTaskFn = func(a *App, botID, text, phase, requestID string) (*IMAgentResponse, error) {
		if a == nil {
			return nil, errDesktopBotUnavailable
		}
		return a.SendDesktopBotTaskTo(botID, text, phase, "", "", requestID)
	}
)

func bubaoTaskMap(view mcpTaskView) map[string]any {
	return map[string]any{
		"project_path": view.ProjectPath,
		"status":       view.Status,
		"name":         view.Name,
		"task_id":      view.TaskID,
		"mode":         view.Mode,
		"location":     view.Location,
		"grant_id":     view.GrantID,
		// 实际生效的模型：板面要显示它。请求的那个不作数 —— 服务端
		// 落回官方 auto 时，用户得看见「它跑的是哪个」。
		"provider":           view.ProviderEffective,
		"model":              view.ModelEffective,
		"provider_requested": view.ProviderRequested,
		"model_requested":    view.ModelRequested,
		// 任务派发时的授权档位快照：板面显示该任务实际生效的档位小标。
		"permission": view.Permission.Clone(),
	}
}

// BubaoCreateTaskOptions is the routed create entry point. Location is
// local, cloud, or remote_device. CloudAgentID reuses an existing cloud
// agent; empty means "create a new one". GrantID is required for a remote
// device.
type BubaoCreateTaskOptions struct {
	Name         string   `json:"name"`
	Prompt       string   `json:"prompt"`
	Mode         string   `json:"mode"`
	WorkingDir   string   `json:"working_dir,omitempty"`
	Location     string   `json:"location,omitempty"`
	GrantID      string   `json:"grant_id,omitempty"`
	CloudAgentID string   `json:"cloud_agent_id,omitempty"`
	Attachments  []string `json:"attachments,omitempty"`
	// Provider and Model pick the model FOR THIS TASK. Empty means the
	// task follows whatever the assistant would use anyway.
	//
	// The article's "pick the model you want, auto when unsure" lands here:
	// one workbench can hand one task to a strong model and another to a
	// cheap one. An unusable pick falls back and says so — never silently.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// PermissionMode is the workbench authorization tier chosen at dispatch:
	// request | workspace | full. Empty follows the global setting / today's
	// behavior.
	PermissionMode string `json:"permission_mode,omitempty"`
}

// BubaoCreateTask creates a task through the same function the MCP host
// tool uses. It does not speak JSON-RPC, and it does not set dry-run.
//
// The created task goes on the watch list: 布宝 told the user it would
// arrange the work, so it also has to say when that work finished. The
// watcher is independent of the workbench window.
func (a *App) BubaoCreateTask(name, prompt, mode, workingDir, location string) (map[string]any, error) {
	// 工作线：派发前自动归入并注入简报（失败不阻断派发）。
	linePlan := a.bubaoLinePlanDispatch(name, prompt, workingDir)
	view, err := a.bubaoCreateTaskWithGoal(mcpCreateArgs{
		Name:       strings.TrimSpace(name),
		Prompt:     linePlan.Prompt,
		Mode:       mode,
		WorkingDir: workingDir,
		Location:   location,
	}, prompt)
	if err != nil {
		return nil, err
	}
	result := bubaoTaskMap(view)
	a.bubaoLineFinishDispatch(linePlan, view.ProjectPath, result)
	return result, nil
}

// bubaoProviderCatalogFunc returns the provider catalog a task may run
// on. Tests replace it so the routing decision can be exercised offline.
var bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
	if a == nil {
		return nil, ""
	}
	data := a.GetMaclawLLMProviders()
	return data.Providers, data.Current
}

// bubaoTaskModelPick is the model one task asked for, and the one it got.
//
// Requested is what the operator picked. Provider and Model are what the
// task really runs on. A pick that cannot be honored falls back to the
// assistant default and says so: the board must never show a model that
// did not run, and it must never hide that the pick was dropped.
type bubaoTaskModelPick struct {
	RequestedProvider string
	RequestedModel    string
	Provider          string
	Model             string
	FellBack          bool
	Reason            string
	// FromPairing is true when the pick came from the saved bubao model
	// pairing (not an explicit per-task pick). PairingPreset carries the
	// saved preset label for diagnostics.
	FromPairing   bool
	PairingPreset string
}

// bubaoResolveTaskModel resolves a per-task model pick against the live
// provider catalog.
//
// An empty pick means "follow the assistant default": nothing is resolved
// and nothing is stamped, so the task keeps the default it would have had.
//
// A pick that no longer resolves — the provider was removed, the model was
// renamed, the connection test never passed — falls back to the default
// task model and is marked. The mark is what the board shows; the task
// still runs.
func (a *App) bubaoResolveTaskModel(provider, model string) bubaoTaskModelPick {
	providers, current := bubaoProviderCatalogFunc(a)
	return bubaoResolveTaskModelFrom(providers, current, provider, model)
}

// bubaoResolveTaskModelFrom is the pure part of the pick: it resolves
// against a catalog it is handed. The default it falls back to is the
// provider the app currently uses, with that provider's default model —
// the same pair an unpinned task resolves to.
func bubaoResolveTaskModelFrom(providers []corelib.MaclawLLMProvider, current, provider, model string) bubaoTaskModelPick {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" && model == "" {
		return bubaoTaskModelPick{}
	}
	pick := bubaoTaskModelPick{
		RequestedProvider: provider,
		RequestedModel:    model,
	}
	name, chosen, err := mcpResolveProviderModel(providers, current, provider, model)
	if err != nil {
		pick.FellBack = true
		pick.Reason = err.Error()
		pick.Provider, pick.Model = bubaoDefaultTaskModelFrom(providers, current)
		return pick
	}
	pick.Provider = name
	pick.Model = chosen
	return pick
}

// bubaoDefaultTaskModelFrom is the model a task runs on when the operator
// picked nothing, or picked something that could not be used.
func bubaoDefaultTaskModelFrom(providers []corelib.MaclawLLMProvider, current string) (string, string) {
	current = strings.TrimSpace(current)
	if current == "" {
		return "", ""
	}
	name, model, err := mcpResolveProviderModel(providers, current, current, "")
	if err != nil {
		return "", ""
	}
	return name, model
}

// bubaoStampTaskModel writes the per-task model facts onto a create
// result. The effective pair is the task view's own; the requested pair is
// the operator's pick. A fallback is explicit: the row says which model it
// asked for and that it could not use it.
func bubaoStampTaskModel(result map[string]any, pick bubaoTaskModelPick) {
	if pick.RequestedProvider == "" && pick.RequestedModel == "" {
		return
	}
	result["provider_requested"] = pick.RequestedProvider
	result["model_requested"] = pick.RequestedModel
	result["model_fell_back"] = pick.FellBack
	if pick.FellBack {
		result["model_fell_back_reason"] = pick.Reason
	}
	// 这一对就是它真的跑的那一对：建任务时它被钉在这对模型上
	// （mcpRememberResolvedModels），板面照这个显示。
	if pick.Provider != "" && pick.Model != "" {
		result["provider"] = pick.Provider
		result["model"] = pick.Model
	}
}

// BubaoCreateRoutedTask creates a task on the chosen target. It shares the
// old path's watch registration, so cloud and remote tasks are reported the
// same way local ones are.
func (a *App) BubaoCreateRoutedTask(opts BubaoCreateTaskOptions) (map[string]any, error) {
	location := strings.ToLower(strings.TrimSpace(opts.Location))
	if normalized, normalizeErr := mcpNormalizeLocation(mcpCreateArgs{
		Location: opts.Location,
		GrantID:  opts.GrantID,
	}); normalizeErr == nil {
		location = normalized
	}
	var transferWarnings []string
	if location == mcpLocationCloud || location == mcpLocationRemoteDevice {
		if len(opts.Attachments) > 0 {
			files, warnings := bubaoCleanAttachmentPaths(opts.Attachments)
			transferWarnings = warnings
			return a.bubaoCreateRoutedTaskWithAttachments(opts, files, transferWarnings)
		}
	}
	// 这件活自己挑的模型（只对下一件活）；没挑时用设置里保存的模型搭配
	// 任务半。挑不动就回落，并把回落写进结果里 —— 板面要能说清「你选的
	// 那个没赶上，它跑的是哪个」。
	pick := a.bubaoResolveDispatchTaskModel(opts.Provider, opts.Model)
	// 工作线：派发前自动归入并注入简报（失败不阻断派发）。
	linePlan := a.bubaoLinePlanDispatch(opts.Name, opts.Prompt, strings.TrimSpace(opts.WorkingDir))
	view, err := a.bubaoCreateTaskWithGoal(mcpCreateArgs{
		Name:           strings.TrimSpace(opts.Name),
		Prompt:         linePlan.Prompt,
		Mode:           opts.Mode,
		WorkingDir:     strings.TrimSpace(opts.WorkingDir),
		Location:       strings.TrimSpace(opts.Location),
		GrantID:        strings.TrimSpace(opts.GrantID),
		CloudAgentID:   strings.TrimSpace(opts.CloudAgentID),
		Provider:       pick.Provider,
		Model:          pick.Model,
		PermissionMode: strings.TrimSpace(opts.PermissionMode),
	}, opts.Prompt)
	if err != nil {
		return nil, err
	}
	result := bubaoTaskMap(view)
	a.bubaoLineFinishDispatch(linePlan, view.ProjectPath, result)
	bubaoStampTaskModel(result, pick)
	if id := strings.TrimSpace(opts.CloudAgentID); id != "" {
		result["cloud_agent_id"] = id
	}
	if warning := bubaoAttachmentWarnings(transferWarnings); warning != "" {
		result["warning"] = warning
	}
	return result, nil
}

// bubaoCreateRoutedTaskWithAttachments creates the task first, uploads the
// originals into the target's reachable space, then sends the first turn with
// the local paths rewritten to the uploaded ones. An upload failure does not
// kill the task: the prompt keeps the OCR excerpt and the warning reaches the
// operator.
func (a *App) bubaoCreateRoutedTaskWithAttachments(opts BubaoCreateTaskOptions, files, warnings []string) (map[string]any, error) {
	location := strings.ToLower(strings.TrimSpace(opts.Location))
	if normalized, normalizeErr := mcpNormalizeLocation(mcpCreateArgs{
		Location: opts.Location,
		GrantID:  opts.GrantID,
	}); normalizeErr == nil {
		location = normalized
	}
	// 附件那一路也带着挑好的模型：先建再送，首条指令跑的还是它。
	// 没挑时同样沿用保存的模型搭配任务半。
	pick := a.bubaoResolveDispatchTaskModel(opts.Provider, opts.Model)
	// 工作线：派发前自动归入；简报在附件路径替换之后再拼进首条指令。
	linePlan := a.bubaoLinePlanDispatch(opts.Name, opts.Prompt, strings.TrimSpace(opts.WorkingDir))
	view, err := a.bubaoCreateTaskWithGoal(mcpCreateArgs{
		Name:           strings.TrimSpace(opts.Name),
		Prompt:         "",
		Mode:           opts.Mode,
		WorkingDir:     strings.TrimSpace(opts.WorkingDir),
		Location:       strings.TrimSpace(opts.Location),
		GrantID:        strings.TrimSpace(opts.GrantID),
		CloudAgentID:   strings.TrimSpace(opts.CloudAgentID),
		Provider:       pick.Provider,
		Model:          pick.Model,
		PermissionMode: strings.TrimSpace(opts.PermissionMode),
	}, opts.Prompt)
	if err != nil {
		return nil, err
	}
	replacements := map[string]string{}
	var transferWarnings []string
	if len(files) > 0 {
		switch location {
		case mcpLocationCloud:
			instanceID, taskID, ok := mcpParseCloudAgentKey(view.ProjectPath)
			if !ok {
				transferWarnings = []string{"没有找到云端 Agent，附件没有上传"}
			} else {
				replacements, transferWarnings = a.bubaoTransferCloudAttachments(
					instanceID,
					bubaoAttachmentBatchID(taskID),
					files,
				)
			}
		case mcpLocationRemoteDevice:
			replacements, transferWarnings = a.bubaoTransferRemoteAttachments(view.GrantID, view.ProjectPath, files)
		}
	}
	allWarnings := append(warnings, transferWarnings...)
	prompt := bubaoApplyAttachmentPaths(opts.Prompt, replacements)
	prompt = bubaoApplyAttachmentFailures(prompt, opts.Attachments, replacements)
	if linePlan.Applied {
		prompt = bubaoLineApplyBriefToPrompt(prompt, linePlan.LineName, linePlan.Brief)
	}
	sent, sendErr := bubaoSendCommandFn(a, view.ProjectPath, prompt)
	result := bubaoTaskMap(view)
	if sendErr != nil {
		result["failed"] = true
		allWarnings = append(allWarnings, "首条指令没有发出去："+sendErr.Error())
	} else {
		result = bubaoTaskMap(sent)
	}
	a.bubaoLineFinishDispatch(linePlan, view.ProjectPath, result)
	bubaoStampTaskModel(result, pick)
	if warning := bubaoAttachmentWarnings(allWarnings); warning != "" {
		result["warning"] = warning
	}
	return result, nil
}

func (a *App) bubaoCreateTask(args mcpCreateArgs) (mcpTaskView, error) {
	return a.bubaoCreateTaskWithGoal(args, args.Prompt)
}

func (a *App) bubaoCreateTaskWithGoal(args mcpCreateArgs, goal string) (mcpTaskView, error) {
	args.WorkingDir = a.bubaoResolveCreateWorkingDir(args.Mode, args.WorkingDir, args.Location)
	if strings.EqualFold(strings.TrimSpace(args.Location), mcpLocationLocal) ||
		strings.TrimSpace(args.Location) == "" {
		if normalizeBubaoMode(args.Mode) == "coding" && strings.TrimSpace(args.WorkingDir) == "" {
			return mcpTaskView{}, errors.New("本机编程任务需要先选一个项目目录")
		}
	}
	view, err := bubaoCreateTaskFn(a, args)
	if err != nil {
		return mcpTaskView{}, err
	}
	bubaoWatchTask(view.ProjectPath, view.Name)
	// 用户当初的要求是结果的那把尺子。没有它，布宝无从判断这个结果够不够。
	bubaoWatchGoal(view.ProjectPath, goal)
	return view, nil
}

// bubaoResolveCreateWorkingDir keeps the local coding task on the current
// project instead of failing on an empty directory. Cloud and remote tasks
// decide their own workspace, so they never inherit this computer's path.
func (a *App) bubaoResolveCreateWorkingDir(mode, workingDir, location string) string {
	workingDir = strings.TrimSpace(workingDir)
	if workingDir != "" {
		return workingDir
	}
	if normalizeBubaoMode(mode) != "coding" {
		return ""
	}
	if loc := strings.TrimSpace(location); loc != "" && !strings.EqualFold(loc, mcpLocationLocal) {
		return ""
	}
	if a == nil {
		return ""
	}
	return a.currentTaskManagementWorkingDir()
}

// BubaoMBotTaskRequest hands one task to a bot. BotID wins; otherwise
// BotName is matched against the signed-in account's bots. Create allows a
// new bot when no match exists, and is always confirmed by the workbench.
type BubaoMBotTaskRequest struct {
	BotID       string   `json:"bot_id,omitempty"`
	BotName     string   `json:"bot_name,omitempty"`
	Create      bool     `json:"create,omitempty"`
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Text        string   `json:"text"`
	RequestID   string   `json:"request_id,omitempty"`
	Attachments []string `json:"attachments,omitempty"`
}

// BubaoRunMBotTask resolves the bot and sends the task. The send is
// deferred: the frontend receives the result on ai-assistant-response (this
// process is waiting) or desktop-bot-report (out-of-band delivery).
func (a *App) BubaoRunMBotTask(req BubaoMBotTaskRequest) (map[string]any, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, errors.New("交给 MBot 的任务不能为空")
	}
	botID := strings.TrimSpace(req.BotID)
	botName := strings.TrimSpace(req.BotName)
	if botID == "" {
		bots, err := bubaoListBotsFn(a)
		if err != nil && !req.Create {
			return nil, fmt.Errorf("读不到 MBot 列表: %w", err)
		}
		if bot, ok := bubaoMatchBot(bots, botName); ok {
			botID = strings.TrimSpace(bot.ID)
			botName = strings.TrimSpace(bot.Title)
		} else if !req.Create {
			if botName != "" {
				return nil, fmt.Errorf("没有找到叫「%s」的 MBot", botName)
			}
			return nil, errors.New("还没有可用的 MBot")
		}
	}
	if botID == "" {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = botName
		}
		if name == "" {
			name = "布宝助手"
		}
		description := strings.TrimSpace(req.Description)
		if description == "" {
			description = clipBubaoRunes(text, 200)
		}
		description = clipBubaoRunes(description, 500)
		created, err := bubaoCreateBotFn(a, clipBubaoRunes(name, 40), description)
		if err != nil {
			return nil, err
		}
		botID = strings.TrimSpace(created.ID)
		botName = strings.TrimSpace(created.Title)
		if botID == "" {
			return nil, errors.New("没有创建 MBot")
		}
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		requestID = "desktop-bot-bubao-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	files, cleanWarnings := bubaoCleanAttachmentPaths(req.Attachments)
	warnings := append([]string{}, cleanWarnings...)
	replacements := map[string]string{}
	if len(files) > 0 {
		var transferWarnings []string
		replacements, transferWarnings = a.bubaoTransferMBotAttachments(botID, files)
		warnings = append(warnings, transferWarnings...)
	}
	text = bubaoApplyAttachmentPaths(text, replacements)
	text = bubaoApplyAttachmentFailures(text, req.Attachments, replacements)
	resp, err := bubaoSendBotTaskFn(a, botID, text, "execute", requestID)
	if err != nil {
		return nil, err
	}
	if resp != nil && strings.TrimSpace(resp.RequestID) != "" {
		requestID = strings.TrimSpace(resp.RequestID)
	}
	result := map[string]any{
		"bot_id":     botID,
		"bot_name":   botName,
		"request_id": requestID,
		"location":   "mbot",
	}
	if warning := bubaoAttachmentWarnings(warnings); warning != "" {
		result["warning"] = warning
	}
	return result, nil
}

// BubaoStopTask stops a task through mcpStopTask.
//
// A task the user stopped on purpose is not news: they already know. It
// leaves the watch list so the watcher does not report it back.
func (a *App) BubaoStopTask(projectPath string) (map[string]any, error) {
	view, err := a.mcpStopTask(context.Background(), projectPath)
	if err != nil {
		return nil, err
	}
	bubaoWatchForget(view.ProjectPath)
	return bubaoTaskMap(view), nil
}

// BubaoSendTaskCommand sends a command through mcpSendCommand. The wait
// flag stays false so the steward's reply is not held for the task.
//
// A command starts a new round, so the task goes back on the watch list: the
// user asked for more work, and the answer to that work is still owed.
func (a *App) BubaoSendTaskCommand(projectPath, command string) (map[string]any, error) {
	// 布宝 commands a task it is watching, not the task the user is looking
	// at. The origin marker keeps the round off the visible transcript and
	// stops the GUI from opening that task's tab.
	view, err := a.mcpSendCommand(mcpContextWithBubao(context.Background()), projectPath, command, "", "", false)
	if err != nil {
		return nil, err
	}
	bubaoWatchTask(view.ProjectPath, view.Name)
	return bubaoTaskMap(view), nil
}

// SetBubaoPetWorking forces the on-screen pet to 布偶娘 while 布宝 is
// working, then restores the previous skin and visibility. It does not
// write PetSkin.
func (a *App) SetBubaoPetWorking(working bool) {
	if a == nil {
		return
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return
	}
	fa := a.existingFloatingAssistant()
	if fa == nil {
		return
	}
	fa.ApplyBubaoWorkingPet(cfg, working)
}
