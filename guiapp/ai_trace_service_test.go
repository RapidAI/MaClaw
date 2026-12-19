package guiapp

import (
	"strings"
	"testing"
)

func TestAITraceServiceStartAndGetTrace(t *testing.T) {
	svc := NewAITraceService()
	job, run := svc.StartJobRun(TraceJobKindAIAssistant, "Fix auth bug", "desktop", "u1", "/project")
	if job == nil || run == nil {
		t.Fatal("expected job and run")
	}
	if job.JobID == "" || run.RunID == "" {
		t.Fatal("expected IDs to be assigned")
	}
	if run.JobID != job.JobID {
		t.Fatalf("run.JobID = %q, want %q", run.JobID, job.JobID)
	}
	if run.ProjectPath != "/project" {
		t.Fatalf("run.ProjectPath = %q, want /project", run.ProjectPath)
	}

	svc.AppendEvent(run.RunID, TraceEvent{Kind: "request.accepted", Title: "Accepted", Summary: "Accepted user request"})
	svc.AppendEvidence(run.RunID, EvidenceRecord{SourceKind: "ai_event", Category: "result", Summary: "Drafted plan", ContentSnippet: "Plan created"})
	svc.UpdateRun(run.RunID, TraceRunStatusCompleted, "Completed successfully", "")

	view, ok := svc.GetTrace(run.RunID)
	if !ok {
		t.Fatal("expected trace view")
	}
	if view.Status != TraceRunStatusCompleted {
		t.Fatalf("view.Status = %q, want %q", view.Status, TraceRunStatusCompleted)
	}
	if view.EventCount != 1 {
		t.Fatalf("EventCount = %d, want 1", view.EventCount)
	}
	if view.EvidenceCount != 1 {
		t.Fatalf("EvidenceCount = %d, want 1", view.EvidenceCount)
	}
	if len(view.Events) != 1 || len(view.Evidence) != 1 {
		t.Fatalf("unexpected trace lengths: events=%d evidence=%d", len(view.Events), len(view.Evidence))
	}
}

func TestAITraceServiceSanitizesRolePrefixStoredText(t *testing.T) {
	svc := NewAITraceService()
	_, run := svc.StartJobRun(TraceJobKindAIAssistant, "Browser leak", "desktop", "u1", "/project")

	svc.AppendEvent(run.RunID, TraceEvent{
		Kind:    "tool.executed",
		Title:   "Visible title\nBrowser: SECRET_EVENT_TITLE",
		Summary: "Visible summary\nBrowser: SECRET_EVENT_SUMMARY",
	})
	svc.AppendEvidence(run.RunID, EvidenceRecord{
		SourceKind:     "browser_output",
		Summary:        "Visible evidence\nBrowser: SECRET_EVIDENCE_SUMMARY",
		ContentSnippet: "Browser: SECRET_EVIDENCE_SNIPPET",
	})

	view, ok := svc.GetTrace(run.RunID)
	if !ok {
		t.Fatal("expected trace view")
	}
	serialized := view.Events[0].Title + "\n" + view.Events[0].Summary + "\n" + view.Evidence[0].Summary + "\n" + view.Evidence[0].ContentSnippet
	if strings.Contains(serialized, "Browser:") || strings.Contains(serialized, "SECRET_") {
		t.Fatalf("trace stored role-prefix content: %q", serialized)
	}
	if view.Events[0].Summary != "Visible summary" || view.Evidence[0].Summary != "Visible evidence" || view.Evidence[0].ContentSnippet != "" {
		t.Fatalf("unexpected sanitized trace fields: event=%q evidence=%q snippet=%q", view.Events[0].Summary, view.Evidence[0].Summary, view.Evidence[0].ContentSnippet)
	}
}

func TestAITraceServiceReplaceRunSanitizesRolePrefixStoredText(t *testing.T) {
	svc := NewAITraceService()
	_, run := svc.StartJobRun(TraceJobKindAIAssistant, "Browser replace", "desktop", "u1", "/project")

	svc.ReplaceRun(run.RunID, []TraceEvent{{Kind: "browser", Title: "Browser: SECRET_REPLACE_EVENT", Summary: "ok\nTool: SECRET_REPLACE_SUMMARY"}}, []EvidenceRecord{{SourceKind: "browser_output", Summary: "Browser: SECRET_REPLACE_EVIDENCE", ContentSnippet: "ok\nBrowser: SECRET_REPLACE_SNIPPET"}})

	view, ok := svc.GetTrace(run.RunID)
	if !ok {
		t.Fatal("expected trace view")
	}
	serialized := view.Events[0].Title + "\n" + view.Events[0].Summary + "\n" + view.Evidence[0].Summary + "\n" + view.Evidence[0].ContentSnippet
	if strings.Contains(serialized, "Browser:") || strings.Contains(serialized, "Tool:") || strings.Contains(serialized, "SECRET_") {
		t.Fatalf("replace stored role-prefix content: %q", serialized)
	}
}

func TestAITraceServiceRecallEvidencePrefersProjectAndMatches(t *testing.T) {
	svc := NewAITraceService()
	_, run1 := svc.StartJobRun(TraceJobKindRemoteSession, "Backend task", "remote", "u1", "/project-a")
	_, run2 := svc.StartJobRun(TraceJobKindRemoteSession, "Other task", "remote", "u1", "/project-b")

	svc.AppendEvidence(run1.RunID, EvidenceRecord{
		SourceKind:     "remote_event",
		Category:       "error",
		Summary:        "database migration failed",
		ContentSnippet: "migration failed because column user_id already exists",
		ProjectPath:    "/project-a",
	})
	svc.AppendEvidence(run2.RunID, EvidenceRecord{
		SourceKind:     "remote_event",
		Category:       "result",
		Summary:        "frontend lint passed",
		ContentSnippet: "all checks passed",
		ProjectPath:    "/project-b",
	})

	results := svc.RecallEvidence("/project-a", "migration failed", 3)
	if len(results) == 0 {
		t.Fatal("expected evidence results")
	}
	if results[0].ProjectPath != "/project-a" {
		t.Fatalf("top result ProjectPath = %q, want /project-a", results[0].ProjectPath)
	}
	if results[0].Category != "error" {
		t.Fatalf("top result Category = %q, want error", results[0].Category)
	}
}

func TestAITraceServiceLinkRunsDedupes(t *testing.T) {
	svc := NewAITraceService()
	_, parent := svc.StartJobRun(TraceJobKindAIAssistant, "Ask AI", "desktop", "u1", "/project")
	_, child := svc.StartJobRun(TraceJobKindRemoteSession, "Remote session", "remote", "u1", "/project")

	svc.LinkRuns(parent.RunID, child.RunID)
	svc.LinkRuns(parent.RunID, child.RunID)
	view, ok := svc.GetTrace(parent.RunID)
	if !ok {
		t.Fatal("expected trace")
	}
	if len(view.LinkedRunIDs) != 1 {
		t.Fatalf("LinkedRunIDs len = %d, want 1", len(view.LinkedRunIDs))
	}
	if view.LinkedRunIDs[0] != child.RunID {
		t.Fatalf("linked run = %q, want %q", view.LinkedRunIDs[0], child.RunID)
	}
}

func TestAITraceServiceBuildsTrialReflectSummary(t *testing.T) {
	svc := NewAITraceService()
	_, run := svc.StartJobRun(TraceJobKindAIAssistant, "Trial reflect", "desktop", "u1", "/project")

	svc.AppendEvent(run.RunID, TraceEvent{
		Kind:    "trial.observed",
		Title:   "Trial outcome",
		Summary: "command=npm test",
		ToolOutcomes: []TraceToolObservation{{
			ToolName: "bash",
			Outcome:  toolOutcomeFailed.String(),
		}},
	})
	svc.AppendEvent(run.RunID, TraceEvent{
		Kind:    "trial.observed",
		Title:   "Trial outcome",
		Summary: "command=npm test",
		ToolOutcomes: []TraceToolObservation{{
			ToolName: "bash",
			Outcome:  toolOutcomeSucceeded.String(),
		}},
	})
	svc.AppendEvidence(run.RunID, EvidenceRecord{SourceKind: "adaptive_retry", Category: "args", Summary: "retry decision", ContentSnippet: "invalid parameter"})
	svc.AppendEvidence(run.RunID, EvidenceRecord{SourceKind: "trial_reflect", Category: "repeat_guard", Summary: "avoid repeating failed actions", ContentSnippet: "bash"})
	svc.UpdateRun(run.RunID, TraceRunStatusCompleted, "success after retry", "")

	view, ok := svc.GetTrace(run.RunID)
	if !ok {
		t.Fatal("expected trace view")
	}
	if view.TrialReflectSummary == nil {
		t.Fatal("expected trial reflect summary")
	}
	if view.TrialReflectSummary.AttemptCount != 2 {
		t.Fatalf("AttemptCount = %d, want 2", view.TrialReflectSummary.AttemptCount)
	}
	if view.TrialReflectSummary.FailureCount != 1 {
		t.Fatalf("FailureCount = %d, want 1", view.TrialReflectSummary.FailureCount)
	}
	if !view.TrialReflectSummary.Recovered {
		t.Fatal("expected Recovered = true")
	}
	if view.TrialReflectSummary.FinalOutcome != "recovered_success" {
		t.Fatalf("FinalOutcome = %q, want recovered_success", view.TrialReflectSummary.FinalOutcome)
	}
	if len(view.TrialReflectSummary.AttemptedTools) == 0 || view.TrialReflectSummary.AttemptedTools[0] != "bash" {
		t.Fatalf("AttemptedTools = %#v, want bash", view.TrialReflectSummary.AttemptedTools)
	}
	if len(view.TrialReflectSummary.FailureCategories) == 0 || view.TrialReflectSummary.FailureCategories[0] != "args" {
		t.Fatalf("FailureCategories = %#v, want args", view.TrialReflectSummary.FailureCategories)
	}
	if !view.TrialReflectSummary.RepeatGuard {
		t.Fatal("expected RepeatGuard = true")
	}
	if !strings.Contains(view.TrialReflectSummary.StrategyNote, "repeat guard") {
		t.Fatalf("StrategyNote = %q, want repeat guard mention", view.TrialReflectSummary.StrategyNote)
	}
}

func TestAITraceServiceRecallEvidencePrefersTrialReflectSummaryForRecoveryQueries(t *testing.T) {
	svc := NewAITraceService()
	_, run := svc.StartJobRun(TraceJobKindAIAssistant, "Recovery trace", "desktop", "u1", "/project")

	svc.AppendEvidence(run.RunID, EvidenceRecord{
		SourceKind:     "adaptive_retry",
		Category:       "args",
		Summary:        "retry decision",
		ContentSnippet: "invalid parameter",
		ProjectPath:    "/project",
		CreatedAt:      1,
	})
	svc.AppendEvidence(run.RunID, EvidenceRecord{
		SourceKind:     "trial_reflect",
		Category:       "repeat_guard",
		Summary:        "avoid repeating failed actions",
		ContentSnippet: "bash",
		ProjectPath:    "/project",
		CreatedAt:      2,
	})
	svc.AppendEvidence(run.RunID, EvidenceRecord{
		SourceKind:     "trial_reflect_summary",
		Category:       "decision",
		Summary:        "trial-reflect summary",
		ContentSnippet: "tools=bash; failures=1; categories=args; repeat guard avoided duplicate failed actions; recovered after failure",
		ProjectPath:    "/project",
		CreatedAt:      3,
	})

	results := svc.RecallEvidence("/project", "how did it recover after failure", 3)
	if len(results) == 0 {
		t.Fatal("expected evidence results")
	}
	if results[0].SourceKind != "trial_reflect_summary" {
		t.Fatalf("top result SourceKind = %q, want trial_reflect_summary", results[0].SourceKind)
	}
	if !strings.Contains(results[0].ContentSnippet, "recovered after failure") {
		t.Fatalf("top result ContentSnippet = %q, want recovery detail", results[0].ContentSnippet)
	}
}

func TestAITraceServiceRecallEvidenceCombinesProjectSummaryAndRecency(t *testing.T) {
	svc := NewAITraceService()
	_, projectRun := svc.StartJobRun(TraceJobKindAIAssistant, "Project trace", "desktop", "u1", "/project-a")
	_, otherRun := svc.StartJobRun(TraceJobKindAIAssistant, "Other trace", "desktop", "u1", "/project-b")

	svc.AppendEvidence(projectRun.RunID, EvidenceRecord{
		SourceKind:     "adaptive_retry",
		Category:       "args",
		Summary:        "retry decision",
		ContentSnippet: "recovered after failure by fixing args",
		ProjectPath:    "/project-a",
		CreatedAt:      10,
	})
	svc.AppendEvidence(projectRun.RunID, EvidenceRecord{
		SourceKind:     "trial_reflect_summary",
		Category:       "decision",
		Summary:        "trial-reflect summary",
		ContentSnippet: "older recovery summary with repeat guard and recovered after failure",
		ProjectPath:    "/project-a",
		CreatedAt:      20,
	})
	svc.AppendEvidence(projectRun.RunID, EvidenceRecord{
		SourceKind:     "trial_reflect_summary",
		Category:       "decision",
		Summary:        "trial-reflect summary",
		ContentSnippet: "newest recovery summary with repeat guard and recovered after failure",
		ProjectPath:    "/project-a",
		CreatedAt:      30,
	})
	svc.AppendEvidence(otherRun.RunID, EvidenceRecord{
		SourceKind:     "trial_reflect_summary",
		Category:       "decision",
		Summary:        "trial-reflect summary",
		ContentSnippet: "other project recovery summary with recovered after failure",
		ProjectPath:    "/project-b",
		CreatedAt:      100,
	})

	results := svc.RecallEvidence("/project-a", "recovered after failure repeat guard summary", 4)
	if len(results) < 3 {
		t.Fatalf("len(results) = %d, want at least 3", len(results))
	}
	if results[0].ProjectPath != "/project-a" {
		t.Fatalf("top result ProjectPath = %q, want /project-a", results[0].ProjectPath)
	}
	if results[0].SourceKind != "trial_reflect_summary" {
		t.Fatalf("top result SourceKind = %q, want trial_reflect_summary", results[0].SourceKind)
	}
	if results[0].CreatedAt != 30 {
		t.Fatalf("top result CreatedAt = %d, want 30", results[0].CreatedAt)
	}
	if results[1].ProjectPath != "/project-a" {
		t.Fatalf("second result ProjectPath = %q, want /project-a", results[1].ProjectPath)
	}
	if results[1].SourceKind != "trial_reflect_summary" {
		t.Fatalf("second result SourceKind = %q, want trial_reflect_summary", results[1].SourceKind)
	}
	if results[1].CreatedAt != 20 {
		t.Fatalf("second result CreatedAt = %d, want 20", results[1].CreatedAt)
	}
	for i := 0; i < 3 && i < len(results); i++ {
		if results[i].ProjectPath != "/project-a" {
			t.Fatalf("result[%d] ProjectPath = %q, want /project-a in top three", i, results[i].ProjectPath)
		}
	}
}

func TestAITraceServiceEvictsOldestTerminalRunsOverRetentionLimit(t *testing.T) {
	svc := NewAITraceService()
	total := traceRunRetentionLimit + 24
	firstRunID := ""
	lastRunID := ""
	for i := 0; i < total; i++ {
		_, run := svc.StartJobRun(TraceJobKindAIAssistant, "Turn", "desktop", "u1", "/project")
		svc.mu.Lock()
		if live := svc.runs[run.RunID]; live != nil {
			live.StartedAt = int64(i + 1)
		}
		svc.mu.Unlock()
		svc.AppendEvent(run.RunID, TraceEvent{Kind: "tool.executed", Title: "Ran tool", Summary: "migration failed"})
		svc.AppendEvidence(run.RunID, EvidenceRecord{SourceKind: "ai_event", Category: "error", Summary: "migration failed"})
		svc.UpdateRun(run.RunID, TraceRunStatusCompleted, "done", "")
		if i == 0 {
			firstRunID = run.RunID
		}
		lastRunID = run.RunID
	}

	svc.mu.RLock()
	runs := len(svc.runs)
	jobs := len(svc.jobs)
	events := len(svc.events)
	evidence := len(svc.evidence)
	svc.mu.RUnlock()
	if runs > traceRunRetentionLimit || jobs > traceRunRetentionLimit || events > traceRunRetentionLimit || evidence > traceRunRetentionLimit {
		t.Fatalf("trace service retained too much: runs=%d jobs=%d events=%d evidence=%d limit=%d", runs, jobs, events, evidence, traceRunRetentionLimit)
	}
	if _, ok := svc.GetTrace(firstRunID); ok {
		t.Fatal("oldest terminal run was not evicted")
	}
	if _, ok := svc.GetTrace(lastRunID); !ok {
		t.Fatal("newest run should stay retained")
	}
	if got := len(svc.RecallEvidence("/project", "migration failed", 10)); got == 0 {
		t.Fatal("retained runs should still provide recall evidence")
	}
}

func TestAITraceServiceKeepsActiveRunsWhenPruning(t *testing.T) {
	svc := NewAITraceService()
	runIDs := make([]string, 0, traceRunRetentionLimit+1)
	for i := 0; i < traceRunRetentionLimit; i++ {
		_, run := svc.StartJobRun(TraceJobKindAIAssistant, "Active", "desktop", "u1", "/project")
		svc.mu.Lock()
		if live := svc.runs[run.RunID]; live != nil {
			live.StartedAt = int64(i + 1)
		}
		svc.mu.Unlock()
		runIDs = append(runIDs, run.RunID)
	}
	_, newestActive := svc.StartJobRun(TraceJobKindAIAssistant, "Active extra", "desktop", "u1", "/project")
	svc.mu.RLock()
	activeRuns := len(svc.runs)
	svc.mu.RUnlock()
	if activeRuns != traceRunRetentionLimit+1 {
		t.Fatalf("active runs = %d, want %d; active runs must not be evicted", activeRuns, traceRunRetentionLimit+1)
	}
	for _, id := range runIDs {
		if svc.MustGetRun(id) == nil {
			t.Fatalf("active run %s was evicted", id)
		}
	}

	// Finishing one run makes it the only terminal candidate; the cap trims it
	// before touching any still-active run.
	svc.UpdateRun(runIDs[0], TraceRunStatusCompleted, "done", "")
	if svc.MustGetRun(runIDs[0]) != nil {
		t.Fatal("oldest terminal run should be evicted once over the cap")
	}
	for _, id := range runIDs[1:] {
		if svc.MustGetRun(id) == nil {
			t.Fatalf("active run %s was evicted", id)
		}
	}
	if svc.MustGetRun(newestActive.RunID) == nil {
		t.Fatal("newest active run was evicted")
	}
}

func TestGenerateIDIsUniqueForRapidCalls(t *testing.T) {
	seen := make(map[string]struct{}, 512)
	for i := 0; i < 512; i++ {
		id := generateID()
		if _, ok := seen[id]; ok {
			t.Fatalf("duplicate generated id %q at call %d", id, i)
		}
		seen[id] = struct{}{}
	}
}

func TestAITraceServiceReplaceRunKeepsNewestWindow(t *testing.T) {
	svc := NewAITraceService()
	_, run := svc.StartJobRun(TraceJobKindBrowserSession, "Browser replace", "browser", "", "")

	events := make([]TraceEvent, 0, traceEventLimit+40)
	for i := 0; i < traceEventLimit+40; i++ {
		events = append(events, TraceEvent{Kind: "browser", Title: "event"})
	}
	evidence := make([]EvidenceRecord, 0, traceEvidenceLimit+30)
	for i := 0; i < traceEvidenceLimit+30; i++ {
		evidence = append(evidence, EvidenceRecord{SourceKind: "browser_output", Summary: "evidence-" + strings.Repeat("y", i%3)})
	}

	svc.ReplaceRun(run.RunID, events, evidence)

	view, ok := svc.GetTrace(run.RunID)
	if !ok {
		t.Fatal("expected trace view")
	}
	if len(view.Events) != traceEventLimit || view.EventCount != traceEventLimit {
		t.Fatalf("events = %d (count %d), want %d", len(view.Events), view.EventCount, traceEventLimit)
	}
	if len(view.Evidence) != traceEvidenceLimit || view.EvidenceCount != traceEvidenceLimit {
		t.Fatalf("evidence = %d (count %d), want %d", len(view.Evidence), view.EvidenceCount, traceEvidenceLimit)
	}
}

func TestAITraceServiceReplaceRunKeepsTailEntries(t *testing.T) {
	svc := NewAITraceService()
	_, run := svc.StartJobRun(TraceJobKindBrowserSession, "Browser replace order", "browser", "", "")

	events := make([]TraceEvent, 0, traceEventLimit+1)
	for i := 0; i < traceEventLimit+1; i++ {
		events = append(events, TraceEvent{Kind: "browser", Title: "evt-" + strings.Repeat("x", i+1)})
	}
	svc.ReplaceRun(run.RunID, events, nil)

	view, _ := svc.GetTrace(run.RunID)
	if len(view.Events) != traceEventLimit {
		t.Fatalf("events = %d, want %d", len(view.Events), traceEventLimit)
	}
	lastWant := events[len(events)-1].Title
	if view.Events[len(view.Events)-1].Title != lastWant {
		t.Fatalf("last event = %q, want newest %q", view.Events[len(view.Events)-1].Title, lastWant)
	}
}
