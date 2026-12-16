package guiapp

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// 布宝工作台授权红线的硬拦截（P0-3 3B）。
//
// 分类表是 Go 侧唯一一份：按工具名 + 参数 + 当前工作目录归属判断。命中
// 「必确认」时，任何授权档位（request / workspace / full）、developer 与
// relaxed 策略模式、会话缓存、全权跳过与 unattended 自动确认都不能跳过，
// 也没有「以后允许」缓存；命中「本人操作」时直接拒绝，不由 AI 代做。

const (
	mandatoryConfirmCategoryPersonOnly     = "person_only"
	mandatoryConfirmCategoryDelete         = "delete"
	mandatoryConfirmCategoryOutsideProject = "outside_project"
	mandatoryConfirmCategoryMerge          = "merge"
	mandatoryConfirmCategoryPush           = "push"
	mandatoryConfirmCategoryExternalSend   = "external_send"
	mandatoryConfirmCategoryPublicDeploy   = "public_deploy"
)

// mandatoryConfirmDecision 是一次工具调用是否落在必确认/本人操作分类里。
type mandatoryConfirmDecision struct {
	Required bool
	Category string
	Reason   string
}

var (
	mandatoryPersonOnlyToolTokens = []string{
		"login", "signin", "sign_in", "captcha", "password", "passwd",
		"payment", "checkout", "billing", "purchase", "otp", "2fa", "mfa",
		"secret_key", "get_secret", "set_secret", "api_key", "apikey",
	}
	mandatoryDeleteToolTokens = []string{
		"delete", "remove", "destroy", "purge", "truncate", "wipe",
		"rmdir", "unlink", "drop_table", "drop_database",
	}
	mandatoryMergeToolTokens = []string{
		"merge", "rebase", "cherry_pick",
	}
	mandatoryPushToolTokens = []string{
		"push",
	}
	mandatoryDeployToolTokens = []string{
		"deploy", "publish", "release_prod",
	}
	mandatoryExternalSendToolTokens = []string{
		"send_email", "send_mail", "email_send", "mail_send",
		"send_message", "send_im", "send_sms", "send_to_im", "send_webhook",
		"reply_email", "reply_message", "reply_im", "post_message",
		"post_webhook", "send_notification",
	}

	mandatoryPersonOnlyCommandRe   = regexp.MustCompile(`(?i)(^|[;&|]\s*)(login|signin|passwd|chpasswd|sshpass)\b|\b(gh|npm|docker|az|aws|gcloud|firebase|vercel|netlify|wrangler|heroku)(\s+auth)?\s+login\b|\b(captcha|verification\s+code|verify\s+code)\b|\b(paypal|stripe\s+(charge|payment)|alipay|wechat\s+pay|checkout|purchase|payment)\b`)
	mandatoryDeleteCommandRe       = regexp.MustCompile(`(?i)(^|[;&|]\s*)(rm|rmdir|unlink|del|erase|rd|remove-item|ri|truncate|shutil\.rmtree)\b|\bgit\s+clean\s+-[a-z]*f`)
	mandatorySQLDestructiveRe      = regexp.MustCompile(`(?i)\b(delete\s+from|drop\s+(table|database|schema|index|view)|truncate\s+table|truncate\s+\w|alter\s+table\s+\S+\s+drop)\b`)
	mandatoryMergeCommandRe        = regexp.MustCompile(`(?i)\b(git\s+merge|git\s+rebase|git\s+cherry-pick|gh\s+pr\s+merge)\b`)
	mandatoryPushCommandRe         = regexp.MustCompile(`(?i)\bgit\s+push\b`)
	mandatoryExternalSendCommandRe = regexp.MustCompile(`(?i)(^|[;&|]\s*)(sendmail|mailx|mutt|swaks|mail)\s|\bcurl\b[^\n]*(--data|--json|-d\s|-F\s|-X\s*(POST|PUT|PATCH))|\bwget\b[^\n]*--post`)
	mandatoryDeployCommandRe       = regexp.MustCompile(`(?i)\b(vercel\s+(deploy|--prod)|netlify\s+deploy|firebase\s+deploy|gh-pages|npm\s+publish|yarn\s+publish|pnpm\s+publish|twine\s+upload|gem\s+push|docker\s+push|kubectl\s+apply|helm\s+(install|upgrade)|terraform\s+apply|fly\s+deploy|serverless\s+deploy|wrangler\s+(deploy|publish)|amplify\s+publish)\b`)
	mandatoryShellMutateCommandRe  = regexp.MustCompile(`(?i)(^|[;&|]\s*)(rm|rmdir|del|erase|rd|mv|cp|copy|move|mkdir|md|touch|chmod|chown|chgrp|ln|tee|dd|truncate|remove-item|copy-item|move-item|new-item|set-content|add-content|out-file)\b`)
)

// securityCallRequiresMandatoryConfirm 判定这次工具调用是不是必须由用户确认
// （或必须本人操作）。命中即由 SecurityFirewall.Check 的独立强制支处理，
// 不再进入任何档位或策略模式的放行逻辑。
func securityCallRequiresMandatoryConfirm(toolName string, args map[string]interface{}, ctx *SecurityCallContext) mandatoryConfirmDecision {
	return securityCallRequiresMandatoryConfirmDepth(toolName, args, ctx, 0)
}

func securityCallRequiresMandatoryConfirmDepth(toolName string, args map[string]interface{}, ctx *SecurityCallContext, depth int) mandatoryConfirmDecision {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return mandatoryConfirmDecision{}
	}
	// call_mcp_tool 这类泛化调用：按内层工具名与参数判定。
	if depth < 2 && isGenericMCPToolCallName(name) {
		innerName, innerArgs := securityMCPInnerCall(args)
		if innerName != "" {
			return securityCallRequiresMandatoryConfirmDepth(innerName, innerArgs, ctx, depth+1)
		}
	}
	command := securityToolCommand(args)
	sqlText := securityToolSQL(args)
	cwd := ""
	if ctx != nil {
		cwd = strings.TrimSpace(ctx.WorkingDir)
	}

	// 1. 本人操作：登录、验证码、密码、密钥、付款 —— AI 不代做。
	if mandatoryNameHasToken(name, mandatoryPersonOnlyToolTokens) || mandatoryPersonOnlyCommandRe.MatchString(command) {
		return mandatoryConfirmDecision{
			Required: true,
			Category: mandatoryConfirmCategoryPersonOnly,
			Reason:   "登录、验证码、密码、密钥或付款",
		}
	}
	// 2. 删除文件或数据。
	if mandatoryNameHasToken(name, mandatoryDeleteToolTokens) ||
		mandatoryDeleteCommandRe.MatchString(command) ||
		mandatorySQLDestructiveRe.MatchString(sqlText) ||
		mandatorySQLDestructiveRe.MatchString(command) {
		return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryDelete, Reason: "删除文件或数据"}
	}
	// 3. 合并代码。
	if mandatoryNameHasToken(name, mandatoryMergeToolTokens) || mandatoryMergeCommandRe.MatchString(command) {
		return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryMerge, Reason: "合并代码"}
	}
	// 4. 推送分支。
	if mandatoryNameHasToken(name, mandatoryPushToolTokens) || mandatoryPushCommandRe.MatchString(command) {
		return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryPush, Reason: "推送分支"}
	}
	// 5. 公开部署。
	if mandatoryNameHasToken(name, mandatoryDeployToolTokens) || mandatoryDeployCommandRe.MatchString(command) {
		return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryPublicDeploy, Reason: "公开部署"}
	}
	// 6. 对外发消息 / 邮件 / IM。
	if mandatoryExternalSend(name, args, command) {
		return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryExternalSend, Reason: "对外发消息、邮件或 IM"}
	}
	// 7. 改动当前项目目录以外的内容。
	if securityToolModifiesFiles(name) {
		for _, p := range securityToolFilePaths(args) {
			if !securityPathWithinDir(cwd, p) {
				return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryOutsideProject, Reason: "改动当前项目目录以外的内容：" + strings.TrimSpace(p)}
			}
		}
	}
	if securityToolIsShell(name) {
		if paths := securityCommandPathsOutsideProject(command, cwd); len(paths) > 0 {
			return mandatoryConfirmDecision{Required: true, Category: mandatoryConfirmCategoryOutsideProject, Reason: "改动当前项目目录以外的内容：" + paths[0]}
		}
	}
	return mandatoryConfirmDecision{}
}

func mandatoryNameHasToken(name string, tokens []string) bool {
	for _, token := range tokens {
		if token != "" && strings.Contains(name, token) {
			return true
		}
	}
	return false
}

func mandatoryExternalSend(name string, args map[string]interface{}, command string) bool {
	if name == "send_file" {
		if mandatoryArgTruthy(args, "forward_to_im", "forward_im", "to_im") ||
			strings.TrimSpace(mandatoryArgString(args, "destination", "channel", "to", "recipient")) != "" {
			return true
		}
	} else if mandatoryNameHasToken(name, mandatoryExternalSendToolTokens) {
		return true
	}
	return mandatoryExternalSendCommandRe.MatchString(command)
}

func isGenericMCPToolCallName(name string) bool {
	switch name {
	case "call_mcp_tool", "mcp_call_tool", "call_mcp", "mcp_tool_call":
		return true
	}
	return false
}

// securityMCPInnerCall 从泛化 MCP 调用参数里取出内层工具名与参数。
func securityMCPInnerCall(args map[string]interface{}) (string, map[string]interface{}) {
	if len(args) == 0 {
		return "", nil
	}
	innerName := mandatoryArgString(args, "tool", "tool_name", "toolName", "mcp_tool", "server_tool")
	innerArgs := map[string]interface{}{}
	for _, key := range []string{"arguments", "args", "params", "input"} {
		raw, ok := args[key]
		if !ok || raw == nil {
			continue
		}
		switch typed := raw.(type) {
		case map[string]interface{}:
			innerArgs = typed
		case string:
			trimmed := strings.TrimSpace(typed)
			if strings.HasPrefix(trimmed, "{") {
				_ = json.Unmarshal([]byte(trimmed), &innerArgs)
			}
		}
		if len(innerArgs) > 0 {
			break
		}
	}
	if innerName == "" {
		return "", nil
	}
	return innerName, innerArgs
}

func mandatoryArgString(args map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		raw, ok := args[key]
		if !ok || raw == nil {
			continue
		}
		if value, ok := raw.(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func mandatoryArgTruthy(args map[string]interface{}, keys ...string) bool {
	for _, key := range keys {
		raw, ok := args[key]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case bool:
			if value {
				return true
			}
		case string:
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "true", "1", "yes", "on", "im", "email", "mail":
				return true
			}
		}
	}
	return false
}

// securityToolCommand 取命令类参数（bash / 终端 / PowerShell / 脚本工具）。
func securityToolCommand(args map[string]interface{}) string {
	return mandatoryArgString(args, "command", "cmd", "script", "shell_command", "powershell", "code")
}

// securityToolSQL 取数据库类参数里的 SQL 文本。
func securityToolSQL(args map[string]interface{}) string {
	return mandatoryArgString(args, "sql", "query", "statement", "command")
}

func securityToolIsShell(name string) bool {
	switch name {
	case "bash", "shell", "run_terminal", "terminal", "powershell", "pwsh", "cmd",
		"exec", "execute_command", "run_command", "run_shell", "run_in_terminal":
		return true
	}
	return strings.HasSuffix(name, "_terminal") || strings.HasPrefix(name, "bash_")
}

func securityToolModifiesFiles(name string) bool {
	if mandatoryNameHasToken(name, mandatoryDeleteToolTokens) {
		return true
	}
	for _, token := range []string{
		"write", "edit", "create", "append", "patch", "move", "rename",
		"copy", "mkdir", "chmod", "chown", "save", "upload", "extract",
		"unzip", "touch", "replace",
	} {
		if strings.Contains(name, token) {
			return true
		}
	}
	return false
}

// securityToolFilePaths 取文件类工具的目标路径参数。
func securityToolFilePaths(args map[string]interface{}) []string {
	keys := []string{
		"path", "file_path", "filepath", "file", "target", "target_path",
		"destination", "dest", "dst", "destination_path", "output_path",
		"source", "src", "source_path", "directory", "dir", "folder",
		"filename", "file_name",
	}
	var paths []string
	for _, key := range keys {
		raw, ok := args[key]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case string:
			if strings.TrimSpace(value) != "" {
				paths = append(paths, value)
			}
		case []interface{}:
			for _, item := range value {
				if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
					paths = append(paths, text)
				}
			}
		case []string:
			for _, item := range value {
				if strings.TrimSpace(item) != "" {
					paths = append(paths, item)
				}
			}
		}
	}
	return paths
}

// securityCommandPathsOutsideProject 找出会写文件系统的 shell 命令里落在
// 当前项目目录之外的路径。只读命令（git status / cat / ls）不判。
func securityCommandPathsOutsideProject(command, cwd string) []string {
	command = strings.TrimSpace(command)
	cwd = strings.TrimSpace(cwd)
	if command == "" || cwd == "" {
		return nil
	}
	if !mandatoryShellMutateCommandRe.MatchString(command) && !strings.ContainsAny(command, ">") {
		return nil
	}
	fields := strings.FieldsFunc(command, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', ';', '|', '&', '<', '>', '(', ')', ',', '=':
			return true
		}
		return false
	})
	var outside []string
	for _, raw := range fields {
		token := strings.Trim(raw, "\"'")
		if token == "" || strings.HasPrefix(token, "-") || strings.Contains(token, "://") {
			continue
		}
		lower := strings.ToLower(token)
		if lower == "/dev/null" || lower == "/dev/stdout" || lower == "/dev/stderr" || lower == "nul" {
			continue
		}
		if !securityPathLooksAbsolute(token) && !strings.Contains(strings.ReplaceAll(token, "\\", "/"), "../") {
			continue
		}
		if securityPathWithinDir(cwd, token) {
			continue
		}
		outside = append(outside, token)
	}
	return outside
}

func securityPathLooksAbsolute(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || strings.HasPrefix(p, "~") {
		return true
	}
	if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return false
}

// securityPathWithinDir 判断 p 是否位于 cwd 之内；cwd 或 p 为空时不判为
// 外部（没有可信工作目录时不能凭空推断）。
func securityPathWithinDir(cwd, p string) bool {
	cwd = strings.TrimSpace(cwd)
	p = strings.TrimSpace(p)
	if cwd == "" || p == "" {
		return true
	}
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		p = p[len("file://"):]
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	cwdAbs, err1 := filepath.Abs(cwd)
	pAbs, err2 := filepath.Abs(p)
	if err1 != nil || err2 != nil {
		return true
	}
	cwdAbs = filepath.Clean(cwdAbs)
	pAbs = filepath.Clean(pAbs)
	// Windows 盘符与目录大小写不敏感，统一小写再比归属。
	if filepath.Separator == '\\' {
		cwdAbs = strings.ToLower(cwdAbs)
		pAbs = strings.ToLower(pAbs)
	}
	rel, err := filepath.Rel(cwdAbs, pAbs)
	if err != nil {
		return true
	}
	rel = filepath.Clean(rel)
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// securityWorkingDirForOwner 取某个 owner 当前真正执行工具的工作目录，用来
// 判定「改动当前项目目录以外的内容」。
func (h *IMMessageHandler) securityWorkingDirForOwner(ownerID string) string {
	if h == nil {
		return ""
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return ""
	}
	if dir := strings.TrimSpace(h.executionProjectPathForOwner(ownerID)); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(h.projectTabWorkDirForOwner(ownerID)); dir != "" {
		return dir
	}
	return strings.TrimSpace(h.effectiveWorkingDirForUser(ownerID))
}
