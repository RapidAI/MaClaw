package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// desktopRunStatusLine is the live status of a run for the bot's status area
// (above its chat), not a chat message (Daniel 11-11 21:10): the run id,
// how far it is, its latest measurable progress, and any background job with
// its next watcher check. Chat keeps only stage results, a stall, a failure
// and the final reply. lang is the operator's interface tag stamped on the
// run ("bot_lang"); an empty tag keeps the Chinese lines.
func desktopRunStatusLine(runID string, lang string) string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ""
	}
	say := func(hans, hant, en string) string {
		return desktopbot.HostPick(lang, hans, hant, en)
	}
	parts := []string{say("单号 ", "單號 ", "Run ") + desktopRuneHead(runID, 12)}
	if snap, ok := desktopWatchdogSnapshot(runID); ok {
		if snap.steps > 0 {
			parts = append(parts, say("第 ", "第 ", "step ")+strconv.Itoa(snap.steps)+say(" 步", " 步", "s"))
		}
		why := strings.TrimSpace(snap.stageWhy)
		if why == "" {
			why = strings.TrimSpace(snap.progressWhy)
		}
		if why != "" && !snap.lastProgress.IsZero() {
			parts = append(parts, snap.lastProgress.Format("15:04")+" "+desktopRuneHead(strings.ReplaceAll(why, "\n", " "), 60))
		}
		if snap.stallWarned {
			parts = append(parts, say(
				"自 "+snap.lastProgress.Format("15:04")+" 起没有可测的进展",
				"自 "+snap.lastProgress.Format("15:04")+" 起沒有可測的進展",
				"no measurable progress since "+snap.lastProgress.Format("15:04")))
		}
	}
	if note := desktopSupplementStatusPhrase(runID, lang); note != "" {
		parts = append(parts, note)
	}
	if note := strings.TrimSpace(agentservice.RunRuntimeStatus(runID)); note != "" {
		parts = append(parts, desktopRuneHead(note, 120))
	}
	if j := desktopLongJobForRun(runID); j != nil {
		parts = append(parts, desktopLongJobStatusPhrase(j, desktopLongJobNow(), lang))
	}
	if note := desktopLatestProcess(runID); note != "" {
		parts = append(parts, desktopRuneHead(strings.ReplaceAll(note, "\n", " "), 80))
	}
	return strings.Join(parts, " · ")
}

func desktopLongJobStatusPhrase(j *desktopLongJob, now time.Time, lang string) string {
	say := func(hans, hant, en string) string {
		return desktopbot.HostPick(lang, hans, hant, en)
	}
	age := strconv.Itoa(int(now.Sub(j.Started).Minutes()))
	switch j.Status {
	case "running":
		s := say(
			"后台任务运行中（已 "+age+" 分钟）",
			"後台任務執行中（已 "+age+" 分鐘）",
			"background job running ("+age+" min)")
		if !j.NextCheck.IsZero() {
			s += say("，下次查看 ", "，下次查看 ", ", next check ") + j.NextCheck.Format("15:04")
			if r := strings.TrimSpace(j.CheckReason); r != "" {
				s += say("（", "（", " (") + desktopRuneHead(r, 40) + say("）", "）", ")")
			}
		}
		return s
	case "stalled":
		return say(
			"后台任务还在，但 "+j.stallBound().Round(time.Minute).String()+" 没有新日志",
			"後台任務還在，但 "+j.stallBound().Round(time.Minute).String()+" 沒有新日誌",
			"background job alive but no new logs for "+j.stallBound().Round(time.Minute).String())
	case "done":
		return desktopLongJobDoneHeadFor(j, lang)
	default:
		return say("后台任务失败", "後台任務失敗", "background job failed")
	}
}
