package guiapp

// manage_user_model 的 correct 动作对**雷区维度**不能「替换 + 钉死」（D18 / §10.4）。
//
// 雷区是多值维度：一条一条加。用户说过「别用 PDF」，又说过「别再搞竞品分析」，
// 两条都要在；之后还能再加第三条。以前这个工具走 CorrectDimension：
//   - 多值维度**整体替换** → 之前那条被抹掉；
//   - 并且把维度钉成 user_confirmed → 采集端再记新雷区时 UpdateDimension 只补
//     证据、**不再加取值** → 用户以后说「以后别用 PPT」都进不了雷区，
//     雷区过滤对新雷区失效。
//
// 采集端那条路（corelib/user/correction.go）早就是对的（ApplyCorrection 对雷区
// 走 UpdateDimension，一条一条加、不钉）—— 这个工具绕开了它。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileTabooHas says whether the taboo set has this value.
func profileTabooHas(values []string, want string) bool {
	for _, value := range values {
		if strings.Contains(value, want) {
			return true
		}
	}
	return false
}

func TestManageUserModelCorrectAddsTabooWithoutPinningIt(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 用户先说过一条雷区（走采集端那条路：一条一条加）。
	if err := model.ApplyCorrection(user.DimensionTaboos, "PDF", user.Evidence{
		Observation: "用户明确纠正: PDF",
		Timestamp:   time.Now(),
		Source:      "user",
	}); err != nil {
		t.Fatal(err)
	}

	// 模型用工具补第二条雷区。
	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "correct",
		"dimension": "雷区与禁忌",
		"value":     "竞品分析",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("correct failed: %s", out)
	}

	profile := model.GetProfile()
	if !profileTabooHas(profile.Taboos.Values, "PDF") {
		t.Fatalf("the earlier taboo was wiped: %#v", profile.Taboos.Values)
	}
	if !profileTabooHas(profile.Taboos.Values, "竞品分析") {
		t.Fatalf("the new taboo did not land: %#v", profile.Taboos.Values)
	}
	// 雷区不许被钉死：钉住了以后就加不进新雷区了（D18）。
	if profile.Taboos.UserConfirmed {
		t.Fatal("the taboo dimension was pinned")
	}

	// 之后采集端再记一条雷区，也要进得去。
	if err := model.ApplyCorrection(user.DimensionTaboos, "PPT", user.Evidence{
		Observation: "用户明确纠正: PPT",
		Timestamp:   time.Now(),
		Source:      "user",
	}); err != nil {
		t.Fatal(err)
	}
	if !profileTabooHas(model.GetProfile().Taboos.Values, "PPT") {
		t.Fatalf("a later taboo was dropped: %#v", model.GetProfile().Taboos.Values)
	}
}

// 工具参数要同时接受新旧维度名（§3.3）：旧名认不出来，老用户那条维度就
// 改不动了（而且是静默的：读不到就当没设置）。
func TestManageUserModelAcceptsOldDimensionNames(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "correct",
		"dimension": "communication_style",
		"value":     "简短",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("correct failed: %s", out)
	}
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if got := model.GetProfile().CommunicationStyle.Value; got != "简短" {
		t.Fatalf("the old dimension name did not land: %q", got)
	}
}

// 其它维度的 correct 行为不变：仍然是替换 + 用户确认（§2.4 的规矩二）。
func TestManageUserModelCorrectStillPinsOtherDimensions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "correct",
		"dimension": "沟通方式",
		"value":     "简短",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("correct failed: %s", out)
	}
	profile := model.GetProfile()
	if profile.CommunicationStyle.Value != "简短" {
		t.Fatalf("communication style = %q", profile.CommunicationStyle.Value)
	}
	if !profile.CommunicationStyle.UserConfirmed {
		t.Fatal("an explicit correction must be user-confirmed")
	}
}
