// 布宝工作台的逐轮长对话摘要（P1-3）前端 store。
//
// 摘要的写者只有宿主（BubaoChatDigestUpdate / BubaoChatDigestResume）；这里
// 只负责：
//   - 每轮回复收口（用户消息 + 助手答复/汇报气泡定稿）后防抖触发一次增量更新；
//   - 同一会话单飞；在飞期间又完成新一轮就标 dirty，等本次返回后用最新 rev
//     再跑一次（合并由后端完成，前端只送 to_id 之后的新增片段）；
//   - 返回的 rev 过期 / to_id 落后于已处理范围就丢弃，不覆盖已采用的新摘要；
//   - 失败保留上一版，下一次触发从上一版 to_id 重试；
//   - 给「查看历史消息」展示当前摘要、给协调者提示词提供摘要 + 最近原文。
//
// 摘要只承担会话记忆，不是事实源：任务进度/清单/件数仍由宿主现查。

export interface BubaoChatDigestSections {
    decisions: string[];
    preferences: string[];
    open_questions: string[];
    files: string[];
    task_names: string[];
}

export interface BubaoChatDigest {
    session_id: string;
    from_id: number;
    to_id: number;
    rev: number;
    sections: BubaoChatDigestSections;
    prompt_version?: string;
    updated_at?: string;
}

export interface BubaoChatDigestReport {
    reason?: string;
    key?: string;
    name?: string;
    text?: string;
    conclusion?: string;
    body?: string;
    attachments?: Array<{ name?: string; path?: string; remote?: boolean }>;
}

export interface BubaoChatDigestMessage {
    id: number;
    role: "user" | "assistant";
    text: string;
    report?: BubaoChatDigestReport;
    taskKey?: string;
    briefing?: unknown;
    composing?: boolean;
    thinking?: boolean;
}

export interface BubaoChatDigestMessageInput {
    id: number;
    role: string;
    text: string;
    report?: BubaoChatDigestReport;
    taskKey?: string;
}

export interface BubaoChatDigestUpdatePayload {
    sessionId: string;
    expectedRev: number;
    messages: BubaoChatDigestMessageInput[];
}

export interface BubaoChatDigestBridge {
    get(sessionId: string): Promise<BubaoChatDigest | null | undefined>;
    update(req: BubaoChatDigestUpdatePayload): Promise<BubaoChatDigest | null | undefined>;
    resume(sourceSessionId: string): Promise<BubaoChatDigest | null | undefined>;
}

/** 当前活跃场次的摘要行键（与后端 bubaoChatDigestCurrentSessionID 一致）。 */
export const BUBAO_CHAT_DIGEST_CURRENT_SESSION = "current";
/** 同一轮连续气泡的防抖窗口：合并成一次增量更新。 */
export const BUBAO_CHAT_DIGEST_DEBOUNCE_MS = 1200;
/** 单次 drain 最多连续处理的轮数：防病态循环。 */
const BUBAO_CHAT_DIGEST_MAX_DRAIN = 6;

type Listener = () => void;

let bridge: BubaoChatDigestBridge | null = null;
let currentDigest: BubaoChatDigest | null = null;
let currentFingerprint = "";
let rowSource: (() => BubaoChatDigestMessage[]) | null = null;
let debounceTimer: ReturnType<typeof setTimeout> | null = null;
let debounceMs = BUBAO_CHAT_DIGEST_DEBOUNCE_MS;
let inFlight = false;
let inFlightGeneration = 0;
let dirty = false;
let hydrated = false;
let hydrateGate: Promise<void> | null = null;
let generation = 0;
const listeners = new Set<Listener>();

function notifyDigest(): void {
    listeners.forEach((listener) => listener());
}

function emptySections(): BubaoChatDigestSections {
    return { decisions: [], preferences: [], open_questions: [], files: [], task_names: [] };
}

function emptyDigest(): BubaoChatDigest {
    return {
        session_id: BUBAO_CHAT_DIGEST_CURRENT_SESSION,
        from_id: 0,
        to_id: 0,
        rev: 0,
        sections: emptySections(),
    };
}

function stringList(value: unknown): string[] {
    if (!Array.isArray(value)) return [];
    return value
        .map((item) => (typeof item === "string" ? item.trim() : ""))
        .filter((item) => item !== "");
}

function normalizeDigest(raw: unknown): BubaoChatDigest | null {
    if (!raw || typeof raw !== "object") return null;
    const data = raw as Partial<BubaoChatDigest> & { sections?: Partial<BubaoChatDigestSections> };
    const sections: Partial<BubaoChatDigestSections> = data.sections && typeof data.sections === "object" ? data.sections : {};
    const rev = Number(data.rev);
    const fromId = Number(data.from_id);
    const toId = Number(data.to_id);
    return {
        session_id: typeof data.session_id === "string" && data.session_id.trim()
            ? data.session_id.trim()
            : BUBAO_CHAT_DIGEST_CURRENT_SESSION,
        from_id: Number.isFinite(fromId) && fromId > 0 ? fromId : 0,
        to_id: Number.isFinite(toId) && toId > 0 ? toId : 0,
        rev: Number.isFinite(rev) && rev > 0 ? Math.floor(rev) : 0,
        sections: {
            decisions: stringList(sections.decisions),
            preferences: stringList(sections.preferences),
            open_questions: stringList(sections.open_questions),
            files: stringList(sections.files),
            task_names: stringList(sections.task_names),
        },
        prompt_version: typeof data.prompt_version === "string" ? data.prompt_version : undefined,
        updated_at: typeof data.updated_at === "string" ? data.updated_at : undefined,
    };
}

export function bubaoChatDigestHasContent(digest: BubaoChatDigest | null | undefined): boolean {
    if (!digest) return false;
    const sections = digest.sections;
    if (!sections) return false;
    return sections.decisions.length > 0
        || sections.preferences.length > 0
        || sections.open_questions.length > 0
        || sections.files.length > 0
        || sections.task_names.length > 0;
}

function digestFingerprint(digest: BubaoChatDigest | null): string {
    if (!digest) return "";
    return JSON.stringify([
        digest.session_id,
        digest.rev,
        digest.from_id,
        digest.to_id,
        digest.sections.decisions,
        digest.sections.preferences,
        digest.sections.open_questions,
        digest.sections.files,
        digest.sections.task_names,
    ]);
}

function digestStamp(): string {
    return currentDigest ? `${currentDigest.rev}|${currentDigest.to_id}` : "0|0";
}

function setDigest(next: BubaoChatDigest | null): boolean {
    const fingerprint = digestFingerprint(next);
    if (fingerprint === currentFingerprint) return false;
    currentDigest = next;
    currentFingerprint = fingerprint;
    notifyDigest();
    return true;
}

/** 由 bubaoChat.ts 注入/撤销摘要通道；旧假通道没有摘要方法时传 null（禁用）。 */
export function configureBubaoChatDigestBridge(next: BubaoChatDigestBridge | null): void {
    bridge = next;
}

function isFinalizedMessage(row: BubaoChatDigestMessage): boolean {
    if (!row || (row.role !== "user" && row.role !== "assistant")) return false;
    if (row.briefing) return false;
    if (row.thinking || row.composing) return false;
    const hasText = typeof row.text === "string" && row.text.trim() !== "";
    return hasText || !!row.report;
}

function pendingDigestMessages(rows: readonly BubaoChatDigestMessage[], toId: number): BubaoChatDigestMessage[] {
    const byId = new Map<number, BubaoChatDigestMessage>();
    for (const row of rows) {
        if (!isFinalizedMessage(row)) continue;
        const id = Number(row.id);
        if (!Number.isFinite(id) || id <= 0 || id <= toId) continue;
        byId.set(id, row);
    }
    return [...byId.values()].sort((a, b) => a.id - b.id);
}

function toDigestInput(row: BubaoChatDigestMessage): BubaoChatDigestMessageInput {
    const item: BubaoChatDigestMessageInput = {
        id: row.id,
        role: row.role,
        text: row.text || "",
    };
    if (row.report) item.report = row.report;
    if (row.taskKey) item.taskKey = row.taskKey;
    return item;
}

function pendingDigestTurnReady(rows: readonly BubaoChatDigestMessage[], toId: number): boolean {
    const pending = pendingDigestMessages(rows, toId);
    if (pending.length === 0) return false;
    // 一轮的收口：最后一条定稿的是助手答复或汇报气泡；只有用户消息说明还在等回复。
    return pending[pending.length - 1]?.role === "assistant";
}

function clearDebounceTimer(): void {
    if (debounceTimer != null) {
        clearTimeout(debounceTimer);
        debounceTimer = null;
    }
}

function scheduleDigestTimer(delayOverride?: number): void {
    if (!bridge) return;
    clearDebounceTimer();
    const gen = generation;
    const delay = delayOverride ?? debounceMs;
    debounceTimer = setTimeout(() => {
        if (gen !== generation) return;
        debounceTimer = null;
        void runDigestDrain();
    }, Math.max(0, delay));
}

/**
 * 由 bubaoChat.ts 的 notify() 调用：看一眼有没有新的定稿消息。
 * 只有「新增片段末尾是助手答复/汇报」才排一次防抖更新；thinking 空气泡、
 * 画像卡、纯系统事件都不算。
 */
export function noteBubaoChatDigestStoreChanged(getRows: () => BubaoChatDigestMessage[]): void {
    rowSource = getRows;
    if (!bridge) return;
    const rows = getRows();
    if (!pendingDigestTurnReady(rows, currentDigest?.to_id || 0)) return;
    if (inFlight) {
        dirty = true;
        return;
    }
    scheduleDigestTimer();
}

async function hydrateDigestNow(): Promise<void> {
    if (!bridge) {
        hydrated = true;
        return;
    }
    const gen = generation;
    try {
        const result = await bridge.get(BUBAO_CHAT_DIGEST_CURRENT_SESSION);
        if (gen !== generation) return;
        const next = normalizeDigest(result);
        if (next && (next.rev > 0 || bubaoChatDigestHasContent(next))) {
            const cur = currentDigest;
            const curRev = cur?.rev || 0;
            const curTo = cur?.to_id || 0;
            if (!cur || next.rev > curRev || (next.rev === curRev && next.to_id >= curTo)) {
                setDigest(next);
            }
        }
    } catch {
        // 读不到摘要不是错误：当前场次从空摘要开始，下一次更新会从 rev 0 起。
    }
    if (gen === generation) hydrated = true;
}

async function ensureDigestHydrated(): Promise<void> {
    if (hydrated) return;
    if (hydrateGate) {
        await hydrateGate;
        return;
    }
    await hydrateDigestNow();
}

/**
 * 启动水合：等 start-up 快照（rotate）把上一场摘要归档并清空当前摘要之后，
 * 再读当前场的摘要（启动清史后为空）。rotate 不存在/失败也照旧读一次。
 */
export function hydrateBubaoChatDigestAfter(rotate: Promise<unknown> | null | undefined): void {
    const gen = generation;
    hydrated = false;
    hydrateGate = Promise.resolve(rotate)
        .catch(() => {})
        .then(() => {
            if (gen !== generation) return;
            return hydrateDigestNow();
        })
        .finally(() => {
            if (gen === generation) hydrateGate = null;
        });
}

/** 应用一次更新结果；过期 rev / 落后 to_id 一律丢弃，不覆盖当前摘要。 */
function applyDigestResult(result: unknown): boolean {
    const next = normalizeDigest(result);
    if (!next) return false;
    const cur = currentDigest;
    const curRev = cur?.rev || 0;
    const curTo = cur?.to_id || 0;
    const hasContent = bubaoChatDigestHasContent(next);
    if (next.rev === 0 && next.to_id === 0 && !hasContent) return false;
    if (next.rev < curRev) return false;
    if (next.rev === curRev && next.to_id < curTo) return false;
    if (next.rev > curRev && next.to_id < curTo) return false;
    if (next.rev === curRev && !hasContent && cur && bubaoChatDigestHasContent(cur)) return false;
    const before = currentFingerprint;
    setDigest(next);
    return currentFingerprint !== before;
}

/** 单飞更新一次；返回本次是否推进了当前摘要。 */
async function digestUpdateOnce(): Promise<boolean> {
    if (!bridge) return false;
    if (inFlight) {
        dirty = true;
        return false;
    }
    await ensureDigestHydrated();
    if (!bridge) return false;
    const gen = generation;
    const rows = rowSource ? rowSource() : [];
    const toId = currentDigest?.to_id || 0;
    const pending = pendingDigestMessages(rows, toId);
    if (pending.length === 0) return false;
    if (pending[pending.length - 1]?.role !== "assistant") return false;
    const activeBridge = bridge;
    inFlight = true;
    inFlightGeneration = gen;
    dirty = false;
    const beforeStamp = digestStamp();
    const beforeFingerprint = currentFingerprint;
    const expectedRev = currentDigest?.rev || 0;
    try {
        const result = await activeBridge.update({
            sessionId: BUBAO_CHAT_DIGEST_CURRENT_SESSION,
            expectedRev,
            messages: pending.map(toDigestInput),
        });
        if (gen !== generation) return false;
        applyDigestResult(result);
    } catch {
        // 失败保留上一版摘要；下一轮从上一版 to_id 重试。
        return false;
    } finally {
        if (inFlightGeneration === gen) inFlight = false;
    }
    return digestStamp() !== beforeStamp || currentFingerprint !== beforeFingerprint;
}

/** 连续处理在飞期间又完成的轮次（最多 BUBAO_CHAT_DIGEST_MAX_DRAIN 轮）。 */
async function runDigestDrain(): Promise<boolean> {
    let progressed = false;
    for (let i = 0; i < BUBAO_CHAT_DIGEST_MAX_DRAIN; i++) {
        const gen = generation;
        const changed = await digestUpdateOnce();
        if (changed) progressed = true;
        if (gen !== generation) break;
        const rows = rowSource ? rowSource() : [];
        if (!pendingDigestTurnReady(rows, currentDigest?.to_id || 0)) break;
        if (!changed) break;
    }
    const gen = generation;
    if (!bridge || gen !== generation) return progressed;
    const hadDirty = dirty;
    dirty = false;
    const rows = rowSource ? rowSource() : [];
    if ((progressed || hadDirty) && pendingDigestTurnReady(rows, currentDigest?.to_id || 0)) {
        scheduleDigestTimer();
    }
    return progressed;
}

/** 测试用：立刻把待处理的新增片段提交掉（跳过防抖等待）。 */
export async function flushBubaoChatDigestNow(): Promise<void> {
    if (!bridge) return;
    clearDebounceTimer();
    await ensureDigestHydrated();
    if (!bridge) return;
    for (let i = 0; i < BUBAO_CHAT_DIGEST_MAX_DRAIN; i++) {
        const gen = generation;
        const changed = await digestUpdateOnce();
        if (gen !== generation) return;
        if (!changed) break;
        const rows = rowSource ? rowSource() : [];
        if (!pendingDigestTurnReady(rows, currentDigest?.to_id || 0)) break;
    }
    clearDebounceTimer();
}

/**
 * 「接着聊」：后端绑定把旧场摘要复制为当前场的初始摘要；这里把结果同步进 store，
 * 并作废任何在飞的旧更新（它们属于切换前的场次）。
 */
export async function carryBubaoChatDigestForSession(sourceSessionId: string): Promise<BubaoChatDigest | null> {
    const id = (sourceSessionId || "").trim();
    if (!bridge || !id) return currentDigest;
    const activeBridge = bridge;
    generation += 1;
    clearDebounceTimer();
    inFlight = false;
    dirty = false;
    hydrated = false;
    hydrateGate = null;
    const gen = generation;
    try {
        const result = await activeBridge.resume(id);
        if (gen !== generation) return currentDigest;
        const next = normalizeDigest(result);
        setDigest(next && (next.rev > 0 || bubaoChatDigestHasContent(next)) ? next : null);
    } catch {
        // 复制失败：当前场摘要保持原样，下一次更新按当前 rev 继续。
    } finally {
        if (gen === generation) hydrated = true;
    }
    return currentDigest;
}

/**
 * 「新开一场」：后端在 rotate("new") 的同一临界区里清掉当前场摘要；这里同步
 * 清掉本地缓存并作废在飞结果。旧场摘要随快照保留在历史场次里。
 */
export function clearBubaoChatDigestForNewSession(): void {
    generation += 1;
    clearDebounceTimer();
    inFlight = false;
    dirty = false;
    hydrated = false;
    hydrateGate = null;
    setDigest(null);
}

export function getBubaoChatDigest(): BubaoChatDigest | null {
    return currentDigest;
}

export function subscribeBubaoChatDigest(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

/** 协调者提示词里要带的摘要：没有内容时不传。 */
export function bubaoChatDigestForPrompt(): BubaoChatDigest | undefined {
    if (!currentDigest || !bubaoChatDigestHasContent(currentDigest)) return undefined;
    return currentDigest;
}

/** 测试用：缩短防抖窗口（传 null 恢复默认）。 */
export function setBubaoChatDigestDebounceForTests(ms: number | null): void {
    debounceMs = ms == null ? BUBAO_CHAT_DIGEST_DEBOUNCE_MS : Math.max(0, Math.floor(ms));
}

export function resetBubaoChatDigestForTests(): void {
    generation += 1;
    clearDebounceTimer();
    bridge = null;
    currentDigest = null;
    currentFingerprint = "";
    rowSource = null;
    debounceMs = BUBAO_CHAT_DIGEST_DEBOUNCE_MS;
    inFlight = false;
    inFlightGeneration = 0;
    dirty = false;
    hydrated = false;
    hydrateGate = null;
    notifyDigest();
}

/** 仅供测试/调试：空摘要形状。 */
export function emptyBubaoChatDigestForTests(): BubaoChatDigest {
    return emptyDigest();
}
