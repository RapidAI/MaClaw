package guiapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 工作线（P1-2）测试：持久化、自动归入不阻塞、手动优先、简报乐观并发与注入、
// 资料索引只存路径并在打开时校验存在性。

func newBubaoLineApp(t *testing.T) *App {
	t.Helper()
	home := t.TempDir()
	return &App{testHomeDir: home}
}

func newBubaoLineTaskApp(t *testing.T) (*App, *mcpCreateArgs) {
	t.Helper()
	prevCatalog, prevCreate := bubaoProviderCatalogFunc, bubaoCreateTaskFn
	prevPairing := bubaoTaskModelPairingFunc
	t.Cleanup(func() {
		bubaoProviderCatalogFunc = prevCatalog
		bubaoCreateTaskFn = prevCreate
		bubaoTaskModelPairingFunc = prevPairing
	})
	bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
		return bubaoModelTaskCatalog(), "MaClaw官方"
	}
	bubaoTaskModelPairingFunc = func(a *App) corelib.BubaoModelPairingConfig {
		return corelib.BubaoModelPairingConfig{}
	}
	got := &mcpCreateArgs{}
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		*got = args
		return mcpTaskView{ProjectPath: "D:/work/tasks/line-task", Status: "running", Name: args.Name, Mode: args.Mode}, nil
	}
	return &App{testHomeDir: t.TempDir()}, got
}

func withBubaoLineClassifier(t *testing.T, fn func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error)) {
	t.Helper()
	prev := bubaoLineClassifyFn
	bubaoLineClassifyFn = fn
	t.Cleanup(func() { bubaoLineClassifyFn = prev })
}

func TestBubaoLineCreatePersistsAndValidates(t *testing.T) {
	app := newBubaoLineApp(t)
	workA := filepath.Join(t.TempDir(), "proj-a")
	workB := filepath.Join(t.TempDir(), "proj-b")
	view, err := app.BubaoLineCreate(BubaoLineCreateRequest{
		Name:     "接口重构",
		Goal:     "把接口层统一",
		Projects: []string{workA, workB, workA},
		Brief:    "先改鉴权，再改列表。",
	})
	if err != nil {
		t.Fatalf("BubaoLineCreate() error = %v", err)
	}
	if view.ID == "" || view.Name != "接口重构" || view.Status != bubaoLineStatusActive {
		t.Fatalf("created view = %#v", view)
	}
	if len(view.Projects) != 2 {
		t.Fatalf("projects must be normalized + deduped: %#v", view.Projects)
	}
	if view.BriefRev != 1 || view.Brief != "先改鉴权，再改列表。" {
		t.Fatalf("brief fields = %#v", view)
	}
	if !bubaoLineHasManual(view.ManualFields, bubaoLineManualBrief) || !bubaoLineHasManual(view.ManualFields, bubaoLineManualName) {
		t.Fatalf("user-created fields must be manual: %#v", view.ManualFields)
	}
	dbPath := filepath.Join(app.GetDataDir(), "bubao_lines.db")
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("line db not written at %s: %v", dbPath, err)
	}

	// 重开一个 App 读同一个数据目录：工作线仍在。
	restarted := &App{testHomeDir: app.testHomeDir}
	lines := restarted.BubaoLines()
	if len(lines) != 1 || lines[0].Name != "接口重构" || len(lines[0].Projects) != 2 {
		t.Fatalf("persisted lines = %#v", lines)
	}

	// 重名与退役词都被拒。
	if _, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "接口重构"}); err == nil {
		t.Fatal("duplicate line name must be rejected")
	}
	if _, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "事项清单"}); err == nil {
		t.Fatal("retired term must be rejected in line name")
	}
}

func TestBubaoLineUpdateBriefOptimisticConcurrency(t *testing.T) {
	app := newBubaoLineApp(t)
	view, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "接口重构", Brief: "第一版"})
	if err != nil {
		t.Fatal(err)
	}
	if view.BriefRev != 1 {
		t.Fatalf("brief_rev = %d", view.BriefRev)
	}
	next := "第二版"
	rev := 1
	updated, err := app.BubaoLineUpdate(BubaoLinePatch{ID: view.ID, Brief: &next, ExpectedBriefRev: &rev})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Conflict || updated.Line == nil || updated.Line.BriefRev != 2 || updated.Line.Brief != "第二版" {
		t.Fatalf("updated = %#v", updated)
	}
	// 旧版本写入被拒，并带回最新内容。
	stale := "旧版本覆盖"
	oldRev := 1
	conflict, err := app.BubaoLineUpdate(BubaoLinePatch{ID: view.ID, Brief: &stale, ExpectedBriefRev: &oldRev})
	if err != nil {
		t.Fatal(err)
	}
	if !conflict.Conflict || conflict.Latest == nil || conflict.Latest.Brief != "第二版" || conflict.Latest.BriefRev != 2 {
		t.Fatalf("stale write must conflict with latest: %#v", conflict)
	}
	// 手动改过的简报：自动补写不得覆盖。
	auto, err := app.bubaoLineAutoWriteBrief(view.ID, 2, "自动补写")
	if err != nil {
		t.Fatal(err)
	}
	if !auto.Skipped || auto.Reason != "manual" || (auto.Latest != nil && auto.Latest.Brief != "第二版") {
		t.Fatalf("manual brief must be skipped by auto write: %#v", auto)
	}
	// 手动字段标记保留。
	lines := app.BubaoLines()
	if len(lines) != 1 || !bubaoLineHasManual(lines[0].ManualFields, bubaoLineManualBrief) {
		t.Fatalf("manual flag lost: %#v", lines)
	}
}

func TestBubaoLineAutoBriefUsesRevAndSkipsManual(t *testing.T) {
	app := newBubaoLineApp(t)
	line := BubaoLine{
		ID: "line-auto", Name: "自动线", Status: bubaoLineStatusActive,
		BriefRev: 0, ManualFields: []string{},
		CreatedAt: time.Now().Format(time.RFC3339), UpdatedAt: time.Now().Format(time.RFC3339),
	}
	bubaoLineMu.Lock()
	db, err := app.bubaoLineDBLocked()
	if err != nil {
		bubaoLineMu.Unlock()
		t.Fatal(err)
	}
	if err := bubaoLineSave(db, line); err != nil {
		bubaoLineMu.Unlock()
		t.Fatal(err)
	}
	bubaoLineMu.Unlock()

	first, err := app.bubaoLineAutoWriteBrief("line-auto", 0, "自动整理的口径")
	if err != nil {
		t.Fatal(err)
	}
	if first.Conflict || first.Skipped || first.Line == nil || first.Line.BriefRev != 1 || first.Line.Brief != "自动整理的口径" {
		t.Fatalf("auto first write = %#v", first)
	}
	// 同一个预期版本再写：被拒并返回最新。
	stale, err := app.bubaoLineAutoWriteBrief("line-auto", 0, "旧版本")
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Conflict || stale.Latest == nil || stale.Latest.BriefRev != 1 || stale.Latest.Brief != "自动整理的口径" {
		t.Fatalf("stale auto write = %#v", stale)
	}
	// 自动线没有 manual 标记，后续自动补写可以继续推进。
	second, err := app.bubaoLineAutoWriteBrief("line-auto", 1, strings.Repeat("长", 900))
	if err != nil {
		t.Fatal(err)
	}
	if second.Line == nil || second.Line.BriefRev != 2 {
		t.Fatalf("second auto write = %#v", second)
	}
	if n := len([]rune(second.Line.Brief)); n > bubaoLineBriefMaxRunes {
		t.Fatalf("auto brief length = %d, want <= %d", n, bubaoLineBriefMaxRunes)
	}
}

func TestBubaoLineDispatchInjectsBriefAndAssignsAutomatically(t *testing.T) {
	app, got := newBubaoLineTaskApp(t)
	work := filepath.Join(t.TempDir(), "line-project")
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{
		Name: "接口重构", Projects: []string{work}, Brief: "统一鉴权与错误码。",
	})
	if err != nil {
		t.Fatal(err)
	}
	var seenReq bubaoLineClassifyRequest
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		seenReq = req
		return bubaoLineClassifyDecision{Action: "pick", LineID: line.ID}, nil
	})
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "接口重构第一期", Prompt: "把鉴权中间件改完", Mode: "coding", WorkingDir: work, Location: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seenReq.Candidates) != 1 || seenReq.Candidates[0].ID != line.ID {
		t.Fatalf("candidates = %#v", seenReq.Candidates)
	}
	if !strings.HasPrefix(got.Prompt, "把鉴权中间件改完") {
		t.Fatalf("user prompt must stay first: %q", got.Prompt)
	}
	if !strings.Contains(got.Prompt, "【工作线简报 · 接口重构】") || !strings.Contains(got.Prompt, "统一鉴权与错误码。") {
		t.Fatalf("brief not injected: %q", got.Prompt)
	}
	if strings.Contains(got.Prompt, "事项") {
		t.Fatalf("retired term leaked into prompt: %q", got.Prompt)
	}
	if result["line_id"] != line.ID || result["line_name"] != "接口重构" || result["line_brief_applied"] != true {
		t.Fatalf("result line fields = %#v", result)
	}
	lines := app.BubaoLines()
	if lines[0].TaskCount != 1 || len(lines[0].TaskPaths) != 1 || !strings.Contains(lines[0].TaskPaths[0], "line-task") {
		t.Fatalf("auto assignment missing: %#v", lines[0])
	}
}

func TestBubaoLineAutoAssignFailureDoesNotBlockDispatch(t *testing.T) {
	app, got := newBubaoLineTaskApp(t)
	work := filepath.Join(t.TempDir(), "line-project")
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "接口重构", Projects: []string{work}})
	if err != nil {
		t.Fatal(err)
	}
	_ = line
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{}, errors.New("model timeout")
	})
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "接口重构第一期", Prompt: "原话原样", Mode: "coding", WorkingDir: work, Location: "local",
	})
	if err != nil {
		t.Fatalf("classification failure must not block dispatch: %v", err)
	}
	if got.Prompt != "原话原样" {
		t.Fatalf("prompt must stay unchanged: %q", got.Prompt)
	}
	if _, ok := result["line_id"]; ok {
		t.Fatalf("failed classification must stay unclassified: %#v", result)
	}
	if lines := app.BubaoLines(); lines[0].TaskCount != 0 {
		t.Fatalf("failed classification must not assign: %#v", lines[0])
	}
	// 没有候选（无模型 / none）也不阻断，任务标未归类。
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{Action: "none"}, nil
	})
	result, err = app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "毫不相干的事", Prompt: "原话原样", Mode: "chat", Location: "local",
	})
	if err != nil {
		t.Fatalf("none decision must not block dispatch: %v", err)
	}
	if _, ok := result["line_id"]; ok {
		t.Fatalf("none decision must stay unclassified: %#v", result)
	}
}

func TestBubaoLineAutoCreateDedupesAndValidates(t *testing.T) {
	app, got := newBubaoLineTaskApp(t)
	work := filepath.Join(t.TempDir(), "line-project")
	if _, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "已有线", Projects: []string{work}}); err != nil {
		t.Fatal(err)
	}
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{Action: "new", Name: "接口重构", Goal: "统一接口", Brief: "先改鉴权。", LineID: "made-up"}, nil
	})
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "接口重构", Prompt: "改接口", Mode: "coding", WorkingDir: work, Location: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result["line_name"] != "接口重构" {
		t.Fatalf("auto-created line result = %#v", result)
	}
	if !strings.Contains(got.Prompt, "【工作线简报 · 接口重构】") || !strings.Contains(got.Prompt, "先改鉴权。") {
		t.Fatalf("auto line brief not injected: %q", got.Prompt)
	}
	lines := app.BubaoLines()
	if len(lines) != 2 {
		t.Fatalf("auto line must be created once: %#v", lines)
	}
	var created *BubaoLineView
	for i := range lines {
		if lines[i].Name == "接口重构" {
			created = &lines[i]
		}
	}
	if created == nil || len(created.ManualFields) != 0 {
		t.Fatalf("auto-created line must not carry manual flags: %#v", created)
	}
	if created.BriefRev != 1 || created.Brief != "先改鉴权。" {
		t.Fatalf("auto line brief = %#v", created)
	}

	// 再次新建同名：去重，落回已有工作线，不产生第三条。
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{Action: "new", Name: "接口重构"}, nil
	})
	result, err = app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "接口重构二期", Prompt: "继续", Mode: "coding", WorkingDir: work, Location: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result["line_id"] != created.ID {
		t.Fatalf("duplicate name must reuse existing line: %#v", result)
	}
	if lines := app.BubaoLines(); len(lines) != 2 {
		t.Fatalf("duplicate name created another line: %#v", lines)
	}

	// 名字带退役词：宿主拒绝新建，任务仍派发成功，保持未归类。
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{Action: "new", Name: "事项集中营"}, nil
	})
	result, err = app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "另一件事", Prompt: "做", Mode: "chat", Location: "local",
	})
	if err != nil {
		t.Fatalf("invalid new name must not block dispatch: %v", err)
	}
	if _, ok := result["line_id"]; ok {
		t.Fatalf("invalid new name must stay unclassified: %#v", result)
	}
}

func TestBubaoLinePickOnlyFromCandidatesAndManualWins(t *testing.T) {
	app, _ := newBubaoLineTaskApp(t)
	work := filepath.Join(t.TempDir(), "line-project")
	lineA, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "接口重构", Projects: []string{work}, Brief: "A 简报"})
	if err != nil {
		t.Fatal(err)
	}
	lineB, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "发布准备"})
	if err != nil {
		t.Fatal(err)
	}
	// 模型不能挑候选之外的线：lineB 不在候选里，返回 pick 不生效。
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{Action: "pick", LineID: lineB.ID}, nil
	})
	result, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "接口重构二期", Prompt: "继续", Mode: "coding", WorkingDir: work, Location: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := result["line_id"]; ok {
		t.Fatalf("pick outside candidates must be ignored: %#v", result)
	}

	// 手动改挂到 lineB 之后：自动归类（lineA）不得覆盖手动归属。
	taskPath := "D:/work/tasks/line-task"
	if _, err := app.BubaoLineAssignTask(BubaoLineAssignRequest{LineID: lineB.ID, TaskPath: taskPath}); err != nil {
		t.Fatal(err)
	}
	withBubaoLineClassifier(t, func(ctx context.Context, a *App, req bubaoLineClassifyRequest) (bubaoLineClassifyDecision, error) {
		return bubaoLineClassifyDecision{Action: "pick", LineID: lineA.ID}, nil
	})
	if _, err := app.BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "接口重构三期", Prompt: "继续", Mode: "coding", WorkingDir: work, Location: "local",
	}); err != nil {
		t.Fatal(err)
	}
	lines := app.BubaoLines()
	for _, line := range lines {
		if line.ID == lineB.ID && line.TaskCount != 1 {
			t.Fatalf("manual assignment must win and stay put: %#v", line)
		}
		if line.ID == lineA.ID && line.TaskCount != 0 {
			t.Fatalf("auto assignment must not overwrite manual one: %#v", line)
		}
	}
	// 移出再挂回 lineA。
	if _, err := app.BubaoLineAssignTask(BubaoLineAssignRequest{TaskPath: taskPath}); err != nil {
		t.Fatal(err)
	}
	lines = app.BubaoLines()
	for _, line := range lines {
		if line.ID == lineB.ID && line.TaskCount != 0 {
			t.Fatalf("unassign failed: %#v", line)
		}
	}
}

func TestBubaoLineBriefInjectionCapsAt800Runes(t *testing.T) {
	long := strings.Repeat("口", 1000)
	section := bubaoLineBriefSection("长简报", long)
	if !strings.Contains(section, "用户当前这句话永远优先") {
		t.Fatalf("brief section must state precedence: %q", section)
	}
	idx := strings.Index(section, "\n")
	body := ""
	if idx >= 0 {
		body = strings.TrimSpace(section[strings.Index(section, "）")+len("）"):])
	}
	if n := len([]rune(body)); n > bubaoLineBriefMaxRunes {
		t.Fatalf("injected brief length = %d, want <= %d", n, bubaoLineBriefMaxRunes)
	}
	prompt := bubaoLineApplyBriefToPrompt("用户原话", "长简报", long)
	if !strings.HasPrefix(prompt, "用户原话") {
		t.Fatalf("user prompt must lead: %q", prompt)
	}
	if strings.Contains(prompt, "事项") {
		t.Fatal("brief section must not contain retired term")
	}
	if empty := bubaoLineApplyBriefToPrompt("原样", "空简报", "   "); empty != "原样" {
		t.Fatalf("empty brief must not change prompt: %q", empty)
	}
}

func TestBubaoLineMaterialsIndexChecksExistence(t *testing.T) {
	app := newBubaoLineApp(t)
	line, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "接口重构"})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(file, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	taskPath := "D:/work/tasks/line-task"
	if _, err := app.BubaoLineAssignTask(BubaoLineAssignRequest{LineID: line.ID, TaskPath: taskPath}); err != nil {
		t.Fatal(err)
	}
	app.bubaoLineRecordTaskMaterials(taskPath, []map[string]any{
		{"name": "report.pdf", "path": file},
		{"name": "remote.png", "path": "/remote/only.png", "remote": true},
	})
	// 重启后资料索引仍在（只存索引）。
	restarted := &App{testHomeDir: app.testHomeDir}
	lines := restarted.BubaoLines()
	if len(lines) != 1 || len(lines[0].Materials) != 2 {
		t.Fatalf("materials = %#v", lines)
	}
	byName := map[string]BubaoLineMaterial{}
	for _, material := range lines[0].Materials {
		byName[material.FileName] = material
	}
	if !byName["report.pdf"].Exists || byName["report.pdf"].TaskPath == "" {
		t.Fatalf("local material must exist: %#v", byName["report.pdf"])
	}
	if !byName["remote.png"].Exists || !byName["remote.png"].Remote {
		t.Fatalf("remote material is not locally checkable: %#v", byName["remote.png"])
	}
	// 文件被删：标已失效，整条索引不崩。
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	lines = app.BubaoLines()
	if len(lines) != 1 || len(lines[0].Materials) != 2 {
		t.Fatalf("materials after delete = %#v", lines)
	}
	for _, material := range lines[0].Materials {
		if material.FileName == "report.pdf" && material.Exists {
			t.Fatalf("deleted material must be marked missing: %#v", material)
		}
	}
}

func TestBubaoLineCandidateMatchingAndParse(t *testing.T) {
	workA := "D:/work/projects/龙芯"
	lines := []BubaoLine{
		{ID: "l1", Name: "接口重构", Status: bubaoLineStatusActive, Projects: []string{workA}},
		{ID: "l2", Name: "发布准备", Status: bubaoLineStatusActive, Projects: []string{"D:/work/projects/Q4"}},
		{ID: "l3", Name: "归档线", Status: bubaoLineStatusArchived, Projects: []string{workA}},
	}
	got := bubaoLineCandidateLines(lines, "接口重构二期", "继续改", workA)
	if len(got) != 1 || got[0].ID != "l1" {
		t.Fatalf("candidates by project/name = %#v", got)
	}
	if none := bubaoLineCandidateLines(lines, "毫不相干", "没有关系", "D:/work/other"); len(none) != 0 {
		t.Fatalf("unrelated task candidates = %#v", none)
	}

	decision, err := bubaoParseLineClassify("好的：{\"action\":\"NEW\",\"name\":\"接口重构\",\"brief\":\"x\"}")
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != "new" || decision.Name != "接口重构" {
		t.Fatalf("parsed decision = %#v", decision)
	}
	unknown, err := bubaoParseLineClassify("{\"action\":\"drop\"}")
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Action != "none" {
		t.Fatalf("unknown action must degrade to none: %#v", unknown)
	}
}

func TestBubaoLineUpdateManualFieldsAndArchive(t *testing.T) {
	app := newBubaoLineApp(t)
	view, err := app.BubaoLineCreate(BubaoLineCreateRequest{Name: "接口重构"})
	if err != nil {
		t.Fatal(err)
	}
	newName := "接口重构二期"
	newGoal := "统一接口层"
	projects := []string{filepath.Join(t.TempDir(), "p1")}
	updated, err := app.BubaoLineUpdate(BubaoLinePatch{
		ID: view.ID, Name: &newName, Goal: &newGoal, Projects: &projects,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Line == nil || updated.Line.Name != newName || updated.Line.Goal != newGoal || len(updated.Line.Projects) != 1 {
		t.Fatalf("updated = %#v", updated.Line)
	}
	for _, field := range []string{bubaoLineManualName, bubaoLineManualGoal, bubaoLineManualProjects} {
		if !bubaoLineHasManual(updated.Line.ManualFields, field) {
			t.Fatalf("field %s not marked manual: %#v", field, updated.Line.ManualFields)
		}
	}
	archived := bubaoLineStatusArchived
	after, err := app.BubaoLineUpdate(BubaoLinePatch{ID: view.ID, Status: &archived})
	if err != nil {
		t.Fatal(err)
	}
	if after.Line == nil || after.Line.Status != archived {
		t.Fatalf("archive = %#v", after.Line)
	}
}
