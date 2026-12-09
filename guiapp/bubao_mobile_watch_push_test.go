package guiapp

import (
	"sync"
	"testing"
	"time"
)

// watcher 走一轮 → 手机端那份摘要就该更新一次。
//
// 之前那几条用例钉的是「推送本身」（指纹不变就不推、载荷带件数、没连 Hub
// 时安静）；这一条钉的是**接线**：watcher 的三条路径（没在盯的活 / 一件 /
// 多件）都得推。
//
// 接线断了 —— 哪条 `go a.bubaoPublishMobileStatus()` 被删了 —— 手机端就
// 静悄悄不更新了，而上面那些用例照样全绿。

// bubaoPushCollector 数推送次数，留住最近一份载荷。
type bubaoPushCollector struct {
	mu       sync.Mutex
	payloads []map[string]any
}

func (c *bubaoPushCollector) send(client *RemoteHubClient, payload map[string]any) error {
	c.mu.Lock()
	c.payloads = append(c.payloads, payload)
	c.mu.Unlock()
	return nil
}

func (c *bubaoPushCollector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.payloads)
}

func (c *bubaoPushCollector) last() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.payloads) == 0 {
		return nil
	}
	return c.payloads[len(c.payloads)-1]
}

// waitBubaoPushCount 等异步推送落定 —— 推送是 `go` 出去的，不能只看一眼。
func waitBubaoPushCount(t *testing.T, collector *bubaoPushCollector, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if collector.count() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pushes = %d, want %d", collector.count(), want)
}

// resetBubaoMobileFingerprint 让每一条用例都从「还没推过」开始。
func resetBubaoMobileFingerprint(t *testing.T) {
	t.Helper()
	clear := func() {
		bubaoMobilePublish.Lock()
		bubaoMobilePublish.fingerprint = ""
		bubaoMobilePublish.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

// watcher 走一轮，那份摘要就得到手机上；没变的一轮不重复吵 Hub。
func TestBubaoWatchPollPushesTheBoardToTheHub(t *testing.T) {
	resetBubaoWatch(t)
	resetBubaoMobileFingerprint(t)

	collector := &bubaoPushCollector{}
	original := bubaoSendMobileStatusFn
	bubaoSendMobileStatusFn = collector.send
	t.Cleanup(func() { bubaoSendMobileStatusFn = original })

	app := &App{remoteSessions: &RemoteSessionManager{hubClient: &RemoteHubClient{}}}
	bubaoWatchTask("D:/tasks/one", "一件活")
	bubaoWatchNoteView("D:/tasks/one", mcpTaskView{Status: mcpStatusRunning})

	// 一件在盯的活：走一轮就该推一次。
	app.bubaoWatchPoll()
	waitBubaoPushCount(t, collector, 1)
	if collector.last()["running"] != 1 {
		t.Fatalf("payload = %+v, want one running task", collector.last())
	}

	// 没变的一轮不该再推：watcher 每 10 秒走一轮，不能每轮都吵 Hub 一次。
	app.bubaoWatchPoll()
	// Give the async push room to show up: a late duplicate must still fail
	// this test, not slip through between two reads.
	time.Sleep(1 * time.Second)
	if collector.count() != 1 {
		t.Fatalf("pushes = %d, want the unchanged board skipped", collector.count())
	}

	// 多了一件在跑的：推的内容要跟着变。
	bubaoWatchTask("D:/tasks/two", "另一件活")
	bubaoWatchNoteView("D:/tasks/two", mcpTaskView{Status: mcpStatusRunning})
	app.bubaoWatchPoll()
	waitBubaoPushCount(t, collector, 2)
	if collector.last()["running"] != 2 {
		t.Fatalf("payload = %+v, want two running tasks", collector.last())
	}

	// 都没有了：手机端那份得从「2 件在跑」变成「没有在跑」——
	// 留着过期数字比说「没有」更坏。
	resetBubaoWatch(t)
	app.bubaoWatchPoll()
	waitBubaoPushCount(t, collector, 3)
	if collector.last()["running"] != 0 {
		t.Fatalf("payload = %+v, want no running task left", collector.last())
	}
}
