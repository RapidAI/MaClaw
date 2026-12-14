package guiapp

import (
	"encoding/json"
	"testing"
	"time"
)

// 手机端那份摘要的规矩：口径跟板面一致，只有「人能读成地名」的阶段算数，
// 没变过的东西不重复推。

func TestBubaoMobileBucketMatchesTheBoardSections(t *testing.T) {
	cases := map[string]string{
		mcpStatusRunning:           "running",
		mcpStatusNeedsConfirmation: "waiting",
		mcpStatusCompleted:         "settled",
		mcpStatusFailed:            "settled",
		mcpStatusCancelled:         "settled",
		mcpStatusIdle:              "waiting",
		"":                         "waiting",
	}
	for status, want := range cases {
		if got := bubaoMobileBucket(status); got != want {
			t.Fatalf("bucket(%q) = %q, want %q", status, got, want)
		}
	}
}

func TestBubaoMobileStageOnlyTakesPlaceNames(t *testing.T) {
	if got := bubaoMobileStage("代码执行"); got != "代码执行" {
		t.Fatalf("stage = %q, want the place name", got)
	}
	// 路径、机器词、状态词都不是地名。
	for _, phase := range []string{"D:/work/abc", "running", "进行中", "待处理", "implementation", ""} {
		if got := bubaoMobileStage(phase); got != "" {
			t.Fatalf("stage(%q) = %q, want empty", phase, got)
		}
	}
}

func TestBubaoMobileStatusSnapshotCountsAndRows(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}

	bubaoWatchTask("D:/tasks/run", "跑着的活")
	bubaoWatchNoteView("D:/tasks/run", mcpTaskView{Status: mcpStatusRunning, Location: "local"})
	bubaoWatchTask("D:/tasks/wait", "等确认的活")
	bubaoWatchNoteView("D:/tasks/wait", mcpTaskView{Status: mcpStatusNeedsConfirmation})
	bubaoWatchTask("D:/tasks/done", "跑完的活")
	bubaoWatchNoteView("D:/tasks/done", mcpTaskView{Status: mcpStatusCompleted, FinishedAt: time.Now().UTC().Format(time.RFC3339)})

	snapshot := app.bubaoMobileStatusSnapshot()
	if snapshot.Running != 1 || snapshot.Waiting != 1 || snapshot.Settled != 1 {
		t.Fatalf("counts = %+v, want one of each", snapshot)
	}
	if len(snapshot.Tasks) != 3 {
		t.Fatalf("tasks = %d, want 3", len(snapshot.Tasks))
	}
	if snapshot.Tasks[0].Bucket != "running" || snapshot.Tasks[0].Name != "跑着的活" {
		t.Fatalf("first task = %+v, want the running one", snapshot.Tasks[0])
	}
	if snapshot.Tasks[0].UpdatedAt == "" {
		t.Fatal("a task must say when it was last seen")
	}
}

func TestBubaoMobileStatusSkipsTheCatalogWhenNothingIsWatched(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}
	reads := 0
	original := bubaoMobileCatalogStages
	bubaoMobileCatalogStages = func(a *App) map[string]string {
		reads++
		// 观察名单在 Windows 上把斜杠收成反斜杠，两种写法都给阶段名。
		return map[string]string{
			"D:/tasks/run": "代码执行",
			`D:\tasks\run`: "代码执行",
		}
	}
	t.Cleanup(func() { bubaoMobileCatalogStages = original })

	snapshot := app.bubaoMobileStatusSnapshot()
	if reads != 0 {
		t.Fatalf("catalog reads = %d, want none while the watch list is empty", reads)
	}
	if snapshot.Running != 0 || len(snapshot.Tasks) != 0 {
		t.Fatalf("snapshot = %+v, want an empty board", snapshot)
	}

	bubaoWatchTask("D:/tasks/old", "很久以前跑完的活")
	bubaoWatchNoteView("D:/tasks/old", mcpTaskView{
		Status:     mcpStatusCompleted,
		FinishedAt: time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339),
	})
	snapshot = app.bubaoMobileStatusSnapshot()
	if reads != 0 {
		t.Fatalf("catalog reads = %d, want none while only an old finished task remains", reads)
	}
	if len(snapshot.Tasks) != 0 {
		t.Fatalf("snapshot = %+v, want the old finished task dropped", snapshot)
	}

	bubaoWatchTask("D:/tasks/run", "跑着的活")
	bubaoWatchNoteView("D:/tasks/run", mcpTaskView{Status: mcpStatusRunning, Location: "local"})
	snapshot = app.bubaoMobileStatusSnapshot()
	if reads != 1 {
		t.Fatalf("catalog reads = %d, want one once a live task is watched", reads)
	}
	if snapshot.Running != 1 || snapshot.Tasks[0].Stage != "代码执行" {
		t.Fatalf("snapshot = %+v, want the running task and its stage", snapshot)
	}
}

func TestBubaoMobileStatusDropsOldSettledTasks(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}

	bubaoWatchTask("D:/tasks/old", "很久以前跑完的活")
	bubaoWatchNoteView("D:/tasks/old", mcpTaskView{
		Status:     mcpStatusCompleted,
		FinishedAt: time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339),
	})

	snapshot := app.bubaoMobileStatusSnapshot()
	if snapshot.Settled != 0 || len(snapshot.Tasks) != 0 {
		t.Fatalf("snapshot = %+v, want the old finished task dropped", snapshot)
	}
}

func TestBubaoMobileStatusFingerprintIgnoresTheClock(t *testing.T) {
	base := BubaoMobileStatus{
		Running: 1,
		Tasks: []BubaoMobileTask{
			{Key: "D:/a", Name: "一件活", Bucket: "running", Status: "running", UpdatedAt: "2026-12-09T08:30:00Z"},
		},
	}
	later := BubaoMobileStatus{
		Running: 1,
		Tasks: []BubaoMobileTask{
			{Key: "D:/a", Name: "一件活", Bucket: "running", Status: "running", UpdatedAt: "2026-12-09T08:40:00Z"},
		},
	}
	if bubaoMobileStatusFingerprint(base) != bubaoMobileStatusFingerprint(later) {
		t.Fatal("the clock alone must not look like a change")
	}
	changed := BubaoMobileStatus{
		Running: 1,
		Tasks: []BubaoMobileTask{
			{Key: "D:/a", Name: "一件活", Bucket: "settled", Status: "completed", UpdatedAt: "2026-12-09T08:30:00Z"},
		},
	}
	if bubaoMobileStatusFingerprint(base) == bubaoMobileStatusFingerprint(changed) {
		t.Fatal("a status change must change the fingerprint")
	}
}

func TestBubaoMobileStatusFindsTheCloudSession(t *testing.T) {
	instance, task := bubaoMobileCloudTarget("cloud-agent/inst-1/task-7")
	if instance != "inst-1" || task != "task-7" {
		t.Fatalf("cloud target = %q/%q, want inst-1/task-7", instance, task)
	}
	if instance, task := bubaoMobileCloudTarget("D:/tasks/local"); instance != "" || task != "" {
		t.Fatalf("a local task must not claim a cloud session, got %q/%q", instance, task)
	}
}

func TestBubaoPublishMobileStatusSkipsAnUnchangedSnapshot(t *testing.T) {
	resetBubaoWatch(t)
	bubaoMobilePublish.Lock()
	bubaoMobilePublish.fingerprint = ""
	bubaoMobilePublish.Unlock()

	calls := 0
	original := bubaoSendMobileStatusFn
	bubaoSendMobileStatusFn = func(client *RemoteHubClient, payload map[string]any) error {
		calls++
		return nil
	}
	t.Cleanup(func() { bubaoSendMobileStatusFn = original })

	app := &App{remoteSessions: &RemoteSessionManager{hubClient: &RemoteHubClient{}}}
	bubaoWatchTask("D:/tasks/one", "一件活")
	bubaoWatchNoteView("D:/tasks/one", mcpTaskView{Status: mcpStatusRunning})

	app.bubaoPublishMobileStatus()
	if calls != 1 {
		t.Fatalf("pushes = %d, want the first one to go out", calls)
	}
	// 同样的内容不该再推：watcher 每 10 秒走一轮。
	app.bubaoPublishMobileStatus()
	if calls != 1 {
		t.Fatalf("pushes = %d, want the unchanged snapshot skipped", calls)
	}
	// 强制推一次（刚连上 Hub）：Hub 手里可能是空的。
	app.bubaoPublishMobileStatusForce()
	if calls != 2 {
		t.Fatalf("pushes = %d, want the forced push", calls)
	}

	// 内容变了要推。
	bubaoWatchNoteView("D:/tasks/one", mcpTaskView{Status: mcpStatusCompleted})
	app.bubaoPublishMobileStatus()
	if calls != 3 {
		t.Fatalf("pushes = %d, want the changed snapshot pushed", calls)
	}
}

func TestBubaoPublishMobileStatusSendsTheBoardCounts(t *testing.T) {
	resetBubaoWatch(t)
	bubaoMobilePublish.Lock()
	bubaoMobilePublish.fingerprint = ""
	bubaoMobilePublish.Unlock()

	var payload map[string]any
	original := bubaoSendMobileStatusFn
	bubaoSendMobileStatusFn = func(client *RemoteHubClient, sent map[string]any) error {
		payload = sent
		return nil
	}
	t.Cleanup(func() { bubaoSendMobileStatusFn = original })

	app := &App{remoteSessions: &RemoteSessionManager{hubClient: &RemoteHubClient{}}}
	bubaoWatchTask("D:/tasks/one", "一件活")
	bubaoWatchNoteView("D:/tasks/one", mcpTaskView{Status: mcpStatusRunning})
	app.bubaoPublishMobileStatus()

	if payload == nil {
		t.Fatal("nothing was pushed")
	}
	if payload["running"] != 1 {
		t.Fatalf("payload = %+v, want one running task", payload)
	}
	raw, err := json.Marshal(payload["tasks"])
	if err != nil {
		t.Fatalf("marshal tasks: %v", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		t.Fatalf("tasks = %s, want the task rows", raw)
	}
}

func TestBubaoPublishMobileStatusWithoutHubIsQuiet(t *testing.T) {
	resetBubaoWatch(t)
	calls := 0
	original := bubaoSendMobileStatusFn
	bubaoSendMobileStatusFn = func(client *RemoteHubClient, payload map[string]any) error {
		calls++
		return nil
	}
	t.Cleanup(func() { bubaoSendMobileStatusFn = original })

	app := &App{}
	app.bubaoPublishMobileStatus()
	if calls != 0 {
		t.Fatalf("pushes = %d, want none without a Hub connection", calls)
	}
}

// 没连着 Hub 时，那份板面**不能**被记成「推过了」：记了，下一轮就以为没变、
// 不再推，那份板面就再也出不去（重连时的强制补推只是兜底，不是主路）。
func TestBubaoPublishMobileStatusKeepsAnUnsentBoardForTheNextRound(t *testing.T) {
	resetBubaoWatch(t)
	resetBubaoMobileFingerprint(t)

	calls := 0
	original := bubaoSendMobileStatusFn
	bubaoSendMobileStatusFn = func(client *RemoteHubClient, payload map[string]any) error {
		calls++
		if calls == 1 {
			// 没连着 Hub：什么都没发出去。
			return errHubNotConnected
		}
		return nil
	}
	t.Cleanup(func() { bubaoSendMobileStatusFn = original })

	app := &App{remoteSessions: &RemoteSessionManager{hubClient: &RemoteHubClient{}}}
	bubaoWatchTask("D:/tasks/one", "一件活")
	bubaoWatchNoteView("D:/tasks/one", mcpTaskView{Status: mcpStatusRunning})

	app.bubaoPublishMobileStatus()
	if calls != 1 {
		t.Fatalf("pushes = %d, want the first attempt", calls)
	}
	// 连接回来了：这份板面还没推出去过，必须再推一次。
	app.bubaoPublishMobileStatus()
	if calls != 2 {
		t.Fatalf("pushes = %d, want the unsent board pushed again", calls)
	}
}
