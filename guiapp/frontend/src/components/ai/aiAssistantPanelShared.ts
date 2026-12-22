// Module-level constants, fingerprint helpers and store shims shared by
// AIAssistantPanel. Extracted verbatim from AIAssistantPanel.tsx to keep
// that file under its line limit; behavior is unchanged.
import type { ReactElement } from "react";
import type { ChatMessage } from "./useAIAssistant";
import type { AttachmentInfo } from "./useBufferQueue";
import type { ConversationBranchPointLike } from "./assistantPreviewState";
import type { GitConnectView } from "../layout/CloudGitConnectDialog";
import { codingAgentTurnFileChanges } from "./CodingAgentProgressStatus";
import { useRunningPluginPreviews } from "../plugins/pluginPreview";

export const EMPTY_CHAT_MESSAGES: ChatMessage[] = [];
export const EMPTY_PROGRESS_MESSAGES: ChatMessage[] = [];
export const EMPTY_CODING_TURN_FILES: ReturnType<typeof codingAgentTurnFileChanges> = { files: [], added: 0, removed: 0 };
export const EMPTY_BRANCH_POINTS: ConversationBranchPointLike[] = [];
export const EMPTY_BRANCH_POINT_MAP = new Map<number, ConversationBranchPointLike>();
export const ARCHIVED_VIEW_MESSAGES: ChatMessage[] = [{ id: "archived-view", role: "system", content: "", timestamp: 0 }];

/** One interactive approval the panel still owes an answer to. */
export type PendingScopeApproval = {
    id: string;
    tool: string;
    path: string;
    projectPath: string;
    tabProject: string;
    directory: string;
    timeoutSeconds: number;
    /** Timeout left when the panel adopted an already-pending request. */
    remainingSeconds?: number;
    kind: string;
    message: string;
    autoAllow: boolean;
    maintenance: boolean;
};

// Length + a short tail sample keeps appends O(1). The producer-owned revision
// distinguishes replacements whose length and sampled tail stay unchanged.
export function liveTextFingerprint(text: string | undefined, revision: number): string {
    return `${revision}:${text ? `${text.length}:${text.slice(-48)}` : ''}`;
}

// The interactive cards are drawn from the message, so their content belongs
// in every render-cache key that decides whether to rebuild the bubble. A
// final round can keep the streamed text and only add an approval/question
// card; a key without the card reuses the pre-card node and the buttons never
// appear. Commands are included because a re-issued card can keep the same
// option count with different choices.
export function replyCardFingerprint(msg: ChatMessage): string {
    // Most messages carry no card; keep the common render path allocation-free.
    if (!msg.actions?.length && !msg.confirmation && !msg.unfinishedSlot) return '';
    const actions = msg.actions?.map(action => `${action.label}>${action.command}>${action.style ?? ''}`).join(',') ?? '';
    const confirmation = msg.confirmation ? `${msg.confirmation.id || ''}:${msg.confirmation.status || ''}` : '';
    const slot = msg.unfinishedSlot ? `${msg.unfinishedSlot.slotID || ''}:${msg.unfinishedSlot.status || ''}:${msg.unfinishedSlot.actions?.length ?? 0}` : '';
    return `${actions}|${confirmation}|${slot}`;
}

export const emptyAssistantMessages: ChatMessage[] = [];
export const noopAssistantMessagesSubscribe = () => () => {};
export const getEmptyAssistantMessages = () => emptyAssistantMessages;
export const emptyAssistantProgressMessages: ChatMessage[] = [];
export const noopAssistantProgressSubscribe = () => () => {};
export const getEmptyAssistantProgressMessages = () => emptyAssistantProgressMessages;
export const EMPTY_PLUGIN_PREVIEW_PAGES: ReturnType<typeof useRunningPluginPreviews> = [];
export const EMPTY_PENDING_ATTACHMENTS: AttachmentInfo[] = [];
export const EMPTY_SELECTED_FILE_PATHS: string[] = [];
export const EMPTY_PROGRESS_NODES: ReactElement[] = [];
export const NOOP_CALLBACK = () => undefined;

/** Seconds the local plan-approval gate waits for an explicit decision before
 *  it counts as approved and implementation starts (local workbench only —
 *  remote/cloud gates decide on another machine and are never auto-fired). */
export const CODING_PLAN_GATE_AUTO_APPROVE_SECS = 60;

export function taskGitBindingKey(view: GitConnectView | undefined): string {
    if (!view) return "";
    return JSON.stringify([view.connected || false, view.service || "", view.origin || "", view.repo || "", view.ref || "", view.dir || ""]);
}
