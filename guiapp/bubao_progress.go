package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// 布宝的任务进度查询（P0-4）。
//
// 进度、步骤、检查、当前在做什么都来自宿主事实（mcpTaskView 与异常台账），
// 模型只负责措辞。这里是一份映射、两种入口：BubaoTaskProgress 绑定与数据
// 目录的 task.progress 读动作共用同一份视图。

const (
	bubaoProgressDetailSummary = "summary"
	bubaoProgressDetailDetail  = "detail"
	// bubaoProgressTextSummary 是 summary 模式下最后一段输出的上限。
	bubaoProgressTextSummary = 400
	bubaoProgressTextDetail  = 1200
	// bubaoProgressStaleWindow 是「多久没有新活动」的阈值。
	bubaoProgressStaleWindow = 10 * time.Minute
	// bubaoProgressBatchLimit 是一次批量进度查询的上限（超出折叠）。
	bubaoProgressBatchLimit = 8
)

// bubaoProgressNow 是测试接缝：进度里的时长都按它算。
var bubaoProgressNow = time.Now

// bubaoProgressCacheTTL 是短缓存（防连点）。测试可置 0 关掉。
var bubaoProgressCacheTTL = 2 * time.Second

// bubaoProgressListTasksFn 是任务清单读取的测试接缝：进度查询只借它拿
// 最近活动时间与同名候选，测试不该为此初始化整个记忆库。
var bubaoProgressListTasksFn = func(a *App, limit int) []ProjectSearchResult {
	return a.ListTasks(limit)
}

type bubaoProgressCacheEntry struct {
	at   time.Time
	view BubaoTaskProgressView
}

var bubaoProgressCache struct {
	sync.Mutex
	items map[string]bubaoProgressCacheEntry
}

// bubaoProgressSnapshot 是一次批量查询共享的任务清单与未结异常快照，
// 避免每个目标各读一遍清单和台账。
type bubaoProgressSnapshot struct {
	tasks     []ProjectSearchResult
	incidents []BubaoIncident
}

// bubaoProgressClearCache 清掉短缓存（测试用）。
func bubaoProgressClearCache() {
	bubaoProgressCache.Lock()
	bubaoProgressCache.items = nil
	bubaoProgressCache.Unlock()
}

// BubaoTaskProgressRequest 是进度查询的入参。
type BubaoTaskProgressRequest struct {
	ProjectPath string `json:"project_path,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
	Name        string `json:"name,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// BubaoTaskProgressWaiting 是停在确认门上的事实。
type BubaoTaskProgressWaiting struct {
	ConfirmationKind string `json:"confirmation_kind,omitempty"`
	ConfirmationID   string `json:"confirmation_id,omitempty"`
	CommandsSummary  string `json:"commands_summary,omitempty"`
}

// BubaoTaskProgressStepCounts 是步骤计数。
type BubaoTaskProgressStepCounts struct {
	Total   int `json:"total"`
	Done    int `json:"done"`
	Running int `json:"running"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
	Blocked int `json:"blocked"`
}

// BubaoTaskProgressCheckCounts 是检查计数（含 stale 标记）。
type BubaoTaskProgressCheckCounts struct {
	Total  int `json:"total"`
	OK     int `json:"ok"`
	Failed int `json:"failed"`
	Stale  int `json:"stale"`
}

// BubaoTaskProgressChild 是子任务的一行摘要。
type BubaoTaskProgressChild struct {
	Name          string `json:"name,omitempty"`
	Status        string `json:"status,omitempty"`
	Progress      string `json:"progress,omitempty"`
	ReviewPending bool   `json:"review_pending,omitempty"`
}

// BubaoTaskProgressCurrent 是宿主推导出的「现在在做什么」。
type BubaoTaskProgressCurrent struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// BubaoTaskProgressIncident 是挂在这件任务上的未结异常。
type BubaoTaskProgressIncident struct {
	Kind     string `json:"kind,omitempty"`
	Title    string `json:"title,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	LastAt   string `json:"last_at,omitempty"`
}

// BubaoTaskProgressCandidate 是同名多件时的候选。
type BubaoTaskProgressCandidate struct {
	ProjectPath string `json:"project_path,omitempty"`
	Name        string `json:"name,omitempty"`
	Status      string `json:"status,omitempty"`
}

// BubaoTaskProgressView 是任务进度快照（只读）。
type BubaoTaskProgressView struct {
	// 身份
	ProjectPath       string `json:"project_path"`
	TaskID            string `json:"task_id,omitempty"`
	RunID             string `json:"run_id,omitempty"`
	Name              string `json:"name,omitempty"`
	Mode              string `json:"mode,omitempty"`
	Location          string `json:"location,omitempty"`
	ProviderEffective string `json:"provider_effective,omitempty"`
	ModelEffective    string `json:"model_effective,omitempty"`
	// Permission 是任务派发时的授权档位快照（P0-3 3B）；缺省留空回落全局。
	Permission *BubaoTaskPermissionSnapshot `json:"permission,omitempty"`

	// 状态
	Status    string                    `json:"status"`
	StatusRaw string                    `json:"status_raw,omitempty"`
	Outcome   string                    `json:"outcome,omitempty"`
	Waiting   *BubaoTaskProgressWaiting `json:"waiting,omitempty"`
	Error     string                    `json:"error,omitempty"`
	EndReason string                    `json:"end_reason,omitempty"`
	EndDetail string                    `json:"end_detail,omitempty"`
	Stop      *mcpStopView              `json:"stop,omitempty"`

	// 时间
	StartedAt              string `json:"started_at,omitempty"`
	FinishedAt             string `json:"finished_at,omitempty"`
	ElapsedSeconds         *int   `json:"elapsed_seconds,omitempty"`
	LastActivityAt         string `json:"last_activity_at,omitempty"`
	LastActivityAgeSeconds *int   `json:"last_activity_age_seconds,omitempty"`

	// 进度
	Steps       []mcpStepView                 `json:"steps,omitempty"`
	StepCounts  *BubaoTaskProgressStepCounts  `json:"step_counts,omitempty"`
	CheckCounts *BubaoTaskProgressCheckCounts `json:"check_counts,omitempty"`
	Children    []BubaoTaskProgressChild      `json:"children,omitempty"`

	// 当前与输出
	Current    BubaoTaskProgressCurrent     `json:"current"`
	Incidents  []BubaoTaskProgressIncident  `json:"incidents,omitempty"`
	Candidates []BubaoTaskProgressCandidate `json:"candidates,omitempty"`
	Text       string                       `json:"text,omitempty"`

	// 统一控制能力位、暂停态与插话票据（Milestone 1 & 2）
	Controls *BubaoTaskControls `json:"controls,omitempty"`
	Pause    *BubaoPauseState   `json:"pause,omitempty"`
	Steers   []BubaoSteerTicket `json:"steers,omitempty"`
}

// bubaoTaskProgressOptions 是构造视图时宿主补充的事实。
type bubaoTaskProgressOptions struct {
	Detail       string
	Now          time.Time
	LastActivity time.Time
	Incidents    []BubaoIncident
}

// BubaoTaskProgress 读一件任务的进度（只读绑定）。
func (a *App) BubaoTaskProgress(req BubaoTaskProgressRequest) (BubaoTaskProgressView, error) {
	return a.bubaoTaskProgress(req, nil)
}

// bubaoTaskProgress 是单件进度读取的实现；snap 非空时复用批量预取的共享快照。
func (a *App) bubaoTaskProgress(req BubaoTaskProgressRequest, snap *bubaoProgressSnapshot) (BubaoTaskProgressView, error) {
	path := strings.TrimSpace(req.ProjectPath)
	if path == "" {
		path = strings.TrimSpace(req.TaskID)
	}
	name := strings.TrimSpace(req.Name)
	detail := bubaoProgressNormDetail(req.Detail)
	if path == "" && name == "" {
		return BubaoTaskProgressView{}, errors.New("没有指定要查哪件任务")
	}
	if path == "" {
		candidates := a.bubaoProgressNameCandidatesFor(name, snap)
		switch len(candidates) {
		case 0:
			return BubaoTaskProgressView{
				Status:  "unknown",
				Current: BubaoTaskProgressCurrent{Kind: "unknown", Text: "读不到这个任务：没有找到「" + name + "」"},
			}, errors.New("没有找到这个任务：" + name)
		case 1:
			path = candidates[0].ProjectPath
		default:
			view := BubaoTaskProgressView{
				Name:       name,
				Status:     "unknown",
				Candidates: candidates,
				Current:    BubaoTaskProgressCurrent{Kind: "ambiguous", Text: "有多件同名任务，需要用户指定是哪一件"},
			}
			return view, nil
		}
	}
	cacheKey := fmt.Sprintf("%p|%s|%s", a, strings.ToLower(path), detail)
	now := bubaoProgressNow()
	if bubaoProgressCacheTTL > 0 {
		bubaoProgressCache.Lock()
		if entry, ok := bubaoProgressCache.items[cacheKey]; ok {
			if now.Sub(entry.at) < bubaoProgressCacheTTL {
				bubaoProgressCache.Unlock()
				return entry.view, nil
			}
			// 过期即清：批量查询会把条目按目标数放大，不留旧快照占内存。
			delete(bubaoProgressCache.items, cacheKey)
		}
		bubaoProgressCache.Unlock()
	}
	if a == nil {
		return BubaoTaskProgressView{}, errors.New("无法读取任务状态")
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoStatusTimeout)
	defer cancel()
	view, err := bubaoGetTaskFn(a, ctx, path)
	if err != nil {
		return BubaoTaskProgressView{
			ProjectPath: path,
			Status:      "unknown",
			Current:     BubaoTaskProgressCurrent{Kind: "unknown", Text: "读不到这个任务的状态"},
		}, err
	}
	if strings.TrimSpace(view.ProjectPath) == "" {
		view.ProjectPath = path
	}
	progress := bubaoTaskProgressView(view, bubaoTaskProgressOptions{
		Detail:       detail,
		Now:          now,
		LastActivity: bubaoProgressLastActivity(a, view.ProjectPath, snap),
		Incidents:    a.bubaoProgressOpenIncidents(view.ProjectPath, view.TaskID, snap),
	})
	controls := bubaoControlsForView(a, view)
	progress.Controls = &controls
	if pause := bubaoLocalPauseStateForPath(view.ProjectPath); pause.Paused {
		p := pause
		progress.Pause = &p
	}
	if steers := a.BubaoSteerTickets(view.ProjectPath); len(steers) > 0 {
		progress.Steers = steers
	}
	if bubaoProgressCacheTTL > 0 {
		bubaoProgressCache.Lock()
		if bubaoProgressCache.items == nil {
			bubaoProgressCache.items = make(map[string]bubaoProgressCacheEntry)
		}
		for key, entry := range bubaoProgressCache.items {
			if now.Sub(entry.at) >= bubaoProgressCacheTTL {
				delete(bubaoProgressCache.items, key)
			}
		}
		bubaoProgressCache.items[cacheKey] = bubaoProgressCacheEntry{at: now, view: progress}
		bubaoProgressCache.Unlock()
	}
	return progress, nil
}

// BubaoTaskProgressBatchRequest 是一次查多件任务进度的入参。
type BubaoTaskProgressBatchRequest struct {
	// Targets 是任务目录/任务 ID 或任务名；读不到或同名多件按单件规则如实返回。
	Targets []string `json:"targets"`
	Detail  string   `json:"detail,omitempty"`
}

// BubaoTaskProgressBatchItem 是批量里一件的结果；读不到时 Error 非空、
// View 仍是 status=unknown 的如实快照，不编造。
type BubaoTaskProgressBatchItem struct {
	Target string                `json:"target,omitempty"`
	View   BubaoTaskProgressView `json:"view"`
	Error  string                `json:"error,omitempty"`
}

// BubaoTaskProgressBatchResult 是批量结果：最多 bubaoProgressBatchLimit 件并发取，
// 超出部分折叠（Folded 记件数）。
type BubaoTaskProgressBatchResult struct {
	Limit  int                          `json:"limit"`
	Items  []BubaoTaskProgressBatchItem `json:"items"`
	Folded int                          `json:"folded,omitempty"`
	Note   string                       `json:"note,omitempty"`
}

// BubaoTaskProgressBatch 一次查多件任务的进度（只读绑定）。
//
// 多件并发取，每件各自沿用 bubaoStatusTimeout（6s）超时；一件读不到不拖垮
// 其它件。超过上限的部分折叠，不静默丢弃也不无限展开。
func (a *App) BubaoTaskProgressBatch(req BubaoTaskProgressBatchRequest) (BubaoTaskProgressBatchResult, error) {
	targets := make([]string, 0, len(req.Targets))
	for _, target := range req.Targets {
		if t := strings.TrimSpace(target); t != "" {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		return BubaoTaskProgressBatchResult{Limit: bubaoProgressBatchLimit}, errors.New("没有指定要查哪件任务")
	}
	detail := bubaoProgressNormDetail(req.Detail)
	folded := 0
	if len(targets) > bubaoProgressBatchLimit {
		folded = len(targets) - bubaoProgressBatchLimit
		targets = targets[:bubaoProgressBatchLimit]
	}
	var snap *bubaoProgressSnapshot
	if a != nil {
		snap = &bubaoProgressSnapshot{
			tasks:     bubaoProgressListTasksFn(a, 500),
			incidents: a.bubaoIncidentList("open", 0),
		}
	}
	items := make([]BubaoTaskProgressBatchItem, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, target string) {
			defer wg.Done()
			view, err := a.bubaoProgressReadBatchTarget(target, detail, snap)
			item := BubaoTaskProgressBatchItem{Target: target, View: view}
			if err != nil {
				item.Error = err.Error()
			}
			items[idx] = item
		}(i, target)
	}
	wg.Wait()
	out := BubaoTaskProgressBatchResult{Limit: bubaoProgressBatchLimit, Items: items, Folded: folded}
	if folded > 0 {
		out.Note = fmt.Sprintf("一次最多查 %d 件，其余 %d 件已折叠", bubaoProgressBatchLimit, folded)
	}
	return out, nil
}

// bubaoProgressReadBatchTarget 读批量里的一个目标：先按任务目录/ID 精确读
// （相对 ID 如 named-a 与云任务 cloud-agent/... 都走这里），读不到再按名称
// 查候选（名称里带 / 或 : 也能命中）；绝对路径找不到时不再按名称误试。
func (a *App) bubaoProgressReadBatchTarget(target, detail string, snap *bubaoProgressSnapshot) (BubaoTaskProgressView, error) {
	pathReq := BubaoTaskProgressRequest{ProjectPath: target, Detail: detail}
	view, err := a.bubaoTaskProgress(pathReq, snap)
	if err == nil || view.Current.Kind == "ambiguous" {
		return view, err
	}
	if a != nil && !bubaoProgressLooksAbsolutePath(target) && len(a.bubaoProgressNameCandidatesFor(target, snap)) > 0 {
		if nameView, nameErr := a.bubaoTaskProgress(BubaoTaskProgressRequest{Name: target, Detail: detail}, snap); nameErr == nil || nameView.Current.Kind == "ambiguous" {
			return nameView, nameErr
		}
	}
	return view, err
}

// bubaoProgressLooksAbsolutePath 只认绝对路径/UNC（含盘符），用于避免把
// 找不到的绝对路径再当任务名扫一遍清单。
func bubaoProgressLooksAbsolutePath(target string) bool {
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\") {
		return true
	}
	return len(target) >= 3 && target[1] == ':' && (target[2] == '/' || target[2] == '\\')
}

func bubaoProgressNormDetail(detail string) string {
	switch strings.ToLower(strings.TrimSpace(detail)) {
	case bubaoProgressDetailDetail, "full", "detailed":
		return bubaoProgressDetailDetail
	default:
		return bubaoProgressDetailSummary
	}
}

// bubaoTaskProgressView 把 MCP 任务视图映射成进度视图（一份映射）。
func bubaoTaskProgressView(view mcpTaskView, opts bubaoTaskProgressOptions) BubaoTaskProgressView {
	if opts.Now.IsZero() {
		opts.Now = bubaoProgressNow()
	}
	detail := bubaoProgressNormDetail(opts.Detail)
	statusRaw := strings.ToLower(strings.TrimSpace(view.Status))
	status := bubaoTaskStateWord(view.Status)
	rawWord := strings.TrimSpace(view.StatusRaw)
	if rawWord == "" && (statusRaw == mcpStatusWaitingReview || statusRaw == mcpStatusBlockedUnknown) {
		rawWord = statusRaw
	}
	textLimit := bubaoProgressTextSummary
	if detail == bubaoProgressDetailDetail {
		textLimit = bubaoProgressTextDetail
	}
	out := BubaoTaskProgressView{
		ProjectPath:       strings.TrimSpace(view.ProjectPath),
		TaskID:            strings.TrimSpace(view.TaskID),
		RunID:             strings.TrimSpace(view.RunID),
		Name:              strings.TrimSpace(view.Name),
		Mode:              strings.TrimSpace(view.Mode),
		Location:          strings.TrimSpace(view.Location),
		ProviderEffective: bubaoProgressFirstNonEmpty(view.ProviderEffective, view.Provider),
		ModelEffective:    bubaoProgressFirstNonEmpty(view.ModelEffective, view.Model),
		Permission:        view.Permission.Clone(),
		Status:            status,
		StatusRaw:         rawWord,
		Outcome:           strings.TrimSpace(view.Outcome),
		Error:             clipBubaoRunes(strings.TrimSpace(view.Error), 600),
		EndReason:         strings.TrimSpace(view.EndReason),
		EndDetail:         clipBubaoRunes(strings.TrimSpace(view.EndDetail), 600),
		StartedAt:         strings.TrimSpace(view.StartedAt),
		FinishedAt:        strings.TrimSpace(view.FinishedAt),
		Stop:              view.Stop,
		Text:              clipBubaoRunes(strings.TrimSpace(view.Text), textLimit),
	}
	// 确认门的事实。
	confKind := strings.TrimSpace(view.ConfirmationKind)
	commandsSummary := clipBubaoRunes(strings.Join(bubaoProgressTrimmed(view.Commands), "；"), 160)
	if confKind != "" || strings.TrimSpace(view.ConfirmationID) != "" || len(view.Commands) > 0 {
		out.Waiting = &BubaoTaskProgressWaiting{
			ConfirmationKind: confKind,
			ConfirmationID:   strings.TrimSpace(view.ConfirmationID),
			CommandsSummary:  commandsSummary,
		}
	}
	// 步骤、检查、子任务。
	out.Steps = view.Steps
	if len(view.Steps) > 0 {
		counts := BubaoTaskProgressStepCounts{Total: len(view.Steps)}
		for _, step := range view.Steps {
			switch bubaoProgressStepBucket(step.Status) {
			case "done":
				counts.Done++
			case "running":
				counts.Running++
			case "failed":
				counts.Failed++
			case "blocked":
				counts.Blocked++
			default:
				counts.Pending++
			}
		}
		out.StepCounts = &counts
	}
	checks := bubaoProgressAllChecks(view)
	if len(checks) > 0 {
		cc := BubaoTaskProgressCheckCounts{Total: len(checks)}
		for _, check := range checks {
			if check.OK {
				cc.OK++
			} else {
				cc.Failed++
			}
			if check.Stale {
				cc.Stale++
			}
		}
		out.CheckCounts = &cc
	}
	if len(view.Children) > 0 {
		out.Children = make([]BubaoTaskProgressChild, 0, len(view.Children))
		for _, child := range view.Children {
			out.Children = append(out.Children, BubaoTaskProgressChild{
				Name:          strings.TrimSpace(child.Name),
				Status:        strings.TrimSpace(child.Status),
				Progress:      clipBubaoRunes(strings.TrimSpace(child.Progress), 120),
				ReviewPending: child.ReviewPending,
			})
		}
	}
	// 时间。
	started := bubaoProgressParseTime(out.StartedAt)
	if !started.IsZero() {
		end := bubaoProgressParseTime(out.FinishedAt)
		if end.IsZero() {
			end = opts.Now
		}
		seconds := int(end.Sub(started).Seconds())
		if seconds < 0 {
			seconds = 0
		}
		out.ElapsedSeconds = &seconds
	}
	if !opts.LastActivity.IsZero() {
		out.LastActivityAt = opts.LastActivity.Format(time.RFC3339)
		age := int(opts.Now.Sub(opts.LastActivity).Seconds())
		if age < 0 {
			age = 0
		}
		out.LastActivityAgeSeconds = &age
	}
	// 未结异常。
	for _, inc := range opts.Incidents {
		out.Incidents = append(out.Incidents, BubaoTaskProgressIncident{
			Kind:     strings.TrimSpace(inc.Kind),
			Title:    clipBubaoRunes(strings.TrimSpace(inc.Title), 120),
			Attempts: inc.Attempts,
			LastAt:   strings.TrimSpace(inc.LastAt),
		})
	}
	// 当前在做什么：固定优先级，宿主推导，不让模型猜。
	out.Current = bubaoProgressCurrent(out, view, detail, opts)
	return out
}

func bubaoProgressFirstNonEmpty(a, b string) string {
	if v := strings.TrimSpace(a); v != "" {
		return v
	}
	return strings.TrimSpace(b)
}

func bubaoProgressTrimmed(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if v := strings.TrimSpace(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func bubaoProgressStepBucket(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case mcpStepPassed:
		return "done"
	case mcpStatusRunning, "in_progress", "in-progress", "active", "executing":
		return "running"
	case mcpStepFailed:
		return "failed"
	case mcpStepBlocked:
		return "blocked"
	default:
		return "pending"
	}
}

func bubaoProgressAllChecks(view mcpTaskView) []mcpCheckView {
	checks := make([]mcpCheckView, 0, len(view.Checks))
	checks = append(checks, view.Checks...)
	for _, step := range view.Steps {
		checks = append(checks, step.Checks...)
	}
	return checks
}

func bubaoProgressParseTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if ts, err := time.Parse(layout, value); err == nil {
			return ts
		}
	}
	return time.Time{}
}

func bubaoProgressFirstLine(text string, maxRunes int) string {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		return clipBubaoRunes(line, maxRunes)
	}
	return ""
}

func bubaoProgressIncidentNote(incidents []BubaoTaskProgressIncident) string {
	if len(incidents) == 0 {
		return ""
	}
	parts := make([]string, 0, len(incidents))
	for _, inc := range incidents {
		title := strings.TrimSpace(inc.Title)
		if title == "" {
			title = strings.TrimSpace(inc.Kind)
		}
		if title == "" {
			continue
		}
		attempts := inc.Attempts
		if attempts < 1 {
			attempts = 1
		}
		parts = append(parts, fmt.Sprintf("%s（出现 %d 次）", title, attempts))
	}
	if len(parts) == 0 {
		return ""
	}
	return "未结异常：" + strings.Join(parts, "、")
}

// bubaoProgressCurrent 按固定优先级推导「现在在做什么」。
func bubaoProgressCurrent(out BubaoTaskProgressView, view mcpTaskView, detail string, opts bubaoTaskProgressOptions) BubaoTaskProgressCurrent {
	status := strings.ToLower(strings.TrimSpace(view.Status))
	confKind := strings.ToLower(strings.TrimSpace(view.ConfirmationKind))
	// 1. 等待确认/提问。
	if status == mcpStatusNeedsConfirmation || (status == mcpStatusRunning && (confKind == "scope" || confKind == "critical")) {
		subject := strings.TrimSpace(view.ConfirmationKind)
		if subject == "" && out.Waiting != nil {
			subject = out.Waiting.CommandsSummary
		}
		if subject == "" {
			subject = "确认"
		}
		action := "点确认"
		if confKind == "question" || confKind == "ask" || confKind == "clarify" {
			action = "回答"
		}
		return BubaoTaskProgressCurrent{Kind: "waiting_confirmation", Text: fmt.Sprintf("停在确认：%s，需要你%s", subject, action)}
	}
	// 2. 子任务结果待审阅。
	if status == mcpStatusWaitingReview || status == mcpStepWaiting {
		summary := bubaoProgressFirstLine(view.Text, 80)
		if summary == "" {
			summary = bubaoProgressFirstLine(bubaoProgressFirstNonEmpty(view.EndDetail, view.Error), 80)
		}
		if summary == "" {
			summary = "子任务结果待审阅"
		}
		return BubaoTaskProgressCurrent{Kind: "waiting_review", Text: "待你审阅：" + summary}
	}
	// 3. 状态不明。
	if status == mcpStatusBlockedUnknown {
		raw := strings.TrimSpace(view.StatusRaw)
		if raw == "" {
			raw = status
		}
		return BubaoTaskProgressCurrent{Kind: "blocked_unknown", Text: "状态不明：后端报的是 " + raw}
	}
	// 3.5 排队中（P2-1）：还没开始执行，不伪装成进行中，也不是失败或等人处理。
	if status == mcpStatusQueued {
		if view.QueuePosition > 1 {
			return BubaoTaskProgressCurrent{Kind: "queued", Text: fmt.Sprintf("排队中，前面还有 %d 件", view.QueuePosition-1)}
		}
		return BubaoTaskProgressCurrent{Kind: "queued", Text: "排队中"}
	}
	// 4. 已停止。
	if view.Stop != nil && status != mcpStatusRunning {
		text := "已停止：" + strings.TrimSpace(view.Stop.Reason)
		if src := strings.TrimSpace(view.Stop.Source); src != "" {
			text += "（" + src + "）"
		}
		if stepID := strings.TrimSpace(view.Stop.StepID); stepID != "" {
			if idx, step, ok := bubaoProgressFindStep(view.Steps, stepID); ok && strings.TrimSpace(step.Title) != "" {
				text += fmt.Sprintf("，停在第 %d/%d 步：%s", idx, len(view.Steps), strings.TrimSpace(step.Title))
			} else {
				text += "，停在步骤 " + stepID
			}
		}
		if deadline := strings.TrimSpace(view.Stop.Deadline); deadline != "" {
			text += "，截止 " + deadline
			if strings.EqualFold(strings.TrimSpace(view.Stop.Class), mcpStopTimeout) {
				text += "（已超时）"
			}
		}
		if note := bubaoProgressIncidentNote(out.Incidents); note != "" {
			text += "；" + note
		}
		return BubaoTaskProgressCurrent{Kind: "stopped", Text: text}
	}
	if status == mcpStatusRunning {
		// 5. 运行中且有进行中的步骤。
		for i, step := range view.Steps {
			if bubaoProgressStepBucket(step.Status) != "running" {
				continue
			}
			title := strings.TrimSpace(step.Title)
			if title == "" {
				title = strings.TrimSpace(step.ID)
			}
			text := fmt.Sprintf("第 %d/%d 步：%s", i+1, len(view.Steps), title)
			if detail == bubaoProgressDetailDetail {
				if note := bubaoProgressStepDetailNote(step); note != "" {
					text += "；" + note
				}
			}
			return BubaoTaskProgressCurrent{Kind: "step_running", Text: text}
		}
		// 6. 无运行中步骤但有阻塞步骤。
		for i, step := range view.Steps {
			if bubaoProgressStepBucket(step.Status) != "blocked" {
				continue
			}
			title := strings.TrimSpace(step.Title)
			if title == "" {
				title = strings.TrimSpace(step.ID)
			}
			text := fmt.Sprintf("卡在第 %d/%d 步：%s", i+1, len(view.Steps), title)
			if reason := strings.TrimSpace(step.BlockReason); reason != "" {
				text += "（" + reason + "）"
			}
			if note := bubaoProgressIncidentNote(out.Incidents); note != "" {
				text += "；" + note
			}
			return BubaoTaskProgressCurrent{Kind: "step_blocked", Text: text}
		}
		// 7. 运行中暂无运行步骤但存在子任务。
		if len(view.Children) > 0 {
			child := bubaoProgressRecentChild(view.Children)
			text := "子系统：" + strings.TrimSpace(child.Name) + " " + strings.TrimSpace(child.Status)
			if progress := strings.TrimSpace(child.Progress); progress != "" {
				text += "（" + clipBubaoRunes(progress, 80) + "）"
			}
			if child.ReviewPending {
				text += " 待审阅"
			}
			return BubaoTaskProgressCurrent{Kind: "children", Text: text}
		}
		// 8. 最近活动超过阈值（排在最近动作/最后输出之前）。
		activity := opts.LastActivity
		if activity.IsZero() {
			activity = bubaoProgressParseTime(out.StartedAt)
		}
		if !activity.IsZero() && opts.Now.Sub(activity) > bubaoProgressStaleWindow {
			minutes := int(opts.Now.Sub(activity).Minutes())
			if minutes < 1 {
				minutes = 1
			}
			return BubaoTaskProgressCurrent{Kind: "stalled", Text: fmt.Sprintf("约 %d 分钟没有新活动", minutes)}
		}
		// 10. 只有输出文本。
		if text := bubaoProgressFirstLine(view.Text, 120); text != "" {
			sentence := "最后一段输出：" + text
			if out.ElapsedSeconds != nil {
				sentence += "（这不是当前步骤；已运行 " + bubaoProgressDurationText(*out.ElapsedSeconds) + "）"
			}
			return BubaoTaskProgressCurrent{Kind: "last_output", Text: sentence}
		}
		return BubaoTaskProgressCurrent{Kind: "unknown", Text: "读不到当前步骤"}
	}
	// 11. 已结束/失败/取消。
	note := bubaoProgressIncidentNote(out.Incidents)
	switch status {
	case mcpStatusCompleted:
		summary := bubaoProgressFirstLine(bubaoProgressFirstNonEmpty(view.Text, view.EndDetail), 160)
		if summary == "" {
			summary = "这一轮跑完了"
		}
		text := "已完成：" + summary
		if note != "" {
			text += "；" + note
		}
		return BubaoTaskProgressCurrent{Kind: "finished", Text: text}
	case mcpStatusFailed:
		summary := bubaoProgressFirstLine(bubaoProgressFirstNonEmpty(view.Error, bubaoProgressFirstNonEmpty(view.EndDetail, view.Text)), 160)
		if summary == "" {
			summary = strings.TrimSpace(view.EndReason)
		}
		if summary == "" {
			summary = "这一轮没跑成"
		}
		text := "失败：" + summary
		if note != "" {
			text += "；" + note
		}
		return BubaoTaskProgressCurrent{Kind: "failed", Text: text}
	case mcpStatusCancelled:
		summary := bubaoProgressFirstLine(bubaoProgressFirstNonEmpty(view.EndReason, view.EndDetail), 120)
		if summary == "" {
			summary = "这一轮已取消"
		}
		text := "已取消：" + summary
		if note != "" {
			text += "；" + note
		}
		return BubaoTaskProgressCurrent{Kind: "cancelled", Text: text}
	case mcpStatusIdle:
		return BubaoTaskProgressCurrent{Kind: "idle", Text: "现在没有在跑"}
	}
	return BubaoTaskProgressCurrent{Kind: "unknown", Text: "读不到当前步骤"}
}

// bubaoProgressFindStep 按 id 找步骤（1-based 序号）。
func bubaoProgressFindStep(steps []mcpStepView, id string) (int, mcpStepView, bool) {
	id = strings.TrimSpace(id)
	for i, step := range steps {
		if strings.EqualFold(strings.TrimSpace(step.ID), id) {
			return i + 1, step, true
		}
	}
	return 0, mcpStepView{}, false
}

func bubaoProgressStepDetailNote(step mcpStepView) string {
	parts := make([]string, 0, 3)
	if len(step.Checks) > 0 {
		last := step.Checks[len(step.Checks)-1]
		state := "通过"
		if !last.OK {
			state = "失败"
		}
		if last.Stale {
			state += "（已过期，不能当作当前产物的有效证据）"
		}
		line := "最近检查 " + strings.TrimSpace(last.Action) + " " + state
		if d := strings.TrimSpace(last.Detail); d != "" {
			line += "：" + clipBubaoRunes(d, 80)
		}
		parts = append(parts, line)
	}
	if len(step.Children) > 0 {
		child := bubaoProgressRecentChild(step.Children)
		parts = append(parts, "子任务 "+strings.TrimSpace(child.Name)+" "+strings.TrimSpace(child.Status))
	}
	return strings.Join(parts, "；")
}

func bubaoProgressRecentChild(children []mcpChildView) mcpChildView {
	best := children[len(children)-1]
	for i := len(children) - 1; i >= 0; i-- {
		if strings.TrimSpace(children[i].Progress) != "" || children[i].ReviewPending {
			return children[i]
		}
	}
	return best
}

func bubaoProgressDurationText(seconds int) string {
	if seconds < 60 {
		return fmt.Sprintf("%d 秒", seconds)
	}
	minutes := seconds / 60
	if minutes < 60 {
		return fmt.Sprintf("%d 分钟", minutes)
	}
	hours := minutes / 60
	rest := minutes % 60
	if rest == 0 {
		return fmt.Sprintf("%d 小时", hours)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", hours, rest)
}

// bubaoProgressLastActivity 从任务记录里读最近活动时间（有可信来源才填）。
func bubaoProgressLastActivity(a *App, projectPath string, snap *bubaoProgressSnapshot) time.Time {
	if a == nil {
		return time.Time{}
	}
	target := normalizeProjectSessionPath(projectPath)
	if target == "" {
		target = strings.ToLower(strings.TrimSpace(projectPath))
	}
	if target == "" {
		return time.Time{}
	}
	var rows []ProjectSearchResult
	if snap != nil {
		rows = snap.tasks
	} else {
		rows = bubaoProgressListTasksFn(a, 500)
	}
	for _, row := range rows {
		key := normalizeProjectSessionPath(row.ProjectPath)
		if key == "" {
			continue
		}
		if key == target {
			return bubaoProgressParseTime(row.LastActivity)
		}
	}
	return time.Time{}
}

// bubaoProgressOpenIncidents 读挂在这件任务上的未结异常。
func (a *App) bubaoProgressOpenIncidents(projectPath, taskID string, snap *bubaoProgressSnapshot) []BubaoIncident {
	if a == nil {
		return nil
	}
	keys := make(map[string]bool)
	for _, raw := range []string{projectPath, taskID} {
		if key := normalizeProjectSessionPath(raw); key != "" {
			keys[key] = true
		}
		if key := strings.ToLower(strings.TrimSpace(raw)); key != "" {
			keys[key] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var items []BubaoIncident
	if snap != nil {
		items = snap.incidents
	} else {
		items = a.bubaoIncidentList("open", 0)
	}
	out := make([]BubaoIncident, 0, len(items))
	for _, item := range items {
		target := normalizeProjectSessionPath(item.Target)
		if target == "" {
			target = strings.ToLower(strings.TrimSpace(item.Target))
		}
		if keys[target] || keys[strings.ToLower(strings.TrimSpace(item.Target))] {
			out = append(out, item)
		}
	}
	return out
}

// bubaoProgressNameCandidates 按名称找候选：先精确同名，再包含匹配。
func (a *App) bubaoProgressNameCandidates(name string) []BubaoTaskProgressCandidate {
	return a.bubaoProgressNameCandidatesFor(name, nil)
}

func (a *App) bubaoProgressNameCandidatesFor(name string, snap *bubaoProgressSnapshot) []BubaoTaskProgressCandidate {
	if a == nil {
		return nil
	}
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return nil
	}
	seen := make(map[string]bool)
	exact := make([]BubaoTaskProgressCandidate, 0, 4)
	loose := make([]BubaoTaskProgressCandidate, 0, 4)
	add := func(path, display, status string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		key := normalizeProjectSessionPath(path)
		if key == "" {
			key = strings.ToLower(path)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		item := BubaoTaskProgressCandidate{ProjectPath: path, Name: strings.TrimSpace(display), Status: bubaoTaskStateWord(status)}
		lowerDisplay := strings.ToLower(item.Name)
		if lowerDisplay == want {
			exact = append(exact, item)
		} else if strings.Contains(lowerDisplay, want) {
			loose = append(loose, item)
		}
	}
	var rows []ProjectSearchResult
	if snap != nil {
		rows = snap.tasks
	} else {
		rows = bubaoProgressListTasksFn(a, 500)
	}
	for _, r := range rows {
		add(r.ProjectPath, bubaoProgressFirstNonEmpty(r.Name, r.ProjectPath), "")
	}
	bubaoWatch.Lock()
	for path, entry := range bubaoWatch.state.tasks {
		if entry == nil {
			continue
		}
		add(path, entry.lastView.Name, entry.lastView.Status)
	}
	bubaoWatch.Unlock()
	if len(exact) > 0 {
		return exact
	}
	if len(loose) > 0 {
		return loose
	}
	return nil
}

// bubaoDataReadTaskProgress 是数据目录 task.progress 的读实现（只读）。
//
// 传 targets 时一次查多件（最多 8 件并发取，超出折叠）；否则按单件返回同一视图。
func (a *App) bubaoDataReadTaskProgress(id, detail string, targets []string) (map[string]interface{}, error) {
	if len(targets) > 0 {
		res, err := a.BubaoTaskProgressBatch(BubaoTaskProgressBatchRequest{Targets: targets, Detail: detail})
		if err != nil {
			return nil, err
		}
		return bubaoProgressToMap(res)
	}
	view, err := a.BubaoTaskProgress(BubaoTaskProgressRequest{ProjectPath: id, Detail: detail})
	if err != nil {
		return nil, err
	}
	return bubaoProgressToMap(view)
}

func bubaoProgressToMap(value interface{}) (map[string]interface{}, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
