package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readGUIIntakeShadowLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) == 2 && lines[0] != "" && lines[1] != "" {
				out := make([]map[string]any, 0, 2)
				for _, line := range lines {
					var rec map[string]any
					if err := json.Unmarshal([]byte(line), &rec); err != nil {
						t.Fatalf("decode shadow record: %v", err)
					}
					out = append(out, rec)
				}
				return out
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("shadow log did not receive 2 records at %s", path)
	return nil
}

func TestBubaoIntakeShadowOutcomeKindMapping(t *testing.T) {
	cases := map[string]string{
		"create_task":   "new",
		"schedule":      "new",
		"manage_cloud":  "new",
		"status_query":  "status",
		"status_census": "status",
		"status_list":   "status",
		"pause":         "pause",
		"resume":        "continue",
		"delete":        "stop",
		"command":       "supplement",
		"improve":       "change",
		"dispatch":      "",
		"config":        "",
		"unknown":       "",
	}
	for kind, want := range cases {
		if got := bubaoIntakeShadowOutcomeKind(kind); got != want {
			t.Fatalf("bubaoIntakeShadowOutcomeKind(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestBubaoRecordIntakeShadowWritesPairedRecords(t *testing.T) {
	t.Setenv(guiIntakeLocalModeEnv, "shadow")
	logPath := filepath.Join(t.TempDir(), "intake_local_shadow.jsonl")
	t.Setenv(guiIntakeLocalLogEnv, logPath)
	useGUIIntakeShadowHead(t, guiIntakeShadowTestHead(t))
	app := guiIntakeShadowTestApp(t)

	app.BubaoRecordIntakeShadow(BubaoIntakeShadowRequest{
		RequestID: "bubao-req-1",
		Text:      "顺便把结论写成文档",
		Prev:      "整理一下这些记录",
		Kind:      "command",
		Phase:     "execute",
		TargetID:  "st-1",
		Tasks: []BubaoIntakeShadowTask{
			{ID: "st-1", Text: "整理这些记录"},
			{ID: "  ", Text: "空 id 丢弃"},
			{ID: "st-2", Text: "   "},
		},
	})

	recs := readGUIIntakeShadowLog(t, logPath)
	local, remote := recs[0], recs[1]
	if local["source"] != bubaoIntakeShadowSource || remote["source"] != bubaoIntakeShadowSource {
		t.Fatalf("source mismatch: local=%v remote=%v", local["source"], remote["source"])
	}
	if local["bot_id"] != bubaoIntakeShadowBotID || local["request_id"] != "bubao-req-1" {
		t.Fatalf("local keys mismatch: %+v", local)
	}
	if local["prev"] != "整理一下这些记录" || local["text"] != "顺便把结论写成文档" {
		t.Fatalf("local text/prev mismatch: %+v", local)
	}
	running, ok := local["running"].([]any)
	if !ok || len(running) != 1 {
		t.Fatalf("local running should keep only the complete row: %+v", local["running"])
	}
	if local["answer"] == "" || local["answer"] == nil {
		t.Fatalf("local head answer missing: %+v", local)
	}
	if remote["kind"] != "supplement" || remote["external_kind"] != "command" || remote["run_id"] != "st-1" {
		t.Fatalf("remote outcome mismatch: %+v", remote)
	}
	if local["content_sha1"] == "" || local["content_sha1"] != remote["content_sha1"] {
		t.Fatalf("content hashes must match: %+v / %+v", local, remote)
	}
}

func TestBubaoRecordIntakeShadowSkipsEmptyText(t *testing.T) {
	t.Setenv(guiIntakeLocalModeEnv, "shadow")
	logPath := filepath.Join(t.TempDir(), "intake_local_shadow.jsonl")
	t.Setenv(guiIntakeLocalLogEnv, logPath)
	useGUIIntakeShadowHead(t, guiIntakeShadowTestHead(t))
	app := guiIntakeShadowTestApp(t)
	app.BubaoRecordIntakeShadow(BubaoIntakeShadowRequest{Text: "   ", Kind: "status_query"})
	time.Sleep(120 * time.Millisecond)
	if _, err := os.Stat(logPath); err == nil {
		raw, _ := os.ReadFile(logPath)
		if len(strings.TrimSpace(string(raw))) > 0 {
			t.Fatalf("empty text must not write a shadow record: %s", raw)
		}
	}
}

func TestAgentIntakeShadowOutcomeMapping(t *testing.T) {
	base := func() *agentIntakeShadowAttempt {
		return &agentIntakeShadowAttempt{
			snap:         &guiIntakeShadowSnap{text: "继续"},
			sessionKey:   "desktop-user",
			allBeforeIDs: map[string]struct{}{},
		}
	}
	cases := []struct {
		name    string
		mutate  func(*agentIntakeShadowAttempt)
		resp    *IMAgentResponse
		want    string
		wantRun string
	}{
		{name: "stop", resp: &IMAgentResponse{ResponseSource: "chat_task_stop"}, want: "stop"},
		{name: "status", resp: &IMAgentResponse{ResponseSource: "chat_task_status"}, want: "status"},
		{
			name:   "follow-up",
			mutate: func(a *agentIntakeShadowAttempt) { a.firstOpenID = "ct-1" },
			resp:   &IMAgentResponse{ResponseSource: "chat_task_follow_up"},
			want:   "supplement", wantRun: "ct-1",
		},
		{name: "error", resp: &IMAgentResponse{Error: "boom", ResponseSource: "shared_agent_loop"}, want: ""},
		{name: "new-task-flag", mutate: func(a *agentIntakeShadowAttempt) { a.startNewTask = true }, resp: &IMAgentResponse{ResponseSource: "shared_agent_loop"}, want: "new"},
		{
			name: "open-work-is-change",
			mutate: func(a *agentIntakeShadowAttempt) {
				a.openBeforeIDs = []string{"ct-1"}
				a.firstOpenID = "ct-1"
			},
			resp: &IMAgentResponse{ResponseSource: "shared_agent_loop"},
			want: "change", wantRun: "ct-1",
		},
		{
			name: "coding-tab-first-line",
			mutate: func(a *agentIntakeShadowAttempt) {
				a.codingWorkbench = true
				a.projectPath = "D:/proj"
			},
			resp: &IMAgentResponse{ResponseSource: "shared_agent_loop"},
			want: "new",
		},
		{
			name: "coding-tab-continuation",
			mutate: func(a *agentIntakeShadowAttempt) {
				a.codingWorkbench = true
				a.projectPath = "D:/proj"
				a.prev = "继续写"
			},
			resp: &IMAgentResponse{ResponseSource: "shared_agent_loop"},
			want: "change",
		},
		{name: "project-path-new", mutate: func(a *agentIntakeShadowAttempt) { a.projectPath = "D:/proj" }, resp: &IMAgentResponse{ResponseSource: "shared_agent_loop"}, want: "new"},
		{name: "local-chat-reply", resp: &IMAgentResponse{ResponseSource: "shared_agent_loop"}, want: "reply"},
	}
	for _, tc := range cases {
		attempt := base()
		if tc.mutate != nil {
			tc.mutate(attempt)
		}
		kind, external, runID := agentIntakeShadowOutcome(attempt, nil, tc.resp)
		if kind != tc.want {
			t.Fatalf("%s: kind = %q, want %q", tc.name, kind, tc.want)
		}
		if tc.wantRun != "" && runID != tc.wantRun {
			t.Fatalf("%s: runID = %q, want %q", tc.name, runID, tc.wantRun)
		}
		if external != strings.TrimSpace(tc.resp.ResponseSource) {
			t.Fatalf("%s: externalKind = %q", tc.name, external)
		}
	}
}

func TestAgentIntakeShadowSkipsHostAndSlashTurns(t *testing.T) {
	t.Setenv(guiIntakeLocalModeEnv, "shadow")
	useGUIIntakeShadowHead(t, guiIntakeShadowTestHead(t))
	app := guiIntakeShadowTestApp(t)
	handler := &IMMessageHandler{app: app}
	msg := IMUserMessage{UserID: "desktop-user", Platform: desktopPlatform, Text: "继续"}
	if got := app.agentIntakeShadowBegin(handler, AIAssistantSendRequest{HostAuthored: true}, msg, "req-host", "继续", "desktop-user", "", false); got != nil {
		t.Fatalf("host-authored turn must be skipped: %+v", got)
	}
	if got := app.agentIntakeShadowBegin(handler, AIAssistantSendRequest{}, msg, "req-slash", "/plan approve", "desktop-user", "", false); got != nil {
		t.Fatalf("slash command must be skipped: %+v", got)
	}
	if got := app.agentIntakeShadowBegin(nil, AIAssistantSendRequest{}, msg, "req-nil", "继续", "desktop-user", "", false); got != nil {
		t.Fatalf("nil app must be skipped: %+v", got)
	}
}

func TestAgentIntakeShadowBeginAndCompleteWritesPairedRecords(t *testing.T) {
	t.Setenv(guiIntakeLocalModeEnv, "shadow")
	logPath := filepath.Join(t.TempDir(), "intake_local_shadow.jsonl")
	t.Setenv(guiIntakeLocalLogEnv, logPath)
	useGUIIntakeShadowHead(t, guiIntakeShadowTestHead(t))
	app := guiIntakeShadowTestApp(t)
	handler := &IMMessageHandler{app: app}
	msg := IMUserMessage{UserID: "desktop-user", Platform: desktopPlatform, Text: "任务现在怎么样"}
	attempt := app.agentIntakeShadowBegin(handler, AIAssistantSendRequest{}, msg, "agent-req-1", "任务现在怎么样", "desktop-user", "", false)
	if attempt == nil {
		t.Fatalf("expected a shadow attempt for a direct user turn")
	}
	app.agentIntakeShadowComplete(attempt, handler, &IMAgentResponse{Text: "还在跑。", ResponseSource: "chat_task_status"})

	recs := readGUIIntakeShadowLog(t, logPath)
	local, remote := recs[0], recs[1]
	if local["source"] != agentIntakeShadowSource || remote["source"] != agentIntakeShadowSource {
		t.Fatalf("source mismatch: %v / %v", local["source"], remote["source"])
	}
	if local["request_id"] != "agent-req-1" || local["bot_id"] != agentIntakeShadowBotID {
		t.Fatalf("local keys mismatch: %+v", local)
	}
	if local["answer"] == "" || local["answer"] == nil {
		t.Fatalf("local head answer missing: %+v", local)
	}
	if remote["kind"] != "status" || remote["external_kind"] != "chat_task_status" {
		t.Fatalf("remote outcome mismatch: %+v", remote)
	}
}
