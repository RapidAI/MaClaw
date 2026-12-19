package guiapp

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/goal"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func goalManageClassification() *intent.ClassificationResult {
	return &intent.ClassificationResult{
		Primary:    intent.LabelGoalManage,
		Confidence: .98,
		ToolNames:  []string{"goal"},
	}
}

func TestIMSemanticGoalUsesClosedHostAdapter(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelGoalManage)}
	h.semanticTrustedGoal = func(userID, objective, status, note string) (string, error) {
		t.Fatalf("planning must not execute the manager user=%q objective=%q", userID, objective)
		return "", nil
	}
	registerBuiltinTools(h.registry, h)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "长期目标", "lansenger", "root-goal", "turn-goal", goalManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	selection := surface.plan.Selections[0]
	if selection.AdapterName != semanticTrustedGoalAdapter || selection.FitProof.MatchedCapability != tool.CapabilityGoalManageLongRunning {
		t.Fatalf("selection=%+v", selection)
	}
	if !semanticSelectionRequiresReceipt(selection) || !semanticBuiltinLocalMutationSelection(selection) {
		t.Fatalf("goal must use the local mutation receipt: %+v", selection.Effects)
	}
	definition := defs[0]["function"].(map[string]interface{})
	name := extractToolName(defs[0])
	assertManagedModelName(t, name, definition, selection, "goal")
	properties := definition["parameters"].(map[string]interface{})["properties"].(map[string]interface{})
	if _, ok := properties["objective"]; !ok || len(properties) != 3 {
		t.Fatalf("goal schema=%#v", properties)
	}
	for _, forbidden := range []string{
		"action", "token_budget", "max_turns", "acceptance_criteria", "project_path",
		"pause", "resume", "goal_id", "channel", "destination", "group_name",
	} {
		if _, exists := properties[forbidden]; exists {
			t.Fatalf("model-facing goal schema exposed %q: %#v", forbidden, properties)
		}
	}
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool(semanticTrustedGoalAdapter, `{}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("direct adapter call=%q", got)
	}
	if got := cb.ExecuteTool(name, `{"action":"pause","token_budget":100}`); !strings.Contains(got, "parameter_unknown_field") && !strings.Contains(got, "parameter_reserved_field") {
		t.Fatalf("forged pause fields=%q", got)
	}
}

func TestIMSemanticGoalExecutesFieldPresenceWithoutContinuation(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelGoalManage)}
	var seenObjective, seenStatus, seenNote string
	h.semanticTrustedGoal = func(userID, objective, status, note string) (string, error) {
		if userID != "user-1" {
			t.Fatalf("principal=%q", userID)
		}
		seenObjective, seenStatus, seenNote = objective, status, note
		return "目标已创建: ship the slice\nGoal ID: g1\n状态: active", nil
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "长期目标", "lansenger", "root-goal-exec", "turn-goal-exec", goalManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	got := cb.ExecuteTool(name, `{"objective":"ship the slice"}`)
	if !strings.Contains(got, "目标已创建") || strings.Contains(got, "系统将自动持续推进") {
		t.Fatalf("bound goal=%q", got)
	}
	if seenObjective != "ship the slice" || seenStatus != "" || seenNote != "" {
		t.Fatalf("dispatch objective=%q status=%q note=%q", seenObjective, seenStatus, seenNote)
	}
	if replay := cb.ExecuteTool(name, `{"objective":"ship the slice"}`); !strings.Contains(replay, "invocation_grant_replayed") {
		t.Fatalf("replay=%q", replay)
	}
}

func TestIMSemanticGoalRejectsFieldPresenceAndDeliveryTokens(t *testing.T) {
	h := &IMMessageHandler{registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelGoalManage)}
	h.semanticTrustedGoal = func(string, string, string, string) (string, error) {
		return "目标已创建: x [file_base64:abc]", nil
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "长期目标", "lansenger", "root-goal-both", "turn-goal-both", goalManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool(name, `{"note":"done"}`); !strings.Contains(got, "trusted_goal_field_presence_rejected") {
		t.Fatalf("note without status=%q", got)
	}

	defs, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-1", "长期目标", "lansenger", "root-goal-token", "turn-goal-token", goalManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("second defs=%#v handled=%v err=%v", defs, handled, err)
	}
	name = extractToolName(defs[0])
	cb = &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	if got := cb.ExecuteTool(name, `{}`); !strings.Contains(got, "trusted_goal_delivery_token") {
		t.Fatalf("delivery token=%q", got)
	}
	if _, err := h.administerTrustedGoal("", "", "", ""); err == nil || !strings.Contains(err.Error(), "trusted_goal_principal_required") {
		t.Fatalf("missing principal err=%v", err)
	}
}

func TestIMSemanticGoalIsolatesByPrincipalWithoutLastUserFallback(t *testing.T) {
	h := &IMMessageHandler{goalStore: goal.NewStore(""), lastUserID: "desktop-user"}
	created, err := h.administerTrustedGoal("user-1", "ship the slice", "", "")
	if err != nil || !strings.Contains(created, "目标已创建") {
		t.Fatalf("create=%q err=%v", created, err)
	}
	if strings.Contains(created, "系统将自动持续推进") || strings.Contains(created, "最大轮次") {
		t.Fatalf("create leaked continuation: %q", created)
	}
	if _, err := h.administerTrustedGoal("user-1", "another", "", ""); err == nil || !strings.Contains(err.Error(), "trusted_goal_already_active") {
		t.Fatalf("second create err=%v", err)
	}
	other, err := h.administerTrustedGoal("user-2", "", "", "")
	if err != nil || !strings.Contains(other, "当前没有目标") {
		t.Fatalf("user-2 get=%q err=%v", other, err)
	}
	desktop, err := h.administerTrustedGoal("desktop-user", "", "", "")
	if err != nil || !strings.Contains(desktop, "当前没有目标") {
		t.Fatalf("lastUserID fallback leaked=%q err=%v", desktop, err)
	}
	ended, err := h.administerTrustedGoal("user-1", "", "completed", "done")
	if err != nil || !strings.Contains(ended, "complete") {
		t.Fatalf("complete=%q err=%v", ended, err)
	}
	if _, err := h.administerTrustedGoal("user-1", "", "pause", ""); err == nil {
		t.Fatal("pause must fail closed")
	}
}

func TestSemanticTrustedGoalTerminalUpdateEmitsCloseout(t *testing.T) {
	app, store, engine := newGoalBarApp(t)
	const userID = "desktop-user"
	h := app.imHandler
	t.Cleanup(func() { h.clearStickyCodingWorkbenchMemory(userID) })
	if _, err := store.Set(userID, "ship it"); err != nil {
		t.Fatal(err)
	}
	var notices []struct {
		user    string
		text    string
		asError bool
	}
	engine.noticeObserver = func(user, text string, asError bool) {
		notices = append(notices, struct {
			user    string
			text    string
			asError bool
		}{user, text, asError})
	}

	if _, err := h.administerTrustedGoal(userID, "", "complete", "baseline frozen"); err != nil {
		t.Fatalf("complete err=%v", err)
	}
	// The terminal-transition closeout is the shared goal report: an
	// English-shaped "Goal completed" receipt carrying the objective and
	// the summary, emitted exactly once and not as an error (the same
	// report goal_bar pins).
	if len(notices) != 1 || notices[0].asError || notices[0].user != userID ||
		!strings.Contains(notices[0].text, "Goal completed") || !strings.Contains(notices[0].text, "baseline frozen") {
		t.Fatalf("completion closeout = %+v", notices)
	}
	if _, err := store.Set("desktop-user-b", "ship it too"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.administerTrustedGoal("desktop-user-b", "", "failed", "构建过不了"); err != nil {
		t.Fatalf("fail err=%v", err)
	}
	if len(notices) != 2 || !notices[1].asError || notices[1].user != "desktop-user-b" ||
		!strings.Contains(notices[1].text, "Goal failed") || !strings.Contains(notices[1].text, "构建过不了") {
		t.Fatalf("failure closeout = %+v", notices)
	}
}

// TestTrustedGoalStatusVocabulary pins the vocabulary at this host: the schema
// advertises only the lifecycle names, the aliases still reach them, and an
// invented status is refused by the real administer path with a refusal that
// names the canonical set. The vocabulary lives with the type in the goal
// package, so this host cannot drift from the agent-service surface.
func TestTrustedGoalStatusVocabulary(t *testing.T) {
	schema := semanticTrustedGoalInvocationSchema()
	properties, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("goal schema has no properties: %#v", schema)
	}
	status, ok := properties["status"].(map[string]interface{})
	if !ok {
		t.Fatalf("goal schema has no status property: %#v", properties)
	}
	enum, ok := status["enum"].([]string)
	if !ok || len(enum) == 0 {
		t.Fatalf("status must publish a non-empty enum, got %#v", status["enum"])
	}
	for _, name := range enum {
		canonical, ok := semanticTrustedGoalStatus(name)
		if !ok || canonical != goal.Status(name) {
			t.Fatalf("schema advertises status %q, but the parser maps it to (%q, %v)", name, canonical, ok)
		}
	}
	for sent, want := range map[string]goal.Status{"completed": goal.StatusComplete, "fail": goal.StatusFailed} {
		canonical, ok := semanticTrustedGoalStatus(sent)
		if !ok || canonical != want {
			t.Fatalf("alias %q maps to (%q, %v), want %q", sent, canonical, ok, want)
		}
	}
	h := &IMMessageHandler{goalStore: goal.NewStore(t.TempDir())}
	// Through a real prior goal, an invented status must be refused with the
	// canonical vocabulary named, so the first failure can redirect the turn.
	if _, err := h.administerTrustedGoal("user-1", "ship the slice", "", ""); err != nil {
		t.Fatalf("seed goal create=%v", err)
	}
	for _, invented := range []string{"paused", "budget_limited", "done"} {
		_, err := h.administerTrustedGoal("user-1", "", invented, "")
		if err == nil || !strings.Contains(err.Error(), "trusted_goal_status_rejected") {
			t.Fatalf("status %q = %v, want trusted_goal_status_rejected", invented, err)
		}
		for _, valid := range goal.StatusOptions() {
			if !strings.Contains(err.Error(), valid) {
				t.Fatalf("refusal for %q = %v does not mention %q", invented, err, valid)
			}
		}
	}
}

// TestSemanticTrustedGoalFailedUpdateRetiresChecklistAndEmitsState pins the
// failure closeout through the trusted goal adapter: the row turns failed with
// its verdict recorded, the live step checklist is retired, the armed
// continuation is dropped, and the goal bar receives the state change the
// masked path used to skip.
func TestSemanticTrustedGoalFailedUpdateRetiresChecklistAndEmitsState(t *testing.T) {
	app, store, engine := newGoalBarApp(t)
	app.ctx = context.WithValue(context.Background(), "events", true)
	const userID = "desktop-user"
	h := app.imHandler
	t.Cleanup(func() { h.clearStickyCodingWorkbenchMemory(userID) })
	g, err := store.Set(userID, "ship it")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SavePlan(userID, g.GoalID, "freeze the baseline", []goal.Step{{Index: 1, Title: "freeze baseline"}}, []string{"baseline frozen"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStep(userID, g.GoalID, 1, goal.StepDone, "baseline frozen"); err != nil {
		t.Fatal(err)
	}
	h.storeStickyCodingWorkbenchMemory(userID, stickyCodingWorkbenchMemory{
		Kind:                   "local",
		ExecutionPlan:          "### T1: freeze baseline",
		RequirementRestatement: "ship it",
		PlanRunStarted:         true,
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "freeze baseline", Status: codingStepPassed},
		},
	})
	var states []map[string]interface{}
	app.testEmit = func(name string, data ...interface{}) {
		if name != "goal-state-changed" || len(data) == 0 {
			return
		}
		if payload, ok := data[0].(map[string]interface{}); ok {
			states = append(states, payload)
		}
	}
	engine.scheduleDelayed(userID, g.GoalID)
	if _, err := h.administerTrustedGoal(userID, "", "failed", "构建过不了"); err != nil {
		t.Fatalf("fail err=%v", err)
	}
	stored := store.Get(userID)
	if stored == nil || stored.Status != goal.StatusFailed || stored.LastFailure != "构建过不了" {
		t.Fatalf("stored = %+v", stored)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if len(mem.StepStatuses) != 0 || mem.PlanRunStarted || mem.ExecutionPlan != "" || mem.RequirementRestatement != "" {
		t.Fatalf("failed goal left a live checklist: %+v", mem)
	}
	if goalBarPending(engine, userID) {
		t.Fatal("failed goal kept a continuation timer armed")
	}
	if len(states) == 0 {
		t.Fatal("trusted goal failure emitted no goal-state-changed event")
	}
	last := states[len(states)-1]
	if last["status"] != string(goal.StatusFailed) || last["user_id"] != userID {
		t.Fatalf("goal-state-changed payload = %#v", last)
	}
}

// TestSemanticTrustedGoalLifecycleUpdateEndsGoalTurn pins the structured
// closeout through the semantic call boundary: a landed complete/failed update
// ends the goal turn so the working-state done-check cannot push another round
// at a stopped goal, while a read-only get leaves the turn open.
func TestSemanticTrustedGoalLifecycleUpdateEndsGoalTurn(t *testing.T) {
	store := goal.NewStore("")
	const userID = "user-1"
	h := &IMMessageHandler{goalStore: store, registry: NewToolRegistry(), unifiedClassifier: semanticClassifierForLabel(t, intent.LabelGoalManage)}

	if _, err := store.Set(userID, "ship the slice"); err != nil {
		t.Fatal(err)
	}
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		userID, "长期目标", "lansenger", "root-goal-update", "turn-goal-update", goalManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	name := extractToolName(defs[0])
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	epoch := cb.BeginToolSurfaceEpoch(0)
	failed := cb.ExecuteToolCallWithContext(name, `{"status":"failed","note":"构建过不了"}`, "call-goal-fail", agent.ToolCallExecutionContext{SurfaceEpoch: epoch})
	if failed.Outcome != agent.ToolExecutionOutcomeOK || !failed.EndsGoalTurn {
		t.Fatalf("trusted goal failed update = %+v", failed)
	}

	if _, err := store.Set("user-2", "ship it"); err != nil {
		t.Fatal(err)
	}
	defs, surface, handled, err = h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-2", "长期目标", "lansenger", "root-goal-get", "turn-goal-get", goalManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 1 {
		t.Fatalf("read defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}
	readCB := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}
	readEpoch := readCB.BeginToolSurfaceEpoch(0)
	got := readCB.ExecuteToolCallWithContext(extractToolName(defs[0]), `{}`, "call-goal-get", agent.ToolCallExecutionContext{SurfaceEpoch: readEpoch})
	if got.Outcome != agent.ToolExecutionOutcomeOK || got.EndsGoalTurn {
		t.Fatalf("trusted goal get = %+v", got)
	}
}
