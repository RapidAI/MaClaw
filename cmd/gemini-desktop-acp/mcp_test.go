package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/acpagent"
)

type mcpTestClient struct {
	t       *testing.T
	fake    *fakeDriver
	srv     *MCPServer
	w       *io.PipeWriter
	mu      sync.Mutex
	nextID  int
	pending map[string]chan mcpWireResponse
}

type mcpWireResponse struct {
	JSONRPC string             `json:"jsonrpc"`
	ID      json.RawMessage    `json:"id"`
	Result  json.RawMessage    `json:"result"`
	Error   *acpagent.RPCError `json:"error"`
}

type mcpToolResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError           bool            `json:"isError"`
	StructuredContent json.RawMessage `json:"structuredContent"`
}

func (r mcpToolResponse) text() string {
	var parts []string
	for _, c := range r.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func startMCPTest(t *testing.T, cfg Config, fake *fakeDriver) *mcpTestClient {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv := NewMCPServer(cfg, fake, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeStdio(ctx, c2sR, s2cW)
		_ = s2cW.Close()
	}()
	c := &mcpTestClient{
		t:       t,
		fake:    fake,
		srv:     srv,
		w:       c2sW,
		pending: map[string]chan mcpWireResponse{},
	}
	go c.readLoop(s2cR)
	t.Cleanup(func() {
		cancel()
		_ = c2sW.Close()
		_ = s2cR.Close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Logf("mcp server goroutine did not exit")
		}
	})
	return c
}

func (c *mcpTestClient) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var resp mcpWireResponse
			if jerr := json.Unmarshal(trimmed, &resp); jerr == nil {
				key := string(resp.ID)
				c.mu.Lock()
				ch := c.pending[key]
				delete(c.pending, key)
				c.mu.Unlock()
				if ch != nil {
					ch <- resp
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *mcpTestClient) notify(method string, params any) {
	c.t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	line, _ := json.Marshal(msg)
	line = append(line, '\n')
	if _, err := c.w.Write(line); err != nil {
		c.t.Fatalf("write notification %s: %v", method, err)
	}
}

// send writes one request without waiting and returns its id and response
// channel, so a test can cancel it with notifications/cancelled.
func (c *mcpTestClient) send(method string, params any) (int, chan mcpWireResponse, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	key := strconv.Itoa(id)
	ch := make(chan mcpWireResponse, 1)
	c.pending[key] = ch
	c.mu.Unlock()

	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	line, err := json.Marshal(msg)
	if err != nil {
		return 0, nil, err
	}
	line = append(line, '\n')
	if _, err := c.w.Write(line); err != nil {
		return 0, nil, err
	}
	return id, ch, nil
}

func (c *mcpTestClient) await(id int, ch chan mcpWireResponse, timeout time.Duration) (json.RawMessage, *acpagent.RPCError, error) {
	select {
	case resp := <-ch:
		return resp.Result, resp.Error, nil
	case <-time.After(timeout):
		c.mu.Lock()
		delete(c.pending, strconv.Itoa(id))
		c.mu.Unlock()
		return nil, nil, context.DeadlineExceeded
	}
}

// call sends one request and waits for its response. The returned error is a
// transport/timeout error; JSON-RPC errors arrive in *acpagent.RPCError.
func (c *mcpTestClient) call(method string, params any, timeout time.Duration) (json.RawMessage, *acpagent.RPCError, error) {
	id, ch, err := c.send(method, params)
	if err != nil {
		return nil, nil, err
	}
	return c.await(id, ch, timeout)
}

func (c *mcpTestClient) mustCall(method string, params any) (json.RawMessage, *acpagent.RPCError) {
	c.t.Helper()
	res, rpcErr, err := c.call(method, params, 5*time.Second)
	if err != nil {
		c.t.Fatalf("call %s: %v", method, err)
	}
	return res, rpcErr
}

func (c *mcpTestClient) initialize(protocol string) map[string]any {
	c.t.Helper()
	res, rpcErr := c.mustCall("initialize", map[string]any{
		"protocolVersion": protocol,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mcp-test", "version": "0.1"},
	})
	if rpcErr != nil {
		c.t.Fatalf("initialize rpc error: %v", rpcErr)
	}
	var out map[string]any
	if err := json.Unmarshal(res, &out); err != nil {
		c.t.Fatalf("decode initialize result: %v", err)
	}
	c.notify("notifications/initialized", nil)
	return out
}

func (c *mcpTestClient) callTool(name string, args map[string]any, timeout time.Duration) (mcpToolResponse, *acpagent.RPCError, error) {
	res, rpcErr, err := c.call("tools/call", map[string]any{"name": name, "arguments": args}, timeout)
	if err != nil || rpcErr != nil {
		return mcpToolResponse{}, rpcErr, err
	}
	var out mcpToolResponse
	if jerr := json.Unmarshal(res, &out); jerr != nil {
		return mcpToolResponse{}, nil, jerr
	}
	return out, nil, nil
}

func (c *mcpTestClient) mustTool(name string, args map[string]any) mcpToolResponse {
	c.t.Helper()
	res, rpcErr, err := c.callTool(name, args, 10*time.Second)
	if err != nil {
		c.t.Fatalf("tool %s: %v", name, err)
	}
	if rpcErr != nil {
		c.t.Fatalf("tool %s rpc error: %v", name, rpcErr)
	}
	return res
}

func decodeSnapshot(t *testing.T, res mcpToolResponse) TaskSnapshot {
	t.Helper()
	if len(res.StructuredContent) == 0 {
		t.Fatalf("missing structuredContent: %+v", res)
	}
	var snap TaskSnapshot
	if err := json.Unmarshal(res.StructuredContent, &snap); err != nil {
		t.Fatalf("decode structuredContent: %v (%s)", err, string(res.StructuredContent))
	}
	var fromText TaskSnapshot
	if err := json.Unmarshal([]byte(res.text()), &fromText); err != nil {
		t.Fatalf("text content is not a snapshot JSON: %v (%s)", err, res.text())
	}
	if fromText.TaskID != snap.TaskID || fromText.Status != snap.Status {
		t.Fatalf("text and structured snapshots disagree: %+v vs %+v", fromText, snap)
	}
	return snap
}

func TestMCPInitializeAndToolsList(t *testing.T) {
	c := startMCPTest(t, testConfig(), newFakeDriver())
	init := c.initialize(mcpProtocol20250326)
	if init["protocolVersion"] != mcpProtocol20250326 {
		t.Fatalf("protocolVersion=%v, want echoed %s", init["protocolVersion"], mcpProtocol20250326)
	}
	info, _ := init["serverInfo"].(map[string]any)
	if info["name"] != mcpServerName {
		t.Fatalf("serverInfo=%v", info)
	}
	caps, _ := init["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatalf("capabilities=%v, want tools", caps)
	}
	if instr, _ := init["instructions"].(string); !strings.Contains(instr, "gemini_start_task") {
		t.Fatalf("instructions=%q", instr)
	}

	// An unsupported requested version falls back to the latest supported one.
	other := startMCPTest(t, testConfig(), newFakeDriver())
	if got := other.initialize("1999-01-01")["protocolVersion"]; got != mcpProtocol20250618 {
		t.Fatalf("unknown protocol version fallback=%v, want %s", got, mcpProtocol20250618)
	}

	res, rpcErr := c.mustCall("ping", map[string]any{})
	if rpcErr != nil || strings.TrimSpace(string(res)) != "{}" {
		t.Fatalf("ping result=%s rpcErr=%v, want {}", res, rpcErr)
	}

	raw, rpcErr := c.mustCall("tools/list", map[string]any{})
	if rpcErr != nil {
		t.Fatalf("tools/list rpc error: %v", rpcErr)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	want := []string{
		"gemini_start_task", "gemini_task_status", "gemini_task_list",
		"gemini_task_wait", "gemini_task_cancel", "gemini_prompt", "gemini_desktop_status",
		"gemini_desktop_stop", "gemini_desktop_new_chat",
	}
	got := map[string]bool{}
	for _, tool := range list.Tools {
		got[tool.Name] = true
		if tool.Description == "" {
			t.Fatalf("tool %s has no description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %s inputSchema=%v", tool.Name, tool.InputSchema)
		}
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing tool %q in %v", name, got)
		}
	}
	if len(list.Tools) != len(want) {
		t.Fatalf("tools=%d, want %d", len(list.Tools), len(want))
	}
	// Required fields are declared where needed.
	for _, tool := range list.Tools {
		req, _ := tool.InputSchema["required"].([]any)
		switch tool.Name {
		case "gemini_start_task", "gemini_prompt":
			if len(req) < 1 || req[0] != "prompt" {
				t.Fatalf("tool %s required=%v, want prompt", tool.Name, req)
			}
		case "gemini_task_status", "gemini_task_wait", "gemini_task_cancel":
			if len(req) < 1 || req[0] != "taskId" {
				t.Fatalf("tool %s required=%v, want taskId", tool.Name, req)
			}
		}
	}

	// Empty lists for unsupported capability discovery calls.
	for _, method := range []string{"resources/list", "resources/templates/list", "prompts/list"} {
		if _, rpcErr := c.mustCall(method, map[string]any{}); rpcErr != nil {
			t.Fatalf("%s rpc error: %v", method, rpcErr)
		}
	}
}

func TestMCPStartTaskPollStatusAndList(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	started := c.mustTool("gemini_start_task", map[string]any{"prompt": "请只回复 OK", "folder": dir})
	if started.IsError {
		t.Fatalf("start_task returned error: %s", started.text())
	}
	snap := decodeSnapshot(t, started)
	if !strings.HasPrefix(snap.TaskID, "gtask_") {
		t.Fatalf("taskId=%q", snap.TaskID)
	}
	if snap.Mode != "task" || snap.Folder != dir {
		t.Fatalf("snapshot mode=%q folder=%q", snap.Mode, snap.Folder)
	}

	deadline := time.Now().Add(5 * time.Second)
	for snap.Status != taskStatusSucceeded {
		if time.Now().After(deadline) {
			t.Fatalf("task did not succeed: %+v", snap)
		}
		time.Sleep(5 * time.Millisecond)
		statusRes := c.mustTool("gemini_task_status", map[string]any{"taskId": snap.TaskID})
		if statusRes.IsError {
			t.Fatalf("task_status error: %s", statusRes.text())
		}
		snap = decodeSnapshot(t, statusRes)
	}
	if snap.Result != "OK" || snap.Error != "" {
		t.Fatalf("result=%q error=%q", snap.Result, snap.Error)
	}

	listRes := c.mustTool("gemini_task_list", map[string]any{"limit": 5, "status": "succeeded"})
	if listRes.IsError {
		t.Fatalf("task_list error: %s", listRes.text())
	}
	var listed taskListResult
	if err := json.Unmarshal(listRes.StructuredContent, &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Tasks) != 1 || listed.Tasks[0].TaskID != snap.TaskID || listed.Tasks[0].Result != "OK" {
		t.Fatalf("listed tasks=%+v", listed.Tasks)
	}
	if listed.Stats.Succeeded != 1 || listed.Stats.QueueCap != defaultQueueCapacity {
		t.Fatalf("stats=%+v", listed.Stats)
	}
	if !strings.Contains(listRes.text(), snap.TaskID) {
		t.Fatalf("list text missing task id: %s", listRes.text())
	}
}

func TestMCPPromptSynchronousSuccessAndFailure(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	okRes := c.mustTool("gemini_prompt", map[string]any{"prompt": "请只回复 OK", "folder": dir})
	if okRes.IsError {
		t.Fatalf("gemini_prompt error: %s", okRes.text())
	}
	if okRes.text() != "OK" {
		t.Fatalf("gemini_prompt text=%q, want OK", okRes.text())
	}
	var okSnap TaskSnapshot
	if err := json.Unmarshal(okRes.StructuredContent, &okSnap); err != nil {
		t.Fatalf("decode structuredContent: %v", err)
	}
	if okSnap.Status != taskStatusSucceeded || okSnap.Result != "OK" {
		t.Fatalf("snapshot=%+v", okSnap)
	}

	// Task mode without a folder fails and the tool reports isError.
	failRes := c.mustTool("gemini_prompt", map[string]any{"prompt": "hi", "timeoutMs": 5000})
	if !failRes.IsError {
		t.Fatalf("missing folder should fail: %+v", failRes)
	}
	if !strings.Contains(failRes.text(), "需要工作目录") {
		t.Fatalf("failure text=%q, want 需要工作目录", failRes.text())
	}

	// Invalid arguments are reported as tool errors, not protocol errors.
	emptyRes := c.mustTool("gemini_start_task", map[string]any{"prompt": "   "})
	if !emptyRes.IsError || !strings.Contains(emptyRes.text(), "prompt") {
		t.Fatalf("empty prompt result=%+v", emptyRes)
	}
}

func TestMCPTaskWaitSuccessAndFailure(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	started := decodeSnapshot(t, c.mustTool("gemini_start_task", map[string]any{"prompt": "hi", "folder": dir}))
	waitRes := c.mustTool("gemini_task_wait", map[string]any{"taskId": started.TaskID})
	if waitRes.IsError {
		t.Fatalf("wait error: %s", waitRes.text())
	}
	if waitRes.text() != "OK" {
		t.Fatalf("wait text=%q, want OK", waitRes.text())
	}
	var waited taskWaitResult
	if err := json.Unmarshal(waitRes.StructuredContent, &waited); err != nil {
		t.Fatalf("decode wait result: %v", err)
	}
	if waited.TimedOut || waited.Task.Status != taskStatusSucceeded || waited.Task.Result != "OK" {
		t.Fatalf("wait result=%+v", waited)
	}

	failed := decodeSnapshot(t, c.mustTool("gemini_start_task", map[string]any{"prompt": "hi"}))
	failRes := c.mustTool("gemini_task_wait", map[string]any{"taskId": failed.TaskID, "timeoutMs": 5000})
	if !failRes.IsError || !strings.Contains(failRes.text(), "需要工作目录") {
		t.Fatalf("failed wait result=%+v text=%q", failRes, failRes.text())
	}

	missing := c.mustTool("gemini_task_status", map[string]any{"taskId": "gtask_missing"})
	if !missing.IsError || !strings.Contains(missing.text(), "任务不存在") {
		t.Fatalf("missing task result=%+v", missing)
	}
}

func TestMCPCancelRunningTaskAndPromptTimeout(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	started := decodeSnapshot(t, c.mustTool("gemini_start_task", map[string]any{"prompt": "长任务", "folder": dir}))
	waitForCondition(t, 5*time.Second, "task to start generating", func() bool {
		s, ok := c.srv.tasks.Get(started.TaskID)
		return ok && s.Status == taskStatusRunning && fake.hasCall("send")
	})
	cancelRes := c.mustTool("gemini_task_cancel", map[string]any{"taskId": started.TaskID})
	if cancelRes.IsError {
		t.Fatalf("cancel error: %s", cancelRes.text())
	}
	waitRes := c.mustTool("gemini_task_wait", map[string]any{"taskId": started.TaskID, "timeoutMs": 5000})
	if !waitRes.IsError || !strings.Contains(waitRes.text(), "取消") {
		t.Fatalf("wait after cancel result=%+v text=%q", waitRes, waitRes.text())
	}
	var waited taskWaitResult
	if err := json.Unmarshal(waitRes.StructuredContent, &waited); err != nil {
		t.Fatalf("decode wait: %v", err)
	}
	if waited.Task.Status != taskStatusCancelled {
		t.Fatalf("status=%q, want cancelled", waited.Task.Status)
	}
	if fake.stopCalls < 1 {
		t.Fatalf("stopCalls=%d, want >=1", fake.stopCalls)
	}

	// gemini_prompt times out, cancels the task and reports the taskId.
	timeoutRes, rpcErr, err := c.callTool("gemini_prompt", map[string]any{
		"prompt":    "又一次长任务",
		"folder":    dir,
		"timeoutMs": 50,
	}, 10*time.Second)
	if err != nil || rpcErr != nil {
		t.Fatalf("gemini_prompt timeout call: err=%v rpcErr=%v", err, rpcErr)
	}
	if !timeoutRes.IsError || !strings.Contains(timeoutRes.text(), "超时") || !strings.Contains(timeoutRes.text(), "gtask_") {
		t.Fatalf("timeout result=%+v text=%q", timeoutRes, timeoutRes.text())
	}
	var cancelledSnap TaskSnapshot
	if err := json.Unmarshal(timeoutRes.StructuredContent, &cancelledSnap); err != nil {
		t.Fatalf("decode timeout structuredContent: %v", err)
	}
	if cancelledSnap.TaskID == "" {
		t.Fatalf("timeout result has no taskId: %s", string(timeoutRes.StructuredContent))
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	final, werr := c.srv.tasks.Wait(waitCtx, cancelledSnap.TaskID)
	if werr != nil || final.Status != taskStatusCancelled {
		t.Fatalf("timed-out task should end cancelled: status=%q err=%v waitErr=%v", final.Status, final.Error, werr)
	}
}

func TestMCPConcurrentPromptDoesNotBlockOtherCalls(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	type promptOutcome struct {
		res    mcpToolResponse
		rpcErr *acpagent.RPCError
		err    error
	}
	outCh := make(chan promptOutcome, 1)
	go func() {
		res, rpcErr, err := c.callTool("gemini_prompt", map[string]any{
			"prompt":    "阻塞中的长任务",
			"folder":    dir,
			"timeoutMs": 8000,
		}, 15*time.Second)
		outCh <- promptOutcome{res, rpcErr, err}
	}()
	waitForCondition(t, 5*time.Second, "prompt to start generating", func() bool {
		return fake.hasCall("send")
	})

	// ping, list and cancel must still be served while gemini_prompt blocks.
	pingCh := make(chan error, 1)
	go func() {
		_, rpcErr, err := c.call("ping", map[string]any{}, 2*time.Second)
		if err != nil {
			pingCh <- err
			return
		}
		if rpcErr != nil {
			pingCh <- rpcErr
			return
		}
		pingCh <- nil
	}()
	select {
	case err := <-pingCh:
		if err != nil {
			t.Fatalf("ping during long prompt: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ping blocked by gemini_prompt")
	}

	listRes := c.mustTool("gemini_task_list", map[string]any{"status": "running"})
	if listRes.IsError {
		t.Fatalf("task_list error: %s", listRes.text())
	}
	var listed taskListResult
	if err := json.Unmarshal(listRes.StructuredContent, &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Tasks) != 1 || listed.Tasks[0].PromptPreview != "阻塞中的长任务" {
		t.Fatalf("running tasks=%+v", listed.Tasks)
	}
	taskID := listed.Tasks[0].TaskID

	cancelRes := c.mustTool("gemini_task_cancel", map[string]any{"taskId": taskID})
	if cancelRes.IsError {
		t.Fatalf("cancel error: %s", cancelRes.text())
	}
	select {
	case out := <-outCh:
		if out.err != nil || out.rpcErr != nil {
			t.Fatalf("prompt after cancel: err=%v rpcErr=%v", out.err, out.rpcErr)
		}
		if !out.res.IsError || !strings.Contains(out.res.text(), "取消") {
			t.Fatalf("prompt result after cancel=%+v text=%q", out.res, out.res.text())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("gemini_prompt did not return after cancel")
	}
}

func TestMCPDesktopStatusAndUnknowns(t *testing.T) {
	fake := newFakeDriver()
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	res := c.mustTool("gemini_desktop_status", map[string]any{})
	if res.IsError {
		t.Fatalf("desktop_status error: %s", res.text())
	}
	var payload struct {
		Desktop UIStatus  `json:"desktop"`
		Tasks   TaskStats `json:"tasks"`
		Version string    `json:"version"`
	}
	if err := json.Unmarshal(res.StructuredContent, &payload); err != nil {
		t.Fatalf("decode desktop_status: %v", err)
	}
	if !payload.Desktop.Found || payload.Version == "" || payload.Tasks.QueueCap != defaultQueueCapacity {
		t.Fatalf("payload=%+v", payload)
	}

	if _, rpcErr, err := c.callTool("gemini_nope", map[string]any{}, 2*time.Second); err != nil || rpcErr == nil || rpcErr.Code != acpagent.CodeInvalidParams {
		t.Fatalf("unknown tool: err=%v rpcErr=%v, want -32602", err, rpcErr)
	}
	if _, rpcErr := c.mustCall("foo/bar", map[string]any{}); rpcErr == nil || rpcErr.Code != acpagent.CodeMethodNotFound {
		t.Fatalf("unknown method rpcErr=%v, want -32601", rpcErr)
	}
	if _, rpcErr := c.mustCall("completion/complete", map[string]any{}); rpcErr == nil || rpcErr.Code != acpagent.CodeMethodNotFound {
		t.Fatalf("completion rpcErr=%v, want -32601", rpcErr)
	}
}

func TestMCPDesktopStop(t *testing.T) {
	fake := newFakeDriver()
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	res := c.mustTool("gemini_desktop_stop", map[string]any{})
	if res.IsError {
		t.Fatalf("desktop_stop error: %s", res.text())
	}
	var payload struct {
		Stopped bool `json:"stopped"`
	}
	if err := json.Unmarshal(res.StructuredContent, &payload); err != nil || !payload.Stopped {
		t.Fatalf("payload=%+v err=%v", payload, err)
	}
	if fake.stopCount() < 1 {
		t.Fatalf("stopCalls=%d, want >=1", fake.stopCount())
	}

	fake.mu.Lock()
	fake.stopErr = errors.New("stop boom")
	fake.mu.Unlock()
	res = c.mustTool("gemini_desktop_stop", map[string]any{})
	if !res.IsError || !strings.Contains(res.text(), "stop boom") {
		t.Fatalf("desktop_stop should surface driver errors: isError=%v text=%q", res.IsError, res.text())
	}
}

func TestMCPDesktopNewChat(t *testing.T) {
	fake := newFakeDriver()
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	res := c.mustTool("gemini_desktop_new_chat", map[string]any{})
	if res.IsError {
		t.Fatalf("desktop_new_chat error: %s", res.text())
	}
	var payload struct {
		NewChat bool `json:"newChat"`
	}
	if err := json.Unmarshal(res.StructuredContent, &payload); err != nil || !payload.NewChat {
		t.Fatalf("payload=%+v err=%v", payload, err)
	}
	if fake.newChatCount() != 1 {
		t.Fatalf("newChats=%d, want 1", fake.newChatCount())
	}
}

func TestMCPDispatchPanicReturnsRPCErrorAndServerSurvives(t *testing.T) {
	fake := newFakeDriver()
	fake.setPanicStatus(true)
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	_, rpcErr, err := c.call("tools/call", map[string]any{
		"name":      "gemini_desktop_status",
		"arguments": map[string]any{},
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("call after panic should still receive a response: %v", err)
	}
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "内部错误") {
		t.Fatalf("rpcErr=%v, want internal error", rpcErr)
	}

	fake.setPanicStatus(false)
	res := c.mustTool("gemini_desktop_status", map[string]any{})
	if res.IsError {
		t.Fatalf("server did not survive panic: %s", res.text())
	}
}

func TestMCPNotificationsCancelledAbortsWaits(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	started := decodeSnapshot(t, c.mustTool("gemini_start_task", map[string]any{"prompt": "长任务", "folder": dir}))
	waitForCondition(t, 5*time.Second, "task to start generating", func() bool {
		s, ok := c.srv.tasks.Get(started.TaskID)
		return ok && s.Status == taskStatusRunning && fake.sentCount() >= 1
	})

	// Abort a pending gemini_task_wait through notifications/cancelled: only
	// the wait is aborted, the task itself keeps running.
	waitID, waitCh, err := c.send("tools/call", map[string]any{
		"name":      "gemini_task_wait",
		"arguments": map[string]any{"taskId": started.TaskID},
	})
	if err != nil {
		t.Fatalf("send gemini_task_wait: %v", err)
	}
	c.notify("notifications/cancelled", map[string]any{"requestId": waitID, "reason": "test abort"})
	raw, rpcErr, err := c.await(waitID, waitCh, 5*time.Second)
	if err != nil || rpcErr != nil {
		t.Fatalf("gemini_task_wait after notifications/cancelled: err=%v rpcErr=%v", err, rpcErr)
	}
	var waitRes mcpToolResponse
	if err := json.Unmarshal(raw, &waitRes); err != nil {
		t.Fatalf("decode wait result: %v", err)
	}
	if !waitRes.IsError || !strings.Contains(waitRes.text(), "等待已取消") {
		t.Fatalf("cancelled wait result=%+v text=%q", waitRes, waitRes.text())
	}
	if snap, ok := c.srv.tasks.Get(started.TaskID); !ok || snap.Status != taskStatusRunning {
		t.Fatalf("aborting task_wait must not cancel the task: %+v ok=%v", snap, ok)
	}

	// Finish the running task, then verify that cancelling a pending
	// gemini_prompt also requests cancellation of its task.
	if res := c.mustTool("gemini_task_cancel", map[string]any{"taskId": started.TaskID}); res.IsError {
		t.Fatalf("gemini_task_cancel error: %s", res.text())
	}
	if snap := waitTask(t, c.srv.tasks, started.TaskID, 5*time.Second); snap.Status != taskStatusCancelled {
		t.Fatalf("task status=%q, want cancelled", snap.Status)
	}

	sentBefore := fake.sentCount()
	promptID, promptCh, err := c.send("tools/call", map[string]any{
		"name": "gemini_prompt",
		"arguments": map[string]any{
			"prompt":    "阻塞中的长任务",
			"folder":    dir,
			"timeoutMs": 8000,
		},
	})
	if err != nil {
		t.Fatalf("send gemini_prompt: %v", err)
	}
	waitForCondition(t, 5*time.Second, "prompt task to start generating", func() bool {
		return fake.sentCount() > sentBefore
	})
	c.notify("notifications/cancelled", map[string]any{"requestId": promptID, "reason": "client gone"})
	raw, rpcErr, err = c.await(promptID, promptCh, 8*time.Second)
	if err != nil || rpcErr != nil {
		t.Fatalf("gemini_prompt after notifications/cancelled: err=%v rpcErr=%v", err, rpcErr)
	}
	var promptRes mcpToolResponse
	if err := json.Unmarshal(raw, &promptRes); err != nil {
		t.Fatalf("decode prompt result: %v", err)
	}
	if !promptRes.IsError || !strings.Contains(promptRes.text(), "请求已取消") {
		t.Fatalf("cancelled prompt result=%+v text=%q", promptRes, promptRes.text())
	}
	var snap TaskSnapshot
	if err := json.Unmarshal(promptRes.StructuredContent, &snap); err != nil || snap.TaskID == "" {
		t.Fatalf("cancelled prompt structuredContent=%s err=%v", string(promptRes.StructuredContent), err)
	}
	if final := waitTask(t, c.srv.tasks, snap.TaskID, 5*time.Second); final.Status != taskStatusCancelled {
		t.Fatalf("cancelled prompt task status=%q, want cancelled", final.Status)
	}
}

func TestMCPInflightCleanupKeepsReplacement(t *testing.T) {
	s := &MCPServer{inflight: map[string]*inflightRequest{}, log: log.New(io.Discard, "", 0)}
	cancelled1, cancelled2 := 0, 0
	inv1 := &inflightRequest{cancel: func() { cancelled1++ }}
	inv2 := &inflightRequest{cancel: func() { cancelled2++ }}
	s.mu.Lock()
	s.inflight["7"] = inv1
	s.inflight["7"] = inv2 // a retried request reuses the same id
	s.mu.Unlock()

	// The first handler finishing must not delete the replacement entry.
	s.clearInflight("7", inv1)
	s.mu.Lock()
	got := s.inflight["7"]
	s.mu.Unlock()
	if got != inv2 {
		t.Fatalf("old handler removed the replacement request: got=%p want=%p", got, inv2)
	}

	s.handleNotification(acpagent.Request{Method: "notifications/cancelled", Params: json.RawMessage(`{"requestId":7}`)})
	if cancelled2 != 1 || cancelled1 != 0 {
		t.Fatalf("cancel counts: inv1=%d inv2=%d, want 0/1", cancelled1, cancelled2)
	}

	s.clearInflight("7", inv2)
	s.mu.Lock()
	_, still := s.inflight["7"]
	s.mu.Unlock()
	if still {
		t.Fatal("current entry should be cleared by its own handler")
	}
}

func TestMCPCancelInflightCancelsPendingRequests(t *testing.T) {
	s := &MCPServer{inflight: map[string]*inflightRequest{}}
	c1, c2 := 0, 0
	s.inflight["1"] = &inflightRequest{cancel: func() { c1++ }}
	s.inflight["2"] = &inflightRequest{}
	s.inflight["3"] = &inflightRequest{cancel: func() { c2++ }}
	s.cancelInflight()
	if c1 != 1 || c2 != 1 {
		t.Fatalf("cancel calls: c1=%d c2=%d, want 1/1", c1, c2)
	}
}

func TestMCPShutdownIdempotentAndCancelsTasks(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	c := startMCPTest(t, testConfig(), fake)
	c.initialize(mcpProtocol20250618)

	started := decodeSnapshot(t, c.mustTool("gemini_start_task", map[string]any{"prompt": "长任务", "folder": dir}))
	waitForCondition(t, 5*time.Second, "task to start generating", func() bool {
		s, ok := c.srv.tasks.Get(started.TaskID)
		return ok && s.Status == taskStatusRunning && fake.sentCount() >= 1
	})
	c.srv.Shutdown()
	c.srv.Shutdown() // idempotent
	final, ok := c.srv.tasks.Get(started.TaskID)
	if !ok || final.Status != taskStatusCancelled {
		t.Fatalf("task after shutdown=%+v ok=%v, want cancelled", final, ok)
	}
}
