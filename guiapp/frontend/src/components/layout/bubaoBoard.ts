// Board shaping for the 布宝 workbench panel (the right-hand column).
// Pure helpers only: the panel renders what these decide, and the tests pin
// the wording. Every value here comes from a real row — a steward row or a
// task-list row — the board never invents an activity it cannot point at.

import { relativeTimeLabel } from "./taskRelativeTime";
import type { StewardFile } from "./bubaoSteward";

/** A catalog row: the task Bubao arranged work against. */
export interface BubaoCatalogTask {
    name?: string;
    project_path?: string;
    /** 这件活实际跑在哪个目录 —— 它所属的项目就是那个目录的名字。 */
    working_dir?: string;
    status?: string;
    has_output?: boolean;
    pinned?: boolean;
    created_at?: string;
    preview?: string;
    entry_count?: number;
    active_workflow?: { status?: string; phase?: string; pending_review?: boolean } | null;
    last_activity?: string;
    /** 清单这一行的标签：远端任务靠它认（删法不一样）。 */
    tags?: string[];
}

/** The saved desktop pet, shown by the board's empty state. */
export interface BubaoSavedPet {
    skin?: string;
    enabled?: boolean;
    /** 设置 → 宠物 的动效开关。The title-bar mascot walks under the same rule. */
    motionEnabled?: boolean;
}

/** The three sections the panel groups cards into. */
export type BubaoBoardSection = "running" | "waiting" | "settled";

/** Attachment filter inside one card's 资料 section. */
export type BubaoFileFilter = "all" | "image" | "document";

/** Status-pill tone: running is live, the settled words each get a quieter
 * distinct wash, and 需要处理 is the one genuine needs-action state (amber);
 * anything unrecognized stays the neutral settle. */
export function bubaoStatusTone(status: string): string {
    if (status === "进行中") return "running";
    if (status === "排队中") return "queued";
    if (status === "待处理") return "pending";
    if (status === "已暂停") return "paused";
    if (status === "已取消") return "cancelled";
    if (status === "已完成") return "done";
    if (status === "需要处理") return "attention";
    return "settle";
}

/**
 * The raw status word is protocol vocabulary (catalog matching, tests);
 * the pill DISPLAYS the interface word while data-status keeps the raw one.
 * The vocabulary itself lives with 布宝's wording so the chat answers and the
 * board never drift apart.
 */
export { bubaoStatusLabel } from './bubaoSteward';

/** Daily schedule clock on a board row, zero-padded so digits do not jitter. */
export function bubaoTaskClock(hour: number, minute?: number | null): string {
    const pad = (value: number) => String(value).padStart(2, "0");
    return `${pad(hour)}:${pad(minute ?? 0)}`;
}

/** A row is settled once it finished or was cancelled; those rows live in
 * the card's 已结束 group instead of the live list. */
export function stewardRowIsSettled(status: string): boolean {
    return status === "已完成" || status === "已取消";
}

/** Which section a row belongs to. 进行中 is live; a settled row joins the
 * 已结束 group; everything else waits on the operator. */
export function stewardBoardSection(status: string): BubaoBoardSection {
    // 排队中归在活跃组里，但状态词明确是「排队中」，不计入进行中数量。
    if (status === "进行中" || status === "排队中") return "running";
    if (stewardRowIsSettled(status)) return "settled";
    return "waiting";
}

/** Relative time for a board row. `recency` is epoch ms — the moment Bubao
 * arranged the work — so the label reads as "how long ago this was set up".
 * The wording comes from the shared helper, so a task reads the same here and
 * in the task list; a row without a recency has no time to show. */
export function stewardBoardTimeLabel(recency: number, lang?: string, nowMs: number = Date.now()): string {
    if (!Number.isFinite(recency) || recency <= 0) return "";
    return relativeTimeLabel(recency, lang, nowMs);
}

/** The 资料 filter: 全部 keeps every attachment, the two kind filters narrow
 * to images or documents. */
export function stewardFilesForFilter(files: readonly StewardFile[], filter: BubaoFileFilter): StewardFile[] {
    if (filter === "all") return [...files];
    return files.filter((file) => file.kind === filter);
}

/** The cloud instance a board row points at. A cloud row's project path is
 * the host's cloud-agent key — `cloud-agent/<instance>/<task>` (Windows may
 * store it with backslashes, so both separators parse) — and the instance id
 * is what opens that agent's session in the main panel. Everything else
 * (a local task path, an empty one) is not a cloud row. */
export function bubaoCloudAgentInstanceId(projectPath: string): string {
    const parts = (projectPath || "").trim().replace(/\\/g, "/").split("/");
    return parts.length === 3 && parts[0] === "cloud-agent" ? parts[1] : "";
}
