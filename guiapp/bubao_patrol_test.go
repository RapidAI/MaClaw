package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	coreconfig "github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

func stubBubaoPatrolHook[T any](t *testing.T, target *T, replacement T) {
	t.Helper()
	prev := *target
	*target = replacement
	t.Cleanup(func() { *target = prev })
}

func withBubaoPatrolNow(t *testing.T, at time.Time) {
	t.Helper()
	prev := bubaoPatrolNow
	bubaoPatrolNow = func() time.Time { return at }
	t.Cleanup(func() { bubaoPatrolNow = prev })
}

type bubaoPatrolFixture struct {
	app       *App
	emits     []map[string]any
	llmCalls  int
	llmInputs []string
	creates   []BubaoCreateTaskOptions
	sends     [][2]string
	answer    string
}

func newBubaoPatrolFixture(t *testing.T, mode string) *bubaoPatrolFixture {
	t.Helper()
	app, _ := newBubaoTestApp(t)
	fx := &bubaoPatrolFixture{app: app}
	origRefresh := bubaoProfileRefreshFn
	bubaoProfileRefreshFn = func(*App) {}
	t.Cleanup(func() { bubaoProfileRefreshFn = origRefresh })

	stubBubaoPatrolHook(t, &bubaoPatrolTasksHook, func(a *App, limit int) []ProjectSearchResult {
		return []ProjectSearchResult{
			{ID: "row-a", Name: "甲任务", ProjectPath: "D:/t/alpha", LastActivity: "2026-12-15T08:30:00+08:00"},
			{ID: "row-b", Name: "乙任务", ProjectPath: "D:/t/beta", LastActivity: "2026-12-15T08:10:00+08:00"},
		}
	})
	stubBubaoPatrolHook(t, &bubaoPatrolProgressHook, func(ctx context.Context, a *App, projectPath string) (BubaoTaskProgressView, error) {
		if projectPath == "D:/t/alpha" {
			return BubaoTaskProgressView{
				ProjectPath: projectPath, TaskID: "task-42", Name: "甲任务", Status: "running",
				Current:    BubaoTaskProgressCurrent{Kind: "tool", Text: "正在编译模块 X"},
				StepCounts: &BubaoTaskProgressStepCounts{Total: 4, Done: 1, Running: 1, Pending: 2},
			}, nil
		}
		return BubaoTaskProgressView{ProjectPath: projectPath}, errors.New("读取失败")
	})
	stubBubaoPatrolHook(t, &bubaoPatrolProjectsHook, func(a *App) ([]BubaoProfileProject, string) {
		return []BubaoProfileProject{{Name: "甲项目", Path: "D:/t/alpha", Kind: "coding_dev", LastActivity: "2026-12-15T08:00:00+08:00"}}, ""
	})
	stubBubaoPatrolHook(t, &bubaoPatrolLinesHook, func(a *App) []BubaoLineView {
		return []BubaoLineView{{ID: "line-1", Name: "贪吃蛇线", TaskPaths: []string{"D:/t/alpha"}, Projects: []string{"D:/t/alpha"}}}
	})
	stubBubaoPatrolHook(t, &bubaoPatrolIncidentsHook, func(a *App) []BubaoIncident {
		return []BubaoIncident{
			{ID: "inc-1", Kind: "task_failed", Target: "D:/t/alpha", Title: "任务反复失败", Detail: "连续 3 次失败", Status: bubaoIncidentStatusOpen, Attempts: 3, FirstAt: "2026-12-15T07:00:00+08:00", LastAt: "2026-12-15T08:50:00+08:00"},
			{ID: "inc-old", Kind: "task_failed", Target: "D:/t/beta", Title: "旧问题", Status: bubaoIncidentStatusResolved, Attempts: 1},
		}
	})
	stubBubaoPatrolHook(t, &bubaoPatrolGoalHook, func(projectPath string) string {
		if projectPath == "D:/t/alpha" {
			return "把贪吃蛇做出来"
		}
		return ""
	})
	stubBubaoPatrolHook(t, &bubaoPatrolLLMConfigHook, func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://stub.local/v1", Model: "stub-model"}, true
	})
	stubBubaoPatrolHook(t, &bubaoPatrolFallbackLLMConfigHook, func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	})
	stubBubaoPatrolHook(t, &bubaoPatrolAskLLMHook, func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client) (string, error) {
		fx.llmCalls++
		if len(messages) >= 2 {
			if m, ok := messages[1].(map[string]string); ok {
				fx.llmInputs = append(fx.llmInputs, m["content"])
			}
		}
		if strings.TrimSpace(fx.answer) == "" {
			return `{"observations":[],"suggestions":[]}`, nil
		}
		return fx.answer, nil
	})
	stubBubaoPatrolHook(t, &bubaoPatrolEmitHook, func(a *App, payload map[string]any) {
		fx.emits = append(fx.emits, payload)
	})
	stubBubaoPatrolHook(t, &bubaoPatrolCreateTaskHook, func(a *App, opts BubaoCreateTaskOptions) (map[string]any, error) {
		fx.creates = append(fx.creates, opts)
		return map[string]any{"task_id": "created-1", "name": opts.Name}, nil
	})
	stubBubaoPatrolHook(t, &bubaoPatrolSendCommandHook, func(a *App, projectPath, command string) (map[string]any, error) {
		fx.sends = append(fx.sends, [2]string{projectPath, command})
		return map[string]any{"task_id": "task-42", "project_path": projectPath}, nil
	})
	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_patrol_config": map[string]interface{}{
		"enabled": true, "mode": mode, "cadence": "daily@09:00", "scope": "all",
	}}); err != nil {
		t.Fatalf("PatchConfigFields patrol: %v", err)
	}
	return fx
}

const bubaoPatrolTestAnswer = `{"observations":[{"text":"甲任务正在编译模块 X，卡在步骤 2","taskId":"row-a"},{"text":"没调查过的项目也来一句","projectName":"不存在项目"},{"text":"建议你进一步探索","projectName":"甲项目"}],"suggestions":[{"kind":"new_task","name":"给模块 X 补测试","goal":"给模块 X 补单元测试","projectName":"甲项目"},{"kind":"adjust_task","taskId":"row-a","command":"先修编译错误"},{"kind":"new_task","name":"乱开一个","goal":"随便做点","projectName":"不存在项目"}]}`

func TestBubaoPatrolConfigStructuredPatchAndScheduleSync(t *testing.T) {
	meta, ok := bubaoConfigSchemaFieldMap()["bubao_patrol_config"]
	if !ok {
		t.Fatal("bubao_patrol_config missing from reflected schema")
	}
	if meta.Type != "object" || !meta.Mutable || meta.Secret || meta.RestartRequired {
		t.Fatalf("schema metadata = %+v", meta)
	}
	if meta.Scope != coreconfig.AppConfigScopeGUIOnly || meta.Title == "" || meta.Description == "" || meta.HeadlessSupport || meta.UserWebVisible {
		t.Fatalf("schema ownership/labels = %+v", meta)
	}
	if coreconfig.IsAvailableInMaClawSrv("bubao_patrol_config") || coreconfig.IsUserWebVisibleField("bubao_patrol_config") {
		t.Fatal("bubao_patrol_config is a desktop workbench setting")
	}
	if !bubaoConfigFieldPatchable("bubao_patrol_config") || !schemaConfigStructuredSwitchKeys["bubao_patrol_config"] {
		t.Fatal("structured switch registration and patchable flag must be paired")
	}

	app, _ := newBubaoTestApp(t)
	mgr, err := scheduler.NewManager(filepath.Join(t.TempDir(), "scheduled_tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Stop)
	app.scheduledTaskManager = mgr
	origRefresh := bubaoProfileRefreshFn
	bubaoProfileRefreshFn = func(*App) {}
	t.Cleanup(func() { bubaoProfileRefreshFn = origRefresh })

	if loaded, err := app.LoadConfig(); err != nil {
		t.Fatal(err)
	} else if loaded.BubaoPatrolConfig.Enabled {
		t.Fatal("patrol must be off by default")
	}

	badCases := []struct {
		name  string
		value map[string]interface{}
		want  string
	}{
		{"mode", map[string]interface{}{"mode": "spy"}, "observe|suggest|confirm_dispatch"},
		{"cadence", map[string]interface{}{"cadence": "weekly"}, "daily@HH:MM"},
		{"scope", map[string]interface{}{"scope": "teams"}, "all|projects|lines"},
		{"projects-empty", map[string]interface{}{"scope": "projects"}, "requires projects"},
		{"lines-empty", map[string]interface{}{"scope": "lines"}, "requires lines"},
	}
	for _, bc := range badCases {
		if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_patrol_config": bc.value}); err == nil || !strings.Contains(err.Error(), bc.want) {
			t.Fatalf("invalid %s patch must be rejected, err = %v", bc.name, err)
		}
	}
	if loaded, _ := app.LoadConfig(); loaded.BubaoPatrolConfig.Enabled {
		t.Fatal("rejected patches must not persist")
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("disabled patrol must not create a schedule: %+v", mgr.List())
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_patrol_config": map[string]interface{}{
		"enabled": true, "mode": "confirm_dispatch", "cadence": "daily@09:00", "scope": "all",
		"last_run_at": "2026-12-15T08:00:00+08:00", "last_fact_key": "fact-1",
	}}); err != nil {
		t.Fatalf("PatchConfigFields(enable): %v", err)
	}
	tasks := mgr.List()
	if len(tasks) != 1 || tasks[0].Kind != bubaoPatrolTaskKind || tasks[0].Action != bubaoPatrolTaskAction ||
		tasks[0].Name != bubaoPatrolTaskName || tasks[0].Hour != 9 || tasks[0].Minute != 0 ||
		tasks[0].TaskType != scheduler.TaskTypeReminder || tasks[0].Status != "active" {
		t.Fatalf("patrol schedule = %+v", tasks)
	}
	if saved, _ := app.LoadConfig(); saved.BubaoPatrolConfig.Cadence != "daily@09:00" || saved.BubaoPatrolConfig.LastFactKey != "fact-1" || saved.BubaoPatrolConfig.LastRunAt != "2026-12-15T08:00:00+08:00" {
		t.Fatalf("saved config = %+v", saved.BubaoPatrolConfig)
	}

	// 改节奏与补跑策略：仍是一条调度项，Kind 不变，TaskType 由补跑开关决定；
	// 省略 last_run_at/last_fact_key 时沿用上一次的去重键。
	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_patrol_config": map[string]interface{}{
		"enabled": true, "mode": "suggest", "cadence": "every 3 h", "scope": "all", "catch_up_on_startup": true,
	}}); err != nil {
		t.Fatalf("PatchConfigFields(every 3h): %v", err)
	}
	tasks = mgr.List()
	if len(tasks) != 1 || tasks[0].Kind != bubaoPatrolTaskKind || tasks[0].IntervalMinutes != 180 || tasks[0].TaskType != scheduler.TaskTypeProcess {
		t.Fatalf("updated patrol schedule = %+v", tasks)
	}
	if saved, _ := app.LoadConfig(); saved.BubaoPatrolConfig.LastRunAt != "2026-12-15T08:00:00+08:00" || saved.BubaoPatrolConfig.LastFactKey != "fact-1" {
		t.Fatalf("checkpoint lost on save: %+v", saved.BubaoPatrolConfig)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_patrol_config": map[string]interface{}{
		"enabled": true, "mode": "suggest", "cadence": "every 3 h", "scope": "projects", "projects": []string{"D:/t/alpha"},
	}}); err != nil {
		t.Fatalf("PatchConfigFields(projects): %v", err)
	}
	if saved, _ := app.LoadConfig(); saved.BubaoPatrolConfig.Scope != "projects" || len(saved.BubaoPatrolConfig.Projects) != 1 || saved.BubaoPatrolConfig.Projects[0] != "D:/t/alpha" {
		t.Fatalf("scope projects = %+v", saved.BubaoPatrolConfig)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_patrol_config": map[string]interface{}{"enabled": false}}); err != nil {
		t.Fatalf("PatchConfigFields(disable): %v", err)
	}
	for _, task := range mgr.List() {
		if task.Kind == bubaoPatrolTaskKind {
			t.Fatalf("disabled patrol still has schedule: %+v", task)
		}
	}
}

func TestBubaoPatrolConfigUnmarshalCompatibility(t *testing.T) {
	var cfg corelib.BubaoPatrolConfig
	if err := json.Unmarshal([]byte(`{"enabled":true,"mode":"suggest","cadence":"every 2 小时","scope":["甲项目","乙项目"],"catchUpOnStartup":true,"lastRunAt":"2026-12-15T08:00:00+08:00","lastFactKey":"k1"}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.Mode != "suggest" || cfg.Scope != "projects" || len(cfg.Projects) != 2 ||
		!cfg.CatchUpOnStartup || cfg.LastRunAt != "2026-12-15T08:00:00+08:00" || cfg.LastFactKey != "k1" {
		t.Fatalf("unmarshaled patrol = %+v", cfg)
	}
}

func TestBubaoPatrolCadenceParsing(t *testing.T) {
	spec, err := bubaoPatrolParseCadence("daily@09:05")
	if err != nil || spec.Kind != "daily" || spec.Hour != 9 || spec.Minute != 5 {
		t.Fatalf("daily spec = %+v err=%v", spec, err)
	}
	spec, err = bubaoPatrolParseCadence("every 3 小时")
	if err != nil || spec.Kind != "every" || spec.IntervalMinutes != 180 {
		t.Fatalf("every spec = %+v err=%v", spec, err)
	}
	if bubaoPatrolDailyCallCap(spec) != 8 {
		t.Fatalf("call cap = %d", bubaoPatrolDailyCallCap(spec))
	}
	if _, err := bubaoPatrolParseCadence("every 25 h"); err == nil {
		t.Fatal("every 25 h must be rejected")
	}
	if _, err := bubaoPatrolParseCadence("weekly"); err == nil {
		t.Fatal("weekly must be rejected")
	}
	day := time.Date(2026, 12, 15, 9, 30, 0, 0, time.Local)
	if a, b := bubaoPatrolSlotKey(day, spec), bubaoPatrolSlotKey(day.Add(20*time.Minute), spec); a != b || a == "" {
		t.Fatalf("same interval slot differs: %q vs %q", a, b)
	}
	if next := bubaoPatrolSlotKey(day.Add(3*time.Hour), spec); next == bubaoPatrolSlotKey(day, spec) {
		t.Fatalf("next interval slot should differ: %q", next)
	}
}

func TestBubaoPatrolCollectFiltersScopeAndRecordsUnreadable(t *testing.T) {
	fx := newBubaoPatrolFixture(t, "observe")
	allCfg := corelib.BubaoPatrolConfig{Scope: bubaoPatrolScopeAll, Mode: bubaoPatrolModeObserve, Cadence: "daily@09:00"}
	survey := fx.app.bubaoPatrolCollect(context.Background(), allCfg, time.Time{})
	if len(survey.Tasks) != 2 {
		t.Fatalf("survey tasks = %+v", survey.Tasks)
	}
	var alpha, beta bubaoPatrolTaskFact
	for _, task := range survey.Tasks {
		switch task.Name {
		case "甲任务":
			alpha = task
		case "乙任务":
			beta = task
		}
	}
	if alpha.Status != "running" || !strings.Contains(alpha.ProgressBrief, "正在编译模块 X") ||
		!strings.Contains(alpha.ProgressBrief, "步骤") || alpha.Goal != "把贪吃蛇做出来" {
		t.Fatalf("alpha fact = %+v", alpha)
	}
	if len(alpha.IncidentLines) != 1 || !strings.Contains(alpha.IncidentLines[0], "次数 3") {
		t.Fatalf("alpha incidents = %+v", alpha.IncidentLines)
	}
	if !beta.Unreadable || beta.ReadError == "" {
		t.Fatalf("beta fact = %+v", beta)
	}
	if !strings.Contains(survey.FactSheet, "读不到任务「乙任务」的进度") {
		t.Fatalf("fact sheet lacks unreadable note:\n%s", survey.FactSheet)
	}
	if !strings.Contains(survey.FactSheet, "把贪吃蛇做出来") || !strings.Contains(survey.FactSheet, "任务反复失败") {
		t.Fatalf("fact sheet lacks goal/incident:\n%s", survey.FactSheet)
	}
	if len(survey.Incidents) != 1 || survey.Incidents[0].ID != "inc-1" {
		t.Fatalf("incidents = %+v", survey.Incidents)
	}

	surveyProjects := fx.app.bubaoPatrolCollect(context.Background(), corelib.BubaoPatrolConfig{
		Scope: bubaoPatrolScopeProjects, Projects: []string{"D:/t/alpha"}, Mode: bubaoPatrolModeObserve, Cadence: "daily@09:00",
	}, time.Time{})
	if len(surveyProjects.Tasks) != 1 || surveyProjects.Tasks[0].Name != "甲任务" {
		t.Fatalf("projects scope tasks = %+v", surveyProjects.Tasks)
	}
	if len(surveyProjects.Projects) != 1 || surveyProjects.Projects[0].Name != "甲项目" {
		t.Fatalf("projects scope projects = %+v", surveyProjects.Projects)
	}
	if len(surveyProjects.Incidents) != 1 || surveyProjects.Incidents[0].ID != "inc-1" {
		t.Fatalf("projects scope incidents = %+v", surveyProjects.Incidents)
	}

	surveyLines := fx.app.bubaoPatrolCollect(context.Background(), corelib.BubaoPatrolConfig{
		Scope: bubaoPatrolScopeLines, Lines: []string{"line-1"}, Mode: bubaoPatrolModeObserve, Cadence: "daily@09:00",
	}, time.Time{})
	if len(surveyLines.Tasks) != 1 || surveyLines.Tasks[0].Name != "甲任务" {
		t.Fatalf("lines scope tasks = %+v", surveyLines.Tasks)
	}
}

func TestBubaoPatrolValidateAnswerWhitelist(t *testing.T) {
	survey := bubaoPatrolSurvey{
		TaskByID: map[string]bubaoPatrolTaskFact{
			"row-a":          {ID: "row-a", TaskID: "task-42", ProjectPath: "D:/t/alpha", Name: "甲任务", Status: "running"},
			"task-42":        {ID: "row-a", TaskID: "task-42", ProjectPath: "D:/t/alpha", Name: "甲任务", Status: "running"},
			"d:/t/alpha":     {ID: "row-a", TaskID: "task-42", ProjectPath: "D:/t/alpha", Name: "甲任务", Status: "running"},
		},
		ProjectByName: map[string]BubaoProfileProject{
			"甲项目": {Name: "甲项目", Path: "D:/t/alpha"},
		},
	}
	answer := bubaoPatrolAnswerWire{
		Observations: []bubaoPatrolObservationWire{
			{Text: "甲任务正在编译模块 X", TaskID: "row-a"},
			{Text: "甲任务状态 running，现在在编译", TaskID: "task-42"},
			{Text: "没出现过的任务在跑", TaskID: "row-unknown"},
			{Text: "甲项目里有旧产出", ProjectName: "甲项目"},
			{Text: "建议你进一步探索", ProjectName: "甲项目"},
		},
		Suggestions: []bubaoPatrolSuggestionWire{
			{Kind: "new_task", Name: "补测试", Goal: "给模块 X 补单元测试", ProjectName: "甲项目"},
			{Kind: "new_task", Name: "乱开", Goal: "随便做点", ProjectName: "未调查项目"},
			{Kind: "adjust_task", TaskID: "row-a", Command: "先修编译错误"},
			{Kind: "adjust_task", TaskID: "row-unknown", Command: "不可能的任务"},
			{Kind: "delete_task", TaskID: "row-a", Command: "删掉"},
		},
	}
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	observations, suggestions := bubaoPatrolValidateAnswer(answer, survey, now)
	if len(observations) != 3 {
		t.Fatalf("observations = %+v", observations)
	}
	if len(suggestions) != 2 {
		t.Fatalf("suggestions = %+v", suggestions)
	}
	if suggestions[0].Kind != "new_task" || suggestions[0].ProjectPath != "D:/t/alpha" ||
		suggestions[0].Status != bubaoPatrolSuggestionPending || suggestions[0].ID == "" {
		t.Fatalf("new_task suggestion = %+v", suggestions[0])
	}
	adj := suggestions[1]
	if adj.Kind != "adjust_task" || adj.TaskID != "task-42" || adj.TaskPath != "D:/t/alpha" || adj.TaskName != "甲任务" ||
		adj.Name != "甲任务" || adj.Command != "先修编译错误" || adj.Goal != "先修编译错误" {
		t.Fatalf("adjust_task suggestion = %+v", adj)
	}

	var many bubaoPatrolAnswerWire
	for i := 0; i < 9; i++ {
		many.Observations = append(many.Observations, bubaoPatrolObservationWire{Text: fmt.Sprintf("甲任务 第 %d 件事", i), TaskID: "row-a"})
	}
	for i := 0; i < 7; i++ {
		many.Suggestions = append(many.Suggestions, bubaoPatrolSuggestionWire{Kind: "new_task", Name: fmt.Sprintf("新任务 %d", i), Goal: fmt.Sprintf("目标 %d", i), ProjectName: "甲项目"})
	}
	for i := 0; i < 10; i++ {
		many.Suggestions = append(many.Suggestions, bubaoPatrolSuggestionWire{Kind: "adjust_task", TaskID: "row-a", Command: fmt.Sprintf("调整 %d", i)})
	}
	obsCap, sugCap := bubaoPatrolValidateAnswer(many, survey, now)
	if len(obsCap) != bubaoPatrolMaxObservations {
		t.Fatalf("obs cap = %d", len(obsCap))
	}
	newN, adjN := 0, 0
	for _, s := range sugCap {
		switch s.Kind {
		case "new_task":
			newN++
		case "adjust_task":
			adjN++
		}
	}
	if newN != bubaoPatrolMaxNewTasks || adjN != bubaoPatrolMaxAdjustTasks {
		t.Fatalf("suggestion caps new=%d adjust=%d", newN, adjN)
	}
}

func TestBubaoPatrolRunDedupsAndOnlyEmitsReport(t *testing.T) {
	fx := newBubaoPatrolFixture(t, "confirm_dispatch")
	fx.answer = bubaoPatrolTestAnswer
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	withBubaoPatrolNow(t, now)
	task := &scheduler.ScheduledTask{ID: "task-patrol-1", Name: bubaoPatrolTaskName, Kind: bubaoPatrolTaskKind}
	if _, err := fx.app.bubaoRunPatrol(context.Background(), task); err != nil {
		t.Fatalf("first patrol: %v", err)
	}
	if fx.llmCalls != 1 {
		t.Fatalf("llm calls = %d", fx.llmCalls)
	}
	if len(fx.emits) != 1 {
		t.Fatalf("emits = %+v", fx.emits)
	}
	payload := fx.emits[0]
	if payload["reason"] != "patrol" || payload["project_path"] != bubaoPatrolReportPath ||
		payload["name"] != bubaoPatrolTaskName || payload["patrol_mode"] != bubaoPatrolModeConfirmDispatch ||
		payload["patrol_prompt"] != bubaoPatrolPromptVersion ||
		payload["run_id"] != "patrol:task-patrol-1:2026-12-15" {
		t.Fatalf("payload = %+v", payload)
	}
	conclusion, _ := payload["conclusion"].(string)
	if !strings.Contains(conclusion, "甲任务") {
		t.Fatalf("conclusion must name the task: %q", conclusion)
	}
	suggestions, _ := payload["patrol_suggestions"].([]BubaoPatrolSuggestion)
	if len(suggestions) != 2 {
		t.Fatalf("payload suggestions = %+v", payload["patrol_suggestions"])
	}
	if suggestions[0].Kind != "new_task" || suggestions[0].ProjectName != "甲项目" || suggestions[0].ProjectPath != "D:/t/alpha" {
		t.Fatalf("new_task suggestion = %+v", suggestions[0])
	}
	if suggestions[1].Kind != "adjust_task" || suggestions[1].TaskID != "task-42" || suggestions[1].TaskName != "甲任务" || suggestions[1].Command != "先修编译错误" {
		t.Fatalf("adjust suggestion = %+v", suggestions[1])
	}
	if len(fx.llmInputs) != 1 {
		t.Fatalf("llm inputs = %+v", fx.llmInputs)
	}
	for _, want := range []string{"甲任务", "正在编译模块 X", "次数 3", "甲项目", "把贪吃蛇做出来", "读不到任务「乙任务」的进度"} {
		if !strings.Contains(fx.llmInputs[0], want) {
			t.Fatalf("fact sheet missing %q:\n%s", want, fx.llmInputs[0])
		}
	}
	if strings.Contains(fx.llmInputs[0], "不存在项目") {
		t.Fatalf("fact sheet must not contain unsurveyed projects:\n%s", fx.llmInputs[0])
	}
	state := fx.app.loadBubaoPatrolState()
	if len(state.Observations) != 1 || !strings.Contains(state.Observations[0], "甲任务") {
		t.Fatalf("state observations = %+v", state.Observations)
	}
	if len(state.Suggestions) != 2 || state.Suggestions[0].Status != bubaoPatrolSuggestionPending {
		t.Fatalf("state suggestions = %+v", state.Suggestions)
	}
	cfg, err := fx.app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BubaoPatrolConfig.LastFactKey == "" || cfg.BubaoPatrolConfig.LastRunAt != now.Format(time.RFC3339) {
		t.Fatalf("checkpoint = %+v", cfg.BubaoPatrolConfig)
	}
	factKey := cfg.BubaoPatrolConfig.LastFactKey
	if len(fx.creates) != 0 || len(fx.sends) != 0 {
		t.Fatal("patrol must not create tasks or send commands before confirmation")
	}

	// 同样是事实没变：第二天到点也不调模型、不重复报告。
	now2 := now.Add(24 * time.Hour)
	bubaoPatrolNow = func() time.Time { return now2 }
	text, err := fx.app.bubaoRunPatrol(context.Background(), task)
	if err != nil {
		t.Fatalf("second patrol: %v", err)
	}
	if !strings.Contains(text, "事实没有变化") {
		t.Fatalf("second patrol text = %q", text)
	}
	if fx.llmCalls != 1 || len(fx.emits) != 1 {
		t.Fatalf("unchanged facts must not call model or emit again: calls=%d emits=%d", fx.llmCalls, len(fx.emits))
	}
	cfg, _ = fx.app.LoadConfig()
	if cfg.BubaoPatrolConfig.LastFactKey != factKey || cfg.BubaoPatrolConfig.LastRunAt != now2.Format(time.RFC3339) {
		t.Fatalf("unchanged checkpoint = %+v", cfg.BubaoPatrolConfig)
	}

	// 同一时段再触发：直接跳过。
	text, err = fx.app.bubaoRunPatrol(context.Background(), task)
	if err != nil || !strings.Contains(text, "本时段已经巡过场") {
		t.Fatalf("same-slot text=%q err=%v", text, err)
	}
	if fx.llmCalls != 1 || len(fx.emits) != 1 {
		t.Fatalf("same slot must not re-run: calls=%d emits=%d", fx.llmCalls, len(fx.emits))
	}
}

func TestBubaoPatrolConfirmWritesOnlyOnUserGesture(t *testing.T) {
	fx := newBubaoPatrolFixture(t, "confirm_dispatch")
	fx.answer = bubaoPatrolTestAnswer
	incidentPath := fx.app.bubaoIncidentPath()
	if err := os.MkdirAll(filepath.Dir(incidentPath), 0o755); err != nil {
		t.Fatal(err)
	}
	seed, err := json.Marshal(bubaoIncidentFile{Incidents: []BubaoIncident{{
		ID: "inc-1", Kind: "task_failed", Target: "D:/t/alpha", Title: "任务反复失败",
		Status: bubaoIncidentStatusOpen, Attempts: 3, LastAt: "2026-12-15T08:50:00+08:00",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(incidentPath, seed, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	withBubaoPatrolNow(t, now)
	if _, err := fx.app.bubaoRunPatrol(context.Background(), &scheduler.ScheduledTask{ID: "task-patrol-1", Kind: bubaoPatrolTaskKind}); err != nil {
		t.Fatal(err)
	}
	if len(fx.creates) != 0 || len(fx.sends) != 0 {
		t.Fatal("patrol must not write before confirmation")
	}
	state := fx.app.loadBubaoPatrolState()
	if len(state.Suggestions) != 2 {
		t.Fatalf("pending suggestions = %+v", state.Suggestions)
	}
	if openBefore := fx.app.bubaoIncidentList("open", 0); len(openBefore) != 1 {
		t.Fatalf("incident must stay open before confirmation: %+v", openBefore)
	}
	newSug, adjustSug := state.Suggestions[0], state.Suggestions[1]
	res := fx.app.BubaoPatrolConfirm(BubaoPatrolConfirmRequest{SuggestionID: newSug.ID, PermissionMode: "workspace"})
	if !res.OK || res.Status != bubaoPatrolSuggestionConfirmed || len(fx.creates) != 1 {
		t.Fatalf("confirm new_task result = %+v creates=%d", res, len(fx.creates))
	}
	opts := fx.creates[0]
	if opts.Location != "local" || opts.PermissionMode != "workspace" || opts.WorkingDir != "D:/t/alpha" ||
		opts.Mode != "coding_dev" || opts.Name != "给模块 X 补测试" || opts.Prompt != "给模块 X 补单元测试" {
		t.Fatalf("create options = %+v", opts)
	}
	again := fx.app.BubaoPatrolConfirm(BubaoPatrolConfirmRequest{SuggestionID: newSug.ID})
	if !again.OK || len(fx.creates) != 1 || !strings.Contains(again.Reply, "已经办过") {
		t.Fatalf("second confirm = %+v creates=%d", again, len(fx.creates))
	}
	res2 := fx.app.BubaoPatrolConfirm(BubaoPatrolConfirmRequest{SuggestionID: adjustSug.ID, PermissionMode: "workspace"})
	if !res2.OK || len(fx.sends) != 1 {
		t.Fatalf("confirm adjust result = %+v sends=%d", res2, len(fx.sends))
	}
	if fx.sends[0][0] != "D:/t/alpha" || fx.sends[0][1] != "先修编译错误" {
		t.Fatalf("send command = %+v", fx.sends[0])
	}
	if open := fx.app.bubaoIncidentList("open", 0); len(open) != 0 {
		t.Fatalf("confirmed adjustment must resolve the task incident: %+v", open)
	}
	if resolved := fx.app.bubaoIncidentList("resolved", 0); len(resolved) != 1 || resolved[0].ID != "inc-1" {
		t.Fatalf("resolved incidents = %+v", resolved)
	}
	missing := fx.app.BubaoPatrolConfirm(BubaoPatrolConfirmRequest{SuggestionID: "patrol-missing"})
	if missing.OK || !strings.Contains(missing.Reply, "过期") {
		t.Fatalf("missing suggestion result = %+v", missing)
	}
}

func TestBubaoPatrolObserveIsSilentAndSuggestEmitsTextOnly(t *testing.T) {
	answer := `{"observations":[{"text":"甲任务正在编译模块 X，步骤卡住","taskId":"row-a"}],"suggestions":[{"kind":"new_task","name":"补测试","goal":"给模块 X 补测试","projectName":"甲项目"}]}`
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	task := &scheduler.ScheduledTask{ID: "task-patrol-1", Kind: bubaoPatrolTaskKind}

	observe := newBubaoPatrolFixture(t, "observe")
	observe.answer = answer
	withBubaoPatrolNow(t, now)
	text, err := observe.app.bubaoRunPatrol(context.Background(), task)
	if err != nil {
		t.Fatalf("observe patrol: %v", err)
	}
	if len(observe.emits) != 0 {
		t.Fatalf("observe must stay silent: %+v", observe.emits)
	}
	if !strings.Contains(text, "静默") {
		t.Fatalf("observe text = %q", text)
	}
	observeState := observe.app.loadBubaoPatrolState()
	if len(observeState.Observations) != 1 || len(observeState.Suggestions) != 0 {
		t.Fatalf("observe state = %+v", observeState)
	}

	suggest := newBubaoPatrolFixture(t, "suggest")
	suggest.answer = answer
	withBubaoPatrolNow(t, now)
	if _, err := suggest.app.bubaoRunPatrol(context.Background(), task); err != nil {
		t.Fatalf("suggest patrol: %v", err)
	}
	if len(suggest.emits) != 1 {
		t.Fatalf("suggest emits = %+v", suggest.emits)
	}
	payload := suggest.emits[0]
	if payload["reason"] != "patrol" || payload["patrol_mode"] != "suggest" {
		t.Fatalf("suggest payload = %+v", payload)
	}
	if _, exists := payload["patrol_suggestions"]; exists {
		t.Fatalf("suggest mode must not carry confirmable suggestion cards: %+v", payload)
	}
	conclusion, _ := payload["conclusion"].(string)
	if !strings.Contains(conclusion, "甲任务") || !strings.Contains(conclusion, "建议：补测试") {
		t.Fatalf("suggest conclusion = %q", conclusion)
	}
	if state := suggest.app.loadBubaoPatrolState(); len(state.Suggestions) != 0 {
		t.Fatalf("suggest mode state suggestions = %+v", state.Suggestions)
	}
}

func TestBubaoPatrolModelFailureKeepsCheckpointAndRetries(t *testing.T) {
	fx := newBubaoPatrolFixture(t, "suggest")
	fx.answer = bubaoPatrolTestAnswer
	stubBubaoPatrolHook(t, &bubaoPatrolAskLLMHook, func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client) (string, error) {
		return "", errors.New("timeout")
	})
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	withBubaoPatrolNow(t, now)
	_, err := fx.app.bubaoRunPatrol(context.Background(), &scheduler.ScheduledTask{ID: "task-patrol-1", Kind: bubaoPatrolTaskKind})
	if err == nil || !strings.Contains(err.Error(), "巡场判断模型没有接上") {
		t.Fatalf("model failure err = %v", err)
	}
	cfg, err := fx.app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BubaoPatrolConfig.LastFactKey != "" || cfg.BubaoPatrolConfig.LastRunAt != "" {
		t.Fatalf("checkpoint must not advance on model failure: %+v", cfg.BubaoPatrolConfig)
	}
	if len(fx.emits) != 0 {
		t.Fatalf("model failure must not emit a report: %+v", fx.emits)
	}
}

func TestBubaoPatrolExecutorRoutesByKind(t *testing.T) {
	app := &App{}
	prev := bubaoPatrolExecutorHook
	var got []string
	bubaoPatrolExecutorHook = func(a *App, ctx context.Context, task *scheduler.ScheduledTask) (string, error) {
		got = append(got, task.ID+":"+task.Action)
		return "patrol-ran", nil
	}
	t.Cleanup(func() { bubaoPatrolExecutorHook = prev })
	task := &scheduler.ScheduledTask{ID: "p1", Name: bubaoPatrolTaskName, Action: "像普通定时任务一样的动作", Kind: bubaoPatrolTaskKind}
	out, err := app.buildLocalScheduledTaskExecutor()(context.Background(), task)
	if err != nil || out != "patrol-ran" {
		t.Fatalf("local executor out=%q err=%v", out, err)
	}
	out, err = app.buildHubScheduledTaskExecutor(nil)(context.Background(), task)
	if err != nil || out != "patrol-ran" {
		t.Fatalf("hub executor out=%q err=%v", out, err)
	}
	if len(got) != 2 || got[0] != "p1:像普通定时任务一样的动作" || got[1] != got[0] {
		t.Fatalf("routed tasks = %+v", got)
	}
}
