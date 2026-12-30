package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
)

// MCP (Model Context Protocol) stdio server over the same TaskManager: any
// external program that speaks MCP (a bot, an agent host, an editor) can drive
// the Gemini for Windows desktop app through gemini_start_task /
// gemini_task_status / gemini_prompt and friends.
const (
	mcpProtocol20250618 = "2025-06-18"
	mcpProtocol20250326 = "2025-03-26"
	mcpProtocol20241105 = "2024-11-05"
	mcpServerName       = "gemini-desktop-acp"
	defaultPromptWaitMs = int64(10 * 60 * 1000)
)

// inflightRequest is one pending JSON-RPC request; the pointer identity keeps
// a finishing handler from deleting a newer request that reuses the same id.
type inflightRequest struct {
	cancel context.CancelFunc
}

// MCPServer serves MCP JSON-RPC 2.0 over stdio (one NDJSON message per line).
// stdout is reserved for protocol messages; logs go to stderr.
type MCPServer struct {
	cfg    Config
	driver UIDriver
	log    *log.Logger
	tasks  *TaskManager
	conn   *acpagent.Conn

	mu        sync.Mutex
	inflight  map[string]*inflightRequest
	handlers  sync.WaitGroup
	closeOnce sync.Once
}

// NewMCPServer wires an MCP stdio server to a UI driver.
func NewMCPServer(cfg Config, driver UIDriver, logger *log.Logger) *MCPServer {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &MCPServer{
		cfg:      cfg,
		driver:   driver,
		log:      logger,
		tasks:    NewTaskManager(cfg, driver, logger),
		inflight: map[string]*inflightRequest{},
	}
}

// ServeStdio reads MCP messages until stdin closes. Every request runs in its
// own goroutine with a cancelable context, so a long gemini_task_wait /
// gemini_prompt never blocks ping, status or cancel calls and can be aborted
// by notifications/cancelled.
func (s *MCPServer) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	s.conn = acpagent.NewConn(r, w)
	defer s.Shutdown()

	for {
		msg, err := s.conn.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "EOF") {
				return nil
			}
			if strings.Contains(err.Error(), "empty line") {
				continue
			}
			s.log.Printf("read error: %v", err)
			continue
		}
		if msg.Request == nil {
			continue
		}
		req := *msg.Request
		if !hasRequestID(req.ID) {
			// Notifications (notifications/initialized, notifications/cancelled,
			// ...) need no response.
			s.handleNotification(req)
			continue
		}
		reqCtx, cancel := context.WithCancel(ctx)
		key := requestIDKey(req.ID)
		inv := &inflightRequest{cancel: cancel}
		s.mu.Lock()
		s.inflight[key] = inv
		s.mu.Unlock()
		s.handlers.Add(1)
		go func() {
			defer s.handlers.Done()
			defer func() {
				cancel()
				s.clearInflight(key, inv)
			}()
			s.handleRequest(reqCtx, req)
		}()
	}
}

// Shutdown cancels active tasks, waits for in-flight request handlers and
// closes the UI driver. It is idempotent and safe to call from any goroutine.
func (s *MCPServer) Shutdown() {
	s.closeOnce.Do(func() {
		s.cancelInflight()
		s.tasks.Close()
		_ = s.driver.Close()
		stopped := make(chan struct{})
		go func() {
			s.handlers.Wait()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(15 * time.Second):
			s.log.Printf("mcp handlers did not finish within 15s")
		}
	})
}

// cancelInflight aborts every pending request context so handlers blocked in a
// task wait or sidecar call finish before Shutdown returns.
func (s *MCPServer) cancelInflight() {
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.inflight))
	for _, inv := range s.inflight {
		if inv != nil && inv.cancel != nil {
			cancels = append(cancels, inv.cancel)
		}
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// handleNotification supports notifications/cancelled: a client aborts a
// pending request (for example a long gemini_task_wait or gemini_prompt) by
// request id. The handler's context is cancelled; gemini_prompt also asks the
// underlying task to stop.
func (s *MCPServer) handleNotification(req acpagent.Request) {
	if req.Method != "notifications/cancelled" {
		return
	}
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
		Reason    string          `json:"reason"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || len(params.RequestID) == 0 {
		return
	}
	key := requestIDKey(params.RequestID)
	s.mu.Lock()
	inv := s.inflight[key]
	s.mu.Unlock()
	if inv == nil || inv.cancel == nil {
		return
	}
	s.log.Printf("cancel mcp request %s: %s", key, strings.TrimSpace(params.Reason))
	inv.cancel()
}

// clearInflight removes key only when it still points at inv, so a finishing
// handler never deletes a newer request that reused the same request id.
func (s *MCPServer) clearInflight(key string, inv *inflightRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[key] == inv {
		delete(s.inflight, key)
	}
}

func requestIDKey(id json.RawMessage) string {
	return strings.TrimSpace(string(id))
}

func (s *MCPServer) handleRequest(ctx context.Context, req acpagent.Request) {
	var (
		res    any
		rpcErr *acpagent.RPCError
	)
	// A panic inside one tool call must become a JSON-RPC error instead of
	// killing the long-lived MCP stdio process.
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Printf("panic handling %s: %v\n%s", req.Method, r, debug.Stack())
				res, rpcErr = nil, acpagent.NewRPCError(acpagent.CodeInternalError, fmt.Sprintf("内部错误：%v", r))
			}
		}()
		res, rpcErr = s.dispatch(ctx, req)
	}()
	if err := s.conn.WriteResponse(req.ID, res, rpcErr); err != nil {
		s.log.Printf("write response %s: %v", req.Method, err)
	}
}

func (s *MCPServer) dispatch(ctx context.Context, req acpagent.Request) (any, *acpagent.RPCError) {
	switch req.Method {
	case "initialize":
		return s.onInitialize(req.Params), nil
	case "ping":
		return map[string]any{}, nil
	case mcp.MethodToolsList:
		return map[string]any{"tools": mcpToolDefinitions()}, nil
	case mcp.MethodToolsCall:
		return s.onToolsCall(ctx, req.Params)
	case "resources/list":
		return map[string]any{"resources": []any{}}, nil
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	case "logging/setLevel":
		return map[string]any{}, nil
	case "completion/complete":
		return nil, acpagent.NewRPCError(acpagent.CodeMethodNotFound, "completion/complete is not supported")
	default:
		return nil, acpagent.NewRPCError(acpagent.CodeMethodNotFound, "method not found: "+req.Method)
	}
}

func (s *MCPServer) onInitialize(raw json.RawMessage) any {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &params)
	}
	proto := negotiateMCPProtocol(params.ProtocolVersion)
	return map[string]any{
		"protocolVersion": proto,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    mcpServerName,
			"title":   "Gemini Desktop (Windows)",
			"version": version,
		},
		"instructions": "通过本机已登录的 Gemini for Windows 桌面端执行任务（共享其账号与额度，不需要 API Key）。" +
			"所有任务在同一个 Gemini 窗口中排队、串行执行：" +
			"gemini_start_task 异步提交任务并返回 taskId，用 gemini_task_status / gemini_task_wait / gemini_task_list 查询，gemini_task_cancel 取消；" +
			"gemini_prompt 一次性同步提交并等待回答；gemini_desktop_status 查看桌面端窗口与队列状态；" +
			"gemini_desktop_stop 立即停止桌面端当前正在进行的生成；" +
			"gemini_desktop_new_chat 新建空白对话（串行，有任务在跑或桌面端生成中时拒绝）。" +
			"任务模式（mode=task，默认）需要 folder 工作目录；对话模式（mode=chat）不需要。",
	}
}

func negotiateMCPProtocol(requested string) string {
	switch strings.TrimSpace(requested) {
	case mcpProtocol20250618, mcpProtocol20250326, mcpProtocol20241105:
		return strings.TrimSpace(requested)
	default:
		return mcpProtocol20250618
	}
}

func (s *MCPServer) onToolsCall(ctx context.Context, raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid tools/call params: "+err.Error())
	}
	args := params.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	switch strings.TrimSpace(params.Name) {
	case "gemini_start_task":
		return s.toolStartTask(args), nil
	case "gemini_task_status":
		return s.toolTaskStatus(args), nil
	case "gemini_task_list":
		return s.toolTaskList(args), nil
	case "gemini_task_wait":
		return s.toolTaskWait(ctx, args), nil
	case "gemini_task_cancel":
		return s.toolTaskCancel(args), nil
	case "gemini_prompt":
		return s.toolPrompt(ctx, args), nil
	case "gemini_desktop_status":
		return s.toolDesktopStatus(ctx), nil
	case "gemini_desktop_stop":
		return s.toolDesktopStop(ctx), nil
	case "gemini_desktop_new_chat":
		return s.toolDesktopNewChat(ctx), nil
	default:
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "unknown tool: "+params.Name)
	}
}

// --- tool implementations ----------------------------------------------------

func (s *MCPServer) toolStartTask(raw json.RawMessage) any {
	var req TaskRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return errToolResult("参数解析失败：" + err.Error())
	}
	snap, err := s.tasks.Submit(req)
	if err != nil {
		return errToolResult(err.Error())
	}
	return okToolResult(marshalJSON(snap), snap)
}

func (s *MCPServer) toolTaskStatus(raw json.RawMessage) any {
	var args struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return errToolResult("参数解析失败：" + err.Error())
	}
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return errToolResult("缺少参数 taskId")
	}
	snap, ok := s.tasks.Get(id)
	if !ok {
		return errToolResult(ErrTaskNotFound.Error() + "：" + id)
	}
	return okToolResult(marshalJSON(snap), snap)
}

func (s *MCPServer) toolTaskList(raw json.RawMessage) any {
	var args struct {
		Limit  int    `json:"limit"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return errToolResult("参数解析失败：" + err.Error())
	}
	tasks, err := s.tasks.List(args.Limit, args.Status)
	if err != nil {
		return errToolResult(err.Error())
	}
	payload := taskListResult{Tasks: tasks, Stats: s.tasks.Stats()}
	return okToolResult(marshalJSON(payload), payload)
}

func (s *MCPServer) toolTaskCancel(raw json.RawMessage) any {
	var args struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return errToolResult("参数解析失败：" + err.Error())
	}
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return errToolResult("缺少参数 taskId")
	}
	snap, err := s.tasks.Cancel(id)
	if err != nil {
		return errToolResult(err.Error() + "：" + id)
	}
	return okToolResult(marshalJSON(snap), snap)
}

func (s *MCPServer) toolTaskWait(ctx context.Context, raw json.RawMessage) any {
	var args struct {
		TaskID    string `json:"taskId"`
		TimeoutMs int64  `json:"timeoutMs"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return errToolResult("参数解析失败：" + err.Error())
	}
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return errToolResult("缺少参数 taskId")
	}
	snap, timedOut, err := s.tasks.WaitTimeout(ctx, id, msDuration(args.TimeoutMs))
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			return errToolResult(ErrTaskNotFound.Error() + "：" + id)
		}
		if errors.Is(err, context.Canceled) {
			return errToolResultWithData("等待已取消（任务仍在队列或执行中，可用 gemini_task_status 继续查询）", taskWaitResult{Task: snap})
		}
		return errToolResult("等待任务失败：" + err.Error())
	}
	payload := taskWaitResult{Task: snap, TimedOut: timedOut}
	if timedOut {
		return okToolResult(marshalJSON(payload), payload)
	}
	return finishedTaskResult(snap, payload)
}

func (s *MCPServer) toolPrompt(ctx context.Context, raw json.RawMessage) any {
	var args struct {
		TaskRequest
		TimeoutMs int64 `json:"timeoutMs"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return errToolResult("参数解析失败：" + err.Error())
	}
	timeoutMs := args.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultPromptWaitMs
	}
	snap, err := s.tasks.Submit(args.TaskRequest)
	if err != nil {
		return errToolResult(err.Error())
	}
	final, timedOut, werr := s.tasks.WaitTimeout(ctx, snap.TaskID, msDuration(timeoutMs))
	if werr != nil {
		if errors.Is(werr, ErrTaskNotFound) {
			return errToolResult(ErrTaskNotFound.Error() + "：" + snap.TaskID)
		}
		cancelled, _ := s.tasks.Cancel(snap.TaskID)
		if errors.Is(werr, context.Canceled) {
			return errToolResultWithData(fmt.Sprintf("请求已取消，已请求取消任务（taskId=%s）；可用 gemini_task_status 查询最终状态", snap.TaskID), cancelled)
		}
		return errToolResult("等待任务失败：" + werr.Error())
	}
	if timedOut {
		cancelled, _ := s.tasks.Cancel(snap.TaskID)
		msg := fmt.Sprintf("等待任务超时（%dms），已请求取消；taskId=%s，可用 gemini_task_status 继续查询", timeoutMs, snap.TaskID)
		return errToolResultWithData(msg, cancelled)
	}
	return finishedTaskResult(final, final)
}

// toolDesktopStop clicks Gemini's Stop control. A task running in this process
// sees the generation stop (no new reply) and fails promptly via the turn
// loop's stall detector; use gemini_task_cancel to cancel a specific task.
func (s *MCPServer) toolDesktopStop(ctx context.Context) any {
	stopCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stopped, err := s.driver.Stop(stopCtx)
	if err != nil {
		return errToolResult("停止 Gemini 桌面端生成失败：" + err.Error())
	}
	payload := map[string]any{"stopped": stopped}
	return okToolResult(marshalJSON(payload), payload)
}

// toolDesktopNewChat starts a fresh Gemini conversation without sending a
// prompt. DesktopNewChat refuses while tasks are active or the window is busy
// and holds the cross-process turn lock for the click.
func (s *MCPServer) toolDesktopNewChat(ctx context.Context) any {
	opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.tasks.DesktopNewChat(opCtx); err != nil {
		return errToolResult(err.Error())
	}
	payload := map[string]any{"newChat": true}
	return okToolResult(marshalJSON(payload), payload)
}

func (s *MCPServer) toolDesktopStatus(ctx context.Context) any {
	stCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	st, err := s.driver.Status(stCtx)
	payload := map[string]any{
		"desktop": st,
		"tasks":   s.tasks.Stats(),
		"version": version,
		"mode":    s.cfg.Mode,
		"folder":  s.cfg.Folder,
		"model":   s.cfg.Model,
	}
	if err != nil {
		payload["desktopError"] = err.Error()
		return errToolResultWithData(marshalJSON(payload), payload)
	}
	return okToolResult(marshalJSON(payload), payload)
}

// finishedTaskResult maps a terminal task snapshot to a tool result: success
// returns the reply text, failure/cancel returns isError with the reason.
func finishedTaskResult(snap TaskSnapshot, structured any) map[string]any {
	switch snap.Status {
	case taskStatusSucceeded:
		return okToolResult(snap.Result, structured)
	case taskStatusCancelled:
		return errToolResultWithData("任务已取消（"+snap.TaskID+"）", structured)
	default:
		msg := snap.Error
		if msg == "" {
			msg = "任务失败"
		}
		return errToolResultWithData(msg, structured)
	}
}

func okToolResult(text string, structured any) map[string]any {
	return mcpToolResult(text, structured, false)
}

func errToolResult(text string) map[string]any {
	return mcpToolResult(text, nil, true)
}

func errToolResultWithData(text string, structured any) map[string]any {
	return mcpToolResult(text, structured, true)
}

func mcpToolResult(text string, structured any, isError bool) map[string]any {
	if text == "" {
		text = "（空）"
	}
	res := map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
	if structured != nil {
		res["structuredContent"] = structured
	}
	return res
}

func msDuration(ms int64) time.Duration {
	if ms <= 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

func marshalJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// --- tool schemas ------------------------------------------------------------

func mcpToolDefinitions() []map[string]any {
	modeProp := func() map[string]any {
		return map[string]any{
			"type":        "string",
			"enum":        []string{"task", "chat"},
			"description": "Gemini 桌面端模式：task=任务模式（需要 folder 工作目录，默认）；chat=对话模式（不需要目录）。省略则用服务端默认模式。",
		}
	}
	folderProp := func() map[string]any {
		return map[string]any{
			"type":        "string",
			"description": "任务模式下的工作目录绝对路径（Gemini 会连接该文件夹）。省略则用服务端 -folder 默认值。",
		}
	}
	modelProp := func() map[string]any {
		return map[string]any{
			"type":        "string",
			"enum":        []string{"", "keep", "auto", "helium", "neon", "carbon"},
			"description": "模型：auto / helium / neon / carbon；留空或 keep 表示保持 Gemini 桌面端当前选中的模型。",
		}
	}
	promptProp := func() map[string]any {
		return map[string]any{
			"type":        "string",
			"description": "发给 Gemini 的完整提示词（纯文本）。",
		}
	}
	return []map[string]any{
		{
			"name":  "gemini_start_task",
			"title": "发起 Gemini 任务（异步）",
			"description": "在 Gemini for Windows 桌面端提交一个任务并立即返回 taskId（不等待执行）。" +
				"任务进入本进程的内存队列，由单个 Gemini 窗口按提交顺序串行执行。" +
				"用 gemini_task_status 查询状态与结果，gemini_task_wait 等待完成，gemini_task_list 查看队列，gemini_task_cancel 取消。" +
				"返回 JSON 快照：taskId, status(queued/running/succeeded/failed/cancelled), stage, mode, folder, model, promptPreview, createdAt, startedAt, finishedAt, elapsedMs, queuePosition, result, error。",
			"inputSchema": objectSchema(map[string]any{
				"prompt": promptProp(),
				"mode":   modeProp(),
				"folder": folderProp(),
				"model":  modelProp(),
			}, "prompt"),
			"annotations": map[string]any{"readOnlyHint": false, "openWorldHint": false},
		},
		{
			"name":        "gemini_task_status",
			"title":       "查询 Gemini 任务状态",
			"description": "按 taskId 查询任务当前状态与结果（JSON 快照）。状态为 queued/running 时任务仍在进行；succeeded 时 result 是 Gemini 的回复；failed 时 error 是失败原因；cancelled 表示已取消。",
			"inputSchema": objectSchema(map[string]any{
				"taskId": map[string]any{"type": "string", "description": "gemini_start_task 返回的任务 ID（gtask_ 开头）。"},
			}, "taskId"),
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			"name":        "gemini_task_list",
			"title":       "列出 Gemini 任务",
			"description": "列出本进程内存中的任务（最新在前）及队列统计。可用 status 过滤，limit 限制条数（默认 20，最大 100）。",
			"inputSchema": objectSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "最多返回多少条（默认 20，最大 100）。", "minimum": 1, "maximum": 100},
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{"queued", "running", "succeeded", "failed", "cancelled"},
					"description": "只返回该状态的任务。",
				},
			}),
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			"name":  "gemini_task_wait",
			"title": "等待 Gemini 任务",
			"description": "等待指定任务结束（最多 timeoutMs 毫秒；省略或 0 表示一直等到任务结束）。" +
				"任务成功返回 Gemini 的回复文本；失败或取消返回 isError=true 和原因；超时返回 timedOut=true 的 JSON（任务仍在继续，可再次 wait 或 cancel）。",
			"inputSchema": objectSchema(map[string]any{
				"taskId":    map[string]any{"type": "string", "description": "任务 ID（gtask_ 开头）。"},
				"timeoutMs": map[string]any{"type": "integer", "description": "最长等待毫秒数；0 或省略表示不设超时。", "minimum": 0},
			}, "taskId"),
			"annotations": map[string]any{"readOnlyHint": false, "openWorldHint": false},
		},
		{
			"name":  "gemini_task_cancel",
			"title": "取消 Gemini 任务",
			"description": "取消排队中或执行中的任务（运行中的任务会点击 Gemini 的停止按钮并丢弃回复）。" +
				"对已结束的任务调用是安全的，会原样返回其快照。",
			"inputSchema": objectSchema(map[string]any{
				"taskId": map[string]any{"type": "string", "description": "任务 ID（gtask_ 开头）。"},
			}, "taskId"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false},
		},
		{
			"name":  "gemini_prompt",
			"title": "同步调用 Gemini 桌面端",
			"description": "一次性同步执行：提交任务并等待结果，成功时直接返回 Gemini 的回复文本。" +
				"内部同样进入串行队列，会等待前面的任务。默认超时 10 分钟（timeoutMs 可调）；超时会请求取消任务并通过 taskId 报告。" +
				"只想异步执行时用 gemini_start_task。",
			"inputSchema": objectSchema(map[string]any{
				"prompt":    promptProp(),
				"mode":      modeProp(),
				"folder":    folderProp(),
				"model":     modelProp(),
				"timeoutMs": map[string]any{"type": "integer", "description": "等待超时毫秒数（默认 600000，即 10 分钟）。", "minimum": 0},
			}, "prompt"),
			"annotations": map[string]any{"readOnlyHint": false, "openWorldHint": false},
		},
		{
			"name":        "gemini_desktop_status",
			"title":       "查看 Gemini 桌面端状态",
			"description": "返回 Gemini for Windows 窗口的 UI 自动化状态（窗口是否存在、是否最小化、是否正在生成、输入框/复制按钮等）以及本服务的任务队列统计。",
			"inputSchema": objectSchema(map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			"name":  "gemini_desktop_stop",
			"title": "停止 Gemini 桌面端生成",
			"description": "立即点击 Gemini 桌面端的停止按钮，中止当前正在进行的回答生成（生成卡住或需要打断时使用）。" +
				"若本服务有任务正在执行，该任务会很快以失败（已停止生成）结束；要按 taskId 精确取消任务请用 gemini_task_cancel。",
			"inputSchema": objectSchema(map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false},
		},
		{
			"name":  "gemini_desktop_new_chat",
			"title": "新建 Gemini 对话",
			"description": "点击 Gemini 桌面端的“发起新对话”，开启一个空白对话以重置上下文（不发送任何提示词）。" +
				"操作通过跨进程回合锁串行；本服务有任务正在执行/排队或桌面端正忙于生成时会拒绝，避免清掉正在使用的对话。",
			"inputSchema": objectSchema(map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false},
		},
	}
}

func objectSchema(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}
