package guiapp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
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
}

// BubaoCreateTask creates a task through the same function the MCP host
// tool uses. It does not speak JSON-RPC, and it does not set dry-run.
//
// The created task goes on the watch list: 布宝 told the user it would
// arrange the work, so it also has to say when that work finished. The
// watcher is independent of the workbench window.
func (a *App) BubaoCreateTask(name, prompt, mode, workingDir, location string) (map[string]any, error) {
	view, err := a.bubaoCreateTask(mcpCreateArgs{
		Name:       strings.TrimSpace(name),
		Prompt:     prompt,
		Mode:       mode,
		WorkingDir: workingDir,
		Location:   location,
	})
	if err != nil {
		return nil, err
	}
	return bubaoTaskMap(view), nil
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
	view, err := a.bubaoCreateTask(mcpCreateArgs{
		Name:         strings.TrimSpace(opts.Name),
		Prompt:       opts.Prompt,
		Mode:         opts.Mode,
		WorkingDir:   strings.TrimSpace(opts.WorkingDir),
		Location:     strings.TrimSpace(opts.Location),
		GrantID:      strings.TrimSpace(opts.GrantID),
		CloudAgentID: strings.TrimSpace(opts.CloudAgentID),
	})
	if err != nil {
		return nil, err
	}
	result := bubaoTaskMap(view)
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
	view, err := a.bubaoCreateTaskWithGoal(mcpCreateArgs{
		Name:         strings.TrimSpace(opts.Name),
		Prompt:       "",
		Mode:         opts.Mode,
		WorkingDir:   strings.TrimSpace(opts.WorkingDir),
		Location:     strings.TrimSpace(opts.Location),
		GrantID:      strings.TrimSpace(opts.GrantID),
		CloudAgentID: strings.TrimSpace(opts.CloudAgentID),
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
	sent, sendErr := bubaoSendCommandFn(a, view.ProjectPath, prompt)
	result := bubaoTaskMap(view)
	if sendErr != nil {
		result["failed"] = true
		allWarnings = append(allWarnings, "首条指令没有发出去："+sendErr.Error())
	} else {
		result = bubaoTaskMap(sent)
	}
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
