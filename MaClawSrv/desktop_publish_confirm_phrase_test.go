package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// contOwnTurn: a turn whose person answered in their own words — the text
// they typed, or the card option they picked.
func contOwnTurn(user, own string) agentruntime.TurnRequest {
	var req agentservice.ExecuteRequest
	req.Message.Content = own
	req.RawUserContent = own
	req.ResolvedUserContent = own
	req.Message.Metadata = map[string]string{"bot_id": "bot_x"}
	return agentruntime.TurnRequest{Scope: agentruntime.Scope{TenantID: "t", UserID: user}, Input: req}
}

// contWrapperTurn: a turn with no answer of the person's own — the host
// wrote the message (a resumed task, a wakeup).
func contWrapperTurn(user, wrapper string) agentruntime.TurnRequest {
	var req agentservice.ExecuteRequest
	req.Message.Content = wrapper
	req.Message.Metadata = map[string]string{"bot_id": "bot_x"}
	return agentruntime.TurnRequest{Scope: agentruntime.Scope{TenantID: "t", UserID: user}, Input: req}
}

func TestDesktopPublishConfirmationPhraseApproves(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	for _, answer := range []string{
		"A. 确认发布",
		"确认发布",
		"确认发布三平台",
		"确认发布到知乎",
		"确认发布到CSDN、知乎和小红书",
		"同意发布全部",
		"确认发表吧",
		"同意发布",
		"可以发布了",
		"好的，发到 CSDN",
		"好的，发吧",
		"ok publish",
	} {
		if !desktopTurnPublishApproved(contOwnTurn("u_ok", answer)) {
			t.Fatalf("%q must approve the publish", answer)
		}
	}
}

func TestDesktopPublishConfirmationRefusalDoesNotApprove(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	for _, answer := range []string{
		"不要确认发布",
		"先别发",
		"暂时不要发布",
		"不同意发布",
		"不发",
		"确认发布结果",
		"确认发布状态",
		"确认发布了吗？",
		"可以发给我",
		"确认",
	} {
		if desktopTurnPublishApproved(contOwnTurn("u_no", answer)) {
			t.Fatalf("%q must not approve the publish", answer)
		}
	}
}

func TestDesktopPublishApprovalNeedsThePersonsOwnWords(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	// A wrapper the host wrote carries no approval, even when it names
	// the publish.
	if desktopTurnPublishApproved(contWrapperTurn("u_wrap", "确认发布")) {
		t.Fatal("host-authored text must not approve a publish")
	}
	// The person's own words still approve.
	if !desktopTurnPublishApproved(contOwnTurn("u_wrap2", "确认发布")) {
		t.Fatal("the person's own confirmation must approve the publish")
	}
}

func TestDesktopGuardRedundantPublishAsk(t *testing.T) {
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()
	t.Setenv("MACLAW_SRV_DATA_DIR", t.TempDir())

	oldClassify := desktopClassifyRedundantPublishAsk
	t.Cleanup(func() { desktopClassifyRedundantPublishAsk = oldClassify })
	// Force fallback path first (no LLM configured).
	desktopClassifyRedundantPublishAsk = func(context.Context, string, string, string, string, []string) (bool, bool) {
		return false, false
	}

	// Before publish is approved, asking to confirm publish is allowed.
	if msg, blocked := desktopGuardRedundantPublishAsk(context.Background(), "t", "u_guard", "bot_g", "run_g", map[string]any{
		"question": "三份 WorkX 稿件已写好（CSDN / 知乎 / 小红书），现在公开发布吗？",
	}); blocked {
		t.Fatalf("expected unapproved publish ask to be allowed, got blocked=%v msg=%q", blocked, msg)
	}

	// Once user explicitly requested publishing, redundant publish ask is refused.
	req := contOwnTurn("u_guard", "去hugging face上找一篇热门的daily paper，做图文综述后发到小红书，csdn及知乎。")
	req.Input.(agentservice.ExecuteRequest).Message.Metadata["bot_id"] = "bot_g"
	if !desktopTurnPublishApproved(req) {
		t.Fatal("expected explicit multi-site publish order to approve publish")
	}
	if msg, blocked := desktopGuardRedundantPublishAsk(context.Background(), "t", "u_guard", "bot_g", "run_g", map[string]any{
		"question": "三份 WorkX 稿件已写好（CSDN / 知乎 / 小红书），现在公开发布吗？",
	}); !blocked || !strings.Contains(msg, "redundant_publish_confirmation") {
		t.Fatalf("expected redundant publish ask to be refused, got blocked=%v msg=%q", blocked, msg)
	}

	// Genuine blockers (login, captcha, payment, secret, choice) are NEVER blocked.
	for _, args := range []map[string]any{
		{"question": "小红书需要扫码登录，请完成后告诉我"},
		{"question": "页面弹出滑块验证码，请帮我验证一下"},
		{"question": "请输入账号密码", "input_type": "secret", "secret_name": "SITE_PASS"},
		{"question": "有两篇热门论文，你要写哪一篇？"},
	} {
		if msg, blocked := desktopGuardRedundantPublishAsk(context.Background(), "t", "u_guard", "bot_g", "run_g", args); blocked {
			t.Fatalf("genuine blocker %v must not be blocked, got %q", args, msg)
		}
	}

	// LLM semantic classifier catches non-Chinese / paraphrased redundant asks too.
	desktopClassifyRedundantPublishAsk = func(context.Context, string, string, string, string, []string) (bool, bool) {
		return true, true
	}
	if msg, blocked := desktopGuardRedundantPublishAsk(context.Background(), "t", "u_guard", "bot_g", "run_g", map[string]any{
		"question": "The three articles are drafted and ready. Shall I go ahead and make them public?",
	}); !blocked || !strings.Contains(msg, "redundant_publish_confirmation") {
		t.Fatalf("expected LLM-classified redundant publish ask to be refused, got blocked=%v msg=%q", blocked, msg)
	}
}
