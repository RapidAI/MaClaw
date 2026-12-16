package guiapp

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 布宝待处理聚合（P0-1）。
//
// 输入区上方的状态条只认宿主给的事实：watcher 已经看清的任务视图 + 运维
// 执行循环里等确认的提案。前端不从聊天气泡或内存板面行反推状态。
//
// 任务是否「要人等」直接复用 watcher 的判断（bubaoPlanApproveOffer /
// bubaoPlanKindStaysWithPerson），不另写一份分类。

const (
	// bubaoPendingUnwatchedLimit 是冷启动时最多探多少条清单任务。
	bubaoPendingUnwatchedLimit = 12
	// bubaoPendingProbeTimeout 是单条 mcpGetTask 的探测上限。
	bubaoPendingProbeTimeout = 800 * time.Millisecond
)

// BubaoPendingItem 是状态条里的一项：任务类（kind=task）或运维类（kind=ops）。
type BubaoPendingItem struct {
	Kind string `json:"kind"`
	// 任务类字段。
	Path             string `json:"path,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	Name             string `json:"name,omitempty"`
	ConfirmationKind string `json:"confirmation_kind,omitempty"`
	ConfirmationID   string `json:"confirmation_id,omitempty"`
	Version          int    `json:"version,omitempty"`
	ReasonText       string `json:"reason_text,omitempty"`
	CanSteer         bool   `json:"can_steer,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
	// 运维类字段。
	Token     string         `json:"token,omitempty"`
	Title     string         `json:"title,omitempty"`
	Actions   []BubaoOpsStep `json:"actions,omitempty"`
	Reply     string         `json:"reply,omitempty"`
	ExpiresAt string         `json:"expires_at,omitempty"`
	CreatedAt string         `json:"created_at,omitempty"`
}

// BubaoPendingActions 汇总当前等用户处理的事项（只读绑定）。
//
// 不替用户点确认、不修改任何任务状态；运维提案只列未过期的脱敏副本。
func (a *App) BubaoPendingActions() []BubaoPendingItem {
	items := make([]BubaoPendingItem, 0, 4)
	items = append(items, bubaoPendingTaskItems(a)...)
	items = append(items, bubaoPendingOpsItems()...)
	return items
}

func bubaoPendingTaskItems(a *App) []BubaoPendingItem {
	views := bubaoPendingTaskViews(a)
	items := make([]BubaoPendingItem, 0, len(views))
	for _, view := range views {
		item, ok := bubaoPendingItemFromView(view)
		if !ok {
			continue
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].Path < items[j].Path
		}
		return items[i].Name < items[j].Name
	})
	return items
}

// bubaoPendingTaskViews 取任务视图：watcher 里的 lastView 快照为主；
// 冷启动 watcher 为空时，从任务清单里探有限几条，保证重启后等确认的任务
// 还能重新出现。
func bubaoPendingTaskViews(a *App) []mcpTaskView {
	seen := make(map[string]bool)
	out := make([]mcpTaskView, 0, 8)
	bubaoWatch.Lock()
	for path, entry := range bubaoWatch.state.tasks {
		if entry == nil {
			continue
		}
		key := normalizeProjectSessionPath(path)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(path))
		}
		if key != "" {
			seen[key] = true
		}
		view := entry.lastView
		if strings.TrimSpace(view.ProjectPath) == "" {
			view.ProjectPath = path
		}
		out = append(out, view)
	}
	bubaoWatch.Unlock()

	if len(out) > 0 || a == nil {
		return out
	}
	for _, record := range a.ListTasks(bubaoPendingUnwatchedLimit) {
		path := strings.TrimSpace(record.ProjectPath)
		if path == "" {
			continue
		}
		key := normalizeProjectSessionPath(path)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		ctx, cancel := context.WithTimeout(context.Background(), bubaoPendingProbeTimeout)
		view, err := a.mcpGetTask(ctx, path, "")
		cancel()
		if err != nil {
			continue
		}
		if strings.TrimSpace(view.ProjectPath) == "" {
			view.ProjectPath = path
		}
		if strings.TrimSpace(view.Name) == "" {
			view.Name = strings.TrimSpace(record.Name)
		}
		out = append(out, view)
	}
	return out
}

// bubaoPendingViewKind 返回任务为什么停在人这边：confirm / review / 空。
func bubaoPendingViewKind(view mcpTaskView) string {
	status := strings.ToLower(strings.TrimSpace(view.Status))
	switch status {
	case mcpStatusWaitingReview:
		return "review"
	case mcpStatusNeedsConfirmation:
		// 布宝自己能批的计划卡不打扰用户。
		if _, _, ok := bubaoPlanApproveOffer(view); ok {
			return ""
		}
		return "confirm"
	case mcpStatusRunning:
		// 运行中的范围/高危确认同样要人先点头。
		switch strings.TrimSpace(view.ConfirmationKind) {
		case "scope", "critical":
			return "confirm"
		}
	}
	return ""
}

func bubaoPendingItemFromView(view mcpTaskView) (BubaoPendingItem, bool) {
	kind := bubaoPendingViewKind(view)
	if kind == "" {
		return BubaoPendingItem{}, false
	}
	path := strings.TrimSpace(view.ProjectPath)
	name := strings.TrimSpace(view.Name)
	if name == "" && path != "" {
		name = filepath.Base(path)
	}
	item := BubaoPendingItem{
		Kind:             "task",
		Path:             path,
		RunID:            firstNonEmpty(strings.TrimSpace(view.RunID), strings.TrimSpace(view.CurrentRunID)),
		Name:             name,
		ConfirmationKind: strings.TrimSpace(view.ConfirmationKind),
		ConfirmationID:   strings.TrimSpace(view.ConfirmationID),
		Version:          view.StatusVersion,
		ReasonText:       bubaoPendingTaskReason(view, kind),
		CanSteer:         strings.ToLower(strings.TrimSpace(view.Status)) == mcpStatusRunning,
		UpdatedAt:        strings.TrimSpace(firstNonEmpty(view.StartedAt, view.FinishedAt)),
	}
	if kind == "review" {
		item.ConfirmationKind = ""
		item.ConfirmationID = ""
	}
	return item, true
}

func bubaoPendingTaskReason(view mcpTaskView, kind string) string {
	if kind == "review" {
		if text := bubaoPendingFirstLine(view.Text); text != "" {
			return clipBubaoRunes(text, 120)
		}
		return "子任务结果待你审阅"
	}
	if text := bubaoPendingFirstLine(view.Text); text != "" {
		return clipBubaoRunes(text, 120)
	}
	if cmds := bubaoPendingFirstLine(strings.Join(view.Commands, "；")); cmds != "" {
		return clipBubaoRunes(cmds, 120)
	}
	return "停在确认，等你点头"
}

func bubaoPendingFirstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
		if line != "" {
			return line
		}
	}
	return ""
}

func bubaoPendingOpsItems() []BubaoPendingItem {
	pending := bubaoOpsListPending()
	items := make([]BubaoPendingItem, 0, len(pending))
	for _, p := range pending {
		title := bubaoPendingOpsTitle(p.actions, p.reply)
		items = append(items, BubaoPendingItem{
			Kind:      "ops",
			Token:     p.token,
			Title:     title,
			Actions:   p.actions,
			Reply:     clipBubaoRunes(strings.TrimSpace(p.reply), 160),
			CreatedAt: p.createdAt.Format(time.RFC3339),
			ExpiresAt: p.expiresAt.Format(time.RFC3339),
		})
	}
	return items
}

func bubaoPendingOpsTitle(actions []BubaoOpsStep, reply string) string {
	labels := make([]string, 0, len(actions))
	for _, step := range actions {
		label := firstNonEmpty(
			strings.TrimSpace(step.Description),
			strings.TrimSpace(step.Name),
			strings.TrimSpace(step.Action),
		)
		if target := strings.TrimSpace(step.ID); target != "" && !strings.Contains(label, target) {
			label = strings.TrimSpace(label + " " + target)
		}
		if label != "" {
			labels = append(labels, label)
		}
	}
	if len(labels) > 0 {
		return clipBubaoRunes(strings.Join(labels, "、"), 80)
	}
	if text := bubaoPendingFirstLine(reply); text != "" {
		return clipBubaoRunes(text, 80)
	}
	return "等你确认这一步"
}
