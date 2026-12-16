package guiapp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resetBubaoPendingForTest(t *testing.T) {
	t.Helper()
	bubaoOpsPendingStore.Lock()
	oldOps := bubaoOpsPendingStore.items
	bubaoOpsPendingStore.items = map[string]*bubaoOpsPendingProposal{}
	bubaoOpsPendingStore.Unlock()
	bubaoWatch.Lock()
	oldTasks := bubaoWatch.state.tasks
	bubaoWatch.state.tasks = map[string]*bubaoWatchEntry{}
	bubaoWatch.Unlock()
	t.Cleanup(func() {
		bubaoOpsPendingStore.Lock()
		bubaoOpsPendingStore.items = oldOps
		bubaoOpsPendingStore.Unlock()
		bubaoWatch.Lock()
		bubaoWatch.state.tasks = oldTasks
		bubaoWatch.Unlock()
	})
}

func watchPendingTestTask(path, name string, view mcpTaskView) {
	bubaoWatchTask(path, name)
	view.ProjectPath = path
	view.Name = name
	bubaoWatchNoteView(path, view)
}

func TestBubaoPendingActionsAggregatesTaskAndOps(t *testing.T) {
	resetBubaoPendingForTest(t)
	root := t.TempDir()

	autoPlan := filepath.Join(root, "auto-plan")
	watchPendingTestTask(autoPlan, "自动批的计划", mcpTaskView{
		Status:           mcpStatusNeedsConfirmation,
		ConfirmationKind: mcpConfirmKindPlan,
		ConfirmationID:   "cf-plan",
		Commands:         []string{bubaoLocalPlanApproveCommand},
	})

	reviewPlan := filepath.Join(root, "review-plan")
	watchPendingTestTask(reviewPlan, "等你评审的计划", mcpTaskView{
		Status:           mcpStatusNeedsConfirmation,
		ConfirmationKind: mcpConfirmKindPlanReview,
		ConfirmationID:   "cf-review",
		Text:             "请先评审这份计划",
		StatusVersion:    7,
	})

	waitingReview := filepath.Join(root, "waiting-review")
	watchPendingTestTask(waitingReview, "等你看结果", mcpTaskView{
		Status: mcpStatusWaitingReview,
		Text:   "子任务结果待审阅\n第二行",
	})

	runningScope := filepath.Join(root, "running-scope")
	watchPendingTestTask(runningScope, "跑着要授权", mcpTaskView{
		Status:           mcpStatusRunning,
		ConfirmationKind: "scope",
		ConfirmationID:   "cf-scope",
		RunID:            "run-1",
		Text:             "需要你授权访问目录",
	})

	blocked := filepath.Join(root, "blocked")
	watchPendingTestTask(blocked, "状态不明", mcpTaskView{
		Status:    mcpStatusBlockedUnknown,
		StatusRaw: "weird_state",
	})

	opsToken := bubaoOpsStorePending([]BubaoOpsStep{{
		Action:      "config.patch",
		Description: "改密钥配置",
		Fields:      map[string]interface{}{"api_key": "sk-secret"},
	}}, "要改密钥才能继续")

	items := (&App{}).BubaoPendingActions()
	if len(items) != 4 {
		t.Fatalf("pending items = %d (%+v), want 4", len(items), items)
	}
	byName := map[string]BubaoPendingItem{}
	for _, item := range items {
		if item.Name != "" {
			byName[item.Name] = item
		}
	}
	if _, ok := byName["自动批的计划"]; ok {
		t.Fatal("auto-approvable plan gate must not be listed")
	}
	if _, ok := byName["状态不明"]; ok {
		t.Fatal("blocked_unknown must not be treated as waiting for a person")
	}
	review, ok := byName["等你评审的计划"]
	if !ok {
		t.Fatalf("plan_review missing: %+v", items)
	}
	if review.Kind != "task" || review.ConfirmationKind != mcpConfirmKindPlanReview || review.Version != 7 {
		t.Fatalf("review item = %+v", review)
	}
	if review.ReasonText != "请先评审这份计划" {
		t.Fatalf("review reason = %q", review.ReasonText)
	}
	waiting, ok := byName["等你看结果"]
	if !ok {
		t.Fatalf("waiting_review missing: %+v", items)
	}
	if waiting.ConfirmationKind != "" || waiting.ConfirmationID != "" || !strings.Contains(waiting.ReasonText, "子任务结果待审阅") {
		t.Fatalf("waiting_review item = %+v", waiting)
	}
	running, ok := byName["跑着要授权"]
	if !ok {
		t.Fatalf("running scope confirmation missing: %+v", items)
	}
	if !running.CanSteer || running.RunID != "run-1" || running.ConfirmationKind != "scope" {
		t.Fatalf("running item = %+v", running)
	}

	var opsItem *BubaoPendingItem
	for i := range items {
		if items[i].Kind == "ops" {
			opsItem = &items[i]
			break
		}
	}
	if opsItem == nil {
		t.Fatalf("ops pending item missing: %+v", items)
	}
	if opsItem.Token != opsToken || opsItem.Title == "" || opsItem.ExpiresAt == "" {
		t.Fatalf("ops item = %+v", opsItem)
	}
	raw, err := json.Marshal(opsItem)
	if err != nil {
		t.Fatalf("marshal ops item: %v", err)
	}
	if strings.Contains(string(raw), "sk-secret") {
		t.Fatalf("ops pending item leaked secret: %s", raw)
	}

	// Listing is read-only: a second read still sees the same valid proposal.
	again := (&App{}).BubaoPendingActions()
	opsCount := 0
	for _, item := range again {
		if item.Kind == "ops" {
			opsCount++
			if item.Token != opsToken {
				t.Fatalf("pending token changed on read: %q != %q", item.Token, opsToken)
			}
		}
	}
	if opsCount != 1 {
		t.Fatalf("ops pending count after read = %d, want 1 (must not consume)", opsCount)
	}
}

func TestBubaoOpsListPendingDropsExpiredWithoutConsumingValid(t *testing.T) {
	resetBubaoPendingForTest(t)
	validToken := bubaoOpsStorePending([]BubaoOpsStep{{Action: "task.delete", ID: "p1"}}, "删除吗")
	expired := &bubaoOpsPendingProposal{
		token:     "ops-expired",
		actions:   []BubaoOpsStep{{Action: "task.delete", ID: "old"}},
		reply:     "旧的",
		createdAt: time.Now().Add(-2 * bubaoOpsPendingTTL),
	}
	bubaoOpsPendingStore.Lock()
	bubaoOpsPendingStore.items["ops-expired"] = expired
	bubaoOpsPendingStore.Unlock()

	list := bubaoOpsListPending()
	if len(list) != 1 || list[0].token != validToken {
		t.Fatalf("pending list = %+v, want only %q", list, validToken)
	}
	bubaoOpsPendingStore.Lock()
	_, expiredStillThere := bubaoOpsPendingStore.items["ops-expired"]
	_, validStillThere := bubaoOpsPendingStore.items[validToken]
	bubaoOpsPendingStore.Unlock()
	if expiredStillThere {
		t.Fatal("expired proposal was not cleaned up on list")
	}
	if !validStillThere {
		t.Fatal("valid proposal was consumed by list")
	}
}
