package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	cllm "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestInboundMCPDurableRestartDoesNotRerun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "task")
	app := &App{mcpStateDir: dir}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Status:      mcpStatusRunning,
		RequestID:   "mcp-1",
		RunID:       "run-keep",
		Provider:    "Old",
		Model:       "old-m",
		Workspace:   dir,
		Text:        "working",
	})
	app.mcpAppendLog(path, "mcp-1", mcpLogEvent{Kind: "progress", Text: "step ok"})
	app.mcpFinishRun(path, "mcp-1", mcpStatusCompleted, "done", "", false, "", nil, nil)
	req, claimed, err := app.mcpClaimRequest("req-replay", mcpRequestKindCommand, "hello", "")
	if err != nil || !claimed || req == nil {
		t.Fatalf("claim claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(req, path)
	app.mcpCompleteRequest(req, nil)

	again := &App{mcpStateDir: dir}
	view, err := again.mcpGetTask(context.Background(), path, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.RunID != "run-keep" || view.CurrentRunID != "run-keep" || view.Provider != "Old" || view.Model != "old-m" || view.Status != mcpStatusCompleted {
		t.Fatalf("reloaded %+v", view)
	}
	page, err := again.mcpReadLog(context.Background(), path, "run-keep", 0)
	if err != nil || len(page.Events) != 1 || page.Events[0].Text != "step ok" || page.RunID != "run-keep" {
		t.Fatalf("log %+v err=%v", page, err)
	}
	replay, claimed, err := again.mcpClaimRequest("req-replay", mcpRequestKindCommand, "hello", "")
	if err != nil || claimed || replay == nil {
		t.Fatalf("replay claimed=%v err=%v", claimed, err)
	}
	if _, _, err := again.mcpClaimRequest("req-replay", mcpRequestKindCommand, "other", ""); err == nil || !mcpCodeIs(err, mcpCodeRequestConflict) || !strings.Contains(err.Error(), "另一条") {
		t.Fatalf("conflict %v", err)
	}
	state, err := again.mcpGetRequest(context.Background(), "req-replay")
	if err != nil || !state.Accepted || state.State != mcpRequestStateCompleted || state.PayloadHash == "" || state.Scope == nil || state.Scope.TaskID == "" {
		t.Fatalf("request %+v err=%v", state, err)
	}
}

func TestInboundMCPConcurrentPersistKeepsLatest(t *testing.T) {
	for round := 0; round < 8; round++ {
		dir := t.TempDir()
		app := &App{mcpStateDir: dir}
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: "p", Status: mcpStatusRunning, RequestID: "req",
			RunID: "run-1", StatusVersion: 1, Text: "start",
		})
		var wg sync.WaitGroup
		const n = 24
		wg.Add(n + 1)
		for i := 0; i < n; i++ {
			go func(i int) {
				defer wg.Done()
				app.mcpAppendLog("p", "req", mcpLogEvent{Kind: "progress", Text: fmt.Sprintf("step-%d", i)})
			}(i)
		}
		go func() {
			defer wg.Done()
			app.mcpFinishRun("p", "req", mcpStatusCompleted, "done", "", false, "", nil, nil)
		}()
		wg.Wait()
		task, err := app.mcpGetTask(context.Background(), "p", "")
		if err != nil {
			t.Fatal(err)
		}
		live, err := app.mcpReadLog(context.Background(), "p", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		next := &App{mcpStateDir: dir}
		got, err := next.mcpGetTask(context.Background(), "p", "")
		if err != nil {
			t.Fatal(err)
		}
		page, err := next.mcpReadLog(context.Background(), "p", "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != task.Status || got.Text != task.Text || got.StatusVersion != task.StatusVersion || len(page.Events) != len(live.Events) {
			t.Fatalf("round %d disk status=%s text=%q ver=%d logs=%d; memory status=%s text=%q ver=%d logs=%d",
				round, got.Status, got.Text, got.StatusVersion, len(page.Events),
				task.Status, task.Text, task.StatusVersion, len(live.Events))
		}
	}
}

func TestInboundMCPProgressLogDoesNotReplaceSnapshot(t *testing.T) {
	dir := t.TempDir()
	app := &App{mcpStateDir: dir}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "req",
		RunID: "run-1", StatusVersion: 1, Text: "start",
	})
	snapshot := mcpRunFilePath(dir, "p")
	before, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	app.mcpAppendLog("p", "req", mcpLogEvent{Kind: "progress", Text: "step ok"})
	after, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("progress log rewrote the snapshot")
	}
	if _, err := os.Stat(mcpRunLogPath(dir, "p")); err != nil {
		t.Fatal(err)
	}
	again := &App{mcpStateDir: dir}
	page, err := again.mcpReadLog(context.Background(), "p", "run-1", 0)
	if err != nil || len(page.Events) != 1 || page.Events[0].Text != "step ok" {
		t.Fatalf("log %+v err=%v", page, err)
	}
	view, err := again.mcpGetTask(context.Background(), "p", "")
	if err != nil {
		t.Fatal(err)
	}
	if view.StatusVersion < 2 {
		t.Fatalf("version %d", view.StatusVersion)
	}
	app.mcpFinishRun("p", "req", mcpStatusCompleted, "done", "", false, "", nil, nil)
	if _, err := os.Stat(mcpRunLogPath(dir, "p")); !os.IsNotExist(err) {
		t.Fatalf("sidecar after finish: %v", err)
	}
}

func TestInboundMCPLogSidecarFoldsBackIntoSnapshot(t *testing.T) {
	dir := t.TempDir()
	app := &App{mcpStateDir: dir}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "req",
		RunID: "run-1", StatusVersion: 1, Text: "start",
	})
	snapshot := mcpRunFilePath(dir, "p")
	before, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	app.mcpAppendLog("p", "req", mcpLogEvent{Kind: "progress", Text: "step ok"})
	held, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, held) {
		t.Fatal("one progress line rewrote the snapshot")
	}
	side := mcpRunLogPath(dir, "p")
	info, err := os.Stat(side)
	if err != nil {
		t.Fatal(err)
	}
	app.mcpDiskMu.Lock()
	app.mcpFoldLogSidecarLocked(dir, "p", mcpLogEvent{Seq: 1}, 1, info.Size()+1)
	app.mcpDiskMu.Unlock()
	if mid, err := os.ReadFile(snapshot); err != nil || !bytes.Equal(before, mid) {
		t.Fatal("a sidecar under the bound rewrote the snapshot")
	}
	if _, err := os.Stat(side); err != nil {
		t.Fatalf("sidecar under the bound: %v", err)
	}
	app.mcpDiskMu.Lock()
	app.mcpFoldLogSidecarLocked(dir, "p", mcpLogEvent{Seq: 1}, 1, info.Size())
	app.mcpDiskMu.Unlock()
	if _, err := os.Stat(side); !os.IsNotExist(err) {
		t.Fatalf("sidecar after fold: %v", err)
	}
	folded, err := os.ReadFile(snapshot)
	if err != nil || bytes.Equal(before, folded) || !bytes.Contains(folded, []byte("step ok")) {
		t.Fatalf("snapshot did not absorb the line: %v", err)
	}
	again := &App{mcpStateDir: dir}
	page, err := again.mcpReadLog(context.Background(), "p", "run-1", 0)
	if err != nil || len(page.Events) != 1 || page.Events[0].Text != "step ok" {
		t.Fatalf("reloaded %+v err=%v", page, err)
	}
	if err := mcpAppendLogSidecar(side, mcpLogEvent{Seq: 99, Kind: "progress", Text: "later"}, 9); err != nil {
		t.Fatal(err)
	}
	app.mcpDiskMu.Lock()
	app.mcpFoldLogSidecarLocked(dir, "p", mcpLogEvent{Seq: 99}, 9, 1)
	app.mcpDiskMu.Unlock()
	if _, err := os.Stat(side); err != nil {
		t.Fatalf("unheld row deleted the sidecar: %v", err)
	}
	if kept, err := os.ReadFile(snapshot); err != nil || !bytes.Equal(kept, folded) {
		t.Fatal("unheld row rewrote the snapshot")
	}
}

func TestInboundMCPLogSidecarSkipsAPartialTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.log.jsonl")
	body := "{\"seq\":1,\"text\":\"old\"}\n{\"seq\":2,\"text\":\"kept\",\"status_version\":4,\"at\":\"2026-11-19T00:00:00Z\"}\n{\"seq\":3,\"text\":\"torn\""
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := mcpDurableBundle{Current: &mcpRunSnapshot{LogSeq: 1, StatusVersion: 1, Logs: []mcpLogEvent{{Seq: 1, Text: "base"}}}}
	mcpMergeLogSidecar(&bundle, path)
	if bundle.Current.LogSeq != 2 || bundle.Current.StatusVersion != 4 || len(bundle.Current.Logs) != 2 || bundle.Current.Logs[1].Text != "kept" {
		t.Fatalf("merged %+v", bundle.Current)
	}
	if !bundle.SavedAt.Equal(time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("saved at %s", bundle.SavedAt)
	}
}

func TestInboundMCPLogSidecarKeepsOutOfOrderRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.log.jsonl")
	body := "{\"seq\":4,\"text\":\"d\",\"status_version\":6,\"at\":\"2026-11-19T00:00:04Z\"}\n{\"seq\":2,\"text\":\"b\",\"status_version\":3,\"at\":\"2026-11-19T00:00:02Z\"}\n{\"seq\":3,\"text\":\"c\",\"status_version\":5,\"at\":\"2026-11-19T00:00:03Z\"}\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := mcpDurableBundle{Current: &mcpRunSnapshot{LogSeq: 1, StatusVersion: 1, Logs: []mcpLogEvent{{Seq: 1, Text: "a"}}}}
	mcpMergeLogSidecar(&bundle, path)
	if bundle.Current.LogSeq != 4 || bundle.Current.StatusVersion != 6 || len(bundle.Current.Logs) != 4 {
		t.Fatalf("merged %+v", bundle.Current)
	}
	got := []string{bundle.Current.Logs[1].Text, bundle.Current.Logs[2].Text, bundle.Current.Logs[3].Text}
	if strings.Join(got, "") != "bcd" {
		t.Fatalf("order %v", got)
	}
}

func TestInboundMCPLogSidecarSeparatesATornTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.log.jsonl")
	if err := os.WriteFile(path, []byte(`{"seq":1,"text":"torn"`), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := mcpLogEvent{Seq: 2, Kind: "progress", Text: "kept", At: "2026-11-19T00:00:02Z"}
	if err := mcpAppendLogSidecar(path, ev, 4); err != nil {
		t.Fatal(err)
	}
	bundle := mcpDurableBundle{Current: &mcpRunSnapshot{}}
	mcpMergeLogSidecar(&bundle, path)
	if bundle.Current.LogSeq != 2 || bundle.Current.StatusVersion != 4 || len(bundle.Current.Logs) != 1 || bundle.Current.Logs[0].Text != "kept" {
		t.Fatalf("merged %+v", bundle.Current)
	}
}

func TestInboundMCPLogGapSeesAMiddleHole(t *testing.T) {
	app := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {ProjectPath: "p", Status: mcpStatusCompleted, RunID: "run-1", logSeq: 4, logs: []mcpLogEvent{
			{Seq: 1, RunID: "run-1", Text: "a"},
			{Seq: 2, RunID: "run-1", Text: "b"},
			{Seq: 4, RunID: "run-1", Text: "d"},
		}},
	}}
	page, err := app.mcpReadLog(context.Background(), "p", "", 0)
	if err != nil || !page.Gap || len(page.Events) != 3 || page.NextCursor != 4 || page.Events[0].Seq != 1 {
		t.Fatalf("middle %+v err=%v", page, err)
	}
	// The hole is seq 3, after seq 2. A page that stops on seq 2 has not
	// reached it yet.
	if mcpLogSeqGap(app.mcpRuns["p"].logs, 0, 2) {
		t.Fatal("hole past this page")
	}
}

func TestInboundMCPScopedLogIgnoresOtherRoundSeq(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-a", RunID: "run-a"})
	app.mcpAppendLog("p", "mcp-a", mcpLogEvent{Kind: "progress", Text: "第一轮"})
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-b", RunID: "run-b"})
	app.mcpAppendLog("p", "mcp-b", mcpLogEvent{Kind: "progress", Text: "下一轮"})
	scoped, err := app.mcpReadLog(context.Background(), "p", "run-b", 0)
	if err != nil || scoped.Gap || len(scoped.Events) != 1 || scoped.Events[0].Text != "下一轮" || scoped.Events[0].Seq != 2 {
		t.Fatalf("scoped %+v err=%v", scoped, err)
	}
}

func TestInboundMCPAgedDoneRequestCanBeClaimed(t *testing.T) {
	app := &App{}
	old := time.Now().Add(-mcpStateRetention - time.Hour)
	ready := make(chan struct{})
	app.mcpReqs = map[string]*mcpClientRequest{
		"done-id": {
			Kind: mcpRequestKindCommand, Command: "old", done: true, updated: old,
			Hash: mcpRequestHash(mcpRequestKindCommand, "old", ""), State: mcpRequestStateCompleted,
		},
		"live-id": {
			Kind: mcpRequestKindCommand, Command: "stay", done: false, updated: old,
			Hash: mcpRequestHash(mcpRequestKindCommand, "stay", ""), State: mcpRequestStateRunning, ready: ready,
		},
	}
	app.mcpReqOrder = []string{"done-id", "live-id"}
	got, err := app.mcpGetRequest(context.Background(), "done-id")
	if err != nil || got.Accepted || got.State != mcpRequestStateNotFound {
		t.Fatalf("done %+v err=%v", got, err)
	}
	req, claimed, err := app.mcpClaimRequest("done-id", mcpRequestKindCommand, "new", "")
	if err != nil || !claimed || req == nil {
		t.Fatalf("reclaim claimed=%v err=%v", claimed, err)
	}
	live, claimed, err := app.mcpClaimRequest("live-id", mcpRequestKindCommand, "stay", "")
	if err != nil || claimed || live == nil || live.State != mcpRequestStateRunning {
		t.Fatalf("live claimed=%v req=%+v err=%v", claimed, live, err)
	}
}

func TestInboundMCPAgedExpiredTaskIsGone(t *testing.T) {
	app := &App{}
	app.mcpMarkTaskExpired("old-task", time.Now().Add(-mcpStateRetention-time.Hour))
	app.mcpMarkTaskExpired("fresh-task", time.Now())
	_, err := app.mcpGetTask(context.Background(), "old-task", "")
	if err == nil || !mcpCodeIs(err, mcpCodeTaskNotFound) {
		t.Fatalf("old %v", err)
	}
	_, err = app.mcpGetTask(context.Background(), "fresh-task", "")
	if err == nil || !mcpCodeIs(err, mcpCodeTaskExpired) {
		t.Fatalf("fresh %v", err)
	}
}

func TestInboundMCPAgedTombCanBeClaimed(t *testing.T) {
	app := &App{mcpReqTombs: map[string]mcpRequestTomb{
		"old-id":   {ID: "old-id", At: time.Now().Add(-mcpStateRetention - time.Hour)},
		"fresh-id": {ID: "fresh-id", At: time.Now()},
	}}
	old, err := app.mcpGetRequest(context.Background(), "old-id")
	if err != nil || old.Accepted || old.State != mcpRequestStateNotFound {
		t.Fatalf("old %+v err=%v", old, err)
	}
	fresh, err := app.mcpGetRequest(context.Background(), "fresh-id")
	if err != nil || fresh.Accepted || fresh.State != mcpRequestStateExpired {
		t.Fatalf("fresh %+v err=%v", fresh, err)
	}
	req, claimed, err := app.mcpClaimRequest("old-id", mcpRequestKindCommand, "go", "")
	if err != nil || !claimed || req == nil {
		t.Fatalf("claim claimed=%v err=%v", claimed, err)
	}
}

func TestInboundMCPArtifactCursorAcceptsBackslash(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	list := mcpWalkArtifacts(root, mcpArtifactWalk{Cursor: `sub\a.txt`, Limit: 10})
	if len(list.Files) != 1 || list.Files[0].Path != "sub/b.txt" {
		t.Fatalf("page %+v", list.Files)
	}
}

func TestInboundMCPStatusVersionDoesNotGoBackwards(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusCompleted, RequestID: "mcp-a", RunID: "run-a", StatusVersion: 7, Text: "old"})
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-b", RunID: "run-b", StatusVersion: 1})
	live, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil {
		t.Fatal(err)
	}
	old, err := app.mcpGetTask(context.Background(), "p", "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if live.RunID != "run-b" || live.StatusVersion <= old.StatusVersion || old.StatusVersion != 7 {
		t.Fatalf("live=%d old=%d run=%s", live.StatusVersion, old.StatusVersion, live.RunID)
	}
}

func TestInboundMCPLoadedRunningIsHostWait(t *testing.T) {
	dir := t.TempDir()
	app := &App{mcpStateDir: dir}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "live", Status: mcpStatusRunning, RequestID: "mcp-1", RunID: "run-live",
		StartedAt: time.Now(), progressAt: time.Now(),
	})
	again := &App{mcpStateDir: dir}
	view, err := again.mcpGetTask(context.Background(), "live", "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != mcpStatusFailed || view.EndReason != mcpStatusFailed || view.Stop == nil || view.Stop.Class != mcpStopNoProgress || view.Stop.Source != "no_progress" || view.Stop.Reason != errMCPRunStalled.Error() || view.Stop.Class == mcpStopUser || view.Stop.Class == mcpStopUnconfirmed {
		t.Fatalf("a loaded running snapshot has no model call, got %+v stop=%+v", view, view.Stop)
	}
	token, err := again.mcpAcquireTurn("live", false)
	if err != nil {
		t.Fatalf("a loaded running snapshot must not block the next command, err=%v", err)
	}
	again.mcpReleaseTurn("live", token)

	quietDir := t.TempDir()
	quiet := &App{mcpStateDir: quietDir}
	quiet.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "stale", Status: mcpStatusRunning, RequestID: "mcp-stale", RunID: "run-stale",
		StartedAt: time.Now().Add(-2 * mcpRunStallWindow), progressAt: time.Now().Add(-2 * mcpRunStallWindow),
	})
	reloaded := &App{mcpStateDir: quietDir}
	stale, err := reloaded.mcpGetTask(context.Background(), "stale", "")
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != mcpStatusFailed || stale.EndReason != mcpStatusFailed || stale.Stop == nil || stale.Stop.Class != mcpStopNoProgress || stale.Stop.Source != "no_progress" || stale.Stop.Reason != errMCPRunStalled.Error() || stale.Stop.Class == mcpStopUser || stale.Stop.Class == mcpStopUnconfirmed {
		t.Fatalf("quiet loaded stop %+v status=%s", stale.Stop, stale.Status)
	}
}

func TestInboundMCPRequestTombDiffersFromMissing(t *testing.T) {
	dir := t.TempDir()
	app := &App{mcpStateDir: dir}
	for i := 0; i <= mcpClientRequestLimit; i++ {
		id := fmt.Sprintf("e-%d", i)
		item, claimed, err := app.mcpClaimRequest(id, mcpRequestKindCreate, "", "same")
		if err != nil || !claimed {
			t.Fatalf("claim %s claimed=%v err=%v", id, claimed, err)
		}
		app.mcpSucceedRequest(item, "p")
	}
	oldest, err := app.mcpGetRequest(context.Background(), "e-0")
	if err != nil || oldest.Accepted || oldest.State != mcpRequestStateExpired {
		t.Fatalf("tomb %+v err=%v", oldest, err)
	}
	missing, err := app.mcpGetRequest(context.Background(), "never-issued")
	if err != nil || missing.Accepted || missing.State != mcpRequestStateNotFound {
		t.Fatalf("missing %+v err=%v", missing, err)
	}
	again := &App{mcpStateDir: dir}
	reloaded, err := again.mcpGetRequest(context.Background(), "e-0")
	if err != nil || reloaded.Accepted || reloaded.State != mcpRequestStateExpired {
		t.Fatalf("reloaded tomb %+v err=%v", reloaded, err)
	}
}

func TestInboundMCPRetentionDropsOldTombs(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-mcpStateRetention - time.Hour)
	requests := mcpRequestDisk{
		Requests: []mcpRequestSnapshot{{
			ID: "old-req", Kind: mcpRequestKindCommand, Command: "x",
			ProjectPath: "p", Done: true, UpdatedAt: old, State: mcpRequestStateCompleted,
		}},
		Tombs: []mcpRequestTomb{{ID: "old-id", At: old}, {ID: "kept-id", At: time.Now()}},
	}
	if err := mcpWriteJSON(filepath.Join(dir, "requests.json"), requests); err != nil {
		t.Fatal(err)
	}
	expired := mcpExpiredDisk{Tasks: []mcpRequestTomb{
		{ID: "gone", At: old},
		{ID: "fresh", At: time.Now()},
	}}
	if err := mcpWriteJSON(filepath.Join(dir, "expired.json"), expired); err != nil {
		t.Fatal(err)
	}
	app := &App{mcpStateDir: dir}
	for _, id := range []string{"old-id", "old-req"} {
		state, err := app.mcpGetRequest(context.Background(), id)
		if err != nil || state.Accepted || state.State != mcpRequestStateNotFound {
			t.Fatalf("%s %+v err=%v", id, state, err)
		}
	}
	kept, err := app.mcpGetRequest(context.Background(), "kept-id")
	if err != nil || kept.Accepted || kept.State != mcpRequestStateExpired {
		t.Fatalf("kept %+v err=%v", kept, err)
	}
	claimed, accepted, err := app.mcpClaimRequest("old-id", mcpRequestKindCommand, "go", "")
	if err != nil || !accepted || claimed == nil {
		t.Fatalf("reclaim claimed=%v err=%v", accepted, err)
	}
	_, err = app.mcpGetTask(context.Background(), "gone", "")
	if err == nil || !mcpCodeIs(err, mcpCodeTaskNotFound) || mcpCodeIs(err, mcpCodeTaskExpired) {
		t.Fatalf("aged task %v", err)
	}
	_, err = app.mcpGetTask(context.Background(), "fresh", "")
	if err == nil || !mcpCodeIs(err, mcpCodeTaskExpired) {
		t.Fatalf("fresh expired %v", err)
	}
}

func TestInboundMCPLegacyTaskKeepsNullRun(t *testing.T) {
	app := &App{mcpRuns: map[string]*mcpRunRecord{
		"legacy": {ProjectPath: "legacy", Status: mcpStatusIdle, Text: "旧记录"},
	}}
	view, err := app.mcpGetTask(context.Background(), "legacy", "")
	if err != nil {
		t.Fatal(err)
	}
	if view.RunID != "" || view.CurrentRunID != "" || view.TaskID != "legacy" {
		t.Fatalf("legacy identity %+v", view)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"run_id":null`) || !strings.Contains(string(raw), `"current_run_id":null`) {
		t.Fatalf("run ids %s", raw)
	}
	page, err := app.mcpReadLog(context.Background(), "legacy", "", 2)
	if err != nil || !page.Empty || len(page.Events) != 0 || page.NextCursor != 2 {
		t.Fatalf("empty log %+v err=%v", page, err)
	}
	_, err = app.mcpGetTask(context.Background(), "legacy", "missing-round")
	if err == nil || !mcpCodeIs(err, mcpCodeRunNotFound) || !strings.Contains(err.Error(), "没有这一轮执行") {
		t.Fatalf("unknown round %v", err)
	}
	_, err = app.mcpReadLog(context.Background(), "legacy", "missing-round", 0)
	if err == nil || !mcpCodeIs(err, mcpCodeRunNotFound) || !strings.Contains(err.Error(), "没有这一轮执行") {
		t.Fatalf("unknown log round %v", err)
	}
	_, err = app.mcpGetTask(context.Background(), "missing-task", "missing-round")
	if err == nil || !mcpCodeIs(err, mcpCodeTaskNotFound) || !strings.Contains(err.Error(), "没有找到这个任务") || strings.Contains(err.Error(), "没有这一轮执行") {
		t.Fatalf("unknown task %v", err)
	}
	app.mcpMarkTaskExpired("old-task", time.Now())
	_, err = app.mcpGetTask(context.Background(), "old-task", "")
	if err == nil || !mcpCodeIs(err, mcpCodeTaskExpired) || !strings.Contains(err.Error(), "保留期") {
		t.Fatalf("expired %v", err)
	}
}

func TestInboundMCPFreshViewJSON(t *testing.T) {
	raw, err := json.Marshal(mcpTaskView{})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"task_id", "project_path", "current_run_id", "run_id", "status_version", "status", "started_at", "finished_at", "steps", "stop"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("missing %s in %s", key, raw)
		}
	}
	if doc["task_id"] != nil || doc["current_run_id"] != nil || doc["run_id"] != nil || doc["stop"] != nil || doc["status_version"].(float64) != 0 {
		t.Fatalf("fresh %s", raw)
	}
	steps, ok := doc["steps"].([]any)
	if !ok || len(steps) != 0 {
		t.Fatalf("steps %#v", doc["steps"])
	}
}

func TestInboundMCPConfirmationPhraseIsNotCompleted(t *testing.T) {
	app := &App{}
	asked := app.mcpPublishTaskView(mcpTaskView{ProjectPath: "p", Status: mcpStatusCompleted, Text: "需要确认执行计划"})
	if asked.Status != mcpStatusNeedsConfirmation || asked.EndReason != mcpStatusNeedsConfirmation {
		t.Fatalf("confirmation %+v", asked)
	}
	plain := app.mcpPublishTaskView(mcpTaskView{ProjectPath: "p", Status: mcpStatusCompleted, Text: "最后的回答"})
	if plain.Status != mcpStatusCompleted {
		t.Fatalf("plain answer %+v", plain)
	}
	blocked := app.mcpPublishTaskView(mcpTaskView{ProjectPath: "p", Status: "mystery"})
	if blocked.Status != mcpStatusBlockedUnknown || blocked.StatusRaw != "mystery" {
		t.Fatalf("unknown %+v", blocked)
	}
	if mcpDisplayStatus("", "", "最后的回答") != mcpStatusCompleted {
		t.Fatal("empty workflow still completes an ordinary answer")
	}
	if mcpDisplayStatus("", "completed", "需要确认执行计划") != mcpStatusNeedsConfirmation {
		t.Fatal("workflow completion lost the confirmation")
	}
}

func TestInboundMCPStatusVersionConflictDoesNotStart(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusCompleted, RequestID: "mcp-1", RunID: "run-1", StatusVersion: 4, Text: "done"})
	ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpected: true, ExpectedVersion: 3})
	if _, err := app.mcpSendCommand(ctx, "p", "继续", "", "req-cas", false); err == nil || !mcpCodeIs(err, mcpCodeStatusConflict) || !strings.Contains(err.Error(), "状态版本已经变化") {
		t.Fatalf("send %v", err)
	}
	state, err := app.mcpGetRequest(context.Background(), "req-cas")
	if err != nil || state.Accepted || state.State != mcpRequestStateNotFound {
		t.Fatalf("request consumed %+v err=%v", state, err)
	}
	view, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || view.Status != mcpStatusCompleted || view.StatusVersion != 4 || view.RunID != "run-1" {
		t.Fatalf("mutated %+v err=%v", view, err)
	}
	if _, err := app.mcpRetrySteps(ctx, "p", []string{"T1"}, "", "req-retry", false); err == nil || !mcpCodeIs(err, mcpCodeStatusConflict) {
		t.Fatalf("retry %v", err)
	}
	retryState, err := app.mcpGetRequest(context.Background(), "req-retry")
	if err != nil || retryState.Accepted {
		t.Fatalf("retry consumed %+v err=%v", retryState, err)
	}
	absent := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpected: true, ExpectedVersion: 0})
	if _, err := app.mcpSendCommand(absent, "nobody", "继续", "", "req-zero", false); err == nil || !mcpCodeIs(err, mcpCodeStatusConflict) {
		t.Fatalf("version 0 %v", err)
	}
}

func TestInboundMCPCommitRechecksStatusVersion(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "old",
		RunID: "run-1", StatusVersion: 5, Text: "need",
	})
	_, _, err := app.mcpCommitRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "new",
	}, 0, true, mcpCallOpts{HasExpected: true, ExpectedVersion: 4})
	if !mcpCodeIs(err, mcpCodeStatusConflict) {
		t.Fatalf("stale commit %v", err)
	}
	view, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || view.Status != mcpStatusNeedsConfirmation || view.StatusVersion != 5 || view.RunID != "run-1" || view.RequestID != "old" {
		t.Fatalf("stale commit changed the run %+v err=%v", view, err)
	}
	_, _, err = app.mcpCommitRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "new",
	}, 0, true, mcpCallOpts{HasExpected: true, ExpectedVersion: 5})
	if err != nil {
		t.Fatal(err)
	}
	view, err = app.mcpGetTask(context.Background(), "p", "")
	if err != nil || view.Status != mcpStatusRunning || view.StatusVersion <= 5 || view.RequestID != "new" {
		t.Fatalf("matching version did not install %+v err=%v", view, err)
	}
}

func TestInboundMCPDryRunDoesNotStart(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusCompleted, RequestID: "mcp-1", RunID: "run-1", StatusVersion: 2, Workspace: t.TempDir()})
	ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true, HasExpected: true, ExpectedVersion: 2})
	view, err := app.mcpSendCommand(ctx, "p", "继续", "", "req-dry", false)
	if err != nil || !view.DryRun || view.Status == mcpStatusRunning || !view.ResumeOK {
		t.Fatalf("dry %+v err=%v", view, err)
	}
	state, err := app.mcpGetRequest(context.Background(), "req-dry")
	if err != nil || state.Accepted {
		t.Fatalf("dry consumed %+v err=%v", state, err)
	}
	stored, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || stored.Status != mcpStatusCompleted || stored.RunID != "run-1" {
		t.Fatalf("stored %+v err=%v", stored, err)
	}
	if _, err := app.mcpRetrySteps(ctx, "p", []string{"T1"}, "", "req-retry-dry", false); err == nil || !mcpCodeIs(err, mcpCodeStepNotFound) {
		t.Fatalf("retry dry without steps %v", err)
	}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "steps", Status: mcpStatusFailed, RequestID: "mcp-steps", RunID: "run-steps", StatusVersion: 2,
		Steps: []mcpStepView{{ID: "T1", Status: mcpStepFailed, Error: "boom", Retryable: true}},
	})
	preview, err := app.mcpRetrySteps(ctx, "steps", []string{"T1"}, "", "req-retry-dry", false)
	if err != nil || !preview.DryRun {
		t.Fatalf("retry dry %+v err=%v", preview, err)
	}
	if _, err := app.mcpRetrySteps(ctx, "steps", []string{"T9"}, "", "req-retry-missing", false); err == nil || !mcpCodeIs(err, mcpCodeStepNotFound) {
		t.Fatalf("missing step %v", err)
	}
}

func TestMCPCodingDevRequiresWorkingDir(t *testing.T) {
	for _, mode := range []string{"coding_dev", "coding", "code", "programming", "Coding_Dev"} {
		_, err := (&App{}).mcpCreateTask(context.Background(), mcpCreateArgs{Name: "探针", Prompt: "hi", Mode: mode})
		if err == nil || !mcpCodeIs(err, mcpCodeWorkingDirRequired) || !strings.Contains(err.Error(), "working_dir") {
			t.Fatalf("mode %s missing dir %v", mode, err)
		}
	}
}

func TestMCPRetryMissingTaskKeepsThePath(t *testing.T) {
	// An empty store answers "not found" without opening the desktop's real
	// memory files. ensureMemoryStore returns as soon as memoryStore is set.
	app := &App{memoryStore: &memory.Store{}}
	want := normalizeProjectSessionPath(`D:\no\such`)
	if want == "" {
		t.Fatal("path collapsed")
	}
	_, err := app.mcpRetrySteps(context.Background(), `D:\no\such`, []string{"T1"}, "", "", false)
	if !mcpCodeIs(err, mcpCodeTaskNotFound) {
		t.Fatalf("code %v", err)
	}
	var coded *mcpCallError
	if !errors.As(err, &coded) || coded == nil || coded.TaskID != want {
		t.Fatalf("task id %#v want %s", coded, want)
	}
	text := mcpToolResultText(mcpToolFail(err))
	var doc map[string]any
	if json.Unmarshal([]byte(text), &doc) != nil {
		t.Fatalf("wire %s", text)
	}
	errObj, _ := doc["error"].(map[string]any)
	if doc["ok"] != false || errObj["code"] != mcpCodeTaskNotFound || errObj["task_id"] != want {
		t.Fatalf("wire %#v", doc)
	}
}

func TestMCPRetryMissingCheckpointStepKeepsThePath(t *testing.T) {
	// Empty registry steps defer to the checkpoint. The checkpoint is stored
	// in memory, so the test never writes the desktop's checkpoint files.
	path := normalizeProjectSessionPath(t.TempDir())
	if path == "" {
		t.Fatal("path collapsed")
	}
	userID := projectSessionOwnerID(path)
	checkpoint := &IMMessageHandler{}
	checkpoint.codingExecCheckpoint.Store(userID, codingExecCheckpoint{
		Tasks:   []*v2.TaskItem{{Index: 1, Title: "one"}},
		Results: []v2.TaskRunResult{{TaskIndex: 1, Status: v2.TaskPassed}},
	})
	app := &App{imHandler: checkpoint}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: path, Status: mcpStatusFailed, Mode: taskCodingDevTag})
	_, err := app.mcpRetrySteps(context.Background(), path, []string{"T9"}, "", "", false)
	if !mcpCodeIs(err, mcpCodeStepNotFound) {
		t.Fatalf("checkpoint code %v", err)
	}
	var coded *mcpCallError
	if !errors.As(err, &coded) || coded == nil || coded.TaskID != path {
		t.Fatalf("checkpoint task id %#v want %s", coded, path)
	}
	text := mcpToolResultText(mcpToolFail(err))
	var doc map[string]any
	if json.Unmarshal([]byte(text), &doc) != nil {
		t.Fatalf("checkpoint wire %s", text)
	}
	errObj, _ := doc["error"].(map[string]any)
	if doc["ok"] != false || errObj["code"] != mcpCodeStepNotFound || errObj["task_id"] != path {
		t.Fatalf("checkpoint wire %#v", doc)
	}
	_, err = app.mcpRetrySteps(context.Background(), path, []string{"T1"}, "", "", false)
	if err == nil || mcpCodeIs(err, mcpCodeStepNotFound) || !strings.Contains(err.Error(), "已经通过") {
		t.Fatalf("passed step %v", err)
	}

	plan := &IMMessageHandler{}
	plan.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(userID), stickyCodingWorkbenchMemory{
		StepStatuses: []codingWorkbenchStepStatus{{Index: 1, Title: "one", Status: codingStepFailed, Summary: "boom"}},
	})
	planApp := &App{imHandler: plan}
	planApp.mcpStoreRun(&mcpRunRecord{ProjectPath: path, Status: mcpStatusFailed, Mode: taskCodingDevTag})
	_, err = planApp.mcpRetrySteps(context.Background(), path, []string{"T9"}, "", "", false)
	if !mcpCodeIs(err, mcpCodeStepNotFound) {
		t.Fatalf("plan code %v", err)
	}
	coded = nil
	if !errors.As(err, &coded) || coded == nil || coded.TaskID != path {
		t.Fatalf("plan task id %#v want %s", coded, path)
	}
}

func TestMCPBrowserMissingStepKeepsThePath(t *testing.T) {
	path := normalizeProjectSessionPath(t.TempDir())
	if path == "" {
		t.Fatal("path collapsed")
	}
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Status:      mcpStatusFailed,
		Workspace:   path,
		Mode:        taskCodingDevTag,
		Steps:       []mcpStepView{{ID: "T1", Status: mcpStepFailed, Retryable: true}},
	})
	prev := mcpBrowserDriveFunc
	t.Cleanup(func() { mcpBrowserDriveFunc = prev })
	mcpBrowserDriveFunc = func(mcpBrowserDriveRequest) (mcpBrowserDriveResult, error) {
		t.Fatal("missing step drove the browser")
		return mcpBrowserDriveResult{}, nil
	}
	_, err := app.mcpBrowserTest(context.Background(), path, "screenshot", "", "", "", "", "", "T9", nil)
	if !mcpCodeIs(err, mcpCodeStepNotFound) {
		t.Fatalf("step code %v", err)
	}
	var coded *mcpCallError
	if !errors.As(err, &coded) || coded == nil || coded.TaskID != path {
		t.Fatalf("step task id %#v want %s", coded, path)
	}

	// An empty store answers "not found" without opening the desktop's files.
	missing := &App{memoryStore: &memory.Store{}}
	want := normalizeProjectSessionPath(`D:\no\such`)
	_, err = missing.mcpBrowserTest(context.Background(), `D:\no\such`, "observe", "", "", "", "", "", "", nil)
	if !mcpCodeIs(err, mcpCodeTaskNotFound) {
		t.Fatalf("task code %v", err)
	}
	coded = nil
	if !errors.As(err, &coded) || coded == nil || coded.TaskID != want {
		t.Fatalf("task id %#v want %s", coded, want)
	}
}

func TestMCPPlainNotFoundKeepsTheCode(t *testing.T) {
	missing := mcpToolResultText(mcpToolFail(errors.New("没有找到这个任务")))
	if !strings.Contains(missing, `"ok":false`) || !strings.Contains(missing, `"code":"task_not_found"`) {
		t.Fatalf("missing %s", missing)
	}
	step := mcpToolResultText(mcpToolFail(fmt.Errorf("没有步骤 T9")))
	if !strings.Contains(step, `"code":"step_not_found"`) || strings.Contains(step, `"code":"request_failed"`) {
		t.Fatalf("step %s", step)
	}
	other := mcpToolResultText(mcpToolFail(errors.New("命令不能为空")))
	if !strings.Contains(other, `"code":"request_failed"`) {
		t.Fatalf("other %s", other)
	}
}

func TestMCPDryRunRejectsAMissingTaskAndStep(t *testing.T) {
	app := &App{}
	ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true})
	if _, err := app.mcpSendCommand(ctx, `D:\no\such`, "继续", "", "", false); err == nil || !mcpCodeIs(err, mcpCodeTaskNotFound) {
		t.Fatalf("send %v", err)
	}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusFailed, RunID: "run-1", StatusVersion: 2,
		Steps: []mcpStepView{{ID: "T1", Status: mcpStepFailed, Error: "boom", Retryable: true}},
	})
	if _, err := app.mcpRetrySteps(ctx, "p", []string{"T9"}, "", "", false); err == nil || !mcpCodeIs(err, mcpCodeStepNotFound) {
		t.Fatalf("step %v", err)
	}
	preview, err := app.mcpRetrySteps(ctx, "p", []string{"T1"}, "", "", false)
	if err != nil || !preview.DryRun {
		t.Fatalf("known step %+v %v", preview, err)
	}
}

func TestInboundMCPUserStopBlocksAutoResume(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath:   "p",
		Status:        mcpStatusCancelled,
		RequestID:     "mcp-1",
		RunID:         "run-stop",
		StatusVersion: 2,
		Stop:          &mcpStopView{Class: mcpStopUser, Source: "user", Reason: "用户停止"},
	})
	view, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil {
		t.Fatal(err)
	}
	if mcpAutoResumeAllowed(view) {
		t.Fatal("user stop must not auto resume")
	}
	ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true})
	dry, err := app.mcpSendCommand(ctx, "p", "继续", "", "req-stop-dry", false)
	if err != nil || dry.ResumeOK || dry.Status != mcpStatusCancelled || dry.RunID != "run-stop" {
		t.Fatalf("dry %+v err=%v", dry, err)
	}
	_, err = app.mcpSendCommand(context.Background(), "p", "__scope_approval__ mcp-contract-no-such allow_dir", "", "", false)
	if err == nil || strings.Contains(err.Error(), "状态版本已经变化") {
		t.Fatalf("explicit send %v", err)
	}
	after, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || after.Status != mcpStatusCancelled || after.RunID != "run-stop" {
		t.Fatalf("explicit send changed the run %+v err=%v", after, err)
	}
}

func TestInboundMCPArtifactPageAndExpectedSHA(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".keep", "note.txt"), []byte("dot"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "report.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: root, Status: mcpStatusCompleted, RequestID: "mcp-1", RunID: "run-a", Workspace: root})
	visible, err := app.mcpListArtifacts(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !mcpArtifactNames(visible, "report.txt") || mcpArtifactNames(visible, ".keep/note.txt") {
		t.Fatalf("default list %+v", visible.Files)
	}
	ctx := mcpContextWithOpts(context.Background(), mcpCallOpts{IncludeHidden: true, HasLimit: true, Limit: 1})
	first, err := app.mcpListArtifacts(ctx, root)
	if err != nil || len(first.Files) != 1 || first.Files[0].Path != ".keep/note.txt" || first.NextCursor != ".keep/note.txt" || first.TruncatedReason != "page_limit" {
		t.Fatalf("first page %+v err=%v", first, err)
	}
	nextCtx := mcpContextWithOpts(context.Background(), mcpCallOpts{IncludeHidden: true, HasLimit: true, Limit: 1, ArtifactCursor: first.NextCursor})
	second, err := app.mcpListArtifacts(nextCtx, root)
	if err != nil || len(second.Files) != 1 || second.Files[0].Path != "report.txt" {
		t.Fatalf("second page %+v err=%v", second, err)
	}
	body, err := app.mcpReadArtifact(context.Background(), root, "report.txt", false)
	if err != nil || !body.Snapshot || body.Text != "hello" || body.SHA256 == "" {
		t.Fatalf("read %+v err=%v", body, err)
	}
	bad := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpectedSHA: true, ExpectedSHA: "sha256:deadbeef"})
	if _, err := app.mcpReadArtifact(bad, root, "report.txt", false); err == nil || !mcpCodeIs(err, mcpCodeArtifactStale) || !strings.Contains(err.Error(), "哈希不一致") {
		t.Fatalf("stale read %v", err)
	}
	good := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpectedSHA: true, ExpectedSHA: "SHA256:" + body.SHA256})
	again, err := app.mcpReadArtifact(good, root, "report.txt", false)
	if err != nil || again.Text != "hello" || !again.Snapshot {
		t.Fatalf("matching read %+v err=%v", again, err)
	}
	packed, err := app.mcpPackArtifacts(context.Background(), root, []string{"report.txt"})
	if err != nil || !packed.Snapshot || packed.ArchiveSHA256 == "" || packed.Content == "" {
		t.Fatalf("pack %+v err=%v", packed, err)
	}
	wrong := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpectedSHA: true, ExpectedSHA: "0000"})
	if _, err := app.mcpPackArtifacts(wrong, root, []string{"report.txt"}); err == nil || !mcpCodeIs(err, mcpCodeArtifactStale) {
		t.Fatalf("stale pack %v", err)
	}
}

func TestInboundMCPCapabilitiesLeaveProbeNull(t *testing.T) {
	info, err := (&App{}).mcpCapabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.SchemaVersion != "mcp-task-v2" || info.Commit != "" || info.ServerBuild == "" {
		t.Fatalf("identity %+v", info)
	}
	if info.CurrentModel == nil || info.CurrentModel.ProbeOK != nil || info.CurrentModel.Configured {
		t.Fatalf("probe %+v", info.CurrentModel)
	}
	if info.Persistence == nil || !info.Persistence.Durable || info.Persistence.Retention != "7d" {
		t.Fatalf("persistence %+v", info.Persistence)
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"probe_ok":null`) || !strings.Contains(string(raw), `"commit":""`) {
		t.Fatalf("wire %s", raw)
	}
}

func TestInboundMCPProtocolOptionalArgs(t *testing.T) {
	capture := &mcpOptCapture{}
	handler := &mcpHTTP{api: capture, tokens: func() []string { return []string{"t"} }}
	_, rpcErr := handler.callTool(context.Background(), json.RawMessage(`{"name":"send_command","arguments":{"project_path":"p","command":"继续","expected_status_version":0,"dry_run":true}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	capture.mu.Lock()
	opts := capture.opts
	capture.mu.Unlock()
	if !opts.HasExpected || opts.ExpectedVersion != 0 || !opts.DryRun {
		t.Fatalf("send opts %+v", opts)
	}
	_, rpcErr = handler.callTool(context.Background(), json.RawMessage(`{"name":"list_artifacts","arguments":{"project_path":"p","cursor":12,"limit":2,"include_hidden":true,"exclude_dirs":["tmp"]}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	capture.mu.Lock()
	opts = capture.opts
	capture.mu.Unlock()
	if opts.ArtifactCursor != "12" || !opts.HasLimit || opts.Limit != 2 || !opts.IncludeHidden || len(opts.ExcludeDirs) != 1 || opts.ExcludeDirs[0] != "tmp" {
		t.Fatalf("list opts %+v", opts)
	}
	_, rpcErr = handler.callTool(context.Background(), json.RawMessage(`{"name":"read_artifact","arguments":{"project_path":"p","path":"report.txt","expected_sha256":"abc"}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	capture.mu.Lock()
	opts = capture.opts
	capture.mu.Unlock()
	if !opts.HasExpectedSHA || opts.ExpectedSHA != "abc" {
		t.Fatalf("read opts %+v", opts)
	}
	errAPI := &mcpHTTP{api: &mcpErrAPI{fakeMCPTasks: &fakeMCPTasks{}}, tokens: func() []string { return []string{"t"} }}
	result, rpcErr := errAPI.callTool(context.Background(), json.RawMessage(`{"name":"get_task","arguments":{"project_path":"p","run_id":"run-x"}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	text, isError := mcpResultText(t, result)
	if !isError || !strings.Contains(text, `"ok":false`) || !strings.Contains(text, `"error":{"code":"run_not_found"`) || !strings.Contains(text, `"code":"run_not_found"`) || !strings.Contains(text, "没有这一轮执行") || !strings.Contains(text, `"task_id":"p"`) || !strings.Contains(text, `"run_id":"run-x"`) {
		t.Fatalf("coded tool error %s", text)
	}
	for _, def := range mcpToolDefinitions() {
		if def["name"] != "send_command" {
			continue
		}
		schema := def["inputSchema"].(map[string]any)
		props := schema["properties"].(map[string]any)
		if _, ok := props["project_path"]; !ok {
			t.Fatal("dropped project_path")
		}
		if _, ok := props["command"]; !ok {
			t.Fatal("dropped command")
		}
		if _, ok := props["expected_status_version"]; !ok {
			t.Fatal("missing expected_status_version")
		}
		required := schema["required"].([]string)
		if len(required) != 2 || required[0] != "project_path" || required[1] != "command" {
			t.Fatalf("required %#v", required)
		}
	}
}

func TestInboundMCPSessionPathDoesNotDoubleBump(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-1", Workspace: `D:\repo`, RunID: "run-1"})
	before, ok := app.mcpViewFromRegistry("p")
	if !ok {
		t.Fatal("missing run")
	}
	app.mcpSetRunSessionPath("p", "mcp-1", `D:\repo`)
	same, _ := app.mcpViewFromRegistry("p")
	if same.StatusVersion != before.StatusVersion || same.SessionPath != "" {
		t.Fatalf("same directory bumped %d -> %+v", before.StatusVersion, same)
	}
	app.mcpSetRunSessionPath("p", "mcp-1", `D:\session`)
	moved, _ := app.mcpViewFromRegistry("p")
	if moved.SessionPath == "" || moved.StatusVersion != before.StatusVersion+1 {
		t.Fatalf("session %+v", moved)
	}
}

func TestInboundMCPCommandSessionStaysQueryable(t *testing.T) {
	app := &App{}
	missing := "计划引用的输入文件不存在，无法开始实施；当前计划已恢复为待确认状态：\n\n• users.noreply.github.com\n\n请补齐文件或修正计划后重试。\n\n## 计划正文\n\n" + mcpPlanConfirmHint
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-a",
		RunID: "run-a", StatusVersion: 3, Text: missing,
		Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
		ConfirmationKind: mcpConfirmKindPlan,
	})
	req, claimed, err := app.mcpClaimRequest("cmd-1", mcpRequestKindCommand, "approve", "")
	if err != nil || !claimed || req == nil {
		t.Fatalf("claim claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(req, "p")
	app.mcpNoteRequestRun("p", "run-a")
	app.mcpCompleteRequest(req, nil)

	view, err := app.mcpGetTask(context.Background(), "p", "run-a")
	if err != nil || view.Status != mcpStatusNeedsConfirmation || view.RunID != "run-a" {
		t.Fatalf("session %+v err=%v", view, err)
	}
	if !strings.Contains(view.Outcome, "users.noreply.github.com") || strings.Contains(view.Outcome, "## 计划正文") || !strings.Contains(view.Outcome, "commands") {
		t.Fatalf("outcome %q", view.Outcome)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-b",
		RunID: "run-b", Text: "should not leak", ConfirmationID: "mcf_live",
	})
	next, claimed, err := app.mcpClaimRequest("cmd-2", mcpRequestKindCommand, "skip", "")
	if err != nil || !claimed || next == nil {
		t.Fatalf("next claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(next, "p")
	app.mcpNoteRequestRun("p", "run-b")

	state, err := app.mcpGetRequest(context.Background(), "cmd-1")
	if err != nil || state.RunID != "run-a" || state.Task == nil || state.Task.RunID != "run-a" {
		t.Fatalf("request %+v err=%v", state, err)
	}
	if !strings.Contains(state.Task.Outcome, "users.noreply.github.com") || strings.Contains(state.Task.Outcome, "should not leak") {
		t.Fatalf("later round hid this session: %q", state.Task.Outcome)
	}
	live, ok := app.mcpViewFromRegistry("p")
	if !ok || live.RunID != "run-b" || live.ConfirmationID != "mcf_live" {
		t.Fatalf("old session rewrote the live round %+v", live)
	}
	replay, err := app.mcpReplayRequest(context.Background(), req)
	if err != nil || replay.RunID != "run-a" || !strings.Contains(replay.Outcome, "users.noreply.github.com") {
		t.Fatalf("replay %+v err=%v", replay, err)
	}
	receipt := app.mcpPublishTaskView(mcpTaskView{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-b", CurrentRunID: "run-b", Text: "上一轮回答",
	})
	if !strings.Contains(receipt.Outcome, "run-b") || !strings.Contains(receipt.Outcome, "还没结束") || strings.Contains(receipt.Outcome, "上一轮回答") {
		t.Fatalf("receipt %q", receipt.Outcome)
	}
	defs, err := json.Marshal(mcpToolDefinitions())
	if err != nil || !strings.Contains(string(defs), "会话标识") {
		t.Fatalf("schema %v", err)
	}
}

func TestInboundMCPGoneCommandSessionIsNotStillRunning(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-old",
		RunID: "run-old", Text: "计划引用的输入文件不存在",
	})
	req, claimed, err := app.mcpClaimRequest("cmd-old", mcpRequestKindCommand, "approve", "")
	if err != nil || !claimed || req == nil {
		t.Fatalf("claim claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(req, "p")
	app.mcpNoteRequestRun("p", "run-old")
	app.mcpCompleteRequest(req, nil)

	failedReq, claimed, err := app.mcpClaimRequest("cmd-fail", mcpRequestKindCommand, "fail", "")
	if err != nil || !claimed || failedReq == nil {
		t.Fatalf("fail claim claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(failedReq, "p")
	app.mcpNoteRequestRun("p", "run-old")
	app.mcpCompleteRequest(failedReq, errors.New("这一轮启动失败"))

	for i := 0; i <= mcpRunArchiveLimit; i++ {
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: "p", Status: mcpStatusCompleted, RequestID: fmt.Sprintf("mcp-%d", i),
			RunID: fmt.Sprintf("run-%d", i),
		})
	}
	if _, ok := app.mcpViewForRun("p", "run-old"); ok {
		t.Fatal("evicted session still present")
	}
	state, err := app.mcpGetRequest(context.Background(), "cmd-old")
	if err == nil || !mcpCodeIs(err, mcpCodeRunNotFound) || !strings.Contains(err.Error(), "没有这一轮执行") {
		t.Fatalf("gone session %+v err=%v", state, err)
	}
	failedState, err := app.mcpGetRequest(context.Background(), "cmd-fail")
	if err != nil || failedState.State != mcpRequestStateFailed || !strings.Contains(failedState.Error, "这一轮启动失败") {
		t.Fatalf("failed request %+v err=%v", failedState, err)
	}

	bare, claimed, err := app.mcpClaimRequest("cmd-bare", mcpRequestKindCommand, "bare", "")
	if err != nil || !claimed || bare == nil {
		t.Fatalf("bare claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(bare, "p")
	app.mcpCompleteRequest(bare, nil)
	live, err := app.mcpGetRequest(context.Background(), "cmd-bare")
	if err != nil || live.Task == nil || live.Task.RunID == "" || live.Task.RunID == "run-old" {
		t.Fatalf("unbound request %+v err=%v", live, err)
	}

	orphan, claimed, err := app.mcpClaimRequest("cmd-orphan", mcpRequestKindCommand, "orphan", "")
	if err != nil || !claimed || orphan == nil {
		t.Fatalf("orphan claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(orphan, "no-such")
	app.mcpCompleteRequest(orphan, nil)
	waiting, err := app.mcpGetRequest(context.Background(), "cmd-orphan")
	if err != nil || waiting.State != mcpRequestStateRunning || waiting.Task != nil || waiting.RunID != "" {
		t.Fatalf("unpublished request %+v err=%v", waiting, err)
	}
	for _, def := range mcpToolDefinitions() {
		if def["name"] != "get_request" {
			continue
		}
		desc, _ := def["description"].(string)
		if !strings.Contains(desc, "run_not_found") || !strings.Contains(desc, "没有这一轮执行") || strings.Contains(desc, "task 为空") {
			t.Fatalf("schema %s", desc)
		}
	}
}

func TestInboundMCPOlderSessionKeepsItsOwnResult(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusWaitingReview, RequestID: "mcp-old",
		RunID: "run-old", Text: "子任务结果待审阅",
	})
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusCompleted, RequestID: "mcp-new",
		RunID: "run-new", Text: "这一轮写好了",
	})
	owner := projectSessionOwnerID("p")
	app.imHandler = &IMMessageHandler{}
	app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":1}]}`,
		PendingPlanMarkdown: "## 改登录",
	})
	req, claimed, err := app.mcpClaimRequest("cmd-old", mcpRequestKindCommand, "review", "")
	if err != nil || !claimed || req == nil {
		t.Fatalf("claim claimed=%v err=%v", claimed, err)
	}
	app.mcpBindRequest(req, "p")
	app.mcpNoteRequestRun("p", "run-old")
	app.mcpCompleteRequest(req, nil)

	live, err := app.mcpGetTask(context.Background(), "p", "run-new")
	if err != nil || live.Status != mcpStatusNeedsConfirmation || live.RunID != "run-new" || live.CurrentRunID != "run-new" {
		t.Fatalf("live %+v err=%v", live, err)
	}
	if !strings.Contains(live.Text, "## 改登录") || !strings.Contains(live.Text, "这一轮写好了") || !containsAll(live.Commands, "/plan approve", "/plan skip", "/plan reject") {
		t.Fatalf("live plan %+v", live)
	}
	liveID := live.ConfirmationID
	if !strings.HasPrefix(liveID, mcpConfirmIDPrefix) {
		t.Fatalf("live confirmation %q", liveID)
	}

	old, err := app.mcpGetTask(context.Background(), "p", "run-old")
	if err != nil || old.Status != mcpStatusWaitingReview || old.RunID != "run-old" || old.CurrentRunID != "run-new" {
		t.Fatalf("old session %+v err=%v", old, err)
	}
	if strings.Contains(old.Text, "## 改登录") || strings.Contains(old.Outcome, "## 改登录") || len(old.Commands) != 0 || old.ConfirmationID != "" {
		t.Fatalf("old session took the live plan %+v", old)
	}
	if !strings.Contains(old.Text, "子任务结果待审阅") || !strings.Contains(old.Outcome, "子任务结果待审阅") {
		t.Fatalf("old result %+v", old)
	}
	state, err := app.mcpGetRequest(context.Background(), "cmd-old")
	if err != nil || state.Task == nil || state.Task.Status != mcpStatusWaitingReview || state.Task.RunID != "run-old" || state.Task.CurrentRunID != "run-new" {
		t.Fatalf("request %+v err=%v", state, err)
	}
	if strings.Contains(state.Task.Outcome, "## 改登录") {
		t.Fatalf("request took the live plan %q", state.Task.Outcome)
	}
	again, err := app.mcpGetTask(context.Background(), "p", "run-new")
	if err != nil || again.ConfirmationID != liveID || again.Status != mcpStatusNeedsConfirmation {
		t.Fatalf("reading the old session rewrote the live card %+v err=%v", again, err)
	}
}

func TestInboundMCPOlderSessionKeepsItsConfirmationID(t *testing.T) {
	app := &App{}
	commands := mcpPlanDecisionCommands()
	fp := mcpConfirmationFingerprint(mcpConfirmKindPlan, commands)
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-old",
		RunID: "run-old", Text: "计划引用的输入文件不存在",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
		ConfirmationID: "mcf_hist", confirmFingerprint: fp,
	})
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-new",
		RunID: "run-new", Text: "当前这一轮",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
		ConfirmationID: "mcf_live", confirmFingerprint: fp,
	})
	old, err := app.mcpGetTask(context.Background(), "p", "run-old")
	if err != nil || old.Status != mcpStatusCancelled || old.ConfirmationID != "mcf_hist" || old.RunID != "run-old" || old.CurrentRunID != "run-new" {
		t.Fatalf("stored id %+v err=%v", old, err)
	}
	if !containsAll(old.Commands, "/plan approve", "/plan skip", "/plan reject") || strings.Contains(old.Text, "当前这一轮") {
		t.Fatalf("old commands %+v", old)
	}
	live, err := app.mcpGetTask(context.Background(), "p", "run-new")
	if err != nil || live.ConfirmationID != "mcf_live" || live.RunID != "run-new" {
		t.Fatalf("live id %+v err=%v", live, err)
	}
	oldAgain, err := app.mcpGetTask(context.Background(), "p", "run-old")
	if err != nil || oldAgain.ConfirmationID != "mcf_hist" {
		t.Fatalf("stored id changed %+v err=%v", oldAgain, err)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "q", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-q-old",
		RunID: "run-q-old", Text: "还没有编号",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "q", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-q-new",
		RunID: "run-q-new", Text: "q 的当前轮",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
		ConfirmationID: "mcf_qlive", confirmFingerprint: fp,
	})
	minted, err := app.mcpGetTask(context.Background(), "q", "run-q-old")
	if err != nil || !strings.HasPrefix(minted.ConfirmationID, mcpConfirmIDPrefix) || minted.ConfirmationID == "mcf_qlive" {
		t.Fatalf("mint %+v err=%v", minted, err)
	}
	if _, err := app.mcpGetTask(context.Background(), "q", "run-q-new"); err != nil {
		t.Fatal(err)
	}
	mintedAgain, err := app.mcpGetTask(context.Background(), "q", "run-q-old")
	if err != nil || mintedAgain.ConfirmationID != minted.ConfirmationID {
		t.Fatalf("minted id changed %q -> %+v err=%v", minted.ConfirmationID, mintedAgain, err)
	}
	qLive, err := app.mcpGetTask(context.Background(), "q", "run-q-new")
	if err != nil || qLive.ConfirmationID != "mcf_qlive" {
		t.Fatalf("q live %+v err=%v", qLive, err)
	}
}

func TestInboundMCPConfirmationIDSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "task")
	app := &App{mcpStateDir: dir}
	commands := mcpPlanDecisionCommands()
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path, Status: mcpStatusNeedsConfirmation, RequestID: "mcp-old",
		RunID: "run-old", Text: "计划引用的输入文件不存在",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path, Status: mcpStatusNeedsConfirmation, RequestID: "mcp-new",
		RunID: "run-new", Text: "下一轮",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	old, err := app.mcpGetTask(context.Background(), path, "run-old")
	if err != nil || old.Status != mcpStatusCancelled || old.RunID != "run-old" || old.CurrentRunID != "run-new" {
		t.Fatalf("old %+v err=%v", old, err)
	}
	live, err := app.mcpGetTask(context.Background(), path, "run-new")
	if err != nil || live.Status != mcpStatusNeedsConfirmation || live.RunID != "run-new" {
		t.Fatalf("live %+v err=%v", live, err)
	}
	if !strings.HasPrefix(old.ConfirmationID, mcpConfirmIDPrefix) || !strings.HasPrefix(live.ConfirmationID, mcpConfirmIDPrefix) || old.ConfirmationID == live.ConfirmationID {
		t.Fatalf("minted old=%q live=%q", old.ConfirmationID, live.ConfirmationID)
	}
	if !strings.Contains(old.Text, "计划引用的输入文件不存在") || strings.Contains(old.Text, "下一轮") {
		t.Fatalf("old text %q", old.Text)
	}

	again := &App{mcpStateDir: dir}
	oldAgain, err := again.mcpGetTask(context.Background(), path, "run-old")
	if err != nil || oldAgain.ConfirmationID != old.ConfirmationID || oldAgain.StatusVersion != old.StatusVersion || oldAgain.CurrentRunID != "run-new" {
		t.Fatalf("reloaded old %+v err=%v want id %q version %d", oldAgain, err, old.ConfirmationID, old.StatusVersion)
	}
	liveAgain, err := again.mcpGetTask(context.Background(), path, "run-new")
	if err != nil || liveAgain.ConfirmationID != live.ConfirmationID || liveAgain.StatusVersion != live.StatusVersion {
		t.Fatalf("reloaded live %+v err=%v want id %q version %d", liveAgain, err, live.ConfirmationID, live.StatusVersion)
	}

	used := liveAgain.ConfirmationID
	if err := again.mcpConsumeConfirmation(path, used); err != nil {
		t.Fatal(err)
	}
	restarted := &App{mcpStateDir: dir}
	liveNew, err := restarted.mcpGetTask(context.Background(), path, "run-new")
	if err != nil || !strings.HasPrefix(liveNew.ConfirmationID, mcpConfirmIDPrefix) || liveNew.ConfirmationID == used || liveNew.StatusVersion != live.StatusVersion {
		t.Fatalf("used id returned %+v err=%v used %q", liveNew, err, used)
	}
	oldKept, err := restarted.mcpGetTask(context.Background(), path, "run-old")
	if err != nil || oldKept.ConfirmationID != old.ConfirmationID {
		t.Fatalf("archive id changed %+v err=%v", oldKept, err)
	}
}

func TestInboundMCPChangedConfirmationCardRotatesID(t *testing.T) {
	app := &App{}
	commands := mcpPlanDecisionCommands()
	path := normalizeProjectSessionPath("p")
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-1",
		RunID: "run-1", Text: "待确认",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
		ConfirmationID: "mcf_saved",
	})
	// A loaded record has no fingerprint. A view whose card differs must not
	// keep the id that was stored for the previous commands.
	changed := app.mcpRuns[path].view()
	changed.Commands = append(append([]string(nil), commands...), "另一项")
	before := app.mcpRuns[path].StatusVersion
	rotated := app.mcpEnsureConfirmationID(changed)
	if !strings.HasPrefix(rotated.ConfirmationID, mcpConfirmIDPrefix) || rotated.ConfirmationID == "mcf_saved" {
		t.Fatalf("changed card kept %q", rotated.ConfirmationID)
	}
	if got := app.mcpRuns[path].StatusVersion; got != before {
		t.Fatalf("status_version %d -> %d", before, got)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-2",
		RunID: "run-2", Text: "仍是这一张",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
		ConfirmationID: "mcf_saved",
	})
	kept := app.mcpEnsureConfirmationID(app.mcpRuns[path].view())
	if kept.ConfirmationID != "mcf_saved" {
		t.Fatalf("matching card replaced %q", kept.ConfirmationID)
	}
}

func TestInboundMCPSamePlanKeepsConfirmationIDAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	app := &App{mcpStateDir: dir}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-1",
		RunID: "run-1", Text: "待确认",
		ConfirmationKind: mcpConfirmKindPlan, Commands: []string{"/plan approve"},
	})
	rememberMCPPendingPlan(app, "p")
	first, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || !strings.HasPrefix(first.ConfirmationID, mcpConfirmIDPrefix) || !containsAll(first.Commands, "/plan approve", "/plan skip", "/plan reject") {
		t.Fatalf("first %+v err=%v", first, err)
	}
	app.mcpRunsMu.Lock()
	stored := append([]string(nil), app.mcpRuns[normalizeProjectSessionPath("p")].Commands...)
	app.mcpRunsMu.Unlock()
	if len(stored) != 1 || stored[0] != "/plan approve" {
		t.Fatalf("record commands changed %v", stored)
	}

	again := &App{mcpStateDir: dir}
	rememberMCPPendingPlan(again, "p")
	second, err := again.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || second.ConfirmationID != first.ConfirmationID || second.StatusVersion != first.StatusVersion || !containsAll(second.Commands, "/plan approve", "/plan skip", "/plan reject") {
		t.Fatalf("restart %+v err=%v want %q version %d", second, err, first.ConfirmationID, first.StatusVersion)
	}
}

func TestInboundMCPPlanEditRotatesConfirmationID(t *testing.T) {
	app := &App{}
	commands := mcpPlanDecisionCommands()
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-1",
		RunID: "run-1", Text: "待确认",
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	rememberMCPPendingPlan(app, "p")
	first, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || !strings.HasPrefix(first.ConfirmationID, mcpConfirmIDPrefix) || !strings.Contains(first.Text, "改登录") {
		t.Fatalf("first %+v err=%v", first, err)
	}
	same, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || same.ConfirmationID != first.ConfirmationID || same.StatusVersion != first.StatusVersion {
		t.Fatalf("same plan %+v err=%v", same, err)
	}
	owner := projectSessionOwnerID("p")
	app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":2}]}`,
		PendingPlanMarkdown: "## 改密码",
	})
	edited, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || edited.ConfirmationID == first.ConfirmationID || !strings.HasPrefix(edited.ConfirmationID, mcpConfirmIDPrefix) || !strings.Contains(edited.Text, "改密码") || edited.StatusVersion != first.StatusVersion {
		t.Fatalf("edited %+v err=%v first %q version %d", edited, err, first.ConfirmationID, first.StatusVersion)
	}
	again, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || again.ConfirmationID != edited.ConfirmationID || again.StatusVersion != first.StatusVersion {
		t.Fatalf("edited plan unstable %+v err=%v", again, err)
	}
}

func TestInboundMCPEditedPlanReplacesStaleMarkdown(t *testing.T) {
	commands := mcpPlanDecisionCommands()
	replace := func(t *testing.T, stored, nextMarkdown, keep, gone string) {
		t.Helper()
		app := &App{}
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-1",
			RunID: "run-1", Text: stored,
			ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
		})
		rememberMCPPendingPlan(app, "p")
		first, err := app.mcpGetTask(context.Background(), "p", "run-1")
		if err != nil || !strings.HasPrefix(first.ConfirmationID, mcpConfirmIDPrefix) || strings.Count(first.Text, "## 改登录") != 1 {
			t.Fatalf("stored plan %+v err=%v", first, err)
		}
		owner := projectSessionOwnerID("p")
		app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
			PendingPlanJSON:     `{"tasks":[{"index":2}]}`,
			PendingPlanMarkdown: nextMarkdown,
		})
		edited, err := app.mcpGetTask(context.Background(), "p", "run-1")
		if err != nil || edited.ConfirmationID == first.ConfirmationID || edited.StatusVersion != first.StatusVersion {
			t.Fatalf("edited %+v err=%v first %q version %d", edited, err, first.ConfirmationID, first.StatusVersion)
		}
		if !strings.Contains(edited.Text, keep) || strings.Contains(edited.Text, gone) || strings.Count(edited.Text, nextMarkdown) != 1 || strings.Count(edited.Text, mcpPlanConfirmHint) != 1 {
			t.Fatalf("stale plan text %q", edited.Text)
		}
		if strings.Contains(edited.Outcome, gone) {
			t.Fatalf("outcome kept the previous plan %q", edited.Outcome)
		}
		again, err := app.mcpGetTask(context.Background(), "p", "run-1")
		if err != nil || again.ConfirmationID != edited.ConfirmationID || again.Text != edited.Text || strings.Count(again.Text, nextMarkdown) != 1 {
			t.Fatalf("second read %+v err=%v", again, err)
		}
	}
	oldBefore := "待确认\n\n## 改登录\n\n" + mcpPlanConfirmHint
	oldAfter := "待确认\n\n" + mcpPlanConfirmHint + "\n\n## 改登录"
	replace(t, oldBefore, "## 改密码", "待确认", "改登录")
	replace(t, oldAfter, "## 改密码", "待确认", "改登录")
	replace(t, oldBefore, "## 改", "待确认", "改登录")

	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-keep",
		RunID: "run-keep", Text: "请先看这段说明。\n\n" + mcpPlanConfirmHint,
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	rememberMCPPendingPlan(app, "p")
	kept, err := app.mcpGetTask(context.Background(), "p", "run-keep")
	if err != nil || !strings.Contains(kept.Text, "请先看这段说明。") || strings.Count(kept.Text, "## 改登录") != 1 || strings.Count(kept.Text, mcpPlanConfirmHint) != 1 {
		t.Fatalf("decision dropped %+v err=%v", kept, err)
	}

	plain := &App{}
	plain.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-plain",
		RunID: "run-plain", Text: "结果如下。\n\n1. run go test ./...\n\n" + mcpPlanConfirmHint,
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	owner := projectSessionOwnerID("p")
	plain.imHandler = &IMMessageHandler{}
	plain.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":1}]}`,
		PendingPlanMarkdown: "1. run go test ./...",
	})
	firstPlain, err := plain.mcpGetTask(context.Background(), "p", "run-plain")
	if err != nil || strings.Count(firstPlain.Text, "1. run go test ./...") != 1 || !strings.Contains(firstPlain.Text, "结果如下。") {
		t.Fatalf("plain plan %+v err=%v", firstPlain, err)
	}
	plain.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":2}]}`,
		PendingPlanMarkdown: "1. run go test ./guiapp",
	})
	editedPlain, err := plain.mcpGetTask(context.Background(), "p", "run-plain")
	if err != nil || editedPlain.ConfirmationID == firstPlain.ConfirmationID || editedPlain.StatusVersion != firstPlain.StatusVersion || !strings.Contains(editedPlain.Text, "结果如下。") || strings.Contains(editedPlain.Text, "1. run go test ./...") || strings.Count(editedPlain.Text, "1. run go test ./guiapp") != 1 {
		t.Fatalf("plain edit %+v err=%v", editedPlain, err)
	}
}

func TestInboundMCPProductionPlanStaysOutOfOutcome(t *testing.T) {
	commands := mcpPlanDecisionCommands()
	oldPlan := "**目标**: 改登录\n\n第二段旧要求\n\n### T1: 登录页\n\n描述续行"
	newPlan := "**目标**: 改密码\n\n第二段新要求\n\n### T1: 密码页"
	decision := "待确认\n\n请先看这段说明。"
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-1",
		RunID: "run-1", Text: decision + "\n\n" + mcpPlanConfirmHint + "\n\n" + oldPlan,
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	owner := projectSessionOwnerID("p")
	app.imHandler = &IMMessageHandler{}
	app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":1}]}`,
		PendingPlanMarkdown: oldPlan,
	})
	first, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || !strings.HasPrefix(first.ConfirmationID, mcpConfirmIDPrefix) || strings.Count(first.Text, oldPlan) != 1 || strings.Count(first.Text, mcpPlanConfirmHint) != 1 {
		t.Fatalf("first %+v err=%v", first, err)
	}
	if !strings.Contains(first.Text, "请先看这段说明。") || !strings.Contains(first.Outcome, "待确认") || !strings.Contains(first.Outcome, "请先看这段说明。") || strings.Contains(first.Outcome, "改登录") || strings.Contains(first.Outcome, "描述续行") {
		t.Fatalf("outcome swallowed the plan %q text %q", first.Outcome, first.Text)
	}
	app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":2}]}`,
		PendingPlanMarkdown: newPlan,
	})
	edited, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || edited.ConfirmationID == first.ConfirmationID || edited.StatusVersion != first.StatusVersion || strings.Count(edited.Text, newPlan) != 1 || strings.Contains(edited.Text, "改登录") || strings.Contains(edited.Text, "描述续行") || strings.Contains(edited.Text, "第二段旧要求") {
		t.Fatalf("edited %+v err=%v", edited, err)
	}
	if !strings.Contains(edited.Text, "请先看这段说明。") || !strings.Contains(edited.Outcome, "待确认") || strings.Contains(edited.Outcome, "改密码") || strings.Contains(edited.Outcome, "密码页") || strings.Contains(edited.Outcome, "改登录") {
		t.Fatalf("edited outcome %q text %q", edited.Outcome, edited.Text)
	}
	again, err := app.mcpGetTask(context.Background(), "p", "run-1")
	if err != nil || again.Text != edited.Text || again.ConfirmationID != edited.ConfirmationID || again.StatusVersion != edited.StatusVersion {
		t.Fatalf("second read %+v err=%v", again, err)
	}

	missingLead := "计划引用的输入文件不存在，无法开始实施；当前计划已恢复为待确认状态：\n\n• users.noreply.github.com\n\n请补齐文件或修正计划后重试。"
	missing := &App{}
	missing.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RequestID: "mcp-miss",
		RunID: "run-miss", Text: missingLead + "\n\n" + oldPlan + "\n\n" + mcpPlanConfirmHint,
		ConfirmationKind: mcpConfirmKindPlan, Commands: commands,
	})
	missing.imHandler = &IMMessageHandler{}
	missing.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":1}]}`,
		PendingPlanMarkdown: oldPlan,
	})
	view, err := missing.mcpGetTask(context.Background(), "p", "run-miss")
	if err != nil || !strings.Contains(view.Text, oldPlan) || !strings.Contains(view.Outcome, "users.noreply.github.com") || strings.Contains(view.Outcome, "改登录") || strings.Contains(view.Outcome, "描述续行") {
		t.Fatalf("missing-file outcome %q text %q err=%v", view.Outcome, view.Text, err)
	}
}

func TestInboundMCPPlanApprovalCarriesSessionID(t *testing.T) {
	app := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {
			ProjectPath:      "p",
			Status:           mcpStatusNeedsConfirmation,
			Text:             "待确认\n\n" + mcpPlanConfirmHint,
			ConfirmationKind: mcpConfirmKindPlan,
			Commands:         mcpPlanDecisionCommands(),
			StatusVersion:    4,
		},
	}}
	first, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || !strings.HasPrefix(first.RunID, "run-") || first.CurrentRunID != first.RunID || first.StatusVersion != 4 {
		t.Fatalf("minted session %+v err=%v", first, err)
	}
	if !strings.HasPrefix(first.ConfirmationID, mcpConfirmIDPrefix) || !containsAll(first.Commands, "/plan approve", "/plan skip", "/plan reject") {
		t.Fatalf("approval card %+v", first)
	}
	if !strings.Contains(first.Outcome, "会话标识是 "+first.RunID) || !strings.Contains(first.Outcome, "确认编号是 "+first.ConfirmationID) {
		t.Fatalf("outcome %q", first.Outcome)
	}
	if strings.Count(first.Text, "会话标识是 "+first.RunID) != 1 || strings.Count(first.Text, "确认编号是 "+first.ConfirmationID) != 1 {
		t.Fatalf("text %q", first.Text)
	}
	if got := app.mcpRuns["p"].StatusVersion; got != 4 || app.mcpRuns["p"].RunID != first.RunID {
		t.Fatalf("record changed version=%d run=%q", got, app.mcpRuns["p"].RunID)
	}
	second, err := app.mcpGetTask(context.Background(), "p", first.RunID)
	if err != nil || second.RunID != first.RunID || second.ConfirmationID != first.ConfirmationID || second.StatusVersion != 4 {
		t.Fatalf("second read %+v err=%v", second, err)
	}
	if strings.Count(second.Text, "会话标识是 "+first.RunID) != 1 {
		t.Fatalf("duplicated session %q", second.Text)
	}

	bare := &App{}
	rememberMCPPendingPlan(bare, "p")
	minted := bare.mcpReturnTask(mcpTaskView{ProjectPath: "p", Status: mcpStatusCompleted, Text: "待确认"})
	if !strings.HasPrefix(minted.RunID, "run-") || minted.StatusVersion != 0 || minted.Status != mcpStatusNeedsConfirmation || !strings.Contains(minted.Outcome, "会话标识是 "+minted.RunID) || !strings.Contains(minted.Outcome, "确认编号是 "+minted.ConfirmationID) {
		t.Fatalf("desktop plan %+v", minted)
	}
	again, err := bare.mcpGetTask(context.Background(), "p", minted.RunID)
	if err != nil || again.RunID != minted.RunID || again.ConfirmationID != minted.ConfirmationID || again.StatusVersion != 0 || !containsAll(again.Commands, "/plan approve") {
		t.Fatalf("stored desktop plan %+v err=%v", again, err)
	}
	if rec := bare.mcpRuns["p"]; rec == nil || rec.Status != mcpStatusIdle || rec.Text != "" || rec.ConfirmationKind != "" || len(rec.Commands) != 0 || rec.StatusVersion != 0 || rec.RunID != minted.RunID {
		t.Fatalf("session holder %+v", rec)
	}
	if _, retryErr := bare.mcpRetrySteps(context.Background(), "p", []string{"T1"}, "", "", false); retryErr == nil || strings.Contains(retryErr.Error(), "确认编号") {
		t.Fatalf("holder confirmation blocked retry: %v", retryErr)
	}
	holder := mcpTaskView{ProjectPath: "p", Status: mcpStatusIdle, RunID: minted.RunID, StatusVersion: 0}
	running := mcpTaskView{ProjectPath: "p", Status: mcpStatusRunning, Name: "登录", Mode: taskCodingDevTag, Text: "正在改登录", Error: "编译失败", workspace: `D:\repo`, WorkingDir: `D:\repo`}
	if got := mcpProjectSessionHolder(holder, running, true); got.Status != mcpStatusIdle || got.RunID != minted.RunID || got.StatusVersion != 0 || got.Text != "正在改登录" || got.Error != "编译失败" || got.Name != "登录" || got.Mode != taskCodingDevTag || got.workspace != `D:\repo` {
		t.Fatalf("pending plan hid the desktop text %+v", got)
	}
	if got := mcpProjectSessionHolder(holder, running, false); got.Status != mcpStatusRunning || got.RunID != minted.RunID || got.StatusVersion != 0 {
		t.Fatalf("desktop turn hidden %+v", got)
	}
	answered := mcpTaskView{ProjectPath: "p", Status: mcpStatusCompleted, Text: "计划写好了"}
	if got := mcpProjectSessionHolder(holder, answered, true); got.Status != mcpStatusCompleted || got.Text != "计划写好了" || got.RunID != minted.RunID || got.StatusVersion != 0 {
		t.Fatalf("plan transcript %+v", got)
	}
	owner := projectSessionOwnerID("p")
	bare.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{})
	cleared, err := bare.mcpGetTask(context.Background(), "p", minted.RunID)
	if err != nil || cleared.RunID != minted.RunID || cleared.StatusVersion != 0 || cleared.Status == mcpStatusNeedsConfirmation || cleared.ConfirmationID != "" || containsAll(cleared.Commands, "/plan approve") {
		t.Fatalf("cleared plan %+v err=%v", cleared, err)
	}
}

func TestInboundMCPRunningSnapshotKeepsLiveConfirmation(t *testing.T) {
	const runID = "run-hold"
	app := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2},
	}}
	owner := projectSessionOwnerID("p")
	key := stickyCodingMemoryKey(owner)
	app.imHandler = &IMMessageHandler{}
	app.imHandler.planReviewLive.Store(key, int64(1))
	app.imHandler.stickyCodingWorkbenchMemory.Store(key, stickyCodingWorkbenchMemory{
		PendingPlanJSON: `{"tasks":[{"index":1}]}`,
	})
	t.Cleanup(func() {
		app.imHandler.planReviewLive.Delete(key)
		app.imHandler.pendingAskUser.Delete(owner)
	})
	holder, ok := app.mcpViewFromRegistry("p")
	if !ok || !mcpUnsealedSessionHolder(holder) {
		t.Fatalf("holder %+v", holder)
	}
	running := mcpTaskView{
		ProjectPath: "p", Status: mcpStatusRunning, Name: "登录", Mode: taskCodingDevTag,
		Text: "正在改登录", Error: "编译失败", workspace: `D:\repo`, WorkingDir: `D:\repo`,
	}
	// Review is live, so the stored plan is not an approvable card. A plan-only
	// check would publish this running snapshot and skip the review overlay.
	if app.imHandler.codingPlanHasPendingApproval(owner, app.imHandler.getStickyCodingWorkbenchMemory(owner)) {
		t.Fatal("live review counted as an approvable plan")
	}
	if !app.mcpLiveConfirmationPending("p") {
		t.Fatal("live review was not a confirmation")
	}
	reviewed := app.mcpReturnTask(mcpProjectSessionHolder(holder, running, app.mcpLiveConfirmationPending("p")))
	if reviewed.Status != mcpStatusNeedsConfirmation || reviewed.ConfirmationKind != mcpConfirmKindPlanReview || reviewed.RunID != runID || reviewed.StatusVersion != 2 || reviewed.Error != "编译失败" || reviewed.Name != "登录" || reviewed.workspace != `D:\repo` {
		t.Fatalf("review hidden %+v", reviewed)
	}
	if !strings.Contains(reviewed.Text, "正在改登录") || !strings.Contains(reviewed.Text, mcpPlanReviewHint) || commandsContainAny(reviewed.Commands, "/plan approve", "/plan skip", "/plan reject") {
		t.Fatalf("review card %+v", reviewed)
	}
	if rec := app.mcpRuns["p"]; rec == nil || rec.Status != mcpStatusIdle || rec.Text != "" || rec.Error != "" || rec.ConfirmationKind != "" || len(rec.Commands) != 0 || rec.StatusVersion != 2 || rec.RunID != runID {
		t.Fatalf("review wrote the holder %+v", rec)
	}

	app.imHandler.planReviewLive.Delete(key)
	app.imHandler.stickyCodingWorkbenchMemory.Store(key, stickyCodingWorkbenchMemory{PlanDialogue: true})
	if !app.mcpLiveConfirmationPending("p") {
		t.Fatal("plan dialogue was not a confirmation")
	}
	failed := running
	failed.Status = mcpStatusFailed
	dialogue := app.mcpReturnTask(mcpProjectSessionHolder(holder, failed, app.mcpLiveConfirmationPending("p")))
	if dialogue.Status != mcpStatusNeedsConfirmation || dialogue.ConfirmationKind != mcpConfirmKindPlanDialogue || dialogue.RunID != runID || !strings.Contains(dialogue.Text, "正在改登录") || !strings.Contains(dialogue.Text, mcpPlanDialogueHint) {
		t.Fatalf("dialogue hidden %+v", dialogue)
	}

	app.imHandler.stickyCodingWorkbenchMemory.Store(key, stickyCodingWorkbenchMemory{})
	app.imHandler.pendingAskUser.Store(owner, &pendingAskUserState{
		Question: "用哪个端口？", Options: []string{"8080", "9090"}, InputType: string(askUserInputChoice),
	})
	if !app.mcpLiveConfirmationPending("p") {
		t.Fatal("ask was not a confirmation")
	}
	asked := app.mcpReturnTask(mcpProjectSessionHolder(holder, running, app.mcpLiveConfirmationPending("p")))
	if asked.Status != mcpStatusNeedsConfirmation || asked.ConfirmationKind != "ask" || asked.RunID != runID || asked.StatusVersion != 2 || !strings.Contains(asked.Text, "正在改登录") || !strings.Contains(asked.Text, "用哪个端口？") || !containsAll(asked.Commands, "8080", "9090") {
		t.Fatalf("ask hidden %+v", asked)
	}

	app.imHandler.pendingAskUser.Delete(owner)
	if app.mcpLiveConfirmationPending("p") {
		t.Fatal("empty desktop still looked like a confirmation")
	}
	plain := app.mcpReturnTask(mcpProjectSessionHolder(holder, running, app.mcpLiveConfirmationPending("p")))
	if plain.Status != mcpStatusRunning || plain.RunID != runID || plain.StatusVersion != 2 || plain.ConfirmationKind != "" || plain.ConfirmationID != "" {
		t.Fatalf("running turn hidden %+v", plain)
	}
	if rec := app.mcpRuns["p"]; rec == nil || rec.Status != mcpStatusIdle || rec.Text != "" || rec.StatusVersion != 2 || rec.RunID != runID {
		t.Fatalf("running projection wrote the holder %+v", rec)
	}
}

func TestInboundMCPHolderCardKeepsRunningGates(t *testing.T) {
	const runID = "run-hold"
	app := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2},
	}}
	owner := projectSessionOwnerID("p")
	key := stickyCodingMemoryKey(owner)
	app.imHandler = &IMMessageHandler{}
	app.imHandler.planReviewLive.Store(key, int64(1))
	t.Cleanup(func() { app.imHandler.planReviewLive.Delete(key) })
	scopeCh := make(chan ScopeApprovalDecision, 1)
	scopeID := storePendingScopeApproval(nil, ScopeApprovalRequest{
		ProjectPath: "p",
		Message:     "要写仓库外的文件",
	}, scopeCh)
	t.Cleanup(func() { pendingScopeApprovals.Delete(scopeID) })
	app.imHandler.pendingCriticalConfirm.Store("crit_hold", &pendingCriticalConfirmEntry{
		Ch: make(chan criticalRiskConfirmResponse, 1), Prompt: "安装危险技能", Owner: owner,
	})
	t.Cleanup(func() { app.imHandler.pendingCriticalConfirm.Delete("crit_hold") })

	reviewed := app.mcpReturnTask(mcpTaskView{
		ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2, Text: "正在改登录",
	})
	if reviewed.Status != mcpStatusNeedsConfirmation || reviewed.ConfirmationKind != mcpConfirmKindPlanReview || reviewed.RunID != runID || reviewed.StatusVersion != 2 {
		t.Fatalf("review card %+v", reviewed)
	}
	if !strings.Contains(reviewed.Text, "正在改登录") || !strings.Contains(reviewed.Text, "要写仓库外的文件") || !strings.Contains(reviewed.Text, "安装危险技能") || !strings.Contains(reviewed.Text, mcpPlanReviewHint) {
		t.Fatalf("review text %q", reviewed.Text)
	}
	if !containsAll(reviewed.Commands,
		"__scope_approval__ "+scopeID+" allow_dir",
		"__scope_approval__ "+scopeID+" deny",
		"__resolve_critical_confirm__ crit_hold confirm",
		"__resolve_critical_confirm__ crit_hold reject",
	) || commandsContainAny(reviewed.Commands, "/plan approve", "/plan skip", "/plan reject") {
		t.Fatalf("review commands %v", reviewed.Commands)
	}
	if !strings.Contains(reviewed.Outcome, "要写仓库外的文件") || !strings.Contains(reviewed.Outcome, "会话标识是 "+runID) {
		t.Fatalf("outcome %q", reviewed.Outcome)
	}
	if rec := app.mcpRuns["p"]; rec == nil || rec.Status != mcpStatusIdle || rec.Text != "" || rec.ConfirmationKind != "" || len(rec.Commands) != 0 || rec.StatusVersion != 2 {
		t.Fatalf("gates wrote the holder %+v", rec)
	}
	again := app.mcpReturnTask(mcpTaskView{
		ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2, Text: "正在改登录",
	})
	reg, ok := app.mcpViewFromRegistry("p")
	listed := app.mcpCurrentConfirmation("p", reg, ok)
	if !strings.HasPrefix(reviewed.ConfirmationID, mcpConfirmIDPrefix) || again.ConfirmationID != reviewed.ConfirmationID || listed.ConfirmationID != reviewed.ConfirmationID || !containsAll(listed.Commands, "__scope_approval__ "+scopeID+" allow_dir", "__resolve_critical_confirm__ crit_hold confirm") {
		t.Fatalf("gate id drifted reviewed=%s again=%s listed=%s commands=%v", reviewed.ConfirmationID, again.ConfirmationID, listed.ConfirmationID, listed.Commands)
	}

	real := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {
			ProjectPath: "p", Status: mcpStatusNeedsConfirmation, RunID: "run-real", StatusVersion: 3,
			RequestID: "mcp-real", Text: "待确认\n\n" + mcpPlanConfirmHint,
			ConfirmationKind: mcpConfirmKindPlan, Commands: mcpPlanDecisionCommands(),
		},
	}}
	kept, err := real.mcpGetTask(context.Background(), "p", "")
	if err != nil || kept.ConfirmationKind != mcpConfirmKindPlan || commandsContainAny(kept.Commands, "__scope_approval__ "+scopeID+" allow_dir") {
		t.Fatalf("real round took the holder gate %+v err=%v", kept, err)
	}

	running := app.mcpReturnTask(mcpTaskView{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: runID, StatusVersion: 2, Text: "正在改登录", workspace: `D:\repo`,
	})
	if running.Status != mcpStatusRunning || running.ConfirmationKind != "scope" || !containsAll(running.Commands, "__scope_approval__ "+scopeID+" allow_dir", "__resolve_critical_confirm__ crit_hold confirm") {
		t.Fatalf("running gate %+v", running)
	}
}

func TestInboundMCPPlanGateStaysInTheDecision(t *testing.T) {
	const runID = "run-hold"
	const gate = "要写仓库外的文件"
	goalPlan := "**目标**: 改登录\n\n第二段要求\n\n### T1: 登录页"
	headingPlan := "## 改登录\n\n### T1: 登录页"
	decision := "计划引用的输入文件不存在，无法开始实施；当前计划已恢复为待确认状态：\n\n• users.noreply.github.com\n\n请补齐文件或修正计划后重试。"
	longDecision := decision + "\n\n" + strings.Repeat("补充说明。", 200)
	scopeCh := make(chan ScopeApprovalDecision, 1)
	scopeID := storePendingScopeApproval(nil, ScopeApprovalRequest{
		ProjectPath: "p",
		Message:     gate,
	}, scopeCh)
	t.Cleanup(func() { pendingScopeApprovals.Delete(scopeID) })

	check := func(name, markdown, transcript string, headCopies int, afterCap bool, keep string) {
		t.Helper()
		app := &App{mcpRuns: map[string]*mcpRunRecord{
			"p": {ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2},
		}}
		owner := projectSessionOwnerID("p")
		app.imHandler = &IMMessageHandler{}
		app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
			PendingPlanJSON:     `{"tasks":[{"index":1}]}`,
			PendingPlanMarkdown: markdown,
		})
		view := app.mcpReturnTask(mcpTaskView{
			ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2, Text: transcript,
		})
		if view.Status != mcpStatusNeedsConfirmation || view.ConfirmationKind != mcpConfirmKindPlan || view.RunID != runID || view.StatusVersion != 2 {
			t.Fatalf("%s card %+v", name, view)
		}
		if !containsAll(view.Commands, "/plan approve", "__scope_approval__ "+scopeID+" allow_dir", "__scope_approval__ "+scopeID+" deny") {
			t.Fatalf("%s commands %v", name, view.Commands)
		}
		planAt := strings.Index(view.Text, markdown)
		if strings.Count(view.Text, markdown) != 1 || planAt < 0 || strings.Count(view.Text[:planAt], gate) != headCopies || planAt > strings.Index(view.Text, mcpPlanConfirmHint) {
			t.Fatalf("%s text %q", name, view.Text)
		}
		if !strings.Contains(view.Outcome, "users.noreply.github.com") || strings.Count(view.Outcome, gate) != 1 || strings.Contains(view.Outcome, "第二段要求") || strings.Contains(view.Outcome, "登录页") || strings.Contains(view.Outcome, "改登录") {
			t.Fatalf("%s outcome %q", name, view.Outcome)
		}
		if keep != "" && !strings.Contains(view.Outcome, keep) {
			t.Fatalf("%s outcome lost %q in %q", name, keep, view.Outcome)
		}
		if afterCap {
			if cut := strings.Index(view.Outcome, "…"); cut < 0 || strings.Index(view.Outcome, gate) < cut {
				t.Fatalf("%s cap dropped the gate %q", name, view.Outcome)
			}
		} else if strings.Contains(view.Outcome, "…") {
			t.Fatalf("%s capped a short decision %q", name, view.Outcome)
		}
		again := app.mcpReturnTask(mcpTaskView{
			ProjectPath: "p", Status: mcpStatusIdle, RunID: runID, StatusVersion: 2, Text: transcript,
		})
		if again.ConfirmationID != view.ConfirmationID || again.Text != view.Text || again.StatusVersion != 2 {
			t.Fatalf("%s reread %+v", name, again)
		}
		if rec := app.mcpRuns["p"]; rec == nil || rec.Status != mcpStatusIdle || rec.Text != "" || rec.ConfirmationKind != "" || len(rec.Commands) != 0 || rec.StatusVersion != 2 {
			t.Fatalf("%s wrote the holder %+v", name, rec)
		}
	}
	for _, plan := range []string{goalPlan, headingPlan} {
		check(plan, plan, decision, 1, false, "")
		check("already "+plan, plan, decision+"\n\n"+gate, 1, false, "")
		check("quoted "+plan, plan+"\n"+gate, decision, 1, false, "")
		check("heading "+plan, plan, decision+"\n\n## 当前结构\n\n仓库现在只有旧接口。", 1, false, "当前结构")
	}
	check("long", goalPlan, longDecision, 1, true, "")
	buried := decision + "\n\n" + strings.Repeat("补充说明。", 160) + gate + strings.Repeat("补充说明。", 40)
	check("buried", goalPlan, buried, 2, true, "")

	runningApp := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-live", StatusVersion: 2},
	}}
	running := runningApp.mcpReturnTask(mcpTaskView{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-live", StatusVersion: 2,
		Text: "日志\n\n## 现场\n\n" + gate,
	})
	if running.ConfirmationKind != "scope" || strings.Count(running.Text, gate) != 1 {
		t.Fatalf("running duplicated the gate %q kind %s", running.Text, running.ConfirmationKind)
	}
}

func rememberMCPPendingPlan(app *App, projectPath string) {
	owner := projectSessionOwnerID(projectPath)
	app.imHandler = &IMMessageHandler{}
	app.imHandler.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(owner), stickyCodingWorkbenchMemory{
		PendingPlanJSON:     `{"tasks":[{"index":1}]}`,
		PendingPlanMarkdown: "## 改登录",
	})
}

type mcpOptCapture struct {
	fakeMCPTasks
	mu   sync.Mutex
	opts mcpCallOpts
}

func (f *mcpOptCapture) remember(ctx context.Context) {
	f.mu.Lock()
	f.opts = mcpCallOptsFrom(ctx)
	f.mu.Unlock()
}

func (f *mcpOptCapture) mcpSendCommand(ctx context.Context, projectPath, command, confirmationID, clientRequestID string, wait bool) (mcpTaskView, error) {
	f.remember(ctx)
	return f.fakeMCPTasks.mcpSendCommand(ctx, projectPath, command, confirmationID, clientRequestID, wait)
}

func (f *mcpOptCapture) mcpListArtifacts(ctx context.Context, projectPath string) (mcpArtifactList, error) {
	f.remember(ctx)
	return f.fakeMCPTasks.mcpListArtifacts(ctx, projectPath)
}

func (f *mcpOptCapture) mcpReadArtifact(ctx context.Context, projectPath, relPath string, download bool) (mcpArtifactBody, error) {
	f.remember(ctx)
	return f.fakeMCPTasks.mcpReadArtifact(ctx, projectPath, relPath, download)
}

type mcpErrAPI struct{ *fakeMCPTasks }

func (mcpErrAPI) mcpGetTask(ctx context.Context, projectPath, runID string) (mcpTaskView, error) {
	return mcpTaskView{}, mcpErr(mcpCodeRunNotFound, "没有这一轮执行", "p", "run-x")
}

func mcpCodeIs(err error, code string) bool {
	var coded *mcpCallError
	return errors.As(err, &coded) && coded != nil && coded.Code == code
}

func mcpArtifactNames(list mcpArtifactList, name string) bool {
	for _, file := range list.Files {
		if file.Path == name {
			return true
		}
	}
	return false
}

func mcpResultText(t *testing.T, result any) (string, bool) {
	t.Helper()
	body, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result %#v", result)
	}
	isError, _ := body["isError"].(bool)
	content, _ := body["content"].([]map[string]any)
	if len(content) == 0 {
		t.Fatalf("content %#v", body)
	}
	text, _ := content[0]["text"].(string)
	return text, isError
}

func TestInboundMCPFailedRoundShowsStoredConfirmationID(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusFailed, RequestID: "mcp-fail",
		RunID: "run-fail", StatusVersion: 3, ConfirmationID: "mcf_keep", Text: "失败了",
		Steps: []mcpStepView{{ID: "T5", Status: mcpStepFailed, Error: "空响应", Retryable: true}},
	})
	visible, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || visible.ConfirmationID != "mcf_keep" || visible.StatusVersion != 3 {
		t.Fatalf("failed round %+v err=%v", visible, err)
	}
	stored, ok := app.mcpViewFromRegistry("p")
	if !ok || stored.ConfirmationID != "mcf_keep" || stored.StatusVersion != 3 {
		t.Fatalf("read wrote the record %+v", stored)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "plain", Status: mcpStatusFailed, RequestID: "mcp-plain",
		RunID: "run-plain", StatusVersion: 1, ConfirmationID: "not-mcf",
	})
	hidden, err := app.mcpGetTask(context.Background(), "plain", "")
	if err != nil || hidden.ConfirmationID != "" || hidden.StatusVersion != 1 {
		t.Fatalf("non-mcf id leaked %+v err=%v", hidden, err)
	}
	plain, ok := app.mcpViewFromRegistry("plain")
	if !ok || plain.ConfirmationID != "not-mcf" {
		t.Fatalf("non-mcf record changed %+v", plain)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "bare", Status: mcpStatusFailed, RequestID: "mcp-bare",
		RunID: "run-bare", StatusVersion: 1, Text: "没有编号",
	})
	bare, err := app.mcpGetTask(context.Background(), "bare", "")
	if err != nil || bare.ConfirmationID != "" {
		t.Fatalf("minted an id %+v err=%v", bare, err)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "hold", Status: mcpStatusIdle, RunID: "run-hold",
		StatusVersion: 2, ConfirmationID: "mcf_hold",
	})
	holder, err := app.mcpGetTask(context.Background(), "hold", "")
	if err != nil || holder.ConfirmationID != "" || holder.StatusVersion != 2 {
		t.Fatalf("idle holder published the id %+v err=%v", holder, err)
	}
	held, ok := app.mcpViewFromRegistry("hold")
	if !ok || held.ConfirmationID != "mcf_hold" || held.StatusVersion != 2 {
		t.Fatalf("holder record changed %+v", held)
	}
}

func TestInboundMCPRunningScopeOutcomePointsAtText(t *testing.T) {
	bare := mcpCommandOutcome(mcpTaskView{Status: mcpStatusRunning, ConfirmationKind: "critical"})
	if !strings.Contains(bare, "授权说明在 text") || !strings.Contains(bare, "还在运行") {
		t.Fatalf("bare outcome %q", bare)
	}
	app := &App{}
	const secret = "仓库外的秘密说明不要抄进outcome"
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-live",
		RunID: "run-live", StatusVersion: 4, ConfirmationKind: "scope",
		ConfirmationID: "mcf_scope", Text: secret,
		Commands: []string{"__scope_approval__ ab allow_dir"},
	})
	view, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || view.Status != mcpStatusRunning || !strings.Contains(view.Outcome, "授权说明在 text") || !strings.Contains(view.Outcome, "还在运行") || !strings.Contains(view.Outcome, "run-live") || strings.Contains(view.Outcome, secret) {
		t.Fatalf("outcome %q err=%v", view.Outcome, err)
	}
	if _, err := app.mcpSendCommand(context.Background(), "p", "/plan approve", "", "", false); err == nil || !strings.Contains(err.Error(), "还在运行") {
		t.Fatalf("plan approve while running: %v", err)
	}
}

func TestInboundMCPScopeMatchUsesRecordWorkDir(t *testing.T) {
	if !mcpScopeApprovalMatchesTask(mcpTaskView{ProjectPath: "p", workspace: `D:\repo`}, `D:\repo`) {
		t.Fatal("workspace stopped matching")
	}
	if !mcpScopeApprovalMatchesTask(mcpTaskView{ProjectPath: "p", WorkDirRequested: `D:\req`}, `D:\req`) {
		t.Fatal("requested work dir did not match")
	}
	if mcpScopeApprovalMatchesTask(mcpTaskView{ProjectPath: "p"}, `D:\only-on-the-desktop-snapshot`) {
		t.Fatal("a path that is not on the record matched")
	}
}

func TestInboundMCPSendCommandCanSwitchModel(t *testing.T) {
	prevPrompt := mcpProgrammingPromptFunc
	prevResolve := mcpProviderResolveFunc
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		mcpProgrammingPromptFunc = prevPrompt
		mcpProviderResolveFunc = prevResolve
	})
	mcpProgrammingPromptFunc = func(a *App, ctx context.Context, req AIAssistantSendRequest, cb AIAssistantExternalCallbacks) (*IMAgentResponse, error) {
		<-release
		return nil, errors.New("测试不启动助手")
	}
	resolved := false
	mcpProviderResolveFunc = func(provider, model string) (string, string, error) {
		resolved = true
		if provider != "Next" || model != "next-model" {
			return "", "", errors.New("没有找到可用的服务商")
		}
		return "Next", "next-model", nil
	}

	app := &App{memoryStore: &memory.Store{}}
	app.effectiveBaseDir.Store(t.TempDir())
	app.remoteInfraReady.Store(true)
	app.interactionInfraOnce.Do(func() {})
	app.mcpRememberPin("p", "OldPin", "old-pin-model")
	work := t.TempDir()
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Name: "任务", Mode: "chat", Status: mcpStatusCompleted,
		RequestID: "mcp-old", RunID: "run-old", StatusVersion: 2,
		Provider: "Old", Model: "old-model",
		ProviderRequested: "Old", ModelRequested: "old-model",
		ProviderEffective: "Old", ModelEffective: "old-model",
		Workspace: work,
	})

	modelOnly := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true, Model: "next-model"})
	if _, err := app.mcpSendCommand(modelOnly, "p", "继续", "", "req-model-only", false); err == nil || !strings.Contains(err.Error(), "指定模型时必须同时指定服务商") || resolved {
		t.Fatalf("model only %v resolved=%v", err, resolved)
	}
	unknown := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true, Provider: "Missing", Model: "nope"})
	if _, err := app.mcpSendCommand(unknown, "p", "继续", "", "req-unknown", false); err == nil || !strings.Contains(err.Error(), "没有找到可用的服务商") {
		t.Fatalf("unknown %v", err)
	}
	dry := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true, Provider: "Next", Model: "next-model"})
	preview, err := app.mcpSendCommand(dry, "p", "继续", "", "req-dry-model", false)
	if err != nil || !preview.DryRun || preview.Status == mcpStatusRunning || preview.Provider != "Next" || preview.Model != "next-model" || preview.ProviderEffective != "Next" || preview.ModelEffective != "next-model" {
		t.Fatalf("preview %+v err=%v", preview, err)
	}
	if state, err := app.mcpGetRequest(context.Background(), "req-dry-model"); err != nil || state.Accepted {
		t.Fatalf("dry consumed %+v %v", state, err)
	}
	stored, err := app.mcpGetTask(context.Background(), "p", "run-old")
	if err != nil || stored.RunID != "run-old" || stored.Provider != "Old" || stored.Model != "old-model" || stored.Status != mcpStatusCompleted {
		t.Fatalf("dry saved %+v err=%v", stored, err)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "q", Name: "运行", Mode: "chat", Status: mcpStatusRunning,
		RequestID: "mcp-q", RunID: "run-q", StatusVersion: 3,
		ConfirmationID: "mcf_q", ConfirmationKind: "scope",
		Commands: []string{"__scope_approval__ ab allow_dir"},
		Provider: "Old", Model: "old-model",
	})
	resolved = false
	running := mcpContextWithOpts(context.Background(), mcpCallOpts{Provider: "Next", Model: "next-model"})
	if _, err := app.mcpSendCommand(running, "q", "继续", "", "req-running", false); err == nil || !strings.Contains(err.Error(), "还在运行") || resolved {
		t.Fatalf("running %v resolved=%v", err, resolved)
	}
	dryRunning := mcpContextWithOpts(context.Background(), mcpCallOpts{DryRun: true, Provider: "Missing", Model: "nope"})
	if _, err := app.mcpSendCommand(dryRunning, "q", "继续", "", "req-dry-running", false); err == nil || !strings.Contains(err.Error(), "还在运行") || resolved {
		t.Fatalf("dry running %v resolved=%v", err, resolved)
	}
	live := mcpContextWithOpts(context.Background(), mcpCallOpts{Provider: "Next", Model: "next-model"})
	if _, err := app.mcpSendCommand(live, "q", "__scope_approval__ ab allow_dir", "mcf_q", "req-live", false); err == nil || !strings.Contains(err.Error(), "续跑当前轮不能同时改模型") || resolved {
		t.Fatalf("live model %v resolved=%v", err, resolved)
	}
	gated, ok := app.mcpViewFromRegistry("q")
	if !ok || gated.ConfirmationID != "mcf_q" || gated.Status != mcpStatusRunning || gated.Provider != "Old" {
		t.Fatalf("live gate consumed %+v", gated)
	}
	pin, ok := app.mcpPinNames("p")
	if !ok || pin.ProviderName != "OldPin" || pin.Model != "old-pin-model" {
		t.Fatalf("pin changed %+v ok=%v", pin, ok)
	}

	resolved = false
	switched := mcpContextWithOpts(context.Background(), mcpCallOpts{Provider: "Next", Model: "next-model"})
	next, err := app.mcpSendCommand(switched, "p", "换个模型继续", "", "req-switch", false)
	if err != nil || next.RunID == "" || next.RunID == "run-old" || next.Provider != "Next" || next.Model != "next-model" || next.ProviderEffective != "Next" || next.ModelEffective != "next-model" || next.ProviderRequested != "Next" || next.ModelRequested != "next-model" {
		t.Fatalf("switch %+v err=%v", next, err)
	}
	if !resolved {
		t.Fatal("switch did not resolve the pair")
	}
	liveNow, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil || liveNow.RunID != next.RunID || liveNow.Provider != "Next" || liveNow.ModelEffective != "next-model" || liveNow.ProviderRequested != "Next" {
		t.Fatalf("new round %+v err=%v", liveNow, err)
	}
	previous, err := app.mcpGetTask(context.Background(), "p", "run-old")
	if err != nil || previous.RunID != "run-old" || previous.Provider != "Old" || previous.Model != "old-model" || previous.ProviderEffective != "Old" {
		t.Fatalf("previous round changed %+v err=%v", previous, err)
	}
	pin, ok = app.mcpPinNames("p")
	if !ok || pin.ProviderName != "OldPin" || pin.Model != "old-pin-model" {
		t.Fatalf("switch rewrote the pin %+v ok=%v", pin, ok)
	}

	parsed := mcpCallOptsFromArgs("send_command", map[string]any{"provider": "Next", "model": "next-model"})
	if parsed.Provider != "Next" || parsed.Model != "next-model" {
		t.Fatalf("send opts %+v", parsed)
	}
	ignored := mcpCallOptsFromArgs("stop_task", map[string]any{"provider": "Next", "expected_status_version": float64(4)})
	if ignored.Provider != "" || !ignored.HasExpected || ignored.ExpectedVersion != 4 {
		t.Fatalf("stop opts %+v", ignored)
	}
	for _, def := range mcpToolDefinitions() {
		desc, _ := def["description"].(string)
		switch def["name"] {
		case "create_task":
			if strings.Contains(desc, "共用同一套能力") || !strings.Contains(desc, "不提供 ACP") || !strings.Contains(desc, "remote_device") || !strings.Contains(desc, "云端 agent") || !strings.Contains(desc, "cloud_workspace_id") || !strings.Contains(desc, "只是本机会话的工作目录") {
				t.Fatalf("create_task schema %s", desc)
			}
			if !strings.Contains(desc, "location") {
				t.Fatalf("create_task schema missing location %s", desc)
			}
		case "get_task":
			if !strings.Contains(desc, "授权说明在 text") || !strings.Contains(desc, "以 send_command 当时的 commands 为准") {
				t.Fatalf("get_task schema %s", desc)
			}
		case "list_tasks":
			if !strings.Contains(desc, "{tasks}") || !strings.Contains(desc, "50") {
				t.Fatalf("list_tasks schema %s", desc)
			}
		case "stop_task":
			if !strings.Contains(desc, "user_stop") || !strings.Contains(desc, "cancel_task") || !strings.Contains(desc, "expected_status_version") {
				t.Fatalf("stop_task schema %s", desc)
			}
		case "send_command":
			if !strings.Contains(desc, "续跑当前轮不能同时改模型") {
				t.Fatalf("send_command schema %s", desc)
			}
		}
	}
}

func TestInboundMCPSendCommandModelIsWhatTheLoopRuns(t *testing.T) {
	prev := mcpMaterializeModelFunc
	t.Cleanup(func() { mcpMaterializeModelFunc = prev })
	mcpMaterializeModelFunc = func(_ *App, provider, model string) (corelib.MaclawLLMConfig, bool) {
		if provider == "Missing" {
			return corelib.MaclawLLMConfig{}, false
		}
		return corelib.MaclawLLMConfig{ProviderName: provider, Model: model}, true
	}
	// Isolate this test's config so LoadConfig never touches the real
	// ~/.maclaw/config.json (root cause of global state leaking across tests).
	testHome, _ := os.MkdirTemp("", "maclaw-mcp-sendcmd-*")
	app := &App{testHomeDir: testHome}
	app.mcpRememberPin("p", "OldPin", "old-pin-model")
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-next",
		Provider: "Next", Model: "next-model",
		ProviderEffective: "Next", ModelEffective: "next-model",
	})
	handler := &IMMessageHandler{app: app}
	owner := projectSessionOwnerID("p")
	cfg := handler.resolveAgentLoopLLMConfig(&LoopContext{UserID: owner, Kind: LoopKindChat})
	if cfg.ProviderName != "Next" || cfg.Model != "next-model" || cfg.Profile == "" || cfg.RouteSource != mcpCallerModelRoute {
		t.Fatalf("loop config %+v", cfg)
	}
	t.Setenv(cllm.CostRouteEnvKey, "on")
	app.ohModules.cachedAuxLLM = corelib.AuxiliaryLLMConfig{URL: "https://aux.example", Key: "ak", Model: "aux-flash"}
	routed, decision := handler.applyTurnModelRoute(cfg, "实现登录接口", &LoopContext{UserID: owner, Kind: LoopKindChat}, nil)
	if routed.Model != "next-model" || routed.ProviderName != "Next" || decision.CostRouteApplied || !strings.Contains(decision.Reason, "caller model kept") {
		t.Fatalf("caller model routed away cfg=%+v decision=%+v", routed, decision)
	}
	pin, ok := app.mcpPinNames("p")
	if !ok || pin.ProviderName != "OldPin" || pin.Model != "old-pin-model" {
		t.Fatalf("pin changed %+v ok=%v", pin, ok)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-half",
		Provider: "Next",
	})
	half := handler.resolveAgentLoopLLMConfig(&LoopContext{UserID: owner, Kind: LoopKindChat})
	if half.ProviderName != "OldPin" || half.Model != "old-pin-model" {
		t.Fatalf("half pair mixed %+v", half)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-missing",
		Provider: "Missing", Model: "gone",
		ProviderEffective: "Missing", ModelEffective: "gone",
	})
	if _, ok := app.mcpLoopModelConfig(owner); ok {
		t.Fatal("unusable run pair fell through to the pin")
	}
}

func TestInboundMCPCallerModelSurvivesRetryAndEscalation(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	caller := corelib.MaclawLLMConfig{
		URL: "https://caller.example/v1", Key: "k", Model: "next-model",
		ProviderName: "Next", ProviderID: "next",
		Profile: maclawLLMRoleForeground, RouteSource: mcpCallerModelRoute,
	}
	handler := &IMMessageHandler{app: app}
	cb := &sharedAgentLoopCallbacks{
		handler:  handler,
		userText: "实现登录接口",
		loopCtx:  &LoopContext{Kind: LoopKindChat},
		roleBase: caller,
		llmCfg:   caller,
	}
	if _, ok := cb.RefreshLLMSelection(caller); ok {
		t.Fatal("retry replaced the caller model")
	}
	app.ohModules.modelRouter = cllm.NewModelRouter(map[string]cllm.ModelRoute{
		string(cllm.TaskReasoning): {Model: "reason-model", URL: "https://reason.example/v1", Provider: "Reason"},
	})
	cb.route = modelRouteDecision{Task: string(cllm.TaskFast), Source: "primary", Model: caller.Model}
	cb.toolCalls = 1
	cb.maybeEscalateAfterTools()
	if cb.escalated || cb.llmCfg.Model != "next-model" || cb.llmCfg.URL != caller.URL || cb.llmCfg.ProviderName != "Next" {
		t.Fatalf("escalation replaced the caller model escalated=%v cfg=%+v", cb.escalated, cb.llmCfg)
	}
}

func TestInboundMCPCallerModelSurvivesCodingRoute(t *testing.T) {
	app := newRoleTestApp(t, corelib.AppConfig{
		MaclawLLMProviders:       roleTestProviders(),
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "local", Model: "assistant-model"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	})
	app.disableBackgroundEmbeddingForTest = true
	t.Cleanup(func() {
		app.stopMemoryPipelineSchedule("test-cleanup")
		if app.memoryStore != nil {
			app.memoryStore.Stop()
		}
	})
	app.ohModules.modelRouter = cllm.NewModelRouter(map[string]cllm.ModelRoute{
		string(cllm.TaskReasoning): {Model: "reason-model", URL: "https://reason.example/v1", Provider: "Reason"},
		string(cllm.TaskVision):    {Model: "vision-route", URL: "https://vision.example/v1", Provider: "Vision"},
	})
	handler := &IMMessageHandler{app: app}
	owner := projectSessionOwnerID("p")
	desktop := handler.codingLLMConfigForSession(owner)
	if desktop.Model != "assistant-model" || desktop.RouteSource == mcpCallerModelRoute {
		t.Fatalf("desktop coding %+v", desktop)
	}
	if plan := handler.codingPlanLLMConfigForSession(owner); plan.Model != "assistant-model" || plan.RouteSource == mcpCallerModelRoute {
		t.Fatalf("desktop plan %+v", plan)
	}
	plain := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: handler, cfg: desktop}}
	routed, decision, ok := plain.RouteTurn("实现登录接口")
	if !ok || routed.Model != "reason-model" || decision.Source != "route" {
		t.Fatalf("desktop coding route %+v %+v ok=%v", routed, decision, ok)
	}

	app.mcpRememberPin("p", "Local", "pin-model")
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-next",
		Provider: "Local", Model: "next-model",
		ProviderEffective: "Local", ModelEffective: "next-model",
	})
	caller := handler.codingLLMConfigForSession(owner)
	if caller.Model != "next-model" || caller.ProviderName != "Local" || caller.Profile != maclawLLMProfileCoding || caller.RouteSource != mcpCallerModelRoute {
		t.Fatalf("coding config %+v", caller)
	}
	kept := handler.applyCodingRoutePreference(owner, caller, true)
	if kept.Model != "next-model" || kept.RouteSource != mcpCallerModelRoute {
		t.Fatalf("preference %+v", kept)
	}
	seen := handler.routeLLMConfigForCodingVision(caller)
	if seen.Model != "next-model" || seen.URL != caller.URL {
		t.Fatalf("vision %+v", seen)
	}
	local := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: handler, cfg: caller}}
	got, decision, ok := local.RouteTurn("实现登录接口")
	if !ok || got.Model != "next-model" || got.URL != caller.URL || !strings.Contains(decision.Reason, "caller model kept") {
		t.Fatalf("local coding route %+v %+v ok=%v", got, decision, ok)
	}
	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{handler: handler, cfg: caller}}
	got, decision, ok = remote.RouteTurn("实现登录接口")
	if !ok || got.Model != "next-model" || got.URL != caller.URL || !strings.Contains(decision.Reason, "caller model kept") {
		t.Fatalf("remote coding route %+v %+v ok=%v", got, decision, ok)
	}
	if plan := handler.codingPlanLLMConfigForSession(owner); plan.Model != "next-model" || plan.ProviderName != "Local" || plan.RouteSource != mcpCallerModelRoute {
		t.Fatalf("plan config %+v", plan)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-reason",
		Provider: "Local", Model: "deepseek-reasoner",
		ProviderEffective: "Local", ModelEffective: "deepseek-reasoner",
	})
	reasoned := handler.codingPlanLLMConfigForSession(owner)
	if reasoned.Model != "deepseek-reasoner" || reasoned.RouteSource != mcpCallerModelRoute {
		t.Fatalf("plan name-map %+v", reasoned)
	}
	mapped := handler.codingLightweightConfigForSession(owner)
	if mapped.Model != "deepseek-chat" {
		t.Fatalf("classifier name-map %+v", mapped)
	}
	app.ohModules.modelRouter = cllm.NewModelRouter(map[string]cllm.ModelRoute{
		string(cllm.TaskReasoning): {Model: "reason-model", URL: "https://reason.example/v1", Provider: "Reason"},
		string(cllm.TaskVision):    {Model: "vision-route", URL: "https://vision.example/v1", Provider: "Vision"},
		string(cllm.TaskFast):      {Model: "fast-model", URL: "https://fast.example/v1", Provider: "Fast"},
	})
	if light := handler.codingLightweightConfigForSession(owner); light.Model != "fast-model" {
		t.Fatalf("classifier fast route %+v", light)
	}
	if planned := handler.codingPlanLLMConfigForSession(owner); planned.Model != "deepseek-reasoner" || planned.RouteSource != mcpCallerModelRoute {
		t.Fatalf("fast route replaced the plan model %+v", planned)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RunID: "run-half",
		Provider: "Local",
	})
	half := handler.codingLLMConfigForSession(owner)
	if half.Model != "pin-model" || half.RouteSource != mcpCallerModelRoute {
		t.Fatalf("half pair mixed %+v", half)
	}
}

func TestMCPDryRunFlagDoesNotMutate(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want bool
	}{
		{name: "absent", args: map[string]any{}, want: false},
		{name: "null", args: map[string]any{"dry_run": nil}, want: false},
		{name: "bool false", args: map[string]any{"dry_run": false}, want: false},
		{name: "string false", args: map[string]any{"dry_run": "false"}, want: false},
		{name: "zero", args: map[string]any{"dry_run": float64(0)}, want: false},
		{name: "string zero", args: map[string]any{"dry_run": "0"}, want: false},
		{name: "no", args: map[string]any{"dry_run": "no"}, want: false},
		{name: "bool true", args: map[string]any{"dry_run": true}, want: true},
		{name: "one", args: map[string]any{"dry_run": float64(1)}, want: true},
		{name: "string one", args: map[string]any{"dry_run": "1"}, want: true},
		{name: "yes", args: map[string]any{"dry_run": "yes"}, want: true},
		{name: "garbage", args: map[string]any{"dry_run": "preview"}, want: true},
		{name: "alias", args: map[string]any{"dryRun": "on"}, want: true},
		{name: "false plus alias", args: map[string]any{"dry_run": false, "dryRun": true}, want: true},
	}
	for _, tc := range cases {
		for _, tool := range []string{"send_command", "retry_steps", "stop_task", "create_task"} {
			if got := mcpCallOptsFromArgs(tool, tc.args).DryRun; got != tc.want {
				t.Fatalf("%s %s dry_run=%v", tc.name, tool, got)
			}
		}
	}

	app := &App{memoryStore: &memory.Store{}}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-1",
		RunID: "run-1", StatusVersion: 4, ConfirmationID: "mcf_keep",
		Commands: []string{"/plan approve"},
	})
	handler := &mcpHTTP{api: app}
	result, rpcErr := handler.callTool(context.Background(), json.RawMessage(`{"name":"stop_task","arguments":{"project_path":"p","dry_run":1}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	text, isError := mcpResultText(t, result)
	if isError || !strings.Contains(text, `"dry_run":true`) || strings.Contains(text, `"status":"cancelled"`) {
		t.Fatalf("stop preview isError=%v %s", isError, text)
	}
	kept, ok := app.mcpViewFromRegistry("p")
	if !ok || kept.Status != mcpStatusRunning || kept.StatusVersion != 4 || kept.ConfirmationID != "mcf_keep" {
		t.Fatalf("dry stop mutated %+v", kept)
	}

	missing, rpcErr := handler.callTool(context.Background(), json.RawMessage(`{"name":"stop_task","arguments":{"project_path":"D:\\no\\such","dry_run":"yes","expected_status_version":0}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	text, isError = mcpResultText(t, missing)
	var missingDoc struct {
		OK    bool `json:"ok"`
		Error struct {
			Code   string `json:"code"`
			TaskID string `json:"task_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(text), &missingDoc); err != nil {
		t.Fatal(err)
	}
	wantPath := normalizeProjectSessionPath(`D:\no\such`)
	if !isError || missingDoc.OK || missingDoc.Error.Code != mcpCodeTaskNotFound || missingDoc.Error.TaskID != wantPath {
		t.Fatalf("missing stop preview isError=%v doc=%+v text=%s", isError, missingDoc, text)
	}

	created, rpcErr := handler.callTool(context.Background(), json.RawMessage(`{"name":"create_task","arguments":{"name":"dry","prompt":"do not create","mode":"chat","dry_run":true}}`))
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	text, isError = mcpResultText(t, created)
	if !isError || !strings.Contains(text, `"code":"request_failed"`) || !strings.Contains(text, "不能创建任务") {
		t.Fatalf("create dry_run isError=%v %s", isError, text)
	}
}

func TestInboundMCPStopTaskComparesStatusVersion(t *testing.T) {
	app := &App{memoryStore: &memory.Store{}}
	app.effectiveBaseDir.Store(t.TempDir())
	app.remoteInfraReady.Store(true)
	app.interactionInfraOnce.Do(func() {})
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "p", Status: mcpStatusRunning, RequestID: "mcp-1",
		RunID: "run-1", StatusVersion: 4, ConfirmationID: "mcf_stop",
		ConfirmationKind: "plan",
		Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
	})
	stale := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpected: true, ExpectedVersion: 3})
	if _, err := app.mcpStopTask(stale, "p"); err == nil || !mcpCodeIs(err, mcpCodeStatusConflict) || !strings.Contains(err.Error(), "状态版本已经变化") {
		t.Fatalf("stale %v", err)
	}
	kept, ok := app.mcpViewFromRegistry("p")
	if !ok || kept.Status != mcpStatusRunning || kept.StatusVersion != 4 || kept.ConfirmationID != "mcf_stop" || !containsAll(kept.Commands, "/plan approve") {
		t.Fatalf("stale mutated %+v", kept)
	}
	absent := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpected: true, ExpectedVersion: 0})
	if _, err := app.mcpStopTask(absent, "nobody"); err == nil || !mcpCodeIs(err, mcpCodeStatusConflict) {
		t.Fatalf("missing %v", err)
	}
	match := mcpContextWithOpts(context.Background(), mcpCallOpts{HasExpected: true, ExpectedVersion: 4})
	stopped, err := app.mcpStopTask(match, "p")
	if err != nil || stopped.Status != mcpStatusCancelled || stopped.Stop == nil || stopped.Stop.Class != mcpStopUser {
		t.Fatalf("stop %+v err=%v", stopped, err)
	}
	if stopped.ConfirmationID != "" || containsAll(stopped.Commands, "/plan approve") {
		t.Fatalf("approval card stayed %+v", stopped)
	}
	after, ok := app.mcpViewFromRegistry("p")
	if !ok || after.Status != mcpStatusCancelled || after.Stop == nil || after.Stop.Class != mcpStopUser || after.ConfirmationID != "" {
		t.Fatalf("registry %+v", after)
	}
}

// A child-review handoff ends the round without a confirmation card. The
// caller must still learn that the pause is resumable; an outcome that only
// says "子任务结果待审阅" leaves it polling a task that never moves on its own.
func TestMCPReviewHandoffExplainsHowToContinue(t *testing.T) {
	const runID = "run-review"
	app := &App{mcpRuns: map[string]*mcpRunRecord{
		"p": {ProjectPath: "p", Status: mcpStatusWaitingReview, RunID: runID, StatusVersion: 4,
			Error: mcpReviewHandoffErrorText, Text: mcpReviewHandoffErrorText},
	}}
	view, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil {
		t.Fatalf("get_task: %v", err)
	}
	if view.Status != mcpStatusWaitingReview {
		t.Fatalf("status %q", view.Status)
	}
	if !strings.Contains(view.Text, mcpReviewContinueHint) {
		t.Fatalf("review text lacks the continue hint: %q", view.Text)
	}
	if !strings.Contains(view.Outcome, mcpReviewContinueHint) {
		t.Fatalf("outcome does not say how to continue: %q", view.Outcome)
	}
	if !strings.Contains(view.Outcome, runID) {
		t.Fatalf("outcome dropped the session id: %q", view.Outcome)
	}

	// The hint is stated once; polling the same task keeps it stable.
	again, err := app.mcpGetTask(context.Background(), "p", "")
	if err != nil {
		t.Fatalf("get_task again: %v", err)
	}
	if strings.Count(again.Text, mcpReviewContinueHint) != 1 {
		t.Fatalf("hint repeated: %q", again.Text)
	}

	// A round that is not waiting for review keeps no hint.
	plain := app.mcpReturnTask(mcpTaskView{ProjectPath: "p", Status: mcpStatusCompleted, RunID: runID, Text: "已完成"})
	if strings.Contains(plain.Text, mcpReviewContinueHint) || strings.Contains(plain.Outcome, mcpReviewContinueHint) {
		t.Fatalf("completed round took the review hint: text=%q outcome=%q", plain.Text, plain.Outcome)
	}

	// Direct outcome path, without a task view from the registry.
	direct := mcpCommandOutcome(mcpTaskView{Status: mcpStatusWaitingReview, RunID: runID, Text: mcpReviewHandoffErrorText})
	if !strings.Contains(direct, mcpReviewContinueHint) || !strings.Contains(direct, runID) {
		t.Fatalf("command outcome lacks the continue hint: %q", direct)
	}
	repeated := mcpCommandOutcome(mcpTaskView{Status: mcpStatusWaitingReview, RunID: runID, Text: mcpReviewHandoffErrorText + "\n\n" + mcpReviewContinueHint})
	if strings.Count(repeated, mcpReviewContinueHint) != 1 {
		t.Fatalf("command outcome repeated the hint: %q", repeated)
	}
}
