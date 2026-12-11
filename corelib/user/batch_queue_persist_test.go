package user

import (
	"fmt"
	"testing"
	"time"
)

// 队列要能落盘再读回来。
//
// 快照与恢复是一对：进程退出时队列只剩磁盘上那份，重启后要能把它们放回
// 队列 —— 否则「用户说过但还没抽出结论」的话就此消失（批量抽取是画像的
// 主力采集路径，§2.5；落盘归 guiapp 层，corelib/user 只负责这一对接口）。
func TestBatchQueueSnapshotRoundTrip(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("I prefer to work with microservices architecture")

	snapshot := c.BatchQueueSnapshot()
	if len(snapshot) != 1 {
		t.Fatalf("队列里 %d 条（want 1）", len(snapshot))
	}
	if snapshot[0].Message == "" {
		t.Fatal("快照里那句话是空的")
	}
	if snapshot[0].Timestamp.IsZero() {
		t.Fatal("快照里的时刻是零值")
	}

	// 另一个 collector（= 重启后的进程）把它读回来。
	restored := NewCollector(m)
	restored.RestoreBatchQueue(snapshot)

	again := restored.BatchQueueSnapshot()
	if len(again) != 1 {
		t.Fatalf("恢复后队列里 %d 条（want 1）—— 用户说过的话被弄丢了", len(again))
	}
	if again[0].Message != snapshot[0].Message {
		t.Fatalf("恢复回来的是 %q，want %q", again[0].Message, snapshot[0].Message)
	}
	if !again[0].Timestamp.Equal(snapshot[0].Timestamp) {
		t.Fatalf("恢复回来的时刻是 %v，want %v", again[0].Timestamp, snapshot[0].Timestamp)
	}
}

// 恢复的那份更老，排在前面。
//
// 磁盘上那份是上一个进程留下的，比内存里新到的那些更早 —— 先被抽的是它
// 们（与 restoreBatchQueue 同一口径）。
func TestRestoreBatchQueueKeepsTheOlderOnesFirst(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.RestoreBatchQueue([]BatchObservation{{
		Message:   "上一个进程排队的那句",
		Timestamp: time.Now().Add(-time.Hour),
	}})
	// 内存里新到的那句，更新。
	c.Analyze("I prefer to work with microservices architecture")

	queue := c.BatchQueueSnapshot()
	if len(queue) != 2 {
		t.Fatalf("队列里 %d 条（want 2）", len(queue))
	}
	if queue[0].Message != "上一个进程排队的那句" {
		t.Fatalf("更老的那句排在第 %d 位（want 第 1 位）—— 顺序反了", indexOfMessage(queue, "上一个进程排队的那句")+1)
	}
}

// 恢复的也要受队列上限约束：磁盘上那份加上新来的，不能让队列无限涨。
func TestRestoreBatchQueueIsBounded(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	observations := make([]BatchObservation, 0, maxBatchQueue+10)
	for i := 0; i < maxBatchQueue+10; i++ {
		observations = append(observations, BatchObservation{
			Message:   fmt.Sprintf("第 %d 句", i),
			Timestamp: time.Now(),
		})
	}
	c.RestoreBatchQueue(observations)

	if got := len(c.BatchQueueSnapshot()); got != maxBatchQueue {
		t.Fatalf("恢复后队列 %d 条（want %d）—— 队列会无限涨", got, maxBatchQueue)
	}
}

// indexOfMessage 找出那句话在队列里的位置（找不到给 -1）。
func indexOfMessage(queue []BatchObservation, message string) int {
	for i, observation := range queue {
		if observation.Message == message {
			return i
		}
	}
	return -1
}
