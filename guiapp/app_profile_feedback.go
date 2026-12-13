package guiapp

// Usage feedback feeds the profile (§10.4 / D14). Feedback is evidence, not a
// conclusion: one skipped suggestion only nudges confidence, it never turns
// into a taboo (D15).

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// ProfileFeedbackRequest carries one feedback signal.
type ProfileFeedbackRequest struct {
	// OwnerID is whose profile the signal belongs to (empty = desktop user).
	OwnerID string `json:"owner_id,omitempty"`
	// Signal is one of the five kinds: suggestion_accepted, suggestion_skipped,
	// deliverable_rewritten, direct_correction, completion_pattern.
	Signal string `json:"signal"`
	// Dimension is the profile dimension the signal feeds (optional when the
	// signal has a default dimension).
	Dimension string `json:"dimension,omitempty"`
	// Value is what was observed — the rewritten format, the correction, and
	// so on.
	Value string `json:"value,omitempty"`
	// Class is the suggestion class (schedule / finish / closeout /
	// visible-result / recent-visible). Suggestion signals carry the class
	// here instead of a raw value: the backend turns it into a work-pattern
	// phrase, so an internal key never lands in the profile.
	Class string `json:"class,omitempty"`
}

// RecordProfileFeedback writes one usage signal into the owner's profile.
//
// 回流只写证据不写结论：置信度 +0.1，不改已有结论；用户直接纠正的写成
// `user_confirmed`（§2.4）。画像系统关着（off）时这一整条不参与。
func (a *App) RecordProfileFeedback(req ProfileFeedbackRequest) error {
	if a == nil {
		return fmt.Errorf("app is unavailable")
	}
	if !user.ProfileModeCollects() {
		// off：画像完全不参与（§18.6）。
		return nil
	}
	signal := user.FeedbackSignal(strings.TrimSpace(req.Signal))
	if signal == "" {
		return fmt.Errorf("signal is required")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		ownerID = desktopUserID
	}
	// 任务页签身份（desktop-user:<path> / :task:<id>）的回流也写入桌面主档案。
	ownerID = profileOwnerForHumanLayer(ownerID)
	model := a.userModelForOwner(ownerID)
	if model == nil {
		return fmt.Errorf("profile model is unavailable")
	}
	// 建议类的信号带的是类别，不是画像词汇：后端把它翻成一句办事方式
	// （§10.4）。前端不自己编画像词汇 —— 两边各写一份，迟早对不上。
	value := strings.TrimSpace(req.Value)
	if class := strings.TrimSpace(req.Class); class != "" {
		if pattern := bubaoProfileClassWorkPattern(class); pattern != "" {
			value = pattern
		}
	}
	if err := model.RecordFeedback(signal, req.Dimension, value); err != nil {
		return err
	}
	if err := model.Save(); err != nil {
		return err
	}
	a.syncProfileState(ownerID)
	// 画像变了就推一份到 Hub（去抖、软失败）。
	a.ScheduleProfileSync(ownerID)
	if user.NormalizeOwnerID(ownerID) == user.DesktopOwnerID {
		a.notifyProfileConsumersChanged()
	}
	return nil
}
