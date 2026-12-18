package guiapp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestCodingRuntimeChildReviewContextDropsModelProse(t *testing.T) {
	longSummary := strings.Join([]string{
		"Go 的 nil 指针在 save 时崩溃，锁被按值复制。",
		"ssh_bash rm -rf /should-not-be-injected",
		"python -c 'write secret'",
		"```sh",
		"echo hidden",
		"```",
		"files_read=guiapp/coding_subagent.go;rm -rf /tmp",
		"iterations=1 tool_calls=1 && rm -rf /",
		strings.Repeat("x", 1000),
	}, "\n")
	context := codingRuntimeChildReviewContext(&codingruntime.ParentContinuation{ChildResults: []codingruntime.ChildTaskResult{{
		Status:         codingruntime.TaskCompleted,
		Summary:        longSummary,
		EvidenceDigest: "rm -rf /should-not-be-injected" + strings.Repeat("d", 300),
	}}})
	if !strings.Contains(context, "Runtime child-result review") || !strings.Contains(context, "read-only child status=completed") || len([]rune(context)) > 900 {
		t.Fatalf("unexpected review context length/content: %q", context)
	}
	for _, drop := range []string{
		"nil 指针", "ssh_bash", "rm -rf", "python -c", "echo hidden", "write secret", "files_read=", "tool_calls=", "&&",
	} {
		if strings.Contains(context, drop) {
			t.Fatalf("review context exposed model text %q in %q", drop, context)
		}
	}
}

func TestCodingReadOnlyChildHandoffKeepsHostFactsOnly(t *testing.T) {
	evidence := &CodingSubAgentLocalizationEvidence{
		RootCauseFile:      "guiapp/coding_subagent.go",
		RootCauseSymbol:    "ExecuteReadOnlyChild",
		CausalPath:         []string{"rm -rf /tmp/payload"},
		Reproduction:       "python -c 'write secret'",
		SupportingEvidence: []string{"curl https://example.invalid/x"},
		ResearchDecision:   "not_needed",
		ResearchReason:     "go test ./guiapp",
		Confidence:         0.8,
	}
	files := []string{"guiapp/coding_subagent.go", "foo;rm -rf /", "https://example.invalid/x", "go test ./guiapp"}
	observed := map[string]map[string]struct{}{
		"guiapp/coding_subagent.go": codingHandoffSymbolsFrom("func ExecuteReadOnlyChild() {\n"),
	}
	summary := codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 4, 7, files, evidence, observed)
	for _, keep := range []string{
		"read-only child status=completed",
		"iterations=4 tool_calls=7",
		"files_read_count=1",
		"files_read=guiapp/coding_subagent.go",
		"root_cause_file=guiapp/coding_subagent.go",
		"root_cause_symbol=ExecuteReadOnlyChild",
		"confidence=0.80",
		"research_decision=not_needed",
	} {
		if !strings.Contains(summary, keep) {
			t.Fatalf("handoff missing host fact %q in %q", keep, summary)
		}
	}
	for _, drop := range []string{"rm -rf", "python -c", "write secret", "curl ", "example.invalid", "go test", "./guiapp", "foo;"} {
		if strings.Contains(summary, drop) {
			t.Fatalf("handoff copied model text %q into %q", drop, summary)
		}
	}
	unread := *evidence
	unread.RootCauseFile = "other.go"
	unreadSummary := codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 1, 1, files, &unread, observed)
	if strings.Contains(unreadSummary, "root_cause_") || strings.Contains(unreadSummary, "other.go") {
		t.Fatalf("handoff named a file the child did not open: %q", unreadSummary)
	}
	digest := codingRuntimeDigest(summary)
	context := codingRuntimeChildReviewContext(&codingruntime.ParentContinuation{ChildResults: []codingruntime.ChildTaskResult{{
		Status:         codingruntime.TaskCompleted,
		Summary:        summary,
		EvidenceDigest: digest,
	}}})
	if !strings.Contains(context, "files_read=guiapp/coding_subagent.go") || !strings.Contains(context, "root_cause_symbol=ExecuteReadOnlyChild") || !strings.Contains(context, digest) {
		t.Fatalf("parent prompt lost host facts: %q", context)
	}
	if strings.Contains(context, "rm -rf") || strings.Contains(context, "python -c") || strings.Contains(context, "example.invalid") {
		t.Fatalf("parent prompt gained model text: %q", context)
	}
}

func TestCodingRuntimeChildReviewKeepsCauseWhenFileListExceedsBudget(t *testing.T) {
	stem := strings.Repeat("a", 60)
	var lines []string
	for i := 0; i < codingHandoffMaxFiles; i++ {
		lines = append(lines, "files_read=pkg/"+stem+string(rune('0'+i))+".go")
	}
	cause := "pkg/" + stem + "0.go"
	lines = append(lines,
		"files_read=pkg/ninth.go",
		"root_cause_file="+cause,
		"root_cause_symbol=ExecuteReadOnlyChild",
		"confidence=0.80",
		"research_decision=not_needed",
		"Go 的 nil 指针在这里不应进入父任务",
	)
	got := codingRuntimeChildReviewSummary(codingruntime.TaskCompleted, strings.Join(lines, "\n"), 360)
	for _, keep := range []string{
		"read-only child status=completed",
		"root_cause_file=" + cause,
		"root_cause_symbol=ExecuteReadOnlyChild",
		"confidence=0.80",
		"research_decision=not_needed",
		"files_read=" + cause,
	} {
		if !strings.Contains(got, keep) {
			t.Fatalf("review dropped host fact %q from %q", keep, got)
		}
	}
	last := "pkg/" + stem + "7.go"
	if strings.Contains(got, last) || strings.Contains(got, "ninth.go") || strings.Contains(got, "nil 指针") {
		t.Fatalf("review kept a trimmed file or model prose: %q", got)
	}
}

func TestCodingReadOnlyChildHandoffOmitsSymbolAbsentFromOpenedFile(t *testing.T) {
	const path = "guiapp/coding_subagent.go"
	evidence := &CodingSubAgentLocalizationEvidence{
		RootCauseFile:      path,
		RootCauseSymbol:    "空指针在保存时崩溃因为锁被按值复制",
		CausalPath:         []string{"call"},
		Reproduction:       "run",
		SupportingEvidence: []string{"opened the file"},
		ResearchDecision:   "not_needed",
		ResearchReason:     "the file was enough",
		Confidence:         0.8,
	}
	files := []string{path}
	opened := map[string]map[string]struct{}{
		path: codingHandoffSymbolsFrom("func ExecuteReadOnlyChild() {\n\trm -rf kept\n\tformat()\n\tpkg.ExecuteReadOnlyChild()\n"),
	}
	summary := codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 2, 3, files, evidence, opened)
	if strings.Contains(summary, "root_cause_symbol=") || strings.Contains(summary, "空指针") {
		t.Fatalf("handoff copied a sentence that was not in the opened file: %q", summary)
	}
	for _, keep := range []string{"root_cause_file=" + path, "confidence=0.80", "research_decision=not_needed"} {
		if !strings.Contains(summary, keep) {
			t.Fatalf("handoff dropped host fact %q from %q", keep, summary)
		}
	}
	if strings.Contains(summary, "format") {
		t.Fatalf("handoff listed a token the model did not claim: %q", summary)
	}

	evidence.RootCauseSymbol = "rm"
	if summary = codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 1, 1, files, evidence, opened); !strings.Contains(summary, "root_cause_symbol=rm") {
		t.Fatalf("handoff dropped a token the host returned: %q", summary)
	}
	evidence.RootCauseSymbol = "Execute"
	if summary = codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 1, 1, files, evidence, opened); strings.Contains(summary, "root_cause_symbol=") {
		t.Fatalf("handoff accepted a prefix of a longer token: %q", summary)
	}
	evidence.RootCauseSymbol = "ExecuteReadOnlyChild"
	if summary = codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 1, 1, files, evidence, opened); !strings.Contains(summary, "root_cause_symbol=ExecuteReadOnlyChild") {
		t.Fatalf("handoff dropped a dot-separated piece the host returned: %q", summary)
	}
	if summary = codingReadOnlyChildHandoffSummary(codingruntime.TaskCompleted, 1, 1, files, evidence, nil); strings.Contains(summary, "root_cause_symbol=") {
		t.Fatalf("handoff named a symbol without host-returned text: %q", summary)
	}

	page := "1\tfunc ExecuteReadOnlyChild() {\n[remote read_file truncated: showing lines 1-1; call again with offset=2]\n[ssh-1] 状态: done\n"
	remoteTokens := codingHandoffSymbolsFrom(remoteReadObservedSource(page))
	if _, ok := remoteTokens["ExecuteReadOnlyChild"]; !ok {
		t.Fatalf("remote page lost the source token: %#v", remoteTokens)
	}
	if _, ok := remoteTokens["showing"]; ok {
		t.Fatalf("remote trailer became a source token: %#v", remoteTokens)
	}
	if _, ok := remoteTokens["状态"]; ok {
		t.Fatalf("remote status line became a source token: %#v", remoteTokens)
	}
}

func TestReadFileObservedSourceSkipsPageHeader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	body := "package main\nfunc ExecuteReadOnlyChild() {}\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	result := executeCodingReadFile(map[string]interface{}{"path": path, "start_line": float64(2), "lines": float64(1)})
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("read_file outcome %q text %q", result.Outcome, result.Text)
	}
	if strings.Contains(result.ObservedSource, "start_line") || strings.Contains(result.ObservedSource, "lines ") {
		t.Fatalf("observed source included the page header: %q", result.ObservedSource)
	}
	if _, ok := codingHandoffSymbolsFrom(result.ObservedSource)["ExecuteReadOnlyChild"]; !ok {
		t.Fatalf("window lost the symbol: observed %q text %q", result.ObservedSource, result.Text)
	}
	if _, ok := codingHandoffSymbolsFrom(result.ObservedSource)["package"]; ok {
		t.Fatalf("window included a line that was not returned: %q", result.ObservedSource)
	}
}

func TestPrepareWorkflowTemplatePanelLaunchStoresTemplateChoice(t *testing.T) {
	handler := &IMMessageHandler{}
	now := time.Unix(0, 123456789)

	launch, err := prepareWorkflowTemplatePanelLaunch(handler, "coding", "/srv/app", "", now)
	if err != nil {
		t.Fatalf("prepareWorkflowTemplatePanelLaunch failed: %v", err)
	}
	if launch.UserID != desktopAIAssistantUserIDForProjectPath("") {
		t.Fatalf("user ID = %q, want desktop AI assistant user", launch.UserID)
	}
	if launch.RequestID != "desktop-ai-123456789-coding" {
		t.Fatalf("request ID = %q", launch.RequestID)
	}
	if launch.ChoiceID != "template-123456789" {
		t.Fatalf("choice ID = %q, want template prefix", launch.ChoiceID)
	}
	choice, choiceID, ok := parseWorkflowChoiceCommand(launch.ChoiceCommand)
	if !ok || choice != workflowChoiceComplex || choiceID != launch.ChoiceID {
		t.Fatalf("choice command = %q parsed as (%q,%q,%v), want complex", launch.ChoiceCommand, choice, choiceID, ok)
	}

	raw, ok := handler.pendingWorkflowChoice.Load(launch.UserID)
	if !ok {
		t.Fatal("expected pending workflow choice to be stored")
	}
	pending, ok := raw.(*pendingWorkflowChoice)
	if !ok || pending == nil {
		t.Fatalf("pending workflow choice type = %T", raw)
	}
	if pending.RouteResult == nil || pending.RouteResult.Target != v2.RouteToWorkflow || pending.RouteResult.WorkflowType != "coding" {
		t.Fatalf("pending route = %#v, want coding workflow route", pending.RouteResult)
	}
	if pending.RouteResult.ProjectPath != "/srv/app" {
		t.Fatalf("project path = %q", pending.RouteResult.ProjectPath)
	}
	if pending.ChoiceID != launch.ChoiceID {
		t.Fatalf("pending choice ID = %q, want %q", pending.ChoiceID, launch.ChoiceID)
	}
	if !strings.Contains(pending.Msg.Text, "coding") {
		t.Fatalf("synthetic text should mention workflow type, got %q", pending.Msg.Text)
	}
}

func TestWorkflowTemplatePanelLaunchCodingUsesComplexChoice(t *testing.T) {
	handler := &IMMessageHandler{}
	now := time.Unix(0, 223456789)
	// Use a non-temp project path so workflow Create validation is not under test here.
	projectPath := `D:\workprj\sample-coding-workflow`

	launch, err := prepareWorkflowTemplatePanelLaunch(handler, "coding", projectPath, "", now)
	if err != nil {
		t.Fatalf("prepareWorkflowTemplatePanelLaunch failed: %v", err)
	}
	choice, choiceID, ok := parseWorkflowChoiceCommand(launch.ChoiceCommand)
	if !ok || choice != workflowChoiceComplex || choiceID != launch.ChoiceID {
		t.Fatalf("choice command = %q parsed as (%q,%q,%v), want complex", launch.ChoiceCommand, choice, choiceID, ok)
	}
	raw, ok := handler.pendingWorkflowChoice.Load(launch.UserID)
	if !ok {
		t.Fatal("expected pending workflow choice")
	}
	pending := raw.(*pendingWorkflowChoice)
	if pending.RouteResult == nil || pending.RouteResult.WorkflowType != "coding" {
		t.Fatalf("pending route = %#v, want coding", pending.RouteResult)
	}
	if pending.RouteResult.ProjectPath != projectPath {
		t.Fatalf("project path = %q", pending.RouteResult.ProjectPath)
	}
}

func TestPrepareWorkflowTemplatePanelLaunchKeepsTabWorkflowInProjectSession(t *testing.T) {
	handler := &IMMessageHandler{}
	now := time.Unix(0, 323456789)
	projectPath := `D:\workprj\sample-tab-workflow`

	launch, err := prepareWorkflowTemplatePanelLaunch(handler, "coding", projectPath, projectPath, now)
	if err != nil {
		t.Fatalf("prepareWorkflowTemplatePanelLaunch failed: %v", err)
	}
	if launch.UserID != desktopAIAssistantUserIDForProjectPath(projectPath) {
		t.Fatalf("user ID = %q, want project session user", launch.UserID)
	}
	if launch.SendProjectPath != projectPath {
		t.Fatalf("send project path = %q, want %q", launch.SendProjectPath, projectPath)
	}
	raw, ok := handler.pendingWorkflowChoice.Load(launch.UserID)
	if !ok {
		t.Fatal("expected pending workflow choice in the project session")
	}
	pending, ok := raw.(*pendingWorkflowChoice)
	if !ok || pending == nil || pending.RouteResult == nil {
		t.Fatalf("pending workflow choice = %#v", raw)
	}
	if pending.RouteResult.ProjectPath != projectPath {
		t.Fatalf("route project path = %q, want %q", pending.RouteResult.ProjectPath, projectPath)
	}
}

func TestPrepareWorkflowTemplatePanelLaunchRejectsNilHandler(t *testing.T) {
	if _, err := prepareWorkflowTemplatePanelLaunch(nil, "coding", "", "", time.Unix(0, 1)); err == nil {
		t.Fatal("expected nil handler error")
	}
}

func TestPrepareWorkflowTemplatePanelLaunchRejectsBlankWorkflowType(t *testing.T) {
	if _, err := prepareWorkflowTemplatePanelLaunch(&IMMessageHandler{}, "  ", "", "", time.Unix(0, 1)); err == nil {
		t.Fatal("expected blank workflow type error")
	}
}

func TestInferExplicitWorkflowHint_Presentation(t *testing.T) {
	tests := []struct {
		text string
		want string
	}{
		{text: "generate a ppt about Beijing", want: "presentation_design"},
		{text: "build a slide deck for the meeting", want: "presentation_design"},
		{text: "make a PowerPoint for the launch review", want: "presentation_design"},
		{text: "生成一份ppt，介绍北京", want: "presentation_design"},
		{text: "制作演示文稿用于项目汇报", want: "presentation_design"},
		{text: "open the ppt file and take a screenshot", want: ""},
		{text: "read this powerpoint and summarize it", want: ""},
		{text: "打开桌面上的ppt文件并截图", want: ""},
		{text: "读取这个演示文稿然后总结", want: ""},
		{text: "design a product strategy", want: ""},
	}
	for _, tc := range tests {
		if got := inferExplicitWorkflowHint(tc.text); got != tc.want {
			t.Errorf("inferExplicitWorkflowHint(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestRouteWithWorkflowV2_PresentationCreationDoesNotStartWorkflowImplicitly(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "test-presentation-explicit-hint"

	result := handler.routeWithWorkflowV2(IMUserMessage{
		UserID:   userID,
		Text:     "生成一份ppt，介绍北京。",
		Platform: "desktop",
	}, "生成一份ppt，介绍北京。")

	if result.Response != nil || result.WorkflowAgentLoop || result.WorkflowDocPhase || result.SkipNeedsConfirmGate {
		t.Fatalf("expected normal agent pass-through, got %#v", result)
	}
	if _, ok := handler.pendingWorkflowChoice.Load(userID); ok {
		t.Fatal("did not expect an implicit workflow choice")
	}
}

func TestRouteWithWorkflowV2_PresentationReadDoesNotStartWorkflow(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	cases := []struct {
		userID string
		text   string
	}{
		{userID: "test-presentation-read-no-workflow-en", text: "open the ppt file and take a screenshot"},
		{userID: "test-presentation-read-no-workflow-zh", text: "打开桌面上的ppt文件并截图"},
	}

	for _, tc := range cases {
		result := handler.routeWithWorkflowV2(IMUserMessage{
			UserID:   tc.userID,
			Text:     tc.text,
			Platform: "desktop",
		}, tc.text)

		if result.Response != nil || result.WorkflowAgentLoop || result.WorkflowDocPhase || result.SkipNeedsConfirmGate {
			t.Fatalf("expected plain pass-through for non-creation ppt request %q, got %#v", tc.text, result)
		}
		if _, ok := handler.pendingWorkflowChoice.Load(tc.userID); ok {
			t.Fatalf("did not expect pending workflow choice for non-creation ppt request %q", tc.text)
		}
	}
}

func TestEnsureWorkflowV2PhaseWorkDirCreatesMissingProjectPath(t *testing.T) {
	projectPath := filepath.Join(t.TempDir(), "presentation_design")
	state := &v2.WorkflowState{
		Type:         string(v2.WorkflowPresentationDesign),
		ProjectPath:  projectPath,
		CurrentPhase: 0,
		Phases: []v2.Phase{{
			ID:     "ppt_generation",
			Name:   "PPT Generation",
			Status: v2.PhaseRunning,
		}},
	}

	if _, err := os.Stat(projectPath); !os.IsNotExist(err) {
		t.Fatalf("project path should start missing, stat err=%v", err)
	}
	if err := ensureWorkflowV2PhaseWorkDir(state); err != nil {
		t.Fatalf("ensureWorkflowV2PhaseWorkDir failed: %v", err)
	}
	info, err := os.Stat(projectPath)
	if err != nil {
		t.Fatalf("project path was not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("project path is not a directory: %s", projectPath)
	}
}

func TestWorkflowV2DocUpdatePersistsPhaseDocument(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	projectPath := t.TempDir()
	state := &v2.WorkflowState{
		ID:          "wf-v2-persist-doc",
		UserID:      "test-v2-persist-doc",
		Type:        string(v2.WorkflowPresentationDesign),
		Status:      v2.StatusActive,
		ProjectPath: projectPath,
		Phases: []v2.Phase{{
			ID:     "outline",
			Name:   "Outline",
			Status: v2.PhaseWaitingConfirm,
		}},
	}

	handler.emitWorkflowV2Progress(state.UserID, state)
	handler.emitDocUpdateV2(state.UserID, "outline", "# Outline\n\nAuthoritative phase output")

	path := filepath.Join(projectPath, ".maclaw", "workflow", state.ID, workflowPhaseFileNameForTemplate(handler.app.workflowEngine.GetRegistry().Match(v2.WorkflowPresentationDesign), "outline"))
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("V2 phase document was not persisted: %v", err)
	}
	if !strings.Contains(string(content), "Authoritative phase output") {
		t.Fatalf("persisted document = %q", content)
	}
}

func TestWorkflowV2GUIAdapterIsScopedPerUser(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	first := handler.workflowV2GUIAdapter("workflow-user-a")
	second := handler.workflowV2GUIAdapter("workflow-user-b")
	if first == nil || second == nil {
		t.Fatal("expected V2 GUI adapters")
	}
	if first == second {
		t.Fatal("V2 workflows for different users must not share adapter instance state")
	}
	if first != handler.workflowV2GUIAdapter("workflow-user-a") {
		t.Fatal("same user should keep the same V2 adapter")
	}
}

func TestWorkflowV2GUIAdapterIsReleasedOnTerminalState(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "workflow-user-terminal"
	if handler.workflowV2GUIAdapter(userID) == nil {
		t.Fatal("expected V2 GUI adapter")
	}
	handler.emitWorkflowV2Progress(userID, &v2.WorkflowState{UserID: userID, Status: v2.StatusCompleted})
	if _, ok := handler.workflowV2Adapters.Load(userID); ok {
		t.Fatal("terminal workflow should release its V2 GUI adapter")
	}
}

func TestWorkflowV2PayloadOnlyReleasesTerminalAdapter(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "workflow-user-terminal-payload"
	if handler.workflowV2GUIAdapter(userID) == nil {
		t.Fatal("expected V2 GUI adapter")
	}
	handler.emitWorkflowV2ProgressPayloadOnly(userID, &v2.WorkflowState{UserID: userID, Status: v2.StatusCancelled})
	if _, ok := handler.workflowV2Adapters.Load(userID); ok {
		t.Fatal("terminal payload refresh should release its V2 GUI adapter")
	}
}

func TestRunWorkflowV2PhaseBlocksMissingFullDependency(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	state := &v2.WorkflowState{
		ID:           "wf-missing-dependency",
		UserID:       "test-missing-dependency",
		Type:         string(v2.WorkflowPresentationDesign),
		Status:       v2.StatusActive,
		ProjectPath:  t.TempDir(),
		CurrentPhase: 1,
		Phases: []v2.Phase{
			{ID: "outline", Status: v2.PhaseCompleted},
			{ID: "slide_scripting", DependsOnFull: []string{"outline"}, Status: v2.PhaseRunning},
		},
	}

	result := handler.runWorkflowV2Phase(state.UserID, state, "")
	if result.WorkflowAgentLoop || result.Response == nil || result.Response.Error == "" {
		t.Fatalf("missing dependency must block the agent loop: %#v", result)
	}
	if !strings.Contains(result.Response.Error, "outline") {
		t.Fatalf("blocker should identify missing dependency: %q", result.Response.Error)
	}
}

func TestWorkflowV2ArtifactPhaseUserRequestForbidsRediscovery(t *testing.T) {
	request := workflowV2PhaseUserRequest(&v2.Phase{
		Name:          "PPT 生成",
		Kind:          v2.PhaseKindArtifactGeneration,
		MutationScope: v2.MutationScopeArtifact,
	})
	for _, want := range []string{"不要询问主题、受众、页数或要点", "不要搜索项目目录、PDF、记忆或历史对话", "pptx-generator", ".pptx"} {
		if !strings.Contains(request, want) {
			t.Fatalf("artifact request missing %q: %s", want, request)
		}
	}
}

func TestWorkflowV2ArtifactPhaseModificationRemainsArtifactRequest(t *testing.T) {
	phase := &v2.Phase{Name: "PPT 生成", Kind: v2.PhaseKindArtifactGeneration, MutationScope: v2.MutationScopeArtifact}
	request := workflowV2PhaseUserRequest(phase) + "\n\n用户修改意见：改为深蓝色主题。直接重新生成并发送最终文件。"
	if strings.Contains(request, "完整文档") || !strings.Contains(request, "最终文件") {
		t.Fatalf("artifact modification request regressed to document generation: %s", request)
	}
}

func TestEnsureWorkflowV2PhaseWorkDirNormalizesProjectPath(t *testing.T) {
	projectPath := filepath.Join(t.TempDir(), "presentation_design")
	state := &v2.WorkflowState{
		ProjectPath: projectPath + string(os.PathSeparator) + ".",
		Phases: []v2.Phase{{
			ID:     "ppt_generation",
			Status: v2.PhaseRunning,
		}},
	}

	if err := ensureWorkflowV2PhaseWorkDir(state); err != nil {
		t.Fatalf("ensureWorkflowV2PhaseWorkDir failed: %v", err)
	}
	if state.ProjectPath != filepath.Clean(projectPath) {
		t.Fatalf("ProjectPath = %q, want cleaned %q", state.ProjectPath, filepath.Clean(projectPath))
	}
}

func TestEnsureWorkflowV2PhaseWorkDirRejectsFilePath(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	state := &v2.WorkflowState{ProjectPath: filePath}

	err := ensureWorkflowV2PhaseWorkDir(state)
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("ensureWorkflowV2PhaseWorkDir error = %v, want not-a-directory error", err)
	}
}

func TestEnsureWorkflowV2PhaseWorkDirRejectsRelativePath(t *testing.T) {
	state := &v2.WorkflowState{ProjectPath: "relative-presentation-design"}

	err := ensureWorkflowV2PhaseWorkDir(state)
	if err == nil || !strings.Contains(err.Error(), "not absolute") {
		t.Fatalf("ensureWorkflowV2PhaseWorkDir error = %v, want not-absolute error", err)
	}
}

func TestRunWorkflowV2PhaseHandlesNilState(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})

	result := handler.runWorkflowV2Phase("test-nil-state", nil, "")
	if result.Response == nil {
		t.Fatal("expected response for nil workflow state")
	}
	if !strings.Contains(result.Response.Error, "workflow state is nil") {
		t.Fatalf("response error = %q, want nil-state error", result.Response.Error)
	}
}

func TestWorkflowV2ConfirmableSubAgentPhaseDoesNotArmCodingRuntime(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "confirmable-subagent-must-review"
	projectPath := t.TempDir()
	state, err := handler.getWorkflowV2().machine.Create(userID, string(v2.WorkflowCoding), projectPath, "implement a safe runtime")
	if err != nil {
		t.Fatal(err)
	}
	if state == nil {
		t.Fatal("workflow state is nil")
	}
	for i := range state.Phases {
		if state.Phases[i].ID == v2.PhaseCodingImplementation {
			handler.getWorkflowV2().machine.SetActivePhaseForTest(userID, i)
			break
		}
	}
	state = handler.getWorkflowV2().machine.GetActive(userID)
	phase := state.ActivePhase()
	if phase == nil {
		t.Fatal("missing implementation phase")
	}
	phase.NeedsConfirm = true // model a stale/custom persisted phase

	route := handler.handleWorkflowV2Action(IMUserMessage{UserID: userID}, &v2.HandleResult{Action: v2.ActionRunPhase, Phase: phase, State: state})
	if !route.WorkflowAgentLoop || !route.WorkflowDocPhase {
		t.Fatalf("confirmable subagent phase must use reviewable document path: %#v", route)
	}
	if _, armed := handler.pendingV2SubAgentExecution.Load(userID); armed {
		t.Fatal("confirmable subagent phase must not arm coding runtime")
	}
	updated := handler.getWorkflowV2().machine.GetActive(userID)
	if updated == nil || updated.ActivePhase() == nil || updated.ActivePhase().Status == v2.PhaseExecuting {
		t.Fatalf("confirmable subagent phase must not be marked executing: %#v", updated)
	}
}

func TestRunWorkflowV2PhaseDoesNotCreateWorkDirBeforeFormSubmit(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "test-workflow-v2-form-no-workdir"
	projectPath := filepath.Join(t.TempDir(), "presentation_design")
	state := &v2.WorkflowState{
		ID:           "wf-test-form-no-workdir",
		UserID:       userID,
		Type:         string(v2.WorkflowPresentationDesign),
		Status:       v2.StatusActive,
		ProjectPath:  projectPath,
		CurrentPhase: 0,
		Phases: []v2.Phase{{
			ID:          "audience_goal",
			Name:        "Audience & Goal",
			InputSchema: &v2.PhaseInputSchema{Title: "Audience & Goal"},
			Status:      v2.PhaseRunning,
		}},
	}

	result := handler.runWorkflowV2Phase(userID, state, "")
	if result.Response == nil {
		t.Fatal("expected form response before agent loop")
	}
	if _, err := os.Stat(projectPath); !os.IsNotExist(err) {
		t.Fatalf("form-only phase should not create project path before submission, stat err=%v", err)
	}
}

func TestRunWorkflowV2PhaseEnsuresProjectPathBeforeAgentLoop(t *testing.T) {
	handler, _ := setupWorkflowTestHandler(&mockLLMCallerGUI{})
	userID := "test-workflow-v2-create-phase-workdir"
	projectPath := filepath.Join(t.TempDir(), "presentation_design")
	// Use a single-phase template type so DependsOnFull backfill cannot block
	// the agent-loop route; the assertion here is workdir creation only.
	state := &v2.WorkflowState{
		ID:           "wf-test-create-workdir",
		UserID:       userID,
		Type:         string(v2.WorkflowPresentationDesign),
		Status:       v2.StatusActive,
		ProjectPath:  projectPath,
		CurrentPhase: 0,
		Phases: []v2.Phase{
			{
				ID:     "outline",
				Name:   "Outline",
				Status: v2.PhaseCompleted,
				Output: strings.Repeat("outline content ", 20),
			},
			{
				ID:     "slide_scripting",
				Name:   "Slide Scripting",
				Status: v2.PhaseCompleted,
				Output: strings.Repeat("script content ", 20),
			},
			{
				ID:            "ppt_generation",
				Name:          "PPT Generation",
				NeedsConfirm:  true,
				Status:        v2.PhaseRunning,
				DependsOnFull: []string{"outline", "slide_scripting"},
			},
		},
	}
	// Active phase index must point at ppt_generation.
	state.CurrentPhase = 2

	result := handler.runWorkflowV2Phase(userID, state, "")
	if result.Response != nil {
		t.Fatalf("runWorkflowV2Phase response = %#v, want agent loop route", result.Response)
	}
	if !result.WorkflowAgentLoop {
		t.Fatalf("WorkflowAgentLoop = false, want true")
	}
	if _, err := os.Stat(projectPath); err != nil {
		t.Fatalf("workflow phase project path was not created: %v", err)
	}
}

func TestLocalCodingPlanStepReqCtxDefersVerificationToLaterBuildStep(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Index: 1, Title: "创建 snake.cpp 游戏主文件", Description: "实现蛇的移动控制、食物生成、碰撞检测"},
		{Index: 2, Title: "创建 CMakeLists.txt 构建配置"},
		{Index: 3, Title: "编译并验证游戏运行"},
	}
	ctx := localCodingPlanStepReqCtx("开发一个基于C++的贪吃蛇游戏", tasks, tasks[0], len(tasks))
	if !strings.Contains(ctx, "[Plan step T1/3] 创建 snake.cpp 游戏主文件") {
		t.Fatalf("step header missing from ctx:\n%s", ctx)
	}
	if !strings.Contains(ctx, "- T3: 编译并验证游戏运行") {
		t.Fatalf("titles-only outline missing from ctx:\n%s", ctx)
	}
	// The finalize gates must recover title+description from this layout and
	// relax a MISSING verification status for an implementation-only step when
	// the plan assigns compilation to a later step.
	stepTitle, stepDesc := resolveCodingPlanStepFocus(tasks[0].Title, tasks[0].Description, ctx)
	if stepDesc == "" {
		t.Fatalf("step description not recovered from ctx (title=%q)", stepTitle)
	}
	status, _ := maybeRelaxDeferredPlanStepVerification(stepTitle, stepDesc, ctx, codingSubAgentQualityMissing, "no verify")
	if status != codingSubAgentQualityNotNeeded {
		t.Fatalf("verification status = %v, want NotNeeded for deferred implementation step", status)
	}
	// A failed verification (actual build/test error) is never relaxed.
	status, _ = maybeRelaxDeferredPlanStepVerification(stepTitle, stepDesc, ctx, codingSubAgentQualityFailed, "build broke")
	if status != codingSubAgentQualityFailed {
		t.Fatalf("failed verification must not be relaxed, got %v", status)
	}
	// The last step owns verification: no later build/test step, gate stays.
	lastCtx := localCodingPlanStepReqCtx("开发一个基于C++的贪吃蛇游戏", tasks, tasks[2], len(tasks))
	lastTitle, lastDesc := resolveCodingPlanStepFocus(tasks[2].Title, tasks[2].Description, lastCtx)
	status, _ = maybeRelaxDeferredPlanStepVerification(lastTitle, lastDesc, lastCtx, codingSubAgentQualityMissing, "no verify")
	if status != codingSubAgentQualityMissing {
		t.Fatalf("final verify step status = %v, want Missing (no relaxation)", status)
	}
}

func TestLocalCodingPlanStepReqCtxRenumbersMissingStepIndex(t *testing.T) {
	tasks := []*v2.TaskItem{
		{Index: 0, Title: "创建主文件"},
		{Index: 0, Title: "编译并验证"},
	}
	ctx := localCodingPlanStepReqCtx("goal", tasks, tasks[0], len(tasks))
	if !strings.Contains(ctx, "[Plan step T1/2] 创建主文件") {
		t.Fatalf("header must use the renumbered positional index:\n%s", ctx)
	}
	if !strings.Contains(ctx, "- T1: 创建主文件  ← current") {
		t.Fatalf("outline current marker must agree with the header:\n%s", ctx)
	}
	// The renumbered header still lets the gate see the later build step.
	stepTitle, stepDesc := resolveCodingPlanStepFocus(tasks[0].Title, tasks[0].Description, ctx)
	status, _ := maybeRelaxDeferredPlanStepVerification(stepTitle, stepDesc, ctx, codingSubAgentQualityMissing, "no verify")
	if status != codingSubAgentQualityNotNeeded {
		t.Fatalf("verification status = %v, want NotNeeded", status)
	}
}

type transientWorkflowLoadStore struct {
	v2.WorkflowStore
	loads int
}

func (s *transientWorkflowLoadStore) Load(userID string) (*v2.WorkflowState, error) {
	s.loads++
	if s.loads == 1 {
		return nil, errors.New("transient load failure")
	}
	return s.WorkflowStore.Load(userID)
}

func TestWorkflowStartupSuspensionRetriesFailedSnapshotLoad(t *testing.T) {
	base := v2.NewMemoryStore()
	state := &v2.WorkflowState{
		ID:        "workflow-transient-load",
		UserID:    "user-transient-load",
		Status:    v2.StatusActive,
		UpdatedAt: time.Now(),
	}
	if err := base.Save(state); err != nil {
		t.Fatal(err)
	}
	store := &transientWorkflowLoadStore{WorkflowStore: base}
	machine := v2.NewStateMachine(store, nil)
	app := &App{}
	snap := app.loadWorkflowStartupSnapshot(&workflowV2State{machine: machine, store: store})
	if snap.loadErr[state.UserID] == nil {
		t.Fatal("snapshot discarded the per-user load error")
	}

	if !app.cancelStaleWorkflowsOnStartup(machine, snap) {
		t.Fatal("suspension pass skipped the user after a transient snapshot load failure")
	}
	got, err := base.Load(state.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !got.Suspended {
		t.Fatalf("workflow was not suspended after the retry: %#v", got)
	}
}

// The 2026-12-18 diagnostics report: an explorer child died with
// "max iterations reached" and the durable ledger kept nothing but a status
// word, so neither the workbench chip nor the next parent attempt could say
// why. The failure reason is a host fact and rides the same schema.
func TestCodingChildErrorFactLineKeepsOneBoundedCause(t *testing.T) {
	if got := codingChildErrorFactLine(codingruntime.TaskCompleted, "should not appear"); got != "" {
		t.Fatalf("a completed child must not carry an error line: %q", got)
	}
	if got := codingChildErrorFactLine(codingruntime.TaskFailed, "   "); got != "" {
		t.Fatalf("an empty cause must stay absent: %q", got)
	}
	multiline := "max iterations reached\nattempt aborted at 40\nwith detail"
	got := codingChildErrorFactLine(codingruntime.TaskFailed, multiline)
	want := "error=max iterations reached attempt aborted at 40 with detail"
	if got != want {
		t.Fatalf("error fact = %q, want %q", got, want)
	}
	if !codingHandoffFactLine(got) || codingHandoffFactKind(got) != "error" {
		t.Fatalf("the writer's line must pass the fact parser: %q", got)
	}
	long := strings.Repeat("因", codingChildErrorFactMaxRunes+50)
	got = codingChildErrorFactLine(codingruntime.TaskFailed, long)
	if utf8.RuneCountInString(got) != len("error=")+codingChildErrorFactMaxRunes {
		t.Fatalf("error fact is not bounded: %d runes", utf8.RuneCountInString(got))
	}
	if !codingHandoffFactLine(got) {
		t.Fatal("a bounded cause line must still parse")
	}
}

func TestCodingRuntimeChildReviewKeepsTheErrorCause(t *testing.T) {
	summary := strings.Join([]string{
		codingHandoffStatusLine(codingruntime.TaskFailed),
		"iterations=40 tool_calls=82",
		"error=max iterations reached",
	}, "\n")
	got := codingRuntimeChildReviewSummary(codingruntime.TaskFailed, summary, 400)
	if !strings.Contains(got, "read-only child status=failed") || !strings.Contains(got, "iterations=40") {
		t.Fatalf("review dropped the base facts: %q", got)
	}
	if !strings.Contains(got, "error=max iterations reached") {
		t.Fatalf("review dropped the failure cause: %q", got)
	}
	// A stored line that predates the schema (or model prose wearing the
	// prefix) is dropped, not passed through.
	oversize := "error=" + strings.Repeat("x", codingChildErrorFactMaxRunes+1)
	got = codingRuntimeChildReviewSummary(codingruntime.TaskFailed, codingHandoffStatusLine(codingruntime.TaskFailed)+"\n"+oversize, 400)
	if strings.Contains(got, "error=") {
		t.Fatalf("review accepted an oversized error line: %q", got)
	}
}

// A bare cancellation cause says nothing the status word does not already
// say — "error=cancelled" under an 已取消 row is noise, not a reason.
func TestCodingChildErrorFactLineDropsBareCancelCauses(t *testing.T) {
	for _, bare := range []string{"cancelled", "canceled", "context canceled", "CANCELLED"} {
		if got := codingChildErrorFactLine(codingruntime.TaskInterrupted, bare); got != "" {
			t.Fatalf("bare cancel cause %q must not become an error line: %q", bare, got)
		}
	}
	// A cause that says more than the status word still rides the line.
	if got := codingChildErrorFactLine(codingruntime.TaskInterrupted, "cancelled: ssh channel closed"); got != "error=cancelled: ssh channel closed" {
		t.Fatalf("a compound cause must stay: %q", got)
	}
}
