package user

// 用工具删掉**某一条**取值（§19.111）。
//
// 以前只有 reset（整条维度清空）与「改口解除」（§19.109）：用户明说「把雷区里
// PDF 那条删掉」，画像里只能整条清 —— 别的雷区跟着没了。
//
// 判据：只删**用户点名的那一条**（匹配键 + 归一两把尺子），删了留**逐值墓碑**
// （跨端合并取并集，没有墓碑那条会被推回来复活），没这一条就什么都不做。

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// removeEvidence 是删除时留的那条证据（用户明说的那一句）。
func removeEvidence(value string) Evidence {
	return Evidence{
		Observation: "用户明确删除: " + value,
		Timestamp:   time.Now(),
		Source:      "user",
	}
}

// 删掉一条，别的留着 —— 这是「删某一条」与 reset（整条清空）的分界。
func TestRemovingOneValueKeepsTheOthers(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后别再生成 PDF 了")
	result, err := m.RemoveDimensionValue(DimensionTaboos, "Python", removeEvidence("Python"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Removed) != 1 {
		t.Fatalf("删掉的 = %v, want 一条", result.Removed)
	}
	got := tabooValues(t, m)
	if len(got) != 1 {
		t.Fatalf("雷区 = %v, want 只剩一条", got)
	}
	if !strings.Contains(got[0], "PDF") {
		t.Fatalf("删错了那一条：%v", got)
	}
}

// 删掉的那一条要留**逐值墓碑**：跨端合并取并集（§12.2），没有墓碑的话，
// 另一台机器推回来时那条又活了（§19.109 的那把尺子）。
func TestRemovingAValueLeavesTheTombstone(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	if _, err := m.RemoveDimensionValue(DimensionTaboos, "Python", removeEvidence("Python")); err != nil {
		t.Fatal(err)
	}
	dim, _ := m.DimensionSnapshot(DimensionTaboos)
	if _, ok := dim.ValueClearedAt["Python"]; !ok {
		t.Fatalf("墓碑没留下：%v", dim.ValueClearedAt)
	}
}

// 删的是**折词后的那个词**：「生成 PDF」那条被「PDF」删掉 —— 候选文案里写的是
// 「PDF」，雷区卡的就是同一个词（§19.65 的同一把尺子）。
func TestRemovingAValueTakesTheSameWordTheFilterUses(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别再生成 PDF 了")
	result, err := m.RemoveDimensionValue(DimensionTaboos, "PDF", removeEvidence("PDF"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Removed) != 1 {
		t.Fatalf("删掉的 = %v, want 一条", result.Removed)
	}
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("那条禁令还挂着：%v", got)
	}
}

// 请求侧也折词：用户说「把生成 PDF 那条删掉」，画像里存着的是「PDF」那条 ——
// 同一把尺子（§19.65）。
func TestRemovingByAFoldedPhraseRemovesTheStoredValue(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 PDF 了")
	result, err := m.RemoveDimensionValue(DimensionTaboos, "生成 PDF", removeEvidence("生成 PDF"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Removed) != 1 {
		t.Fatalf("删掉的 = %v, want 一条", result.Removed)
	}
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("那条禁令还挂着：%v", got)
	}
}

// 删一条画像里**没有**的 → 什么都不做：不删别的、不留对不上的证据、不留墓碑。
func TestRemovingAnUnknownValueDoesNothing(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	before, _ := m.DimensionSnapshot(DimensionTaboos)
	result, err := m.RemoveDimensionValue(DimensionTaboos, "Rust", removeEvidence("Rust"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Removed) != 0 {
		t.Fatalf("删掉了不该删的：%v", result.Removed)
	}
	after, _ := m.DimensionSnapshot(DimensionTaboos)
	if len(after.Values) != len(before.Values) {
		t.Fatalf("取值变了：%v -> %v", before.Values, after.Values)
	}
	if len(after.Evidence) != len(before.Evidence) {
		t.Fatalf("没这一条却留了证据：%v", after.Evidence)
	}
	if len(after.ValueClearedAt) != 0 {
		t.Fatalf("没这一条却留了墓碑：%v", after.ValueClearedAt)
	}
}

// 删掉的那一条不能被合并带回来（§12.2 的并集 + §19.109 的墓碑）。
func TestTheRemovedValueIsNotResurrectedByAMerge(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	if _, err := m.RemoveDimensionValue(DimensionTaboos, "Python", removeEvidence("Python")); err != nil {
		t.Fatal(err)
	}
	remote := Dimension{
		Value:      "Python",
		Values:     []string{"Python"},
		Confidence: 0.5,
		// 对方那边是刚刚才说的：比本机那条删除**晚**。
		UpdatedAt: time.Now().Add(time.Minute),
	}
	if err := m.MergeDimension(DimensionTaboos, remote); err != nil {
		t.Fatal(err)
	}
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("合并把删掉的禁令又带回来了：%v", got)
	}
}

// 用户在**另一台机器**上删掉了一条：这台机器也得跟着删。
func TestTheRemoteRemovalRemovesTheLocalValue(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	remote := Dimension{
		ValueClearedAt: map[string]time.Time{"Python": time.Now().Add(time.Minute)},
		Confidence:     0.5,
		UpdatedAt:      time.Now().Add(time.Minute),
	}
	if err := m.MergeDimension(DimensionTaboos, remote); err != nil {
		t.Fatal(err)
	}
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("对方删掉的那条还留着：%v", got)
	}
}

// 删掉的那一条要**落盘**：重启后它还是删掉的，墓碑也在。
func TestRemovingAValueStaysRemovedOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.db")
	m, err := NewModel(path)
	if err != nil {
		t.Fatal(err)
	}
	collector := NewCollector(m)
	collector.Analyze("以后别用 Python 了")
	if _, err := m.RemoveDimensionValue(DimensionTaboos, "Python", removeEvidence("Python")); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewModel(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	dim, ok := reopened.DimensionSnapshot(DimensionTaboos)
	if !ok {
		t.Fatal("读不到雷区")
	}
	if len(dim.Values) != 0 {
		t.Fatalf("重启后那条禁令回来了：%v", dim.Values)
	}
	if _, ok := dim.ValueClearedAt["Python"]; !ok {
		t.Fatalf("墓碑没落盘：%v", dim.ValueClearedAt)
	}
}

// 单值维度只有一条取值：删掉它 = 清掉整条（维度级删除标记记着）。
func TestRemovingFromASingleValueDimensionClearsThatDimension(t *testing.T) {
	m, _ := newNegationTestCollector(t)
	if err := m.UpdateDimension(DimensionTechnicalLevel, "资深", Evidence{
		Observation: "测试",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	result, err := m.RemoveDimensionValue(DimensionTechnicalLevel, "资深", removeEvidence("资深"))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Cleared {
		t.Fatalf("单值维度没有被整条清空：%+v", result)
	}
	dim, _ := m.DimensionSnapshot(DimensionTechnicalLevel)
	if dim.Value != "" {
		t.Fatalf("那一条还留着：%q", dim.Value)
	}
	if dim.ClearedAt == nil {
		t.Fatal("清空没有留删除标记 —— 另一台机器拉回来时那条又回来了")
	}
}

// 归一是同一把尺子（§19.44）：画像里存着「Go」，用户说的「golang」是同一条。
func TestRemovingByAnAliasRemovesTheStoredValue(t *testing.T) {
	m, _ := newNegationTestCollector(t)
	if err := m.UpdateDimension(DimensionPreferredLanguages, "golang", Evidence{
		Observation: "测试",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	result, err := m.RemoveDimensionValue(DimensionPreferredLanguages, "golang", removeEvidence("golang"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Removed) != 1 || result.Removed[0] != "Go" {
		t.Fatalf("删掉的 = %v, want [Go]", result.Removed)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 0 {
		t.Fatalf("偏好语言还留着：%v", dim.Values)
	}
}

// 用户**又说**了一遍那条禁令 → 它回来了，墓碑撤掉（取值回来了就不是「删过」）。
func TestReMentioningTheValueAfterTheRemovalBringsItBack(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	if _, err := m.RemoveDimensionValue(DimensionTaboos, "Python", removeEvidence("Python")); err != nil {
		t.Fatal(err)
	}
	c.Analyze("以后别用 Python 了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("用户又禁了一遍，雷区却没回来：%v", got)
	}
	dim, _ := m.DimensionSnapshot(DimensionTaboos)
	if len(dim.ValueClearedAt) != 0 {
		t.Fatalf("墓碑没撤掉：%v", dim.ValueClearedAt)
	}
}
