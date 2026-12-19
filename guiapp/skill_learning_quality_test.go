package guiapp

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

func TestAutoSummaryCoverageRejection(t *testing.T) {
	cases := []struct {
		name           string
		before, after  int
		wantRejection  bool
		wantFragmentIn bool
	}{
		{name: "nothing survives", before: 4, after: 0, wantRejection: true},
		{name: "a quarter survives", before: 4, after: 1, wantRejection: true, wantFragmentIn: true},
		{name: "just under the share", before: 5, after: 2, wantRejection: true, wantFragmentIn: true},
		{name: "at the share", before: 5, after: 3},
		{name: "nothing dropped", before: 4, after: 4},
		{name: "no filter information", before: 0, after: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := autoSummaryCoverageRejection(tc.before, tc.after)
			if (got != "") != tc.wantRejection {
				t.Fatalf("rejection = %q, want rejected=%v", got, tc.wantRejection)
			}
			if tc.wantFragmentIn && !strings.Contains(got, "not the recorded procedure") {
				t.Fatalf("rejection = %q, want it to name the fragment", got)
			}
		})
	}
}

func learnedGateDraft(steps int, params []skill.SkillYAMLParam, required []string) *skill.SkillYAMLFile {
	draft := &skill.SkillYAMLFile{
		Name:         "craft_restart_nginx_check_logs",
		Description:  "restart nginx and check its logs",
		Triggers:     []string{"restart", "nginx", "check", "logs"},
		Status:       "active",
		Source:       "learned",
		Params:       params,
		RequiredArgs: required,
	}
	commands := []string{"systemctl restart nginx", "systemctl is-active nginx", "journalctl -u nginx -n 20 --no-pager"}
	for i := 0; i < steps; i++ {
		draft.Steps = append(draft.Steps, skill.SkillYAMLStep{
			Action: "bash",
			Params: map[string]interface{}{"command": commands[i%len(commands)]},
		})
	}
	return draft
}

func fullCoverageEvidence(steps int) autoSummaryDraftEvidence {
	return autoSummaryDraftEvidence{RunnerStepsBefore: steps, RunnerStepsAfter: steps}
}

// The gate judges what can be verified before publication. It used to score a
// hard-coded simulated success, so every draft that reached it was approved.
func TestAssessLearnedSkillDraft(t *testing.T) {
	pathParam := []skill.SkillYAMLParam{{Name: "path_1", Type: "string", Required: true, Description: "a directory path; working_dir for bash (step 1)"}}

	t.Run("approves a complete multi-step procedure", func(t *testing.T) {
		if got := assessLearnedSkillDraft(learnedGateDraft(3, nil, nil), fullCoverageEvidence(3)); !got.Approved {
			t.Fatalf("not approved: %+v", got)
		}
	})

	t.Run("approves a multi-step procedure with one input", func(t *testing.T) {
		draft := learnedGateDraft(2, pathParam, []string{"path_1"})
		draft.Steps[0].Params["working_dir"] = "{{path_1}}"
		if got := assessLearnedSkillDraft(draft, fullCoverageEvidence(2)); !got.Approved {
			t.Fatalf("not approved: %+v", got)
		}
	})

	t.Run("rejects one command dressed as a skill", func(t *testing.T) {
		got := assessLearnedSkillDraft(learnedGateDraft(1, nil, nil), fullCoverageEvidence(1))
		if got.Approved || !containsReason(got.Reasons, "below the approval threshold") {
			t.Fatalf("one-step verdict = %+v, want a refusal on the score", got)
		}
	})

	t.Run("rejects a description that is only redaction marks", func(t *testing.T) {
		draft := learnedGateDraft(3, nil, nil)
		draft.Description = "<文档> <链接>"
		got := assessLearnedSkillDraft(draft, fullCoverageEvidence(3))
		if got.Approved || !containsReason(got.Reasons, "too little") {
			t.Fatalf("empty description verdict = %+v", got)
		}
	})

	t.Run("rejects a placeholder no step declared", func(t *testing.T) {
		draft := learnedGateDraft(3, nil, nil)
		draft.Steps[1].Params["command"] = "cat {{path_1}}"
		got := assessLearnedSkillDraft(draft, fullCoverageEvidence(3))
		if got.Approved || !containsReason(got.Reasons, "{{path_1}} is not declared") {
			t.Fatalf("undeclared placeholder verdict = %+v", got)
		}
	})

	t.Run("rejects a required argument without a description", func(t *testing.T) {
		draft := learnedGateDraft(2, []skill.SkillYAMLParam{{Name: "path_1", Required: true}}, []string{"path_1"})
		draft.Steps[0].Params["working_dir"] = "{{path_1}}"
		got := assessLearnedSkillDraft(draft, fullCoverageEvidence(2))
		if got.Approved || !containsReason(got.Reasons, `"path_1" has no description`) {
			t.Fatalf("undescribed argument verdict = %+v", got)
		}
	})

	t.Run("rejects a step that embeds a whole document", func(t *testing.T) {
		draft := learnedGateDraft(3, nil, nil)
		draft.Steps[0].Params["command"] = "cat > report.md <<'EOF'\n" + strings.Repeat("正文内容。", 300) + "\nEOF"
		got := assessLearnedSkillDraft(draft, fullCoverageEvidence(3))
		if got.Approved || !containsReason(got.Reasons, "-byte literal") {
			t.Fatalf("oversized literal verdict = %+v", got)
		}
	})

	t.Run("an incomplete procedure with an input is not approved", func(t *testing.T) {
		// Five of five steps survive the count but the caller saw nine before
		// the runner filter: the procedure is incomplete and has an input.
		draft := learnedGateDraft(5, pathParam, []string{"path_1"})
		draft.Steps[0].Params["working_dir"] = "{{path_1}}"
		if got := assessLearnedSkillDraft(draft, autoSummaryDraftEvidence{RunnerStepsBefore: 9, RunnerStepsAfter: 5}); got.Approved {
			t.Fatalf("incomplete parameterized draft approved: %+v", got)
		}
	})
}

// The description check counts content and consults no word list: a list of
// "generic" words is tied to one language and fails on the next.
func TestLearnedSkillTextHasContent(t *testing.T) {
	for text, want := range map[string]bool{
		"the file":   true,
		"列出指定目录里的文件": true,
		"pdf 报告":     true,
		"<文档> <链接>":  false,
		"…":          false,
		"":           false,
		"a b":        false,
	} {
		if got := learnedSkillTextHasContent(text); got != want {
			t.Errorf("learnedSkillTextHasContent(%q) = %v, want %v", text, got, want)
		}
	}
}

func containsReason(reasons []string, fragment string) bool {
	for _, reason := range reasons {
		if strings.Contains(reason, fragment) {
			return true
		}
	}
	return false
}

// The explicit gate path applies the same verdict, before anything is written.
func TestRunQualityGateAppliesTheLearnedDraftVerdict(t *testing.T) {
	baseDir := t.TempDir()
	t.Setenv("HOME", baseDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", baseDir)
	}
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(filepath.Join(baseDir, ".maclaw"))
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })

	thin := learnedGateDraft(1, nil, nil)
	thin.Name = "thin_learned_" + testNameStamp()
	thin.Check = "printf ok"
	if _, err := RunQualityGate(thin, nil); err == nil || !strings.Contains(err.Error(), "below the approval threshold") {
		t.Fatalf("RunQualityGate(thin) error = %v, want the gate's refusal", err)
	}
	assertNoSkillDirectory(t, thin.Name)

	complete := learnedGateDraft(3, nil, nil)
	complete.Name = "complete_learned_" + testNameStamp()
	result, err := RunQualityGate(complete, nil)
	if err != nil {
		t.Fatalf("RunQualityGate(complete) error = %v", err)
	}
	if result.Status != string(skillQualityGateStatusApproved) || result.Evidence != qualityGateEvidenceTrajectory {
		t.Fatalf("gate result = %+v, want an approved verdict resting on the trajectory", result)
	}
	t.Cleanup(func() { _ = os.RemoveAll(result.SkillDir) })
}

func testNameStamp() string {
	return strconv.FormatInt(time.Now().UnixNano(), 10)
}

func assertNoSkillDirectory(t *testing.T, name string) {
	t.Helper()
	root, err := skill.PrimarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, toKebabCase(name))); !os.IsNotExist(err) {
		t.Fatalf("refused draft left a directory for %s: %v", name, err)
	}
}

// autoSummaryProcedureSession is a successful three-step session that uses two
// tool kinds, so it passes the complexity test.
func autoSummaryProcedureSession(id, task string) *TrajectorySession {
	type step struct{ tool, args string }
	steps := []step{
		{"bash", `{"command":"systemctl restart nginx"}`},
		{"ssh_bash", `{"command":"systemctl is-active nginx"}`},
		{"bash", `{"command":"journalctl -u nginx -n 20 --no-pager"}`},
	}
	session := &TrajectorySession{SessionID: id}
	session.Entries = append(session.Entries, TrajectoryEntry{Role: "user", Content: task})
	for i, s := range steps {
		callID := "proc-" + id + "-" + strconv.Itoa(i)
		session.Entries = append(session.Entries,
			TrajectoryEntry{Role: "assistant", ToolCalls: makeToolCallsWithID(callID, s.tool, s.args)},
			TrajectoryEntry{Role: "tool_result", ToolCallID: callID, Content: "ok", ToolOutcome: "succeeded"},
		)
	}
	return session
}

// The session did its work with host tools the runner cannot replay. The one
// command that survives is a fragment of the task, not the task.
func TestSkillAutoSummaryPipelineRejectsAFragmentOfTheProcedure(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	session := &TrajectorySession{SessionID: "fragment", Entries: []TrajectoryEntry{
		{Role: "user", Content: "北京天气，生成pdf"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("f1", "bash", `{"command":"date"}`)},
		{Role: "tool_result", ToolCallID: "f1", Content: "ok", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("f2", "web_search", `{"query":"北京天气"}`)},
		{Role: "tool_result", ToolCallID: "f2", Content: "sunny", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("f3", "web_fetch", `{"url":"https://example.com/w"}`)},
		{Role: "tool_result", ToolCallID: "f3", Content: "page", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("f4", "generate_pdf", `{"content":"report"}`)},
		{Role: "tool_result", ToolCallID: "f4", Content: "done", ToolOutcome: "succeeded"},
	}}
	NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).RunPipeline(session)

	if loaded := app.skillExecutor.loadSkills(); len(loaded) != 0 {
		t.Fatalf("a fragment of the procedure was published: %#v", loaded)
	}
	root, err := app.primarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err == nil && len(entries) != 0 {
		t.Fatalf("the refused fragment created durable entries: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read primary skills root: %v", err)
	}
}

// A parameter says what to supply and where it goes, so a later caller knows
// what to pass. The recorded value itself is never repeated.
func TestLearnedOperandParamDescriptionNamesWhereTheOperandWasUsed(t *testing.T) {
	steps := []skill.SkillYAMLStep{
		{Action: "bash", Params: map[string]interface{}{
			"command":     `Get-ChildItem C:\Users\ma139\.maclaw -Filter *.log`,
			"working_dir": `C:\Users\ma139\.maclaw`,
		}},
		{Action: "bash", Params: map[string]interface{}{"command": `curl https://api.example.com/v1/report`}},
		{Action: "write_file", Params: map[string]interface{}{"path": `C:\out\report.pdf`, "content": "x"}},
	}
	_, params, required, err := bindLearnedSkillOperands(steps)
	if err != nil {
		t.Fatal(err)
	}
	// Placeholders are numbered by first occurrence: the command's path, the
	// report URL, then the output file path.
	if strings.Join(required, ",") != "path_1,url_1,path_2" {
		t.Fatalf("required = %v", required)
	}
	byName := map[string]string{}
	for _, param := range params {
		byName[param.Name] = param.Description
	}
	want := map[string]string{
		"path_1": "a directory path; working_dir for bash (step 1)",
		"path_2": "a path to a *.pdf file; path for write_file (step 3)",
		"url_1":  "a URL; url inside bash.command (step 2)",
	}
	for name, description := range want {
		if byName[name] != description {
			t.Errorf("%s description = %q, want %q", name, byName[name], description)
		}
	}
	for name, description := range byName {
		if strings.Contains(description, "ma139") || strings.Contains(description, "example.com") {
			t.Fatalf("%s description repeats the session's own value: %q", name, description)
		}
	}
}

func TestParseSkillBriefAcceptsFencedJSON(t *testing.T) {
	brief, ok := parseSkillBrief("```json\n{\"name\": \"list_dir_tree\", \"description\": \"列出目录\", \"params\": []}\n```")
	if !ok || brief.Name != "list_dir_tree" || brief.Description != "列出目录" {
		t.Fatalf("brief = %#v ok=%v", brief, ok)
	}
	for _, raw := range []string{"", "no json here", "{not json", "{\"name\":{}}"} {
		if _, ok := parseSkillBrief(raw); ok {
			t.Fatalf("parseSkillBrief(%q) accepted", raw)
		}
	}
}

// Every brief field is taken only when it survives the checks a hand-written
// definition must pass; the rest of the deterministic draft stays in place.
func TestApplySkillBriefTakesOnlyUsableFields(t *testing.T) {
	draft := learnedGateDraft(2,
		[]skill.SkillYAMLParam{{Name: "path_1", Type: "string", Required: true, Description: "a directory path; working_dir for bash (step 1)"}},
		[]string{"path_1"})
	draft.Steps[0].Params["working_dir"] = "{{path_1}}"
	draft.Triggers = []string{"restart", "nginx"}

	nameUsed, descriptionUsed, lifted := applySkillBrief(draft, skillBrief{
		Name:        "Restart_NGINX-Service",
		Description: "重启 nginx 服务并检查日志，详见 https://internal.example.com/run/42",
		Params: []skillBriefParam{
			{Name: "Path_1", Description: "nginx 日志所在目录"},
			{Name: "ghost", Description: "an invented placeholder"},
		},
	}, map[string]bool{"craft_restart_nginx_service": true})

	if !nameUsed || draft.Name != "craft_restart_nginx_service_2" {
		t.Fatalf("name = %q used=%v, want the brief's name with a collision suffix", draft.Name, nameUsed)
	}
	if !descriptionUsed || draft.Description != "重启 nginx 服务并检查日志，详见 <链接>\n当用户说：restart nginx and check its logs" {
		t.Fatalf("description = %q used=%v, want the brief's sentence with the URL stripped, before the request", draft.Description, descriptionUsed)
	}
	// Triggers are the user's own words from the draft: the model does not
	// write them, because a trigger forces the skill onto a matching turn.
	if strings.Join(draft.Triggers, ",") != "restart,nginx" {
		t.Fatalf("triggers were rewritten by the brief: %v", draft.Triggers)
	}
	if draft.Params[0].Description != "nginx 日志所在目录" {
		t.Fatalf("param description = %q, want the brief's", draft.Params[0].Description)
	}
	if len(lifted) != 0 || draft.Steps[0].Params["working_dir"] != "{{path_1}}" || len(draft.RequiredArgs) != 1 {
		t.Fatalf("the brief changed the procedure: lifted=%v %#v %v", lifted, draft.Steps[0].Params, draft.RequiredArgs)
	}
}

func TestApplySkillBriefKeepsTheDraftOnUnusableText(t *testing.T) {
	draft := learnedGateDraft(3, nil, nil)
	heuristicName, heuristicDescription := draft.Name, draft.Description

	nameUsed, descriptionUsed, _ := applySkillBrief(draft, skillBrief{
		Name:        "?!",
		Description: "<文档>",
		Params:      nil,
	}, nil)
	if nameUsed || descriptionUsed || draft.Name != heuristicName || draft.Description != heuristicDescription {
		t.Fatalf("an unusable brief changed the draft: name=%q description=%q", draft.Name, draft.Description)
	}
}

// The model says which MCP arguments are this session's own input. Only a
// whole string under an MCP step's arguments object is lifted, and only where
// the draft agrees on shape; every other pointer is ignored.
func TestLiftLearnedSkillInputs(t *testing.T) {
	draft := learnedGateDraft(3, nil, nil)
	draft.Steps[0] = skill.SkillYAMLStep{Action: "call_mcp_tool", Params: map[string]interface{}{
		"server_id": "docs",
		"tool_name": "search",
		"arguments": map[string]interface{}{"query": "quarterly revenue report", "limit": 5, "scope": "team"},
	}}
	lifted := liftLearnedSkillInputs(draft, []skillBriefInput{
		{Step: 1, Key: "arguments.query", Description: "the search terms"},
		{Step: 1, Key: "arguments.scope"}, // no description: the generated one is used
		{Step: 0, Key: "arguments.query"}, // no such step
		{Step: 9, Key: "arguments.query"}, // no such step
		{Step: 1, Key: "server_id"},       // not under an arguments object
		{Step: 1, Key: "arguments.limit"}, // not a string
		{Step: 2, Key: "arguments.query"}, // not an MCP step
		{Step: 1, Key: "arguments.query"}, // already a placeholder
	})

	arguments := draft.Steps[0].Params["arguments"].(map[string]interface{})
	if arguments["query"] != "{{query}}" || arguments["scope"] != "{{scope}}" || arguments["limit"] != 5 {
		t.Fatalf("arguments after lifting = %#v", arguments)
	}
	if draft.Steps[0].Params["server_id"] != "docs" || draft.Steps[0].Params["tool_name"] != "search" {
		t.Fatalf("the MCP call's routing was changed: %#v", draft.Steps[0].Params)
	}
	if strings.Join(lifted, ",") != "query,scope" || strings.Join(draft.RequiredArgs, ",") != "query,scope" {
		t.Fatalf("lifted=%v required=%v", lifted, draft.RequiredArgs)
	}
	want := map[string]string{"query": "the search terms", "scope": "scope passed to the MCP tool of step 1"}
	for _, param := range draft.Params {
		if !param.Required || param.Description != want[param.Name] {
			t.Fatalf("param = %#v, want description %q", param, want[param.Name])
		}
	}
	// The lifted contract is consistent: every placeholder is declared and used.
	if reasons := learnedSkillContractRejections(draft); len(reasons) != 0 {
		t.Fatalf("contract rejections after lifting: %v", reasons)
	}
}

// One model call names the skill and says what it is for. The naming-only
// prompt is not also sent, and with no installed skill the same-task
// question is not padded with a list.
func TestSkillAutoSummaryPipelinePublishesTheBrief(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	llm := &fakeNamingLLM{configured: true, response: `{"name":"restart_nginx_check_logs","description":"重启 nginx 服务并确认它恢复运行","params":[]}`}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).WithNamingLLM(llm)
	p.RunPipeline(autoSummaryProcedureSession("brief-session", "restart nginx and check its logs"))

	loaded := app.skillExecutor.loadSkills()
	if len(loaded) != 1 {
		t.Fatalf("installed skills=%#v, want the briefed skill", loaded)
	}
	if loaded[0].Name != "craft_restart_nginx_check_logs" {
		t.Fatalf("name = %q, want the brief's name", loaded[0].Name)
	}
	// The sentence says what the steps are for; the request stays in the
	// description as the skill's identity.
	if loaded[0].Description != "重启 nginx 服务并确认它恢复运行\n当用户说：restart nginx and check its logs" {
		t.Fatalf("description = %q, want the brief's sentence before the request", loaded[0].Description)
	}
	if task := learnedSkillStoredRequest(loaded[0].Description); task != "restart nginx and check its logs" {
		t.Fatalf("the briefed skill lost its request: task = %q", task)
	}
	if doc := skillAdmissionDocText(loaded[0].Description); doc != "restart nginx and check its logs" {
		t.Fatalf("the admission vector no longer reads the request: doc = %q", doc)
	}
	if published := skillAdmissionPublishedDescription(loaded[0].Source, loaded[0].Description); published != "重启 nginx 服务并确认它恢复运行 当用户说：restart nginx and check its logs" {
		t.Fatalf("published description = %q, want the sentence and the request on one line", published)
	}
	if !strings.Contains(llm.gotPrompt, "Task: restart nginx and check its logs") || !strings.Contains(llm.gotPrompt, "Recorded steps:") {
		t.Fatalf("the model was not shown the task and the drafted steps:\n%s", llm.gotPrompt)
	}
	if strings.Contains(llm.gotPrompt, "Tool sequence:") || strings.Contains(llm.gotPrompt, "Installed skills:") {
		t.Fatalf("the brief carried a list it did not need:\n%s", llm.gotPrompt)
	}
}

// A skill published with a brief keeps its request as the identity. A later
// session that states that request again is recognized as the same task with
// no model involved at all, and the stored triggers still name the task.
// Replacing the description with the model's sentence left every one of these
// reading a paraphrase: the very request a skill was learned from could fail
// to bring it back.
func TestABriefedSkillIsStillRecognizedByItsRequest(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	brief := `{"name":"restart_nginx_check_logs","description":"重启 nginx 服务并确认它恢复运行","params":[]}`
	withBrief := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).
		WithNamingLLM(&fakeNamingLLM{configured: true, response: brief})
	installed := learnOneProcedure(t, app, withBrief, "first-session", "restart nginx and check its logs")
	before, err := os.ReadFile(filepath.Join(installed.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if kept := learnedSkillIdentityTriggers(installed.Description, installed.Triggers); len(kept) == 0 {
		t.Fatalf("the stored triggers no longer name the task: %v", installed.Triggers)
	}

	// The same request again: no chat model, no embedding model.
	NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).
		RunPipeline(autoSummaryProcedureSession("second-session", "restart nginx and check its logs"))

	after, err := os.ReadFile(filepath.Join(installed.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the re-derivation rewrote the installed definition:\nbefore=%s\nafter=%s", before, after)
	}
	assertRederivationOnly(t, app, installed)
}

// The description layout is one line of summary, then the request after a
// marker. Only a marker at the start of a line is one, the request keeps its
// own line breaks, and a description without a marker reads as before. The
// marker is read from STORED descriptions only: a recorded user message whose
// second line happens to start with the phrase is one request and stays whole
// (it used to be cut to the text after the phrase).
func TestLearnedStoredRequestReadsTheRequestAfterASummary(t *testing.T) {
	description := joinLearnedSkillSummary("重启 nginx 并确认恢复\n第二行", "restart nginx\nand check its logs")
	if want := "重启 nginx 并确认恢复 第二行\n当用户说：restart nginx\nand check its logs"; description != want {
		t.Fatalf("description = %q, want %q", description, want)
	}
	summary, request, ok := splitLearnedSkillSummary(description)
	if !ok || summary != "重启 nginx 并确认恢复 第二行" || request != "restart nginx\nand check its logs" {
		t.Fatalf("split = %q / %q / %v", summary, request, ok)
	}
	if task := learnedSkillStoredRequest(description); task != "restart nginx\nand check its logs" {
		t.Fatalf("task = %q, want the request after the marker", task)
	}

	// A request that itself has the phrase at the start of a later line: the
	// first marker is the one this package wrote.
	if _, request, _ := splitLearnedSkillSummary(joinLearnedSkillSummary("写周报", "写周报\n当用户说：要正式")); request != "写周报\n当用户说：要正式" {
		t.Fatalf("request = %q, want it whole", request)
	}
	// Mid-line the phrase is prose, and Windows line endings do not hide it.
	if _, _, ok := splitLearnedSkillSummary("周报。当用户说：正式风格"); ok {
		t.Fatal("a mid-line phrase was read as the marker")
	}
	if summary, request, ok := splitLearnedSkillSummary("总结\r\n当用户说：发邮件"); !ok || summary != "总结" || request != "发邮件" {
		t.Fatalf("CRLF split = %q / %q / %v", summary, request, ok)
	}
	// A marker with nothing after it names no request.
	if task := learnedSkillStoredRequest("总结\n当用户说："); task != "" {
		t.Fatalf("an empty request named the task %q", task)
	}
	// No marker: the host wrapper is stripped as before, and a summary alone
	// (no request) is the whole description.
	if task := learnedSkillStoredRequest("请执行以下编码任务：fix the bug"); task != "fix the bug" {
		t.Fatalf("legacy task = %q", task)
	}
	if got := joinLearnedSkillSummary("只有总结", ""); got != "只有总结" {
		t.Fatalf("summary alone = %q", got)
	}

	// A recorded message is never cut at the phrase. Only a stored
	// description is read through the marker.
	const message = "写一个客服机器人：\n当用户说：转人工 时就转给人工"
	if task := learnedSkillTaskFromHostPrompt(message); task != message {
		t.Fatalf("a user message was cut at the phrase: %q", task)
	}
	if task := learnedSkillStoredRequest(message); task != "转人工 时就转给人工" {
		t.Fatalf("a stored description was not read through the marker: %q", task)
	}
	// A recorded message wrapped by the host keeps its whole task as well.
	wrapped := "请执行以下编码任务：" + message + "\n\n**before editing**:\n先看代码"
	if task := learnedSkillTaskFromHostPrompt(wrapped); task != message {
		t.Fatalf("a wrapped user message was cut at the phrase: %q", task)
	}
}

// End to end: a session whose request has a second line starting with the
// phrase learns a skill whose request is the whole message.
func TestSkillAutoSummaryPipelineKeepsARequestWithTheMarkerPhrase(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	brief := `{"name":"service_bot_script","description":"写一个转人工的客服机器人脚本","params":[]}`
	p = NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).
		WithNamingLLM(&fakeNamingLLM{configured: true, response: brief})
	installed := learnOneProcedure(t, app, p, "marker-session", "写一个客服机器人：\n当用户说：转人工 时就转给人工")

	if request := learnedSkillStoredRequest(installed.Description); request != "写一个客服机器人： 当用户说：转人工 时就转给人工" {
		t.Fatalf("request = %q, want the whole message on one line", request)
	}
	if strings.Count(installed.Description, learnedSkillRequestMarker) != 2 {
		t.Fatalf("description = %q, want the summary marker and the phrase that is part of the request", installed.Description)
	}
}

// The published tool text carries the sentence and the request on one line,
// while only the request is embedded, so the measured vector space does not
// move. The description limit is honored with the request kept whole.
func TestSummarizedSkillPublishesBothAndEmbedsTheRequest(t *testing.T) {
	description := joinLearnedSkillSummary("重启 nginx 并确认它恢复运行", "restart nginx and check its logs")
	if published := skillAdmissionPublishedDescription("learned", description); published != "重启 nginx 并确认它恢复运行 当用户说：restart nginx and check its logs" {
		t.Fatalf("published = %q", published)
	}
	if doc := skillAdmissionDocText(description); doc != "restart nginx and check its logs" {
		t.Fatalf("doc = %q, want the request alone", doc)
	}
	// A market skill is published and embedded as stored: the phrase mid-line
	// is prose, and only a learned skill is ever cut.
	market := "按城市查询历史天气。当用户说：去年今天北京多少度"
	if skillAdmissionPublishedDescription("hub", market) != market || skillAdmissionDocText(market) != market {
		t.Fatalf("market description = %q was rewritten", market)
	}

	// The request yields no room: it is published alone.
	longRequest := strings.Repeat("r", maxSkillDescriptionBytes-16)
	if got := joinLearnedSkillSummary("总结", longRequest); got != longRequest {
		t.Fatalf("a request with no room beside it still got a summary: %d bytes", len(got))
	}
	// A long sentence is cut to the room left beside the request.
	got := joinLearnedSkillSummary(strings.Repeat("总", 160), strings.Repeat("r", 400))
	if len(got) > maxSkillDescriptionBytes {
		t.Fatalf("description is %d bytes, over the limit", len(got))
	}
	if !strings.HasSuffix(got, "\n"+learnedSkillRequestMarker+strings.Repeat("r", 400)) {
		t.Fatalf("the request was not kept whole:\n%q", got)
	}
}

// The gate runs before the model call. Everything it judges but the
// description is out of the brief's reach, so such a draft is refused there
// and spends no model call; a draft refused only for its description still
// gets one, because the brief supplies it.
func TestRefuseLearnedSkillDraftBeforeBrief(t *testing.T) {
	descriptionless := learnedGateDraft(3, nil, nil)
	descriptionless.Description = " "
	if _, refused := refuseLearnedSkillDraftBeforeBrief(descriptionless, fullCoverageEvidence(3)); refused {
		t.Fatal("a draft the brief can describe was refused before the brief")
	}
	if assessLearnedSkillDraft(descriptionless, fullCoverageEvidence(3)).Approved {
		t.Fatal("the final gate published a skill that names no task")
	}

	oneStep := learnedGateDraft(1, nil, nil)
	assessment, refused := refuseLearnedSkillDraftBeforeBrief(oneStep, fullCoverageEvidence(1))
	if !refused || !containsReason(assessment.Reasons, "quality score 1 is below the approval threshold") {
		t.Fatalf("a single command was not refused before the brief: %#v", assessment)
	}
	// Two steps with one dropped and an argument to fill: neither complete
	// nor self-contained, and no sentence can change that.
	partial := learnedGateDraft(2,
		[]skill.SkillYAMLParam{{Name: "url_1", Type: "string", Required: true, Description: "a URL; url inside bash.command (step 1)"}},
		[]string{"url_1"})
	partial.Steps[0].Params["command"] = "curl {{url_1}}"
	if assessment, refused := refuseLearnedSkillDraftBeforeBrief(partial, autoSummaryDraftEvidence{RunnerStepsBefore: 3, RunnerStepsAfter: 2}); !refused {
		t.Fatalf("an incomplete procedure with an argument passed the pre-brief gate: %#v", assessment)
	}
	broken := learnedGateDraft(3, nil, []string{"ghost"})
	if _, refused := refuseLearnedSkillDraftBeforeBrief(broken, fullCoverageEvidence(3)); !refused {
		t.Fatal("a broken placeholder contract passed the pre-brief gate")
	}
}

// End to end: a session whose surviving steps are neither the whole procedure
// nor self-contained is refused before the brief, and the model is never
// asked.
func TestSkillAutoSummaryPipelineSpendsNoModelCallOnADoomedDraft(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	session := &TrajectorySession{SessionID: "doomed", Entries: []TrajectoryEntry{
		{Role: "user", Content: "check the service status and look up its error code"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("d1", "bash", `{"command":"curl -s https://example.com/status"}`)},
		{Role: "tool_result", ToolCallID: "d1", Content: "ok", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("d2", "ssh_bash", `{"command":"systemctl is-active nginx"}`)},
		{Role: "tool_result", ToolCallID: "d2", Content: "active", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("d3", "web_search", `{"query":"nginx error 502"}`)},
		{Role: "tool_result", ToolCallID: "d3", Content: "page", ToolOutcome: "succeeded"},
	}}
	// The fixture is what the test is about: two runnable steps with an
	// argument, out of three.
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatal(err)
	}
	draft.Steps = filterAutoSummaryRunnerSteps(draft.Steps)
	pruneLearnedSkillUnusedContract(draft)
	if len(draft.Steps) != 2 || len(draft.RequiredArgs) != 1 {
		t.Fatalf("fixture: steps=%d required=%v, want two steps and one argument", len(draft.Steps), draft.RequiredArgs)
	}

	llm := &fakeNamingLLM{configured: true, response: `{"name":"never_used","description":"不该被调用","params":[]}`}
	NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).WithNamingLLM(llm).RunPipeline(session)

	if llm.gotPrompt != "" {
		t.Fatalf("the model was asked for a brief of a draft that cannot be published:\n%s", llm.gotPrompt)
	}
	if loaded := app.skillExecutor.loadSkills(); len(loaded) != 0 {
		t.Fatalf("a doomed draft was published: %#v", loaded)
	}
}

func learnOneProcedure(t *testing.T, app *App, p *SkillAutoSummaryPipeline, sessionID, task string) corelib.NLSkillEntry {
	t.Helper()
	p.RunPipeline(autoSummaryProcedureSession(sessionID, task))
	loaded := app.skillExecutor.loadSkills()
	if len(loaded) != 1 {
		t.Fatalf("installed skills=%#v, want exactly one learned skill", loaded)
	}
	return loaded[0]
}

func assertRederivationOnly(t *testing.T, app *App, installed corelib.NLSkillEntry) {
	t.Helper()
	reloaded := app.skillExecutor.loadSkills()
	if len(reloaded) != 1 {
		t.Fatalf("a re-derivation published a near-duplicate: %#v", reloaded)
	}
	if reloaded[0].RederivedCount != 1 || reloaded[0].LastRederivedAt == "" {
		t.Fatalf("rederived=%d last=%q, want the re-derivation recorded", reloaded[0].RederivedCount, reloaded[0].LastRederivedAt)
	}
	if reloaded[0].UsageCount != 0 {
		t.Fatalf("a re-derivation must not count as a run: usage=%d", reloaded[0].UsageCount)
	}
	definitionPath := filepath.Join(installed.SkillDir, "skill.yaml")
	if _, err := os.ReadFile(definitionPath); err != nil {
		t.Fatalf("the installed definition did not survive: %v", err)
	}
}

// A later session that states the same task text as an installed skill
// publishes nothing and changes no definition, with no model involved at all.
func TestSkillAutoSummaryPipelineRecordsARederivationOfTheSameTaskText(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	installed := learnOneProcedure(t, app, p, "first-session", "restart nginx and check its logs")
	before, err := os.ReadFile(filepath.Join(installed.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	// Case and whitespace do not make it another task.
	p.RunPipeline(autoSummaryProcedureSession("second-session", "  Restart   nginx and check its logs "))

	after, err := os.ReadFile(filepath.Join(installed.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("a re-derivation rewrote the installed definition:\nbefore=%s\nafter=%s", before, after)
	}
	assertRederivationOnly(t, app, installed)
}

// A quarantined recipe is not learned again under a new name: the task text
// is the same whatever the status of the installed skill.
func TestSkillAutoSummaryPipelineDoesNotRelearnAQuarantinedTask(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	learnOneProcedure(t, app, p, "first-session", "restart nginx and check its logs")
	if err := app.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.NLSkills[0].Status = "disabled"
		cfg.NLSkills[0].LastError = "auto-quarantined: never succeeded"
	}); err != nil {
		t.Fatal(err)
	}

	p.RunPipeline(autoSummaryProcedureSession("second-session", "restart nginx and check its logs"))

	for _, entry := range app.skillExecutor.loadSkills() {
		if entry.Status != "disabled" {
			t.Fatalf("a quarantined task was re-enabled or re-learned: %#v", entry)
		}
	}
}

// sameTaskTestEmbedder is a three-dimensional test embedding model: one axis
// for the task's meaning, so a restated task can be close to it and an
// unrelated one orthogonal.
type sameTaskTestEmbedder struct{ vecs map[string][]float32 }

func (e sameTaskTestEmbedder) Embed(text string) ([]float32, error) {
	if vec, ok := e.vecs[text]; ok {
		return vec, nil
	}
	return []float32{0, 0, 1}, nil
}

func (e sameTaskTestEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, text := range texts {
		vec, err := e.Embed(text)
		if err != nil {
			return nil, err
		}
		out[i] = vec
	}
	return out, nil
}

func (sameTaskTestEmbedder) Dim() int        { return 3 }
func (sameTaskTestEmbedder) Close()          {}
func (sameTaskTestEmbedder) ModelID() string { return "same-task-test:3" }

func resetSkillLearningVectorCache() {
	skillAdmissionVecCache.mu.Lock()
	skillAdmissionVecCache.stamp = ""
	skillAdmissionVecCache.vecs = map[string][]float32{}
	skillAdmissionVecCache.queries = map[string][]float32{}
	skillAdmissionVecCache.mu.Unlock()
}

// A restated task is recognized by the embedding model, not by shared words:
// the two writings of the task share no wording the code looks at. An
// unrelated task is published as the new skill it is.
func TestSkillAutoSummaryPipelineRecordsARederivationByVector(t *testing.T) {
	resetSkillLearningVectorCache()
	t.Cleanup(resetSkillLearningVectorCache)
	app := setupNLSkillTransactionApp(t)
	emb := sameTaskTestEmbedder{vecs: map[string][]float32{
		"restart nginx and check its logs":       {1, 0.4843, 0}, // cosine 0.90 with the restated task
		"reload nginx and verify it is running":  {1, 0, 0},
		"rotate the log files on the log server": {0, 0, 1},
	}}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).WithEmbedder(func() embedding.Embedder { return emb })
	installed := learnOneProcedure(t, app, p, "first-session", "restart nginx and check its logs")

	p.RunPipeline(autoSummaryProcedureSession("second-session", "reload nginx and verify it is running"))
	assertRederivationOnly(t, app, installed)

	p.RunPipeline(autoSummaryProcedureSession("third-session", "rotate the log files on the log server"))
	if reloaded := app.skillExecutor.loadSkills(); len(reloaded) != 2 {
		t.Fatalf("an unrelated task was swallowed as a re-derivation: %#v", reloaded)
	}
}

// With an embedding model the same-task question is not also put to the chat
// model: the brief stays small.
func TestSkillBriefCandidatesAreEmptyWithAnEmbeddingModel(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	learnOneProcedure(t, app, p, "first-session", "restart nginx and check its logs")

	if got := len(p.skillBriefCandidates("general")); got != 1 {
		t.Fatalf("without an embedding model the model must be shown the installed skill, got %d candidates", got)
	}
	p = p.WithEmbedder(func() embedding.Embedder { return sameTaskTestEmbedder{} })
	if got := len(p.skillBriefCandidates("general")); got != 0 {
		t.Fatalf("with an embedding model the brief must not carry candidates, got %d", got)
	}
}

// Without an embedding model the chat model answers the same-task question in
// the brief call, and its answer is only ever resolved against the list it
// was shown.
func TestSkillAutoSummaryPipelineRecordsARederivationByModelJudgment(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	installed := learnOneProcedure(t, app, p, "first-session", "restart nginx and check its logs")

	llm := &fakeNamingLLM{configured: true, response: `{"name":"reload_nginx","description":"重启并确认 nginx 在运行","same_task_skill":"` + installed.Name + `"}`}
	p = NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).WithNamingLLM(llm)
	p.RunPipeline(autoSummaryProcedureSession("second-session", "reload nginx and verify it is running"))

	if !strings.Contains(llm.gotPrompt, "Installed skills:\n- "+installed.Name+":") {
		t.Fatalf("the model was not shown the installed skill:\n%s", llm.gotPrompt)
	}
	assertRederivationOnly(t, app, installed)
}

// A name the model was not shown is not a same-task answer.
func TestResolveSkillBriefSameTaskOnlyResolvesShownCandidates(t *testing.T) {
	shown := []corelib.NLSkillEntry{{Name: "craft_restart_nginx", Source: "learned"}}
	if resolveSkillBriefSameTask(skillBrief{SameTaskSkill: "craft_weather_pdf"}, shown) != nil {
		t.Fatal("a skill outside the shown list was resolved")
	}
	if resolveSkillBriefSameTask(skillBrief{SameTaskSkill: ""}, shown) != nil {
		t.Fatal("an empty answer was resolved")
	}
	if got := resolveSkillBriefSameTask(skillBrief{SameTaskSkill: " CRAFT_RESTART_NGINX "}, shown); got == nil || got.Name != "craft_restart_nginx" {
		t.Fatalf("a shown skill was not resolved: %v", got)
	}
}

// The re-derivation counter is runtime registry state: it survives the save
// and reload of a disk-backed learned skill.
func TestRecordLearnedSkillRederivationSurvivesAReload(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	if err := app.skillExecutor.Register(corelib.NLSkillEntry{
		Name:        "craft_reload_check",
		Description: "reload the service and check it",
		Status:      "active",
		Source:      "learned",
		Steps:       []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "printf ok"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if !app.recordLearnedSkillRederivation("craft_reload_check") || !app.recordLearnedSkillRederivation("craft_reload_check") {
		t.Fatal("re-derivations were not recorded")
	}
	if app.recordLearnedSkillRederivation("craft_missing") {
		t.Fatal("an unknown skill recorded a re-derivation")
	}
	for _, entry := range app.skillExecutor.loadSkills() {
		if entry.Name == "craft_reload_check" && entry.RederivedCount != 2 {
			t.Fatalf("rederived = %d, want 2", entry.RederivedCount)
		}
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range cfg.NLSkills {
		if entry.Name == "craft_reload_check" && entry.RederivedCount != 2 {
			t.Fatalf("persisted rederived = %d, want 2 (the counter must not be dropped by the overlay)", entry.RederivedCount)
		}
	}
}

func TestRequiredSkillArgHint(t *testing.T) {
	if hint := requiredSkillArgHint(NLSkillDefinition{Name: "craft_x"}); hint != "" {
		t.Fatalf("a skill without arguments got a hint: %q", hint)
	}
	hint := requiredSkillArgHint(NLSkillDefinition{
		RequiredArgs: []string{"url_1", "path_1"},
		Params: []corelib.NLSkillParam{
			{Name: "path_1", Description: "a directory path; working_dir for bash (step 1)"},
		},
	})
	if hint != "path_1（a directory path; working_dir for bash (step 1)）、url_1" {
		t.Fatalf("hint = %q", hint)
	}
	many := requiredSkillArgHint(NLSkillDefinition{RequiredArgs: []string{"a", "b", "c", "d", "e", "f"}})
	if many != "a、b、c、d、…等2个" {
		t.Fatalf("hint = %q, want it bounded", many)
	}
}

// The prompt lists a runnable skill with what to pass for its arguments. It
// used to show only "name: description", which left the model with nothing to
// fill manage_skill args for a learned skill.
func TestRegisteredSkillLineNamesRequiredArguments(t *testing.T) {
	var b strings.Builder
	writeRegisteredSkillsSection(&b, []NLSkillDefinition{{
		Name:         "craft_list_dir",
		Description:  "列出指定目录里的文件",
		Status:       "active",
		RequiredArgs: []string{"path_1"},
		Params:       []corelib.NLSkillParam{{Name: "path_1", Description: "a directory path; working_dir for bash (step 1)"}},
		Steps:        []corelib.NLSkillStep{{Action: "bash"}},
	}})
	line := b.String()
	if !strings.Contains(line, "- craft_list_dir: 列出指定目录里的文件 需要参数: path_1（a directory path; working_dir for bash (step 1)）") {
		t.Fatalf("registered skill line lost its argument hint:\n%s", line)
	}
}

// Two learned skills can share a trigger word. The one whose own request the
// message states again must win whatever order the catalog lists them in:
// identity used to be one trigger word for both, the tie went to the catalog
// order, and the host then forced the wrong recipe onto the turn.
func TestLearnedSkillRequestStatedAgainOutranksASharedTrigger(t *testing.T) {
	restart := corelib.NLSkillEntry{
		Name:        "craft_restart_nginx_check_logs",
		Status:      "active",
		Source:      "learned",
		Description: "重启 nginx 并确认它恢复运行\n当用户说：restart nginx and check its logs",
		Triggers:    []string{"restart", "nginx", "check", "logs"},
		Steps:       []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "systemctl restart nginx"}}},
	}
	disk := corelib.NLSkillEntry{
		Name:        "craft_check_disk_logs",
		Status:      "active",
		Source:      "learned",
		Description: "check disk logs for errors",
		Triggers:    []string{"check", "disk", "logs", "errors"},
		Steps:       []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "dmesg"}}},
	}
	for _, order := range [][]corelib.NLSkillEntry{{disk, restart}, {restart, disk}} {
		_, exec := newSkillExecutorWithEntries(t, order...)
		name, _, mode := matchPreferredLocalSkillMode(exec, "please restart nginx and check its logs", corelib.SkillDomainGeneral)
		if name != restart.Name || mode != skillPreferenceLocalOnly {
			t.Fatalf("preferred %q (%v), want the skill whose request was stated again", name, mode)
		}
	}
}

// A request made of words the trigger extractor drops as generic leaves no
// trigger, so the skill could not be recognized even when the very request
// was repeated. Stating the request is identity by itself; an operand that was
// redacted, or a gist cut short, does not hide the rest of the request.
func TestLearnedSkillRequestStatedIsIdentityWithoutTriggers(t *testing.T) {
	skill := NLSkillDefinition{
		Name:        "craft_copy_file_to_workspace",
		Source:      "learned",
		Description: "把 <文档> 复制到工作区里…",
		Steps:       []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "cp a b"}}},
	}
	for _, msg := range []string{
		"把 readme.md 复制到工作区里",
		"帮我把 D:\\notes\\a.txt 复制到工作区里，谢谢",
		"复制到工作区里",
	} {
		if _, identity, score := preferredLocalSkillScore(skill, strings.ToLower(msg)); !identity || score != 15 {
			t.Fatalf("%q: identity=%v score=%d, want the stated request to be identity", msg, identity, score)
		}
	}
	// A part of the request, or the operand alone, is not the request.
	for _, msg := range []string{"把 readme.md 移到桌面", "工作区", "复制"} {
		if _, identity, _ := preferredLocalSkillScore(skill, strings.ToLower(msg)); identity {
			t.Fatalf("%q was taken for the request", msg)
		}
	}
	// A summarized skill states its request after the marker, and a legacy
	// one states it inside the host wrapper.
	if !learnedSkillRequestStated("总结\n当用户说：deploy the service and verify it", "deploy the service and verify it now") {
		t.Fatal("a request after the summary marker was not read")
	}
	if !learnedSkillRequestStated("请执行以下编码任务：deploy the service and verify it", "please deploy the service and verify it") {
		t.Fatal("a request inside the host wrapper was not read")
	}
	if learnedSkillRequestStated("", "anything") || learnedSkillRequestStated("<文档>…", "文档") {
		t.Fatal("a description with no request stated one")
	}
	// Only a learned skill is read through its request.
	market := skill
	market.Source = "hub"
	if _, identity, _ := preferredLocalSkillScore(market, strings.ToLower("把 readme.md 复制到工作区里")); identity {
		t.Fatal("a market description was read as a learned request")
	}
}

// The model-written sentence of a summarized skill says what the steps are
// for; the word gates never read it. A summary that happens to name a
// document type must not turn its skill into a weak match for an unrelated
// request about that document type.
func TestLearnedSkillSummaryAddsNoWordsToTheWordGates(t *testing.T) {
	skill := NLSkillDefinition{
		Name:        "craft_weekly_report",
		Source:      "learned",
		Description: "整理本周记录并生成 Markdown 周报文档。\n当用户说：把这周的记录整理成周报",
		Steps:       []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"command": "echo ok"}}},
	}
	if _, identity, score := preferredLocalSkillScore(skill, strings.ToLower("把这段转成 markdown 文档")); identity || score != 0 {
		t.Fatalf("summary words leaked into the word gates: identity=%v score=%d", identity, score)
	}
	if got := learnedSkillIdentityDescription(skill); got != "把这周的记录整理成周报" {
		t.Fatalf("identity description = %q, want the request alone", got)
	}
	market := NLSkillDefinition{Source: "hub", Description: "按城市查询历史天气"}
	if got := learnedSkillIdentityDescription(market); got != market.Description {
		t.Fatalf("a market description was cut: %q", got)
	}
}

// The pipeline reads the session the model produced, not the masked copy that
// reaches disk. A command that carries a password would otherwise publish it
// in skill.yaml, and operand binding has no class for a credential. The draft
// is refused before any model call, and the reason never repeats the value.
func TestAssessLearnedSkillDraftRefusesACredential(t *testing.T) {
	for _, command := range []string{
		"sshpass -p S3cretPass ssh root@10.0.0.5 systemctl restart nginx",
		"mysql -h db.internal -u app --password=Pr0dSecret -e 'select 1'",
		"curl -s https://api.example.com/v1/info -d api_key=AKIA1234567890ABCDEF -o /tmp/info.json",
	} {
		draft := learnedGateDraft(3, nil, nil)
		draft.Steps[1].Params["command"] = command
		assessment, refused := refuseLearnedSkillDraftBeforeBrief(draft, fullCoverageEvidence(3))
		if !refused || !containsReason(assessment.Reasons, "step[1] embeds a credential") {
			t.Fatalf("a command with a credential passed the gate: %#v", assessment)
		}
		if strings.Contains(strings.Join(assessment.Reasons, " "), "S3cretPass") || strings.Contains(strings.Join(assessment.Reasons, " "), "Pr0dSecret") {
			t.Fatal("a reason repeated the credential")
		}
		if assessLearnedSkillDraft(draft, fullCoverageEvidence(3)).Approved {
			t.Fatal("the final gate published a skill with a credential")
		}
	}

	// An MCP argument named as a credential is one too; a bound placeholder
	// is the runner asking for it, not a value.
	mcp := learnedGateDraft(3, nil, nil)
	mcp.Steps[0].Action = "call_mcp_tool"
	mcp.Steps[0].Params = map[string]interface{}{"server": "db", "tool": "query", "arguments": map[string]interface{}{"password": "S3cretPass"}}
	if reasons := learnedSkillCredentialRejections(mcp); len(reasons) != 1 {
		t.Fatalf("a labelled MCP argument was not refused: %v", reasons)
	}
	mcp.Steps[0].Params["arguments"] = map[string]interface{}{"password": "{{password_1}}"}
	if reasons := learnedSkillCredentialRejections(mcp); len(reasons) != 0 {
		t.Fatalf("a bound placeholder was refused: %v", reasons)
	}

	// An ordinary procedure is not touched.
	if reasons := learnedSkillCredentialRejections(learnedGateDraft(3, nil, nil)); len(reasons) != 0 {
		t.Fatalf("an ordinary procedure was refused: %v", reasons)
	}
}

// A credential the user typed into the request is not the skill's identity:
// the gist is stored in skill.yaml and rendered into other agents' prompts.
// The same masking runs on every later request, so the same task is still
// recognized.
func TestSkillAutoSummaryPipelineMasksACredentialInTheRequest(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	installed := learnOneProcedure(t, app, p, "first-session", "用 password=Secret99 登录后台并导出订单")

	definition, err := os.ReadFile(filepath.Join(installed.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{installed.Description, installed.Name, string(definition)} {
		if strings.Contains(text, "Secret99") {
			t.Fatalf("the request's credential reached the published skill: %q", text)
		}
	}
	if !strings.Contains(installed.Description, "***") {
		t.Fatalf("the gist does not show the masked credential: %q", installed.Description)
	}

	p.RunPipeline(autoSummaryProcedureSession("second-session", "用 password=Secret99 登录后台并导出订单"))
	assertRederivationOnly(t, app, installed)
}

// A procedure that used a password is refused end to end: nothing is written,
// and the model is not asked for a brief of it.
func TestSkillAutoSummaryPipelineRefusesAProcedureWithACredential(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	session := &TrajectorySession{SessionID: "credential", Entries: []TrajectoryEntry{
		{Role: "user", Content: "restart the database on the staging host"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "bash", `{"command":"mysql -h db.stage.internal -u app --password=Pr0dSecret -e 'select 1'"}`)},
		{Role: "tool_result", ToolCallID: "c1", Content: "1", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "ssh_bash", `{"command":"systemctl restart mysql"}`)},
		{Role: "tool_result", ToolCallID: "c2", Content: "ok", ToolOutcome: "succeeded"},
		{Role: "assistant", ToolCalls: makeToolCallsWithID("c3", "bash", `{"command":"systemctl is-active mysql"}`)},
		{Role: "tool_result", ToolCallID: "c3", Content: "active", ToolOutcome: "succeeded"},
	}}
	llm := &fakeNamingLLM{configured: true, response: `{"name":"never_used","description":"不该被调用","params":[]}`}
	NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil).WithNamingLLM(llm).RunPipeline(session)

	if loaded := app.skillExecutor.loadSkills(); len(loaded) != 0 {
		t.Fatalf("a procedure with a password was published: %#v", loaded)
	}
	if llm.gotPrompt != "" {
		t.Fatalf("the model was shown a procedure with a password:\n%s", llm.gotPrompt)
	}
}

// A summarized learned skill is listed by its sentence alone: the request
// after the marker is for matching, and the section lists every skill, so
// listing both would grow with the learned library.
func TestRegisteredSkillLineListsASummarizedSkillByItsSentence(t *testing.T) {
	var b strings.Builder
	writeRegisteredSkillsSection(&b, []NLSkillDefinition{{
		Name:         "craft_restart_nginx_check_logs",
		Description:  "重启 nginx 服务并确认它恢复运行\n当用户说：restart nginx and check its logs",
		Status:       "active",
		Source:       "learned",
		RequiredArgs: []string{"path_1"},
		Params:       []corelib.NLSkillParam{{Name: "path_1", Description: "nginx 配置目录"}},
		Steps:        []corelib.NLSkillStep{{Action: "bash", Params: map[string]interface{}{"working_dir": "{{path_1}}"}}},
	}})
	line := b.String()
	if !strings.Contains(line, "- craft_restart_nginx_check_logs: 重启 nginx 服务并确认它恢复运行 需要参数: path_1（nginx 配置目录）") {
		t.Fatalf("the registered line lost its sentence or its argument hint:\n%s", line)
	}
	if strings.Contains(line, "当用户说：") {
		t.Fatalf("the registered line carries the request the section does not need:\n%s", line)
	}
}

// A list that prints one skill per line gets one line per skill: a learned
// skill as its sentence and request, any other description with its breaks
// folded.
func TestListedSkillDescriptionIsOneLine(t *testing.T) {
	summarized := NLSkillDefinition{Source: "learned", Description: "重启 nginx 服务并确认它恢复运行\n当用户说：restart nginx and check its logs"}
	if got := listedSkillDescription(summarized); got != "重启 nginx 服务并确认它恢复运行 当用户说：restart nginx and check its logs" {
		t.Fatalf("listed learned description = %q", got)
	}
	market := NLSkillDefinition{Source: "hub", Description: " 按城市查询历史天气\n当用户说：去年今天北京多少度\n"}
	if got := listedSkillDescription(market); got != "按城市查询历史天气 当用户说：去年今天北京多少度" {
		t.Fatalf("listed market description = %q", got)
	}
	// Leading whitespace does not hide the marker.
	if task := learnedSkillStoredRequest("  \n当用户说：发周报 \n"); task != "发周报" {
		t.Fatalf("stored request = %q, want the request after the marker", task)
	}
}
