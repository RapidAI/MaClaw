package guiapp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func semanticHostRejectResponse() *IMAgentResponse {
	return &IMAgentResponse{
		Text:           "当前能力目录未覆盖这项请求。",
		Error:          "semantic_capability_unmet",
		ResponseSource: "semantic_host_reject",
	}
}

func semanticHostRejectResponseForClassifierProtocolFailure() *IMAgentResponse {
	return &IMAgentResponse{
		Text:           "意图识别服务返回了不符合协议的结果，本次未执行。请重试；若持续出现，请检查模型的结构化输出兼容性。",
		Error:          "semantic_classifier_protocol_violation",
		ResponseSource: "semantic_host_reject",
	}
}

// semanticUnmappedCapabilityError names the label a turn was refused for.
//
// The label is carried as a value rather than left to be read back out of the
// message, so the refusal a user sees can depend on which family was missing
// without anything downstream parsing prose to find out.
type semanticUnmappedCapabilityError struct {
	Label intent.IntentLabel
}

func (e semanticUnmappedCapabilityError) Error() string {
	return fmt.Sprintf("semantic route has unmapped capability label %q", e.Label)
}

// semanticHostRejectResponseForKnownPlanError is the single dispatch table for
// every structured planning refusal. Both semanticHostRejectResponseForPlanError
// and semanticHostRejectResponseForManagedSurfaceFailure delegate here so a new
// error type cannot be handled in one entry point and silently dropped in the
// other.
func semanticHostRejectResponseForKnownPlanError(err error) (*IMAgentResponse, bool) {
	if err == nil {
		return nil, false
	}
	if errors.Is(err, errSemanticSessionCeilingSpent) {
		return &IMAgentResponse{ResponseSource: "semantic_session_ceiling"}, true
	}
	if semanticTrustedDocumentContextError(err) {
		return &IMAgentResponse{
			Text:           "之前选择的本地文档已变更、不可用或已过期。请重新选择该文档后再继续处理。",
			Error:          "semantic_trusted_document_context_stale",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	if semanticTrustedDocumentInputMissingOrAmbiguous(err) {
		return &IMAgentResponse{
			Text:           "请在当前消息中重新选择一份要读取的文档；多个文档请先明确指定其中一份。",
			Error:          "semantic_trusted_document_input_required",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	var unmapped semanticUnmappedCapabilityError
	if errors.As(err, &unmapped) {
		if unmapped.Label == intent.LabelWorkflowTask {
			return &IMAgentResponse{
				Text:           "这类多阶段任务要从工作流发起，普通对话不会自动启动它。用 /workflow 或界面上的工作流面板开始，就能按阶段推进。",
				Error:          "semantic_workflow_entry_required",
				ResponseSource: "semantic_host_reject",
			}, true
		}
		return semanticHostRejectResponse(), true
	}
	if errors.Is(err, errSemanticGenerateDeliveryConflict) {
		return &IMAgentResponse{
			Text:           "同一轮不能既按附件投递又生成新文档。分开说要发送哪份附件，或要生成什么内容。",
			Error:          "semantic_generate_delivery_conflict",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	if semanticUnmetHasReason(err, "policy_denied") {
		return &IMAgentResponse{
			Text:           "当前渠道或策略不允许这项操作。",
			Error:          "semantic_policy_denied",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	if semanticProducedDocumentError(err) {
		return &IMAgentResponse{
			Text:           "本任务已生成的文档已变更或不可用。这一轮不会另找文件，也不会重新投递。",
			Error:          "semantic_produced_document_stale",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	if errors.Is(err, errSemanticAwaitingConfirmation) {
		return &IMAgentResponse{
			Text:           "这项操作需要先经过你的确认，这一轮没有直接执行。",
			Error:          "semantic_awaiting_confirmation",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	// The turn named an implementation. Falling back to another backend without
	// saying so is the one outcome the user explicitly ruled out, so name the
	// product and stop rather than blaming catalog coverage.
	var pinnedUnavailable semanticPinnedProviderUnavailableError
	if errors.As(err, &pinnedUnavailable) {
		subject := "你指定的实现"
		if len(pinnedUnavailable.Providers) > 0 {
			subject = strings.Join(pinnedUnavailable.Providers, "、")
		}
		return &IMAgentResponse{
			Text:           subject + " 当前不可用（可能尚未完成连接，或该实现暂不支持这项能力），这一轮没有执行。已拒绝改用其他实现，避免结果来路不符你的要求。",
			Error:          "semantic_pinned_provider_unavailable",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	if semanticUnmetHasReason(err, "artifact_dependency_missing") {
		return &IMAgentResponse{
			Text:           "这次投递没有绑定到本任务已经生成的那份文档。这一轮不会另选文件，也不会生成新文档。",
			Error:          "semantic_artifact_dependency_missing",
			ResponseSource: "semantic_host_reject",
		}, true
	}
	var unmet semanticUnmetNeedsError
	if errors.As(err, &unmet) {
		if semanticUnmetOnlyBudget(unmet.Unmet) {
			return &IMAgentResponse{
				Text:           "这次请求的步骤超出了本轮计划额度，没有开始执行。",
				Error:          "semantic_plan_budget_exceeded",
				ResponseSource: "semantic_host_reject",
			}, true
		}
		// An incomplete, stale, or not-ready observation is not proof that the
		// capability is absent. no_feasible_provider stays on the generic catalog
		// refusal, including when it is mixed with an availability reason: retry
		// would not create the missing capability.
		if semanticUnmetOnlyReasons(unmet.Unmet,
			tool.CatalogCoverageReasonNotReady,
			tool.CatalogCoverageReasonIncomplete,
			tool.CatalogCoverageReasonStale) {
			if semanticUnmetHasReason(err, tool.CatalogCoverageReasonNotReady) {
				return &IMAgentResponse{
					Text:           "外部服务尚未就绪，这一轮没有执行。请稍后重试。",
					Error:          "semantic_provider_not_ready",
					ResponseSource: "semantic_host_reject",
				}, true
			}
			if semanticUnmetHasReason(err, tool.CatalogCoverageReasonIncomplete) {
				return &IMAgentResponse{
					Text:           "能力目录尚未准备完成，这一轮没有执行。请稍后重试。",
					Error:          "semantic_catalog_incomplete",
					ResponseSource: "semantic_host_reject",
				}, true
			}
			return &IMAgentResponse{
				Text:           "能力目录尚未完成刷新，这一轮没有执行。请稍后重试。",
				Error:          "semantic_catalog_stale",
				ResponseSource: "semantic_host_reject",
			}, true
		}
		return semanticHostRejectResponse(), true
	}
	return nil, false
}

// semanticHostRejectResponseForPlanError turns a planning failure into what the
// user is told.
func semanticHostRejectResponseForPlanError(err error) *IMAgentResponse {
	if resp, ok := semanticHostRejectResponseForKnownPlanError(err); ok {
		return resp
	}
	return semanticHostRejectResponse()
}

// semanticHostRejectResponseForManagedSurfaceFailure preserves the user-facing
// explanations for known planning outcomes while distinguishing an unavailable
// managed control plane from a genuine catalog coverage miss. In either case
// the host, rather than the legacy tool router, owns the response.
func semanticHostRejectResponseForManagedSurfaceFailure(err error) *IMAgentResponse {
	if resp, ok := semanticHostRejectResponseForKnownPlanError(err); ok {
		return resp
	}
	return &IMAgentResponse{
		Text:           "受管工具面暂时不可用，请稍后重试。",
		Error:          "semantic_surface_unavailable",
		ResponseSource: "semantic_host_reject",
	}
}
