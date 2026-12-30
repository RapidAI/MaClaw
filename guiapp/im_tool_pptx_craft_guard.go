package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const (
	maxCraftToolCallsPerTurn      = 4
	maxCraftToolElapsedPerTurn    = 120 * time.Second
	maxCraftToolConsecutiveStreak = 3
)

// checkCraftToolBudget enforces per-turn call count, cumulative wall-clock
// duration, and consecutive-streak limits on craft_tool. State lives on
// LoopContext (never on IMMessageHandler) so concurrent sessions stay isolated.
func (c *LoopContext) checkCraftToolBudget() string {
	if c == nil {
		return ""
	}
	c.craftBudgetMu.Lock()
	defer c.craftBudgetMu.Unlock()
	if c.craftToolCalls >= maxCraftToolCallsPerTurn {
		return fmt.Sprintf("本轮 craft_tool 调用已达到上限（%d 次）。请直接使用内置工具（如 office write_pptx、bash 批量命令或 read_file）完成剩余步骤，不要继续用 craft_tool 生成脚本。", maxCraftToolCallsPerTurn)
	}
	if c.craftToolElapsed >= maxCraftToolElapsedPerTurn {
		return fmt.Sprintf("本轮 craft_tool 累计耗时已达上限（%ds）。请改用内置工具直接完成任务，避免继续等待脚本生成。", int(c.craftToolElapsed.Seconds()))
	}
	if c.craftToolStreak >= maxCraftToolConsecutiveStreak {
		return fmt.Sprintf("已连续 %d 次调用 craft_tool 且未推进核心交付物，触发防循环熔断。请改用内置工具（如 office write_pptx）直接交付结果或向用户说明阻塞原因。", c.craftToolStreak)
	}
	return ""
}

func (c *LoopContext) recordCraftToolRun(elapsed time.Duration) {
	if c == nil {
		return
	}
	c.craftBudgetMu.Lock()
	c.craftToolCalls++
	c.craftToolStreak++
	if elapsed > 0 {
		c.craftToolElapsed += elapsed
	}
	c.craftBudgetMu.Unlock()
}

func (c *LoopContext) resetCraftToolStreak() {
	if c == nil {
		return
	}
	c.craftBudgetMu.Lock()
	c.craftToolStreak = 0
	c.craftBudgetMu.Unlock()
}

func (c *LoopContext) resetCraftToolBudget() {
	if c == nil {
		return
	}
	c.craftBudgetMu.Lock()
	c.craftToolCalls = 0
	c.craftToolElapsed = 0
	c.craftToolStreak = 0
	c.craftBudgetMu.Unlock()
}

// withCraftToolRequestTrace ensures internal simple_llm calls made by
// craft_tool carry the parent loop's owner/request/loop/iteration metadata so
// llm-scheduler never records trace_gap.
func withCraftToolRequestTrace(ctx context.Context, policyUserID string, policyLoop *LoopContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	trace, _ := llm.RequestTraceFromContext(ctx)
	trace.Caller = "craft_tool"
	if strings.TrimSpace(trace.OwnerID) == "" {
		trace.OwnerID = strings.TrimSpace(policyUserID)
	}
	if policyLoop != nil {
		if strings.TrimSpace(trace.RequestID) == "" {
			trace.RequestID = strings.TrimSpace(policyLoop.Runtime.RequestID)
		}
		if strings.TrimSpace(trace.LoopID) == "" {
			trace.LoopID = strings.TrimSpace(policyLoop.ID)
		}
		if trace.Iteration <= 0 {
			trace.Iteration = policyLoop.Iteration()
		}
	}
	return llm.WithRequestTrace(ctx, trace)
}

// craftToolPPTXGuardMessage blocks craft_tool from generating, unpacking, or
// patching .pptx/.potx/OOXML archives. Placed in im_tool_execution.go alongside
// payload guards (not in expertToolCallRejectionWithDef) to keep
// expertGateDualEval clean.
func craftToolPPTXGuardMessage(toolName string, args map[string]interface{}) string {
	if !strings.EqualFold(strings.TrimSpace(toolName), "craft_tool") {
		return ""
	}
	blob := collectCraftToolPayloadText(args)
	if blob == "" {
		return ""
	}
	if payloadTargetsPPTXOrOOXML(blob) {
		return "禁止使用 craft_tool 生成、拆解或修改 .pptx/.potx/OOXML 文件。请直接调用 office(action=\"write_pptx\") 套用内置或已导入模板并覆盖写入；如需调整排版或配色，直接修改 data 参数后重新调用 office(action=\"write_pptx\")。"
	}
	return ""
}

// bashPPTXMutationGuardMessage closes the bash bypass hole when a PPT workflow
// is active: blocks shell scripts that unpack, patch, or repack .pptx/.potx
// archives while allowing lightweight image downloads (curl/wget) and
// read-only checks.
func bashPPTXMutationGuardMessage(toolName string, args map[string]interface{}, isPPTWorkflow bool) string {
	if !isPPTWorkflow || !strings.EqualFold(strings.TrimSpace(toolName), "bash") {
		return ""
	}
	cmd := strings.ToLower(strings.TrimSpace(stringVal(args, "command")))
	if cmd == "" {
		return ""
	}
	if contentMutatesPPTX(cmd) {
		return "禁止通过 bash 脚本拆解、修改或重打包 .pptx/.potx 文件。请直接调整 data 参数并调用 office(action=\"write_pptx\") 生成或覆盖 PPTX。"
	}
	return ""
}

// writeFilePPTXScriptGuardMessage closes the two-step bypass where a model
// writes a helper script via write_file and runs it via bash to mutate .pptx,
// while allowing harmless helper scripts (e.g. batch image downloaders) that
// only mention .pptx in a comment.
func writeFilePPTXScriptGuardMessage(toolName string, args map[string]interface{}, isPPTWorkflow bool) string {
	if !isPPTWorkflow || !strings.EqualFold(strings.TrimSpace(toolName), "write_file") {
		return ""
	}
	filePath := strings.TrimSpace(stringVal(args, "path"))
	if filePath == "" {
		filePath = strings.TrimSpace(stringVal(args, "file_path"))
	}
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".py", ".ps1", ".sh", ".js", ".mjs":
	default:
		return ""
	}
	content := strings.ToLower(stringVal(args, "content"))
	if content == "" {
		return ""
	}
	if contentMutatesPPTX(content) {
		return "禁止通过 write_file 编写拆解或修改 .pptx/.potx 的脚本。请直接调整 data 参数并调用 office(action=\"write_pptx\") 生成或覆盖 PPTX。"
	}
	return ""
}

func contentMutatesPPTX(lower string) bool {
	hasPPTXTarget := strings.Contains(lower, ".pptx") ||
		strings.Contains(lower, ".potx") ||
		strings.Contains(lower, "python-pptx") ||
		strings.Contains(lower, "from pptx") ||
		strings.Contains(lower, "import pptx") ||
		strings.Contains(lower, "ppt/slides") ||
		strings.Contains(lower, "slidelayouts")
	if !hasPPTXTarget {
		return false
	}
	for _, sig := range []string{
		"python-pptx", "from pptx", "import pptx",
		"zipfile", "unzip", "expand-archive", "compress-archive",
		"ppt/slides", "slidelayouts", "slidemasters",
		"xml.etree", "lxml", "writestr(", ".write(", "sed -i", "replace(",
	} {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

func isPPTWorkflowContext(userText string, policyLoop *LoopContext) bool {
	check := func(s string) bool {
		lower := strings.ToLower(strings.TrimSpace(s))
		if lower == "" {
			return false
		}
		return strings.Contains(lower, "ppt") ||
			strings.Contains(lower, "幻灯片") ||
			strings.Contains(lower, "演示文稿")
	}
	if check(userText) {
		return true
	}
	if policyLoop != nil {
		if check(policyLoop.Description) {
			return true
		}
		if hasPPTArtifactInConversation(policyLoop.Conversation) {
			return true
		}
	}
	return false
}

// hasPPTArtifactInConversation scans backwards with zero-alloc string
// assertions so bash/write_file guards avoid fmt.Sprint overhead on large
// multimodal histories.
func hasPPTArtifactInConversation(conversation []interface{}) bool {
	for i := len(conversation) - 1; i >= 0; i-- {
		msg, ok := conversation[i].(map[string]interface{})
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "tool" && role != "system" {
			continue
		}
		content, ok := msg["content"].(string)
		if !ok || content == "" {
			continue
		}
		if strings.Contains(content, "已成功写入 PPTX 文件:") ||
			strings.Contains(content, "已注册为导入模板") ||
			strings.Contains(content, "[已保留PPT产物状态]") {
			return true
		}
	}
	return false
}

func collectCraftToolPayloadText(args map[string]interface{}) string {
	if len(args) == 0 {
		return ""
	}
	var b strings.Builder
	for _, key := range []string{"task", "user_prompt", "instructions", "output", "script", "code"} {
		if s := strings.TrimSpace(stringVal(args, key)); s != "" {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
	if rawArtifacts, ok := args["expected_artifacts"]; ok {
		switch v := rawArtifacts.(type) {
		case []string:
			for _, item := range v {
				b.WriteString(item)
				b.WriteByte('\n')
			}
		case []interface{}:
			for _, item := range v {
				if s, ok := item.(string); ok {
					b.WriteString(s)
					b.WriteByte('\n')
				}
			}
		}
	}
	return strings.ToLower(b.String())
}

func payloadTargetsPPTXOrOOXML(lower string) bool {
	for _, marker := range []string{
		".pptx", ".potx", "python-pptx", "from pptx", "import pptx",
		"ppt/slides", "slidelayouts", "slidemasters", "ooxml",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if strings.Contains(lower, "zipfile") && (strings.Contains(lower, "ppt") || strings.Contains(lower, "slide")) {
		return true
	}
	return false
}

// extractPPTArtifactAnchor scans conversation tool outputs before a full
// context checkpoint and extracts durable PPT workflow anchors (imported
// template IDs and generated .pptx paths) so mid-turn compaction does not drop
// them and cause repeated work.
func extractPPTArtifactAnchor(conversation []interface{}) string {
	var templates, outputs []string
	seenTpl := map[string]bool{}
	seenOut := map[string]bool{}
	addTemplate := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seenTpl[id] {
			seenTpl[id] = true
			templates = append(templates, id)
		}
	}
	addOutput := func(out string) {
		out = strings.TrimSpace(out)
		if out != "" && !seenOut[out] {
			seenOut[out] = true
			outputs = append(outputs, out)
		}
	}
	for _, raw := range conversation {
		msg, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		content, ok := msg["content"].(string)
		if !ok || content == "" {
			continue
		}
		if role == "system" && strings.Contains(content, "[已保留PPT产物状态]") {
			parseExistingPPTArtifactAnchor(content, addTemplate, addOutput)
			continue
		}
		if role != "tool" {
			continue
		}
		if id := extractImportedPPTTemplateID(content); id != "" {
			addTemplate(id)
		}
		if idx := strings.Index(content, "已成功写入 PPTX 文件:"); idx >= 0 {
			rest := strings.TrimSpace(content[idx+len("已成功写入 PPTX 文件:"):])
			if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
				rest = strings.TrimSpace(rest[:nl])
			}
			addOutput(rest)
		}
	}
	if len(templates) == 0 && len(outputs) == 0 {
		return ""
	}
	var parts []string
	if len(templates) > 0 {
		parts = append(parts, "已导入模板ID="+strings.Join(templates, ","))
	}
	if len(outputs) > 0 {
		parts = append(parts, "已生成PPTX="+strings.Join(outputs, ","))
	}
	return "[已保留PPT产物状态] " + strings.Join(parts, "；") + "（继续修改请直接调整 data 并调用 office write_pptx，严禁用 craft_tool/bash 手改 .pptx）"
}

func parseExistingPPTArtifactAnchor(content string, addTemplate, addOutput func(string)) {
	idx := strings.Index(content, "[已保留PPT产物状态]")
	if idx < 0 {
		return
	}
	body := strings.TrimSpace(content[idx+len("[已保留PPT产物状态]"):])
	if paren := strings.Index(body, "（"); paren >= 0 {
		body = strings.TrimSpace(body[:paren])
	}
	for _, seg := range strings.Split(body, "；") {
		seg = strings.TrimSpace(seg)
		switch {
		case strings.HasPrefix(seg, "已导入模板ID="):
			for _, id := range strings.Split(strings.TrimPrefix(seg, "已导入模板ID="), ",") {
				addTemplate(id)
			}
		case strings.HasPrefix(seg, "已生成PPTX="):
			for _, out := range strings.Split(strings.TrimPrefix(seg, "已生成PPTX="), ",") {
				addOutput(out)
			}
		}
	}
}

// extractImportedPPTTemplateID parses the JSON payload returned by
// toolImportPPTTemplate (where quotes inside "usage" are JSON-escaped) and
// also falls back to plain-text marker scanning.
func extractImportedPPTTemplateID(content string) string {
	trimmed := strings.TrimSpace(content)
	if !strings.Contains(trimmed, "已注册为导入模板") {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var env struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(trimmed), &env); err == nil {
			if id := strings.TrimSpace(env.ID); id != "" {
				return id
			}
		}
	}
	for _, prefix := range []string{`已注册为导入模板 id="`, `已注册为导入模板 id=\"`} {
		if idx := strings.Index(trimmed, prefix); idx >= 0 {
			rest := trimmed[idx+len(prefix):]
			end := strings.IndexByte(rest, '"')
			if end > 0 {
				id := strings.TrimSuffix(strings.TrimSpace(rest[:end]), `\`)
				if id != "" {
					return id
				}
			}
		}
	}
	return ""
}

func injectPPTArtifactAnchorIntoCheckpoint(before, after []interface{}) []interface{} {
	anchor := extractPPTArtifactAnchor(before)
	if anchor == "" || len(after) == 0 {
		return after
	}
	for i, raw := range after {
		msg, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		content, _ := msg["content"].(string)
		if strings.Contains(content, "[已保留PPT产物状态]") {
			if content == anchor {
				return after
			}
			out := append([]interface{}(nil), after...)
			updated := make(map[string]interface{}, len(msg))
			for k, v := range msg {
				updated[k] = v
			}
			updated["content"] = anchor
			out[i] = updated
			return out
		}
	}
	out := make([]interface{}, 0, len(after)+1)
	inserted := false
	for _, raw := range after {
		out = append(out, raw)
		if !inserted {
			if msg, ok := raw.(map[string]interface{}); ok {
				if role, _ := msg["role"].(string); role == "system" {
					out = append(out, map[string]interface{}{
						"role":    "system",
						"content": anchor,
					})
					inserted = true
				}
			}
		}
	}
	if !inserted {
		out = append(out, map[string]interface{}{
			"role":    "system",
			"content": anchor,
		})
	}
	return out
}
