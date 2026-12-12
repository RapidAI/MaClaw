package llm

import (
	"fmt"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/cursorcode"
)

// CursorChatUnsupportedMessage is what a caller sees when a saved Cursor
// login would be posted to an OpenAI, Anthropic, Responses, or Gemini chat
// endpoint. Cursor's own chat is Connect-RPC, and this host rejects those wires.
const CursorChatUnsupportedMessage = "Cursor 登录已保存，但这里的对话还不能走 Cursor 自己的接口。Cursor 的对话不是 OpenAI 兼容地址，直接发送会被拒绝。"

// CursorChatUnsupported reports a Cursor account row, or any request aimed
// at Cursor's auth host. That host does not serve chat completions.
func CursorChatUnsupported(name, rawURL string) bool {
	return cursorcode.Matches(name, rawURL)
}

func refuseCursorChat(cfg corelib.MaclawLLMConfig) error {
	if CursorChatUnsupported(cfg.ProviderName, cfg.URL) {
		return fmt.Errorf("%s", CursorChatUnsupportedMessage)
	}
	return nil
}
