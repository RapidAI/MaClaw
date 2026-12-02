package agentservice

import (
	"strings"
	"testing"
)

func TestChatSecretValuesAreRedactedAtAdmissionBoundary(t *testing.T) {
	for _, tc := range []string{
		"你直接点支付，密码 790421",
		"支付密码：790421",
		"短信验证码是 123456",
		"支付密码是 ７９０４２１",
		"payment password is horse42",
		"otp: 918273",
		"one-time code is 445566",
	} {
		got := redactChatSecretValues(tc)
		if strings.Contains(got, "790421") || strings.Contains(got, "123456") || strings.Contains(got, "horse42") || strings.Contains(got, "918273") || strings.Contains(got, "445566") {
			t.Fatalf("secret survived redaction in %q -> %q", tc, got)
		}
		if !strings.Contains(got, "【已隐藏】") {
			t.Fatalf("redaction marker missing in %q -> %q", tc, got)
		}
	}

	if got := redactChatSecretValues("支付密码是 ７９０４２１"); strings.Contains(got, "７９０４２１") {
		t.Fatalf("full-width secret survived: %q", got)
	}
	if got := redactChatSecretValues("支付密码：ab#+=/~-_42"); strings.Contains(got, "ab#+=/~-_42") || strings.Contains(got, "+=/") {
		t.Fatalf("ascii-symbol secret partially survived: %q", got)
	}
	for _, harmless := range []string{"密码忘记了怎么办", "验证码收不到", "确认支付 1.43"} {
		if got := redactChatSecretValues(harmless); got != harmless {
			t.Fatalf("harmless text redacted: %q -> %q", harmless, got)
		}
	}
}

func TestChatSecretRedactionDoesNotTruncateLongSecrets(t *testing.T) {
	secret := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEF"
	got := redactChatSecretValues("支付密码：" + secret)
	if strings.Contains(got, secret) || strings.Contains(got, "XYZABCDEF") || strings.Contains(got, "abcdef") {
		t.Fatalf("long secret partially survived: %q", got)
	}
	if !strings.Contains(got, "【已隐藏】") {
		t.Fatalf("redaction marker missing: %q", got)
	}
}

func TestMessageHistoryReadbackRedactsOldSecrets(t *testing.T) {
	history := []Message{
		{Role: MessageRoleUser, Content: "你直接点支付，密码 790421"},
		{Role: MessageRoleAssistant, Content: "我收到验证码 123456"},
		{Role: MessageRoleUser, Content: "确认支付 1.43"},
	}
	got := redactMessageHistorySecrets(history)
	for _, bad := range []string{"790421", "123456"} {
		for _, msg := range got {
			if strings.Contains(msg.Content, bad) {
				t.Fatalf("old secret %s survived in %#v", bad, got)
			}
		}
	}
	if got[2].Content != "确认支付 1.43" {
		t.Fatalf("ordinary payment confirmation altered: %#v", got[2])
	}
}
