package guiapp

import (
	"crypto/sha1"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
)

type guiIntakeShadowFakeEmbedder struct {
	dim int
}

func (f guiIntakeShadowFakeEmbedder) embed(text string) []float32 {
	v := make([]float32, f.dim)
	h := sha1.Sum([]byte(text))
	for i := range v {
		v[i] = (float32(h[i%len(h)]) - 127.5) / 127.5
	}
	v[0] += 1.5
	return v
}

func (f guiIntakeShadowFakeEmbedder) Embed(text string) ([]float32, error) {
	return f.embed(text), nil
}

func (f guiIntakeShadowFakeEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, text := range texts {
		out[i] = f.embed(text)
	}
	return out, nil
}

func (f guiIntakeShadowFakeEmbedder) Dim() int { return f.dim }
func (f guiIntakeShadowFakeEmbedder) Close()   {}

func guiIntakeShadowTestHead(t *testing.T) string {
	t.Helper()
	p := filepath.Join("..", "corelib", "intent", "decision", "testdata", "decision_head.json")
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatalf("abs head path: %v", err)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("test head missing: %v", err)
	}
	return abs
}

// useGUIIntakeShadowHead swaps the head path and resets the singleton cache so
// one test cannot leak a loaded model into another.
func useGUIIntakeShadowHead(t *testing.T, path string) {
	t.Helper()
	old := guiIntakeShadowHeadPath
	guiIntakeShadowHeadPath = func(*App) string { return path }
	reset := func() {
		guiIntakeShadow.mu.Lock()
		guiIntakeShadow.head = nil
		guiIntakeShadow.headRead = false
		guiIntakeShadow.headRetryAt = time.Time{}
		guiIntakeShadow.mu.Unlock()
	}
	reset()
	t.Cleanup(func() {
		guiIntakeShadowHeadPath = old
		reset()
	})
}

func guiIntakeShadowTestApp(t *testing.T) *App {
	t.Helper()
	app := &App{testHomeDir: t.TempDir()}
	app.intentEmbedder = guiIntakeShadowFakeEmbedder{dim: 1024}
	return app
}

func guiIntakeShadowClearActiveRuns(t *testing.T) {
	t.Helper()
	activeDesktopRunsMu.Lock()
	prev := activeDesktopRuns
	activeDesktopRuns = make(map[string]*ActiveDesktopRun)
	activeDesktopRunsMu.Unlock()
	t.Cleanup(func() {
		activeDesktopRunsMu.Lock()
		activeDesktopRuns = prev
		activeDesktopRunsMu.Unlock()
	})
}

func TestGUIIntakeShadowCaptureSnapshot(t *testing.T) {
	t.Setenv(guiIntakeLocalModeEnv, "shadow")
	useGUIIntakeShadowHead(t, guiIntakeShadowTestHead(t))
	app := guiIntakeShadowTestApp(t)
	guiIntakeShadowClearActiveRuns(t)

	messages := `[
		{"id":"m1","role":"user","content":"先把桌面文件按项目整理到文件夹"},
		{"id":"m2","role":"assistant","content":"好的，我正在整理。"},
		{"id":"m3","role":"user","content":"只保留文档，其他移到归档"},
		{"id":"m4","role":"assistant","content":"","pending":true}
	]`
	if err := app.SaveDesktopBotLocalStore(`{"transcripts":[{"user_id":"u1","bot_id":"bot_alpha","messages":` + messages + `}]}`); err != nil {
		t.Fatalf("save transcript: %v", err)
	}
	activeDesktopRunsMu.Lock()
	activeDesktopRuns["bot_alpha\x00run_live"] = &ActiveDesktopRun{
		BotID: "bot_alpha", RunID: "run_live", RequestID: "req_live",
		TaskText: "把桌面文件按项目整理到文件夹", StartedAt: time.Now().Add(-2 * time.Minute),
	}
	activeDesktopRuns["bot_alpha\x00req_now"] = &ActiveDesktopRun{
		BotID: "bot_alpha", RequestID: "req_now", TaskText: "只保留文档，其他移到归档",
		StartedAt: time.Now(),
	}
	activeDesktopRuns["bot_alpha\x00run_wait"] = &ActiveDesktopRun{
		BotID: "bot_alpha", RunID: "run_wait", RequestID: "req_wait",
		TaskText: "等待用户回复的任务", StartedAt: time.Now().Add(-time.Minute), WaitingForUser: true,
	}
	activeDesktopRuns["bot_other\x00run_other"] = &ActiveDesktopRun{
		BotID: "bot_other", RunID: "run_other", RequestID: "req_other",
		TaskText: "另一个机器人的任务", StartedAt: time.Now().Add(-time.Minute),
	}
	activeDesktopRunsMu.Unlock()

	snap := app.guiIntakeShadowCapture("bot_alpha", "req_now", "只保留文档，其他移到归档", "execute", "", "", "")
	if snap == nil {
		t.Fatalf("expected a shadow snapshot")
	}
	if snap.model == nil || snap.embedder == nil {
		t.Fatalf("snapshot missing model/embedder: %+v", snap)
	}
	if len(snap.running) != 1 || snap.running[0].ID != "run_live" {
		t.Fatalf("running snapshot mismatch: %+v", snap.running)
	}
	if snap.running[0].Text != "把桌面文件按项目整理到文件夹" {
		t.Fatalf("running task text mismatch: %q", snap.running[0].Text)
	}
	if snap.prev != "先把桌面文件按项目整理到文件夹" {
		t.Fatalf("prev mismatch: %q", snap.prev)
	}
	if !strings.HasSuffix(snap.logPath, filepath.Join("logs", "intake_local_shadow.jsonl")) {
		t.Fatalf("log path mismatch: %q", snap.logPath)
	}

	// Button/action commands and explicit-new continuations skip intake and
	// must not produce a shadow sample.
	if got := app.guiIntakeShadowCapture("bot_alpha", "req_action", "只保留文档", "execute", "stop", "", ""); got != nil {
		t.Fatalf("action command must be skipped, got %+v", got)
	}
	if got := app.guiIntakeShadowCapture("bot_alpha", "req_new", "只保留文档", "execute", "", "bot_alpha", ""); got != nil {
		t.Fatalf("explicit new continuation must be skipped, got %+v", got)
	}
	if got := app.guiIntakeShadowCapture("bot_alpha", "req_empty", "   ", "execute", "", "", ""); got != nil {
		t.Fatalf("empty text must be skipped, got %+v", got)
	}
}

func TestGUIIntakeShadowDisabledOrMissingHead(t *testing.T) {
	t.Setenv(guiIntakeLocalModeEnv, "off")
	useGUIIntakeShadowHead(t, guiIntakeShadowTestHead(t))
	app := guiIntakeShadowTestApp(t)
	if snap := app.guiIntakeShadowCapture("bot_alpha", "req_1", "帮我看下进度", "execute", "", "", ""); snap != nil {
		t.Fatalf("off mode must skip, got %+v", snap)
	}

	t.Setenv(guiIntakeLocalModeEnv, "shadow")
	useGUIIntakeShadowHead(t, filepath.Join(t.TempDir(), "missing_head.json"))
	if snap := app.guiIntakeShadowCapture("bot_alpha", "req_2", "帮我看下进度", "execute", "", "", ""); snap != nil {
		t.Fatalf("missing head must skip, got %+v", snap)
	}
}

func TestGUIIntakeShadowProcessWritesPairedRecords(t *testing.T) {
	head, err := decision.LoadModel(guiIntakeShadowTestHead(t))
	if err != nil {
		t.Fatalf("load head: %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "intake_local_shadow.jsonl")
	st := newGUIIntakeShadowState()
	start := time.Now().Add(-time.Second)
	job := guiIntakeShadowJob{
		snap: guiIntakeShadowSnap{
			at:        start,
			botID:     "bot_alpha",
			requestID: "req_1",
			text:      "把结果另存为表格",
			phase:     "execute",
			prev:      "整理一下这些记录",
			running:   []decision.Task{{ID: "run_1", Text: "整理这些记录"}},
			logPath:   logPath,
			model:     head,
			embedder:  guiIntakeShadowFakeEmbedder{dim: head.Dim},
		},
		out: guiIntakeShadowOutcome{
			at:        time.Now(),
			kind:      "supplement",
			runID:     "run_1",
			pace:      "direct",
			phase:     "execute",
			spec:      true,
			undecided: true,
			status:    "settled",
			accepted:  true,
		},
	}
	st.process(job)

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read shadow log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 records, got %d: %s", len(lines), raw)
	}
	var local, remote map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &local); err != nil {
		t.Fatalf("decode local: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &remote); err != nil {
		t.Fatalf("decode remote: %v", err)
	}
	if local["type"] != "local" || local["source"] != guiIntakeShadowSource {
		t.Fatalf("local header mismatch: %+v", local)
	}
	if remote["type"] != "remote" || remote["source"] != guiIntakeShadowSource {
		t.Fatalf("remote header mismatch: %+v", remote)
	}
	if local["bot_id"] != "bot_alpha" || local["request_id"] != "req_1" {
		t.Fatalf("local key mismatch: %+v", local)
	}
	if local["prev"] != "整理一下这些记录" {
		t.Fatalf("local prev mismatch: %q", local["prev"])
	}
	running, ok := local["running"].([]any)
	if !ok || len(running) != 1 {
		t.Fatalf("local running mismatch: %+v", local["running"])
	}
	if _, ok := local["conf"].(float64); !ok {
		t.Fatalf("local conf missing: %+v", local["conf"])
	}
	if local["answer"] == "" || local["answer"] == nil {
		t.Fatalf("local answer missing: %+v", local)
	}
	if local["content_sha1"] != remote["content_sha1"] || local["content_sha1"] == "" {
		t.Fatalf("content hash not shared: local=%v remote=%v", local["content_sha1"], remote["content_sha1"])
	}
	if remote["kind"] != "supplement" || remote["run_id"] != "run_1" {
		t.Fatalf("remote outcome mismatch: %+v", remote)
	}
	if remote["pace"] != "direct" || remote["phase"] != "execute" || remote["spec"] != true || remote["undecided"] != true {
		t.Fatalf("remote intake fields mismatch: %+v", remote)
	}
	if remote["accepted"] != true || remote["status"] != "settled" {
		t.Fatalf("remote flags mismatch: %+v", remote)
	}
	if _, err := time.Parse(time.RFC3339Nano, local["ts"].(string)); err != nil {
		t.Fatalf("local ts invalid: %v", err)
	}
	if _, err := time.Parse(time.RFC3339Nano, remote["ts"].(string)); err != nil {
		t.Fatalf("remote ts invalid: %v", err)
	}
}

func TestGUIIntakeShadowWorkerWritesLog(t *testing.T) {
	head, err := decision.LoadModel(guiIntakeShadowTestHead(t))
	if err != nil {
		t.Fatalf("load head: %v", err)
	}
	logPath := filepath.Join(t.TempDir(), "intake_local_shadow.jsonl")
	st := newGUIIntakeShadowState()
	st.enqueue(guiIntakeShadowJob{
		snap: guiIntakeShadowSnap{
			at:        time.Now(),
			botID:     "bot_worker",
			requestID: "req_worker",
			text:      "帮我继续刚才的任务",
			running:   []decision.Task{{ID: "run_w", Text: "生成一份周报"}},
			logPath:   logPath,
			model:     head,
			embedder:  guiIntakeShadowFakeEmbedder{dim: head.Dim},
		},
		out: guiIntakeShadowOutcome{at: time.Now(), kind: "new", accepted: true, status: "running"},
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(logPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			if lines := strings.Split(strings.TrimSpace(string(raw)), "\n"); len(lines) == 2 {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("shadow worker did not write both records to %s", logPath)
}

func TestGUIIntakeAnswerFromVerdictMapping(t *testing.T) {
	cases := []struct {
		action string
		task   string
		want   string
	}{
		{decision.ActionChat, "", "\"kind\":\"reply\""},
		{decision.ActionNew, "", "\"kind\":\"new\""},
		{decision.ActionStatus, "", "\"kind\":\"status\""},
		{decision.ActionSupplement, "run_1", "\"kind\":\"supplement\""},
		{decision.ActionChange, "run_1", "\"kind\":\"change\""},
		{decision.ActionControl, "run_1", ""},
	}
	running := []decision.Task{{ID: "run_1", Text: "整理记录"}}
	for _, tc := range cases {
		ans := guiIntakeAnswerFromVerdict(decision.Verdict{Action: tc.action, TaskID: tc.task, Conf: 0.9}, "正文", running)
		if tc.want == "" && ans != "" {
			t.Fatalf("action %s: expected empty answer, got %q", tc.action, ans)
		}
		if tc.want != "" && !strings.Contains(ans, tc.want) {
			t.Fatalf("action %s: answer %q missing %q", tc.action, ans, tc.want)
		}
	}
	if ans := guiIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionSupplement, TaskID: "run_1", Undecided: true}, "正文", running); ans != "" {
		t.Fatalf("undecided must not answer, got %q", ans)
	}
}
