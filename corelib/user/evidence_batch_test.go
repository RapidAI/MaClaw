package user

import (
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
