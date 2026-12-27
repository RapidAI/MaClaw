package botmgmt

import (
	"strings"
	"testing"
)

// A machine-written round (a timer's own round, a long-job brief) speaks in
// the model's own words. The fixed status line in front of it turned the
// message into a machine receipt, and the task title around it carried the
// ssh line and the key path into the chat (2026-12-06, 小模型训练).

func TestDesktopOutcomeSentenceLeavesAMachineRoundAlone(t *testing.T) {
	got := desktopOutcomeSentence("unverified", "我看了下训练，还在跑", map[string]string{
		"control_input": "true",
		"bot_origin":    "schedule",
	})
	if got != "我看了下训练，还在跑" {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "还不能确认已经完成") {
		t.Fatalf("the fixed status line is still there: %q", got)
	}
}

func TestDesktopOutcomeSentenceStripsTheCommandOfAMachineRound(t *testing.T) {
	got := desktopOutcomeSentence("unverified",
		"我看了下训练 ssh -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech 'cd ~/x'，还在跑",
		map[string]string{"control_input": "true"})
	if strings.Contains(got, "ssh") || strings.Contains(got, ".ssh") {
		t.Fatalf("the command survived: %q", got)
	}
	if !strings.Contains(got, "还在跑") {
		t.Fatalf("the sentence is gone: %q", got)
	}
}

func TestDesktopOutcomeSentenceKeepsTheStatusLineForAPersonRound(t *testing.T) {
	if got := desktopOutcomeSentence("unverified", "已经发出去了", map[string]string{}); strings.Contains(got, "还不能确认已经完成") {
		t.Fatalf("unverified should not prepend uncertain notice: %q", got)
	}
	got := desktopOutcomeSentence("partial", "已经发出去了", map[string]string{})
	if !strings.Contains(got, "只做完了一部分") {
		t.Fatalf("the person lost the status line: %q", got)
	}
}

func TestDeliveryFromStateDropsTheMachineTask(t *testing.T) {
	state := &desktopAdmitState{
		runID:        "run_1",
		botID:        "bot_1",
		task:         "检查 macmini 上的硬负样本重训实验：ssh -o StrictHostKeyChecking=no -i ~/.ssh/id_ed25519",
		status:       "succeeded",
		controlInput: true,
	}
	item := deliveryFromState(state)
	if item.Task != "" {
		t.Fatalf("the machine task travelled with the delivery: %q", item.Task)
	}
	if !item.ControlInput {
		t.Fatal("the control mark is gone")
	}

	person := &desktopAdmitState{
		runID:  "run_2",
		botID:  "bot_1",
		task:   "发一篇小红书",
		status: "succeeded",
	}
	if got := deliveryFromState(person).Task; got != "发一篇小红书" {
		t.Fatalf("the person's task is gone: %q", got)
	}
}

func TestDesktopTaskStatusLabelDropsTheCommandOfAMachineTask(t *testing.T) {
	item := DesktopTaskStatus{
		RunID:        "run_1",
		Task:         "检查 macmini 上的硬负样本重训实验：ssh -o StrictHostKeyChecking=no -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech 'cd ~/x'",
		Status:       "running",
		ControlInput: true,
	}
	label := desktopTaskStatusLabel(item, "")
	if strings.Contains(label, "ssh") || strings.Contains(label, ".ssh") {
		t.Fatalf("the command is in the label: %q", label)
	}
	if !strings.Contains(label, "检查 macmini 上的硬负样本重训实验") {
		t.Fatalf("the work is not named: %q", label)
	}

	person := DesktopTaskStatus{RunID: "run_2", Task: "发一篇小红书", Status: "running"}
	if got := desktopTaskStatusLabel(person, ""); got != "发一篇小红书" {
		t.Fatalf("the person's label changed: %q", got)
	}
}
