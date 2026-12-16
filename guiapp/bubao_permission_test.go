package guiapp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBubaoNormalizeTaskPermissionMode(t *testing.T) {
	cases := map[string]string{
		"request":     "request",
		"ask":         "request",
		"workspace":   "workspace",
		"full":        "full",
		" FULL ":      "full",
		"  Ask  ":     "request",
		"":            "",
		"global":      "",
		"follow_auto": "",
		"unknown":     "",
	}
	for input, want := range cases {
		if got := bubaoNormalizeTaskPermissionMode(input); got != want {
			t.Fatalf("normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestBubaoCreateRoutedTaskPassesPermissionMode(t *testing.T) {
	prev := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = prev })
	var got mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		got = args
		return mcpTaskView{ProjectPath: "D:/work/tasks/permission", Status: "running", Name: args.Name}, nil
	}
	if _, err := (*App)(nil).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理材料", Prompt: "整理材料", Mode: "chat", Location: "local",
		PermissionMode: " workspace ",
	}); err != nil {
		t.Fatal(err)
	}
	if got.PermissionMode != "workspace" {
		t.Fatalf("permission mode = %q, want workspace", got.PermissionMode)
	}
	// 跟随全局（空档位）保持原来的调用内容，不带任何钉定。
	got = mcpCreateArgs{}
	if _, err := (*App)(nil).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理材料", Prompt: "整理材料", Mode: "chat", Location: "local",
	}); err != nil {
		t.Fatal(err)
	}
	if got.PermissionMode != "" {
		t.Fatalf("empty permission mode = %q, want empty", got.PermissionMode)
	}
}

func TestBubaoCreateRoutedTaskWithAttachmentsPassesPermissionMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	prevCreate, prevSend := bubaoCreateTaskFn, bubaoSendCommandFn
	prevMkdir, prevUpload := bubaoCloudMkdirFn, bubaoCloudUploadFileFn
	t.Cleanup(func() {
		bubaoCreateTaskFn, bubaoSendCommandFn = prevCreate, prevSend
		bubaoCloudMkdirFn, bubaoCloudUploadFileFn = prevMkdir, prevUpload
	})
	var created mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		created = args
		return mcpTaskView{ProjectPath: "cloud-agent/cag_1/task_1", Location: mcpLocationCloud, Status: mcpStatusIdle, Name: args.Name}, nil
	}
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error { return nil }
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		return nil
	}
	bubaoSendCommandFn = func(a *App, projectPath, command string) (mcpTaskView, error) {
		return mcpTaskView{ProjectPath: projectPath, Location: mcpLocationCloud, Status: mcpStatusRunning, Name: "整理"}, nil
	}
	if _, err := (&App{}).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理", Prompt: "整理 " + path, Mode: "chat", Location: "cloud",
		CloudAgentID: "cag_1", Attachments: []string{path}, PermissionMode: "request",
	}); err != nil {
		t.Fatal(err)
	}
	if created.PermissionMode != "request" {
		t.Fatalf("attachment path permission mode = %q, want request", created.PermissionMode)
	}
}

func TestBubaoPinTaskPermissionModePinsTaskStickyRecord(t *testing.T) {
	h := &IMMessageHandler{}
	fullUser := stickyTestUserID(t)
	h.pinTaskPermissionMode(fullUser, "full")
	mem := h.getStickyCodingWorkbenchMemory(fullUser)
	if !mem.TaskPermissionPinned || mem.SessionPermissionMode != "full" {
		t.Fatalf("pinned memory = %+v", mem)
	}
	ctx := &SecurityCallContext{UserID: fullUser}
	h.stampFullControl(ctx)
	if !ctx.FullControl {
		t.Fatal("a task pinned to full must skip routine confirmations without the global switch")
	}

	// 没有钉定档位的普通聊天仍只看全局开关，不被别人的钉定记录牵连。
	plainUser := stickyTestUserID(t)
	plainCtx := &SecurityCallContext{UserID: plainUser}
	h.stampFullControl(plainCtx)
	if plainCtx.FullControl {
		t.Fatal("an ordinary chat without a pin must still follow the global switch")
	}
}

func TestBubaoPinnedTaskPermissionHonorsNarrowingTier(t *testing.T) {
	h := &IMMessageHandler{}
	for _, mode := range []string{"request", "workspace"} {
		user := stickyTestUserID(t)
		h.pinTaskPermissionMode(user, mode)
		mem := h.getStickyCodingWorkbenchMemory(user)
		if !mem.TaskPermissionPinned || mem.SessionPermissionMode != mode {
			t.Fatalf("pinned %s memory = %+v", mode, mem)
		}
		if h.pinnedTaskFullAccess(user, false) {
			t.Fatalf("pinned %s must not grant full access", mode)
		}
		// 显式选了主动询问/智能授权，即使全局完全访问开着也只能收窄，不能放大。
		if h.pinnedTaskFullAccess(user, true) {
			t.Fatalf("pinned %s must narrow the global full-access switch", mode)
		}
		ctx := &SecurityCallContext{UserID: user, FullControl: true}
		h.stampFullControl(ctx)
		if ctx.FullControl {
			t.Fatalf("stampFullControl must reset a stale full-control flag for pinned %s", mode)
		}
	}
}

func TestBubaoPinTaskPermissionModeIgnoresEmptyAndUnknown(t *testing.T) {
	h := &IMMessageHandler{}
	user := stickyTestUserID(t)
	for _, mode := range []string{"", "global", "follow", "unknown"} {
		h.pinTaskPermissionMode(user, mode)
	}
	mem := h.getStickyCodingWorkbenchMemory(user)
	if mem.TaskPermissionPinned || mem.SessionPermissionMode != "" {
		t.Fatalf("an unpinnable mode must leave the record untouched: %+v", mem)
	}
}

func TestBubaoPinTaskPermissionNoOpsWithoutATarget(t *testing.T) {
	var nilApp *App
	nilApp.bubaoPinTaskPermission("D:/repo", "full")
	(&App{}).bubaoPinTaskPermission("", "full")
	(&App{}).bubaoPinTaskPermission("D:/repo", "global")
}
