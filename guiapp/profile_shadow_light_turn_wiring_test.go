package guiapp

// 轻量轮次的**接线**也要留对照记录（§19.43 步骤 2：期望每轮都有一条）。
//
// 上一条钉子验的是「记录函数本身记成什么 kind」；这一条验的是**真实接线**：
// 运行时轻量轮次走 `buildIMEntrySystemPrompt` 的 light 分支，那条分支
// **整条提示词都不带画像段** —— 接线漏了，对照面就又是「没有这一轮的记录」。

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// TestALightTurnWiredThroughTheRealPromptPathRecordsThatTheProfileIsNotInjected：
// 走真实的 `buildIMEntrySystemPrompt` 轻量分支，对照面必须多出一条
// `prompt_profile_skipped`。
func TestALightTurnWiredThroughTheRealPromptPathRecordsThatTheProfileIsNotInjected(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profileLightTurnBigProfile(t, app)
	h := &IMMessageHandler{app: app}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	// 影子事件环是**进程级**的：比记数，别去读「上一条是什么」。
	before := len(user.RecentShadowEvents(0))

	prompt := h.buildIMEntrySystemPrompt(IMUserMessage{
		UserID:   user.DesktopOwnerID,
		Platform: desktopPlatform,
		Text:     "Beijing weather",
	}, nil, &LoopContext{
		UserID:   user.DesktopOwnerID,
		Platform: desktopPlatform,
		Runtime: RuntimeContext{
			PolicyOwnerID:   user.DesktopOwnerID,
			WorkflowOwnerID: user.DesktopOwnerID,
			Execution: ExecutionProfile{
				Layer:         string(executionLayerLight),
				PromptProfile: "light",
				Reason:        "light turn",
			},
		},
	}, false, "", "", "", "")
	if prompt == "" {
		t.Fatal("light turn produced no prompt")
	}

	after := user.RecentShadowEvents(0)
	if len(after) != before+1 {
		t.Fatalf("轻量轮次后对照记录数 %d → %d —— 这一轮整条不带画像段，对照面必须留一条", before, len(after))
	}
	event := after[len(after)-1]
	if event.Kind != user.ShadowKindPromptProfileSkipped {
		t.Fatalf("轻量轮次记的 kind = %q，want %q", event.Kind, user.ShadowKindPromptProfileSkipped)
	}
	if event.OwnerID != user.DesktopOwnerID {
		t.Fatalf("记录的 owner = %q，want %q", event.OwnerID, user.DesktopOwnerID)
	}
}
