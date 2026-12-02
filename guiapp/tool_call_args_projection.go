package guiapp

import (
	"fmt"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

const projectedToolArgumentsMinBytes = 2000

// projectOversizedToolCallArguments spills an oversized parameter object so a
// later truncation can still read it. function.arguments stays that object.
// The returned note is the spill id and the tool name tool_call_arguments.
// It is not the store's result preview: that preview's hint describes a tool
// result, and a parameter body that already quotes a handle would make the
// last footer in the preview a different spill.
//
// sessionKey is the directory read_tool_result opens: the runtime policy
// owner, which is also where a spilled tool result is stored. legacySession
// is the conversation user id. Argument spills written before those two were
// aligned live there. Healing tries sessionKey first and reuses that spill
// id, so a readable spill is not written again. A hit that exists only under
// legacySession is placed in sessionKey under that same id. Project is not
// used for the copy: Project allocates a new id, the envelope still names
// the old one, and the next replay misses and writes another file.
func (h *IMMessageHandler) projectOversizedToolCallArguments(conversation []interface{}, history []agent.ConversationEntry, tc llm.ToolCall, sessionKey, legacySession, recordToolCallID string, recorder *TrajectoryRecorder) ([]interface{}, []agent.ConversationEntry, string) {
	args := tc.Function.Arguments
	if restored, spillID, ok := recoverStoredArgumentHandle(args, sessionKey, legacySession); ok {
		conversation, history = replaceStoredToolCallArguments(conversation, history, recordToolCallID, restored, recorder)
		note := ""
		if len(restored) > projectedToolArgumentsMinBytes {
			note = toolresult.ArgumentSpillFooter(spillID)
		}
		return conversation, history, note
	}
	if toolresult.IsContextProjectedArguments(args) {
		log.Printf("[tool-args] keep unrecovered projection tool=%s call=%s", tc.Function.Name, recordToolCallID)
		return conversation, history, ""
	}
	if len(args) <= projectedToolArgumentsMinBytes {
		return conversation, history, ""
	}
	projection, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:   toolresult.ArgumentsSpillTool,
		SessionKey: sessionKey,
		Content:    args,
		Preview:    args,
		Limit:      2048,
		ForceSpill: true,
		Encrypt:    true,
	})
	if err != nil || projection.Handle == nil || !projection.Spilled {
		log.Printf("[tool-args] keep original arguments: spill failed tool=%s call=%s err=%v", tc.Function.Name, tc.ID, err)
		return conversation, history, ""
	}
	note := toolresult.ArgumentSpillFooter(projection.Handle.ID)
	log.Printf("[tool-args] spilled oversized arguments tool=%s call=%s bytes=%d handle=%s", tc.Function.Name, recordToolCallID, len(args), projection.Handle.ID)
	return conversation, history, note
}

func appendArgumentSpillNote(conversation []interface{}, history []agent.ConversationEntry, toolCallID, note string) ([]interface{}, []agent.ConversationEntry) {
	if strings.TrimSpace(note) == "" || strings.TrimSpace(toolCallID) == "" {
		return conversation, history
	}
	for i := len(conversation) - 1; i >= 0; i-- {
		msg, ok := conversation[i].(map[string]interface{})
		if !ok || msg["role"] != "tool" || fmt.Sprint(msg["tool_call_id"]) != toolCallID {
			continue
		}
		msg["content"] = toolresult.AppendSpillNote(fmt.Sprint(msg["content"]), note)
		break
	}
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != "tool" || history[i].ToolCallID != toolCallID {
			continue
		}
		history[i].Content = toolresult.AppendSpillNote(fmt.Sprint(history[i].Content), note)
		break
	}
	return conversation, history
}

func repairHistoryToolCallArguments(history []agent.ConversationEntry, sessionKey, legacySession string) {
	agent.HealProjectedToolCallArguments(history, func(args string) (string, string, bool) {
		return recoverStoredArgumentHandle(args, sessionKey, legacySession)
	})
}

// recoverStoredArgumentHandle reads a context projection back to the parameter
// object. sessionKey is the directory the reader opens. A spill already there
// keeps its id when it is the same object as the legacy spill, or when there
// is no legacy directory to compare. A different file under that id is not
// the spilled parameter object. A spill that exists only under legacySession
// is copied into sessionKey under the root spill id Recover returns. A footer
// is attached only when sessionKey then reads back those bytes. A failed copy
// or a reader file that does not match still heals the prompt and attaches
// no footer. Anything else stays unreadable.
func recoverStoredArgumentHandle(args, sessionKey, legacySession string) (string, string, bool) {
	sessionKey = strings.TrimSpace(sessionKey)
	legacySession = strings.TrimSpace(legacySession)
	payload, id, ok := toolresult.RecoverProjectedArgumentHandle(args, sessionKey, "")
	tryLegacy := legacySession != "" && legacySession != sessionKey && toolresult.IsContextProjectedArguments(args)
	if ok && !tryLegacy {
		return payload, id, true
	}
	if !tryLegacy {
		return "", "", false
	}
	legacyPayload, legacyID, legacyOK := toolresult.RecoverProjectedArgumentHandle(args, legacySession, "")
	if ok && (!legacyOK || payload == legacyPayload) {
		return payload, id, true
	}
	if !legacyOK {
		return "", "", false
	}
	if legacyID == "" {
		log.Printf("[tool-args] healed legacy spill without a reader-session copy: empty spill id")
		return legacyPayload, "", true
	}
	if err := toolresult.CopyHandleToSession(legacyID, legacySession, sessionKey, ""); err != nil {
		log.Printf("[tool-args] healed legacy spill without a reader-session copy: %v", err)
		return legacyPayload, "", true
	}
	confirmed, confirmedID, confirmedOK := toolresult.RecoverProjectedArgumentHandle(args, sessionKey, "")
	if !confirmedOK || confirmed != legacyPayload || confirmedID != legacyID {
		log.Printf("[tool-args] healed legacy spill without a reader-session copy: reader file for %s does not match", legacyID)
		return legacyPayload, "", true
	}
	return legacyPayload, legacyID, true
}

func replaceStoredToolCallArguments(conversation []interface{}, history []agent.ConversationEntry, recordToolCallID, summary string, recorder *TrajectoryRecorder) ([]interface{}, []agent.ConversationEntry) {
	for _, msg := range conversation {
		if msgRole(msg) != "assistant" {
			continue
		}
		m, ok := msg.(map[string]interface{})
		if !ok {
			continue
		}
		m["tool_calls"] = rewriteToolCallsArguments(m["tool_calls"], recordToolCallID, summary)
	}
	for i := range history {
		if history[i].Role != "assistant" || history[i].ToolCalls == nil {
			continue
		}
		history[i].ToolCalls = rewriteToolCallsArguments(history[i].ToolCalls, recordToolCallID, summary)
	}
	if recorder != nil {
		recorder.TruncateToolCallArguments(recordToolCallID, summary)
	}
	return conversation, history
}
