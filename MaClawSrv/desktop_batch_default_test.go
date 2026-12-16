package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func TestBatchDefaultRefusesSecondSingle(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_batch_def_1"}
	desktopRunFor(scope) // init
	_ = desktopBatchDefaultCheck(context.Background(), scope, "click")
	desktopRecordBatchDefault(scope, "click", "ok", nil)
	err := desktopBatchDefaultCheck(context.Background(), scope, "type")
	if err == nil || !strings.Contains(err.Error(), "batch default") {
		t.Fatalf("want batch default refuse, got %v", err)
	}
	// Inside a plan, singles are fine.
	ctx := context.WithValue(context.Background(), desktopInsideBatchKey{}, true)
	if err := desktopBatchDefaultCheck(ctx, scope, "type"); err != nil {
		t.Fatalf("inside batch: %v", err)
	}
	// After batch started, singles are fine again (fix a failed step).
	desktopMarkBatchStarted(scope)
	if err := desktopBatchDefaultCheck(context.Background(), scope, "type"); err != nil {
		t.Fatalf("after batch: %v", err)
	}
}

func TestBatchDefaultAllowsFirstSingleAndProbe(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_batch_def_2"}
	if err := desktopBatchDefaultCheck(context.Background(), scope, "probe"); err != nil {
		t.Fatal(err)
	}
	if err := desktopBatchDefaultCheck(context.Background(), scope, "rich_fill"); err != nil {
		t.Fatal(err)
	}
}

func TestBatchDefaultScriptsFreeAndPerPage(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_batch_def_3"}
	desktopRunFor(scope)
	for i := 0; i < 3; i++ {
		if err := desktopBatchDefaultCheck(context.Background(), scope, "script"); err != nil {
			t.Fatalf("script %d refused: %v", i, err)
		}
		desktopRecordBatchDefault(scope, "script", "ok", nil)
	}
	desktopRecordBatchDefault(scope, "click", "ok", nil)
	desktopRecordBatchDefault(scope, "navigate", "ok", nil)
	if err := desktopBatchDefaultCheck(context.Background(), scope, "click"); err != nil {
		t.Fatalf("new page should get a fresh single: %v", err)
	}
}

// A step skipped because the person held the desktop changed nothing on the
// page and must not consume the page's single-mutation budget (run_e93).
func TestBatchDefaultIgnoresStepThatDidNotRun(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_batch_def_skipped"}
	desktopRunFor(scope)
	desktopRecordBatchDefault(scope, "type", desktopResumeNote, nil)
	if err := desktopBatchDefaultCheck(context.Background(), scope, "type"); err != nil {
		t.Fatalf("skipped type spent the single budget: %v", err)
	}
	desktopRecordBatchDefault(scope, "type", "typed", nil)
	if err := desktopBatchDefaultCheck(context.Background(), scope, "type"); err == nil {
		t.Fatal("a real type did not spend the single budget")
	}
}

func TestDesktopScriptErrIsNavigation(t *testing.T) {
	if !desktopScriptErrIsNavigation(errors.New("cdp error -32000: Inspected target navigated or closed")) {
		t.Fatal("want navigation")
	}
	if desktopScriptErrIsNavigation(errors.New("TypeError: x is null")) {
		t.Fatal("not navigation")
	}
}
