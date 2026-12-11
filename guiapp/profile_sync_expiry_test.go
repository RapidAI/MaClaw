package guiapp

// 跨端合并：对方推来的新画像，本机那条已经过期 —— 合并后必须真的生效。
//
// 以前合并不看过期状态：过期标记原样留着，而 IsExpired 只看标记与 TTL，
// 于是对方刚推来的新目标在本机永远不进提示词 —— 跨端同步看起来成功了，
// 画像却一直没生效（§15.3：有新证据就该更新）。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileSyncFreshGoalDocument 造一份「另一台设备刚推上来的」云端文档：
// 一条新鲜的「当前主线与目标」。
func profileSyncFreshGoalDocument(t *testing.T, app *App) []byte {
	t.Helper()
	other, err := user.NewModelForOwner(app.userModelPath(), "desktop-user-fresh")
	if err != nil {
		t.Fatalf("other device model: %v", err)
	}
	defer other.Close()
	if err := other.UpdateDimension(user.DimensionCurrentGoals, "新目标", user.Evidence{
		Observation: "另一台设备学到的当前主线",
		Timestamp:   time.Now(),
		Source:      "llm",
	}); err != nil {
		t.Fatalf("other device dimension: %v", err)
	}
	document, err := profileSyncDocument(other, user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("other device document: %v", err)
	}
	return document
}

func TestProfileSyncPullRevivesExpiredLocalDimension(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 本机那条：30 天前推的「当前主线与目标」，早过了 14 天的时效。
	updated := time.Now().Add(-30 * 24 * time.Hour)
	deadline := updated.Add(14 * 24 * time.Hour)
	if err := model.SetDimension(user.DimensionCurrentGoals, user.Dimension{
		Value:      "旧目标",
		Confidence: 0,
		UpdatedAt:  updated,
		ExpiredAt:  &deadline,
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	hub := newProfileSyncFakeHub(t, profileSyncFreshGoalDocument(t, app))
	status, err := app.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.server.URL,
		HubToken: "test-token",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("pull failed: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("pull reported %q", status.Error)
	}

	// 拉回来的新目标必须真的进本机画像。
	prompt := model.FormatForPrompt()
	if !strings.Contains(prompt, "新目标") {
		t.Fatalf("拉回来的新目标没进本机画像: %q", prompt)
	}
	if strings.Contains(prompt, "旧目标") {
		t.Fatalf("过期的旧目标还在提示词里: %q", prompt)
	}
}
