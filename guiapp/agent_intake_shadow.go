package guiapp

// agent_intake_shadow.go — shadow-mode intake decision-head recording for the
// desktop AI assistant (agent) input area.
//
// The agent handles a person's line through several existing paths (work-stop
// classification, background chat-task status/follow-up, the shared agent
// loop, and the coding workbench). It has no single intake classifier of its
// own, so the shadow needs:
//
//   - the state the person saw before this turn: the open background chat
//     tasks for this session (plus a still-live foreground loop) and the
//     previous user line from the persisted conversation history;
//   - the outcome the existing handling actually produced, mapped onto the
//     same label space as MaClawSrv: stop/status/follow-up are exact
//     (ResponseSource), a background task created during this turn is new,
//     work addressed while something was already open is change, a coding
//     tab continuation is change and its first line is new, and a plain local
//     chat reply is reply.
//
// This is observation only: the head runs on the shared bounded shadow
// worker after the real handling returns, and any failure is swallowed.
// Records use source "gui-agent" so pairing and analysis keep it separate
// from the desktop bot relay ("gui") and the Bubao workbench ("gui-bubao").

import (
	"log"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
)

const (
	agentIntakeShadowSource = "gui-agent"
	agentIntakeShadowBotID  = "ai-assistant"
)

type agentIntakeShadowAttempt struct {
	snap            *guiIntakeShadowSnap
	sessionKey      string
	projectPath     string
	codingWorkbench bool
	startNewTask    bool
	hadActiveLoop   bool
	prev            string
	openBeforeIDs   []string
	allBeforeIDs    map[string]struct{}
	firstOpenID     string
}

// agentIntakeShadowBegin snapshots the pre-turn state. It returns nil for
// turns that are not a person's typed line in the desktop assistant (host
// tasks, card actions, remote control, MCP/ACP/IM hosts, slash commands).
func (a *App) agentIntakeShadowBegin(handler *IMMessageHandler, req AIAssistantSendRequest, msg IMUserMessage, requestID, text, userID, projectPath string, codingWorkbench bool) (attempt *agentIntakeShadowAttempt) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[intake-shadow] agent begin failed: panic %v", r)
			attempt = nil
		}
	}()
	if a == nil || handler == nil || guiIntakeShadowMode() == "off" {
		return nil
	}
	if msg.HostTask || msg.HostAuthored || req.UIAction || req.HostAuthored ||
		req.RemoteControl || req.GitHubRepoMaint || strings.TrimSpace(req.BackendDisplayText) != "" {
		return nil
	}
	if strings.TrimSpace(req.PromptProfile) != "" || strings.TrimSpace(req.TaskMode) != "" ||
		strings.TrimSpace(req.IMPlatform) != "" || req.HostRawText {
		return nil
	}
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return nil
	}
	model, emb := a.guiIntakeShadowPrepare()
	if model == nil || emb == nil {
		return nil
	}
	logPath := strings.TrimSpace(guiIntakeShadowLogPath(a))
	if logPath == "" {
		return nil
	}
	sessionKey := strings.TrimSpace(userID)
	running, openIDs, allIDs, firstOpenID := agentIntakeShadowRunningTasks(handler, sessionKey)
	prev := agentIntakeShadowPrevText(handler, sessionKey)
	snap := &guiIntakeShadowSnap{
		at:        time.Now(),
		source:    agentIntakeShadowSource,
		botID:     agentIntakeShadowBotID,
		requestID: strings.TrimSpace(requestID),
		text:      text,
		phase:     "execute",
		prev:      prev,
		running:   running,
		logPath:   logPath,
		model:     model,
		embedder:  emb,
	}
	return &agentIntakeShadowAttempt{
		snap:            snap,
		sessionKey:      sessionKey,
		projectPath:     strings.TrimSpace(projectPath),
		codingWorkbench: codingWorkbench,
		startNewTask:    req.StartNewTask,
		hadActiveLoop:   handler.hasActiveLoopForUser(sessionKey),
		prev:            prev,
		openBeforeIDs:   openIDs,
		allBeforeIDs:    allIDs,
		firstOpenID:     firstOpenID,
	}
}

// agentIntakeShadowRunningTasks lists the work the agent's chat surface
// considers live for this session: open background chat tasks, plus a
// still-live foreground loop. allIDs includes closed tasks so a task merely
// loaded from disk is never mistaken for one created during this turn.
func agentIntakeShadowRunningTasks(h *IMMessageHandler, sessionKey string) (tasks []decision.Task, openIDs []string, allIDs map[string]struct{}, firstOpenID string) {
	tasks = []decision.Task{}
	openIDs = []string{}
	allIDs = map[string]struct{}{}
	if h == nil {
		return tasks, openIDs, allIDs, ""
	}
	reg := h.peekChatTasks()
	if reg == nil {
		return tasks, openIDs, allIDs, ""
	}
	list := reg.List(sessionKey)
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].CreatedAtUnix != list[j].CreatedAtUnix {
			return list[i].CreatedAtUnix < list[j].CreatedAtUnix
		}
		return list[i].ID < list[j].ID
	})
	seen := map[string]struct{}{}
	for _, task := range list {
		id := strings.TrimSpace(task.ID)
		if id == "" {
			continue
		}
		allIDs[id] = struct{}{}
		if !chatTaskStatusOpen(task.Status) {
			continue
		}
		txt := strings.TrimSpace(task.Title)
		if txt == "" {
			txt = strings.TrimSpace(task.Prompt)
		}
		if txt == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		openIDs = append(openIDs, id)
		if firstOpenID == "" {
			firstOpenID = id
		}
		tasks = append(tasks, decision.Task{ID: id, Text: txt})
	}
	if ctx := h.getSessionLoopCtx(sessionKey); ctx != nil && !ctx.IsDone() && !ctx.IsCancelled() {
		id := strings.TrimSpace(ctx.ID)
		if id == "" {
			id = strings.TrimSpace(ctx.Runtime.RequestID)
		}
		txt := ""
		if state := h.getSessionLoop(sessionKey); state != nil {
			state.stateMu.RLock()
			txt = strings.TrimSpace(state.userText)
			state.stateMu.RUnlock()
		}
		if txt == "" {
			txt = strings.TrimSpace(ctx.Description)
		}
		if id != "" && txt != "" {
			if _, dup := seen[id]; !dup {
				seen[id] = struct{}{}
				openIDs = append(openIDs, id)
				allIDs[id] = struct{}{}
				tasks = append(tasks, decision.Task{ID: id, Text: txt})
				if firstOpenID == "" {
					firstOpenID = id
				}
			}
		}
	}
	return tasks, openIDs, allIDs, firstOpenID
}

// agentIntakeShadowPrevText returns the last user line in the persisted
// conversation history for this session (saved after each turn, so it is the
// previous line, not this one).
func agentIntakeShadowPrevText(h *IMMessageHandler, sessionKey string) (prev string) {
	defer func() {
		if recover() != nil {
			prev = ""
		}
	}()
	key := strings.TrimSpace(sessionKey)
	if h == nil || h.memory == nil || key == "" {
		return ""
	}
	const tailWindow = 128
	scan := func(entries []agent.ConversationEntry) string {
		for i := len(entries) - 1; i >= 0; i-- {
			entry := entries[i]
			if strings.ToLower(strings.TrimSpace(entry.Role)) != "user" {
				continue
			}
			if text, ok := entry.Content.(string); ok {
				if trimmed := strings.TrimSpace(text); trimmed != "" {
					return trimmed
				}
			}
		}
		return ""
	}
	// The previous user line is almost always inside the tail; only a long
	// tool-heavy turn pushes it past the window, and then the full branch
	// remains the fallback.
	tail := h.memory.LoadActiveBranchTail(key, tailWindow)
	if prev := scan(tail); prev != "" {
		return prev
	}
	if len(tail) < tailWindow {
		return ""
	}
	return scan(h.memory.Load(key))
}

// agentIntakeShadowComplete maps the real handling outcome and enqueues the
// local+outcome pair on the shared shadow worker.
func (a *App) agentIntakeShadowComplete(attempt *agentIntakeShadowAttempt, handler *IMMessageHandler, resp *IMAgentResponse) {
	if a == nil || attempt == nil || attempt.snap == nil {
		return
	}
	kind, externalKind, runID := agentIntakeShadowOutcome(attempt, handler, resp)
	a.guiIntakeShadowComplete(attempt.snap, guiIntakeShadowOutcome{
		at:           time.Now(),
		kind:         kind,
		externalKind: externalKind,
		runID:        runID,
		phase:        "execute",
	})
}

func agentIntakeShadowOutcome(attempt *agentIntakeShadowAttempt, handler *IMMessageHandler, resp *IMAgentResponse) (kind, externalKind, runID string) {
	if attempt == nil || attempt.snap == nil || resp == nil {
		return "", "", ""
	}
	src := strings.TrimSpace(resp.ResponseSource)
	externalKind = src
	switch strings.ToLower(src) {
	case "chat_task_stop":
		return "stop", src, ""
	case "chat_task_status":
		return "status", src, ""
	case "chat_task_follow_up":
		return "supplement", src, attempt.firstOpenID
	}
	if strings.TrimSpace(resp.Error) != "" {
		return "", src, ""
	}
	// A background chat task dispatched during this turn is a new task.
	if handler != nil {
		if reg := handler.peekChatTasks(); reg != nil {
			for _, task := range reg.List(attempt.sessionKey) {
				id := strings.TrimSpace(task.ID)
				if id == "" {
					continue
				}
				if _, existed := attempt.allBeforeIDs[id]; !existed {
					return "new", src, ""
				}
			}
		}
	}
	if len(attempt.openBeforeIDs) > 0 || attempt.hadActiveLoop {
		return "change", src, attempt.firstOpenID
	}
	if attempt.startNewTask {
		return "new", src, ""
	}
	if attempt.codingWorkbench {
		if attempt.prev != "" {
			return "change", src, ""
		}
		return "new", src, ""
	}
	if attempt.projectPath != "" {
		return "new", src, ""
	}
	return "reply", src, ""
}
