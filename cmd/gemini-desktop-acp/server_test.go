package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
)

type testACP struct {
	client *acpagent.Client
	fake   *fakeDriver
	srv    *Server
	cancel func()
	done   chan struct{}
}

func startTestServer(t *testing.T, cfg Config, fake *fakeDriver) *testACP {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv := NewServer(cfg, fake, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeStdio(ctx, c2sR, s2cW)
		_ = s2cW.Close()
	}()
	client := acpagent.NewClient(s2cR, c2sW)
	tc := &testACP{client: client, fake: fake, srv: srv, done: done}
	tc.cancel = func() {
		cancel()
		_ = c2sW.Close()
		_ = s2cR.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Logf("server goroutine did not exit")
		}
	}
	t.Cleanup(tc.cancel)
	return tc
}

func (tc *testACP) initialize(t *testing.T) *acpagent.InitializeResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := tc.client.Initialize(ctx, acpagent.InitializeParams{ProtocolVersion: acpagent.ProtocolVersion})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return res
}

func TestACPInitialize(t *testing.T) {
	tc := startTestServer(t, testConfig(), newFakeDriver())
	res := tc.initialize(t)
	if res.ProtocolVersion != acpagent.ProtocolVersion {
		t.Fatalf("protocolVersion=%d", res.ProtocolVersion)
	}
	if res.AgentInfo.Name != "gemini-desktop-acp" {
		t.Fatalf("agentInfo.name=%q", res.AgentInfo.Name)
	}
	if loaded, ok := res.AgentCapabilities["loadSession"].(bool); !ok || loaded {
		t.Fatalf("loadSession=%v, want false", res.AgentCapabilities["loadSession"])
	}
	if len(res.AuthMethods) != 0 {
		t.Fatalf("authMethods=%v, want none", res.AuthMethods)
	}
}

func TestACPSessionNewAdvertisesModels(t *testing.T) {
	tc := startTestServer(t, testConfig(), newFakeDriver())
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := tc.client.SessionNewWithResult(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if !strings.HasPrefix(res.SessionID, "gdesk_") {
		t.Fatalf("sessionId=%q", res.SessionID)
	}
	models := res.AvailableModels()
	if len(models) != 4 {
		t.Fatalf("models=%v, want 4", models)
	}
	got := map[string]bool{}
	for _, m := range models {
		got[m.ModelID] = true
	}
	for _, want := range []string{"auto", "helium", "neon", "carbon"} {
		if !got[want] {
			t.Fatalf("missing model %q in %v", want, models)
		}
	}
}

func TestACPPromptTaskModeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)

	var mu chan string = make(chan string, 8)
	tc.client.SetUpdateHandler(func(u acpagent.SessionUpdateParams) {
		kind, _ := u.Update["sessionUpdate"].(string)
		if kind != "agent_message_chunk" {
			return
		}
		content, _ := u.Update["content"].(map[string]any)
		if txt, _ := content["text"].(string); txt != "" {
			mu <- txt
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := tc.client.SessionNewWithResult(ctx, dir, nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	stop, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "请只回复 OK"}})
	if err != nil {
		t.Fatalf("session/prompt: %v", err)
	}
	if stop != acpagent.StopEndTurn {
		t.Fatalf("stopReason=%q, want end_turn", stop)
	}
	var chunks []string
	for {
		select {
		case c := <-mu:
			chunks = append(chunks, c)
			if strings.Join(chunks, "") == "OK" {
				goto done
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no agent_message_chunk received (got %v)", chunks)
		}
	}
done:
	if fake.modes[0] != "task" {
		t.Fatalf("modes=%v", fake.modes)
	}
	if len(fake.foldersChosen) != 1 || fake.foldersChosen[0] != dir {
		t.Fatalf("foldersChosen=%v, want [%s]", fake.foldersChosen, dir)
	}
	if len(fake.composerTexts) != 1 || fake.composerTexts[0] != "请只回复 OK" {
		t.Fatalf("composerTexts=%v", fake.composerTexts)
	}
}

func TestACPSetModelAndConfigOption(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := tc.client.SessionNewWithResult(ctx, dir, nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if err := tc.client.SessionSetModel(ctx, sess.SessionID, "neon"); err != nil {
		t.Fatalf("session/set_model: %v", err)
	}
	if _, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "hi"}}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if len(fake.models) != 1 || fake.models[0] != "neon" {
		t.Fatalf("models=%v, want [neon]", fake.models)
	}

	if err := tc.client.SessionSetModel(ctx, sess.SessionID, "bogus"); err == nil {
		t.Fatalf("bogus model should fail")
	}
	if _, err := tc.client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sess.SessionID, "configId": "model", "value": "bogus",
	}); err == nil {
		t.Fatal("invalid model config option should fail")
	}
	if _, err := tc.client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sess.SessionID, "configId": "model", "value": "helium",
	}); err != nil {
		t.Fatalf("session/set_config_option: %v", err)
	}
	if _, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "again"}}); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if len(fake.models) != 2 || fake.models[1] != "helium" {
		t.Fatalf("models=%v, want second helium", fake.models)
	}
	// An empty model value is ignored (keeps the session's current model).
	if _, err := tc.client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sess.SessionID, "configId": "model", "value": "",
	}); err != nil {
		t.Fatalf("session/set_config_option empty model: %v", err)
	}
	if _, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "once more"}}); err != nil {
		t.Fatalf("prompt after empty model value: %v", err)
	}
	if len(fake.models) != 3 || fake.models[2] != "helium" {
		t.Fatalf("models=%v, want helium kept", fake.models)
	}
}

func TestACPPromptCancelStopsGeneration(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	sess, err := tc.client.SessionNewWithResult(ctx, dir, nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	type promptResult struct {
		stop string
		err  error
	}
	resCh := make(chan promptResult, 1)
	go func() {
		stop, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "long task"}})
		resCh <- promptResult{stop: stop, err: err}
	}()

	select {
	case <-fake.sentCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("prompt was never sent: %v", fake.callList())
	}
	if err := tc.client.SessionCancel(sess.SessionID); err != nil {
		t.Fatalf("session/cancel: %v", err)
	}
	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("prompt after cancel: %v", r.err)
		}
		if r.stop != acpagent.StopCancelled {
			t.Fatalf("stopReason=%q, want cancelled", r.stop)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("prompt did not return after cancel")
	}
	if fake.stopCalls < 1 {
		t.Fatalf("stopClicks=%d, want >=1", fake.stopCalls)
	}
}

func TestACPPromptTaskModeRequiresCwdError(t *testing.T) {
	tc := startTestServer(t, testConfig(), newFakeDriver())
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := tc.client.SessionNewWithResult(ctx, "", nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	_, err = tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "hi"}})
	if err == nil || !strings.Contains(err.Error(), "需要工作目录") {
		t.Fatalf("err=%v, want 需要工作目录", err)
	}
}

func TestACPPromptRejectsUnknownSessionAndEmptyPrompt(t *testing.T) {
	tc := startTestServer(t, testConfig(), newFakeDriver())
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := tc.client.SessionPrompt(ctx, "missing", []acpagent.ContentBlock{{Type: "text", Text: "hi"}}); err == nil {
		t.Fatalf("unknown session should fail")
	}
	sess, err := tc.client.SessionNewWithResult(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if _, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "   "}}); err == nil {
		t.Fatalf("empty prompt should fail")
	}
}

func TestACPUnknownMethods(t *testing.T) {
	tc := startTestServer(t, testConfig(), newFakeDriver())
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, method := range []string{"session/load", "foo/bar"} {
		if _, err := tc.client.Call(ctx, method, map[string]any{}); err == nil {
			t.Fatalf("method %q should fail", method)
		}
	}
}

func TestACPConfigOptionModeSwitchesToChat(t *testing.T) {
	fake := newFakeDriver()
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := tc.client.SessionNewWithResult(ctx, "", nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	foundMode := false
	for _, opt := range sess.ConfigOptions {
		if opt.ID == "mode" {
			foundMode = true
			if opt.CurrentValue != "task" {
				t.Fatalf("mode currentValue=%q, want task", opt.CurrentValue)
			}
			if len(opt.Options) != 2 {
				t.Fatalf("mode options=%v, want task/chat", opt.Options)
			}
		}
	}
	if !foundMode {
		t.Fatalf("session/new did not advertise a mode config option: %+v", sess.ConfigOptions)
	}
	if _, err := tc.client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sess.SessionID, "configId": "mode", "value": "bogus",
	}); err == nil {
		t.Fatal("invalid mode should fail")
	}
	if _, err := tc.client.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sess.SessionID, "configId": "mode", "value": "chat",
	}); err != nil {
		t.Fatalf("session/set_config_option mode=chat: %v", err)
	}
	stop, err := tc.client.SessionPrompt(ctx, sess.SessionID, []acpagent.ContentBlock{{Type: "text", Text: "hi"}})
	if err != nil || stop != acpagent.StopEndTurn {
		t.Fatalf("prompt stop=%q err=%v", stop, err)
	}
	if len(fake.modes) != 1 || fake.modes[0] != "chat" {
		t.Fatalf("modes=%v, want [chat]", fake.modes)
	}
	if len(fake.foldersChosen) != 0 || len(fake.foldersAdded) != 0 {
		t.Fatalf("chat mode must not attach a folder: chosen=%v added=%v", fake.foldersChosen, fake.foldersAdded)
	}
}

func TestACPTaskExtensionSubmitStatusListWaitCancel(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	raw, err := tc.client.Call(ctx, "gemini/task_submit", map[string]any{"prompt": "请只回复 OK", "folder": dir})
	if err != nil {
		t.Fatalf("gemini/task_submit: %v", err)
	}
	var snap TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode submit: %v", err)
	}
	if !strings.HasPrefix(snap.TaskID, "gtask_") || snap.Status == "" {
		t.Fatalf("submit snapshot=%+v", snap)
	}

	deadline := time.Now().Add(5 * time.Second)
	for snap.Status != taskStatusSucceeded {
		if time.Now().After(deadline) {
			t.Fatalf("task never succeeded: %+v", snap)
		}
		time.Sleep(5 * time.Millisecond)
		raw, err = tc.client.Call(ctx, "gemini/task_status", map[string]any{"taskId": snap.TaskID})
		if err != nil {
			t.Fatalf("gemini/task_status: %v", err)
		}
		if err := json.Unmarshal(raw, &snap); err != nil {
			t.Fatalf("decode status: %v", err)
		}
	}
	if snap.Result != "OK" || snap.Mode != "task" || snap.Folder != dir {
		t.Fatalf("succeeded snapshot=%+v", snap)
	}

	raw, err = tc.client.Call(ctx, "gemini/task_list", map[string]any{"limit": 5, "status": "succeeded"})
	if err != nil {
		t.Fatalf("gemini/task_list: %v", err)
	}
	var list taskListResult
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Tasks) != 1 || list.Tasks[0].TaskID != snap.TaskID || list.Stats.Succeeded != 1 {
		t.Fatalf("list=%+v", list)
	}

	raw, err = tc.client.Call(ctx, "gemini/task_wait", map[string]any{"taskId": snap.TaskID, "timeoutMs": 1000})
	if err != nil {
		t.Fatalf("gemini/task_wait: %v", err)
	}
	var wait taskWaitResult
	if err := json.Unmarshal(raw, &wait); err != nil {
		t.Fatalf("decode wait: %v", err)
	}
	if wait.TimedOut || wait.Task.Status != taskStatusSucceeded || wait.Task.Result != "OK" {
		t.Fatalf("wait=%+v", wait)
	}

	raw, err = tc.client.Call(ctx, "gemini/task_cancel", map[string]any{"taskId": snap.TaskID})
	if err != nil {
		t.Fatalf("gemini/task_cancel finished task: %v", err)
	}
	var after TaskSnapshot
	if err := json.Unmarshal(raw, &after); err != nil || after.Status != taskStatusSucceeded {
		t.Fatalf("cancel finished snapshot=%+v err=%v", after, err)
	}

	raw, err = tc.client.Call(ctx, "gemini/desktop_status", map[string]any{})
	if err != nil {
		t.Fatalf("gemini/desktop_status: %v", err)
	}
	var ds struct {
		Desktop UIStatus  `json:"desktop"`
		Tasks   TaskStats `json:"tasks"`
		Version string    `json:"version"`
	}
	if err := json.Unmarshal(raw, &ds); err != nil {
		t.Fatalf("decode desktop_status: %v", err)
	}
	if !ds.Desktop.Found || ds.Version == "" || ds.Tasks.Total != 1 {
		t.Fatalf("desktop_status=%+v", ds)
	}

	if _, err := tc.client.Call(ctx, "gemini/task_status", map[string]any{"taskId": "gtask_missing"}); err == nil {
		t.Fatal("unknown taskId should fail")
	}
	if _, err := tc.client.Call(ctx, "gemini/task_submit", map[string]any{"prompt": "   "}); err == nil {
		t.Fatal("empty prompt should fail")
	}
}

func TestACPDesktopStop(t *testing.T) {
	fake := newFakeDriver()
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	raw, err := tc.client.Call(ctx, "gemini/desktop_stop", map[string]any{})
	if err != nil {
		t.Fatalf("gemini/desktop_stop: %v", err)
	}
	var res struct {
		Stopped bool `json:"stopped"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || !res.Stopped {
		t.Fatalf("desktop_stop raw=%s err=%v", raw, err)
	}
	if fake.stopCount() < 1 {
		t.Fatalf("stopCalls=%d, want >=1", fake.stopCount())
	}
}

func TestACPDesktopNewChat(t *testing.T) {
	fake := newFakeDriver()
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	raw, err := tc.client.Call(ctx, "gemini/desktop_new_chat", map[string]any{})
	if err != nil {
		t.Fatalf("gemini/desktop_new_chat: %v", err)
	}
	var res struct {
		NewChat bool `json:"newChat"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || !res.NewChat {
		t.Fatalf("desktop_new_chat raw=%s err=%v", raw, err)
	}
	if fake.newChatCount() != 1 {
		t.Fatalf("newChats=%d, want 1", fake.newChatCount())
	}
}

func TestACPControlPanicBecomesErrorAndServerSurvives(t *testing.T) {
	fake := newFakeDriver()
	fake.setPanicStatus(true)
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := tc.client.Call(ctx, "gemini/desktop_status", map[string]any{}); err == nil || !strings.Contains(err.Error(), "内部错误") {
		t.Fatalf("desktop_status panic err=%v, want internal error", err)
	}
	if _, err := tc.client.Call(ctx, "gemini/desktop_new_chat", map[string]any{}); err == nil || !strings.Contains(err.Error(), "内部错误") {
		t.Fatalf("desktop_new_chat panic err=%v, want internal error", err)
	}

	fake.setPanicStatus(false)
	raw, err := tc.client.Call(ctx, "gemini/desktop_new_chat", map[string]any{})
	if err != nil {
		t.Fatalf("server did not survive panic: %v", err)
	}
	var res struct {
		NewChat bool `json:"newChat"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || !res.NewChat {
		t.Fatalf("new_chat after panic raw=%s err=%v", raw, err)
	}
}

func TestACPTaskWaitDoesNotBlockOtherRequests(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	raw, err := tc.client.Call(ctx, "gemini/task_submit", map[string]any{"prompt": "长任务", "folder": dir})
	if err != nil {
		t.Fatalf("gemini/task_submit: %v", err)
	}
	var snap TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode submit: %v", err)
	}
	waitForCondition(t, 5*time.Second, "task to start generating", func() bool {
		return fake.hasCall("send")
	})

	type waitOutcome struct {
		raw json.RawMessage
		err error
	}
	waitCh := make(chan waitOutcome, 1)
	go func() {
		r, e := tc.client.Call(ctx, "gemini/task_wait", map[string]any{"taskId": snap.TaskID, "timeoutMs": 8000})
		waitCh <- waitOutcome{r, e}
	}()

	pctx, pcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer pcancel()
	if _, err := tc.client.Call(pctx, "gemini/task_list", map[string]any{}); err != nil {
		t.Fatalf("gemini/task_list blocked while task_wait pending: %v", err)
	}
	if _, err := tc.client.Call(pctx, "gemini/task_cancel", map[string]any{"taskId": snap.TaskID}); err != nil {
		t.Fatalf("gemini/task_cancel: %v", err)
	}
	select {
	case out := <-waitCh:
		if out.err != nil {
			t.Fatalf("gemini/task_wait: %v", out.err)
		}
		var wr taskWaitResult
		if err := json.Unmarshal(out.raw, &wr); err != nil {
			t.Fatalf("decode wait: %v", err)
		}
		if wr.TimedOut || wr.Task.Status != taskStatusCancelled {
			t.Fatalf("wait result=%+v, want cancelled without timeout", wr)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("gemini/task_wait did not return after cancel")
	}
	if fake.stopCalls < 1 {
		t.Fatalf("stopCalls=%d, want >=1", fake.stopCalls)
	}
}

func TestACPServerShutdownIdempotentAndCancelsTask(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	tc := startTestServer(t, testConfig(), fake)
	tc.initialize(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	raw, err := tc.client.Call(ctx, "gemini/task_submit", map[string]any{"prompt": "长任务", "folder": dir})
	if err != nil {
		t.Fatalf("gemini/task_submit: %v", err)
	}
	var snap TaskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode submit: %v", err)
	}
	waitForCondition(t, 5*time.Second, "task to start generating", func() bool {
		s, ok := tc.srv.tasks.Get(snap.TaskID)
		return ok && s.Status == taskStatusRunning && fake.sentCount() >= 1
	})
	tc.srv.Shutdown()
	tc.srv.Shutdown() // idempotent
	final, ok := tc.srv.tasks.Get(snap.TaskID)
	if !ok || final.Status != taskStatusCancelled {
		t.Fatalf("task after shutdown=%+v ok=%v, want cancelled", final, ok)
	}
}

func TestACPServerShutdownCancelsTrackedRequests(t *testing.T) {
	srv := NewServer(testConfig(), newFakeDriver(), nil)
	reqCtx, done := srv.trackRequest(context.Background())
	defer done()

	srv.mu.Lock()
	tracked := len(srv.reqCancels)
	srv.mu.Unlock()
	if tracked != 1 {
		t.Fatalf("tracked requests=%d, want 1", tracked)
	}
	srv.Shutdown()
	select {
	case <-reqCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not cancel the tracked request")
	}
	done()
	srv.mu.Lock()
	remaining := len(srv.reqCancels)
	srv.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("cleanup left %d tracked requests", remaining)
	}
}
