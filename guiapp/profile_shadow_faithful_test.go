package guiapp

// 对照面要**忠实**：shadow 记下来的那一段，就是切 on 之后真正进对话的那一段
// （§19.43 步骤 2：「逐条读：注入的那段人话对不对？」）。
//
// 人层这一面以前记的是**未裁**的那一版，而注入的那一版是按通道额度裁过的
// （布宝 600 → 人层拿一半 300；MBot 300 → 人层拿一半 150）。于是两件事同时
// 不成立：
//
//   - 两条通道记的是**同一段**，但注入的**不是同一段**（额度不同）；
//   - 记录的那一版与真正进对话的那一版**不是同一段**（裁的位置不同）。
//
// 后果很具体：切 on 之前照着对照记录核对，核的是一段**不会进对话**的话；
// 而真正进对话的那一段从来没人看过。
//
// 提示词那一面本来就是同一段（shadow 记 `FormatForPrompt()`，on 档注入的
// 也是它）—— 这一条一起钉住，别让将来两处分叉。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileShadowTestProfile 写一份**够长**的人层。
//
// 五条维度 × 十条取值（十条是条数上限，§19.77）≈ 380 字：超过布宝通道给人层
// 的那一半（300），也超过 MBot 的那一半（150）—— 裁剪真的会触发，钉子才咬得住。
func profileShadowTestProfile(t *testing.T, app *App) {
	t.Helper()
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	now := time.Now()
	for _, name := range []string{
		user.DimensionCommunicationStyle,
		user.DimensionWorkPatterns,
		user.DimensionDeliveryPreferences,
		user.DimensionToolPreferences,
		user.DimensionDomainExpertise,
	} {
		prefix := name[:3]
		values := make([]string, 0, 10)
		times := map[string]time.Time{}
		for i := 1; i <= 10; i++ {
			value := fmt.Sprintf("%s%02d", prefix, i)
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
}

// TestTheShadowRecordIsExactlyWhatWouldBeInjected：人层那条通道上，shadow
// 记的那一段 == on 档真正注入的那一段 == 真正被拼进通道的那一段。
func TestTheShadowRecordIsExactlyWhatWouldBeInjected(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profileShadowTestProfile(t, app)

	// shadow：记下「本该注入什么」，但一个字都不注入。
	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if got := app.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindPreferenceOverlay, 600); got != "" {
		t.Fatalf("shadow mode injected the human layer: %q", got)
	}
	recorded, ok := user.LastShadowEvent(user.ShadowKindPreferenceOverlay)
	if !ok {
		t.Fatal("no shadow record for the 布宝 channel")
	}

	// on：真正注入的是哪一段。
	t.Setenv(user.ProfileModeEnvVar, "on")
	injected := app.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindPreferenceOverlay, 600)
	if recorded.Payload != injected {
		t.Fatalf("对照面记的那一段与真正注入的那一段不是同一段：\nshadow: %q\non:    %q", recorded.Payload, injected)
	}
	// 真正进对话的那一段里，人层是原样拼进去的。
	merged := mergeProfileHumanLayer("用户偏好与指令: 偏好文档", injected, 600)
	if !strings.Contains(merged, injected) {
		t.Fatalf("人层没有被原样拼进通道：merged=%q injected=%q", merged, injected)
	}
}

// TestTheTwoChannelsRecordTheirOwnVersion：两条通道额度不同（600 / 300），
// 裁出来的两段就该不一样 —— 文档说的是「两条通道各记各的」（§19.43 步骤 2）。
func TestTheTwoChannelsRecordTheirOwnVersion(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profileShadowTestProfile(t, app)

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if got := app.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindPreferenceOverlay, 600); got != "" {
		t.Fatalf("shadow mode injected the human layer: %q", got)
	}
	if got := app.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindDesktopBot, 300); got != "" {
		t.Fatalf("shadow mode injected the human layer: %q", got)
	}

	overlay, ok := user.LastShadowEvent(user.ShadowKindPreferenceOverlay)
	if !ok {
		t.Fatal("no shadow record for the 布宝 channel")
	}
	bot, ok := user.LastShadowEvent(user.ShadowKindDesktopBot)
	if !ok {
		t.Fatal("no shadow record for the MBot channel")
	}
	if overlay.Payload == bot.Payload {
		t.Fatalf("两条通道额度不同（600 / 300），记录却一模一样：%q", overlay.Payload)
	}
	if len([]rune(bot.Payload)) >= len([]rune(overlay.Payload)) {
		t.Fatalf("MBot 那条（%d 字）不该比布宝那条（%d 字）长", len([]rune(bot.Payload)), len([]rune(overlay.Payload)))
	}
	// 同一段话裁在不同位置 → 短的那条是长的那条的前缀。
	if !strings.HasPrefix(overlay.Payload, bot.Payload) {
		t.Fatalf("两条记录不是同一段话裁出来的：\nbot:    %q\noverlay: %q", bot.Payload, overlay.Payload)
	}
}

// TestThePromptShadowRecordIsWhatWouldBeInjected：提示词那一面同样要忠实。
func TestThePromptShadowRecordIsWhatWouldBeInjected(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	profileShadowTestProfile(t, app)
	h := &IMMessageHandler{app: app}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if section := h.userProfilePromptSection(user.DesktopOwnerID, false); section != nil {
		t.Fatal("shadow mode must not inject the profile")
	}
	recorded, ok := user.LastShadowEvent(user.ShadowKindPromptProfile)
	if !ok {
		t.Fatal("no shadow record for the prompt section")
	}

	t.Setenv(user.ProfileModeEnvVar, "on")
	section := h.userProfilePromptSection(user.DesktopOwnerID, false)
	if section == nil {
		t.Fatal("on mode must inject the profile")
	}
	if recorded.Payload != section() {
		t.Fatalf("对照面记的那一段与真正注入的那一段不是同一段：\nshadow: %q\non:    %q", recorded.Payload, section())
	}
}

// TestProfileHumanLayerCutIsTheSameWhereverItIsCalled：裁剪点落在空格上时，
// 「记录的那一版」与「注入的那一版」仍要是同一版。
//
// 逐个额度试一遍 —— 空格落在哪个额度上是不确定的，写死一个额度只能盖住
// 其中一种情形。
func TestProfileHumanLayerCutIsTheSameWhereverItIsCalled(t *testing.T) {
	human := "沟通方式：说话简短，先给结论 | 办事偏好：先跑通再写文档 | 交付偏好：给 PDF，放桌面"
	for budget := 1; budget <= 60; budget++ {
		maxRunes := budget * 2
		cut := profileHumanLayerCut(human, maxRunes)
		// 注入那一路：merge 自己还会再裁一次 —— 两次裁必须落在同一处。
		merged := mergeProfileHumanLayer("用户偏好与指令: 偏好文档", cut, maxRunes)
		if cut == "" {
			continue
		}
		if !strings.Contains(merged, cut) {
			t.Fatalf("额度 %d：人层没有被原样拼进通道：cut=%q merged=%q", budget, cut, merged)
		}
	}
}
