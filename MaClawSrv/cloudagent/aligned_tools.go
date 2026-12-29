package cloudagent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

// alignedToolDefs returns the shared local-aligned tools available to both
// session and coding cloud instances in workspace mode. All filesystem paths
// are strictly resolved inside the instance's workspace jail.
func alignedWorkspaceToolDefs() []map[string]interface{} {
	return []map[string]interface{}{
		fnTool("edit_file", "精确替换工作区文件里的指定文本片段（比 write_file 全量覆写更安全高效）。默认要求 old_string 在文件里唯一匹配；设置 replace_all=true 可替换全部匹配。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":        map[string]interface{}{"type": "string", "description": "相对工作区根目录的文件路径"},
				"old_string":  map[string]interface{}{"type": "string", "description": "要替换的原文本片段（需与文件内容精确匹配）"},
				"new_string":  map[string]interface{}{"type": "string", "description": "替换后的新文本"},
				"replace_all": map[string]interface{}{"type": "boolean", "description": "是否替换所有匹配项，默认 false"},
			},
			"required": []string{"path", "old_string", "new_string"},
		}),
		fnTool("edit_lines", "按 1-indexed 行号范围精确编辑工作区文本文件：op 支持 replace（替换 start_line..end_line）、insert（在 start_line 之后插入，0 表示文件开头）、delete（删除 start_line..end_line）。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path":        map[string]interface{}{"type": "string", "description": "相对工作区根目录的文件路径"},
				"op":          map[string]interface{}{"type": "string", "enum": []string{"replace", "insert", "delete"}, "description": "行编辑操作类型"},
				"start_line":  map[string]interface{}{"type": "integer", "description": "起始行号（1-indexed；insert 允许 0）"},
				"end_line":    map[string]interface{}{"type": "integer", "description": "结束行号（inclusive；replace/delete 必填）"},
				"new_content": map[string]interface{}{"type": "string", "description": "新内容（replace/insert 时使用）"},
			},
			"required": []string{"path", "op", "start_line"},
		}),
		fnTool("list_directory", "列出工作区里一个目录的内容。目录路径相对工作区根目录；省略或填 . 表示根目录。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{"type": "string", "description": "相对工作区根目录的目录路径"},
			},
		}),
		fnTool("grep_search", "在工作区里按正则表达式搜索文件内容（只读）。返回 路径:行号: 行文本。pattern 默认按正则解析，literal=true 时按字面量匹配；path 是相对工作区根目录的文件或目录，省略或填 . 表示根目录；glob 可按文件名过滤（如 *.go）。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"pattern":     map[string]interface{}{"type": "string", "description": "要搜索的正则表达式或字面量"},
				"path":        map[string]interface{}{"type": "string", "description": "相对工作区根目录的文件或目录路径，省略表示根目录"},
				"glob":        map[string]interface{}{"type": "string", "description": "文件名通配符，如 *.go，可选"},
				"literal":     map[string]interface{}{"type": "boolean", "description": "true 表示按字面量匹配，可选"},
				"ignore_case": map[string]interface{}{"type": "boolean", "description": "是否忽略大小写，可选"},
				"max_results": map[string]interface{}{"type": "integer", "description": "最多返回多少条匹配，默认 50，上限 200"},
			},
			"required": []string{"pattern"},
		}),
		fnTool("search_files", "按文件名通配符查找工作区里的文件（只读），返回相对工作区根目录的文件路径。pattern 如 *.go；path 是相对工作区根目录的文件或目录，省略或填 . 表示根目录。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"pattern":     map[string]interface{}{"type": "string", "description": "文件名或相对路径通配符，如 *.go"},
				"path":        map[string]interface{}{"type": "string", "description": "相对工作区根目录的目录路径，省略表示根目录"},
				"max_results": map[string]interface{}{"type": "integer", "description": "最多返回多少个文件，默认 100，上限 500"},
			},
			"required": []string{"pattern"},
		}),
		fnTool("office", "处理工作区里的 Office 与文档文件。action 支持：read_document（读取 PDF/Word/Excel/PPT/EPUB 等）、read_excel、write_excel、read_pptx、write_pptx、write_docx、preview_pptx。写操作使用 data 参数传入结构化内容。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action": map[string]interface{}{
					"type": "string",
					"enum": []string{"read_document", "read_excel", "write_excel", "read_pptx", "write_pptx", "write_docx", "preview_pptx"},
				},
				"file_path": map[string]interface{}{"type": "string", "description": "相对工作区根目录的目标文件路径"},
				"path":      map[string]interface{}{"type": "string", "description": "file_path 的别名"},
				"data":      map[string]interface{}{"type": "object", "description": "写操作的结构化内容：write_docx 为 {title, byline, blocks:[{type,text}], style}；write_excel 为 {sheets:[{name,rows:[[...]]}]}；write_pptx 为 {title, subtitle, theme, slides:[{title,bullets,...}]}"},
				"sheet":     map[string]interface{}{"type": "string", "description": "工作表名（read_excel 可选）"},
				"max_chars": map[string]interface{}{"type": "integer", "description": "最大返回字符数"},
			},
			"required": []string{"action"},
		}),
		renderVisualToolDef(),
		fnTool("current_datetime", "获取当前日期、时间与星期信息。", map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		}),
		fnTool("ask_user", "当确实需要用户做决定、提供缺失参数或确认不可逆操作时，向用户提问并暂停当前回合等待回复。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"question": map[string]interface{}{"type": "string", "description": "要向用户提出的问题"},
				"options": map[string]interface{}{
					"type":        "array",
					"items":       map[string]interface{}{"type": "string"},
					"description": "可选的快捷选项列表",
				},
				"context": map[string]interface{}{"type": "string", "description": "简要背景说明，可选"},
			},
			"required": []string{"question"},
		}),
		fnTool("read_tool_result", "分页读取之前被截断落盘的超长工具输出（使用工具结果末尾 [tool_result_handle] 给出的 id）。", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id":      map[string]interface{}{"type": "string", "description": "[tool_result_handle] 中的 id 标识"},
				"offset":  map[string]interface{}{"type": "integer", "description": "起始字节偏移，默认 0"},
				"limit":   map[string]interface{}{"type": "integer", "description": "本次读取字节长度"},
				"query":   map[string]interface{}{"type": "string", "description": "按关键词检索匹配行，可选"},
				"queries": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "多关键词检索，可选"},
			},
			"required": []string{"id"},
		}),
	}
}

func gitStatusToolDef() map[string]interface{} {
	return fnTool("git_status", "查看当前 Git 工作区状态（当前分支、已暂存、未暂存、未跟踪文件）。只读，不会修改文件。", map[string]interface{}{
		"type":       "object",
		"properties": map[string]interface{}{},
	})
}

// execReadFileWindowed upgrades read_file with optional start_line / lines /
// line_numbers paging while keeping plain {path} calls 100% compatible with
// the historical JSON response shape.
func (rt *Runtime) execReadFileWindowed(inst *instance, root, argsJSON string) (string, bool) {
	var body struct {
		Path        string `json:"path"`
		StartLine   int    `json:"start_line"`
		Lines       int    `json:"lines"`
		LineNumbers bool   `json:"line_numbers"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &body); err != nil {
		return "路径无效", true
	}
	if body.StartLine <= 0 && body.Lines <= 0 && !body.LineNumbers {
		return rt.execReadFile(inst, root, argsJSON)
	}
	raw, err := rt.readWorkspaceFile(inst, root, body.Path)
	if err != nil {
		return err.Error(), true
	}
	var parsed struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return string(raw), false
	}
	allLines := strings.Split(strings.ReplaceAll(parsed.Content, "\r\n", "\n"), "\n")
	total := len(allLines)
	start := body.StartLine
	if start < 1 {
		start = 1
	}
	if start > total {
		return fmt.Sprintf("文件 %s 共 %d 行，start_line=%d 超出范围", body.Path, total, start), true
	}
	count := body.Lines
	if count <= 0 {
		count = 200
	}
	end := start + count - 1
	if end > total {
		end = total
	}
	var b strings.Builder
	fmt.Fprintf(&b, "文件：%s（第 %d-%d 行 / 共 %d 行）\n", body.Path, start, end, total)
	for i := start; i <= end; i++ {
		if body.LineNumbers || body.StartLine > 0 || body.Lines > 0 {
			fmt.Fprintf(&b, "%d: %s\n", i, allLines[i-1])
		} else {
			b.WriteString(allLines[i-1])
			b.WriteByte('\n')
		}
	}
	if end < total {
		fmt.Fprintf(&b, "（后续还有 %d 行，可用 start_line=%d 继续读取）", total-end, end+1)
	}
	return b.String(), false
}

// execEditFile runs surgical substring replacement via corelib/tool.EditTextFileMode
// strictly inside the workspace jail and returns diff statistics matching execWriteFile.
func (rt *Runtime) execEditFile(inst *instance, root, argsJSON string) (string, string, int, int, bool, string, bool) {
	var body struct {
		Path       string `json:"path"`
		OldString  string `json:"old_string"`
		NewString  string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &body); err != nil {
		return "参数无效", "", 0, 0, false, "", false
	}
	path, err := resolveInJail(root, body.Path)
	if err != nil {
		return err.Error(), "", 0, 0, false, "", false
	}
	before, countable := cloudReadTextForDiff(path)
	res, err := tool.EditTextFileMode(path, body.OldString, body.NewString, body.ReplaceAll, true)
	if err != nil {
		return err.Error(), "", 0, 0, false, "", false
	}
	after, afterOK := cloudReadTextForDiff(path)
	added, removed := 0, 0
	hasCounts := countable && afterOK
	if hasCounts {
		added, removed = codingagent.CountTextLineChanges(before, after)
	}
	return fmt.Sprintf("已编辑 %s（替换 %d 处，共 %d 字节）", body.Path, res.Count, res.Size), path, added, removed, hasCounts, before, countable
}

// execEditLines runs 1-indexed line editing via corelib/tool.EditFileByLine
// strictly inside the workspace jail and returns diff statistics.
func (rt *Runtime) execEditLines(inst *instance, root, argsJSON string) (string, string, int, int, bool, string, bool) {
	var body struct {
		Path       string `json:"path"`
		Op         string `json:"op"`
		StartLine  int    `json:"start_line"`
		EndLine    int    `json:"end_line"`
		NewContent string `json:"new_content"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &body); err != nil {
		return "参数无效", "", 0, 0, false, "", false
	}
	path, err := resolveInJail(root, body.Path)
	if err != nil {
		return err.Error(), "", 0, 0, false, "", false
	}
	before, countable := cloudReadTextForDiff(path)
	op := tool.EditLineOperation(strings.ToLower(strings.TrimSpace(body.Op)))
	if body.EndLine == 0 && (op == tool.EditLineReplace || op == tool.EditLineDelete) {
		body.EndLine = body.StartLine
	}
	res, err := tool.EditFileByLine(path, op, body.StartLine, body.EndLine, body.NewContent)
	if err != nil {
		return err.Error(), "", 0, 0, false, "", false
	}
	after, afterOK := cloudReadTextForDiff(path)
	added, removed := 0, 0
	hasCounts := countable && afterOK
	if hasCounts {
		added, removed = codingagent.CountTextLineChanges(before, after)
	}
	return fmt.Sprintf("已按行编辑 %s（操作 %s，影响 %d 行，总计 %d 行）", body.Path, op, res.LinesChanged, res.TotalLines), path, added, removed, hasCounts, before, countable
}

// execOffice executes jailed Office/PDF document actions reusing corelib/agent.
func (h *agentHost) execOffice(argsJSON string) (string, bool) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args == nil {
		return "office 参数无效", true
	}
	action := strings.ToLower(strings.TrimSpace(stringArg(args, "action")))
	if action == "" {
		return "office 缺少 action 参数", true
	}
	if action == "generate_pdf" {
		return h.execGeneratePDF(argsJSON)
	}
	rawPath := stringArg(args, "file_path", "path")
	if rawPath == "" {
		return "office 缺少 file_path 参数", true
	}
	resolved, err := resolveInJail(h.root, rawPath)
	if err != nil {
		return err.Error(), true
	}
	scoped := make(map[string]interface{}, len(args)+2)
	for k, v := range args {
		scoped[k] = v
	}
	scoped["file_path"] = resolved
	scoped["path"] = resolved
	if _, hasData := scoped["data"]; !hasData {
		if synth := synthesizeOfficeWriteData(action, scoped); synth != nil {
			scoped["data"] = synth
		}
	}

	switch action {
	case "read_document", "read_doc", "read_docx", "read_pdf":
		out := agent.ToolReadDocumentWithContext(scoped, h.cfg.EffectiveContextTokens())
		return out, strings.HasPrefix(out, "Error:")
	case "read_excel":
		out := agent.ToolReadExcel(scoped)
		return out, strings.HasPrefix(out, "Error:")
	case "write_excel":
		if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
			return err.Error(), true
		}
		_, existed := os.Stat(resolved)
		out, werr := agent.WriteExcelDetailed(scoped)
		if werr != nil {
			return out, true
		}
		h.recordProducedWorkspaceFile(resolved, os.IsNotExist(existed))
		return out, false
	case "read_pptx":
		out := agent.ToolReadPPTX(scoped)
		return out, strings.HasPrefix(out, "Error:")
	case "write_pptx", "generate_pptx":
		if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
			return err.Error(), true
		}
		_, existed := os.Stat(resolved)
		out, werr := agent.WritePPTXDetailed(scoped)
		if werr != nil {
			return out, true
		}
		h.recordProducedWorkspaceFile(resolved, os.IsNotExist(existed))
		return out, false
	case "write_docx":
		if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
			return err.Error(), true
		}
		_, existed := os.Stat(resolved)
		out, werr := agent.WriteDocxDetailed(scoped)
		if werr != nil {
			return out, true
		}
		h.recordProducedWorkspaceFile(resolved, os.IsNotExist(existed))
		return out, false
	case "preview_pptx":
		out := agent.ToolPreviewPPTX(scoped)
		return out, strings.HasPrefix(out, "Error:")
	default:
		return "不支持的 office action: " + action, true
	}
}

func synthesizeOfficeWriteData(action string, args map[string]interface{}) map[string]interface{} {
	switch action {
	case "write_docx":
		title := stringArg(args, "title")
		content := stringArg(args, "content")
		blocks, _ := args["blocks"].([]interface{})
		if len(blocks) == 0 && content != "" {
			for _, para := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
				if trimmed := strings.TrimSpace(para); trimmed != "" {
					blocks = append(blocks, map[string]interface{}{"type": "para", "text": trimmed})
				}
			}
		}
		if title == "" && len(blocks) == 0 {
			return nil
		}
		return map[string]interface{}{"title": title, "blocks": blocks}
	case "write_excel":
		if sheets, ok := args["sheets"]; ok && sheets != nil {
			return map[string]interface{}{"sheets": sheets}
		}
	case "write_pptx", "generate_pptx":
		if slides, ok := args["slides"]; ok && slides != nil {
			out := map[string]interface{}{"slides": slides}
			if title := stringArg(args, "title"); title != "" {
				out["title"] = title
			}
			if sub := stringArg(args, "subtitle"); sub != "" {
				out["subtitle"] = sub
			}
			return out
		}
	}
	return nil
}

func (h *agentHost) recordProducedWorkspaceFile(absPath string, created bool) {
	if h == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	h.writeCount++
	h.noteFile(absPath, created)
	shown := absPath
	if rel := canonicalArtifactRel(h.root, absPath); rel != "" {
		shown = rel
	}
	h.lastWrite = hostWriteEvent{
		path:     shown,
		abs:      absPath,
		created:  created,
		revision: cloudWriteByteRevision(absPath, false),
	}
}

func execCurrentDatetime() (string, bool) {
	now := time.Now()
	weekdays := [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	return fmt.Sprintf("%s (%s, UTC%s)", now.Format("2006-01-02 15:04:05"), weekdays[now.Weekday()], now.Format("-07:00")), false
}

func execAskUser(argsJSON string) (string, bool) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args == nil {
		return "ask_user 参数无效", true
	}
	out := agent.ToolAskUser(args)
	return out, strings.HasPrefix(out, "Error:")
}

func (h *agentHost) toolResultStoreRoot() string {
	if h == nil || h.inst == nil || strings.TrimSpace(h.inst.dir) == "" {
		return ""
	}
	return filepath.Join(h.inst.dir, "tool-results")
}

func (h *agentHost) toolResultSessionKey() string {
	if h == nil || h.inst == nil {
		return ""
	}
	return "cloud-agent:" + strings.TrimSpace(h.inst.meta.ID) + ":" + strings.TrimSpace(h.task)
}

// ProjectToolResult implements agent.ToolResultProjector so oversized cloud
// tool outputs spill into an instance-private directory (never shared across
// tenants and outside the workspace git tree) with a [tool_result_handle] id.
func (h *agentHost) ProjectToolResult(name string, result agent.ToolExecutionResult) string {
	raw := result.Result
	if raw == "" {
		return ""
	}
	root := h.toolResultStoreRoot()
	if root == "" {
		return agent.TruncateToolResultForTool(name, raw)
	}
	limit := 8192
	switch strings.TrimSpace(name) {
	case "read_tool_result":
		limit = agent.ToolResultReadMaxToolResult
	case "read_file", "office", "web_fetch":
		limit = 16384
	}
	includeFooter := !h.routed.active
	proj, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:            name,
		SessionKey:          h.toolResultSessionKey(),
		Content:             raw,
		Limit:               limit,
		Root:                root,
		IncludeHandleFooter: &includeFooter,
	})
	if err != nil && proj.Preview == "" {
		return toolresult.StructuredPreview(name, raw, limit)
	}
	return proj.Preview
}

// execReadToolResult strictly confines read_tool_result to this instance's
// private tool-results directory and task session key, refusing raw host paths.
func (h *agentHost) execReadToolResult(argsJSON string) (string, bool) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args == nil {
		return "read_tool_result 参数无效", true
	}
	root := h.toolResultStoreRoot()
	if root == "" {
		return "read_tool_result 暂不可用", true
	}
	id := toolresult.ParseArgsString(args, "id")
	if id == "" {
		id = toolresult.ParseArgsString(args, "handle_id")
	}
	if id == "" {
		id = toolresult.ParseArgsString(args, "handle")
	}
	if id == "" {
		return "error: read_tool_result requires id (from [tool_result_handle])", true
	}
	if toolresult.InvalidArgsInt(args, "offset") {
		return "error: offset must be an integer byte index", true
	}
	offset := toolresult.ParseArgsInt(args, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	limit := toolresult.ModelReadLimit(toolresult.ParseArgsInt(args, "limit", 0))
	res, err := toolresult.Read(toolresult.ReadOptions{
		ID:         id,
		SessionKey: h.toolResultSessionKey(),
		Root:       root,
		Offset:     offset,
		Limit:      limit,
		Query:      toolresult.ParseArgsString(args, "query"),
		Queries:    toolresult.ParseArgsStringSlice(args, "queries"),
	})
	if err != nil {
		return fmt.Sprintf("error: %v", err), true
	}
	return toolresult.FormatReadResult(res), false
}

// execGitStatus runs a read-only `git status --short --branch` inside root.
func (rt *Runtime) execGitStatus(ctx context.Context, root string) (string, bool) {
	probe := runCloudGitCapture(ctx, root, cloudGitProbeCaptureLimit, "-c", noHooks, "rev-parse", "--is-inside-work-tree")
	if probe.err != nil || strings.TrimSpace(probe.stdout) != "true" {
		return "当前工作区尚未初始化或连接 Git 仓库。", false
	}
	res := runCloudGitCapture(ctx, root, cloudGitDiffCaptureLimit, "-c", noHooks, "status", "--short", "--branch")
	if res.err != nil {
		return "git status 失败：" + cloudGitFailureDetail(res.stderr, res.err), true
	}
	out := strings.TrimSpace(res.stdout)
	if out == "" {
		return "工作区干净，没有未提交改动。", false
	}
	return out, false
}

// askUserTerminal builds a GUI-compatible terminal payload carrying question
// and optional choice buttons for ask_user pauses (aligned with local GUI).
func askUserTerminal(req *agent.AskUserRequest, bodyText, taskID string) map[string]any {
	terminal := map[string]any{
		"text": bodyText,
	}
	if req == nil {
		return terminal
	}
	q := strings.TrimSpace(req.Question)
	if q != "" {
		terminal["ask_user_question"] = q
	}
	if len(req.Options) > 0 {
		if raw, err := json.Marshal(req.Options); err == nil {
			terminal["ask_user_options_json"] = string(raw)
		}
		actions := make([]map[string]any, 0, len(req.Options))
		for _, opt := range req.Options {
			opt = strings.TrimSpace(opt)
			if opt == "" {
				continue
			}
			actions = append(actions, map[string]any{
				"label":   opt,
				"command": opt,
			})
		}
		if len(actions) > 0 {
			terminal["actions"] = actions
			terminal["confirmation"] = map[string]any{
				"id": "ask-user;" + strings.TrimSpace(taskID),
			}
		}
	}
	return terminal
}
