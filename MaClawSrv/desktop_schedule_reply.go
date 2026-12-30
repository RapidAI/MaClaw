package main

import (
	"context"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// The sentence a scheduled round shows the person is written by the model.
//
// A timer's result used to reach the person as a machine receipt: the task
// title in front of it, a fixed "this one cannot be confirmed finished"
// under it, and the model's own sentence at the bottom. The model's sentence
// was the only part that read like a person talking (2026-12-06, 小模型训练:
// 「检查 macmini 上的硬负样本重训实验：ssh -o StrictHostKeyChecking=no ...」
// above "hn 实验还在跑...").
//
// This file owns the two host halves of that: the rule the model writes
// under, and the one extra model call that turns the round's result into
// the sentence the person reads. The host adds nothing of its own: no status
// line, no evidence clause, no title.

// desktopScheduleReplyRule is the person-facing rule of a timer's round.
// It sits under the action text, so the model reads it as it writes the
// sentence the person will get.
const desktopScheduleReplyRule = "这一轮的结果要写成一条给这个人的消息，就像平时跟人说话那样：先说你看了什么，再说现在是什么情况，只说和上一轮不一样的地方。" +
	"一两句话就够，不要写成工作日志，不要列步骤。" +
	"上面那件事是定时任务登记时写下来的，是机器文本：照着做就行，不要把它抄给这个人。" +
	"这条消息里不许出现命令、命令行、脚本、代码、参数、路径、密钥、主机名、端口、账号、工作目录和终端输出，用大白话说你做了什么事。" +
	"没有核实的事情不要说成已经完成；还在跑、结果还没出来、或者需要这个人做决定，就照实说还在等什么。" +
	"如果这一轮只是例行检查，没有新进展、没有新消息、结果和上一轮差不多、还在等同一件事，或者不需要这个人做任何事，就只回复 NO_UPDATE，不要写任何解释、安抚或「没打扰你」之类的话。"

// desktopScheduleOutcomeText is the measured state of a round in words the
// model can put into a sentence. It is the ground truth the rewrite uses:
// the run's own prose may claim more than the host measured.
func desktopScheduleOutcomeText(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case agentservice.TaskOutcomeDone:
		return "这一轮的任务按计划做完了"
	case agentservice.TaskOutcomePartial:
		return "这一轮只做完了一部分"
	case agentservice.TaskOutcomeBlocked:
		return "这一轮卡住了，已经停下"
	case agentservice.TaskOutcomeNotSubmitted:
		return "这一轮该交出去的东西没有交出去"
	case agentservice.TaskOutcomeUnconfirmed:
		return "这一轮提交后没有拿到成功结果，未完成"
	case agentservice.TaskOutcomeUnverified:
		return ""
	case agentservice.TaskOutcomeAwaitingUser:
		return "这一轮在等这个人回复"
	case agentservice.TaskOutcomeRunning:
		return "这一轮交给后台在跑"
	default:
		return ""
	}
}

// desktopModelSentToUser remembers the sentence the model sent to the
// person while the round was still running.
//
// The receipt's own sentence is stamped onto the same metadata field
// (send_to_user) when the run ends, so the field cannot tell the two apart
// afterwards. The host stamp made every round look like a round that had
// already spoken, and the model call that rewrites a timer's reply never ran.
var desktopModelSentToUser sync.Map // run id -> the model's own sentence

// desktopNoteModelSentToUser records the sentence the model sent during the
// round. It is called before the host stamps the receipt on the message.
func desktopNoteModelSentToUser(runID, sentence string) {
	runID = strings.TrimSpace(runID)
	sentence = strings.TrimSpace(sentence)
	if runID == "" || sentence == "" {
		return
	}
	desktopModelSentToUser.Store(runID, sentence)
}

// desktopModelSpoke reports whether the model already sent the person a
// message during this round. Such a round needs no second message.
func desktopModelSpoke(runID string) bool {
	_, ok := desktopModelSentToUser.Load(strings.TrimSpace(runID))
	return ok
}

// desktopMachineSentence is the round's own words: no host status line, no
// command, no evidence clause. This is what a machine round shows the person
// when the host does not add anything of its own.
func desktopMachineSentence(msg *agentservice.Message) string {
	if msg == nil {
		return ""
	}
	text := strings.TrimSpace(msg.Content)
	if text == "" && msg.Metadata != nil {
		text = strings.TrimSpace(msg.Metadata["send_to_user"])
	}
	if text == "" {
		return ""
	}
	text = desktopbot.StripCommandText(text)
	cleaned := desktopScheduleCleanPersonText(text)
	if cleaned == "" {
		// The person still gets the round's own words.
		return strings.TrimSpace(text)
	}
	return cleaned
}

// desktopMachineSentenceFrom is the round's own words, with the sentence
// the model declared as the fallback. The declaration is the model's own
// too, but it may carry the host's completion word when the model copied
// the format it saw in the last round.
func desktopMachineSentenceFrom(msg *agentservice.Message, fallback string) string {
	if own := desktopMachineSentence(msg); own != "" {
		return own
	}
	fallback = desktopbot.StripCommandText(strings.TrimSpace(fallback))
	return desktopScheduleCleanPersonText(fallback)
}

// desktopMessageIsMachineOrigin reports whether a round's input was written
// by the engine and not by the person. A machine round speaks about the
// machine's work: its reply carries no command and no title.
func desktopMessageIsMachineOrigin(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta["control_input"])) {
	case "1", "true", "yes":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(meta["bot_origin"])) {
	case "schedule", "recovery", "event", "background":
		return true
	}
	return false
}

// desktopRunIsScheduleOrigin reports whether this run is a timer's own
// round. Only those rounds get the model's own sentence as their reply.
func desktopRunIsScheduleOrigin(run *agentservice.Run) bool {
	if run == nil || run.Metadata == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(run.Metadata["bot_origin"]), "schedule") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(run.Metadata["control_input"]), "true")
}

// desktopScheduleReplyRewrite writes the person-facing sentence of a
// timer's round.
//
// The draft the run produced is the model's own words; this call asks the
// model to say it once more, with the measured outcome and the previous
// round beside it, so the sentence reads like a person and stays true to
// what the host measured. A model that is unavailable, a call that fails or
// a sentence that comes back empty all leave the draft in place: the person
// still gets an answer.
func desktopScheduleReplyRewrite(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, run *agentservice.Run, msg *agentservice.Message) {
	if msg == nil || run == nil || svc == nil {
		return
	}
	if !desktopRunIsScheduleOrigin(run) {
		return
	}
	// A scheduled round that hit a watchdog stop with no concrete deliverable
	// (for example, the remote desktop was offline) must not push generic
	// "这一步连续几次没走通…麻烦看下当前页面" boilerplate into the user's chat:
	// the user is not looking at any page and has no actionable context.
	if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["watchdog_schedule_silent"]) == "1" {
		desktopScheduleReplyLog(run, "silenced watchdog stop on schedule")
		desktopSilenceScheduleRun(run, msg)
		return
	}
	// The model's own call is the only sign that the person already got a
	// message: the host stamps its receipt on the same field afterwards.
	modelSpoke := desktopModelSpoke(run.ID)
	// The sentence the person read is the visible one: a round that
	// declared its result in the finish record keeps that sentence in the
	// metadata, not in the assistant prose.
	draft := ""
	if msg.Metadata != nil {
		draft = strings.TrimSpace(msg.Metadata["send_to_user"])
	}
	if draft == "" {
		draft = strings.TrimSpace(msg.Content)
	}
	if draft == "" || desktopbot.Filler(draft) {
		desktopScheduleReplyLog(run, "no draft")
		return
	}
	if desktopIsGenericWatchdogReply(draft) {
		desktopScheduleReplyLog(run, "silenced generic watchdog reply on schedule")
		desktopSilenceScheduleRun(run, msg)
		return
	}
	if stripped, silent := desktopStripSilentToken(draft); silent {
		desktopScheduleReplyLog(run, "silent token")
		desktopSilenceScheduleRun(run, msg)
		return
	} else if stripped != draft {
		draft = stripped
	}
	// A round that says the same thing as the previous round says nothing
	// new. The host's own long-job watcher has this gate (NO_UPDATE), but
	// a bot-registered timer had only the prompt, so a "still cannot
	// confirm" round was broadcast every period (Bot 1, 2026-12-10: the
	// same "还不能确认已经完成" paragraph arrived again and again).
	//
	// The comparison is against the sentence the person actually read
	// last time, so the host's own status line does not make two
	// different rounds look identical.
	previous := desktopScheduleLastRoundForRun(ctx, svc, scope, run)
	if previous != "" && desktopScheduleSameVisibleRound(previous, draft) {
		desktopScheduleReplyLog(run, "the same as the previous round")
		desktopSilenceScheduleRun(run, msg)
		return
	}
	// The host's own completion word ("做成了。") is not part of what the
	// person read: it is a receipt stamp in front of the model's sentence.
	draft = desktopScheduleStripCompletionLead(draft)
	if draft == "" || desktopbot.Filler(draft) {
		desktopScheduleReplyLog(run, "draft is empty after the host shell")
		return
	}
	// The command never reaches the person, not even when the model could
	// not be asked to write the sentence again.
	draft = desktopbot.StripCommandText(draft)
	if draft == "" {
		desktopSilenceScheduleRun(run, msg)
		desktopScheduleReplyLog(run, "draft was only a command")
		return
	}
	// The draft may carry the host's own label from an earlier round.
	// Cleaning it away is the point; a draft that is nothing but the label
	// keeps its own words, because an empty message is worse than a clumsy
	// one.
	if cleaned := desktopScheduleCleanPersonText(draft); cleaned != "" {
		draft = cleaned
	} else {
		desktopScheduleReplyLog(run, "the draft was only the host's own line")
	}
	msg.Content = draft
	if msg.Metadata != nil && strings.TrimSpace(msg.Metadata["send_to_user"]) != "" {
		// Keep send_to_user synced with the cleaned draft so early exits
		// (modelSpoke, unavailable model, rewrite failure, empty rewrite)
		// never leak a stale "做成了。\n..." host shell or command text into
		// notification_outbox.
		msg.Metadata["send_to_user"] = draft
	}
	if modelSpoke {
		// The model already sent its own sentence to the person during the
		// round. That sentence is on the surface already; a second version
		// of it would be a second message about the same round.
		desktopScheduleReplyLog(run, "the model already spoke")
		return
	}
	cfg, ok := desktopScheduleReplyModelConfig(ctx, svc, scope, run)
	if !ok {
		desktopScheduleReplyLog(run, "no model for the rewrite")
		return
	}
	outcome := ""
	if msg.Metadata != nil {
		outcome = strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey])
	}
	text, err := desktopScheduleReplyCompose(ctx, cfg, nil, agent.DesktopReplyInput{
		Previous:    previous,
		Draft:       draft,
		Outcome:     outcome,
		OutcomeText: desktopScheduleOutcomeText(outcome),
	})
	if err != nil {
		log.Printf("[desktop-schedule] reply rewrite failed run=%s err=%v", run.ID, err)
		return
	}
	text = desktopbot.StripCommandText(strings.TrimSpace(text))
	if text == "" {
		desktopScheduleReplyLog(run, "the rewrite came back empty")
		return
	}
	if stripped, silent := desktopStripSilentToken(text); silent {
		desktopScheduleReplyLog(run, "rewrite decided silent (no new update)")
		desktopSilenceScheduleRun(run, msg)
		return
	} else if stripped != text {
		text = stripped
	}
	// The model sometimes answers with the host's own label ("这一轮实际核到
	// 的状态是，这件事已经做完了。"). That line is the host's note, not the
	// person's message: drop it, and keep the draft if nothing is left.
	cleaned := desktopScheduleCleanPersonText(text)
	if cleaned == "" {
		desktopScheduleReplyLog(run, "the rewrite was only the host's own line")
		return
	}
	text = cleaned
	msg.Content = text
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["send_to_user"] = text
	if strings.TrimSpace(msg.Metadata["send_to_user_kind"]) == "" {
		msg.Metadata["send_to_user_kind"] = "report"
	}
	desktopScheduleReplyLog(run, "rewritten")
}

// desktopIsGenericWatchdogReply reports whether text is one of the bare
// generic watchdog stop or context-free failure fallback sentences (with no
// concrete files, links, or job details attached). On a scheduled round, those
// sentences give the user no actionable context and should stay silent.
func desktopIsGenericWatchdogReply(text string) bool {
	cleaned := strings.TrimSpace(desktopScheduleCleanPersonText(text))
	if cleaned == "" {
		cleaned = strings.TrimSpace(text)
	}
	if cleaned == "" {
		return false
	}
	for _, why := range []string{"loop", "errors", "refused", "stalled", ""} {
		if cleaned == strings.TrimSpace(desktopWatchdogReply(why)) {
			return true
		}
	}
	switch cleaned {
	case desktopWatchdogNodeOfflineReply,
		"这件我没做成，中途出了问题，我停在当前页面，没有重复提交任何东西。你说一声我再试一次。",
		"这件我没做成，中途出了问题。你说一声我再试一次。":
		return true
	}
	return false
}

// desktopSilenceScheduleRun silences the message and clears any user-waiting
// state on the run so PersistRunReceipt does not leave a silent scheduled run
// paused and waiting for user input on a message the user never saw.
func desktopSilenceScheduleRun(run *agentservice.Run, msg *agentservice.Message) {
	desktopSilenceScheduleMessage(msg)
	if msg != nil && msg.Metadata != nil {
		if oc := strings.TrimSpace(msg.Metadata[agentservice.TaskOutcomeKey]); agentservice.TaskOutcomeNeedsUser(oc) {
			delete(msg.Metadata, agentservice.TaskOutcomeKey)
		}
	}
	if run != nil {
		run.WaitingForUser = false
		if run.Status == agentservice.RunStatusPaused {
			run.Status = agentservice.RunStatusSucceeded
		}
		if run.Metadata != nil {
			if oc := strings.TrimSpace(run.Metadata[agentservice.TaskOutcomeKey]); agentservice.TaskOutcomeNeedsUser(oc) {
				delete(run.Metadata, agentservice.TaskOutcomeKey)
			}
		}
	}
}

// desktopSilenceScheduleMessage clears every user-visible field of a scheduled
// round that has nothing new to report, so downstream delivery and receipt
// code treat it as silent uniformly.
func desktopSilenceScheduleMessage(msg *agentservice.Message) {
	if msg == nil {
		return
	}
	msg.Content = ""
	if msg.Metadata == nil {
		msg.Metadata = map[string]string{}
	}
	msg.Metadata["send_to_user"] = ""
	delete(msg.Metadata, "send_to_user_kind")
}

// desktopScheduleSameVisibleRound reports whether this round says exactly
// what the previous round said.
//
// Both sides are stripped of the host's own lines first: the status line
// ("这件还不能确认已经完成") is the same in every round of an unfinished
// task, so keeping it in the comparison would make two different rounds
// look identical and silence the one that actually said something new.
//
// The comparison is on the person's words, not on the run: a round that
// reports a different progress line is a new fact even when the sentence
// around it is the same.
func desktopScheduleSameVisibleRound(previous, current string) bool {
	prev := desktopScheduleCleanPersonText(previous)
	cur := desktopScheduleCleanPersonText(current)
	if prev == "" || cur == "" {
		return false
	}
	return prev == cur
}

// desktopScheduleReplyLog writes what happened to a timer's reply. The
// person's message is the only proof that a round read like a person, so
// the round's own words are worth a line in the log next to them.
func desktopScheduleReplyLog(run *agentservice.Run, what string) {
	if run == nil {
		return
	}
	log.Printf("[desktop-schedule] reply run=%s %s", run.ID, what)
}

// The two calls the rewrite makes. Tests replace them with a canned
// sentence and a canned model.
var (
	desktopScheduleReplyCompose     = agent.ComposeDesktopReply
	desktopScheduleReplyModelConfig = desktopScheduleReplyModel
)

// desktopScheduleReplyModel is the model that wrote the round. It is the
// same one the turn used, so the sentence sounds like the same assistant.
func desktopScheduleReplyModel(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, run *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
	if svc == nil || run == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	principal := agentservice.Principal{
		TenantID: strings.TrimSpace(scope.TenantID),
		UserID:   strings.TrimSpace(scope.UserID),
	}
	// The raw config, not the sanitized one: the sanitized copy masks the
	// provider key, and the rewrite would go out with a masked key and come
	// back 401 (2026-12-06, 小模型训练: the turn itself answered fine).
	userCfg, err := svc.GetRawUserConfig(ctx, principal)
	if err != nil || userCfg == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	instanceMeta := map[string]string{}
	if inst, err := svc.GetInstance(ctx, principal, strings.TrimSpace(run.InstanceID)); err == nil && inst != nil {
		instanceMeta = inst.Metadata
	}
	// Refresh an expiring OAuth grant before the turn resolves its role; a
	// schedule reply runs unattended, so a 401 here has no operator watching.
	turnCfg, refreshErr := svc.RefreshTurnOAuthTokens(ctx, principal, userCfg.AppConfig)
	if refreshErr != nil {
		log.Printf("[llm-oauth] schedule reply oauth refresh did not persist: %v", refreshErr)
	}
	cfg, err := agentservice.ResolveTurnLLMRole(turnCfg, run.Metadata, instanceMeta)
	if err != nil {
		return corelib.MaclawLLMConfig{}, false
	}
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return cfg, true
}

// desktopSchedulePreviousRound is what the person was told last time.
//
// One session per task holds the rounds, so the sentence of the previous
// round is the last sentence that session carries. The task row's own result
// is the first place to look; the session is the one that knows what the
// person actually read.
func desktopSchedulePreviousRound(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, instanceID string, task *scheduler.ScheduledTask) string {
	if task == nil {
		return ""
	}
	if text := desktopScheduleLastRoundText(task); text != "" {
		return text
	}
	if svc == nil {
		return ""
	}
	key := "schedule:" + strings.TrimSpace(task.ID)
	sessionID := ""
	sessions, err := svc.ListSessions(ctx, principal, instanceID, agentservice.ListSessionsInput{})
	if err != nil {
		return ""
	}
	for _, sess := range sessions {
		if strings.TrimSpace(sess.Metadata["client_session_key"]) == key {
			sessionID = sess.ID
			break
		}
	}
	if sessionID == "" {
		return ""
	}
	return desktopScheduleSessionLastSentence(ctx, svc, principal, instanceID, sessionID, time.Time{})
}

// desktopScheduleLastRoundForRun is what the person was told last time, read
// from the session the round ran in. The host's own status line is not part
// of it: the model must not learn to write a fixed sentence.
func desktopScheduleLastRoundForRun(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, run *agentservice.Run) string {
	if run == nil {
		return ""
	}
	if run.Metadata != nil {
		taskID := strings.TrimSpace(run.Metadata["schedule_task"])
		if taskID != "" {
			if mgr := getSrvSchedulerManager(); mgr != nil {
				if task := mgr.Get(taskID); task != nil {
					if text := desktopScheduleCleanLastRound(task.LastResult); text != "" {
						return text
					}
				}
			}
		}
	}
	if svc == nil || strings.TrimSpace(run.SessionID) == "" {
		return ""
	}
	principal := agentservice.Principal{
		TenantID: strings.TrimSpace(scope.TenantID),
		UserID:   strings.TrimSpace(scope.UserID),
	}
	return desktopScheduleSessionLastSentence(ctx, svc, principal, run.InstanceID, run.SessionID, run.StartedAt)
}

// desktopScheduleSessionLastSentence is the last sentence a session shows
// the person. before keeps this round's own message out of it.
func desktopScheduleSessionLastSentence(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, instanceID, sessionID string, before time.Time) string {
	msgs, err := svc.ListMessages(ctx, principal, instanceID, sessionID, agentservice.ListMessagesInput{Role: agentservice.MessageRoleAssistant})
	if err != nil {
		return ""
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		if !before.IsZero() && !msg.CreatedAt.Before(before) {
			continue
		}
		text := ""
		if msg.Metadata != nil {
			text = strings.TrimSpace(msg.Metadata["send_to_user"])
		}
		if text == "" {
			text = strings.TrimSpace(msg.Content)
		}
		if text = desktopScheduleCleanLastRound(text); text != "" {
			return text
		}
	}
	return ""
}

// desktopScheduleCleanLastRound is the previous round's text without the
// host's status line and without the quiet filler.
func desktopScheduleCleanLastRound(last string) string {
	last = desktopScheduleCleanPersonText(last)
	if last == "" || desktopbot.Filler(last) {
		return ""
	}
	return last
}

// desktopScheduleCleanPersonText is a sentence the person may read: no
// evidence clause, no duplicate line, no host receipt, no host label.
//
// The host's own sentences are the machine's voice: the completion stamp
// ("做成了。"), the fixed status line ("这件还不能确认已经完成。") and the
// measurement label the model copied once ("这一轮实际核到的状态是，这件事
// 已经做完了。"). None of them is something a person said, and the label
// was the worst of them: it came back in the next round as "what you told
// the person last time", so the model kept writing it.
func desktopScheduleCleanPersonText(text string) string {
	text = desktopbot.CleanUserText(strings.TrimSpace(text))
	if text == "" {
		return ""
	}
	// The host's completion word is not what the person was told: it is a
	// receipt stamp. Leaving it in taught the model the format, and the next
	// round answered 「做成了。」 in front of its own sentence.
	text = desktopScheduleStripCompletionLead(text)
	if text == "" {
		return ""
	}
	text = desktopScheduleDropLabelSentences(text)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || desktopScheduleShellLine(trimmed) {
			continue
		}
		kept = append(kept, trimmed)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// desktopScheduleStripCompletionLead removes the host's completion word
// from the front of a sentence.
func desktopScheduleStripCompletionLead(text string) string {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if i == 0 && desktopScheduleCompletionLead(trimmed) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// desktopScheduleCompletionLead reports whether a line is only the host's
// completion word.
func desktopScheduleCompletionLead(line string) bool {
	switch strings.TrimSpace(line) {
	case "做成了。", "做完了。", "完成了。", "已经做完了。", "已完成。", "做好了。":
		return true
	}
	return false
}

// desktopScheduleShellLine reports whether a line is one of the host's own
// status sentences. The model never learns them from the previous round.
func desktopScheduleShellLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	for _, prefix := range []string{
		"这件还不能确认已经完成",
		"这件还没完全做成",
		"这件没做成",
		"这件没做完",
		"这件还没提交",
		"提交后没能确认结果",
		"后台任务还在跑",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return desktopScheduleLabelLine(line)
}

// desktopScheduleLabelLine matches the host's own measurement label in the
// form the model wrote it: 「这一轮实际核到的状态是，这件事已经做完了。」
// or 「宿主核到的状态（只是参考…）：…」。 A sentence of the model's own that
// merely mentions the state ("这次核到的状态跟上次一样") is not a label and
// stays.
var desktopScheduleLabelPattern = regexp.MustCompile(`核到的状态[^。！？\n]{0,24}?(是|[:：])`)

// desktopScheduleLabelLine reports whether a line is the host's own
// measurement label.
func desktopScheduleLabelLine(line string) bool {
	return desktopScheduleLabelPattern.MatchString(line)
}

// desktopScheduleSentence splits a text into its sentences.
var desktopScheduleSentence = regexp.MustCompile(`[^。！？!?\n]+[。！？!?]?`)

// desktopScheduleDropLabelSentences removes the host's own label from the
// text wherever it sits.
//
// The model does not always put the label on its own line: it appended it to
// its own sentence once ("…等它回来再修。这次核到的状态是，这件事已经做完
// 了。"). A line-based filter keeps that, so the label goes as a sentence.
func desktopScheduleDropLabelSentences(text string) string {
	if !desktopScheduleLabelPattern.MatchString(text) {
		return strings.TrimSpace(text)
	}
	var b strings.Builder
	for _, seg := range desktopScheduleSentence.FindAllString(text, -1) {
		trimmed := strings.TrimSpace(seg)
		if trimmed == "" {
			continue
		}
		if desktopScheduleLabelLine(trimmed) {
			continue
		}
		b.WriteString(seg)
	}
	return strings.TrimSpace(b.String())
}
