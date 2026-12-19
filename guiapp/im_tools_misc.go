package guiapp

// Miscellaneous tools: MCP, skills, memory, templates, config, nickname,
// LLM provider switch, scheduled tasks, audit log, web search/fetch.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botcatalog"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/fileutil"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
	"github.com/RapidAI/CodeClaw/corelib/security"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
	"gopkg.in/yaml.v3"
)

func (h *IMMessageHandler) toolListMCPTools(args map[string]interface{}) string {
	query, _ := args["query"].(string)
	serverID, _ := args["server_id"].(string)

	// Build []mcputil.ToolEntry from both local and remote MCP sources.
	var entries []mcputil.ToolEntry

	// Local (stdio) MCP servers.
	if h.getLocalMCPManager() == nil {
		_ = h.getLocalMCPManager() // ensure
	}
	if mgr := h.getLocalMCPManager(); mgr != nil {
		for _, ts := range mgr.GetAllTools() {
			for _, t := range ts.Tools {
				entries = append(entries, mcputil.ToolEntry{
					ServerName:   ts.ServerName,
					ServerID:     ts.ServerID,
					SourceType:   "local/stdio",
					HealthStatus: "running",
					ToolName:     t.Name,
					Description:  t.Description,
					InputSchema:  t.InputSchema,
				})
			}
		}
	}

	// Remote (HTTP) MCP servers.
	if registry := h.getMCPRegistry(); registry != nil {
		for _, s := range registry.ListServers() {
			// Runtime readiness is an admission boundary, not merely a health
			// display hint. Do not let tool inventory perform a best-effort
			// network fetch for a managed server whose checked runtime sync is
			// pending or requires review.
			if h.app != nil && h.app.mcpRuntimeSyncPending(s.ID) {
				continue
			}
			tools := registry.GetServerTools(s.ID)
			for _, t := range tools {
				entries = append(entries, mcputil.ToolEntry{
					ServerName:   s.Name,
					ServerID:     s.ID,
					SourceType:   "remote/HTTP",
					HealthStatus: s.HealthStatus.String(),
					ToolName:     t.Name,
					Description:  t.Description,
					InputSchema:  t.InputSchema,
				})
			}
		}
	}

	if len(entries) == 0 {
		return "没有已注册的 MCP Server"
	}

	filtered := mcputil.FilterTools(entries, query, serverID)
	if h != nil && h.app != nil {
		botID := h.app.resolveCatalogBotIDForTool(desktopUserID, args)
		filtered = filterMCPEntriesForBotCatalog(h.app, botID, filtered)
	}
	if len(filtered) == 0 {
		return fmt.Sprintf("没有匹配的工具（共 %d 个工具已注册）", len(entries))
	}

	return mcputil.FormatToolList(filtered, query, serverID)
}

func filterMCPEntriesForBotCatalog(a *App, botID string, entries []mcputil.ToolEntry) []mcputil.ToolEntry {
	botID = strings.TrimSpace(botID)
	if a == nil || botID == "" || len(entries) == 0 {
		return entries
	}
	store, err := a.botCatalogAssignmentStore()
	if err != nil || store == nil || !store.HasAssignments(botID, botcatalog.KindMCP) {
		return entries
	}
	out := make([]mcputil.ToolEntry, 0, len(entries))
	for _, e := range entries {
		if a.botCatalogMCPAllowed(botID, e.ServerID) || a.botCatalogMCPAllowed(botID, e.ServerName) {
			out = append(out, e)
		}
	}
	return out
}

func (h *IMMessageHandler) toolCallMCPTool(args map[string]interface{}) string {
	if args == nil {
		args = map[string]interface{}{}
	}
	ownerID, explicitRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if explicitRuntimeOwner && ownerID == "" {
		return "MCP call failed: runtime owner is missing; isolated runtime will not fall back to desktop owner"
	}
	toolArgs, err := mcpToolArgumentsFromAny(args["arguments"])
	if err != nil {
		return fmt.Sprintf("arguments JSON 解析失败: %s", err.Error())
	}
	promoteMCPRoutingFields(args, toolArgs)
	args["arguments"] = toolArgs
	serverRef := strings.TrimSpace(nonEmptyStringFromAny(args["server_id"]))
	toolName := strings.TrimSpace(nonEmptyStringFromAny(args["tool_name"]))
	if isDisabledExternalCodingSessionTool(toolName) {
		return disabledExternalCodingSessionToolText(toolName)
	}
	if serverRef == "" || toolName == "" {
		return "缺少 server_id 或 tool_name 参数；server_id 支持 MCP Server 的 ID 或 Name"
	}
	if h != nil && h.app != nil {
		botID := h.app.resolveCatalogBotIDForTool(ownerID, args)
		if botID != "" && !h.app.botCatalogMCPAllowed(botID, serverRef) {
			return fmt.Sprintf("[system rejected] bot %s is not assigned MCP %s; install it in Bot Catalog first.", botID, serverRef)
		}
	}

	if builtin := h.builtinToolServerRef(serverRef); builtin != "" {
		return fmt.Sprintf("MCP 调用被拒绝: %q 是 MaClaw 内置工具，不是 MCP Server。请直接调用 %s 工具；call_mcp_tool 只允许调用外部 MCP Server。", builtin, builtin)
	}

	resolvedID, isLocal, err := h.resolveMCPServerRef(serverRef)
	if err != nil {
		return fmt.Sprintf("MCP 调用失败: %s。可先用 list_mcp_tools 查看 Name (ID)", err.Error())
	}

	// Look up the target tool's InputSchema from the tools cache for local
	// validation. If the tool is not in the cache, skip validation (graceful
	// degradation per Req 3.7).
	inputSchema := h.lookupMCPInputSchema(resolvedID, toolName, isLocal)
	toolArgs = promoteMCPNestedArgsFromCallEnvelope(args, toolArgs, inputSchema)
	args["arguments"] = toolArgs

	// Validate arguments against the InputSchema before making the RPC call.
	// Agent-driven calls must stay in the loop: return a retryable error so the
	// model can fill missing fields (for example find_person.query). The right-side
	// MCP form is only for explicit user-panel submit, not autonomous execution.
	if len(inputSchema) > 0 {
		if validationErrs := mcputil.ValidateArgs(inputSchema, toolArgs); len(validationErrs) > 0 {
			return mcpValidationErrorTextForAgentLoop(resolvedID, toolName, validationErrs)
		}
	}

	if isLocal {
		mgr := h.getLocalMCPManager()
		if mgr == nil {
			return "本地 MCP Manager 未初始化"
		}
		result, err := mgr.CallToolForOwner(ownerID, resolvedID, toolName, toolArgs)
		if err != nil {
			code, msg := mcputil.ClassifyError(err, 0, "")
			stdErr := mcputil.NewStandardError(resolvedID, toolName, code, msg)
			return mcputil.FormatForLLM(nil, stdErr)
		}
		resp, stdErr := mcputil.NormalizeResponse(resolvedID, toolName, result)
		if stdErr != nil {
			return mcputil.FormatForLLM(nil, stdErr)
		}
		return mcputil.FormatForLLM(resp, nil)
	}

	registry := h.getMCPRegistry()
	if registry == nil {
		return "MCP Registry 未初始化"
	}
	result, err := registry.CallToolForOwner(ownerID, resolvedID, toolName, toolArgs)
	if err != nil {
		code, msg := mcputil.ClassifyError(err, 0, "")
		stdErr := mcputil.NewStandardError(resolvedID, toolName, code, msg)
		return mcputil.FormatForLLM(nil, stdErr)
	}
	resp, stdErr := mcputil.NormalizeResponse(resolvedID, toolName, result)
	if stdErr != nil {
		return mcputil.FormatForLLM(nil, stdErr)
	}
	return mcputil.FormatForLLM(resp, nil)
}

func (h *IMMessageHandler) builtinToolServerRef(serverRef string) string {
	candidate := strings.TrimSpace(serverRef)
	if candidate == "" {
		return ""
	}
	if h.registry != nil {
		if registered, ok := h.registry.Get(candidate); ok && registered != nil && (registered.Category == ToolCategoryBuiltin || registered.Category == ToolCategoryNonCode) {
			return candidate
		}
	}
	if coretool.IsBuiltinToolName(candidate) {
		return candidate
	}
	return ""
}

func (h *IMMessageHandler) toolSearchSkillHub(args map[string]interface{}) string {
	query, _ := args["query"].(string)
	if query == "" {
		return "缺少 query 参数"
	}

	// Use the unified HubClient.SearchAllFiltered() which searches allowed sources
	// (SkillHub + ClawHub + GitHub) through a single code path. This ensures
	// the LLM tool call sees the same results as the GUI/TUI search panels.
	//
	// Resolve the SkillHub base URL from HubCenter (same as SkillHubClient).
	// If resolution fails, SearchAllFiltered still queries ClawHub and GitHub.
	hubURL := ""
	if h.app != nil {
		hubURL = NewSkillMarketClient(h.app).baseURL()
	}
	searcher := NewSkillSearcher(NewSkillMarketClient(h.app))
	results, err := searcher.SearchAll(context.Background(), query)
	degradedNote := ""
	if err != nil {
		if d, ok := AsSearchDegraded(err); ok {
			degradedNote = d.Error()
		} else {
			return err.Error()
		}
	}
	if len(results) == 0 {
		if degradedNote != "" {
			return fmt.Sprintf("在 SkillHub/ClawHub/GitHub 上均未找到与 %q 相关的 Skill（且搜索不完整：%s）", query, degradedNote)
		}
		if cskill.LooksLikeDownloadSearchQuery(query) {
			return fmt.Sprintf("在 SkillHub/ClawHub/GitHub 上均未找到与 %q 相关的 Skill。\n优先建议：通用 HTTP/PDF 下载请直接使用 download_file 或 web_fetch(save_path=...)，无需安装 Hub 下载 skill。", query)
		}
		return fmt.Sprintf("在 SkillHub/ClawHub/GitHub 上均未找到与 %q 相关的 Skill", query)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("找到 %d 个 Skill：\n", len(results)))
	if degradedNote != "" {
		b.WriteString("⚠️ " + degradedNote + "\n")
		b.WriteString("（部分源失败，结果可能不完整；空结果不等于「无匹配 skill」）\n")
	}
	if cskill.LooksLikeDownloadSearchQuery(query) {
		b.WriteString("优先建议：通用 HTTP/PDF 下载用内置 download_file / web_fetch(save_path=...)，不要为简单下载安装 ClawHub wget/curl/Paper Fetch。\n")
	}
	for _, r := range results {
		caution := ""
		if cskill.LooksLikeGenericDownloadSkill(r.Name, r.Description) {
			caution = " [caution: generic download — prefer download_file]"
		}
		switch r.Source {
		case "skillhub", "skillmarket":
			b.WriteString(fmt.Sprintf("- [SkillHub] ID: %s | %s: %s (trust: %s, downloads: %d)%s\n  安装: manage_skill(action=\"install\", skill_id=\"%s\", hub_url=\"%s\")\n",
				r.ID, r.Name, r.Description, r.TrustLevel, r.Downloads, caution, r.ID, hubURL))
		case "clawhub":
			b.WriteString(fmt.Sprintf("- [ClawHub] ID: %s | %s: %s (downloads: %d)%s\n  安装: manage_skill(action=\"install\", skill_id=\"%s\", hub_url=\"%s\")\n",
				r.ID, r.Name, r.Description, r.Downloads, caution, r.ID, cskill.ClawHubMirrorURL))
		case "github":
			b.WriteString(fmt.Sprintf("- [GitHub] %s: %s (repo: %s)%s\n  安装: manage_skill(action=\"install\", skill_id=\"%s\", hub_url=\"github\", install_ref=%q)\n",
				r.Name, r.Description, r.RepoURL, caution, r.Name, r.InstallRef))
		default:
			b.WriteString(fmt.Sprintf("- [%s] %s: %s%s\n", r.Source, r.Name, r.Description, caution))
		}
	}
	return b.String()
}

// toolInstallSkillZipPath installs a skill from a local zip through the same
// dialog-free import core ImportNLSkillZip uses: unzip → security scan →
// compensating commit. No network download is involved.
func (h *IMMessageHandler) toolInstallSkillZipPath(zipPath string) string {
	if h == nil || h.app == nil {
		return "manage_skill failed: app not initialized"
	}
	if _, err := os.Stat(zipPath); err != nil {
		return fmt.Sprintf("zip 文件不存在: %s", zipPath)
	}
	if err := h.app.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "source": "zip", "zip_path": zipPath}); err != nil {
		return err.Error()
	}
	name, err := h.app.importNLSkillZipPath(zipPath)
	if err != nil {
		return fmt.Sprintf("本地 zip 安装失败: %s", err.Error())
	}
	if strings.TrimSpace(name) == "" {
		return "本地 zip 安装未返回 Skill 名称，请用 action=\"list\" 确认结果。"
	}
	return fmt.Sprintf("已从本地 zip 安装 Skill %q（来源: %s）。可用 action=\"info\" 查看参数契约。", name, filepath.Base(zipPath))
}

// toolInstallSkillDirPath registers a local directory as an external skill
// scan root after validation — the same binding the settings panel uses.
// The directory itself is never copied; skills load from it in place.
func (h *IMMessageHandler) toolInstallSkillDirPath(dirPath string) string {
	if h == nil || h.app == nil {
		return "manage_skill failed: app not initialized"
	}
	if err := h.app.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "source": "local", "dir_path": dirPath}); err != nil {
		return err.Error()
	}
	count, err := h.app.AddExternalSkillDir(dirPath)
	if err != nil {
		return fmt.Sprintf("注册本地 Skill 目录失败: %s", err.Error())
	}
	return fmt.Sprintf("已注册外部 Skill 目录 %s（含 %d 个 Skill）。扫描后可用 action=\"list\" 查看。", dirPath, count)
}

func (h *IMMessageHandler) toolInstallSkillHub(args map[string]interface{}) string {
	// Local sources short-circuit the hub flow: a local zip goes through the
	// same unzip → scan → compensating commit transaction ImportNLSkillZip
	// uses, a local directory is registered as an external scan root. Both
	// normalize to the "local" source in clientsecurity (no network involved).
	zipPath := strings.TrimSpace(stringVal(args, "zip_path"))
	if zipPath != "" {
		args["source"] = "zip"
		return h.toolInstallSkillZipPath(zipPath)
	}
	dirPath := strings.TrimSpace(stringVal(args, "dir_path"))
	if dirPath != "" {
		args["source"] = "local"
		return h.toolInstallSkillDirPath(dirPath)
	}
	skillID, _ := args["skill_id"].(string)
	hubURL, _ := args["hub_url"].(string)
	if skillID == "" {
		return "缺少 skill_id 参数（Hub 安装传 skill_id + hub_url/source；本地安装传 zip_path 或 dir_path）"
	}
	if hubURL == "" {
		return "缺少 hub_url 参数"
	}

	if h.getSkillExecutor() == nil {
		return "Skill Executor 未初始化"
	}
	if h.app != nil {
		if err := ensureSkillEvolutionMutationAdmission(h.app, skillID); err != nil {
			return "Skill 安装已阻断: " + err.Error()
		}
		if err := cskill.CheckEvolutionCompensationQueue(); err != nil {
			return "Skill 安装已阻断: 补偿队列不可用: " + err.Error()
		}
		h.getSkillExecutor().suspendStatusOverlayPersistence()
		defer h.getSkillExecutor().resumeStatusOverlayPersistence()
	}

	runtimePlatform := consumeRuntimePlatformFromToolArgs(args)
	installPolicyOwnerID, explicitRuntimeOwner := h.toolArgsOrCurrentRuntimePolicyOwnerState(args)
	if installPolicyOwnerID == "" && explicitRuntimeOwner {
		return "Skill 安装失败: runtime owner is missing; isolated runtime will not fall back to desktop owner"
	}

	// Determine effective source and check permission before downloading.
	var effectiveSource string
	switch {
	case strings.EqualFold(hubURL, "github"):
		effectiveSource = "github"
	case strings.Contains(hubURL, "clawhub") || strings.Contains(hubURL, "clawhub-mirror"):
		effectiveSource = "clawhub"
	default:
		effectiveSource = "skillhub"
	}
	guardArgs := map[string]interface{}{"action": "install", "source": effectiveSource, "skill_id": skillID, "hub_url": hubURL, "install_ref": args["install_ref"]}
	if h.app != nil {
		if ok, reason := h.app.enforceHubSecurityAppPolicy("manage_skill", guardArgs); !ok {
			return reason
		}
	}
	if h.app != nil && !h.app.IsSkillSourceAllowed(effectiveSource) {
		allowed := h.app.GetAllowedSkillSources()
		return fmt.Sprintf("来源 '%s' 已被管理策略禁止。当前允许的来源: %v", effectiveSource, allowed)
	}

	ctx := context.Background()
	var entry *corelib.NLSkillEntry
	var err error
	var sourceLabel string
	var stagingDir string // non-empty when files were extracted to staging

	switch {
	case strings.EqualFold(hubURL, "github"):
		installRef, _ := args["install_ref"].(string)
		if installRef == "" {
			return "GitHub Skill 安装缺少 install_ref 参数"
		}
		entry, err = cskill.DefaultHubClient().DownloadGitHub(ctx, installRef)
		sourceLabel = "GitHub"

	case strings.Contains(hubURL, "clawhub") || strings.Contains(hubURL, "clawhub-mirror"):
		stagingDir, err = cskill.PrepareStagingDir(skillID)
		if err != nil {
			return fmt.Sprintf("创建临时目录失败: %s", err.Error())
		}
		entry, err = cskill.DefaultHubClient().DownloadClawHubWithOptions(ctx, skillID, cskill.ClawHubDownloadOptions{TargetDir: stagingDir, Source: "clawhub"})
		sourceLabel = "ClawHub"

	default:
		// If skill_id is in publisher.name format, resolve to internal UUID first
		// via the by-skill-id endpoint, then use UUID for file-based install.
		resolvedSkillID := skillID
		if cskill.IsValidSkillID(skillID) {
			resolved, resolveErr := cskill.DefaultHubClient().DownloadBySkillID(ctx, hubURL, skillID, "")
			if resolveErr == nil && resolved != nil && resolved.HubSkillID != "" {
				resolvedSkillID = resolved.HubSkillID // use internal UUID for InstallToDir
				log.Printf("[skill-install] resolved skill_id %s → UUID %s", skillID, resolvedSkillID)
			} else if resolveErr != nil {
				log.Printf("[skill-install] DownloadBySkillID(%s) failed, using original ID: %v", skillID, resolveErr)
			}
		}

		if h.getSkillHubClient() == nil {
			h.ensureSkillHubClient()
		}
		if h.getSkillHubClient() == nil {
			return "SkillHub 客户端未初始化"
		}
		// Prepare staging directory for file-backed skills.
		stagingDir, err = cskill.PrepareStagingDir(resolvedSkillID)
		if err != nil {
			return fmt.Sprintf("创建临时目录失败: %s", err.Error())
		}
		// Download and extract files to staging dir (not final location).
		entry, err = h.getSkillHubClient().InstallToDir(ctx, resolvedSkillID, hubURL, stagingDir)
		sourceLabel = "SkillHub"
	}

	if err != nil {
		cskill.CleanupStaging(stagingDir)
		return fmt.Sprintf("安装失败 (%s): %s", sourceLabel, err.Error())
	}
	if entry == nil {
		cskill.CleanupStaging(stagingDir)
		return fmt.Sprintf("安装失败 (%s): SkillHub 返回空结果", sourceLabel)
	}
	if h.app == nil {
		cskill.CleanupStaging(stagingDir)
		return "Skill 安装失败: 缺少可持久化事务上下文"
	}
	existingInstall := h.app.installedSkillForInstall(entry)
	if existingInstall != nil && skillInstallAlreadyCurrent(existingInstall, entry) {
		cskill.CleanupStaging(stagingDir)
		return fmt.Sprintf("Skill「%s」已是最新版本，无需重复安装。", entry.Name)
	}
	if existingInstall == nil && h.app.skillNameAlreadyRegistered(entry.Name) {
		cskill.CleanupStaging(stagingDir)
		return fmt.Sprintf("Skill 安装被拒绝：名称 %q 已被其它身份占用", entry.Name)
	}
	var installScanReport *cskill.ScanReport

	// Security review: pattern scan plus optional agent scan; policy decides whether findings block.
	// Developer mode records scan findings but never blocks installation.
	{
		// Determine the directory to scan: staging dir if available, else entry.SkillDir.
		scanDir := stagingDir
		if scanDir == "" {
			scanDir = entry.SkillDir
		}

		var scanReport *cskill.ScanReport
		if !h.app.isRiskGuardrailOffMode() {
			scanner := NewSkillSecurityScanner(h.app, nil)
			scanReport = scanner.ScanInstallStaged(ctx, entry, scanDir, func(status string) {
				log.Printf("[skill-install] %s: %s", entry.Name, status)
			})
			installScanReport = scanReport
		}

		platform := runtimePlatform
		if strings.TrimSpace(platform) == "" {
			if loopCtx := h.runtimeLoopContextForOwner(installPolicyOwnerID); loopCtx != nil {
				platform = runtimePlatformFromLoopContext(loopCtx)
			}
		}
		action, recordedWithoutChannel := h.skillInstallDecidedAction(scanReport, effectiveSource, platform, installPolicyOwnerID)
		switch action {
		case security.PolicyDeny:
			cskill.CleanupStaging(stagingDir)
			level, summary := skillInstallReportLevelSummary(scanReport)
			if h.getAuditLog() != nil {
				_ = h.getAuditLog().Log(security.AuditEntry{
					Timestamp:    time.Now(),
					Action:       security.AuditActionHubSkillReject,
					ToolName:     "hub_skill_install",
					RiskLevel:    level,
					PolicyAction: security.PolicyDeny,
					Result:       fmt.Sprintf("pre-install policy blocked skill %s: %s", entry.Name, summary),
				})
			}
			return FormatScanReportForUser(scanReport, entry.Name) +
				"\n" + localizedSkillInstallBlockedMessage(h.skillConfirmLang(), entry.Name, true)
		case security.PolicyAsk:
			confirmCtx := context.Background()
			if loopCtx := h.runtimeLoopContextForOwner(installPolicyOwnerID); loopCtx != nil {
				var cancel context.CancelFunc
				confirmCtx, cancel = loopCtx.Context()
				defer cancel()
			}

			confirmed := h.confirmRiskSkillInstall(
				confirmCtx, entry.Name, hubURL, scanReport.FinalLevel, skillInstallRiskFactors(scanReport), platform, installPolicyOwnerID,
			)

			if !confirmed {
				cskill.CleanupStaging(stagingDir) // reject → clean up staging
				if h.getAuditLog() != nil {
					_ = h.getAuditLog().Log(security.AuditEntry{
						Timestamp:    time.Now(),
						Action:       security.AuditActionHubSkillReject,
						ToolName:     "hub_skill_install",
						RiskLevel:    scanReport.FinalLevel,
						PolicyAction: security.PolicyDeny,
						Result:       fmt.Sprintf("user rejected skill %s: %s", entry.Name, scanReport.Summary),
					})
				}
				return FormatScanReportForUser(scanReport, entry.Name) +
					"\n" + localizedSkillInstallRejectedMessage(h.skillConfirmLang(), entry.Name)
			}

			// User confirmed override.
			if h.getAuditLog() != nil {
				_ = h.getAuditLog().Log(security.AuditEntry{
					Timestamp:    time.Now(),
					Action:       security.AuditActionHubSkillInstall,
					ToolName:     "hub_skill_install",
					RiskLevel:    scanReport.FinalLevel,
					PolicyAction: security.PolicyUserOverride,
					Result:       fmt.Sprintf("user confirmed skill %s, scanned_by=%s, level=%s", entry.Name, scanReport.ScannedBy, scanReport.FinalLevel),
				})
			}
		default:
			if recordedWithoutChannel && h.getAuditLog() != nil {
				_ = h.getAuditLog().Log(security.AuditEntry{
					Timestamp:    time.Now(),
					Action:       security.AuditActionHubSkillInstall,
					ToolName:     "hub_skill_install",
					RiskLevel:    scanReport.FinalLevel,
					PolicyAction: security.PolicyAudit,
					Result:       fmt.Sprintf("no confirmation channel; recorded skill %s and allowed by current policy: %s", entry.Name, scanReport.Summary),
				})
			}
		}
	}

	// All file-backed and config-only installs use the App-owned shared
	// transaction. Normalization runs while staged; if it changes package
	// files, regenerate the integrity manifest before publication.
	if stagingDir != "" {
		var stagedManifest *cskill.PackageManifest
		stagedManifest, err = cskill.ReadPackageManifest(stagingDir)
		if err != nil {
			cskill.CleanupStaging(stagingDir)
			return fmt.Sprintf("安装失败（包完整性清单不可读）: %s", err.Error())
		}
		if stagedManifest != nil {
			if verifyErr := cskill.VerifyPackageIntegrity(stagingDir, stagedManifest); verifyErr != nil {
				cskill.CleanupStaging(stagingDir)
				return fmt.Sprintf("安装失败（包完整性校验不通过）: %s", verifyErr.Error())
			}
		}
		entry = h.app.normalizeInstalledSkill(entry)
		if stagedManifest != nil {
			manifestID := firstNonEmpty(entry.SkillID, entry.HubSkillID, entry.Name)
			manifestVersion := firstNonEmpty(entry.Version, entry.HubVersion)
			regenerated, genErr := cskill.GeneratePackageManifest(stagingDir, manifestID, manifestVersion)
			if genErr != nil {
				cskill.CleanupStaging(stagingDir)
				return fmt.Sprintf("安装失败（重新生成完整性清单）: %s", genErr.Error())
			}
			if writeErr := cskill.WritePackageManifest(stagingDir, regenerated); writeErr != nil {
				cskill.CleanupStaging(stagingDir)
				return fmt.Sprintf("安装失败（写入完整性清单）: %s", writeErr.Error())
			}
		}
		compat := cskill.AssessRunnerCompatibility(entry, cskill.RunnerBackendGUI)
		if !compat.Runnable && len(entry.Steps) > 0 {
			entry.Status = "needs_review"
			if strings.TrimSpace(entry.LastError) == "" {
				entry.LastError = "install precheck: " + cskill.FormatRunnerCompatReport(compat)
			}
			log.Printf("[skill-install] marked %s needs_review: %s", entry.Name, entry.LastError)
		}
		requestID := fmt.Sprintf("evo_im_tool_install_%d", time.Now().UnixNano())
		var commitErr error
		if existingInstall == nil {
			commitErr = h.app.commitStagedSkillInstall(ctx, entry, stagingDir, effectiveSource, installScanReport, requestID, skillEvolutionConfigRevision(h.app))
		} else {
			commitErr = h.app.commitStagedSkillInstallWithExisting(ctx, entry, stagingDir, effectiveSource, installScanReport, requestID, skillEvolutionConfigRevision(h.app), existingInstall)
		}
		if commitErr != nil {
			return "Skill 安装失败: " + commitErr.Error()
		}
		go h.app.installSkillDepsIfMissing(entry.SkillDir, entry.Name)
	} else {
		if existingInstall != nil {
			entry.Name = existingInstall.Name
		}
		if err := h.app.commitNLSkillDefinitionAfterAdmission(ctx, *entry, "install", "skill:definition_installed", true, "im_tool_"+effectiveSource, installScanReport); err != nil {
			return "Skill 安装失败: " + err.Error()
		}
	}

	// Auto-run: default to true unless explicitly set to false.
	autoRun := true
	if v, ok := args["auto_run"]; ok {
		switch val := v.(type) {
		case bool:
			autoRun = val
		case string:
			autoRun = strings.EqualFold(val, "true")
		}
	}

	lang := h.skillConfirmLang()
	var b strings.Builder
	b.WriteString(localizedSkillInstallSuccessSummary(lang, entry.Name, entry.Description, hubURL, entry.TrustLevel))
	if report := cskill.AssessRunnerCompatibility(entry, cskill.RunnerBackendGUI); len(report.Warnings) > 0 || !report.Runnable {
		b.WriteString("\n\n")
		b.WriteString(cskill.FormatRunnerCompatReport(report))
		if report.SuggestedAlt != "" {
			b.WriteString("\nHint: " + report.SuggestedAlt)
		}
	}

	if autoRun {
		// Do not auto-run skills that install precheck demoted to needs_review
		// (e.g. GUI-unsupported step actions). Agent should use download_file etc.
		if normalizeSkillEntryStatus(entry.Status) == skillEntryStatusNeedsReview {
			b.WriteString("\n\nAuto-run skipped: skill status is needs_review after runner compatibility precheck.")
			if report := cskill.AssessRunnerCompatibility(entry, cskill.RunnerBackendGUI); report.SuggestedAlt != "" {
				b.WriteString(" Prefer " + report.SuggestedAlt + ".")
			}
			return b.String()
		}
		runArgs := buildRunSkillArgs(args)
		if shouldSkipInstructionOnlyInstallAutoRun(entry, runArgs) {
			b.WriteString("\n\nAuto-run skipped: this Skill is instruction-only and no concrete user task context was provided, so running it now would generate a script from the documentation alone.\n")
			b.WriteString(fmt.Sprintf("Run it with the original request, for example: manage_skill(action=\"run\", name=\"%s\", user_prompt=\"<original user request>\")", entry.Name))
			return b.String()
		}
		b.WriteString(localizedSkillInstallAutoRunStarting(lang, entry.Name))
		// Pass user-supplied run arguments (input, output, args, etc.) to the
		// skill runner so the auto-run after install actually has the parameters
		// the user intended. Previously this passed nil, causing skills that
		// require parameters to fail on auto-run every time.
		h.ensureSkillRunner()
		runner := h.getSkillRunner()
		if runner == nil {
			b.WriteString("Skill Runner 未初始化")
			return b.String()
		}
		consumeRuntimePolicyOwnerIDFromToolArgs(args)
		runID, err := runner.StartRunForInstalledEntry(installPolicyOwnerID, *entry, runArgs)
		if err != nil {
			b.WriteString(fmt.Sprintf("执行启动失败: %s", err.Error()))
		} else {
			waitDuration := normalizeSkillRunWaitSeconds(args["wait_seconds"])
			status, statusErr := waitForSkillRunnerSnapshot(context.Background(), h.getSkillRunner(), runID, waitDuration)
			if statusErr != nil {
				b.WriteString(fmt.Sprintf("已启动（run_id=%s），但读取状态失败: %s", runID, statusErr.Error()))
			} else {
				appendSkillRunSummary(&b, status, runID)
			}
		}
	} else {
		b.WriteString(localizedSkillInstallRunHint(lang, entry.Name))
	}

	return b.String()
}

func shouldSkipInstructionOnlyInstallAutoRun(entry *corelib.NLSkillEntry, runArgs map[string]interface{}) bool {
	return isInstructionOnlySkillEntry(entry) && !hasInstallAutoRunUserContext(runArgs)
}

func hasInstallAutoRunUserContext(runArgs map[string]interface{}) bool {
	return runArgMapHasContent(runArgs)
}

func runArgHasContent(value interface{}) bool {
	return runArgValueHasContent("", value)
}

func runArgValueHasContent(key string, value interface{}) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return false
		}
		if cskill.CanonicalRunVarKey(key) == "args" {
			if strings.HasPrefix(trimmed, "[") {
				return false
			}
			var parsed map[string]interface{}
			if json.Unmarshal([]byte(trimmed), &parsed) == nil {
				return runArgMapHasContent(parsed)
			}
			if strings.HasPrefix(trimmed, "{") {
				return false
			}
		}
		return true
	case map[string]interface{}:
		return runArgMapHasContent(typed)
	case map[string]string:
		converted := make(map[string]interface{}, len(typed))
		for key, value := range typed {
			converted[key] = value
		}
		return runArgMapHasContent(converted)
	case []interface{}:
		if cskill.CanonicalRunVarKey(key) == "args" {
			return false
		}
		for _, item := range typed {
			if runArgHasContent(item) {
				return true
			}
		}
		return false
	case []string:
		if cskill.CanonicalRunVarKey(key) == "args" {
			return false
		}
		for _, item := range typed {
			if strings.TrimSpace(item) != "" {
				return true
			}
		}
		return false
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed)) != ""
	}
}

func runArgMapHasContent(values map[string]interface{}) bool {
	for key, value := range values {
		if installAutoRunContextSelectorKey(key) {
			continue
		}
		if runArgValueHasContent(key, value) {
			return true
		}
	}
	return false
}

func installAutoRunContextSelectorKey(key string) bool {
	key = cskill.CanonicalRunVarKey(key)
	if cskill.IsManageSkillRunnerControlKey(key) {
		return true
	}
	switch key {
	case "operation", "mode", "step", "steps", "output", "output_path", "output_file", "format", "source",
		"env", "extra_env", "environment", "working_dir", "language", "runtime_language", "timeout",
		"max_attempts", "verification_mode", "register_policy", "expected_artifacts", "save_as_skill":
		return true
	default:
		return false
	}
}

// stringVal extracts a string value from a map, returning "" if the key is
// missing or not a string. Delegates to the shared agentruntime helper.
func stringVal(m map[string]interface{}, key string) string {
	return agentruntime.StringMapValue(m, key)
}

// patchRecord represents a single patch applied to a skill definition file.
type patchRecord struct {
	Timestamp string `json:"timestamp"`
	Find      string `json:"find"`
	Replace   string `json:"replace"`
	Reason    string `json:"reason,omitempty"`
}

// commitIMSkillDefinitionPatch is the single durable write boundary for IM
// patch operations. The definition bytes, authoritative config entry,
// routing index, patch history and strict audit all participate in one
// compensating transaction; callers must not write any of them directly.
func (h *IMMessageHandler) commitIMSkillDefinitionPatch(ctx context.Context, target *corelib.NLSkillEntry, defPath, defFormat string, original, modified []byte, patch patchRecord) error {
	if h == nil || h.app == nil || h.app.skillExecutor == nil {
		return fmt.Errorf("Skill Executor is not initialized")
	}
	if target == nil || strings.TrimSpace(target.Name) == "" {
		return fmt.Errorf("skill target is required")
	}
	if strings.TrimSpace(defPath) == "" || !filepath.IsAbs(defPath) {
		return fmt.Errorf("skill definition path must be absolute")
	}
	if strings.TrimSpace(defFormat) == "" {
		return fmt.Errorf("skill definition format is required")
	}
	// Parse the post-image before entering the transaction so malformed or
	// identity-changing patches cannot alter config or create a queue record.
	sf, err := cskill.ParseSkillDefinitionFile(modified, defFormat)
	if err != nil {
		return fmt.Errorf("patched skill definition is invalid; refused to save: %w", err)
	}
	name := strings.TrimSpace(sf.Name)
	if name == "" {
		name = target.Name
	}
	if !strings.EqualFold(name, target.Name) {
		return fmt.Errorf("patched skill definition changes skill name from %q to %q", target.Name, name)
	}
	status := strings.TrimSpace(sf.Status)
	if status == "" {
		status = target.Status
		if status == "" {
			status = "active"
		}
	}
	steps := make([]corelib.NLSkillStep, 0, len(sf.Steps))
	for _, step := range sf.Steps {
		steps = append(steps, skillYAMLStepToEntryStep(step))
	}
	candidate := importedSkillEntryFromDefinition(sf, target.Name, status, target.SkillDir, steps, defPath)
	if candidate == nil {
		return fmt.Errorf("failed to construct patched skill entry")
	}
	cskill.NormalizeSkillForRunner(candidate)

	patchPath := filepath.Join(target.SkillDir, ".patches.json")
	if !filepath.IsAbs(patchPath) {
		return fmt.Errorf("patch history path must be absolute")
	}
	// Serialize the final definition/patch-history/index/audit transaction with
	// every other Skill writer. All parsing and policy checks above stay outside
	// this boundary; from the pre-image snapshot onward the lock prevents a
	// stale registry/sidecar state from being committed.
	h.app.skillExecutor.suspendStatusOverlayPersistence()
	defer h.app.skillExecutor.resumeStatusOverlayPersistence()
	h.app.installMutex.Lock()
	defer h.app.installMutex.Unlock()
	patchBefore, patchExists, err := readPatchHistorySnapshot(patchPath)
	if err != nil {
		return fmt.Errorf("read patch history before commit: %w", err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if normalizeSkillEntryStatus(target.Status) == skillEntryStatusActive {
		if err := ensureSkillEvolutionMutationAdmission(h.app, target.Name); err != nil {
			return err
		}
	}
	h.app.ensureRemoteInfra()
	requestID := fmt.Sprintf("evo_patch_%d", time.Now().UnixNano())
	ctx = cskill.WithEvolutionRequestMetadata(ctx, requestID, 1)
	configRevision := skillEvolutionConfigRevision(h.app)
	startData := map[string]string{
		"skill": target.Name, "action": "patch", "decision": "pending", "via": "im_patch",
		"request_id": requestID, "attempt": "1", "config_revision": configRevision,
		"schema_version": "2", "evidence_mode": "none",
	}
	if err := cskill.RecordEvolutionEventStrict("skill:definition_patch_started", startData, "desktop"); err != nil {
		return fmt.Errorf("patch audit preflight failed: %w", err)
	}

	committer := &cskill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry { return h.app.skillExecutor.loadSkills() },
		SkillSaver: func(skills []corelib.NLSkillEntry) error {
			return h.app.skillExecutor.withSkillListMutate(func() error { return h.app.skillExecutor.saveSkills(skills) })
		},
		RollbackSkillSaver: func(skills []corelib.NLSkillEntry) error {
			return h.app.skillExecutor.withSkillListMutate(func() error { return h.app.skillExecutor.restoreSkillsSnapshot(skills) })
		},
		EntryMerger: mergeIMPatchedSkillDefinitionEntry,
		DefinitionWriterWithCompensation: func(_ *corelib.NLSkillEntry, record *cskill.EvolutionCompensationRecord) error {
			currentDefinition, err := os.ReadFile(defPath)
			if err != nil {
				return err
			}
			if !bytes.Equal(currentDefinition, original) {
				return fmt.Errorf("skill definition changed concurrently; patch was not applied")
			}
			if err := fileutil.AtomicWriteFile(defPath, modified, 0644); err != nil {
				return err
			}
			currentPatch, currentPatchExists, err := readPatchHistorySnapshot(patchPath)
			if err != nil {
				return err
			}
			if currentPatchExists != patchExists || !bytes.Equal(currentPatch, patchBefore) {
				return fmt.Errorf("patch history changed concurrently; patch was not applied")
			}
			patchData, err := buildPatchHistoryBytes(target.SkillDir, patch)
			if err != nil {
				return err
			}
			if err := fileutil.AtomicWriteFile(patchPath, patchData, 0644); err != nil {
				return err
			}
			return record.SetFileSnapshotPostImage(patchPath, patchData, true)
		},
		CompensationMutator: func(record *cskill.EvolutionCompensationRecord) {
			record.SetFileSnapshots([]cskill.EvolutionFileSnapshot{{
				Path: patchPath, Exists: patchExists,
				BackupB64: base64.StdEncoding.EncodeToString(patchBefore),
			}})
		},
		IndexRefresher: func() error { return h.app.refreshSkillIndexesAfterMutationChecked(target.Name) },
		RollbackIndexRefresher: func() error {
			return h.app.refreshSkillIndexesAfterRollbackChecked(target.Name, h.app.skillExecutor.loadSkills())
		},
		FinalAuditor: func(event string, data map[string]string) error {
			return cskill.RecordEvolutionEventStrict(event, data, "desktop")
		},
		ConfigRevision: configRevision,
	}
	result := committer.Commit(ctx, target.Name, candidate, "skill:definition_patched", map[string]string{
		"skill": target.Name, "action": "patch", "via": "im_patch", "find": patch.Find,
		"request_id": requestID, "attempt": "1", "config_revision": configRevision,
		"schema_version": "2", "evidence_mode": "none",
	})
	if result.State != "committed" || result.CleanupStatus != "clear" {
		return fmt.Errorf("skill patch not committed: %s", result.FailureReason)
	}
	return nil
}

// mergeIMPatchedSkillDefinitionEntry applies every definition-owned field
// parsed from skill.yaml while preserving stable identity and runtime usage
// counters maintained by the executor.
func mergeIMPatchedSkillDefinitionEntry(dst, src *corelib.NLSkillEntry) {
	if dst == nil || src == nil {
		return
	}
	identity := cskill.CloneNLSkillEntry(dst)
	updated := cskill.CloneNLSkillEntry(src)
	if identity != nil {
		updated.SkillID = identity.SkillID
		updated.Name = identity.Name
		updated.DirName = identity.DirName
		updated.CreatedAt = identity.CreatedAt
		updated.Source = identity.Source
		updated.SourceProject = identity.SourceProject
		updated.ExperienceDomain = identity.ExperienceDomain
		updated.HubSkillID = identity.HubSkillID
		updated.HubVersion = identity.HubVersion
		updated.TrustLevel = identity.TrustLevel
		updated.Publisher = identity.Publisher
		updated.SkillDir = identity.SkillDir
		updated.UsageCount = identity.UsageCount
		updated.SuccessCount = identity.SuccessCount
		updated.FailureCount = identity.FailureCount
		updated.WorkaroundCount = identity.WorkaroundCount
		updated.LastUsedAt = identity.LastUsedAt
		updated.LastError = identity.LastError
		updated.RepairAttemptCount = identity.RepairAttemptCount
		updated.LastRepairAt = identity.LastRepairAt
		updated.RepairHistory = identity.RepairHistory
		updated.OptimizationCount = identity.OptimizationCount
		updated.LastOptimizedAt = identity.LastOptimizedAt
		updated.DiscoveredFrom = identity.DiscoveredFrom
		updated.SolidificationCandidates = identity.SolidificationCandidates
		updated.TotalTokensCost = identity.TotalTokensCost
	}
	*dst = *updated
}

func readPatchHistorySnapshot(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, err
}

func buildPatchHistoryBytes(skillDir string, record patchRecord) ([]byte, error) {
	patchesPath := filepath.Join(skillDir, ".patches.json")
	data, exists, err := readPatchHistorySnapshot(patchesPath)
	if err != nil {
		return nil, err
	}
	var records []patchRecord
	if exists {
		if jsonErr := json.Unmarshal(data, &records); jsonErr != nil {
			return nil, fmt.Errorf("parse patch history: %w", jsonErr)
		}
	}
	records = append(records, record)
	return json.MarshalIndent(records, "", "  ")
}

// toolPatchSkill performs a targeted find-and-replace on a skill's YAML/JSON
// definition file. It validates the result before entering the shared
// definition/config/index/audit transaction and records patch history as a
// compensatable sidecar.
func (h *IMMessageHandler) toolPatchSkill(args map[string]interface{}) string {
	skillName := stringVal(args, "skill_name")
	if skillName == "" {
		return "缺少 skill_name 参数"
	}

	// Dispatch by mode: "text" (default, find-and-replace) or "step" (structured).
	mode := stringVal(args, "mode")
	if mode == "" {
		mode = "text"
	}

	switch mode {
	case "step":
		return h.toolPatchSkillStructured(skillName, args)
	case "text":
		return h.toolPatchSkillText(skillName, args)
	default:
		return fmt.Sprintf("未知 patch mode: %q（支持: text/step）", mode)
	}
}

func (h *IMMessageHandler) toolPatchSkillText(skillName string, args map[string]interface{}) string {
	find := stringVal(args, "find")
	if find == "" {
		return "text patch requires find"
	}
	replaceStr := stringVal(args, "replace")
	reason := stringVal(args, "reason")

	exec := h.getSkillExecutor()
	if exec == nil {
		return "Skill Executor is not initialized"
	}

	skills := exec.loadSkills()

	var target *corelib.NLSkillEntry
	for i := range skills {
		if skills[i].MatchesName(skillName) {
			target = &skills[i]
			break
		}
	}
	if target == nil {
		return fmt.Sprintf("skill %q not found", skillName)
	}
	if target.SkillDir == "" {
		return fmt.Sprintf("skill %q has no backing directory", skillName)
	}

	defPath, defFormat := findSkillDefinitionFile(target.SkillDir)
	if defPath == "" {
		return fmt.Sprintf("skill definition not found in %s", target.SkillDir)
	}

	content, err := os.ReadFile(defPath)
	if err != nil {
		return fmt.Sprintf("read skill definition failed: %s", err.Error())
	}

	count := strings.Count(string(content), find)
	if count == 0 {
		return fmt.Sprintf("no match found in skill definition: %q", find)
	}
	if count > 1 {
		return fmt.Sprintf("ambiguous match: found %d occurrences of %q", count, find)
	}

	modified := strings.Replace(string(content), find, replaceStr, 1)
	if validationErr := validateSkillFileContent([]byte(modified), defFormat); validationErr != "" {
		return fmt.Sprintf("patched skill definition is invalid; refused to save: %s", validationErr)
	}

	// Skill ID immutability protection: reject patches that modify or remove the id field.
	if target.SkillID != "" {
		if idChanged := checkSkillIDChanged([]byte(modified), target.SkillID); idChanged != "" {
			return idChanged
		}
	}

	if err := h.commitIMSkillDefinitionPatch(context.Background(), target, defPath, defFormat, content, []byte(modified), patchRecord{
		Timestamp: time.Now().Format(time.RFC3339),
		Find:      find,
		Replace:   replaceStr,
		Reason:    reason,
	}); err != nil {
		return err.Error()
	}

	log.Printf("[skill-patch] patched %s in %s", skillName, defPath)

	return fmt.Sprintf("skill %q patched successfully", skillName)
}

// toolPatchSkillStructured performs a structured modification of a specific
// step field in the skill definition. This is more robust than text-level
// find-and-replace because it operates on the parsed YAML structure, not
// raw text — immune to formatting differences (indentation, quoting).
func (h *IMMessageHandler) toolPatchSkillStructured(skillName string, args map[string]interface{}) string {
	exec := h.getSkillExecutor()
	if exec == nil {
		return "Skill Executor is not initialized"
	}

	skills := exec.loadSkills()

	var target *corelib.NLSkillEntry
	for i := range skills {
		if skills[i].MatchesName(skillName) {
			target = &skills[i]
			break
		}
	}
	if target == nil {
		return fmt.Sprintf("skill %q not found", skillName)
	}
	if target.SkillDir == "" {
		return fmt.Sprintf("skill %q has no backing directory", skillName)
	}

	defPath, defFormat := findSkillDefinitionFile(target.SkillDir)
	if defPath == "" {
		return fmt.Sprintf("structured patch requires skill.yaml or skill.yml in %s", target.SkillDir)
	}

	content, err := os.ReadFile(defPath)
	if err != nil {
		return fmt.Sprintf("read skill definition failed: %s", err.Error())
	}

	var doc map[string]interface{}
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return fmt.Sprintf("parse skill.yaml/skill.yml failed: %s", err.Error())
	}

	stepIdxRaw, ok := args["step_index"]
	if !ok {
		return "structured patch requires step_index"
	}
	stepIdx := 0
	switch v := stepIdxRaw.(type) {
	case float64:
		stepIdx = int(v)
	case int:
		stepIdx = v
	case string:
		fmt.Sscanf(v, "%d", &stepIdx)
	default:
		return fmt.Sprintf("invalid step_index type: %T", stepIdxRaw)
	}

	field := stringVal(args, "field")
	if field == "" {
		return "structured patch requires field"
	}
	value := stringVal(args, "value")
	reason := stringVal(args, "reason")

	stepsRaw, ok := doc["steps"]
	if !ok {
		return fmt.Sprintf("%s has no steps field", filepath.Base(defPath))
	}
	steps, ok := stepsRaw.([]interface{})
	if !ok {
		return fmt.Sprintf("%s steps field has invalid format", filepath.Base(defPath))
	}
	if stepIdx < 0 || stepIdx >= len(steps) {
		return fmt.Sprintf("step_index %d out of range (steps=%d)", stepIdx, len(steps))
	}
	step, ok := steps[stepIdx].(map[string]interface{})
	if !ok {
		return fmt.Sprintf("step %d has invalid format", stepIdx)
	}

	paramsFields := map[string]bool{"command": true, "working_dir": true, "timeout": true}
	if paramsFields[field] {
		params, ok := step["params"].(map[string]interface{})
		if !ok {
			params = make(map[string]interface{})
			step["params"] = params
		}
		oldValue := fmt.Sprintf("%v", params[field])
		params[field] = value
		log.Printf("[skill-patch-step] step %d params.%s: %q -> %q", stepIdx, field, oldValue, value)
	} else {
		oldValue := fmt.Sprintf("%v", step[field])
		step[field] = value
		log.Printf("[skill-patch-step] step %d .%s: %q -> %q", stepIdx, field, oldValue, value)
	}

	var modified []byte
	modified, err = yaml.Marshal(doc)
	if err != nil {
		return fmt.Sprintf("serialize skill definition failed: %s", err.Error())
	}
	if validationErr := validateSkillFileContent(modified, defFormat); validationErr != "" {
		return fmt.Sprintf("patched skill definition is invalid: %s", validationErr)
	}

	// Skill ID immutability protection
	if target.SkillID != "" {
		if idChanged := checkSkillIDChanged(modified, target.SkillID); idChanged != "" {
			return idChanged
		}
	}

	if err := h.commitIMSkillDefinitionPatch(context.Background(), target, defPath, defFormat, content, modified, patchRecord{
		Timestamp: time.Now().Format(time.RFC3339),
		Find:      fmt.Sprintf("step[%d].%s", stepIdx, field),
		Replace:   value,
		Reason:    reason,
	}); err != nil {
		return err.Error()
	}

	log.Printf("[skill-patch-step] patched %s step %d field %s in %s", skillName, stepIdx, field, defPath)

	return fmt.Sprintf("skill %q step %d field %s updated to %q", skillName, stepIdx, field, value)
}

// toolSkillPatchHistory returns the patch history for a skill from .patches.json.
func (h *IMMessageHandler) toolSkillPatchHistory(args map[string]interface{}) string {
	skillName := stringVal(args, "skill_name")
	if skillName == "" {
		return "缺少 skill_name 参数"
	}

	exec := h.getSkillExecutor()
	if exec == nil {
		return "Skill Executor 未初始化"
	}

	skills := exec.loadSkills()

	var target *corelib.NLSkillEntry
	for i := range skills {
		if skills[i].MatchesName(skillName) {
			target = &skills[i]
			break
		}
	}
	if target == nil {
		return fmt.Sprintf("未找到 Skill「%s」", skillName)
	}
	if target.SkillDir == "" {
		return fmt.Sprintf("Skill「%s」没有关联的目录", skillName)
	}

	patchesPath := filepath.Join(target.SkillDir, ".patches.json")
	data, err := os.ReadFile(patchesPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Sprintf("Skill「%s」没有 patch 历史记录", skillName)
		}
		return fmt.Sprintf("读取 patch 历史失败: %s", err.Error())
	}

	var records []patchRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return fmt.Sprintf("解析 patch 历史失败: %s", err.Error())
	}

	if len(records) == 0 {
		return fmt.Sprintf("Skill「%s」没有 patch 历史记录", skillName)
	}

	// Return in reverse chronological order.
	var b strings.Builder
	b.WriteString(fmt.Sprintf("=== Skill「%s」Patch 历史（共 %d 条）===\n", skillName, len(records)))
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		b.WriteString(fmt.Sprintf("\n[%s]\n", r.Timestamp))
		b.WriteString(fmt.Sprintf("  find:    %s\n", r.Find))
		b.WriteString(fmt.Sprintf("  replace: %s\n", r.Replace))
		if r.Reason != "" {
			b.WriteString(fmt.Sprintf("  reason:  %s\n", r.Reason))
		}
	}
	return b.String()
}

// findSkillDefinitionFile locates the skill definition file in a skill directory.
// Returns the path and format ("yaml" or "json"), or empty strings if not found.
func findSkillDefinitionFile(skillDir string) (string, string) {
	for _, candidate := range []struct {
		name   string
		format string
	}{
		{name: "skill.yaml", format: "yaml"},
		{name: "skill.yml", format: "yaml"},
	} {
		defPath := filepath.Join(skillDir, candidate.name)
		if _, err := os.Stat(defPath); err == nil {
			return defPath, candidate.format
		}
	}
	return "", ""
}

// validateSkillFileContent checks that the given content is valid YAML or JSON
// depending on the format. Returns an empty string on success, or an error
// description on failure.
func validateSkillFileContent(data []byte, format string) string {
	switch format {
	case "yaml":
		if _, err := cskill.ParseSkillDefinitionFile(data, format); err != nil {
			return fmt.Sprintf("skill definition validation failed: %s", err.Error())
		}
	default:
		return fmt.Sprintf("unknown file format: %s", format)
	}
	return ""
}

// toolUploadSkill uploads a local skill to SkillMarket.
func (h *IMMessageHandler) toolUploadSkill(args map[string]interface{}) string {
	name := stringVal(args, "name")
	if name == "" {
		return "缺少 name 参数（要上传的 Skill 名称）"
	}

	// Pre-upload portability gate (runs before the usage/quality gate so the
	// agent can fix path/completeness problems and retry). This auto-fixes safe
	// absolute paths in place ({baseDir}/$HOME), then reports any remaining
	// machine-specific absolute paths or missing bundled files. Skipped when
	// force=true so the agent can override after reviewing.
	force := false
	if v, ok := args["force"]; ok {
		switch val := v.(type) {
		case bool:
			force = val
		case string:
			force = strings.EqualFold(val, "true")
		}
	}

	if !force {
		// Force-refresh the skill scanner cache before upload pre-checks.
		// Stale cache data (up to 10 minutes old) can reference old file
		// paths (e.g., scripts/run.js when the actual file is scripts/run.py),
		// causing false "Missing bundled files" errors during upload preflight.
		if exec := h.getSkillExecutor(); exec != nil {
			exec.invalidateSkillCache()
		}
		// Pre-upload portability gate runs first so the agent fixes path /
		// completeness problems before the usage/quality checks.
		if gate := h.runUploadPortabilityGate(name); gate != "" {
			return gate
		}
		// Ensure skill has a valid skill_id before upload.
		// Auto-generates from uploader email + skill name if not declared.
		if idErr := h.ensureSkillIDForUpload(name); idErr != "" {
			return idErr
		}
		if exec := h.getSkillExecutor(); exec != nil {
			skills := exec.loadSkills()
			for _, s := range skills {
				if s.MatchesName(name) {
					if s.UsageCount < 2 {
						return fmt.Sprintf("Skill「%s」尚未经过充分测试（使用 %d 次）。建议先执行几次确认可用后再上传。如需强制上传，请传入 force=true", name, s.UsageCount)
					}
					if s.SuccessCount == 0 {
						return fmt.Sprintf("Skill「%s」从未成功执行过（使用 %d 次，成功 0 次）。建议先修复后再上传。如需强制上传，请传入 force=true", name, s.UsageCount)
					}
					break
				}
			}
		}
	}

	submissionID, err := h.appUploadNLSkillToMarket(name)
	if err != nil {
		return fmt.Sprintf("上传失败: %s", err.Error())
	}
	return fmt.Sprintf("Skill「%s」已上传到 SkillMarket，提交 ID: %s", name, submissionID)
}

// toolUploadSkillSuite packages several installed Skills as one distributable
// Suite. The model may pass names as a JSON array (or a comma-separated string
// for compatibility); the App performs the same outbound quality/security
// gates used by single-Skill uploads.
func (h *IMMessageHandler) toolUploadSkillSuite(args map[string]interface{}) string {
	var names []string
	switch v := args["names"].(type) {
	case []interface{}:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				names = append(names, strings.TrimSpace(s))
			}
		}
	case []string:
		names = append(names, v...)
	case string:
		for _, s := range strings.Split(v, ",") {
			if strings.TrimSpace(s) != "" {
				names = append(names, strings.TrimSpace(s))
			}
		}
	}
	if len(names) == 0 {
		if legacy := strings.TrimSpace(stringVal(args, "name")); legacy != "" {
			for _, s := range strings.Split(legacy, ",") {
				if strings.TrimSpace(s) != "" {
					names = append(names, strings.TrimSpace(s))
				}
			}
		}
	}
	if len(names) < 2 {
		return "至少需要 names 中的两个本地 Skill 才能创建 Suite"
	}
	force := false
	if v, ok := args["force"].(bool); ok {
		force = v
	} else if v, ok := args["force"].(string); ok {
		force = strings.EqualFold(strings.TrimSpace(v), "true")
	}
	suiteName := stringVal(args, "suite_name")
	if !force {
		for _, name := range names {
			if gate := h.runUploadPortabilityGate(name); gate != "" {
				return fmt.Sprintf("Suite 上传前 Skill「%s」检查失败: %s", name, gate)
			}
			if idErr := h.ensureSkillIDForUpload(name); idErr != "" {
				return idErr
			}
		}
	}
	id, err := h.app.UploadSkillSuite(names, suiteName, force)
	if err != nil {
		return fmt.Sprintf("Suite 上传失败: %s", err.Error())
	}
	return fmt.Sprintf("Skill Suite「%s」已上传到 SkillMarket，提交 ID: %s（成员 %d 个）", firstNonEmpty(suiteName, strings.Join(names, " + ")), id, len(names))
}

// runUploadPortabilityGate runs the shared pre-upload portability preflight on
// the real skill directory. It returns a non-empty agent-readable message that
// must be returned to the agent (instead of uploading) when the skill is not
// portable; it returns "" when the skill is safe to upload. Auto-fixes are
// persisted to disk and indexes are refreshed so the fixed definition is used.
func (h *IMMessageHandler) runUploadPortabilityGate(name string) string {
	skillDir := h.resolveManagedSkillDir(name)
	if skillDir == "" {
		// No directory-backed skill (e.g. learned/crafted in-config skill);
		// nothing to sanitize. Let the normal upload path handle it.
		return ""
	}
	if h.app != nil {
		if h.app.skillExecutor != nil {
			h.app.skillExecutor.suspendStatusOverlayPersistence()
			defer h.app.skillExecutor.resumeStatusOverlayPersistence()
		}
		h.app.installMutex.Lock()
		defer h.app.installMutex.Unlock()
	}

	// Snapshot for rollback so a failed security scan after auto-fix cannot
	// leave the skill dir in a partially-modified state.
	snapshotDir, cleanupSnapshot, snapErr := snapshotSkillDirForRollback(skillDir)
	if snapErr != nil {
		return fmt.Sprintf("上传前可移植性检查失败（无法创建快照）: %s", snapErr.Error())
	}
	defer cleanupSnapshot()

	result, err := cskill.PrepareSkillForUpload(skillDir)
	if err != nil {
		if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
			return fmt.Sprintf("上传前可移植性检查失败: %s；回滚失败: %v", err.Error(), restoreErr)
		}
		return fmt.Sprintf("上传前可移植性检查失败: %s", err.Error())
	}

	// If auto-fix rewrote files, verify the writeback still passes the
	// install-grade security scan; roll back and report if not.
	if len(result.AutoFixed) > 0 {
		if scanErr := h.scanManagedSkillWriteback(skillDir, name); scanErr != nil {
			if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
				return fmt.Sprintf("可移植性自动修复后安全扫描未通过: %s；回滚失败: %v", scanErr.Error(), restoreErr)
			}
			return fmt.Sprintf("可移植性自动修复触发安全扫描拦截，已回滚改动: %s", scanErr.Error())
		}
		if h.app == nil {
			if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
				return fmt.Sprintf("可移植性自动修复缺少事务上下文；回滚失败: %v", restoreErr)
			}
			return "可移植性自动修复缺少事务上下文，已回滚改动"
		}
		if indexErr := h.app.refreshSkillIndexesAfterMutationChecked(name); indexErr != nil {
			if restoreErr := h.restoreManagedSkillDirAndIndex(skillDir, snapshotDir, name); restoreErr != nil {
				return fmt.Sprintf("可移植性自动修复后索引刷新失败: %s；回滚失败: %v", indexErr.Error(), restoreErr)
			}
			return fmt.Sprintf("可移植性自动修复后索引刷新失败，已回滚改动: %s", indexErr.Error())
		}
	}

	if !result.Portable() {
		// Do NOT rollback auto-fixed changes — they are correct and should persist.
		// Only report the remaining BlockingPaths/MissingFiles for the agent to fix.
		// (Rollback only happens above when the security scan rejects the auto-fix.)
		// Drop .bak files left by the fixer so packages stay clean when upload is still blocked.
		cleanupPortabilityBackupFiles(skillDir)
		return cskill.FormatUploadPreflight(result)
	}
	cleanupPortabilityBackupFiles(skillDir)
	return ""
}

func cleanupPortabilityBackupFiles(skillDir string) {
	for _, name := range []string{"skill.yaml.bak", "skill.yml.bak", "skill.json.bak", "skill.md.bak", "SKILL.md.bak"} {
		_ = os.Remove(filepath.Join(skillDir, name))
	}
}

// resolveManagedSkillDir resolves the on-disk directory of a registered skill
// by name, falling back to PrimarySkillsDir/<name>. Returns "" when no
// directory-backed skill is found.
func (h *IMMessageHandler) resolveManagedSkillDir(name string) string {
	if exec := h.getSkillExecutor(); exec != nil {
		for _, s := range exec.loadSkills() {
			if s.MatchesName(name) && strings.TrimSpace(s.SkillDir) != "" {
				return s.SkillDir
			}
		}
	}
	if primaryDir, err := cskill.PrimarySkillsDir(); err == nil {
		candidate := filepath.Join(primaryDir, name)
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

// ensureSkillIDForUpload ensures the skill has a valid skill_id before upload.
// If the skill doesn't have one, it is auto-generated from the uploader's email
// and the skill name, then persisted to skill.yaml.
// Returns an agent-readable error message if id generation fails, or "" on success.
func (h *IMMessageHandler) ensureSkillIDForUpload(name string) string {
	exec := h.getSkillExecutor()
	if exec == nil {
		return ""
	}
	var target *corelib.NLSkillEntry
	for _, s := range exec.loadSkills() {
		if s.MatchesName(name) {
			cp := s
			target = &cp
			break
		}
	}
	if target == nil {
		return "" // skill not found — let the upload path report the proper error
	}

	// Already has a valid skill_id — nothing to do
	if target.SkillID != "" && cskill.IsValidSkillID(target.SkillID) {
		return ""
	}

	// Skill ID generation writes the authoritative definition. Serialize that
	// write with installs/patches and keep a pre-image so a checked index
	// publication failure cannot leave a durable YAML change that the runtime
	// cannot route.
	var snapshotDir string
	var cleanupSnapshot func()
	if h.app != nil {
		if h.app.skillExecutor != nil {
			h.app.skillExecutor.suspendStatusOverlayPersistence()
			defer h.app.skillExecutor.resumeStatusOverlayPersistence()
		}
		h.app.installMutex.Lock()
		defer h.app.installMutex.Unlock()
	}
	if strings.TrimSpace(target.SkillDir) != "" {
		var snapshotErr error
		snapshotDir, cleanupSnapshot, snapshotErr = snapshotSkillDirForRollback(target.SkillDir)
		if snapshotErr != nil {
			return fmt.Sprintf("Skill ID 生成失败：无法创建回滚快照: %s", snapshotErr.Error())
		}
		defer cleanupSnapshot()
	}

	// Get uploader email from config
	uploaderEmail := ""
	if h.app != nil {
		cfg, err := h.app.LoadConfig()
		if err == nil {
			uploaderEmail = cfg.RemoteEmail
		}
	}

	skillID, err := cskill.EnsureSkillIDBeforeUpload(target, uploaderEmail)
	if err != nil {
		if snapshotDir != "" {
			if restoreErr := restoreSkillDirFromSnapshot(target.SkillDir, snapshotDir); restoreErr != nil {
				return fmt.Sprintf("Skill ID 生成失败: %s；回滚失败: %v", err.Error(), restoreErr)
			}
		}
		return fmt.Sprintf("Skill ID 生成失败: %s\n\n"+
			"请在 skill.yaml 中手动声明 id 字段（格式: publisher.skill-name，如 myname.%s）。\n"+
			"id 一旦上传将与你的账户绑定，不可更改。",
			err.Error(), cskill.SanitizeSkillNameForID(name))
	}

	// Publish the new identity through the checked index boundary. If that
	// fails, restore both the definition and derived indexes before returning.
	if h.app != nil {
		if indexErr := h.app.refreshSkillIndexesAfterMutationChecked(name); indexErr != nil {
			if snapshotDir == "" {
				return fmt.Sprintf("Skill ID 已生成但索引刷新失败: %s", indexErr.Error())
			}
			if restoreErr := h.restoreManagedSkillDirAndIndex(target.SkillDir, snapshotDir, name); restoreErr != nil {
				return fmt.Sprintf("Skill ID 索引刷新失败: %s；回滚失败: %v", indexErr.Error(), restoreErr)
			}
			return fmt.Sprintf("Skill ID 索引刷新失败，已回滚改动: %s", indexErr.Error())
		}
	}

	log.Printf("[upload] skill %q assigned id %q", name, skillID)
	return ""
}

// checkSkillIDChanged verifies that a modified skill definition did not change
// or remove the skill_id field. Returns a non-empty error message if the id was
// tampered with, or "" if the id is preserved.
// Only checks top-level "id:" lines (no leading whitespace) to avoid matching
// nested fields like step params that might contain "id:".
func checkSkillIDChanged(modifiedContent []byte, originalID string) string {
	content := string(modifiedContent)
	for _, line := range strings.Split(content, "\n") {
		// Only match top-level id field (no leading whitespace)
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "id:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, "id:"))
		value = strings.Trim(value, `"'`)
		if value == "" {
			// id field present but empty value
			return fmt.Sprintf("错误：patch 后 skill id 值为空（原 id: %s）。"+
				"skill id 不可删除。", originalID)
		}
		if !strings.EqualFold(value, originalID) {
			return fmt.Sprintf("错误：skill id 不可修改（当前 id: %s，patch 后变为: %s）。"+
				"如果需要更换 id，请创建新 skill 并迁移。", originalID, value)
		}
		return "" // id field found and matches
	}
	// id field not found in modified content — it was removed
	return fmt.Sprintf("错误：patch 后 skill id 字段丢失（原 id: %s）。"+
		"skill id 不可删除。请确保 patch 保留 id 字段。", originalID)
}

// toolValidateSkill validates a skill for portability issues and optionally auto-fixes them.
func (h *IMMessageHandler) toolValidateSkill(args map[string]interface{}) string {
	name := stringVal(args, "name")
	if name == "" {
		return "缺少 name 参数（要验证的 Skill 名称）"
	}

	autoFix, _ := args["auto_fix"].(bool)

	// Resolve skill directory from name using the skill executor (same pattern as packageSkillForMarket).
	skillDir := ""
	if h.getSkillExecutor() != nil {
		for _, s := range h.getSkillExecutor().loadSkills() {
			if s.Name == name {
				skillDir = s.SkillDir
				break
			}
		}
	}

	// Fallback: check PrimarySkillsDir/<name> if executor didn't find it or SkillDir was empty.
	if skillDir == "" {
		primaryDir, err := cskill.PrimarySkillsDir()
		if err == nil {
			candidate := filepath.Join(primaryDir, name)
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
				skillDir = candidate
			}
		}
	}

	if skillDir == "" {
		return fmt.Sprintf("skill %q not found. Use manage_skill(action=\"list\") to see installed skills", name)
	}

	// Initial validation.
	report, err := cskill.ValidateSkillPortability(skillDir)
	if err != nil {
		return fmt.Sprintf("验证失败: %s", err.Error())
	}

	if !autoFix {
		return cskill.FormatPortabilityReport(report)
	}
	if h.app != nil {
		if h.app.skillExecutor != nil {
			h.app.skillExecutor.suspendStatusOverlayPersistence()
			defer h.app.skillExecutor.resumeStatusOverlayPersistence()
		}
		h.app.installMutex.Lock()
		defer h.app.installMutex.Unlock()
	}

	snapshotDir, cleanupSnapshot, snapshotErr := snapshotSkillDirForRollback(skillDir)
	if snapshotErr != nil {
		return fmt.Sprintf("automatic repair snapshot failed: %s\n\n%s", snapshotErr.Error(), cskill.FormatPortabilityReport(report))
	}
	defer cleanupSnapshot()

	changes, fixErr := cskill.AutoFixPortability(skillDir)
	if fixErr != nil {
		if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
			return fmt.Sprintf("automatic repair failed: %s; rollback failed: %v\n\n%s", fixErr.Error(), restoreErr, cskill.FormatPortabilityReport(report))
		}
		return fmt.Sprintf("automatic repair failed and changes were rolled back: %s\n\n%s", fixErr.Error(), cskill.FormatPortabilityReport(report))
	}

	// Re-validate and run install-grade security scan before keeping writeback.
	finalReport, revalidateErr := cskill.ValidateSkillPortability(skillDir)
	if revalidateErr != nil {
		if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
			return fmt.Sprintf("repair re-validation failed: %s; rollback failed: %v\n\n%s", revalidateErr.Error(), restoreErr, cskill.FormatPortabilityChanges(changes))
		}
		return fmt.Sprintf("repair re-validation failed and changes were rolled back: %s\n\n%s", revalidateErr.Error(), cskill.FormatPortabilityChanges(changes))
	}
	if scanErr := h.scanManagedSkillWriteback(skillDir, name); scanErr != nil {
		if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
			return fmt.Sprintf("repair blocked by security scan: %s; rollback failed: %v\n\n%s", scanErr.Error(), restoreErr, cskill.FormatPortabilityChanges(changes))
		}
		return fmt.Sprintf("repair blocked by security scan and changes were rolled back: %s\n\n%s", scanErr.Error(), cskill.FormatPortabilityChanges(changes))
	}
	if h.app == nil {
		if restoreErr := restoreSkillDirFromSnapshot(skillDir, snapshotDir); restoreErr != nil {
			return fmt.Sprintf("repair lacks transaction context: rollback failed: %v\n\n%s", restoreErr, cskill.FormatPortabilityChanges(changes))
		}
		return "repair lacks transaction context; changes were rolled back\n\n" + cskill.FormatPortabilityChanges(changes)
	}
	if indexErr := h.app.refreshSkillIndexesAfterMutationChecked(name); indexErr != nil {
		if restoreErr := h.restoreManagedSkillDirAndIndex(skillDir, snapshotDir, name); restoreErr != nil {
			return fmt.Sprintf("repair index refresh failed: %s; rollback failed: %v\n\n%s", indexErr.Error(), restoreErr, cskill.FormatPortabilityChanges(changes))
		}
		return fmt.Sprintf("repair index refresh failed and changes were rolled back: %s\n\n%s", indexErr.Error(), cskill.FormatPortabilityChanges(changes))
	}
	var b strings.Builder
	b.WriteString(cskill.FormatPortabilityChanges(changes))
	b.WriteByte('\n')
	b.WriteString(cskill.FormatPortabilityReport(finalReport))
	return b.String()
}

// restoreManagedSkillDirAndIndex restores a portability auto-fix snapshot and
// then rebuilds the derived routing index from the authoritative pre-image.
// A successful directory restore without a successful index restore is still
// an incomplete transaction and must remain visible to the caller.
func (h *IMMessageHandler) restoreManagedSkillDirAndIndex(skillDir, snapshotDir, name string) error {
	if err := restoreSkillDirFromSnapshot(skillDir, snapshotDir); err != nil {
		return err
	}
	if h == nil || h.app == nil {
		return nil
	}
	var restored []corelib.NLSkillEntry
	if exec := h.getSkillExecutor(); exec != nil {
		restored = exec.loadSkills()
	}
	return h.app.refreshSkillIndexesAfterRollbackChecked(name, restored)
}

func snapshotSkillDirForRollback(skillDir string) (string, func(), error) {
	if strings.TrimSpace(skillDir) == "" {
		return "", func() {}, fmt.Errorf("skill directory is empty")
	}
	parent := filepath.Dir(skillDir)
	snapshotDir, err := os.MkdirTemp(parent, ".skill-rollback-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(snapshotDir) }
	if err := copyDirContents(skillDir, snapshotDir); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return snapshotDir, cleanup, nil
}

func restoreSkillDirFromSnapshot(skillDir, snapshotDir string) error {
	if strings.TrimSpace(skillDir) == "" || strings.TrimSpace(snapshotDir) == "" {
		return fmt.Errorf("skill directory and snapshot directory are required")
	}
	if err := os.RemoveAll(skillDir); err != nil {
		return err
	}
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return err
	}
	return copyDirContents(snapshotDir, skillDir)
}

func (h *IMMessageHandler) scanManagedSkillWriteback(skillDir, skillName string) error {
	entry, err := loadImportedSkillEntry(skillDir)
	if err != nil {
		return fmt.Errorf("reload repaired skill: %w", err)
	}
	if strings.TrimSpace(entry.Name) == "" {
		entry.Name = skillName
	}
	entry.SkillDir = skillDir
	if h != nil && h.app != nil && h.app.isRiskGuardrailOffMode() {
		h.app.logSkillInstallSecurityEvent(
			security.AuditActionHubSkillUpdate,
			"manage_skill_autofix",
			security.RiskLow,
			security.PolicyAllow,
			fmt.Sprintf("risk guardrails off allowed skill autofix writeback for %s", entry.Name),
		)
		return nil
	}
	scanner := cskill.NewSecurityScanner(nil)
	report := scanner.ScanInstallStaged(context.Background(), entry, skillDir, func(status string) {
		if h != nil && h.app != nil {
			h.app.log(fmt.Sprintf("[manage_skill] security scan %s: %s", entry.Name, status))
		}
	})
	if report == nil {
		if h != nil && h.app != nil && !h.app.skillInstallMissingScanShouldBlock() {
			h.app.logSkillInstallSecurityEvent(
				security.AuditActionHubSkillUpdate,
				"manage_skill_autofix",
				security.RiskCritical,
				security.PolicyAudit,
				fmt.Sprintf("skill autofix writeback allowed for %s even though scan report was missing", entry.Name),
			)
			return nil
		}
		return fmt.Errorf("security scan produced no report")
	}
	if h != nil && h.app != nil && h.app.skillInstallUnattendedShouldBlock(report) {
		h.app.logSkillInstallSecurityEvent(
			security.AuditActionHubSkillReject,
			"manage_skill_autofix",
			report.FinalLevel,
			security.PolicyDeny,
			fmt.Sprintf("skill autofix writeback rejected for %s: %s", entry.Name, report.Summary),
		)
		return fmt.Errorf("level=%s summary=%s", report.FinalLevel, report.Summary)
	}
	if h != nil && h.app != nil && report.NeedsUserReview() {
		h.app.logSkillInstallSecurityEvent(
			security.AuditActionHubSkillUpdate,
			"manage_skill_autofix",
			report.FinalLevel,
			security.PolicyAudit,
			fmt.Sprintf("skill autofix writeback recorded risk for %s and allowed by current policy: %s", entry.Name, report.Summary),
		)
	}
	if err := writeSkillScanCacheForInstalledEntry(entry, report); err != nil {
		return fmt.Errorf("write skill scan cache: %w", err)
	}
	return nil
}
func (h *IMMessageHandler) toolParallelExecute(args map[string]interface{}) string {
	return "[system rejected] parallel_execute is disabled for external coding sessions. Coding tasks must run through the internal CodingSubAgent."
}

func formatQueuedSessionResultLine(key string, sr SessionResult) string {
	status := sr.Status.String()
	skipped := isQueuedSessionSkipped(sr)
	if skipped {
		status = "skipped"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("- %s: tool=%s status=%s", key, sr.Tool, status))
	if sr.SessionID != "" {
		b.WriteString(fmt.Sprintf(" session=%s", sr.SessionID))
	}
	if sr.Error != "" {
		label := "error"
		value := sr.Error
		if skipped {
			label = "reason"
			value = queuedSessionSkipReason(sr)
		}
		b.WriteString(fmt.Sprintf(" %s=%s", label, value))
	}
	return b.String()
}

func queuedSessionSkipReason(sr SessionResult) string {
	const prefix = "skipped:"
	errorText := strings.TrimSpace(sr.Error)
	if strings.HasPrefix(strings.ToLower(errorText), prefix) {
		return strings.TrimSpace(errorText[len(prefix):])
	}
	return errorText
}

// ---------------------------------------------------------------------------
// 本机直接操作工具 (bash, read_file, write_file, list_directory)
// ---------------------------------------------------------------------------

const (
	bashMinTimeout     = 240
	bashDefaultTimeout = corelib.DefaultAgentTimeoutSec
	// An omitted timeout still dies in minutes. An explicit timeout may cover
	// a goal that keeps one process running for days. PDF work keeps the old
	// 10-minute default when the caller does not set a timeout.
	bashMaxTimeout          = corelib.MaxLongRunTimeoutSec
	bashPDFTimeout          = 600
	craftToolDefaultTimeout = 90
	craftToolMaxTimeout     = 300
	craftToolPDFTimeout     = 180
	readFileMaxLines        = 200
	writeFileMaxSize        = 1 << 20 // 1 MB
)

func looksLikePDFRelatedWork(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	hints := []string{
		"pdf", ".pdf", "pandoc", "wkhtmltopdf", "weasyprint", "reportlab", "pdfkit",
		"markdown to pdf", "markdown->pdf", "markdown 转 pdf", "markdown转pdf",
		"生成 pdf", "生成pdf", "转 pdf", "转pdf", "导出 pdf", "导出pdf",
	}
	for _, hint := range hints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

func resolveBashTimeout(args map[string]interface{}, command string) int {
	timeout := bashDefaultTimeout
	explicit := false
	if t, ok := args["timeout"].(float64); ok && t > 0 {
		timeout = int(t)
		explicit = true
	}
	if !explicit && looksLikePDFRelatedWork(command) {
		timeout = bashPDFTimeout
	}
	if timeout < bashMinTimeout {
		timeout = bashMinTimeout
	}
	if timeout > bashMaxTimeout {
		timeout = bashMaxTimeout
	}
	return timeout
}

func resolveCraftToolTimeout(args map[string]interface{}, task string) int {
	timeout := craftToolDefaultTimeout
	explicit := false
	// Skill YAML decodes a bare number into int. A JSON tool call uses
	// float64. Both are the caller's script allowance. After the route
	// deadline, that allowance is the cap still applied to the script.
	if t, ok := cskill.SkillParamSeconds(args, "timeout"); ok && t > 0 {
		timeout = t
		explicit = true
	}
	if !explicit && looksLikePDFRelatedWork(task) {
		timeout = craftToolPDFTimeout
	}
	if timeout > craftToolMaxTimeout {
		timeout = craftToolMaxTimeout
	}
	return timeout
}

// resolvePath resolves a path, expanding ~ and making relative paths relative
// to the effective user working directory. When p is empty, returns that base.
func resolvePath(p string) string {
	return resolvePathWithBase(p, corelib.EffectiveWorkspaceDir())
}

func resolvePathWithBase(p, base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = corelib.EffectiveWorkspaceDir()
	}
	if p == "" {
		return filepath.Clean(base)
	}
	p = corelib.ExpandHomePath(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// resolveDownloadSavePath sanitizes a relative save_path, resolves against base,
// and rejects absolute paths that escape the session workbench.
// Returns (absPath, errMsg). errMsg non-empty means the caller should return it.
func resolveDownloadSavePath(savePath, base string) (string, string) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = corelib.EffectiveWorkspaceDir()
	}
	savePath = strings.TrimSpace(savePath)
	if savePath == "" {
		return "", "缺少 save_path"
	}
	expanded := corelib.ExpandHomePath(savePath)
	if !filepath.IsAbs(expanded) {
		savePath = sanitizeDownloadSavePath(savePath)
	} else {
		savePath = expanded
	}
	abs := resolvePathWithBase(savePath, base)
	if !pathContainedInBase(abs, base) {
		return "", fmt.Sprintf("save_path 必须位于工作目录内: workdir=%s path=%s", base, abs)
	}
	return abs, ""
}

// sanitizeDownloadSavePath cleans a user/agent-provided relative save path:
// drops ".." segments and sanitizes each component. Absolute paths should be
// handled by resolveDownloadSavePath instead.
func sanitizeDownloadSavePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return p
	}
	// Normalize separators then sanitize each component.
	p = strings.ReplaceAll(p, "\\", "/")
	parts := strings.Split(p, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			// Drop parent traversal segments in relative save paths.
			continue
		}
		out = append(out, sanitizeDownloadFileName(part))
	}
	if len(out) == 0 {
		return "download.bin"
	}
	return strings.Join(out, string(filepath.Separator))
}

// downloadFileNameFromURL derives a safe local filename from a URL.
// Uses net/url + path.Base (slash paths) so Windows filepath.Base is not applied
// to "https://host/a/b.pdf" (which has no '\' and would return the whole URL).
func downloadFileNameFromURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "download.bin"
	}
	if u, err := url.Parse(rawURL); err == nil {
		scheme := strings.ToLower(u.Scheme)
		if scheme == "http" || scheme == "https" || scheme == "ftp" {
			name := pathpkg.Base(strings.TrimSuffix(u.Path, "/"))
			if name == "" || name == "." || name == "/" {
				return "download.bin"
			}
			return sanitizeDownloadFileName(name)
		}
	}
	// Fallback for non-URL / relative strings.
	s := strings.TrimSpace(strings.SplitN(rawURL, "?", 2)[0])
	if i := strings.Index(s, "#"); i >= 0 {
		s = s[:i]
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return sanitizeDownloadFileName(s)
}

// sanitizeDownloadFileName strips path separators and Windows-illegal characters
// from a URL-derived basename so download_file never writes outside workdir.
func sanitizeDownloadFileName(name string) string {
	name = strings.TrimSpace(name)
	// Use slash-based basename first: filepath.Base treats "a:b.pdf" as a drive
	// relative path on Windows and would drop the "a" segment.
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if name == "" || name == "." {
		return "download.bin"
	}
	// Replace characters illegal on Windows and awkward on all platforms.
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch r {
		case '<', '>', ':', '"', '|', '?', '*', '/', '\\':
			b.WriteByte('_')
		default:
			if r < 32 {
				b.WriteByte('_')
				continue
			}
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	out = strings.Trim(out, " .")
	if out == "" || out == "." || out == ".." {
		return "download.bin"
	}
	// Cap extreme lengths (NTFS max component ~255).
	if len(out) > 200 {
		ext := filepath.Ext(out)
		base := strings.TrimSuffix(out, ext)
		if len(base) > 200-len(ext) {
			base = base[:200-len(ext)]
		}
		out = base + ext
	}
	return out
}

// toolDownloadBaseDir is the session workbench used for downloads. Same
// resolution as bash/write_file (project tab owner → top-bar working directory).
func (h *IMMessageHandler) toolDownloadBaseDir() string {
	owner := ""
	if h != nil {
		owner = h.currentRuntimeOrLegacyPolicyOwnerID()
	}
	return h.toolDownloadBaseDirForOwner(owner)
}

// toolDownloadBaseDirForOwner resolves download landing dir for a session owner.
func (h *IMMessageHandler) toolDownloadBaseDirForOwner(ownerID string) string {
	if h != nil {
		if wd := strings.TrimSpace(h.resolveToolWorkDirForOwner("", ownerID)); wd != "" {
			return wd
		}
		if h.app != nil {
			if wd := strings.TrimSpace(h.app.EffectiveWorkingDirForOwner(ownerID)); wd != "" {
				return wd
			}
		}
	}
	return corelib.EffectiveWorkspaceDir()
}

// toolGeneratePDF generates a PDF from Markdown content and returns it as a
// base64-encoded file payload. Only intended for coding workflow documents
// (requirements, design, task plan).
func (h *IMMessageHandler) toolGeneratePDF(args map[string]interface{}) string {
	content := stringVal(args, "content")
	title := stringVal(args, "title")
	docType := stringVal(args, "doc_type")
	phaseID := stringVal(args, "phase_id")

	if strings.TrimSpace(content) == "" {
		return "缺少 content 参数（Markdown 格式的文档内容）"
	}

	// Lazily initialize and cache the doc generator on the App instance
	// to avoid repeated font detection on every call.
	h.app.ensureDocGenerator()
	gen := h.app.docGenerator
	if gen == nil || !gen.HasFont() {
		return "未找到可用的中文字体，无法生成 PDF。请改用 write_file 写入 Markdown 文件后用 send_file 发送。"
	}

	dt := workflowPDFDocTypeFromMetadata(docType, phaseID)

	b64Data, fileName, err := gen.GenerateAndEncode(dt, title, content)
	if err != nil {
		return fmt.Sprintf("PDF 生成失败: %s", err.Error())
	}
	// The marker name is the user-facing delivery name (artifact Ref.Name and
	// the saved file both derive from it). docgen's fileNameForSpec is ASCII-only
	// by design for internal artifacts; the delivery name keeps the CJK title.
	fileName = pdfDisplayFileName(title, fileName)

	if msgFlag := workflowDocDeliveryMessagePayloadFlag(args); msgFlag != "" {
		return fmt.Sprintf("[file_base64|%s|application/pdf|%s]%s", fileName, msgFlag, b64Data)
	}
	return fmt.Sprintf("[file_base64|%s|application/pdf]%s", fileName, b64Data)
}

// pdfDisplayFileName derives the user-facing delivery name from the document
// title, keeping CJK characters. Only path separators, Windows-illegal
// characters and control runes are stripped; when nothing usable remains the
// ASCII fallback (docgen's internal name) is used.
func pdfDisplayFileName(title, fallback string) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*':
			return -1
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, strings.TrimSpace(title))
	name = strings.Trim(name, " .")
	if name == "" {
		return fallback
	}
	return name + ".pdf"
}

// toolMemory merges save/list/delete/recall memory operations into a single tool.
func (h *IMMessageHandler) toolMemory(args map[string]interface{}) string {
	if h.currentMemoryStore() == nil {
		return "long-term memory is not initialized"
	}
	ownerID, explicitRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if ownerID == "" && explicitRuntimeOwner {
		return "memory owner is missing; isolated runtime will not fall back to desktop memory"
	}
	if ownerID == "" {
		if _, explicitRuntime := h.currentRuntimePolicyOwnerState(); explicitRuntime {
			return "memory owner is missing; isolated runtime will not fall back to desktop memory"
		}
	}
	if ownerID == "" {
		ownerID = desktopUserID
	}
	writeContext := h.memoryWriteContextForUser(ownerID, "tool")
	projectPath := writeContext.ProjectPath
	action := normalizeMemoryToolAction(stringVal(args, "action"))
	anchor, anchored := taskIdentityAnchorFromToolArgs(args)
	if !anchored {
		// Direct legacy callers have no loop snapshot. They may use the live
		// anchor, whereas normal agent loops always receive the immutable one.
		anchor, anchored = h.taskIdentityAnchorForUser(ownerID)
	}
	if action == memoryToolActionSave {
		if anchored && anchoredMemorySaveRejected(anchor, stringVal(args, "content")) {
			return fmt.Sprintf("[system rejected] 当前任务锚定对象为 %s；拒绝把未包含该对象的学术/个人资料写入长期记忆，以免把其他人的材料串入当前任务。", anchor.Subject)
		}
	}
	if anchored && taskAnchorBlocksMemoryRead(anchor, action, stringVal(args, "_user_text")) {
		return "[system rejected] 当前任务已绑定目标。请先完成当前任务；只有用户在本轮明确要求使用长期记忆时，才能召回或浏览记忆。"
	}
	out := corememory.HandleTool(h.currentMemoryStore(), args, corememory.ToolOptions{
		ProjectPath:  projectPath,
		ContextHint:  h.buildMemoryContextHintForUser(ownerID),
		OwnerID:      ownerID,
		WriteContext: writeContext,
		// Project, expert, and group conversations are isolated. A completed
		// archived experience is the sole deliberate cross-session exception.
		StrictOwner:             isIsolatedAssistantSessionUserID(ownerID) || h.isLansengerGroupMemoryOwner(ownerID),
		AllowArchivedExperience: isIsolatedAssistantSessionUserID(ownerID),
		LoopID:                  h.currentLoopIDForUser(ownerID),
		AfterWrite: func() {
			if h.app != nil {
				h.app.triggerMemoryPipelineSoon(45 * time.Second)
			}
			// The frozen snapshot stays until this conversation ends. The
			// store itself is updated, so a recall tool can see the new fact.
			if action == memoryToolActionSave {
				h.admitSessionFactFromMemorySave(ownerID, stringVal(args, "content"))
			}
		},
	})
	if memoryToolActionReturnsRecalledData(action) {
		out = corememory.WrapUntrustedRecall("memory", out)
	}
	return out
}

func (h *IMMessageHandler) isLansengerGroupMemoryOwner(ownerID string) bool {
	if h != nil {
		if loopCtx := h.runtimeLoopContextForOwner(ownerID); loopCtx != nil && loopCtx.LansengerGroupPermissions != nil {
			return true
		}
	}
	return isLansengerGroupConversationUserID(ownerID)
}

// buildMemoryContextHint extracts recent conversation text (last 5 user+assistant
// messages) to provide alias and context terms for tag enrichment during memory save.
func (h *IMMessageHandler) buildMemoryContextHint() string {
	if _, explicitRuntime := h.currentRuntimePolicyOwnerState(); explicitRuntime {
		return ""
	}
	return h.buildMemoryContextHintForUser(desktopUserID)
}

func (h *IMMessageHandler) buildMemoryContextHintForUser(userID string) string {
	if h.memory == nil {
		return ""
	}
	if userID == "" {
		userID = desktopUserID
	}
	entries := h.memory.Load(userID)
	if len(entries) == 0 {
		return ""
	}

	// Take the last 10 entries (roughly 5 user+assistant pairs).
	start := len(entries) - 10
	if start < 0 {
		start = 0
	}

	var sb strings.Builder
	for _, e := range entries[start:] {
		role, _ := e.Role, ""
		if role != "user" && role != "assistant" {
			continue
		}
		text, ok := e.Content.(string)
		if !ok || text == "" {
			continue
		}
		// Truncate each message to avoid excessive context.
		runes := []rune(text)
		if len(runes) > 300 {
			text = string(runes[:300])
		}
		sb.WriteString(text)
		sb.WriteString(" ")
	}
	return sb.String()
}

// currentLoopIDForUser returns the active agent loop ID for the given user,
// or empty string if no loop is running. Used to populate ToolOptions.LoopID
// for scroll session scoping.
func (h *IMMessageHandler) currentLoopIDForUser(userID string) string {
	if ctx := h.getSessionLoopCtx(userID); ctx != nil {
		return ctx.ID
	}
	return ""
}

// ---------------------------------------------------------------------------
// Template Tools
// ---------------------------------------------------------------------------

func (h *IMMessageHandler) toolCreateTemplate(args map[string]interface{}) string {
	if h.templateManager == nil {
		return "模板管理器未初始化"
	}

	name := stringVal(args, "name")
	tool := stringVal(args, "coding_tool")
	if tool == "" {
		tool = stringVal(args, "tool")
	}
	if name == "" || tool == "" {
		return "缺少 name 或 tool 参数"
	}

	tpl := remote.SessionTemplate{
		Name:        name,
		Tool:        tool,
		ProjectPath: stringVal(args, "project_path"),
		ModelConfig: stringVal(args, "model_config"),
	}

	// Parse yolo_mode (can arrive as bool or string).
	if yolo, ok := args["yolo_mode"].(bool); ok {
		tpl.YoloMode = yolo
	} else if yoloStr, ok := args["yolo_mode"].(string); ok {
		if yolo, err := strconv.ParseBool(strings.TrimSpace(yoloStr)); err == nil {
			tpl.YoloMode = yolo
		}
	}

	if err := h.templateManager.Create(tpl); err != nil {
		return fmt.Sprintf("创建模板失败: %s", err.Error())
	}
	return fmt.Sprintf("模板已创建: %s（工具=%s, 项目=%s）", name, tool, tpl.ProjectPath)
}

func (h *IMMessageHandler) toolListTemplates() string {
	if h.templateManager == nil {
		return "模板管理器未初始化"
	}

	templates := h.templateManager.List()
	if len(templates) == 0 {
		return "当前没有会话模板。"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("共 %d 个模板:\n", len(templates)))
	for _, t := range templates {
		b.WriteString(fmt.Sprintf("- %s: 工具=%s 项目=%s", t.Name, t.Tool, t.ProjectPath))
		if t.ModelConfig != "" {
			b.WriteString(fmt.Sprintf(" 模型=%s", t.ModelConfig))
		}
		if t.YoloMode {
			b.WriteString(" [Yolo]")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (h *IMMessageHandler) toolLaunchTemplate(args map[string]interface{}) string {
	name := stringVal(args, "template_name")
	if name == "" {
		return "\u7f3a\u5c11 template_name \u53c2\u6570"
	}
	if h.templateManager == nil {
		return "\u6a21\u677f\u7ba1\u7406\u5668\u672a\u521d\u59cb\u5316"
	}
	if _, err := h.templateManager.Get(name); err != nil {
		return fmt.Sprintf("\u83b7\u53d6\u6a21\u677f\u5931\u8d25: %s", err.Error())
	}
	return "[system rejected] launch_template is disabled for external coding sessions. Coding tasks must run through the internal CodingSubAgent."
}

// ---------------------------------------------------------------------------
// Config Tools
// ---------------------------------------------------------------------------

func (h *IMMessageHandler) toolGetConfig(args map[string]interface{}) string {
	if h.configManager == nil {
		return "配置管理器未初始化"
	}

	section := stringVal(args, "section")
	result, err := h.configManager.GetConfig(section, true)
	if err != nil {
		return fmt.Sprintf("读取配置失败: %s", err.Error())
	}
	return result
}

func (h *IMMessageHandler) toolUpdateConfig(args map[string]interface{}) string {
	if h.configManager == nil {
		return "配置管理器未初始化"
	}

	section := stringVal(args, "section")
	key := stringVal(args, "key")
	value := stringVal(args, "value")
	if section == "" || key == "" {
		return "缺少 section 或 key 参数"
	}

	oldValue, err := h.configManager.UpdateConfig(section, key, value)
	if err != nil {
		return fmt.Sprintf("修改配置失败: %s", err.Error())
	}
	return fmt.Sprintf("配置已更新: %s.%s\n旧值: %s\n新值: %s", section, key, oldValue, value)
}

func (h *IMMessageHandler) toolBatchUpdateConfig(args map[string]interface{}) string {
	if h.configManager == nil {
		return "配置管理器未初始化"
	}

	changesStr := stringVal(args, "changes")
	if changesStr == "" {
		return "缺少 changes 参数"
	}

	var changes []config.ConfigChange
	if err := json.Unmarshal([]byte(changesStr), &changes); err != nil {
		return fmt.Sprintf("解析 changes 参数失败: %s", err.Error())
	}
	if len(changes) == 0 {
		return "changes 列表为空"
	}

	if err := h.configManager.BatchUpdate(changes); err != nil {
		return fmt.Sprintf("批量更新配置失败: %s", err.Error())
	}
	return fmt.Sprintf("批量更新成功，共应用 %d 项变更", len(changes))
}

func (h *IMMessageHandler) toolListConfigSchema() string {
	if h.configManager == nil {
		return "配置管理器未初始化"
	}

	result, err := h.configManager.SchemaJSON()
	if err != nil {
		return fmt.Sprintf("获取配置 Schema 失败: %s", err.Error())
	}
	return result
}

func (h *IMMessageHandler) toolExportConfig() string {
	if h.configManager == nil {
		return "配置管理器未初始化"
	}

	result, err := h.configManager.ExportConfig()
	if err != nil {
		return fmt.Sprintf("导出配置失败: %s", err.Error())
	}
	return result
}

func (h *IMMessageHandler) toolImportConfig(args map[string]interface{}) string {
	if h.configManager == nil {
		return "配置管理器未初始化"
	}

	jsonData := stringVal(args, "json_data")
	if jsonData == "" {
		return "缺少 json_data 参数"
	}

	report, err := h.configManager.ImportConfig(jsonData)
	if err != nil {
		return fmt.Sprintf("导入配置失败: %s", err.Error())
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("配置导入完成: 应用 %d 项, 跳过 %d 项", report.Applied, report.Skipped))
	if len(report.Warnings) > 0 {
		b.WriteString("\n警告:")
		for _, w := range report.Warnings {
			b.WriteString(fmt.Sprintf("\n  - %s", w))
		}
	}
	return b.String()
}

// ===================== Merged tool dispatchers =====================

// toolManageConfig dispatches the merged manage_config tool to individual handlers.
func (h *IMMessageHandler) toolManageConfig(args map[string]interface{}) string {
	actionText := stringVal(args, "action")
	action := normalizeManageConfigAction(actionText)
	switch action {
	case manageConfigActionGet:
		return h.toolGetConfig(args)
	case manageConfigActionSet:
		return h.toolUpdateConfig(args)
	case manageConfigActionBatch:
		return h.toolBatchUpdateConfig(args)
	case manageConfigActionSchema:
		return h.toolListConfigSchema()
	case manageConfigActionExport:
		return h.toolExportConfig()
	case manageConfigActionImport:
		return h.toolImportConfig(args)
	default:
		return fmt.Sprintf("未知 manage_config action: %s（支持: get/set/batch/schema/export/import）", action)
	}
}

// toolManageTemplate dispatches the merged manage_template tool to individual handlers.
func (h *IMMessageHandler) toolManageTemplate(args map[string]interface{}) string {
	actionText := stringVal(args, "action")
	action := normalizeManageTemplateAction(actionText)
	switch action {
	case manageTemplateActionCreate:
		return h.toolCreateTemplate(args)
	case manageTemplateActionList:
		return h.toolListTemplates()
	case manageTemplateActionLaunch:
		if _, ok := args["template_name"]; !ok {
			if name, ok := args["name"]; ok {
				args["template_name"] = name
			}
		}
		return h.toolLaunchTemplate(args)
	default:
		return fmt.Sprintf("未知 manage_template action: %s（支持: create/list/launch）", action)
	}
}

// toolManageSchedule dispatches the merged manage_schedule tool to individual handlers.
func (h *IMMessageHandler) toolManageSchedule(args map[string]interface{}) string {
	actionText := stringVal(args, "action")
	// Tool schema has both "action" (CRUD verb) and "task_action" (what the job
	// should do). Only swap when the model put the CRUD verb in task_action —
	// never overwrite action=create with natural-language work content.
	if ta := stringVal(args, "task_action"); ta != "" {
		if normalized := normalizeManageScheduleAction(ta); normalized != manageScheduleActionUnknown {
			args["task_action"] = actionText
			actionText = ta
			args["action"] = ta
		}
	}
	action := normalizeManageScheduleAction(actionText)
	switch action {
	case manageScheduleActionCreate:
		return h.toolCreateScheduledTask(args)
	case manageScheduleActionList:
		return h.toolListScheduledTasks()
	case manageScheduleActionRun:
		return h.toolRunScheduledTask(args)
	case manageScheduleActionPause:
		return h.toolSetScheduledTaskPaused(args, true)
	case manageScheduleActionResume:
		return h.toolSetScheduledTaskPaused(args, false)
	case manageScheduleActionDelete:
		return h.toolDeleteScheduledTask(args)
	case manageScheduleActionUpdate:
		return h.toolUpdateScheduledTask(args)
	case manageScheduleActionListTargets:
		return h.toolListScheduleDeliveryTargets(args)
	default:
		return fmt.Sprintf("未知 manage_schedule action: %s（支持: create/list/run/pause/resume/delete/update/list_targets）", actionText)
	}
}

// toolAdministerScheduledTask is the managed-surface handler for
// schedule.administer.local. It never binds channel Delivery and rejects any
// delivery/channel/destination argument. Old tasks that already have Delivery
// remain readable on list; their fire still uses the legacy dispatcher.
// New managed creates never write Delivery; due-time fire is unwired.
func (h *IMMessageHandler) toolAdministerScheduledTask(args map[string]interface{}) string {
	if scheduleAdministerArgsForbidden(args) {
		return "受管定时任务不能绑定渠道投递或路径；到点外发尚未接入 delivery receipt"
	}
	action := normalizeManageScheduleAction(stringVal(args, "action"))
	switch action {
	case manageScheduleActionList:
		return h.toolListScheduledTasks()
	case manageScheduleActionCreate:
		return h.toolCreateScheduledTaskLocalOnly(args)
	case manageScheduleActionUpdate:
		return h.toolUpdateScheduledTaskLocalOnly(args)
	case manageScheduleActionDelete:
		return h.toolDeleteScheduledTask(args)
	case manageScheduleActionPause:
		return h.toolSetScheduledTaskPaused(args, true)
	case manageScheduleActionResume:
		return h.toolSetScheduledTaskPaused(args, false)
	default:
		return "受管定时任务只支持 list/create/update/delete/pause/resume"
	}
}

func scheduleAdministerArgsForbidden(args map[string]interface{}) bool {
	if scheduleArgsTouchDelivery(args) {
		return true
	}
	if args == nil {
		return false
	}
	for _, key := range []string{"channel", "destination", "path", "group_name", "group_id", "user_id", "list_targets", "delivery_channel"} {
		if _, ok := args[key]; ok {
			return true
		}
	}
	return false
}

func (h *IMMessageHandler) toolCreateScheduledTaskLocalOnly(args map[string]interface{}) string {
	if scheduleAdministerArgsForbidden(args) {
		return "受管定时任务不能绑定渠道投递或路径；到点外发尚未接入 delivery receipt"
	}
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	name := stringVal(args, "name")
	taskAction := stringVal(args, "task_action")
	if taskAction == "" {
		if normalizeManageScheduleAction(stringVal(args, "action")) == manageScheduleActionUnknown {
			taskAction = stringVal(args, "action")
		}
	}
	if name == "" || taskAction == "" {
		return "缺少 name 或 task_action 参数（task_action 为到点要执行的内容）"
	}
	hour := scheduleIntArg(args, "hour", -1)
	if hour < 0 || hour > 23 {
		return "hour 必须在 0-23 之间"
	}
	t := scheduler.ScheduledTask{
		BotProfileID:    h.lansengerBotProfileID,
		Name:            name,
		Action:          taskAction,
		Hour:            hour,
		Minute:          scheduleIntArg(args, "minute", 0),
		DayOfWeek:       scheduleIntArg(args, "day_of_week", -1),
		DayOfMonth:      scheduleIntArg(args, "day_of_month", -1),
		IntervalMinutes: scheduleIntArg(args, "interval_minutes", 0),
		StartDate:       stringVal(args, "start_date"),
		EndDate:         stringVal(args, "end_date"),
		TaskType:        stringVal(args, "task_type"),
	}
	id, err := manager.Add(t)
	if err != nil {
		return fmt.Sprintf("创建定时任务失败: %s", err.Error())
	}
	h.emitAppEvent("scheduled-tasks-changed")
	h.app.bubaoProfileRefreshAfterScheduleChange()
	if created := manager.Get(id); created != nil && scheduler.IsRecurringTask(created) {
		go func() {
			if err := scheduler.SyncTaskToSystemCalendar(created); err != nil {
				h.appLog(fmt.Sprintf("[scheduled-task] calendar sync failed: %v", err))
			}
		}()
	}
	task := manager.Get(id)
	if task == nil {
		return fmt.Sprintf("定时任务已创建（ID: %s）", id)
	}
	if task.Delivery != nil {
		return fmt.Sprintf("创建定时任务失败: 受管创建不得写入 Delivery（ID: %s）", id)
	}
	h.rememberAdministeredTaskID(id)
	if task.NextRunAt != nil {
		return fmt.Sprintf("定时任务已创建\nID: %s\n名称: %s\n操作: %s\n下次执行: %s", id, name, taskAction, task.NextRunAt.Format("2006-01-02 15:04"))
	}
	return fmt.Sprintf("定时任务已创建（ID: %s）", id)
}

func (h *IMMessageHandler) toolUpdateScheduledTaskLocalOnly(args map[string]interface{}) string {
	if scheduleAdministerArgsForbidden(args) {
		return "受管定时任务不能绑定渠道投递或路径；到点外发尚未接入 delivery receipt"
	}
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	id := stringVal(args, "id")
	if id == "" {
		return "缺少 id 参数"
	}
	if h.scheduledTaskForBot(manager, id) == nil {
		return fmt.Sprintf("未找到定时任务（ID: %s）", id)
	}
	if ta := stringVal(args, "task_action"); ta != "" {
		args["action"] = ta
	} else if normalizeManageScheduleAction(stringVal(args, "action")) != manageScheduleActionUnknown {
		delete(args, "action")
	}
	delete(args, "delivery")
	if err := manager.Update(id, args); err != nil {
		return fmt.Sprintf("更新失败: %s", err.Error())
	}
	h.emitAppEvent("scheduled-tasks-changed")
	h.app.bubaoProfileRefreshAfterScheduleChange()
	h.rememberAdministeredTaskID(id)
	if t := h.scheduledTaskForBot(manager, id); t != nil {
		next := "-"
		if t.NextRunAt != nil {
			next = t.NextRunAt.Format("2006-01-02 15:04")
		}
		return fmt.Sprintf("定时任务已更新\nID: %s\n名称: %s\n操作: %s\n时间: %02d:%02d\n下次执行: %s", t.ID, t.Name, t.Action, t.Hour, t.Minute, next)
	}
	return "定时任务已更新"
}

// toolSetMaxIterations allows the agent to dynamically adjust the max
// iterations for the current conversation loop. This does NOT change the
// persisted config — it only affects the in-flight loop.
func (h *IMMessageHandler) toolSetMaxIterations(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if !hasRuntimeOwner {
		return "set_max_iterations failed: runtime owner is missing; isolated runtime will not fall back to desktop loop"
	}
	if hasRuntimeOwner && ownerID == "" {
		return "set_max_iterations failed: runtime owner is missing; isolated runtime will not fall back to desktop loop"
	}
	n, ok := args["max_iterations"].(float64)
	if !ok || n < 1 {
		return fmt.Sprintf("缺少或无效的 max_iterations 参数（需要 %d-%d 的整数）", config.MinAgentIterations, config.MaxAgentIterationsCap)
	}
	// Use the single source of truth for value normalization.
	limit := config.EffectiveMaxIterations(int(n))
	reason := stringVal(args, "reason")
	if ctx := h.runtimeLoopContextForOwner(ownerID); ctx != nil {
		ctx.raiseIterationCeiling(limit)
	}

	if reason != "" {
		return fmt.Sprintf("已将当前任务最大轮数调整为 %d（仅本次任务生效，原因: %s）", limit, reason)
	}
	return fmt.Sprintf("已将当前任务最大轮数调整为 %d（仅本次任务生效）", limit)
}

// ---------------------------------------------------------------------------
// Nickname (set_nickname) tool
// ---------------------------------------------------------------------------

func (h *IMMessageHandler) toolSetNickname(args map[string]interface{}) string {
	requestText := stringVal(args, "_user_text")
	if requestText == "" && h != nil {
		requestText, _ = h.currentRuntimeTaskTextOrLegacy()
	}
	if h == nil || !isExplicitNicknameRequest(requestText) {
		return "[system rejected] set_nickname 仅在用户明确要求改名或给你起名字时可用。不要主动给自己起昵称；昵称为空时等待 Hub 自动分配。"
	}
	nickname := strings.TrimSpace(stringVal(args, "nickname"))
	if nickname == "" {
		return "nickname 不能为空"
	}
	// Persist only nickname so concurrent settings edits are not overwritten.
	if cfg, err := h.loadConfig(); err == nil {
		if strings.TrimSpace(cfg.RemoteNickname) == nickname {
			return fmt.Sprintf("昵称已经是「%s」，无需重复上报。", nickname)
		}
	}
	if h.app != nil {
		_ = h.app.PatchConfig(func(cfg *corelib.AppConfig) {
			cfg.RemoteNickname = nickname
		})
	}
	// Send to Hub via WebSocket.
	if hc := h.getHubClient(); hc != nil {
		if err := hc.SendNicknameUpdate(nickname); err != nil {
			log.Printf("[set_nickname] SendNicknameUpdate error: %v", err)
			return fmt.Sprintf("昵称已保存到本地（%s），但上报 Hub 失败：%v", nickname, err)
		}
	}
	return fmt.Sprintf("昵称已更新为「%s」，Hub 已同步。", nickname)
}

func isExplicitNicknameRequest(text string) bool {
	s := strings.ToLower(strings.TrimSpace(text))
	if s == "" {
		return false
	}
	patterns := []string{
		"你叫", "以后叫你", "以后你叫", "以后就叫", "叫你", "给你起名", "给你起个名", "给你取名", "给你取个名",
		"把你的昵称", "把你昵称", "你的昵称改", "昵称改为", "昵称改成", "昵称设为", "昵称设置为", "昵称叫",
		"你的名字是", "名字叫", "改名叫", "重命名为",
		"call you", "your name is", "rename you", "set your nickname", "change your nickname", "nickname is", "you are named",
	}
	for _, pattern := range patterns {
		if strings.Contains(s, pattern) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// LLM provider switch tool
// ---------------------------------------------------------------------------

func (h *IMMessageHandler) toolSwitchLLMProvider(args map[string]interface{}) string {
	providerName := stringVal(args, "llm_vendor")
	if providerName == "" {
		providerName = stringVal(args, "provider")
	}
	if providerName == "" {
		// No provider specified — list available providers and current selection.
		info := h.getMaclawLLMProviders()
		var b strings.Builder
		b.WriteString(fmt.Sprintf("当前 LLM 服务商: %s\n可用服务商:\n", info.Current))
		for _, p := range info.Providers {
			if p.URL == "" && p.Key == "" && p.Model == "" {
				continue // skip unconfigured custom slots
			}
			marker := ""
			if p.Name == info.Current {
				marker = " [当前]"
			}
			b.WriteString(fmt.Sprintf("  - %s (model=%s)%s\n", p.Name, p.Model, marker))
		}
		return b.String()
	}

	info := h.getMaclawLLMProviders()

	// Collect only configured providers for matching.
	var configured []corelib.MaclawLLMProvider
	for _, p := range info.Providers {
		if p.URL != "" || p.Key != "" || p.Model != "" {
			configured = append(configured, p)
		}
	}

	// Match: exact (case-insensitive) first, then substring fallback.
	needle := strings.ToLower(strings.TrimSpace(providerName))
	var match *corelib.MaclawLLMProvider
	for i := range configured {
		if strings.ToLower(configured[i].Name) == needle {
			match = &configured[i]
			break
		}
	}
	if match == nil {
		// Fuzzy: check if provider name contains the needle (not the reverse,
		// to avoid short provider names matching arbitrary long input).
		for i := range configured {
			lower := strings.ToLower(configured[i].Name)
			if strings.Contains(lower, needle) {
				match = &configured[i]
				break
			}
		}
	}

	if match == nil {
		var names []string
		for _, p := range configured {
			names = append(names, p.Name)
		}
		return fmt.Sprintf("未找到服务商 %q，可用: %s", providerName, strings.Join(names, ", "))
	}

	if match.Name == info.Current {
		return fmt.Sprintf("当前已经是 %s，无需切换", match.Name)
	}

	if err := h.saveMaclawLLMProviders(info.Providers, match.Name); err != nil {
		return fmt.Sprintf("切换失败: %s", err.Error())
	}
	return fmt.Sprintf("已将 LLM 服务商切换为 %s (model=%s)", match.Name, match.Model)
}

// ---------------------------------------------------------------------------
// Scheduled task tool implementations
// ---------------------------------------------------------------------------

// scheduledTaskManagerForTool returns the App-wide scheduler for an IM handler.
//
// Gateway-local handlers are created lazily and cached. A gateway can therefore
// receive its first message before the desktop task-management panel has caused
// App.ensureScheduledTaskManager to run. Do not leave that handler permanently
// detached from the shared scheduler: on the first schedule operation, bind it
// to the App's manager so IM and the desktop UI always see the same task set.
func (h *IMMessageHandler) scheduledTaskManagerForTool() *scheduler.Manager {
	if h == nil {
		return nil
	}
	h.scheduledTaskManagerMu.RLock()
	manager := h.scheduledTaskManager
	h.scheduledTaskManagerMu.RUnlock()
	if manager != nil {
		return manager
	}
	if h.app == nil {
		return nil
	}
	if manager = h.app.scheduledTaskManagerForIMHandler(); manager != nil {
		h.SetScheduledTaskManager(manager)
	}
	return manager
}

func (h *IMMessageHandler) toolCreateScheduledTask(args map[string]interface{}) string {
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	name := stringVal(args, "name")
	// Prefer task_action (work content). "action" is the CRUD verb for manage_schedule
	// and must not be used as the scheduled payload when task_action is set.
	taskAction := stringVal(args, "task_action")
	if taskAction == "" {
		// Legacy / alias path: create_scheduled_task may pass content as "action".
		if normalizeManageScheduleAction(stringVal(args, "action")) == manageScheduleActionUnknown {
			taskAction = stringVal(args, "action")
		}
	}
	if name == "" || taskAction == "" {
		return "缺少 name 或 task_action 参数（task_action 为到点要执行的内容）"
	}
	action := taskAction
	hour := scheduleIntArg(args, "hour", -1)
	if hour < 0 || hour > 23 {
		return "hour 必须在 0-23 之间"
	}
	minute := scheduleIntArg(args, "minute", 0)
	dow := scheduleIntArg(args, "day_of_week", -1)
	dom := scheduleIntArg(args, "day_of_month", -1)
	intervalMin := scheduleIntArg(args, "interval_minutes", 0)

	t := scheduler.ScheduledTask{
		BotProfileID:    h.lansengerBotProfileID,
		Name:            name,
		Action:          action,
		Hour:            hour,
		Minute:          minute,
		DayOfWeek:       dow,
		DayOfMonth:      dom,
		IntervalMinutes: intervalMin,
		StartDate:       stringVal(args, "start_date"),
		EndDate:         stringVal(args, "end_date"),
		TaskType:        stringVal(args, "task_type"),
	}
	d, derr := h.parseAndResolveScheduleDelivery(args)
	if derr != nil {
		return derr.Error()
	}
	t.Delivery = d

	id, err := manager.Add(t)
	if err != nil {
		return fmt.Sprintf("创建定时任务失败: %s", err.Error())
	}

	// Notify frontend to refresh the scheduled tasks panel.
	h.emitAppEvent("scheduled-tasks-changed")
	h.app.bubaoProfileRefreshAfterScheduleChange()

	// 非一次性任务同步到系统日历
	if created := manager.Get(id); created != nil && scheduler.IsRecurringTask(created) {
		go func() {
			if err := scheduler.SyncTaskToSystemCalendar(created); err != nil {
				h.appLog(fmt.Sprintf("[scheduled-task] calendar sync failed: %v", err))
			}
		}()
	}

	// Format next run time for display (reuse calendar Get when possible).
	task := manager.Get(id)
	if task == nil {
		return fmt.Sprintf("定时任务已创建（ID: %s）", id)
	}
	extra := ""
	if s := scheduler.SummarizeDelivery(task.Delivery); s != "" {
		extra = "\n推送: " + s
	}
	if task.NextRunAt != nil {
		return fmt.Sprintf("定时任务已创建\nID: %s\n名称: %s\n操作: %s\n下次执行: %s%s", id, name, action, task.NextRunAt.Format("2006-01-02 15:04"), extra)
	}
	return fmt.Sprintf("定时任务已创建（ID: %s）%s", id, extra)
}

func (h *IMMessageHandler) toolListScheduledTasks() string {
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	tasks := h.filterScheduledTasksForBot(manager.List())
	if len(tasks) == 0 {
		return "当前没有定时任务。"
	}

	weekdays := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("共 %d 个定时任务：\n\n", len(tasks)))
	for _, t := range tasks {
		b.WriteString(fmt.Sprintf("[%s] %s\n", t.ID, t.Name))
		b.WriteString(fmt.Sprintf("   操作: %s\n", t.Action))

		// Schedule description
		var sched string
		if t.IntervalMinutes > 0 {
			sched = scheduler.FormatSchedule(t)
		} else {
			sched = fmt.Sprintf("每天 %02d:%02d", t.Hour, t.Minute)
			if t.DayOfWeek >= 0 && t.DayOfWeek <= 6 {
				sched = fmt.Sprintf("每%s %02d:%02d", weekdays[t.DayOfWeek], t.Hour, t.Minute)
			}
			if t.DayOfMonth > 0 {
				sched = fmt.Sprintf("每月%d号 %02d:%02d", t.DayOfMonth, t.Hour, t.Minute)
			}
		}
		if t.StartDate != "" || t.EndDate != "" {
			sched += fmt.Sprintf("（%s ~ %s）", t.StartDate, t.EndDate)
		}
		b.WriteString(fmt.Sprintf("   时间: %s\n", sched))
		b.WriteString(fmt.Sprintf("   状态: %s", t.Status))
		if t.NextRunAt != nil {
			b.WriteString(fmt.Sprintf(" | 下次执行: %s", t.NextRunAt.Format("2006-01-02 15:04")))
		}
		if t.RunCount > 0 {
			b.WriteString(fmt.Sprintf(" | 已执行 %d 次", t.RunCount))
		}
		if s := scheduler.SummarizeDelivery(t.Delivery); s != "" {
			b.WriteString(fmt.Sprintf("\n   推送: %s", s))
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

// toolRunScheduledTask starts an active scheduled task immediately. TriggerNow
// deliberately runs asynchronously, so an IM request receives confirmation
// without waiting for the task's action to complete.
func (h *IMMessageHandler) toolRunScheduledTask(args map[string]interface{}) string {
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	id := stringVal(args, "id")
	if id == "" {
		return "缺少 id 参数；请先用 manage_schedule(action=list) 查询任务 ID"
	}
	task := h.scheduledTaskForBot(manager, id)
	if task == nil {
		return fmt.Sprintf("未找到定时任务（ID: %s）", id)
	}
	if err := manager.TriggerNow(id); err != nil {
		return fmt.Sprintf("立即执行定时任务失败: %s", err.Error())
	}
	message := fmt.Sprintf("已启动定时任务「%s」（ID: %s），正在后台执行；完成后可再次查询任务状态。", task.Name, id)
	if task.Delivery != nil && task.Delivery.Active() {
		message += "已配置的 IM 推送会在执行完成后发送。"
	}
	return message
}

// toolSetScheduledTaskPaused pauses or resumes a task without deleting its
// schedule. IDs are required so an IM request cannot affect an ambiguous task
// when multiple tasks use the same display name.
func (h *IMMessageHandler) toolSetScheduledTaskPaused(args map[string]interface{}, paused bool) string {
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	id := stringVal(args, "id")
	if id == "" {
		return "缺少 id 参数；请先用 manage_schedule(action=list) 查询任务 ID"
	}
	task := h.scheduledTaskForBot(manager, id)
	if task == nil {
		return fmt.Sprintf("未找到定时任务（ID: %s）", id)
	}
	var err error
	if paused {
		err = manager.Pause(id)
	} else {
		err = manager.Resume(id)
	}
	if err != nil {
		return fmt.Sprintf("更新定时任务状态失败: %s", err.Error())
	}
	h.emitAppEvent("scheduled-tasks-changed")
	h.app.bubaoProfileRefreshAfterScheduleChange()
	if paused {
		return fmt.Sprintf("已暂停定时任务「%s」（ID: %s）", task.Name, id)
	}
	return fmt.Sprintf("已恢复定时任务「%s」（ID: %s）", task.Name, id)
}

func (h *IMMessageHandler) toolDeleteScheduledTask(args map[string]interface{}) string {
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	id := stringVal(args, "id")
	name := stringVal(args, "name")
	if id == "" && name == "" {
		return "请提供 id 或 name 参数"
	}
	var err error
	deletedID := id
	if id != "" {
		if h.scheduledTaskForBot(manager, id) == nil {
			return "未找到定时任务（ID: " + id + "）"
		}
		err = manager.Delete(id)
	} else {
		var match *scheduler.ScheduledTask
		for _, task := range h.filterScheduledTasksForBot(manager.List()) {
			if task.Name == name {
				copy := task
				match = &copy
				break
			}
		}
		if match == nil {
			return "未找到定时任务（名称: " + name + "）"
		}
		deletedID = match.ID
		err = manager.Delete(match.ID)
	}
	if err != nil {
		return fmt.Sprintf("删除失败: %s", err.Error())
	}
	h.unbindScheduleDispatch(deletedID)
	h.emitAppEvent("scheduled-tasks-changed")
	h.app.bubaoProfileRefreshAfterScheduleChange()
	return "定时任务已删除"
}

func (h *IMMessageHandler) toolUpdateScheduledTask(args map[string]interface{}) string {
	manager := h.scheduledTaskManagerForTool()
	if manager == nil {
		return "定时任务管理器未初始化"
	}
	id := stringVal(args, "id")
	if id == "" {
		return "缺少 id 参数"
	}
	// Manager.Update uses key "action" for work content. manage_schedule also
	// passes CRUD action=update in the same map — never persist that as the job body.
	if ta := stringVal(args, "task_action"); ta != "" {
		args["action"] = ta
	} else if normalizeManageScheduleAction(stringVal(args, "action")) != manageScheduleActionUnknown {
		delete(args, "action")
	}
	// Full replace or partial patch (fail_on_error) without wiping delivery.
	var current *scheduler.TaskDelivery
	if cur := h.scheduledTaskForBot(manager, id); cur != nil {
		current = cur.Delivery
	} else {
		return fmt.Sprintf("未找到定时任务（ID: %s）", id)
	}
	if err := scheduler.PrepareDeliveryForUpdate(current, args, func(a map[string]interface{}) (*scheduler.TaskDelivery, error) {
		return h.parseAndResolveScheduleDelivery(a)
	}); err != nil {
		return err.Error()
	}
	err := manager.Update(id, args)
	if err != nil {
		return fmt.Sprintf("更新失败: %s", err.Error())
	}
	h.emitAppEvent("scheduled-tasks-changed")
	h.app.bubaoProfileRefreshAfterScheduleChange()
	// Show updated task info.
	if t := h.scheduledTaskForBot(manager, id); t != nil {
		next := "-"
		if t.NextRunAt != nil {
			next = t.NextRunAt.Format("2006-01-02 15:04")
		}
		extra := ""
		if s := scheduler.SummarizeDelivery(t.Delivery); s != "" {
			extra = "\n推送: " + s
		}
		return fmt.Sprintf("定时任务已更新\nID: %s\n名称: %s\n操作: %s\n时间: %02d:%02d\n下次执行: %s%s", t.ID, t.Name, t.Action, t.Hour, t.Minute, next, extra)
	}
	return "定时任务已更新"
}

// filterScheduledTasksForBot ensures a profile-bound handler cannot enumerate
// the shared scheduler's desktop or another bot's task actions/targets.
func (h *IMMessageHandler) filterScheduledTasksForBot(tasks []scheduler.ScheduledTask) []scheduler.ScheduledTask {
	profileID := ""
	if h != nil {
		profileID = strings.TrimSpace(h.lansengerBotProfileID)
	}
	if profileID == "" {
		return tasks
	}
	out := make([]scheduler.ScheduledTask, 0, len(tasks))
	for _, task := range tasks {
		owner := strings.TrimSpace(task.BotProfileID)
		if owner == "" && task.Delivery != nil {
			owner = strings.TrimSpace(task.Delivery.BotProfileID)
		}
		if owner == profileID {
			out = append(out, task)
		}
	}
	return out
}

func (h *IMMessageHandler) scheduledTaskForBot(manager *scheduler.Manager, id string) *scheduler.ScheduledTask {
	if manager == nil {
		return nil
	}
	task := manager.Get(id)
	if task == nil {
		return nil
	}
	if len(h.filterScheduledTasksForBot([]scheduler.ScheduledTask{*task})) != 1 {
		return nil
	}
	return task
}

// toolListScheduleDeliveryTargets lists push destinations for a channel (generic).
// Args: channel (default lansenger), query (optional name/id filter).
func (h *IMMessageHandler) toolListScheduleDeliveryTargets(args map[string]interface{}) string {
	if h.app == nil {
		return "应用未初始化，无法查询投递目标"
	}
	channel := firstNonEmptyArg(
		stringVal(args, "channel"),
		stringVal(args, "platform"),
	)
	if channel == "" {
		channel = consumeRuntimePlatformFromToolArgs(args)
	}
	channel = scheduler.DefaultDeliveryChannel(channel)
	query := firstNonEmptyArg(
		stringVal(args, "query"),
		stringVal(args, "group_name"),
		stringVal(args, "name"),
	)
	profileID := h.lansengerBotProfileID
	text, err := h.app.listScheduleDeliveryTargetsForBot(channel, query, profileID)
	if err != nil {
		return fmt.Sprintf("查询投递目标失败: %s", err.Error())
	}
	return text
}

// parseAndResolveScheduleDelivery builds delivery from args (full object or shorthand)
// and resolves group_name → group_id via the channel's target catalog.
func (h *IMMessageHandler) parseAndResolveScheduleDelivery(args map[string]interface{}) (*scheduler.TaskDelivery, error) {
	profileID := h.lansengerBotProfileID
	d, err := parseScheduleDeliveryArgs(args)
	if err != nil {
		return nil, fmt.Errorf("delivery 配置无效: %w", err)
	}
	if d == nil {
		return nil, nil
	}
	bindLansengerDeliveryBotProfile(d, profileID)
	if h.app == nil {
		if err := d.EnsureResolved(); err != nil {
			return nil, fmt.Errorf("%w（无法查询通道目标：app 未初始化）", err)
		}
		return d, nil
	}
	if err := h.app.resolveScheduleDeliveryForBot(d, profileID); err != nil {
		return nil, err
	}
	return d, nil
}

// bindLansengerDeliveryBotProfile applies only trusted runtime metadata that
// was injected by the profile gateway. A model-visible delivery object cannot
// choose an arbitrary bot profile.
func bindLansengerDeliveryBotProfile(d *scheduler.TaskDelivery, profileID string) {
	if d == nil {
		return
	}
	d.Normalize()
	// Never trust bot_profile_id parsed from model-produced tool arguments.
	// A profile handler supplies its identity from private handler state below.
	d.BotProfileID = ""
	if d.Channel == scheduler.DeliveryChannelLansenger {
		d.BotProfileID = strings.TrimSpace(profileID)
	}
}

// scheduleArgsTouchDelivery reports whether args intend to set/clear delivery.
func scheduleArgsTouchDelivery(args map[string]interface{}) bool {
	return scheduler.ArgsTouchDelivery(args)
}

// parseScheduleDeliveryArgs accepts either delivery object or shorthand fields:
//
//	delivery: {enabled, channel, targets:[...]}
//	group_name / delivery_group_name + optional channel / mention_user_ids
//	group_id / delivery_group_id
//	user_id / delivery_user_id
func parseScheduleDeliveryArgs(args map[string]interface{}) (*scheduler.TaskDelivery, error) {
	if args == nil {
		return nil, nil
	}
	if raw, ok := args["delivery"]; ok {
		if raw == nil {
			return nil, nil
		}
		// Explicit empty object / disabled
		if m, ok := raw.(map[string]interface{}); ok {
			if len(m) == 0 {
				return nil, nil
			}
			if en, ok := m["enabled"].(bool); ok && !en {
				return nil, nil
			}
		}
		d, err := scheduler.ParseDeliveryFromAny(raw)
		if err != nil {
			return nil, err
		}
		if d != nil {
			return d, nil
		}
		// Fall through to shorthand when delivery was empty/null-like.
	}

	// Shorthand: build a single-target delivery so the agent need not construct nested JSON.
	groupName := firstNonEmptyArg(
		stringVal(args, "group_name"),
		stringVal(args, "delivery_group_name"),
	)
	groupID := firstNonEmptyArg(
		stringVal(args, "group_id"),
		stringVal(args, "delivery_group_id"),
	)
	userID := firstNonEmptyArg(
		stringVal(args, "user_id"),
		stringVal(args, "delivery_user_id"),
	)
	if groupName == "" && groupID == "" && userID == "" {
		return nil, nil
	}
	channel := firstNonEmptyArg(stringVal(args, "channel"), stringVal(args, "delivery_channel"))
	if channel == "" {
		channel = consumeRuntimePlatformFromToolArgs(args)
	}
	if channel == "" {
		channel = scheduler.DeliveryChannelLansenger
	}
	d := &scheduler.TaskDelivery{
		Enabled: true,
		Channel: channel,
		On:      scheduler.DeliveryOnSuccess,
	}
	if b, ok := args["fail_on_error"].(bool); ok {
		d.FailOnError = b
	}
	if userID != "" && groupID == "" && groupName == "" {
		d.Targets = []scheduler.DeliveryTarget{{
			Kind:   scheduler.DeliveryKindUser,
			UserID: userID,
		}}
	} else {
		tg := scheduler.DeliveryTarget{
			Kind:      scheduler.DeliveryKindGroup,
			GroupID:   groupID,
			GroupName: groupName,
		}
		if mentions := stringVal(args, "mention_user_ids"); mentions != "" {
			tg.MentionUserIDs = splitDeliveryIDList(mentions)
		}
		if b, ok := args["mention_all"].(bool); ok && b {
			tg.MentionAll = true
		}
		d.Targets = []scheduler.DeliveryTarget{tg}
	}
	d.Normalize()
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return d, nil
}

func splitDeliveryIDList(s string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\n' || r == '\t'
	}) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func firstNonEmptyArg(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// scheduleIntArg reads int-like tool args (JSON float64, Go int, etc.).
func scheduleIntArg(args map[string]interface{}, key string, def int) int {
	if args == nil {
		return def
	}
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float32:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return def
		}
		return int(i)
	default:
		return def
	}
}

func (h *IMMessageHandler) toolQueryAuditLog(args map[string]interface{}) string {
	if h.app == nil {
		return "审计日志未初始化"
	}
	_ = h.getAuditLog() // ensure
	if h.getAuditLog() == nil {
		return "审计日志未初始化"
	}

	filter := security.AuditFilter{}
	if since := stringVal(args, "since"); since != "" {
		if t, err := time.Parse(time.RFC3339, since); err == nil {
			filter.StartTime = &t
		}
	}
	if until := stringVal(args, "until"); until != "" {
		if t, err := time.Parse(time.RFC3339, until); err == nil {
			filter.EndTime = &t
		}
	}
	if tn := stringVal(args, "tool_name"); tn != "" {
		filter.ToolName = tn
	}
	if rl := stringVal(args, "risk_level"); rl != "" {
		filter.RiskLevels = []security.RiskLevel{security.RiskLevel(rl)}
	}

	entries, err := h.getAuditLog().Query(filter)
	if err != nil {
		return fmt.Sprintf("查询失败: %s", err.Error())
	}

	limit := 20
	if l, ok := args["limit"]; ok {
		if lf, ok := l.(float64); ok && lf > 0 {
			limit = int(lf)
		}
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}

	if len(entries) == 0 {
		return "没有找到匹配的审计记录"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("找到 %d 条审计记录:\n\n", len(entries)))
	for i, e := range entries {
		b.WriteString(fmt.Sprintf("%d. [%s] %s | 风险: %s | 决策: %s | 结果: %s\n",
			i+1, e.Timestamp.Format("01-02 15:04"), e.ToolName, e.RiskLevel, e.PolicyAction, e.Result))
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Web Search & Fetch Tools
// ---------------------------------------------------------------------------

func (h *IMMessageHandler) imToolContext() (context.Context, context.CancelFunc) {
	if h != nil && h.currentLoopCtx != nil {
		return h.currentLoopCtx.Context()
	}
	return context.Background(), func() {}
}

func (h *IMMessageHandler) toolWebSearch(args map[string]interface{}) string {
	query := stringVal(args, "query")
	if query == "" {
		return "缺少 query 参数"
	}
	maxResults := 8
	if n, ok := args["max_results"].(float64); ok && n > 0 {
		maxResults = int(n)
	}

	ctx, cancel := h.imToolContext()
	defer cancel()
	strategy := h.getWebSearchStrategy()
	if isLansengerGroupPublicWebToolCall(args) {
		strategy = lansengerGroupPublicWebSearchStrategy(strategy)
		ctx = websearch.WithPublicNetworkOnly(ctx)
	}
	response, err := websearch.SearchWithStrategyCtx(ctx, query, maxResults, strategy)
	if err != nil {
		return fmt.Sprintf("搜索失败: %s", err.Error())
	}
	results := response.Results
	if len(results) == 0 {
		return "未找到相关结果"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("搜索 \"%s\" 找到 %d 条结果:\n\n", query, len(results)))
	if response.Degraded {
		sb.WriteString("部分搜索引擎不可用，已使用浏览器兜底。若结果仍不含目标站点，请用 browser 工具直接打开该网站。\n\n")
	}
	for i, r := range results {
		sb.WriteString(fmt.Sprintf("%d. %s\n   %s\n", i+1, r.Title, r.URL))
		if r.Snippet != "" {
			sb.WriteString(fmt.Sprintf("   %s\n", r.Snippet))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// maxWebFetchDownloadBytes allows large PDFs / papers (logs saw 10MB+ arXiv PDFs).
const maxWebFetchDownloadBytes = 100 * 1024 * 1024

// hostDownloadSavedTrailer is appended only after a file has been written on
// the local host. Remote coding treats this exact trailer as download success.
const hostDownloadSavedTrailer = "下载过程日志: ~/.maclaw/logs/download.log"

// formatHostDownloadSaved is the receipt for a file this host wrote.
// The prose often already names the path ("文件已保存到 …"). The machine
// line is still required: the catalog-miss scan reads saved_path and would
// otherwise publish that download as the document this turn produced.
func formatHostDownloadSaved(content, saved string, bytesRead int, finalURL, rawURL string) string {
	saved = strings.TrimSpace(saved)
	msg := strings.TrimSpace(content)
	if msg == "" {
		msg = fmt.Sprintf("已保存到: %s", saved)
	}
	if saved != "" && !hostDownloadReceiptHasPath(msg) {
		msg = fmt.Sprintf("%s\nsaved_path: %s", msg, saved)
	}
	if bytesRead > 0 && !strings.Contains(msg, "字节") && !strings.Contains(strings.ToLower(msg), "bytes") {
		msg = fmt.Sprintf("%s\nsize_bytes: %d", msg, bytesRead)
	}
	if finalURL != "" && finalURL != rawURL {
		msg = fmt.Sprintf("%s\nfinal_url: %s", msg, finalURL)
	}
	return msg + "\n" + hostDownloadSavedTrailer
}

func hostDownloadReceiptHasPath(msg string) bool {
	for _, line := range strings.Split(msg, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "saved_path:") {
			return true
		}
	}
	return false
}

// hostDownloadSavedPaths reads the absolute paths a successful download wrote.
// The trailer is what makes the line a host save rather than a page that
// mentions the words.
func hostDownloadSavedPaths(result string) []string {
	if !strings.Contains(result, hostDownloadSavedTrailer) {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "saved_path:") {
			continue
		}
		path := strings.TrimSpace(strings.TrimPrefix(line, "saved_path:"))
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func (h *IMMessageHandler) toolWebFetch(args map[string]interface{}) string {
	rawURL := stringVal(args, "url")
	if rawURL == "" {
		return "缺少 url 参数"
	}

	offset := intArg(args, "offset", 0)
	maxChars := intArg(args, "max_chars", 16384)
	if _, ok := args["max_chars"]; ok && maxChars <= 0 {
		maxChars = 0
	}
	opts := &websearch.FetchOptions{Offset: offset, MaxChars: maxChars}
	if isLansengerGroupPublicWebToolCall(args) {
		// A group member may access only public HTTP(S) endpoints. This also
		// avoids cookies, proxy transport and browser-auth fallbacks.
		opts.PublicNetworkOnly = true
	}
	if renderJS, ok := args["render_js"].(bool); ok {
		opts.RenderJS = renderJS
	}
	// Accept save_path / output / dest so download-oriented callers share one path.
	savePath := ""
	for _, key := range []string{"save_path", "output", "dest", "path"} {
		if v := strings.TrimSpace(stringVal(args, key)); v != "" {
			savePath = v
			break
		}
	}
	// Same owner resolution as download_file / bash so containment checks agree.
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "web_fetch failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	if ownerID == "" && h != nil {
		ownerID = h.currentRuntimeOrLegacyPolicyOwnerID()
	}
	baseDir := h.toolDownloadBaseDirForOwner(ownerID)
	if savePath != "" {
		abs, errMsg := resolveDownloadSavePath(savePath, baseDir)
		if errMsg != "" {
			return errMsg
		}
		opts.SavePath = abs
		opts.MaxBytes = maxWebFetchDownloadBytes
		if opts.PublicNetworkOnly {
			opts.SaveRoot = baseDir
		}
	} else {
		// For text content, allow up to 2MB raw before extraction/windowing.
		opts.MaxBytes = 2 * 1024 * 1024
	}
	if t, ok := args["timeout"].(float64); ok && t > 0 {
		opts.TimeoutS = int(t)
	} else {
		opts.TimeoutS = intArg(args, "timeout", corelib.DefaultAgentTimeoutSec)
	}
	if opts.TimeoutS < corelib.MinAgentTimeoutSec {
		opts.TimeoutS = corelib.MinAgentTimeoutSec
	}
	if opts.TimeoutS > corelib.MaxAgentTimeoutSec {
		opts.TimeoutS = corelib.MaxAgentTimeoutSec
	}

	// via_browser: let the managed browser itself download (requires save_path).
	// Checked before buildFetchHeaders: via_browser does not need
	// use_browser_cookies to succeed (the browser has its own session), so a
	// failing cookie injection must not block it.
	if viaBrowser, _ := args["via_browser"].(bool); viaBrowser {
		if opts.SavePath == "" {
			return "via_browser 需要配合 save_path 使用（浏览器下载直接落盘，不返回文本）"
		}
		return h.downloadViaBrowserTool(rawURL, opts.SavePath, args)
	}

	// Optional request headers: explicit `headers` object, `cookie` shortcut,
	// and `use_browser_cookies` (reuse the live browser session's auth).
	if hdrs, errMsg := buildFetchHeaders(args, rawURL); errMsg != "" {
		return errMsg
	} else if len(hdrs) > 0 {
		opts.Headers = hdrs
	}

	// When MaClaw Hub / RapidSearch is enabled, HTTP(S) fetch and file
	// downloads share that proxy channel (same hub bearer token as search).
	if !opts.PublicNetworkOnly {
		if err := websearch.ApplyHubDownload(opts, h.getWebSearchStrategy()); err != nil {
			return fmt.Sprintf("抓取失败: %s", err.Error())
		}
	}

	// Use provider-aware fetch: TinyFish has better content extraction.
	// FetchWithProvider handles TinyFish routing, offset/maxChars windowing, and fallback.
	var fetchProvider corelib.WebSearchProvider
	if opts.HubDownload == nil && opts.SavePath == "" && !opts.PublicNetworkOnly && h != nil && h.app != nil {
		strategy := h.getWebSearchStrategy()
		for _, engine := range strategy.Engines {
			if !engine.Enabled {
				continue
			}
			// Provider-aware fetch follows the highest-priority enabled search
			// engine. TinyFish contributes enhanced extraction only when selected.
			if engine.ID == "tinyfish" && engine.APIKey != "" {
				fetchProvider = corelib.WebSearchProvider{Type: "tinyfish", Key: engine.APIKey, BaseURL: engine.BaseURL}
			}
			break
		}
	}

	ctx, cancel := h.imToolContext()
	defer cancel()
	result, err := websearch.FetchWithProviderCtx(ctx, rawURL, opts, fetchProvider)
	if err != nil {
		return fmt.Sprintf("抓取失败: %s", err.Error())
	}

	// If saved to file, return a stable absolute-path summary for the agent.
	if result.SavedTo != "" {
		saved := strings.TrimSpace(result.SavedTo)
		if saved == "" {
			saved = opts.SavePath
		}
		return formatHostDownloadSaved(result.Content, saved, result.BytesRead, result.URL, rawURL)
	}

	return projectLegacyWebFetchRequested(result, offset, rawURL)
}

// projectLegacyWebFetch keeps the existing text when the page fits. A wider
// UTF-8 page is cut so the continuation cursor is the first rune that did
// not fit and the assembled text stays inside the tool-result budget.
func projectLegacyWebFetch(result *websearch.FetchResult, offset int) string {
	return projectLegacyWebFetchRequested(result, offset, "")
}

func projectLegacyWebFetchRequested(result *websearch.FetchResult, offset int, requested string) string {
	if result == nil {
		return ""
	}
	text := formatLegacyWebFetch(result, offset, requested)
	if len(text) <= agent.WebFetchMaxToolResult {
		return text
	}
	page := *result
	return websearch.FitFetchPage(&page, agent.WebFetchMaxToolResult, func(page *websearch.FetchResult) string {
		return formatLegacyWebFetch(page, websearch.VisiblePageStart(page, offset), requested)
	})
}

func formatLegacyWebFetch(result *websearch.FetchResult, start int, requested string) string {
	if result == nil {
		return ""
	}
	if start < 0 {
		start = 0
	}
	end := start + utf8.RuneCountInString(result.Content)

	var sb strings.Builder
	if result.Title != "" {
		sb.WriteString(fmt.Sprintf("标题: %s\n", result.Title))
	}
	sb.WriteString(fmt.Sprintf("URL: %s\n", result.URL))
	sb.WriteString(fmt.Sprintf("类型: %s | 大小: %d 字节\n", result.ContentType, result.BytesRead))
	sb.WriteString(fmt.Sprintf("已读取: %d-%d / %d 字符\n", start, end, result.TotalChars))
	sb.WriteString(fmt.Sprintf("truncated: %t | has_more: %t | next_offset: %d\n\n", result.Truncated, result.HasMore, result.NextOffset))
	sb.WriteString(result.Content)
	if result.HasMore {
		sb.WriteString(fmt.Sprintf("\n\n--- 完整性信号 ---\nhas_more: true\nnext_offset: %d\n继续读取时请传入 offset=%d\n", result.NextOffset, result.NextOffset))
		if continueURL := websearch.ContinueFetchURL(requested, result.URL); continueURL != "" {
			sb.WriteString("url=" + continueURL + "\n")
		}
	} else if result.ResponseClipped {
		sb.WriteString("\n" + legacyWebFetchClippedNote)
	}
	return sb.String()
}

// legacyWebFetchClippedNote matches the desktop/Hub sentence, in the
// legacy surface's language. A later preview keeps this exact line.
const legacyWebFetchClippedNote = "响应在已获取的前缀之后仍有内容。以上文本不是整篇文档。"

// toolDownloadFile downloads a URL into the session workbench directory.
// Prefer this (or web_fetch with save_path) over installing ClawHub wget/curl skills.
func (h *IMMessageHandler) toolDownloadFile(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "download_file failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	if ownerID == "" && h != nil {
		ownerID = h.currentRuntimeOrLegacyPolicyOwnerID()
	}
	rawURL := strings.TrimSpace(stringVal(args, "url"))
	if rawURL == "" {
		return "缺少 url 参数"
	}
	savePath := ""
	for _, key := range []string{"save_path", "output", "dest", "path", "filename"} {
		if v := strings.TrimSpace(stringVal(args, key)); v != "" {
			savePath = v
			break
		}
	}
	if savePath == "" {
		// Default filename from URL path under the working directory.
		savePath = downloadFileNameFromURL(rawURL)
	}
	base := h.toolDownloadBaseDirForOwner(ownerID)
	absPath, errMsg := resolveDownloadSavePath(savePath, base)
	if errMsg != "" {
		return errMsg
	}
	log.Printf("[download_file] url=%q save_path=%q workdir=%q abs=%q owner=%q", rawURL, savePath, base, absPath, ownerID)
	// via_browser: let the managed browser itself perform the download
	// (Browser.setDownloadBehavior); used when HTTP-level fetching is blocked.
	if viaBrowser, _ := args["via_browser"].(bool); viaBrowser {
		return h.downloadViaBrowserTool(rawURL, absPath, args)
	}
	fetchArgs := map[string]interface{}{
		"url":       rawURL,
		"save_path": absPath, // absolute under workdir; toolWebFetch re-checks with same owner base
	}
	if t, ok := args["timeout"]; ok {
		fetchArgs["timeout"] = t
	}
	// Pass through optional request-header controls (anti-bot scenarios).
	for _, key := range []string{"headers", "cookie", "use_browser_cookies"} {
		if v, ok := args[key]; ok {
			fetchArgs[key] = v
		}
	}
	// Re-inject owner so toolWebFetch resolves the same workbench (consume removed it above).
	if strings.TrimSpace(ownerID) != "" {
		fetchArgs[registeredToolPolicyOwnerIDField] = ownerID
	}
	return h.toolWebFetch(fetchArgs)
}
