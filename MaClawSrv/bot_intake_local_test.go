package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
)

func TestSrvIntakeAnswerFromVerdictAbstainsOnUndecidedAndControl(t *testing.T) {
	running := []agentservice.BotIntakeRun{{RunID: "run_1", Task: "查北京天气"}}

	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionNew, Undecided: true}, "hello", running); got != "" {
		t.Fatalf("undecided verdict must abstain, got %q", got)
	}
	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionControl, TaskID: "run_1"}, "停止", running); got != "" {
		t.Fatalf("control verdict must escalate to remote LLM instead of forcing continue, got %q", got)
	}
	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionSupplement, TaskID: "run_missing"}, "加上湿度", running); got != "" {
		t.Fatalf("supplement without matching live run must abstain, got %q", got)
	}
	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionSupplement, TaskID: "run_1"}, "加上湿度", running); got == "" {
		t.Fatal("supplement matching live run should produce JSON verdict")
	}

	withReserve := []agentservice.BotIntakeRun{
		{RunID: "", Task: "排队中的任务"},
		{RunID: " run_2 ", Task: "整理报表"},
	}
	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionSupplement, TaskID: ""}, "加上湿度", withReserve); got != "" {
		t.Fatalf("empty verdict TaskID must never match an empty-RunID reserve row, got %q", got)
	}
	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionStatus, TaskID: ""}, "进度怎么样", withReserve); got == "" {
		t.Fatal("status verdict should still return JSON")
	} else if got != `{"kind":"status","pace":"status","phase":"execute"}` {
		t.Fatalf("status verdict with empty TaskID must not attach run index of empty-RunID reserve row, got %q", got)
	}
	if got := srvIntakeAnswerFromVerdict(decision.Verdict{Action: decision.ActionSupplement, TaskID: "run_2"}, "补一列", withReserve); got == "" {
		t.Fatal("trimmed RunID should match verdict TaskID")
	}
}

func TestSrvLastEarlierUserLineSkipsBotRepliesAndStripsUserPrefix(t *testing.T) {
	earlier := []string{
		"用户: 帮我查北京天气",
		"助手: 我去查北京天气。",
		"用户: 顺便看下明天",
		"助手: 好的，我会一起查。",
	}
	if got := srvLastEarlierUserLine(earlier); got != "顺便看下明天" {
		t.Fatalf("srvLastEarlierUserLine = %q, want %q", got, "顺便看下明天")
	}

	english := []string{
		"user: Check the build logs",
		"assistant: Checking build logs now.",
	}
	if got := srvLastEarlierUserLine(english); got != "Check the build logs" {
		t.Fatalf("srvLastEarlierUserLine(english) = %q, want %q", got, "Check the build logs")
	}
}
