package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// 布宝的板面摘要 —— 手机上看的那一份。
//
// 手机端只有一个问题要答：「布宝现在在跑什么」。所以这份快照只说三件事：
// 在跑几件、等人几件、结束了几件；每件再带一句话的阶段。
//
// 它是只读的：手机上看得到、点得进云端会话，但手机不能在这里插需求、
// 不能停任务 —— 那是桌面端的活（计划 §3 第四批：M5 只读）。
//
// 数据源是布宝自己的观察名单（watcher 看到的样子），不是前端板面：
// watcher 在后端，工作台盖子关着也要能报 —— 手机端的摘要同样不能因为
// 盖子关着就停更。

const (
	// bubaoMobileStatusMaxTasks 是快照里最多带几件活。
	bubaoMobileStatusMaxTasks = 20
	// bubaoMobileCatalogLimit 是读任务清单时取几行（阶段名从那里来）。
	bubaoMobileCatalogLimit = 200
	// bubaoMobileSettledWindow 是「已结束」还算数的时长。观察名单不会自动
	// 清掉跑完的活，一天前跑完的那件不该还占着手机上的一个数字。
	bubaoMobileSettledWindow = 24 * time.Hour
)

// BubaoMobileTask 是快照里的一件活。
type BubaoMobileTask struct {
	// Key 是这件活的稳定身份（任务目录，或云端键）。
	Key string `json:"key"`
	// Name 是活的名字：用户交待的那件事。
	Name string `json:"name"`
	// Bucket 是它落在哪一段：running / waiting / settled。
	Bucket string `json:"bucket"`
	// Status 是后端的原话（协议词）。界面显示的是人话，手机端自己翻译。
	Status string `json:"status"`
	// Stage 是一句话的阶段（板面上那句 standing）：只有「人能读成地名」的才算。
	Stage string `json:"stage,omitempty"`
	// Location 是这件活跑在哪：local / cloud / remote。
	Location string `json:"location,omitempty"`
	// CloudInstance / CloudTask 指向 Hub 侧那个云端会话；本地活没有这一对，
	// 手机上也就没有会话可跳。
	CloudInstance string `json:"cloud_instance,omitempty"`
	CloudTask     string `json:"cloud_task,omitempty"`
	// UpdatedAt 是这次看到它的时间。
	UpdatedAt string `json:"updated_at,omitempty"`
}

// BubaoMobileStatus 是手机读到的那一份板面摘要。
type BubaoMobileStatus struct {
	Running int `json:"running"`
	Waiting int `json:"waiting"`
	Settled int `json:"settled"`
	// Tasks 是在跑和等人的那些活（已结束的只带最近那几件）。
	Tasks []BubaoMobileTask `json:"tasks"`
	// UpdatedAt 是这份摘要的时间。
	UpdatedAt string `json:"updated_at"`
}

// bubaoMobileBucket 把后端的状态词归到板面的三段里。
//
// 口径跟板面一致：在跑的是在跑，停在人手上的算等人，跑完 / 失败 / 取消的
// 算结束。刚建还没开跑的（idle）算等人 —— 手机上它就是「还没动」。
func bubaoMobileBucket(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case mcpStatusRunning:
		return "running"
	case mcpStatusCompleted, mcpStatusFailed, mcpStatusCancelled:
		return "settled"
	default:
		return "waiting"
	}
}

// bubaoMobileStage 是一句话的阶段。
//
// 规矩跟板面一致：只有「人能读成地名」的阶段才算数。机器 id、路径、状态词
// 都不是地名 —— 手机上显示「D:/work/xxx」或者「running」只会让人更糊涂。
func bubaoMobileStage(phase string) string {
	value := strings.TrimSpace(phase)
	if value == "" {
		return ""
	}
	if strings.ContainsAny(value, `\/\`) {
		return ""
	}
	if len([]rune(value)) > 16 {
		return ""
	}
	if !bubaoMobileHasHan(value) {
		return ""
	}
	switch value {
	case "进行中", "已暂停", "待处理", "需要处理", "已完成", "已取消", "暫停":
		return ""
	}
	folded := strings.ToLower(strings.NewReplacer(" ", "", "\t", "", "-", "", "_", "").Replace(value))
	if bubaoMobileMachineStanding[folded] {
		return ""
	}
	return value
}

// bubaoMobileMachineStanding 是机器词，不是地名。
var bubaoMobileMachineStanding = map[string]bool{
	"running": true, "pending": true, "paused": true, "pause": true, "execute": true,
	"plan": true, "active": true, "processing": true, "implementation": true,
	"review": true, "completed": true, "complete": true, "finished": true,
	"failed": true, "failure": true, "idle": true, "cancelled": true, "canceled": true,
	"success": true, "done": true, "coding": true, "chat": true, "error": true, "blocked": true,
}

// bubaoMobileHasHan 说这句里有没有汉字。阶段名是中文的地名，没有汉字的
// 一律不算。
func bubaoMobileHasHan(value string) bool {
	for _, r := range value {
		if r >= '\u4e00' && r <= '\u9fff' {
			return true
		}
	}
	return false
}

// bubaoMobileCloudTarget 认出一个云端会话：cloud-agent/<实例>/<任务>。
func bubaoMobileCloudTarget(path string) (string, string) {
	parts := strings.Split(strings.ReplaceAll(strings.TrimSpace(path), `\`, "/"), "/")
	if len(parts) != 3 || parts[0] != "cloud-agent" {
		return "", ""
	}
	if strings.TrimSpace(parts[1]) == "" || strings.TrimSpace(parts[2]) == "" {
		return "", ""
	}
	return parts[1], parts[2]
}

// bubaoMobileCatalogStages 是读阶段名的测试钩子。空着就走清单。
// 不能在这里直接写成调用 bubaoMobileStages：那条初始化链会绕回本文件。
var bubaoMobileCatalogStages func(a *App) map[string]string

func bubaoMobileStagesForSnapshot(a *App) map[string]string {
	if bubaoMobileCatalogStages != nil {
		return bubaoMobileCatalogStages(a)
	}
	return a.bubaoMobileStages()
}

// bubaoMobileStages 读任务清单里每一行的阶段名。
//
// 阶段名是板面那句 standing 的来源：同一份清单、同一个 active_workflow，
// 手机上那句「在写代码」和板面上那句是同一件事。
func (a *App) bubaoMobileStages() map[string]string {
	out := map[string]string{}
	if a == nil {
		return out
	}
	for _, row := range a.ListTasks(bubaoMobileCatalogLimit) {
		path := normalizeProjectSessionPath(row.ProjectPath)
		if path == "" {
			continue
		}
		phase := ""
		if row.ActiveWorkflow != nil {
			phase = row.ActiveWorkflow.Phase
		}
		if stage := bubaoMobileStage(phase); stage != "" {
			out[path] = stage
		}
	}
	return out
}

// bubaoMobileRowsNeedStages 说这轮快照会不会用到阶段名。
//
// 观察名单是空的，或者剩下的都是已经过了「最近」窗口的旧活，快照里
// 一件都留不下，阶段名没有地方可贴。
func bubaoMobileRowsNeedStages(rows []bubaoWatchRow) bool {
	for _, row := range rows {
		bucket := bubaoMobileBucket(row.status)
		if bucket == "settled" && !bubaoMobileSettledIsRecent(row) {
			continue
		}
		return true
	}
	return false
}

// bubaoMobileStatusSnapshot 汇总布宝在盯的活。
func (a *App) bubaoMobileStatusSnapshot() BubaoMobileStatus {
	snapshot := BubaoMobileStatus{Tasks: []BubaoMobileTask{}}
	if a == nil {
		return snapshot
	}
	rows := bubaoWatchSnapshot()
	// 阶段名只贴在还要上报的那几件上。没有这样的活就不要读清单。
	var stages map[string]string
	if bubaoMobileRowsNeedStages(rows) {
		stages = bubaoMobileStagesForSnapshot(a)
	}
	now := time.Now().UTC()
	for _, row := range rows {
		bucket := bubaoMobileBucket(row.status)
		if bucket == "settled" && !bubaoMobileSettledIsRecent(row) {
			continue
		}
		task := BubaoMobileTask{
			Key:      row.path,
			Name:     row.name,
			Bucket:   bucket,
			Status:   strings.ToLower(strings.TrimSpace(row.status)),
			Location: row.location,
		}
		if stage := stages[row.path]; stage != "" {
			task.Stage = stage
		}
		if instance, key := bubaoMobileCloudTarget(row.path); instance != "" {
			task.CloudInstance = instance
			task.CloudTask = key
			if task.Location == "" {
				task.Location = "cloud"
			}
		}
		updated := row.changedAt
		if updated.IsZero() {
			updated = row.seenAt
		}
		if !updated.IsZero() {
			task.UpdatedAt = updated.UTC().Format(time.RFC3339)
		}
		switch bucket {
		case "running":
			snapshot.Running++
		case "waiting":
			snapshot.Waiting++
		default:
			snapshot.Settled++
		}
		snapshot.Tasks = append(snapshot.Tasks, task)
	}
	bubaoMobileSortTasks(snapshot.Tasks)
	if len(snapshot.Tasks) > bubaoMobileStatusMaxTasks {
		snapshot.Tasks = snapshot.Tasks[:bubaoMobileStatusMaxTasks]
	}
	snapshot.UpdatedAt = now.Format(time.RFC3339)
	return snapshot
}

// bubaoMobileSettledIsRecent 说这件跑完的活还算不算「最近」。
//
// 观察名单不会自动清掉跑完的活，所以「已结束」这一段要自己收口：一天前
// 跑完的那件不该还占着手机上的一个数字。
func bubaoMobileSettledIsRecent(row bubaoWatchRow) bool {
	if finished := strings.TrimSpace(row.finishedAt); finished != "" {
		if ts, err := time.Parse(time.RFC3339, finished); err == nil {
			return time.Since(ts) <= bubaoMobileSettledWindow
		}
	}
	if !row.startedAt.IsZero() {
		return time.Since(row.startedAt) <= bubaoMobileSettledWindow
	}
	return true
}

// bubaoMobileSortTasks 排板面：在跑的排前面，等人的次之，跑完的最后；
// 同一段里最近动过的排前面。
func bubaoMobileSortTasks(tasks []BubaoMobileTask) {
	rank := map[string]int{"running": 0, "waiting": 1, "settled": 2}
	sort.SliceStable(tasks, func(i, j int) bool {
		li, lj := rank[tasks[i].Bucket], rank[tasks[j].Bucket]
		if li != lj {
			return li < lj
		}
		return tasks[i].UpdatedAt > tasks[j].UpdatedAt
	})
}

// bubaoMobileStatusFingerprint 给这份摘要算一个指纹：内容没变就不重推。
//
// 指纹只看**这件事本身**（谁、在哪一段、什么阶段、跑在哪），不看时钟 ——
// 每 10 秒看一次任务，看的时刻会变，事情不会变。把时钟算进指纹，等于每轮
// 都推一次，那这个指纹就没白做。
func bubaoMobileStatusFingerprint(snapshot BubaoMobileStatus) string {
	fingerprint := struct {
		Running int                          `json:"running"`
		Waiting int                          `json:"waiting"`
		Settled int                          `json:"settled"`
		Tasks   []bubaoMobileFingerprintTask `json:"tasks"`
	}{
		Running: snapshot.Running,
		Waiting: snapshot.Waiting,
		Settled: snapshot.Settled,
	}
	for _, task := range snapshot.Tasks {
		fingerprint.Tasks = append(fingerprint.Tasks, bubaoMobileFingerprintTask{
			Key:      task.Key,
			Name:     task.Name,
			Bucket:   task.Bucket,
			Status:   task.Status,
			Stage:    task.Stage,
			Location: task.Location,
		})
	}
	raw, err := json.Marshal(fingerprint)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// bubaoMobileFingerprintTask 是指纹里的一件活。
type bubaoMobileFingerprintTask struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Bucket   string `json:"bucket"`
	Status   string `json:"status"`
	Stage    string `json:"stage"`
	Location string `json:"location"`
}

// bubaoMobilePublish 记住已经推过的指纹和对应的观察名单版本。
var bubaoMobilePublish = struct {
	sync.Mutex
	fingerprint       string
	lastGen           uint64
	lastTaskCount     int
	lastHasActive     bool
	nextSettledExpiry time.Time
}{}

// bubaoSendMobileStatusFn 是推送的接缝。测试把它换成记录调用的替身，
// 这样推送的路径不用真的连着 Hub。
var bubaoSendMobileStatusFn = func(client *RemoteHubClient, payload map[string]any) error {
	if client == nil {
		return nil
	}
	return client.SendBubaoStatus(payload)
}

// bubaoPublishMobileStatus 把这份摘要推给 Hub。
//
// 没连着 Hub 就跳过：手机端下次拉的时候会拿到更新的那份。
func (a *App) bubaoPublishMobileStatus() {
	a.bubaoPublishMobileStatusWith(false)
}

// bubaoPublishMobileStatusForce 无条件推一次（刚连上 Hub 时用）。
//
// Hub 刚重启时手里是空的，这时候不能拿指纹说「没变就不推」。
func (a *App) bubaoPublishMobileStatusForce() {
	a.bubaoPublishMobileStatusWith(true)
}

func (a *App) bubaoPublishMobileStatusWith(force bool) {
	if a == nil {
		return
	}
	client := a.bubaoHubClient()
	if client == nil {
		return
	}
	now := time.Now()
	gen, taskCount, hasActive, nextExpiry := bubaoWatchSummaryMeta(now)
	if !force && !hasActive {
		bubaoMobilePublish.Lock()
		canSkip := bubaoMobilePublish.fingerprint != "" &&
			!bubaoMobilePublish.lastHasActive &&
			bubaoMobilePublish.lastGen == gen &&
			bubaoMobilePublish.lastTaskCount == taskCount &&
			(bubaoMobilePublish.nextSettledExpiry.IsZero() || now.Before(bubaoMobilePublish.nextSettledExpiry))
		bubaoMobilePublish.Unlock()
		if canSkip {
			return
		}
	}
	snapshot := a.bubaoMobileStatusSnapshot()
	fingerprint := bubaoMobileStatusFingerprint(snapshot)

	// 这把锁要圈住写：两次推送不能交叉，否则后到的那份可能反而是旧的
	// （旧内容后落地，Hub 里存的就是旧的那份）。写卡住时所有推送都等着，
	// 这是拿「不交叉」换「不堵」—— 前者会让手机上出现倒着的进度。
	bubaoMobilePublish.Lock()
	defer bubaoMobilePublish.Unlock()
	if !force && bubaoMobilePublish.fingerprint == fingerprint {
		// 指纹一样就不重复推：watcher 每 10 秒走一轮，不该每轮都吵 Hub 一次。
		bubaoMobilePublish.lastGen = gen
		bubaoMobilePublish.lastTaskCount = taskCount
		bubaoMobilePublish.lastHasActive = hasActive
		bubaoMobilePublish.nextSettledExpiry = nextExpiry
		return
	}
	payload := map[string]any{
		"running":    snapshot.Running,
		"waiting":    snapshot.Waiting,
		"settled":    snapshot.Settled,
		"tasks":      snapshot.Tasks,
		"updated_at": snapshot.UpdatedAt,
	}
	// 这条推送是「发了就算」：Hub 收下了没有、桌面端不知道（帧没有回执，
	// 桌面端不等）。Hub 那边解析失败会回一帧错给桌面端，但桌面端不看。
	// 桌面端推出去的形状由 Hub 的 wire 用例钉着（hub/internal/httpapi/
	// mobile_bubao_status_wire_test.go），所以解析失败只可能是 Hub 自己坏了。
	if err := bubaoSendMobileStatusFn(client, payload); err != nil {
		if errors.Is(err, errHubNotConnected) {
			// 没连着 Hub：手机端下次拉的时候会拿到更新的那份。
			// 但**不能**把指纹记成「推过了」—— 记了，下一轮就以为没变、
			// 不再推，那份板面就再也出不去（重连时的强制补推只是兜底，
			// 不是主路）。安静地留着，下一轮再推。
			return
		}
		log.Printf("[bubao] push mobile status failed: %v", err)
		return
	}
	bubaoMobilePublish.fingerprint = fingerprint
	bubaoMobilePublish.lastGen = gen
	bubaoMobilePublish.lastTaskCount = taskCount
	bubaoMobilePublish.lastHasActive = hasActive
	bubaoMobilePublish.nextSettledExpiry = nextExpiry
}

// bubaoHubClient 取桌面端连着 Hub 的那个客户端。
func (a *App) bubaoHubClient() *RemoteHubClient {
	if a == nil || a.remoteSessions == nil {
		return nil
	}
	return a.remoteSessions.hubClient
}
