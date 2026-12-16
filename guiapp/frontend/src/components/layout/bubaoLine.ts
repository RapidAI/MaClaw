import { localizeText } from "../../i18n";
import {
    BubaoLineAssignTask,
    BubaoLineCreate,
    BubaoLineUpdate,
    BubaoLines,
} from "../../../wailsjs/go/main/App";

/** 工作线（P1-2）前端类型与纯辅助。
 *
 * 工作线是「一件跨多个任务、跨多天推进的事」：名称、目标、关联项目、
 * 简报、资料索引。界面叫「工作线」，不出现产品已退役的那个词。 */

export type BubaoLineMaterial = {
    task_path?: string;
    file_name?: string;
    path?: string;
    remote?: boolean;
    exists?: boolean;
};

export type BubaoLineView = {
    id?: string;
    name?: string;
    goal?: string;
    projects?: string[];
    brief?: string;
    brief_rev?: number;
    status?: string;
    manual_fields?: string[];
    created_at?: string;
    updated_at?: string;
    materials?: BubaoLineMaterial[];
    task_paths?: string[];
    task_count?: number;
};

export type BubaoLineUpdateResult = {
    line?: BubaoLineView;
    conflict?: boolean;
    latest?: BubaoLineView;
    skipped?: boolean;
    reason?: string;
};

export const BUBAO_LINES_CHANGED_EVENT = "bubao-lines-changed";

export function bubaoLineTaskKey(path?: string): string {
    const raw = String(path || "").trim();
    if (!raw) return "";
    return raw.replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

export function bubaoLineActive(lines: readonly BubaoLineView[]): BubaoLineView[] {
    return lines.filter((line) => (line.status || "active") !== "archived");
}

/** 一个任务至多归属一条主工作线：按任务目录找。 */
export function bubaoLineForTask(
    lines: readonly BubaoLineView[],
    projectPath?: string,
): BubaoLineView | undefined {
    const key = bubaoLineTaskKey(projectPath);
    if (!key) return undefined;
    for (const line of lines) {
        if ((line.status || "active") === "archived") continue;
        for (const raw of line.task_paths || []) {
            if (bubaoLineTaskKey(raw) === key) return line;
        }
    }
    return undefined;
}

/** 按工作线把条目分层；没有归属的条目进 unassigned（未归类）。 */
export function bubaoLineGroup<T>(
    items: readonly T[],
    pathOf: (item: T) => string | undefined,
    lines: readonly BubaoLineView[],
): { assigned: Array<{ line: BubaoLineView; items: T[] }>; unassigned: T[] } {
    const active = bubaoLineActive(lines);
    const byLine = new Map<string, T[]>();
    const unassigned: T[] = [];
    for (const item of items) {
        const line = bubaoLineForTask(active, pathOf(item));
        if (!line?.id) {
            unassigned.push(item);
            continue;
        }
        const list = byLine.get(line.id) || [];
        list.push(item);
        byLine.set(line.id, list);
    }
    const assigned: Array<{ line: BubaoLineView; items: T[] }> = [];
    for (const line of active) {
        const list = byLine.get(line.id || "");
        if (list && list.length > 0) assigned.push({ line, items: list });
    }
    return { assigned, unassigned };
}

/** 资料索引的状态标签：文件被删标「已失效」，不崩整个索引。 */
export function bubaoLineMaterialState(material: BubaoLineMaterial, lang?: string): string {
    if (material.exists === false) {
        return localizeText(lang, "Missing", "已失效", "已失效");
    }
    if (material.remote) {
        return localizeText(lang, "Remote", "远端", "遠端");
    }
    return "";
}

export function bubaoLineSplitProjects(text: string): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const part of String(text || "").split(/\r?\n/)) {
        const value = part.trim();
        if (!value) continue;
        const key = bubaoLineTaskKey(value);
        if (!key || seen.has(key)) continue;
        seen.add(key);
        out.push(value);
    }
    return out;
}

export function bubaoLineProjectsText(line: BubaoLineView): string {
    return (line.projects || []).join("\n");
}

export async function loadBubaoLines(): Promise<BubaoLineView[]> {
    try {
        if (typeof BubaoLines !== "function") return [];
        const rows = await BubaoLines();
        if (!Array.isArray(rows)) return [];
        return rows as BubaoLineView[];
    } catch {
        return [];
    }
}

export async function createBubaoLine(req: {
    name: string;
    goal?: string;
    projects?: string[];
    brief?: string;
}): Promise<BubaoLineView> {
    if (typeof BubaoLineCreate !== "function") throw new Error("无法创建工作线");
    return (await BubaoLineCreate(req)) as BubaoLineView;
}

export async function updateBubaoLine(req: {
    id: string;
    name?: string;
    goal?: string;
    projects?: string[];
    brief?: string;
    status?: string;
    expected_brief_rev?: number;
}): Promise<BubaoLineUpdateResult> {
    if (typeof BubaoLineUpdate !== "function") throw new Error("无法编辑工作线");
    return (await BubaoLineUpdate(req)) as BubaoLineUpdateResult;
}

export async function assignBubaoLineTask(req: {
    line_id?: string;
    task_path: string;
}): Promise<{ task_path?: string; line_id?: string; source?: string }> {
    if (typeof BubaoLineAssignTask !== "function") throw new Error("无法改挂工作线");
    return await BubaoLineAssignTask(req);
}

export function notifyBubaoLinesChanged(): void {
    if (typeof window !== "undefined") {
        window.dispatchEvent(new Event(BUBAO_LINES_CHANGED_EVENT));
    }
}
