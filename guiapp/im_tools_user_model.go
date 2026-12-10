package guiapp

// manage_user_model tool handler: allows users to view, correct, and reset
// individual profile dimensions in the dialectic user model.

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// getUserModel returns the profile model of one owner, lazily loading it.
// Returns nil if initialization fails.
//
// 每个 owner 一份（§12.1）：A 助手与 B 助手读到的是各自的画像。
func (h *IMMessageHandler) getUserModel(ownerID string) *user.Model {
	if h.app == nil {
		return nil
	}
	return h.app.userModelForOwner(ownerID)
}

// profileOwnerID resolves whose profile the current turn is about.
func (h *IMMessageHandler) profileOwnerID() string {
	if h == nil {
		return ""
	}
	if ownerID := h.currentRuntimeOrLegacyPolicyOwnerID(); ownerID != "" {
		return ownerID
	}
	if ownerID := h.legacyLastUserID(); ownerID != "" {
		return ownerID
	}
	return desktopUserID
}

// toolManageUserModel handles the manage_user_model tool call.
// Parameters:
//   - action (string, required): "view", "correct", or "reset"
//   - dimension (string, optional): the profile dimension to correct/reset
//   - value (string, optional): the new value for the dimension (required for "correct")
func (h *IMMessageHandler) toolManageUserModel(args map[string]interface{}) string {
	actionText := stringVal(args, "action")
	action := normalizeUserModelAction(actionText)
	if strings.TrimSpace(actionText) == "" {
		return "缺少 action 参数（可选值: view, correct, reset）"
	}

	model := h.getUserModel(h.profileOwnerID())
	if model == nil {
		return "用户画像模块未初始化"
	}

	switch action {
	case userModelActionView:
		return h.userModelView(model)
	case userModelActionCorrect:
		return h.userModelCorrect(model, args)
	case userModelActionReset:
		return h.userModelReset(model, args)
	default:
		return fmt.Sprintf("未知 action: %s（可选值: view, correct, reset）", action)
	}
}

// userModelView formats the current user profile as readable text.
func (h *IMMessageHandler) userModelView(model *user.Model) string {
	profile := model.GetProfile()

	var b strings.Builder
	b.WriteString("用户画像:\n\n")

	hasContent := false
	for _, name := range user.DimensionNames {
		dim, ok := user.ProfileDimension(profile, name)
		if !ok {
			continue
		}
		label := user.DimensionLabel(name)
		if label == "" {
			label = name
		}
		value := dim.DisplayValue()
		if value == "" {
			b.WriteString(fmt.Sprintf("- %s: (未设置)\n", label))
			continue
		}
		hasContent = true
		confirmed := ""
		if dim.UserConfirmed {
			confirmed = " [用户确认]"
		}
		b.WriteString(fmt.Sprintf("- %s: %s (置信度: %.2f)%s\n", label, value, dim.Confidence, confirmed))
		// Show last 3 evidence entries
		start := 0
		if len(dim.Evidence) > 3 {
			start = len(dim.Evidence) - 3
		}
		for _, ev := range dim.Evidence[start:] {
			b.WriteString(fmt.Sprintf("    证据: %s (%s, %s)\n", ev.Observation, ev.Source, ev.Timestamp.Format("2006-01-02")))
		}
	}

	if !hasContent {
		b.WriteString("\n所有维度均未设置。系统将在对话中逐步学习你的偏好。")
	}

	return b.String()
}

// userModelCorrect sets a dimension to a user-confirmed value.
func (h *IMMessageHandler) userModelCorrect(model *user.Model, args map[string]interface{}) string {
	dimension := stringVal(args, "dimension")
	if dimension == "" {
		return fmt.Sprintf("缺少 dimension 参数（可选值: %s）", strings.Join(user.DimensionNames, ", "))
	}

	value := stringVal(args, "value")
	if value == "" {
		return "缺少 value 参数"
	}

	if err := model.CorrectDimension(dimension, value); err != nil {
		return fmt.Sprintf("修正失败: %v", err)
	}

	if err := model.Save(); err != nil {
		return fmt.Sprintf("保存失败: %v", err)
	}

	return fmt.Sprintf("已将 %s 设置为: %s (置信度: 1.00, 用户确认)", dimension, value)
}

// userModelReset clears a dimension back to empty state.
func (h *IMMessageHandler) userModelReset(model *user.Model, args map[string]interface{}) string {
	dimension := stringVal(args, "dimension")
	if dimension == "" {
		return fmt.Sprintf("缺少 dimension 参数（可选值: %s）", strings.Join(user.DimensionNames, ", "))
	}

	if err := model.ResetDimension(dimension); err != nil {
		return fmt.Sprintf("重置失败: %v", err)
	}

	if err := model.Save(); err != nil {
		return fmt.Sprintf("保存失败: %v", err)
	}

	return fmt.Sprintf("已重置 %s", dimension)
}
