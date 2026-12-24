package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Milestone 6: 汇合验收卡与局部打回 + 单任务/工作线预算护栏 + 协同模板 (Playbook)。

// BubaoAcceptanceTaskItem 是汇合验收卡中的单个子任务摘要。
type BubaoAcceptanceTaskItem struct {
	ProjectPath string                  `json:"project_path"`
	Name        string                  `json:"name"`
	Status      string                  `json:"status"`
	Error       string                  `json:"error,omitempty"`
	Artifacts   []BubaoLineArtifactView `json:"artifacts,omitempty"`
}

// BubaoAcceptanceSummary 是一条工作线的联合交付与验收摘要。
type BubaoAcceptanceSummary struct {
	LineID      string                    `json:"line_id"`
	LineName    string                    `json:"line_name"`
	AllSettled  bool                      `json:"all_settled"`
	Total       int                       `json:"total"`
	Completed   int                       `json:"completed"`
	Failed      int                       `json:"failed"`
	Running     int                       `json:"running"`
	Tasks       []BubaoAcceptanceTaskItem `json:"tasks"`
	Artifacts   []BubaoLineArtifactView   `json:"artifacts"`
}

// BubaoTaskBudget 是单任务或工作线级的预算/超时护栏配置。
type BubaoTaskBudget struct {
	TargetKey     string `json:"target_key"` // projectPath 或 line:<lineID>
	MaxRounds     int    `json:"max_rounds,omitempty"`
	MaxDurationS  int    `json:"max_duration_sec,omitempty"`
	MaxCostCents  int    `json:"max_cost_cents,omitempty"`
	PauseOnExceed bool   `json:"pause_on_exceed"`
}

// BubaoBudgetCheckResult 是预算护栏检查结果。
type BubaoBudgetCheckResult struct {
	TargetKey string `json:"target_key"`
	Exceeded  bool   `json:"exceeded"`
	Paused    bool   `json:"paused,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// BubaoPlaybookStep 是协同模板中的一步（带可选前置依赖名）。
type BubaoPlaybookStep struct {
	Name      string   `json:"name"`
	Prompt    string   `json:"prompt"`
	Mode      string   `json:"mode,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
}

// BubaoPlaybook 是一组可复用的协同任务剧本。
type BubaoPlaybook struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	Steps       []BubaoPlaybookStep `json:"steps"`
	CreatedAt   string              `json:"created_at,omitempty"`
	UpdatedAt   string              `json:"updated_at,omitempty"`
}

var bubaoBudgetStore = struct {
	mu    sync.RWMutex
	items map[string]BubaoTaskBudget
}{
	items: map[string]BubaoTaskBudget{},
}

var bubaoPlaybookMu sync.Mutex

// BubaoLineAcceptanceSummary 聚合工作线下所有任务状态与产物，生成联合交付验收卡。
func (a *App) BubaoLineAcceptanceSummary(lineID string) (BubaoAcceptanceSummary, error) {
	lineID = strings.TrimSpace(lineID)
	if a == nil || lineID == "" {
		return BubaoAcceptanceSummary{}, errors.New("缺少工作线 ID")
	}
	var view BubaoLineView
	found := false
	for _, item := range a.BubaoLines() {
		if item.ID == lineID {
			view = item
			found = true
			break
		}
	}
	if !found {
		return BubaoAcceptanceSummary{}, errors.New("没有找到这条工作线")
	}
	artifacts, _ := a.BubaoLineArtifacts(lineID)
	if artifacts == nil {
		artifacts = []BubaoLineArtifactView{}
	}
	artByTask := map[string][]BubaoLineArtifactView{}
	for _, art := range artifacts {
		k := strings.ToLower(bubaoNormalizeDepKey(art.TaskPath))
		artByTask[k] = append(artByTask[k], art)
	}

	summary := BubaoAcceptanceSummary{
		LineID:    view.ID,
		LineName:  view.Name,
		Total:     len(view.TaskPaths),
		Tasks:     make([]BubaoAcceptanceTaskItem, 0, len(view.TaskPaths)),
		Artifacts: artifacts,
	}
	for _, tp := range view.TaskPaths {
		norm := normalizeProjectSessionPath(tp)
		item := BubaoAcceptanceTaskItem{
			ProjectPath: tp,
			Name:        filepath.Base(tp),
			Status:      "unknown",
			Artifacts:   artByTask[strings.ToLower(bubaoNormalizeDepKey(tp))],
		}
		if rec, ok := a.mcpViewFromRegistry(norm); ok {
			if strings.TrimSpace(rec.Name) != "" {
				item.Name = rec.Name
			}
			item.Status = rec.Status
			item.Error = rec.Error
		}
		switch strings.ToLower(strings.TrimSpace(item.Status)) {
		case mcpStatusCompleted, "done":
			summary.Completed++
		case mcpStatusFailed, mcpStatusCancelled:
			summary.Failed++
		case mcpStatusRunning, mcpStatusQueued, "paused":
			summary.Running++
		}
		summary.Tasks = append(summary.Tasks, item)
	}
	summary.AllSettled = summary.Total > 0 && summary.Running == 0
	return summary, nil
}

// BubaoRejectSubtask 在联合验收中对单个不满意的子任务局部打回重做，不牵连其他已完成任务。
func (a *App) BubaoRejectSubtask(lineID, taskPath, reason string) (map[string]any, error) {
	if a == nil || strings.TrimSpace(taskPath) == "" || strings.TrimSpace(reason) == "" {
		return nil, errors.New("请指定要打回的子任务与修改意见")
	}
	cmd := "[联合验收局部打回修改]\n" + strings.TrimSpace(reason)
	var out map[string]any
	if bubaoSendCommandFn != nil {
		view, err := bubaoSendCommandFn(a, taskPath, cmd)
		if err != nil {
			return nil, err
		}
		out = bubaoTaskMap(view)
	} else {
		out = map[string]any{"project_path": taskPath, "status": mcpStatusRunning}
	}
	if strings.TrimSpace(lineID) != "" {
		_, _ = a.BubaoLineAppendFeed(BubaoLineFeedItem{
			LineID:   lineID,
			TaskPath: taskPath,
			Speaker:  "human",
			Kind:     "steer",
			Text:     "局部打回重做：" + strings.TrimSpace(reason),
		})
	}
	return out, nil
}

// BubaoSetTaskBudget 设置单任务或工作线的预算/超时护栏。
func (a *App) BubaoSetTaskBudget(budget BubaoTaskBudget) error {
	raw := strings.TrimSpace(budget.TargetKey)
	if raw == "" {
		return errors.New("缺少预算目标标识")
	}
	key := strings.ToLower(raw)
	if !strings.HasPrefix(key, "line:") {
		if norm := normalizeProjectSessionPath(raw); norm != "" {
			key = strings.ToLower(norm)
		}
	}
	budget.TargetKey = key
	bubaoBudgetStore.mu.Lock()
	bubaoBudgetStore.items[key] = budget
	bubaoBudgetStore.mu.Unlock()
	return nil
}

// BubaoCheckTaskBudget 检查任务是否超出预算护栏；若配置了 PauseOnExceed 则自动请求暂停。
func (a *App) BubaoCheckTaskBudget(projectPath string, currentRounds, elapsedSec, costCents int) BubaoBudgetCheckResult {
	key := strings.ToLower(strings.TrimSpace(normalizeProjectSessionPath(projectPath)))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(projectPath))
	}
	bubaoBudgetStore.mu.RLock()
	b, ok := bubaoBudgetStore.items[key]
	bubaoBudgetStore.mu.RUnlock()
	if !ok {
		return BubaoBudgetCheckResult{TargetKey: key}
	}

	var reasons []string
	if b.MaxRounds > 0 && currentRounds >= b.MaxRounds {
		reasons = append(reasons, fmt.Sprintf("已达到轮次上限（%d/%d）", currentRounds, b.MaxRounds))
	}
	if b.MaxDurationS > 0 && elapsedSec >= b.MaxDurationS {
		reasons = append(reasons, fmt.Sprintf("已达到运行时长上限（%ds/%ds）", elapsedSec, b.MaxDurationS))
	}
	if b.MaxCostCents > 0 && costCents >= b.MaxCostCents {
		reasons = append(reasons, fmt.Sprintf("已达到费用预算上限（%d/%d 分）", costCents, b.MaxCostCents))
	}
	if len(reasons) == 0 {
		return BubaoBudgetCheckResult{TargetKey: key}
	}
	reason := strings.Join(reasons, "；") + "，请决策继续追加还是收口"
	paused := false
	if b.PauseOnExceed && a != nil {
		if _, err := a.BubaoPauseTask(projectPath, reason, 0); err == nil {
			paused = true
		}
	}
	return BubaoBudgetCheckResult{
		TargetKey: key,
		Exceeded:  true,
		Paused:    paused,
		Reason:    reason,
	}
}

func (a *App) bubaoPlaybookFilePath() (string, error) {
	if a == nil {
		return "", errors.New("助手还没准备好")
	}
	dir := strings.TrimSpace(a.testHomeDir)
	if dir == "" {
		dir = a.GetDataDir()
	}
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("无法定位数据目录")
	}
	return filepath.Join(dir, "bubao_playbooks.json"), nil
}

func (a *App) loadBubaoPlaybooksLocked() ([]BubaoPlaybook, error) {
	p, err := a.bubaoPlaybookFilePath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return []BubaoPlaybook{}, nil
		}
		return nil, err
	}
	var list []BubaoPlaybook
	if err := json.Unmarshal(data, &list); err != nil {
		return []BubaoPlaybook{}, nil
	}
	return list, nil
}

func (a *App) saveBubaoPlaybooksLocked(list []BubaoPlaybook) error {
	p, err := a.bubaoPlaybookFilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, raw, 0o600)
}

// BubaoListPlaybooks 返回已保存的协同任务模板列表。
func (a *App) BubaoListPlaybooks() ([]BubaoPlaybook, error) {
	bubaoPlaybookMu.Lock()
	defer bubaoPlaybookMu.Unlock()
	return a.loadBubaoPlaybooksLocked()
}

// BubaoSavePlaybook 新建或更新一个协同任务模板（Playbook）。
func (a *App) BubaoSavePlaybook(pb BubaoPlaybook) (BubaoPlaybook, error) {
	pb.Name = strings.TrimSpace(pb.Name)
	if pb.Name == "" || len(pb.Steps) == 0 {
		return BubaoPlaybook{}, errors.New("模板名称和步骤不能为空")
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	if strings.TrimSpace(pb.ID) == "" {
		pb.ID = fmt.Sprintf("pb-%d", time.Now().UnixNano())
		pb.CreatedAt = nowStr
	}
	pb.UpdatedAt = nowStr

	bubaoPlaybookMu.Lock()
	defer bubaoPlaybookMu.Unlock()
	list, err := a.loadBubaoPlaybooksLocked()
	if err != nil {
		return BubaoPlaybook{}, err
	}
	replaced := false
	for i := range list {
		if list[i].ID == pb.ID {
			if pb.CreatedAt == "" {
				pb.CreatedAt = list[i].CreatedAt
			}
			list[i] = pb
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, pb)
	}
	if err := a.saveBubaoPlaybooksLocked(list); err != nil {
		return BubaoPlaybook{}, err
	}
	return pb, nil
}

// BubaoDeletePlaybook 删除一个协同任务模板。
func (a *App) BubaoDeletePlaybook(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("缺少模板 ID")
	}
	bubaoPlaybookMu.Lock()
	defer bubaoPlaybookMu.Unlock()
	list, err := a.loadBubaoPlaybooksLocked()
	if err != nil {
		return err
	}
	out := make([]BubaoPlaybook, 0, len(list))
	for _, item := range list {
		if item.ID != id {
			out = append(out, item)
		}
	}
	return a.saveBubaoPlaybooksLocked(out)
}
