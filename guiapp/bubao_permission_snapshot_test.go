package guiapp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBubaoPermissionSnapshotForDispatch(t *testing.T) {
	explicit := bubaoPermissionSnapshotForDispatch("user", "full", nil)
	if explicit == nil || explicit.Mode != "full" || explicit.Source != "workbench" || !explicit.Enforced {
		t.Fatalf("explicit full snapshot = %+v", explicit)
	}
	if _, err := time.Parse(time.RFC3339, explicit.DispatchAt); err != nil {
		t.Fatalf("dispatch_at = %q, want RFC3339: %v", explicit.DispatchAt, err)
	}
	if got := bubaoPermissionSnapshotForDispatch("user", "", nil); got != nil {
		t.Fatalf("follow-global must carry no snapshot, got %+v", got)
	}
	if got := bubaoPermissionSnapshotForDispatch("user", "global", nil); got != nil {
		t.Fatalf("global alias must carry no snapshot, got %+v", got)
	}

	// 自动续跑沿用任务已有快照，不升档：即使工作台现在是 full 也保持 request。
	existing := &BubaoTaskPermissionSnapshot{Mode: "request", Source: "workbench", DispatchAt: "2026-12-01T00:00:00Z", Enforced: true}
	auto := bubaoPermissionSnapshotForDispatch("auto", "full", existing)
	if auto == nil || auto.Mode != "request" || auto.Enforced != true {
		t.Fatalf("auto continuation upgraded or dropped the snapshot: %+v", auto)
	}
	if auto == existing {
		t.Fatal("auto continuation must return a copy, not the stored pointer")
	}
	fallback := bubaoPermissionSnapshotForDispatch("auto", "full", nil)
	if fallback == nil || fallback.Mode != "" || fallback.Source != "fallback" || !fallback.Enforced {
		t.Fatalf("auto without snapshot must fall back to follow-global: %+v", fallback)
	}

	remote := bubaoRemoteTaskPermissionSnapshot()
	if remote.Enforced || remote.Source != "remote" || remote.Mode != "" {
		t.Fatalf("remote snapshot = %+v", remote)
	}

	cases := []struct {
		snap   *BubaoTaskPermissionSnapshot
		global bool
		want   bool
	}{
		{nil, true, true},
		{nil, false, false},
		{&BubaoTaskPermissionSnapshot{Mode: "full", Enforced: true}, false, true},
		{&BubaoTaskPermissionSnapshot{Mode: "request", Enforced: true}, true, false},
		{&BubaoTaskPermissionSnapshot{Mode: "workspace", Enforced: true}, true, false},
		{&BubaoTaskPermissionSnapshot{Mode: "", Enforced: true}, true, true},
		{&BubaoTaskPermissionSnapshot{Mode: "full", Enforced: false, Source: "remote"}, true, true},
	}
	for _, tc := range cases {
		if got := bubaoPermissionSnapshotFullAccess(tc.snap, tc.global); got != tc.want {
			t.Fatalf("snapshotFullAccess(%+v, %v) = %v, want %v", tc.snap, tc.global, got, tc.want)
		}
	}
}

func TestBubaoRemoteDeviceTaskSnapshotIsRemoteNotEnforced(t *testing.T) {
	prev := mcpRemoteDeviceOpFunc
	t.Cleanup(func() { mcpRemoteDeviceOpFunc = prev })
	mcpRemoteDeviceOpFunc = func(a *App, grantID, op, body string) (string, error) {
		if op != "create_task" {
			t.Fatalf("unexpected op %s", op)
		}
		return `{"task":{"project_path":"D:\\remote-mcp","name":"ship","working_dir":"D:\\remote-mcp"}}`, nil
	}
	app := &App{mcpStateDir: t.TempDir()}
	view, err := app.mcpCreateRemoteDeviceTask(context.Background(),
		mcpCreateArgs{GrantID: "g-device", PermissionMode: "full"}, "", "ship", "chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.Permission == nil || view.Permission.Enforced || view.Permission.Source != "remote" {
		t.Fatalf("remote device snapshot = %+v", view.Permission)
	}
	stored, ok := app.mcpViewFromRegistry(view.ProjectPath)
	if !ok || stored.Permission == nil || stored.Permission.Enforced || stored.Permission.Source != "remote" {
		t.Fatalf("stored remote snapshot = %+v ok=%v", stored.Permission, ok)
	}
}

func TestBubaoCloudAgentTaskSnapshotIsRemoteNotEnforced(t *testing.T) {
	prev := []any{mcpCloudAgentCreateFunc, mcpCloudAgentGrantFunc, mcpCloudAgentDeleteFunc, mcpCloudAgentOpFunc}
	t.Cleanup(func() {
		mcpCloudAgentCreateFunc = prev[0].(func(*App, string, string) (CloudAgentRow, error))
		mcpCloudAgentGrantFunc = prev[1].(func(*App, string) (string, error))
		mcpCloudAgentDeleteFunc = prev[2].(func(*App, string) error)
		mcpCloudAgentOpFunc = prev[3].(func(*App, string, string, string) (string, error))
	})
	mcpCloudAgentCreateFunc = func(a *App, name, kind string) (CloudAgentRow, error) {
		return CloudAgentRow{ID: "cag_1", Name: name, Kind: kind}, nil
	}
	mcpCloudAgentGrantFunc = func(a *App, instanceID string) (string, error) { return "grant-cloud", nil }
	mcpCloudAgentDeleteFunc = func(a *App, instanceID string) error { return nil }
	mcpCloudAgentOpFunc = func(a *App, grantID, op, body string) (string, error) {
		if op == "cloud_create_task" {
			return `{"accepted":true,"task_id":"task_1"}`, nil
		}
		t.Fatalf("unexpected op %s body=%s", op, body)
		return "", nil
	}
	app := &App{mcpStateDir: t.TempDir()}
	view, err := app.mcpCreateCloudAgentTask(context.Background(),
		mcpCreateArgs{Name: "ship", Location: "cloud", PermissionMode: "full"}, "", "ship", "chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.Permission == nil || view.Permission.Enforced || view.Permission.Source != "remote" {
		t.Fatalf("cloud agent snapshot = %+v", view.Permission)
	}
	stored, ok := app.mcpViewFromRegistry(view.ProjectPath)
	if !ok || stored.Permission == nil || stored.Permission.Enforced || stored.Permission.Source != "remote" {
		t.Fatalf("stored cloud snapshot = %+v ok=%v", stored.Permission, ok)
	}
}

func TestBubaoCloudDirectoryTaskPinsPermissionSnapshot(t *testing.T) {
	app := newTaskLLMTestApp(t)
	prevCloud, prevPin := mcpCloudCreateFunc, bubaoPinTaskPermissionFn
	t.Cleanup(func() {
		mcpCloudCreateFunc = prevCloud
		bubaoPinTaskPermissionFn = prevPin
	})
	path := `D:\tasks\cloud-dir-test`
	mcpCloudCreateFunc = func(a *App, opts TaskCreateOptions) (UnifiedTaskCreateResult, error) {
		return UnifiedTaskCreateResult{ProjectPath: path}, nil
	}
	var pinnedPath, pinnedMode string
	bubaoPinTaskPermissionFn = func(a *App, projectPath, mode string) {
		pinnedPath, pinnedMode = projectPath, mode
	}
	view, err := app.mcpCreateCloudDirectoryTask(context.Background(),
		mcpCreateArgs{CloudWorkspaceID: "cws_1", PermissionMode: "workspace"}, "", "云目录任务", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if pinnedPath != path || pinnedMode != "workspace" {
		t.Fatalf("cloud directory pin = %q %q, want %q workspace", pinnedPath, pinnedMode, path)
	}
	if view.Permission == nil || view.Permission.Mode != "workspace" || view.Permission.Source != "workbench" || !view.Permission.Enforced {
		t.Fatalf("cloud directory snapshot = %+v", view.Permission)
	}
}

func TestBubaoRemoteCodingTaskPinsPermissionSnapshot(t *testing.T) {
	app := newTaskLLMTestApp(t)
	prevPin := bubaoPinTaskPermissionFn
	t.Cleanup(func() { bubaoPinTaskPermissionFn = prevPin })
	var pinnedPath, pinnedMode string
	bubaoPinTaskPermissionFn = func(a *App, projectPath, mode string) {
		pinnedPath, pinnedMode = projectPath, mode
	}
	view, err := app.mcpCreateRemoteTask(context.Background(),
		mcpCreateArgs{
			SSHHost: "10.0.0.8", SSHUser: "alice", SSHPassword: "pw",
			RemoteWorkDir: "/srv/app", PermissionMode: "request",
		}, "", "远端任务", taskRemoteCodingDevTag, "", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(view.ProjectPath) == "" {
		t.Fatal("remote coding task has no path")
	}
	if pinnedPath != view.ProjectPath || pinnedMode != "request" {
		t.Fatalf("remote coding pin = %q %q, want %q request", pinnedPath, pinnedMode, view.ProjectPath)
	}
	if view.Permission == nil || view.Permission.Mode != "request" || view.Permission.Source != "workbench" || !view.Permission.Enforced {
		t.Fatalf("remote coding snapshot = %+v", view.Permission)
	}
}

func TestBubaoTaskPermissionSnapshotInheritedAndExposed(t *testing.T) {
	app := newProjectSearchTestApp(t)
	path := `D:\tasks\permission-snapshot`
	snap := &BubaoTaskPermissionSnapshot{Mode: "request", Source: "workbench", DispatchAt: "2026-12-01T00:00:00Z", Enforced: true}
	app.mcpRunsMu.Lock()
	if app.mcpRuns == nil {
		app.mcpRuns = map[string]*mcpRunRecord{}
	}
	app.mcpRuns[normalizeProjectSessionPath(path)] = &mcpRunRecord{
		ProjectPath: path, Name: "整理", Status: mcpStatusIdle, Permission: snap.Clone(),
	}
	app.mcpRunsMu.Unlock()

	// 新一轮沿用快照。
	next := &mcpRunRecord{ProjectPath: path, RunID: "run-2", Status: mcpStatusIdle}
	if _, _, err := app.mcpCommitRun(next, 0, true, mcpCallOpts{}); err != nil {
		t.Fatal(err)
	}
	if next.Permission == nil || next.Permission.Mode != "request" {
		t.Fatalf("new round lost the task snapshot: %+v", next.Permission)
	}

	// 进度视图与状态视图带出同一个快照。
	progress := bubaoTaskProgressView(mcpTaskView{ProjectPath: path, Name: "整理", Status: mcpStatusRunning, Permission: snap.Clone()}, bubaoTaskProgressOptions{Now: time.Now()})
	if progress.Permission == nil || progress.Permission.Mode != "request" || progress.Permission.Source != "workbench" {
		t.Fatalf("progress permission = %+v", progress.Permission)
	}
	status := bubaoTaskStatusView(mcpTaskView{ProjectPath: path, Name: "整理", Status: mcpStatusRunning, Permission: snap.Clone()})
	if status.Permission == nil || status.Permission.Mode != "request" {
		t.Fatalf("status permission = %+v", status.Permission)
	}
	boardMap := bubaoTaskMap(mcpTaskView{ProjectPath: path, Name: "整理", Permission: snap.Clone()})
	if boardMap["permission"] == nil {
		t.Fatalf("board map lost permission: %#v", boardMap)
	}

	// 确认门读同一快照：request 不因旧黏性记录放大，full 才跳过常规确认。
	h := &IMMessageHandler{app: app}
	owner := projectSessionOwnerID(path)
	ctx := &SecurityCallContext{UserID: owner}
	h.stampFullControl(ctx)
	if ctx.FullControl {
		t.Fatal("a request snapshot must keep routine prompts")
	}
	full := &BubaoTaskPermissionSnapshot{Mode: "full", Source: "workbench", Enforced: true}
	app.mcpRunsMu.Lock()
	app.mcpRuns[normalizeProjectSessionPath(path)].Permission = full
	app.mcpRunsMu.Unlock()
	ctx = &SecurityCallContext{UserID: owner}
	h.stampFullControl(ctx)
	if !ctx.FullControl {
		t.Fatal("a full snapshot must skip routine confirmations")
	}
	// 远端任务本机不生效：不把本地 full 当成远端免确认承诺。
	remote := &BubaoTaskPermissionSnapshot{Source: "remote", Enforced: false}
	app.mcpRunsMu.Lock()
	app.mcpRuns[normalizeProjectSessionPath(path)].Permission = remote
	app.mcpRunsMu.Unlock()
	ctx = &SecurityCallContext{UserID: owner}
	h.stampFullControl(ctx)
	if ctx.FullControl {
		t.Fatal("a remote snapshot must not grant local full control")
	}
}

func TestBubaoTaskPermissionSnapshotSurvivesDurableRoundTrip(t *testing.T) {
	rec := &mcpRunRecord{
		ProjectPath: `D:\tasks\perm`, Status: mcpStatusIdle,
		Permission: &BubaoTaskPermissionSnapshot{Mode: "full", Source: "workbench", DispatchAt: "2026-12-01T00:00:00Z", Enforced: true},
	}
	snap := mcpSnapshotFromRun(rec)
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var decoded mcpRunSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	back := mcpRunFromSnapshot(&decoded)
	if back.Permission == nil || back.Permission.Mode != "full" || back.Permission.Source != "workbench" || !back.Permission.Enforced || back.Permission.DispatchAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("round-tripped permission = %+v", back.Permission)
	}
	view := back.view()
	if view.Permission == nil || view.Permission.Mode != "full" {
		t.Fatalf("view permission = %+v", view.Permission)
	}
}

// 自动改进 / 重试 / 插需求不能升档：任务原档位 request 在自动续跑后仍是 request。
func TestBubaoWatchAutoImprovementDoesNotUpgradePermission(t *testing.T) {
	existing := &BubaoTaskPermissionSnapshot{Mode: "request", Source: "workbench", DispatchAt: "2026-12-01T00:00:00Z", Enforced: true}
	got := bubaoPermissionSnapshotForDispatch("auto", "full", existing)
	if got == nil || got.Mode != "request" || !got.Enforced {
		t.Fatalf("auto improvement upgraded the tier: %+v", got)
	}
	// 旧任务缺快照时安全回落，不会因为工作台当前是 full 而升档。
	fallback := bubaoPermissionSnapshotForDispatch("auto", "full", nil)
	if fallback.Mode != "" || fallback.Source != "fallback" {
		t.Fatalf("auto improvement without snapshot = %+v", fallback)
	}
}
