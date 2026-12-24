package guiapp

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Milestone 2: 插话分级（append / redirect / next_round / preempt）、
// 票据回执（queued → consumed at iteration N / unconsumed）与抢占控制。

const (
	BubaoSteerKindAppend    = "append"
	BubaoSteerKindRedirect  = "redirect"
	BubaoSteerKindNextRound = "next_round"
	BubaoSteerKindPreempt   = "preempt"

	BubaoSteerStatusQueued        = "queued"
	BubaoSteerStatusConsumed      = "consumed"
	BubaoSteerStatusUnconsumed    = "unconsumed"
	BubaoSteerStatusSentNextRound = "sent_next_round"
	BubaoSteerStatusSentMbot      = "sent_mbot"

	bubaoSteerTicketCapPerUser = 30
)

// BubaoSteerTicket 记录每一条插话的完整生命周期与消费回执。
type BubaoSteerTicket struct {
	ID          string `json:"id"`
	ProjectPath string `json:"project_path"`
	RunID       string `json:"run_id,omitempty"`
	Kind        string `json:"kind"`   // append | redirect | next_round | preempt
	Text        string `json:"text"`
	Status      string `json:"status"` // queued | consumed | unconsumed | sent_next_round | sent_mbot
	Iteration   int    `json:"iteration,omitempty"`
	QueuedAt    string `json:"queued_at"`
	ConsumedAt  string `json:"consumed_at,omitempty"`
	Note        string `json:"note,omitempty"`
}

// BubaoSteerResult 是分级插话与抢占动作的统一返回结果。
type BubaoSteerResult struct {
	SteerID     string `json:"steer_id"`
	ProjectPath string `json:"project_path"`
	TaskID      string `json:"task_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Accepted    bool   `json:"accepted"`
	Running     bool   `json:"running"`
	Preempted   bool   `json:"preempted,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Note        string `json:"note,omitempty"`
}

var bubaoSteerTicketSeq atomic.Int64
var bubaoSteerNow = time.Now

var bubaoSteerTickets = struct {
	mu      sync.Mutex
	byUser  map[string][]*BubaoSteerTicket
	nextCmd map[string][]string // normalized projectPath -> queued next-round commands
}{
	byUser:  map[string][]*BubaoSteerTicket{},
	nextCmd: map[string][]string{},
}

// bubaoMbotNotifyFn 是 MBot 插话投递接缝（便于离线单测）。
var bubaoMbotNotifyFn = func(a *App, botID, text string) error {
	if a == nil {
		return errDesktopBotUnavailable
	}
	_, err := a.SendDesktopBotTaskTo(botID, text, "", "", "", "")
	return err
}

func normalizeBubaoSteerKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case BubaoSteerKindRedirect, "纠偏", "改方向":
		return BubaoSteerKindRedirect
	case BubaoSteerKindNextRound, "next", "下一轮", "排队":
		return BubaoSteerKindNextRound
	case BubaoSteerKindPreempt, "抢占", "立即":
		return BubaoSteerKindPreempt
	default:
		return BubaoSteerKindAppend
	}
}

func bubaoFormatSteerPayload(kind, supplement string) string {
	switch kind {
	case BubaoSteerKindRedirect:
		return buildGuideLaunchInjection("[方向纠偏：请保留已完成上下文，按以下新要求调整当前策略]\n" + supplement)
	case BubaoSteerKindPreempt:
		return buildGuideLaunchInjection("[紧急抢占指令：已打断上一步，请立即按以下新指令继续]\n" + supplement)
	default:
		return buildGuideLaunchInjection(supplement)
	}
}

func bubaoRecordSteerTicket(userID string, ticket *BubaoSteerTicket) {
	if strings.TrimSpace(userID) == "" || ticket == nil {
		return
	}
	bubaoSteerTickets.mu.Lock()
	defer bubaoSteerTickets.mu.Unlock()
	list := append(bubaoSteerTickets.byUser[userID], ticket)
	if len(list) > bubaoSteerTicketCapPerUser {
		list = list[len(list)-bubaoSteerTicketCapPerUser:]
	}
	bubaoSteerTickets.byUser[userID] = list
}

// bubaoMarkSteerTicketsConsumed 在 appendPendingSteerInjections 真正取走
// pendingInjection 的同一时刻落账，保证票据与实际消费一致。
// 注意：next_round 票据不在本轮迭代边界消费，必须跳过。
func bubaoMarkSteerTicketsConsumed(userID string, iteration int) {
	if strings.TrimSpace(userID) == "" {
		return
	}
	nowStr := bubaoSteerNow().UTC().Format(time.RFC3339)
	bubaoSteerTickets.mu.Lock()
	defer bubaoSteerTickets.mu.Unlock()
	for _, t := range bubaoSteerTickets.byUser[userID] {
		if t == nil || t.Status != BubaoSteerStatusQueued || t.Kind == BubaoSteerKindNextRound {
			continue
		}
		t.Status = BubaoSteerStatusConsumed
		t.Iteration = iteration
		t.ConsumedAt = nowStr
		t.Note = fmt.Sprintf("已在第 %d 步消费", iteration)
	}
}

// bubaoSettleUnconsumedSteers 在本轮结束时把尚未被消费的运行中插话票据如实标为 unconsumed。
// next_round 票据留待 BubaoDrainNextRoundSteer 发出，不在这里结算。
func bubaoSettleUnconsumedSteers(projectPath string) []BubaoSteerTicket {
	path := normalizeProjectSessionPath(projectPath)
	if path == "" {
		return nil
	}
	userID := desktopAIAssistantUserIDForProjectPath(path)
	bubaoSteerTickets.mu.Lock()
	defer bubaoSteerTickets.mu.Unlock()
	var unsettled []BubaoSteerTicket
	for _, t := range bubaoSteerTickets.byUser[userID] {
		if t == nil || t.Status != BubaoSteerStatusQueued || t.Kind == BubaoSteerKindNextRound {
			continue
		}
		t.Status = BubaoSteerStatusUnconsumed
		t.Note = "本轮结束时该条指令尚未被消费"
		unsettled = append(unsettled, *t)
	}
	return unsettled
}

// BubaoSteerTickets 返回某件任务最近的插话票据（按时间正序）。
func (a *App) BubaoSteerTickets(projectPath string) []BubaoSteerTicket {
	rawPath := strings.TrimSpace(projectPath)
	if rawPath == "" {
		return nil
	}
	var userID string
	if _, _, isMbot := parseBubaoMbotPath(rawPath); isMbot {
		userID = "mbot-steer:" + strings.ToLower(rawPath)
	} else {
		path := normalizeProjectSessionPath(rawPath)
		userID = desktopAIAssistantUserIDForProjectPath(path)
		// 如果任务已经不再 running 且不在 paused，把残留 queued 标为 unconsumed。
		if a != nil {
			if view, ok := a.mcpViewFromRegistry(path); ok && view.Status != mcpStatusRunning && view.Status != "paused" {
				bubaoSettleUnconsumedSteers(path)
			}
		}
	}

	bubaoSteerTickets.mu.Lock()
	defer bubaoSteerTickets.mu.Unlock()
	list := bubaoSteerTickets.byUser[userID]
	if len(list) == 0 {
		return nil
	}
	out := make([]BubaoSteerTicket, 0, len(list))
	for _, t := range list {
		if t != nil {
			out = append(out, *t)
		}
	}
	return out
}

// BubaoDrainNextRoundSteer 在一轮结束后取出排队的「下一轮指令」并发起新轮次。
// Wails 绑定仅返回单值（空串表示无排队指令）。
func (a *App) BubaoDrainNextRoundSteer(projectPath string) string {
	cmd, _ := a.bubaoDrainNextRoundSteer(projectPath)
	return cmd
}

func (a *App) bubaoDrainNextRoundSteer(projectPath string) (string, bool) {
	path := normalizeProjectSessionPath(projectPath)
	if path == "" {
		return "", false
	}
	bubaoSteerTickets.mu.Lock()
	cmds := bubaoSteerTickets.nextCmd[path]
	if len(cmds) == 0 {
		bubaoSteerTickets.mu.Unlock()
		return "", false
	}
	delete(bubaoSteerTickets.nextCmd, path)
	userID := desktopAIAssistantUserIDForProjectPath(path)
	nowStr := bubaoSteerNow().UTC().Format(time.RFC3339)
	for _, t := range bubaoSteerTickets.byUser[userID] {
		if t != nil && t.Kind == BubaoSteerKindNextRound && t.Status == BubaoSteerStatusQueued {
			t.Status = BubaoSteerStatusSentNextRound
			t.ConsumedAt = nowStr
			t.Note = "已作为下一轮指令发出"
		}
	}
	bubaoSteerTickets.mu.Unlock()
	combined := strings.Join(cmds, "\n")
	if a != nil && bubaoSendCommandFn != nil {
		_, _ = bubaoSendCommandFn(a, path, combined)
	}
	return combined, true
}

// BubaoSteerTaskWithMode 支持分级插话（append / redirect / next_round / preempt）
// 并返回可追踪的票据 ID 与状态回执。
func (a *App) BubaoSteerTaskWithMode(projectPath, text, kind string) (BubaoSteerResult, error) {
	rawPath := strings.TrimSpace(projectPath)
	if a == nil || rawPath == "" {
		return BubaoSteerResult{}, errors.New("没有找到这个任务")
	}
	supplement := strings.TrimSpace(text)
	if supplement == "" {
		return BubaoSteerResult{}, errors.New("补充的内容是空的")
	}
	normKind := normalizeBubaoSteerKind(kind)
	steerID := fmt.Sprintf("steer-%d", bubaoSteerTicketSeq.Add(1))
	nowStr := bubaoSteerNow().UTC().Format(time.RFC3339)

	// MBot 任务：走 Bot 邮箱通知，如实告知下一轮生效。
	if botID, runID, isMbot := parseBubaoMbotPath(rawPath); isMbot {
		if err := bubaoMbotNotifyFn(a, botID, supplement); err != nil {
			return BubaoSteerResult{}, err
		}
		ticket := &BubaoSteerTicket{
			ID:          steerID,
			ProjectPath: rawPath,
			RunID:       runID,
			Kind:        normKind,
			Text:        supplement,
			Status:      BubaoSteerStatusSentMbot,
			QueuedAt:    nowStr,
			ConsumedAt:  nowStr,
			Note:        "已投递到 MBot 邮箱，将在下一轮生效",
		}
		bubaoRecordSteerTicket("mbot-steer:"+strings.ToLower(rawPath), ticket)
		return BubaoSteerResult{
			SteerID:     steerID,
			ProjectPath: rawPath,
			RunID:       runID,
			Kind:        normKind,
			Status:      BubaoSteerStatusSentMbot,
			Accepted:    true,
			Running:     true,
			Note:        ticket.Note,
		}, nil
	}

	path := normalizeProjectSessionPath(rawPath)
	view, known := a.mcpViewFromRegistry(path)
	if !known {
		return BubaoSteerResult{}, errors.New("没有找到这个任务")
	}

	userID := desktopAIAssistantUserIDForProjectPath(path)

	// next_round 模式：不打断当前轮，排入下一轮队列（若当前没在跑则直接作为普通命令发送）。
	if normKind == BubaoSteerKindNextRound {
		if view.Status != mcpStatusRunning {
			if bubaoSendCommandFn != nil {
				if _, err := bubaoSendCommandFn(a, path, supplement); err != nil {
					return BubaoSteerResult{}, err
				}
			}
			ticket := &BubaoSteerTicket{
				ID:          steerID,
				ProjectPath: path,
				RunID:       view.RunID,
				Kind:        normKind,
				Text:        supplement,
				Status:      BubaoSteerStatusSentNextRound,
				QueuedAt:    nowStr,
				ConsumedAt:  nowStr,
				Note:        "任务当前空闲，已直接发起新一轮",
			}
			bubaoRecordSteerTicket(userID, ticket)
			return BubaoSteerResult{
				SteerID:     steerID,
				ProjectPath: path,
				TaskID:      view.TaskID,
				RunID:       view.RunID,
				Kind:        normKind,
				Status:      ticket.Status,
				Accepted:    true,
				Running:     false,
				Note:        ticket.Note,
			}, nil
		}
		bubaoSteerTickets.mu.Lock()
		bubaoSteerTickets.nextCmd[path] = append(bubaoSteerTickets.nextCmd[path], supplement)
		bubaoSteerTickets.mu.Unlock()
		ticket := &BubaoSteerTicket{
			ID:          steerID,
			ProjectPath: path,
			RunID:       view.RunID,
			Kind:        normKind,
			Text:        supplement,
			Status:      BubaoSteerStatusQueued,
			QueuedAt:    nowStr,
			Note:        "已排队，将在本轮结束后自动作为下一轮输入",
		}
		bubaoRecordSteerTicket(userID, ticket)
		return BubaoSteerResult{
			SteerID:     steerID,
			ProjectPath: path,
			TaskID:      view.TaskID,
			RunID:       view.RunID,
			Kind:        normKind,
			Status:      BubaoSteerStatusQueued,
			Accepted:    true,
			Running:     true,
			Note:        ticket.Note,
		}, nil
	}

	// 运行中/暂停中：需要活着的 imHandler。
	localPause := bubaoLocalPauseStateForPath(path)
	if view.Status != mcpStatusRunning && !localPause.Paused {
		return BubaoSteerResult{}, errBubaoSteerNotRunning
	}
	handler := a.imHandler
	if handler == nil {
		return BubaoSteerResult{}, errors.New("助手还没准备好，稍后再试一次")
	}

	running := handler.hasActiveLoopForUser(userID)
	payload := bubaoFormatSteerPayload(normKind, supplement)
	preempted := false

	if normKind == BubaoSteerKindPreempt {
		// 优先走防竞态的 tryInjectActiveReplan 打断当前耗时操作并入队纠偏；
		// 若当前不在可打断步骤内，退化为普通入队并如实说明。
		if handler.tryInjectActiveReplan(userID, func() {
			handler.accumulateInjection(userID, payload)
		}) {
			preempted = true
		} else {
			handler.accumulateInjection(userID, payload)
		}
	} else {
		handler.accumulateInjection(userID, payload)
	}

	queued := false
	if raw, ok := handler.pendingInjection.Load(userID); ok {
		if stored, _ := raw.(string); strings.Contains(stored, supplement) {
			queued = true
		}
	}

	note := "已排队，将在下一步迭代边界消费"
	if normKind == BubaoSteerKindRedirect {
		note = "方向纠偏已排队，将在下一步迭代边界生效"
	} else if normKind == BubaoSteerKindPreempt {
		if preempted {
			note = "已触发抢占并打断当前步骤（已发出的外部请求不保证撤销）"
		} else {
			note = "抢占指令已排队，将在当前步骤边界立即生效"
		}
	}

	res := BubaoSteerResult{
		SteerID:     steerID,
		ProjectPath: path,
		TaskID:      view.TaskID,
		RunID:       view.RunID,
		Kind:        normKind,
		Status:      BubaoSteerStatusQueued,
		Accepted:    queued,
		Running:     running,
		Preempted:   preempted,
		Note:        note,
	}
	if !queued {
		res.Status = BubaoSteerStatusUnconsumed
		res.Reason = "这一轮已经收不到新的调整了，稍后再试一次"
		res.Note = res.Reason
	}

	ticket := &BubaoSteerTicket{
		ID:          steerID,
		ProjectPath: path,
		RunID:       view.RunID,
		Kind:        normKind,
		Text:        supplement,
		Status:      res.Status,
		QueuedAt:    nowStr,
		Note:        res.Note,
	}
	bubaoRecordSteerTicket(userID, ticket)
	return res, nil
}

// bubaoResetSteerTicketsForTest 仅供测试清理全局票据状态。
func bubaoResetSteerTicketsForTest() {
	bubaoSteerTickets.mu.Lock()
	bubaoSteerTickets.byUser = map[string][]*BubaoSteerTicket{}
	bubaoSteerTickets.nextCmd = map[string][]string{}
	bubaoSteerTickets.mu.Unlock()
}
