package guiapp

// 「沟通方式 = 简短」这条画像，人层渲染与 M8 那张卡上都要看得见（§9.6）。
//
// 这一条以前只认得下五个**逐字相等**的取值 —— 而 §2.5 的主力路是 LLM 批量
// 抽取，写进画像的是一句自由文本（「回答要简短一些」），逐字相等认不出来
// → 这条画像在主力采集路上从来没生效过。

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// LLM 抽出来的自由文本也要认成「要短一点」。
//
// 反向也要钉住：用户要的是详细时，认错就把 Why 剪短了（§9.6）。
func TestProfileBriefWhyRecognizesExtractedFreeText(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		// 关键词表写进画像的那几个（老口径逐字相等）。
		{"简短", true},
		{"简洁", true},
		{"先给结论", true},
		{"结论先行", true},
		{"少说点", true},
		// LLM 批量抽取写进来的自由文本。
		{"回答要简短一些", true},
		{"说话简短点", true},
		{"以后都简短点", true},
		{"简洁明了，结论先行", true},
		{"不要啰嗦", true},
		// 反向：用户要的是详细，认错就把 Why 剪短了。
		{"详细一点", false},
		{"展开讲讲", false},
		{"回答要完整一些", false},
		{"多写点", false},
		// 短的那个词自己被否掉了。
		{"不要太简短", false},
		{"不用太简洁", false},
		// 否定的是「详细」不是「短」。
		{"先给结论，别写太详细", true},
	}
	for _, item := range cases {
		if got := bubaoProfileWantsBriefWhy([]string{item.value}); got != item.want {
			t.Fatalf("bubaoProfileWantsBriefWhy(%q) = %v, want %v", item.value, got, item.want)
		}
	}
}

// 规则兜底那条路（模型没配 / 超时 / 额度用尽）也要认「说得短一点」。
//
// 模型那条路上 Why 是模型写的，剪到 60 字；规则兜底这条路上 Why 是模板，
// 以前**一点没挂** BriefWhy —— 用户明说过的「简短」在降级时静默丢掉
// （§18.3 的降级只降质量，不降可用性）。
func TestProfileBriefWhyShortensTheRuleFallback(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	t.Setenv(user.ProfileModeEnvVar, "on")
	profile := bubaoProfileBuild(testProfileProjects(), "")

	_, plain, source, _ := app.bubaoProfileSuggest(context.Background(), profile)
	if source != "rules" {
		t.Fatalf("source = %q, want the rules fallback", source)
	}
	if len(plain) == 0 {
		t.Fatalf("suggestions = %d, want at least one", len(plain))
	}
	plainWhy := plain[0].Why

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "说话简短点", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", ev); err != nil {
		t.Fatal(err)
	}

	_, brief, source, _ := app.bubaoProfileSuggest(context.Background(), profile)
	if source != "rules" {
		t.Fatalf("source = %q, want the rules fallback", source)
	}
	if len(brief) != len(plain) {
		t.Fatalf("suggestions = %d, want one", len(brief))
	}
	if len([]rune(brief[0].Why)) >= len([]rune(plainWhy)) {
		t.Fatalf("沟通方式=简短，但规则兜底那句依据没有变短: %q vs %q", brief[0].Why, plainWhy)
	}
	// 剪短不许剪掉依据。
	project, ok := bubaoProfileProjectFor(brief[0], profile)
	if !ok {
		t.Fatal("剪短之后项目认不出来了")
	}
	if !bubaoProfileWhyGrounded(brief[0].Why, project, profile) {
		t.Fatalf("剪短之后 Why 没有依据了: %q", brief[0].Why)
	}
}
