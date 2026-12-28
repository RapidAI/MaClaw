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
//
// 持久化（bubao_chat_state.db，App 的 LoadBubaoChatState / SaveBubaoChatState）：
// 宿主挂载时读一次档，但只取汇报去重键和序号 —— 上一次的对话**不装回界面**
// （启动即清屏，工作台开场只等本轮的画像卡）。DB 照旧落盘，原因在后端：
// loadBubaoChatBriefingSpentState 从它的 briefing_json 列读画像卡
// 「已接下/跳过」的状态。所以启动清屏不写库 —— 旧存档是后端读卡状态的
// 来源，等本轮真的有新内容（本轮的卡自带后端合并过的用过状态）才整表
// 写回，旧对话随之让位。localStorage 不接 —— WebView 的 profile 可能被
// 清掉，存那儿等于没存。模块级变量管「盖子重开还在」。
// 水合开始后到落定前落进来的消息（事件比装载快的那一小段）在水合完成时
// 按原顺序补回来，谁都不丢。

import { BubaoChatDeleteSession, BubaoChatDigestGet, BubaoChatDigestResume, BubaoChatDigestUpdate, BubaoChatListSessions, BubaoChatLoadSession, BubaoChatRotateSession, LoadBubaoChatState, SaveBubaoChatState } from "../../../wailsjs/go/main/App";
import {
    carryBubaoChatDigestForSession,
    clearBubaoChatDigestForNewSession,
    configureBubaoChatDigestBridge,
    hydrateBubaoChatDigestAfter,
    noteBubaoChatDigestStoreChanged,
    resetBubaoChatDigestForTests,
    type BubaoChatDigest,
    type BubaoChatDigestBridge,
    type BubaoChatDigestUpdatePayload,
} from "./bubaoChatDigest";
import { PROMPT_HISTORY_LIMIT } from "../ai/promptHistory";
import type { StewardAttachment, StewardPatrolSuggestion } from "./bubaoSteward";
import {
    bubaoProfileBriefingDay,
    bubaoProfileTextVersionRank,
    bubaoProfileUnionPaths,
    type BubaoProfileBriefing,
    type BubaoProfileUseMark,
} from "./bubaoProfile";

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
    /** 巡场模式（reason === "patrol"）：observe / suggest / confirm_dispatch。 */
    patrolMode?: string;
    /** 巡场报告的可确认建议（confirm_dispatch 才有，P1-4）。 */
    patrolSuggestions?: StewardPatrolSuggestion[];
    /** 改进循环摘要（improved / unimprovable）。 */
    summary?: string;
    /** 改进循环的差距说明（improving / unimprovable）。 */
    gap?: string;
    /** 改进循环下一步命令（improving）。 */
    nextStep?: string;
    /** 已重试/改进的次数。 */
    attempts?: number;
}

export interface BubaoChatMessage {
    role: "user" | "assistant";
    text: string;
    /** 单调递增的序号。语音播报按它推进，清屏不会让计数倒退。 */
    id: number;
    /** 布宝 watcher 的汇报气泡：与板面说的是同一件事（同 reason/路径）。 */
    report?: BubaoChatReport;
    /** 布宝开机时给的那张卡：用户画像 + 从画像里挑出来的几件可做的事。
     * 它占一个气泡，所以它在聊天记录里，也重启后还在。 */
    briefing?: BubaoProfileBriefing;
    /** 措辞还没定稿：模型正在改写这句话。定稿前不播报，免得声音和
     * 屏幕上的字对不上。 */
    composing?: boolean;
    /** 这一条在等结果：屏幕上不落句子，只显示「在工作中」的动态指示。
     *
     * 等结果的那几类回合（件数问句、清单问句、指代状态问句）不再先落
     * 一句套话（「我数一下板面上有几件在跑」）—— 用户看到的是几个波动
     * 的小点，答案到了再把那句话换上去。 */
    thinking?: boolean;
    /** 这条消息属于哪一件活。空 = 不属于任何一件（全局的话）。
     *
     * 聊天曾经是一条全局流，板面却已经按任务分组 —— 任务分得清、
     * 对话分不清。文章开篇那个痛点（被打个岔，回来找不到刚才聊到
     * 哪了）说的就是这个。本地任务用规范化后的 project path，
     * 云端用实例 + 任务键（cloud-agent/<实例>/<任务>）。 */
    taskKey?: string;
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
/** 清屏置位：连静态欢迎气泡一起清掉，置位后欢迎语不再回来（本轮内）。
 * 模块初始就是置位：水合落定之前不知道这是不是新装机，先按「用过程序」
 * 开场（空聊天、无欢迎）—— 否则老用户的欢迎语会先画一帧、再被水合收掉
 * （水合在宿主的 effect 里，首帧之后才落定）。新装机由水合翻回来
 * （存档是空的，欢迎气泡是它的首次开场白）；用过程序的每次启动都保持
 * 置位 —— 开场只等本轮的画像卡（见 hydrateBubaoChatFromBackend）。 */
let cleared = true;
let seq = 0;
const listeners = new Set<Listener>();

function notify() {
    userPromptRowsCache = null;
    threadMessagesCache = null;
    threadListCache = null;
    // P1-3：看一眼有没有新的定稿消息，有就排一次防抖摘要更新（旧通道无
    // 摘要方法时 note 内部直接忽略）。
    noteBubaoChatDigestStoreChanged(() => [...archived, ...messages]);
    listeners.forEach((listener) => listener());
}

// —— 持久化（bubao_chat_state.db）——

/** 防抖窗口：汇报是成对来的（状态一条、富汇报紧跟着一条），立刻写盘会
 * 把同一份状态写两遍。400ms 内的变更合并成一次整表落盘。 */
const BUBAO_CHAT_SAVE_DEBOUNCE_MS = 400;

/** 落盘的那份状态。字段与后端 BubaoChatState 一一对应（camelCase）。 */
export interface BubaoChatPersistedState {
    messages: BubaoChatMessage[];
    archived: BubaoChatMessage[];
    spokenKeys: string[];
    cleared: boolean;
    lastSeq: number;
}

/** 可替换的存取通道：生产走 wails 绑定，测试注入假通道验证行为。
 * 绑定缺失（预览页、旧 webview）时调用会抛错，这里接住：读不到存档不是
 * 错误，聊天照旧在内存里活着。 */
/** 历史场次的一张摘要（P0-2）。 */
export interface BubaoChatSessionMeta {
    session_id: string;
    started_at?: string;
    ended_at?: string;
    message_count?: number;
    summary?: string;
}

/** 一场历史场次的只读内容（P0-2）。 */
export interface BubaoChatSessionView extends BubaoChatSessionMeta {
    messages: BubaoChatMessage[];
    spoken_keys?: string[];
    /** P1-3：随快照归档的对话摘要。 */
    digest?: BubaoChatDigest | null;
}

export interface BubaoChatPersistBridge {
    load(): Promise<BubaoChatPersistedState>;
    save(state: BubaoChatPersistedState): Promise<void>;
    /** 把当前场快照进历史表（幂等）。旧假通道没有这个方法时跳过。 */
    rotate?(reason: "startup" | "new"): Promise<{ session_id?: string; archived?: boolean } | null>;
    listSessions?(): Promise<BubaoChatSessionMeta[]>;
    loadSession?(sessionId: string): Promise<BubaoChatSessionView | null>;
    deleteSession?(sessionId: string): Promise<void>;
    /** P1-3：摘要读取/增量更新/接着聊复制。旧假通道没有这三个方法时摘要停用。 */
    getDigest?(sessionId: string): Promise<BubaoChatDigest | null | undefined>;
    updateDigest?(req: BubaoChatDigestUpdatePayload): Promise<BubaoChatDigest | null | undefined>;
    resumeDigest?(sourceSessionId: string): Promise<BubaoChatDigest | null | undefined>;
}

function defaultBubaoChatPersistBridge(): BubaoChatPersistBridge {
    return {
        load: () => LoadBubaoChatState() as unknown as Promise<BubaoChatPersistedState>,
        save: (state) => SaveBubaoChatState(state as never) as unknown as Promise<void>,
        rotate: (reason) => BubaoChatRotateSession({ reason }) as unknown as Promise<{ session_id?: string; archived?: boolean } | null>,
        listSessions: () => BubaoChatListSessions() as unknown as Promise<BubaoChatSessionMeta[]>,
        loadSession: (sessionId) => BubaoChatLoadSession(sessionId) as unknown as Promise<BubaoChatSessionView | null>,
        deleteSession: (sessionId) => BubaoChatDeleteSession(sessionId) as unknown as Promise<void>,
        getDigest: (sessionId) => BubaoChatDigestGet(sessionId) as unknown as Promise<BubaoChatDigest | null | undefined>,
        updateDigest: (req) => BubaoChatDigestUpdate(req as never) as unknown as Promise<BubaoChatDigest | null | undefined>,
        resumeDigest: (sourceSessionId) => BubaoChatDigestResume(sourceSessionId) as unknown as Promise<BubaoChatDigest | null | undefined>,
    };
}

function digestBridgeFor(bridge: BubaoChatPersistBridge): BubaoChatDigestBridge | null {
    if (typeof bridge.getDigest !== "function" || typeof bridge.updateDigest !== "function" || typeof bridge.resumeDigest !== "function") {
        return null;
    }
    return {
        get: (sessionId) => bridge.getDigest!(sessionId),
        update: (req) => bridge.updateDigest!(req),
        resume: (sourceSessionId) => bridge.resumeDigest!(sourceSessionId),
    };
}

let persistBridge: BubaoChatPersistBridge = defaultBubaoChatPersistBridge();
configureBubaoChatDigestBridge(digestBridgeFor(persistBridge));

export function setBubaoChatPersistBridgeForTests(bridge: BubaoChatPersistBridge | null): void {
    persistBridge = bridge ?? defaultBubaoChatPersistBridge();
    configureBubaoChatDigestBridge(digestBridgeFor(persistBridge));
}

let hydrated = false;
let hydrating = false;
/** 水合开始后落进来的消息：装载落定后按原顺序补回来，谁都不丢。 */
let arrivedDuringHydration: BubaoChatMessage[] = [];
/** 水合期间用户清了屏：清屏的意图压过装载回来的旧状态。 */
let clearedDuringHydration = false;
let saveTimer: ReturnType<typeof setTimeout> | null = null;
/** 上一次写盘的内容指纹：内容没变就不用再写一次。 */
let lastPersistedFingerprint = "";

/** 从后端存档水合一次。模块级幂等：宿主每次挂载都调，只有第一次生效。
 *
 * 这是启动清屏的那一刻：读档只取汇报去重键和序号，上一次的对话不装回
 * 界面 —— 工作台开场只等本轮的画像卡。存档里有内容（用过程序）的开场
 * 连欢迎气泡也不摆；空存档（新装机）按读到的 cleared 走，欢迎气泡照旧。
 * 启动清屏不写库：旧存档是后端读画像卡「已接下/跳过」的来源
 * （loadBubaoChatBriefingSpentState），等本轮真的有新内容才整表写回。
 *
 * 装载是异步的，这期间事件可能已经把消息推进了内存 —— 它们被记下来，
 * 装载落定后按原 id 按原顺序补回（id 不能变：拿着它找这条气泡的改写
 * 必须还找得到）。汇报走同去重键合并：同一件事在内存里已有气泡就并进去，
 * 不开新的。装载失败（数据库被锁、预览页）不是错误：内存照旧，这正是它
 * 之前一直的行为。 */
export function hydrateBubaoChatFromBackend(): void {
    if (hydrated || hydrating) return;
    hydrating = true;
    // 启动清史前先把上一场快照进历史表：后端读的是当前库里的那一份，
    // 这一步只读拷贝，不改当前存档（旧存档仍是后端读画像卡状态的来源）。
    let startupRotate: Promise<unknown> | null = null;
    try {
        const started = persistBridge.rotate?.("startup");
        if (started && typeof (started as { then?: unknown }).then === "function") {
            startupRotate = Promise.resolve(started).catch(() => {});
        }
    } catch {
        // 旧通道/预览页没有 rotate：不影响启动。
    }
    // P1-3：等快照落定再读当前场摘要（启动清史后当前摘要为空，旧场摘要
    // 随快照归档在历史场次里）。
    hydrateBubaoChatDigestAfter(startupRotate);
    let pending: Promise<BubaoChatPersistedState>;
    try {
        pending = persistBridge.load();
    } catch (err) {
        // 绑定不在（预览页、旧 webview）：读不到存档不是错误，内存照旧。
        hydrating = false;
        hydrated = true;
        console.warn('bubao chat state load skipped:', err);
        return;
    }
    void pending
        .catch(() => null)
        .then((state: BubaoChatPersistedState | null) => {
            hydrating = false;
            hydrated = true;
            const arrived = arrivedDuringHydration;
            arrivedDuringHydration = [];
            if (state) {
                const spoken = state.spokenKeys || [];
                spokenReportKeys.length = 0;
                spokenReportKeySet.clear();
                for (const key of spoken) rememberSpokenReportKey(key);
                // 存档行里的汇报键也进名册：键名册滚出 200 条之后，早期汇报
                // 的键只在存档行上 —— 补发的富汇报不该把它原样复活。顺路
                // 记下最大 id 和「存档里有没有东西」。
                let hadRows = false;
                for (const row of [...(state.messages || []), ...(state.archived || [])]) {
                    hadRows = true;
                    if ((row.id || 0) > seq) seq = row.id || 0;
                    const key = (row.report?.key || "").trim();
                    if (key) rememberSpokenReportKey(key);
                }
                if ((state.lastSeq || 0) > seq) seq = state.lastSeq || 0;
                // 启动即清屏：上一次的对话不装回界面，本轮的画像卡到了才
                // 有第一条气泡。用过程序（存档里有东西）连欢迎气泡也不摆；
                // 新装机（存档是空的）按读到的 cleared 走，欢迎气泡照旧
                // —— 那是它的首次开场白，不是历史。
                messages = [];
                archived = [];
                cleared = (hadRows || (state.lastSeq || 0) > 0) ? true : !!state.cleared;
            }
            if (clearedDuringHydration) {
                // 清屏先于装载落定：清屏就是清屏，水合期的消息也不补回。
                arrived.length = 0;
                cleared = true;
            }
            for (const row of arrived) {
                restoreBubaoChatRow(row);
            }
            // 启动清屏本身不写库：旧存档还是后端读画像卡「已接下/跳过」的
            // 来源（loadBubaoChatBriefingSpentState，卡在本轮生成时读它）。
            // 落盘只由本轮自己的内容触发 —— arrived 行的补回走的
            // append/update 路径各自已经挂了防抖落盘；写回时旧存档一起被
            // 换掉，是启动清屏的应有之义。
            notify();
        });
}

/** 变更后防抖落盘。水合没落定不写：那段时间的真相由水合落定时一起写。 */
function persistBubaoChatSoon(): void {
    if (!hydrated) return;
    if (saveTimer != null) return;
    saveTimer = setTimeout(() => {
        saveTimer = null;
        void persistBubaoChatNow();
    }, BUBAO_CHAT_SAVE_DEBOUNCE_MS);
}

async function persistBubaoChatNow(): Promise<void> {
    const snapshot = snapshotBubaoChat();
    // 内容没变就不写：整表重写不便宜，没必要为同一份状态再付一次。
    const fingerprint = JSON.stringify(snapshot);
    if (fingerprint === lastPersistedFingerprint) return;
    try {
        await persistBridge.save(snapshot);
        lastPersistedFingerprint = fingerprint;
    } catch {
        // 存不进去就在内存里活着 —— 这正是它之前一直的行为。
    }
}

/** 当前内存状态的落盘快照。composing 剥掉：那是「改写在途」的临时状态，
 * 重启后没有改写在进行，宿主那句当定稿。
 *
 * 等结果的那一条（thinking）整个不落盘：它还没有话可说，落下来也只是一条
 * 谁都不显示的空气泡（白占一个位置）。 */
function snapshotBubaoChat(): BubaoChatPersistedState {
    const strip = (row: BubaoChatMessage): BubaoChatMessage => {
        if (!row.composing) return row;
        const rest = { ...row };
        delete rest.composing;
        return rest;
    };
    // 在等结果的那一条还没成话：存档里不留它。
    const settled = (row: BubaoChatMessage): boolean => !row.thinking;
    return {
        messages: messages.filter(settled).map(strip),
        archived: archived.filter(settled).map(strip),
        spokenKeys: [...spokenReportKeys],
        cleared,
        lastSeq: seq,
    };
}

export function getBubaoChatMessages(): BubaoChatMessage[] {
    return messages;
}

// —— 按任务分道 ——
//
// 聊天曾经是一条全局流：几十件活挤在一条时间线上，打个岔回来就不知道
// 刚才在跟哪件活说话。文章开篇那个痛点说的就是这个。
//
// 分道只动「显示哪几条」，不动存档、不动贴底、不动清屏：
//   - 线程选择是模块级的（盖子卸载不丢）；
//   - 空线程 = 全部（默认就是全部，别把用户关在自己的门外）；
//   - 归档与历史对话框照旧翻全部 —— 分道是给眼睛的，不是给存档的。

/** 当前线程。空 = 全部。 */
let threadKey = "";

/** 这个键属于哪条线：空键（全局的话）属于全部线程。 */
function rowBelongsToThread(row: BubaoChatMessage, key: string): boolean {
    if (!key) return true;
    return (row.taskKey || "") === key;
}

export function getBubaoChatThread(): string {
    return threadKey;
}

/** 切到某条线。空串 = 看全部。 */
export function setBubaoChatThread(key: string): void {
    const next = (key || "").trim();
    if (next === threadKey) return;
    threadKey = next;
    notify();
}

export function subscribeBubaoChatThread(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** 当前线程下的活窗口。
 *
 * 结果缓存到下一次 notify：useSyncExternalStore 的 getSnapshot 必须在
 * 两次通知之间返回同一个引用，每次重算新数组会让 React 无限重渲染。 */
let threadMessagesCache: BubaoChatMessage[] | null = null;

export function getBubaoThreadMessages(): BubaoChatMessage[] {
    if (!threadKey) return messages;
    if (threadMessagesCache) return threadMessagesCache;
    threadMessagesCache = messages.filter((row) => rowBelongsToThread(row, threadKey));
    return threadMessagesCache;
}

/** 聊天里出现过哪几条线：每条线一个键 + 名字 + 条数。 */
export interface BubaoChatThread {
    key: string;
    name: string;
    count: number;
}

let threadListCache: BubaoChatThread[] | null = null;

export function getBubaoChatThreads(): BubaoChatThread[] {
    if (threadListCache) return threadListCache;
    const out = new Map<string, BubaoChatThread>();
    for (const row of [...archived, ...messages]) {
        const key = (row.taskKey || "").trim();
        if (!key) continue;
        const name = row.report?.name || row.text.slice(0, 24);
        const entry = out.get(key);
        if (entry) {
            entry.count += 1;
            if (!entry.name && row.report?.name) entry.name = row.report.name;
            continue;
        }
        out.set(key, { key, name: name || key, count: 1 });
    }
    threadListCache = [...out.values()];
    return threadListCache;
}

export function getBubaoArchivedMessages(): BubaoChatMessage[] {
    return archived;
}

export function getBubaoArchivedCount(): number {
    return archived.length;
}

/** 输入区历史召回（↑/↓）的数据源：活窗口加归档里的用户原话行（旧→新）。
 *
 * 与聊天同源 —— 本轮内仍在，清屏即清空，重启不带回（启动清屏），不另设
 * 一套历史。空文本行（纯附件发送）不进行走列表；连续相同的文本只留一行，
 * 省一个 ↑ 行程。封顶取最新的 PROMPT_HISTORY_LIMIT 条，与 agent 输入区
 * 同一上限。
 *
 * 结果缓存到下一次 notify：useSyncExternalStore 的 getSnapshot 必须在
 * 两次通知之间返回同一个引用，这里每次重算新数组都会让 React 无限重渲染。 */
export interface BubaoUserPromptRow {
    id: number;
    text: string;
}

let userPromptRowsCache: BubaoUserPromptRow[] | null = null;

export function getBubaoUserPromptRows(): BubaoUserPromptRow[] {
    if (userPromptRowsCache) return userPromptRowsCache;
    const rows: BubaoUserPromptRow[] = [];
    for (const row of [...archived, ...messages]) {
        if (row.role !== "user") continue;
        const text = row.text.trim();
        if (!text) continue;
        const last = rows[rows.length - 1];
        if (last && last.text === text) continue;
        rows.push({ id: row.id, text: row.text });
    }
    userPromptRowsCache = rows.length > PROMPT_HISTORY_LIMIT
        ? rows.slice(rows.length - PROMPT_HISTORY_LIMIT)
        : rows;
    return userPromptRowsCache;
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

/** 活窗口的指纹：内容变了，指纹就变了。
 *
 * 只看气泡条数不够 —— 汇报补发结论、模型改写措辞，都是就地改写同一条
 * 气泡：条数没变，内容却变高了。读者在下面看不到，得有人告诉他一声。 */
export function bubaoChatSignature(rows: BubaoChatMessage[]): string {
    let hash = 0;
    for (const row of rows) {
        const report = row.report;
        const parts = [
            String(row.id),
            String(row.text.length),
            // 等结果的那一条还没有话可说：指示变成答复也算「下面有新东西」。
            row.thinking ? 'thinking' : '',
            String(report?.conclusion?.length ?? 0),
            String(report?.body?.length ?? 0),
            String(report?.attachments?.length ?? 0),
            String(report?.attachmentsTotal ?? 0),
        ];
        for (const part of parts) {
            for (let index = 0; index < part.length; index += 1) {
                hash = (hash * 31 + part.charCodeAt(index)) | 0;
            }
            hash = (hash * 31 + 58) | 0;
        }
        for (let index = 0; index < row.text.length; index += 1) {
            hash = (hash * 31 + row.text.charCodeAt(index)) | 0;
        }
    }
    return rows.length + ":" + hash;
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

/** 把一条已经成形的行放进活窗口（归档补位照旧）。
 *
 * 水合期间落进来的消息带着它自己的 id 补回来：id 不能变 —— 拿着旧 id
 * 找这条气泡的改写（措辞定稿）必须还能找到它。 */
function appendBubaoChatRow(row: BubaoChatMessage): void {
    if (row.id > seq) seq = row.id;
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
    if (hydrating) arrivedDuringHydration.push(row);
    persistBubaoChatSoon();
    notify();
}

/** 两份目录名单是不是同一份。比较时忽略大小写和首尾空白，空名单与没写一样。 */
function bubaoBriefingPathsEqual(left?: string[], right?: string[]): boolean {
    const a = bubaoProfileUnionPaths(left);
    const b = bubaoProfileUnionPaths(right);
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i += 1) {
        if (a[i].toLowerCase() !== b[i].toLowerCase()) return false;
    }
    return true;
}

/** 同一张卡的两份样子对在一起：用过的那一份说了算。
 *
 * 「已经接下 / 先不用了」是用户做过的决定，水合期落进来的那张卡可能还没
 * 记上（事件先到、装载后到），先摆着的那份记得 —— 两边对一次，卡既不会
 * 重复摆，也不会把用过的状态丢掉。
 *
 * 目录名单取并集，自写用过一次就留着：后到的那张卡没带这些字段，不能把
 * 已经记下的抹掉。跳过只在同一张卡的两份之间对。
 *
 * 返回合好的那一份；两边本来就一样时返回 null（没有可写的变化）。
 * 不就地改 target：那张卡是 store 里共享的一份，就地改会把别处一起改了。
 */
function mergeBubaoBriefingSpent(
    target?: BubaoProfileBriefing | null,
    source?: BubaoProfileBriefing | null,
): BubaoProfileBriefing | null {
    if (!target || !source) return null;
    const picked = (source.picked || "").trim();
    const nextPicked = picked && !target.picked ? source.picked : target.picked;
    // 跳过只在同一张卡的两份之间对。项目变了是另一张卡，跳过不跟着走。
    const sameCard = (source.key || "").trim() === (target.key || "").trim();
    const nextSkipped = source.skipped && sameCard ? true : target.skipped;
    const nextPaths = bubaoProfileUnionPaths(target.picked_paths, source.picked_paths);
    const nextFree = !!(target.free_text_used || source.free_text_used);
    if (
        nextPicked === target.picked &&
        nextSkipped === target.skipped &&
        bubaoBriefingPathsEqual(nextPaths, target.picked_paths) &&
        nextFree === !!target.free_text_used
    ) {
        return null;
    }
    const next: BubaoProfileBriefing = { ...target, picked: nextPicked, skipped: nextSkipped };
    if (nextPaths.length > 0) next.picked_paths = nextPaths;
    else delete next.picked_paths;
    if (nextFree) next.free_text_used = true;
    else delete next.free_text_used;
    return next;
}

/**
 * 新来的那张卡，把「用过没有」并进去。
 *
 * 接下过哪一件，标题跟着走；跳过只留在被跳过的那张卡。换文案是同一个键，
 * 跳过还在；项目变了是另一张卡，跳过不跟着走。目录名单和自写跟着同一天
 * 的任何一张卡走：新卡自己没带，也不能把已经记下的抹掉。
 */
function bubaoBriefingWithSpent(
    base: BubaoProfileBriefing,
    ...spentFrom: (BubaoProfileBriefing | null | undefined)[]
): BubaoProfileBriefing {
    let picked = "";
    let skipped = !!base.skipped;
    let freeText = !!base.free_text_used;
    let paths = bubaoProfileUnionPaths(base.picked_paths);
    const baseKey = (base.key || "").trim();
    for (const other of spentFrom) {
        if (!other) continue;
        if (!picked) picked = (other.picked || "").trim();
        if ((other.key || "").trim() === baseKey) {
            skipped = skipped || !!other.skipped;
        }
        freeText = freeText || !!other.free_text_used;
        paths = bubaoProfileUnionPaths(paths, other.picked_paths);
    }
    const next: BubaoProfileBriefing = { ...base };
    if (picked) next.picked = picked;
    else delete next.picked;
    if (skipped) next.skipped = true;
    else delete next.skipped;
    if (paths.length > 0) next.picked_paths = paths;
    else delete next.picked_paths;
    if (freeText) next.free_text_used = true;
    else delete next.free_text_used;
    return next;
}

/**
 * 这张卡是不是更新的那一张。
 *
 * 同一天里可能有两张卡：项目变了 → 画面变了 → 重做了一张。谁新谁说了算 ——
 * 文案版本高的更新；版本一样时，后做的那张更新（生成时间晚）。重复推来的
 * 那几张同一天的老卡就靠它压住，别让旧的那张盖过新的。
 */
function bubaoBriefingIsNewer(incoming: BubaoProfileBriefing, existing: BubaoProfileBriefing): boolean {
    const rankDiff = bubaoProfileTextVersionRank(incoming) - bubaoProfileTextVersionRank(existing);
    if (rankDiff !== 0) return rankDiff > 0;
    const incomingAt = (incoming.generated_at || "").trim();
    const existingAt = (existing.generated_at || "").trim();
    if (incomingAt && existingAt && incomingAt !== existingAt) return incomingAt > existingAt;
    return false;
}

/** 把水合期间落进来的那条消息放回原位：同去重键的气泡就地合并，
 * 没有就按原 id 补一条新的。 */
function restoreBubaoChatRow(row: BubaoChatMessage): void {
    const rowBriefing = row.briefing;
    const briefingKey = (rowBriefing?.key || "").trim();
    if (briefingKey && rowBriefing) {
        // 先到的那条里已经有同一张卡了：再补一条就是同一张卡摆两次。
        const live = messages.find((item) => item.briefing?.key === briefingKey);
        if (live) {
            // 这条是更新的说法：先摆着的那张换成它。
            if (bubaoProfileTextVersionRank(rowBriefing) > bubaoProfileTextVersionRank(live.briefing)) {
                const next = bubaoBriefingWithSpent(rowBriefing, live.briefing);
                updateBubaoChatMessage(live.id, next.greeting || "", { briefing: next });
                return;
            }
            // 但这条可能是用户刚点的：用户做过的决定算数。
            const merged = mergeBubaoBriefingSpent(live.briefing, rowBriefing);
            if (merged) {
                updateBubaoChatMessage(live.id, "", { briefing: merged });
            }
            return;
        }
        const archivedRow = archived.find((item) => item.briefing?.key === briefingKey);
        if (archivedRow) {
            if (bubaoProfileTextVersionRank(rowBriefing) > bubaoProfileTextVersionRank(archivedRow.briefing)) {
                const next = bubaoBriefingWithSpent(rowBriefing, archivedRow.briefing);
                updateBubaoChatMessage(archivedRow.id, next.greeting || "", { briefing: next });
                return;
            }
            const merged = mergeBubaoBriefingSpent(archivedRow.briefing, rowBriefing);
            if (merged) {
                updateBubaoChatMessage(archivedRow.id, "", { briefing: merged });
            }
            return;
        }
        // 同一天的另一张卡（项目变了 → 画面变了 → 重做了一张）：并进已经摆着
        // 的那张，不摆第二张 —— 一天只留一张画像卡。
        const day = bubaoProfileBriefingDay(rowBriefing);
        if (day) {
            const liveDay = messages.find((item) => item.briefing && bubaoProfileBriefingDay(item.briefing) === day);
            const liveDayBriefing = liveDay?.briefing;
            if (liveDay && liveDayBriefing) {
                if (bubaoBriefingIsNewer(rowBriefing, liveDayBriefing)) {
                    const next = bubaoBriefingWithSpent(rowBriefing, liveDayBriefing);
                    updateBubaoChatMessage(liveDay.id, next.greeting || "", { briefing: next });
                    return;
                }
                const merged = mergeBubaoBriefingSpent(liveDayBriefing, rowBriefing);
                if (merged) {
                    updateBubaoChatMessage(liveDay.id, "", { briefing: merged });
                }
                return;
            }
            const archivedDay = archived.find((item) => item.briefing && bubaoProfileBriefingDay(item.briefing) === day);
            const archivedDayBriefing = archivedDay?.briefing;
            if (archivedDay && archivedDayBriefing) {
                if (bubaoBriefingIsNewer(rowBriefing, archivedDayBriefing)) {
                    const next = bubaoBriefingWithSpent(rowBriefing, archivedDayBriefing);
                    updateBubaoChatMessage(archivedDay.id, next.greeting || "", { briefing: next });
                    return;
                }
                const merged = mergeBubaoBriefingSpent(archivedDayBriefing, rowBriefing);
                if (merged) {
                    updateBubaoChatMessage(archivedDay.id, "", { briefing: merged });
                }
                return;
            }
        }
    }
    const key = (row.report?.key || "").trim();
    if (key) {
        const live = messages.find((item) => item.report?.key === key);
        if (live) {
            updateBubaoChatMessage(live.id, row.text, { report: row.report });
            return;
        }
        const archivedRow = archived.find((item) => item.report?.key === key);
        if (archivedRow) {
            updateBubaoChatMessage(archivedRow.id, row.text, { report: row.report });
            return;
        }
    }
    appendBubaoChatRow(row);
}

export function appendBubaoChatMessage(
    role: BubaoChatMessage["role"],
    text: string,
    report?: BubaoChatReport,
    options?: { composing?: boolean; thinking?: boolean; taskKey?: string },
): number {
    seq += 1;
    const row: BubaoChatMessage = { role, text, id: seq };
    if (report) row.report = report;
    if (options?.composing) row.composing = true;
    // 在等结果：屏幕上只放工作指示，这句话等真答复到了再换上去。
    if (options?.thinking) row.thinking = true;
    // 汇报气泡自带路径：它属于哪件活不用另说一遍。
    const key = options?.taskKey ?? (report ? bubaoTaskKeyForPath(report.projectPath) : "");
    if (key) row.taskKey = key;
    appendBubaoChatRow(row);
    return row.id;
}

/**
 * 把布宝那张画像卡落成一个气泡。
 *
 * 同一张卡只占一个气泡：一天里重复推来的那张卡不是新闻，用户要点的是
 * 第一次那张。已经摆过的返回 -1（和「清屏后不复活」的汇报一个口径）。
 */
export function appendBubaoBriefingMessage(briefing: BubaoProfileBriefing): number {
    const key = (briefing?.key || "").trim();
    if (!key) return -1;
    const live = messages.find((row) => row.briefing?.key === key);
    if (live) {
        // 文案换过了：这张卡原地换成新说法。用户看的还是同一张卡，只是话
        // 说得更像人话 —— 再摆一张新的，聊天里就会堆着两张画像卡。
        if (bubaoProfileTextVersionRank(briefing) > bubaoProfileTextVersionRank(live.briefing)) {
            const next = bubaoBriefingWithSpent(briefing, live.briefing);
            updateBubaoChatMessage(live.id, next.greeting || "", { briefing: next });
            return live.id;
        }
        // 同一张卡又来了：不新摆一张，只把「用过没有」对进去。
        const merged = mergeBubaoBriefingSpent(live.briefing, briefing);
        if (merged) {
            updateBubaoChatMessage(live.id, "", { briefing: merged });
        }
        return -1;
    }
    const archivedRow = archived.find((row) => row.briefing?.key === key);
    if (archivedRow) {
        if (bubaoProfileTextVersionRank(briefing) > bubaoProfileTextVersionRank(archivedRow.briefing)) {
            const next = bubaoBriefingWithSpent(briefing, archivedRow.briefing);
            updateBubaoChatMessage(archivedRow.id, next.greeting || "", { briefing: next });
            return archivedRow.id;
        }
        const merged = mergeBubaoBriefingSpent(archivedRow.briefing, briefing);
        if (merged) {
            updateBubaoChatMessage(archivedRow.id, "", { briefing: merged });
        }
        return -1;
    }
    // 同一天的另一张卡：项目变了 → 画面也变了 → 重做了一张。原地换掉它 ——
    // 一天只留一张画像卡，聊天里不堆卡。
    const day = bubaoProfileBriefingDay(briefing);
    if (day) {
        const sameDay = messages.find((row) => row.briefing && bubaoProfileBriefingDay(row.briefing) === day);
        const sameDayBriefing = sameDay?.briefing;
        if (sameDay && sameDayBriefing) {
            // 新到的这张是刚送来的：摆着的那张不比它新，就换掉它。
            if (!bubaoBriefingIsNewer(sameDayBriefing, briefing)) {
                const next = bubaoBriefingWithSpent(briefing, sameDayBriefing);
                updateBubaoChatMessage(sameDay.id, next.greeting || "", { briefing: next });
                return sameDay.id;
            }
            const merged = mergeBubaoBriefingSpent(sameDayBriefing, briefing);
            if (merged) {
                updateBubaoChatMessage(sameDay.id, "", { briefing: merged });
            }
            return sameDay.id;
        }
        const sameDayArchived = archived.find((row) => row.briefing && bubaoProfileBriefingDay(row.briefing) === day);
        const sameDayArchivedBriefing = sameDayArchived?.briefing;
        if (sameDayArchived && sameDayArchivedBriefing) {
            if (!bubaoBriefingIsNewer(sameDayArchivedBriefing, briefing)) {
                const next = bubaoBriefingWithSpent(briefing, sameDayArchivedBriefing);
                updateBubaoChatMessage(sameDayArchived.id, next.greeting || "", { briefing: next });
                return sameDayArchived.id;
            }
            const merged = mergeBubaoBriefingSpent(sameDayArchivedBriefing, briefing);
            if (merged) {
                updateBubaoChatMessage(sameDayArchived.id, "", { briefing: merged });
            }
            return sameDayArchived.id;
        }
    }
    seq += 1;
    const row: BubaoChatMessage = {
        role: "assistant",
        text: briefing.greeting || "",
        id: seq,
        briefing,
    };
    appendBubaoChatRow(row);
    return row.id;
}

/** 画像卡内切换了场景：同一张卡（同一个 key）原地换 suggestions，
 * 已接下的状态、目录名单、跳过与自写都不动；不产生第二张卡。 */
export function applyBubaoBriefingClass(id: number, briefing: BubaoProfileBriefing): boolean {
    const row = messages.find((item) => item.id === id) || archived.find((item) => item.id === id);
    if (!row?.briefing) return false;
    const base = row.briefing;
    const next: BubaoProfileBriefing = {
        ...briefing,
        key: base.key || briefing.key,
        picked: base.picked || briefing.picked,
        picked_paths: bubaoProfileUnionPaths(base.picked_paths, briefing.picked_paths),
        skipped: base.skipped || briefing.skipped,
        free_text_used: base.free_text_used || briefing.free_text_used,
        picked_legacy: base.picked_legacy || briefing.picked_legacy,
    };
    if (!next.picked) delete next.picked;
    if (!next.picked_paths || next.picked_paths.length === 0) delete next.picked_paths;
    if (!next.skipped) delete next.skipped;
    if (!next.free_text_used) delete next.free_text_used;
    if (!next.picked_legacy) delete next.picked_legacy;
    return updateBubaoChatMessage(id, next.greeting || "", { briefing: next });
}

/** 用户接下了卡上的一件事（或者跳过了、或者用了自写）：就地改写这张卡。
 *
 * 编号记下那个目录，和已经记下的目录取并集。自写是另外一次，记下它不把
 * 编号名单清掉。只有标题、没有目录、也没标自写，才是旧的整张卡。
 * 改写落在存档里，重启之后这张卡还记着接下过哪些目录。 */
export function markBubaoBriefingUsed(id: number, patch: BubaoProfileUseMark): boolean {
    const row = messages.find((item) => item.id === id) || archived.find((item) => item.id === id);
    if (!row?.briefing) return false;
    const briefing: BubaoProfileBriefing = { ...row.briefing };
    if (patch.picked !== undefined) briefing.picked = patch.picked;
    if (patch.skipped !== undefined) briefing.skipped = patch.skipped;
    const added = bubaoProfileUnionPaths(patch.picked_paths);
    if (added.length > 0) {
        briefing.picked_paths = bubaoProfileUnionPaths(briefing.picked_paths, added);
    }
    if (patch.free_text_used) briefing.free_text_used = true;
    return updateBubaoChatMessage(id, "", { briefing });
}

/** 一件活的键：本地用规范化后的路径，云端用实例 + 任务键。 */
export function bubaoTaskKeyForPath(projectPath: string): string {
    const path = (projectPath || "").trim();
    if (!path) return "";
    return path.replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

/** 就地改一条消息的措辞：模型回话后，宿主那句被换成模型那句。
 * 空文案表示只改状态不改字。找不到（已清屏或已归档）时返回 false。 */
export function updateBubaoChatMessage(
    id: number,
    text: string,
    options?: { composing?: boolean; thinking?: boolean; report?: BubaoChatReport; taskKey?: string; briefing?: BubaoProfileBriefing },
): boolean {
    const patch = (row: BubaoChatMessage): BubaoChatMessage => {
        const next = { ...row };
        if (text) next.text = text;
        if (options && "composing" in options) {
            if (options.composing) next.composing = true;
            else delete next.composing;
        }
        // 等到结果了：工作指示收掉，这一行开始说话。
        if (options && "thinking" in options) {
            if (options.thinking) next.thinking = true;
            else delete next.thinking;
        }
        if (options?.report) next.report = options.report;
        if (options?.briefing) next.briefing = options.briefing;
        // 这条消息归哪件活：任务建好之后才补上，所以是就地改写。
        if (options && "taskKey" in options) {
            const key = (options.taskKey || "").trim();
            if (key) next.taskKey = key;
            else delete next.taskKey;
        }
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
    if (hydrating) {
        // 水合期间的改写也要跟上快照：补回的是改写后的样子，不是旧的。
        arrivedDuringHydration = arrivedDuringHydration.map((item) => (
            item.id === id ? patch(item) : item
        ));
    }
    persistBubaoChatSoon();
    notify();
    return true;
}

/** 移除一条消息气泡（例如：上一轮尚在思考中的候选闲聊被用户补充说明抢占合并时，
 * 清掉它留下的空 thinking 占位气泡，避免出现卡住的转圈或重复回复）。 */
export function removeBubaoChatMessage(id: number): boolean {
    const inMessages = messages.some((row) => row.id === id);
    const inArchived = archived.some((row) => row.id === id);
    if (!inMessages && !inArchived) return false;
    if (inMessages) messages = messages.filter((row) => row.id !== id);
    if (inArchived) archived = archived.filter((row) => row.id !== id);
    if (hydrating) {
        arrivedDuringHydration = arrivedDuringHydration.filter((item) => item.id !== id);
    }
    persistBubaoChatSoon();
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
    if (hydrating) clearedDuringHydration = true;
    persistBubaoChatSoon();
    notify();
}

/** 测试专用：启动水合落定了没有。空存档的启动清屏什么都不改，测试
 * 等不到别的信号，只能等这个。 */
export function bubaoChatHydrationSettledForTests(): boolean {
    return hydrated && !hydrating;
}

/** 列出历史场次（新的在前）。读不到就当没有历史：不打扰用户。 */
export async function listBubaoChatSessions(): Promise<BubaoChatSessionMeta[]> {
    try {
        const rows = await persistBridge.listSessions?.();
        return Array.isArray(rows) ? rows : [];
    } catch {
        return [];
    }
}

/** 读一场历史场次的全文（只读）。 */
export async function loadBubaoChatSession(sessionId: string): Promise<BubaoChatSessionView | null> {
    const id = (sessionId || "").trim();
    if (!id) return null;
    try {
        const view = await persistBridge.loadSession?.(id);
        return view || null;
    } catch {
        return null;
    }
}

/** 删掉一场历史场次的存档。 */
export async function deleteBubaoChatSession(sessionId: string): Promise<boolean> {
    const id = (sessionId || "").trim();
    if (!id) return false;
    try {
        await persistBridge.deleteSession?.(id);
        return true;
    } catch {
        return false;
    }
}

/** 把当前场快照进历史表（"startup" | "new"）。返回 session_id，空表示没归档。 */
export async function snapshotBubaoChatSession(reason: "startup" | "new"): Promise<string> {
    try {
        const result = await persistBridge.rotate?.(reason);
        return String(result?.session_id || "").trim();
    } catch {
        return "";
    }
}

/** 显式「新开一场」：先把当前场快照进历史表，再清当前对话并落新存档。
 *
 * 界面清空是同步的（按钮点下就对），后端的快照读的是清屏落盘之前库里
 * 的当前场 —— 所以先取消防抖落盘，等 rotate 回来再写这份空状态。
 * 任务板、任务记录、资料与磁盘文件都不动。 */
export function newBubaoChatSession(): Promise<void> {
    if (messages.length === 0 && archived.length === 0 && cleared) {
        clearBubaoChatDigestForNewSession();
        return Promise.resolve();
    }
    if (saveTimer != null) {
        clearTimeout(saveTimer);
        saveTimer = null;
    }
    const hadContent = messages.length > 0 || archived.length > 0;
    messages = [];
    archived = [];
    cleared = true;
    // 新开一场：本地摘要缓存清空；后端在 rotate("new") 的同一临界区里把
    // 当前摘要归档进旧场并清掉当前场摘要。
    clearBubaoChatDigestForNewSession();
    if (hydrating) clearedDuringHydration = true;
    notify();
    return (async () => {
        if (hadContent) {
            await snapshotBubaoChatSession("new");
        }
        if (hydrated) {
            try {
                await persistBubaoChatNow();
            } catch {
                // 清屏已经生效，落盘失败下次有内容再写。
            }
        }
    })();
}

/** 「接着这场聊」：把历史场次复制为当前场次（新 id 从当前 lastSeq 续增）。
 *
 * 旧场不可变；不复制旧画像卡（避免同一张卡再次被消费）；该场汇报去重
 * 键导入 spoken 名册，已清屏的旧汇报不会重新计为未读或再次播报。 */
export function resumeBubaoChatSession(session: BubaoChatSessionView | null | undefined): boolean {
    if (!session) return false;
    const source = Array.isArray(session.messages) ? session.messages : [];
    const rows = source.filter((row) => {
        if (!row || (row.role !== "user" && row.role !== "assistant")) return false;
        if (row.briefing) return false;
        return (row.text || "").trim() !== "" || !!row.report;
    });
    if (rows.length === 0) return false;
    for (const key of session.spoken_keys || []) {
        if (typeof key === "string" && key) rememberSpokenReportKey(key);
    }
    let nextSeq = Math.max(seq, 0);
    const copied: BubaoChatMessage[] = rows.map((row) => {
        nextSeq += 1;
        const item: BubaoChatMessage = { role: row.role, text: row.text || "", id: nextSeq };
        if (row.report) {
            item.report = JSON.parse(JSON.stringify(row.report));
            const key = (item.report?.key || "").trim();
            if (key) rememberSpokenReportKey(key);
        }
        if (row.taskKey) item.taskKey = row.taskKey;
        return item;
    });
    seq = nextSeq;
    if (copied.length > BUBAO_CHAT_HOT_MESSAGES) {
        const cut = copied.length - BUBAO_CHAT_HOT_MESSAGES;
        archived = copied.slice(0, cut).slice(-BUBAO_CHAT_ARCHIVED_CAP);
        messages = copied.slice(cut);
    } else {
        messages = copied;
        archived = [];
    }
    cleared = false;
    lastPersistedFingerprint = "";
    // 「接着聊」：由后端绑定把旧场摘要复制为当前场的初始摘要（不能前端读
    // 摘要再写）。复制结果回来后替换当前摘要缓存。
    if (session.session_id) {
        void carryBubaoChatDigestForSession(session.session_id);
    }
    persistBubaoChatSoon();
    notify();
    return true;
}

export function resetBubaoChatForTests(): void {
    messages = [];
    archived = [];
    cleared = false;
    seq = 0;
    threadKey = "";
    spokenReportKeys.length = 0;
    spokenReportKeySet.clear();
    hydrated = false;
    hydrating = false;
    arrivedDuringHydration = [];
    clearedDuringHydration = false;
    // 存取通道也是模块级状态：连它一起复位，某个用例注入了假通道而忘了
    // 还，不至于让后面的用例读到别人的存档。
    persistBridge = defaultBubaoChatPersistBridge();
    // 摘要通道同样复位并先停用：等用例注入带摘要方法的假通道再启用，
    // 避免没装实现的用例触发摘要调用。
    resetBubaoChatDigestForTests();
    if (saveTimer != null) {
        clearTimeout(saveTimer);
        saveTimer = null;
    }
    lastPersistedFingerprint = "";
    notify();
}
