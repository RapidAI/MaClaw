package cloudagent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestStreamSerializedCursorOrderUnderConcurrency(t *testing.T) {
	prev := streamCoalesce
	streamCoalesce = 5 * time.Millisecond
	t.Cleanup(func() { streamCoalesce = prev })

	var mu sync.Mutex
	var cursors []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var batch struct {
			Frames []json.RawMessage `json:"frames"`
		}
		if json.Unmarshal(raw, &batch) == nil && len(batch.Frames) > 0 {
			mu.Lock()
			for _, f := range batch.Frames {
				var obj map[string]any
				if json.Unmarshal(f, &obj) == nil {
					if c, ok := obj["cursor"].(float64); ok {
						cursors = append(cursors, int(c))
					}
				}
			}
			mu.Unlock()
		} else {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) == nil {
				if c, ok := obj["cursor"].(float64); ok {
					mu.Lock()
					cursors = append(cursors, int(c))
					mu.Unlock()
				}
			}
		}
		w.Header().Set("X-MaClaw-Stream-Batch", "1")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	spec.HubLoopback = srv.URL
	if err := rt.Put(spec); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt.noteGrant(spec.ID, "grant-order")
	rt.publish(inst, "task-1", "req-1", "round_started", "burst", nil)
	for i := 0; i < 40; i++ {
		rt.publish(inst, "task-1", "req-1", "thinking", fmt.Sprintf("t%d ", i), map[string]any{"state": "delta"})
		rt.publish(inst, "task-1", "req-1", "token", fmt.Sprintf("w%d ", i), nil)
		if i%5 == 0 {
			rt.publish(inst, "task-1", "req-1", "progress", fmt.Sprintf("step %d", i), nil)
		}
		time.Sleep(time.Millisecond)
	}
	// Terminal response waits for all earlier frames in the serialized writer.
	rt.publish(inst, "task-1", "req-1", "response", "done", map[string]any{"terminal": map[string]any{"text": "done"}})

	mu.Lock()
	defer mu.Unlock()
	if len(cursors) < 5 {
		t.Fatalf("too few delivered frames: %v", cursors)
	}
	for i := 1; i < len(cursors); i++ {
		if cursors[i] != cursors[i-1]+1 {
			t.Fatalf("non-contiguous cursor order at %d: %v", i, cursors)
		}
	}
}

func TestStreamFrameCapPreventsHub413(t *testing.T) {
	huge := strings.Repeat("中", 120_000) // ~360 KiB UTF-8
	raw, err := marshalCappedFrame(map[string]any{
		"event": "response",
		"text":  huge,
		"terminal": map[string]any{
			"text": huge,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > streamFramePayloadCap {
		t.Fatalf("capped frame too large: %d > %d", len(raw), streamFramePayloadCap)
	}
	if !utf8.Valid(raw) {
		t.Fatal("capped frame is not valid UTF-8")
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["truncated"] != true {
		t.Fatalf("expected truncated=true, got %v", decoded["truncated"])
	}
}

func TestWatchSnapshotSinceCursorDeltaReplayAndInterleavedParts(t *testing.T) {
	prev := streamCoalesce
	streamCoalesce = 0
	t.Cleanup(func() { streamCoalesce = prev })

	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	if err := rt.Put(spec); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt.publish(inst, "task-1", "req-1", "round_started", "check", nil)
	rt.publish(inst, "task-1", "req-1", "thinking", "plan1", map[string]any{"state": "delta"})
	rt.publish(inst, "task-1", "req-1", "progress", "tool1", nil)
	rt.publish(inst, "task-1", "req-1", "thinking", "plan2", map[string]any{"state": "delta"})
	rt.publish(inst, "task-1", "req-1", "token", "answer", nil)

	// Full snapshot preserves real chronological interleave: thinking -> progress -> thinking -> text.
	fullRaw, err := rt.watchSnapshotSince(inst, "task-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var full liveSnapshot
	if err := json.Unmarshal(fullRaw, &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Parts) != 4 {
		t.Fatalf("expected 4 interleaved parts, got %+v", full.Parts)
	}
	if full.Parts[0].Kind != "thinking" || full.Parts[1].Kind != "progress" || full.Parts[2].Kind != "thinking" || full.Parts[3].Kind != "text" {
		t.Fatalf("wrong interleave order: %+v", full.Parts)
	}

	// Incremental replay since cursor 2 returns only cursors 3..5.
	deltaRaw, err := rt.watchSnapshotSince(inst, "task-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	var deltaSnap liveSnapshot
	if err := json.Unmarshal(deltaRaw, &deltaSnap); err != nil {
		t.Fatal(err)
	}
	if len(deltaSnap.DeltaFrames) != 3 {
		t.Fatalf("expected 3 delta_frames, got %d", len(deltaSnap.DeltaFrames))
	}
	for i, raw := range deltaSnap.DeltaFrames {
		var f map[string]any
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		if int(f["cursor"].(float64)) != 3+i {
			t.Fatalf("delta[%d] cursor = %v, want %d", i, f["cursor"], 3+i)
		}
	}
}

func TestOnLLMNewRoundAndRejectedSentinel(t *testing.T) {
	prev := streamCoalesce
	streamCoalesce = 0
	t.Cleanup(func() { streamCoalesce = prev })

	var mu sync.Mutex
	var frames []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var f map[string]any
		if json.Unmarshal(raw, &f) == nil {
			mu.Lock()
			frames = append(frames, f)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	spec.HubLoopback = srv.URL
	if err := rt.Put(spec); err != nil {
		t.Fatal(err)
	}
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rt.noteGrant(spec.ID, "grant-nr")
	host := &agentHost{rt: rt, inst: inst, task: "task-1", request: "req-1"}
	host.OnToken("round1 draft")
	host.OnLLMNewRound()
	host.OnToken("round2 final")
	host.OnToken("\x02")

	mu.Lock()
	defer mu.Unlock()
	if len(frames) != 4 {
		t.Fatalf("frames = %+v", frames)
	}
	if frames[1]["event"] != "new_round" {
		t.Fatalf("expected new_round at index 1, got %v", frames[1])
	}
	if frames[2]["event"] != "token" || frames[2]["replace"] != true || frames[2]["text"] != "round2 final" {
		t.Fatalf("expected replace=true on first token after new_round, got %v", frames[2])
	}
	if frames[3]["event"] != "token" || frames[3]["replace"] != true || frames[3]["text"] != "" {
		t.Fatalf("expected replace=true empty token for \\x02 reset, got %v", frames[3])
	}
}

func TestCloudEditFileEditLinesAndWindowedReadFile(t *testing.T) {
	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := jailRoot(inst.dir, KindCoding)
	if err != nil {
		t.Fatal(err)
	}
	host := &agentHost{rt: rt, inst: inst, task: "task-edit", request: "req-edit", root: root, coding: true, turn: context.Background()}

	// Seed a 5-line file.
	writeRes := host.ExecuteTool("write_file", `{"path":"app.txt","content":"line1\nline2\nline3\nline4\nline5"}`)
	if !strings.Contains(writeRes, "已写入") {
		t.Fatalf("write_file = %q", writeRes)
	}
	// Windowed read_file with start_line and lines.
	readRes := host.ExecuteTool("read_file", `{"path":"app.txt","start_line":2,"lines":2,"line_numbers":true}`)
	if !strings.Contains(readRes, "2: line2") || !strings.Contains(readRes, "3: line3") || strings.Contains(readRes, "4: line4") {
		t.Fatalf("windowed read_file = %q", readRes)
	}
	// Surgical edit_file.
	editRes := host.ExecuteTool("edit_file", `{"path":"app.txt","old_string":"line2","new_string":"LINE_TWO"}`)
	if !strings.Contains(editRes, "已编辑") {
		t.Fatalf("edit_file = %q", editRes)
	}
	// Line-level edit_lines.
	lineRes := host.ExecuteTool("edit_lines", `{"path":"app.txt","op":"replace","start_line":4,"end_line":4,"new_content":"LINE_FOUR"}`)
	if !strings.Contains(lineRes, "已按行编辑") {
		t.Fatalf("edit_lines = %q", lineRes)
	}
	raw, err := os.ReadFile(filepath.Join(root, "app.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "line1\nLINE_TWO\nline3\nLINE_FOUR\nline5" {
		t.Fatalf("final file content = %q", string(raw))
	}
	// Jail escape blocked for edit_file & edit_lines.
	if res := host.ExecuteTool("edit_file", `{"path":"../git.json","old_string":"a","new_string":"b"}`); !strings.Contains(res, "超出工作区") {
		t.Fatalf("jail check failed: %q", res)
	}
}

func TestCloudDrawingRenderVisualPromptAndThumbnail(t *testing.T) {
	rt := openRuntime(t)
	spec := putKind(t, rt, KindSession)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := jailRoot(inst.dir, KindSession)
	if err != nil {
		t.Fatal(err)
	}
	host := &agentHost{rt: rt, inst: inst, task: "task-draw", request: "req-draw", root: root, turn: context.Background()}
	host.cfg.SupportsVision = true

	// Session prompt carries Mermaid visualization rules.
	prompt := host.BuildSystemPrompt("解释一下这个系统的架构", false)
	if !strings.Contains(prompt, "```mermaid") || !strings.Contains(prompt, "讲解配图") {
		t.Fatalf("session prompt missing visualization rules: %s", prompt)
	}

	// render_visual(card) renders a valid 960x540 PNG with vision image feedback.
	res := host.ExecuteToolStructured("render_visual", `{
		"kind":"card",
		"path":"charts/kpi.png",
		"title":"Q4 Performance",
		"subtitle":"Latency & Throughput",
		"metrics":[{"label":"P95","value":"42ms","note":"-35%"}],
		"bars":[{"label":"Local","value":100,"display":"100"},{"label":"Cloud","value":98,"display":"98"}],
		"footer":"MaClaw Cloud"
	}`)
	if !strings.Contains(res.Result, "charts/kpi.png") {
		t.Fatalf("render_visual(card) = %q", res.Result)
	}
	if len(res.ModelImages) != 1 || res.ModelImages[0].MIME != "image/png" {
		t.Fatalf("expected 1 vision ModelImage, got %d", len(res.ModelImages))
	}
	files := host.producedFiles()
	if len(files) == 0 || files[0] != "charts/kpi.png" {
		t.Fatalf("producedFiles = %v", files)
	}
	term := attachInlineThumbnail(map[string]any{"text": "done"}, root, files)
	if thumb, _ := term["thumbnail_base64"].(string); thumb == "" {
		t.Fatalf("expected inline thumbnail_base64 on terminal: %v", term)
	}

	// render_visual(svg) renders via visualCapture to PNG and saves visual preview.
	tinyPNG, _ := renderCloudInfoCardPNG(renderVisualArgs{Title: "SVG Preview"})
	host.visualCapture = func(string) (string, error) {
		return base64.StdEncoding.EncodeToString(tinyPNG), nil
	}
	svgRes := host.ExecuteToolStructured("render_visual", `{"kind":"svg","path":"charts/flow.svg","content":"<svg xmlns='http://www.w3.org/2000/svg' width='100' height='100'></svg>"}`)
	if !strings.Contains(svgRes.Result, "charts/flow.png") || len(svgRes.ModelImages) != 1 {
		t.Fatalf("render_visual(svg) = %+v", svgRes)
	}
}

func TestCloudBashStreamingAndArtifactDiscovery(t *testing.T) {
	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := jailRoot(inst.dir, KindCoding)
	if err != nil {
		t.Fatal(err)
	}
	var streamed []string
	out, err := RunBashStreaming(context.Background(), root, []string{"sh", "-c"}, func(line string) {
		streamed = append(streamed, line)
	})
	if err == nil {
		t.Fatalf("expected sh -c rejection, got out=%q", string(out))
	}
	out, err = RunBashStreaming(context.Background(), root, []string{"echo", "streaming-ok"}, func(line string) {
		streamed = append(streamed, line)
	})
	if err != nil || !strings.Contains(string(out), "streaming-ok") || len(streamed) == 0 {
		t.Fatalf("RunBashStreaming out=%q err=%v streamed=%v", string(out), err, streamed)
	}

	// Auto-discover image artifacts created via bash.
	host := &agentHost{rt: rt, inst: inst, task: "task-bash", request: "req-bash", root: root, coding: true, turn: context.Background()}
	pngBytes, _ := renderCloudInfoCardPNG(renderVisualArgs{Title: "FromBash"})
	srcPath := filepath.Join(root, "seed.bin")
	if err := os.WriteFile(srcPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = host.ExecuteTool("bash", `{"argv":["cp","seed.bin","plot.png"]}`)
	found := false
	for _, f := range host.producedFiles() {
		if f == "plot.png" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bash-generated plot.png was not auto-discovered in producedFiles: %v", host.producedFiles())
	}
}

func TestCloudGitStatusAndConsultAdvisor(t *testing.T) {
	advisorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"1) 需求核对：已满足\n2) 风险与验证方法：运行 go test\n3) 对之前建议的跟进：无"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(advisorSrv.Close)

	rt := openRuntime(t)
	spec := putKind(t, rt, KindCoding)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.SaveLLM(spec.ID, CustomLLM{
		URL:   advisorSrv.URL,
		Key:   "test-key",
		Model: "review-model",
	}); err != nil {
		t.Fatal(err)
	}
	root, err := jailRoot(inst.dir, KindCoding)
	if err != nil {
		t.Fatal(err)
	}
	host := &agentHost{
		rt:              rt,
		inst:            inst,
		task:            "task-adv",
		request:         "req-adv",
		root:            root,
		coding:          true,
		turn:            context.Background(),
		cfg:             rt.maclawCfg(inst),
		userRequirement: "修复流式传输排序问题",
	}

	// git_status degrades softly outside a git repo.
	gs := host.ExecuteTool("git_status", `{}`)
	if !strings.Contains(gs, "尚未初始化") {
		t.Fatalf("git_status non-git = %q", gs)
	}
	// git_status inside an initialized repo reports untracked files.
	if _, lookErr := exec.LookPath("git"); lookErr == nil {
		cmd := exec.Command("git", "init")
		cmd.Dir = root
		if err := cmd.Run(); err == nil {
			_ = os.WriteFile(filepath.Join(root, "new.go"), []byte("package x\n"), 0o644)
			gs2 := host.ExecuteTool("git_status", `{}`)
			if !strings.Contains(gs2, "new.go") {
				t.Fatalf("git_status repo = %q", gs2)
			}
		}
	}

	// consult_advisor uses review model slot and honestly marks same-model self-check.
	advice := host.ExecuteTool("consult_advisor", `{"question":"请核对是否漏了边界条件","context":"已加单写者队列"}`)
	if !strings.Contains(advice, "顾问自检意见") || !strings.Contains(advice, "需求核对") {
		t.Fatalf("consult_advisor = %q", advice)
	}

	// ask_user + current_datetime + office tools.
	dt := host.ExecuteTool("current_datetime", `{}`)
	if !strings.Contains(dt, "UTC") {
		t.Fatalf("current_datetime = %q", dt)
	}
	askOut := host.ExecuteTool("ask_user", `{"question":"要继续吗？","options":["继续","取消"]}`)
	askReq, ok := agent.ParseAskUserResult(askOut)
	if !ok || askReq.Question != "要继续吗？" || len(askReq.Options) != 2 {
		t.Fatalf("ask_user = %q parsed=%+v ok=%v", askOut, askReq, ok)
	}
	term := askUserTerminal(askReq, askReq.Question, "task-adv")
	if term["ask_user_question"] != "要继续吗？" || !strings.Contains(fmtString(term["ask_user_options_json"]), "继续") {
		t.Fatalf("askUserTerminal = %+v", term)
	}
}

func TestCloudOfficeToolsAndCJKCard(t *testing.T) {
	rt := openRuntime(t)
	spec := putKind(t, rt, KindSession)
	inst, err := rt.instance(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := jailRoot(inst.dir, KindSession)
	if err != nil {
		t.Fatal(err)
	}
	host := &agentHost{
		rt:      rt,
		inst:    inst,
		task:    "task-office",
		request: "req-office",
		root:    root,
		turn:    context.Background(),
	}

	// office write_docx + read_document inside jail, plus jail escape rejection.
	res := host.ExecuteTool("office", `{"action":"write_docx","file_path":"reports/summary.docx","title":"云端报告","content":"第一段正文内容"}`)
	if strings.HasPrefix(res, "Error:") {
		t.Fatalf("office write_docx failed: %s", res)
	}
	readRes := host.ExecuteTool("office", `{"action":"read_document","file_path":"reports/summary.docx"}`)
	if !strings.Contains(readRes, "第一段正文内容") {
		t.Fatalf("office read_document = %q", readRes)
	}
	escRes := host.ExecuteTool("office", `{"action":"write_docx","file_path":"../escape.docx","title":"bad","content":"bad"}`)
	if !strings.Contains(escRes, "工作区") && !strings.Contains(escRes, "越界") && !strings.Contains(escRes, "outside") {
		if _, statErr := os.Stat(filepath.Join(filepath.Dir(root), "escape.docx")); statErr == nil {
			t.Fatalf("office write_docx escaped workspace jail!")
		}
	}

	// Render a Chinese-only info card and verify it produces a valid PNG with rendered text ink pixels.
	pngBytes, err := renderCloudInfoCardPNG(renderVisualArgs{
		Title:    "云端季度营收总览",
		Subtitle: "核心指标与柱状对比",
		Metrics:  []visualCardMetric{{Label: "总收入", Value: "128万", Note: "同比增长"}},
		Bars:     []visualCardBar{{Label: "华东区", Value: 90, Display: "90万"}},
		Footer:   "数据来源：云端测试",
	})
	if err != nil || len(pngBytes) < 1000 {
		t.Fatalf("CJK card render err=%v len=%d", err, len(pngBytes))
	}
	// cappedBashBuffer bounds memory even when writes exceed bashOutputCap.
	buf := &cappedBashBuffer{limit: bashOutputCap + 1}
	chunk := bytes.Repeat([]byte("A"), 10000)
	for i := 0; i < 10; i++ {
		n, werr := buf.Write(chunk)
		if werr != nil || n != len(chunk) {
			t.Fatalf("cappedBashBuffer write n=%d err=%v", n, werr)
		}
	}
	if len(buf.Bytes()) != bashOutputCap+1 {
		t.Fatalf("cappedBashBuffer len=%d, want %d", len(buf.Bytes()), bashOutputCap+1)
	}
	capped := capBashOutput(buf.Bytes())
	if !strings.Contains(string(capped), "输出已截断") {
		t.Fatalf("capBashOutput did not mark truncation")
	}
}

func TestCloudReadToolResultInstanceIsolation(t *testing.T) {
	rt := openRuntime(t)
	specA := putKind(t, rt, KindSession)
	specB := putKind(t, rt, KindSession)
	instA, err := rt.instance(specA.ID)
	if err != nil {
		t.Fatal(err)
	}
	instB, err := rt.instance(specB.ID)
	if err != nil {
		t.Fatal(err)
	}
	rootA, _ := jailRoot(instA.dir, KindSession)
	rootB, _ := jailRoot(instB.dir, KindSession)
	hostA := &agentHost{rt: rt, inst: instA, task: "task-a", request: "req-a", root: rootA, turn: context.Background()}
	hostB := &agentHost{rt: rt, inst: instB, task: "task-b", request: "req-b", root: rootB, turn: context.Background()}

	// Verify agentHost implements agent.ToolResultProjector.
	var _ agent.ToolResultProjector = hostA

	huge := strings.Repeat("header-line\n", 400) + "NEEDLE_SECRET_TENANT_A=42\n" + strings.Repeat("footer-line\n", 400)
	preview := hostA.ProjectToolResult("bash", agent.ToolExecutionResult{Result: huge})
	if !strings.Contains(preview, "[tool_result_handle]") {
		t.Fatalf("expected [tool_result_handle] in projected preview, got len=%d", len(preview))
	}
	var handleID string
	for _, line := range strings.Split(preview, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "id:") {
			handleID = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "id:"))
			break
		}
	}
	if handleID == "" {
		t.Fatalf("could not parse handle id from preview:\n%s", preview)
	}

	// Owner instance can read back and search the spilled result.
	gotA := hostA.ExecuteTool("read_tool_result", fmt.Sprintf(`{"id":%q,"query":"NEEDLE_SECRET_TENANT_A"}`, handleID))
	if !strings.Contains(gotA, "NEEDLE_SECRET_TENANT_A=42") {
		t.Fatalf("hostA read_tool_result failed: %q", gotA)
	}

	// Different instance CANNOT read hostA's handle (even if spoofing session_key or path).
	gotB := hostB.ExecuteTool("read_tool_result", fmt.Sprintf(`{"id":%q,"session_key":%q}`, handleID, hostA.toolResultSessionKey()))
	if strings.Contains(gotB, "NEEDLE_SECRET_TENANT_A") || !strings.HasPrefix(gotB, "error:") {
		t.Fatalf("cross-tenant read_tool_result must fail, got: %q", gotB)
	}
	gotPathProbe := hostB.ExecuteTool("read_tool_result", `{"path":"/etc/passwd"}`)
	if !strings.HasPrefix(gotPathProbe, "error:") {
		t.Fatalf("raw path probe must be rejected, got: %q", gotPathProbe)
	}
}
