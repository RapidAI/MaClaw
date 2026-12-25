// 布宝工作台输入框的 @ 任务选择器纯逻辑：
//   - 合并 catalog 与工作台任务列表，按「进行中 → 排队/暂停/待处理 → 最近活动」排序；
//   - 从光标位置解析当前活跃的 @ 查询（避免误触邮箱等正文中的 @）；
//   - 按输入文字实时过滤匹配任务（支持名称、项目目录、状态、去空格模糊匹配）；
//   - 插入选中项并维护已选任务与精确 projectPath 的绑定关系；
//   - 发送时核对最终文本里的 @ 引用（支持多 @，并区分「仅查状态」与「附带操作指令」）。

import type { BubaoCatalogTask } from "./bubaoBoard";
import type { StewardTask } from "./bubaoSteward";
import { bubaoCatalogStatus } from "./bubaoTaskCensus";
import { normalizeTaskPathKey } from "./bubaoTaskActions";

export interface BubaoMentionCandidate {
    id: string;
    name: string;
    projectPath: string;
    status: string;
    workingDir: string;
    projectLabel: string;
    recency: number;
}

export interface BubaoMentionSelection {
    token: string;
    name: string;
    projectPath: string;
    status: string;
    workingDir: string;
}

export interface BubaoActiveMentionQuery {
    /** `@` 在草稿里的起始索引（包含 `@`）。 */
    start: number;
    /** 当前光标位置（不包含）。 */
    end: number;
    /** `@` 后面用户输入用来过滤的文字。 */
    query: string;
}

function workingDirBasename(dir: string): string {
    const trimmed = (dir || "").trim().replace(/[\\/]+$/, "");
    if (!trimmed) return "";
    const parts = trimmed.split(/[\\/]+/).filter(Boolean);
    return parts.length > 0 ? parts[parts.length - 1] : "";
}

function parseTimestampMs(raw?: string): number {
    const value = (raw || "").trim();
    if (!value) return 0;
    const ms = Date.parse(value);
    return Number.isFinite(ms) ? ms : 0;
}

function statusSortRank(status: string): number {
    if (status === "进行中") return 0;
    if (status === "排队中") return 1;
    if (status === "已暂停") return 2;
    if (status === "待处理" || status === "需要处理") return 3;
    return 4;
}

/**
 * 合并 catalog 与当前工作台任务列表，生成去重、排序后的 @ 候选列表。
 * 仅保留具备明确 projectPath 的真实任务，确保布宝能准确落到后端操作。
 */
export function buildBubaoMentionCandidates(
    catalog: readonly BubaoCatalogTask[],
    stewardTasks: readonly StewardTask[],
    livePaths: readonly string[],
): BubaoMentionCandidate[] {
    const byKey = new Map<string, BubaoMentionCandidate>();

    for (const item of catalog || []) {
        const projectPath = (item.project_path || "").trim();
        if (!projectPath) continue;
        const key = normalizeTaskPathKey(projectPath);
        if (!key) continue;
        const name = (item.name || "").trim() || workingDirBasename(projectPath) || projectPath;
        const status = (item.status || "").trim() || bubaoCatalogStatus(item, livePaths);
        const workingDir = (item.working_dir || "").trim();
        const recency = Math.max(
            parseTimestampMs(item.last_activity),
            parseTimestampMs(item.created_at),
        );
        byKey.set(key, {
            id: projectPath,
            name,
            projectPath,
            status,
            workingDir,
            projectLabel: workingDirBasename(workingDir),
            recency,
        });
    }

    for (const row of stewardTasks || []) {
        const projectPath = (row.projectPath || "").trim();
        if (!projectPath) continue;
        const key = normalizeTaskPathKey(projectPath);
        if (!key) continue;
        const name = (row.name || row.goal || "").trim() || workingDirBasename(projectPath) || projectPath;
        const existing = byKey.get(key);
        const recency = Math.max(existing?.recency ?? 0, row.recency || 0);
        // 工作台里的进行中/排队中/已暂停往往比滞后的 catalog 快照更新。
        const status = row.status || existing?.status || "";
        byKey.set(key, {
            id: projectPath,
            name: existing?.name || name,
            projectPath,
            status,
            workingDir: existing?.workingDir || "",
            projectLabel: existing?.projectLabel || "",
            recency,
        });
    }

    return Array.from(byKey.values()).sort((a, b) => {
        const rankDiff = statusSortRank(a.status) - statusSortRank(b.status);
        if (rankDiff !== 0) return rankDiff;
        if (b.recency !== a.recency) return b.recency - a.recency;
        return a.name.localeCompare(b.name, "zh-CN");
    });
}

/** `@` 前面允许出现的边界字符（行首、空白、标点或括号），避免邮箱地址误触。 */
const MENTION_BOUNDARY_RE = /[\s,，。！？!?；;、:：(（[【{<"'`]/u;

/**
 * 从当前输入文本和光标位置识别是否正处于 `@` 任务查询态。
 * - 支持行首 `@` 或空白/标点后的 `@`；
 * - 一旦 `@` 后出现空白或换行（例如选完 `@任务A ` 后继续打命令），自动结束查询态。
 */
export function findActiveMentionQuery(text: string, caret: number): BubaoActiveMentionQuery | null {
    const safeCaret = Math.max(0, Math.min(caret, text.length));
    const before = text.slice(0, safeCaret);
    const atIndex = before.lastIndexOf("@");
    if (atIndex < 0) return null;
    if (atIndex > 0) {
        const prevChar = before[atIndex - 1];
        if (!MENTION_BOUNDARY_RE.test(prevChar)) return null;
    }
    const query = before.slice(atIndex + 1);
    if (/[\s\r\n]/.test(query)) return null;
    return {
        start: atIndex,
        end: safeCaret,
        query,
    };
}

function squashText(value: string): string {
    return (value || "").replace(/\s+/g, "").toLowerCase();
}

/**
 * 按用户输入文字过滤任务列表：
 * - 空查询返回全部（保持状态与活跃度排序）；
 * - 非空查询支持大小写不敏感子串、去空格匹配，以及名称/项目目录/状态匹配；
 * - 名称前缀匹配排在最前，其次名称包含，再其次目录/状态匹配。
 */
export function filterBubaoMentionCandidates(
    candidates: readonly BubaoMentionCandidate[],
    query: string,
): BubaoMentionCandidate[] {
    const raw = (query || "").trim();
    if (!raw) return [...candidates];
    const lower = raw.toLowerCase();
    const squashed = squashText(raw);

    const scored: Array<{ candidate: BubaoMentionCandidate; score: number }> = [];
    for (const item of candidates) {
        const nameLower = item.name.toLowerCase();
        const nameSquashed = squashText(item.name);
        const projectLower = item.projectLabel.toLowerCase();
        const pathLower = item.projectPath.toLowerCase();
        const statusLower = item.status.toLowerCase();

        let score = 0;
        if (nameLower === lower || nameSquashed === squashed) {
            score = 100;
        } else if (nameLower.startsWith(lower) || nameSquashed.startsWith(squashed)) {
            score = 80;
        } else if (nameLower.includes(lower) || nameSquashed.includes(squashed)) {
            score = 60;
        } else if (projectLower && (projectLower.includes(lower) || squashText(projectLower).includes(squashed))) {
            score = 40;
        } else if (statusLower.includes(lower) || pathLower.includes(lower)) {
            score = 20;
        }
        if (score > 0) {
            scored.push({ candidate: item, score });
        }
    }

    scored.sort((a, b) => {
        if (b.score !== a.score) return b.score - a.score;
        const rankDiff = statusSortRank(a.candidate.status) - statusSortRank(b.candidate.status);
        if (rankDiff !== 0) return rankDiff;
        return b.candidate.recency - a.candidate.recency;
    });
    return scored.map((entry) => entry.candidate);
}

/**
 * 将选中的任务插入草稿中，替换 `[active.start, active.end)` 为 `@任务名 `。
 */
export function insertBubaoMention(
    text: string,
    active: BubaoActiveMentionQuery,
    candidate: BubaoMentionCandidate,
): { nextText: string; nextCaret: number; selection: BubaoMentionSelection } {
    const token = `@${candidate.name}`;
    const prefix = text.slice(0, active.start);
    const suffix = text.slice(active.end);
    const needsSpace = suffix.length === 0 || !/^\s/.test(suffix);
    const inserted = needsSpace ? `${token} ` : token;
    const nextText = prefix + inserted + suffix;
    const nextCaret = prefix.length + inserted.length;
    return {
        nextText,
        nextCaret,
        selection: {
            token,
            name: candidate.name,
            projectPath: candidate.projectPath,
            status: candidate.status,
            workingDir: candidate.workingDir,
        },
    };
}

const MENTION_TRAILING_BOUNDARY_RE = /[\s,，。！？!?；;、:：)）\]】}>"'`]/u;
const PUNCT_ONLY_RE = /^[\s,，。！？!?；;、:：\-—…·]+$/u;

/**
 * 查找 `token` 在 `text` 中带边界的匹配区间（防止 `@test` 误命中 `@testing` 或邮箱）。
 */
function stripBoundedToken(text: string, token: string): { next: string; found: boolean } {
    let found = false;
    let out = "";
    let cursor = 0;
    while (cursor < text.length) {
        const idx = text.indexOf(token, cursor);
        if (idx < 0) {
            out += text.slice(cursor);
            break;
        }
        const beforeOk = idx === 0 || MENTION_BOUNDARY_RE.test(text[idx - 1]);
        const end = idx + token.length;
        const afterOk = end === text.length || MENTION_TRAILING_BOUNDARY_RE.test(text[end]);
        if (beforeOk && afterOk) {
            out += text.slice(cursor, idx) + " ";
            cursor = end;
            found = true;
        } else {
            out += text.slice(cursor, idx + 1);
            cursor = idx + 1;
        }
    }
    return { next: out, found };
}

/**
 * 发送时核对最终文本中包含的 `@任务` 引用：
 * 1. 保留用户从弹层选过、且文本中仍存在的 `@任务名`（若用户手动删掉了文本或改成了更长名字，自动剔除）；
 * 2. 兼容用户手动敲完整 `@任务名` 的场景，按名称最长优先且带词边界匹配候选列表；
 * 3. 返回去重后的任务列表及剥离 `@任务名` 后的剩余指令文本 `commandText`（仅剩标点时视为空）。
 */
export function resolveSubmittedMentions(
    text: string,
    selections: readonly BubaoMentionSelection[],
    candidates: readonly BubaoMentionCandidate[],
): { mentions: BubaoMentionSelection[]; commandText: string } {
    const trimmed = (text || "").trim();
    if (!trimmed) return { mentions: [], commandText: "" };

    const matched: BubaoMentionSelection[] = [];
    const seenPaths = new Set<string>();
    let remaining = trimmed;

    // 1. 先按已显式选中的项核对（长的 token 优先，避免前缀截断）。
    const sortedSelections = [...(selections || [])].sort((a, b) => b.token.length - a.token.length);
    for (const sel of sortedSelections) {
        if (!sel.token || !sel.projectPath) continue;
        const stripped = stripBoundedToken(remaining, sel.token);
        if (!stripped.found) continue;
        const key = normalizeTaskPathKey(sel.projectPath);
        if (!seenPaths.has(key)) {
            seenPaths.add(key);
            matched.push(sel);
        }
        remaining = stripped.next;
    }

    // 2. 再检查是否还有用户手打的 `@任务名` 精确命中候选任务。
    if (remaining.includes("@")) {
        const sortedCandidates = [...(candidates || [])].sort((a, b) => b.name.length - a.name.length);
        for (const cand of sortedCandidates) {
            if (!cand.name || !cand.projectPath) continue;
            const token = `@${cand.name}`;
            const stripped = stripBoundedToken(remaining, token);
            if (!stripped.found) continue;
            const key = normalizeTaskPathKey(cand.projectPath);
            if (!seenPaths.has(key)) {
                seenPaths.add(key);
                matched.push({
                    token,
                    name: cand.name,
                    projectPath: cand.projectPath,
                    status: cand.status,
                    workingDir: cand.workingDir,
                });
            }
            remaining = stripped.next;
        }
    }

    const cleaned = remaining
        .replace(/^[\s,，:：;；、]+/, "")
        .replace(/\s+/g, " ")
        .trim();
    const commandText = PUNCT_ONLY_RE.test(cleaned) ? "" : cleaned;

    return { mentions: matched, commandText };
}
