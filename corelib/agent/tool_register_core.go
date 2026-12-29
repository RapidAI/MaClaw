package agent

// tool_register_core.go registers all platform-agnostic tools into a
// CoreToolRegistry. Each tool's definition and handler are bound together
// in a single registration call, so there are no separate lists to keep in sync.
//
// Dependencies (memory store, SSH handler, task store, etc.) are passed
// via CoreToolDeps. Nil deps gracefully disable the corresponding tools.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/audioconv"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/goal"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/task"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

// CoreToolDeps holds the dependencies needed by core tool handlers.
// All fields are optional. Nil fields cause the corresponding tools
// to return a friendly "not initialized" style message.
type CoreToolDeps struct {
	MemoryStore *memory.Store
	TaskStore   *task.Store
	GoalStore   *goal.Store

	// SecurityGuard can reject a tool call before the handler runs.
	// Hosts use this to apply centrally managed security policy.
	SecurityGuard func(name string, args map[string]interface{}) (bool, string)

	// SSHHandler is injected by the host to avoid import cycles.
	// The host can wrap its own SSH implementation and expose it here.
	SSHHandler ToolHandler

	// WebSearchHandler handles web_search. Injected by host.
	WebSearchHandler ToolHandler
	// WebSearchHandlerCtx handles web_search with cancellation. Injected by host.
	WebSearchHandlerCtx ToolHandlerCtx

	// WebFetchHandler handles web_fetch. Injected by host.
	WebFetchHandler ToolHandler
	// WebFetchHandlerCtx handles web_fetch with cancellation. Injected by host.
	WebFetchHandlerCtx ToolHandlerCtx

	// OnBashProgress is called periodically during long-running bash commands.
	OnBashProgress func(msg string)

	// LoopIDFunc returns the current agent loop ID for scroll session scoping.
	// Called each time the memory tool handles a recall with session=true.
	// Nil means no loop ID is available (scroll sessions disabled).
	LoopIDFunc func() string

	// ExtraHandlers maps tool names to host-provided handlers.
	// This is the extension point for tools that need platform-specific
	// implementations (e.g. manage_skill, screenshot) without changing
	// this struct every time a new tool is added.
	//
	// RegisterCoreTools checks this map when registering tools that
	// require host injection. If a handler is found, the tool is
	// registered with that handler. If not, a "not initialized" stub
	// is used, and the tool still appears in BuildDefinitions() so the
	// LLM knows it exists but gets a helpful error if it tries to call it.
	ExtraHandlers map[string]ToolHandler

	// ExtraHandlersCtx is the context-aware counterpart of ExtraHandlers.
	// When both are set for a name, ExtraHandlersCtx wins so request-scoped
	// approval and cancellation reach the handler.
	ExtraHandlersCtx map[string]ToolHandlerCtx
}

var defaultCoreTools struct {
	once sync.Once
	reg  *CoreToolRegistry
}

func defaultCoreToolRegistry() *CoreToolRegistry {
	defaultCoreTools.once.Do(func() {
		defaultCoreTools.reg = NewCoreToolRegistry()
		RegisterCoreTools(defaultCoreTools.reg, CoreToolDeps{})
	})
	return defaultCoreTools.reg
}

// LookupCoreTool returns the compiled-in schema for a RegisterCoreTools name.
// Hosts overlay Enabled/description; they must not copy a second property table.
func LookupCoreTool(name string) (ToolEntry, bool) {
	return defaultCoreToolRegistry().Lookup(name)
}

// CoreToolJSONSchema returns the OpenAI parameters object for a core tool.
func CoreToolJSONSchema(name string) (map[string]interface{}, bool) {
	entry, ok := LookupCoreTool(name)
	if !ok || strings.TrimSpace(entry.Name) == "" {
		return nil, false
	}
	params := map[string]interface{}{"type": "object"}
	if entry.Properties != nil {
		params["properties"] = entry.Properties
	} else {
		params["properties"] = map[string]interface{}{}
	}
	if len(entry.Required) > 0 {
		params["required"] = append([]string(nil), entry.Required...)
	}
	return params, true
}

// OverlayCoreToolSchema clones the RegisterCoreTools property table and
// overlays host-only extra properties. Hosts must not copy a second table.
func OverlayCoreToolSchema(name string, extraProps map[string]interface{}) (properties map[string]interface{}, required []string, ok bool) {
	entry, found := LookupCoreTool(name)
	if !found || strings.TrimSpace(entry.Name) == "" {
		return extraProps, nil, false
	}
	props := CloneToolDefinitionMap(entry.Properties)
	if props == nil {
		props = map[string]interface{}{}
	}
	for key, value := range extraProps {
		props[key] = value
	}
	if len(entry.Required) > 0 {
		required = append([]string(nil), entry.Required...)
	}
	return props, required, true
}

func desktopMemoryToolEntry(spec memory.DesktopTool) ToolEntry {
	name := spec.Name
	return ToolEntry{
		Name:        name,
		Description: spec.Description,
		Properties:  spec.Properties,
		Required:    spec.Required,
		Handler: func(args map[string]interface{}) string {
			return memory.DesktopBook("desktop-user").Call(name, args)
		},
	}
}

// RegisterCoreTools registers all platform-agnostic tools into the registry.
// This is the single source of truth for tool definitions and handlers.
// Every built-in name is a host-controlled constant in the toolid charset, so
// each entry automatically carries the canonical ID "core:<name>" (derived by
// CoreToolRegistry.Register; no per-entry ID field needed here).
func RegisterCoreTools(r *CoreToolRegistry, deps CoreToolDeps) {
	r.Register(ToolEntry{
		Name:        "bash",
		Description: "Run a shell command. Use the built-in ssh tool instead of invoking ssh/scp/rsync through bash.",
		Properties: map[string]interface{}{
			"command":        map[string]interface{}{"type": "string", "description": "Shell command to execute"},
			"working_dir":    map[string]string{"type": "string", "description": "Working directory (optional)"},
			"timeout":        map[string]interface{}{"type": "integer", "description": "Timeout seconds, default 600, range 240-600", "minimum": 240, "maximum": 600},
			"expect_nonzero": map[string]interface{}{"type": "boolean", "description": "Set true for intentional negative/error-path tests where a non-zero exit code means pass"},
		},
		Required: []string{"command"},
		HandlerCtx: guardedHandlerCtx(deps, "bash", func(ctx context.Context, args map[string]interface{}) string {
			return ToolBashWithContext(ctx, args, deps.OnBashProgress)
		}),
	})

	r.Register(ToolEntry{
		Name:        "read_file",
		Description: "Read file content. Small files returned in full; large files return a structure outline + preview. Use start_line to read specific sections.",
		Properties: map[string]interface{}{
			"path":         map[string]string{"type": "string", "description": "File path"},
			"lines":        map[string]string{"type": "integer", "description": "Max lines to read (optional, default 200). Specifying this bypasses adaptive mode."},
			"start_line":   map[string]string{"type": "integer", "description": "Starting line number, 1-based (optional). Specifying this bypasses adaptive mode."},
			"offset":       map[string]string{"type": "integer", "description": "Read the last N lines from the end (like tail -n). Mutually exclusive with start_line/lines."},
			"line_numbers": map[string]string{"type": "boolean", "description": "Prefix returned lines with 1-based line numbers"},
		},
		Required: []string{"path"},
		Handler:  func(args map[string]interface{}) string { return ToolReadFile(args) },
	})

	r.Register(ToolEntry{
		Name: "read_tool_result",
		Description: fmt.Sprintf(
			"Re-read one page of a spilled tool_result handle by id from a prior [tool_result_handle] footer. "+
				"Omit limit: one call returns a full page (default %d bytes). "+
				"Use query for a keyword/path/error to return bounded matching excerpts instead of paging the full result. limit is a byte cap, not a count of items. "+
				"When the result says truncated: true, call again with offset set to next_offset and keep the query when that result names one. Do not repeat the same id, query, and offset. A spilled web_fetch page only holds the first fetched window of the page; when its footer says has_more: true, read the rest with web_fetch itself (same url, offset=<footer next_offset>).",
			toolresult.DefaultReadLimit,
		),
		Properties: map[string]interface{}{
			"id":      map[string]string{"type": "string", "description": "Handle id from [tool_result_handle]"},
			"query":   map[string]string{"type": "string", "description": "Optional literal keyword, path, function name, or error text. Falls back to chunked BM25/trigram ranking for large handles when no exact match is found."},
			"queries": map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Optional list of queries (max 8) searched together in one call and merged by relevance."},
			"offset":  map[string]string{"type": "integer", "description": "0-based byte offset. Omit on the first read. Set this to next_offset only when the previous read says truncated: true."},
			"limit":   map[string]string{"type": "integer", "description": fmt.Sprintf("Maximum bytes in one page. Omit this field. The default page is %d bytes; a smaller value is raised to that page. Maximum %d. This is not a count of results.", toolresult.DefaultReadLimit, toolresult.MaxReadLimit)},
		},
		// id is enforced in the handler; legacy internal callers may still pass path.
		Handler: func(args map[string]interface{}) string { return ToolReadToolResult(args) },
	})

	r.Register(ToolEntry{
		Name:        "FileRead",
		Description: "按行读取 UTF-8 文本文件。适合在 ripgrep/Glob 找到文件或行号后精确查看代码片段；用 start_line+end_line 读取闭区间，或 start_line+lines 读取指定行数。返回内容默认带行号，便于后续 edit_file 精准修改。",
		Properties: map[string]interface{}{
			"path":              map[string]string{"type": "string", "description": "要读取的文件路径。可用绝对路径，或相对当前项目目录的路径。"},
			"start_line":        map[string]string{"type": "integer", "description": "起始行号，1-based，默认 1。例如从第 120 行开始读就传 120。"},
			"end_line":          map[string]string{"type": "integer", "description": "结束行号，1-based 且包含该行。提供 end_line 时优先使用 start_line..end_line。"},
			"lines":             map[string]string{"type": "integer", "description": "未提供 end_line 时读取的行数，默认 200，最大 1000。例如 start_line=50, lines=80 表示读 50-129 行。"},
			"show_line_numbers": map[string]string{"type": "boolean", "description": "是否在每行前显示行号，默认 true。修改代码前建议保持 true。"},
		},
		Required: []string{"path"},
		Handler:  func(args map[string]interface{}) string { return ToolFileRead(args) },
	})

	r.Register(ToolEntry{
		Name:        "ripgrep",
		Description: "在项目文件中递归搜索文本/正则表达式，返回 file:line:content。适合查找函数、变量、配置项、错误信息或 TODO。先用 ripgrep 定位候选行，再用 FileRead 查看上下文；需要限制文件类型时传 glob，如 **/*.go。",
		Properties: map[string]interface{}{
			"pattern":        map[string]string{"type": "string", "description": "要搜索的正则表达式。普通字符串也可直接填写；默认不区分大小写。"},
			"path":           map[string]string{"type": "string", "description": "搜索范围：目录或单个文件。为空时使用当前项目目录。"},
			"glob":           map[string]string{"type": "string", "description": "可选文件过滤 glob，例如 **/*.go、**/*.tsx、config/*.yaml。"},
			"exclude":        map[string]string{"type": "string", "description": "Optional exclude glob, supports comma/space separated patterns such as vendor/**,dist/**,**/*_generated.go."},
			"exclude_glob":   map[string]string{"type": "string", "description": "Backward-compatible alias for exclude."},
			"no_ignore":      map[string]string{"type": "boolean", "description": "When true, do not apply supported root .gitignore ignore rules."},
			"include_hidden": map[string]string{"type": "boolean", "description": "When true, include hidden dotfiles and dot-directories such as .github or .env. .git internals and large generated dependency dirs are still skipped."},
			"type":           map[string]string{"type": "string", "description": "Optional file type filter such as go, ts, js, py, rust, md, json, yaml, or an extension like .vue."},
			"case_sensitive": map[string]string{"type": "boolean", "description": "是否区分大小写，默认 false。查 Go 导出符号、精确常量名时可设 true。"},
			"fixed_string":   map[string]string{"type": "boolean", "description": "Treat pattern as literal text instead of a regular expression."},
			"whole_word":     map[string]string{"type": "boolean", "description": "Match only whole words/identifiers."},
			"line_regexp":    map[string]string{"type": "boolean", "description": "Require the pattern to match the entire line."},
			"max_results":    map[string]string{"type": "integer", "description": "最多返回匹配数，默认 100，最大 1000。结果太多时缩小 path/glob 或加更具体 pattern。"},
			"output_mode":    map[string]string{"type": "string", "description": "Output mode: content (default), files_with_matches, or count."},
			"context":        map[string]string{"type": "integer", "description": "Lines of context before and after each match when output_mode=content."},
			"before_context": map[string]string{"type": "integer", "description": "Lines before each match when output_mode=content."},
			"after_context":  map[string]string{"type": "integer", "description": "Lines after each match when output_mode=content."},
			"offset":         map[string]string{"type": "integer", "description": "Skip the first N output rows before applying max_results."},
			"stats":          map[string]string{"type": "boolean", "description": "When true, append local search/index statistics to the result."},
		},
		Required: []string{"pattern"},
		HandlerCtx: func(ctx context.Context, args map[string]interface{}) string {
			return ToolRipgrepDetailedCtx(ctx, args).Text
		},
	})

	r.Register(ToolEntry{
		Name:        "Glob",
		Description: "按 glob 通配符查找文件路径，支持 ** 递归。适合先发现项目里有哪些相关文件，如 **/*.go、**/package.json、cmd/**/main.go；找到文件后用 FileRead/read_file 查看内容，用 ripgrep 搜索文件内文本。",
		Properties: map[string]interface{}{
			"pattern":        map[string]string{"type": "string", "description": "文件匹配模式。常用：**/*.go 递归找 Go 文件；**/main.go 找所有 main.go；*.md 按文件名匹配各层 Markdown。"},
			"path":           map[string]string{"type": "string", "description": "基准目录，默认当前项目目录。pattern 相对该目录匹配。"},
			"exclude":        map[string]string{"type": "string", "description": "Optional exclude glob, supports comma/space separated patterns such as vendor/**,dist/**,**/*_generated.go."},
			"exclude_glob":   map[string]string{"type": "string", "description": "Backward-compatible alias for exclude."},
			"no_ignore":      map[string]string{"type": "boolean", "description": "When true, do not apply supported root .gitignore ignore rules."},
			"include_hidden": map[string]string{"type": "boolean", "description": "When true, include hidden dotfiles and dot-directories such as .github or .env. .git internals and large generated dependency dirs are still skipped."},
			"type":           map[string]string{"type": "string", "description": "Optional file type filter such as go, ts, js, py, rust, md, json, yaml, or an extension like .vue."},
			"max_results":    map[string]string{"type": "integer", "description": "最多返回路径数，默认 200，最大 2000。结果太多时收窄 path 或 pattern。"},
			"include_dirs":   map[string]string{"type": "boolean", "description": "是否返回目录，默认 false。只有需要找目录结构时设 true。"},
			"glob_pattern":   map[string]string{"type": "string", "description": "pattern 的别名"},
		},
		Required: []string{"pattern"},
		HandlerCtx: func(ctx context.Context, args map[string]interface{}) string {
			return ToolGlobDetailedCtx(ctx, args).Text
		},
	})

	r.Register(ToolEntry{
		Name:        "write_file",
		Description: "Write a UTF-8 text file. No content length limit; system handles large content automatically. For very large files (>6000 chars), consider splitting into overwrite + append chunks to avoid model output truncation.",
		Properties: map[string]interface{}{
			"path":     map[string]string{"type": "string", "description": "File path"},
			"content":  map[string]interface{}{"type": "string", "description": "File content. No length limit; you can write complete scripts or documents in a single call."},
			"mode":     map[string]string{"type": "string", "description": "Write mode: overwrite or append"},
			"phase_id": map[string]string{"type": "string", "description": workflowDocSchemaPhaseIDDescription()},
			"doc_type": map[string]string{"type": "string", "description": workflowDocSchemaDocTypeDescription()},
		},
		Required: []string{"path", "content"},
		Handler:  func(args map[string]interface{}) string { return ToolWriteFile(args) },
	})

	r.Register(ToolEntry{
		Name:        "edit_file",
		Description: "Edit a file by replacing old_string with new_string. old_string and new_string have no length limit; pass the complete replacement in one call.",
		Properties: map[string]interface{}{
			"path":           map[string]string{"type": "string", "description": "File path"},
			"old_string":     map[string]interface{}{"type": "string", "description": "Text to search for. No length limit."},
			"new_string":     map[string]interface{}{"type": "string", "description": "Replacement text. No length limit."},
			"replace_all":    map[string]string{"type": "boolean", "description": "Whether to replace all matches, default false"},
			"require_unique": map[string]string{"type": "boolean", "description": "When true and replace_all is false, fail if old_string matches more than once instead of editing the first match"},
		},
		Required: []string{"path", "old_string", "new_string"},
		Handler:  func(args map[string]interface{}) string { return ToolEditFile(args) },
	})

	r.Register(ToolEntry{
		Name:        "edit_lines",
		Description: "Edit a file by line number (replace, insert, or delete). Prefer this over edit_file when you already have line numbers from read_file.",
		Properties: map[string]interface{}{
			"path":       map[string]string{"type": "string", "description": "File path"},
			"operation":  map[string]string{"type": "string", "description": "replace, insert, or delete"},
			"start_line": map[string]string{"type": "integer", "description": "1-based start line. insert uses 0 to insert at the beginning"},
			"end_line":   map[string]string{"type": "integer", "description": "Inclusive end line (required for replace/delete)"},
			"content":    map[string]interface{}{"type": "string", "description": "New text for replace/insert; ignored for delete"},
		},
		Required: []string{"path", "operation", "start_line"},
		Handler:  extraHandler(deps, "edit_lines", "Line editor is not initialized."),
	})

	r.Register(ToolEntry{
		Name:        "list_directory",
		Description: "List directory contents.",
		Properties: map[string]interface{}{
			"path": map[string]string{"type": "string", "description": "Directory path"},
		},
		Required: []string{"path"},
		Handler:  func(args map[string]interface{}) string { return ToolListDirectory(args) },
	})

	r.Register(ToolEntry{
		Name:        "send_file",
		Description: "Read a local file and show it in the current chat (desktop). Does not forward to IM unless destination/forward_to_im is set. For a named group or user, first resolve it with im_message(action=list_targets), then pass channel plus exactly one of group_id or user_id; an exact target is never broadcast or rerouted.",
		Properties: map[string]interface{}{
			"path":          map[string]string{"type": "string", "description": "File path"},
			"file_name":     map[string]string{"type": "string", "description": "Display file name (optional)"},
			"destination":   map[string]string{"type": "string", "description": "chat/desktop or im/wechat/feishu/qq/dingtalk"},
			"forward_to_im": map[string]string{"type": "boolean", "description": "Whether to forward through IM"},
			"channel":       map[string]string{"type": "string", "description": "Exact IM channel (for example weixin, feishu, qq, telegram, lansenger)"},
			"group_id":      map[string]string{"type": "string", "description": "Exact destination group/conversation ID"},
			"group_name":    map[string]string{"type": "string", "description": "Destination group name; resolve with im_message action=list_targets when ambiguous"},
			"user_id":       map[string]string{"type": "string", "description": "Exact private recipient ID or self"},
			"message":       map[string]string{"type": "string", "description": "Optional file caption/message"},
			"caption":       map[string]string{"type": "string", "description": "Alias for message"},
			"phase_id":      map[string]string{"type": "string", "description": workflowDocSchemaPhaseIDDescription()},
			"doc_type":      map[string]string{"type": "string", "description": workflowDocSchemaDocTypeDescription()},
		},
		Required: []string{"path"},
		Handler:  guardedHandler(deps, "send_file", func(args map[string]interface{}) string { return ToolSendFile(args) }),
	})

	r.Register(ToolEntry{
		Name:        "send_to_im",
		Description: "Send a local file to IM. With no exact target it uses the user's bound/active IM route. For a named group or user, first resolve it with im_message(action=list_targets), then pass channel plus exactly one of group_id or user_id; exact-target failure must be reported and never falls back to broadcast.",
		Properties: map[string]interface{}{
			"path":        map[string]string{"type": "string", "description": "File path"},
			"file_name":   map[string]string{"type": "string", "description": "Display file name (optional)"},
			"destination": map[string]string{"type": "string", "description": "Optional: wechat/feishu/qq/dingtalk/im (default im)"},
			"channel":     map[string]string{"type": "string", "description": "Exact IM channel (weixin, feishu, qq, telegram, lansenger)"},
			"group_id":    map[string]string{"type": "string", "description": "Exact destination group/conversation ID"},
			"group_name":  map[string]string{"type": "string", "description": "Destination group name; use im_message action=list_targets first when needed"},
			"user_id":     map[string]string{"type": "string", "description": "Exact private recipient ID or self"},
			"message":     map[string]string{"type": "string", "description": "Optional file caption/message"},
			"caption":     map[string]string{"type": "string", "description": "Alias for message"},
			"phase_id":    map[string]string{"type": "string", "description": workflowDocSchemaPhaseIDDescription()},
			"doc_type":    map[string]string{"type": "string", "description": workflowDocSchemaDocTypeDescription()},
		},
		Required: []string{"path"},
		Handler:  guardedHandler(deps, "send_to_im", func(args map[string]interface{}) string { return ToolSendToIM(args) }),
	})

	r.Register(ToolEntry{
		Name:        "open",
		Description: "Open a file or URL with the system default application.",
		Properties: map[string]interface{}{
			"target": map[string]string{"type": "string", "description": "File path or URL"},
		},
		Required: []string{"target"},
		Handler:  guardedHandler(deps, "open", func(args map[string]interface{}) string { return ToolOpen(args) }),
	})

	memoryTool := memory.ToolDefinitionSchema()
	r.Register(ToolEntry{
		Name:        "memory",
		Description: memoryTool.Description,
		Properties:  memoryTool.Properties,
		Required:    memoryTool.Required,
		Handler:     func(args map[string]interface{}) string { return ToolMemory(deps.MemoryStore, args, deps.LoopIDFunc) },
	})
	for _, spec := range memory.DesktopMemoryTools() {
		r.Register(desktopMemoryToolEntry(spec))
	}

	r.Register(ToolEntry{
		Name:        "ssh",
		Description: "Manage SSH connections and remote operations such as connect, exec, background exec, upload, download, list, and close. connect accepts an OpenSSH config alias such as gpu84 and applies that alias's IdentityFile and ProxyJump.",
		Properties: map[string]interface{}{
			"action":          map[string]string{"type": "string", "description": "Action such as connect, exec, exec_background, check_task, wait_task, list_tasks, kill_task, sudo_prepare, upload, download, list, close"},
			"timeout":         map[string]string{"type": "integer", "description": "wait_task timeout seconds"},
			"host":            map[string]string{"type": "string", "description": "Remote host, IP, or an OpenSSH config alias such as gpu84. An alias uses ~/.ssh/config, including its IdentityFile and ProxyJump."},
			"user":            map[string]string{"type": "string", "description": "Login username. Omit it when host is an OpenSSH config alias that already sets User."},
			"port":            map[string]string{"type": "integer", "description": "SSH port, default 22"},
			"auth_method":     map[string]string{"type": "string", "description": "Authentication method: password, key, or agent"},
			"key_path":        map[string]string{"type": "string", "description": "Private key path"},
			"password":        map[string]string{"type": "string", "description": "SSH password"},
			"label":           map[string]string{"type": "string", "description": "Optional host label"},
			"force_new":       map[string]string{"type": "boolean", "description": "connect only: skip the reused session and open a fresh one; use when the existing session for this host is unresponsive"},
			"initial_command": map[string]string{"type": "string", "description": "Optional first command typed into the interactive shell after connect; the session remains usable for exec afterwards"},
			"session_id":      map[string]string{"type": "string", "description": "SSH session ID"},
			"command":         map[string]string{"type": "string", "description": "Remote command"},
			"wait_seconds":    map[string]string{"type": "integer", "description": "Wait time for output, default 5"},
			"task_id":         map[string]string{"type": "string", "description": "Background task ID for check_task, wait_task, kill_task"},
			"tail_lines":      map[string]string{"type": "integer", "description": "Tail lines for task output"},
			"local_path":      map[string]string{"type": "string", "description": "Local file path"},
			"remote_path":     map[string]string{"type": "string", "description": "Remote file path"},
		},
		Required: []string{"action"},
		Handler: guardedHandler(deps, "ssh", func() ToolHandler {
			if deps.SSHHandler != nil {
				return deps.SSHHandler
			}
			return func(args map[string]interface{}) string {
				return "SSH handler is not initialized. Please configure SSH support first."
			}
		}()),
	})

	r.Register(ToolEntry{
		Name: "ask_user",
		Description: "Ask the user a structured follow-up question and wait for an answer. " +
			"Before calling ask_user, check the full conversation history and prior instructions: if the user's goal, expectation, or preference can be reasonably inferred, choose the best option and proceed automatically instead of interrupting them. " +
			"Only call ask_user when (1) security, privacy, payments, credentials, destructive changes, or irreversible external actions (publishing, pushing, or sending externally without prior approval) are involved, or (2) a genuine strategic/direction choice cannot be inferred from context. " +
			"When the question has a finite set of answers, always pass options (2-4 concrete choices): " +
			"the app renders them as buttons and the person's click becomes the reply. " +
			"Use input_type=text only when the answer is genuinely open (a name, a code, a path, a secret). " +
			"When continuing without a reply is safe and reversible, pass default_option (one of options) and optionally default_after_seconds: the bot continues with that choice if the person does not answer in time. " +
			"Never pass default_option for payment, login or secrets, takeover, deletion, publishing or any other irreversible step.",
		Properties: map[string]interface{}{
			"question":              map[string]string{"type": "string", "description": "Question to ask"},
			"options":               map[string]interface{}{"type": "array", "description": "Concrete choices for the question. Required when the answer set is finite: the app shows them as buttons, so the person answers by clicking instead of typing.", "items": map[string]string{"type": "string"}},
			"context":               map[string]string{"type": "string", "description": "Optional background context"},
			"input_type":            map[string]string{"type": "string", "description": "Input type: text (open answer), choice (single), multi_choice (several), confirm (确认/拒绝), secret, or secret_fill"},
			"allow_multiple":        map[string]interface{}{"type": "boolean", "description": "When true with options, use multi_choice so the person can pick several. Prefer this over listing every combination."},
			"secret_name":           map[string]string{"type": "string", "description": "Environment-style name such as SITE_PASSWORD. Never put the secret value here."},
			"default_option":        map[string]string{"type": "string", "description": "Optional. One of options: the safe, reversible choice to continue with if the person does not answer in time. Omit when a reply is required."},
			"default_after_seconds": map[string]string{"type": "integer", "description": "Optional seconds to wait before applying default_option (60 to 86400; the host default applies when omitted)."},
			"requirement":           map[string]string{"type": "string", "description": "Optional. required (default) waits for the person's reply; defaultable continues with default_option after the grace window; optional is an informational notice only — the bot continues working and does not wait, and the person can still correct it later. Never use optional for payment, login or secrets, takeover, deletion, publishing or anything unsafe."},
		},
		Required: []string{"question"},
		Handler:  func(args map[string]interface{}) string { return ToolAskUser(args) },
	})

	r.Register(ToolEntry{
		Name: "record_audio",
		Description: "Desktop only: open an interactive long-form audio recording session (waveform + pause/stop) and wait until the user stops. " +
			"Not available on IM channels — if the user asks to record a meeting on IM, tell them to use the desktop app; do not improvise with short voice notes. " +
			"When the user's current message already asks to start meeting/long-form recording, call this immediately — do not re-confirm and do not search disks for existing audio. " +
			"After the user stops successfully, the host injects localized choice buttons (minutes / transcribe only / keep audio only) — do not re-ask with plain numbered text. " +
			"When the user selects minutes: produce BOTH markdown (write_file .md) and PDF (generate_pdf) minutes with the same body; minutes MUST include a full-transcript section with the complete ASR text of the original audio; deliver MP3 archive (prefer pre-built mp3_path from the completion report, else bash+ffmpeg), and send_file mp3+md (PDF may auto-deliver). " +
			"Long transcripts: asr may return [ASR long transcript] with transcript_file — map-reduce for summary/decisions; assemble the full-transcript section from the file on disk without retyping; never paste the entire transcript into chat. " +
			"When the user selects transcribe-only: still produce BOTH markdown and PDF of the full ASR transcript (title/meta + transcript body only — not meeting minutes); short audio also needs md+pdf on disk; long transcripts assemble from transcript_file; deliver MP3 archive (prefer mp3_path) and send_file md+mp3 (ensure PDF is delivered). " +
			"For keep-only: deliver MP3 archive (prefer mp3_path). Match user-facing document language to the UI language when provided.",
		Properties: map[string]interface{}{
			"title":   map[string]string{"type": "string", "description": "Short label for the recording session (e.g. meeting name)"},
			"purpose": map[string]string{"type": "string", "description": "Optional purpose shown in the recording UI"},
			"hint":    map[string]string{"type": "string", "description": "Optional extra guidance for the user"},
		},
		Required: []string{},
		Handler:  func(args map[string]interface{}) string { return ToolRecordAudio(args) },
	})

	r.Register(ToolEntry{
		Name:        "task",
		Description: "Manage the internal task checklist with actions such as create, update, complete, fail, list, and delete.",
		Properties: map[string]interface{}{
			"action":      map[string]string{"type": "string", "description": "Action: create, update, complete, fail, list, delegate, delete"},
			"task_id":     map[string]string{"type": "string", "description": "Task ID"},
			"title":       map[string]string{"type": "string", "description": "Task title for create"},
			"description": map[string]string{"type": "string", "description": "Task description"},
			"depends_on":  map[string]interface{}{"type": "array", "description": "Dependency task IDs", "items": map[string]string{"type": "string"}},
			"status":      map[string]string{"type": "string", "description": "New status for update: pending, in_progress, completed, failed, blocked"},
			"status_note": map[string]string{"type": "string", "description": "Optional status note"},
			"delegate_to": map[string]string{"type": "string", "description": "Optional delegation target"},
		},
		Required: []string{"action"},
		Handler:  func(args map[string]interface{}) string { return ToolTask(deps.TaskStore, args) },
	})

	r.Register(ToolEntry{
		Name:        "delegate_task",
		Description: "Delegate a task to a bound child agent and wait for the finished result. coding_workflow runs the shared coding runtime; help answers product questions. Omit agent to list available sub-agents.",
		Properties: map[string]interface{}{
			"agent":        map[string]string{"type": "string", "description": "Sub-agent name: coding_workflow or help"},
			"request":      map[string]string{"type": "string", "description": "Task description to delegate"},
			"task":         map[string]string{"type": "string", "description": "Alias for request"},
			"project_path": map[string]string{"type": "string", "description": "Optional project path for coding_workflow"},
		},
		Handler: extraHandler(deps, "delegate_task", "delegate_task host adapter is not initialized."),
	})

	r.Register(ToolEntry{
		Name:        "goal",
		Description: "Manage a persistent long-running goal (action: create/plan/step/complete/fail/get). Create a goal only when explicitly requested by the user; do not infer goals from ordinary tasks. The first continuation must plan; later turns execute one step at a time until complete or failed. plan also revises a running goal: an acceptance criterion that is structurally impossible as written is restated as an executable equivalent (same intent; resubmit the whole plan with the other criteria and steps intact) instead of failing a deliverable that is done.",
		Properties: map[string]interface{}{
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"create", "plan", "step", "complete", "fail", "get"},
				"description": "Required discriminator: create, plan, step, complete, fail, or get",
			},
			"objective":     map[string]string{"type": "string", "description": "Goal description (required for create)"},
			"understanding": map[string]string{"type": "string", "description": "Restatement of the task (required for plan)"},
			"steps": map[string]interface{}{
				"type":        "array",
				"description": "Ordered steps for plan. Pass the array of objects itself, never a JSON string. Each item needs title.",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"title":  map[string]string{"type": "string", "description": "Short step name"},
						"detail": map[string]string{"type": "string", "description": "What this step delivers"},
					},
					"required": []string{"title"},
				},
			},
			"index":               map[string]interface{}{"type": "integer", "description": "Host goal step number for this turn. Not a todo item number. Omit it to use the current step."},
			"status":              map[string]interface{}{"type": "string", "enum": []string{"progress", "done", "failed"}, "description": "progress keeps this step current; done closes it; failed ends the goal. Omit it and the report stays progress."},
			"result":              map[string]string{"type": "string", "description": "Step result (required for step)"},
			"token_budget":        map[string]string{"type": "integer", "description": "Token budget limit (optional, 0=unlimited)"},
			"max_turns":           map[string]string{"type": "integer", "description": "Max continuation turns (optional). Omit it and the goal runs until it finishes, fails, or the user stops it."},
			"acceptance_criteria": map[string]interface{}{"type": "array", "description": "Verifiable completion conditions (required for plan)", "items": map[string]string{"type": "string"}},
			"verification_plan": map[string]interface{}{
				"type":        "array",
				"description": "Optional host-run verification commands (plan, max 8 checks). One entry per acceptance criterion that can be checked by running something. The host runs the command itself and reads the exit code, so a command that fails keeps the goal open.",
				"items": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"criterion": map[string]string{"type": "string", "description": "The acceptance criterion this command verifies. Must match one acceptance_criteria entry exactly."},
						"command":   map[string]string{"type": "string", "description": "A non-destructive measurement command (max 400 runes) the host runs itself in the project directory, with no user present: no ssh/scp/sftp/rsync, no database clients (mysql/psql/sqlcmd), no browser automation or broad browser process kills, no recursive deletes or shell file writes (cp/mv/touch/mkdir/redirection), and no bash-only syntax on Windows. A command the host refuses voids the whole plan."},
					},
					"required": []string{"criterion", "command"},
				},
			},
			"summary": map[string]string{"type": "string", "description": "Completion summary (for complete action). Must mention each acceptance criterion."},
			"reason":  map[string]string{"type": "string", "description": "Failure reason (for fail action)"},
		},
		Required: []string{"action"},
		Handler:  func(args map[string]interface{}) string { return ToolGoal(deps.GoalStore, args) },
	})

	r.Register(ToolEntry{
		Name:        "read_document",
		Description: "Read text from one document. This is the only text extraction tool: PDF, Word (.docx/.doc), Excel (.xlsx/.xls/.csv), PowerPoint (.ppt/.pptx), text files (.txt/.md/.json/.xml/.yaml/.yml/.log), CAD (.dwg/.dxf), 3D models (.glb/.gltf structure only), EPUB (.epub), MOBI (.mobi), AsciiDoc (.adoc/.asciidoc), and email (.eml). PDF pages keep ## Page markers, join tracked glyphs, read multi-column pages down the left column first, and turn aligned tables into Markdown. DOCX, PPTX, and XLSX text also includes comments, formulas, revisions, charts, and SmartArt when the file contains them. Prefer this over read_file/bash. For long content, use offset+max_chars (# next_offset in the result). read_excel and read_pptx are structured views, not a second extractor.",
		Properties: map[string]interface{}{
			"file_path":    map[string]string{"type": "string", "description": "Document file path (alias: path)"},
			"path":         map[string]string{"type": "string", "description": "Alias for file_path"},
			"max_chars":    map[string]string{"type": "integer", "description": "Max characters for this chunk (default 30000)"},
			"offset":       map[string]string{"type": "integer", "description": "Rune offset into the full document (default 0). Use next_offset from a truncated result to continue."},
			"line_numbers": map[string]string{"type": "boolean", "description": "If true, prefix each line with L1:/L2: markers (stable across offset pages)"},
		},
		Required: []string{},
		Handler:  func(args map[string]interface{}) string { return ToolReadDocument(args) },
	})

	r.Register(ToolEntry{
		Name:        "read_excel",
		Description: "Read an Excel file (.xlsx/.csv modern, .xls legacy). Returns bounded cell data as JSON. Supports optional sheet selection, A1-notation range filtering, and max_rows (default 1000, max 5000). truncated=true means more rows remain.",
		Properties: map[string]interface{}{
			"file_path": map[string]string{"type": "string", "description": "Excel file path (alias: path)"},
			"path":      map[string]string{"type": "string", "description": "Alias for file_path"},
			"sheet":     map[string]string{"type": "string", "description": "Optional sheet name (defaults to first sheet)"},
			"range":     map[string]string{"type": "string", "description": "Optional A1-notation cell range, e.g. A1:D10"},
			"max_rows":  map[string]string{"type": "integer", "description": "Maximum returned rows (default 1000, max 5000); response sets truncated=true when additional rows remain."},
		},
		Required: []string{},
		Handler:  func(args map[string]interface{}) string { return ToolReadExcel(args) },
	})

	r.Register(ToolEntry{
		Name:        "write_excel",
		Description: "Write an XLSX file. Supports formulas (strings starting with =) and cell styles (bold, font_size, background_color, number_format).",
		Properties: map[string]interface{}{
			"file_path": map[string]string{"type": "string", "description": "Excel file path"},
			"sheet":     map[string]string{"type": "string", "description": "Optional sheet name"},
			"data":      map[string]string{"type": "object", "description": "Write data, format: {\"sheets\": [{\"name\": \"Sheet1\", \"rows\": [[...]]}]}"},
		},
		Required: []string{"file_path", "data"},
		Handler:  func(args map[string]interface{}) string { return ToolWriteExcel(args) },
	})

	r.Register(ToolEntry{
		Name:        "read_pptx",
		Description: "Read a PowerPoint PPTX file. Returns bounded structured JSON with slides, shapes, text (with formatting), tables, charts, and speaker notes. max_slides defaults to 100 (max 500); use slide_offset=next_offset when truncated=true. This structured reader is PPTX-only; use read_document for six-format text extraction, including legacy .ppt.",
		Properties: map[string]interface{}{
			"file_path":    map[string]string{"type": "string", "description": "PPTX file path (alias: path)"},
			"path":         map[string]string{"type": "string", "description": "Alias for file_path"},
			"max_slides":   map[string]string{"type": "integer", "description": "Maximum returned slides (default 100, max 500); response sets truncated=true when additional slides remain."},
			"slide_offset": map[string]string{"type": "integer", "description": "Zero-based slide offset for a follow-up structured page; use next_offset from a truncated response."},
		},
		Required: []string{},
		Handler:  func(args map[string]interface{}) string { return ToolReadPPTX(args) },
	})

	r.Register(ToolEntry{
		Name:        "office",
		Description: "Office/PDF/text document tool. Text extraction is one action: read_document (auto-detect .pdf/.doc/.docx/.xls/.xlsx/.csv/.ppt/.pptx, text files, .dwg/.dxf, .glb/.gltf, .epub, .mobi, .adoc/.asciidoc, and .eml; PDF columns and aligned tables are restored; DOCX/PPTX/XLSX also return comments, formulas, revisions, charts, and SmartArt). Other actions: read_excel, write_excel, write_docx, read_pptx, write_pptx, preview_pptx, import_ppt_template, generate_pdf. read_excel is spreadsheet-only and read_pptx is PPTX-only. write_docx (aliases generate_docx/write_word) natively renders a .docx Word document: data is {\"title\", \"byline\" (学院/学号/姓名 line under the title), \"blocks\": [{\"type\": \"heading1|heading2|heading3|para|bullet\", \"text\"}], optional \"style\" {\"body_font\", \"body_size_pt\", \"title_font\", \"title_size_pt\", \"heading_font\", \"line_spacing\", \"no_first_indent\"}}. Defaults follow Chinese coursework formatting: title 黑体 bold centered (四号 14pt), byline 宋体 centered, heading2/3 黑体 bold 小四, body 宋体 小四 with 1.25 line spacing and a two-character first-line indent — override through style when the user specifies fonts/sizes/spacing. write_pptx renders a designed deck (each theme has its own cover, header, section divider, cards, timeline, comparison, KPI, and quote motif; theme auto or clean/magazine/eink/dashboard/retro/sketch/whiteboard/handmade/research/mckinsey/official/course/finance/aurora/marketing/medical/boardroom/emerald/summit/violet/nova/graphite or custom style id, with purpose selecting a style when theme is auto; slide layout auto/bullets/cards/timeline/comparison/section/agenda/kpi/quote/closing; slides also accept native tables via tables:[{headers,rows}]). preview_pptx renders a .pptx deck to per-slide PNG/JPEG images on demand.",
		Properties: map[string]interface{}{
			"action":       map[string]string{"type": "string", "description": "read_document/read_doc/read_docx/read_pdf/read_excel/write_excel/write_docx/read_pptx/write_pptx/preview_pptx/import_ppt_template/generate_pdf"},
			"content":      map[string]string{"type": "string", "description": "Markdown body for generate_pdf. A figure on its own line ![caption](public-https-url or local image path) is embedded."},
			"title":        map[string]string{"type": "string", "description": "PDF cover title for generate_pdf"},
			"doc_type":     map[string]string{"type": "string", "description": workflowDocSchemaDocTypeDescription()},
			"phase_id":     map[string]string{"type": "string", "description": workflowDocSchemaPhaseIDDescription()},
			"file_path":    map[string]string{"type": "string", "description": "File path for read_*/write_excel/write_docx/write_pptx/preview_pptx (alias: path)"},
			"path":         map[string]string{"type": "string", "description": "Alias for file_path"},
			"max_chars":    map[string]string{"type": "integer", "description": "read_document max characters for this chunk"},
			"offset":       map[string]string{"type": "integer", "description": "read_document character offset; use next_offset to continue"},
			"line_numbers": map[string]string{"type": "boolean", "description": "read_document: prefix lines with L1:/L2: markers"},
			"sheet":        map[string]string{"type": "string", "description": "read_excel sheet name"},
			"range":        map[string]string{"type": "string", "description": "read_excel A1 range such as A1:D10"},
			"max_rows":     map[string]string{"type": "integer", "description": "read_excel max rows (default 1000, max 5000)"},
			"max_slides":   map[string]string{"type": "integer", "description": "read_pptx max slides (default 100, max 500, 仅 .pptx); preview_pptx max slides to render (default all, max 200)"},
			"slide_offset": map[string]string{"type": "integer", "description": "read_pptx/preview_pptx zero-based slide offset"},
			"width":        map[string]string{"type": "integer", "description": "preview_pptx image width in pixels (default 1280, max 4096)"},
			"format":       map[string]string{"type": "string", "description": "preview_pptx image format: png (default) or jpeg"},
			"output_dir":   map[string]string{"type": "string", "description": "preview_pptx image output directory (default: <name>_preview next to the deck)"},
			"draft":        map[string]string{"type": "boolean", "description": "preview_pptx: draft mode, faster with lower fidelity (default false)"},
			"data":         map[string]string{"type": "object", "description": "Write payload for write_excel/write_docx/write_pptx; optional {label,summary,keywords,slots} for import_ppt_template"},
		},
		Required: []string{"action"},
		Handler:  extraHandler(deps, "office", "Office document tools are not initialized."),
	})

	r.Register(ToolEntry{
		Name:        "generate_pdf",
		Description: "Render current facts as a PDF. title is the cover heading; phase_id/doc_type optionally select a stable ASCII filename prefix. A figure on its own line is embedded: ![caption](https://public-host/image.png) for a public PNG, JPEG, GIF, WebP, or BMP, or a local image path, or a data:image URL.",
		Properties: map[string]interface{}{
			"content":  map[string]string{"type": "string", "description": "Markdown document body. Put each image on its own line as ![caption](public-https-url), a local image path, or a data:image URL."},
			"title":    map[string]string{"type": "string", "description": "PDF cover title"},
			"doc_type": map[string]string{"type": "string", "description": workflowDocSchemaDocTypeDescription()},
			"phase_id": map[string]string{"type": "string", "description": workflowDocSchemaPhaseIDDescription()},
		},
		Required: []string{"content"},
		Handler:  extraHandler(deps, "generate_pdf", "PDF renderer is not initialized."),
	})

	r.Register(ToolEntry{
		Name:        "web_search",
		Description: "Search the internet. Returns a list of results with title, URL, and snippet. If HTML/API engines time out, are blocked, or miss a named site (e.g. OpenReview), search continues with a real-browser Google/Bing fallback.",
		Properties: map[string]interface{}{
			"query":       map[string]string{"type": "string", "description": "Search query"},
			"max_results": map[string]string{"type": "integer", "description": "Max results, default 8, max 20"},
		},
		Required: []string{"query"},
		HandlerCtx: guardedHandlerCtx(deps, "web_search", func(ctx context.Context, args map[string]interface{}) string {
			if deps.WebSearchHandlerCtx != nil {
				return deps.WebSearchHandlerCtx(ctx, args)
			}
			if deps.WebSearchHandler != nil {
				return deps.WebSearchHandler(args)
			}
			return "Web search is not configured. Please set up a web search provider."
		}),
	})

	r.Register(ToolEntry{
		Name:        "web_fetch",
		Description: "Fetch and extract text content from a URL. Supports encoding detection and HTML extraction. For binary/PDF downloads set save_path (relative paths use the session working directory). Prefer download_file for simple HTTP downloads instead of Hub wget/curl skills.",
		Properties: map[string]interface{}{
			"url":       map[string]string{"type": "string", "description": "URL to fetch"},
			"format":    map[string]string{"type": "string", "description": "Output format: text/markdown (readable extract, default) or html (raw body)"},
			"render_js": map[string]string{"type": "boolean", "description": "Use Chrome to render JS (optional, default false)"},
			"save_path": map[string]string{"type": "string", "description": "Save file path (optional, downloads file instead of returning text; relative to working directory)"},
			"timeout":   map[string]string{"type": "integer", "description": "Timeout seconds, default 600, range 1-600"},
			"offset":    map[string]string{"type": "integer", "description": "Character offset for pagination (default 0)"},
			"max_chars": map[string]string{"type": "integer", "description": "Max characters to return (optional)"},
		},
		Required: []string{"url"},
		HandlerCtx: guardedHandlerCtx(deps, "web_fetch", func(ctx context.Context, args map[string]interface{}) string {
			if deps.WebFetchHandlerCtx != nil {
				return deps.WebFetchHandlerCtx(ctx, args)
			}
			if deps.WebFetchHandler != nil {
				return deps.WebFetchHandler(args)
			}
			return "Web fetch is not configured."
		}),
	})

	r.Register(ToolEntry{
		Name:        "download_file",
		Description: "Download an HTTP/HTTPS URL into the session working directory and return the absolute saved path. Preferred for PDFs and generic file downloads; do not install ClawHub wget/curl skills for this. Has a built-in anti-bot escalation chain (browser-like headers, then a simulated Chrome TLS fingerprint, then browser-session cookies) and automatic retries; via_browser=true makes the browser itself download (strongest anti-bot bypass, also forces inline PDFs to disk); progress log at ~/.maclaw/logs/download.log.",
		Properties: map[string]interface{}{
			"url":                 map[string]string{"type": "string", "description": "URL to download"},
			"save_path":           map[string]string{"type": "string", "description": "Destination path (optional; relative to working directory; defaults to URL basename)"},
			"output":              map[string]string{"type": "string", "description": "Alias for save_path"},
			"timeout":             map[string]string{"type": "integer", "description": "Timeout seconds (optional)"},
			"headers":             map[string]string{"type": "object", "description": "Extra request headers (optional, e.g. {\"Referer\": \"...\"})"},
			"cookie":              map[string]string{"type": "string", "description": "Cookie request header shortcut (optional)"},
			"use_browser_cookies": map[string]string{"type": "boolean", "description": "Reuse the live browser session's cookies/UA for this download (optional; open the site with the browser tool first for Cloudflare-protected sites)"},
			"via_browser":         map[string]string{"type": "boolean", "description": "Let the browser itself download the URL (optional; browser cookies/fingerprint, inline PDFs are forced to disk; last resort when HTTP-level downloads are blocked)"},
		},
		Required: []string{"url"},
		HandlerCtx: guardedHandlerCtx(deps, "download_file", func(ctx context.Context, args map[string]interface{}) string {
			// Copy args so we can fill save_path without mutating caller maps.
			callArgs := map[string]interface{}{}
			for k, v := range args {
				callArgs[k] = v
			}
			savePath := strings.TrimSpace(StringArg(callArgs, "save_path"))
			if savePath == "" {
				savePath = strings.TrimSpace(StringArg(callArgs, "output"))
			}
			if savePath == "" {
				savePath = strings.TrimSpace(StringArg(callArgs, "dest"))
			}
			if savePath == "" {
				rawURL := strings.TrimSpace(StringArg(callArgs, "url"))
				name := filepath.Base(strings.Split(rawURL, "?")[0])
				name = strings.TrimSpace(name)
				if name == "" || name == "." || name == "/" || name == "\\" {
					name = "download.bin"
				}
				savePath = name
			}
			callArgs["save_path"] = savePath
			if deps.WebFetchHandlerCtx != nil {
				return deps.WebFetchHandlerCtx(ctx, callArgs)
			}
			if deps.WebFetchHandler != nil {
				return deps.WebFetchHandler(callArgs)
			}
			return "Download is not configured."
		}),
	})

	// --- Tools requiring host-injected handlers via ExtraHandlers ---

	// database is intentionally registered here (rather than independently in
	// GUI/TUI) so every host exposes the same schema and risk surface. Hosts
	// inject the concrete handler through ExtraHandlers["database"].
	// acp_agent delegates one task to an external Agent Client Protocol
	// agent. The schema lives here so every host exposes the same surface;
	// hosts inject the concrete runner through ExtraHandlersCtx["acp_agent"].
	r.Register(ToolEntry{
		Name:        ACPAgentToolName,
		Description: ACPAgentToolDescription(),
		Properties:  ACPAgentToolProperties(),
		Required:    ACPAgentToolRequired(),
		Handler:     extraHandler(deps, ACPAgentToolName, ACPAgentNotConfiguredMessage),
		HandlerCtx:  extraHandlerCtx(deps, ACPAgentToolName, ACPAgentNotConfiguredMessage),
	})
	r.Register(ToolEntry{
		Name:        "database",
		Description: database.ToolDescription(),
		// ToolEntry.Properties is the property map only; ToolDef adds the
		// object envelope and required list.  Keep the database package as the
		// single schema source without nesting a second parameters envelope.
		Properties: database.ToolProperties(),
		Required:   []string{"action"},
		Handler:    extraHandler(deps, "database", "数据库连接工具未初始化。请先配置数据源 profile。"),
		HandlerCtx: extraHandlerCtx(deps, "database", "数据库连接工具未初始化。请先配置数据源 profile。"),
	})
	r.Register(ToolEntry{
		Name:        "database_query",
		Description: database.ToolDescriptionReadOnly(),
		Properties:  database.ToolProperties(),
		Required:    []string{"action"},
		Handler:     extraReadOnlyDatabaseHandler(deps, "数据库连接工具未初始化。请先配置数据源 profile。"),
		HandlerCtx:  extraReadOnlyDatabaseHandlerCtx(deps, "数据库连接工具未初始化。请先配置数据源 profile。"),
	})
	// Mailbox execution for the desktop bot is executeSharedHostTool. This
	// registration only keeps the shared catalog name; a host without the
	// mailbox runtime returns the not-configured message.
	r.Register(ToolEntry{
		Name:        "mailbox_query",
		Description: mailbox.ToolDescriptionQuery(),
		Properties:  mailbox.QueryProperties(),
		Required:    []string{"action"},
		Handler:     extraHandler(deps, "mailbox_query", mailbox.MsgNotConfigured),
		HandlerCtx:  extraHandlerCtx(deps, "mailbox_query", mailbox.MsgNotConfigured),
	})
	r.Register(ToolEntry{
		Name:        "mailbox_send",
		Description: mailbox.ToolDescriptionSend(),
		Properties:  mailbox.SendProperties(),
		Required:    []string{"action"},
		Handler:     extraHandler(deps, "mailbox_send", mailbox.MsgNotConfigured),
		HandlerCtx:  extraHandlerCtx(deps, "mailbox_send", mailbox.MsgNotConfigured),
	})
	r.Register(ToolEntry{
		Name:        "mailbox_configure",
		Description: mailbox.ToolDescriptionConfigure(),
		Properties:  mailbox.ConfigureProperties(),
		Required:    []string{"action", "email", "name"},
		Handler:     extraHandler(deps, "mailbox_configure", mailbox.MsgNotConfigured),
		HandlerCtx:  extraHandlerCtx(deps, "mailbox_configure", mailbox.MsgNotConfigured),
	})
	r.Register(ToolEntry{
		Name:        "mailbox_delete",
		Description: mailbox.ToolDescriptionDelete(),
		Properties:  mailbox.DeleteProperties(),
		Required:    []string{"action"},
		Handler:     extraHandler(deps, "mailbox_delete", mailbox.MsgNotConfigured),
		HandlerCtx:  extraHandlerCtx(deps, "mailbox_delete", mailbox.MsgNotConfigured),
	})
	r.Register(ToolEntry{
		Name:        "mailbox_organize",
		Description: mailbox.ToolDescriptionOrganize(),
		Properties:  mailbox.OrganizeProperties(),
		Required:    []string{"action", "uids"},
		Handler:     extraHandler(deps, "mailbox_organize", mailbox.MsgNotConfigured),
		HandlerCtx:  extraHandlerCtx(deps, "mailbox_organize", mailbox.MsgNotConfigured),
	})

	r.Register(ToolEntry{
		Name:        "manage_skill",
		Description: skill.ManageSkillDescription() + " maintenance_plan is read-only and returns local skill health recommendations without modifying, archiving, merging, installing, or executing skills.",
		Properties: map[string]interface{}{
			"action":                 map[string]string{"type": "string", "description": "操作: " + skill.ManageSkillActionSlash()},
			"query":                  map[string]string{"type": "string", "description": "搜索关键词（search 时必填）"},
			"skill_id":               map[string]string{"type": "string", "description": "Skill ID（install 时必填，从 search 结果中获取）"},
			"hub_url":                map[string]string{"type": "string", "description": "来源 Hub URL（install 时可选）"},
			"name":                   map[string]string{"type": "string", "description": "Skill 名称（run/info/enable/disable/upload/validate 时必填）"},
			"skill_name":             map[string]string{"type": "string", "description": "Skill 名称（patch/history 时必填）"},
			"find":                   map[string]string{"type": "string", "description": "要查找的原始文本（patch 时必填，必须精确匹配唯一一处）"},
			"replace":                map[string]string{"type": "string", "description": "替换后的新文本（patch 时必填）"},
			"reason":                 map[string]string{"type": "string", "description": "修补原因说明（patch 时可选）"},
			"args":                   map[string]string{"type": "object", "description": "Skill 运行参数（run 时按需传入）"},
			"operation":              map[string]string{"type": "string", "description": "执行指定的 operation（run 时可选）"},
			"input":                  map[string]string{"type": "string", "description": "兼容旧调用的输入参数（run 时可选）"},
			"output":                 map[string]string{"type": "string", "description": "兼容旧调用的输出参数（run 时可选）"},
			"user_prompt":            map[string]string{"type": "string", "description": "用户的原始请求文本（run 时可选）"},
			"run_id":                 map[string]string{"type": "string", "description": "运行 ID（status 时必填）"},
			"auto_fix":               map[string]string{"type": "boolean", "description": "Validate auto fix flag"},
			"max_actions":            map[string]string{"type": "integer", "description": "maintenance_plan max action count"},
			"stale_after_days":       map[string]string{"type": "integer", "description": "maintenance_plan stale learned/crafted skill threshold in days"},
			"min_failure_runs":       map[string]string{"type": "integer", "description": "maintenance_plan minimum failed runs before review/repair"},
			"duplicate_similarity":   map[string]string{"type": "number", "description": "maintenance_plan duplicate skill similarity threshold"},
			"dry_run":                map[string]string{"type": "boolean", "description": "execute_maintenance_plan preview mode; defaults true"},
			"confirm":                map[string]string{"type": "boolean", "description": "required true when execute_maintenance_plan uses dry_run=false"},
			"approved_actions":       map[string]string{"type": "array", "description": "approved maintenance action names for execute_maintenance_plan"},
			"allow_duplicate_retire": map[string]string{"type": "boolean", "description": "allow execute_maintenance_plan to disable the recommended duplicate skill after merge draft review"},
		},
		Required: []string{"action"},
		Handler:  extraHandler(deps, "manage_skill", "Skill 管理未初始化。请检查配置。"),
	})

	r.Register(ToolEntry{
		Name:        "screenshot",
		Description: "截取屏幕截图并发送给用户。",
		Properties: map[string]interface{}{
			"display": map[string]string{"type": "integer", "description": "显示器编号（可选，0=主屏，1=第二屏，不传则截取所有屏幕）"},
		},
		Handler: extraHandler(deps, "screenshot", "截图功能在当前环境下不可用。"),
	})

	r.Register(ToolEntry{
		Name:        "tts",
		Description: "将文本转换为语音消息发送给用户。IM 通道以语音气泡形式发送，桌面面板播放语音。适用于状态通知、简短回复摘要、任务完成汇报等场景。",
		Properties: map[string]interface{}{
			"text": map[string]string{"type": "string", "description": "要转换为语音的文本内容（中文，最长 300 字，超出自动截断）"},
		},
		Required: []string{"text"},
		Handler:  extraHandler(deps, "tts", "语音合成不可用（TTS 模型未加载）。请在设置中启用 TTS 并等待模型下载完成。"),
	})

	r.Register(ToolEntry{
		Name:        "tts_render",
		Description: "Render text as a workspace speech artifact. Does not play or send, and cannot choose a channel or destination.",
		Properties: map[string]interface{}{
			"text": map[string]string{"type": "string", "description": "Text to synthesize"},
		},
		Required: []string{"text"},
		Handler:  extraHandler(deps, "tts_render", "语音合成不可用（TTS 模型未加载）。请在设置中启用 TTS 并等待模型下载完成。"),
	})

	r.Register(ToolEntry{
		Name:        "asr",
		Description: audioconv.ASRToolDescription(),
		Properties: map[string]interface{}{
			"path":        map[string]string{"type": "string", "description": "本地音频文件路径"},
			"format":      map[string]string{"type": "string", "description": "可选格式提示: wav/mp3/ogg/opus/silk（默认自动检测）"},
			"for_minutes": map[string]string{"type": "boolean", "description": "true=长转写后运行引擎 LLM map-reduce 生成会议纪要草稿；默认 false（仅快速 extractive）"},
			"minutes":     map[string]string{"type": "boolean", "description": "for_minutes 的别名"},
		},
		Required: []string{"path"},
		Handler:  extraHandler(deps, "asr", "语音识别不可用（ASR 模型未加载）。请在设置中启用 ASR 并等待模型下载完成。"),
	})

	r.Register(ToolEntry{
		Name: "manage_schedule",
		Description: "定时任务管理。action: create/list/delete/update/list_targets。" +
			"list_targets 的 channel：lansenger（群）、weixin/telegram/qq/slack（self）、device（码卡龙设备，仅 self）。" +
			"create/update 可配 delivery 推送；蓝信 group_name 可解析为 group_id。" +
			"day_of_week: -1=每天, 0=周日…6=周六。一次性任务将 start_date 与 end_date 都设为目标日期。" +
			"即时发消息请用 im_message，不要用定时任务绕路。",
		Properties: map[string]interface{}{
			"action":           map[string]string{"type": "string", "description": "create/list/delete/update/list_targets"},
			"id":               map[string]string{"type": "string", "description": "任务 ID（delete/update 时必填）"},
			"name":             map[string]string{"type": "string", "description": "任务名称（create 时必填，delete 时可选）"},
			"task_action":      map[string]string{"type": "string", "description": "到时要执行的操作（自然语言描述，create/update 时使用）"},
			"hour":             map[string]string{"type": "integer", "description": "执行时间-小时（0-23）"},
			"minute":           map[string]string{"type": "integer", "description": "执行时间-分钟（0-59，默认0）"},
			"day_of_week":      map[string]string{"type": "integer", "description": "星期几（-1=每天, 0=周日...6=周六，默认-1）"},
			"day_of_month":     map[string]string{"type": "integer", "description": "每月几号（-1=不限, 1-31，默认-1）"},
			"interval_minutes": map[string]string{"type": "integer", "description": "重复间隔分钟数（>0 启用间隔模式）"},
			"start_date":       map[string]string{"type": "string", "description": "生效开始日期（格式 2006-01-02）"},
			"end_date":         map[string]string{"type": "string", "description": "生效结束日期（格式 2006-01-02）"},
			"channel":          map[string]string{"type": "string", "description": "list_targets 或 delivery 通道"},
			"query":            map[string]string{"type": "string", "description": "list_targets 名称/ID 过滤"},
			"delivery":         map[string]string{"type": "object", "description": "结果推送 {enabled,channel,fail_on_error,targets:[{kind,group_id|group_name|user_id}]}"},
			"group_id":         map[string]string{"type": "string", "description": "delivery 简写：群 ID"},
			"group_name":       map[string]string{"type": "string", "description": "delivery 简写：群名"},
			"user_id":          map[string]string{"type": "string", "description": "delivery 简写：私聊 ID 或 self"},
			"fail_on_error":    map[string]string{"type": "boolean", "description": "投递失败是否让任务失败（默认 false）"},
		},
		Required: []string{"action"},
		Handler:  extraHandler(deps, "manage_schedule", "定时任务管理器未初始化。"),
	})

	r.Register(ToolEntry{
		Name: "im_message",
		Description: "即时向 IM 发文本或文件（蓝信群/人、微信/Telegram/QQ/Slack）。action: list_targets|send|send_file（可省略：有 text 则 send，有 path 则 send_file）。" +
			"用户要求现在发到蓝信某群/微信/Slack时用本工具；周期播报才用 manage_schedule+delivery。" +
			"list_targets 的 channel：lansenger|weixin|telegram|qq|slack|device；send 需 text + group_name/group_id/user_id（device 仅支持 user_id=self）。" +
			"send_file 上传本机文件（目前仅蓝信 lansenger 支持），需 path + group_name/group_id/user_id，可带 text 作为说明文字。",
		Properties: map[string]interface{}{
			"action":           map[string]string{"type": "string", "description": "list_targets、send 或 send_file；可省略并自动推断"},
			"text":             map[string]string{"type": "string", "description": "send 时消息正文；send_file 时作为文件说明文字"},
			"message":          map[string]string{"type": "string", "description": "text 别名"},
			"path":             map[string]string{"type": "string", "description": "send_file：要发送的本机文件路径"},
			"file_name":        map[string]string{"type": "string", "description": "send_file：发送时显示的文件名（可选）"},
			"channel":          map[string]string{"type": "string", "description": "lansenger|weixin|telegram|qq|slack|device（默认 lansenger）"},
			"query":            map[string]string{"type": "string", "description": "list_targets 名称/ID 过滤"},
			"group_name":       map[string]string{"type": "string", "description": "send/send_file：群名（自动解析）"},
			"group_id":         map[string]string{"type": "string", "description": "send/send_file：群 ID"},
			"user_id":          map[string]string{"type": "string", "description": "send/send_file：私聊 ID 或 self"},
			"mention_user_ids": map[string]string{"type": "string", "description": "群 @ 用户 ID，逗号分隔"},
			"mention_all":      map[string]string{"type": "boolean", "description": "是否 @所有人"},
			"delivery":         map[string]string{"type": "object", "description": "可选完整投递配置"},
		},
		Handler: extraHandler(deps, "im_message", "IM 消息工具未初始化。"),
	})

	r.Register(ToolEntry{
		Name:        "list_mcp_tools",
		Description: "List registered MCP servers and their tools, including parameter details. Filter by keyword or server.",
		Properties: map[string]interface{}{
			"query":     map[string]string{"type": "string", "description": "Search keyword matching tool name, description, or server name (case-insensitive)"},
			"server_id": map[string]string{"type": "string", "description": "Filter by MCP server ID or name"},
		},
		Handler: extraHandler(deps, "list_mcp_tools", "MCP catalog is not initialized."),
	})

	r.Register(ToolEntry{
		Name:        "import_mcp_servers",
		Description: "Import MCP servers from JSON. Accepts {\"mcpServers\":{\"name\":{...}}} or a bare mcpServers/mcp_servers fragment. Local stdio uses command/args/env; remote HTTP uses url or endpoint_url/headers.",
		Properties: map[string]interface{}{
			"json_config": map[string]string{"type": "string", "description": "MCP JSON config text"},
			"target":      map[string]string{"type": "string", "description": "Import target: auto/local/remote. Default auto."},
		},
		Required: []string{"json_config"},
		Handler:  extraHandler(deps, "import_mcp_servers", "MCP import persistence is not configured."),
	})

	// --- Knowledge tools (host-injected via ExtraHandlers) ---

	r.Register(ToolEntry{
		Name:        "knowledge_search",
		Description: "Search the local knowledge base (SQLite FTS). Returns ranked results with score, source, and snippet. Use when the user asks about saved documents, imported files, or stored knowledge. Also use proactively BEFORE asking the user for task parameters that may already be stored — such as server addresses, login credentials/usernames, environment config, or project paths.",
		Properties: map[string]interface{}{
			"query":            map[string]string{"type": "string", "description": "Search query"},
			"search_scope":     map[string]string{"type": "string", "description": "all | project | personal. Default all."},
			"topic_hint":       map[string]string{"type": "string", "description": "Optional topic hint to narrow ranking"},
			"project_path":     map[string]string{"type": "string", "description": "Restrict results to sources imported under this project path"},
			"domain":           map[string]string{"type": "string", "description": "Restrict results to a source domain"},
			"context_terms":    map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Extra terms used only for ranking, not as hard filters"},
			"result_types":     map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Result kinds to return, e.g. card | fact | node | table_row"},
			"source_kinds":     map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Source kinds to restrict the search to, e.g. file | url | text | image"},
			"source_ids":       map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Restrict results to these source IDs"},
			"source_id":        map[string]string{"type": "string", "description": "Alias for a single source_ids item."},
			"id":               map[string]string{"type": "string", "description": "Alias for a single source_ids item."},
			"labels":           map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Restrict results to sources carrying these labels"},
			"include_disabled": map[string]string{"type": "boolean", "description": "Include disabled/summarized sources. Default false."},
			"limit":            map[string]string{"type": "integer", "description": "Max results, default 8, max 50"},
		},
		Required: []string{"query"},
		Handler:  extraHandler(deps, "knowledge_search", "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_image_search",
		Description: "Search imported images in the local knowledge base by OCR text, visual description, filename, labels, or surrounding document context.",
		Properties: map[string]interface{}{
			"query":            map[string]string{"type": "string", "description": "Search query describing the image content, OCR text, or filename"},
			"search_scope":     map[string]string{"type": "string", "description": "all | project | personal. Default all."},
			"topic_hint":       map[string]string{"type": "string", "description": "Optional topic hint to narrow ranking"},
			"project_path":     map[string]string{"type": "string", "description": "Restrict results to sources imported under this project path"},
			"source_kinds":     map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Optional source kinds filter; results always contain image nodes only"},
			"source_ids":       map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Restrict results to these source IDs"},
			"labels":           map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Restrict results to sources carrying these labels"},
			"include_disabled": map[string]string{"type": "boolean", "description": "Include disabled sources. Default false."},
			"limit":            map[string]string{"type": "integer", "description": "Max image results, default 5, max 10"},
		},
		Required: []string{"query"},
		Handler:  extraHandler(deps, "knowledge_image_search", "Error: knowledge image search is not configured on this host."),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_context_pack",
		Description: "Build a compact, citation-backed context bundle from the local knowledge base under a character budget. Use when you need a prompt-ready bundle of ranked cards, facts, and source nodes for answering from stored knowledge.",
		Properties: map[string]interface{}{
			"query":            map[string]string{"type": "string", "description": "Search query for the context pack"},
			"search_scope":     map[string]string{"type": "string", "description": "all | project | personal. Default all."},
			"topic_hint":       map[string]string{"type": "string", "description": "Optional topic hint to narrow ranking"},
			"project_path":     map[string]string{"type": "string", "description": "Restrict the pack to sources imported under this project path"},
			"domain":           map[string]string{"type": "string", "description": "Restrict the pack to a source domain"},
			"context_terms":    map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Extra terms used only for ranking, not as hard filters"},
			"result_types":     map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Result kinds to include, e.g. card | fact | node | table_row"},
			"source_kinds":     map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Source kinds to restrict the pack to, e.g. file | url | text | image"},
			"source_ids":       map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Restrict the pack to these source IDs"},
			"source_id":        map[string]string{"type": "string", "description": "Alias for a single source_ids item."},
			"id":               map[string]string{"type": "string", "description": "Alias for a single source_ids item."},
			"labels":           map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Restrict the pack to sources carrying these labels"},
			"include_disabled": map[string]string{"type": "boolean", "description": "Include disabled/summarized sources. Default false."},
			"max_items":        map[string]string{"type": "integer", "description": "Max context items, default 8, max 30"},
			"max_chars":        map[string]string{"type": "integer", "description": "Max total context characters, default 6000, max 20000"},
		},
		Required: []string{"query"},
		Handler:  extraHandler(deps, "knowledge_context_pack", "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_export",
		Description: "Export all or selected current-user knowledge into an editable MaClaw knowledge JSON package for moving data between machines or sharing through Hub. A description is required.",
		Properties: map[string]interface{}{
			"title":            map[string]string{"type": "string", "description": "Optional export title"},
			"description":      map[string]string{"type": "string", "description": "Required description for this knowledge export"},
			"source_ids":       map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Optional source IDs for partial export"},
			"include_disabled": map[string]string{"type": "boolean", "description": "Include disabled own sources"},
			"output_path":      map[string]string{"type": "string", "description": "Optional destination path when supported by the host"},
		},
		Required: []string{"description"},
		Handler:  extraHandler(deps, "knowledge_export", "Error: knowledge export is not configured. Use the MaClawSrv knowledge export UI or configure a host handler."),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_import_package",
		Description: "Import a MaClaw editable knowledge JSON package into the current user's knowledge base. URL entries may be rebuilt; text entries require package content.",
		Properties: map[string]interface{}{
			"package_path": map[string]string{"type": "string", "description": "Path to a MaClaw knowledge JSON package"},
			"package_json": map[string]string{"type": "object", "description": "Inline package JSON when supplied by the host"},
		},
		Handler: extraHandler(deps, "knowledge_import_package", "Error: knowledge_import_package is not configured on this host."),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_import_share",
		Description: "Import shared knowledge by knowledge ID or by a human-readable, agent-importable share link. The host resolves the Hub and enforces permissions.",
		Properties: map[string]interface{}{
			"knowledge_id": map[string]string{"type": "string", "description": "Unique shared knowledge ID"},
			"share_link":   map[string]string{"type": "string", "description": "Human-readable share link that also carries import data"},
			"hub_url":      map[string]string{"type": "string", "description": "Optional Hub URL hint"},
		},
		Handler: extraHandler(deps, "knowledge_import_share", "Error: knowledge_import_share is not configured on this host."),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_import_directory",
		Description: "Scan or import a local directory/folder of documents (and optionally images) into the local knowledge base. Supports DOC/DOCX, PPT/PPTX, XLS/XLSX, PDF, CSV, Markdown, TXT, and image formats (PNG/JPG/WEBP/GIF/BMP when included). Only use after the user explicitly provides or approves the directory path.",
		Properties: map[string]interface{}{
			"root_path":     map[string]string{"type": "string", "description": "Directory containing documents"},
			"path":          map[string]string{"type": "string", "description": "Alias for root_path."},
			"dir":           map[string]string{"type": "string", "description": "Alias for root_path."},
			"directory":     map[string]string{"type": "string", "description": "Alias for root_path."},
			"folder":        map[string]string{"type": "string", "description": "Alias for root_path."},
			"root":          map[string]string{"type": "string", "description": "Alias for root_path."},
			"action":        map[string]string{"type": "string", "description": "scan | import. Default import."},
			"save_scope":    map[string]string{"type": "string", "description": "project | personal | local_only. Default project."},
			"topic_hint":    map[string]string{"type": "string", "description": "Optional topic hint"},
			"recursive":     map[string]string{"type": "boolean", "description": "Include subdirectories, default true"},
			"include_exts":  map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Extensions to include, e.g. .doc,.docx,.ppt,.pptx,.xls,.xlsx,.pdf,.md,.png,.jpg"},
			"exclude_globs": map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Glob patterns to exclude from the scan"},
			"max_file_mb":   map[string]string{"type": "integer", "description": "Max file size in MB, default 100"},
			"start_async":   map[string]string{"type": "boolean", "description": "For import action, start async job. Default true."},
			"labels":        map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Labels to attach to imported sources"},
			"distill_mode":  map[string]string{"type": "string", "description": "Distillation mode override for this import"},
			"auto_labels":   map[string]string{"type": "boolean", "description": "Derive labels automatically instead of using labels. Default false."},
		},
		Handler: extraHandler(deps, "knowledge_import_directory", "Error: knowledge import is not configured. Use the desktop knowledge import UI or configure a host handler."),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_import_files",
		Description: "Scan or import explicitly provided local document or image file paths into the local knowledge base. Supports DOC/DOCX, PPT/PPTX, XLS/XLSX, PDF, CSV, Markdown, TXT, and images (PNG/JPG/WEBP/GIF/BMP). Only use after the user explicitly provides or approves the file paths.",
		Properties: map[string]interface{}{
			"file_paths":    map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Explicit local document or image file paths to scan or import"},
			"paths":         map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Alias for file_paths."},
			"files":         map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Alias for file_paths."},
			"file_path":     map[string]string{"type": "string", "description": "Alias for a single file_paths item."},
			"path":          map[string]string{"type": "string", "description": "Alias for a single file_paths item."},
			"root_path":     map[string]string{"type": "string", "description": "Optional scan root the provided paths are resolved against"},
			"action":        map[string]string{"type": "string", "description": "scan | import. Default import."},
			"save_scope":    map[string]string{"type": "string", "description": "project | personal | local_only. Default project."},
			"topic_hint":    map[string]string{"type": "string", "description": "Optional topic hint"},
			"include_exts":  map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Extensions to include, e.g. .doc,.docx,.ppt,.pptx,.xls,.xlsx,.pdf,.md,.png,.jpg"},
			"exclude_globs": map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Glob patterns to exclude from the scan"},
			"max_file_mb":   map[string]string{"type": "integer", "description": "Max file size in MB, default 100"},
			"start_async":   map[string]string{"type": "boolean", "description": "For import action, start async job when the host handler supports it. Default true."},
			"labels":        map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Labels to attach to imported sources"},
			"distill_mode":  map[string]string{"type": "string", "description": "Distillation mode override for this import"},
			"auto_labels":   map[string]string{"type": "boolean", "description": "Derive labels automatically instead of using labels. Default false."},
		},
		Handler: extraHandler(deps, "knowledge_import_files", "Error: knowledge import is not configured. Use the desktop knowledge import UI or configure a host handler."),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_save_text",
		Description: "Save text into the local knowledge base. Only use when the user explicitly asks to save, remember, or persist a specific piece of text to the knowledge base.",
		Properties: map[string]interface{}{
			"text":         map[string]string{"type": "string", "description": "Text content to save"},
			"title":        map[string]string{"type": "string", "description": "Optional source title"},
			"topic_hint":   map[string]string{"type": "string", "description": "Optional topic hint to improve write-time structure"},
			"save_scope":   map[string]string{"type": "string", "description": "Optional save scope: personal | project | local_only"},
			"project_path": map[string]string{"type": "string", "description": "Optional project path when save_scope is project"},
			"labels":       map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Optional labels to attach"},
		},
		Required: []string{"text"},
		Handler:  extraHandler(deps, "knowledge_save_text", "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"),
	})

	r.Register(ToolEntry{
		Name:        "knowledge_save_url",
		Description: "Fetch a public URL and save its content into the local knowledge base. Only use when the user explicitly asks to save, archive, or add a web page to the knowledge base.",
		Properties: map[string]interface{}{
			"url":          map[string]string{"type": "string", "description": "Public HTTP(S) URL to save"},
			"link":         map[string]string{"type": "string", "description": "Alias for url."},
			"href":         map[string]string{"type": "string", "description": "Alias for url."},
			"uri":          map[string]string{"type": "string", "description": "Alias for url."},
			"target":       map[string]string{"type": "string", "description": "Alias for url."},
			"topic_hint":   map[string]string{"type": "string", "description": "Optional topic hint to improve write-time structure"},
			"save_scope":   map[string]string{"type": "string", "description": "Optional save scope: personal | project | local_only"},
			"project_path": map[string]string{"type": "string", "description": "Optional project path when save_scope is project"},
			"labels":       map[string]interface{}{"type": "array", "items": map[string]string{"type": "string"}, "description": "Optional labels to attach"},
		},
		Handler: extraHandler(deps, "knowledge_save_url", "Error: knowledge base is not configured. Import documents first with: maclaw-tui knowledge import <path>"),
	})
}

func guardedHandler(deps CoreToolDeps, name string, next ToolHandler) ToolHandler {
	return func(args map[string]interface{}) string {
		if deps.SecurityGuard != nil {
			if ok, reason := deps.SecurityGuard(name, args); !ok {
				if reason == "" {
					reason = "blocked by security policy"
				}
				return "[system rejected] " + reason
			}
		}
		return next(args)
	}
}

func guardedHandlerCtx(deps CoreToolDeps, name string, next ToolHandlerCtx) ToolHandlerCtx {
	return func(ctx context.Context, args map[string]interface{}) string {
		if deps.SecurityGuard != nil {
			if ok, reason := deps.SecurityGuard(name, args); !ok {
				if reason == "" {
					reason = "blocked by security policy"
				}
				return "[system rejected] " + reason
			}
		}
		return next(ctx, args)
	}
}

// extraHandler returns the host-injected handler for the given tool name,
// or a stub that returns the fallback message.
func extraHandler(deps CoreToolDeps, name, fallback string) ToolHandler {
	var handler ToolHandler
	if deps.ExtraHandlers != nil {
		if h, ok := deps.ExtraHandlers[name]; ok && h != nil {
			handler = h
		}
	}
	if handler == nil {
		handler = func(args map[string]interface{}) string { return fallback }
	}
	return guardedHandler(deps, name, handler)
}

func extraHandlerCtx(deps CoreToolDeps, name, fallback string) ToolHandlerCtx {
	if deps.ExtraHandlersCtx != nil {
		if h, ok := deps.ExtraHandlersCtx[name]; ok && h != nil {
			return guardedHandlerCtx(deps, name, h)
		}
	}
	handler := extraHandler(deps, name, fallback)
	return func(ctx context.Context, args map[string]interface{}) string {
		_ = ctx
		return handler(args)
	}
}

func extraReadOnlyDatabaseHandler(deps CoreToolDeps, fallback string) ToolHandler {
	inner := extraHandler(deps, "database", fallback)
	return func(args map[string]interface{}) string {
		if msg, refused := database.RefuseWriteForReadOnlyTool(args); refused {
			return msg
		}
		return inner(args)
	}
}

func extraReadOnlyDatabaseHandlerCtx(deps CoreToolDeps, fallback string) ToolHandlerCtx {
	inner := extraHandlerCtx(deps, "database", fallback)
	return func(ctx context.Context, args map[string]interface{}) string {
		if msg, refused := database.RefuseWriteForReadOnlyTool(args); refused {
			return msg
		}
		return inner(ctx, args)
	}
}
