package guiapp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBubaoApplyAttachmentPathsReplacesLongestFirst(t *testing.T) {
	got := bubaoApplyAttachmentPaths("use C:/a and C:/a/b", map[string]string{
		"C:/a":   "SHORT",
		"C:/a/b": "LONG",
	})
	if got != "use SHORT and LONG" {
		t.Fatalf("rewritten prompt = %q", got)
	}
}

func TestBubaoSafeAttachmentNameKeepsTheExtension(t *testing.T) {
	name := bubaoSafeAttachmentName("C:/tmp/"+strings.Repeat("长", 100)+".pdf", 0)
	if !strings.HasSuffix(name, ".pdf") {
		t.Fatalf("extension lost: %q", name)
	}
	if utf8.RuneCountInString(strings.TrimPrefix(name, "01-")) > 80 {
		t.Fatalf("name too long: %q", name)
	}
}

func TestBubaoApplyAttachmentFailuresReplacesUnuploadedPaths(t *testing.T) {
	prompt := "use C:/local/a.txt and C:/local/b.txt"
	got := bubaoApplyAttachmentFailures(prompt, []string{"C:/local/a.txt", "C:/local/b.txt"}, map[string]string{
		"C:/local/a.txt": "bubao-attachments/01-a.txt",
	})
	if strings.Contains(got, "C:/local/b.txt") || !strings.Contains(got, "附件未上传") {
		t.Fatalf("failed path survived: %q", got)
	}
	if !strings.Contains(got, "bubao-attachments/01-a.txt") {
		t.Fatalf("uploaded path lost: %q", got)
	}
}

func TestBubaoCleanAttachmentPathsWarnsOnSkippedFiles(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(good, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")
	paths, warnings := bubaoCleanAttachmentPaths([]string{good, missing, dir})
	if len(paths) != 1 || paths[0] != good {
		t.Fatalf("paths = %v", paths)
	}
	if len(warnings) != 2 {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestBubaoTransferCloudAttachmentsKeepsPartialSuccess(t *testing.T) {
	prevMkdir, prevUpload := bubaoCloudMkdirFn, bubaoCloudUploadFileFn
	t.Cleanup(func() {
		bubaoCloudMkdirFn, bubaoCloudUploadFileFn = prevMkdir, prevUpload
	})
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error {
		if instanceID != "cag_1" || rel != bubaoAttachmentDir+"/batch123" {
			t.Fatalf("mkdir %s %s", instanceID, rel)
		}
		return nil
	}
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		if strings.HasSuffix(localPath, "bad.txt") {
			return errors.New("upload failed")
		}
		return nil
	}
	replacements, warnings := (&App{}).bubaoTransferCloudAttachments("cag_1", "batch123", []string{"C:/local/good.txt", "C:/local/bad.txt"})
	if replacements["C:/local/good.txt"] != bubaoAttachmentDir+"/batch123/01-good.txt" {
		t.Fatalf("replacements = %v", replacements)
	}
	if _, ok := replacements["C:/local/bad.txt"]; ok || len(warnings) != 1 {
		t.Fatalf("warnings = %v replacements = %v", warnings, replacements)
	}
}

func TestBubaoTransferRemoteAttachmentsUsesReturnedPath(t *testing.T) {
	prev := bubaoRemoteWriteFileFn
	t.Cleanup(func() { bubaoRemoteWriteFileFn = prev })
	bubaoRemoteWriteFileFn = func(a *App, grantID, projectPath, rel, localPath string) (string, error) {
		if grantID != "g1" || projectPath != "D:/remote/task" {
			t.Fatalf("write args grant=%s path=%s", grantID, projectPath)
		}
		if !strings.HasPrefix(rel, bubaoAttachmentDir+"/") || !strings.HasSuffix(rel, "/01-a.txt") {
			t.Fatalf("write rel = %s", rel)
		}
		return "C:/remote/task/bubao-attachments/01-a.txt", nil
	}
	replacements, warnings := (&App{}).bubaoTransferRemoteAttachments("g1", "D:/remote/task", []string{"C:/local/a.txt"})
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if replacements["C:/local/a.txt"] != "C:/remote/task/bubao-attachments/01-a.txt" {
		t.Fatalf("replacements = %v", replacements)
	}
}

func TestBubaoRemoteWriteFileChunksAndReturnsTheRemotePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.bin")
	data := bytes.Repeat([]byte{0x41}, int(bubaoRemoteUploadChunkBytes)+100)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	prev := mcpRemoteDeviceOpFunc
	t.Cleanup(func() { mcpRemoteDeviceOpFunc = prev })
	calls := 0
	mcpRemoteDeviceOpFunc = func(a *App, grantID, op, body string) (string, error) {
		if grantID != "g1" || op != "attach_write" {
			t.Fatalf("op %s grant %s", op, grantID)
		}
		calls++
		var req struct {
			Offset     int64  `json:"offset"`
			Total      int64  `json:"total"`
			DataBase64 string `json:"data_base64"`
		}
		if err := json.Unmarshal([]byte(body), &req); err != nil {
			t.Fatal(err)
		}
		decoded, err := base64.StdEncoding.DecodeString(req.DataBase64)
		if err != nil {
			t.Fatal(err)
		}
		received := req.Offset + int64(len(decoded))
		return `{"received":` + jsonNumber(received) + `,"done":` + jsonBool(received >= req.Total) + `,"path":"C:/remote/task/bubao-attachments/0123456789ab/01-a.bin"}`, nil
	}
	remote, err := (&App{}).bubaoRemoteWriteFile("g1", "D:/remote/task", "bubao-attachments/0123456789ab/01-a.bin", path)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("chunks = %d", calls)
	}
	if remote != "C:/remote/task/bubao-attachments/0123456789ab/01-a.bin" {
		t.Fatalf("remote path = %q", remote)
	}
}

func TestBubaoRunMBotTaskUploadsAttachmentsBeforeSending(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "brief.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	prevList, prevUpload, prevSend := bubaoListBotsFn, bubaoMBotMaterialUploadFn, bubaoSendBotTaskFn
	t.Cleanup(func() {
		bubaoListBotsFn, bubaoMBotMaterialUploadFn, bubaoSendBotTaskFn = prevList, prevUpload, prevSend
	})
	bubaoListBotsFn = func(a *App) ([]DesktopBotInfo, error) {
		return []DesktopBotInfo{{ID: "b1", Title: "小助"}}, nil
	}
	var uploadedName string
	bubaoMBotMaterialUploadFn = func(a *App, botID, uploadID, name string, offset, total int64, dataBase64 string) (*DesktopBotMaterialUpload, error) {
		if botID != "b1" || !strings.HasPrefix(name, "01-") || !strings.HasSuffix(name, "-brief.txt") {
			t.Fatalf("upload bot=%s name=%s", botID, name)
		}
		uploadedName = name
		return &DesktopBotMaterialUpload{Done: true, Path: "~/素材/小助/" + name}, nil
	}
	var sent string
	bubaoSendBotTaskFn = func(a *App, botID, text, phase, requestID string) (*IMAgentResponse, error) {
		sent = text
		return &IMAgentResponse{RequestID: requestID, Deferred: true}, nil
	}
	got, err := (&App{}).BubaoRunMBotTask(BubaoMBotTaskRequest{
		BotName:     "小助",
		Text:        "整理 " + path,
		Attachments: []string{path},
	})
	if err != nil {
		t.Fatal(err)
	}
	if uploadedName == "" || strings.Contains(sent, path) || !strings.Contains(sent, "~/素材/小助/"+uploadedName) {
		t.Fatalf("sent text = %q", sent)
	}
	if got["warning"] != nil {
		t.Fatalf("unexpected warning = %v", got["warning"])
	}
}

func TestBubaoCreateRoutedTaskUploadsBeforeTheFirstTurn(t *testing.T) {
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
	var order []string
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		if strings.TrimSpace(args.Prompt) != "" {
			t.Fatal("the task must be created without its first turn")
		}
		order = append(order, "create")
		return mcpTaskView{
			ProjectPath: "cloud-agent/cag_1/task_1",
			Location:    mcpLocationCloud,
			Status:      mcpStatusIdle,
			Name:        args.Name,
		}, nil
	}
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error {
		if !strings.HasPrefix(rel, bubaoAttachmentDir+"/") {
			t.Fatalf("mkdir rel = %s", rel)
		}
		return nil
	}
	var uploadedRel string
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		order = append(order, "upload")
		uploadedRel = rel
		if !strings.HasPrefix(rel, bubaoAttachmentDir+"/") || !strings.HasSuffix(rel, "/01-a.txt") {
			t.Fatalf("upload rel = %s", rel)
		}
		return nil
	}
	bubaoSendCommandFn = func(a *App, projectPath, command string) (mcpTaskView, error) {
		order = append(order, "send")
		if projectPath != "cloud-agent/cag_1/task_1" {
			t.Fatalf("send path = %s", projectPath)
		}
		if strings.Contains(command, path) || !strings.Contains(command, uploadedRel) {
			t.Fatalf("command = %q", command)
		}
		return mcpTaskView{
			ProjectPath: projectPath,
			Location:    mcpLocationCloud,
			Status:      mcpStatusRunning,
			Name:        "整理",
		}, nil
	}
	got, err := (&App{}).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理", Prompt: "整理 " + path, Mode: "chat", Location: "cloud",
		CloudAgentID: "cag_1", Attachments: []string{path},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "create,upload,send" {
		t.Fatalf("order = %v", order)
	}
	if got["project_path"] != "cloud-agent/cag_1/task_1" || got["status"] != mcpStatusRunning {
		t.Fatalf("result = %#v", got)
	}
	if warning, ok := got["warning"]; ok && warning != "" {
		t.Fatalf("unexpected warning = %v", warning)
	}
}

func TestBubaoCreateRoutedTaskKeepsTheTaskWhenTheFirstTurnFails(t *testing.T) {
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
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		return mcpTaskView{ProjectPath: "cloud-agent/cag_1/task_1", Location: mcpLocationCloud, Status: mcpStatusIdle, Name: args.Name}, nil
	}
	bubaoCloudMkdirFn = func(a *App, instanceID, rel string) error { return nil }
	bubaoCloudUploadFileFn = func(a *App, instanceID, localPath, rel string, result *CloudAgentUploadResult) error {
		return nil
	}
	bubaoSendCommandFn = func(a *App, projectPath, command string) (mcpTaskView, error) {
		return mcpTaskView{}, errors.New("send failed")
	}
	got, err := (&App{}).BubaoCreateRoutedTask(BubaoCreateTaskOptions{
		Name: "整理", Prompt: "整理 " + path, Mode: "chat", Location: "cloud",
		CloudAgentID: "cag_1", Attachments: []string{path},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["failed"] != true || got["project_path"] != "cloud-agent/cag_1/task_1" {
		t.Fatalf("result = %#v", got)
	}
	warning, _ := got["warning"].(string)
	if !strings.Contains(warning, "首条指令") {
		t.Fatalf("warning = %q", warning)
	}
}

func TestRemoteControlWriteAttachmentWritesUnderTheTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateTaskWithMode("附件任务", "", "chat")
	if strings.TrimSpace(created.ProjectPath) == "" {
		t.Fatal("task was not created")
	}
	write := func(offset, total int64, text string) map[string]any {
		body, err := json.Marshal(map[string]any{
			"project_path": created.ProjectPath,
			"path":         "bubao-attachments/0123456789ab/01-a.txt",
			"upload_id":    "up-1",
			"offset":       offset,
			"total":        total,
			"data_base64":  base64.StdEncoding.EncodeToString([]byte(text)),
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := app.remoteControlWriteAttachment(body)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := write(0, 10, "hello"); got["done"] != false || got["received"] != int64(5) {
		t.Fatalf("first chunk = %#v", got)
	}
	if got := write(5, 10, "world"); got["done"] != true || got["received"] != int64(10) {
		t.Fatalf("second chunk = %#v", got)
	}
	root := app.recentTaskExecutionProjectPath(created.ProjectPath)
	if root == "" {
		t.Fatal("task execution dir is empty")
	}
	data, err := os.ReadFile(filepath.Join(root, "bubao-attachments", "0123456789ab", "01-a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "helloworld" {
		t.Fatalf("file = %q", data)
	}
}

func TestBubaoRemoteAttachmentRelRejectsTraversal(t *testing.T) {
	if _, err := bubaoRemoteAttachmentRel("bubao-attachments/0123456789ab/01-a.txt"); err != nil {
		t.Fatalf("valid rel: %v", err)
	}
	if _, err := bubaoRemoteAttachmentRel("bubao-attachments/0123456789ab/report..pdf"); err != nil {
		t.Fatalf("a double dot inside one name is not traversal: %v", err)
	}
	for _, bad := range []string{
		"other/0123456789ab/01-a.txt",
		"bubao-attachments/../secret.txt",
		"bubao-attachments/0123456789ab/sub/01-a.txt",
		"bubao-attachments/0123456789ab/C:evil.txt",
		"bubao-attachments/0123456789ab/",
		"bubao-attachments/0123456789ab/CON",
		"bubao-attachments/0123456789ab/COM1.txt",
		"bubao-attachments/0123456789ab/a\nb.txt",
		"bubao-attachments/short/01-a.txt",
		"bubao-attachments/UPPER123/01-a.txt",
		"bubao-attachments/01-a.txt",
	} {
		if _, err := bubaoRemoteAttachmentRel(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}

func jsonNumber(value int64) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func jsonBool(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
