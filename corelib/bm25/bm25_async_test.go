package bm25

import (
	"testing"
	"time"
)

// RebuildAsync must never expose a half-built index: a reader that arrives
// while the rebuild runs waits for it and then sees the new generation only.
func TestRebuildAsyncReaderSeesCompleteIndex(t *testing.T) {
	idx := New()
	idx.Rebuild([]Doc{{ID: "old", Text: "任务侧栏现在支持记忆证据导航"}})

	done := idx.RebuildAsync([]Doc{{ID: "new", Text: "普通英文 deployment notes"}})

	scores := idx.Score("deployment")
	if len(scores) == 0 {
		t.Fatal("Score after RebuildAsync returned nothing; the reader did not wait for the rebuild")
	}
	if scores["new"] <= 0 {
		t.Errorf("score = %v, want the rebuilt document", scores)
	}
	if scores["old"] > 0 {
		t.Errorf("score still holds the document the rebuild replaced: %v", scores)
	}

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RebuildAsync did not report completion")
	}
}

// A write that arrives while the background rebuild runs must land on top of
// the rebuild instead of being overwritten by it.
func TestRebuildAsyncKeepsWriteIssuedDuringRebuild(t *testing.T) {
	idx := New()
	idx.Rebuild([]Doc{{ID: "seed", Text: "分布式追踪 可观测性 种子条目"}})

	done := idx.RebuildAsync([]Doc{{ID: "other", Text: "任务侧栏现在支持记忆证据导航"}})

	// Add blocks on the index lock until the rebuild released it.
	idx.Add(Doc{ID: "late", Text: "链路追踪 指标采集 迟到条目"})

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RebuildAsync did not report completion")
	}

	scores := idx.Score("链路追踪")
	if scores["late"] <= 0 {
		t.Errorf("the write issued during the rebuild was lost: %v", scores)
	}
	scores = idx.Score("记忆证据导航")
	if scores["other"] <= 0 {
		t.Errorf("the rebuilt document is missing: %v", scores)
	}
}
