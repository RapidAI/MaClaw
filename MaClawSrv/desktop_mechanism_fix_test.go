package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// The receipt must not say the same thing twice: the host's own reason
// already names the drift stop, and the model repeats the raw sentence as
// its last words (Bot 1, 2026-12-10).
func TestDesktopFailureKeepTextDropsTheHostDriftSentence(t *testing.T) {
	if got := desktopFailureKeepText("相同参数已经执行成功，停止重复。要改结果，请换参数。"); got != "" {
		t.Fatalf("the host sentence was kept beside the receipt: %q", got)
	}
	if got := desktopFailureKeepText("相同参数之前已经执行过，这次没有再执行，结果仍然有效。要改结果，请换参数。"); got != "" {
		t.Fatalf("the skip sentence was kept beside the receipt: %q", got)
	}
	if got := desktopFailureKeepText("相同参数之前执行过，结果没有变化，停止重复。要改结果，请换参数。"); got != "" {
		t.Fatalf("the host sentence was kept beside the receipt: %q", got)
	}
	// A file the run wrote is still worth keeping.
	if got := desktopFailureKeepText("已经写出 /home/desktop/a.py"); !strings.Contains(got, "a.py") {
		t.Fatalf("the leftover was dropped: %q", got)
	}
}

// A timer round that says what the previous round said says nothing new.
// The host's own long-job watcher has this gate; a bot-registered timer
// had only the prompt, so "还不能确认已经完成" was broadcast every period
// (Bot 1, 2026-12-10).
func TestDesktopScheduleSameVisibleRound(t *testing.T) {
	same := "这件还不能确认已经完成：系统没有拿到可核验的结果证据。\n编译还在后台跑，等它出来我再报结果。"
	if !desktopScheduleSameVisibleRound(same, same) {
		t.Fatal("the same round was not recognised")
	}
	other := "这件还不能确认已经完成：系统没有拿到可核验的结果证据。\n子任务已经跑完了三个，指标还没出来。"
	if desktopScheduleSameVisibleRound(same, other) {
		t.Fatal("a round with new information was silenced")
	}
	if desktopScheduleSameVisibleRound("", same) {
		t.Fatal("an empty previous round matched")
	}
}

// The host already watches a background job and reports it. A second timer
// over the same job is a second reporter (Bot 1, 2026-12-10: a 10-minute
// watchdog of its own).
func TestDesktopScheduleRefusesASecondWatcherOfAWatchedJob(t *testing.T) {
	job := &desktopLongJob{
		ID:         "job_1",
		InstanceID: "inst_1",
		Command:    "nohup go build -tags purego -o build/maclaw_gui ./cmd/maclaw-gui/",
		Status:     "running",
	}
	if !desktopLongJobIsWatched(job) {
		t.Fatal("a running job was not recognised as watched")
	}
	if !desktopScheduleWatchesJob("去看看 go build purego 的结果", job) {
		t.Fatal("a timer over the watched job was not recognised")
	}
	if desktopScheduleWatchesJob("每天早上清理一次临时文件", job) {
		t.Fatal("an unrelated timer was treated as a watcher")
	}

	text := desktopScheduleJobAlreadyWatchedText(job)
	if !strings.Contains(text, "已经在被系统盯着") {
		t.Fatalf("the refusal does not say the host is watching: %q", text)
	}
	if !strings.Contains(text, "不需要再登记") {
		t.Fatalf("the refusal does not stop the second reporter: %q", text)
	}
}

// A finished job is not watched any more, so a timer over it is allowed.
func TestDesktopScheduleAllowsATimerOverAFinishedJob(t *testing.T) {
	job := &desktopLongJob{ID: "job_2", InstanceID: "inst_1", Command: "go build ./...", Status: "done"}
	if desktopLongJobIsWatched(job) {
		t.Fatal("a finished job was reported as watched")
	}
}

// The scope the schedule runs under is the instance it belongs to.
func TestDesktopLongJobOwnerNeedsAnIdentity(t *testing.T) {
	job := &desktopLongJob{ID: "job_3", InstanceID: "inst_9"}
	if !desktopLongJobSameOwner(job, agentruntime.Scope{InstanceID: "inst_9"}) {
		t.Fatal("the job of this instance is not its owner's")
	}
	if desktopLongJobSameOwner(job, agentruntime.Scope{InstanceID: "inst_other"}) {
		t.Fatal("a job of another instance answered for this scope")
	}
	if desktopLongJobSameOwner(job, agentruntime.Scope{}) {
		t.Fatal("an empty scope matched a job")
	}
	if !desktopLongJobSameOwner(&desktopLongJob{ID: "job_4", TenantID: "t", UserID: "u"}, agentruntime.Scope{TenantID: "t", UserID: "u"}) {
		t.Fatal("the tenant/user pair did not match")
	}
}
