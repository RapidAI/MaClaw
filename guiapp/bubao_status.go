package guiapp

import (
	"context"
	"errors"
	"strings"
	"time"
)

// 布宝回答状态问句时查的那一次任务状态。
//
// 板面（前端进程内）和任务列表（持久）只告诉布宝「这件事在不在」；真正
// 回答「做到哪一步了」的是 MCP 任务视图：跑着的任务带着它最后一段输出，
// 跑完的任务带着它的结果。云端任务也一样 —— 云端 agent 的 transcript 就
// 是任务自己的话（mcpRefreshCloudAgentTask）。
//
// 用户问「游戏开发得怎么样了」，布宝要拿这个事实去回答，而不是拿一句
// 模板话把问句顶回去。

// bubaoStatusTimeout bounds one status read. A status question must not
// hold the workbench hostage: the host sentence is already on screen.
const bubaoStatusTimeout = 6 * time.Second

// bubaoGetTaskFn is the seam for reading one task's state. Tests replace it
// so the status answer can be checked without an MCP host.
var bubaoGetTaskFn = func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
	return a.mcpGetTask(ctx, projectPath, "")
}

// BubaoTaskStatusView is the fact sheet 布宝 answers a status question with.
type BubaoTaskStatusView struct {
	// ProjectPath is the task directory (a cloud agent key for a cloud task).
	ProjectPath string `json:"project_path"`
	Name        string `json:"name,omitempty"`
	// Status is 布宝's own word: running / completed / failed / cancelled /
	// waiting / idle. The frontend speaks it, so the vocabulary lives here.
	Status     string `json:"status"`
	Text       string `json:"text,omitempty"`
	Error      string `json:"error,omitempty"`
	EndReason  string `json:"end_reason,omitempty"`
	EndDetail  string `json:"end_detail,omitempty"`
	Round      int    `json:"round,omitempty"`
	Location   string `json:"location,omitempty"`
	Mode       string `json:"mode,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
	// Permission 是任务派发时的授权档位快照（P0-3 3B）；缺省留空回落全局。
	Permission *BubaoTaskPermissionSnapshot `json:"permission,omitempty"`
	// QueuePosition / QueueLimit 是排队中任务的 1-based 位置与当前并发上限。
	QueuePosition int `json:"queue_position,omitempty"`
	QueueLimit    int `json:"queue_limit,omitempty"`
}

// BubaoTaskStatus reads one task's authoritative state.
//
// A failure is not fatal: the caller keeps the sentence it already has on
// screen. The answer is only better when the read succeeds.
func (a *App) BubaoTaskStatus(projectPath string) (BubaoTaskStatusView, error) {
	path := strings.TrimSpace(projectPath)
	if a == nil || path == "" {
		return BubaoTaskStatusView{}, errors.New("没有找到这个任务")
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoStatusTimeout)
	defer cancel()
	view, err := bubaoGetTaskFn(a, ctx, path)
	if err != nil {
		return BubaoTaskStatusView{ProjectPath: path}, err
	}
	return bubaoTaskStatusView(view), nil
}

// bubaoTaskStatusView turns the MCP view into 布宝's own vocabulary.
func bubaoTaskStatusView(view mcpTaskView) BubaoTaskStatusView {
	return BubaoTaskStatusView{
		ProjectPath:   strings.TrimSpace(view.ProjectPath),
		Name:          strings.TrimSpace(view.Name),
		Status:        bubaoTaskStateWord(view.Status),
		Text:          clipBubaoRunes(strings.TrimSpace(view.Text), 1200),
		Error:         clipBubaoRunes(strings.TrimSpace(view.Error), 600),
		EndReason:     strings.TrimSpace(view.EndReason),
		EndDetail:     clipBubaoRunes(strings.TrimSpace(view.EndDetail), 600),
		Round:         view.Round,
		Location:      strings.TrimSpace(view.Location),
		Mode:          strings.TrimSpace(view.Mode),
		StartedAt:     strings.TrimSpace(view.StartedAt),
		FinishedAt:    strings.TrimSpace(view.FinishedAt),
		Permission:    view.Permission.Clone(),
		QueuePosition: view.QueuePosition,
		QueueLimit:    view.QueueLimit,
	}
}

// bubaoTaskStateWord is the word 布宝 says out loud. The MCP vocabulary is
// the backend's; the frontend localizes the words it speaks.
func bubaoTaskStateWord(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case mcpStatusRunning:
		return "running"
	case mcpStatusQueued:
		return "queued"
	case mcpStatusCompleted:
		return "completed"
	case mcpStatusFailed:
		return "failed"
	case mcpStatusCancelled:
		return "cancelled"
	case mcpStatusNeedsConfirmation:
		return "waiting"
	case mcpStatusWaitingReview:
		// 子任务结果待审阅：没有确认卡，布宝词表归到 waiting；原词留在 statusRaw。
		return "waiting"
	case mcpStatusBlockedUnknown:
		// 状态不明，不是阻塞/卡住；布宝词表新增 unknown。
		return "unknown"
	case mcpStatusIdle:
		return "idle"
	default:
		return strings.ToLower(strings.TrimSpace(status))
	}
}
