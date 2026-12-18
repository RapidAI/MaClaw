package guiapp

import (
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/intent"
)

// computerUseEnabledFromConfig returns whether Computer Use product surface is on.
// Defaults to true when unset. Screen parsing (YOLO) can still be off independently.
func computerUseEnabledFromConfig(cfg *corelib.AppConfig) bool {
	if cfg == nil || cfg.ComputerUseEnabled == nil {
		return true
	}
	return *cfg.ComputerUseEnabled
}

func (h *IMMessageHandler) computerUseEnabled() bool {
	if h == nil || h.app == nil {
		return true
	}
	cfg, err := h.app.LoadConfig()
	if err != nil {
		return true
	}
	return computerUseEnabledFromConfig(&cfg)
}

// computerUseStickyTTL is the hard cap after the last successful computer_* action.
// Root cause of "random reactivation": sticky was process-lifetime.
const computerUseStickyTTL = 8 * time.Minute

// computerUseStickyDegradedTTL is used when intent cannot be re-evaluated (nil/degraded
// classifier). Without reclassification, long sticky lets models keep calling
// computer_observe on pure chat — keep that window short.
const computerUseStickyDegradedTTL = 2 * time.Minute

// computerUseIntentMinConfidence is the minimum UIC embedding confidence for
// LabelComputerUse to open the CU surface on a fresh turn.
// Raised from 0.50 to cut false opens on office/document phrasing.
const computerUseIntentMinConfidence = 0.65

// computerUseIntentCompetingConfidence is required when office/browser/non_coding
// also appear as secondary intents (common false-positive pattern: "写 word 简历").
const computerUseIntentCompetingConfidence = 0.78

// computerUseStickyReleaseConfidence is the minimum non-CU primary confidence that
// ends sticky session mid-conversation (e.g. user switched to pure chat/coding).
const computerUseStickyReleaseConfidence = 0.55

const computerUseLocalAttachmentMarker = "\n[附件: 当前轮已收到，待本地解析]"

// clearComputerUseStickyLocked clears sticky flags. Caller must hold globalComputerUse.mu.
func clearComputerUseStickyLocked() (changed bool) {
	changed = globalComputerUse.activated || !globalComputerUse.activatedAt.IsZero()
	if !changed && globalComputerUse.activatedOwner == "" {
		return false
	}
	globalComputerUse.activated = false
	globalComputerUse.activatedAt = time.Time{}
	globalComputerUse.activatedOwner = ""
	return changed
}

func notifyComputerUseTrayIf(changed bool) {
	if changed && UpdateComputerUseTray != nil {
		UpdateComputerUseTray()
	}
}

// computerUseStickyDropGap runs after the sticky flag is cleared and before
// the frame drop re-checks frameEpoch. Production leaves it nil. A test
// publishes a newer session in that gap.
var computerUseStickyDropGap func()

// computerUseStickyState returns whether sticky is still valid (hard TTL) and its age.
// Lazy expiry takes down the operated-window rim with the flag. The rim is the
// session: a flag-only clear left the frame up after the bar had already gone
// idle. The drop is valid only for the mark that expired. A newer mark that
// lands after the flag is cleared keeps its rim, and this call reports that
// session. An already inactive session does not hide.
func computerUseStickyState() (active bool, age time.Duration) {
	globalComputerUse.mu.Lock()
	if !globalComputerUse.activated {
		globalComputerUse.mu.Unlock()
		return false, 0
	}
	expired := globalComputerUse.activatedAt.IsZero()
	if !expired {
		age = time.Since(globalComputerUse.activatedAt)
		// Clock skew / time adjustment — treat as expired rather than sticky forever.
		expired = age < 0 || age > computerUseStickyTTL
	}
	if !expired {
		globalComputerUse.mu.Unlock()
		return true, age
	}
	epoch := globalComputerUse.frameEpoch
	changed := clearComputerUseStickyLocked()
	globalComputerUse.mu.Unlock()
	if !changed {
		return false, 0
	}
	if computerUseStickyDropGap != nil {
		computerUseStickyDropGap()
	}
	if !dropComputerUseOperatedFrameIfEpoch(epoch) {
		notifyComputerUseTrayIf(true)
		return computerUseStickySnapshot()
	}
	notifyComputerUseTrayIf(true)
	return false, 0
}

// computerUseStickySnapshot reports the session without expiring it.
// computerUseStickyState uses it after a newer mark wins the drop gap.
func computerUseStickySnapshot() (active bool, age time.Duration) {
	globalComputerUse.mu.Lock()
	defer globalComputerUse.mu.Unlock()
	if !globalComputerUse.activated || globalComputerUse.activatedAt.IsZero() {
		return false, 0
	}
	age = time.Since(globalComputerUse.activatedAt)
	if age < 0 || age > computerUseStickyTTL {
		return false, 0
	}
	return true, age
}

// computerUseSessionActive is true after a recent successful computer_* action.
func computerUseSessionActive() bool {
	active, _ := computerUseStickyState()
	return active
}

func markComputerUseSessionActive() {
	globalComputerUse.mu.Lock()
	was := globalComputerUse.activated
	globalComputerUse.activated = true
	globalComputerUse.activatedAt = time.Now()
	// The tool call binds its loop owner before the action. A concurrent
	// tab can overwrite activeOwner while focus or input is still running.
	// computerUseCallOwner reads that bind; this hold covers the fallback.
	globalComputerUse.activatedOwner = computerUseCallOwner()
	globalComputerUse.frameEpoch++
	globalComputerUse.mu.Unlock()
	// Tray only needs a refresh when entering Active from inactive.
	notifyComputerUseTrayIf(!was)
	cuKeepPerceptionWarm()
}

// dropComputerUseOperatedFrame removes the rim. Stop, reset, and computer_done
// use it even when the flag is already clear: a later action in that same
// attempt can redraw the frame after the flag is down. A finished loop must
// not use this once another owner holds the session.
func dropComputerUseOperatedFrame() {
	hideComputerUseWindowHalo()
	clearComputerUseExplicitFocus()
	resetComputerUseExperienceTrace()
}

// dropComputerUseOperatedFrameIfEpoch hides the rim only when epoch is still
// the mark that was cleared. Hide runs before the lock is released, so a mark
// blocked on that lock publishes its rim afterwards. Returns false when a
// newer mark already owns the session.
func dropComputerUseOperatedFrameIfEpoch(epoch uint64) bool {
	globalComputerUse.mu.Lock()
	if globalComputerUse.frameEpoch != epoch || globalComputerUse.activated {
		globalComputerUse.mu.Unlock()
		return false
	}
	hideComputerUseWindowHalo()
	clearComputerUseExplicitFocus()
	resetComputerUseExperienceTrace()
	globalComputerUse.mu.Unlock()
	return true
}

func computerUseClearedEpochCurrent(epoch uint64) bool {
	globalComputerUse.mu.Lock()
	defer globalComputerUse.mu.Unlock()
	return globalComputerUse.frameEpoch == epoch && !globalComputerUse.activated
}

// releaseComputerUseSessionForOwner takes down the global sticky session only
// when owner is still the one that marked it. computer_done, the driving
// loop's return, and a horizon probe all end one attempt; none of them may
// hide another owner's rim or emit done for that owner. An already inactive
// session is left alone, so a rim drawn after the flag was cleared stays.
// released is true only when this call took that mark's frame down.
func releaseComputerUseSessionForOwner(owner string) (epoch uint64, released bool) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		owner = computerUseDefaultOwner
	}
	globalComputerUse.mu.Lock()
	if !globalComputerUse.activated || globalComputerUse.activatedOwner != owner {
		globalComputerUse.mu.Unlock()
		return 0, false
	}
	epoch = globalComputerUse.frameEpoch
	changed := clearComputerUseStickyLocked()
	globalComputerUse.mu.Unlock()
	if !changed || !dropComputerUseOperatedFrameIfEpoch(epoch) {
		return 0, false
	}
	notifyComputerUseTrayIf(true)
	if !computerUseClearedEpochCurrent(epoch) {
		return epoch, false
	}
	return epoch, true
}

// clearComputerUseSessionActive ends sticky CU injection (done / stop / reset /
// a non-CU turn). Safe to call when already inactive. The rim still comes
// down: a later action in that same attempt can redraw it after the flag is
// already clear. The driving loop does not use this. Another owner may be
// holding the session by the time that loop returns.
func clearComputerUseSessionActive() {
	globalComputerUse.mu.Lock()
	changed := clearComputerUseStickyLocked()
	globalComputerUse.mu.Unlock()
	notifyComputerUseTrayIf(changed)
	dropComputerUseOperatedFrame()
}

// computerUseActivationInput is the pure input to the CU gate (testable without UIC).
type computerUseActivationInput struct {
	Explicit          bool
	DesktopOperation  bool
	DesktopMessage    bool
	StickyFollowUp    bool
	LocalFileWork     bool
	Sticky            bool
	StickyAge         time.Duration
	HasClassification bool
	Classification    intent.ClassificationResult
}

// computerUseActivationDecision is the pure gate result.
type computerUseActivationDecision struct {
	Active      bool
	ClearSticky bool
	Reason      string
}

// decideComputerUseActivation is the pure root-cause gate:
//
//  1. Explicit @computer / "computer use" → open
//  2. DesktopMessage is the caller's classifier decision that this sentence
//     asks the desktop to deliver one chat message. The chat loop cannot type
//     into that client, so the computer helper is the operator. The flag is
//     not a phrase scan.
//  3. Confident LabelComputerUse AND a desktop-app operation in the user text → open
//  4. Sticky from recent computer_* activity → open only while the user has not
//     clearly left desktop control; shortened when classification is unavailable
//
// Classifier similarity alone must not open a fresh session. "写一份 word 简历"
// often embeds near the computer-use anchors. Desktop-operation wording alone
// (打开记事本, 打开微信, 打开 word 写简历) also stays closed. A generic
// LabelComputerUse primary is not a message send.
func decideComputerUseActivation(in computerUseActivationInput) computerUseActivationDecision {
	if in.Explicit {
		return computerUseActivationDecision{Active: true, Reason: "explicit_trigger"}
	}
	// A current local attachment is already staged for the agent and should be
	// handled through the file/Office tools.  In particular, exposing desktop
	// tools here makes a model try to open PowerShell or Explorer merely to
	// unpack/read a ZIP, even though no GUI interaction is needed.  This also
	// ends a stale sticky desktop session so it cannot leak into a fresh
	// document-processing turn.  An explicit @computer / "computer use" request
	// above remains the intentional opt-in override.
	if in.LocalFileWork {
		return computerUseActivationDecision{
			Active: false, ClearSticky: in.Sticky, Reason: "local_file_work",
		}
	}
	if in.DesktopMessage {
		return computerUseActivationDecision{Active: true, Reason: "desktop_message"}
	}

	if in.HasClassification && computerUseIntentActivated(in.Classification) && in.DesktopOperation {
		return computerUseActivationDecision{Active: true, Reason: "semantic_computer_use"}
	}

	if !in.Sticky {
		return computerUseActivationDecision{Active: false, Reason: "inactive"}
	}

	// Sticky path: cannot reclassify → short degraded TTL, and only for a
	// follow-up of the desktop task. "随便聊聊" must not inherit the tools.
	if !in.HasClassification || in.Classification.Degraded {
		if in.StickyAge > computerUseStickyDegradedTTL {
			return computerUseActivationDecision{
				Active: false, ClearSticky: true, Reason: "sticky_degraded_ttl",
			}
		}
		if !in.StickyFollowUp {
			return computerUseActivationDecision{
				Active: false, ClearSticky: true, Reason: "sticky_degraded_unrelated",
			}
		}
		return computerUseActivationDecision{Active: true, Reason: "sticky_degraded"}
	}

	if computerUseStickyShouldRelease(in.Classification) {
		return computerUseActivationDecision{
			Active: false, ClearSticky: true, Reason: "sticky_released",
		}
	}
	// Office, unknown, computer_use, and a bare "continuation" label also match
	// chat that is not the desktop task. Keep the tools only when this sentence
	// still continues it. A clock check stays, so "现在几点" does not drop it.
	if computerUseStickyNeedsFollowUp(in.Classification) && !in.StickyFollowUp && !in.DesktopOperation {
		return computerUseActivationDecision{
			Active: false, ClearSticky: true, Reason: "sticky_unrelated",
		}
	}
	return computerUseActivationDecision{Active: true, Reason: "sticky"}
}

// shouldActivateComputerUse decides playbook + tool injection for this turn.
// Repeated prompt/tool preparation calls may clear a stale sticky state, which
// is idempotent; all other gate outcomes are read-only.
func (h *IMMessageHandler) shouldActivateComputerUse(userText string) bool {
	active, _ := h.gateComputerUse(userText)
	return active
}

// computerUseGateAwaitingEmbedder is true while a real classifier exists
// and Layer 2 has not finished warming. That is not a negative decision.
// A nil classifier, and a noop embedder (ready immediately, every reading
// degraded), stay fail-closed.
func (h *IMMessageHandler) computerUseGateAwaitingEmbedder() bool {
	if h == nil {
		return false
	}
	uic := h.getUnifiedClassifier()
	if uic == nil {
		return false
	}
	return !uic.Ready()
}

// gateComputerUse evaluates the CU gate. fresh reports an explicit, desktop
// IM message, or semantic open (a new desktop task) as opposed to sticky
// continuation of an existing session.
func (h *IMMessageHandler) gateComputerUse(userText string) (active, fresh bool) {
	active, fresh, _ = h.gateComputerUseDecision(userText)
	return
}

// gateComputerUseDecision is the gate plus whether this call is a decision.
// decided is false only while the embedder is still warming and the sentence
// is not an explicit trigger or current local-file work. Those two do not
// need a vector. A later sync in the same turn classifies again.
func (h *IMMessageHandler) gateComputerUseDecision(userText string) (active, fresh, decided bool) {
	if h == nil || !h.computerUseEnabled() {
		return false, false, true
	}

	// Classify and match cues on the user sentence only. The ACP wrapper's
	// cwd can contain "desktop", and its instructions say "open and use"
	// files; that text must not decide the desktop-control gate.
	text := computerUseGateText(userText)
	// Warmup has no embedding yet. Closing here would latch the turn, and
	// the same sentence would stay an ordinary chat after the anchors land.
	// Explicit addressing and a current attachment still decide.
	if h.computerUseGateAwaitingEmbedder() &&
		!computeruse.HasExplicitTrigger(text) &&
		!hasCurrentLocalFileWork(userText) {
		return false, false, false
	}

	sticky, stickyAge := computerUseStickyState()
	reading := h.classifyComputerUseGate(text)
	follow := computerUseStickyFollowUp(text)
	// A desktop_message reading that missed the send bar is not a follow-up.
	// Cue words must not start the helper, or the card refuses the send.
	if desktopMessageReadingUnconfirmed(reading) {
		follow = false
	}
	in := computerUseActivationInput{
		Explicit:         computeruse.HasExplicitTrigger(text),
		DesktopOperation: computeruse.RequestsDesktopAppOperation(text),
		DesktopMessage:   desktopMessageIntentActivated(reading),
		StickyFollowUp:   follow,
		LocalFileWork:    hasCurrentLocalFileWork(userText),
		Sticky:           sticky,
		StickyAge:        stickyAge,
	}
	// HasClassification stays unset. A generic computer_use label plus
	// desktop-operation wording must not open the first wave, and sticky
	// keeps the degraded window. A desktop message opens only when that
	// reading finished as desktop_message. An unconfirmed desktop_message
	// reading drops the sticky follow-up above. An explicit trigger and a
	// remaining sticky follow-up still decide on their own.
	d := decideComputerUseActivation(in)
	if d.ClearSticky {
		clearComputerUseSessionActive()
	}
	// Log only state changes / opens — not the common inactive path.
	if d.Active || d.ClearSticky {
		log.Printf("[computer-use] gate active=%v clear=%v reason=%s sticky=%v age=%s",
			d.Active, d.ClearSticky, d.Reason, sticky, stickyAge.Round(time.Millisecond))
	}
	fresh = d.Active && d.Reason != "sticky" && d.Reason != "sticky_degraded"
	return d.Active, fresh, true
}

// computerUseGateText is the user-authored sentence. Attachment excerpts and
// the VS Code workspace wrapper are not requests to drive the desktop.
func computerUseGateText(userText string) string {
	if cut := currentLocalFileWorkMarkerOffset(userText); cut >= 0 {
		userText = userText[:cut]
	}
	return strings.TrimSpace(acpInnerUserRequest(userText))
}

// computerUseStickyFollowUp reports whether this utterance continues the
// desktop task already in progress. Pure chat does not. Ordinary words such
// as 然后, 输入, and 确定 do not count unless the whole message is that ack.
func computerUseStickyFollowUp(userText string) bool {
	text := userText
	if cut := currentLocalFileWorkMarkerOffset(text); cut >= 0 {
		text = text[:cut]
	}
	text = strings.TrimSpace(acpInnerUserRequest(text))
	if text == "" {
		return false
	}
	if computeruse.RequestsDesktopAppOperation(text) {
		return true
	}
	stopped := computerUseStickyStop(text)
	if !stopped {
		// "好的。" and "继续！" are the same ack. Trim only for this exact match.
		ack := strings.Trim(strings.ToLower(text), "。.!！?？~～…、 ")
		switch ack {
		case "好", "好的", "好吧", "行", "行吧", "可以", "可以的", "嗯", "嗯嗯", "对", "是", "是的", "确定", "取消", "保存", "继续", "下一步", "ok", "yes", "continue", "go on", "keep going":
			return true
		}
	}
	for _, phrase := range []string{
		"继续", "改成", "改短一点", "改短些", "改一下", "第二段",
		"保存一下", "点一下", "点确定", "按确定", "滚动一下", "往下滚", "往上滚", "向下滚", "向上滚",
	} {
		if phrase == "继续" && (stopped || continueIsNegated(text)) {
			continue
		}
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// computerUseStickyStop is a request to leave the desktop task. "不要继续了，点一下保存"
// still counts: the phrase loop keeps 点一下 and skips bare 继续.
func computerUseStickyStop(text string) bool {
	if continueIsNegated(text) {
		return true
	}
	for _, phrase := range []string{"停止操作", "停下", "到此为止", "到此為止"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// continueIsNegated matches a negation of 继续 itself. "还不错，继续" contains
// 不 but that 不 belongs to 不错, so it must stay a follow-up.
func continueIsNegated(text string) bool {
	for _, phrase := range []string{
		"不要继续", "不继续", "不再继续", "不用继续", "不用繼續",
		"别继续", "别再继续", "別繼續", "別再繼續",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// computerUseDesktopOperationRequested reads only the user-authored request.
// ACP workspace wrappers mention paths like F:\desktop, and attachment text
// can quote "点击窗口"; neither is the user asking to drive an app.
func computerUseDesktopOperationRequested(text string) bool {
	if cut := currentLocalFileWorkMarkerOffset(text); cut >= 0 {
		text = text[:cut]
	}
	return computeruse.RequestsDesktopAppOperation(acpInnerUserRequest(text))
}

// hasExplicitComputerUseRequest recognizes an intentional desktop-control
// request only in the user-authored portion of a turn. Attachment staging and
// document extraction are appended to user content later in the pipeline; a
// document that merely discusses "@computer" or "computer use" must never be
// able to grant desktop-control authority to itself.
func hasExplicitComputerUseRequest(text string) bool {
	if cut := currentLocalFileWorkMarkerOffset(text); cut >= 0 {
		text = text[:cut]
	}
	return computeruse.HasExplicitTrigger(text)
}

// currentLocalFileWorkMarkerOffset returns the first control/content boundary
// introduced for the current turn's local file work. The marker itself and
// everything following it may include untrusted attachment text.
func currentLocalFileWorkMarkerOffset(text string) int {
	markers := []string{
		"[附件:",
		"[用户选择的本地文件路径]",
		"--- auto_extract: begin ",
	}
	first := -1
	for _, marker := range markers {
		if index := strings.Index(text, marker); index >= 0 && (first < 0 || index < first) {
			first = index
		}
	}
	return first
}

// hasCurrentLocalFileWork recognizes files supplied in the current turn. It
// deliberately includes archives: ZIPs are often skill packages or document
// bundles, but they still belong to local file handling rather than desktop
// control. Historical attachment annotations are excluded because a follow-up
// can legitimately continue an earlier Computer Use task.
func hasCurrentLocalFileWork(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	if strings.Contains(text, "[用户选择的本地文件路径]") ||
		strings.Contains(text, "--- auto_extract: begin ") {
		return true
	}

	const currentAttachmentPrefix = "[附件:"
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, currentAttachmentPrefix) {
			continue
		}
		// The host writes this prefix only after staging the attachment. Do not
		// infer its kind from an extension: archives without one and arbitrary
		// binary uploads still need local file handling, not desktop control.
		return true
	}
	return false
}

// computerUseRoutingText reserves Computer Use for an attachment turn before
// the attachment has been staged and described in user content. The marker is
// control-plane-only: callers use it for prompt/tool routing, never as the
// visible user message. Explicit desktop intent remains authoritative.
func computerUseRoutingText(text string, attachments []MessageAttachment) string {
	return computerUseRoutingTextForLocalFileWork(text, len(attachments) > 0)
}

// computerUseRoutingTextForLocalFileWork adds the control-plane attachment
// marker when the caller knows that this turn has local file work, even if the
// raw user text has not yet been enriched with staged attachment details.
// Do not add it twice: a staged attachment/auto-extract marker already carries
// the same routing signal. Explicit desktop intent remains authoritative.
func computerUseRoutingTextForLocalFileWork(text string, hasLocalFileWork bool) string {
	if !hasLocalFileWork || hasExplicitComputerUseRequest(text) || hasCurrentLocalFileWork(text) {
		return text
	}
	return text + computerUseLocalAttachmentMarker
}

// liftComputerUseStopForFreshRequest lifts a stale hard-stop when a brand-new
// CU task activates, so the operator console can hide after Stop without
// leaving the session permanently blocked. Pause is left untouched.
//
// Safety: the lift happens at most once per request ID. A stopped in-flight
// turn whose cancel is still taking effect re-gates with the SAME request ID
// (the same user text reclassifies as explicit/semantic) — that re-gate must
// not resurrect the turn the operator just stopped.
func liftComputerUseStopForFreshRequest(requestID string) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		// Without a request identity a re-gated in-flight turn is
		// indistinguishable from a new task — stay safe and keep the stop.
		return
	}
	globalComputerUse.mu.Lock()
	if globalComputerUse.lastFreshOpenRequestID == requestID {
		globalComputerUse.mu.Unlock()
		return
	}
	globalComputerUse.lastFreshOpenRequestID = requestID
	globalComputerUse.mu.Unlock()

	sess := cuSession()
	if sess == nil {
		return
	}
	if _, stopped := sess.ControlState(); !stopped {
		return
	}
	sess.ResetControl()
	log.Printf("[computer-use] cleared stopped state for fresh task activation")
	// Keep the tray submenu in sync — nothing else refreshes it until the next
	// sticky transition, so without this the tray would show "stopped" for the
	// whole new task.
	if UpdateComputerUseTray != nil {
		UpdateComputerUseTray()
	}
}

// releaseFalseComputerUseClassification drops a computer_use primary after the
// gate stayed closed. Otherwise a managed turn still plans desktop control.
func releaseFalseComputerUseClassification(ctx *LoopContext) {
	if ctx == nil || ctx.ComputerUseActive || ctx.Runtime.SemanticIntent == nil {
		return
	}
	if ctx.Runtime.SemanticIntent.Primary != intent.LabelComputerUse {
		return
	}
	projected := semanticChatProjection(*ctx.Runtime.SemanticIntent)
	if !strings.Contains(projected.Reason, "without desktop operation") {
		projected.Reason = strings.TrimSpace(projected.Reason + "; without desktop operation")
	}
	projected.ToolNames = nil
	ctx.Runtime.SemanticIntent = &projected
	log.Printf("[computer-use] demoted computer_use classification: no desktop operation request")
}

// classifyComputerUseGate uses the cheap embedding pass first. Only a
// desktop_message candidate that is strong but not separated enough for an
// early exit pays for the full classifier. A Layer 3 or fused verdict is the
// authority for that ambiguous case; a failure still fails closed.
func (h *IMMessageHandler) classifyComputerUseGate(userText string) intent.ClassificationResult {
	text := strings.TrimSpace(computerUseGateText(userText))
	if h == nil || text == "" {
		return intent.ClassificationResult{
			Primary: intent.LabelUnknown, Degraded: true,
			Reason: "computer-use gate has no classifier",
		}
	}
	uic := h.getUnifiedClassifier()
	if uic == nil {
		return intent.ClassificationResult{
			Primary: intent.LabelUnknown, Degraded: true,
			Reason: "computer-use gate has no classifier",
		}
	}
	res := uic.ClassifyEmbeddingOnly(intent.MessageContext{Text: text})
	if !desktopMessageNeedsFullReview(res) {
		return res
	}
	reviewed := uic.Classify(intent.MessageContext{Text: text})
	log.Printf("[computer-use] desktop_message full review layer=%d primary=%s confidence=%.3f degraded=%v", reviewed.Layer, reviewed.Primary, reviewed.Confidence, reviewed.Degraded)
	return reviewed
}

func desktopMessageNeedsFullReview(res intent.ClassificationResult) bool {
	return !res.Degraded && !res.ControlPlaneFailure && res.Primary == intent.LabelDesktopMessage && !res.EmbeddingEarlyExit && res.Confidence >= computerUseIntentMinConfidence
}

// desktopMessageReadingUnconfirmed is a desktop_message primary that did
// not clear the send bar. The fresh gate stays closed. Sticky must stay
// closed too: a keyword cue would still dispatch the helper, and that card
// refuses the send.
func desktopMessageReadingUnconfirmed(res intent.ClassificationResult) bool {
	if res.Degraded || res.Primary != intent.LabelDesktopMessage {
		return false
	}
	return !desktopMessageIntentActivated(res)
}

// desktopMessageIntentActivated opens the helper after either a confident
// Layer 2 early exit or a completed Layer 3/fused review of that ambiguous
// candidate. A raw score above the old 0.65 floor is not a grant by itself.
// A generic computer_use primary stays closed. A competing secondary still
// needs the clearer win.
func desktopMessageIntentActivated(res intent.ClassificationResult) bool {
	if res.Degraded || res.ControlPlaneFailure || res.Primary != intent.LabelDesktopMessage {
		return false
	}
	if res.Layer < 3 && !res.EmbeddingEarlyExit {
		return false
	}
	if res.Confidence < computerUseIntentMinConfidence {
		return false
	}
	if computerUseHasCompetingSecondary(res) && res.Confidence < computerUseIntentCompetingConfidence {
		return false
	}
	return true
}

func (h *IMMessageHandler) desktopMessageIntentOpen(userText string) bool {
	if h == nil {
		return false
	}
	return desktopMessageIntentActivated(h.classifyComputerUseGate(userText))
}

// computerUseIntentActivated is the pure decision on a UIC result: the gate
// opens only for a confident, non-degraded computer_use primary intent.
// Competing secondaries (office/browser/content) require a clearer win.
func computerUseIntentActivated(res intent.ClassificationResult) bool {
	if res.Degraded {
		return false
	}
	if res.Primary != intent.LabelComputerUse {
		return false
	}
	if res.Confidence < computerUseIntentMinConfidence {
		return false
	}
	if computerUseHasCompetingSecondary(res) && res.Confidence < computerUseIntentCompetingConfidence {
		return false
	}
	return true
}

func computerUseHasCompetingSecondary(res intent.ClassificationResult) bool {
	for _, s := range res.Secondary {
		switch s {
		case intent.LabelOffice, intent.LabelBrowser, intent.LabelNonCoding,
			intent.LabelSearch, intent.LabelDocumentDelivery, intent.LabelDocumentOpen, intent.LabelCoding:
			return true
		}
	}
	return false
}

// computerUseStickyNeedsFollowUp is true when the label alone is not evidence
// that the user is still driving the desktop. A clock check is the exception.
// Continuation still needs a follow-up phrase: the classifier calls many
// unrelated turns "continuation", including "不要继续了".
func computerUseStickyNeedsFollowUp(res intent.ClassificationResult) bool {
	return res.Primary != intent.LabelCurrentTime
}

// computerUseStickyShouldRelease ends sticky injection only when the user has
// clearly left desktop control. Office is intentionally NOT a release label:
// mid-task follow-ups ("第二段改成简介") often classify as office and must keep
// computer_* tools. Fresh-turn office false opens are blocked by
// computerUseIntentActivated + competing secondary threshold instead.
func computerUseStickyShouldRelease(res intent.ClassificationResult) bool {
	if res.Degraded {
		return false
	}
	if res.Confidence < computerUseStickyReleaseConfidence {
		return false
	}
	switch res.Primary {
	case intent.LabelComputerUse,
		intent.LabelDesktopMessage,
		intent.LabelContinuation,
		intent.LabelUnknown,
		intent.LabelAmbiguous,
		intent.LabelOffice,
		intent.LabelCurrentTime:
		// Stay sticky: multi-step desktop / soft follow-ups / time checks / uncertain.
		return false
	case intent.LabelCoding, intent.LabelBugFix, intent.LabelMaintenance,
		intent.LabelSearch, intent.LabelBrowser, intent.LabelSSH,
		intent.LabelKnowledgeWrite, intent.LabelLiveData,
		intent.LabelNonCoding, intent.LabelDocumentDelivery, intent.LabelDocumentOpen,
		intent.LabelBusinessData, intent.LabelDatabase, intent.LabelWorkflowTask:
		return true
	default:
		// Unknown future labels: release when confidence is already high enough.
		return true
	}
}

// ensureComputerUseTools forces CU tools into the routed list when active.
// Also drops competing legacy gui_click/type/screenshot to steer text models
// toward ref-based computer_* tools.
func ensureComputerUseTools(tools, allTools []map[string]interface{}, active bool) []map[string]interface{} {
	if !active {
		return tools
	}
	byName := make(map[string]map[string]interface{}, len(allTools))
	for _, t := range allTools {
		n := extractToolName(t)
		if n != "" {
			byName[n] = t
		}
	}
	out := make([]map[string]interface{}, 0, len(tools)+len(computeruse.ToolNames))
	// Prefer computer tools first in the list for model attention.
	seen := make(map[string]bool, len(computeruse.ToolNames))
	for _, name := range computeruse.ToolNames {
		if def, ok := byName[name]; ok {
			out = append(out, def)
			seen[name] = true
		}
	}
	for _, t := range tools {
		name := extractToolName(t)
		if name == "" {
			out = append(out, t)
			continue
		}
		if seen[name] || computeruse.IsComputerUseTool(name) {
			continue
		}
		if computeruse.LegacyGUICompeteTools[name] {
			continue // demote raw coordinate tools while CU is active
		}
		out = append(out, t)
	}
	return out
}

// computerUsePlaybookSection returns system-prompt text when CU is active.
func computerUsePlaybookSection(active bool) string {
	return computerUsePlaybookSectionFor(active, "")
}

// computerUsePlaybookSectionFor is appended only while ComputerUseActive is
// set. That flag is the computer helper and the gui_executor ring. Both
// receive computer_observe, computer_click, and computer_done. The section
// does not read computerUseLLMSupportsVision: the prompt is built before
// this turn's model is routed, and that flag still holds the previous tool
// call. The observe result says whether a screenshot was attached.
func computerUsePlaybookSectionFor(active bool, owner string) string {
	if !active {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Computer Use（桌面操控）\n")
	b.WriteString(computeruse.PlaybookBeforePerception())
	b.WriteString("\n")
	if extra := computerUseContractPlaybookExtra(owner); extra != "" {
		b.WriteString(extra)
		b.WriteString("\n")
	}
	if notes := computerUseExperiencePrompt(owner); notes != "" {
		b.WriteString(notes)
		if notes[len(notes)-1] != '\n' {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func browserPlaybookSection(active bool) string {
	if !active {
		return ""
	}
	return "\n## Browser Use\n" + browser.Playbook() + "\n"
}

func (h *IMMessageHandler) shouldActivateBrowser(userText string) bool {
	// The browser playbook used to follow an embedding label. That label
	// no longer selects tools, so the playbook stays off until the model
	// petitions browser and the turn is already a browser turn.
	if h == nil || strings.TrimSpace(userText) == "" {
		return false
	}
	return false
}

// computerUseYOLOAllowed is set from App.GetScreenParsingEnabled when tools register.
// Defaults to true so headless tests still exercise YOLO when weights exist.
var computerUseYOLOAllowedFn = func() bool { return true }

// computerUseEnabledFn gates computer_* tool EXECUTION (not just activation).
// Defaults to true so headless tests exercise the handlers.
var computerUseEnabledFn = func() bool { return true }

// computerUseTargetAppsFn supplies the TargetApps click allowlist from config.
// ok=false means the config could not be read — callers must keep the previous
// allowlist rather than silently dropping it (fail-closed).
var computerUseTargetAppsFn func() (apps []string, ok bool)

// computerUseToolsEnabled reports whether computer_* handlers may run.
func computerUseToolsEnabled() bool {
	if computerUseEnabledFn == nil {
		return true
	}
	return computerUseEnabledFn()
}

// computerUseEventEmitter pushes operator-preview events to the UI when bound.
var computerUseEventEmitter func(name string, data interface{})

func computerUseYOLOAllowed() bool {
	if computerUseYOLOAllowedFn == nil {
		return true
	}
	return computerUseYOLOAllowedFn()
}

func emitComputerUseEvent(name string, data interface{}) {
	if skydiveQuiet.Load() && (name == EventComputerUseObserve || name == EventComputerUseAction) {
		return
	}
	if computerUseEventEmitter == nil {
		return
	}
	computerUseEventEmitter(name, data)
}

// emitComputerUseDoneControl notifies UI that sticky CU session ended via computer_done.
func emitComputerUseDoneControl(steps int) {
	emitComputerUseEvent(EventComputerUseControl, map[string]interface{}{
		"at":      time.Now().Format(time.RFC3339),
		"action":  "done",
		"paused":  false,
		"stopped": false,
		"steps":   steps,
	})
}

// bindComputerUseApp wires YOLO gate + UI event emission for Computer Use.
func bindComputerUseApp(app *App) {
	if app == nil {
		return
	}
	computerUseYOLOAllowedFn = func() bool {
		return app.GetScreenParsingEnabled()
	}
	computerUseEnabledFn = func() bool {
		return app.GetComputerUseEnabled()
	}
	// One config read feeds both policy lists. The individual hooks
	// stay as test seams; production uses the combined one.
	computerUsePolicyConfigFn = func() ([]string, []string, bool, bool) {
		cfg, err := app.LoadConfig()
		if err != nil {
			return nil, nil, false, false
		}
		return cfg.ComputerUseTargetApps, cfg.ComputerUseApprovedApps, cfg.ComputerUseRequireAppApproval, true
	}
	computerUseVisionFn = func() bool {
		cfg, err := app.ResolveMaclawLLMRole(maclawLLMRoleComputerUse)
		if err != nil || strings.TrimSpace(cfg.Model) == "" {
			return app.GetMaclawLLMConfig().SupportsVision
		}
		return cfg.SupportsVision
	}
	computerUseGrounderFn = func() (corelib.MaclawLLMConfig, bool) {
		cfg, err := app.ResolveMaclawLLMGrounder()
		if err != nil || strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
			return corelib.MaclawLLMConfig{}, false
		}
		if id := strings.TrimSpace(cfg.ProviderID); id != "" {
			if err := app.ensureOAuthTokenForProvider(id); err != nil {
				log.Printf("[computer-use] grounder oauth: %v", err)
				return corelib.MaclawLLMConfig{}, false
			}
			if err := app.ensureCodeGenTokenForProvider(id); err != nil {
				log.Printf("[computer-use] grounder token: %v", err)
				return corelib.MaclawLLMConfig{}, false
			}
			if refreshed, err := app.ResolveMaclawLLMGrounder(); err == nil {
				cfg = refreshed
			}
		}
		return cfg, true
	}
	computerUseCaptionConfigFn = func() (corelib.MaclawLLMConfig, bool) {
		cfg := app.GetCaptionLLMConfig()
		if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
			return corelib.MaclawLLMConfig{}, false
		}
		if id := strings.TrimSpace(cfg.ProviderID); id != "" {
			if err := app.ensureOAuthTokenForProvider(id); err != nil {
				log.Printf("[computer-use] caption oauth: %v", err)
				return corelib.MaclawLLMConfig{}, false
			}
			if err := app.ensureCodeGenTokenForProvider(id); err != nil {
				log.Printf("[computer-use] caption token: %v", err)
				return corelib.MaclawLLMConfig{}, false
			}
			cfg = app.GetCaptionLLMConfig()
			if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
				return corelib.MaclawLLMConfig{}, false
			}
		}
		return cfg, true
	}
	computerUseEventEmitter = func(name string, data interface{}) {
		app.emitEvent(name, data)
	}
}

// Deprecated name kept as alias for call sites.
func bindComputerUseYOLOGate(app *App) { bindComputerUseApp(app) }

func computerUsePlaybookOneLiner() string {
	if computerUseLLMSupportsVision() {
		return "vision: computer_observe attaches a screenshot → computer_click x,y in image pixels → re-observe"
	}
	return "text-primary: computer_observe → computer_click(ref=eN) → re-observe; no pixel guessing; screenshots not sent to LLM"
}
