package guiapp

// 雷区折词那把尺子的两处新口径：动作词后面跟的助词与量词，以及「采集端
// 取到的那件事」在匹配面**真的挡得住**。
//
// 「发了那种报告」里的「了」是那个动作词的助词，「弄个竞品分析」里的「个」
// 是计数的量词 —— 都不是那件事的一部分。留着它们，折出来的词（「了那种报告」
// 「个竞品分析」）在候选文案里**永远不会出现**，用户明说的长期禁令一条
// 候选都挡不住（§11.5：雷区是硬过滤，不是排在后面）。

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 动作词后面跟的助词与量词要一起剥掉。
func TestProfileTabooKeywordDropsTheVerbTrailer(t *testing.T) {
	cases := map[string]string{
		"发了那种报告":  "报告",
		"给我弄个周报":  "周报",
		"给我弄一份周报": "周报",
	}
	for in, want := range cases {
		if got := bubaoProfileTabooKeyword(in); got != want {
			t.Errorf("bubaoProfileTabooKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}

// 采集端取到的那件事，折出来的词得**真的能挡住**它。
//
// 「以后那种报告就别再给我弄了」：采集端取的是触发词**前面**那件事
// （「那种报告」），折出来是「报告」—— 候选文案写的是「写一份季度报告」
// 「报告模板」，「那种报告」一条都匹配不上。
func TestProfileTabooFromTheHeadStillBlocksTheCandidate(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	user.NewCollector(m).Analyze("以后那种报告就别再给我弄了")
	keywords := bubaoProfileTabooKeywords(m.GetProfile().Taboos.Values)
	kept := bubaoProfileDropTabooCandidates(
		[]bubaoProfileCandidate{{Title: "写一份季度报告", ProjectName: "报告模板"}},
		keywords,
	)
	if len(kept) != 0 {
		t.Fatalf("用户禁的「报告」没被挡下来：%+v keywords=%v", kept, keywords)
	}
}
