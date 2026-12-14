package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func (h *IMMessageHandler) appendCurrentMemoryFacts(b *strings.Builder, userID string) {
	if h == nil || b == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		userID = desktopUserID
	}
	strictOwner := isIsolatedAssistantSessionUserID(userID)
	ms := h.currentMemoryStore()
	if ms != nil {
		facts := ms.UserFactSummaryForPrompt(memory.UserFactSummaryPromptOptions{
			Header:      "用户信息: ",
			MaxRunes:    400,
			OwnerID:     userID,
			StrictOwner: strictOwner,
		})
		b.WriteString(facts)
	}
	// 人层画像渲染进**这条已有的偏好通道**（§10.2），不另开通道：
	// 通道的 600 字预算还在，画像占一部分，记忆偏好让出另一半。
	human := h.profileHumanLayerFor(userID, user.ShadowKindPreferenceOverlay, 600)
	preferenceBudget := 600
	if human != "" {
		preferenceBudget = 400
	}
	var rawPreferences string
	if ms != nil {
		rawPreferences = ms.UserPreferenceSummaryForPrompt(memory.UserPreferenceSummaryPromptOptions{
			MaxRunes:    preferenceBudget,
			OwnerID:     userID,
			StrictOwner: strictOwner,
		})
	}
	merged := mergeProfileHumanLayer(rawPreferences, human, 600)
	if merged != "" {
		b.WriteString(memory.FormatUserPreferenceSummaryForPrompt(merged, memory.UserPreferenceSummaryPromptOptions{
			Header: "用户偏好与指令: ",
		}))
	}
}
