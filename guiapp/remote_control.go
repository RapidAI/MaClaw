package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// RemoteControlState is the task-list snapshot for this desktop.
type RemoteControlState struct {
	MachineID  string                 `json:"machine_id"`
	Machines   []RemoteControlMachine `json:"machines"`
	Grants     []RemoteControlGrant   `json:"grants"`
	Pending    []RemoteControlGrant   `json:"pending"`
	Invites    []RemoteControlGrant   `json:"invites"`
	Controlled []RemoteControlGrant   `json:"controlled"`
}

// RemoteControlMachine is another desktop of the signed-in account.
type RemoteControlMachine struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// RemoteControlGrant is one authorized machine, waiting invite, or incoming control.
type RemoteControlGrant struct {
	ID          string `json:"id"`
	MachineID   string `json:"machine_id,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	Account     string `json:"account,omitempty"`
	Permission  string `json:"permission"`
	Status      string `json:"status"`
	SameAccount bool   `json:"same_account"`
	Online      bool   `json:"online"`
	FromMachine string `json:"from_machine,omitempty"`
}

// RemoteControlTaskDetail is the read-only view of one task on this desktop.
type RemoteControlTaskDetail struct {
	Task         ProjectSearchResult              `json:"task"`
	Messages     []ProjectConversationHistoryItem `json:"messages"`
	MessageTotal int                              `json:"message_total"`
	Artifacts    []ProjectSearchArtifact          `json:"artifacts"`
	// Attach tells a remote controller where a file may be placed for this
	// task: the directory as the bot's computer sees it, and the bot.
	Attach RemoteControlAttachTarget `json:"attach"`
}

// RemoteControlAttachTarget is where a remote controller may place files for
// one task. BotID is empty when the task is not on a computer the Hub can
// write to, and an attachment is then refused.
type RemoteControlAttachTarget struct {
	TaskDir string `json:"task_dir"`
	BotID   string `json:"bot_id"`
	NodeID  string `json:"node_id"`
}

func (a *App) remoteControlLogin() (hub, viewer, machineID string, err error) {
	hub, viewer, err = a.fileCompanionHubLogin()
	if err != nil {
		return "", "", "", err
	}
	cfg, cfgErr := a.LoadConfig()
	if cfgErr != nil {
		return "", "", "", errors.New("请先登录 MaClaw Hub")
	}
	machineID = strings.TrimSpace(cfg.RemoteMachineID)
	if machineID == "" {
		return "", "", "", errors.New("请先登录这台电脑")
	}
	return hub, viewer, machineID, nil
}

func (a *App) remoteControlJSON(method, path string, payload any, dest any) error {
	return a.remoteControlJSONTimeout(method, path, payload, dest, remoteControlDefaultTimeout)
}

func (a *App) remoteControlJSONTimeout(method, path string, payload any, dest any, timeout time.Duration) error {
	return a.remoteControlJSONContextTimeout(context.Background(), method, path, payload, dest, timeout)
}

func (a *App) remoteControlJSONContextTimeout(ctx context.Context, method, path string, payload any, dest any, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	hub, viewer, machineID, err := a.remoteControlLogin()
	if err != nil {
		return err
	}
	var reader io.Reader
	if payload != nil {
		raw, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			return marshalErr
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, hub+path, reader)
	if err != nil {
		return err
	}
	fileCompanionShareAuthorize(req, viewer, "")
	req.Header.Set("X-Machine-Id", machineID)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := fileCompanionDirectClient(timeout)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("暂时无法连接云端")
	}
	defer resp.Body.Close()
	// Read one extra byte so a response that does not fit is a clear failure
	// instead of a truncated JSON body reported as an unreadable result.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, remoteControlBodyLimit+1))
	if len(body) > remoteControlBodyLimit {
		return errors.New("远控结果太大")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := fileCompanionShareMessage(body)
		if message == "" {
			message = "远控请求失败"
		}
		return errors.New(message)
	}
	if dest != nil && len(body) > 0 {
		if err := json.Unmarshal(body, dest); err != nil {
			return errors.New("远控结果无法读取")
		}
	}
	return nil
}

func emptyRemoteControlState(machineID string) RemoteControlState {
	return RemoteControlState{
		MachineID:  machineID,
		Machines:   []RemoteControlMachine{},
		Grants:     []RemoteControlGrant{},
		Pending:    []RemoteControlGrant{},
		Invites:    []RemoteControlGrant{},
		Controlled: []RemoteControlGrant{},
	}
}

// ListRemoteControlState returns tabs, waiting invites, and machines being controlled.
func (a *App) ListRemoteControlState() (RemoteControlState, error) {
	_, _, machineID, err := a.remoteControlLogin()
	if err != nil {
		return emptyRemoteControlState(""), nil
	}
	var state RemoteControlState
	if err := a.remoteControlJSON(http.MethodGet, "/api/remote-control/state", nil, &state); err != nil {
		return emptyRemoteControlState(machineID), err
	}
	if state.Machines == nil {
		state.Machines = []RemoteControlMachine{}
	}
	if state.Grants == nil {
		state.Grants = []RemoteControlGrant{}
	}
	if state.Pending == nil {
		state.Pending = []RemoteControlGrant{}
	}
	if state.Invites == nil {
		state.Invites = []RemoteControlGrant{}
	}
	if state.Controlled == nil {
		state.Controlled = []RemoteControlGrant{}
	}
	return state, nil
}

// ListRemoteControlMachines lists the other desktops of this account.
func (a *App) ListRemoteControlMachines() ([]RemoteControlMachine, error) {
	var payload struct {
		Machines []RemoteControlMachine `json:"machines"`
	}
	if err := a.remoteControlJSON(http.MethodGet, "/api/remote-control/machines", nil, &payload); err != nil {
		return nil, err
	}
	if payload.Machines == nil {
		return []RemoteControlMachine{}, nil
	}
	return payload.Machines, nil
}

// GrantRemoteControlSameAccount authorizes another desktop of this account.
func (a *App) GrantRemoteControlSameAccount(machineID, permission string) (RemoteControlGrant, error) {
	var payload struct {
		Grant RemoteControlGrant `json:"grant"`
	}
	err := a.remoteControlJSON(http.MethodPost, "/api/remote-control/same-account", map[string]string{
		"target_machine_id": machineID,
		"permission":        permission,
	}, &payload)
	return payload.Grant, err
}

// InviteRemoteControl asks another account to accept on one of their desktops.
func (a *App) InviteRemoteControl(account, permission string) (RemoteControlGrant, error) {
	var payload struct {
		Grant RemoteControlGrant `json:"grant"`
	}
	err := a.remoteControlJSON(http.MethodPost, "/api/remote-control/invites", map[string]string{
		"account":    account,
		"permission": permission,
	}, &payload)
	return payload.Grant, err
}

// AcceptRemoteControlInvite binds the invitation to this desktop.
func (a *App) AcceptRemoteControlInvite(grantID string) error {
	return a.AcceptRemoteControlInviteWithPermission(grantID, "")
}

// AcceptRemoteControlInviteWithPermission binds the invitation to this desktop
// using the permission chosen by the controlled user ("view" or "operate").
func (a *App) AcceptRemoteControlInviteWithPermission(grantID, permission string) error {
	body := map[string]string{}
	if p := strings.TrimSpace(permission); p == "view" || p == "operate" {
		body["permission"] = p
	}
	return a.remoteControlJSON(http.MethodPost, "/api/remote-control/grants/"+strings.TrimSpace(grantID)+"/accept", body, nil)
}

// RejectRemoteControlInvite declines an invitation and tells the inviter.
func (a *App) RejectRemoteControlInvite(grantID string) error {
	return a.remoteControlJSON(http.MethodPost, "/api/remote-control/grants/"+strings.TrimSpace(grantID)+"/reject", map[string]string{}, nil)
}

// IgnoreRemoteControlInvite hides an invitation without telling the inviter.
func (a *App) IgnoreRemoteControlInvite(grantID string) error {
	return a.remoteControlJSON(http.MethodPost, "/api/remote-control/grants/"+strings.TrimSpace(grantID)+"/ignore", map[string]string{}, nil)
}

// RevokeRemoteControl ends a grant this desktop controls or is controlled by.
func (a *App) RevokeRemoteControl(grantID string) error {
	return a.remoteControlJSON(http.MethodPost, "/api/remote-control/grants/"+strings.TrimSpace(grantID)+"/revoke", map[string]string{}, nil)
}

// GetRemoteControlStreamURL fetches the direct/handoff desktop stream URL for an active grant.
func (a *App) GetRemoteControlStreamURL(grantID string) (string, error) {
	var payload struct {
		URL string `json:"url"`
	}
	err := a.remoteControlJSON(http.MethodGet, "/api/remote-control/grants/"+strings.TrimSpace(grantID)+"/stream-url", nil, &payload)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(payload.URL), nil
}

// RemoteControlOp runs one task operation on the authorized desktop.
func (a *App) RemoteControlOp(grantID, op, body string) (string, error) {
	return a.RemoteControlOpContext(context.Background(), grantID, op, body)
}

func (a *App) RemoteControlOpContext(ctx context.Context, grantID, op, body string) (string, error) {
	payload := map[string]any{"op": op}
	if strings.TrimSpace(body) != "" {
		payload["body"] = json.RawMessage(body)
	}
	var decoded struct {
		Result json.RawMessage `json:"result"`
	}
	timeout := remoteControlDefaultTimeout
	if op == "cloud_pack_dir" {
		timeout = remoteControlPackTimeout
	}
	if err := a.remoteControlJSONContextTimeout(ctx, http.MethodPost, "/api/remote-control/grants/"+strings.TrimSpace(grantID)+"/op", payload, &decoded, timeout); err != nil {
		return "", err
	}
	if len(decoded.Result) == 0 {
		return "{}", nil
	}
	return string(decoded.Result), nil
}

func (a *App) executeRemoteControl(op string, body json.RawMessage, grantIDs ...string) (any, error) {
	if a == nil {
		return nil, errors.New("远控尚未就绪")
	}
	grantID := ""
	if len(grantIDs) > 0 {
		grantID = strings.TrimSpace(grantIDs[0])
	}
	switch op {
	case "list_tasks":
		return map[string]any{"tasks": a.listRemoteControlTasks()}, nil
	case "get_task":
		var req struct {
			ProjectPath string `json:"project_path"`
		}
		_ = json.Unmarshal(body, &req)
		detail, err := a.remoteControlTaskDetail(body)
		if err == nil {
			detail.Attach = a.remoteControlAttachTarget(req.ProjectPath, detail.Task.ProjectPath)
			a.remoteControlTouchWatch(grantID, req.ProjectPath)
		}
		return detail, err
	case "create_task":
		var req struct {
			Name    string `json:"name"`
			Mode    string `json:"mode"`
			WorkDir string `json:"work_dir"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("远控请求无效")
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			return nil, errors.New("请填写任务名称")
		}
		// Only local modes make sense on a controlled machine: SSH remote
		// targets can not be configured through remote control.
		var mode string
		switch strings.ToLower(strings.TrimSpace(req.Mode)) {
		case "", "chat":
			mode = ""
		case "coding_dev", "coding", "code", "programming":
			mode = "coding_dev"
		default:
			return nil, errors.New("不支持的任务模式")
		}
		// An explicit work_dir must normalize to an absolute path on this
		// desktop; a directory that does not exist yet is still allowed so the
		// coding agent can create a fresh project root (same rule as the
		// local new-task wizard's typed path).
		workDir := ""
		if raw := strings.TrimSpace(req.WorkDir); raw != "" {
			workDir = normalizeRecentTaskWorkingDir(raw)
			if workDir == "" {
				return nil, errors.New("对方电脑上的工作目录无效")
			}
		}
		created := a.CreateTaskWithMode(name, workDir, mode)
		if strings.TrimSpace(created.ProjectPath) == "" {
			return nil, errors.New("没有建成这个任务")
		}
		return map[string]any{"task": created}, nil
	case "list_dirs":
		return a.remoteControlListDirs(body)
	case "send_message":
		var req struct {
			ProjectPath string `json:"project_path"`
			Text        string `json:"text"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("远控请求无效")
		}
		text := strings.TrimSpace(req.Text)
		path, err := a.remoteControlKnownTask(req.ProjectPath)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return nil, errors.New("请填写要发送的内容")
		}
		if err := remoteControlMessageError(text); err != nil {
			return nil, err
		}
		var resp *IMAgentResponse
		var sendErr error
		func() {
			defer func() {
				if recover() != nil {
					sendErr = errors.New("对方暂时无法发送")
				}
			}()
			resp, sendErr = a.SendAIAssistantMessage(AIAssistantSendRequest{
				Text:          text,
				ProjectPath:   path,
				RemoteControl: true,
			})
		}()
		if sendErr != nil {
			return nil, sendErr
		}
		if resp != nil && strings.TrimSpace(resp.Error) != "" {
			return nil, errors.New(strings.TrimSpace(resp.Error))
		}
		a.remoteControlTouchWatch(grantID, path)
		return map[string]any{"accepted": true}, nil
	case "stop_task":
		var stopReq struct {
			ProjectPath string `json:"project_path"`
		}
		if err := json.Unmarshal(body, &stopReq); err != nil {
			return nil, errors.New("远控请求无效")
		}
		path, err := a.remoteControlKnownTask(stopReq.ProjectPath)
		if err != nil {
			return nil, err
		}
		if err := a.stopRemoteControlTask(path); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "rename_task":
		var req struct {
			ProjectPath string `json:"project_path"`
			Name        string `json:"name"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("远控请求无效")
		}
		path, err := a.remoteControlKnownTask(req.ProjectPath)
		if err != nil {
			return nil, err
		}
		name := a.RenameTask(path, req.Name)
		if name == "" {
			return nil, errors.New("没有找到这个任务")
		}
		return map[string]any{"name": name}, nil
	case "pin_task":
		var req struct {
			ProjectPath string `json:"project_path"`
			Pinned      bool   `json:"pinned"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("远控请求无效")
		}
		path, err := a.remoteControlKnownTask(req.ProjectPath)
		if err != nil {
			return nil, err
		}
		a.PinTask(path, req.Pinned)
		a.emitProjectIndexChanged(path)
		return map[string]any{"ok": true}, nil
	case "attach_begin":
		// The Hub writes the file itself (the op channel is JSON and capped at
		// 1 MB), but only after this desktop says the task exists. Answer with
		// the task directory as the bot's computer sees it; nothing is created
		// here.
		var req struct {
			ProjectPath string `json:"project_path"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, errors.New("远控请求无效")
		}
		path, err := a.remoteControlKnownTask(req.ProjectPath)
		if err != nil {
			return nil, err
		}
		target := a.remoteControlAttachTarget(req.ProjectPath, path)
		if target.BotID == "" {
			return nil, errors.New("这个任务不在这台电脑的 Bot 里，无法接收附件")
		}
		return map[string]any{"task_dir": target.TaskDir, "bot_id": target.BotID, "node_id": target.NodeID}, nil
	case "attach_write":
		return a.remoteControlWriteAttachment(body)
	case "desktop_frame":
		return a.remoteControlDesktopFrame(body)
	case "desktop_audio":
		return a.remoteControlDesktopAudio(body)
	case "desktop_input":
		return a.remoteControlDesktopInput(body)
	case "desktop_lease":
		return a.remoteControlDesktopLease(body)
	case "desktop_h264_stream":
		return a.remoteControlDesktopH264Stream(body)
	case "desktop_relay_dial":
		return a.remoteControlDesktopRelayDial(body)
	case "fetch_file":
		return a.remoteControlTaskFile(body)
	case "watch_task":
		return a.remoteControlWatchTask(grantID, body)
	case "unwatch_task":
		return a.remoteControlUnwatchTask(grantID, body)
	default:
		return nil, errors.New("不支持这个远控操作")
	}
}

func (a *App) remoteControlTaskDetail(body json.RawMessage) (RemoteControlTaskDetail, error) {
	var req struct {
		ProjectPath  string `json:"project_path"`
		HistoryLimit int    `json:"history_limit"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return RemoteControlTaskDetail{}, errors.New("远控请求无效")
	}
	path, err := a.remoteControlKnownTask(req.ProjectPath)
	if err != nil {
		return RemoteControlTaskDetail{}, err
	}
	task := a.remoteControlTaskSnapshot(path)
	history := a.remoteControlTaskHistory(path)
	limit := remoteControlHistoryLimit(req.HistoryLimit)
	messages := history
	if len(messages) > limit {
		messages = append([]ProjectConversationHistoryItem(nil), messages[len(messages)-limit:]...)
	}
	for i := range messages {
		messages[i].Content = trimRemoteControlText(messages[i].Content, 4000)
		messages[i].ReasoningContent = trimRemoteControlText(messages[i].ReasoningContent, 2000)
	}
	artifacts := append([]ProjectSearchArtifact(nil), task.RecentArtifacts...)
	// SourceURL is often a source pointer (task.md, a markdown/session ref),
	// not a file the phone can fetch. Keep only paths fetch_file would serve:
	// absolute paths recorded in this task's LocalFilePaths that are still
	// regular files. Scan the full transcript, not the trimmed phone payload.
	delivered := remoteControlDeliveredFilePaths(history)
	downloadable := artifacts[:0]
	for i := range artifacts {
		artifacts[i].Preview = trimRemoteControlText(artifacts[i].Preview, 500)
		src := strings.TrimSpace(artifacts[i].SourceURL)
		if src == "" || !filepath.IsAbs(src) {
			continue
		}
		if _, ok := delivered[remoteControlNormalizeFilePath(src)]; !ok {
			continue
		}
		info, err := os.Lstat(src)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		artifacts[i].Downloadable = true
		downloadable = append(downloadable, artifacts[i])
	}
	artifacts = downloadable
	if artifacts == nil {
		artifacts = []ProjectSearchArtifact{}
	}
	task.RecentArtifacts = nil
	task.SourceURLs = nil
	if messages == nil {
		messages = []ProjectConversationHistoryItem{}
	}
	return RemoteControlTaskDetail{Task: task, Messages: messages, MessageTotal: len(history), Artifacts: artifacts}, nil
}

// remoteControlHistoryLimit clamps a phone get_task window. 0 or a missing
// field stays at the historical 40-row tail; a request may ask for 1..400.
func remoteControlHistoryLimit(requested int) int {
	if requested <= 0 {
		return 40
	}
	if requested > 400 {
		return 400
	}
	return requested
}

// remoteControlTaskHistory is the transcript the phone may page.
//
// The phone mirrors the desktop's panel, so the panel's own transcript comes
// first: that is the view the person had there, and it is the only source
// that holds the host's mirror rounds (〔MCP〕 / 〔ACP〕) as they were read
// there. The model-side memory is the fallback — it is what survives a
// restart, and it holds the rows the panel never stored. Only a session with
// no user or assistant row at all falls back to the coding-agent state file
// in the task directory, and that file never replaces a conversation that
// already has turns.
func (a *App) remoteControlTaskHistory(path string) []ProjectConversationHistoryItem {
	history := a.loadProjectTabSnapshotHistory(path)
	if projectConversationHistoryHasTurns(history) {
		return history
	}
	history = a.LoadProjectConversationHistory(path)
	if projectConversationHistoryHasTurns(history) {
		return history
	}
	fallback := remoteControlCodingAgentHistory(path)
	if projectConversationHistoryHasTurns(fallback) {
		return fallback
	}
	return history
}

// remoteControlCodingAgentHistory reads .coding_agent_state.json from the
// managed task directory. It does not filter, trim, or drop rows the way a
// resume load does: the phone should see the stored loop, including a user
// turn that never received an assistant reply.
func remoteControlCodingAgentHistory(path string) []ProjectConversationHistoryItem {
	items := remoteControlCodingAgentItems(path)
	if len(items) == 0 {
		return nil
	}
	return visibleProjectConversationHistory(items)
}

// remoteControlCodingAgentItems projects the stored loop without the visible
// fold, so a test can assert the metadata a filtered and an unfiltered row
// both carry.
func remoteControlCodingAgentItems(path string) []ProjectConversationHistoryItem {
	path = normalizeProjectSessionPath(path)
	if path == "" {
		return nil
	}
	// The state file's path is the task's working directory, not the task
	// folder the phone named.
	data, err := os.ReadFile(filepath.Join(path, codingAgentResumeFileName))
	if err != nil {
		if err != nil {
			return nil
		}
	}
	var disk codingAgentResumeDisk
	if json.Unmarshal(data, &disk) != nil {
		return nil
	}
	items := make([]ProjectConversationHistoryItem, 0, len(disk.History))
	for _, entry := range disk.History {
		role := strings.TrimSpace(strings.ToLower(entry.Role))
		switch role {
		case "user", "assistant", "system", "error", "tool":
		default:
			continue
		}
		content := stringifyProjectConversationContent(entry.Content)
		reasoning := strings.TrimSpace(entry.ReasoningContent)
		// A tool row carries only the call's output: it is not prose, and on
		// its own it is not worth a phone row.
		if content == "" && reasoning == "" && len(entry.LocalFilePaths) == 0 {
			continue
		}
		if role == "tool" && reasoning == "" && len(entry.LocalFilePaths) == 0 &&
			strings.TrimSpace(entry.ToolName) == "" {
			continue
		}
		item := withConversationHistoryOutcome(ProjectConversationHistoryItem{
			Role:             role,
			Content:          content,
			ReasoningContent: reasoning,
			LocalFilePaths:   append([]string{}, entry.LocalFilePaths...),
			planningEcho:     agent.AssistantPlanningEcho(content, reasoning, entry.FinishReason, entry.ToolCalls),
			hostContinuation: entry.HostContinuation,
		}, entry.TerminalClass, "")
		// A tool turn is kept only so the phone can name the call. Its content
		// is the model's tool JSON, not prose: the phone paints one row per
		// call and never appends that body to the answer.
		if role == "assistant" {
			item.ToolCalls = entry.ToolCalls
		}
		if role == "tool" {
			item.ToolName = strings.TrimSpace(entry.ToolName)
			item.ToolOutcome = strings.TrimSpace(entry.ToolOutcome)
			item.FailureKind = strings.TrimSpace(entry.FailureKind)
		}
		items = append(items, item)
	}
	return items
}

// remoteControlDeliveredFilePaths is the set fetch_file will accept: absolute
// attachment paths recorded on this task's conversation history.
func remoteControlDeliveredFilePaths(messages []ProjectConversationHistoryItem) map[string]struct{} {
	delivered := make(map[string]struct{})
	for _, item := range messages {
		for _, produced := range item.LocalFilePaths {
			produced = strings.TrimSpace(produced)
			if produced == "" || !filepath.IsAbs(produced) {
				continue
			}
			key := remoteControlNormalizeFilePath(produced)
			if key == "" {
				continue
			}
			delivered[key] = struct{}{}
		}
	}
	return delivered
}

// stopRemoteControlTask signals the task to stop and returns without waiting
// for the run to unwind. The Hub call gives up at 20s, while a loop can take
// longer than that to notice. An idle task is already stopped.
func (a *App) stopRemoteControlTask(path string) error {
	return a.stopRemoteControlTaskWithSource(path, "remote_control.stop_task")
}

func (a *App) stopRemoteControlTaskWithSource(path, source string) error {
	owner := projectSessionOwnerID(path)
	source = strings.TrimSpace(source)
	if source == "" {
		source = "remote_control.stop_task"
	}
	log.Printf("[remote-control] stop_task source=%s task=%q owner=%q", source, path, owner)
	a.revokeDesktopCodingTaskRelation(owner)
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil || hubClient.ensureIMHandler() == nil {
		return errors.New("对方暂时无法停止")
	}
	_, err := hubClient.ensureIMHandler().RequestCancelSessionForUserWithSource(owner, source)
	if err == nil || remoteControlStopIsIdle(err) {
		return nil
	}
	return err
}

func remoteControlStopIsIdle(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no active session")
}

// remoteControlTaskSnapshot reads one task. The list endpoint already walked
// the whole sidebar, so opening a conversation must not do that again.
func (a *App) remoteControlTaskSnapshot(path string) ProjectSearchResult {
	fallback := ProjectSearchResult{ID: path, ProjectPath: path, Name: path}
	if a == nil || a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return fallback
	}
	pi := a.memoryStore.ProjectIndex()
	rec := pi.Get(path)
	if rec == nil {
		return fallback
	}
	result := a.projectRecordToSearchResult(pi, *rec)
	if localCloudWorkspaceID(*rec) != "" || cloudWorkspaceIDFromPathString(result.WorkingDir) != "" {
		result.Tags = scrubCloudWorkspaceIdentityTags(result.Tags)
	}
	scenes := projectSceneMap(a.sceneIndexForTaskList(taskSearchLimit(remoteControlTaskLimit) * 2))
	if scene, ok := a.sceneRecordForProjectPath(rec.ProjectPath, scenes); ok {
		enrichProjectSearchResultWithScene(&result, scene)
	}
	if strings.TrimSpace(result.Name) == "" {
		result.Name = path
	}
	if strings.TrimSpace(result.ProjectPath) == "" {
		result.ProjectPath = path
	}
	// The detail badge must match the list: same status sources, same order.
	// Share counts still come from the visible task set. One row would make
	// a shared directory look unique and inherit the sibling's run.
	a.applyTaskListStatusOne(&result)
	return result
}

// remoteControlKnownTask accepts only a task this desktop already shows.
// Rename, pin, send, and stop must not create a record for an arbitrary path.
func (a *App) remoteControlKnownTask(path string) (string, error) {
	path = normalizeProjectSessionPath(path)
	if a == nil || path == "" {
		return "", errors.New("没有找到这个任务")
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return "", errors.New("没有找到这个任务")
	}
	pi := a.memoryStore.ProjectIndex()
	rec := pi.Get(path)
	if rec == nil || !isTaskManagementRecord(*rec) || pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) || omittedFromTaskSidebar(*rec) {
		return "", errors.New("没有找到这个任务")
	}
	return rec.ProjectPath, nil
}

// remoteControlMessageError blocks desktop commands that SendAIAssistantMessage
// would run immediately on the controlled computer. A remote message starts
// that task's conversation only.
func remoteControlMessageError(text string) error {
	if isPassthroughSlashText(text) {
		return errors.New("远控只能发送任务消息，不能在对方电脑上运行本机命令")
	}
	switch classifyAgentViewControlMessage(text).Kind {
	case agentViewControlMessageSubmit, agentViewControlMessageDismiss:
		return errors.New("远控只能发送任务消息，不能操作对方的任务面板")
	default:
		return nil
	}
}

// remoteControlTaskLimit matches the sidebar's ListTasks(1000) so a remote
// tab does not drop tasks that this computer would still show.
const remoteControlTaskLimit = 1000

// listRemoteControlTasks is the phone task list. Status comes from ListTasks,
// which is SearchTasks: one collectTaskListStatusSource pass, then
// applyTaskListWorkflow on every row. Artifact bodies stay on get_task so a
// long list does not cross the Hub. Do not attach status again here.
func (a *App) listRemoteControlTasks() []ProjectSearchResult {
	tasks := a.ListTasks(remoteControlTaskLimit)
	if tasks == nil {
		tasks = []ProjectSearchResult{}
	}
	for i := range tasks {
		tasks[i].RecentArtifacts = nil
		tasks[i].SourceURLs = nil
	}
	return tasks
}

const (
	remoteControlBodyLimit = 8 << 20

	remoteControlDefaultTimeout = 25 * time.Second
	// Workspace packing can legitimately outlive a normal remote-control call.
	remoteControlPackTimeout = 12 * time.Minute
)

// remoteControlFetchFileMaxBytes caps one attachment returned to the
// controller. The bytes cross the Hub as base64 inside a JSON result and the
// desktop reader stops at remoteControlBodyLimit, so the raw file must stay
// well below that ceiling.
const remoteControlFetchFileMaxBytes = 4 << 20

// remoteControlTaskFile reads one file this task produced and returns it to
// the controller. The path is accepted only when the task transcript recorded
// it as a delivered attachment, so a remote-control session cannot read
// arbitrary files on this computer.
func (a *App) remoteControlTaskFile(body json.RawMessage) (map[string]any, error) {
	var req struct {
		ProjectPath string `json:"project_path"`
		Path        string `json:"path"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("远控请求无效")
	}
	path, err := a.remoteControlKnownTask(req.ProjectPath)
	if err != nil {
		return nil, err
	}
	want := remoteControlNormalizeFilePath(req.Path)
	if want == "" {
		return nil, errors.New("没有找到这个文件")
	}
	var resolved string
	for _, item := range a.LoadProjectConversationHistory(path) {
		for _, produced := range item.LocalFilePaths {
			if remoteControlNormalizeFilePath(produced) == want {
				resolved = produced
				break
			}
		}
		if resolved != "" {
			break
		}
	}
	// A recorded path is always absolute; a relative match would resolve
	// against this process's working directory, so fail closed instead.
	if resolved == "" || !filepath.IsAbs(resolved) {
		return nil, errors.New("没有找到这个文件")
	}
	// Lstat so a recorded path swapped for a symlink (or any special file)
	// after the turn cannot be used to read an unrelated target.
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("这个文件已经不在了")
	}
	if info.Size() > remoteControlFetchFileMaxBytes {
		return nil, fmt.Errorf("文件太大（%.1f MB），暂不支持回传", float64(info.Size())/(1<<20))
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, errors.New("这个文件暂时读取失败")
	}
	if len(data) > remoteControlFetchFileMaxBytes {
		return nil, fmt.Errorf("文件太大（%.1f MB），暂不支持回传", float64(len(data))/(1<<20))
	}
	return map[string]any{
		"name":        filepath.Base(resolved),
		"size":        info.Size(),
		"data_base64": base64.StdEncoding.EncodeToString(data),
	}, nil
}

// SaveRemoteControlFile writes one attachment fetched from the controlled
// desktop into a dedicated folder under Downloads and returns the local path.
// It only sees a file name and bytes — the remote path never reaches this
// binding.
func (a *App) SaveRemoteControlFile(name, dataBase64 string) (string, error) {
	name = remoteControlSaveFileName(name)
	if strings.TrimSpace(dataBase64) == "" {
		return "", errors.New("远端没有返回文件内容")
	}
	if len(dataBase64) > remoteControlBodyLimit {
		return "", errors.New("远端文件太大")
	}
	data, err := base64.StdEncoding.DecodeString(dataBase64)
	if err != nil {
		return "", errors.New("远端文件内容无法读取")
	}
	downloads, err := a.GetDownloadsFolder()
	if err != nil || strings.TrimSpace(downloads) == "" {
		return "", errors.New("找不到下载文件夹")
	}
	// A dedicated folder keeps remote files grouped and prevents a same-named
	// download of the user's own from being mistaken for this attachment.
	dir := filepath.Join(downloads, "MaClaw-RemoteFiles")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", errors.New("找不到下载文件夹")
	}
	target := filepath.Join(dir, name)
	// A byte-identical download opens in place instead of stacking copies.
	if same, _ := remoteControlSameFile(target, data); same {
		return target, nil
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		if _, statErr := os.Stat(target); os.IsNotExist(statErr) {
			break
		}
		target = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
	tmp, err := os.CreateTemp(dir, ".remote-*")
	if err != nil {
		return "", errors.New("保存文件失败")
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", errors.New("保存文件失败")
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return "", errors.New("保存文件失败")
	}
	if err := os.Rename(tmpPath, target); err != nil {
		os.Remove(tmpPath)
		return "", errors.New("保存文件失败")
	}
	return target, nil
}

// remoteControlSaveFileName reduces a remote-provided name to a safe Windows
// file name: basename only, no reserved characters, never empty.
func remoteControlSaveFileName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" {
		return "remote-file"
	}
	// Windows device names stay reserved with any extension: NUL.txt cannot
	// be created either, so a remote-sent "con.pdf" would fail the rename.
	stem := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	switch stem {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		name = "_" + name
	}
	return name
}

// remoteControlSameFile reports whether target already holds exactly data.
func remoteControlSameFile(target string, data []byte) (bool, error) {
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(data)) {
		return false, err
	}
	existing, err := os.ReadFile(target)
	if err != nil {
		return false, err
	}
	return bytes.Equal(existing, data), nil
}

// remoteControlNormalizeFilePath compares a controller-supplied path against
// the recorded attachment paths. Comparisons stay case- and
// separator-insensitive so a Windows record still matches its own string.
func remoteControlNormalizeFilePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(path))
}

func trimRemoteControlText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

// remoteControlDirEntry is one subdirectory row in a list_dirs reply.
type remoteControlDirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// remoteControlListDirsResult is one browse page for the remote working
// directory picker on the controller's new-task wizard.
type remoteControlListDirsResult struct {
	Path       string                  `json:"path"`
	Parent     string                  `json:"parent,omitempty"`
	Home       string                  `json:"home,omitempty"`
	DefaultDir string                  `json:"default_dir,omitempty"`
	Roots      []string                `json:"roots,omitempty"`
	Dirs       []remoteControlDirEntry `json:"dirs"`
	Truncated  bool                    `json:"truncated,omitempty"`
}

// remoteControlListDirsMax caps one listing so a huge folder does not stall
// the Hub call.
const remoteControlListDirsMax = 200

// remoteControlListDirs lists the subdirectories of one folder on this
// desktop so the controller can pick a task working directory without
// typing the path blind. An empty path opens the desktop's own default
// working directory (falling back to the home folder).
func (a *App) remoteControlListDirs(body json.RawMessage) (remoteControlListDirsResult, error) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return remoteControlListDirsResult{}, errors.New("远控请求无效")
	}
	home, _ := os.UserHomeDir()
	result := remoteControlListDirsResult{
		Home:       normalizeProjectSessionPath(home),
		DefaultDir: a.currentTaskManagementWorkingDir(),
		Roots:      remoteControlListRoots(),
		Dirs:       []remoteControlDirEntry{},
	}
	dir := strings.TrimSpace(req.Path)
	if dir == "" {
		dir = result.DefaultDir
		if dir == "" {
			dir = result.Home
		}
	}
	normalized := normalizeRecentTaskWorkingDir(dir)
	if normalized == "" {
		return remoteControlListDirsResult{}, errors.New("没有找到这个目录")
	}
	info, err := os.Stat(normalized)
	if err != nil || !info.IsDir() {
		return remoteControlListDirsResult{}, errors.New("没有找到这个目录")
	}
	result.Path = normalized
	if parent := filepath.Dir(normalized); parent != normalized {
		result.Parent = parent
	}
	handle, err := os.Open(normalized)
	if err != nil {
		return remoteControlListDirsResult{}, errors.New("这个目录暂时无法读取")
	}
	defer handle.Close()
	// Stream entries in batches and stop at the cap+1: os.ReadDir would scan a
	// pathological folder (temp dirs can hold 100k+ names) inside the Hub call.
	dirs := make([]remoteControlDirEntry, 0, 64)
	for len(dirs) <= remoteControlListDirsMax {
		batch, err := handle.ReadDir(128)
		for _, entry := range batch {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			// Dot-folders (.git, .idea…) are tooling internals, not work roots;
			// a typed path can still reach them.
			if strings.HasPrefix(name, ".") {
				continue
			}
			dirs = append(dirs, remoteControlDirEntry{Name: name, Path: filepath.Join(normalized, name)})
			if len(dirs) > remoteControlListDirsMax {
				break
			}
		}
		if err == io.EOF || len(dirs) > remoteControlListDirsMax {
			break
		}
		if err != nil {
			return remoteControlListDirsResult{}, errors.New("这个目录暂时无法读取")
		}
	}
	if len(dirs) > remoteControlListDirsMax {
		dirs = dirs[:remoteControlListDirsMax]
		result.Truncated = true
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	result.Dirs = dirs
	return result, nil
}
