package guiapp

// 用户改口能撤掉一条雷区（§19.109）—— 撤掉之后那条候选**不再**被挡，
// 而且上云那份要带上墓碑（少了它，另一台机器推回来时那条禁令又活了）。

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 采集端：改口之后雷区没了，那条候选不再被挡。
func TestTheProfileTabooIsLiftedAfterTheUserChangesTheirMind(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	collector := user.NewCollector(m)
	collector.Analyze("以后别用 Python 了")
	collector.Analyze("以后可以用 Python 了")
	if values := m.GetProfile().Taboos.Values; len(values) != 0 {
		t.Fatalf("改口之后那条禁令还挂着：%v", values)
	}
	keywords := bubaoProfileTabooKeywords(m.GetProfile().Taboos.Values)
	kept := bubaoProfileDropTabooCandidates(
		[]bubaoProfileCandidate{{Title: "用 Python 重构登录模块", ProjectName: "Python 服务"}},
		keywords,
	)
	if len(kept) != 1 {
		t.Fatalf("撤掉之后那条候选还是被挡着：%+v keywords=%v", kept, keywords)
	}
}

// 上云那份要带上墓碑。
func TestTheProfilePushCarriesTheValueTombstone(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	collector := user.NewCollector(m)
	collector.Analyze("以后别用 Python 了")
	collector.Analyze("以后可以用 Python 了")
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	doc, err := profileSyncDocument(m, "desktop-user")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "value_cleared_at") {
		t.Fatalf("上云那份没有墓碑：%s", doc)
	}
}

// 合并那份云端文档时，墓碑要跟着画像走 —— 对方撤掉的那条不能复活。
func TestTheMergedDocumentKeepsTheLiftedTabooLifted(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	collector := user.NewCollector(m)
	collector.Analyze("以后别用 Python 了")
	collector.Analyze("以后可以用 Python 了")
	remote := user.Dimension{
		Value:          "Python",
		Values:         []string{"Python"},
		Confidence:     0.5,
		UpdatedAt:      time.Now(),
		ValueClearedAt: map[string]time.Time{"Python": time.Now().Add(-time.Minute)},
	}
	if err := m.MergeDimension(user.DimensionTaboos, remote); err != nil {
		t.Fatal(err)
	}
	if values := m.GetProfile().Taboos.Values; len(values) != 0 {
		t.Fatalf("合并把撤掉的禁令又带回来了：%v", values)
	}
}

// 上云那份不许带本机路径 —— 墓碑的键也是路径时也一样（§4.6）。
func TestTheProfilePushKeepsTheTombstoneKeysPathFree(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	collector := user.NewCollector(m)
	collector.Analyze("以后别用 Python 了")
	collector.Analyze("以后别再改 D:/work/x 了")
	collector.Analyze("以后可以改 D:/work/x 了")
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	doc, err := profileSyncDocument(m, "desktop-user")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(doc), "D:/work/x") {
		t.Fatalf("上云那份带上了本机路径：%s", doc)
	}
}
