// 布宝输入区历史召回的附件记录（会话级，模块级内存）。
//
// 召回的文字源是 bubaoChat 的用户行（后端存档，重启后仍在）；聊天行里没有
// composer 附件，所以附件在这里另记一份：发送时记下（文本 + 当时挂着的文件），
// ↑ 召回那一行时把附件一起放回 chips。盖子开关不丢（模块级），应用重启清零
// —— 重启后只有文字可召回，这是「不新增后端存档」的取舍（2026-12-08 定案）。
//
// 条目形状与上限直接复用 agent 的 promptHistory：appendPromptHistory 自带
// 连续相同（文本+附件）去重与 PROMPT_HISTORY_LIMIT 封顶，与 agent 输入区
// 同一份规则。变更只在发送时发生（聊天行同一时刻也在变，工作台照常重渲染），
// 这里仍然给一套 subscribe/getSnapshot，按 store 的常规接法挂进组件。

import {
    appendPromptHistory,
    type PromptHistoryEntry,
} from "../ai/promptHistory";
import { stewardFileKind, type StewardFile } from "./bubaoSteward";

let entries: PromptHistoryEntry[] = [];
const listeners = new Set<() => void>();

function notify() {
    listeners.forEach((listener) => listener());
}

/** 记一次发送：文字与当时挂着的附件。没有路径的行（预览占位）记不进来，
 * 它们本来就不是能重新挂回 composer 的东西。空文本（纯附件发送）不记：
 * 行走按文字走，没有文字的行永远召回不到，留着只是占封顶的死条目。 */
export function rememberBubaoInputEntry(text: string, files: readonly StewardFile[]): void {
    if (!text.trim()) return;
    const sources = files
        .filter((file) => (file.path || "").trim())
        .map((file) => ({ filePath: file.path, fileName: file.name }));
    const next = appendPromptHistory(entries, text, sources);
    if (next === entries) return;
    entries = next;
    notify();
}

export function getBubaoInputEntries(): PromptHistoryEntry[] {
    return entries;
}

export function subscribeBubaoInputHistory(listener: () => void): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** 附件历史放回 composer chips：路径与名字保留，kind 按名字重新判定，
 * recognized 不回填 —— 那是发送时的识别结果，召回时重新认。缺名字取
 * basename（promptHistory.fileNameOf 同一语义），不能拿整条路径当名字。 */
export function historyAttachmentsToStewardFiles(
    attachments: ReadonlyArray<{ filePath?: string; fileName?: string } | null | undefined>,
): StewardFile[] {
    const out: StewardFile[] = [];
    for (const item of attachments || []) {
        const path = (item?.filePath || "").trim();
        if (!path) continue;
        const name = ((item?.fileName || "") || "").trim() || path.split(/[/\\]/).pop() || path;
        out.push({ name, kind: stewardFileKind(name), path });
    }
    return out;
}

export function resetBubaoInputHistoryForTests(): void {
    entries = [];
    notify();
}
