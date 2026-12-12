package guiapp

// 轻量轮次上画像**整段不注入** —— 对照面必须**每轮都有一条**（§19.43 步骤 2：
// 「期望每轮都有一条 `prompt_profile`」）。
//
// 两种「这一轮不注入」：
//
//   - **运行时轻量轮次**：整条提示词走另一条构造路（`buildLightIMSystemPrompt`），
//     **那条路里根本没有画像段** —— 对照面于是**没有这一轮的任何记录**；
//   - **bundle 轻量轮次 + 画像段超阈值**：画像段 ≥ 800 字节就整段丢掉
//     （`corelib/agent` 的 `ProfileSectionMaxBytesOnLightTurn`）—— 以前记成
//     `prompt_profile`，看不出这一轮其实没进。
//
// 以前这两种都看不出来：运维会把「没有记录」当成「画像是空的」，把「记了」当成
// 「画像每轮都在进」—— **两个方向都会看错**，而切 on 的判据就靠这份对照记录
// （§19.43 步骤 2、步骤 6）。

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileLightTurnBigProfile 写一份**画像段够大**的画像。
//
// 十条维度 × 十条取值 ≈ 1.3 KB > 800 字节的阈值 —— 轻量轮次上它会被整段丢掉。
func profileLightTurnBigProfile(t *testing.T, app *App) {
	t.Helper()
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	now := time.Now()
	for _, name := range user.DimensionNames {
		values := make([]string, 0, 10)
		times := map[string]time.Time{}
		for i := 1; i <= 10; i++ {
			value := fmt.Sprintf("%s-value-%02d", name, i)
			values = append(values, value)
			times[value] = now.Add(-time.Duration(10-i) * time.Hour)
		}
		if err := model.SetDimension(name, user.Dimension{
			Value:          values[0],
			Values:         values,
			Confidence:     0.8,
			UpdatedAt:      now,
			ValueUpdatedAt: times,
		}); err != nil {
			t.Fatalf("SetDimension(%s): %v", name, err)
		}
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	section := strings.TrimSpace(model.FormatForPrompt())
	if len(section) < agent.ProfileSectionMaxBytesOnLightTurn {
		t.Fatalf("画像段只有 %d 字节，达不到阈值 %d —— 这条用例测不到东西", len(section), agent.ProfileSectionMaxBytesOnLightTurn)
	}
}

// lastShadowEvent 返回最近一条对照记录。
func lastShadowEvent(t *testing.T) user.ShadowEvent {
	t.Helper()
	events := user.RecentShadowEvents(1)
	if len(events) != 1 {
		t.Fatal("没有记下对照记录")
	}
	return events[0]
}

// TestTheShadowRecordSaysWhenALightTurnWouldNotInjectTheProfile：轻量轮次上
// 画像段超阈值 → 记「本轮不注入」；完整轮次 → 照常记「会注入」。
func TestTheShadowRecordSaysWhenALightTurnWouldNotInjectTheProfile(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profileLightTurnBigProfile(t, app)
	h := &IMMessageHandler{app: app}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	// 轻量轮次：画像段超阈值 → 这一轮整段不注入。
	if section := h.userProfilePromptSection(user.DesktopOwnerID, true); section != nil {
		t.Fatal("shadow mode must not inject the profile")
	}
	event := lastShadowEvent(t)
	if event.Kind != user.ShadowKindPromptProfileSkipped {
		t.Fatalf("轻量轮次上画像段超阈值，记录的 kind = %q，want %q —— 这一轮其实没注入", event.Kind, user.ShadowKindPromptProfileSkipped)
	}

	// 完整轮次：照常注入，记录照旧是 prompt_profile。
	if section := h.userProfilePromptSection(user.DesktopOwnerID, false); section != nil {
		t.Fatal("shadow mode must not inject the profile")
	}
	event = lastShadowEvent(t)
	if event.Kind != user.ShadowKindPromptProfile {
		t.Fatalf("完整轮次上记录的 kind = %q，want %q", event.Kind, user.ShadowKindPromptProfile)
	}
}

// TestALightTurnStillRecordsThatTheProfileWouldNotBeInjected：运行时轻量轮次
// 整条提示词都不带画像段 —— 对照面**仍要有一轮一条**。
func TestALightTurnStillRecordsThatTheProfileWouldNotBeInjected(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profileLightTurnBigProfile(t, app)
	h := &IMMessageHandler{app: app}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	h.recordProfileSkippedForLightTurn(user.DesktopOwnerID)
	event := lastShadowEvent(t)
	if event.Kind != user.ShadowKindPromptProfileSkipped {
		t.Fatalf("轻量轮次记的 kind = %q，want %q", event.Kind, user.ShadowKindPromptProfileSkipped)
	}
	if !strings.Contains(event.Payload, "User Profile") {
		t.Fatalf("payload = %q —— 轻量轮次那条也要带上画像内容，运维才看得到画像长什么样", event.Payload)
	}
}

// TestTheLightTurnRecordDoesNotOpenTheStoreWhenTheProfileIsOff：off 档连画像
// 存储都不许碰（§19.63）—— 这一轮多出来的记录也不能把它开出来。
func TestTheLightTurnRecordDoesNotOpenTheStoreWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	h := &IMMessageHandler{app: app}
	t.Setenv(user.ProfileModeEnvVar, "off")
	// 影子事件环是**进程级**的：比记数，别去读「上一条是什么」。
	before := len(user.RecentShadowEvents(0))
	h.recordProfileSkippedForLightTurn(user.DesktopOwnerID)

	if after := len(user.RecentShadowEvents(0)); after != before {
		t.Fatalf("off 档不该记对照记录：记录数 %d → %d", before, after)
	}
	if _, err := os.Stat(app.userModelPath()); err == nil {
		t.Fatal("off 档不该凭空建出画像库")
	}
}
