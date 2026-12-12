package user

// 用户改口能撤掉一条雷区（§19.109）。
//
// 雷区是**永不过期**的硬过滤（TTL=0，§11.5）：用户说过「别再 X」，那条过滤
// 就一直挂着 —— 以前用户**改口**也撤不掉，画像同时说「禁用 Python」与
// 「偏好 Python」（§17.1 的第三类离谱项）。
//
// 判据（§19.109）：只认**用户明说**的解除，而且只撤**同一个取值**。

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 明说「可以用了」→ 那条禁令撤掉。
func TestTheUserCanLiftATabooBySayingItIsAllowedAgain(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("雷区 = %v, want 一条", got)
	}
	c.Analyze("以后可以用 Python 了")
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("那条禁令还挂着：%v", got)
	}
}

// 明说「解禁」也算解除，而且**不是**又一条新禁令 —— 画像里不许多出
// 「再禁 Python」这种用户没说过的话。
func TestTheUnbanWordingLiftsTheTabooWithoutAddingAnother(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后不用再禁 Python 了")
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("解除之后还挂着：%v", got)
	}
}

// 解除只撤**同一个取值** —— 另一条雷区不动。
func TestTheLiftOnlyRemovesTheSameValue(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后别再生成 PDF 了")
	c.Analyze("以后可以用 Python 了")
	got := tabooValues(t, m)
	if len(got) != 1 {
		t.Fatalf("雷区 = %v, want 只剩一条", got)
	}
	if !strings.Contains(got[0], "PDF") {
		t.Fatalf("撤错了那一条：%v", got)
	}
}

// 关键词推断**不解除**任何东西 ——「这个项目用 Python 写的」不是改口。
func TestTheKeywordPathCannotLiftATaboo(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("这个项目用 Python 写的")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("关键词推断把禁令撤了：%v", got)
	}
}

// 同一条取值的**正向纠正**也算改口：画像不能同时说「禁用 Python」与
// 「偏好 Python」（§17.1 的第三类离谱项）。
func TestAPositiveCorrectionLiftsTheSameTaboo(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后用 Python 了")
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("改口之后那条禁令还挂着：%v", got)
	}
	langs, ok := ProfileDimension(m.GetProfile(), DimensionPreferredLanguages)
	if !ok || len(langs.Values) != 1 || langs.Values[0] != "Python" {
		t.Fatalf("偏好语言 = %v, want [Python]", langs.Values)
	}
}

// 另一条取值的正向纠正**不**解除 ——「以后用 Go 写服务」不是对 Python 的改口。
func TestAPositiveCorrectionDoesNotLiftAnotherTaboo(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后用 Go 写服务")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("Go 那句话把 Python 的禁令撤了：%v", got)
	}
}

// 办事偏好那条纠正**不**撤雷区 —— 它说的是「怎么干」，不是「这东西不禁了」。
func TestAWorkPatternCorrectionDoesNotLiftATaboo(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别再直接做了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("雷区 = %v, want 一条", got)
	}
	if err := m.ApplyCorrection(DimensionWorkPatterns, "直接做", Evidence{}); err != nil {
		t.Fatal(err)
	}
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("办事偏好的纠正撤掉了一条雷区：%v", got)
	}
}

// 撤掉的那一条要**跟着画像走**：另一台机器还留着旧值时，合并不能把它复活。
func TestTheLiftedTabooIsNotResurrectedByAMerge(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后可以用 Python 了")
	// 另一台机器上还留着那条禁令：它**没有取值级时刻**（取值级时刻表是
	// §19.76 才有的），只有维度级时间戳 —— 而维度级时间戳被任何一次写入
	// 刷新，拿它当「这条什么时候被提到过」会把墓碑骗过去（§19.109）。
	remote := Dimension{
		Value:      "Python",
		Values:     []string{"Python"},
		Confidence: 0.5,
		// 对方那边是刚刚才说的：比本机那条解除**晚**。
		UpdatedAt: time.Now().Add(time.Minute),
	}
	if err := m.MergeDimension(DimensionTaboos, remote); err != nil {
		t.Fatal(err)
	}
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("合并把撤掉的禁令又带回来了：%v", got)
	}
}

// 用户在**另一台机器**上撤掉了一条：这台机器也得跟着撤。
func TestTheRemoteLiftRemovesTheLocalValue(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	remote := Dimension{
		ValueClearedAt: map[string]time.Time{"Python": time.Now()},
		Confidence:     0.5,
		// 对方那边是刚刚才说的：比本机那条解除**晚**。
		UpdatedAt: time.Now().Add(time.Minute),
	}
	if err := m.MergeDimension(DimensionTaboos, remote); err != nil {
		t.Fatal(err)
	}
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("对方撤掉的那条还留着：%v", got)
	}
}

// 用户**又说**了一遍那条禁令 → 它回来了，墓碑撤掉（取值回来了就不是「删过」）。
func TestReMentioningTheTabooAfterTheLiftBringsItBack(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后可以用 Python 了")
	c.Analyze("以后别用 Python 了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("用户又禁了一遍，雷区却没回来：%v", got)
	}
	dim, _ := m.DimensionSnapshot(DimensionTaboos)
	if len(dim.ValueClearedAt) != 0 {
		t.Fatalf("墓碑没撤掉：%v", dim.ValueClearedAt)
	}
}

// 撤掉的那一条要**落盘**：重启后它还是撤掉的，墓碑也在。
func TestTheLiftedTabooStaysLiftedOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(path)
	if err != nil {
		t.Fatal(err)
	}
	collector := NewCollector(m)
	collector.Analyze("以后别用 Python 了")
	collector.Analyze("以后可以用 Python 了")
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

// 解除说的是**折词后的那个词**：「以后可以用 PDF 了」撤掉的是「生成 PDF」
// 那条 —— 候选文案里写的是「PDF」，雷区卡的就是同一个词（§19.65）。
func TestTheLiftTakesTheSameWordTheFilterUses(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别再生成 PDF 了")
	c.Analyze("以后可以用 PDF 了")
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("那条禁令还挂着：%v", got)
	}
}

// 一次性的许可以**不是**解除：「这次可以用 PDF 了」说的是这一回。
func TestAOneOffPermissionIsNotALift(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别再生成 PDF 了")
	c.Analyze("这次可以用 PDF 了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("一次性的许可以撤掉长期禁令：%v", got)
	}
}

// 解除一条画像里**没有**的雷区 → 什么都不做：不凭空造一条，也不留下
// 「用户解除雷区」这种对不上的证据。
func TestLiftingAnUnknownTabooDoesNothing(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	before, _ := m.DimensionSnapshot(DimensionTaboos)
	c.Analyze("以后可以用 Rust 了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("解除一条没有的雷区，却动了两条：%v", got)
	}
	dim, _ := m.DimensionSnapshot(DimensionTaboos)
	if len(dim.Evidence) != len(before.Evidence) {
		t.Fatalf("解除一条没有的雷区，却留了证据：%v", dim.Evidence)
	}
	if len(dim.ValueClearedAt) != 0 {
		t.Fatalf("解除一条没有的雷区，却留了墓碑：%v", dim.ValueClearedAt)
	}
}

// 「以后不要禁 Python 了」是解除 —— **关键词路**也不能把它当成新的禁令
// （触发词「以后不要」在那句话里，挡不住）。
func TestTheUnbanWordingIsNotAKeywordPathBan(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后不要禁 Python 了")
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("解除之后还挂着：%v", got)
	}
}
