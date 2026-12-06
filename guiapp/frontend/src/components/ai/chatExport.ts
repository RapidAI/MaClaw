import type { ChatMessage } from "./useAIAssistant";
import { completedAssistantSummary } from "./assistantToolCall";
import { isPersonOriginText } from "./codingRoundGoal";
import { userTurnDisplayView } from "./userTurnDisplay";

/** One transcript turn handed to the PDF exporter. Mirrors main.ChatExportTurn. */
export interface ChatExportTurn {
    role: "user" | "assistant";
    content: string;
}

/**
 * Rows that are host bookkeeping rather than conversation the reader wrote or
 * read: news cards, trace rows, task-context injections, background task
 * cards, goal checklists, and the host's guide receipts. Exporting them would
 * put system notices into a document the reader shares with other people.
 */
const CHAT_EXPORT_SKIP_KINDS = new Set([
    "news",
    "trace",
    "taskContext",
    "chatTask",
    "goalChecklist",
    "guideReceipt",
    "guideRejection",
    "guideInjection",
]);

function attachmentLabel(filePath: string, fileName?: string): string {
    const named = String(fileName || "").trim();
    if (named) return named;
    const base = String(filePath || "").split(/[/\\]/).pop() || "";
    return base.trim();
}

/**
 * Builds the turns a chat PDF should contain, in transcript order.
 *
 * A user turn exports what the user typed: the composer's file-picker markers,
 * vision/OCR notes and host injections are peeled off exactly as the chat
 * bubble peels them, and attached files are named on their own line. An
 * assistant turn exports the answer the reader saw — for a tool-using turn
 * that is the terminal reply, not the live tool transcript.
 *
 * Rows the host wrote are left out: a card action label, a plan-gate
 * command, a machine payload. The reader did not type them, and a document
 * they share is a record of what they said.
 */
export function chatExportTurns(messages: readonly ChatMessage[]): ChatExportTurn[] {
    const turns: ChatExportTurn[] = [];
    for (const message of messages) {
        if (!message || CHAT_EXPORT_SKIP_KINDS.has(message.kind || "")) continue;
        if (message.role === "user") {
            // The host's own words: a card action label ("确认并开始"), a
            // plan-gate command, a machine payload. The reader did not type
            // them, so they have no place in a document they share.
            if (message.hostAuthored) continue;
            // A round the machine opened on its own (a deploy, an ops run)
            // carries the host's own words. The words the person typed on
            // another surface — the controller, the editor, the cloud
            // console — are theirs, and those rows stay in the export.
            if (message.hostInitiated && !isPersonOriginText(message.content || "")) continue;
            const view = userTurnDisplayView(message.content || "", message.attachments);
            const text = view.text.trim();
            const files: string[] = [];
            for (const attachment of view.attachments) {
                const label = attachmentLabel(attachment.filePath, attachment.fileName);
                if (label && !files.includes(label)) files.push(label);
            }
            // An attachment-only send has no typed text left after the picker
            // block is peeled off, but the files are still part of the turn.
            if (!text && files.length === 0) continue;
            const fileLine = files.length ? `附件：${files.join("、")}` : "";
            const content = text && fileLine ? `${text}\n\n${fileLine}` : (text || fileLine);
            turns.push({ role: "user", content });
            continue;
        }
        if (message.role !== "assistant") continue;
        const text = completedAssistantSummary(message.content || "", message.resultText).trim();
        if (!text) continue;
        turns.push({ role: "assistant", content: text });
    }
    return turns;
}
