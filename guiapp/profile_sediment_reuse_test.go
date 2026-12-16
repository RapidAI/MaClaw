package guiapp

// M8 算出的结论要沉淀进人层（§9.3 路径一），**卡被复用时也要**。
//
// 以前那条提前返回（复用分支）把沉淀一起带走了 → 「M8 算出的结论沉淀
// 进人层」只在重做新卡那天成立，其余时间（当天第二次打开程序，这是常态）
// 这一层画像一直是空的 —— 路径三（卡从人层渲染）拿不到本机刚算出的结论。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 卡被复用时，沉淀照样发生。
func TestProfileCardSedimentsEvenWhenTheCardIsReused(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	projects := sedimentTestProfile().Projects
	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return projects, ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	// 先摆一张「今天、这批项目、事实摘要没变、卡上还有建议」的卡 →
	// 这一次打开就是复用（当天第二次打开程序就是这个情形）。
	key := bubaoProfileKey(projects, "")
	digest := bubaoProfileFactDigest(projects)
	stamp := time.Now().Format(time.RFC3339)
	if err := app.saveBubaoProfileBriefingFile(&bubaoProfileBriefingFile{
		Key:         key,
		GeneratedAt: stamp,
		FactDigest:  digest,
		Briefing: BubaoProfileBriefing{
			Key:         key,
			TextVersion: bubaoProfileTextVersion,
			Day:         bubaoProfileToday(),
			Greeting:    "现成的卡",
			Suggestions: []BubaoProfileSuggestion{{
				Title:       "把「报表工具」做出一个能看的结果",
				Why:         "「报表工具」是最近还在动的那一个",
				Prompt:      "在「报表工具」里跑通一次。",
				ProjectPath: projects[0].Path,
				ProjectName: projects[0].Name,
			}},
			Source:      "rules",
			GeneratedAt: stamp,
		},
	}); err != nil {
		t.Fatal(err)
	}

	briefing, err := app.bubaoProfileBriefingNow()
	if err != nil {
		t.Fatal(err)
	}
	if briefing == nil {
		t.Fatal("card missing")
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	dim, ok := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	if !ok {
		t.Fatal("delivery preferences missing")
	}
	if got := dim.DisplayValue(); !strings.Contains(got, "产出清一色是文档") {
		t.Fatalf("delivery preferences = %q, want the card to have sedimented the artifact shape", got)
	}
}
