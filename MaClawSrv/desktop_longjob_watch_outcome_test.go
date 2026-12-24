package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestDesktopLongJobWatchRunKeepsRunningOutcome(t *testing.T) {
	jobID := "job_watch_outcome_test"
	sourceRun := "run_watch_source_test"
	watchRun := "run_watch_check_test"

	j := &desktopLongJob{
		ID:        jobID,
		SourceRun: sourceRun,
		Command:   "python3 train_bert.py",
		Status:    "running",
		Alive:     true,
		Progress:  "后台任务仍在运行（进程存活）。",
	}
	desktopLongJobMu.Lock()
	prevLoaded := desktopLongJobLoaded
	desktopLongJobLoaded = true
	desktopLongJobMem[jobID] = j
	desktopLongJobMu.Unlock()
	desktopLongJobNoteWatchRun(watchRun, jobID)
	t.Cleanup(func() {
		desktopLongJobMu.Lock()
		delete(desktopLongJobMem, jobID)
		desktopLongJobLoaded = prevLoaded
		desktopLongJobMu.Unlock()
		desktopWatchRuns.Delete(watchRun)
	})

	md := desktopTaskOutcomeMetadata(watchRun, agentservice.Message{Content: "NO_UPDATE"})
	if got := md[agentservice.TaskOutcomeKey]; got != agentservice.TaskOutcomeRunning {
		t.Fatalf("watch run task_outcome = %q, want %q (meta=%+v)", got, agentservice.TaskOutcomeRunning, md)
	}

	// Once the watched job finishes, the watch/outcome turn is no longer forced to "running".
	desktopLongJobMu.Lock()
	j.Status = "done"
	j.Alive = false
	desktopLongJobMu.Unlock()
	if oc, _, ok := desktopLongJobOutcome(watchRun); ok {
		t.Fatalf("finished job should not force running outcome, got %q", oc)
	}
}

func TestDesktopScheduleReplyRewriteDropsSilentNOUPDATE(t *testing.T) {
	run := &agentservice.Run{
		ID:       "run_watch_noupdate",
		Metadata: map[string]string{"long_job_watch": "check", "control_input": "true"},
	}
	msg := &agentservice.Message{
		Content:  "NO_UPDATE",
		Metadata: map[string]string{"send_to_user": "NO_UPDATE"},
	}
	// Passing a non-nil stub service is not needed for the silent-token early return,
	// so verify the guard fires before any model lookup when svc is non-nil.
	var svc agentservice.Service
	desktopScheduleReplyRewrite(context.Background(), &svc, agentruntime.Scope{}, run, msg)
	if msg.Content != "" {
		t.Fatalf("expected silent NO_UPDATE content to be cleared, got %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != "" {
		t.Fatalf("expected silent NO_UPDATE send_to_user to be cleared, got %q", msg.Metadata["send_to_user"])
	}
}

func TestDesktopUserReportTextPreservesLongMarkdownReport(t *testing.T) {
	body := strings.Repeat("这是一段中文研究方案分析内容。", 400) + "\n\n**P4 集成方案**\n最终结论：继续执行。"
	got := desktopUserReportText(body)
	if got != body {
		t.Fatalf("long report was truncated: got %d runes, want %d runes (tail=%q)", len([]rune(got)), len([]rune(body)), got[max(0, len(got)-60):])
	}
}

func TestDesktopLongJobFollowSupersededChain(t *testing.T) {
	j1 := &desktopLongJob{ID: "job_sup_1", Status: "cancelled", EndReason: "superseded by job_sup_2"}
	j2 := &desktopLongJob{ID: "job_sup_2", Status: "cancelled", EndReason: "superseded by job_sup_3"}
	j3 := &desktopLongJob{ID: "job_sup_3", Status: "running", Alive: true}
	desktopLongJobMu.Lock()
	prevLoaded := desktopLongJobLoaded
	desktopLongJobLoaded = true
	desktopLongJobMem[j1.ID] = j1
	desktopLongJobMem[j2.ID] = j2
	desktopLongJobMem[j3.ID] = j3
	desktopLongJobMu.Unlock()
	t.Cleanup(func() {
		desktopLongJobMu.Lock()
		delete(desktopLongJobMem, j1.ID)
		delete(desktopLongJobMem, j2.ID)
		delete(desktopLongJobMem, j3.ID)
		desktopLongJobLoaded = prevLoaded
		desktopLongJobMu.Unlock()
	})
	got := desktopLongJobFollowSuperseded(j1)
	if got == nil || got.ID != j3.ID {
		t.Fatalf("expected replacement %s, got %+v", j3.ID, got)
	}
	// Self-loop must terminate safely.
	jLoop := &desktopLongJob{ID: "job_sup_loop", Status: "cancelled", EndReason: "superseded by job_sup_loop"}
	desktopLongJobMu.Lock()
	desktopLongJobMem[jLoop.ID] = jLoop
	desktopLongJobMu.Unlock()
	t.Cleanup(func() {
		desktopLongJobMu.Lock()
		delete(desktopLongJobMem, jLoop.ID)
		desktopLongJobMu.Unlock()
	})
	if desktopLongJobFollowSuperseded(jLoop) != nil {
		t.Fatalf("expected nil for self-referential supersede chain")
	}
}
