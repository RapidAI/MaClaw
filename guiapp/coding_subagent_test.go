package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/security"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestCodingSubAgentStartFailuresReturnCompleteResult(t *testing.T) {
	var nilAgent *CodingSubAgent
	result := nilAgent.ExecuteTask(&TaskItem{Index: 1, Title: "Task"}, "", "", nil)
	if result.Status != TaskExecFailed || result.Error == "" || !strings.Contains(result.Summary, "任务运行错误") || result.QualityStatus != codingSubAgentQualityFailed || result.QualityIssueCount != 1 {
		t.Fatalf("nil subagent should return complete failed result, got %#v", result)
	}
	if strings.Contains(result.Summary, "## 质量审计") || result.QualityStatus != codingSubAgentQualityFailed || !strings.Contains(result.QualitySummary, "coding subagent is nil") {
		t.Fatalf("nil subagent should keep audit off user summary, got %#v", result)
	}

	result = (&CodingSubAgent{}).ExecuteTask(nil, "", "", nil)
	if result.Status != TaskExecFailed || !strings.Contains(result.Error, "task is nil") || !strings.Contains(result.Summary, result.Error) || result.QualityStatus != codingSubAgentQualityFailed {
		t.Fatalf("nil task should return complete failed result, got %#v", result)
	}
	if strings.Contains(result.Summary, "## 质量审计") || result.QualityStatus != codingSubAgentQualityFailed || !strings.Contains(result.QualitySummary, "task is nil") {
		t.Fatalf("nil task should keep audit off user summary, got %#v", result)
	}
}

func TestCodingSubAgentCodeSessionIDUsesLoopContext(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{loopCtx: &LoopContext{codeSessionID: "preview-session-42"}},
	}
	if got := cb.codeSessionID(); got != "preview-session-42" {
		t.Fatalf("codeSessionID = %q, want active loop session", got)
	}

	if got := (&codingSubAgentCallbacks{}).codeSessionID(); got != "subagent-workflow" {
		t.Fatalf("codeSessionID fallback = %q, want subagent-workflow", got)
	}
}

func TestBuildCodingSubAgentSystemPrompt_Minimal(t *testing.T) {
	task := &TaskItem{
		Index:       1,
		Title:       "实现 Player 类",
		Description: "实现玩家角色的移动和跳跃逻辑",
		Files:       []string{"src/player.h", "src/player.cpp"},
		AcceptanceCriteria: []string{
			"玩家可以左右移动",
			"玩家可以跳跃",
		},
	}

	prompt := buildCodingSubAgentSystemPrompt(task, "D:\\workprj\\morio", "", "", nil)

	// Should contain coding rules.
	if !strings.Contains(prompt, "编码执行器") {
		t.Error("prompt should contain coding executor role")
	}
	// Should contain project path.
	if !strings.Contains(prompt, "D:\\workprj\\morio") {
		t.Error("prompt should contain project path")
	}
	// Should contain platform info.
	if !strings.Contains(prompt, "平台:") {
		t.Error("prompt should contain platform info")
	}
	// Should contain edit_file/edit_lines strategy.
	if !strings.Contains(prompt, "edit_file") || !strings.Contains(prompt, "edit_lines") {
		t.Error("prompt should contain edit_file/edit_lines strategy")
	}
	if !strings.Contains(prompt, "codegraph explore") || !strings.Contains(prompt, "codegraph node") || !strings.Contains(prompt, ".codegraph/") || !strings.Contains(prompt, "npm install -g @colbymchenry/codegraph") {
		t.Error("prompt should prefer CodeGraph, install it when missing, and fall back when that fails")
	}
	if strings.Contains(prompt, "如果项目根目录存在 .codegraph/") {
		t.Error("prompt must call code_navigation even when the index directory is not already present")
	}
	if !strings.Contains(prompt, "不要删除它") {
		t.Error("prompt should keep the codegraph index out of the task diff")
	}
	if !strings.Contains(prompt, "ripgrep") || !strings.Contains(prompt, "Glob") {
		t.Error("prompt should keep Glob/ripgrep fallback before reading/editing")
	}
	if !strings.Contains(prompt, "git_diff") {
		t.Error("prompt should require git_diff self-check")
	}
	if !strings.Contains(prompt, "验证优先流程") || !strings.Contains(prompt, "test/build/lint/typecheck") {
		t.Error("prompt should prefer focused verification over mandatory report writing")
	}
	if !strings.Contains(prompt, "编译/链接失败必须在本回合") {
		t.Error("prompt should require in-turn compile/link recovery instead of stopping incomplete")
	}
	if strings.Contains(prompt, "每个任务必须执行") || strings.Contains(prompt, "将测试用例和测试结果写入") {
		t.Error("prompt should not require every task to write TEST_REPORT.md")
	}
	if !strings.Contains(prompt, "Single-task contract") || !strings.Contains(prompt, "Avoid broad refactors") {
		t.Error("prompt should contain explicit single-task scope contract")
	}
	if !strings.Contains(prompt, "Quality audit gates") || !strings.Contains(prompt, "hard gates") || !strings.Contains(prompt, "explore before existing-file edits") {
		t.Error("prompt should describe enforced quality hard gates")
	}
	if !strings.Contains(prompt, "no-change tasks") || !strings.Contains(prompt, "project-context evidence for new files") {
		t.Error("prompt should describe no-change and created-file evidence requirements")
	}
	if !strings.Contains(prompt, "## Final answer") || !strings.Contains(prompt, "not a fixed template") || !strings.Contains(prompt, "修复的问题") || !strings.Contains(prompt, "优化") || !strings.Contains(prompt, "Do not use internal audit headings") {
		t.Error("prompt should describe the adaptive structured final-answer contract")
	}
	if !strings.Contains(prompt, "Do not invent EXPLORED / PASS / FAILED banners") || !strings.Contains(prompt, "no tests found") || !strings.Contains(prompt, "0 tests") {
		t.Error("prompt should prevent unsupported verification claims and empty-success verification")
	}
	if !strings.Contains(prompt, "fresh after the final edit") || !strings.Contains(prompt, "real execution output") {
		t.Error("prompt should require fresh verification with non-empty execution evidence")
	}
	if !strings.Contains(prompt, "(无输出)") || !strings.Contains(prompt, "no tests collected") || !strings.Contains(prompt, "[no test files]") || !strings.Contains(prompt, "list/help/collect-only/dry-run") {
		t.Error("prompt should enumerate weak verification outputs that do not count")
	}
	if !strings.Contains(prompt, "Tool-call JSON reliability") || !strings.Contains(prompt, "split it into chunks") || !strings.Contains(prompt, `mode="append"`) {
		t.Error("prompt should instruct subagent to keep tool-call JSON valid and split large write_file content")
	}
	if !strings.Contains(prompt, "edit_file and edit_lines have no content-length limit") || !strings.Contains(prompt, "one complete JSON object") {
		t.Error("prompt should tell the subagent an edit is one complete call")
	}
	if !strings.Contains(prompt, "tool error text as authoritative recovery guidance") || !strings.Contains(prompt, "do not repeat an identical failed tool call or command") || !strings.Contains(prompt, "change the approach before retrying") {
		t.Error("prompt should instruct subagent to recover from tool errors instead of repeating failed calls")
	}
	if !strings.Contains(prompt, "unrelated pre-existing errors") || !strings.Contains(prompt, "exact blocker") {
		t.Error("prompt should instruct the agent to report unrelated verification blockers precisely")
	}
	if !strings.Contains(prompt, "compiler names a file this task did not originally change") || !strings.Contains(prompt, "Do not stop by saying the file belongs to someone else") || !strings.Contains(prompt, "别人的文件") {
		t.Error("prompt should require a minimal fix for compile errors outside the original edit set")
	}
	if !strings.Contains(prompt, hostCompileRepairMarker) || !strings.Contains(prompt, "do not run the verification command") || !strings.Contains(prompt, "宿主会重跑") {
		t.Error("prompt should leave host compile-repair verification to the step gate")
	}
	if !strings.Contains(prompt, "禁止用 write_file 重写已有文件") {
		t.Error("prompt should contain write_file prohibition for existing files")
	}
	if !strings.Contains(prompt, "项目路径内") || !strings.Contains(prompt, "不要读取项目外文件") {
		t.Error("prompt should describe project read/search boundary")
	}
	if !strings.Contains(prompt, "git reset --hard") || !strings.Contains(prompt, "Remove-Item -Recurse") {
		t.Error("prompt should describe dangerous command guardrails")
	}
	if !strings.Contains(prompt, "禁止擅自执行破坏性删除") || !strings.Contains(prompt, "禁止只回复文字拒绝而不调用工具") || !strings.Contains(prompt, "完全控制") {
		t.Error("prompt should send explicit workspace wipes through bash so the host can prompt or honor Full Control")
	}
	if !strings.Contains(prompt, "Do not refuse in prose without a tool call") || !strings.Contains(prompt, "honor Full Control") {
		t.Error("prompt should describe host approval for user-requested destructive commands")
	}
	if !strings.Contains(prompt, "Git commands that rewrite") || !strings.Contains(prompt, "merge") || !strings.Contains(prompt, "apply") || !strings.Contains(prompt, "cherry-pick") || !strings.Contains(prompt, "update-index") || !strings.Contains(prompt, "Remove-Item -Recurse/-r/-rf") {
		t.Error("prompt should describe expanded command guardrails")
	}
	if !strings.Contains(prompt, "shell helpers") || !strings.Contains(prompt, "Set-Content") || !strings.Contains(prompt, "Node fs") || !strings.Contains(prompt, "Python open") || !strings.Contains(prompt, "Path write/touch/rename/remove") {
		t.Error("prompt should describe shell file mutation guardrails")
	}
	if !strings.Contains(prompt, "working_dir 必须在项目路径内") {
		t.Error("prompt should describe bash working directory boundary")
	}
	if !strings.Contains(prompt, "timeout/gtimeout") || !strings.Contains(prompt, "cmd /c") || !strings.Contains(prompt, "powershell -Command") || !strings.Contains(prompt, "bash -lc") {
		t.Error("prompt should identify safe verification wrappers")
	}
	if !strings.Contains(prompt, "|| true") || !strings.Contains(prompt, "pipes") || !strings.Contains(prompt, "output redirection") || !strings.Contains(prompt, "--fix/--write") || !strings.Contains(prompt, "chained post-verification commands") {
		t.Error("prompt should identify shell forms that make verification non-auditable")
	}
	// Should NOT contain IM rules, memory, browser, SSH, etc.
	for _, noise := range []string{"飞书", "微信", "QQ", "Browser:", "SSH", "memory", "screenshot", "IM 通道"} {
		if strings.Contains(prompt, noise) {
			t.Errorf("prompt should NOT contain non-coding noise: %q", noise)
		}
	}
}

func TestBuildFullCodingEnvironmentPromptPreamble(t *testing.T) {
	preamble := buildFullCodingEnvironmentPromptPreamble()
	if !strings.Contains(preamble, "全功能编程环境") {
		t.Fatal("preamble should declare full coding environment")
	}
	if strings.Contains(preamble, "manage_skill") || strings.Contains(preamble, "call_mcp_tool") {
		t.Fatal("preamble must not advertise legacy Skill/MCP gateways")
	}
	if !strings.Contains(preamble, "受管扩展函数") || !strings.Contains(preamble, "受限别名") {
		t.Fatal("preamble should explain that only request-listed managed extensions are callable")
	}
	if !strings.Contains(preamble, "web_search") || !strings.Contains(preamble, "web_fetch") || !strings.Contains(preamble, "ssh") {
		t.Fatal("preamble should mention ssh and web research tools")
	}
	if !strings.Contains(preamble, "多轮") {
		t.Fatal("preamble should mention multi-turn continuation")
	}
	if !strings.Contains(preamble, "Claude Code") && !strings.Contains(preamble, "Codex") {
		t.Fatal("preamble should state Claude Code / Codex alignment intent")
	}
}

func TestBuildCodingFullEnvExtraToolDefinitions(t *testing.T) {
	defs := buildCodingFullEnvExtraToolDefinitions()
	names := map[string]bool{}
	for _, d := range defs {
		fn, _ := d["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	for _, want := range []string{"web_search", "web_fetch", "current_datetime"} {
		if !names[want] {
			t.Fatalf("missing full-env tool %q in %#v", want, names)
		}
	}
}

func TestCodingSubAgentFullEnvIncludesExtraToolsInBuildTools(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true},
		task:     &TaskItem{Index: 1, Title: "Add feature", Description: "implement"},
	}
	tools := cb.BuildTools("implement feature")
	names := map[string]bool{}
	for _, d := range tools {
		fn, _ := d["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
	}
	for _, want := range []string{"ssh", "web_search", "web_fetch", "current_datetime", "read_file", "bash", codingSubAgentSpawnToolName} {
		if !names[want] {
			t.Fatalf("full-env BuildTools missing %q; got %#v", want, names)
		}
	}
}

func TestLocalProgrammingAgentInjectsSSHAndWebTools(t *testing.T) {
	cb := correlatedLocalCodingCallbacksForTest(t, true)
	names := codingSubAgentToolDefinitionNamesForTest(cb.BuildToolsForModelRequest("implement", 0))
	for _, want := range []string{"ssh", "web_search", "web_fetch"} {
		if !containsStringForTest(names, want) {
			t.Fatalf("local programming agent omitted %s: %v", want, names)
		}
	}

	explorer := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true, nestDepth: 1, role: codingRoleExplorer},
		task:     &TaskItem{Title: "explore", Description: "map the repo"},
	}
	explorerNames := codingSubAgentToolDefinitionNamesForTest(explorer.BuildTools("map"))
	if containsStringForTest(explorerNames, "ssh") {
		t.Fatalf("explorer must not receive ssh: %v", explorerNames)
	}
	if !containsStringForTest(explorerNames, "web_search") || !containsStringForTest(explorerNames, "web_fetch") {
		t.Fatalf("explorer must keep web research tools: %v", explorerNames)
	}

	missing := cb.ExecuteTool("ssh", `{"host":"example"}`)
	if !strings.Contains(missing, "action") {
		t.Fatalf("ssh without action = %q", missing)
	}
	blocked := cb.executeToolWithOutcome("ssh", `{"action":"exec","command":"rm -rf /","session_id":"s"}`)
	if blocked.Outcome != codingToolOutcomeBlocked || strings.Contains(blocked.Text, "host handler missing") {
		t.Fatalf("destructive ssh exec must be blocked before the host handler: %#v", blocked)
	}
	for _, command := range []string{"ls -la /var", "mkdir -p /tmp/build"} {
		payload, err := json.Marshal(map[string]string{"action": "exec", "session_id": "s", "command": command})
		if err != nil {
			t.Fatal(err)
		}
		got := cb.executeToolWithOutcome("ssh", string(payload))
		if got.Outcome == codingToolOutcomeBlocked || !strings.Contains(got.Text, "host handler missing") {
			t.Fatalf("remote command %q must reach the host SSH client: %#v", command, got)
		}
	}
	rewritten := cb.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s","command":"git reset --hard"}`)
	if rewritten.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("remote git rewrite must stay high-risk: %#v", rewritten)
	}
	for _, command := range []string{
		"sudo rm -rf /",
		"sudo -u root git reset --hard",
		"doas find . -delete",
		"/bin/rm -rf /",
		"/usr/bin/git reset --hard",
		`bash -lc "rm -rf /"`,
		"command rm -rf /tmp/build",
		"busybox rm -rf /",
	} {
		payload, err := json.Marshal(map[string]string{"action": "exec", "session_id": "s", "command": command})
		if err != nil {
			t.Fatal(err)
		}
		got := cb.executeToolWithOutcome("ssh", string(payload))
		if got.Outcome != codingToolOutcomeBlocked || strings.Contains(got.Text, "host handler missing") {
			t.Fatalf("privileged remote command %q must be blocked: %#v", command, got)
		}
	}
	for _, command := range []string{"sudo git status", `bash -lc "ls -la /var"`, "/usr/bin/git status"} {
		payload, err := json.Marshal(map[string]string{"action": "exec", "session_id": "s", "command": command})
		if err != nil {
			t.Fatal(err)
		}
		got := cb.executeToolWithOutcome("ssh", string(payload))
		if got.Outcome == codingToolOutcomeBlocked || !strings.Contains(got.Text, "host handler missing") {
			t.Fatalf("remote command %q must reach the host SSH client: %#v", command, got)
		}
	}
	if got := codingToolEventCommand("ssh", `{"action":"connect","initial_command":"uname -a"}`); got != "uname -a" {
		t.Fatalf("ssh connect progress command = %q", got)
	}
	initial := cb.executeToolWithOutcome("ssh", `{"action":"connect","host":"h","user":"u","initial_command":"rm -rf /"}`)
	if initial.Outcome != codingToolOutcomeBlocked || strings.Contains(initial.Text, "host handler missing") {
		t.Fatalf("destructive ssh initial_command must be blocked: %#v", initial)
	}
	outside := filepath.Join(filepath.Dir(cb.subagent.projectPath), "outside.txt")
	uploadArgs, err := json.Marshal(map[string]string{"action": "upload", "session_id": "s", "local_path": outside, "remote_path": "/tmp/outside.txt"})
	if err != nil {
		t.Fatal(err)
	}
	upload := cb.executeToolWithOutcome("ssh", string(uploadArgs))
	if upload.Outcome != codingToolOutcomeBlocked || strings.Contains(upload.Text, "host handler missing") {
		t.Fatalf("ssh upload outside the project must be blocked: %#v", upload)
	}
	relative := cb.executeToolWithOutcome("ssh", `{"action":"upload","session_id":"s","local_path":"inside.txt","remote_path":"/tmp/inside.txt"}`)
	if relative.Outcome == codingToolOutcomeBlocked || !strings.Contains(relative.Text, "host handler missing") {
		t.Fatalf("project-relative ssh upload must reach the host client: %#v", relative)
	}
	escape := cb.executeToolWithOutcome("ssh", `{"action":"download","session_id":"s","local_path":"../outside.txt","remote_path":"/tmp/outside.txt"}`)
	if escape.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("ssh path escape must be blocked: %#v", escape)
	}
	homePath := cb.executeToolWithOutcome("ssh", `{"action":"upload","session_id":"s","local_path":"~/outside.txt","remote_path":"/tmp/outside.txt"}`)
	if homePath.Outcome != codingToolOutcomeBlocked || strings.Contains(homePath.Text, "host handler missing") {
		t.Fatalf("ssh upload from home must be blocked: %#v", homePath)
	}
	unavailable := cb.executeToolWithOutcome("ssh", `{"action":"list"}`)
	if unavailable.Outcome != codingToolOutcomeFailed || !strings.Contains(unavailable.Text, "host handler missing") {
		t.Fatalf("ssh list without a host handler = %#v", unavailable)
	}
	for _, success := range []string{
		"SSH 连接成功\n会话 ID: s",
		"连接已断开并自动重连\n[s] 状态: running\n$ true\nok",
		"当前无活跃 SSH 会话",
		"上传完成: a -> b",
		"sudo 已就绪（NOPASSWD 或已有 token）",
		"sudo token 获取成功（有效期约 15 分钟）",
		"wait_task reached terminal status \"completed\" after 1 check(s).",
		"[completed] task t1\nstatus: completed",
		"[running] task t1\nstatus: running",
	} {
		if codingSSHResultLooksFailed(success) {
			t.Fatalf("ssh success classified as failure: %q", success)
		}
	}
	for _, failure := range []string{
		"",
		"错误: exec 需要 session_id 和 command 参数",
		"SSH 连接失败: denied",
		"连接已断开并自动重连\n发送命令失败: closed",
		"上传失败: denied",
		"wait_task timed out after 5s; task is still active.",
		"ssh failed: runtime owner is missing",
		"SSH 会话不存在",
		"sudo 密码验证失败，请检查密码是否正确",
		"无法获取 sudo token：SSH 连接使用密钥认证，未存储密码。请配置 NOPASSWD 或使用密码认证",
		"error: no SSH background task manager",
		"error: wait_task requires task_id",
		"wait_task reached terminal status \"failed\" after 2 check(s).",
		"wait_task reached terminal status \"killed\" after 1 check(s).",
		"[failed] task t1\nstatus: failed\nexit_code: 1",
		"[killed] task t1\nstatus: killed",
	} {
		if !codingSSHResultLooksFailed(failure) {
			t.Fatalf("ssh failure classified as success: %q", failure)
		}
	}
}

func TestCodingSubAgentOperationalTaskUsesFocusedNonMutatingTools(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true},
		task:     &TaskItem{Index: 1, Title: "Run the app", Description: "run the app", RequestKind: codingRequestOperational},
	}
	names := codingSubAgentToolDefinitionNamesForTest(cb.BuildTools("run the app"))
	// bash is offered on an operational surface, and the bash guard rejects
	// raw ssh/scp by redirecting to the builtin ssh tool. The builtin ssh
	// tool must therefore accompany bash here; excluding it left the model
	// with a redirect whose target did not exist.
	for _, want := range []string{"bash", "ssh", "read_file", "Glob", "ripgrep", codeNavigationToolName, codeSearchToolName} {
		if !containsStringForTest(names, want) {
			t.Fatalf("operational BuildTools missing %q; got %#v", want, names)
		}
	}
	for _, forbidden := range []string{"ssh_bash", "ssh_write_file", "web_search", "web_fetch", "write_file", "edit_file", "edit_lines", codingSubAgentSpawnToolName, codingAgentTodoToolName, "manage_skill", "call_mcp_tool"} {
		if containsStringForTest(names, forbidden) {
			t.Fatalf("operational BuildTools exposed %q; got %#v", forbidden, names)
		}
	}
	if codingTaskShouldEnableSourcePreview(cb.task) {
		t.Fatal("operational task must not open the source preview")
	}
}

func TestCodingSubAgentCommandSurfacesPairBashWithBuiltinSSH(t *testing.T) {
	// The bash guard rejects raw ssh/scp with a redirect to the builtin ssh
	// tool. Any full-environment local posture that offers bash must offer
	// that redirect target too; otherwise the guard dead-ends the model.
	for _, kind := range []codingRequestKind{codingRequestImplementation, codingRequestOperational, codingRequestInquiry} {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true},
			task:     &TaskItem{Index: 1, Title: "task", Description: "work", RequestKind: kind},
		}
		names := codingSubAgentToolDefinitionNamesForTest(cb.BuildTools("work"))
		if !containsStringForTest(names, "bash") || !containsStringForTest(names, "ssh") {
			t.Fatalf("kind=%s surface must pair bash with builtin ssh; got %#v", kind, names)
		}
		if !isCodingOperationalTool("ssh") || !isCodingInquiryTool("ssh") {
			t.Fatalf("kind=%s guard predicates must admit builtin ssh", kind)
		}
	}
	goal := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true},
		task:     &TaskItem{Index: 1, Title: "plan", Description: "plan work"},
		reqCtx:   "[系统续接][plan]",
	}
	goalNames := codingSubAgentToolDefinitionNamesForTest(goal.BuildTools("plan"))
	if containsStringForTest(goalNames, "ssh") {
		t.Fatalf("goal plan must not gain ssh: %#v", goalNames)
	}

	inquiry := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true},
		task:     &TaskItem{Index: 1, Title: "inspect remote host", Description: "answer read-only", RequestKind: codingRequestInquiry},
	}
	upload := inquiry.executeToolWithOutcome("ssh", `{"action":"upload","session_id":"s","local_path":"inside.txt","remote_path":"/tmp/inside.txt"}`)
	if upload.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("inquiry ssh upload must be blocked: %#v", upload)
	}
	writeCmd := inquiry.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s","command":"rm -rf /tmp/x"}`)
	if writeCmd.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("inquiry ssh mutating command must be blocked: %#v", writeCmd)
	}
	readCmd := inquiry.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s","command":"uname -m"}`)
	if readCmd.Outcome == codingToolOutcomeBlocked || !strings.Contains(readCmd.Text, "host handler missing") {
		t.Fatalf("inquiry ssh read-only command must reach the host client: %#v", readCmd)
	}
	if gated := inquiry.ExecuteToolStructured("ssh", `{"action":"exec","session_id":"s","command":"uname -m"}`); strings.Contains(gated.Result, "unavailable for a read-only repository inquiry") {
		t.Fatalf("inquiry execution gate must admit the builtin ssh tool: %#v", gated)
	}

	opWithSSH := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 1, Title: "run", RequestKind: codingRequestOperational}, t.TempDir(), "", "", nil, codingSystemPromptOptions{hostSSH: true})
	if !strings.Contains(opWithSSH, "内置 ssh 工具") {
		t.Fatalf("operational prompt with host ssh must mention the builtin ssh tool")
	}
	opLean := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 1, Title: "run", RequestKind: codingRequestOperational}, t.TempDir(), "", "", nil)
	if strings.Contains(opLean, "内置 ssh 工具") {
		t.Fatalf("operational prompt without host ssh must not name an uncallable tool")
	}
}

func TestCodingHostSSHClientMatchesRenderedSurfaceAndGuards(t *testing.T) {
	// The real correlated request surface (not just BuildTools) must carry
	// the builtin ssh tool on operational and inquiry postures.
	for _, kind := range []codingRequestKind{codingRequestOperational, codingRequestInquiry} {
		cb := correlatedLocalCodingCallbacksForTest(t, true)
		cb.task.RequestKind = kind
		names := codingSubAgentToolDefinitionNamesForTest(cb.BuildToolsForModelRequest("work", 0))
		if !containsStringForTest(names, "bash") || !containsStringForTest(names, "ssh") {
			t.Fatalf("model request surface kind=%s must pair bash with builtin ssh; got %#v", kind, names)
		}
		if kind == codingRequestOperational {
			prompt := cb.BuildSystemPrompt("run on remote hosts", true)
			if !strings.Contains(prompt, "内置 ssh 工具") {
				t.Fatalf("operational correlated prompt must mention the builtin ssh tool: %.400q", prompt)
			}
		}
	}

	// A surface without the builtin ssh tool must not redirect raw ssh to it.
	lean := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "fix", Description: "lean", RequestKind: codingRequestImplementation},
	}
	if lean.hostSSHClientOffered() {
		t.Fatal("lean coding surface must not claim the builtin ssh tool is offered")
	}
	if msg := lean.guardCodingShellCommand("ssh root@example.com uptime", "."); msg == "" || strings.Contains(msg, "Use the builtin ssh tool directly") {
		t.Fatalf("lean surface raw ssh rejection must not advertise an absent tool: %q", msg)
	}
	reviewer := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true, nestDepth: 1, role: codingRoleReviewer},
		task:     &TaskItem{Index: 1, Title: "review", Description: "review"},
	}
	reviewerNames := codingSubAgentToolDefinitionNamesForTest(reviewer.BuildTools("review"))
	if !containsStringForTest(reviewerNames, "bash") || containsStringForTest(reviewerNames, "ssh") {
		t.Fatalf("reviewer surface must keep bash and omit ssh; got %#v", reviewerNames)
	}
	if msg := reviewer.guardCodingShellCommand("ssh root@example.com uptime", "."); msg == "" || strings.Contains(msg, "Use the builtin ssh tool directly") {
		t.Fatalf("reviewer raw ssh rejection must not advertise an absent tool: %q", msg)
	}

	// Operational turns keep the run/build contract on ssh: ordinary remote
	// commands pass, source/workspace mutations stay blocked without an
	// approval channel, and download cannot silently write into the project.
	operational := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir(), fullEnvironment: true},
		task:     &TaskItem{Index: 1, Title: "run on remote", Description: "run the sdk on each platform", RequestKind: codingRequestOperational},
	}
	run := operational.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s","command":"uname -m"}`)
	if run.Outcome == codingToolOutcomeBlocked || !strings.Contains(run.Text, "host handler missing") {
		t.Fatalf("operational ssh ordinary command must reach the host client: %#v", run)
	}
	if gated := operational.ExecuteToolStructured("ssh", `{"action":"exec","session_id":"s","command":"uname -m"}`); strings.Contains(gated.Result, "unavailable for a run/build/demo request") {
		t.Fatalf("operational execution gate must admit the builtin ssh tool: %#v", gated)
	}
	probe := operational.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s","command":"gcc --version | head -1"}`)
	if probe.Outcome == codingToolOutcomeBlocked || !strings.Contains(probe.Text, "host handler missing") {
		t.Fatalf("operational ssh build probe must reach the host client: %#v", probe)
	}
	mutate := operational.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s","command":"rm -rf /tmp/x"}`)
	if mutate.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("operational ssh mutating command must be blocked without approval: %#v", mutate)
	}
	download := operational.executeToolWithOutcome("ssh", `{"action":"download","session_id":"s","local_path":"inside.txt","remote_path":"/tmp/out.txt"}`)
	if download.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("operational ssh download into the project must require approval: %#v", download)
	}
}

func TestCodingSubAgentLeanTaskWordingCannotMaterializeResearchTools(t *testing.T) {
	plain := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Title: "fix request failure", Description: "request returns the wrong result"},
	}
	versionSensitive := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task: &TaskItem{Title: "fix unknown vendor SDK error after upgrade",
			Description: "third-party API compatibility failure in version 4.2"},
	}
	plainNames := codingSubAgentToolDefinitionNamesForTest(plain.BuildTools("fix"))
	versionSensitiveNames := codingSubAgentToolDefinitionNamesForTest(versionSensitive.BuildTools("fix"))
	if strings.Join(plainNames, "\n") != strings.Join(versionSensitiveNames, "\n") {
		t.Fatalf("task wording changed lean static surface: plain=%v version_sensitive=%v", plainNames, versionSensitiveNames)
	}
	for _, forbidden := range []string{"ssh", "web_search", "web_fetch", "download_file"} {
		if containsStringForTest(versionSensitiveNames, forbidden) {
			t.Fatalf("lean task wording must not materialize %q: %v", forbidden, versionSensitiveNames)
		}
	}
}

func TestCodingSubAgentBuildToolsReplacesStaticSurfaceForCurrentPosture(t *testing.T) {
	task := &TaskItem{Index: 1, Title: "Inspect implementation", Description: "inspect code"}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     task,
	}
	implementation := codingSubAgentToolDefinitionNamesForTest(cb.BuildTools("inspect"))
	if !containsStringForTest(implementation, "write_file") {
		t.Fatalf("implementation fixture must start with a write tool: %v", implementation)
	}

	// The host posture is normally frozen before the loop starts. This test
	// deliberately changes it between requests to prove a previous rendered
	// static definition list cannot act as the next request's authority.
	task.RequestKind = codingRequestInquiry
	inquiry := codingSubAgentToolDefinitionNamesForTest(cb.BuildToolsForModelRequest("inspect", 1))
	if containsStringForTest(inquiry, "write_file") || containsStringForTest(inquiry, "edit_file") {
		t.Fatalf("request surface retained prior posture's write tools: implementation=%v inquiry=%v", implementation, inquiry)
	}
	for _, want := range []string{"read_file", "list_directory"} {
		if !containsStringForTest(inquiry, want) {
			t.Fatalf("current inquiry posture lost %q: %v", want, inquiry)
		}
	}
}

func TestRearmStickyLocalCodingEnvironment(t *testing.T) {
	h := &IMMessageHandler{}
	userID := "desktop-user:D:/tasks/x"
	projectPath := "D:/repo/app"
	wantPath := normalizeProjectSessionPath(projectPath)
	h.rearmStickyLocalCodingEnvironment(userID, projectPath)
	if !h.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("expected sticky local coding session to be pending")
	}
	raw, ok := h.pendingTemplateCodingProjectPath.Load(userID)
	if !ok || raw.(string) != wantPath {
		t.Fatalf("sticky project path = %#v want %q", raw, wantPath)
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.Kind != "local" || normalizeProjectSessionPath(mem.ProjectPath) != wantPath {
		t.Fatalf("sticky mem = %+v want path %q", mem, wantPath)
	}
	// Second re-arm with slash/case variants should not panic and stay normalized.
	h.rearmStickyLocalCodingEnvironment(userID, `D:\repo\app`)
	if raw2, ok := h.pendingTemplateCodingProjectPath.Load(userID); !ok || raw2.(string) != wantPath {
		t.Fatalf("re-arm path should stay normalized: %#v", raw2)
	}
	if _, ok := h.pendingV2SubAgentExecution.Load(userID); !ok {
		t.Fatal("pendingV2SubAgentExecution should be set")
	}
	h.clearStickyCodingEnvironment(userID)
	if h.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("clearStickyCodingEnvironment should drop sticky session")
	}
}

func TestProbeCodingWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe := probeCodingWorkspace(dir)
	if !strings.Contains(probe, "Go") {
		t.Fatalf("probe should detect Go stack: %q", probe)
	}
	if !strings.Contains(probe, "src/") {
		t.Fatalf("probe should list src/: %q", probe)
	}
	if !strings.Contains(probe, "go.mod") {
		t.Fatalf("probe should list go.mod: %q", probe)
	}
}

func TestBuildCodingSubAgentSystemPrompt_WithContext(t *testing.T) {
	task := &TaskItem{Index: 2, Title: "实现关卡加载"}

	longReq := strings.Repeat("需求内容。", 200) // ~1000 chars
	longDesign := strings.Repeat("设计内容。", 200)
	prevOutputs := []string{"src/player.h (已完成)", "src/player.cpp (已完成)"}

	prompt := buildCodingSubAgentSystemPrompt(task, "/project", longReq, longDesign, prevOutputs)

	// Requirement and design context are hard-cut. A recovery marker on this
	// channel tells the executor to go search and re-measure. The static
	// template still dominates the length check below.
	if strings.Contains(prompt, codingSubAgentRecoveryMarker) {
		t.Error("requirement/design context must be hard-cut without the recovery marker")
	}
	if !strings.Contains(prompt, "需求内容。") || !strings.Contains(prompt, "设计内容。") {
		t.Error("the head of the requirement and design context should remain")
	}
	if strings.Contains(prompt, longReq) || strings.Contains(prompt, longDesign) {
		t.Error("full untruncated context should not appear in the prompt")
	}
	// The cap is a leak detector for untruncated contexts, not a platform
	// limit — and it must not be an absolute number: the static template
	// carries the local toolchain inventory and grows between releases, so
	// a fixed 8800 rotted twice (8.6k documented, 11.3k measured 2026-12).
	// Calibrate against the SAME machine's empty-context baseline instead.
	// Each context is hard-cut to 280 runes; with its heading and newline a
	// channel block adds at most ~289 runes, so the with-context prompt may
	// sit at most 700 runes above the static baseline. A channel that leaks
	// its 1000-rune body past the cut pushes the delta well past 700.
	static := buildCodingSubAgentSystemPrompt(task, "/project", "", "", nil)
	if got, base := len([]rune(prompt)), len([]rune(static)); got > base+700 {
		t.Errorf("prompt too long: %d runes vs static baseline %d — a context leaked past its 280-rune cut", got, base)
	}
	// Previous outputs are injected into the task user message, not duplicated in
	// the system prompt.
	if strings.Contains(prompt, "src/player.h") {
		t.Error("system prompt should not duplicate previous task outputs")
	}
}

func TestCodingSubAgentSystemPromptDoesNotAdvertiseUnmaterializedDynamicSelections(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "Polish UI", Description: "Improve frontend progress status"},
		matchedSkills: []codingSubAgentSkillMatch{
			{Name: "impeccable", Description: "Audit and polish frontend UI", Score: 0.9, RequiredArgs: []string{"input"}, StableID: "publisher:impeccable", ContentDigest: "content-a", ContractDigest: "contract-a"},
		},
		matchedMCPTools: []codingSubAgentMCPToolMatch{
			{ServerID: "browser", ServerName: "browser", ToolName: "screenshot", Description: "Capture browser screenshot", Score: 0.8, RequiredArgs: []string{"url"}, SchemaDigest: "schema-a", ContractDigest: "contract-a"},
		},
	}

	first := cb.BuildSystemPrompt("first turn", true)
	if cb.matchedSkillsSelected || cb.matchedMCPToolsSelected {
		t.Fatalf("unmaterialized dynamic candidates must not be selected for the model prompt")
	}
	// The bare-word guard is deliberate: a candidate name in the prompt IS
	// advertising on this surface. Static prose must not use the same generic
	// capability words — the OCR guidance once said "a screenshot", which
	// collided with the browser.screenshot candidate and tripped this check.
	if strings.Contains(first, "impeccable") || strings.Contains(first, "screenshot") || !strings.Contains(first, "动态 Skill/MCP 当前未通过") {
		t.Fatalf("prompt must describe the unavailable dynamic capability without advertising candidates, got %q", first)
	}

	cb.matchedSkills = nil
	cb.matchedMCPTools = nil
	second := cb.BuildSystemPrompt("later turn", false)
	if second != first {
		t.Fatalf("system prompt should be cached across turns even if match fields change")
	}
}

func TestCodingSubAgentBuildToolsSeparatesDynamicRequestAliases(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{},
		task:     &TaskItem{Index: 1, Title: "Implement feature with dynamic helpers"},
		matchedSkills: []codingSubAgentSkillMatch{
			{Name: "impeccable", Description: "Audit and polish frontend UI", Score: 0.9, RequiredArgs: []string{"input"}, StableID: "publisher:impeccable", ContentDigest: "content-a", ContractDigest: "contract-a"},
		},
		matchedMCPTools: []codingSubAgentMCPToolMatch{
			{ServerID: "browser", ServerName: "browser", ToolName: "screenshot", Description: "Capture browser screenshot", Score: 0.8, RequiredArgs: []string{"url"}, SchemaDigest: "schema-a", ContractDigest: "contract-a"},
		},
	}

	first := cb.BuildTools("first turn")
	firstNames := codingSubAgentToolDefinitionNamesForTest(first)
	if containsStringForTest(firstNames, "manage_skill") || containsStringForTest(firstNames, "call_mcp_tool") {
		t.Fatalf("cached tools must not include generic dynamic gateways, got %#v", firstNames)
	}
	if len(first) == 0 {
		t.Fatal("expected at least one tool definition")
	}
	if fn, _ := first[0]["function"].(map[string]interface{}); fn != nil {
		fn["name"] = "mutated_external_tool_name"
	}

	second := cb.BuildTools("later turn")
	secondNames := codingSubAgentToolDefinitionNamesForTest(second)
	if strings.Join(secondNames, "\n") != strings.Join(firstNames, "\n") {
		t.Fatalf("cached tool names changed after matched tools were cleared: first=%#v second=%#v", firstNames, secondNames)
	}
	if containsStringForTest(secondNames, "mutated_external_tool_name") {
		t.Fatalf("BuildTools should return a defensive copy of cached tool definitions, got %#v", secondNames)
	}
	if cb.dynamicSurface == nil {
		cb.dynamicSurface = &codingDynamicSurface{}
	}
	requestTools := cb.BuildToolsForModelRequest("first turn", 0)
	requestNames := codingSubAgentToolDefinitionNamesForTest(requestTools)
	if containsStringForTest(requestNames, "manage_skill") || containsStringForTest(requestNames, "call_mcp_tool") {
		t.Fatalf("request surface must not expose generic gateways, got %#v", requestNames)
	}
	if containsCodingDynamicAliasForTest(requestNames, "skill_") || containsCodingDynamicAliasForTest(requestNames, "mcp_") {
		t.Fatalf("request surface must fail closed until durable identity/plan admission exists, got %#v", requestNames)
	}
}

func containsCodingDynamicAliasForTest(names []string, prefix string) bool {
	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func TestCodingSubAgentDynamicSelectionTextCachesTaskSnapshot(t *testing.T) {
	task := &TaskItem{
		Title:              "Polish progress UI",
		Description:        "Use screenshots to verify failed status rendering",
		Files:              []string{"gui/frontend/src/components/ai/CodingAgentProgressStatus.tsx"},
		AcceptanceCriteria: []string{"Quality failed state is visible"},
	}
	cb := &codingSubAgentCallbacks{
		task:        task,
		reqCtx:      "User requires browser screenshot evidence for the progress UI.",
		designCtx:   "Design says failed status uses a red outline and audit detail row.",
		prevOutputs: []string{"Previous task touched gui/frontend/src/components/ai/CodingAgentTimeline.tsx"},
	}

	first := cb.dynamicSelectionText()
	task.Title = "Changed title"
	task.Description = "Changed description"
	task.Files = []string{"other.go"}
	task.AcceptanceCriteria = []string{"Different criterion"}
	cb.reqCtx = "Changed requirement"
	cb.designCtx = "Changed design"
	cb.prevOutputs = []string{"Changed previous output"}
	second := cb.dynamicSelectionText()

	if first == "" {
		t.Fatal("expected non-empty dynamic selection text")
	}
	for _, want := range []string{"browser screenshot evidence", "red outline", "CodingAgentTimeline.tsx"} {
		if !strings.Contains(first, want) {
			t.Fatalf("dynamic selection text should include task context %q: %q", want, first)
		}
	}
	if second != first {
		t.Fatalf("dynamic selection text should be cached per task: first=%q second=%q", first, second)
	}
	if !cb.dynamicSelectionTextBuilt {
		t.Fatal("dynamic selection text cache should be marked built")
	}
}

func TestCloneCodingSubAgentToolDefinitionsDeepCopiesTypedSchemaContainers(t *testing.T) {
	original := []map[string]interface{}{
		{
			"function": map[string]interface{}{
				"name": "typed_schema_tool",
				"parameters": map[string]interface{}{
					"oneOf": []map[string]interface{}{
						{"required": []string{"path"}},
					},
					"dependentRequired": map[string][]string{
						"action": {"path"},
					},
				},
			},
		},
	}

	cloned := cloneCodingSubAgentToolDefinitions(original)
	params := cloned[0]["function"].(map[string]interface{})["parameters"].(map[string]interface{})
	params["oneOf"].([]map[string]interface{})[0]["required"].([]string)[0] = "mutated"
	params["dependentRequired"].(map[string][]string)["action"][0] = "also_mutated"

	originalParams := original[0]["function"].(map[string]interface{})["parameters"].(map[string]interface{})
	if got := originalParams["oneOf"].([]map[string]interface{})[0]["required"].([]string)[0]; got != "path" {
		t.Fatalf("typed []map schema was not deep-copied, original required = %q", got)
	}
	if got := originalParams["dependentRequired"].(map[string][]string)["action"][0]; got != "path" {
		t.Fatalf("typed map[string][]string schema was not deep-copied, original dependentRequired = %q", got)
	}
}

func TestCloneCodingSubAgentToolDefinitionsDeepCopiesNamedSchemaContainers(t *testing.T) {
	type namedSchema map[string]interface{}
	type namedEnum []string
	original := []map[string]interface{}{{
		"function": map[string]interface{}{
			"name": "named_schema_tool",
			"parameters": namedSchema{
				"properties": namedSchema{
					"mode": namedSchema{"enum": namedEnum{"safe", "full"}},
				},
			},
		},
	}}

	cloned := cloneCodingSubAgentToolDefinitions(original)
	params := cloned[0]["function"].(map[string]interface{})["parameters"].(namedSchema)
	params["properties"].(namedSchema)["mode"].(namedSchema)["enum"].(namedEnum)[0] = "mutated"

	originalParams := original[0]["function"].(map[string]interface{})["parameters"].(namedSchema)
	if got := originalParams["properties"].(namedSchema)["mode"].(namedSchema)["enum"].(namedEnum)[0]; got != "safe" {
		t.Fatalf("named schema container was not deep-copied, original enum = %q", got)
	}
}

func codingSubAgentToolDefinitionNamesForTest(tools []map[string]interface{}) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func containsStringForTest(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestCodingSubAgentPromptCapsTaskLists(t *testing.T) {
	var files []string
	for i := 0; i < codingSubAgentTaskFilesMax+2; i++ {
		files = append(files, fmt.Sprintf("src/file_%02d.go", i))
	}
	var criteria []string
	for i := 0; i < codingSubAgentAcceptanceCriteriaMax+3; i++ {
		criteria = append(criteria, fmt.Sprintf("criteria %02d", i))
	}
	task := &TaskItem{Index: 3, Title: "Large task", Files: files, AcceptanceCriteria: criteria}
	cb := &codingSubAgentCallbacks{task: task}

	userMsg := cb.buildTaskUserMessage()
	if strings.Contains(userMsg, "src/file_31.go") {
		t.Fatalf("task files should be capped, got %q", userMsg)
	}
	if !strings.Contains(userMsg, "还有 2 项未展开") {
		t.Fatalf("task files should report remaining count, got %q", userMsg)
	}
	if strings.Contains(userMsg, "criteria 22") {
		t.Fatalf("acceptance criteria should be capped, got %q", userMsg)
	}
	if !strings.Contains(userMsg, "AC1/标准1: criteria 00") || !strings.Contains(userMsg, "还有 3 项未展开") {
		t.Fatalf("acceptance criteria should be numbered and report remaining count, got %q", userMsg)
	}
}

func TestCodingSubAgentTaskUserMessageIncludesPreflightChecklist(t *testing.T) {
	task := &TaskItem{Index: 1, Title: "Fix handler", Description: "Resolve request failure"}
	cb := &codingSubAgentCallbacks{task: task}

	userMsg := cb.buildTaskUserMessage()
	for _, want := range []string{
		"Before editing",
		"Before finalizing",
		".codegraph/",
		"codegraph explore",
		"codegraph node",
		"Glob/ripgrep/read_file",
		"not a reason to skip",
		"risk/impact",
		"minimal edit",
		"retry context",
		"After the last edit",
		"Do not present pre-edit verification as final verification",
		"adaptive structured-summary contract",
		"lead with the result",
		"sections useful for this task",
		"name real files and verification facts",
		"omit audit headings or boilerplate",
	} {
		if !strings.Contains(userMsg, want) {
			t.Fatalf("task user message missing %q: %q", want, userMsg)
		}
	}
	if strings.Contains(userMsg, "验收验证要求") {
		t.Fatalf("task without acceptance criteria should not add acceptance verification noise: %q", userMsg)
	}
	beforeEditingStart := strings.Index(userMsg, "Before editing")
	beforeFinalizingStart := strings.Index(userMsg, "Before finalizing")
	if beforeEditingStart < 0 || beforeFinalizingStart < 0 || beforeFinalizingStart <= beforeEditingStart {
		t.Fatalf("task user message should separate pre-edit and finalization checklists: %q", userMsg)
	}
	beforeEditingSection := userMsg[beforeEditingStart:beforeFinalizingStart]
	if strings.Contains(beforeEditingSection, "Run matching verification") || strings.Contains(beforeEditingSection, "test/build/lint/typecheck") {
		t.Fatalf("pre-edit checklist should not ask for final verification before edits: %q", beforeEditingSection)
	}
}

func TestCodingSubAgentTaskUserMessageIncludesPreviousOutputs(t *testing.T) {
	task := &TaskItem{Index: 2, Title: "Wire follow-up"}
	cb := &codingSubAgentCallbacks{
		task: task,
		prevOutputs: []string{
			"Previous passed task summary: implemented quality audit result propagation",
			"Previous task file output: gui/coding_subagent_orchestrator.go",
		},
	}

	userMsg := cb.buildTaskUserMessage()
	for _, want := range []string{
		"前置任务上下文",
		"Previous passed task summary",
		"quality audit result propagation",
		"gui/coding_subagent_orchestrator.go",
	} {
		if !strings.Contains(userMsg, want) {
			t.Fatalf("task user message missing previous output %q: %q", want, userMsg)
		}
	}
	if strings.Contains(userMsg, "验收验证要求") {
		t.Fatalf("task without acceptance criteria should not add acceptance verification noise: %q", userMsg)
	}
}

func TestCodingSubAgentTaskUserMessageRequiresAcceptanceCriteriaVerification(t *testing.T) {
	task := &TaskItem{
		Index:       2,
		Title:       "Fix handler",
		Description: "Resolve request failure",
		AcceptanceCriteria: []string{
			"returns 200 for valid payload",
			"returns 400 for invalid payload",
		},
	}
	cb := &codingSubAgentCallbacks{task: task}

	userMsg := cb.buildTaskUserMessage()
	for _, want := range []string{"**验收标准**", "AC1/标准1", "returns 200", "AC2/标准2", "returns 400", "验收验证要求", "对应到上述验收标准", "无法自动验证"} {
		if !strings.Contains(userMsg, want) {
			t.Fatalf("task user message missing acceptance verification hint %q: %q", want, userMsg)
		}
	}
}

func TestCodingSubAgentPromptCapsTitleAndDescription(t *testing.T) {
	task := &TaskItem{
		Index:       5,
		Title:       "Task " + strings.Repeat("very long title ", 40),
		Description: strings.Repeat("description line\n", codingSubAgentTaskDescriptionMaxRunes),
	}
	cb := &codingSubAgentCallbacks{task: task}

	userMsg := cb.buildTaskUserMessage()
	if !strings.Contains(userMsg, "截断") {
		t.Fatalf("expected long title/description to be truncated, got %q", userMsg)
	}
	if strings.Contains(userMsg, strings.Repeat("very long title ", 20)) {
		t.Fatalf("expected task title to be compacted, got %q", userMsg)
	}
	if len([]rune(userMsg)) > codingSubAgentTaskDescriptionMaxRunes+codingSubAgentTaskTitleMaxRunes+1000 {
		t.Fatalf("task user message too long: %d", len([]rune(userMsg)))
	}
}

func TestCodingSubAgentTaskUserMessageCapsPreviousOutputs(t *testing.T) {
	var prevOutputs []string
	for i := 0; i < codingSubAgentPrevOutputsMax+4; i++ {
		prevOutputs = append(prevOutputs, fmt.Sprintf("src/previous_%02d.go (modified)", i))
	}
	cb := &codingSubAgentCallbacks{
		task:        &TaskItem{Index: 4, Title: "Next"},
		prevOutputs: prevOutputs,
	}

	userMsg := cb.buildTaskUserMessage()
	if strings.Contains(userMsg, "src/previous_23.go") {
		t.Fatalf("previous outputs should be capped, got %q", userMsg)
	}
	if !strings.Contains(userMsg, "前置任务上下文") || !strings.Contains(userMsg, "还有 4 项未展开") {
		t.Fatalf("previous outputs should report remaining count in task message, got %q", userMsg)
	}
}

func TestCodingSubAgentTaskUserMessageKeepsPriorDeliverable(t *testing.T) {
	marker := "PRIOR_DELIVERABLE_MARKER_48291"
	body := "DELIVERABLE_HEAD " + strings.Repeat("测", codingSubAgentPromptBulletMaxRunes+40) + marker
	understanding := codingCurrentRequestUnderstandingPrefix + "UNDERSTANDING_HEAD " + strings.Repeat("理", codingSubAgentPromptBulletMaxRunes+20) + "UNDERSTANDING_TAIL"
	fileLine := "Files modified earlier in this session: " + strings.Repeat("src/very_long_component_", 20) + "UNIQUE_FILE_TAIL"
	shortMsg := (&codingSubAgentCallbacks{
		task:        &TaskItem{Index: 3, Title: "记录", Description: "把结果写进说明"},
		prevOutputs: []string{fileLine, understanding, codingPreviousTurnResultPrefix + body},
	}).buildTaskUserMessage()
	if !strings.Contains(shortMsg, marker) || !strings.Contains(shortMsg, codingPriorDeliverableInputRule) {
		t.Fatal("prior deliverable must survive the 160-rune bullet clip")
	}
	if strings.Count(shortMsg, "DELIVERABLE_HEAD ") != 1 || strings.Count(shortMsg, "UNDERSTANDING_HEAD ") != 1 {
		t.Fatal("deliverable and understanding must be written once, after the bullet clip")
	}
	if !strings.Contains(shortMsg, "UNDERSTANDING_TAIL") || !strings.Contains(shortMsg, "## 本轮需求理解") {
		t.Fatal("request understanding must survive the 160-rune bullet clip")
	}
	if strings.Contains(shortMsg, "UNIQUE_FILE_TAIL") {
		t.Fatal("file-list bullets must stay clipped")
	}
	onlyDeliverable := (&codingSubAgentCallbacks{
		task:        &TaskItem{Index: 3, Title: "记录", Description: "把结果写进说明"},
		prevOutputs: []string{codingPreviousTurnResultPrefix + body},
	}).buildTaskUserMessage()
	if strings.Contains(onlyDeliverable, "前置任务上下文") || strings.Count(onlyDeliverable, "DELIVERABLE_HEAD ") != 1 {
		t.Fatal("an empty bullet list must not be written when the only item is the deliverable")
	}

	prev := make([]string, 0, codingSubAgentPrevOutputsMax+1)
	for i := 0; i < codingSubAgentPrevOutputsMax; i++ {
		prev = append(prev, strings.Repeat("前", codingSubAgentPromptBulletMaxRunes))
	}
	const droppedTail = "TAIL_BULLET_DROPPED"
	prev[len(prev)-1] = strings.Repeat("前", 40) + droppedTail
	prev = append(prev, codingPreviousTurnResultPrefix+body)
	longMsg := (&codingSubAgentCallbacks{
		task: &TaskItem{
			Index:       3,
			Title:       "记录",
			Description: strings.Repeat("任务说明。", codingSubAgentTaskDescriptionMaxRunes),
		},
		prevOutputs: prev,
	}).buildTaskUserMessage()
	if strings.Contains(longMsg, droppedTail) {
		t.Fatal("compact should drop tail bullets; the deliverable is appended after that cut")
	}
	if !strings.Contains(longMsg, marker) || !strings.Contains(longMsg, codingPriorDeliverableInputRule) {
		t.Fatal("prior deliverable must be appended after the task-message cap")
	}
}

func TestCodingSubAgentOperationalPromptLeavesPriorDeliverable(t *testing.T) {
	marker := "PRIOR_DELIVERABLE_MARKER_48291"
	body := strings.Repeat("测", codingSubAgentPromptBulletMaxRunes+40) + marker
	prev := []string{codingPreviousTurnResultPrefix + body}
	task := &TaskItem{Index: 2, Title: "运行已有程序", RequestKind: codingRequestOperational}
	userMsg := (&codingSubAgentCallbacks{task: task, prevOutputs: prev}).buildTaskUserMessage()
	if !strings.Contains(userMsg, marker) || strings.Contains(userMsg, codingPriorDeliverableInputRule) || strings.Contains(userMsg, codingSubAgentRecoveryMarker) {
		t.Fatal("operational user message must keep the ending of the prior result and its run contract")
	}
	if !strings.Contains(userMsg, "不要改代码") {
		t.Fatalf("operational user message changed shape: %q", userMsg)
	}
	understanding := codingCurrentRequestUnderstandingPrefix + "UNDERSTANDING_HEAD " + strings.Repeat("理", codingSubAgentPromptBulletMaxRunes+20) + "UNDERSTANDING_TAIL" + codingSubAgentRecoveryMarker
	withUnderstanding := (&codingSubAgentCallbacks{task: task, prevOutputs: []string{codingPreviousTurnResultPrefix + body, understanding}}).buildTaskUserMessage()
	if !strings.Contains(withUnderstanding, "UNDERSTANDING_TAIL") || !strings.Contains(withUnderstanding, "## 本轮需求理解") || !strings.Contains(withUnderstanding, marker) || strings.Contains(withUnderstanding, codingSubAgentRecoveryMarker) || strings.Contains(withUnderstanding, codingPriorDeliverableInputRule) {
		t.Fatalf("operational prompt clipped the current contract with a recovery marker:\n%s", withUnderstanding)
	}
	opPrompt := buildCodingSubAgentSystemPrompt(task, t.TempDir(), "", "", prev)
	if strings.Contains(opPrompt, codingPriorDeliverableInputRule) || strings.Contains(opPrompt, codingSubAgentRecoveryMarker) || !strings.Contains(opPrompt, marker) {
		t.Fatal("operational system prompt must keep the ending of the prior result and still run")
	}
	impl := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 2, Title: "写入", RequestKind: codingRequestImplementation}, t.TempDir(), "", "", prev)
	if !strings.Contains(impl, codingPriorDeliverableInputRule) {
		t.Fatal("implementation system prompt should treat the prior deliverable as input")
	}
	if strings.Contains(impl, marker) {
		t.Fatal("system prompt should not copy the deliverable body")
	}
	const product = "build\\snake.exe"
	const logTail = "VERIFY_LOG_TAIL_SHOULD_NOT_LEAD"
	withLog := strings.Repeat("前", 80) + "产物 " + product + "\n\nstep verify PASS: cmake --build build\n" + strings.Repeat("编译输出", 40) + logTail
	opWithLog := (&codingSubAgentCallbacks{task: task, prevOutputs: []string{codingPreviousTurnResultPrefix + withLog}}).buildTaskUserMessage()
	if !strings.Contains(opWithLog, product) || !strings.Contains(opWithLog, "step verify PASS") || strings.Contains(opWithLog, logTail) {
		t.Fatalf("operational bullet followed the verify log and lost the product path:\n%s", opWithLog)
	}
	implWithLog := (&codingSubAgentCallbacks{task: &TaskItem{Index: 2, Title: "写入", RequestKind: codingRequestImplementation}, prevOutputs: []string{codingPreviousTurnResultPrefix + withLog}}).buildTaskUserMessage()
	if !strings.Contains(implWithLog, logTail) || !strings.Contains(implWithLog, product) {
		t.Fatal("implementation prompt must keep the verify log and the product path")
	}
	const midLog = "VERIFY_LOG_BETWEEN_STEPS"
	later := "早期产物 build\\old.exe\n\nstep verify PASS: ctest\n" + midLog + "\n\n最终产物 build\\snake.exe"
	laterMsg := (&codingSubAgentCallbacks{task: task, prevOutputs: []string{codingPreviousTurnResultPrefix + later}}).buildTaskUserMessage()
	if !strings.Contains(laterMsg, "build\\snake.exe") || !strings.Contains(laterMsg, "step verify PASS") || strings.Contains(laterMsg, midLog) {
		t.Fatalf("verify-log trim dropped the later step:\n%s", laterMsg)
	}
	implLater := (&codingSubAgentCallbacks{task: &TaskItem{Index: 2, Title: "写入", RequestKind: codingRequestImplementation}, prevOutputs: []string{codingPreviousTurnResultPrefix + later}}).buildTaskUserMessage()
	if !strings.Contains(implLater, midLog) || !strings.Contains(implLater, "build\\snake.exe") {
		t.Fatal("implementation prompt must keep the verify log and the later step")
	}
	direct := "产物 " + product + "\n\nstep verify PASS: cmake --build build\n\n最终说明 README"
	if got := codingStripTrailingVerifyLog(direct); !strings.Contains(got, product) || !strings.Contains(got, "最终说明 README") || !strings.Contains(got, "step verify PASS") {
		t.Fatalf("a step after a verify line with no log was dropped: %q", got)
	}
	prose := "产物 " + product + "。记载了 step verify 的结论。"
	if got := codingStripTrailingVerifyLog(prose); got != prose {
		t.Fatalf("a mid-line mention was treated as the host status line: %q", got)
	}
	mixed := "产物 build\\old.exe\nstep verify PASS: ctest\n" + midLog + "\n\n后文提到 step verify 只是说明。\n最终产物 build\\snake.exe"
	if got := codingStripTrailingVerifyLog(mixed); strings.Contains(got, midLog) || !strings.Contains(got, "build\\snake.exe") || !strings.Contains(got, "只是说明") || !strings.Contains(got, "step verify PASS") {
		t.Fatalf("log trim kept the compiler log or dropped the later step: %q", got)
	}
}

func TestCodingSubAgentContinuationNoteIsNotADeliverable(t *testing.T) {
	implTask := &TaskItem{Index: 2, Title: "继续", RequestKind: codingRequestImplementation}
	opTask := &TaskItem{Index: 2, Title: "运行", RequestKind: codingRequestOperational}
	for _, note := range []string{codingContinuationResumeNote(), codingPlanResumeStopNote()} {
		prev := []string{codingPreviousTurnResultPrefix + note}
		msg := (&codingSubAgentCallbacks{task: implTask, prevOutputs: prev}).buildTaskUserMessage()
		if strings.Contains(msg, codingPriorDeliverableInputRule) || strings.Count(msg, note) != 1 || strings.Contains(msg, "…（已截断）") {
			t.Fatalf("implementation prompt must carry the host note whole and without the measurement rule:\n%s", msg)
		}
		opMsg := (&codingSubAgentCallbacks{task: opTask, prevOutputs: prev}).buildTaskUserMessage()
		if strings.Contains(opMsg, codingPriorDeliverableInputRule) || strings.Count(opMsg, note) != 1 || strings.Contains(opMsg, "…（已截断）") || !strings.Contains(opMsg, "不要改代码") {
			t.Fatalf("operational user message must carry the host note whole:\n%s", opMsg)
		}
		opPrompt := buildCodingSubAgentSystemPrompt(opTask, t.TempDir(), "", "", prev)
		if strings.Contains(opPrompt, codingPriorDeliverableInputRule) || strings.Count(opPrompt, note) != 1 || strings.Contains(opPrompt, "…（已截断）") {
			t.Fatalf("operational system prompt must carry the host note whole:\n%s", opPrompt)
		}
		implPrompt := buildCodingSubAgentSystemPrompt(implTask, t.TempDir(), "", "", prev)
		if strings.Contains(implPrompt, codingPriorDeliverableInputRule) {
			t.Fatal("a host note is not a prior measurement")
		}
	}
}

func TestCodingCompletedStepResultSurvivesBulletClip(t *testing.T) {
	const tail = "COMPLETED_STEP_TAIL"
	item := formatCodingCompletedStepResult(1, "测量", strings.Repeat("测", codingSubAgentPromptBulletMaxRunes+40)+tail)
	implTask := &TaskItem{Index: 2, Title: "写入", Description: "把结果写进说明", RequestKind: codingRequestImplementation}
	msg := (&codingSubAgentCallbacks{task: implTask, prevOutputs: []string{item}}).buildTaskUserMessage()
	if strings.Count(msg, tail) != 1 || strings.Contains(msg, "…（已截断）") || strings.Contains(msg, "前置任务上下文") {
		t.Fatalf("completed step result was clipped into a bullet:\n%s", msg)
	}
	if strings.Count(msg, codingPriorDeliverableInputRule) != 1 {
		t.Fatal("completed step measurements are input, and the rule is attached once")
	}
	opTask := &TaskItem{Index: 2, Title: "运行", RequestKind: codingRequestOperational}
	opMsg := (&codingSubAgentCallbacks{task: opTask, prevOutputs: []string{item}}).buildTaskUserMessage()
	if !strings.Contains(opMsg, tail) || strings.Contains(opMsg, codingPriorDeliverableInputRule) || strings.Contains(opMsg, "…（已截断）") || !strings.Contains(opMsg, "不要改代码") {
		t.Fatalf("operational prompt should show the step result and still run:\n%s", opMsg)
	}
	huge := strings.Repeat("测", codingSubAgentModelSummaryMaxRunes+80) + "HUGE_STEP_TAIL"
	stored := formatCodingCompletedStepResult(1, "测量", huge)
	if strings.Contains(stored, "HUGE_STEP_TAIL") || strings.Contains(stored, "…（已截断）") {
		t.Fatal("completed step carry must hard-cap without a recovery marker")
	}
	goal := &TaskItem{
		Index:       2,
		Title:       "执行",
		Description: "[系统续接][execute]\n完成当前步骤",
		RequestKind: codingRequestImplementation,
	}
	if strings.Contains(buildCodingSubAgentSystemPrompt(goal, t.TempDir(), "", "", []string{item}), codingPriorDeliverableInputRule) {
		t.Fatal("goal execute must not freeze a completed step's measurements")
	}
	if !strings.Contains(buildCodingSubAgentSystemPrompt(implTask, t.TempDir(), "", "", []string{item}), codingPriorDeliverableInputRule) {
		t.Fatal("implementation system prompt should treat the completed step as input")
	}
}

func TestCodingPrevOutputsForUnplannedTurnDropsActivePlan(t *testing.T) {
	plan := codingActiveExecutionPlanPrefix + "T1 run the bench\nT2 write the notes"
	deliverable := codingPreviousTurnResultPrefix + "12.5 ms"
	got := strings.Join(codingPrevOutputsForUnplannedTurn([]string{plan, deliverable, "Files modified earlier: a.go"}), "\n")
	if strings.Contains(got, "Active multi-step execution plan:") || strings.Contains(got, "run the bench") {
		t.Fatalf("unplanned follow-up kept the stale recipe: %q", got)
	}
	if !strings.Contains(got, deliverable) || !strings.Contains(got, "a.go") {
		t.Fatalf("unplanned follow-up dropped continuity: %q", got)
	}
}

func TestCodingPrevOutputsForExecutorStepDropsActivePlan(t *testing.T) {
	plan := codingActiveExecutionPlanPrefix + strings.Repeat("步", codingSubAgentPromptBulletMaxRunes+20) + "PLAN_STEP_TAIL"
	deliverable := codingPreviousTurnResultPrefix + "12.5 ms"
	understanding := codingCurrentRequestUnderstandingPrefix + "write the readme"
	got := strings.Join(codingPrevOutputsForExecutorStep([]string{plan, deliverable, understanding}), "\n")
	if strings.Contains(got, "Active multi-step execution plan:") || strings.Contains(got, "PLAN_STEP_TAIL") {
		t.Fatalf("executor step kept the full recipe: %q", got)
	}
	if !strings.Contains(got, deliverable) || !strings.Contains(got, understanding) {
		t.Fatalf("executor step dropped continuity: %q", got)
	}
	mem := stickyCodingWorkbenchMemory{ExecutionPlan: "T1 bench\nT2 write the readme"}
	if !strings.Contains(strings.Join(mem.prevOutputs(), "\n"), codingActiveExecutionPlanPrefix+"T1 bench") {
		t.Fatal("sticky prevOutputs must still show the execution plan")
	}
}

func TestTrimCodingPrevOutputsKeepsDeliverableAndUnderstanding(t *testing.T) {
	continuity := "Session continuity: this is turn 4 in the same full coding workbench session."
	sessionPlan := codingSessionPlanPrefix + "ship the benchmark notes"
	understanding := codingCurrentRequestUnderstandingPrefix + "write the results into the readme"
	execPlan := codingActiveExecutionPlanPrefix + "T1 bench\nT2 write readme"
	instructions := "Project instructions (must follow; from AGENTS.md):\n" + strings.Repeat("规", 30)
	prevUser := "Previous user request:\nrun the benchmark"
	deliverable := codingPreviousTurnResultPrefix + "bench 12.5 ms TABLE"
	files := "Files modified earlier in this session: README.md"
	created := "Files created earlier in this session: notes.md"
	room := stickyCodingMemoryPrevOutputsMax - 2
	if room < 2 {
		t.Fatal("protected channels must leave room for a completed-step tail")
	}
	steps := room + 2
	in := []string{continuity, sessionPlan, understanding, execPlan, instructions, prevUser, deliverable, files, created}
	for i := 1; i <= steps; i++ {
		in = append(in, formatCodingCompletedStepResult(i, fmt.Sprintf("S%d", i), fmt.Sprintf("STEP_%d_BODY", i)))
	}
	got := trimCodingPrevOutputs(in)
	if len(got) != stickyCodingMemoryPrevOutputsMax {
		t.Fatalf("len=%d want %d\n%#v", len(got), stickyCodingMemoryPrevOutputsMax, got)
	}
	joined := strings.Join(got, "\n")
	for _, banned := range []string{continuity, "ship the benchmark notes", "T2 write readme", "Project instructions", "run the benchmark", "README.md", "notes.md", "STEP_1_BODY", "STEP_2_BODY"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("dropped the wrong item %q\n%s", banned, joined)
		}
	}
	if !strings.Contains(joined, "write the results into the readme") || !strings.Contains(joined, "bench 12.5 ms TABLE") {
		t.Fatalf("protected channels dropped:\n%s", joined)
	}
	if !strings.Contains(joined, "STEP_3_BODY") || !strings.Contains(joined, fmt.Sprintf("STEP_%d_BODY", steps)) {
		t.Fatalf("newest completed steps dropped:\n%s", joined)
	}
	pos := -1
	for _, needle := range []string{"write the results into the readme", "bench 12.5 ms TABLE", "STEP_3_BODY", fmt.Sprintf("STEP_%d_BODY", steps)} {
		at := strings.Index(joined, needle)
		if at < 0 || at <= pos {
			t.Fatalf("order broken at %q\n%s", needle, joined)
		}
		pos = at
	}

	mild := []string{continuity, understanding, deliverable, files, created, prevUser, instructions, sessionPlan, execPlan}
	mildGot := trimCodingPrevOutputs(mild)
	if len(mildGot) != stickyCodingMemoryPrevOutputsMax || mildGot[0] != understanding {
		t.Fatalf("mild trim = %#v", mildGot)
	}
	mildJoined := strings.Join(mildGot, "\n")
	if strings.Contains(mildJoined, continuity) || !strings.Contains(mildJoined, deliverable) {
		t.Fatalf("mild trim dropped a protected channel or kept the oldest filler: %#v", mildGot)
	}
	short := []string{understanding, deliverable}
	if strings.Join(trimCodingPrevOutputs(short), "\n") != strings.Join(short, "\n") {
		t.Fatal("under-cap trim changed the slice")
	}
	if got := trimCodingPrevOutputs(short); len(got) > 0 && &got[0] != &short[0] {
		t.Fatal("under-cap trim must return the same slice")
	}
}

func TestCodingPrevOutputsForSpawnKeepsContract(t *testing.T) {
	understanding := codingCurrentRequestUnderstandingPrefix + "write the results into the readme"
	deliverable := codingPreviousTurnResultPrefix + "bench 12.5 ms TABLE"
	prevUser := "Previous user request:\n测试基准"
	files := "Files modified earlier in this session: README.md"
	oldStep := formatCodingCompletedStepResult(1, "bench", "STEP_OLD")
	newStep := formatCodingCompletedStepResult(2, "notes", "STEP_NEW")
	parent := []string{understanding, deliverable, prevUser, files, oldStep, newStep}
	got := codingPrevOutputsForSpawn(parent)
	want := []string{understanding, deliverable, newStep}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("spawn carry = %#v\nwant %#v", got, want)
	}
	if len(got) != codingSpawnPrevOutputsMax {
		t.Fatalf("len=%d want %d", len(got), codingSpawnPrevOutputsMax)
	}
	joined := strings.Join(got, "\n")
	for _, banned := range []string{"测试基准", "README.md", "STEP_OLD"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("spawn kept filler %q\n%s", banned, joined)
		}
	}

	short := []string{understanding, deliverable}
	copied := codingPrevOutputsForSpawn(short)
	if strings.Join(copied, "\n") != strings.Join(short, "\n") {
		t.Fatalf("under-cap spawn carry = %#v", copied)
	}
	copied[0] = "mutated"
	if short[0] != understanding {
		t.Fatal("spawn carry shared the parent slice header")
	}
	if codingPrevOutputsForSpawn(nil) != nil {
		t.Fatal("empty parent outputs must stay empty")
	}
}

func TestCodingSpawnCarryContextDropsRecoveryMarker(t *testing.T) {
	parent := strings.Repeat("父", codingSpawnParentReqMaxRunes) + "PARENT_TAIL" + codingSubAgentRecoveryMarker
	spawn := strings.Repeat("子", codingSpawnContextMaxRunes) + "SPAWN_TAIL" + codingSubAgentRecoveryMarker
	got := codingSpawnCarryContext(parent, spawn)
	if strings.Contains(got, codingSubAgentRecoveryMarker) || strings.Contains(got, "PARENT_TAIL") || strings.Contains(got, "SPAWN_TAIL") {
		t.Fatalf("spawn context kept a recovery marker or a cut tail:\n%s", got)
	}
	if !strings.Contains(got, "## Parent request context\n") || !strings.Contains(got, "父") || !strings.Contains(got, "## Spawn context\n") || !strings.Contains(got, "子") {
		t.Fatalf("spawn context dropped a channel head:\n%s", got)
	}
	if codingSpawnCarryContext(codingSubAgentRecoveryMarker, "  "+codingSubAgentRecoveryMarker) != "" {
		t.Fatal("marker-only parent and spawn context must not open an empty section")
	}
	if codingSpawnCarryContext("", "") != "" {
		t.Fatal("empty spawn carry must stay empty")
	}
	remoteParent := strings.Repeat("测", codingSpawnParentReqMaxRunes) + "BENCH_TAIL" + codingSubAgentRecoveryMarker
	remoteTask := strings.Repeat("任", 900) + "TASK_TAIL" + codingSubAgentRecoveryMarker
	remoteSpawn := strings.Repeat("子", codingSpawnContextMaxRunes) + "SPAWN_TAIL" + codingSubAgentRecoveryMarker
	remoteGot := remoteCodingSpawnCarryContext(remoteParent, remoteTask, remoteSpawn)
	if strings.Contains(remoteGot, codingSubAgentRecoveryMarker) || strings.Contains(remoteGot, "BENCH_TAIL") || strings.Contains(remoteGot, "TASK_TAIL") || strings.Contains(remoteGot, "SPAWN_TAIL") {
		t.Fatalf("remote spawn carry kept a recovery marker or a cut tail: %q", remoteGot)
	}
	if !strings.Contains(remoteGot, "## Parent remote task context\n") || !strings.Contains(remoteGot, "## Parent task\n") || !strings.Contains(remoteGot, "## Spawn context\n") || !strings.Contains(remoteGot, "测") || !strings.Contains(remoteGot, "任") || !strings.Contains(remoteGot, "子") {
		t.Fatalf("remote spawn carry dropped a section head: %q", remoteGot)
	}
	if remoteCodingSpawnCarryContext(codingSubAgentRecoveryMarker, "  "+codingSubAgentRecoveryMarker, codingSubAgentRecoveryMarker) != "" {
		t.Fatal("marker-only remote spawn carry must stay empty")
	}
	longTitle := codingSpawnTaskTitle(codingRoleWorker, strings.Repeat("写", 120)+"TITLE_TAIL"+codingSubAgentRecoveryMarker)
	if strings.Contains(longTitle, codingSubAgentRecoveryMarker) || strings.Contains(longTitle, "TITLE_TAIL") || !strings.HasPrefix(longTitle, "[worker] 写") {
		t.Fatalf("spawn task title = %q", longTitle)
	}
}

func TestSystemPromptContextIsHardCut(t *testing.T) {
	req := "PLAN_HEAD " + strings.Repeat("步", 400) + "PLAN_TAIL" + codingSubAgentRecoveryMarker
	design := "DESIGN_HEAD " + strings.Repeat("设", 400) + "DESIGN_TAIL" + codingSubAgentRecoveryMarker
	impl := buildCodingSubAgentSystemPrompt(
		&TaskItem{Index: 1, Title: "写入", RequestKind: codingRequestImplementation},
		t.TempDir(), req, design, nil,
	)
	if strings.Contains(impl, codingSubAgentRecoveryMarker) || strings.Contains(impl, "PLAN_TAIL") || strings.Contains(impl, "DESIGN_TAIL") {
		t.Fatal("implementation system prompt kept a recovery marker or a cut tail")
	}
	if !strings.Contains(impl, "PLAN_HEAD ") || !strings.Contains(impl, "DESIGN_HEAD ") || !strings.Contains(impl, "## 需求摘要") || !strings.Contains(impl, "## 设计摘要") {
		t.Fatal("implementation system prompt dropped the head of the step contract")
	}
	op := buildCodingSubAgentSystemPrompt(
		&TaskItem{Index: 1, Title: "运行", RequestKind: codingRequestOperational},
		t.TempDir(), req, "", nil,
	)
	if strings.Contains(op, codingSubAgentRecoveryMarker) || strings.Contains(op, "PLAN_TAIL") || !strings.Contains(op, "PLAN_HEAD ") || !strings.Contains(op, "操作执行器") {
		t.Fatal("operational system prompt clipped the step contract with a recovery marker")
	}
	marked := "KEEP_BODY" + codingSubAgentRecoveryMarker
	short := buildCodingSubAgentSystemPrompt(
		&TaskItem{Index: 1, Title: "写入", RequestKind: codingRequestImplementation},
		t.TempDir(), marked, marked, nil,
	)
	if strings.Contains(short, codingSubAgentRecoveryMarker) || !strings.Contains(short, "KEEP_BODY") {
		t.Fatal("a short stored context must drop one trailing recovery marker")
	}
}

func TestDynamicSelectionContextIsHardCut(t *testing.T) {
	req := "REQ_HEAD " + strings.Repeat("需", codingSubAgentDynamicSelectionContextMaxRunes) + "REQ_TAIL" + codingSubAgentRecoveryMarker
	design := "DESIGN_HEAD " + strings.Repeat("设", codingSubAgentDynamicSelectionContextMaxRunes) + "DESIGN_TAIL" + codingSubAgentRecoveryMarker
	text := codingSubAgentDynamicSelectionTextWithContext(
		&TaskItem{Title: "写入说明"},
		req,
		design,
		nil,
	)
	if strings.Contains(text, codingSubAgentRecoveryMarker) || strings.Contains(text, "REQ_TAIL") || strings.Contains(text, "DESIGN_TAIL") {
		t.Fatalf("selection context kept a recovery marker or a cut tail:\n%s", text)
	}
	if !strings.Contains(text, "REQ_HEAD ") || !strings.Contains(text, "DESIGN_HEAD ") {
		t.Fatalf("selection context dropped a channel head:\n%s", text)
	}
}

func TestCompactSubAgentTaskDescriptionIsHardCut(t *testing.T) {
	desc := strings.Repeat("描", codingSubAgentTaskDescriptionMaxRunes) + "DESC_TAIL" + codingSubAgentRecoveryMarker
	got := compactSubAgentTaskDescription(desc)
	if strings.Contains(got, codingSubAgentRecoveryMarker) || strings.Contains(got, "DESC_TAIL") || !strings.HasPrefix(got, "描") {
		t.Fatalf("task description = %q", got)
	}
	if len([]rune(got)) > codingSubAgentTaskDescriptionMaxRunes {
		t.Fatalf("task description len=%d", len([]rune(got)))
	}
	if compactSubAgentTaskDescription("short body"+codingSubAgentRecoveryMarker) != "short body" {
		t.Fatal("a short description must drop one trailing recovery marker")
	}
	if compactSubAgentTaskDescription(codingSubAgentRecoveryMarker) != "" {
		t.Fatal("a description that is only the recovery marker is empty")
	}
}

func TestLongTaskUserMessageDoesNotMarkTheDeliverableCut(t *testing.T) {
	msg := (&codingSubAgentCallbacks{
		task: &TaskItem{
			Index:       1,
			Title:       "写入",
			Description: strings.Repeat("任务说明。", codingSubAgentTaskDescriptionMaxRunes),
			RequestKind: codingRequestImplementation,
		},
		prevOutputs: []string{
			codingSessionPlanPrefix + "ship the notes",
			codingPreviousTurnResultPrefix + "BENCH_12_5 table",
		},
	}).buildTaskUserMessage()
	if strings.Contains(msg, codingSubAgentRecoveryMarker) {
		t.Fatal("a long task body must be hard-cut so the recovery marker is not written in front of the deliverable")
	}
	if !strings.Contains(msg, "BENCH_12_5") || !strings.Contains(msg, "ship the notes") || strings.Count(msg, codingPriorDeliverableInputRule) != 1 {
		t.Fatalf("long task compact dropped the deliverable:\n%s", msg)
	}
}

func TestPreviousUserBulletDoesNotCarryRecoveryMarker(t *testing.T) {
	mem := stickyCodingWorkbenchMemory{TurnCount: 2, LastUserText: strings.Repeat("测", 500) + "USER_STORED_TAIL"}
	joined := strings.Join(mem.prevOutputs(), "\n")
	if strings.Contains(joined, codingSubAgentRecoveryMarker) || strings.Contains(joined, "USER_STORED_TAIL") || !strings.Contains(joined, codingPreviousUserRequestPrefix) {
		t.Fatalf("stored previous user request = %q", joined)
	}
	body := strings.Repeat("测", 180) + "USER_TAIL"
	item := codingPreviousUserRequestPrefix + body + codingSubAgentRecoveryMarker
	file := "Files modified earlier in this session: " + strings.Repeat("src/component_", 30) + "FILE_TAIL"
	msg := (&codingSubAgentCallbacks{
		task:        &TaskItem{Index: 1, Title: "写入", Description: "把结果写入说明", RequestKind: codingRequestImplementation},
		prevOutputs: []string{item, file, codingPreviousTurnResultPrefix + "BENCH_12_5"},
	}).buildTaskUserMessage()
	for _, line := range strings.Split(msg, "\n") {
		if strings.Contains(line, codingPreviousUserRequestPrefix) && strings.Contains(line, codingSubAgentRecoveryMarker) {
			t.Fatalf("previous user bullet recovered the cut ask: %q", line)
		}
	}
	if strings.Contains(msg, "USER_TAIL") || strings.Contains(msg, body) {
		t.Fatal("previous user request was lifted in full")
	}
	if !strings.Contains(msg, "测") || !strings.Contains(msg, "BENCH_12_5") {
		t.Fatal("previous user head or deliverable was dropped")
	}
	if !strings.Contains(msg, codingSubAgentRecoveryMarker) || strings.Contains(msg, "FILE_TAIL") {
		t.Fatal("file bullets must still say the rest is on disk")
	}
}

func TestCodingKnowledgeFallbackQueryUsesCurrentUnderstanding(t *testing.T) {
	understanding := codingCurrentRequestUnderstandingPrefix + "write the results into the readme"
	deliverable := codingPreviousTurnResultPrefix + strings.Repeat("测", 800) + "BENCH_TAIL"
	q := codingKnowledgeFallbackQuery(
		"Session continuity: this is turn 27 in the same full coding workbench session.",
		understanding,
		deliverable,
		"Files modified earlier in this session: README.md",
	)
	if q != "write the results into the readme" {
		t.Fatalf("fallback query = %q", q)
	}
	remote := codingCurrentRequestUnderstandingPrefix + "write the results into the readme\n\n将上述测试结果写入readme\n\n" + strings.Repeat("测", 2000) + "BENCH_TAIL"
	remoteQ := codingKnowledgeFallbackQuery(remote)
	if !strings.Contains(remoteQ, "write the results into the readme") || strings.Contains(remoteQ, "BENCH_TAIL") {
		t.Fatalf("remote fallback query = %q", remoteQ)
	}
	failure := codingKnowledgeFallbackQuery(strings.Repeat("前", 1000), "retry failed: nil http client panic")
	if !strings.Contains(failure, "nil http client panic") {
		t.Fatalf("failure fallback query = %q", failure)
	}
}

func TestSpawnChildReportDropsRecoveryMarker(t *testing.T) {
	var b strings.Builder
	long := strings.Repeat("测", codingSubAgentModelSummaryMaxRunes) + "CHILD_TAIL" + codingSubAgentRecoveryMarker
	appendCodingSpawnChildReport(&b, 0, codingRoleWorker, strings.Repeat("写", 200)+"TASK_TAIL"+codingSubAgentRecoveryMarker, "passed", 1, 2, "", long, "", nil, nil)
	got := b.String()
	if strings.Contains(got, codingSubAgentRecoveryMarker) || strings.Contains(got, "CHILD_TAIL") || strings.Contains(got, "TASK_TAIL") || !strings.Contains(got, "summary:\n") || !strings.Contains(got, "测") || !strings.Contains(got, "写") {
		t.Fatalf("spawn child report = %q", got)
	}
	if len([]rune(got)) == 0 {
		t.Fatal("empty report")
	}
	var only strings.Builder
	appendCodingSpawnChildReport(&only, 0, codingRoleWorker, "write readme", "passed", 1, 0, "", codingSubAgentRecoveryMarker, "", nil, nil)
	if strings.Contains(only.String(), "summary:") {
		t.Fatalf("marker-only child summary was quoted: %q", only.String())
	}
}

func TestPreviousTurnPromptDropsRecoveryMarker(t *testing.T) {
	body := strings.Repeat("测", 80) + "BENCH_12_5"
	stored := body + "\n" + codingSubAgentRecoveryMarker
	mem := stickyCodingWorkbenchMemory{TurnCount: 2, LastSummary: stored}
	outs := mem.prevOutputs()
	joined := strings.Join(outs, "\n")
	if strings.Contains(joined, codingSubAgentRecoveryMarker) || !strings.Contains(joined, "BENCH_12_5") {
		t.Fatalf("prompt channel kept the recovery marker or dropped the measurement: %q", joined)
	}
	msg := (&codingSubAgentCallbacks{
		task:        &TaskItem{Index: 1, Title: "写入", Description: "把结果写进说明", RequestKind: codingRequestImplementation},
		prevOutputs: outs,
	}).buildTaskUserMessage()
	if strings.Contains(msg, codingSubAgentRecoveryMarker) || !strings.Contains(msg, "BENCH_12_5") || strings.Count(msg, codingPriorDeliverableInputRule) != 1 {
		t.Fatalf("implementation prompt did not keep the measurement without the marker:\n%s", msg)
	}
	huge := strings.Repeat("测", codingSubAgentModelSummaryMaxRunes+80) + "HUGE_TAIL"
	compacted := compactSubAgentModelSummary(huge)
	if !strings.HasSuffix(compacted, codingSubAgentRecoveryMarker) || strings.Contains(compacted, "HUGE_TAIL") {
		t.Fatal("stored summary must keep the recovery marker")
	}
	cleaned := codingPromptPreviousTurnSummary(compacted)
	if strings.Contains(cleaned, codingSubAgentRecoveryMarker) || strings.Contains(cleaned, "HUGE_TAIL") || len([]rune(cleaned)) > codingSubAgentModelSummaryMaxRunes || cleaned == "" {
		t.Fatalf("prompt summary = %d runes, marker=%v", len([]rune(cleaned)), strings.Contains(cleaned, codingSubAgentRecoveryMarker))
	}
	if codingPromptPreviousTurnSummary(codingSubAgentRecoveryMarker) != "" || codingPromptPreviousTurnSummary("\n"+codingSubAgentRecoveryMarker) != "" {
		t.Fatal("a summary that is only the recovery marker is not a deliverable")
	}
	only := stickyCodingWorkbenchMemory{TurnCount: 1, LastSummary: codingSubAgentRecoveryMarker}.prevOutputs()
	onlyMsg := (&codingSubAgentCallbacks{
		task:        &TaskItem{Index: 1, Title: "写入", RequestKind: codingRequestImplementation},
		prevOutputs: only,
	}).buildTaskUserMessage()
	if strings.Contains(strings.Join(only, "\n"), codingPreviousTurnResultPrefix) || strings.Contains(onlyMsg, codingPriorDeliverableInputRule) || strings.Contains(onlyMsg, codingSubAgentRecoveryMarker) {
		t.Fatal("marker-only summary became a deliverable")
	}
	if codingPromptPreviousTurnSummary(codingContinuationResumeNote()) != codingContinuationResumeNote() {
		t.Fatal("host note was altered on the prompt channel")
	}
	remote := buildRemoteCodingPlanStepText(nil, 1, 1, false, "follow up", nil, 2, "goal", stored, nil, nil)
	if strings.Contains(remote, codingSubAgentRecoveryMarker) || !strings.Contains(remote, "BENCH_12_5") || !strings.Contains(remote, codingPriorDeliverableInputRule) {
		t.Fatalf("remote prompt kept the recovery marker:\n%s", remote)
	}
	remoteOnly := buildRemoteCodingPlanStepText(nil, 1, 1, false, "follow up", nil, 2, "goal", codingSubAgentRecoveryMarker, nil, nil)
	if strings.Contains(remoteOnly, "Previous turn summary:") || strings.Contains(remoteOnly, codingPriorDeliverableInputRule) {
		t.Fatalf("marker-only remote summary became a deliverable:\n%s", remoteOnly)
	}
}

func TestCodingSessionPlanSurvivesBulletClip(t *testing.T) {
	planBody := strings.Repeat("计", codingSubAgentPromptBulletMaxRunes+30) + "PLAN_TAIL"
	item := codingSessionPlanPrefix + planBody
	fileLine := "Files modified earlier in this session: a.go"
	impl := &TaskItem{Index: 1, Title: "写入", Description: "把结果写进说明", RequestKind: codingRequestImplementation}
	msg := (&codingSubAgentCallbacks{task: impl, prevOutputs: []string{item, fileLine}}).buildTaskUserMessage()
	if strings.Count(msg, "PLAN_TAIL") != 1 || strings.Contains(msg, codingSubAgentRecoveryMarker) || strings.Contains(msg, codingPriorDeliverableInputRule) {
		t.Fatalf("session plan was clipped or treated as a measurement:\n%s", msg)
	}
	bulletAt := strings.Index(msg, "前置任务上下文")
	prefixAt := strings.Index(msg, codingSessionPlanPrefix)
	if bulletAt < 0 || prefixAt < bulletAt || strings.Contains(msg[bulletAt:prefixAt], "PLAN_TAIL") {
		t.Fatalf("session plan landed inside the bullet list:\n%s", msg)
	}
	only := (&codingSubAgentCallbacks{task: impl, prevOutputs: []string{item}}).buildTaskUserMessage()
	if strings.Contains(only, "前置任务上下文") || strings.Count(only, "PLAN_TAIL") != 1 || strings.Contains(only, codingPriorDeliverableInputRule) {
		t.Fatalf("session plan alone was rendered as a bullet or a measurement:\n%s", only)
	}
	op := &TaskItem{Index: 1, Title: "运行", RequestKind: codingRequestOperational}
	opMsg := (&codingSubAgentCallbacks{task: op, prevOutputs: []string{item}}).buildTaskUserMessage()
	if strings.Count(opMsg, "PLAN_TAIL") != 1 || strings.Contains(opMsg, codingPriorDeliverableInputRule) || strings.Contains(opMsg, codingSubAgentRecoveryMarker) || !strings.Contains(opMsg, "不要改代码") {
		t.Fatalf("operational prompt should show the session plan without the measurement rule:\n%s", opMsg)
	}
	sel := codingSubAgentDynamicSelectionTextWithContext(impl, "", "", []string{item})
	if strings.Contains(sel, "PLAN_TAIL") {
		t.Fatalf("dynamic selection carried the session plan:\n%s", sel)
	}
	long := strings.Repeat("计", codingSessionPlanMaxRunes+40) + "PLAN_OVER"
	stored := strings.Join((stickyCodingWorkbenchMemory{TurnCount: 1, SessionPlan: long}).prevOutputs(), "\n")
	if strings.Contains(stored, codingSubAgentRecoveryMarker) || strings.Contains(stored, "PLAN_OVER") || !strings.Contains(stored, codingSessionPlanPrefix) {
		t.Fatalf("session plan prompt channel = %q", stored)
	}
	body, ok := strings.CutPrefix(stored, "Session continuity: this is turn 2 in the same full coding workbench session.\n"+codingSessionPlanPrefix)
	if !ok || len([]rune(body)) != codingSessionPlanMaxRunes {
		t.Fatalf("session plan hard cap failed, ok=%v runes=%d", ok, len([]rune(body)))
	}
}

func TestStoredRecoveryMarkerStaysOffPromptChannels(t *testing.T) {
	impl := &TaskItem{Index: 1, Title: "写入", Description: "把结果写进说明", RequestKind: codingRequestImplementation}
	planStored := truncateRunesForSubAgent(strings.Repeat("计", codingSessionPlanMaxRunes+25)+"PLAN_STORED_TAIL", codingSessionPlanMaxRunes)
	if !strings.HasSuffix(planStored, codingSubAgentRecoveryMarker) || strings.Contains(planStored, "PLAN_STORED_TAIL") {
		t.Fatal("session-plan storage still has to keep the recovery marker")
	}
	planOut := (stickyCodingWorkbenchMemory{TurnCount: 1, SessionPlan: planStored}).prevOutputs()
	planMsg := (&codingSubAgentCallbacks{task: impl, prevOutputs: planOut}).buildTaskUserMessage()
	if strings.Contains(strings.Join(planOut, "\n"), codingSubAgentRecoveryMarker) || strings.Contains(planMsg, codingSubAgentRecoveryMarker) || strings.Contains(planMsg, codingPriorDeliverableInputRule) || !strings.Contains(planMsg, "计") {
		t.Fatalf("session plan prompt kept the stored recovery marker:\n%s", planMsg)
	}
	remotePlan := buildRemoteCodingPlanStepText(nil, 1, 1, false, "follow up", nil, 2, planStored, "", nil, nil)
	if strings.Contains(remotePlan, codingSubAgentRecoveryMarker) || !strings.Contains(remotePlan, "计") {
		t.Fatalf("remote session plan kept the recovery marker:\n%s", remotePlan)
	}

	understood := truncateRunesForSubAgent(strings.Repeat("理", 480)+"UNDERSTAND_STORED_TAIL", 400)
	if !strings.HasSuffix(understood, codingSubAgentRecoveryMarker) {
		t.Fatal("restatement storage still has to keep the recovery marker")
	}
	understoodMsg := (&codingSubAgentCallbacks{
		task:        impl,
		prevOutputs: (stickyCodingWorkbenchMemory{TurnCount: 1, RequirementRestatement: understood}).prevOutputs(),
	}).buildTaskUserMessage()
	if strings.Contains(understoodMsg, codingSubAgentRecoveryMarker) || strings.Contains(understoodMsg, codingPriorDeliverableInputRule) || !strings.Contains(understoodMsg, "理") || strings.Contains(understoodMsg, "UNDERSTAND_STORED_TAIL") {
		t.Fatalf("understanding prompt kept the stored recovery marker:\n%s", understoodMsg)
	}
	remoteUnderstanding := prependCodingRequestUnderstanding("follow up", "把结果写入说明"+codingSubAgentRecoveryMarker)
	if strings.Contains(remoteUnderstanding, codingSubAgentRecoveryMarker) || !strings.Contains(remoteUnderstanding, "把结果写入说明") {
		t.Fatalf("remote understanding kept the recovery marker: %q", remoteUnderstanding)
	}

	step := formatCodingCompletedStepResult(1, "测量", strings.Repeat("测", 80)+"STEP_BENCH\n"+codingSubAgentRecoveryMarker)
	if step == "" || strings.Contains(step, codingSubAgentRecoveryMarker) || !strings.Contains(step, "STEP_BENCH") {
		t.Fatalf("completed step carry = %q", step)
	}
	stepMsg := (&codingSubAgentCallbacks{task: impl, prevOutputs: []string{step}}).buildTaskUserMessage()
	if strings.Contains(stepMsg, codingSubAgentRecoveryMarker) || !strings.Contains(stepMsg, "STEP_BENCH") || strings.Count(stepMsg, codingPriorDeliverableInputRule) != 1 {
		t.Fatalf("completed step prompt kept the recovery marker:\n%s", stepMsg)
	}
	if formatCodingCompletedStepResult(2, "空", codingSubAgentRecoveryMarker) != "" {
		t.Fatal("a step summary that is only the recovery marker is not a result")
	}
}

func TestGoalExecutePromptDoesNotFreezePriorMeasurements(t *testing.T) {
	prev := []string{codingPreviousTurnResultPrefix + "bench result 12.5ms"}
	exec := &TaskItem{
		Index:       1,
		Title:       "执行",
		Description: "[系统续接][execute]\n完成当前步骤并记录结果",
		RequestKind: codingRequestImplementation,
	}
	prompt := buildCodingSubAgentSystemPrompt(exec, t.TempDir(), "", "", prev)
	if strings.Contains(prompt, codingPriorDeliverableInputRule) {
		t.Fatal("goal execute prompt must not freeze prior measurements")
	}
	if !strings.Contains(prompt, "本轮只执行") {
		t.Fatal("expected the goal execute contract")
	}
	plan := &TaskItem{
		Index:       1,
		Title:       "规划",
		Description: "[系统续接][plan]\n本轮只做规划",
		RequestKind: codingRequestImplementation,
	}
	planPrompt := buildCodingSubAgentSystemPrompt(plan, t.TempDir(), "", "", prev)
	if strings.Contains(planPrompt, codingPriorDeliverableInputRule) {
		t.Fatal("goal plan prompt must not freeze prior measurements")
	}
	ordinary := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 1, Title: "写入", RequestKind: codingRequestImplementation}, t.TempDir(), "", "", prev)
	if !strings.Contains(ordinary, codingPriorDeliverableInputRule) {
		t.Fatal("an ordinary implementation prompt still treats a real deliverable as input")
	}
}

func TestCodingEditsAreDocumentationOnly(t *testing.T) {
	if codingEditsAreDocumentationOnly(nil, nil) || codingEditsAreDocumentationOnly([]string{"  "}, nil) {
		t.Fatal("empty edits are not documentation-only")
	}
	if !codingEditsAreDocumentationOnly([]string{`docs\README.md`}, []string{"CHANGELOG.rst"}) {
		t.Fatal("readme and changelog should be documentation")
	}
	if codingEditsAreDocumentationOnly([]string{"README.md"}, []string{"bench.py"}) {
		t.Fatal("a created script beside a readme is not documentation-only")
	}
	if codingEditsAreDocumentationOnly([]string{"CMakeLists.txt"}, nil) {
		t.Fatal("CMakeLists.txt is build configuration")
	}
}

func TestDocumentationOnlyEditsDoNotRequireVerification(t *testing.T) {
	missing, why := summarizeSubAgentVerification([]string{"README.md"}, nil, 0)
	if missing != codingSubAgentQualityMissing {
		t.Fatalf("readme edit without a verifier is missing, got %s %s", missing, why)
	}
	status, summary := relaxDocumentationOnlyVerification(missing, why, []string{"README.md"}, nil)
	if status != codingSubAgentQualityNotNeeded {
		t.Fatalf("documentation-only missing verification should be not needed, got %s %s", status, summary)
	}
	status, summary = relaxDocumentationOnlyVerification(missing, why, []string{"README.md"}, []string{"bench.py"})
	if status != codingSubAgentQualityMissing {
		t.Fatalf("script create must keep verification, got %s %s", status, summary)
	}
	status, summary = relaxDocumentationOnlyVerification(missing, why, []string{"CMakeLists.txt"}, nil)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("build config must keep verification, got %s %s", status, summary)
	}
	failedWhy := "有 1 条验证命令未通过"
	status, summary = relaxDocumentationOnlyVerification(codingSubAgentQualityFailed, failedWhy, []string{"README.md"}, nil)
	if status != codingSubAgentQualityFailed || summary != failedWhy {
		t.Fatalf("failed verifier must stay failed, got %s %s", status, summary)
	}
	status, _ = relaxDocumentationOnlyVerification(codingSubAgentQualityNotNeeded, "", nil, nil)
	if status != codingSubAgentQualityNotNeeded {
		t.Fatal("empty edits must not be rewritten")
	}
}

func TestBuildCodingToolDefinitions_OnlyCodingTools(t *testing.T) {
	tools := buildCodingToolDefinitionsFallback()

	if len(tools) != 10 {
		t.Fatalf("expected 10 coding tools, got %d", len(tools))
	}

	expectedNames := map[string]bool{
		"Glob":           true,
		"ripgrep":        true,
		"read_file":      true,
		"write_file":     true,
		"edit_file":      true,
		"edit_lines":     true,
		"bash":           true,
		"list_directory": true,
		"git_diff":       true,
		"ocr_recognize":  true,
	}

	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if !expectedNames[name] {
			t.Errorf("unexpected tool: %s", name)
		}
		delete(expectedNames, name)
	}

	if len(expectedNames) > 0 {
		t.Errorf("missing tools: %v", expectedNames)
	}
}

func TestBuildCodingToolDefinitions_WriteFileKeepsChunkingHints(t *testing.T) {
	tools := buildCodingToolDefinitionsFallback()
	assertCodingWriteFileKeepsChunkingHints(t, tools)
	assertCodingEditToolsHaveNoContentCap(t, tools)
}
func TestBuildCodingToolDefinitions_BashDescribesSubAgentGuardrails(t *testing.T) {
	for name, tools := range map[string][]map[string]interface{}{
		"fallback": buildCodingToolDefinitionsFallback(),
		"registry": buildCodingToolDefinitionsFromRegistry(&IMMessageHandler{}),
	} {
		t.Run(name, func(t *testing.T) {
			bash := codingToolDefinitionForTest(t, tools, "bash")
			desc, _ := bash["description"].(string)
			for _, want := range []string{"read-only diagnostics", "test/build/lint/typecheck", "Do not use bash to edit files", "stage/commit/apply patches", "git_diff"} {
				if !strings.Contains(desc, want) {
					t.Fatalf("bash description missing %q: %q", want, desc)
				}
			}
		})
	}
}
func TestBuildCodingToolDefinitions_ReadFileExposesLineRangeHints(t *testing.T) {
	for name, tools := range map[string][]map[string]interface{}{
		"fallback": buildCodingToolDefinitionsFallback(),
		"registry": buildCodingToolDefinitionsFromRegistry(&IMMessageHandler{}),
	} {
		t.Run(name, func(t *testing.T) {
			readFile := codingToolDefinitionForTest(t, tools, "read_file")
			params, _ := readFile["parameters"].(map[string]interface{})
			props, _ := params["properties"].(map[string]interface{})
			offset, ok := props["offset"]
			if !ok {
				t.Fatal("read_file should expose offset for tail reads")
			}
			if got := codingToolPropTypeForTest(offset); got != "integer" {
				t.Fatalf("read_file offset type = %q, want integer", got)
			}
			desc := codingToolPropDescriptionForTest(offset)
			if !strings.Contains(desc, "last N lines") {
				t.Fatalf("read_file offset description should explain tail reads, got %q", desc)
			}
			linesDesc := codingToolPropDescriptionForTest(props["lines"])
			if !strings.Contains(linesDesc, "limit/num_lines/line_count") || !strings.Contains(linesDesc, "maximum 2000") {
				t.Fatalf("read_file lines description should expose aliases, got %q", linesDesc)
			}
			startDesc := codingToolPropDescriptionForTest(props["start_line"])
			if !strings.Contains(startDesc, "start/startLine") {
				t.Fatalf("read_file start_line description should expose aliases, got %q", startDesc)
			}
		})
	}
}

func TestBuildCodingToolDefinitionsFromRegistry_WriteFileKeepsChunkingHints(t *testing.T) {
	tools := buildCodingToolDefinitionsFromRegistry(&IMMessageHandler{})
	assertCodingWriteFileKeepsChunkingHints(t, tools)
	assertCodingEditToolsHaveNoContentCap(t, tools)
}

func TestLoopCycleBuildTools_WriteFileKeepsChunkingHints(t *testing.T) {
	cb := &loopCycleCallbacks{parent: &guiLoopCommandCallbacks{}}
	tools := cb.BuildTools("fix")
	assertCodingWriteFileKeepsChunkingHints(t, tools)

	bash := codingToolDefinitionForTest(t, tools, "bash")
	desc, _ := bash["description"].(string)
	for _, want := range []string{"read-only diagnostics", "Do not use bash to edit files", "stage/commit/apply patches", "run the verify command"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("loop cycle bash description missing %q: %q", want, desc)
		}
	}

	prompt := cb.BuildSystemPrompt("fix", true)
	if strings.Contains(prompt, "1800") {
		t.Fatalf("loop cycle prompt must not cap edit size, got %q", prompt)
	}
	if !strings.Contains(prompt, "overwrite + append") || !strings.Contains(prompt, "no length limit") {
		t.Fatalf("loop cycle prompt should keep the write_file chunk hint and an uncapped edit, got %q", prompt)
	}
	edit := codingToolDefinitionForTest(t, tools, "edit_file")
	editParams, _ := edit["parameters"].(map[string]interface{})
	editProps, _ := editParams["properties"].(map[string]interface{})
	for _, propName := range []string{"old_content", "new_content"} {
		desc := codingToolPropDescriptionForTest(editProps[propName])
		if strings.Contains(desc, "1800") || strings.Contains(strings.ToLower(desc), "split") || !strings.Contains(desc, "No length limit") {
			t.Fatalf("loop cycle edit_file %s description = %q", propName, desc)
		}
		if got := codingToolPropMaxLengthForTest(editProps[propName]); got != 0 {
			t.Fatalf("loop cycle edit_file %s maxLength = %d, want none", propName, got)
		}
	}
}

func codingToolDefinitionForTest(t *testing.T, tools []map[string]interface{}, toolName string) map[string]interface{} {
	t.Helper()
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		if name, _ := fn["name"].(string); name == toolName {
			return fn
		}
	}
	t.Fatalf("missing %s tool", toolName)
	return nil
}

func assertCodingWriteFileKeepsChunkingHints(t *testing.T, tools []map[string]interface{}) {
	t.Helper()
	writeFile := codingToolDefinitionForTest(t, tools, "write_file")
	params, _ := writeFile["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	contentDesc := codingToolPropDescriptionForTest(props["content"])
	modeDesc := codingToolPropDescriptionForTest(props["mode"])
	if !strings.Contains(contentDesc, "No length limit") {
		t.Fatalf("write_file content description should state no length limit, got %q", contentDesc)
	}
	// write_file should NOT have maxLength — removed to prevent LLM from avoiding the tool.
	if got := codingToolPropMaxLengthForTest(props["content"]); got != 0 {
		t.Fatalf("write_file content should not have maxLength, got %d", got)
	}
	if !strings.Contains(modeDesc, "overwrite") || !strings.Contains(modeDesc, "append") {
		t.Fatalf("write_file mode description should keep overwrite/append hint, got %q", modeDesc)
	}
}

func assertCodingEditToolsHaveNoContentCap(t *testing.T, tools []map[string]interface{}) {
	t.Helper()
	byName := map[string]map[string]interface{}{}
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		if name, _ := fn["name"].(string); name != "" {
			byName[name] = fn
		}
	}
	editFile := byName["edit_file"]
	if editFile == nil {
		t.Fatal("missing edit_file tool")
	}
	editDesc, _ := editFile["description"].(string)
	if strings.Contains(editDesc, "1800") || strings.Contains(strings.ToLower(editDesc), "split") {
		t.Fatalf("edit_file description must not cap or split a complete edit, got %q", editDesc)
	}
	editFileParams, _ := editFile["parameters"].(map[string]interface{})
	editFileProps, _ := editFileParams["properties"].(map[string]interface{})
	for _, propName := range []string{"old_string", "new_string"} {
		desc := codingToolPropDescriptionForTest(editFileProps[propName])
		if strings.Contains(desc, "1800") || strings.Contains(strings.ToLower(desc), "split") {
			t.Fatalf("edit_file %s description must not cap or split a complete edit, got %q", propName, desc)
		}
		if !strings.Contains(desc, "No length limit") {
			t.Fatalf("edit_file %s description = %q", propName, desc)
		}
		if got := codingToolPropMaxLengthForTest(editFileProps[propName]); got != 0 {
			t.Fatalf("edit_file %s maxLength = %d, want none", propName, got)
		}
	}
	if !strings.Contains(codingToolPropDescriptionForTest(editFileProps["old_string"]), "CR, LF, and CRLF") {
		t.Fatal("edit_file old_string must keep newline equivalence")
	}
	editLines := byName["edit_lines"]
	if editLines == nil {
		t.Fatal("missing edit_lines tool")
	}
	editLinesParams, _ := editLines["parameters"].(map[string]interface{})
	editLinesProps, _ := editLinesParams["properties"].(map[string]interface{})
	desc := codingToolPropDescriptionForTest(editLinesProps["content"])
	if strings.Contains(desc, "1800") || strings.Contains(strings.ToLower(desc), "split") || !strings.Contains(desc, "No length limit") {
		t.Fatalf("edit_lines content description = %q", desc)
	}
	if got := codingToolPropMaxLengthForTest(editLinesProps["content"]); got != 0 {
		t.Fatalf("edit_lines content maxLength = %d, want none", got)
	}
}

func codingToolPropTypeForTest(raw interface{}) string {
	switch prop := raw.(type) {
	case map[string]interface{}:
		typeName, _ := prop["type"].(string)
		return typeName
	case map[string]string:
		return prop["type"]
	default:
		return ""
	}
}
func codingToolPropDescriptionForTest(raw interface{}) string {
	switch prop := raw.(type) {
	case map[string]interface{}:
		desc, _ := prop["description"].(string)
		return desc
	case map[string]string:
		return prop["description"]
	default:
		return ""
	}
}

func codingToolPropMaxLengthForTest(raw interface{}) int {
	prop, ok := raw.(map[string]interface{})
	if !ok {
		return 0
	}
	switch v := prop["maxLength"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func TestRejectInvalidCodingSubAgentToolArgumentsGuidesChunkedRetry(t *testing.T) {
	result, rejected := rejectInvalidCodingSubAgentToolArguments("write_file", `{"path":"a.go","content":"unterminated`)
	if !rejected {
		t.Fatal("expected invalid JSON arguments to be rejected")
	}
	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("outcome = %s, want failed", result.Outcome)
	}
	if strings.Contains(result.Text, "argument parse failed") {
		t.Fatalf("should not expose generic parse failure: %q", result.Text)
	}
	if !strings.Contains(result.Text, "invalid JSON object arguments") || !strings.Contains(result.Text, "unexpected end of JSON input") || !strings.Contains(result.Text, "split it into smaller chunks") {
		t.Fatalf("result should guide valid JSON and chunked retry: %q", result.Text)
	}
}

func TestRejectInvalidCodingSubAgentToolArgumentsDetectsTruncatedLargePayload(t *testing.T) {
	result, rejected := rejectInvalidCodingSubAgentToolArguments("write_file", `{"path":"a.go","content":"`+strings.Repeat("x", 9000))
	if !rejected {
		t.Fatal("expected truncated large JSON arguments to be rejected")
	}
	if !strings.Contains(result.Text, "appears truncated") || !strings.Contains(result.Text, "smaller chunks") {
		t.Fatalf("result should include truncated/chunk guidance: %q", result.Text)
	}
}

func TestRejectInvalidCodingSubAgentToolArgumentsDetectsContentPayloadTruncation(t *testing.T) {
	result, rejected := rejectInvalidCodingSubAgentToolArguments("edit_file", `{"new_string":"func TestX(t *testing.T) {`)
	if !rejected {
		t.Fatal("expected content-bearing truncated JSON arguments to be rejected")
	}
	if !strings.Contains(result.Text, "appears truncated") || !strings.Contains(result.Text, "no content-length limit") {
		t.Fatalf("result should include truncated edit guidance: %q", result.Text)
	}
	if strings.Contains(result.Text, "1800") || strings.Contains(result.Text, "split it into smaller chunks") || strings.Contains(result.Text, "Split large write_file") {
		t.Fatalf("a truncated edit must not be told to shrink or split: %q", result.Text)
	}
}

func TestRejectInvalidCodingSubAgentToolArgumentsRejectsNonObjectJSON(t *testing.T) {
	for _, args := range []string{`[]`, `null`, `"text"`} {
		result, rejected := rejectInvalidCodingSubAgentToolArguments("read_file", args)
		if !rejected {
			t.Fatalf("expected non-object JSON arguments %s to be rejected", args)
		}
		if strings.Contains(result.Text, "argument parse failed") {
			t.Fatalf("should not expose generic parse failure for %s: %q", args, result.Text)
		}
		if !strings.Contains(result.Text, "invalid JSON object arguments") {
			t.Fatalf("result should explain JSON object arguments for %s: %q", args, result.Text)
		}
	}
}

func TestCodingSubAgentToolArgumentErrorsIncludeValidExamples(t *testing.T) {
	jsonResult := invalidCodingSubAgentToolArgumentsResult("write_file", `{"path":"a.go","content":"unterminated`, fmt.Errorf("unexpected end of JSON input"))
	if !strings.Contains(jsonResult.Text, "Example valid arguments:") || !strings.Contains(jsonResult.Text, `{"path":"src/new_file.go","content":"package main\n"}`) {
		t.Fatalf("invalid JSON error should include a write_file example, got %q", jsonResult.Text)
	}

	missing := missingCodingSubAgentRequiredArgumentResult("read_file", "path")
	if !strings.Contains(missing.Text, "Example valid arguments:") || !strings.Contains(missing.Text, `{"path":"src/main.go"}`) {
		t.Fatalf("missing argument error should include a read_file example, got %q", missing.Text)
	}

	typeErr := invalidCodingSubAgentArgumentTypeResult("list_directory", "path", "string", "number", "a JSON string")
	if !strings.Contains(typeErr.Text, "Example valid arguments:") || !strings.Contains(typeErr.Text, `{"path":"."}`) {
		t.Fatalf("type error should include a list_directory example, got %q", typeErr.Text)
	}
	if !strings.Contains(typeErr.Text, "dir/directory/root -> path") || !strings.Contains(typeErr.Text, "filename/target_path") {
		t.Fatalf("list_directory argument error should include path and directory alias recovery hints, got %q", typeErr.Text)
	}

	editMissing := missingCodingSubAgentRequiredArgumentResult("edit_file", "old_string")
	if !strings.Contains(editMissing.Text, "old_content/find/search -> old_string") ||
		!strings.Contains(editMissing.Text, "new_content/replace/replacement -> new_string") ||
		!strings.Contains(editMissing.Text, "filename/target_path") {
		t.Fatalf("edit_file argument error should include edit alias recovery hints, got %q", editMissing.Text)
	}

	allowed := invalidCodingSubAgentArgumentAllowedValuesResult("edit_lines", "operation", "move", []string{"replace", "insert", "delete"})
	if !strings.Contains(allowed.Text, "Example valid arguments:") || !strings.Contains(allowed.Text, `{"path":"src/main.go","operation":"replace"`) {
		t.Fatalf("allowed-values error should include an edit_lines example, got %q", allowed.Text)
	}
	if !strings.Contains(allowed.Text, "action/op -> operation") || !strings.Contains(allowed.Text, "start/startLine -> start_line") {
		t.Fatalf("edit_lines argument error should include alias recovery hints, got %q", allowed.Text)
	}

	skillTypeErr := invalidCodingSubAgentArgumentTypeResult("manage_skill", "args", "object", "string", "a JSON object")
	if !strings.Contains(skillTypeErr.Text, `{"action":"run","name":"skill-name","args":{"input":"task-specific instructions"}}`) {
		t.Fatalf("manage_skill type error should include args object example, got %q", skillTypeErr.Text)
	}

	mcpMissing := missingCodingSubAgentRequiredArgumentResult("call_mcp_tool", "server_id")
	if !strings.Contains(mcpMissing.Text, "server/server_name -> server_id") || !strings.Contains(mcpMissing.Text, "args/params/input -> arguments") {
		t.Fatalf("call_mcp_tool argument error should include alias recovery hints, got %q", mcpMissing.Text)
	}
}

func TestCodingSubAgentEmptyToolArgumentsNormalizeToObject(t *testing.T) {
	if got := normalizeCodingSubAgentToolArguments(""); got != "{}" {
		t.Fatalf("empty args normalize to %q, want {}", got)
	}
	if got := normalizeCodingSubAgentToolArguments(" \n\t "); got != "{}" {
		t.Fatalf("blank args normalize to %q, want {}", got)
	}

	cb := &codingSubAgentCallbacks{}
	result := cb.executeToolWithOutcome("read_file", "")
	if strings.Contains(result.Text, "argument parse failed") || strings.Contains(result.Text, "unexpected end of JSON input") {
		t.Fatalf("empty arguments should not surface JSON parse failure: %q", result.Text)
	}
}

func TestCodingSubAgentToolArgumentAliasesNormalizeCommonModelFields(t *testing.T) {
	normalized := normalizeCodingSubAgentToolArgumentsForTool("bash", `{"command":"go test ./gui","work_dir":"gui","cwd":"ignored"}`)
	var bashArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &bashArgs); err != nil {
		t.Fatalf("normalized bash args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := bashArgs["working_dir"].(string); got != "gui" {
		t.Fatalf("bash work_dir alias should populate working_dir, got %#v from %s", bashArgs, normalized)
	}
	if _, ok := bashArgs["work_dir"]; ok {
		t.Fatalf("bash work_dir alias should be removed after normalization: %#v", bashArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("edit_file", `{"path":"main.go","old_content":"old","new_content":"new"}`)
	var editArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &editArgs); err != nil {
		t.Fatalf("normalized edit_file args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := editArgs["old_string"].(string); got != "old" {
		t.Fatalf("edit_file old_content alias should populate old_string, got %#v from %s", editArgs, normalized)
	}
	if got, _ := editArgs["new_string"].(string); got != "new" {
		t.Fatalf("edit_file new_content alias should populate new_string, got %#v from %s", editArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("edit_file", `{"path":"main.go","find":"old","replace":"new"}`)
	editArgs = nil
	if err := json.Unmarshal([]byte(normalized), &editArgs); err != nil {
		t.Fatalf("normalized edit_file find/replace args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := editArgs["old_string"].(string); got != "old" {
		t.Fatalf("edit_file find alias should populate old_string, got %#v from %s", editArgs, normalized)
	}
	if got, _ := editArgs["new_string"].(string); got != "new" {
		t.Fatalf("edit_file replace alias should populate new_string, got %#v from %s", editArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("edit_file", `{"path":"main.go","search":"old","replacement":"new"}`)
	editArgs = nil
	if err := json.Unmarshal([]byte(normalized), &editArgs); err != nil {
		t.Fatalf("normalized edit_file search/replacement args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := editArgs["old_string"].(string); got != "old" {
		t.Fatalf("edit_file search alias should populate old_string, got %#v from %s", editArgs, normalized)
	}
	if got, _ := editArgs["new_string"].(string); got != "new" {
		t.Fatalf("edit_file replacement alias should populate new_string, got %#v from %s", editArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("edit_file", `{"path":"main.go","old_string":"canonical","old_content":"alias","new_string":"done"}`)
	editArgs = nil
	if err := json.Unmarshal([]byte(normalized), &editArgs); err != nil {
		t.Fatalf("normalized edit_file canonical args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := editArgs["old_string"].(string); got != "canonical" {
		t.Fatalf("canonical old_string should not be overwritten by alias, got %#v", editArgs)
	}
	if _, ok := editArgs["old_content"]; ok {
		t.Fatalf("edit_file old_content alias should be removed when canonical is present: %#v", editArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("grep_search", `{"query":"TODO","file_path":"gui"}`)
	var grepArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &grepArgs); err != nil {
		t.Fatalf("normalized grep_search args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := grepArgs["pattern"].(string); got != "TODO" {
		t.Fatalf("grep_search query alias should populate pattern, got %#v from %s", grepArgs, normalized)
	}
	if got, _ := grepArgs["path"].(string); got != "gui" {
		t.Fatalf("grep_search file_path alias should populate path, got %#v from %s", grepArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("read_file", `{"file":"main.go","path":"canonical.go"}`)
	var readArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &readArgs); err != nil {
		t.Fatalf("normalized read_file args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := readArgs["path"].(string); got != "canonical.go" {
		t.Fatalf("canonical path should not be overwritten by file alias, got %#v", readArgs)
	}
	if _, ok := readArgs["file"]; ok {
		t.Fatalf("read_file file alias should be removed when canonical is present: %#v", readArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("read_file", `{"path":"main.go","limit":40,"start":12}`)
	readArgs = nil
	if err := json.Unmarshal([]byte(normalized), &readArgs); err != nil {
		t.Fatalf("normalized read_file range args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := readArgs["lines"].(float64); got != 40 {
		t.Fatalf("read_file limit alias should populate lines, got %#v from %s", readArgs, normalized)
	}
	if got, _ := readArgs["start_line"].(float64); got != 12 {
		t.Fatalf("read_file start alias should populate start_line, got %#v from %s", readArgs, normalized)
	}
	if _, ok := readArgs["limit"]; ok {
		t.Fatalf("read_file limit alias should be removed after normalization: %#v", readArgs)
	}
	if _, ok := readArgs["start"]; ok {
		t.Fatalf("read_file start alias should be removed after normalization: %#v", readArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("read_file", `{"path":"main.go","lines":20,"limit":40,"start_line":3,"start":12}`)
	readArgs = nil
	if err := json.Unmarshal([]byte(normalized), &readArgs); err != nil {
		t.Fatalf("normalized canonical read_file range args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := readArgs["lines"].(float64); got != 20 {
		t.Fatalf("canonical read_file lines should not be overwritten by limit alias, got %#v", readArgs)
	}
	if got, _ := readArgs["start_line"].(float64); got != 3 {
		t.Fatalf("canonical read_file start_line should not be overwritten by start alias, got %#v", readArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("write_file", `{"target_path":"generated.go","content":"package main\n"}`)
	var writeArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &writeArgs); err != nil {
		t.Fatalf("normalized write_file args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := writeArgs["path"].(string); got != "generated.go" {
		t.Fatalf("write_file target_path alias should populate path, got %#v from %s", writeArgs, normalized)
	}
	if _, ok := writeArgs["target_path"]; ok {
		t.Fatalf("write_file target_path alias should be removed after normalization: %#v", writeArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("list_directory", `{"directory":"src"}`)
	var listArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &listArgs); err != nil {
		t.Fatalf("normalized list_directory args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := listArgs["path"].(string); got != "src" {
		t.Fatalf("list_directory directory alias should populate path, got %#v from %s", listArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("Glob", `{"glob":"**/*.go","root":"src"}`)
	var globArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &globArgs); err != nil {
		t.Fatalf("normalized Glob args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := globArgs["path"].(string); got != "src" {
		t.Fatalf("Glob root alias should populate path, got %#v from %s", globArgs, normalized)
	}

	// The registry schema advertises glob_pattern as pattern's alias, so the
	// executor must accept it too instead of rejecting the call as missing
	// pattern (observed on 2026-12-03: Glob {"glob_pattern":"**/*"} failed).
	normalized = normalizeCodingSubAgentToolArgumentsForTool("Glob", `{"glob_pattern":"**/*","path":"E:\\testprj\\plugin-test"}`)
	globArgs = nil
	if err := json.Unmarshal([]byte(normalized), &globArgs); err != nil {
		t.Fatalf("normalized glob_pattern Glob args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := globArgs["pattern"].(string); got != "**/*" {
		t.Fatalf("Glob glob_pattern alias should populate pattern, got %#v from %s", globArgs, normalized)
	}
	if _, ok := globArgs["glob_pattern"]; ok {
		t.Fatalf("Glob glob_pattern alias should be removed after normalization: %#v", globArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("read_file", `{"directory":"src"}`)
	readArgs = nil
	if err := json.Unmarshal([]byte(normalized), &readArgs); err != nil {
		t.Fatalf("normalized read_file directory args should be valid JSON: %v; %s", err, normalized)
	}
	if _, ok := readArgs["path"]; ok {
		t.Fatalf("read_file should not treat directory alias as file path, got %#v", readArgs)
	}
	if got, _ := readArgs["directory"].(string); got != "src" {
		t.Fatalf("read_file should preserve unsupported directory argument for validation, got %#v", readArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("edit_lines", `{"file":"main.go","action":"update","startLine":2,"endLine":3,"content":"replacement"}`)
	var editLinesArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &editLinesArgs); err != nil {
		t.Fatalf("normalized edit_lines args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := editLinesArgs["path"].(string); got != "main.go" {
		t.Fatalf("edit_lines file alias should populate path, got %#v from %s", editLinesArgs, normalized)
	}
	if got, _ := editLinesArgs["operation"].(string); got != "replace" {
		t.Fatalf("edit_lines action value should normalize to replace, got %#v from %s", editLinesArgs, normalized)
	}
	if got, _ := editLinesArgs["start_line"].(float64); got != 2 {
		t.Fatalf("edit_lines startLine alias should populate start_line, got %#v from %s", editLinesArgs, normalized)
	}
	if got, _ := editLinesArgs["end_line"].(float64); got != 3 {
		t.Fatalf("edit_lines endLine alias should populate end_line, got %#v from %s", editLinesArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("call_mcp_tool", `{"server":"browser","tool":"screenshot","params":{"fullPage":true}}`)
	var mcpArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &mcpArgs); err != nil {
		t.Fatalf("normalized call_mcp_tool args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := mcpArgs["server_id"].(string); got != "browser" {
		t.Fatalf("call_mcp_tool server alias should populate server_id, got %#v from %s", mcpArgs, normalized)
	}
	if got, _ := mcpArgs["tool_name"].(string); got != "screenshot" {
		t.Fatalf("call_mcp_tool tool alias should populate tool_name, got %#v from %s", mcpArgs, normalized)
	}
	if arguments, _ := mcpArgs["arguments"].(map[string]interface{}); arguments == nil || arguments["fullPage"] != true {
		t.Fatalf("call_mcp_tool params alias should populate arguments, got %#v from %s", mcpArgs, normalized)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("call_mcp_tool", `{"server":"alias","server_id":"canonical","tool":"alias_tool","tool_name":"canonical_tool","args":{"bad":true},"arguments":{"ok":true}}`)
	var canonicalMCPArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &canonicalMCPArgs); err != nil {
		t.Fatalf("normalized canonical call_mcp_tool args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := canonicalMCPArgs["server_id"].(string); got != "canonical" {
		t.Fatalf("canonical server_id should not be overwritten by alias, got %#v", canonicalMCPArgs)
	}
	if got, _ := canonicalMCPArgs["tool_name"].(string); got != "canonical_tool" {
		t.Fatalf("canonical tool_name should not be overwritten by alias, got %#v", canonicalMCPArgs)
	}
	if arguments, _ := canonicalMCPArgs["arguments"].(map[string]interface{}); arguments == nil || arguments["ok"] != true {
		t.Fatalf("canonical arguments should not be overwritten by alias, got %#v", canonicalMCPArgs)
	}
	if _, ok := canonicalMCPArgs["server"]; ok {
		t.Fatalf("call_mcp_tool server alias should be removed when canonical is present: %#v", canonicalMCPArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("coding_knowledge_search", `{"question":"how does task execution work?"}`)
	var knowledgeArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &knowledgeArgs); err != nil {
		t.Fatalf("normalized coding_knowledge_search args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := knowledgeArgs["query"].(string); got != "how does task execution work?" {
		t.Fatalf("coding_knowledge_search question alias should populate query, got %#v from %s", knowledgeArgs, normalized)
	}
	if _, ok := knowledgeArgs["question"]; ok {
		t.Fatalf("coding_knowledge_search question alias should be removed after normalization: %#v", knowledgeArgs)
	}

	normalized = normalizeCodingSubAgentToolArgumentsForTool("knowledge_search", `{"query":"canonical","keywords":"alias"}`)
	var projectKnowledgeArgs map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &projectKnowledgeArgs); err != nil {
		t.Fatalf("normalized knowledge_search args should be valid JSON: %v; %s", err, normalized)
	}
	if got, _ := projectKnowledgeArgs["query"].(string); got != "canonical" {
		t.Fatalf("canonical knowledge_search query should not be overwritten by alias, got %#v", projectKnowledgeArgs)
	}
	if _, ok := projectKnowledgeArgs["keywords"]; ok {
		t.Fatalf("knowledge_search keywords alias should be removed when canonical is present: %#v", projectKnowledgeArgs)
	}
}

func TestCodingSubAgentGlobAcceptsAdvertisedGlobPatternAlias(t *testing.T) {
	// The rendered schema advertises glob_pattern as pattern's alias, so the
	// executor must keep accepting it. Pin both sides of that contract.
	props, _, ok := agent.OverlayCoreToolSchema("Glob", nil)
	if !ok {
		t.Fatal("core Glob schema is not registered")
	}
	if _, advertised := props["glob_pattern"]; !advertised {
		t.Fatal("Glob schema no longer advertises glob_pattern; keep the executor alias and this test in sync")
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: dir}}

	args := fmt.Sprintf(`{"glob_pattern":"**/*.go","path":%q}`, dir)
	result := cb.executeToolWithOutcome("Glob", args)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("Glob with the schema-advertised glob_pattern alias outcome = %q, want success; result=%s", result.Outcome, result.Text)
	}
	if strings.Contains(result.Text, "missing required argument") {
		t.Fatalf("glob_pattern alias must normalize to pattern before required-argument validation, got %q", result.Text)
	}
	if !strings.Contains(result.Text, "main.go") {
		t.Fatalf("glob_pattern alias should still match files, got %q", result.Text)
	}
}

func TestRemoteCodingSubAgentToolArgumentAliasesNormalizeCommonModelFields(t *testing.T) {
	args := map[string]interface{}{
		"file":        "app/main.go",
		"old_string":  "old text",
		"replacement": "new text",
	}
	if !applyRemoteCodingSubAgentToolArgumentAliases("ssh_edit_file", args) {
		t.Fatalf("ssh_edit_file aliases should report a change")
	}
	if got, _ := args["path"].(string); got != "app/main.go" {
		t.Fatalf("ssh_edit_file file alias should populate path, got %#v", args)
	}
	if got, _ := args["old_str"].(string); got != "old text" {
		t.Fatalf("ssh_edit_file old_string alias should populate old_str, got %#v", args)
	}
	if got, _ := args["new_str"].(string); got != "new text" {
		t.Fatalf("ssh_edit_file replacement alias should populate new_str, got %#v", args)
	}
	for _, alias := range []string{"file", "old_string", "replacement"} {
		if _, ok := args[alias]; ok {
			t.Fatalf("ssh_edit_file alias %q should be removed after normalization: %#v", alias, args)
		}
	}

	args = map[string]interface{}{
		"path":        "canonical.go",
		"target_path": "alias.go",
		"old_str":     "canonical old",
		"find":        "alias old",
		"new_str":     "canonical new",
		"replace":     "alias new",
	}
	if !applyRemoteCodingSubAgentToolArgumentAliases("ssh_edit_file", args) {
		t.Fatalf("ssh_edit_file canonical/alias mix should report a change")
	}
	if got, _ := args["path"].(string); got != "canonical.go" {
		t.Fatalf("canonical path should not be overwritten by alias, got %#v", args)
	}
	if got, _ := args["old_str"].(string); got != "canonical old" {
		t.Fatalf("canonical old_str should not be overwritten by alias, got %#v", args)
	}
	if got, _ := args["new_str"].(string); got != "canonical new" {
		t.Fatalf("canonical new_str should not be overwritten by alias, got %#v", args)
	}
	for _, alias := range []string{"target_path", "find", "replace"} {
		if _, ok := args[alias]; ok {
			t.Fatalf("ssh_edit_file alias %q should be removed when canonical is present: %#v", alias, args)
		}
	}

	args = map[string]interface{}{"directory": "src"}
	if !applyRemoteCodingSubAgentToolArgumentAliases("ssh_list_dir", args) {
		t.Fatalf("ssh_list_dir directory alias should report a change")
	}
	if got, _ := args["path"].(string); got != "src" {
		t.Fatalf("ssh_list_dir directory alias should populate path, got %#v", args)
	}

	args = map[string]interface{}{"command": "go test ./gui", "cwd": "gui"}
	if !applyRemoteCodingSubAgentToolArgumentAliases("ssh_bash", args) {
		t.Fatalf("ssh_bash cwd alias should report a change")
	}
	if got, _ := args["working_dir"].(string); got != "gui" {
		t.Fatalf("ssh_bash cwd alias should populate working_dir, got %#v", args)
	}

	args = map[string]interface{}{"id": "task-123"}
	if !applyRemoteCodingSubAgentToolArgumentAliases("ssh_check_task", args) {
		t.Fatalf("ssh_check_task id alias should report a change")
	}
	if got, _ := args["task_id"].(string); got != "task-123" {
		t.Fatalf("ssh_check_task id alias should populate task_id, got %#v", args)
	}

	args = map[string]interface{}{"question": "vector index"}
	if !applyRemoteCodingSubAgentToolArgumentAliases("knowledge_search", args) {
		t.Fatalf("knowledge_search question alias should report a change")
	}
	if got, _ := args["query"].(string); got != "vector index" {
		t.Fatalf("knowledge_search question alias should populate query, got %#v", args)
	}
}

func TestRemoteCodingSubAgentEmptyToolArgumentsNormalizeToObject(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{}}
	result := cb.executeRemoteTool("ssh_list_dir", "")
	if strings.Contains(result, "参数解析失败") || strings.Contains(result, "unexpected end of JSON input") {
		t.Fatalf("empty remote arguments should not surface JSON parse failure: %q", result)
	}
	if !strings.Contains(result, "handler unavailable") {
		t.Fatalf("empty remote arguments should parse and reach handler validation, got %q", result)
	}
}

func TestRemoteCodingSubAgentResolvePathKeepsRelativePathWhenProjectDirMissing(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{}}
	if got := cb.resolvePath("src/main.go"); got != "src/main.go" {
		t.Fatalf("relative path without project dir should stay relative, got %q", got)
	}
	cb.agent.projectDir = "/repo/project/"
	if got := cb.resolvePath("src/main.go"); got != "/repo/project/src/main.go" {
		t.Fatalf("relative path should resolve under trimmed project dir, got %q", got)
	}
	if got := cb.resolvePath("/tmp/main.go"); got != "/tmp/main.go" {
		t.Fatalf("absolute path should stay absolute, got %q", got)
	}
}

func TestRemoteCodingSubAgentDefaultWorkingDirFallsBackToWorkDir(t *testing.T) {
	var nilCB *remoteCodingCallbacks
	if got := nilCB.defaultRemoteWorkingDir(); got != "." {
		t.Fatalf("nil callback default dir = %q, want .", got)
	}

	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{workDir: "/repo/work"}}
	if got := cb.defaultRemoteWorkingDir(); got != "/repo/work" {
		t.Fatalf("default dir should use workDir when projectDir is missing, got %q", got)
	}
	cb.agent.projectDir = "/repo/project"
	if got := cb.defaultRemoteWorkingDir(); got != "/repo/project" {
		t.Fatalf("default dir should prefer projectDir over workDir, got %q", got)
	}
}

func TestRemoteWriteFileResultRequiresExplicitOK(t *testing.T) {
	success := remoteWriteFileResult("/repo/main.py", 12, "OK\n", false)
	if !strings.Contains(success, "已写入 /repo/main.py") || !strings.Contains(success, "12 bytes") || !strings.Contains(success, "created=false") || !strings.Contains(success, "覆盖了已有文件") {
		t.Fatalf("write result should report success when command prints OK, got %q", success)
	}
	created := remoteWriteFileResult("/repo/new.py", 8, "OK created=true\n", false)
	if !strings.Contains(created, "created=true") || !strings.Contains(created, "新文件") {
		t.Fatalf("write result should preserve created=true from explicit OK line, got %q", created)
	}
	chunked := remoteWriteFileResult("/repo/main.py", 40000, "OK\n", true)
	if !strings.Contains(chunked, "chunked") {
		t.Fatalf("chunked write result should mention chunked success, got %q", chunked)
	}
	for _, result := range []string{
		"",
		"ERROR: permission denied",
		"remote coding subagent: handler unavailable",
		"python3: command not found",
		"Traceback (most recent call last):",
		"log: OK but write was skipped",
		"prefix OK created=true",
		"OK-ish",
		"OK created=maybe",
		"ok created=true",
	} {
		got := remoteWriteFileResult("/repo/main.py", 12, result, false)
		if !strings.HasPrefix(got, "写入失败:") {
			t.Fatalf("write result for %q should fail closed, got %q", result, got)
		}
	}
}

func TestRemoteEditFileResultRequiresExplicitOK(t *testing.T) {
	success := remoteEditFileResult("/repo/main.py", "OK: replaced 1 occurrence\n")
	if !strings.Contains(success, "已编辑 /repo/main.py") {
		t.Fatalf("edit result should report success when command prints OK, got %q", success)
	}
	for _, result := range []string{
		"",
		"ERROR: old_str not found in file",
		"remote coding subagent: handler unavailable",
		"python3: command not found",
		"Traceback (most recent call last):",
		"replaced 1 occurrence",
		"log OK: replaced 1 occurrence",
		"OK: skipped replacement",
		"OK: replaced 0 occurrences",
		"OK: replaced 2 occurrences",
	} {
		got := remoteEditFileResult("/repo/main.py", result)
		if !strings.HasPrefix(got, "编辑失败:") {
			t.Fatalf("edit result for %q should fail closed, got %q", result, got)
		}
	}
	notFound := remoteEditFileResult("/repo/main.py", "ERROR: old_str not found in file")
	if !strings.Contains(notFound, "先 ssh_read_file") || !strings.Contains(notFound, "重试 ssh_edit_file") || strings.Contains(notFound, "覆盖已有文件") {
		t.Fatalf("missing old_str should tell the model to re-read and retry edit, got %q", notFound)
	}
	ambiguous := remoteEditFileResult("/repo/main.py", "ERROR: old_str matches 2 locations (must be unique)")
	if !strings.Contains(ambiguous, "唯一匹配") || !strings.Contains(ambiguous, "不要改用 ssh_write_file") {
		t.Fatalf("ambiguous old_str should tell the model to narrow the match, got %q", ambiguous)
	}
	missing := remoteEditFileResult("/repo/main.py", "ERROR: file not found: /repo/main.py")
	if !strings.Contains(missing, "新建用 ssh_write_file") {
		t.Fatalf("missing file should point at ssh_write_file for creation, got %q", missing)
	}
	transport := remoteEditFileResult("/repo/main.py", "remote coding subagent: handler unavailable")
	if strings.Contains(transport, "ssh_read_file") || strings.Contains(transport, "ssh_write_file") {
		t.Fatalf("transport failure should not add an edit-recovery hint, got %q", transport)
	}
}

func TestRemoteCodingSubAgentResultFromLoopResultPreservesNonSuccessStates(t *testing.T) {
	result := remoteCodingSubAgentResultFromLoopResult(agent.LoopResult{
		Error:      "cancelled during LLM retry",
		Text:       "partial",
		Iterations: 2,
		ToolCalls:  3,
	})
	if result.Status != "cancelled" || result.Error != "cancelled during LLM retry" || result.Summary != "partial" || result.Iterations != 2 || result.ToolCalls != 3 {
		t.Fatalf("cancelled loop result should preserve cancellation metadata, got %#v", result)
	}

	result = remoteCodingSubAgentResultFromLoopResult(agent.LoopResult{
		Text:      "工具 bash 连续失败 12 次，已停止执行。",
		HardExit:  true,
		ToolCalls: 12,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "hard exit") || result.ToolCalls != 12 {
		t.Fatalf("hard-exit loop result should be failed, got %#v", result)
	}

	result = remoteCodingSubAgentResultFromLoopResult(agent.LoopResult{
		Text:    "[ask_user] Need approval",
		AskUser: &agent.AskUserRequest{Question: "Proceed?"},
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "requires user input") {
		t.Fatalf("ask-user loop result should be failed for remote autonomous task, got %#v", result)
	}

	result = remoteCodingSubAgentResultFromLoopResult(agent.LoopResult{Text: " \n\t", Iterations: 1})
	if result.Status != "failed" || !strings.Contains(result.Error, "empty summary") {
		t.Fatalf("empty remote loop summary should be failed, got %#v", result)
	}

	result = remoteCodingSubAgentResultFromLoopResult(agent.LoopResult{Text: "done", Iterations: 1})
	if result.Status != "failed" || !strings.Contains(result.Error, "without using tools") {
		t.Fatalf("remote loop result without tool evidence should fail, got %#v", result)
	}

	result = remoteCodingSubAgentResultFromLoopResult(agent.LoopResult{Text: "done", ToolCalls: 1})
	if result.Status != "success" || result.Summary != "done" || result.Error != "" {
		t.Fatalf("normal loop result with tool evidence should remain success, got %#v", result)
	}
}

func TestRemoteCodingSubAgentMaintenanceOutcomeHidesCodingEngineName(t *testing.T) {
	agent := &RemoteCodingSubAgent{maintenance: true}
	out := &RemoteCodingSubAgentResult{
		Error:   "RemoteCodingSubAgent project context is incomplete",
		Summary: "Remote coding SubAgent did not complete the remote check.",
	}
	agent.normalizeUserFacingTaskOutcome(out)
	if strings.Contains(strings.ToLower(out.Error+out.Summary), "remote coding") || strings.Contains(out.Error+out.Summary, "RemoteCodingSubAgent") {
		t.Fatalf("maintenance outcome exposed coding engine name: %#v", out)
	}
	if !strings.Contains(out.Error, "远程维护") || !strings.Contains(out.Summary, "远程维护") {
		t.Fatalf("maintenance outcome = %#v, want maintenance wording", out)
	}

	standard := &RemoteCodingSubAgentResult{Error: "remote coding subagent: handler unavailable"}
	(&RemoteCodingSubAgent{}).normalizeUserFacingTaskOutcome(standard)
	if standard.Error != "remote coding subagent: handler unavailable" {
		t.Fatalf("standard outcome should preserve existing wording, got %q", standard.Error)
	}
}

func TestRemoteCodingSubAgentVerificationGateRequiresPostEditVerification(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 2,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "verification command") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" {
		t.Fatalf("remote file changes without verification should fail, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 4,
	})
	if result.Status != "success" || result.Error != "" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" || !strings.Contains(result.VerificationSummary, "验证命令") {
		t.Fatalf("remote post-edit verification should pass, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 3,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "before the final edit") {
		t.Fatalf("remote verification before final edit should fail, got %#v", result)
	}
}

func TestRemoteCreatedFileContextEvidenceMatchesLocalGreenfieldRule(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/main.cpp", true)
	cb.trackRemoteFileRead("/repo/main.cpp")
	cb.trackRemoteCommand("g++ -o app main.cpp", "/repo", "build succeeded", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.cpp | 1 +", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{Status: "success", Summary: "created file", ToolCalls: 4})
	if result.Status != "failed" || !strings.Contains(result.Error, "created files without inspection") {
		t.Fatalf("non-greenfield remote creation needs context evidence, got %#v", result)
	}

	cb = &remoteCodingCallbacks{workspaceWasEmptyAtStart: true}
	cb.trackRemoteFileChanged("/repo/main.cpp", true)
	cb.trackRemoteFileRead("/repo/main.cpp")
	cb.trackRemoteCommand("g++ -o app main.cpp", "/repo", "build succeeded", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.cpp | 1 +", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{Status: "success", Summary: "created file", ToolCalls: 4})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed {
		t.Fatalf("remote greenfield creation should accept frozen empty-workspace evidence, got %#v", result)
	}
}

func TestRemoteWorkspaceBootstrapCapturesPreCreationState(t *testing.T) {
	command := remoteCodingWorkspaceBootstrapCommand("/repo/new project")
	if !strings.Contains(command, remoteCodingWorkspaceEmptyMarker) || !strings.Contains(command, "mkdir -p --") || strings.Contains(command, "2>/dev/null") || !strings.Contains(command, "! -name .git") {
		t.Fatalf("bootstrap command must emit the empty-workspace marker without suppressed errors: %q", command)
	}
	if !remoteCodingWorkspaceWasEmptyFromBootstrap("" + remoteCodingWorkspaceEmptyMarker + "1\nEXIT: 0") {
		t.Fatal("empty marker must be parsed before bootstrap creates files")
	}
	if remoteCodingWorkspaceWasEmptyFromBootstrap(remoteCodingWorkspaceEmptyMarker + "0\nEXIT: 0") {
		t.Fatal("non-empty marker must not be treated as greenfield")
	}
	if remoteCodingWorkspaceWasEmptyFromBootstrap(remoteCodingWorkspaceEmptyMarker + remoteCodingWorkspaceUnknownMarker + "\nEXIT: 0") {
		t.Fatal("unknown marker must not grant greenfield context evidence")
	}
	if remoteCodingWorkspaceWasEmptyFromBootstrap("EXIT: 0") {
		t.Fatal("missing marker must not grant greenfield context evidence")
	}
}

func TestRemoteVerificationRecoveryUsesSharedCleanVerifier(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/snake.cpp")
	cb.trackRemoteFileChanged("/repo/snake.cpp", false)
	cb.trackRemoteFileRead("/repo/snake.cpp")
	cb.trackRemoteCommand(`g++ -std=c++11 -o snake snake.cpp 2>&1; echo "Exit code: $?"`, "/repo", "EXIT: 0", true)
	if got := recoverableSubAgentVerificationCommand(cb.commandsRun, cb.lastEditSeq); got != `g++ -std=c++11 -o snake snake.cpp` {
		t.Fatalf("remote wrapper recovery command = %q", got)
	}

	// The completion hook invokes sshBash in production. This assertion proves
	// the remote audit accepts the direct command it records afterwards, using
	// the same shared classifier as local coding.
	cb.trackRemoteCommand(`g++ -std=c++11 -o snake snake.cpp`, "/repo", "EXIT: 0", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " snake.cpp | 2 +-", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status: "success", Summary: "changed file", ToolCalls: 5,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed {
		t.Fatalf("shared recovered verifier should satisfy remote quality gate, got %#v", result)
	}
}

func TestCountCodingWorkbenchStepOutcomes(t *testing.T) {
	passed, failed, skipped, blocked := countCodingWorkbenchStepOutcomes([]codingWorkbenchStepStatus{
		{Index: 1, Status: codingStepPassed},
		{Index: 2, Status: codingStepFailed},
		{Index: 3, Status: codingStepSkipped},
		{Index: 4, Status: codingStepVerifyFail},
		{Index: 5, Status: codingStepPending},
		{Index: 6, Status: codingStepRunning},
		{Index: 7, Status: codingStepBlocked},
	})
	if passed != 1 || failed != 2 || skipped != 1 || blocked != 1 {
		t.Fatalf("got passed=%d failed=%d skipped=%d blocked=%d", passed, failed, skipped, blocked)
	}
}

func TestFormatRemoteCodingPlanStatusText(t *testing.T) {
	cases := []struct {
		name                               string
		planned                            bool
		status                             string
		total, passed, failed, skip, block int
		wantContains                       string
	}{
		{"full success", true, "success", 6, 6, 0, 0, 0, "远程编程完成（已按 6 步计划执行）"},
		{"partial success no fail", true, "success", 6, 2, 0, 0, 0, "部分完成"},
		{"failed mid plan", true, "failed", 6, 1, 1, 4, 0, "未完成（通过 1/6，失败 1，跳过 4，阻塞 0）"},
		{"only skipped", true, "failed", 6, 0, 0, 6, 0, "未完成（通过 0/6，失败 0，跳过 6，阻塞 0）"},
		{"blocked steps", true, "failed", 6, 1, 1, 0, 4, "未完成（通过 1/6，失败 1，跳过 0，阻塞 4）"},
		{"unplanned success", false, "success", 0, 0, 0, 0, 0, "远程编程完成"},
		{"unplanned fail", false, "failed", 0, 0, 0, 0, 0, "远程编程未完成"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatRemoteCodingPlanStatusText(tc.planned, tc.status, tc.total, tc.passed, tc.failed, tc.skip, tc.block)
			if !strings.Contains(got, tc.wantContains) {
				t.Fatalf("got %q want substring %q", got, tc.wantContains)
			}
		})
	}
}

func TestFormatRemoteCodingPlanIncompleteNote(t *testing.T) {
	if note := formatRemoteCodingPlanIncompleteNote(6, 6, 0, 0); note != "" {
		t.Fatalf("full complete should have empty note, got %q", note)
	}
	if note := formatRemoteCodingPlanIncompleteNote(0, 0, 0, 0); note != "" {
		t.Fatalf("empty plan should have empty note, got %q", note)
	}
	note := formatRemoteCodingPlanIncompleteNote(6, 1, 1, 4)
	if !strings.Contains(note, "失败") || !strings.Contains(note, "跳过") {
		t.Fatalf("failed+skipped note: %q", note)
	}
	note = formatRemoteCodingPlanIncompleteNote(6, 0, 0, 3)
	if !strings.Contains(note, "跳过") || strings.Contains(note, "失败步骤") {
		t.Fatalf("skip-only note should not blame failure: %q", note)
	}
	note = formatRemoteCodingPlanIncompleteNote(6, 2, 0, 0)
	if !strings.Contains(note, "未全部完成") {
		t.Fatalf("partial without fail/skip should use lag note: %q", note)
	}
}

func TestCodingPlanStepIsStructureScaffold(t *testing.T) {
	cases := []struct {
		name        string
		title       string
		description string
		want        bool
	}{
		{"t2 chinese scaffold", "初始化C++项目结构", "创建 src/、include/、CMakeLists.txt", true},
		{"build directory structure", "构建项目目录结构", "创建 include 与 src", true},
		{"english scaffold", "Scaffold project layout", "mkdir src include", true},
		{"weak init needs structure", "初始化项目", "创建 src/ 与 include/", true},
		{"weak init without structure", "初始化数据库", "创建 schema 并写入种子数据", false},
		{"weak setup server", "搭建服务器", "安装 nginx", false},
		{"implement step", "实现系统信息查看程序", "编写 C++ 代码读取 /proc", false},
		{"compile step", "编译项目", "cmake -B build && cmake --build build", false},
		{"verify step", "运行并验证", "执行 ./build/sysinfo", false},
		{"bare build title", "构建项目", "make all", false},
		{"implement mixed", "初始化并实现功能", "写业务代码", false},
		{"encoding mention still scaffold", "初始化项目结构", "注意源文件编码为 UTF-8", true},
		{"empty", "", "", false},
		{"no scaffold language", "准备工作", "确认目录可写", false},
		{"structure verify title still scaffold", "初始化项目结构", "验证目录存在即可，不编译", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := codingPlanStepIsStructureScaffold(tc.title, tc.description)
			if got != tc.want {
				t.Fatalf("codingPlanStepIsStructureScaffold(%q, %q)=%v want %v", tc.title, tc.description, got, tc.want)
			}
		})
	}

	title, desc, ok := extractPlanStepFocusFromTaskText(`[Plan step T2/6] 初始化C++项目结构

在 /home/sysinfo5 下创建项目结构：src/、include/、CMakeLists.txt。

You are executing plan step T2/6: 初始化C++项目结构
Focus on this step only; do not skip ahead.
Do not implement, create files for, verify, or report on work that belongs to later plan steps.

## Overall user request (context only — not a license to finish later steps)
开发一个系统信息查看软件

Plan outline (titles only; later steps are separate remote tasks — do not execute them now):
- T1: 检查远程环境和工作目录
- T2: 初始化C++项目结构  ← current (do only this)
- T3: 实现系统信息查看程序
- T4: 编译项目
- T5: 运行并验证
- T6: 汇总输出验收信息
`)
	if !ok || title != "初始化C++项目结构" {
		t.Fatalf("extract title failed: ok=%v title=%q", ok, title)
	}
	if !strings.Contains(desc, "创建项目结构") {
		t.Fatalf("extract description failed: %q", desc)
	}
	// Outline later-step titles must not pollute focus detection.
	if strings.Contains(desc, "实现系统信息") || strings.Contains(desc, "编译项目") {
		t.Fatalf("description must not include later-step outline: %q", desc)
	}
	if !codingPlanStepIsStructureScaffold(title, desc) {
		t.Fatal("extracted T2 focus should be scaffold")
	}
	// Free-form tasks without plan header keep full gates (no extract).
	if _, _, ok := extractPlanStepFocusFromTaskText("create project structure and implement fully"); ok {
		t.Fatal("free-form text should not parse as plan step")
	}
}

func TestMaybeRelaxScaffoldVerificationOnlyMissing(t *testing.T) {
	st, sum := maybeRelaxScaffoldVerification("初始化项目结构", "mkdir src", codingSubAgentQualityMissing, "no verify")
	if st != codingSubAgentQualityNotNeeded || !strings.Contains(sum, "scaffold") {
		t.Fatalf("missing scaffold should relax, got %v %q", st, sum)
	}
	st, sum = maybeRelaxScaffoldVerification("初始化项目结构", "mkdir src", codingSubAgentQualityFailed, "build failed")
	if st != codingSubAgentQualityFailed || sum != "build failed" {
		t.Fatalf("failed verification must not relax, got %v %q", st, sum)
	}
	st, sum = maybeRelaxScaffoldVerification("实现功能", "写代码", codingSubAgentQualityMissing, "no verify")
	if st != codingSubAgentQualityMissing || sum != "no verify" {
		t.Fatalf("implement step must not relax, got %v %q", st, sum)
	}
	planTask := `[Plan step T3/5] 实现核心代码

Plan outline (titles only):
- T3: 实现核心代码
- T4: 编译项目并运行测试
`
	st, sum = maybeRelaxDeferredPlanStepVerification("实现核心代码", "完成系统信息收集", planTask, codingSubAgentQualityMissing, "no verify")
	if st != codingSubAgentQualityNotNeeded || !strings.Contains(sum, "explicitly deferred") {
		t.Fatalf("implementation step with later compile should relax, got %v %q", st, sum)
	}
	st, sum = maybeRelaxDeferredPlanStepVerification("实现核心代码", "完成系统信息收集", "[Plan step T3/5] 实现核心代码", codingSubAgentQualityMissing, "no verify")
	if st != codingSubAgentQualityMissing || sum != "no verify" {
		t.Fatalf("implementation step without later compile must keep gate, got %v %q", st, sum)
	}
	st, sum = maybeRelaxDeferredPlanStepVerification("实现核心代码", "完成系统信息收集", planTask, codingSubAgentQualityFailed, "build failed")
	if st != codingSubAgentQualityFailed || sum != "build failed" {
		t.Fatalf("failed verification must not relax for deferred implementation, got %v %q", st, sum)
	}
	// Keep this aligned with the actual remote T3 prompt: it includes both a
	// current-marker suffix and a later T4 compile title in the continuity
	// outline. The parser must not be confused by the surrounding instruction
	// prose or earlier T1/T2 outline lines.
	realisticTask := `[Plan step T3/5] 实现系统信息收集核心代码

编写 C++ 源文件实现系统信息收集。

You are executing plan step T3/5: 实现系统信息收集核心代码
Focus on this step only; do not skip ahead.
Do not implement, create files for, verify, or report on work that belongs to later plan steps.

[Session continuity]
Plan outline (titles only; later steps are separate remote tasks — do not execute them now):
- T1: 环境检查与目录探索
- T2: 初始化项目结构
- T3: 实现系统信息收集核心代码  ← current (do only this)
- T4: 编译项目
- T5: 验证与输出结果
`
	st, sum = maybeRelaxDeferredPlanStepVerification("实现系统信息收集核心代码", "编写 C++ 源文件实现系统信息收集", realisticTask, codingSubAgentQualityMissing, "no verify")
	if st != codingSubAgentQualityNotNeeded || !strings.Contains(sum, "explicitly deferred") {
		t.Fatalf("real remote T3 prompt should defer to T4 compilation, got %v %q", st, sum)
	}

	// A later "验证" only is not enough to defer compilation. Otherwise a plan
	// could accidentally skip every executable check merely because it ends with
	// an acceptance/reporting step.
	verifyOnlyTask := `[Plan step T3/5] 实现核心代码

Plan outline (titles only):
- T3: 实现核心代码
- T4: 验证并输出结果
`
	st, sum = maybeRelaxDeferredPlanStepVerification("实现核心代码", "完成系统信息收集", verifyOnlyTask, codingSubAgentQualityMissing, "no verify")
	if st != codingSubAgentQualityMissing || sum != "no verify" {
		t.Fatalf("later acceptance-only step must not defer implementation verification, got %v %q", st, sum)
	}
}

func TestResolveCodingPlanStepFocusPrefersPlanHeader(t *testing.T) {
	full := `[Plan step T2/6] 初始化C++项目结构

创建 src/ include/

You are executing plan step T2/6: 初始化C++项目结构
Plan outline (titles only; later steps are separate remote tasks — do not execute them now):
- T3: 实现系统信息查看程序
`
	title, desc := resolveCodingPlanStepFocus("ignored", "ignored desc", full)
	if title != "初始化C++项目结构" {
		t.Fatalf("title=%q", title)
	}
	if !strings.Contains(desc, "创建 src/") || strings.Contains(desc, "实现系统信息") {
		t.Fatalf("desc=%q", desc)
	}
	// Without plan header, fall back to explicit fields.
	title, desc = resolveCodingPlanStepFocus("本地标题", "本地描述", "free form task")
	if title != "本地标题" || desc != "本地描述" {
		t.Fatalf("fallback title=%q desc=%q", title, desc)
	}
}

func TestRemoteScaffoldPlanStepDoesNotRequireBuildVerification(t *testing.T) {
	// Mirrors the sysinfo5 T2 failure: created skeleton files + post-edit re-read,
	// but intentionally skipped compile because stubs are incomplete until T3.
	taskText := `[Plan step T2/6] 初始化C++项目结构

在 /home/sysinfo5 下创建项目结构：src/、include/、CMakeLists.txt（或 Makefile）、main.cpp。

You are executing plan step T2/6: 初始化C++项目结构
Focus on this step only; do not skip ahead.
Do not implement, create files for, verify, or report on work that belongs to later plan steps.

## Overall user request (context only — not a license to finish later steps)
开发一个系统信息查看软件

Plan outline (titles only; later steps are separate remote tasks — do not execute them now):
- T2: 初始化C++项目结构  ← current (do only this)
- T3: 实现系统信息查看程序
- T4: 编译项目
`
	cb := &remoteCodingCallbacks{task: taskText}
	cb.trackRemoteFileChanged("/home/sysinfo5/CMakeLists.txt", true)
	cb.trackRemoteFileChanged("/home/sysinfo5/src/main.cpp", true)
	cb.trackRemoteFileChanged("/home/sysinfo5/include/sysinfo.h", true)
	cb.trackRemoteFileRead("/home/sysinfo5/CMakeLists.txt")
	cb.trackRemoteFileRead("/home/sysinfo5/src/main.cpp")
	cb.trackRemoteFileRead("/home/sysinfo5/include/sysinfo.h")
	// Created files require project-context evidence (a successful non-empty
	// inspection search); a bare creation without any lookup fails the audit.
	cb.trackRemoteSearch("codegraph", "codegraph explore sysinfo5", "/home/sysinfo5", "found existing project entries", true)
	cb.trackRemoteCommand("ls -la /home/sysinfo5", "/home/sysinfo5", "CMakeLists.txt include src", true)
	cb.trackRemoteCommand("git status --short; git diff --stat", "/home/sysinfo5", "fatal: not a git repository", false)

	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "T2 scaffold complete; waiting for T3",
		ToolCalls: 8,
	})
	if result.Status != "success" || result.Error != "" {
		t.Fatalf("scaffold plan step without build should pass, got %#v", result)
	}
	if result.Summary != "T2 scaffold complete; waiting for T3" || !strings.Contains(result.VerificationSummary, "scaffold") {
		t.Fatalf("expected scaffold verification deferred on structured fields, got summary=%q verification=%q", result.Summary, result.VerificationSummary)
	}

	// T2 must also survive a missing optional tree display command. The failed
	// `&&` chain did not reach CMake/g++, so the scaffold relaxation (not a
	// false build pass) is the expected outcome.
	cb = &remoteCodingCallbacks{task: taskText}
	cb.trackRemoteFileChanged("/home/sysinfo15/CMakeLists.txt", true)
	cb.trackRemoteFileChanged("/home/sysinfo15/src/main.cpp", true)
	cb.trackRemoteFileRead("/home/sysinfo15/CMakeLists.txt")
	cb.trackRemoteFileRead("/home/sysinfo15/src/main.cpp")
	// Same created-file project-context evidence requirement as above.
	cb.trackRemoteSearch("codegraph", "codegraph explore sysinfo15", "/home/sysinfo15", "found existing project entries", true)
	cb.trackRemoteCommand(
		`tree /home/sysinfo15 && cd /home/sysinfo15 && cmake -S . -B build_test_parse --dry-run && g++ -fsyntax-only src/main.cpp`,
		"/home/sysinfo15", "sh: 1: tree: not found\nEXIT: 127", false,
	)
	cb.trackRemoteCommand("git status --short", "/home/sysinfo15", "fatal: not a git repository\nEXIT: 128", false)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status: "success", Summary: "T2 scaffold complete", ToolCalls: 6,
	})
	if result.Status != "success" || result.Error != "" || result.QualityStatus != codingSubAgentQualityPassed || !strings.Contains(result.VerificationSummary, "scaffold") {
		t.Fatalf("T2 missing optional tree should use scaffold relaxation and pass, got %#v", result)
	}

	// An implementation step without a later dedicated verifier still requires
	// build/test verification.
	implTask := `[Plan step T3/6] 实现系统信息查看程序

编写 C++ 代码实现读取 /proc 并打印主机名、CPU、内存。

You are executing plan step T3/6: 实现系统信息查看程序
Focus on this step only; do not skip ahead.
`
	cb = &remoteCodingCallbacks{task: implTask}
	cb.trackRemoteFileRead("/home/sysinfo5/src/main.cpp") // explore before edit
	cb.trackRemoteFileChanged("/home/sysinfo5/src/main.cpp", false)
	cb.trackRemoteFileRead("/home/sysinfo5/src/main.cpp") // post-edit confirm
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "implemented",
		ToolCalls: 3,
	})
	if result.Status != "failed" {
		t.Fatalf("implement step without verification must still fail, got %#v", result)
	}
	if result.QualityStatus != codingSubAgentQualityFailed || (!strings.Contains(result.Error, "verification") && !strings.Contains(result.Error, "test/build")) {
		t.Fatalf("implement step should fail on verification gate, got %#v", result)
	}

	// T3 may defer executable verification only when the plan explicitly gives
	// T4 that responsibility.  The post-edit read and diff/non-git audit remain
	// mandatory evidence for this implementation step.
	deferredImplTask := `[Plan step T3/5] 实现系统信息收集核心代码

编写 C++ 代码实现读取 /proc 并打印主机名、CPU、内存。

Plan outline (titles only; later steps are separate remote tasks):
- T3: 实现系统信息收集核心代码  ← current
- T4: 编译项目并运行测试
`
	cb = &remoteCodingCallbacks{task: deferredImplTask}
	cb.trackRemoteFileRead("/home/sysinfo16/src/sysinfo.cpp")
	cb.trackRemoteFileChanged("/home/sysinfo16/src/sysinfo.cpp", false)
	cb.trackRemoteFileRead("/home/sysinfo16/src/sysinfo.cpp")
	cb.trackRemoteCommand("git status --short", "/home/sysinfo16", "fatal: not a git repository", false)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status: "success", Summary: "implemented core collection", ToolCalls: 4,
	})
	if result.Status != "success" || result.Error != "" || result.QualityStatus != codingSubAgentQualityPassed || !strings.Contains(result.VerificationSummary, "explicitly deferred") {
		t.Fatalf("implementation with later compile step should defer verification, got %#v", result)
	}

	// Scaffold without post-edit re-read still fails confirmation. Context
	// evidence is present so the created-file gate does not fire first and
	// mask the confirmation failure under test.
	cb = &remoteCodingCallbacks{task: taskText}
	cb.trackRemoteSearch("codegraph", "codegraph explore sysinfo5", "/home/sysinfo5", "found existing project entries", true)
	cb.trackRemoteFileChanged("/home/sysinfo5/src/main.cpp", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "wrote files",
		ToolCalls: 1,
	})
	if result.Status != "failed" || result.QualityStatus != codingSubAgentQualityFailed || !strings.Contains(result.Error, "ssh_read_file") || result.Summary != "wrote files" {
		t.Fatalf("scaffold without post-edit read must fail confirmation, got %#v", result)
	}
}

func TestRemoteAcceptStepWithExecutableRunPassesNoChangeGate(t *testing.T) {
	// Mirrors sysinfo6 T5: verify-only step runs ./sysinfo + tree, no file writes.
	taskText := `[Plan step T5/5] 验收并输出结果

运行 ./sysinfo 捕获输出，同时用 tree 展示项目结构。

You are executing plan step T5/5: 验收并输出结果
Focus on this step only; do not skip ahead.
`
	cb := &remoteCodingCallbacks{task: taskText}
	cb.trackRemoteCommand("cd /home/sysinfo6 && ./sysinfo", "/home/sysinfo6",
		"Kernel / OS Information\nCPU Information\nMemory & Load\n", true)
	cb.trackRemoteCommand("tree /home/sysinfo6 2>/dev/null || ls -R /home/sysinfo6", "/home/sysinfo6",
		"/home/sysinfo6\nCMakeLists.txt\nsrc/main.cpp\nsysinfo\n", true)

	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "验收通过 — 程序输出完整系统信息",
		ToolCalls: 2,
	})
	if result.Status != "success" || result.Error != "" {
		t.Fatalf("acceptance step with ./sysinfo should pass, got %#v", result)
	}
	if strings.Contains(result.Summary, "无改动证据") && strings.Contains(result.Summary, "FAILED") {
		t.Fatalf("no-change evidence must not FAIL after acceptance run:\n%s", result.Summary)
	}
}

func TestRemoteCodingSubAgentNoChangeRequiresInspectionEvidence(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "nothing needed",
		ToolCalls: 1,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "no file changes and no inspection") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "nothing needed" {
		t.Fatalf("remote no-change result without evidence should fail, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/README.md")
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "inspected only",
		ToolCalls: 1,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "inspected only" || strings.Contains(result.Summary, "## 无改动证据") {
		t.Fatalf("remote no-change result with read evidence should pass, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteSearch("ssh_list_dir", "ls -la /repo", "/repo", "total 8\n-rw-r--r-- README.md", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "listed only",
		ToolCalls: 1,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "listed only" || strings.Contains(result.Summary, "## 无改动证据") {
		t.Fatalf("remote no-change result with list/search evidence should pass, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteSearch("ssh_list_dir", "ls -la /repo", "/repo", "No results found", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "empty list only",
		ToolCalls: 1,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "no file changes") {
		t.Fatalf("remote no-change result with empty search evidence should fail, got %#v", result)
	}
}

func TestRemoteCodingSubAgentKeepsVerifiedExistingArtifactSuccessful(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/hello.cpp")
	cb.trackRemoteCommand("g++ -o hello hello.cpp", "/repo", "compiled successfully", true)
	cb.trackRemoteCommand("./hello", "/repo", "Hello, World!\nexit code = 0", true)

	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "max iterations reached after the final check",
		Summary:   "hello.cpp is already correct and ran successfully",
		ToolCalls: 2,
	})
	if result.Status != "success" || result.Error != "" {
		t.Fatalf("verified existing artifact should recover from a late loop failure, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/hello.cpp")
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "connection lost",
		Summary:   "inspection only",
		ToolCalls: 1,
	})
	if result.Status != "failed" {
		t.Fatalf("inspection alone must not recover a failed remote task, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/hello.cpp", true)
	cb.trackRemoteCommand("g++ -o hello hello.cpp", "/repo", "compiled successfully", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "max iterations reached after the final check",
		Summary:   "created artifact",
		ToolCalls: 2,
	})
	if result.Status != "failed" {
		t.Fatalf("a task with file writes must not recover from a failed remote task, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteCommand("g++ -o hello hello.cpp", "/repo", "compiled successfully", true)
	cb.trackRemoteCommand("cat missing.txt", "/repo", "cat: missing.txt: No such file or directory", false)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "max iterations reached after the final check",
		Summary:   "verification plus unresolved failure",
		ToolCalls: 2,
	})
	if result.Status != "failed" {
		t.Fatalf("unresolved command failures must not recover a failed remote task, got %#v", result)
	}
}

func TestRemoteCodingRootUsesConfiguredIterationBudget(t *testing.T) {
	cb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{loopCtx: NewLoopContext("remote-budget", 120, nil)},
	}
	if got := cb.GetMaxIterations(); got != 120 {
		t.Fatalf("root remote coding iteration budget = %d, want configured 120", got)
	}

	cb.agent.nestDepth = 1
	cb.agent.role = codingRoleExplorer
	if got := cb.GetMaxIterations(); got == 120 {
		t.Fatalf("nested explorer must retain its role-specific budget, got %d", got)
	}

	if got := (&remoteCodingCallbacks{}).GetMaxIterations(); got != config.MaxAgentIterationsCap {
		t.Fatalf("nil/default remote coding budget = %d, want global default %d", got, config.MaxAgentIterationsCap)
	}
}

func TestRemoteCodingSubAgentKeepsConclusiveEditedTaskSuccessfulAfterIterationLimit(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/hello.cpp", true)
	cb.trackRemoteFileRead("/repo/hello.cpp")
	cb.trackRemoteCommand("g++ -o hello hello.cpp", "/repo", "compiled successfully", true)
	cb.trackRemoteCommand("./hello", "/repo", "Hello, World!\nexit code = 0", true)
	cb.trackRemoteCommand("git status --short", "/repo", "fatal: not a git repository", false)

	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "max iterations reached",
		Summary:   "created and verified hello world",
		ToolCalls: 5,
	})
	if result.Status != "success" || result.Error != "" {
		t.Fatalf("conclusively verified edited task should recover from the iteration limit, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/hello.cpp", true)
	cb.trackRemoteFileRead("/repo/hello.cpp")
	cb.trackRemoteCommand("g++ -o hello hello.cpp", "/repo", "compiled successfully", true)
	cb.trackRemoteCommand("./hello", "/repo", "Hello, World!\nexit code = 0", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "LLM call failed: connection reset",
		Summary:   "created and verified hello world",
		ToolCalls: 4,
	})
	if result.Status != "failed" {
		t.Fatalf("non-iteration terminal failures must remain failures, got %#v", result)
	}

	// A T3 implementation whose executable verification is explicitly deferred
	// to T4 still has conclusive evidence for its own plan step. This avoids a
	// late iteration-limit error undoing an otherwise accepted deferred result.
	deferredTask := `[Plan step T3/5] 实现核心代码

Plan outline (titles only):
- T3: 实现核心代码  ← current
- T4: 编译项目并运行测试
`
	cb = &remoteCodingCallbacks{task: deferredTask}
	cb.trackRemoteFileRead("/repo/sysinfo.cpp")
	cb.trackRemoteFileChanged("/repo/sysinfo.cpp", false)
	cb.trackRemoteFileRead("/repo/sysinfo.cpp")
	cb.trackRemoteCommand("git status --short", "/repo", "fatal: not a git repository", false)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status: "failed", Error: "max iterations reached", Summary: "implemented core code", ToolCalls: 4,
	})
	if result.Status != "success" || result.Error != "" || result.QualityStatus != codingSubAgentQualityPassed || !strings.Contains(result.VerificationSummary, "explicitly deferred") {
		t.Fatalf("deferred T3 should recover from iteration limit, got %#v", result)
	}
}

func TestRemoteCodingSubAgentQualityGateFailsUnresolvedPostEditCommands(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("cat missing.txt", "/repo", "cat: missing.txt: No such file or directory", false)
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 6,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "cat missing.txt") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" {
		t.Fatalf("unresolved failed post-edit command should fail remote quality gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("cat missing.txt", "/repo", "cat: missing.txt: No such file or directory", false)
	cb.trackRemoteCommand("cat missing.txt", "/repo", "now exists", true)
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 7,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" || strings.Contains(result.Summary, "## 命令状态") {
		t.Fatalf("later successful equivalent command should resolve remote failure, got %#v", result)
	}
}

func TestRemoteCodingSubAgentFailedResultStillIncludesCommandEvidence(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteCommand("cat missing.txt", "/repo", "cat: missing.txt: No such file or directory", false)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "failed",
		Error:     "model stopped",
		Summary:   "partial work",
		ToolCalls: 1,
	})
	if result.Status != "failed" || result.Error != "model stopped" || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "partial work" {
		t.Fatalf("failed remote result should keep original error without audit headings, got %#v", result)
	}
	if len(result.CommandsRun) == 0 || !strings.Contains(result.CommandsRun[0].Command, "cat missing.txt") {
		t.Fatalf("failed remote result should keep unresolved command evidence, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("npm run lint", "/repo", "lint failed", false)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "failed" || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" || !strings.Contains(result.Error, "lint") {
		t.Fatalf("verification failures should not duplicate command failure summary, got %#v", result)
	}
}

func TestRemoteCodingSubAgentExplorationGateRequiresPreEditReadForExistingFiles(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 3,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "首次修改前") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" {
		t.Fatalf("remote existing-file edit without pre-read should fail exploration gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteCommand("rg 'func target' src", "/repo", "src/main.py:12:def target():", true)
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "success" || result.Error != "" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" || !strings.Contains(result.ExplorationSummary, "首次修改前已探索") {
		t.Fatalf("remote successful search before edit should satisfy exploration gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteSearch("ssh_list_dir", "ls -la /repo", "/repo", "main.py\nREADME.md", true)
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "首次修改前") {
		t.Fatalf("remote directory listing alone should not satisfy exploration gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteCommand("rg 'missing' src", "/repo", "no matches", true)
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 4,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "首次修改前") {
		t.Fatalf("remote empty search result should not satisfy exploration gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	// Created files still need project-context evidence (a successful
	// non-empty inspection search); the pre-edit read requirement itself is
	// what stays skipped for brand-new files.
	cb.trackRemoteSearch("codegraph", "codegraph explore repo", "/repo", "found existing main.py symbols", true)
	cb.trackRemoteFileChanged("/repo/new.py", true)
	cb.trackRemoteFileRead("/repo/new.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " new.py | 1 +", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "created file",
		ToolCalls: 4,
	})
	if result.Status != "success" || result.Error != "" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "created file" || !strings.Contains(result.ExplorationSummary, "跳过探索") {
		t.Fatalf("remote created file should not require pre-edit read, got %#v", result)
	}
}

func TestRemoteCodingSubAgentConfirmationGateRequiresPostEditRead(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 3,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "ssh_read_file") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" {
		t.Fatalf("remote file changes without post-edit read should fail confirmation gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/a.py")
	cb.trackRemoteFileChanged("/repo/a.py", false)
	cb.trackRemoteFileRead("/repo/a.py")
	cb.trackRemoteFileChanged("/repo/b.py", true)
	cb.trackRemoteFileRead("/repo/a.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed files",
		ToolCalls: 6,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "/repo/b.py") {
		t.Fatalf("each modified remote file should need post-edit read confirmation, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	if remoteReadFileResultHasUsefulEvidence("[remote read_file EOF: offset 999 is beyond scanned file length 20]") {
		cb.trackRemoteFileRead("/repo/main.py")
	}
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 4,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "/repo/main.py") {
		t.Fatalf("wrong-offset EOF read should not satisfy post-edit confirmation, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/./main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "success" {
		t.Fatalf("cleaned equivalent remote paths should satisfy post-edit confirmation, got %#v", result)
	}
}

func TestRemoteCodingSubAgentLogsFailedShellCommandDetails(t *testing.T) {
	var buf bytes.Buffer
	previousOutput := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	}()

	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		sessionID:  "ssh_root@example.com:22_1",
		projectDir: "/repo",
	}, task: "build remote project with token=task-secret"}
	cb.trackRemoteCommand("cmake --build build --token secret-token", "/repo", "fatal error LNK1120: unresolved externals\npassword=hunter2\nEXIT: 1", false)

	got := buf.String()
	for _, want := range []string{
		"[remote-subagent] shell command failed",
		"tool=ssh_bash",
		"outcome=failed",
		`session="ssh_root@example.com:22_1"`,
		`project="/repo"`,
		`task="build remote project with token=[redacted]"`,
		`workdir="/repo"`,
		`command="cmake --build build --token [redacted]"`,
		"cmake --build build --token [redacted]",
		`result="fatal error LNK1120: unresolved externals password=[redacted] EXIT: 1"`,
		"LNK1120",
		"password=[redacted]",
		"EXIT: 1",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("failed remote shell command log missing %q in %q", want, got)
		}
	}
	for _, leaked := range []string{"secret-token", "hunter2", "task-secret"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("failed remote shell command log leaked secret %q in %q", leaked, got)
		}
	}

	buf.Reset()
	cb.trackRemoteCommand("g++ -o hello hello.cpp", "/repo", "ok\nEXIT: 0", true)
	if got := buf.String(); got != "" {
		t.Fatalf("successful remote shell command should not log failure details, got %q", got)
	}

	cb.trackRemoteCommand("g++ --version 2>&1", "/repo", "bash: g++: command not found\nEXIT: 127", false)
	if got := buf.String(); got != "" {
		t.Fatalf("diagnostic remote shell probe should not log failure details, got %q", got)
	}
	if len(cb.commandsRun) != 3 || cb.commandsRun[2].Command != "g++ --version 2>&1" || cb.commandsRun[2].Succeeded {
		t.Fatalf("diagnostic remote shell probe should remain in command audit, got %#v", cb.commandsRun)
	}
	unresolved := unresolvedFailedSubAgentCommands(cb.commandsRun[2:])
	if len(unresolved) != 1 || unresolved[0].Command != "g++ --version 2>&1" {
		t.Fatalf("diagnostic probe without later verification should remain an unresolved command, got %#v", unresolved)
	}

	cb.trackRemoteCommand("gcc -v", "/repo", "bash: gcc: command not found\nEXIT: 127", false)
	if got := buf.String(); got != "" {
		t.Fatalf("compiler diagnostic remote shell probe should not log failure details, got %q", got)
	}

	cb.trackRemoteCommand("python3 --version && pytest tests", "/repo", "FAILED tests/test_app.py::TestApp\npassword=hunter2\nEXIT: 1", false)
	got = buf.String()
	if !strings.Contains(got, "[remote-subagent] shell command failed") || !strings.Contains(got, "python3 --version && pytest tests") || !strings.Contains(got, "FAILED tests/test_app.py::TestApp") {
		t.Fatalf("mixed diagnostic plus verification failure should be logged, got %q", got)
	}
	if strings.Contains(got, "hunter2") {
		t.Fatalf("mixed failure log leaked secret in %q", got)
	}
}

func TestRemoteDiffSelfCheckSummary(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" {
		t.Fatalf("remote diff self-check should be reported as checked, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 4,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "git diff/status") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" {
		t.Fatalf("missing post-edit remote diff self-check should fail the final quality gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("git diff --stat", "/repo", "no changes", true)
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "git diff/status") || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" {
		t.Fatalf("pre-edit remote diff self-check should fail the final quality gate, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git status --short", "/repo", "fatal: not a git repository", false)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" || strings.Contains(result.Summary, "## 命令状态") {
		t.Fatalf("non-git remote diff/status failure should not leave command failure, got %#v", result)
	}

	status, summary := summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: false, Summary: "fatal: not a git repository", seq: 2},
	}, 1)
	if status != codingSubAgentQualityNotNeeded || !strings.Contains(summary, "不是 Git 仓库") {
		t.Fatalf("non-git remote diff self-check should be skipped softly, got (%q, %q)", status, summary)
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: false, Summary: "EXIT: 128", seq: 2},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "EXIT: 128") {
		t.Fatalf("auditable but ambiguous EXIT:128 must not claim non-git skip, got (%q, %q)", status, summary)
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: false, Summary: "fatal: not a git repository", seq: 2},
		{Command: "git diff --stat", Succeeded: false, Summary: "fatal: bad revision 'HEAD'", seq: 3},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "bad revision") {
		t.Fatalf("mixed remote diff failures should still surface real git errors, got (%q, %q)", status, summary)
	}

	for _, tc := range []struct {
		name    string
		command string
		summary string
	}{
		{name: "empty diff", command: "git diff", summary: ""},
		{name: "exit marker only", command: "git diff --stat", summary: "EXIT: 0"},
		{name: "status clean", command: "git status", summary: "On branch main\nnothing to commit, working tree clean\nEXIT: 0"},
		{name: "clean remote wrapper", command: "git status --short", summary: "[ssh_root@host:22_1] 状态: running\n$ cd '/repo'\n__maclaw_cd_status=$?\nif [ $__maclaw_cd_status -ne 0 ]; then\n  printf '\\nEXIT: %s\\n' \"$__maclaw_cd_status\"\nelse\n  sh -lc 'git status --short'\n  __maclaw_cmd_status=$?\nfi\nEXIT: 0\nroot@host:/repo#"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, summary := summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
				{Command: tc.command, Succeeded: true, Summary: tc.summary, seq: 2},
			}, 1)
			if status != codingSubAgentQualityFailed || !strings.Contains(summary, "工作区干净") {
				t.Fatalf("clean remote diff self-check should be suspicious, got (%q, %q)", status, summary)
			}
		})
	}

	if remoteDiffSelfCheckLooksClean(CodingSubAgentCommandResult{
		Command: "git status --short",
		Summary: "warning: unable to access optional excludes file\nEXIT: 0",
	}) {
		t.Fatal("warning-only status output must not be silently classified as a clean worktree")
	}
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: true, Summary: "warning: unable to access optional excludes file\nEXIT: 0", seq: 2},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "未返回可识别的文件改动") {
		t.Fatalf("warning-only status must not satisfy diff evidence, got (%q, %q)", status, summary)
	}
	for _, line := range []string{" M src/main.cpp", "?? new file.txt", "R  old.cpp -> new.cpp", "!! ignored.tmp"} {
		if !remoteGitStatusPorcelainLine(line, false) {
			t.Fatalf("expected porcelain change line to be recognized: %q", line)
		}
	}
	for _, line := range []string{"warning: something", "On branch main", "", " M"} {
		if remoteGitStatusPorcelainLine(line, false) {
			t.Fatalf("non-porcelain line must not be recognized: %q", line)
		}
	}
	if !remoteGitStatusPorcelainLine("M src/main.cpp", true) || remoteGitStatusPorcelainLine("M src/main.cpp", false) {
		t.Fatal("one-column-loss compatibility must apply only to the first meaningful line")
	}
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: true, Summary: "warning: note\nM misleading text\nEXIT: 0", seq: 2},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "未返回可识别的文件改动") {
		t.Fatalf("later one-column text must not masquerade as trimmed porcelain, got (%q, %q)", status, summary)
	}
	for _, tc := range []struct {
		command string
		status  bool
		diff    bool
	}{
		{command: "git status --short", status: true},
		{command: "cd /repo && git diff --stat", diff: true},
		{command: "git --no-pager status --short", status: true},
		{command: "echo git status", status: false},
		{command: "git log --format='git status'", status: false},
	} {
		hasStatus, hasDiff := remoteDiffSelfCheckProbeKinds(tc.command)
		if hasStatus != tc.status || hasDiff != tc.diff {
			t.Fatalf("remoteDiffSelfCheckProbeKinds(%q) = (%v,%v), want (%v,%v)", tc.command, hasStatus, hasDiff, tc.status, tc.diff)
		}
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git diff --stat", Succeeded: true, Summary: "EXIT: 0", seq: 2},
		{Command: "git diff", Succeeded: true, Summary: "diff --git a/main.py b/main.py\n+print('ok')\nEXIT: 0", seq: 3},
	}, 1)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "已运行 2 条") {
		t.Fatalf("non-empty remote diff self-check should still pass, got (%q, %q)", status, summary)
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status", Succeeded: true, Summary: "Changes not staged for commit:\n\tmodified: main.py\n\nno changes added to commit\nEXIT: 0", seq: 2},
	}, 1)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("dirty git status should not be treated as clean, got (%q, %q)", status, summary)
	}

	// A bare work-tree probe must not satisfy the content self-check gate.
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git rev-parse --is-inside-work-tree", Succeeded: true, Summary: "true\nEXIT: 0", seq: 2},
	}, 1)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("rev-parse-only success should stay MISSING, got (%q, %q)", status, summary)
	}
	// Probe success + dirty status still passes and only counts content cmds.
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git rev-parse --is-inside-work-tree", Succeeded: true, Summary: "true\nEXIT: 0", seq: 2},
		{Command: "git status --short", Succeeded: true, Summary: " M main.py\nEXIT: 0", seq: 3},
	}, 1)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "已运行 1 条") {
		t.Fatalf("rev-parse + dirty status should pass with one content check, got (%q, %q)", status, summary)
	}

	// Earlier hard git failure must not poison a later successful content check.
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: false, Summary: "fatal: bad revision 'HEAD'\nEXIT: 128", seq: 2},
		{Command: "git status --short", Succeeded: true, Summary: " M main.py\nEXIT: 0", seq: 3},
	}, 1)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("later dirty status should recover from earlier hard git failure, got (%q, %q)", status, summary)
	}

	// Hard failure after a content success still fails (not recovered).
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: true, Summary: " M main.py\nEXIT: 0", seq: 2},
		{Command: "git diff --stat", Succeeded: false, Summary: "fatal: unable to read tree\nEXIT: 128", seq: 3},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "unable to read tree") {
		t.Fatalf("hard failure after content success should fail gate, got (%q, %q)", status, summary)
	}
}

func TestRemoteDiffSelfCheckCommandClassifier(t *testing.T) {
	if !isAuditableRemoteDiffSelfCheckCommand(remotePostEditDiffSelfCheckCommand) {
		t.Fatalf("automatic post-edit command must remain auditable: %q", remotePostEditDiffSelfCheckCommand)
	}
	if !isSubAgentDiffSelfCheckContentCommand(remotePostEditDiffSelfCheckCommand) {
		t.Fatalf("automatic post-edit command must provide status/diff content evidence: %q", remotePostEditDiffSelfCheckCommand)
	}
	positives := []string{
		"git diff",
		"git diff --stat",
		"git status --short",
		"git status --short && git diff --stat",
		"bash -lc \"git diff -- src/main.py\"",
		"git rev-parse --is-inside-work-tree",
	}
	for _, command := range positives {
		if !isRemoteDiffSelfCheckCommand(command) {
			t.Fatalf("isRemoteDiffSelfCheckCommand(%q) = false, want true", command)
		}
	}
	negatives := []string{
		"git grep target",
		"git log --oneline",
		"git rev-parse HEAD",
		"pytest tests",
		"rg target src",
	}
	for _, command := range negatives {
		if isRemoteDiffSelfCheckCommand(command) {
			t.Fatalf("isRemoteDiffSelfCheckCommand(%q) = true, want false", command)
		}
	}
}

func TestRemoteDiffSelfCheckRequiresAuditableExitStatus(t *testing.T) {
	for _, command := range []string{
		"git status --short && git diff --stat",
		"cd /repo && git status --short",
	} {
		if !isAuditableRemoteDiffSelfCheckCommand(command) {
			t.Fatalf("transparent diff self-check must be auditable: %q", command)
		}
	}
	for _, command := range []string{
		`cd /repo && git status --short; echo "=== EXIT: $? ==="`,
		"git diff --stat 2>&1",
		"git status --short | cat",
		"git status --short || git diff --stat",
		"git status --short & git diff --stat",
		"git status --short; git diff --stat",
		"git log --oneline; git diff --stat",
	} {
		if isAuditableRemoteDiffSelfCheckCommand(command) {
			t.Fatalf("failure-masking diff self-check must not be auditable: %q", command)
		}
	}

	status, summary := summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{Command: `cd /repo && git status --short; echo "=== EXIT: $? ==="`, Succeeded: true, Summary: "fatal: not a git repository\n=== EXIT: 128 ===\nEXIT: 0", seq: 2},
	}, 1)
	if status != codingSubAgentQualityMissing || !strings.Contains(summary, "git diff/status") {
		t.Fatalf("masked git self-check must not pass diff evidence, got (%q, %q)", status, summary)
	}

	// A legacy semicolon chain remains unusable as successful diff evidence, but
	// its explicit Git fatal is conclusive evidence that the directory is non-Git.
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{
			Command:   `cd /repo && git status --short; echo "---"; git diff --stat`,
			Succeeded: false,
			Summary:   "fatal: not a git repository (or any of the parent directories): .git\n---\nNot a git repository\nEXIT: 129",
			seq:       2,
		},
	}, 1)
	if status != codingSubAgentQualityNotNeeded || !strings.Contains(summary, "Git") {
		t.Fatalf("explicit non-git diagnostic from legacy self-check should skip softly, got (%q, %q)", status, summary)
	}
	if !remoteDiffSelfCheckHasExplicitNonGitFatal("fatal：不是 Git 仓库\nEXIT: 128") {
		t.Fatal("localized Git fatal should count as explicit non-git evidence")
	}
	if isLegacyRemoteDiffSelfCheckProbeCommand(`git log --oneline`) {
		t.Fatal("legacy compatibility must require an actual git status/diff content probe")
	}
	if !isLegacyRemoteDiffSelfCheckProbeCommand(`git status --short; echo "---"; git log --oneline -5`) {
		t.Fatal("legacy status plus optional log probe should remain compatible")
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{
			Command:   `git status --short; git diff --stat`,
			Succeeded: false,
			Summary:   "fatal: bad revision 'HEAD'\nEXIT: 128",
			seq:       2,
		},
	}, 1)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("non-auditable command without explicit non-git evidence must stay missing, got (%q, %q)", status, summary)
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{
			Command:   `echo "not a git repository"; git status --short`,
			Succeeded: false,
			Summary:   "not a git repository\nEXIT: 128",
			seq:       2,
		},
	}, 1)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("echoed non-git text must not satisfy the remote diff gate, got (%q, %q)", status, summary)
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{
			Command:   `echo "fatal: not a git repository"; git status --short`,
			Succeeded: false,
			Summary:   "fatal: not a git repository\nEXIT: 128",
			seq:       2,
		},
	}, 1)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("echoed fake fatal must not satisfy the remote diff gate, got (%q, %q)", status, summary)
	}

	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, []CodingSubAgentCommandResult{
		{
			Command:   `git status --short; make`,
			Succeeded: false,
			Summary:   "fatal: not a git repository\nmake: *** [all] Error 2\nEXIT: 2",
			seq:       2,
		},
	}, 1)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("mixed git/build command must not be accepted as non-git diff evidence, got (%q, %q)", status, summary)
	}
}

func TestRejectSilencedGitSelfCheckCommand(t *testing.T) {
	if msg := rejectSilencedGitSelfCheckCommand("git status --short 2>/dev/null"); msg == "" {
		t.Fatal("silenced git status self-check should be rejected")
	}
	if msg := rejectSilencedGitSelfCheckCommand("git diff --stat >/dev/null 2>&1"); msg == "" {
		t.Fatal("fully redirected git diff self-check should be rejected")
	}
	if msg := rejectSilencedGitSelfCheckCommand("git status --short; git diff --stat"); msg != "" {
		t.Fatalf("unsilenced git self-check must remain allowed, got %q", msg)
	}
	if msg := rejectSilencedGitSelfCheckCommand("git grep pattern 2>/dev/null"); msg != "" {
		t.Fatalf("silenced git grep is not a diff self-check and should remain allowed, got %q", msg)
	}
	// Redirections on unrelated commands in the same pipeline must not falsely
	// trigger the silenced-git guard (regression for bug report 2026-12-30).
	if msg := rejectSilencedGitSelfCheckCommand(`git status --porcelain; ls _tmp* 2>/dev/null; echo DONE`); msg != "" {
		t.Fatalf("unrelated 2>/dev/null after git status must remain allowed, got %q", msg)
	}
	if msg := rejectSilencedGitSelfCheckCommand(`bash -c 'cd /e/workprj/mousika/ocr/QmStampRegV26; git status --porcelain | grep -i "_tmp" ; ls _tmp* 2>/dev/null; echo DONE'`); msg != "" {
		t.Fatalf("unrelated 2>/dev/null inside bash -c pipeline must remain allowed, got %q", msg)
	}
	if msg := rejectSilencedGitSelfCheckCommand(`bash -c 'cd /e/workprj/mousika/ocr/QmStampRegV26; git status --porcelain 2>/dev/null; echo DONE'`); msg == "" {
		t.Fatal("silenced git status inside bash -c must still be detected")
	}
	// A silenced-git policy rejection is a retryable tool redirect, never a
	// shell_write or fatal task-failing guardrail violation.
	rejection := rejectSilencedGitSelfCheckCommand("git status --short 2>/dev/null")
	if got := classifyCodingGuardrailCategory("bash", "", "git status --short 2>/dev/null", rejection); got != codingSubAgentGuardrailCategoryToolRedirect {
		t.Fatalf("silenced git self-check rejection category = %q, want %q", got, codingSubAgentGuardrailCategoryToolRedirect)
	}
	violation := CodingSubAgentGuardrailViolation{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryToolRedirect,
		Command:  "git status --short 2>/dev/null",
		Summary:  rejection,
	}
	if kept := guardrailViolationsForTaskOutcome([]CodingSubAgentGuardrailViolation{violation}, true); len(kept) != 0 {
		t.Fatalf("silenced git self-check rejection must not fail task with quality gate on, got %#v", kept)
	}
	if kept := guardrailViolationsForTaskOutcome([]CodingSubAgentGuardrailViolation{violation}, false); len(kept) != 0 {
		t.Fatalf("silenced git self-check rejection must not fail task with quality gate off, got %#v", kept)
	}
	// Non-git directories and their subdirectories must skip git checks.
	gitRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gitRoot, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	gitSub := filepath.Join(gitRoot, "pkg", "mod")
	if err := os.MkdirAll(gitSub, 0o755); err != nil {
		t.Fatalf("mkdir gitSub: %v", err)
	}
	if isExistingNonGitDir(gitRoot) || isExistingNonGitDir(gitSub) {
		t.Fatal("git repo root and its subdirectories must not be treated as non-git")
	}
	nonGitRoot := t.TempDir()
	nonGitSub := filepath.Join(nonGitRoot, "sub", "dir")
	if err := os.MkdirAll(nonGitSub, 0o755); err != nil {
		t.Fatalf("mkdir nonGitSub: %v", err)
	}
	if isExistingNonGitDir(nonGitRoot) {
		if !isExistingNonGitDir(nonGitSub) {
			t.Fatalf("expected %q to be detected as non-git subdir", nonGitSub)
		}
		nonGitPrompt := buildCodingSubAgentSystemPrompt(nil, nonGitSub, "", "", nil)
		if strings.Contains(nonGitPrompt, "完成前调用 git_diff 自检") {
			t.Fatal("non-git system prompt must not require git_diff self-check")
		}
		nonGitCB := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: nonGitSub},
		}
		if checked, summary := nonGitCB.ensureFinalGitDiff([]string{"a.go"}, nil); !checked || !strings.Contains(summary, "跳过 git diff") {
			t.Fatalf("ensureFinalGitDiff on non-git dir should skip cleanly, got (%v, %q)", checked, summary)
		}
	} else {
		t.Logf("skipping non-git TempDir assertions: an ancestor of %q contains .git", nonGitRoot)
	}
	// Remote hard-block path tracks and returns without approval bypass.
	cb := &remoteCodingCallbacks{}
	out := cb.sshBash(map[string]interface{}{
		"command":     "git status --short 2>/dev/null",
		"working_dir": "/repo",
	})
	if !strings.Contains(out, "拒绝执行被重定向静默") {
		t.Fatalf("remote ssh_bash should hard-block silenced git self-check, got %q", out)
	}
	if len(cb.commandsRun) != 1 || cb.commandsRun[0].Succeeded {
		t.Fatalf("rejection should be tracked as a failed command audit entry, got %#v", cb.commandsRun)
	}
	if !subAgentCommandIsSoftSilencedGitSelfCheckRejection(cb.commandsRun[0]) {
		t.Fatal("silenced-git policy rejection must be a soft failure so retries are not poisoned")
	}
	if unresolved := unresolvedFailedSubAgentCommands(cb.commandsRun); len(unresolved) != 0 {
		t.Fatalf("soft policy rejection must not stay unresolved, got %#v", unresolved)
	}

	// Rejection alone does not satisfy the remote diff gate (and must not be
	// misread as "non-git repository" evidence).
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(cb.commandsRun[0]) {
		t.Fatal("policy rejection must not classify as soft non-git evidence")
	}
	status, summary := summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, cb.commandsRun, 0)
	if status != codingSubAgentQualityMissing {
		t.Fatalf("rejection-only audit should stay MISSING, got (%q, %q)", status, summary)
	}
	if strings.Contains(summary, "不是 Git 仓库") {
		t.Fatalf("rejection-only audit must not claim non-git skip, got %q", summary)
	}

	// After a correct unsilenced retry, the gate should pass (dirty status).
	cb.trackRemoteCommand("git status --short", "/repo", " M main.py\nEXIT: 0", true)
	status, summary = summarizeRemoteDiffSelfCheck([]string{"/repo/main.py"}, cb.commandsRun, 0)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("unsilenced retry after rejection should pass remote diff gate, got (%q, %q)", status, summary)
	}
}

func TestRemoteDiffSelfCheckCommandAllowedByWindowsShellGuard(t *testing.T) {
	previous := remotePlatformGOOS
	remotePlatformGOOS = func() string { return "windows" }
	t.Cleanup(func() { remotePlatformGOOS = previous })

	if msg := rejectDisallowedCodingBashCommand("git status --short; git diff --stat"); msg != "" {
		t.Fatalf("semicolon remote diff self-check should pass Windows shell guard, got %q", msg)
	}
	if msg := rejectDisallowedCodingBashCommand("git status --short && git diff --stat"); msg != "" {
		t.Fatalf("ampersand remote diff self-check should be normalized by the executor, got %q", msg)
	}
	if msg := rejectDisallowedCodingBashCommand("git reset --hard HEAD"); msg == "" {
		t.Fatal("destructive git command should remain rejected")
	}
	if msg := rejectSilencedGitSelfCheckCommand("git status --short 2>/dev/null"); msg == "" {
		t.Fatal("silenced git self-check should be rejected on all platforms")
	}
}

// TestReviewerValidationVocabularyPassesHighRiskClassifier pins layer
// consistency between the corelib reviewer whitelist
// (corelib/codingagent/reviewer_shell.go) and the guiapp high-risk classifier
// (rejectDisallowedCodingBashCommand): every command the whitelist admits must
// reach execution without a classifier denial, otherwise the reviewer sees a
// confusing rejection for a command its own policy granted. If a new
// classifier rule breaks one of these, either exempt it (like 2>&1/1>&2 fd
// duplication) or remove it from the whitelist — never leave both layers
// disagreeing. Keep this list representative of reviewer_shell.go's
// vocabulary; extend it when the whitelist grows.
func TestReviewerValidationVocabularyPassesHighRiskClassifier(t *testing.T) {
	for _, command := range []string{
		"go test ./...",
		"go vet ./...",
		"go build ./...",
		"go test ./... < /dev/null",
		"timeout 60 go test ./...",
		"cd /repo && go test ./...",
		"git status",
		"git diff --stat",
		"git log --oneline -5",
		"git -c core.quotepath=false log",
		"git grep -n TODO .",
		"find . -name *.go",
		"rg -n TODO .",
		"cat go.mod",
		"python -m pytest -q",
		"pytest -q",
		"make test",
		"npm test",
		"cargo test",
		// fourteenth pass: quote/escape-normalized forms the whitelist now
		// admits must stay inside the classifier and evidence-gate agreement
		"\"git\" status",
		"\\git status",
		"rg 'error$'",
		"rg \"err$\"",
		"rg '\\$PATH'",
		"PYTHONPATH=. python -m pytest",
		// fifteenth pass: exec/config-channel deny rules must not regress the
		// project-relative forms
		"npm test --prefix ./packages/foo",
		"make -C build test",
		"pytest -p no:cacheprovider -q",
		// sixteenth pass: bare read-only heads keep their safe forms, and
		// GOWORK=off stays the one allowed workspace direction
		"sort -r --output-delimiter=, list.txt",
		"date -u",
		"GOWORK=off go test ./...",
		// seventeenth pass: timeout's own flags resolve past the wrapper, and
		// npm's project-relative -C alias keeps working
		"timeout -k 5 10 go test ./...",
		"npm -C ./packages/foo test",
		// eighteenth pass: printing forms of the bare heads stay available,
		// and post-subcommand -p remains the patch flag
		"tree /repo/src",
		"hostname",
		"git --no-pager log -p",
		// nineteenth pass: fallback-before-verification keeps the real exit
		// status, and a verification-tailed && chains evidence
		"git status || go test ./...",
		"go test ./... && go vet ./...",
	} {
		if msg := rejectDisallowedCodingBashCommand(command); msg != "" {
			t.Errorf("whitelist-allowed reviewer command %q must pass the high-risk classifier, got %q", command, msg)
		}
		if suppressesVerificationFailure(command) {
			t.Errorf("whitelist-allowed reviewer command %q must not trip the verification-evidence suppression gate", command)
		}
	}
	// the reason the whitelist denies verifier|pipe: the pipeline exit status
	// is the last command's, so the evidence gate reads it as suppression
	if !suppressesVerificationFailure("go test ./... 2>&1 | tail -20") {
		t.Fatal("verifier piped into tail must be flagged as verification-failure suppression")
	}
}

// TestReviewerVerificationVocabularyAgreesAcrossLayers pins the layer
// agreement the nineteenth pass established: for every command shape that is
// (a) inside the reviewer whitelist vocabulary and (b) treated as
// verification by the host evidence gate, the corelib whitelist must refuse
// the failure-masking chain/pipe forms AT GATE TIME — not let them run and
// merely flag them afterwards. This is the cross-layer guard against
// vocabulary drift: if the whitelist widens (e.g. admits a new validation
// head) without extending the validation-head set, or the evidence gate
// starts treating an admitted head as verification that the whitelist's
// chain/pipe denials do not cover, this test fails.
func TestReviewerVerificationVocabularyAgreesAcrossLayers(t *testing.T) {
	verifications := []string{
		// whitelist heads whose verification forms the evidence gate counts
		"go test ./...", "go vet ./...", "go build ./...",
		"cargo test", "cargo check",
		"npm test", "npm run lint",
		"make", "make test",
		"pytest", "pytest -q",
		"python -m pytest", "python -m unittest",
		// wrapper and env-prefix forms resolve to the same verification heads
		"timeout 60 go test ./...",
		"timeout -k 5 10 make test",
	}
	masking := []struct {
		suffix string
		label  string
	}{
		{" || echo ok", "|| fallback masks the exit status"},
		{" | tail -1", "| pipe reports the tail's status"},
		{" & echo bg", "& backgrounding detaches the status"},
		{" && git status", "&& non-verification tail reports the tail's status"},
		{" ; git status", "; non-verification tail reports the tail's status"},
	}
	for _, verification := range verifications {
		if !isSubAgentVerificationCommand(verification) {
			t.Errorf("host evidence gate no longer treats %q as verification — the cross-layer contract list needs updating", verification)
			continue
		}
		for _, m := range masking {
			command := verification + m.suffix
			if ok, reason := codingagent.ReviewerShellGateAllows(map[string]interface{}{"command": command}); ok {
				t.Errorf("whitelist allowed %q (%s) — gate-time denial and evidence-gate marking have drifted apart", command, m.label)
			} else if reason == "" {
				t.Errorf("whitelist denied %q without a reason", command)
			}
		}
	}
	// the benign mirror: a verification command preceded by a non-verification
	// fallback keeps its real exit status and must stay allowed on both layers
	allowed := []string{
		"git status || go test ./...",
		"go test ./... && go vet ./...",
		"go test ./... 2>&1 && go vet ./... 2>&1",
	}
	for _, command := range allowed {
		if ok, reason := codingagent.ReviewerShellGateAllows(map[string]interface{}{"command": command}); !ok {
			t.Errorf("cross-layer benign form %q rejected: %s", command, reason)
		}
	}
}

func TestSubAgentCommandSummarySoftensNonGitDiffSelfCheckFailure(t *testing.T) {
	status, summary := summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "git diff --stat", Succeeded: false, Summary: "fatal: not a git repository"},
	})
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "skipped diff self-check") || strings.Contains(summary, "failed") {
		t.Fatalf("non-git diff self-check command should not be summarized as failed, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "ls -la /home/sysinfo3", Succeeded: false, Summary: "-bash: cd: /home/sysinfo3: No such file or directory\nEXIT: 1"},
	})
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "soft missing-path probe") || strings.Contains(summary, "failed") {
		t.Fatalf("missing-path env probe should summarize as soft, not failed, got (%q, %q)", status, summary)
	}

	failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "git diff --stat", Succeeded: false, Summary: "fatal: not a git repository"},
		{Command: "go test ./...", Succeeded: false, Summary: "compile failed"},
	})
	if len(failed) != 1 || failed[0].Command != "go test ./..." {
		t.Fatalf("only real command failures should remain unresolved, got %#v", failed)
	}

	commandSummary := appendSubAgentCommandSummary("done", []CodingSubAgentCommandResult{
		{Command: "git diff --stat", Succeeded: false, Summary: "fatal: not a git repository"},
	})
	if !strings.Contains(commandSummary, "SKIP: `git diff --stat`") || strings.Contains(commandSummary, "FAIL: `git diff --stat`") {
		t.Fatalf("non-git diff self-check should be shown as skipped, got %q", commandSummary)
	}
}

// Reproduces the remote sysinfo T4 false failure: agent ran a compound git
// self-check with stderr redirected, so only "---" separators + EXIT: 128 remain.
// That must soft-skip and not hard-fail an otherwise successful compile/run step.
func TestSubAgentSoftensSilencedNonGitDiffSelfCheckExit128(t *testing.T) {
	silencedCmd := `cd /home/sysinfo7 && git diff --stat 2>/dev/null; echo "---"; git status --short 2>/dev/null; echo "---"; git log --oneline -5 2>/dev/null`
	silencedSummary := "---\n---\n\nEXIT: 128"
	// Realistic PTY dump shape from production remote coding (SSH chrome +
	// remoteBashCommandWithExitMarker + base64 transport + separators).
	realisticSummary := strings.Join([]string{
		"[ssh_root@www.driverdevelop.com:22_1] 状态: running",
		"$ cd '/home/sysinfo7'",
		"__maclaw_cd_status=$?",
		"if [ $__maclaw_cd_status -ne 0 ]; then",
		"  printf '\\nEXIT: %s\\n' \"$__maclaw_cd_status\"",
		"else",
		"  sh -lc 'cd /home/sysinfo7 && git diff --stat 2>/dev/null; echo \"---\"; git status --short 2>/dev/null'",
		"  __maclaw_cmd_status=$?",
		"  printf '\\nEXIT: %s\\n' \"$__maclaw_cmd_status\"",
		"fi",
		"eval \"$(echo 'Y2QgJy9ob21lL3N5c2luZm83JwpfX21hY2xhd19jZF9zdGF0dXM9JD8KaWY",
		"YgWyAkX19tYWNsYXdfY2Rfc3RhdHVzIC1uZSAwIF07IHRoZW4KICBwcmludGYgJ1xuRVhJVDogJXNc",
		"bicgIiRfX21hY2xhd19jZF9zdGF0dXMiCmVsc2UKICBzaCAtbGMgJ2NkIC9ob21lL3N5c2luZm83",
		"' | base64 -d)\"",
		"---",
		"---",
		"",
		"EXIT: 128",
		"(base) root@VM-0-4-ubuntu:/home/sysinfo7# ",
	}, "\n")

	for _, summary := range []string{silencedSummary, realisticSummary} {
		if !subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
			Command:   silencedCmd,
			Succeeded: false,
			Summary:   summary,
		}) {
			t.Fatalf("silenced EXIT:128 git self-check should be soft non-git failure; summary=%q", summary)
		}
	}

	// Truncated audit summary lost the trailing EXIT line but still has only
	// wrapper noise + separators; stderr was silenced so treat as soft.
	truncatedNoExit := strings.Join([]string{
		"[ssh_root@host:22_1] 状态: running",
		"$ cd '/home/sysinfo7'",
		"eval \"$(echo 'Y2QgJy9ob21lL3N5c2luZm83JwpfX21hY2xhd19jZF9zdGF0dXM9JD8KaWY",
		"YgWyAkX19tYWNsYXdfY2Rfc3RhdHVzIC1uZSAwIF07IHRoZW4KICBwcmludGYgJ1xuRVhJVDogJXNc",
		"' | base64 -d)\"",
		"---",
		"---",
	}, "\n")
	if !subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   silencedCmd,
		Succeeded: false,
		Summary:   truncatedNoExit,
	}) {
		t.Fatal("stderr-silenced git self-check with truncated empty body should soft-skip")
	}

	failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "cmake ..", Succeeded: true, Summary: "Build files written\nEXIT: 0"},
		{Command: "make", Succeeded: true, Summary: "[100%] Built target sysinfo\nEXIT: 0"},
		{Command: "/home/sysinfo7/build/sysinfo", Succeeded: true, Summary: "系统信息报告\nEXIT: 0"},
		{Command: silencedCmd, Succeeded: false, Summary: realisticSummary},
	})
	if len(failed) != 0 {
		t.Fatalf("silenced non-git self-check must not remain unresolved, got %#v", failed)
	}

	status, summary := summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: silencedCmd, Succeeded: false, Summary: realisticSummary},
	})
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "skipped diff self-check") {
		t.Fatalf("silenced EXIT:128 should summarize as skipped diff self-check, got (%q, %q)", status, summary)
	}

	// Real git fatals with body text must stay hard.
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   "git status --short",
		Succeeded: false,
		Summary:   "fatal: bad revision 'HEAD'\nEXIT: 128",
	}) {
		t.Fatal("bad revision should not be treated as soft non-git")
	}

	// Non-128 failures with empty body are not non-git soft skips.
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   "git status --short",
		Succeeded: false,
		Summary:   "EXIT: 1",
	}) {
		t.Fatal("EXIT:1 empty git status should not soft-skip as non-git")
	}

	// Without stderr silencing, empty body + no EXIT is not enough to soft-skip.
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   "git status --short",
		Succeeded: false,
		Summary:   "[ssh_root@host:22_1] 状态: running\n$ git status --short\n",
	}) {
		t.Fatal("empty git status without exit marker or stderr silence should not soft-skip")
	}

	// Mixed pipeline must not soft-skip via silence fallback when EXIT is lost.
	mixedCmd := `git status --short 2>/dev/null; make`
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   mixedCmd,
		Succeeded: false,
		Summary:   "[ssh_root@host:22_1] 状态: running\n$ git status --short 2>/dev/null; make\n---\n",
	}) {
		t.Fatal("mixed git+make command without EXIT must not soft-skip")
	}
	// Mixed + EXIT:128 + empty is soft only when stderr was silenced (text discarded).
	if !subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   mixedCmd,
		Succeeded: false,
		Summary:   "---\nEXIT: 128",
	}) {
		t.Fatal("silenced mixed command with EXIT:128 empty body should soft-skip")
	}
	mixedNoSilence := `git status --short; make`
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   mixedNoSilence,
		Succeeded: false,
		Summary:   "---\nEXIT: 128",
	}) {
		t.Fatal("mixed non-silenced command with EXIT:128 empty body must stay hard")
	}
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   mixedCmd,
		Succeeded: false,
		Summary:   "error: target failed\nEXIT: 2",
	}) {
		t.Fatal("make-style failure body must stay hard")
	}

	// ACP-style exit marker must parse and soft-skip pure git probes.
	if !subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   "git status --short",
		Succeeded: false,
		Summary:   "---EXIT_CODE:128",
	}) {
		t.Fatal("---EXIT_CODE:128 empty pure git self-check should soft-skip")
	}
	code, ok := remoteCodingParseExitMarker("noise\n---EXIT_CODE:128\n")
	if !ok || code != 128 {
		t.Fatalf("remoteCodingParseExitMarker should parse ---EXIT_CODE:128, got (%d, %v)", code, ok)
	}

	// Full stdout+stderr discard form.
	if !subAgentCommandIsSoftNonGitDiffSelfCheckFailure(CodingSubAgentCommandResult{
		Command:   "git status --short >/dev/null 2>&1",
		Succeeded: false,
		Summary:   "EXIT: 128",
	}) {
		t.Fatal(">/dev/null 2>&1 pure git self-check should soft-skip on EXIT:128")
	}

	// printf format scaffolding must not be treated as an EXIT marker line.
	if subAgentIsExitMarkerLine(`printf '\nEXIT: %s\n' "$__maclaw_cmd_status"`) {
		t.Fatal("printf EXIT format string must not count as exit marker")
	}

	// Local failures keep their own diagnostic; PTY noise heuristics must not apply.
	localDiag := commandResultDiagnosticLine("printf: not found\nEXIT: 127")
	if localDiag != "printf: not found" && !strings.Contains(localDiag, "printf") {
		t.Fatalf("local diagnostic should not be rewritten by remote PTY heuristics, got %q", localDiag)
	}

	// A lone 40-char git object id is meaningful body, not base64 transport noise.
	if subAgentDiffSelfCheckMeaningfulBodyEmpty("abcdef0123456789abcdef0123456789abcdef01\nEXIT: 128") {
		t.Fatal("40-char object id must not be treated as empty body noise")
	}

	// compactCommandResult must keep EXIT markers from long PTY dumps.
	longPrelude := strings.Repeat("noise-line-from-remote-pty-wrapper\n", 80)
	longResult := longPrelude + "---\nEXIT: 128\nroot@host:/tmp# "
	compacted := compactCommandResult(longResult)
	if code, ok := remoteCodingParseExitMarker(compacted); !ok || code != 128 {
		t.Fatalf("compactCommandResult should retain EXIT:128, got %q", compacted)
	}

	// Failure banners should prefer EXIT over SSH chrome.
	diag := commandResultDiagnosticLine(realisticSummary)
	if diag != "EXIT: 128" {
		t.Fatalf("commandResultDiagnosticLine should surface EXIT:128, got %q", diag)
	}

	// End-to-end remote quality gate: verified work + realistic silenced git
	// must not produce "## 命令状态" / command(s) failed hard failure.
	cb := &remoteCodingCallbacks{task: "[Plan step T4/5] 编译与测试\n进入 build/ 编译并运行"}
	cb.trackRemoteFileRead("/home/sysinfo7/src/main.cpp")
	cb.trackRemoteCommand("make", "/home/sysinfo7/build", "[100%] Built target sysinfo\nEXIT: 0", true)
	cb.trackRemoteCommand("./sysinfo", "/home/sysinfo7/build", "系统信息报告\nEXIT: 0", true)
	cb.trackRemoteCommand(silencedCmd, "/home/sysinfo7", realisticSummary, false)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "T4 compile and test complete",
		ToolCalls: 4,
	})
	if result.Status != "success" {
		t.Fatalf("T4 with silenced non-git self-check should succeed, got %#v", result)
	}
	if strings.Contains(result.Summary, "## 命令状态") || strings.Contains(result.Error, "command(s) failed") {
		t.Fatalf("silenced git self-check must not produce command failure gate, got %#v", result)
	}

	// A silenced EXIT:128 remains soft for command-failure accounting, but is
	// ambiguous (for example, git log also exits 128 in a valid repo with no
	// commits) and therefore cannot satisfy the post-edit diff evidence gate.
	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand(silencedCmd, "/repo", realisticSummary, false)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "failed" || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" ||
		!strings.Contains(result.Error, "git diff/status") {
		t.Fatalf("ambiguous silenced EXIT:128 must not satisfy post-edit diff evidence, got %#v", result)
	}
}

func TestRemoteReadFileResultUsefulEvidence(t *testing.T) {
	useful := []string{
		"1\tpackage main\n2\tfunc main() {}\n",
		"1\t\n",
		"2\t   \n",
		"3\t\r\n",
		"25\tline\n\n[remote read_file truncated: showing lines 25-25; call again with offset=26]",
		"[remote read_file EOF: offset 1 is beyond scanned file length 0]",
	}
	for _, result := range useful {
		if !remoteReadFileResultHasUsefulEvidence(result) {
			t.Fatalf("remoteReadFileResultHasUsefulEvidence(%q) = false, want true", result)
		}
	}

	notUseful := []string{
		"",
		"[remote read_file binary/non-UTF8: 42 bytes; text line range unavailable for offset=1 limit=200]",
		"[remote read_file EOF: offset 999 is beyond scanned file length 20]",
		"[remote read_file truncated: showing lines 1-200; call again with offset=201]",
	}
	for _, result := range notUseful {
		if remoteReadFileResultHasUsefulEvidence(result) {
			t.Fatalf("remoteReadFileResultHasUsefulEvidence(%q) = true, want false", result)
		}
	}
}

func TestRemoteCodingExplorationCommandClassifier(t *testing.T) {
	positives := []string{
		"rg 'func target' src",
		"ripgrep target src",
		"grep -R target src",
		"git grep target -- '*.go'",
		"codegraph explore target flow",
		"codegraph node gui/remote_coding_subagent.go",
		"bash -lc \"rg target src\"",
	}
	for _, command := range positives {
		if !isRemoteCodingExplorationCommand(command) {
			t.Fatalf("isRemoteCodingExplorationCommand(%q) = false, want true", command)
		}
	}

	negatives := []string{
		"pytest tests",
		"go test ./...",
		"ls -la src",
		"git status --short",
		"codegraph init",
	}
	for _, command := range negatives {
		if isRemoteCodingExplorationCommand(command) {
			t.Fatalf("isRemoteCodingExplorationCommand(%q) = true, want false", command)
		}
	}
}

func TestRemoteCodingTaskStatusCommandAndWorkingDir(t *testing.T) {
	command, workingDir := remoteCodingTaskStatusCommandAndWorkingDir("[completed] task bg_1\ncommand: cd /repo && pytest tests\nstatus: completed\nexit_code: 0\n")
	if command != "pytest tests" || workingDir != "/repo" {
		t.Fatalf("expected command and working dir split, got command=%q workingDir=%q", command, workingDir)
	}

	command, workingDir = remoteCodingTaskStatusCommandAndWorkingDir("[completed] task bg_1\ncommand: cd '/repo with spaces' && go test ./gui\nstatus: completed\nexit_code: 0\n")
	if command != "go test ./gui" || workingDir != "/repo with spaces" {
		t.Fatalf("expected quoted working dir split, got command=%q workingDir=%q", command, workingDir)
	}

	command, workingDir = remoteCodingTaskStatusCommandAndWorkingDir("[completed] task bg_1\ncommand: cd -- /repo && npm test\nstatus: completed\nexit_code: 0\n")
	if command != "npm test" || workingDir != "/repo" {
		t.Fatalf("expected cd -- working dir split, got command=%q workingDir=%q", command, workingDir)
	}

	command, workingDir = remoteCodingTaskStatusCommandAndWorkingDir("[completed] task bg_1\ncommand: cd /repo; pytest tests\nstatus: completed\nexit_code: 0\n")
	if command != "cd /repo; pytest tests" || workingDir != "" {
		t.Fatalf("non-&& cd command should be preserved, got command=%q workingDir=%q", command, workingDir)
	}
}

func TestRemoteCodingTaskCheckResultCanSatisfyVerification(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteTaskCheckResult("[completed] task bg_1\ncommand: cd /repo && pytest tests\nstatus: completed\nexit_code: 0\nprocess_alive: false\n\n--- latest log ---\n1 passed")
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" || !strings.Contains(result.VerificationSummary, "验证命令") {
		t.Fatalf("completed check_task with verifier command should satisfy verification, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteTaskCheckResult("[running] task bg_1\ncommand: cd /repo && pytest tests\nstatus: running\nexit_code: unknown\nprocess_alive: true\n\n--- latest log ---\ncollecting")
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 4,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "verification command") {
		t.Fatalf("running check_task should not satisfy verification, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteTaskCheckResult("[running] task bg_1\ncommand: cd /repo && pytest tests\nstatus: running\nexit_code: unknown\nprocess_alive: true\n\n--- latest log ---\nstatus: completed\nexit_code: 0\n1 passed")
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 4,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "verification command") {
		t.Fatalf("log-only completed status should not satisfy verification, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteTaskCheckResult("[completed] task bg_1\ncommand: cd /repo && pytest tests\nstatus: completed\nexit_code: unknown\nprocess_alive: false\n\n--- latest log ---\nexit_code: 0\n1 passed")
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 5,
	})
	if result.Status != "failed" || !strings.Contains(result.Error, "pytest tests") {
		t.Fatalf("completed check_task with unknown header exit should not use log exit code, got %#v", result)
	}
}

func TestRemoteCodingTaskCheckFailureResolvedBySameWorkingDirCommand(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteTaskCheckResult("[completed] task bg_1\ncommand: cd /repo && pytest tests\nstatus: failed\nexit_code: 1\nprocess_alive: false\n\n--- latest log ---\nFAILED tests/test_main.py")
	cb.trackRemoteCommand("pytest tests", "/repo", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 6,
	})
	if result.Status != "success" || result.QualityStatus != codingSubAgentQualityPassed || result.Summary != "changed file" || strings.Contains(result.Summary, "## 命令状态") {
		t.Fatalf("same working dir rerun should resolve failed check_task command, got %#v", result)
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteFileChanged("/repo/main.py", false)
	cb.trackRemoteFileRead("/repo/main.py")
	cb.trackRemoteTaskCheckResult("[completed] task bg_1\ncommand: cd /repo && pytest tests\nstatus: failed\nexit_code: 1\nprocess_alive: false\n\n--- latest log ---\nFAILED tests/test_main.py")
	cb.trackRemoteCommand("pytest tests", "/other", "1 passed in 0.1s", true)
	cb.trackRemoteCommand("git diff --stat", "/repo", " main.py | 2 +-", true)
	result = cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "changed file",
		ToolCalls: 6,
	})
	if result.Status != "failed" || result.QualityStatus != codingSubAgentQualityFailed || result.Summary != "changed file" || !strings.Contains(result.Error, "pytest tests") {
		t.Fatalf("different working dir rerun should not resolve failed check_task command, got %#v", result)
	}
}

func TestRemoteCodingSubAgentCallbacksAreNilSafe(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("remote coding callbacks should be nil-safe, panicked: %v", r)
		}
	}()

	var nilCB *remoteCodingCallbacks
	if cfg := nilCB.GetLLMConfig(); cfg.URL != "" || cfg.Key != "" {
		t.Fatalf("nil callback config should be empty, got %#v", cfg)
	}
	if nilCB.ShouldStop() {
		t.Fatalf("nil callback should not request stop")
	}
	ctx, release, err := nilCB.LLMRequestContext(1)
	if err != nil || ctx == nil || release == nil {
		t.Fatalf("nil callback should return background request context, ctx=%v release_nil=%v err=%v", ctx, release == nil, err)
	}
	// Release the scheduler lease: a leaked foreground slot starves all
	// background-priority LLM calls for the rest of the package run.
	defer release(nil)
	if prompt := nilCB.BuildSystemPrompt("task", true); !strings.Contains(prompt, "Remote Coding SubAgent") {
		t.Fatalf("nil callback should still build base remote prompt, got %q", prompt)
	}
	tools := nilCB.BuildTools("task")
	if len(tools) == 0 {
		t.Fatalf("nil callback should still expose base remote tools")
	}
	nilCB.OnToken("delta")
	nilCB.OnProgress("progress")
	nilCB.OnToolCall("ssh_list_dir")

	// The static compatibility surface rejects tools with no request-bound
	// snapshot before the (nil) agent is consulted; either way execution is
	// safely refused without a panic.
	if result := nilCB.ExecuteTool("ssh_list_dir", "{}"); !strings.Contains(result, "agent unavailable") && !strings.Contains(result, "static_surface_unavailable") {
		t.Fatalf("nil callback execute should refuse safely, got %q", result)
	}

	cb := &remoteCodingCallbacks{}
	cb.OnToken("delta")
	cb.OnProgress("progress")
	cb.OnToolCall("ssh_list_dir")
	if cb.ShouldStop() {
		t.Fatalf("callback with nil agent should not request stop")
	}
	if result := cb.ExecuteTool("ssh_list_dir", "{}"); !strings.Contains(result, "agent unavailable") {
		t.Fatalf("callback with nil agent should report unavailable agent, got %q", result)
	}

	cb = &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{}}
	if result := cb.ExecuteTool("ssh_check_task", `{"task_id":"task-123"}`); !strings.Contains(result, "handler unavailable") {
		t.Fatalf("ssh_check_task should report unavailable handler instead of panicking, got %q", result)
	}
}

func TestRemoteCodingSubAgentActivityTitleUsesMaintenanceIntent(t *testing.T) {
	if got := (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{maintenance: true}}).userFacingActivityTitle(); got != "远程维护" {
		t.Fatalf("maintenance activity title = %q, want 远程维护", got)
	}
	if got := (&remoteCodingCallbacks{agent: &RemoteCodingSubAgent{}}).userFacingActivityTitle(); got != "远程编码" {
		t.Fatalf("standard activity title = %q, want 远程编码", got)
	}
}

func TestRemoteScopeApprovalProgressMessageUsesMaintenanceIntent(t *testing.T) {
	got := remoteScopeApprovalProgressMessage(ScopeApprovalRequest{
		Kind:        remoteHighRiskApprovalKind,
		Path:        "systemctl restart app",
		ProjectPath: "/srv/app",
		Maintenance: true,
	})
	if !strings.Contains(got, "远程维护") || strings.Contains(got, "远程编码") {
		t.Fatalf("maintenance approval message = %q, want remote maintenance wording", got)
	}
}

func TestRemoteCodingSafetyMessageUsesMaintenanceIntent(t *testing.T) {
	callbacks := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{maintenance: true}}
	got := callbacks.userFacingSafetyActorMessage("编码 SubAgent 禁止执行此命令")
	if !strings.Contains(got, "远程维护") || strings.Contains(got, "远程编码") {
		t.Fatalf("maintenance safety message = %q, want remote maintenance wording", got)
	}
}

func TestRemoteScopeRejectionUsesMaintenanceIntent(t *testing.T) {
	callbacks := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{maintenance: true}}
	got := callbacks.userFacingRemoteScopeRejection("ssh_read_file", "/etc/app.conf", "/srv/app")
	if !strings.Contains(got, "远程维护") || strings.Contains(got, "Remote coding SubAgent") {
		t.Fatalf("maintenance scope rejection = %q, want remote maintenance wording", got)
	}
}

func TestRemoteCodingDirectoryApprovalUsesMaintenanceIntent(t *testing.T) {
	callbacks := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{maintenance: true}}
	got := callbacks.userFacingRemoteAgentMessage("remote coding subagent requests directory creation")
	if !strings.Contains(got, "远程维护") || strings.Contains(strings.ToLower(got), "remote coding subagent") {
		t.Fatalf("maintenance directory approval message = %q, want remote maintenance wording", got)
	}
}

func TestRemoteCodingSubAgentPromptAndToolDefinitionsExposeAliases(t *testing.T) {
	prompt := buildRemoteCodingSystemPrompt("/repo/project", "/repo", "")
	for _, want := range []string{
		"file/file_path/filename/target_path",
		"offset/limit",
		"start/start_line/startLine",
		"lines/num_lines/line_count",
		"ssh_check_task(task_id, tail_lines?)",
		"默认读取前 200 行",
		"old_string/old_content/find/search -> old_str",
		"new_string/new_content/replace/replacement -> new_str",
		"cwd/work_dir -> working_dir",
		"id/task -> task_id",
		"创建远程新文件",
		"每个改过或新建的文件，都要在它最后一次修改或新建之后，再次 ssh_read_file",
		"验证命令不要加管道、|| 或重定向",
		"也不要和 git status/diff 写在同一条命令里",
		"验证跟在最后一次非文档修改之后",
		"其他步骤必须在本步骤验证",
		"修改或新建后用 ssh_bash",
		"运行匹配任务的验证命令",
		"git status --short && git diff --stat",
		"不要用分号、管道或 || 拆开",
		"不要附带 git log",
		"最终回复遵循下面的自适应结构化汇报协议",
		"not a fixed template",
		"修复的问题",
		"优化",
		"Do not use internal audit headings",
		"文件改写必须使用 ssh_edit_file/ssh_write_file",
		"必须用 ssh_check_task 跟进直到得到明确状态/exit_code",
		"git reset/checkout/restore/switch/merge/rebase/stash/add/commit/apply/clean -f",
		"不要用 ssh_bash 执行 rm -r/rm -rf",
		"禁止只回复文字拒绝",
		"2>/dev/null",
		"never put an optional tool in an \"&&\" chain",
		"\"command -v clang++ || true\"",
		"Do not use \"tree\" as a verification dependency",
		"\"find . -maxdepth 3 -print | sort\"",
		"非 Git 仓库",
		"不要附带 git log",
		"codegraph explore",
		"codegraph node",
		"没有 .codegraph/",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("remote prompt should expose alias hint %q, got %q", want, prompt)
		}
	}
	if strings.Contains(prompt, "ssh_bash 只用于") {
		t.Fatal("remote prompt must not say ssh_bash is only for inspection; explicit delete still has to be called")
	}

	defs := remoteCodingToolDefinitions()
	descriptions := make(map[string]string)
	for _, def := range defs {
		fn, _ := def["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		descriptions[name], _ = fn["description"].(string)
		params, _ := fn["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		for propName, propDef := range props {
			prop, _ := propDef.(map[string]interface{})
			desc, _ := prop["description"].(string)
			descriptions[name+"."+propName] = desc
		}
	}

	expectDescriptionContains := func(key string, wants ...string) {
		t.Helper()
		got := descriptions[key]
		if got == "" {
			t.Fatalf("missing remote tool description for %s in %#v", key, descriptions)
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Fatalf("remote tool description %s should contain %q, got %q", key, want, got)
			}
		}
	}

	expectDescriptionContains("ssh_read_file.path", "file/file_path/filename/target_path")
	expectDescriptionContains("ssh_read_file.offset", "start/start_line/startLine")
	expectDescriptionContains("ssh_read_file.limit", "默认 200", "lines/num_lines/line_count", "最大 2000")
	expectDescriptionContains("ssh_write_file", "创建远程新文件", "已有文件默认用 ssh_edit_file", "created=false")
	expectDescriptionContains("ssh_write_file.content", "新文件的完整内容", "一次 ssh_edit_file 放不下")
	expectDescriptionContains("ssh_edit_file", "修改已有文件的默认方式", "old_string/old_content/find/search", "new_string/new_content/replace/replacement")
	expectDescriptionContains("ssh_edit_file.old_str", "old_string/old_content/find/search")
	expectDescriptionContains("ssh_edit_file.new_str", "new_string/new_content/replace/replacement")
	expectDescriptionContains("ssh_bash", "探索、诊断、格式化或验证", "拒绝 git 工作区改写", "递归删除")
	expectDescriptionContains("ssh_bash.command", "探索/诊断/格式化/验证", "不要用它改写文件或 Git 工作区")
	expectDescriptionContains("ssh_bash.working_dir", "cwd/work_dir")
	expectDescriptionContains("ssh_list_dir.path", "dir/directory/root", "file/file_path/filename/target_path")
	expectDescriptionContains("ssh_check_task.task_id", "id/task")
	expectDescriptionContains("ssh_check_task.tail_lines", "默认 50", "tail/lines/limit", "1-1000")
}

func TestRemoteMutatingFileContractIsShared(t *testing.T) {
	contract := remoteCodingMutatingFileContract()
	root := buildRemoteFullCodingEnvironmentPromptPreamble() + buildRemoteCodingSystemPrompt("/repo", "/repo", "")
	procedure := buildRemoteCodingSystemPrompt("/repo", "/repo", "")
	if strings.Count(root, contract) != 1 || strings.Contains(procedure, contract) {
		t.Fatalf("root prompt should quote the shared contract only in the preamble, count=%d", strings.Count(root, contract))
	}
	if !strings.Contains(procedure, "ssh_edit_file 失败时先 ssh_read_file 确认当前内容，再重试") {
		t.Fatal("step 3 should keep the edit-failure retry without the overwrite contract")
	}
	nested := buildRemoteNestedFullCodingEnvironmentPromptPreamble() + procedure
	if strings.Count(nested, contract) != 1 {
		t.Fatalf("nested worker prompt should quote the shared contract only in the nested preamble, count=%d", strings.Count(nested, contract))
	}
	workerHint := remoteCodingSpawnRolePromptHint(codingRoleWorker)
	if strings.Contains(workerHint, contract) || !strings.Contains(workerHint, "ssh_edit_file") || !strings.Contains(workerHint, "ssh_write_file") {
		t.Fatalf("worker role hint should name the edit/write tools without repeating the overwrite contract: %q", workerHint)
	}
	withTask := buildRemoteNestedFullCodingEnvironmentPromptPreamble() + buildRemoteCodingSystemPrompt("/repo", "/repo", workerHint)
	if strings.Count(withTask, contract) != 1 {
		t.Fatalf("spawned worker prompt should keep the contract in the nested preamble only, count=%d", strings.Count(withTask, contract))
	}
	for _, role := range []codingSubAgentRole{codingRoleExplorer, codingRoleReviewer} {
		text := remoteCodingSpawnRolePromptHint(role) + buildRemoteInspectionRoleSystemPrompt("/repo", "/repo", role, "")
		if strings.Contains(text, contract) || strings.Contains(text, "覆盖已有文件") {
			t.Fatalf("%s prompt must stay read-only", role)
		}
	}
	var writeDesc, editDesc, contentDesc string
	for _, def := range remoteCodingToolDefinitions() {
		fn, _ := def["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		desc, _ := fn["description"].(string)
		params, _ := fn["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		switch name {
		case "ssh_write_file":
			writeDesc = desc
			content, _ := props["content"].(map[string]interface{})
			contentDesc, _ = content["description"].(string)
		case "ssh_edit_file":
			editDesc = desc
		}
	}
	for _, got := range []string{writeDesc, editDesc} {
		if !strings.Contains(got, contract) {
			t.Fatalf("tool text missing shared contract: %q", got)
		}
	}
	if strings.Contains(contentDesc, contract) {
		t.Fatalf("content parameter should keep the size exception without repeating the full contract: %q", contentDesc)
	}
	notFoundHint := remoteEditFileRecoveryHint("ERROR: old_str not found in file")
	if strings.Contains(notFoundHint, contract) || !strings.Contains(notFoundHint, "重试 ssh_edit_file") {
		t.Fatalf("missing old_str should retry edit without offering overwrite: %q", notFoundHint)
	}
	missingFile := remoteEditFileRecoveryHint("ERROR: file not found: /repo/main.py")
	if !strings.Contains(missingFile, "新建用 ssh_write_file") || strings.Contains(missingFile, "覆盖已有文件") {
		t.Fatalf("missing file should say create, not overwrite: %q", missingFile)
	}
	ambiguous := remoteEditFileRecoveryHint("ERROR: old_str matches 2 locations (must be unique)")
	if !strings.Contains(ambiguous, "不要改用 ssh_write_file") || strings.Contains(ambiguous, "才覆盖已有文件") {
		t.Fatalf("non-unique match must not offer overwrite: %q", ambiguous)
	}
	if remoteEditFileRecoveryHint("remote coding subagent: handler unavailable") != "" {
		t.Fatal("transport failure must not get the edit/write contract")
	}
}

func TestRemoteCorrelatedPromptUsesSSHTools(t *testing.T) {
	on := true
	root := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		projectDir:                "/repo",
		workDir:                   "/repo",
		correlatedRemoteExecution: true,
	}, qualityGateEnabled: &on}
	prompt := root.BuildSystemPrompt("fix parser", true)
	if strings.Contains(prompt, "list_directory / read_file / glob") || strings.Contains(prompt, "list_directory/Glob/ripgrep") {
		t.Fatalf("remote prompt still teaches local tool names: %.240q", prompt)
	}
	for _, want := range []string{"全功能远程编程环境", "ssh_read_file", "ssh_edit_file", "ssh_bash"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("remote prompt missing %q", want)
		}
	}

	nested := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		projectDir:                "/repo",
		workDir:                   "/repo",
		nestDepth:                 1,
		role:                      codingRoleWorker,
		correlatedRemoteExecution: true,
	}, qualityGateEnabled: &on}
	nestedPrompt := nested.BuildSystemPrompt("fix parser", true)
	if strings.Contains(nestedPrompt, "隔离 git worktree") || strings.Contains(nestedPrompt, "用 spawn_coding_agent 派生子代理") {
		t.Fatalf("nested remote worker prompt should not use the local worktree/spawn pitch: %.240q", nestedPrompt)
	}
	reviewer := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		projectDir:                "/repo",
		workDir:                   "/repo",
		nestDepth:                 1,
		role:                      codingRoleReviewer,
		correlatedRemoteExecution: true,
	}, qualityGateEnabled: &on}
	reviewPrompt := reviewer.BuildSystemPrompt("review the diff", true)
	if strings.Contains(reviewPrompt, "与 git_diff") || strings.Contains(reviewPrompt, "隔离 git worktree") {
		t.Fatalf("remote reviewer prompt still uses local role guidance: %.240q", reviewPrompt)
	}
	if !strings.Contains(reviewPrompt, "ssh_bash") {
		t.Fatal("remote reviewer prompt should name ssh_bash")
	}
}

func TestRemoteCodingSubAgentRejectsHighRiskBashBeforeSSH(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{projectDir: "/repo/project"}}
	for _, command := range []string{
		"git reset --hard HEAD",
		"git checkout -- .",
		"rm -rf build",
		"echo x |& rm -rf build",
		"find . -name '*.go' -delete",
		"find . -exec rm {} \\;",
		"find src -fprint0 files.list",
		"sed -i 's/a/b/' src/main.go",
		"python -c \"open('src/main.go','w').write('x')\"",
	} {
		result := cb.sshBash(map[string]interface{}{"command": command})
		if !strings.Contains(result, "拒绝执行高风险命令") || !strings.Contains(result, "远程编码 SubAgent") {
			t.Fatalf("remote ssh_bash should reject high-risk command %q before SSH, got %q", command, result)
		}
		if strings.Contains(result, "handler unavailable") {
			t.Fatalf("remote ssh_bash should reject %q before checking SSH handler, got %q", command, result)
		}
	}
}

func TestCodingBashClassifierAllowsReadOnlyFind(t *testing.T) {
	for _, command := range []string{
		"find . -name '*.go'",
		"find . -type f -name x | head -5",
		"git status |& cat",
	} {
		if msg := rejectDisallowedCodingBashCommand(command); msg != "" {
			t.Fatalf("read-only command should not be rejected: %q: %s", command, msg)
		}
	}
}

func TestDirectoryCreationShellMutationGuard(t *testing.T) {
	for _, command := range []string{
		"mkdir -p build",
		"mkdir --mode 755 generated && mkdir -- cache",
	} {
		if !hasOnlyDirectoryCreationShellMutation(command) {
			t.Fatalf("directory-only command should be eligible for scoped approval: %q", command)
		}
	}
	for _, command := range []string{
		"mkdir build; touch build/marker",
		"mkdir $TARGET",
		"mkdir build && go test ./...",
		"mkdir -p",
	} {
		if hasOnlyDirectoryCreationShellMutation(command) {
			t.Fatalf("non-static or mixed command should not be eligible for scoped approval: %q", command)
		}
	}
}

func TestRemoteShellDirectoryCreationTargets(t *testing.T) {
	targets, ok := remoteShellDirectoryCreationTargets("mkdir -p generated && mkdir --mode 755 ../shared", "/repo/project")
	if !ok {
		t.Fatal("static mkdir targets should be parsed")
	}
	want := []string{"/repo/project/generated", "/repo/shared"}
	if !reflect.DeepEqual(targets, want) {
		t.Fatalf("directory targets = %#v, want %#v", targets, want)
	}
	if _, ok := remoteShellDirectoryCreationTargets("mkdir $TARGET", "/repo/project"); ok {
		t.Fatal("dynamic directory target should not be parsed for scoped approval")
	}
}
func TestRemoteCodingSubAgentDirectoryCreationRequestsScopedApproval(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{projectDir: "/repo/project"}}
	var gotReq ScopeApprovalRequest
	cb.agent.SetHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		gotReq = req
		return ScopeApprovalAllowOnce
	}, false)

	result := cb.sshBash(map[string]interface{}{"command": "mkdir -p generated"})
	if !strings.Contains(result, "handler unavailable") {
		t.Fatalf("approved directory creation should proceed to SSH handler, got %q", result)
	}
	if gotReq.ToolName != remoteSSHBashToolName || gotReq.Kind != remoteDirectoryWriteKind || gotReq.Path != "/repo/project" || gotReq.ProjectPath != "/repo/project" {
		t.Fatalf("directory approval request = %#v", gotReq)
	}
}
func TestRemoteCodingSubAgentDirectoryApprovalPersistsForDirectory(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{projectDir: "/repo/project"}}
	calls := 0
	cb.agent.SetHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		calls++
		if req.Kind != remoteDirectoryWriteKind {
			t.Fatalf("approval kind = %q, want %q", req.Kind, remoteDirectoryWriteKind)
		}
		return ScopeApprovalAllowDir
	}, false)

	for _, command := range []string{"mkdir generated", "mkdir artifacts"} {
		result := cb.sshBash(map[string]interface{}{"command": command})
		if !strings.Contains(result, "handler unavailable") {
			t.Fatalf("approved directory command should proceed to SSH handler, command=%q result=%q", command, result)
		}
	}
	if calls != 1 {
		t.Fatalf("directory approval should be reused within the approved directory, calls=%d", calls)
	}
}
func TestRemoteCodingSubAgentHighRiskBashCanBeUserApproved(t *testing.T) {
	cb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{projectDir: "/repo/project"},
	}
	var gotReq ScopeApprovalRequest
	cb.agent.SetHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		gotReq = req
		return ScopeApprovalAllowOnce
	}, false)

	result := cb.sshBash(map[string]interface{}{
		"command":     "git reset --hard HEAD",
		"working_dir": "sub",
	})
	if strings.Contains(result, "拒绝执行高风险命令") {
		t.Fatalf("allow_once should bypass high-risk guardrail, got %q", result)
	}
	if !strings.Contains(result, "handler unavailable") {
		t.Fatalf("approved command should proceed to SSH handler, got %q", result)
	}
	if gotReq.ToolName != remoteSSHBashToolName || gotReq.Path != "git reset --hard HEAD" || gotReq.ProjectPath != "/repo/project/sub" {
		t.Fatalf("approval request = %#v", gotReq)
	}
	if gotReq.Kind != remoteHighRiskApprovalKind || gotReq.AutoAllow || !strings.Contains(gotReq.Message, "拒绝执行高风险命令") {
		t.Fatalf("high-risk approval metadata = %#v", gotReq)
	}
}

func TestLocalCodingHighRiskApprovalCanBeUserApproved(t *testing.T) {
	var got ScopeApprovalRequest
	state := newScopeApprovalState(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		got = req
		return ScopeApprovalAllowOnce
	}, false)

	if msg := state.checkHighRisk("bash", "git reset --hard HEAD", `D:\testdriver`, `D:\testdriver`, "拒绝执行高风险命令"); msg != "" {
		t.Fatalf("allow_once should allow the guarded command, got %q", msg)
	}
	if got.ToolName != "bash" || got.Kind != localHighRiskApprovalKind || got.Path != "git reset --hard HEAD" || got.AutoAllow {
		t.Fatalf("local high-risk approval request = %#v", got)
	}
}

func TestLocalCodingHighRiskApprovalRejectsAllowDirectory(t *testing.T) {
	state := newScopeApprovalState(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		return ScopeApprovalAllowDir
	}, false)
	if msg := state.checkHighRisk("bash", "git reset --hard HEAD", `D:\testdriver`, `D:\testdriver`, "拒绝执行高风险命令"); msg == "" {
		t.Fatal("allow_dir must not approve a high-risk command")
	}
}

func TestScopeApprovalTimeoutAlwaysDenies(t *testing.T) {
	for _, kind := range []string{"", remoteDirectoryWriteKind, remotePathAccessKind, localHighRiskApprovalKind, remoteHighRiskApprovalKind} {
		if got := remoteScopeApprovalTimeoutDecision(ScopeApprovalRequest{Kind: kind, AutoAllow: true}); got != ScopeApprovalDeny {
			t.Fatalf("timeout decision for kind %q = %q, want deny", kind, got)
		}
	}
}

func TestScopeApprovalAuditRecordsAllowedDecision(t *testing.T) {
	tmpHome := t.TempDir()
	app := &App{testHomeDir: tmpHome}
	handler := &IMMessageHandler{app: app}
	t.Cleanup(func() {
		if app.auditLog != nil {
			_ = app.auditLog.Close()
		}
	})
	recordScopeApprovalAudit(handler, "scope_test", ScopeApprovalRequest{
		ToolName:    "bash",
		Path:        "git reset --hard HEAD",
		ProjectPath: `D:\testdriver`,
		Kind:        localHighRiskApprovalKind,
	}, ScopeApprovalAllowOnce, "user")

	app.ensureAuditLog()
	entries, err := app.auditLog.Query(security.AuditFilter{})
	if err != nil || len(entries) != 1 {
		t.Fatalf("audit entries = %d, err = %v", len(entries), err)
	}
	if entries[0].PolicyAction != security.PolicyUserOverride || !strings.Contains(entries[0].Result, "allow_once") {
		t.Fatalf("allowed approval audit = %#v", entries[0])
	}
	if entries[0].Arguments["decision"] != string(ScopeApprovalAllowOnce) || entries[0].Arguments["source"] != "user" {
		t.Fatalf("structured approval decision = %#v", entries[0].Arguments)
	}
}

func TestRemoteCodingSubAgentHighRiskBashFullAccessPersistsForTask(t *testing.T) {
	cb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{projectDir: "/repo/project"},
	}
	calls := 0
	cb.agent.SetHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		calls++
		return ScopeApprovalFullAccess
	}, false)

	first := cb.sshBash(map[string]interface{}{"command": "git reset --hard HEAD"})
	second := cb.sshBash(map[string]interface{}{"command": "rm -rf build"})
	if strings.Contains(first, "拒绝执行高风险命令") || strings.Contains(second, "拒绝执行高风险命令") {
		t.Fatalf("full_access should bypass high-risk guardrail, first=%q second=%q", first, second)
	}
	if calls != 1 {
		t.Fatalf("full_access should avoid prompting again, calls=%d", calls)
	}
}

func TestRemoteCodingSubAgentHighRiskBashRejectsDirectoryApprovalDecision(t *testing.T) {
	cb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{projectDir: "/repo/project"},
	}
	cb.agent.SetHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		return ScopeApprovalAllowDir
	}, false)

	result := cb.sshBash(map[string]interface{}{"command": "git reset --hard HEAD"})
	if !strings.Contains(result, "拒绝执行高风险命令") {
		t.Fatalf("allow_dir should not bypass high-risk command guardrail, got %q", result)
	}
}

func TestRemoteCodingSubAgentSetCallbacksPreservesExplicitHighRiskApproval(t *testing.T) {
	agent := &RemoteCodingSubAgent{projectDir: "/repo/project"}
	calls := 0
	agent.SetHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		calls++
		return ScopeApprovalAllowOnce
	}, false)
	agent.SetCallbacks(nil, nil)

	cb := &remoteCodingCallbacks{agent: agent}
	result := cb.sshBash(map[string]interface{}{"command": "git reset --hard HEAD"})
	if strings.Contains(result, "拒绝执行高风险命令") {
		t.Fatalf("explicit approval callback should survive SetCallbacks, got %q", result)
	}
	if calls != 1 {
		t.Fatalf("explicit approval callback calls = %d, want 1", calls)
	}
}

func TestRemoteCodingSubAgentSetCallbacksPreservesAutoHighRiskFullAccess(t *testing.T) {
	agent := &RemoteCodingSubAgent{
		handler:    &IMMessageHandler{app: &App{}},
		projectDir: "/repo/project",
	}
	agent.setHighRiskApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		t.Fatalf("auto callback with full access should not be called")
		return ScopeApprovalDeny
	}, true, false, false)
	state := agent.highRiskApproval
	agent.SetCallbacks(nil, nil)
	if agent.highRiskApproval != state {
		t.Fatalf("auto callback refresh should preserve high-risk approval state")
	}

	cb := &remoteCodingCallbacks{agent: agent}
	result := cb.sshBash(map[string]interface{}{"command": "git reset --hard HEAD"})
	if strings.Contains(result, "拒绝执行高风险命令") {
		t.Fatalf("auto full_access should survive callback refresh, got %q", result)
	}
}

func TestRemoteCodingSubAgentAutoHighRiskRefreshDoesNotRevokeFullAccess(t *testing.T) {
	state := newRemoteHighRiskApprovalState(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		return ScopeApprovalDeny
	}, true)
	state.configure(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		return ScopeApprovalDeny
	}, false, true)

	result := state.check("git reset --hard HEAD", "/repo/project", "拒绝执行高风险命令")
	if result != "" {
		t.Fatalf("preserveFullAccess configure should not revoke full access, got %q", result)
	}
}

func TestRemoteShellQuoteEscapesSingleQuotes(t *testing.T) {
	got := remoteShellQuote("/repo/O'Reilly/app")
	want := "'/repo/O'\\''Reilly/app'"
	if got != want {
		t.Fatalf("remoteShellQuote single quote escaping = %q, want %q", got, want)
	}
	command := fmt.Sprintf("cd %s && ls -la %s", got, remoteShellQuote("src's"))
	if strings.Contains(command, "O'Reilly") || !strings.Contains(command, "'\\''") {
		t.Fatalf("remote shell command should not contain unescaped single quote payload, got %q", command)
	}
}

func TestRemoteBashCommandWithExitMarker(t *testing.T) {
	command := remoteBashCommandWithExitMarker("/repo/O'Reilly/app", "pytest tests")
	for _, want := range []string{
		"cd '/repo/O'\\''Reilly/app'",
		"sh -lc 'pytest tests'",
		"EXIT: %s",
		"__maclaw_cmd_status=$?",
		"__maclaw_cd_status=$?",
	} {
		if !strings.Contains(command, want) {
			t.Fatalf("remote bash wrapper should contain %q, got %q", want, command)
		}
	}
	exitCommand := remoteBashCommandWithExitMarker("/repo", "echo before; exit 7")
	if !strings.Contains(exitCommand, "sh -lc 'echo before; exit 7'") || !strings.Contains(exitCommand, "printf '\\nEXIT: %s\\n'") {
		t.Fatalf("remote bash wrapper should run user command in child shell and still print EXIT, got %q", exitCommand)
	}
	quotedCommand := remoteBashCommandWithExitMarker("/repo", "python -c 'print(1)'")
	if !strings.Contains(quotedCommand, "python -c '\\''print(1)'\\'''") {
		t.Fatalf("remote bash wrapper should shell-quote nested single quotes, got %q", quotedCommand)
	}
	if got := remoteCodingToolOutcome("pytest failed\nEXIT: 1"); got != "failed" {
		t.Fatalf("remote bash EXIT marker should drive failed outcome, got %q", got)
	}
	if got := remoteCodingToolOutcome("1 passed\nEXIT: 0"); got != "success" {
		t.Fatalf("remote bash EXIT 0 marker should remain success, got %q", got)
	}
	if got := remoteCodingToolOutcome("program output\nEXIT: 0\npanic: transport failed"); got != "failed" {
		t.Fatalf("non-terminal program marker must not hide a later failure, got %q", got)
	}
	if got := remoteCodingToolOutcome("1 passed\nEXIT: 0\nroot@host:/repo#"); got != "success" {
		t.Fatalf("terminal marker followed only by PTY prompt should remain authoritative, got %q", got)
	}
}

func TestRemoteCodingSubAgentKnowledgeSearchDoesNotRequireSSHHandler(t *testing.T) {
	store, err := knowledge.NewCodingKnowledgeStore(filepath.Join(t.TempDir(), "coding_knowledge.db"))
	if err != nil {
		t.Fatalf("NewCodingKnowledgeStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	_, err = store.SaveExperience(context.Background(), knowledge.CodingExperience{
		Title:            "Remote alias normalization",
		Category:         "pattern",
		Scope:            "language",
		Language:         "python",
		TriggerCondition: "remote alias normalization",
		Content:          "Remote coding tools should normalize old_string and replacement aliases before dispatch.",
		Status:           knowledge.CodingStatusActive,
		Confidence:       0.9,
	})
	if err != nil {
		t.Fatalf("SaveExperience: %v", err)
	}

	cb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{
			codingKB: store,
			// handler intentionally nil: coding knowledge search does not need SSH.
		},
	}
	result := cb.executeRemoteTool("coding_knowledge_search", `{"question":"remote alias normalization"}`)
	if strings.Contains(result, "handler unavailable") {
		t.Fatalf("coding knowledge search should not require SSH handler, got %q", result)
	}
	if !strings.Contains(result, "Remote alias normalization") || !strings.Contains(result, "old_string") {
		t.Fatalf("coding knowledge search should return matching experience, got %q", result)
	}

	sshResult := cb.executeRemoteTool("ssh_list_dir", "{}")
	if !strings.Contains(sshResult, "handler unavailable") {
		t.Fatalf("SSH tools should still require handler, got %q", sshResult)
	}

	unknownResult := cb.executeRemoteTool("not_a_remote_tool", "{}")
	if !strings.Contains(unknownResult, "unknown tool") || strings.Contains(unknownResult, "handler unavailable") {
		t.Fatalf("unknown tools should report unknown without requiring handler, got %q", unknownResult)
	}
}

func TestRemoteCodingKnowledgePromptScopesExperiencesToProject(t *testing.T) {
	store, err := knowledge.NewCodingKnowledgeStore(filepath.Join(t.TempDir(), "coding_knowledge.db"))
	if err != nil {
		t.Fatalf("NewCodingKnowledgeStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	for _, exp := range []knowledge.CodingExperience{
		{Title: "shared remote guidance", Scope: knowledge.CodingScopeUniversal, TriggerCondition: "remote project knowledge", Content: "shared remote project knowledge", Status: knowledge.CodingStatusActive},
		{Title: "target remote guidance", Scope: knowledge.CodingScopeProject, ProjectPath: "/repo/target", TriggerCondition: "remote project knowledge", Content: "target remote project knowledge", Status: knowledge.CodingStatusActive},
		{Title: "other remote guidance", Scope: knowledge.CodingScopeProject, ProjectPath: "/repo/other", TriggerCondition: "remote project knowledge", Content: "other remote project knowledge", Status: knowledge.CodingStatusActive},
		{Title: "candidate remote guidance", Scope: knowledge.CodingScopeProject, ProjectPath: "/repo/target", TriggerCondition: "remote project knowledge", Content: "candidate remote project knowledge", Status: knowledge.CodingStatusCandidate},
	} {
		if _, err := store.SaveExperience(ctx, exp); err != nil {
			t.Fatalf("SaveExperience(%q): %v", exp.Title, err)
		}
	}

	sections := (&remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{codingKB: store, projectDir: "/repo/target"},
		task:  "remote project knowledge",
	}).buildRemoteKnowledgePromptSections()
	for _, want := range []string{"shared remote guidance", "target remote guidance"} {
		if !strings.Contains(sections, want) {
			t.Fatalf("remote prompt omitted %q: %q", want, sections)
		}
	}
	for _, forbidden := range []string{"other remote guidance", "candidate remote guidance"} {
		if strings.Contains(sections, forbidden) {
			t.Fatalf("remote prompt leaked %q: %q", forbidden, sections)
		}
	}
}

func TestRemoteCodingSubAgentImageKnowledgeSearchDoesNotRequireSSHHandler(t *testing.T) {
	dataDir := t.TempDir()
	assets, err := knowledge.NewImageAssetManager(dataDir)
	if err != nil {
		t.Fatalf("NewImageAssetManager: %v", err)
	}
	if _, err := assets.SaveImageFromBytes("image-source", onePixelPNGForKnowledgeImageToolTest(), ".png"); err != nil {
		t.Fatalf("SaveImageFromBytes: %v", err)
	}
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	store.SetDesktopOwnerStamp(desktopUserID)
	store.SetImageAssetManager(assets)
	ctx := context.Background()
	if err := store.SaveSource(ctx, knowledge.Source{ID: "image-source", Kind: knowledge.SourceKindImage, URI: "file://diagram.png", Title: "Gateway", Status: knowledge.StatusParsed}); err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{ID: "image-node", SourceID: "image-source", Type: knowledge.NodeTypeImage, Title: "Gateway diagram", Text: "production gateway architecture diagram", Metadata: map[string]string{knowledge.MetaImageAssetID: "image-source"}}); err != nil {
		t.Fatalf("SaveDocumentNode: %v", err)
	}
	if err := store.SaveSource(ctx, knowledge.Source{ID: "other-image-source", Kind: knowledge.SourceKindImage, URI: "file://other-diagram.png", Title: "Other gateway", Status: knowledge.StatusParsed}); err != nil {
		t.Fatalf("SaveSource(other): %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{ID: "other-image-node", SourceID: "other-image-source", Type: knowledge.NodeTypeImage, Title: "Other gateway diagram", Text: "production gateway architecture diagram"}); err != nil {
		t.Fatalf("SaveDocumentNode(other): %v", err)
	}

	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: store}}
	result := cb.executeRemoteTool("knowledge_image_search", `{"query":"gateway architecture","source_ids":["image-source"]}`)
	if strings.Contains(result, "handler unavailable") {
		t.Fatalf("image knowledge search should not require SSH handler, got %q", result)
	}
	if !strings.Contains(result, "Gateway diagram") || !strings.Contains(result, "[KB_IMAGE:image-source|") {
		t.Fatalf("image knowledge search should return displayable evidence, got %q", result)
	}
	if strings.Contains(result, dataDir) {
		t.Fatalf("image knowledge search leaked local asset path: %q", result)
	}
	if strings.Contains(result, "Other gateway diagram") {
		t.Fatalf("image knowledge search ignored source filter: %q", result)
	}

	general := cb.executeRemoteTool("knowledge_search", `{"query":"gateway architecture"}`)
	if !strings.Contains(general, "production gateway architecture diagram") {
		t.Fatalf("general knowledge search should retain image text evidence, got %q", general)
	}
	if strings.Contains(general, "[KB_IMAGE:") || strings.Contains(general, "data:image/jpeg;base64,") || strings.Contains(general, dataDir) {
		t.Fatalf("general knowledge search leaked display media or asset path: %q", general)
	}
}

func TestCodingImageSearchNeverUsesAbsolutePathMetadataAsDisplayEvidence(t *testing.T) {
	privatePath := `C:\\private\\knowledge_assets\\gateway.png`
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetDesktopOwnerStamp(desktopUserID)
	ctx := context.Background()
	if err := store.SaveSource(ctx, knowledge.Source{
		ID:           "path-free-image",
		Kind:         knowledge.SourceKindImage,
		URI:          privatePath,
		CanonicalURI: "file://" + strings.ReplaceAll(privatePath, `\\`, "/"),
		RelativePath: privatePath,
		Title:        privatePath,
		Status:       knowledge.StatusParsed,
	}); err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{
		ID:       "path-free-image-node",
		SourceID: "path-free-image",
		Type:     knowledge.NodeTypeImage,
		Title:    privatePath,
		Text:     "gateway architecture image evidence",
	}); err != nil {
		t.Fatalf("SaveDocumentNode: %v", err)
	}

	callbacks := &codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: store}}
	remoteCallbacks := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: store}}
	local := callbacks.executeKnowledgeImageSearch(`{"query":"gateway architecture"}`)
	remote := remoteCallbacks.executeRemoteKnowledgeImageSearch(`{"query":"gateway architecture"}`)
	localGeneral := callbacks.executeKnowledgeSearch(`{"query":"gateway architecture"}`)
	remoteGeneral := remoteCallbacks.executeRemoteKnowledgeSearch(`{"query":"gateway architecture"}`)
	for name, output := range map[string]string{"local_image": local.Text, "remote_image": remote, "local_general": localGeneral.Text, "remote_general": remoteGeneral} {
		if strings.Contains(output, privatePath) || strings.Contains(output, "file://") {
			t.Fatalf("%s coding image search leaked host path metadata: %q", name, output)
		}
		if !strings.Contains(output, "image evidence") {
			t.Fatalf("%s coding image search lost safe evidence: %q", name, output)
		}
		if (name == "local_image" || name == "remote_image") && !strings.Contains(output, "path-free-image") {
			t.Fatalf("%s dedicated image search lost safe source identity: %q", name, output)
		}
	}
}

func TestRemoteCodingKnowledgeUnavailableDoesNotFailToolTurn(t *testing.T) {
	codingStore, err := knowledge.NewCodingKnowledgeStore(filepath.Join(t.TempDir(), "coding_knowledge.db"))
	if err != nil {
		t.Fatalf("NewCodingKnowledgeStore: %v", err)
	}
	if err := codingStore.Close(); err != nil {
		t.Fatalf("close coding knowledge store: %v", err)
	}

	generalStore, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := generalStore.Close(); err != nil {
		t.Fatalf("close general knowledge store: %v", err)
	}

	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		codingKB:   codingStore,
		generalKB:  generalStore,
		projectDir: "/repo/project",
	}}
	for _, toolName := range []string{"coding_knowledge_search", "knowledge_search", "knowledge_image_search"} {
		t.Run(toolName, func(t *testing.T) {
			result := cb.ExecuteToolStructured(toolName, `{"query":"runtime evidence"}`)
			if result.Outcome != agent.ToolExecutionOutcomeOK {
				t.Fatalf("knowledge retrieval outage must be advisory, outcome=%q result=%q", result.Outcome, result.Result)
			}
			if !strings.Contains(result.Result, "知识库当前不可用") {
				t.Fatalf("expected degraded knowledge guidance, got %q", result.Result)
			}
		})
	}
}

func TestRemoteCodingKnowledgeUnavailableMarkerIsNotContentHeuristic(t *testing.T) {
	if !remoteCodingKnowledgeUnavailableResult("coding_knowledge_search", "编程知识库当前不可用；请继续使用一手证据。") {
		t.Fatal("fixed coding knowledge outage envelope should be recognized")
	}
	if remoteCodingKnowledgeUnavailableResult("coding_knowledge_search", "项目文档提到：编程知识库当前不可用；请改用本地文件。") {
		t.Fatal("recalled document content must not change the tool execution outcome")
	}
	if remoteCodingKnowledgeUnavailableResult("coding_knowledge_search", "项目知识库当前不可用；请使用 ssh_read_file。") {
		t.Fatal("an outage envelope from a different tool must not change the tool execution outcome")
	}
}

func TestRemoteRuntimeShouldStopAfterDurableAttemptClosure(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	now := time.Now().UTC()
	task, err := store.CreateTask(codingruntime.Task{TaskID: "remote-runtime-stop", ProjectRef: "/srv/repo", Mode: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(task.TaskID, "owner", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: "/srv/repo", Mode: "remote"}, now)
	if err != nil {
		t.Fatal(err)
	}
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{runtimeStore: store, runtimeAttempt: attempt}}
	if cb.ShouldStop() {
		t.Fatal("running Runtime attempt must keep the remote loop live")
	}
	if _, err := store.CancelTask(task.TaskID, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if !cb.ShouldStop() {
		t.Fatal("cancelled Runtime attempt must stop the remote loop before another tool turn")
	}
}

func TestLocalRuntimeShouldStopAfterDurableAttemptClosure(t *testing.T) {
	store := codingruntime.NewMemoryStore()
	now := time.Now().UTC()
	task, err := store.CreateTask(codingruntime.Task{TaskID: "local-runtime-stop", ProjectRef: t.TempDir(), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(task.TaskID, "owner", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: task.ProjectRef, Mode: "local"}, now)
	if err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{runtimeStore: store, runtimeAttempt: attempt}}
	if cb.ShouldStop() {
		t.Fatal("running Runtime attempt must keep the local loop live")
	}
	if _, err := store.CancelTask(task.TaskID, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if !cb.ShouldStop() {
		t.Fatal("cancelled Runtime attempt must stop the local loop before another tool turn")
	}
}

func TestRemoteCodingKnowledgeOutageEmitsSuccessfulAdvisoryEvent(t *testing.T) {
	store, err := knowledge.NewCodingKnowledgeStore(filepath.Join(t.TempDir(), "coding_knowledge.db"))
	if err != nil {
		t.Fatalf("NewCodingKnowledgeStore: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close coding knowledge store: %v", err)
	}

	var progress []string
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		codingKB: store,
		onProgress: func(text string) {
			progress = append(progress, text)
		},
	}}
	result := cb.ExecuteToolStructured("coding_knowledge_search", `{"query":"runtime evidence"}`)
	if result.Outcome != agent.ToolExecutionOutcomeOK {
		t.Fatalf("knowledge retrieval outage must be advisory, outcome=%q result=%q", result.Outcome, result.Result)
	}
	for _, line := range progress {
		event, ok := parseCodingAgentEventText(line)
		if !ok || event.Event != codingAgentEventKindToolFinished.String() {
			continue
		}
		if event.Outcome != "success" || event.Summary != "" {
			t.Fatalf("advisory knowledge outage event=%#v, want success without failure summary", event)
		}
		return
	}
	t.Fatalf("missing tool finished event in %#v", progress)
}

func TestCodingKnowledgeUnavailableDoesNotFailToolTurn(t *testing.T) {
	codingStore, err := knowledge.NewCodingKnowledgeStore(filepath.Join(t.TempDir(), "coding_knowledge.db"))
	if err != nil {
		t.Fatalf("NewCodingKnowledgeStore: %v", err)
	}
	if err := codingStore.Close(); err != nil {
		t.Fatalf("close coding knowledge store: %v", err)
	}

	generalStore, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := generalStore.Close(); err != nil {
		t.Fatalf("close general knowledge store: %v", err)
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		codingKB:    codingStore,
		generalKB:   generalStore,
		projectPath: t.TempDir(),
	}}
	for _, toolName := range []string{"coding_knowledge_search", "knowledge_search", "knowledge_image_search"} {
		t.Run(toolName, func(t *testing.T) {
			result := cb.ExecuteToolStructured(toolName, `{"query":"runtime evidence"}`)
			if result.Outcome != agent.ToolExecutionOutcomeOK {
				t.Fatalf("knowledge retrieval outage must be advisory, outcome=%q result=%q", result.Outcome, result.Result)
			}
			if !strings.Contains(result.Result, "知识库当前不可用") {
				t.Fatalf("expected degraded knowledge guidance, got %q", result.Result)
			}
		})
	}
}

func TestCodingSubAgentGeneralKnowledgeSearchDoesNotIncludeImageMarker(t *testing.T) {
	dataDir := t.TempDir()
	assets, err := knowledge.NewImageAssetManager(dataDir)
	if err != nil {
		t.Fatalf("NewImageAssetManager: %v", err)
	}
	if _, err := assets.SaveImageFromBytes("image-source", onePixelPNGForKnowledgeImageToolTest(), ".png"); err != nil {
		t.Fatalf("SaveImageFromBytes: %v", err)
	}
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetDesktopOwnerStamp(desktopUserID)
	store.SetImageAssetManager(assets)
	ctx := context.Background()
	if err := store.SaveSource(ctx, knowledge.Source{ID: "image-source", Kind: knowledge.SourceKindImage, URI: "file://diagram.png", Title: "Gateway", Status: knowledge.StatusParsed}); err != nil {
		t.Fatalf("SaveSource: %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{ID: "image-node", SourceID: "image-source", Type: knowledge.NodeTypeImage, Title: "Gateway diagram", Text: "production gateway architecture diagram", Metadata: map[string]string{knowledge.MetaImageAssetID: "image-source"}}); err != nil {
		t.Fatalf("SaveDocumentNode: %v", err)
	}
	if err := store.SaveSource(ctx, knowledge.Source{ID: "other-image-source", Kind: knowledge.SourceKindImage, URI: "file://other-diagram.png", Title: "Other gateway", Status: knowledge.StatusParsed}); err != nil {
		t.Fatalf("SaveSource(other): %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{ID: "other-image-node", SourceID: "other-image-source", Type: knowledge.NodeTypeImage, Title: "Other gateway diagram", Text: "production gateway architecture diagram"}); err != nil {
		t.Fatalf("SaveDocumentNode(other): %v", err)
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: store}}
	general := cb.executeKnowledgeSearch(`{"query":"gateway architecture"}`)
	if general.Outcome != codingToolOutcomeSuccess || !strings.Contains(general.Text, "production gateway architecture diagram") {
		t.Fatalf("general knowledge search = %#v, want image text evidence", general)
	}
	if strings.Contains(general.Text, "[KB_IMAGE:") || strings.Contains(general.Text, "data:image/jpeg;base64,") || strings.Contains(general.Text, dataDir) {
		t.Fatalf("general knowledge search leaked display media or asset path: %q", general.Text)
	}

	images := cb.executeKnowledgeImageSearch(`{"query":"gateway architecture","source_ids":["image-source"]}`)
	if images.Outcome != codingToolOutcomeSuccess || !strings.Contains(images.Text, "[KB_IMAGE:image-source|") {
		t.Fatalf("dedicated image search = %#v, want safe display marker", images)
	}
	if strings.Contains(images.Text, dataDir) {
		t.Fatalf("dedicated image search leaked local asset path: %q", images.Text)
	}
	if strings.Contains(images.Text, "Other gateway diagram") {
		t.Fatalf("dedicated image search ignored source filter: %q", images.Text)
	}
}

// TestCodingSubAgentKnowledgeSearchReadsWholeDesktopLibrary pins the
// whole-library read: a source a normal chat saved without a project
// (personal scope) and a source stored under a different project are both
// reachable, while the active project path only affects ranking.
func TestCodingSubAgentKnowledgeSearchReadsWholeDesktopLibrary(t *testing.T) {
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetDesktopOwnerStamp(desktopUserID)
	ctx := context.Background()
	if err := store.SaveSource(ctx, knowledge.Source{ID: "personal-note", Kind: knowledge.SourceKindConversation, URI: "knowledge://conversation/personal-note", Title: "zephyr note", Status: knowledge.StatusParsed}); err != nil {
		t.Fatalf("SaveSource(personal): %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{ID: "personal-node", SourceID: "personal-note", Title: "zephyr note", Text: "zephyr endpoint config 9842 personal scope"}); err != nil {
		t.Fatalf("SaveDocumentNode(personal): %v", err)
	}
	if err := store.SaveSource(ctx, knowledge.Source{ID: "other-project-note", Kind: knowledge.SourceKindConversation, URI: "knowledge://conversation/other-project-note", Title: "zephyr other", ProjectPath: "D:/other/project", Status: knowledge.StatusParsed}); err != nil {
		t.Fatalf("SaveSource(other project): %v", err)
	}
	if err := store.SaveDocumentNode(ctx, knowledge.DocumentNode{ID: "other-project-node", SourceID: "other-project-note", Title: "zephyr other", Text: "zephyr schema note stored under another project"}); err != nil {
		t.Fatalf("SaveDocumentNode(other project): %v", err)
	}

	local := &codingSubAgentCallbacks{subagent: &CodingSubAgent{generalKB: store, projectPath: "D:/workprj/aicoder"}}
	res := local.executeKnowledgeSearch(`{"query":"zephyr"}`)
	if res.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("local knowledge search outcome=%v text=%q", res.Outcome, res.Text)
	}
	for _, want := range []string{"zephyr endpoint config 9842", "zephyr schema note"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("local knowledge search missed %q: %q", want, res.Text)
		}
	}

	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{generalKB: store, projectDir: "D:/workprj/aicoder"}}
	remoteText := remote.executeRemoteKnowledgeSearch(`{"query":"zephyr"}`)
	for _, want := range []string{"zephyr endpoint config 9842", "zephyr schema note"} {
		if !strings.Contains(remoteText, want) {
			t.Fatalf("remote knowledge search missed %q: %q", want, remoteText)
		}
	}

	// A non-desktop session keeps the project pin: the desktop owner's
	// personal-scope and cross-project entries must stay invisible to it.
	groupLocal := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		generalKB:         store,
		projectPath:       "D:/workprj/aicoder",
		permissionOwnerID: "lansenger-group:g1",
	}}
	if text := groupLocal.executeKnowledgeSearch(`{"query":"zephyr"}`).Text; strings.Contains(text, "zephyr endpoint config") || strings.Contains(text, "zephyr schema note") {
		t.Fatalf("group session leaked desktop knowledge: %q", text)
	}
	groupRemote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		generalKB:         store,
		projectDir:        "D:/workprj/aicoder",
		permissionOwnerID: "lansenger-group:g1",
	}}
	if text := groupRemote.executeRemoteKnowledgeSearch(`{"query":"zephyr"}`); strings.Contains(text, "zephyr endpoint config") || strings.Contains(text, "zephyr schema note") {
		t.Fatalf("remote group session leaked desktop knowledge: %q", text)
	}
}

// TestCodingSubAgentInquirySurfaceKeepsKnowledgeAndMemoryTools pins the
// ordering contract that knowledge and memory tool definitions are appended
// before the posture filters. A read-only inquiry turn is exactly where a
// stored fact is needed, so the read-only filters must still see them.
func TestCodingSubAgentInquirySurfaceKeepsKnowledgeAndMemoryTools(t *testing.T) {
	dir := t.TempDir()
	codingKB, err := knowledge.NewCodingKnowledgeStore(filepath.Join(dir, "coding.db"))
	if err != nil {
		t.Fatalf("NewCodingKnowledgeStore: %v", err)
	}
	t.Cleanup(func() { _ = codingKB.Close() })
	generalKB, err := knowledge.NewSQLiteStore(filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = generalKB.Close() })
	memStore, err := corememory.NewStoreWithMode(filepath.Join(dir, "memory"), corememory.StoreModeJSON)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	t.Cleanup(memStore.Stop)

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			projectPath: t.TempDir(),
			codingKB:    codingKB,
			generalKB:   generalKB,
			memoryStore: memStore,
		},
		task: &TaskItem{Index: 1, Title: "What does zephyr return", Description: "read-only inquiry", RequestKind: codingRequestInquiry},
	}
	wantTools := []string{"coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search"}
	names := codingSubAgentToolDefinitionNamesForTest(cb.BuildTools("what does zephyr return"))
	for _, want := range wantTools {
		if !containsStringForTest(names, want) {
			t.Fatalf("inquiry BuildTools dropped %q; got %#v", want, names)
		}
	}

	// Remote surface parity: a read-only remote inquiry filters through
	// filterRemoteCodingInquiryTools and must keep the same search family.
	rcb := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{
			projectDir:      t.TempDir(),
			codingKB:        codingKB,
			generalKB:       generalKB,
			memoryStore:     memStore,
			readOnlyInquiry: true,
		},
		task: "what does zephyr return",
	}
	rnames := codingSubAgentToolDefinitionNamesForTest(rcb.BuildTools("what does zephyr return"))
	for _, want := range wantTools {
		if !containsStringForTest(rnames, want) {
			t.Fatalf("remote inquiry BuildTools dropped %q; got %#v", want, rnames)
		}
	}
}

// TestCodingSubAgentMemorySearchReadsSharedDesktopMemory pins the read-only
// memory surface: memories saved by ordinary desktop conversations are
// reachable from both the local and remote coding agents through
// memory_search, which is the only action the surface can ever issue.
func TestCodingSubAgentMemorySearchReadsSharedDesktopMemory(t *testing.T) {
	store, err := corememory.NewStoreWithMode(t.TempDir(), corememory.StoreModeJSON)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	t.Cleanup(store.Stop)
	if err := store.Save(corememory.Entry{
		Content:  "zephyr api endpoint 9842 was recorded by an ordinary chat",
		Category: corememory.CategoryUserFact,
		OwnerID:  desktopUserID,
	}); err != nil {
		t.Fatalf("memory.Save: %v", err)
	}

	local := &codingSubAgentCallbacks{subagent: &CodingSubAgent{memoryStore: store, projectPath: "D:/workprj/aicoder"}}
	res := local.executeMemorySearch(`{"query":"zephyr"}`)
	if res.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("local memory search outcome=%v text=%q", res.Outcome, res.Text)
	}
	if !strings.Contains(res.Text, "zephyr api endpoint 9842") {
		t.Fatalf("local memory search missed saved memory: %q", res.Text)
	}

	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{memoryStore: store, projectDir: "D:/workprj/aicoder"}}
	remoteText := remote.executeRemoteMemorySearch(`{"query":"zephyr"}`)
	if !strings.Contains(remoteText, "zephyr api endpoint 9842") {
		t.Fatalf("remote memory search missed saved memory: %q", remoteText)
	}
}

// TestCodingMemoryOwnerResolution pins the memory-owner mapping: desktop-owned
// sessions (main chat, project tabs, background task children) share the
// desktop identity so a coding task can reuse the owner's saved facts, while
// isolated personas and external sessions keep their own namespace.
func TestCodingMemoryOwnerResolution(t *testing.T) {
	for _, tc := range []struct {
		userID string
		owner  string
		strict bool
	}{
		{"", desktopUserID, false},
		{desktopUserID, desktopUserID, false},
		{"desktop-user:D:/workprj/aicoder", desktopUserID, false},
		{"desktop-user:task:abc123", desktopUserID, false},
		{"lansenger-group:g1", "lansenger-group:g1", true},
		{"weixin_local:user42", "weixin_local:user42", false},
	} {
		owner, strict := codingMemoryOwner(tc.userID)
		if owner != tc.owner || strict != tc.strict {
			t.Fatalf("codingMemoryOwner(%q) = (%q,%v), want (%q,%v)", tc.userID, owner, strict, tc.owner, tc.strict)
		}
	}
	if isACPAssistantSessionUserID("acp:s1") {
		if owner, strict := codingMemoryOwner("acp:s1"); owner != "acp:s1" || !strict {
			t.Fatalf("acp session must keep its own strict owner, got (%q,%v)", owner, strict)
		}
	}
}

// TestCodingSubAgentMemorySearchIsolatesNonDesktopOwner pins the leak guard:
// a coding agent running for a group-chat session must not recall entries
// saved by the desktop owner, while a project-tab agent (same human) still
// shares the desktop namespace.
func TestCodingSubAgentMemorySearchIsolatesNonDesktopOwner(t *testing.T) {
	store, err := corememory.NewStoreWithMode(t.TempDir(), corememory.StoreModeJSON)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	t.Cleanup(store.Stop)
	if err := store.Save(corememory.Entry{
		Content:  "zephyr api endpoint 9842 was recorded by an ordinary chat",
		Category: corememory.CategoryUserFact,
		OwnerID:  desktopUserID,
	}); err != nil {
		t.Fatalf("memory.Save: %v", err)
	}

	group := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		memoryStore:       store,
		permissionOwnerID: "lansenger-group:g1",
	}}
	if text := group.executeMemorySearch(`{"query":"zephyr"}`).Text; strings.Contains(text, "zephyr api endpoint 9842") {
		t.Fatalf("group session leaked desktop memory: %q", text)
	}

	tab := &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		memoryStore:       store,
		projectPath:       "D:/workprj/aicoder",
		permissionOwnerID: "desktop-user:D:/workprj/aicoder",
	}}
	if text := tab.executeMemorySearch(`{"query":"zephyr"}`).Text; !strings.Contains(text, "zephyr api endpoint 9842") {
		t.Fatalf("project-tab session lost desktop memory sharing: %q", text)
	}

	remoteGroup := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		memoryStore:       store,
		permissionOwnerID: "lansenger-group:g1",
	}}
	if text := remoteGroup.executeRemoteMemorySearch(`{"query":"zephyr"}`); strings.Contains(text, "zephyr api endpoint 9842") {
		t.Fatalf("remote group session leaked desktop memory: %q", text)
	}
}

// TestCodingSubAgentPromptInjectsRecalledMemory pins the task-start
// auto-recall: when the memory store holds a task-relevant entry, both the
// local and remote knowledge prompt builders inject the 长期记忆参考资料
// section through the same HandleTool recall path memory_search uses.
func TestCodingSubAgentPromptInjectsRecalledMemory(t *testing.T) {
	store, err := corememory.NewStoreWithMode(t.TempDir(), corememory.StoreModeJSON)
	if err != nil {
		t.Fatalf("NewStoreWithMode: %v", err)
	}
	t.Cleanup(store.Stop)
	if err := store.Save(corememory.Entry{
		Content:  "zephyr api endpoint 9842 was recorded by an ordinary chat",
		Category: corememory.CategoryUserFact,
		OwnerID:  desktopUserID,
	}); err != nil {
		t.Fatalf("memory.Save: %v", err)
	}

	local := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{memoryStore: store, projectPath: "D:/workprj/aicoder"},
		task:     &TaskItem{Index: 1, Title: "verify zephyr endpoint behavior"},
	}
	section := local.buildKnowledgePromptSections()
	if !strings.Contains(section, "长期记忆参考资料") || !strings.Contains(section, "zephyr api endpoint 9842") {
		t.Fatalf("local prompt sections missed recalled memory: %q", section)
	}

	remote := &remoteCodingCallbacks{
		agent: &RemoteCodingSubAgent{memoryStore: store, projectDir: "D:/workprj/aicoder"},
		task:  "verify zephyr endpoint behavior",
	}
	rsection := remote.buildRemoteKnowledgePromptSections()
	if !strings.Contains(rsection, "长期记忆参考资料") || !strings.Contains(rsection, "zephyr api endpoint 9842") {
		t.Fatalf("remote prompt sections missed recalled memory: %q", rsection)
	}

	// Hard guards: no store and no query both produce no section. (The recall
	// engine itself decides what counts as relevant — a soft-ranked engine may
	// still return a store's closest entries for a weak query, exactly as
	// memory_search would, so relevance thresholds are not pinned here.)
	if got := codingMemoryPromptSection(nil, "zephyr", "D:/workprj/aicoder", desktopUserID); got != "" {
		t.Fatalf("nil store should not inject memory section: %q", got)
	}
	if got := codingMemoryPromptSection(store, "", "D:/workprj/aicoder", desktopUserID); got != "" {
		t.Fatalf("empty query should not inject memory section: %q", got)
	}
	// A non-desktop owner must not inject the desktop owner's memories.
	if got := codingMemoryPromptSection(store, "zephyr", "D:/workprj/aicoder", "lansenger-group:g1"); strings.Contains(got, "zephyr api endpoint 9842") {
		t.Fatalf("group session prompt leaked desktop memory: %q", got)
	}
}

// TestCodingSubAgentMemorySearchToolDefinitionIsReadOnly pins the model-visible
// schema: query is the only input, so no argument can widen scope or reach a
// write action.
func TestCodingSubAgentMemorySearchToolDefinitionIsReadOnly(t *testing.T) {
	definition := memorySearchToolDef()
	function, _ := definition["function"].(map[string]interface{})
	parameters, _ := function["parameters"].(map[string]interface{})
	properties, _ := parameters["properties"].(map[string]interface{})
	if _, ok := properties["query"]; !ok {
		t.Fatalf("memory_search definition missing query: %v", properties)
	}
	for _, forbidden := range []string{"action", "content", "id", "project_path", "owner_id", "session_key"} {
		if _, ok := properties[forbidden]; ok {
			t.Fatalf("memory_search must not expose %q", forbidden)
		}
	}
	if got, _ := properties["limit"]; got != nil {
		t.Fatalf("memory_search surface must stay minimal, got limit=%v", got)
	}
}

func TestCodingKnowledgeImageSearchDefinitionExposesOnlyNarrowingFilters(t *testing.T) {
	definition := knowledgeImageSearchToolDef()
	function, _ := definition["function"].(map[string]interface{})
	parameters, _ := function["parameters"].(map[string]interface{})
	properties, _ := parameters["properties"].(map[string]interface{})
	for _, key := range []string{"query", "topic_hint", "context_terms", "source_kinds", "source_ids", "ids", "labels", "domain", "include_disabled", "limit"} {
		if _, ok := properties[key]; !ok {
			t.Fatalf("knowledge_image_search definition missing %q", key)
		}
	}
	for _, forbidden := range []string{"project_path", "search_scope"} {
		if _, ok := properties[forbidden]; ok {
			t.Fatalf("knowledge_image_search must not expose a project-scope override %q", forbidden)
		}
	}
}

func onePixelPNGForKnowledgeImageToolTest() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

func TestRemoteCodingToolOutcomeDetectsCommonFailureText(t *testing.T) {
	failures := []string{
		"错误: 需要 path 参数",
		"写入失败: disk full",
		"参数解析失败: invalid character",
		"error: permission denied",
		"Traceback (most recent call last):",
		"panic: runtime error",
		"exit status 1",
		"command exited with code 2",
		"process exited with code 137",
		"exit=1 accuracy=0.0",
		"ls: cannot access 'missing': No such file or directory",
		"bash: pytest: command not found",
		"ERROR: file not found: /repo/missing.py",
		"remote coding subagent: handler unavailable",
		"unknown tool: ssh_delete_all",
		"[failed] task task-123\nstatus: failed\nexit_code: 1\n--- latest log ---\npytest failed",
		"task task-123\nstatus: completed\nexit_code: 2\n--- latest log ---\ncommand failed",
		"task task-123\nstatus: killed\nexit_code: unknown",
		"EXIT: 1\ntraining failed",
		`{"status":"failed","exit_code":1}`,
		`{"state": "cancelled", "returncode": null}`,
		"exit code: 137\nkilled by oom",
		"return_code = 2\npytest failed",
		"[maclaw] 命令执行超时，已发送 Ctrl+C 中断",
		"SSH 会话 ssh_x 连续 3 次执行无响应，shell 可能被挂起的进程锁住。",
		"invalid localization evidence: missing required fields: causal_path, reproduction",
		"bug-fix edit blocked: submit report_localization with root-cause evidence before modifying remote code: missing localization evidence",
		"bug-fix write blocked: use ssh_read_file/code_navigation to determine whether the target exists, then submit report_localization before editing existing code",
		"control_plane_stale: todo_write expected revision=9 version=7; current revision=10 version=10",
	}
	for _, result := range failures {
		if got := remoteCodingToolOutcome(result); got != "failed" {
			t.Fatalf("remoteCodingToolOutcome(%q) = %q, want failed", result, got)
		}
	}

	successes := []string{
		"",
		"OK: replaced 1 occurrence",
		"已写入 /tmp/file.py (42 bytes, created=false，覆盖了已有文件)",
		"0 errors and 0 warnings",
		"[completed] task task-123\nstatus: completed\nexit_code: 0\n--- latest log ---\n1 passed",
		"EXIT: 0\nall checks passed",
		`{"status":"completed","exit_code":0}`,
		"returncode = 0\nall checks passed",
		"state: running\nexit_code: unknown",
		"command exited with code 0\nall checks passed",
		"exit status 0\nall checks passed",
		"exit=0 accuracy=91.5",
		// Successful grep of error logs: body contains error/panic/失败 but EXIT: 0 wins
		"[ssh_root@host:22_1] 状态: running\n$ grep -i error /var/log/app.log\n2026/06/07 error: connection reset\npanic: nil pointer\nworkflow 失败: timeout\nEXIT: 0\nroot@host:~# ",
		// Bare "失败" in application log without structural phrase should not trip
		"status ok\nprocessed 12 items\nnote: 上次失败已恢复\nall good",
	}
	for _, result := range successes {
		if got := remoteCodingToolOutcome(result); got != "success" {
			t.Fatalf("remoteCodingToolOutcome(%q) = %q, want success", result, got)
		}
	}

	// EXIT marker is authoritative over log-body keywords
	if got := remoteCodingToolOutcome("error: something in log\npanic: fake\nEXIT: 0"); got != "success" {
		t.Fatalf("EXIT: 0 should override log keywords, got %q", got)
	}
	if got := remoteCodingToolOutcome("all green\nEXIT: 2"); got != "failed" {
		t.Fatalf("EXIT: 2 should force failed, got %q", got)
	}
}

func TestRemoteCodingCallbacksNilSafeToolSurfaceAndExecution(t *testing.T) {
	var cb *remoteCodingCallbacks
	if tools := cb.BuildTools("diagnose"); len(tools) == 0 {
		t.Fatal("nil callback should expose the base remote tool surface")
	}
	if got := cb.ExecuteTool("ssh_list_dir", "{not valid json}"); !strings.Contains(got, "agent unavailable") && !strings.Contains(got, "static_surface_unavailable") {
		t.Fatalf("nil callback execution = %q, want a safe refusal", got)
	}
}

func TestRemoteCodingToolOutcomeClassifiesGuardrailBlocks(t *testing.T) {
	for _, result := range []string{
		"\u62d2\u7edd\u6267\u884c\u9ad8\u98ce\u9669\u547d\u4ee4: rm -rf build",
		"refusing remote directory access outside the project: /srv/other",
		"refusing to modify remote path outside the project: /srv/other",
		"refusing to read remote path outside the project: /srv/other",
	} {
		if got := remoteCodingToolOutcome(result); got != "blocked" {
			t.Fatalf("remoteCodingToolOutcome(%q) = %q, want blocked", result, got)
		}
	}
	if got := remoteCodingToolOutcome("ninja: build stopped: subcommand failed"); got != "failed" {
		t.Fatalf("real command failure should remain failed, got %q", got)
	}
}
func TestRemoteCodingSubAgentToolFinishedEventUsesFailureOutcomeClassifier(t *testing.T) {
	var progress []string
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		onProgress: func(text string) {
			progress = append(progress, text)
		},
	}}

	result := cb.executeRemoteTool("ssh_list_dir", "{}")
	if !strings.Contains(result, "handler unavailable") {
		t.Fatalf("expected handler unavailable result, got %q", result)
	}

	var finished CodingAgentEvent
	found := false
	for _, line := range progress {
		event, ok := parseCodingAgentEventText(line)
		if !ok || event.Event != codingAgentEventKindToolFinished.String() {
			continue
		}
		finished = event
		found = true
	}
	if !found {
		t.Fatalf("expected tool_finished event, progress=%#v", progress)
	}
	if finished.Outcome != "failed" {
		t.Fatalf("tool_finished outcome should use failure classifier, got event=%#v progress=%#v", finished, progress)
	}
	if !strings.Contains(finished.Summary, "handler unavailable") {
		t.Fatalf("failed tool event should include diagnostic summary, got %#v", finished)
	}
}

func TestRemoteCodingSubAgentToolFinishedEventIncludesRedactedBashCommand(t *testing.T) {
	var progress []string
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		onProgress: func(text string) {
			progress = append(progress, text)
		},
	}}

	result := cb.executeRemoteTool("ssh_bash", `{"command":"curl -H \"Authorization: Bearer secret-token\" https://example.test"}`)
	if !strings.Contains(result, "handler unavailable") {
		t.Fatalf("expected handler unavailable result, got %q", result)
	}

	for _, line := range progress {
		event, ok := parseCodingAgentEventText(line)
		if !ok || event.Event != codingAgentEventKindToolFinished.String() {
			continue
		}
		want := `curl -H "Authorization: Bearer [redacted]" https://example.test`
		if event.Command != want {
			t.Fatalf("remote bash command = %q, want %q", event.Command, want)
		}
		return
	}
	t.Fatalf("expected remote tool_finished event, progress=%#v", progress)
}
func TestRemoteCodingToolFailureDiagnosticSeverityClassifier(t *testing.T) {
	if !remoteCodingToolFailureIsDiagnostic("ssh_bash", `{"command":"git diff --stat && git status --short"}`, "fatal: not a git repository", "failed") {
		t.Fatal("remote non-Git diff probe should be marked diagnostic")
	}
	if !remoteCodingToolFailureIsDiagnostic("ssh_bash", `{"command":"g++ --version 2>&1; cmake --version 2>&1"}`, "g++: command not found", "failed") {
		t.Fatal("remote diagnostic probe failure should be marked diagnostic")
	}
	if remoteCodingToolFailureIsDiagnostic("ssh_bash", `{"command":"cmake --build build"}`, "fatal error LNK1120: unresolved externals", "failed") {
		t.Fatal("remote build failure should not be marked diagnostic")
	}
	if remoteCodingToolFailureIsDiagnostic("ssh_bash", `{"command":"g++ --version 2>&1"}`, "permission denied while opening /srv/app/config.yml", "failed") {
		t.Fatal("remote hard failure result should override diagnostic probe command")
	}
	if !remoteCodingToolFailureIsDiagnostic("ssh_read_file", `{"path":"missing.go"}`, "No such file or directory", "failed") {
		t.Fatal("remote exploratory file probe miss should be marked diagnostic")
	}
	if !remoteCodingToolFailureIsDiagnostic("ssh_list_dir", `{"path":"does-not-exist"}`, "ls: cannot access 'does-not-exist': No such file or directory", "failed") {
		t.Fatal("remote exploratory directory probe miss should be marked diagnostic")
	}
	if remoteCodingToolFailureIsDiagnostic("ssh_read_file", `{"path":"main.go"}`, "permission denied while opening /srv/app/main.go", "failed") {
		t.Fatal("remote permission failure on read should not be marked diagnostic")
	}
	if remoteCodingToolFailureIsDiagnostic("ssh_write_file", `{"path":"main.go"}`, "写入失败: disk full", "failed") {
		t.Fatal("remote write failure should not be marked diagnostic")
	}
}

func TestRemoteCodingSubAgentLongCommandClassifierAvoidsShortCommandFalsePositives(t *testing.T) {
	longCommands := []string{
		"python train.py --epochs 10",
		"bash scripts/train_model.sh",
		"nohup python train.py > train.log 2>&1 &",
		"pip install -r requirements.txt",
		"conda install pytorch",
		"apt-get install -y build-essential",
		"git clone https://example.com/repo.git",
		"git pull origin main",
		"wget https://example.com/model.bin",
		"curl -L https://example.com/model.bin -o model.bin",
		"docker build -t app .",
		"make build",
		"make train",
		"cmake --build build",
	}
	for _, command := range longCommands {
		if !isLongRemoteCommand(command) {
			t.Fatalf("isLongRemoteCommand(%q) = false, want true", command)
		}
	}

	shortCommands := []string{
		"",
		"python3 -c \"print('train')\"",
		"python - <<'PY'\nprint('fit')\nPY",
		"python scripts/check_fit.py",
		"python scripts/constraint.py",
		"python scripts/validate_epoch_metrics.py",
		"bash scripts/check_train.sh",
		"bash scripts/run_checks.sh",
		"pytest tests/test_train.py",
		"make test",
		"make check",
		"cmake -S . -B build",
		"go test ./...",
	}
	for _, command := range shortCommands {
		if isLongRemoteCommand(command) {
			t.Fatalf("isLongRemoteCommand(%q) = true, want false", command)
		}
	}
}

func TestRemoteCodingSubAgentRawTextArgumentsPreserveWhitespace(t *testing.T) {
	args := map[string]interface{}{
		"path":    "  src/main.py  ",
		"content": "\n  print('hello')\n",
		"old_str": "  old text\n",
		"new_str": "\nnew text  ",
	}

	if got := remoteArgStr(args, "path"); got != "src/main.py" {
		t.Fatalf("remoteArgStr should trim control/path args, got %q", got)
	}
	content, ok := remoteArgRawStr(args, "content")
	if !ok || content != "\n  print('hello')\n" {
		t.Fatalf("remoteArgRawStr should preserve content whitespace, got ok=%v value=%q", ok, content)
	}
	oldStr, ok := remoteArgRawStr(args, "old_str")
	if !ok || oldStr != "  old text\n" {
		t.Fatalf("remoteArgRawStr should preserve old_str whitespace, got ok=%v value=%q", ok, oldStr)
	}
	newStr, ok := remoteArgRawStr(args, "new_str")
	if !ok || newStr != "\nnew text  " {
		t.Fatalf("remoteArgRawStr should preserve new_str whitespace, got ok=%v value=%q", ok, newStr)
	}

	emptyContent, ok := remoteArgRawStr(map[string]interface{}{"content": ""}, "content")
	if !ok || emptyContent != "" {
		t.Fatalf("empty content should be present and preserved, got ok=%v value=%q", ok, emptyContent)
	}
	if _, ok := remoteArgRawStr(map[string]interface{}{}, "content"); ok {
		t.Fatalf("missing content should not be reported as present")
	}
}

func TestRemoteCodingSubAgentEditFileRequiresExplicitNewStringButAllowsEmptyReplacement(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{projectDir: "/repo"}}

	missingNew := cb.sshEditFile(map[string]interface{}{
		"path":    "main.py",
		"old_str": "old",
	})
	if !strings.Contains(missingNew, "new_str") {
		t.Fatalf("missing new_str should be rejected before execution, got %q", missingNew)
	}

	result := cb.sshEditFile(map[string]interface{}{
		"path":    "main.py",
		"old_str": "old",
		"new_str": "",
	})
	if !strings.Contains(result, "handler unavailable") {
		t.Fatalf("empty new_str should pass validation and reach execution, got %q", result)
	}
}

func TestRemoteCodingSubAgentPythonCommandsEncodePaths(t *testing.T) {
	path := "/repo/src/O'Reilly $HOME/main.py"
	pathB64 := base64.StdEncoding.EncodeToString([]byte(path))

	writeCmd := remoteWriteFilePythonCommand(path, "print('hello')\n")
	writeScript := decodeRemotePythonCommandForTest(t, writeCmd)
	if !strings.Contains(writeScript, pathB64) {
		t.Fatalf("write command should contain base64 path %q, got %q", pathB64, writeScript)
	}
	if strings.Contains(writeScript, path) || strings.Contains(writeScript, "pathlib.Path('/repo") {
		t.Fatalf("write command should not embed raw path in Python string, got %q", writeScript)
	}
	if strings.Contains(writeScript, "\n\timport ") || strings.Contains(writeScript, "\n\tp =") {
		t.Fatalf("write command should not embed Go indentation into Python source, got %q", writeScript)
	}
	if !strings.Contains(writeScript, "base64.b64decode") {
		t.Fatalf("write command should decode path/content via base64, got %q", writeScript)
	}
	if !strings.Contains(writeScript, "created = not p.exists()") || !strings.Contains(writeScript, "created=") {
		t.Fatalf("write command should report whether it created or overwrote the file, got %q", writeScript)
	}

	largeCmd := remoteWriteFileLargeDecodeCommand(path, "/tmp/maclaw_write_123")
	largeScript := decodeRemotePythonCommandForTest(t, strings.Split(largeCmd, " && rm -f ")[0])
	if !strings.Contains(largeScript, pathB64) {
		t.Fatalf("large-write decode command should contain base64 path %q, got %q", pathB64, largeScript)
	}
	if strings.Contains(largeCmd, path) || strings.Contains(largeCmd, "pathlib.Path('/repo") {
		t.Fatalf("large-write decode command should not embed raw path in Python string, got %q", largeCmd)
	}
	if strings.Contains(largeCmd, "\n\timport ") || strings.Contains(largeCmd, "\n\tp =") {
		t.Fatalf("large-write decode command should not embed Go indentation into Python source, got %q", largeCmd)
	}
	if !strings.Contains(largeCmd, "rm -f '/tmp/maclaw_write_123'") {
		t.Fatalf("large-write decode command should shell-quote tmp cleanup path, got %q", largeCmd)
	}
	if !strings.Contains(largeScript, "created = not p.exists()") || !strings.Contains(largeScript, "created=") {
		t.Fatalf("large-write command should report whether it created or overwrote the file, got %q", largeScript)
	}

	chunkCmd := remoteWriteFileLargeChunkCommand("/tmp/maclaw write '123'", "YWJjZA==", false)
	for _, want := range []string{"printf %s 'YWJjZA==' > '/tmp/maclaw write '\\''123'\\'''", "printf %s"} {
		if !strings.Contains(chunkCmd, want) {
			t.Fatalf("large-write chunk command should contain %q, got %q", want, chunkCmd)
		}
	}
	if strings.Contains(chunkCmd, "echo -n") {
		t.Fatalf("large-write chunk command should use printf instead of echo -n, got %q", chunkCmd)
	}
	appendChunkCmd := remoteWriteFileLargeChunkCommand("/tmp/maclaw_write_123", "ZWY=", true)
	if !strings.Contains(appendChunkCmd, " >> '/tmp/maclaw_write_123'") {
		t.Fatalf("append chunk command should append to quoted tmp path, got %q", appendChunkCmd)
	}

	editCmd := remoteEditFilePythonCommand(path, "  old\n", "")
	editScript := decodeRemotePythonCommandForTest(t, editCmd)
	if !strings.Contains(editScript, pathB64) {
		t.Fatalf("edit command should contain base64 path %q, got %q", pathB64, editScript)
	}
	if strings.Contains(editScript, path) || strings.Contains(editScript, "pathlib.Path('/repo") {
		t.Fatalf("edit command should not embed raw path in Python string, got %q", editScript)
	}
	if strings.Contains(editScript, "\n\timport ") || strings.Contains(editScript, "\n\tif ") {
		t.Fatalf("edit command should not embed Go indentation into Python source, got %q", editScript)
	}
	if !strings.Contains(editScript, base64.StdEncoding.EncodeToString([]byte("  old\n"))) ||
		!strings.Contains(editScript, base64.StdEncoding.EncodeToString([]byte(""))) {
		t.Fatalf("edit command should base64 encode old/new strings, got %q", editScript)
	}
}

func TestCompactRemoteCodingResultTailPreservesFailureDetail(t *testing.T) {
	result := "very long echoed command " + strings.Repeat("x", 80) + " SyntaxError: invalid syntax near indentation"
	got := compactRemoteCodingResultTail(result, 48)
	if !strings.HasPrefix(got, "...") || !strings.Contains(got, "SyntaxError: invalid syntax near indentation") {
		t.Fatalf("remote result tail should retain the actionable failure detail, got %q", got)
	}
}

func TestRemoteCodingSubAgentReadFileRangeCommandAndArgs(t *testing.T) {
	path := "/repo/src/O'Reilly $HOME/main.py"
	pathB64 := base64.StdEncoding.EncodeToString([]byte(path))
	cmd := remoteReadFileRangePythonCommand(path, 25, 40)
	decodedScript := decodeRemotePythonCommandForTest(t, cmd)
	if !strings.Contains(decodedScript, pathB64) {
		t.Fatalf("read range command should contain base64 path %q, got %q", pathB64, decodedScript)
	}
	if strings.Contains(cmd, path) || strings.Contains(cmd, "pathlib.Path('/repo") {
		t.Fatalf("read range command should not embed raw path in Python string, got %q", cmd)
	}
	for _, want := range []string{"start = 25", "limit = 40", "with p.open", "errors=", "for lineno, line in enumerate(f, start=1)", "shown >= limit", "remote read_file EOF", "remote read_file truncated", "offset=%d"} {
		if !strings.Contains(decodedScript, want) {
			t.Fatalf("read range command should contain %q, got %q", want, decodedScript)
		}
	}
	if strings.Contains(decodedScript, "read_text(encoding='utf-8').splitlines") || strings.Contains(decodedScript, "lines[begin:end]") {
		t.Fatalf("read range command should stream line ranges instead of loading the full file, got %q", decodedScript)
	}
	if strings.Contains(decodedScript, "sys.stdout.buffer.write(p.read_bytes())") {
		t.Fatalf("read range command should not dump full binary/non-UTF8 files, got %q", decodedScript)
	}
	if strings.Contains(decodedScript, "%!d(MISSING)") {
		t.Fatalf("read range command should preserve Python percent-format placeholders, got %q", decodedScript)
	}
	if strings.Contains(decodedScript, "\n\timport ") || strings.Contains(decodedScript, "\n\tfor ") || strings.Contains(decodedScript, "\n\tif ") {
		t.Fatalf("read range command should not embed Go indentation into Python source, got %q", decodedScript)
	}
	if !strings.Contains(decodedScript, "remote read_file binary/non-UTF8") || !strings.Contains(decodedScript, "text line range unavailable") {
		t.Fatalf("read range command should report bounded binary/non-UTF8 diagnostics, got %q", decodedScript)
	}

	cmd = remoteReadFileRangePythonCommand(path, 0, 0)
	decodedScript = decodeRemotePythonCommandForTest(t, cmd)
	if !strings.Contains(decodedScript, "start = 1") || !strings.Contains(decodedScript, "limit = 200") {
		t.Fatalf("read range command should default to offset=1 limit=200, got %q", cmd)
	}

	args := map[string]interface{}{
		"startLine": "7",
		"lines":     float64(9999),
	}
	if got := remoteArgInt(args, 0, 0, 1000000, "offset", "start_line", "start", "startLine"); got != 7 {
		t.Fatalf("remoteArgInt should read string alias startLine, got %d", got)
	}
	if got := remoteArgInt(args, 0, 0, 2000, "limit", "lines", "num_lines", "line_count"); got != 2000 {
		t.Fatalf("remoteArgInt should clamp max value, got %d", got)
	}
	if got := remoteArgInt(map[string]interface{}{"offset": -5}, 10, 0, 2000, "offset"); got != 0 {
		t.Fatalf("remoteArgInt should clamp min value, got %d", got)
	}
}

func TestRemoteEditFilePythonMatchesCRLFPassage(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "win.go")
	if err := os.WriteFile(path, []byte("func run() {\r\n\tpm.Run()\r\n}\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := decodeRemotePythonCommandForTest(t, remoteEditFilePythonCommand(
		path,
		"func run() {\n\tpm.Run()\n}",
		"func run() {\n\tpr, err := pm.Run()\n}",
	))
	out, err := exec.Command(python, "-c", script).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK: replaced 1 occurrence") {
		t.Fatalf("python edit err=%v out=%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "func run() {\r\n\tpr, err := pm.Run()\r\n}\r\n"
	if string(data) != want {
		t.Fatalf("file=%q", data)
	}
}

func TestRemoteEditFilePythonReplacesALineWithoutABreak(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(path, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := decodeRemotePythonCommandForTest(t, remoteEditFilePythonCommand(path, "hello", "hi"))
	out, err := exec.Command(python, "-c", script).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK: replaced 1 occurrence") {
		t.Fatalf("python edit err=%v out=%s", err, out)
	}
	if added, removed, ok := remoteDiffStatFromCommandResult(string(out)); !ok || added != 1 || removed != 1 {
		t.Fatalf("one-line replacement diff = +%d -%d presence=%v, out=%s", added, removed, ok, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hi world" {
		t.Fatalf("file=%q", data)
	}
}

func TestRemoteEditFilePythonKeepsAMixedBreak(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "mixed.go")
	if err := os.WriteFile(path, []byte("a\rb\r\nkeep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := decodeRemotePythonCommandForTest(t, remoteEditFilePythonCommand(path, "a\nb", "x\ny"))
	out, err := exec.Command(python, "-c", script).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK: replaced 1 occurrence") {
		t.Fatalf("python edit err=%v out=%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "x\ry\r\nkeep\n" {
		t.Fatalf("file=%q", data)
	}
}

func decodeRemotePythonCommandForTest(t *testing.T, command string) string {
	t.Helper()
	const prefix = "python3 -c \"$(printf '%s' '"
	const suffix = "' | base64 -d)\""
	if !strings.HasPrefix(command, prefix) || !strings.HasSuffix(command, suffix) {
		t.Fatalf("remote Python command must use a base64 single-line transport, got %q", command)
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(command, prefix), suffix)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode remote Python command: %v", err)
	}
	return string(decoded)
}

func TestCodingSubAgentEditLinesAliasesPassExecution(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "main.txt")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: project}}

	readResult := cb.executeToolWithOutcome("read_file", `{"path":"main.txt"}`)
	if readResult.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("read_file before edit_lines outcome=%q result=%s", readResult.Outcome, readResult.Text)
	}
	result := cb.executeToolWithOutcome("edit_lines", `{"file":"main.txt","action":"update","startLine":2,"endLine":3,"content":"TWO"}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("edit_lines aliases should execute successfully, outcome=%q result=%s", result.Outcome, result.Text)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read edited file: %v", err)
	}
	if got := string(data); got != "one\nTWO\n" {
		t.Fatalf("edit_lines aliases produced unexpected content %q", got)
	}
}

func TestCodingSubAgentEditFileAliasesPassArgumentValidation(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	result := cb.executeToolWithOutcome("edit_file", `{"path":"main.go","old_content":"old","new_content":"new"}`)

	if result.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("edit_file aliases should pass argument validation and reach host guard, outcome=%q result=%s", result.Outcome, result.Text)
	}
	if strings.Contains(result.Text, "missing required argument") || strings.Contains(result.Text, "old_string") || strings.Contains(result.Text, "new_string") {
		t.Fatalf("edit_file aliases should not fail required-argument validation, got %q", result.Text)
	}
}

func TestCodingSubAgentManageSkillRunMissingNameUsesStandardArgumentError(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{},
		matchedSkills: []codingSubAgentSkillMatch{
			{Name: "impeccable", Description: "Audit and polish frontend UI"},
		},
	}

	result := cb.executeManageSkill(map[string]interface{}{"action": "run"})
	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("outcome = %s, want failed", result.Outcome)
	}
	if !strings.Contains(result.Text, `missing required argument "name"`) ||
		!strings.Contains(result.Text, `Example valid arguments:`) ||
		!strings.Contains(result.Text, `"args":{"input":"task-specific instructions"}`) {
		t.Fatalf("missing manage_skill name should use standard argument guidance, got %q", result.Text)
	}
}

func TestLegacyDynamicGatewayIsRejectedBeforeModelDispatch(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{},
		matchedSkills: []codingSubAgentSkillMatch{
			{Name: "impeccable", Description: "Audit and polish frontend UI"},
		},
	}

	result := cb.ExecuteToolStructured("manage_skill", `{"action":"run"}`)
	if result.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("outcome = %s, want error", result.Outcome)
	}
	tools := cb.getDynamicToolsRun()
	if len(tools) != 0 {
		t.Fatalf("legacy model gateway must not record a dynamic attempt: %#v", tools)
	}
	if !strings.Contains(result.Result, "catalog_incomplete") {
		t.Fatalf("legacy model gateway should fail closed, got %q", result.Result)
	}
}

func TestCanonicalCodingSubAgentToolNameAcceptsModelCasing(t *testing.T) {
	if got := canonicalCodingSubAgentToolName("glob"); got != "Glob" {
		t.Fatalf("canonical glob = %q, want Glob", got)
	}
	if got := canonicalCodingSubAgentToolName(" read_file "); got != "read_file" {
		t.Fatalf("canonical read_file = %q, want read_file", got)
	}
	if got := canonicalCodingSubAgentToolName("grep_search"); got != "ripgrep" {
		t.Fatalf("canonical grep_search = %q, want ripgrep", got)
	}
	if got := canonicalCodingSubAgentToolName("search_files"); got != "Glob" {
		t.Fatalf("canonical search_files = %q, want Glob", got)
	}
}

func TestCodingSubAgentToolNameListIsStable(t *testing.T) {
	names := codingSubAgentToolNameList()
	if len(names) == 0 {
		t.Fatal("tool name list should not be empty")
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("tool name list should be sorted for stable unknown-tool guidance, got %#v", names)
	}
}

func TestCodingSubAgentToolNameAliasesAvoidUnknownToolFailure(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	result := cb.executeToolWithOutcome("grep_search", `{}`)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("grep_search alias without pattern outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if strings.Contains(result.Text, "unknown tool") {
		t.Fatalf("grep_search alias should reach ripgrep argument validation, got %q", result.Text)
	}
	if !strings.Contains(result.Text, "missing required argument") || !strings.Contains(result.Text, `"pattern"`) {
		t.Fatalf("grep_search alias should produce ripgrep pattern guidance, got %q", result.Text)
	}
}

func TestCodingSubAgentMaxIterationsUsesRuntimeBudget(t *testing.T) {
	loopCtx := NewLoopContext("subagent-budget", 180, nil)
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{loopCtx: loopCtx}}

	if got := cb.GetMaxIterations(); got != 180 {
		t.Fatalf("max iterations = %d, want runtime budget", got)
	}
}

func TestCodingSubAgentMaxIterationsFallsBackToDefaultBudget(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{}}

	got := cb.GetMaxIterations()
	if got != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("max iterations = %d, want per-task cap %d", got, codingSubAgentPerTaskMaxIterations)
	}
}

func TestBuildCodingSubAgentSystemPromptIncludesWindowsShellContract(t *testing.T) {
	if normalizedRemotePlatform() != "windows" {
		t.Skip("Windows shell contract is platform-specific")
	}
	prompt := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 0, Title: "Task"}, "D:\\workprj\\snake", "", "", nil)
	for _, want := range []string{"Windows shell contract", "mkdir -p", "&&", "working_dir", "CMake generators"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q: %s", want, prompt)
		}
	}
}

func TestBuildCodingSubAgentSystemPromptDiagramCueIsOnDemand(t *testing.T) {
	ordinary := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 1, Title: "实现 Player 类"}, `D:\tmp\proj`, "", "", nil)
	if strings.Contains(ordinary, "讲解配图") || strings.Contains(ordinary, "```mermaid") {
		t.Fatal("coding prompt must not carry the drawing rule until the task asks for a diagram")
	}
	asked := buildCodingSubAgentSystemPrompt(&TaskItem{Index: 1, Title: "补登录流程图"}, `D:\tmp\proj`, "请画流程图", "", nil)
	if !strings.Contains(asked, "讲解配图") || !strings.Contains(asked, "```mermaid") {
		t.Fatal("a flowchart task on the desktop markdown surface must teach the mermaid fence")
	}
	operational := buildCodingSubAgentSystemPrompt(&TaskItem{
		Index: 2, Title: "画流程图", RequestKind: codingRequestOperational,
	}, `D:\tmp\proj`, "", "", nil)
	if strings.Contains(operational, "讲解配图") {
		t.Fatal("operational turns must keep their own contract and not be told to draw")
	}
}

func TestBuildCodingSubAgentSystemPromptWorkspaceClearIsNeverOperational(t *testing.T) {
	prompt := buildCodingSubAgentSystemPrompt(&TaskItem{
		Index: 0, Title: "清空当前目录", RequestKind: codingRequestOperational,
	}, `D:\tmp\proj`, "", "", nil)
	if strings.Contains(prompt, "操作执行器") {
		t.Fatal("workspace clear must not use the operational launch/build prompt")
	}
	if !strings.Contains(prompt, "禁止只回复文字拒绝而不调用工具") {
		t.Fatal("implementation prompt must send explicit wipes through the host")
	}
}

func TestBuildCodingSubAgentSystemPromptOperationalHasNoWipeException(t *testing.T) {
	prompt := buildCodingSubAgentSystemPrompt(&TaskItem{
		Index: 0, Title: "run the app", RequestKind: codingRequestOperational,
	}, `D:\tmp\proj`, "", "", nil)
	if !strings.Contains(prompt, "操作执行器") {
		t.Fatal("expected operational prompt")
	}
	if strings.Contains(prompt, "必须调用 bash") || strings.Contains(prompt, "不要改去运行无关的已有程序") {
		t.Fatal("operational prompt must not carry a contradictory wipe exception")
	}
	if !strings.Contains(prompt, "不得清空或改写项目文件") {
		t.Fatal("operational prompt must forbid workspace mutation")
	}
}

func TestBuildSystemPromptFullControlTellsAgentToCallTools(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			handler:       &IMMessageHandler{},
			projectPath:   t.TempDir(),
			scopeApproval: newScopeApprovalState(nil, true),
		},
		task: &TaskItem{Index: 1, Title: "清空当前目录", Description: "清空当前目录"},
	}
	prompt := cb.BuildSystemPrompt("清空当前目录", true)
	// Non-horizon subagents currently run on the uncorrelated static
	// compatibility surface, which is read-only by design — the full-control
	// hint would falsely promise command execution there. The main prompt
	// path that carries the hint is unreachable until the S1-C adapter binds
	// the surface (see usesUncorrelatedStaticCompatibilityModelSurface).
	if !strings.Contains(prompt, "compatibility") {
		t.Fatalf("expected the compatibility-mode prompt, got %.200q", prompt)
	}
	if strings.Contains(prompt, "当前权限：完全控制") {
		t.Fatalf("full-control hint must not appear on the read-only compatibility surface")
	}
}

func TestCodingSubAgentBuildSystemPromptCachesPerTask(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "cache prompt", Description: "first description"},
		reqCtx:   "initial requirement",
	}

	first := cb.BuildSystemPrompt("fix", true)
	if first == "" || cb.cachedSystemPrompt == "" {
		t.Fatalf("BuildSystemPrompt should cache a non-empty prompt")
	}
	cb.reqCtx = "changed requirement after first build"
	cb.prevOutputs = []string{"late output should not rebuild prompt"}
	second := cb.BuildSystemPrompt("different user text", false)
	if second != first {
		t.Fatalf("BuildSystemPrompt should reuse per-task cached prompt")
	}
	if strings.Contains(second, "changed requirement") || strings.Contains(second, "late output") {
		t.Fatalf("cached prompt should not be rebuilt from mutated callback fields: %q", second)
	}
}

func TestCodingSubAgentDynamicSelectionTextIncludesTaskSignals(t *testing.T) {
	if got := codingSubAgentDynamicSelectionText(nil); got != "" {
		t.Fatalf("nil task should produce empty selection text, got %q", got)
	}

	text := codingSubAgentDynamicSelectionText(&TaskItem{
		Title:       "Update dashboard export",
		Description: "Wire the CSV export button to the reporting service.",
		Files:       []string{"hub/web/reporting/export.ts", "hub/web/reporting/export.ts", ""},
		AcceptanceCriteria: []string{
			"CSV export keeps filtered rows",
			"unit tests cover export failure handling",
		},
	})

	for _, want := range []string{
		"Update dashboard export",
		"Wire the CSV export button",
		"hub/web/reporting/export.ts",
		"CSV export keeps filtered rows",
		"unit tests cover export failure handling",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("dynamic selection text missing %q: %q", want, text)
		}
	}
	if strings.Count(text, "hub/web/reporting/export.ts") != 1 {
		t.Fatalf("dynamic selection text should deduplicate files, got %q", text)
	}
}

func TestCodingSubAgentDynamicSelectionTextCapsTaskSignals(t *testing.T) {
	files := make([]string, 0, codingSubAgentTaskFilesMax+2)
	for i := 0; i < codingSubAgentTaskFilesMax+2; i++ {
		files = append(files, fmt.Sprintf("src/feature_%02d_with_extra_detail.go", i))
	}
	criteria := make([]string, 0, codingSubAgentAcceptanceCriteriaMax+3)
	for i := 0; i < codingSubAgentAcceptanceCriteriaMax+3; i++ {
		criteria = append(criteria, fmt.Sprintf("criterion %02d requires focused verification", i))
	}

	text := codingSubAgentDynamicSelectionText(&TaskItem{
		Title:              "Large dynamic task",
		Description:        strings.Repeat("Long description sentence. ", 200),
		Files:              files,
		AcceptanceCriteria: criteria,
	})

	if len([]rune(text)) > codingSubAgentDynamicSelectionTextMaxRunes+len([]rune("…（已截断）")) {
		t.Fatalf("dynamic selection text exceeded cap: %d runes", len([]rune(text)))
	}
	if strings.Contains(text, "src/feature_31_with_extra_detail.go") {
		t.Fatalf("dynamic selection files should be capped, got %q", text)
	}
	if !strings.Contains(text, "还有 2 项未展开") {
		t.Fatalf("dynamic selection files should report remaining count, got %q", text)
	}
	if strings.Contains(text, "criterion 22") {
		t.Fatalf("dynamic selection criteria should be capped, got %q", text)
	}
	if !strings.Contains(text, "还有 3 项未展开") {
		t.Fatalf("dynamic selection criteria should report remaining count, got %q", text)
	}
}
func TestCodingSubAgentDynamicSelectionTextIncludesCappedContextSignals(t *testing.T) {
	var prevOutputs []string
	for i := 0; i < codingSubAgentDynamicSelectionPrevOutputsMax+2; i++ {
		prevOutputs = append(prevOutputs, fmt.Sprintf("Previous output %02d mentions browser MCP screenshot flow", i))
	}
	text := codingSubAgentDynamicSelectionTextWithContext(
		&TaskItem{Title: "Polish status panel"},
		"Requirement context mentions browser screenshot review and MCP automation.",
		"Design context says the status panel needs compact failed-state diagnostics.",
		prevOutputs,
	)

	for _, want := range []string{"browser screenshot review", "MCP automation", "failed-state diagnostics", "Previous output 00"} {
		if !strings.Contains(text, want) {
			t.Fatalf("dynamic selection context text missing %q: %q", want, text)
		}
	}
	if strings.Contains(text, "Previous output 06") {
		t.Fatalf("dynamic selection previous outputs should be capped, got %q", text)
	}
	if !strings.Contains(text, "还有 2 项未展开") {
		t.Fatalf("dynamic selection previous outputs should report remaining count, got %q", text)
	}
}

func TestCodingSubAgentDynamicSelectionLeavesDeliverableOutOfBulletSlots(t *testing.T) {
	var prevOutputs []string
	prevOutputs = append(prevOutputs, codingPreviousTurnResultPrefix+"DELIVERABLE_HEAD "+strings.Repeat("测", codingSubAgentPromptBulletMaxRunes+40)+"DELIVERABLE_TAIL")
	prevOutputs = append(prevOutputs, codingCurrentRequestUnderstandingPrefix+"UNDERSTANDING_HEAD "+strings.Repeat("理", codingSubAgentPromptBulletMaxRunes+20)+"UNDERSTANDING_TAIL")
	prevOutputs = append(prevOutputs, codingPreviousTurnResultPrefix+codingContinuationResumeNote())
	for i := 0; i < codingSubAgentDynamicSelectionPrevOutputsMax; i++ {
		prevOutputs = append(prevOutputs, fmt.Sprintf("Previous output %02d mentions browser MCP screenshot flow", i))
	}
	text := codingSubAgentDynamicSelectionTextWithContext(
		&TaskItem{Title: "Polish status panel"},
		"",
		"",
		prevOutputs,
	)
	for i := 0; i < codingSubAgentDynamicSelectionPrevOutputsMax; i++ {
		want := fmt.Sprintf("Previous output %02d", i)
		if !strings.Contains(text, want) {
			t.Fatalf("deliverable occupied a selection slot, missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "DELIVERABLE_HEAD ") || strings.Contains(text, "UNDERSTANDING_HEAD ") || strings.Contains(text, "The previous round ended") {
		t.Fatalf("selection text must not clip the deliverable, understanding, or host note:\n%s", text)
	}
}

func TestCodingSubAgentDynamicToolSelectionCachesEmptyResults(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "plain Go fix", Description: "rename local variable"},
	}

	// The eager "mark selection attempted" prompt branch is unreachable while
	// non-horizon subagents run on the uncorrelated static compatibility
	// surface (BuildSystemPrompt returns the compatibility prompt before any
	// dynamic selection). The invariant that still matters: an empty dynamic
	// selection must never let the legacy dynamic gateways leak into the
	// model-visible tool list.
	_ = cb.BuildSystemPrompt("fix", true)
	tools := cb.BuildTools("fix")
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if name == "manage_skill" || name == "call_mcp_tool" {
			t.Fatalf("BuildTools should not add dynamic tools for cached empty selection, unexpectedly added %s", name)
		}
	}
}

func TestBuildCodingToolDefinitions_TokenEstimate(t *testing.T) {
	tools := buildCodingToolDefinitionsFallback()

	// Estimate total token cost of tool definitions.
	// The compact tool belt should stay small enough for a clean coding context.
	totalChars := 0
	for _, tool := range tools {
		// Rough estimate: JSON marshal and count chars.
		data, _ := json.Marshal(tool)
		totalChars += len(data)
	}

	// At ~2.5 bytes/token, total should be < 3000 tokens.
	estimatedTokens := totalChars * 10 / 25
	if estimatedTokens > 3000 {
		t.Errorf("tool definitions too large: ~%d tokens (chars=%d), expected <3000", estimatedTokens, totalChars)
	}
	t.Logf("tool definitions: %d chars, ~%d tokens", totalChars, estimatedTokens)
}

func TestTruncateRunesForSubAgent(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		max       int
		wantTrunc bool
	}{
		{"short", "hello", 10, false},
		{"exact", "hello", 5, false},
		{"truncate", "hello world this is a long string", 10, true},
		{"chinese", "这是一段中文测试文本，用于验证截断功能", 10, true},
		{"paragraph_boundary", "第一段\n\n第二段\n\n第三段很长很长", 15, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := truncateRunesForSubAgent(tt.input, tt.max)
			if tt.wantTrunc {
				if !strings.Contains(result, "截断") {
					t.Errorf("expected truncation marker, got: %s", result)
				}
				if len([]rune(result)) > tt.max+20 { // allow some slack for the marker
					t.Errorf("result too long: %d runes", len([]rune(result)))
				}
			} else {
				if result != tt.input {
					t.Errorf("expected no truncation, got: %s", result)
				}
			}
		})
	}
}

func TestBuildCodingToolDefinitionsFromRegistry_NilHandler(t *testing.T) {
	// When handler is nil, should fall back to inline definitions.
	tools := buildCodingToolDefinitionsFromRegistry(nil)
	if len(tools) != 10 {
		t.Fatalf("expected 10 fallback tools, got %d", len(tools))
	}
}

func TestBuildCodingToolDefinitionsFallbackUsesCoreRegistryPlusExtras(t *testing.T) {
	tools := buildCodingToolDefinitionsFallback()
	names := make(map[string]bool)
	descs := make(map[string]string)
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		names[name] = true
		descs[name], _ = fn["description"].(string)
	}
	for _, name := range []string{"Glob", "ripgrep", "bash", "read_file", "write_file", "edit_file", "list_directory", "edit_lines", "git_diff", "ocr_recognize"} {
		if !names[name] {
			t.Fatalf("missing fallback tool %q", name)
		}
	}
	if !strings.Contains(descs["ripgrep"], "递归搜索") {
		t.Fatalf("expected ripgrep description from core registry, got %q", descs["ripgrep"])
	}
	if !strings.Contains(descs["edit_lines"], "按行号") {
		t.Fatalf("expected edit_lines extra definition, got %q", descs["edit_lines"])
	}
}

func TestBuildCodingToolDefinitionsFallbackReturnsDefensiveCopy(t *testing.T) {
	first := buildCodingToolDefinitionsFallback()
	writeFile := codingToolDefinitionForTest(t, first, "write_file")
	params, _ := writeFile["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	content, _ := props["content"].(map[string]interface{})
	content["description"] = "mutated fallback cache"

	second := buildCodingToolDefinitionsFallback()
	writeFile = codingToolDefinitionForTest(t, second, "write_file")
	params, _ = writeFile["parameters"].(map[string]interface{})
	props, _ = params["properties"].(map[string]interface{})
	contentDesc := codingToolPropDescriptionForTest(props["content"])
	if strings.Contains(contentDesc, "mutated fallback cache") {
		t.Fatalf("fallback tool cache should return defensive copies, got description %q", contentDesc)
	}
	if !strings.Contains(contentDesc, "No length limit") {
		t.Fatalf("fallback tool cache lost write_file hint, got description %q", contentDesc)
	}
}

func TestCodingSubAgentToolNames_SingleSource(t *testing.T) {
	// Verify that codingSubAgentToolOrder is the single source of truth:
	// every tool in the fallback definitions must be in the derived map.
	fallback := buildCodingToolDefinitionsFallback()
	for _, tool := range fallback {
		fn, _ := tool["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		if !codingSubAgentToolNames[name] {
			t.Errorf("fallback tool %q not in codingSubAgentToolNames", name)
		}
	}
	// And the map should have exactly as many entries as the fallback.
	if len(codingSubAgentToolNames) != len(fallback) {
		t.Errorf("codingSubAgentToolNames has %d entries, fallback has %d tools; they should match",
			len(codingSubAgentToolNames), len(fallback))
	}
	if len(codingSubAgentToolOrder) != len(codingSubAgentToolNames) {
		t.Errorf("codingSubAgentToolOrder has %d entries, map has %d; they should match",
			len(codingSubAgentToolOrder), len(codingSubAgentToolNames))
	}
}

func TestCodingSubAgentExecuteTaskRejectsNilTask(t *testing.T) {
	result := (&CodingSubAgent{}).ExecuteTask(nil, "", "", nil)
	if result == nil || result.Status != TaskExecFailed || !strings.Contains(result.Error, "nil") {
		t.Fatalf("expected nil task failure, got %#v", result)
	}
}

func TestCodingSubAgentExecuteTaskRejectsNilReceiver(t *testing.T) {
	var sa *CodingSubAgent
	result := sa.ExecuteTask(&TaskItem{Index: 0, Title: "Task A"}, "", "", nil)
	if result == nil || result.Status != TaskExecFailed || !strings.Contains(result.Error, "nil") {
		t.Fatalf("expected nil receiver failure, got %#v", result)
	}
}

func TestCodingSubAgentExecuteToolStopsWhenCancelled(t *testing.T) {
	ctx := NewLoopContext("coding-test", 1, nil)
	ctx.Cancel()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{loopCtx: ctx, projectPath: t.TempDir()},
	}

	result := cb.ExecuteTool("ripgrep", `{"pattern":"package"}`)
	if !strings.Contains(result, "cancelled") {
		t.Fatalf("expected cancelled tool result, got %q", result)
	}
}

func TestCodingSubAgentToolContextCancelDoesNotCancelLoop(t *testing.T) {
	ctx := NewLoopContext("coding-test", 1, nil)
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{loopCtx: ctx, projectPath: t.TempDir()},
	}

	toolCtx, cancel := cb.toolContext()
	cancel()

	if err := toolCtx.Err(); err != context.Canceled {
		t.Fatalf("tool context error = %v, want context.Canceled", err)
	}
	if ctx.IsCancelled() {
		t.Fatalf("tool context cleanup cancelled the parent loop")
	}
}

func TestCodingSubAgentExecuteToolHandlesMissingHostHandler(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
	}

	result := cb.ExecuteTool("read_file", `{"path":"main.go"}`)
	if !strings.Contains(result, "host tool handler is unavailable") {
		t.Fatalf("expected missing handler error, got %q", result)
	}
	violations := cb.getGuardrailViolations()
	if len(violations) != 1 || violations[0].Tool != "read_file" {
		t.Fatalf("expected missing handler guardrail, got %#v", violations)
	}
}

func TestCodingSubAgentExecuteToolEmitsStructuredToolEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 7, Title: "Inspect parser"},
		subagent: &CodingSubAgent{
			projectPath: t.TempDir(),
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	_ = cb.ExecuteTool("read_file", `{"path":"main.go"}`)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, "Coding Agent Event:") ||
		!strings.Contains(joined, `"event":"tool_started"`) ||
		!strings.Contains(joined, `"event":"tool_finished"`) ||
		!strings.Contains(joined, `"phase":"running"`) ||
		!strings.Contains(joined, `"task_id":"T7"`) ||
		!strings.Contains(joined, `"detail":"read_file"`) ||
		!strings.Contains(joined, `"outcome":"blocked"`) ||
		!strings.Contains(joined, `"summary":"coding subagent host tool handler is unavailable"`) ||
		!strings.Contains(joined, `"duration_ms":`) {
		t.Fatalf("expected structured tool progress, got %#v", progress)
	}
}

func TestCodingSubAgentToolFinishedEventRecordsCodegraphBackend(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 7, Title: "Inspect parser"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}
	result := `{"backend":"codegraph","operation":"file_symbols","query":"src/main.cpp","output":"symbols"}`
	tests := []struct {
		name   string
		result string
		want   string
	}{
		{name: "read_file", result: result, want: "codegraph"},
		{name: "code_navigation", result: result, want: "codegraph"},
		{name: "read_file", result: `{"backend":"ripgrep","operation":"explore","output":"matches"}`, want: "read_file"},
		{name: "read_file", result: `{"backend":"codegraph"}`, want: "read_file"},
		{name: "bash", result: result, want: "bash"},
		{name: "code_navigation", result: `{"backend":"remote:auto","operation":"explore","output":"matches"}`, want: "code_navigation"},
	}

	for _, tc := range tests {
		cb.emitToolFinishedEvent(tc.name, `{}`, tc.result, codingToolOutcomeSuccess, 7*time.Millisecond)
	}
	if len(progress) != len(tests) {
		t.Fatalf("expected %d tool events, got %#v", len(tests), progress)
	}
	for i, tc := range tests {
		event, ok := parseCodingAgentEventText(progress[i])
		if !ok || event.Detail != tc.want {
			t.Fatalf("event %d detail = %q, want %q: %#v", i, event.Detail, tc.want, progress[i])
		}
	}
}

func TestCodingSubAgentToolFinishedEventPrefersStderrDiagnostic(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 7, Title: "Inspect parser"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitToolFinishedEvent("bash", "", "ordinary prelude\n[stderr] compiler: missing symbol\ncommand exited with code 2", codingToolOutcomeFailed, 25*time.Millisecond)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"tool_finished"`) ||
		!strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, `"summary":"compiler: missing symbol"`) {
		t.Fatalf("failed tool event should surface stderr diagnostic, got %#v", progress)
	}
}

func TestCodingSubAgentToolFinishedEventIncludesRedactedBashCommand(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 7, Title: "Run blocked command"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitToolFinishedEvent("bash", `{"command":"curl -H \"Authorization: Bearer secret-token\" https://example.test"}`, "blocked by guardrail", codingToolOutcomeBlocked, 25*time.Millisecond)
	cb.emitToolFinishedEvent("read_file", `{"path":"README.md"}`, "blocked by guardrail", codingToolOutcomeBlocked, 25*time.Millisecond)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"command":"curl -H \"Authorization: Bearer [redacted]\" https://example.test"`) {
		t.Fatalf("bash tool event should include redacted command, got %#v", progress)
	}
	if strings.Contains(joined, "secret-token") {
		t.Fatalf("bash tool event should not leak command secrets, got %#v", progress)
	}
	if strings.Contains(progress[len(progress)-1], `"command":`) {
		t.Fatalf("non-bash tool event should not include command, got %q", progress[len(progress)-1])
	}
}
func TestCodingSubAgentToolFinishedEventMarksDiagnosticProbeSeverity(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 7, Title: "Probe compiler"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitToolFinishedEvent("bash", `{"command":"g++ --version 2>&1; cmake --version 2>&1"}`, "PowerShell exception: 无法将“g++”项识别为 cmdlet", codingToolOutcomeFailed, 25*time.Millisecond)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"tool_finished"`) ||
		!strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, `"severity":"diagnostic"`) {
		t.Fatalf("diagnostic probe tool event should carry diagnostic severity, got %#v", progress)
	}

	progress = nil
	cb.emitToolFinishedEvent("bash", `{"command":"cmake --build build"}`, "fatal error LNK1120: unresolved externals", codingToolOutcomeFailed, 25*time.Millisecond)
	if joined := strings.Join(progress, "\n"); strings.Contains(joined, `"severity":"diagnostic"`) {
		t.Fatalf("real build failure should not carry diagnostic severity, got %#v", progress)
	}

	progress = nil
	cb.emitToolFinishedEvent("bash", `{"command":"g++ --version 2>&1"}`, "permission denied while opening /srv/app/config.yml", codingToolOutcomeFailed, 25*time.Millisecond)
	if joined := strings.Join(progress, "\n"); strings.Contains(joined, `"severity":"diagnostic"`) {
		t.Fatalf("hard failure result should override diagnostic probe command, got %#v", progress)
	}

	progress = nil
	cb.emitToolFinishedEvent("bash", `{"command":"g++ --version 2>&1"}`, `FAIL at D:\test\test_hello.cpp:11: CHECK (result == "Hello, World!")`, codingToolOutcomeFailed, 25*time.Millisecond)
	if joined := strings.Join(progress, "\n"); strings.Contains(joined, `"severity":"diagnostic"`) {
		t.Fatalf("test assertion failure should override diagnostic probe command, got %#v", progress)
	}
}

func TestCodingSubAgentToolFinishedEventPrefersLikelyStderrFailure(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 7, Title: "Inspect parser"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitToolFinishedEvent("bash", "", "[stderr] running package github.com/acme/app\n[stderr] src/main.go:12: error: missing symbol\ncommand exited with code 2", codingToolOutcomeFailed, 25*time.Millisecond)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"summary":"src/main.go:12: error: missing symbol"`) || strings.Contains(joined, `"summary":"running package`) {
		t.Fatalf("failed tool event should prefer actionable stderr failure line, got %#v", progress)
	}
}

func TestCodingSubAgentRejectsNonStringToolPathArgument(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "sentinel.txt"), []byte("do not list root"), 0644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	result := cb.executeToolWithOutcome("list_directory", `{"path":123}`)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("non-string path outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, `invalid argument type for "path"`) || !strings.Contains(result.Text, "expected string") {
		t.Fatalf("non-string path should produce a targeted type error, got %q", result.Text)
	}
	if strings.Contains(result.Text, "sentinel.txt") {
		t.Fatalf("non-string path should not silently list the project root, got %q", result.Text)
	}
}

func TestCodingSubAgentRejectsNonStringBashWorkingDir(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	result := cb.executeToolWithOutcome("bash", `{"command":"Write-Output should-not-run","working_dir":123}`)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("non-string working_dir outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, `invalid argument type for "working_dir"`) || !strings.Contains(result.Text, "expected string") {
		t.Fatalf("non-string working_dir should produce a targeted type error, got %q", result.Text)
	}
	if len(cb.getCommandsRun()) != 0 {
		t.Fatalf("bash command with invalid working_dir should not execute or be tracked, got %#v", cb.getCommandsRun())
	}
}
func TestCodingSubAgentRejectsMissingRequiredToolArguments(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}
	cases := []struct {
		name  string
		tool  string
		args  string
		field string
	}{
		{name: "read path", tool: "read_file", args: `{}`, field: "path"},
		{name: "blank read path", tool: "read_file", args: `{"path":"  "}`, field: "path"},
		{name: "bash command", tool: "bash", args: `{}`, field: "command"},
		{name: "blank bash command", tool: "bash", args: `{"command":"  "}`, field: "command"},
		{name: "edit_lines start", tool: "edit_lines", args: `{"path":"main.go","operation":"replace"}`, field: "start_line"},
		{name: "edit_lines replace end", tool: "edit_lines", args: `{"path":"main.go","operation":"replace","start_line":1,"content":"x"}`, field: "end_line"},
		{name: "edit_lines replace content", tool: "edit_lines", args: `{"path":"main.go","operation":"replace","start_line":1,"end_line":1}`, field: "content"},
		{name: "edit_lines insert content", tool: "edit_lines", args: `{"path":"main.go","operation":"insert","start_line":1}`, field: "content"},
		{name: "edit_lines delete end", tool: "edit_lines", args: `{"path":"main.go","operation":"delete","start_line":1}`, field: "end_line"},
		{name: "knowledge query", tool: "knowledge_search", args: `{}`, field: "query"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeCommands := len(cb.getCommandsRun())
			result := cb.executeToolWithOutcome(tc.tool, tc.args)
			if result.Outcome != codingToolOutcomeFailed {
				t.Fatalf("missing %s outcome = %q, want failed; result=%s", tc.field, result.Outcome, result.Text)
			}
			if !strings.Contains(result.Text, "missing required argument") || !strings.Contains(result.Text, fmt.Sprintf("%q", tc.field)) {
				t.Fatalf("missing %s should produce targeted required-argument error, got %q", tc.field, result.Text)
			}
			if len(cb.getCommandsRun()) != beforeCommands {
				t.Fatalf("tool with missing %s should not execute commands, commands=%#v", tc.field, cb.getCommandsRun())
			}
		})
	}

	if result, rejected := rejectInvalidCodingSubAgentToolArgumentTypes("write_file", map[string]interface{}{"path": "out.txt", "content": ""}); rejected {
		t.Fatalf("write_file empty content should be allowed by argument validation, got %#v", result)
	}
	if result, rejected := rejectInvalidCodingSubAgentToolArgumentTypes("edit_lines", map[string]interface{}{"path": "main.go", "operation": "replace", "start_line": 1, "end_line": 1, "content": ""}); rejected {
		t.Fatalf("edit_lines replace empty content should be allowed by argument validation, got %#v", result)
	}
}

func TestCodingSubAgentRejectsEmptyEditLinesInsertContent(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	result := cb.executeToolWithOutcome("edit_lines", `{"path":"main.go","operation":"insert","start_line":1,"content":"  "}`)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("empty insert content outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "missing required argument") || !strings.Contains(result.Text, `"content"`) {
		t.Fatalf("empty insert content should produce targeted required-argument error, got %q", result.Text)
	}
	if len(cb.getCommandsRun()) != 0 {
		t.Fatalf("edit_lines with empty insert content should not execute commands, commands=%#v", cb.getCommandsRun())
	}
}

func TestCodingSubAgentRejectsInvalidEditLinesOperation(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	result := cb.executeToolWithOutcome("edit_lines", `{"path":"main.go","operation":"move","start_line":1}`)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("invalid operation outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, `invalid argument value for "operation"`) || !strings.Contains(result.Text, "replace/insert/delete") {
		t.Fatalf("invalid operation should produce targeted allowed-values error, got %q", result.Text)
	}
}

func TestCodingSubAgentRejectsInvalidEditLinesRanges(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	cases := []struct {
		name     string
		args     string
		field    string
		expected string
	}{
		{name: "replace start zero", args: `{"path":"main.go","operation":"replace","start_line":0,"end_line":1,"content":"x"}`, field: "start_line", expected: "integer >= 1"},
		{name: "replace end zero", args: `{"path":"main.go","operation":"replace","start_line":1,"end_line":0,"content":"x"}`, field: "end_line", expected: "integer >= 1"},
		{name: "delete reversed range", args: `{"path":"main.go","operation":"delete","start_line":3,"end_line":2}`, field: "end_line", expected: `integer >= "start_line" (3)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeCommands := len(cb.getCommandsRun())
			result := cb.executeToolWithOutcome("edit_lines", tc.args)
			if result.Outcome != codingToolOutcomeFailed {
				t.Fatalf("invalid range outcome = %q, want failed; result=%s", result.Outcome, result.Text)
			}
			if !strings.Contains(result.Text, fmt.Sprintf(`invalid argument value for "%s"`, tc.field)) || !strings.Contains(result.Text, "expected "+tc.expected) {
				t.Fatalf("invalid %s should produce targeted range error, got %q", tc.field, result.Text)
			}
			if len(cb.getCommandsRun()) != beforeCommands {
				t.Fatalf("tool with invalid %s should not execute commands, commands=%#v", tc.field, cb.getCommandsRun())
			}
		})
	}

	if result, rejected := rejectInvalidCodingSubAgentToolArgumentTypes("edit_lines", map[string]interface{}{"path": "main.go", "operation": "insert", "start_line": 0, "content": "x"}); rejected {
		t.Fatalf("edit_lines insert at line 0 should be allowed by argument validation, got %#v", result)
	}
}
func TestCodingSubAgentRejectsInvalidWriteFileMode(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	result := cb.executeToolWithOutcome("write_file", `{"path":"out.txt","content":"x","mode":"merge"}`)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("invalid mode outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, `invalid argument value for "mode"`) || !strings.Contains(result.Text, "overwrite/append") {
		t.Fatalf("invalid write_file mode should produce targeted allowed-values error, got %q", result.Text)
	}
}

func TestCodingSubAgentRejectsMissingMCPRequiredArguments(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		matchedMCPTools: []codingSubAgentMCPToolMatch{{
			ServerID:     "wiki",
			ServerName:   "Wiki",
			ToolName:     "get_page_children",
			RequiredArgs: []string{"parent_id"},
		}},
	}

	// call_mcp_tool is a legacy model gateway and must remain rejected by the
	// regular callback. Exercise the explicit host-maintenance helper directly
	// so this test continues to cover target-specific required-argument checks
	// without reopening selector-based model dispatch.
	argsJSON := normalizeCodingSubAgentToolArgumentsForTool("call_mcp_tool", `{"server_id":"wiki","tool_name":"get_page_children","arguments":{"limit":25}}`)
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		t.Fatalf("normalized MCP args should be valid JSON: %v; %s", err, argsJSON)
	}
	result := cb.executeCallMCPTool(args)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("missing MCP required arg outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "missing required MCP argument") || !strings.Contains(result.Text, "parent_id") {
		t.Fatalf("missing MCP argument should produce targeted recovery error, got %q", result.Text)
	}
	if !result.SkipRejectedDynamicToolRecord {
		t.Fatalf("missing MCP argument rejection should skip rejected dynamic tool tracking")
	}
	if len(cb.getDynamicToolsRun()) != 0 {
		t.Fatalf("MCP call with missing required arguments should not execute or be tracked, got %#v", cb.getDynamicToolsRun())
	}
}

func TestCodingSubAgentMCPArgumentAliasesReachTargetValidation(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		matchedMCPTools: []codingSubAgentMCPToolMatch{{
			ServerID:     "wiki",
			ServerName:   "Wiki",
			ToolName:     "get_page_children",
			RequiredArgs: []string{"parent_id"},
		}},
	}

	// Keep alias normalization covered at the host-maintenance seam. The
	// model-facing callback rejects this legacy gateway before normalization.
	argsJSON := normalizeCodingSubAgentToolArgumentsForTool("call_mcp_tool", `{"server":"wiki","tool":"get_page_children","params":{"limit":25}}`)
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		t.Fatalf("normalized aliased MCP args should be valid JSON: %v; %s", err, argsJSON)
	}
	result := cb.executeCallMCPTool(args)

	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("aliased MCP call missing target required arg outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "missing required MCP argument") || !strings.Contains(result.Text, "parent_id") {
		t.Fatalf("aliased MCP call should reach target-specific required-argument validation, got %q", result.Text)
	}
	if !result.SkipRejectedDynamicToolRecord {
		t.Fatalf("aliased MCP missing argument rejection should skip rejected dynamic tool tracking")
	}
	if len(cb.getDynamicToolsRun()) != 0 {
		t.Fatalf("aliased MCP call with missing required arguments should not execute or be tracked, got %#v", cb.getDynamicToolsRun())
	}
}

func TestCodingSubAgentRejectsInvalidNumericAndBooleanArgumentTypes(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}

	cases := []struct {
		name       string
		tool       string
		args       string
		field      string
		kind       string
		expected   string
		mustNotRun bool
	}{
		{name: "read lines type", tool: "read_file", args: `{"path":"main.go","lines":"20"}`, field: "lines", kind: "type", expected: "integer"},
		{name: "read lines fractional", tool: "read_file", args: `{"path":"main.go","lines":2.7}`, field: "lines", kind: "type", expected: "integer"},
		{name: "read lines zero", tool: "read_file", args: `{"path":"main.go","lines":0}`, field: "lines", kind: "value", expected: "integer >= 1"},
		{name: "read offset type", tool: "read_file", args: `{"path":"main.go","offset":"20"}`, field: "offset", kind: "type", expected: "integer"},
		{name: "read offset zero", tool: "read_file", args: `{"path":"main.go","offset":0}`, field: "offset", kind: "value", expected: "integer >= 1"},
		{name: "edit start fractional", tool: "edit_lines", args: `{"path":"main.go","operation":"replace","start_line":1.5,"end_line":2,"content":"x"}`, field: "start_line", kind: "type", expected: "integer"},
		{name: "edit start negative", tool: "edit_lines", args: `{"path":"main.go","operation":"replace","start_line":-1,"end_line":2,"content":"x"}`, field: "start_line", kind: "value", expected: "integer >= 0"},
		{name: "git staged", tool: "git_diff", args: `{"staged":"true"}`, field: "staged", kind: "type", expected: "boolean"},
		{name: "ocr start page type", tool: "ocr_recognize", args: `{"image_base64":"aGVsbG8=","start_page":"2"}`, field: "start_page", kind: "type", expected: "integer"},
		{name: "ocr start page zero", tool: "ocr_recognize", args: `{"image_base64":"aGVsbG8=","start_page":0}`, field: "start_page", kind: "value", expected: "integer >= 1"},
		{name: "coding knowledge query type", tool: "coding_knowledge_search", args: `{"query":123}`, field: "query", kind: "type", expected: "string"},
		{name: "project knowledge query type", tool: "knowledge_search", args: `{"query":[]}`, field: "query", kind: "type", expected: "string"},
		{name: "bash timeout type", tool: "bash", args: `{"command":"Write-Output should-not-run","timeout":"30"}`, field: "timeout", kind: "type", expected: "integer", mustNotRun: true},
		{name: "bash timeout fractional", tool: "bash", args: `{"command":"Write-Output should-not-run","timeout":1.5}`, field: "timeout", kind: "type", expected: "integer", mustNotRun: true},
		{name: "bash timeout zero", tool: "bash", args: `{"command":"Write-Output should-not-run","timeout":0}`, field: "timeout", kind: "value", expected: "integer >= 1", mustNotRun: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeCommands := len(cb.getCommandsRun())
			result := cb.executeToolWithOutcome(tc.tool, tc.args)
			if result.Outcome != codingToolOutcomeFailed {
				t.Fatalf("%s outcome = %q, want failed; result=%s", tc.field, result.Outcome, result.Text)
			}
			if !strings.Contains(result.Text, fmt.Sprintf(`invalid argument %s for "%s"`, tc.kind, tc.field)) || !strings.Contains(result.Text, "expected "+tc.expected) {
				t.Fatalf("%s should produce targeted %s error, got %q", tc.field, tc.kind, result.Text)
			}
			if tc.mustNotRun && len(cb.getCommandsRun()) != beforeCommands {
				t.Fatalf("bash command with invalid %s should not execute, commands=%#v", tc.field, cb.getCommandsRun())
			}
		})
	}
}

// TestCodingSubAgentRejectsLegacySkillMCPGatewayDocumentsSurfaceRemoval pins
// the post-removal contract: manage_skill/call_mcp_tool are no longer exposed
// on the coding SubAgent surface (see codingSubAgentDynamicToolNames), so the
// model callback path must reject them as unknown tools instead of running
// argument-type validation for a tool the model can never dispatch.
func TestCodingSubAgentRejectsLegacySkillMCPGatewayDocumentsSurfaceRemoval(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}
	for _, tool := range []string{"manage_skill", "call_mcp_tool", "Manage_Skill", "CALL_MCP_TOOL"} {
		beforeCommands := len(cb.getCommandsRun())
		result := cb.executeToolWithOutcome(tool, `{"action":"run","name":"ui","server_id":"s","tool_name":"x"}`)
		if result.Outcome != codingToolOutcomeFailed {
			t.Fatalf("%s outcome = %q, want failed; result=%s", tool, result.Outcome, result.Text)
		}
		if !strings.Contains(result.Text, "unknown tool") {
			t.Fatalf("%s should be rejected as unknown tool, got %q", tool, result.Text)
		}
		if len(cb.getCommandsRun()) != beforeCommands {
			t.Fatalf("%s must not execute anything, commands=%#v", tool, cb.getCommandsRun())
		}
	}
}
func TestCodingSubAgentOnToolCallDoesNotEmitRawProgress(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.OnToolCall("read_file")

	if len(progress) != 0 {
		t.Fatalf("OnToolCall should not emit raw progress rows, got %#v", progress)
	}
}

func TestCodingToolExecutionUsesStructuredOutcome(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{}}
	blocked := cb.executeToolWithOutcome("read_file", `{"path":"main.go"}`)
	if blocked.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("blocked outcome = %q", blocked.Outcome)
	}
	failed := cb.ExecuteToolStructured("read_file", `{`)
	if failed.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("structured loop outcome = %q", failed.Outcome)
	}
	if got := compactCodingToolResultSummary("first line\nsecond line"); got != "first line" {
		t.Fatalf("tool result summary = %q", got)
	}
	if got := compactCodingToolResultSummary("ordinary prelude\n[stderr] compiler: missing symbol\ncommand exited with code 2"); got != "compiler: missing symbol" {
		t.Fatalf("stderr diagnostic summary = %q", got)
	}
	if got := compactCodingToolResultSummary("ordinary prelude\ncoverage: 12.3%\nFAIL: TestCheckout expected 200 got 500\ncommand exited with code 1"); got != "FAIL: TestCheckout expected 200 got 500" {
		t.Fatalf("stdout failure diagnostic summary = %q", got)
	}
	if got := compactCodingToolResultSummary("ordinary prelude\n\u2716 10 errors and 0 warnings\ncommand exited with code 1"); got != "\u2716 10 errors and 0 warnings" {
		t.Fatalf("double-digit error count should remain actionable diagnostic, got %q", got)
	}
	if got := compactCodingToolResultSummary("ordinary prelude\n0 errors and 0 warnings\nsrc/main.ts:12: TypeError: missing handler\ncommand exited with code 1"); got != "src/main.ts:12: TypeError: missing handler" {
		t.Fatalf("zero-error noise should not hide later diagnostic, got %q", got)
	}
}

func TestExecuteCodingBashReturnsStructuredOutcome(t *testing.T) {
	successCmd := "printf ok"
	failCmd := "exit 7"
	timeoutCmd := "sleep 2"
	if runtime.GOOS == "windows" {
		successCmd = "Write-Output ok"
		failCmd = "exit 7"
		timeoutCmd = "Start-Sleep -Seconds 2"
	}

	success := executeCodingBash(map[string]interface{}{"command": "  " + successCmd + "  "}, nil)
	if success.Kind != codingCommandResultOK || success.ExitCode != 0 {
		t.Fatalf("success result = %#v", success)
	}
	missing := executeCodingBash(map[string]interface{}{"command": "   "}, nil)
	if missing.Kind != codingCommandResultStartError || !strings.Contains(missing.Text, "missing command") {
		t.Fatalf("blank command should fail before shell execution, got %#v", missing)
	}
	failed := executeCodingBash(map[string]interface{}{"command": failCmd}, nil)
	if failed.Kind != codingCommandResultExitError || failed.ExitCode == 0 {
		t.Fatalf("failed result = %#v", failed)
	}
	if !strings.Contains(failed.Text, "no stdout/stderr") || !strings.Contains(failed.Text, "code 7") {
		t.Fatalf("empty failure should keep its exit status, got %q", failed.Text)
	}
	// The old text told the model that a pipeline filter had consumed output
	// even for commands with no pipe at all, and the model then rewrote
	// successful commands. Keep the statement factual.
	if strings.Contains(failed.Text, "pipe filters") || strings.Contains(failed.Text, "output filters") {
		t.Fatalf("empty failure must not blame a filter that may not exist, got %q", failed.Text)
	}
	timedOut := executeCodingBash(map[string]interface{}{
		"command": timeoutCmd,
		"timeout": float64(1),
	}, nil)
	if timedOut.Kind != codingCommandResultTimeout {
		t.Fatalf("timeout result = %#v", timedOut)
	}
	if timedOut.toolResult().Outcome != codingToolOutcomeTimeout {
		t.Fatalf("timeout tool outcome = %q", timedOut.toolResult().Outcome)
	}
}

func TestExecuteCodingBashReportsExitStatusOnSuccess(t *testing.T) {
	// The exit status must be visible on success too; models otherwise append
	// `; echo "exit=$LASTEXITCODE"` display tails to confirm exit 0, which the
	// quality audit classifies as failure-suppressing shell syntax.
	success := executeCodingBash(map[string]interface{}{"command": successCmdForPlatform("ok")}, nil)
	if success.Kind != codingCommandResultOK || success.ExitCode != 0 {
		t.Fatalf("success result = %#v", success)
	}
	if !strings.Contains(success.Text, "command exited with code 0") {
		t.Fatalf("success output must surface the exit status, got %q", success.Text)
	}
}

func successCmdForPlatform(marker string) string {
	if runtime.GOOS == "windows" {
		return "Write-Output " + marker
	}
	return "echo " + marker
}

func TestConvertUnquotedAndAndForPowerShellPreservesQuotedText(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    string
	}{
		{name: "plain separator", command: `Write-Output before && Write-Output after`, want: `Write-Output before ` + windowsPowerShellAndAndStop + ` Write-Output after`},
		{name: "compact separator", command: `go test ./...&&go vet ./...`, want: `go test ./...` + windowsPowerShellAndAndStop + `go vet ./...`},
		{name: "double quoted data", command: `Write-Output "a && b"`, want: `Write-Output "a && b"`},
		{name: "single quoted data", command: `Write-Output 'a && b' && Write-Output done`, want: `Write-Output 'a && b' ` + windowsPowerShellAndAndStop + ` Write-Output done`},
		{name: "wrapped cmd command", command: `cmd /c "echo a && echo b"`, want: `cmd /c "echo a && echo b"`},
		{name: "powershell escaped quote", command: "Write-Output \"a `\" && still data\" && Write-Output done", want: "Write-Output \"a `\" && still data\" " + windowsPowerShellAndAndStop + " Write-Output done"},
		{name: "unicode text", command: `Write-Output "路径 && 数据" && Write-Output 完成`, want: `Write-Output "路径 && 数据" ` + windowsPowerShellAndAndStop + ` Write-Output 完成`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := convertUnquotedAndAndForPowerShell(tc.command); got != tc.want {
				t.Fatalf("convertUnquotedAndAndForPowerShell(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}

func TestCodingPowerShellWrapperBindsSelectObjectWaitWithoutRewriting(t *testing.T) {
	command := `$lines = 1..4; ($lines[0..2] -join ',') ; Get-ChildItem | select -First 2`
	_, args := windowsCodingBashInvocation(command)
	if len(args) == 0 {
		t.Fatal("windows invocation produced no arguments")
	}
	script := args[len(args)-1]
	if !strings.Contains(script, `$PSDefaultParameterValues['Select-Object:Wait'] = $true`) {
		t.Fatal("wrapper must bind Select-Object -Wait before the command runs")
	}
	decoded := codingPowerShellWrappedCommand(t, args)
	if decoded != command {
		t.Fatalf("command text was rewritten: got %q want %q", decoded, command)
	}
	if strings.Contains(decoded, "-Wait") || strings.Contains(decoded, "Math]::Min") {
		t.Fatalf("pipeline consumer or array slice was rewritten in the command: %q", decoded)
	}
}

func TestHasUnquotedWindowsCmdSyntax(t *testing.T) {
	cases := []struct {
		command string
		want    bool
	}{
		{command: `mkdir D:\\testdriver\\tests 2>nul || echo already exists`, want: true},
		{command: `Write-Output "a || b"`, want: false},
		{command: `Write-Output "a >nul"`, want: false},
		{command: `Write-Output ok`, want: false},
		// cmd.exe's cd drive switch has no PowerShell equivalent: Set-Location
		// reads /d as the path and rejects the directory as an extra positional
		// argument. It must select cmd.exe, like || does.
		{command: `cd /d E:\testprj\plugin-test && python --version`, want: true},
		{command: `cd /D "E:\Some Dir"`, want: true},
		{command: `cd/d E:\testprj && echo ok`, want: true},
		{command: `cd/d..\..\Repo && echo ok`, want: true},
		{command: `cd/d\Windows`, want: true},
		{command: `chdir /d E:\testprj`, want: true},
		{command: `echo prepare; cd /d E:\testprj`, want: true},
		{command: `@cd /d E:\testprj`, want: true},
		{command: `@ cd /d E:\testprj`, want: true},
		{command: `Write-Output "cd /d E:\testprj"`, want: false},
		{command: `Write-Output cd /d is cmd syntax`, want: false},
		{command: `cd/dir/main.go`, want: false},
	}
	for _, tc := range cases {
		if got := hasUnquotedWindowsCmdSyntax(tc.command); got != tc.want {
			t.Fatalf("hasUnquotedWindowsCmdSyntax(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

func TestWindowsCodingCmdLineRoutesChangeDirectorySwitchToCmd(t *testing.T) {
	command := `cd /d E:\testprj\plugin-test && echo "--- python ---" && python --version`
	cmdLine, ok := windowsCodingCmdLine(command)
	if !ok {
		t.Fatalf("cd /d command should run on cmd.exe, got PowerShell routing for %q", command)
	}
	if cmdLine != command {
		t.Fatalf("cmd.exe line was rewritten: got %q want %q", cmdLine, command)
	}
}

func TestExecuteCodingBashWindowsKeepsQuotesOnCmdContinuation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe quote handling is Windows-specific")
	}

	quoted := executeCodingBash(map[string]interface{}{
		"command": `echo "hello world" || echo fallback-ran`,
	}, nil)
	if quoted.Kind != codingCommandResultOK {
		t.Fatalf("quoted cmd echo should succeed, got %#v", quoted)
	}
	if strings.Contains(quoted.Text, `\"`) || strings.Contains(quoted.Text, "fallback-ran") || !strings.Contains(quoted.Text, "hello world") {
		t.Fatalf("quoted cmd echo lost its quotes or ran the fallback: %q", quoted.Text)
	}

	continued := executeCodingBash(map[string]interface{}{
		"command": "echo \"hello world\" ^\r\n|| echo fallback-ran",
	}, nil)
	if continued.Kind != codingCommandResultOK {
		t.Fatalf("continued quoted cmd echo should succeed, got %#v", continued)
	}
	if strings.Contains(continued.Text, `\"`) || strings.Contains(continued.Text, "fallback-ran") || !strings.Contains(continued.Text, "hello world") {
		t.Fatalf("continued quoted cmd echo lost its quotes or ran the fallback: %q", continued.Text)
	}

	pathCmd := executeCodingBash(map[string]interface{}{
		"command": `"C:\Windows\System32\cmd.exe" /c echo quoted-path || echo fallback-ran`,
	}, nil)
	if pathCmd.Kind != codingCommandResultOK {
		t.Fatalf("quoted cmd path should succeed, got %#v", pathCmd)
	}
	if strings.Contains(pathCmd.Text, "not recognized") || strings.Contains(pathCmd.Text, "fallback-ran") || !strings.Contains(pathCmd.Text, "quoted-path") {
		t.Fatalf("quoted cmd path was not executed: %q", pathCmd.Text)
	}
}

func TestExecuteCodingBashWindowsUsesCmdForNulAndOrSyntax(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe syntax is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `echo probe 2>nul || echo fallback`,
	}, nil)
	if result.Kind != codingCommandResultOK {
		t.Fatalf("cmd syntax probe should succeed, got %#v", result)
	}
	if !strings.Contains(result.Text, "probe") {
		t.Fatalf("cmd syntax probe output = %q, want probe", result.Text)
	}
}

func TestExecuteCodingBashWindowsUsesCmdForChangeDirectorySwitch(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe syntax is Windows-specific")
	}

	dir := t.TempDir()
	// The exact shape observed on 2026-12-03: a model's cmd.exe `cd /d` line
	// ran under PowerShell and failed with 找不到接受实际参数…的位置形式参数.
	result := executeCodingBash(map[string]interface{}{
		"command": `cd /d "` + dir + `" && echo marker-from-cd-d`,
	}, nil)
	if result.Kind != codingCommandResultOK {
		t.Fatalf("cd /d command should succeed on cmd.exe, got %#v", result)
	}
	if !strings.Contains(result.Text, "marker-from-cd-d") {
		t.Fatalf("cd /d command output = %q, want marker-from-cd-d", result.Text)
	}
	if strings.Contains(result.Text, "PowerShell exception") || strings.Contains(result.Text, "位置形式参数") {
		t.Fatalf("cd /d must not reach PowerShell, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsAndAndStopsOnFailure(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell && translation is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "exit 1" && echo SHOULD_NOT_PRINT`,
	}, nil)
	if result.Kind == codingCommandResultOK {
		t.Fatalf("failed left-hand && must not succeed, got %#v", result)
	}
	if strings.Contains(result.Text, "SHOULD_NOT_PRINT") {
		t.Fatalf("failed left-hand && must not run the right-hand command, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsPreservesQuotedAndAnd(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell quoted && behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `Write-Output "a && b"`,
	}, nil)
	if result.Kind != codingCommandResultOK {
		t.Fatalf("quoted && command should succeed, got %#v", result)
	}
	if !strings.Contains(result.Text, "a && b") || strings.Contains(result.Text, "a ; b") {
		t.Fatalf("quoted && should be preserved in command output, got %q", result.Text)
	}
}
func TestExecuteCodingBashWithContextReturnsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result := executeCodingBashWithContext(ctx, map[string]interface{}{"command": "definitely-should-not-run"}, nil)
	if result.Kind != codingCommandResultCancelled {
		t.Fatalf("cancelled result kind = %q, want %q; result=%#v", result.Kind, codingCommandResultCancelled, result)
	}
	if result.toolResult().Outcome != codingToolOutcomeFailed {
		t.Fatalf("cancelled tool outcome = %q, want %q", result.toolResult().Outcome, codingToolOutcomeFailed)
	}
	if !strings.Contains(result.Text, "command cancelled before start") {
		t.Fatalf("cancelled result should explain cancellation, got %q", result.Text)
	}
}

func TestCodingCommandExecutionResultSucceededMatchesToolOutcome(t *testing.T) {
	cases := []codingCommandExecutionResult{
		{Text: "ok", Kind: codingCommandResultOK, ExitCode: 0},
		{Text: "matched output\ncommand exited with code 1", Kind: codingCommandResultExitError, ExitCode: 1},
		{Text: "[stderr] compiler failed\ncommand exited with code 1", Kind: codingCommandResultExitError, ExitCode: 1},
		{Text: "command timed out after 1 seconds", Kind: codingCommandResultTimeout, ExitCode: -1},
		{Text: "command cancelled", Kind: codingCommandResultCancelled, ExitCode: -1},
	}
	for _, tc := range cases {
		want := tc.toolResult().Outcome == codingToolOutcomeSuccess
		if got := tc.succeeded(); got != want {
			t.Fatalf("succeeded() = %v, want %v for %#v", got, want, tc)
		}
	}
}

func TestCodingEmptySearchOutputStaysAMiss(t *testing.T) {
	if got := codingEmptySearchOutput("rg missing .", "", 1); got != "no matches found" {
		t.Fatalf("rg miss = %q", got)
	}
	if got := codingEmptySearchOutput("rg -q pattern .", "", 0); got != codingQuietSearchHitText {
		t.Fatalf("rg -q exit 0 means a match was found, got %q", got)
	}
	if got := codingEmptySearchOutput("rg -Hqn pattern .", "", 0); got != codingQuietSearchHitText {
		t.Fatalf("clustered -q still means quiet, got %q", got)
	}
	if codingSearchCommandIsQuiet("rg -e -q file.txt") {
		t.Fatal("-q after -e is the pattern, not quiet mode")
	}
	if got := codingEmptySearchOutput("grep -q pattern file.txt", "", 1); got != "no matches found" {
		t.Fatalf("grep -q exit 1 is a miss, got %q", got)
	}
	if got := codingEmptySearchOutput("Select-String missing file.txt", "", 0); got != "" {
		t.Fatalf("exit 0 with no output must not be called a miss, got %q", got)
	}
	if got := codingEmptySearchOutput("Select-String -Quiet -Pattern foo file.txt", "True", 0); got != codingQuietSearchHitText {
		t.Fatalf("Select-String -Quiet True is a hidden hit, got %q", got)
	}
	if got := codingEmptySearchOutput("Select-String -Quiet -Pattern foo file.txt", "False", 0); got != "no matches found" {
		t.Fatalf("Select-String -Quiet False is a miss, got %q", got)
	}
	if got := codingEmptySearchOutput("git grep -q pattern", "", 0); got != codingQuietSearchHitText {
		t.Fatalf("git grep -q exit 0 means a match was found, got %q", got)
	}
	if got := codingEmptySearchOutput("rg pattern .", "True", 0); got != "True" {
		t.Fatalf("a printed True from a normal search must stay, got %q", got)
	}
	if got := codingEmptySearchOutput("exit 7", "", 1); got != "" {
		t.Fatalf("non-search empty exit must keep the diagnostic path, got %q", got)
	}
	if got := codingEmptySearchOutput("rg hit .", "a.go:1:hit", 0); got != "a.go:1:hit" {
		t.Fatalf("hits must stay, got %q", got)
	}
	if got := codingEmptySearchOutput("rg missing . && go test ./...", "", 1); got != "" {
		t.Fatalf("mixed command must not be rewritten, got %q", got)
	}
}

func TestCodingCommandExecutionResultClassifiesExitOneByCommand(t *testing.T) {
	result := codingCommandExecutionResult{
		Text:     "test failed with assertion output\ncommand exited with code 1",
		Kind:     codingCommandResultExitError,
		ExitCode: 1,
	}
	if result.toolOutcome() != codingToolOutcomeFailed {
		t.Fatalf("plain exit-1 outcome should fail without command context, got %q", result.toolOutcome())
	}
	if result.succeededForCommand("go test ./...") {
		t.Fatal("verification command with non-zero exit must not be tracked as succeeded")
	}
	if got := result.toolResultForCommand("go test ./...").Outcome; got != codingToolOutcomeFailed {
		t.Fatalf("verification command tool outcome = %q, want failed", got)
	}
	if result.succeededForCommand("python script.py") {
		t.Fatal("generic non-verification exit-1 command should fail even with stdout")
	}
	if result.succeededForCommand("git -C . status") {
		t.Fatal("non-grep git exit-1 command should fail even with stdout")
	}

	noMatch := codingCommandExecutionResult{
		Text:     "command exited with code 1",
		Kind:     codingCommandResultExitError,
		ExitCode: 1,
	}
	for _, command := range []string{"rg missing-pattern .", "grep missing file.txt", "git grep missing", "git -C . grep missing", "findstr missing file.txt", "Select-String missing file.txt"} {
		if !noMatch.succeededForCommand(command) {
			t.Fatalf("search no-match exit-1 should be informational for %q", command)
		}
	}
	for _, command := range []string{"rg --files -g '*.missing' .", "ripgrep --files -g '*.missing' ."} {
		if !noMatch.succeededForCommand(command) {
			t.Fatalf("rg --files empty-filter exit-1 should be informational: %q", command)
		}
	}
	for _, command := range []string{"rg missing . ; go test ./...", "rg missing . && go test ./...", "rg missing . | cat"} {
		if noMatch.succeededForCommand(command) {
			t.Fatalf("mixed command exit-1 should not be treated as informational for %q", command)
		}
	}

	searchWithStderr := codingCommandExecutionResult{
		Text:     "[stderr] rg: regex parse error\ncommand exited with code 1",
		Kind:     codingCommandResultExitError,
		ExitCode: 1,
	}
	if searchWithStderr.succeededForCommand("rg '[' .") {
		t.Fatal("search exit-1 with stderr should fail")
	}

	searchWithStdoutThenStderr := codingCommandExecutionResult{
		Text:     "partial output\n[stderr] rg: IO error\ncommand exited with code 1",
		Kind:     codingCommandResultExitError,
		ExitCode: 1,
	}
	if searchWithStdoutThenStderr.succeededForCommand("rg missing .") {
		t.Fatal("search exit-1 with stderr after stdout should fail")
	}
}

func TestFormatCodingCommandOutputTruncatesAtUTF8Boundary(t *testing.T) {
	stdoutText := strings.Repeat("界", 3000)
	stderrText := strings.Repeat("错", 2000)

	output := formatCodingCommandOutput(stdoutText, stderrText)
	if !utf8.ValidString(output) {
		t.Fatalf("formatted command output should remain valid UTF-8 after truncation")
	}
	if !strings.Contains(output, "... (output truncated)") {
		t.Fatalf("stdout truncation marker missing from %q", lastNRunesForTest(output, 300))
	}
	if !strings.Contains(output, "... (stderr truncated)") {
		t.Fatalf("stderr truncation marker missing from %q", lastNRunesForTest(output, 300))
	}
	if !strings.Contains(output, "[stderr] ") {
		t.Fatalf("stderr prefix missing from truncated output")
	}
}

func TestFirstDiagnosticCodingToolResultLineRecognizesCommonCompilerFormats(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name: "typescript",
			output: strings.Join([]string{
				"> tsc --noEmit",
				"src/app.ts(12,7): error TS2304: Cannot find name 'missingValue'.",
				"command exited with code 2",
			}, "\n"),
			want: "src/app.ts(12,7): error TS2304: Cannot find name 'missingValue'.",
		},
		{
			name: "stdout diagnostic beats stderr warning",
			output: strings.Join([]string{
				"[stderr] npm WARN deprecated old-package@1.0.0",
				"src/app.ts(12,7): error TS2304: Cannot find name 'missingValue'.",
				"command exited with code 2",
			}, "\n"),
			want: "src/app.ts(12,7): error TS2304: Cannot find name 'missingValue'.",
		},
		{
			name: "rust",
			output: strings.Join([]string{
				"   Compiling app v0.1.0",
				"error[E0425]: cannot find value `missing_value` in this scope",
				"command exited with code 101",
			}, "\n"),
			want: "error[E0425]: cannot find value `missing_value` in this scope",
		},
		{
			name: "python traceback",
			output: strings.Join([]string{
				"running tests",
				"Traceback (most recent call last):",
				"  File \"test_app.py\", line 10, in <module>",
				"command exited with code 1",
			}, "\n"),
			want: "Traceback (most recent call last):",
		},
		{
			name: "python exception class",
			output: strings.Join([]string{
				"running tests",
				"ModuleNotFoundError: No module named 'generated_client'",
				"command exited with code 1",
			}, "\n"),
			want: "ModuleNotFoundError: No module named 'generated_client'",
		},
		{
			name: "javascript exception class",
			output: strings.Join([]string{
				"> node --test",
				"ReferenceError: missingValue is not defined",
				"command exited with code 1",
			}, "\n"),
			want: "ReferenceError: missingValue is not defined",
		},
		{
			name: "go assertion detail before package fail",
			output: strings.Join([]string{
				"--- FAIL: TestRender (0.00s)",
				"    render_test.go:42: got \"old\", want \"new\"",
				"FAIL",
				"FAIL\tgithub.com/example/app/gui\t0.123s",
				"command exited with code 1",
			}, "\n"),
			want: "render_test.go:42: got \"old\", want \"new\"",
		},
		{
			name: "pytest assert detail",
			output: strings.Join([]string{
				"tests/test_render.py::test_render FAILED",
				"E       assert 'old' == 'new'",
				"command exited with code 1",
			}, "\n"),
			want: "E       assert 'old' == 'new'",
		},
		{
			name: "jest file failure",
			output: strings.Join([]string{
				"Test Suites: 1 failed, 1 total",
				"Tests:       1 failed, 1 total",
				"FAIL  src/render.test.ts",
				"command exited with code 1",
			}, "\n"),
			want: "FAIL  src/render.test.ts",
		},
		{
			name: "process killed",
			output: strings.Join([]string{
				"running integration tests",
				"signal: killed",
				"command exited with code 137",
			}, "\n"),
			want: "signal: killed",
		},
		{
			name: "permission denied",
			output: strings.Join([]string{
				"running tests",
				"open ./tmp/cache: permission denied",
				"command exited with code 1",
			}, "\n"),
			want: "open ./tmp/cache: permission denied",
		},
		{
			name: "skip non failure error noise",
			output: strings.Join([]string{
				"summary: 0 errors reported before crash",
				"build failed: missing generated file",
				"command exited with code 1",
			}, "\n"),
			want: "build failed: missing generated file",
		},
		{
			name: "skip assertion count noise",
			output: strings.Join([]string{
				"summary: 0 assertions recorded",
				"running tests",
				"FAIL  src/render.test.ts",
			}, "\n"),
			want: "FAIL  src/render.test.ts",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstDiagnosticCodingToolResultLine(tc.output); got != tc.want {
				t.Fatalf("diagnostic line = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCodingSubAgentBashVerificationExitErrorFails(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project},
		task:     &TaskItem{Index: 1, Title: "verification failure"},
	}

	args, err := json.Marshal(map[string]interface{}{
		"command":     "go test ./...",
		"working_dir": project,
		"timeout":     10,
	})
	if err != nil {
		t.Fatal(err)
	}
	result := cb.executeToolWithOutcome("bash", string(args))
	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("verification failure outcome = %q, want failed; text=%s", result.Outcome, result.Text)
	}
	commands := cb.getCommandsRun()
	if len(commands) != 1 {
		t.Fatalf("commands tracked = %d, want 1", len(commands))
	}
	if commands[0].Succeeded {
		t.Fatalf("verification failure should be tracked as failed: %#v", commands[0])
	}
}

func TestPostLoopVerificationFailureUsesCommandLedger(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project},
		task:     &TaskItem{Index: 1, Title: "verification ledger"},
	}
	cb.trackCommandResult(map[string]interface{}{
		"command":     "go test ./...",
		"working_dir": project,
	}, "command timed out after 60 seconds", false)
	ledgerKnown, ledgerFailed := commandLedgerVerificationOutcome(cb, "go test ./...")
	if !ledgerKnown || !ledgerFailed {
		t.Fatal("failed verifier must be found in the command ledger")
	}
	if !postLoopVerificationFailed("command timed out after 60 seconds", ledgerKnown, ledgerFailed) {
		t.Fatal("timeout must fail post-loop verification even without an exit-status phrase")
	}
	cb.trackCommandResult(map[string]interface{}{
		"command":     "go test ./...",
		"working_dir": project,
	}, "ok github.com/example/project", true)
	ledgerKnown, ledgerFailed = commandLedgerVerificationOutcome(cb, "go test ./...")
	if !ledgerKnown || ledgerFailed {
		t.Fatal("latest matching successful verifier must supersede an earlier failure")
	}
	if postLoopVerificationFailed("test fixture contains: fatal error; exit status 1", ledgerKnown, ledgerFailed) {
		t.Fatal("successful command ledger outcome must override failure-like test output")
	}
	if postLoopVerificationFailed("test fixture contains: exit status 0", false, false) {
		t.Fatal("successful output mentioning exit status 0 must not be treated as a failure")
	}
	if !postLoopVerificationFailed("exit status 1", false, false) {
		t.Fatal("failure-like output without a command ledger must remain a failure")
	}
}
func TestExecuteCodingBashWindowsNativeStderrWithZeroExitSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell native stderr behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "echo native stderr 1>&2 & exit /b 0" 2>&1`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("native stderr with zero exit should succeed, got %#v", result)
	}
	if !strings.Contains(result.Text, "native stderr") {
		t.Fatalf("expected stderr text to be preserved, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsPipedNativeNonZeroFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell native pipeline behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "echo native failed 1>&2 & exit /b 7" 2>&1 | Select-Object -First 5`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode != 7 {
		t.Fatalf("piped native non-zero should fail with native exit code, got %#v", result)
	}
}

func TestExecuteCodingBashWindowsEarlyPipelineStopSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell pipeline stop behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `python -c "import sys; sys.stdout.write('line\n'*200)" | Select-Object -First 2`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("early pipeline stop of a successful writer must not fail, got %#v", result)
	}
	if strings.Count(result.Text, "line") > 4 {
		t.Fatalf("Select-Object -First kept more than the requested lines: %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsSelectAliasEarlyStopSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell pipeline stop behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "for /L %i in (1,1,4000) do @echo line%i" | select -First 2`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("select -First must not report the killed producer's -1, got %#v", result)
	}
	if !strings.Contains(result.Text, "line1") || strings.Contains(result.Text, "line3") {
		t.Fatalf("select -First must keep only the requested lines, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsArraySliceStillRuns(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell array slice behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `$lines = 1..4; $lines[0..2] -join ','`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("array slice must stay valid PowerShell, got %#v", result)
	}
	if !strings.Contains(result.Text, "1,2,3") {
		t.Fatalf("array slice output = %q, want 1,2,3", result.Text)
	}
}

func TestExecuteCodingBashWindowsNativeExitMinusOneFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell native exit behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c exit -1`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode != -1 {
		t.Fatalf("a completed native exit of -1 must stay -1, got %#v", result)
	}
	if !strings.Contains(result.Text, "command exited with code -1") {
		t.Fatalf("exit status must show -1, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsSelectAliasKeepsNativeExit(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell native pipeline behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "echo native-failed & exit /b 7" | select -First 5`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode != 7 {
		t.Fatalf("select -First must keep a real native exit, got %#v", result)
	}
}

func TestExecuteCodingBashWindowsSelectFirstKeepsLaterNativeExit(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell native pipeline behavior is Windows-specific")
	}

	// The exit runs only after the loop. Without -Wait, Select-Object kills
	// cmd while it is still printing and $LASTEXITCODE stays -1, so the 7
	// never happens. A one-line producer that exits 7 does not catch this.
	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "(for /L %i in (1,1,2000) do @echo line%i) & exit /b 7" | select -First 2`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode != 7 {
		t.Fatalf("select -First must keep the exit reached after the kept lines, got %#v", result)
	}
	if !strings.Contains(result.Text, "line1") || strings.Contains(result.Text, "line3") {
		t.Fatalf("select -First must keep only the requested lines, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsIndexEarlyStopSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell pipeline stop behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "for /L %i in (1,1,4000) do @echo line%i" | Select-Object -Index 0`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("Select-Object -Index must not report the killed producer's -1, got %#v", result)
	}
	if !strings.Contains(result.Text, "line1") || strings.Contains(result.Text, "line2") {
		t.Fatalf("Select-Object -Index must keep only the selected line, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsVariableFirstSucceeds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell pipeline stop behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `$n = 1; cmd /c "for /L %i in (1,1,4000) do @echo line%i" | Select-Object -First $n`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("Select-Object -First $n must not report the killed producer's -1, got %#v", result)
	}
	if !strings.Contains(result.Text, "line1") || strings.Contains(result.Text, "line2") {
		t.Fatalf("Select-Object -First $n must keep only the requested line, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsLastStillReturnsTail(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell Select-Object -Last is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `1..4 | Select-Object -Last 1`,
	}, nil)

	if result.Kind != codingCommandResultOK || result.ExitCode != 0 {
		t.Fatalf("Select-Object -Last must still return the tail, got %#v", result)
	}
	if !strings.Contains(result.Text, "4") {
		t.Fatalf("Select-Object -Last output = %q, want 4", result.Text)
	}

	native := executeCodingBash(map[string]interface{}{
		"command": `cmd /c "echo A& echo B& echo C& exit /b 7" | Select-Object -Last 1`,
	}, nil)
	if native.Kind != codingCommandResultExitError || native.ExitCode != 7 {
		t.Fatalf("Select-Object -Last must keep the producer's exit, got %#v", native)
	}
	if !strings.Contains(native.Text, "C") || strings.Contains(native.Text, "A") {
		t.Fatalf("Select-Object -Last output = %q, want the tail only", native.Text)
	}
}

func TestCodingObservedExitCodeMapsWindowsUnsignedNegativeOne(t *testing.T) {
	cases := []struct {
		name string
		in   int
		want int
	}{
		{name: "negative-one", in: int(^uint32(0)), want: -1},
		{name: "access-violation", in: int(uint32(0xC0000005)), want: -1073741819},
		{name: "int32-min", in: int(uint32(0x80000000)), want: -2147483648},
		{name: "ordinary", in: 7, want: 7},
		{name: "zero", in: 0, want: 0},
		{name: "below-sign-bit", in: 65535, want: 65535},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := codingObservedExitCode(tc.in)
			want := tc.in
			if runtime.GOOS == "windows" {
				want = tc.want
			}
			if got != want {
				t.Fatalf("codingObservedExitCode(%d) = %d, want %d", tc.in, got, want)
			}
		})
	}
}

func TestExecuteCodingBashWindowsNativeNTStatusStaysSigned(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows process status is a uint32")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `cmd /c exit -1073741819`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode != -1073741819 {
		t.Fatalf("NTSTATUS must stay the signed shell status, got %#v", result)
	}
	if !strings.Contains(result.Text, "command exited with code -1073741819") {
		t.Fatalf("exit status must show the signed code, got %q", result.Text)
	}
}

func TestExecuteCodingBashWindowsCmdletErrorFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell cmdlet error behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `Get-Item -LiteralPath "__codex_missing_file_for_test__"`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode == 0 {
		t.Fatalf("cmdlet error should fail, got %#v", result)
	}
}

func TestExecuteCodingBashWindowsPipedCmdletErrorFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell cmdlet pipeline behavior is Windows-specific")
	}

	result := executeCodingBash(map[string]interface{}{
		"command": `Get-Item -LiteralPath "__codex_missing_file_for_test__" 2>&1 | Select-Object -First 5`,
	}, nil)

	if result.Kind != codingCommandResultExitError || result.ExitCode == 0 {
		t.Fatalf("piped cmdlet error should fail, got %#v", result)
	}
}

func TestCodingSubAgentEmitsVerificationSummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 8, Title: "Verify parser"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitVerificationSummaryEvent("failed", "go test ./gui failed\nfull output", 2)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"verification_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T8"`) ||
		!strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, `"summary":"go test ./gui failed"`) ||
		!strings.Contains(joined, `"count":2`) {
		t.Fatalf("expected structured verification progress, got %#v", progress)
	}
}

func TestSubAgentEventSummaryLinePrefersDiagnostics(t *testing.T) {
	tests := []struct {
		name    string
		summary string
		want    string
	}{
		{
			name:    "markdown heading",
			summary: "## 质量审计\n- FAIL command: go test ./gui -> panic: nil parser",
			want:    "- FAIL command: go test ./gui -> panic: nil parser",
		},
		{
			name:    "english header",
			summary: "Verification summary:\npytest tests failed: AssertionError",
			want:    "pytest tests failed: AssertionError",
		},
		{
			name:    "chinese header",
			summary: "命令摘要：\nFAIL bash: npm test -> TypeError: missing config",
			want:    "FAIL bash: npm test -> TypeError: missing config",
		},
		{
			name:    "single line",
			summary: "verification not run",
			want:    "verification not run",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := subAgentEventSummaryLine(tt.summary); got != tt.want {
				t.Fatalf("subAgentEventSummaryLine() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCodingSubAgentEmitsExplorationSummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 9, Title: "Explore parser"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitExplorationSummaryEvent("explored", "searched before editing\nfull detail", 2)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"exploration_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T9"`) ||
		!strings.Contains(joined, `"outcome":"explored"`) ||
		!strings.Contains(joined, `"summary":"searched before editing"`) ||
		!strings.Contains(joined, `"count":2`) {
		t.Fatalf("expected structured exploration progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsGuardrailSummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 10, Title: "Guard edits"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitGuardrailSummaryEvent([]CodingSubAgentGuardrailViolation{
		{Tool: "bash", Category: "git", Summary: "refused dangerous command\nfull detail"},
		{Tool: "read_file", Category: "scope", Summary: "outside project"},
	})

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"guardrail_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T10"`) ||
		!strings.Contains(joined, `"outcome":"blocked"`) ||
		!strings.Contains(joined, `"summary":"blocked | bash | category:git | refused dangerous command"`) ||
		!strings.Contains(joined, `"count":2`) {
		t.Fatalf("expected structured guardrail progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsGuardrailSummaryEventCountsLateBlocks(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 10, Title: "Guard many edits"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	violations := make([]CodingSubAgentGuardrailViolation, 0, codingSubAgentResultAuditMax+1)
	for i := 0; i < codingSubAgentResultAuditMax; i++ {
		violations = append(violations, CodingSubAgentGuardrailViolation{
			Tool:     "read_file",
			Category: codingSubAgentGuardrailCategoryScope,
			Path:     fmt.Sprintf("../outside-%02d.go", i),
			Summary:  "outside project",
		})
	}
	violations = append(violations, CodingSubAgentGuardrailViolation{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryGit,
		Command:  "git reset --hard",
		Summary:  "late destructive git command",
	})
	cb.emitGuardrailSummaryEvent(violations)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"outcome":"blocked"`) ||
		!strings.Contains(joined, fmt.Sprintf(`"count":%d`, codingSubAgentResultAuditMax+1)) ||
		!strings.Contains(joined, `"summary":"blocked | bash | category:git | late destructive git command"`) {
		t.Fatalf("late high-risk guardrail block should remain visible in summary event, got %#v", progress)
	}
}
func TestCodingSubAgentEmitsCommandSummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 11, Title: "Run commands"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitCommandSummaryEvent([]CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"},
		{Command: "npm test", Succeeded: false},
	})

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"command_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T11"`) ||
		!strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, `"summary":"2 bash commands run, 1 failed: npm test"`) ||
		!strings.Contains(joined, `"count":2`) {
		t.Fatalf("expected structured command progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsCommandSummaryEventCountsLateFailures(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 11, Title: "Run many commands"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	commands := make([]CodingSubAgentCommandResult, 0, codingSubAgentResultAuditMax+1)
	for i := 0; i < codingSubAgentResultAuditMax; i++ {
		commands = append(commands, CodingSubAgentCommandResult{Command: fmt.Sprintf("echo ok-%02d", i), Succeeded: true})
	}
	commands = append(commands, CodingSubAgentCommandResult{Command: "npm test", Succeeded: false})
	cb.emitCommandSummaryEvent(commands)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, fmt.Sprintf(`"count":%d`, codingSubAgentResultAuditMax+1)) ||
		!strings.Contains(joined, "npm test") {
		t.Fatalf("late command failure should remain visible in summary event, got %#v", progress)
	}
}
func TestCodingSubAgentEmitsFileActivitySummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 12, Title: "Touch files"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitFileActivitySummaryEvent(
		[]string{"a.go", "b.go", "a.go"},
		[]string{"b.go"},
		[]string{"c.go"},
	)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"file_activity_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T12"`) ||
		!strings.Contains(joined, `"outcome":"changed"`) ||
		!strings.Contains(joined, `"detail":"read 2 / modified 1 / created 1"`) ||
		!strings.Contains(joined, `"summary":"read 2 / modified 1 / created 1; changed: b.go, c.go"`) ||
		!strings.Contains(joined, `"count":4`) ||
		!strings.Contains(joined, `"files":["`) {
		t.Fatalf("expected structured file activity progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsQualitySummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 13, Title: "Quality gate"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitQualitySummaryEvent("missing", "missing", false, []string{"main.go"}, nil, nil, 0, nil, nil)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"quality_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T13"`) ||
		!strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, `"summary":"no exploration before existing-file edits; verification not run; diff not checked"`) ||
		!strings.Contains(joined, `"count":3`) {
		t.Fatalf("expected structured quality progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsPrecomputedQualitySummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 14, Title: "Quality warning"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitQualitySummaryEventWithAudit(codingSubAgentQualityWarning, "1 dynamic tool failed: call_mcp_tool browser/screenshot -> browser closed", 1)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"quality_summary"`) ||
		!strings.Contains(joined, `"task_id":"T14"`) ||
		!strings.Contains(joined, `"outcome":"warning"`) ||
		!strings.Contains(joined, `"summary":"1 dynamic tool failed: call_mcp_tool browser/screenshot -\u003e browser closed"`) ||
		!strings.Contains(joined, `"count":1`) {
		t.Fatalf("expected precomputed structured quality progress, got %#v", progress)
	}
}

func TestCodingSubAgentSummaryEventsSkipGenericHeaders(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 15, Title: "Quality diagnostics"},
		subagent: &CodingSubAgent{
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitQualitySummaryEventWithAudit(codingSubAgentQualityFailed, "## 质量审计\nverification not run after last edit", 1)
	cb.emitVerificationSummaryEvent(codingSubAgentQualityFailed, "Verification summary:\ngo test ./gui failed: panic: nil parser", 1)
	cb.emitGuardrailSummaryEvent([]CodingSubAgentGuardrailViolation{{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryGit,
		Summary:  "Guardrail summary:\nrefused destructive git command",
	}})

	joined := strings.Join(progress, "\n")
	for _, want := range []string{
		`"summary":"verification not run after last edit"`,
		`"summary":"go test ./gui failed: panic: nil parser"`,
		`"summary":"blocked | bash | category:git | refused destructive git command"`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected diagnostic summary %s, got %#v", want, progress)
		}
	}
	if strings.Contains(joined, `"summary":"## 质量审计"`) || strings.Contains(joined, `"summary":"Verification summary:"`) {
		t.Fatalf("generic summary header should not be emitted as the visible event summary, got %#v", progress)
	}
}

func TestCodingSubAgentTrackFileEmitsDiffUpdatedEvent(t *testing.T) {
	var progress []string
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 4, Title: "Update parser"},
		subagent: &CodingSubAgent{
			projectPath: project,
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.trackFile(filepath.Join(project, "parser.go"))

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, "Coding Agent Event:") ||
		!strings.Contains(joined, `"event":"diff_updated"`) ||
		!strings.Contains(joined, `"phase":"running"`) ||
		!strings.Contains(joined, `"task_id":"T4"`) ||
		!strings.Contains(joined, `"detail":"Edited parser.go"`) {
		t.Fatalf("expected structured diff_updated progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsDiffSummaryEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 5, Title: "Summarize diff"},
		subagent: &CodingSubAgent{
			projectPath: t.TempDir(),
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitDiffSummaryEvent([]string{"b.go", "a.go"}, []string{"new.go"}, "diff --git a/a.go b/a.go\n+changed")

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, "Coding Agent Event:") ||
		!strings.Contains(joined, `"event":"diff_summary"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T5"`) ||
		!strings.Contains(joined, `"count":3`) ||
		!strings.Contains(joined, `"files":["a.go","b.go","new.go"]`) ||
		!strings.Contains(joined, `"detail":"3 files | 1 created | diff --git a/a.go b/a.go"`) {
		t.Fatalf("expected structured diff_summary progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsDiffCheckEvent(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 6, Title: "Check diff"},
		subagent: &CodingSubAgent{
			projectPath: t.TempDir(),
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitDiffCheckEvent(true, "diff --git a/a.go b/a.go\n+changed", 1)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"diff_check"`) ||
		!strings.Contains(joined, `"phase":"result"`) ||
		!strings.Contains(joined, `"task_id":"T6"`) ||
		!strings.Contains(joined, `"outcome":"checked"`) ||
		!strings.Contains(joined, `"summary":"diff --git a/a.go b/a.go"`) ||
		!strings.Contains(joined, `"count":1`) {
		t.Fatalf("expected structured diff_check progress, got %#v", progress)
	}
}

func TestCodingSubAgentEmitsFailedDiffCheckEventForModifiedFiles(t *testing.T) {
	var progress []string
	cb := &codingSubAgentCallbacks{
		task: &TaskItem{Index: 6, Title: "Check diff failure"},
		subagent: &CodingSubAgent{
			projectPath: t.TempDir(),
			onProgress: func(text string) {
				progress = append(progress, text)
			},
		},
	}

	cb.emitDiffCheckEvent(false, "git diff failed: not a repository", 1)

	joined := strings.Join(progress, "\n")
	if !strings.Contains(joined, `"event":"diff_check"`) ||
		!strings.Contains(joined, `"outcome":"failed"`) ||
		!strings.Contains(joined, `"summary":"git diff failed: not a repository"`) ||
		!strings.Contains(joined, `"count":1`) {
		t.Fatalf("expected failed diff_check progress for modified files, got %#v", progress)
	}
}
func TestCodingSubAgentRejectedBashTracksCommandAndGuardrail(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: project},
	}

	result := cb.ExecuteTool("bash", `{"command":"Set-Content src\\a.go x"}`)
	if !strings.Contains(result, "拒绝执行") && !strings.Contains(result, "鎷掔粷鎵ц") {
		t.Fatalf("expected rejected bash result, got %q", result)
	}
	commands := cb.getCommandsRun()
	if len(commands) != 1 || commands[0].Command != "Set-Content src\\a.go x" || commands[0].Succeeded {
		t.Fatalf("expected failed command audit record, got %#v", commands)
	}
	violations := cb.getGuardrailViolations()
	if len(violations) != 1 || violations[0].Tool != "bash" || violations[0].Category != "shell_write" {
		t.Fatalf("expected shell_write guardrail audit record, got %#v", violations)
	}
}

func TestCodingSubAgentRequiresReadBeforeModify(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "target.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cb := &codingSubAgentCallbacks{}
	if msg := cb.requireReadBeforeModify(path, "edit_file"); msg == "" {
		t.Fatal("expected edit_file to require read_file first")
	}

	cb.trackReadFile(path)
	if msg := cb.requireReadBeforeModify(path, "edit_file"); msg != "" {
		t.Fatalf("expected edit_file to be allowed after read_file, got %q", msg)
	}
}

func TestCodingSubAgentRejectsModifyAfterExternalFileChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "target.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cb := &codingSubAgentCallbacks{}
	cb.trackReadFile(path)

	if err := os.WriteFile(path, []byte("package changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if msg := cb.requireReadBeforeModify(path, "edit_file"); !strings.Contains(msg, "已变化") ||
		!strings.Contains(msg, "read_file 时 size=") ||
		!strings.Contains(msg, "当前 size=") ||
		!strings.Contains(msg, fmt.Sprintf("read_file(path=%q)", path)) ||
		!strings.Contains(msg, "重新应用最小编辑") {
		t.Fatalf("expected actionable external change warning, got %q", msg)
	}

	cb.refreshFileSnapshot(path)
	if msg := cb.requireReadBeforeModify(path, "edit_file"); msg != "" {
		t.Fatalf("expected modify to be allowed after snapshot refresh, got %q", msg)
	}
}

func TestCodegraphBodyCountsAsReadSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snake.cpp")
	if err := os.WriteFile(path, []byte("static void playTone() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{}
	cb.noteCodegraphReadSnapshots(dir, "## playTone (function)\n\n**Location:** snake.cpp:1\n\n```cpp\n1\tstatic void playTone() {}\n```\n")
	if msg := cb.requireReadBeforeModify(path, "edit_file"); msg != "" {
		t.Fatalf("codegraph body should allow the edit, got %q", msg)
	}
	mapOnly := &codingSubAgentCallbacks{}
	mapOnly.noteCodegraphReadSnapshots(dir, "Symbol map for snake.cpp.\n### Symbols\n- playTone — 1")
	if msg := mapOnly.requireReadBeforeModify(path, "edit_file"); msg == "" {
		t.Fatal("a symbol map must still require read_file")
	}
	callOnly := &codingSubAgentCallbacks{}
	callOnly.noteCodegraphReadSnapshots(dir, "## drawScene (function)\n\n**Location:** snake.cpp:1247\n\n```cpp\n1247\tdrawScene(mem);\n```\n")
	if msg := callOnly.requireReadBeforeModify(path, "edit_file"); msg == "" {
		t.Fatal("a call site must not count as reading the file")
	}
}

func TestCanonicalCodingPathKeyNormalizesWindowsCase(t *testing.T) {
	if got, want := canonicalCodingPathKey(`C:\Repo\App\MAIN.go`), "c:/repo/app/main.go"; got != want {
		t.Fatalf("Windows drive path key = %q, want %q", got, want)
	}
	if got, want := canonicalCodingPathKey(`\\Server\Share\Repo\MAIN.go`), "//server/share/repo/main.go"; got != want {
		t.Fatalf("Windows UNC path key = %q, want %q", got, want)
	}
	if got, want := canonicalCodingPathKey(`src/Main.go`), "src/Main.go"; got != want {
		t.Fatalf("relative path key should preserve case, got %q want %q", got, want)
	}
}

func TestCodingSubAgentSnapshotCanonicalizesSymlinkPath(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.MkdirAll(realDir, 0755); err != nil {
		t.Fatal(err)
	}
	realPath := filepath.Join(realDir, "target.go")
	if err := os.WriteFile(realPath, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink not available: %v", err)
	}
	linkPath := filepath.Join(linkDir, "target.go")

	cb := &codingSubAgentCallbacks{}
	cb.trackReadFile(linkPath)
	if msg := cb.requireReadBeforeModify(realPath, "edit_file"); msg != "" {
		t.Fatalf("expected real path write to match symlink read snapshot, got %q", msg)
	}

	if err := os.WriteFile(realPath, []byte("package changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if msg := cb.requireReadBeforeModify(linkPath, "edit_file"); msg == "" {
		t.Fatal("expected symlink path to detect external change")
	}
}

func TestCodingSubAgentWriteFileRequiresReadOnlyForExistingFiles(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(existing, []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cb := &codingSubAgentCallbacks{}
	if msg := cb.requireReadBeforeWriteExisting(existing, nil); msg == "" {
		t.Fatal("expected write_file on existing file to require read_file first")
	}

	cb.trackReadFile(existing)
	if msg := cb.requireReadBeforeWriteExisting(existing, nil); msg != "" {
		t.Fatalf("expected write_file on existing file to be allowed after read_file, got %q", msg)
	}

	newFile := filepath.Join(dir, "new.txt")
	if msg := cb.requireReadBeforeWriteExisting(newFile, nil); msg != "" {
		t.Fatalf("expected write_file on new file to be allowed, got %q", msg)
	}
}

func TestCodingSubAgentRejectsWriteFileAfterExternalFileChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "target.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cb := &codingSubAgentCallbacks{}
	cb.trackReadFile(path)
	if err := os.WriteFile(path, []byte("package changed\n"), 0644); err != nil {
		t.Fatal(err)
	}

	msg := cb.requireReadBeforeWriteExisting(path, map[string]interface{}{"content": "package overwrite\n"})
	if !strings.Contains(msg, "已变化") ||
		!strings.Contains(msg, "read_file 时 size=") ||
		!strings.Contains(msg, "当前 size=") ||
		!strings.Contains(msg, fmt.Sprintf("read_file(path=%q)", path)) {
		t.Fatalf("expected actionable stale write_file snapshot warning, got %q", msg)
	}
}
func TestCodingSubAgentWriteFileAllowsTestReportAppend(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "TEST_REPORT.md")
	if err := os.WriteFile(report, []byte("existing\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{}
	if msg := cb.requireReadBeforeWriteExisting(report, map[string]interface{}{"mode": "append"}); msg != "" {
		t.Fatalf("expected TEST_REPORT.md append to be allowed without read_file, got %q", msg)
	}
	if msg := cb.requireReadBeforeWriteExisting(report, map[string]interface{}{"mode": "overwrite"}); msg == "" {
		t.Fatal("expected TEST_REPORT.md overwrite to still require read_file")
	}
}

func TestCodingFileToolExecutionReturnsStructuredOutcome(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.go")
	writeResult := executeCodingWriteFile(map[string]interface{}{
		"path":    file,
		"content": "package main\nfunc main() {}\n",
	})
	if writeResult.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("write outcome = %q, text=%q", writeResult.Outcome, writeResult.Text)
	}
	readResult := executeCodingReadFile(map[string]interface{}{"path": file})
	if readResult.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("read outcome = %q, text=%q", readResult.Outcome, readResult.Text)
	}
	editResult := executeCodingEditFile(map[string]interface{}{
		"path":       file,
		"old_string": "func main() {}",
		"new_string": "func main() { println(\"ok\") }",
	})
	if editResult.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("edit outcome = %q, text=%q", editResult.Outcome, editResult.Text)
	}
	missingPath := executeCodingWriteFile(map[string]interface{}{"content": "x"})
	if missingPath.Outcome != codingToolOutcomeFailed {
		t.Fatalf("missing path outcome = %q", missingPath.Outcome)
	}
	missingReplacement := executeCodingEditFile(map[string]interface{}{
		"path":       file,
		"old_string": "not present",
		"new_string": "replacement",
	})
	if missingReplacement.Outcome != codingToolOutcomeFailed {
		t.Fatalf("missing replacement outcome = %q", missingReplacement.Outcome)
	}
}

func TestExecuteCodingReadFileHonorsIntegerArgumentTypes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\nthree\nfour"), 0644); err != nil {
		t.Fatal(err)
	}

	fromStart := executeCodingReadFile(map[string]interface{}{
		"path":       file,
		"start_line": 1,
		"lines":      2,
	})
	if fromStart.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("start-line read outcome = %q, text=%q", fromStart.Outcome, fromStart.Text)
	}
	if !strings.Contains(fromStart.Text, "   1 | one") || !strings.Contains(fromStart.Text, "Next start_line=3") {
		t.Fatalf("expected explicit start_line=1 to return numbered chunk, got %q", fromStart.Text)
	}

	tail := executeCodingReadFile(map[string]interface{}{
		"path":   file,
		"offset": int64(2),
	})
	if tail.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("tail read outcome = %q, text=%q", tail.Outcome, tail.Text)
	}
	if !strings.Contains(tail.Text, "showing last 2 of 4 lines") || !strings.Contains(tail.Text, "three\nfour") {
		t.Fatalf("expected int64 offset to return tail content, got %q", tail.Text)
	}
}

func TestExecuteCodingReadFileCapsExplicitLineLimit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "large.txt")
	var b strings.Builder
	for i := 1; i <= codingSubAgentReadFileExplicitMaxLines+105; i++ {
		fmt.Fprintf(&b, "line-%04d\n", i)
	}
	if err := os.WriteFile(file, []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}

	result := executeCodingReadFile(map[string]interface{}{
		"path":       file,
		"start_line": 1,
		"lines":      codingSubAgentReadFileExplicitMaxLines + 10000,
	})
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("large explicit read outcome = %q, text=%q", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "line-2000") || strings.Contains(result.Text, "line-2001") {
		t.Fatalf("explicit read should be capped at %d lines, got tail %q", codingSubAgentReadFileExplicitMaxLines, lastNRunesForTest(result.Text, 500))
	}
	if !strings.Contains(result.Text, "Next start_line=2001") {
		t.Fatalf("capped explicit read should guide continuation, got %q", lastNRunesForTest(result.Text, 500))
	}
}

func TestExecuteCodingReadFileHonorsEndLine(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "ci.yml")
	var b strings.Builder
	for i := 1; i <= 264; i++ {
		fmt.Fprintf(&b, "line-%03d\n", i)
	}
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// Explicit start_line + end_line returns only the requested inclusive slice.
	res := executeCodingReadFile(map[string]interface{}{
		"path":       file,
		"start_line": 155,
		"end_line":   210,
	})
	if res.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("range read outcome = %q, text=%q", res.Outcome, res.Text)
	}
	if !strings.Contains(res.Text, " 155 | line-155") || !strings.Contains(res.Text, " 210 | line-210") {
		t.Fatalf("range read missing boundaries, got %q", res.Text)
	}
	if strings.Contains(res.Text, "line-211") || strings.Contains(res.Text, "line-154") {
		t.Fatalf("range read leaked lines outside 155..210: %q", res.Text)
	}
	if !strings.Contains(res.Text, "showing 155-210. Next start_line=211") {
		t.Fatalf("range read missing continuation hint, got %q", lastNRunesForTest(res.Text, 200))
	}

	// end_line without start_line reads 1..end_line instead of returning an overview.
	head := executeCodingReadFile(map[string]interface{}{
		"path":     file,
		"end_line": 20,
	})
	if head.Outcome != codingToolOutcomeSuccess || !strings.Contains(head.Text, "   1 | line-001") || !strings.Contains(head.Text, "  20 | line-020") || strings.Contains(head.Text, "line-021") {
		t.Fatalf("end_line-only read = (%q, %q), want lines 1..20", head.Outcome, head.Text)
	}

	// end_line < start_line fails cleanly.
	bad := executeCodingReadFile(map[string]interface{}{
		"path":       file,
		"start_line": 50,
		"end_line":   10,
	})
	if bad.Outcome != codingToolOutcomeFailed {
		t.Fatalf("inverted range outcome = %q, want failed", bad.Outcome)
	}
}

func lastNRunesForTest(text string, n int) string {
	runes := []rune(text)
	if n <= 0 || len(runes) <= n {
		return text
	}
	return string(runes[len(runes)-n:])
}

func TestExecuteCodingEditLinesHonorsIntegerArgumentTypes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\nthree\n"), 0644); err != nil {
		t.Fatal(err)
	}

	result := executeCodingEditLines(map[string]interface{}{
		"path":       file,
		"operation":  "replace",
		"start_line": json.Number("2"),
		"end_line":   int64(2),
		"content":    "TWO",
	})
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("edit_lines outcome = %q, text=%q", result.Outcome, result.Text)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "one\nTWO\nthree\n"; got != want {
		t.Fatalf("edited content = %q, want %q", got, want)
	}
}
func TestCodingSubAgentRejectsWritesOutsideProjectPath(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	prefixSibling := filepath.Join(root, "project-other", "file.txt")

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	if msg := cb.requireProjectWriteScope(filepath.Join(project, "main.go")); msg.rejected() {
		t.Fatalf("expected project file to be allowed, got %q", msg.String())
	}
	if msg := cb.requireProjectWriteScope(outside); msg.argument || !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("expected outside file to be rejected, got %q", msg.String())
	}
	if msg := cb.requireProjectWriteScope(prefixSibling); msg.argument || !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("expected prefix sibling to be rejected, got %q", msg.String())
	}
}

func TestCodingSubAgentRejectsWriteThroughSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "linked-outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not available: %v", err)
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	if msg := cb.requireProjectWriteScope(filepath.Join(link, "new.go")); !msg.rejected() || msg.argument {
		t.Fatalf("expected symlink escape write to be rejected, got %q", msg.String())
	}
}

func TestCodingSubAgentRejectsReadsOutsideProjectPath(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	inside := filepath.Join(project, "sub", "main.go")
	outside := filepath.Join(root, "outside.go")
	prefixSibling := filepath.Join(root, "project-other", "main.go")
	for _, file := range []string{inside, outside, prefixSibling} {
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	if msg := cb.requireProjectReadScope(inside, "read_file"); msg.rejected() {
		t.Fatalf("expected project read path to be allowed, got %q", msg.String())
	}
	if msg := cb.requireProjectReadScope(outside, "read_file"); msg.argument || !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("expected outside read path to be rejected, got %q", msg.String())
	}
	if msg := cb.requireProjectReadScope(prefixSibling, "ripgrep"); msg.argument || !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("expected prefix sibling read path to be rejected, got %q", msg.String())
	}
}

func TestCodingSubAgentRejectsCommandAndDiffOutsideProjectPath(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	inside := filepath.Join(project, "sub")
	outside := filepath.Join(root, "outside")
	prefixSibling := filepath.Join(root, "project-other")
	for _, dir := range []string{inside, outside, prefixSibling} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	if msg := cb.requireProjectWorkingDirScope(inside); msg.rejected() {
		t.Fatalf("expected project command working dir to be allowed, got %q", msg.String())
	}
	if msg := cb.requireProjectWorkingDirScope(outside); msg.argument || !strings.Contains(msg.String(), "项目目录外执行命令") {
		t.Fatalf("expected outside command dir to be rejected, got %q", msg.String())
	}
	if msg := cb.requireProjectWorkingDirScope(prefixSibling); msg.argument || !strings.Contains(msg.String(), "项目目录外执行命令") {
		t.Fatalf("expected prefix sibling command dir to be rejected, got %q", msg.String())
	}

	if msg := cb.requireProjectDiffScope(inside); msg.rejected() {
		t.Fatalf("expected project diff path to be allowed, got %q", msg.String())
	}
	if msg := cb.requireProjectDiffScope(outside); msg.argument || !strings.Contains(msg.String(), "项目目录外的 diff") {
		t.Fatalf("expected outside diff path to be rejected, got %q", msg.String())
	}
}

func TestCodingSubAgentFilesModifiedAreRelativeAndSorted(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	cb.trackFile(filepath.Join(project, "z.go"))
	cb.trackFile(filepath.Join(project, "sub", "a.go"))
	files := cb.getFilesModified()
	want := []string{"sub/a.go", "z.go"}
	if len(files) != len(want) {
		t.Fatalf("files len = %d, want %d: %#v", len(files), len(want), files)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Fatalf("files[%d] = %q, want %q; all=%#v", i, files[i], want[i], files)
		}
	}
}

func TestCodingSubAgentFilesCreatedAreRelativeAndSorted(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	cb.trackCreatedFile(filepath.Join(project, "z.go"))
	cb.trackCreatedFile(filepath.Join(project, "sub", "a.go"))
	files := cb.getFilesCreated()
	want := []string{"sub/a.go", "z.go"}
	if len(files) != len(want) {
		t.Fatalf("files len = %d, want %d: %#v", len(files), len(want), files)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Fatalf("files[%d] = %q, want %q; all=%#v", i, files[i], want[i], files)
		}
	}
}

func TestCodingSubAgentFilesReadAreRelativeAndSorted(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	a := filepath.Join(project, "sub", "a.go")
	z := filepath.Join(project, "z.go")
	if err := os.WriteFile(a, []byte("package sub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(z, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	cb.trackReadFile(z)
	cb.trackReadFile(a)
	files := cb.getFilesRead()
	want := []string{"sub/a.go", "z.go"}
	if len(files) != len(want) {
		t.Fatalf("files len = %d, want %d: %#v", len(files), len(want), files)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Fatalf("files[%d] = %q, want %q; all=%#v", i, files[i], want[i], files)
		}
	}
}

func TestCodingFileExistsOnlyReturnsTrueForFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	if !codingFileExists(file) {
		t.Fatalf("expected codingFileExists(%q) to be true", file)
	}
	if codingFileExists(dir) {
		t.Fatalf("expected codingFileExists(%q) to be false for directory", dir)
	}
	if codingFileExists(filepath.Join(dir, "missing.txt")) {
		t.Fatal("expected missing file to return false")
	}
}

func TestIsPathWithinDir(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	ok, err := isPathWithinDir(filepath.Join(project, "sub", "file.go"), project)
	if err != nil || !ok {
		t.Fatalf("expected path inside dir, ok=%v err=%v", ok, err)
	}
	ok, err = isPathWithinDir(filepath.Join(root, "project2", "file.go"), project)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("expected sibling prefix path to be outside dir")
	}
	ok, err = isPathWithinDir(filepath.Join(project, "sub", "new", "file.go"), project)
	if err != nil || !ok {
		t.Fatalf("expected missing child path inside dir, ok=%v err=%v", ok, err)
	}
}

func TestSSHLocalPathThroughFileDoesNotFailTheTask(t *testing.T) {
	project := t.TempDir()
	blocker := filepath.Join(project, "_sync_server")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project, fullEnvironment: true}}
	payload, err := json.Marshal(map[string]string{
		"action":      "download",
		"session_id":  "s",
		"local_path":  filepath.Join("_sync_server", "out.txt"),
		"remote_path": "/tmp/out.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := cb.executeToolWithOutcome("ssh", string(payload))
	if got.Outcome != codingToolOutcomeFailed {
		t.Fatalf("outcome = %s, want a retryable failure", got.Outcome)
	}
	if strings.Contains(got.Text, "无法确认") || strings.Contains(got.Text, "guardrail") {
		t.Fatalf("file component must not be an unresolved scope block: %s", got.Text)
	}
	if !strings.Contains(got.Text, "不是目录") || !strings.Contains(got.Text, "_sync_server") {
		t.Fatalf("expected a directory component error, got %s", got.Text)
	}
	if violations := cb.getGuardrailViolations(); len(violations) != 0 {
		t.Fatalf("path shape error recorded a guardrail: %#v", violations)
	}
	status, errMsg := applySubAgentGuardrailOutcome(TaskExecPassed, "", cb.getGuardrailViolations())
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("task outcome = %s %q", status, errMsg)
	}

	missing := cb.executeToolWithOutcome("ssh", `{"action":"download","session_id":"s","local_path":"_sync_missing/out.txt","remote_path":"/tmp/out.txt"}`)
	if strings.Contains(missing.Text, "不是目录") || strings.Contains(missing.Text, "无法确认") {
		t.Fatalf("missing directory must stay in scope: %s", missing.Text)
	}
}

func TestCodingOpenedDirectory(t *testing.T) {
	dir := t.TempDir()
	final, isDir := codingOpenedDirectory(dir)
	if !isDir || final == "" {
		t.Fatalf("directory = %q isDir=%v", final, isDir)
	}
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if final, isDir := codingOpenedDirectory(file); isDir || final != "" {
		t.Fatalf("file = %q isDir=%v", final, isDir)
	}
	child := filepath.Join(file, "out.txt")
	ok, err := isPathWithinDir(child, dir)
	var arg codingPathArgumentError
	if err == nil || ok || !errors.As(err, &arg) || !strings.Contains(arg.Component, "note.txt") {
		t.Fatalf("path through a file = ok=%v err=%v", ok, err)
	}
}

func TestScopeWalkReplyKeepsProjectStopFailClosed(t *testing.T) {
	uncertain := func(err error) string {
		return fmt.Sprintf("无法确认 ssh 本地路径是否位于项目目录内：%s", err.Error())
	}
	component := filepath.Join("proj", "_sync_server")
	reply := codingScopeWalkReply("ssh", codingNotDirectoryError{Component: component}, uncertain)
	if reply.argument || !strings.Contains(reply.String(), "无法确认") || strings.Contains(reply.String(), "不是目录，不能继续访问其下级") {
		t.Fatalf("project stop = %q argument=%v", reply.String(), reply.argument)
	}
	reply = codingScopeWalkReply("ssh", codingPathArgumentError{Component: component}, uncertain)
	if !reply.argument || strings.Contains(reply.String(), "无法确认") || !strings.Contains(reply.String(), "_sync_server") {
		t.Fatalf("target stop = %q argument=%v", reply.String(), reply.argument)
	}
}

func TestSSHProjectPathThroughFileStaysFailClosed(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "_sync_server")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{blocker, filepath.Join(blocker, "qmobjdetv26")} {
		cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project, fullEnvironment: true}}
		payload, err := json.Marshal(map[string]string{
			"action":      "download",
			"session_id":  "s",
			"local_path":  "out.txt",
			"remote_path": "/tmp/out.txt",
		})
		if err != nil {
			t.Fatal(err)
		}
		got := cb.executeToolWithOutcome("ssh", string(payload))
		if got.Outcome != codingToolOutcomeBlocked {
			t.Fatalf("project %s outcome = %s, want a scope block: %s", project, got.Outcome, got.Text)
		}
		if !strings.Contains(got.Text, "无法确认") || strings.Contains(got.Text, "不是目录，不能继续访问其下级") {
			t.Fatalf("project %s must stay unresolved: %s", project, got.Text)
		}
		if len(cb.getGuardrailViolations()) == 0 {
			t.Fatalf("project %s recorded no guardrail", project)
		}
		status, errMsg := applySubAgentGuardrailOutcome(TaskExecPassed, "", cb.getGuardrailViolations())
		if status != TaskExecFailed || errMsg == "" {
			t.Fatalf("project %s task outcome = %s %q", project, status, errMsg)
		}
	}
}

func TestDirectoryLinkFinalPathKeepsContainment(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	real := filepath.Join(project, "real")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "_sync_server")
	if err := os.WriteFile(link, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	requested := filepath.Join(link, "out.txt")
	openAs := func(final string, isDir bool) func(string) (string, bool) {
		return func(path string) (string, bool) {
			if filepath.Clean(path) == filepath.Clean(link) {
				return final, isDir
			}
			return "", false
		}
	}
	got, err := codingFollowReparse(requested, 0, openAs(real, true))
	if err != nil {
		t.Fatal(err)
	}
	ok, err := pathWithinCleanDir(got, project)
	if err != nil || !ok {
		t.Fatalf("in-project final path = %q ok=%v err=%v", got, ok, err)
	}
	got, err = codingFollowReparse(requested, 0, openAs(outside, true))
	if err != nil {
		t.Fatal(err)
	}
	ok, err = pathWithinCleanDir(got, project)
	if err != nil || ok {
		t.Fatalf("outside final path = %q ok=%v err=%v", got, ok, err)
	}
	got, err = codingFollowReparse(requested, 0, openAs(link, true))
	if err != nil {
		t.Fatal(err)
	}
	ok, err = pathWithinCleanDir(got, project)
	if err != nil || !ok {
		t.Fatalf("final path equal to the link = %q ok=%v err=%v", got, ok, err)
	}
	_, err = codingFollowReparse(requested, 0, openAs("", true))
	if err == nil || !strings.Contains(err.Error(), "unresolved directory link") {
		t.Fatalf("unresolved link err=%v", err)
	}
	var arg codingPathArgumentError
	if errors.As(err, &arg) {
		t.Fatal("an unresolved directory link must stay fail-closed")
	}
}

func TestPathThroughInsideJunctionStaysInProject(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	sub := filepath.Join(project, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "_sync_server")
	makeCodingJunction(t, link, sub)
	ok, err := isPathWithinDir(filepath.Join(link, "out.txt"), project)
	if err != nil || !ok {
		t.Fatalf("child of an in-project junction = ok=%v err=%v", ok, err)
	}
}

func TestCodingVolumeNamesIgnoreExtendedPrefixAndEmptyVolumes(t *testing.T) {
	if codingVolumeNamesDiffer("foo", "bar") {
		t.Fatal("paths without a volume are not a cross-volume pair")
	}
	if runtime.GOOS != "windows" {
		return
	}
	if codingVolumeNamesDiffer(`D:\test-proga\src\main.cpp`, `D:\test-proga`) {
		t.Fatal("same drive should not differ")
	}
	if codingVolumeNamesDiffer(`c:\test-proga\src\main.cpp`, `C:\test-proga`) {
		t.Fatal("drive-letter case should not differ")
	}
	if !codingVolumeNamesDiffer(`C:\Program Files`, `D:\test-proga`) {
		t.Fatal("different drives should differ")
	}
	if codingVolumeNamesDiffer(`\\?\D:\test-proga\src\main.cpp`, `D:\test-proga`) {
		t.Fatal("extended prefix on the same drive should not differ")
	}
	if codingVolumeNamesDiffer(`\??\D:\test-proga\src\main.cpp`, `D:\test-proga`) {
		t.Fatal(`\??\ prefix on the same drive should not differ`)
	}
	if codingVolumeNamesDiffer(`\\.\D:\test-proga\src\main.cpp`, `D:\test-proga`) {
		t.Fatal(`\\.\ prefix on the same drive should not differ`)
	}
	ok, err := pathWithinCleanDir(`\\?\D:\test-proga\src\main.cpp`, `D:\test-proga`)
	if err != nil || !ok {
		t.Fatalf("extended same-drive path should be inside, ok=%v err=%v", ok, err)
	}
	ok, err = pathWithinCleanDir(`\??\d:\test-proga\src\main.cpp`, `D:\test-proga`)
	if err != nil || !ok {
		t.Fatalf(`\??\ same-drive path should be inside, ok=%v err=%v`, ok, err)
	}
	ok, err = pathWithinCleanDir(`\\.\D:\test-proga\src\main.cpp`, `D:\test-proga`)
	if err != nil || !ok {
		t.Fatalf(`\\.\ same-drive path should be inside, ok=%v err=%v`, ok, err)
	}
	ok, err = pathWithinCleanDir(`\\.\C:\Windows\System32`, `D:\test-proga`)
	if err != nil || ok {
		t.Fatalf(`\\.\ path on another drive should be outside, ok=%v err=%v`, ok, err)
	}
	ok, err = pathWithinCleanDir(`\\?\D:\other\file`, `D:\test-proga`)
	if err != nil || ok {
		t.Fatalf("extended path outside the folder should be outside, ok=%v err=%v", ok, err)
	}
	ok, err = pathWithinCleanDir(`\\server\share\file`, `\\server\share`)
	if err != nil || !ok {
		t.Fatalf("plain UNC child should be inside the share, ok=%v err=%v", ok, err)
	}
	ok, err = pathWithinCleanDir(`\\?\UNC\server\share\file`, `\\server\share`)
	if err != nil || ok {
		t.Fatalf("extended UNC must not be rewritten into the plain share, ok=%v err=%v", ok, err)
	}
	ok, err = pathWithinCleanDir(`D:file`, `D:\test-proga`)
	if err != nil || ok {
		t.Fatalf("drive-relative path should be outside without a Rel error, ok=%v err=%v", ok, err)
	}
	if got, ok := codingStripDrivePrefix(`\\?\D:`, `\\?\`); !ok || got != `D:` {
		t.Fatalf("drive root prefix = %q ok=%v", got, ok)
	}
}

func TestCrossVolumePathIsOutsideAndHonorsFullControlOrAsk(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cross-volume Rel is Windows-specific")
	}
	project := `D:\test-proga`
	outside := `C:\Program Files\Microsoft Visual Studio\2022\Professional\VC\Auxiliary\Build`

	ok, err := pathWithinCleanDir(outside, project)
	if err != nil {
		t.Fatalf("cross-volume path should be outside, not a Rel error: %v", err)
	}
	if ok {
		t.Fatal("cross-volume path should not be inside the project")
	}
	ok, err = isPathWithinDir(outside, project)
	if err != nil || ok {
		t.Fatalf("isPathWithinDir cross-volume = ok=%v err=%v, want false, nil", ok, err)
	}

	fullCalls := 0
	full := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	full.subagent.SetScopeApprovalCallback(func(ScopeApprovalRequest) ScopeApprovalDecision {
		fullCalls++
		return ScopeApprovalDeny
	}, true)
	if msg := full.requireProjectReadScope(outside, "Glob"); msg.rejected() {
		t.Fatalf("完全控制 should allow cross-volume Glob, got %q", msg.String())
	}
	if fullCalls != 0 {
		t.Fatalf("完全控制 should not ask, got %d calls", fullCalls)
	}

	var asked ScopeApprovalRequest
	ask := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	ask.subagent.SetScopeApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		asked = req
		return ScopeApprovalDeny
	}, false)
	msg := ask.requireProjectReadScope(outside, "Glob")
	if !msg.rejected() || msg.argument || strings.Contains(msg.String(), "无法确认") || strings.Contains(msg.String(), "Rel:") {
		t.Fatalf("denied cross-volume read should be a scope rejection, got %q", msg.String())
	}
	if !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("denied cross-volume read should name the project boundary, got %q", msg.String())
	}
	if asked.ToolName != "Glob" || asked.Path != outside || asked.ProjectPath != project {
		t.Fatalf("expected an approval ask for the Glob path, got %#v", asked)
	}

	allow := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	allow.subagent.SetScopeApprovalCallback(func(ScopeApprovalRequest) ScopeApprovalDecision {
		return ScopeApprovalAllowOnce
	}, false)
	if msg := allow.requireProjectReadScope(outside, "Glob"); msg.rejected() {
		t.Fatalf("user allow should pass the cross-volume Glob, got %q", msg.String())
	}

	bare := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	msg = bare.requireProjectReadScope(outside, "Glob")
	if !msg.rejected() || msg.argument || strings.Contains(msg.String(), "Rel:") || strings.Contains(msg.String(), "无法确认") {
		t.Fatalf("missing approval should reject as outside the project, got %q", msg.String())
	}
}

func TestIsPathWithinDirMissingProjectStaysUnresolved(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing-project")
	ok, err := isPathWithinDir(filepath.Join(missing, "main.go"), missing)
	if err == nil || ok {
		t.Fatalf("missing project dir should stay unresolved, ok=%v err=%v", ok, err)
	}
}

func TestPrepareTaskScopeApprovalUnresolvedProjectDoesNotAsk(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing-project")
	inside := filepath.Join(missing, "main.go")
	calls := 0
	ask := func(ScopeApprovalRequest) ScopeApprovalDecision {
		calls++
		return ScopeApprovalAllowOnce
	}
	agent := &CodingSubAgent{
		projectPath:   missing,
		scopeApproval: newScopeApprovalState(ask, false),
	}
	msg := agent.prepareTaskScopeApproval(&TaskItem{Files: []string{inside}})
	if calls != 0 || !strings.Contains(msg, "无法确认") || strings.Contains(msg, "Rel:") {
		t.Fatalf("unresolved project asked or hid the error, calls=%d msg=%q", calls, msg)
	}

	calls = 0
	agent.scopeApproval = newScopeApprovalState(ask, true)
	msg = agent.prepareTaskScopeApproval(&TaskItem{Files: []string{inside}})
	if calls != 0 || !strings.Contains(msg, "无法确认") {
		t.Fatalf("full control resolved an unreadable project, calls=%d msg=%q", calls, msg)
	}

	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	calls = 0
	agent.projectPath = project
	agent.scopeApproval = newScopeApprovalState(ask, false)
	if msg := agent.prepareTaskScopeApproval(&TaskItem{Files: []string{filepath.Join(project, "new.go")}}); msg != "" || calls != 0 {
		t.Fatalf("in-project path should not ask, calls=%d msg=%q", calls, msg)
	}
	outside := filepath.Join(root, "outside", "secret.go")
	msg = agent.prepareTaskScopeApproval(&TaskItem{Files: []string{outside}})
	if calls != 1 || strings.Contains(msg, "无法确认") || strings.Contains(msg, "Rel:") {
		t.Fatalf("outside path should ask, calls=%d msg=%q", calls, msg)
	}
}

func makeCodingJunction(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("junctions are Windows-specific")
	}
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Skipf("junction not available: %v (%s)", err, out)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular == 0 {
		t.Fatalf("expected a directory junction, mode=%v", info.Mode())
	}
}

func TestIsPathWithinDirRejectsJunctionEscape(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	outside := filepath.Join(root, "outside")
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(real, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("outside"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "link")
	makeCodingJunction(t, link, outside)
	linkedProject := filepath.Join(root, "linked-project")
	makeCodingJunction(t, linkedProject, real)

	child := filepath.Join(link, "secret.go")
	ok, err := isPathWithinDir(child, project)
	if err != nil || ok {
		t.Fatalf("junction child = ok=%v err=%v, want false, nil", ok, err)
	}
	ok, err = isPathWithinDir(link, project)
	if err != nil || ok {
		t.Fatalf("junction directory = ok=%v err=%v, want false, nil", ok, err)
	}
	// Win32 collapses ".." before it opens the junction, so this names a file
	// inside the project. The scope check has to agree with that open.
	ok, err = isPathWithinDir(link+`\..\plain.go`, project)
	if err != nil || !ok {
		t.Fatalf("lexical dotdot through a junction = ok=%v err=%v, want true, nil", ok, err)
	}
	ok, err = isPathWithinDir(filepath.Join(project, "new.go"), project)
	if err != nil || !ok {
		t.Fatalf("new file in the project = ok=%v err=%v, want true, nil", ok, err)
	}
	ok, err = isPathWithinDir(filepath.Join(linkedProject, "main.go"), linkedProject)
	if err != nil || !ok {
		t.Fatalf("file through a junction project root = ok=%v err=%v, want true, nil", ok, err)
	}

	calls := 0
	full := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	full.subagent.SetScopeApprovalCallback(func(ScopeApprovalRequest) ScopeApprovalDecision {
		calls++
		return ScopeApprovalDeny
	}, true)
	if msg := full.requireProjectReadScope(child, "read_file"); msg.rejected() {
		t.Fatalf("完全控制 should allow a junction read, got %q", msg.String())
	}
	if calls != 0 {
		t.Fatalf("完全控制 should not ask, got %d calls", calls)
	}

	var asked ScopeApprovalRequest
	ask := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	ask.subagent.SetScopeApprovalCallback(func(req ScopeApprovalRequest) ScopeApprovalDecision {
		asked = req
		return ScopeApprovalDeny
	}, false)
	msg := ask.requireProjectReadScope(child, "read_file")
	if !msg.rejected() || msg.argument || strings.Contains(msg.String(), "无法确认") || !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("denied junction read should be a scope rejection, got %q", msg.String())
	}
	if asked.Path != child {
		t.Fatalf("expected an approval ask for the junction path, got %#v", asked)
	}
}

func TestProjectThroughJunctionKeepsContainment(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	sub := filepath.Join(real, "sub")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	jump := filepath.Join(root, "jump")
	makeCodingJunction(t, jump, real)
	project := filepath.Join(jump, "sub")
	esc := filepath.Join(project, "esc")
	makeCodingJunction(t, esc, outside)

	file := filepath.Join(project, "main.go")
	ok, err := isPathWithinDir(file, project)
	if err != nil || !ok {
		t.Fatalf("file through a junction ancestor = ok=%v err=%v, want true, nil", ok, err)
	}
	ok, err = isPathWithinDir(filepath.Join(project, "new.go"), project)
	if err != nil || !ok {
		t.Fatalf("new file through a junction ancestor = ok=%v err=%v, want true, nil", ok, err)
	}
	escape := filepath.Join(esc, "secret.go")
	ok, err = isPathWithinDir(escape, project)
	if err != nil || ok {
		t.Fatalf("junction escape under a junction ancestor = ok=%v err=%v, want false, nil", ok, err)
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	if got := cb.displayProjectPath(file); got != "main.go" {
		t.Fatalf("display = %q, want main.go", got)
	}
	shown := filepath.ToSlash(cb.displayProjectPath(escape))
	if shown == "esc/secret.go" || !strings.Contains(shown, "outside/secret.go") {
		t.Fatalf("escape display = %q", shown)
	}

	calls := 0
	full := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	full.subagent.SetScopeApprovalCallback(func(ScopeApprovalRequest) ScopeApprovalDecision {
		calls++
		return ScopeApprovalDeny
	}, true)
	if msg := full.requireProjectReadScope(file, "read_file"); msg.rejected() {
		t.Fatalf("in-project file through a junction = %q", msg.String())
	}
	if msg := full.requireProjectReadScope(escape, "read_file"); msg.rejected() {
		t.Fatalf("完全控制 should allow the junction escape, got %q", msg.String())
	}
	if calls != 0 {
		t.Fatalf("完全控制 should not ask, got %d calls", calls)
	}

	ask := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	ask.subagent.SetScopeApprovalCallback(func(ScopeApprovalRequest) ScopeApprovalDecision {
		return ScopeApprovalDeny
	}, false)
	msg := ask.requireProjectReadScope(escape, "read_file")
	if !msg.rejected() || msg.argument || strings.Contains(msg.String(), "无法确认") || !strings.Contains(msg.String(), "项目目录外") {
		t.Fatalf("denied junction escape = %q", msg.String())
	}

	s := newScopeApprovalState(nil, false)
	s.approveDir(project)
	if !s.isApproved(file) || !s.isApproved(filepath.Join(project, "new.go")) {
		t.Fatal("grant through a junction ancestor should cover files in that directory")
	}
	if s.isApproved(escape) {
		t.Fatal("grant must not cover a junction that leaves the directory")
	}
}

func TestIsPathWithinDirRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "linked-outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not available: %v", err)
	}

	ok, err := isPathWithinDir(filepath.Join(link, "new.go"), project)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("expected symlink escape path to be outside project")
	}
}

func TestCodingSubAgentDisplayProjectPathResolvesSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(project, "sub", "main.go")
	if err := os.MkdirAll(filepath.Dir(inside), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, "linked-outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not available: %v", err)
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	if got := cb.displayProjectPath(inside); got != "sub/main.go" {
		t.Fatalf("inside path display = %q, want sub/main.go", got)
	}

	escapePath := filepath.Join(link, "new.go")
	got := cb.displayProjectPath(escapePath)
	if strings.Contains(filepath.ToSlash(got), "linked-outside/new.go") {
		t.Fatalf("symlink escape should not display as project-relative path, got %q", got)
	}
	if !strings.Contains(filepath.ToSlash(got), "outside/new.go") {
		t.Fatalf("symlink escape should display resolved outside path, got %q", got)
	}
}
func TestCodingSubAgentDefaultsRelativePathsToProjectPath(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	fileArgs := cb.withProjectRelativePath(map[string]interface{}{"path": "src/main.go"}, false)
	wantFile := filepath.Join(project, "src", "main.go")
	if got, _ := fileArgs["path"].(string); got != wantFile {
		t.Fatalf("relative file path = %q, want %q", got, wantFile)
	}
	spacedFileArgs := cb.withProjectRelativePath(map[string]interface{}{"path": "  src/spaced.go  "}, false)
	wantSpacedFile := filepath.Join(project, "src", "spaced.go")
	if got, _ := spacedFileArgs["path"].(string); got != wantSpacedFile {
		t.Fatalf("spaced relative file path = %q, want %q", got, wantSpacedFile)
	}

	listArgs := cb.withProjectRelativePath(map[string]interface{}{}, true)
	if got, _ := listArgs["path"].(string); got != project {
		t.Fatalf("empty list_directory path = %q, want project path %q", got, project)
	}

	bashArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./...", "working_dir": "gui"})
	wantDir := filepath.Join(project, "gui")
	if got, _ := bashArgs["working_dir"].(string); got != wantDir {
		t.Fatalf("relative working_dir = %q, want %q", got, wantDir)
	}
	spacedBashArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "  go test ./...  ", "working_dir": "  gui  "})
	if got, _ := spacedBashArgs["working_dir"].(string); got != wantDir {
		t.Fatalf("spaced relative working_dir = %q, want %q", got, wantDir)
	}
	if got, _ := spacedBashArgs["command"].(string); got != "go test ./..." {
		t.Fatalf("spaced bash command = %q, want trimmed command", got)
	}

	searchArgs := cb.withDefaultProjectPath(map[string]interface{}{"path": "gui", "pattern": "func main"})
	wantSearchDir := filepath.Join(project, "gui")
	if got, _ := searchArgs["path"].(string); got != wantSearchDir {
		t.Fatalf("relative search path = %q, want %q", got, wantSearchDir)
	}
	spacedSearchArgs := cb.withDefaultProjectPath(map[string]interface{}{"path": "  gui  ", "pattern": "func main"})
	if got, _ := spacedSearchArgs["path"].(string); got != wantSearchDir {
		t.Fatalf("spaced relative search path = %q, want %q", got, wantSearchDir)
	}

	defaultSearchArgs := cb.withDefaultProjectPath(map[string]interface{}{"pattern": "func main"})
	if got, _ := defaultSearchArgs["path"].(string); got != project {
		t.Fatalf("empty search path = %q, want project path %q", got, project)
	}

	abs := filepath.Join(project, "abs.go")
	absArgs := cb.withProjectRelativePath(map[string]interface{}{"path": abs}, false)
	if got, _ := absArgs["path"].(string); got != abs {
		t.Fatalf("absolute path changed: got %q, want %q", got, abs)
	}
}

func TestCodingSubAgentNormalizesBashTimeout(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	defaultArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./..."})
	if got, _ := defaultArgs["timeout"].(float64); got != float64(codingSubAgentDefaultBashTimeout) {
		t.Fatalf("default timeout = %v, want %d", got, codingSubAgentDefaultBashTimeout)
	}

	longArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./...", "timeout": float64(6 * 3600)})
	if got, _ := longArgs["timeout"].(float64); got != float64(6*3600) {
		t.Fatalf("multi-hour timeout = %v, want %d", got, 6*3600)
	}

	largeArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./...", "timeout": float64(corelib.MaxLongRunTimeoutSec + 1000)})
	if got, _ := largeArgs["timeout"].(float64); got != float64(codingSubAgentMaxBashTimeout) {
		t.Fatalf("large timeout = %v, want %d", got, codingSubAgentMaxBashTimeout)
	}

	invalidArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./...", "timeout": float64(-1)})
	if got, _ := invalidArgs["timeout"].(float64); got != float64(codingSubAgentDefaultBashTimeout) {
		t.Fatalf("invalid timeout = %v, want %d", got, codingSubAgentDefaultBashTimeout)
	}

	normalArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./...", "timeout": 90})
	if got, _ := normalArgs["timeout"].(float64); got != float64(corelib.MinAgentTimeoutSec) {
		t.Fatalf("normal timeout = %v, want %d", got, corelib.MinAgentTimeoutSec)
	}

	midArgs := cb.withDefaultWorkingDir(map[string]interface{}{"command": "go test ./...", "timeout": 300})
	if got, _ := midArgs["timeout"].(float64); got != 300 {
		t.Fatalf("mid timeout = %v, want 300", got)
	}
}

func TestRejectDisallowedCodingBashCommand(t *testing.T) {
	disallowed := []string{
		"git reset --hard HEAD",
		"CGO_ENABLED=0 git reset --hard HEAD",
		"env GIT_DIR=.git git reset --hard HEAD",
		"env -u GIT_CONFIG git reset --hard HEAD",
		"cross-env CI=1 git reset --hard HEAD",
		"git -C . reset --hard HEAD",
		"git -C=. reset --hard HEAD",
		"git.exe -C . reset --hard HEAD",
		"git.cmd reset --hard HEAD",
		"git.bat reset --hard HEAD",
		"powershell -Command git reset --hard HEAD",
		"powershell /Command git reset --hard HEAD",
		"pwsh -c git reset --hard HEAD",
		"cmd /c git reset --hard HEAD",
		`cmd /c "git reset --hard HEAD"`,
		"cmd /s /c git reset --hard HEAD",
		"go test ./...; git reset --hard HEAD",
		"go test ./... && git reset --hard HEAD",
		"go test ./... || git checkout -- .",
		"(git reset --hard HEAD)",
		"bash -c touch src/a.go",
		"bash -lc touch src/a.go",
		`bash -lc "touch src/a.go"`,
		"bash -lc git reset --hard HEAD",
		`bash -lc "git reset --hard HEAD"`,
		"git reset --soft HEAD~1",
		"git checkout -- .",
		"git -C repo checkout main",
		"git checkout HEAD -- gui/coding_subagent.go",
		"git checkout abc123 -- src/file.go",
		"git checkout .",
		"git checkout main",
		"git checkout -f HEAD",
		"git restore .",
		"git switch main",
		"git merge feature",
		"git rebase main",
		"git stash push",
		"git add src/a.go",
		"git -C . add src/a.go",
		"git commit -m update",
		"git apply fix.patch",
		"git am patch.mbox",
		"git cherry-pick abc123",
		"git revert abc123",
		"git rm src/a.go",
		"git mv src/a.go src/b.go",
		"git update-index --assume-unchanged src/a.go",
		"git read-tree HEAD",
		"git clean -fdx",
		"git clean --force -d",
		"git --work-tree . clean -fd",
		"rm -rf build",
		"DRY_RUN=0 rm -rf build",
		"env DRY_RUN=0 rm -rf build",
		"rm -r build",
		"Remove-Item -Recurse .\\build",
		"Remove-Item -LiteralPath .\\build -Recurse",
		"Remove-Item -r .\\build",
		"Remove-Item -rf .\\build",
		"rm -r -fo .\\build",
		"ri -r .\\build",
		"cmd /c rd /s build",
		"(rm -rf build)",
		"Set-Content src\\a.go 'package main'",
		"Set-Content.ps1 src\\a.go 'package main'",
		"FOO=bar Set-Content src\\a.go 'package main'",
		"powershell -Command Set-Content src\\a.go 'package main'",
		"powershell -NoProfile -Command Set-Content src\\a.go 'package main'",
		"powershell -EncodedCommand Z2l0IHJlc2V0IC0taGFyZCBIRUFE",
		"powershell -enc Z2l0IHJlc2V0IC0taGFyZCBIRUFE",
		"pwsh -EncodedCommand Z2l0IHJlc2V0IC0taGFyZCBIRUFE",
		"pwsh /EncodedArguments AAAA",
		`powershell -NoProfile -Command "Set-Content src\\a.go x"`,
		"pwsh -c Set-Content src\\a.go x",
		"cmd /c copy src\\a.go src\\b.go",
		"go test ./...; New-Item src\\a.go",
		"go test ./... && Set-Content src\\a.go x",
		"Add-Content src\\a.go 'line'",
		"Out-File src\\a.go",
		"New-Item src\\a.go",
		"Copy-Item src\\a.go src\\b.go",
		"Move-Item src\\a.go src\\b.go",
		"Rename-Item src\\a.go b.go",
		"sc src\\a.go 'package main'",
		"ac src\\a.go 'line'",
		"ni src\\a.go",
		"Tee-Object src\\a.log",
		"Export-Csv src\\out.csv",
		"Start-Transcript src\\trace.log",
		"touch src/a.go",
		"mkdir src/generated",
		"md src\\generated",
		"truncate -s 0 src/a.go",
		"xcopy src dst /s",
		"robocopy src dst /mir",
		"'hello' > src\\a.go",
		"'hello' >> src\\a.go",
		"go test ./... | tee test.log",
		"go test ./... | Tee-Object test.log",
		"sed -i 's/a/b/' src/a.go",
		"perl -pi -e 's/a/b/' src/a.go",
		"node -e \"require('fs').writeFileSync('src/a.go','x')\"",
		"node -e \"require('fs').promises.writeFile('src/a.go','x')\"",
		"node -e \"require('fs').promises.appendFile('src/a.go','x')\"",
		"node -e \"require('fs').promises.copyFile('src/a.go','src/b.go')\"",
		"node -e \"require('fs').promises.rename('src/a.go','src/b.go')\"",
		"node --input-type module --eval \"require('fs').writeFileSync('src/a.go','x')\"",
		"node --eval=require('fs').writeFileSync('src/a.go','x')",
		"node -e \"require('fs').renameSync('src/a.go','src/b.go')\"",
		"node -e \"require('fs').rmSync('src/a.go')\"",
		"node -e \"require('fs').mkdirSync('src/generated')\"",
		"node -e \"require('fs').promises.rm('src/a.go')\"",
		"node -e \"const fs = require('fs'); fs.rm('src/a.go', () => {})\"",
		"node -e \"require('fs').unlink('src/a.go', () => {})\"",
		"bun -e \"Bun.write('src/a.go','x')\"",
		"bun --eval \"require('fs').promises.appendFile('src/a.go','x')\"",
		"deno eval \"Deno.writeTextFileSync('src/a.go','x')\"",
		"deno eval --allow-write \"Deno.rename('src/a.go','src/b.go')\"",
		"python -c \"from pathlib import Path; Path('src/a.go').write_text('x')\"",
		"python -I -c \"open('src/a.go','w').write('x')\"",
		"python -copen('src/a.go','w').write('x')",
		"python -c \"open('src/a.go','w').write('x')\"",
		"python -c \"open('src/a.go','wb').write(b'x')\"",
		"python -c \"p='src/a.go'; open(p,'w+b').write(b'x')\"",
		"python -c \"open('src/a.go','w+b').write(b'x')\"",
		"python -c \"open('src/a.go', mode='wt').write('x')\"",
		"python -c \"open('src/a.go', mode='x').write('x')\"",
		"python -c \"open('src/a.go', mode='r+').write('x')\"",
		"python -c \"open('src/a.go', mode='r+b').write(b'x')\"",
		"python -c \"from pathlib import Path; Path('src/a.go').open(mode='ab').write(b'x')\"",
		"python -c \"from pathlib import Path; Path('src/a.go').touch()\"",
		"python -c \"from pathlib import Path; Path('src/a.go').rename('src/b.go')\"",
		"python -c \"from pathlib import Path; Path('src/a.go').replace('src/b.go')\"",
		"python -c \"from pathlib import Path; Path('src/generated').rmdir()\"",
		"python -c \"import os; os.remove('src/a.go')\"",
		"python -c \"import os; os.rename('src/a.go','src/b.go')\"",
		"python -c \"import shutil; shutil.copyfile('src/a.go','src/b.go')\"",
		"dd if=/dev/zero of=src/a.go bs=1 count=1",
		"rmdir /s build",
		"rd /s build",
		"del /s *.tmp",
		"erase /s *.tmp",
	}
	for _, command := range disallowed {
		if msg := rejectDisallowedCodingBashCommand(command); msg == "" {
			t.Fatalf("expected command to be rejected: %q", command)
		}
	}

	allowed := []string{
		"go test ./...",
		"go build ./...",
		"npm run build",
		"git diff -- .",
		"go -C gui env",
		"go fmt ./...",
		"cargo fmt --all",
		"npm run format",
		"npm run fmt",
		"pnpm run format",
		"yarn format",
		"yarn workspaces foreach -A run format",
		"yarn workspaces foreach -A exec vite --host 0.0.0.0",
		"make fmt",
		"make format",
		"just",
		"just --list",
		"just --list test",
		"just --summary test",
		"just fmt",
		"just dev",
		"task --list",
		"task --list test",
		"task -l test",
		"go-task --list-all test",
		"task --dry test",
		"task dev",
		"task format",
		"mage -l",
		"mage -l test",
		"mage -h test",
		"mage dev",
		"bazel run //app:server",
		"bazel clean",
		"bazel query //...",
		"pants run src/python/app.py",
		"pants tailor",
		"buck2 run //app:server",
		"buck2 clean",
		"prettier .",
		"prettier --write .",
		"npx prettier --write .",
		"npm run lint -- --fix",
		"pnpm run lint -- --fix",
		"yarn lint --fix",
		"eslint --fix .",
		"npx eslint --fix .",
		"ruff check --fix .",
		"python -m ruff check --fix .",
		"golangci-lint run --fix ./...",
		"rubocop -a",
		"bundle exec rubocop -A",
		"biome format .",
		"biome format --write .",
		"biome check --write .",
		"git -C . diff -- .",
		"git status --short",
		"git -C . status --short",
		"git log --oneline -5",
		"git clean -nd",
		"git clean --dry-run -d",
		"git clean docs/file.txt",
		"git clean -n; echo force",
		"Remove-Item .\\build\\old.log",
		"go test ./... 2>&1",
		`go test ./... -run "TestAPI|TestHandler"`,
		`bash -lc 'go test ./... -run "TestAPI|TestHandler"'`,
		`powershell -NoProfile -Command 'go test ./... -run "TestAPI|TestHandler"'`,
		"bash -c go test ./...",
		`bash -lc "go test ./..."`,
		`powershell -NoProfile -Command "go test ./..."`,
		"bash -lc go test ./...",
		"powershell -NoProfile -Command go test ./...",
		"pwsh -Command go test ./...",
		"python -m pytest",
		"node --test",
		"npm run lint",
		"npx tsc --noEmit",
		"echo mkdir",
		"echo rm -rf build",
		"echo git reset --hard HEAD",
		"Write-Output Remove-Item -Recurse",
		"Write-Output Set-Content",
		`echo "a > b"`,
		`Write-Output "a | tee"`,
		`printf 'x >> y'`,
		"go test ./... | Select-String FAIL",
		"python -c \"print('touch src/a.go')\"",
		"node -e \"console.log('writeFileSync')\"",
		"bun -e \"console.log('Bun.write')\"",
		"deno eval \"console.log('Deno.writeTextFile')\"",
		"python -c",
		"node -e",
		"node --input-type module --eval \"console.log('writeFileSync')\"",
		"node --eval=console.log('writeFileSync')",
		"node -e \"console.log('rmSync')\"",
		"node -e \"const obj = { rm() {} }; obj.rm()\"",
		"python -c \"print('open(\\\"src/a.go\\\",\\\"w\\\")')\"",
		"python -c \"open('src/a.go','rb').read()\"",
		"python -c \"open('src/a.go', mode='r').read()\"",
		"python -c \"open('src/a.go', mode='rt').read()\"",
		"python -c \"open('src/a.go','rb').read(); print('w')\"",
		"python -c \"from pathlib import Path; Path('src/a.go').open(mode='rb').read(); print('a')\"",
		"python -c \"from pathlib import Path; Path('src/a.go').open(mode='rb').read()\"",
		"python -c \"print('Path.touch')\"",
		"python -c \"print('Path.rename')\"",
		"python -I -c \"print('open(\\\"src/a.go\\\",\\\"w\\\")')\"",
		"python -cprint('open(\\\"src/a.go\\\",\\\"w\\\")')",
	}
	for _, command := range allowed {
		if msg := rejectDisallowedCodingBashCommand(command); msg != "" {
			t.Fatalf("expected command to be allowed: %q got %q", command, msg)
		}
	}
}

func TestClassifyCodingGuardrail(t *testing.T) {
	cases := []struct {
		name     string
		tool     string
		path     string
		command  string
		result   string
		category string
	}{
		{name: "git", tool: "bash", command: "git reset --hard HEAD", category: "git"},
		{name: "raw_ssh", tool: "bash", command: "ssh -o BatchMode=yes -p 99 znsoft@home.rapidai.tech true", category: "tool_redirect"},
		{name: "raw_ssh_result", tool: "bash", result: "[system rejected] Raw ssh/scp/sftp/remote-rsync command execution through bash is disabled for SSH/server operations.", category: "tool_redirect"},
		{name: "ssh_hiding_git", tool: "bash", command: "ssh host git reset --hard", category: "tool_redirect"},
		{name: "delete", tool: "bash", command: "Remove-Item -Recurse .\\build", category: "delete"},
		{name: "shell_write", tool: "bash", command: "Set-Content src\\a.go x", category: "shell_write"},
		{name: "scope", tool: "read_file", path: "..\\outside.go", result: "outside project", category: "scope"},
		{name: "scope_result_marker", tool: "call_mcp_tool", result: "requested path is outside the project scope", category: "scope"},
		{name: "host", tool: "read_file", result: "coding subagent host tool handler is unavailable", category: "host"},
		{name: "policy_with_project_word", tool: "call_mcp_tool", result: "project approval policy rejected this dynamic tool", category: "policy"},
		{name: "read_snapshot", tool: "edit_file", path: `F:\test-prog\audio.cpp`, result: "请先调用 read_file(path=\"F:\\test-prog\\audio.cpp\") 查看当前内容，再使用 edit_file 修改。编码 SubAgent 不允许未读文件就修改已有内容。", category: "read_snapshot"},
	}
	for _, tc := range cases {
		if got := classifyCodingGuardrailCategory(tc.tool, tc.path, tc.command, tc.result).String(); got != tc.category {
			t.Fatalf("%s category = %q, want %q", tc.name, got, tc.category)
		}
	}
}

func TestHasWindowsShellCompatibilitySyntax(t *testing.T) {
	cases := []struct {
		command string
		want    bool
	}{
		{command: "mkdir -p build && cmake -S . -B build", want: true},
		{command: "MKDIR -P build", want: true},
		{command: `bash -lc "mkdir -p build && cmake -S . -B build"`, want: true},
		{command: `BASH -LC "MKDIR -P build"`, want: true},
		{command: `PowerShell -Command "MKDIR -P build"`, want: true},
		{command: `Cross-Env CI=1 MKDIR -P build`, want: true},
		{command: `ENV FOO=1 MKDIR -P build`, want: true},
		{command: `cd F:\test-prog && ls -la snake.exe`, want: true},
		{command: "ls -la", want: true},
		{command: "cp -r src dst", want: true},
		{command: `bash -lc "cp -r src dst"`, want: true},
		// rm keeps flowing to the high-risk recursive-delete classification,
		// not to syntax-compat guidance (see unixAliasedShellCommands).
		{command: "rm -rf build", want: false},
		{command: `node -e "console.log('a && b'); console.log('mkdir -p docs')"`, want: false},
		{command: `go test ./... -run "TestA&&TestB"`, want: false},
		{command: `Write-Output "mkdir -p is mentioned in docs"`, want: false},
		{command: "ls", want: false},
		{command: "Get-ChildItem snake.exe", want: false},
		{command: "ls -Recurse -Force", want: false},
		{command: "Remove-Item -Recurse -Force build", want: false},
		{command: "curl -s http://localhost:8080/health", want: false},
		{command: "tar -xzf bundle.tar.gz", want: false},
	}
	for _, tc := range cases {
		if got := hasWindowsShellCompatibilitySyntax(tc.command); got != tc.want {
			t.Fatalf("hasWindowsShellCompatibilitySyntax(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

func TestRejectDisallowedCodingBashCommandAllowsWindowsAndAnd(t *testing.T) {
	if normalizedRemotePlatform() != "windows" {
		t.Skip("PowerShell command separator guardrail is Windows-specific")
	}
	if msg := rejectDisallowedCodingBashCommand("cd build && cmake -S . -B build"); msg != "" {
		t.Fatalf("unquoted && should be normalized by the executor, got %q", msg)
	}
	msg := rejectDisallowedCodingBashCommand("mkdir -p build")
	if !strings.Contains(msg, "PowerShell") || !strings.Contains(msg, "mkdir -p") {
		t.Fatalf("expected mkdir compatibility rejection, got %q", msg)
	}
	if msg := rejectDisallowedCodingBashCommand(`node -e "console.log('a && b'); console.log('mkdir -p docs')"`); msg != "" {
		t.Fatalf("quoted bash-like text should not trigger Windows compatibility rejection, got %q", msg)
	}
}

func TestHasGitCleanForceFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "force short", args: []string{"-fdx"}, want: true},
		{name: "force long", args: []string{"--force", "-d"}, want: true},
		{name: "dry run short", args: []string{"-nd"}, want: false},
		{name: "dry run long", args: []string{"--dry-run", "-d"}, want: false},
		{name: "path contains f", args: []string{"docs/file.txt"}, want: false},
	}
	for _, tc := range cases {
		if got := hasGitCleanForceFlag(tc.args); got != tc.want {
			t.Fatalf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCodingSubAgentEnsureFinalGitDiffSkipsWhenNoFilesModified(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}
	checked, summary := cb.ensureFinalGitDiff(nil, nil)
	if checked {
		t.Fatal("expected no git diff check when no files were modified")
	}
	if summary != "" {
		t.Fatalf("expected empty diff summary, got %q", summary)
	}
}

func TestCompactAndAppendSubAgentDiffSummary(t *testing.T) {
	empty := compactSubAgentDiff("(命令执行完成，无输出)")
	if empty != "git diff 无输出" {
		t.Fatalf("unexpected empty diff summary: %q", empty)
	}

	long := compactSubAgentDiff(strings.Repeat("diff --git a/x b/x\n", 300))
	if !strings.Contains(long, "截断") {
		t.Fatal("expected long diff to be truncated")
	}

	summary := appendSubAgentDiffSummary("完成了", "diff --git a/x b/x")
	if !strings.Contains(summary, "## Diff 自检") || !strings.Contains(summary, "diff --git") {
		t.Fatalf("expected diff section to be appended, got %q", summary)
	}
}

func TestCompactSubAgentModelSummary(t *testing.T) {
	if got := compactSubAgentModelSummary("  完成了  "); got != "完成了" {
		t.Fatalf("expected trimmed summary, got %q", got)
	}
	long := compactSubAgentModelSummary(strings.Repeat("模型说明\n", codingSubAgentModelSummaryMaxRunes))
	if !strings.Contains(long, "截断") {
		t.Fatalf("expected long model summary to be truncated, got %q", long)
	}
	if len([]rune(long)) > codingSubAgentModelSummaryMaxRunes+20 {
		t.Fatalf("model summary too long: %d", len([]rune(long)))
	}
}

func TestCompactSubAgentUserSummaryPreservesLongReportWhilePromptChannelStaysCapped(t *testing.T) {
	tailMarker := "### 3. 残余风险清单（按严重度，含后续动作）\n\n| R1 | 高 | 修复完毕 |"
	report := strings.Repeat("审查条目正文内容。\n", 600) + "\n\n" + tailMarker
	if len([]rune(report)) <= codingSubAgentModelSummaryMaxRunes {
		t.Fatalf("test fixture must exceed prompt summary cap, got %d runes", len([]rune(report)))
	}
	userSummary := compactSubAgentUserSummary(report)
	if strings.Contains(userSummary, codingSubAgentRecoveryMarker) {
		t.Fatalf("user summary should not be truncated at 4000 runes, got tail %q", userSummary[len(userSummary)-80:])
	}
	if !strings.Contains(userSummary, tailMarker) {
		t.Fatalf("user summary dropped tail section")
	}
	promptCarry := formatCodingCompletedStepResult(5, "复核交付", userSummary)
	if strings.Contains(promptCarry, codingSubAgentRecoveryMarker) {
		t.Fatalf("prompt carry must not contain recovery marker")
	}
	if len([]rune(promptCarry)) > codingSubAgentModelSummaryMaxRunes+64 {
		t.Fatalf("prompt carry should stay bounded by model summary cap, got %d runes", len([]rune(promptCarry)))
	}
}

func TestFallbackSubAgentTaskSummaryReflectsStatus(t *testing.T) {
	task := &TaskItem{Index: 2, Title: "Fix parser"}
	passed := fallbackSubAgentTaskSummary(TaskExecPassed, task, 3, 4)
	if !strings.Contains(passed, "任务执行完成 T2") || strings.Contains(passed, "失败") {
		t.Fatalf("passed fallback summary should report completion, got %q", passed)
	}
	failed := fallbackSubAgentTaskSummary(TaskExecFailed, task, 5, 6)
	if !strings.Contains(failed, "任务运行错误 T2") || strings.Contains(failed, "执行完成") {
		t.Fatalf("failed fallback summary should not claim completion, got %q", failed)
	}
	skipped := fallbackSubAgentTaskSummary(TaskExecSkipped, task, 1, 0)
	if !strings.Contains(skipped, "任务已跳过 T2") {
		t.Fatalf("skipped fallback summary should report skipped status, got %q", skipped)
	}

	rebased := rebaseFallbackSubAgentTaskSummary(passed+"\n\n## 验证状态\n\nmissing", TaskExecFailed, task, 3, 4)
	if !strings.Contains(rebased, "任务运行错误 T2") || strings.Contains(rebased, "任务执行完成") || !strings.Contains(rebased, "## 验证状态") {
		t.Fatalf("rebased fallback summary should reflect final failure and preserve sections, got %q", rebased)
	}
}

func TestSubAgentQualityReportSummaryAppendedToExecutionSummary(t *testing.T) {
	summary := fallbackSubAgentTaskSummary(TaskExecPassed, &TaskItem{Index: 1, Title: "Task"}, 2, 3)
	summary = appendSubAgentQualityReportSummary(summary, &CodingSubAgentResult{
		QualityStatus:  codingSubAgentQualityFailed,
		QualitySummary: "verification not run",
	})
	if !strings.Contains(summary, "任务执行完成 T1") || !strings.Contains(summary, "## 质量审计") || !strings.Contains(summary, "FAILED: verification not run") {
		t.Fatalf("execution summary should include quality audit section, got %q", summary)
	}
}

func TestApplySubAgentQualityOutcomeFailsPassedResult(t *testing.T) {
	status, errMsg := applySubAgentQualityOutcome(TaskExecPassed, "", codingSubAgentQualityFailed, "verification not run; diff not checked", 2)
	if status != TaskExecFailed || !strings.Contains(errMsg, "quality audit failed") || !strings.Contains(errMsg, "2 issue") {
		t.Fatalf("quality failure should fail passed task, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentQualityOutcome(TaskExecFailed, "agent loop failed", codingSubAgentQualityFailed, "verification not run", 1)
	if status != TaskExecFailed || !strings.Contains(errMsg, "agent loop failed") || !strings.Contains(errMsg, "quality audit failed") || !strings.Contains(errMsg, "verification not run") {
		t.Fatalf("quality fallback should append to existing failure, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentQualityOutcome(TaskExecPassed, "", codingSubAgentQualityWarning, "dynamic tool warning", 1)
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("quality warning should not fail task, got status=%s err=%q", status, errMsg)
	}
}

func TestCompactSubAgentErrorSummary(t *testing.T) {
	if got := compactSubAgentErrorSummary("  failed  "); got != "failed" {
		t.Fatalf("expected trimmed error, got %q", got)
	}
	long := compactSubAgentErrorSummary(strings.Repeat("错误详情\n", codingSubAgentErrorSummaryMaxRunes))
	if !strings.Contains(long, "截断") {
		t.Fatalf("expected long error summary to be truncated, got %q", long)
	}
	if len([]rune(long)) > codingSubAgentErrorSummaryMaxRunes+20 {
		t.Fatalf("error summary too long: %d", len([]rune(long)))
	}
}

func TestAppendSubAgentFileChangeSummary(t *testing.T) {
	summary := appendSubAgentFileChangeSummary(
		"完成",
		[]string{"api/new.go", "api/existing.go"},
		[]string{"api/new.go"},
	)
	if !strings.Contains(summary, "## 文件变更") {
		t.Fatalf("expected file change section, got %q", summary)
	}
	if !strings.Contains(summary, "created: `api/new.go`") {
		t.Fatalf("expected created file entry, got %q", summary)
	}
	if !strings.Contains(summary, "modified: `api/existing.go`") {
		t.Fatalf("expected modified file entry, got %q", summary)
	}
	if strings.Contains(summary, "modified: `api/new.go`") {
		t.Fatalf("created file should not be duplicated as modified: %q", summary)
	}
}

func TestAppendSubAgentFileChangeSummaryCapsLongLists(t *testing.T) {
	var created []string
	var modified []string
	for i := 0; i < codingSubAgentFileChangeSummaryMax+2; i++ {
		created = append(created, fmt.Sprintf("api/new_%02d.go", i))
		modified = append(modified, fmt.Sprintf("api/existing_%02d.go", i))
	}
	filesModified := append([]string{}, created...)
	filesModified = append(filesModified, modified...)

	summary := appendSubAgentFileChangeSummary("完成", filesModified, created)
	if count := strings.Count(summary, "- created: `"); count != codingSubAgentFileChangeSummaryMax {
		t.Fatalf("created entry count = %d, want %d; summary=%q", count, codingSubAgentFileChangeSummaryMax, summary)
	}
	if count := strings.Count(summary, "- modified: `"); count != codingSubAgentFileChangeSummaryMax {
		t.Fatalf("modified entry count = %d, want %d; summary=%q", count, codingSubAgentFileChangeSummaryMax, summary)
	}
	if strings.Contains(summary, "api/new_21.go") || strings.Contains(summary, "api/existing_21.go") {
		t.Fatalf("file change summary should be capped, got %q", summary)
	}
	if !strings.Contains(summary, "还有 2 个新建文件未展开") || !strings.Contains(summary, "还有 2 个修改文件未展开") {
		t.Fatalf("expected remaining file counts, got %q", summary)
	}
}

func TestAppendSubAgentFileChangeSummaryDedupesAndSorts(t *testing.T) {
	summary := appendSubAgentFileChangeSummary(
		"完成",
		[]string{" api/z.go ", "api/a.go", "api/z.go", "api/new.go", ""},
		[]string{"api/new.go", "api/new.go", " "},
	)
	if strings.Count(summary, "created: `api/new.go`") != 1 {
		t.Fatalf("created file should be listed once, got %q", summary)
	}
	if strings.Count(summary, "modified: `api/z.go`") != 1 {
		t.Fatalf("modified file should be listed once, got %q", summary)
	}
	if strings.Contains(summary, "modified: `api/new.go`") {
		t.Fatalf("created file should not be duplicated as modified, got %q", summary)
	}
	if strings.Index(summary, "modified: `api/a.go`") > strings.Index(summary, "modified: `api/z.go`") {
		t.Fatalf("modified files should be sorted, got %q", summary)
	}
}

func TestAppendSubAgentFileChangeSummarySkipsEmpty(t *testing.T) {
	summary := appendSubAgentFileChangeSummary("完成", nil, nil)
	if summary != "完成" {
		t.Fatalf("empty file changes should not alter summary, got %q", summary)
	}
}

func TestCodingSubAgentGuardrailTracking(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	result := cb.rejectToolCall("bash", map[string]interface{}{
		"command":     "git reset --hard HEAD",
		"working_dir": project,
	}, "拒绝执行高风险命令：git reset --hard HEAD")
	if !strings.Contains(result, "拒绝执行") {
		t.Fatalf("unexpected reject result: %q", result)
	}

	violations := cb.getGuardrailViolations()
	if len(violations) != 1 {
		t.Fatalf("expected 1 guardrail violation, got %d", len(violations))
	}
	if violations[0].Tool != "bash" || violations[0].Command != "git reset --hard HEAD" {
		t.Fatalf("unexpected guardrail violation: %#v", violations[0])
	}
	if violations[0].Category != "git" {
		t.Fatalf("guardrail category = %q, want git", violations[0].Category)
	}
	if violations[0].Path != "." && violations[0].Path != project {
		t.Fatalf("expected project-relative or project path, got %q", violations[0].Path)
	}
}

func TestAppendSubAgentGuardrailSummary(t *testing.T) {
	summary := appendSubAgentGuardrailSummary("完成", []CodingSubAgentGuardrailViolation{
		{Tool: "bash", Category: "git", Path: ".", Command: "git reset --hard HEAD", Summary: "拒绝执行高风险命令"},
	})
	if !strings.Contains(summary, "## 安全边界") {
		t.Fatalf("expected guardrail section, got %q", summary)
	}
	if !strings.Contains(summary, "blocked `bash`") || !strings.Contains(summary, "git reset --hard HEAD") {
		t.Fatalf("expected blocked bash command entry, got %q", summary)
	}
	if !strings.Contains(summary, "category: `git`") {
		t.Fatalf("expected guardrail category, got %q", summary)
	}
}

func TestAppendSubAgentGuardrailSummaryCapsLongLists(t *testing.T) {
	var violations []CodingSubAgentGuardrailViolation
	for i := 0; i < codingSubAgentGuardrailSummaryMax+2; i++ {
		violations = append(violations, CodingSubAgentGuardrailViolation{
			Tool:    "read_file",
			Path:    fmt.Sprintf("../outside-%d.go", i),
			Summary: "拒绝读取项目目录外的路径",
		})
	}

	summary := appendSubAgentGuardrailSummary("完成", violations)
	if count := strings.Count(summary, "- blocked `"); count != codingSubAgentGuardrailSummaryMax {
		t.Fatalf("blocked entry count = %d, want %d; summary=%q", count, codingSubAgentGuardrailSummaryMax, summary)
	}
	if !strings.Contains(summary, "还有 2 条安全边界拦截未展开") {
		t.Fatalf("expected remaining guardrail count, got %q", summary)
	}
}

func TestAppendSubAgentGuardrailSummaryAggregatesDuplicates(t *testing.T) {
	violations := []CodingSubAgentGuardrailViolation{
		{Tool: "bash", Path: ".", Command: "git reset --hard HEAD", Summary: "拒绝执行高风险命令"},
		{Tool: "bash", Path: ".", Command: "git reset --hard HEAD", Summary: "拒绝执行高风险命令"},
		{Tool: "read_file", Path: "../outside.go", Summary: "拒绝读取项目目录外的路径"},
	}

	summary := appendSubAgentGuardrailSummary("完成", violations)
	if count := strings.Count(summary, "- blocked `"); count != 2 {
		t.Fatalf("blocked entry count = %d, want 2; summary=%q", count, summary)
	}
	if !strings.Contains(summary, "blocked `bash` x2") {
		t.Fatalf("expected duplicate bash guardrail to show x2, got %q", summary)
	}
}

func TestAppendSubAgentGuardrailSummaryCompactsLongEntries(t *testing.T) {
	longPath := "../" + strings.Repeat("very-long-folder/", 30) + "outside.go"
	longCommand := "git reset --hard HEAD" + strings.Repeat(" --very-long-flag", 30)
	longSummary := "拒绝执行高风险命令：" + strings.Repeat("detail ", 80)

	summary := appendSubAgentGuardrailSummary("完成", []CodingSubAgentGuardrailViolation{
		{Tool: "bash`tool", Path: longPath, Command: longCommand, Summary: longSummary},
	})
	if !strings.Contains(summary, "blocked `bash'tool`") {
		t.Fatalf("expected tool name to be escaped, got %q", summary)
	}
	if !strings.Contains(summary, "截断") {
		t.Fatalf("expected long guardrail entry to be truncated, got %q", summary)
	}
	if strings.Contains(summary, strings.Repeat("very-long-folder/", 20)) {
		t.Fatalf("expected long path to be compacted, got %q", summary)
	}
	if strings.Count(summary, "detail") > 45 {
		t.Fatalf("expected guardrail detail to be compacted, got %q", summary)
	}
}

func TestAppendSubAgentGuardrailSummarySkipsEmpty(t *testing.T) {
	summary := appendSubAgentGuardrailSummary("完成", nil)
	if summary != "完成" {
		t.Fatalf("empty guardrail list should not alter summary, got %q", summary)
	}
}

func TestCodingSubAgentCommandTracking(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.trackCommandResult(map[string]interface{}{
		"command":     "go test ./...",
		"working_dir": "D:\\repo",
	}, "ok github.com/example/project", true)
	cb.trackCommandResult(map[string]interface{}{"command": ""}, "ignored", false)

	commands := cb.getCommandsRun()
	if len(commands) != 1 {
		t.Fatalf("expected 1 command record, got %d", len(commands))
	}
	if commands[0].Command != "go test ./..." || commands[0].WorkingDir != "D:\\repo" {
		t.Fatalf("unexpected command record: %#v", commands[0])
	}
	if !commands[0].Succeeded {
		t.Fatal("expected command to be marked successful")
	}
}

func TestCodingSubAgentCommandResultJSONOmitsInternalSequence(t *testing.T) {
	cmd := CodingSubAgentCommandResult{
		Command:    "go test ./...",
		WorkingDir: "D:\\repo",
		Succeeded:  true,
		Summary:    "ok",
		seq:        42,
	}
	data, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(data)
	if strings.Contains(encoded, "seq") || strings.Contains(encoded, "42") {
		t.Fatalf("internal sequence must not be serialized, got %s", encoded)
	}
	for _, want := range []string{"Command", "WorkingDir", "Succeeded", "Summary"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("serialized command result missing %s: %s", want, encoded)
		}
	}
}
func TestCodingSubAgentRejectedCommandTracking(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.trackCommandResult(map[string]interface{}{
		"command":     "git reset --hard HEAD",
		"working_dir": "D:\\repo",
	}, "拒绝执行高风险命令：git reset --hard HEAD", false)

	commands := cb.getCommandsRun()
	if len(commands) != 1 {
		t.Fatalf("expected 1 command record, got %d", len(commands))
	}
	if commands[0].Succeeded {
		t.Fatalf("expected rejected command to be marked failed: %#v", commands[0])
	}
	if !strings.Contains(commands[0].Summary, "拒绝执行") {
		t.Fatalf("expected rejection summary, got %q", commands[0].Summary)
	}
}

func TestCommandResultSummaryAndStatus(t *testing.T) {
	long := compactCommandResult(strings.Repeat("line\n", 400))
	if !strings.Contains(long, "截断") {
		t.Fatal("expected long command output to be truncated")
	}

	summary := appendSubAgentCommandSummary("完成", []CodingSubAgentCommandResult{
		{Command: "go test ./...", WorkingDir: "D:\\repo", Succeeded: true, Summary: "PASS\nok"},
		{Command: "go test ./bad", Succeeded: false, Summary: "[错误] 退出码: 1"},
	})
	if !strings.Contains(summary, "## 命令验证") ||
		!strings.Contains(summary, "PASS: `go test ./...`") ||
		!strings.Contains(summary, "FAIL: `go test ./bad`") {
		t.Fatalf("unexpected command summary: %s", summary)
	}

	diagnosticSummary := appendSubAgentCommandSummary("完成", []CodingSubAgentCommandResult{
		{Command: "go test ./bad", Succeeded: false, Summary: "ordinary prelude\n[stderr] compiler: missing symbol\ncommand exited with code 2"},
	})
	if !strings.Contains(diagnosticSummary, "compiler: missing symbol") || strings.Contains(diagnosticSummary, "ordinary prelude") {
		t.Fatalf("command summary should prefer stderr diagnostics, got %q", diagnosticSummary)
	}

	failedSummary := compactFailedVerificationCommandResults([]CodingSubAgentCommandResult{
		{Command: "go test ./bad", Succeeded: false, Summary: "ordinary prelude\n[stderr] compiler: missing symbol\ncommand exited with code 2"},
	})
	if !strings.Contains(failedSummary, "compiler: missing symbol") || strings.Contains(failedSummary, "ordinary prelude") {
		t.Fatalf("failed verification summary should prefer stderr diagnostics, got %q", failedSummary)
	}

	stdoutFailedSummary := compactFailedVerificationCommandResults([]CodingSubAgentCommandResult{
		{Command: "go test ./bad", Succeeded: false, Summary: "ordinary prelude\ncoverage: 12.3%\nFAIL: TestCheckout expected 200 got 500\ncommand exited with code 1"},
	})
	if !strings.Contains(stdoutFailedSummary, "FAIL: TestCheckout expected 200 got 500") || strings.Contains(stdoutFailedSummary, "ordinary prelude") {
		t.Fatalf("failed verification summary should prefer stdout failure diagnostics, got %q", stdoutFailedSummary)
	}
}

func TestAppendSubAgentCommandSummaryHidesResolvedFailures(t *testing.T) {
	summary := appendSubAgentCommandSummary("完成", []CodingSubAgentCommandResult{
		{Command: `cmake --build D:\test\build --config Debug`, Succeeded: false, Summary: "PowerShell compatibility failed", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 2},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 3},
	})
	if strings.Contains(summary, "FAIL:") || strings.Contains(summary, "PowerShell compatibility failed") {
		t.Fatalf("resolved failed command should be hidden from command summary, got %q", summary)
	}
	if !strings.Contains(summary, "PASS: `& \"C:\\Program Files\\CMake\\bin\\cmake.exe\" --build D:\\test\\build --config Debug`") ||
		!strings.Contains(summary, "PASS: `& \"C:\\Program Files\\CMake\\bin\\ctest.exe\" --test-dir D:\\test\\build -C Debug --output-on-failure`") {
		t.Fatalf("successful verification commands should remain visible, got %q", summary)
	}
}

func TestAppendSubAgentCommandSummaryCapsLongLists(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentCommandSummaryMax+3; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}

	summary := appendSubAgentCommandSummary("完成", commands)
	if count := strings.Count(summary, "- PASS: `"); count != codingSubAgentCommandSummaryMax {
		t.Fatalf("command entry count = %d, want %d; summary=%q", count, codingSubAgentCommandSummaryMax, summary)
	}
	if strings.Contains(summary, "go test ./pkg/00") {
		t.Fatalf("command summary should be capped, got %q", summary)
	}
	if !strings.Contains(summary, "还有 3 条命令记录未展开") {
		t.Fatalf("expected remaining command count, got %q", summary)
	}
}

func TestAppendSubAgentCommandSummaryKeepsLateFailures(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentCommandSummaryMax+2; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}
	commands[len(commands)-1].Succeeded = false
	commands[len(commands)-1].Summary = "late failure"

	summary := appendSubAgentCommandSummary("完成", commands)
	if !strings.Contains(summary, "FAIL: `go test ./pkg/11`") || !strings.Contains(summary, "late failure") {
		t.Fatalf("late failed command should remain visible, got %q", summary)
	}
	if strings.Count(summary, "- PASS: `")+strings.Count(summary, "- FAIL: `") != codingSubAgentCommandSummaryMax {
		t.Fatalf("summary should still be capped at %d entries, got %q", codingSubAgentCommandSummaryMax, summary)
	}
}

func TestAppendSubAgentCommandSummaryPrefersLatestProblemsWhenCapped(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentCommandSummaryMax+3; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: false,
			Summary:   fmt.Sprintf("failure %02d", i),
		})
	}

	summary := appendSubAgentCommandSummary("完成", commands)
	if strings.Contains(summary, "go test ./pkg/00") || strings.Contains(summary, "failure 00") {
		t.Fatalf("oldest failed commands should be omitted when capped, got %q", summary)
	}
	if !strings.Contains(summary, "FAIL: `go test ./pkg/12`") || !strings.Contains(summary, "failure 12") {
		t.Fatalf("latest failed command should remain visible, got %q", summary)
	}
	if strings.Count(summary, "- FAIL: `") != codingSubAgentCommandSummaryMax {
		t.Fatalf("summary should still be capped at %d failed entries, got %q", codingSubAgentCommandSummaryMax, summary)
	}
}

func TestAppendSubAgentCommandSummaryKeepsSelectedEntriesChronological(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentCommandSummaryMax+3; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}
	commands[1].Succeeded = false
	commands[1].Summary = "early failure"
	commands[3].Succeeded = false
	commands[3].Summary = "middle failure"

	summary := appendSubAgentCommandSummary("完成", commands)
	earlyFailure := strings.Index(summary, "FAIL: `go test ./pkg/01`")
	middleFailure := strings.Index(summary, "FAIL: `go test ./pkg/03`")
	recentPass := strings.Index(summary, "PASS: `go test ./pkg/12`")
	if earlyFailure < 0 || middleFailure < 0 || recentPass < 0 {
		t.Fatalf("expected selected failures and recent commands to remain visible, got %q", summary)
	}
	if !(earlyFailure < middleFailure && middleFailure < recentPass) {
		t.Fatalf("selected command entries should stay chronological, got %q", summary)
	}
	if strings.Count(summary, "- PASS: `")+strings.Count(summary, "- FAIL: `") != codingSubAgentCommandSummaryMax {
		t.Fatalf("summary should still be capped at %d entries, got %q", codingSubAgentCommandSummaryMax, summary)
	}
}

func TestAppendSubAgentCommandSummaryMarksEmptySuccess(t *testing.T) {
	summary := appendSubAgentCommandSummary("完成", []CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: true, Summary: "no tests collected in 0.01s"},
	})
	if !strings.Contains(summary, "EMPTY: `pytest tests`") || !strings.Contains(summary, "no tests collected") {
		t.Fatalf("empty verification success should be marked distinctly, got %q", summary)
	}
}

func TestAppendSubAgentCommandSummaryKeepsLateEmptySuccess(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentCommandSummaryMax+2; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}
	commands[len(commands)-1].Command = "pytest tests"
	commands[len(commands)-1].Summary = "no tests collected in 0.01s"

	summary := appendSubAgentCommandSummary("完成", commands)
	if !strings.Contains(summary, "EMPTY: `pytest tests`") || !strings.Contains(summary, "no tests collected") {
		t.Fatalf("late empty verification success should remain visible, got %q", summary)
	}
	if strings.Count(summary, "- PASS: `")+strings.Count(summary, "- EMPTY: `") != codingSubAgentCommandSummaryMax {
		t.Fatalf("summary should still be capped at %d entries, got %q", codingSubAgentCommandSummaryMax, summary)
	}
}

func TestAppendSubAgentCommandSummaryCompactsLongEntries(t *testing.T) {
	longCommand := "go test ./..." + strings.Repeat(" -run TestVeryLongCaseName", 30)
	longCwd := "D:\\repo\\" + strings.Repeat("very-long-folder\\", 30)
	longSummary := strings.Repeat("failure output ", 80)

	summary := appendSubAgentCommandSummary("完成", []CodingSubAgentCommandResult{
		{Command: longCommand, WorkingDir: longCwd, Succeeded: false, Summary: longSummary},
	})
	if !strings.Contains(summary, "截断") {
		t.Fatalf("expected long command summary to be truncated, got %q", summary)
	}
	if strings.Contains(summary, strings.Repeat("very-long-folder\\", 20)) {
		t.Fatalf("expected long cwd to be compacted, got %q", summary)
	}
	if strings.Count(summary, "failure output") > 25 {
		t.Fatalf("expected first output line to be compacted, got %q", summary)
	}
}

func TestAppendSubAgentDynamicToolSummary(t *testing.T) {
	summary := appendSubAgentDynamicToolSummary("完成", []CodingSubAgentDynamicToolResult{
		{Tool: "manage_skill", Name: "impeccable", Succeeded: true, Summary: "skill ok"},
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "ordinary prelude\n[stderr] MCP call failed: browser closed\nfull output"},
	})
	if !strings.Contains(summary, "## 动态工具") ||
		!strings.Contains(summary, "PASS: `manage_skill` `impeccable`") ||
		!strings.Contains(summary, "FAIL: `call_mcp_tool` `browser/screenshot`") ||
		!strings.Contains(summary, "MCP call failed: browser closed") ||
		strings.Contains(summary, "ordinary prelude") {
		t.Fatalf("unexpected dynamic tool summary: %s", summary)
	}
}

func TestAppendSubAgentDynamicToolSummaryCapsLongLists(t *testing.T) {
	var tools []CodingSubAgentDynamicToolResult
	for i := 0; i < codingSubAgentCommandSummaryMax+2; i++ {
		tools = append(tools, CodingSubAgentDynamicToolResult{
			Tool:      "call_mcp_tool",
			Name:      fmt.Sprintf("server/tool-%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}

	summary := appendSubAgentDynamicToolSummary("完成", tools)
	if count := strings.Count(summary, "- PASS: `call_mcp_tool`"); count != codingSubAgentCommandSummaryMax {
		t.Fatalf("dynamic tool entry count = %d, want %d; summary=%q", count, codingSubAgentCommandSummaryMax, summary)
	}
	if strings.Contains(summary, "server/tool-00") || strings.Contains(summary, "server/tool-01") || !strings.Contains(summary, "server/tool-11") {
		t.Fatalf("dynamic tool summary should keep latest capped entries, got %q", summary)
	}
	if !strings.Contains(summary, "还有 2 条动态工具记录未展开") {
		t.Fatalf("expected remaining dynamic tool count, got %q", summary)
	}
}
func TestAppendSubAgentDynamicToolSummaryKeepsLateFailures(t *testing.T) {
	var tools []CodingSubAgentDynamicToolResult
	for i := 0; i < codingSubAgentCommandSummaryMax+2; i++ {
		tools = append(tools, CodingSubAgentDynamicToolResult{
			Tool:      "call_mcp_tool",
			Name:      fmt.Sprintf("server/tool-%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}
	tools[len(tools)-1].Succeeded = false
	tools[len(tools)-1].Summary = "late MCP failure"

	summary := appendSubAgentDynamicToolSummary("完成", tools)
	if !strings.Contains(summary, "FAIL: `call_mcp_tool` `server/tool-11`") || !strings.Contains(summary, "late MCP failure") {
		t.Fatalf("late failed dynamic tool should remain visible, got %q", summary)
	}
	if strings.Count(summary, "- PASS: `")+strings.Count(summary, "- FAIL: `") != codingSubAgentCommandSummaryMax {
		t.Fatalf("summary should still be capped at %d entries, got %q", codingSubAgentCommandSummaryMax, summary)
	}
}

func TestAppendSubAgentDynamicToolSummaryPrefersLatestProblems(t *testing.T) {
	var tools []CodingSubAgentDynamicToolResult
	for i := 0; i < codingSubAgentCommandSummaryMax+3; i++ {
		tools = append(tools, CodingSubAgentDynamicToolResult{
			Tool:      "call_mcp_tool",
			Name:      fmt.Sprintf("server/tool-%02d", i),
			Succeeded: false,
			Summary:   fmt.Sprintf("failure %02d", i),
		})
	}

	summary := appendSubAgentDynamicToolSummary("完成", tools)
	if strings.Contains(summary, "server/tool-00") || strings.Contains(summary, "server/tool-01") || strings.Contains(summary, "server/tool-02") {
		t.Fatalf("dynamic tool summary should omit oldest failures when capped, got %q", summary)
	}
	if !strings.Contains(summary, "server/tool-12") || !strings.Contains(summary, "failure 12") {
		t.Fatalf("dynamic tool summary should keep latest failures, got %q", summary)
	}
}

func TestAppendSubAgentDynamicToolSummaryKeepsEmptySuccess(t *testing.T) {
	var tools []CodingSubAgentDynamicToolResult
	for i := 0; i < codingSubAgentCommandSummaryMax+2; i++ {
		tools = append(tools, CodingSubAgentDynamicToolResult{
			Tool:      "call_mcp_tool",
			Name:      fmt.Sprintf("server/tool-%02d", i),
			Succeeded: true,
			Summary:   "ok",
		})
	}
	tools[0].Summary = "(无输出)"

	summary := appendSubAgentDynamicToolSummary("完成", tools)
	if !strings.Contains(summary, "EMPTY: `call_mcp_tool` `server/tool-00`") {
		t.Fatalf("empty successful dynamic tool should remain visible, got %q", summary)
	}
	if strings.Count(summary, "- PASS: `")+strings.Count(summary, "- EMPTY: `") != codingSubAgentCommandSummaryMax {
		t.Fatalf("summary should still be capped at %d entries, got %q", codingSubAgentCommandSummaryMax, summary)
	}
}

func TestSummarizeSubAgentCommands(t *testing.T) {
	status, summary := summarizeSubAgentCommands(nil)
	if status != "none" || summary != "no bash commands run" {
		t.Fatalf("empty command summary = %q, %q", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"},
		{Command: "npm test", Succeeded: true, Summary: "2 tests passed"},
	})
	if status != "passed" || !strings.Contains(summary, "2 bash commands run, no failures") {
		t.Fatalf("passed command summary = %q, %q", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"},
		{Command: "npm test", Succeeded: false, Summary: "jest failed\nfull output"},
	})
	if status != "failed" || !strings.Contains(summary, "1 failed: npm test: jest failed") {
		t.Fatalf("failed command summary = %q, %q", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `cmake --build D:\test\build --config Debug`, Succeeded: false, Summary: "PowerShell compatibility failed", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 2},
	})
	if status != "passed" || !strings.Contains(summary, "2 bash commands run, no failures") || strings.Contains(summary, "PowerShell compatibility failed") {
		t.Fatalf("resolved failed command should not make command progress summary fail, got %q, %q", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `g++ --version 2>&1; echo "---"; cmake --version 2>&1`, Succeeded: false, Summary: "PowerShell exception: 无法将“g++”项识别为 cmdlet", seq: 1},
		{Command: `cl.exe 2>&1; where cl.exe 2>&1`, Succeeded: false, Summary: "PowerShell exception: 无法将“cl.exe”项识别为 cmdlet", seq: 2},
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 3},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 4},
	})
	if status != "passed" || strings.Contains(summary, "g++") || strings.Contains(summary, "cl.exe") {
		t.Fatalf("resolved environment probe failures should not make command progress summary fail, got %q, %q", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: true, Summary: "no tests collected in 0.01s"},
	})
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "1 empty success") || !strings.Contains(summary, "pytest tests: no tests collected") {
		t.Fatalf("empty verification success should be surfaced in command summary, got %q, %q", status, summary)
	}

	status, summary = summarizeSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: "npm test", Succeeded: false, Summary: "jest failed"},
		{Command: "pytest tests", Succeeded: true, Summary: "no tests collected in 0.01s"},
	})
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "1 failed, 1 empty success") || !strings.Contains(summary, "npm test: jest failed") || !strings.Contains(summary, "pytest tests: no tests collected") {
		t.Fatalf("mixed failed and empty command summary = %q, %q", status, summary)
	}
}

func TestCompactFailedVerificationCommandResultsDedupesRepeatedFailures(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./gui", WorkingDir: filepath.Join("repo", "gui"), Succeeded: false, Summary: "ordinary prelude\ncompile failed: missing symbol", seq: 1},
		{Command: "go   test ./gui", WorkingDir: filepath.Join("repo", "gui"), Succeeded: false, Summary: "compile failed: missing symbol", seq: 2},
		{Command: "go test ./gui", WorkingDir: filepath.Join("repo", "gui"), Succeeded: false, Summary: "compile failed: different package", seq: 3},
		{Command: "go test ./gui", WorkingDir: filepath.Join("repo", "api"), Succeeded: false, Summary: "compile failed: missing symbol", seq: 4},
	}

	summary := compactFailedVerificationCommandResults(commands)
	if strings.Count(summary, "go   test ./gui: compile failed: missing symbol") != 1 {
		t.Fatalf("repeated same-command same-dir same-diagnostic failure should appear once, got %q", summary)
	}
	if strings.Contains(summary, "ordinary prelude") || strings.Contains(summary, "go test ./gui: compile failed: missing symbol; go   test ./gui") {
		t.Fatalf("older duplicate failure should be omitted, got %q", summary)
	}
	if !strings.Contains(summary, "go test ./gui: compile failed: different package") {
		t.Fatalf("different diagnostic should remain visible, got %q", summary)
	}
	if strings.Count(summary, "compile failed: missing symbol") != 2 {
		t.Fatalf("same diagnostic from a different working dir should remain visible, got %q", summary)
	}
}

func TestCompactFailedVerificationCommandResultsPrefersDiagnosticsOverExitStatus(t *testing.T) {
	commands := make([]CodingSubAgentCommandResult, 0, codingSubAgentFailedVerificationSummaryMax+2)
	for i := 0; i < codingSubAgentFailedVerificationSummaryMax+2; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: false,
			Summary:   "exit status 1",
			seq:       uint64(i + 1),
		})
	}
	commands[0].Summary = "panic: nil pointer dereference\nexit status 2"

	summary := compactFailedVerificationCommandResults(commands)
	if !strings.Contains(summary, "go test ./pkg/00: panic: nil pointer dereference") {
		t.Fatalf("old actionable diagnostic should outrank newer exit-status-only failures, got %q", summary)
	}
	if strings.Contains(summary, "go test ./pkg/01") || strings.Contains(summary, "go test ./pkg/02") {
		t.Fatalf("summary should omit older exit-status-only failures when capped, got %q", summary)
	}
	if !strings.Contains(summary, "还有 2 条未通过命令未展开") {
		t.Fatalf("summary should report omitted command failures, got %q", summary)
	}
}

func TestCompactFailedSubAgentDynamicToolResultsPrefersActionableLateFailure(t *testing.T) {
	tools := make([]CodingSubAgentDynamicToolResult, 0, codingSubAgentFailedVerificationSummaryMax+2)
	for i := 0; i < codingSubAgentFailedVerificationSummaryMax+2; i++ {
		tools = append(tools, CodingSubAgentDynamicToolResult{
			Tool:      "call_mcp_tool",
			Name:      fmt.Sprintf("browser/tool-%02d", i),
			Succeeded: false,
			Summary:   "ordinary prelude only",
		})
	}
	tools[len(tools)-1].Summary = "ordinary prelude\n[stderr] MCP call failed: browser closed"

	summary := compactFailedSubAgentDynamicToolResults(tools)
	if !strings.Contains(summary, "browser/tool-06 -> MCP call failed: browser closed") {
		t.Fatalf("late actionable MCP failure should remain visible, got %q", summary)
	}
	if strings.Contains(summary, "browser/tool-00") || strings.Contains(summary, "browser/tool-01") {
		t.Fatalf("summary should omit oldest low-signal failures when capped, got %q", summary)
	}
	if !strings.Contains(summary, "... 2 more") {
		t.Fatalf("summary should report omitted dynamic failures, got %q", summary)
	}
}

func TestCompactFailedSubAgentDynamicToolResultsPrefersDiagnosticsOverExitStatus(t *testing.T) {
	tools := make([]CodingSubAgentDynamicToolResult, 0, codingSubAgentFailedVerificationSummaryMax+2)
	for i := 0; i < codingSubAgentFailedVerificationSummaryMax+2; i++ {
		tools = append(tools, CodingSubAgentDynamicToolResult{
			Tool:      "call_mcp_tool",
			Name:      fmt.Sprintf("browser/tool-%02d", i),
			Succeeded: false,
			Summary:   "Error: process exited with code 1.",
		})
	}
	tools[0].Summary = "ordinary prelude\nTypeError: cannot read property id"

	summary := compactFailedSubAgentDynamicToolResults(tools)
	if !strings.Contains(summary, "browser/tool-00 -> TypeError: cannot read property id") {
		t.Fatalf("old actionable dynamic tool diagnostic should outrank newer exit-status-only failures, got %q", summary)
	}
	if strings.Contains(summary, "browser/tool-01") || strings.Contains(summary, "browser/tool-02") {
		t.Fatalf("summary should omit older exit-status-only dynamic tool failures when capped, got %q", summary)
	}
	if !strings.Contains(summary, "... 2 more") {
		t.Fatalf("summary should report omitted dynamic failures, got %q", summary)
	}
}

func TestCompactFailedSubAgentDynamicToolResultsDedupesRepeatedFailures(t *testing.T) {
	tools := []CodingSubAgentDynamicToolResult{
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "ordinary prelude\n[stderr] MCP call failed: browser closed"},
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "MCP call failed: browser closed"},
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "MCP call failed: timeout"},
		{Tool: "call_mcp_tool", Name: "project/search", Succeeded: false, Summary: "MCP call failed: browser closed"},
	}

	summary := compactFailedSubAgentDynamicToolResults(tools)
	if strings.Count(summary, "call_mcp_tool browser/screenshot -> MCP call failed: browser closed") != 1 {
		t.Fatalf("repeated same-target same-diagnostic failure should appear once, got %q", summary)
	}
	if !strings.Contains(summary, "call_mcp_tool browser/screenshot -> MCP call failed: timeout") {
		t.Fatalf("different diagnostic for same target should remain visible, got %q", summary)
	}
	if !strings.Contains(summary, "call_mcp_tool project/search -> MCP call failed: browser closed") {
		t.Fatalf("same diagnostic for different target should remain visible, got %q", summary)
	}
}

func TestSummarizeSubAgentQuality(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality("not_needed", "not_needed", false, nil, nil, nil, 0, nil, nil)
	if status != "passed" || count != 0 || !strings.Contains(summary, "no file changes") {
		t.Fatalf("empty quality summary = %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, 0, nil, nil)
	if status != "passed" || count != 0 || !strings.Contains(summary, "passed") {
		t.Fatalf("passed quality summary = %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("missing", "missing", false, []string{"main.go"}, nil, []CodingSubAgentCommandResult{{Command: "npm test", Succeeded: false, Summary: "jest failed\\nfull output"}}, 0, nil, nil)
	if status != "failed" || count != 4 || !strings.Contains(summary, "1 command(s) failed: npm test -> jest failed") || !strings.Contains(summary, "verification not run") || !strings.Contains(summary, "no exploration before existing-file edits") {
		t.Fatalf("failed quality summary = %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: false, Summary: "command exited with code 1"},
		{Command: "npm test", Succeeded: false, Summary: "ordinary prelude\n[stderr] jest failed: expected true"},
	}, 0, nil, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "2 command(s) failed: npm test -> jest failed: expected true") || strings.Contains(summary, "go test ./...") || strings.Contains(summary, "ordinary prelude") {
		t.Fatalf("unresolved failed commands should fail quality and prefer actionable diagnostics, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./old", Succeeded: false, Summary: "old compile error", seq: 2},
		{Command: "go test ./new", Succeeded: false, Summary: "new compile error", seq: 3},
	}, 1, nil, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "2 command(s) failed: go test ./new -> new compile error") || strings.Contains(summary, "go test ./old") {
		t.Fatalf("failed command summary should prefer latest actionable diagnostic, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./old", Succeeded: false, Summary: "command exited with code 1", seq: 2},
		{Command: "go test ./new", Succeeded: false, Summary: "command exited with code 1", seq: 3},
	}, 1, nil, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "2 command(s) failed: go test ./new -> command exited with code 1") || strings.Contains(summary, "go test ./old") {
		t.Fatalf("failed command summary should fall back to latest failure, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "npm test", Succeeded: false, Summary: "jest failed", seq: 2},
		{Command: "npm   test", Succeeded: true, Summary: "ok", seq: 3},
	}, 1, nil, nil)
	if status != "passed" || count != 0 || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("failed command resolved by a later equivalent success should pass, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: `cmd /c "del C:\\work\\prog-test\\*.*"`, Succeeded: false, Summary: "Are you sure (Y/N)?\ncommand exited with code 1", seq: 2},
		{Command: `cmd /c "del /F /Q C:\\work\\prog-test\\*.*"`, Succeeded: true, Summary: "", seq: 3},
	}, 1, nil, nil)
	if status != "passed" || count != 0 || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("forced quiet delete retry should resolve its interactive predecessor, got %q, %q, %d", status, summary, count)
	}
	if unresolved := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `cmd /c "erase C:\\work\\prog-test\\*.*"`, Succeeded: false, Summary: "Are you sure (Y/N)?\ncommand exited with code 1", seq: 2},
		{Command: `cmd /c "erase /QF C:\\work\\prog-test\\*.*"`, Succeeded: true, seq: 3},
	}); len(unresolved) != 0 {
		t.Fatalf("combined force/quiet erase retry should resolve its interactive predecessor, got %#v", unresolved)
	}
	if unresolved := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `cmd /c "del C:\\work\\prog-test\\one.*"`, Succeeded: false, Summary: "command exited with code 1", seq: 2},
		{Command: `cmd /c "del /F /Q C:\\work\\prog-test\\two.*"`, Succeeded: true, seq: 3},
	}); len(unresolved) != 1 {
		t.Fatalf("successful delete of a different target must not resolve the failure, got %#v", unresolved)
	}
	if unresolved := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `cmd /c "del C:\\work\\prog-test\\*.*"`, WorkingDir: `C:\\work\\one`, Succeeded: false, Summary: "command exited with code 1", seq: 2},
		{Command: `cmd /c "del /F /Q C:\\work\\prog-test\\*.*"`, WorkingDir: `C:\\work\\two`, Succeeded: true, seq: 3},
	}); len(unresolved) != 1 {
		t.Fatalf("successful delete from a different working directory must not resolve the failure, got %#v", unresolved)
	}
	if unresolved := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `cmd /c "del C:\\work\\prog-test\\*.*"`, Succeeded: false, Summary: "command exited with code 1", seq: 2},
		{Command: `cmd /c "del /FS C:\\work\\prog-test\\*.*"`, Succeeded: true, seq: 3},
	}); len(unresolved) != 1 {
		t.Fatalf("delete retry with a behavior-changing switch must not resolve the failure, got %#v", unresolved)
	}
	if unresolved := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{
		{Command: `cmd /c "del C:\\work\\prog-test\\*.*"`, Succeeded: false, Summary: "command exited with code 1", seq: 2},
		{Command: `cmd /c "del -qf C:\\work\\prog-test\\*.*"`, Succeeded: true, seq: 3},
	}); len(unresolved) != 1 {
		t.Fatalf("non-Windows dash arguments must not be treated as del switches, got %#v", unresolved)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: false, Summary: "failed", seq: 2},
		{Command: "pytest   tests", Succeeded: true, Summary: "no tests collected in 0.01s", seq: 3},
	}, 1, nil, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "pytest   tests -> no tests collected") || strings.Contains(summary, "passed") {
		t.Fatalf("empty verification success should not resolve earlier command failure, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("missing", "passed", true, []string{"new.go"}, []string{"new.go"}, []CodingSubAgentCommandResult{{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, 0, nil, nil)
	if status != "passed" || count != 0 || !strings.Contains(summary, "passed") {
		t.Fatalf("created-only quality summary should not require exploration, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: false, seq: 1},
		{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2, nil, nil)
	if status != "passed" || count != 0 || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("stale pre-edit command failure should not warn after fresh pass, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "failed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./...", Succeeded: false, Summary: "compile failed"}}, 0, []CodingSubAgentGuardrailViolation{{Tool: "bash"}}, nil)
	if status != "failed" || count != 2 || !strings.Contains(summary, "guardrail") || !strings.Contains(summary, "verification failed: 1 command(s) failed: go test ./... -> compile failed") {
		t.Fatalf("failed quality summary = %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{{Command: "Set-Content src\\a.go x", Succeeded: false, Summary: "blocked"}}, 0, []CodingSubAgentGuardrailViolation{{Tool: "bash", Command: "Set-Content src\\a.go x"}}, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "guardrail") || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("guardrail-blocked command should not be duplicated as command failure, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, nil, nil, []CodingSubAgentCommandResult{
		{Command: `cd D:\test\build && cmake --build D:\test\build --config Debug`, Succeeded: false, Summary: "blocked", seq: 2},
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 4},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 5},
	}, 0, []CodingSubAgentGuardrailViolation{{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryCommand,
		Command:  `cd D:\test\build && cmake --build D:\test\build --config Debug`,
		Summary:  "PowerShell command compatibility: uses bash-only syntax such as `&&`.",
		seq:      3,
	}}, nil)
	if status != "passed" || count != 0 || strings.Contains(summary, "guardrail") || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("resolved PowerShell compatibility guardrail should not fail no-change quality, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, nil, nil, []CodingSubAgentCommandResult{
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 4},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 5},
	}, 0, []CodingSubAgentGuardrailViolation{{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryCommand,
		Command:  `& "C:\Program Files\Microsoft Visual Studio\18\Community\Common7\Tools\Launch-VsDevShell.ps1" -Arch amd64 -HostArch amd64 2>&1; Get-Command cl.exe`,
		Summary:  `PowerShell exception: 无法加载文件 C:\Program Files\Microsoft Visual Studio\18\Community\Common7\Tools\Launch-VsDevShell.ps1，因为在此系统上禁止运行脚本。about_Execution_Policies`,
		seq:      3,
	}}, nil)
	if status != "passed" || count != 0 || strings.Contains(summary, "guardrail") {
		t.Fatalf("PowerShell execution-policy setup guardrail should be resolved by later successful verification, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, nil, nil, []CodingSubAgentCommandResult{
		{Command: "Get-ChildItem .", Succeeded: true, Summary: "CMakeLists.txt", seq: 4},
	}, 0, []CodingSubAgentGuardrailViolation{{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryCommand,
		Command:  `& "C:\Program Files\Microsoft Visual Studio\18\Community\Common7\Tools\Launch-VsDevShell.ps1" -Arch amd64 -HostArch amd64`,
		Summary:  `PowerShell exception: running scripts is disabled on this system. about_Execution_Policies`,
		seq:      3,
	}}, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "guardrail") {
		t.Fatalf("PowerShell setup guardrail should require later verification success, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, nil, nil, []CodingSubAgentCommandResult{
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 2},
	}, 0, []CodingSubAgentGuardrailViolation{{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryCommand,
		Command:  `cmake --build D:\test\build --config Debug`,
		Summary:  "PowerShell command compatibility: uses bash-only syntax such as `&&`.",
		seq:      3,
	}}, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "guardrail") {
		t.Fatalf("earlier success should not resolve later guardrail, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, nil, nil, []CodingSubAgentCommandResult{
		{Command: "git reset --hard HEAD", Succeeded: false, Summary: "blocked", seq: 2},
		{Command: "git status", Succeeded: true, Summary: "clean", seq: 3},
	}, 0, []CodingSubAgentGuardrailViolation{{
		Tool:     "bash",
		Category: codingSubAgentGuardrailCategoryGit,
		Command:  "git reset --hard HEAD",
		Summary:  "blocked destructive git command",
		seq:      2,
	}}, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "guardrail") {
		t.Fatalf("destructive guardrail should remain blocking, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{{Command: "Git   reset --hard HEAD", Succeeded: false, Summary: "blocked"}}, 0, []CodingSubAgentGuardrailViolation{{Tool: "bash", Command: "git reset --hard head"}}, nil)
	if status != "failed" || count != 1 || !strings.Contains(summary, "guardrail") || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("equivalent guardrail-blocked command should not be duplicated as command failure, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, []CodingSubAgentCommandResult{{Command: "npm test", Succeeded: false, Summary: "ordinary prelude\n[stderr] jest failed"}}, 0, []CodingSubAgentGuardrailViolation{{Tool: "bash", Command: "Set-Content src\\a.go x"}}, nil)
	if status != "failed" || count != 2 || !strings.Contains(summary, "guardrail") || !strings.Contains(summary, "npm test -> jest failed") || strings.Contains(summary, "ordinary prelude") {
		t.Fatalf("unrelated failed command should still be reported with guardrail, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, nil, 0, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "ordinary prelude\n[stderr] MCP call failed: browser closed"}})
	if status != "failed" || count != 1 || !strings.Contains(summary, "1 dynamic tool failed") || !strings.Contains(summary, "call_mcp_tool browser/screenshot -> MCP call failed") || strings.Contains(summary, "ordinary prelude") {
		t.Fatalf("unresolved failed dynamic tool should fail quality summary, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, nil, 0, nil, []CodingSubAgentDynamicToolResult{{Tool: "knowledge_search", Name: "project conventions", Succeeded: false, Summary: "knowledge backend unavailable"}})
	if status != "passed" || count != 0 || strings.Contains(summary, "dynamic tool failed") {
		t.Fatalf("optional knowledge search failure must not invalidate verified work, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, nil, 0, nil, []CodingSubAgentDynamicToolResult{{Tool: "code_search", Succeeded: false, Summary: "path not found: test-prog. Omit path to search the project."}})
	if status != "passed" || count != 0 || strings.Contains(summary, "dynamic tool failed") {
		t.Fatalf("code_search path correction must not invalidate verified work, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, nil, 1, nil, []CodingSubAgentDynamicToolResult{
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "browser closed", seq: 2},
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: true, Summary: "ok", seq: 3},
	})
	if status != "passed" || count != 0 || strings.Contains(summary, "dynamic tool failed") {
		t.Fatalf("failed dynamic tool resolved by later same-target success should pass, got %q, %q, %d", status, summary, count)
	}

	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, nil, 2, nil, []CodingSubAgentDynamicToolResult{
		{Tool: "manage_skill", Name: "impeccable", Succeeded: false, Summary: "failed before edit", seq: 1},
		{Tool: "manage_skill", Name: "impeccable", Succeeded: true, Summary: "ok", seq: 3},
	})
	if status != "passed" || count != 0 || strings.Contains(summary, "dynamic tool failed") {
		t.Fatalf("stale pre-edit dynamic failure should not warn after fresh success, got %q, %q, %d", status, summary, count)
	}
	status, summary, count = summarizeSubAgentQuality("explored", "passed", true, []string{"main.go"}, nil, nil, 1, nil, []CodingSubAgentDynamicToolResult{
		{Tool: "manage_skill", Succeeded: false, Summary: "missing required argument name", seq: 2},
		{Tool: "manage_skill", Name: "impeccable", Succeeded: true, Summary: "ok", seq: 3},
	})
	if status != "failed" || count != 1 || !strings.Contains(summary, "dynamic tool failed") || !strings.Contains(summary, "missing required argument name") {
		t.Fatalf("target-less dynamic argument failure should not be resolved by later same-tool success, got %q, %q, %d", status, summary, count)
	}
}

func TestSummarizeSubAgentNoChangeEvidence(t *testing.T) {
	warning := summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, nil)
	if warning == "" || !strings.Contains(warning, "no file changes") {
		t.Fatalf("empty no-change task should warn about missing evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, []string{"src/a.go"}, nil, nil, nil)
	if warning != "" {
		t.Fatalf("read evidence should satisfy no-change task, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, []CodingSubAgentSearchResult{{Tool: "codegraph", Query: "codegraph explore handler", Succeeded: true, Summary: "Found 3 symbols in handlers.go"}}, nil, nil)
	if warning != "" {
		t.Fatalf("successful search evidence should satisfy no-change task, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, []CodingSubAgentSearchResult{{Tool: "codegraph", Query: "missing handler", Succeeded: true, Summary: "No results found"}}, nil, nil)
	if warning == "" {
		t.Fatalf("empty-result search evidence should not satisfy no-change task")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, []CodingSubAgentSearchResult{{Tool: "list_directory", Path: "src", Succeeded: true, Summary: "README.md\nmain.go"}}, nil, nil)
	if warning != "" {
		t.Fatalf("successful list_directory evidence should satisfy no-change task, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, []CodingSubAgentSearchResult{{Tool: "list_directory", Path: "src", Succeeded: false}}, nil, nil)
	if warning == "" {
		t.Fatalf("failed list_directory evidence should not satisfy no-change task")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, nil)
	if warning != "" {
		t.Fatalf("successful verification evidence should satisfy no-change task, got %q", warning)
	}

	// T5 acceptance: run built binary + list tree without writing files.
	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{
		{Command: "cd /home/sysinfo6 && ./sysinfo", Succeeded: true, Summary: "Kernel / OS Information\nCPU Information\n"},
		{Command: "tree /home/sysinfo6 2>/dev/null || ls -R /home/sysinfo6", Succeeded: true, Summary: "/home/sysinfo6\nCMakeLists.txt\nsrc\n"},
	}, nil)
	if warning != "" {
		t.Fatalf("successful ./sysinfo acceptance run should satisfy no-change evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{
		{Command: "python3 main.py", Succeeded: true, Summary: "hello from app\n"},
	}, nil)
	if warning != "" {
		t.Fatalf("python3 main.py acceptance run should satisfy no-change evidence, got %q", warning)
	}

	if !isSubAgentVerificationCommand("./sysinfo") || !isSubAgentVerificationCommand("cd /tmp && ./build/app") {
		t.Fatal("project-relative executable runs should count as verification commands")
	}
	if isSubAgentVerificationCommand("/bin/rm -rf /tmp/x") || isSubAgentVerificationCommand("/usr/bin/ls") {
		t.Fatal("system absolute binaries must not count as verification")
	}
	if isSubAgentVerificationCommand("/home/sysinfo6/sysinfo") {
		// Prefer `./sysinfo` after cd; absolute home paths are not auto-acceptance.
		t.Fatal("absolute non-runner project paths should not auto-count (use ./sysinfo)")
	}
	if isSubAgentVerificationCommand("./vendor/bin/php-cs-fixer fix") {
		t.Fatal("mutating path executable subcommand must not count as verification")
	}
	if isSubAgentVerificationCommand("./vendor/bin/phpunit --list-groups") {
		t.Fatal("list-only path runner must not count as verification")
	}
	if !isSubAgentVerificationCommand("./vendor/bin/phpunit") {
		t.Fatal("vendor/bin/phpunit should still count as verification")
	}
	if !isSubAgentVerificationCommand("vendor/bin/phpunit") {
		t.Fatal("bare vendor/bin/phpunit should count via basename runner rules")
	}
	if !subAgentInspectionProbeCommand("tree /home/sysinfo6") {
		t.Fatal("tree should count as inspection probe")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: true, Summary: "captured screenshot"}})
	if warning != "" {
		t.Fatalf("successful inspection dynamic tool should satisfy no-change task, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: true, Summary: "(无输出)"}})
	if warning == "" {
		t.Fatalf("empty-output MCP inspection should not satisfy no-change inspection evidence")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "knowledge_search", Succeeded: true, Summary: "No results found for query: settings handler"}})
	if warning == "" {
		t.Fatalf("empty-result knowledge search should not satisfy no-change inspection evidence")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "knowledge_search", Succeeded: true, Summary: "Found 2 results: settings handler, config store"}})
	if warning != "" {
		t.Fatalf("non-empty knowledge search should satisfy no-change inspection evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Succeeded: true}})
	if warning == "" {
		t.Fatalf("unnamed MCP tool call should not satisfy no-change inspection evidence")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "github/create_issue", Succeeded: true}})
	if warning == "" {
		t.Fatalf("mutating MCP tool call should not satisfy no-change inspection evidence")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "github/createIssue", Succeeded: true, Summary: "created issue"}})
	if warning == "" {
		t.Fatalf("camelCase mutating MCP tool call should not satisfy no-change inspection evidence")
	}

	for _, name := range []string{
		"files/renameFile",
		"cms/publish_page",
		"server/restart-server",
		"process/startServer",
		"jobs/stopJob",
		"comments/addComment",
		"records/upsert_record",
		"threads/archiveThread",
		"requests/approve-request",
		"flags/disableFeature",
	} {
		warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: name, Succeeded: true, Summary: "ok"}})
		if warning == "" {
			t.Fatalf("mutating MCP tool call %q should not satisfy no-change inspection evidence", name)
		}
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "contacts/addressLookup", Succeeded: true, Summary: "found address"}})
	if warning != "" {
		t.Fatalf("read-only MCP tool with name starting address should satisfy no-change inspection evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "runtime/info", Succeeded: true, Summary: "runtime status"}})
	if warning != "" {
		t.Fatalf("read-only MCP tool with name starting runtime should satisfy no-change inspection evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "manage_skill", Name: "impeccable", Succeeded: true}})
	if warning == "" {
		t.Fatalf("manage_skill alone should not satisfy no-change inspection evidence")
	}

	warning = summarizeSubAgentNoChangeEvidence([]string{"src/a.go"}, nil, nil, nil, nil, nil)
	if warning != "" {
		t.Fatalf("changed task should not use no-change evidence warning, got %q", warning)
	}

	// Remote env-check steps often only run version probes / ls without file edits.
	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:   `g++ --version 2>&1; echo "---"; cmake --version 2>&1; echo "---"; make --version 2>&1`,
		Succeeded: true,
		Summary:   "g++ (Ubuntu 9.4.0) 9.4.0\ncmake version 3.31.11\nGNU Make 4.1",
	}}, nil)
	if warning != "" {
		t.Fatalf("successful toolchain version probe should satisfy no-change inspection evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:   "ls -la /home/sysinfo3 2>&1; echo \"---EXIT_CODE:$?\"",
		Succeeded: false,
		Summary:   "-bash: cd: /home/sysinfo3: No such file or directory\nEXIT: 1",
	}}, nil)
	if warning != "" {
		t.Fatalf("soft missing-path ls probe should satisfy no-change inspection evidence, got %q", warning)
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:   "ls -la /home 2>&1",
		Succeeded: true,
		Summary:   "total 44\ndrwxr-xr-x 10 root root 4096 Jul 19 13:22 .\ndrwxr-xr-x  3 root root 4096 Jul 16 04:39 sysinfo",
	}}, nil)
	if warning != "" {
		t.Fatalf("successful ls inspection probe should satisfy no-change inspection evidence, got %q", warning)
	}

	// Anti-loophole: echo-only / empty probes must not clear the no-change gate.
	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:   `echo "done"`,
		Succeeded: true,
		Summary:   "done",
	}}, nil)
	if warning == "" {
		t.Fatalf("echo-only command must not satisfy no-change inspection evidence")
	}

	warning = summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:   "true",
		Succeeded: true,
		Summary:   "",
	}}, nil)
	if warning == "" {
		t.Fatalf("true no-op must not satisfy no-change inspection evidence")
	}
}

func TestSoftInspectionProbeFailureIsNotUnresolved(t *testing.T) {
	failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "ls -la /home/sysinfo3 2>&1; echo \"---EXIT_CODE:$?\"",
		Succeeded: false,
		Summary:   "-bash: cd: /home/sysinfo3: No such file or directory\nEXIT: 1",
	}})
	if len(failed) != 0 {
		t.Fatalf("missing-path env probe must not block step progression, got %#v", failed)
	}

	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   `ls "C:\\Users\\ma139\\Desktop\\prog-test\\build\\snake.exe" && file "C:\\Users\\ma139\\Desktop\\prog-test\\build\\snake.exe"`,
		Succeeded: false,
		Summary:   "PowerShell exception: 无法将“file”项识别为 cmdlet、函数、脚本文件或可运行程序的名称。",
	}})
	if len(failed) != 0 {
		t.Fatalf("missing Unix file(1) on Windows must be a soft inspect probe, got %#v", failed)
	}

	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "g++ -o app main.cpp",
		Succeeded: false,
		Summary:   "main.cpp:1:1: error: fatal error\nEXIT: 1",
	}})
	if len(failed) != 1 {
		t.Fatalf("hard compile failure must remain unresolved, got %#v", failed)
	}

	// Read-only search tools use exit 1 for an ordinary no-match result. A
	// post-edit hygiene/search probe must not invalidate otherwise verified work.
	for _, command := range []string{
		`rg "TODO|FIXME" src`,
		`grep -R "TODO" src`,
		`git grep "TODO" -- src`,
	} {
		failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
			Command: command, Succeeded: false, Summary: "EXIT: 1",
		}})
		if len(failed) != 0 {
			t.Fatalf("no-match search %q must be soft, got %#v", command, failed)
		}
	}
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command: `rg "TODO" src`, Succeeded: false,
		Summary: "status: completed\nexit_code: 1 process_alive: false\nno matches",
	}})
	if len(failed) != 0 {
		t.Fatalf("background no-match search must be soft, got %#v", failed)
	}
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command: `rg "TODO" src`, Succeeded: false,
		Summary: "command echo: EXIT: 2\nno matches\nEXIT: 1\nroot@host:/repo#",
	}})
	if len(failed) != 0 {
		t.Fatalf("final instrumented exit marker must win over command echo noise, got %#v", failed)
	}
	for _, summary := range []string{
		"EXIT: 1\nsearch transport failed",
		"EXIT: 1\nEXIT: 2",
	} {
		if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
			Command: `rg TODO src`, Succeeded: false, Summary: summary,
		}) {
			t.Fatalf("an earlier program marker must not override later operational output: %q", summary)
		}
	}
	for _, tc := range []CodingSubAgentCommandResult{
		{Command: `rg "[" src`, Succeeded: false, Summary: "regex parse error\nEXIT: 2"},
		{Command: `rg TODO src`, Succeeded: false, Summary: "no matches reported before I/O error\nEXIT: 2"},
		{Command: `rg TODO src`, Succeeded: false, Summary: `diagnostic echo: EXIT: 1`},
		{Command: `rg TODO src`, Succeeded: false, Summary: "bash: rg: command not found\nEXIT: 127"},
		{Command: `rg TODO private`, Succeeded: false, Summary: "permission denied\nEXIT: 2"},
		{Command: `rg TODO src && go test ./...`, Succeeded: false, Summary: "EXIT: 1"},
		{Command: `rg --files missing-dir`, Succeeded: false, Summary: "rg: missing-dir: IO error\nEXIT: 2"},
	} {
		if subAgentCommandIsSoftInspectionProbeFailure(tc) {
			t.Fatalf("search operational/compound failure must stay hard: %#v", tc)
		}
	}

	// Toolchain probe failure is diagnostic-resolvable only after later verify,
	// not a soft missing-path probe.
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "g++ --version 2>&1",
		Succeeded: false,
		Summary:   "bash: g++: command not found\nEXIT: 127",
	}})
	if len(failed) != 1 {
		t.Fatalf("missing toolchain must remain unresolved without later verification, got %#v", failed)
	}

	// Exact T1 inventory shape from production workbench (sysinfo11): chain of
	// version probes with echo "---" separators; clang++ missing must be soft.
	t1InventoryCmd := `g++ --version 2>&1; echo "---"; clang++ --version 2>&1; echo "---"; cmake --version 2>&1; echo "---"; make --version 2>&1; echo "---"; pkg-config --version 2>&1`
	t1InventorySummary := strings.Join([]string{
		"g++ (Ubuntu 9.4.0-1ubuntu1~18.04) 9.4.0",
		"Copyright (C) 2019 Free Software Foundation, Inc.",
		"---",
		"sh: 1: clang++: not found",
		"---",
		"cmake version 3.31.11",
		"---",
		"GNU Make 4.1",
		"Built for x86_64-pc-linux-gnu",
		"---",
		"0.29.1",
		"EXIT: 127",
	}, "\n")
	if !subAgentDiagnosticProbeCommand(t1InventoryCmd) {
		t.Fatal("T1 g++/clang++/cmake/make/pkg-config inventory must be a diagnostic probe")
	}
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: t1InventoryCmd, Succeeded: false, Summary: t1InventorySummary,
	}) {
		t.Fatal("T1 inventory with optional clang++ missing should be soft")
	}
	if failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command: t1InventoryCmd, Succeeded: false, Summary: t1InventorySummary,
	}}); len(failed) != 0 {
		t.Fatalf("T1 inventory soft failure must not stay unresolved, got %#v", failed)
	}
	cbT1 := &remoteCodingCallbacks{task: "[Plan step T1/5] 探索远端环境与工作目录"}
	cbT1.trackRemoteCommand(t1InventoryCmd, "/home/sysinfo11", t1InventorySummary, false)
	cbT1.trackRemoteCommand("cmake --version", "/home/sysinfo11", "cmake version 3.31.11\nEXIT: 0", true)
	resT1 := cbT1.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status: "success", Summary: "环境就绪，可进入 T2", ToolCalls: 2,
	})
	if resT1.Status != "success" || strings.Contains(resT1.Summary, "## 命令状态") {
		t.Fatalf("T1 remote quality gate must pass with optional clang++ missing, got %#v", resT1)
	}

	// Truncated audit summary: only clang++ not-found remains (successful g++
	// banner dropped by compactCommandResult). Still soft via multi-tool inventory.
	truncatedOnlyClangMissing := "sh: 1: clang++: not found\nEXIT: 127"
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: t1InventoryCmd, Succeeded: false, Summary: truncatedOnlyClangMissing,
	}) {
		t.Fatal("truncated summary with only optional clang++ missing must still be soft")
	}
	if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: t1InventoryCmd, Succeeded: false,
		Summary: "bash: g++: command not found\nsh: 1: clang++: not found\nEXIT: 127",
	}) {
		t.Fatal("when every probed compiler is not-found, inventory must stay hard")
	}

	// Multi-compiler inventory: g++/gcc present, optional clang++ missing.
	// T1 env exploration documents this; must not hard-fail the step.
	inventoryCmd := `echo "=== g++ ==="; g++ --version 2>&1; echo "=== gcc ==="; gcc --version 2>&1; echo "=== clang++ ==="; clang++ --version 2>&1`
	inventorySummary := strings.Join([]string{
		"=== g++ ===",
		"g++ (Ubuntu 9.4.0-1ubuntu1~18.04) 9.4.0",
		"Copyright (C) 2019 Free Software Foundation, Inc.",
		"=== gcc ===",
		"gcc (Ubuntu 9.4.0-1ubuntu1~18.04) 9.4.0",
		"Copyright (C) 2019 Free Software Foundation, Inc.",
		"=== clang++ ===",
		"sh: 1: clang++: not found",
		"EXIT: 127",
	}, "\n")
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command:   inventoryCmd,
		Succeeded: false,
		Summary:   inventorySummary,
	}) {
		t.Fatal("partial multi-compiler version inventory with optional clang++ missing should be soft")
	}
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   inventoryCmd,
		Succeeded: false,
		Summary:   inventorySummary,
	}})
	if len(failed) != 0 {
		t.Fatalf("partial toolchain inventory must not block T1 progression, got %#v", failed)
	}

	// All compilers missing: still hard (no successful version banner).
	allMissing := strings.Join([]string{
		"=== g++ ===",
		"bash: g++: command not found",
		"=== clang++ ===",
		"sh: 1: clang++: not found",
		"EXIT: 127",
	}, "\n")
	if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command:   inventoryCmd,
		Succeeded: false,
		Summary:   allMissing,
	}) {
		t.Fatal("inventory with every toolchain missing must stay hard")
	}

	// Real remote PTY dumps echo the probe command (`g++ --version`) even when
	// the binary is missing. That must stay hard — do not treat flag text as
	// a successful version banner.
	ptyMissingOnly := strings.Join([]string{
		"[ssh_root@host:22_1] 状态: running",
		"$ cd '/home/sysinfo8'",
		"sh -lc 'g++ --version 2>&1; clang++ --version 2>&1'",
		"bash: g++: command not found",
		"sh: 1: clang++: not found",
		"EXIT: 127",
	}, "\n")
	if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command:   `g++ --version 2>&1; clang++ --version 2>&1`,
		Succeeded: false,
		Summary:   ptyMissingOnly,
	}) {
		t.Fatal("PTY dump containing --version flags without real version output must stay hard")
	}
	if subAgentSummaryLooksLikeSuccessfulToolchainVersion(strings.ToLower(strings.Join(strings.Fields(ptyMissingOnly), " "))) {
		t.Fatal("PTY command echo must not count as successful toolchain version output")
	}

	// MSYS/Windows banners use g++.exe (…); still counts as successful output.
	msysPartial := strings.Join([]string{
		"g++.exe (Rev6, Built by MSYS2 project) 13.2.0",
		"sh: 1: clang++: not found",
		"EXIT: 127",
	}, "\n")
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command:   `g++ --version 2>&1; clang++ --version 2>&1`,
		Succeeded: false,
		Summary:   msysPartial,
	}) {
		t.Fatal("MSYS g++.exe version banner + optional clang++ missing should be soft")
	}

	// echo inventory banners with tool names must still classify as diagnostic probes.
	if !subAgentDiagnosticProbeCommand(inventoryCmd) {
		t.Fatal("multi-compiler inventory with echo === g++ === banners should be a diagnostic probe")
	}

	// End-to-end remote T1: env ready + optional clang++ missing must pass.
	cb := &remoteCodingCallbacks{task: "[Plan step T1/5] 探索远端环境与工作目录"}
	cb.trackRemoteCommand("uname -a", "/home/sysinfo8", "Linux VM-0-4-ubuntu 4.15.0\nEXIT: 0", true)
	cb.trackRemoteCommand(inventoryCmd, "/home/sysinfo8", inventorySummary, false)
	cb.trackRemoteCommand("cmake --version", "/home/sysinfo8", "cmake version 3.31.11\nEXIT: 0", true)
	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "T1 complete: g++ 9.4.0 + cmake ready; clang++ not installed",
		ToolCalls: 3,
	})
	if result.Status != "success" {
		t.Fatalf("T1 with optional clang++ missing should succeed, got %#v", result)
	}
	if strings.Contains(result.Summary, "## 命令状态") || strings.Contains(result.Error, "command(s) failed") {
		t.Fatalf("optional missing clang++ must not produce command failure gate, got %#v", result)
	}

	// Production T1 (sysinfo13): which g++ gcc clang++ cmake make && versions…
	// GNU which exits 1 when clang++ is missing and prints only found paths
	// (no "clang++: not found" line). Version probes after && never run.
	whichInventoryCmd := `which g++ gcc clang++ cmake make && echo "---versions---" && g++ --version 2>&1 | head -3 && cmake --version 2>&1 | head -2 && make --version 2>&1 | head -2`
	whichInventorySummary := strings.Join([]string{
		"[ssh_root@www.driverdevelop.com:22_1] 状态: running",
		"$ cd '/home/sysinfo13'",
		`sh -lc 'which g++ gcc clang++ cmake make && echo "---versions---" && g++ --version 2>&1 | head -3'`,
		"/usr/bin/g++",
		"/usr/bin/gcc",
		"/usr/bin/cmake",
		"/usr/bin/make",
		"",
		"EXIT: 1",
	}, "\n")
	if !subAgentToolchainInventoryOnlyCommand(whichInventoryCmd) {
		t.Fatal("which + version | head compound must classify as toolchain inventory-only")
	}
	if tools := subAgentWhichInventoryToolsInCommand(whichInventoryCmd); len(tools) < 4 {
		t.Fatalf("which inventory must list multi tools, got %#v", tools)
	}
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: whichInventoryCmd, Succeeded: false, Summary: whichInventorySummary,
	}) {
		t.Fatal("production which inventory with optional clang++ missing must be soft")
	}
	if failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command: whichInventoryCmd, Succeeded: false, Summary: whichInventorySummary,
	}}); len(failed) != 0 {
		t.Fatalf("which inventory soft failure must not stay unresolved, got %#v", failed)
	}
	// Required tool missing from which output → hard.
	whichMissingGxx := strings.Join([]string{
		"/usr/bin/cmake",
		"/usr/bin/make",
		"EXIT: 1",
	}, "\n")
	if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: whichInventoryCmd, Succeeded: false, Summary: whichMissingGxx,
	}) {
		t.Fatal("which inventory missing required g++/gcc must stay hard")
	}
	// A non-zero inventory containing only required tools has no evidence of an
	// optional absence, so it must preserve the failure for diagnosis.
	requiredOnlyWhichCmd := `which g++ gcc cmake make && echo "---versions---"`
	if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: requiredOnlyWhichCmd, Succeeded: false, Summary: strings.Join([]string{
			"/usr/bin/g++", "/usr/bin/gcc", "/usr/bin/cmake", "/usr/bin/make", "EXIT: 1",
		}, "\n"),
	}) {
		t.Fatal("failed required-only which inventory must stay hard")
	}
	// `false` is not part of an inventory. It must not be whitelisted merely
	// because a preceding optional compiler is absent.
	if subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: `which g++ gcc clang++ cmake make && false`,
		Summary: strings.Join([]string{
			"/usr/bin/g++", "/usr/bin/gcc", "/usr/bin/cmake", "/usr/bin/make", "EXIT: 1",
		}, "\n"),
	}) {
		t.Fatal("non-inventory command appended to which probe must stay hard")
	}
	// Production T2 regression: tree is optional on minimal Linux hosts. Its
	// absence must not fail a project step after the created files are otherwise
	// checked with CMake and g++ in later commands.
	treeThenBuildCmd := `tree /home/sysinfo15/ && echo "---" && cd /home/sysinfo15 && cmake -S . -B build_test_parse --dry-run 2>&1 | head -20 && echo "---" && g++ -std=c++17 -fsyntax-only src/main.cpp 2>&1`
	treeMissing := "sh: 1: tree: not found\nEXIT: 127"
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command: treeThenBuildCmd, Succeeded: false, Summary: treeMissing,
	}) {
		t.Fatal("missing optional tree display command must be soft")
	}
	if failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command: treeThenBuildCmd, Succeeded: false, Summary: treeMissing,
	}}); len(failed) != 0 {
		t.Fatalf("missing tree must not block T2 progression, got %#v", failed)
	}
	if status, summary := summarizeSubAgentVerification([]string{"/home/sysinfo15/src/main.cpp"}, []CodingSubAgentCommandResult{{
		Command: treeThenBuildCmd, Succeeded: false, Summary: treeMissing, seq: 2,
	}}, 1); status != codingSubAgentQualityMissing || !strings.Contains(summary, "did not reach") {
		t.Fatalf("tree-short-circuited build must require a separate verifier, got (%q, %q)", status, summary)
	}
	if !subAgentToolchainInventoryOnlyCommand(`command -v g++ clang++ && true`) {
		t.Fatal("command -v tool lookup should classify as inventory-only")
	}
	if subAgentToolchainInventoryOnlyCommand(`command make && which g++ clang++`) {
		t.Fatal("command without -v/-V can execute programs and must not classify as inventory-only")
	}
	cbWhich := &remoteCodingCallbacks{task: "[Plan step T1/5] 检查环境与工作目录"}
	cbWhich.trackRemoteCommand(whichInventoryCmd, "/home/sysinfo13", whichInventorySummary, false)
	cbWhich.trackRemoteCommand(
		`echo "=== g++ ===" && g++ --version 2>&1`,
		"/home/sysinfo13",
		"=== g++ ===\ng++ (Ubuntu 9.4.0-1ubuntu1~18.04) 9.4.0\nEXIT: 0",
		true,
	)
	resWhich := cbWhich.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status: "success", Summary: "环境就绪：g++/cmake/make 可用，clang++ 未安装", ToolCalls: 2,
	})
	if resWhich.Status != "success" || strings.Contains(resWhich.Summary, "## 命令状态") {
		t.Fatalf("T1 remote gate must pass on which-inventory optional miss, got %#v", resWhich)
	}

	// Workdir missing: ssh_bash cds first, so even version probes fail with cd error.
	// That is a soft env finding (project not created yet), not a hard task failure.
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:    `g++ --version 2>&1`,
		WorkingDir: "/home/sysinfo3",
		Succeeded:  false,
		Summary:    "-bash: cd: /home/sysinfo3: No such file or directory\nEXIT: 1",
	}})
	if len(failed) != 0 {
		t.Fatalf("cd-into-missing-workdir for a diagnostic probe must be soft, got %#v", failed)
	}
	if !subAgentCommandIsSoftInspectionProbeFailure(CodingSubAgentCommandResult{
		Command:   `g++ --version 2>&1`,
		Succeeded: false,
		Summary:   "-bash: cd: /home/sysinfo3: No such file or directory\nEXIT: 1",
	}) {
		t.Fatal("expected soft inspection failure for workdir cd error on version probe")
	}

	// Permission failures on path probes stay hard.
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "ls -la /root/secret",
		Succeeded: false,
		Summary:   "ls: cannot open directory '/root/secret': Permission denied\nEXIT: 2",
	}})
	if len(failed) != 1 {
		t.Fatalf("permission denied path probe must remain unresolved, got %#v", failed)
	}
}

func TestMissingWorkdirCdFailureCountsAsNoChangeEvidence(t *testing.T) {
	warning := summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:    `cmake --version`,
		WorkingDir: "/home/new-project",
		Succeeded:  false,
		Summary:    "-bash: cd: /home/new-project: No such file or directory\nEXIT: 1",
	}}, nil)
	if warning != "" {
		t.Fatalf("workdir-cd failure on diagnostic probe should satisfy no-change evidence, got %q", warning)
	}
}

func TestSilentExistenceTestFailureIsSoft(t *testing.T) {
	// Unix `test -d` fails with empty stdout when the path is missing.
	failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "test -d /home/sysinfo3",
		Succeeded: false,
		Summary:   "EXIT: 1",
	}})
	if len(failed) != 0 {
		t.Fatalf("silent test -d failure must be soft, got %#v", failed)
	}

	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "[ -f /home/sysinfo3/main.cpp ]",
		Succeeded: false,
		Summary:   "",
	}})
	if len(failed) != 0 {
		t.Fatalf("silent [ -f ] failure must be soft, got %#v", failed)
	}

	// Remote ssh_bash wraps the probe in a large script dump; still soft.
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   "test -d /home/sysinfo3",
		Succeeded: false,
		Summary:   "[ssh_root@host:22_1] 状态: running\n$ cd '/tmp/wt'\nsh -lc 'test -d /home/sysinfo3'\nEXIT: 1\n(base) root@host:~# ",
	}})
	if len(failed) != 0 {
		t.Fatalf("wrapped remote test -d failure must be soft, got %#v", failed)
	}

	// Non-existence string tests stay hard (not path-existence probes).
	failed = unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{{
		Command:   `test -n "$FOO"`,
		Succeeded: false,
		Summary:   "",
	}})
	if len(failed) != 1 {
		t.Fatalf("string test failure must remain unresolved, got %#v", failed)
	}

	warning := summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, []CodingSubAgentCommandResult{{
		Command:   "test -d /home/sysinfo3",
		Succeeded: false,
		Summary:   "",
	}}, nil)
	if warning != "" {
		t.Fatalf("silent existence test should satisfy no-change evidence, got %q", warning)
	}
}

func TestRemoteEnvCheckStepPassesNoChangeQualityGate(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{projectDir: "/tmp/maclaw-wt-1"}}
	// First probe intentionally targets a not-yet-created project path.
	cb.trackRemoteCommand(
		`ls -la /home/sysinfo3 2>&1; echo "---EXIT_CODE:$?"`,
		"/home/sysinfo3",
		"-bash: cd: /home/sysinfo3: No such file or directory\nEXIT: 1",
		false,
	)
	cb.trackRemoteCommand(
		`g++ --version 2>&1; echo "---"; cmake --version 2>&1; echo "---"; make --version 2>&1`,
		"/tmp",
		"g++ (Ubuntu 9.4.0) 9.4.0\ncmake version 3.31.11\nGNU Make 4.1\nEXIT: 0",
		true,
	)
	cb.trackRemoteCommand("ls -la /home 2>&1", "/tmp/maclaw-wt-1", "total 44\ndrwxr-xr-x 3 root root 4096 sysinfo\nEXIT: 0", true)

	result := cb.applyRemoteVerificationOutcome(&RemoteCodingSubAgentResult{
		Status:    "success",
		Summary:   "## ✅ 步骤 T1/5 完成 — 远端环境与目录检查报告\n目录不存在，可安全创建。g++/cmake/make 可用。",
		ToolCalls: 3,
	})
	if result.Status != "success" {
		t.Fatalf("remote env-check step should pass and advance to next plan step, got status=%q error=%q summary=%q", result.Status, result.Error, result.Summary)
	}
	if strings.Contains(result.Summary, "no file changes and no inspection or verification evidence") {
		t.Fatalf("env-check evidence must clear no-change gate, summary=%q", result.Summary)
	}
}

func TestNoChangeWithoutEvidenceAddsQualityFailure(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityNotNeeded, codingSubAgentQualityNotNeeded, false, nil, nil, nil, 0, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, nil))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "no file changes and no inspection or verification evidence") {
		t.Fatalf("empty no-change task should become a quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestExistingSubAgentModifiedFilesNormalizesPathSeparators(t *testing.T) {
	existing := existingSubAgentModifiedFiles([]string{"src/new_handler.go", "src/existing_handler.go"}, []string{"src\\new_handler.go"})
	if len(existing) != 1 || existing[0] != "src/existing_handler.go" {
		t.Fatalf("expected only existing file after slash-normalized created-file comparison, got %#v", existing)
	}
}

func TestSummarizeSubAgentCreatedFileContextEvidence(t *testing.T) {
	warning := summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, nil, nil, false)
	if warning == "" || !strings.Contains(warning, "created files") || !strings.Contains(warning, "project-context evidence") {
		t.Fatalf("created files without inspection evidence should warn, got %q", warning)
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, []string{"src/new_handler.go"}, nil, nil, false)
	if warning == "" {
		t.Fatalf("reading only the created file should not satisfy project-context evidence")
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, []string{"src\\new_handler.go"}, nil, nil, false)
	if warning == "" {
		t.Fatalf("reading only the created file with different path separators should not satisfy project-context evidence")
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, []string{"src/existing_handler.go"}, nil, nil, false)
	if warning != "" {
		t.Fatalf("read evidence from an existing file should satisfy created-file context, got %q", warning)
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, []CodingSubAgentSearchResult{{Tool: "codegraph", Query: "codegraph explore handlers", Succeeded: true, Summary: "Found handler symbols in src/existing_handler.go"}}, nil, false)
	if warning != "" {
		t.Fatalf("successful search should satisfy created-file context, got %q", warning)
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, []CodingSubAgentSearchResult{{Tool: "ripgrep", Query: "NewHandler", Succeeded: true, Summary: "0 results"}}, nil, false)
	if warning == "" {
		t.Fatalf("empty-result search should not satisfy created-file context")
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "project_docs/search", Succeeded: true, Summary: "found related handlers"}}, false)
	if warning != "" {
		t.Fatalf("inspection dynamic tool should satisfy created-file context, got %q", warning)
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "coding_knowledge_search", Succeeded: true, Summary: "0 results"}}, false)
	if warning == "" {
		t.Fatalf("empty-result knowledge search should not satisfy created-file context")
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "repo/write_file", Succeeded: true}}, false)
	if warning == "" {
		t.Fatalf("mutating MCP tool call should not satisfy created-file context")
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, nil, []CodingSubAgentDynamicToolResult{{Tool: "call_mcp_tool", Name: "repo/writeFile", Succeeded: true, Summary: "wrote file"}}, false)
	if warning == "" {
		t.Fatalf("camelCase mutating MCP tool call should not satisfy created-file context")
	}

	warning = summarizeSubAgentCreatedFileContextEvidence(nil, nil, nil, nil, false)
	if warning != "" {
		t.Fatalf("no created files should not warn, got %q", warning)
	}

	warning = summarizeSubAgentCreatedFileContextEvidence([]string{"main.cpp"}, nil, nil, nil, true)
	if warning != "" {
		t.Fatalf("an authoritative empty-workspace inventory should satisfy greenfield context evidence, got %q", warning)
	}
}

func TestProjectWorkspaceWasEmptyTreatsGitBaselineAsGreenfield(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !projectWorkspaceWasEmpty(dir) {
		t.Fatal("a new project whose only entry is the host git baseline must stay greenfield")
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if projectWorkspaceWasEmpty(dir) {
		t.Fatal("project files must not count as an empty workspace")
	}
}

func TestNewCodingSubAgentCallbacksFreezesEmptyWorkspaceInventory(t *testing.T) {
	projectPath := t.TempDir()
	agent := &CodingSubAgent{projectPath: projectPath}
	callbacks := newCodingSubAgentCallbacks(agent, &TaskItem{Index: 1, Title: "greenfield"}, "", "", nil)
	if !callbacks.workspaceWasEmptyAtStart {
		t.Fatal("empty workspace must be recorded before the task starts")
	}
	if err := os.WriteFile(filepath.Join(projectPath, "main.cpp"), []byte("int main() {}\n"), 0o600); err != nil {
		t.Fatalf("create task output: %v", err)
	}
	if projectWorkspaceWasEmpty(projectPath) {
		t.Fatal("fixture must prove the workspace becomes non-empty after task output")
	}
	if warning := summarizeSubAgentCreatedFileContextEvidence([]string{"main.cpp"}, nil, nil, nil, callbacks.workspaceWasEmptyAtStart); warning != "" {
		t.Fatalf("frozen greenfield inventory must satisfy context evidence after creation, got %q", warning)
	}
}

func TestCreatedFileContextEvidenceAddsQualityFailure(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityNotNeeded, codingSubAgentQualityPassed, true, []string{"src/new_handler.go"}, []string{"src/new_handler.go"}, []CodingSubAgentCommandResult{{Command: "go test ./...", Succeeded: true, Summary: "ok", seq: 1}}, 0, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentCreatedFileContextEvidence([]string{"src/new_handler.go"}, nil, nil, nil, false))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "created files without inspection") {
		t.Fatalf("created-file context gap should become a quality failure, got (%q, %q, %d)", status, summary, count)
	}
}
func TestCodingSubAgentListDirectoryRecordsSearchEvidence(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("ok"), 0644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	result := cb.executeToolWithOutcome("list_directory", `{"path":"."}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("list_directory outcome = %s, result = %q", result.Outcome, result.Text)
	}
	searches := cb.getSearchesRun()
	if len(searches) != 1 || searches[0].Tool != "list_directory" || !searches[0].Succeeded {
		t.Fatalf("list_directory should record successful search evidence, got %#v", searches)
	}
	if warning := summarizeSubAgentNoChangeEvidence(nil, nil, nil, searches, nil, nil); warning != "" {
		t.Fatalf("recorded list_directory evidence should satisfy no-change task, got %q", warning)
	}

	failed := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	result = failed.executeToolWithOutcome("list_directory", `{"path":"missing"}`)
	if result.Outcome == codingToolOutcomeSuccess {
		t.Fatalf("missing list_directory unexpectedly succeeded: %q", result.Text)
	}
	searches = failed.getSearchesRun()
	if len(searches) != 1 || searches[0].Tool != "list_directory" || searches[0].Succeeded {
		t.Fatalf("failed list_directory should record failed search evidence, got %#v", searches)
	}
	if warning := summarizeSubAgentNoChangeEvidence(nil, nil, nil, searches, nil, nil); warning == "" {
		t.Fatalf("failed list_directory evidence should not satisfy no-change task")
	}
}

func TestSummarizeSubAgentAcceptanceCriteriaEvidence(t *testing.T) {
	task := &TaskItem{AcceptanceCriteria: []string{"save button persists the setting"}}

	warning := summarizeSubAgentAcceptanceCriteriaEvidence(task, "Changed the settings handler. Verification: go test ./gui", []string{"settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "acceptance criteria") {
		t.Fatalf("expected missing acceptance evidence warning, got %q", warning)
	}

	warning = summarizeSubAgentAcceptanceCriteriaEvidence(task, "Acceptance criteria verified with npm test.", []string{"settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "each listed criterion") {
		t.Fatalf("generic acceptance verification should not pass without criterion evidence, got %q", warning)
	}

	tokenBoundaryTask := &TaskItem{AcceptanceCriteria: []string{"auth token expires", "save setting"}}
	warning = summarizeSubAgentAcceptanceCriteriaEvidence(tokenBoundaryTask, "Acceptance criteria verified with npm test: authorization tokenization covered and autosave settings checked.", []string{"settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "each listed criterion") {
		t.Fatalf("acceptance criterion token substrings should not satisfy criteria, got %q", warning)
	}

	warning = summarizeSubAgentAcceptanceCriteriaEvidence(tokenBoundaryTask, "Acceptance criteria verified with npm test: auth token expires and save setting.", []string{"settings.go"}, nil)
	if warning != "" {
		t.Fatalf("acceptance criterion token boundaries should satisfy criteria, got %q", warning)
	}

	warning = summarizeSubAgentAcceptanceCriteriaEvidence(task, "Acceptance criteria verified with npm test: save button persists the setting.", []string{"settings.go"}, nil)
	if warning != "" {
		t.Fatalf("English acceptance verification summary should pass when it references the criterion, got %q", warning)
	}

	warning = summarizeSubAgentAcceptanceCriteriaEvidence(task, "Acceptance criteria AC1 verified with npm test.", []string{"settings.go"}, nil)
	if warning != "" {
		t.Fatalf("acceptance criterion index reference should pass, got %q", warning)
	}

	multiTask := &TaskItem{AcceptanceCriteria: []string{
		"save button persists the setting",
		"cancel button restores the previous setting",
	}}
	warning = summarizeSubAgentAcceptanceCriteriaEvidence(multiTask, "Acceptance criteria AC1 verified with npm test.", []string{"settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "each listed criterion") {
		t.Fatalf("partial acceptance criterion references should warn, got %q", warning)
	}

	warning = summarizeSubAgentAcceptanceCriteriaEvidence(multiTask, "Acceptance criteria AC1 and AC2 verified with npm test.", []string{"settings.go"}, nil)
	if warning != "" {
		t.Fatalf("all acceptance criterion index references should pass, got %q", warning)
	}

	for _, summary := range []string{
		"Acceptance criteria AC-1 and AC #2 verified with npm test.",
		"Acceptance criterion #1 and criterion #2 verified with npm test.",
		"Acceptance criteria (1) and (2) verified with npm test.",
		"验收验证：第 1 条和第 2 条已通过 go test ./gui。",
		"验收验证：验收第一条和验收第二条已通过 go test ./gui。",
		"标准验证：标准第1条和标准第2条均已通过 go test ./gui。",
	} {
		warning = summarizeSubAgentAcceptanceCriteriaEvidence(multiTask, summary, []string{"settings.go"}, nil)
		if warning != "" {
			t.Fatalf("acceptance criterion numbered references should pass for %q, got %q", summary, warning)
		}
	}

	for _, summary := range []string{
		"Acceptance criteria AC10 and AC20 verified with npm test.",
		"Acceptance criterion #10 and criterion #20 verified with npm test.",
		"Acceptance criteria AC-10 and AC-20 verified with npm test.",
	} {
		warning = summarizeSubAgentAcceptanceCriteriaEvidence(multiTask, summary, []string{"settings.go"}, nil)
		if warning == "" || !strings.Contains(warning, "each listed criterion") {
			t.Fatalf("acceptance criterion index prefixes should not satisfy AC1/AC2 for %q, got %q", summary, warning)
		}
	}

	zhTask := &TaskItem{AcceptanceCriteria: []string{"保存按钮持久化设置"}}
	warning = summarizeSubAgentAcceptanceCriteriaEvidence(zhTask, "验收验证：go test ./gui 覆盖保存按钮持久化设置。", []string{"settings.go"}, nil)
	if warning != "" {
		t.Fatalf("Chinese acceptance verification summary should pass, got %q", warning)
	}

	warning = summarizeSubAgentAcceptanceCriteriaEvidence(task, "No changes needed.", nil, nil)
	if warning != "" {
		t.Fatalf("unchanged task should not require acceptance evidence, got %q", warning)
	}
}

func TestAcceptanceCriteriaEvidenceAddsQualityFailure(t *testing.T) {
	task := &TaskItem{AcceptanceCriteria: []string{
		"save button persists the setting",
		"cancel button restores the previous setting",
	}}
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityExplored, codingSubAgentQualityPassed, true, []string{"settings.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, 1, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentAcceptanceCriteriaEvidence(task, "Acceptance criteria AC1 verified with go test ./gui.", []string{"settings.go"}, nil))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "acceptance criteria verification does not reference each listed criterion") {
		t.Fatalf("partial acceptance evidence should become quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestSummarizeSubAgentScopeEvidence(t *testing.T) {
	task := &TaskItem{Files: []string{"src/settings.go", "tests"}}

	warning := summarizeSubAgentScopeEvidence(task, "Changed src/settings.go and ran go test.", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("planned file change should not warn, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Updated tests for settings behavior.", []string{"tests/settings_test.go"}, nil)
	if warning != "" {
		t.Fatalf("planned directory change should not warn, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Changed settings behavior and ran go test.", []string{"src/settings.go", "src/router.go"}, nil)
	if warning == "" || !strings.Contains(warning, "outside listed task scope") || !strings.Contains(warning, "src/router.go") {
		t.Fatalf("unexplained out-of-scope change should warn, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Scope note: src/router.go had to be updated because the setting route is registered there.", []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("summary scope rationale should satisfy out-of-scope change, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Scope unchanged; settings behavior updated and tests passed.", []string{"src/router.go"}, nil)
	if warning == "" || !strings.Contains(warning, "outside listed task scope") || !strings.Contains(warning, "src/router.go") {
		t.Fatalf("generic scope mention should not satisfy out-of-scope change, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Scope expansion: updated route registration helper required by the settings change.", []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("explicit scope expansion rationale should satisfy out-of-scope change, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "范围扩展：设置路由注册逻辑需要同步调整。", []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("Chinese explicit scope expansion rationale should satisfy out-of-scope change, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Also changed src/router.go for route registration.", []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("summary mentioning out-of-scope file should satisfy scope evidence, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, `Also changed src\router.go for route registration.`, []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("summary mentioning out-of-scope file with backslashes should satisfy scope evidence, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Mentioned src/router.go.bak in the summary.", []string{"src/router.go"}, nil)
	if warning == "" || !strings.Contains(warning, "outside listed task scope") || !strings.Contains(warning, "src/router.go") {
		t.Fatalf("path prefix mention should not satisfy out-of-scope file evidence, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(task, "Also changed ./src/router.go for route registration.", []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("summary mentioning out-of-scope file with ./ prefix should satisfy scope evidence, got %q", warning)
	}

	warning = summarizeSubAgentScopeEvidence(&TaskItem{}, "Changed src/router.go.", []string{"src/router.go"}, nil)
	if warning != "" {
		t.Fatalf("task without planned files should not warn, got %q", warning)
	}
}

func TestScopeEvidenceAddsQualityFailure(t *testing.T) {
	task := &TaskItem{Files: []string{"src/settings.go"}}
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityExplored, codingSubAgentQualityPassed, true, []string{"src/settings.go", "src/router.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, 1, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentScopeEvidence(task, "Changed settings behavior and ran go test.", []string{"src/settings.go", "src/router.go"}, nil))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "outside listed task scope") || !strings.Contains(summary, "src/router.go") {
		t.Fatalf("unexplained out-of-scope change should become quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestSummarizeSubAgentChangedFileSummaryEvidence(t *testing.T) {
	warning := summarizeSubAgentChangedFileSummaryEvidence("Updated `src/settings.go` and ran tests.", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("summary mentioning changed file should not warn, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence(`Updated src\settings.go and ran tests.`, []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("summary mentioning changed file with backslashes should not warn, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("Updated src/settings.go.bak and ran tests.", []string{"src/settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "src/settings.go") {
		t.Fatalf("path prefix mention should not satisfy changed-file evidence, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("Updated ./src/settings.go and ran tests.", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("summary mentioning changed file with ./ prefix should not warn, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("Updated the settings handler and ran tests.", []string{"src/settings.go"}, []string{"tests/settings_test.go"})
	if warning == "" || !strings.Contains(warning, "changed files not referenced") || !strings.Contains(warning, "src/settings.go") || !strings.Contains(warning, "tests/settings_test.go") {
		t.Fatalf("summary missing changed file paths should warn, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("Updated `src/settings.go` and ran tests.", []string{"src/settings.go"}, []string{"tests/settings_test.go"})
	if warning == "" || !strings.Contains(warning, "changed files not referenced") || strings.Contains(warning, "src/settings.go") || !strings.Contains(warning, "tests/settings_test.go") {
		t.Fatalf("summary should require every changed file and list only missing paths, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("Updated `src/settings.go` and `tests/settings_test.go`; ran tests.", []string{"src/settings.go"}, []string{"tests/settings_test.go"})
	if warning != "" {
		t.Fatalf("summary mentioning every changed file should not warn, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("empty model summary should rely on fallback summary and not warn, got %q", warning)
	}

	warning = summarizeSubAgentChangedFileSummaryEvidence("No changes needed.", nil, nil)
	if warning != "" {
		t.Fatalf("no changed files should not warn, got %q", warning)
	}
}

func TestChangedFileSummaryEvidenceAddsQualityFailure(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityExplored, codingSubAgentQualityPassed, true, []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, 1, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentChangedFileSummaryEvidence("Updated the settings handler and ran tests.", []string{"src/settings.go"}, nil))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "changed files not referenced") || !strings.Contains(summary, "src/settings.go") {
		t.Fatalf("missing changed-file summary should become quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestSummarizeSubAgentRiskSummaryEvidence(t *testing.T) {
	warning := summarizeSubAgentRiskSummaryEvidence("Updated src/settings.go. Risk: no known remaining risk after go test.", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("summary with risk note should not warn, got %q", warning)
	}

	warning = summarizeSubAgentRiskSummaryEvidence("更新 src/settings.go。剩余风险：未发现。", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("Chinese summary with risk note should not warn, got %q", warning)
	}

	for _, summary := range []string{
		"Updated src/settings.go. Risk: none.",
		"Updated src/settings.go. Residual risk: manual browser smoke test not covered.",
		"Updated src/settings.go. Known issue: upstream API may still reject malformed input.",
		"Updated src/settings.go. Manual verification required for the legacy browser path.",
		"更新 src/settings.go。风险：无。",
		"更新 src/settings.go。已知问题：旧浏览器路径需要人工验证。",
		"更新 src/settings.go。无法自动验证旧浏览器路径。",
	} {
		warning = summarizeSubAgentRiskSummaryEvidence(summary, []string{"src/settings.go"}, nil)
		if warning != "" {
			t.Fatalf("explicit risk summary should not warn for %q, got %q", summary, warning)
		}
	}

	warning = summarizeSubAgentRiskSummaryEvidence("Updated src/settings.go. Remaining work: none.", []string{"src/settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "remaining risk") {
		t.Fatalf("generic remaining-work note should not satisfy risk summary, got %q", warning)
	}

	warning = summarizeSubAgentRiskSummaryEvidence("Updated src/settings.go. No known regressions after go test.", []string{"src/settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "remaining risk") {
		t.Fatalf("generic no-regressions note should not satisfy remaining-risk summary, got %q", warning)
	}

	for _, summary := range []string{
		"Updated src/settings.go. The unblocker path was cleaned up.",
		"Updated src/settings.go. The manual tester helper was renamed.",
		"Updated src/settings.go. The brisk parser path was refactored.",
	} {
		warning = summarizeSubAgentRiskSummaryEvidence(summary, []string{"src/settings.go"}, nil)
		if warning == "" || !strings.Contains(warning, "remaining risk") {
			t.Fatalf("risk phrase substrings should not satisfy remaining-risk summary for %q, got %q", summary, warning)
		}
	}

	warning = summarizeSubAgentRiskSummaryEvidence("Updated src/settings.go and ran go test.", []string{"src/settings.go"}, nil)
	if warning == "" || !strings.Contains(warning, "remaining risk") {
		t.Fatalf("changed task summary without risk note should warn, got %q", warning)
	}

	warning = summarizeSubAgentRiskSummaryEvidence("", []string{"src/settings.go"}, nil)
	if warning != "" {
		t.Fatalf("empty model summary should rely on fallback summary and not warn, got %q", warning)
	}

	warning = summarizeSubAgentRiskSummaryEvidence("No changes needed.", nil, nil)
	if warning != "" {
		t.Fatalf("no changed files should not require risk note, got %q", warning)
	}
}

func TestRiskSummaryEvidenceAddsQualityFailure(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityExplored, codingSubAgentQualityPassed, true, []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"}}, 1, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentRiskSummaryEvidence("Updated src/settings.go and ran go test.", []string{"src/settings.go"}, nil))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "remaining risk not called out") {
		t.Fatalf("missing remaining-risk summary should become quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestSummarizeSubAgentVerificationCommandSummaryEvidence(t *testing.T) {
	warning := summarizeSubAgentVerificationCommandSummaryEvidence("Updated src/settings.go and ran tests. Risk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning == "" || !strings.Contains(warning, "verification command not referenced") {
		t.Fatalf("changed task with fresh verification but no command in summary should warn, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui passed.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("summary naming fresh verification command should not warn, got %q", warning)
	}

	for _, summary := range []string{
		"Verification: go test ./gui completed successfully.\nRisk: none.",
		"Verification: go test ./gui exit 0.\nRisk: none.",
		"Verification: go test ./gui all tests passed.\nRisk: none.",
		"Verification: go test ./gui green.\nRisk: none.",
		"Verification: go test ./gui, go vet ./gui passed.\nRisk: none.",
		"Verification: go test ./gui; go vet ./gui passed.\nRisk: none.",
		"Ran: go test ./gui passed.\nRisk: none.",
		"Test command: go test ./gui ok.\nRisk: none.",
		"Check command: go test ./gui succeeded.\nRisk: none.",
		"验证：go test ./gui 全部通过。\n风险：无。",
		"测试命令：go test ./gui 已通过。\n风险：无。",
		"检查：go test ./gui 执行成功。\n风险：无。",
		"已运行：go test ./gui，通过。\n风险：无。",
	} {
		warning = summarizeSubAgentVerificationCommandSummaryEvidence(summary, []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
			{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
		}, 2)
		if warning != "" {
			t.Fatalf("summary with natural successful verification outcome should not warn for %q, got %q", summary, warning)
		}
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui, go vet ./gui passed.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go vet ./gui", Succeeded: true, Summary: "go vet ./gui ok", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("summary listing multiple verification commands should match fresh later command, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui && go vet ./gui passed.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui && go vet ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("summary with compound verification command should match full audit command, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: `go test ./gui` and `go vet ./gui` passed.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui && go vet ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("summary naming all verification subcommands should match fresh compound audit command, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: `go test ./gui` and `go vet ./gui`.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui && go vet ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning == "" || !strings.Contains(warning, "verification command outcome not referenced") {
		t.Fatalf("summary naming compound verification subcommands without outcome should warn, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui; go vet ./gui failed.\nRisk: known vet failure.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go vet ./gui", Succeeded: false, Summary: "vet failed", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("summary listing multiple verification commands should match fresh failed later command, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning == "" || !strings.Contains(warning, "verification command outcome not referenced") {
		t.Fatalf("summary naming fresh verification command without outcome should warn, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui failed.\nRisk: known failing assertion.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("summary naming fresh failed verification command with outcome should not warn, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./old passed.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./old", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/old 0.1s", seq: 1},
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning == "" || !strings.Contains(warning, "fresh verification command not referenced") {
		t.Fatalf("summary naming only stale verification command should warn, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("No changes needed.", nil, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}, 2)
	if warning != "" {
		t.Fatalf("no changed files should not require verification command summary, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Updated src/settings.go. Risk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 1},
	}, 2)
	if warning != "" {
		t.Fatalf("stale verification command should not require command summary, got %q", warning)
	}

	warning = summarizeSubAgentVerificationCommandSummaryEvidence("Verification: go test ./gui passed.\nRisk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true, Summary: "(无输出)", seq: 3},
	}, 2)
	if warning == "" || !strings.Contains(warning, "did not produce execution evidence") {
		t.Fatalf("fresh empty-output verification should not satisfy final summary evidence, got %q", warning)
	}
}

func TestVerificationCommandSummaryEvidenceAddsQualityFailure(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityExplored, codingSubAgentQualityPassed, true, []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3}}, 2, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentVerificationCommandSummaryEvidence("Updated src/settings.go and ran tests. Risk: none.", []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3}}, 2))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "verification command not referenced") {
		t.Fatalf("missing verification command summary should become quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestSummarizeSubAgentClaimedVerificationEvidence(t *testing.T) {
	warning := summarizeSubAgentClaimedVerificationEvidence("Verification: `go test ./gui` passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("claimed verification command present in audit log should not warn, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: `go test ./gui -run TestParser` passed.", []CodingSubAgentCommandResult{
		{Command: `go   test ./gui -run "TestParser"`, Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("equivalent quoted verification command should match audit log, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: `cmake --build D:\\test\\build --config Debug` passed.\nVerification: `ctest --test-dir D:\\test\\build -C Debug --output-on-failure` passed.", []CodingSubAgentCommandResult{
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded"},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed"},
	})
	if warning != "" {
		t.Fatalf("PowerShell full-path cmake verification commands should match summary commands, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: D:\\test\nVerification: cmake --build D:\\test\\build --config Debug passed.", []CodingSubAgentCommandResult{
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded"},
	})
	if warning != "" {
		t.Fatalf("Windows work directory line should not be treated as a claimed test command, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: `go test ./gui -run TestParser` passed.", []CodingSubAgentCommandResult{
		{Command: `bash -lc "go test ./gui -run TestParser"`, Succeeded: true},
	})
	if warning == "" || !strings.Contains(warning, "claimed verification command not found") {
		t.Fatalf("wrapped verification command should not be treated as the same audit command, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: `go test ./gui` passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./api", Succeeded: true},
	})
	if warning == "" || !strings.Contains(warning, "claimed verification command not found") || !strings.Contains(warning, "go test ./gui") {
		t.Fatalf("missing claimed verification command should warn, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Touched `src/settings.go` and ran tests.", nil)
	if warning != "" {
		t.Fatalf("non-command inline code should not warn, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: go test ./gui passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("structured unquoted verification command present in audit log should not warn, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: go test ./gui && go vet ./gui passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui && go vet ./gui", Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("structured compound verification command should match full audit log entry, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: go test ./gui; go vet ./gui passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui; go vet ./gui", Succeeded: true},
	})
	if warning == "" || !strings.Contains(warning, "claimed verification command not found") {
		t.Fatalf("semicolon compound verification should not count as reliable audit evidence, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification command: go test ./gui (passed)", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("structured verification command with parenthesized status should match audit log, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification command: go test ./gui (failed)", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if warning != "" {
		t.Fatalf("structured verification command with failed status should match audit log, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Tests: go test ./gui => passed", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("tests-prefixed verification command with arrow status should match audit log, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Tests: go test ./gui => failed", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if warning != "" {
		t.Fatalf("tests-prefixed verification command with failed arrow status should match audit log, got %q", warning)
	}

	failure := summarizeSubAgentClaimedVerificationFailureEvidence("Validated with: go test ./gui -> passed", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if failure == "" || !strings.Contains(failure, "claimed verification command passed but audit log recorded failure or empty success") || !strings.Contains(failure, "go test ./gui") {
		t.Fatalf("arrow-status structured command claimed passed but failed in audit log should fail quality, got %q", failure)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: go test ./gui passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if warning != "" {
		t.Fatalf("structured command present in audit log should not warn as missing even when failed, got %q", warning)
	}
	failure = summarizeSubAgentClaimedVerificationFailureEvidence("Verification: go test ./gui passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if failure == "" || !strings.Contains(failure, "claimed verification command passed but audit log recorded failure or empty success") || !strings.Contains(failure, "go test ./gui") {
		t.Fatalf("structured command claimed passed but failed in audit log should fail quality, got %q", failure)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: go test ./gui", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if strings.Contains(warning, "claimed verification command passed but audit log recorded failure") {
		t.Fatalf("unqualified structured command should not warn about claimed pass, got %q", warning)
	}
	failure = summarizeSubAgentClaimedVerificationFailureEvidence("Verification: go test ./gui", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if failure != "" {
		t.Fatalf("unqualified structured command should not fail claimed-pass evidence, got %q", failure)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: go test ./gui passed.", nil)
	if warning == "" || !strings.Contains(warning, "go test ./gui") {
		t.Fatalf("structured unquoted verification command missing from audit log should warn, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("验证命令：go test ./gui；通过。", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: true},
	})
	if warning != "" {
		t.Fatalf("Chinese structured verification command present in audit log should not warn, got %q", warning)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("验证命令：go test ./gui；通过。", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if warning != "" {
		t.Fatalf("Chinese structured command present in audit log should not warn as missing even when failed, got %q", warning)
	}
	failure = summarizeSubAgentClaimedVerificationFailureEvidence("验证命令：go test ./gui；通过。", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if failure == "" || !strings.Contains(failure, "claimed verification command passed but audit log recorded failure or empty success") || !strings.Contains(failure, "go test ./gui") {
		t.Fatalf("Chinese structured command claimed passed but failed in audit log should fail quality, got %q", failure)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("Verification: `go test ./gui` passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if warning != "" {
		t.Fatalf("inline command present in audit log should not warn as missing even when failed, got %q", warning)
	}
	failure = summarizeSubAgentClaimedVerificationFailureEvidence("Verification: `go test ./gui` passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL"},
	})
	if failure == "" || !strings.Contains(failure, "claimed verification command passed but audit log recorded failure or empty success") || !strings.Contains(failure, "go test ./gui") {
		t.Fatalf("inline command claimed passed but failed in audit log should fail quality, got %q", failure)
	}

	failure = summarizeSubAgentClaimedVerificationFailureEvidence("Verification: `pytest tests` passed.", []CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: true, Summary: "no tests collected in 0.01s"},
	})
	if failure == "" || !strings.Contains(failure, "empty success") || !strings.Contains(failure, "pytest tests") {
		t.Fatalf("claimed passed command with empty-success audit output should fail quality, got %q", failure)
	}

	failure = summarizeSubAgentClaimedVerificationFailureEvidence("Verification: `go test ./...` passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./...", WorkingDir: filepath.Join("repo", "gui"), Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./...", WorkingDir: filepath.Join("repo", "api"), Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/api 0.1s", seq: 2},
	})
	if failure == "" || !strings.Contains(failure, "go test ./...") {
		t.Fatalf("claimed pass should not be cleared by same command text in a different working dir, got %q", failure)
	}

	failure = summarizeSubAgentClaimedVerificationFailureEvidence("Verification: `go test ./...` passed.", []CodingSubAgentCommandResult{
		{Command: "go test ./...", WorkingDir: filepath.Join("repo", "gui"), Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./...", WorkingDir: filepath.Join("repo", "api"), Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/api 0.1s", seq: 2},
		{Command: "go   test ./...", WorkingDir: filepath.Join("repo", "gui"), Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	})
	if failure != "" {
		t.Fatalf("later equivalent real success in same working dir should clear claimed-pass failure, got %q", failure)
	}

	warning = summarizeSubAgentClaimedVerificationEvidence("I would run go test ./gui if more time were available.", nil)
	if warning != "" {
		t.Fatalf("unstructured unquoted command mention should be ignored, got %q", warning)
	}
}

func TestClaimedVerificationEvidenceAddsQualityFailure(t *testing.T) {
	status, summary, count := summarizeSubAgentQuality(codingSubAgentQualityExplored, codingSubAgentQualityPassed, true, []string{"src/settings.go"}, nil, []CodingSubAgentCommandResult{{Command: "go test ./api", Succeeded: true, Summary: "ok", seq: 1}}, 0, nil, nil)
	status, summary, count = appendSubAgentQualityFailure(status, summary, count, summarizeSubAgentClaimedVerificationEvidence("Verification: `go test ./gui` passed.", []CodingSubAgentCommandResult{{Command: "go test ./api", Succeeded: true, Summary: "ok", seq: 1}}))
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "claimed verification command not found") || !strings.Contains(summary, "go test ./gui") {
		t.Fatalf("claimed missing verification command should become quality failure, got (%q, %q, %d)", status, summary, count)
	}
}

func TestAppendSubAgentQualityFailure(t *testing.T) {
	status, summary, count := appendSubAgentQualityFailure(codingSubAgentQualityPassed, "exploration, verification, and diff check passed", 0, "claimed verification command passed but audit log recorded failure: `go test ./gui`")
	if status != codingSubAgentQualityFailed || count != 1 || !strings.Contains(summary, "audit log recorded failure") {
		t.Fatalf("passed quality should become failed, got (%q, %q, %d)", status, summary, count)
	}

	status, summary, count = appendSubAgentQualityFailure(codingSubAgentQualityWarning, "scope warning", 1, "claimed verification command passed but audit log recorded failure")
	if status != codingSubAgentQualityFailed || count != 2 || !strings.Contains(summary, "scope warning; claimed verification") {
		t.Fatalf("warning quality should become failed and keep prior summary, got (%q, %q, %d)", status, summary, count)
	}

	status, summary, count = appendSubAgentQualityFailure(codingSubAgentQualityPassed, "ok", 0, "")
	if status != codingSubAgentQualityPassed || summary != "ok" || count != 0 {
		t.Fatalf("empty failure should be no-op, got (%q, %q, %d)", status, summary, count)
	}
}

func TestUnresolvedFailedSubAgentCommandsRequireLaterEquivalentRealSuccess(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./gui", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./api", Succeeded: true, Summary: "ok", seq: 2},
	}
	unresolved := unresolvedFailedSubAgentCommands(commands)
	if len(unresolved) != 1 || unresolved[0].Command != "go test ./gui" {
		t.Fatalf("different successful command should not resolve failed command, got %#v", unresolved)
	}

	commands = append(commands, CodingSubAgentCommandResult{Command: "go   test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3})
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later equivalent real success should resolve failed command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "cmake --build D:\\test\\build --config Debug", Succeeded: false, Summary: "PowerShell rejected && syntax", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later PowerShell full-path cmake success should resolve failed shorthand command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `ls -lh "C:\\repo\\build\\snake.exe" && file "C:\\repo\\build\\snake.exe"`, Succeeded: false, Summary: "PowerShell exception: 找不到与参数名称“lh”匹配的参数。", seq: 1},
		{Command: `ls "C:\\repo\\build\\snake.exe" && file "C:\\repo\\build\\snake.exe"`, Succeeded: false, Summary: "PowerShell exception: 无法将“file”项识别为 cmdlet、函数、脚本文件或可运行程序的名称。", seq: 2},
		{Command: `cd "C:\\repo" && cmake --build build`, Succeeded: true, Summary: "ninja: no work to do.", seq: 3},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later cmake success should resolve Unix ls/file inspect failures, got %#v", unresolved)
	}
	status, summary, count := summarizeSubAgentQuality("explored", "passed", true, []string{"snake.cpp"}, nil, commands, 0, nil, nil)
	if status != "passed" || count != 0 || strings.Contains(summary, "command(s) failed") {
		t.Fatalf("successful GUI rewrite must not fail quality on missing file(1), got %q, %q, %d", status, summary, count)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `Get-ChildItem "C:\Program Files (x86)\Microsoft Visual Studio\2019" -ErrorAction SilentlyContinue 2>&1`, Succeeded: false, Summary: "PowerShell error: 找不到路径", seq: 1},
		{Command: `dir "C:\Program Files\Microsoft Visual Studio" /s /b 2>&1`, Succeeded: false, Summary: "PowerShell exception: 找不到接受实际参数“/b”的位置形式参数。", seq: 2},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 3},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later verification success should resolve environment probe failures, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `cmake --version 2>&1; node --version 2>&1`, Succeeded: false, Summary: "node not found", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("plain version probes should resolve as probe noise after later verification, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `node --version --token secret-token`, Succeeded: false, Summary: "node not found", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("version probe with secret flag should resolve as probe noise after later verification, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `cmake --version > version.txt`, Succeeded: false, Summary: "write failed", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "version.txt") {
		t.Fatalf("version probe with file-writing redirection should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `node --version extra`, Succeeded: false, Summary: "unexpected arg", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "extra") {
		t.Fatalf("version probe with extra args should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `gcc -v 2>&1`, Succeeded: false, Summary: "gcc: command not found", seq: 1},
		{Command: `clang++ -print-search-dirs 2>&1`, Succeeded: false, Summary: "clang++: command not found", seq: 2},
		{Command: `g++ -o hello hello.cpp`, Succeeded: true, Summary: "compiled", seq: 3},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later compiler verification success should resolve compiler probe failures, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `cl 2> probe.err; where cl.exe`, Succeeded: false, Summary: "cl not found", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "probe.err") {
		t.Fatalf("compiler probe with file-writing redirection should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `gcc -v hello.c 2>&1; where gcc 2>&1`, Succeeded: false, Summary: "fatal error: hello.c: No such file", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Summary, "hello.c") {
		t.Fatalf("compiler diagnostic flag with source args should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `g++ hello.cpp 2>&1; where g++ 2>&1`, Succeeded: false, Summary: "fatal error: hello.cpp: No such file", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Summary, "hello.cpp") {
		t.Fatalf("compiler command with source args should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `g++ --version 2>&1; echo not-a-separator; cmake --version 2>&1`, Succeeded: false, Summary: "PowerShell exception", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "not-a-separator") {
		t.Fatalf("non-separator echo segment should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `git reset --hard HEAD; where cl.exe`, Succeeded: false, Summary: "blocked destructive command", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || unresolved[0].Command != `git reset --hard HEAD; where cl.exe` {
		t.Fatalf("mixed real command and diagnostic probe should not be resolved as probe noise, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: false, Summary: "fatal error LNK1120: unresolved externals", seq: 1},
		{Command: `& "C:\Program Files\CMake\bin\ctest.exe" --test-dir D:\test\build -C Debug --output-on-failure`, Succeeded: true, Summary: "100% tests passed", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || !strings.Contains(unresolved[0].Summary, "LNK1120") {
		t.Fatalf("real build failure should not be resolved by different later verification, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "go test ./...", WorkingDir: filepath.Join("repo", "gui"), Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./...", WorkingDir: filepath.Join("repo", "api"), Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/api 0.1s", seq: 2},
	}
	unresolved = unresolvedFailedSubAgentCommands(commands)
	if len(unresolved) != 1 || unresolved[0].WorkingDir != filepath.Join("repo", "gui") {
		t.Fatalf("same command in different working dir should not resolve failed command, got %#v", unresolved)
	}

	commands = append(commands, CodingSubAgentCommandResult{Command: "go   test ./...", WorkingDir: filepath.Join("repo", "gui"), Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3})
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("same command in same working dir should resolve failed command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "go test ./...", WorkingDir: "D:/Repo/GUI", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./...", WorkingDir: "d:/repo/gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("same Windows drive working dir with different casing should resolve failed command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "go test ./...", WorkingDir: "//Server/Share/Repo/GUI", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./...", WorkingDir: "//server/share/repo/gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("same Windows UNC working dir with different casing should resolve failed command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "timeout 30s go test ./gui", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later direct success should resolve failed timeout-wrapped command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "env CGO_ENABLED=0 go test ./gui", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "CGO_ENABLED=0 go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later equivalent env assignment success should resolve failed env-wrapped command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "cmd /c go test ./gui", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later direct success should resolve failed cmd-wrapped command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: `bash -lc "go test ./gui"`, Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 0 {
		t.Fatalf("later direct success should resolve failed shell-wrapped command, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "prepare-fixtures && go test ./gui", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "go test ./gui", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 2},
	}
	if unresolved := unresolvedFailedSubAgentCommands(commands); len(unresolved) != 1 || unresolved[0].Command != "prepare-fixtures && go test ./gui" {
		t.Fatalf("later direct success should not resolve failed compound command with non-wrapper setup, got %#v", unresolved)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: false, Summary: "FAIL", seq: 1},
		{Command: "pytest tests", Succeeded: true, Summary: "no tests collected in 0.01s", seq: 2},
	}
	unresolved = unresolvedFailedSubAgentCommands(commands)
	if len(unresolved) != 2 {
		t.Fatalf("empty-success verification should not resolve failed command and should remain actionable, got %#v", unresolved)
	}
}

func TestUnresolvedSubAgentGuardrailViolationsKeepsOnlyBlockingItems(t *testing.T) {
	guardrails := []CodingSubAgentGuardrailViolation{
		{
			Tool:     "bash",
			Category: codingSubAgentGuardrailCategoryCommand,
			Command:  `cd D:\test\build && cmake --build D:\test\build --config Debug`,
			Summary:  "PowerShell command compatibility: uses bash-only syntax such as `&&`.",
			seq:      2,
		},
		{
			Tool:     "bash",
			Category: codingSubAgentGuardrailCategoryGit,
			Command:  "git reset --hard HEAD",
			Summary:  "blocked destructive git command",
			seq:      3,
		},
	}
	commands := []CodingSubAgentCommandResult{
		{Command: `& "C:\Program Files\CMake\bin\cmake.exe" --build D:\test\build --config Debug`, Succeeded: true, Summary: "Build succeeded", seq: 4},
	}

	unresolved := unresolvedSubAgentGuardrailViolations(guardrails, commands)
	if len(unresolved) != 1 || unresolved[0].Command != "git reset --hard HEAD" {
		t.Fatalf("resolved PowerShell compatibility guardrail should be filtered while destructive guardrail remains, got %#v", unresolved)
	}
}

func TestUnresolvedFailedSubAgentDynamicToolsRequireLaterSameTargetSuccess(t *testing.T) {
	tools := []CodingSubAgentDynamicToolResult{
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "browser closed", seq: 1},
		{Tool: "call_mcp_tool", Name: "browser/open", Succeeded: true, Summary: "opened", seq: 2},
	}
	unresolved := unresolvedFailedSubAgentDynamicTools(tools)
	if len(unresolved) != 1 || unresolved[0].Name != "browser/screenshot" {
		t.Fatalf("different successful dynamic tool target should not resolve failed target, got %#v", unresolved)
	}

	tools = append(tools, CodingSubAgentDynamicToolResult{Tool: "call_mcp_tool", Name: " browser/screenshot ", Succeeded: true, Summary: "captured", seq: 3})
	if unresolved := unresolvedFailedSubAgentDynamicTools(tools); len(unresolved) != 0 {
		t.Fatalf("later same dynamic tool target success should resolve failed target, got %#v", unresolved)
	}

	tools = []CodingSubAgentDynamicToolResult{
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: false, Summary: "browser closed", seq: 1},
		{Tool: "call_mcp_tool", Name: "browser/screenshot", Succeeded: true, Summary: "(无输出)", seq: 2},
	}
	unresolved = unresolvedFailedSubAgentDynamicTools(tools)
	if len(unresolved) != 2 {
		t.Fatalf("empty successful dynamic tool output should not resolve failed target and should remain actionable, got %#v", unresolved)
	}

	tools = []CodingSubAgentDynamicToolResult{
		{Tool: "call_mcp_tool", Succeeded: false, Summary: "target unavailable", seq: 1},
		{Tool: "call_mcp_tool", Name: "browser/open", Succeeded: true, Summary: "opened", seq: 2},
	}
	unresolved = unresolvedFailedSubAgentDynamicTools(tools)
	if len(unresolved) != 1 || unresolved[0].Summary != "target unavailable" {
		t.Fatalf("unnamed failed dynamic tool should not be resolved by same tool success on another target, got %#v", unresolved)
	}
}

func TestCodingSubAgentCodeGraphCommandCountsAsExploration(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	cb.trackCommandResult(map[string]interface{}{
		"command":     `codegraph explore "buildTaskUserMessage"`,
		"working_dir": project,
	}, "found symbol and callers", true)
	cb.trackFile("gui/coding_subagent.go")

	searches := cb.getSearchesRun()
	if len(searches) != 1 {
		t.Fatalf("expected codegraph command to create one search record, got %d", len(searches))
	}
	if searches[0].Tool != "codegraph" || !strings.Contains(searches[0].Query, "codegraph explore") || !searches[0].Succeeded {
		t.Fatalf("unexpected codegraph search record: %#v", searches[0])
	}
	if !cb.exploredBeforeFirstEdit() {
		t.Fatalf("successful codegraph exploration before edit should satisfy exploration gate")
	}

	cb = &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	cb.trackCommandResult(map[string]interface{}{
		"command":     `codegraph.exe node gui/coding_subagent.go`,
		"working_dir": project,
	}, "file source", true)
	cb.trackCommandResult(map[string]interface{}{
		"command":     `codegraph.cmd explore "quality audit"`,
		"working_dir": project,
	}, "symbols", true)
	cb.trackCommandResult(map[string]interface{}{
		"command":     `./tools/codegraph explore "orchestrator"`,
		"working_dir": project,
	}, "symbols", true)
	if searches := cb.getSearchesRun(); len(searches) != 3 || searches[0].Tool != "codegraph" || searches[1].Tool != "codegraph" || searches[2].Tool != "codegraph" {
		t.Fatalf("codegraph executable suffixes and paths should count as exploration, got %#v", searches)
	}

	cb = &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	cb.trackCommandResult(map[string]interface{}{
		"command":     `codegraph explore "missing"`,
		"working_dir": project,
	}, "No results found", true)
	cb.trackFile("gui/coding_subagent.go")
	searches = cb.getSearchesRun()
	if len(searches) != 1 || !subAgentSearchSuccessLooksEmpty(searches[0]) {
		t.Fatalf("empty codegraph result should be audited as empty successful search, got %#v", searches)
	}
	if cb.exploredBeforeFirstEdit() {
		t.Fatalf("empty codegraph result before edit should not satisfy exploration gate")
	}

	cb = &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	cb.trackCommandResult(map[string]interface{}{
		"command":     `codegraph explore "missing"`,
		"working_dir": project,
	}, "command failed", false)
	cb.trackCommandResult(map[string]interface{}{
		"command":     "go test ./gui",
		"working_dir": project,
	}, "ok", true)
	if searches := cb.getSearchesRun(); len(searches) != 0 {
		t.Fatalf("failed codegraph or ordinary commands should not create search records: %#v", searches)
	}
}

func TestCodingSubAgentSearchTracking(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	cb.trackSearchResult("Glob", map[string]interface{}{
		"pattern": "**/*.go",
		"path":    project,
	}, filepath.Join(project, "main.go"), true)
	cb.trackSearchResult("ripgrep", map[string]interface{}{
		"pattern": "func main",
		"path":    project,
	}, "main.go:1:func main() {}", true)
	cb.trackSearchResult("knowledge_search", map[string]interface{}{
		"query": "API contract",
	}, "2 results", true)

	searches := cb.getSearchesRun()
	if len(searches) != 3 {
		t.Fatalf("expected 3 search records, got %d", len(searches))
	}
	if searches[0].Tool != "Glob" || searches[0].Query != "**/*.go" || !searches[0].Succeeded {
		t.Fatalf("unexpected Glob record: %#v", searches[0])
	}
	if searches[1].Tool != "ripgrep" || searches[1].Query != "func main" || !searches[1].Succeeded {
		t.Fatalf("unexpected ripgrep record: %#v", searches[1])
	}
	if searches[2].Tool != "knowledge_search" || searches[2].Query != "API contract" || !searches[2].Succeeded {
		t.Fatalf("unexpected knowledge_search record: %#v", searches[2])
	}
}

func TestCodingSubAgentSearchTrackingCompactsLongFields(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	longQuery := "func " + strings.Repeat("VeryLongSymbolName", 30)
	longPath := filepath.Join(project, strings.Repeat("very-long-folder"+string(filepath.Separator), 30))

	cb.trackSearchResult("ripgrep", map[string]interface{}{
		"pattern": longQuery,
		"path":    longPath,
	}, strings.Repeat("main.go:1:match\n", 300), true)

	searches := cb.getSearchesRun()
	if len(searches) != 1 {
		t.Fatalf("expected 1 search record, got %d", len(searches))
	}
	if !strings.Contains(searches[0].Query, "截断") {
		t.Fatalf("expected long query to be compacted, got %q", searches[0].Query)
	}
	if !strings.Contains(searches[0].Path, "截断") {
		t.Fatalf("expected long path to be compacted, got %q", searches[0].Path)
	}
	if !strings.Contains(searches[0].Summary, "截断") {
		t.Fatalf("expected long search result to be compacted, got %q", searches[0].Summary)
	}
}

func TestSearchResultSummaryAndStatus(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.go")
	if err := os.WriteFile(file, []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	matched := agent.ToolGlobDetailed(map[string]interface{}{"path": dir, "pattern": "**/*.go"})
	if matched.Outcome != agent.SearchToolOutcomeMatched {
		t.Fatalf("matched outcome = %q, text=%q", matched.Outcome, matched.Text)
	}
	missing := agent.ToolGlobDetailed(map[string]interface{}{"path": dir, "pattern": "**/*.md"})
	if missing.Outcome != agent.SearchToolOutcomeNoMatch {
		t.Fatalf("missing outcome = %q, text=%q", missing.Outcome, missing.Text)
	}
	invalid := agent.ToolRipgrepDetailed(map[string]interface{}{"path": dir, "pattern": "["})
	if invalid.Outcome != agent.SearchToolOutcomeError {
		t.Fatalf("invalid regex outcome = %q, text=%q", invalid.Outcome, invalid.Text)
	}
	long := compactSearchResult(strings.Repeat("main.go:1:x\n", 300))
	if len(long) >= len(strings.Repeat("main.go:1:x\n", 300)) {
		t.Fatal("expected long search result to be truncated")
	}

	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: dir}}
	noMatchResult := cb.executeToolWithOutcome("Glob", `{"pattern":"**/*.md"}`)
	if noMatchResult.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("no-match Glob outcome = %q, want success; result=%s", noMatchResult.Outcome, noMatchResult.Text)
	}
	searches := cb.getSearchesRun()
	if len(searches) != 1 || !searches[0].Succeeded || searches[0].Query != "**/*.md" {
		t.Fatalf("no-match search should be audited as a successful tool call, got %#v", searches)
	}
	if countSuccessfulSubAgentSearches(searches) != 0 {
		t.Fatalf("no-match search should not count as successful exploration evidence, got %#v", searches)
	}
}

func TestSummarizeSubAgentExploration(t *testing.T) {
	status, summary := summarizeSubAgentExploration(nil, nil, nil, true)
	if status != "not_needed" || !strings.Contains(summary, "跳过") {
		t.Fatalf("not_needed exploration = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentExploration([]string{"main.go"}, nil, nil, true)
	if status != "missing" || !strings.Contains(summary, "没有记录") {
		t.Fatalf("missing exploration = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentExploration([]string{"main.go"}, []string{"main.go"}, nil, true)
	if status != "read_only" || !strings.Contains(summary, "1") {
		t.Fatalf("read_only exploration = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentExploration([]string{"main.go"}, []string{"main.go"}, []CodingSubAgentSearchResult{
		{Tool: "ripgrep", Query: "func main", Succeeded: true, Summary: "main.go: func main()"},
		{Tool: "Glob", Query: "**/*.go", Succeeded: false},
	}, true)
	if status != "explored" || !strings.Contains(summary, "1 次成功搜索") {
		t.Fatalf("explored summary = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentExploration([]string{"main.go"}, nil, []CodingSubAgentSearchResult{
		{Tool: "list_directory", Path: ".", Succeeded: true, Summary: "main.go\nREADME.md"},
	}, true)
	if status != codingSubAgentQualityMissing || !strings.Contains(summary, "没有记录") {
		t.Fatalf("directory listing alone should not satisfy existing-file exploration, got (%q, %q)", status, summary)
	}
}

func TestSummarizeSubAgentExplorationRequiresPreEditEvidence(t *testing.T) {
	status, summary := summarizeSubAgentExploration(
		[]string{"main.go"},
		[]string{"main.go"},
		[]CodingSubAgentSearchResult{{Tool: "ripgrep", Query: "func main", Succeeded: true, Summary: "main.go: func main()"}},
		false,
	)
	if status != codingSubAgentQualityMissing || !strings.Contains(summary, "首次修改前") {
		t.Fatalf("post-edit exploration should be missing, got (%q, %q)", status, summary)
	}
}

func TestCodingSubAgentExploredBeforeFirstEdit(t *testing.T) {
	project := t.TempDir()
	file := filepath.Join(project, "main.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	readFirst := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	readFirst.trackReadFile(file)
	readFirst.trackFile(file)
	if !readFirst.exploredBeforeFirstEdit() {
		t.Fatal("read before edit should satisfy pre-edit exploration")
	}

	editFirst := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	editFirst.trackFile(file)
	editFirst.trackReadFile(file)
	if editFirst.exploredBeforeFirstEdit() {
		t.Fatal("read after edit should not satisfy pre-edit exploration")
	}

	failedSearchFirst := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	failedSearchFirst.trackSearchResult("ripgrep", map[string]interface{}{"pattern": "func main"}, "no matches", false)
	failedSearchFirst.trackFile(file)
	if failedSearchFirst.exploredBeforeFirstEdit() {
		t.Fatal("failed search before edit should not satisfy pre-edit exploration")
	}

	noMatchSearchFirst := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	noMatchSearchFirst.trackSearchResult("ripgrep", map[string]interface{}{"pattern": "removed symbol"}, "no matches", true)
	noMatchSearchFirst.trackFile(file)
	if noMatchSearchFirst.exploredBeforeFirstEdit() {
		t.Fatal("no-match search before edit should not satisfy pre-edit exploration")
	}

	listDirFirst := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	listDirFirst.trackSearchResult("list_directory", map[string]interface{}{"path": "."}, "main.go\nREADME.md", true)
	listDirFirst.trackFile(file)
	if listDirFirst.exploredBeforeFirstEdit() {
		t.Fatal("directory listing before edit should not satisfy pre-edit exploration for existing files")
	}

	successSearchFirst := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	successSearchFirst.trackSearchResult("ripgrep", map[string]interface{}{"pattern": "func main"}, "main.go:1:func main", true)
	successSearchFirst.trackFile(file)
	if !successSearchFirst.exploredBeforeFirstEdit() {
		t.Fatal("successful search before edit should satisfy pre-edit exploration")
	}
}

func TestSubAgentPathEvidenceKeyCleansEquivalentPaths(t *testing.T) {
	cases := map[string]string{
		" /repo/./src//main.go ": "/repo/src/main.go",
		"src/../src/main.go":     "src/main.go",
		`C:\repo\src\main.go`:    "C:/repo/src/main.go",
		".":                      "",
		" ":                      "",
	}
	for input, want := range cases {
		if got := subAgentPathEvidenceKey(input); got != want {
			t.Fatalf("subAgentPathEvidenceKey(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAppendSubAgentExplorationSummary(t *testing.T) {
	summary := appendSubAgentExplorationSummary("完成", "read_only", "读取了 1 个文件后修改。")
	if !strings.Contains(summary, "## 探索状态") || !strings.Contains(summary, "READ_ONLY") {
		t.Fatalf("unexpected exploration summary: %s", summary)
	}
}

func TestSummarizeSubAgentVerification(t *testing.T) {
	status, summary := summarizeSubAgentVerification(nil, nil, 0)
	if status != "not_needed" || !strings.Contains(summary, "跳过") {
		t.Fatalf("not_needed summary = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, nil, 0)
	if status != "missing" || !strings.Contains(summary, "verification command") {
		t.Fatalf("missing summary = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "go test ./..." + strings.Repeat(" very-long-flag", 30), Succeeded: false, Summary: "compiler error: missing symbol\\nfull output"},
	}, 0)
	if status != "failed" || !strings.Contains(summary, "go test ./...") || !strings.Contains(summary, "compiler error: missing symbol") || !strings.Contains(summary, "截断") {
		t.Fatalf("failed summary = (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"},
		{Command: "go vet ./...", Succeeded: true, Summary: "go vet ./... ok"},
	}, 0)
	if status != "passed" || !strings.Contains(summary, "2 条") || !strings.Contains(summary, "`go test ./...`") || !strings.Contains(summary, "`go vet ./...`") {
		t.Fatalf("passed summary should include verification command list, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: true, seq: 2},
		{Command: "go test ./... > test.log", Succeeded: true, seq: 3},
	}, 1)
	if status != codingSubAgentQualityMissing || !strings.Contains(summary, "failure-suppressing shell syntax") || !strings.Contains(summary, "output redirection") {
		t.Fatalf("fresh unsafe verification should invalidate adjacent passing verification, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "go fmt ./...", Succeeded: true},
		{Command: "npm run format", Succeeded: true},
		{Command: "make fmt", Succeeded: true},
		{Command: "prettier --write .", Succeeded: true},
		{Command: "biome format --write .", Succeeded: true},
	}, 0)
	if status != codingSubAgentQualityMissing || !strings.Contains(summary, "test/build/lint/typecheck") {
		t.Fatalf("formatter-only commands should not satisfy verification, got (%q, %q)", status, summary)
	}
}

func TestSummarizeSubAgentVerificationAcceptsMakeWithStderrMerge(t *testing.T) {
	// Regression (remote T3 sysinfo): agent runs
	//   mkdir -p build && cd build && cmake .. 2>&1 && make 2>&1
	// and gets [100%] Built target, but quality gate said "none were verification"
	// because `make 2>&1` treated "2>&1" as a make target.
	cmd := "cd /home/sysinfo9 && mkdir -p build && cd build && cmake .. 2>&1 && make 2>&1"
	if !isSubAgentVerificationCommand(cmd) {
		t.Fatalf("cmake+make build pipeline with 2>&1 must count as verification: %q", cmd)
	}
	if !isSubAgentVerificationCommand("make 2>&1") {
		t.Fatal("bare make 2>&1 must count as verification")
	}
	if !isSubAgentVerificationCommand("make -j4 2>&1") {
		t.Fatal("make -j4 2>&1 must count as verification")
	}
	status, summary := summarizeSubAgentVerification([]string{"/home/sysinfo9/src/sysinfo.cpp"}, []CodingSubAgentCommandResult{
		{Command: cmd, Succeeded: true, Summary: "[100%] Built target sysinfo\nEXIT: 0", seq: 5},
		{Command: "ls -la /home/sysinfo9/src", Succeeded: true, Summary: "sysinfo.cpp", seq: 2},
	}, 3)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("remote cmake/make build should satisfy verification, got (%q, %q)", status, summary)
	}
	// mkdir -p build must not force background-long classification for a short make.
	if isLongRemoteCommand(cmd) {
		t.Fatalf("mkdir -p build && make must not be treated as long remote command, got long for %q", cmd)
	}
	if !isLongRemoteCommand("make -j8 install") {
		t.Fatal("make -j8 install should remain classified as a long remote command")
	}
	if !isLongRemoteCommand("make build") {
		t.Fatal("make build should remain classified as a long remote command")
	}
	// First positional target wins: "all" is not long even if "install" appears later
	// as a second word (must not scan past the first target).
	if isLongRemoteCommand("make all install") {
		t.Fatal("make all install should not be long solely due to a later install word")
	}
	if isLongRemoteCommand("make clean") {
		t.Fatal("make clean should not be classified as a long remote command")
	}
}

func TestSummarizeSubAgentVerificationAcceptsPythonPyCompile(t *testing.T) {
	// Regression: remote CLI tools often only run `python3 -m py_compile` after
	// edits. That must count as verification so the banner is not "远程编程未完成"
	// when the work actually succeeded.
	status, summary := summarizeSubAgentVerification([]string{"/home/sysinfo/sysinfo.py"}, []CodingSubAgentCommandResult{
		{Command: "python3 -m py_compile sysinfo.py", Succeeded: true, Summary: "", seq: 2},
		{Command: "ls -la", Succeeded: true, Summary: "sysinfo.py", seq: 1},
	}, 1)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("python3 -m py_compile should satisfy verification, got (%q, %q)", status, summary)
	}
	if !strings.Contains(summary, "py_compile") {
		t.Fatalf("summary should mention py_compile: %q", summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"/home/sysinfo/sysinfo.py"}, []CodingSubAgentCommandResult{
		{Command: "python3 -m compileall .", Succeeded: true, Summary: "(无输出)", seq: 3},
	}, 0)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("python3 -m compileall should satisfy verification with silent success, got (%q, %q)", status, summary)
	}
}

func TestSummarizeSubAgentVerificationRejectsEmptySuccessfulOutput(t *testing.T) {
	status, summary := summarizeSubAgentVerification([]string{"main.py"}, []CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: true, Summary: "================ no tests collected in 0.01s ================"},
	}, 0)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "未实际执行测试或检查") || !strings.Contains(summary, "`pytest tests`") {
		t.Fatalf("empty successful pytest output should fail quality audit, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.ts"}, []CodingSubAgentCommandResult{
		{Command: "npm test", Succeeded: true, Summary: "No test files found, exiting with code 0"},
	}, 0)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "未实际执行测试或检查") {
		t.Fatalf("empty successful npm test output should fail quality audit, got (%q, %q)", status, summary)
	}

	emptySuccessfulOutputs := []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: true},
		{Command: "go test ./...", Succeeded: true, Summary: "   "},
		{Command: "go test ./...", Succeeded: true, Summary: "(无输出)"},
		{Command: "go test ./pkg/empty", Succeeded: true, Summary: "?   \tgithub.com/RapidAI/CodeClaw/pkg/empty\t[no test files]"},
		{Command: "node --test", Succeeded: true, Summary: "# tests 0\n# suites 0\n# pass 0\n# fail 0"},
		{Command: "rspec", Succeeded: true, Summary: "0 examples, 0 failures"},
		{Command: "vendor/bin/phpunit", Succeeded: true, Summary: "No tests executed!"},
		{Command: "gradle test", Succeeded: true, Summary: "0 tests completed, 0 failed"},
		{Command: "python -m unittest", Succeeded: true, Summary: "----------------------------------------------------------------------\nRan 0 tests in 0.000s\n\nOK"},
		{Command: "bundle exec cucumber", Succeeded: true, Summary: "0 scenarios\n0 steps\n0m0.000s"},
		{Command: "vendor/bin/phpunit", Succeeded: true, Summary: "OK (0 tests, 0 assertions)"},
		{Command: "vitest run", Succeeded: true, Summary: "Test Files  0 passed (0)\nTests  0 passed (0)"},
		{Command: "jest --runInBand", Succeeded: true, Summary: "Test Suites: 0 passed, 0 total\nTests:       0 total\nSnapshots:   0 total"},
		{Command: "vitest run", Succeeded: true, Summary: "Test Files: 0 passed (0)\nTests: 0 total"},
		{Command: "go test ./...", Succeeded: true, Summary: `go: warning: "./..." matched no packages`},
		{Command: "mvn test", Succeeded: true, Summary: "[INFO] No tests to run."},
		{Command: "cargo test", Succeeded: true, Summary: "running 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored"},
		{Command: "pytest -m slow", Succeeded: true, Summary: "collected 12 items / 12 deselected / 0 selected"},
		{Command: "dotnet test", Succeeded: true, Summary: "Total tests: 0. Passed: 0. Failed: 0. Skipped: 0."},
		{Command: "biome check .", Succeeded: true, Summary: "Checked 0 files in 2ms. No fixes applied."},
		{Command: "prettier --check src", Succeeded: true, Summary: "Checking formatting...\n0 files checked."},
		{Command: "eslint .", Succeeded: true, Summary: "Processed 0 files."},
		{Command: "eslint .", Succeeded: true, Summary: "No files matched the pattern \"src/**/*.ts\"."},
		{Command: "prettier --check src", Succeeded: true, Summary: "No matching files. Patterns tried: src/**/*.tsx"},
		{Command: "biome check src", Succeeded: true, Summary: "No files to check."},
		{Command: "ruff check src", Succeeded: true, Summary: "Found 0 files."},
		{Command: "mypy src", Succeeded: true, Summary: "There are no source files."},
		{Command: "pnpm --filter missing-package test", Succeeded: true, Summary: "No projects matched the filters in \"D:\\work\\repo\""},
		{Command: "npm test -- --testNamePattern missing", Succeeded: true, Summary: "No tests matching pattern \"missing\" were found."},
	}
	for _, command := range emptySuccessfulOutputs {
		status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{command}, 0)
		if status != codingSubAgentQualityFailed || !strings.Contains(summary, "未实际执行测试或检查") || !strings.Contains(summary, "`"+command.Command+"`") {
			t.Fatalf("empty successful output should fail quality audit for %q, got (%q, %q)", command.Command, status, summary)
		}
	}

	status, summary = summarizeSubAgentVerification([]string{"main.py"}, []CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: true, Summary: "1 passed in 0.05s"},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`pytest tests`") {
		t.Fatalf("normal successful pytest output should pass, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.py"}, []CodingSubAgentCommandResult{
		{Command: "pytest -m slow", Succeeded: true, Summary: "collected 12 items / 2 deselected / 10 selected"},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`pytest -m slow`") {
		t.Fatalf("pytest deselected count should not look empty when tests were selected, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"spec/app_spec.rb"}, []CodingSubAgentCommandResult{
		{Command: "rspec", Succeeded: true, Summary: "10 examples, 0 failures"},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`rspec`") {
		t.Fatalf("normal successful rspec output should pass, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"features/app.feature"}, []CodingSubAgentCommandResult{
		{Command: "bundle exec cucumber", Succeeded: true, Summary: "1 scenario (1 passed)\n3 steps (3 passed)\n0 failures"},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`bundle exec cucumber`") {
		t.Fatalf("normal successful cucumber output with 0 failures should pass, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"App.Tests/UnitTest1.cs"}, []CodingSubAgentCommandResult{
		{Command: "dotnet test", Succeeded: true, Summary: "Total tests: 10. Passed: 10. Failed: 0. Skipped: 0."},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`dotnet test`") {
		t.Fatalf("normal successful dotnet output should pass, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"src/app.ts"}, []CodingSubAgentCommandResult{
		{Command: "eslint .", Succeeded: true, Summary: "10 files checked, 0 errors"},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`eslint .`") {
		t.Fatalf("normal successful eslint output with 0 errors should pass, got (%q, %q)", status, summary)
	}
}

func TestCountSuccessfulSubAgentVerificationCommandsRejectsEmptySuccessfulOutput(t *testing.T) {
	count := countSuccessfulSubAgentVerificationCommands([]CodingSubAgentCommandResult{
		{Command: "pytest tests", Succeeded: true, Summary: "no tests collected in 0.01s"},
		{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"},
	})
	if count != 1 {
		t.Fatalf("expected only non-empty verification output to count, got %d", count)
	}
}

func TestSummarizeSubAgentVerificationAllowsLaterEquivalentSuccess(t *testing.T) {
	status, summary := summarizeSubAgentVerification([]string{"main.py"}, []CodingSubAgentCommandResult{
		{Command: "pytest tests", WorkingDir: "/repo", Succeeded: false, Summary: "FAILED tests/test_main.py", seq: 2},
		{Command: "pytest tests", WorkingDir: "/repo", Succeeded: true, Summary: "1 passed in 0.1s", seq: 3},
	}, 1)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "1 条有效") || strings.Contains(summary, "FAILED tests/test_main.py") {
		t.Fatalf("later equivalent success should resolve verification failure, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.py"}, []CodingSubAgentCommandResult{
		{Command: "pytest tests", WorkingDir: "/repo", Succeeded: false, Summary: "FAILED tests/test_main.py", seq: 2},
		{Command: "pytest tests", WorkingDir: "/other", Succeeded: true, Summary: "1 passed in 0.1s", seq: 3},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "FAILED tests/test_main.py") {
		t.Fatalf("different working dir success should not resolve verification failure, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.py"}, []CodingSubAgentCommandResult{
		{Command: "pytest tests", WorkingDir: "/repo", Succeeded: false, Summary: "FAILED tests/test_main.py", seq: 2},
		{Command: "pytest tests", WorkingDir: "/repo", Succeeded: true, Summary: "no tests collected", seq: 3},
	}, 1)
	if status != codingSubAgentQualityFailed || !strings.Contains(summary, "FAILED tests/test_main.py") {
		t.Fatalf("empty equivalent success should not resolve verification failure, got (%q, %q)", status, summary)
	}
}

func TestSummarizeSubAgentVerificationPassedSummaryCapsCommands(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./pkg/a", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/pkg/a 0.1s"},
		{Command: "go test ./pkg/b", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/pkg/b 0.1s"},
		{Command: "go test ./pkg/c", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/pkg/c 0.1s"},
		{Command: "go test ./pkg/d", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/pkg/d 0.1s"},
		{Command: "go test ./pkg/e", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/pkg/e 0.1s"},
		{Command: "go test ./pkg/f", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/pkg/f 0.1s"},
	}
	status, summary := summarizeSubAgentVerification([]string{"main.go"}, commands, 0)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("passed summary status = %q, summary=%q", status, summary)
	}
	if !strings.Contains(summary, "`go test ./pkg/a`") || !strings.Contains(summary, "还有 1 条未展开") || strings.Contains(summary, "go test ./pkg/f") {
		t.Fatalf("passed summary should cap command list, got %q", summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "npm run `test`", Succeeded: true, Summary: "1 test passed"},
	}, 0)
	if status != codingSubAgentQualityPassed || !strings.Contains(summary, "`npm run 'test'`") {
		t.Fatalf("passed summary should escape inline-code backticks, got (%q, %q)", status, summary)
	}
}
func TestSummarizeSubAgentVerificationIgnoresNonVerificationCommands(t *testing.T) {
	status, summary := summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: true},
		{Command: "pwd", Succeeded: true},
	}, 0)
	if status != "missing" || !strings.Contains(summary, "test/build/lint/typecheck") {
		t.Fatalf("non-verification commands should not satisfy verification, got (%q, %q)", status, summary)
	}

	status, summary = summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "git status --short", Succeeded: false},
		{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s"},
	}, 0)
	if status != "passed" || !strings.Contains(summary, "1 条") {
		t.Fatalf("only verification commands should determine pass count, got (%q, %q)", status, summary)
	}
}

func TestIsSubAgentVerificationCommand(t *testing.T) {
	positive := []string{
		"go test ./...",
		"go.exe test ./...",
		"go -C gui test ./...",
		"go -C=gui test ./...",
		"go -C gui vet ./...",
		"go -C=gui build ./...",
		"go test ./... 2>&1",
		`go test ./... -run "TestAPI|TestHandler"`,
		"go test ./... -run TestIsSubAgentVerificationCommand",
		"go test ./... -run '^$' -bench .",
		"go test -run=^$ -bench=BenchmarkRender ./gui",
		"go test ./... -run '^$' -fuzz FuzzParse",
		"go test ./... -count=1",
		"go test ./... -count 2",
		"go test ./... ; go vet ./...", // both segments verify; not a masked-exit suppression
		`bash -lc 'go test ./... -run "TestAPI|TestHandler"'`,
		`powershell -NoProfile -Command 'go test ./... -run "TestAPI|TestHandler"'`,
		"bash -c go test ./...",
		`bash -lc "go test ./..."`,
		`powershell -NoProfile -Command "go test ./..."`,
		"bash -lc go test ./...",
		"powershell -NoProfile -Command go test ./...",
		"pwsh -Command go test ./...",
		"cmd /c go test ./...",
		`cmd.exe /d /s /c "go test ./..."`,
		"cmd /c npm test",
		"npm run build",
		"npm --workspace web test",
		"npm --workspace=web run lint",
		"npm run -w web test",
		"npm.cmd test",
		"npm run lint",
		"npm test",
		"npm run test -- --watch=false",
		"npm run test:unit",
		`npm run "test:unit"`,
		"npm run unit",
		"npm run e2e",
		"npm run integration",
		"npm run verify",
		"npm run validate",
		"npm run ci",
		"npm run build:prod",
		"npm run type-check",
		"pnpm test",
		"pnpm --filter web test",
		"pnpm --filter=web run lint",
		"pnpm -F web exec vitest run",
		"pnpm lint",
		"pnpm run test:e2e",
		"pnpm run verify:all",
		"yarn test",
		"yarn --cwd web test",
		"yarn workspace web test",
		"yarn workspace web verify",
		"yarn workspaces foreach -A run test",
		"yarn workspaces foreach --all --topological run build",
		"yarn workspaces foreach --from web run lint",
		"yarn workspaces foreach --from web run ci",
		"yarn workspaces foreach -A exec tsc --noEmit",
		"yarn workspaces foreach --from web exec eslint .",
		"yarn workspaces foreach --all exec vitest run",
		"yarn build",
		"yarn test:unit",
		"node --test",
		"node --test test/*.test.js",
		"node --test --test-only=false test/*.test.js",
		"bun test",
		"bun run test",
		"bun run build",
		"bun run lint",
		"deno test",
		"deno lint",
		"deno check mod.ts",
		"deno task test",
		"deno task build",
		"deno task type-check",
		"dart test",
		"dart analyze lib test",
		"dart compile exe bin/server.dart",
		"flutter test",
		"flutter --device-id chrome test",
		"flutter analyze",
		"flutter build apk --debug",
		"mix test",
		"mix compile --warnings-as-errors",
		"mix credo --strict",
		"mix dialyzer",
		"MIX_ENV=test mix test",
		"cucumber",
		"bundle exec cucumber",
		"npm run typecheck",
		"eslint .",
		"eslint . --fix=false",
		"npm exec eslint .",
		"npm exec -- eslint .",
		"pnpm exec vitest run",
		"vitest run --ui=false",
		"jest --watchAll=false --runInBand",
		"pnpm dlx --package typescript tsc --noEmit",
		"yarn dlx tsc --noEmit",
		"corepack pnpm test",
		"corepack pnpm --filter web test",
		"corepack yarn --cwd web run lint",
		"corepack yarn run lint",
		"corepack npx eslint .",
		"corepack npx --yes eslint .",
		"npx tsc --noEmit",
		"python3 -m py_compile sysinfo.py",
		"python -m py_compile ./app/main.py",
		"python3 -m compileall .",
		"py -m py_compile tool.py",
		"npx turbo run test",
		"pnpm exec turbo run build --filter web",
		"yarn dlx turbo run lint typecheck",
		"npx nx test web",
		"npx nx run web:test",
		"pnpm exec nx affected -t test",
		"yarn nx run-many --target=lint",
		"npx --yes tsc --noEmit",
		"prettier --check .",
		"prettier -c .",
		"prettier --list-different .",
		"prettier --check . --write=false",
		"prettier --check . -w=false",
		"npx prettier --check .",
		"biome check .",
		"biome check . --write=false",
		"biome ci .",
		"biome lint .",
		"npx biome check .",
		"npx --package typescript tsc --noEmit",
		"npx.cmd tsc --noEmit",
		"cargo clippy --all-targets",
		"cargo test --workspace",
		"cargo test -- --nocapture",
		"cargo check --all-targets",
		"swift test",
		"swift test --filter ParserTests",
		"swift build",
		"zig test src/main.zig",
		"zig build test",
		"zig build",
		"stack test",
		"stack --stack-yaml stack-ci.yaml test",
		"stack build",
		"cabal test all",
		"cabal v2-test all",
		"cabal --project-file=cabal.project.ci build all",
		"cabal haddock all",
		"lein test",
		"lein check",
		"lein clj-kondo",
		"clojure -M:test",
		"clojure -X:test",
		"clojure -M:kaocha",
		"clj -M -m kaocha.runner",
		"bb test",
		"bb run test",
		"sbt test",
		"sbt compile",
		"sbt scalafmtCheckAll",
		"sbt clean test",
		"sbt +testQuick",
		"mill __.test",
		"mill app.compile",
		"mill app.scalafmtCheck",
		"dune runtest",
		"dune test",
		"dune build @check",
		"dune --profile release build @runtest",
		"opam exec -- dune runtest",
		"opam --switch 5.1 exec -- dune build @check",
		"go vet ./...",
		"go build ./...",
		"golangci-lint run ./...",
		"golangci-lint.exe run",
		"staticcheck ./...",
		"revive ./...",
		"pytest tests",
		"pytest.exe tests",
		"python -m pytest tests",
		"ruff check .",
		"ruff.exe check .",
		"python -m ruff check .",
		"mypy src",
		"python -m mypy src",
		"pyright",
		"basedpyright src",
		"pyre check",
		"uv run pytest tests",
		"uv run --with pytest pytest tests",
		"uvx --from ruff ruff check .",
		"uv run ruff check .",
		"uv run lint --fix=false",
		"uv run --project app pytest tests",
		"poetry run pytest tests",
		"poetry run -- mypy src",
		"poetry run mypy src",
		"poetry run lint --fix=false",
		"poetry check",
		"poetry --directory app check",
		"pipenv run pytest tests",
		"hatch run test",
		"hatch test",
		"pdm run pytest",
		"pdm check",
		"pdm --project app check",
		"rye test",
		"rye lint --fix=false",
		"tox -q",
		"nox -s tests",
		"make check",
		"make -C build",
		"make -C build test",
		"make -j4 all",
		"make -w test",
		"mingw32-make check",
		"just test",
		"just verify",
		"just ci",
		"just --justfile recipes.just lint",
		"just -d gui typecheck",
		"just --set profile ci test",
		"task test",
		"task e2e",
		"go-task integration",
		"go-task --taskfile Taskfile.yml build",
		"task -d gui lint",
		"task -s test",
		"mage test",
		"mage -d gui check",
		"bazel test //...",
		"bazel --bazelrc=.bazelrc build //app:all",
		"bazelisk test //pkg:unit",
		"pants test ::",
		"pants --pants-workdir .pants.d lint ::",
		"pants check src/python::",
		"buck2 test //app/...",
		"buck2 --isolation-dir task build //app:lib",
		"cmake --build build",
		"cmake --build build --target test",
		"ctest --test-dir build --output-on-failure",
		"ninja -C build test",
		"ninja -C build all",
		"ninja",
		"g++ -o hello hello.cpp",
		"gcc -Wall -Wextra main.c -o main",
		"clang++ -std=c++17 src/main.cc -o app",
		"cc -c src/module.c",
		"cl /EHsc hello.cpp",
		"make lint",
		"dotnet build",
		"dotnet test --no-build",
		"dotnet test --filter FullyQualifiedName~Unit",
		"dotnet vstest bin/Debug/app.Tests.dll",
		"dotnet format --verify-no-changes",
		"dotnet msbuild -t:Test",
		"dotnet msbuild /t:Restore,Build",
		"bundle exec rspec",
		"bundle exec lint --fix=false",
		"rails test",
		"bin/rails test test/models/user_test.rb",
		"bundle exec rails test",
		"rake test",
		"bundle exec rake spec",
		"bundle exec rake test:models",
		"rubocop",
		"rubocop -A=false",
		"bundle exec rubocop",
		"vendor/bin/phpunit",
		"./vendor/bin/phpunit",
		"vendor/bin/phpstan analyse src",
		"./vendor/bin/psalm --no-cache",
		"vendor/bin/pest --ci",
		"composer test",
		"composer run test",
		"composer run-script lint",
		"composer run lint -- --fix=false",
		"composer --working-dir app exec phpunit",
		"composer exec -- phpstan analyse src",
		"composer exec pest --ci",
		"./mvnw test",
		"mvn -q test",
		"mvn -B -pl app -am verify",
		"mvnw -DskipTests=false test",
		"mvn -Dmaven.test.skip=false verify",
		"mvnw verify",
		"gradlew.bat test",
		"gradlew.bat :app:build",
		"./gradlew check",
		"./gradlew --continue :service:check",
		"gradle :app:test",
		"gradle --continue :app:test",
		"CGO_ENABLED=0 go test ./...",
		"env CGO_ENABLED=0 go test ./...",
		"env -i CGO_ENABLED=0 go test ./...",
		"env -u GOPROXY go test ./...",
		"env --unset GOPROXY go test ./...",
		"cross-env CI=1 npm test",
		"cross-env-shell CI=1 npm run lint",
		"time go test ./...",
		"timeout 30s go test ./...",
		"timeout --preserve-status -k 5s 30s npm test",
		"timeout --signal=TERM 1m pytest tests",
		"gtimeout 45s go test ./gui",
		"env CI=1 timeout 30s go test ./...",
		"go test ./... && go vet ./...",
		"mkdir out || true; go test ./...",
		"optional-setup || true && go test ./...",
	}
	for _, command := range positive {
		if !isSubAgentVerificationCommand(command) {
			t.Fatalf("expected verification command: %q", command)
		}
	}

	negative := []string{
		"git status --short",
		"pwd",
		"ls",
		"echo test",
		"echo build",
		"echo lint",
		"echo --test",
		"rake assets:precompile",
		"rg test .",
		"git log --oneline --grep test",
		"npm exec serve .",
		"npm --workspace web exec serve .",
		"pnpm --filter web dev",
		"pytest --collect-only tests",
		"pytest --collect-only=true tests",
		"python -m pytest --co tests",
		"pytest --setup-only tests",
		"python -m pytest --setup-plan tests",
		"pytest --markers",
		"python -m pytest --trace-config",
		"pytest --help",
		"npx jest --listTests",
		"npx jest --listTests=true",
		"jest --showConfig",
		"jest --showConfig=true",
		"vitest list",
		"npx vitest --list",
		"npx vitest --list=true",
		"eslint --print-config src/app.ts",
		"eslint --print-config=true src/app.ts",
		"tsc --showConfig",
		"tsc --showConfig=true",
		"npx tsc --init",
		"npm test -- --watch",
		"npm run test -- --watch=true",
		"npm run test:watch",
		"pnpm run lint:watch",
		"yarn test:watch",
		"bun run test:watch",
		"deno task test:watch",
		"pnpm exec vitest watch",
		"vitest --watch",
		"vitest run --ui=true",
		"vitest run --ui=1",
		"jest --watchAll=true",
		"pytest tests --interactive=true",
		"jest --watchAll",
		"node --test --test-only",
		"node --test --test-only test/*.test.js",
		"node --test --test-only=true test/*.test.js",
		"node --test --test-only=1 test/*.test.js",
		"node --test --help",
		"node --test -h",
		"node --test --version",
		"node --test -v",
		"yarn workspace web start",
		"corepack npm exec serve .",
		"corepack pnpm --filter web dev",
		"poetry run serve",
		"poetry install",
		"poetry update",
		"poetry build",
		"poetry run lint --fix",
		"poetry run lint --fix=true",
		"poetry run lint --write=true",
		"uv run lint --fix",
		"uv run lint --write=true",
		"pipenv run flask run",
		"hatch run serve",
		"hatch build",
		"hatch env show",
		"pdm run serve",
		"pdm install",
		"pdm update",
		"pdm build",
		"rye lint --fix",
		"rye lint --write=true",
		"tox --listenvs",
		"tox --listenvs=true",
		"tox -l",
		"tox --showconfig",
		"nox --list-sessions",
		"nox --list-sessions=true",
		"nox --json",
		"bundle exec rails server",
		"bundle exec lint --fix",
		"bundle exec rspec --dry-run",
		"cucumber --dry-run",
		"bundle exec cucumber --dry-run",
		"cmake -S . -B build",
		"cmake --build build --target clean",
		"cmake --build build --target install",
		"ctest --show-only",
		"ctest -N",
		"ctest --help",
		"ninja -C build clean",
		"ninja -C build clean || true",
		"ninja -t clean",
		"ninja -tclean",
		"ninja -t=clean",
		"make -C build clean",
		"make clean",
		"make install",
		"g++ --version",
		"gcc -v",
		"clang++ -print-search-dirs",
		"cc -o hello hello.o",
		"cl /?",
		"dotnet run",
		"dotnet watch test",
		"dotnet tool restore",
		"dotnet format",
		"dotnet test --list-tests",
		"dotnet test --list-tests=true",
		"dotnet test -t",
		"dotnet vstest bin/Debug/app.Tests.dll /ListTests",
		"dotnet msbuild -t:Clean",
		"./vendor/bin/php-cs-fixer fix",
		"composer install",
		"composer update",
		"composer dump-autoload",
		"composer run serve",
		"composer run lint -- --fix",
		"composer run lint -- --fix=true",
		"composer run-script lint -- --write",
		"composer exec php-cs-fixer fix",
		"vendor/bin/phpunit --list-tests",
		"./vendor/bin/phpunit --list-groups",
		"vendor/bin/pest --list-suites",
		"phpunit --generate-configuration",
		"phpunit --migrate-configuration",
		"vendor/bin/phpstan clear-result-cache",
		"vendor/bin/phpstan dump-parameters",
		"./vendor/bin/psalm --init",
		"vendor/bin/psalm --alter",
		"vendor/bin/psalm --set-baseline=psalm-baseline.xml",
		"vendor/bin/psalm --clear-cache",
		"./mvnw dependency:tree",
		"mvn -q dependency:tree",
		"mvn -DskipTests test",
		"mvn test -DskipTests=true",
		"mvn -Dmaven.test.skip=true verify",
		"gradle dependencies",
		"./gradlew --dry-run test",
		"./gradlew --dry-run=true test",
		"gradle -m :app:test",
		"./gradlew build -x test",
		"gradle build -xtest",
		"gradle check --exclude-task test",
		"gradlew :app:build --exclude-task=:app:test",
		"./gradlew bootRun",
		"gradlew :app:run",
		"TEST_NAME=unit echo test",
		"env TEST_NAME=unit echo test",
		"time echo test",
		"timeout 1s echo test",
		"timeout --help",
		"timeout 30s go test ./... || true",
		"cmd /c echo test",
		"cmd /k go test ./...",
		"cmd /c go test ./... || true",
		"rg \"TODO\" .",
		"git diff -- .",
		"go -C gui env",
		"go test -c",
		"go test -c -o package.test",
		"go test -list . ./...",
		"go test ./... -list Test",
		"go test -list=Test ./...",
		"go test ./... -run '^$'",
		"go test -run=^$ ./...",
		"go test ./... -run $^",
		"go test ./... -count=0",
		"go test ./... -count 0",
		`go test ./... -count "0"`,
		"go fmt ./...",
		"cargo fmt --all",
		"cargo test --no-run",
		"cargo test -- --list",
		"cargo test -- --help",
		"cargo test --help",
		"cargo clippy --fix",
		"cargo clippy --fix=true",
		"eslint . --fix=true",
		"prettier --write=true .",
		"prettier --check . -w=true",
		"biome check . --write=true",
		"biome check . --apply=true",
		"rubocop --auto-correct=true",
		"rubocop -A=true",
		"swift run App",
		"swift package update",
		"swift package resolve",
		"zig run src/main.zig",
		"zig fmt src/main.zig",
		"stack run app",
		"stack setup",
		"cabal run app",
		"cabal update",
		"cabal install exe:app",
		"lein repl",
		"lein run",
		"lein deps",
		"clojure -M:dev",
		"clojure -X",
		"clj -M -m app.main",
		"bb run app",
		"bb repl",
		"sbt run",
		"sbt console",
		"sbt update",
		"sbt assembly",
		"mill app.run",
		"mill clean",
		"dune exec ./app.exe",
		"dune utop",
		"dune promote",
		"dune clean",
		"opam install dune",
		"opam update",
		"npm run format",
		"npm run fmt",
		"pnpm run format",
		"yarn format",
		"yarn workspaces foreach -A run format",
		"yarn workspaces foreach -A exec vite --host 0.0.0.0",
		"yarn workspaces foreach -A exec eslint --fix .",
		"make fmt",
		"make format",
		"just",
		"just --list",
		"just --list test",
		"just --summary test",
		"just test:watch",
		"just fmt",
		"just dev",
		"task --list",
		"task --list test",
		"task -l test",
		"go-task --list-all test",
		"task --dry test",
		"task test:watch",
		"task dev",
		"task format",
		"mage -l",
		"mage -l test",
		"mage -h test",
		"mage dev",
		"bazel run //app:server",
		"bazel clean",
		"bazel query //...",
		"pants run src/python/app.py",
		"pants tailor",
		"buck2 run //app:server",
		"buck2 clean",
		"prettier .",
		"prettier --write .",
		"npx prettier --write .",
		"npm run lint -- --fix",
		"pnpm run lint -- --fix",
		"yarn lint --fix",
		"eslint --fix .",
		"npx eslint --fix .",
		"ruff check --fix .",
		"python -m ruff check --fix .",
		"golangci-lint run --fix ./...",
		"rubocop -a",
		"bundle exec rubocop -A",
		"bundle exec rubocop --show-cops",
		"rubocop --init",
		"biome format .",
		"biome format --write .",
		"biome check --write .",
		"biome lint --suppress --reason reviewed .",
		"npx biome lint --suppress .",
		"go test ./... | Select-String FAIL",
		"go test ./... | findstr FAIL",
		"go test ./... 2>&1 | tee test.log",
		"bash -lc go test ./... | cat",
		"go test ./... || true",
		"bash -lc go test ./... || true",
		`bash -lc "go test ./... || true"`,
		`bash -lc "go test ./... | cat"`,
		`bash -lc "go test ./... > test.log"`,
		"go test ./... || echo ignored",
		"npm test || Write-Host ignored",
		"cmd /c go test ./... || exit /b 0",
		"npm test || exit 0",
		"pytest tests ; exit 0",
		"go test ./... ; true",
		"go test ./... ; echo done",
		"go test ./... && echo done",
		"go test ./... & echo done",
		"bash -lc go test ./... ; echo done",
		"bash -lc go test ./... && echo done",
		`bash -lc "go test ./... && echo done"`,
		`bash -lc "go test ./... & echo done"`,
		"go test ./... | tee test.log || true",
		"go test ./... > test.log",
		"go test ./... 1> test.log",
		"go test ./... >> test.log",
		"go test ./... 2> test.err",
		"go test ./... 2>>test.err",
		"go test ./... &> test.log",
		"go test ./... *> test.log",
		"bash -lc go test ./... > test.log",
		"ruff format .",
		"python -m ruff format .",
		"uv run --with ruff ruff format .",
		"uv run ruff format .",
		"npx --yes vite --host 0.0.0.0",
		"bun run dev",
		"bun run format",
		"deno fmt",
		"deno task dev",
		"deno task format",
		"dart format .",
		"dart pub get",
		"dart run build_runner watch",
		"flutter run",
		"flutter pub get",
		"flutter format .",
		"mix format",
		"mix deps.get",
		"mix phx.server",
		"npx turbo run format",
		"npx turbo prune web",
		"npx nx serve web",
		"npx nx graph",
		"npx nx reset",
		"npm exec -- vite --host 0.0.0.0",
		"golangci-lint cache clean",
		"mypy --install-types",
		"python -m mypy --install-types --non-interactive",
		"pyright --createstub requests",
		"basedpyright --createstub django",
		"pyre init",
	}
	for _, command := range negative {
		if isSubAgentVerificationCommand(command) {
			t.Fatalf("expected non-verification command: %q", command)
		}
	}
}

func TestCountFreshSubAgentVerificationAttemptsIncludesUnsafe(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: true, seq: 1},
		{Command: "go test ./... > test.log", Succeeded: true, seq: 3},
		{Command: "npm test", Succeeded: true, seq: 4},
	}

	if got := countFreshSubAgentVerificationAttempts(commands, 2); got != 2 {
		t.Fatalf("fresh verification attempt count = %d, want 2", got)
	}
}

func TestSummarizeSubAgentVerificationRequiresPostEditVerification(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: true, seq: 1},
	}
	status, summary := summarizeSubAgentVerification([]string{"main.go"}, commands, 2)
	if status != codingSubAgentQualityMissing || !strings.Contains(summary, "before the final edit") {
		t.Fatalf("stale verification should be missing, got (%q, %q)", status, summary)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: false, seq: 1},
		{Command: "go test ./...", Succeeded: true, Summary: "ok github.com/RapidAI/CodeClaw/gui 0.1s", seq: 3},
	}
	status, summary = summarizeSubAgentVerification([]string{"main.go"}, commands, 2)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("fresh passing verification should ignore stale pre-edit failure, got (%q, %q)", status, summary)
	}

	commands = []CodingSubAgentCommandResult{
		{Command: "go test ./...", Succeeded: true, seq: 1},
		{Command: "go test ./... > test.log", Succeeded: true, seq: 3},
	}
	status, summary = summarizeSubAgentVerification([]string{"main.go"}, commands, 2)
	if status != codingSubAgentQualityMissing ||
		!strings.Contains(summary, "failure-suppressing shell syntax") ||
		!strings.Contains(summary, "output redirection") ||
		strings.Contains(summary, "before the final edit") {
		t.Fatalf("fresh unsafe verification should be diagnosed before stale verification, got (%q, %q)", status, summary)
	}
}

func TestSummarizeSubAgentVerificationRejectsSuppressedFailureCommands(t *testing.T) {
	status, summary := summarizeSubAgentVerification([]string{"main.go"}, []CodingSubAgentCommandResult{
		{Command: "go test ./... || true", Succeeded: true},
		{Command: "npm test || exit 0", Succeeded: true},
		{Command: "go test ./... | tee test.log", Succeeded: true},
		{Command: "go test ./... ; echo done", Succeeded: true},
		{Command: "go test ./... && echo done", Succeeded: true},
		{Command: "go test ./... & echo done", Succeeded: true},
		{Command: "go test ./... > test.log", Succeeded: true},
	}, 0)
	if status != codingSubAgentQualityMissing ||
		!strings.Contains(summary, "failure-suppressing shell syntax") ||
		!strings.Contains(summary, "without || fallback") ||
		!strings.Contains(summary, "pipe filters") ||
		!strings.Contains(summary, "output redirection") ||
		!strings.Contains(summary, "extra commands") {
		t.Fatalf("suppressed verification commands should produce targeted missing summary, got (%q, %q)", status, summary)
	}
}

func TestUnsafeVerificationExcludesGitSelfChecks(t *testing.T) {
	for _, command := range []string{
		"git status --short; git diff --stat",
		`cd /repo && git status --short; echo "=== EXIT: $? ==="`,
	} {
		if isUnsafeSubAgentVerificationCommand(command) {
			t.Fatalf("git self-check must not be classified as unsafe verification: %q", command)
		}
	}
	if !isUnsafeSubAgentVerificationCommand("go test ./...; echo done") {
		t.Fatal("actual test followed by another command must remain unsafe")
	}
	if !isUnsafeSubAgentVerificationCommand("git status --short; go test ./...; echo done") {
		t.Fatal("a git self-check must not hide an unsafe verifier later in the command")
	}
}
func TestSummarizeSubAgentVerificationCapsFailedCommands(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentFailedVerificationSummaryMax+2; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: false,
			Summary:   fmt.Sprintf("failure %02d\\nmore output", i),
		})
	}

	status, summary := summarizeSubAgentVerification([]string{"main.go"}, commands, 0)
	if status != "failed" {
		t.Fatalf("status = %q, want failed; summary=%q", status, summary)
	}
	if strings.Contains(summary, "go test ./pkg/06") {
		t.Fatalf("failed verification summary should be capped, got %q", summary)
	}
	if !strings.Contains(summary, "还有 2 条未通过命令未展开") {
		t.Fatalf("expected remaining failed command count, got %q", summary)
	}
}

func TestSummarizeSubAgentVerificationPrioritizesActionableFailureDiagnostics(t *testing.T) {
	var commands []CodingSubAgentCommandResult
	for i := 0; i < codingSubAgentFailedVerificationSummaryMax+2; i++ {
		commands = append(commands, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("go test ./pkg/%02d", i),
			Succeeded: false,
			Summary:   "command exited with code 1",
			seq:       uint64(i + 1),
		})
	}
	commands[len(commands)-1].Summary = "[stderr] src/main.go:12: error: missing symbol\ncommand exited with code 1"

	status, summary := summarizeSubAgentVerification([]string{"main.go"}, commands, 0)
	if status != codingSubAgentQualityFailed {
		t.Fatalf("status = %q, want failed; summary=%q", status, summary)
	}
	if !strings.Contains(summary, "go test ./pkg/06") || !strings.Contains(summary, "src/main.go:12: error: missing symbol") {
		t.Fatalf("failed verification summary should keep actionable late diagnostic, got %q", summary)
	}
}

func TestAppendSubAgentVerificationSummary(t *testing.T) {
	summary := appendSubAgentVerificationSummary("完成", "missing", "没有运行 bash 验证命令。")
	if !strings.Contains(summary, "## 验证状态") || !strings.Contains(summary, "MISSING") {
		t.Fatalf("unexpected verification summary: %s", summary)
	}
}

func TestCountExistingSubAgentModifiedFiles(t *testing.T) {
	got := countExistingSubAgentModifiedFiles(
		[]string{"new.go", "existing.go", "existing.go", "also_existing.go"},
		[]string{"new.go"},
	)
	if got != 2 {
		t.Fatalf("existing modified count = %d, want 2", got)
	}

	got = countExistingSubAgentModifiedFiles([]string{"new.go"}, []string{"new.go"})
	if got != 0 {
		t.Fatalf("created-only modified count = %d, want 0", got)
	}
}

func TestApplySubAgentExplorationOutcomeFailsPassedTaskWhenExistingEditsLackExploration(t *testing.T) {
	status, errMsg := applySubAgentExplorationOutcome(TaskExecPassed, "", codingSubAgentQualityMissing, "no exploration", 1)
	if status != TaskExecFailed || errMsg != "no exploration" {
		t.Fatalf("missing exploration should fail existing-file edits, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentExplorationOutcome(TaskExecPassed, "", codingSubAgentQualityMissing, "created only", 0)
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("created-only edits should not require prior exploration, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentExplorationOutcome(TaskExecPassed, "", codingSubAgentQualityReadOnly, "read file", 1)
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("read-only exploration should satisfy exploration gate, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentExplorationOutcome(TaskExecFailed, "model error", codingSubAgentQualityMissing, "no exploration", 1)
	if status != TaskExecFailed || errMsg != "model error" {
		t.Fatalf("existing failure should be preserved, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentExplorationOutcome(TaskExecPassed, "", codingSubAgentQualityMissing, "", 1)
	if status != TaskExecFailed || !strings.Contains(errMsg, "no exploration before editing existing files") {
		t.Fatalf("missing exploration should use default diagnostic, got status=%s err=%q", status, errMsg)
	}
}
func TestApplySubAgentVerificationOutcome(t *testing.T) {
	status, errMsg := applySubAgentVerificationOutcome(TaskExecPassed, "", "failed", "go test failed")
	if status != TaskExecFailed || errMsg != "go test failed" {
		t.Fatalf("expected failed verification to fail task, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentVerificationOutcome(TaskExecPassed, "", "missing", "no commands")
	if status != TaskExecFailed || errMsg != "no commands" {
		t.Fatalf("missing verification should fail passed task, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentVerificationOutcome(TaskExecPassed, "", "missing", "")
	if status != TaskExecFailed || !strings.Contains(errMsg, "no verification command") {
		t.Fatalf("missing verification should use default diagnostic, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentVerificationOutcome(TaskExecPassed, "", "not_needed", "no changes")
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("not-needed verification should not fail task, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentVerificationOutcome(TaskExecFailed, "model error", "failed", "go test failed")
	if status != TaskExecFailed || errMsg != "model error" {
		t.Fatalf("existing task failure should be preserved, got status=%s err=%q", status, errMsg)
	}

	longVerification := strings.Repeat("verification failed\n", codingSubAgentErrorSummaryMaxRunes)
	status, errMsg = applySubAgentVerificationOutcome(TaskExecPassed, "", "failed", longVerification)
	if status != TaskExecFailed || !strings.Contains(errMsg, "截断") {
		t.Fatalf("failed verification should compact long errors, got status=%s err=%q", status, errMsg)
	}
}

func TestSubAgentVerificationOutcomeStatusTreatsMissingAsFailed(t *testing.T) {
	if got := subAgentVerificationOutcomeStatus(codingSubAgentQualityMissing); got != codingSubAgentQualityFailed {
		t.Fatalf("missing verification outcome = %q, want %q", got, codingSubAgentQualityFailed)
	}
	status, errMsg := applySubAgentVerificationOutcome(TaskExecPassed, "", subAgentVerificationOutcomeStatus(codingSubAgentQualityMissing), "no verification command")
	if status != TaskExecFailed || errMsg != "no verification command" {
		t.Fatalf("missing verification should fail passed task after outcome mapping, got status=%s err=%q", status, errMsg)
	}
	if got := subAgentVerificationOutcomeStatus(codingSubAgentQualityNotNeeded); got != codingSubAgentQualityNotNeeded {
		t.Fatalf("not-needed verification outcome = %q, want %q", got, codingSubAgentQualityNotNeeded)
	}
	if got := subAgentVerificationOutcomeStatus(codingSubAgentQualityPassed); got != codingSubAgentQualityPassed {
		t.Fatalf("passed verification outcome = %q, want %q", got, codingSubAgentQualityPassed)
	}
}

func TestApplySubAgentGuardrailOutcomeFailsPassedTask(t *testing.T) {
	violations := []CodingSubAgentGuardrailViolation{
		{Tool: "bash", Category: codingSubAgentGuardrailCategoryGit, Command: "git reset --hard", Summary: "blocked destructive git command"},
		{Tool: "read_file", Category: codingSubAgentGuardrailCategoryScope, Path: "../secret.txt", Summary: "outside project"},
	}
	status, errMsg := applySubAgentGuardrailOutcome(TaskExecPassed, "", violations)
	if status != TaskExecFailed || !strings.Contains(errMsg, "2 guardrail block") || !strings.Contains(errMsg, "blocked destructive git command") {
		t.Fatalf("guardrail outcome should fail passed task with compact diagnostic, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentGuardrailOutcome(TaskExecFailed, "model error", violations)
	if status != TaskExecFailed || !strings.Contains(errMsg, "model error") || !strings.Contains(errMsg, "2 guardrail block") {
		t.Fatalf("guardrail outcome should append to existing failure, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentGuardrailOutcome(TaskExecFailed, "", violations)
	if status != TaskExecFailed || !strings.Contains(errMsg, "2 guardrail block") {
		t.Fatalf("guardrail outcome should provide diagnostic for existing failed status with empty error, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentGuardrailOutcome(TaskExecPassed, "", nil)
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("empty guardrail outcome should not fail task, got status=%s err=%q", status, errMsg)
	}

	repeated := []CodingSubAgentGuardrailViolation{violations[0], violations[0], violations[0]}
	status, errMsg = applySubAgentGuardrailOutcome(TaskExecPassed, "", repeated)
	if status != TaskExecFailed || !strings.Contains(errMsg, "1 guardrail block") || strings.Contains(errMsg, "3 guardrail block") {
		t.Fatalf("repeated identical blocks should count once, got status=%s err=%q", status, errMsg)
	}
}

func TestCodingBashSSHRedirectIsNotAFailedCommand(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	sshResult := cb.executeToolWithOutcome("bash", `{"command":"ssh -o BatchMode=yes -p 99 znsoft@home.rapidai.tech true"}`)
	if sshResult.Outcome != codingToolOutcomeBlocked || !tool.IsRawSSHCommandRejection(sshResult.Text) {
		t.Fatalf("bash ssh = %#v", sshResult)
	}
	if cmds := cb.getCommandsRun(); len(cmds) != 0 {
		t.Fatalf("ssh redirect must not be stored as a failed command, got %#v", cmds)
	}
	violations := cb.getGuardrailViolations()
	if len(violations) != 1 || violations[0].Category != codingSubAgentGuardrailCategoryToolRedirect {
		t.Fatalf("ssh guardrail = %#v", violations)
	}
	if got := guardrailViolationSummaryPriority(violations[0]); got >= guardrailViolationSummaryPriority(CodingSubAgentGuardrailViolation{Category: codingSubAgentGuardrailCategoryCommand}) {
		t.Fatalf("ssh redirect priority %d must stay below a real command block", got)
	}
	status, errMsg := applySubAgentGuardrailOutcome(TaskExecPassed, "", guardrailViolationsForTaskOutcome(violations, true))
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("ssh redirect changed a passed task: status=%s err=%q", status, errMsg)
	}

	cb = &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	gitResult := cb.executeToolWithOutcome("bash", `{"command":"git reset --hard HEAD"}`)
	if gitResult.Outcome != codingToolOutcomeBlocked {
		t.Fatalf("git reset = %#v", gitResult)
	}
	if cmds := cb.getCommandsRun(); len(cmds) != 1 || cmds[0].Succeeded {
		t.Fatalf("destructive git must stay a failed command, got %#v", cmds)
	}
	status, errMsg = applySubAgentGuardrailOutcome(TaskExecPassed, "", guardrailViolationsForTaskOutcome(cb.getGuardrailViolations(), true))
	if status != TaskExecFailed || !strings.Contains(errMsg, "git reset") {
		t.Fatalf("destructive git must still fail the task, status=%s err=%q", status, errMsg)
	}

	cb = &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	nested := cb.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s1","command":"ssh other-host uptime"}`)
	if nested.Outcome != codingToolOutcomeBlocked || !tool.IsRawSSHCommandRejection(nested.Text) {
		t.Fatalf("nested ssh = %#v", nested)
	}
	status, errMsg = applySubAgentGuardrailOutcome(TaskExecPassed, "", guardrailViolationsForTaskOutcome(cb.getGuardrailViolations(), true))
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("nested ssh redirect changed a passed task: status=%s err=%q", status, errMsg)
	}

	cb = &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}
	remoteGit := cb.executeToolWithOutcome("ssh", `{"action":"exec","session_id":"s1","command":"git reset --hard HEAD"}`)
	if remoteGit.Outcome != codingToolOutcomeBlocked || !strings.Contains(remoteGit.Text, "高风险") {
		t.Fatalf("remote git reset = %#v", remoteGit)
	}
	status, errMsg = applySubAgentGuardrailOutcome(TaskExecPassed, "", guardrailViolationsForTaskOutcome(cb.getGuardrailViolations(), true))
	if status != TaskExecFailed || !strings.Contains(errMsg, "git reset") {
		t.Fatalf("remote git reset must still fail the task, status=%s err=%q", status, errMsg)
	}
}

func TestRawSSHRedirectDoesNotFailDeliveredCodingTask(t *testing.T) {
	sshCommand := "ssh -o BatchMode=yes -o ConnectTimeout=6 -p 99 znsoft@home.rapidai.tech true"
	rejection, rejected := tool.RejectRawSSHCommand(sshCommand)
	if !rejected {
		t.Fatal("diagnostic ssh command must stay rejected")
	}
	redirect := CodingSubAgentGuardrailViolation{
		Tool:     "bash",
		Category: classifyCodingGuardrailCategory("bash", "", sshCommand, rejection),
		Command:  sshCommand,
		Summary:  rejection,
	}
	if redirect.Category != codingSubAgentGuardrailCategoryToolRedirect {
		t.Fatalf("raw ssh category = %q", redirect.Category)
	}
	for _, gateOn := range []bool{false, true} {
		kept := guardrailViolationsForTaskOutcome([]CodingSubAgentGuardrailViolation{redirect}, gateOn)
		status, errMsg := applySubAgentGuardrailOutcome(TaskExecPassed, "", kept)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("raw ssh redirect must not fail a passed task (gate=%v), status=%s err=%q", gateOn, status, errMsg)
		}
	}
	// A rejection recorded before the category existed still carries the same text.
	legacy := redirect
	legacy.Category = codingSubAgentGuardrailCategoryCommand
	if kept := guardrailViolationsForTaskOutcome([]CodingSubAgentGuardrailViolation{legacy}, true); len(kept) != 0 {
		t.Fatalf("legacy command-category ssh rejection must leave the task outcome, kept %#v", kept)
	}
	commands := []CodingSubAgentCommandResult{
		{Command: "python chk_tables.py", Succeeded: true, Summary: "total bad rows: 0"},
		{Command: sshCommand, Succeeded: false, Summary: rejection},
	}
	quality, summary, count := summarizeSubAgentQuality("explored", "passed", true, []string{"README.md"}, nil, commands, 0, []CodingSubAgentGuardrailViolation{redirect}, nil)
	if quality != codingSubAgentQualityPassed || count != 0 || strings.Contains(summary, "guardrail") {
		t.Fatalf("quality must ignore a raw-ssh redirect, got %q %q %d", quality, summary, count)
	}

	labeledGit := CodingSubAgentGuardrailViolation{Tool: "bash", Category: codingSubAgentGuardrailCategoryGit, Command: "ssh host git reset --hard", Summary: "blocked destructive git command"}
	if kept := guardrailViolationsForTaskOutcome([]CodingSubAgentGuardrailViolation{labeledGit}, true); len(kept) != 1 || kept[0].Category != codingSubAgentGuardrailCategoryGit {
		t.Fatalf("a git label must stay even when the command text contains ssh, kept %#v", kept)
	}

	safety := CodingSubAgentGuardrailViolation{Tool: "bash", Category: codingSubAgentGuardrailCategoryGit, Command: "git reset --hard", Summary: "blocked destructive git command"}
	kept := guardrailViolationsForTaskOutcome([]CodingSubAgentGuardrailViolation{redirect, safety}, true)
	status, errMsg := applySubAgentGuardrailOutcome(TaskExecPassed, "", kept)
	if status != TaskExecFailed || !strings.Contains(errMsg, "blocked destructive git command") || strings.Contains(errMsg, "Raw ssh") {
		t.Fatalf("destructive git must still fail after the ssh redirect is dropped, status=%s err=%q", status, errMsg)
	}
}

func TestApplySubAgentDiffOutcomeFailsPassedTaskWhenModifiedDiffMissing(t *testing.T) {
	status, errMsg := applySubAgentDiffOutcome(TaskExecPassed, "", false, "git diff failed", 1)
	if status != TaskExecFailed || errMsg != "git diff failed" {
		t.Fatalf("missing diff check should fail passed task, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentDiffOutcome(TaskExecPassed, "", false, "", 1)
	if status != TaskExecFailed || !strings.Contains(errMsg, "git diff self-check") {
		t.Fatalf("missing diff check should use default diagnostic, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentDiffOutcome(TaskExecPassed, "", false, "no diff", 0)
	if status != TaskExecPassed || errMsg != "" {
		t.Fatalf("unchanged task should not require diff check, got status=%s err=%q", status, errMsg)
	}

	status, errMsg = applySubAgentDiffOutcome(TaskExecFailed, "model error", false, "git diff failed", 1)
	if status != TaskExecFailed || errMsg != "model error" {
		t.Fatalf("diff outcome should not replace existing failure, got status=%s err=%q", status, errMsg)
	}
}

func TestLimitSubAgentResultAuditSlices(t *testing.T) {
	var files []string
	for i := 0; i < codingSubAgentResultFilesMax+3; i++ {
		files = append(files, fmt.Sprintf("file-%03d.go", i))
	}
	limitedFiles := limitSubAgentStringSlice(files, codingSubAgentResultFilesMax)
	if len(limitedFiles) != codingSubAgentResultFilesMax {
		t.Fatalf("limited files = %d, want %d", len(limitedFiles), codingSubAgentResultFilesMax)
	}
	if limitedFiles[len(limitedFiles)-1] != fmt.Sprintf("file-%03d.go", codingSubAgentResultFilesMax-1) {
		t.Fatalf("expected earliest files to be kept, got last=%q", limitedFiles[len(limitedFiles)-1])
	}

	var commands []CodingSubAgentCommandResult
	var searches []CodingSubAgentSearchResult
	var guardrails []CodingSubAgentGuardrailViolation
	var dynamicTools []CodingSubAgentDynamicToolResult
	for i := 0; i < codingSubAgentResultAuditMax+2; i++ {
		commands = append(commands, CodingSubAgentCommandResult{Command: fmt.Sprintf("cmd-%03d", i), Succeeded: true})
		searches = append(searches, CodingSubAgentSearchResult{Query: fmt.Sprintf("query-%03d", i), Succeeded: true, Summary: "found match"})
		guardrails = append(guardrails, CodingSubAgentGuardrailViolation{Summary: fmt.Sprintf("guard-%03d", i)})
		dynamicTools = append(dynamicTools, CodingSubAgentDynamicToolResult{Tool: "call_mcp_tool", Name: fmt.Sprintf("server/tool-%03d", i), Succeeded: true})
	}
	commands[len(commands)-1].Succeeded = false
	searches[len(searches)-1].Succeeded = false
	searches[len(searches)-1].Summary = "ripgrep failed: invalid pattern"
	guardrails[len(guardrails)-1].Category = codingSubAgentGuardrailCategoryGit
	guardrails[len(guardrails)-1].Command = "git reset --hard"
	dynamicTools[len(dynamicTools)-1].Succeeded = false
	limitedCommands := limitSubAgentCommandResults(commands, codingSubAgentResultAuditMax)
	if len(limitedCommands) != codingSubAgentResultAuditMax {
		t.Fatalf("limited commands = %d, want %d", len(limitedCommands), codingSubAgentResultAuditMax)
	}
	if limitedCommands[0].Command != fmt.Sprintf("cmd-%03d", codingSubAgentResultAuditMax+1) || limitedCommands[0].Succeeded {
		t.Fatalf("late failed command should be preserved first, got %#v", limitedCommands[0])
	}
	limitedSearches := limitSubAgentSearchResults(searches, codingSubAgentResultAuditMax)
	if len(limitedSearches) != codingSubAgentResultAuditMax {
		t.Fatalf("limited searches = %d, want %d", len(limitedSearches), codingSubAgentResultAuditMax)
	}
	if limitedSearches[0].Query != fmt.Sprintf("query-%03d", codingSubAgentResultAuditMax+1) || limitedSearches[0].Succeeded {
		t.Fatalf("late failed search should be preserved first, got %#v", limitedSearches[0])
	}

	var successfulSearches []CodingSubAgentSearchResult
	for i := 0; i < codingSubAgentResultAuditMax+2; i++ {
		successfulSearches = append(successfulSearches, CodingSubAgentSearchResult{Query: fmt.Sprintf("pass-query-%03d", i), Succeeded: true, Summary: "found match", seq: uint64(i + 1)})
	}
	limitedSuccessfulSearches := limitSubAgentSearchResults(successfulSearches, codingSubAgentResultAuditMax)
	if limitedSuccessfulSearches[0].Query != fmt.Sprintf("pass-query-%03d", codingSubAgentResultAuditMax+1) || limitedSuccessfulSearches[len(limitedSuccessfulSearches)-1].Query != "pass-query-002" {
		t.Fatalf("same-status search audit should keep latest entries first, got %#v", limitedSuccessfulSearches)
	}
	limitedGuardrails := limitSubAgentGuardrailViolations(guardrails, codingSubAgentResultAuditMax)
	if len(limitedGuardrails) != codingSubAgentResultAuditMax {
		t.Fatalf("limited guardrails = %d, want %d", len(limitedGuardrails), codingSubAgentResultAuditMax)
	}
	if limitedGuardrails[0].Command != "git reset --hard" || limitedGuardrails[0].Category != codingSubAgentGuardrailCategoryGit {
		t.Fatalf("late high-risk guardrail should be preserved first, got %#v", limitedGuardrails[0])
	}
	limitedDynamicTools := limitSubAgentDynamicToolResults(dynamicTools, codingSubAgentResultAuditMax)
	if len(limitedDynamicTools) != codingSubAgentResultAuditMax {
		t.Fatalf("limited dynamic tools = %d, want %d", len(limitedDynamicTools), codingSubAgentResultAuditMax)
	}
	if limitedDynamicTools[0].Name != fmt.Sprintf("server/tool-%03d", codingSubAgentResultAuditMax+1) || limitedDynamicTools[0].Succeeded {
		t.Fatalf("late failed dynamic tool should be preserved first, got %#v", limitedDynamicTools[0])
	}

	allPassingCommands := make([]CodingSubAgentCommandResult, 0, codingSubAgentResultAuditMax+2)
	allPassingDynamicTools := make([]CodingSubAgentDynamicToolResult, 0, codingSubAgentResultAuditMax+2)
	for i := 0; i < codingSubAgentResultAuditMax+2; i++ {
		allPassingCommands = append(allPassingCommands, CodingSubAgentCommandResult{Command: fmt.Sprintf("pass-cmd-%03d", i), Succeeded: true})
		allPassingDynamicTools = append(allPassingDynamicTools, CodingSubAgentDynamicToolResult{Tool: "call_mcp_tool", Name: fmt.Sprintf("pass-tool-%03d", i), Succeeded: true, Summary: "ok"})
	}
	limitedPassingCommands := limitSubAgentCommandResults(allPassingCommands, codingSubAgentResultAuditMax)
	if limitedPassingCommands[0].Command != "pass-cmd-002" || limitedPassingCommands[len(limitedPassingCommands)-1].Command != fmt.Sprintf("pass-cmd-%03d", codingSubAgentResultAuditMax+1) {
		t.Fatalf("all-passing command audit should keep latest entries in order, got %#v", limitedPassingCommands)
	}
	limitedPassingDynamicTools := limitSubAgentDynamicToolResults(allPassingDynamicTools, codingSubAgentResultAuditMax)
	if limitedPassingDynamicTools[0].Name != "pass-tool-002" || limitedPassingDynamicTools[len(limitedPassingDynamicTools)-1].Name != fmt.Sprintf("pass-tool-%03d", codingSubAgentResultAuditMax+1) {
		t.Fatalf("all-passing dynamic tool audit should keep latest entries in order, got %#v", limitedPassingDynamicTools)
	}

	var commandsWithEmptySuccess []CodingSubAgentCommandResult
	var toolsWithEmptySuccess []CodingSubAgentDynamicToolResult
	for i := 0; i < codingSubAgentResultAuditMax+2; i++ {
		commandsWithEmptySuccess = append(commandsWithEmptySuccess, CodingSubAgentCommandResult{Command: fmt.Sprintf("pytest tests/%03d", i), Succeeded: true, Summary: "1 passed"})
		toolsWithEmptySuccess = append(toolsWithEmptySuccess, CodingSubAgentDynamicToolResult{Tool: "call_mcp_tool", Name: fmt.Sprintf("empty-tool-%03d", i), Succeeded: true, Summary: "ok"})
	}
	commandsWithEmptySuccess[0].Summary = "no tests collected"
	toolsWithEmptySuccess[0].Summary = "(无输出)"
	limitedEmptyCommands := limitSubAgentCommandResults(commandsWithEmptySuccess, codingSubAgentResultAuditMax)
	if limitedEmptyCommands[0].Command != "pytest tests/000" {
		t.Fatalf("empty-success command audit should preserve problem entry first, got %#v", limitedEmptyCommands)
	}
	limitedEmptyDynamicTools := limitSubAgentDynamicToolResults(toolsWithEmptySuccess, codingSubAgentResultAuditMax)
	if limitedEmptyDynamicTools[0].Name != "empty-tool-000" {
		t.Fatalf("empty-success dynamic tool audit should preserve problem entry first, got %#v", limitedEmptyDynamicTools)
	}

	var sameRiskGuardrails []CodingSubAgentGuardrailViolation
	for i := 0; i < codingSubAgentResultAuditMax+2; i++ {
		sameRiskGuardrails = append(sameRiskGuardrails, CodingSubAgentGuardrailViolation{
			Category: codingSubAgentGuardrailCategoryCommand,
			Command:  fmt.Sprintf("blocked-cmd-%03d", i),
			seq:      uint64(i + 1),
		})
	}
	limitedSameRiskGuardrails := limitSubAgentGuardrailViolations(sameRiskGuardrails, codingSubAgentResultAuditMax)
	if limitedSameRiskGuardrails[0].Command != fmt.Sprintf("blocked-cmd-%03d", codingSubAgentResultAuditMax+1) || limitedSameRiskGuardrails[len(limitedSameRiskGuardrails)-1].Command != "blocked-cmd-002" {
		t.Fatalf("same-risk guardrail audit should keep latest entries first, got %#v", limitedSameRiskGuardrails)
	}
}

func TestCollectSubAgentAuditKeepsUnboundedGateInputs(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: t.TempDir()}}
	for i := 0; i < codingSubAgentResultFilesMax+3; i++ {
		path := fmt.Sprintf("file-%03d.go", i)
		cb.trackFile(path)
	}
	for i := 0; i < codingSubAgentResultAuditMax+2; i++ {
		cb.trackCommandResult(map[string]interface{}{"command": fmt.Sprintf("go test ./pkg/%03d", i)}, "ok", true)
		cb.trackSearchResult("ripgrep", map[string]interface{}{"pattern": fmt.Sprintf("symbol-%03d", i)}, "match", true)
		cb.trackGuardrailViolation("bash", map[string]interface{}{"command": fmt.Sprintf("git reset --hard %03d", i)}, "blocked")
	}

	audit := collectSubAgentAudit(cb)
	if len(audit.AllFilesModified) != codingSubAgentResultFilesMax+3 || len(audit.FilesModified) != codingSubAgentResultFilesMax {
		t.Fatalf("files audit lengths = all %d limited %d", len(audit.AllFilesModified), len(audit.FilesModified))
	}
	if len(audit.AllCommandsRun) != codingSubAgentResultAuditMax+2 || len(audit.CommandsRun) != codingSubAgentResultAuditMax {
		t.Fatalf("command audit lengths = all %d limited %d", len(audit.AllCommandsRun), len(audit.CommandsRun))
	}
	if len(audit.AllSearchesRun) != codingSubAgentResultAuditMax+2 || len(audit.SearchesRun) != codingSubAgentResultAuditMax {
		t.Fatalf("search audit lengths = all %d limited %d", len(audit.AllSearchesRun), len(audit.SearchesRun))
	}
	if audit.SearchesRun[0].Query != fmt.Sprintf("symbol-%03d", codingSubAgentResultAuditMax+1) {
		t.Fatalf("search audit should keep latest tracked search first, got %#v", audit.SearchesRun)
	}
	if len(audit.AllGuardrailViolations) != codingSubAgentResultAuditMax+2 || len(audit.GuardrailViolations) != codingSubAgentResultAuditMax {
		t.Fatalf("guardrail audit lengths = all %d limited %d", len(audit.AllGuardrailViolations), len(audit.GuardrailViolations))
	}
	if audit.GuardrailViolations[0].Command != fmt.Sprintf("git reset --hard %03d", codingSubAgentResultAuditMax+1) {
		t.Fatalf("guardrail audit should keep latest tracked block first, got %#v", audit.GuardrailViolations)
	}
}

func TestCodingSubAgentLogsFailedOperationWithRedactedArgs(t *testing.T) {
	var buf bytes.Buffer
	oldOutput := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(oldOutput)
		log.SetFlags(oldFlags)
	}()

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: t.TempDir()},
		task:     &TaskItem{Index: 7, Title: "write failure"},
	}
	args, _ := json.Marshal(map[string]string{"path": "out.txt", "content": "secret-token-value" + strings.Repeat("x", writeFileMaxSize)})
	result := cb.executeToolWithOutcome("write_file", string(args))
	if result.Outcome == codingToolOutcomeSuccess {
		t.Fatal("expected write_file to fail")
	}
	logText := buf.String()
	if !strings.Contains(logText, "[coding-subagent] operation failed") || !strings.Contains(logText, "tool=write_file") || !strings.Contains(logText, "outcome=failed") {
		t.Fatalf("missing failure log details: %s", logText)
	}
	if strings.Contains(logText, "secret-token-value") {
		t.Fatalf("log should redact content argument, got: %s", logText)
	}
	if !strings.Contains(logText, "[redacted") {
		t.Fatalf("log should include redaction marker, got: %s", logText)
	}

	argsText := compactCodingSubAgentArgsLogText(`{"token":"abc123","password":"pw","path":"main.go","file_content":"full text","image_base64":"aGVsbG8tZnJhZ21lbnQ","headers":{"authorization":"Bearer secret-token","x-api-key":"header-key"},"items":[{"api_key":"nested-key"}]}`, 500)
	if strings.Contains(argsText, "abc123") || strings.Contains(argsText, "pw") || strings.Contains(argsText, "full text") || strings.Contains(argsText, "aGVsbG8tZnJhZ21lbnQ") || strings.Contains(argsText, "secret-token") || strings.Contains(argsText, "header-key") || strings.Contains(argsText, "nested-key") {
		t.Fatalf("sensitive arg keys should be redacted, got: %s", argsText)
	}

	freeform := compactCodingSubAgentLogText(`failed: token=abc123 Authorization: Bearer secret-token api-key: header-key {"access_token":"json-token","password":"json-password"} Authorization: Basic basic-token path=D:\workprj\aicoder\main.go`, 500)
	if strings.Contains(freeform, "abc123") || strings.Contains(freeform, "secret-token") || strings.Contains(freeform, "header-key") || strings.Contains(freeform, "json-token") || strings.Contains(freeform, "json-password") || strings.Contains(freeform, "basic-token") {
		t.Fatalf("freeform log text should redact secret-looking values, got: %s", freeform)
	}
	if !strings.Contains(freeform, `path=D:\workprj\aicoder\main.go`) {
		t.Fatalf("freeform log text should preserve non-secret diagnostics, got: %s", freeform)
	}

	quotedCLI := compactCodingSubAgentLogText(`failed: --token "abc def" /password 'one two' --api-key=key-123 --secret secret-value`, 500)
	for _, leaked := range []string{"abc def", "one two", "key-123", "secret-value"} {
		if strings.Contains(quotedCLI, leaked) {
			t.Fatalf("freeform CLI flag log text should redact quoted/inline secret %q, got: %s", leaked, quotedCLI)
		}
	}
	if !strings.Contains(quotedCLI, `--token "[redacted]"`) || !strings.Contains(quotedCLI, `/password '[redacted]'`) || !strings.Contains(quotedCLI, "--api-key=[redacted]") || !strings.Contains(quotedCLI, "--secret [redacted]") {
		t.Fatalf("freeform CLI flag log text should keep useful flag names with redaction markers, got: %s", quotedCLI)
	}

	invalidArgsText := compactCodingSubAgentArgsLogText(`{"path":"out.go","content":"secret-token-value`+strings.Repeat("x", 1024), 500)
	if strings.Contains(invalidArgsText, "secret-token-value") || strings.Contains(invalidArgsText, strings.Repeat("x", 128)) {
		t.Fatalf("invalid JSON arg text should redact content, got: %s", invalidArgsText)
	}
	if !strings.Contains(invalidArgsText, "invalid JSON redacted") || !strings.Contains(invalidArgsText, "content_field=true") {
		t.Fatalf("invalid JSON arg text should include redacted diagnostic summary, got: %s", invalidArgsText)
	}
}

func TestCodingSubAgentSkipsDiagnosticProbeFailureLog(t *testing.T) {
	var buf bytes.Buffer
	oldOutput := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(oldOutput)
		log.SetFlags(oldFlags)
	}()

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 3, Title: "probe compiler"},
	}
	args, _ := json.Marshal(map[string]string{"command": `g++ --version 2>&1; cmake --version 2>&1`})
	logCodingSubAgentOperationFailure(cb, "bash", string(args), codingToolExecutionResult{
		Text:    "PowerShell exception: 无法将“g++”项识别为 cmdlet",
		Outcome: codingToolOutcomeFailed,
	}, time.Millisecond)
	if got := buf.String(); got != "" {
		t.Fatalf("diagnostic probe failure should not be written to the main log, got %q", got)
	}
	cb.trackCommandResult(map[string]interface{}{"command": `g++ --version 2>&1; cmake --version 2>&1`}, "PowerShell exception: 无法将“g++”项识别为 cmdlet", false)
	if len(cb.commandsRun) != 1 || cb.commandsRun[0].Command != `g++ --version 2>&1; cmake --version 2>&1` || cb.commandsRun[0].Succeeded {
		t.Fatalf("diagnostic probe failure should remain in local command audit, got %#v", cb.commandsRun)
	}
	unresolved := unresolvedFailedSubAgentCommands(cb.commandsRun)
	if len(unresolved) != 1 || unresolved[0].Command != `g++ --version 2>&1; cmake --version 2>&1` {
		t.Fatalf("diagnostic probe without later verification should remain unresolved, got %#v", unresolved)
	}

	logCodingSubAgentOperationFailure(cb, "bash", `{"command":"clang++ -print-search-dirs"}`, codingToolExecutionResult{
		Text:    "clang++: command not found",
		Outcome: codingToolOutcomeFailed,
	}, time.Millisecond)
	if got := buf.String(); got != "" {
		t.Fatalf("compiler diagnostic probe failure should not be written to the main log, got %q", got)
	}

	logCodingSubAgentOperationFailure(cb, "bash", `{"command":"node --version && npm test"}`, codingToolExecutionResult{
		Text:    "FAIL src/app.test.ts: expected true to be false",
		Outcome: codingToolOutcomeFailed,
	}, time.Millisecond)
	logText := buf.String()
	if !strings.Contains(logText, "[coding-subagent] operation failed") || !strings.Contains(logText, "node --version") || !strings.Contains(logText, "npm test") || !strings.Contains(logText, "FAIL src/app.test.ts") {
		t.Fatalf("mixed diagnostic plus verification failure should still be logged, got %q", logText)
	}
	buf.Reset()

	logCodingSubAgentOperationFailure(cb, "bash", `{"command":"where.exe cl.exe"}`, codingToolExecutionResult{
		Text:    `FAIL at D:\test\test_hello.cpp:11: CHECK (result == "Hello, World!")`,
		Outcome: codingToolOutcomeFailed,
	}, time.Millisecond)
	logText = buf.String()
	if !strings.Contains(logText, "[coding-subagent] operation failed") || !strings.Contains(logText, "CHECK (result") {
		t.Fatalf("diagnostic-looking command with test assertion failure should still be logged, got %q", logText)
	}
	buf.Reset()

	logCodingSubAgentOperationFailure(cb, "bash", `{"command":"cmake --build build"}`, codingToolExecutionResult{
		Text:    "fatal error LNK1120: unresolved externals",
		Outcome: codingToolOutcomeFailed,
	}, time.Millisecond)
	logText = buf.String()
	if !strings.Contains(logText, "[coding-subagent] operation failed") || !strings.Contains(logText, "cmake --build build") || !strings.Contains(logText, "LNK1120") {
		t.Fatalf("real bash failure should still be logged, got %q", logText)
	}

	buf.Reset()
	logCodingSubAgentOperationFailure(cb, "bash", `{"command":"git reset --hard HEAD; where cl.exe"}`, codingToolExecutionResult{
		Text:    "blocked destructive command",
		Outcome: codingToolOutcomeFailed,
	}, time.Millisecond)
	if logText := buf.String(); !strings.Contains(logText, "[coding-subagent] operation failed") || !strings.Contains(logText, "git reset --hard HEAD") {
		t.Fatalf("mixed real command and diagnostic probe should still be logged, got %q", logText)
	}
}

func TestCodingSubAgentListDirectoryFailureHasErrorOutcome(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "list missing directory"},
	}
	result := cb.executeToolWithOutcome("list_directory", `{"path":"missing"}`)
	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("list_directory outcome = %q, want failed; result=%s", result.Outcome, result.Text)
	}
}

func TestCodingSubAgentEnsureFinalGitDiffReusesFreshDiff(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent:       &CodingSubAgent{projectPath: t.TempDir()},
		gitDiffChecked: true,
		lastGitDiff:    "diff --git a/main.go b/main.go\n+fresh",
		lastEditSeq:    2,
		lastDiffSeq:    3,
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if !checked || !strings.Contains(summary, "+fresh") {
		t.Fatalf("fresh diff should be reused, checked=%v summary=%q", checked, summary)
	}
}

func TestCodingSubAgentEnsureFinalGitDiffReusesFreshUntrackedCreatedDiff(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent:       &CodingSubAgent{projectPath: t.TempDir()},
		gitDiffChecked: true,
		lastGitDiff:    "Untracked files:\n- new_feature.go",
		lastEditSeq:    2,
		lastDiffSeq:    3,
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"new_feature.go"}, []string{"new_feature.go"})
	if !checked || !strings.Contains(summary, "new_feature.go") {
		t.Fatalf("fresh untracked created diff should be reused, checked=%v summary=%q", checked, summary)
	}
}

func TestCodingSubAgentEnsureFinalGitDiffRejectsFreshUnrelatedUntrackedDiff(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent:       &CodingSubAgent{projectPath: t.TempDir()},
		gitDiffChecked: true,
		lastGitDiff:    "Untracked files:\n- scratch.txt",
		lastEditSeq:    2,
		lastDiffSeq:    3,
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if checked {
		t.Fatalf("fresh unrelated untracked diff should not be reused, summary=%q", summary)
	}
	if !strings.Contains(summary, "未跟踪文件") || !strings.Contains(summary, "缺少本任务改动证据") {
		t.Fatalf("unrelated cached untracked diff should explain missing task evidence, got %q", summary)
	}
	if cb.gitDiffChecked {
		t.Fatal("gitDiffChecked should be reset after rejecting cached unrelated untracked diff")
	}
}

func TestCodingSubAgentEnsureFinalGitDiffRejectsStaleDiff(t *testing.T) {
	missingProject := filepath.Join(t.TempDir(), "missing-project")
	cb := &codingSubAgentCallbacks{
		subagent:       &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: missingProject},
		gitDiffChecked: true,
		lastGitDiff:    "diff --git a/main.go b/main.go\n+stale",
		lastEditSeq:    5,
		lastDiffSeq:    4,
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if checked {
		t.Fatalf("stale diff should force a new final diff check, got checked=true summary=%q", summary)
	}
	if strings.Contains(summary, "+stale") {
		t.Fatalf("stale diff summary should not be reused, got %q", summary)
	}
}

func TestCodingSubAgentGitDiffNonGitRepoReturnsSoftSuccess(t *testing.T) {
	project := t.TempDir()
	// The temporary directory can sit inside an unrelated checkout (a home
	// directory that happens to be a repository); the ceiling stops git from
	// walking up into it, so the project really is not a repository.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(project))
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: project},
		task:     &TaskItem{Index: 3, Title: "diff non git repo"},
	}

	result := cb.executeToolWithOutcome("git_diff", `{}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("non-git git_diff outcome = %q, want success; text=%q", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "not a Git repository") || !strings.Contains(result.Text, "coding audit") {
		t.Fatalf("non-git git_diff should explain soft skip, got %q", result.Text)
	}
	if !cb.gitDiffChecked {
		t.Fatal("gitDiffChecked should be true after soft non-git git_diff")
	}
}

func TestCodingSubAgentFinalGitDiffNonGitRepoMarksChecked(t *testing.T) {
	project := t.TempDir()
	// The ceiling keeps an unrelated checkout above the temporary directory
	// out of reach: the project must not look like a work tree.
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(project))
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: project},
		task:     &TaskItem{Index: 3, Title: "diff non git repo"},
	}

	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if !checked {
		t.Fatalf("non-git project should mark diff self-check as softly handled; summary=%q", summary)
	}
	if !strings.Contains(summary, "not a Git repository") || !strings.Contains(summary, "coding audit") {
		t.Fatalf("non-git diff soft skip should explain fallback evidence, got %q", summary)
	}
	if !cb.gitDiffChecked {
		t.Fatal("gitDiffChecked should be true after non-git soft diff self-check")
	}
}

func TestCodingSubAgentFinalGitDiffRejectsEmptyDiffAfterTrackedModification(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "main.go")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "commit", "-m", "init")

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 5, Title: "diff empty after revert"},
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if checked {
		t.Fatalf("empty final diff after a tracked modification should fail, summary=%q", summary)
	}
	if !strings.Contains(summary, "git diff 无输出") || !strings.Contains(summary, "最终 diff 为空") {
		t.Fatalf("empty final diff should explain missing evidence, got %q", summary)
	}
	if cb.gitDiffChecked {
		t.Fatal("gitDiffChecked should be reset after empty final diff")
	}
}

func TestCodingSubAgentFinalGitDiffRejectsUnrelatedUntrackedFiles(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "main.go")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "scratch.txt"), []byte("unrelated\n"), 0644); err != nil {
		t.Fatalf("write unrelated untracked file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 7, Title: "diff unrelated untracked"},
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if checked {
		t.Fatalf("unrelated untracked file should not satisfy final diff self-check, summary=%q", summary)
	}
	if !strings.Contains(summary, "未跟踪文件") || !strings.Contains(summary, "缺少本任务改动证据") {
		t.Fatalf("unrelated untracked failure should explain missing task evidence, got %q", summary)
	}
}
func TestSubAgentDiffPathsMatchRelativeAndAbsolute(t *testing.T) {
	if !subAgentDiffPathsMatch("snake.cpp", "snake.cpp") {
		t.Fatal("exact match")
	}
	if !subAgentDiffPathsMatch(`F:/test-prog/snake.cpp`, "snake.cpp") {
		t.Fatal("absolute should match relative basename path")
	}
	if !subAgentDiffPathsMatch("./snake.cpp", "snake.cpp") {
		t.Fatal("./ prefix should match")
	}
	if !subAgentDiffPathsMatch("src/main.go/", "src/main.go") {
		t.Fatal("trailing slash should match")
	}
	if subAgentDiffPathsMatch("a/main.go", "b/main.go") {
		t.Fatal("same basename in different directories must not match")
	}
	if subAgentDiffPathsMatch("scratch.txt", "main.go") {
		t.Fatal("unrelated names")
	}
	if subAgentDiffPathsMatch("Foo.go", "foo.go") {
		t.Fatal("case-distinct relative POSIX-style paths must not merge")
	}
	if !subAgentDiffPathsMatch(`C:/Repo/Foo.go`, `c:/repo/foo.go`) {
		t.Fatal("Windows absolute paths should stay case-insensitive")
	}
	if got := preferredSubAgentDiffPath("./snake.cpp", "snake.cpp"); got != "snake.cpp" {
		t.Fatalf("preferred path = %q", got)
	}
	if got := preferredSubAgentDiffPath("./snake.cpp", "snake.cpp/"); got != "snake.cpp" {
		t.Fatalf("dirty aliases should canonicalize, got %q", got)
	}
}

func TestRememberFileLineDeltaWriteReplacesThenEditAccumulates(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.rememberFileLineDelta("snake.cpp", 213, 0, true)
	cb.rememberFileLineDelta("snake.cpp", 1, 0, false)
	got := cb.getFileLineDeltas()
	if len(got) != 1 || got[0].Insertions != 214 || got[0].Deletions != 0 {
		t.Fatalf("edit should accumulate on write, got %#v", got)
	}
	cb.rememberFileLineDelta("snake.cpp", 40, 0, true)
	got = cb.getFileLineDeltas()
	if len(got) != 1 || got[0].Insertions != 40 {
		t.Fatalf("later write should replace, got %#v", got)
	}
}

func TestRememberFileLineDeltaKeepsUnrelatedSameBasenameSeparate(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.rememberFileLineDelta("a/main.go", 3, 0, true)
	cb.rememberFileLineDelta("b/main.go", 5, 0, true)
	got := cb.getFileLineDeltas()
	if len(got) != 2 {
		t.Fatalf("unrelated same basename should stay separate, got %#v", got)
	}
}

func TestRememberFileLineDeltaMergesRelativeAndAbsolute(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.rememberFileLineDelta("snake.cpp", 213, 0, true)
	cb.rememberFileLineDelta(`F:/test-prog/snake.cpp`, 1, 0, false)
	got := cb.getFileLineDeltas()
	if len(got) != 1 || got[0].Insertions != 214 {
		t.Fatalf("relative/absolute should merge, got %#v", got)
	}
}

func TestRememberFileLineDeltaPrefersShorterRelativePath(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.rememberFileLineDelta(`F:/test-prog/snake.cpp`, 213, 0, true)
	cb.rememberFileLineDelta("snake.cpp", 1, 0, false)
	got := cb.getFileLineDeltas()
	if len(got) != 1 || got[0].Path != "snake.cpp" || got[0].Insertions != 214 {
		t.Fatalf("should keep relative key, got %#v", got)
	}
}

func TestCodingSubAgentFinalGitDiffAcceptsModifiedUntrackedFiles(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "README.md")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "snake.cpp"), []byte("int main() { return 0; }\n"), 0644); err != nil {
		t.Fatalf("write untracked existing file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 8, Title: "diff untracked modified file"},
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"snake.cpp"}, nil)
	if !checked {
		t.Fatalf("modifying an existing untracked file should satisfy final diff self-check, summary=%q", summary)
	}
	if !strings.Contains(summary, "Untracked files") || !strings.Contains(summary, "snake.cpp") {
		t.Fatalf("final diff summary should include the modified untracked file, got %q", summary)
	}
}

func TestCodingSubAgentFinalGitDiffIncludesUntrackedCreatedFiles(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "README.md")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "new_feature.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write untracked file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 6, Title: "diff untracked new file"},
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"new_feature.go"}, []string{"new_feature.go"})
	if !checked {
		t.Fatalf("untracked created file should satisfy final diff self-check, summary=%q", summary)
	}
	if !strings.Contains(summary, "Untracked files") || !strings.Contains(summary, "new_feature.go") {
		t.Fatalf("final diff summary should include untracked file evidence, got %q", summary)
	}
}
func TestCodingSubAgentFinalGitDiffAcceptsQuotedUntrackedNonASCIIFile(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	runGitForTest(t, "", "init", repo)
	runGitForTest(t, repo, "config", "core.quotepath", "true")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "README.md")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "commit", "-m", "init")
	const name = "新增文件.go"
	if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write untracked non-ASCII file: %v", err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: repo},
		task:     &TaskItem{Index: 9, Title: "diff untracked non-ASCII file"},
	}
	checked, summary := cb.ensureFinalGitDiff([]string{name}, []string{name})
	if !checked {
		t.Fatalf("a newly created non-ASCII file must satisfy the final diff self-check even though git ls-files quotes it, summary=%q", summary)
	}
	files := untrackedSubAgentDiffFiles(summary)
	if len(files) != 1 || files[0] != name {
		t.Fatalf("quoted untracked path must be decoded to %q, got %#v", name, files)
	}
	withMarker := "Untracked files:\n- plain.txt\n[(untracked list truncated)]"
	if got := untrackedSubAgentDiffFiles(withMarker); len(got) != 1 || got[0] != "plain.txt" {
		t.Fatalf("truncation marker is not a file, got %#v", got)
	}
}

func TestCodingSubAgentGitDiffSupportsGitFileWorktree(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	worktree := filepath.Join(root, "worktree")
	runGitForTest(t, "", "init", repo)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatalf("write repo file: %v", err)
	}
	runGitForTest(t, repo, "add", "main.go")
	runGitForTest(t, repo, "-c", "user.email=a@b.test", "-c", "user.name=test", "commit", "-m", "init")
	runGitForTest(t, repo, "worktree", "add", worktree, "-b", "subagent-test-worktree")
	if err := os.WriteFile(filepath.Join(worktree, "main.go"), []byte("package main\n\nfunc changed() {}\n"), 0644); err != nil {
		t.Fatalf("write worktree file: %v", err)
	}
	if info, err := os.Stat(filepath.Join(worktree, ".git")); err != nil || info.IsDir() {
		t.Fatalf("worktree .git should be a file, info=%v err=%v", info, err)
	}

	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: worktree},
		task:     &TaskItem{Index: 4, Title: "diff git file worktree"},
	}
	result := cb.executeToolWithOutcome("git_diff", `{}`)
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("git_diff worktree outcome = %q, result=%s", result.Outcome, result.Text)
	}
	if !strings.Contains(result.Text, "func changed") {
		t.Fatalf("git_diff worktree should include local changes, got %q", result.Text)
	}
}

func runGitForTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(gitForTest(t), args...)
	if dir != "" {
		cmd.Dir = dir
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(output))
	}
}

func gitForTest(t *testing.T) string {
	t.Helper()
	if path, err := exec.LookPath("git"); err == nil {
		return path
	}
	if runtime.GOOS == "windows" {
		for _, path := range []string{
			`C:\Program Files\Git\cmd\git.exe`,
			`C:\Program Files\Git\bin\git.exe`,
			`C:\Program Files (x86)\Git\cmd\git.exe`,
			`C:\Program Files (x86)\Git\bin\git.exe`,
		} {
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
	}
	t.Fatalf("git executable not found in PATH")
	return ""
}

func TestCodingSubAgentFinalGitDiffFailureDoesNotMarkChecked(t *testing.T) {
	missingProject := filepath.Join(t.TempDir(), "missing-project")
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{handler: &IMMessageHandler{}, projectPath: missingProject},
		task:     &TaskItem{Index: 2, Title: "diff outside repo"},
	}
	checked, summary := cb.ensureFinalGitDiff([]string{"main.go"}, nil)
	if checked {
		t.Fatalf("git diff failure should not mark diff checked; summary=%q", summary)
	}
	if strings.TrimSpace(summary) == "" {
		t.Fatal("git diff failure should return diagnostic summary")
	}
	if cb.gitDiffChecked {
		t.Fatal("gitDiffChecked should remain false after failed final diff")
	}
}

func TestProbeCodingWorkspaceEmptyIsHostAuthoritative(t *testing.T) {
	dir := t.TempDir()
	probe := probeCodingWorkspace(dir)
	if !strings.Contains(probe, "\u9876\u5c42: \u7a7a") {
		t.Fatalf("empty workspace must be an explicit host ReadDir conclusion: %q", probe)
	}
	if !hostWorkspaceInventoryEvidence(dir) {
		t.Fatal("empty but readable work root must still produce a host inventory probe")
	}
	if summarizeSubAgentNoChangeEvidence(nil, nil, nil, nil, nil, nil) == "" {
		t.Fatal("host inventory must not waive no-change quality; agent still needs read/search/inspect evidence")
	}

	prompt := "base prompt"
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: dir}}
	appendCodingWorkspaceProbe(&prompt, cb)
	if !strings.Contains(prompt, "\u5de5\u4f5c\u533a\u6982\u89c8") || !strings.Contains(prompt, "ReadDir") {
		t.Fatalf("host probe must be injected even when fullEnv is off: %q", prompt)
	}
}

func TestInspectOnlyPythonFailureDoesNotFailExploreQuality(t *testing.T) {
	cmd := CodingSubAgentCommandResult{
		Command:   `python3 -c "import os; print(os.listdir(r'C:\\Users\\me\\prog-test'))"`,
		Succeeded: false,
		Summary:   `failed: [ERROR] Executable C:\Users\me\AppData\Local\Python\pythoncore-3.14-64\python.exe is for a different kind of processor architecture. (1 issue(s))`,
	}
	if !subAgentInspectOnlyInventoryCommand(cmd.Command) {
		t.Fatal("python listdir must classify as inventory-only")
	}
	if !subAgentCommandIsSoftInspectionProbeFailure(cmd) {
		t.Fatal("inventory-only python failure must be soft")
	}
	if failed := unresolvedFailedSubAgentCommands([]CodingSubAgentCommandResult{cmd}); len(failed) != 0 {
		t.Fatalf("inventory-only python failure must not stay unresolved, got %#v", failed)
	}
	status, summary, _ := summarizeSubAgentQuality(
		codingSubAgentQualityExplored, codingSubAgentQualityNotNeeded, true,
		nil, nil, []CodingSubAgentCommandResult{cmd}, 0, nil, nil,
	)
	if status != codingSubAgentQualityPassed {
		t.Fatalf("explore T1 must not fail quality on inspect-only python, got %s %q", status, summary)
	}

	pytestFail := CodingSubAgentCommandResult{
		Command:   "python3 -m pytest tests",
		Succeeded: false,
		Summary:   "FAILED tests/test_app.py",
	}
	if subAgentInspectOnlyInventoryCommand(pytestFail.Command) {
		t.Fatal("pytest must not classify as inventory-only")
	}
	status, summary, _ = summarizeSubAgentQuality(
		codingSubAgentQualityExplored, codingSubAgentQualityNotNeeded, true,
		nil, nil, []CodingSubAgentCommandResult{pytestFail}, 0, nil, nil,
	)
	if status == codingSubAgentQualityPassed {
		t.Fatalf("pytest failure must stay a hard quality failure, got %s %q", status, summary)
	}
}

func TestCodingLoopRequestContextDisablesTransparentCompatibilityRetries(t *testing.T) {
	ctx, finish, err := codingLoopLLMRequestContext(nil, nil, "coding-compat-retry-test", 1)
	if err != nil {
		t.Fatalf("request context: %v", err)
	}
	defer finish(nil)
	if !llm.TransparentRequestRetriesDisabled(ctx) {
		t.Fatal("Coding request context must keep compatibility retries under RunLoop ownership")
	}
}

func TestCodingLLMRetryParkReleasesForegroundSlot(t *testing.T) {
	previous := globalLLMScheduler
	scheduler := newLLMConcurrencyScheduler()
	scheduler.foregroundWork = func() int64 { return 0 }
	globalLLMScheduler = scheduler
	t.Cleanup(func() { globalLLMScheduler = previous })

	ctx, finish, err := codingLoopLLMRequestContext(context.Background(), nil, "coding-subagent", 3)
	if err != nil {
		t.Fatalf("request context: %v", err)
	}
	slot := codingLLMLeaseSlotFrom(ctx)
	if slot == nil {
		t.Fatal("coding request context must carry its scheduler lease")
	}
	slot.mu.Lock()
	held := slot.lease != nil
	slot.mu.Unlock()
	if !held {
		t.Fatal("lease must be held while the model request can run")
	}

	bgCtx, bgCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	_, bgErr := scheduler.Acquire(bgCtx, llm.RequestTrace{Caller: "memory-maintenance", OwnerID: "owner"})
	bgCancel()
	if !errors.Is(bgErr, context.DeadlineExceeded) {
		t.Fatalf("background acquire while coding holds the slot: %v", bgErr)
	}

	slot.drop()
	bgCtx, bgCancel = context.WithTimeout(context.Background(), time.Second)
	bgLease, bgErr := scheduler.Acquire(bgCtx, llm.RequestTrace{Caller: "memory-maintenance", OwnerID: "owner"})
	bgCancel()
	if bgErr != nil {
		t.Fatalf("background acquire after parking the coding slot: %v", bgErr)
	}
	bgLease.Release()

	if err := slot.resume(ctx); err != nil {
		t.Fatalf("resume: %v", err)
	}
	slot.mu.Lock()
	held = slot.lease != nil
	slot.mu.Unlock()
	if !held {
		t.Fatal("resume must take the foreground slot back before the next send")
	}
	finish(nil)
	slot.mu.Lock()
	held = slot.lease != nil
	slot.mu.Unlock()
	if held {
		t.Fatal("finishing the round must release the resumed lease")
	}
}

func TestRemoteDiffStatFromCommandResult(t *testing.T) {
	added, removed, ok := remoteDiffStatFromCommandResult("OK created=false\nDIFF added=12 removed=3\n")
	if !ok || added != 12 || removed != 3 {
		t.Fatalf("remote diff stat parse = %d/%d/%v", added, removed, ok)
	}
	if _, _, ok := remoteDiffStatFromCommandResult("OK created=false\n"); ok {
		t.Fatal("missing DIFF line must not invent counts")
	}
}

func TestRememberFileLineDeltaDisplaysAbsolutePathProjectRelative(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root}}
	cb.rememberFileLineDelta(path, 0, 0, false, false)
	stats := cb.getFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("stats=%v", stats)
	}
	if stats[0].Path != "demo.txt" {
		t.Fatalf("absolute evidence path should render project-relative, got %q", stats[0].Path)
	}
}

func TestCodingSoleOperationExactSurvivesBaselineBudgetUntilSecondMutation(t *testing.T) {
	oldBudget := codingMaxTrackedBaselineBytes
	codingMaxTrackedBaselineBytes = 0
	defer func() { codingMaxTrackedBaselineBytes = oldBudget }()

	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root, onProgress: func(string) {}}}
	emitWrite := func(added, removed int) {
		t.Helper()
		cb.emitToolFinishedEventWithExecutionResult("write_file", `{}`, codingToolExecutionResult{
			Text:                     "wrote",
			Outcome:                  codingToolOutcomeSuccess,
			HasFileLineDeltaBaseline: true,
			FileLineDeltaPath:        path,
			FileLineDeltaBaseline:    "before\n",
			HasFileLineDelta:         true,
			FileLineDeltaAdded:       added,
			FileLineDeltaRemoved:     removed,
		}, time.Millisecond)
	}

	cb.trackFile(path)
	emitWrite(2, 1)
	stats := cb.getFileLineDeltas()
	if len(stats) != 1 || !stats[0].HasCounts || stats[0].Insertions != 2 || stats[0].Deletions != 1 {
		t.Fatalf("sole operation diff should remain exact when only the baseline budget is exhausted: %+v", stats)
	}

	cb.trackFile(path)
	stats = cb.getFileLineDeltas()
	if len(stats) != 1 || stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("second mutation without a baseline must downgrade exact operation evidence: %+v", stats)
	}
	emitWrite(1, 0)
	stats = cb.getFileLineDeltas()
	if len(stats) != 1 || stats[0].HasCounts {
		t.Fatalf("later intermediate-byte operation diff must not restore precision: %+v", stats)
	}
}

func TestCodingRejectedLateBaselineLeavesUnknownLineEvidence(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root, onProgress: func(string) {}}}
	cb.trackFile(path)
	cb.trackFile(path)
	cb.emitToolFinishedEventWithExecutionResult("write_file", `{}`, codingToolExecutionResult{
		Text:                     "wrote",
		Outcome:                  codingToolOutcomeSuccess,
		HasFileLineDeltaBaseline: true,
		FileLineDeltaPath:        path,
		FileLineDeltaBaseline:    "intermediate\n",
		FileLineDeltaAdded:       1,
		HasFileLineDelta:         true,
	}, time.Millisecond)
	stats := cb.getFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("rejected late baseline must leave unknown evidence, got %+v", stats)
	}
	if stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("rejected late baseline must not keep operation precision: %+v", stats[0])
	}
}

func TestCodingZeroUnknownLineDeltaIsRetained(t *testing.T) {
	cb := &codingSubAgentCallbacks{}
	cb.rememberFileLineDelta("demo.go", 0, 0, false, false)
	stats := cb.getFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("zero unknown line evidence must be retained, got %+v", stats)
	}
	if stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("zero unknown line evidence mutated: %+v", stats[0])
	}
}

func TestRemoteZeroUnknownLineDeltaIsRetained(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.rememberRemoteFileLineDelta("/repo/demo.go", 0, 0, false, false)
	stats := cb.getRemoteFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("zero unknown remote line evidence must be retained, got %+v", stats)
	}
	if stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("zero unknown remote line evidence mutated: %+v", stats[0])
	}
}

func TestRemoteRepeatedLineDeltasWithoutBaselineBecomeUnknown(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/big.go", false)
	cb.rememberRemoteToolFileLineDeltas("ssh_write_file", []CodingAgentFileChange{{Path: "/repo/big.go", Added: 20, Removed: 4, HasCounts: true}})
	cb.trackRemoteFileChanged("/repo/big.go", false)
	cb.rememberRemoteToolFileLineDeltas("ssh_edit_file", []CodingAgentFileChange{{Path: "/repo/big.go", Added: 2, Removed: 1, HasCounts: true}})
	stats := cb.getRemoteFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("remote line stats=%v", stats)
	}
	if stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("repeated remote mutations without a baseline must not keep stale exact counts: %+v", stats[0])
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/big.go", false)
	cb.trackRemoteFileChanged("/repo/big.go", false)
	cb.rememberRemoteToolFileLineDeltas("ssh_write_file", []CodingAgentFileChange{{Path: "/repo/big.go", Added: 20, Removed: 4, HasCounts: true}})
	stats = cb.getRemoteFileLineDeltas()
	if len(stats) != 1 || stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("a later operation diff must become explicit unknown evidence after an uncounted earlier mutation: %+v", stats)
	}
}

func TestRemoteSecondMutationCreatesUnknownEvidenceWithoutOperationDiff(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/big.bin", false)
	cb.trackRemoteFileChanged("/repo/big.bin", false)
	stats := cb.getRemoteFileLineDeltas()
	if len(stats) != 1 || stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("second mutation without operation diff evidence must retain explicit unknown evidence: %+v", stats)
	}
}

func TestCodingSecondMutationCreatesUnknownEvidenceWithoutOperationDiff(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "big.bin")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root, onProgress: func(string) {}}}
	cb.trackFile(path)
	cb.trackFile(path)
	stats := cb.getFileLineDeltas()
	if len(stats) != 1 || stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("second mutation without operation diff evidence must retain explicit unknown evidence: %+v", stats)
	}
}

func TestRemoteLateBaselineAfterEarlierMutationIsRejected(t *testing.T) {
	cb := &remoteCodingCallbacks{}
	cb.rememberRemoteFileLineBaseline("/repo/demo.go", "start\n")
	if !cb.hasRemoteFileLineBaseline("/repo/demo.go") {
		t.Fatal("first mutation baseline should be retained")
	}

	cb = &remoteCodingCallbacks{}
	cb.trackRemoteFileChanged("/repo/demo.go", false)
	cb.rememberRemoteFileLineBaseline("/repo/demo.go", "intermediate\n")
	if cb.hasRemoteFileLineBaseline("/repo/demo.go") {
		t.Fatal("baseline captured after an earlier mutation starts from intermediate bytes and must be rejected")
	}
}

func TestRemoteFileExistenceProbeDoesNotEchoMarkersAndKeepsBrokenSymlinks(t *testing.T) {
	cmd := remoteFileExistenceProbeCommand("/repo/a file")
	if !strings.Contains(cmd, "[ -L ") {
		t.Fatalf("probe must treat a broken symlink as an existing directory entry: %s", cmd)
	}
	for _, marker := range []string{"__MACLAW_EXISTS__", "__MACLAW_MISSING__"} {
		if strings.Contains(cmd, marker) {
			t.Fatalf("probe command must not echo result marker %s through PTY transcription: %s", marker, cmd)
		}
	}
}

func TestRemoteWriteFilePythonDiffMatchesGitNumstatEdgeCases(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python unavailable")
	}
	for _, tc := range []struct {
		name       string
		initial    []byte
		content    string
		added      int
		removed    int
		wantCounts bool
	}{
		{name: "empty to one line", initial: []byte(""), content: "x", added: 1, removed: 0, wantCounts: true},
		{name: "one line to empty", initial: []byte("x"), content: "", added: 0, removed: 1, wantCounts: true},
		{name: "add trailing newline", initial: []byte("x"), content: "x\n", added: 1, removed: 1, wantCounts: true},
		{name: "remove trailing newline", initial: []byte("x\n"), content: "x", added: 1, removed: 1, wantCounts: true},
		{name: "append blank line", initial: []byte("x\n"), content: "x\n\n", added: 1, removed: 0, wantCounts: true},
		{name: "binary before image", initial: []byte{0xff, 0xfe, 0xfd}, content: "x\n", wantCounts: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "demo.txt")
			if err := os.WriteFile(path, tc.initial, 0o644); err != nil {
				t.Fatal(err)
			}
			script := decodeRemotePythonCommandForTest(t, remoteWriteFilePythonCommand(path, tc.content))
			out, err := exec.Command(python, "-c", script).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "OK created=false") {
				t.Fatalf("python write err=%v out=%s", err, out)
			}
			added, removed, ok := remoteDiffStatFromCommandResult(string(out))
			if ok != tc.wantCounts {
				t.Fatalf("diff presence=%v want %v, out=%s", ok, tc.wantCounts, out)
			}
			if tc.wantCounts && (added != tc.added || removed != tc.removed) {
				t.Fatalf("diff=+%d -%d, want +%d -%d, out=%s", added, removed, tc.added, tc.removed, out)
			}
		})
	}
}

func TestRemoteWriteFilePythonCommandCollectsExactLineDiff(t *testing.T) {
	cmd := remoteWriteFilePythonCommand("/tmp/a.txt", "one\ntwo\n")
	script := decodeRemotePythonCommandForTest(t, cmd)
	for _, want := range []string{"difflib", "before = p.read_bytes()", "raw.decode('utf-8')", "chr(10)", "DIFF added=%d removed=%d"} {
		if !strings.Contains(script, want) {
			t.Fatalf("remote write command missing diff collector %q: %s", want, script)
		}
	}
	if strings.Contains(script, "splitlines(True)") {
		t.Fatalf("remote write command must use git-compatible LF line splitting: %s", script)
	}
}

func TestCodingLateBaselineAfterEarlierMutationIsRejected(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root}}
	cb.trackFile(path)
	cb.trackFile(path)
	if cb.rememberFileLineBaseline(path, "intermediate\n") {
		t.Fatal("baseline captured after an earlier mutation must not be accepted as turn-start evidence")
	}
	if stats := cb.getNetFileLineDeltas(); len(stats) != 0 {
		t.Fatalf("late baseline must not produce net stats: %+v", stats)
	}
}

func TestCodingBaselineWithoutTrackedMutationIsRejected(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root}}
	if cb.rememberFileLineBaseline(path, "before\n") {
		t.Fatal("baseline without exactly one tracked mutation must not become turn-start evidence")
	}
}

func TestCodingNetFileLineDeltasKeepUnknownWhenFinalUndiffable(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.bin")
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root}}
	cb.trackFile(path)
	if !cb.rememberFileLineBaseline(path, "text before\n") {
		t.Fatal("first mutation baseline should be retained")
	}
	if err := os.WriteFile(path, []byte{0xff, 0xfe, 0xfd}, 0o644); err != nil {
		t.Fatal(err)
	}
	stats := cb.getNetFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("final undiffable bytes must keep unknown evidence, got %+v", stats)
	}
	if stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 0 {
		t.Fatalf("final undiffable bytes must be unknown zero evidence, got %+v", stats[0])
	}
}

func TestCodingNetFileLineDeltasDeletedFileCountsRemovedLines(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	if err := os.WriteFile(path, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root}}
	cb.trackFile(path)
	if !cb.rememberFileLineBaseline(path, "a\nb\n") {
		t.Fatal("first mutation baseline should be retained")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stats := cb.getNetFileLineDeltas()
	if len(stats) != 1 || !stats[0].Deleted || !stats[0].HasCounts || stats[0].Insertions != 0 || stats[0].Deletions != 2 {
		t.Fatalf("deleted file net stat = %+v, want deleted +0 -2", stats)
	}
}

func TestCodingNetFileLineDeltasUseFirstBaselineAndFinalContent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo.txt")
	if err := os.WriteFile(path, []byte("a\nx\ny\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: root}}
	cb.trackFile(path)
	cb.rememberFileLineBaseline(path, "a\nb\n")
	cb.rememberFileLineBaseline(path, "a\nx\n")
	stats := cb.getNetFileLineDeltas()
	if len(stats) != 1 {
		t.Fatalf("net stats=%v", stats)
	}
	if !stats[0].HasCounts || stats[0].Insertions != 2 || stats[0].Deletions != 1 {
		t.Fatalf("net stats=%+v, want exact +2 -1", stats[0])
	}
}

func TestCodingOCROutputChangedIsConservative(t *testing.T) {
	before := codingFileSnapshot{Size: 3, Hash: "before"}
	if codingOCROutputChanged(before, true, before, nil) {
		t.Fatal("unchanged OCR transcript must not be audited as a write")
	}
	if !codingOCROutputChanged(before, true, codingFileSnapshot{Size: 4, Hash: "after"}, nil) {
		t.Fatal("changed OCR output must be audited")
	}
	if !codingOCROutputChanged(codingFileSnapshot{}, false, before, nil) {
		t.Fatal("newly created OCR output must be audited")
	}
	if !codingOCROutputChanged(before, true, codingFileSnapshot{}, errors.New("snapshot unavailable")) {
		t.Fatal("post-write snapshot failure must conservatively audit the successful write")
	}
}

func TestCodingOCRRecognizeResultLooksFailedTreatsPastEndAsSuccess(t *testing.T) {
	for _, text := range []string{
		"OCR 完成：已到文件末尾（共 8 页）。不要安装其他 OCR 引擎。",
		"公式识别完成：未识别出公式。",
	} {
		if codingOCRRecognizeResultLooksFailed(text) {
			t.Fatalf("successful OCR no-op/negative result was misclassified as failure: %q", text)
		}
	}
	for _, text := range []string{
		"ocr_recognize: read pdf: broken",
		"OCR model files are not present yet",
		"ocr_recognize failed: decoder error",
	} {
		if !codingOCRRecognizeResultLooksFailed(text) {
			t.Fatalf("failure prefix was misclassified as success: %q", text)
		}
	}
}

func TestCodingOCRRecognizePDFPastEndWithoutOutputIsNotAuditedAsWrite(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
		task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
	}

	result := cb.executeCodingOCRRecognizeWithRunner(map[string]interface{}{"image_path": "scan.pdf", "output_path": "scan.txt"}, func(_ *App, _ map[string]interface{}) string {
		return "OCR 完成：已到文件末尾（共 8 页）。不要安装其他 OCR 引擎。"
	})
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("past-end PDF OCR should be a successful no-op: %#v", result)
	}
	if len(cb.filesModified) != 0 || len(cb.filesCreated) != 0 {
		t.Fatalf("past-end PDF OCR without an output file was audited as a write: modified=%v created=%v", cb.filesModified, cb.filesCreated)
	}
}

func TestCodingOCRRecognizePDFWriteIsAuditedFromWriteState(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
		task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
	}

	result := cb.executeCodingOCRRecognizeWithRunner(map[string]interface{}{"image_path": "scan.pdf", "output_path": "scan.txt"}, func(_ *App, args map[string]interface{}) string {
		output, _ := args["output_path"].(string)
		if err := os.WriteFile(output, []byte("## Page 1"+string([]byte{10})+"recognized"), 0o644); err != nil {
			t.Fatal(err)
		}
		return "OCR 完成（本机 PP-OCRv6）：已写入 " + output + "，本批识别 1 页。"
	})
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("PDF OCR write was not propagated: %#v", result)
	}
	wantPath := cb.displayProjectPath(filepath.Join(project, "scan.txt"))
	if len(cb.filesCreated) != 1 || !cb.filesCreated[wantPath] {
		t.Fatalf("PDF OCR write was not audited as created file %q: modified=%v created=%v", wantPath, cb.filesModified, cb.filesCreated)
	}
	if cb.filesRead[canonicalCodingPath(filepath.Join(project, "scan.txt"))] {
		t.Fatal("writing an OCR transcript must not count as reading its contents")
	}
}

func TestOCRExistingPDFTranscriptProbeIsBounded(t *testing.T) {
	dir := t.TempDir()
	newline := string([]byte{10})
	transcript := filepath.Join(dir, "transcript.txt")
	if err := os.WriteFile(transcript, []byte("## Page 1"+newline+strings.Repeat("body ", 20000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !ocrExistingPDFTranscript(transcript) {
		t.Fatal("a transcript header at the start of even a large file must be recognized")
	}
	lateHeader := filepath.Join(dir, "late.txt")
	if err := os.WriteFile(lateHeader, []byte(strings.Repeat("x", 70*1024)+newline+"## Page 1"+newline+"body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ocrExistingPDFTranscript(lateHeader) {
		t.Fatal("probe must stay bounded instead of scanning an arbitrary large output file")
	}
	prefixedHeader := filepath.Join(dir, "prefixed.txt")
	if err := os.WriteFile(prefixedHeader, []byte("user notes"+newline+"## Page 1"+newline+"body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ocrExistingPDFTranscript(prefixedHeader) {
		t.Fatal("a note that merely contains a page header must not use the transcript overwrite exemption")
	}
}

func TestCodingOCRRecognizeTracksReturnedTextAsExploration(t *testing.T) {
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
		task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
	}

	result := cb.executeCodingOCRRecognizeWithRunner(map[string]interface{}{"image_path": "shot.png"}, func(_ *App, args map[string]interface{}) string {
		if got, want := args["image_path"], filepath.Join(project, "shot.png"); got != want {
			t.Fatalf("runner image_path=%v, want %v", got, want)
		}
		return "recognized screenshot text"
	})
	if result.Outcome != codingToolOutcomeSuccess {
		t.Fatalf("OCR success was not propagated: %#v", result)
	}
	searches := cb.getSearchesRun()
	if len(searches) != 1 || searches[0].Tool != "ocr_recognize" {
		t.Fatalf("OCR text was not audited as exploration evidence: %#v", searches)
	}
	if want := cb.displayProjectPath(filepath.Join(project, "shot.png")); searches[0].Path != want {
		t.Fatalf("OCR evidence path=%q, want %q", searches[0].Path, want)
	}
	if !subAgentSearchProvidesExplorationEvidence(searches[0]) {
		t.Fatalf("returned OCR text should count as exploration evidence: %#v", searches[0])
	}
}

func TestCodingOCRRecognizeBindsRelativeImagePathInsideProject(t *testing.T) {
	withOCRTestHome(t)
	withOCRTestModelsDir(t)
	isolateSharedOCRProvider(t)
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	result := cb.executeToolWithOutcome("ocr_recognize", `{"path":"missing.png","start_page":1}`)
	if result.Outcome != codingToolOutcomeFailed {
		t.Fatalf("missing in-project image outcome=%v text=%q", result.Outcome, result.Text)
	}
	want := filepath.Join(project, "missing.png")
	if !strings.Contains(result.Text, want) {
		t.Fatalf("OCR did not read the project-bound image path %q: %q", want, result.Text)
	}
}

func TestCodingOCRRecognizeRejectsImageOutsideProject(t *testing.T) {
	project := t.TempDir()
	outside := filepath.Join(t.TempDir(), "missing.png")
	payload, err := json.Marshal(map[string]interface{}{"image_path": outside})
	if err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project}}

	result := cb.executeToolWithOutcome("ocr_recognize", string(payload))
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "拒绝访问项目目录外的路径") {
		t.Fatalf("outside image was not scope-blocked: %#v", result)
	}
	if len(cb.guardrails) != 1 || cb.guardrails[0].Path != cb.displayProjectPath(outside) {
		t.Fatalf("image scope guardrail should name the image path, got %#v", cb.guardrails)
	}
}

func TestCodingOCRRecognizeOutputPathRejectedForReadOnlySurfaces(t *testing.T) {
	project := t.TempDir()
	for _, tc := range []struct {
		name     string
		cb       *codingSubAgentCallbacks
		wantText string
	}{
		{
			name: "uncorrelated compatibility surface",
			cb: &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project},
				task: &TaskItem{Title: "implement", RequestKind: codingRequestImplementation}},
			wantText: "临时只读兼容面",
		},
		{
			name: "inquiry",
			cb: &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
				task: &TaskItem{Title: "inspect", RequestKind: codingRequestInquiry}},
			wantText: "当前只读/运行回合",
		},
		{
			name: "operational",
			cb: &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
				task: &TaskItem{Title: "run it", RequestKind: codingRequestOperational}},
			wantText: "当前只读/运行回合",
		},
		{
			name: "explorer",
			cb: &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true, nestDepth: 1, role: codingRoleExplorer},
				task: &TaskItem{Title: "inspect"}},
			wantText: "read-only coding child",
		},
		{
			name: "reviewer",
			cb: &codingSubAgentCallbacks{subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true, nestDepth: 1, role: codingRoleReviewer},
				task: &TaskItem{Title: "review"}},
			wantText: "read-only coding child",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := tc.cb.executeToolWithOutcome("ocr_recognize", `{"image_base64":"aGVsbG8=","output_path":"ocr.txt"}`)
			if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "output_path") || !strings.Contains(result.Text, tc.wantText) {
				t.Fatalf("output_path was not rejected for %s: %#v", tc.name, result)
			}
		})
	}
}

func TestCodingOCRRecognizePDFOnReadOnlySurfaceDoesNotAskForOutputPath(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "scan.pdf"), []byte("not really a pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project},
		task:     &TaskItem{Title: "inspect", RequestKind: codingRequestInquiry},
	}

	result := cb.executeToolWithOutcome("ocr_recognize", `{"image_path":"scan.pdf"}`)
	if result.Outcome != codingToolOutcomeFailed || !strings.Contains(result.Text, "可写编码回合") || strings.Contains(result.Text, "必须传 output_path") {
		t.Fatalf("read-only PDF OCR should fail closed without telling the model to retry output_path: %#v", result)
	}
}

func TestCodingOCRRecognizeOutputPathScopeAndWritableGate(t *testing.T) {
	withOCRTestHome(t)
	withOCRTestModelsDir(t)
	isolateSharedOCRProvider(t)
	project := t.TempDir()
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
		task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
	}

	outside := filepath.Join(t.TempDir(), "ocr.txt")
	payload, err := json.Marshal(map[string]interface{}{"image_path": "input.png", "output_path": outside})
	if err != nil {
		t.Fatal(err)
	}
	result := cb.executeToolWithOutcome("ocr_recognize", string(payload))
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "拒绝访问项目目录外的路径") {
		t.Fatalf("outside output was not scope-blocked: %#v", result)
	}
	if len(cb.guardrails) != 1 || cb.guardrails[0].Path != cb.displayProjectPath(outside) {
		t.Fatalf("output scope guardrail should name the output path rather than the input image, got %#v", cb.guardrails)
	}

	result = cb.executeToolWithOutcome("ocr_recognize", `{"image_base64":"aGVsbG8=","output_path":"ocr.txt"}`)
	if result.Outcome == codingToolOutcomeBlocked || strings.Contains(result.Text, "output_path 会写入文件") {
		t.Fatalf("writable correlated turn rejected an in-project output_path: %#v", result)
	}
	if !strings.Contains(result.Text, "OCR model files") {
		t.Fatalf("writable in-project call did not reach the OCR engine boundary: %#v", result)
	}
	if _, statErr := os.Stat(filepath.Join(project, "ocr.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("failed recognition unexpectedly wrote output: stat=%v", statErr)
	}
}

func TestCodingOCRRecognizeOutputOverwriteRequiresReadEvidence(t *testing.T) {
	withOCRTestHome(t)
	withOCRTestModelsDir(t)
	isolateSharedOCRProvider(t)
	project := t.TempDir()
	output := filepath.Join(project, "ocr.txt")
	if err := os.WriteFile(output, []byte("existing user text"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
		task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
	}

	result := cb.executeToolWithOutcome("ocr_recognize", `{"image_base64":"aGVsbG8=","output_path":"ocr.txt"}`)
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "请先调用 read_file") {
		t.Fatalf("existing output overwrite did not require read evidence: %#v", result)
	}
	if len(cb.guardrails) != 1 || cb.guardrails[0].Path != cb.displayProjectPath(output) {
		t.Fatalf("output overwrite guardrail should name the output path, got %#v", cb.guardrails)
	}

	cb.trackReadFile(output)
	result = cb.executeToolWithOutcome("ocr_recognize", `{"image_base64":"aGVsbG8=","output_path":"ocr.txt"}`)
	if result.Outcome == codingToolOutcomeBlocked || !strings.Contains(result.Text, "OCR model files") {
		t.Fatalf("read existing output did not reach the OCR engine boundary: %#v", result)
	}
}

func TestCodingOCRRecognizePDFOutputOverwriteNeedsTranscriptOrReadEvidence(t *testing.T) {
	withOCRTestHome(t)
	withOCRTestModelsDir(t)
	isolateSharedOCRProvider(t)
	project := t.TempDir()
	pdfPath := filepath.Join(project, "scan.pdf")
	if err := os.WriteFile(pdfPath, []byte("not really a pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(project, "scan.txt")
	if err := os.WriteFile(output, []byte("user notes that are not an OCR transcript"), 0o644); err != nil {
		t.Fatal(err)
	}
	newCallbacks := func() *codingSubAgentCallbacks {
		return &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
			task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
		}
	}

	cb := newCallbacks()
	result := cb.executeToolWithOutcome("ocr_recognize", `{"image_path":"scan.pdf","output_path":"scan.txt"}`)
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "请先调用 read_file") {
		t.Fatalf("arbitrary existing PDF output did not require read evidence: %#v", result)
	}

	cb.trackReadFile(output)
	result = cb.executeToolWithOutcome("ocr_recognize", `{"image_path":"scan.pdf","output_path":"scan.txt"}`)
	if result.Outcome == codingToolOutcomeBlocked || !strings.Contains(result.Text, "OCR model files") {
		t.Fatalf("read existing PDF output did not reach the OCR engine boundary: %#v", result)
	}

	if err := os.WriteFile(output, []byte("## Page 1\nalready recognized text"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb = newCallbacks()
	result = cb.executeToolWithOutcome("ocr_recognize", `{"image_path":"scan.pdf","output_path":"scan.txt","start_page":2}`)
	if result.Outcome == codingToolOutcomeBlocked || !strings.Contains(result.Text, "OCR model files") {
		t.Fatalf("structured PDF transcript did not reach the OCR engine boundary: %#v", result)
	}

	result = cb.executeToolWithOutcome("ocr_recognize", `{"image_path":"scan.pdf","output_path":"scan.txt"}`)
	if result.Outcome != codingToolOutcomeSuccess || !strings.Contains(result.Text, "已有正文") {
		t.Fatalf("already-covered PDF transcript did not succeed as a no-op: %#v", result)
	}
	if len(cb.filesModified) != 0 || len(cb.filesCreated) != 0 {
		t.Fatalf("no-op OCR transcript was audited as a file write: modified=%v created=%v", cb.filesModified, cb.filesCreated)
	}
}

func TestCodingOCRRecognizeRejectsOutputPathEqualToSource(t *testing.T) {
	project := t.TempDir()
	imagePath := filepath.Join(project, "screen.png")
	if err := os.WriteFile(imagePath, []byte("not really a png"), 0o644); err != nil {
		t.Fatal(err)
	}
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: project, correlatedLocalExecution: true},
		task:     &TaskItem{Title: "implement", RequestKind: codingRequestImplementation},
	}

	result := cb.executeToolWithOutcome("ocr_recognize", `{"image_path":"screen.png","output_path":"screen.png"}`)
	if result.Outcome != codingToolOutcomeBlocked || !strings.Contains(result.Text, "不能是源文件") {
		t.Fatalf("source overwrite was not blocked: %#v", result)
	}
}
