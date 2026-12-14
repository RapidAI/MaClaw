package guiapp

// 「卡片建出来 → M8 的结论沉淀进人层」这条链要**真的跑**（§9.3 路径一）。
//
// 这一条是上一批测试的护栏：沉淀函数写对了、测试也绿了，但它要是没人调，
// 就还是「看着在跑、其实没跑成」—— 机器层算出来的结论仍旧只留在那张卡上。

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 卡片那一路真的会沉淀：机层算出来的产出形态进了人层的交付偏好。
func TestBubaoProfileCardSedimentsIntoTheHumanLayer(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return sedimentTestProfile().Projects, ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	if _, err := app.bubaoProfileBriefingNow(); err != nil {
		t.Fatalf("briefing: %v", err)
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
