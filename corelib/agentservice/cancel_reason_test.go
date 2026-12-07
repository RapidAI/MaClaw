package agentservice

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// cancelExecutor holds a run open until the test releases it, so a stop has
// a live run to stop.
type cancelExecutor struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func (e *cancelExecutor) DescribeCapabilities(context.Context, ExecuteRequest) (*AgentCapabilities, error) {
	return &AgentCapabilities{Executor: "cancel"}, nil
}

func (e *cancelExecutor) Execute(ctx context.Context, _ ExecuteRequest) (*ExecuteResult, error) {
	e.once.Do(func() { close(e.started) })
	select {
	case <-e.release:
		return &ExecuteResult{Content: "做完了。", OutputType: "text/plain"}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A stop that says why keeps the reason on the run, on the audit trail and
// on the terminal event. "run cancelled" alone leaves the reader with nothing
// to act on — that is how Bot 2's cancelled run reached nobody (2026-12-07).
func TestCancelRunWithReasonKeepsTheReason(t *testing.T) {
	exec := &cancelExecutor{release: make(chan struct{}), started: make(chan struct{})}
	svc, p, instanceID, sessionID := newPartialResultFixture(t, exec)
	defer close(exec.release)
	go func() {
		_, _, _ = svc.PostMessage(context.Background(), p, instanceID, sessionID, PostMessageInput{Content: "go"})
	}()
	select {
	case <-exec.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the run never started")
	}
	var runID string
	for i := 0; i < 300 && runID == ""; i++ {
		runs, err := svc.store.ListRuns(p.TenantID, p.UserID, instanceID)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) > 0 {
			runID = runs[0].ID
			continue
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatal("the run was never recorded")
	}
	run, err := svc.CancelRunWithReason(context.Background(), p, instanceID, runID, "用户要求停止这轮任务")
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != RunStatusCancelled {
		t.Fatalf("status = %q, want cancelled", run.Status)
	}
	if !strings.Contains(run.Error, "用户要求停止这轮任务") {
		t.Fatalf("run.Error = %q, want the reason", run.Error)
	}
	audits, err := svc.ListAuditEvents(context.Background(), ListAuditEventsInput{
		TenantID: p.TenantID, UserID: p.UserID, ResourceID: run.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range audits {
		if a.Action == "run.cancel_requested" && strings.Contains(a.Metadata["reason"], "用户要求停止这轮任务") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the audit trail lost the reason: %#v", audits)
	}
}

// A stop with nothing to say about it keeps the old wording. The reason is
// optional, and a client that sends none must not be answered with noise.
func TestCancelRunWithoutAReasonKeepsTheBareWording(t *testing.T) {
	exec := &cancelExecutor{release: make(chan struct{}), started: make(chan struct{})}
	svc, p, instanceID, sessionID := newPartialResultFixture(t, exec)
	defer close(exec.release)
	go func() {
		_, _, _ = svc.PostMessage(context.Background(), p, instanceID, sessionID, PostMessageInput{Content: "go"})
	}()
	select {
	case <-exec.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the run never started")
	}
	var runID string
	for i := 0; i < 300 && runID == ""; i++ {
		runs, err := svc.store.ListRuns(p.TenantID, p.UserID, instanceID)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) > 0 {
			runID = runs[0].ID
			continue
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatal("the run was never recorded")
	}
	run, err := svc.CancelRun(context.Background(), p, instanceID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Error != "run cancelled" {
		t.Fatalf("run.Error = %q, want the bare wording", run.Error)
	}
}
