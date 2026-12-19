package guiapp

import (
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// cleanGUIFinalStreamText is the last floor on any GUI-assembled answer or
// reasoning text: reserved protocol tokens are removed and a periodic repeated
// tail is trimmed to one period. The streaming filters and guards stop the
// upstream while it happens; this pass covers the assembled buffers (including
// the raw fallback lanes) whose period can differ from the live filter lane.
func cleanGUIFinalStreamText(s string) string {
	if s == "" {
		return s
	}
	s = llm.StripModelProtocolTokens(s)
	if s == "" {
		return s
	}
	return llm.CleanStreamDegenerationText(s)
}

// sanitizeGUIStreamMessage applies the final text floor to one assistant
// message. Tool-call arguments are left untouched: they are protocol data,
// not prose shown to the user.
func sanitizeGUIStreamMessage(msg *llm.Message) {
	if msg == nil {
		return
	}
	msg.Content = cleanGUIFinalStreamText(msg.Content)
	msg.ReasoningContent = cleanGUIFinalStreamText(msg.ReasoningContent)
	msg.ReasoningChannel = cleanGUIFinalStreamText(msg.ReasoningChannel)
}

// sanitizeGUIStreamResponse applies the final text floor to every choice.
func sanitizeGUIStreamResponse(resp *llm.Response) {
	if resp == nil {
		return
	}
	for i := range resp.Choices {
		sanitizeGUIStreamMessage(&resp.Choices[i].Message)
	}
}
