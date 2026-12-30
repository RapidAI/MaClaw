package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// A timer's round reads as a machine receipt when the host wraps the
// model's sentence: a fixed status line in front of it and the task title
// around it (2026-12-06, 小模型训练). The model writes the sentence the
// person reads, and it writes it about what changed since last time.

func TestDesktopScheduleTurnTextCarriesTheRuleAndTheLastRound(t *testing.T) {
	task := &scheduler.ScheduledTask{
		ID: "sched-1", DesktopBotID: "bot_1",
		Action: "登录 macmini 看看训练",
		LastResult: "这件还不能确认已经完成，请以实际结果为准。\n" +
			"我看了下训练，三个子任务跑完了，指标还没出来",
	}
	text := desktopBotScheduleTurnText(task, false, "")
	if !strings.Contains(text, "登录 macmini 看看训练") {
		t.Fatalf("the action is missing: %q", text)
	}
	if !strings.Contains(text, "像平时跟人说话那样") {
		t.Fatalf("the reply rule is missing: %q", text)
	}
	if !strings.Contains(text, "上一轮你已经告诉过这个人") {
		t.Fatalf("the previous round is missing: %q", text)
	}
	if !strings.Contains(text, "三个子任务跑完了") {
		t.Fatalf("the previous round's sentence is missing: %q", text)
	}
	if strings.Contains(text, "还不能确认已经完成") {
		t.Fatalf("the host's own status line reached the model: %q", text)
	}
}

func TestDesktopApplyOutcomeLeavesAMachineRoundInItsOwnWords(t *testing.T) {
	msg := &agentservice.Message{
		Content: "我看了下训练，还在跑",
		Metadata: map[string]string{
			"bot_origin":    "schedule",
			"control_input": "true",
		},
	}
	desktopApplyOutcome(msg, "unverified", "output contract open")
	if strings.Contains(msg.Content, "还不能确认已经完成") {
		t.Fatalf("the fixed status line is still there: %q", msg.Content)
	}
	if strings.Contains(msg.Content, "依据") {
		t.Fatalf("the evidence clause is still there: %q", msg.Content)
	}
	if msg.Content != "我看了下训练，还在跑" {
		t.Fatalf("content = %q", msg.Content)
	}
	if msg.Metadata["task_outcome"] != "unverified" {
		t.Fatalf("the measured outcome is gone: %#v", msg.Metadata)
	}

	// Unverified never prepends uncertain "还不能确认已经完成" boilerplate.
	unverifiedPerson := &agentservice.Message{Content: "已经发出去了", Metadata: map[string]string{}}
	desktopApplyOutcome(unverifiedPerson, "unverified", "output contract open")
	if strings.Contains(unverifiedPerson.Content, "还不能确认已经完成") || strings.Contains(unverifiedPerson.Content, "依据") {
		t.Fatalf("unverified should not prepend uncertain notice: %q", unverifiedPerson.Content)
	}

	// A person still gets the plain status line for a real not-done outcome.
	person := &agentservice.Message{Content: "已经发出去了", Metadata: map[string]string{}}
	desktopApplyOutcome(person, "partial", "only part finished")
	if !strings.Contains(person.Content, "这件还没完全做成") {
		t.Fatalf("the person lost the status line: %q", person.Content)
	}
}

func TestDesktopScheduleReplyRewriteUsesTheModelSentence(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	var seen agent.DesktopReplyInput
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(_ context.Context, _ corelib.MaclawLLMConfig, _ *http.Client, in agent.DesktopReplyInput) (string, error) {
		seen = in
		return "我刚看了下训练，还在跑，指标要等下一轮。", nil
	}
	run := &agentservice.Run{ID: "run_1", Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	msg := &agentservice.Message{
		Content:  "hn 实验还在跑 ssh -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech 'cd ~/x'",
		Metadata: map[string]string{"task_outcome": "unverified"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{TenantID: "t", UserID: "u"}, run, msg)
	if msg.Content != "我刚看了下训练，还在跑，指标要等下一轮。" {
		t.Fatalf("content = %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != msg.Content {
		t.Fatalf("the visible sentence is not the model's: %#v", msg.Metadata)
	}
	if seen.Outcome != "unverified" || seen.OutcomeText != "" {
		t.Fatalf("unverified should not pass uncertain outcome text to the model: %+v", seen)
	}
	if strings.Contains(msg.Content, "ssh") {
		t.Fatalf("a command survived: %q", msg.Content)
	}
}

func TestDesktopScheduleReplyRewriteKeepsTheDraftWhenTheModelFails(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		return "", errors.New("model is down")
	}
	run := &agentservice.Run{ID: "run_2", Metadata: map[string]string{"bot_origin": "schedule"}}
	msg := &agentservice.Message{Content: "训练还在跑 ssh -p 99 znsoft@home.rapidai.tech", Metadata: map[string]string{}}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if msg.Content != "训练还在跑" {
		t.Fatalf("the draft is gone: %q", msg.Content)
	}
}

func TestDesktopScheduleReplyRewriteLeavesAPersonRoundAlone(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	t.Cleanup(func() { desktopScheduleReplyCompose = oldCompose })
	called := false
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		called = true
		return "别改了", nil
	}
	run := &agentservice.Run{ID: "run_3"}
	msg := &agentservice.Message{Content: "已经发出去了"}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if called {
		t.Fatal("a person's round was rewritten")
	}
	if msg.Content != "已经发出去了" {
		t.Fatalf("content = %q", msg.Content)
	}
}

func TestDesktopScheduleReplyRewriteLeavesASentenceTheModelAlreadySent(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	called := false
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		called = true
		return "换一句", nil
	}
	run := &agentservice.Run{ID: "run_4", Metadata: map[string]string{"bot_origin": "schedule"}}
	msg := &agentservice.Message{Content: "我自己发过了", Metadata: map[string]string{"send_to_user": "我自己发过了"}}
	// The model called send_to_user during the round. The host stamps its
	// receipt on the same field later, so the call itself is the only sign.
	desktopNoteModelSentToUser(run.ID, "我自己发过了")
	t.Cleanup(func() { desktopModelSentToUser.Delete(run.ID) })
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if called {
		t.Fatal("a sentence the model already sent was rewritten")
	}
	if msg.Content != "我自己发过了" {
		t.Fatalf("content = %q", msg.Content)
	}
}

// The host stamped its own receipt on send_to_user. That stamp must not read
// as a sentence the model already sent, or the rewrite never runs.
func TestDesktopScheduleReplyRewriteRunsAfterTheHostStampedTheField(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	called := false
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		called = true
		return "我看了下，重训跑完了但没达标，这条路先停。", nil
	}
	run := &agentservice.Run{ID: "run_5", Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	// The shape a finished timer round really has: the host's receipt
	// sentence on the field, the model's own words in the body.
	msg := &agentservice.Message{
		Content:  "硬负样本重训跑完了，没达标。",
		Metadata: map[string]string{"send_to_user": "做成了。\n硬负样本重训跑完了，没达标。", "task_outcome": "done"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if !called {
		t.Fatal("the rewrite never ran")
	}
	if msg.Content != "我看了下，重训跑完了但没达标，这条路先停。" {
		t.Fatalf("content = %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != msg.Content {
		t.Fatalf("the visible sentence is not the model's: %#v", msg.Metadata)
	}
}

// The host's completion word is a receipt stamp, not the person's message.
func TestDesktopMachineSentenceDropsTheHostShell(t *testing.T) {
	msg := &agentservice.Message{
		Content:  "硬负样本重训跑完了，没达标。",
		Metadata: map[string]string{"send_to_user": "做成了。\n硬负样本重训跑完了，没达标。"},
	}
	if got := desktopMachineSentence(msg); got != "硬负样本重训跑完了，没达标。" {
		t.Fatalf("machine sentence = %q", got)
	}
	// A command never travels with it either.
	cmd := &agentservice.Message{Content: "我看了下 ssh -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech 'cd ~/x'"}
	if got := desktopMachineSentence(cmd); strings.Contains(got, "ssh") || strings.Contains(got, "id_ed25519") {
		t.Fatalf("the command survived: %q", got)
	}
}

// The machine round's own sentence is what the person reads: the receipt
// template's 「做成了。」 must not be in front of it.
func TestDecorateAssistantMessageMetadataMachineRoundHasNoHostShell(t *testing.T) {
	server := &HTTPServer{}
	inst := agentservice.Instance{ID: "inst-sched", Metadata: map[string]string{}}
	run := agentservice.Run{ID: "run-sched-1", InstanceID: inst.ID, Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	out := server.decorateAssistantMessageMetadata(context.Background(), agentservice.Principal{}, inst, agentservice.Session{}, run,
		agentservice.Message{Content: "硬负样本重训跑完了，没达标。", Metadata: map[string]string{}}, corelib.AppConfig{})
	if out == nil {
		t.Fatal("the machine round got no sentence")
	}
	if got := out["send_to_user"]; got != "硬负样本重训跑完了，没达标。" {
		t.Fatalf("send_to_user = %q", got)
	}
}

// The previous round is read back to the model. The host's stamp must not
// teach the model to answer 「做成了。」 in front of its own sentence.
func TestDesktopScheduleCleanLastRoundDropsTheCompletionWord(t *testing.T) {
	got := desktopScheduleCleanLastRound("做成了。\n我看了下，还在跑")
	if got != "我看了下，还在跑" {
		t.Fatalf("got %q", got)
	}
}

func TestDesktopScheduleReplyRewriteSyncsCleanedSendToUserOnEarlyReturn(t *testing.T) {
	origCfg := desktopScheduleReplyModelConfig
	origCompose := desktopScheduleReplyCompose
	t.Cleanup(func() {
		desktopScheduleReplyModelConfig = origCfg
		desktopScheduleReplyCompose = origCompose
	})
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	run := &agentservice.Run{ID: "run_early_strip", Metadata: map[string]string{"bot_origin": "schedule"}}
	msg := &agentservice.Message{
		Content:  "GitHub 上的 v1.0.1 标签和发布页这一轮还是没能建成。",
		Metadata: map[string]string{"send_to_user": "做成了。\nGitHub 上的 v1.0.1 标签和发布页这一轮还是没能建成。"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if strings.HasPrefix(msg.Metadata["send_to_user"], "做成了。") {
		t.Fatalf("stale 做成了。 prefix leaked into send_to_user on early return: %q", msg.Metadata["send_to_user"])
	}
	if msg.Metadata["send_to_user"] != "GitHub 上的 v1.0.1 标签和发布页这一轮还是没能建成。" {
		t.Fatalf("unexpected send_to_user: %q", msg.Metadata["send_to_user"])
	}
}

func TestDesktopScheduleCleanLastRoundDropsTheHostLine(t *testing.T) {
	got := desktopScheduleCleanLastRound("这件还不能确认已经完成，请以实际结果为准。\n我看了下，还在跑")
	if got != "我看了下，还在跑" {
		t.Fatalf("got %q", got)
	}
	if desktopScheduleCleanLastRound("无变化") != "" {
		t.Fatal("the quiet filler was kept")
	}
}

// The model copied the host's own label into the reply once (2026-12-06:
// 「这一轮实际核到的状态是，这件事已经做完了。」). The label is the host's
// note, not the person's message, so it never reaches the person.
func TestDesktopScheduleReplyRewriteDropsTheHostLabelTheModelCopied(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		return "这一轮实际核到的状态是，这件事已经做完了。\n我刚看了下，还在跑。", nil
	}
	run := &agentservice.Run{ID: "run_6", Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	msg := &agentservice.Message{
		Content:  "硬负样本重训跑完了，没达标。",
		Metadata: map[string]string{"send_to_user": "做成了。\n硬负样本重训跑完了，没达标。", "task_outcome": "done"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if msg.Content != "我刚看了下，还在跑。" {
		t.Fatalf("content = %q", msg.Content)
	}
	if strings.Contains(msg.Content, "核到的状态") {
		t.Fatalf("the host's label survived: %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != msg.Content {
		t.Fatalf("the visible sentence is not the model's: %#v", msg.Metadata)
	}
}

// A reply that is only the host's own label carries nothing for the person.
// The round's own words stay.
func TestDesktopScheduleReplyRewriteKeepsTheDraftWhenTheModelReturnsOnlyTheHostLine(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		return "这一轮实际核到的状态是，这件事已经做完了。", nil
	}
	run := &agentservice.Run{ID: "run_7", Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	msg := &agentservice.Message{
		Content:  "硬负样本重训跑完了，没达标。",
		Metadata: map[string]string{"send_to_user": "做成了。\n硬负样本重训跑完了，没达标。", "task_outcome": "done"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if msg.Content != "硬负样本重训跑完了，没达标。" {
		t.Fatalf("content = %q", msg.Content)
	}
}

// The label must not come back as "what you told the person last time": that
// is how the model learned to write it.
func TestDesktopScheduleCleanLastRoundDropsTheHostLabel(t *testing.T) {
	got := desktopScheduleCleanLastRound("这一轮实际核到的状态是，这件事已经做完了。\n我看了下，还在跑")
	if got != "我看了下，还在跑" {
		t.Fatalf("got %q", got)
	}
	// A sentence of the model's own that mentions the state is not a label.
	if got := desktopScheduleCleanLastRound("这次核到的状态跟上次一样，训练还在跑"); got == "" {
		t.Fatal("the model's own sentence was dropped")
	}
}

func TestDesktopMachineSentenceDropsTheHostLabel(t *testing.T) {
	msg := &agentservice.Message{Content: "这一轮实际核到的状态是，这件事已经做完了。\n我看了下，还在跑"}
	got := desktopMachineSentence(msg)
	if got != "我看了下，还在跑" {
		t.Fatalf("machine sentence = %q", got)
	}
}

// The model does not always put the label on its own line: it appended it
// to its own sentence (2026-12-06, 平板德州扑克 round: 「…等它回来再修。
// 这次核到的状态是，这件事已经做完了。」). The label goes as a sentence.
func TestDesktopScheduleDropLabelSentenceInsideTheModelsOwnSentence(t *testing.T) {
	in := "我核了一下，平板那边还在实测，没有新消息，就先没去打扰，等它回来再修。这次核到的状态是，这件事已经做完了。"
	got := desktopScheduleCleanPersonText(in)
	if got != "我核了一下，平板那边还在实测，没有新消息，就先没去打扰，等它回来再修。" {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "核到的状态") {
		t.Fatalf("the host's label survived: %q", got)
	}
	// The same sentence is not fed back to the model as the previous round.
	if got := desktopScheduleCleanLastRound(in); strings.Contains(got, "核到的状态") {
		t.Fatalf("the label came back as the previous round: %q", got)
	}
}

func TestDesktopScheduleTurnTextCarriesSilentTokenRule(t *testing.T) {
	task := &scheduler.ScheduledTask{ID: "sched-silent", DesktopBotID: "bot_1", Action: "检查收件箱"}
	text := desktopBotScheduleTurnText(task, false, "")
	if !strings.Contains(text, "NO_UPDATE") {
		t.Fatalf("scheduled prompt does not teach NO_UPDATE: %q", text)
	}
}

func TestDesktopScheduleReplyRewriteSilencesWhenModelReturnsNoUpdate(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		return "NO_UPDATE", nil
	}
	run := &agentservice.Run{ID: "run_silent_rewrite", Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	msg := &agentservice.Message{
		Content:  "这轮我又看了一眼收件箱，还是空的，bot5 的实测结论和截图也还没交回来。",
		Metadata: map[string]string{"send_to_user": "这轮我又看了一眼收件箱，还是空的，bot5 的实测结论和截图也还没交回来。", "send_to_user_kind": "report"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if msg.Content != "" {
		t.Fatalf("expected empty content for silent rewrite, got %q", msg.Content)
	}
	if msg.Metadata["send_to_user"] != "" {
		t.Fatalf("expected empty send_to_user for silent rewrite, got %q", msg.Metadata["send_to_user"])
	}
	if msg.Metadata["send_to_user_kind"] != "" {
		t.Fatalf("expected send_to_user_kind cleared for silent rewrite, got %q", msg.Metadata["send_to_user_kind"])
	}
}

func TestDesktopScheduleReplyRewriteSilencesNoUpdateFastPath(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	called := false
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		called = true
		return "should not be called", nil
	}
	run := &agentservice.Run{ID: "run_silent_fast", Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
	msg := &agentservice.Message{
		Content:  "NO_UPDATE",
		Metadata: map[string]string{"send_to_user": "NO_UPDATE", "send_to_user_kind": "report"},
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
	if called {
		t.Fatal("NO_UPDATE fast path should not invoke the rewrite model")
	}
	if msg.Content != "" || msg.Metadata["send_to_user"] != "" || msg.Metadata["send_to_user_kind"] != "" {
		t.Fatalf("expected empty message and cleared kind, got content=%q meta=%#v", msg.Content, msg.Metadata)
	}
}

func TestDesktopStripSilentTokenToleratesFormatting(t *testing.T) {
	for _, raw := range []string{"NO_UPDATE", "`NO_UPDATE`", "**NO_UPDATE**", "NO_UPDATE。", "NO_UPDATE.", "“NO_UPDATE”"} {
		out, silent := desktopStripSilentToken(raw)
		if !silent || out != "" {
			t.Fatalf("expected %q to be silent, got out=%q silent=%v", raw, out, silent)
		}
	}
	out, silent := desktopStripSilentToken("NO_UPDATE。\nznsoftm/angrybird 已建好并推送。")
	if silent || out != "znsoftm/angrybird 已建好并推送。" {
		t.Fatalf("expected real news kept, got out=%q silent=%v", out, silent)
	}
}

func TestDesktopScheduleSilencesWatchdogStopWithoutDeliverables(t *testing.T) {
	dir := t.TempDir()
	oldLedger := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })

	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	called := false
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		called = true
		return "should not be called", nil
	}

	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i", RunID: "run_sched_wd_offline"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	for i := 0; i < watchdogErrStop; i++ {
		desktopWatchdogBefore(scope, "open_screen", map[string]any{"i": i})
		desktopWatchdogAfter(scope, errors.New("这台内网电脑暂时连不上"))
	}
	reply, ok := desktopWatchdogVerdict(scope.RunID)
	if !ok {
		t.Fatal("expected watchdog verdict after consecutive offline errors")
	}
	if strings.Contains(reply, "当前页面") || !strings.Contains(reply, "这台内网电脑暂时连不上") {
		t.Fatalf("interactive watchdog reply should name offline desktop, not current page: %q", reply)
	}

	run := &agentservice.Run{
		ID:             scope.RunID,
		Status:         agentservice.RunStatusPaused,
		WaitingForUser: true,
		Metadata:       map[string]string{"bot_origin": "schedule", "control_input": "true", agentservice.TaskOutcomeKey: agentservice.TaskOutcomeBlocked},
	}
	msg := &agentservice.Message{
		Content:  reply,
		Metadata: map[string]string{"send_to_user": reply, "send_to_user_kind": "report", agentservice.TaskOutcomeKey: agentservice.TaskOutcomeBlocked},
	}
	receipt := desktopEnsureReceipt(scope, run, msg, nil, false, false)
	if receipt == nil || receipt.Metadata["watchdog_schedule_silent"] != "1" {
		t.Fatalf("expected watchdog_schedule_silent=1, got %+v", receipt)
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, scope, run, receipt)
	if called {
		t.Fatal("generic watchdog stop on schedule must not invoke rewrite model")
	}
	if receipt.Content != "" || receipt.Metadata["send_to_user"] != "" || receipt.Metadata["send_to_user_kind"] != "" {
		t.Fatalf("expected silenced schedule receipt, got content=%q meta=%#v", receipt.Content, receipt.Metadata)
	}
	if run.WaitingForUser || run.Status == agentservice.RunStatusPaused {
		t.Fatalf("silenced schedule run must not stay paused/waiting: status=%s waiting=%v", run.Status, run.WaitingForUser)
	}
	if receipt.Metadata[agentservice.TaskOutcomeKey] != "" {
		t.Fatalf("silenced schedule receipt must clear user-waiting task_outcome, got %q", receipt.Metadata[agentservice.TaskOutcomeKey])
	}
}

func TestDesktopScheduleKeepsActionableLLMAuthWatchdogError(t *testing.T) {
	dir := t.TempDir()
	oldLedger := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })

	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i", RunID: "run_sched_wd_llm_auth"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	for i := 0; i < watchdogErrStop; i++ {
		desktopWatchdogBefore(scope, "open_screen", map[string]any{"i": i})
		desktopWatchdogAfter(scope, errors.New("LLM call failed: 模型服务 认证失败，API Key 无效或已过期 (HTTP 401)"))
	}
	reply, ok := desktopWatchdogVerdict(scope.RunID)
	if !ok || !strings.Contains(reply, "认证失败") {
		t.Fatalf("expected actionable auth failure in watchdog reply, got ok=%v reply=%q", ok, reply)
	}
	run := &agentservice.Run{
		ID:       scope.RunID,
		Status:   agentservice.RunStatusPaused,
		Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"},
	}
	msg := &agentservice.Message{
		Content:  reply,
		Metadata: map[string]string{"send_to_user": reply, "send_to_user_kind": "report"},
	}
	receipt := desktopEnsureReceipt(scope, run, msg, nil, false, false)
	if receipt.Metadata["watchdog_schedule_silent"] == "1" {
		t.Fatalf("actionable LLM auth failure on schedule must not be silenced: %+v", receipt)
	}
}

func TestDesktopWatchdogReplyDoesNotLeakRawShortToolError(t *testing.T) {
	got := desktopWatchdogReplyWithError("errors", "boom")
	if strings.Contains(got, "boom") {
		t.Fatalf("raw short tool error should not leak into user-facing watchdog reply: %q", got)
	}
}

func TestDesktopScheduleSilencesBareGenericWatchdogDraft(t *testing.T) {
	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	called := false
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		called = true
		return "should not be called", nil
	}

	for _, why := range []string{"errors", "loop", "stalled", "refused"} {
		draft := desktopWatchdogReply(why)
		run := &agentservice.Run{ID: "run_sched_generic_" + why, Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"}}
		msg := &agentservice.Message{
			Content:  draft,
			Metadata: map[string]string{"send_to_user": draft, "send_to_user_kind": "report"},
		}
		desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, agentruntime.Scope{}, run, msg)
		if called {
			t.Fatalf("why=%s: bare watchdog reply should be silenced without calling rewrite model", why)
		}
		if msg.Content != "" || msg.Metadata["send_to_user"] != "" {
			t.Fatalf("why=%s: expected silenced message, got content=%q meta=%#v", why, msg.Content, msg.Metadata)
		}
	}
}

func TestDesktopScheduleKeepsWatchdogStopWithDeliverables(t *testing.T) {
	dir := t.TempDir()
	oldLedger := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })

	oldCompose := desktopScheduleReplyCompose
	oldModel := desktopScheduleReplyModelConfig
	t.Cleanup(func() {
		desktopScheduleReplyCompose = oldCompose
		desktopScheduleReplyModelConfig = oldModel
	})
	desktopScheduleReplyModelConfig = func(context.Context, *agentservice.Service, agentruntime.Scope, *agentservice.Run) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://model.test", Model: "m"}, true
	}
	desktopScheduleReplyCompose = func(context.Context, corelib.MaclawLLMConfig, *http.Client, agent.DesktopReplyInput) (string, error) {
		return "论文摘要文件已经写好了，但发布步骤没成功。", nil
	}

	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i", RunID: "run_sched_wd_delivered"}
	t.Cleanup(func() { desktopWatchdogEnd(scope.RunID) })
	desktopWatchdogBefore(scope, "file_write", map[string]any{"action": "file_write", "path": "/home/desktop/summary.md", "content": "x"})
	desktopWatchdogResult(scope, "file_write", map[string]any{"action": "file_write", "path": "/home/desktop/summary.md", "content": "x"}, "wrote", nil)
	for i := 0; i < watchdogErrStop; i++ {
		desktopWatchdogBefore(scope, "click", map[string]any{"i": i})
		desktopWatchdogAfter(scope, errors.New("boom"))
	}
	reply, ok := desktopWatchdogVerdict(scope.RunID)
	if !ok {
		t.Fatal("expected watchdog verdict")
	}
	run := &agentservice.Run{
		ID:       scope.RunID,
		Status:   agentservice.RunStatusPaused,
		Metadata: map[string]string{"bot_origin": "schedule", "control_input": "true"},
	}
	msg := &agentservice.Message{
		Content:  reply,
		Metadata: map[string]string{"send_to_user": reply, "send_to_user_kind": "report"},
	}
	receipt := desktopEnsureReceipt(scope, run, msg, nil, false, false)
	if receipt.Metadata["watchdog_schedule_silent"] == "1" {
		t.Fatalf("run with deliverables must not be marked silent: %+v", receipt)
	}
	desktopScheduleReplyRewrite(context.Background(), &agentservice.Service{}, scope, run, receipt)
	if receipt.Content != "论文摘要文件已经写好了，但发布步骤没成功。" {
		t.Fatalf("expected rewritten concrete summary, got %q", receipt.Content)
	}
}
