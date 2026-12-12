package user

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 取值级时效（§19.76）的钉子。
//
// **为什么要有它**：多值维度的维度级时间戳被**任何**一次写入刷新，于是
// 三年前说的那条取值跟着维度一起保鲜 —— 维度级 TTL 治不了多值维度里的
// 僵尸结论，而 §15.3 想治的正是那个。每条取值带自己的时刻，过期就按它自己
// 的算。
//
// **过期不等于删除**（§15.3）：过期的取值留在库里、仍可查，只是不再进提示词。

// legacyProfile 建一份「升级前」形状的画像：多值维度只有 Value，没有取值级时刻。
func legacyProfile(t *testing.T, path string, name string, values []string, updatedAt time.Time) {
	t.Helper()
	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	if err := m.SetDimension(name, Dimension{
		Value:      strings.Join(values, "、"),
		Values:     values,
		Confidence: 0.6,
		UpdatedAt:  updatedAt,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestValueExpiryIsPerValue 是主钉子：一条老取值过期了，同一维里新鲜的那条
// 还得进提示词。
func TestValueExpiryIsPerValue(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Python", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	// 把「Go」那条的时刻挪到 TTL 之外（语言维度 365 天）。
	old := time.Now().Add(-400 * 24 * time.Hour)
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	times := map[string]time.Time{"Go": old, "Python": time.Now()}
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          dim.Value,
		Values:         dim.Values,
		Confidence:     dim.Confidence,
		UpdatedAt:      dim.UpdatedAt,
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	prompt := m.FormatForPrompt()
	if strings.Contains(prompt, "Go") {
		t.Fatalf("prompt = %q, want no Go —— 那条过期了", prompt)
	}
	if !strings.Contains(prompt, "Python") {
		t.Fatalf("prompt = %q, want Python —— 同一维里新鲜的那条还得进提示词", prompt)
	}
}

// TestHumanLayerSkipsExpiredValues：人层那一段渲染（§10.2）同样要按取值
// 级时效过滤 —— 提示词那一面过滤了、这一面不过滤，用户看到的还是那条过期
// 的结论。
func TestHumanLayerSkipsExpiredValues(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionDeliveryPreferences, "Markdown", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := m.UpdateDimension(DimensionDeliveryPreferences, "PDF", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	// 「Markdown」那条挪到 TTL 之外（交付偏好 180 天）。
	dim, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	times := map[string]time.Time{
		"Markdown": time.Now().Add(-200 * 24 * time.Hour),
		"PDF":      time.Now(),
	}
	if err := m.SetDimension(DimensionDeliveryPreferences, Dimension{
		Value:          dim.Value,
		Values:         dim.Values,
		Confidence:     dim.Confidence,
		UpdatedAt:      dim.UpdatedAt,
		ValueUpdatedAt: times,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	layer := m.FormatHumanLayer()
	if strings.Contains(layer, "Markdown") {
		t.Fatalf("human layer = %q, want no Markdown —— 那条过期了", layer)
	}
	if !strings.Contains(layer, "PDF") {
		t.Fatalf("human layer = %q, want PDF —— 同一维里新鲜的那条还得留着", layer)
	}
}

// TestExpiredValuesStayInTheStore：过期不等于删除（§15.3）—— 值还在库里。
func TestExpiredValuesStayInTheStore(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          dim.Value,
		Values:         dim.Values,
		Confidence:     dim.Confidence,
		UpdatedAt:      dim.UpdatedAt,
		ValueUpdatedAt: map[string]time.Time{"Go": time.Now().Add(-400 * 24 * time.Hour)},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if got := dim.DisplayValue(); !strings.Contains(got, "Go") {
		t.Fatalf("value = %q, want it to keep Go —— 过期不等于删除", got)
	}
	after, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if !strings.Contains(after.DisplayValue(), "Go") {
		t.Fatalf("value = %q, want it to keep Go —— 过期不等于删除", after.DisplayValue())
	}
}

// TestWritingAValueRefreshesOnlyThatValue：写一条新取值**不**刷新别的取值的
// 时刻 —— 刷新全部就等于没有取值级时效。
func TestWritingAValueRefreshesOnlyThatValue(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	before, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	goAt := before.ValueUpdatedAt["Go"]
	if goAt.IsZero() {
		t.Fatalf("Go has no value timestamp")
	}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Python", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	after, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if !after.ValueUpdatedAt["Go"].Equal(goAt) {
		t.Fatalf("Go timestamp moved: %v → %v —— 写别的取值不该给它续命", goAt, after.ValueUpdatedAt["Go"])
	}
	if after.ValueUpdatedAt["Python"].IsZero() {
		t.Fatalf("Python has no value timestamp")
	}
}

// TestValueTimestampSurvivesTheDisk：取值级时刻要落盘 —— 只在内存里的话，
// 重启一次就全没了。
func TestValueTimestampSurvivesTheDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	// 把「维度级时刻」挪到 30 天前，「取值级时刻」保持不动 ——
	// 两个时刻必须**不同**，否则这条钉子咬不住落盘那条守卫：
	// 取值级时刻没落盘的话，重开时「存量补时刻」会把它补成维度级时刻，
	// 补出来的值恰好等于写进去的值，看着还是对的（实测：掏空落盘编码后
	// 这条用例照样绿）。
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	valueAt := dim.ValueUpdatedAt["Go"]
	if valueAt.IsZero() {
		t.Fatalf("Go has no value timestamp")
	}
	dim.UpdatedAt = dim.UpdatedAt.Add(-30 * 24 * time.Hour)
	dim.ValueUpdatedAt = map[string]time.Time{"Go": valueAt}
	if err := m.SetDimension(DimensionPreferredLanguages, dim); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	// UpdateDimension 只改内存（落盘由上层负责），这里显式存一次 ——
	// 要验的就是「取值级时刻能落盘、并在重开后读回来」。
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	written, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer reopened.Close()
	got, _ := reopened.DimensionSnapshot(DimensionPreferredLanguages)
	if !got.ValueUpdatedAt["Go"].Equal(written.ValueUpdatedAt["Go"]) {
		t.Fatalf("Go timestamp = %v, want %v —— 取值级时刻没落盘", got.ValueUpdatedAt["Go"], written.ValueUpdatedAt["Go"])
	}
	// 取值级时刻没落盘的话，重开时它会被补成维度级时刻（那个更早的时刻）。
	if got.ValueUpdatedAt["Go"].Equal(dim.UpdatedAt) {
		t.Fatalf("Go timestamp = %v, want it to survive as its own value timestamp —— 它是被存量补时刻补出来的", got.ValueUpdatedAt["Go"])
	}
}

// TestLegacyValuesGetStampedOnLoad：存量画像的那条取值在载入时被补上时刻。
func TestLegacyValuesGetStampedOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	updated := time.Now().Add(-30 * 24 * time.Hour).Truncate(time.Millisecond)
	legacyProfile(t, path, DimensionPreferredLanguages, []string{"Go", "Python"}, updated)

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	for _, value := range []string{"Go", "Python"} {
		at, ok := dim.ValueUpdatedAt[value]
		if !ok || at.IsZero() {
			t.Fatalf("%s has no value timestamp —— 存量取值没被补上时刻", value)
		}
		if !at.Equal(updated) {
			t.Fatalf("%s timestamp = %v, want %v —— 补的应该是维度级 UpdatedAt", value, at, updated)
		}
	}
}

// TestStampingIsIdempotent：补过一次之后不再补（不然每次启动都重写一遍）。
func TestStampingIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	legacyProfile(t, path, DimensionPreferredLanguages, []string{"Go"}, time.Now().Add(-30*24*time.Hour))

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	first, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer reopened.Close()
	second, _ := reopened.DimensionSnapshot(DimensionPreferredLanguages)
	if !second.ValueUpdatedAt["Go"].Equal(first.ValueUpdatedAt["Go"]) {
		t.Fatalf("timestamp moved: %v → %v —— 补时刻不是幂等的", first.ValueUpdatedAt["Go"], second.ValueUpdatedAt["Go"])
	}
}

// TestSingleValueDimensionsKeepDimensionLevelExpiry：单值维度的时效仍然是
// **维度级**（§15.3）—— 它的取值级时刻表是空的，按维度级走。
func TestSingleValueDimensionsKeepDimensionLevelExpiry(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionCommunicationStyle, "简短", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCommunicationStyle)
	if len(dim.ValueUpdatedAt) != 0 {
		t.Fatalf("single-value dimension got a value timestamp table: %v", dim.ValueUpdatedAt)
	}
	if got := dim.FreshValues(time.Now(), DimensionTTL(DimensionCommunicationStyle)); len(got) != 1 || got[0] != "简短" {
		t.Fatalf("fresh values = %v, want [简短]", got)
	}
}

// TestUserConfirmedValuesNeverExpire：用户确认过的永不过期（D18）。
func TestUserConfirmedValuesNeverExpire(t *testing.T) {
	m := newTestModel(t)
	if err := m.CorrectDimension(DimensionPreferredLanguages, "Go"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          dim.Value,
		Values:         dim.Values,
		Confidence:     dim.Confidence,
		UserConfirmed:  true,
		UpdatedAt:      dim.UpdatedAt,
		ValueUpdatedAt: map[string]time.Time{"Go": time.Now().Add(-900 * 24 * time.Hour)},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	after, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	got := after.FreshValues(time.Now(), DimensionTTL(DimensionPreferredLanguages))
	if len(got) != 1 || got[0] != "Go" {
		t.Fatalf("fresh values = %v, want [Go] —— 用户确认过的永不过期", got)
	}
}

// TestTabooValuesNeverExpire：雷区永不过期（D18，TTL=0）。
func TestTabooValuesNeverExpire(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionTaboos, "别用 PDF", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionTaboos)
	if err := m.SetDimension(DimensionTaboos, Dimension{
		Value:          dim.Value,
		Values:         dim.Values,
		Confidence:     dim.Confidence,
		UpdatedAt:      dim.UpdatedAt,
		ValueUpdatedAt: map[string]time.Time{"别用 PDF": time.Now().Add(-900 * 24 * time.Hour)},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	after, _ := m.DimensionSnapshot(DimensionTaboos)
	got := after.FreshValues(time.Now(), DimensionTTL(DimensionTaboos))
	if len(got) != 1 || got[0] != "别用 PDF" {
		t.Fatalf("fresh values = %v, want [别用 PDF] —— 雷区永不过期", got)
	}
}

// TestMergeTakesTheLaterValueTimestamp：合并时两边的时刻取**较晚**的那条。
func TestMergeTakesTheLaterValueTimestamp(t *testing.T) {
	m := newTestModel(t)
	older := time.Now().Add(-10 * 24 * time.Hour)
	newer := time.Now().Add(-1 * 24 * time.Hour)
	incoming := Dimension{
		Value:          "Go",
		Values:         []string{"Go"},
		Confidence:     0.6,
		UpdatedAt:      newer,
		ValueUpdatedAt: map[string]time.Time{"Go": newer},
	}
	local := Dimension{
		Value:          "Go",
		Values:         []string{"Go"},
		Confidence:     0.6,
		UpdatedAt:      older,
		ValueUpdatedAt: map[string]time.Time{"Go": older},
	}
	if err := m.SetDimension(DimensionPreferredLanguages, local); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if !dim.ValueUpdatedAt["Go"].Equal(newer) {
		t.Fatalf("Go timestamp = %v, want %v —— 两边该取较晚的那条", dim.ValueUpdatedAt["Go"], newer)
	}
}

// TestValueTimestampsArePrunedWhenATierIsReplaced：换档被摘掉的那条取值，
// 它的时刻条目也摘掉 —— 这张表只增不减的话，它比画像本身还长。
func TestValueTimestampsArePrunedWhenATierIsReplaced(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "上午", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	if err := m.UpdateDimension(DimensionCollaborationRhythm, "晚上", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCollaborationRhythm)
	if _, ok := dim.ValueUpdatedAt["上午"]; ok {
		t.Fatalf("value timestamps = %v, want the replaced tier dropped", dim.ValueUpdatedAt)
	}
	if _, ok := dim.ValueUpdatedAt["晚上"]; !ok {
		t.Fatalf("value timestamps = %v, want the new tier stamped", dim.ValueUpdatedAt)
	}
}

// TestFeedbackRefreshesTheValueTimestamp：回流确认了那条取值还成立 —— 它的
// 时刻跟着刷新。
func TestFeedbackRefreshesTheValueTimestamp(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionDeliveryPreferences, "Markdown", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	// 把那条取值的时刻改成很久以前 —— 模拟「好久没被提到」。
	//
	// 不拿「两次 time.Now() 前后」当断言：Windows 上墙钟粒度粗（同一个
	// tick 里两次调用可能返回完全相同的时刻），那种断言靠时钟运气，
	// 换个机器或换个负载就变成假红。
	dim, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	stale := time.Now().Add(-30 * 24 * time.Hour)
	if err := m.SetDimension(DimensionDeliveryPreferences, Dimension{
		Value:          dim.Value,
		Values:         dim.Values,
		Confidence:     dim.Confidence,
		UpdatedAt:      dim.UpdatedAt,
		ValueUpdatedAt: map[string]time.Time{"Markdown": stale},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	before, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	if err := m.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "Markdown"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	after, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	if !after.ValueUpdatedAt["Markdown"].After(before.ValueUpdatedAt["Markdown"]) {
		t.Fatalf("timestamp = %v, want it refreshed past %v", after.ValueUpdatedAt["Markdown"], before.ValueUpdatedAt["Markdown"])
	}
}

// TestSplittingALegacyBlobSplitsItsValueTimestamp：整串被拆开时，那条整串
// 的时刻要**分给拆出来的每一条** —— 否则拆出来的那两条没有自己的时刻，
// 回落维度级 UpdatedAt，「三年前说的那条」在拆分那一刻又变成「刚说的」。
func TestSplittingALegacyBlobSplitsItsValueTimestamp(t *testing.T) {
	m := newTestModel(t)
	blob := "Go, Python"
	at := time.Now().Add(-10 * 24 * time.Hour)
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:          blob,
		Values:         []string{blob},
		Confidence:     0.6,
		UpdatedAt:      at,
		ValueUpdatedAt: map[string]time.Time{blob: at},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	// 合并一次（拆分那条路在合并里）。
	incoming := Dimension{Value: "Rust", Values: []string{"Rust"}, Confidence: 0.5, UpdatedAt: time.Now()}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	for _, value := range []string{"Go", "Python"} {
		got, ok := dim.ValueUpdatedAt[value]
		if !ok || got.IsZero() {
			t.Fatalf("value timestamps = %v, want %s to carry the blob's timestamp", dim.ValueUpdatedAt, value)
		}
		if !got.Equal(at) {
			t.Fatalf("%s timestamp = %v, want %v —— 整串的时刻要分给拆出来的每一条", value, got, at)
		}
	}
	if _, ok := dim.ValueUpdatedAt[blob]; ok {
		t.Fatalf("value timestamps = %v, want the blob key dropped —— 整串那个键已经不在取值集合里了", dim.ValueUpdatedAt)
	}
}

// TestMergeTakesTheSplitValuesTimestamp：对方推来的整串被拆开后，拆出来
// 的那几条要带着那条整串的时刻 —— 合并那条路取时刻必须排在拆分**之后**。
func TestMergeTakesTheSplitValuesTimestamp(t *testing.T) {
	m := newTestModel(t)
	at := time.Now().Add(-5 * 24 * time.Hour)
	incoming := Dimension{
		Value:          "Go, Python",
		Values:         []string{"Go, Python"},
		Confidence:     0.6,
		UpdatedAt:      at,
		ValueUpdatedAt: map[string]time.Time{"Go, Python": at},
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	for _, value := range []string{"Go", "Python"} {
		got, ok := dim.ValueUpdatedAt[value]
		if !ok || got.IsZero() {
			t.Fatalf("value timestamps = %v, want %s to carry the blob's timestamp", dim.ValueUpdatedAt, value)
		}
		if !got.Equal(at) {
			t.Fatalf("%s timestamp = %v, want %v", value, got, at)
		}
	}
}
