package guiapp

import (
	"log"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/i18n"
	"github.com/RapidAI/CodeClaw/corelib/progress"
)

// imInterruptHandler implements progress.InterruptHandler for the GUI layer.
// It bridges the IM gateway's interrupt signal to the running agent loop's
// cancel mechanism.
//
// Three-signal scheduling: relevance (embedding cosine) + semantic domain
// match + structure (negation/length). All four ScheduleActions have
// execution paths: Replace, Merge, StatusQuery, Queue.
type imInterruptHandler struct {
	handler *IMMessageHandler

	// milestoneTrackers stores the active AgentProgressTracker per user.
	// Set by runAgentLoop when the tracker is created, cleared when it stops.
	milestoneTrackers sync.Map // map[userID]*progress.AgentProgressTracker

	// embedder computes message embeddings for relevance scoring.
	// Set via SetEmbedder after the embedding model is loaded.
	// May be nil or NoopEmbedder — relevance degrades to -1 (unavailable).
	embedderMu sync.RWMutex
	embedder   embedding.Embedder

	// taskVecs caches relevance-model-formatted task vectors (Qwen3).
	taskVecs taskVecCache
}

func newIMInterruptHandler(h *IMMessageHandler) *imInterruptHandler {
	return &imInterruptHandler{handler: h}
}

// SetEmbedder configures the embedder for semantic relevance computation.
// Called from app.go / activateEmbedderAsync after the embedding model loads.
func (ih *imInterruptHandler) SetEmbedder(emb embedding.Embedder) {
	ih.embedderMu.Lock()
	defer ih.embedderMu.Unlock()
	ih.embedder = emb
}

func (ih *imInterruptHandler) currentEmbedder() embedding.Embedder {
	ih.embedderMu.RLock()
	defer ih.embedderMu.RUnlock()
	return ih.embedder
}

// EmbedderForSubAgent returns the configured embedder for use by SubAgent
// skill selection. Returns nil if no embedder is loaded.
func (ih *imInterruptHandler) EmbedderForSubAgent() embedding.Embedder {
	return ih.currentEmbedder()
}

// EmbedText computes the embedding vector for the given text.
// Returns nil if no embedder is available or embedding fails.
// Used by runAgentLoop to pre-compute taskEmbed for relevance scoring.
func (ih *imInterruptHandler) EmbedText(text string) []float32 {
	emb := ih.currentEmbedder()
	if emb == nil || embedding.IsNoop(emb) {
		return nil
	}
	// Same cut as TryInterrupt: the task vector is the user-authored text.
	// A picker block's "do not re-capture" boilerplate must not sit on the
	// task side of a comparison whose message side has already dropped it.
	text = stripHostAttachmentSections(text)
	if text == "" {
		return nil
	}
	if m := interruptRelevanceModelFor(emb); m != nil {
		// Qwen3: the task side is embedded in the relevance model's format;
		// cache it so TryInterrupt reuses this vector.
		tk := m.FormatTask(text)
		vec, err := emb.Embed(tk)
		if err != nil {
			return nil
		}
		ih.taskVecs.put(tk, vec)
		return vec
	}
	vec, err := emb.Embed(text)
	if err != nil {
		return nil
	}
	return vec
}

// NoteTrackerActivity tells the user's milestone tracker that progress is
// already on screen. LLM retry lines do not pass through the tracker.
func (ih *imInterruptHandler) NoteTrackerActivity(userID string) {
	if ih == nil {
		return
	}
	current, ok := ih.milestoneTrackers.Load(userID)
	if !ok {
		return
	}
	tracker, _ := current.(*progress.AgentProgressTracker)
	if tracker != nil {
		tracker.NoteActivity()
	}
}

// SetTracker registers the active milestone tracker for a user.
func (ih *imInterruptHandler) SetTracker(userID string, tracker *progress.AgentProgressTracker) {
	if tracker != nil {
		ih.milestoneTrackers.Store(userID, tracker)
	}
}

// ClearTracker removes the milestone tracker for a user.
func (ih *imInterruptHandler) ClearTracker(userID string) {
	ih.milestoneTrackers.Delete(userID)
}

// ClearTrackerIfCurrent removes tracker only when it is still the tracker
// published for this user. A cancelled loop may finish after its replacement
// has started; unconditional cleanup would otherwise make the replacement
// lose interruption relevance and fall back to broad domain matching.
func (ih *imInterruptHandler) ClearTrackerIfCurrent(userID string, tracker *progress.AgentProgressTracker) {
	if tracker == nil {
		return
	}
	current, ok := ih.milestoneTrackers.Load(userID)
	if ok && current == tracker {
		ih.milestoneTrackers.CompareAndDelete(userID, current)
	}
}

// TryInterrupt implements progress.InterruptHandler.
func (ih *imInterruptHandler) TryInterrupt(userID string, messageText string) progress.InterruptResult {
	messageText = strings.TrimSpace(messageText)
	if messageText == "" {
		return progress.InterruptResult{}
	}
	if ih.handler == nil {
		return progress.InterruptResult{}
	}
	// Strip host-injected attachment sections BEFORE any decision-making —
	// control commands included — so injected content can neither trigger
	// nor block classification. The desktop file picker appends a
	// "[用户选择的本地文件路径]" block (path list + English tool-routing
	// boilerplate containing "do not re-capture"); IM image notes carry
	// OCR'd text and document notes carry extracted bodies, all of which is
	// host content, not user intent. Feeding that into DetectNegation made
	// "改进界面风格，现在太厚重了" + screenshot classify as cancel-and-replace
	// and kill the running coding task (2026-10-06 incident). Stripped first,
	// "/stop" sent together with an attachment still cancels, while an
	// OCR'd "/exit" inside a screenshot can never hijack the session.
	// The stripped text is used for DECISIONS only; Merge still injects the
	// full messageText so the LLM keeps the attachment paths.
	analysisText := stripHostAttachmentSections(messageText)
	if analysisText == "" {
		// Attachment drop without commentary: nothing to schedule on. The
		// message falls through to normal serialization (queues behind the
		// active loop) instead of being judged on injected boilerplate.
		return progress.InterruptResult{}
	}
	// Control commands must never enter the relevance scheduler. In particular,
	// a short "/stop" otherwise looks unrelated and can be queued behind the
	// very task it is meant to interrupt. This check intentionally happens
	// before the active LoopContext guard: /btw and /loop are long-running
	// commands protected by the gateway lock, but do not create that context.
	switch classifyImmediateIMCommand(analysisText) {
	case imCommandCancel:
		resp := ih.handler.cancelCurrentTaskForUser(userID, ih.handler.imCommandResponseLang(""))
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionReplace,
			Reply:   resp.Text,
		}
	case imCommandReset:
		// Reset is also a control action: it must not enter the scheduler and
		// be queued behind the task whose conversation it is clearing.
		resp := ih.handler.resetIMSessionForUser(userID, ih.handler.imCommandResponseLang(""))
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionReplace,
			Reply:   resp.Text,
		}
	case imCommandExit:
		// Like /new, /exit clears session state and must never wait behind the
		// task whose state it is discarding.
		resp := ih.handler.handleExitCommand(userID, ih.handler.imCommandResponseLang(""))
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionReplace,
			Reply:   resp.Text,
		}
	case imCommandGoal:
		// /goal is a host command. Merging it replans the live call and the
		// model stops. Create and resume arm the continuation from the
		// running turn's post-loop. Pause and cancel stop only the goal's
		// own continuation; a desktop coding turn keeps running.
		// ActionStatusQuery means this command was handled here. It does not
		// replace the live turn. A goal continuation that pause or cancel
		// stops is cancelled on the loop itself.
		resp := ih.handler.handleGoalCommand(IMUserMessage{UserID: userID, Platform: "desktop", Text: analysisText}, normalizeImmediateCommandText(analysisText))
		reply := ""
		if resp != nil {
			reply = strings.TrimSpace(resp.Text)
			if reply == "" {
				reply = strings.TrimSpace(resp.Error)
			}
		}
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionStatusQuery,
			Reply:   reply,
		}
	}
	if ih.handler.hasCancelledTaskBoundary(userID) || !ih.handler.hasActiveLoopForUser(userID) {
		return progress.InterruptResult{}
	}

	// Get the active milestone tracker for this user.
	var tracker *progress.AgentProgressTracker
	if v, ok := ih.milestoneTrackers.Load(userID); ok {
		tracker = v.(*progress.AgentProgressTracker)
	}

	// Compute scheduling signals on the user-authored text only (analysisText
	// was stripped of host-injected attachment sections above).
	structure := progress.AnalyzeStructure(analysisText)

	// Relevance: compute embedding cosine similarity between the new message
	// and the current task description. When embedder is unavailable or task
	// has no embedding, relevance stays at -1 and Schedule() degrades to
	// domain match + structure only (two-signal mode).
	var relevance float64 = -1
	relevanceScorer := "-"
	if tracker != nil {
		emb := ih.currentEmbedder()
		if m := interruptRelevanceModelFor(emb); m != nil {
			// Embedder-specific relevance (Qwen3 file head, else the built-in
			// model): instruction-formatted vectors, calibrated onto the
			// scheduler bands. Score the user-authored text only. Host
			// attachment bodies are not part of the interrupt decision; the
			// 2026-10-06 picker incident was that boilerplate. The formatted
			// task vector lives in taskVecs, so the tracker's plain copy is
			// not read on this path.
			relevance = ih.modelRelevance(emb, m, tracker.Buffer().TaskDesc(), analysisText)
			if relevance >= 0 {
				if m == builtinQwen3InterruptRelevance {
					relevanceScorer = "builtin"
				} else {
					relevanceScorer = "file"
				}
			}
		} else if emb != nil && !embedding.IsNoop(emb) {
			// A task can start during embedding startup, before runAgentLoop had an
			// embedder available. Recover on the first interruption and cache the
			// result, instead of permanently using the broad domain-only fallback.
			taskEmbed := tracker.Buffer().TaskEmbed()
			if len(taskEmbed) == 0 {
				taskText := stripHostAttachmentSections(tracker.Buffer().TaskDesc())
				if taskText != "" {
					if vec, err := emb.Embed(taskText); err == nil && len(vec) > 0 {
						tracker.Buffer().SetTaskEmbed(vec)
						taskEmbed = vec
					}
				}
			}
			if len(taskEmbed) > 0 {
				if msgEmbed, err := emb.Embed(analysisText); err == nil && len(msgEmbed) > 0 {
					relevance = progress.CosineSimilarity(taskEmbed, msgEmbed)
					relevanceScorer = "cosine"
				}
			}
		}
	}

	// Domain match: use classifyTaskIntent (delegates to UIC when available)
	// on both the current task and the new message.
	domainMatch := false
	if tracker != nil {
		taskIntent := tracker.Buffer().TaskIntent()
		if taskIntent != "" {
			// Classify the new message's intent through the semantic intent path.
			newMsgResult := classifyTaskIntent(analysisText)
			newMsgIntent := string(newMsgResult.Intent)
			// Same intent label = same domain.
			domainMatch = newMsgIntent == taskIntent
			// Also match if both are in the "coding" family.
			if sameInterruptIntentFamily(taskIntent, newMsgIntent) {
				domainMatch = true
			}
		}
	}

	// Correction detection: if the new message is a near-identical restatement
	// of the original message that started the active loop (high character overlap
	// but not identical), the user is correcting/replacing their previous input,
	// not supplementing it. Override to Replace.
	//
	// This uses character-level edit distance ratio, NOT embedding cosine.
	// Embedding measures semantic similarity (high for both corrections AND
	// legitimate supplements on the same topic). Edit distance measures
	// structural identity — a correction shares 80%+ of the same characters
	// with only a few words changed. A legitimate supplement about the same
	// topic has entirely different character content despite high semantic overlap.
	//
	// Guards against false positives:
	//   - Identical messages are skipped (no correction needed)
	//   - Length ratio > 2:1 is skipped (likely supplement/expansion, not correction)
	//   - Very short messages (< 6 runes) are skipped (insufficient signal)
	var correctionDetected bool
	if tracker != nil {
		// Compare user-authored text on both sides: the original task message
		// may carry the same injected attachment section as the new one.
		originalText := stripHostAttachmentSections(tracker.Buffer().TaskDesc())
		originalText = strings.TrimSpace(originalText)
		origRunes := []rune(originalText)
		msgRunes := []rune(analysisText)
		if len(origRunes) >= 6 && len(msgRunes) >= 6 && originalText != analysisText {
			// Length ratio guard: if one message is more than 2x the other,
			// it's an expansion/supplement, not a correction.
			lenRatio := float64(len(origRunes)) / float64(len(msgRunes))
			if lenRatio < 1.0 {
				lenRatio = 1.0 / lenRatio
			}
			if lenRatio <= 2.0 {
				ratio := progress.CharOverlapRatio(originalText, analysisText)
				// A correction has high overlap but is NOT identical.
				// ratio == 1.0 means the messages are the same after whitespace
				// normalization — not a correction, likely a duplicate send.
				if ratio >= 0.70 && ratio < 1.0 {
					correctionDetected = true
					log.Printf("[interrupt] correction detected: user=%s overlap=%.2f orig_len=%d new_len=%d",
						userID, ratio, len(origRunes), len(msgRunes))
				}
			}
		}
	}

	decision := progress.Schedule(progress.ScheduleInput{
		Relevance:   relevance,
		DomainMatch: domainMatch,
		Structure:   structure,
	})

	// Correction override: when the scheduler would merge but we detected a
	// correction, cancel the old loop and let the message through as a new
	// request. Unlike a normal Replace (which consumes the message as a cancel
	// command), correction Replace must NOT consume the message — the corrected
	// text IS the new task.
	if correctionDetected && decision.Action == progress.ActionMerge {
		decision = progress.ScheduleDecision{
			Action:     progress.ActionReplace,
			Confidence: 0.85,
			Reason:     "correction override: near-identical restatement of original message",
		}
	}

	log.Printf("[interrupt] user=%s msg_len=%d analysis_len=%d action=%s conf=%.2f relevance=%.2f scorer=%s domain=%v reason=%s",
		userID, len([]rune(messageText)), len([]rune(analysisText)), decision.Action, decision.Confidence, relevance, relevanceScorer, domainMatch, decision.Reason)

	switch decision.Action {
	case progress.ActionReplace:
		// Correction-triggered Replace: cancel the old loop, but do NOT
		// consume the message. Return Handled=false so the message re-enters
		// normal processing as a fresh request (waits for session mutex,
		// starts a new loop with the corrected text). This is still an explicit
		// cancellation boundary, so it must not wait for a long-running tool
		// call to finish before admitting the corrected request.
		if correctionDetected {
			_ = ih.handler.cancelCurrentTaskForUser(userID, ih.handler.imCommandResponseLang(""))
			return progress.InterruptResult{
				Handled: false, // message NOT consumed — it becomes the new task
				Queued:  false, // not explicitly queued, just falls through
				Action:  progress.ActionReplace,
				// No Reply — the corrected message will be processed as a new
				// request; user sees its response, not a cancel notification.
			}
		}

		// Low-confidence Replace (e.g. negation detected but could be a
		// modification like "帮我把那个订单取消了") — don't execute immediately.
		// Return PendingConfirm so the gateway holds the message and asks
		// the user to pick an action. If the user doesn't respond before
		// TTL, the gateway re-dispatches as a normal queued message.
		if decision.Confidence < 0.70 {
			return progress.InterruptResult{
				PendingConfirm: true,
				Action:         progress.ActionReplace,
				Reply:          "检测到可能要停止当前任务，确认吗？",
				Corrections: []progress.CorrectionOption{
					progress.NewCorrectionOption("确认打断", progress.ActionReplace),
					progress.NewCorrectionOption("补充当前任务", progress.ActionMerge),
					progress.NewCorrectionOption("排队等候", progress.ActionQueue),
				},
			}
		}
		cancelled := ih.handler.cancelCurrentTaskForUser(userID, ih.handler.imCommandResponseLang(""))
		cancelReply := "已停止当前任务。"
		if cancelled != nil && strings.TrimSpace(cancelled.Text) != "" {
			cancelReply = cancelled.Text
		}
		if tracker != nil {
			if summary := tracker.CompletedOutputSummary(); summary != "" {
				cancelReply += "\n" + i18n.Tf(i18n.MsgMilestoneDoneList, trackerLang(tracker), summary)
			}
		}
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionReplace,
			Reply:   cancelReply,
		}

	case progress.ActionStatusQuery:
		reply := i18n.T(i18n.MsgStatusInProgress, interruptReplyLang(ih))
		if tracker != nil {
			reply = tracker.ProgressSummary()
		}
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionStatusQuery,
			Reply:   reply,
			// StatusQuery is read-only — no corrections needed.
		}

	case progress.ActionMerge:
		// Grade the injection by signal strength so LLM treats it with
		// appropriate priority (directive > supplement > note).
		injection := classifyMergeInjection(messageText, decision, progress.ScheduleInput{
			Relevance:   relevance,
			DomainMatch: domainMatch,
			Structure:   structure,
		})
		// Merge has two distinct meanings. A negation directive asks to change
		// the current approach, so it interrupts the in-flight model/tool
		// operation (tryInjectActiveReplan). A plain supplement — including a
		// continuation such as "继续" — only adds information to the current
		// task: it is accepted atomically without cancelling any work
		// (tryInjectActiveSupplement), delivered at the next conversation
		// boundary, and the loop's finalization guard refuses to commit a final
		// response until it has been delivered. Cancelling the in-flight work
		// here used to make the loop skip the tool call the model had just
		// decided to run ("Tool call skipped because newer user guidance
		// arrived before execution"), so a merged task made no progress and each
		// further "继续" repeated the skip.
		enqueue := func() { ih.handler.accumulateInjection(userID, injection) }
		mode := "supplement"
		accepted := false
		if structure.HasNegation {
			mode = "replan"
			accepted = ih.handler.tryInjectActiveReplan(userID, enqueue)
		} else {
			accepted = ih.handler.tryInjectActiveSupplement(userID, enqueue)
		}
		if !accepted {
			// The loop sealed its final response (or ended) between the active
			// check and acceptance. Do not consume the message and do not claim
			// it was incorporated: fall back to normal queueing so the text
			// becomes the next turn instead of being stranded.
			log.Printf("[interrupt] merge rejected (loop closed) user=%s mode=%s", userID, mode)
			return progress.InterruptResult{
				Handled: false,
				Queued:  true,
				Action:  progress.ActionQueue,
				Reply:   interruptQueueReply(ih),
			}
		}
		log.Printf("[interrupt] merge accepted user=%s mode=%s", userID, mode)
		lang := interruptReplyLang(ih)
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionMerge,
			Reply: askUserHintPick(lang,
				"Got it — added to the current task.",
				"收到，已纳入当前任务。",
				"收到，已納入當前任務。"),
			Corrections: []progress.CorrectionOption{
				progress.NewCorrectionOption(askUserHintPick(lang, "Switch to interrupt", "改为打断", "改為打斷"), progress.ActionReplace),
				progress.NewCorrectionOption(askUserHintPick(lang, "Switch to queue", "改为排队", "改為排隊"), progress.ActionQueue),
			},
		}

	case progress.ActionQueue:
		// Don't consume the message — let it queue normally in the gateway.
		// The gateway will process it after the current loop releases the lock.
		// Queued=true tells the gateway to send Reply as instant feedback.
		//
		// No corrections: the message is already in the gateway's lock queue
		// and will be processed when the current task finishes. Offering
		// corrections here would risk double-processing (once via correction,
		// once via the queue).
		return progress.InterruptResult{
			Handled: false,
			Queued:  true,
			Action:  progress.ActionQueue,
			Reply:   interruptQueueReply(ih),
		}

	default:
		return progress.InterruptResult{}
	}
}

// interruptQueueReply is the instant feedback shown when a message is queued
// behind the current task instead of merging into it.
func interruptQueueReply(ih *imInterruptHandler) string {
	return askUserHintPick(interruptReplyLang(ih),
		"Got it — I'll handle it after the current task finishes.",
		"收到，当前任务完成后处理。",
		"收到，当前任務完成後處理。")
}

// classifyMergeInjection determines the injection prefix based on signal
// strength. Three tiers ensure LLM treats the injected message with
// appropriate priority:
//
//   - Directive: negation detected → user wants to CHANGE the current approach
//   - Supplement: high confidence merge → user adds a clear requirement
//   - Note: medium confidence → informational, LLM may consider
//
// This is not a keyword hack — the tiers are determined by computable signals
// (negation structure + scheduler confidence), and the prefix wording exploits
// LLM instruction-following characteristics (stronger wording = higher compliance).
func classifyMergeInjection(text string, decision progress.ScheduleDecision, input progress.ScheduleInput) string {
	if input.Structure.HasNegation {
		// "不要 Python 改 C++"、"别用那个库"
		return "[用户要求修改——必须立即执行] " + text
	}
	if decision.Confidence >= 0.80 {
		// High-confidence merge = clear supplementary requirement.
		return "[用户补充需求——请在当前任务中纳入] " + text
	}
	// Medium confidence = possibly relevant information.
	return "[用户补充] " + text
}

// HandleCorrection executes a user-initiated correction of a previous
// scheduling decision. This is called when the user clicks a correction
// button (e.g. "改为打断" after a Merge decision).
//
// Parameters:
//   - userID: the user who clicked the correction
//   - messageText: the original message that was scheduled
//   - originalAction: the action that was originally taken
//   - correctionAction: the action the user wants instead
//
// Returns an InterruptResult describing what was done.
func (ih *imInterruptHandler) HandleCorrection(
	userID string,
	messageText string,
	originalAction progress.ScheduleAction,
	correctionAction progress.ScheduleAction,
) progress.InterruptResult {
	log.Printf("[correction] user=%s original=%s correction=%s msg_len=%d",
		userID, originalAction, correctionAction, len([]rune(messageText)))

	switch correctionAction {
	case progress.ActionReplace:
		// User wants to interrupt — cancel the current task.
		// If the original was Merge, try to retract the pending injection.
		// If already consumed, the message was processed — cancellation still
		// proceeds (user explicitly asked to interrupt).
		if originalAction == progress.ActionMerge {
			ih.handler.pendingInjection.LoadAndDelete(userID) // best-effort retract
		}
		// A correction is an explicit user cancellation just like /stop. It must
		// use the non-blocking policy so a stuck tool call cannot keep the
		// correction button waiting for CancelSessionForUser's 30-second grace.
		cancelled := ih.handler.cancelCurrentTaskForUser(userID, ih.handler.imCommandResponseLang(""))
		reply := "已改为打断。"
		if cancelled != nil && strings.TrimSpace(cancelled.Text) != "" {
			reply += "\n" + cancelled.Text
		}
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionReplace,
			Reply:   reply,
		}

	case progress.ActionQueue:
		// User wants to queue instead of merge — remove the pending injection
		// and let the message go through normal queuing.
		if originalAction == progress.ActionMerge {
			// Try to delete the injection. If it was already consumed by the
			// agent loop, the message has already been processed — don't
			// re-dispatch (that would cause double processing).
			if _, loaded := ih.handler.pendingInjection.LoadAndDelete(userID); !loaded {
				return progress.InterruptResult{
					Handled: true,
					Action:  progress.ActionQueue,
					Reply: askUserHintPick(interruptReplyLang(ih),
						"The message was already processed by the current task; it cannot be queued.",
						"消息已被当前任务处理，无法改为排队。",
						"消息已被當前任務處理，無法改為排隊。"),
				}
			}
		}
		return progress.InterruptResult{
			Handled: false,
			Queued:  true,
			Action:  progress.ActionQueue,
			Reply: askUserHintPick(interruptReplyLang(ih),
				"Switched to queue — I'll handle it after the current task finishes.",
				"已改为排队，当前任务完成后处理。",
				"已改為排隊，當前任務完成後處理。"),
		}

	case progress.ActionMerge:
		// User wants to inject into current task instead of queuing.
		// Prefix included here — consumption side does NOT add another.
		// This is a correction of a previous scheduling decision, not a new
		// interruption: accept it atomically on the same additive path as a
		// normal supplement so it cannot be stranded behind a final response.
		injection := "[用户补充] " + messageText
		accepted := ih.handler.tryInjectActiveSupplement(userID, func() {
			ih.handler.accumulateInjection(userID, injection)
		})
		if !accepted {
			return progress.InterruptResult{
				Handled: false,
				Queued:  true,
				Action:  progress.ActionQueue,
				Reply: askUserHintPick(interruptReplyLang(ih),
					"The current task already finished; this message will be handled as a new message.",
					"当前任务已完成，这条消息将作为新消息处理。",
					"當前任務已完成，這條消息將作為新消息處理。"),
			}
		}
		return progress.InterruptResult{
			Handled: true,
			Action:  progress.ActionMerge,
			Reply: askUserHintPick(interruptReplyLang(ih),
				"Switched — injected into the current task.",
				"已改为注入当前任务。",
				"已改為注入當前任務。"),
		}

	default:
		return progress.InterruptResult{
			Reply: askUserHintPick(interruptReplyLang(ih),
				"Unsupported correction action.",
				"不支持的纠正操作。",
				"不支持的纠正操作。"),
		}
	}
}

func trackerLang(tracker *progress.AgentProgressTracker) string {
	if tracker == nil {
		return "zh"
	}
	return tracker.UILang()
}

func interruptReplyLang(ih *imInterruptHandler) string {
	if ih == nil || ih.handler == nil {
		return "zh"
	}
	return ih.handler.imUILang()
}
