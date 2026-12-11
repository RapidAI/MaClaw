package guiapp

// 总开关（§18.1）：off 模式下画像**完全不参与** —— manage_user_model
// 这条路也不例外。

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// off 模式下工具不许写画像。
//
// 以前工具照常写盘，而推送被开关挡掉：本地改了、云端没有，回执还说
// 「已设置」—— 用户以为改成了，其实只有本机改了（另一台机器读到的还是
// 老值）。off 的语义是「像今天一样」（§18.1），今天没有这个工具。
func TestManageUserModelCorrectIsRefusedWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	h := &IMMessageHandler{app: app}
	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "correct",
		"dimension": user.DimensionWorkPatterns,
		"value":     "先跑通",
	})
	if !strings.Contains(out, "关闭") {
		t.Fatalf("reply = %q, want it to say the profile is off", out)
	}

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.WorkPatterns.DisplayValue(); got != "" {
		t.Fatalf("off mode wrote a profile value: %q", got)
	}
}

// on 模式下工具照常工作 —— 这是上一条的护栏，别把纠正这条路也堵死。
func TestManageUserModelCorrectStillWorksWhenTheProfileIsOn(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	h := &IMMessageHandler{app: app}
	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "correct",
		"dimension": user.DimensionWorkPatterns,
		"value":     "先跑通",
	})
	if strings.Contains(out, "关闭") {
		t.Fatalf("reply = %q, want the correction to go through", out)
	}

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	profile := model.GetProfile()
	if got := profile.WorkPatterns.DisplayValue(); got != "先跑通" {
		t.Fatalf("value = %q, want %q", got, "先跑通")
	}
}
