package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func assignReq(run string) agentruntime.TurnRequest {
	inst := agentservice.Instance{ID: "inst_a", Metadata: map[string]string{"hub_user_id": "alice", "hub_tenant_id": "tenant-a"}}
	return agentruntime.TurnRequest{Scope: agentruntime.Scope{RunID: run}, Input: agentservice.ExecuteRequest{Instance: inst}}
}

func TestDesktopReportStateMapsKindAndEndsTurnOnQuestion(t *testing.T) {
	useTempMultibotState(t)
	var got []map[string]any
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		got = append(got, body)
		return map[string]any{"id": "n"}, nil
	}
	defer func() { desktopRemoteNotify = nil }()
	out, err := desktopNotifyMain(context.Background(), assignReq("r1"), map[string]any{"action": "report", "state": "waiting_human", "message": "用哪个标题?", "reply_to": "d1"})
	if err != nil || !strings.Contains(out, "end this turn") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if b := got[0]; b["kind"] != "question" || b["state"] != "waiting_human" || b["expects_reply"] != true {
		t.Fatalf("body = %#v", b)
	}
	if _, err := desktopNotifyMain(context.Background(), assignReq("r1"), map[string]any{"action": "report", "state": "completed", "message": "好了", "answer_to": "q9"}); err != nil {
		t.Fatal(err)
	}
	if b := got[1]; b["kind"] != "done" || b["answer_to"] != "q9" || b["expects_reply"] != nil {
		t.Fatalf("body = %#v", b)
	}
}

func TestDesktopAssignmentActions(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		paths, bodies = append(paths, path), append(bodies, body)
		if strings.HasSuffix(path, "/assignments") {
			return map[string]any{"items": []any{map[string]any{"id": "d1", "target_bot": "bot_b", "state": "completed", "task": "写稿", "reviewer": "bot_c"}}}, nil
		}
		return map[string]any{"id": "d1", "state": "returned"}, nil
	}
	defer func() { desktopRemoteAssign = nil }()
	out, err := desktopAssignmentAction(context.Background(), assignReq("r"), "list_assignments", nil)
	if err != nil || !strings.Contains(out, "ASSIGNMENT id=d1 to=bot_b state=completed reviewer=bot_c") {
		t.Fatalf("list = %q %v", out, err)
	}
	if _, err := desktopAssignmentAction(context.Background(), assignReq("r"), "return_result", map[string]any{}); err == nil {
		t.Fatal("missing id must fail")
	}
	out, err = desktopAssignmentAction(context.Background(), assignReq("r"), "return_result", map[string]any{"assignment_id": "d1", "note": "太长"})
	if err != nil || !strings.Contains(out, "returned") || bodies[1]["verdict"] != "returned" || bodies[1]["note"] != "太长" {
		t.Fatalf("review = %q %v %#v", out, err, bodies)
	}
	t.Setenv("MACLAW_ASSIGNMENTS", "off")
	if _, err := desktopAssignmentAction(context.Background(), assignReq("r"), "list_assignments", nil); err == nil || desktopAssignmentToolHint() != "" {
		t.Fatal("kill switch")
	}
}

func TestDesktopSayPostsAndSkipsRepeat(t *testing.T) {
	calls := 0
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		calls++
		if path != "/api/v1/desktop-services/say" || body["text"] == "" {
			t.Fatalf("path=%s body=%#v", path, body)
		}
		if calls == 2 {
			return nil, fmt.Errorf("ALREADY_SAID by bot_main")
		}
		return map[string]any{"id": "s1"}, nil
	}
	defer func() { desktopRemoteAssign = nil }()
	if out, err := desktopSay(context.Background(), assignReq("r"), map[string]any{"message": "好了"}); err != nil || !strings.HasPrefix(out, "SAID to the person: ") {
		t.Fatalf("%q %v", out, err)
	}
	if out, err := desktopSay(context.Background(), assignReq("r"), map[string]any{"message": "好了!"}); err != nil || !strings.Contains(out, "already_said") {
		t.Fatalf("%q %v", out, err)
	}
}

func roomWakeReq(run, roomID string) agentruntime.TurnRequest {
	req := assignReq(run)
	in := req.Input.(agentservice.ExecuteRequest)
	in.Instance.Metadata["hub_bot"] = "1"
	in.Message.Metadata = map[string]string{"bot_wake": "1", "bot_room": "1"}
	if roomID != "" {
		in.Message.Metadata["bot_room_id"] = roomID
	}
	req.Input = in
	return req
}

func TestDesktopSayFillsTheSingleRoomAndRefusesAMissingOne(t *testing.T) {
	var got []map[string]any
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		got = append(got, body)
		return map[string]any{"id": "s"}, nil
	}
	defer func() { desktopRemoteAssign = nil }()
	out, err := desktopSay(context.Background(), roomWakeReq("room-missing", ""), map[string]any{"message": "你好"})
	if err != nil || !strings.Contains(out, "NOT SENT") || !strings.Contains(out, "action=say") || len(got) != 0 {
		t.Fatalf("missing = %q %v calls=%d", out, err, len(got))
	}
	out, err = desktopSay(context.Background(), roomWakeReq("room-fill", "room_a"), map[string]any{"message": "你好"})
	if err != nil || !strings.HasPrefix(out, "SAID to the person: ") || len(got) != 1 || got[0]["room"] != "room_a" {
		t.Fatalf("fill = %q %v %#v", out, err, got)
	}
	out, err = desktopSay(context.Background(), roomWakeReq("room-explicit", "room_a"), map[string]any{"message": "在的", "room": "room_b"})
	if err != nil || len(got) != 2 || got[1]["room"] != "room_a" {
		t.Fatalf("pinned room wins over a copied id: %q %v %#v", out, err, got)
	}
	out, err = desktopSay(context.Background(), roomWakeReq("room-decorated", ""), map[string]any{"message": "在", "room": "room=room_b。"})
	if err != nil || len(got) != 3 || got[2]["room"] != "room_b" {
		t.Fatalf("decorated = %q %v %#v", out, err, got)
	}
}

func TestRoomFinishWaitsUntilSayLands(t *testing.T) {
	req := roomWakeReq("room-finish", "room_a")
	out, err := desktopRuntimeModule{}.invokeDesktopTool(context.Background(), req, desktopToolName, map[string]any{
		"action": "finish", "outcome": "done", "text": "你好",
	})
	if err != nil || !strings.Contains(out, "NOT SENT") || !strings.Contains(out, "action=say") {
		t.Fatalf("finish before say = %q %v", out, err)
	}
	if sentence, ok := desktopFinishSentence("room-finish"); ok || sentence != "" {
		t.Fatalf("stored finish %q", sentence)
	}
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		if path != "/api/v1/desktop-services/say" || body["room"] != "room_a" {
			t.Fatalf("say body %#v", body)
		}
		return map[string]any{"id": "s"}, nil
	}
	defer func() { desktopRemoteAssign = nil }()
	if out, err := desktopSay(context.Background(), req, map[string]any{"message": "你好"}); err != nil || !strings.HasPrefix(out, "SAID to the person: ") {
		t.Fatalf("say = %q %v", out, err)
	}
	if msg, blocked := desktopRoomFinishBlocked(req); blocked || msg != "" {
		t.Fatalf("still blocked %q", msg)
	}
}

func TestDesktopNotifyRefusesARoomWake(t *testing.T) {
	desktopRemoteNotify = func(_ context.Context, body map[string]any) (map[string]any, error) {
		t.Fatalf("notify posted %#v", body)
		return nil, nil
	}
	defer func() { desktopRemoteNotify = nil }()
	out, err := desktopNotifyMain(context.Background(), roomWakeReq("room-notify", "room_a"), map[string]any{"kind": "info", "message": "你好"})
	if err != nil || !strings.Contains(out, "NOT SENT") || !strings.Contains(out, "action=say") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestDesktopSayInRoomReportsAlreadyAnswered(t *testing.T) {
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		if body["room"] != "room_1" {
			t.Fatalf("body = %#v", body)
		}
		return map[string]any{"id": "s", "answered_by": []any{"bot_b"}}, nil
	}
	defer func() { desktopRemoteAssign = nil }()
	out, err := desktopSay(context.Background(), assignReq("r"), map[string]any{"message": "我补充一点", "room": "room_1"})
	if err != nil || !strings.Contains(out, "already_answered_by=bot_b") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestDesktopSayOncePerRunUnlessUpdate(t *testing.T) {
	calls := 0
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		calls++
		return map[string]any{"id": fmt.Sprint("s", calls)}, nil
	}
	defer func() { desktopRemoteAssign = nil }()
	req := assignReq("run-once")
	if out, _ := desktopSay(context.Background(), req, map[string]any{"message": "报告已经写好，放在桌面上了"}); !strings.HasPrefix(out, "SAID to the person: ") {
		t.Fatalf("first = %q", out)
	}
	// A reworded repeat of the same result: Hub would not catch it.
	if out, _ := desktopSay(context.Background(), req, map[string]any{"message": "我已完成报告，文件在桌面"}); !strings.Contains(out, "already_said_this_run") || calls != 1 {
		t.Fatalf("reworded repeat = %q calls=%d", out, calls)
	}
	if out, _ := desktopSay(context.Background(), req, map[string]any{"message": "补充：另附了一份 PDF", "update": "true"}); !strings.HasPrefix(out, "SAID to the person: ") || calls != 2 {
		t.Fatalf("update = %q calls=%d", out, calls)
	}
	if out, _ := desktopSay(context.Background(), req, map[string]any{"message": "再补充一点", "update": "true"}); !strings.Contains(out, "already_said_this_run") || calls != 2 {
		t.Fatalf("third = %q calls=%d", out, calls)
	}
	// Another run starts fresh.
	if out, _ := desktopSay(context.Background(), assignReq("run-other"), map[string]any{"message": "另一个任务完成"}); !strings.HasPrefix(out, "SAID to the person: ") {
		t.Fatalf("other run = %q", out)
	}
}

func TestDesktopSaidResultCarriesSentence(t *testing.T) {
	if got := desktopSaidResult(" 好的，已经完成 "); got != "SAID to the person: \u201c好的，已经完成\u201d" {
		t.Fatalf("got %q", got)
	}
}
