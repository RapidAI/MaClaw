package user

// 回流写值要撤掉**删除标记**与**过期标记** —— 这两条回流以前一件都没做。
//
// `UpdateDimension` 与 `CorrectDimension` 每次写入都撤（§19.69），
// 回流这条路（`RecordFeedback`）漏了 —— 同一件事两处判据。

import (
	"path/filepath"
	"testing"
	"time"
)

// 用户删过这一维，后来又有了新值：「有值」与「删过」必须互斥（§4.5）。
//
// 不撤的后果不只是标记脏：这条值推到云端时带着删除标记，对端拉回来时把
// 它当「已删除」丢掉 —— 用户刚产生的反馈跨端静默失效。
func TestRecordFeedbackClearsTheDeletedMark(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	// 用户删过「交付偏好」。
	if err := m.ResetDimension(DimensionDeliveryPreferences); err != nil {
		t.Fatal(err)
	}
	dim, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	if dim.ClearedAt == nil {
		t.Fatal("the fixture did not produce a deleted dimension")
	}

	// 后来又有了新值（回流）。
	if err := m.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "Excel"); err != nil {
		t.Fatal(err)
	}
	dim, _ = m.DimensionSnapshot(DimensionDeliveryPreferences)
	if dim.ClearedAt != nil {
		t.Fatal("the deleted mark survived a new value ——「有值」与「删过」不再互斥（§4.5）")
	}
	if got := dim.DisplayValue(); got != "Excel" {
		t.Fatalf("value = %q, want Excel", got)
	}
}

// 过期维度上的回流值要能**复活**这一维（§15.3）。
//
// 这一条以前的结果取决于进程重启过没有：重启时 `ExpireStale` 写下过期
// 标记，没重启时标记还是空的 —— 同一条调用，两种运行状态下结论相反。
func TestRecordFeedbackClearsTheExpiredMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(path)
	if err != nil {
		t.Fatal(err)
	}
	// 造一条很久以前的结论。
	if err := m.MergeDimension(DimensionCurrentGoals, expiredDimensionFor(t, DimensionCurrentGoals, "写周报", 100*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	// 重开：过期标记写上了（`ExpireStale` 载入时干的活）。
	reopened, err := NewModel(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	dim, _ := reopened.DimensionSnapshot(DimensionCurrentGoals)
	if dim.ExpiredAt == nil {
		t.Fatal("the fixture did not produce an expired dimension")
	}

	// 回流写值：这一维刚有了新证据，不该还是过期那条。
	if err := reopened.RecordFeedback(FeedbackSuggestionAccepted, DimensionCurrentGoals, "写周报"); err != nil {
		t.Fatal(err)
	}
	dim, _ = reopened.DimensionSnapshot(DimensionCurrentGoals)
	if dim.ExpiredAt != nil {
		t.Fatal("the expired mark survived a new value —— 这一维永远不进提示词（§15.3）")
	}
	if dim.IsExpired(time.Now(), DimensionTTL(DimensionCurrentGoals)) {
		t.Fatal("the dimension is still expired after a new value")
	}
}
