package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestCodingUserWantsPlanFirst(t *testing.T) {
	for _, text := range []string{
		"先规划再开发一个登录页",
		"先出开发文档，确认后再写代码",
		"请进入规划模式，我们先定方案",
		"先不要写代码，先把方案定下来",
		"plan first, then add a login form",
		"design first and do not code yet",
	} {
		if !codingUserWantsPlanFirst(text) {
			t.Fatalf("expected plan-first intent: %q", text)
		}
	}
	for _, text := range []string{
		"规划模式是什么",
		"fix the button label",
		"改为图形界面版",
		"实现登录并加测试",
		"how does plan mode work",
	} {
		if codingUserWantsPlanFirst(text) {
			t.Fatalf("did not expect plan-first intent: %q", text)
		}
	}
}

func TestCodingPlanDialogueConfirmAndExitPhrases(t *testing.T) {
	for _, text := range []string{"开始", "开始实施", "确认", "start"} {
		if !codingPlanDialogueConfirms(text) {
			t.Fatalf("expected confirmation: %q", text)
		}
	}
	for _, text := range []string{"开始写登录", "好，改成用 jwt", "好的", "可以", "ok"} {
		if codingPlanDialogueConfirms(text) {
			t.Fatalf("revision must not count as confirmation: %q", text)
		}
	}
	if !codingPlanDialogueDirect("不用规划了，直接做") {
		t.Fatal("expected direct-execute phrase")
	}
	for _, text := range []string{
		"直接开工",
		"直接开工，不要等 /plan approve",
		"直接开工，不要输出需要确认的计划，不要等 /plan approve。",
		"不要等批准，直接开工",
	} {
		if !codingPlanDialogueDirect(text) {
			t.Fatalf("expected direct-execute phrase: %q", text)
		}
	}
	for _, text := range []string{
		"先规划再开发一个完整的登录页和测试",
		"等批准后再 /plan approve",
		"直接做完登录页之后再补一套完整的表单校验和端到端测试",
	} {
		if codingPlanDialogueDirect(text) {
			t.Fatalf("must not skip planning: %q", text)
		}
	}
	if !codingPlanDialogueCancels("取消规划") {
		t.Fatal("expected cancel phrase")
	}
}

func TestPendingPlanStartNowDoesNotWaitForApprove(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "修复窗口已用量把会话累计画进上下文"
	h.storeStickyPendingCodingPlan(userID, goal, "plan", []*v2.TaskItem{
		{Index: 1, Title: "对照提交边界", Description: "窗口事件只带最后一次 prompt"},
		{Index: 2, Title: "补回归", Description: "任务结束不能把累计画成已用量"},
	})
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanDialogue = true
		m.PlanDialogueBrief = goal
	})
	text := "直接开工，不要输出需要确认的计划，不要等 /plan approve。"
	next, stop := h.prepareCodingPlanDialogue(userID, text, "D:/repo", true, nil, nil)
	if stop != nil {
		t.Fatalf("start-now must leave planning, got %s", stop.Text)
	}
	if next != goal {
		t.Fatalf("start-now should execute the pending goal, got %q", next)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("pending plan must be cleared so the runner does not wait for /plan approve")
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanDialogue || !mem.SkipNextPlan || mem.SkipPlanText != goal {
		t.Fatalf("dialogue should skip to direct execution: %+v", mem)
	}
}

func TestPrepareCodingPlanDialogueDraftsThenWaits(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	text := "先规划再开发一个带表单和测试的登录页"
	next, stop := h.prepareCodingPlanDialogue(userID, text, "D:/repo", true, nil, nil)
	if stop == nil {
		t.Fatal("plan-first request must stay in planning and not start coding")
	}
	if next != text {
		t.Fatalf("planning turn must keep the user text, got %q", next)
	}
	if !strings.Contains(stop.Text, "不会改文件") {
		t.Fatalf("planning reply should say files stay unchanged: %s", stop.Text)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if !mem.PlanDialogue || mem.PlanDialogueBrief != text {
		t.Fatalf("dialogue state = %+v", mem.PlanDialogueBrief)
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || len(pending.Tasks) < 2 {
		t.Fatalf("a concrete plan-first request should propose a plan, pending=%+v ok=%v", pending, ok)
	}
	if pending.UserText != text {
		t.Fatalf("plan goal = %q", pending.UserText)
	}
	if _, approved := h.takeStickyApprovedCodingPlan(userID); approved {
		t.Fatal("proposing a plan must not approve it")
	}
}

func TestPlanDialogueSecondTurnUsesTheSubstantiveGoal(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	if _, stop := h.prepareCodingPlanDialogue(userID, "先规划", "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected a question before a goal exists")
	}
	goal := "做一个带图形界面的贪吃蛇"
	if _, stop := h.prepareCodingPlanDialogue(userID, goal, "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("the follow-up goal should produce a plan")
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || pending.UserText != goal || !strings.Contains(pending.Markdown, "贪吃蛇") {
		t.Fatalf("plan kept the filler brief: %+v ok=%v", pending, ok)
	}
	next, stop := h.prepareCodingPlanDialogue(userID, "直接做", "D:/repo", true, nil, nil)
	if stop != nil || next != goal {
		t.Fatalf("direct execute ran %q, stop=%v", next, stop != nil)
	}
}

func TestPlanInsertKeepsTrailingNotesLast(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Title: "实现移动"},
		{Title: "运行说明"},
	}
	if at := codingPlanInsertAt(tasks); at != 1 {
		t.Fatalf("insert slot = %d, want the place before 运行说明", at)
	}
	added, _ := patchCodingPlan(tasks, "需要有图形界面")
	if len(added) != 3 || added[1].Title != "图形界面" || added[2].Title != "运行说明" {
		t.Fatalf("graphical step landed after the notes: %#v", added)
	}
	noted, _ := patchCodingPlan(tasks, "运行说明里写上按键")
	if len(noted) != 2 || noted[1].Title != "运行说明" || !strings.Contains(noted[1].Description, "按键") {
		t.Fatalf("a sentence about the notes should update that step: %#v", noted)
	}
}

func TestPrepareCodingPlanDialogueAsksWhenGoalIsThin(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	_, stop := h.prepareCodingPlanDialogue(userID, "先规划", "D:/repo", true, nil, nil)
	if stop == nil || !strings.Contains(stop.Text, "补充") {
		t.Fatalf("a bare plan request should ask for the goal, got %#v", stop)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("a question turn must not publish an execution plan")
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if !mem.PlanDialogue {
		t.Fatal("asking still keeps the planning conversation open")
	}
}

func TestPrepareCodingPlanDialogueConfirmStartsApprovedPlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划再开发一个带表单和测试的登录页"
	if _, stop := h.prepareCodingPlanDialogue(userID, goal, "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected a draft")
	}
	next, stop := h.prepareCodingPlanDialogue(userID, "开始", "D:/repo", true, nil, nil)
	if stop != nil {
		t.Fatalf("confirmation should hand the turn to execution, got %s", stop.Text)
	}
	if next != "开始" {
		t.Fatalf("confirmation text = %q", next)
	}
	approved, ok := h.takeStickyApprovedCodingPlan(userID)
	if !ok || approved.UserText != goal || len(approved.Tasks) < 2 {
		t.Fatalf("confirmed plan = %+v ok=%v", approved, ok)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanDialogue || strings.TrimSpace(mem.PendingPlanJSON) != "" {
		t.Fatal("confirmation should leave planning and clear the pending copy")
	}
}

func TestPrepareCodingPlanDialogueRevisionKeepsOriginalGoal(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划再开发一个带表单和测试的登录页"
	if _, stop := h.prepareCodingPlanDialogue(userID, goal, "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected a draft")
	}
	_, stop := h.prepareCodingPlanDialogue(userID, "验证要覆盖表单提交失败", "D:/repo", true, nil, nil)
	if stop == nil {
		t.Fatal("a revision stays in planning")
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || pending.UserText != goal {
		t.Fatalf("revision must keep the original goal, pending=%+v ok=%v", pending, ok)
	}
	if !strings.Contains(pending.Markdown, "表单提交失败") || !strings.Contains(pending.Markdown, "确认改动范围") {
		t.Fatalf("revision should keep the current steps and add the change:\n%s", pending.Markdown)
	}
	if len(pending.Tasks) != 3 || !strings.Contains(pending.Tasks[2].Description, "表单提交失败") || strings.Contains(pending.Tasks[2].Description, "确认前不写文件") {
		t.Fatalf("the extra check belongs on the verify step: %#v", pending.Tasks)
	}
	if strings.Contains(pending.Markdown, "按已向用户复述的需求改写") {
		t.Fatalf("revision fell back to a generic rewrite plan:\n%s", pending.Markdown)
	}
	if strings.Contains(stop.Text, "改成图形界面版本") {
		t.Fatalf("revision was rewritten as a new implementation:\n%s", stop.Text)
	}
}

func TestPendingPlanFollowUpEditsThePlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划一下c++版贪吃蛇，确定后再开工"
	h.storeStickyPendingCodingPlan(userID, goal, "plan", []*v2.TaskItem{
		{Index: 1, Title: "实现蛇的移动和吃食物", Description: "控制台逻辑"},
		{Index: 2, Title: "撞墙与自撞结束", Description: "判定失败"},
		{Index: 3, Title: "构建、逻辑测试与运行说明", Description: "cmake 构建并写 README"},
	})
	_, stop := h.prepareCodingPlanDialogue(userID, "需要有图形界面", "D:/repo", true, nil, nil)
	if stop == nil {
		t.Fatal("a follow-up must revise the waiting plan")
	}
	if strings.Contains(stop.Text, "改成图形界面版本") {
		t.Fatalf("follow-up was treated as a rewrite:\n%s", stop.Text)
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || pending.UserText != goal {
		t.Fatalf("original goal changed: %+v ok=%v", pending, ok)
	}
	for _, want := range []string{"实现蛇的移动和吃食物", "撞墙与自撞结束", "构建、逻辑测试与运行说明", "图形界面"} {
		if !strings.Contains(pending.Markdown, want) {
			t.Fatalf("plan missing %q:\n%s", want, pending.Markdown)
		}
	}
	if gui, build := strings.Index(pending.Markdown, "图形界面"), strings.Index(pending.Markdown, "构建、逻辑测试与运行说明"); gui < 0 || build < 0 || gui > build {
		t.Fatalf("graphical step should be added before the closing build step:\n%s", pending.Markdown)
	}
	if !h.getStickyCodingWorkbenchMemory(userID).PlanDialogue {
		t.Fatal("editing a waiting plan should stay in planning")
	}
}

func TestDirectExecuteKeepsAcceptedRevisions(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划一下c++版贪吃蛇，确定后再开工"
	h.storeStickyPendingCodingPlan(userID, goal, "plan", []*v2.TaskItem{
		{Index: 1, Title: "实现蛇的移动和吃食物", Description: "控制台逻辑"},
		{Index: 2, Title: "撞墙与自撞结束", Description: "判定失败"},
		{Index: 3, Title: "构建、逻辑测试与运行说明", Description: "cmake 构建并写 README"},
	})
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanDialogue = true
		m.PlanDialogueBrief = goal
	})
	if _, stop := h.prepareCodingPlanDialogue(userID, "这个方案怎么样", "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected the question to stay in planning")
	}
	if _, stop := h.prepareCodingPlanDialogue(userID, "需要有图形界面", "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected the addition to revise the plan")
	}
	next, stop := h.prepareCodingPlanDialogue(userID, "直接做", "D:/repo", true, nil, nil)
	if stop != nil {
		t.Fatalf("direct execute should leave planning, got %s", stop.Text)
	}
	if !strings.Contains(next, goal) || !strings.Contains(next, "需要有图形界面") || strings.Contains(next, "这个方案怎么样") {
		t.Fatalf("direct execute dropped or polluted the revision: %q", next)
	}
}

func TestPlanReviewInFlightDoesNotStartCoding(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划再开发一个带表单和测试的登录页"
	h.planReviewLive.Store(userID, int64(1))
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanDialogue = true
		m.PlanDialogueBrief = goal
		m.PlanReviewRunning = true
	})
	next, stop := h.prepareCodingPlanDialogue(userID, "需要有图形界面", "D:/repo", true, nil, nil)
	if stop == nil || !strings.Contains(stop.Text, "后台评审") {
		t.Fatalf("an in-flight review must not fall through to coding: %#v", stop)
	}
	if next != "需要有图形界面" {
		t.Fatalf("next = %q", next)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("the waiting sentence must not publish a plan")
	}
	if !h.getStickyCodingWorkbenchMemory(userID).PlanReviewRunning {
		t.Fatal("waiting must leave the in-flight review running")
	}
}

func TestSupersededReviewDoesNotStoreThePlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 2
	})
	tasks := []*v2.TaskItem{
		{Title: "确认改动范围", Description: "看现状"},
		{Title: "按目标实现", Description: "做登录"},
	}
	resp := h.commitCodingPlanDraft(userID, "先规划再开发登录页", tasks, "note", 1, nil)
	if resp == nil || !strings.Contains(resp.Text, "取代") {
		t.Fatalf("superseded review reply = %#v", resp)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("a replaced review must not publish a plan")
	}
}

func TestSystemContinuationDoesNotStartWhileAPlanIsWaiting(t *testing.T) {
	open := &IMMessageHandler{}
	if _, stop := open.prepareCodingPlanDialogue(stickyTestUserID(t), "[系统续接][execute] 按步骤执行目标：登录页", "D:/repo", true, nil, nil); stop != nil {
		t.Fatalf("a continuation without a plan must proceed: %#v", stop)
	}
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	tasks := []*v2.TaskItem{
		{Title: "确认改动范围", Description: "看登录页现状"},
		{Title: "按目标实现", Description: "做登录页"},
	}
	if resp := h.commitCodingPlanDraft(userID, "登录页", tasks, "note", 0, nil); resp == nil {
		t.Fatal("plan was not stored")
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanDialogue = true
	})
	for _, text := range []string{
		"[系统续接][execute] 按步骤执行目标：登录页",
		"[系统续轮] 继续完成同一任务。",
	} {
		_, stop := h.prepareCodingPlanDialogue(userID, text, "D:/repo", true, nil, nil)
		if stop == nil || !strings.Contains(stop.Text, "不改文件") {
			t.Fatalf("continuation %q was allowed to code: %#v", text, stop)
		}
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || pending.UserText != "登录页" {
		t.Fatalf("continuation cleared the plan: %#v", pending)
	}
	_, stop := h.prepareCodingPlanDialogue(userID, "[系统续接][execute] 按步骤执行目标：登录页", "D:/repo", true, nil, nil)
	if stop == nil {
		t.Fatal("a waiting plan still let the continuation through")
	}

	app, store, engine := newGoalBarApp(t)
	goalUser := stickyTestUserID(t)
	t.Cleanup(func() { engine.CancelPending(goalUser) })
	if _, err := store.Set(goalUser, "做登录页"); err != nil {
		t.Fatal(err)
	}
	handler := app.imHandler
	if resp := handler.commitCodingPlanDraft(goalUser, "登录页", tasks, "note", 0, nil); resp == nil {
		t.Fatal("goal plan was not stored")
	}
	handler.maybeScheduleGoalContinuation(goalUser, &IMAgentResponse{Text: "方案已写好"}, "desktop")
	if goalBarPending(engine, goalUser) {
		t.Fatal("an unconfirmed plan scheduled another coding turn")
	}
	handler.exitCodingPlanDialogue(goalUser, true)
	handler.maybeScheduleGoalContinuation(goalUser, &IMAgentResponse{Text: "开始做"}, "desktop")
	if !goalBarPending(engine, goalUser) {
		t.Fatal("a confirmed plan should still schedule the goal")
	}
}

func TestRejectCancelsReviewAndApproveWaitsForReview(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	tasks := []*v2.TaskItem{
		{Title: "确认改动范围", Description: "看登录页现状"},
		{Title: "按目标实现", Description: "做登录页"},
	}
	if resp := h.commitCodingPlanDraft(userID, "登录页", tasks, "note", 0, nil); resp == nil {
		t.Fatal("plan was not stored")
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 5
		m.PlanReviewRunning = true
		m.PlanDialogue = true
	})
	h.planReviewLive.Store(userID, int64(5))

	rejected := h.handleCodingPlanSlash(userID, "D:/repo", "/plan reject")
	if rejected == nil || !strings.Contains(rejected.Text, "拒绝") {
		t.Fatalf("reject reply = %#v", rejected)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("reject left the plan in place")
	}
	late := h.commitCodingPlanDraft(userID, "登录页", tasks, "late", 5, nil)
	if late == nil || !strings.Contains(late.Text, "取代") {
		t.Fatalf("rejected review was still current: %#v", late)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("a rejected review published the plan again")
	}
	if h.codingPlanReviewIsLive(userID) {
		t.Fatal("reject left the review live")
	}

	if resp := h.commitCodingPlanDraft(userID, "登录页", tasks, "note", 0, nil); resp == nil {
		t.Fatal("second plan was not stored")
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 8
		m.PlanReviewRunning = true
	})
	h.planReviewLive.Store(userID, int64(8))
	if _, ok := h.promotePendingToApprovedCodingPlan(userID); ok {
		t.Fatal("approve promoted the previous plan while its revision was live")
	}
	if !h.codingPlanReviewIsLive(userID) {
		t.Fatal("held approval cancelled the review")
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); !ok {
		t.Fatal("held approval consumed the pending plan")
	}
	h.planReviewLive.Delete(userID)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewRunning = false
	})
	if _, ok := h.promotePendingToApprovedCodingPlan(userID); !ok {
		t.Fatal("approve did not take the published plan")
	}
	late = h.commitCodingPlanDraft(userID, "登录页", tasks, "late", 8, nil)
	if late == nil || !strings.Contains(late.Text, "取代") {
		t.Fatalf("approved review was still current: %#v", late)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("an approved review opened a new pending plan")
	}
	if strings.TrimSpace(h.getStickyCodingWorkbenchMemory(userID).ApprovedPlanJSON) == "" {
		t.Fatal("approve dropped the accepted plan")
	}
}

func TestBackgroundPlanReviewReachesTheChat(t *testing.T) {
	app := &App{}
	manager := NewRemoteSessionManager(app)
	h := &IMMessageHandler{app: app, manager: manager}
	userID := stickyTestUserID(t)
	tasks := []*v2.TaskItem{
		{Title: "确认改动范围", Description: "看登录页现状"},
		{Title: "按目标实现", Description: "做登录页"},
	}
	if resp := h.commitCodingPlanDraft(userID, "登录页", tasks, "方案正文，确认前不会改文件。", 0, nil); resp == nil {
		t.Fatal("plan was not stored")
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 3
		m.PlanReviewRunning = true
	})
	h.planReviewLive.Store(userID, int64(3))
	session := manager.CreateAIBackgroundSession("规划评审", "D:/repo", nil)
	if session == nil {
		t.Fatal("background session was not created")
	}
	var gotUser, gotText string
	prev := emitCodingPlanReviewChat
	emitCodingPlanReviewChat = func(_ *IMMessageHandler, id, text string) {
		gotUser, gotText = id, text
	}
	defer func() { emitCodingPlanReviewChat = prev }()

	h.publishCodingPlanReview(userID, session.ID, 3, &IMAgentResponse{Text: "方案正文，确认前不会改文件。"})
	if gotUser != userID || !strings.Contains(gotText, "不会改文件") {
		t.Fatalf("chat missed the plan: user=%q text=%q", gotUser, gotText)
	}
	if h.codingPlanReviewIsLive(userID) || h.getStickyCodingWorkbenchMemory(userID).PlanReviewRunning {
		t.Fatal("a published review stayed in flight")
	}
	gotUser, gotText = "", ""
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 4
	})
	h.planReviewLive.Store(userID, int64(4))
	h.publishCodingPlanReview(userID, session.ID, 3, &IMAgentResponse{Text: "旧方案"})
	if gotText != "" {
		t.Fatalf("a cancelled review reached the chat: %q", gotText)
	}
	if !h.codingPlanReviewIsLive(userID) {
		t.Fatal("the cancelled publish removed the newer review")
	}
}

func TestPlanReviewHidesStaleApprovalUntilRevisionPublishes(t *testing.T) {
	app := &App{}
	manager := NewRemoteSessionManager(app)
	h := &IMMessageHandler{app: app, manager: manager}
	projectPath := t.TempDir()
	userID := projectSessionOwnerID(projectPath)
	t.Cleanup(func() { h.clearStickyCodingWorkbenchMemory(userID) })
	goal := "先设计再开发贪吃蛇"
	oldTasks := []*v2.TaskItem{
		{Title: "设计网页版", Description: "确认页面结构"},
		{Title: "实现网页版", Description: "编写页面和逻辑"},
	}
	h.storeStickyPendingCodingPlan(userID, goal, "旧方案", oldTasks)
	h.setStickyCodingStepStatuses(userID, codingWorkbenchStepsFromTasks(oldTasks, codingStepPending))
	if st := app.codingWorkbenchStatusFromHandler(projectPath, h); !st.PendingApproval {
		t.Fatal("the initial draft should await approval")
	}

	started := make(chan struct{})
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	resp := h.startCodingPlanReview(userID, projectPath, nil, func(seq int64, _ func(string)) *IMAgentResponse {
		close(started)
		<-release
		return h.commitCodingPlanDraft(userID, goal, []*v2.TaskItem{
			{Title: "设计 C++ 版", Description: "确认窗口和渲染结构"},
			{Title: "实现 C++ 版", Description: "编写游戏逻辑并验证"},
		}, "已加入 C++ 要求", seq, nil)
	})
	if resp == nil {
		t.Fatal("review did not start")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background review did not begin")
	}
	st := app.codingWorkbenchStatusFromHandler(projectPath, h)
	if st.PendingApproval {
		t.Fatal("the superseded draft must not await approval during revision")
	}
	if len(st.StepStatuses) != len(oldTasks) {
		t.Fatalf("revision should keep the current steps visible: %+v", st.StepStatuses)
	}

	close(release)
	released = true
	deadline := time.Now().Add(2 * time.Second)
	for {
		st = app.codingWorkbenchStatusFromHandler(projectPath, h)
		if st.PendingApproval && !h.getStickyCodingWorkbenchMemory(userID).PlanReviewRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("published revision did not restore approval: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || !strings.Contains(pending.Markdown, "实现 C++ 版") {
		t.Fatalf("approval was restored for the wrong plan: %+v ok=%v", pending, ok)
	}
}

func TestPendingApprovalUsesLiveReviewAfterRestart(t *testing.T) {
	app := &App{}
	h := &IMMessageHandler{}
	projectPath := t.TempDir()
	userID := projectSessionOwnerID(projectPath)
	t.Cleanup(func() {
		h.planReviewLive.Delete(userID)
		h.clearStickyCodingWorkbenchMemory(userID)
	})
	h.storeStickyPendingCodingPlan(userID, "build", "plan", []*v2.TaskItem{
		{Title: "inspect", Description: "inspect code"},
		{Title: "implement", Description: "implement fix"},
	})
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewRunning = true
	})
	if st := app.codingWorkbenchStatusFromHandler(projectPath, h); !st.PendingApproval {
		t.Fatal("a persisted running flag without a live review must not hide approval after restart")
	}
	h.planReviewLive.Store(userID, int64(1))
	if st := app.codingWorkbenchStatusFromHandler(projectPath, h); st.PendingApproval {
		t.Fatal("a live review must hide the previous approval")
	}
}

func TestPlanReviewLiveStateUsesCanonicalSessionKey(t *testing.T) {
	app := &App{}
	h := &IMMessageHandler{}
	projectPath := t.TempDir()
	canonicalUserID := projectSessionOwnerID(projectPath)
	rawUserID := canonicalUserID + "/."
	if got := stickyCodingMemoryKey(rawUserID); got != canonicalUserID {
		t.Fatalf("test session key is not non-canonical: got %q want %q", got, canonicalUserID)
	}
	t.Cleanup(func() {
		h.planReviewLive.Delete(canonicalUserID)
		h.clearStickyCodingWorkbenchMemory(rawUserID)
	})
	h.storeStickyPendingCodingPlan(rawUserID, "build", "plan", []*v2.TaskItem{
		{Title: "inspect", Description: "inspect code"},
		{Title: "implement", Description: "implement fix"},
	})
	if st := app.codingWorkbenchStatusFromHandler(projectPath, h); !st.PendingApproval {
		t.Fatal("the initial draft should await approval")
	}
	if seq := h.beginCodingPlanReview(rawUserID); seq == 0 {
		t.Fatal("review did not start")
	}
	if st := app.codingWorkbenchStatusFromHandler(projectPath, h); st.PendingApproval {
		t.Fatal("canonical status lookup missed the live review started with a raw session key")
	}
	if _, ok := h.promotePendingToApprovedCodingPlan(rawUserID); ok {
		t.Fatal("approval missed the live review started with a raw session key")
	}
	h.supersedeCodingPlanReview(rawUserID)
	if st := app.codingWorkbenchStatusFromHandler(projectPath, h); !st.PendingApproval {
		t.Fatal("superseding with the raw session key did not restore approval")
	}
}

func TestPlanReviewInFlightDoesNotConfirmPreviousPlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	t.Cleanup(func() { h.planReviewLive.Delete(userID) })
	tasks := []*v2.TaskItem{
		{Title: "设计网页版", Description: "确认页面结构"},
		{Title: "实现网页版", Description: "编写页面和逻辑"},
	}
	if resp := h.commitCodingPlanDraft(userID, "先设计再开发贪吃蛇", tasks, "旧方案", 0, nil); resp == nil {
		t.Fatal("plan was not stored")
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 1
		m.PlanReviewRunning = true
		m.PlanDialogue = true
	})
	h.planReviewLive.Store(userID, int64(1))

	next, stop := h.prepareCodingPlanDialogue(userID, "开始", "D:/repo", true, nil, nil)
	if next != "开始" || stop == nil || !strings.Contains(stop.Text, "后台评审") {
		t.Fatalf("confirmation did not wait for the live review: next=%q stop=%#v", next, stop)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); !ok {
		t.Fatal("held confirmation consumed the pending plan")
	}
	if approved := h.getStickyCodingWorkbenchMemory(userID).ApprovedPlanJSON; approved != "" {
		t.Fatal("held confirmation promoted the previous plan")
	}
	if !h.codingPlanReviewIsLive(userID) {
		t.Fatal("held confirmation cancelled the review")
	}

	h.planReviewLive.Delete(userID)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewRunning = false
	})
	_, stop = h.prepareCodingPlanDialogue(userID, "开始", "D:/repo", true, nil, nil)
	if stop != nil {
		t.Fatalf("published plan should confirm normally: %#v", stop)
	}
	if approved := h.getStickyCodingWorkbenchMemory(userID).ApprovedPlanJSON; approved == "" {
		t.Fatal("published plan was not promoted")
	}
}

func TestSupersededReviewDoesNotReplaceTheDialogue(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	tasks := []*v2.TaskItem{
		{Title: "确认改动范围", Description: "看设置页现状"},
		{Title: "按目标实现", Description: "做设置页"},
	}
	if resp := h.commitCodingPlanDraft(userID, "设置页", tasks, "note", 0, nil); resp == nil {
		t.Fatal("newer plan was not stored")
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 2
		m.PlanDialogue = true
		m.PlanDialogueBrief = "设置页"
	})
	resp := h.runCodingPlanDialogueTurn(userID, "先规划做一个贪吃蛇", "", 1, nil, nil)
	if resp == nil || !strings.Contains(resp.Text, "取代") {
		t.Fatalf("old review reply = %#v", resp)
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || pending.UserText != "设置页" {
		t.Fatalf("old review replaced the newer plan: %#v", pending)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanDialogueBrief != "设置页" || !mem.PlanDialogue {
		t.Fatalf("old review rewrote the dialogue: %#v", mem.PlanDialogueBrief)
	}
	resp = h.reviseStickyPendingCodingPlan(userID, "需要有图形界面", "", 1, nil, nil)
	if resp == nil || !strings.Contains(resp.Text, "取代") {
		t.Fatalf("old revision reply = %#v", resp)
	}
	pending, ok = h.loadStickyPendingCodingPlan(userID)
	if !ok || strings.Contains(pending.Markdown, "图形界面") {
		t.Fatalf("old revision edited the newer plan: %#v", pending.Markdown)
	}
	if notes := h.getStickyCodingWorkbenchMemory(userID).PlanDialogueNotes; notes != "" {
		t.Fatalf("old revision recorded a note: %q", notes)
	}
}

func TestStalePlanReviewFlagDoesNotBlock(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewRunning = true
	})
	text := "先规划再开发一个带表单和测试的登录页"
	_, stop := h.prepareCodingPlanDialogue(userID, text, "D:/repo", true, nil, nil)
	if stop == nil || !strings.Contains(stop.Text, "不会改文件") {
		t.Fatalf("a review flag left by a restart should not block a new plan: %#v", stop)
	}
	if h.getStickyCodingWorkbenchMemory(userID).PlanReviewRunning {
		t.Fatal("a review with no live task should be cleared")
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); !ok {
		t.Fatal("the new request should still draft a plan")
	}
}

func TestSelfReviewInsertsBeforeNamedStep(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	okReview, issues, parsed := parseCodingPlanSelfReview(`{"ok":false,"issues":[{"op":"insert","target":"构建并验证","change":"图形界面"}]}`)
	if !parsed || okReview || len(issues) != 1 {
		t.Fatalf("review parse ok=%v issues=%d parsed=%v", okReview, len(issues), parsed)
	}
	next, _, applied := applyCodingPlanReviewIssue(tasks, issues[0])
	if !applied || len(next) != 3 || next[1].Title != "图形界面" || next[2].Title != "构建并验证" {
		t.Fatalf("self-review did not insert before the named step: %#v", next)
	}
	if _, _, parsed := parseCodingPlanSelfReview(`{"ok":true}`); !parsed {
		t.Fatal("a clean review should parse")
	}
}

func TestSelfReviewRepeatsUntilClean(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	calls := 0
	var second []string
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		if calls == 2 {
			for _, task := range current {
				second = append(second, task.Title)
			}
		}
		switch calls {
		case 1:
			return `{"ok":false,"issues":[{"op":"insert","target":"构建并验证","change":"图形界面"}]}`, true
		case 2:
			return `{"ok":false,"issues":[{"op":"update","target":"图形界面","change":"用本地窗口画出棋盘"}]}`, true
		default:
			return `{"ok":true}`, true
		}
	})
	if calls != 3 {
		t.Fatalf("reviews=%d, want a fresh review after each fix", calls)
	}
	if len(second) != 3 || second[1] != "图形界面" {
		t.Fatalf("follow-up review did not see the revised plan: %#v", second)
	}
	if len(next) != 3 || next[1].Title != "图形界面" || !strings.Contains(next[1].Description, "用本地窗口画出棋盘") {
		t.Fatalf("revised plan: %#v", next)
	}
	if !passed || !strings.Contains(note, "复审已通过") {
		t.Fatalf("passed=%v note=%q", passed, note)
	}
}

func TestSelfReviewStopsWhenFirstReviewIsClean(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	calls := 0
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		return `{"ok":true}`, true
	})
	if calls != 1 || !passed || note != "" || len(next) != 2 {
		t.Fatalf("calls=%d passed=%v note=%q steps=%d", calls, passed, note, len(next))
	}
}

func TestSelfReviewStopsWhenIssueDoesNotChangePlan(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	calls := 0
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		return `{"ok":false,"issues":[{"op":"delete","target":"不存在的步骤","change":""}]}`, true
	})
	if calls != 1 || passed || note != "" || !codingPlanTasksSame(tasks, next) {
		t.Fatalf("calls=%d passed=%v note=%q same=%v", calls, passed, note, codingPlanTasksSame(tasks, next))
	}
}

func TestSelfReviewCapsRoundsWithoutClaimingPass(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	calls := 0
	var judged []string
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 2, func(current []*v2.TaskItem) (string, bool) {
		calls++
		if calls == 2 {
			for _, task := range current {
				if task != nil {
					judged = append(judged, task.Title)
				}
			}
		}
		if calls == 1 {
			return `{"ok":false,"issues":[{"op":"insert","target":"构建并验证","change":"补充步骤一"}]}`, true
		}
		return `{"ok":false,"issues":[{"op":"insert","target":"构建并验证","change":"补充步骤二"}]}`, true
	})
	if calls != 2 {
		t.Fatalf("reviews=%d, want the round cap", calls)
	}
	if len(next) != 3 || next[1].Title != "补充步骤一" {
		t.Fatalf("last unreviewed insert must not reach the user: %#v", next)
	}
	if len(judged) != 3 || judged[1] != "补充步骤一" {
		t.Fatalf("last review did not judge the fixed plan: %#v", judged)
	}
	if passed || strings.Contains(note, "已通过") || !strings.Contains(note, "自动评审改过这版") {
		t.Fatalf("passed=%v note=%q", passed, note)
	}
}

func TestSelfReviewDoesNotPassABareRejection(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	calls := 0
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		if calls == 1 {
			return `{"ok":false,"issues":[{"op":"insert","target":"构建并验证","change":"图形界面"}]}`, true
		}
		return `{"ok":false}`, true
	})
	if calls != 2 || passed || strings.Contains(note, "已通过") {
		t.Fatalf("calls=%d passed=%v note=%q", calls, passed, note)
	}
	if len(next) != 3 || next[1].Title != "图形界面" {
		t.Fatalf("rejection should keep the reviewed fix: %#v", next)
	}
}

func TestSelfReviewDoesNotRepeatTheSameFix(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动", Description: "移动"}, {Title: "构建并验证"}}
	calls := 0
	next, _, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		return `{"ok":false,"issues":[{"op":"update","target":"实现移动","change":"增加边界判断"}]}`, true
	})
	if calls != 2 || passed {
		t.Fatalf("calls=%d passed=%v", calls, passed)
	}
	if next[0] == nil || strings.Count(next[0].Description, "增加边界判断") != 1 {
		t.Fatalf("description = %q", next[0].Description)
	}
}

func TestSelfReviewDoesNotGrowPastTheStepCap(t *testing.T) {
	tasks := make([]*v2.TaskItem, codingWorkbenchPlanMaxTasks)
	for i := range tasks {
		tasks[i] = &v2.TaskItem{Title: "步骤" + string(rune('A'+i))}
	}
	calls := 0
	next, _, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		return `{"ok":false,"issues":[{"op":"insert","target":"步骤A","change":"再加一步"}]}`, true
	})
	if calls != 1 || passed || len(next) != codingWorkbenchPlanMaxTasks {
		t.Fatalf("calls=%d passed=%v steps=%d", calls, passed, len(next))
	}
}

func TestSelfReviewTargetMustNameTheStep(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	if _, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "update", Target: "验证", Change: "改掉构建"}); applied {
		t.Fatal("a title fragment must not update a different step")
	}
	next, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "update", Target: "请调整构建并验证这一步", Change: "补上运行命令"})
	if !applied || next[1] == nil || !strings.Contains(next[1].Description, "补上运行命令") {
		t.Fatalf("a target that contains the step title should update it: applied=%v %#v", applied, next)
	}
}

func TestSelfReviewInsertWithoutTargetStaysBeforeVerify(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	next, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "insert", Target: "", Change: "图形界面"})
	if !applied || len(next) != 3 || next[1].Title != "图形界面" || next[2].Title != "构建并验证" {
		t.Fatalf("unnamed insert landed after verification: %#v", next)
	}
}

func TestSelfReviewKeepsFilesAndDepsForTheNextPass(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Title: "实现移动", Description: "写移动", Files: []string{"move.go"}},
		{Title: "构建并验证", Description: "编译", Files: []string{"main.go"}},
	}
	sawFiles := false
	sawDep := false
	next, _, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		if len(current) == 3 {
			for _, task := range current {
				if task == nil {
					continue
				}
				if len(task.Files) > 0 {
					sawFiles = true
				}
				if len(task.DependsOn) > 0 {
					sawDep = true
				}
			}
			return `{"ok":true}`, true
		}
		return `{"ok":false,"issues":[{"op":"insert","target":"构建并验证","change":"图形界面"}]}`, true
	})
	if !passed || !sawFiles || !sawDep || len(next) != 3 {
		t.Fatalf("passed=%v files=%v deps=%v steps=%d", passed, sawFiles, sawDep, len(next))
	}
	if len(next[0].Files) != 1 || next[0].Files[0] != "move.go" {
		t.Fatalf("files = %#v", next[0].Files)
	}
}

func TestSelfReviewJudgesTheCappedPlan(t *testing.T) {
	tasks := make([]*v2.TaskItem, codingWorkbenchPlanMaxTasks+1)
	for i := range tasks {
		tasks[i] = &v2.TaskItem{Title: "步骤" + string(rune('A'+i))}
	}
	seen := 0
	next, _, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		seen = len(current)
		return `{"ok":true}`, true
	})
	if !passed || seen != codingWorkbenchPlanMaxTasks || len(next) != codingWorkbenchPlanMaxTasks {
		t.Fatalf("passed=%v seen=%d kept=%d", passed, seen, len(next))
	}
	if next[len(next)-1].Title == tasks[len(tasks)-1].Title {
		t.Fatal("the step past the cap was still in the confirmed plan")
	}
}

func TestSelfReviewParsesTrailingNoteAndAliasOps(t *testing.T) {
	okReview, issues, parsed := parseCodingPlanSelfReview("```json\n{\"ok\":true}\n```\n备注 {先不改}")
	if !parsed || !okReview || len(issues) != 0 {
		t.Fatalf("trailing note hid a clean review: ok=%v issues=%d parsed=%v", okReview, len(issues), parsed)
	}
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	_, issues, parsed = parseCodingPlanSelfReview(`{"ok":false,"issues":[{"action":"add","title":"构建并验证","description":"图形界面"}]}`)
	if !parsed || len(issues) != 1 || issues[0].Op != "insert" || issues[0].Change != "图形界面" {
		t.Fatalf("alias issue = %#v parsed=%v", issues, parsed)
	}
	next, _, applied := applyCodingPlanReviewIssue(tasks, issues[0])
	if !applied || len(next) != 3 || next[1].Title != "图形界面" || next[2].Title != "构建并验证" {
		t.Fatalf("alias insert did not land: %#v", next)
	}
}

func TestSelfReviewTargetAcceptsStepNumber(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	next, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "update", Target: "T2", Change: "补上运行命令"})
	if !applied || next[1] == nil || !strings.Contains(next[1].Description, "补上运行命令") || strings.Contains(next[0].Description, "补上运行命令") {
		t.Fatalf("T2 did not update the second step: %#v", next)
	}
	next, _, applied = applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "update", Target: "第1步", Change: "先读输入"})
	if !applied || next[0] == nil || !strings.Contains(next[0].Description, "先读输入") {
		t.Fatalf("第1步 did not update the first step: %#v", next)
	}
}

func TestSelfReviewAcceptsStringVerdictAndOneIssue(t *testing.T) {
	okReview, issues, parsed := parseCodingPlanSelfReview(`{"ok":"false","issues":{"action":"add","title":"构建并验证","description":"图形界面"}}`)
	if !parsed || okReview || len(issues) != 1 || issues[0].Op != "insert" {
		t.Fatalf("string verdict = ok=%v issues=%#v parsed=%v", okReview, issues, parsed)
	}
	okReview, issues, parsed = parseCodingPlanSelfReview(`{"ok":"yes","issues":[{}]}`)
	if !parsed || !okReview || len(issues) != 0 {
		t.Fatalf("empty issue blocked a pass: ok=%v issues=%d parsed=%v", okReview, len(issues), parsed)
	}
}

func TestSelfReviewUpdateStaysOnTheConfirmedCard(t *testing.T) {
	long := strings.Repeat("长", 300)
	tasks := []*v2.TaskItem{
		{Title: "实现移动", Description: long},
		{Title: "构建并验证", Description: "编译"},
	}
	saw := false
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		if strings.Contains(formatCodingPlanStepsMarkdown(current), "补上边界") {
			saw = true
			return `{"ok":true}`, true
		}
		return `{"ok":false,"issues":[{"op":"update","target":"实现移动","change":"补上边界"}]}`, true
	})
	if !passed || !saw || !strings.Contains(note, "复审已通过") {
		t.Fatalf("passed=%v saw=%v note=%q", passed, saw, note)
	}
	card := formatCodingPlanStepsMarkdown(codingPlanForReview("做一个贪吃蛇", next))
	if !strings.Contains(card, "补上边界") {
		t.Fatal("confirmed card hid the review fix")
	}
	short := []*v2.TaskItem{{Title: "实现移动", Description: "写移动"}, {Title: "构建并验证"}}
	updated, _, applied := applyCodingPlanReviewIssue(short, codingPlanReviewIssue{Op: "update", Target: "实现移动", Change: "补上边界"})
	if !applied || updated[0] == nil || !strings.HasSuffix(strings.TrimSpace(updated[0].Description), "补上边界") || !strings.Contains(updated[0].Description, "写移动") {
		t.Fatalf("short update should still append: %#v", updated)
	}
}

func TestSelfReviewIgnoresPunctuationOnlyRepeat(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动", Description: "增加边界判断。"}, {Title: "构建并验证"}}
	_, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "update", Target: "实现移动", Change: "增加边界判断"})
	if applied {
		t.Fatal("punctuation-only repeat was appended again")
	}
}

func TestSelfReviewStepNumbersStayOnTheOriginalStep(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	okReview, issues, parsed := parseCodingPlanSelfReview(`{"ok":false,"issues":[{"op":"insert","target":"T2","change":"图形界面"},{"op":"update","target":"T2","change":"补上运行命令"}]}`)
	if !parsed || okReview || len(issues) != 2 {
		t.Fatalf("parsed=%v ok=%v issues=%d", parsed, okReview, len(issues))
	}
	next := applyCodingPlanReviewIssues(tasks, issues)
	if len(next) != 3 || next[1].Title != "图形界面" || next[2].Title != "构建并验证" {
		t.Fatalf("insert shifted the numbered step: %#v", next)
	}
	if strings.Contains(next[1].Description, "补上运行命令") || !strings.Contains(next[2].Description, "补上运行命令") {
		t.Fatalf("T2 update landed on the inserted step: %#v", next)
	}
}

func TestSelfReviewSkipsUnrelatedBrace(t *testing.T) {
	okReview, issues, parsed := parseCodingPlanSelfReview(`先看 {草稿} {"ok":"yes","issues":[{}]}`)
	if !parsed || !okReview || len(issues) != 0 {
		t.Fatalf("an earlier brace hid the review: ok=%v issues=%d parsed=%v", okReview, len(issues), parsed)
	}
}

func TestSelfReviewUpdateKeepsCustomDependency(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Title: "读取接口", Description: "找入口", Files: []string{"a.go"}},
		{Title: "实现移动", Description: "写逻辑", Files: []string{"b.go"}, DependsOn: []int{1}},
		{Title: "构建并验证", Description: "编译", Files: []string{"main.go"}, DependsOn: []int{1}},
	}
	next, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "update", Target: "实现移动", Change: "补上边界"})
	if !applied || len(next) != 3 || !strings.Contains(next[1].Description, "补上边界") {
		t.Fatalf("update = %#v", next)
	}
	if len(next[2].DependsOn) != 1 || next[2].DependsOn[0] != 1 {
		t.Fatalf("custom dependency changed: %#v", next[2].DependsOn)
	}
	if len(next[0].Files) != 1 || next[0].Files[0] != "a.go" || len(next[1].Files) != 1 || next[1].Files[0] != "b.go" {
		t.Fatalf("files changed: %#v %#v", next[0].Files, next[1].Files)
	}
	tasks[2].DependsOn = []int{2}
	inserted, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "insert", Target: "实现移动", Change: "图形界面"})
	if !applied || len(inserted) != 4 || inserted[3] == nil || len(inserted[3].DependsOn) != 1 || inserted[3].DependsOn[0] != 3 {
		got := []int(nil)
		if len(inserted) == 4 && inserted[3] != nil {
			got = inserted[3].DependsOn
		}
		t.Fatalf("insert did not move the later dependency: %#v", got)
	}
}

func TestCodingPlanReviewMarkdownKeepsEveryStep(t *testing.T) {
	tasks := make([]*v2.TaskItem, codingWorkbenchPlanMaxTasks)
	for i := range tasks {
		tasks[i] = &v2.TaskItem{
			Index:       i + 1,
			Title:       "步骤" + string(rune('A'+i)),
			Description: strings.Repeat("长", 500) + "\n\n## Overall request\n做一个很长的目标",
			Files:       []string{strings.Repeat("f", 300) + ".go"},
			DependsOn:   []int{1},
		}
	}
	tasks[0].DependsOn = nil
	md := formatCodingPlanStepsMarkdown(tasks)
	if strings.Contains(md, "Overall request") || strings.Contains(md, "做一个很长的目标") {
		t.Fatal("review markdown included the injected goal footer")
	}
	for i := range tasks {
		marker := "### T" + string(rune('1'+i)) + ": 步骤" + string(rune('A'+i))
		if !strings.Contains(md, marker) {
			t.Fatalf("review markdown dropped %s\n%s", marker, md)
		}
	}
	if !strings.Contains(md, "依赖: T1") {
		t.Fatal("review markdown dropped a dependency")
	}
	if strings.Count(md, "长") != len(tasks)*300 {
		t.Fatalf("review shortened the description the user confirms: %d", strings.Count(md, "长"))
	}
	longName := tasks[0].Files[0]
	tasks[1].Files = []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go", "g.go", "h.go", "i.go"}
	md = formatCodingPlanStepsMarkdown(tasks)
	if !strings.Contains(md, longName) {
		t.Fatal("review markdown shortened a file the confirm card shows in full")
	}
	for _, name := range tasks[1].Files {
		if !strings.Contains(md, name) {
			t.Fatalf("review markdown dropped %s", name)
		}
	}
}

func TestCommitStoresThePlanTheReviewJudged(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划再开发登录页"
	tasks := []*v2.TaskItem{
		{Title: "探查接口", Description: "阅读现有登录入口"},
		{Title: "阅读调用方", Description: "定位登录调用"},
		{Title: "实现登录", Description: "接上表单"},
	}
	judged := codingPlanForReview(goal, tasks)
	if resp := h.commitCodingPlanDraft(userID, goal, tasks, "note", 0, nil); resp == nil {
		t.Fatal("plan was not stored")
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok {
		t.Fatal("pending plan missing")
	}
	want := formatCodingWorkbenchPlanMarkdown(goal, judged)
	if pending.Markdown != want {
		t.Fatalf("confirmed plan differs from the reviewed plan\nconfirmed:\n%s\nreviewed:\n%s", pending.Markdown, want)
	}
	if len(pending.Tasks) != 3 || len(pending.Tasks[1].DependsOn) != 0 {
		t.Fatalf("explore step was chained again: %#v", pending.Tasks[1])
	}
	if len(pending.Tasks[2].DependsOn) != 1 || pending.Tasks[2].DependsOn[0] != 2 {
		t.Fatalf("implement deps = %v", pending.Tasks[2].DependsOn)
	}
}

func TestSelfReviewStopsWhenCancelled(t *testing.T) {
	tasks := []*v2.TaskItem{{Title: "实现移动"}, {Title: "构建并验证"}}
	calls := 0
	next, note, passed := reviewCodingPlanUntilClean("做一个贪吃蛇", tasks, 3, func(current []*v2.TaskItem) (string, bool) {
		calls++
		return "", false
	})
	if calls != 1 || passed || note != "" || !codingPlanTasksSame(tasks, next) {
		t.Fatalf("calls=%d passed=%v note=%q", calls, passed, note)
	}
}

func TestSkipFlagDoesNotReopenPlanning(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	text := "先规划再开发一个带表单和测试的登录页"
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.SkipNextPlan = true
		m.SkipPlanText = text
	})
	next, stop := h.prepareCodingPlanDialogue(userID, text, "D:/repo", true, nil, nil)
	if stop != nil || next != text {
		t.Fatalf("a skip already in force reopened planning: stop=%v next=%q", stop != nil, next)
	}
	if h.getStickyCodingWorkbenchMemory(userID).PlanDialogue {
		t.Fatal("skip should not open a new planning conversation")
	}
}

func TestPrepareCodingPlanDialogueDirectAndCancel(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "先规划再开发一个带表单和测试的登录页"
	if _, stop := h.prepareCodingPlanDialogue(userID, goal, "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected a draft")
	}
	next, stop := h.prepareCodingPlanDialogue(userID, "直接做", "D:/repo", true, nil, nil)
	if stop != nil {
		t.Fatalf("direct execute should continue the coding turn, got %s", stop.Text)
	}
	if next != goal {
		t.Fatalf("direct execute goal = %q", next)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanDialogue || !mem.SkipNextPlan {
		t.Fatalf("direct execute state dialogue=%v skip=%v", mem.PlanDialogue, mem.SkipNextPlan)
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("direct execute should drop the pending plan")
	}

	if _, stop := h.prepareCodingPlanDialogue(userID, "先出方案再实现设置页", "D:/repo", true, nil, nil); stop == nil {
		t.Fatal("expected to re-enter planning")
	}
	_, stop = h.prepareCodingPlanDialogue(userID, "取消规划", "D:/repo", true, nil, nil)
	if stop == nil || !strings.Contains(stop.Text, "没有改文件") {
		t.Fatalf("cancel reply = %#v", stop)
	}
	mem = h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanDialogue {
		t.Fatal("cancel should leave planning")
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("cancel should clear the pending plan")
	}
}

func TestPrepareCodingPlanDialogueIgnoresOrdinaryRequests(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	for _, text := range []string{"fix the button label", "改为图形界面版", "规划模式是什么"} {
		next, stop := h.prepareCodingPlanDialogue(userID, text, "D:/repo", true, nil, nil)
		if stop != nil || next != text {
			t.Fatalf("ordinary request entered planning: %q stop=%v next=%q", text, stop != nil, next)
		}
	}
	if h.getStickyCodingWorkbenchMemory(userID).PlanDialogue {
		t.Fatal("ordinary requests must not open planning")
	}
}

func TestPatchCodingPlanAddsAndDeletesSteps(t *testing.T) {
	base := []*v2.TaskItem{
		{Index: 1, Title: "实现蛇的移动和吃食物", Description: "控制台逻辑"},
		{Index: 2, Title: "撞墙与自撞结束", Description: "判定失败"},
		{Index: 3, Title: "构建、逻辑测试与运行说明", Description: "cmake 构建并写 README"},
	}
	added, summary := patchCodingPlan(base, "需要有图形界面")
	if len(added) != 4 || !strings.Contains(summary, "图形界面") {
		t.Fatalf("add = %d %q", len(added), summary)
	}
	if added[2].Title != "图形界面" || strings.Contains(added[2].Description, "确认前不写文件") {
		t.Fatalf("graphical step should sit before verify, got %#v", added[2])
	}
	if added[0].Title != base[0].Title || added[1].Title != base[1].Title || added[3].Title != base[2].Title {
		t.Fatalf("add rewrote existing steps: %#v", added)
	}
	refined, summary := patchCodingPlan(added, "图形界面用 SDL")
	if len(refined) != 4 || !strings.Contains(refined[2].Description, "SDL") {
		t.Fatalf("refine should update the graphical step, steps=%d summary=%q desc=%q", len(refined), summary, refined[2].Description)
	}
	removed, summary := patchCodingPlan(refined, "去掉撞墙")
	if len(removed) != 3 || strings.Contains(summary, "没能") {
		t.Fatalf("delete = %d %q", len(removed), summary)
	}
	for _, task := range removed {
		if strings.Contains(task.Title, "撞墙") {
			t.Fatalf("collision step still present: %#v", removed)
		}
	}
}

func TestEnglishBuildRequestDoesNotRewriteTheVerifyStep(t *testing.T) {
	tasks := hostCodingPlanScaffold("plan first, then build a login form")
	added, _ := patchCodingPlan(tasks, "build the installer")
	if len(added) != 4 || added[3].Title != "Build and verify" {
		t.Fatalf("installer request rewrote the plan: %#v", added)
	}
	if strings.Contains(added[3].Description, "installer") {
		t.Fatalf("installer was written into verify: %q", added[3].Description)
	}
	if added[2].Title != "build installer" {
		t.Fatalf("new step = %#v", added[2])
	}
	refined, _ := patchCodingPlan(added, "verify should cover form errors")
	if len(refined) != 4 || !strings.Contains(refined[3].Description, "form errors") {
		t.Fatalf("verify follow-up did not update the closing step: %#v", refined)
	}
	if strings.Contains(refined[2].Description, "form errors") {
		t.Fatalf("verify follow-up rewrote the installer step: %q", refined[2].Description)
	}
}

func TestEnglishGoalDraftsEnglishSteps(t *testing.T) {
	goal := "plan first, then build a login form"
	tasks := hostCodingPlanScaffold(goal)
	if len(tasks) != 3 || tasks[0].Title != "Confirm the scope" || tasks[1].Title != "Implement the goal" || tasks[2].Title != "Build and verify" {
		t.Fatalf("english scaffold = %#v", tasks)
	}
	if codingPlanInsertAt(tasks) != 2 {
		t.Fatalf("insert slot = %d, want the place before Build and verify", codingPlanInsertAt(tasks))
	}
	h := &IMMessageHandler{}
	draft, reply, asked := h.draftCodingPlanDialogue(stickyTestUserID(t), goal, goal, "")
	if asked || len(draft) != 3 || draft[2].Title != "Build and verify" || !strings.Contains(reply, "draft") {
		t.Fatalf("english draft = asked %v reply %q tasks %#v", asked, reply, draft)
	}
	resp := h.runCodingPlanDialogueTurn(stickyTestUserID(t), "plan first", "", 0, nil, nil)
	if resp == nil || !strings.Contains(resp.Text, "what to build") {
		t.Fatalf("thin english request = %#v", resp)
	}
}

func TestFailedReviewTellsTheChat(t *testing.T) {
	app := &App{}
	manager := NewRemoteSessionManager(app)
	h := &IMMessageHandler{app: app, manager: manager}
	userID := stickyTestUserID(t)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 3
		m.PlanReviewRunning = true
		m.LastSummary = "已读完登录页"
	})
	h.planReviewLive.Store(userID, int64(3))
	session := manager.CreateAIBackgroundSession("规划评审", "D:/repo", nil)
	if session == nil {
		t.Fatal("background session was not created")
	}
	var got string
	prev := emitCodingPlanReviewChat
	emitCodingPlanReviewChat = func(_ *IMMessageHandler, id, text string) {
		if id == userID {
			got = text
		}
	}
	defer func() { emitCodingPlanReviewChat = prev }()

	h.failCodingPlanReview(userID, session.ID, 3, "规划评审中断了，方案没有定下来。")
	if !strings.Contains(got, "中断") {
		t.Fatalf("chat missed the failure: %q", got)
	}
	if h.codingPlanReviewIsLive(userID) || h.getStickyCodingWorkbenchMemory(userID).PlanReviewRunning {
		t.Fatal("a failed review stayed in flight")
	}
	if h.getStickyCodingWorkbenchMemory(userID).LastSummary != "已读完登录页" {
		t.Fatal("failure wiped the session summary")
	}
	got = ""
	h.planReviewLive.Store(userID, int64(4))
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanReviewSeq = 4
		m.PlanReviewRunning = true
	})
	h.failCodingPlanReview(userID, session.ID, 3, "旧评审")
	if got != "" {
		t.Fatalf("an old failure reached the chat: %q", got)
	}
	if !h.codingPlanReviewIsLive(userID) {
		t.Fatal("the old failure removed the newer review")
	}
}

func TestPlanInsertUsesTheStepTitleNotTheGoalText(t *testing.T) {
	tasks := hostCodingPlanScaffold("先规划再开发一个带表单和测试的登录页")
	if at := codingPlanInsertAt(tasks); at != 2 {
		t.Fatalf("insert slot = %d, want the place before 构建并验证", at)
	}
	added, _ := patchCodingPlan(tasks, "需要有图形界面")
	if len(added) != 4 || added[1].Title != "按目标实现" || added[2].Title != "图形界面" || added[3].Title != "构建并验证" {
		t.Fatalf("graphical step rewrote the draft: %#v", added)
	}
}

func TestPendingPlanQuestionDoesNotAddAStep(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.storeStickyPendingCodingPlan(userID, "先规划一下c++版贪吃蛇，确定后再开工", "plan", []*v2.TaskItem{
		{Index: 1, Title: "实现蛇的移动和吃食物", Description: "控制台逻辑"},
		{Index: 2, Title: "撞墙与自撞结束", Description: "判定失败"},
		{Index: 3, Title: "构建、逻辑测试与运行说明", Description: "cmake 构建并写 README"},
	})
	_, stop := h.prepareCodingPlanDialogue(userID, "这个方案怎么样", "D:/repo", true, nil, nil)
	if stop == nil || !strings.Contains(stop.Text, "没有改方案") {
		t.Fatalf("a question should not be written in as a step: %#v", stop)
	}
	pending, ok := h.loadStickyPendingCodingPlan(userID)
	if !ok || len(pending.Tasks) != 3 || strings.Contains(pending.Markdown, "这个方案怎么样") {
		t.Fatalf("question changed the plan:\n%s", pending.Markdown)
	}
}

func TestPatchCodingPlanKeepsUnmatchedRemovalAndFullPlan(t *testing.T) {
	base := []*v2.TaskItem{
		{Index: 1, Title: "实现蛇的移动和吃食物", Description: "控制台逻辑"},
		{Index: 2, Title: "撞墙与自撞结束", Description: "判定失败"},
		{Index: 3, Title: "构建、逻辑测试与运行说明", Description: "cmake 构建并写 README"},
	}
	kept, summary := patchCodingPlan(base, "去掉计分")
	if len(kept) != 3 || !strings.Contains(summary, "没有删") {
		t.Fatalf("unmatched delete = %d %q", len(kept), summary)
	}
	if codingPlanFeedbackFocus("申请登录接口") != "申请登录接口" {
		t.Fatalf("focus stripped a character inside 申请: %q", codingPlanFeedbackFocus("申请登录接口"))
	}
	if got := codingPlanFeedbackFocus("把图形界面改成SDL"); !strings.Contains(got, "图形界面") || strings.Contains(got, "把") {
		t.Fatalf("focus = %q", got)
	}
	refined, _ := patchCodingPlan(append(cloneCodingWorkbenchTasks(base), &v2.TaskItem{Title: "图形界面", Description: "窗口"}), "试一下图形界面")
	if len(refined) != 4 || refined[3].Title != "图形界面" || !strings.Contains(refined[3].Description, "试一下图形界面") {
		t.Fatalf("mention of an existing step should update it: %#v", refined)
	}
	full := []*v2.TaskItem{
		{Title: "一步"}, {Title: "二步"}, {Title: "三步"}, {Title: "四步"}, {Title: "五步"},
		{Title: "构建并验证"},
	}
	folded, summary := patchCodingPlan(full, "需要有图形界面")
	if len(folded) != 6 || !strings.Contains(folded[4].Description, "需要有图形界面") || !strings.Contains(summary, "五步") {
		t.Fatalf("full plan should keep the change on the last implementation step: %q %#v", summary, folded)
	}
}

func TestModelDeleteDoesNotApplyToAnAdd(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Title: "实现蛇的移动和吃食物"},
		{Title: "撞墙与自撞结束"},
		{Title: "构建、逻辑测试与运行说明"},
	}
	if codingPlanModelOpAgrees(tasks, "delete", 1, nil, "需要有图形界面") {
		t.Fatal("adding a GUI must not accept a model delete")
	}
	if !codingPlanModelOpAgrees(tasks, "insert", 0, &v2.TaskItem{Title: "图形界面", Description: "SDL 窗口"}, "需要有图形界面") {
		t.Fatal("an insert about the requested GUI should be accepted")
	}
	if !codingPlanHostPatchConfident(tasks, "需要有图形界面") {
		t.Fatal("a short add should be patched locally")
	}
	withGUI := append(cloneCodingWorkbenchTasks(tasks), &v2.TaskItem{Title: "图形界面"})
	if codingPlanModelOpAgrees(withGUI, "insert", 0, &v2.TaskItem{Title: "图形界面"}, "图形界面用 SDL") {
		t.Fatal("a sentence about an existing step must not insert a second copy")
	}
	renamed, _, ok := applyCodingPlanOp(tasks, "update", 1, &v2.TaskItem{Title: "按已理解需求实现并验证", Description: "改成图形界面版本"})
	if !ok || renamed[0].Title != "实现蛇的移动和吃食物" {
		t.Fatalf("an update must not replace the step title: %#v", renamed)
	}
}

func TestCodingPlanRevisionDropsUnrelatedRewrite(t *testing.T) {
	current := []*v2.TaskItem{
		{Title: "实现蛇的移动和吃食物"},
		{Title: "撞墙与自撞结束"},
		{Title: "构建、逻辑测试与运行说明"},
	}
	rewrite := []*v2.TaskItem{
		{Title: "阅读现有实现并确认改动范围", Description: "需要有图形界面"},
		{Title: "按已理解需求实现并验证", Description: "改成图形界面版本"},
	}
	if !codingPlanRevisionDropsSteps(current, rewrite, "需要有图形界面") {
		t.Fatal("a two-step rewrite that mentions the GUI must not replace the current plan")
	}
	kept := append(cloneCodingWorkbenchTasks(current), &v2.TaskItem{Title: "图形界面", Description: "SDL 窗口"})
	if codingPlanRevisionDropsSteps(current, kept, "需要有图形界面") {
		t.Fatal("a plan that keeps every current title is a valid revision")
	}
}

func TestParseCodingPlanPatch(t *testing.T) {
	op, index, patch, reply, ok := parseCodingPlanPatch(`{"action":"patch","op":"insert","index":0,"title":"图形界面","description":"SDL 窗口","reply":"加上窗口"}`)
	if !ok || op != "insert" || index != 0 || patch == nil || patch.Title != "图形界面" || reply != "加上窗口" {
		t.Fatalf("patch parse op=%s index=%d patch=%#v reply=%q ok=%v", op, index, patch, reply, ok)
	}
	if _, _, _, _, ok := parseCodingPlanPatch(`{"action":"propose","reply":"整份替换","steps":[]}`); ok {
		t.Fatal("a full proposal is not a patch")
	}
}

func TestParseCodingPlanDialogue(t *testing.T) {
	tasks, reply, asked, ok := parseCodingPlanDialogue(`{"action":"ask","reply":"登录要接哪家账号？","steps":[]}`)
	if !ok || !asked || reply == "" || len(tasks) != 0 {
		t.Fatalf("ask parse = tasks %d reply %q asked %v ok %v", len(tasks), reply, asked, ok)
	}
	tasks, reply, asked, ok = parseCodingPlanDialogue("```json\n" + `{"action":"propose","reply":"按表单登录来规划","steps":[{"title":"读现状","description":"看登录入口"},{"title":"实现","description":"加表单"}]}` + "\n```")
	if !ok || asked || len(tasks) != 2 || reply == "" {
		t.Fatalf("propose parse = tasks %d reply %q asked %v ok %v", len(tasks), reply, asked, ok)
	}
}

func TestSelfReviewIssueUpdatesFilesWithoutMetaProse(t *testing.T) {
	issues := func(raw string) []codingPlanReviewIssue {
		_, got, parsed := parseCodingPlanSelfReview(raw)
		if !parsed {
			t.Fatalf("review did not parse: %s", raw)
		}
		return got
	}
	filesOnly := issues(`{"ok":false,"issues":[{"op":"update","target":"T3","files":["src/a.cpp","tests/a_test.cpp"]}]}`)
	if len(filesOnly) != 1 || len(filesOnly[0].Files) != 2 {
		t.Fatalf("files-only issue lost its files: %#v", filesOnly)
	}
	tasks := []*v2.TaskItem{
		{Index: 1, Title: "定位已知问题", Description: "汇总缺陷", Kind: "explore"},
		{Index: 2, Title: "核验状态", Description: "分类", Kind: "explore"},
		{Index: 3, Title: "修复可处理的已知问题", Description: "依据 T2 的分类结果逐条修复。", Kind: "implement", Files: []string{"docs/KNOWN_ISSUES.md", "README.md"}, DependsOn: []int{2}},
	}
	next, _, applied := applyCodingPlanReviewIssue(tasks, filesOnly[0])
	if !applied || len(next[2].Files) != 2 || next[2].Files[0] != "src/a.cpp" {
		t.Fatalf("files-only update did not apply: %#v", next[2])
	}
	if next[2].Description != tasks[2].Description {
		t.Fatalf("files-only update changed description: %q", next[2].Description)
	}
	if _, _, again := applyCodingPlanReviewIssue(next, filesOnly[0]); again {
		t.Fatal("repeating an identical files update must be a no-op")
	}
	csv := issues(`{"ok":false,"issues":[{"op":"update","target":"T3","change":"每条修复注明验证方式","files":"src/b.cpp, tests/b_test.cpp"}]}`)
	if len(csv) != 1 || len(csv[0].Files) != 2 || csv[0].Files[1] != "tests/b_test.cpp" {
		t.Fatalf("comma-separated files string not parsed: %#v", csv)
	}
	updated, _, applied := applyCodingPlanReviewIssue(tasks, csv[0])
	if !applied || len(updated[2].Files) != 2 || updated[2].Files[0] != "src/b.cpp" || !strings.Contains(updated[2].Description, "每条修复注明验证方式") {
		t.Fatalf("combined update lost change or files: %#v", updated[2])
	}
	inserted, _, applied := applyCodingPlanReviewIssue(tasks, codingPlanReviewIssue{Op: "insert", Target: "T3", Change: "补充回归测试", Files: []string{"tests/reg.cpp"}})
	if !applied || inserted[2].Title != "补充回归测试" || len(inserted[2].Files) != 1 || inserted[2].Files[0] != "tests/reg.cpp" {
		t.Fatalf("insert lost files: applied=%v %#v", applied, inserted)
	}
}

func TestSelfReviewPromptStatesExecutorChangeAndFilesContract(t *testing.T) {
	for _, marker := range []string{`"files"`, "NEVER meta-instructions", "never phrases like"} {
		if !strings.Contains(codingPlanSelfReviewSystemPrompt, marker) {
			t.Fatalf("self-review prompt missing %q", marker)
		}
	}
}

func TestExecutionPlanFullBriefSurvivesResumeRoundTrip(t *testing.T) {
	bodyNow := "依据 T2 的分类结果，对「本机可复现且可修」的问题逐条实施修复：修改对应源码、构建脚本或测试。修改遵循最小改动原则，不顺手重构无关代码；每处修复在提交说明中关联问题编号。无法处理的条目一律不改动代码，仅记录。预期涉及文件以 T2 确认的路径为准，主要为 docs/T1_sdk_audit_defects.md、tests/ops_parity_test.cpp 与 README.md。"
	metaChange := "删除描述中残留的评审意见（「Files 字段不能只列…会限制真正可修问题的代码修改」），将 Files 从仅 docs/KNOWN_ISSUES.md、README.md 改为以 T2 决策表确认的实际修复路径为准，并明确可包含源码、构建脚本、测试文件与文档；同时要求每条修复注明对应问题编号及验证方式。"
	tasks := []*v2.TaskItem{
		{Index: 1, Title: "定位已知问题清单", Description: "搜索已知问题记录", Kind: "explore"},
		{Index: 2, Title: "核验每条问题的真实状态", Description: "核对每条候选问题", Kind: "explore"},
		{Index: 3, Title: "修复可处理的已知问题", Description: metaChange + "\n" + bodyNow + "\n\n## Overall request\n修复已知问题", Kind: "implement", Files: []string{"docs/KNOWN_ISSUES.md", "README.md"}, DependsOn: []int{2}},
		{Index: 4, Title: "回归验证", Description: "运行 SDK 构建与端到端测试", Kind: "verify", DependsOn: []int{3}},
	}
	tasks = finalizeCodingWorkbenchTasks(tasks, "修复已知问题")
	mem := stickyCodingWorkbenchMemory{
		ExecutionPlan:  formatCodingExecutionPlanMarkdown("修复已知问题", tasks, "> ⚠ 自审未通过：模型 在 3 轮内未通过审查（问题 6 条）。请检查步骤后再采用或退回修改。"),
		PlanRunStarted: true,
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: tasks[0].Title, Status: codingStepPassed},
			{Index: 2, Title: tasks[1].Title, Status: codingStepPassed},
			{Index: 3, Title: tasks[2].Title, Status: codingStepFailed},
			{Index: 4, Title: tasks[3].Title, Status: codingStepPending},
		},
	}
	selected, ok := selectIncompleteCodingPlanTasks("继续", mem)
	if !ok || len(selected) != 2 || selected[0].Index != 3 {
		t.Fatalf("resume selection failed: ok=%v tasks=%#v", ok, selected)
	}
	gotDesc := selected[0].Description
	if !strings.Contains(gotDesc, metaChange) || !strings.Contains(gotDesc, "主要为 docs/T1_sdk_audit_defects.md、tests/ops_parity_test.cpp 与 README.md。") {
		t.Fatalf("resumed step lost its body after the first line: %q", gotDesc)
	}
	if strings.Contains(gotDesc, "## Overall request") {
		t.Fatalf("execution brief kept the injected footer: %q", gotDesc)
	}
	// Long briefs must also survive without the 300-rune display cut or mid-word chop.
	longBody := strings.Repeat("长", 320) + "尾部标记DONE"
	tasks2 := []*v2.TaskItem{
		{Index: 1, Title: "第一步", Description: "做一"},
		{Index: 2, Title: "第二步", Description: longBody},
	}
	fullMD := formatCodingExecutionPlanMarkdown("目标", tasks2)
	parsed := parseCodingWorkbenchPlan(fullMD)
	if len(parsed) != 2 || !strings.Contains(parsed[1].Description, "尾部标记DONE") {
		t.Fatalf("persisted execution plan still truncates at 300 runes: %#v", parsed)
	}
}

func TestStoreStickyPendingCodingPlanPersistsFullExecutionBrief(t *testing.T) {
	body := strings.Repeat("原", 360) + "尾部标记DONE"
	tasks := []*v2.TaskItem{
		{Index: 1, Title: "定位问题", Description: "先列出问题", Kind: "explore"},
		{Index: 2, Title: "修复可处理的已知问题", Description: body, Kind: "implement", Files: []string{"src/a.cpp", "tests/a_test.cpp"}, DependsOn: []int{1}},
	}
	cardMD := formatCodingWorkbenchPlanMarkdown("修复已知问题", tasks)
	if strings.Contains(cardMD, "尾部标记DONE") {
		t.Fatal("precondition: compact card markdown should cut the 360-rune brief")
	}
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.storeStickyPendingCodingPlan(userID, "修复已知问题", cardMD, tasks)
	h.updateStickyCodingWorkbenchMemory(userID, func(m *stickyCodingWorkbenchMemory) {
		m.PlanRunStarted = true
		m.StepStatuses = []codingWorkbenchStepStatus{
			{Index: 1, Title: tasks[0].Title, Status: codingStepPassed},
			{Index: 2, Title: tasks[1].Title, Status: codingStepFailed},
		}
	})
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if !strings.Contains(mem.ExecutionPlan, "尾部标记DONE") {
		t.Fatalf("stored ExecutionPlan lost full brief: %q", mem.ExecutionPlan)
	}
	selected, ok := selectIncompleteCodingPlanTasks("继续", mem)
	if !ok || len(selected) != 1 || selected[0].Index != 2 {
		t.Fatalf("resume did not select the failed step: ok=%v %#v", ok, selected)
	}
	if !strings.Contains(selected[0].Description, "尾部标记DONE") {
		t.Fatalf("resumed task description is still display-truncated: %q", selected[0].Description)
	}
	if len(selected[0].Files) != 2 || selected[0].Files[1] != "tests/a_test.cpp" {
		t.Fatalf("resumed task files drifted: %#v", selected[0].Files)
	}
}

func TestPersistedExecutionPlanMarkdownKeepsOpaquePlaceholders(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Index: 1, Title: "定位", Description: "读现状", Files: []string{"a.go"}},
		{Index: 2, Title: "实现", Description: strings.Repeat("长", 320) + "尾部", Files: []string{"b.go"}},
	}
	for _, placeholder := range []string{"plan", "旧方案", "### T1: inspect"} {
		got := persistedExecutionPlanMarkdown("goal", placeholder, tasks)
		if placeholder != "### T1: inspect" && got != placeholder {
			t.Fatalf("placeholder %q changed to %q", placeholder, got)
		}
		if placeholder == "### T1: inspect" && !strings.Contains(got, "尾部") {
			t.Fatalf("real heading markdown did not expand full brief: %q", got)
		}
	}
	if got := persistedExecutionPlanMarkdown("goal", "", tasks); got != "" {
		t.Fatalf("empty markdown must return empty (caller skips write), got %q", got)
	}
}

func TestPlanSelfReviewMaterialShowsFullBriefNotCardCut(t *testing.T) {
	var gotPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if json.Unmarshal(body, &req) == nil {
			for _, m := range req.Messages {
				if m.Role == "user" {
					gotPrompt = m.Content
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	}))
	defer srv.Close()

	app := newTaskLLMTestApp(t)
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	providers := append([]corelib.MaclawLLMProvider(nil), cfg.MaclawLLMProviders...)
	for i := range providers {
		if providers[i].ID == "local" {
			providers[i].URL = srv.URL + "/v1"
			providers[i].Key = "test-key"
		}
	}
	if err := app.SaveMaclawLLMProviders(providers, cfg.MaclawLLMCurrentProvider); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	saveCodingProfiles(t, app,
		corelib.MaclawLLMProfile{ProviderID: "local", Model: "review-model"},
		corelib.MaclawLLMProfile{ProviderID: "local", Model: "coding-model"})
	h := &IMMessageHandler{app: app, client: &http.Client{Timeout: 10 * time.Second}}

	full := strings.Repeat("步", 340) + "完整结尾标记"
	tasks := []*v2.TaskItem{
		{Index: 1, Title: "修复问题", Description: full, Kind: "implement", Files: []string{"src/a.cpp"}},
		{Index: 2, Title: "验证", Description: "跑测试", Kind: "verify"},
	}
	_, _, stopReason := h.callCodingPlanSelfReview("desktop-user:review-full", "修复已知问题", "", tasks)
	if stopReason != "" && stopReason != "ok" && stopReason != "success" {
		t.Fatalf("self-review call failed: stopReason=%q prompt=%q", stopReason, gotPrompt)
	}
	if gotPrompt == "" {
		t.Fatal("self-review HTTP endpoint was not called")
	}
	if !strings.Contains(gotPrompt, "完整结尾标记") || !strings.Contains(gotPrompt, "Files: src/a.cpp") {
		t.Fatalf("review prompt still cuts at the 300-rune card display: %q", gotPrompt)
	}
}
