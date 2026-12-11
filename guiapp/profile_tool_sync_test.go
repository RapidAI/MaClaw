package guiapp

// 用户用工具改画像 → 要上云；「直接纠正」不能把别的雷区抹掉。
//
// 工具那条路（manage_user_model 的 correct / reset）以前只落盘、不排推送：
// 用户最硬的一句纠正（user_confirmed）只停在本机 —— 另一台机器还留着旧值，
// 用户等于没改（§4.4：本地画像有更新就推一次；§6 跨端）。
//
// 另一扇「直接纠正」的门（回流信号 direct_correction）以前走 CorrectDimension
// —— 那对多值维度是**整体替换**：用户说过「别用 PDF」，再补一条「别再搞竞品
// 分析」，前一条当场没了。工具那条路早就绕开了这个坑（走 ApplyCorrection），
// 两扇门必须是同一套语义。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileSyncDirty 说这个 owner 的画像有没有排上推送。
func profileSyncDirty(t *testing.T, app *App, ownerID string) bool {
	t.Helper()
	state := app.profileSyncStateFor(ownerID)
	if state == nil {
		return false
	}
	app.profileSyncMu.Lock()
	defer app.profileSyncMu.Unlock()
	return state.dirty
}

// 工具纠正的那一句要排上推送。
func TestManageUserModelCorrectSchedulesTheHubSync(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	handler := &IMMessageHandler{app: app}

	out := handler.toolManageUserModel(map[string]interface{}{
		"action":    "correct",
		"dimension": "preferred_languages",
		"value":     "Python",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("correct failed: %s", out)
	}
	if !profileSyncDirty(t, app, handler.profileOwnerID()) {
		t.Fatal("用工具纠正的那一句没有排上推送 —— 另一台机器还留着旧值")
	}
}

// 重置也要上云：用户把一条偏好删掉了，另一台机器还留着它。
func TestManageUserModelResetSchedulesTheHubSync(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	handler := &IMMessageHandler{app: app}

	// 先直接写一条画像（绕开工具，免得两次排推送混在一起）。
	model := app.userModelForOwner(handler.profileOwnerID())
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", user.Evidence{
		Observation: "测试",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	out := handler.toolManageUserModel(map[string]interface{}{
		"action":    "reset",
		"dimension": "communication_style",
	})
	if strings.Contains(out, "失败") {
		t.Fatalf("reset failed: %s", out)
	}
	if !profileSyncDirty(t, app, handler.profileOwnerID()) {
		t.Fatal("重置没有排上推送 —— 另一台机器还留着那条画像")
	}
}

// 「直接纠正」这条回流信号不能把用户别的雷区抹掉。
func TestProfileDirectCorrectionAddsToTheTabooList(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	// 用户先说过一条雷区。
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.ApplyCorrection(user.DimensionTaboos, "PDF", user.Evidence{
		Observation: "用户明确纠正: PDF",
		Timestamp:   time.Now(),
		Source:      "user",
	}); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	// 又通过回流信号补了一条。
	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal:    string(user.FeedbackDirectCorrection),
		Dimension: user.DimensionTaboos,
		Value:     "竞品分析",
	}); err != nil {
		t.Fatalf("feedback: %v", err)
	}

	taboos := app.userModelForOwner(user.DesktopOwnerID).GetProfile().Taboos
	values := taboos.DisplayValue()
	if !strings.Contains(values, "PDF") {
		t.Fatalf("先说的那条雷区没了: %q", values)
	}
	if !strings.Contains(values, "竞品分析") {
		t.Fatalf("新加的那条雷区没进去: %q", values)
	}
}
