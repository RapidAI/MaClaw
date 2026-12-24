package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTempBubaoLineApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	app := &App{testHomeDir: dir}
	t.Cleanup(func() {
		if app.bubaoLineDB != nil && app.bubaoLineDB.db != nil {
			_ = app.bubaoLineDB.db.Close()
		}
	})
	return app
}

func TestBubaoLineDepsCycleDetectionAndAutoUnlock(t *testing.T) {
	app := newTempBubaoLineApp(t)
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "Q4 联合交付"})
	if err != nil {
		t.Fatalf("BubaoLineCreate: %v", err)
	}

	taskA := "C:/tasks/task-a"
	taskB := "C:/tasks/task-b"
	taskC := "C:/tasks/task-c"

	// B 依赖 A，C 依赖 A 与 B
	if _, err := app.BubaoLineSetDeps(line.ID, taskB, []string{taskA}); err != nil {
		t.Fatalf("set dep B->A: %v", err)
	}
	if _, err := app.BubaoLineSetDeps(line.ID, taskC, []string{taskA, taskB}); err != nil {
		t.Fatalf("set dep C->A,B: %v", err)
	}

	// 尝试制造环 A -> C，必须拒绝
	if _, err := app.BubaoLineSetDeps(line.ID, taskA, []string{taskC}); err == nil {
		t.Fatal("expected cycle error for A->C->B->A")
	}

	// 登记 A 的产物文件（带 digest & rev）
	artFile := filepath.Join(t.TempDir(), "outline.md")
	if err := os.WriteFile(artFile, []byte("v1 outline"), 0o600); err != nil {
		t.Fatal(err)
	}
	art1, err := app.BubaoLineRegisterArtifact(line.ID, taskA, artFile, "artifact")
	if err != nil || art1.Rev != 1 {
		t.Fatalf("register v1 artifact failed: art=%+v err=%v", art1, err)
	}

	// 敏感文件必须被安全护栏拦截
	if _, err := app.BubaoLineRegisterArtifact(line.ID, taskA, "C:/Users/me/.ssh/id_rsa", "artifact"); err == nil {
		t.Fatal("expected sensitive file to be blocked")
	}

	// A 完成 → 自动解锁 B（C 还要等 B）
	resA, err := app.BubaoLineOnUpstreamSettled(taskA, mcpStatusCompleted)
	if err != nil {
		t.Fatalf("settle A: %v", err)
	}
	if len(resA.UnlockedTasks) != 1 || !strings.EqualFold(resA.UnlockedTasks[0].TaskPath, normalizeProjectSessionPath(taskB)) {
		t.Fatalf("expected only B unlocked after A, got %+v", resA)
	}
	if !strings.Contains(resA.UnlockedTasks[0].HandoffSummary, "outline.md") {
		t.Fatalf("expected handoff summary to reference outline.md, got %q", resA.UnlockedTasks[0].HandoffSummary)
	}

	// 更新 A 的产物文件 → rev 升到 2 并报告受影响的下游 B, C
	if err := os.WriteFile(artFile, []byte("v2 outline updated"), 0o600); err != nil {
		t.Fatal(err)
	}
	art2, err := app.BubaoLineRegisterArtifact(line.ID, taskA, artFile, "artifact")
	if err != nil || art2.Rev != 2 || !art2.Updated || len(art2.StaleDownstreams) < 2 {
		t.Fatalf("expected rev=2 updated=true with stale downstreams, got %+v err=%v", art2, err)
	}

	// B 失败 → C 被标为 blocked_failed，绝不解锁
	resB, err := app.BubaoLineOnUpstreamSettled(taskB, mcpStatusFailed)
	if err != nil {
		t.Fatalf("settle B failed: %v", err)
	}
	if len(resB.UnlockedTasks) != 0 || len(resB.BlockedTasks) != 1 {
		t.Fatalf("expected C blocked on B failure, got %+v", resB)
	}
}

func TestBubaoLineRebindOnQueuePromote(t *testing.T) {
	app := newTempBubaoLineApp(t)
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "重绑定测试"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.BubaoLineSetDeps(line.ID, "bubao-queue-9", []string{"C:/tasks/up-1"}); err != nil {
		t.Fatal(err)
	}
	app.fireBubaoQueuePromoteHooks("bubao-queue-9", "C:/tasks/real-9")

	deps, err := app.BubaoLineListDeps(line.ID)
	if err != nil || len(deps) != 1 {
		t.Fatalf("expected 1 dep after promote, got %+v err=%v", deps, err)
	}
	if !strings.EqualFold(deps[0].TaskPath, normalizeProjectSessionPath("C:/tasks/real-9")) {
		t.Fatalf("expected task_path rebound to real-9, got %+v", deps[0])
	}
}

func TestBubaoLineFeedMentionAndForwardGuards(t *testing.T) {
	bubaoResetForwardGuardForTest()
	defer bubaoResetForwardGuardForTest()
	bubaoResetSteerTicketsForTest()
	defer bubaoResetSteerTicketsForTest()

	app := newTempBubaoLineApp(t)
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "协作线程"})
	if err != nil {
		t.Fatal(err)
	}

	// 写入过程消息与正式汇报
	if _, err := app.BubaoLineAppendFeed(BubaoLineFeedItem{LineID: line.ID, Speaker: "后端", Kind: "process", Text: "正在扫描目录"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.BubaoLineAppendFeed(BubaoLineFeedItem{LineID: line.ID, Speaker: "后端", Kind: "report", Text: "接口字段已定稿"}); err != nil {
		t.Fatal(err)
	}
	folded, err := app.BubaoLineFeed(line.ID, 20, false)
	if err != nil || len(folded) != 1 {
		t.Fatalf("expected process message folded, got %+v err=%v", folded, err)
	}
	all, err := app.BubaoLineFeed(line.ID, 20, true)
	if err != nil || len(all) != 2 {
		t.Fatalf("expected 2 items with includeProcess=true, got %+v err=%v", all, err)
	}

	// 跨任务转发：未确认必须停在确认门
	target := "C:/tasks/frontend"
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: target, Name: "前端", Status: mcpStatusRunning, RunID: "r-fe"})
	app.imHandler = &IMMessageHandler{}

	preview, err := app.BubaoForwardTaskResult(BubaoForwardRequest{
		LineID:         line.ID,
		SourceTaskPath: "C:/tasks/backend",
		SourceTaskName: "后端",
		TargetTaskPath: target,
		TargetTaskName: "前端",
		Summary:        "user_id 改为 string",
		Confirm:        false,
	})
	if err != nil || !preview.NeedsConfirm || preview.OK {
		t.Fatalf("expected confirmation gate before forward, got %+v err=%v", preview, err)
	}

	// 确认后转发成功
	sent, err := app.BubaoForwardTaskResult(BubaoForwardRequest{
		LineID:         line.ID,
		SourceTaskPath: "C:/tasks/backend",
		SourceTaskName: "后端",
		TargetTaskPath: target,
		TargetTaskName: "前端",
		Summary:        "user_id 改为 string",
		Confirm:        true,
	})
	if err != nil || !sent.OK || sent.Delivery != "steer" {
		t.Fatalf("expected forward steer ok, got %+v err=%v", sent, err)
	}

	// 10 分钟内重复转发同内容 → 去重拒绝
	if _, err := app.BubaoForwardTaskResult(BubaoForwardRequest{
		LineID:         line.ID,
		SourceTaskPath: "C:/tasks/backend",
		TargetTaskPath: target,
		Summary:        "user_id 改为 string",
		Confirm:        true,
	}); err == nil {
		t.Fatal("expected duplicate forward within 10min to be rejected")
	}
}

func TestBubaoM6AcceptanceBudgetAndPlaybooks(t *testing.T) {
	bubaoResetPauseStoreForTest()
	defer bubaoResetPauseStoreForTest()

	app := newTempBubaoLineApp(t)
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "发布验收"})
	if err != nil {
		t.Fatal(err)
	}

	t1 := "C:/tasks/sub-1"
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: t1, Name: "子任务1", Status: mcpStatusRunning, RunID: "r-sub-1"})
	if _, err := app.BubaoLineAssignTask(BubaoLineAssignRequest{LineID: line.ID, TaskPath: t1}); err != nil {
		t.Fatalf("BubaoLineAssignTask: %v", err)
	}

	// 预算护栏：超轮次自动请求暂停
	if err := app.BubaoSetTaskBudget(BubaoTaskBudget{
		TargetKey:     t1,
		MaxRounds:     5,
		PauseOnExceed: true,
	}); err != nil {
		t.Fatal(err)
	}
	check := app.BubaoCheckTaskBudget(t1, 5, 100, 10)
	if !check.Exceeded || !check.Paused {
		t.Fatalf("expected budget exceeded & paused, got %+v", check)
	}

	// 汇合验收卡
	acc, err := app.BubaoLineAcceptanceSummary(line.ID)
	if err != nil || acc.Total != 1 || acc.AllSettled {
		t.Fatalf("unexpected acceptance summary: %+v err=%v", acc, err)
	}

	// 协同模板 Playbook CRUD
	saved, err := app.BubaoSavePlaybook(BubaoPlaybook{
		Name: "调研到交付",
		Steps: []BubaoPlaybookStep{
			{Name: "资料调研", Prompt: "收集行业数据"},
			{Name: "生成PPT", Prompt: "基于调研写PPT", DependsOn: []string{"资料调研"}},
		},
	})
	if err != nil || saved.ID == "" {
		t.Fatalf("BubaoSavePlaybook: %v", err)
	}
	list, err := app.BubaoListPlaybooks()
	if err != nil || len(list) != 1 || list[0].Name != "调研到交付" {
		t.Fatalf("BubaoListPlaybooks: %+v err=%v", list, err)
	}
	if err := app.BubaoDeletePlaybook(saved.ID); err != nil {
		t.Fatal(err)
	}
	listAfter, _ := app.BubaoListPlaybooks()
	if len(listAfter) != 0 {
		t.Fatalf("expected empty playbooks after delete, got %+v", listAfter)
	}
}
