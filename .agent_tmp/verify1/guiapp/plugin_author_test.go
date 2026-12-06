package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestPluginAuthorRefusesEmptyOrManagedWorkRoot(t *testing.T) {
	app, _ := newCodingBoundaryTestHandler(t)
	def := builtinExpertByID(builtinPluginAuthorExpertID)
	if def == nil || def.Name != "插件开发专家" || !def.Builtin {
		t.Fatalf("builtin expert %+v", def)
	}
	if def.CreatedAt != builtinExpertCreatedAt || def.UpdatedAt != builtinExpertCreatedAt {
		t.Fatalf("timestamps %+v", def)
	}
	for _, phrase := range []string{
		"working_dir",
		"go.mod",
		"plugin.yaml",
		"plugintest -dir <working_dir>",
		"{HubURL}/docs/maclaw_plugin",
		"开发期间禁止把插件安装或启用进正在运行的 MaClaw",
		"bin/",
	} {
		if !strings.Contains(def.SystemPrompt, phrase) {
			t.Fatalf("expert prompt missing %q", phrase)
		}
	}
	if strings.Contains(def.SystemPrompt, "go run ./corelib/plugin/sandbox/cmd/plugintest") {
		t.Fatal("expert prompt must not name a repo go run path")
	}

	if created := app.CreateExpertTask(builtinPluginAuthorExpertID, "插件开发专家"); created.ProjectPath != "" {
		t.Fatalf("empty directory created %s", created.ProjectPath)
	}
	seeded := app.createTaskRecordWithWorkingDir("old author", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskSourceExpertPrefix + builtinPluginAuthorExpertID,
	}, "", false)
	if seeded.ProjectPath == "" {
		t.Fatal("failed to seed an old task without a working directory")
	}
	reopened, err := app.createExpertTask(builtinPluginAuthorExpertID, "插件开发专家", "")
	if err == nil || reopened.ProjectPath != "" {
		t.Fatalf("empty directory reopened %+v err=%v", reopened, err)
	}
	if !strings.Contains(err.Error(), errPluginAuthorWorkRoot.Error()) {
		t.Fatal(err)
	}
	pi := app.memoryStore.ProjectIndex()
	rec, ok := app.newestVisibleExpertTask(pi, taskSourceExpertPrefix+builtinPluginAuthorExpertID)
	if !ok || filepath.Clean(rec.ProjectPath) != filepath.Clean(seeded.ProjectPath) {
		t.Fatalf("refused launch changed the old task: %+v", rec)
	}

	managed := filepath.Join(t.TempDir(), "data", "tasks", "job")
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	managedResult, err := app.createFreshExpertTask(builtinPluginAuthorExpertID, "插件开发专家", managed, "写插件", true)
	if err == nil || managedResult.ProjectPath != "" {
		t.Fatalf("managed directory created %+v err=%v", managedResult, err)
	}

	latex, err := app.createFreshExpertTask(builtinLatexExpertID, "LaTeX", "", "", true)
	if err != nil || latex.ProjectPath == "" {
		t.Fatalf("latex expert %+v err=%v", latex, err)
	}
	if projectRecordHasTagLike(latex.Tags, taskCodingDevTag) {
		t.Fatalf("latex expert became coding: %v", latex.Tags)
	}
}

func TestPluginAuthorTurnEntersCodingSubAgent(t *testing.T) {
	app, h := newCodingBoundaryTestHandler(t)
	work := t.TempDir()
	created, err := app.createFreshExpertTask(builtinPluginAuthorExpertID, "插件开发专家", work, "写一个 echo 插件", true)
	if err != nil || created.ProjectPath == "" {
		t.Fatalf("create %+v err=%v", created, err)
	}
	if !projectRecordHasTagLike(created.Tags, taskCodingDevTag) {
		t.Fatalf("missing coding_dev: %v", created.Tags)
	}
	if !hasTagPrefix(created.Tags, recentTaskWorkingDirTagPrefix) {
		t.Fatalf("missing working_dir: %v", created.Tags)
	}
	userID := expertTaskSessionUserID(builtinPluginAuthorExpertID, created.ProjectPath)
	h.ensurePureCodingArmedForIncomingMessage(userID)
	if _, ok := h.pendingV2SubAgentExecution.Load(userID); !ok {
		t.Fatal("pending execution was not armed")
	}
	if _, ok := h.pendingTemplateCodingProjectPath.Load(userID); !ok {
		t.Fatal("pending project path was not armed")
	}
	if !h.isPureCodingWorkbenchSession(userID) {
		t.Fatal("armed plugin-author session is not a coding workbench")
	}
	execDir := app.projectTurnExecutionDir(userID, created.ProjectPath, builtinPluginAuthorExpertID)
	if execDir == "" || !filepath.IsAbs(execDir) || looksLikeManagedTaskIdentity(execDir) {
		t.Fatalf("execution dir %q", execDir)
	}
	loopCtx := NewLoopContext("plugin-author", 1, nil)
	loopCtx.UserID = userID
	loopCtx.Cancel()
	resp, entered := h.consumePendingTemplateSubAgentExecution(
		IMUserMessage{UserID: userID, Text: "写一个 echo 插件"},
		"写一个 echo 插件",
		loopCtx,
		"plugin-author-req",
		nil,
		nil,
		false,
	)
	if !entered || resp == nil || !strings.Contains(resp.Text, "取消") {
		t.Fatalf("entered=%v resp=%+v", entered, resp)
	}
	if loopCtx.UserID != userID || loopCtx.UserID == projectSessionOwnerID(created.ProjectPath) {
		t.Fatalf("loop user %q", loopCtx.UserID)
	}
}

func TestPluginAuthorPromptInjectsSpecOnlyForOwnTask(t *testing.T) {
	app, h := newCodingBoundaryTestHandler(t)
	prevCfg := pluginHostConfigFn
	prevGrants := codingPluginGrants
	prevHolders := pluginPromptHolders
	prevAsk := pluginPromptAsk
	t.Cleanup(func() {
		pluginHostConfigFn = prevCfg
		codingPluginGrants = prevGrants
		pluginPromptHolders = prevHolders
		pluginPromptAsk = prevAsk
		resetPluginPromptGrantsForTest()
	})
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		return corelib.AppConfig{RemoteHubURL: "https://hub.example"}
	}
	codingPluginGrants = func(id string) []string {
		if id == "echo-plugin" {
			return []string{"coding.tools", "prompt.append"}
		}
		return nil
	}
	pluginPromptHolders = func(grant string) []string {
		if grant == "prompt.append" {
			return []string{"echo-plugin"}
		}
		return nil
	}
	pluginPromptAsk = func(id, kind string) (string, error) {
		if id == "echo-plugin" && kind == "prompt.append" {
			return "author-grant-line", nil
		}
		return "", nil
	}

	work := t.TempDir()
	created, err := app.createFreshExpertTask(builtinPluginAuthorExpertID, "插件开发专家", work, "写插件", true)
	if err != nil || created.ProjectPath == "" {
		t.Fatalf("create %+v err=%v", created, err)
	}
	authorID := expertTaskSessionUserID(builtinPluginAuthorExpertID, created.ProjectPath)
	authorCB := newAuthorPrompt(h, authorID, work)
	first := authorCB.BuildSystemPrompt("写插件", true)
	second := authorCB.BuildSystemPrompt("写插件", true)
	if first != second {
		t.Fatal("second prompt changed")
	}
	if strings.Count(first, pluginAuthorSpecMarker) != 1 {
		t.Fatalf("spec marker count %d", strings.Count(first, pluginAuthorSpecMarker))
	}
	if strings.Count(first, "[installed-plugin-grants]") != 1 || strings.Count(first, "author-grant-line") != 1 {
		t.Fatal(first[len(first)-400:])
	}
	if !strings.Contains(first, "https://hub.example/docs/maclaw_plugin") || strings.Contains(first, "{HubURL}") {
		t.Fatal("hub url was not substituted")
	}
	if !strings.Contains(first, "plugintest -dir <working_dir>") || !strings.Contains(first, "# MaClaw 插件编写说明") {
		t.Fatal("spec body missing")
	}
	if !strings.Contains(first, "# Coding compatibility mode") || strings.Index(first, pluginAuthorSpecMarker) < strings.Index(first, "# Coding compatibility mode") {
		t.Fatal("spec replaced the host prompt")
	}

	owner := projectSessionOwnerID(created.ProjectPath)
	if strings.Contains(newAuthorPrompt(h, owner, work).BuildSystemPrompt("写插件", true), pluginAuthorSpecMarker) {
		t.Fatal("project owner received the spec")
	}
	book := expertTaskSessionUserID("book-writer", created.ProjectPath)
	if strings.Contains(newAuthorPrompt(h, book, work).BuildSystemPrompt("写插件", true), pluginAuthorSpecMarker) {
		t.Fatal("another expert received the spec")
	}
	latex, err := app.createFreshExpertTask(builtinLatexExpertID, "LaTeX", "", "", true)
	if err != nil || latex.ProjectPath == "" {
		t.Fatal(err)
	}
	wrongTask := expertTaskSessionUserID(builtinPluginAuthorExpertID, latex.ProjectPath)
	if strings.Contains(newAuthorPrompt(h, wrongTask, work).BuildSystemPrompt("写插件", true), pluginAuthorSpecMarker) {
		t.Fatal("plugin-author user id on another task received the spec")
	}

	codingPluginGrants = nil
	pluginHostConfigFn = func(*App) corelib.AppConfig { return corelib.AppConfig{} }
	plain := newAuthorPrompt(h, authorID, work).BuildSystemPrompt("写插件", true)
	if strings.Count(plain, pluginAuthorSpecMarker) != 1 {
		t.Fatal("spec missing when grants are off")
	}
	if strings.Contains(plain, "[installed-plugin-grants]") {
		t.Fatal("nil coding grants appended a section")
	}
	if !strings.Contains(plain, "{HubURL}/docs/maclaw_plugin") {
		t.Fatal("empty hub url dropped the literal address")
	}
}

func newAuthorPrompt(h *IMMessageHandler, userID, projectPath string) *codingSubAgentCallbacks {
	loop := NewLoopContext("prompt-"+userID, 1, nil)
	loop.UserID = userID
	return &codingSubAgentCallbacks{subagent: &CodingSubAgent{
		handler:     h,
		projectPath: projectPath,
		loopCtx:     loop,
	}}
}
