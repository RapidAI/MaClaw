package agentservice

import (
	"regexp"
)

var (
	chatSecretValueZhRe = regexp.MustCompile(`((?:支付|付款|交易|银行卡|信用卡)?\s*(?:密码|口令|验证码|动态码|安全码)\s*(?:是|为|:|：)?\s*)([!-~０-９Ａ-Ｚａ-ｚ]{4,})`)
	chatSecretValueEnRe = regexp.MustCompile(`(?i)((?:payment\s+)?(?:password|passcode|verification code|security code|otp|one[- ]time code|sms code)\s*(?:is\s+|为\s*|:|：)?\s*)([!-~０-９Ａ-Ｚａ-ｚ]{4,})`)
)

// redactChatSecretValues removes authentication secrets at the service
// admission boundary. The model, transcript, control-plane continuation, and
// logs all downstream of PostMessage must never depend on a password or one
// time code typed as ordinary chat. Secure secret-fill uses its own endpoint;
// payment authentication remains user-terminal-only.
func redactChatSecretValues(content string) string {
	out := chatSecretValueZhRe.ReplaceAllString(content, `${1}【已隐藏】`)
	out = chatSecretValueEnRe.ReplaceAllString(out, `${1}【已隐藏】`)
	return out
}

// redactMessageHistorySecrets applies the same boundary when old turns are
// read back. Redacting only new admissions would leave secrets written before
// the boundary existed inside every later model prompt.
func redactMessageHistorySecrets(history []Message) []Message {
	for i := range history {
		history[i].Content = redactChatSecretValues(history[i].Content)
	}
	return history
}
