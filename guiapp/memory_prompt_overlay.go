package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func (h *IMMessageHandler) appendCurrentMemoryFacts(b *strings.Builder, userID string) {
	if h == nil || h.currentMemoryStore() == nil || b == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		userID = desktopUserID
	}
	strictOwner := isIsolatedAssistantSessionUserID(userID)
	facts := h.currentMemoryStore().UserFactSummaryForPrompt(memory.UserFactSummaryPromptOptions{
		Header:      "用户信息: ",
		MaxRunes:    400,
		OwnerID:     userID,
		StrictOwner: strictOwner,
	})
	b.WriteString(facts)
	// 人层画像渲染进**这条已有的偏好通道**（§10.2），不另开通道：
	// 通道的 600 字预算还在，画像占一部分，记忆偏好让出另一半。
	human := h.profileHumanLayerFor(userID, user.ShadowKindPreferenceOverlay, 600)
	preferenceBudget := 600
	if human != "" {
		preferenceBudget = 400
	}
	preferences := h.currentMemoryStore().UserPreferenceSummaryForPrompt(memory.UserPreferenceSummaryPromptOptions{
		Header:      "用户偏好与指令: ",
		MaxRunes:    preferenceBudget,
		OwnerID:     userID,
		StrictOwner: strictOwner,
	})
	if human != "" {
		preferences = mergeProfileHumanLayer(preferences, human, 600)
	}
	b.WriteString(preferences)
}
