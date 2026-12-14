package guiapp

// 布宝的后台 goroutine 要**有人管**（§19.65）。
//
// 判定与富汇报是脱管的（慢模型不能挡住轮询），但「脱管」不等于「没人管」：它们读
// 的是包级替身，测试换回替身时必须等它们跑完 —— 那就是**数据竞争**（race detector
// 一抓一个准：测试在写替身，判定 goroutine 同时在读它）。
//
// 这一条钉的是「等得到」：判定还卡在替身里时去等，不该立刻回来。

import (
	"sync"
	"testing"
	"time"
)

func TestBubaoBackgroundWaitWaitsForTheJudgment(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/background-wait"
	registerBubaoTask(t, app, path, "要等的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	// 用例失败时也要把判定放出来：它卡在替身里的话，这个 goroutine 会一直挂着。
	t.Cleanup(releaseFn)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			close(entered)
			<-release
			return bubaoImproveVerdict{Satisfied: true}, nil
		},
		func(p, command string) error { return nil })

	app.bubaoWatchCheck(path)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never started the judgment")
	}

	// 判定还卡在替身里：这时去等，不该立刻回来。
	done := make(chan struct{})
	go func() {
		bubaoBackgroundWait()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("the wait returned while the judgment was still running")
	case <-time.After(200 * time.Millisecond):
	}

	releaseFn()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait never returned after the judgment finished")
	}
}
