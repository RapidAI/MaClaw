package guiapp

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// 布宝插需求：任务在跑的时候，用户补一句新要求或改方向。
//
// 文章（Loomy 2.0 的 Wow 超级助手）把「任务进行中随时加需求、改方向」列为
// 最值钱的一条，理由是 workbuddy 一类工具「任务一旦跑起来就插不进新要求，
// 只能等它结束再排队」。布宝今天正是那堵墙：运行中的任务发命令被
// mcpSendCommand 硬拒（mcp_tasks.go 的 errMCPTaskRunning），错误原文
// 「任务还在运行，先停止或等这轮结束再发命令」会冒到用户面前。
//
// 这条路不走 mcpSendCommand：它要的是一个**新轮次**，而插需求要的是
// **当前轮接着干** —— 不重启、不换 run id。
//
// 实现复用 agent loop 已有的注入通道：
//
//   - 写入：IMMessageHandler.accumulateInjection(userID, text)
//     （im_loop_control.go）—— 排队给正在跑的那一轮。
//   - 消费：appendPendingSteerInjections（im_agent_loop_iteration.go）
//     在每次迭代边界把它取出来，as a user-role message 拼进当前对话。
//
// 键空间是同源的：MCP 轮次的 userID 就是 desktop-user:<projectPath>
// （acp_ai_assistant_backend.go 的 RunAIAssistantProgrammingPrompt →
// desktopAIAssistantUserIDForProjectPath → projectSessionOwnerID），
// 而消费点用的就是这个 userID。所以补充不会静默丢掉。
//
// 注入必须带引导包装：裸文本进 pendingInjection 会被当 system 角色补充，
// 语义退化成「背景」而不是「指令」；buildGuideLaunchInjection 包的那层
// 让消费端认出它是引导发射，落到用户角色。

// errBubaoSteerNotRunning says the task is not running, so there is no
// round to steer. The caller falls back to a normal command.
var errBubaoSteerNotRunning = errors.New("这件活现在没在跑")

// BubaoSteerTask injects a supplement into a task that is already running.
//
// It never starts a new round: a task that is not running is refused with a
// clear error so the caller can send it a normal command instead.
//
// The result says whether the supplement was queued (accepted) and whether
// the round is still live (running). A queued supplement that the round
// ends before reading is reported back by the caller through
// BubaoSteerPendingNote — silence would read as "it took effect".
func (a *App) BubaoSteerTask(projectPath, text string) (map[string]any, error) {
	path := normalizeProjectSessionPath(projectPath)
	if a == nil || path == "" {
		return nil, errors.New("没有找到这个任务")
	}
	supplement := strings.TrimSpace(text)
	if supplement == "" {
		return nil, errors.New("补充的内容是空的")
	}

	// 权威状态是 MCP 任务视图：板面上的「进行中」是前端快照，可能滞后。
	view, known := a.mcpViewFromRegistry(path)
	if !known {
		return nil, errors.New("没有找到这个任务")
	}
	if view.Status != mcpStatusRunning {
		return nil, errBubaoSteerNotRunning
	}

	userID := desktopAIAssistantUserIDForProjectPath(path)
	handler := a.imHandler
	if handler == nil {
		return nil, errors.New("助手还没准备好，稍后再试一次")
	}

	// 这轮还活着吗？活着的轮次才有下一次迭代边界可读。
	running := handler.hasActiveLoopForUser(userID)

	// 排队。用引导包装：消费端据此把它当用户角色的话，而不是系统背景。
	//
	// accumulateInjection 是无返回的写入口，所以「排队成功」靠写完读一次
	// 队列来判定 —— 那也是消费点读的那份队列，读到的就是真相。
	handler.accumulateInjection(userID, buildGuideLaunchInjection(supplement))
	queued := false
	if raw, ok := handler.pendingInjection.Load(userID); ok {
		if text, _ := raw.(string); strings.Contains(text, supplement) {
			queued = true
		}
	}

	result := map[string]any{
		"project_path": path,
		"task_id":      view.TaskID,
		"run_id":       view.RunID,
		"accepted":     queued,
		"running":      running,
		"kind":         BubaoSteerKindAppend,
	}
	steerID := ""
	if queued {
		steerID = fmt.Sprintf("steer-%d", bubaoSteerTicketSeq.Add(1))
		bubaoRecordSteerTicket(userID, &BubaoSteerTicket{
			ID:          steerID,
			ProjectPath: path,
			RunID:       view.RunID,
			Kind:        BubaoSteerKindAppend,
			Text:        supplement,
			Status:      BubaoSteerStatusQueued,
			QueuedAt:    bubaoSteerNow().UTC().Format(time.RFC3339),
			Note:        "已排队，将在下一步迭代边界消费",
		})
		result["steer_id"] = steerID
		result["status"] = BubaoSteerStatusQueued
	}
	if !queued {
		// 写不进去：这一轮已经封口，或者队列被换掉了。这是能说的实话。
		result["status"] = BubaoSteerStatusUnconsumed
		result["reason"] = "这一轮已经收不到新的调整了，稍后再试一次"
	}
	return result, nil
}

// BubaoSteerPendingNote reports a supplement that was queued but never read.
//
// The queue survives the round: a task that finished before reaching an
// iteration boundary keeps the supplement for the next round. The user must
// know it was not part of this round's work — otherwise a silent "已加入"
// would be a lie.
func (a *App) BubaoSteerPendingNote(projectPath string) (string, error) {
	path := normalizeProjectSessionPath(projectPath)
	if a == nil || path == "" {
		return "", errors.New("没有找到这个任务")
	}
	handler := a.imHandler
	if handler == nil {
		return "", nil
	}
	return handler.pendingSteerInjectionNote(desktopAIAssistantUserIDForProjectPath(path)), nil
}
