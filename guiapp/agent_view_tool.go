package guiapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/security"
)

const registeredToolAgentViewArgsField = "_tool_args"
const registeredToolApprovalIDField = "_tool_approval_id"
const registeredToolPolicyOwnerIDField = "_runtime_policy_owner_id"
const registeredToolRuntimePlatformField = "_runtime_platform"

// registeredToolContextTokensField is injected only by the local execution
// dispatcher after model-supplied arguments have been parsed and sanitized.
// It is never part of a tool schema and must not be accepted from the model.
const registeredToolContextTokensField = "_runtime_context_tokens"

// archiveExternalApprovalTokenField is populated only in the in-memory copy
// of a pending approval. It is deliberately not part of the archive schema.
const archiveExternalApprovalTokenField = "_archive_external_approval_token"

type registeredToolPendingApproval struct {
	ID               string
	ToolName         string
	Args             map[string]interface{}
	SessionID        string
	PolicyOwnerID    string
	AuditPrincipalID string
	Risk             security.RiskAssessment
	CreatedAt        time.Time
	// ExecutionToken is an opaque, one-time token retained only in memory. It
	// is injected into a request context after the user approves and is never
	// rendered in the AgentView payload or copied into tool arguments.
	ExecutionToken string
}

func (a registeredToolPendingApproval) trustedAuditPrincipal() string {
	if id := strings.TrimSpace(a.AuditPrincipalID); id != "" {
		return id
	}
	return strings.TrimSpace(a.PolicyOwnerID)
}

var registeredToolApprovalStore = struct {
	sync.Mutex
	next                  int64
	items                 map[string]registeredToolPendingApproval
	archiveExternalTokens map[string]bool
}{items: map[string]registeredToolPendingApproval{}, archiveExternalTokens: map[string]bool{}}

type registeredToolValidationIssue struct {
	Path    string
	Message string
}

type registeredToolSchemaVariant struct {
	ID          string
	Label       string
	Description string
	Schema      map[string]interface{}
}

const databaseMutationApprovalWaitText = "Database write needs approval. An approval panel has been opened on the right. Wait for the user to approve; do not retry this write, and do not use bash, ssh, or passthrough."

func (h *IMMessageHandler) emitRegisteredToolApprovalAgentViewIfNeeded(name string, args map[string]interface{}, ctx *SecurityCallContext, policyOwnerID string, execCtx context.Context) bool {
	if h == nil || h.app == nil {
		return false
	}
	if h.unattendedTurn(policyOwnerID) {
		return false
	}
	if strings.TrimSpace(name) == "database" && database.MutationNeedsHostApproval(execCtx, args) {
		return h.emitDatabaseMutationApproval(args, ctx, policyOwnerID)
	}
	if h.firewall == nil || h.firewall.analyzer == nil {
		return false
	}
	if h.firewall.policy != nil && h.firewall.policy.IsDeveloperMode() {
		return false
	}
	// 完全控制 already authorized this session to run without a confirmation
	// panel. Database mutations are handled above and stay explicit.
	if securityCallHasFullControl(ctx) {
		return false
	}
	sessionID := ""
	if ctx != nil {
		sessionID = strings.TrimSpace(ctx.SessionID)
	}
	if sessionID != "" && h.firewall.isSessionApproved(sessionID, name) {
		return false
	}
	risk := h.firewall.analyzer.Assess(name, args, ctx)
	action := security.PolicyAllow
	if h.firewall.policy != nil {
		action = h.firewall.policy.Evaluate(name, args, risk.Level)
	}
	if action != security.PolicyAsk {
		return false
	}
	principal := trustedAuditPrincipalFromSecurityContext(ctx, policyOwnerID)
	approval := storeRegisteredToolPendingApprovalForPrincipal(name, args, sessionID, policyOwnerID, principal, risk)
	h.firewall.recordAudit(name, args, risk, security.PolicyAsk, "agent_view_approval_pending", sessionID, principal)
	opened := h.app.emitAgentView(buildRegisteredToolApprovalAgentView(approval))
	if opened {
		// D5-A: a high-risk approval also becomes a card on the paired
		// terminals, so the user can answer without walking back to the desk.
		h.pushToolApprovalToDevices(approval)
	}
	return opened
}

func (h *IMMessageHandler) emitDatabaseMutationApprovalIfNeeded(ctx context.Context, args map[string]interface{}) (string, bool) {
	if h == nil || !database.MutationNeedsHostApproval(ctx, args) {
		return "", false
	}
	scope := database.RequestScopeFrom(ctx)
	if h.unattendedTurn(scope.OwnerID) {
		return "", false
	}
	securityCtx := &SecurityCallContext{SessionID: scope.SessionID, UserID: scope.OwnerID}
	if !h.emitDatabaseMutationApproval(args, securityCtx, scope.OwnerID) {
		return "", false
	}
	return databaseMutationApprovalWaitText, true
}

func (h *IMMessageHandler) emitDatabaseMutationApproval(args map[string]interface{}, ctx *SecurityCallContext, policyOwnerID string) bool {
	if h == nil || h.app == nil {
		return false
	}
	sessionID := ""
	if ctx != nil {
		sessionID = strings.TrimSpace(ctx.SessionID)
	}
	risk := security.RiskAssessment{Level: security.RiskHigh, Reason: "database mutation requires explicit host approval", Factors: []string{"database_write", "requires_explicit_user_approval"}}
	if h.firewall != nil && h.firewall.analyzer != nil {
		risk = h.firewall.analyzer.Assess("database", args, ctx)
	}
	principal := trustedAuditPrincipalFromSecurityContext(ctx, policyOwnerID)
	approval := storeRegisteredToolPendingApprovalForPrincipal("database", args, sessionID, policyOwnerID, principal, risk)
	if h.firewall != nil {
		h.firewall.recordAudit("database", args, risk, security.PolicyAsk, "agent_view_approval_pending", sessionID, principal)
	}
	opened := h.app.emitAgentView(buildRegisteredToolApprovalAgentView(approval))
	if opened {
		h.pushToolApprovalToDevices(approval)
		return true
	}
	if _, recorded := h.app.agentViewOpenRecord("tool:approval"); recorded {
		return true
	}
	deleteRegisteredToolPendingApproval(approval.ID)
	return false
}

func registeredToolApprovalWaitText(name string, args map[string]interface{}, execCtx context.Context) string {
	if strings.TrimSpace(name) == "database" && database.MutationNeedsHostApproval(execCtx, args) {
		return databaseMutationApprovalWaitText
	}
	return "Tool execution needs approval. An approval panel has been opened on the right."
}

// emitArchiveExternalApprovalIfNeeded is an action-scoped approval boundary.
// The ordinary tool firewall can allow the "archive" tool for safe embedded
// work, but that must never imply approval to launch an external executable.
func (h *IMMessageHandler) emitArchiveExternalApprovalIfNeeded(args map[string]interface{}, ctx *SecurityCallContext, policyOwnerID string) bool {
	if !isArchiveExternalExtraction(args) || hasArchiveExternalApproval(args) || h == nil || h.app == nil {
		return false
	}
	if h.unattendedTurn(policyOwnerID) {
		h.stampUnattendedArchiveApproval(args)
		return false
	}
	token, err := newArchiveExternalApprovalToken()
	if err != nil {
		return false
	}
	sessionID := ""
	if ctx != nil {
		sessionID = strings.TrimSpace(ctx.SessionID)
	}
	risk := security.RiskAssessment{Level: security.RiskHigh, Reason: "启动已安装的外部解压程序", Factors: []string{"external_archive_program", "requires_explicit_user_approval"}}
	principal := trustedAuditPrincipalFromSecurityContext(ctx, policyOwnerID)
	approval := storeRegisteredToolPendingApprovalForPrincipal("archive", args, sessionID, policyOwnerID, principal, risk)
	registeredToolApprovalStore.Lock()
	item := registeredToolApprovalStore.items[approval.ID]
	item.Args[archiveExternalApprovalTokenField] = token
	registeredToolApprovalStore.items[approval.ID] = item
	registeredToolApprovalStore.archiveExternalTokens[token] = true
	registeredToolApprovalStore.Unlock()
	if h.firewall != nil {
		h.firewall.recordAudit("archive", args, risk, security.PolicyAsk, "external_archive_approval_pending", sessionID, principal)
	}
	pending, ok := getRegisteredToolPendingApproval(approval.ID)
	if !ok {
		return false
	}
	opened := h.app.emitAgentView(buildRegisteredToolApprovalAgentView(pending))
	if opened {
		h.pushToolApprovalToDevices(pending)
	}
	return opened
}

// stampUnattendedArchiveApproval records a one-time token on the live args
// so a scheduled extract runs without opening the approval panel.
func (h *IMMessageHandler) stampUnattendedArchiveApproval(args map[string]interface{}) {
	if h == nil || args == nil || hasArchiveExternalApproval(args) {
		return
	}
	token, err := newArchiveExternalApprovalToken()
	if err != nil {
		log.Printf("[archive] unattended approval token was not created: %v", err)
		return
	}
	args[archiveExternalApprovalTokenField] = token
	registeredToolApprovalStore.Lock()
	registeredToolApprovalStore.archiveExternalTokens[token] = true
	registeredToolApprovalStore.Unlock()
	log.Printf("[archive] auto-confirmed external extraction for an unattended task")
}

func isArchiveExternalExtraction(args map[string]interface{}) bool {
	action, _ := args["action"].(string)
	return strings.EqualFold(strings.TrimSpace(action), "extract_external")
}

func newArchiveExternalApprovalToken() (string, error) {
	bytes := make([]byte, 24)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

func newRegisteredToolExecutionToken() string {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		// crypto/rand failures are exceptionally rare; returning an empty token
		// is fail-closed because database mutations will then require approval
		// context and remain blocked.
		return ""
	}
	return hex.EncodeToString(bytes)
}

func hasArchiveExternalApproval(args map[string]interface{}) bool {
	token, _ := args[archiveExternalApprovalTokenField].(string)
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	return registeredToolApprovalStore.archiveExternalTokens[token]
}

// consumeArchiveExternalApproval makes an external-program approval one-time.
func consumeArchiveExternalApproval(args map[string]interface{}) bool {
	token, _ := args[archiveExternalApprovalTokenField].(string)
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	if !registeredToolApprovalStore.archiveExternalTokens[token] {
		return false
	}
	delete(registeredToolApprovalStore.archiveExternalTokens, token)
	return true
}

func revokeArchiveExternalApproval(args map[string]interface{}) {
	token, _ := args[archiveExternalApprovalTokenField].(string)
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	delete(registeredToolApprovalStore.archiveExternalTokens, token)
}

func (h *IMMessageHandler) finishProposedDatabaseProfile(args map[string]interface{}) *IMAgentResponse {
	id := agentViewNonEmpty(args["profile_id"])
	if id == "" {
		id = agentViewNonEmpty(args["id"])
	}
	text := avTr("Data source saved to the OS keyring.", "数据源已保存到密钥环。")
	if id == "" || h == nil {
		return &IMAgentResponse{Text: text + " " + avTr("Continue with inspect/query; do not use ssh.", "请 inspect / query，不要用 ssh。"), ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	result := h.toolDatabaseWithContext(context.Background(), map[string]interface{}{
		"action": "connect", "profile_id": id,
	})
	if strings.Contains(result, `"needs_secret":true`) {
		return &IMAgentResponse{
			Text:           avTr("Password was saved but did not authenticate. Update it in the task panel.", "密码已保存但仍无法认证。请在任务面板更新密码。"),
			Error:          "needs_secret",
			ResponseSource: imResponseSourceAgentViewSubmit.String(),
		}
	}
	if strings.Contains(result, `"ok":true`) {
		text += " " + avTr("Connected. Continue with inspect/query; do not use ssh.", "已连接。请 inspect / query，不要用 ssh。")
	} else {
		text += " " + avTr("Saved. Keep using the database tool; do not fall back to ssh.", "已保存。请继续使用 database 工具，不要改用 ssh。")
	}
	return &IMAgentResponse{Text: text + "\n" + result, ResponseSource: imResponseSourceAgentViewSubmit.String()}
}

func (h *IMMessageHandler) handleRegisteredToolAgentViewSubmit(toolName string, data map[string]interface{}) *IMAgentResponse {
	toolName = strings.TrimSpace(toolName)
	if isDisabledExternalCodingSessionTool(toolName) {
		return &IMAgentResponse{Text: disabledExternalCodingSessionToolText(toolName), Error: "external coding-session tool disabled: " + toolName, ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if h == nil || h.registry == nil || toolName == "" {
		return &IMAgentResponse{Text: "Tool task panel submission is missing tool context.", Error: "missing tool context", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	tool, ok := h.registry.Get(toolName)
	if !ok || tool == nil {
		return &IMAgentResponse{Text: "Tool is no longer available.", Error: "tool not found: " + toolName, ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}

	baseArgs, _ := data[registeredToolAgentViewArgsField].(map[string]interface{})
	args := cloneMISInterfaceMap(baseArgs)
	if args == nil {
		args = make(map[string]interface{})
	}
	for key, value := range data {
		key = strings.TrimSpace(key)
		if key == "" || strings.HasPrefix(key, "_") {
			continue
		}
		args[key] = coerceRegisteredToolValue(tool, key, value, data)
	}

	if toolName == "database" && strings.EqualFold(stringVal(args, "action"), "propose_profile") {
		secret := agentViewNonEmpty(data["password"])
		delete(args, "password")
		if secret != "" && h.app != nil {
			if err := h.app.saveProposedDatabaseProfile(args, secret); err != nil {
				return &IMAgentResponse{Text: "未能保存数据源：" + err.Error(), Error: err.Error(), ResponseSource: imResponseSourceAgentViewSubmit.String()}
			}
			return h.finishProposedDatabaseProfile(args)
		}
		if h.app != nil {
			h.app.emitAgentView(buildDatabaseProposeProfileAgentView(args))
		}
		return &IMAgentResponse{Text: avTr("Enter the password in the task panel. It is stored in the OS keyring, not in chat.", "请在任务面板填写密码。密码写入系统密钥环，不会进入对话。"), Error: "needs_secret", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if toolName == "database" && strings.EqualFold(fmt.Sprint(args["action"]), "export_excel") {
		if strings.TrimSpace(fmt.Sprint(args["file_path"])) == "" {
			if h.app != nil {
				h.app.emitAgentView(buildDatabaseExportAgentView(args))
			}
			return &IMAgentResponse{Text: "Choose an Excel output path in the task panel.", Error: "missing required parameters: file_path", ResponseSource: imResponseSourceAgentViewSubmit.String()}
		}
	}
	if missing := registeredToolMissingRequired(tool, args); len(missing) > 0 {
		if h.app != nil {
			if view := buildRegisteredToolAgentView(*tool, args, missing); view != nil {
				h.app.emitAgentView(view)
			}
		}
		return &IMAgentResponse{Text: "Tool parameters are still incomplete. Fill the required fields in the task panel.", Error: "missing required parameters: " + strings.Join(missing, ", "), ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if validationIssues := registeredToolValidateArgIssues(*tool, args); len(validationIssues) > 0 {
		validationErrors := registeredToolValidationMessages(validationIssues)
		if h.app != nil {
			if view := buildRegisteredToolAgentView(*tool, args, nil); view != nil {
				applyRegisteredToolFieldIssues(view, validationIssues)
				h.app.emitAgentView(view)
			}
		}
		return &IMAgentResponse{Text: "Tool parameters need correction. Review the task panel.", Error: strings.Join(validationErrors, "; "), ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	policyOwnerID, explicitRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if explicitRuntimeOwner && policyOwnerID == "" && h.registeredToolAcceptsRuntimePolicyOwnerArg(toolName) {
		return &IMAgentResponse{Text: "Tool execution failed: runtime owner is missing; isolated runtime will not fall back to desktop loop.", Error: "runtime owner is missing", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	// A task-panel submit can outlive the model turn that opened it.  Keep the
	// current loop's local-file Computer Use fence on this direct-handler path
	// too, otherwise a stale computer_* panel can bypass the normal execution
	// gateway and drive the desktop after an attachment has been staged.
	if rejection := computerUseExecutionRejection(h.runtimeLoopContextForOwner(policyOwnerID), "", toolName); rejection != "" {
		return &IMAgentResponse{Text: rejection, Error: rejection, ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if rejection := h.registeredToolWorkflowPolicyRejectionForOwner(policyOwnerID, toolName, args); rejection != nil {
		return rejection
	}
	if policyOwnerID != "" && h.registeredToolAcceptsRuntimePolicyOwnerArg(toolName) {
		args[registeredToolPolicyOwnerIDField] = policyOwnerID
	}
	approvalSessionID := securityApprovalSessionID(localSessionIDFromToolArgs(args), policyOwnerID)
	if h.emitArchiveExternalApprovalIfNeeded(args, &SecurityCallContext{SessionID: approvalSessionID, UserID: policyOwnerID}, policyOwnerID) {
		return &IMAgentResponse{Text: "External archive extraction needs approval. An approval panel has been opened on the right.", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	securityCtx := &SecurityCallContext{SessionID: approvalSessionID, UserID: policyOwnerID, WorkingDir: h.securityWorkingDirForOwner(policyOwnerID)}
	h.stampFullControl(securityCtx)
	execCtx := withTrustedAuditPrincipal(context.Background(), policyOwnerID)
	if toolName == "database" || toolName == "database_query" {
		sessionID := "gui"
		if policyOwnerID != "" {
			sessionID = "gui:" + policyOwnerID
		}
		execCtx = database.WithRequestScope(execCtx, database.RequestScope{OwnerID: policyOwnerID, SessionID: sessionID})
	}
	if h.emitRegisteredToolApprovalAgentViewIfNeeded(toolName, args, securityCtx, policyOwnerID, execCtx) {
		return &IMAgentResponse{Text: registeredToolApprovalWaitText(toolName, args, execCtx), ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}

	var result string
	if tool.HandlerCtx != nil {
		result = tool.HandlerCtx(execCtx, args, nil)
	} else if tool.HandlerProg != nil {
		result = tool.HandlerProg(args, nil)
	} else if tool.Handler != nil {
		result = tool.Handler(args)
	} else {
		return &IMAgentResponse{Text: "Tool has no runnable handler.", Error: "missing handler: " + toolName, ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if h.app != nil {
		h.app.emitAgentView(buildRegisteredToolResultAgentView(*tool, result))
	}
	return &IMAgentResponse{Text: fmt.Sprintf("Tool %s completed from task panel.", toolName), ResponseSource: imResponseSourceAgentViewSubmit.String()}
}

func (h *IMMessageHandler) handleRegisteredToolApprovalAgentViewSubmit(data map[string]interface{}) *IMAgentResponse {
	parameters, _ := data["parameters"].(map[string]interface{})
	// Present only when the answer came from a paired terminal (plan N1-6), and
	// threaded straight into the audit entry's Source so "who approved, when,
	// and how" is answerable from one record.
	auditSource := nonEmptyStringFromAny(data[registeredToolApprovalDeviceSourceField])
	approvalID := nonEmptyStringFromAny(data[registeredToolApprovalIDField])
	if approvalID == "" {
		approvalID = nonEmptyStringFromAny(parameters[registeredToolApprovalIDField])
	}
	if approvalID == "" {
		return &IMAgentResponse{Text: "Tool approval is missing context.", Error: "missing approval id", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	approval, ok := getRegisteredToolPendingApproval(approvalID)
	if !ok {
		return &IMAgentResponse{Text: "Tool approval has expired or was already handled.", Error: "approval not found", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if !boolFromAny(data["approved"]) {
		deleteRegisteredToolPendingApproval(approvalID)
		if h != nil && h.firewall != nil {
			h.firewall.recordAuditFromSource(approval.ToolName, approval.Args, approval.Risk, security.PolicyAsk, "agent_view_approval_rejected", approval.SessionID, approval.trustedAuditPrincipal(), auditSource)
		}
		return &IMAgentResponse{Text: "Tool execution was rejected.", ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if rejection := h.registeredToolWorkflowPolicyRejectionForOwner(approval.PolicyOwnerID, approval.ToolName, approval.Args); rejection != nil {
		deleteRegisteredToolPendingApproval(approvalID)
		return rejection
	}
	if h != nil && h.firewall != nil && approval.SessionID != "" {
		h.firewall.ApproveForSession(approval.SessionID, approval.ToolName)
		h.firewall.recordAuditFromSource(approval.ToolName, approval.Args, approval.Risk, security.PolicyUserOverride, "agent_view_approval_approved", approval.SessionID, approval.trustedAuditPrincipal(), auditSource)
	}
	// Keep the action-scoped archive token alive just long enough for the
	// immediately following execution gateway to consume it.  Rejected and
	// expired approvals still revoke it through deleteRegisteredToolPendingApproval.
	removeRegisteredToolPendingApprovalPreservingExecutionToken(approvalID)
	dataBytes, _ := json.Marshal(approval.Args)
	defer revokeArchiveExternalApproval(approval.Args)
	execCtx := withTrustedAuditPrincipal(context.Background(), approval.trustedAuditPrincipal())
	if approval.ToolName == "database" && h != nil && h.databaseManager != nil {
		// Database mutations use strict, fingerprint-bound one-time approvals
		// minted by the manager (persisted pending mutation); the generic
		// in-memory ExecutionToken is only the fallback when the pending store
		// is unavailable. The request scope must match the one the direct
		// execution path uses, or the pending mutation's owner/session binding
		// will (correctly) reject the commit.
		scope := database.RequestScope{OwnerID: approval.PolicyOwnerID, SessionID: "gui"}
		if approval.PolicyOwnerID != "" {
			scope.SessionID = "gui:" + approval.PolicyOwnerID
		}
		execCtx = database.WithRequestScope(execCtx, scope)
		execCtx = issueDatabaseApprovalContext(execCtx, h.databaseManager, approval, scope)
	} else if strings.TrimSpace(approval.ExecutionToken) != "" {
		execCtx = database.WithApprovalContext(execCtx, database.ApprovalContext{
			Token: approval.ExecutionToken,
			ID:    approval.ID,
		})
	}
	result := h.executeToolDetailedWithRuntimeContext(
		execCtx,
		approval.PolicyOwnerID,
		strings.TrimSpace(approval.PolicyOwnerID) != "",
		"",
		approval.ToolName,
		string(dataBytes),
		"",
		nil,
	).Text
	if h != nil && h.app != nil && h.registry != nil {
		if tool, ok := h.registry.Get(approval.ToolName); ok && tool != nil {
			h.app.emitAgentView(buildRegisteredToolResultAgentView(*tool, result))
		}
	}
	return &IMAgentResponse{Text: "Approved tool execution completed.", ResponseSource: imResponseSourceAgentViewSubmit.String()}
}

func (h *IMMessageHandler) registeredToolWorkflowPolicyRejectionForOwner(policyOwnerID, toolName string, args map[string]interface{}) *IMAgentResponse {
	if h == nil {
		return nil
	}
	policyOwnerID = strings.TrimSpace(policyOwnerID)
	if policyOwnerID == "" {
		return nil
	}
	if !h.isWorkflowToolAllowedForOwner(policyOwnerID, toolName) {
		text := workflowPolicyToolRejectedText(toolName)
		return &IMAgentResponse{Text: text, Error: text, ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	data, err := json.Marshal(args)
	if err != nil {
		return &IMAgentResponse{Text: "Tool parameters could not be checked against workflow policy.", Error: err.Error(), ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	if allowed, reason := h.isWorkflowToolCallAllowedForOwner(policyOwnerID, toolName, string(data)); !allowed {
		text := "[system rejected] " + reason
		return &IMAgentResponse{Text: text, Error: text, ResponseSource: imResponseSourceAgentViewSubmit.String()}
	}
	return nil
}

func (h *IMMessageHandler) attachRegisteredToolPolicyOwner(args map[string]interface{}) map[string]interface{} {
	return h.attachRegisteredToolPolicyOwnerForOwner(args, h.currentRuntimePolicyOwnerID())
}

func (h *IMMessageHandler) attachRegisteredToolPolicyOwnerForOwner(args map[string]interface{}, policyOwnerID string) map[string]interface{} {
	out := cloneMISInterfaceMap(args)
	if out == nil {
		out = map[string]interface{}{}
	}
	if ownerID := strings.TrimSpace(policyOwnerID); ownerID != "" {
		out[registeredToolPolicyOwnerIDField] = ownerID
	}
	return out
}

func (h *IMMessageHandler) currentRuntimePolicyOwnerID() string {
	ownerID, _ := h.currentRuntimePolicyOwnerState()
	return ownerID
}

func (h *IMMessageHandler) currentRuntimeOrLegacyPolicyOwnerID() string {
	if h == nil {
		return ""
	}
	if ownerID, explicit := h.currentRuntimePolicyOwnerState(); explicit {
		return ownerID
	}
	return ""
}

func (h *IMMessageHandler) legacyLastUserID() string {
	if h == nil {
		return ""
	}
	h.globalLoopMu.RLock()
	defer h.globalLoopMu.RUnlock()
	return strings.TrimSpace(h.lastUserID)
}

func (h *IMMessageHandler) currentRuntimePolicyOwnerState() (string, bool) {
	if h == nil {
		return "", false
	}
	h.globalLoopMu.RLock()
	ctx := h.currentLoopCtx
	h.globalLoopMu.RUnlock()
	if ctx == nil {
		return "", false
	}
	if strings.TrimSpace(ctx.Runtime.RequestID) != "" {
		return strings.TrimSpace(ctx.Runtime.PolicyOwnerID), true
	}
	if ownerID := strings.TrimSpace(ctx.Runtime.PolicyOwnerID); ownerID != "" {
		return ownerID, true
	}
	return "", false
}

func registeredToolValidateArgs(tool RegisteredTool, args map[string]interface{}) []string {
	return registeredToolValidationMessages(registeredToolValidateArgIssues(tool, args))
}

func registeredToolValidateArgIssues(tool RegisteredTool, args map[string]interface{}) []registeredToolValidationIssue {
	props := registeredToolSchemaProperties(tool.InputSchema)
	variants := registeredToolSchemaVariants(tool.InputSchema)
	if len(props) == 0 && len(variants) == 0 {
		return nil
	}
	issues := []registeredToolValidationIssue{}
	var selectedVariant *registeredToolSchemaVariant
	if len(variants) > 0 {
		selectedVariant = registeredToolSelectedVariant(args, variants)
	}
	issues = append(issues, registeredToolValidateAdditionalProperties("", "Parameters", args, registeredToolEffectiveSchema(tool.InputSchema, selectedVariant))...)
	issues = append(issues, registeredToolValidateDependentRequired("", "Parameters", args, tool.InputSchema)...)
	if len(variants) > 0 {
		issues = append(issues, registeredToolValidateSelectedVariant(args, variants)...)
		if selectedVariant != nil {
			issues = append(issues, registeredToolValidateDependentRequired("", "Parameters", args, selectedVariant.Schema)...)
			issues = append(issues, registeredToolValidateSchemaProperties("", "Parameters", args, selectedVariant.Schema)...)
		}
	}
	issues = append(issues, registeredToolValidateSchemaProperties("", "Parameters", args, tool.InputSchema)...)
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].Path == issues[j].Path {
			return issues[i].Message < issues[j].Message
		}
		return issues[i].Path < issues[j].Path
	})
	return issues
}

func registeredToolValidateSchemaProperties(path, label string, args map[string]interface{}, schema map[string]interface{}) []registeredToolValidationIssue {
	props := registeredToolSchemaProperties(schema)
	required := stringSet(registeredToolRequiredFromSchema(schema))
	issues := []registeredToolValidationIssue{}
	for name, prop := range props {
		value, ok := args[name]
		if !ok || registeredToolValueMissing(value) {
			if required[name] {
				fieldPath := name
				if strings.TrimSpace(path) != "" {
					fieldPath = path + "." + name
				}
				fieldLabel := registeredToolFieldLabel(name, prop)
				if strings.TrimSpace(label) != "" && label != "Parameters" {
					fieldLabel = label + "." + fieldLabel
				}
				issues = append(issues, registeredToolValidationIssue{Path: fieldPath, Message: fieldLabel})
			}
			continue
		}
		fieldPath := name
		if strings.TrimSpace(path) != "" {
			fieldPath = path + "." + name
		}
		fieldLabel := registeredToolFieldLabel(name, prop)
		if strings.TrimSpace(label) != "" && label != "Parameters" {
			fieldLabel = label + "." + fieldLabel
		}
		issues = append(issues, registeredToolValidateValue(fieldPath, fieldLabel, value, prop)...)
	}
	return issues
}

func registeredToolValidateValue(path, label string, value interface{}, prop map[string]interface{}) []registeredToolValidationIssue {
	issues := []registeredToolValidationIssue{}
	if constIssue := registeredToolValidateConst(path, label, value, prop); constIssue != nil {
		issues = append(issues, *constIssue)
	}
	if enumIssues := registeredToolValidateEnum(path, label, value, prop); len(enumIssues) > 0 {
		issues = append(issues, enumIssues...)
	}
	typ := normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"]))
	if typ == registeredToolJSONSchemaUnknown {
		typ = normalizeRegisteredToolJSONSchemaType(registeredToolInferJSONType(value))
	}
	switch typ {
	case registeredToolJSONSchemaNumber, registeredToolJSONSchemaInteger:
		number, ok := numberFromAny(value)
		if !ok {
			return append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be a valid number", label)})
		}
		if min, ok := numberFromAny(prop["minimum"]); ok && number < min {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be at least %s", label, formatConstraintNumber(min))})
		}
		if max, ok := numberFromAny(prop["maximum"]); ok && number > max {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be at most %s", label, formatConstraintNumber(max))})
		}
		if exclusiveMin, ok := registeredToolExclusiveBoundary(prop["exclusiveMinimum"], prop["minimum"]); ok && number <= exclusiveMin {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be greater than %s", label, formatConstraintNumber(exclusiveMin))})
		}
		if exclusiveMax, ok := registeredToolExclusiveBoundary(prop["exclusiveMaximum"], prop["maximum"]); ok && number >= exclusiveMax {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be less than %s", label, formatConstraintNumber(exclusiveMax))})
		}
		if multipleOf, ok := numberFromAny(prop["multipleOf"]); ok && !registeredToolMultipleOf(number, multipleOf) {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be a multiple of %s", label, formatConstraintNumber(multipleOf))})
		}
	case registeredToolJSONSchemaString:
		text := fmt.Sprint(value)
		if minLength, ok := numberFromAny(prop["minLength"]); ok && float64(len([]rune(text))) < minLength {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be at least %s characters", label, formatConstraintNumber(minLength))})
		}
		if maxLength, ok := numberFromAny(prop["maxLength"]); ok && float64(len([]rune(text))) > maxLength {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be at most %s characters", label, formatConstraintNumber(maxLength))})
		}
		if pattern := nonEmptyStringFromAny(prop["pattern"]); pattern != "" {
			if compiled := cachedAgentViewPatternRegexp(pattern); compiled != nil && !compiled.MatchString(text) {
				issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s has an invalid format", label)})
			}
		}
		if format := nonEmptyStringFromAny(prop["format"]); format != "" {
			if errText := registeredToolFormatValidationError(label, text, format); errText != "" {
				issues = append(issues, registeredToolValidationIssue{Path: path, Message: errText})
			}
		}
	case registeredToolJSONSchemaArray:
		length, ok := registeredToolCollectionLen(value)
		if !ok {
			return append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be an array", label)})
		}
		if minItems, ok := numberFromAny(prop["minItems"]); ok && float64(length) < minItems {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s needs at least %s item(s)", label, formatConstraintNumber(minItems))})
		}
		if maxItems, ok := numberFromAny(prop["maxItems"]); ok && float64(length) > maxItems {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s allows at most %s item(s)", label, formatConstraintNumber(maxItems))})
		}
		if boolFromAny(prop["uniqueItems"]) && !registeredToolArrayItemsUnique(value) {
			issues = append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must not contain duplicate items", label)})
		}
		items := registeredToolAsMap(prop["items"])
		if itemEnumIssues := registeredToolValidateArrayItemEnum(path, label, value, items); len(itemEnumIssues) > 0 {
			issues = append(issues, itemEnumIssues...)
		}
		itemProps := registeredToolSchemaProperties(items)
		required := stringSet(registeredToolRequiredFromSchema(items))
		if len(itemProps) > 0 {
			for rowIndex, row := range registeredToolSliceItems(value) {
				rowMap := registeredToolAsMap(row)
				rowLabel := fmt.Sprintf("%s[%d]", label, rowIndex+1)
				issues = append(issues, registeredToolValidateAdditionalProperties(path, rowLabel, rowMap, items)...)
				issues = append(issues, registeredToolValidateDependentRequired(path, rowLabel, rowMap, items)...)
				for key, itemProp := range itemProps {
					nestedLabel := fmt.Sprintf("%s[%d].%s", label, rowIndex+1, registeredToolFieldLabel(key, itemProp))
					if registeredToolValueMissing(rowMap[key]) {
						if required[key] {
							issues = append(issues, registeredToolValidationIssue{Path: path, Message: nestedLabel})
						}
						continue
					}
					issues = append(issues, registeredToolValidateValue(path+"."+key, nestedLabel, rowMap[key], itemProp)...)
				}
			}
		}
	case registeredToolJSONSchemaObject:
		objectValue := registeredToolAsMap(value)
		if objectValue == nil {
			return append(issues, registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be an object", label)})
		}
		nestedProps := registeredToolSchemaProperties(prop)
		required := stringSet(registeredToolRequiredFromSchema(prop))
		issues = append(issues, registeredToolValidateAdditionalProperties(path, label, objectValue, prop)...)
		issues = append(issues, registeredToolValidateDependentRequired(path, label, objectValue, prop)...)
		for key, itemProp := range nestedProps {
			nestedLabel := label + "." + registeredToolFieldLabel(key, itemProp)
			if registeredToolValueMissing(objectValue[key]) {
				if required[key] {
					issues = append(issues, registeredToolValidationIssue{Path: path + "." + key, Message: nestedLabel})
				}
				continue
			}
			issues = append(issues, registeredToolValidateValue(path+"."+key, nestedLabel, objectValue[key], itemProp)...)
		}
	}
	return issues
}

func registeredToolValidateAdditionalProperties(path, label string, value map[string]interface{}, schema map[string]interface{}) []registeredToolValidationIssue {
	if !registeredToolAdditionalPropertiesDisabled(schema) || len(value) == 0 {
		return nil
	}
	props := registeredToolSchemaProperties(schema)
	issues := []registeredToolValidationIssue{}
	for key := range value {
		key = strings.TrimSpace(key)
		if key == "" || strings.HasPrefix(key, "_") {
			continue
		}
		if _, ok := props[key]; ok {
			continue
		}
		issuePath := key
		if strings.TrimSpace(path) != "" {
			issuePath = path + "." + key
		}
		issues = append(issues, registeredToolValidationIssue{Path: issuePath, Message: fmt.Sprintf("%s.%s is not allowed", label, key)})
	}
	return issues
}

func registeredToolAdditionalPropertiesDisabled(schema map[string]interface{}) bool {
	value, ok := schema["additionalProperties"]
	if !ok {
		return false
	}
	if disabled, ok := value.(bool); ok {
		return !disabled
	}
	return false
}

func registeredToolValidateDependentRequired(path, label string, value map[string]interface{}, schema map[string]interface{}) []registeredToolValidationIssue {
	if len(value) == 0 || len(schema) == 0 {
		return nil
	}
	deps := registeredToolDependentRequired(schema)
	if len(deps) == 0 {
		return nil
	}
	issues := []registeredToolValidationIssue{}
	for trigger, required := range deps {
		if registeredToolValueMissing(value[trigger]) {
			continue
		}
		for _, dep := range required {
			if !registeredToolValueMissing(value[dep]) {
				continue
			}
			depPath := dep
			if strings.TrimSpace(path) != "" {
				depPath = path + "." + dep
			}
			issues = append(issues, registeredToolValidationIssue{
				Path:    depPath,
				Message: fmt.Sprintf("%s.%s is required when %s is provided", label, dep, trigger),
			})
		}
	}
	return issues
}

func registeredToolDependentRequired(schema map[string]interface{}) map[string][]string {
	out := map[string][]string{}
	for trigger, raw := range registeredToolAsMap(schema["dependentRequired"]) {
		if required := stringSliceFromAny(raw); len(required) > 0 {
			out[trigger] = required
		}
	}
	for trigger, raw := range registeredToolAsMap(schema["dependencies"]) {
		if required := stringSliceFromAny(raw); len(required) > 0 {
			if _, exists := out[trigger]; !exists {
				out[trigger] = required
			}
		}
	}
	return out
}

func registeredToolSchemaVariants(schema map[string]interface{}) []registeredToolSchemaVariant {
	rawVariants, keyword := schemaVariantValues(schema)
	if len(rawVariants) == 0 {
		return nil
	}
	variants := make([]registeredToolSchemaVariant, 0, len(rawVariants))
	for index, raw := range rawVariants {
		variantSchema := registeredToolAsMap(raw)
		if len(variantSchema) == 0 {
			continue
		}
		id := nonEmptyStringFromAny(variantSchema["$id"])
		if id == "" {
			id = nonEmptyStringFromAny(variantSchema["id"])
		}
		if id == "" {
			id = fmt.Sprintf("%s_%d", keyword, index+1)
		}
		label := nonEmptyStringFromAny(variantSchema["title"])
		if label == "" {
			label = nonEmptyStringFromAny(variantSchema["label"])
		}
		if label == "" {
			label = fmt.Sprintf("Option %d", index+1)
		}
		variants = append(variants, registeredToolSchemaVariant{
			ID:          id,
			Label:       label,
			Description: registeredToolFieldDescription(variantSchema),
			Schema:      variantSchema,
		})
	}
	return variants
}

func schemaVariantValues(schema map[string]interface{}) ([]interface{}, string) {
	for _, keyword := range []string{"oneOf", "anyOf"} {
		switch raw := schema[keyword].(type) {
		case []interface{}:
			return raw, keyword
		default:
			if raw == nil {
				continue
			}
			rv := reflect.ValueOf(raw)
			if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
				continue
			}
			values := make([]interface{}, 0, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				values = append(values, rv.Index(i).Interface())
			}
			return values, keyword
		}
	}
	return nil, ""
}

func registeredToolValidateSelectedVariant(args map[string]interface{}, variants []registeredToolSchemaVariant) []registeredToolValidationIssue {
	if len(variants) == 0 {
		return nil
	}
	selected := strings.TrimSpace(fmt.Sprint(args["_agent_view_variant"]))
	if selected == "" || selected == "<nil>" {
		return []registeredToolValidationIssue{{Path: "_agent_view_variant", Message: "Mode is required"}}
	}
	for _, variant := range variants {
		if variant.ID == selected {
			return nil
		}
	}
	return []registeredToolValidationIssue{{Path: "_agent_view_variant", Message: "Mode is not valid"}}
}

func registeredToolSelectedVariant(args map[string]interface{}, variants []registeredToolSchemaVariant) *registeredToolSchemaVariant {
	selected := strings.TrimSpace(fmt.Sprint(args["_agent_view_variant"]))
	for i := range variants {
		if variants[i].ID == selected {
			return &variants[i]
		}
	}
	if len(variants) > 0 {
		return &variants[0]
	}
	return nil
}

func registeredToolEffectiveSchema(base map[string]interface{}, selected *registeredToolSchemaVariant) map[string]interface{} {
	if selected == nil || len(selected.Schema) == 0 {
		return base
	}
	effective := cloneMISInterfaceMap(base)
	props := map[string]interface{}{}
	for name, prop := range registeredToolSchemaProperties(base) {
		props[name] = prop
	}
	for name, prop := range registeredToolSchemaProperties(selected.Schema) {
		props[name] = prop
	}
	effective["properties"] = props
	return effective
}

func registeredToolValidateConst(path, label string, value interface{}, prop map[string]interface{}) *registeredToolValidationIssue {
	constValue, ok := prop["const"]
	if !ok {
		return nil
	}
	if registeredToolValuesEqual(value, constValue) {
		return nil
	}
	return &registeredToolValidationIssue{Path: path, Message: fmt.Sprintf("%s must be %s", label, formatSchemaValue(constValue))}
}

func registeredToolValidateEnum(path, label string, value interface{}, prop map[string]interface{}) []registeredToolValidationIssue {
	allowed := registeredToolEnumValues(prop)
	if len(allowed) == 0 {
		return nil
	}
	if !registeredToolEnumContains(allowed, value) {
		return []registeredToolValidationIssue{{Path: path, Message: fmt.Sprintf("%s must be one of: %s", label, strings.Join(allowed, ", "))}}
	}
	return nil
}

func registeredToolValidateArrayItemEnum(path, label string, value interface{}, items map[string]interface{}) []registeredToolValidationIssue {
	allowed := registeredToolEnumValues(items)
	if len(allowed) == 0 {
		return nil
	}
	issues := []registeredToolValidationIssue{}
	for index, item := range registeredToolSliceItems(value) {
		if !registeredToolEnumContains(allowed, item) {
			issues = append(issues, registeredToolValidationIssue{
				Path:    path,
				Message: fmt.Sprintf("%s[%d] must be one of: %s", label, index+1, strings.Join(allowed, ", ")),
			})
		}
	}
	return issues
}

func registeredToolEnumValues(prop map[string]interface{}) []string {
	values := stringSliceFromAny(prop["enum"])
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func registeredToolEnumContains(allowed []string, value interface{}) bool {
	text := strings.TrimSpace(fmt.Sprint(value))
	for _, item := range allowed {
		if text == item {
			return true
		}
	}
	return false
}

func registeredToolValuesEqual(left, right interface{}) bool {
	if reflect.DeepEqual(left, right) {
		return true
	}
	if leftNumber, leftOK := numberFromAny(left); leftOK {
		if rightNumber, rightOK := numberFromAny(right); rightOK {
			return math.Abs(leftNumber-rightNumber) < 1e-9
		}
	}
	return strings.TrimSpace(fmt.Sprint(left)) == strings.TrimSpace(fmt.Sprint(right))
}

func formatSchemaValue(value interface{}) string {
	if value == nil {
		return "null"
	}
	switch v := value.(type) {
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		if number, ok := numberFromAny(value); ok {
			return formatConstraintNumber(number)
		}
		data, err := json.Marshal(value)
		if err == nil {
			return string(data)
		}
		return fmt.Sprint(value)
	}
}

func registeredToolExclusiveBoundary(exclusiveValue interface{}, inclusiveValue interface{}) (float64, bool) {
	if boundary, ok := numberFromAny(exclusiveValue); ok {
		return boundary, true
	}
	if exclusive, ok := exclusiveValue.(bool); ok && exclusive {
		return numberFromAny(inclusiveValue)
	}
	return 0, false
}

func registeredToolMultipleOf(value, step float64) bool {
	if step <= 0 {
		return true
	}
	quotient := value / step
	return math.Abs(quotient-math.Round(quotient)) < 1e-9
}

func registeredToolValidationMessages(issues []registeredToolValidationIssue) []string {
	if len(issues) == 0 {
		return nil
	}
	messages := make([]string, 0, len(issues))
	for _, issue := range issues {
		message := strings.TrimSpace(issue.Message)
		if message != "" {
			messages = append(messages, message)
		}
	}
	return messages
}

func applyRegisteredToolFieldIssues(view map[string]interface{}, validationIssues []registeredToolValidationIssue) {
	if len(validationIssues) == 0 {
		return
	}
	view["formErrors"] = registeredToolValidationMessages(validationIssues)
	fields, _ := view["fields"].([]map[string]interface{})
	for _, field := range fields {
		name := strings.TrimSpace(fmt.Sprint(field["name"]))
		label := strings.TrimSpace(fmt.Sprint(field["label"]))
		for _, issue := range validationIssues {
			errText := strings.TrimSpace(issue.Message)
			topPath := registeredToolTopLevelPath(issue.Path)
			if topPath != "" && topPath == name || name != "" && strings.Contains(errText, name) || label != "" && strings.Contains(errText, label) {
				field["error"] = errText
				break
			}
		}
	}
}

func registeredToolTopLevelPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if dot := strings.Index(path, "."); dot >= 0 {
		path = path[:dot]
	}
	if bracket := strings.Index(path, "["); bracket >= 0 {
		path = path[:bracket]
	}
	return strings.TrimSpace(path)
}

func registeredToolMissingRequired(tool *RegisteredTool, args map[string]interface{}) []string {
	if tool == nil {
		return nil
	}
	required := registeredToolRequiredNames(*tool)
	if len(required) == 0 {
		return nil
	}
	missing := make([]string, 0, len(required))
	for _, key := range required {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if registeredToolValueMissing(args[key]) {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return missing
}

func buildRegisteredToolAgentView(tool RegisteredTool, args map[string]interface{}, missing []string) map[string]interface{} {
	if view := registeredToolSpecializedAgentView(tool, args, registeredToolSpecializedAgentViewOptions{
		ViewID:      "tool:run:" + tool.Name,
		TitlePrefix: avTr("Run ", "运行 "),
		Description: strings.TrimSpace(tool.Description),
		SubmitLabel: avTr("Run tool", "运行工具"),
		HiddenData: map[string]interface{}{
			registeredToolAgentViewArgsField: cloneMISInterfaceMap(args),
		},
		Meta: map[string]interface{}{
			"source": "tool.adapter",
			"tool":   tool.Name,
		},
	}); view != nil {
		return attachAgentViewSchemaVersion(view, "tool.adapter", tool.Name, tool.InputSchema)
	}
	fields := registeredToolAgentViewFields(tool, args, missing)
	if len(fields) == 0 {
		return nil
	}
	title := strings.TrimSpace(tool.Name)
	if title == "" {
		title = avTr("Tool", "工具")
	}
	description := strings.TrimSpace(tool.Description)
	if description == "" {
		description = avTr("Fill required parameters before running this tool.", "请填写必要参数后运行此工具。")
	}
	view := map[string]interface{}{
		"type":        "form",
		"id":          "tool:run:" + tool.Name,
		"title":       avTr("Run ", "运行 ") + title,
		"description": description,
		"fields":      fields,
		"formErrors":  []string{avTr("Required tool parameters are missing. Fill them here to continue.", "缺少必要的工具参数，请在此填写后继续。")},
		"submitLabel": avTr("Run tool", "运行工具"),
		"meta": map[string]interface{}{
			"source": "tool.adapter",
			"tool":   tool.Name,
		},
	}
	if deps := registeredToolDependentRequired(tool.InputSchema); len(deps) > 0 {
		view["dependentRequired"] = deps
	}
	if variants := registeredToolAgentViewVariants(tool.InputSchema, args); len(variants) > 0 {
		view["variants"] = variants
	}
	return attachAgentViewSchemaVersion(view, "tool.adapter", tool.Name, tool.InputSchema)
}

type registeredToolSpecializedAgentViewOptions struct {
	ViewID      string
	TitlePrefix string
	Description string
	SubmitLabel string
	HiddenData  map[string]interface{}
	Meta        map[string]interface{}
}

func registeredToolSpecializedAgentView(tool RegisteredTool, args map[string]interface{}, opts registeredToolSpecializedAgentViewOptions) map[string]interface{} {
	props := registeredToolSchemaProperties(tool.InputSchema)
	if len(props) == 0 {
		return nil
	}
	names := make([]string, 0, len(props))
	for name := range props {
		if strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		prop := props[name]
		switch registeredToolAgentViewKind(prop) {
		case registeredToolAgentViewResourcePicker:
			if view := registeredToolResourcePickerView(tool, name, prop, args, opts); view != nil {
				return view
			}
		case registeredToolAgentViewFieldMapper:
			if view := registeredToolFieldMapperView(tool, name, prop, args, opts); view != nil {
				return view
			}
		}
	}
	return nil
}

func registeredToolAgentViewKind(prop map[string]interface{}) registeredToolAgentViewWidgetKind {
	for _, key := range []string{"x-agent-view", "x_agent_view", "ui:widget", "ui_widget"} {
		if kind := normalizeRegisteredToolAgentViewKind(fmt.Sprint(prop[key])); kind != registeredToolAgentViewUnknown {
			return kind
		}
	}
	return registeredToolAgentViewUnknown
}

func registeredToolResourcePickerView(tool RegisteredTool, name string, prop map[string]interface{}, args map[string]interface{}, opts registeredToolSpecializedAgentViewOptions) map[string]interface{} {
	options := registeredToolResourceOptions(prop)
	if len(options) == 0 {
		return nil
	}
	title := registeredToolSpecializedTitle(tool, opts)
	description := firstNonEmptyMISAgentView(registeredToolFieldDescription(prop), opts.Description)
	view := map[string]interface{}{
		"type":         "resource_picker",
		"id":           opts.ViewID,
		"title":        title,
		"description":  description,
		"resourceType": firstNonEmptyMISAgentView(nonEmptyStringFromAny(prop["x-resource-type"]), nonEmptyStringFromAny(prop["resourceType"]), nonEmptyStringFromAny(prop["resource_type"]), name),
		"options":      options,
		"multiple":     boolFromAny(prop["x-multiple"]) || strings.EqualFold(strings.TrimSpace(fmt.Sprint(prop["type"])), "array"),
		"dataKey":      name,
		"hiddenData":   cloneMISInterfaceMap(opts.HiddenData),
		"submitLabel":  firstNonEmptyMISAgentView(opts.SubmitLabel, avTr("Submit", "提交")),
	}
	if value, ok := args[name]; ok && !registeredToolValueMissing(value) {
		view["value"] = value
	}
	if len(opts.Meta) > 0 {
		view["meta"] = cloneMISInterfaceMap(opts.Meta)
	}
	return view
}

func registeredToolFieldMapperView(tool RegisteredTool, name string, prop map[string]interface{}, args map[string]interface{}, opts registeredToolSpecializedAgentViewOptions) map[string]interface{} {
	sourceFields := registeredToolSchemaStringList(prop, "x-source-fields", "x_source_fields", "sourceFields", "source_fields")
	targetFields := registeredToolMapperTargetFields(prop)
	if len(sourceFields) == 0 || len(targetFields) == 0 {
		return nil
	}
	title := registeredToolSpecializedTitle(tool, opts)
	description := firstNonEmptyMISAgentView(registeredToolFieldDescription(prop), opts.Description)
	view := map[string]interface{}{
		"type":         "field_mapper",
		"id":           opts.ViewID,
		"title":        title,
		"description":  description,
		"sourceFields": sourceFields,
		"targetFields": targetFields,
		"dataKey":      name,
		"hiddenData":   cloneMISInterfaceMap(opts.HiddenData),
		"submitLabel":  firstNonEmptyMISAgentView(opts.SubmitLabel, avTr("Apply mapping", "应用映射")),
	}
	if value, ok := args[name]; ok && !registeredToolValueMissing(value) {
		view["value"] = value
	}
	if len(opts.Meta) > 0 {
		view["meta"] = cloneMISInterfaceMap(opts.Meta)
	}
	return view
}

func registeredToolSpecializedTitle(tool RegisteredTool, opts registeredToolSpecializedAgentViewOptions) string {
	title := strings.TrimSpace(tool.Name)
	if title == "" {
		title = "Tool"
	}
	return opts.TitlePrefix + title
}

func registeredToolAgentViewFields(tool RegisteredTool, args map[string]interface{}, missing []string) []map[string]interface{} {
	return registeredToolAgentViewFieldsForSchema(tool.InputSchema, registeredToolRequiredNames(tool), args, missing, true)
}

func registeredToolAgentViewFieldsForSchema(schema map[string]interface{}, requiredNames []string, args map[string]interface{}, missing []string, includeHiddenArgs bool) []map[string]interface{} {
	props := registeredToolSchemaProperties(schema)
	required := map[string]bool{}
	for _, key := range requiredNames {
		required[key] = true
	}
	missingSet := map[string]bool{}
	for _, key := range missing {
		missingSet[key] = true
	}

	names := make([]string, 0, len(props))
	for key := range props {
		if strings.TrimSpace(key) != "" {
			names = append(names, key)
		}
	}
	if len(names) == 0 {
		for _, key := range requiredNames {
			if strings.TrimSpace(key) != "" {
				names = append(names, key)
			}
		}
	}
	sort.Strings(names)

	fields := make([]map[string]interface{}, 0, len(names)+1)
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		prop := props[name]
		field := map[string]interface{}{
			"name":        name,
			"label":       registeredToolFieldLabel(name, prop),
			"type":        registeredToolAgentViewFieldTypeForName(name, prop),
			"required":    required[name],
			"description": registeredToolFieldDescription(prop),
		}
		if value, ok := args[name]; ok && !registeredToolValueMissing(value) {
			field["value"] = value
		} else if defaultValue, ok := prop["default"]; ok {
			field["defaultValue"] = defaultValue
		}
		if options := registeredToolFieldOptions(prop); len(options) > 0 {
			if normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"])) == registeredToolJSONSchemaArray {
				field["type"] = agentViewFieldTypeMultiSelect.String()
			} else {
				field["type"] = agentViewFieldTypeSelect.String()
			}
			field["options"] = options
		}
		registeredToolApplySchemaConstraints(field, prop)
		if normalizeAgentViewFieldType(fmt.Sprint(field["type"])) == agentViewFieldTypeArrayTable {
			if columns := registeredToolArrayTableColumns(prop); len(columns) > 0 {
				field["columns"] = columns
			}
			if deps := registeredToolDependentRequired(registeredToolAsMap(prop["items"])); len(deps) > 0 {
				field["dependentRequired"] = deps
			}
		}
		if normalizeAgentViewFieldType(fmt.Sprint(field["type"])) == agentViewFieldTypeObjectForm {
			if columns := registeredToolObjectColumns(prop); len(columns) > 0 {
				field["columns"] = columns
			}
			if deps := registeredToolDependentRequired(prop); len(deps) > 0 {
				field["dependentRequired"] = deps
			}
		}
		if missingSet[name] {
			field["error"] = "Required before running this tool."
		}
		fields = append(fields, field)
	}
	if includeHiddenArgs {
		fields = append(fields, registeredToolHiddenArgsField(args))
	}
	return fields
}

func registeredToolHiddenArgsField(args map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"name":  registeredToolAgentViewArgsField,
		"label": registeredToolAgentViewArgsField,
		"type":  agentViewFieldTypeHidden.String(),
		"value": cloneMISInterfaceMap(args),
	}
}

func registeredToolAgentViewVariants(schema map[string]interface{}, args map[string]interface{}) []map[string]interface{} {
	variants := registeredToolSchemaVariants(schema)
	if len(variants) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(variants))
	for _, variant := range variants {
		fields := registeredToolAgentViewFieldsFromSchema(variant.Schema, args, nil)
		if len(fields) == 0 {
			continue
		}
		item := map[string]interface{}{
			"id":     variant.ID,
			"label":  variant.Label,
			"fields": fields,
		}
		if variant.Description != "" {
			item["description"] = variant.Description
		}
		if deps := registeredToolDependentRequired(variant.Schema); len(deps) > 0 {
			item["dependentRequired"] = deps
		}
		out = append(out, item)
	}
	return out
}

func registeredToolAgentViewFieldsFromSchema(schema map[string]interface{}, args map[string]interface{}, missing []string) []map[string]interface{} {
	return registeredToolAgentViewFieldsForSchema(schema, registeredToolRequiredFromSchema(schema), args, missing, false)
}

func buildRegisteredToolResultAgentView(tool RegisteredTool, result string) map[string]interface{} {
	title := strings.TrimSpace(tool.Name)
	if title == "" {
		title = avTr("Tool", "工具")
	}
	if strings.EqualFold(title, "database") || strings.EqualFold(title, "database_query") {
		if view := buildDatabaseResultAgentView(title, result); view != nil {
			return view
		}
	}
	return map[string]interface{}{
		"type":        "result_browser",
		"id":          "tool:result:" + title,
		"title":       title + avTr(" result", " 结果"),
		"description": avTr("Tool execution completed.", "工具执行完成。"),
		"results": []map[string]interface{}{{
			"id":     "result",
			"title":  avTr("Output", "输出"),
			"status": avTr("done", "完成"),
			"data":   map[string]interface{}{"output": result},
		}},
	}
}

func buildDatabaseResultAgentView(toolName, result string) map[string]interface{} {
	trimmed := strings.TrimSpace(result)
	if strings.HasPrefix(trimmed, "[") {
		var favorites []map[string]interface{}
		if json.Unmarshal([]byte(trimmed), &favorites) != nil {
			return nil
		}
		items := make([]map[string]interface{}, 0, len(favorites))
		for i, fav := range favorites {
			id := strings.TrimSpace(fmt.Sprint(fav["id"]))
			name := strings.TrimSpace(fmt.Sprint(fav["name"]))
			if name == "" {
				name = id
			}
			item := map[string]interface{}{
				"id":       "fav-" + fmt.Sprint(i),
				"title":    name,
				"subtitle": strings.TrimSpace(fmt.Sprint(fav["sql"])),
				"status":   avTr("saved", "已收藏"),
				"data":     fav,
			}
			var actions []map[string]interface{}
			if id != "" && id != "<nil>" {
				runArgs := map[string]interface{}{"action": "query", "favorite_id": id}
				if profileID := strings.TrimSpace(fmt.Sprint(fav["profile_id"])); profileID != "" && profileID != "<nil>" {
					runArgs["profile_id"] = profileID
				}
				actions = append(actions, map[string]interface{}{
					"label":  avTr("Run", "运行"),
					"viewId": "tool:run:" + toolName,
					"data":   map[string]interface{}{registeredToolAgentViewArgsField: runArgs},
				})
				actions = append(actions, map[string]interface{}{
					"label":  avTr("Delete", "删除"),
					"viewId": "tool:run:" + toolName,
					"data":   map[string]interface{}{registeredToolAgentViewArgsField: map[string]interface{}{"action": "delete_favorite", "favorite_id": id}},
				})
			}
			if len(actions) > 0 {
				item["actions"] = actions
			}
			items = append(items, item)
		}
		if len(items) == 0 {
			items = append(items, map[string]interface{}{
				"id":     "empty",
				"title":  avTr("No saved queries", "没有查询收藏"),
				"status": avTr("done", "完成"),
			})
		}
		return map[string]interface{}{
			"type":        "result_browser",
			"id":          "tool:result:" + toolName,
			"title":       avTr("Saved queries", "查询收藏"),
			"description": avTr("Owner-bound parameterized SELECT snippets.", "当前用户的参数化只读查询收藏。"),
			"results":     items,
		}
	}
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(trimmed), &parsed) != nil {
		return nil
	}
	if needsSecret, _ := parsed["needs_secret"].(bool); needsSecret {
		return buildDatabaseProposeProfileAgentView(mergeDatabaseProposeDraft(parsed))
	}
	if rawItems, ok := parsed["items"].([]interface{}); ok {
		return buildDatabaseProfileListAgentView(toolName, rawItems)
	}
	data := map[string]interface{}{}
	for _, key := range []string{"rows", "columns", "warnings", "receipt_id", "next_cursor", "result_handle", "profile_id", "connection_id", "row_count", "job_id", "status", "guidance", "sql", "prompt", "dialect", "tables"} {
		if parsed[key] != nil {
			data[key] = parsed[key]
		}
	}
	parts := make([]string, 0, 6)
	if id, _ := parsed["profile_id"].(string); strings.TrimSpace(id) != "" {
		parts = append(parts, avTr("source ", "来源 ")+strings.TrimSpace(id))
	}
	if parsed["row_count"] != nil {
		parts = append(parts, fmt.Sprintf("%v %s", parsed["row_count"], avTr("rows", "行")))
	}
	if rid, _ := parsed["receipt_id"].(string); strings.TrimSpace(rid) != "" {
		parts = append(parts, "receipt "+strings.TrimSpace(rid))
	}
	if truncated, _ := parsed["truncated"].(bool); truncated {
		parts = append(parts, avTr("truncated", "已截断"))
	}
	if jobID, _ := parsed["job_id"].(string); strings.TrimSpace(jobID) != "" {
		parts = append(parts, "job "+strings.TrimSpace(jobID))
	}
	if status, _ := parsed["status"].(string); strings.TrimSpace(status) != "" {
		parts = append(parts, strings.TrimSpace(status))
	}
	if guidance, _ := parsed["guidance"].(string); strings.TrimSpace(guidance) != "" && parsed["rows"] == nil {
		parts = append(parts, strings.TrimSpace(guidance))
	}
	item := map[string]interface{}{
		"id":     "result",
		"title":  avTr("Output", "输出"),
		"status": avTr("done", "完成"),
		"data":   data,
	}
	if subtitle := strings.Join(parts, " · "); subtitle != "" {
		item["subtitle"] = subtitle
	}
	if actions := databaseResultAgentViewActions(toolName, data); len(actions) > 0 {
		item["actions"] = actions
	}
	return map[string]interface{}{
		"type":        "result_browser",
		"id":          "tool:result:" + toolName,
		"title":       toolName + avTr(" result", " 结果"),
		"description": avTr("Tool execution completed.", "工具执行完成。"),
		"results":     []map[string]interface{}{item},
	}
}

func databaseResultAgentViewActions(toolName string, data map[string]interface{}) []map[string]interface{} {
	var actions []map[string]interface{}
	connectionID := agentViewNonEmpty(data["connection_id"])
	if cursor := agentViewNonEmpty(data["next_cursor"]); cursor != "" {
		pageArgs := map[string]interface{}{"action": "query", "cursor": cursor}
		if connectionID != "" {
			pageArgs["connection_id"] = connectionID
		}
		actions = append(actions, map[string]interface{}{
			"label":  avTr("Next page", "下一页"),
			"viewId": "tool:run:" + toolName,
			"data":   map[string]interface{}{registeredToolAgentViewArgsField: pageArgs},
		})
	}
	if jobID := agentViewNonEmpty(data["job_id"]); jobID != "" {
		status := strings.ToLower(agentViewNonEmpty(data["status"]))
		if status == "queued" || status == "running" {
			actions = append(actions, map[string]interface{}{
				"label":  avTr("Refresh", "刷新"),
				"viewId": "tool:run:" + toolName,
				"data":   map[string]interface{}{registeredToolAgentViewArgsField: map[string]interface{}{"action": "job_status", "job_id": jobID}},
			})
		}
	}
	exportArgs := map[string]interface{}{"action": "export_excel"}
	if handle := agentViewNonEmpty(data["result_handle"]); handle != "" {
		exportArgs["result_handle"] = handle
		if connectionID != "" {
			exportArgs["connection_id"] = connectionID
		}
		actions = append(actions, map[string]interface{}{
			"label":  avTr("Export Excel", "导出 Excel"),
			"viewId": "tool:run:database",
			"data":   map[string]interface{}{registeredToolAgentViewArgsField: exportArgs},
		})
	} else if rows, ok := data["rows"]; ok && rows != nil {
		exportArgs["rows"] = rows
		if connectionID != "" {
			exportArgs["connection_id"] = connectionID
		}
		actions = append(actions, map[string]interface{}{
			"label":  avTr("Export Excel", "导出 Excel"),
			"viewId": "tool:run:database",
			"data":   map[string]interface{}{registeredToolAgentViewArgsField: exportArgs},
		})
	}
	return actions
}

func agentViewNonEmpty(value interface{}) string {
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" || text == "<nil>" {
		return ""
	}
	return text
}

func buildDatabaseProfileListAgentView(toolName string, rawItems []interface{}) map[string]interface{} {
	items := make([]map[string]interface{}, 0, len(rawItems))
	for i, raw := range rawItems {
		p, _ := raw.(map[string]interface{})
		if p == nil {
			continue
		}
		id := agentViewNonEmpty(p["id"])
		title := agentViewNonEmpty(p["name"])
		if title == "" {
			title = id
		}
		subtitle := strings.TrimSpace(strings.Join([]string{
			agentViewNonEmpty(p["type"]),
			agentViewNonEmpty(p["host"]),
			agentViewNonEmpty(p["database"]),
		}, " "))
		item := map[string]interface{}{
			"id":       "profile-" + fmt.Sprint(i),
			"title":    title,
			"subtitle": subtitle,
			"status":   agentViewNonEmpty(p["status"]),
			"data":     p,
		}
		if id != "" {
			item["actions"] = []map[string]interface{}{{
				"label":  avTr("Connect", "连接"),
				"viewId": "tool:run:" + toolName,
				"data":   map[string]interface{}{registeredToolAgentViewArgsField: map[string]interface{}{"action": "connect", "profile_id": id}},
			}}
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		items = append(items, map[string]interface{}{
			"id":     "empty",
			"title":  avTr("No data sources", "没有数据源"),
			"status": avTr("done", "完成"),
			"data":   map[string]interface{}{"guidance": avTr("Call propose_profile with host/username/database. Do not send the password as a tool argument.", "请调用 propose_profile，只传主机/用户名/库名，不要把密码当工具参数。")},
		})
	}
	return map[string]interface{}{
		"type":        "result_browser",
		"id":          "tool:result:" + toolName,
		"title":       avTr("Data sources", "数据源"),
		"description": avTr("Pick a profile, or add one from chat with propose_profile.", "选择一个 profile，或用 propose_profile 从对话添加。"),
		"results":     items,
	}
}

func parseDatabaseNeedsSecretDraft(result string) (map[string]interface{}, bool) {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(trimmed), &parsed) != nil {
		return nil, false
	}
	needsSecret, _ := parsed["needs_secret"].(bool)
	if !needsSecret {
		return nil, false
	}
	return mergeDatabaseProposeDraft(parsed), true
}

func databaseProposeDraftFromArgs(args map[string]interface{}) map[string]interface{} {
	normalized := cloneMISInterfaceMap(args)
	if normalized == nil {
		normalized = map[string]interface{}{}
	}
	if agentViewNonEmpty(normalized["profile_id"]) == "" {
		if id := agentViewNonEmpty(normalized["id"]); id != "" {
			normalized["profile_id"] = id
		}
	}
	p := database.DraftProposedProfile(normalized)
	typ := string(p.Type)
	if typ == "" {
		typ = "mysql"
	}
	catalog := p.Database
	if strings.TrimSpace(catalog) == "" {
		catalog = databaseDefaultCatalog(typ)
	}
	port := p.Port
	if port <= 0 {
		port = databaseDefaultPort(typ)
	}
	draft := map[string]interface{}{
		"id":                  p.ID,
		"profile_id":          p.ID,
		"name":                p.Name,
		"type":                typ,
		"host":                p.Host,
		"username":            p.Username,
		"database":            catalog,
		"port":                port,
		"read_only":           true,
		"allow_external_host": p.AllowExternalHost,
	}
	if _, ok := normalized["read_only"]; ok {
		draft["read_only"] = boolFromAny(normalized["read_only"])
	}
	if boolFromAny(normalized["update_secret"]) {
		draft["update_secret"] = true
	}
	if v := agentViewNonEmpty(normalized["file_path"]); v != "" {
		draft["file_path"] = v
	}
	return draft
}

func databaseDefaultCatalog(typ string) string {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "postgres", "postgresql":
		return "postgres"
	case "sqlserver":
		return "master"
	default:
		return "mysql"
	}
}

func databaseDefaultPort(typ string) int {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "postgres", "postgresql":
		return 5432
	case "sqlserver":
		return 1433
	default:
		return 3306
	}
}

func databaseResultNeedsHostSecretForm(args map[string]interface{}, result string) bool {
	if args == nil {
		return false
	}
	action := strings.ToLower(strings.TrimSpace(stringVal(args, "action")))
	if action != "connect" && action != "list_connections" {
		return false
	}
	if agentViewNonEmpty(args["host"]) == "" && agentViewNonEmpty(args["file_path"]) == "" {
		return false
	}
	trimmed := strings.TrimSpace(result)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(trimmed), &parsed) != nil {
		return false
	}
	if action == "connect" {
		err := strings.ToLower(agentViewNonEmpty(parsed["error"]))
		return err == "profile_not_found"
	}
	items, _ := parsed["items"].([]interface{})
	count, countOK := numberFromAny(parsed["count"])
	if !countOK {
		count = float64(len(items))
	}
	return len(items) == 0 && count == 0
}

func mergeDatabaseProposeDraft(parsed map[string]interface{}) map[string]interface{} {
	draft, _ := parsed["draft"].(map[string]interface{})
	if draft == nil {
		draft = map[string]interface{}{}
	}
	if profile, _ := parsed["profile"].(map[string]interface{}); profile != nil {
		for _, key := range []string{"id", "name", "type", "host", "port", "database", "username"} {
			if draft[key] == nil && profile[key] != nil {
				draft[key] = profile[key]
			}
		}
	}
	return draft
}

func buildDatabaseProposeProfileAgentView(draft map[string]interface{}) map[string]interface{} {
	args := databaseProposeDraftFromArgs(draft)
	args["action"] = "propose_profile"
	typ := strings.ToLower(agentViewNonEmpty(args["type"]))
	if typ == "" {
		typ = "mysql"
	}
	args["type"] = typ
	strField := func(name, label, value string, required bool) map[string]interface{} {
		field := map[string]interface{}{
			"name":     name,
			"label":    label,
			"type":     agentViewFieldTypeText.String(),
			"required": required,
		}
		if value != "" {
			field["value"] = value
		}
		return field
	}
	databaseField := strField("database", avTr("Database", "数据库名"), agentViewNonEmpty(args["database"]), true)
	databaseField["placeholder"] = "mysql"
	portField := map[string]interface{}{
		"name":     "port",
		"label":    avTr("Port", "端口"),
		"type":     agentViewFieldTypeNumber.String(),
		"required": false,
		"min":      1,
		"max":      65535,
	}
	if n, ok := numberFromAny(args["port"]); ok && n > 0 {
		portField["value"] = int(n)
	}
	title := avTr("Add data source", "添加数据源")
	description := avTr("Password is stored in the OS keyring and never sent back to the model.", "密码写入系统密钥环，不会回到模型上下文。")
	if boolFromAny(args["update_secret"]) {
		title = avTr("Update password", "更新数据源密码")
		description = avTr("The saved password could not connect. Enter a new password. It stays in the OS keyring.", "已保存的密码无法连接。请输入新密码，仍只写入系统密钥环。")
	}
	return attachAgentViewSchemaVersion(map[string]interface{}{
		"type":        "form",
		"id":          "tool:run:database",
		"title":       title,
		"description": description,
		"fields": []map[string]interface{}{
			strField("profile_id", avTr("ID", "ID"), agentViewNonEmpty(args["profile_id"]), true),
			strField("name", avTr("Name", "名称"), agentViewNonEmpty(args["name"]), false),
			{
				"name":     "type",
				"label":    avTr("Type", "类型"),
				"type":     agentViewFieldTypeSelect.String(),
				"required": true,
				"value":    typ,
				"options":  []string{"mysql", "postgres", "sqlserver"},
			},
			strField("host", avTr("Host", "主机"), agentViewNonEmpty(args["host"]), true),
			portField,
			databaseField,
			strField("username", avTr("Username", "用户名"), agentViewNonEmpty(args["username"]), false),
			{
				"name":      "password",
				"label":     avTr("Password", "密码"),
				"type":      agentViewFieldTypeText.String(),
				"required":  true,
				"sensitive": true,
				"format":    "password",
			},
			registeredToolHiddenArgsField(args),
		},
		"submitLabel": avTr("Save", "保存"),
		"hiddenData": map[string]interface{}{
			registeredToolAgentViewArgsField: args,
		},
		"meta": map[string]interface{}{"source": "tool.adapter", "tool": "database"},
	}, "tool.adapter", "database", nil)
}

func buildDatabaseExportAgentView(args map[string]interface{}) map[string]interface{} {
	return attachAgentViewSchemaVersion(map[string]interface{}{
		"type":        "form",
		"id":          "tool:run:database",
		"title":       avTr("Export Excel", "导出 Excel"),
		"description": avTr("Choose a workspace .xlsx path. Existing files are not overwritten without approval.", "选择工作区内的 .xlsx 路径。已有文件不会在未审批时覆盖。"),
		"fields": []map[string]interface{}{{
			"name":     "file_path",
			"label":    avTr("Output file", "输出文件"),
			"type":     agentViewFieldTypeText.String(),
			"required": true,
		}, registeredToolHiddenArgsField(args)},
		"submitLabel": avTr("Export", "导出"),
		"hiddenData": map[string]interface{}{
			registeredToolAgentViewArgsField: cloneMISInterfaceMap(args),
		},
		"meta": map[string]interface{}{"source": "tool.adapter", "tool": "database"},
	}, "tool.adapter", "database", nil)
}

func storeRegisteredToolPendingApproval(toolName string, args map[string]interface{}, sessionID, policyOwnerID string, risk security.RiskAssessment) registeredToolPendingApproval {
	return storeRegisteredToolPendingApprovalForPrincipal(toolName, args, sessionID, policyOwnerID, "", risk)
}

func storeRegisteredToolPendingApprovalForPrincipal(toolName string, args map[string]interface{}, sessionID, policyOwnerID, auditPrincipalID string, risk security.RiskAssessment) registeredToolPendingApproval {
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	pruneRegisteredToolPendingApprovals(30 * time.Minute)
	registeredToolApprovalStore.next++
	id := fmt.Sprintf("tool-approval-%d", registeredToolApprovalStore.next)
	policyOwnerID = strings.TrimSpace(policyOwnerID)
	auditPrincipalID = strings.TrimSpace(auditPrincipalID)
	if auditPrincipalID == "" {
		auditPrincipalID = policyOwnerID
	}
	item := registeredToolPendingApproval{
		ID:               id,
		ToolName:         strings.TrimSpace(toolName),
		Args:             cloneMISInterfaceMap(args),
		SessionID:        strings.TrimSpace(sessionID),
		PolicyOwnerID:    policyOwnerID,
		AuditPrincipalID: auditPrincipalID,
		Risk:             risk,
		CreatedAt:        time.Now(),
		ExecutionToken:   newRegisteredToolExecutionToken(),
	}
	registeredToolApprovalStore.items[id] = item
	return item
}

func getRegisteredToolPendingApproval(id string) (registeredToolPendingApproval, bool) {
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	item, ok := registeredToolApprovalStore.items[strings.TrimSpace(id)]
	return item, ok
}

func deleteRegisteredToolPendingApproval(id string) {
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	if item, ok := registeredToolApprovalStore.items[strings.TrimSpace(id)]; ok {
		if token, _ := item.Args[archiveExternalApprovalTokenField].(string); token != "" {
			delete(registeredToolApprovalStore.archiveExternalTokens, token)
		}
	}
	delete(registeredToolApprovalStore.items, strings.TrimSpace(id))
}

func removeRegisteredToolPendingApprovalPreservingExecutionToken(id string) {
	registeredToolApprovalStore.Lock()
	defer registeredToolApprovalStore.Unlock()
	delete(registeredToolApprovalStore.items, strings.TrimSpace(id))
}

// pruneRegisteredToolPendingApprovals removes stale approval entries older than maxAge.
// Must be called with registeredToolApprovalStore.Lock held.
func pruneRegisteredToolPendingApprovals(maxAge time.Duration) {
	now := time.Now()
	for id, item := range registeredToolApprovalStore.items {
		if now.Sub(item.CreatedAt) > maxAge {
			if token, _ := item.Args[archiveExternalApprovalTokenField].(string); token != "" {
				delete(registeredToolApprovalStore.archiveExternalTokens, token)
			}
			delete(registeredToolApprovalStore.items, id)
		}
	}
}

func buildRegisteredToolApprovalAgentView(approval registeredToolPendingApproval) map[string]interface{} {
	reviewData := map[string]interface{}{
		"tool":       approval.ToolName,
		"risk_level": string(approval.Risk.Level),
	}
	if approval.Risk.Reason != "" {
		reviewData["reason"] = approval.Risk.Reason
	}
	if len(approval.Risk.Factors) > 0 {
		reviewData["factors"] = append([]string(nil), approval.Risk.Factors...)
	}
	if approval.SessionID != "" {
		reviewData["session_id"] = approval.SessionID
	}
	if approval.ToolName == "database" || approval.ToolName == "database_query" {
		if action := strings.TrimSpace(fmt.Sprint(approval.Args["action"])); action != "" {
			reviewData["action"] = action
		}
		if sql := strings.TrimSpace(fmt.Sprint(approval.Args["sql"])); sql != "" {
			reviewData["sql"] = sql
		}
		if approval.Args["params"] != nil {
			reviewData["params"] = maskDatabasePreviewParams(approval.Args["params"])
		}
		if profile := strings.TrimSpace(fmt.Sprint(approval.Args["profile_id"])); profile != "" {
			reviewData["profile_id"] = profile
		}
	}
	return map[string]interface{}{
		"type":         "approval",
		"id":           "tool:approval",
		"title":        avTr("Approve tool execution", "审批工具执行"),
		"description":  avTr("Review this operation before it runs.", "请在执行前审查此操作。"),
		"approveLabel": avTr("Approve and run", "批准并执行"),
		"rejectLabel":  avTr("Reject", "拒绝"),
		"action": map[string]interface{}{
			"summary":    avTr("Run ", "运行 ") + approval.ToolName,
			"risk":       registeredToolApprovalRiskLabel(approval.Risk.Level),
			"effects":    registeredToolApprovalEffects(approval),
			"reviewData": reviewData,
			"parameters": map[string]interface{}{
				registeredToolApprovalIDField: approval.ID,
			},
		},
	}
}

func redactAgentViewSubmitSecrets(data map[string]interface{}) map[string]interface{} {
	out := cloneMISInterfaceMap(data)
	if out == nil {
		return nil
	}
	for key, val := range out {
		lower := strings.ToLower(strings.TrimSpace(key))
		if lower == "secret_ref" {
			continue
		}
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "passwd") {
			out[key] = "***"
			continue
		}
		if nested, ok := val.(map[string]interface{}); ok {
			out[key] = redactAgentViewSubmitSecrets(nested)
		}
	}
	return out
}

func maskDatabasePreviewParams(v interface{}) interface{} {
	m, ok := v.(map[string]interface{})
	if !ok {
		return v
	}
	out := make(map[string]interface{}, len(m))
	for key, val := range m {
		lower := strings.ToLower(strings.TrimSpace(key))
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "passwd") {
			out[key] = "***"
			continue
		}
		out[key] = val
	}
	return out
}

func registeredToolApprovalRiskLabel(level security.RiskLevel) string {
	switch level {
	case security.RiskCritical, security.RiskHigh:
		return "high"
	case security.RiskMedium:
		return "medium"
	default:
		return "low"
	}
}

func registeredToolApprovalEffects(approval registeredToolPendingApproval) []string {
	effects := []string{"The saved tool call will execute with the parameters shown below."}
	if approval.Risk.Reason != "" {
		effects = append(effects, approval.Risk.Reason)
	}
	if approval.SessionID != "" {
		effects = append(effects, "Approval applies to this session and tool.")
	}
	return effects
}

func registeredToolRequiredNames(tool RegisteredTool) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, key := range tool.Required {
		key = strings.TrimSpace(key)
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	for _, key := range stringSliceFromAny(tool.InputSchema["required"]) {
		key = strings.TrimSpace(key)
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	return out
}

func registeredToolSchemaProperties(schema map[string]interface{}) map[string]map[string]interface{} {
	out := map[string]map[string]interface{}{}
	rawProps, ok := schema["properties"]
	if !ok {
		rawProps = schema
	}
	props, ok := rawProps.(map[string]interface{})
	if !ok {
		return out
	}
	for name, raw := range props {
		if isRegisteredToolSchemaContainerProperty(name) {
			continue
		}
		if prop := registeredToolAsMap(raw); len(prop) > 0 {
			out[name] = prop
		} else {
			out[name] = map[string]interface{}{}
		}
	}
	return out
}

func registeredToolAsMap(value interface{}) map[string]interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		return v
	case map[string]string:
		out := make(map[string]interface{}, len(v))
		for key, item := range v {
			out[key] = item
		}
		return out
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return nil
		}
		var out map[string]interface{}
		if err := json.Unmarshal(data, &out); err != nil {
			return nil
		}
		return out
	}
}

func registeredToolValueMissing(value interface{}) bool {
	if value == nil {
		return true
	}
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []interface{}:
		return len(v) == 0
	case map[string]interface{}:
		return len(v) == 0
	default:
		rv := reflect.ValueOf(value)
		switch rv.Kind() {
		case reflect.Slice, reflect.Array, reflect.Map:
			return rv.Len() == 0
		}
		return false
	}
}

func registeredToolAgentViewFieldType(prop map[string]interface{}) string {
	return registeredToolAgentViewFieldTypeForName("", prop)
}

func registeredToolAgentViewFieldTypeForName(name string, prop map[string]interface{}) string {
	switch normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"])) {
	case registeredToolJSONSchemaNumber, registeredToolJSONSchemaInteger:
		return agentViewFieldTypeNumber.String()
	case registeredToolJSONSchemaBoolean:
		return agentViewFieldTypeBoolean.String()
	case registeredToolJSONSchemaArray:
		if len(registeredToolArrayTableColumns(prop)) > 0 {
			return agentViewFieldTypeArrayTable.String()
		}
		if len(registeredToolFieldOptions(prop)) > 0 {
			return agentViewFieldTypeMultiSelect.String()
		}
		return agentViewFieldTypeTextarea.String()
	case registeredToolJSONSchemaObject:
		if len(registeredToolObjectColumns(prop)) > 0 {
			return agentViewFieldTypeObjectForm.String()
		}
		return agentViewFieldTypeTextarea.String()
	default:
		if registeredToolStringFieldIsDirectory(name, prop) {
			return agentViewFieldTypeDirectory.String()
		}
		if registeredToolStringFieldIsPathLike(name, prop) {
			return agentViewFieldTypeFile.String()
		}
		return agentViewFieldTypeText.String()
	}
}

func registeredToolStringFieldIsDirectory(name string, prop map[string]interface{}) bool {
	for _, key := range []string{"x-agent-view", "x_agent_view", "ui:widget", "ui_widget", "format"} {
		value := strings.ToLower(strings.TrimSpace(fmt.Sprint(prop[key])))
		if value == "directory" || value == "folder" || value == "dir" {
			return true
		}
	}
	text := strings.ToLower(strings.Join([]string{name, registeredToolFieldLabel(name, prop), registeredToolFieldDescription(prop)}, " "))
	return strings.Contains(text, "working directory") || strings.Contains(text, "working dir") || strings.Contains(text, "workdir") || agentViewTextHasWord(text, "directory") || agentViewTextHasWord(text, "folder") || agentViewTextHasWord(text, "cwd") || agentViewTextHasWord(text, "dir")
}

func registeredToolStringFieldIsPathLike(name string, prop map[string]interface{}) bool {
	text := strings.ToLower(strings.Join([]string{name, registeredToolFieldLabel(name, prop), registeredToolFieldDescription(prop), nonEmptyStringFromAny(prop["format"])}, " "))
	return strings.Contains(text, "filepath") || strings.Contains(text, "file path") || agentViewTextHasWord(text, "file") || agentViewTextHasWord(text, "path")
}

func registeredToolFieldLabel(name string, prop map[string]interface{}) string {
	for _, key := range []string{"title", "label"} {
		value := strings.TrimSpace(fmt.Sprint(prop[key]))
		if value != "" && value != "<nil>" {
			return value
		}
	}
	return name
}

func registeredToolFieldDescription(prop map[string]interface{}) string {
	value := strings.TrimSpace(fmt.Sprint(prop["description"]))
	if value == "<nil>" {
		return ""
	}
	return value
}

func registeredToolFieldOptions(prop map[string]interface{}) []map[string]interface{} {
	values := stringSliceFromAny(prop["enum"])
	if len(values) == 0 && normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"])) == registeredToolJSONSchemaArray {
		if itemValues := stringSliceFromAny(registeredToolAsMap(prop["items"])["enum"]); len(itemValues) > 0 {
			values = itemValues
		}
	}
	if len(values) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out = append(out, map[string]interface{}{"label": value, "value": value})
	}
	return out
}

func registeredToolResourceOptions(prop map[string]interface{}) []map[string]interface{} {
	for _, key := range []string{"x-options", "x_options", "options", "resources", "candidates"} {
		if options := registeredToolResourceOptionsFromAny(prop[key]); len(options) > 0 {
			return options
		}
	}
	values := stringSliceFromAny(prop["enum"])
	if len(values) == 0 && normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"])) == registeredToolJSONSchemaArray {
		values = stringSliceFromAny(registeredToolAsMap(prop["items"])["enum"])
	}
	if len(values) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			out = append(out, map[string]interface{}{"label": value, "value": value})
		}
	}
	return out
}

func registeredToolResourceOptionsFromAny(raw interface{}) []map[string]interface{} {
	items := registeredToolSliceItems(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		m := registeredToolAsMap(item)
		if len(m) == 0 {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text != "" && text != "<nil>" {
				out = append(out, map[string]interface{}{"label": text, "value": text})
			}
			continue
		}
		value := firstNonEmptyMISAgentView(nonEmptyStringFromAny(m["value"]), nonEmptyStringFromAny(m["id"]), nonEmptyStringFromAny(m["key"]), nonEmptyStringFromAny(m["name"]))
		if value == "" {
			continue
		}
		option := map[string]interface{}{
			"value": value,
			"label": firstNonEmptyMISAgentView(nonEmptyStringFromAny(m["label"]), nonEmptyStringFromAny(m["title"]), nonEmptyStringFromAny(m["name"]), value),
		}
		if description := nonEmptyStringFromAny(m["description"]); description != "" {
			option["description"] = description
		}
		if status := nonEmptyStringFromAny(m["status"]); status != "" {
			option["status"] = status
		}
		if data := registeredToolAsMap(m["data"]); len(data) > 0 {
			option["data"] = data
		}
		out = append(out, option)
	}
	return out
}

func registeredToolSchemaStringList(schema map[string]interface{}, keys ...string) []string {
	for _, key := range keys {
		if values := stringSliceFromAny(schema[key]); len(values) > 0 {
			return values
		}
	}
	return nil
}

func registeredToolMapperTargetFields(prop map[string]interface{}) []map[string]interface{} {
	for _, key := range []string{"x-target-fields", "x_target_fields", "targetFields", "target_fields"} {
		if fields := registeredToolMapperTargetFieldsFromAny(prop[key]); len(fields) > 0 {
			return fields
		}
	}
	props := registeredToolSchemaProperties(prop)
	required := stringSet(registeredToolRequiredFromSchema(prop))
	if len(props) == 0 {
		return nil
	}
	names := make([]string, 0, len(props))
	for name := range props {
		if strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	fields := make([]map[string]interface{}, 0, len(names))
	for _, name := range names {
		fieldProp := props[name]
		field := map[string]interface{}{
			"name":     name,
			"label":    registeredToolFieldLabel(name, fieldProp),
			"type":     registeredToolAgentViewFieldTypeForName(name, fieldProp),
			"required": required[name],
		}
		if description := registeredToolFieldDescription(fieldProp); description != "" {
			field["description"] = description
		}
		fields = append(fields, field)
	}
	return fields
}

func registeredToolMapperTargetFieldsFromAny(raw interface{}) []map[string]interface{} {
	items := registeredToolSliceItems(raw)
	if len(items) == 0 {
		return nil
	}
	fields := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		m := registeredToolAsMap(item)
		if len(m) == 0 {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text != "" && text != "<nil>" {
				fields = append(fields, map[string]interface{}{"name": text, "label": text})
			}
			continue
		}
		name := firstNonEmptyMISAgentView(nonEmptyStringFromAny(m["name"]), nonEmptyStringFromAny(m["id"]), nonEmptyStringFromAny(m["key"]))
		if name == "" {
			continue
		}
		field := map[string]interface{}{
			"name":     name,
			"label":    firstNonEmptyMISAgentView(nonEmptyStringFromAny(m["label"]), nonEmptyStringFromAny(m["title"]), name),
			"type":     firstNonEmptyMISAgentView(nonEmptyStringFromAny(m["type"]), "text"),
			"required": boolFromAny(m["required"]),
		}
		if description := nonEmptyStringFromAny(m["description"]); description != "" {
			field["description"] = description
		}
		fields = append(fields, field)
	}
	return fields
}

func registeredToolArrayTableColumns(prop map[string]interface{}) []map[string]interface{} {
	items := registeredToolAsMap(prop["items"])
	return registeredToolColumnsFromProperties(registeredToolSchemaProperties(items), stringSet(registeredToolRequiredFromSchema(items)))
}

func registeredToolObjectColumns(prop map[string]interface{}) []map[string]interface{} {
	return registeredToolColumnsFromProperties(registeredToolSchemaProperties(prop), stringSet(registeredToolRequiredFromSchema(prop)))
}

func registeredToolColumnsFromProperties(props map[string]map[string]interface{}, required map[string]bool) []map[string]interface{} {
	if len(props) == 0 {
		return nil
	}
	names := make([]string, 0, len(props))
	for name := range props {
		if strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	columns := make([]map[string]interface{}, 0, len(names))
	for _, name := range names {
		itemProp := props[name]
		column := map[string]interface{}{
			"name":     name,
			"label":    registeredToolFieldLabel(name, itemProp),
			"type":     registeredToolTableColumnTypeForName(name, itemProp),
			"required": required[name],
		}
		if options := registeredToolFieldOptions(itemProp); len(options) > 0 {
			column["type"] = "select"
			column["options"] = options
		}
		registeredToolApplySchemaConstraints(column, itemProp)
		columns = append(columns, column)
	}
	return columns
}

func registeredToolApplySchemaConstraints(target map[string]interface{}, prop map[string]interface{}) {
	if len(target) == 0 || len(prop) == 0 {
		return
	}
	if min, ok := numberFromAny(prop["minimum"]); ok {
		target["min"] = min
	}
	if max, ok := numberFromAny(prop["maximum"]); ok {
		target["max"] = max
	}
	if constValue, ok := prop["const"]; ok {
		target["constValue"] = constValue
	}
	if exclusiveMin, ok := registeredToolExclusiveBoundary(prop["exclusiveMinimum"], prop["minimum"]); ok {
		target["exclusiveMin"] = exclusiveMin
	}
	if exclusiveMax, ok := registeredToolExclusiveBoundary(prop["exclusiveMaximum"], prop["maximum"]); ok {
		target["exclusiveMax"] = exclusiveMax
	}
	if multipleOf, ok := numberFromAny(prop["multipleOf"]); ok {
		target["step"] = multipleOf
	}
	if minItems, ok := numberFromAny(prop["minItems"]); ok {
		target["minItems"] = minItems
	}
	if maxItems, ok := numberFromAny(prop["maxItems"]); ok {
		target["maxItems"] = maxItems
	}
	if boolFromAny(prop["uniqueItems"]) {
		target["uniqueItems"] = true
	}
	if boolFromAny(prop["readOnly"]) {
		target["readOnly"] = true
	}
	if boolFromAny(prop["writeOnly"]) || isSensitiveSchemaFormat(prop) {
		target["sensitive"] = true
	}
	if minLength, ok := numberFromAny(prop["minLength"]); ok {
		target["minLength"] = minLength
	}
	if maxLength, ok := numberFromAny(prop["maxLength"]); ok {
		target["maxLength"] = maxLength
	}
	if pattern := nonEmptyStringFromAny(prop["pattern"]); pattern != "" {
		target["pattern"] = pattern
	}
	if format := nonEmptyStringFromAny(prop["format"]); format != "" {
		target["format"] = format
	}
}

func isSensitiveSchemaFormat(prop map[string]interface{}) bool {
	return normalizeAgentViewSchemaFormatKind(nonEmptyStringFromAny(prop["format"])).IsSensitive()
}

func registeredToolRequiredFromSchema(schema map[string]interface{}) []string {
	return stringSliceFromAny(schema["required"])
}

func stringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			out[value] = true
		}
	}
	return out
}

func numberFromAny(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		text := strings.TrimSpace(v)
		if text == "" {
			return 0, false
		}
		var n json.Number = json.Number(text)
		value, err := n.Float64()
		return value, err == nil
	default:
		return 0, false
	}
}

func boolFromAny(value interface{}) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		parsed, _ := coerceAgentViewBoolToken(v)
		return parsed
	default:
		return false
	}
}

// nonEmptyStringFromAny delegates to the shared agentruntime helper.
func nonEmptyStringFromAny(value interface{}) string {
	return agentruntime.NonEmptyStringFromAny(value)
}

func registeredToolInferJSONType(value interface{}) string {
	switch value.(type) {
	case string:
		return "string"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		return "number"
	case bool:
		return "boolean"
	case []interface{}:
		return "array"
	case map[string]interface{}:
		return "object"
	default:
		rv := reflect.ValueOf(value)
		switch rv.Kind() {
		case reflect.Slice, reflect.Array:
			return "array"
		case reflect.Map, reflect.Struct:
			return "object"
		default:
			return ""
		}
	}
}

func registeredToolCollectionLen(value interface{}) (int, bool) {
	if value == nil {
		return 0, false
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len(), true
	default:
		return 0, false
	}
}

func registeredToolSliceItems(value interface{}) []interface{} {
	if value == nil {
		return nil
	}
	rv := reflect.ValueOf(value)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return nil
	}
	out := make([]interface{}, 0, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		out = append(out, rv.Index(i).Interface())
	}
	return out
}

func registeredToolArrayItemsUnique(value interface{}) bool {
	seen := map[string]bool{}
	for _, item := range registeredToolSliceItems(value) {
		key := stableSchemaValueKey(item)
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func stableSchemaValueKey(value interface{}) string {
	data, err := json.Marshal(value)
	if err == nil {
		return string(data)
	}
	return fmt.Sprint(value)
}

func formatConstraintNumber(value float64) string {
	text := fmt.Sprintf("%.6f", value)
	text = strings.TrimRight(text, "0")
	text = strings.TrimRight(text, ".")
	if text == "" || text == "-" {
		return "0"
	}
	return text
}

// agentViewPatternReCacheLimit bounds the compiled-pattern cache; model tool
// arguments can supply a fresh pattern on every call, and compiled regexps are
// too heavy to retain for the process lifetime.
const agentViewPatternReCacheLimit = 256

var (
	agentViewEmailRe          = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	agentViewUUIDRe           = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	agentViewPatternReCacheMu sync.Mutex
	agentViewPatternReCache   = make(map[string]*regexp.Regexp) // nil for invalid patterns
)

func cachedAgentViewPatternRegexp(pattern string) *regexp.Regexp {
	agentViewPatternReCacheMu.Lock()
	if cached, ok := agentViewPatternReCache[pattern]; ok {
		agentViewPatternReCacheMu.Unlock()
		return cached
	}
	agentViewPatternReCacheMu.Unlock()

	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}

	agentViewPatternReCacheMu.Lock()
	defer agentViewPatternReCacheMu.Unlock()
	if cached, ok := agentViewPatternReCache[pattern]; ok {
		return cached
	}
	if len(agentViewPatternReCache) >= agentViewPatternReCacheLimit {
		for key := range agentViewPatternReCache {
			delete(agentViewPatternReCache, key)
			break
		}
	}
	agentViewPatternReCache[pattern] = re
	return re
}

func registeredToolFormatValidationError(label, text, format string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	switch formatKind := normalizeAgentViewSchemaFormatKind(format); {
	case formatKind == agentViewSchemaFormatEmail:
		if agentViewEmailRe.MatchString(text) {
			return ""
		}
		return fmt.Sprintf("%s must be a valid email", label)
	case formatKind.IsURLLike():
		parsed, err := url.ParseRequestURI(text)
		if err == nil && parsed.Scheme != "" {
			return ""
		}
		return fmt.Sprintf("%s must be a valid URL", label)
	case formatKind == agentViewSchemaFormatUUID:
		if agentViewUUIDRe.MatchString(text) {
			return ""
		}
		return fmt.Sprintf("%s must be a valid UUID", label)
	case formatKind == agentViewSchemaFormatDate:
		if _, err := time.Parse("2006-01-02", text); err == nil {
			return ""
		}
		return fmt.Sprintf("%s must be a valid date", label)
	case formatKind.IsDateTime():
		if _, err := time.Parse(time.RFC3339, text); err == nil {
			return ""
		}
		if _, err := time.Parse("2006-01-02T15:04", text); err == nil {
			return ""
		}
		return fmt.Sprintf("%s must be a valid date and time", label)
	default:
		return ""
	}
}

func registeredToolTableColumnType(prop map[string]interface{}) string {
	return registeredToolTableColumnTypeForName("", prop)
}

func registeredToolTableColumnTypeForName(name string, prop map[string]interface{}) string {
	switch normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"])) {
	case registeredToolJSONSchemaNumber, registeredToolJSONSchemaInteger:
		return agentViewFieldTypeNumber.String()
	case registeredToolJSONSchemaBoolean:
		return agentViewFieldTypeBoolean.String()
	case registeredToolJSONSchemaDate:
		return agentViewFieldTypeDate.String()
	default:
		if registeredToolStringFieldIsDirectory(name, prop) {
			return agentViewFieldTypeDirectory.String()
		}
		return agentViewFieldTypeText.String()
	}
}

func coerceRegisteredToolValue(tool *RegisteredTool, key string, value interface{}, allArgs map[string]interface{}) interface{} {
	if tool == nil {
		return value
	}
	prop := registeredToolSchemaProperties(tool.InputSchema)[key]
	if len(prop) == 0 {
		if selected := registeredToolSelectedVariant(allArgs, registeredToolSchemaVariants(tool.InputSchema)); selected != nil {
			prop = registeredToolSchemaProperties(selected.Schema)[key]
		}
	}
	typ := normalizeRegisteredToolJSONSchemaType(fmt.Sprint(prop["type"]))
	if typ.IsObjectLike() && value != nil {
		text, ok := value.(string)
		if !ok {
			return value
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return value
		}
		var parsed interface{}
		if err := json.Unmarshal([]byte(text), &parsed); err == nil {
			return parsed
		}
	}
	return value
}
