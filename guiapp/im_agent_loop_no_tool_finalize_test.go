package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/goal"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	workflow "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestNoToolRecoverPromptsForStructuredExecutionRequirement(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: 1}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "fix failing tests"},
	}

	result := h.handleAgentLoopNoToolRecover(agentLoopNoToolRecoverOptions{
		MessageContent:        "looking at the request",
		TrimmedVisibleContent: "looking at the request",
		Phase:                 phase,
		Conversation:          conversation,
		RequiresExecution:     true,
	})

	if !result.ContinueLoop {
		t.Fatal("expected no-tool execution prompt to continue loop")
	}
	if !phase.NoToolActionPrompted {
		t.Fatal("expected phase to record execution prompt injection")
	}
	if len(result.Conversation) != len(conversation)+1 {
		t.Fatalf("conversation len = %d, want %d", len(result.Conversation), len(conversation)+1)
	}
	systemMsg, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || systemMsg["role"] != "system" || !strings.Contains(systemMsg["content"], "[Execution requirement]") {
		t.Fatalf("last message = %#v, want execution requirement system prompt", result.Conversation[len(result.Conversation)-1])
	}
}

func TestNoToolRecoverDoesNotPromptForNonExecutionChat(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: 1}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "explain this idea"},
	}

	result := h.handleAgentLoopNoToolRecover(agentLoopNoToolRecoverOptions{
		MessageContent:        "here is the explanation",
		TrimmedVisibleContent: "here is the explanation",
		Phase:                 phase,
		Conversation:          conversation,
		RequiresExecution:     false,
	})

	if result.ContinueLoop || result.Response != nil {
		t.Fatalf("result = %+v, want ordinary finalization path", result)
	}
	if phase.NoToolActionPrompted {
		t.Fatal("non-execution chat should not mark execution prompt injected")
	}
	if len(result.Conversation) != len(conversation) {
		t.Fatalf("conversation len = %d, want unchanged %d", len(result.Conversation), len(conversation))
	}
}

func TestNoToolRecoverDoesNotPromptForCompletedSummary(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: 1}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "\u751f\u6210 pdf \u53d1\u6211"},
	}

	result := h.handleAgentLoopNoToolRecover(agentLoopNoToolRecoverOptions{
		UserText:              "\u751f\u6210 pdf \u53d1\u6211",
		MessageContent:        "\u5df2\u5b8c\u6210\uff0c\u4ee5\u4e0b\u662f\u603b\u7ed3\uff1a2025 \u5e74 AI \u8d8b\u52bf\u96c6\u4e2d\u5728\u591a\u6a21\u6001\u3001Agent \u4e0e\u5c0f\u578b\u5316\u90e8\u7f72\u3002",
		TrimmedVisibleContent: "\u5df2\u5b8c\u6210\uff0c\u4ee5\u4e0b\u662f\u603b\u7ed3\uff1a2025 \u5e74 AI \u8d8b\u52bf\u96c6\u4e2d\u5728\u591a\u6a21\u6001\u3001Agent \u4e0e\u5c0f\u578b\u5316\u90e8\u7f72\u3002",
		Phase:                 phase,
		Conversation:          conversation,
		RequiresExecution:     true,
	})

	if result.ContinueLoop || result.Response != nil {
		t.Fatalf("result = %+v, want ordinary finalization path", result)
	}
	if phase.NoToolActionPrompted {
		t.Fatal("completed summary should not mark execution prompt injected")
	}
}

func TestNoToolRecoverPromptsLocalStoredInfoRecall(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: 1}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "\u77e5\u9053api2\u670d\u52a1\u5668\u4fe1\u606f\u5417\uff1f"},
	}

	result := h.handleAgentLoopNoToolRecover(agentLoopNoToolRecoverOptions{
		UserText:              "\u77e5\u9053api2\u670d\u52a1\u5668\u4fe1\u606f\u5417\uff1f",
		MessageContent:        "\u6839\u636e\u8bb0\u5fc6\uff0c\u5f53\u524d\u6ca1\u6709\u5173\u4e8eapi2\u670d\u52a1\u5668\u7684\u5b58\u50a8\u4fe1\u606f\u3002",
		TrimmedVisibleContent: "\u6839\u636e\u8bb0\u5fc6\uff0c\u5f53\u524d\u6ca1\u6709\u5173\u4e8eapi2\u670d\u52a1\u5668\u7684\u5b58\u50a8\u4fe1\u606f\u3002",
		Phase:                 phase,
		Conversation:          conversation,
	})

	if !result.ContinueLoop {
		t.Fatal("expected local stored info no-tool answer to continue loop")
	}
	if !phase.LocalInfoRecallPrompted {
		t.Fatal("expected phase to record local info recall prompt")
	}
	systemMsg, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || systemMsg["role"] != "system" {
		t.Fatalf("last message = %#v, want system prompt", result.Conversation[len(result.Conversation)-1])
	}
	for _, want := range []string{"memory(action=\"recall\")", "knowledge_search"} {
		if !strings.Contains(systemMsg["content"], want) {
			t.Fatalf("local info recall prompt missing %q:\n%s", want, systemMsg["content"])
		}
	}
}

func TestGoalExecuteProseStopContinuesUntilTheStepIsRecorded(t *testing.T) {
	store := goal.NewStore("")
	userID := "goal-loop-hold"
	g, err := store.Set(userID, "实现登录")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SavePlan(userID, g.GoalID, "交付登录", []goal.Step{{Title: "检查环境"}}, []string{"可以登录"}); err != nil {
		t.Fatal(err)
	}
	engine := NewGoalContinuationEngine(store, nil)
	engine.noteContinuationExpect(userID, store.Get(userID))
	h := &IMMessageHandler{app: &App{goalContinuation: engine}}
	phase := &agentLoopPhase{}
	essay := "DrawEllipse takes center x,y,radiusH,radiusV — but"
	stop := func(p *agentLoopPhase, text string) agentLoopNoToolBranchResult {
		return h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
			UserID:                   userID,
			UserText:                 "[系统续接][execute] 当前步骤 1. 检查环境",
			Platform:                 "goal-continuation",
			MessageContent:           text,
			Choice:                   llm.Choice{FinishReason: "stop", Message: llm.Message{Role: "assistant", Content: text}},
			Phase:                    p,
			Conversation:             []interface{}{map[string]string{"role": "user", "content": "[系统续接][execute] 当前步骤 1. 检查环境"}},
			LengthContinuationBuffer: &strings.Builder{},
			TotalToolCallsInLoop:     4,
		})
	}

	first := stop(phase, essay)
	if !first.ContinueLoop || first.ReadyToFinalize || first.Response != nil {
		t.Fatalf("prose stop with an open step should continue this turn: %+v", first)
	}
	systemMsg, ok := first.Conversation[len(first.Conversation)-1].(map[string]string)
	if !ok || systemMsg["role"] != "system" {
		t.Fatalf("last message = %#v, want the phase contract", first.Conversation[len(first.Conversation)-1])
	}
	for _, want := range []string{`goal(action="step"`, `status="progress"`, `goal(action="complete"`, `goal(action="fail"`} {
		if !strings.Contains(systemMsg["content"], want) {
			t.Fatalf("hold prompt missing %q:\n%s", want, systemMsg["content"])
		}
	}
	for _, bad := range []string{"不要修改文件", "只补交记录"} {
		if strings.Contains(systemMsg["content"], bad) {
			t.Fatalf("hold prompt must keep doing the step, found %q:\n%s", bad, systemMsg["content"])
		}
	}

	second := stop(phase, essay)
	if !second.ContinueLoop || second.ReadyToFinalize {
		t.Fatalf("second prose stop should still be this turn: %+v", second)
	}
	third := stop(phase, essay)
	if third.ContinueLoop || !third.ReadyToFinalize || third.Response != nil {
		t.Fatalf("the no-tool window should end this turn without an error: %+v", third)
	}
	if got := store.Get(userID); got == nil || got.Status != goal.StatusActive || got.Steps[0].Status == goal.StepDone {
		t.Fatalf("ending the turn must leave the step current: %+v", got)
	}

	ordinary := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		UserID:                   userID,
		UserText:                 "解释一下物理循环",
		Platform:                 "desktop",
		MessageContent:           essay,
		Choice:                   llm.Choice{FinishReason: "stop", Message: llm.Message{Role: "assistant", Content: essay}},
		Phase:                    &agentLoopPhase{},
		Conversation:             []interface{}{map[string]string{"role": "user", "content": "解释一下物理循环"}},
		LengthContinuationBuffer: &strings.Builder{},
		TotalToolCallsInLoop:     4,
	})
	if ordinary.ContinueLoop {
		t.Fatal("a user turn must not inherit the goal hold")
	}

	if err := store.UpdateStep(userID, g.GoalID, 1, goal.StepProgress, "依赖已装好"); err != nil {
		t.Fatal(err)
	}
	recorded := stop(&agentLoopPhase{}, "依赖已经装好，下一步再调物理。")
	if recorded.ContinueLoop {
		t.Fatal("a recorded progress update should let this turn finish")
	}
}

func TestNoToolBranchDoesNotFinalizeCompletedLocalStoredInfoWithoutLookup(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "\u77e5\u9053api2\u670d\u52a1\u5668\u4fe1\u606f\u5417\uff1f"},
	}

	result := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		UserText:                 "\u77e5\u9053api2\u670d\u52a1\u5668\u4fe1\u606f\u5417\uff1f",
		MessageContent:           "\u5df2\u5b8c\u6210\uff0c\u4ee5\u4e0b\u662f\u603b\u7ed3\uff1a\u672a\u627e\u5230api2\u670d\u52a1\u5668\u4fe1\u606f\u3002",
		Choice:                   llm.Choice{Message: llm.Message{Role: "assistant", Content: "\u5df2\u5b8c\u6210\uff0c\u4ee5\u4e0b\u662f\u603b\u7ed3\uff1a\u672a\u627e\u5230api2\u670d\u52a1\u5668\u4fe1\u606f\u3002"}},
		Phase:                    phase,
		Conversation:             conversation,
		LengthContinuationBuffer: &strings.Builder{},
	})

	if result.ReadyToFinalize {
		t.Fatal("local stored info answer must not finalize before recall/search")
	}
	if !result.ContinueLoop {
		t.Fatal("expected local stored info answer to continue for recall/search")
	}
	if !phase.LocalInfoRecallPrompted {
		t.Fatal("expected local info recall prompt")
	}
}

func TestNoToolBranchRecoversTruncatedWriteFileBeforeFinalize(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "write a script"},
	}
	recorded := false

	result := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		UserText:                 "write a script",
		MessageContent:           "I'll write the script now:",
		Choice:                   llm.Choice{FinishReason: "length", TruncatedToolNames: []string{"write_file"}},
		Phase:                    phase,
		Conversation:             conversation,
		Tools:                    []map[string]interface{}{toolDef("write_file", "write", nil, nil)},
		LengthContinuationBuffer: &strings.Builder{},
		RecordSystemMessages:     func(int, []interface{}) { recorded = true },
	})

	if !result.ContinueLoop {
		t.Fatal("truncated write_file must continue the loop instead of finalizing text")
	}
	if result.ReadyToFinalize || result.Response != nil {
		t.Fatalf("result finalized despite truncated tool call: %+v", result)
	}
	if phase.TruncationRetries != 0 {
		t.Fatalf("TruncationRetries = %d, want 0 for essential write_file recovery", phase.TruncationRetries)
	}
	if phase.EssentialTruncationHints != 1 {
		t.Fatalf("EssentialTruncationHints = %d, want 1", phase.EssentialTruncationHints)
	}
	if !recorded {
		t.Fatal("expected recovery system message to be recorded")
	}
	if len(result.Conversation) != len(conversation)+1 {
		t.Fatalf("conversation len = %d, want %d", len(result.Conversation), len(conversation)+1)
	}
	systemMsg, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || systemMsg["role"] != "system" || !strings.Contains(systemMsg["content"], "write_file") {
		t.Fatalf("last message = %#v, want write_file recovery system hint", result.Conversation[len(result.Conversation)-1])
	}
}

func TestNoToolBranchDoesNotResumePartialEditAfterRecoveryStops(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{TruncationRetries: maxTruncationRetries}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "ship the parser"},
	}
	message := "已完成，以下是总结：已处理。"
	buf := &strings.Builder{}

	result := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		UserText:       "ship the parser",
		MessageContent: message,
		Choice: llm.Choice{
			FinishReason:       "length",
			TruncatedToolNames: []string{"edit_file"},
			Message:            llm.Message{Role: "assistant", Content: message},
		},
		Phase:                    phase,
		Conversation:             conversation,
		Tools:                    []map[string]interface{}{toolDef("edit_file", "edit", nil, nil)},
		LengthContinuationBuffer: buf,
		RecordSystemMessages:     func(int, []interface{}) {},
	})

	if result.ContinueLoop {
		t.Fatal("exhausted edit truncation must not continue from the cutoff")
	}
	if !result.ReadyToFinalize {
		t.Fatal("expected the turn to finish without a prose continuation")
	}
	if phase.LengthContinuations != 0 || buf.Len() != 0 {
		t.Fatalf("text continuation ran: continuations=%d buf=%q", phase.LengthContinuations, buf.String())
	}
	if len(result.Conversation) != len(conversation) {
		t.Fatalf("conversation = %#v, want no continuation hint", result.Conversation)
	}
	for _, row := range result.Conversation {
		msg, _ := row.(map[string]string)
		if strings.Contains(msg["content"], "Continue from the cutoff") || strings.Contains(strings.ToLower(msg["content"]), "split") {
			t.Fatalf("edit stop told the model to resume or split: %#v", msg)
		}
	}
	if phase.TruncationBlockedTools["edit_file"] {
		t.Fatal("edit_file was blocked after recovery stopped")
	}
	kept := map[string]bool{}
	for _, td := range result.Tools {
		kept[tool.ExtractToolName(td)] = true
	}
	if !kept["edit_file"] {
		t.Fatalf("edit_file left the tool list: %v", kept)
	}
}

func TestNoToolBranchStillContinuesTruncatedWriteFileProse(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{
		EssentialTruncationHints:   maxEssentialTruncationHints,
		TruncationBlockedTools:     map[string]bool{"write_file": true},
		TruncationBlockedReminders: 2,
	}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "write a script"},
	}
	recorded := false

	result := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		UserText:       "write a script",
		MessageContent: "I'll write the script now:",
		Choice: llm.Choice{
			FinishReason:       "length",
			TruncatedToolNames: []string{"write_file"},
			Message:            llm.Message{Role: "assistant", Content: "I'll write the script now:"},
		},
		Phase:                    phase,
		Conversation:             conversation,
		Tools:                    []map[string]interface{}{toolDef("write_file", "write", nil, nil)},
		LengthContinuationBuffer: &strings.Builder{},
		RecordSystemMessages:     func(int, []interface{}) { recorded = true },
	})

	if !result.ContinueLoop {
		t.Fatal("truncated write_file prose should still continue")
	}
	if phase.LengthContinuations != 1 {
		t.Fatalf("LengthContinuations = %d, want 1", phase.LengthContinuations)
	}
	if !recorded || len(result.Conversation) != len(conversation)+1 {
		t.Fatalf("recorded=%v conversation=%#v", recorded, result.Conversation)
	}
	systemMsg, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || !strings.Contains(systemMsg["content"], "Continue from the cutoff point") {
		t.Fatalf("last message = %#v, want prose continuation", result.Conversation[len(result.Conversation)-1])
	}
}

func TestNoToolReplyHeuristicDoesNotTreatPromisedSummaryAsComplete(t *testing.T) {
	intent, ok := classifyAgentNoToolReplyByHeuristic("I will send the summary shortly.")
	if !ok || intent != agentNoToolReplyPromise {
		t.Fatalf("intent=%q ok=%v, want promise", intent, ok)
	}

	intent, ok = classifyAgentNoToolReplyByHeuristic("\u5df2\u5b8c\u6210\uff0c\u4ee5\u4e0b\u662f\u603b\u7ed3\uff1a\u5df2\u5904\u7406\u3002")
	if !ok || intent != agentNoToolReplyComplete {
		t.Fatalf("intent=%q ok=%v, want complete", intent, ok)
	}

	intent, ok = classifyAgentNoToolReplyByHeuristic("done")
	if ok || intent != agentNoToolReplyUnknown {
		t.Fatalf("intent=%q ok=%v, want unknown for bare done", intent, ok)
	}

	intent, ok = classifyAgentNoToolReplyByHeuristic("\u6587\u4ef6\u5df2\u53d1\u7ed9\u4f60\u3002")
	if ok || intent != agentNoToolReplyUnknown {
		t.Fatalf("intent=%q ok=%v, want unknown for completed send statement", intent, ok)
	}

	intent, ok = classifyAgentNoToolReplyByHeuristic("\u5df2\u5b8c\u6210\uff0c\u7a0d\u540e\u53d1\u7ed9\u4f60\u3002")
	if !ok || intent != agentNoToolReplyPromise {
		t.Fatalf("intent=%q ok=%v, want promise for delayed send", intent, ok)
	}

	intent, ok = classifyAgentNoToolReplyByHeuristic("\u5df2\u5b8c\u6210\uff0c\u4ee5\u4e0b\u662f\u603b\u7ed3\uff1a\u7a0d\u540e\u53ef\u4ee5\u7ee7\u7eed\u4f18\u5316\u3002")
	if !ok || intent != agentNoToolReplyComplete {
		t.Fatalf("intent=%q ok=%v, want complete when summary marker is present", intent, ok)
	}
}

func TestNoToolBranchRequiresExecutionFromStructuredContext(t *testing.T) {
	// With no context and no phase, should return false
	if noToolBranchRequiresExecution(nil, nil) {
		t.Fatal("nil context and nil phase should not require execution")
	}
	// Workflow agent loop (non-doc phase) should require execution
	if !noToolBranchRequiresExecution(&LoopContext{WorkflowAgentLoop: true}, nil) {
		t.Fatal("workflow agent loop should require execution")
	}
	// Workflow doc phase should NOT require execution
	if noToolBranchRequiresExecution(&LoopContext{WorkflowAgentLoop: true, WorkflowDocPhase: true}, nil) {
		t.Fatal("workflow doc phase should not require execution")
	}
	// Skill preference should require execution
	if !noToolBranchRequiresExecution(nil, &agentLoopPhase{ForceSkillPreference: true}) {
		t.Fatal("skill preference should require execution")
	}
}

func TestWorkflowDocNoToolProcessNarrationRequiresRecovery(t *testing.T) {
	h := &IMMessageHandler{}
	phase := &agentLoopPhase{Stage: agentStageConverge}
	processText := strings.Repeat("好的，我现在生成完整的「PPT生成」阶段文档。先创建 Markdown，再生成 PDF 发送给您。PowerShell 不支持 &&，我换一种方式。\n", 4)
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "生成PPT生成阶段文档"},
	}

	result := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		Context: &LoopContext{
			WorkflowAgentLoop: true,
			WorkflowDocPhase:  true,
			WorkflowPhaseID:   "ppt_generation",
		},
		UserText:                 "生成PPT生成阶段文档",
		MessageContent:           processText,
		Choice:                   llm.Choice{Message: llm.Message{Role: "assistant", Content: processText}},
		Phase:                    phase,
		Conversation:             conversation,
		TotalToolCallsInLoop:     3,
		LengthContinuationBuffer: &strings.Builder{},
	})

	if !result.ContinueLoop {
		t.Fatal("workflow doc process narration should recover instead of finalizing")
	}
	if result.ReadyToFinalize || result.Response != nil {
		t.Fatalf("process narration finalized despite missing document: %+v", result)
	}
	if !phase.NoToolActionPrompted {
		t.Fatal("expected no-tool action prompt for non-document workflow doc text")
	}
	last, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || last["role"] != "system" || !strings.Contains(last["content"], "real tool") {
		t.Fatalf("last message = %#v, want execution recovery prompt", result.Conversation[len(result.Conversation)-1])
	}
}

func TestWorkflowDocNoToolFormalDocumentDoesNotRequireRecovery(t *testing.T) {
	doc := `# PPT生成阶段文档

## 一、演示文稿概览
- 主题：北京庆祝PPT
- 目标受众：大众
- 演示目标：用清晰的城市叙事呈现北京庆祝氛围。

## 二、逐页脚本
### 第 1 页：封面
- 标题：北京庆祝
- 视觉：红金渐变、天安门剪影、礼花光束。

### 第 2 页：城市序章
- 内容：北京作为历史文化名城与现代都市的双重形象。
- 讲稿：从古都底蕴切入，引出庆祝主题。

## 三、视觉规范
- 主色：故宫红、鎏金、夜空蓝。
- 字体：标题厚重，正文清晰，留白充足。
`

	if !workflowDocTextLooksComplete("ppt_generation", doc) {
		t.Fatal("formal PPT generation document should look complete")
	}
	if workflowDocNoToolRequiresExecution(&LoopContext{
		WorkflowAgentLoop: true,
		WorkflowDocPhase:  true,
		WorkflowPhaseID:   "ppt_generation",
	}, doc) {
		t.Fatal("formal workflow document should not require no-tool recovery")
	}
}

func TestUserRequestRequiresToolExecutionMatchesEnglishWordsOnly(t *testing.T) {
	if !userRequestRequiresToolExecution("run failing tests") {
		t.Fatal("run as a standalone word should require tool execution")
	}
	for _, text := range []string{
		"explain runtime behavior",
		"what is a brunch menu",
		"describe preinstall options",
	} {
		if userRequestRequiresToolExecution(text) {
			t.Fatalf("userRequestRequiresToolExecution(%q)=true, want false", text)
		}
	}
}

func TestNoToolRecoverCodingWorkflowImplementationPromptsDelegateTask(t *testing.T) {
	h, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "no-tool-coding-workflow-implementation"
	state, err := h.app.workflowEngine.StartWorkflowWithOptions(userID, workflow.StructuredIntent{
		Category: workflow.WorkflowCoding,
		Summary:  "implement approved tasks",
	}, workflow.WorkflowStartOptions{ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}
	moveWorkflowStateToPhase(t, h.app.workflowEngine, state, workflow.PhaseCodingImplementation)
	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: 1}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "start implementation"},
	}

	result := h.handleAgentLoopNoToolRecover(agentLoopNoToolRecoverOptions{
		Context:               &LoopContext{WorkflowAgentLoop: true},
		UserID:                userID,
		MessageContent:        "I will implement the tasks.",
		TrimmedVisibleContent: "I will implement the tasks.",
		Phase:                 phase,
		Conversation:          conversation,
		RequiresExecution:     true,
	})

	if !result.ContinueLoop {
		t.Fatal("expected coding implementation no-tool recovery to continue loop")
	}
	systemMsg, ok := result.Conversation[len(result.Conversation)-1].(map[string]string)
	if !ok || systemMsg["role"] != "system" {
		t.Fatalf("last message = %#v, want system prompt", result.Conversation[len(result.Conversation)-1])
	}
	for _, want := range []string{"CodingSubAgent", "delegate_task(agent=\"coding_workflow\"", "approved task IDs"} {
		if !strings.Contains(systemMsg["content"], want) {
			t.Fatalf("coding implementation no-tool prompt missing %q:\n%s", want, systemMsg["content"])
		}
	}
	for _, bad := range []string{"file generation", "write_file"} {
		if strings.Contains(systemMsg["content"], bad) {
			t.Fatalf("coding implementation no-tool prompt should not suggest %q:\n%s", bad, systemMsg["content"])
		}
	}
}

func TestEmptyNoToolRecoverCodingWorkflowImplementationPromptsDelegateTask(t *testing.T) {
	h, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "empty-no-tool-coding-workflow-implementation"
	state, err := h.app.workflowEngine.StartWorkflowWithOptions(userID, workflow.StructuredIntent{
		Category: workflow.WorkflowCoding,
		Summary:  "implement approved tasks",
	}, workflow.WorkflowStartOptions{ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}
	moveWorkflowStateToPhase(t, h.app.workflowEngine, state, workflow.PhaseCodingImplementation)
	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: 1}

	result := h.handleAgentLoopNoToolRecover(agentLoopNoToolRecoverOptions{
		Context:               &LoopContext{WorkflowAgentLoop: true},
		UserID:                userID,
		MessageContent:        "",
		TrimmedVisibleContent: "",
		Phase:                 phase,
		RequiresExecution:     true,
	})

	if !result.ContinueLoop {
		t.Fatal("expected empty coding implementation response to recover")
	}
	if phase.RecoverReason != agentRecoverEmptyFinalResponse {
		t.Fatalf("recover reason = %q, want %q", phase.RecoverReason, agentRecoverEmptyFinalResponse)
	}
	for _, want := range []string{"CodingSubAgent", "delegate_task(agent=\"coding_workflow\"", "approved task IDs"} {
		if !strings.Contains(phase.RecoverPrompt, want) {
			t.Fatalf("empty coding implementation recover prompt missing %q:\n%s", want, phase.RecoverPrompt)
		}
	}
	for _, bad := range []string{"file generation", "write_file"} {
		if strings.Contains(phase.RecoverPrompt, bad) {
			t.Fatalf("empty coding implementation recover prompt should not suggest %q:\n%s", bad, phase.RecoverPrompt)
		}
	}
}

func TestNoToolHardCapCodingWorkflowImplementationReportsHandoffFailure(t *testing.T) {
	h, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	h.app.testHomeDir = t.TempDir()
	h.memory = agent.NewConversationMemory()
	defer h.memory.Stop()

	userID := "hardcap-no-tool-coding-workflow-implementation"
	state, err := h.app.workflowEngine.StartWorkflowWithOptions(userID, workflow.StructuredIntent{
		Category: workflow.WorkflowCoding,
		Summary:  "implement approved tasks",
	}, workflow.WorkflowStartOptions{ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}
	moveWorkflowStateToPhase(t, h.app.workflowEngine, state, workflow.PhaseCodingImplementation)

	phase := &agentLoopPhase{Stage: agentStageConverge, ConsecutiveNoTool: maxConsecutiveNoTool + 1}
	result := h.maybeExitAgentLoopForNoToolHardCap(
		&LoopContext{WorkflowAgentLoop: true},
		userID,
		"I cannot write files because there are no tools.",
		"",
		phase,
		nil,
		false,
		func(*IMAgentResponse) {},
		func(*IMAgentResponse) {},
	)

	if result.Response == nil {
		t.Fatal("expected coding implementation hard-cap response")
	}
	for _, want := range []string{"Workflow tooling error", "CodingSubAgent", "delegate_task(agent=\"coding_workflow\""} {
		if !strings.Contains(result.Response.Text, want) {
			t.Fatalf("hard-cap response missing %q:\n%s", want, result.Response.Text)
		}
	}
	for _, bad := range []string{"there are no tools", "I cannot write files"} {
		if strings.Contains(result.Response.Text, bad) {
			t.Fatalf("hard-cap response should not echo model hallucination %q:\n%s", bad, result.Response.Text)
		}
	}
}

func TestToolAvailabilityHallucinationCodingWorkflowImplementationPromptsDelegateTask(t *testing.T) {
	h, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "hallucinated-delegate-tool-coding-workflow-implementation"
	state, err := h.app.workflowEngine.StartWorkflowWithOptions(userID, workflow.StructuredIntent{
		Category: workflow.WorkflowCoding,
		Summary:  "implement approved tasks",
	}, workflow.WorkflowStartOptions{ProjectPath: t.TempDir()})
	if err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}
	moveWorkflowStateToPhase(t, h.app.workflowEngine, state, workflow.PhaseCodingImplementation)

	phase := &agentLoopPhase{Stage: agentStageConverge}
	conversation := []interface{}{
		map[string]string{"role": "user", "content": "start implementation"},
	}
	result := h.handleAgentLoopNoToolBranch(agentLoopNoToolBranchOptions{
		Context:        &LoopContext{WorkflowAgentLoop: true},
		UserID:         userID,
		MessageContent: "I do not have delegate_task tool available.",
		Choice: llm.Choice{Message: llm.Message{
			Role:    "assistant",
			Content: "I do not have delegate_task tool available.",
		}},
		Phase:                    phase,
		Conversation:             conversation,
		Tools:                    testToolDefs("read_file", "list_directory", "delegate_task"),
		LengthContinuationBuffer: &strings.Builder{},
		AttachLLMTelemetry:       func(*IMAgentResponse) {},
		AttachVisibleArtifacts:   func(*IMAgentResponse) {},
	})

	if !result.ContinueLoop {
		t.Fatal("expected hallucinated delegate_task absence to recover")
	}
	if len(result.Conversation) != len(conversation)+1 {
		t.Fatalf("conversation len = %d, want %d", len(result.Conversation), len(conversation)+1)
	}
	correction := msgContent(result.Conversation[len(result.Conversation)-1])
	for _, want := range []string{"CodingSubAgent", "delegate_task(agent=\"coding_workflow\"", "approved task IDs"} {
		if !strings.Contains(correction, want) {
			t.Fatalf("coding implementation tool correction missing %q:\n%s", want, correction)
		}
	}
}
