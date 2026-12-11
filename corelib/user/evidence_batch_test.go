package user

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// 批量抽取要报出「真正落进画像的有几条」。
//
// 抽到了东西就得落盘、得上云 —— 调用方靠这个数决定要不要推一份到 Hub。
func TestFlushBatchReportsAppliedUpdates(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{Message: "以后先给结论", Timestamp: time.Now()})
	c.mu.Unlock()

	applied, err := c.FlushBatch(func(text string) (string, error) {
		return "沟通方式: 简短\n偏好语言: Go", nil
	})
	if err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}
	if applied != 2 {
		t.Fatalf("applied = %d, want 2", applied)
	}

	// 队列空了 → 0（调用方据此不推 Hub）。
	applied, err = c.FlushBatch(func(text string) (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}
	if applied != 0 {
		t.Fatalf("applied = %d, want 0", applied)
	}
}

// 抽取失败不该把用户说过的话弄丢。
//
// 批量抽取是画像的主采集路径（§2.5）：沟通方式、办事偏好这些最该跨端的
// 维度靠它。以前这一批在调用模型**之前**就从队列里清掉了 —— 模型没配、
// 额度用尽、网络不通、模型超时，任何一种失败都让用户说过的话凭空消失，
// 除非他再说一遍（§18.3：预算只降级质量，不降级可用性）。
func TestFlushBatchKeepsObservationsWhenExtractionFails(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{Message: "以后回答简短点", Timestamp: time.Now()})
	c.mu.Unlock()

	// 抽取失败。
	if _, err := c.FlushBatch(func(string) (string, error) {
		return "", fmt.Errorf("LLM timeout")
	}); err == nil {
		t.Fatal("抽取失败却没有报错")
	}

	// 那一批还在队列里。
	c.mu.Lock()
	queued := len(c.batchQueue)
	c.mu.Unlock()
	if queued != 1 {
		t.Fatalf("抽取失败后队列里剩 %d 条（want 1）—— 用户说过的话被弄丢了", queued)
	}

	// 下一次抽取成功时，它要真的落进画像。
	applied, err := c.FlushBatch(func(text string) (string, error) {
		if !strings.Contains(text, "以后回答简短点") {
			t.Fatalf("重试的那一批里没有那句话: %q", text)
		}
		return "沟通方式: 简短", nil
	})
	if err != nil {
		t.Fatalf("重试失败: %v", err)
	}
	if applied == 0 {
		t.Fatal("重试没有落进画像")
	}
	if got := m.GetProfile().CommunicationStyle.Value; got != "简短" {
		t.Fatalf("画像里没有那条偏好: %q", got)
	}
}

// 队列有上限：抽取一直失败时内存不能无限涨。
func TestBatchQueueIsBounded(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	for i := 0; i < maxBatchQueue+10; i++ {
		c.Analyze("I prefer to work with microservices architecture")
	}

	c.mu.Lock()
	queued := len(c.batchQueue)
	c.mu.Unlock()
	if queued > maxBatchQueue {
		t.Fatalf("队列涨到 %d 条（want ≤ %d）—— 抽取一直失败时内存会无限涨", queued, maxBatchQueue)
	}
}

// 会话结束不该把排队的话扔掉：那些是用户的偏好，不是会话状态。
func TestResetSessionKeepsThePendingObservations(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.mu.Lock()
	c.batchQueue = append(c.batchQueue, pendingObservation{Message: "以后回答简短点", Timestamp: time.Now()})
	c.mu.Unlock()

	c.ResetSession()

	c.mu.Lock()
	queued := len(c.batchQueue)
	c.mu.Unlock()
	if queued != 1 {
		t.Fatalf("会话结束后队列里剩 %d 条（want 1）—— 用户说过的话被扔了", queued)
	}
}
