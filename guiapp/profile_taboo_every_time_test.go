package guiapp

// 「每次都」= 总是的长期立场，但它夹在触发词与那件事中间 —— 采集端记下的
// 对象是「每次都写测试」，折出来的词必须还是「测试」。
//
// 折错的后果不是「挡得不准」，是**一条都挡不住**：雷区是**硬过滤**（§11.5），
// 候选文案写的是「补充单元测试」「单元测试覆盖率」，「每次都写测试」一个字都
// 匹配不上 —— 用户明说的长期禁令就这么白说了。

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 折词那把尺子把立场词剥掉。
func TestProfileTabooEveryTimeFoldsToTheThingItself(t *testing.T) {
	cases := map[string]string{
		"每次都写测试":     "测试",
		"每次都问我要需求文档": "需求文档",
	}
	for in, want := range cases {
		if got := bubaoProfileTabooKeyword(in); got != want {
			t.Errorf("bubaoProfileTabooKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}

// 从「不要每次都写测试」一路走到匹配面：那条候选得被挡下来。
func TestProfileTabooEveryTimeStillBlocksTheCandidate(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	user.NewCollector(m).Analyze("不要每次都写测试")
	keywords := bubaoProfileTabooKeywords(m.GetProfile().Taboos.Values)
	kept := bubaoProfileDropTabooCandidates(
		[]bubaoProfileCandidate{{Title: "补充单元测试", ProjectName: "单元测试覆盖率"}},
		keywords,
	)
	if len(kept) != 0 {
		t.Fatalf("用户禁的「写测试」没被挡下来：%+v keywords=%v", kept, keywords)
	}
}
