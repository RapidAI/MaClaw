// 布宝工作台的聊天消息 store。
//
// 工作台 cover 在切走任务 tab 时会整体卸载（BubaoWorkbenchHost setOpen(false)），
// 组件本地的 useState 跟着丢掉 —— 切回来聊天内容就没了。消息放在模块级
// （与 bubaoSteward 的任务行同一个模式），cover 卸载也不丢，只在应用重启时清零。
//
// 超过活窗口长度的更早消息自动滚进 archived：活窗口保留最近的
// BUBAO_CHAT_HOT_MESSAGES 条，滚动边界对齐到用户气泡，让一对「提问-回答」
// 不被拆进归档和活窗口两边。归档列表由「查看历史消息」对话框读（分页渲染）。
//
// 清屏（clearBubaoChat）只清对话与归档；任务板（stewardTasks）是另一个
// store，清屏不碰它。

import type { StewardAttachment } from "./bubaoSteward";

/** 汇报气泡带着的那份报告。
 *
 * 与板面说的是同一件事（同 reason/路径），另外还带结论、完整回答和产出物。
 * key 是去重键：同一条汇报的补发要落回同一个气泡，不是新开一个。 */
export interface BubaoChatReport {
    reason: string;
    projectPath: string;
    /** 去重键：任务 + 轮次 + 原因。 */
    key?: string;
    /** 任务名。 */
    name?: string;
    /** local / cloud / remote_device. Cloud and remote tasks have no local
     * task view, so the report card must not offer a local "take over". */
    location?: string;
    /** 这条汇报来自哪个 MBot。空表示本机任务。 */
    botName?: string;
    /** 任务自己那一句结果。 */
    text?: string;
    /** 布宝自己写的结论。 */
    conclusion?: string;
    /** 任务自己的完整回答。 */
    body?: string;
    /** 这一轮交付的文件。 */
    attachments?: StewardAttachment[];
    /** 一共交付了多少个（列出来的可能只有前面这些）。 */
    attachmentsTotal?: number;
    /** 文件太多没列全：卡片上得说清楚还剩几个。 */
    attachmentsTruncated?: boolean;
}

export interface BubaoChatMessage {
    role: "user" | "assistant";
    text: string;
    /** 单调递增的序号。语音播报按它推进，清屏不会让计数倒退。 */
    id: number;
    /** 布宝 watcher 的汇报气泡：与板面说的是同一件事（同 reason/路径）。 */
    report?: BubaoChatReport;
    /** 措辞还没定稿：模型正在改写这句话。定稿前不播报，免得声音和
     * 屏幕上的字对不上。 */
    composing?: boolean;
}

/** 活窗口保留的消息条数（与 agent 面板 CONVERSATION_VIEW_HOT_MESSAGES 同量级）。 */
export const BUBAO_CHAT_HOT_MESSAGES = 40;
/** 归档列表的封顶条数，更早的直接丢弃，内存有界。 */
export const BUBAO_CHAT_ARCHIVED_CAP = 200;

type Listener = () => void;

let messages: BubaoChatMessage[] = [];
let archived: BubaoChatMessage[] = [];
/** 已经说过的汇报（按去重键）。
 *
 * 清屏把气泡清掉了，但这条汇报用户早就听过了：后端补发的富汇报不该把它
 * 原样复活 —— 清屏就是清屏。键留在记忆里，气泡走了键还在。 */
const spokenReportKeys: string[] = [];
const spokenReportKeySet = new Set<string>();
/** 键的记忆有上限：留太多也没用，早期的汇报就当没说过。 */
const SPOKEN_REPORT_KEYS_CAP = 200;
/** 清屏置位：连静态欢迎气泡一起清掉，置位后欢迎语不再回来（重启才复位）。 */
let cleared = false;
let seq = 0;
const listeners = new Set<Listener>();

function notify() {
    listeners.forEach((listener) => listener());
}

export function getBubaoChatMessages(): BubaoChatMessage[] {
    return messages;
}

export function getBubaoArchivedMessages(): BubaoChatMessage[] {
    return archived;
}

export function getBubaoArchivedCount(): number {
    return archived.length;
}

export function getBubaoChatCleared(): boolean {
    return cleared;
}

export function subscribeBubaoChat(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** 活窗口的第一条下标：从 HOT 条上限往前对齐到最近的用户气泡。0 表示
 * 没有要滚出去的；对齐到 0 也退回硬切，归档至少要滚出去一整批。 */
export function bubaoChatHotCut(rows: BubaoChatMessage[], hot = BUBAO_CHAT_HOT_MESSAGES): number {
    if (rows.length <= hot || hot < 1) return 0;
    const cut = rows.length - hot;
    for (let index = cut; index > 0; index--) {
        if (rows[index]?.role === "user") return index;
    }
    return cut;
}

export function appendBubaoChatMessage(
    role: BubaoChatMessage["role"],
    text: string,
    report?: BubaoChatReport,
    options?: { composing?: boolean },
): number {
    seq += 1;
    const row: BubaoChatMessage = { role, text, id: seq };
    if (report) row.report = report;
    if (options?.composing) row.composing = true;
    let next = [...messages, row];
    let nextArchived = archived;
    const cut = bubaoChatHotCut(next);
    if (cut > 0) {
        nextArchived = [...nextArchived, ...next.slice(0, cut)];
        if (nextArchived.length > BUBAO_CHAT_ARCHIVED_CAP) {
            nextArchived = nextArchived.slice(nextArchived.length - BUBAO_CHAT_ARCHIVED_CAP);
        }
        next = next.slice(cut);
    }
    messages = next;
    archived = nextArchived;
    notify();
    return seq;
}

/** 就地改一条消息的措辞：模型回话后，宿主那句被换成模型那句。
 * 空文案表示只改状态不改字。找不到（已清屏或已归档）时返回 false。 */
export function updateBubaoChatMessage(
    id: number,
    text: string,
    options?: { composing?: boolean; report?: BubaoChatReport },
): boolean {
    const patch = (row: BubaoChatMessage): BubaoChatMessage => {
        const next = { ...row };
        if (text) next.text = text;
        if (options && "composing" in options) {
            if (options.composing) next.composing = true;
            else delete next.composing;
        }
        if (options?.report) next.report = options.report;
        return next;
    };
    let hit = false;
    let nextMessages = messages;
    let nextArchived = archived;
    if (messages.some((row) => row.id === id)) {
        nextMessages = messages.map((row) => (row.id === id ? patch(row) : row));
        hit = true;
    }
    if (archived.some((row) => row.id === id)) {
        nextArchived = archived.map((row) => (row.id === id ? patch(row) : row));
        hit = true;
    }
    if (!hit) return false;
    messages = nextMessages;
    archived = nextArchived;
    notify();
    return true;
}

/** 把一条汇报落成一个气泡。
 *
 * 同一条汇报只会占一个气泡：后端先发状态，再补发结论、完整回答和产出物，
 * 第二次来的还是那件事 —— 它落回原来那个气泡，把内容补齐，而不是再开
 * 一个把同一件事说两遍。 */
export function upsertBubaoChatReport(report: BubaoChatReport, text: string): number {
    const key = (report.key || "").trim();
    if (key) {
        const live = messages.find((row) => row.report?.key === key);
        if (live) {
            updateBubaoChatMessage(live.id, text, { report });
            return live.id;
        }
        const archivedRow = archived.find((row) => row.report?.key === key);
        if (archivedRow) {
            updateBubaoChatMessage(archivedRow.id, text, { report });
            return archivedRow.id;
        }
        // 气泡已经被清屏清掉了，而这条汇报用户早就听过了：补发的富汇报
        // 不该把它原样复活。清屏就是清屏。
        if (spokenReportKeySet.has(key)) return -1;
    }
    const id = appendBubaoChatMessage("assistant", text, report);
    if (key) rememberSpokenReportKey(key);
    return id;
}

/** 记住这条汇报说过了：清屏之后也不许它原样回来。 */
function rememberSpokenReportKey(key: string) {
    if (!key || spokenReportKeySet.has(key)) return;
    spokenReportKeySet.add(key);
    spokenReportKeys.push(key);
    if (spokenReportKeys.length > SPOKEN_REPORT_KEYS_CAP) {
        const dropped = spokenReportKeys.shift();
        if (dropped) spokenReportKeySet.delete(dropped);
    }
}

/** 仅清屏：对话与归档都清掉；进行中的轮次之后照常把新消息追加进来，
 * 任务板与未确认的计划都不受影响。 */
export function clearBubaoChat(): void {
    if (messages.length === 0 && archived.length === 0 && cleared) return;
    messages = [];
    archived = [];
    cleared = true;
    notify();
}

export function resetBubaoChatForTests(): void {
    messages = [];
    archived = [];
    cleared = false;
    seq = 0;
    spokenReportKeys.length = 0;
    spokenReportKeySet.clear();
    notify();
}
