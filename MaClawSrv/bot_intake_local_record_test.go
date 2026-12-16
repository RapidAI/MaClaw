package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
)

func TestSrvIntakeShadowLogRecordsStateAndRemoteOutcome(t *testing.T) {
	path := filepath.Join(t.TempDir(), "intake_shadow.jsonl")
	t.Setenv("MACLAW_INTAKE_LOCAL_LOG", path)
	defer srvCloseIntakeShadowLog()

	p := agentservice.Principal{TenantID: "tenant_a", UserID: "user_a"}
	in := agentservice.BotIntakeInput{
		BotID:   "bot_a",
		Content: "  把报表改成 PDF  ",
		Lang:    "zh",
		Phase:   "execute",
		Earlier: []string{"用户: 整理销售报表", "助手: 好的"},
	}
	running := []agentservice.BotIntakeRun{
		{RunID: "run_1", Task: "整理销售报表"},
	}
	d := newSrvLocalIntakeDecider()
	d.record(p, in, "把报表改成 PDF", running, decision.Verdict{
		Action: decision.ActionChange, TaskID: "run_1", Conf: 0.91,
	}, "{\"kind\":\"change\",\"run\":1}")

	srvRecordIntakeRemote(p, "inst_a", in, agentservice.BotIntake{
		Kind: "change", RunID: "run_1", Pace: "direct", Phase: "execute",
	})

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read shadow log: %v", err)
	}
	lines := 0
	var local, remote map[string]any
	for _, b := range splitLines(raw) {
		if len(b) == 0 {
			continue
		}
		lines++
		var rec map[string]any
		if err := json.Unmarshal(b, &rec); err != nil {
			t.Fatalf("bad json line: %v", err)
		}
		switch rec["type"] {
		case "local":
			local = rec
		case "remote":
			remote = rec
		}
	}
	if lines != 2 || local == nil || remote == nil {
		t.Fatalf("want 1 local + 1 remote line, got lines=%d local=%v remote=%v", lines, local != nil, remote != nil)
	}
	if local["content_sha1"] != remote["content_sha1"] {
		t.Fatalf("content hash mismatch: local=%v remote=%v", local["content_sha1"], remote["content_sha1"])
	}
	if local["text"] != "把报表改成 PDF" || local["prev"] != "整理销售报表" {
		t.Fatalf("local context mismatch: text=%v prev=%v", local["text"], local["prev"])
	}
	if local["opening"] != false || local["bot_id"] != "bot_a" || local["action"] != decision.ActionChange {
		t.Fatalf("local fields mismatch: %v", local)
	}
	runs, ok := local["running"].([]any)
	if !ok || len(runs) != 1 {
		t.Fatalf("running state not recorded: %v", local["running"])
	}
	first, _ := runs[0].(map[string]any)
	if first["run_id"] != "run_1" || first["task"] != "整理销售报表" {
		t.Fatalf("running task mismatch: %v", first)
	}
	if remote["kind"] != "change" || remote["run_id"] != "run_1" || remote["instance"] != "inst_a" {
		t.Fatalf("remote fields mismatch: %v", remote)
	}
}

func TestSrvIntakeShadowLogCreatesParentDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "logs", "intake_shadow.jsonl")
	t.Setenv("MACLAW_INTAKE_LOCAL_LOG", path)
	defer srvCloseIntakeShadowLog()
	srvRecordIntakeRemote(agentservice.Principal{}, "inst", agentservice.BotIntakeInput{BotID: "bot_a", Content: "你好"}, agentservice.BotIntake{Kind: "reply"})
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("shadow log not created under missing parent dir: %v", err)
	}
}

func TestSrvIntakeShadowLogNoopsWithoutPath(t *testing.T) {
	t.Setenv("MACLAW_INTAKE_LOCAL_LOG", "")
	srvCloseIntakeShadowLog()
	in := agentservice.BotIntakeInput{BotID: "bot_a", Content: "你好"}
	srvRecordIntakeRemote(agentservice.Principal{}, "inst", in, agentservice.BotIntake{Kind: "reply"})
}

func splitLines(b []byte) [][]byte {
	out := [][]byte{}
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, b[start:])
	}
	return out
}
