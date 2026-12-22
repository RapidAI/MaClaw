package guiapp

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/security"
)

// criticalRiskConfirmResponse is sent on the response channel when the user
// answers the confirmation prompt.
type criticalRiskConfirmResponse struct {
	Confirmed bool
}

// pendingCriticalConfirmEntry holds the state for a single pending confirmation.
//
// LIFECYCLE: The entry is owned by a dedicated cleanup goroutine that fires
// after confirmTimeout. This decouples the confirmation lifecycle from the
// caller's context/goroutine — the key design invariant.
//
// Three actors interact with the entry:
//   - confirmCriticalRiskSkill (creator): stores entry, blocks on Ch
//   - ResolveCriticalConfirm (user click): sends response on Ch, deletes entry
//   - cleanup goroutine (timeout): closes Ch, deletes entry
//
// The resolved flag (atomic CAS) ensures exactly one actor wins the race
// to operate on the channel. The loser returns early without touching Ch.
type pendingCriticalConfirmEntry struct {
	Ch       chan criticalRiskConfirmResponse
	resolved int32 // 0 = pending, 1 = resolved; atomic CAS guards channel ops
	mu       sync.RWMutex
	timer    *time.Timer
	// Prompt is the text shown to the person. MCP lists it so a caller can
	// decide without the desktop dialog. It is not part of the resolve race.
	Prompt string
	// Owner is the session that opened this prompt. MCP only offers the
	// command on that session's task.
	Owner string
}

func (e *pendingCriticalConfirmEntry) setPrompt(prompt string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.Prompt = prompt
	e.mu.Unlock()
}

func (e *pendingCriticalConfirmEntry) promptText() string {
	if e == nil {
		return ""
	}
	e.mu.RLock()
	prompt := e.Prompt
	e.mu.RUnlock()
	return prompt
}

func (e *pendingCriticalConfirmEntry) setTimer(t *time.Timer) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.timer = t
	e.mu.Unlock()
}

func (e *pendingCriticalConfirmEntry) stopTimer() {
	if e == nil {
		return
	}
	e.mu.Lock()
	t := e.timer
	e.timer = nil
	e.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

// tryResolve atomically transitions the entry from pending to resolved.
// Returns true if this caller won the race (and should operate on Ch).
// Returns false if another actor already resolved the entry.
func (e *pendingCriticalConfirmEntry) tryResolve() bool {
	if !atomic.CompareAndSwapInt32(&e.resolved, 0, 1) {
		return false
	}
	e.stopTimer()
	return true
}

const confirmTimeout = 120 * time.Second

var skillConfirmIDCounter uint64

func nextSkillConfirmID(prefix string) string {
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UnixNano(), atomic.AddUint64(&skillConfirmIDCounter, 1))
}

// buildSkillRiskPrompt formats a confirmation prompt for a risky skill
// installation. It is shared by IM-driven and manual desktop installs.
func buildSkillRiskPrompt(skillName, source string, level security.RiskLevel, factors []string) string {
	return buildSkillRiskPromptForLang("en", skillName, source, level, factors)
}

func buildSkillRiskPromptForLang(lang, skillName, source string, level security.RiskLevel, factors []string) string {
	kind := normalizeSkillConfirmLangKind(lang)
	var sb strings.Builder
	if kind.IsChinese() {
		fmt.Fprintf(&sb, "%s\n", localizeSkillRiskWarning(kind, skillName, source, level))
	} else {
		fmt.Fprintf(&sb, pickUI(string(kind), "Security warning: Skill %q from %s was assessed as %s risk.\n", "安全警告：Skill %q（来源：%s）被评估为%s风险。\n", "安全警告：Skill %q（來源：%s）被評估為%s風險。\n"), skillName, source, localizeRiskLevel(kind, level))
	}
	if len(factors) > 0 {
		if kind == appLanguageZhHant {
			sb.WriteString("\n風險因素：\n")
		} else if kind == appLanguageZhHans {
			sb.WriteString("\n风险因素：\n")
		} else {
			sb.WriteString(pickUI(string(kind), "\nRisk factors:\n", "\n风险因素：\n", "\n風險因素：\n"))
		}
		for _, f := range factors {
			fmt.Fprintf(&sb, "  - %s\n", localizeSkillRiskFactor(kind, f))
		}
	}
	if kind == appLanguageZhHant {
		sb.WriteString("\n是否允許安裝此 Skill？\n")
	} else if kind == appLanguageZhHans {
		sb.WriteString("\n是否允许安装此 Skill？\n")
	} else {
		sb.WriteString(pickUI(string(kind), "\nDo you want to allow this skill installation?\n", "\n是否允许安装此 Skill？\n", "\n是否允許安裝此 Skill？\n"))
	}
	return sb.String()
}

func localizeSkillRiskWarning(lang appLanguageKind, skillName, source string, level security.RiskLevel) string {
	if lang == appLanguageZhHant {
		return fmt.Sprintf("安全警告：Skill %q（來源：%s）被評估為%s風險。", skillName, source, localizeRiskLevel(lang, level))
	}
	return fmt.Sprintf("安全警告：Skill %q（来源：%s）被评估为%s风险。", skillName, source, localizeRiskLevel(lang, level))
}

func localizeSkillRiskFactor(lang appLanguageKind, factor string) string {
	factor = strings.TrimSpace(factor)
	if factor == "" || lang.IsEnglish() {
		return factor
	}
	if lang.IsMongolian() {
		if strings.HasPrefix(factor, "threat pattern [") && strings.HasSuffix(factor, " matched") {
			body := strings.TrimSuffix(strings.TrimPrefix(factor, "threat pattern ["), " matched")
			if idx := strings.Index(body, "]: "); idx >= 0 {
				category := body[:idx]
				pattern := body[idx+3:]
				return fmt.Sprintf(pickUI(string(lang), "threat pattern [%s]: %s matched", "威胁模式 [%s]：%s 已匹配", "威脅模式 [%s]：%s 已匹配"), localizeRiskCategory(lang, category), pattern)
			}
		}
		if strings.HasPrefix(factor, "community trust level: ") {
			body := strings.TrimPrefix(factor, "community trust level: ")
			parts := strings.Split(body, " escalated to ")
			if len(parts) == 2 {
				from := localizeRiskLevel(lang, security.RiskLevel(strings.TrimSpace(parts[0])))
				to := localizeRiskLevel(lang, security.RiskLevel(strings.TrimSpace(parts[1])))
				return fmt.Sprintf(pickUI(string(lang), "community trust level: %s escalated to %s", "社区信任级别：%s升级为%s", "社群信任級別：%s升級為%s"), from, to)
			}
			return pickUI(string(lang), "community trust level: ", "社区信任级别：", "社群信任級別：") + body
		}
		return factor
	}
	if strings.HasPrefix(factor, "threat pattern [") && strings.HasSuffix(factor, " matched") {
		body := strings.TrimSuffix(strings.TrimPrefix(factor, "threat pattern ["), " matched")
		if idx := strings.Index(body, "]: "); idx >= 0 {
			category := body[:idx]
			pattern := body[idx+3:]
			if lang == appLanguageZhHant {
				return fmt.Sprintf("威脅模式 [%s]：%s 已匹配", localizeRiskCategory(lang, category), pattern)
			}
			return fmt.Sprintf("威胁模式 [%s]：%s 已匹配", localizeRiskCategory(lang, category), pattern)
		}
	}
	if strings.HasPrefix(factor, "community trust level: ") {
		body := strings.TrimPrefix(factor, "community trust level: ")
		parts := strings.Split(body, " escalated to ")
		if len(parts) == 2 {
			from := localizeRiskLevel(lang, security.RiskLevel(strings.TrimSpace(parts[0])))
			to := localizeRiskLevel(lang, security.RiskLevel(strings.TrimSpace(parts[1])))
			if lang == appLanguageZhHant {
				return fmt.Sprintf("社群信任級別：%s升級為%s", from, to)
			}
			return fmt.Sprintf("社区信任级别：%s升级为%s", from, to)
		}
		if lang == appLanguageZhHant {
			return "社群信任級別：" + body
		}
		return "社区信任级别：" + body
	}
	return factor
}

func localizeSkillRiskFactors(lang string, factors []string) []string {
	if len(factors) == 0 {
		return factors
	}
	kind := normalizeSkillConfirmLangKind(lang)
	localized := make([]string, 0, len(factors))
	for _, factor := range factors {
		localized = append(localized, localizeSkillRiskFactor(kind, factor))
	}
	return localized
}

func localizeRiskCategory(lang appLanguageKind, category string) string {
	if !strings.EqualFold(strings.TrimSpace(category), "injection") || lang.IsEnglish() {
		return category
	}
	return pickUI(string(lang), "injection", "注入", "注入")
}

func localizeRiskLevel(lang appLanguageKind, level security.RiskLevel) string {
	value := strings.ToLower(strings.TrimSpace(string(level)))
	switch security.RiskLevel(value) {
	case security.RiskLow:
		return pickUI(string(lang), value, "低", "低")
	case security.RiskMedium:
		return pickUI(string(lang), value, "中", "中")
	case security.RiskHigh:
		return pickUI(string(lang), value, "高", "高")
	case security.RiskCritical:
		return pickUI(string(lang), value, "严重", "嚴重")
	default:
		return strings.TrimSpace(string(level))
	}
}

func normalizeSkillConfirmLangKind(lang string) appLanguageKind {
	if strings.TrimSpace(lang) == "" {
		return appLanguageZhHans
	}
	return normalizeAppLanguageKind(lang)
}

func (h *IMMessageHandler) skillConfirmLang() string {
	if h != nil && h.app != nil {
		return h.app.skillConfirmLang()
	}
	return string(appLanguageZhHans)
}

func (d *CapabilityGapDetector) skillConfirmLang() string {
	if d != nil && d.app != nil {
		return d.app.skillConfirmLang()
	}
	return string(appLanguageZhHans)
}

func (a *App) skillConfirmLang() string {
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil {
			return normalizeSkillConfirmLangKind(cfg.Language).TranslationTag()
		}
	}
	return string(appLanguageZhHans)
}

func localizedSkillInstallActionLabels(lang string) (confirmLabel, rejectLabel string) {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return pickUI(lang, "Confirm install", "确认安装", "確認安裝"),
		pickUI(lang, "Reject install", "拒绝安装", "拒絕安裝")
}

func localizedSkillInstallResultMessage(lang, skillName string, success bool, errText string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	if success {
		return fmt.Sprintf(pickUI(lang, "Skill %q installed successfully.", "Skill「%s」安装成功。", "Skill「%s」安裝成功。"), skillName)
	}
	return fmt.Sprintf(pickUI(lang, "Skill %q was not installed successfully: %s", "Skill「%s」安装未成功：%s", "Skill「%s」安裝未成功：%s"), skillName, errText)
}

func localizedSkillInstallRejectedMessage(lang, skillName string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "Skill %q was rejected and not installed.", "Skill %q 已拒绝安装。", "Skill %q 已拒絕安裝。"), skillName)
}

func localizedSkillInstallBlockedMessage(lang, skillName string, beforeInstall bool) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	if beforeInstall {
		return fmt.Sprintf(pickUI(lang, "Skill %q was blocked by current security policy before installation.", "Skill %q 已在安装前被当前安全策略阻止。", "Skill %q 已在安裝前被目前安全策略封鎖。"), skillName)
	}
	return fmt.Sprintf(pickUI(lang, "Skill %q was blocked by current security policy and not installed.", "Skill %q 已被当前安全策略阻止，未安装。", "Skill %q 已被目前安全策略封鎖，未安裝。"), skillName)
}

func localizedSkillInstallSuccessSummary(lang, skillName, description, source, trustLevel string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "Skill %q installed successfully\nDescription: %s\nSource: %s\nTrust level: %s\n", "已成功安装 Skill「%s」\n描述：%s\n来源：%s\n信任等级：%s\n", "已成功安裝 Skill「%s」\n描述：%s\n來源：%s\n信任等級：%s\n"), skillName, description, source, trustLevel)
}

func localizedSkillInstallAutoRunStarting(lang, skillName string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "\nRunning Skill %q now...\n", "\n正在立即执行 Skill「%s」...\n", "\n正在立即執行 Skill「%s」...\n"), skillName)
}

func localizedSkillInstallRunHint(lang, skillName string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "\nYou can run it with manage_skill(action=\"run\", name=\"%s\")", "\n可以使用 manage_skill(action=\"run\", name=\"%s\") 执行", "\n可以使用 manage_skill(action=\"run\", name=\"%s\") 執行"), skillName)
}

func localizedSkillInstallReviewStatus(lang, summary string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "Waiting for security review confirmation: %s", "正在等待安全审查确认：%s", "正在等待安全審查確認：%s"), summary)
}

func localizedSkillInstallNoConfirmationStatus(lang, skillName string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "No confirmation channel available; current policy records and allows Skill %s.", "没有可用的确认通道；当前策略将记录并允许 Skill %s。", "沒有可用的確認通道；目前策略將記錄並允許 Skill %s。"), skillName)
}

func localizedSkillInstallScanRejectedError(lang string, github bool) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	if github {
		return pickUI(lang, "GitHub Skill security review did not pass; automatic installation was rejected", "GitHub Skill 安全审查未通过，已拒绝自动安装", "GitHub Skill 安全審查未通過，已拒絕自動安裝")
	}
	return pickUI(lang, "Skill security review did not pass; automatic installation was rejected", "Skill 安全审查未通过，已拒绝自动安装", "Skill 安全審查未通過，已拒絕自動安裝")
}

func localizedSkillInstallInstallingStatus(lang, skillName string, github bool) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	if github {
		return fmt.Sprintf(pickUI(lang, "Installing Skill from GitHub: %s ...", "正在从 GitHub 安装 Skill：%s ...", "正在從 GitHub 安裝 Skill：%s ..."), skillName)
	}
	return fmt.Sprintf(pickUI(lang, "Installing Skill: %s ...", "正在安装 Skill：%s ...", "正在安裝 Skill：%s ..."), skillName)
}

func localizedSkillInstallExecutingStatus(lang, skillName string) string {
	lang = string(normalizeSkillConfirmLangKind(lang))
	return fmt.Sprintf(pickUI(lang, "Running Skill: %s ...", "正在执行 Skill：%s ...", "正在執行 Skill：%s ..."), skillName)
}

// buildCriticalRiskPrompt formats a confirmation prompt for a Critical-risk
// skill installation.
func buildCriticalRiskPrompt(skillName, source string, factors []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "安全警告: Skill「%s」来自 %s 被评估为 Critical 风险。\n", skillName, source)
	if len(factors) > 0 {
		sb.WriteString("\n风险因素:\n")
		for _, f := range factors {
			fmt.Fprintf(&sb, "  • %s\n", f)
		}
	}
	sb.WriteString("\n确认安装此 Skill？\n")
	return sb.String()
}

// confirmCriticalRiskSkill presents a blocking confirmation prompt to the user
// when a skill is assessed as RiskCritical. Returns true if the user confirms,
// false on rejection, timeout, or any error condition (fail-closed).
//
// LIFECYCLE DESIGN:
// The confirmation channel's lifetime is decoupled from the caller's context.
// A single cleanup goroutine owns the timeout: after confirmTimeout it closes
// the channel and removes the entry. The caller's context cancellation causes
// this function to return false, but does NOT remove the channel — the user
// can still click the button within the confirmTimeout window.
//
// CONCURRENCY: Two actors race to resolve the entry — the cleanup goroutine
// (timeout) and ResolveCriticalConfirm (user click). atomic CAS on
// entry.resolved ensures exactly one wins. The loser never touches the channel.
func (h *IMMessageHandler) confirmCriticalRiskSkill(
	ctx context.Context,
	skillName, source string,
	factors []string,
	platform string,
	userID string,
) bool {
	return h.confirmRiskSkillInstall(ctx, skillName, source, security.RiskCritical, factors, platform, userID)
}

func (h *IMMessageHandler) confirmRiskSkillInstall(
	ctx context.Context,
	skillName, source string,
	level security.RiskLevel,
	factors []string,
	platform string,
	userID string,
) bool {
	if h == nil || h.app == nil || strings.TrimSpace(platform) == "" {
		log.Printf("[critical-confirm] fail-closed: confirmation channel unavailable for skill %q (platform=%q)", skillName, platform)
		return false
	}

	confirmID := nextSkillConfirmID("crit")
	entry := &pendingCriticalConfirmEntry{
		Ch:    make(chan criticalRiskConfirmResponse, 1),
		Owner: strings.TrimSpace(userID),
	}
	// Single timeout timer — stopped automatically when any actor wins tryResolve().
	// Register timer before storing so an immediate ResolveCriticalConfirm can stop it.
	entry.setTimer(time.AfterFunc(confirmTimeout, func() {
		if entry.tryResolve() {
			h.pendingCriticalConfirm.Delete(confirmID)
			h.clearCriticalConfirmIM(confirmID)
			close(entry.Ch)
			h.emitCriticalConfirmResolved(confirmID)
			log.Printf("[critical-confirm] cleanup: confirmID=%s expired after %v", confirmID, confirmTimeout)
		}
	}))
	h.pendingCriticalConfirm.Store(confirmID, entry)

	// Register before localization. skillConfirmLang reads config, and a slow
	// read must not hide the pending confirmation from the caller.
	lang := h.skillConfirmLang()
	promptText := buildSkillRiskPromptForLang(lang, skillName, source, level, factors)
	entry.setPrompt(promptText)
	confirmLabel, rejectLabel := localizedSkillInstallActionLabels(lang)

	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return h.finishCancelledCriticalConfirm(entry, confirmID, skillName)
	}

	// Dispatch confirmation UI.
	switch {
	case normalizeIMMessagePlatformKind(platform).IsDesktop():
		payload := map[string]interface{}{
			"confirm_id": confirmID,
			"summary":    promptText,
			"lang":       lang,
			"actions": []map[string]string{
				{"label": confirmLabel, "command": "confirm"},
				{"label": rejectLabel, "command": "reject"},
			},
		}
		h.app.emitEvent("critical-risk-confirm", payload)
		log.Printf("[critical-confirm] desktop event emitted confirm_id=%s skill=%q", confirmID, skillName)

	default:
		displayText := FormatAskUserForDisplayLang(&AskUserRequest{
			Question:  promptText,
			Options:   []string{confirmLabel, rejectLabel},
			InputType: askUserInputConfirm.String(),
		}, lang)
		imConfirmKey := platform + ":" + userID
		h.pendingCriticalConfirmIM.Store(imConfirmKey, confirmID)
		hubClient := h.app.hubClient()
		if hubClient != nil {
			if err := hubClient.SendIMProactiveMessage(displayText); err != nil {
				log.Printf("[critical-confirm] failed to send proactive message for confirm_id=%s: %v", confirmID, err)
			}
		}
		log.Printf("[critical-confirm] IM proactive message sent confirm_id=%s platform=%s skill=%q", confirmID, platform, skillName)
	}

	// Block until: user responds, channel closed (timeout), or caller cancelled.
	select {
	case resp, ok := <-entry.Ch:
		if !ok {
			// Channel closed by cleanup goroutine — timeout.
			log.Printf("[critical-confirm] timeout confirm_id=%s skill=%q", confirmID, skillName)
			return false
		}
		log.Printf("[critical-confirm] received response confirm_id=%s confirmed=%v", confirmID, resp.Confirmed)
		return resp.Confirmed

	case <-ctx.Done():
		return h.finishCancelledCriticalConfirm(entry, confirmID, skillName)
	}
}

// finishCancelledCriticalConfirm retires a prompt whose caller is already gone.
// A response that won the race is still honored. The IM reply key is removed so
// the user's next message is not consumed as a stale install decision.
func (h *IMMessageHandler) finishCancelledCriticalConfirm(entry *pendingCriticalConfirmEntry, confirmID, skillName string) bool {
	if entry != nil && entry.tryResolve() {
		if h != nil {
			h.pendingCriticalConfirm.Delete(confirmID)
			h.clearCriticalConfirmIM(confirmID)
			h.emitCriticalConfirmResolved(confirmID)
		}
		log.Printf("[critical-confirm] context cancelled confirm_id=%s skill=%q", confirmID, skillName)
		return false
	}
	if entry == nil {
		return false
	}
	resp, ok := <-entry.Ch
	if !ok {
		log.Printf("[critical-confirm] context cancelled confirm_id=%s skill=%q", confirmID, skillName)
		return false
	}
	log.Printf("[critical-confirm] received response confirm_id=%s confirmed=%v", confirmID, resp.Confirmed)
	return resp.Confirmed
}

func (h *IMMessageHandler) clearCriticalConfirmIM(confirmID string) {
	if h == nil || confirmID == "" {
		return
	}
	h.pendingCriticalConfirmIM.Range(func(key, value interface{}) bool {
		if id, _ := value.(string); id == confirmID {
			h.pendingCriticalConfirmIM.Delete(key)
		}
		return true
	})
}

// ResolveCriticalConfirm is called by the frontend or IM gateway when the user
// responds to a critical-risk confirmation prompt.
// Returns an error if the confirmation has expired or was already resolved.
func (h *IMMessageHandler) ResolveCriticalConfirm(confirmID string, confirmed bool) error {
	if h == nil {
		return fmt.Errorf("确认通道不可用")
	}
	v, ok := h.pendingCriticalConfirm.Load(confirmID)
	if !ok {
		log.Printf("[critical-confirm] resolve: confirmID=%s not found (expired or already resolved)", confirmID)
		return fmt.Errorf("确认已过期或已处理，请重新安装")
	}
	entry, ok := v.(*pendingCriticalConfirmEntry)
	if !ok {
		log.Printf("[critical-confirm] resolve: confirmID=%s has unexpected entry type", confirmID)
		return fmt.Errorf("内部错误：确认状态异常")
	}

	// Try to win the resolve race against the timeout timer.
	if !entry.tryResolve() {
		// Timeout timer already won — the channel is closed or being closed.
		log.Printf("[critical-confirm] resolve: confirmID=%s already resolved (timeout race)", confirmID)
		return fmt.Errorf("确认已超时，请重新安装")
	}

	// We won the race — safe to send on the channel (it's not closed).
	h.pendingCriticalConfirm.Delete(confirmID)
	h.clearCriticalConfirmIM(confirmID)
	entry.Ch <- criticalRiskConfirmResponse{Confirmed: confirmed}
	// The desktop modal is already open. Tell it to close; a later click
	// must not send a second decision.
	h.emitCriticalConfirmResolved(confirmID)
	log.Printf("[critical-confirm] resolve: confirmID=%s confirmed=%v", confirmID, confirmed)
	return nil
}

func (h *IMMessageHandler) emitCriticalConfirmResolved(confirmID string) {
	if h == nil || h.app == nil {
		return
	}
	h.app.emitCriticalConfirmResolved(confirmID)
}

func (a *App) emitCriticalConfirmResolved(confirmID string) {
	if a == nil {
		return
	}
	confirmID = strings.TrimSpace(confirmID)
	if confirmID == "" {
		return
	}
	a.emitEvent("critical-risk-confirm-resolved", map[string]interface{}{
		"confirm_id": confirmID,
	})
}
