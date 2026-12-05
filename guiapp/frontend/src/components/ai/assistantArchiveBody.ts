import type { ChatMessage } from "./useAIAssistant";
import { REASONING_FOLLOWUP_MAX_CHARS, capReasoningForDisplay, cleanReasoningTrailForBody, visibleAssistantReplyForMessage } from "./assistantReasoningBody";
import { completedAssistantSummary, stripAssistantToolCallMarkers } from "./assistantToolCall";
import { stripCodingAgentAuditSections } from "./codingAgentUserFinish";
import { userTurnDisplayView, type UserTurnDisplayAttachment } from "./userTurnDisplay";
import { omitGoalContinuationHeader } from "./visibleChatText";

function messageText(value: unknown): string {
    return typeof value === "string" ? value : "";
}

/**
 * Text the archive row shows. Pure helpers only: the live transcript's reply
 * cleaners keep a single shared cursor, and calling them here would reset the
 * open conversation mid-stream.
 *
 * User rows drop host prompt blocks. Assistant rows use the same settled-reply
 * split as the live bubble (summary, audit cut, CoT kept out of the answer).
 * ChatSessionLocator's hover preview reuses this so a card excerpt matches
 * what the transcript actually rendered.
 */
export function archiveMessageView(message: ChatMessage): { body: string; reasoning: string; attachments: UserTurnDisplayAttachment[] } {
    if (message.role === "user") {
        const view = userTurnDisplayView(messageText(message.content), message.attachments);
        return {
            body: view.text.trim() ? view.text : "",
            reasoning: "",
            attachments: view.attachments.filter((attachment) => attachment.fileName || attachment.filePath),
        };
    }
    if (message.role !== "assistant") {
        const content = omitGoalContinuationHeader(messageText(message.content).trim());
        const reasoning = omitGoalContinuationHeader(messageText(message.reasoning).trim());
        return { body: content || reasoning, reasoning: "", attachments: [] };
    }
    const rawContent = omitGoalContinuationHeader(messageText(message.content));
    const rawReasoning = omitGoalContinuationHeader(messageText(message.reasoning).trim());
    const cleanedReasoning = rawReasoning ? cleanReasoningTrailForBody(capReasoningForDisplay(rawReasoning)) : "";
    const coding = !!message.codingTimeline?.length;
    const toolCalls = !!message.toolCalls?.length;
    // Same lane split as the live bubble. A short trail with no answer is the
    // message. A longer trail stays behind 思考过程; copying it painted a
    // scratchpad as the archived reply.
    const visible = visibleAssistantReplyForMessage(rawContent, cleanedReasoning, { coding, toolCalls });
    const settled = toolCalls || message.resultStatus === "incomplete" || message.resultStatus === "completed" || rawContent.includes("maclaw-tool:");
    const summary = settled ? completedAssistantSummary(visible.content, message.resultText) : visible.content;
    let body = stripCodingAgentAuditSections(stripAssistantToolCallMarkers(summary)).trim();
    let reasoning = stripAssistantToolCallMarkers(visible.reasoning).trim();
    // Only an empty ordinary-chat lane can be a short reasoning-only reply.
    // A coding timeline owns that thought, and a think block peeled out of
    // content stays behind 思考过程 even when it is short.
    if (!body && reasoning && !toolCalls && !coding && !rawContent.trim() && reasoning.length <= REASONING_FOLLOWUP_MAX_CHARS) {
        body = reasoning;
        reasoning = "";
    }
    return { body, reasoning, attachments: [] };
}
