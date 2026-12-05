package guiapp

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
)

func TestCodingSessionChildrenFromStoreEnumeratesLedgerChildren(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	now := time.Now().UTC()
	if _, err := store.CreateTask(codingruntime.Task{TaskID: "parent-1", ProjectRef: "repo", Mode: "local", PolicyDigest: "parent-policy", Status: codingruntime.TaskQueued, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	policy := codingruntime.PolicySnapshot{Digest: "child-policy", ProjectRoot: "repo", Mode: "local", ReadOnly: true}
	attempt, err := store.StartAttempt("parent-1", "owner", time.Minute, policy, now)
	if err != nil {
		t.Fatalf("start parent attempt: %v", err)
	}
	service := codingruntime.ChildTaskService{Store: store}
	handles, err := service.AdmitReadOnlyChildren(attempt.AttemptID, "owner", []codingruntime.ChildTaskSpec{
		{Name: "explorer", RequestedWork: "map auth flow", ProjectRef: "repo", Mode: "local"},
		{Name: "reviewer", RequestedWork: "review handlers", ProjectRef: "repo", Mode: "local"},
	}, policy)
	if err != nil {
		t.Fatalf("admit children: %v", err)
	}

	// The first child starts and completes with a durable bounded result.
	childNow := now.Add(time.Minute)
	childAttempt, err := store.StartAttempt(handles[0].TaskID, "gui:child", time.Minute, policy, childNow)
	if err != nil {
		t.Fatalf("start child attempt: %v", err)
	}
	if _, err := store.FinishAttempt(childAttempt.AttemptID, "gui:child", codingruntime.FinishInput{
		Status:          codingruntime.TaskCompleted,
		ExpectedVersion: childAttempt.Version,
		EvidenceDigest:  "digest-1",
	}, childNow.Add(time.Second)); err != nil {
		t.Fatalf("finish child attempt: %v", err)
	}
	if _, err := service.CompleteChildTask(handles[0].TaskID, codingruntime.ChildTaskResult{
		AttemptID: childAttempt.AttemptID,
		Status:    codingruntime.TaskCompleted,
		Summary:   "auth map: 3 handlers",
	}); err != nil {
		t.Fatalf("complete child: %v", err)
	}

	views := codingSessionChildrenFromStore(store, "parent-1")
	if len(views) != 2 {
		t.Fatalf("expected 2 children, got %d", len(views))
	}
	if views[0].ChildTaskID != handles[0].TaskID || views[1].ChildTaskID != handles[1].TaskID {
		t.Fatalf("unexpected child ids: %+v", views)
	}
	if views[0].Status != "completed" {
		t.Fatalf("first child status = %q", views[0].Status)
	}
	if views[0].Work != "map auth flow" {
		t.Fatalf("work = %q", views[0].Work)
	}
	if views[0].Summary != "auth map: 3 handlers" {
		t.Fatalf("summary = %q", views[0].Summary)
	}
	if views[0].StartedAt == "" || views[0].FinishedAt == "" {
		t.Fatalf("elapsed timestamps missing: %+v", views[0])
	}
	if views[1].Status != "admitted" {
		t.Fatalf("queued child status = %q", views[1].Status)
	}
	if views[1].StartedAt != "" || views[1].FinishedAt != "" {
		t.Fatalf("queued child must carry no elapsed timestamps: %+v", views[1])
	}
	if views[1].Work != "review handlers" {
		t.Fatalf("second child work = %q", views[1].Work)
	}

	if got := codingSessionChildrenFromStore(store, "missing-parent"); got != nil {
		t.Fatalf("unknown parent must return nil, got %+v", got)
	}
	if got := codingSessionChildrenFromStore(nil, "parent-1"); got != nil {
		t.Fatalf("nil store must return nil, got %+v", got)
	}
}
