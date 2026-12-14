package guiapp

// manage_user_model tool handler: allows users to view, correct, and reset
// individual profile dimensions in the dialectic user model.

import (
	"fmt"
	"strings"
	"time"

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
		return profileOwnerForHumanLayer(ownerID)
	}
	if ownerID := h.legacyLastUserID(); ownerID != "" {
		return profileOwnerForHumanLayer(ownerID)
	}
	return desktopUserID
}

// toolManageUserModel handles the manage_user_model tool call.
// Parameters:
//   - action (string, required): "view", "correct", "reset", or "remove"
//   - dimension (string, optional): the profile dimension to correct/reset/remove
//   - value (string, optional): the new value for the dimension (required for
//     "correct"); the value to delete (required for "remove")
func (h *IMMessageHandler) toolManageUserModel(args map[string]interface{}) string {
	actionText := stringVal(args, "action")
	action := normalizeUserModelAction(actionText)
	if strings.TrimSpace(actionText) == "" {
		return "缺少 action 参数（可选值: view, correct, reset, remove）"
	}

	// 总开关（§18.1）：off 模式下画像**完全不参与** —— 工具这条路也
	// 不例外。以前这里照常写盘，而推送被开关挡掉：本地改了、云端没有，
	// 回执还说「已设置」—— 用户以为改成了，其实只有本机改了。
	if !user.ProfileModeCollects() {
		if user.ProfileModeFromEnv() {
			return "用户画像当前处于关闭状态（MACLAW_PROFILE=off），本操作未生效"
		}
		return "用户画像当前处于关闭状态（可在「设置 → 用户数据」中开启），本操作未生效"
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
	case userModelActionRemove:
		return h.userModelRemove(model, args)
	default:
		return fmt.Sprintf("未知 action: %s（可选值: view, correct, reset, remove）", action)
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
		tags := ""
		if dim.UserConfirmed {
			tags += " [用户确认]"
		}
		if dim.IsExpired(time.Now(), user.DimensionTTL(name)) {
			tags += " [已过期]"
		}
		b.WriteString(fmt.Sprintf("- %s: %s (置信度: %.2f)%s\n", label, value, dim.Confidence, tags))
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

// scheduleProfileSyncForModel 排一次上云推送。
//
// 用户用工具纠正/重置的那一句是最硬的一句（user_confirmed）—— 它不能只停在
// 本机：另一台机器还留着旧值，用户等于没改（§4.4：本地画像有更新就推一次；
// §6 跨端：机器 A 写画像 → 机器 B 能读到）。
func (h *IMMessageHandler) scheduleProfileSyncForModel(model *user.Model) {
	if h == nil || h.app == nil || model == nil {
		return
	}
	ownerID := strings.TrimSpace(model.OwnerID())
	if ownerID == "" {
		ownerID = h.profileOwnerID()
	}
	h.app.syncProfileState(ownerID)
	h.app.ScheduleProfileSync(ownerID)
	if user.NormalizeOwnerID(ownerID) == user.DesktopOwnerID {
		h.app.notifyProfileConsumersChanged()
	}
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

	// 走 ApplyCorrection，而不是直接 CorrectDimension。
	//
	// 雷区是**多值**维度：一条一条加（D18）。CorrectDimension 对多值维度是
	// **整体替换** —— 用户说过「别用 PDF」，模型再用这个工具补一条
	// 「别再搞竞品分析」，前一条当场没了。而且它把维度钉成 user_confirmed，
	// 钉住了以后采集端就加不进新雷区了（UpdateDimension 见到 user_confirmed
	// 只补证据、不动结论）—— 用户以后说「以后别用 PPT」都进不了雷区，
	// 雷区过滤对新雷区失效。
	//
	// 其它维度照旧是「替换 + 用户确认」（§2.4 的规矩二）。
	canonical := user.CanonicalDimensionName(dimension)
	isTaboo := canonical == user.DimensionTaboos
	if err := model.ApplyCorrection(canonical, value, user.Evidence{
		Observation: fmt.Sprintf("用户明确纠正: %s", value),
		Timestamp:   time.Now(),
		Source:      "user",
	}); err != nil {
		return fmt.Sprintf("修正失败: %v", err)
	}

	if err := model.Save(); err != nil {
		return fmt.Sprintf("保存失败: %v", err)
	}
	// 画像变了就推一份到 Hub（去抖、软失败）——
	// 用户用工具纠正的那一句是最硬的一句（user_confirmed），它不能只停在本机：
	// 另一台机器还留着旧值，用户等于没改（§4.4：本地画像有更新就推一次）。
	h.scheduleProfileSyncForModel(model)

	if isTaboo {
		// 雷区是**加一条**，不是「设置成」—— 话要说准。
		return fmt.Sprintf("已加入雷区: %s", value)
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
	// 重置也要上云：用户把一条偏好删掉了，另一台机器还留着它（§4.4）。
	h.scheduleProfileSyncForModel(model)

	return fmt.Sprintf("已重置 %s", dimension)
}

// userModelRemove 删掉一个维度里的**某一条**取值（§19.111）。
//
// reset 是整条维度清空，这一条是「把雷区里 PDF 那条删掉」—— 别的取值留着。
//
// 判据在模型层（corelib/user/model.go 的 RemoveDimensionValue）：按**匹配键**
// 认「是哪一条」（雷区按折词后的关键词算，与消费端卡候选的是同一个词），
// 归一后再比一次（画像里存着「Go」，用户说的可能是「golang」）；删掉的
// 那一件留**逐值墓碑**，跨端合并时不会复活（§19.109）。
func (h *IMMessageHandler) userModelRemove(model *user.Model, args map[string]interface{}) string {
	dimension := stringVal(args, "dimension")
	if dimension == "" {
		return fmt.Sprintf("缺少 dimension 参数（可选值: %s）", strings.Join(user.DimensionNames, ", "))
	}

	value := stringVal(args, "value")
	if value == "" {
		return "缺少 value 参数（要删掉的是哪一条）"
	}

	result, err := model.RemoveDimensionValue(dimension, value, user.Evidence{
		Observation: fmt.Sprintf("用户明确删除: %s", value),
		Timestamp:   time.Now(),
		Source:      "user",
	})
	if err != nil {
		return fmt.Sprintf("删除失败: %v", err)
	}

	// 没有这一条 → 说清楚现在有什么。假装删了比删错更坏：用户以为那条
	// 没了，于是照着它安排事情，而它还在画像里。
	if len(result.Removed) == 0 {
		current := "（空）"
		if len(result.Remaining) > 0 {
			current = strings.Join(result.Remaining, "、")
		}
		return fmt.Sprintf("%s 里没有「%s」这一条（现在有: %s）", dimension, value, current)
	}

	if err := model.Save(); err != nil {
		return fmt.Sprintf("保存失败: %v", err)
	}
	// 删掉了也要上云：另一台机器还留着那一条的话，用户等于没删（§4.4）。
	// 墓碑跟着走 —— 多值维度合并取并集，没有墓碑那条会被推回来复活。
	h.scheduleProfileSyncForModel(model)

	removed := strings.Join(result.Removed, "、")
	if result.Cleared {
		// 单值维度只有一条取值：删掉它等于清掉整条。
		return fmt.Sprintf("已删掉 %s 的那一条: %s（这一维只有一条取值，已整条清空）", dimension, removed)
	}
	if len(result.Remaining) > 0 {
		return fmt.Sprintf("已从 %s 删掉: %s（还剩: %s）", dimension, removed, strings.Join(result.Remaining, "、"))
	}
	return fmt.Sprintf("已从 %s 删掉: %s", dimension, removed)
}
