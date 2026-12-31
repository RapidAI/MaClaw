package guiapp

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestCodingRequestLooksExplicitWorkspaceClear(t *testing.T) {
	for _, text := range []string{
		"清空当前目录",
		"请把当前目录清空",
		"clear the current directory",
		"wipe the workspace",
		"delete all files in the folder",
	} {
		if !codingRequestLooksExplicitWorkspaceClear(text) {
			t.Fatalf("expected workspace-clear request: %q", text)
		}
	}
	for _, text := range []string{
		"怎么清空当前目录",
		"如何 clear the directory",
		"不要清空当前目录",
		"run the app",
		"fix the login bug",
	} {
		if codingRequestLooksExplicitWorkspaceClear(text) {
			t.Fatalf("did not expect workspace-clear request: %q", text)
		}
	}
}

func TestCodingRequestLooksModeratelyComplex(t *testing.T) {
	for _, text := range []string{
		"改为豪华版 hello world",
		"改为图形界面版",
		"实现登录并加测试",
		"add a login page with tests",
		"1. inspect auth\n2. implement jwt",
	} {
		if !codingRequestLooksModeratelyComplex(text) {
			t.Fatalf("expected moderately complex: %q", text)
		}
	}
	for _, text := range []string{
		"fix the button label",
		"fix a typo",
		"清空当前目录",
		"run the app",
	} {
		if codingRequestLooksModeratelyComplex(text) {
			t.Fatalf("did not expect moderately complex: %q", text)
		}
	}
}

func TestResolveCodingRequestDecisionPlansModerateRewrite(t *testing.T) {
	decision := (*IMMessageHandler)(nil).resolveCodingRequestDecision("", "改为豪华版 hello world")
	if decision.Kind != codingRequestImplementation || !decision.NeedsPlan {
		t.Fatalf("moderate rewrite must plan, got %#v", decision)
	}
}

func TestImplementationSessionKeepsWriteContract(t *testing.T) {
	written := stickyCodingWorkbenchMemory{FilesModified: []string{"/home/prj8/src/ui.cpp"}, TurnCount: 4}
	got := applyCodingSessionImplementationPosture(codingRequestDecision{Kind: codingRequestInquiry, NeedsPlan: true, Acceptance: codingOperationalAcceptanceLaunch}, written)
	if got.Kind != codingRequestImplementation || got.NeedsPlan || got.Acceptance != "" {
		t.Fatalf("a session that already wrote files must keep the implementation contract, got %#v", got)
	}
	created := applyCodingSessionImplementationPosture(codingRequestDecision{Kind: codingRequestInquiry}, stickyCodingWorkbenchMemory{FilesCreated: []string{"/home/prj8/src/ui.h"}})
	if created.Kind != codingRequestImplementation {
		t.Fatalf("created files are an implementation trajectory, got %#v", created)
	}
	blank := applyCodingSessionImplementationPosture(codingRequestDecision{Kind: codingRequestInquiry}, stickyCodingWorkbenchMemory{FilesModified: []string{"  "}})
	if blank.Kind != codingRequestInquiry {
		t.Fatalf("blank file records must not count as an implementation trajectory, got %#v", blank)
	}
	fresh := applyCodingSessionImplementationPosture(codingRequestDecision{Kind: codingRequestInquiry}, stickyCodingWorkbenchMemory{TurnCount: 1, SessionPlan: "开发一套系统信息查看软件"})
	if fresh.Kind != codingRequestInquiry {
		t.Fatalf("a plan without written files must stay inquiry, got %#v", fresh)
	}
	operational := applyCodingSessionImplementationPosture(codingRequestDecision{Kind: codingRequestOperational, Acceptance: codingOperationalAcceptanceLaunch}, written)
	if operational.Kind != codingRequestOperational || operational.Acceptance != codingOperationalAcceptanceLaunch {
		t.Fatalf("operational follow-up must not be rewritten, got %#v", operational)
	}
	if note := codingSessionWriteContractContext(codingRequestImplementation, written); !strings.Contains(note, "ssh_write_file") || !strings.Contains(note, "ssh_bash") {
		t.Fatalf("an implementation turn in a session that already wrote files must carry the write contract, got %q", note)
	}
	if note := codingSessionWriteContractContext(codingRequestOperational, written); note != "" {
		t.Fatalf("a run/build turn must not be told to edit source, got %q", note)
	}
	if note := codingSessionWriteContractContext(codingRequestInquiry, written); note != "" {
		t.Fatalf("inquiry without the session upgrade must not carry the write contract, got %q", note)
	}
	if note := codingSessionWriteContractContext(codingRequestImplementation, stickyCodingWorkbenchMemory{}); note != "" {
		t.Fatalf("a session with no written files has no write contract to carry, got %q", note)
	}
}

func TestApplyRemoteCodingTurnFileAuditKeepsEarlierStepWrites(t *testing.T) {
	result := &RemoteCodingSubAgentResult{FilesModified: []string{"/home/prj8/src/late.cpp"}}
	applyRemoteCodingTurnFileAudit(result,
		[]string{"/home/prj8/CMakeLists.txt", "  ", "/home/prj8/src/late.cpp"},
		[]string{"/home/prj8/src/ui.cpp", "/home/prj8/src/ui.cpp"},
	)
	if strings.Join(result.FilesModified, ",") != "/home/prj8/CMakeLists.txt,/home/prj8/src/late.cpp" {
		t.Fatalf("modified audit = %#v", result.FilesModified)
	}
	if strings.Join(result.FilesCreated, ",") != "/home/prj8/src/ui.cpp" {
		t.Fatalf("created audit = %#v", result.FilesCreated)
	}
	applyRemoteCodingTurnFileAudit(nil, []string{"a"}, []string{"b"})
}

func TestApplyCodingRequestPlanFloorPromotesModerateImplementation(t *testing.T) {
	got := applyCodingRequestPlanFloor(codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false}, "改为豪华版 hello world")
	if !got.NeedsPlan {
		t.Fatal("moderate implementation must get a planning boundary")
	}
	got = applyCodingRequestPlanFloor(codingRequestDecision{Kind: codingRequestOperational, NeedsPlan: false}, "改为豪华版 hello world")
	if got.NeedsPlan {
		t.Fatal("operational requests must not gain a planning boundary")
	}
}

func TestResolveCodingRequestDecisionForcesWorkspaceClearToImplementation(t *testing.T) {
	decision := (*IMMessageHandler)(nil).resolveCodingRequestDecision("", "清空当前目录")
	if decision.Kind != codingRequestImplementation || decision.NeedsPlan {
		t.Fatalf("workspace clear must be a direct implementation turn, got %#v", decision)
	}
}

func TestCodingRequestClassifierPromptTreatsWorkspaceClearAsImplementation(t *testing.T) {
	if !strings.Contains(codingRequestClassifierSystemPrompt, "clearing or emptying the current project directory is implementation") &&
		!strings.Contains(codingRequestClassifierSystemPrompt, "Clearing or emptying the current project directory is implementation") {
		t.Fatalf("classifier prompt must not treat workspace clear as operational: %s", codingRequestClassifierSystemPrompt)
	}
	if !strings.Contains(codingRequestClassifierSystemPrompt, `acceptance":"launch|command"`) {
		t.Fatalf("classifier prompt must own the operational evidence contract: %s", codingRequestClassifierSystemPrompt)
	}
	if strings.Contains(codingRequestClassifierSystemPrompt, "actually run something is operational with acceptance launch") {
		t.Fatal("classifier prompt must not treat every run request as a project launch")
	}
	if !strings.Contains(codingRequestClassifierSystemPrompt, "Session context:") {
		t.Fatalf("classifier prompt must explain how to classify follow-ups with session context: %s", codingRequestClassifierSystemPrompt)
	}
}

func TestCodingInquiryGitSubmoduleAndConfigReadOnly(t *testing.T) {
	for _, cmd := range []string{
		"git submodule status",
		`git -C E:\workprj\mousia_v6\filetype submodule status`,
		"git submodule status --recursive",
		"git submodule status -- common",
		"git config --local --list",
		"git config --list",
		"git config -l",
		"git config --get remote.origin.url",
		"git config --file .gitmodules --list",
	} {
		if msg := rejectCodingInquiryShellCommand(cmd); msg != "" {
			t.Fatalf("read-only git inspection %q unexpectedly rejected: %s", cmd, msg)
		}
	}
	for _, cmd := range []string{
		"git submodule",
		"git submodule init",
		"git submodule update --init common",
		"git submodule foreach echo hi",
		"git config user.name test",
		"git config --add core.pager sh",
		"git config --unset user.name",
		"git config --edit",
		"git config -e",
		"git config --list --unset user.name",
	} {
		if msg := rejectCodingInquiryShellCommand(cmd); msg == "" {
			t.Fatalf("mutating/unsupported git command %q unexpectedly allowed", cmd)
		}
	}
}

func TestFormatCodingRequestClassifierInputIncludesSessionContext(t *testing.T) {
	raw := "common是在submodule中，需要checkout时取出"
	if got := formatCodingRequestClassifierInput(raw, stickyCodingWorkbenchMemory{}); got != raw {
		t.Fatalf("fresh session must send bare user text, got %q", got)
	}
	if got := formatCodingRequestClassifierInput(raw, stickyCodingWorkbenchMemory{TurnCount: 2}); got != raw {
		t.Fatalf("turn count without context text must send bare user text, got %q", got)
	}
	dedup := formatCodingRequestClassifierInput(raw, stickyCodingWorkbenchMemory{
		TurnCount:    1,
		SessionPlan:  "编译并安装",
		LastUserText: "编译并安装",
	})
	if strings.Contains(dedup, "Previous user message:") {
		t.Fatalf("must not repeat Session goal as Previous user message:\n%s", dedup)
	}
	mem := stickyCodingWorkbenchMemory{
		TurnCount:    2,
		SessionPlan:  "编译并安装",
		LastUserText: "在项目目录中使用cmake编译整个工程",
		LastSummary:  "构建失败：common 目录为空，缺少头文件",
	}
	got := formatCodingRequestClassifierInput(raw, mem)
	for _, want := range []string{
		"Session context:",
		"Turn: 3",
		"Session goal: 编译并安装",
		"Previous user message: 在项目目录中使用cmake编译整个工程",
		"Previous turn summary: 构建失败：common 目录为空，缺少头文件",
		"Current user message:\n" + raw,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("classifier input missing %q:\n%s", want, got)
		}
	}
}

func TestResolveCodingRequestDecisionPassesSessionContext(t *testing.T) {
	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"kind\":\"operational\",\"needs_plan\":false,\"acceptance\":\"command\"}"}}]}`))
	}))
	defer srv.Close()

	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		if app.memoryStore != nil {
			app.memoryStore.Stop()
		}
		app.closeSemanticInvocationStore()
	})
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{{
		Name:          "TestLLM",
		URL:           srv.URL,
		Model:         "test-model",
		Protocol:      "openai",
		IsCustom:      true,
		AuthType:      "none",
		ContextLength: 16000,
	}}, "TestLLM"); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	h := &IMMessageHandler{app: app, client: srv.Client()}

	const userID = "desktop-user:test-session-ctx"
	h.stickyCodingWorkbenchMemory.Store(stickyCodingMemoryKey(userID), stickyCodingWorkbenchMemory{
		TurnCount:    2,
		SessionPlan:  "编译并安装",
		LastUserText: "在项目目录中使用cmake编译整个工程",
		LastSummary:  "构建失败：common 目录为空",
	})

	decision := h.resolveCodingRequestDecision(userID, "common是在submodule中，需要checkout时取出")
	if decision.Kind != codingRequestOperational || decision.Acceptance != codingOperationalAcceptanceCommand {
		t.Fatalf("unexpected decision: %#v", decision)
	}
	for _, want := range []string{
		"Session context:",
		"编译并安装",
		"构建失败：common 目录为空",
		"common是在submodule中，需要checkout时取出",
	} {
		if !strings.Contains(capturedBody, want) {
			t.Fatalf("classifier request body missing %q:\n%s", want, capturedBody)
		}
	}
}

func TestParseCodingRequestDecision(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		kind codingRequestKind
		plan bool
	}{
		{`{"kind":"inquiry","needs_plan":false}`, codingRequestInquiry, false},
		{`{"kind":"operational","needs_plan":false}`, codingRequestOperational, false},
		{`{"kind":"operational","needs_plan":true}`, codingRequestOperational, false},
		{`{"kind":"inquiry","needs_plan":true}`, codingRequestInquiry, false},
		{`{"kind":"implementation","needs_plan":true}`, codingRequestImplementation, true},
	} {
		decision, ok := parseCodingRequestDecision(tc.raw)
		if !ok || decision.Kind != tc.kind || decision.NeedsPlan != tc.plan {
			t.Fatalf("parseCodingRequestDecision(%q) = %#v, %v", tc.raw, decision, ok)
		}
	}
	for _, raw := range []string{"", `{"kind":"unknown","needs_plan":false}`, "not json"} {
		if _, ok := parseCodingRequestDecision(raw); ok {
			t.Fatalf("invalid classifier response accepted: %q", raw)
		}
	}
	decision, ok := parseCodingRequestDecision(`{"kind":"operational","needs_plan":false}`)
	if !ok || decision.Acceptance != codingOperationalAcceptanceLaunch {
		t.Fatalf("omitted operational acceptance must stay launch, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"operational","needs_plan":true,"acceptance":"Command"}`)
	if !ok || decision.NeedsPlan || decision.Acceptance != codingOperationalAcceptanceCommand {
		t.Fatalf("command acceptance = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"operational","needs_plan":false,"acceptance":"yes"}`)
	if !ok || decision.Acceptance != codingOperationalAcceptanceLaunch {
		t.Fatalf("unknown acceptance must not loosen the gate, got %#v", decision)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":true,"acceptance":"command"}`)
	if !ok || decision.Acceptance != "" {
		t.Fatalf("implementation must drop acceptance, got %#v", decision)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"inquiry","needs_plan":false,"acceptance":"COMMAND"}`)
	if !ok || decision.Acceptance != "" {
		t.Fatalf("inquiry must drop acceptance, got %#v", decision)
	}
	decision, ok = parseCodingRequestDecision("{\"kind\":\" Inquiry \",\"needs_plan\":true}")
	if !ok || decision.Kind != codingRequestInquiry || decision.NeedsPlan {
		t.Fatalf("padded inquiry kind = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"IMPLEMENTATION","needs_plan":false}`)
	if !ok || decision.Kind != codingRequestImplementation || decision.NeedsPlan {
		t.Fatalf("capitalized implementation kind = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"inquiry","needs_plan":false,"acceptance":null}`)
	if !ok || decision.Kind != codingRequestInquiry || decision.NeedsPlan || decision.Acceptance != "" {
		t.Fatalf("null acceptance must keep inquiry, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"inquiry","needs_plan":null}`)
	if !ok || decision.Kind != codingRequestInquiry || decision.NeedsPlan {
		t.Fatalf("null needs_plan must keep inquiry, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":"true"}`)
	if !ok || decision.Kind != codingRequestImplementation || !decision.NeedsPlan {
		t.Fatalf("stringly true needs_plan = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":"True"}`)
	if !ok || !decision.NeedsPlan {
		t.Fatalf("capitalized stringly true needs_plan = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":"false"}`)
	if !ok || decision.NeedsPlan {
		t.Fatalf("stringly false needs_plan = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":"yes"}`)
	if !ok || decision.Kind != codingRequestImplementation || decision.NeedsPlan {
		t.Fatalf("needs_plan word must stay false, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":1}`)
	if !ok || !decision.NeedsPlan {
		t.Fatalf("numeric needs_plan 1 = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":0}`)
	if !ok || decision.NeedsPlan {
		t.Fatalf("numeric needs_plan 0 = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":2}`)
	if !ok || decision.NeedsPlan {
		t.Fatalf("numeric needs_plan 2 must stay false, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"operational","needs_plan":"true","acceptance":null}`)
	if !ok || decision.Kind != codingRequestOperational || decision.NeedsPlan || decision.Acceptance != codingOperationalAcceptanceLaunch {
		t.Fatalf("null acceptance operational = %#v %v", decision, ok)
	}
	if _, ok = parseCodingRequestDecision(`{"kind":"unknown","needs_plan":null}`); ok {
		t.Fatal("unknown kind with null needs_plan must be rejected")
	}
	if _, ok = parseCodingRequestDecision(`{"kind":"inquiry|operational|implementation","needs_plan":false}`); ok {
		t.Fatal("schema kind token must be rejected")
	}
	decision, ok = parseCodingRequestDecision("\uFEFF" + `{"kind":"inquiry","needs_plan":false,"acceptance":null}`)
	if !ok || decision.Kind != codingRequestInquiry {
		t.Fatalf("BOM inquiry = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision("```json\n{\"kind\":\"inquiry\",\"needs_plan\":\"false\",\"acceptance\":null}\n```")
	if !ok || decision.Kind != codingRequestInquiry || decision.NeedsPlan || decision.Acceptance != "" {
		t.Fatalf("fenced stringly inquiry = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision("Schema: {\"kind\":\"inquiry|operational|implementation\",\"needs_plan\":true|false,\"acceptance\":\"launch|command\"}\n{\"kind\":\"inquiry\",\"needs_plan\":false,\"acceptance\":null}")
	if !ok || decision.Kind != codingRequestInquiry || decision.Acceptance != "" {
		t.Fatalf("schema echo must not hide the later inquiry, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision("{\"kind\":\"implementation\",\"needs_plan\":false}\n{\"kind\":\"inquiry\",\"needs_plan\":false}")
	if !ok || decision.Kind != codingRequestInquiry {
		t.Fatalf("last valid object must win, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision("{\"kind\":\"inquiry\",\"needs_plan\":false}\n{\"kind\":\"inquiry|operational|implementation\",\"needs_plan\":false}")
	if !ok || decision.Kind != codingRequestInquiry {
		t.Fatalf("trailing schema echo must not erase inquiry, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"implementation","needs_plan":false,"note":{"kind":"inquiry","needs_plan":true}}`)
	if !ok || decision.Kind != codingRequestImplementation || decision.NeedsPlan {
		t.Fatalf("nested object must not replace the document kind, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision("{\"kind\":\"inquiry\",\"needs_plan\":\"false\",\"acceptance\":null,}")
	if !ok || decision.Kind != codingRequestInquiry || decision.NeedsPlan || decision.Acceptance != "" {
		t.Fatalf("trailing comma must keep inquiry, got %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision("{\"kind\":\"implementation\",\"needs_plan\":true,}")
	if !ok || decision.Kind != codingRequestImplementation || !decision.NeedsPlan {
		t.Fatalf("trailing comma implementation = %#v %v", decision, ok)
	}
	decision, ok = parseCodingRequestDecision(`{"kind":"inquiry","needs_plan":false,"note":"keep, } this"}`)
	if !ok || decision.Kind != codingRequestInquiry {
		t.Fatalf("comma inside a string must stay inquiry, got %#v %v", decision, ok)
	}
	if _, ok = parseCodingRequestDecision(`{"kind":"unknown","needs_plan":false,}`); ok {
		t.Fatal("trailing comma must not accept an unknown kind")
	}
}

func TestResolveCodingWorkbenchTasksWithDecisionKeepsSimpleImplementationDirectInApproveMode(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	tasks, plan, planned := h.resolveCodingWorkbenchTasksWithDecision(
		userID,
		"fix the button label",
		"D:/repo",
		stickyCodingWorkbenchMemory{PlanMode: codingPlanModeApprove},
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil,
		nil,
	)
	if planned || plan != "" || len(tasks) != 1 {
		t.Fatalf("simple implementation must stay direct in approve mode: planned=%v plan=%q tasks=%d", planned, plan, len(tasks))
	}
}
func TestCodingRequestNeedsPlanFallbackRequiresExplicitSteps(t *testing.T) {
	for _, text := range []string{
		strings.Repeat("broad implementation request ", 12),
		"first investigate the architecture\nthen implement the migration\nfinally verify the deployment",
	} {
		if codingRequestNeedsPlanFallback(text) {
			t.Fatalf("fallback must not create a planning boundary from wording alone: %q", text)
		}
	}
	if !codingRequestNeedsPlanFallback("1. inspect the module\n2. implement the change") {
		t.Fatal("explicit numbered steps must retain their planning boundary")
	}
}
func TestApprovedCodingPlanDecisionIsAlwaysImplementation(t *testing.T) {
	decision := approvedCodingPlanDecision()
	if decision.Kind != codingRequestImplementation || !decision.NeedsPlan {
		t.Fatalf("approved plan decision = %#v", decision)
	}
}
func TestCodingTaskRequestKindUsesPropagatedDecision(t *testing.T) {
	if !codingTaskLooksOperational(&TaskItem{RequestKind: codingRequestOperational}) {
		t.Fatal("operational task should use propagated decision")
	}
	if !codingTaskLooksInquiry(&TaskItem{RequestKind: codingRequestInquiry}) {
		t.Fatal("inquiry task should use propagated decision")
	}
	if codingTaskLooksOperational(&TaskItem{Title: "run the app"}) {
		t.Fatal("subagent must not reclassify task wording")
	}
}

func TestCodingTaskLooksOperationalRejectsWorkspaceClear(t *testing.T) {
	if codingTaskLooksOperational(&TaskItem{Title: "清空当前目录", RequestKind: codingRequestOperational}) {
		t.Fatal("workspace clear must not use operational launch/build scoring")
	}
	if codingTaskLooksOperational(&TaskItem{Description: "wipe the workspace", RequestKind: codingRequestOperational}) {
		t.Fatal("english workspace wipe must not use operational scoring")
	}
	if !codingTaskLooksOperational(&TaskItem{Title: "run the app", RequestKind: codingRequestOperational}) {
		t.Fatal("a real run/build request must stay operational")
	}
}

func TestForceWorkspaceClearCodingDecision(t *testing.T) {
	got := forceWorkspaceClearCodingDecision("清空当前目录", codingRequestDecision{Kind: codingRequestOperational, NeedsPlan: false})
	if got.Kind != codingRequestImplementation || got.NeedsPlan {
		t.Fatalf("leaked operational wipe must become implementation, got %#v", got)
	}
	got = forceWorkspaceClearCodingDecision("run the app", codingRequestDecision{Kind: codingRequestOperational, NeedsPlan: false})
	if got.Kind != codingRequestOperational {
		t.Fatalf("real run/build must stay operational, got %#v", got)
	}
	got = forceWorkspaceClearCodingDecision(codingPlanApproveExecuteMarker+" 清空当前目录", codingRequestDecision{Kind: codingRequestOperational, NeedsPlan: false})
	if got.Kind != codingRequestImplementation || got.NeedsPlan {
		t.Fatalf("approve-prefixed wipe must become implementation, got %#v", got)
	}
}

func TestNormalizeCodingWorkspaceClearTextStripsApproveMarker(t *testing.T) {
	if got := normalizeCodingWorkspaceClearText(codingPlanApproveExecuteMarker + " 清空当前目录"); got != "清空当前目录" {
		t.Fatalf("normalized approve-prefixed wipe = %q", got)
	}
	if !codingRequestIsPureWorkspaceClear(normalizeCodingWorkspaceClearText(codingPlanApproveExecuteMarker + " 清空当前目录")) {
		t.Fatal("approve-prefixed wipe must remain a pure host-clear")
	}
	if codingRequestIsPureWorkspaceClear(codingPlanApproveExecuteMarker + " 清空当前目录") {
		t.Fatal("raw approve marker must not look like a pure wipe without normalization")
	}
}
func TestSummarizeOperationalSubAgentQuality(t *testing.T) {
	// Empty no-tool operational run fails with a clear ops diagnostic (not implement no-change matrix).
	st, sum, n := summarizeOperationalSubAgentQuality(codingSubAgentAudit{}, agent.LoopResult{ToolCalls: 0})
	if st != codingSubAgentQualityFailed || n != 1 || !strings.Contains(sum, "ran no tools") {
		t.Fatalf("empty ops quality = %q %q %d", st, sum, n)
	}
	// Successful launch is enough — no file edits required.
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{{Command: ".\\snake.exe", Succeeded: true, Summary: "started"}},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
		t.Fatalf("bash ops quality = %q %q %d", st, sum, n)
	}
	// dir/ls alone must NOT pass.
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{{Command: "dir", Succeeded: true, Summary: "files..."}},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "no launch/build command") {
		t.Fatalf("dir-only ops quality should fail, got %q %q %d", st, sum, n)
	}
	// mkdir alone must NOT pass (not launch/build evidence).
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{{Command: "mkdir tmpout", Succeeded: true, Summary: "ok"}},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityFailed || n != 1 {
		t.Fatalf("mkdir-only ops quality should fail, got %q %q %d", st, sum, n)
	}
	// Unknown non-launch shell (e.g. hostname) must NOT pass either.
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{{Command: "hostname", Succeeded: true, Summary: "pc"}},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("hostname-only ops quality should fail as non-launch, got %q %q %d", st, sum, n)
	}
	// Get-ChildItem then real launch: launch evidence wins.
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{
			{Command: "Get-ChildItem", Succeeded: true, Summary: "list"},
			{Command: "cmd /c .\\build_and_run.bat", Succeeded: true, Summary: "ok"},
		},
	}, agent.LoopResult{ToolCalls: 2})
	if st != codingSubAgentQualityPassed || n != 0 {
		t.Fatalf("list+launch should pass, got %q %q %d", st, sum, n)
	}
	// Compound dir && launch in one shell line should count as launch.
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{
			{Command: "dir ; .\\snake.exe", Succeeded: true, Summary: "started"},
		},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityPassed || n != 0 {
		t.Fatalf("compound dir;launch should pass, got %q %q %d", st, sum, n)
	}
	// Read-only inspection without launch must NOT pass (would fake "已运行").
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllFilesRead: []string{"README.md"},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityFailed || n != 1 || !strings.Contains(sum, "no launch/build command") {
		t.Fatalf("inspection-only ops quality should fail, got %q %q %d", st, sum, n)
	}
	// Failed launch commands fail clearly.
	st, sum, n = summarizeOperationalSubAgentQuality(codingSubAgentAudit{
		AllCommandsRun: []CodingSubAgentCommandResult{{Command: ".\\snake.exe", Succeeded: false, Summary: "not found"}},
	}, agent.LoopResult{ToolCalls: 1})
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "failed") {
		t.Fatalf("failed launch ops quality = %q %q %d", st, sum, n)
	}
}

func TestOperationalCommandAcceptanceFollowsClassifierDecision(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: `cat /etc/os-release | head -5; echo "---"; uname -a`, Succeeded: true},
		{Command: `which iostat 2>/dev/null && echo "iostat already installed" || echo "iostat NOT installed"`, Succeeded: true},
		{Command: `apt-get install -y sysstat 2>&1 | tail -15`, Succeeded: true},
		{Command: `iostat -V 2>&1 | head -3; echo "=== sample ==="; iostat 1 2 2>&1`, Succeeded: true},
		{Command: `echo "load"; uptime; free -h; df -h`, Succeeded: true},
	}
	st, sum, n := summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, commands, len(commands), "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("host command contract should pass on a non-probe command, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeRemoteOperationalQuality(codingOperationalAcceptanceCommand, commands, len(commands))
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("remote host command contract should pass, got %q %q %d", st, sum, n)
	}

	// Wording is not a second classifier. An install sentence under the launch
	// contract still fails, and a neutral title under the command contract passes.
	st, sum, n = summarizeOperationalSubAgentQualityForTask(&TaskItem{
		Title: "安装iostat", Description: "查看服务器状态", RequestKind: codingRequestOperational,
	}, codingSubAgentAudit{AllCommandsRun: commands}, agent.LoopResult{ToolCalls: len(commands)})
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("task wording must not switch the launch contract, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalSubAgentQualityForTask(&TaskItem{
		Title: "T1", RequestKind: codingRequestOperational, OperationalAcceptance: codingOperationalAcceptanceCommand,
	}, codingSubAgentAudit{AllCommandsRun: commands}, agent.LoopResult{ToolCalls: len(commands)})
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("stored command contract should pass without reading the title, got %q %q %d", st, sum, n)
	}

	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, commands, len(commands), "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("package install must not pass a project launch, got %q %q %d", st, sum, n)
	}

	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: `which iostat || echo missing`, Succeeded: true},
		{Command: "hostname", Succeeded: true},
		{Command: "sudo hostname", Succeeded: true},
		{Command: `cat /etc/os-release | head -5; uname -a`, Succeeded: true},
	}, 4, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
		t.Fatalf("probes must not pass the command contract, got %q %q %d", st, sum, n)
	}

	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "sudo apt-get install -y sysstat", Succeeded: false, Summary: "permission denied"},
		{Command: "true", Succeeded: true},
		{Command: "printf ok", Succeeded: true},
	}, 3, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "host command failed") {
		t.Fatalf("a no-op must not hide a failed host command, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptance(" Command "), []CodingSubAgentCommandResult{
		{Command: "command apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 {
		t.Fatalf("command builtin wrapping a host action should pass, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "command -v iostat", Succeeded: true},
		{Command: "sudo command -v iostat", Succeeded: true},
		{Command: "test -x /usr/bin/iostat", Succeeded: true},
	}, 3, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
		t.Fatalf("name lookup must not pass the command contract, got %q %q %d", st, sum, n)
	}

	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "uptime; free -h; df -h", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 {
		t.Fatalf("non-probe status command should pass the command contract, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "df -h", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
		t.Fatalf("df alone must not pass the command contract, got %q %q %d", st, sum, n)
	}

	// A wrapper is not the action. The probe check has to see the program that
	// runs, including when sudo keeps bash -c in the same segment.
	for _, command := range []string{
		"bash -c hostname",
		"bash -lc hostname",
		"sh -c hostname",
		"sudo bash -c hostname",
		"sudo -u root hostname",
		"nice hostname",
		"nice -n 19 hostname",
		"nohup hostname",
		"stdbuf -oL hostname",
		"ionice -c 3 hostname",
		"setsid hostname",
		"sudo nice hostname",
		"timeout 5 hostname",
		"powershell -ExecutionPolicy Bypass -Command hostname",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("wrapped probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("wrapped probe %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		`bash -c "apt-get install -y sysstat"`,
		`sudo bash -c "apt-get install -y sysstat"`,
		"nice apt-get install -y sysstat",
		"nohup iostat",
		`bash -lc "iostat 1 2"`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
			t.Fatalf("wrapped host command %q should pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("wrapped host command %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: `bash -c "apt-get install -y sysstat"`, Succeeded: false, Summary: "permission denied"},
		{Command: "true", Succeeded: true},
	}, 2, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "host command failed") {
		t.Fatalf("a wrapped failure must stay failed, got %q %q %d", st, sum, n)
	}

	// Privilege and su -c hide the program from a classifier that only looks at
	// the first token. The launch contract has to see the program; a probe
	// behind the same prefix stays a probe.
	for _, command := range []string{
		`sudo .\snake.exe`,
		`sudo -u root .\snake.exe`,
		`sudo -g wheel .\snake.exe`,
		`sudo bash -c .\snake.exe`,
		`su -c .\snake.exe`,
		`su root -c .\snake.exe`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
			t.Fatalf("wrapped launch %q should pass, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: `sudo .\snake.exe`, Succeeded: false, Summary: "not found"},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "failed") {
		t.Fatalf("failed wrapped launch should report the failure, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: "sudo dir", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "no launch/build command") {
		t.Fatalf("sudo in front of a listing is still a listing, got %q %q %d", st, sum, n)
	}
	for _, command := range []string{
		"sudo -g wheel hostname",
		"sudo -p password hostname",
		"su -c hostname",
		"su root -c hostname",
		"pkexec hostname",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("wrapped probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: `su -c "apt-get install -y sysstat"`, Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("su -c of a host command should pass, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: `su -c "apt-get install -y sysstat"`, Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("su -c of a package install must not pass a project launch, got %q %q %d", st, sum, n)
	}
	// The quoted payload is the command line, not one opaque program name.
	for _, command := range []string{
		`su -c "df -h"`,
		`eval "df -h"`,
		`sudo su -c "echo hi"`,
		`su -c -- hostname`,
		`eval "echo hi"`,
		`su -c "hostname; df -h"`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("quoted probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		`eval "apt-get install -y sysstat"`,
		`sudo su -c "apt-get install -y sysstat"`,
		`su -c "echo start; apt-get install -y sysstat"`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
			t.Fatalf("quoted host command %q should pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("quoted host command %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		`su -c "go run ."`,
		`eval "python app.py"`,
		`su -c "C:\Program Files\snake.exe"`,
		`su -c "C:\Program Files\snake.exe --debug"`,
		`C:\Program Files\snake.exe`,
		`C:/Program Files/snake.exe`,
		`./snake src/test`,
		`./snake src/echo`,
		`.\snake src\test`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
			t.Fatalf("quoted launch %q should pass, got %q %q %d", command, st, sum, n)
		}
	}
	// An absolute program plus an argument is not a path that contains a space.
	// A spaced path is still one program, so hostname.exe stays a probe.
	for _, command := range []string{
		`su -c "/bin/echo hi"`,
		`eval "/usr/bin/cat /etc/os-release"`,
		`su -c "/bin/echo files\x"`,
		`su -c "C:\Program Files\hostname.exe"`,
		`C:\Program Files\hostname.exe`,
		`C:/Program Files/hostname.exe`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("program path %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		`su -c "C:\Program Files\hostname.exe"`,
		`C:\Program Files\hostname.exe`,
		`C:/Program Files/hostname.exe`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("spaced hostname %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: `su -c "/usr/bin/apt-get install -y sysstat"`, Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("quoted absolute apt-get should pass the command contract, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: `su -c "/usr/bin/apt-get install -y sysstat"`, Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("quoted absolute apt-get must not pass a project launch, got %q %q %d", st, sum, n)
	}

	// An option value is not the program. bash -o pipefail -c still has to
	// show the payload, and exec/eval are prefixes in the same way.
	for _, command := range []string{
		"bash -o pipefail -c hostname",
		"sudo bash -o pipefail -c hostname",
		"bash --rcfile /dev/null -c hostname",
		"exec hostname",
		"exec -a app hostname",
		"exec -c hostname",
		"eval hostname",
		"eval -- hostname",
		"sudo exec hostname",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("hidden probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("hidden probe %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		`bash -o pipefail -c "apt-get install -y sysstat"`,
		"exec apt-get install -y sysstat",
		"eval apt-get install -y sysstat",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
			t.Fatalf("hidden host command %q should pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("hidden host command %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		"$(hostname)",
		"$(echo true)",
		"(hostname)",
		"{ hostname; }",
		"builtin hostname",
		"builtin -- hostname",
		"command hostname",
		`bash -c '$(hostname)'`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("syntax-wrapped probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
	}
	for _, command := range []string{
		"/usr/bin/hostname",
		"/bin/echo hi",
		"/usr/bin/cat /etc/os-release",
		"/usr/bin/env hostname",
		"./hostname",
		`c:\windows\system32\hostname.exe`,
		"hostname.exe",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("path probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") && !strings.Contains(sum, "no launch/build command") {
			t.Fatalf("path probe %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	// /bin/echo and /usr/bin/cat are listings. hostname is not, so the launch
	// failure stays the unknown-command message. Absolute apt-get is a host
	// command, not a project launch.
	for _, command := range []string{
		"python.exe",
		"py.exe",
		"./python",
		`c:\python\python.exe`,
		"/usr/bin/python3",
		"bash hostname.exe",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("bare interpreter %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: "/usr/bin/hostname", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("absolute hostname must stay a non-launch, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "/usr/bin/apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("absolute apt-get should pass the command contract, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: "/usr/bin/apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("absolute apt-get must not pass a project launch, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "/usr/bin/env apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("path-qualified env should reveal apt-get, got %q %q %d", st, sum, n)
	}
	// env -C is lowercased to -c before the option table runs. The directory
	// is not the program.
	for _, command := range []string{
		"env -C /tmp hostname",
		"sudo env -C /tmp hostname",
		"/usr/bin/env -C /var hostname",
		"env --chdir /tmp hostname",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("env chdir probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("env chdir probe %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "env -C /tmp apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("env chdir should reveal apt-get, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: "env -C /tmp apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
		t.Fatalf("env chdir apt-get must not pass a project launch, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: `env -C /tmp .\snake.exe`, Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
		t.Fatalf("env chdir should reveal a launch, got %q %q %d", st, sum, n)
	}
	// A relative directory is still the chdir value, not the program.
	for _, command := range []string{
		"env -C build hostname",
		"sudo env -C build hostname",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none performed the host action") {
			t.Fatalf("relative env chdir probe %q must not pass the command contract, got %q %q %d", command, st, sum, n)
		}
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityFailed || !strings.Contains(sum, "none looked like launch/build") {
			t.Fatalf("relative env chdir probe %q must not pass a project launch, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
		{Command: "env -C build ./snake", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
		t.Fatalf("relative env chdir should reveal a launch, got %q %q %d", st, sum, n)
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "env -C build apt-get install -y sysstat", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("relative env chdir should reveal apt-get, got %q %q %d", st, sum, n)
	}
	if msg := rejectCodingOperationalShellCommand("env -C build rm -rf /tmp/app"); msg == "" {
		t.Fatal("relative env chdir must not hide rm from the operational shell policy")
	}
	for _, command := range []string{
		"/home/test4/app",
		"/usr/bin/python3 app.py",
		"./snake",
		"snake.exe",
		"build_and_run.bat",
		"python.exe app.py",
		"bash snake.exe",
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
			t.Fatalf("project launch %q should pass, got %q %q %d", command, st, sum, n)
		}
	}
	st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceCommand, []CodingSubAgentCommandResult{
		{Command: "$(apt-get install -y sysstat)", Succeeded: true},
	}, 1, "")
	if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "host command evidence") {
		t.Fatalf("substitution of a host command should pass, got %q %q %d", st, sum, n)
	}
	for _, command := range []string{
		`bash -o pipefail -c .\snake.exe`,
		`sudo bash -o pipefail -c .\snake.exe`,
	} {
		st, sum, n = summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, []CodingSubAgentCommandResult{
			{Command: command, Succeeded: true},
		}, 1, "")
		if st != codingSubAgentQualityPassed || n != 0 || !strings.Contains(sum, "launch/build command evidence") {
			t.Fatalf("shell option must not hide a launch %q, got %q %q %d", command, st, sum, n)
		}
	}
}

func TestSummarizeOperationalSubAgentQualityRejectsWorkspaceClear(t *testing.T) {
	st, sum, n := summarizeOperationalSubAgentQualityForTask(
		&TaskItem{Title: "清空当前目录", RequestKind: codingRequestOperational},
		codingSubAgentAudit{AllCommandsRun: []CodingSubAgentCommandResult{{Command: ".\\hello.exe", Succeeded: true, Summary: "ok"}}},
		agent.LoopResult{ToolCalls: 1},
	)
	if st != codingSubAgentQualityFailed || n != 1 || !strings.Contains(sum, "workspace clear") {
		t.Fatalf("leftover launch must not pass a wipe, got %q %q %d", st, sum, n)
	}
}

func TestClassifyOperationalShellCommand(t *testing.T) {
	if classifyOperationalShellCommand("dir") != operationalShellInspection {
		t.Fatal("dir should be inspection")
	}
	if classifyOperationalShellCommand(".\\snake.exe") != operationalShellLaunchBuild {
		t.Fatal("exe should be launch/build")
	}
	if classifyOperationalShellCommand("dir ; .\\snake.exe") != operationalShellLaunchBuild {
		t.Fatal("compound dir;exe should be launch/build")
	}
	if classifyOperationalShellCommand("cmd /c .\\build_and_run.bat") != operationalShellLaunchBuild {
		t.Fatal("cmd /c bat should be launch/build")
	}
	if classifyOperationalShellCommand("go run .") != operationalShellLaunchBuild {
		t.Fatal("go run should be launch/build")
	}
	if classifyOperationalShellCommand("mkdir x") == operationalShellLaunchBuild {
		t.Fatal("mkdir must not count as launch/build")
	}
	// Bare "." / ".." must not count as launch (path-token edge case).
	if classifyOperationalShellCommand(".") == operationalShellLaunchBuild ||
		classifyOperationalShellCommand("..") == operationalShellLaunchBuild {
		t.Fatal("bare . / .. must not count as launch/build")
	}
	// Bare python/node without a script is not launch evidence.
	if classifyOperationalShellCommand("python") == operationalShellLaunchBuild ||
		classifyOperationalShellCommand("node") == operationalShellLaunchBuild {
		t.Fatal("bare interpreter must not count as launch/build")
	}
	if classifyOperationalShellCommand("python main.py") != operationalShellLaunchBuild {
		t.Fatal("python script should count as launch/build")
	}
	if classifyOperationalShellCommand("hostname") != operationalShellUnknown {
		t.Fatalf("hostname should be unknown non-launch, got %v", classifyOperationalShellCommand("hostname"))
	}
}

func TestIsOperationalInspectionOnlyCommand(t *testing.T) {
	if !isOperationalInspectionOnlyCommand("dir") || !isOperationalInspectionOnlyCommand("Get-ChildItem -Force") {
		t.Fatal("listing commands should be inspection-only")
	}
	if isOperationalInspectionOnlyCommand(".\\snake.exe") || isOperationalInspectionOnlyCommand("cmd /c .\\build_and_run.bat") {
		t.Fatal("launch/build commands should not be inspection-only")
	}
	if isOperationalInspectionOnlyCommand("dir ; .\\snake.exe") {
		t.Fatal("compound with launch must not be pure inspection-only")
	}
}

func TestCodingInquiryToolFiltersAreReadOnly(t *testing.T) {
	if !isCodingInquiryTool("read_file") || !isCodingInquiryTool("code_navigation") || !isCodingInquiryTool(codeSearchToolName) || !isCodingInquiryTool("knowledge_image_search") || !isCodingInquiryTool("ocr_recognize") {
		t.Fatal("local inquiry must retain read/navigation/OCR tools")
	}
	if isCodingInquiryTool("write_file") || isCodingInquiryTool("todo_write") {
		t.Fatal("local inquiry must not expose mutation/planning tools")
	}
	if !isRemoteCodingInquiryTool("ssh_read_file") || !isRemoteCodingInquiryTool("ssh_list_dir") {
		t.Fatal("remote inquiry must retain SSH read tools")
	}
	if !isRemoteCodingInquiryTool("knowledge_image_search") {
		t.Fatal("remote inquiry must retain read-only image knowledge search")
	}
	if isRemoteCodingInquiryTool("ssh_write_file") || isRemoteCodingInquiryTool("ssh_edit_file") || isRemoteCodingInquiryTool(codeSearchToolName) {
		t.Fatal("remote inquiry must not expose SSH write tools")
	}
}

// TestCodingInquiryFilterCompositionDropsRemoteToolsOnLocalHost pins the
// load-bearing composition order in codingSubAgentCallbacks.BuildTools: the
// local inquiry allow-list still carries historical ssh_* union entries, so
// the local-host compatibility filter that runs immediately after it is what
// keeps cross-mode names off a local inquiry surface. If the order flips or
// the host filter is dropped, this test fails instead of the isolation
// silently regressing (review P3-2).
func TestCodingInquiryFilterCompositionDropsRemoteToolsOnLocalHost(t *testing.T) {
	tools := testToolDefs("read_file", "bash", "ssh_read_file", "ssh_bash", "write_file")
	filtered := filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostLocal, filterCodingInquiryTools(tools))
	names := map[string]bool{}
	for _, def := range filtered {
		names[extractToolName(def)] = true
	}
	for _, want := range []string{"read_file", "bash"} {
		if !names[want] {
			t.Fatalf("local inquiry surface must keep %q, got %v", want, names)
		}
	}
	for _, ban := range []string{"ssh_read_file", "ssh_bash", "write_file"} {
		if names[ban] {
			t.Fatalf("local inquiry surface must drop %q, got %v", ban, names)
		}
	}
}

// TestCodingOperationalFilterIsSelfContained pins that the local operational
// allow-list carries no ssh_* union entries: unlike the inquiry list, its
// cross-mode isolation must not depend on the downstream host filter
// (review P3-2).
func TestCodingOperationalFilterIsSelfContained(t *testing.T) {
	tools := testToolDefs("bash", "read_file", "ssh_write_file", "ssh_bash")
	filtered := filterCodingOperationalTools(tools)
	for _, def := range filtered {
		if name := extractToolName(def); strings.HasPrefix(name, "ssh_") {
			t.Fatalf("local operational allow-list must not admit %q before the host filter", name)
		}
	}
}

func TestCodingOperationalToolFiltersAreNonMutating(t *testing.T) {
	for _, name := range []string{"bash", "read_file", "Glob", "ripgrep", "code_navigation", codeSearchToolName, "knowledge_image_search", "ocr_recognize"} {
		if !isCodingOperationalTool(name) {
			t.Fatalf("operational task should retain %q", name)
		}
	}
	for _, name := range []string{"write_file", "edit_file", "edit_lines", "todo_write", codingSubAgentSpawnToolName, "manage_skill"} {
		if isCodingOperationalTool(name) {
			t.Fatalf("operational task must not expose implementation/planning tool %q", name)
		}
	}
	if rejectCodingOperationalShellCommand("go test ./...") != "" {
		t.Fatal("normal verification command should remain available to an operational task")
	}
	if rejectCodingOperationalShellCommand("go generate ./...") == "" {
		t.Fatal("source generation must not be treated as an operational command")
	}
}

func TestReadOnlyCodingSurfacesHideOCROutputPath(t *testing.T) {
	source := buildCodingToolDefinitionsFallback()
	filters := map[string]func([]map[string]interface{}) []map[string]interface{}{
		"goal plan":   filterGoalPlanPhaseTools,
		"inquiry":     filterCodingInquiryTools,
		"operational": filterCodingOperationalTools,
		"uncorrelated": func(tools []map[string]interface{}) []map[string]interface{} {
			return filterUncorrelatedCodingStaticCompatibilityEffects(codingStaticCompatibilityHostLocal, tools)
		},
		"explorer": func(tools []map[string]interface{}) []map[string]interface{} {
			return filterCodingToolsForRole(tools, &CodingSubAgent{role: codingRoleExplorer, nestDepth: 1})
		},
		"reviewer": func(tools []map[string]interface{}) []map[string]interface{} {
			return filterCodingToolsForRole(tools, &CodingSubAgent{role: codingRoleReviewer, nestDepth: 1})
		},
	}
	for surface, filter := range filters {
		filtered := filter(source)
		ocr := codingToolDefinitionForTest(t, filtered, "ocr_recognize")
		params, _ := ocr["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		if _, ok := props["output_path"]; ok {
			t.Fatalf("%s OCR surface still offers output_path: %#v", surface, props)
		}
		description, _ := ocr["description"].(string)
		if !strings.Contains(description, "output_path is unavailable") || !strings.Contains(description, "writable coding turn") {
			t.Fatalf("%s OCR surface does not explain the read-only output boundary: %q", surface, description)
		}
	}

	original := codingToolDefinitionForTest(t, source, "ocr_recognize")
	params, _ := original["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	if _, ok := props["output_path"]; !ok {
		t.Fatal("read-only schema narrowing mutated the shared writable OCR definition")
	}
	worker := filterCodingToolsForRole(source, &CodingSubAgent{role: codingRoleWorker})
	workerOCR := codingToolDefinitionForTest(t, worker, "ocr_recognize")
	params, _ = workerOCR["parameters"].(map[string]interface{})
	props, _ = params["properties"].(map[string]interface{})
	if _, ok := props["output_path"]; !ok {
		t.Fatal("worker OCR surface must keep output_path for writable PDF transcripts")
	}
}

func TestCodingInquiryShellCommandsRejectWritesAndAllowInspection(t *testing.T) {
	for _, command := range []string{
		"git status --short && git diff --stat",
		"rg -n 'authentication' . | sort",
		"rg --pretty TODO .",
		"rg --pre-glob '*.md' TODO .",
		"find . -maxdepth 2 -type f",
		"sort -r list.txt",
		"sort /R list.txt",
		"sort /opt/list.txt",
		"sort --check list.txt",
		"sort -Property Name",
		"sort -r --output-delimiter=, list.txt",
		"ack --nopager TODO",
		"ack --passthru TODO",
		"git --no-pager log -1",
		"time git status",
		"timeout 5 git status",
		"git.exe status --short",
		"tree -L 2",
		"tree /F",
		"tree D:\\repo",
		"hostname",
		"hostname --fqdn",
		"hostname -d",
		"hostname -s",
		"hostname --short",
		"hostname -i",
		"hostname -I",
		"hostname --ip-address",
		"codegraph explore authentication",
		"codegraph.cmd node AuthenticationService",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("read-only inquiry command should pass: %q: %s", command, msg)
		}
	}
	for _, command := range []string{
		"go test ./...",
		"npm run build",
		"git branch -D stale",
		"git config user.name test",
		"sed 'w generated.txt' README.md",
		"find . -exec touch changed \\;",
		"find . -delete",
		"find . -fprint0 files.list",
		"find . -fprint listing.txt",
		"find . -fls listing.txt",
		"find . -fprintf listing.txt %f",
		"sort -o out.txt list.txt",
		"sort -ro out.txt list.txt",
		"sort -ofile list.txt",
		"sort --output=out.txt list.txt",
		"sort --output out.txt list.txt",
		"sort --compress-program=touch list.txt",
		"sort --compress-program touch list.txt",
		"sort --compress=touch list.txt",
		"sort /O out.txt list.txt",
		"sort /OUTPUT out.txt list.txt",
		"sort /Oout.txt list.txt",
		"sort.exe /o out.txt list.txt",
		"rg --pre cat TODO .",
		"rg --pre=cat TODO .",
		"ack --pager=less TODO",
		"ack --pag=less TODO",
		"ag --pager less TODO",
		"ag --pag less TODO",
		"GIT_PAGER=touch git status",
		"GIT_EXTERNAL_DIFF=touch git diff",
		"PATH=/tmp git status",
		"env GIT_PAGER=touch git log",
		"/usr/bin/env git status",
		"cross-env CI=1 git status",
		"time GIT_EXTERNAL_DIFF=id git diff",
		"timeout 5 GIT_PAGER=id git --paginate log",
		"LC_ALL=C git status",
		"/tmp/git status",
		"./git status",
		".\\git.exe status",
		"C:\\temp\\git.exe status",
		"/tmp/time git status",
		"time /tmp/git status",
		"/tmp/timeout 5 git status",
		"timeout 5 /tmp/git status",
		"../sort list.txt",
		"tree -o out.txt",
		"tree -oout.txt",
		"tree --output=out.txt",
		"hostname pwned",
		"hostname -F /etc/hostname",
		"hostname --file /etc/hostname",
		"hostname -b",
		"hostname --boot",
		"hostname -f",
		"ls $(touch changed)",
		"cat <(touch changed)",
		"rg todo > findings.txt",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("read-only inquiry command should be rejected: %q", command)
		}
	}
}

func TestCodingInquiryShellAllowsWindowsPowerShellInspection(t *testing.T) {
	// The bash tool on Windows is powershell.exe. These are the read-only
	// commands an inquiry actually emits; the Unix allow-list used to reject
	// them before the process started.
	for _, command := range []string{
		`git -C E:\workprj\mousika\ocr\QmUniOCRLite status --short --branch | Select-Object -First 20`,
		`Get-Command rg, codegraph, git, cmake, cl -ErrorAction SilentlyContinue | Format-Table Name, Version, Source -AutoSize`,
		`Get-ChildItem -Name`,
		`Get-ChildItem -Force | Select-Object Mode, Length, Name`,
		`Get-Content README.md | Select-Object -First 40`,
		`Select-String -Path README.md -Pattern authentication`,
		`Select-String -Path README.md -Pattern '{'`,
		`Select-String -Path README.md -Pattern '$_'`,
		`Get-ChildItem -Filter '*.{cs,go}' -Name`,
		`findstr /s /n authentication *.md`,
		`Where-Object Name -eq README.md`,
		`? Name -eq README.md`,
		`git -C repo status --short`,
		`git -C "E:\Program Files\repo" status --short`,
		`git -C repo diff -C --stat`,
		`git -Crepo log -1 --oneline`,
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("windows read-only inquiry command should pass: %q: %s", command, msg)
		}
	}
	for _, command := range []string{
		`Remove-Item src\a.go`,
		`Get-ChildItem | Remove-Item`,
		`Get-ChildItem | ForEach-Object { Remove-Item $_ }`,
		`Where-Object { $_.Name -eq 'secret' }`,
		`Where-Object { Remove-Item x }`,
		`? { Remove-Item x }`,
		`Select-Object @{Name='n';Expression={$_.Length}}`,
		`sort { Remove-Item x }`,
		`ls | sort { Remove-Item $_ }`,
		`Get-ChildItem | Sort-Object { $_.Name }`,
		`Select-String -Pattern "$_" README.md`,
		`Set-Content out.txt data`,
		`New-Item out.txt`,
		`Invoke-Expression whoami`,
		`Get-ChildItem > listing.txt`,
		`git -C repo -c core.pager=whoami status`,
		`git -c core.pager=whoami -C repo status`,
		`git -C repo branch -D stale`,
		`git -C=repo status`,
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("windows inquiry command should stay rejected: %q", command)
		}
	}
}

func TestCodingInquiryShellTreatsNewlineAsStatementSeparator(t *testing.T) {
	for _, command := range []string{
		"git status --short\ngit diff --stat",
		"Get-ChildItem -Name\nGet-Content README.md -TotalCount 5",
		"Get-ChildItem -Name\r\nSelect-Object -First 5",
		"Get-ChildItem C:\\repo\\\nGet-Location",
		"Get-ChildItem -Name\n# note\nGet-Location",
		"Select-String -Pattern \"line1\nline2\" README.md",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("read-only multiline inquiry command should pass: %q: %s", command, msg)
		}
	}
	for _, command := range []string{
		"Get-ChildItem -Name\nRemove-Item secret.txt",
		"ls\nrm -rf /",
		"git status\ngit reset --hard",
		"Get-ChildItem -Name\r\nSet-Content out.txt data",
		"Get-ChildItem C:\\repo\\\nRemove-Item x",
		"git status\n# keep\nRemove-Item x",
		"Select-String -Pattern \"$( \" README.md",
		"ls $(touch changed)",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("newline-separated mutation should be rejected: %q", command)
		}
	}
	for _, command := range []string{
		"Select-String -Pattern '$(' README.md",
		"Get-ChildItem -Filter '$(literal)'",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("single-quoted expansion text should stay literal: %q: %s", command, msg)
		}
	}
}

func TestCodingInquiryShellAllowsHostStatusCommands(t *testing.T) {
	// These are the commands a server-status inquiry actually runs. df was
	// rejected beside du, so the agent could read /proc/diskstats and still
	// not report capacity.
	for _, command := range []string{
		"df -h",
		"df -h / /home",
		"df --si",
		"df --no-sync",
		"free -h",
		"free --si",
		"free -s 1 -c 2",
		"free --seconds=1 --count=2",
		"free --sec 1 --cou 2",
		"free -c 2",
		"uptime",
		"vmstat",
		"vmstat -s",
		"vmstat 1 3",
		"vmstat -p sda",
		"vmstat --unit m",
		"vmstat --un m",
		"vmstat --pa sda 1 3",
		"ps aux",
		"ps aux --sort=-%mem",
		"pstree -p",
		"pgrep -a sshd",
		"iostat -x",
		"iostat -x sda",
		"iostat sda 2 6",
		"iostat 0",
		"iostat -x 0",
		"iostat sda 0",
		"mpstat",
		"mpstat 0",
		"mpstat -P 1",
		"mpstat -P ALL 2 5",
		"ss -tulpn",
		"ss -s",
		"ss --extended",
		"ss --dccp",
		"netstat -tulpn",
		"lsblk -f",
		"lscpu",
		"findmnt",
		"findmnt -t ext4",
		"findmnt --pairs",
		"top -bn1",
		"top -bn=1",
		"top -b -n 1",
		"top -b -n=1",
		"top -p 1 -bn1",
		"top --batch-mode --iterations=1",
		"top --batch -n 1",
		"top -b --iter 1",
		"top -b -n 1 --delay 2",
		"top --pid 1 -bn1",
		"top -bn1 --threads",
		"top -bn1 | head",
		"uptime && free -h && df -h",
		"df -h | head",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("read-only host status command should pass: %q: %s", command, msg)
		}
	}
	for _, command := range []string{
		"ss -K",
		"ss --kill",
		"ss --k",
		"ss --ki",
		"ss -tulpnK",
		"ss -E",
		"ss --events",
		"ss --ev",
		"ss -e",
		"ss -D /tmp/ss.diag",
		"ss --diag /tmp/ss.diag",
		"ss --di=/tmp/ss.diag",
		"ss -d",
		"kill 1",
		"pkill sshd",
		"killall sshd",
		"top",
		"top -b",
		"top -n 1",
		"top -bn4",
		"top -bdn1",
		"top -b -d 5",
		"top --batch-mode",
		"top -b --delay 5",
		"top -b --iter 4",
		"top -b -n 1 --s 1",
		"free -s 1",
		"free -s 1.5",
		"free --sec 1",
		"free -c 40",
		"vmstat 1",
		"vmstat 0",
		"vmstat 1 500",
		"vmstat --unit m 1",
		"vmstat --un m 1",
		"vmstat --p 1 2",
		"iostat 1",
		"iostat -x 1",
		"iostat sda 1",
		"mpstat 2",
		"mpstat -P 1 2",
		"mpstat -N 0 2",
		"netstat -c",
		"netstat --continuous",
		"netstat --cont",
		"netstat -tulnc",
		"findmnt --poll",
		"findmnt --po",
		"findmnt --pol",
		"findmnt -p",
		"dmesg -c",
		"pidstat -e rm -rf /",
		"mount /dev/vdb /data",
		"df --sync",
		"df --s",
		"df --sy",
		"df -h --sync",
		"df -h > /tmp/usage.txt",
		"df -h 2>/dev/null",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("mutating or non-inspection command should stay rejected: %q", command)
		}
	}
}

func TestGuardedOperationalCommandAsksTheUserInsteadOfDeadEnding(t *testing.T) {
	// A run/build guardrail decides what runs without asking, so a command it
	// turns down has to reach the user. Dead-ending here is what made an agent
	// invent a network fault to explain a refusal it could not act on.
	const command = "git ls-remote --upload-pack=whoami origin"
	rejection := rejectCodingOperationalShellCommand(command)
	if rejection == "" {
		t.Fatal("the guardrail should have turned this command down")
	}

	var asked ScopeApprovalRequest
	callbacks := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		scopeApproval: newScopeApprovalState(func(req ScopeApprovalRequest) ScopeApprovalDecision {
			asked = req
			return ScopeApprovalAllowOnce
		}, false),
	}}
	if msg := callbacks.approveGuardedShellCommand(command, `D:\repo`, rejection); msg != "" {
		t.Fatalf("an approved command should run, got %q", msg)
	}
	if asked.ToolName != "bash" || asked.Kind != localHighRiskApprovalKind || asked.Path != command {
		t.Fatalf("approval request = %#v", asked)
	}
	if asked.Message != rejection {
		t.Fatalf("the user must see why it was guarded: %q", asked.Message)
	}

	denying := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		scopeApproval: newScopeApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
			return ScopeApprovalDeny
		}, false),
	}}
	if msg := denying.approveGuardedShellCommand(command, `D:\repo`, rejection); msg != rejection {
		t.Fatalf("a denied command must stay rejected, got %q", msg)
	}
	// Without an approval channel the guardrail is the whole answer.
	bare := &codingSubAgentCallbacks{subagent: &CodingSubAgent{}}
	if msg := bare.approveGuardedShellCommand(command, `D:\repo`, rejection); msg != rejection {
		t.Fatalf("a missing approval channel must keep the guardrail, got %q", msg)
	}
}

func TestGuardCodingShellCommandOrdersHardBlocksBeforeApproval(t *testing.T) {
	prompts := 0
	newGuard := func(kind codingRequestKind, decide ScopeApprovalDecision) *codingSubAgentCallbacks {
		prompts = 0
		return &codingSubAgentCallbacks{
			task: &TaskItem{RequestKind: kind},
			subagent: &CodingSubAgent{scopeApproval: newScopeApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
				prompts++
				return decide
			}, false)},
		}
	}

	// A repository inquiry never reaches the user: its report claims the turn
	// modified nothing, so there is nothing to approve away.
	guard := newGuard(codingRequestInquiry, ScopeApprovalAllowOnce)
	if msg := guard.guardCodingShellCommand("npm install left-pad", `D:\repo`); msg == "" {
		t.Fatal("an inquiry must not run a dependency install")
	}
	if prompts != 0 {
		t.Fatalf("an inquiry must not offer approval, prompts = %d", prompts)
	}
	if msg := guard.guardCodingShellCommand("git status --short", `D:\repo`); msg != "" {
		t.Fatalf("a read-only inspection should pass an inquiry: %s", msg)
	}

	// A run/build guardrail asks, and the user's answer decides.
	guard = newGuard(codingRequestOperational, ScopeApprovalAllowOnce)
	if msg := guard.guardCodingShellCommand("git fetch origin", `D:\repo`); msg != "" {
		t.Fatalf("an approved command should run: %s", msg)
	}
	if prompts != 1 {
		t.Fatalf("prompts = %d, want one approval", prompts)
	}
	guard = newGuard(codingRequestOperational, ScopeApprovalDeny)
	if msg := guard.guardCodingShellCommand("git fetch origin", `D:\repo`); msg == "" {
		t.Fatal("a denied command must not run")
	}

	// One command, one prompt: approving the mode guardrail must not queue up a
	// second prompt from the high-risk guardrail the same command also trips.
	guard = newGuard(codingRequestOperational, ScopeApprovalAllowOnce)
	if msg := guard.guardCodingShellCommand("git reset --hard HEAD", `D:\repo`); msg != "" {
		t.Fatalf("an approved command should run: %s", msg)
	}
	if prompts != 1 {
		t.Fatalf("prompts = %d, want exactly one for a single command", prompts)
	}

	// Outside a guarded mode the same command still reaches the high-risk gate.
	guard = newGuard(codingRequestImplementation, ScopeApprovalDeny)
	if msg := guard.guardCodingShellCommand("git reset --hard HEAD", `D:\repo`); msg == "" {
		t.Fatal("a denied high-risk command must not run")
	}
	if prompts != 1 {
		t.Fatalf("prompts = %d, want one high-risk approval", prompts)
	}

	// A silenced git self-check is a hard block: no prompt, and no answer opens
	// it, including one already given for the run/build guardrail it trips too.
	guard = newGuard(codingRequestImplementation, ScopeApprovalAllowOnce)
	if msg := guard.guardCodingShellCommand("git status 2>/dev/null", `D:\repo`); msg == "" {
		t.Fatal("a silenced git self-check must stay blocked")
	}
	if prompts != 0 {
		t.Fatalf("a hard block must not offer approval, prompts = %d", prompts)
	}
	guard = newGuard(codingRequestOperational, ScopeApprovalAllowOnce)
	if msg := guard.guardCodingShellCommand("git status 2>/dev/null", `D:\repo`); msg == "" {
		t.Fatal("approval must not unlock a hard block")
	}
}

func TestCodingCmdPercentExpansion(t *testing.T) {
	hits := []string{
		`%EVIL%`,
		`%CD%`,
		`%H%n%s`,
		`"%EVIL%"`,
		`%ProgramFiles(x86)%`,
		`%VAR:~1,2%`,
		`%CMDCMDLINE:*&=echo PWNED%`,
		`%%CD%%`,
		`%EVIL:~0, 80%`,
		"%EVIL:~0,\t80%",
		`%CD:~0, 1%`,
		`"%EVIL:~0, 80%"`,
	}
	for _, command := range hits {
		if !codingCmdPercentExpansion(command) {
			t.Fatalf("expected a cmd percent expansion in %q", command)
		}
	}
	misses := []string{
		``,
		`%`,
		`%%`,
		`%H`,
		`"%H %s"`,
		`FORMAT_%H_END`,
		`SPACE_%H %s_END`,
		`--sort=-%mem`,
		`100%`,
		`%CD :~0,1%`,
		`%CD:~0,1`,
		`DELAY_!EVIL!_END`,
	}
	for _, command := range misses {
		if codingCmdPercentExpansion(command) {
			t.Fatalf("expected no cmd percent expansion in %q", command)
		}
	}
}

func TestCodingCmdHostExposesSingleQuotedCommands(t *testing.T) {
	prompts := 0
	newGuard := func(kind codingRequestKind, decide ScopeApprovalDecision) *codingSubAgentCallbacks {
		prompts = 0
		return &codingSubAgentCallbacks{
			task: &TaskItem{RequestKind: kind},
			subagent: &CodingSubAgent{scopeApproval: newScopeApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
				prompts++
				return decide
			}, false)},
		}
	}

	// cmd.exe runs unquoted || and any line that mentions vcvars. Single
	// quotes do not hide & or | from that parser. PowerShell lines, double
	// quotes, and the unix-inspect rewrite stay available.
	inquiry := newGuard(codingRequestInquiry, ScopeApprovalAllowOnce)
	rejected := []string{
		`git rev-parse --verify missing || git status 'x & Remove-Item y'`,
		`findstr a nul || findstr b 'x | Remove-Item y'`,
		`git grep 'x & Remove-Item y' vcvars64.bat`,
		`findstr a nul || findstr %EVIL% nul`,
		`findstr a nul || findstr "%EVIL%" nul`,
		`findstr a nul || findstr '%EVIL%' nul`,
		`git rev-parse --verify no || git log --format=%H%n%s`,
		`git grep vcvars64.bat %CD%`,
		`findstr a nul || findstr %EVIL:~0, 80% nul`,
	}
	for _, command := range rejected {
		prompts = 0
		if msg := inquiry.guardCodingShellCommand(command, `D:\repo`); msg == "" {
			t.Fatalf("inquiry must reject %q", command)
		}
		if prompts != 0 {
			t.Fatalf("inquiry must not offer approval for %q, prompts = %d", command, prompts)
		}
	}
	allowed := []string{
		`git status --short || git diff --stat`,
		`git status --short || git grep "foo & bar"`,
		`git status --short || git diff "it's & fine"`,
		`git diff 'std::vector'`,
		`dir || dir 'x & name'`,
		`git grep vcvars64.bat`,
		`git log --format=%H%n%s`,
		`git log --format=%H || git status --short`,
		`git log --pretty=format:"%H %s" || git status --short`,
		`ps aux --sort=-%mem`,
	}
	for _, command := range allowed {
		if msg := inquiry.guardCodingShellCommand(command, `D:\repo`); msg != "" {
			t.Fatalf("inquiry must allow %q: %s", command, msg)
		}
	}

	operational := newGuard(codingRequestOperational, ScopeApprovalDeny)
	if msg := operational.guardCodingShellCommand(`git status --short || git diff 'x & del y'`, `D:\repo`); msg == "" {
		t.Fatal("operational mode must see del hidden in a cmd.exe single-quoted &")
	}
	if prompts != 1 {
		t.Fatalf("operational prompts = %d, want one approval", prompts)
	}

	implementation := newGuard(codingRequestImplementation, ScopeApprovalDeny)
	if msg := implementation.guardCodingShellCommand(`git status --short || echo x 'y & del /s z'`, `D:\repo`); msg == "" {
		t.Fatal("a recursive delete hidden from PowerShell quotes must stay high-risk")
	}
	if prompts != 1 {
		t.Fatalf("implementation prompts = %d, want one high-risk approval", prompts)
	}

	operationalAllow := newGuard(codingRequestOperational, ScopeApprovalDeny)
	if msg := operationalAllow.guardCodingShellCommand(`git status --short || git diff %CD%`, `D:\repo`); msg != "" {
		t.Fatalf("operational mode keeps cmd percent variables: %s", msg)
	}
	if prompts != 0 {
		t.Fatalf("operational percent prompts = %d, want none", prompts)
	}

	for _, command := range []string{
		`git status --short || git diff --stat`,
		`dir || dir 'x & name'`,
		`git status --short`,
		`findstr a nul || findstr b x`,
		`git grep vcvars64.bat`,
	} {
		prog, _ := windowsCodingBashInvocation(command)
		_, usesCmd := windowsCodingCmdLine(command)
		gotCmd := strings.EqualFold(filepath.Base(prog), "cmd.exe")
		if usesCmd != gotCmd {
			t.Fatalf("cmd decision drifted for %q: line=%v invocation=%v (%s)", command, usesCmd, gotCmd, prog)
		}
	}
}

func TestGuardRemoteShellCommandMirrorsTheLocalGuardOrdering(t *testing.T) {
	prompts := 0
	newGuard := func(inquiry, operational bool, decide ScopeApprovalDecision) *remoteCodingCallbacks {
		prompts = 0
		return &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
			readOnlyInquiry:    inquiry,
			operationalRequest: operational,
			highRiskApproval: newRemoteHighRiskApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
				prompts++
				return decide
			}, false),
		}}
	}

	guard := newGuard(true, false, ScopeApprovalAllowOnce)
	msg, record := guard.guardRemoteShellCommand("npm install left-pad", "/srv/repo")
	if msg == "" {
		t.Fatal("an inquiry must not run a dependency install")
	}
	if !record {
		t.Fatal("a mode-guardrail rejection belongs in the run evidence")
	}
	if prompts != 0 {
		t.Fatalf("an inquiry must not offer approval, prompts = %d", prompts)
	}
	if msg, _ = guard.guardRemoteShellCommand("git status --short", "/srv/repo"); msg != "" {
		t.Fatalf("a read-only inspection should pass an inquiry: %s", msg)
	}
	// Remote bash honors single quotes. The same text is a second command
	// only when the local Windows host runs it with cmd.exe.
	if msg, _ = guard.guardRemoteShellCommand(`git status --short || git grep 'foo & bar'`, "/srv/repo"); msg != "" {
		t.Fatalf("remote bash should keep a single-quoted &: %s", msg)
	}
	if msg, _ = guard.guardRemoteShellCommand(`git log --format=%H%n%s || git status --short`, "/srv/repo"); msg != "" {
		t.Fatalf("remote bash should keep a percent format: %s", msg)
	}

	guard = newGuard(false, true, ScopeApprovalAllowOnce)
	if msg, _ = guard.guardRemoteShellCommand("git fetch origin", "/srv/repo"); msg != "" {
		t.Fatalf("an approved command should run: %s", msg)
	}
	if prompts != 1 {
		t.Fatalf("prompts = %d, want one approval", prompts)
	}
	guard = newGuard(false, true, ScopeApprovalDeny)
	if msg, _ = guard.guardRemoteShellCommand("git fetch origin", "/srv/repo"); msg == "" {
		t.Fatal("a denied command must not run")
	}

	// One command, one prompt.
	guard = newGuard(false, true, ScopeApprovalAllowOnce)
	if msg, _ = guard.guardRemoteShellCommand("git reset --hard HEAD", "/srv/repo"); msg != "" {
		t.Fatalf("an approved command should run: %s", msg)
	}
	if prompts != 1 {
		t.Fatalf("prompts = %d, want exactly one for a single command", prompts)
	}

	// A silenced git self-check stays blocked, with or without an approval.
	guard = newGuard(false, false, ScopeApprovalAllowOnce)
	if msg, _ = guard.guardRemoteShellCommand("git status 2>/dev/null", "/srv/repo"); msg == "" {
		t.Fatal("a silenced git self-check must stay blocked")
	}
	if prompts != 0 {
		t.Fatalf("a hard block must not offer approval, prompts = %d", prompts)
	}
	guard = newGuard(false, true, ScopeApprovalAllowOnce)
	if msg, _ = guard.guardRemoteShellCommand("git status 2>/dev/null", "/srv/repo"); msg == "" {
		t.Fatal("approval must not unlock a hard block")
	}
}

func TestRemoteTaskModeGuardHonorsFullControl(t *testing.T) {
	prompts := 0
	state := newRemoteHighRiskApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
		prompts++
		return ScopeApprovalDeny
	}, true)

	if msg := state.checkTaskModeGuard("git push origin main", "/srv/repo", "guarded"); msg != "" {
		t.Fatalf("full control must auto-allow a task-mode command, got %q", msg)
	}
	if prompts != 0 {
		t.Fatalf("prompts = %d, full control must not ask", prompts)
	}
}

func TestRemoteTaskModeGuardAlwaysAllowSkipsLaterPrompts(t *testing.T) {
	prompts := 0
	state := newRemoteHighRiskApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
		prompts++
		return ScopeApprovalFullAccess
	}, false)

	if msg := state.checkTaskModeGuard("git push origin main", "/srv/repo", "guarded"); msg != "" {
		t.Fatalf("an allowed command should run, got %q", msg)
	}
	if msg := state.checkTaskModeGuard("npm install left-pad", "/srv/repo", "guarded"); msg != "" || prompts != 1 {
		t.Fatalf("总是放行 must cover the next command, msg=%q prompts=%d", msg, prompts)
	}

	oncePrompts := 0
	once := newRemoteHighRiskApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
		oncePrompts++
		return ScopeApprovalAllowOnce
	}, false)
	if msg := once.checkTaskModeGuard("git push origin main", "/srv/repo", "guarded"); msg != "" {
		t.Fatalf("allow once should run this command, got %q", msg)
	}
	if msg := once.checkTaskModeGuard("npm install left-pad", "/srv/repo", "guarded"); msg != "" || oncePrompts != 2 {
		t.Fatalf("allow once must ask again, msg=%q prompts=%d", msg, oncePrompts)
	}
}

func TestRecursiveDeleteStillRequiresHighRiskApproval(t *testing.T) {
	if msg := rejectDisallowedCodingBashCommand(`Remove-Item -Recurse -Force *`); msg == "" {
		t.Fatal("recursive delete must still be classified as high-risk")
	}
	blocked := newScopeApprovalState(nil, false)
	if msg := blocked.checkHighRisk("bash", `Remove-Item -Recurse -Force *`, `D:\repo`, `D:\repo`, "high risk"); msg == "" {
		t.Fatal("without approval, recursive delete must stay blocked")
	}
	full := newScopeApprovalState(nil, true)
	if msg := full.checkHighRisk("bash", `Remove-Item -Recurse -Force *`, `D:\repo`, `D:\repo`, "high risk"); msg != "" {
		t.Fatalf("Full Control must auto-allow project-scoped high-risk delete, got %q", msg)
	}
}

func TestTaskModeGuardHonorsStickyHighRiskGrant(t *testing.T) {
	prompts := 0
	state := newScopeApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
		prompts++
		return ScopeApprovalFullAccess
	}, false)

	if msg := state.checkHighRisk("bash", "git reset --hard HEAD", `D:\repo`, `D:\repo`, "high risk"); msg != "" {
		t.Fatalf("full access should allow the high-risk command, got %q", msg)
	}
	// checkHighRisk has now stored the sticky grant and stops prompting.
	if msg := state.checkHighRisk("bash", "git clean -fd", `D:\repo`, `D:\repo`, "high risk"); msg != "" || prompts != 1 {
		t.Fatalf("sticky high-risk grant = %q after %d prompts", msg, prompts)
	}
	if msg := state.checkTaskModeGuard("bash", "npm install left-pad", `D:\repo`, `D:\repo`, "guarded"); msg != "" || prompts != 1 {
		t.Fatalf("a high-risk 总是放行 must also skip the task-mode prompt, msg=%q prompts=%d", msg, prompts)
	}

	// 总是放行 on the task-mode prompt itself covers the next command.
	guardPrompts := 0
	guard := newScopeApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
		guardPrompts++
		return ScopeApprovalFullAccess
	}, false)
	if msg := guard.checkTaskModeGuard("bash", "npm install left-pad", `D:\repo`, `D:\repo`, "guarded"); msg != "" || guardPrompts != 1 {
		t.Fatalf("first task-mode allow = %q after %d prompts", msg, guardPrompts)
	}
	if msg := guard.checkTaskModeGuard("bash", "npm test", `D:\repo`, `D:\repo`, "guarded"); msg != "" || guardPrompts != 1 {
		t.Fatalf("总是放行 must cover the next task-mode command, msg=%q prompts=%d", msg, guardPrompts)
	}

	full := newScopeApprovalState(func(ScopeApprovalRequest) ScopeApprovalDecision {
		t.Fatal("full control must not open a task-mode prompt")
		return ScopeApprovalDeny
	}, true)
	if msg := full.checkTaskModeGuard("bash", "npm install left-pad", `D:\repo`, `D:\repo`, "guarded"); msg != "" {
		t.Fatalf("full control must auto-allow a task-mode command, got %q", msg)
	}

	silent := newScopeApprovalState(nil, false)
	if msg := silent.checkTaskModeGuard("bash", "npm install left-pad", `D:\repo`, `D:\repo`, "guarded"); msg != "guarded" {
		t.Fatalf("no approval channel must keep the guardrail, got %q", msg)
	}
}

func TestCodingGitInspectionSubcommandsStayAvailable(t *testing.T) {
	// Read-only git subcommands must survive both gates: an agent that only
	// wants to look at refs should never be told to ask for an implementation
	// change, and the rejection text must not call a read a mutation.
	for _, command := range []string{
		"git ls-remote --heads origin",
		"git ls-tree -r HEAD",
		"git rev-list --count HEAD",
		"git describe --tags",
		"git merge-base main HEAD",
		"git show-ref --tags",
		"git branch",
		"git branch -a -v",
		"git branch --list --sort=-committerdate",
		"git tag",
		"git tag -l v1.*",
		"git tag -n5",
		"git remote -v",
		"git remote show origin",
		"git remote get-url origin",
		"git remote get-url --push origin",
		"git branch --show-current",
		"git -C repo status --short",
		"git -C repo diff --stat",
		"git -Crepo log -1 --oneline",
		"git branch --merged main",
		"git branch --no-merged main",
		"git branch --contains HEAD",
		"git branch --list 'feature/*'",
		"git tag --contains HEAD",
		"git tag --no-merged main",
		"git tag --sort=-v:refname",
		// Clustered short flags are the usual spelling of `-a -v`.
		"git branch -av",
		"git branch -avv",
		"git tag -ln9",
		// Prefix matching of the unsafe long options must leave these reads.
		"git diff --exit-code",
		"git diff --unified=3",
		"git diff -U3",
		"git diff --textconv",
		"git log --oneline -5",
		"git log --encoding=UTF-8 -1",
		"git cat-file -p HEAD:README.md",
		"git cat-file --batch-check",
		"git cat-file --filter=blob:none HEAD",
		"git rev-list --filter=blob:none HEAD",
		// -o and -O fold together, so the read form is the long option.
		"git grep --only-matching pattern",
		"git grep --only pattern",
		"git grep --or pattern",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("read-only git command should pass an inquiry: %q: %s", command, msg)
		}
		if msg := rejectCodingOperationalShellCommand(command); msg != "" {
			t.Fatalf("read-only git command should pass a run/build request: %q: %s", command, msg)
		}
	}
	for _, command := range []string{
		"git branch -D stale",
		"git branch --delete stale",
		"git branch feature/new",
		"git branch -m old new",
		"git branch --set-upstream-to=origin/main",
		// Before git 2.19 `-l` meant --create-reflog, so it must not license a
		// branch name the way --list does.
		"git branch -l newbranch",
		// The operand of a value-taking flag is consumed, so a name after it is
		// still a creation.
		"git branch --sort=committerdate newbranch",
		"git branch --sort committerdate newbranch",
		// A cluster is only as safe as its least safe letter, and it never
		// enters list mode, so it cannot license a branch name either.
		"git branch -vd stale",
		"git branch -av newbranch",
		"git tag -ld v1.0.0",
		"git tag v1.0.0",
		"git tag -d v1.0.0",
		"git tag -a v1.0.0 -m release",
		"git remote add upstream https://example.invalid/x.git",
		"git remote set-url origin https://example.invalid/y.git",
		"git remote rename origin old",
		"git push origin main",
		"git config user.name test",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("ref-mutating git command should be rejected by an inquiry: %q", command)
		}
		if msg := rejectCodingOperationalShellCommand(command); msg == "" {
			t.Fatalf("ref-mutating git command should be rejected by a run/build request: %q", command)
		}
	}
	// `--output=<path>` makes an otherwise read-only git command write a file
	// without ever using a shell redirect, so the redirect guard cannot see it.
	for _, command := range []string{
		"git diff --output=leak.txt",
		"git diff --output leak.txt",
		"git log --output=leak.txt",
		"git show --output=leak.txt HEAD",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("git file-writing option should be rejected by an inquiry: %q", command)
		}
		if msg := rejectCodingOperationalShellCommand(command); msg == "" {
			t.Fatalf("git file-writing option should be rejected by a run/build request: %q", command)
		}
	}
	// ls-remote is the one allowed subcommand that takes a URL, and git's ext/fd
	// transport helpers execute their payload as a command line.
	for _, command := range []string{
		"git ls-remote ext::sh -c whoami",
		"git ls-remote 'ext::sh -c whoami'",
		"git ls-remote fd::7",
		"git ls-remote --upload-pack=whoami origin",
		"git ls-remote --exec=whoami origin",
		"git remote show ext::sh -c whoami",
		"git grep -Owhoami pattern",
		"git grep --open-files-in-pager=whoami pattern",
		// --exec-path relocates the directory git loads git-remote-* and other
		// helper programs from, and it must not be mistaken for --exec.
		"git --exec-path=/tmp/evil ls-remote origin",
		"git --exec-path=/tmp/evil status",
		"git diff --ext-diff",
		"git diff --ext-d",
		"git diff --ext",
		"git show --ext-diff HEAD",
		"git diff --out=leak.txt",
		"git show --out leak.txt HEAD",
		"git ls-remote --upload=whoami origin",
		"git cat-file --filters HEAD:README.md",
		"git cat-file --textconv HEAD:README.md",
		"git cat-file --text HEAD:README.md",
		"git grep --open=whoami pattern",
		"git grep --open whoami pattern",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("git transport execution vector should be rejected by an inquiry: %q", command)
		}
		if msg := rejectCodingOperationalShellCommand(command); msg == "" {
			t.Fatalf("git transport execution vector should be rejected by a run/build request: %q", command)
		}
	}
	// A search pattern has the same `a::b` shape as a transport URL and must not
	// be mistaken for one.
	if msg := rejectCodingInquiryShellCommand("git grep std::vector"); msg != "" {
		t.Fatalf("a pattern containing :: should still be searchable: %s", msg)
	}
	// Inline config before the subcommand can name a pager, an alias, or a
	// transport helper, so it must not ride along on a read-only subcommand.
	for _, command := range []string{
		"git -c core.pager=whoami log",
		"git -c protocol.ext.allow=always ls-remote origin",
		"git --config-env=core.pager=LEAK log",
		"git -C repo -c core.pager=whoami status",
		"git -c core.pager=whoami -C repo log",
		"git -C repo branch -D stale",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg == "" {
			t.Fatalf("git config injection should be rejected by an inquiry: %q", command)
		}
		if msg := rejectCodingOperationalShellCommand(command); msg == "" {
			t.Fatalf("git config injection should be rejected by a run/build request: %q", command)
		}
	}
	// `-c` after the subcommand is git's combined-diff flag, not config.
	if msg := rejectCodingInquiryShellCommand("git log -c --oneline"); msg != "" {
		t.Fatalf("combined-diff flag should stay available: %s", msg)
	}
	// --no-ext-diff turns the helper off. --no-pager is the read-only way to
	// skip a pager without assigning GIT_PAGER.
	for _, command := range []string{
		"git diff --no-ext-diff",
		"git --no-pager log -1",
	} {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			t.Fatalf("read-only git flag should stay available: %q: %s", command, msg)
		}
		if msg := rejectCodingOperationalShellCommand(command); msg != "" {
			t.Fatalf("read-only git flag should stay available for a run/build request: %q: %s", command, msg)
		}
	}
	// A run/build may still prefix ordinary environment variables. Inquiry
	// rejects that prefix because the same slot carries GIT_EXTERNAL_DIFF.
	if msg := rejectCodingOperationalShellCommand("LC_ALL=C git status"); msg != "" {
		t.Fatalf("a run/build request may set a locale: %s", msg)
	}
	// A run/build may name git by path. An inquiry may not: the same form
	// with a stand-in binary is how /tmp/git passes a basename check.
	if msg := rejectCodingOperationalShellCommand("/usr/bin/git status"); msg != "" {
		t.Fatalf("a run/build request may name git by path: %s", msg)
	}
	// An inline shell script must not become a way to run the git commands the
	// gate just rejected.
	for _, command := range []string{
		"bash -c 'git push origin main'",
		"sh -c 'git push origin main'",
		"zsh -c 'git commit -am wip'",
	} {
		if msg := rejectCodingOperationalShellCommand(command); msg == "" {
			t.Fatalf("wrapped git mutation should be rejected by a run/build request: %q", command)
		}
	}
	// The old wording accused read-only commands of being mutations, which sent
	// agents chasing imaginary network faults instead of surfacing the real
	// allow-list miss.
	msg := rejectCodingOperationalShellCommand("git fetch origin")
	if msg == "" {
		t.Fatal("git fetch should stay unavailable for a run/build request")
	}
	if strings.Contains(strings.ToLower(msg), "mutating") {
		t.Fatalf("rejection must name the allow-list miss rather than claim a mutation: %s", msg)
	}
	if !strings.Contains(msg, "git fetch") {
		t.Fatalf("rejection should name the offending subcommand: %s", msg)
	}
}

func TestResolveCodingWorkbenchTasksAutoPersistsComplexPlanForConfirmation(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	text := "Please do:\n1. inspect the auth module\n2. implement JWT login\n3. add unit tests"
	tasks, _, planned := h.resolveCodingWorkbenchTasks(userID, text, "D:/repo", stickyCodingWorkbenchMemory{PlanMode: codingPlanModeAuto}, nil, nil)
	if !planned || len(tasks) != 3 {
		t.Fatalf("complex auto request should plan: planned=%v steps=%d", planned, len(tasks))
	}
	if pending, ok := h.loadStickyPendingCodingPlan(userID); !ok || len(pending.Tasks) != 3 {
		t.Fatalf("complex auto request should await confirmation, pending=%+v ok=%v", pending, ok)
	}
}

func TestResolveCodingWorkbenchTasksNewDirectTaskClearsStalePendingPlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.storeStickyPendingCodingPlan(userID, "old multi-step request", "### T1: old\n### T2: stale", []*v2.TaskItem{
		{Index: 1, Title: "old", Description: "old"},
		{Index: 2, Title: "stale", Description: "stale"},
	})
	tasks, plan, planned := h.resolveCodingWorkbenchTasks(userID, "fix a typo", "D:/repo", stickyCodingWorkbenchMemory{}, nil, nil)
	if planned || plan != "" || len(tasks) != 1 {
		t.Fatalf("new direct task should stay single: planned=%v plan=%q tasks=%d", planned, plan, len(tasks))
	}
	if _, ok := h.loadStickyPendingCodingPlan(userID); ok {
		t.Fatal("new direct task must clear the stale pending plan")
	}
}

func TestCodingPlanApprovalActionsMatchConfirmationChoices(t *testing.T) {
	actions := codingPlanApproveActions()
	if len(actions) != 3 {
		t.Fatalf("confirmation should expose exactly start, direct execute, and reject; got %#v", actions)
	}
	for _, action := range actions {
		if action.Command == "/plan mode auto" {
			t.Fatal("confirmation must not offer a mode switch that leaves the current plan pending")
		}
	}
}

func TestFinalizeCodingWorkbenchTasksChainsDeps(t *testing.T) {
	tasks := finalizeCodingWorkbenchTasks([]*v2.TaskItem{
		{Title: "explore", Description: "map"},
		{Title: "implement", Description: "code"},
		{Title: "verify", Description: "test"},
	}, "build auth end to end")
	if len(tasks) != 3 {
		t.Fatalf("len=%d", len(tasks))
	}
	if tasks[0].Index != 1 || tasks[1].Index != 2 || tasks[2].Index != 3 {
		t.Fatalf("indices=%d %d %d", tasks[0].Index, tasks[1].Index, tasks[2].Index)
	}
	if len(tasks[1].DependsOn) != 1 || tasks[1].DependsOn[0] != 1 {
		t.Fatalf("T2 deps=%v", tasks[1].DependsOn)
	}
	if len(tasks[2].DependsOn) != 1 || tasks[2].DependsOn[0] != 2 {
		t.Fatalf("T3 deps=%v", tasks[2].DependsOn)
	}
	if !strings.Contains(tasks[0].Description, "Overall request") {
		t.Fatalf("missing overall request footer: %q", tasks[0].Description)
	}
}

func TestStepsJSONToTasksSkipsEmptyWithoutIndexHoles(t *testing.T) {
	tasks := stepsJSONToTasks([]codingWorkbenchPlanStepJSON{
		{Title: "", Description: ""},
		{Title: "real", Description: "do it", DependsOn: []int{1}},
	})
	if len(tasks) != 1 || tasks[0].Index != 1 {
		t.Fatalf("tasks=%+v", tasks)
	}
}

func TestParseCodingWorkbenchPlanJSON(t *testing.T) {
	raw := `{"steps":[
		{"title":"探查代码结构","description":"定位登录相关入口"},
		{"title":"实现 JWT","description":"增加签发与校验","depends_on":[1]},
		{"title":"补测试","description":"覆盖登录成功/失败","depends_on":[2]}
	]}`
	tasks := parseCodingWorkbenchPlan(raw)
	if len(tasks) != 3 {
		t.Fatalf("tasks=%d", len(tasks))
	}
	if tasks[0].Title != "探查代码结构" {
		t.Fatalf("t0 title=%q", tasks[0].Title)
	}
	if len(tasks[1].DependsOn) != 1 || tasks[1].DependsOn[0] != 1 {
		t.Fatalf("depends=%v", tasks[1].DependsOn)
	}
}

func TestParseCodingWorkbenchPlanJSONPreservesDeclaredFiles(t *testing.T) {
	tasks := parseCodingWorkbenchPlan(`{"steps":[{"title":"change auth","description":"implement auth","files":["internal/auth/service.go"]}]}`)
	if len(tasks) != 1 || len(tasks[0].Files) != 1 || tasks[0].Files[0] != "internal/auth/service.go" {
		t.Fatalf("tasks=%+v", tasks)
	}
}

func TestParseCodingWorkbenchPlanMarkdown(t *testing.T) {
	raw := `### T1: 探查
描述: 找入口
### T2: 实现
描述: 改代码
依赖: T1
### T3: 验证
描述: 跑测试
`
	tasks := parseCodingWorkbenchPlan(raw)
	if len(tasks) < 3 {
		t.Fatalf("tasks=%d want >=3", len(tasks))
	}
}

func TestParseCodingWorkbenchPlanNumbered(t *testing.T) {
	raw := "1. explore\n2. implement fix\n3. run tests"
	tasks := parseCodingWorkbenchPlan(raw)
	if len(tasks) != 3 {
		t.Fatalf("tasks=%d", len(tasks))
	}
}

func TestFormatCodingWorkbenchPlanMarkdown(t *testing.T) {
	md := formatCodingWorkbenchPlanMarkdown("ship auth", []*v2.TaskItem{
		{Index: 1, Title: "explore", Description: "map routes\n\n## Overall request\nship auth end to end with tests"},
		{Index: 2, Title: "implement", Description: "add jwt", DependsOn: []int{1}},
	})
	if !strings.Contains(md, "T1") || !strings.Contains(md, "explore") {
		t.Fatalf("md=%q", md)
	}
	if strings.Contains(md, "Overall request") {
		t.Fatalf("display markdown should strip overall request footer: %q", md)
	}
	if !strings.Contains(md, "map routes") {
		t.Fatalf("should keep real description: %q", md)
	}
}

func TestFormatCodingWorkbenchPlanMarkdownIncludesDeclaredFiles(t *testing.T) {
	md := formatCodingWorkbenchPlanMarkdown("ship auth", []*v2.TaskItem{{Index: 1, Title: "change auth", Files: []string{"internal/auth/service.go"}}})
	if !strings.Contains(md, "Files:") || !strings.Contains(md, "internal/auth/service.go") {
		t.Fatalf("md=%q", md)
	}
}

func TestCodingWorkbenchRunHeader(t *testing.T) {
	if got := codingWorkbenchRunHeader(codingRequestImplementation, false, 1, []v2.TaskRunResult{{Status: v2.TaskPassed}}); got != "Coding complete" {
		t.Fatalf("single pass: %q", got)
	}
	if got := codingWorkbenchRunHeader(codingRequestImplementation, true, 3, []v2.TaskRunResult{
		{Status: v2.TaskPassed}, {Status: v2.TaskPassed}, {Status: v2.TaskPassed},
	}); !strings.Contains(got, "completed 3 planned steps") {
		t.Fatalf("all pass: %q", got)
	}
	if got := codingWorkbenchRunHeader(codingRequestImplementation, true, 3, []v2.TaskRunResult{
		{Status: v2.TaskPassed}, {Status: v2.TaskFailed}, {Status: v2.TaskSkipped},
	}); !strings.Contains(got, "partially complete") {
		t.Fatalf("partial: %q", got)
	}
	if got := codingWorkbenchRunHeader(codingRequestInquiry, false, 1, []v2.TaskRunResult{{Status: v2.TaskPassed}}); got != "Repository analysis complete" {
		t.Fatalf("inquiry pass: %q", got)
	}
	if got := codingWorkbenchRunHeader(codingRequestInquiry, false, 1, []v2.TaskRunResult{{Status: v2.TaskFailed}}); got != "Repository analysis incomplete" {
		t.Fatalf("inquiry failure: %q", got)
	}
	if got := codingWorkbenchRunHeader(codingRequestOperational, false, 1, []v2.TaskRunResult{{Status: v2.TaskPassed}}); got != "Task complete" {
		t.Fatalf("operational pass: %q", got)
	}
}

func TestCodingWorkbenchRunLabelsStaySpecificToRequestKind(t *testing.T) {
	for _, kind := range []codingRequestKind{codingRequestInquiry, codingRequestOperational, codingRequestImplementation} {
		labels := codingWorkbenchLabelsForRequest(kind)
		if labels.complete == "" || labels.partial == "" || labels.incomplete == "" || labels.skipped == "" {
			t.Fatalf("kind %q has incomplete labels: %#v", kind, labels)
		}
	}
	if got := codingWorkbenchRunHeader(codingRequestInquiry, true, 2, []v2.TaskRunResult{
		{Status: v2.TaskPassed}, {Status: v2.TaskSkipped},
	}); !strings.Contains(got, "Repository analysis partially complete") || strings.Contains(got, "Coding") {
		t.Fatalf("inquiry multi-step header must not claim coding: %q", got)
	}
}

func TestRepositoryInquiryHeaderAndReportStateNoFilesWereModified(t *testing.T) {
	body := formatCodingWorkbenchUserAnswer(codingRequestInquiry, []v2.TaskRunResult{{Status: v2.TaskPassed, Summary: "analysis"}}, false)
	if strings.Contains(body, "Coding complete") || strings.Contains(body, "## ") || !strings.Contains(body, "Read-only check: no files were modified.") {
		t.Fatalf("unexpected inquiry report: %q", body)
	}
}

func TestFormatCodingAgentUserFinishHidesScorecard(t *testing.T) {
	failed := formatCodingAgentUserFinish([]v2.TaskRunResult{{
		Title:        "hello world",
		Status:       v2.TaskFailed,
		Summary:      "Completed: created hello_world.cpp and successfully compiled.",
		Error:        "coding SubAgent quality audit failed: 1 command(s) failed: cl",
		FilesCreated: []string{"hello_world.cpp"},
	}}, false)
	if strings.Contains(failed, "## ") || strings.Contains(failed, "Execution report") || strings.Contains(failed, "successfully compiled") {
		t.Fatalf("failed finish should not keep the scorecard or success claim: %q", failed)
	}
	if strings.Contains(failed, "quality audit") || strings.Contains(failed, "did not finish") {
		t.Fatalf("failed finish should not use audit or generic incomplete phrasing: %q", failed)
	}
	if !strings.Contains(failed, "`cl` failed") || !strings.Contains(failed, "hello_world.cpp") {
		t.Fatalf("failed finish should name the command and file: %q", failed)
	}
	passed := formatCodingAgentUserFinish([]v2.TaskRunResult{{
		Title:   "hello world",
		Status:  v2.TaskPassed,
		Summary: "Created hello_world.cpp and ran it.",
	}}, false)
	if passed != "Created hello_world.cpp and ran it." {
		t.Fatalf("passed finish should be the model summary, got %q", passed)
	}
	zhFailed := formatCodingAgentUserFinish([]v2.TaskRunResult{{
		Title:        "hello world",
		Status:       v2.TaskFailed,
		Summary:      "已完成：创建了 hello_world.cpp 并成功编译运行。\n\n## 验证结果\ncl 通过\n\n## 涉及文件\nhello_world.cpp",
		Error:        "coding SubAgent quality audit failed: 1 command(s) failed: cl",
		FilesCreated: []string{"hello_world.cpp"},
	}}, false)
	if strings.Contains(zhFailed, "## ") || strings.Contains(zhFailed, "验证结果") || strings.Contains(zhFailed, "涉及文件") || strings.Contains(zhFailed, "成功编译") {
		t.Fatalf("chinese failed finish should drop audit sections and success claim: %q", zhFailed)
	}
	if strings.Contains(zhFailed, "quality audit") || strings.Contains(zhFailed, "did not finish") {
		t.Fatalf("chinese failed finish should not use audit or generic incomplete phrasing: %q", zhFailed)
	}
	if !strings.Contains(zhFailed, "`cl` failed") || !strings.Contains(zhFailed, "hello_world.cpp") {
		t.Fatalf("chinese failed finish should name the command and file: %q", zhFailed)
	}
	if got := formatCodingAgentVisibleError("coding SubAgent quality audit failed: 1 command(s) failed: go test ./pkg -> compile failed"); got != "`go test ./pkg` failed: compile failed" {
		t.Fatalf("visible error = %q", got)
	}
}

func TestFormatCodingAgentSkippedPrefersVisibleErrorOverLedgerSummary(t *testing.T) {
	paragraph := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Title:   "scaffold project",
		Status:  v2.TaskSkipped,
		Summary: "Execution ledger attempt: 83e762b9-6a51-44e1-96f1-9fb96d366aff",
		Error:   "writer execution requires a successful read-only workspace baseline",
	})
	if !strings.HasPrefix(paragraph, "Skipped scaffold project: writer execution requires a successful read-only workspace baseline") {
		t.Fatalf("skipped paragraph should lead with the blocking reason: %q", paragraph)
	}
	if strings.Contains(paragraph, "Execution ledger attempt") {
		t.Fatalf("skipped paragraph should not surface the ledger noise summary: %q", paragraph)
	}
	if got := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Title:   "review",
		Status:  v2.TaskSkipped,
		Summary: "Child results require an explicit review handoff.",
	}); got != "Child results require an explicit review handoff." {
		t.Fatalf("skipped paragraph without error should keep the summary: %q", got)
	}
	if got := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Status: v2.TaskSkipped,
		Error:  "workspace probe failed",
	}); got != "Skipped Untitled task: workspace probe failed" {
		t.Fatalf("untitled skipped paragraph should still name the reason: %q", got)
	}
	dump := "read-only git status: git status --porcelain=v1 --untracked-files=all: exit status 1: warning: could not open directory 'AppData/Local/Application Data/': Permission denied\n" +
		"warning: could not open directory 'AppData/Local/History/': Permission denied"
	got := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Title:  "[系统续接][plan] 先理解并分解目标，不要实现。\n\n目标：开发一个贪吃蛇游戏\n\n本轮只做规划：\n1. 用你自己的话复述任务，确认你理解要交付的结果。\n2.",
		Status: v2.TaskSkipped,
		Error:  dump,
	})
	if strings.Contains(got, "could not open directory") || strings.Contains(got, "本轮只做规划") || strings.Contains(got, "untracked-files") || strings.Contains(got, "Skipped") {
		t.Fatalf("skipped goal should not paste the phase contract or git warnings: %q", got)
	}
	if got != "工作区检查失败：git 无法读取工作目录中的部分文件夹，这一步没有开始。" {
		t.Fatalf("skipped goal = %q", got)
	}
	if plain := formatCodingAgentVisibleError("write_file: Permission denied"); strings.Contains(plain, "工作区检查失败") {
		t.Fatalf("unrelated permission error was rewritten: %q", plain)
	}
}

func TestIsCodingAgentUserProgressTextKeepsTrailOnly(t *testing.T) {
	if !isCodingAgentUserProgressText(`Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started"}`) {
		t.Fatal("structured coding event should stay visible")
	}
	if !isCodingAgentUserProgressText("Coding Agent: running T1 - Write hello") {
		t.Fatal("legacy coding status should stay visible")
	}
	for _, banner := range []string{
		"全功能编程工作台：开始执行",
		"全功能远程编程：使用 SSH 会话 ssh_1 开始执行",
		"T1/2: write files",
		"执行步骤：\n☐ T1 write files",
		"① Local coding execution: 2 tasks",
	} {
		if isCodingAgentUserProgressText(banner) {
			t.Fatalf("board banner should stay off the chat trail: %q", banner)
		}
	}
}

func TestCodingWriterAdmissionWaitIsATrailEvent(t *testing.T) {
	event := codingWriterAdmissionWaitEvent(&TaskItem{Index: 1, Title: "buddy"})
	if event.Event != codingAgentEventKindAssistantNote.String() || event.Phase != codingAgentEventPhaseWaitingWriter.String() {
		t.Fatalf("directory admission must be a visible coding phase, got %+v", event)
	}
	if event.TaskID != "T1" || event.Detail != codingWriterAdmissionWaitDetail {
		t.Fatalf("admission note: %+v", event)
	}
	text := formatCodingAgentEvent(event)
	if !isCodingAgentUserProgressText(text) {
		t.Fatal("admission phase must pass the trail filter")
	}
	if isCodingAgentUserProgressText(codingWriterAdmissionWaitDetail) {
		t.Fatal("the bare wait sentence is a board line, not a trail event")
	}
	var got []string
	emitCodingAgentUserProgress(func(s string) { got = append(got, s) }, text)
	emitCodingAgentUserProgress(func(s string) { got = append(got, s) }, codingWriterAdmissionWaitDetail)
	if len(got) != 1 || got[0] != text {
		t.Fatalf("only the phase event should be forwarded: %#v", got)
	}
}

func TestEmitCodingAgentUserProgressDropsBoardBanners(t *testing.T) {
	var got []string
	emitCodingAgentUserProgress(func(s string) { got = append(got, s) }, "全功能编程工作台：开始执行")
	emitCodingAgentUserProgress(func(s string) { got = append(got, s) }, "T1/2: write files")
	emitCodingAgentUserProgress(func(s string) { got = append(got, s) }, "Coding Agent: running T1 - write files")
	if len(got) != 1 || !strings.HasPrefix(got[0], "Coding Agent:") {
		t.Fatalf("only the coding trail line should be forwarded: %#v", got)
	}
}

func TestWrapCodingAgentReasoningTokenPassesRejectMarker(t *testing.T) {
	var got []string
	wrapped := wrapCodingAgentReasoningToken(func(s string) { got = append(got, s) })
	wrapped("forecast")
	wrapped("\x02")
	wrapped("\x02kept")
	if len(got) != 3 || got[0] != "\x01forecast" || got[1] != "\x02" || got[2] != "\x02kept" {
		t.Fatalf("wrapped = %#v", got)
	}
}

func TestWrapCodingAgentReasoningTokenPrefixesThinking(t *testing.T) {
	var got []string
	wrapped := wrapCodingAgentReasoningToken(func(s string) { got = append(got, s) })
	for _, delta := range []string{
		"\n\n---\n### T3: title\n\n",
		"-",
		"---",
		"\n\n",
		"###  T3: title",
		"-\n",
		"---\n",
		"###  T3: title\n",
		"### T3. The kernel is slow.\n",
		"Created hello.cpp.",
		"\x01already thinking",
		"Browser: leaked",
		"- Let me look at the kernel.",
		"\n\n---\n### T3: title\n\nLook at the kernel.\n",
		"```\n",
		"---\n",
		"```\n",
		"---\n",
		"~~~markdown\n",
		"### T1: inside\n",
		"~~~\n",
	} {
		wrapped(delta)
	}
	if wrapCodingAgentReasoningToken(nil) != nil {
		t.Fatal("nil callback should stay nil")
	}
	want := []string{
		"\x01\n", // finished step banner keeps a break, not the banner
		"\x01-",  // unfinished sign can still grow into -3
		"\x01---",
		"\x01\n\n",
		"\x01###  T3: title", // unterminated heading can still grow
		"\x01\n",             // finished rule
		"\x01\n",
		"\x01\n", // finished heading
		"\x01### T3. The kernel is slow.\n",
		"\x01Created hello.cpp.",
		"\x01already thinking",
		"\x01leaked",
		"\x01- Let me look at the kernel.",
		"\x01\n\n---\n### T3: title\n\nLook at the kernel.\n",
		"\x01```\n",
		"\x01---\n", // rule inside the fence
		"\x01```\n",
		"\x01\n", // rule after the fence closed
		"\x01~~~markdown\n",
		"\x01### T1: inside\n",
		"\x01~~~\n",
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("tokens:\n got %#v\nwant %#v", got, want)
	}
}

func TestIsCodingAgentUserProgressTextKeepsPrefixedRemoteEvents(t *testing.T) {
	event := `Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started"}`
	if !isCodingAgentUserProgressText(event) {
		t.Fatal("remote tool events must stay on the trail")
	}
	if isCodingAgentUserProgressText("   · T1 merged remote git worktree") {
		t.Fatal("prefixed board chrome must not look like a trail event")
	}
}

func TestStripCodingAgentAuditSectionsKeepsPlanApproval(t *testing.T) {
	card := formatPendingPlanApprovalText("**\u76ee\u6807**: write a hello binary\n\n### T1: write\n\u63cf\u8ff0: add hello\nFiles: hello.cpp\n\u4f9d\u8d56: T0\n### T2: build\n", 2)
	if strings.Contains(card, "\u63cf\u8ff0:") || strings.Contains(card, "Files:") || strings.Contains(card, "\u4f9d\u8d56:") || strings.Contains(card, "**\u76ee\u6807**") {
		t.Fatalf("user plan card should drop form labels: %q", card)
	}
	if strings.Contains(card, "## 需求理解") {
		t.Fatalf("plan card must not reuse the stream restatement heading: %q", card)
	}
	if !strings.Contains(card, "add hello") || !strings.Contains(card, "hello.cpp") {
		t.Fatalf("user plan card should keep step facts: %q", card)
	}
	got := stripCodingAgentAuditSections(card)
	if !strings.Contains(got, "### T1: write") || !strings.Contains(got, "### T2: build") || !strings.Contains(got, "/plan approve") {
		t.Fatalf("plan approval card must keep ### T steps: %q", got)
	}
	got = formatCodingSubAgentUserAnswer(&CodingSubAgentResult{
		Status:  TaskExecPassed,
		Summary: "Created hello.cpp.\n\n## \u9a8c\u8bc1\u7ed3\u679c\ncl passed",
	})
	if strings.Contains(got, "验证结果") || !strings.Contains(got, "## 验证") {
		t.Fatalf("delegate/IM answer should normalize verification evidence headings: %q", got)
	}
	if !strings.Contains(got, "Created hello.cpp.") || !strings.Contains(got, "cl passed") {
		t.Fatalf("delegate/IM answer lost engineer prose or verification facts: %q", got)
	}
}

func TestStripCodingAgentAuditSectionsKeepsAdaptiveSemanticSections(t *testing.T) {
	input := "已完成渲染窗口修复，改动集中在 2 个文件。\n\n" +
		"## 修复的问题\n" +
		"1. 占位高度被清零，滚动回跳时丢失锚点。\n\n" +
		"## 优化\n" +
		"- 合并重复的布局读取。\n\n" +
		"## 质量审计\n" +
		"PASS files=2 commands=1\n\n" +
		"## 验证\n" +
		"- `go test ./guiapp` 通过"
	got := stripCodingAgentAuditSections(input)
	for _, want := range []string{"## 修复的问题", "占位高度", "## 优化", "合并重复", "## 验证", "go test ./guiapp"} {
		if !strings.Contains(got, want) {
			t.Fatalf("adaptive semantic section %q was stripped:\n%s", want, got)
		}
	}
	if strings.Contains(got, "质量审计") || strings.Contains(got, "PASS files=") {
		t.Fatalf("internal audit section leaked:\n%s", got)
	}
}

func TestStripCodingAgentAuditSectionsDropsBareFileLedger(t *testing.T) {
	input := "已完成优化。\n\n## 涉及文件\nfoo.go\nbar.go\n\n## 验证\n`go test ./...` 通过"
	got := stripCodingAgentAuditSections(input)
	if strings.Contains(got, "涉及文件") || strings.Contains(got, "bar.go") {
		t.Fatalf("bare file ledger leaked:\n%s", got)
	}
	if !strings.Contains(got, "## 验证") || !strings.Contains(got, "go test ./...") {
		t.Fatalf("semantic section after file ledger was lost:\n%s", got)
	}
}

func TestStripCodingAgentAuditSectionsKeepsAdaptiveBoldHeadingAfterInternalSection(t *testing.T) {
	summary := "已完成修复。\n\n" +
		"**质量审计**\n" +
		"PASS\n\n" +
		"**修复的问题**\n" +
		"修复了关闭时的空指针。"
	got := stripCodingAgentAuditSections(summary)
	if strings.Contains(got, "质量审计") || strings.Contains(got, "PASS") {
		t.Fatalf("internal audit section leaked: %q", got)
	}
	if !strings.Contains(got, "## 修复的问题") || !strings.Contains(got, "空指针") {
		t.Fatalf("adaptive bold semantic section was swallowed: %q", got)
	}
}

func TestStripCodingAgentAuditSectionsKeepsEnglishBoldSemanticHeadingAfterInternalSection(t *testing.T) {
	summary := "Implemented the fix.\n\n" +
		"**Quality audit**\n" +
		"PASS\n\n" +
		"**Fixed issues**\n" +
		"Fixed the close-time nil dereference."
	got := stripCodingAgentAuditSections(summary)
	if strings.Contains(got, "Quality audit") || strings.Contains(got, "PASS") {
		t.Fatalf("english internal audit section leaked: %q", got)
	}
	if !strings.Contains(got, "## Fixed issues") || !strings.Contains(got, "nil dereference") {
		t.Fatalf("english adaptive bold semantic section was swallowed: %q", got)
	}
}

func TestStripCodingAgentAuditSectionsHandlesEnglishHeadingsInEnglish(t *testing.T) {
	summary := "Implemented the fix.\n\n" +
		"## Quality audit\n" +
		"PASS\n\n" +
		"## Verification\n" +
		"`go test ./pkg` passed."
	got := stripCodingAgentAuditSections(summary)
	if strings.Contains(got, "Quality audit") || strings.Contains(got, "PASS") {
		t.Fatalf("english internal audit section leaked: %q", got)
	}
	if !strings.Contains(got, "## Verification") || strings.Contains(got, "## 验证") {
		t.Fatalf("english semantic heading was not preserved in english: %q", got)
	}
}

func TestFormatCodingAgentResultParagraphAddsHostFileAndVerificationFacts(t *testing.T) {
	got := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Status:        v2.TaskPassed,
		Summary:       "已完成修复。",
		FilesModified: []string{"pkg/fix.go"},
		CommandsRun: []v2.TaskCommandRun{{
			Command:        "go test ./pkg",
			Succeeded:      true,
			AfterFinalEdit: true,
		}},
	})
	for _, want := range []string{"## 文件改动", "| `pkg/fix.go` | 修改 | — | — |", "实际验证", "`go test ./pkg` 通过"} {
		if !strings.Contains(got, want) {
			t.Fatalf("host fact fallback missing %q:\n%s", want, got)
		}
	}
}

func TestFormatCodingAgentResultParagraphDoesNotRepeatModelFacts(t *testing.T) {
	summary := "已修复 pkg/fix.go 的重入问题。\n\n## 验证\n- `go test ./pkg` 通过"
	got := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Status:        v2.TaskPassed,
		Summary:       summary,
		FilesModified: []string{"pkg/fix.go"},
		CommandsRun: []v2.TaskCommandRun{{
			Command:        "go test ./pkg",
			Succeeded:      true,
			AfterFinalEdit: true,
		}},
	})
	if strings.Count(got, "go test ./pkg") != 1 || strings.Contains(got, "实际验证") {
		t.Fatalf("host fact fallback repeated model verification fact:\n%s", got)
	}
	if !strings.Contains(got, "## 文件改动") || !strings.Contains(got, "| `pkg/fix.go` | 修改 | — | — |") {
		t.Fatalf("host file table missing despite inline model mention:\n%s", got)
	}
}

func TestStripCodingAgentAuditSectionsKeepsReviewAndIncompleteStructure(t *testing.T) {
	review := "Review 完成，发现 2 个需要处理的问题。\n\n" +
		"## 发现\n" +
		"1. 关闭窗口时仍会读取已释放状态。\n\n" +
		"## 审查过但不改的点\n" +
		"- commit 阶段第二次读取布局成本较低，暂不调整。\n\n" +
		"## 建议\n" +
		"- 先补回归测试，再改状态所有权。"
	got := stripCodingAgentAuditSections(review)
	for _, want := range []string{"## 发现", "## 审查过但不改的点", "commit 阶段", "## 建议"} {
		if !strings.Contains(got, want) {
			t.Fatalf("review semantic section %q was stripped:\n%s", want, got)
		}
	}

	incomplete := "未完成：修复已写入，但编译仍被缺少符号阻塞。\n\n" +
		"## 当前状态\n" +
		"parser.go 已补充入口。\n\n" +
		"## 下一步\n" +
		"先修复 parser_missing 符号。"
	got = formatCodingAgentResultParagraph(v2.TaskRunResult{Status: v2.TaskFailed, Summary: incomplete})
	if !strings.Contains(got, "## 当前状态") || !strings.Contains(got, "## 下一步") || !strings.Contains(got, "缺少符号阻塞") {
		t.Fatalf("incomplete structured summary was not preserved:\n%s", got)
	}
}

func TestFormatCodingAgentUserFinishKeepsMultiStepStructuredSummaries(t *testing.T) {
	got := formatCodingAgentUserFinish([]v2.TaskRunResult{
		{TaskIndex: 1, Title: "parser entry", Status: v2.TaskPassed, Summary: "第一步完成。\n\n## 实现\n新增解析入口。"},
		{TaskIndex: 2, Title: "close crash", Status: v2.TaskPassed, Summary: "第二步完成。\n\n## 修复的问题\n修复关闭时的空指针。"},
	}, false)
	for _, want := range []string{"Finished all 2 steps.", "### Step 1: parser entry", "第一步完成", "## 实现", "### Step 2: close crash", "第二步完成", "## 修复的问题"} {
		if !strings.Contains(got, want) {
			t.Fatalf("multi-step finish missing %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(got, "Finished all 2 steps.") {
		t.Fatalf("multi-step outcome must lead the report:\n%s", got)
	}
}

func TestFormatCodingAgentUserFinishExplainsSkippedAndBlockedSteps(t *testing.T) {
	got := formatCodingAgentUserFinish([]v2.TaskRunResult{
		{TaskIndex: 1, Status: v2.TaskPassed, Summary: "done"},
		{TaskIndex: 2, Status: v2.TaskFailed, Summary: "failed"},
		{TaskIndex: 3, Status: v2.TaskSkipped, Summary: "skipped"},
		{TaskIndex: 4, Status: v2.TaskBlocked, Error: "dependency not met"},
	}, false)
	firstLine, _, _ := strings.Cut(got, "\n")
	for _, want := range []string{"Finished 1 of 4 steps", "1 failed", "1 skipped", "1 not started"} {
		if !strings.Contains(firstLine, want) {
			t.Fatalf("mixed outcome first line missing %q: %q", want, firstLine)
		}
	}
}

func TestFormatCodingAgentUserFinishDoesNotCallCompletedRaceStopped(t *testing.T) {
	got := formatCodingAgentUserFinish([]v2.TaskRunResult{
		{TaskIndex: 1, Status: v2.TaskPassed, Summary: "done"},
		{TaskIndex: 2, Status: v2.TaskPassed, Summary: "done"},
	}, true)
	if !strings.HasPrefix(got, "Finished all 2 steps.") || strings.Contains(got, "Stopped") {
		t.Fatalf("cancel-after-completion race misreported: %q", got)
	}
}

func TestFormatCodingAgentUserFinishDropsPlanBoardChrome(t *testing.T) {
	got := formatCodingAgentUserFinish([]v2.TaskRunResult{{
		Status:  v2.TaskPassed,
		Summary: "Created hello.cpp.\n\n### T2: build\n状态: success\n\n### 计划执行结果\n远程编程完成\n\n执行步骤：\n☑ T1 write",
	}}, false)
	if strings.Contains(got, "计划执行结果") || strings.Contains(got, "执行步骤") || strings.Contains(got, "SSH") || strings.Contains(got, "### T") {
		t.Fatalf("plan board chrome leaked into finish: %q", got)
	}
	if !strings.Contains(got, "Created hello.cpp.") {
		t.Fatalf("engineer prose missing: %q", got)
	}
}

func TestRemoteCodingStepToRunResultAndSkippedRemainder(t *testing.T) {
	step := &v2.TaskItem{Index: 1, Title: "write hello"}
	got := remoteCodingStepToRunResult(step, &RemoteCodingSubAgentResult{
		Status:       "failed",
		Summary:      "Created hello.cpp.",
		Error:        "coding SubAgent quality audit failed: 1 command(s) failed: cl",
		FilesCreated: []string{"hello.cpp"},
		CommandsRun: []CodingSubAgentCommandResult{
			{Command: "go test ./...", Succeeded: true, seq: 7},
			{Command: "ls -la", Succeeded: true, seq: 8},
		},
		lastEditSeq: 6,
	})
	if got.Status != v2.TaskFailed || got.Title != "write hello" || got.FilesCreated[0] != "hello.cpp" {
		t.Fatalf("unexpected run result: %#v", got)
	}
	if len(got.CommandsRun) != 1 || got.CommandsRun[0].Command != "go test ./..." || !got.CommandsRun[0].AfterFinalEdit {
		t.Fatalf("verification evidence projection = %#v", got.CommandsRun)
	}
	results := appendCodingWorkbenchSkippedResults([]v2.TaskRunResult{got}, []*v2.TaskItem{
		step,
		{Index: 2, Title: "build"},
	}, []codingWorkbenchStepStatus{{Index: 2, Status: codingStepSkipped, Summary: "skipped: prior step failed"}})
	if len(results) != 2 || results[1].Status != v2.TaskSkipped || results[1].Title != "build" {
		t.Fatalf("skipped remainder: %#v", results)
	}
	finish := formatCodingWorkbenchUserAnswer(codingRequestImplementation, results, false)
	if strings.Contains(finish, "### T") || strings.Contains(finish, "SSH") || strings.Contains(finish, "执行报告") {
		t.Fatalf("remote finish must match local engineer prose: %q", finish)
	}
}

func TestCodingSubAgentVerificationEvidenceDoesNotTreatUnknownSequenceAsFresh(t *testing.T) {
	got := codingSubAgentVerificationEvidence([]CodingSubAgentCommandResult{{
		Command:   "go test ./...",
		Succeeded: true,
	}}, 6)
	if len(got) != 1 {
		t.Fatalf("verification evidence projection = %#v", got)
	}
	if got[0].AfterFinalEdit {
		t.Fatalf("unknown command sequence must not be presented as post-final-edit evidence: %#v", got[0])
	}
}

func TestOpenPlanStepsAreNotReportedAsPriorStepFailures(t *testing.T) {
	results := appendCodingWorkbenchSkippedResults([]v2.TaskRunResult{{
		TaskIndex: 1,
		Title:     "探索构建与烧录入口",
		Status:    v2.TaskFailed,
		Error:     "max iterations reached",
	}}, []*v2.TaskItem{
		{Index: 1, Title: "探索构建与烧录入口"},
		{Index: 2, Title: "更新到最新代码与依赖"},
		{Index: 4, Title: "确认设备连接并烧录"},
		{Index: 5, Title: "验证运行并汇报结果"},
	}, []codingWorkbenchStepStatus{
		{Index: 2, Status: codingStepPending},
		{Index: 4, Status: codingStepRunning},
		{Index: 5, Status: codingStepSkipped, Summary: "skipped: prior step failed"},
	})
	if len(results) != 2 {
		t.Fatalf("results = %#v, want the capped step and the step that was actually skipped", results)
	}
	if results[1].TaskIndex != 5 || results[1].Status != v2.TaskSkipped {
		t.Fatalf("skipped row = %#v", results[1])
	}
	shown := formatCodingAgentUserFinish(results, false)
	if strings.Contains(shown, "更新到最新代码") || strings.Contains(shown, "确认设备连接") {
		t.Fatalf("open steps were reported as failures: %q", shown)
	}
	if !strings.Contains(shown, "验证运行并汇报结果") {
		t.Fatalf("a real skip disappeared: %q", shown)
	}
}

func TestEmitCodingAgentFinishTokenAlwaysStreamsVisibleAnswer(t *testing.T) {
	var got string
	emitCodingAgentFinishToken(func(s string) { got = s }, "Created foo.", []v2.TaskRunResult{{Status: v2.TaskPassed, Summary: "Created foo."}}, false)
	if !strings.Contains(got, "Created foo.") {
		t.Fatalf("visible finish must stream even when Summary already matches: %q", got)
	}
	emitCodingAgentFinishToken(func(s string) { got = s }, "Created foo.\n\n`cl` failed.", []v2.TaskRunResult{{Status: v2.TaskFailed, Summary: "Created foo.", Error: "cl failed"}}, false)
	if !strings.Contains(got, "Created foo.") {
		t.Fatalf("failed finish should stream: %q", got)
	}
}

func TestCodingWorkbenchStickyCarryKeepsEarlierSteps(t *testing.T) {
	results := []v2.TaskRunResult{
		{Status: v2.TaskPassed, Summary: "空工作区，后续新建贪吃蛇。"},
		{Status: v2.TaskPassed, Summary: "固定 40×20 网格，WASD 转向。snake.exe --self-check 返回 0。"},
		{Status: v2.TaskPassed, Summary: "已添加 CMakeLists.txt。"},
		{Status: v2.TaskPassed, Summary: "`cmake -S . -B build && cmake --build build` 通过，产物是 `build\\snake.exe`。"},
	}
	last := results[len(results)-1].Summary
	carry := codingWorkbenchStickyCarry(results, last)
	if carry == last {
		t.Fatalf("carry kept only the last step: %q", carry)
	}
	for _, want := range []string{"40×20", "--self-check", "cmake --build build", "snake.exe"} {
		if !strings.Contains(carry, want) {
			t.Fatalf("carry missing %q: %q", want, carry)
		}
	}
	if strings.Contains(carry, codingSubAgentRecoveryMarker) {
		t.Fatalf("carry has recovery marker: %q", carry)
	}
	shown := codingPromptPreviousTurnSummary(carry)
	if !strings.Contains(shown, "40×20") || !strings.Contains(shown, "snake.exe") || strings.Contains(shown, codingSubAgentRecoveryMarker) {
		t.Fatalf("prompt channel dropped a step: %q", shown)
	}

	one := "built snake.exe"
	if got := codingWorkbenchStickyCarry([]v2.TaskRunResult{{Status: v2.TaskPassed, Summary: one}}, one); got != one {
		t.Fatalf("single step changed: %q", got)
	}
	marked := one + codingSubAgentRecoveryMarker
	if got := codingWorkbenchStickyCarry([]v2.TaskRunResult{{Status: v2.TaskPassed, Summary: marked}}, marked); got != marked {
		t.Fatalf("single marked step changed: %q", got)
	}
	if got := codingWorkbenchStickyCarry(nil, one); got != one {
		t.Fatalf("empty report dropped last step: %q", got)
	}

	inquiry := []v2.TaskRunResult{{Status: v2.TaskPassed, Summary: "树里只有 snake.cpp。"}}
	shownInquiry := formatCodingWorkbenchUserAnswer(codingRequestInquiry, inquiry, false)
	if !strings.Contains(shownInquiry, "Read-only") {
		t.Fatalf("inquiry answer lost its note: %q", shownInquiry)
	}
	if got := codingWorkbenchStickyCarry(inquiry, inquiry[0].Summary); got != inquiry[0].Summary || strings.Contains(got, "Read-only") {
		t.Fatalf("inquiry note entered the next turn: %q", got)
	}

	failed := []v2.TaskRunResult{
		{Status: v2.TaskPassed, Summary: "snake.cpp 已写好。"},
		{Status: v2.TaskFailed, Summary: "cmake 失败", Error: "compiler error"},
	}
	mixed := codingWorkbenchStickyCarry(failed, failed[1].Summary)
	if strings.Contains(mixed, "still failed") || !strings.Contains(mixed, "snake.cpp") || !strings.Contains(mixed, "cmake 失败") {
		t.Fatalf("count line replaced a step: %q", mixed)
	}

	early := strings.Repeat("前", 2500)
	tail := "cmake 通过，产物 build\\snake.exe。\n\nstep verify PASS: cmake --build build"
	fit := codingWorkbenchStickyCarry([]v2.TaskRunResult{
		{Status: v2.TaskPassed, Summary: early},
		{Status: v2.TaskPassed, Summary: tail + codingSubAgentRecoveryMarker},
	}, tail)
	if n := utf8.RuneCountInString(fit); n > codingSubAgentModelSummaryMaxRunes {
		t.Fatalf("fit len %d", n)
	}
	if !strings.Contains(fit, "cmake 通过") || !strings.Contains(fit, "step verify PASS") || !strings.Contains(fit, "前") || strings.Contains(fit, codingSubAgentRecoveryMarker) {
		t.Fatalf("over-cap carry split the last step: %q", fit)
	}

	oldest := "DROP_HEAD" + strings.Repeat("中", 5000) + "OLDEST_END"
	packed := codingWorkbenchStickyCarry([]v2.TaskRunResult{
		{Status: v2.TaskPassed, Summary: oldest},
		{Status: v2.TaskPassed, Summary: "BENCH_40x20"},
		{Status: v2.TaskPassed, Summary: "CMAKE_PASS"},
		{Status: v2.TaskSkipped, Summary: "skipped: prior step failed"},
	}, "CMAKE_PASS")
	if n := utf8.RuneCountInString(packed); n > codingSubAgentModelSummaryMaxRunes {
		t.Fatalf("packed len %d", n)
	}
	if strings.Contains(packed, "DROP_HEAD") || strings.Contains(packed, "skipped") || !strings.Contains(packed, "OLDEST_END") || !strings.Contains(packed, "BENCH_40x20") || !strings.Contains(packed, "CMAKE_PASS") {
		t.Fatalf("oldest dump crowded out the later measurement: %q", packed)
	}

	stock := "任务运行错误 T1，300 轮迭代，322 次工具调用"
	if stickyCodingCarrySummary(stock, "max iterations reached") != "" {
		t.Fatal("stock iteration handoff was stored")
	}
	if got := codingWorkbenchStickyCarry([]v2.TaskRunResult{{
		Status: v2.TaskFailed, Summary: stock, Error: "max iterations reached",
	}}, stock); got != stock {
		t.Fatalf("cap sentence replaced the executor summary: %q", got)
	}
	longStep := "OPENING" + strings.Repeat("中", codingSubAgentModelSummaryMaxRunes) + "\n\nstep verify PASS: cmake --build build"
	keptEnd := codingWorkbenchStickyCarry([]v2.TaskRunResult{
		{Status: v2.TaskPassed, Summary: "40×20 self-check 0"},
		{Status: v2.TaskPassed, Summary: longStep},
	}, "40×20 self-check 0")
	if !strings.Contains(keptEnd, "step verify PASS") || !strings.Contains(keptEnd, "40×20") || strings.Contains(keptEnd, "OPENING") {
		t.Fatalf("over-cap last step kept its opening and dropped the verify line: %q", keptEnd)
	}
	if n := utf8.RuneCountInString(keptEnd); n > codingSubAgentModelSummaryMaxRunes {
		t.Fatalf("kept-end len %d", n)
	}
	nearCap := strings.Repeat("尾", codingSubAgentModelSummaryMaxRunes-1)
	near := codingWorkbenchStickyCarry([]v2.TaskRunResult{
		{Status: v2.TaskPassed, Summary: "BENCH_40x20"},
		{Status: v2.TaskPassed, Summary: nearCap},
	}, nearCap)
	if !strings.Contains(near, "BENCH_40x20") || !strings.HasSuffix(near, "尾") {
		t.Fatalf("a nearly full last step dropped the earlier measurement: %q", near)
	}
	if n := utf8.RuneCountInString(near); n > codingSubAgentModelSummaryMaxRunes {
		t.Fatalf("near-cap len %d", n)
	}
	joined := "40×20 self-check 0\n\n" + stock
	if got := stickyCodingCarrySummary(joined, "max iterations reached"); got != joined {
		t.Fatalf("joined delivery was dropped with the cap notice: %q", got)
	}
}

func TestFinalizeFillsMissingMidPlanDeps(t *testing.T) {
	tasks := finalizeCodingWorkbenchTasks([]*v2.TaskItem{
		{Title: "a", Description: "a", DependsOn: nil},
		{Title: "b", Description: "b", DependsOn: []int{1}},
		{Title: "c", Description: "c", DependsOn: nil}, // missing deps despite earlier having deps
	}, "overall")
	if len(tasks[2].DependsOn) != 1 || tasks[2].DependsOn[0] != 2 {
		t.Fatalf("T3 should chain to T2 when deps empty, got %v", tasks[2].DependsOn)
	}
}

func TestGoalContinuationKeepsTheCodingChecklist(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	const plan = "### T1: 定位跨阶段接缝\n描述: gather\n### T2: 搭 A/B 变体\n描述: bench"
	// Pending approve rewrites the checklist to all-pending. The live list is
	// what the user is watching, so it is written after that leftover plan.
	h.storeStickyPendingCodingPlan(userID, "旧的待批准计划", plan, []*v2.TaskItem{
		{Index: 1, Title: "定位跨阶段接缝"},
		{Index: 2, Title: "搭 A/B 变体"},
	})
	h.setStickyCodingExecutionPlan(userID, plan)
	h.setStickyCodingStepStatuses(userID, []codingWorkbenchStepStatus{
		{Index: 1, Title: "定位跨阶段接缝", Status: codingStepRunning},
		{Index: 2, Title: "搭 A/B 变体", Status: codingStepPending},
	})
	text := "[系统续接] 继续当前目标，不要重新规划。\n1. 调用 goal(action=\"step\") 推进当前步骤。\n2. 完成后用 goal(action=\"step\") 报告结果。\n"
	before := h.getStickyCodingWorkbenchMemory(userID)
	if !stickyHasOrchestratedPlanSteps(before) {
		t.Fatal("seeded plan must own the checklist before the continuation")
	}
	tasks, planOut, planned := h.resolveCodingWorkbenchTasks(userID, text, `E:\workprj\mousika\textproc\qmsrcdet26`, before, nil, nil)
	if planned || planOut != "" || len(tasks) != 1 {
		t.Fatalf("continuation stays one task: planned=%v plan=%q tasks=%d", planned, planOut, len(tasks))
	}
	if tasks[0].Title == "调用 goal(action=\"step\") 推进当前步骤。" {
		t.Fatalf("goal instructions were parsed as a file plan: %s", tasks[0].Title)
	}
	if _, pending := h.loadStickyPendingCodingPlan(userID); pending {
		t.Fatal("continuation must not leave an unanswered /plan approve")
	}
	stored := h.getStickyCodingWorkbenchMemory(userID)
	if stored.ExecutionPlan != "" {
		t.Fatalf("execution plan still owns the checklist: %q", stored.ExecutionPlan)
	}
	if stickyHasOrchestratedPlanSteps(stored) {
		t.Fatal("goal turn must release orchestrator ownership")
	}
	if !stored.PlanRunStarted || len(stored.StepStatuses) != 2 {
		t.Fatalf("checklist collapsed: started=%v steps=%+v", stored.PlanRunStarted, stored.StepStatuses)
	}
	if stored.StepStatuses[0].Status != codingStepRunning || stored.StepStatuses[0].Title != "定位跨阶段接缝" {
		t.Fatalf("current step was rewritten: %+v", stored.StepStatuses[0])
	}
	if stored.StepStatuses[1].Status != codingStepPending || stored.StepStatuses[1].Title != "搭 A/B 变体" {
		t.Fatalf("later step was rewritten: %+v", stored.StepStatuses[1])
	}
	// The single-task runner must not paint its own outcome onto row 1.
	h.recordOrchestratedCodingStepStatus(false, userID, 1, codingStepPassed, "goal turn finished")
	if got := h.getStickyCodingWorkbenchMemory(userID).StepStatuses; got[0].Status != codingStepRunning {
		t.Fatalf("unplanned runner rewrote the checklist: %+v", got)
	}
	// The agent's own todos are the live checklist once the orchestrator steps aside.
	publishCodingAgentTodosToUI(h, userID, []codingAgentTodoItem{
		{ID: "1", Content: "定位跨阶段接缝", Status: codingAgentTodoCompleted},
		{ID: "2", Content: "搭 A/B 变体", Status: codingAgentTodoInProgress},
	})
	updated := h.getStickyCodingWorkbenchMemory(userID)
	if len(updated.StepStatuses) != 2 || updated.StepStatuses[0].Status != codingStepPassed || updated.StepStatuses[1].Status != codingStepRunning {
		t.Fatalf("todos must update the kept checklist: %+v", updated.StepStatuses)
	}
	// A later typed 继续 still resumes those rows, rebuilding the plan markdown.
	resumed, resumedPlan, resumedPlanned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续", `E:\workprj\mousika\textproc\qmsrcdet26`, updated,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if !resumedPlanned || len(resumed) != 1 || resumed[0].Index != 2 {
		t.Fatalf("continue after a goal turn should resume T2, planned=%v tasks=%#v", resumedPlanned, resumed)
	}
	if !strings.Contains(resumedPlan, "搭 A/B 变体") {
		t.Fatalf("resumed plan lost the remaining step: %q", resumedPlan)
	}
}

func TestGoalContinuationRewindsChecklistToFirstUnfinished(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.setStickyCodingStepStatuses(userID, []codingWorkbenchStepStatus{
		{Index: 1, Title: "确认现状", Status: codingStepPassed},
		{Index: 2, Title: "干净构建", Status: codingStepPassed},
		{Index: 3, Title: "跑测试", Status: codingStepPassed},
		{Index: 4, Title: "运行真实控制台 probe", Status: codingStepPending, Summary: "probe exited 1"},
		{Index: 5, Title: "核对 git status", Status: codingStepPending},
		{Index: 6, Title: "修复渲染器", Status: codingStepRunning, Summary: "src\\game.cpp(114): error C3861: 'spawnFood': identifier not found"},
		{Index: 7, Title: "加固 probe", Status: codingStepPending},
	})
	text := "[系统续接][execute] 按步骤执行目标：开发一个c++的贪吃蛇游戏。\n\n" +
		strings.Repeat("已完成步骤的记录。", 20) + "\n\n" +
		"交付物完成后再调用 goal(action=\"step\", index=8, status=\"done\", result=\"...\")，然后停止。"
	tasks, planOut, planned := h.resolveCodingWorkbenchTasks(userID, text, `E:\prog-test1`, h.getStickyCodingWorkbenchMemory(userID), nil, nil)
	if planned || planOut != "" || len(tasks) != 1 {
		t.Fatalf("continuation stays one task: planned=%v plan=%q tasks=%d", planned, planOut, len(tasks))
	}
	stored := h.getStickyCodingWorkbenchMemory(userID)
	if len(stored.StepStatuses) != 7 {
		t.Fatalf("checklist len=%d", len(stored.StepStatuses))
	}
	if stored.StepStatuses[3].Status != codingStepRunning || stored.StepStatuses[3].Title != "运行真实控制台 probe" {
		t.Fatalf("resume cursor: %+v", stored.StepStatuses[3])
	}
	if stored.StepStatuses[5].Status != codingStepPending {
		t.Fatalf("middle step still current: %+v", stored.StepStatuses[5])
	}
	if !strings.Contains(stored.StepStatuses[5].Summary, "C3861") {
		t.Fatalf("error note was dropped: %+v", stored.StepStatuses[5])
	}
	if !isGoalSystemContinuation(tasks[0].Description) {
		t.Fatalf("resume note hid the continuation marker: %q", tasks[0].Description)
	}
	if !strings.Contains(tasks[0].Description, "从 T4 开始") || !strings.Contains(tasks[0].Description, "运行真实控制台 probe") {
		t.Fatalf("resume note missing: %q", tasks[0].Description)
	}
	if !strings.Contains(tasks[0].Description, "probe exited 1") {
		t.Fatalf("current step record missing: %q", tasks[0].Description)
	}
	if strings.Contains(tasks[0].Description, "C3861") {
		t.Fatalf("later step error was pulled into the resume prompt: %q", tasks[0].Description)
	}
	msg := goalContinuationTaskUserMessage(&TaskItem{Description: tasks[0].Description}, "")
	if !strings.Contains(msg, "从 T4 开始") || !strings.Contains(msg, `goal(action="step"`) {
		t.Fatalf("model prompt lost the cursor or the phase contract: %q", msg)
	}
	if strings.Contains(msg, "C3861") {
		t.Fatalf("model prompt was steered back to the skipped step: %q", msg)
	}
}

func TestGoalContinuationRewindsBeforeAnythingPassed(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.setStickyCodingStepStatuses(userID, []codingWorkbenchStepStatus{
		{Index: 1, Title: "确认现状", Status: codingStepPending},
		{Index: 2, Title: "修复渲染器", Status: codingStepRunning},
	})
	text := "[系统续接][execute] 按步骤执行目标：游戏。\n\n做完调用 goal(action=\"step\", index=1, status=\"done\", result=\"...\")。"
	tasks, planOut, planned := h.resolveCodingWorkbenchTasks(userID, text, `E:\prog-test1`, h.getStickyCodingWorkbenchMemory(userID), nil, nil)
	if planned || planOut != "" || len(tasks) != 1 {
		t.Fatalf("continuation stays one task: planned=%v plan=%q tasks=%d", planned, planOut, len(tasks))
	}
	stored := h.getStickyCodingWorkbenchMemory(userID).StepStatuses
	if len(stored) != 2 || stored[0].Status != codingStepRunning || stored[1].Status != codingStepPending {
		t.Fatalf("cursor: %+v", stored)
	}
	if !isGoalSystemContinuation(tasks[0].Description) || !strings.Contains(tasks[0].Description, "从 T1 开始") {
		t.Fatalf("resume note: %q", tasks[0].Description)
	}
	msg := goalContinuationTaskUserMessage(&TaskItem{Description: tasks[0].Description}, "")
	if !strings.Contains(msg, "从 T1 开始") || !strings.Contains(msg, `goal(action="step"`) {
		t.Fatalf("model prompt: %q", msg)
	}
}

func TestGoalContinuationIsNotAUserCodingPlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	text := "[系统续接] 先理解并分解目标，不要实现。\n\n目标：实现一个图形界面版支持中文显示的愤怒的小鸟游戏，需要有物理效果，有声音，画面精致\n\n本轮只做规划：\n1. 用你自己的话复述任务，确认你理解要交付的结果。\n2. 把任务分解成有序、可独立执行的步骤。\n3. 写出可以核对的验收标准。\n4. 调用 goal(action=\"plan\", understanding=\"...\", steps=[{\"title\":\"...\",\"detail\":\"...\"}], acceptance_criteria=[\"...\"]).\n"
	tasks, plan, planned := h.resolveCodingWorkbenchTasks(userID, text, `F:\test-prog3`, stickyCodingWorkbenchMemory{}, nil, nil)
	if planned || plan != "" || len(tasks) != 1 {
		t.Fatalf("continuation must stay one task: planned=%v plan=%q tasks=%d", planned, plan, len(tasks))
	}
	if tasks[0].Title == "用你自己的话复述任务，确认你理解要交付的结果。" {
		t.Fatalf("plan instructions were parsed as steps: %s", tasks[0].Title)
	}
	if tasks[0].Title != "分解目标：实现一个图形界面版支持中文显示的愤怒的小鸟游戏，需要有物理效果，有声音，画面精致" {
		t.Fatalf("panel title = %q", tasks[0].Title)
	}
	if strings.Contains(tasks[0].Title, "本轮只做规划") || strings.Contains(tasks[0].Title, "\n2.") {
		t.Fatalf("panel title is the phase contract: %q", tasks[0].Title)
	}
	if _, pending := h.loadStickyPendingCodingPlan(userID); pending {
		t.Fatal("continuation must not wait for /plan approve")
	}
	var streamed string
	got := h.publishCodingRequestUnderstanding(userID, text, stickyCodingWorkbenchMemory{
		SessionPlan: "实现一个图形界面版支持中文显示的愤怒的小鸟游戏，需要有物理效果，有声音，画面精致",
	}, codingRequestDecision{}, func(s string) { streamed += s })
	if got != "" || strings.Contains(streamed, "改成图形界面版本") {
		t.Fatalf("continuation was restated as a GUI port: %q streamed=%q", got, streamed)
	}
}

func TestResolveCodingWorkbenchTasksSimpleSkipsPlanner(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	tasks, plan, planned := h.resolveCodingWorkbenchTasks(userID, "fix typo in README", "D:/repo", stickyCodingWorkbenchMemory{}, nil, nil)
	if planned || plan != "" {
		t.Fatalf("simple should not plan: planned=%v plan=%q", planned, plan)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks=%d", len(tasks))
	}
}

func TestExtractUserProvidedCodingPlan(t *testing.T) {
	text := "Please do:\n1. explore auth module\n2. implement JWT login\n3. add unit tests"
	tasks := extractUserProvidedCodingPlan(text)
	if len(tasks) != 3 {
		t.Fatalf("tasks=%d", len(tasks))
	}
	// Should not need LLM — resolve path with empty handler still plans.
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	got, md, planned := h.resolveCodingWorkbenchTasks(userID, text, "D:/repo", stickyCodingWorkbenchMemory{}, nil, nil)
	if !planned || len(got) != 3 {
		t.Fatalf("planned=%v steps=%d", planned, len(got))
	}
	if !strings.Contains(md, "T1") || !strings.Contains(md, "T3") {
		t.Fatalf("markdown=%q", md)
	}
	// Sequential deps after finalize.
	if len(got[1].DependsOn) != 1 || got[1].DependsOn[0] != 1 {
		t.Fatalf("deps=%v", got[1].DependsOn)
	}
}

func TestClearStickyCodingExecutionPlanOnSimpleTurn(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.setStickyCodingExecutionPlan(userID, "### T1: old\n### T2: plan")
	_, _, planned := h.resolveCodingWorkbenchTasks(userID, "fix typo", "D:/repo", stickyCodingWorkbenchMemory{TurnCount: 1, ExecutionPlan: "### T1: old"}, nil, nil)
	if planned {
		t.Fatal("simple should not plan")
	}
	if mem := h.getStickyCodingWorkbenchMemory(userID); mem.ExecutionPlan != "" {
		t.Fatalf("stale execution plan should clear: %q", mem.ExecutionPlan)
	}
}

func TestContinueResumesIncompleteCodingPlan(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	goal := "开发一个系统信息查看软件，c++版本"
	full := []*v2.TaskItem{
		{Index: 1, Title: "读取 OS 信息", Description: "用 uname 读取内核与发行版"},
		{Index: 2, Title: "解析 CLI", Description: "实现 section 参数"},
		{Index: 3, Title: "实现输出", Description: "按 OS CPU Memory Disk 输出"},
		{Index: 4, Title: "编写 main.cpp", Description: "覆盖 scaffold 并调用 sysinfo"},
		{Index: 5, Title: "验证构建", Description: "g++ 语法检查", DependsOn: []int{4}},
	}
	md := formatCodingWorkbenchPlanMarkdown(goal, full)
	mem := stickyCodingWorkbenchMemory{
		TurnCount:     1,
		SessionPlan:   goal,
		ExecutionPlan: md,
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "读取 OS 信息", Status: codingStepPassed},
			{Index: 2, Title: "解析 CLI", Status: codingStepPassed},
			{Index: 3, Title: "实现输出", Status: codingStepPassed},
			{Index: 4, Title: "编写 main.cpp", Status: codingStepPassed},
			{Index: 5, Title: "验证构建", Status: codingStepFailed, Summary: "insufficient credits"},
		},
	}
	tasks, plan, planned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续", "D:/repo", mem,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if !planned || plan == "" {
		t.Fatalf("continue should keep the plan, planned=%v plan=%q", planned, plan)
	}
	if len(tasks) != 1 || tasks[0].Index != 5 || tasks[0].Title != "验证构建" {
		t.Fatalf("should rerun only the failed step, got %#v", tasks)
	}
	if strings.Contains(tasks[0].Description, "继续") || !strings.Contains(tasks[0].Description, "g++") {
		t.Fatalf("resumed step lost its original brief: %q", tasks[0].Description)
	}
	if len(tasks[0].DependsOn) != 0 {
		t.Fatalf("passed dependency must not block the resumed step: %v", tasks[0].DependsOn)
	}
	stored := h.getStickyCodingWorkbenchMemory(userID)
	if !strings.Contains(stored.ExecutionPlan, "读取 OS 信息") || !strings.Contains(stored.ExecutionPlan, "验证构建") {
		t.Fatalf("stored plan was replaced: %q", stored.ExecutionPlan)
	}
	if len(stored.StepStatuses) != 5 {
		t.Fatalf("step checklist collapsed to %d", len(stored.StepStatuses))
	}
	if stored.StepStatuses[0].Status != codingStepPassed || stored.StepStatuses[4].Status != codingStepPending {
		t.Fatalf("passed steps must stay passed and the failed step reopens, got %+v", stored.StepStatuses)
	}
	outline, total := codingPlanOutlineForPrompt(stored, tasks)
	if total != 5 || len(outline) != 5 {
		t.Fatalf("prompt outline total=%d steps=%d", total, len(outline))
	}
	prompt := buildRemoteCodingPlanStepText(tasks[0], 5, total, true, codingPlanResumeGoal("继续", mem), outline, 1, goal, "", nil, nil)
	if !strings.Contains(prompt, "[Plan step T5/5]") || !strings.Contains(prompt, goal) || strings.Contains(prompt, "User request:\n继续") {
		t.Fatalf("resumed prompt should stay on T5 of the original plan:\n%s", prompt)
	}
	if !strings.Contains(prompt, "读取 OS 信息 (already done)") || strings.Contains(prompt, "验证构建 (already done)") {
		t.Fatalf("passed steps must be marked done and the current step must not:\n%s", prompt)
	}
}

func TestContinueAfterFinishedPlanStartsFresh(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.setStickyCodingExecutionPlan(userID, "### T1: done\n### T2: also done")
	h.setStickyCodingStepStatuses(userID, []codingWorkbenchStepStatus{
		{Index: 1, Title: "done", Status: codingStepPassed},
		{Index: 2, Title: "also done", Status: codingStepPassed},
	})
	mem := h.getStickyCodingWorkbenchMemory(userID)
	mem.TurnCount = 2
	if codingWorkbenchShouldResumeIncompletePlan("继续", mem) {
		t.Fatal("a finished plan has nothing to resume")
	}
	_, _, planned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续", "D:/repo", mem,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if planned {
		t.Fatal("finished plan must not be re-executed by a bare continue")
	}
	if got := h.getStickyCodingWorkbenchMemory(userID).ExecutionPlan; got != "" {
		t.Fatalf("finished plan should clear on a new turn: %q", got)
	}
}

func TestResumePromptDropsFinishedClaim(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{
		TurnCount:     2,
		SessionPlan:   "开发一个系统信息查看软件",
		ExecutionPlan: "### T1: 读取\n描述: uname\n### T2: 验证\n描述: g++",
		LastSummary:   "全部完成，系统信息工具已经可用",
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Status: codingStepPassed, Title: "读取"},
			{Index: 2, Status: codingStepFailed, Title: "验证"},
		},
	}
	mem.LastUserText = "继续"
	mem.RequirementRestatement = "在已有工作（系统信息查看）上继续你这次提出的改动，先对齐现有实现再动手，不扩大到未提到的功能。"
	prompt := codingPlanResumePromptMemory(mem)
	joined := strings.Join(prompt.prevOutputs(), "\n")
	if strings.Contains(joined, "全部完成") || strings.Contains(joined, "### T1") || strings.Contains(joined, "继续") {
		t.Fatalf("resume prompt replayed the finished claim, the full plan, or the continue cue:\n%s", joined)
	}
	if !strings.Contains(joined, "unfinished step") {
		t.Fatalf("stop note missing:\n%s", joined)
	}
	if codingPlanResumeGoal("继续", mem) != mem.SessionPlan {
		t.Fatal("goal must stay on the original memory")
	}
	if mem.ExecutionPlan == "" || !strings.Contains(mem.LastSummary, "全部完成") {
		t.Fatal("prompt copy must not clear the stored plan")
	}
	if !strings.Contains(mem.RequirementRestatement, "上继续你这次提出的改动") {
		t.Fatal("prompt copy must not clear the stored restatement")
	}
	dup := mem
	dup.LastUserText = dup.SessionPlan
	dup.RequirementRestatement = dup.SessionPlan
	dupJoined := strings.Join(codingPlanResumePromptMemory(dup).prevOutputs(), "\n")
	if strings.Count(dupJoined, dup.SessionPlan) != 1 {
		t.Fatalf("goal repeated in resume prompt:\n%s", dupJoined)
	}
}

func TestExecutionPlanPersistKeepsTheLastStep(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	var b strings.Builder
	for i := 1; i <= codingWorkbenchPlanMaxTasks; i++ {
		fmt.Fprintf(&b, "### T%d: step\n描述: %s\n\n", i, strings.Repeat("验", 320))
	}
	b.WriteString("TAIL-STEP-MARKER")
	md := b.String()
	if n := utf8.RuneCountInString(md); n <= 2000 {
		t.Fatalf("fixture should exceed the old 2000-rune cap, got %d", n)
	}
	h.persistCodingWorkbenchPlans(userID, md, "")
	got := h.getStickyCodingWorkbenchMemory(userID).ExecutionPlan
	if !strings.Contains(got, "TAIL-STEP-MARKER") {
		t.Fatalf("last step was truncated, stored runes=%d", utf8.RuneCountInString(got))
	}
}

func TestResumeRerunsScopeApprovalPause(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{
		PlanRunStarted: true,
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "已通过", Status: codingStepPassed},
			{Index: 2, Title: "等审批", Status: mcpStatusNeedsConfirmation, Summary: mcpApprovalWaitErrorText},
		},
	}
	tasks, ok := selectIncompleteCodingPlanTasks("继续", mem)
	if !ok || len(tasks) != 1 || tasks[0].Index != 2 {
		t.Fatalf("approval resume tasks=%#v ok=%v", tasks, ok)
	}
	if !codingPlanStepWasStarted(mcpStatusNeedsConfirmation) || !codingPlanStepNeedsResume(mcpStatusNeedsConfirmation) {
		t.Fatal("approval pause must stay started and resumable")
	}
	if codingPlanStepIsReviewHandoff(mem.StepStatuses[1]) {
		t.Fatal("scope approval must not be treated as a child-review handoff")
	}
}

func TestResumeIncludesSkippedTailWithoutTheBillingError(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 5, Title: "验证构建", Status: codingStepSkipped, Summary: "skipped: prior step failed"},
			{Index: 1, Title: "读取 OS 信息", Status: codingStepPassed},
			{Index: 4, Title: "编写 main.cpp", Status: codingStepFailed, Summary: "LLM call failed: insufficient credits"},
		},
	}
	tasks, ok := selectIncompleteCodingPlanTasks("继续", mem)
	if !ok || len(tasks) != 2 {
		t.Fatalf("tasks=%#v ok=%v", tasks, ok)
	}
	if tasks[0].Index != 4 || tasks[1].Index != 5 {
		t.Fatalf("resume order = %d then %d", tasks[0].Index, tasks[1].Index)
	}
	for _, task := range tasks {
		if strings.Contains(task.Description, "insufficient credits") || strings.Contains(task.Description, "skipped:") {
			t.Fatalf("failure note leaked into the step brief: %q", task.Description)
		}
	}
	_, total := codingPlanOutlineForPrompt(mem, tasks)
	if total != 3 {
		t.Fatalf("outline should keep the passed step, total=%d", total)
	}
	if got := codingPlanReportedStepTotal(true, len(tasks), total); got != 3 {
		t.Fatalf("reported total=%d, want the original checklist", got)
	}
	if got := codingPlanReportedStepTotal(false, 1, 5); got != 1 {
		t.Fatalf("a new single task must not inherit the old checklist length, got %d", got)
	}
}

func TestContinueCueDoesNotMatchANewRequest(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{
		ExecutionPlan: "### T1: a\n描述: a\n### T2: b\n描述: b\n",
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Status: codingStepPassed},
			{Index: 2, Status: codingStepFailed},
		},
	}
	if codingWorkbenchShouldResumeIncompletePlan("继续完善，加入图形界面", mem) {
		t.Fatal("a new feature request must not resume the old plan")
	}
	if !codingWorkbenchShouldResumeIncompletePlan("继续执行", mem) {
		t.Fatal("继续执行 should resume the unfinished plan")
	}
	if codingWorkbenchShouldResumeIncompletePlan("继续", stickyCodingWorkbenchMemory{
		ExecutionPlan: mem.ExecutionPlan,
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Status: codingStepPending},
			{Index: 2, Status: codingStepPending},
		},
	}) {
		t.Fatal("an unstarted approval must not be treated as a stopped run")
	}
}

func TestColloquialContinueResumesTheUnfinishedChecklist(t *testing.T) {
	// 2026-10-09: the user sent "继续呀" while the agent checklist was 0/5
	// and T1 was still running. Exact "继续" resumed. "继续呀" did not, so
	// the single-task path deleted those steps and the turn started over
	// at 需求理解.
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	mem := stickyCodingWorkbenchMemory{
		TurnCount:              18,
		SessionPlan:            "开发一个图形界面版的贪吃蛇",
		RequirementRestatement: "在已有工作（开发一个图形界面版的贪吃蛇）上继续你这次提出的改动，先对齐现有实现再动手，不扩大到未提到的功能。",
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "Add selectable food types", Status: codingStepRunning},
			{Index: 2, Title: "Draw a more snake-like body", Status: codingStepPending},
			{Index: 3, Title: "Refine the playfield", Status: codingStepPending},
			{Index: 4, Title: "Rebuild and run the self-test", Status: codingStepPending},
			{Index: 5, Title: "Leave unrelated features alone", Status: codingStepPending},
		},
	}
	for _, utter := range []string{"继续呀", "继续啊", "接着做", "继续执行呀", "那么继续一下", "continue please", "继续这个任务", "请继续这个任务", "繼續這個任務", "继续这个任务吧", "请继续一下这个任务呀", "continue this task please", acpProgrammingUserText("D:/repo", "继续呀")} {
		if !codingWorkbenchShouldResumeIncompletePlan(utter, mem) {
			t.Fatalf("%q should resume the unfinished checklist", utter)
		}
	}
	for _, utter := range []string{"继续完善，加入图形界面", "继续把食物改成星星", "那么把速度再降一半", "go online", "继续下载"} {
		if codingWorkbenchShouldResumeIncompletePlan(utter, mem) {
			t.Fatalf("%q must stay a new request", utter)
		}
	}
	// The paraphrase is already what the checklist UI has stored.
	h.updateStickyCodingWorkbenchMemory(userID, func(stored *stickyCodingWorkbenchMemory) {
		*stored = mem
	})
	tasks, _, planned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续呀", "D:/repo", mem,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if !planned || len(tasks) != 5 {
		t.Fatalf("planned=%v steps=%d", planned, len(tasks))
	}
	if tasks[0].Title != "Add selectable food types" || tasks[4].Title != "Leave unrelated features alone" {
		t.Fatalf("resumed titles = %q / %q", tasks[0].Title, tasks[4].Title)
	}
	stored := h.getStickyCodingWorkbenchMemory(userID)
	if len(stored.StepStatuses) != 5 {
		t.Fatalf("checklist collapsed to %d", len(stored.StepStatuses))
	}
	if stored.StepStatuses[0].Title != "Add selectable food types" || stored.StepStatuses[0].Status != codingStepPending {
		t.Fatalf("T1 was not kept and reopened: %+v", stored.StepStatuses[0])
	}
	if stored.StepStatuses[4].Status != codingStepPending {
		t.Fatalf("later steps were dropped: %+v", stored.StepStatuses)
	}
	if !strings.Contains(stored.ExecutionPlan, "Add selectable food types") || !strings.Contains(stored.ExecutionPlan, mem.SessionPlan) {
		t.Fatalf("resumed checklist was not recorded as the plan: %q", stored.ExecutionPlan)
	}
	if strings.Contains(stored.ExecutionPlan, "上继续你这次提出的改动") {
		t.Fatalf("generic continue paraphrase became the plan goal: %q", stored.ExecutionPlan)
	}
	if stored.RequirementRestatement != mem.SessionPlan {
		t.Fatalf("需求理解 stayed on the continue paraphrase: %q", stored.RequirementRestatement)
	}
	if !stored.PlanRunStarted {
		t.Fatal("reopen dropped the evidence that this checklist already ran")
	}
	// Reopen leaves every unfinished step pending. A second continue before
	// the runner marks one running is still this plan.
	again, _, againPlanned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续呀", "D:/repo", stored,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if !againPlanned || len(again) != 5 || again[0].Title != "Add selectable food types" {
		t.Fatalf("second continue dropped the reopened checklist: planned=%v tasks=%v", againPlanned, again)
	}
	if !stickyHasOrchestratedPlanSteps(stored) {
		t.Fatal("resumed checklist must be orchestrator-owned")
	}
	publishCodingAgentTodosToUI(h, userID, []codingAgentTodoItem{
		{ID: "1", Content: "需求理解", Status: codingAgentTodoInProgress},
	})
	after := h.getStickyCodingWorkbenchMemory(userID)
	if len(after.StepStatuses) != 5 || after.StepStatuses[0].Title != "Add selectable food types" {
		t.Fatalf("inner todo_write replaced the restored plan: %+v", after.StepStatuses)
	}
}

func TestResumeDoesNotOwnIdentityTokenChecklist(t *testing.T) {
	// A missing brief is stored as the todo id. Two such rows still resume,
	// but they are not an orchestrator plan: the next todo_write has to be
	// able to replace "1"/"2" with the real steps.
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	mem := stickyCodingWorkbenchMemory{
		SessionPlan: "开发一个图形界面版的贪吃蛇",
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "1", Status: codingStepRunning},
			{Index: 2, Title: "2", Status: codingStepPending},
		},
	}
	tasks, plan, planned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续呀", "D:/repo", mem,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if !planned || len(tasks) != 2 || plan != "" {
		t.Fatalf("planned=%v steps=%d plan=%q", planned, len(tasks), plan)
	}
	stored := h.getStickyCodingWorkbenchMemory(userID)
	if stored.ExecutionPlan != "" {
		t.Fatalf("id-only checklist was owned: %q", stored.ExecutionPlan)
	}
	if stickyHasOrchestratedPlanSteps(stored) {
		t.Fatal("id-only checklist must stay agent-owned")
	}
	if len(stored.StepStatuses) != 2 || stored.StepStatuses[0].Status != codingStepPending || stored.StepStatuses[0].Title != "1" {
		t.Fatalf("resume did not keep the id row: %+v", stored.StepStatuses)
	}
	publishCodingAgentTodosToUI(h, userID, []codingAgentTodoItem{
		{ID: "1", Content: "Add selectable food types", Status: codingAgentTodoInProgress},
		{ID: "2", Content: "Draw a more snake-like body", Status: codingAgentTodoPending},
	})
	after := h.getStickyCodingWorkbenchMemory(userID)
	if len(after.StepStatuses) != 2 || after.StepStatuses[0].Title != "Add selectable food types" {
		t.Fatalf("todo_write could not replace id titles: %+v", after.StepStatuses)
	}
	for _, mem := range []stickyCodingWorkbenchMemory{
		{StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "T1", Status: codingStepFailed},
			{Index: 2, Title: "T2", Status: codingStepPending},
		}},
		{StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "3", Status: codingStepRunning},
			{Index: 2, Title: "T9", Status: codingStepPending},
		}},
		{StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "Add selectable food types", Status: codingStepRunning},
			{Index: 2, Title: "2", Status: codingStepPending},
		}},
	} {
		if md := codingChecklistResumePlanMarkdown("继续呀", mem); md != "" {
			t.Fatalf("checklist without two real briefs was owned: %q", md)
		}
	}
}

func TestResumeDoesNotInventAPlanForOneStep(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	mem := stickyCodingWorkbenchMemory{
		StepStatuses: []codingWorkbenchStepStatus{
			{Index: 1, Title: "验证构建", Status: codingStepFailed},
		},
	}
	_, plan, planned := h.resolveCodingWorkbenchTasksWithDecision(
		userID, "继续呀", "D:/repo", mem,
		codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false},
		nil, nil,
	)
	if !planned || plan != "" {
		t.Fatalf("a one-step checklist stays a single task, planned=%v plan=%q", planned, plan)
	}
	if got := h.getStickyCodingWorkbenchMemory(userID).ExecutionPlan; got != "" {
		t.Fatalf("one-step resume invented a plan: %q", got)
	}
}

func TestFreshPendingPlanIsNotAStoppedRun(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.PlanRunStarted = true
		mem.ExecutionPlan = "### T1: old\n### T2: plan"
	})
	h.setStickyCodingStepStatuses(userID, []codingWorkbenchStepStatus{
		{Index: 1, Title: "explore", Status: codingStepPending},
		{Index: 2, Title: "implement", Status: codingStepPending},
	})
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.PlanRunStarted {
		t.Fatal("a newly seeded pending plan kept the previous run")
	}
	if codingWorkbenchShouldResumeIncompletePlan("继续", mem) {
		t.Fatal("an unstarted approval must not resume")
	}
}

func TestResumeUnderstandingDropsGenericContinue(t *testing.T) {
	generic := "在已有工作（系统信息查看）上继续你这次提出的改动，先对齐现有实现再动手，不扩大到未提到的功能。"
	text, replace := codingPlanResumeUnderstanding("继续呀", stickyCodingWorkbenchMemory{
		RequirementRestatement: generic,
		LastUserText:           "继续",
	})
	if !replace || text != "" {
		t.Fatalf("text=%q replace=%v", text, replace)
	}
	_, replace = codingPlanResumeUnderstanding("继续呀", stickyCodingWorkbenchMemory{
		RequirementRestatement: "改进画面，食物可以选择",
	})
	if replace {
		t.Fatal("a specific understanding must stay")
	}
}

func TestResumeGoalSkipsGenericContinueRestatement(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{
		RequirementRestatement: "在已有工作（系统信息查看）上继续你这次提出的改动，先对齐现有实现再动手，不扩大到未提到的功能。",
		LastUserText:           "改进画面，食物可以选择",
	}
	if got := codingPlanResumeGoal("继续呀", mem); got != mem.LastUserText {
		t.Fatalf("goal=%q", got)
	}
}

func TestFinalizeRejectsForwardDepends(t *testing.T) {
	tasks := finalizeCodingWorkbenchTasks([]*v2.TaskItem{
		{Title: "a", Description: "a", DependsOn: []int{2}}, // forward dep invalid
		{Title: "b", Description: "b", DependsOn: []int{1}},
	}, "req")
	if len(tasks[0].DependsOn) != 0 {
		t.Fatalf("T1 should not depend on later step: %v", tasks[0].DependsOn)
	}
	if len(tasks[1].DependsOn) != 1 || tasks[1].DependsOn[0] != 1 {
		t.Fatalf("T2 deps=%v", tasks[1].DependsOn)
	}
}

func TestSetStickyCodingExecutionPlanVisibleInPrevOutputs(t *testing.T) {
	h := &IMMessageHandler{}
	userID := stickyTestUserID(t)
	h.setStickyCodingExecutionPlan(userID, "### T1: a\n### T2: b")
	mem := h.getStickyCodingWorkbenchMemory(userID)
	joined := strings.Join(mem.prevOutputs(), "\n")
	if !strings.Contains(joined, "execution plan") && !strings.Contains(joined, "T1") {
		// prevOutputs only includes ExecutionPlan when non-empty
		if mem.ExecutionPlan == "" {
			t.Fatal("execution plan not stored")
		}
	}
	if !strings.Contains(strings.Join(mem.prevOutputs(), "\n"), "T1") {
		// Force TurnCount so prevOutputs is non-empty path... ExecutionPlan is always appended if set
		t.Fatalf("prevOutputs missing plan: %q mem=%+v", joined, mem)
	}
}

func TestFormatCodingAgentResultParagraphRendersStructuredFileChangeTable(t *testing.T) {
	paragraph := formatCodingAgentResultParagraph(v2.TaskRunResult{
		Status:        v2.TaskPassed,
		Summary:       "已完成视觉优化。",
		FilesCreated:  []string{"new.js"},
		FilesModified: []string{"render.cpp"},
		FileChanges: []v2.TaskFileChange{
			{Path: "new.js", Created: true, Added: 40, Removed: 0, HasCounts: true},
			{Path: "render.cpp", Added: 24, Removed: 5, HasCounts: true},
		},
	})
	for _, want := range []string{
		"## 文件改动（2 个文件）",
		"| `new.js` | 新建 | 40 | 0 |",
		"| `render.cpp` | 修改 | 24 | 5 |",
	} {
		if !strings.Contains(paragraph, want) {
			t.Fatalf("final paragraph missing structured file table fragment %q:\n%s", want, paragraph)
		}
	}
}
