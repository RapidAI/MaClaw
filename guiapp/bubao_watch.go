package guiapp

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 布宝 watcher.
//
// 布宝把任务交待出去之后必须自己盯着：任务跑完了、失败了、卡住了，都要
// 主动汇报，而不是建完就不管。
//
// 这个 watcher 在后台独立轮询，不依赖布宝工作台是否打开——工作台关着的
// 时候，任务同样会跑完，同样要汇报。工作台是布宝的嘴，后端是布宝的眼睛。
//
// 权威状态是 MCP 任务视图（mcpTaskView.Status），不是前端 catalog 的
// has_output 猜测。判定语义对齐 hub 侧的 desktop_task_patrol.go：
//
//   - 同一个 run + 同一个原因只汇报一次，绝不刷屏；
//   - 换了一轮（新的 RunID）就是一件新的事，可以再报一次；
//   - 刚建的任务先安静一会儿，避免把还没开始跑的轮次说成在等人。
//
// 汇报走一条新的 Wails 事件（bubao:task-status），由前端落到板面状态行
// 和工作台聊天气泡。
//
// 这里不弹系统托盘气泡：任务完成本身已经走过 mirrorMCPFinal ->
// emitAIAssistantResponse -> notifyTaskResponseTray，再弹一次就是同一件事
// 打扰用户两次。真正缺通知的是失败和停滞——那两种只有在窗口被遮挡时才
// 有系统气泡（shouldTrayNotify），窗口在前台时用户是收不到的，所以由
// 前端补一条应用内提示。

const (
	// bubaoWatchInterval 是轮询间隔。
	bubaoWatchInterval = 10 * time.Second
	// bubaoWatchQuietAfter 是任务登记后的安静期。这段时间里不说"在等你
	// 确认"：刚建的任务常常先停在等人的地方，用户就在旁边看着，这时候
	// 报一次是纯噪音。编程计划确认门不走这段安静期，布宝自己批准。
	bubaoWatchQuietAfter = 60 * time.Second
	// bubaoPlanApproveMaxTries 是同一张计划确认卡最多批准几次。一次送出
	// 之后卡可能还在（任务还没离开确认页），下一轮再试。试完仍在，就当
	// 成等人，走原来的汇报。本地这张卡认待确认的方案，不认确认编号，
	// 也不认批准命令自己新开的那一轮：编号用完会被重铸，命令会写成一个
	// 新的 run。云端确认编号是任务的，轮次也常常是空的，所以云端这张卡
	// 认 watch 里停着的方案。方案没变就接着数。方案改了才重新计数。
	// 快照没带方案时，云端才退回这一轮加那个编号。
	bubaoPlanApproveMaxTries = 3
	// 本地计划卡的批准命令。云端计划卡认的是这句原文，别的句子会把
	// 停着的计划丢掉。
	bubaoLocalPlanApproveCommand = "/plan approve"
	bubaoCloudPlanApproveCommand = "按计划开始"
	bubaoCloudPlanConfirmPrefix  = "plan-approval;"
	// bubaoWatchMaxTasks 是同时观察的任务上限。
	bubaoWatchMaxTasks = 64
	// bubaoWatchPollConcurrency 是同时检查几项任务。慢任务不许拖住别人的汇报。
	bubaoWatchPollConcurrency = 8
	// bubaoWatchReportRunes 是汇报正文的长度上限。完整答案在任务里看。
	bubaoWatchReportRunes = 200
	// bubaoWatchSettledPollInterval 是已终结且已汇报任务的降频轮询间隔：
	// 避免历史完成任务（尤其云端/远程任务）每 10 秒重复拉取 mcpGetTask。
	bubaoWatchSettledPollInterval = 2 * time.Minute
	// bubaoWatchSettledMaxAge 超过该时长的静默已终结任务不再自动轮询。
	bubaoWatchSettledMaxAge = 24 * time.Hour
)

// 布宝汇报的原因。
const (
	// bubaoReasonCompleted 任务跑完了。
	bubaoReasonCompleted = "completed"
	// bubaoReasonFailed 任务失败了。
	bubaoReasonFailed = "failed"
	// bubaoReasonStalled 任务长时间没有进展，被看门狗判停。
	bubaoReasonStalled = "stalled"
	// bubaoReasonAttention 任务停在等人确认/审阅的地方。
	bubaoReasonAttention = "attention"
	// bubaoReasonCancelled 任务被取消了。
	bubaoReasonCancelled = "cancelled"
	// bubaoReasonImproved 任务改进之后达标了。
	bubaoReasonImproved = "improved"
	// bubaoReasonUnimprovable 试了几次都没能改进。
	bubaoReasonUnimprovable = "unimprovable"
	// bubaoReasonTakeover 重试用完了仍然不成：请用户亲自接管。
	bubaoReasonTakeover = "takeover"
	// bubaoReasonImproving 这一版的结果不达标，布宝已经自己下了改进命令，
	// 任务正在重跑。这一轮要说一声：用户不用一直盯着，但要知道它没被丢掉。
	bubaoReasonImproving = "improving"
)

// bubaoWatchEntry 是一项被布宝盯着的任务。
type bubaoWatchEntry struct {
	// path 是任务目录（project path），也是任务的唯一标识。
	path string
	// name 是任务名，汇报时用来称呼它。
	name string
	// goal 是用户当初的要求。它是结果的那把尺子：没有它就没有什么可比，
	// 也就没有"自己改进"这回事。
	goal string
	// startedAt 是这项任务开始被观察的时间。
	startedAt time.Time
	// reportedRun 是上一次汇报时所在的 run。换 run 就换一套去重键。
	reportedRun string
	// reported 是这个 run 已经汇报过的原因。
	reported map[string]bool
	// attempts 是已经发出去的改进轮数。
	attempts int
	// history 记着每一轮改了什么，最后汇报给用户时用得上。
	history []string
	// judgedPrint 是上一次判断时看到的那份结果。任务重跑之后结果会变，
	// 指纹变了才值得再判一次：否则同一个结果会被反复改进。
	judgedPrint string
	// improvingKey 是已经报过「正在改进」的那一轮：轮次 + 结果指纹。
	// 同一轮只说一次 —— 轮询可能在改进命令发出后、任务状态翻成 running
	// 之前又看一眼，那一眼不该变成第二句「我在改」。
	improvingKey string
	// improvePending 说有一轮改进在跑：任务会再跑一遍。下一轮不管结果
	// 是不是一模一样，都要重新判一次，也要给用户一个说法。
	//
	// 这一条是单独的标志位，不靠指纹空着来表示：指纹本身可能恰好是空的，
	// 两种意思混在一个字段里，迟早会撞车。
	improvePending bool
	// planGateKey 是正在批的那张计划卡（这一轮 + 确认编号）。换卡就重新计数。
	planGateKey string
	// planGateTries 是这张卡已经送出过几次批准。
	planGateTries int
	// planApproveInFlight 挡住重叠的两轮轮询，避免同一张卡被批两次。
	planApproveInFlight bool
	// retries 是这一串失败里已经发出去的重试轮数。命令没送出去的不算。
	retries int
	// retryOccurrence 记着上一次重试的是哪一处失败：同一处失败不重复发命令。
	retryOccurrence string
	// retrySeen 是这一处失败被看见了几次。命令送出去之后任务没挪动，
	// 宽限期过了就再花一次预算——沉默必须有尽头。
	retrySeen int
	// retryInFlight 挡住重叠的两轮轮询，避免同一条重试命令发两遍。
	retryInFlight bool
	// retryEpoch 是这一串失败的编号。任务中途跑成了，这一串就作废：在途的
	// 那条重试落地时不能再算进新的账里。
	retryEpoch int
	// lastView 是最近一次看到这项活的样子，seenAt 是看到它的时间。
	// 手机端那份摘要就用它：不必为了看一眼进度再回机器上一次。
	lastView mcpTaskView
	seenAt   time.Time
	// lastStatus 是上一次看到的状态词，changedAt 是它最后一次变的时刻。
	// 「最后变过」比「最后看过」诚实：手机上的时间说的是这件事本身。
	lastStatus string
	changedAt  time.Time
}

// bubaoWatchState 是 watcher 的全部状态。
type bubaoWatchState struct {
	mu      sync.Mutex
	tasks   map[string]*bubaoWatchEntry
	stop    chan struct{}
	running bool
	// gen 仅在观察名单增删或任务的摘要字段（status/name/location/finishedAt）
	// 实际变化时递增，用于让手机端摘要在无活跃任务时跳过重复 ListTasks 扫描。
	gen uint64
}

// bubaoWatch 是进程内唯一的布宝 watcher 状态。
var bubaoWatch = struct {
	sync.Mutex
	state bubaoWatchState
}{}

// bubaoWatchPaths 取出当前观察中的任务路径。
func bubaoWatchPaths() []string {
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	out := make([]string, 0, len(bubaoWatch.state.tasks))
	for path := range bubaoWatch.state.tasks {
		out = append(out, path)
	}
	return out
}

// bubaoWatchEntrySettledAge 返回已终结任务距离终结时刻的时长（用于降频轮询）。
func bubaoWatchEntrySettledAge(entry *bubaoWatchEntry, now time.Time) time.Duration {
	if finished := strings.TrimSpace(entry.lastView.FinishedAt); finished != "" {
		if ts, err := time.Parse(time.RFC3339, finished); err == nil {
			return now.Sub(ts)
		}
	}
	if !entry.changedAt.IsZero() {
		return now.Sub(entry.changedAt)
	}
	if !entry.startedAt.IsZero() {
		return now.Sub(entry.startedAt)
	}
	return 0
}

// bubaoWatchPollDuePaths 返回本轮需要轮询的任务路径：活跃任务始终每轮检查，
// 已终结且已汇报的静默任务降频到 bubaoWatchSettledPollInterval（超 24 小时停止自动轮询）。
func bubaoWatchPollDuePaths(now time.Time) []string {
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	out := make([]string, 0, len(bubaoWatch.state.tasks))
	for path, entry := range bubaoWatch.state.tasks {
		if entry == nil {
			continue
		}
		if bubaoMobileBucket(entry.lastView.Status) == "settled" &&
			!entry.improvePending && !entry.retryInFlight && !entry.planApproveInFlight &&
			len(entry.reported) > 0 && !entry.seenAt.IsZero() {
			if bubaoWatchEntrySettledAge(entry, now) > bubaoWatchSettledMaxAge {
				continue
			}
			if now.Sub(entry.seenAt) < bubaoWatchSettledPollInterval {
				continue
			}
		}
		out = append(out, path)
	}
	return out
}

// bubaoWatchSummaryMeta 返回观察名单摘要元数据：版本号、任务数、是否存在活跃（非 settled）任务，
// 以及最近一个 settled 任务离开 24h 窗口的时间点。
func bubaoWatchSummaryMeta(now time.Time) (gen uint64, taskCount int, hasActive bool, nextSettledExpiry time.Time) {
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	gen = bubaoWatch.state.gen
	taskCount = len(bubaoWatch.state.tasks)
	for _, entry := range bubaoWatch.state.tasks {
		if entry == nil {
			continue
		}
		if bubaoMobileBucket(entry.lastView.Status) != "settled" {
			hasActive = true
			continue
		}
		var base time.Time
		if finished := strings.TrimSpace(entry.lastView.FinishedAt); finished != "" {
			if ts, err := time.Parse(time.RFC3339, finished); err == nil {
				base = ts
			}
		}
		if base.IsZero() {
			base = entry.startedAt
		}
		if !base.IsZero() {
			expiry := base.Add(bubaoMobileSettledWindow)
			if expiry.After(now) && (nextSettledExpiry.IsZero() || expiry.Before(nextSettledExpiry)) {
				nextSettledExpiry = expiry
			}
		}
	}
	return gen, taskCount, hasActive, nextSettledExpiry
}

// bubaoWatchRow 是观察名单里一项活现在的样子。
type bubaoWatchRow struct {
	path       string
	name       string
	status     string
	location   string
	finishedAt string
	startedAt  time.Time
	seenAt     time.Time
	changedAt  time.Time
}

// bubaoWatchSnapshot 取出观察名单当前的样子。
//
// 手机端那份摘要从它来：这份数据在后台，workbench 盖子关着也一样在。
func bubaoWatchSnapshot() []bubaoWatchRow {
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	out := make([]bubaoWatchRow, 0, len(bubaoWatch.state.tasks))
	for path, entry := range bubaoWatch.state.tasks {
		if entry == nil {
			continue
		}
		row := bubaoWatchRow{
			path:      path,
			name:      strings.TrimSpace(entry.name),
			startedAt: entry.startedAt,
			seenAt:    entry.seenAt,
			changedAt: entry.changedAt,
		}
		if strings.TrimSpace(entry.lastView.Status) != "" {
			row.status = entry.lastView.Status
			row.location = entry.lastView.Location
			row.finishedAt = entry.lastView.FinishedAt
		}
		out = append(out, row)
	}
	return out
}

// bubaoWatchHasRoom reports whether the watcher roster has a free slot.
// 排队项不占观察名单槽位：名单满了时队列停在「排队中」，不挤掉旧观察项。
func bubaoWatchHasRoom() bool {
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return len(bubaoWatch.state.tasks) < bubaoWatchMaxTasks
}

// bubaoWatchNoteView 记下刚刚看到的一项活的样子。
func bubaoWatchNoteView(path string, view mcpTaskView) {
	key := normalizeProjectSessionPath(path)
	if key == "" {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry := bubaoWatch.state.tasks[key]
	if entry == nil {
		return
	}
	status := strings.TrimSpace(view.Status)
	changed := entry.lastStatus != status
	metaChanged := changed ||
		strings.TrimSpace(entry.lastView.Location) != strings.TrimSpace(view.Location) ||
		strings.TrimSpace(entry.lastView.FinishedAt) != strings.TrimSpace(view.FinishedAt)
	entry.lastView = view
	entry.seenAt = time.Now()
	if changed {
		entry.lastStatus = status
		entry.changedAt = entry.seenAt
	}
	if metaChanged {
		bubaoWatch.state.gen++
	}
}

// bubaoWatchTask 登记一项要被观察的任务。同一项任务重复登记只更新名字。
func bubaoWatchTask(path, name string) {
	path = normalizeProjectSessionPath(path)
	if path == "" {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	if bubaoWatch.state.tasks == nil {
		bubaoWatch.state.tasks = map[string]*bubaoWatchEntry{}
	}
	if entry, ok := bubaoWatch.state.tasks[path]; ok {
		if trimmed := strings.TrimSpace(name); trimmed != "" && trimmed != entry.name {
			entry.name = trimmed
			bubaoWatch.state.gen++
		}
		// 重新登记时重置静默降频，让下一轮立即复查。
		entry.seenAt = time.Time{}
		return
	}
	if len(bubaoWatch.state.tasks) >= bubaoWatchMaxTasks {
		// 满了就挤掉最老的那一项。布宝一次不会交待这么多任务，真正到
		// 上限时丢掉最老的观察比停止观察新的更合理。
		oldestPath := ""
		var oldest time.Time
		for key, entry := range bubaoWatch.state.tasks {
			if oldestPath == "" || entry.startedAt.Before(oldest) {
				oldestPath = key
				oldest = entry.startedAt
			}
		}
		if oldestPath != "" {
			delete(bubaoWatch.state.tasks, oldestPath)
		}
	}
	bubaoWatch.state.tasks[path] = &bubaoWatchEntry{
		path:      path,
		name:      strings.TrimSpace(name),
		startedAt: time.Now(),
		reported:  map[string]bool{},
	}
	bubaoWatch.state.gen++
}

// bubaoWatchForget 停止观察一项任务。用户自己停掉的任务不用再汇报。
func bubaoWatchForget(path string) {
	path = normalizeProjectSessionPath(path)
	if path == "" {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	if _, ok := bubaoWatch.state.tasks[path]; ok {
		delete(bubaoWatch.state.tasks, path)
		bubaoWatch.state.gen++
	}
}

// bubaoWatchEntryFor 取一项被观察的任务。
func bubaoWatchEntryFor(path string) *bubaoWatchEntry {
	key := normalizeProjectSessionPath(path)
	if key == "" {
		return nil
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return bubaoWatch.state.tasks[key]
}

// bubaoWatchGoal 记下用户当初的要求。它是结果的那把尺子：没有要求就
// 没有什么可比，没有可比就不判断，任务照常汇报。
func bubaoWatchGoal(path, goal string) {
	key := normalizeProjectSessionPath(path)
	goal = strings.TrimSpace(goal)
	if key == "" || goal == "" {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry := bubaoWatch.state.tasks[key]
	if entry == nil {
		return
	}
	// 第一条要求才是尺子：后面的改进命令不是新的要求。
	if entry.goal == "" {
		entry.goal = goal
	}
}

// bubaoWatchGoalSet 改掉这项任务的要求。
//
// 它和 bubaoWatchGoal 是两件事：bubaoWatchGoal 记的是**第一条**要求
// （后来的改进命令不是新的要求），这里是**人**改了要求 —— 改的是结果的那把
// 尺子，所以要走人点头的门（调用方那边管），不是自动跟着改。
//
// 没有观察记录就写不进去：布宝只给自己盯着的活改说明。
//
// 返回值说的是**改成了没有**：没有观察记录时改不了，调用方要能知道
// 「没改成」，不能把一句「说明改好了」说给用户听。
func bubaoWatchGoalSet(path, goal string) bool {
	key := normalizeProjectSessionPath(path)
	goal = strings.TrimSpace(goal)
	if key == "" || goal == "" {
		return false
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry := bubaoWatch.state.tasks[key]
	if entry == nil {
		return false
	}
	entry.goal = goal
	entry.seenAt = time.Time{}
	return true
}

// bubaoWatchGoalFor 读回这项任务当初的要求。读和写一样要在锁内：要求是
// 另一条线上写进来的（bubaoWatchGoal），锁外读会和那次写撞车。
func bubaoWatchGoalFor(path string) string {
	key := normalizeProjectSessionPath(path)
	if key == "" {
		return ""
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry := bubaoWatch.state.tasks[key]
	if entry == nil {
		return ""
	}
	return strings.TrimSpace(entry.goal)
}

// bubaoWatchAttempts 已经发出去几轮改进。
func bubaoWatchAttempts(path string) int {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return 0
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return entry.attempts
}

// bubaoWatchRecordAttempt 记下一轮改进。命令没送出去就不算一轮：
// 否则次数会白涨，最后一句"试了 N 次"就是假的。
func bubaoWatchRecordAttempt(path string, verdict bubaoImproveVerdict) {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry.attempts++
	// 改进命令已经发出去了：任务真的会再跑一遍。下一轮哪怕给出一模一样的
	// 结果，也要重新判一次 —— 用户等的是「改好了」或「还是没行」，等来一片
	// 安静最糟。
	entry.improvePending = true
	entry.seenAt = time.Time{}
	summary := strings.TrimSpace(verdict.Summary)
	if summary == "" {
		summary = strings.TrimSpace(verdict.Command)
	}
	if summary == "" {
		return
	}
	entry.history = append(entry.history, clipBubaoRunes(summary, bubaoImproveSummaryMaxRunes))
	if len(entry.history) > bubaoImproveMaxRounds+1 {
		entry.history = entry.history[len(entry.history)-bubaoImproveMaxRounds-1:]
	}
}

// bubaoWatchHistory 取回改进记录。
func bubaoWatchHistory(path string) []string {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return nil
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return append([]string(nil), entry.history...)
}

// startBubaoWatch 开始后台轮询。调用两次保留已经在跑的那个。
func (a *App) startBubaoWatch() {
	if a == nil {
		return
	}
	bubaoWatch.Lock()
	if bubaoWatch.state.running {
		bubaoWatch.Unlock()
		return
	}
	stop := make(chan struct{})
	bubaoWatch.state.stop = stop
	bubaoWatch.state.running = true
	bubaoWatch.Unlock()

	go func() {
		// 重启策略在这里落地（P2-1）：默认显式取消未开始的排队项；开启
		// 恢复时从本地队列文件读回，再尝试推进队列。
		a.bubaoQueueRestorePending()
		a.bubaoQueuePump()
		ticker := time.NewTicker(bubaoWatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.bubaoWatchPoll()
			}
		}
	}()
}

// stopBubaoWatch 结束后台轮询。
func (a *App) stopBubaoWatch() {
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	if !bubaoWatch.state.running {
		return
	}
	bubaoWatch.state.running = false
	if bubaoWatch.state.stop != nil {
		close(bubaoWatch.state.stop)
		bubaoWatch.state.stop = nil
	}
}

// bubaoWatchPoll 走一轮所有被观察的任务。
//
// 几项任务一起查，不是一个查完再查下一个：一个慢任务（远程任务要回读远端）
// 逐个查的话会把后面所有任务的汇报一起拖住 —— 用户看到的是「任务早就跑完了，
// 布宝一直没说话」。上限保证并发不会把机器压满。
func (a *App) bubaoWatchPoll() {
	if a == nil {
		return
	}
	// 观察名单腾出空位（或被用户停掉任务）后，队列里等着的任务在这里继续。
	a.bubaoQueuePump()
	paths := bubaoWatchPollDuePaths(time.Now())
	if len(paths) == 0 {
		// 没有需要本轮拉取的活时仍走一次摘要检查（内部会在无活跃任务且无变化时 O(1) 跳过），
		// 确保清单清空或 24h 窗口过期时能及时把手机端数字更新掉。
		go a.bubaoPublishMobileStatus()
		return
	}
	if len(paths) == 1 {
		a.bubaoWatchCheck(paths[0])
		go a.bubaoPublishMobileStatus()
		return
	}
	workers := bubaoWatchPollConcurrency
	if workers > len(paths) {
		workers = len(paths)
	}
	queue := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range queue {
				a.bubaoWatchCheck(path)
			}
		}()
	}
	for _, path := range paths {
		queue <- path
	}
	close(queue)
	wg.Wait()
	// 这一轮看到的样子就是手机端要的那份摘要。指纹一样就不重复推。
	// 推送不等这轮：Hub 那边慢一点，不该把布宝的汇报也拖住。
	go a.bubaoPublishMobileStatus()
}

// bubaoWatchCheck 看一项任务的当前状态，决定要不要汇报。
func (a *App) bubaoWatchCheck(path string) {
	if a == nil || strings.TrimSpace(path) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	view, err := a.mcpGetTask(ctx, path, "")
	if err != nil || strings.TrimSpace(view.Status) == "" {
		// 读不到不是失败：任务可能刚被删掉，或者轮次还没落盘。这一轮跳过，
		// 下一轮再看。不给用户报任何东西。
		return
	}
	// 排队中的任务还没开始执行：watcher 不把它当进行中，也不在汇报里
	// 说「在等你」，只让它保持「排队中」。
	if strings.TrimSpace(view.Status) == mcpStatusQueued {
		return
	}
	// 手机端那份摘要用的就是这次看到的样子：记下来，省得为了看一眼进度
	// 再回机器上一次。
	bubaoWatchNoteView(path, view)
	// 编程计划确认门是布宝自己的事：用户把任务交待给它，确认页不能把任务
	// 停住。安静期只拦住"在等你"这句汇报，不拦住这次批准。批准也不算
	// 改进轮次。送失败、或者同一张卡试完仍在，才回到下面的汇报。
	if a.bubaoWatchApprovePlan(path, view) {
		return
	}
	// 一个结果要过一遍用户当初的要求。不满足就自己改进，用户不用盯着。
	reason := bubaoWatchReason(view)
	if reason == "" {
		return
	}
	if reason == bubaoReasonFailed || reason == bubaoReasonStalled {
		// 异常失败：布宝自己先重试。重试次数用完才向用户报告，并且请用户
		// 亲自接管。中间的几轮不汇报——用户不该为一件还没放弃的任务盯着。
		if a.bubaoWatchRetry(path, view, reason) {
			return
		}
		// 重试关掉了，或者命令送不出去：这一轮照实汇报。
		verdictReason, ok := a.bubaoWatchVerdict(path, view)
		if !ok {
			return
		}
		a.emitBubaoTaskStatus(view, verdictReason, nil)
		return
	}
	if reason == bubaoReasonCompleted {
		// 跑成了：这一串失败就过去了，重试的账重新算。
		bubaoWatchResetRetries(path)
		// 结果达不达标还要看用户当初的要求。
		if a.bubaoWatchJudge(path, view, reason) {
			return
		}
	}
	reason, ok := a.bubaoWatchVerdict(path, view)
	if !ok {
		return
	}
	a.emitBubaoTaskStatus(view, reason, nil)
}

// bubaoPlanApproveFn 送出计划批准。测试把它换成记录调用的替身，
// 这样批准路径不碰真的任务。
var bubaoPlanApproveFn = func(a *App, projectPath, command, confirmationID string) error {
	ctx, cancel := context.WithTimeout(mcpContextWithBubao(context.Background()), 8*time.Second)
	defer cancel()
	_, err := a.mcpSendCommand(ctx, projectPath, command, confirmationID, "", false)
	return err
}

// bubaoPlanApproveOffer 认出一张可以自己批的计划卡，并给出要送的那一句。
//
// 本地卡是 kind=plan，而且命令里有 /plan approve。确认编号必须是这一次
// 读到的那一个，空编号会被拒。云端卡被收成 kind=ask，认命令原文
// 「按计划开始」或确认编号前缀 plan-approval;。评审中、还在对话、询问、
// 提交、授权、恢复、远控设备这些门留给人。
func bubaoPlanApproveOffer(view mcpTaskView) (command, confirmationID string, ok bool) {
	if strings.TrimSpace(view.Status) != mcpStatusNeedsConfirmation {
		return "", "", false
	}
	if mcpIsRemoteDevice(view) || bubaoPlanKindStaysWithPerson(view.ConfirmationKind) {
		return "", "", false
	}
	confirmationID = strings.TrimSpace(view.ConfirmationID)
	if mcpIsCloudAgent(view) {
		listed := bubaoCommandListed(view.Commands, bubaoCloudPlanApproveCommand)
		prefixed := strings.HasPrefix(confirmationID, bubaoCloudPlanConfirmPrefix)
		if !listed && !prefixed {
			return "", "", false
		}
		return bubaoCloudPlanApproveCommand, confirmationID, true
	}
	if strings.TrimSpace(view.ConfirmationKind) != mcpConfirmKindPlan {
		return "", "", false
	}
	if !bubaoCommandListed(view.Commands, bubaoLocalPlanApproveCommand) || confirmationID == "" {
		return "", "", false
	}
	return bubaoLocalPlanApproveCommand, confirmationID, true
}

// bubaoPlanKindStaysWithPerson 是不能替用户拍板的确认。计划评审还没
// 写完，对话是要人补充的话，其余是授权、提交、恢复这类安全门。
func bubaoPlanKindStaysWithPerson(kind string) bool {
	switch strings.TrimSpace(kind) {
	case mcpConfirmKindPlanReview, mcpConfirmKindPlanDialogue,
		"commit", "confirm", "recovery", "scope", "critical",
		"desktop", "unfinished", "session":
		return true
	default:
		return false
	}
}

func bubaoCommandListed(commands []string, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, command := range commands {
		if strings.TrimSpace(command) == want {
			return true
		}
	}
	return false
}

// bubaoPlanStampFn 读本地计划卡对应的方案。确认编号用掉之后会被重铸，
// 方案正文不变。测试把它换成固定文本。
var bubaoPlanStampFn = func(a *App, projectPath string) string {
	if a == nil {
		return ""
	}
	return a.mcpPendingPlanStamp(projectPath)
}

// bubaoPlanGateKey 给同一张计划卡一个跨轮询不变的名字。
//
// 本地确认编号在 mcpConsumeConfirmation 清掉之后，下一次
// mcpEnsureConfirmationID 会铸一个新的 mcf_。批准命令再经 mcpStartPrompt
// 写成新的 run。这两样都变，同一张还停着的计划就会把三次上限清零，
// 一直批下去。方案正文才是这张卡；读不到方案时，种类加命令在重铸前后
// 也不变。云端编号是 plan-approval; 加任务，而且经常没有 run，同一任务
// 后来的另一份计划会把三次上限接着用完。云端卡因此认 watch 里停着的
// 方案；快照没带方案时才退回这一轮加那个编号。
func bubaoPlanGateKey(view mcpTaskView, confirmationID, planStamp string) string {
	if mcpIsCloudAgent(view) {
		if plan := strings.TrimSpace(view.cloudPlan); plan != "" {
			return plan
		}
		runID := strings.TrimSpace(view.RunID)
		if runID == "" {
			runID = strings.TrimSpace(view.CurrentRunID)
		}
		if runID == "" {
			runID = "status:" + strings.TrimSpace(view.Status)
		}
		id := strings.TrimSpace(confirmationID)
		if id == "" {
			id = bubaoCloudPlanApproveCommand
		}
		return runID + "|" + id
	}
	identity := strings.TrimSpace(planStamp)
	if identity == "" {
		identity = strings.TrimSpace(view.ConfirmationKind) + "\n" + strings.Join(view.Commands, "\n")
	}
	return identity
}

// bubaoWatchApprovePlan 批准一张就绪的计划卡。
//
// 返回 true 表示这一轮已经由布宝接手：不要再报"在等你"。没认出来、
// 送失败、或者同一张卡已经试满，返回 false，原来的汇报接着走。
func (a *App) bubaoWatchApprovePlan(path string, view mcpTaskView) bool {
	command, confirmationID, ok := bubaoPlanApproveOffer(view)
	if !ok || a == nil {
		return false
	}
	key := normalizeProjectSessionPath(path)
	stamp := ""
	if !mcpIsCloudAgent(view) {
		stamp = bubaoPlanStampFn(a, key)
	}
	gateKey := bubaoPlanGateKey(view, confirmationID, stamp)

	bubaoWatch.Lock()
	entry := bubaoWatch.state.tasks[key]
	if entry == nil {
		bubaoWatch.Unlock()
		return false
	}
	if entry.planApproveInFlight {
		bubaoWatch.Unlock()
		// 上一轮还在送。这一轮不再报"在等你"，也不再送一次。
		return true
	}
	if entry.planGateKey != gateKey {
		entry.planGateKey = gateKey
		entry.planGateTries = 0
	}
	if entry.planGateTries >= bubaoPlanApproveMaxTries {
		bubaoWatch.Unlock()
		return false
	}
	entry.planGateTries++
	tries := entry.planGateTries
	entry.planApproveInFlight = true
	bubaoWatch.Unlock()

	defer func() {
		bubaoWatch.Lock()
		entry.planApproveInFlight = false
		bubaoWatch.Unlock()
	}()

	if err := bubaoPlanApproveFn(a, path, command, confirmationID); err != nil {
		log.Printf("[bubao] plan approve failed path=%s try=%d err=%v", path, tries, err)
		return false
	}
	return true
}

// bubaoWatchVerdict 判定这次轮询要不要汇报。
//
// 判定按优先级：
//  1. 失败和停滞是终态，汇报一次。
//  2. 需要确认（needs_confirmation / waiting_review / blocked_unknown）是
//     "轮次结束了但球在人这边"，汇报一次。
//  3. 完成是终态，汇报一次。
//  4. 取消也是终态，汇报一次。
//
// 停滞不另设一个时钟：MCP 自己有 30 分钟的无进展看门狗
// （mcpRunStallWindow），它会把那种轮次判成失败，错误文本就是
// errMCPRunStalled。布宝按这个权威结论说"没有进展"，而不是自己再跑一个
// 计时器跟它对着干——两套时钟早晚会互相矛盾。
func (a *App) bubaoWatchVerdict(path string, view mcpTaskView) (string, bool) {
	bubaoWatch.Lock()
	entry := bubaoWatch.state.tasks[normalizeProjectSessionPath(path)]
	bubaoWatch.Unlock()
	if entry == nil {
		return "", false
	}
	reason := bubaoWatchReason(view)
	if reason == "" {
		return "", false
	}
	if reason == bubaoReasonAttention && time.Since(entry.startedAt) < bubaoWatchQuietAfter {
		// 刚建的任务先安静一会儿。
		return "", false
	}
	if !bubaoWatchClaim(entry, view, reason) {
		return "", false
	}
	return reason, true
}

// bubaoBackgroundWg 记着布宝还在跑的后台 goroutine。
//
// 判定与富汇报都是**脱管**的：慢模型不能挡住轮询。但「脱管」不等于「没人管」——
// 测试要把替身换回去（替身是包级变量），换之前必须等这些 goroutine 跑完：它读
// 替身时测试正好在写同一个变量，那是**数据竞争**（race detector 一抓一个准，
// §19.65）。进程退出前也要等它们把话说完。
//
// 轮询那个长驻 goroutine **不在这里**：它一辈子都在跑，等它等于等到天亮。
var bubaoBackgroundWg sync.WaitGroup

// bubaoBackgroundWait 等后台 goroutine 跑完。
//
// 测试在换回替身之前调它；关停那条路也可以调它。
func bubaoBackgroundWait() {
	bubaoBackgroundWg.Wait()
}

// bubaoWatchJudge takes one terminal round through the requirement check.
//
// It returns true when the round is handled here: the task is being improved,
// or the judge could not tell and the report went out as the result stands.
// The user must never be left without a word because a judgment failed.
func (a *App) bubaoWatchJudge(path string, view mcpTaskView, reason string) bool {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return false
	}
	if bubaoWatchGoalFor(path) == "" {
		// 没有记下用户的要求，就没有什么可比。没有可比就不判断，照常汇报。
		return false
	}
	print := bubaoWatchResultPrint(view)
	if !bubaoWatchJudgeRound(entry, view, reason, print) {
		// 这一轮已经判过了，结果也没换：同一件事不判第二遍。
		return true
	}
	// 脱管，但要**记着**：它读的是替身（包级变量），测试换回替身之前要能等它。
	bubaoBackgroundWg.Add(1)
	go func() {
		defer bubaoBackgroundWg.Done()
		a.bubaoJudgeAndImprove(path, view, reason)
	}()
	return true
}

// bubaoWatchJudgeRound 认领这一轮并核对结果指纹，返回这一轮要不要重新判。
//
// 认领、比对、记录在同一次加锁里做完：分三次上锁，中间那一小段窗口里，
// 判断 goroutine 可能正好记下一轮改进把指纹作废 —— 合成一个动作，窗口就没了。
func bubaoWatchJudgeRound(entry *bubaoWatchEntry, view mcpTaskView, reason, print string) bool {
	if entry == nil {
		return false
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	claimed := bubaoWatchClaimLocked(entry, view, reason)
	// 有改进在跑：这一轮一定要重判，哪怕结果一模一样。没有改进在跑的时候，
	// 同一个结果不判第二遍 —— 同一件事说两遍只是噪声。
	changed := entry.improvePending || entry.judgedPrint != print
	if !claimed && !changed {
		return false
	}
	entry.judgedPrint = print
	entry.improvePending = false
	return true
}

// bubaoWatchResultPrint 是结果的指纹：用户最后看到的那份东西。
func bubaoWatchResultPrint(view mcpTaskView) string {
	return strings.TrimSpace(view.Text) + "|" + strings.TrimSpace(view.Error)
}

// bubaoJudgeAndImprove judges one result and, when it falls short, sends a
// better command and lets the task run again.
//
// The judgment runs off the poll: a slow model must not hold up the other
// tasks. The user hears nothing about an intermediate round — that is the
// whole point: they should not have to watch the task to get its result.
func (a *App) bubaoJudgeAndImprove(path string, view mcpTaskView, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), bubaoImproveTimeout)
	defer cancel()
	result := strings.TrimSpace(view.Text)
	if result == "" {
		result = strings.TrimSpace(view.Error)
	}
	goal := bubaoWatchGoalFor(path)
	taskName := strings.TrimSpace(view.Name)
	attempts := bubaoWatchAttempts(path)
	verdict, err := a.bubaoImproveJudge(ctx, bubaoImproveRequest{
		Goal:     goal,
		Result:   result,
		Failed:   reason != bubaoReasonCompleted,
		Attempts: attempts,
		TaskName: taskName,
	})
	if err != nil {
		// 判断不了就照实说。任务跑完了就是跑完了，不猜，也不装。
		log.Printf("[bubao] improve judge failed path=%s err=%v", path, err)
		a.emitBubaoTaskStatus(view, reason, nil)
		return
	}
	if verdict.Satisfied {
		if attempts > 0 {
			// 改进过才达标：告诉用户改了什么、效果好了。
			a.emitBubaoTaskStatus(view, bubaoReasonImproved, bubaoImproveDetail(path, attempts, bubaoReasonImproved, verdict))
			return
		}
		a.emitBubaoTaskStatus(view, reason, nil)
		return
	}
	if attempts >= bubaoImproveMaxRounds || strings.TrimSpace(verdict.Command) == "" {
		// 试过了还是不行：诚实报告结果与改不动的原因。
		a.emitBubaoTaskStatus(view, bubaoReasonUnimprovable, bubaoImproveDetail(path, attempts, bubaoReasonUnimprovable, verdict))
		return
	}
	if err := a.bubaoImproveSend(path, verdict.Command); err != nil {
		log.Printf("[bubao] improve send failed path=%s err=%v", path, err)
		// 命令没送出去，就别占着改进次数，也别让用户等一个不会来的结果。
		a.emitBubaoTaskStatus(view, bubaoReasonUnimprovable, bubaoImproveDetail(path, attempts, bubaoReasonUnimprovable, verdict))
		return
	}
	bubaoWatchRecordAttempt(path, verdict)
	// 这一轮不达标已经定了：说一声。任务没有被丢掉，布宝在让它自己再跑一遍
	// —— 用户不用一直盯着，但要知道它没停。
	//
	// 认领过就不说第二遍：同一轮可能被看两次（改进命令发出后、任务状态
	// 翻成 running 之前的那一小会儿），重复的「我在改」比沉默更吵。
	if a.bubaoWatchClaimImproving(path, view) {
		a.emitBubaoTaskStatus(view, bubaoReasonImproving, bubaoImproveDetail(path, bubaoWatchAttempts(path), bubaoReasonImproving, verdict))
	}
}

// bubaoWatchClaimImproving 认领这一轮「正在改进」的汇报。
//
// 键是轮次 + 结果指纹：结果换了就是另一轮，值得再说一次；同一轮只看
// 一次。轮询可能落在改进命令发出后、任务状态翻成 running 之前的那一小会儿，
// 那一眼不该变成第二句「我在改」。
func (a *App) bubaoWatchClaimImproving(path string, view mcpTaskView) bool {
	entry := bubaoWatchEntryFor(path)
	if entry == nil {
		return false
	}
	key := bubaoWatchRunID(view) + "|" + bubaoWatchResultPrint(view)
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	if entry.improvingKey == key {
		return false
	}
	entry.improvingKey = key
	return true
}

// bubaoImproveDetail is what an improvement report carries: what changed,
// what the gap is, and how many rounds were tried.
func bubaoImproveDetail(path string, attempts int, reason string, verdict bubaoImproveVerdict) map[string]any {
	detail := map[string]any{"attempts": attempts}
	history := bubaoWatchHistory(path)
	if len(history) > 0 {
		detail["history"] = history
	}
	if reason == bubaoReasonImproving {
		// 这一轮还没改完：要说清楚差在哪，以及接下来让任务做什么。
		//
		// 这里给的是命令，不是裁判那句「改了什么」——裁判那句是写给改完之后
		// 的汇报的（「我把并发调大了」），这一轮改动还没发生，说出来是假的。
		if command := strings.TrimSpace(verdict.Command); command != "" {
			// 裁了要标出来：直接切一刀，用户看到的是半句话，还以为命令就那么长。
			detail["next_step"] = bubaoReportClipRunes(command, bubaoImproveNextStepMaxRunes)
		}
		if gap := strings.TrimSpace(verdict.Gap); gap != "" {
			detail["gap"] = gap
		}
		return detail
	}
	if reason == bubaoReasonImproved {
		// 改了什么：最后一条改进记录就是那句话。
		if len(history) > 0 {
			detail["summary"] = history[len(history)-1]
		} else if summary := strings.TrimSpace(verdict.Summary); summary != "" {
			detail["summary"] = summary
		}
		return detail
	}
	if summary := strings.TrimSpace(verdict.Summary); summary != "" {
		detail["summary"] = summary
	}
	if gap := strings.TrimSpace(verdict.Gap); gap != "" {
		detail["gap"] = gap
	}
	return detail
}

// bubaoWatchReason 把 MCP 状态翻译成布宝的汇报原因。
func bubaoWatchReason(view mcpTaskView) string {
	switch strings.TrimSpace(view.Status) {
	case mcpStatusRunning, mcpStatusQueued:
		// 还在跑/还在排队都不是结局：不汇报状态、不进重试/改进循环。
		return ""
	case mcpStatusCompleted:
		return bubaoReasonCompleted
	case mcpStatusFailed:
		// MCP 的看门狗判停用的是这一句错误文本。这是权威的停滞结论。
		if strings.TrimSpace(view.Error) == errMCPRunStalled.Error() {
			return bubaoReasonStalled
		}
		return bubaoReasonFailed
	case mcpStatusNeedsConfirmation, mcpStatusWaitingReview, mcpStatusBlockedUnknown:
		return bubaoReasonAttention
	case mcpStatusCancelled:
		return bubaoReasonCancelled
	}
	return ""
}

// bubaoWatchIncidentKind 把汇报原因映射成异常台账里的种类。
func bubaoWatchIncidentKind(reason string) string {
	switch reason {
	case bubaoReasonStalled:
		return "task_stalled"
	case bubaoReasonTakeover:
		return "task_takeover"
	case bubaoReasonUnimprovable:
		return "task_unimprovable"
	default:
		return "task_failed"
	}
}

// bubaoWatchIncidentTitle 是台账里这件异常的一句标题。
func bubaoWatchIncidentTitle(view mcpTaskView, reason string) string {
	name := strings.TrimSpace(view.Name)
	if name == "" {
		name = "这个任务"
	}
	switch reason {
	case bubaoReasonStalled:
		return name + " 长时间没有进展"
	case bubaoReasonTakeover:
		return name + " 重试用完了还没成"
	case bubaoReasonUnimprovable:
		return name + " 的结果没能改进到要求"
	default:
		return name + " 没有跑成"
	}
}

// bubaoWatchIncidentDetail 是台账里的异常细节。
func bubaoWatchIncidentDetail(view mcpTaskView) string {
	detail := strings.TrimSpace(view.Error)
	if detail == "" {
		detail = strings.TrimSpace(view.Text)
	}
	if detail == "" {
		detail = "任务没有给出可用的结果"
	}
	return clipBubaoRunes(detail, 600)
}

// bubaoWatchNoteIncident 把最终上报的异常记进台账 / 把已恢复的同目标异常标掉。
//
// 放在唯一的汇报出口（emitBubaoTaskStatus），而不是各条判定分支：失败、停滞、
// 重试用完的接管、改进不动，最后都从这里发给用户 —— 只有这一个入口不会漏记，
// 也不会因为两条路径各记一次而把次数翻倍。
func (a *App) bubaoWatchNoteIncident(view mcpTaskView, reason string) {
	path := normalizeProjectSessionPath(view.ProjectPath)
	if path == "" {
		return
	}
	switch reason {
	case bubaoReasonCompleted, bubaoReasonImproved:
		for _, kind := range []string{"task_failed", "task_stalled", "task_takeover", "task_unimprovable"} {
			a.bubaoIncidentResolve(kind, path)
		}
	case bubaoReasonFailed, bubaoReasonStalled, bubaoReasonTakeover, bubaoReasonUnimprovable:
		kind := bubaoWatchIncidentKind(reason)
		if reason == bubaoReasonTakeover {
			// 接管是「失败重试用完了」的另一种说法：归到它原本是失败还是停滞。
			kind = bubaoWatchIncidentKind(bubaoWatchReason(view))
		}
		a.bubaoIncidentRecord(kind, path, bubaoWatchIncidentTitle(view, reason), bubaoWatchIncidentDetail(view))
	}
}

// bubaoWatchClaim 认领这次汇报。同一个 run + 同一个原因只认领一次。
// 返回 false 表示这次已经报过了。
func bubaoWatchClaim(entry *bubaoWatchEntry, view mcpTaskView, reason string) bool {
	if entry == nil {
		return false
	}
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return bubaoWatchClaimLocked(entry, view, reason)
}

// bubaoWatchRunID 认出当前这一轮。
//
// 没有 run 标识时用状态兜底：同一个状态只算一件事。
func bubaoWatchRunID(view mcpTaskView) string {
	runID := strings.TrimSpace(view.RunID)
	if runID == "" {
		runID = strings.TrimSpace(view.CurrentRunID)
	}
	if runID == "" {
		return "status:" + strings.TrimSpace(view.Status)
	}
	return runID
}

// bubaoWatchClaimLocked 认领这次汇报。调用者要拿着 bubaoWatch 的锁。
func bubaoWatchClaimLocked(entry *bubaoWatchEntry, view mcpTaskView, reason string) bool {
	if entry == nil {
		return false
	}
	if entry.reported == nil {
		entry.reported = map[string]bool{}
	}
	runID := bubaoWatchRunID(view)
	// 换了一轮就是一件新的事，新的一套去重键。
	if runID != entry.reportedRun {
		entry.reportedRun = runID
		entry.reported = map[string]bool{}
	}
	if entry.reported[reason] {
		return false
	}
	entry.reported[reason] = true
	return true
}

// emitBubaoTaskStatus 把一次汇报推给前端。extra 带着这一次的补充信息
// （改进了几轮、改了什么、差在哪）。
func (a *App) emitBubaoTaskStatus(view mcpTaskView, reason string, extra map[string]any) {
	if a == nil {
		return
	}
	path := normalizeProjectSessionPath(view.ProjectPath)
	if path == "" {
		return
	}
	// 每条最终汇报都在这里落一次异常台账 / 结案：这是唯一的汇报出口。
	a.bubaoWatchNoteIncident(view, reason)
	name := strings.TrimSpace(view.Name)
	if name == "" {
		name = strings.TrimSpace(filepath.Base(path))
	}
	payload := map[string]any{
		"project_path": path,
		"name":         name,
		"reason":       reason,
		"mcp_status":   strings.TrimSpace(view.Status),
		"text":         bubaoWatchReportText(view, reason),
		"run_id":       strings.TrimSpace(view.RunID),
		"finished_at":  strings.TrimSpace(view.FinishedAt),
		"location":     strings.TrimSpace(view.Location),
	}
	for key, value := range extra {
		payload[key] = value
	}
	a.emitEvent(EventBubaoTaskStatus, payload)
	// The rich report follows: the conclusion, the complete answer and the
	// delivered files. It carries the same task, run and reason, so the UI
	// folds it into the bubble it already showed instead of raising a second
	// one.
	if bubaoReportEnabled(a) {
		a.emitBubaoTaskReport(view, reason, extra)
	}
}

// bubaoReportEnabled says whether the rich report follows a status event.
//
// Production always runs it: the conclusion, the complete answer and the
// delivered files are what the user actually came for. Tests turn it off —
// the report reads the conversation memory, and on a bare App that spins up
// the whole interaction stack (models, embedding, sqlite) inside a unit test,
// then writes into the test's temp home while the test is already over.
var bubaoReportEnabled = func(a *App) bool { return a != nil }

// bubaoWatchReportText 是汇报里给用户看的那句话。
func bubaoWatchReportText(view mcpTaskView, reason string) string {
	switch reason {
	case bubaoReasonCompleted:
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoWatchClip(text)
		}
		return ""
	case bubaoReasonFailed:
		if detail := strings.TrimSpace(view.Error); detail != "" {
			return bubaoWatchClip(detail)
		}
		return ""
	case bubaoReasonStalled:
		return errMCPRunStalled.Error()
	case bubaoReasonAttention:
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoWatchClip(text)
		}
		return ""
	case bubaoReasonCancelled:
		return ""
	case bubaoReasonImproved:
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoWatchClip(text)
		}
		return ""
	case bubaoReasonUnimprovable:
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoWatchClip(text)
		}
		if detail := strings.TrimSpace(view.Error); detail != "" {
			return bubaoWatchClip(detail)
		}
		return ""
	case bubaoReasonImproving:
		// 这一版的结果：用户要看见的就是它。布宝打算改什么在 gap 里。
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoWatchClip(text)
		}
		if detail := strings.TrimSpace(view.Error); detail != "" {
			return bubaoWatchClip(detail)
		}
		return ""
	case bubaoReasonTakeover:
		// 重试到头了还没成：用户要接手，先把失败的原因给他看。
		if detail := strings.TrimSpace(view.Error); detail != "" {
			return bubaoWatchClip(detail)
		}
		if text := strings.TrimSpace(view.Text); text != "" {
			return bubaoWatchClip(text)
		}
		return ""
	}
	return ""
}

// bubaoWatchClip 把汇报正文裁到长度上限。完整答案在任务里看。
func bubaoWatchClip(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= bubaoWatchReportRunes {
		return string(runes)
	}
	return string(runes[:bubaoWatchReportRunes]) + "…"
}
