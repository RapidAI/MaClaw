// 布宝工作台的决策头 shadow 观测（只观察，不改变任何路由/答复）。
//
// 工作台在 planStewardTurn 里同步判定这一轮的种类，状态/计数/清单等轮次
// 甚至完全在本地完成 —— 决策头要在这条真实输入链路上收集样本，只能在
// 这里把「用户看到的状态」（板面上在跑的任务 + 上一句用户话）和「现有
// 路径实际产出的种类」交给后端。后端把它与本地决策头的判定成对写入
// intake_local_shadow.jsonl（source=gui-bubao），与桌面 bot 转发链路
// （source=gui）和 agent 输入区（source=gui-agent）分开配对。
//
// 绑定可能不存在（旧宿主、预览页、测试替身）：缺了就直接跳过，绝不让
// shadow 失败影响一次正常回合。

import * as App from "../../../wailsjs/go/main/App";
import type { BubaoChatMessage } from "./bubaoChat";
import type { StewardPlan, StewardTask } from "./bubaoSteward";
import { normalizeProjectSessionPath } from "../ai/aiAssistantPanelSessionUtils";

export interface BubaoIntakeShadowTask {
    id: string;
    text: string;
}

type BubaoIntakeShadowRequest = {
    request_id?: string;
    text: string;
    prev?: string;
    kind?: string;
    phase?: string;
    target_id?: string;
    tasks?: BubaoIntakeShadowTask[];
};

type BubaoIntakeShadowBindings = {
    BubaoRecordIntakeShadow?: (req: BubaoIntakeShadowRequest) => Promise<void>;
};

function shadowBindings(): BubaoIntakeShadowBindings {
    return App as unknown as BubaoIntakeShadowBindings;
}

function readShadowBinding(): ((req: BubaoIntakeShadowRequest) => Promise<void>) | undefined {
    try {
        const fn = shadowBindings().BubaoRecordIntakeShadow;
        return typeof fn === "function" ? fn : undefined;
    } catch {
        return undefined;
    }
}

/** 当前宿主是否带决策头 shadow 记录绑定。 */
export function bubaoIntakeShadowBindingAvailable(): boolean {
    return !!readShadowBinding();
}

/** 上一句用户话：从聊天 store 里找最近一条非空、且不是眼前这句的 user 行。 */
export function bubaoIntakeShadowPrevText(
    messages: readonly BubaoChatMessage[],
    currentText: string,
): string {
    const current = (currentText || "").trim();
    let skippedCurrent = false;
    for (let i = messages.length - 1; i >= 0; i--) {
        const msg = messages[i];
        if (!msg || msg.role !== "user") continue;
        const text = (msg.text || "").trim();
        if (!text) continue;
        if (!skippedCurrent && text === current) {
            skippedCurrent = true;
            continue;
        }
        return text;
    }
    return "";
}

/** 板面上正在跑的任务：状态为「进行中」，或任务清单的实时运行路径命中。 */
export function bubaoIntakeShadowRunningTasks(
    tasks: readonly StewardTask[] | null | undefined,
    livePaths?: readonly string[] | null,
): BubaoIntakeShadowTask[] {
    const live = new Set(
        (livePaths || [])
            .map((path) => normalizeProjectSessionPath(path))
            .filter(Boolean),
    );
    const out: BubaoIntakeShadowTask[] = [];
    const seen = new Set<string>();
    for (const task of tasks || []) {
        if (!task) continue;
        const status = (task.status || "").trim();
        const path = normalizeProjectSessionPath(task.projectPath || "");
        const terminal = status === "已完成" || status === "已取消" || status === "需要处理";
        const running = status === "进行中" || (!!path && live.has(path) && !terminal);
        if (!running) continue;
        const id = (task.id || "").trim() || path;
        const text = (task.goal || task.name || "").trim();
        if (!id || !text || seen.has(id)) continue;
        seen.add(id);
        out.push({ id, text });
    }
    return out;
}

export interface BubaoIntakeShadowTurn {
    text: string;
    prev?: string;
    plan?: Pick<StewardPlan, "kind" | "deleteTargetId"> | null;
    kind?: string;
    targetId?: string;
    tasks?: readonly BubaoIntakeShadowTask[];
}

/** 记下一轮工作台回合的 shadow 样本；异步发后即忘，失败静默。 */
export function recordBubaoIntakeShadow(turn: BubaoIntakeShadowTurn): void {
    const text = (turn.text || "").trim();
    const kind = (turn.kind || turn.plan?.kind || "").trim();
    if (!text || !kind) return;
    const record = readShadowBinding();
    if (!record) return;
    const req: BubaoIntakeShadowRequest = {
        request_id: `bubao-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        text,
        prev: (turn.prev || "").trim(),
        kind,
        phase: "execute",
        target_id: (turn.targetId || turn.plan?.deleteTargetId || "").trim(),
        tasks: (turn.tasks || []).map((task) => ({ id: task.id, text: task.text })),
    };
    try {
        void Promise.resolve(record(req)).catch(() => {});
    } catch {
        // shadow 是观测：绝不把异常带到回合里。
    }
}
