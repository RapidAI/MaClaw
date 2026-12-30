package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runTestTurn(t *testing.T, cfg Config, fake *fakeDriver, in TurnInput) (string, string, error) {
	t.Helper()
	tm := NewTaskManager(cfg, fake, nil)
	t.Cleanup(tm.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var chunks []string
	reply, err := tm.runTurn(ctx, in, nil, func(delta string) error {
		chunks = append(chunks, delta)
		return nil
	})
	return reply, strings.Join(chunks, ""), err
}

func TestTurnTaskModeAttachesSessionCwd(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.clipboard = "previous clipboard"
	fake.hasClipboard = true

	reply, emitted, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: dir, Prompt: "请只回复 OK"})
	if err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if reply != "OK" || emitted != "OK" {
		t.Fatalf("reply=%q emitted=%q, want OK", reply, emitted)
	}
	if fake.newChats != 1 {
		t.Fatalf("newChats=%d, want 1", fake.newChats)
	}
	if len(fake.modes) != 1 || fake.modes[0] != "task" {
		t.Fatalf("modes=%v, want [task]", fake.modes)
	}
	if len(fake.foldersChosen) != 1 || fake.foldersChosen[0] != filepath.Clean(dir) {
		t.Fatalf("foldersChosen=%v, want [%s]", fake.foldersChosen, filepath.Clean(dir))
	}
	if len(fake.foldersAdded) != 0 {
		t.Fatalf("foldersAdded=%v, want none", fake.foldersAdded)
	}
	if len(fake.composerTexts) != 1 || fake.composerTexts[0] != "请只回复 OK" {
		t.Fatalf("composerTexts=%v", fake.composerTexts)
	}
	if fake.clipboard != "previous clipboard" {
		t.Fatalf("clipboard not restored: %q", fake.clipboard)
	}
	if len(fake.models) != 0 {
		t.Fatalf("models=%v, want none (keep current)", fake.models)
	}
}

func TestTurnTaskModeAddsFolderWhenMissingFromMenu(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.folderMenu = FolderMenu{HasAdd: true, Items: []string{"aicoder"}}
	fake.addAttached = true

	reply, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if reply != "OK" {
		t.Fatalf("reply=%q", reply)
	}
	if len(fake.foldersChosen) != 1 || fake.foldersChosen[0] != filepath.Clean(dir) {
		t.Fatalf("folder should be tried from the menu first: %v", fake.foldersChosen)
	}
	if len(fake.foldersAdded) != 1 || fake.foldersAdded[0] != filepath.Clean(dir) {
		t.Fatalf("foldersAdded=%v", fake.foldersAdded)
	}
}

func TestTurnTaskModeFolderArgIsFallback(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.Folder = dir
	fake := newFakeDriver()
	fake.choosePicked = true

	reply, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: "", Prompt: "hi"})
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if len(fake.foldersChosen) != 1 || fake.foldersChosen[0] != filepath.Clean(dir) {
		t.Fatalf("foldersChosen=%v", fake.foldersChosen)
	}
}

func TestTurnTaskModeSessionCwdBeatsFolderArg(t *testing.T) {
	sessionDir := t.TempDir()
	defaultDir := t.TempDir()
	cfg := testConfig()
	cfg.Folder = defaultDir
	fake := newFakeDriver()
	fake.choosePicked = true

	if _, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: sessionDir, Prompt: "hi"}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if len(fake.foldersChosen) != 1 || fake.foldersChosen[0] != filepath.Clean(sessionDir) {
		t.Fatalf("foldersChosen=%v, want session cwd %s", fake.foldersChosen, sessionDir)
	}
}

func TestTurnTaskModeRequiresFolder(t *testing.T) {
	fake := newFakeDriver()
	_, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "需要工作目录") {
		t.Fatalf("err=%v, want 需要工作目录", err)
	}
	if fake.hasCall("send") || fake.hasCall("composer_set") {
		t.Fatalf("must not send without a folder: %v", fake.callList())
	}
}

func TestTurnTaskModeRejectsMissingFolder(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	fake := newFakeDriver()
	_, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: missing, Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("err=%v, want 不存在", err)
	}
	if fake.hasCall("folder_menu") {
		t.Fatalf("must not open folder menu for a missing dir: %v", fake.callList())
	}
}

func TestTurnTaskModeRejectsForeignAttachedFolder(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.NewChat = false // continuing a conversation that already has a folder
	fake := newFakeDriver()
	fake.st.NewChatPage = true
	fake.st.FolderAttached = true
	fake.st.FolderChip = "other-project"
	fake.folderMenu = FolderMenu{Attached: true}

	_, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "其它文件夹") {
		t.Fatalf("err=%v, want 其它文件夹", err)
	}
	if fake.hasCall("send") {
		t.Fatalf("must not send with wrong folder attached: %v", fake.callList())
	}
}

func TestTurnTaskModeAcceptsSameAttachedFolder(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.NewChat = false // continuing a conversation already attached to this folder
	fake := newFakeDriver()
	fake.st.NewChatPage = true
	fake.st.FolderAttached = true
	fake.st.FolderChip = filepath.Base(dir)
	fake.folderMenu = FolderMenu{Attached: true}

	reply, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if fake.hasCall("folder_choose") || fake.hasCall("folder_add") {
		t.Fatalf("already attached folder must be reused: %v", fake.callList())
	}
}

func TestTurnChatModeSkipsFolder(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.Mode = "chat"
	fake := newFakeDriver()

	reply, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if len(fake.modes) != 1 || fake.modes[0] != "chat" {
		t.Fatalf("modes=%v, want [chat]", fake.modes)
	}
	if fake.hasCall("folder_menu") || fake.hasCall("folder_choose") || fake.hasCall("folder_add") {
		t.Fatalf("chat mode must not touch folders: %v", fake.callList())
	}
}

func TestTurnMinimizedRestoresAndReminimizes(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.st.Iconic = true

	reply, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if fake.restores != 1 {
		t.Fatalf("restores=%d, want 1", fake.restores)
	}
	if fake.minimizes != 1 {
		t.Fatalf("minimizes=%d, want 1", fake.minimizes)
	}
	if !fake.snapshot().Iconic {
		t.Fatalf("window should be minimized again after the turn")
	}
	restores := fake.hasCall("restore_noactivate")
	newChat := fake.hasCall("new_chat")
	if !restores || !newChat {
		t.Fatalf("calls=%v", fake.callList())
	}
	// The restore must happen before any UIA write on the stale tree.
	list := fake.callList()
	if indexOfCall(list, "new_chat") < indexOfCall(list, "restore_noactivate") {
		t.Fatalf("new_chat before restore: %v", list)
	}
}

func TestTurnMinimizedKeepsMinimizeAfterTurnOff(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.MinimizeAfterTurn = false
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.st.Iconic = true

	if _, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if fake.restores != 1 || fake.minimizes != 0 {
		t.Fatalf("restores=%d minimizes=%d, want 1/0", fake.restores, fake.minimizes)
	}
}

func TestTurnNotMinimizedDoesNotMinimize(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true

	if _, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: dir, Prompt: "hi"}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if fake.restores != 0 || fake.minimizes != 0 {
		t.Fatalf("restores=%d minimizes=%d, want 0/0", fake.restores, fake.minimizes)
	}
}

func TestTurnModelFromInputOverridesConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.Model = "auto"
	fake := newFakeDriver()
	fake.choosePicked = true

	if _, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Model: "carbon", Prompt: "hi"}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if len(fake.models) != 1 || fake.models[0] != "carbon" {
		t.Fatalf("models=%v, want [carbon]", fake.models)
	}
}

func TestTurnModelKeepSkipsSelection(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.Model = "keep"
	fake := newFakeDriver()
	fake.choosePicked = true

	if _, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if len(fake.models) != 0 {
		t.Fatalf("models=%v, want none", fake.models)
	}
}

func TestTurnExtractReplyRetriesCopyThenFallsBack(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.replyText = ""
	fake.fallbackText = "来自界面的回退文本"

	reply, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if reply != "来自界面的回退文本" {
		t.Fatalf("reply=%q", reply)
	}
	if fake.copyCalls != 3 {
		t.Fatalf("copyCalls=%d, want 3 attempts", fake.copyCalls)
	}
	if !fake.hasCall("reply_text") {
		t.Fatalf("fallback not used: %v", fake.callList())
	}
}

func TestTurnExtractReplyRetrySucceedsSecondCopy(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.copyEmptyFirst = 1

	reply, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if fake.copyCalls != 2 {
		t.Fatalf("copyCalls=%d, want 2", fake.copyCalls)
	}
}

func TestExtractReplyRestoresClipboardAfterCancel(t *testing.T) {
	fake := newFakeDriver()
	fake.clipboard = "previous clipboard"
	fake.hasClipboard = true
	fake.replyText = "OK"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake.copyHook = cancel

	tm := NewTaskManager(testConfig(), fake, nil)
	t.Cleanup(tm.Close)
	_, err := tm.extractReply(ctx, nil)
	if !errors.Is(err, errTurnCancelled) {
		t.Fatalf("err=%v, want errTurnCancelled", err)
	}
	text, has := fake.clipboardState()
	if text != "previous clipboard" || !has {
		t.Fatalf("clipboard=%q has=%v, want previous text restored despite cancellation", text, has)
	}
	if fake.copyCalls != 1 {
		t.Fatalf("copyCalls=%d, want 1 (cancellation must stop retries)", fake.copyCalls)
	}
}

func TestExtractReplyClearsSentinelWhenNoPreviousClipboard(t *testing.T) {
	fake := newFakeDriver()
	fake.clipboard = ""
	fake.hasClipboard = false
	fake.replyText = "OK"

	tm := NewTaskManager(testConfig(), fake, nil)
	t.Cleanup(tm.Close)
	reply, err := tm.extractReply(context.Background(), nil)
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	text, has := fake.clipboardState()
	if text != "" || has || strings.Contains(text, "\u200b") {
		t.Fatalf("clipboard=%q has=%v, want empty clipboard (sentinel cleared)", text, has)
	}
}

func TestExtractReplyRestoresClipboardWhenEmitFails(t *testing.T) {
	fake := newFakeDriver()
	fake.clipboard = "keep me"
	fake.hasClipboard = true
	fake.replyText = "OK"

	tm := NewTaskManager(testConfig(), fake, nil)
	t.Cleanup(tm.Close)
	_, err := tm.extractReply(context.Background(), func(string) error { return errors.New("emit boom") })
	if err == nil || !strings.Contains(err.Error(), "发送 ACP 更新失败") {
		t.Fatalf("err=%v, want emit failure", err)
	}
	text, has := fake.clipboardState()
	if text != "keep me" || !has {
		t.Fatalf("clipboard=%q has=%v, want previous text restored after emit failure", text, has)
	}
}

func TestWaitForTimeoutIncludesRecentStatusError(t *testing.T) {
	fake := newFakeDriver()
	fake.statusErr = errors.New("sidecar missing")
	tm := NewTaskManager(testConfig(), fake, nil)
	t.Cleanup(tm.Close)

	err := tm.waitFor(context.Background(), 10*time.Millisecond, func(UIStatus) bool { return false })
	if err == nil || !strings.Contains(err.Error(), "等待状态超时") || !strings.Contains(err.Error(), "sidecar missing") {
		t.Fatalf("err=%v, want timeout carrying recent status error", err)
	}
}

func TestTurnWaitsForBusyWindowToBecomeIdle(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.WaitIdle = 2 * time.Second
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.st.Busy = true
	fake.busyPolls = 2

	reply, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if len(fake.composerTexts) != 1 {
		t.Fatalf("composerTexts=%v", fake.composerTexts)
	}
}

func TestTurnBusyWaitTimeout(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.WaitIdle = 20 * time.Millisecond
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.st.Busy = true
	fake.busyPolls = 1 << 30

	_, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "忙于生成其它回答") {
		t.Fatalf("err=%v, want busy error", err)
	}
	if fake.hasCall("send") {
		t.Fatalf("must not send while busy: %v", fake.callList())
	}
}

func TestTurnComposerMismatchStops(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.composerResult = &ComposerResult{Matched: false, Send: true}

	_, _, err := runTestTurn(t, testConfig(), fake, TurnInput{Cwd: dir, Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "输入框内容与请求不一致") {
		t.Fatalf("err=%v", err)
	}
	if fake.hasCall("send") {
		t.Fatalf("must not send when composer mismatched: %v", fake.callList())
	}
}

func TestTurnNotFoundWithoutLaunch(t *testing.T) {
	cfg := testConfig()
	cfg.LaunchGemini = false
	fake := newFakeDriver()
	fake.st.Found = false

	_, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: t.TempDir(), Prompt: "hi"})
	if err == nil || !strings.Contains(err.Error(), "未找到 Gemini 桌面端窗口") {
		t.Fatalf("err=%v", err)
	}
}

func TestTurnTimeoutStopsGeneration(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.TurnTimeout = 40 * time.Millisecond
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true

	_, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "长任务"})
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("err=%v, want timeout", err)
	}
	if fake.stopCount() < 1 {
		t.Fatalf("timeout must click Stop so Gemini does not keep generating")
	}
}

func TestTurnStoppedGenerationFailsPromptly(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.TurnTimeout = 3 * time.Second
	cfg.StallGrace = 25 * time.Millisecond
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.stopWithoutReply = true

	started := time.Now()
	_, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "会被手动停止"})
	if err == nil || !strings.Contains(err.Error(), "已停止生成") {
		t.Fatalf("err=%v, want stopped-generation error", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("stopped generation should fail promptly, took %s", elapsed)
	}
	if fake.stopCount() < 1 {
		t.Fatalf("abnormal exit after send should click Stop")
	}
}

func TestTurnPersistentStatusErrorsFailWithReason(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.TurnTimeout = 3 * time.Second
	cfg.StatusFailAfter = 30 * time.Millisecond
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.statusErrAfterSend = true

	started := time.Now()
	_, _, err := runTestTurn(t, cfg, fake, TurnInput{Cwd: dir, Prompt: "状态一直失败"})
	if err == nil || !strings.Contains(err.Error(), "持续失败") || !strings.Contains(err.Error(), "fake status failure") {
		t.Fatalf("err=%v, want persistent status failure with cause", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("persistent status errors must fail before the turn timeout, took %s", elapsed)
	}
	if fake.stopCount() < 1 {
		t.Fatalf("status failure after send should click Stop")
	}
}

func indexOfCall(calls []string, prefix string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}
