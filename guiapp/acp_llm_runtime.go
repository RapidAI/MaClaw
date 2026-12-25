package guiapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/acpagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const maxLocalAgentStderrBytes = 16 * 1024

func init() {
	llm.RegisterACPRequestHandler(doACPLLMRequest)
}

// acpLimitedBuffer caps captured stderr bytes so a noisy local CLI cannot grow
// host memory without bound.
type acpLimitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *acpLimitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max > 0 {
		rem := b.max - b.buf.Len()
		if rem > 0 {
			if len(p) > rem {
				b.buf.Write(p[:rem])
			} else {
				b.buf.Write(p)
			}
		}
	} else {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *acpLimitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// formatMessagesForACPCLI converts OpenAI-style chat messages into a system
// prompt and a plain-text prompt suitable for local ACP/CLI agents.
func formatMessagesForACPCLI(messages []interface{}) (systemPrompt, userPrompt string) {
	var sysParts []string
	var turns []string

	extractText := func(content any) string {
		switch v := content.(type) {
		case string:
			return strings.TrimSpace(v)
		case []any:
			var parts []string
			for _, item := range v {
				if m, ok := item.(map[string]any); ok {
					if typ, _ := m["type"].(string); typ == "text" {
						if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
							parts = append(parts, strings.TrimSpace(txt))
						}
					}
				}
			}
			return strings.Join(parts, "\n")
		default:
			return ""
		}
	}

	for _, raw := range messages {
		var m map[string]any
		switch v := raw.(type) {
		case map[string]any:
			m = v
		case llm.Message:
			m = map[string]any{
				"role":    v.Role,
				"content": v.Content,
			}
		default:
			data, err := json.Marshal(raw)
			if err != nil {
				continue
			}
			if err := json.Unmarshal(data, &m); err != nil {
				continue
			}
		}
		role, _ := m["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		text := extractText(m["content"])
		hasToolCalls := role == "assistant" && m["tool_calls"] != nil
		if text == "" && !hasToolCalls {
			continue
		}
		switch role {
		case "system":
			sysParts = append(sysParts, text)
		case "user":
			turns = append(turns, "User: "+text)
		case "assistant":
			if tcRaw, ok := m["tool_calls"]; ok && tcRaw != nil {
				if tcJSON, err := json.Marshal(tcRaw); err == nil && len(tcJSON) > 2 {
					if text != "" {
						turns = append(turns, "Assistant: "+text+"\nAssistant tool_calls: "+string(tcJSON))
					} else {
						turns = append(turns, "Assistant tool_calls: "+string(tcJSON))
					}
					continue
				}
			}
			turns = append(turns, "Assistant: "+text)
		case "tool":
			if name, _ := m["name"].(string); strings.TrimSpace(name) != "" {
				turns = append(turns, "Tool result ("+strings.TrimSpace(name)+"): "+text)
			} else {
				turns = append(turns, "Tool result: "+text)
			}
		default:
			turns = append(turns, text)
		}
	}

	systemPrompt = strings.Join(sysParts, "\n\n")
	if len(turns) == 1 && strings.HasPrefix(turns[0], "User: ") {
		userPrompt = strings.TrimPrefix(turns[0], "User: ")
	} else {
		userPrompt = strings.Join(turns, "\n\n")
	}
	return systemPrompt, strings.TrimSpace(userPrompt)
}

func doACPLLMRequest(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	onToken llm.TokenCallback,
	onReasoning llm.TokenCallback,
) (*llm.Response, error) {
	command, args, cwd, err := resolveACPProviderSpec(cfg)
	if err != nil {
		return nil, err
	}
	systemPrompt, userPrompt := formatMessagesForACPCLI(messages)
	if toolSpec := formatToolsForACPCLI(tools); toolSpec != "" {
		if systemPrompt != "" {
			systemPrompt = systemPrompt + "\n\n" + toolSpec
		} else {
			systemPrompt = toolSpec
		}
	}
	if userPrompt == "" {
		userPrompt = "Hello"
	}

	filteredOnToken, flushStream := newACPToolStreamFilter(onToken, len(tools) > 0)

	var text, reasoning string
	if isPiCLISpec(command, args) {
		text, reasoning, err = runPiCLITurn(ctx, command, args, cwd, cfg.Model, systemPrompt, userPrompt, filteredOnToken, onReasoning)
	} else {
		fullPrompt := userPrompt
		if systemPrompt != "" {
			fullPrompt = systemPrompt + "\n\n" + userPrompt
		}
		text, reasoning, err = runACPStdioTurn(ctx, command, args, cwd, cfg.Model, fullPrompt, filteredOnToken, onReasoning)
	}
	if err != nil {
		return nil, err
	}
	finishReason := "stop"
	var toolCalls []llm.ToolCall
	if len(tools) > 0 {
		text, toolCalls = parseACPToolCalls(text, tools)
		if len(toolCalls) > 0 {
			finishReason = "tool_calls"
		} else {
			flushStream()
		}
	}
	return &llm.Response{
		Choices: []llm.Choice{
			{
				Message: llm.Message{
					Role:             "assistant",
					Content:          text,
					ReasoningContent: reasoning,
					ToolCalls:        toolCalls,
				},
				FinishReason: finishReason,
			},
		},
	}, nil
}

// runACPStdioTurn executes one prompt on a local ACP stdio agent (such as
// Antigravity `agy acp`, Gemini CLI, Claude Code ACP, Codex ACP, OpenCode, or
// pi-acp) using a warm initialized process pool so subsequent turns skip binary
// startup and `initialize` handshake overhead.
func runACPStdioTurn(
	ctx context.Context,
	command string,
	args []string,
	cwd string,
	model string,
	prompt string,
	onToken llm.TokenCallback,
	onReasoning llm.TokenCallback,
) (string, string, error) {
	totalStart := time.Now()
	entry, reused, initDur, err := acquireWarmACPClient(ctx, command, args, cwd)
	if err != nil {
		return "", "", err
	}
	healthy := false
	defer func() {
		entry.release(healthy)
	}()

	sessStart := time.Now()
	sessCtx, sessCancel := context.WithTimeout(ctx, 30*time.Second)
	sessRes, err := entry.client.SessionNewWithResult(sessCtx, cwd, nil)
	sessCancel()
	sessDur := time.Since(sessStart)
	if err != nil {
		return "", "", wrapACPTurnError("ACP session/new 失败", err, entry.stderrText())
	}
	sessionID := sessRes.SessionID
	if wantModel := strings.TrimSpace(model); wantModel != "" && !strings.EqualFold(wantModel, acpProviderDefaultID) {
		setCtx, setCancel := context.WithTimeout(ctx, 10*time.Second)
		if setErr := entry.client.SessionSetModel(setCtx, sessionID, wantModel); setErr != nil {
			log.Printf("[ACP] session/set_model failed cmd=%s model=%q err=%v", command, wantModel, setErr)
		}
		setCancel()
	}

	var buf strings.Builder
	var thoughtBuf strings.Builder
	var chunks, thoughtChunks int
	var firstTokenDur time.Duration
	promptStart := time.Now()
	recordFirstToken := func() {
		if firstTokenDur == 0 {
			firstTokenDur = time.Since(promptStart)
		}
	}
	entry.client.SetUpdateHandler(func(u acpagent.SessionUpdateParams) {
		upd := u.Update
		if upd == nil {
			return
		}
		kind, _ := upd["sessionUpdate"].(string)
		if kind != "agent_message_chunk" && kind != "agent_thought_chunk" {
			return
		}
		content, _ := upd["content"].(map[string]any)
		if content == nil {
			return
		}
		chunk, _ := content["text"].(string)
		if chunk == "" {
			return
		}
		recordFirstToken()
		if kind == "agent_thought_chunk" {
			thoughtChunks++
			thoughtBuf.WriteString(chunk)
			if onReasoning != nil {
				onReasoning(chunk)
			}
			return
		}
		chunks++
		buf.WriteString(chunk)
		if onToken != nil {
			onToken(chunk)
		}
	})

	entry.client.SetReverseHandler(acpagent.DefaultReverseHandler(nil, acpagent.DenyPermission))

	_, err = entry.client.SessionPrompt(ctx, sessionID, []acpagent.ContentBlock{{Type: "text", Text: prompt}})
	promptDur := time.Since(promptStart)
	if err != nil {
		return "", "", wrapACPTurnError("ACP session/prompt 失败", err, entry.stderrText())
	}
	healthy = true
	log.Printf("[ACP] done cmd=%s reused=%t init=%s session_new=%s first_token=%s prompt=%s total=%s chunks=%d thought_chunks=%d out_len=%d thought_len=%d",
		command, reused, initDur.Round(time.Millisecond), sessDur.Round(time.Millisecond), firstTokenDur.Round(time.Millisecond), promptDur.Round(time.Millisecond), time.Since(totalStart).Round(time.Millisecond), chunks, thoughtChunks, buf.Len(), thoughtBuf.Len())
	return buf.String(), thoughtBuf.String(), nil
}

func wrapACPTurnError(prefix string, err error, stderr string) error {
	if detail := strings.TrimSpace(stderr); detail != "" {
		return fmt.Errorf("%s：%w（%s）", prefix, err, clipLocalRelayText(detail, 300))
	}
	return fmt.Errorf("%s：%w", prefix, err)
}

// normalizePiRPCArgs converts saved Pi CLI args (including older `-p --mode json`
// presets) into stdin/stdout RPC mode so prompts never hit OS command-line
// length limits or Windows cmd.exe escaping edge cases.
func normalizePiRPCArgs(baseArgs []string, model string) []string {
	args := make([]string, 0, len(baseArgs)+6)
	skipNext := false
	for i := 0; i < len(baseArgs); i++ {
		if skipNext {
			skipNext = false
			continue
		}
		a := strings.TrimSpace(baseArgs[i])
		if a == "" || a == "-p" || a == "--print" || a == "--" {
			continue
		}
		if a == "--mode" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "--mode=") {
			continue
		}
		args = append(args, a)
	}
	args = append(args, "--mode", "rpc")
	if !hasCLIFlag(args, "--no-tools") && !hasCLIFlag(args, "--tools") {
		args = append(args, "--no-tools")
	}
	if !hasCLIFlag(args, "--no-session") && !hasCLIFlag(args, "--session") {
		args = append(args, "--no-session")
	}
	model = strings.TrimSpace(model)
	if model != "" && !strings.EqualFold(model, acpProviderDefaultID) && !hasCLIFlag(args, "--model") {
		args = append(args, "--model", model)
	}
	return args
}

// runPiCLITurn invokes Pi CLI in `--mode rpc` over stdin/stdout NDJSON so
// MaClaw reuses Pi's already-logged-in credentials without copying secrets or
// passing prompt text through command-line arguments.
func runPiCLITurn(
	ctx context.Context,
	command string,
	baseArgs []string,
	cwd string,
	model string,
	systemPrompt string,
	prompt string,
	onToken llm.TokenCallback,
	onReasoning llm.TokenCallback,
) (string, string, error) {
	totalStart := time.Now()
	args := normalizePiRPCArgs(baseArgs, model)
	cmd := buildLocalAgentExecCommand(ctx, command, args, cwd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return "", "", err
	}
	stderr := &acpLimitedBuffer{max: maxLocalAgentStderrBytes}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return "", "", fmt.Errorf("启动 Pi CLI 失败：%w", err)
	}

	var exited atomic.Bool
	stopKill := context.AfterFunc(ctx, func() {
		if !exited.Load() && cmd.Process != nil {
			terminateLocalACPProcessTree(cmd.Process)
		}
	})
	defer func() {
		stopKill()
		_ = stdin.Close()
		if !exited.Load() && cmd.Process != nil {
			terminateLocalACPProcessTree(cmd.Process)
		}
	}()

	fullPrompt := prompt
	if systemPrompt != "" {
		fullPrompt = systemPrompt + "\n\n" + prompt
	}
	reqBytes, err := json.Marshal(map[string]any{
		"type":    "prompt",
		"message": fullPrompt,
	})
	if err != nil {
		return "", "", err
	}
	if _, err := stdin.Write(append(reqBytes, '\n')); err != nil {
		return "", "", fmt.Errorf("向 Pi CLI 发送请求失败：%w", err)
	}

	text, reasoning, stats, readErr := readPiJSONStreamWithReasoning(stdout, onToken, onReasoning, totalStart)
	// Close stdin once the turn finishes so Pi RPC exits promptly instead of
	// waiting for another command.
	_ = stdin.Close()
	if !exited.Load() && cmd.Process != nil {
		terminateLocalACPProcessTree(cmd.Process)
	}
	waitErr := cmd.Wait()
	exited.Store(true)

	if readErr != nil && readErr != io.EOF {
		return "", "", readErr
	}
	if ctx.Err() != nil && text == "" {
		return "", "", ctx.Err()
	}
	if waitErr != nil && text == "" {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", "", fmt.Errorf("Pi CLI 执行失败：%v（%s）", waitErr, clipLocalRelayText(detail, 300))
		}
		return "", "", fmt.Errorf("Pi CLI 执行失败：%w", waitErr)
	}
	log.Printf("[PiCLI] done model=%q first_token=%s total=%s chunks=%d thought_chunks=%d out_len=%d thought_len=%d",
		model, stats.firstToken.Round(time.Millisecond), time.Since(totalStart).Round(time.Millisecond), stats.chunks, stats.thoughtChunks, len(text), len(reasoning))
	return text, reasoning, nil
}

type piStreamStats struct {
	firstToken    time.Duration
	chunks        int
	thoughtChunks int
}

func hasCLIFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// readPiJSONStream parses Pi's `--mode rpc` / `--mode json` NDJSON event lines,
// forwarding text deltas to onToken.
func readPiJSONStream(r io.Reader, onToken llm.TokenCallback) (string, error) {
	text, _, _, err := readPiJSONStreamWithReasoning(r, onToken, nil, time.Now())
	return text, err
}

// readPiJSONStreamWithReasoning parses Pi's NDJSON event lines, streaming both
// text deltas and thinking deltas live, surfacing RPC prompt errors, and
// stopping cleanly on `agent_end`.
func readPiJSONStreamWithReasoning(r io.Reader, onToken, onReasoning llm.TokenCallback, startedAt time.Time) (string, string, piStreamStats, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var out strings.Builder
	var thoughtOut strings.Builder
	var lastText string
	var stats piStreamStats
	recordFirstToken := func() {
		if stats.firstToken == 0 && !startedAt.IsZero() {
			stats.firstToken = time.Since(startedAt)
		}
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			recordFirstToken()
			stats.chunks++
			out.WriteString(line)
			out.WriteByte('\n')
			if onToken != nil {
				onToken(line + "\n")
			}
			continue
		}
		evType, _ := ev["type"].(string)
		switch evType {
		case "response":
			if ok, hasOK := ev["success"].(bool); hasOK && !ok {
				errMsg, _ := ev["error"].(string)
				if errMsg == "" {
					errMsg = "Pi RPC 请求失败"
				}
				return out.String(), thoughtOut.String(), stats, fmt.Errorf("%s", clipLocalRelayText(errMsg, 300))
			}
		case "message_update":
			if am, ok := ev["assistantMessageEvent"].(map[string]any); ok {
				switch t, _ := am["type"].(string); t {
				case "text_delta":
					if delta, _ := am["delta"].(string); delta != "" {
						recordFirstToken()
						stats.chunks++
						out.WriteString(delta)
						if onToken != nil {
							onToken(delta)
						}
					}
				case "thinking_delta":
					if delta, _ := am["delta"].(string); delta != "" {
						recordFirstToken()
						stats.thoughtChunks++
						thoughtOut.WriteString(delta)
						if onReasoning != nil {
							onReasoning(delta)
						}
					}
				}
			}
		case "message_end":
			if msg, ok := ev["message"].(map[string]any); ok {
				if role, _ := msg["role"].(string); strings.EqualFold(role, "assistant") {
					if txt := extractPiMessageText(msg["content"]); txt != "" {
						lastText = txt
					} else if sr, _ := msg["stopReason"].(string); strings.EqualFold(sr, "error") {
						if errMsg, _ := msg["errorMessage"].(string); strings.TrimSpace(errMsg) != "" {
							return out.String(), thoughtOut.String(), stats, fmt.Errorf("%s", clipLocalRelayText(errMsg, 300))
						}
					}
				}
			}
		case "agent_end":
			if out.Len() == 0 && lastText != "" {
				recordFirstToken()
				stats.chunks++
				if onToken != nil {
					onToken(lastText)
				}
				return lastText, thoughtOut.String(), stats, nil
			}
			return out.String(), thoughtOut.String(), stats, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return out.String(), thoughtOut.String(), stats, err
	}
	if out.Len() == 0 && lastText != "" {
		recordFirstToken()
		stats.chunks++
		if onToken != nil {
			onToken(lastText)
		}
		return lastText, thoughtOut.String(), stats, nil
	}
	return out.String(), thoughtOut.String(), stats, nil
}

func extractPiMessageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if typ, _ := m["type"].(string); typ == "text" {
					if txt, ok := m["text"].(string); ok {
						parts = append(parts, txt)
					}
				}
			}
		}
		return strings.Join(parts, "")
	default:
		return ""
	}
}
