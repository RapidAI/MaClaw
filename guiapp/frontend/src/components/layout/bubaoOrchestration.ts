// 布宝工作台统一任务编排与协作客户端（Milestone 1–6）。
// 所有控制能力位与状态均以宿主返回为准，前端不按 location 硬编码。

import {
    BubaoCheckWorkingDirConflict,
    BubaoDeletePlaybook,
    BubaoForwardTaskResult,
    BubaoLineAcceptanceSummary,
    BubaoLineArtifacts,
    BubaoLineFeed,
    BubaoLineListDeps,
    BubaoLineMentionCommand,
    BubaoLineSetDeps,
    BubaoListPlaybooks,
    BubaoPauseAllTasks,
    BubaoPauseTask,
    BubaoQueueEdit,
    BubaoQueueList,
    BubaoQueueReorder,
    BubaoRejectSubtask,
    BubaoResumeTask,
    BubaoSavePlaybook,
    BubaoSteerTaskWithMode,
    BubaoSteerTickets,
    BubaoTaskCapabilities,
} from "../../../wailsjs/go/main/App";

export type BubaoSteerKind = "append" | "redirect" | "next_round" | "preempt";

export interface BubaoTaskControls {
    stop?: boolean;
    pause?: boolean;
    resume?: boolean;
    steer_append?: boolean;
    steer_redirect?: boolean;
    steer_next?: boolean;
    preempt?: boolean;
    queue_reorder?: boolean;
    queue_edit?: boolean;
    note?: string;
}

export interface BubaoSteerTicket {
    id?: string;
    project_path?: string;
    run_id?: string;
    kind?: string;
    text?: string;
    status?: string;
    iteration?: number;
    queued_at?: string;
    consumed_at?: string;
    note?: string;
}

export interface BubaoLineFeedItem {
    id?: string;
    line_id?: string;
    task_path?: string;
    task_name?: string;
    speaker?: string;
    kind?: string;
    text?: string;
    source_task_path?: string;
    created_at?: string;
}

export type BubaoKanbanColumn = "queued" | "running" | "waiting" | "review" | "settled";

export interface BubaoKanbanRow {
    id: string;
    projectPath: string;
    name: string;
    status: string;
    location?: string;
    controls?: BubaoTaskControls;
    queuePosition?: number;
}

/** 把布宝状态词映射到 5 列看板。 */
export function kanbanColumnForStatus(status: string): BubaoKanbanColumn {
    const raw = String(status || "").trim();
    const lower = raw.toLowerCase();
    if (raw === "排队中" || lower === "queued") return "queued";
    if (raw === "进行中" || lower === "running") return "running";
    if (raw === "待验收" || lower === "waiting_review") return "review";
    if (raw === "已完成" || raw === "已取消" || lower === "completed" || lower === "cancelled" || lower === "done") {
        return "settled";
    }
    return "waiting";
}

/** 把看板任务按 5 列分组。 */
export function groupRowsIntoKanban(rows: readonly BubaoKanbanRow[]): Record<BubaoKanbanColumn, BubaoKanbanRow[]> {
    const out: Record<BubaoKanbanColumn, BubaoKanbanRow[]> = {
        queued: [],
        running: [],
        waiting: [],
        review: [],
        settled: [],
    };
    for (const row of rows) {
        out[kanbanColumnForStatus(row.status)].push(row);
    }
    return out;
}

/** 插话模式的人话标签。 */
export function steerKindLabel(kind: string): string {
    switch (String(kind || "").toLowerCase()) {
        case "redirect":
            return "方向纠偏";
        case "next_round":
            return "下一轮排队";
        case "preempt":
            return "紧急抢占";
        default:
            return "追加需求";
    }
}

/** 插话票据回执文案。 */
export function steerTicketStatusLabel(ticket: BubaoSteerTicket): string {
    switch (String(ticket.status || "").toLowerCase()) {
        case "consumed":
            return ticket.iteration ? `已在第 ${ticket.iteration} 步消费` : "已消费";
        case "unconsumed":
            return "本轮结束未消费";
        case "sent_next_round":
            return "已发往下一轮";
        case "sent_mbot":
            return "已投递 MBot（下一轮生效）";
        default:
            return "已排队等待消费";
    }
}

export async function fetchTaskCapabilities(projectPath: string): Promise<BubaoTaskControls> {
    return (await BubaoTaskCapabilities(projectPath)) || {};
}

export async function pauseBubaoTaskGraceful(projectPath: string, reason = "", timeoutSec = 0) {
    return BubaoPauseTask(projectPath, reason, timeoutSec);
}

export async function resumeBubaoTask(projectPath: string) {
    return BubaoResumeTask(projectPath);
}

export async function pauseAllBubaoTasks(reason = "用户一键全部暂停") {
    return BubaoPauseAllTasks(reason);
}

export async function steerBubaoTaskWithMode(projectPath: string, text: string, kind: BubaoSteerKind) {
    return BubaoSteerTaskWithMode(projectPath, text, kind);
}

export async function fetchSteerTickets(projectPath: string): Promise<BubaoSteerTicket[]> {
    return (await BubaoSteerTickets(projectPath)) || [];
}

export async function fetchQueueList() {
    return (await BubaoQueueList()) || [];
}

export async function reorderBubaoQueue(queueID: string, targetIndex: number) {
    return (await BubaoQueueReorder(queueID, targetIndex)) || [];
}

export async function editBubaoQueue(queueID: string, name: string, prompt: string) {
    return BubaoQueueEdit(queueID, name, prompt);
}

export async function checkWorkingDirConflict(workingDir: string) {
    return BubaoCheckWorkingDirConflict(workingDir);
}

export async function fetchLineCollabSnapshot(lineID: string, includeProcess = false) {
    const [feed, deps, artifacts, acceptance] = await Promise.all([
        BubaoLineFeed(lineID, 80, includeProcess),
        BubaoLineListDeps(lineID),
        BubaoLineArtifacts(lineID),
        BubaoLineAcceptanceSummary(lineID),
    ]);
    return {
        feed: feed || [],
        deps: deps || [],
        artifacts: artifacts || [],
        acceptance,
    };
}

export async function setLineTaskDeps(lineID: string, taskPath: string, dependsOn: string[]) {
    return (await BubaoLineSetDeps(lineID, taskPath, dependsOn)) || [];
}

export async function mentionLineTask(
    lineID: string,
    targetTaskPath: string,
    targetTaskName: string,
    text: string,
    steerKind: BubaoSteerKind = "append",
) {
    return BubaoLineMentionCommand(lineID, targetTaskPath, targetTaskName, text, steerKind);
}

export async function forwardTaskConclusion(params: {
    lineID?: string;
    sourceTaskPath: string;
    sourceTaskName?: string;
    targetTaskPath: string;
    targetTaskName?: string;
    summary: string;
    steerKind?: BubaoSteerKind;
    confirm: boolean;
}) {
    return BubaoForwardTaskResult({
        line_id: params.lineID,
        source_task_path: params.sourceTaskPath,
        source_task_name: params.sourceTaskName,
        target_task_path: params.targetTaskPath,
        target_task_name: params.targetTaskName,
        summary: params.summary,
        steer_kind: params.steerKind,
        confirm: params.confirm,
    });
}

export async function rejectLineSubtask(lineID: string, taskPath: string, reason: string) {
    return BubaoRejectSubtask(lineID, taskPath, reason);
}

export async function listBubaoPlaybooks() {
    return (await BubaoListPlaybooks()) || [];
}

export async function saveBubaoPlaybook(pb: {
    id?: string;
    name: string;
    description?: string;
    steps: Array<{ name: string; prompt: string; mode?: string; depends_on?: string[] }>;
}) {
    return BubaoSavePlaybook(pb);
}

export async function deleteBubaoPlaybook(id: string) {
    return BubaoDeletePlaybook(id);
}
