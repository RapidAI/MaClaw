package guiapp

// 雷区对象里的「我」是**受事**，不是被禁的那件事。
//
// 「以后别再提醒我了」记下的对象是「提醒我」—— 折成关键词得剩下「提醒」：
// 候选卡片写的是「每日提醒」「提醒助手」，「提醒我」一个字都匹配不上，用户
// 明说的长期禁令一条候选都挡不住（§11.5：雷区是**硬过滤**，不是排在后面）。

import (
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 折词那把尺子把说话人自己剥掉。
func TestProfileTabooKeywordDropsTheSpeakerPronoun(t *testing.T) {
	cases := map[string]string{
		"提醒我":   "提醒",
		"问我需求":  "需求",
		"发邮件给我": "邮件",
	}
	for in, want := range cases {
		if got := bubaoProfileTabooKeyword(in); got != want {
			t.Errorf("bubaoProfileTabooKeyword(%q) = %q, want %q", in, got, want)
		}
	}
}

// 采集端记下的话折出来得**真的挡得住**那件事。
func TestProfileTabooWithTheSpeakerPronounStillBlocksTheCandidate(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	user.NewCollector(m).Analyze("以后别再提醒我了")
	keywords := bubaoProfileTabooKeywords(m.GetProfile().Taboos.Values)
	kept := bubaoProfileDropTabooCandidates(
		[]bubaoProfileCandidate{{Title: "每日提醒", ProjectName: "提醒助手"}},
		keywords,
	)
	if len(kept) != 0 {
		t.Fatalf("用户禁的「提醒」没被挡下来：%+v keywords=%v", kept, keywords)
	}
}
