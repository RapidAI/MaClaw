package user

import (
	"strings"
	"testing"
	"time"
)

// expiredDimensionFor 造一条「已经过期」的维度 —— 照 ExpireStale 载入时留下的
// 样子：置信度归零、过期标记记着、值保留（§15.3）。
func expiredDimensionFor(t *testing.T, dimension string, value string, age time.Duration) Dimension {
	t.Helper()
	updated := time.Now().Add(-age)
	deadline := updated.Add(DimensionTTL(dimension))
	return Dimension{
		Value:      value,
		Confidence: 0,
		UpdatedAt:  updated,
		ExpiredAt:  &deadline,
	}
}

// 本机这条过期了、对方推来新鲜的 → 合并后必须重新活过来。
//
// 以前合并完全不看过期状态：过期标记原样留着，而 IsExpired 只看标记与 TTL ——
// 于是对方刚推来的新值在本机永远不进提示词。跨端同步看起来成功了，画像却
// 一直没生效（§15.3：有新证据就该更新）。
func TestMergeDimensionRevivesExpiredLocalWithFreshRemote(t *testing.T) {
	m := newTestModel(t)
	if err := m.SetDimension(DimensionCurrentGoals, expiredDimensionFor(t, DimensionCurrentGoals, "旧目标", 30*24*time.Hour)); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	fresh := Dimension{Value: "新目标", Confidence: 0.5, UpdatedAt: time.Now()}
	if err := m.MergeDimension(DimensionCurrentGoals, fresh); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, ok := m.DimensionSnapshot(DimensionCurrentGoals)
	if !ok {
		t.Fatal("dimension missing")
	}
	if dim.Value != "新目标" {
		t.Fatalf("value = %q, want %q", dim.Value, "新目标")
	}
	if dim.IsExpired(time.Now(), DimensionTTL(DimensionCurrentGoals)) {
		t.Error("合并后仍然是过期的：新证据到了，本机画像却永远不进提示词")
	}
	if prompt := m.FormatForPrompt(); !strings.Contains(prompt, "新目标") {
		t.Errorf("提示词里没有新目标: %q", prompt)
	}
}

// 对方那份已经过期 → 不该覆盖本机结论，也不该把置信度打对折。
//
// 陈旧的结论不是「矛盾」，只是很久以前的线索（§15.3：过期维度不进提示词）。
func TestMergeDimensionKeepsLiveLocalAgainstStaleRemote(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionCommunicationStyle, "简短", Evidence{
		Observation: "用户说过要简短",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	before, _ := m.DimensionSnapshot(DimensionCommunicationStyle)
	stale := expiredDimensionFor(t, DimensionCommunicationStyle, "啰嗦", 365*24*time.Hour)
	if err := m.MergeDimension(DimensionCommunicationStyle, stale); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	after, _ := m.DimensionSnapshot(DimensionCommunicationStyle)
	if after.Value != before.Value {
		t.Errorf("value = %q, want %q: 陈旧的对方取值覆盖了本机结论", after.Value, before.Value)
	}
	if after.Confidence != before.Confidence {
		t.Errorf("confidence = %f, want %f: 陈旧的对方取值把置信度打对折了", after.Confidence, before.Confidence)
	}
}

// 用户确认过的维度：取用户确认的那一份，不并入本机旧的自动推断取值。
//
// 用户说「以后只用 Python」，本机残留的 Go 不该跟着回来（§4.5：用户确认
// 的维度永不被自动推断覆盖）。
func TestMergeDimensionKeepsConfirmedValuesOnly(t *testing.T) {
	m := newTestModel(t)
	for _, value := range []string{"Go", "Rust"} {
		if err := m.UpdateDimension(DimensionPreferredLanguages, value, Evidence{
			Observation: "模型推断",
			Timestamp:   time.Now(),
			Source:      "llm",
		}); err != nil {
			t.Fatalf("UpdateDimension: %v", err)
		}
	}
	confirmed := Dimension{
		Value:         "Python",
		Values:        []string{"Python"},
		Confidence:    1.0,
		UserConfirmed: true,
		UpdatedAt:     time.Now(),
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, confirmed); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 1 || dim.Values[0] != "Python" {
		t.Fatalf("values = %v, want [Python]: 用户确认过的维度被并进了旧的自动推断取值", dim.Values)
	}
}

// 多值维度：过期那一侧的取值不跟着复活。
//
// 复活了就会跟着进提示词 —— 等于把早就过时的工具偏好又用了一遍。
func TestMergeDimensionDropsExpiredValuesWhenRemoteIsFresh(t *testing.T) {
	m := newTestModel(t)
	expired := expiredDimensionFor(t, DimensionToolPreferences, "VSCode", 400*24*time.Hour)
	expired.Values = []string{"VSCode"}
	if err := m.SetDimension(DimensionToolPreferences, expired); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	fresh := Dimension{Value: "vim", Values: []string{"vim"}, Confidence: 0.5, UpdatedAt: time.Now()}
	if err := m.MergeDimension(DimensionToolPreferences, fresh); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionToolPreferences)
	// 归一（§19.44）：「vim」落库是规范拼法「Vim」——过期那一侧的
	// 「VS Code」同样不会跟着回来。
	if len(dim.Values) != 1 || dim.Values[0] != "Vim" {
		t.Fatalf("values = %v, want [Vim]: 过期那一侧的取值跟着复活了", dim.Values)
	}
	if dim.IsExpired(time.Now(), DimensionTTL(DimensionToolPreferences)) {
		t.Error("合并后仍然是过期的")
	}
}
