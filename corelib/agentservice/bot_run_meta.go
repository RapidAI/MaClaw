package agentservice

import "strings"

// botTaskMetaKey is the short user-facing line shown on a bot's task list.
// The run used to keep only correlation ids, so a live turn had no title.
const botTaskMetaKey = "bot_task"

const botTaskRunes = 160

// stampBotRunIdentity copies the desktop bot's id and a short task line onto
// the run. The user message already stores the full text; the run keeps the
// line the task list can show without loading that message.
func stampBotRunIdentity(run *Run, meta map[string]string, content string) {
	if run == nil {
		return
	}
	if run.Metadata == nil {
		run.Metadata = map[string]string{}
	}
	// client_message_id is the one key that ties this run to the turn that
	// started it. Hub keeps an admission row for that turn while the run is
	// still starting, and the task list merges the two rows by this key: one
	// piece of work, one card. Without it the same work showed twice — a
	// 「排队中」 row without a run id beside the 「进行中」 row that had one.
	// bot_lang is the operator's interface tag from the hub request. The
	// run's later host sentences (watchdog receipts, status lines, finish
	// sentences) are worded in it; an absent tag keeps the Chinese lines.
	for _, key := range []string{"bot_id", "bot_lang", "bot_phase", "bot_origin", "bot_desktop", "schedule_task", "long_job_id", "long_job_outcome", "long_job_watch", "source_run_id", "commitment_id", "control_input", "client_message_id", "user_supplemented"} {
		if strings.TrimSpace(run.Metadata[key]) != "" {
			continue
		}
		if v := strings.TrimSpace(meta[key]); v != "" {
			run.Metadata[key] = v
		}
	}
	if strings.TrimSpace(run.Metadata[botTaskMetaKey]) != "" {
		return
	}
	task := ""
	if meta != nil {
		task = clipBotTask(meta[botTaskMetaKey])
	}
	if task == "" && !controlInputMeta(meta) && !desktopContinuationMeta(meta) {
		// A machine-injected control instruction (the long-job outcome brief,
		// the watch sweep, the self-continuation) is not the person's words:
		// deriving the title from it leaked the instruction itself into task
		// lists and result quotes (2026-12-05, the 完成汇报 brief showing as a
		// 「…」 quote above the bot's reply).
		task = clipBotTask(content)
	}
	if task != "" {
		run.Metadata[botTaskMetaKey] = task
	}
}

func clipBotTask(content string) string {
	content = strings.TrimSpace(content)
	if content == "" || content == restartNoticeContinue {
		return ""
	}
	// A timer body is the quiet preface, then the user's action on the next line.
	if strings.HasPrefix(content, "这一轮是例行检查") {
		if i := strings.Index(content, "\n"); i >= 0 {
			content = strings.TrimSpace(content[i+1:])
		}
	}
	content = strings.Join(strings.Fields(content), " ")
	if content == "" || content == restartNoticeContinue {
		return ""
	}
	runes := []rune(content)
	if len(runes) <= botTaskRunes {
		return content
	}
	return string(runes[:botTaskRunes]) + "…"
}

// desktopContinuationMeta reports whether the input is a handoff
// continuation: the sentence is the host's instruction ("桌面已自动交还给你…"),
// not the person's words, so it must never become the duty's title.
func desktopContinuationMeta(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta["desktop_continuation"])) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// controlInputMeta reports whether the input was machine-injected control
// text rather than something the person (or a teammate bot) actually said.
func controlInputMeta(meta map[string]string) bool {
	if meta == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta["control_input"])) {
	case "1", "true", "yes":
		return true
	}
	return false
}
