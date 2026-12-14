package guiapp

// 雷区的两条写入口必须落成**同一条** —— 画像里多一条重复的禁令，就是多一道
// 永远撤不掉的硬过滤（§11.5）。

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 采集端落库后，雷区只有一条。
func TestProfileTabooFromBothWritePathsIsOneEntry(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	user.NewCollector(m).Analyze("以后别用 Python 了")
	values := m.GetProfile().Taboos.Values
	if len(values) != 1 || values[0] != "Python" {
		t.Fatalf("雷区落了两条：%v", values)
	}
}

// 端到端：那条候选得被挡下来。
func TestProfileTabooStillBlocksThePythonCandidate(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	user.NewCollector(m).Analyze("以后别用 Python 了")
	keywords := bubaoProfileTabooKeywords(m.GetProfile().Taboos.Values)
	kept := bubaoProfileDropTabooCandidates(
		[]bubaoProfileCandidate{{Title: "用 Python 重构登录模块", ProjectName: "Python 服务"}},
		keywords,
	)
	if len(kept) != 0 {
		t.Fatalf("用户禁的「Python」没被挡下来：%+v keywords=%v", kept, keywords)
	}
}
