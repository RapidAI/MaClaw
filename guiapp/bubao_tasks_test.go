package guiapp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestBubaoCreateRoutedTaskPassesCloudTarget(t *testing.T) {
	prev := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = prev })
	var got mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		got = args
		return mcpTaskView{ProjectPath: "D:/work/tasks/made", Status: "running", Name: args.Name}, nil
	}
	if _, err := (*App)(nil).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理材料", Prompt: "整理材料", Mode: "chat", Location: "cloud", CloudAgentID: "cag_1",
	}); err != nil {
		t.Fatal(err)
	}
	if got.Location != "cloud" || got.CloudAgentID != "cag_1" || got.WorkingDir != "" {
		t.Fatalf("cloud args = %+v", got)
	}
}

func TestBubaoCreateRoutedTaskPassesRemoteGrant(t *testing.T) {
	prev := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = prev })
	var got mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		got = args
		return mcpTaskView{ProjectPath: "D:/work/tasks/made", Status: "running", Name: args.Name}, nil
	}
	if _, err := (*App)(nil).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "在另一台电脑跑", Prompt: "跑起来", Mode: "chat", Location: "remote_device", GrantID: "g1",
	}); err != nil {
		t.Fatal(err)
	}
	if got.Location != "remote_device" || got.GrantID != "g1" {
		t.Fatalf("remote args = %+v", got)
	}
}

func TestBubaoCreateRoutedTaskRequiresLocalCodingDir(t *testing.T) {
	prev := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = prev })
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		t.Fatal("a local coding task without a directory must not reach create")
		return mcpTaskView{}, nil
	}
	_, err := (*App)(nil).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "改代码", Prompt: "改代码", Mode: "coding_dev", Location: "local",
	})
	if err == nil || !strings.Contains(err.Error(), "项目目录") {
		t.Fatalf("local coding dir error = %v", err)
	}
}

func TestBubaoCreateRoutedTaskAllowsCloudCodingWithoutLocalDir(t *testing.T) {
	prev := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = prev })
	var got mcpCreateArgs
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		got = args
		return mcpTaskView{ProjectPath: "cloud-agent/cag_1/task_1", Status: "running", Name: args.Name}, nil
	}
	if _, err := (*App)(nil).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "云端改代码", Prompt: "改代码", Mode: "coding_dev", Location: "cloud", CloudAgentID: "cag_1",
	}); err != nil {
		t.Fatal(err)
	}
	if got.WorkingDir != "" || got.Location != "cloud" {
		t.Fatalf("cloud coding args = %+v", got)
	}
}

func TestBubaoRunMBotTaskReusesNamedBot(t *testing.T) {
	prevList, prevCreate, prevSend := bubaoListBotsFn, bubaoCreateBotFn, bubaoSendBotTaskFn
	t.Cleanup(func() {
		bubaoListBotsFn, bubaoCreateBotFn, bubaoSendBotTaskFn = prevList, prevCreate, prevSend
	})
	bubaoListBotsFn = func(a *App) ([]DesktopBotInfo, error) {
		return []DesktopBotInfo{{ID: "b1", Title: "小助", Description: "整理资料"}}, nil
	}
	bubaoCreateBotFn = func(a *App, name, description string) (DesktopBotInfo, error) {
		t.Fatal("a matched bot must not create another one")
		return DesktopBotInfo{}, nil
	}
	var sentID, sentText, sentRequest string
	bubaoSendBotTaskFn = func(a *App, botID, text, phase, requestID string) (*IMAgentResponse, error) {
		sentID, sentText, sentRequest = botID, text, requestID
		if phase != "execute" {
			t.Fatalf("phase = %s", phase)
		}
		return &IMAgentResponse{RequestID: requestID, Deferred: true}, nil
	}
	got, err := (*App)(nil).BubaoRunMBotTask(BubaoMBotTaskRequest{BotName: "小助", Text: "整理周报"})
	if err != nil {
		t.Fatal(err)
	}
	if sentID != "b1" || sentText != "整理周报" {
		t.Fatalf("sent id=%q text=%q", sentID, sentText)
	}
	if !strings.HasPrefix(sentRequest, "desktop-bot-bubao-") {
		t.Fatalf("request id = %q", sentRequest)
	}
	if got["bot_id"] != "b1" || got["bot_name"] != "小助" || got["request_id"] != sentRequest {
		t.Fatalf("result = %#v", got)
	}
}

func TestBubaoRunMBotTaskCreatesWhenMissing(t *testing.T) {
	prevList, prevCreate, prevSend := bubaoListBotsFn, bubaoCreateBotFn, bubaoSendBotTaskFn
	t.Cleanup(func() {
		bubaoListBotsFn, bubaoCreateBotFn, bubaoSendBotTaskFn = prevList, prevCreate, prevSend
	})
	bubaoListBotsFn = func(a *App) ([]DesktopBotInfo, error) { return nil, nil }
	bubaoCreateBotFn = func(a *App, name, description string) (DesktopBotInfo, error) {
		if name != "新助手" || !strings.Contains(description, "整理周报") {
			t.Fatalf("create name=%q description=%q", name, description)
		}
		return DesktopBotInfo{ID: "new-bot", Title: "新助手"}, nil
	}
	var sentID string
	bubaoSendBotTaskFn = func(a *App, botID, text, phase, requestID string) (*IMAgentResponse, error) {
		sentID = botID
		return &IMAgentResponse{RequestID: requestID, Deferred: true}, nil
	}
	got, err := (*App)(nil).BubaoRunMBotTask(BubaoMBotTaskRequest{
		Create: true, Name: "新助手", Text: "整理周报",
	})
	if err != nil {
		t.Fatal(err)
	}
	if sentID != "new-bot" || got["bot_id"] != "new-bot" {
		t.Fatalf("sent id=%q result=%#v", sentID, got)
	}
}

func TestBubaoRunMBotTaskRefusesUnknownReuse(t *testing.T) {
	prevList := bubaoListBotsFn
	t.Cleanup(func() { bubaoListBotsFn = prevList })
	bubaoListBotsFn = func(a *App) ([]DesktopBotInfo, error) { return nil, nil }
	if _, err := (*App)(nil).BubaoRunMBotTask(BubaoMBotTaskRequest{BotName: "不存在", Text: "做事"}); err == nil {
		t.Fatal("an unknown bot without create must fail")
	}
}

func TestMCPReuseCloudAgentChecksKind(t *testing.T) {
	prev := mcpCloudAgentListFunc
	t.Cleanup(func() { mcpCloudAgentListFunc = prev })
	mcpCloudAgentListFunc = func(a *App) (CloudAgentList, error) {
		return CloudAgentList{Instances: []CloudAgentRow{{
			ID: "cag_1", Name: "云A", Kind: "session", Status: "running",
		}}}, nil
	}
	if _, err := (*App)(nil).mcpReuseCloudAgent("cag_1", "coding"); err == nil {
		t.Fatal("a session instance must not take a coding task")
	}
	row, err := (*App)(nil).mcpReuseCloudAgent("cag_1", "session")
	if err != nil || row.ID != "cag_1" {
		t.Fatalf("session reuse = %+v %v", row, err)
	}
}

func TestMCPCreateClaimKeySeparatesCloudAgents(t *testing.T) {
	first := mcpCreateClaimKey(mcpCreateArgs{Name: "n", Location: "cloud", CloudAgentID: "cag_1"})
	second := mcpCreateClaimKey(mcpCreateArgs{Name: "n", Location: "cloud", CloudAgentID: "cag_2"})
	if first == "" || second == "" || first == second {
		t.Fatalf("cloud agent id missing from the claim: %q vs %q", first, second)
	}
}

func TestMCPCreateCloudAgentReusesExistingInstance(t *testing.T) {
	prevList, prevCreate, prevGrant, prevOp := mcpCloudAgentListFunc, mcpCloudAgentCreateFunc, mcpCloudAgentGrantFunc, mcpCloudAgentOpFunc
	t.Cleanup(func() {
		mcpCloudAgentListFunc, mcpCloudAgentCreateFunc = prevList, prevCreate
		mcpCloudAgentGrantFunc, mcpCloudAgentOpFunc = prevGrant, prevOp
	})
	mcpCloudAgentCreateFunc = func(a *App, name, kind string) (CloudAgentRow, error) {
		t.Fatal("reuse must not create a cloud agent")
		return CloudAgentRow{}, nil
	}
	mcpCloudAgentListFunc = func(a *App) (CloudAgentList, error) {
		return CloudAgentList{
			Enabled:   true,
			Instances: []CloudAgentRow{{ID: "cag_1", Name: "云A", Kind: "session", Status: "running"}},
		}, nil
	}
	mcpCloudAgentGrantFunc = func(a *App, instanceID string) (string, error) {
		if instanceID != "cag_1" {
			t.Fatalf("grant for %s", instanceID)
		}
		return "grant-cloud", nil
	}
	var ops []string
	mcpCloudAgentOpFunc = func(a *App, grantID, op, body string) (string, error) {
		ops = append(ops, op+" "+body)
		switch op {
		case "cloud_create_task":
			return `{"accepted":true,"task_id":"task_1"}`, nil
		case "cloud_send_message":
			return `{"accepted":true}`, nil
		default:
			return "", errors.New(op)
		}
	}
	app := &App{mcpStateDir: t.TempDir()}
	view, err := app.mcpCreateTask(context.Background(), mcpCreateArgs{
		Name: "复用云", Location: "cloud", CloudAgentID: "cag_1", Prompt: "做这件事", ClientRequestID: "reuse-cloud-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Location != mcpLocationCloud || view.GrantID != "grant-cloud" {
		t.Fatalf("view = %+v", view)
	}
	if _, taskID, ok := mcpParseCloudAgentKey(view.ProjectPath); !ok || taskID != "task_1" {
		t.Fatalf("path = %s", view.ProjectPath)
	}
	if countPrefixed(ops, "cloud_create_task") != 1 || countPrefixed(ops, "cloud_send_message") != 1 {
		t.Fatalf("ops = %v", ops)
	}
}
