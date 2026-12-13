package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func useTempMultibotState(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "multibot-state.json")
	old := multibotStatePath
	multibotStatePath = func() string { return path }
	t.Cleanup(func() { multibotStatePath = old })
	return path
}

func TestDesktopNotifyFileHubContextsAreSequentialAndDetachParent(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	fileCtx, fileCancel := desktopNotifyFileContext(parent, true)
	defer fileCancel()
	if dl, ok := fileCtx.Deadline(); !ok || time.Until(dl) < 10*time.Minute {
		t.Fatalf("file ctx deadline too short: ok=%v until=%v", ok, time.Until(dl))
	}
	time.Sleep(80 * time.Millisecond)
	if parent.Err() == nil {
		t.Fatal("parent should have expired")
	}
	if fileCtx.Err() != nil {
		t.Fatalf("file ctx must outlive parent step deadline: %v", fileCtx.Err())
	}
	// Hub wait starts after file prep — UploadBudget floor, not leftover of file budget.
	files := []map[string]any{{"name": "shot.png", "size": int64(800 << 10), "ref": "bf_x"}}
	hubCtx, hubCancel := desktopNotifyHubContext(parent, files)
	defer hubCancel()
	if dl, ok := hubCtx.Deadline(); !ok || time.Until(dl) < desktopNotifyHubFilesFloor-time.Second {
		t.Fatalf("hub ctx should be ≥floor after files: ok=%v until=%v", ok, time.Until(dl))
	}
	if hubCtx.Err() != nil {
		t.Fatalf("hub ctx must outlive parent: %v", hubCtx.Err())
	}
	hubNoFiles, cancelNo := desktopNotifyHubContext(context.Background(), nil)
	defer cancelNo()
	if dl, ok := hubNoFiles.Deadline(); !ok || time.Until(dl) > 15*time.Second {
		t.Fatalf("no-files hub wait should be ~10s, until=%v ok=%v", time.Until(dl), ok)
	}
}

func TestDesktopNotifyHubWaitTracksUploadBudget(t *testing.T) {
	small := desktopNotifyHubWait([]map[string]any{{"size": int64(100)}})
	if small < desktopNotifyHubFilesFloor {
		t.Fatalf("small files should keep the %v floor, got %v", desktopNotifyHubFilesFloor, small)
	}
	large := desktopNotifyHubWait([]map[string]any{{"size": int64(200 << 20)}})
	want := desktop.UploadBudget(200 << 20)
	if large < want {
		t.Fatalf("200MB wait should follow UploadBudget (%v), got %v", want, large)
	}
	if desktopNotifyHubWait(nil) != 10*time.Second {
		t.Fatalf("no files should wait 10s")
	}
}

func TestDesktopNotifyMainPostsReportAndCapsPerRun(t *testing.T) {
	useTempMultibotState(t)
	var got []map[string]any
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		got = append(got, body)
		return map[string]any{"id": "note_1"}, nil
	}
	defer func() { desktopRemoteNotify = nil }()
	inst := agentservice.Instance{ID: "inst_pub", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_notify_1"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	out, err := desktopNotifyMain(context.Background(), req, map[string]any{"action": "notify_main", "kind": "artifact", "message": "截图好了", "paths": []any{"/home/desktop/Desktop/s.png"}})
	if err != nil || !strings.Contains(out, "Sent to the main bot") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	b := got[0]
	if b["instance_id"] != "inst_pub" || b["user_id"] != "alice" || b["kind"] != "artifact" || b["run_id"] != "run_notify_1" {
		t.Fatalf("body = %#v", b)
	}
	if arts := b["artifacts"].([]string); len(arts) != 1 {
		t.Fatalf("artifacts = %#v", arts)
	}
	for i := 1; i < desktopNotifyPerRun; i++ {
		if _, err := desktopNotifyMain(context.Background(), req, map[string]any{"message": "m", "kind": "bogus"}); err != nil {
			t.Fatal(err)
		}
	}
	if got[1]["kind"] != "info" {
		t.Fatalf("unknown kind should be info: %v", got[1]["kind"])
	}
	if _, err := desktopNotifyMain(context.Background(), req, map[string]any{"message": "over"}); err == nil {
		t.Fatal("per-run cap")
	}
	if _, err := desktopNotifyMain(context.Background(), req, map[string]any{}); err == nil {
		t.Fatal("empty message must fail")
	}
}

func TestDesktopInboxTextReadsAndAcksHubMailbox(t *testing.T) {
	useTempMultibotState(t)
	var calls []map[string]any
	desktopRemoteInbox = func(_ context.Context, body map[string]any) ([]map[string]any, error) {
		calls = append(calls, body)
		if body["ack"] != nil {
			return nil, nil
		}
		return []map[string]any{{"id": "note_9", "from": "bot_main", "kind": "report", "topic": "reply", "text": "用第一个标题"}}, nil
	}
	defer func() { desktopRemoteInbox = nil }()
	inst := agentservice.Instance{ID: "inst_pub", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: inst}}
	text := desktopInboxText(context.Background(), req)
	if !strings.Contains(text, "id=note_9") || !strings.Contains(text, "用第一个标题") || !strings.Contains(text, "kind=reply") {
		t.Fatalf("text = %q", text)
	}
	if len(calls) != 2 || calls[1]["ack"].([]string)[0] != "note_9" || calls[0]["instance_id"] != "inst_pub" {
		t.Fatalf("calls = %#v", calls)
	}
	// The ack was lost and Hub replays note_9: acked again, not shown twice.
	if again := desktopInboxText(context.Background(), req); again != "" {
		t.Fatalf("replayed message shown twice: %q", again)
	}
	if len(calls) != 4 || calls[3]["ack"].([]string)[0] != "note_9" {
		t.Fatalf("replay not re-acked: %#v", calls)
	}
}

func TestDesktopInboxTextFramesRoomSpeechAsThePerson(t *testing.T) {
	useTempMultibotState(t)
	var acked []string
	desktopRemoteInbox = func(_ context.Context, body map[string]any) ([]map[string]any, error) {
		if body["ack"] != nil {
			acked, _ = body["ack"].([]string)
			return nil, nil
		}
		return []map[string]any{
			{"id": "room_1", "from": "human", "kind": "report", "topic": "room", "text": "[群聊 / room room_1 「项目群」] 用户说 / the person said: 你好呀\n回复用 action=say room=room_1。"},
			{"id": "note_9", "from": "bot_main", "kind": "report", "topic": "reply", "text": "用第一个标题"},
		}, nil
	}
	defer func() { desktopRemoteInbox = nil }()
	inst := agentservice.Instance{ID: "inst_room", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: inst}}
	text := desktopInboxText(context.Background(), req)
	roomAt := strings.Index(text, "The person spoke in a group room")
	teamAt := strings.Index(text, "Messages other bots")
	if roomAt < 0 || teamAt < 0 || roomAt > teamAt || !strings.Contains(text, "你好呀") || !strings.Contains(text, "action=say") || !strings.Contains(text, "用第一个标题") || !strings.Contains(text, "kind=reply") {
		t.Fatalf("text = %q", text)
	}
	if strings.Contains(text[:teamAt], "Answer one with action=notify_main") {
		t.Fatalf("room framed as teammate mail: %q", text[:teamAt])
	}
	if len(acked) != 2 || acked[0] != "room_1" || acked[1] != "note_9" {
		t.Fatalf("ack = %#v", acked)
	}
}

func TestDesktopNotifyCapAndKeySurviveRestart(t *testing.T) {
	path := useTempMultibotState(t)
	var keys []string
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		keys = append(keys, body["key"].(string))
		return map[string]any{"id": "n"}, nil
	}
	defer func() { desktopRemoteNotify = nil }()
	inst := agentservice.Instance{ID: "inst_pub", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_r"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	for i := 0; i < desktopNotifyPerRun; i++ {
		if _, err := desktopNotifyMain(context.Background(), req, map[string]any{"message": "same"}); err != nil {
			t.Fatal(err)
		}
	}
	if keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("same message must carry the same idempotency key: %v", keys[:2])
	}
	// A restart: the in-process state is gone, the file is not.
	multibotStatePath = func() string { return path }
	if _, err := desktopNotifyMain(context.Background(), req, map[string]any{"message": "after restart"}); err == nil {
		t.Fatal("cap reset by restart")
	}
}

func TestDesktopDelegatePostsToHub(t *testing.T) {
	useTempMultibotState(t)
	var got map[string]any
	desktopRemoteDelegate = func(_ context.Context, body map[string]any) (map[string]any, error) {
		got = body
		return map[string]any{"id": "note_d"}, nil
	}
	defer func() { desktopRemoteDelegate = nil }()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_m"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	out, err := desktopDelegate(context.Background(), req, map[string]any{"target": "发布员", "message": "导出本月订单"})
	if err != nil || strings.Contains(out, "note_d") || !strings.Contains(out, "发布员") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if got["target"] != "发布员" || got["text"] != "导出本月订单" || got["order"] != "导出本月订单" || got["instance_id"] != "inst_main" || got["key"] == "" {
		t.Fatalf("body = %#v", got)
	}
	if _, err := desktopDelegate(context.Background(), req, map[string]any{"message": "no target"}); err == nil {
		t.Fatal("target required")
	}
}

func TestDesktopDelegateSeparatesHumanBriefFromExecutionOrder(t *testing.T) {
	useTempMultibotState(t)
	var got map[string]any
	desktopRemoteDelegate = func(_ context.Context, body map[string]any) (map[string]any, error) {
		got = body
		return map[string]any{"id": "note_brief"}, nil
	}
	defer func() { desktopRemoteDelegate = nil }()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_brief"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	order := "测试 TipCalc 小费计算器。\n1. 构建并安装 APK。\n2. 输入账单金额并核对小费。\n3. 截图回报。"
	if _, err := desktopDelegate(context.Background(), req, map[string]any{"target": "测试员", "message": order, "brief": "测试 TipCalc 小费计算器"}); err != nil {
		t.Fatal(err)
	}
	if got["brief"] != "测试 TipCalc 小费计算器" || got["text"] != order || got["order"] != order {
		t.Fatalf("brief/order = %#v", got)
	}
	if key := got["key"].(string); key == desktopMessageKey(inst.ID+"|run_brief", "delegate", "测试员", got["brief"].(string)) {
		t.Fatalf("idempotency key must use the full order, not the display brief")
	}
}

func TestDesktopDelegateBriefFallsBackToFirstLine(t *testing.T) {
	args := map[string]any{}
	order := "**测试任务：TipCalc。**\n\n详细步骤很长，不能占满对话。"
	if got := desktopDelegateBrief(args, order); got != "测试任务：TipCalc。" {
		t.Fatalf("brief = %q", got)
	}
	if got := desktopDelegateBrief(map[string]any{"summary": "给人看的一句"}, order); got != "给人看的一句" {
		t.Fatalf("explicit brief = %q", got)
	}
}

// A path shared mid-run travels as bytes with the message.
func TestDesktopNotifyMainSendsSharedFileBytes(t *testing.T) {
	useTempMultibotState(t)
	var got map[string]any
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		got = body
		return map[string]any{"id": "note_f"}, nil
	}
	oldRead := desktopNotifyReadFile
	desktopNotifyReadFile = func(_ context.Context, _ agentruntime.Scope, p string) (string, string, []byte, error) {
		if strings.HasSuffix(p, "missing.csv") {
			return "", "", nil, context.Canceled
		}
		return "orders.csv", "text/csv", []byte("a,b"), nil
	}
	defer func() { desktopRemoteNotify = nil; desktopNotifyReadFile = oldRead }()
	inst := agentservice.Instance{ID: "inst_pub", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_files"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	reply, err := desktopNotifyMain(context.Background(), req, map[string]any{"kind": "artifact", "message": "导出了", "paths": []any{"/home/desktop/orders.csv", "/home/desktop/missing.csv"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "missing.csv") || !strings.Contains(reply, "not attached") {
		t.Fatalf("the bot is not told which file stayed behind: %q", reply)
	}
	files, _ := got["files"].([]map[string]any)
	if len(files) != 1 || files[0]["name"] != "orders.csv" || files[0]["data"] != "YSxi" {
		t.Fatalf("files = %#v", got["files"])
	}
	if arts := got["artifacts"].([]string); len(arts) != 2 {
		t.Fatalf("paths still listed: %#v", arts)
	}
}

func TestNotifyMainReadsSharedFilesFromTheBotsOwnDesktop(t *testing.T) {
	// The per-run notify counter lives in the user's data directory: a test
	// that counts there spends the real budget and the next run of this
	// test is refused before it reads anything.
	useTempMultibotState(t)
	oldRead := desktopNotifyReadFile
	var seen agentruntime.Scope
	desktopNotifyReadFile = func(_ context.Context, scope agentruntime.Scope, p string) (string, string, []byte, error) {
		seen = scope
		return "a.txt", "text/plain", []byte("x"), nil
	}
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) { return map[string]any{}, nil }
	defer func() { desktopRemoteNotify = nil; desktopNotifyReadFile = oldRead }()
	inst := agentservice.Instance{ID: "inst_scope", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_scope", UserID: "raw-run-user"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	if _, err := desktopNotifyMain(context.Background(), req, map[string]any{"kind": "artifact", "message": "done", "paths": []any{"/tmp/a.txt"}}); err != nil {
		t.Fatal(err)
	}
	want, _, _ := desktopScopeForTurn(req)
	if seen.UserID != want.UserID || seen.TenantID != "tenant-a" || seen.UserID == "raw-run-user" {
		t.Fatalf("file read with scope %+v, want the bot desktop scope %+v", seen, want)
	}
}

func TestDesktopDelegateSendsFilesWithTheOrder(t *testing.T) {
	useTempMultibotState(t)
	var got map[string]any
	calls := 0
	desktopRemoteDelegate = func(_ context.Context, body map[string]any) (map[string]any, error) {
		calls++
		got = body
		return map[string]any{"id": "note_df"}, nil
	}
	oldRead := desktopNotifyReadFile
	oldSize := desktopNotifyFileSize
	desktopNotifyFileSize = func(context.Context, agentruntime.Scope, string) (int64, error) { return 3, nil }
	desktopNotifyReadFile = func(_ context.Context, _ agentruntime.Scope, p string) (string, string, []byte, error) {
		if strings.HasSuffix(p, "missing.csv") {
			return "", "", nil, context.Canceled
		}
		return "orders.csv", "text/csv", []byte("a,b"), nil
	}
	defer func() {
		desktopRemoteDelegate = nil
		desktopNotifyReadFile = oldRead
		desktopNotifyFileSize = oldSize
	}()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_delegate_file"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	if _, err := desktopDelegate(context.Background(), req, map[string]any{"target": "测试员", "message": "核对附件", "brief": "核对附件", "paths": []any{"/home/desktop/orders.csv"}}); err != nil {
		t.Fatal(err)
	}
	files, _ := got["files"].([]map[string]any)
	if len(files) != 1 || files[0]["name"] != "orders.csv" || files[0]["data"] != "YSxi" {
		t.Fatalf("delegate files = %#v", got["files"])
	}
	wantKey := desktopMessageKey(inst.ID+"|run_delegate_file", "delegate", "测试员", "核对附件|/home/desktop/orders.csv")
	if got["key"] != wantKey {
		t.Fatalf("idempotency key does not include the attachment set: %q want %q", got["key"], wantKey)
	}

	req.Scope.RunID = "run_delegate_missing"
	_, err := desktopDelegate(context.Background(), req, map[string]any{"target": "测试员", "message": "核对附件", "paths": []any{"/home/desktop/missing.csv"}})
	if err == nil || !strings.Contains(err.Error(), "was not sent") {
		t.Fatalf("missing attachment must stop the handoff: %v", err)
	}
	if calls != 1 {
		t.Fatalf("delegate posted despite a missing file: %d", calls)
	}
}

func TestDesktopDelegateSendsALargeFileAsAStoreReference(t *testing.T) {
	useTempMultibotState(t)
	var got map[string]any
	desktopRemoteDelegate = func(_ context.Context, body map[string]any) (map[string]any, error) {
		got = body
		return map[string]any{"id": "note_large"}, nil
	}
	oldRead := desktopNotifyReadFile
	oldSize := desktopNotifyFileSize
	oldStore := desktopNotifyStoreFile
	desktopNotifyFileSize = func(context.Context, agentruntime.Scope, string) (int64, error) {
		return desktopNotifyFileMaxSize + 1, nil
	}
	desktopNotifyReadFile = func(context.Context, agentruntime.Scope, string) (string, string, []byte, error) {
		t.Fatal("a large file must not be read inline")
		return "", "", nil, nil
	}
	desktopNotifyStoreFile = func(context.Context, agentruntime.Scope, string, string, string) (map[string]any, error) {
		return map[string]any{"name": "video.mp4", "mime": "video/mp4", "ref": "bf_01234567890123456789012", "size": int64(desktopNotifyFileMaxSize + 1)}, nil
	}
	defer func() {
		desktopRemoteDelegate = nil
		desktopNotifyReadFile = oldRead
		desktopNotifyFileSize = oldSize
		desktopNotifyStoreFile = oldStore
	}()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: "run_delegate_large"}, Input: agentservice.ExecuteRequest{Instance: inst}}
	if _, err := desktopDelegate(context.Background(), req, map[string]any{"target": "测试员", "message": "检查视频", "paths": []any{"/home/desktop/video.mp4"}}); err != nil {
		t.Fatal(err)
	}
	files, _ := got["files"].([]map[string]any)
	if len(files) != 1 || files[0]["ref"] != "bf_01234567890123456789012" || files[0]["data"] != nil {
		t.Fatalf("large delegate file = %#v", got["files"])
	}
}

// Screenshots sit between desktopd's file_bytes ceiling (~512 KiB) and the
// 8 MB notify cap. They must go through the bot file store, not fail with
// "file is too large" and drop the attachment.
func TestDesktopNotifyFilesStoresPastFileBytesMax(t *testing.T) {
	oldRead := desktopNotifyReadFile
	oldSize := desktopNotifyFileSize
	oldStore := desktopNotifyStoreFile
	mid := int64(desktop.FileBytesMax) + 50_000
	desktopNotifyFileSize = func(context.Context, agentruntime.Scope, string) (int64, error) {
		return mid, nil
	}
	desktopNotifyReadFile = func(context.Context, agentruntime.Scope, string) (string, string, []byte, error) {
		t.Fatal("a file past FileBytesMax must not be read inline")
		return "", "", nil, nil
	}
	desktopNotifyStoreFile = func(_ context.Context, _ agentruntime.Scope, _, name, mime string) (map[string]any, error) {
		return map[string]any{"name": name, "mime": mime, "ref": "bf_midsize012345678901234", "size": mid}, nil
	}
	defer func() {
		desktopNotifyReadFile = oldRead
		desktopNotifyFileSize = oldSize
		desktopNotifyStoreFile = oldStore
	}()
	files, skipped := desktopNotifyFiles(context.Background(), agentruntime.Scope{}, []string{"/home/desktop/Desktop/canvas-live.png"})
	if len(skipped) != 0 || len(files) != 1 || files[0]["ref"] != "bf_midsize012345678901234" {
		t.Fatalf("files=%#v skipped=%v", files, skipped)
	}
}

func TestDesktopNotifyFilesFallsBackToStoreWhenFileBytesRejects(t *testing.T) {
	oldRead := desktopNotifyReadFile
	oldSize := desktopNotifyFileSize
	oldStore := desktopNotifyStoreFile
	desktopNotifyFileSize = func(context.Context, agentruntime.Scope, string) (int64, error) {
		return 0, fmt.Errorf("stat unavailable")
	}
	desktopNotifyReadFile = func(context.Context, agentruntime.Scope, string) (string, string, []byte, error) {
		return "", "", nil, fmt.Errorf("docker service rejected the desktop request (HTTP 400): invalid desktop request: file is too large")
	}
	desktopNotifyStoreFile = func(context.Context, agentruntime.Scope, string, string, string) (map[string]any, error) {
		return map[string]any{"name": "canvas-live.png", "mime": "image/png", "ref": "bf_toolarge01234567890123", "size": int64(700_000)}, nil
	}
	defer func() {
		desktopNotifyReadFile = oldRead
		desktopNotifyFileSize = oldSize
		desktopNotifyStoreFile = oldStore
	}()
	files, skipped := desktopNotifyFiles(context.Background(), agentruntime.Scope{}, []string{"/home/desktop/Desktop/canvas-live.png"})
	if len(skipped) != 0 || len(files) != 1 || files[0]["ref"] != "bf_toolarge01234567890123" {
		t.Fatalf("files=%#v skipped=%v", files, skipped)
	}
}

func TestDesktopNotifyMainRecordsFileClaimsForAttachedRefs(t *testing.T) {
	useTempMultibotState(t)
	runID := "run_notify_claim"
	delete(desktopFileClaimsByRun, runID)
	t.Cleanup(func() { delete(desktopFileClaimsByRun, runID) })
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		return map[string]any{"id": "note_claim"}, nil
	}
	oldSize := desktopNotifyFileSize
	oldStore := desktopNotifyStoreFile
	desktopNotifyFileSize = func(context.Context, agentruntime.Scope, string) (int64, error) {
		return int64(desktop.FileBytesMax) + 1, nil
	}
	desktopNotifyStoreFile = func(context.Context, agentruntime.Scope, string, string, string) (map[string]any, error) {
		return map[string]any{"name": "report.png", "mime": "image/png", "ref": "bf_claim00000000000000001", "size": int64(desktop.FileBytesMax) + 1}, nil
	}
	defer func() {
		desktopRemoteNotify = nil
		desktopNotifyFileSize = oldSize
		desktopNotifyStoreFile = oldStore
	}()
	inst := agentservice.Instance{ID: "inst_pub", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: runID}, Input: agentservice.ExecuteRequest{Instance: inst}}
	if _, err := desktopNotifyMain(context.Background(), req, map[string]any{
		"action": "notify_main", "kind": "done", "state": "completed", "message": "截图好了",
		"paths": []any{"/home/desktop/Desktop/report.png"}, "item_id": "file-shot",
	}); err != nil {
		t.Fatal(err)
	}
	claims := desktopFileClaims(runID)
	if len(claims) != 1 || claims[0].Ref != "bf_claim00000000000000001" || claims[0].Name != "report.png" || claims[0].ItemID != "file-shot" {
		t.Fatalf("claims = %#v", claims)
	}
}

func TestDesktopNotifyMainRecordsClaimsOnDuplicate(t *testing.T) {
	useTempMultibotState(t)
	runID := "run_notify_dup_claim"
	delete(desktopFileClaimsByRun, runID)
	t.Cleanup(func() { delete(desktopFileClaimsByRun, runID) })
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		// Hub keeps the first note's ref; this retry prepared a fresh orphan.
		return map[string]any{
			"id": "note_dup", "duplicate": true,
			"files": []any{map[string]any{"name": "shot.png", "ref": "bf_first000000000000000001"}},
		}, nil
	}
	oldSize := desktopNotifyFileSize
	oldStore := desktopNotifyStoreFile
	desktopNotifyFileSize = func(context.Context, agentruntime.Scope, string) (int64, error) {
		return int64(desktop.FileBytesMax) + 1, nil
	}
	desktopNotifyStoreFile = func(context.Context, agentruntime.Scope, string, string, string) (map[string]any, error) {
		return map[string]any{"name": "shot.png", "mime": "image/png", "ref": "bf_orphan00000000000000001", "size": int64(desktop.FileBytesMax) + 1}, nil
	}
	defer func() {
		desktopRemoteNotify = nil
		desktopNotifyFileSize = oldSize
		desktopNotifyStoreFile = oldStore
	}()
	inst := agentservice.Instance{ID: "inst_pub", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	req := agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: runID}, Input: agentservice.ExecuteRequest{Instance: inst}}
	out, err := desktopNotifyMain(context.Background(), req, map[string]any{
		"action": "notify_main", "kind": "done", "message": "截图好了",
		"paths": []any{"/home/desktop/Desktop/shot.png"},
	})
	if err != nil || !strings.Contains(out, "Already sent") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	claims := desktopFileClaims(runID)
	if len(claims) != 1 || claims[0].Ref != "bf_first000000000000000001" {
		t.Fatalf("duplicate must claim Hub's note ref, not the orphan: %#v", claims)
	}
}

func TestDesktopNotifyNoteFileClaimsDropsItemIDWhenMultipleFiles(t *testing.T) {
	runID := "run_notify_multi_item"
	delete(desktopFileClaimsByRun, runID)
	t.Cleanup(func() { delete(desktopFileClaimsByRun, runID) })
	desktopNotifyNoteFileClaims(runID, []map[string]any{
		{"name": "a.png", "ref": "bf_a0000000000000000000001"},
		{"name": "b.png", "ref": "bf_b0000000000000000000002"},
	}, "file-only-one")
	claims := desktopFileClaims(runID)
	if len(claims) != 2 {
		t.Fatalf("claims=%#v", claims)
	}
	for _, c := range claims {
		if c.ItemID != "" {
			t.Fatalf("multi-file notify must not stamp one item_id on every claim: %#v", claims)
		}
	}
}

func TestDesktopInboxTextPrefersHubAttachedNames(t *testing.T) {
	useTempMultibotState(t)
	desktopRemoteInbox = func(_ context.Context, body map[string]any) ([]map[string]any, error) {
		if body["ack"] != nil {
			return nil, nil
		}
		return []map[string]any{{
			"id": "note_shot", "from": "bot_pub", "kind": "report", "topic": "done", "text": "截图好了",
			"artifacts": []any{"/home/desktop/Desktop/report.png"},
			"files":     []any{map[string]any{"name": "report.png", "ref": "bf_shot0000000000000000001"}},
		}}, nil
	}
	defer func() { desktopRemoteInbox = nil }()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: inst}}
	text := desktopInboxText(context.Background(), req)
	if !strings.Contains(text, "attached=[report.png]") || !strings.Contains(text, "on Hub") || !strings.Contains(text, "~/素材") {
		t.Fatalf("text = %q", text)
	}
	if strings.Contains(text, "files=[/home/desktop") {
		t.Fatalf("sender path must not be preferred when Hub files are present: %q", text)
	}
}

func TestDesktopInboxTextNamesLocalMaterialPaths(t *testing.T) {
	useTempMultibotState(t)
	desktopRemoteInbox = func(_ context.Context, body map[string]any) ([]map[string]any, error) {
		if body["ack"] != nil {
			return nil, nil
		}
		return []map[string]any{{
			"id": "note_local", "from": "bot_pub", "kind": "report", "topic": "done", "text": "截图好了",
			"artifacts": []any{"~/素材/主/report-note_local-1.png"},
			"files":     []any{map[string]any{"name": "report.png", "ref": "bf_local00000000000000001"}},
		}}, nil
	}
	defer func() { desktopRemoteInbox = nil }()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: inst}}
	text := desktopInboxText(context.Background(), req)
	if !strings.Contains(text, "attached=[report.png]") || !strings.Contains(text, "local=[~/素材/主/report-note_local-1.png]") {
		t.Fatalf("text = %q", text)
	}
}

func TestDesktopInboxTextIgnoresSenderPathWithCaiCaiSubstring(t *testing.T) {
	useTempMultibotState(t)
	desktopRemoteInbox = func(_ context.Context, body map[string]any) ([]map[string]any, error) {
		if body["ack"] != nil {
			return nil, nil
		}
		return []map[string]any{{
			"id": "note_fake", "from": "bot_pub", "kind": "report", "topic": "done", "text": "图",
			"artifacts": []any{"/home/desktop/素材备份/shot.png"},
			"files":     []any{map[string]any{"name": "shot.png", "ref": "bf_fake0000000000000000001"}},
		}}, nil
	}
	defer func() { desktopRemoteInbox = nil }()
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{"hub_user_id": "alice"}}
	req := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: inst}}
	text := desktopInboxText(context.Background(), req)
	if strings.Contains(text, "local=") {
		t.Fatalf("sender 素材备份 path must not count as local: %q", text)
	}
	if !strings.Contains(text, "attached=[shot.png]") || !strings.Contains(text, "on Hub") {
		t.Fatalf("text = %q", text)
	}
}

func TestDesktopTeamPromptWarnsThatBotsMayNotShareFiles(t *testing.T) {
	inst := agentservice.Instance{ID: "inst_main", Metadata: map[string]string{
		"hub_bot_id":   "bot_main",
		"hub_bot_team": "bot_main\t主\ttrue\tcloud\tshared\tlinux\nbot_android\t安卓测试员\tfalse\tcloud\tisolated\tandroid_tablet",
	}}
	req := agentruntime.TurnRequest{Input: agentservice.ExecuteRequest{Instance: inst}}
	prompt := desktopTeamPrompt(req)
	for _, want := range []string{"主 (linux shared", "安卓测试员 (android_tablet isolated", "this bot", "Never assume a file path"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("team prompt missing %q: %s", want, prompt)
		}
	}
}
