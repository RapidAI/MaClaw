package guiapp

import (
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileOwnerForHumanLayer maps desktop task-scoped session identities
// ("desktop-user:<absProjectPath>" and background turns
// "desktop-user:<absProjectPath>:task:<id>") back to user.DesktopOwnerID.
//
// 人层画像归属于「人」（desktop-user）而非单个任务目录：
//   - 任务页签读提示词与偏好层时必须能看到桌面主档案（沟通风格、雷区、工具/语言等），
//     不能对着空库从零开始；
//   - 任务页签里采集到的偏好与显式纠正必须立刻落入桌面主档案，让布宝、欢迎页、
//     MBot、设置页与其他任务都能立即生效；
//   - 外部 IM 用户（feishu:...、telegram:...）及专家/ACP 身份保持各自隔离。
func profileOwnerForHumanLayer(ownerID string) string {
	ownerID = user.NormalizeOwnerID(ownerID)
	if ownerID == user.DesktopOwnerID {
		return ownerID
	}
	if taskPathOfOwnerID(ownerID) != "" {
		return user.DesktopOwnerID
	}
	if rest, ok := strings.CutPrefix(ownerID, user.DesktopOwnerID+":"); ok {
		if idx := strings.Index(rest, ":task:"); idx > 0 {
			if filepath.IsAbs(rest[:idx]) {
				return user.DesktopOwnerID
			}
		}
	}
	return ownerID
}

// profileHumanLayerFor returns the human-layer clauses for one owner.
//
// 人层渲染成一句句人话（§10.2），接进**已有的两个偏好通道** —— 布宝
// （`memory_prompt_overlay.go`）与 MBot（`desktop_bot_understand.go`），
// 不另开通道。shadow 模式下不返回内容，只把「本该注入什么」记进 shadow 日志。
//
// kind 是那条 shadow 记录归到哪一类：两个通道注入的是同一份画像，但
// **去处不同** —— 核对面要分得开哪一路会带上画像（`ShadowKindPreferenceOverlay`
// / `ShadowKindDesktopBot`）。
//
// maxRunes 是那条通道的额度（布宝 600、MBot 300）：人层拿一半，剩下的留给
// 通道里原有的记忆偏好（§10.2）。它决定**裁到哪儿** —— 记录与注入用的是
// 同一把尺子（profileHumanLayerCut），所以对照面记的那一段就是真正会进
// 对话的那一段（§19.43 步骤 2）。
func (a *App) profileHumanLayerFor(ownerID string, kind string, maxRunes int) string {
	if a == nil {
		return ""
	}
	ownerID = profileOwnerForHumanLayer(ownerID)
	if kind == "" {
		kind = user.ShadowKindPreferenceOverlay
	}
	if !user.ProfileModeInjects() {
		if user.ResolveProfileMode() == user.ProfileModeShadow {
			if model := a.userModelForOwner(ownerID); model != nil {
				if payload := profileHumanLayerCut(bubaoProfileDropStaleRepeatWorkSummary(model.FormatHumanLayer()), maxRunes); payload != "" {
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
	return profileHumanLayerCut(bubaoProfileDropStaleRepeatWorkSummary(model.FormatHumanLayer()), maxRunes)
}

// profileHumanLayerFor is the handler-side view of the App helper.
func (h *IMMessageHandler) profileHumanLayerFor(ownerID string, kind string, maxRunes int) string {
	if h == nil || h.app == nil {
		return ""
	}
	return h.app.profileHumanLayerFor(ownerID, kind, maxRunes)
}

// profileHumanLayerCut 把人层裁到那条通道的额度里。
//
// 人层是新的信号，先给它一半预算；剩下的留给原有的记忆偏好（§10.2）。
//
// **裁剪点必须只有一处**：shadow 记的是「本该注入什么」，而真正注入的
// 就是裁过之后的那一段 —— 两处裁得不一样，对照面记的那一版与真正进对话的
// 那一版就不是同一段话，切 on 前的逐条核对（§19.43 步骤 2）核的是另一段。
// 布宝通道的额度是 600、MBot 是 300 —— 两条通道额度不同，裁出来的也不同，
// 所以两条 shadow 记录本来就该**各记各的**（§19.83）。
func profileHumanLayerCut(human string, maxRunes int) string {
	human = strings.TrimSpace(human)
	if human == "" {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = 600
	}
	humanBudget := maxRunes / 2
	if humanBudget <= 0 {
		return ""
	}
	humanRunes := []rune(human)
	if len(humanRunes) <= humanBudget {
		return human
	}
	// 裁完再去掉尾随空白：裁点正好落在空格上时，留着一个空格会让
	// 「记录的那一版」与「注入的那一版」差一个字符（§19.83）。
	return strings.TrimSpace(string(humanRunes[:humanBudget]))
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
	human = profileHumanLayerCut(human, maxRunes)
	humanRunes := []rune(human)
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
//   - off    —— 画像完全不参与（**连画像存储都不开**）。
func (h *IMMessageHandler) userProfilePromptSection(ownerID string, light bool) func() string {
	if h == nil {
		return nil
	}
	// 总开关**先**判（§18.1）：off 模式下画像**完全不参与** —— 连画像存储
	// 都不该开。
	//
	// 以前这里是先取模型再判开关：取模型会打开画像的 SQLite 存储（建表、
	// 补列、导旧档案），而这条路是**每轮组系统提示词都要走一遍**的 ——
	// off 模式下只要用户说一句话，`user_model.db` 就凭空出现在用户的数据
	// 目录里。「画像一个字都不写」也包括不在用户目录里造出一份出来
	// （§19.61 给诊断面立的是同一条规矩）。
	//
	// shadow 仍要取模型：它得把「本该注入什么」记进对照日志。shadow 下
	// 画像照常采集存储，存储本来就在，不算副作用。
	mode := user.ResolveProfileMode()
	if mode == user.ProfileModeOff {
		return nil
	}
	ownerID = profileOwnerForHumanLayer(ownerID)
	model := h.getUserModel(ownerID)
	if model == nil {
		return nil
	}
	if mode == user.ProfileModeOn {
		return func() string { return model.FormatForPrompt() }
	}
	// shadow：不注入，只把「本该注入什么」记进对照日志。
	if payload := model.FormatForPrompt(); payload != "" {
		kind := user.ShadowKindPromptProfile
		// 轻量轮次上，画像段超过阈值就**整段不注入**
		// （`corelib/agent` 的 `ProfileSectionMaxBytesOnLightTurn`）。记成
		// 「本轮不注入」那一条 —— 别让核对面以为它每一轮都进了提示词
		// （§19.86）。
		if light && len(strings.TrimSpace(payload)) >= agent.ProfileSectionMaxBytesOnLightTurn {
			kind = user.ShadowKindPromptProfileSkipped
		}
		user.RecordShadow(user.ShadowEvent{
			Kind:    kind,
			OwnerID: ownerID,
			Payload: payload,
		})
	}
	return nil
}

// recordProfileSkippedForLightTurn 记一条「这一轮不注入画像段」。
//
// 轻量轮次走的是**另一条**提示词构造路（`buildLightIMSystemPrompt`），
// **整条不带画像段** —— 对照面于是**没有这一轮的任何记录**。而 §19.43 步骤 2
// 明写「期望每轮都有一条 `prompt_profile`」：没有记录，运维会把「这一轮是
// 轻量轮次」误当成「画像是空的」（§19.86）。
//
// 只在 shadow 档记：off 档连画像存储都不许碰（§19.63），on 档是真的注入
// （对照日志是 shadow 档的东西）。
func (h *IMMessageHandler) recordProfileSkippedForLightTurn(ownerID string) {
	if h == nil || h.app == nil {
		return
	}
	if user.ResolveProfileMode() != user.ProfileModeShadow {
		return
	}
	ownerID = profileOwnerForHumanLayer(ownerID)
	model := h.getUserModel(ownerID)
	if model == nil {
		return
	}
	payload := model.FormatForPrompt()
	if payload == "" {
		return
	}
	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindPromptProfileSkipped,
		OwnerID: ownerID,
		Payload: payload,
	})
}
