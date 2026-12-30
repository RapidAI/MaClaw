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

// Server is the ACP stdio agent that forwards prompts to the Gemini for
// Windows desktop app. Every turn runs as a task in the shared TaskManager, so
// a client can also submit, poll, wait for and cancel tasks through the
// gemini/* extension methods while another turn is queued.
type Server struct {
	cfg    Config
	driver UIDriver
	conn   *acpagent.Conn
	log    *log.Logger
	tasks  *TaskManager

	mu           sync.Mutex
	sessions     map[string]*sessionState
	sessionTasks map[string]string
	reqCancels   map[int64]context.CancelFunc
	reqSeq       int64

	handlers  sync.WaitGroup
	closeOnce sync.Once
}

type sessionState struct {
	ID    string
	Cwd   string
	Model string
	Mode  string
}

// NewServer wires the ACP server to a UI driver.
func NewServer(cfg Config, driver UIDriver, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Server{
		cfg:          cfg,
		driver:       driver,
		log:          logger,
		tasks:        NewTaskManager(cfg, driver, logger),
		sessions:     map[string]*sessionState{},
		sessionTasks: map[string]string{},
		reqCancels:   map[int64]context.CancelFunc{},
	}
}

// ServeStdio runs the ACP agent loop until stdin closes. session/prompt runs
// asynchronously so session/cancel can be processed mid-turn.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	s.conn = acpagent.NewConn(r, w)
	defer s.Shutdown()

	for {
		req, err := s.conn.ReadRequest()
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
		switch req.Method {
		case "session/prompt":
			reqCopy := req
			reqCtx, done := s.trackRequest(ctx)
			s.handlers.Add(1)
			go func() {
				defer s.handlers.Done()
				defer done()
				s.answerPrompt(reqCtx, reqCopy)
			}()
		case "gemini/task_wait", "gemini/desktop_status", "gemini/desktop_stop", "gemini/desktop_new_chat":
			reqCopy := req
			reqCtx, done := s.trackRequest(ctx)
			s.handlers.Add(1)
			go func() {
				defer s.handlers.Done()
				defer done()
				if err := s.handle(reqCtx, reqCopy); err != nil {
					s.log.Printf("handle %s: %v", reqCopy.Method, err)
				}
			}()
		case "session/cancel":
			s.onSessionCancel(req.Params)
			if hasRequestID(req.ID) {
				_ = s.conn.WriteResponse(req.ID, map[string]any{}, nil)
			}
		default:
			if err := s.handle(ctx, req); err != nil {
				s.log.Printf("handle %s: %v", req.Method, err)
			}
		}
	}
}

func hasRequestID(id json.RawMessage) bool {
	return len(id) > 0 && string(id) != "null"
}

func (s *Server) cancelSessionTasks() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessionTasks))
	for _, id := range s.sessionTasks {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		_, _ = s.tasks.Cancel(id)
	}
}

// Shutdown cancels active session tasks, stops the task worker and closes the
// UI driver. It is idempotent and safe to call from any goroutine.
func (s *Server) Shutdown() {
	s.closeOnce.Do(func() {
		s.cancelSessionTasks()
		s.cancelRequests()
		s.tasks.Close()
		_ = s.driver.Close()
		stopped := make(chan struct{})
		go func() {
			s.handlers.Wait()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			s.log.Printf("acp handlers did not finish within 10s")
		}
	})
}

// trackRequest derives a cancelable context for one in-flight request and
// registers its cancel so Shutdown can abort pending handlers before closing
// the UI driver. The returned cleanup cancels and unregisters the request.
func (s *Server) trackRequest(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	s.reqSeq++
	id := s.reqSeq
	if s.reqCancels == nil {
		s.reqCancels = map[int64]context.CancelFunc{}
	}
	s.reqCancels[id] = cancel
	s.mu.Unlock()
	return ctx, func() {
		cancel()
		s.mu.Lock()
		delete(s.reqCancels, id)
		s.mu.Unlock()
	}
}

// cancelRequests aborts every in-flight request context.
func (s *Server) cancelRequests() {
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.reqCancels))
	for _, cancel := range s.reqCancels {
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (s *Server) handle(ctx context.Context, req acpagent.Request) error {
	isNotif := !hasRequestID(req.ID)
	var (
		res    any
		rpcErr *acpagent.RPCError
	)
	// Control-plane handlers call into the UI driver directly; a panic there
	// must become one RPC error instead of killing the long-lived stdio server.
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Printf("panic handling %s: %v\n%s", req.Method, r, debug.Stack())
				res, rpcErr = nil, acpagent.NewRPCError(acpagent.CodeInternalError, fmt.Sprintf("内部错误：%v", r))
			}
		}()
		switch req.Method {
		case "initialize":
			res = s.initializeResult()
		case "session/new":
			res, rpcErr = s.onSessionNew(req.Params)
		case "session/set_model":
			res, rpcErr = s.onSessionSetModel(req.Params)
		case "session/set_config_option":
			res, rpcErr = s.onSessionSetConfigOption(req.Params)
		case "gemini/task_submit":
			res, rpcErr = s.onTaskSubmit(req.Params)
		case "gemini/task_status":
			res, rpcErr = s.onTaskStatus(req.Params)
		case "gemini/task_list":
			res, rpcErr = s.onTaskList(req.Params)
		case "gemini/task_cancel":
			res, rpcErr = s.onTaskCancel(req.Params)
		case "gemini/task_wait":
			res, rpcErr = s.onTaskWait(ctx, req.Params)
		case "gemini/desktop_status":
			res, rpcErr = s.onDesktopStatus(ctx)
		case "gemini/desktop_stop":
			res, rpcErr = s.onDesktopStop(ctx)
		case "gemini/desktop_new_chat":
			res, rpcErr = s.onDesktopNewChat(ctx)
		case "session/load":
			rpcErr = acpagent.NewRPCError(acpagent.CodeMethodNotFound, "session/load is not supported")
		case "authenticate":
			rpcErr = acpagent.NewRPCError(acpagent.CodeMethodNotFound, "authenticate is not supported")
		case "authenticated", mcp.MethodNotificationsInit, "initialized":
			if !isNotif {
				res = map[string]any{}
			}
		default:
			if isNotif {
				s.log.Printf("ignore notification %q", req.Method)
				return
			}
			rpcErr = acpagent.NewRPCError(acpagent.CodeMethodNotFound, "method not found: "+req.Method)
		}
	}()
	return s.reply(req, res, rpcErr)
}

func (s *Server) reply(req acpagent.Request, result any, rpcErr *acpagent.RPCError) error {
	if !hasRequestID(req.ID) {
		return nil
	}
	return s.conn.WriteResponse(req.ID, result, rpcErr)
}

func (s *Server) initializeResult() acpagent.InitializeResult {
	return acpagent.InitializeResult{
		ProtocolVersion: acpagent.ProtocolVersion,
		AgentCapabilities: map[string]any{
			"loadSession": false,
			"promptCapabilities": map[string]any{
				"image":           false,
				"audio":           false,
				"embeddedContext": false,
			},
			"mcpCapabilities": map[string]any{
				"http": false,
				"sse":  false,
			},
		},
		AgentInfo: acpagent.ImplementationInfo{
			Name:    "gemini-desktop-acp",
			Title:   "Gemini Desktop (Windows)",
			Version: version,
		},
	}
}

func (s *Server) defaultMode() string {
	mode := strings.ToLower(strings.TrimSpace(s.cfg.Mode))
	if mode != "chat" {
		mode = "task"
	}
	return mode
}

func modeConfigOption(current string) acpagent.SessionConfigOption {
	return acpagent.SessionConfigOption{
		ID:           "mode",
		Name:         "模式",
		Category:     "mode",
		CurrentValue: current,
		Options: []acpagent.SessionConfigOptionValue{
			{Value: "task", Name: "任务模式（连接工作目录并操作其中的文件）"},
			{Value: "chat", Name: "对话模式（不连接工作目录）"},
		},
	}
}

func (s *Server) onSessionNew(raw json.RawMessage) (any, *acpagent.RPCError) {
	var params acpagent.SessionNewParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid session/new params: "+err.Error())
		}
	}
	id := "gdesk_" + randomHex(10)
	model := normalizeModelID(s.cfg.Model)
	if model == "keep" {
		model = ""
	}
	mode := s.defaultMode()
	sess := &sessionState{ID: id, Cwd: strings.TrimSpace(params.Cwd), Model: model, Mode: mode}
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()
	return acpagent.SessionNewResult{
		SessionID: id,
		Models: &acpagent.SessionModelsState{
			CurrentModelID: model,
			AvailableModels: []acpagent.SessionModelInfo{
				{ModelID: "auto", Name: "Auto（自动）", Description: "由 Gemini 桌面端根据需求调整回答"},
				{ModelID: "helium", Name: "Helium（日常帮助）"},
				{ModelID: "neon", Name: "Neon（更深入的分析）"},
				{ModelID: "carbon", Name: "Carbon（代码和复杂工作）"},
			},
		},
		ConfigOptions: []acpagent.SessionConfigOption{modeConfigOption(mode)},
	}, nil
}

func (s *Server) onSessionSetModel(raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		SessionID string `json:"sessionId"`
		ModelID   string `json:"modelId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid session/set_model params: "+err.Error())
	}
	model := normalizeModelID(params.ModelID)
	if model != "" && model != "acp" {
		if !isKnownModel(model) {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "unknown model: "+params.ModelID+"（可选 auto / helium / neon / carbon）")
		}
		s.mu.Lock()
		if sess := s.sessions[strings.TrimSpace(params.SessionID)]; sess != nil {
			sess.Model = model
		}
		s.mu.Unlock()
	}
	return map[string]any{}, nil
}

func (s *Server) onSessionSetConfigOption(raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid session/set_config_option params: "+err.Error())
	}
	sid := strings.TrimSpace(params.SessionID)
	switch strings.ToLower(strings.TrimSpace(params.ConfigID)) {
	case "model":
		model := normalizeModelID(params.Value)
		if model == "" {
			break
		}
		if !isKnownModel(model) {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "unknown model: "+params.Value+"（可选 auto / helium / neon / carbon）")
		}
		s.mu.Lock()
		if sess := s.sessions[sid]; sess != nil {
			sess.Model = model
		}
		s.mu.Unlock()
	case "mode":
		mode := strings.ToLower(strings.TrimSpace(params.Value))
		if mode != "task" && mode != "chat" {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "unknown mode: "+params.Value+"（可选 task / chat）")
		}
		s.mu.Lock()
		if sess := s.sessions[sid]; sess != nil {
			sess.Mode = mode
		}
		s.mu.Unlock()
	}
	return map[string]any{}, nil
}

func (s *Server) onSessionCancel(raw json.RawMessage) {
	var params acpagent.SessionCancelParams
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &params)
	}
	sid := strings.TrimSpace(params.SessionID)
	if sid == "" {
		return
	}
	s.mu.Lock()
	taskID := s.sessionTasks[sid]
	s.mu.Unlock()
	if taskID != "" {
		_, _ = s.tasks.Cancel(taskID)
	}
}

func (s *Server) answerPrompt(ctx context.Context, req acpagent.Request) {
	var (
		result any
		rpcErr *acpagent.RPCError
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Printf("panic handling session/prompt: %v\n%s", r, debug.Stack())
				result, rpcErr = nil, acpagent.NewRPCError(acpagent.CodeInternalError, fmt.Sprintf("内部错误：%v", r))
			}
		}()
		result, rpcErr = s.handlePrompt(ctx, req.Params)
	}()
	if err := s.reply(req, result, rpcErr); err != nil {
		s.log.Printf("reply session/prompt: %v", err)
	}
}

func (s *Server) handlePrompt(parent context.Context, raw json.RawMessage) (any, *acpagent.RPCError) {
	var params acpagent.SessionPromptParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid session/prompt params: "+err.Error())
	}
	sid := strings.TrimSpace(params.SessionID)
	if sid == "" {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "sessionId is required")
	}
	prompt := acpagent.PromptText(params.Prompt)
	if strings.TrimSpace(prompt) == "" {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "prompt has no text content")
	}

	s.mu.Lock()
	sess := s.sessions[sid]
	prevTaskID := s.sessionTasks[sid]
	s.mu.Unlock()
	if sess == nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "unknown sessionId")
	}
	if prevTaskID != "" {
		_, _ = s.tasks.Cancel(prevTaskID)
	}

	emit := func(delta string) error {
		if delta == "" {
			return nil
		}
		return s.conn.WriteNotification("session/update", acpagent.SessionUpdateParams{
			SessionID: sid,
			Update: map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content": map[string]any{
					"type": "text",
					"text": delta,
				},
			},
		})
	}

	snap, err := s.tasks.submit(TaskRequest{
		Prompt: prompt,
		Mode:   sess.Mode,
		Folder: sess.Cwd,
		Model:  sess.Model,
	}, emit)
	if err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInternalError, err.Error())
	}
	taskID := snap.TaskID
	s.mu.Lock()
	s.sessionTasks[sid] = taskID
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.sessionTasks[sid] == taskID {
			delete(s.sessionTasks, sid)
		}
		s.mu.Unlock()
	}()

	final, waitErr := s.tasks.Wait(parent, taskID)
	if waitErr != nil {
		// The connection or process is going away: drop the turn.
		_, _ = s.tasks.Cancel(taskID)
		return acpagent.SessionPromptResult{StopReason: acpagent.StopCancelled}, nil
	}
	switch final.Status {
	case taskStatusSucceeded:
		return acpagent.SessionPromptResult{StopReason: acpagent.StopEndTurn}, nil
	case taskStatusCancelled:
		return acpagent.SessionPromptResult{StopReason: acpagent.StopCancelled}, nil
	default:
		msg := final.Error
		if msg == "" {
			msg = "Gemini 桌面端任务失败"
		}
		return nil, acpagent.NewRPCError(acpagent.CodeInternalError, msg)
	}
}

// --- gemini/* task extension methods -----------------------------------------

type taskListResult struct {
	Tasks []TaskSnapshot `json:"tasks"`
	Stats TaskStats      `json:"stats"`
}

type taskWaitResult struct {
	Task     TaskSnapshot `json:"task"`
	TimedOut bool         `json:"timedOut"`
}

func (s *Server) onTaskSubmit(raw json.RawMessage) (any, *acpagent.RPCError) {
	var req TaskRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid gemini/task_submit params: "+err.Error())
		}
	}
	snap, err := s.tasks.Submit(req)
	if err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, err.Error())
	}
	return snap, nil
}

func (s *Server) onTaskStatus(raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid gemini/task_status params: "+err.Error())
	}
	snap, ok := s.tasks.Get(params.TaskID)
	if !ok {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, ErrTaskNotFound.Error()+": "+strings.TrimSpace(params.TaskID))
	}
	return snap, nil
}

func (s *Server) onTaskList(raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		Limit  int    `json:"limit"`
		Status string `json:"status"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid gemini/task_list params: "+err.Error())
		}
	}
	tasks, err := s.tasks.List(params.Limit, params.Status)
	if err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, err.Error())
	}
	return taskListResult{Tasks: tasks, Stats: s.tasks.Stats()}, nil
}

func (s *Server) onTaskCancel(raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid gemini/task_cancel params: "+err.Error())
	}
	snap, err := s.tasks.Cancel(params.TaskID)
	if err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, ErrTaskNotFound.Error()+": "+strings.TrimSpace(params.TaskID))
	}
	return snap, nil
}

func (s *Server) onTaskWait(ctx context.Context, raw json.RawMessage) (any, *acpagent.RPCError) {
	var params struct {
		TaskID    string `json:"taskId"`
		TimeoutMs int64  `json:"timeoutMs"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, "invalid gemini/task_wait params: "+err.Error())
	}
	timeout := time.Duration(0)
	if params.TimeoutMs > 0 {
		timeout = time.Duration(params.TimeoutMs) * time.Millisecond
	}
	snap, timedOut, err := s.tasks.WaitTimeout(ctx, params.TaskID, timeout)
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			return nil, acpagent.NewRPCError(acpagent.CodeInvalidParams, ErrTaskNotFound.Error()+": "+strings.TrimSpace(params.TaskID))
		}
		if errors.Is(err, context.Canceled) {
			return nil, acpagent.NewRPCError(acpagent.CodeInternalError, "等待已取消")
		}
		return nil, acpagent.NewRPCError(acpagent.CodeInternalError, "等待任务失败："+err.Error())
	}
	return taskWaitResult{Task: snap, TimedOut: timedOut}, nil
}

// onDesktopStop clicks Gemini's Stop control for whatever is generating in
// the shared window. It runs asynchronously (ServeStdio dispatches it in a
// goroutine) so a long turn or queue does not block the ACP read loop while
// the stop request waits for the sidecar turn slot.
func (s *Server) onDesktopStop(ctx context.Context) (any, *acpagent.RPCError) {
	stopCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stopped, err := s.driver.Stop(stopCtx)
	if err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInternalError, "停止 Gemini 桌面端生成失败："+err.Error())
	}
	return map[string]any{"stopped": stopped}, nil
}

// onDesktopNewChat clicks "new chat" on the Gemini window without submitting a
// prompt. It runs asynchronously (ServeStdio dispatches it in a goroutine) and
// serialises through the task manager's cross-process turn lock.
func (s *Server) onDesktopNewChat(ctx context.Context) (any, *acpagent.RPCError) {
	opCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.tasks.DesktopNewChat(opCtx); err != nil {
		return nil, acpagent.NewRPCError(acpagent.CodeInternalError, err.Error())
	}
	return map[string]any{"newChat": true}, nil
}

func (s *Server) onDesktopStatus(parent context.Context) (any, *acpagent.RPCError) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	st, err := s.driver.Status(ctx)
	payload := map[string]any{
		"desktop": st,
		"tasks":   s.tasks.Stats(),
		"version": version,
		"mode":    s.defaultMode(),
		"folder":  s.cfg.Folder,
		"model":   s.cfg.Model,
	}
	if err != nil {
		payload["desktopError"] = err.Error()
	}
	return payload, nil
}
