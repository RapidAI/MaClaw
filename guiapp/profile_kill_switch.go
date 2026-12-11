package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileHumanLayerFor returns the human-layer clauses for one owner.
//
// 人层渲染成一句句人话（§10.2），接进**已有的两个偏好通道** —— 布宝
// （`memory_prompt_overlay.go`）与 MBot（`desktop_bot_understand.go`），
// 不另开通道。shadow 模式下不返回内容，只把「本该注入什么」记进 shadow 日志。
//
// kind 是那条 shadow 记录归到哪一类：两个通道注入的是同一份画像，但
// **去处不同** —— 核对面要分得开哪一路会带上画像（`ShadowKindPreferenceOverlay`
// / `ShadowKindDesktopBot`）。
func (a *App) profileHumanLayerFor(ownerID string, kind string) string {
	if a == nil {
		return ""
	}
	if kind == "" {
		kind = user.ShadowKindPreferenceOverlay
	}
	if !user.ProfileModeInjects() {
		if user.ResolveProfileMode() == user.ProfileModeShadow {
			if model := a.userModelForOwner(ownerID); model != nil {
				if payload := model.FormatHumanLayer(); payload != "" {
					user.RecordShadow(user.ShadowEvent{
						Kind:    kind,
						OwnerID: ownerID,
						Payload: payload,
					})
				}
			}
		}
		return ""
	}
	model := a.userModelForOwner(ownerID)
	if model == nil {
		return ""
	}
	return model.FormatHumanLayer()
}

// profileHumanLayerFor is the handler-side view of the App helper.
func (h *IMMessageHandler) profileHumanLayerFor(ownerID string, kind string) string {
	if h == nil || h.app == nil {
		return ""
	}
	return h.app.profileHumanLayerFor(ownerID, kind)
}

// mergeProfileHumanLayer appends the human-layer clauses to an existing
// preference block and keeps the block inside its rune budget.
//
// 拼接形态与 `userPreferenceSummaryForPrompt` 一致：用 ` | ` 连接（§10.2）。
func mergeProfileHumanLayer(base string, human string, maxRunes int) string {
	human = strings.TrimSpace(human)
	if human == "" {
		return base
	}
	if maxRunes <= 0 {
		maxRunes = 600
	}
	// 人层是新的信号，先给它一半预算；剩下的留给原有的记忆偏好。
	humanRunes := []rune(human)
	humanBudget := maxRunes / 2
	if len(humanRunes) > humanBudget {
		human = string(humanRunes[:humanBudget])
		humanRunes = []rune(human)
	}
	base = strings.TrimRight(strings.TrimSpace(base), " |")
	baseBudget := maxRunes - len(humanRunes) - len([]rune(" | "))
	if baseBudget < 0 {
		return human
	}
	baseRunes := []rune(base)
	if len(baseRunes) > baseBudget {
		base = string(baseRunes[:baseBudget])
	}
	base = strings.TrimRight(strings.TrimSpace(base), " |")
	if base == "" {
		return human
	}
	return base + " | " + human
}

// userProfilePromptSection returns the profile section callback for one owner.
//
// 总开关（D33）：
//   - on     —— 注入画像；
//   - shadow —— 不注入，但把「本该注入什么」记进 shadow 日志，切 on 前逐条核对；
//   - off    —— 画像完全不参与。
func (h *IMMessageHandler) userProfilePromptSection(ownerID string) func() string {
	if h == nil {
		return nil
	}
	model := h.getUserModel(ownerID)
	if model == nil {
		return nil
	}
	if user.ProfileModeInjects() {
		return func() string { return model.FormatForPrompt() }
	}
	if user.ResolveProfileMode() == user.ProfileModeShadow {
		if payload := model.FormatForPrompt(); payload != "" {
			user.RecordShadow(user.ShadowEvent{
				Kind:    user.ShadowKindPromptProfile,
				OwnerID: ownerID,
				Payload: payload,
			})
		}
	}
	return nil
}
