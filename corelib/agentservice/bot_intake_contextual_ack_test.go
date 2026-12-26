package agentservice

import (
	"context"
	"strings"
	"testing"
)

func TestRouteWaitingReplyUsesContextAwareLLMAck(t *testing.T) {
	svc := &Service{}
	c := Commitment{
		ID:           "commitment_gh_1",
		Title:        "在 GitHub znsoftm 下创建 angrybird 仓库并提交代码",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "znsoftm/angrybird 还是 404，需要建库后才能 push。要继续吗？",
	}
	var gotSystem, gotUser string
	classify := func(_ context.Context, system, user string) (string, error) {
		gotSystem = system
		gotUser = user
		return `{"ack":"好的，我这就去建 znsoftm/angrybird 仓库并继续提交代码。"}`, nil
	}

	out, ok := svc.routeWaitingReplyWithClassifier(
		context.Background(),
		[]Commitment{c},
		"可以了，你再试一次",
		"zh",
		"干练靠谱的工程搭档",
		classify,
	)
	if !ok {
		t.Fatal("expected waiting reply to be routed")
	}
	if out.Kind != "continue" || out.CommitmentID != c.ID {
		t.Fatalf("unexpected route: %+v", out)
	}
	if !strings.Contains(gotUser, "angrybird") || !strings.Contains(gotUser, "404") || !strings.Contains(gotUser, "干练靠谱的工程搭档") {
		t.Fatalf("LLM prompt missing context:\n%s", gotUser)
	}
	if !strings.Contains(gotSystem, "Never use mechanical templates") {
		t.Fatalf("system prompt missing anti-template rule")
	}
	if out.Ack != "好的，我这就去建 znsoftm/angrybird 仓库并继续提交代码。" {
		t.Fatalf("unexpected ack: %q", out.Ack)
	}

	// Fallback when classifier is nil still grounds the ack in the task title.
	fb, ok := svc.routeWaitingReplyWithClassifier(context.Background(), []Commitment{c}, "可以了，你再试一次", "zh", "", nil)
	if !ok {
		t.Fatal("expected fallback waiting reply to be routed")
	}
	if !strings.Contains(fb.Ack, "在 GitHub znsoftm 下创建 angrybird") {
		t.Fatalf("fallback ack should name the ongoing task, got %q", fb.Ack)
	}
}

func TestAnswerIntakeQuestionIncludesTaskAndQuestionContext(t *testing.T) {
	svc := &Service{}
	running := []BotIntakeRun{{RunID: "run_1", Task: "给愤怒的小鸟加上音效并打 APK"}}
	commitments := []Commitment{{
		ID:           "c1",
		ActiveRunID:  "run_1",
		Title:        "给愤怒的小鸟加上音效并打 APK",
		OpenQuestion: "是否保留右上角静音按钮？",
	}}
	var gotUser string
	classify := func(_ context.Context, _, user string) (string, error) {
		gotUser = user
		return `{"ack":"好，我保留右上角静音按钮，这就把新 APK 编出来。"}`, nil
	}
	out, ok := svc.answerIntakeQuestion(context.Background(), "run_1", running, commitments, "保留吧", "zh", "", classify)
	if !ok {
		t.Fatal("expected answerIntakeQuestion to match")
	}
	if !strings.Contains(gotUser, "给愤怒的小鸟加上音效并打 APK") || !strings.Contains(gotUser, "是否保留右上角静音按钮") {
		t.Fatalf("answerIntakeQuestion prompt missing context:\n%s", gotUser)
	}
	if out.Ack != "好，我保留右上角静音按钮，这就把新 APK 编出来。" {
		t.Fatalf("unexpected ack: %q", out.Ack)
	}
}

func TestRouteWaitingReplyDoesNotHijackOpenDraftFollowUp(t *testing.T) {
	svc := &Service{}
	c := Commitment{
		ID:           "c_old_release",
		Title:        "在仓库 https://github.com/znsoftm/angrybird （本地工作目录 /home/desktop/work/bot_1）发布",
		Status:       CommitmentStatusWaiting,
		WaitReason:   CommitmentWaitUserInput,
		OpenQuestion: "我想执行「发版 znsoftm/angrybird v1.0.0 @ main」再继续，可以吗？",
	}
	classify := func(_ context.Context, _, _ string) (string, error) {
		return `{"ack":"should not hijack"}`, nil
	}
	// With an open draft ("手机上画面不完整"), a zero-overlap follow-up like
	// "这是横屏上" must fall through to the main LLM intake classifier.
	if out, ok := svc.routeWaitingReplyWithOptions(context.Background(), []Commitment{c}, "这是横屏上", "zh", "", classify, true); ok {
		t.Fatalf("expected follow-up to open draft not to be hijacked by unrelated waiting task, got %+v", out)
	}
	// Fallback title cleanup must never slice a URL mid-path.
	fb := answerFallbackWithContext("zh", "确认", c.Title)
	if strings.Contains(fb, "https://") || strings.Contains(fb, "/home/") {
		t.Fatalf("fallback ack leaked raw URL or local path: %q", fb)
	}
	if !strings.Contains(fb, "znsoftm/angrybird") {
		t.Fatalf("fallback ack lost repo name: %q", fb)
	}
}
