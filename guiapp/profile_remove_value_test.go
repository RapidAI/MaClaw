package guiapp

// manage_user_model 的 remove 动作：删掉**某一条**取值（§19.111）。
//
// 以前只有 reset（整条维度清空）：用户明说「把雷区里 PDF 那条删掉」，别的雷区
// 跟着没了 —— 「删某一条」与「清空一维」是两件事。
//
// 判据在模型层（corelib/user/model.go 的 RemoveDimensionValue）；这一层钉的是
// **工具那条路**：认不认识这个动作、删的是不是只有那一条、删了有没有上云、
// off 档是不是真的不写。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileTabooValues 取一份画像里的雷区取值。
func profileTabooValues(t *testing.T, app *App) []string {
	t.Helper()
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	return model.GetProfile().Taboos.Values
}

// profileTabooHasValue 说雷区里有没有这一条。
func profileTabooHasValue(values []string, want string) bool {
	for _, value := range values {
		if strings.Contains(value, want) {
			return true
		}
	}
	return false
}

// seedProfileTaboo 写一条雷区（绕开工具，免得两次排推送混在一起）。
func seedProfileTaboo(t *testing.T, app *App, value string) {
	t.Helper()
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.ApplyCorrection(user.DimensionTaboos, value, user.Evidence{
		Observation: "用户明确纠正: " + value,
		Timestamp:   time.Now(),
		Source:      "user",
	}); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
}

// 删一条，别的留着。
func TestManageUserModelRemovesOnlyThatOneTaboo(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	seedProfileTaboo(t, app, "PDF")
	seedProfileTaboo(t, app, "竞品分析")

	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "remove",
		"dimension": user.DimensionTaboos,
		"value":     "PDF",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("remove failed: %s", out)
	}
	values := profileTabooValues(t, app)
	if profileTabooHasValue(values, "PDF") {
		t.Fatalf("删掉的那条还在：%v", values)
	}
	if !profileTabooHasValue(values, "竞品分析") {
		t.Fatalf("别的雷区被一起删了：%v", values)
	}
}

// 删掉的那一条要排上推送 —— 另一台机器还留着它的话，用户等于没删（§4.4）。
func TestManageUserModelRemoveSchedulesTheHubSync(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	seedProfileTaboo(t, app, "PDF")

	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "remove",
		"dimension": user.DimensionTaboos,
		"value":     "PDF",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("remove failed: %s", out)
	}
	if !profileSyncDirty(t, app, h.profileOwnerID()) {
		t.Fatal("删掉的那一条没有排上推送 —— 另一台机器还留着它")
	}
}

// 上云那份要带上墓碑：少了它，另一台机器推回来时那条禁令又活了。
func TestManageUserModelRemovePushesTheTombstone(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	seedProfileTaboo(t, app, "PDF")
	seedProfileTaboo(t, app, "竞品分析")

	if out := h.toolManageUserModel(map[string]interface{}{
		"action":    "remove",
		"dimension": user.DimensionTaboos,
		"value":     "PDF",
	}); strings.Contains(out, "失败") {
		t.Fatalf("remove failed: %s", out)
	}

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	doc, err := profileSyncDocument(model, "desktop-user")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "value_cleared_at") {
		t.Fatalf("上云那份没有墓碑：%s", doc)
	}
}

// 没有这一条 → 回执要说清楚，画像不许动。
//
// 假装删了比删错更坏：用户以为那条没了，于是照着它安排事情，而它还在画像里。
func TestManageUserModelRemoveSaysSoWhenThereIsNoSuchValue(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	seedProfileTaboo(t, app, "PDF")

	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "remove",
		"dimension": user.DimensionTaboos,
		"value":     "Rust",
	})
	if !strings.Contains(out, "没有") {
		t.Fatalf("回执 = %q, want it to say there is no such value", out)
	}
	values := profileTabooValues(t, app)
	if !profileTabooHasValue(values, "PDF") {
		t.Fatalf("没有这一条却动了画像：%v", values)
	}
	model := app.userModelForOwner(user.DesktopOwnerID)
	dim, ok := model.DimensionSnapshot(user.DimensionTaboos)
	if !ok {
		t.Fatal("读不到雷区")
	}
	if len(dim.ValueClearedAt) != 0 {
		t.Fatalf("没有这一条却留了墓碑：%v", dim.ValueClearedAt)
	}
}

// off 档：画像完全不参与，这条路也不例外（§18.1）。
func TestManageUserModelRemoveIsRefusedWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")
	h := &IMMessageHandler{app: app}

	seedProfileTaboo(t, app, "PDF")

	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "remove",
		"dimension": user.DimensionTaboos,
		"value":     "PDF",
	})
	if !strings.Contains(out, "关闭") {
		t.Fatalf("回执 = %q, want it to say the profile is off", out)
	}
	values := profileTabooValues(t, app)
	if !profileTabooHasValue(values, "PDF") {
		t.Fatalf("off 档删掉了画像：%v", values)
	}
}

// 模型很可能照着「删掉」的字面写 delete —— 认它比回一句「未知 action」省事。
func TestManageUserModelAcceptsDeleteAsAnAliasForRemove(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	seedProfileTaboo(t, app, "PDF")

	out := h.toolManageUserModel(map[string]interface{}{
		"action":    "delete",
		"dimension": user.DimensionTaboos,
		"value":     "PDF",
	})
	if strings.Contains(out, "失败") || strings.Contains(out, "未知 action") {
		t.Fatalf("delete 没有被当成 remove：%s", out)
	}
	values := profileTabooValues(t, app)
	if profileTabooHasValue(values, "PDF") {
		t.Fatalf("delete 没有删掉那一条：%v", values)
	}
}
