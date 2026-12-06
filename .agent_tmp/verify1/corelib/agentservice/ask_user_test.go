package agentservice

import (
	"strings"
	"testing"
)

func TestDesktopLoginAnswerContinuesTheSameBrowser(t *testing.T) {
	sess := Session{Metadata: map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "这一步需要你在当前桌面的浏览器里完成登录或验证。登录状态会留在这个浏览器里，完成后这个 bot 会接着操作。",
	}}
	got, req, answer := buildEffectiveUserContent(sess, "登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。")
	if req == nil {
		t.Fatal("login answer started a new request")
	}
	if answer != "登录或验证已在当前桌面浏览器完成，请沿用这个登录状态继续。" {
		t.Fatalf("canonical answer=%q", answer)
	}
	if !strings.Contains(got, "current task") || !strings.Contains(got, "same browser") || !strings.Contains(got, "If this site opens a window") {
		t.Fatalf("continuation left the logged-in browser: %s", got)
	}
}

func TestAskUserAnswerStaysOnTheCurrentTask(t *testing.T) {
	sess := Session{Metadata: map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "Which folder?",
	}}
	got, req, answer := buildEffectiveUserContent(sess, "docs")
	if answer != "docs" {
		t.Fatalf("canonical answer=%q", answer)
	}
	if req == nil || !strings.Contains(got, "current task") {
		t.Fatalf("answer was not kept on the current task: %s", got)
	}
	if strings.Contains(got, "same browser") {
		t.Fatal("an ordinary answer was sent to the desktop browser")
	}
}

func TestResolveAskUserAnswerLettersAndMulti(t *testing.T) {
	options := []string{"继续用 InferX", "换成本地路径", "先观察"}
	if got := resolveAskUserAnswer("A", options); got != "继续用 InferX" {
		t.Fatalf("A -> %q", got)
	}
	if got := resolveAskUserAnswer("B；C", options); got != "换成本地路径；先观察" {
		t.Fatalf("B；C -> %q", got)
	}
	if got := resolveAskUserAnswer("换成本地路径", options); got != "换成本地路径" {
		t.Fatalf("label -> %q", got)
	}
}

func TestStructuredCheckoutChoiceResolvesToCanonicalAnswer(t *testing.T) {
	sess := Session{Metadata: map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "当前页面识别到的应付金额是 1.43。",
		sessionMetaPendingAskUserOptions:  `["确认支付 1.43","取消支付"]`,
	}}
	_, _, answer := buildEffectiveUserContent(sess, "1")
	if answer != "确认支付 1.43" {
		t.Fatalf("choice token 1 resolved to %q", answer)
	}
	_, _, answer = buildEffectiveUserContent(sess, "B")
	if answer != "取消支付" {
		t.Fatalf("choice token B resolved to %q", answer)
	}
}
