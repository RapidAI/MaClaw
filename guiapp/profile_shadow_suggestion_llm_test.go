package guiapp

// 没配模型时，shadow 档的「本该改哪一条建议」对照记录照样要记下来。
//
// 这条记录是切 on 判据 1 的一种（§17.1）：shadow 跑一段时间，逐条看「它
// 当时会把哪一条建议改掉」，确认没问题再切 on。
//
// 以前这道记录挂在**候选池**那条路上，而那条路的前一站是「布宝的模型配置
// 能不能解析出来」：没配模型时直接回退规则兜底，候选池不计算，记录也就没有。
// 于是**没配 LLM 的机器上（这台机器就是：LLM 的 url/model 都是空的），
// 这条对照记录永远出不来** —— 判据 1 的三种 kind 少了一种（§19.79）。
//
// 召回本来就不调模型（§11.4「召回是便宜的一步」）：这条记录要回答的是
// 「画像把哪一条改了」，与有没有模型无关。

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestProfileShadowSuggestionIsRecordedWithoutAnyLLM(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	// 这个用例的前提就是「这台机器没配模型」：布宝的 LLM 配置解析不出来。
	if _, ok := app.bubaoReplyLLMConfig(""); ok {
		t.Skip("a model is configured here; the LLM gate would not apply")
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "当前主线：报表工具", Timestamp: time.Now(), Source: "user"}
	if err := model.UpdateDimension(user.DimensionCurrentGoals, "报表工具", ev); err != nil {
		t.Fatal(err)
	}

	// 走 M8 建卡那条路（布宝建议）：画像命中了「报表工具」这个项目。
	app.bubaoProfileSuggest(context.Background(), stage4Profile())

	event, ok := user.LastShadowEvent(user.ShadowKindSuggestion)
	if !ok {
		t.Fatal("shadow mode recorded nothing about the suggestion the profile would change")
	}
	if !strings.Contains(event.Payload, "报表工具") {
		t.Fatalf("payload = %q, want the human-layer hit", event.Payload)
	}
}
