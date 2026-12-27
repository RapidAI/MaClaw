// 布宝 arranges work. The host sentence is synchronous. Domain work stays
// inside a task this module records; it never edits files, runs a shell, or
// deploys by itself.

import { localizeText } from "../../i18n";
import { hubOfficialModelAliases } from "../../utils/capabilityModelLabel";
import type {
    BubaoDispatchAdjustment,
    BubaoDispatchFinding,
    BubaoDispatchNewTask,
    BubaoSurveyRow,
} from "./bubaoDispatch";

export type StewardKind =
    | 'delete'
    | 'secret'
    | 'deploy'
    | 'spend'
    | 'schedule'
    | 'manage_mbot'
    | 'manage_cloud'
    | 'manage_local'
    | 'config'
    | 'pause'
    | 'command'
    | 'resume'
    | 'improve'
    | 'status_query'
    | 'status_census'
    | 'status_list'
    // 跨任务调度：先调查家里已有的那几件，据此判断该新开什么、该改哪几件。
    // 这一类**不由词表认**：说的是不是这类活，由模型读用户的话和板面来判
    // （后端 BubaoDispatchTrigger），宿主只认事实。
    | 'dispatch'
    // 闲聊：打招呼、寒暄、道谢、问布宝自己或随口聊天，直接在对话里回复，不建任务。
    | 'small_talk'
    | 'create_task';

export type StewardEffect =
    | 'create_task'
    | 'schedule'
    | 'pause'
    | 'delete'
    | 'config'
    | 'manage_local'
    | 'manage_cloud'
    | 'manage_mbot'
    | 'command'
    | 'resume'
    | 'improve';

export type StewardFileKind = 'image' | 'document';

/** Where 布宝 decided the work should run. */
export type StewardPlace = 'local' | 'cloud' | 'remote' | 'mbot';

/** What to do with an MBot for this turn. ask means the operator still has
 * to name one (or choose 新建). */
export type StewardMBotAction = 'none' | 'ask' | 'reuse' | 'create';

export interface StewardMBotCandidate {
    id: string;
    name: string;
    description?: string;
}

export interface StewardRemoteCandidate {
    grantId: string;
    name: string;
    online?: boolean;
}

/** The backend's route reading. All fields are optional so an older binding
 * or a failed analysis keeps the host plan unchanged. */
export interface StewardRoute {
    mode?: 'chat' | 'coding';
    place?: StewardPlace;
    cloud_agent_id?: string;
    cloud_agent_name?: string;
    remote_grant_id?: string;
    remote_machine?: string;
    remote_candidates?: StewardRemoteCandidate[];
    mbot_action?: StewardMBotAction;
    mbot_id?: string;
    mbot_name?: string;
    mbot_candidates?: StewardMBotCandidate[];
    mbot_total?: number;
    question?: string;
    confidence?: number;
    reason?: string;
    source?: string;
}

export interface StewardFile {
    name: string;
    kind: StewardFileKind;
    /** Absolute path when the picker provided one. Empty means only the name is known. */
    path?: string;
    /** Text recognized by the local OCR/document reader. It is a prompt
     * excerpt, not the whole file, and never part of a reply's required facts. */
    text?: string;
    /** True when text was found. False/undefined is "not inspected yet". */
    recognized?: boolean;
    /** Per-file inspection failure, shown as a title/tooltip. */
    recognizeError?: string;
}

/** One piece of an assignment 布宝 broke it into.
 *
 * There is no place, no target and no model here: a breakdown cannot send
 * work to a machine or an account the operator did not name. */
export interface StewardSubtask {
    /** The board row name of this piece. */
    name: string;
    /** What this piece does. */
    goal: string;
    /** What this piece produces (PPT, poster, speech, ...). */
    deliverable?: string;
    /** This piece does not wait for the others. */
    parallel?: boolean;
}

export interface StewardPlan {
    kind: StewardKind;
    needsConfirm: boolean;
    goal: string;
    hostAuthored: false;
    /** What 布宝 says in the chat. It is the host's own wording: it stays
     * correct with no model, and the reply model only rewords it. */
    reply: string;
    /** The question the confirm gate asks. It is separate from the reply so
     * the operator reads one precise question instead of the same sentence
     * twice. */
    confirmQuestion?: string;
    /** 运维循环停在确认门上时后端给的令牌。确认后交给 BubaoOpsConfirm，
     * 不再走任务派发路径。 */
    opsToken?: string;
    /** The host's fact sheet for the reply model. Every string in the
     * required list has to survive the composed reply. */
    facts?: StewardReplyFacts;
    hour?: number;
    minute?: number;
    /** The row a delete turn targets. It is picked when the plan is made,
     * so the reply, the confirmation and the deletion all name the same row. */
    deleteTargetId?: string;
    /** 批量/按关键词从历史任务记录匹配的真实删除目标。 */
    deleteTargets?: StewardDeleteTarget[];
    /** 用户在删除指令里点名的关键词（例如「天气」）。 */
    deleteKeyword?: string;
    /** Repeat gap in minutes for an interval schedule (每10分钟 → 10).
     * Undefined keeps the clock-only schedule. */
    intervalMinutes?: number;
    /** What the scheduler runs when the slot comes. Undefined = the goal.
     * A daily digest needs more than the operator's words: it has to say
     * what to summarize and that it must be the real state. */
    scheduleAction?: string;
    mode: 'coding_dev' | 'chat';
    /** The 5th argument of the legacy create binding. Local stays '' so the
     * existing call shape is unchanged; cloud/remote reach the routed create. */
    location: '' | 'local' | 'cloud' | 'remote_device';
    place: StewardPlace;
    cloudAgentId?: string;
    cloudAgentName?: string;
    remoteGrantId?: string;
    remoteMachine?: string;
    remoteCandidates?: StewardRemoteCandidate[];
    mbotAction?: StewardMBotAction;
    mbotId?: string;
    mbotName?: string;
    mbotCandidates?: StewardMBotCandidate[];
    mbotTotal?: number;
    /** A stable code (mbot_choose, remote_multiple, ...) that the workbench
     * localizes and asks before creating anything. */
    routeQuestion?: string;
    name: string;
    resumeTargets?: ResumeTarget[];
    /** The pieces this assignment was broken into. Set only after the
     * operator saw the breakdown and agreed to it. */
    subtasks?: StewardSubtask[];
    /** The directory the task must run in. Empty = the machine's current
     * working directory. The profile card sets it: the suggestion names a
     * project, so the work belongs in that project. */
    workingDir?: string;
    /** 一次跨任务调度的调查与安排。认出来了才有它：认不出来这一轮照旧走
     * 原来的路（新活、问进度、拆解……）。 */
    dispatch?: StewardDispatchPlan;
}

/**
 * 一次跨任务调度。
 *
 * survey 是**宿主**读到的事实（每件活的状态、最后一段输出、报错、结束原因、
 * 用户当初的要求）；findings / newTasks / adjustments 是**模型**根据事实给出
 * 的判断，而模型说的每一件都要过宿主的白名单：没调查过的活它碰不到，没见
 * 过的项目它开不进去。
 */
export interface StewardDispatchPlan {
    survey: BubaoSurveyRow[];
    findings: BubaoDispatchFinding[];
    newTasks: BubaoDispatchNewTask[];
    adjustments: BubaoDispatchAdjustment[];
    /** Where the decision came from: model, or survey-only when the judgment
     * could not be read. */
    source?: string;
}

/** The host's fact sheet for one reply. The reply model may reword these
 * facts, never change them: every string in the required list has to
 * survive the composed reply, or the host keeps its own wording. */
export interface StewardReplyFacts {
    intent: string;
    task_name: string;
    goal: string;
    files: string[];
    schedule: string;
    resume: string[];
    place?: string;
    target?: string;
    required: string[];
    confirm: boolean;
}

/** 任务派发时的授权档位快照（P0-3 3B）。enforced=false 表示远端执行，
 * 本机无法强制，界面显示「由远端决定」。 */
export interface StewardTaskPermission {
    mode?: string;
    source?: string;
    dispatch_at?: string;
    enforced?: boolean;
}

export interface StewardTask {
    id: string;
    name: string;
    goal: string;
    status: string;
    recency: number;
    hostAuthored: false;
    referenceFiles: StewardFile[];
    projectPath: string;
    place?: StewardPlace;
    /** 人话的一句话阶段（「实现」「编译」）：任务停在哪一步。 */
    standing?: string;
    mbotRequestId?: string;
    mbotBotId?: string;
    mbotBotName?: string;
    hour?: number;
    minute?: number;
    scheduleId?: string;
    /** The model this task actually ran on. Empty = the task's own default.
     * The requested pick is not what ran — a provider that was unavailable
     * falls back, and the row must show what really ran. */
    provider?: string;
    model?: string;
    /** The pick the operator made, before the fallback. */
    providerRequested?: string;
    modelRequested?: string;
    /** The pick could not be used: the task fell back to the default.
     * A board row that says nothing about this would read as if the pick
     * had been honoured. */
    modelFellBack?: boolean;
    /** Why the pick was dropped ("没有找到可用的服务商" and the like). */
    modelFellBackReason?: string;
    /** 任务派发时定死的授权档位快照（P0-3 3B）；缺省回落全局。 */
    permission?: StewardTaskPermission;
    /** The assignment this row is one piece of. Empty = a whole assignment. */
    groupName?: string;
    /** What this piece produces (PPT, poster, speech, ...). */
    deliverable?: string;
}

export interface BubaoProfileRef {
    provider_id?: string;
    model?: string;
    inherit_assistant?: boolean;
}

export interface BubaoProviderRef {
    id?: string;
    name?: string;
    is_hub_service?: boolean;
    models?: string[];
}

export interface BubaoModelChoice {
    providerId: string;
    providerName: string;
    model: string;
    official: boolean;
    fellBack: boolean;
}

const EFFECT_ALLOW: readonly StewardEffect[] = [
    'create_task', 'schedule', 'pause', 'delete', 'config',
    'manage_local', 'manage_cloud', 'manage_mbot', 'command', 'resume', 'improve',
];

const HUB_NAME_ALIASES = [
    'MaClaw官方',
    'MaClaw Official',
    'MaClaw\u5b98\u65b9',
    'MaClaw\u7039\u6a3b\u67df',
    'MaClaw模型服务',
    'MaClaw\u6a21\u578b\u670d\u52a1',
];

type Listener = () => void;

let tasks: StewardTask[] = [];
let seq = 0;
const listeners = new Set<Listener>();
/** 汇报的订阅者。板面和工作台读同一份状态，但订阅分开：
 * "任务变了"不该把"汇报来了"也一起吵醒。 */
const reportListeners = new Set<Listener>();
/** Paths we just resumed while the catalog already looked finished.
 * That snapshot is the earlier run. It must not flip the row to 已完成
 * until this path is seen live again. */
const resumeFinishHold = new Set<string>();
/** 积压的 watcher 汇报。模块级状态：工作台关掉时组件不挂载，
 * 那段时间的汇报不能跟着一起没了。 */
let reports: StewardReport[] = [];
/** 还没说出口的汇报。布宝把它们变成工作台里的对话气泡。 */
let pendingReports: StewardReport[] = [];

function notify() {
    listeners.forEach((listener) => listener());
    reportListeners.forEach((listener) => listener());
}

export function getStewardTasks(): StewardTask[] {
    return tasks;
}

export function subscribeStewardTasks(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

function replaceTasks(next: StewardTask[]) {
    tasks = next;
    notify();
}

export function resetStewardForTests() {
    seq = 0;
    tasks = [];
    reports = [];
    pendingReports = [];
    resumeFinishHold.clear();
    catalogRows = [];
    catalogLivePaths = [];
    notify();
}

/** 最近汇报的快照。给 useSyncExternalStore 用：除非真的有新汇报进来，
 * 否则一直是同一个数组引用，不会白白重画。 */
export function getStewardReports(): StewardReport[] {
    return reports;
}

/** 订阅汇报。 */
export function subscribeStewardReports(listener: Listener): () => void {
    reportListeners.add(listener);
    return () => {
        reportListeners.delete(listener);
    };
}

export function applyStewardTaskStatus(id: string, status: string) {
    const current = tasks.find((task) => task.id === id);
    if (!current || current.status === status) return;
    replaceTasks(tasks.map((task) => (task.id === id ? { ...task, status } : task)));
}

/** 布宝 watcher 汇报的一条任务状态。
 *
 * 后端 watcher 独立于工作台窗口轮询：工作台关着的时候任务照样会跑完，
 * 跑完的那一条必须记下来，等用户再打开工作台时仍然看得见。 */
/** 任务这一轮交付的一个文件。 */
export interface StewardAttachment {
    /** 文件名。 */
    name: string;
    /** 本机上的完整路径。 */
    path: string;
    /** 文件在别的机器上：本机打不开，只报个名字。 */
    remote?: boolean;
}

/** 巡场报告里的一条可确认建议（P1-4）。
 *
 * 只有 confirm_dispatch 模式的报告才带；用户点头前它只是建议，点确认后
 * 宿主才建任务或给旧任务发命令。 */
export interface StewardPatrolSuggestion {
    /** 宿主生成的建议 id，确认时原样交回。 */
    id: string;
    /** new_task（新开任务）或 adjust_task（调整旧任务）。 */
    kind: string;
    /** 建议的任务名。 */
    name: string;
    /** 要做什么。 */
    goal?: string;
    /** 新任务落在哪个已有项目（项目名 / 目录）。 */
    projectName?: string;
    projectPath?: string;
    /** 要调整的旧任务标识与目录。 */
    taskId?: string;
    taskPath?: string;
    taskName?: string;
    /** 要发给旧任务的话。 */
    command?: string;
    /** pending | confirmed | failed。 */
    status?: string;
    /** 确认后的结果说明。 */
    result?: string;
    createdAt?: string;
}

export interface StewardReport {
    /** 任务目录（project path）。 */
    projectPath: string;
    /** 任务名。 */
    name: string;
    /** 汇报原因：running / completed / failed / stalled / attention / cancelled /
     * improving / improved / unimprovable / patrol。 */
    reason: string;
    /** 后端 MCP 的原始状态词。 */
    mcpStatus: string;
    /** 结果或错误的正文。 */
    text: string;
    /** 这一轮的执行 id。 */
    runId: string;
    /** local / cloud / remote_device. Empty means an older backend. */
    location?: string;
    /** 后端记录的结束时间（文本）。 */
    finishedAt?: string;
    /** 已经试过几轮改进。 */
    attempts?: number;
    /** 改了什么：一句话，用户看得懂的那种。 */
    summary?: string;
    /** 接下来让任务做什么：改进中那一轮，布宝下的那条命令。 */
    nextStep?: string;
    /** 每一轮改了什么，从早到晚。 */
    history?: string[];
    /** 差在哪：没达标的原因。 */
    gap?: string;
    /** 任务自己的完整回答：用户要的是结果，不是一句摘要。 */
    body?: string;
    /** 布宝自己写的结论：这段结果意味着什么。 */
    conclusion?: string;
    /** 这一轮交付的文件。 */
    attachments?: StewardAttachment[];
    /** 一共交付了多少个（列出来的可能只有前面这些）。 */
    attachmentsTotal?: number;
    /** 文件太多没列全：卡片上得说清楚还剩几个。 */
    attachmentsTruncated?: boolean;
    /** 这是补发的富汇报（结论 + 完整回答 + 产出物）。 */
    enriched?: boolean;
    /** 巡场模式（reason === "patrol"）：observe / suggest / confirm_dispatch。 */
    patrolMode?: string;
    /** 巡场报告里的可确认建议（confirm_dispatch 才有）。 */
    patrolSuggestions?: StewardPatrolSuggestion[];
    /** 到达时间戳（毫秒）。 */
    at: number;
    /** 去重键：任务 + 轮次 + 原因。 */
    key: string;
}

/** 后端 watcher 推来的事件载荷。字段名是后端 emitEvent 的键。 */
interface StewardReportPayload {
    project_path?: unknown;
    name?: unknown;
    reason?: unknown;
    mcp_status?: unknown;
    text?: unknown;
    run_id?: unknown;
    finished_at?: unknown;
    attempts?: unknown;
    summary?: unknown;
    next_step?: unknown;
    history?: unknown;
    gap?: unknown;
    body?: unknown;
    conclusion?: unknown;
    attachments?: unknown;
    attachments_total?: unknown;
    attachments_truncated?: unknown;
    enriched?: unknown;
    patrol_mode?: unknown;
    patrol_suggestions?: unknown;
}

function stewardReportField(value: unknown): string {
    if (typeof value === "string") return value.trim();
    if (typeof value === "number" || typeof value === "boolean") return String(value);
    return "";
}

function stewardReportNumber(value: unknown): number {
    const parsed = Number(value);
    return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

function stewardReportHistory(value: unknown): string[] {
    if (!Array.isArray(value)) return [];
    return value.map((item) => stewardReportField(item)).filter((item) => item !== "");
}

/** 这一轮交付的文件。后端给的是 {name, path, remote?}。 */
function stewardReportAttachments(value: unknown): StewardAttachment[] {
    if (!Array.isArray(value)) return [];
    const out: StewardAttachment[] = [];
    const seen = new Set<string>();
    for (const item of value) {
        if (!item || typeof item !== "object") continue;
        const source = item as { name?: unknown; path?: unknown; remote?: unknown };
        const path = stewardReportField(source.path);
        if (!path) continue;
        const key = path.replace(/\\/g, "/").toLowerCase();
        if (seen.has(key)) continue;
        seen.add(key);
        const name = stewardReportField(source.name) || path.split(/[/\\]/).filter(Boolean).pop() || path;
        out.push({ name, path, remote: source.remote === true });
    }
    return out;
}

/** 巡场报告里的建议清单。读不懂的条目不收：一条缺 id/kind 的建议没法确认。 */
function stewardPatrolSuggestions(value: unknown): StewardPatrolSuggestion[] {
    if (!Array.isArray(value)) return [];
    const out: StewardPatrolSuggestion[] = [];
    for (const item of value) {
        if (!item || typeof item !== "object") continue;
        const source = item as Record<string, unknown>;
        const id = stewardReportField(source.id);
        const kind = stewardReportField(source.kind);
        if (!id || !kind) continue;
        out.push({
            id,
            kind,
            name: stewardReportField(source.name),
            goal: stewardReportField(source.goal) || undefined,
            projectName: stewardReportField(source.project_name) || undefined,
            projectPath: stewardReportField(source.project_path) || undefined,
            taskId: stewardReportField(source.task_id) || undefined,
            taskPath: stewardReportField(source.task_path) || undefined,
            taskName: stewardReportField(source.task_name) || undefined,
            command: stewardReportField(source.command) || undefined,
            status: stewardReportField(source.status) || undefined,
            result: stewardReportField(source.result) || undefined,
            createdAt: stewardReportField(source.created_at) || undefined,
        });
    }
    return out.slice(0, 20);
}

/** 把后端的事件载荷读成一条汇报。
 *
 * 读不出来就返回 null：一条看不懂的汇报不能变成一个空气泡，更不能
 * 在板面上写出一个假的"已完成"。 */
export function parseStewardReport(payload: unknown): StewardReport | null {
    let raw: unknown = payload;
    if (typeof raw === "string") {
        const trimmed = raw.trim();
        if (!trimmed) return null;
        try {
            raw = JSON.parse(trimmed);
        } catch {
            return null;
        }
    }
    if (!raw || typeof raw !== "object") return null;
    const source = raw as StewardReportPayload;
    const projectPath = stewardReportField(source.project_path);
    const reason = stewardReportField(source.reason);
    if (!projectPath || !reason) return null;
    const attachments = stewardReportAttachments(source.attachments);
    const attachmentsTotal = stewardReportNumber(source.attachments_total);
    return {
        projectPath,
        name: stewardReportField(source.name),
        reason,
        mcpStatus: stewardReportField(source.mcp_status),
        text: stewardReportField(source.text),
        runId: stewardReportField(source.run_id),
        finishedAt: stewardReportField(source.finished_at),
        location: stewardReportField((source as { location?: unknown }).location),
        attempts: stewardReportNumber(source.attempts),
        summary: stewardReportField(source.summary),
        nextStep: stewardReportField(source.next_step),
        history: stewardReportHistory(source.history),
        gap: stewardReportField(source.gap),
        body: stewardReportField(source.body),
        conclusion: stewardReportField(source.conclusion),
        attachments,
        attachmentsTotal: attachmentsTotal || attachments.length,
        attachmentsTruncated: source.attachments_truncated === true,
        enriched: source.enriched === true,
        patrolMode: stewardReportField(source.patrol_mode) || undefined,
        patrolSuggestions: stewardPatrolSuggestions(source.patrol_suggestions),
        at: Date.now(),
        key: "",
    };
}

/** 后端汇报对应的板面状态词。running 不改板面：板面本来就是"进行中"。 */
export function stewardReportBoardStatus(reason: string): string {
    switch (reason) {
    case "completed": return "已完成";
    // 改进之后达标了：这轮的结果就是完成。
    case "improved": return "已完成";
    // 改进中：任务真的在重跑，板面回到「进行中」。
    case "improving": return "进行中";
    case "failed": return "需要处理";
    case "stalled": return "需要处理";
    case "attention": return "需要处理";
    // 试过了还是不行：要人去看。
    case "unimprovable": return "需要处理";
    // 重试用完了还是不成：请用户亲自接管。
    case "takeover": return "需要处理";
    case "cancelled": return "已取消";
    default: return "";
    }
}

/** 汇报原因对应的语气。failed/stalled/attention 是真的要人管。 */
export function stewardReportTone(reason: string): "done" | "attention" | "cancelled" | "running" {
    switch (reason) {
    case "completed": return "done";
    case "improved": return "done";
    // 巡场是一次跑完的检查，不是还在跑的活。
    case "patrol": return "done";
    // 改进中：任务还在跑，这一档是过程，不是结局。
    case "improving": return "running";
    case "failed": return "attention";
    case "stalled": return "attention";
    case "attention": return "attention";
    case "unimprovable": return "attention";
    // 重试用完了还是不成：要用户亲自接管。
    case "takeover": return "attention";
    case "cancelled": return "cancelled";
    default: return "running";
    }
}

/** 去重键：任务 + 轮次 + 原因。同一轮同一原因只算一件事。 */
export function stewardReportKey(report: StewardReport): string {
    const path = (report.projectPath || "").trim();
    return path + "|" + report.runId + "|" + report.reason;
}

/** 同一件事的补充：结论、完整回答、产出物。
 *
 * 后端先发状态，再补发富汇报：同一个任务、同一轮、同一个原因。第二条
 * 不是新消息，是第一条的后半截。空的那一边保留原来的值：状态先到，
 * 富汇报后到，谁都不许把对方说的抹掉。 */
function mergeStewardReport(base: StewardReport, next: StewardReport): StewardReport {
    const merged: StewardReport = { ...base };
    if (next.text) merged.text = next.text;
    if (next.body) merged.body = next.body;
    if (next.conclusion) merged.conclusion = next.conclusion;
    if (next.attachments?.length) merged.attachments = next.attachments;
    // 产出物的总数也一起带过来：状态那条没有它，只有富汇报知道一共几个。
    if (next.attachmentsTotal) merged.attachmentsTotal = next.attachmentsTotal;
    if (next.attachmentsTruncated) merged.attachmentsTruncated = next.attachmentsTruncated;
    if (next.summary) merged.summary = next.summary;
    if (next.nextStep) merged.nextStep = next.nextStep;
    if (next.gap) merged.gap = next.gap;
    if (next.history?.length) merged.history = next.history;
    if (next.attempts) merged.attempts = next.attempts;
    if (next.finishedAt) merged.finishedAt = next.finishedAt;
    if (next.enriched) merged.enriched = true;
    if (next.patrolMode) merged.patrolMode = next.patrolMode;
    if (next.patrolSuggestions?.length) merged.patrolSuggestions = next.patrolSuggestions;
    return merged;
}

/** 接住一条汇报。返回 true 表示这是一条新汇报。
 *
 * 落在模块级状态里，不在组件里：工作台关掉时组件不挂载，那段时间的汇报
 * 不能跟着一起没了。
 *
 * 「是不是新的」和「收下它」必须合成一件事：拆成两次调用时，调用顺序就成
 * 了隐式契约 —— 先问后收，顺序一颠倒，未读角标会静默地再也不涨。
 * 同一条汇报被前端重复投递不算新的（后端已按 run+reason 去重过，这里是
 * 第二道保险）；没带任务目录的汇报一律不收。 */
export function acceptStewardReport(report: StewardReport): boolean {
    const path = (report.projectPath || "").trim();
    if (!path) return false;
    const boardStatus = stewardReportBoardStatus(report.reason);
    // 同一轮、同一个原因只留一条。
    const key = stewardReportKey(report);
    const existingIndex = reports.findIndex((item) => item.key === key);
    if (existingIndex >= 0) {
        // 第二条不是新消息，是同一件事的后半截：后端先报状态，再补发结论、
        // 完整回答和产出物。把它并进已经那一条，而不是再报一次。
        const merged = mergeStewardReport(reports[existingIndex], report);
        reports = reports.map((item, index) => (index === existingIndex ? merged : item));
        // 布宝还没开口的那一条也要补上：它开口时说的应该是完整的那份。
        pendingReports = [...pendingReports.filter((item) => item.key !== key), merged].slice(-20);
        notify();
        return false;
    }
    const stored = { ...report, key, at: report.at || Date.now() };
    const next = [...reports, stored];
    // 只留最近的这些，旧的汇报不再占位置。
    reports = next.slice(-20);
    // 还没说出口的攒着，等布宝开口。攒太多就没意义了，只留最近的这些。
    pendingReports = [...pendingReports, stored].slice(-20);
    // 板面上对应的行跟着翻状态。用户看到板面就知道这件事的结局。
    // 一个任务目录可以有好几行（安排、推进……），它们说的是同一件事，
    // 结局也要一样：只翻一行的话，卡片上会留着一行假的"进行中"。
    if (boardStatus) {
        let changed = false;
        const next = tasks.map((task) => {
            if (!sameStewardPath(task.projectPath, path)) return task;
            if (task.status === boardStatus) return task;
            changed = true;
            return { ...task, status: boardStatus };
        });
        if (changed) replaceTasks(next);
    }
    notify();
    return true;
}

/** 后端 watcher 推来的汇报：收下它，返回当前的汇报列表。
 *
 * 只回答「收下了没有」；需要「这是不是新消息」的（侧边栏未读角标）用
 * acceptStewardReport，它一次就把两件事都说了。 */
export function applyStewardReport(report: StewardReport): StewardReport[] {
    acceptStewardReport(report);
    return reports;
}

/** 取走还没说出口的汇报（渲染成工作台里的对话气泡）。 */
export function takeStewardReports(): StewardReport[] {
    if (pendingReports.length === 0) return [];
    const out = pendingReports;
    pendingReports = [];
    return out;
}

/** 还没说出口的汇报有几条。 */
export function pendingStewardReportCount(): number {
    return pendingReports.length;
}

/** 布宝怎么把一次汇报说出来。
 *
 * 这是布宝自己的话，不是系统提示：任务跑完了，是布宝去告诉用户，
 * 而不是让用户自己去任务列表里翻。 */
export function stewardReportStatusSentence(report: { name?: string; reason: string; summary?: string; nextStep?: string; attempts?: number; gap?: string }, lang?: string): string {
    const name = (report.name || "").trim();
    const quoted = name ? localizeText(lang, `"${name}"`, `「${name}」`, `「${name}」`) : "";
    let sentence = "";
    switch (report.reason) {
    case "patrol":
        // 巡场是布宝主动巡了一遍任务：正文里的结论点名了具体任务/项目。
        sentence = localizeText(lang, "I looked over your tasks.", "我把任务巡了一遍。", "我把任務巡了一遍。");
        break;
    case "completed":
        sentence = quoted
            ? localizeText(lang, `${quoted} is done.`, `${quoted}完成了。`, `${quoted}完成了。`)
            : localizeText(lang, "The task is done.", "任务完成了。", "任務完成了。");
        break;
    case "failed":
        sentence = quoted
            ? localizeText(lang, `${quoted} did not succeed.`, `${quoted}没有成功。`, `${quoted}沒有成功。`)
            : localizeText(lang, "The task did not succeed.", "这项任务没有成功。", "這項任務沒有成功。");
        break;
    case "stalled":
        sentence = quoted
            ? localizeText(lang, `${quoted} stopped making progress.`, `${quoted}长时间没有进展，已经停下了。`, `${quoted}長時間沒有進展，已經停下了。`)
            : localizeText(lang, "The task stopped making progress.", "这项任务长时间没有进展，已经停下了。", "這項任務長時間沒有進展，已經停下了。");
        break;
    case "attention":
        sentence = quoted
            ? localizeText(lang, `${quoted} needs you.`, `${quoted}在等你处理。`, `${quoted}在等你處理。`)
            : localizeText(lang, "The task needs you.", "这项任务在等你处理。", "這項任務在等你處理。");
        break;
    case "cancelled":
        sentence = quoted
            ? localizeText(lang, `${quoted} was cancelled.`, `${quoted}已取消。`, `${quoted}已取消。`)
            : localizeText(lang, "The task was cancelled.", "这项任务已取消。", "這項任務已取消。");
        break;
    case "improved": {
        const summary = (report.summary || "").trim();
        const detail = summary
            ? localizeText(
                lang,
                `I changed the command and ran it again — it worked: ${summary}`,
                `我改了命令又跑了一遍，效果好了：${summary}`,
                `我改了命令又跑了一遍，效果好了：${summary}`,
            )
            : localizeText(
                lang,
                "I changed the command and ran it again — it worked.",
                "我改了命令又跑了一遍，效果好了。",
                "我改了命令又跑了一遍，效果好了。",
            );
        const head = quoted
            ? localizeText(lang, `${quoted} is done.`, `${quoted}完成了。`, `${quoted}完成了。`)
            : localizeText(lang, "The task is done.", "任务完成了。", "任務完成了。");
        sentence = head + " " + detail;
        break;
    }
    case "improving": {
        const gap = (report.gap || "").trim();
        // 接下来做什么说的是布宝下的那条命令：裁判那句「改了什么」是写给
        // 改完之后的那一轮的，这一轮改动还没发生。
        const next = (report.nextStep || "").trim();
        const head = quoted
            ? localizeText(lang, `${quoted} is not there yet.`, `${quoted}这一版还没达标。`, `${quoted}這一版還沒達標。`)
            : localizeText(lang, "This task is not there yet.", "这项任务这一版还没达标。", "這項任務這一版還沒達標。");
        const detail = gap
            ? localizeText(lang, `It falls short: ${gap}.`, `还差点意思：${gap}。`, `還差點意思：${gap}。`)
            : localizeText(lang, "It falls short of the requirement.", "这一版还没达到要求。", "這一版還沒達到要求。");
        const retry = localizeText(
            lang,
            "I am having it try again on its own.",
            "我让它自己再改一遍。",
            "我讓它自己再改一遍。",
        );
        const change = next
            ? localizeText(lang, `Here is what I am having it do: ${next}`, `接下来改的是：${next}`, `接下來改的是：${next}`)
            : "";
        sentence = change ? `${head} ${detail} ${retry} ${change}` : `${head} ${detail} ${retry}`;
        break;
    }
    case "unimprovable": {
        const attempts = Math.max(0, Number(report.attempts || 0));
        const gap = (report.gap || report.summary || "").trim();
        const detail = attempts > 0
            ? (gap
                ? localizeText(lang, `I tried ${attempts} times and could not get it there: ${gap}`, `我试了 ${attempts} 次都没能改进：${gap}`, `我試了 ${attempts} 次都沒能改進：${gap}`)
                : localizeText(lang, `I tried ${attempts} times and could not get it there.`, `我试了 ${attempts} 次都没能改进。`, `我試了 ${attempts} 次都沒能改進。`))
            : (gap
                ? localizeText(lang, `I could not improve it: ${gap}`, `我没能改进它：${gap}`, `我沒能改進它：${gap}`)
                : localizeText(lang, "I could not improve it.", "我没能改进它。", "我沒能改進它。"));
        const head = quoted
            ? localizeText(lang, `${quoted} did not get there.`, `${quoted}的结果还是没达标。`, `${quoted}的結果還是沒達標。`)
            : localizeText(lang, "The result did not get there.", "这个任务的结果还是没达标。", "這個任務的結果還是沒達標。");
        sentence = head + " " + detail;
        break;
    }
    case "takeover": {
        const attempts = Math.max(0, Number(report.attempts || 0));
        const detail = attempts > 0
            ? localizeText(
                lang,
                `I retried ${attempts} times and it still did not succeed.`,
                `我重试了 ${attempts} 次，仍然没有成功。`,
                `我重試了 ${attempts} 次，仍然沒有成功。`,
            )
            : localizeText(
                lang,
                "It still did not succeed.",
                "仍然没有成功。",
                "仍然沒有成功。",
            );
        const head = quoted
            ? localizeText(lang, `${quoted} needs you to take over.`, `${quoted}需要你亲自接管。`, `${quoted}需要你親自接管。`)
            : localizeText(lang, "This task needs you to take over.", "这项任务需要你亲自接管。", "這項任務需要你親自接管。");
        sentence = head + " " + detail;
        break;
    }
    default:
        return "";
    }
    return sentence;
}

/** 状态那一句，加上任务自己那一句结果。
 *
 * 归档和语音读的是这一份：先说结局，再把结果接上。 */
export function stewardReportSentence(report: StewardReport, lang?: string): string {
    const sentence = stewardReportStatusSentence(report, lang);
    if (!sentence) return "";
    // 结论优先：那是布宝自己写的人话。结论还在路上（只有状态那一条）时，
    // 先用任务自己那一句结果顶着。
    const detail = (report.conclusion || report.text || "").trim();
    if (!detail) return sentence;
    return sentence + "\n" + detail;
}

/** 这些结局要人管。
 *
 * 完成不在这儿：完成已经有系统托盘气泡（notifyTaskResponseTray），
 * 再来一条应用内提示就是同一件事说两遍。失败、停滞和"在等你"才是
 * 真正会安静下来的那种——不吭声就等于布宝交待完就不管了。 */
export function stewardReportNeedsToast(reason: string): boolean {
    // 改进中（improving）不在这儿：布宝自己在改，不是要人管的事。终局
    // （改好了 / 改不动）自己会来一个要人看的汇报。
    // 巡场（patrol）也不在这里：报告自己落在主对话里，未读角标照现有规则计，
    // 不再多敲一次门（P1-4：不新增推送）。
    if (reason === "patrol") return false;
    return reason === "failed" || reason === "stalled" || reason === "attention" || reason === "unimprovable" || reason === "takeover";
}

/** 应用内提示的语气。 */
export function stewardReportToastType(reason: string): "error" | "warning" {
    // takeover is an error the user has to act on, not a soft nudge.
    if (reason === "takeover") return "error";
    return reason === "attention" ? "warning" : "error";
}

/** 应用内提示的一句话。
 *
 * 它要短：提示是敲门，细节留在工作台的气泡里。 */
export function stewardReportToastText(report: StewardReport, lang?: string): string {
    const name = (report.name || "").trim();
    const quoted = name ? localizeText(lang, `"${name}"`, `「${name}」`, `「${name}」`) : "";
    switch (report.reason) {
    case "failed":
        return quoted
            ? localizeText(lang, `${quoted} failed. Open it to see why.`, `${quoted}失败了，去看看原因。`, `${quoted}失敗了，去看看原因。`)
            : localizeText(lang, "A task failed. Open it to see why.", "有任务失败了，去看看原因。", "有任務失敗了，去看看原因。");
    case "stalled":
        return quoted
            ? localizeText(lang, `${quoted} stopped making progress. Open it to see why.`, `${quoted}长时间没有进展，去看看原因。`, `${quoted}長時間沒有進展，去看看原因。`)
            : localizeText(lang, "A task stopped making progress. Open it to see why.", "有任务长时间没有进展，去看看原因。", "有任務長時間沒有進展，去看看原因。");
    case "attention":
        return quoted
            ? localizeText(lang, `${quoted} is waiting for you.`, `${quoted}在等你处理。`, `${quoted}在等你處理。`)
            : localizeText(lang, "A task is waiting for you.", "有任务在等你处理。", "有任務在等你處理。");
    case "unimprovable":
        return quoted
            ? localizeText(lang, `${quoted} did not get there and I could not improve it. Open it to see why.`, `${quoted}还是没达标，我也没能改进它，去看看原因。`, `${quoted}還是沒達標，我也沒能改進它，去看看原因。`)
            : localizeText(lang, "A task did not get there and I could not improve it. Open it to see why.", "有任务还是没达标，我也没能改进它，去看看原因。", "有任務還是沒達標，我也沒能改進它，去看看原因。");
    case "takeover": {
        const attempts = Math.max(0, Number(report.attempts || 0));
        if (attempts > 0) {
            return quoted
                ? localizeText(lang, `${quoted} still failed after ${attempts} retries. Please take over.`, `${quoted}重试了 ${attempts} 次仍然失败，请你亲自接管。`, `${quoted}重試了 ${attempts} 次仍然失敗，請你親自接管。`)
                : localizeText(lang, `A task still failed after ${attempts} retries. Please take over.`, `有任务重试了 ${attempts} 次仍然失败，请你亲自接管。`, `有任務重試了 ${attempts} 次仍然失敗，請你親自接管。`);
        }
        return quoted
            ? localizeText(lang, `${quoted} still failed. Please take over.`, `${quoted}仍然失败，请你亲自接管。`, `${quoted}仍然失敗，請你親自接管。`)
            : localizeText(lang, "A task still failed. Please take over.", "有任务仍然失败，请你亲自接管。", "有任務仍然失敗，請你親自接管。");
    }
    default:
        return "";
    }
}

export function attachStewardProjectPath(id: string, projectPath: string) {
    replaceTasks(tasks.map((task) => (task.id === id ? { ...task, projectPath } : task)));
}

/** Record that this row is one piece of a bigger assignment, and what that
 * piece produces. The board groups the pieces under the assignment. */
export function attachStewardTaskGroup(id: string, groupName: string, deliverable?: string) {
    const group = (groupName || "").trim();
    const product = (deliverable || "").trim();
    if (!group && !product) return;
    replaceTasks(tasks.map((task) => (
        task.id === id
            ? {
                ...task,
                groupName: group || undefined,
                deliverable: product || undefined,
            }
            : task
    )));
}

/** Drop a board row outright. Only rows that never became a real task
 * (待处理 schedules, 需要处理 create failures) use this; a path row is
 * cancelled through BubaoStopTask instead. */
export function removeStewardTask(id: string) {
    replaceTasks(tasks.filter((task) => task.id !== id));
}

/** Record which model this task really ran on. The board shows it:
 * a pick that fell back must not read as if it were honoured. */
export function attachStewardTaskModel(
    id: string,
    provider: string,
    model: string,
    providerRequested?: string,
    modelRequested?: string,
    fellBack?: boolean,
    fellBackReason?: string,
) {
    // Nothing to say: no pick, no model, no fallback. Leave the row alone
    // instead of writing empty strings over a model it may already carry.
    if (!provider && !model && !fellBack) return;
    replaceTasks(tasks.map((task) => (
        task.id === id
            ? {
                ...task,
                provider: provider || undefined,
                model: model || undefined,
                providerRequested: providerRequested || undefined,
                modelRequested: modelRequested || undefined,
                modelFellBack: fellBack === true ? true : undefined,
                modelFellBackReason: fellBackReason || undefined,
            }
            : task
    )));
}

/** 排队中的任务（P2-1）轮到执行、取消或失败时，后端推来的更新。
 * 前端按 queue_id 找到合成路径那一行，把它切到真实任务路径并翻状态。 */
export interface StewardQueueUpdate {
    queue_id?: string;
    project_path?: string;
    name?: string;
    status?: string;
    failed?: boolean;
    error?: string;
    warning?: string;
    provider?: string;
    model?: string;
    provider_requested?: string;
    model_requested?: string;
    model_fell_back?: boolean;
    model_fell_back_reason?: string;
    permission?: StewardTaskPermission;
    queue_position?: number;
    queue_limit?: number;
    cancelled?: boolean;
}

export function applyStewardQueueUpdate(raw: unknown): boolean {
    if (!raw || typeof raw !== "object") return false;
    const update = raw as StewardQueueUpdate;
    const queueId = String(update.queue_id || "").trim();
    const incomingPath = String(update.project_path || "").trim();
    if (!queueId && !incomingPath) return false;
    const realPath = incomingPath && !/^bubao-queue-/i.test(incomingPath) ? incomingPath : "";
    let changed = false;
    const next = tasks.map((task) => {
        const matches = queueId
            ? sameStewardPath(task.projectPath, queueId)
            : sameStewardPath(task.projectPath, incomingPath);
        if (!matches) return task;
        changed = true;
        const updated: StewardTask = { ...task };
        if (realPath) updated.projectPath = realPath;
        if (update.name && !updated.name) updated.name = String(update.name).trim();
        const status = String(update.status || "").trim().toLowerCase();
        if (status === "running") updated.status = "进行中";
        else if (status === "failed" || update.failed === true) updated.status = "需要处理";
        else if (status === "cancelled" || update.cancelled === true) updated.status = "已取消";
        else if (status === "completed") updated.status = "已完成";
        else if (status === "queued") updated.status = "排队中";
        if (update.provider || update.model || update.model_fell_back === true) {
            updated.provider = update.provider || undefined;
            updated.model = update.model || undefined;
            updated.providerRequested = update.provider_requested || undefined;
            updated.modelRequested = update.model_requested || undefined;
            updated.modelFellBack = update.model_fell_back === true ? true : undefined;
            updated.modelFellBackReason = update.model_fell_back_reason || undefined;
        }
        if (update.permission && typeof update.permission === "object") {
            updated.permission = { ...update.permission };
        }
        return updated;
    });
    if (changed) replaceTasks(next);
    return changed;
}

/** 记下任务实际生效的授权档位快照，板面据此显示档位小标。 */
export function attachStewardTaskPermission(id: string, permission?: StewardTaskPermission | null) {
    if (!permission || typeof permission !== "object") return;
    if (!permission.mode && permission.enforced !== false && !permission.source) return;
    replaceTasks(tasks.map((task) => (
        task.id === id
            ? { ...task, permission: { ...permission } }
            : task
    )));
}

/** 档位小标：任务实际生效的授权档位，或远端执行时的「由远端决定」。 */
export function stewardPermissionLabel(permission: StewardTaskPermission | null | undefined, lang?: string): string {
    if (!permission || typeof permission !== "object") return "";
    if (permission.enforced === false) {
        return localizeText(lang, "Decided remotely", "由远端决定", "由遠端決定");
    }
    switch ((permission.mode || "").toLowerCase()) {
        case "full":
            return localizeText(lang, "Always allow", "始终授权", "始終授權");
        case "workspace":
            return localizeText(lang, "Smart allow", "智能授权", "智慧授權");
        case "request":
            return localizeText(lang, "Ask first", "主动询问", "主動詢問");
        case "":
            return permission.source ? localizeText(lang, "Follow global", "跟随全局", "跟隨全域") : "";
        default:
            return "";
    }
}

export function attachStewardScheduleId(id: string, scheduleId: string) {
    const idText = scheduleId.trim();
    if (!idText) return;
    replaceTasks(tasks.map((task) => (task.id === id ? { ...task, scheduleId: idText } : task)));
}

export function openStewardedTask(id: string): StewardTask | null {
    const found = tasks.find((task) => task.id === id);
    if (!found) return null;
    return { ...found, hostAuthored: false };
}

export function latestStewardTaskWithPath(exceptId?: string): StewardTask | null {
    let best: StewardTask | null = null;
    for (const task of tasks) {
        if (exceptId && task.id === exceptId) continue;
        if (!task.projectPath) continue;
        if (!best || task.recency >= best.recency) best = task;
    }
    return best;
}

export function clipStewardDraft(text: string): string {
    return Array.from(text).slice(0, 8000).join('');
}

export function stewardFileKind(name: string, mime?: string): StewardFileKind {
    if (mime && mime.startsWith('image/')) return 'image';
    if (/\.(png|jpe?g|gif|webp|bmp)$/i.test(name)) return 'image';
    return 'document';
}

/** Prompt text for the task 布宝 creates. Reference files ride here because the
 * create call has no separate files field. Recognized excerpts travel too:
 * a task somewhere else cannot open a local path, but it can read the words
 * 布宝 already recognized. The full original stays on this computer. */
export function stewardCreatePrompt(goal: string, files: StewardFile[], lang?: string): string {
    const body = goal.trim();
    const lines: string[] = [];
    for (const file of files) {
        const name = file.name.trim();
        const path = (file.path || '').trim();
        if (name) lines.push(name);
        if (path && path !== name) lines.push(path);
    }
    const parts: string[] = [];
    if (lines.length > 0) {
        parts.push([
            localizeText(lang, 'Reference files:', '参考文件：', '參考檔案：'),
            ...lines.map((line) => `- ${line}`),
        ].join('\n'));
    }
    const excerpts: string[] = [];
    let budget = 4000;
    for (const file of files) {
        const text = (file.text || '').trim();
        if (!text || budget <= 0) continue;
        const excerpt = clipRunes(text, Math.min(1200, budget));
        if (!excerpt) continue;
        budget -= Array.from(excerpt).length;
        excerpts.push(`- ${file.name.trim() || fileNameFromPromptPath(file.path)}:\n${excerpt}`);
        if (budget <= 0) break;
    }
    if (excerpts.length > 0) {
        parts.push([
            localizeText(
                lang,
                'Excerpts recognized by Bubao (for reference):',
                '布宝识别出的附件内容摘录（供参考）：',
                '布寶識別出的附件內容摘錄（供參考）：',
            ),
            ...excerpts,
        ].join('\n'));
    }
    if (parts.length === 0) return body;
    const block = parts.join('\n\n');
    return body ? `${body}\n\n${block}` : block;
}


/** The host sentence for a breakdown. It names the assignment the operator
 * gave and the pieces it was split into — never a form letter. */
export function stewardBreakdownReply(assignment: string, pieces: StewardSubtask[], lang?: string): string {
    const names = stewardPieceNames(pieces, lang);
    const whole = (assignment || "").trim();
    return localizeText(
        lang,
        `I broke "${whole}" into ${pieces.length} pieces: ${names}. Each one gets its own task and reports on its own.`,
        `「${whole}」我拆成了 ${pieces.length} 件：${names}。每件各建一个任务，各自汇报。`,
        `「${whole}」我拆成了 ${pieces.length} 件：${names}。每件各建一個任務，各自匯報。`,
    );
}

/** The question the confirm gate asks. The operator reads this one, so it
 * names the assignment and the pieces, and asks plainly. */
export function stewardBreakdownQuestion(assignment: string, pieces: StewardSubtask[], lang?: string): string {
    const names = stewardPieceNames(pieces, lang);
    const whole = (assignment || "").trim();
    return localizeText(
        lang,
        `Break "${whole}" into ${pieces.length} pieces (${names}) and run them?`,
        `「${whole}」拆成 ${pieces.length} 件（${names}），就这么办？`,
        `「${whole}」拆成 ${pieces.length} 件（${names}），就這麼辦？`,
    );
}

/** What 布宝 says once the pieces are on their way. */
export function stewardBreakdownStartedReply(assignment: string, count: number, lang?: string): string {
    const whole = (assignment || "").trim();
    return localizeText(
        lang,
        `"${whole}" is now ${count} tasks. Each one reports on its own.`,
        `「${whole}」现在是 ${count} 个任务，每个各自汇报。`,
        `「${whole}」現在是 ${count} 個任務，每個各自匯報。`,
    );
}

/**
 * 调度那一轮：**宿主**的一句话 —— 调查到了什么，据此要做什么。
 *
 * 它点的是具体的事：调查了哪几件、要开什么、要改哪一件。空壳（「我看了下
 * 任务」）读起来就是模板，用户一眼就认得出来。
 *
 * 只调查不安排也是答案：没有要开的活也没有要改的活，就把实情说清楚。
 */
export function stewardDispatchReply(plan: StewardDispatchPlan, lang?: string): string {
    const count = plan.survey.length;
    const findings = plan.findings.map((finding) => (finding.note || "").trim()).filter((note) => !!note);
    const newNames = plan.newTasks.map((task) => (task.name || "").trim()).filter((name) => !!name);
    const adjustNames = plan.adjustments.map((adjustment) => (adjustment.task || "").trim()).filter((name) => !!name);
    if (!newNames.length && !adjustNames.length) {
        // 判断不出来，或者确实没有要安排的：把实情说清楚，别装懂。
        const detail = findings.length ? findings.join("；") : stewardDispatchSurveySummary(plan, lang);
        if (!detail) {
            return localizeText(
                lang,
                "I looked at the board but there was nothing to arrange.",
                "我看过板面了，眼下没有要安排的事。",
                "我看過板面了，眼下沒有要安排的事。",
            );
        }
        return localizeText(
            lang,
            `I looked at ${count} pieces of work: ${detail}. Nothing to open or change for now — tell me the direction and I will act on it.`,
            `我把这 ${count} 件查了一遍：${detail}。眼下没有要新开的活，也没有要改的 —— 你给个方向，我照着办。`,
            `我把这 ${count} 件查了一遍：${detail}。眼下沒有要新開的活，也沒有要改的 —— 你給個方向，我照著辦。`,
        );
    }
    const parts: string[] = [];
    if (newNames.length) {
        parts.push(localizeText(
            lang,
            `open ${newNames.length} new (${newNames.join(", ")})`,
            `新开 ${newNames.length} 件（${newNames.join("、")}）`,
            `新開 ${newNames.length} 件（${newNames.join("、")}）`,
        ));
    }
    if (adjustNames.length) {
        parts.push(localizeText(
            lang,
            `change ${adjustNames.length} (${adjustNames.join(", ")})`,
            `调整 ${adjustNames.length} 件（${adjustNames.join("、")}）`,
            `調整 ${adjustNames.length} 件（${adjustNames.join("、")}）`,
        ));
    }
    const detail = findings.length ? findings.join("；") : stewardDispatchSurveySummary(plan, lang);
    return localizeText(
        lang,
        `I looked at ${count} pieces of work: ${detail}. On that basis: ${parts.join(" and ")}.`,
        `我把这 ${count} 件查了一遍：${detail}。据此：${parts.join("、")}。`,
        `我把这 ${count} 件查了一遍：${detail}。據此：${parts.join("、")}。`,
    );
}

/** 调查到的那几件，一句一句说出来：名字和它现在的状态。 */
export function stewardDispatchSurveySummary(plan: StewardDispatchPlan, lang?: string): string {
    const lines = plan.survey
        .map((row) => {
            const name = (row.label || row.name || "").trim();
            if (!name) return "";
            const status = stewardDispatchStatusWord(row.status, lang);
            return status ? `${name}（${status}）` : name;
        })
        .filter((line) => !!line);
    return lines.join("、");
}

/** 状态词：布宝的词就是嘴上说的词。 */
function stewardDispatchStatusWord(status: string, lang?: string): string {
    switch ((status || "").trim()) {
        case "running":
            return localizeText(lang, "running", "进行中", "進行中");
        case "queued":
            return localizeText(lang, "queued", "排队中", "排隊中");
        case "waiting":
            return localizeText(lang, "waiting", "待确认", "待確認");
        case "paused":
            return localizeText(lang, "paused", "已暂停", "已暫停");
        case "completed":
            return localizeText(lang, "done", "已完成", "已完成");
        case "failed":
            return localizeText(lang, "failed", "需要处理", "需要處理");
        case "cancelled":
            return localizeText(lang, "cancelled", "已取消", "已取消");
        default:
            return "";
    }
}

/** 确认门问的那一句：用户得看见自己点头的是什么。 */
export function stewardDispatchQuestion(plan: StewardDispatchPlan, lang?: string): string {
    const newNames = plan.newTasks.map((task) => (task.name || "").trim()).filter((name) => !!name);
    const adjustNames = plan.adjustments.map((adjustment) => (adjustment.task || "").trim()).filter((name) => !!name);
    const parts: string[] = [];
    if (newNames.length) {
        parts.push(localizeText(
            lang,
            `open ${newNames.length} new (${newNames.join(", ")})`,
            `新开 ${newNames.length} 件（${newNames.join("、")}）`,
            `新開 ${newNames.length} 件（${newNames.join("、")}）`,
        ));
    }
    if (adjustNames.length) {
        parts.push(localizeText(
            lang,
            `change ${adjustNames.length} (${adjustNames.join(", ")})`,
            `调整 ${adjustNames.length} 件（${adjustNames.join("、")}）`,
            `調整 ${adjustNames.length} 件（${adjustNames.join("、")}）`,
        ));
    }
    return localizeText(
        lang,
        `Go ahead with this: ${parts.join(" and ")}?`,
        `照这个安排办吗：${parts.join("、")}？`,
        `照這個安排辦嗎：${parts.join("、")}？`,
    );
}

/** 派完活之后布宝说的那一句。 */
export function stewardDispatchStartedReply(
    opened: number,
    adjusted: number,
    lang?: string,
    failed: readonly string[] = [],
): string {
    const base = localizeText(
        lang,
        `On their way: ${opened} new task(s), ${adjusted} existing one(s) adjusted. Each reports on its own.`,
        `安排下去了：新开 ${opened} 件，调整 ${adjusted} 件，各自带自己的汇报。`,
        `安排下去了：新開 ${opened} 件，調整 ${adjusted} 件，各自带自己的匯報。`,
    );
    const names = failed.map((name) => (name || "").trim()).filter((name) => !!name);
    if (!names.length) return base;
    // 没送进去的那几件必须明说：用户点的是头，这件事却没送进去。
    return localizeText(
        lang,
        `${base} Not delivered: ${names.join(", ")}.`,
        `${base} 没送进去的：${names.join("、")}。`,
        `${base} 沒送進去的：${names.join("、")}。`,
    );
}

/**
 * 调度新开的那一件的提示：带着操作者当初那句话。
 *
 * 拆解出来的每一件都带着整句交待（stewardPiecePrompt），这里也一样 ——
 * 只把模型写的那一句交给新活，它就不知道用户到底要什么。
 */
export function stewardDispatchTaskPrompt(goal: string, request: string, lang?: string): string {
    const whole = (request || "").trim();
    const part = (goal || "").trim();
    if (!whole) return part;
    if (!part) return whole;
    return localizeText(
        lang,
        `The operator's words: ${whole}\n\nYour part of it: ${part}`,
        `操作者的话：${whole}\n\n你负责的这一件：${part}`,
        `操作者的話：${whole}\n\n你負責的這一件：${part}`,
    );
}

/** The prompt one piece of a broken-down assignment gets.
 *
 * Every piece carries the original assignment, so the pieces build on the
 * same material. 布宝 does not assemble that material itself: the task
 * produces its own deliverable. */
export function stewardPiecePrompt(piece: StewardSubtask, assignment: string, lang?: string): string {
    const lines: string[] = [];
    const whole = (assignment || "").trim();
    if (whole) {
        lines.push(localizeText(
            lang,
            `The whole assignment: ${whole}`,
            `这件活的整体交待：${whole}`,
            `這件活的整體交待：${whole}`,
        ));
    }
    lines.push(localizeText(
        lang,
        `Your part of it: ${(piece.goal || "").trim()}`,
        `你负责的这一件：${(piece.goal || "").trim()}`,
        `你負責的這一件：${(piece.goal || "").trim()}`,
    ));
    const product = (piece.deliverable || "").trim();
    if (product) {
        lines.push(localizeText(
            lang,
            `What to produce: ${product}`,
            `这一件要交出：${product}`,
            `這一件要交出：${product}`,
        ));
    }
    return lines.join("\n");
}

/** The piece names, as one list. */
function stewardPieceNames(pieces: StewardSubtask[], lang?: string): string {
    const separator = (lang || "").toLowerCase().startsWith("zh") ? "、" : ", ";
    return pieces
        .map((piece) => (piece.name || "").trim())
        .filter((name) => name !== "")
        .join(separator);
}

function fileNameFromPromptPath(path?: string): string {
    const trimmed = (path || '').trim().replace(/[\\/]+$/, '');
    if (!trimmed) return '';
    const slash = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
    return slash >= 0 ? trimmed.slice(slash + 1) : trimmed;
}

function stewardPathKey(value?: string): string {
    return (value || '').trim().replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
}

export function sameStewardPath(left?: string, right?: string): boolean {
    const a = stewardPathKey(left);
    const b = stewardPathKey(right);
    return a !== '' && a === b;
}

export function stewardPathIsLive(projectPath: string | undefined, livePaths: readonly string[]): boolean {
    return livePaths.some((path) => sameStewardPath(path, projectPath));
}

export function holdStewardFinishUntilLive(projectPath: string): void {
    const key = stewardPathKey(projectPath);
    if (key) resumeFinishHold.add(key);
}

export function releaseStewardFinishHold(projectPath: string): void {
    resumeFinishHold.delete(stewardPathKey(projectPath));
}

export function stewardFinishHeldUntilLive(projectPath: string): boolean {
    return resumeFinishHold.has(stewardPathKey(projectPath));
}

const FINISHED_STATUS = /^(complete|completed|finish|finished|success|succeeded|done|passed|已完成)$/i;

/** True when a catalog row is finished the same way the task list treats it.
 * A confirm gate, a review phase, and a failure phase stay open: the list
 * files review as pending and a failure as other, before it trusts leftover
 * output. A finished status word still wins, including when the phase text
 * mentions review or fail. */
export function catalogTaskLooksFinished(item: {
    status?: string;
    active_workflow?: { status?: string; phase?: string; pending_review?: boolean } | null;
    has_output?: boolean;
}): boolean {
    const status = String(item.active_workflow?.status || item.status || '').trim();
    if (FINISHED_STATUS.test(status)) return true;
    const raw = `${item.active_workflow?.status || ''} ${item.active_workflow?.phase || ''}`.toLowerCase();
    if (/(running|execut|active|processing|paused|pause|pending|fail|error|blocked|取消|暂停|失败|错误|阻塞)/.test(raw)) return false;
    if (item.active_workflow?.pending_review) return false;
    if (/(review|confirm|approval|待)/.test(raw)) return false;
    if (/(complete|finish|success|done|已完成)/.test(raw)) return true;
    return item.has_output === true && status === '';
}

/** True when the catalog status word is the terminal cancel enum.
 * The task list files `cancelled` / `canceled` before it reads the phase,
 * so a leftover execute, running, or review phase does not keep the task open.
 * A live run is decided by the caller, not here. */
export function catalogTaskLooksCancelled(item: {
    status?: string;
    active_workflow?: { status?: string } | null;
}): boolean {
    const statusWord = String(item.active_workflow?.status || item.status || '').trim().toLowerCase();
    return statusWord === 'cancelled' || statusWord === 'canceled';
}

/** True when the catalog status word is a failure.
 * The task list files that word before it reads the phase, so a leftover
 * execute or running phase does not keep the task open. A phase that only
 * mentions 失败 does not count: the status word is the signal. */
export function catalogTaskLooksFailed(item: {
    status?: string;
    active_workflow?: { status?: string } | null;
}): boolean {
    const statusWord = String(item.active_workflow?.status || item.status || '').trim().toLowerCase();
    return /(fail|error|blocked|失败|错误|阻塞)/.test(statusWord);
}

export interface ResumeTarget {
    name: string;
    projectPath: string;
    status: string;
    /** Short human phase from the catalog, when that field is one. */
    standing?: string;
    /** Set for schedule rows: continuing means ResumeScheduledTask, not a
     * task command (a schedule row has no project path to command). */
    scheduleId?: string;
}

export interface ResumeCatalogRow {
    name?: string;
    project_path?: string;
    status?: string;
    has_output?: boolean;
    active_workflow?: { status?: string; phase?: string; pending_review?: boolean } | null;
    last_activity?: string;
}

const OPEN_BOARD_STATUS = new Set(['进行中', '待处理', '已暂停', '需要处理']);

/** A request to keep going on work that is already open, not a new task. */
export function resumeUtterance(text: string): boolean {
    const trimmed = text.trim();
    if (/继续推进|接着推进/.test(trimmed)) return true;
    if (/推进/.test(trimmed) && /未完成/.test(trimmed)) return true;
    if (/\bcontinue\b/i.test(trimmed) && /\bunfinished\b/i.test(trimmed)) return true;
    // Same bar in English: an explicit "continue" aimed at open work.
    if (/\bcontinue\b/i.test(trimmed) && /\btask\b|\bwork\b/i.test(trimmed)) return true;
    return false;
}

const ZH_COUNT: Record<string, number> = {
    一: 1, 两: 2, 二: 2, 三: 3, 四: 4, 五: 5, 六: 6, 七: 7, 八: 8, 九: 9, 十: 10,
};

/** How many open tasks this sentence names. Unnumbered requests take three.
 * 「一个」 is one. A trailing 一 after 十 stays unnumbered, so 「十一个」
 * does not collapse to a single task. */
const EN_COUNT: Record<string, number> = {
    one: 1, two: 2, three: 3, four: 4, five: 5,
    six: 6, seven: 7, eight: 8, nine: 9, ten: 10,
};

export function resumeLimit(text: string): number {
    const match = text.match(/([0-9]{1,2}|[两二三四五六七八九十])\s*个/) || text.match(/(?<!十)(一)\s*个/);
    if (!match) {
        // English counts: 「continue one task」 continues one, not the
        // default three. 「a single」 reads as one as well.
        const en = text.match(/\b(one|two|three|four|five|six|seven|eight|nine|ten)\b/i)
            || text.match(/\ba single\b/i);
        if (!en) return 3;
        if (/\ba single\b/i.test(en[0])) return 1;
        return EN_COUNT[en[1].toLowerCase()] ?? 3;
    }
    const raw = match[1];
    const count = /^\d+$/.test(raw) ? Number(raw) : ZH_COUNT[raw];
    if (!count || count < 1 || count > 20) return 3;
    return count;
}

function catalogOpenStatus(item: ResumeCatalogRow, live = false): string {
    // A live run stays open even when the catalog only remembers earlier output.
    if (live) return '进行中';
    // Terminal cancel wins over a stale execute/review phase and over leftover output.
    if (catalogTaskLooksCancelled(item)) return '';
    if (catalogTaskLooksFinished(item)) return '';
    // A failure status word is closed even when the phase still says execute.
    // The board pill stays as it is; only this resume reading treats the word as terminal.
    if (catalogTaskLooksFailed(item)) return '';
    const raw = `${item.active_workflow?.status || ''} ${item.active_workflow?.phase || ''} ${item.status || ''}`.toLowerCase();
    const statusWord = String(item.active_workflow?.status || item.status || '').trim().toLowerCase();
    if (/^(paused|pause|已暂停|暂停|暫停)$/.test(statusWord)) return '已暂停';
    // The list files an interrupted run as pending, beside the confirm gate.
    if (statusWord === 'interrupted') return '待处理';
    if (/(paused|pause|已暂停|暂停|暫停)/.test(raw)) return '已暂停';
    // The confirm gate stays pending even when the status word is still active.
    if (item.active_workflow?.pending_review) return '待处理';
    if (/(running|execut|active|processing|进行中)/.test(raw)) return '进行中';
    if (/(pending|待处理|需要处理)/.test(raw) || /(review|confirm|approval|待)/.test(raw)) return '待处理';
    return '';
}

const MACHINE_STANDING = new Set([
    'running', 'pending', 'paused', 'pause', 'execute', 'plan', 'active',
    'processing', 'implementation', 'review', 'completed', 'complete',
    'finished', 'failed', 'failure', 'idle', 'cancelled', 'canceled',
    'success', 'done', 'coding', 'chat', 'error', 'blocked', 'queued',
]);

/** A catalog phase is a place-name only when a person could read it as one.
 * Machine ids and paths stay out of the reply. */
export function stewardStanding(phase?: string): string {
    const value = (phase || '').trim();
    if (!value || /[\\/]/.test(value)) return '';
    if (Array.from(value).length > 16) return '';
    if (!/[\u4e00-\u9fff]/.test(value)) return '';
    if (/^(进行中|排队中|已暂停|待处理|需要处理|已完成|已取消|排隊中|暫停)$/.test(value)) return '';
    const folded = value.replace(/[\s_-]+/g, '').toLowerCase();
    if (MACHINE_STANDING.has(folded)) return '';
    return value;
}

function rememberPath(seen: Set<string>, projectPath: string): boolean {
    const key = stewardPathKey(projectPath);
    if (!key || seen.has(key)) return false;
    seen.add(key);
    return true;
}

/** Open steward rows first, then catalog rows that are still running or paused. */
export function unfinishedResumeTargets(
    board: readonly StewardTask[],
    catalog: readonly ResumeCatalogRow[],
    limit: number,
    livePaths: readonly string[] = [],
): ResumeTarget[] {
    const cap = limit > 0 ? limit : 3;
    const seen = new Set<string>();
    const seenSchedules = new Set<string>();
    const out: ResumeTarget[] = [];
    // Schedule rows have no project path; continuing them means resuming
    // their scheduler entry, so they count as open work too.
    const boardOpen = board
        .filter((task) => OPEN_BOARD_STATUS.has(task.status) && (task.projectPath.trim() || task.scheduleId))
        .sort((a, b) => b.recency - a.recency);
    for (const task of boardOpen) {
        if (out.length >= cap) break;
        if (!task.projectPath.trim()) {
            if (!task.scheduleId || seenSchedules.has(task.scheduleId)) continue;
            seenSchedules.add(task.scheduleId);
            out.push({ name: (task.name || task.goal).trim(), projectPath: '', status: task.status, scheduleId: task.scheduleId });
            continue;
        }
        const twin = catalog.find((item) => sameStewardPath(item.project_path, task.projectPath));
        // The pill can still say 进行中. A failure status word is not work to arrange,
        // unless that path is live right now.
        if (twin && catalogTaskLooksFailed(twin) && !stewardPathIsLive(task.projectPath, livePaths)) continue;
        if (!rememberPath(seen, task.projectPath)) continue;
        out.push({ name: (task.name || task.goal).trim(), projectPath: task.projectPath.trim(), status: task.status, scheduleId: task.scheduleId });
    }
    const catalogOpen = catalog
        .map((item) => ({ item, status: catalogOpenStatus(item, stewardPathIsLive(item.project_path, livePaths)) }))
        .filter((row) => row.status && (row.item.project_path || '').trim() && (row.item.name || '').trim())
        .sort((a, b) => (Date.parse(b.item.last_activity || '') || 0) - (Date.parse(a.item.last_activity || '') || 0));
    for (const row of catalogOpen) {
        if (out.length >= cap) break;
        const projectPath = (row.item.project_path || '').trim();
        if (!rememberPath(seen, projectPath)) continue;
        out.push({
            name: (row.item.name || '').trim(),
            projectPath,
            status: row.status,
            standing: stewardStanding(row.item.active_workflow?.phase),
        });
    }
    return out;
}

function resumeStandingLine(target: ResumeTarget, lang?: string): string {
    const line = localizeText(
        lang,
        `"${target.name}" is now ${target.status}`,
        `「${target.name}」现在是${target.status}`,
        `「${target.name}」現在是${target.status}`,
    );
    const where = (target.standing || '').trim();
    const at = localizeText(lang, `, waiting at ${where}`, `，停在${where}`, `，停在${where}`);
    return where ? `${line}${at}` : line;
}

export function resumeReply(targets: readonly ResumeTarget[], lang?: string): string {
    if (targets.length === 0) {
        return localizeText(
            lang,
            'There is no unfinished task to pick up right now; say what you want next and I will put it on a task.',
            '现在没有未完成的任务可以接着推 —— 先给我一个方向，或者说一句要做什么。',
            '現在沒有未完成的任務可以接著推 —— 先給我一個方向，或者說一句要做什麼。',
        );
    }
    const named = targets.map((target) => resumeStandingLine(target, lang)).join('\n');
    return localizeText(
        lang,
        `These tasks keep going:\n${named}\nThe work itself stays inside them; I only keep them moving.`,
        `这几个任务我接着往下推：\n${named}\n具体的事还是它们自己做，我只管催到位。`,
        `這幾個任務我接著往下推：\n${named}\n具體的事還是它們自己做，我只管催到位。`,
    );
}

/** Mark the resumed rows 进行中. Catalog tasks that were not on the board join it under their own name. */
export function noteResumedTasks(targets: readonly ResumeTarget[]): void {
    if (targets.length === 0) return;
    let changed = false;
    const next = tasks.map((task) => {
        const hit = targets.some((target) => sameStewardPath(target.projectPath, task.projectPath));
        if (!hit || task.status === '已完成' || task.status === '已取消' || task.status === '进行中') return task;
        changed = true;
        return { ...task, status: '进行中' };
    });
    const added: StewardTask[] = [];
    for (const target of targets) {
        // A schedule target continues its own row in place (the caller flips
        // it back to 待处理). The path-based known check cannot see it — a
        // schedule has no project path — so it must not be re-added here.
        if (target.scheduleId && !target.projectPath) continue;
        const known = next.some((task) => sameStewardPath(task.projectPath, target.projectPath))
            || added.some((task) => sameStewardPath(task.projectPath, target.projectPath));
        if (known) continue;
        added.push({
            id: `bubao-${++seq}`,
            name: target.name,
            goal: target.name,
            status: '进行中',
            recency: Date.now(),
            hostAuthored: false,
            referenceFiles: [],
            projectPath: target.projectPath,
        });
    }
    if (!changed && added.length === 0) return;
    replaceTasks([...next, ...added]);
}

export function stewardSessionKey(projectPath: string): string {
    const path = projectPath.trim();
    if (!path) return '';
    return `desktop-user:${path}`;
}

function newestWithStatus(status: string): StewardTask | null {
    let best: StewardTask | null = null;
    for (const task of tasks) {
        if (task.status !== status) continue;
        if (!best || task.recency >= best.recency) best = task;
    }
    return best;
}

/** Pause the work that is already on the board. A running row wins over a
 * newer schedule that is only waiting, so the live task does not stay 进行中. */
export function pauseExistingStewardTask(): StewardTask | null {
    const victim = newestWithStatus('进行中') || newestWithStatus('待处理');
    if (!victim) return null;
    const next = { ...victim, status: '已暂停' };
    replaceTasks(tasks.map((task) => (task.id === victim.id ? next : task)));
    return next;
}

/** The repeat gap the operator asked for, in minutes. 「每10分钟」→ 10,
 * 「每小时」→ 60, 「每2小时」→ 120, 「每隔3天」→ 4320. Seconds round up to
 * one minute: the scheduler's grid is minute-grained. Undefined means the
 * sentence named no interval. */
export function parseIntervalMinutes(text: string): number | undefined {
    const body = (text || '').trim();
    if (!body) return undefined;
    const halfHour = body.match(/每\s*半\s*(?:个)?\s*(?:小时|小時)/) || /\bevery half (?:an )?hour\b/i.test(body) ? 30 : 0;
    if (halfHour) return halfHour;
    const patterns: Array<[RegExp, number]> = [
        [/每\s*隔?\s*(\d+)\s*分钟/g, 1],
        [/每\s*隔?\s*(\d+)\s*分鐘/g, 1],
        [/每\s*隔?\s*(\d+)\s*(?:小时|小時|时|時)/g, 60],
        [/每\s*隔?\s*(\d+)\s*天/g, 1440],
        // Seconds live on the minute grid too: 每30秒 rounds up to 1 分钟.
        [/每\s*隔?\s*(\d+)\s*秒/g, 1 / 60],
        [/\bevery\s+(\d+)\s*(?:minutes?|mins?)\b/gi, 1],
        [/\bevery\s+(\d+)\s*(?:hours?|hrs?)\b/gi, 60],
        [/\bevery\s+(\d+)\s*days?\b/gi, 1440],
    ];
    let best: number | undefined;
    for (const [pattern, unit] of patterns) {
        pattern.lastIndex = 0;
        let match: RegExpExecArray | null;
        while ((match = pattern.exec(body)) !== null) {
            const value = Number(match[1]);
            if (!Number.isFinite(value) || value <= 0) continue;
            let minutes = Math.round(value * unit);
            // A sub-minute ask (每30秒) still repeats on the minute grid.
            if (minutes < 1) minutes = 1;
            if (best === undefined || minutes < best) best = minutes;
        }
    }
    if (best === undefined) {
        if (/每小时|每小時|every hour\b/i.test(body)) return 60;
        if (/每分钟|每分鐘|every minute\b/i.test(body)) return 1;
        return undefined;
    }
    // One week of minutes is as long as a repeat gap gets; beyond that the
    // sentence is prose, not a schedule.
    if (best > 7 * 24 * 60) return undefined;
    return best;
}

function clipRunes(text: string, max: number): string {
    return Array.from(text).slice(0, max).join('');
}

function taskNameFromGoal(goal: string, lang?: string): string {
    const line = (goal.split(/\r?\n/)[0] || '').trim();
    if (!line) return localizeText(lang, 'New task', '新任务', '新任務');
    return clipRunes(line, 40);
}

function parseClock(text: string): { hour?: number; minute?: number } {
    const clock = text.match(/(\d{1,2}):(\d{2})/) || text.match(/(\d{1,2})点(?:(\d{1,2})分)?/);
    if (clock) {
        const hour = Number(clock[1]);
        const minute = clock[2] == null || clock[2] === '' ? 0 : Number(clock[2]);
        if (!Number.isFinite(hour) || !Number.isFinite(minute) || hour > 23 || minute > 59) return {};
        return { hour, minute };
    }
    // English am/pm: "8:30 pm" → 20:30, "9 am" → 9, "12 am" → 0, "12 pm" → 12.
    const meridiem = text.match(/(\d{1,2})(?::(\d{2}))?\s*(am|pm)\b/i);
    if (meridiem) {
        let hour = Number(meridiem[1]);
        const minute = meridiem[2] == null ? 0 : Number(meridiem[2]);
        const pm = /pm/i.test(meridiem[3]);
        if (!Number.isFinite(hour) || !Number.isFinite(minute) || hour < 1 || hour > 12 || minute > 59) return {};
        if (pm && hour !== 12) hour += 12;
        if (!pm && hour === 12) hour = 0;
        return { hour, minute };
    }
    return {};
}

/** The operator asks for the task to be better, not for a new task.
 * "改进这个任务" is about the task that is already there. "优化代码" is
 * not: that is work in its own right, so it stays a create_task. */
function isImproveUtterance(text: string): boolean {
    if (/再试一次|再試一次|再改一次|再来一次|再來一次|重做|\bimprove\b|\brefine\b|\bredo\b/i.test(text)) return true;
    if (/改进|改進|再优化|再優化/.test(text) && /任务|任務|结果|結果|方案|它|这个|這個|那个|那個/.test(text)) return true;
    return false;
}

function isCommandUtterance(text: string): boolean {
    if (/发命令|发一条命令/.test(text)) return true;
    if (/^命令[:：\s]/.test(text)) return true;
    if (/\bsend command\b/i.test(text)) return true;
    return false;
}

function domainVerb(text: string): boolean {
    return /写代码|改文件|\bshell\b|\bssh\b|\bshop\b/i.test(text);
}

/** 问质量：「怎么样」「怎样」「如何」。
 *
 * 这句话可能是在问天气（「上海天气怎么样」），也可能在问一件已经在跑的
 * 活。只有布宝手上真有这件事，它才算状态问句；没有的话，它就是一句要
 * 新活的话（查天气）。 */
const GENERIC_ASK_PATTERN = /怎么样|怎样|咋样|结果如何|how\s+(is|are|did)|what('s|\s+is)\s+the\s+(status|progress)|\bstatus\b|\bprogress\b/i;

/** 问进度：中文把问进度放在句尾（「游戏开发得怎么样了」「做完了吗」）。
 * 英文问句语序自由，整句一起看。 */
const PROGRESS_ASK_TAILS: readonly RegExp[] = [
    /怎么样了$/, /怎样了$/, /咋样了$/,
    /好了[吗嘛没]*$/, /完[了吗嘛没]*$/, /完成[了吗嘛没]*$/, /做完[了吗嘛没]*$/,
    /跑完[了吗嘛没]*$/, /写完[了吗嘛没]*$/, /结束[了吗嘛没]*$/,
    /搞定[吗嘛没]*$/, /弄好[吗嘛没]*$/,
    /(进展|进度|情况|状态|结果)(如何|怎样|怎么样)$/,
    // 「结果呢」「结果出来了吗」问的是那一轮做出来的东西：「天气任务的
    // 结果呢？」不是在要一件新活，是在问已经跑过的那一件。语气词是必需
    // 的 —— 光秃秃一个「结果」（「把结果发我」）是要东西，不是问状态。
    /结果(?:出来|出來)?(?:了)?[吗嘛么呢]$/,
    // 「任务什么进度」问的是那件活的进度，不是又一件新活。
    /什么(进展|进度|情况|状态)$/,
    // 「到哪了 / 到哪一步了」「进度呢」：同样是在问那件活干到哪儿了。
    // 少了这几句，「deepseek部署进度呢？」「部署到哪了？」会被 /部署/ 抢成命令。
    /到哪(?:一)?步?了$/, /(?:进展|进度|情况|状态|结果)呢$/,
    /在干[什什]么$/, /在做什么$/,
    /还在[跑做干写]$/,
    /(还没|尚未)(做?完|好|成?功)$/,
];

const EN_PROGRESS_ASK = /^how\s+(is|are|was|were|did)\b.*\b(going|done|finished)\b|^how'?s\s+(it|the\s+\w+)\s+(going|done|finished)\b|^(what'?s|what\s+is)\s+the\s+(status|progress)\s+of\b|^is\s+it\s+(done|finished|still\s+running)\b|^has\s+(it|the\s+\w+)\s+(finished|been\s+done)\b|^any\s+update\s+(on|about)\b|^how\s+did\s+it\s+go\b|^how\s+far\s+along\s+(is|are|was|were)\b/i;

/** 「帮我把报告写完了吗」是要活，不是问状态。句尾那个「吗」不算数 ——
 * 前面那句才是它真正的身份。
 *
 * 「帮我把…写完」是要布宝去写；「帮我看看…写完了吗」是要布宝去看状态 ——
 * 一个是「把」字句，一个是「看看」，这里分的就是这个。 */
const REQUEST_PREFIX_PATTERN = /(帮我|替我|给我|麻烦|请)\s*(?:把|将)\s*[^，。？！]{0,12}?(写|做|跑|改|整理|生成|编译|测试|部署|搞定|完成|做完|建|创建|画|处理)|(帮我|替我|给我|麻烦|请)\s*(写完|做完|搞完|弄好|整理完|生成完|改完|写好|处理好)/;

/** Cues that make the sentence a handout even though a status word rode
 * along. 「做个任务查天气」 is new work; 「取消那个任务」 acts on it.
 *
 * 这些词只在句子不是在问进度/问已知那件活的状态时才否决 —— 「deepseek部署
 * 怎样了？」里的「部署」是被问那件事的名字，不是命令（见 isStatusQueryUtterance）。 */
const NOT_STATUS_PATTERN = /建[个一]|创建|新建|开[个一]|来[个一]|写[个一]|做[个一]|跑[个一]|排[个一]|再试|再跑|再做|再写|再来|重做|重跑|重来|重新|删除|取消|暂停|停止|先停|别做|别跑|命令|密钥|部署|花钱|支付|定时|每天|每晚|每周|每月|每隔|发[我给到]|导出|分享/i;

/** 明说要新开一件任务（「帮我做个任务查一下部署状态」「建个任务盯着部署进度」）：
 * 这是派活，不是状态问句；句子里提到的「部署/删除/进度」不能把它抢成动作意图。 */
const NEW_TASK_PATTERN =
    /^(?:请|麻烦|帮我|给我|替我|帮忙)?\s*(?:建|创建|新建|开|做|写|跑|排|来)\s*(?:[0-9０-９]+|[一二三四五六七八九十两几])?\s*[个一件项]\s*(?:任务|工作项|活儿)/;

/** The sentence points at work that already exists: the word 任务 itself, a
 * 「刚才/上次」 referent, or an existing board row's name in the sentence. */
const STATUS_REFERENT_PATTERN = /任务|task\b|刚才|刚刚|上次|上一次|之前|那个/i;

/** 布宝管的对象本身（本机助手 / 云端 Agent / MBot）。问它们在做什么归 manage_*
 * 分支（「本机助手现在在做什么」），不是板面任务的状态问句。 */
const MANAGED_ASSISTANT_PATTERN = /本机|本地助手|本機|local agent|\bmbot\b|云端|雲端|\bcloud\b/i;

/** 动作词是话题的修饰（「部署的任务」「部署相关的事」）：它说明在问哪一类
 * 任务，不是在交待动作。判动作意图与「交待活儿」护栏前先摘掉这种修饰，
 * 否则「部署的任务有哪些」会被 /部署/ 抢成 deploy 命令。 */
const ACTION_TOPIC_MODIFIER_PATTERN =
    /(?:删除|刪除|删掉|删了|密钥|密鑰|部署|花钱|花錢|支付|购买|購買|付款|定时|定時|排期|暂停|暫停|恢复|改进|改進|配置|设置|設定|创建|新建|新增|安排|布置|派发|整理|归档|歸檔|分类|分類|归拢|翻译|分析|总结|编译|测试|修复|调试|修改|发送|导出|分享|重启|重跑|重来|再来|重新|清空|清理|重置)(?=\s*(?:的|相关|相關|有关|有關|方面|类|類))/g;

function stripTopicActionModifiers(text: string): string {
    return (text || '').replace(ACTION_TOPIC_MODIFIER_PATTERN, '');
}
/**
 * 指名道姓指的那几件活（「刚才那几个任务怎么样了」「那些任务做完了没」）。
 *
 * 这几句问的还是某几件具体的活，不是板面上的件数 —— 数量词在那儿是
 * 「那几件」的量词，不是「有几件」的数词。
 */
const STATUS_NAMED_SET_PATTERN = /刚才|刚刚|上次|上一次|之前|那(?:些|个|批|点|几)|这(?:些|个|批|点|几)/i;

/**
 * 指代问句：「这个事呢？」「那个呢？」「它呢？」—— 问的是「刚才那件事」，
 * 句子里没有它的名字。
 *
 * 只有指代 + 壳（事/任务/…）+ 问句语气才算：指代后面还说了别的（「这个事
 * 顺手删了」），那是别的意图；光秃秃一个「这个事」不是问句。
 */
const DEICTIC_SUBJECT = '(?:这|那)(?:个|件|条|项|种)?(?:事|事情|任务|工作项|活儿|活|东西)?|它';
const DEICTIC_TAIL = '(?:呢|吗|嘛|么|怎么样了|怎样了|咋样了|好了吗|完了吗|完成了吗|做完了吗|跑完了吗|写完了吗|结束了吗|搞定了吗|弄好了吗|进展如何|进度如何|情况如何|状态如何|结果如何|怎么样|怎样|咋样|如何)';
const DEICTIC_SUBJECT_RE = new RegExp(`^(?:${DEICTIC_SUBJECT})$`);
const DEICTIC_ASK_RE = new RegExp(`^(?:${DEICTIC_SUBJECT})(?:${DEICTIC_TAIL})$`);

/** 「这个事呢？」是不是在问那件事的状态。 */
export function isStewardDeicticStatusAsk(text: string): boolean {
    const raw = (text || '').trim();
    if (!raw) return false;
    const asked = raw.replace(/[?？]\s*$/, '').trim();
    if (!asked) return false;
    // 指代 + 问句语气（「这个事呢」「这个事怎么样了」「它呢」）。
    if (DEICTIC_ASK_RE.test(asked)) return true;
    // 只有指代（「这个事」）：得带问号才算问句。
    if (!DEICTIC_SUBJECT_RE.test(asked)) return false;
    return /[?？]\s*$/.test(raw);
}

/** 这句话在问进度吗？
 *
 * 「游戏开发得怎么样了」问的是那件游戏的进度，不是又一件叫「游戏开发」
 * 的新活 —— 问进度不需要「任务/刚才」这类指代词。 */
function isProgressAsk(clause: string): boolean {
    const trimmed = clause.trim().replace(/[\s?？!！。.、,，;；:：]+$/, '');
    if (!trimmed) return false;
    // 「帮我把报告写完了吗」是要活：先看它要干什么，再看句尾那个「吗」。
    if (REQUEST_PREFIX_PATTERN.test(trimmed)) return false;
    if (EN_PROGRESS_ASK.test(trimmed)) return true;
    return PROGRESS_ASK_TAILS.some((pattern) => pattern.test(trimmed));
}

/** 话题词里没有信息量的两字组：它们命中谁都算，不该拿来认领一件事。 */
const TOPIC_STOPWORDS = new Set([
    '这个', '那个', '一下', '一个', '一些', '什么', '怎么', '可以', '需要', '现在',
    '已经', '还是', '或者', '我们', '你们', '他们', '它们', '事情', '东西', '任务',
    '工作', '进度', '状态', '情况', '结果', '计划', '自己', '正在', '没有', '有无',
    '是否', '有没有', '是不是', '多少', '哪个', '这些', '那些', '之后', '以前',
    '开始', '结束',
]);

/** 问句在问什么：把「怎么样了」「任务」「刚才」这些壳剥掉，剩下的就是
 * 这件事本身（「游戏开发」）。剥不出东西，说明问句没有指名一件事。 */
export function statusQueryTopic(text: string): string {
    let body = (text.trim().split(/[,，。;；！!？?\n]/)[0] || '').trim();
    // 指代壳
    body = body.replace(/^(请问|为什么|帮我|麻烦|替我|那个|这个|刚才那个|刚才|刚刚|之前|上次|上一次|我们的|我的|你的)/i, '');
    body = body.replace(/^(那个|这个)/i, '');
    body = body.replace(/^(的|了)/, '');
    // 先剥句尾语气词，再剥问句尾巴：「最近怎样呀」→「最近怎样」→「最近」
    body = body.replace(/[吗呢吧啊呀嘛么哦喔哈啦]+$/u, '');
    // 问句尾巴
    body = body.replace(/(怎么样了|怎样了|咋样了|好了[吗嘛没]?|完[了吗嘛没]?|完成[了吗嘛没]?|做完[了吗嘛没]?|跑完[了吗嘛没]?|写完[了吗嘛没]?|结束[了吗嘛没]?|搞定[吗嘛没]?|弄好[吗嘛没]?|进展如何|进度如何|情况如何|状态如何|结果如何|怎么样|怎样|咋样|如何)$/u, '');
    body = body.replace(/[吗呢吧啊呀嘛么哦喔哈啦]+$/u, '');
    // 「北京天气任务」→ 北京天气
    body = body.replace(/(的|任务|tasks?)$/i, '');
    // 句子语法不是名字：「我交代的任务」剥完是空的
    body = body
        .replace(/^(我|我们|你|您|咱们|大家|他|她|它)/i, '')
        .replace(/^的/, '')
        .replace(/的$/, '')
        .replace(/(交代|交待|布置|说|让)$/i, '')
        .replace(/的$/, '')
        .replace(/得$/, '')
        .trim();
    if (!body) return '';
    // An English peel that starts with the sentence's own grammar is not a
    // name (「what's the status of the weather task」 peels a clause).
    if (/^(what|how|is|are|was|were|the|does|do|did|why|when|where|can|could|would|should|please|any)\b/i.test(body)) return '';
    return body;
}

/** 话题切成可以拿去认领一件事的片段：中文两字一组，拉丁词整词保留。 */
function statusTopicFragments(topic: string): string[] {
    const out: string[] = [];
    const runs = topic.match(/[\u4e00-\u9fff]+|[a-z0-9]+/gi) || [];
    for (const run of runs) {
        if (/^[a-z0-9]+$/i.test(run)) {
            if (run.length >= 3) out.push(run.toLowerCase());
            continue;
        }
        const runes = Array.from(run);
        if (runes.length < 2) continue;
        for (let i = 0; i + 2 <= runes.length; i++) {
            const gram = runes.slice(i, i + 2).join('');
            if (TOPIC_STOPWORDS.has(gram)) continue;
            out.push(gram);
        }
    }
    return out;
}

/** 问句的话题跟这一行对不对得上：最长命中片段的长度，0 = 对不上。 */
function statusTopicHit(topic: string, name: string, goal: string): number {
    const fragments = statusTopicFragments(topic);
    if (fragments.length === 0) return 0;
    const haystack = `${name}\n${goal}`.toLowerCase();
    if (!haystack.trim()) return 0;
    let best = 0;
    for (const fragment of fragments) {
        if (fragment.length < 2) continue;
        if (haystack.includes(fragment) && fragment.length > best) best = fragment.length;
    }
    return best;
}

/** The operator asks about a task that is already on the board (「刚才的
 * 北京天气任务怎么样了」). That is a question, not a new handout: 布宝
 * answers from the board instead of putting the sentence on another task.
 * It only takes the create_task fallback slot — every specific intent
 * (delete/secret/schedule/pause/…) wins before this runs.
 *
 * 三种问法都算状态问句：
 *   - 指名道姓：「刚才的北京天气任务怎么样了」（有指代词）；
 *   - 问进度：「游戏开发得怎么样了」（问的是那件游戏的进度）；
 *   - 问质量 + 布宝手上有这件事：「北京天气怎么样」（有一行北京天气）。 */
export function isStatusQueryUtterance(text: string, rows: readonly StewardTask[] = tasks): boolean {
    const trimmed = text.trim();
    if (!trimmed) return false;
    const clauses = trimmed.split(/[,，。;；！!？?\n]/).filter((clause) => clause.trim() !== '');
    const head = clauses[0] || trimmed;
    const progress = isProgressAsk(head);
    // 「帮我做个任务查包裹到哪了」是在派活，句尾的问法不把它变成状态问句。
    if (NEW_TASK_PATTERN.test(trimmed)) return false;
    // 「部署/删除/暂停/密钥/定时/花钱…」这些动作词默认说明这句话是在交待动作
    // （「暂停这个任务」「部署到生产环境」）。但两件事例外 —— 动作词在那儿
    // 只是被问那件事的名字或内容，不是在命令布宝：
    //   - 句尾在问进度/是否完成（「deepseek部署怎样了？」「部署任务进度如何」）；
    //   - 问的是板上或任务列表里真实存在的那件活（「部署的任务怎么样」）。
    // 前者靠问进度句尾认，后者交给下面的话题匹配；动作词不再一票否决。
    let knownTopic: StewardTask | null | undefined;
    const topicTarget = (): StewardTask | null => {
        if (knownTopic === undefined) {
            knownTopic = stewardStatusTopicTarget(text, rows) || stewardCatalogTopicTarget(text);
        }
        return knownTopic;
    };
    if (NOT_STATUS_PATTERN.test(trimmed) && !progress) {
        if (!GENERIC_ASK_PATTERN.test(head)) return false;
        if (!topicTarget()) return false;
    }
    // 「本机助手现在在做什么」问的是那个对象本身，不是板面任务；只有句子里
    // 真提到任务（「云端任务完成了吗」）才算状态问句。
    if (MANAGED_ASSISTANT_PATTERN.test(trimmed) && !/任务|task\b/i.test(trimmed)) return false;
    // 指代问句（「这个事呢？」）：问的是「刚才那件事」—— 它没有名字，答的
    // 是那件事的状态：上下文指代得到就查那件，指代不到就追问用户。
    if (isStewardDeicticStatusAsk(trimmed)) return true;
    // 清单问句（「还有跟天气有关的事吗」）问的是板上的一类，不是那一件的
    // 进度 —— 它归布宝自己翻清单，不归状态问句。
    if (isStewardListUtterance(text) || isStewardPendingAsk(text)) return false;
    // A compound sentence whose later clause asks for new work (「北京天气
    // 任务怎么样了，顺便把上海也查了」) stays a handout: the status question
    // is riding along with a request.
    if (clauses.length > 1 && /查|搜|写|做|跑|整理|翻译|分析|总结|看看|也/.test(clauses.slice(1).join(''))) return false;
    // 「为什么这个任务失败了」问的是那件活出了什么事，不是要新活：布宝去查
    // 那件活，把它的报错说给用户听。后半句在交待新活的整句（「为什么任务
    // 失败，给我建一个新的」）仍然是要活。
    if (/为什么|why\b/i.test(trimmed)
        && /任务|task\b|刚才|刚刚|上次|上一次/i.test(trimmed)
        && !/建[个一]|创建|新建|安排|派发|重新做/.test(trimmed)) {
        return true;
    }
    if (!progress && !GENERIC_ASK_PATTERN.test(head)) return false;
    // 数量词问的是件数（「有几个任务还没做完」「几个任务完成了」），不是那一件
    // 活干到哪了 —— 数字得从板面上数，拿一件活的进度去答就是把话说歪。
    // 指名道姓指的那几件（「刚才那几个任务怎么样了」）问的还是某几件活，照旧。
    if (isStewardCensusUtterance(trimmed) && !STATUS_NAMED_SET_PATTERN.test(trimmed)) return false;
    // 指名道姓地问：那就是在问一件活。
    if (STATUS_REFERENT_PATTERN.test(trimmed)) return true;
    // 问进度：问的就是已经在跑的活，哪怕布宝一时还没对上名字。
    if (progress) return true;
    // 问质量：不靠关键字词表硬猜，只在当前板面（active rows）真有这件事时才视为状态问句；
    // 没有指代词也没有进度句尾时，不再拿 2-gram 模糊命中历史任务列表，避免寒暄被旧任务劫持，
    // 让这类话自然进入后台 LLM 轻通道判断。
    return stewardStatusTopicTarget(text, rows) !== null;
}

/** The task name the question asks about, peeled out of 「刚才的北京天气
 * 任务怎么样了」 → 「北京天气」. Empty when no name is in it (「刚才的
 * 任务怎么样了」 falls back to the newest handout). */
function statusQueryTaskName(text: string): string {
    const head = (text.trim().split(/[,，。;；！!？?\n]/)[0] || '').trim();
    if (!/任务|task\b/i.test(head)) return '';
    const peeled = head
        .replace(/^(刚才那个|刚才|刚刚|之前|上次|上一次|那个|这个|为什么|请问|帮我看看|帮我查查|帮我|麻烦|看看|查一下|看一下)+/i, '')
        .replace(/^的/, '');
    const match = peeled.match(/^(.*?)(?:任务|tasks?\b)/i);
    let name = (match ? match[1] : peeled).trim();
    // Sentence grammar that rides along with the peel is not a name:
    // 「我交代的任务」「上次交待的任务」 peel pronoun and verb+的 leftovers,
    // so trailing particles come off before the trailing verb.
    name = name
        .replace(/^(我|我们|你|您|咱们|大家|他|她|它)/i, '')
        .replace(/^的/, '')
        .replace(/的$/, '')
        .replace(/(交代|交待|布置|说|让)$/i, '')
        .replace(/的$/, '')
        .trim();
    if (Array.from(name).length < 2) return '';
    // An English peel that starts with the sentence's own grammar is not a
    // name (「what's the status of the weather task」 peels a clause). Without
    // a name the turn falls back to the newest task instead of quoting junk.
    if (/^(what|how|is|are|was|were|the|does|do|did|why|when|where|can|could|would|should|please|any)\b/i.test(name)) return '';
    return clipRunes(name, 24);
}

/** 一行的名字本身就是一句进度问句（「游戏开发得怎么样了？」）：那是
 *  老版本把问句当新活开出来的一条。它不是被问的那件事 —— 它退出所有
 *  匹配，免得布宝去回答自己开出来的垃圾任务。
 *
 *  只认进度问句，不认「北京天气怎么样」这种质量问句：后者可能真的是
 *  用户交待的一句新活（「查一下北京天气」），那一行是有来历的。 */
function rowNameIsProgressQuestion(name: string): boolean {
    const trimmed = (name || '').trim();
    if (!trimmed) return false;
    if (isProgressAsk(trimmed)) return true;
    // 老的一条带指代词的（「刚才的北京天气任务怎样了？」）。
    return GENERIC_ASK_PATTERN.test(trimmed) && STATUS_REFERENT_PATTERN.test(trimmed);
}

/** 问句的话题认领哪一行：话题词命中行名或目标，最近的那行说了算。 */
function stewardStatusTopicTarget(text: string, rows: readonly StewardTask[]): StewardTask | null {
    const topic = statusQueryTopic(text);
    if (!topic || rows.length === 0) return null;
    let best: StewardTask | null = null;
    let bestLen = 0;
    for (const row of rows) {
        const name = (row.name || '').trim();
        if (rowNameIsProgressQuestion(name)) continue;
        const hit = statusTopicHit(topic, name, row.goal || '');
        if (hit === 0) continue;
        // 命中最实在的优先；一样实在就取最近的那行。
        if (!best || hit > bestLen || (hit === bestLen && row.recency >= best.recency)) {
            best = row;
            bestLen = hit;
        }
    }
    return best;
}

/** Which board row the status question is about. A row whose name or goal
 * sits in the sentence wins (longest name first); then a peeled name that
 * a row's own name contains (closest name first); then the topic itself
 * (「游戏开发得怎么样了」认领那件游戏); 「刚才的任务」 falls back to the
 * newest row. */
function stewardStatusTarget(text: string, rows: readonly StewardTask[]): StewardTask | null {
    if (rows.length === 0) return null;
    const lower = text.trim().toLowerCase();
    let best: StewardTask | null = null;
    let bestLen = 0;
    for (const row of rows) {
        if (rowNameIsProgressQuestion(row.name || '')) continue;
        const name = (row.name || '').trim().toLowerCase();
        const goal = (row.goal || '').trim().toLowerCase();
        const hit = Math.max(
            name.length >= 2 && lower.includes(name) ? name.length : 0,
            goal.length >= 2 && lower.includes(goal) ? goal.length : 0,
        );
        if (hit > bestLen) {
            best = row;
            bestLen = hit;
        }
    }
    if (best) return best;
    const asked = statusQueryTaskName(text).toLowerCase();
    if (asked) {
        let hit: StewardTask | null = null;
        let hitLen = 0;
        for (const row of rows) {
            const name = (row.name || '').trim().toLowerCase();
            if (!name || !(name.includes(asked) || asked.includes(name))) continue;
            // The asked name may sit inside a longer row name — an old turn
            // that was itself routed as a task keeps its question as the row
            // name. The row whose name is closest to the ask is the one the
            // sentence means.
            if (!hit || name.length < hitLen) {
                hit = row;
                hitLen = name.length;
            }
        }
        if (hit) return hit;
        // 剥出来的名字对不上，就拿话题去认领：「游戏开发任务」对得上那行
        // 「在云端开发一个 c++的偷金子游戏」。
        const topic = stewardStatusTopicTarget(text, rows);
        if (topic) return topic;
        // null when the board does not have it.
        return null;
    }
    const topic = stewardStatusTopicTarget(text, rows);
    if (topic) return topic;
    let newest: StewardTask | null = null;
    for (const row of rows) {
        if (rowNameIsProgressQuestion(row.name || '')) continue;
        if (!newest || row.recency >= newest.recency) newest = row;
    }
    return newest;
}

/** 板面上一行的短名字：一句交待往往带尾巴（「…，成功后发我。」），
 *  报状态时用前面那段更像人话。 */
function stewardTaskLabel(row: StewardTask): string {
    const raw = (row.name || row.goal || '').trim();
    if (!raw) return '';
    const first = (raw.split(/[，。;；！!？?\n]/)[0] || raw).trim();
    return clipRunes(first, 24);
}

/** 这件事在哪儿跑：云端 agent、远控电脑。 */
function stewardPlaceSuffix(place: StewardPlace | undefined, lang?: string): string {
    if (place === 'cloud') return localizeText(lang, ' (on the cloud agent)', '（在云端 agent 上）', '（在雲端 agent 上）');
    if (place === 'remote') return localizeText(lang, ' (on the remote machine)', '（在远控电脑上）', '（在遠控電腦上）');
    return '';
}

/** 这件事最近的一条汇报：布宝说过的话、任务自己的结果、交付的文件。 */
function latestStewardReportFor(projectPath: string): StewardReport | null {
    const path = (projectPath || '').trim();
    if (!path) return null;
    let best: StewardReport | null = null;
    for (const report of reports) {
        if (!sameStewardPath(report.projectPath, path)) continue;
        if (!best || report.at >= best.at) best = report;
    }
    return best;
}

/** 这一轮交付了哪些文件。 */
function stewardAttachmentLine(report: StewardReport | null, lang?: string): string {
    if (!report) return '';
    const names = (report.attachments || []).map((file) => (file.name || '').trim()).filter(Boolean);
    const total = report.attachmentsTotal ?? names.length;
    if (total <= 0) return '';
    const head = localizeText(
        lang,
        `delivered ${total} file(s)`,
        `这一轮交付了 ${total} 个文件`,
        `這一輪交付了 ${total} 個檔案`,
    );
    const listed = names.slice(0, 3).join('、');
    if (!listed) return head;
    // 没列全就说清楚还差几个：用户才知道要找谁。
    const more = names.length < total
        ? localizeText(lang, ` (listing ${names.length})`, `（先列 ${names.length} 个）`, `（先列 ${names.length} 個）`)
        : '';
    return `${head}${more}：${listed}`;
}

/** 这一轮的结果：布宝自己写的结论，或者任务自己那一句。 */
function stewardOutcomeLine(report: StewardReport | null, lang?: string): string {
    if (!report) return '';
    const body = clipRunes((report.conclusion || report.summary || report.text || '').trim(), 220);
    const files = stewardAttachmentLine(report, lang);
    if (!body) return files;
    return files ? `${body}${files}` : body;
}

/** The status line for one board row. It names the row and its real state —
 * that is the whole answer, so the wording stays the host's own and no
 * rewording can drop the status. What the task actually produced rides
 * along: the user asked for the state of the work, not for the word
 * 「进行中」. */
export function stewardStatusSentence(row: StewardTask, lang?: string): string {
    const label = stewardTaskLabel(row)
        || localizeText(lang, 'the task', '这个任务', '這個任務');
    const where = stewardPlaceSuffix(row.place, lang);
    const standing = (row.standing || '').trim();
    const report = latestStewardReportFor(row.projectPath);
    const outcome = stewardOutcomeLine(report, lang);
    switch (row.status) {
        case '进行中': {
            const at = standing
                ? localizeText(lang, `, stopped at "${standing}"`, `，停在「${standing}」`, `，停在「${standing}」`)
                : '';
            return localizeText(
                lang,
                `"${label}" is still running${where}${at}; I will report here the moment it lands.`,
                `「${label}」还在做${where}${at}，一有结果我就在这块面板上汇报。`,
                `「${label}」還在做${where}${at}，一有結果我就在這塊面板上匯報。`,
            );
        }
        case '待处理':
            return localizeText(
                lang,
                `"${label}" is queued${where}; it starts when its turn comes.`,
                `「${label}」还在排队${where}，轮到它就开跑。`,
                `「${label}」還在排隊${where}，輪到它就開跑。`,
            );
        case '需要处理': {
            const gap = report ? clipRunes((report.gap || report.summary || '').trim(), 160) : '';
            const why = gap ? ` —— ${gap}` : '';
            return localizeText(
                lang,
                `"${label}" did not finish its last round${why}; say the word and I will have it try again.`,
                `「${label}」上一轮没有跑完，需要处理${why} —— 你说一声我就让它重试。`,
                `「${label}」上一輪沒有跑完，需要處理${why} —— 你說一聲我就讓它重試。`,
            );
        }
        case '已暂停':
            return localizeText(
                lang,
                `"${label}" is on hold; say continue and it picks up where it stopped.`,
                `「${label}」先停着，你说继续它就接上。`,
                `「${label}」先停著，你說繼續它就接上。`,
            );
        case '已完成': {
            if (!outcome) {
                return localizeText(
                    lang,
                    `"${label}" is done; the report is on this panel.`,
                    `「${label}」已经完成，汇报就在这块面板上。`,
                    `「${label}」已經完成，匯報就在這塊面板上。`,
                );
            }
            return localizeText(
                lang,
                `"${label}" is done${where} — ${outcome}`,
                `「${label}」已经完成${where} —— ${outcome}`,
                `「${label}」已經完成${where} —— ${outcome}`,
            );
        }
        case '已取消':
            return localizeText(
                lang,
                `"${label}" was cancelled.`,
                `「${label}」已经取消了。`,
                `「${label}」已經取消了。`,
            );
        default:
            return localizeText(
                lang,
                `"${label}" currently reads "${row.status}".`,
                `「${label}」目前记的状态是「${row.status}」。`,
                `「${label}」目前記的狀態是「${row.status}」。`,
            );
    }
}

/** The answer to a status question. It never hands out a task and never
 * invents one: the board is the live truth, and the task list is the
 * persisted one — the question is answered from what 布宝 already knows. */
export function stewardStatusReply(text: string, lang?: string): string {
    // 指代问句：这句话本身没有名字，不知道指的是哪一件 —— 宿主没有话可说，
    // 屏幕上先放一个「在工作中」的指示（工作台按上下文查到那一件再定稿）；
    // 指代不到就是一句追问。先落一句「我看看它」只是套话，用户要的是答复。
    if (isStewardDeicticStatusAsk(text)) {
        return '';
    }
    const target = stewardStatusTarget(text, tasks) || stewardCatalogTarget(text);
    if (target) return stewardStatusSentence(target, lang);
    const asked = statusQueryTaskName(text);
    if (asked) {
        return localizeText(
            lang,
            `Nothing named "${asked}" shows up in my records — it may have been handed out somewhere else.`,
            `我这边没有「${asked}」这条任务的记录 —— 可能不是从这里交待的。`,
            `我這邊沒有「${asked}」這條任務的記錄 —— 可能不是從這裡交待的。`,
        );
    }
    // 问的是一件事（「游戏开发得怎么样了」），布宝手上没有：说实话，
    // 并把没认领到的那件事说出来，用户知道布宝在找什么。
    const topic = statusQueryTopic(text);
    if (topic) {
        return localizeText(
            lang,
            `I have nothing that matches "${topic}" — it was probably handed out somewhere else.`,
            `我这边没有跟「${topic}」对得上的任务 —— 可能不是从这里交待的。`,
            `我這邊沒有跟「${topic}」對得上的任務 —— 可能不是從這裡交待的。`,
        );
    }
    return localizeText(
        lang,
        'Nothing is running or waiting on the board right now.',
        '板面上现在没有在跟的任务 —— 没有在跑的，也没有在等的。',
        '板面上現在沒有在跟的任務 —— 沒有在跑的，也沒有在等的。',
    );
}

/** 板面每一面的名字：答复要点名它们，不能只报一个数。 */
export interface StewardCensusNames {
    running: string[];
    waiting: string[];
    paused: string[];
    done: string[];
    /** 设备那边的「异常」格：失败、取消、阻塞，还有还没开始的那几件。 */
    flagged: string[];
}

/** 布宝数出来的板面。 */
export interface StewardTaskCensus {
    running: number;
    waiting: number;
    paused: number;
    done: number;
    /** 异常格：失败、取消、阻塞，以及还没开始的那几件。 */
    flagged: number;
    total: number;
    /** 每一面的名字。 */
    names: StewardCensusNames;
    /** 这次数到的那几件事的名字（带话题时是「这一类」的那些）。 */
    titles?: string[];
}

/** 问句问的是板面的哪一面。 */
export type StewardCensusQuestion = 'running' | 'waiting' | 'paused' | 'done' | 'flagged' | 'total';

/**
 * 板面的几面，每面的说法。
 *
 * 「哪一面」和剥话题用的是同一份词表：话题里也可能带着这些词
 * （「异常排查」），两边认的不是同一批词，就会把话题当成一面去数。
 */
const CENSUS_FACETS: ReadonlyArray<readonly [StewardCensusQuestion, readonly string[]]> = [
    ['running', ['运行中', '在运行', '运行着', '正在跑', '还在跑', '在跑', '跑着', '进行中', '执行中', '活跃', 'running', 'active', 'in progress', 'ongoing']],
    ['waiting', ['待处理', '在等', '等着', '排队', '等待', 'pending', 'queued', 'waiting']],
    ['paused', ['暂停', '停了', '停着', 'paused', 'on hold']],
    ['done', ['已完成', '已经结束', '已结束', '已经完成', '完成了', '做完了', '跑完了', '完成', '结束', '跑完', '做完', 'done', 'finished', 'completed']],
    ['flagged', ['需要处理', '状态不对', '失败', '出错', '报错', '异常', 'failed', 'error']],
];

export function stewardCensusQuestion(text: string): StewardCensusQuestion {
    const haystack = (text || '').toLowerCase();
    for (const [facet, words] of CENSUS_FACETS) {
        if (words.some((word) => haystack.includes(word.toLowerCase()))) return facet;
    }
    return 'total';
}

/**
 * 件数问句剥出来的东西：问的是哪一面、哪一类事。
 */
export interface StewardCensusAsk {
    /** 问的是板面的哪一面（total = 问总数）。 */
    question: StewardCensusQuestion;
    /** 问的是哪一类事（「有几个开发任务？」→ 开发）。空 = 板面整体。 */
    topic: string;
    /** 问的是这一面之外的那一面（「还没做完」）。 */
    negated: boolean;
}

/**
 * 形容词一样的状态词：它后面还粘着别的话时，那不是限定词
 * （「异常排查」是一件事的名字，不是「异常」+「排查」）。状态短语
 * （「在跑」「已完成」）像「的」一样修饰后面的名词，没有「的」也能剥。
 */
const CENSUS_FACET_ADJECTIVES = new Set(['异常', '失败', '出错', '报错']);

/**
 * 否定词：问的是这一面**之外**的那一面（「还没做完」「没在跑」）。
 *
 * 忽略否定会把话说反：问「还没做完的有几个」答「已经结束的有几个」。
 */
const CENSUS_NEGATION_MARKS = ['尚未', '并未', '没有', '还没', '没', '不', '未'];

/**
 * 没贴在状态词上的否定词：它是问句的零碎字，不是话题的一部分。
 *
 * 「不」不在这儿：贴在状态词上的否定（「不在跑」）由状态面自己认；没贴上
 * 的「不」多半是话题的一部分（「不错的小程序」）。
 */
const CENSUS_STRAY_NEGATION_MARKS = ['尚未', '并未', '没有', '还没', '没', '未'];

/**
 * 剥掉没有落在状态面上的否定词。
 *
 * 「没异常排查」= 一类活，名字叫「异常排查」；否定只有贴在状态词上时才算
 * 「这一面之外的那一面」，没贴上时它就是问句的零碎字 —— 留在话题里，那
 * 句话永远对不上任何一行。
 */
function censusStripStrayNegation(body: string): string {
    const text = (body || '').trimStart();
    for (const mark of CENSUS_STRAY_NEGATION_MARKS) {
        if (text.startsWith(mark)) return text.slice(mark.length).trimStart();
    }
    return text;
}

/** 词前面挂着的否定词（「还没做完」）。 */
function censusNegationPrefix(text: string): { text: string; negated: boolean } {
    const trimmed = (text || '').trimStart();
    for (const mark of CENSUS_NEGATION_MARKS) {
        if (trimmed.startsWith(mark)) {
            return { text: trimmed.slice(mark.length).trimStart(), negated: true };
        }
    }
    return { text: trimmed, negated: false };
}

/** 词后面挂着的否定词（「做完没」）。 */
function censusNegationSuffix(text: string): { text: string; negated: boolean } {
    const trimmed = (text || '').trimEnd();
    for (const mark of CENSUS_NEGATION_MARKS) {
        if (trimmed.endsWith(mark)) {
            return { text: trimmed.slice(0, trimmed.length - mark.length).trimEnd(), negated: true };
        }
    }
    return { text: trimmed, negated: false };
}

/**
 * 话题尾巴上的壳：「…的事吗」「…的任务还」「…有关」。
 *
 * 剥剩的碎片认不出一件事 —— 答复会变成「没有跟「天气有关的事吗」对得上的任
 * 务」。壳剥了，话题才是用户指的那一类。 */
export function stripTopicShell(text: string): string {
    let body = (text || '').trim();
    for (let round = 0; round < 2; round += 1) {
        body = body.replace(/(吗|呢|吧)\s*$/u, '').trim();
        body = body.replace(/(还|都|了)\s*$/u, '').trim();
        body = body.replace(/(的)?(任务|工作项|活儿|事|事情|tasks?|jobs?)\s*$/i, '').trim();
        // 壳在尾巴上：「天气有关」「天气相关」—— 没有哪一类事叫「…有关」。
        body = body.replace(/(有关|相关|关于)(的)?\s*$/u, '').trim();
        body = body.replace(/的\s*$/u, '').trim();
        // 开头那个「跟/和」可能是词的一部分（「跟踪」「和谐」「有关天气」）：
        // 剥完只剩一个字就不是话题了 —— 那就留着原来那个。
        const before = body;
        body = body.replace(/^(关于|有关|相关|跟|和|与|的|都|还有|还|有(?!关|系)|在|了)/u, '').trim();
        if (Array.from(body).length < 2 && Array.from(before).length >= 2) body = before;
    }
    return body;
}

/**
 * 数量词：问法，不是话题。它在句子的哪一头都得剥（「几个任务」「任务有
 * 几个」）。只剥开头会漏掉「任务有几个」—— 那一句会被剥成话题「几个」，
 * 答复变成「一件都没有」。
 *
 * 但也不能见「几」就剥：话题自己带着数量（「几行代码的审查」）被剥掉了，
 * 问的就成了另一类。所以只剥三处：句尾、句首、紧贴着「任务」的那一个。
 */
const CENSUS_ASK_COUNT_CORE = /(有)?\s*(多少|几个|几件|几项|几条|几行|how\s+many|how\s+much|number\s+of|count\s+of)\s*[个件条项行]?/i;

/** 剥掉数量词（问法），剩下的是话题。 */
function censusStripCountWords(body: string): string {
    const text = (body || '').trim();
    const head = new RegExp(`^${CENSUS_ASK_COUNT_CORE.source}`, 'i');
    const tail = new RegExp(`(?:还|都)?${CENSUS_ASK_COUNT_CORE.source}\\s*[吗呢吧了的]?$`, 'i');
    const nearTask = new RegExp(`${CENSUS_ASK_COUNT_CORE.source}\\s*(?=(任务|工作项|活儿|tasks?|jobs?))`, 'i');
    // 句尾先剥：那句问的是「前面那一类有几个」（「任务有几个」「几行代码的
    // 审查有几个」）—— 按句首剥会把话题自己的数量咬掉。
    if (tail.test(text)) return text.replace(tail, ' ').trim();
    if (head.test(text)) return text.replace(head, ' ').trim();
    return text.replace(nearTask, ' ').trim();
}

/** 只剥句尾那个数量词。
 *
 * 状态限定词剥掉之后，数量词可能又露在尾巴上（「跟天气有关的任务有几件
 * 在跑?」→ 剥掉「在跑」→ 「…任务有几件」）。只剥句尾：句首那个数量词
 * 可能是话题自己的（「几行代码的审查」），剥了问的就成了另一类。 */
function censusStripTrailingCount(body: string): string {
    const text = (body || '').trim();
    const tail = new RegExp(`(?:还|都)?${CENSUS_ASK_COUNT_CORE.source}\\s*[吗呢吧了的]?$`, 'i');
    return tail.test(text) ? text.replace(tail, ' ').trim() : text;
}

/** 剥掉状态限定词之后剩下的零碎字：这些不是话题。 */
const CENSUS_TOPIC_FILLER = /^(已经|已|确认|状态|不对|了|着|呢|吗|吧|的|在|正|还|都|一共|总共|而已|情况|进度|事情|出了|出现|出现了|发生|发生了)$/;

/**
 * 剥掉一头上的状态限定词（「在跑的」「开发在跑」）。
 *
 * 词后面还粘着别的话，它就不是限定词，而是话题的一部分 ——「异常排查」
 * 不是「异常」+「排查」，把「异常」当限定词就把话题咬掉了一半。
 */
function censusFacetEdge(
    body: string,
    atTail: boolean,
): { word: string; facet: StewardCensusQuestion; rest: string; negated: boolean } | null {
    const text = body || '';
    const lower = text.toLowerCase();
    for (const [facet, words] of CENSUS_FACETS) {
        for (const word of words) {
            const w = word.toLowerCase();
            if (atTail) {
                if (!lower.endsWith(w)) continue;
                // 词前面挂着否定词：问的是这一面之外的那一面（「还没做完」）。
                const head = censusNegationSuffix(text.slice(0, text.length - word.length));
                return { word, facet, rest: head.text, negated: head.negated };
            }
            // 脑袋上的限定词，前面可能挂着否定词（「还没做完」）。
            const neg = censusNegationPrefix(text);
            if (!neg.text.toLowerCase().startsWith(w)) continue;
            const rest = neg.text.slice(word.length).trim();
            const core = rest
                .replace(/^的/u, '')
                .replace(/(的)?(任务|工作项|活儿|tasks?|jobs?)$/i, '')
                .trim();
            const qualifier =
                !rest ||
                rest.startsWith('的') ||
                !core ||
                CENSUS_TOPIC_FILLER.test(core) ||
                !CENSUS_FACET_ADJECTIVES.has(word);
            if (!qualifier) continue;
            return { word, facet, rest, negated: neg.negated };
        }
    }
    return null;
}

/**
 * 件数问句问的是哪一面、哪一类事。
 *
 * 数量词是问法（「几个」），状态限定词问的是哪一面（「在跑的」），剩下
 * 的才是哪一类事（「开发」）。剥不出哪一类事（「几个任务？」）就是问板面
 * 整体 —— 那种问句答总数。
 *
 * 限定词与话题分开是关键：话题自己带着一个状态词（「异常排查」）时，
 * 问的是那一类，不是那一面。
 */
export function stewardCensusAsk(text: string): StewardCensusAsk {
    let body = ((text || '').trim().split(/[,，。;；！!？?\n]/)[0] || '').trim();
    // 数量词是问法，不是话题：它在句子的哪头都得剥（「几个任务」「任务有几个」
    // 「现在有几个任务」）。只剥开头会漏掉「任务有几个」—— 那一句会被剥成
    // 话题「几个」，答复变成「一件都没有」。
    body = body.replace(/^(现在|目前|今天|一共|总共|还|再|到底|究竟)\s*/u, '').trim();
    body = censusStripCountWords(body);
    let facet: StewardCensusQuestion = 'total';
    let negated = false;
    // 状态限定词在两头：先看尾巴（「开发在跑」「出异常了」），再看脑袋（「在跑的开发」）。
    const edge = censusFacetTail(body) || censusFacetEdge(body, false);
    if (edge) {
        facet = edge.facet;
        negated = edge.negated;
        body = edge.rest;
        // 面在句尾时，数量词被留在中间（「…任务有几件在跑」→ 剥掉「在跑」）
        // —— 再剥一次句尾那个数量词。
        body = censusStripTrailingCount(body);
    }
    // 「任务」和它的「的」。
    body = body.replace(/(的)?(任务|工作项|活儿|tasks?|jobs?)$/i, '').trim();
    body = body.replace(/^(任务|工作项|活儿|tasks?|jobs?)(的)?/i, '').trim();
    body = body.replace(/的$/u, '').trim();
    // 剥掉「任务」之后剩下的还是一面的话（「已经结束」「在等确认」「出异常了」）：那是
    // 哪一面，不是哪一类事。
    if (facet === 'total') {
        const core = censusFacetTail(body) || censusFacetEdge(body, false);
        if (core && (!core.rest || CENSUS_TOPIC_FILLER.test(core.rest))) {
            facet = core.facet;
            negated = core.negated;
            body = '';
        }
    }
    // 没贴在状态面上的否定词：问句的零碎字，不是话题的一部分。
    body = censusStripStrayNegation(body);
    // 壳：客气话、集合词、「相关」。
    body = body.replace(/^(请问|帮我|麻烦|替我|给我看看|看看|我想知道|我想看|想看|告诉我)/u, '').trim();
    body = body.replace(/^(所有|全部|一切|all|everything)/i, '').trim();
    body = body.replace(/(相关|有关|关于)(的)?$/u, '').trim();
    body = body.replace(/^(我|我们|你|您|咱们)(交代|交待|布置|安排)的?/u, '').trim();
    // 开头那个「跟」「和」「有关」可能是词的一部分：「跟踪」「和谐」「有关天气」
    // —— 剥完只剩一个字就不是话题了，那就留着原来那个。
    const beforeShell = body;
    body = body.replace(/^(关于|有关|相关|跟|和|与|的|都|还有|还|有(?!关|系)|在|了)/u, '').trim();
    if (Array.from(body).length < 2 && Array.from(beforeShell).length >= 2) body = beforeShell;
    // 「要测试的任务」：要字是修饰（要测的那些），不是任务名字的一部分 ——
    // 留着它，这一类永远对不上任何一行（「没有跟「要测试」对得上的任务」）。
    body = body.replace(/^(?:需要|打算|准备|要)\s*(?=\S{2,})/u, '').trim();
    body = body.replace(/的$/u, '').trim();
    // 壳（问句的零碎字）不是话题。
    body = stripTopicShell(body);
    if (!body || CENSUS_TOPIC_FILLER.test(body) || Array.from(body).length < 2) {
        return { question: facet, topic: '', negated };
    }
    if (/^(what|which|how|is|are|the|list|show|task|tasks|jobs?)$/i.test(body)) {
        return { question: facet, topic: '', negated };
    }
    return { question: facet, topic: body, negated };
}

/**
 * 模型对板面问句的判读。
 *
 * 模型只出意图，不出数字：件数永远是本机任务清单数出来的。
 */
export interface StewardBoardIntent {
    /** 问的是板面的哪一面（total = 问总数）。 */
    facet?: StewardCensusQuestion;
    /** 问的是哪一类事（「跟天气有关的事」→ 天气）。空 = 板面整体。 */
    topic?: string;
    /** 问的是这一面之外的那一面（「还没做完」）。 */
    negated?: boolean;
    /** 模型看着板面挑出来的那几件：属于它读到的那一类。
     *
     * 只有板面上真的有的行算数（后端剔掉了编出来的名字）。这一份是
     * 「哪几件」，不是「有几件」—— 件数仍然是本机数出来的。 */
    matched?: string[];
    /** 模型的话听懂了没有。false = 宿主自己的判断照用。 */
    used?: boolean;
}

/** 板面有几面。模型说的面必须落在这些里面。 */
const CENSUS_FACET_NAMES: ReadonlySet<StewardCensusQuestion> = new Set<StewardCensusQuestion>([
    'total', 'running', 'waiting', 'paused', 'done', 'flagged',
]);

/**
 * 宿主自己的判断 + 模型的判读 = 真正拿去数的那一句。
 *
 * 模型只许收窄，不许放宽：
 *   - 面：宿主认出了具体的一面就不动它（那句话里就写着「在跑」）。模型
 *     只在宿主什么也没认出来时把「总数」收窄成某一面。
 *   - 话题：模型读到的那一类更准（它读的是整句话，不是词表）；模型没读
 *     到时留宿主的话题 —— 话题是收窄的方向，丢了就退回板面总数。这里只定
 *     偏好，认不认得出活由 `bubaoCensusTopic` 定。
 *   - 否定：宿主贴着状态词认出来的否定最实在（「还没」紧挨着「做完」
 *     才算数），模型只许在宿主什么也没认出来时补一个。
 *
 * 模型没回、回了废稿、或者压根没配模型：宿主自己的判断照用 —— 板面永远
 * 答得出来。
 */
export function stewardCensusAskWithIntent(
    host: StewardCensusAsk,
    intent?: StewardBoardIntent | null,
): StewardCensusAsk {
    if (!intent || !intent.used) return host;
    const facet = intent.facet && CENSUS_FACET_NAMES.has(intent.facet) ? intent.facet : 'total';
    const question = host.question !== 'total' ? host.question : facet;
    // 宿主没认出状态面（question=total）、模型认出了具体的一面且说没有话题：
    // 宿主剥出来的那个「话题」多半是没被剥干净的状态词（如「出异常」「卡住」），
    // 模型已经用 facet 收窄过了，不能把状态词复活成话题再去字面硬匹。
    const modelNarrowedFacet = host.question === 'total' && facet !== 'total';
    const modelTopic = (intent.topic || '').trim();
    const topic = modelTopic || (modelNarrowedFacet ? '' : host.topic);
    const negated = host.negated
        || (host.question === 'total' && facet !== 'total' && !!intent.negated);
    return { question, topic, negated };
}

/**
 * 参与话题竞争的宿主话题。
 *
 * 宿主没认出状态面、模型用 facet 收窄且说没有话题时，宿主剥出来的多半是
 * 没剥干净的状态词（如「出异常」「卡住」），不再参与话题竞争。
 */
export function stewardEffectiveHostTopic(
    host: StewardCensusAsk,
    merged: StewardCensusAsk,
    intent?: StewardBoardIntent | null,
): string {
    const modelTopic = (intent && intent.used && intent.topic || '').trim();
    if (host.question === 'total' && merged.question !== 'total' && !modelTopic) {
        return '';
    }
    return host.topic;
}

/**
 * 话题里还带着问句的壳（「任务」「还有」「吗」）：那是剥剩的碎片，不是用户
 * 指的那一类事。碎片认不出活 —— 这时候模型读出的那一类才作数。
 */
export function stewardTopicIsFragment(topic: string): boolean {
    const text = (topic || '').trim();
    if (!text) return false;
    // 壳留在尾巴上（「…的任务」「…的任务还」「…吗」），或者中间留着「还有」。
    // 「任务管理」是一类活 —— 壳不在尾巴上，不算碎片。
    return /(任务|工作项|活儿|还|吗|呢|吧)$/u.test(text) || /还有/u.test(text);
}

/**
 * 件数问句认领哪一行：话题对得上的那些。
 *
 * 问句垃圾行（「游戏开发得怎么样了？」）不算一件活 —— 它退出所有匹配
 * （与状态问句同一把尺子），否则「有几个开发任务？」会把一条问句数进去。
 */
export function stewardCensusRowHit(topic: string, title: string): boolean {
    const trimmed = (title || '').trim();
    if (!trimmed) return false;
    if (rowNameIsProgressQuestion(trimmed)) return false;
    return stewardListHit(topic, trimmed);
}

/** 件数问句问的是哪一类事（「有几个开发任务？」→ 开发）。 */
export function stewardCensusTopic(text: string): string {
    return stewardCensusAsk(text).topic;
}

/** 名字列表：「A」和「B」。 */
function censusNameList(names: readonly string[] | undefined, lang?: string): string {
    const quoted = (names || [])
        .map((name) => String(name || '').trim())
        .filter(Boolean)
        .map((name) => localizeText(lang, `"${name}"`, `「${name}」`, `「${name}」`));
    if (!quoted.length) return '';
    if ((lang || '').toLowerCase().startsWith('en')) {
        if (quoted.length === 1) return quoted[0];
        return `${quoted.slice(0, -1).join(', ')} and ${quoted[quoted.length - 1]}`;
    }
    return quoted.join('、');
}

/** 名字列表：念不完就说「等 N 个」。
 *
 * 名字有上限（`BUBBAO_CENSUS_MAX_NAMES`）：只念前几个而不说还有几件，用户
 * 会以为那就是全部 —— 「现在有 9 个任务在跑：「a」、「b」」是骗人的。 */
function censusNameListWithRest(
    names: readonly string[] | undefined,
    count: number,
    lang?: string,
): string {
    const listed = censusNameList(names, lang);
    if (!listed) return '';
    const shown = (names || []).filter((name) => String(name || '').trim()).length;
    const rest = count - shown;
    if (rest <= 0) return listed;
    return `${listed}${localizeText(lang, ` and ${rest} more`, `等 ${rest} 个`, `等 ${rest} 個`)}`;
}

/** 板面其它几面的交代：还有多少在跑、在等、停着、结束了。 */
function censusRestSentence(census: StewardTaskCensus, lang: string | undefined, skip?: StewardCensusQuestion): string {
    const parts: string[] = [];
    if (skip !== 'running' && census.running > 0) {
        parts.push(localizeText(lang, `${census.running} running`, `${census.running} 个在跑`, `${census.running} 個在跑`));
    }
    if (skip !== 'waiting' && census.waiting > 0) {
        parts.push(localizeText(lang, `${census.waiting} waiting for you`, `${census.waiting} 个在等确认`, `${census.waiting} 個在等確認`));
    }
    if (skip !== 'paused' && census.paused > 0) {
        parts.push(localizeText(lang, `${census.paused} paused`, `${census.paused} 个停着`, `${census.paused} 個停著`));
    }
    if (skip !== 'flagged' && census.flagged > 0) {
        parts.push(localizeText(lang, `${census.flagged} flagged`, `${census.flagged} 个异常`, `${census.flagged} 個異常`));
    }
    if (skip !== 'done' && census.done > 0) {
        parts.push(localizeText(lang, `${census.done} finished`, `${census.done} 个已经结束`, `${census.done} 個已經結束`));
    }
    if (!parts.length) return '';
    const joined = parts.join(localizeText(lang, ', ', '，', '，'));
    return localizeText(lang, `Also on the board: ${joined}.`, `板上还有：${joined}。`, `板上還有：${joined}。`);
}

/** 布宝数出来的答案。
 *
 * 数字是事实，不交给改写模型 —— 「现在有 2 个任务在跑」被改写成「有几个
 * 在跑」，用户就再也数不清了。 */
export function stewardCensusReply(
    census: StewardTaskCensus,
    question: StewardCensusQuestion,
    lang?: string,
    /** 问的是哪一类事（「有几个开发任务？」→ 开发）。空 = 板面整体。 */
    topic?: string,
    /** 问的是这一面之外的那一面（「还没做完」）。 */
    negated?: boolean,
): string {
    const rest = censusRestSentence(census, lang, question);
    const names = (bucket: Exclude<StewardCensusQuestion, 'total'>) => censusNameListWithRest(census.names?.[bucket], census[bucket], lang);
    // 带话题的问句问的是那一类：话里得点名那一类，否则用户听见的是一句
    // 跟他问的对不上的总数。
    const scope = topic
        ? localizeText(lang, `Tasks matching "${topic}": `, `「${topic}」这一类`, `「${topic}」這一類`)
        : '';
    const say = (body: string) => (scope ? `${scope}${body}` : body);
    // 否定的那一面（「还没做完」）：数的是这一面之外的件数 —— 答成「已经结束
    // 的有几个」就是把话说反了。census 已经是按话题过滤过的那一份：补集在
    // 那一类里数，不在板面整体上数。
    if (negated && question !== 'total') {
        // 一件都没有：那是「没有」，不是「都在那一边」—— 说成「都已经做完了」
        // 是在告诉用户一件没做的事已经做完了（那一类压根没有时尤其要命）。
        if (census.total <= 0) {
            return topic
                ? localizeText(
                    lang,
                    `Nothing in my task list matches "${topic}".`,
                    `我这边没有跟「${topic}」对得上的任务。`,
                    `我這邊沒有跟「${topic}」對得上的任務。`,
                )
                : localizeText(lang, 'There is no task on the board right now.', '板面上现在一个任务都没有。', '板面上現在一個任務都沒有。');
        }
        const others = Math.max(0, census.total - census[question]);
        const label = CENSUS_NEGATED_LABELS[question];
        if (others === 0) {
            // 补集是 0：全都在那一边 —— 说话也得是那一边的说法，不能说
            // 「0 个还没做完」。
            const all = CENSUS_NEGATED_ALL_LABELS[question];
            return topic
                ? localizeText(
                    lang,
                    `All tasks matching "${topic}" are ${all[0]}.`,
                    `跟「${topic}」对得上的任务${all[1]}。`,
                    `跟「${topic}」對得上的任務${all[2]}。`,
                )
                : localizeText(
                    lang,
                    `All tasks on the board are ${all[0]}.`,
                    `板面上的任务${all[1]}。`,
                    `板面上的任務${all[2]}。`,
                );
        }
        return topic
            ? localizeText(
                lang,
                `Of the tasks matching "${topic}", ${others} are ${label[0]}.`,
                `跟「${topic}」对得上的任务里，有 ${others} 个${label[1]}。`,
                `跟「${topic}」對得上的任務裡，有 ${others} 個${label[2]}。`,
            )
            : localizeText(
                lang,
                `${others} tasks on the board are ${label[0]}.`,
                `板面上有 ${others} 个任务${label[1]}。`,
                `板面上有 ${others} 個任務${label[2]}。`,
            );
    }
    switch (question) {
        case 'running': {
            const list = names('running');
            const head = census.running > 0
                ? say(localizeText(
                    lang,
                    `${census.running} ${census.running === 1 ? 'task is' : 'tasks are'} running right now${list ? `: ${list}` : ''}.`,
                    `现在有 ${census.running} 个任务在跑${list ? `：${list}` : ''}。`,
                    `現在有 ${census.running} 個任務在跑${list ? `：${list}` : ''}。`,
                ))
                : say(localizeText(lang, 'No task is running right now.', '现在没有任务在跑。', '現在沒有任務在跑。'));
            return rest ? `${head} ${rest}` : head;
        }
        case 'waiting': {
            const list = names('waiting');
            const head = census.waiting > 0
                ? say(localizeText(
                    lang,
                    `${census.waiting} ${census.waiting === 1 ? 'task is' : 'tasks are'} waiting for you${list ? `: ${list}` : ''}.`,
                    `现在有 ${census.waiting} 个任务在等你点头${list ? `：${list}` : ''}。`,
                    `現在有 ${census.waiting} 個任務在等你點頭${list ? `：${list}` : ''}。`,
                ))
                : say(localizeText(lang, 'No task is waiting for you right now.', '现在没有任务在等你点头。', '現在沒有任務在等你點頭。'));
            return rest ? `${head} ${rest}` : head;
        }
        case 'paused': {
            const list = names('paused');
            const head = census.paused > 0
                ? say(localizeText(
                    lang,
                    `${census.paused} ${census.paused === 1 ? 'task is' : 'tasks are'} paused${list ? `: ${list}` : ''}.`,
                    `现在有 ${census.paused} 个任务停着${list ? `：${list}` : ''}。`,
                    `現在有 ${census.paused} 個任務停著${list ? `：${list}` : ''}。`,
                ))
                : say(localizeText(lang, 'No task is paused right now.', '现在没有停着的任务。', '現在沒有停著的任務。'));
            return rest ? `${head} ${rest}` : head;
        }
        case 'done': {
            const list = names('done');
            const head = census.done > 0
                ? say(localizeText(
                    lang,
                    `${census.done} ${census.done === 1 ? 'task has' : 'tasks have'} finished${list ? `: ${list}` : ''}.`,
                    `现在有 ${census.done} 个任务已经结束${list ? `：${list}` : ''}。`,
                    `現在有 ${census.done} 個任務已經結束${list ? `：${list}` : ''}。`,
                ))
                : say(localizeText(lang, 'No task has finished yet.', '现在还没有结束的任务。', '現在還沒有結束的任務。'));
            return rest ? `${head} ${rest}` : head;
        }
        case 'flagged': {
            const list = names('flagged');
            const head = census.flagged > 0
                ? say(localizeText(
                    lang,
                    `${census.flagged} ${census.flagged === 1 ? 'task is' : 'tasks are'} flagged${list ? `: ${list}` : ''}.`,
                    `现在有 ${census.flagged} 个任务状态不对${list ? `：${list}` : ''}。`,
                    `現在有 ${census.flagged} 個任務狀態不對${list ? `：${list}` : ''}。`,
                ))
                : say(localizeText(lang, 'No task is in an odd state right now.', '现在没有状态不对的任务。', '現在沒有狀態不對的任務。'));
            return rest ? `${head} ${rest}` : head;
        }
        default: {
            if (census.total <= 0) {
                if (topic) {
                    return localizeText(
                        lang,
                        `Nothing in my task list matches "${topic}".`,
                        `我这边没有跟「${topic}」对得上的任务。`,
                        `我這邊沒有跟「${topic}」對得上的任務。`,
                    );
                }
                return localizeText(lang, 'There is no task on the board right now.', '板面上现在一个任务都没有。', '板面上現在一個任務都沒有。');
            }
            const parts: string[] = [];
            parts.push(localizeText(lang, `${census.running} running`, `${census.running} 个在跑`, `${census.running} 個在跑`));
            if (census.waiting > 0) {
                parts.push(localizeText(lang, `${census.waiting} waiting for you`, `${census.waiting} 个在等确认`, `${census.waiting} 個在等確認`));
            }
            if (census.paused > 0) {
                parts.push(localizeText(lang, `${census.paused} paused`, `${census.paused} 个停着`, `${census.paused} 個停著`));
            }
            if (census.flagged > 0) {
                parts.push(localizeText(lang, `${census.flagged} flagged`, `${census.flagged} 个异常`, `${census.flagged} 個異常`));
            }
            if (census.done > 0) {
                parts.push(localizeText(lang, `${census.done} finished`, `${census.done} 个已经结束`, `${census.done} 個已經結束`));
            }
            if (topic) {
                // 用户问的是「哪几件」，不是「几个」—— 只报个数，用户还得自己翻
                // 板面去数。名字要跟着一起说。
                const matched = censusNameListWithRest(census.titles, census.total, lang);
                const detail = matched ? `${matched}；${parts.join('，')}` : parts.join('，');
                return localizeText(
                    lang,
                    `Tasks matching "${topic}" number ${census.total} in total: ${detail}.`,
                    `跟「${topic}」对得上的任务现在一共有 ${census.total} 个：${detail}。`,
                    `跟「${topic}」對得上的任務現在一共有 ${census.total} 個：${detail}。`,
                );
            }
            return localizeText(
                lang,
                `The board holds ${census.total} ${census.total === 1 ? 'task' : 'tasks'} in total: ${parts.join(', ')}.`,
                `板面上现在一共有 ${census.total} 个任务：${parts.join('，')}。`,
                `板面上現在一共有 ${census.total} 個任務：${parts.join('，')}。`,
            );
        }
    }
}

/** 读不到任务列表时的实话：宁可说读不到，也不报一个假数。 */
export function stewardCensusUnavailableReply(lang?: string): string {
    return localizeText(
        lang,
        'I could not read the task list, so I cannot give you a number. The task list in the sidebar still shows what is running.',
        '我这边读不到任务列表，给不了准数 —— 侧边栏的任务列表里「进行中」的几行就是在跑的。',
        '我這邊讀不到任務列表，給不了準數 —— 側邊欄的任務列表裡「進行中」的幾行就是在跑的。',
    );
}

/** 板面状态词：协议词，测试和目录匹配认它；界面显示的是人话。 */
const BUBAO_STATUS_LABELS: Record<string, [string, string, string]> = {
    '进行中': ['Running', '进行中', '進行中'],
    '排队中': ['Queued', '排队中', '排隊中'],
    '待处理': ['Waiting', '待处理', '待處理'],
    '已暂停': ['Paused', '已暂停', '已暫停'],
    '已取消': ['Cancelled', '已取消', '已取消'],
    '已完成': ['Done', '已完成', '已完成'],
    '需要处理': ['Needs attention', '需要处理', '需要處理'],
};

/** 状态词显示成人话。协议词本身不动（data-status 存的是它）。 */
export function bubaoStatusLabel(status: string, lang?: string): string {
    const entry = BUBAO_STATUS_LABELS[status];
    if (!entry) return status;
    return localizeText(lang, entry[0], entry[1], entry[2]);
}

/** 读不到任务列表时的实话：宁可说读不到，也不编一份清单出来。 */
export function stewardListUnavailableReply(lang?: string): string {
    return localizeText(
        lang,
        'I could not read the task list, so I cannot list it for you. Every task is still in the task list in the sidebar.',
        '我这边读不到任务列表，给不了清单 —— 侧边栏的任务列表里每一件都在。',
        '我這邊讀不到任務列表，給不了清單 —— 側邊欄的任務列表裡每一件都在。',
    );
}

/** 板面上还没了结的那一件：待办（待处理/需要处理）或排期。 */
export interface StewardPendingItem {
    name: string;
    /** 板面词：待处理 / 需要处理 / 排期。 */
    status: string;
    /** 排期什么时候触发。 */
    when?: string;
}

/**
 * 「跟我说要安排的事」：念板面上已有的待办/排期那几件。
 *
 * 口径是板面自己的清单 —— 不是用户那句话的字面意思，也不是模型现编的。
 * 模型只判意图（「要安排的事」是问板面），判不出板面上有哪几件。
 */
export function stewardPendingListReply(items: readonly StewardPendingItem[], lang?: string): string {
    const rows = (items || [])
        .map((item) => ({
            name: (item.name || '').trim(),
            status: (item.status || '').trim(),
            when: (item.when || '').trim(),
        }))
        .filter((item) => item.name);
    if (rows.length === 0) {
        return localizeText(
            lang,
            'Nothing is waiting to be arranged right now — no open items and no schedules on the board.',
            '现在没有要安排的事 —— 板面上没有待办，也没有排期。',
            '現在沒有要安排的事 —— 板面上沒有待辦，也沒有排期。',
        );
    }
    const shown = rows.slice(0, 5)
        .map((item) => (item.when ? '「' + item.name + '」（' + item.when + '）' : '「' + item.name + '」'))
        .join('、');
    const rest = rows.length - 5;
    const more = rest > 0
        ? localizeText(lang, ' and ' + rest + ' more', '，还有 ' + rest + ' 件', '，還有 ' + rest + ' 件')
        : '';
    return localizeText(
        lang,
        'Still to arrange: ' + shown + more + '.',
        '要安排的是这几件：' + shown + more + '。',
        '要安排的是這幾件：' + shown + more + '。',
    );
}

/** 否定那一面时的说法：「还没做完」「不在跑」。 */
const CENSUS_NEGATED_LABELS: Record<Exclude<StewardCensusQuestion, 'total'>, readonly [string, string, string]> = {
    running: ['not running right now', '不在跑', '不在跑'],
    waiting: ['not waiting for you', '不在等确认', '不在等確認'],
    paused: ['not paused', '没暂停', '沒暫停'],
    done: ['not finished yet', '还没做完', '還沒做完'],
    flagged: ['not in an odd state', '没有异常', '沒有異常'],
};

/**
 * 否定那一面、补集是 0 时的说法：全都在**那一面**。
 *
 * 补集是 0 = 每一件都落在那一面 —— 说的是那一面的话（「板面上的任务都有
 * 异常。」），不是它对面的（「都没有异常」正好说反）。
 */
const CENSUS_NEGATED_ALL_LABELS: Record<Exclude<StewardCensusQuestion, 'total'>, readonly [string, string, string]> = {
    running: ['running', '都在跑', '都在跑'],
    waiting: ['waiting for you', '都在等确认', '都在等確認'],
    paused: ['paused', '都暂停着', '都暫停著'],
    done: ['finished', '都已经做完了', '都已經做完了'],
    flagged: ['in an odd state', '都有异常', '都有異常'],
};

/**
 * 任务清单的答案：名字、状态，一件都不改写。
 *
 * 改写模型只会把这些名字说丢 —— 清单是事实。
 */
export function stewardTaskListReply(
    items: readonly { name?: string; status?: string }[],
    topic: string,
    lang?: string,
): string {
    const rows = (items || [])
        .map((item) => ({ name: (item.name || '').trim(), status: (item.status || '').trim() }))
        .filter((item) => item.name);
    if (rows.length === 0) {
        if (topic) {
            return localizeText(
                lang,
                `Nothing in my task list matches "${topic}" — it was probably handed out somewhere else.`,
                `我这边没有跟「${topic}」对得上的任务 —— 可能不是从这里交待的。`,
                `我這邊沒有跟「${topic}」對得上的任務 —— 可能不是從這裡交待的。`,
            );
        }
        return localizeText(
            lang,
            'My task list is empty right now.',
            '我这边还没有任务记录。',
            '我這邊還沒有任務記錄。',
        );
    }
    const shown = rows.slice(0, 5)
        .map((item) => (item.status ? `「${item.name}」（${bubaoStatusLabel(item.status, lang)}）` : `「${item.name}」`))
        .join('、');
    const rest = rows.length - 5;
    const more = rest > 0
        ? localizeText(lang, ` and ${rest} more`, `，还有 ${rest} 件`, `，還有 ${rest} 件`)
        : '';
    if (topic) {
        return localizeText(
            lang,
            `Tasks matching "${topic}": ${shown}${more}.`,
            `跟「${topic}」对得上的任务有 ${rows.length} 件：${shown}${more}。`,
            `跟「${topic}」對得上的任務有 ${rows.length} 件：${shown}${more}。`,
        );
    }
    return localizeText(
        lang,
        `My task list holds ${rows.length}: ${shown}${more}.`,
        `任务清单里有 ${rows.length} 件：${shown}${more}。`,
        `任務清單裡有 ${rows.length} 件：${shown}${more}。`,
    );
}


/** 后端查回来的任务状态。
 *
 * 板面（进程内）和任务列表（持久）只告诉布宝「这件事在不在」；真正回答
 * 「做到哪一步了」的是 MCP 任务视图：跑着的任务带着它最后一段输出，跑完
 * 的任务带着它的结果。云端任务也一样 —— 云端 agent 的 transcript 就是
 * 任务自己的话。 */
export interface StewardTaskStatusView {
    status?: string;
    name?: string;
    text?: string;
    error?: string;
    end_reason?: string;
    end_detail?: string;
    round?: number;
    location?: string;
    mode?: string;
    finished_at?: string;
    queue_position?: number;
    queue_limit?: number;
}

/** 任务自己那一段话后面接布宝的话：没有句号就补一个。 */
function stewardSpokenLine(text: string, lang?: string): string {
    const trimmed = (text || '').trim();
    if (!trimmed) return '';
    if (/[。！？.!?]$/.test(trimmed)) return trimmed;
    return lang && lang.startsWith('en') ? `${trimmed}.` : `${trimmed}。`;
}

/** 后端查回来的状态对应的板面词。
 *
 * 板面（进程内 + catalog）可能比任务本身旧：用户问的时候任务已经跑完了，
 * 板面还写着「进行中」。查回来就跟着翻。 */
export function stewardBoardStatusForState(state: string): string {
    switch ((state || '').toLowerCase()) {
        case 'completed': return '已完成';
        case 'failed': return '需要处理';
        case 'cancelled': return '已取消';
        case 'queued': return '排队中';
        default: return '';
    }
}

/** 查过之后的答复：真实状态 + 任务自己那一段话。
 *
 * 用户问的是「怎么样了」，他要的是这件事的答案，不是「进行中」这三个字。
 * 查不到就返回空串：宿主那句已经在屏幕上了，不用它来补。 */
export function stewardStatusReplyFromView(view: StewardTaskStatusView, label: string, lang?: string): string {
    const name = (label || view.name || '').trim();
    const quoted = name
        ? localizeText(lang, `"${name}"`, `「${name}」`, `「${name}」`)
        : localizeText(lang, 'The task', '这项任务', '這項任務');
    const where = stewardPlaceSuffix(
        view.location === 'cloud' ? 'cloud' : view.location === 'remote_device' ? 'remote' : undefined,
        lang,
    );
    const round = Number(view.round || 0);
    const roundText = round > 0
        ? localizeText(lang, `, round ${round}`, `，第 ${round} 轮`, `，第 ${round} 輪`)
        : '';
    const detail = stewardSpokenLine(clipRunes((view.text || '').trim(), 300), lang);
    const failure = stewardSpokenLine(clipRunes((view.error || view.end_detail || '').trim(), 220), lang);
    switch ((view.status || '').toLowerCase()) {
        case 'running':
            return detail
                ? localizeText(
                    lang,
                    `${quoted} is still running${where}${roundText}. It just said: ${detail} I am watching it and will report the moment it lands.`,
                    `${quoted}还在跑${where}${roundText}。它刚说：${detail}我盯着它，一有结果马上告诉你。`,
                    `${quoted}還在跑${where}${roundText}。它剛說：${detail}我盯著它，一有結果馬上告訴你。`,
                )
                : localizeText(
                    lang,
                    `${quoted} is still running${where}${roundText}. I am watching it and will report the moment it lands.`,
                    `${quoted}还在跑${where}${roundText}。我盯着它，一有结果马上告诉你。`,
                    `${quoted}還在跑${where}${roundText}。我盯著它，一有結果馬上告訴你。`,
                );
        case 'completed':
            return detail
                ? localizeText(
                    lang,
                    `${quoted} is done${where}${roundText}. Result: ${detail}`,
                    `${quoted}跑完了${where}${roundText}。结果：${detail}`,
                    `${quoted}跑完了${where}${roundText}。結果：${detail}`,
                )
                : localizeText(
                    lang,
                    `${quoted} is done${where}${roundText}.`,
                    `${quoted}跑完了${where}${roundText}。`,
                    `${quoted}跑完了${where}${roundText}。`,
                );
        case 'failed':
            return failure
                ? localizeText(
                    lang,
                    `${quoted} did not make it${where}${roundText}: ${failure} Say the word and I will have it try again.`,
                    `${quoted}这一轮没跑成${where}${roundText}：${failure} 你说一声我就让它再试一次。`,
                    `${quoted}這一輪沒跑成${where}${roundText}：${failure} 你說一聲我就讓它再試一次。`,
                )
                : localizeText(
                    lang,
                    `${quoted} did not make it${where}${roundText}. Say the word and I will have it try again.`,
                    `${quoted}这一轮没跑成${where}${roundText}。你说一声我就让它再试一次。`,
                    `${quoted}這一輪沒跑成${where}${roundText}。你說一聲我就讓它再試一次。`,
                );
        case 'queued': {
            const position = Number(view.queue_position || 0);
            const positionText = position > 1
                ? localizeText(lang, ` (position ${position})`, `（排第 ${position} 位）`, `（排第 ${position} 位）`)
                : '';
            return localizeText(
                lang,
                `${quoted} is queued${positionText}. It will start by itself when the tasks ahead finish.`,
                `${quoted}正在排队${positionText}，前面的任务结束后会自动开始。`,
                `${quoted}正在排隊${positionText}，前面的任務結束後會自動開始。`,
            );
        }
        case 'cancelled':
            return localizeText(
                lang,
                `${quoted} was cancelled.`,
                `${quoted}已经取消了。`,
                `${quoted}已經取消了。`,
            );
        case 'waiting':
            return localizeText(
                lang,
                `${quoted} is stopped at a confirmation gate${where} — it needs your nod.`,
                `${quoted}停在一个确认门上${where}，等你点个头。`,
                `${quoted}停在一個確認門上${where}，等你點個頭。`,
            );
        case 'idle':
            return localizeText(
                lang,
                `${quoted} is not running right now${where}.`,
                `${quoted}现在没有在跑${where}。`,
                `${quoted}現在沒有在跑${where}。`,
            );
        default:
            return '';
    }
}


/** 后端 BubaoTaskProgress 返回的结构化进度快照（P0-4）。 */
export interface StewardTaskProgressView {
    project_path?: string;
    task_id?: string;
    run_id?: string;
    name?: string;
    mode?: string;
    location?: string;
    provider_effective?: string;
    model_effective?: string;
    permission?: StewardTaskPermission;
    status?: string;
    status_raw?: string;
    outcome?: string;
    waiting?: { confirmation_kind?: string; confirmation_id?: string; commands_summary?: string };
    error?: string;
    end_reason?: string;
    end_detail?: string;
    stop?: { class?: string; source?: string; reason?: string; at?: string; step_id?: string; deadline?: string };
    started_at?: string;
    finished_at?: string;
    elapsed_seconds?: number;
    last_activity_at?: string;
    last_activity_age_seconds?: number;
    steps?: Array<Record<string, unknown>>;
    step_counts?: { total?: number; done?: number; running?: number; failed?: number; pending?: number; blocked?: number };
    check_counts?: { total?: number; ok?: number; failed?: number; stale?: number };
    children?: Array<{ name?: string; status?: string; progress?: string; review_pending?: boolean }>;
    current?: { kind?: string; text?: string };
    incidents?: Array<{ kind?: string; title?: string; attempts?: number; last_at?: string }>;
    candidates?: Array<{ project_path?: string; name?: string; status?: string }>;
    text?: string;
    round?: number;
}

/** 把秒数说成一句人话（不估算，只报已用时长）。 */
function stewardDurationSecondsText(seconds: number, lang?: string): string {
    const total = Math.max(0, Math.floor(seconds));
    if (total < 60) {
        return localizeText(lang, `${total}s`, `${total} 秒`, `${total} 秒`);
    }
    const minutes = Math.floor(total / 60);
    if (minutes < 60) {
        return localizeText(lang, `${minutes} min`, `${minutes} 分钟`, `${minutes} 分鐘`);
    }
    const hours = Math.floor(minutes / 60);
    const rest = minutes % 60;
    if (rest === 0) {
        return localizeText(lang, `${hours} h`, `${hours} 小时`, `${hours} 小時`);
    }
    return localizeText(lang, `${hours} h ${rest} min`, `${hours} 小时 ${rest} 分钟`, `${hours} 小時 ${rest} 分鐘`);
}

/** 这句问句是不是在问「还要多久」。ETA 不许估算，只报已用时与步骤进度。 */
export function stewardAskWantsEta(text: string): boolean {
    const trimmed = (text || "").trim();
    if (!trimmed) return false;
    return /还要多久|还要多长时间|多久能|多久才|什么时候能好|什么时候好|得多长时间|要多久|how\s+long|when\s+will\b.*\b(done|finish|finished)/i.test(trimmed);
}

/** 结构化进度视图的答复（P0-4）。
 *
 * 所有事实都来自宿主：步骤序号、当前在做什么、停在哪、多久没新活动、
 * 未结异常。不估算还要多久，不把「最后输出」说成当前步骤，读不到就说
 * 读不到。 */
export function stewardProgressReplyFromView(
    view: StewardTaskProgressView | null | undefined,
    label: string,
    lang?: string,
    question?: string,
): string {
    if (!view) return "";
    const name = (label || view.name || "").trim();
    const quoted = name
        ? localizeText(lang, `"${name}"`, `「${name}」`, `「${name}」`)
        : localizeText(lang, "The task", "这项任务", "這項任務");
    const candidates = Array.isArray(view.candidates) ? view.candidates.filter((item) => item && (item.name || item.project_path)) : [];
    if (candidates.length > 0) {
        const shown = candidates.slice(0, 5).map((item) => {
            const itemName = (item.name || item.project_path || "").trim();
            const path = (item.project_path || "").trim();
            return path && itemName !== path ? `${itemName}（${path}）` : itemName;
        }).join("、");
        return localizeText(
            lang,
            `"${name}" matches ${candidates.length} tasks: ${shown}. Which one do you mean?`,
            `跟「${name}」对得上的任务有 ${candidates.length} 件：${shown}。你想看哪一件？`,
            `跟「${name}」對得上的任務有 ${candidates.length} 件：${shown}。你想看哪一件？`,
        );
    }
    const status = (view.status || "").toLowerCase();
    const statusRaw = (view.status_raw || "").toLowerCase();
    const current = view.current || { kind: "", text: "" };
    const currentKind = (current.kind || "").toLowerCase();
    const currentText = (current.text || "").trim();
    const where = stewardPlaceSuffix(
        view.location === "cloud" ? "cloud" : view.location === "remote_device" ? "remote" : undefined,
        lang,
    );
    // 读不到：宿主明确说读不到，不编。
    if (currentKind === "unknown" && (status === "unknown" || !status)) {
        return currentText || localizeText(lang, `I cannot read the state of ${quoted}.`, `读不到${quoted}的状态。`, `讀不到${quoted}的狀態。`);
    }
    // 排队中（P2-1）：如实说在排队，不冒充进行中，也不说在等人确认。
    if (status === "queued" || currentKind === "queued") {
        const queuedText = currentText || localizeText(lang, "queued", "排队中", "排隊中");
        return localizeText(
            lang,
            `${quoted}: ${queuedText}. It will start by itself when the tasks ahead finish.`,
            `${quoted}：${queuedText}。前面的任务结束后会自动开始。`,
            `${quoted}：${queuedText}。前面的任務結束後會自動開始。`,
        );
    }
    const facts: string[] = [];
    const elapsed = Number(view.elapsed_seconds || 0);
    const elapsedText = elapsed > 0
        ? localizeText(lang, `elapsed ${stewardDurationSecondsText(elapsed, lang)}`, `已运行 ${stewardDurationSecondsText(elapsed, lang)}`, `已運行 ${stewardDurationSecondsText(elapsed, lang)}`)
        : "";
    const activityAge = Number(view.last_activity_age_seconds || 0);
    const activityText = activityAge > 0
        ? localizeText(lang, `last activity ${stewardDurationSecondsText(activityAge, lang)} ago`, `最近活动在 ${stewardDurationSecondsText(activityAge, lang)}前`, `最近活動在 ${stewardDurationSecondsText(activityAge, lang)}前`)
        : "";
    if (elapsedText) facts.push(elapsedText);
    if (activityText) facts.push(activityText);
    const permissionLabel = stewardPermissionLabel(view.permission, lang);
    if (permissionLabel) {
        facts.push(localizeText(lang, `authorization: ${permissionLabel}`, `授权：${permissionLabel}`, `授權：${permissionLabel}`));
    }
    const durationSuffix = facts.length > 0 ? localizeText(lang, ` (${facts.join(", ")})`, `（${facts.join("，")}）`, `（${facts.join("，")}）`) : "";
    const incidentNote = (() => {
        const list = Array.isArray(view.incidents) ? view.incidents.filter((item) => item && (item.title || item.kind)) : [];
        if (list.length === 0) return "";
        const parts = list.slice(0, 3).map((item) => {
            const title = (item.title || item.kind || "").trim();
            const attempts = Math.max(1, Number(item.attempts || 1));
            return localizeText(lang, `${title} (x${attempts})`, `${title}（出现 ${attempts} 次）`, `${title}（出現 ${attempts} 次）`);
        });
        const already = parts.some((part) => currentText.includes(part.split("（")[0].split(" (")[0]));
        if (already) return "";
        return localizeText(lang, ` Open incidents: ${parts.join("; ")}.`, `未结异常：${parts.join("、")}。`, `未結異常：${parts.join("、")}。`);
    })();
    const stepLine = (() => {
        if (currentKind === "step_running" && currentText) {
            return currentText.replace("步：", "步 · ");
        }
        return "";
    })();
    const wantsEta = stewardAskWantsEta(question || "");
    const etaPrefix = wantsEta
        ? localizeText(lang, "I cannot estimate how long it will take. ", "没法估算还要多久；", "沒法估算還要多久；")
        : "";
    // 正在跑。
    if (status === "running") {
        if (currentKind === "stalled") {
            return `${etaPrefix}${quoted}${localizeText(lang, " is still running ", "还在跑", "還在跑")}${where}${durationSuffix}。${currentText}${incidentNote}`;
        }
        if (currentKind === "waiting_confirmation") {
            return `${etaPrefix}${quoted}${localizeText(lang, " is stopped at a confirmation gate", "停在一个确认门上")}${where}${durationSuffix}。${currentText}${incidentNote}`;
        }
        if (currentKind === "step_running" && stepLine) {
            const tail = localizeText(lang, ". ", "。", "。");
            return `${etaPrefix}${quoted}${localizeText(lang, " is at ", "在跑", "在跑")}${stepLine}${durationSuffix}${tail}${incidentNote}`;
        }
        if (currentKind === "step_blocked" && currentText) {
            return `${etaPrefix}${quoted}${localizeText(lang, " is stuck: ", "卡住了：", "卡住了：")}${currentText}${durationSuffix}${incidentNote}`;
        }
        if (currentKind === "children" && currentText) {
            return `${etaPrefix}${quoted}${localizeText(lang, " is running sub-tasks: ", "正在跑子任务：", "正在跑子任務：")}${currentText}${durationSuffix}${incidentNote}`;
        }
        if (currentKind === "last_output" && currentText) {
            return `${etaPrefix}${quoted}${localizeText(lang, " is still running", "还在跑")}${where}${durationSuffix}。${currentText}${incidentNote}`;
        }
        const said = clipRunes((view.text || "").trim(), 300);
        if (said) {
            return `${etaPrefix}${quoted}${localizeText(lang, " is still running", "还在跑")}${where}${durationSuffix}${localizeText(lang, ". It just said: ", "。它刚说：", "。它剛說：")}${stewardSpokenLine(said, lang)}${localizeText(lang, " I am watching it and will report the moment it lands.", "我盯着它，一有结果马上告诉你。", "我盯著它，一有結果馬上告訴你。")}${incidentNote}`;
        }
        return `${etaPrefix}${quoted}${localizeText(lang, " is still running", "还在跑")}${where}${durationSuffix}。${incidentNote}`;
    }
    // 等确认 / 待审阅。
    if (status === "waiting" || status === "needs_confirmation") {
        if (statusRaw === "waiting_review") {
            const summary = currentText || clipRunes((view.text || "").trim(), 160);
            return `${quoted}${localizeText(lang, " has a sub-task result waiting for your review", "有子任务结果待你审阅")}${where}${durationSuffix}${localizeText(lang, ". ", "：", "：")}${summary}`;
        }
        const waitingFact = view.waiting;
        const subject = currentText
            || (waitingFact?.commands_summary ? localizeText(lang, `confirmation ${waitingFact.commands_summary}`, `确认 ${waitingFact.commands_summary}`, `確認 ${waitingFact.commands_summary}`) : "")
            || localizeText(lang, "a confirmation gate", "确认门", "確認門");
        return `${quoted}${localizeText(lang, " is stopped at a confirmation gate", "停在一个确认门上")}${where}${durationSuffix}${localizeText(lang, ": ", "：", "：")}${subject}${localizeText(lang, " — it needs your nod.", "，需要你点个确认。", "，需要你點個確認。")}${incidentNote}`;
    }
    // 状态不明（blocked_unknown）。
    if (status === "unknown" && statusRaw && statusRaw !== "unknown") {
        return `${quoted}${localizeText(lang, " has an unknown state: the backend reported ", "状态不明：后端报的是 ", "狀態不明：後端報的是 ")}${statusRaw}。${currentText}${durationSuffix}`;
    }
    // 等待审阅但状态词不是 waiting 时也认原词。
    if (statusRaw === "waiting_review") {
        const summary = currentText || clipRunes((view.text || "").trim(), 160);
        return `${quoted}${localizeText(lang, " has a sub-task result waiting for your review: ", "有子任务结果待你审阅：", "有子任務結果待你審閱：")}${summary}`;
    }
    // 已停止 / 已结束 / 失败 / 取消。
    if (currentKind === "stopped" && currentText) {
        return `${quoted}${localizeText(lang, " stopped: ", "这一步停下了：", "這一步停下了：")}${currentText}${durationSuffix}${incidentNote}`;
    }
    if (status === "completed") {
        const result = clipRunes((view.text || currentText || "").trim(), 300);
        if (result) {
            return `${quoted}${localizeText(lang, " is done", "跑完了", "跑完了")}${where}${durationSuffix}${localizeText(lang, ". Result: ", "。结果：", "。結果：")}${stewardSpokenLine(result, lang)}${incidentNote}`;
        }
        return `${quoted}${localizeText(lang, " is done", "跑完了", "跑完了")}${where}${durationSuffix}。${incidentNote}`;
    }
    if (status === "failed") {
        const failure = clipRunes((view.error || view.end_detail || currentText || view.text || "").trim(), 220);
        if (failure) {
            return `${quoted}${localizeText(lang, " did not make it", "这一轮没跑成", "這一輪沒跑成")}${where}${durationSuffix}：${stewardSpokenLine(failure, lang)}${incidentNote}`;
        }
        return `${quoted}${localizeText(lang, " did not make it", "这一轮没跑成", "這一輪沒跑成")}${where}${durationSuffix}。${incidentNote}`;
    }
    if (status === "cancelled") {
        return `${quoted}${localizeText(lang, " was cancelled", "已经取消了", "已經取消了")}${durationSuffix}。${incidentNote}`;
    }
    if (status === "idle") {
        return `${quoted}${localizeText(lang, " is not running right now", "现在没有在跑", "現在沒有在跑")}${where}。${incidentNote}`;
    }
    if (currentText) {
        return `${quoted}：${currentText}${durationSuffix}${incidentNote}`;
    }
    return "";
}
/** Where the status answer comes from, for diagnostics: the live board, the
 * persisted task list, or nowhere. The workbench logs it on every status
 * turn so a wrong-tier answer shows up in the log instead of a guess. */
export interface StewardStatusResolution {
    tier: 'board' | 'catalog' | 'none';
    name: string;
    status: string;
    /** The task directory. The workbench hands it to the backend to read the
     *  task's real state — the board only knows 「在不在」. */
    projectPath?: string;
    /** The short name 布宝 says out loud. */
    label?: string;
    /** Where it runs: local, cloud, or remote. */
    place?: StewardPlace;
}

/** 状态问句指的是哪一件事：名字、状态、目录、跑在哪儿。 */
export function resolveStewardStatusTarget(text: string): StewardStatusResolution {
    const target = stewardStatusTarget(text, tasks) || stewardCatalogTarget(text);
    if (target) return stewardStatusResolutionFor(target);
    return { tier: 'none', name: statusQueryTaskName(text), status: '' };
}

/** 一行任务的状态答话要用的一切：名字、状态、目录、跑在哪儿。 */
function stewardStatusResolutionFor(target: StewardTask): StewardStatusResolution {
    return {
        tier: target.id.startsWith('catalog:') ? 'catalog' : 'board',
        name: (target.name || target.goal || '').trim(),
        label: stewardTaskLabel(target),
        status: target.status,
        projectPath: (target.projectPath || '').trim(),
        place: target.place,
    };
}

/** 一行可能被点到的那几个写法：行名、目标、短名。算一次，够扫所有消息。 */
interface StewardContextCandidate {
    row: StewardTask;
    keys: string[];
}

/** 板面和任务列表里可能指代的事：板面行 + 任务清单行（同一个目录只留一行
 * —— 板面知道得更准）。 */
function stewardContextCandidates(): StewardContextCandidate[] {
    const out: StewardContextCandidate[] = [];
    const seen = new Set<string>();
    const add = (row: StewardTask) => {
        const key = (row.projectPath || row.name || '').trim().toLowerCase();
        if (!key || seen.has(key)) return;
        seen.add(key);
        const keys = [row.name, row.goal, stewardTaskLabel(row)]
            .map((value) => (value || '').trim().toLowerCase())
            .filter((value) => Array.from(value).length >= 2);
        out.push({ row, keys });
    };
    for (const row of tasks) add(row);
    for (const row of catalogRows) add(catalogRowTask(row, catalogLivePaths));
    return out;
}

/** 话里引用的名字（「写周报」）：答复点出来的那件事。 */
function stewardQuotedNames(text: string): string[] {
    const out: string[] = [];
    const pattern = /[「『“"]\s*([^「』“”"\n]{2,40})\s*[」』”"]/g;
    let match = pattern.exec(text);
    while (match) {
        const name = (match[1] || '').trim();
        if (name) out.push(name);
        match = pattern.exec(text);
    }
    return out;
}

/** 这段话点到这一行了吗：行名、目标或引号里引用的名字对得上就算。
 *
 * quoted 是这段话里引号引出来的名字 —— 一段话只解一次（引号正则跑一遍就够，
 * 板面几百行时不该每行再跑一遍）。 */
function stewardRowMentioned(
    text: string,
    candidate: StewardContextCandidate,
    quoted: readonly string[],
): boolean {
    const haystack = (text || '').toLowerCase();
    if (!haystack.trim()) return false;
    for (const key of candidate.keys) {
        if (haystack.includes(key)) return true;
        // 答复里引用的名字可能被截短（20 字 + 省略号）：前半截对得上也算。
        const runes = Array.from(key);
        if (runes.length > 20 && haystack.includes(runes.slice(0, 20).join(''))) return true;
    }
    for (const name of quoted) {
        const lower = name.toLowerCase();
        if (candidate.keys.some((key) => key.includes(lower) || lower.includes(key))) return true;
    }
    return false;
}

/** 指代问到的那件事：板面那一行 + 它的一切。 */
export interface StewardContextTarget {
    /** 板面（任务列表）那一行。 */
    row: StewardTask;
    /** 它的一切：名字、状态、目录、跑在哪儿。 */
    resolution: StewardStatusResolution;
}

/**
 * 「这个事呢？」指的是哪一件：从上下文里找最近点到过的那件事。
 *
 * 找法：最近的消息里点到的那一行（助手答复里引用的名字、用户自己说的事名
 * 都算）。一条消息点到多件 —— 指代不清；整段上下文都没点到、板面上却只有
 * 一件事 —— 那就是它；否则追问用户（`stewardClarifyTargetReply`）。
 *
 * texts 是从新到旧的消息。
 */
export function resolveStewardContextTarget(recentTexts: readonly string[]): StewardContextTarget | null {
    const rows = stewardContextCandidates();
    if (rows.length === 0) return null;
    const texts = (recentTexts || [])
        .map((text) => String(text || ''))
        .filter((text) => !!text.trim());
    for (const text of texts) {
        // 引号里的名字一段话只解一次：板面几百行时不该每行再跑一遍正则。
        const quoted = stewardQuotedNames(text);
        const hits = rows.filter((candidate) => stewardRowMentioned(text, candidate, quoted));
        if (hits.length === 1) return stewardContextTarget(hits[0].row);
        // 指代不清：别自己猜一件。
        if (hits.length > 1) return null;
    }
    if (rows.length === 1) return stewardContextTarget(rows[0].row);
    return null;
}

/** 指代问到的那件事，它的一切。 */
function stewardContextTarget(row: StewardTask): StewardContextTarget {
    return { row, resolution: stewardStatusResolutionFor(row) };
}

/** 指代不到时追问用户：问清是哪一件，别自己猜一件。 */
export function stewardClarifyTargetReply(lang?: string): string {
    return localizeText(
        lang,
        'Which one do you mean? Give me its name (or what it is doing) and I will check its status.',
        '你说的是哪一件？把名字说给我（或者告诉我它在做什么），我就去查它的状态。',
        '你說的是哪一件？把名字說給我（或者告訴我它在做什麼），我就去查它的狀態。',
    );
}

export function resolveStewardStatus(text: string): StewardStatusResolution {
    return resolveStewardStatusTarget(text);
}

/** The persisted task list, noted by the workbench whenever its catalog
 * changes. The board is process-local: after an app restart it is empty,
 * but the task list still knows the tasks this panel handed out — a status
 * question must still find them there instead of going off to investigate. */
let catalogRows: ResumeCatalogRow[] = [];
let catalogLivePaths: readonly string[] = [];

export function noteStewardCatalog(rows: readonly ResumeCatalogRow[] | undefined, livePaths: readonly string[] = []): void {
    catalogRows = (rows || []).map((row) => ({
        name: row.name,
        project_path: row.project_path,
        status: row.status,
        has_output: row.has_output,
        active_workflow: row.active_workflow ? { ...row.active_workflow } : null,
        last_activity: row.last_activity,
    }));
    catalogLivePaths = livePaths.slice();
}

/** The status word a catalog row reads as, in board vocabulary. */
function stewardCatalogStatus(item: ResumeCatalogRow, livePaths: readonly string[]): string {
    const path = (item.project_path || '').trim();
    if (path && livePaths.some((live) => sameStewardPath(live, path))) return '进行中';
    if (catalogTaskLooksCancelled(item)) return '已取消';
    if (catalogTaskLooksFinished(item)) return '已完成';
    if (catalogTaskLooksFailed(item)) return '需要处理';
    return catalogOpenStatus(item, false) || '进行中';
}

function catalogRowTask(row: ResumeCatalogRow, livePaths: readonly string[]): StewardTask {
    const name = (row.name || '').trim();
    const path = (row.project_path || '').trim();
    const recency = Date.parse(row.last_activity || '') || 0;
    return {
        id: `catalog:${path || name}`,
        name,
        goal: '',
        status: stewardCatalogStatus(row, livePaths),
        recency,
        hostAuthored: false,
        referenceFiles: [],
        projectPath: path,
        standing: stewardStanding(row.active_workflow?.phase),
    };
}

/** The catalog row the status question is about, same three passes as the
 * board: a row name inside the sentence, then a peeled name a row's own
 * name contains, then 「刚才的任务」 → the row with the latest activity. */
function stewardCatalogTarget(text: string): StewardTask | null {
    if (catalogRows.length === 0) return null;
    const lower = text.trim().toLowerCase();
    let best: StewardTask | null = null;
    let bestLen = 0;
    let newest: { task: StewardTask; recency: number } | null = null;
    for (const row of catalogRows) {
        const name = (row.name || '').trim();
        const path = (row.project_path || '').trim();
        if (!name && !path) continue;
        const task = catalogRowTask(row, catalogLivePaths);
        const recency = Date.parse(row.last_activity || '') || 0;
        if (!newest || recency >= newest.recency) newest = { task, recency };
        if (name.length >= 2 && !rowNameIsProgressQuestion(name) && lower.includes(name.toLowerCase())) {
            if (name.length > bestLen) {
                best = task;
                bestLen = name.length;
            }
        }
    }
    if (best) return best;
    const asked = statusQueryTaskName(text).toLowerCase();
    if (asked) {
        let hit: StewardTask | null = null;
        let hitLen = 0;
        for (const row of catalogRows) {
            const name = (row.name || '').trim().toLowerCase();
            if (!name || !(name.includes(asked) || asked.includes(name))) continue;
            // Same rule as the board: the row whose name is closest to the
            // ask is the one the sentence means — an old turn that became a
            // task keeps the whole question as its name, and it must not win
            // over the task the sentence actually names.
            if (!hit || name.length < hitLen) {
                hit = catalogRowTask(row, catalogLivePaths);
                hitLen = name.length;
            }
        }
        if (hit) return hit;
        // 剥出来的名字对不上，就拿话题去认领。
        const topic = stewardCatalogTopicTarget(text);
        if (topic) return topic;
        // null when neither the board nor the list has it.
        return null;
    }
    const topic = stewardCatalogTopicTarget(text);
    if (topic) return topic;
    return newest?.task || null;
}

/** 问句的话题认领持久任务列表里的哪一行。 */
function stewardCatalogTopicTarget(text: string): StewardTask | null {
    const topic = statusQueryTopic(text);
    if (!topic || catalogRows.length === 0) return null;
    let best: StewardTask | null = null;
    let bestLen = 0;
    for (const row of catalogRows) {
        const name = (row.name || '').trim();
        if (!name || rowNameIsProgressQuestion(name)) continue;
        const hit = statusTopicHit(topic, name, '');
        if (hit === 0) continue;
        if (!best || hit > bestLen) {
            best = catalogRowTask(row, catalogLivePaths);
            bestLen = hit;
        }
    }
    return best;
}

/** 板面普查的问法：「现在有几个运行中的任务?」
 *
 * 这是管理类问句：问的是板面上有几件事在跑，不是要布宝再开一件活。旧版
 * 把它当成新活，板面上就多了一条名字是问句本身的垃圾任务 —— 用户问的
 * 明明是件数，板面却把它当成要交待的事。 */
const CENSUS_COUNT_PATTERN = /(几|多少|how\s+many|number\s+of|count\s+of)/i;
/** 问的是任务，不是别的活。 */
const CENSUS_TASK_PATTERN = /(任务|工作项|活儿|tasks?|jobs?)/i;
/** 动词后面跟着一个数（「建三个任务」「先跑一下这几个任务」）是交待活儿，
 * 不是问件数。 */
const CENSUS_HANDOUT_ADJACENT_PATTERN =
    /(建|创建|新建|新增|做|写|跑|安排|布置|派|派发|加|增|弄|搞|执行|启动|改|修改|停止|停|来|先)\s*(?:出|下|一|个|些|点|一下)?\s*(?:现在|目前|一共|总共|还|同时)?\s*(?:[0-9０-９]+|[一二三四五六七八九十两]|几|多少)/;
/** 件数后面跟着一句动作（「这几个任务跑一下」）也是要活。
 *
 * 问句里的动词是状态（「有几个任务在跑」），要活里的动词是命令
 * （「跑一下」「写一遍」）—— 带上「一下/一遍/掉」才认得住。 */
const CENSUS_HANDOUT_IMPERATIVE_PATTERN =
    /(?:几|多少)\s*(?:个|条|项|件)?[^，。？！!?\n]{0,12}?(?:跑一下|跑一遍|跑掉|写一下|写一遍|写掉|做一下|做一遍|做掉|处理一下|处理掉|整理一下|整理掉|执行一下|执行掉|启动一下|跑跑|做做)/;
/** 这些词只出现在交待活儿的话里；状态词（「执行中」）不算。 */
const CENSUS_HANDOUT_ANYWHERE_PATTERN =
    /(创建|新建|新增|安排|布置|派发|整理|归档|分类|归拢|翻译|分析|总结|编译|测试|修复|调试|修改|发送|导出|分享|部署|重启|重跑|重来|再来|重新|清空|清理|重置)/;

/** 这句话问的是板面的件数吗？
 *
 * 三件事同时成立才算：句子里有数量词、有「任务」、没有一个动词在交待
 * 活儿。后半句在交待新活的整句（「有几个在跑，顺便把北京天气查了」）也
 * 是要活，不是问数。 */
export function isStewardCensusUtterance(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    if (!CENSUS_COUNT_PATTERN.test(trimmed)) return false;
    if (!CENSUS_TASK_PATTERN.test(trimmed)) return false;
    if (CENSUS_HANDOUT_ADJACENT_PATTERN.test(trimmed)) return false;
    if (CENSUS_HANDOUT_IMPERATIVE_PATTERN.test(trimmed)) return false;
    if (CENSUS_HANDOUT_ANYWHERE_PATTERN.test(stripTopicActionModifiers(trimmed))) return false;
    const clauses = trimmed.split(/[,，。;；！!？?\n]/).filter((clause) => clause.trim() !== '');
    if (clauses.length > 1 && /查|搜|写|做|跑|整理|翻译|分析|总结|看看|也/.test(clauses.slice(1).join(''))) return false;
    return true;
}

/**
 * 清单问句的枚举词：「有哪些」「哪些」「哪几个」。
 *
 * 它问的是「有哪些」，不是「给我做一件」—— 布宝自己翻任务清单，把对得上
 * 的名字念出来。旧版把它当成新活，板面上就多了一条名字是问句本身的垃圾
 * 任务（「龙芯开发相关的任务有哪些？」被开成了「龙芯开发相关的任务有哪…」）。
 */
const LIST_ENUM_PATTERN = /(哪些|哪几个|哪几件|啥|什么|都是什么|列出|列一下|罗列|列举)/;
const LIST_ENUM_EN_PATTERN = /\b(which|what)\s+tasks?\b|\blist\s+(all\s+|the\s+)?tasks?\b/i;
/** 疑问语气：句尾的「吗」「？」，或者「跟我说…」这种问法。
 *
 * 「还有跟天气有关的事吗」没有枚举词 —— 问的是「有没有」，靠这句尾巴认。 */
const LIST_ASK_PATTERN = /(跟我说|告诉我|说说|有没有|还有吗|还有没有)/u;
const LIST_ASK_TAIL = /(吗|\?|？)\s*$/u;
/** 句尾疑问要成一句「还有…吗」才算清单问句：裸问号问的是那一件，不是
 * 板上的一类（「这个事呢？」问的是那件活）。 */
const LIST_CLASS_HINT = /(还有|有关|相关|关于)/u;
/** 「还有跟天气有关的事」：没有问号也没有枚举词 —— 「还有…的事/任务」这
 * 个形状本身就是问板面（还有别的吗）。 */
const LIST_REMAINING_PATTERN = /^(?:还|另外|此外)(?:有|剩)?[^，。？！]{0,24}?(?:事|事情|任务|工作项)(?:吗|呢)?$/u;
/** 问的是「还有什么要我做的」：板面上还没了结的那几件（待办 + 排期）。
 *
 * 「跟我说要安排的事」是这一族 —— 它问的是板面，不是交待活儿。 */
const LIST_PENDING_PATTERN = /(要安排|要做|待办|没做完|还没做完|没做)/u;
/** 问的是任务，不是别的活。
 *
 * 「事」也算：板面上就是那些活，用户说「还有跟天气有关的事吗」问的是同一件事
 * —— 认不出来就会把它当成新活，在板面上开出一条垃圾任务。 */
const LIST_TASK_PATTERN = /(任务|工作项|活儿|事|tasks?|jobs?)/i;

/**
 * 这句话问的是任务清单吗？「龙芯开发相关的任务有哪些？」
 *
 * 三件事同时成立才算：句子里有任务、有枚举词、没有一个动词在交待活儿。
 * 后半句在交待新活的整句（「有哪些任务，顺便把北京天气查了」）是要活，不是
 * 问清单。
 */
export function isStewardListUtterance(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    if (!LIST_TASK_PATTERN.test(trimmed)) return false;
    // 枚举词（「有哪些」）或者疑问语气（「还有…吗」「跟我说…」）。
    const asks = LIST_ENUM_PATTERN.test(trimmed)
        || LIST_ENUM_EN_PATTERN.test(trimmed)
        || LIST_ASK_PATTERN.test(trimmed)
        // 句尾疑问语气得成一句「还有…吗」才算清单问句：裸问号（「这个事
        // 呢？」）问的是那一件，不是板上的一类。
        || (LIST_ASK_TAIL.test(trimmed) && LIST_CLASS_HINT.test(trimmed))
        || LIST_REMAINING_PATTERN.test(trimmed);
    if (!asks) return false;
    // 「任务什么进度」「任务啥情况」是问进度，不是问清单。
    if (/(什么|啥)(进展|进度|情况|状态|结果)/.test(trimmed)) return false;
    // 「北京天气任务怎么样了？」问的是那一件，不是清单。
    if (/(怎么样|怎樣|如何|进展|进度|情况|狀況|状态|狀態|结果|結果)/u.test(trimmed)) return false;
    // 「为什么这个任务失败了」问的是原因，不是清单。
    if (/为什么/.test(trimmed)) return false;
    const clauses = trimmed.split(/[,，。;；！!？?\n]/).filter((clause) => clause.trim() !== '');
    if (clauses.length > 1 && /查|搜|写|做|跑|整理|翻译|分析|总结|看看|也/.test(clauses.slice(1).join(''))) return false;
    if (CENSUS_HANDOUT_ANYWHERE_PATTERN.test(stripTopicActionModifiers(trimmed))) return false;
    if (CENSUS_HANDOUT_IMPERATIVE_PATTERN.test(trimmed)) return false;
    if (CENSUS_HANDOUT_ADJACENT_PATTERN.test(trimmed)) return false;
    return true;
}

/**
 * 「跟我说要安排的事」「还有什么任务要我做的吗」：问的是板面上还没了结的那
 * 几件（待办 + 排期）。
 *
 * 这一族今天会被当成新活 —— 板面上多出一条名字就是问句本身的垃圾任务。
 * 问句的壳（「安排」）跟交待活儿的「安排」是同一个词，靠问句语气分开：
 * 问的是「还有没有」，要的是「去做」。 */
export function isStewardPendingAsk(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    if (!LIST_PENDING_PATTERN.test(trimmed)) return false;
    if (!LIST_TASK_PATTERN.test(trimmed)) return false;
    const asks = LIST_ENUM_PATTERN.test(trimmed)
        || LIST_ENUM_EN_PATTERN.test(trimmed)
        || LIST_ASK_PATTERN.test(trimmed)
        || (LIST_ASK_TAIL.test(trimmed) && LIST_CLASS_HINT.test(trimmed));
    if (!asks) return false;
    // 「任务什么进度」「任务啥情况」是问进度，不是问要安排的事。
    if (/(什么|啥)(进展|进度|情况|状态|结果)/.test(trimmed)) return false;
    if (/为什么/.test(trimmed)) return false;
    // 动词在交待活儿：那是命令，不是问板面。
    if (CENSUS_HANDOUT_IMPERATIVE_PATTERN.test(trimmed)) return false;
    if (CENSUS_HANDOUT_ADJACENT_PATTERN.test(trimmed)) return false;
    return true;
}

/** 清单问句在问什么：哪一面、哪一类事，还是「要安排的那几件」。 */
export interface StewardListAsk extends StewardCensusAsk {
    /** 问的是「还有什么要我做的」：板面上还没了结的那几件 + 排期。 */
    pending: boolean;
}

/**
 * 剥掉尾巴上的状态限定词，必要时先退掉句尾语气/完成助词（「出异常了」
 * 「失败了」）。先直匹配以保住「停了」「完成了」这类词表本身带「了」的短语。
 */
function censusFacetTail(
    body: string,
): { word: string; facet: StewardCensusQuestion; rest: string; negated: boolean } | null {
    const direct = censusFacetEdge(body, true);
    if (direct) return direct;
    const trimmed = (body || '').replace(/[了吗呢吧的]$/u, '').trim();
    if (trimmed && trimmed !== body) {
        return censusFacetEdge(trimmed, true);
    }
    return null;
}

/**
 * 清单问句剥出状态面和话题：「有没有出异常的任务？」→ { question: 'flagged', topic: '' }，
 * 「龙芯开发相关的任务有哪些？」→ { question: 'total', topic: '龙芯开发' }。
 *
 * 与件数问句（stewardCensusAsk）共用同一份状态面词表与否定判读：状态词剥成
 * facet，不再残留进 topic 当关键字去字面硬匹任务名。
 */
function parseStatusListAsk(text: string): StewardCensusAsk {
    let body = ((text || '').trim().split(/[,，。;；！!？?\n]/)[0] || '').trim();
    body = body.replace(/^(请问|帮我|麻烦|替我|给我看看|看看|我想知道|我想看|想看|告诉我|跟我说|说说|列出|列一下|罗列|列举)/i, '').trim();
    // 时间/范围副词不是话题，必须在按「有哪些/有没有」切分之前剥掉，
    // 否则「现在有哪些天气相关的任务？」会把「现在」当成 before、把后半句的话题丢掉。
    body = body.replace(/^(?:现在|目前|当前|今天|一共|总共|到底|究竟|板面上?|任务列表里?|清单里?)\s*/u, '').trim();
    let facet: StewardCensusQuestion = 'total';
    let negated = false;
    // 枚举词 / 「有没有」：
    //   - 「龙芯开发相关的任务有哪些」→ before=「龙芯开发相关的任务」
    //   - 「有哪些任务在运行」→ after=「任务在运行」
    //   - 「有没有出异常的任务」→ after=「出异常的任务」（不能只剥「有」留下「没有出异常」）
    //   - 「龙芯相关的任务有没有出异常的」→ before=话题、after=状态面
    const splitRe = /(?:还有没有|有没有)|(?:有|都|还)?(?:哪些|哪几个|哪几件|啥|什么|都是什么)|(?:\b(?:which|what)\b)/i;
    const match = splitRe.exec(body);
    if (match) {
        const before = body.slice(0, match.index).trim();
        const after = body.slice(match.index + match[0].length).trim();
        if (before.length >= 2) {
            body = before;
            const afterClean = after.replace(/(的)?(任务|工作项|活儿|tasks?|jobs?)$/i, '').replace(/的$/u, '').trim();
            const afterEdge = censusFacetTail(afterClean) || censusFacetEdge(afterClean, false);
            if (afterEdge) {
                facet = afterEdge.facet;
                negated = afterEdge.negated;
            }
        } else {
            body = after;
        }
    }
    // 状态限定词在两头：先看尾巴（「任务在运行」），再看脑袋（「在运行的任务」）。
    if (facet === 'total') {
        const edge = censusFacetTail(body) || censusFacetEdge(body, false);
        if (edge) {
            facet = edge.facet;
            negated = edge.negated;
            body = edge.rest;
        }
    }
    body = body.replace(/(的)?(任务|工作项|活儿|tasks?|jobs?)$/i, '').trim();
    body = body.replace(/^(任务|工作项|活儿|tasks?|jobs?)(的)?/i, '').trim();
    body = body.replace(/的$/u, '').trim();
    // 剥掉「任务」之后剩下的还是一面的话（「出异常」「在跑」「已结束」）：
    // 那是哪一面，不是哪一类事。
    if (facet === 'total') {
        const core = censusFacetTail(body) || censusFacetEdge(body, false);
        if (core) {
            facet = core.facet;
            negated = core.negated;
            body = core.rest;
        }
    }
    // 没贴在状态面上的否定词：问句的零碎字，不是话题的一部分。
    body = censusStripStrayNegation(body);
    // 「所有任务」「全部任务」不是一类事，是一个集合：剥掉就没有话题了。
    body = body.replace(/^(所有|全部|一切|all|everything)/i, '').trim();
    body = body.replace(/的$/u, '').trim();
    body = body.replace(/(相关|有关|关于)(的)?/u, '').trim();
    body = body.replace(/^(我|我们|你|您|咱们)(交代|交待|布置|安排)的?/u, '').trim();
    // 开头那个「跟/和」可能是词的一部分（「跟踪」「和谐」）：剥完只剩一个字就留着原来那个。
    const beforeShell = body;
    body = body.replace(/^(关于|有关|相关|跟|和|与|的|都|还有|还|有(?!关|系)|在)/u, '').trim();
    if (Array.from(body).length < 2 && Array.from(beforeShell).length >= 2) body = beforeShell;
    body = body.replace(/的$/u, '').trim();
    // 壳（问句的零碎字）不是话题：「还有跟天气有关的事吗」→「天气」。
    body = stripTopicShell(body);
    if (!body || CENSUS_TOPIC_FILLER.test(body) || Array.from(body).length < 2) {
        return { question: facet, topic: '', negated };
    }
    if (/^(what|which|how|is|are|the|list|show|task|tasks|jobs?)$/i.test(body)) {
        return { question: facet, topic: '', negated };
    }
    return { question: facet, topic: body, negated };
}

/** 清单问句在问什么。 */
export function stewardListAsk(text: string): StewardListAsk {
    if (isStewardPendingAsk(text)) return { question: 'total', topic: '', negated: false, pending: true };
    return { ...parseStatusListAsk(text), pending: false };
}

/**
 * 清单问句在问哪一类事：「龙芯开发相关的任务有哪些？」→ 龙芯开发。
 *
 * 问句的壳（枚举词、状态限定词、任务、相关、的）剥掉，剩下的就是这件事本身。
 * 剥不出东西，说明问句没有指名一类事 —— 那就按状态面或全部任务回答。
 */
export function statusListTopic(text: string): string {
    return parseStatusListAsk(text).topic;
}

/**
 * 清单问句认领哪一行：话题的头一个两字组最实在（「龙芯开发」认「龙芯…」，
 * 不认只沾了「开发」两个字的那些）。
 */
export function stewardListHit(topic: string, name: string): boolean {
    const haystack = (name || '').toLowerCase();
    if (!haystack) return false;
    for (const part of statusTopicParts(topic)) {
        const fragments = statusTopicFragments(part);
        if (fragments.length === 0) continue;
        if (haystack.includes(fragments[0])) return true;
        const whole = part.trim().toLowerCase();
        if (whole.length >= 2 && haystack.includes(whole)) return true;
    }
    return false;
}

/**
 * 话题里的并列：「北京和上海的天气」是两类事（北京的、上海的），不是一件。
 *
 * 各认各的 —— 只认头一半，上海那半就漏了（「北京和上海的天气任务有几个」数
 * 出来只有北京那一半）。
 *
 * 连接词前后都得有两字以上：「跟踪」「和谐」不是并列，拆开就认不出了。
 */
export function statusTopicParts(topic: string): string[] {
    const text = (topic || '').trim();
    if (!text) return [];
    const parts = text
        .split(/(?:以及|和|跟|与|、)/u)
        .map((part) => part.trim())
        .filter((part) => Array.from(part).length >= 2);
    if (parts.length <= 1) return [text];
    return parts;
}

/**
 * 这句话是在问「有几件」吗？
 *
 * 问件数的时候，句子里带着动作词（「没暂停」「要删除」「定时」）也不能把问句
 * 变成命令 —— 该答的数不答，反而去停活、删活。
 *
 * 判据是「有」：命令不会以「有几件」开头（命令是「删除几个任务」「把那几个
 * 任务暂停」）。光秃秃的「几个任务」靠句尾的问号认 ——「几个任务暂停一下」
 * 是命令，「几个任务暂停？」是问数。
 */
export function isCensusCountQuestion(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    // 问的是任务，不是别的活。
    if (!CENSUS_TASK_PATTERN.test(trimmed)) return false;
    const head = trimmed.replace(/^(?:现在|目前|今天|一共|总共|还有|到底|究竟)\s*/u, '');
    const interrogative =
        /有\s*(?:多少|几个|几件|几项|几条)/u.test(trimmed)
        || /多少\s*(?:个|条|项|件)/u.test(trimmed)
        || /\b(?:how\s+many|number\s+of)\b/i.test(trimmed)
        || (/^(?:多少|几)\s*(?:个|条|项|件)?\s*(?:任务|工作项|活儿|tasks?|jobs?)/iu.test(head)
            && /[?？]\s*$/u.test(trimmed));
    if (!interrogative) return false;
    // 动词在交待活儿：那是命令，不是问数。
    if (CENSUS_HANDOUT_ADJACENT_PATTERN.test(trimmed)) return false;
    if (CENSUS_HANDOUT_IMPERATIVE_PATTERN.test(trimmed)) return false;
    // 后半句在交待新活：整句是要活。
    const clauses = trimmed.split(/[,，。;；！!？?\n]/).filter((clause) => clause.trim() !== '');
    if (clauses.length > 1 && /查|搜|写|做|跑|整理|翻译|分析|总结|看看|也/.test(clauses.slice(1).join(''))) return false;
    return true;
}

function classify(text: string, rows: readonly StewardTask[]): StewardKind {
    // 明说要新开一件任务（「帮我做个任务查部署状态」「建个任务盯着部署进度」）
    // 就是派活：句子里提到的「部署/删除/进度」不能把它抢成确认门或动作意图。
    if (NEW_TASK_PATTERN.test(text)) return 'create_task';
    // 问件数的句子就是问件数的：句首就是「有几个任务」时，后面的动作词
    // （「没暂停」「要删除」「定时」）不能把问句抢成命令。
    if (isCensusCountQuestion(text)) return 'status_census';
    // 状态问句先于动作关键词：问的是已有的那件活时，句子里的动作词（「部署」
    // 「删除」「暂停」…）只是那件活的名字或内容，不是在命令布宝。
    // 「deepseek部署怎样了？」问的是已有的部署任务，不该触发部署确认门再开
    // 一个新任务。命令句（「把xx部署上去」「暂停这个任务」）没有问进度/问状态
    // 的话形，isStatusQueryUtterance 不会认，照旧落到下面的动作分支。
    if (isStatusQueryUtterance(text, rows)) return 'status_query';
    // 只有真正的清单/件数问句才把动作修饰词当话题摘掉（「部署的任务有哪些」
    // 里的「部署」修饰的是被问的那一类任务）—— 命令句「把部署的任务完成一下」
    // 不能因为「部署的」被摘掉就绕过部署确认门。
    const listQuestion = isStewardPendingAsk(text) || isStewardListUtterance(text);
    const censusQuestion = isStewardCensusUtterance(text);
    const actionText = listQuestion || censusQuestion ? stripTopicActionModifiers(text) : text;
    if (/删除|刪除|删掉|删了|\bdelete\b|\bremove\b/i.test(actionText)) return 'delete';
    // 「清除/清空/移除/去掉/clear」在普通任务里很常见（去掉水印、清除缓存），
    // 只有同句指明操作的是任务/记录时才判成删除任务。
    if (/(?:清除|清空|移除|去掉|\bclear\b)/i.test(actionText) && /(?:任务|任務|记录|記錄|\btasks?\b|\brecords?\b)/i.test(actionText)) return 'delete';
    if (/密钥|密鑰|API key|api key|apikey|api_key|\btoken\b/i.test(actionText)) return 'secret';
    if (/部署|\bdeploy\b/i.test(actionText)) return 'deploy';
    if (/花钱|花錢|支付|购买|購買|付款|\bspend\b|\bpay\b/i.test(actionText)) return 'spend';
    // 排期不止钟点：每N分钟/每小时这类间隔式定时也是排期（见 parseIntervalMinutes）。
    if (/定时|定時|排期|每天|每晚|每周|每週|每月|每\s*\d+\s*(?:秒|分钟|分鐘|小时|小時|天)|每隔|每小时|每小時|每半小时|每半小時|\bschedule\b|\bcron\b|\bdaily\b|\bweekly\b|\bmonthly\b|\bhourly\b|\bevery day\b|\bevery (?:\d+|hour|half an hour|other day)\b|\bremind me\b/i.test(actionText)) return 'schedule';
    if (/\bmbot\b/i.test(actionText)) return 'manage_mbot';
    if (/云端|雲端|\bcloud\b/i.test(actionText)) return 'manage_cloud';
    if (/本机|本地助手|本機|local agent/i.test(actionText)) return 'manage_local';
    if (/配置|设置|設定|\bsettings?\b|\bconfigure\b/i.test(actionText)) return 'config';
    if (isImproveUtterance(actionText)) return 'improve';
    if (/暂停|暫停|\bpause\b/i.test(actionText)) return 'pause';
    if (isCommandUtterance(actionText)) return 'command';
    if (resumeUtterance(actionText)) return 'resume';
    // 管理类问句：布宝自己数板面回答，不建任务。
    if (censusQuestion) return 'status_census';
    // 「跟我说要安排的事」与清单问句（「龙芯开发相关的任务有哪些？」）：
    // 布宝自己翻任务清单，把对得上的名字念出来，不建任务。
    if (listQuestion) return 'status_list';
    // 闲聊 / 打招呼 / 道谢 / 问布宝自己：直接在对话里自然回复，不建后台任务。
    if (isStewardSmallTalkUtterance(text)) return 'small_talk';
    return 'create_task';
}

const SMALL_TALK_STRIP_EDGES = /^[\s，,。\.！!？?～~、…—\-·•]+|[\s，,。\.！!？?～~、…—\-·•]+$/gu;
const SMALL_TALK_VOCATIVE_LEAD = /^(?:布宝|布寶|管家|小布|bubao)(?:[\s，,、！!？?：:]+|$)/i;
const SMALL_TALK_VOCATIVE_TAIL = /(?:^|[\s，,、！!？?：:]+)(?:布宝|布寶|管家|小布|bubao)$/i;

const SMALL_TALK_GREETING_RE = /^(?:(?:你|您)好(?:呀|啊|哇|哦|喔|呢|吗|嘛|哈|啦)?|你还好吗|嗨+|哈[喽啰咯]+|喂+|在(?:吗|不在|么|不|哪儿?|哪里)|早(?:上好|安)?|上午好|中午好|下午好|晚上好|晚安(?:呀|啊|啦)?|(?:今天|最近|近来)(?:过得)?(?:怎样|怎么样|咋样|好吗|还好吗|忙吗)|(?:hi+|hello+|hey+|yo+|good\s+(?:morning|afternoon|evening|night)|morning|evening)(?:\s+there)?|how\s+are\s+you(?:\s+doing)?|how'?s\s+it\s+going|what'?s\s+up)$/i;
const SMALL_TALK_GREETING_LEAD = /^(?:(?:你|您)好(?:呀|啊|哇|哦|喔|哈|啦)?|嗨+|哈[喽啰咯]+|早(?:上好|安)?|上午好|中午好|下午好|晚上好|(?:hi+|hello+|hey+)(?:\s+there)?)(?:[\s，,、！!？?：:~～]+|(?=[唠聊陪讲说来]))/i;
const SMALL_TALK_SOCIAL_RE = /^(?:谢谢(?:你|您|啦|呀|啊)?|多谢(?:啦|了)?|感谢(?:你|您)?|谢了|辛苦了|辛苦啦|麻烦了|麻烦你了|不客气|没关系|好的|好嘞|好哒|好呀|好啊|知道了|明白|明白了|收到|懂了|嗯+|哦+|喔+|哈哈+|嘿嘿+|嘻嘻+|呵呵+|厉害|牛+|真棒|不错|可以|再见|拜拜|回头见|下回见|撤了|溜了|thanks|thank\s+you|thx|ty|bye+|goodbye|see\s+you|ok|okay|got\s+it|haha+|lol|nice|cool|great|awesome)$/i;
const SMALL_TALK_META_RE = /^(?:你是谁|你是誰|你叫什么(?:名字)?|你叫什麼(?:名字)?|介绍一下你自己|自我介绍(?:一下)?|你能(?:做什么|干什么|干嘛|帮我做什么|帮我干什么|帮我干嘛)|你會什麼|你会什么|你会干什么|你会干嘛|你有什么功能|你有什麼功能|陪我(?:聊(?:聊|聊天|会儿|一会|一下|两句|几句|点|点什么|点啥)?|唠(?:唠|嗑|会儿|一会|一下|两句|几句|点|点什么|点啥)?)|聊(?:聊|聊天|两句|几句|会儿|一会|一下|点|点什么|点啥)|唠(?:嗑|唠|点|点什么|点啥|两句|几句|会儿|一会|一下)|想(?:聊聊天|聊聊|唠唠|唠嗑)|闲聊(?:一下|一会儿)?|随便(?:聊聊|唠唠)|讲个笑话|講個笑話|说个笑话|說個笑話|来个笑话|who\s+are\s+you|what(?:'s|\s+is)\s+your\s+name|what\s+can\s+you\s+do|tell\s+me\s+a\s+joke|let'?s\s+chat)$/i;

function normalizeSmallTalkBody(text: string): string {
    let body = (text || '').trim().replace(SMALL_TALK_STRIP_EDGES, '');
    body = body.replace(SMALL_TALK_VOCATIVE_LEAD, '').replace(SMALL_TALK_STRIP_EDGES, '');
    body = body.replace(SMALL_TALK_VOCATIVE_TAIL, '').replace(SMALL_TALK_STRIP_EDGES, '');
    return body;
}

/** Recognizes clear greetings, social replies, and Bubao meta-chat so they
 * never get dispatched as background tasks. */
export function isStewardSmallTalkUtterance(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    if (Array.from(trimmed).length > 40) return false;
    const body = normalizeSmallTalkBody(trimmed);
    if (!body) {
        // Pure vocative like "布宝" or "布宝！"
        return /^(?:布宝|布寶|管家|小布|bubao)$/i.test(trimmed.replace(SMALL_TALK_STRIP_EDGES, ''));
    }
    if (SMALL_TALK_GREETING_RE.test(body)
        || SMALL_TALK_SOCIAL_RE.test(body)
        || SMALL_TALK_META_RE.test(body)) {
        return true;
    }
    const afterGreeting = body.replace(SMALL_TALK_GREETING_LEAD, '').replace(SMALL_TALK_STRIP_EDGES, '');
    if (afterGreeting && afterGreeting !== body) {
        return SMALL_TALK_META_RE.test(afterGreeting) || SMALL_TALK_SOCIAL_RE.test(afterGreeting);
    }
    return false;
}

const ACTIONABLE_TASK_CUE_RE = /帮我(?:做|写|改|修|生成|整理|建|跑|发|下载|安装|配置|打开)|给我(?:做|写|生成|整理)|生成|创建|新建|制作|下载|安装|扫描|抓取|爬取|汇总|统计|对比|评估|解决|改写|重构|编译|部署|调试|放到|保存|写一段|写一份|写个|写篇|致辞|周报|日报|月报|PPT|PDF|Excel|文档|邮件|\bc\+\+\b|\bgolang\b|\bpython\b|\brust\b|\bjava\b|\b(?:create|build|write|fix|debug|analyze|generate|download|install|run|execute|deploy)\b/i;

/** Returns true when a create_task turn is short enough to enter the
 * non-blocking background light-turn lane (casual chat, quick answers, or
 * simple single-step web lookups like weather) instead of immediately spawning
 * a heavyweight task card. */
export function stewardSmallTalkCandidate(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    if (Array.from(trimmed).length > 120) return false;
    if (NEW_TASK_PATTERN.test(trimmed)) return false;
    if (/https?:\/\/|```|[A-Za-z]:\\|\/[\w.-]+\/[\w.-]+/.test(trimmed)) return false;
    if (domainVerb(trimmed)) return false;
    if (ACTIONABLE_TASK_CUE_RE.test(trimmed)) return false;
    return true;
}

/** Local fallback reply for casual chat when the backend LLM is unavailable. */
export function stewardSmallTalkFallbackReply(text: string, lang?: string): string {
    const body = normalizeSmallTalkBody(text);
    if (/^(?:早(?:上好|安)?|good\s+morning|morning)$/i.test(body)) {
        return localizeText(
            lang,
            'Good morning! What are we tackling today, or just want to chat for a bit?',
            '早安！今天打算先忙点什么，还是先随便聊聊？',
            '早安！今天打算先忙點什麼，還是先隨便聊聊？',
        );
    }
    if (/^(?:上午好|中午好|下午好|晚上好|good\s+(?:afternoon|evening)|evening)$/i.test(body)) {
        return localizeText(
            lang,
            'Hi! Good to hear from you — want to chat for a bit or have something for me to arrange?',
            '你好呀！这会儿想随便聊聊，还是有什么事需要我帮你安排？',
            '你好呀！這會兒想隨便聊聊，還是有什麼事需要我幫你安排？',
        );
    }
    if (/^(?:(?:今天|最近|近来)(?:过得)?(?:怎样|怎么样|咋样|好吗|还好吗|忙吗)|你(?:还)?好吗|how\s+are\s+you(?:\s+doing)?|how'?s\s+it\s+going|what'?s\s+up)$/i.test(body)) {
        return localizeText(
            lang,
            'Doing great here! Want to chat for a bit, or is there something I can help you arrange today?',
            '我这边挺好的呀！随时都在，想随便聊聊，还是今天有什么事要我帮你安排？',
            '我這邊挺好的呀！隨時都在，想隨便聊聊，還是今天有什麼事要我幫你安排？',
        );
    }
    if (/^(?:在(?:吗|不在|么|不|哪儿?|哪里))$/i.test(body)) {
        return localizeText(
            lang,
            'I am right here! Go ahead whenever you are ready.',
            '我在呢，随时都在！想聊两句或者有事直接说就行。',
            '我在呢，隨時都在！想聊兩句或者有事直接說就行。',
        );
    }
    if (/^(?:好的|好嘞|好哒|好呀|好啊|知道了|明白|明白了|收到|懂了|嗯+|哦+|喔+|ok|okay|got\s+it)$/i.test(body)) {
        return localizeText(
            lang,
            'Got it! Let me know whenever you need me.',
            '好嘞，有事随时叫我。',
            '好嘞，有事隨時叫我。',
        );
    }
    if (/^(?:哈哈+|嘿嘿+|嘻嘻+|呵呵+|厉害|牛+|真棒|不错|可以|haha+|lol|nice|cool|great|awesome)$/i.test(body)) {
        return localizeText(
            lang,
            'Glad to hear that! Just holler if anything else comes up.',
            '嘿嘿，能帮上忙就好！有需要随时再叫我。',
            '嘿嘿，能幫上忙就好！有需要隨時再叫我。',
        );
    }
    if (/^(?:晚安(?:呀|啊|啦)?|good\s+night)$/i.test(body)) {
        return localizeText(
            lang,
            'Good night! Get some rest — I will be right here whenever you need me.',
            '晚安，好好休息，有事随时再叫我。',
            '晚安，好好休息，有事隨時再叫我。',
        );
    }
    if (/^(?:谢谢|多谢|感谢|谢了|辛苦|麻烦|thanks|thank\s+you|thx|ty)/i.test(body)) {
        return localizeText(
            lang,
            'You are welcome! Just let me know anytime you want to chat or hand something over.',
            '不客气！随时想聊两句或者有事要我安排，直接叫我就行。',
            '不客氣！隨時想聊兩句或者有事要我安排，直接叫我就行。',
        );
    }
    if (/^(?:你是谁|你是誰|你叫什么|你叫什麼|介绍|自我介绍|你能|你会|你會|你有什么功能|你有什麼功能|who\s+are\s+you|what(?:'s|\s+is)\s+your\s+name|what\s+can\s+you\s+do)/i.test(body)) {
        return localizeText(
            lang,
            'I am Bubao, your MaClaw steward. We can chat anytime, or you can hand me tasks like research, writing, coding, or reminders.',
            '我是布宝，你的 MaClaw 管家。平时可以陪你聊聊天，也可以帮你查资料、写东西、写代码、管任务、跑定时提醒——想做什么直接说就行。',
            '我是布寶，你的 MaClaw 管家。平時可以陪你聊聊天，也可以幫你查資料、寫東西、寫程式、管任務、跑定時提醒——想做什麼直接說就行。',
        );
    }
    if (/^(?:再见|拜拜|回头见|下回见|撤了|溜了|bye+|goodbye|see\s+you)/i.test(body)) {
        return localizeText(
            lang,
            'See you later! I will be right here whenever you are back.',
            '拜拜，回见！我就在这儿守着，随时叫我。',
            '拜拜，回見！我就在這兒守著，隨時叫我。',
        );
    }
    return localizeText(
        lang,
        'Hi there! I am right here — feel free to chat, or tell me if there is something you want me to arrange.',
        '你好呀！我在呢，想随便聊聊，或者有什么事要我帮你安排，直接说就行。',
        '你好呀！我在呢，想隨便聊聊，或者有什麼事要我幫你安排，直接說就行。',
    );
}

/**
 * 一件活自己的模式：它要做的事是写代码还是聊天。
 *
 * 调度新开的那一件要按**它自己的**话算 —— 调度句（「看看这两个项目有什么要
 * 调整的」）本身不写代码，按它算会把「抽一个公共模块」这种活开成聊天活儿：
 * 那种活没有编码工具链，本身就干不了。
 */
export function stewardModeForGoal(goal: string): 'coding_dev' | 'chat' {
    return modeFor('create_task', goal || '');
}

function modeFor(kind: StewardKind, text: string): 'coding_dev' | 'chat' {
    if (kind === 'deploy') return 'coding_dev';
    if (domainVerb(text) && (kind === 'create_task' || kind === 'spend')) return 'coding_dev';
    return 'chat';
}

/** What the reply needs to know about the turn it describes. */
export interface StewardReplyOptions {
    /** The parsed clock of a schedule turn. */
    hour?: number;
    minute?: number;
    /** The parsed repeat gap of an interval schedule turn. */
    intervalMinutes?: number;
    /** The board row a pause or a command addresses. */
    victimName?: string;
    /** The board row name of the work being arranged. The reply names it so
     * the sentence lands on that work instead of on "this thing". */
    subject?: string;
}

/** What kind of work the operator asked for. The reply names the kind so
 * the sentence says what will happen instead of repeating the request. */
type StewardTopic = 'game' | 'code' | 'write' | 'sort' | 'read' | 'data' | 'plain';

function stewardTopic(text: string): StewardTopic {
    if (/游戏|遊戲|贪吃蛇|貪食蛇|棋牌|棋|game/i.test(text)) return 'game';
    if (/写代码|寫代碼|开发|開發|实现|實現|修复|修復|重构|重構|编译|編譯|报错|報錯|调试|調試|代码|代碼|程序|脚本|腳本|函数|函數|接口|单元测试|前端|后端|後端|数据库|數據庫|算法|演算法|\bc\+\+\b|\bgolang\b|\bpython\b|\brust\b|\bjava\b/i.test(text)) return 'code';
    // 「整理」得真的在整理材料：整理周报是写一份周报，不是理一堆材料。
    if (/(整理|归档|歸檔|分类|分類|归拢|歸攏)[^，。\n]{0,8}(材料|文件|附件|文档|文檔|资料|資料|图片|圖片|照片|清单|清單)|(材料|文件|附件|文档|文檔|资料|資料|图片|圖片|照片|清单|清單)[^，。\n]{0,8}(整理|归档|歸檔|分类|分類|归拢|歸攏)/i.test(text)) return 'sort';
    if (/写|寫|起草|周报|週報|日报|日報|月报|月報|纪要|紀要|总结|總結|简报|簡報|报告|報告|文档|文檔|PPT|幻灯|幻燈|邮件|郵件|信件|方案|文章|稿|翻译|翻譯|润色|潤色|标题|標題/i.test(text)) return 'write';
    if (/查|搜|调研|調研|资料|資料|信息|看看|了解一下|研究|搜索|search/i.test(text)) return 'read';
    if (/数据|數據|统计|統計|表格|excel|csv|报表|報表|指标|指標/i.test(text)) return 'data';
    return 'plain';
}

/** 布宝怎么称呼那件事：板面上那一行的名字。
 *
 * 引用它，这句回复才落在具体的事上。「这件事」「这个任务」是空壳 ——
 * 空壳读起来就是模板，用户一眼就认得出来。 */
function stewardSubjectQuote(subject: string): string {
    const text = (subject || '').trim().replace(/[。.!！?？；;，,、\s]+$/u, '');
    if (!text) return '';
    const clipped = clipRunes(text, 20);
    // 切断了就点明：半个名字读起来像打字错误，不像一句话。
    return Array.from(text).length > 20 ? `${clipped}…` : clipped;
}

/** The clause that says what the task will do. It is the difference between
 * a receipt and a reply: the operator reads what happens next. It names the
 * work the operator asked for: a clause about "this" says nothing. */
function stewardTopicClause(topic: StewardTopic, subject: string, lang?: string): string {
    switch (topic) {
        case 'game':
            return localizeText(
                lang,
                `"${subject}" is on a task — a game only shows whether it is any fun once it runs`,
                `「${subject}」交给任务去做了 —— 游戏得自己写、自己跑起来才知道好不好玩`,
                `「${subject}」交給任務去做了 —— 遊戲得自己寫、自己跑起來才知道好不好玩`,
            );
        case 'code':
            return localizeText(
                lang,
                `"${subject}" is on a task — it writes the code, compiles it and runs it, and fixes what breaks on its own`,
                `「${subject}」交给任务去写了 —— 代码、编译、跑一遍它自己走，中间有问题它自己修`,
                `「${subject}」交給任務去寫了 —— 程式、編譯、跑一遍它自己走，中間有問題它自己修`,
            );
        case 'write':
            return localizeText(
                lang,
                `"${subject}" is on a task — the first draft is yours to look at before it counts`,
                `「${subject}」交给任务去写了 —— 初稿它出，你看过再定`,
                `「${subject}」交給任務去寫了 —— 初稿它出，你看過再定`,
            );
        case 'sort':
            return localizeText(
                lang,
                `"${subject}" is on a task — it sorts these out and hands them back in a usable shape`,
                `「${subject}」交给任务去理了 —— 它会照你的要求理成能用的东西`,
                `「${subject}」交給任務去理了 —— 它會照你的要求理成能用的東西`,
            );
        case 'read':
            return localizeText(
                lang,
                `"${subject}" is on a task — it looks it up and brings it back sorted`,
                `「${subject}」交给任务去查了 —— 查完整理好摆给你看`,
                `「${subject}」交給任務去查了 —— 查完整理好擺給你看`,
            );
        case 'data':
            return localizeText(
                lang,
                `"${subject}" is on a task — it runs it and hands back the numbers with the conclusion`,
                `「${subject}」交给任务去跑了 —— 数据和结论它一块给你`,
                `「${subject}」交給任務去跑了 —— 資料和結論它一塊給你`,
            );
        default:
            return localizeText(
                lang,
                `"${subject}" is on a task — it comes back here when it lands`,
                `「${subject}」我交给任务了 —— 跑完贴在这儿给你看`,
                `「${subject}」我交給任務了 —— 跑完貼在這兒給你看`,
            );
    }
}

function stewardCreateReply(topic: StewardTopic, subject: string, names: string, lang?: string): string {
    const clause = stewardTopicClause(topic, subject, lang);
    const lead = localizeText(lang, `Sure, ${clause}.`, `好，${clause}。`, `好，${clause}。`);
    if (!names) return lead;
    const attachment = localizeText(
        lang,
        `I hand these over as reference too: ${names}.`,
        `这几份材料我也一起交给任务当参考：${names}。`,
        `這幾份材料我也一起交給任務當參考：${names}。`,
    );
    return `${lead} ${attachment}`;
}

function joinNames(names: readonly string[], lang?: string): string {
    const separator = (lang || '').toLowerCase().startsWith('en') ? ', ' : '、';
    return names.map((name) => name.trim()).filter(Boolean).join(separator);
}

function clockText(hour?: number, minute?: number): string {
    if (hour == null || minute == null) return '';
    if (!Number.isFinite(hour) || !Number.isFinite(minute)) return '';
    return `${hour}:${String(minute).padStart(2, '0')}`;
}

/** The repeat gap in words: 每10分钟 / 每小时 / 每2天. The units follow the
 * scheduler's own FormatInterval so the reply and the schedule row agree. */
export function stewardIntervalText(intervalMinutes: number, lang?: string): string {
    if (intervalMinutes % 1440 === 0) {
        const days = intervalMinutes / 1440;
        return localizeText(lang, days === 1 ? 'every day' : `every ${days} days`, `每${days}天`, `每${days}天`);
    }
    if (intervalMinutes % 60 === 0) {
        const hours = intervalMinutes / 60;
        if (hours === 1) return localizeText(lang, 'every hour', '每小时', '每小時');
        return localizeText(lang, `every ${hours} hours`, `每${hours}小时`, `每${hours}小時`);
    }
    return localizeText(lang, `every ${intervalMinutes} min`, `每${intervalMinutes}分钟`, `每${intervalMinutes}分鐘`);
}

/** What a schedule repeats as, in the operator's language: 「每10分钟」 for
 * an interval turn, 「8:30」 for a clock turn. With both, the anchor is only
 * named when it does not land on the interval grid — an anchor that hits the
 * same instants as the bare cadence adds nothing. */
export function scheduleCadenceText(hour: number | undefined, minute: number | undefined, intervalMinutes: number | undefined, lang?: string): string {
    if (intervalMinutes && intervalMinutes > 0) {
        const interval = stewardIntervalText(intervalMinutes, lang);
        if (hour != null && minute != null && Number.isFinite(hour) && Number.isFinite(minute)) {
            const onGrid = (hour * 60 + minute) % intervalMinutes === 0;
            if (!onGrid) {
                return localizeText(
                    lang,
                    `${interval} (from ${clockText(hour, minute)})`,
                    `${interval}（从 ${clockText(hour, minute)} 起）`,
                    `${interval}（從 ${clockText(hour, minute)} 起）`,
                );
            }
        }
        return interval;
    }
    return clockText(hour, minute);
}

export interface StewardDeleteTarget {
    projectPath: string;
    name: string;
    status?: string;
}

/** 从「删除所有天气相关的任务」「delete all weather tasks」等自然语言里
 * 提取用于匹配历史任务记录的关键词。没有指定具体关键词（如「删掉这个任务」）返回空串。 */
export function extractDeleteKeyword(text: string): string {
    const raw = (text || '').trim();
    if (!raw) return '';
    // 1. 英文优先：delete/remove/clear all <kw> tasks / tasks about <kw>
    if (/^(?:please\s+)?(?:delete|remove|clear)\b/i.test(raw)) {
        const enAbout = raw.match(/(?:delete|remove|clear)\s+(?:all\s+)?(?:tasks?\s+)?(?:about|related\s+to|matching|with)\s+["']?([^"'?.!]+)["']?/i);
        if (enAbout?.[1]) {
            const kw = enAbout[1].replace(/\btasks?\b/gi, '').trim();
            if (kw && !/^(?:this|that|it|all|the)$/i.test(kw)) return kw;
        }
        const enPrefix = raw.match(/(?:delete|remove|clear)\s+(?:all\s+)?(?:the\s+)?["']?([^"'?.!]+?)["']?\s+tasks?\b/i);
        if (enPrefix?.[1]) {
            const kw = enPrefix[1].replace(/^(?:all|the|related)\s+/i, '').trim();
            if (kw && !/^(?:this|that|it|all|the)$/i.test(kw)) return kw;
        }
        return '';
    }
    // 2. 中文：删除/删掉/清除/清空/移除 + [把/帮我/请/所有/全部/跟/和/与/关于] + <关键词> + [相关/有关/的/任务/记录]
    const zhClean = raw
        .replace(/^(?:请|帮我|麻烦|能不能|可以|把)+/g, '')
        .replace(/^(?:删除|删掉|删了|清除|清空|移除|去掉|删)/, '')
        .replace(/(?:都|全部|全都|统统|一并|一起)?(?:删除|删掉|删了|清除|清空|移除|去掉|删)(?:吧|掉|了)?[。！!？?]*$/, '')
        .trim();
    const candidate = zhClean
        .replace(/^(?:把|将|所有|全部|全部的|所有的|全部和|所有和|全部跟|所有跟|全部与|所有与|关于|和|跟|与|有关|包含|带有|名字带|标题带)+/g, '')
        .replace(/(?:相关|有关|的|任务|记录|历史|项目|条目|内容|这一条|这条|这个|那个|那条|吧|了|[。！!？?])+$/g, '')
        .replace(/(?:相关|有关)+$/g, '')
        .replace(/^(?:关于|和|跟|与|有关|包含|带有|「|『|"|'|“)+/g, '')
        .replace(/(?:相关|有关|」|』|"|'|”)+$/g, '')
        .trim();
    if (candidate && candidate !== raw && !/^(?:它|这|那|这个|那个|这项|那项|这件|那件|这一件|那一件|这一项|那一项|此|本|该|该项|本项|当前|最新|刚才|上面|全部|所有|任务|记录)$/i.test(candidate)) {
        return candidate;
    }
    return '';
}

/** 用关键词在真实任务记录（catalog）里匹配所有要删除的目标。
 * 只匹配任务显示名和目录末段，绝不匹配父路径（避免 `tasks` / `maclaw` / 用户名等误删全部任务）。 */
export function matchCatalogDeleteTargets(
    text: string,
    catalog: readonly { name?: string; project_path?: string; status?: string }[],
): { keyword: string; targets: StewardDeleteTarget[] } {
    const keyword = extractDeleteKeyword(text);
    if (!keyword) return { keyword: '', targets: [] };
    const needle = keyword.toLowerCase();
    const seen = new Set<string>();
    const targets: StewardDeleteTarget[] = [];
    for (const item of catalog) {
        const projectPath = (item.project_path || '').trim();
        const name = (item.name || '').trim();
        if (!projectPath) continue;
        const normalizedPath = projectPath.replace(/\\/g, '/').replace(/\/+$/, '');
        const key = normalizedPath.toLowerCase();
        if (seen.has(key)) continue;
        const baseName = normalizedPath.split('/').pop() || '';
        if (name.toLowerCase().includes(needle) || baseName.toLowerCase().includes(needle)) {
            seen.add(key);
            targets.push({ projectPath, name: name || baseName || projectPath, status: item.status });
        }
    }
    return { keyword, targets };
}

function deleteLabelLooksLikeSentence(s: string): boolean {
    const trimmed = (s || '').trim();
    if (!trimmed) return false;
    if (/(?:无法|不能|因为|缺少|没有提供|cannot|unable|because|missing|not provided)/i.test(trimmed)) {
        return true;
    }
    return trimmed.length > 20 && /[，。；：,.;:]/.test(trimmed);
}

/** 用模型选出的白名单目标直接填满 delete 计划（零关键词，语言无关）。 */
export function applyModelDeleteTargetsToPlan(
    plan: StewardPlan,
    targets: StewardDeleteTarget[],
    summary?: string,
    lang?: string,
    note?: string,
): StewardPlan {
    if (plan.kind !== 'delete') return plan;
    const rawLabel = (summary || '').trim();
    let effectiveNote = (note || '').trim();
    let label = rawLabel;
    // 防御：模型若把整句解释塞进 summary，不能拼进「和「...」相关的任务」。
    if (targets.length === 0 && deleteLabelLooksLikeSentence(rawLabel)) {
        if (!effectiveNote) effectiveNote = rawLabel;
        label = '';
    }
    plan.deleteKeyword = label;
    plan.deleteTargets = targets;
    if (targets.length === 0) {
        plan.needsConfirm = false;
        plan.confirmQuestion = '';
        if (effectiveNote) {
            const alreadyMentionsNothing = /(?:什么也没删|什麼也沒刪|nothing was deleted|no tasks were deleted)/i.test(effectiveNote);
            plan.reply = alreadyMentionsNothing
                ? effectiveNote
                : localizeText(
                    lang,
                    `${effectiveNote} Nothing was deleted.`,
                    `${effectiveNote.replace(/[。！!？?]+$/, '')}，什么也没删。`,
                    `${effectiveNote.replace(/[。！!？?]+$/, '')}，什麼也沒刪。`,
                );
        } else {
            plan.reply = localizeText(
                lang,
                label
                    ? `No tasks matching "${label}" were found; nothing was deleted.`
                    : 'No matching tasks were found in the task record; nothing was deleted.',
                label
                    ? `任务记录里没有找到和「${label}」相关的任务，什么也没删。`
                    : '任务记录里没有找到符合条件的任务，什么也没删。',
                label
                    ? `任務記錄裡沒有找到和「${label}」相關的任務，什麼也沒刪。`
                    : '任務記錄裡沒有找到符合條件的任務，什麼也沒刪。',
            );
        }
        if (plan.facts) plan.facts.confirm = false;
        return plan;
    }
    const previewNames = targets.slice(0, 6).map((t) => t.name).join('、');
    const extra = targets.length > 6
        ? localizeText(lang, ` and ${targets.length - 6} more`, ` 等共 ${targets.length} 件`, ` 等共 ${targets.length} 件`)
        : '';
    const desc = label
        ? localizeText(lang, ` matching "${label}"`, `和「${label}」相关的`, `和「${label}」相關的`)
        : '';
    plan.needsConfirm = true;
    const baseReply = localizeText(
        lang,
        `Found ${targets.length} task(s)${desc} (${previewNames}${extra}). Confirm and I will delete them.`,
        `找到 ${targets.length} 件${desc}任务（${previewNames}${extra}）—— 你点一下确认，我就把它们都删掉。`,
        `找到 ${targets.length} 件${desc}任務（${previewNames}${extra}）—— 你點一下確認，我就把它們都刪掉。`,
    );
    plan.reply = effectiveNote
        ? localizeText(
            lang,
            `${baseReply} (${effectiveNote})`,
            `${baseReply}（${effectiveNote}）`,
            `${baseReply}（${effectiveNote}）`,
        )
        : baseReply;
    plan.confirmQuestion = localizeText(
        lang,
        `Delete ${targets.length} task(s)${desc} (${previewNames}${extra})? This cannot be undone.`,
        `确认永久删除${desc} ${targets.length} 件任务？（${previewNames}${extra}）删除后撤不回来了。`,
        `確認永久刪除${desc} ${targets.length} 件任務？（${previewNames}${extra}）刪除後撤不回來了。`,
    );
    if (plan.facts) {
        plan.facts.confirm = true;
        plan.facts.required = Array.from(new Set([...(plan.facts.required || []), ...(label ? [label] : []), String(targets.length)]));
    }
    return plan;
}

/** 把从历史任务记录（catalog）匹配到的删除目标挂到 delete 计划上，
 * 并把答复与确认问句改写为明确的件数和任务名预览。 */
export function attachDeleteTargetsToPlan(
    plan: StewardPlan,
    catalog: readonly { name?: string; project_path?: string; status?: string }[],
    lang?: string,
): StewardPlan {
    if (plan.kind !== 'delete') return plan;
    const { keyword, targets } = matchCatalogDeleteTargets(plan.goal, catalog);
    if (!keyword) return plan;
    plan.deleteKeyword = keyword;
    plan.deleteTargets = targets;
    if (targets.length === 0) {
        plan.needsConfirm = false;
        plan.confirmQuestion = '';
        plan.reply = localizeText(
            lang,
            `No tasks matching "${keyword}" were found; nothing was deleted.`,
            `任务记录里没有找到和「${keyword}」相关的任务，什么也没删。`,
            `任務記錄裡沒有找到和「${keyword}」相關的任務，什麼也沒刪。`,
        );
        if (plan.facts) {
            plan.facts.confirm = false;
        }
        return plan;
    }
    const previewNames = targets.slice(0, 6).map((t) => t.name).join('、');
    const extra = targets.length > 6
        ? localizeText(lang, ` and ${targets.length - 6} more`, ` 等共 ${targets.length} 件`, ` 等共 ${targets.length} 件`)
        : '';
    plan.needsConfirm = true;
    plan.reply = localizeText(
        lang,
        `Found ${targets.length} task(s) matching "${keyword}" (${previewNames}${extra}). Confirm and I will delete them.`,
        `找到 ${targets.length} 件和「${keyword}」相关的任务（${previewNames}${extra}）—— 你点一下确认，我就把它们都删掉。`,
        `找到 ${targets.length} 件和「${keyword}」相關的任務（${previewNames}${extra}）—— 你點一下確認，我就把它們都刪掉。`,
    );
    plan.confirmQuestion = localizeText(
        lang,
        `Delete ${targets.length} task(s) matching "${keyword}" (${previewNames}${extra})? This cannot be undone.`,
        `确认永久删除和「${keyword}」相关的 ${targets.length} 件任务？（${previewNames}${extra}）删除后撤不回来了。`,
        `確認永久刪除和「${keyword}」相關的 ${targets.length} 件任務？（${previewNames}${extra}）刪除後撤不回來了。`,
    );
    if (plan.facts) {
        plan.facts.confirm = true;
        plan.facts.required = Array.from(new Set([...(plan.facts.required || []), keyword, String(targets.length)]));
    }
    return plan;
}

/** The question the confirm gate asks. It is the operator's to read, so it
 * stays exact and separate from the chat reply. */
export function stewardConfirmQuestion(kind: StewardKind, lang?: string, subject?: string): string {
    switch (kind) {
        case 'delete': {
            // 点名要删的那一件：用户得看得见自己点头删的是哪一件。
            const name = (subject || '').trim();
            if (name) {
                return localizeText(
                    lang,
                    `Delete the task "${name}"? I will cancel it once you confirm; it does not come back.`,
                    `删除「${name}」这项任务？确认后我会取消它 —— 撤不回来了。`,
                    `刪除「${name}」這項任務？確認後我會取消它 —— 撤不回來了。`,
                );
            }
            return localizeText(
                lang,
                'Delete this task? I will cancel it once you confirm; it does not come back.',
                '删除这项任务？确认后我会取消它 —— 撤不回来了。',
                '刪除這項任務？確認後我會取消它 —— 撤不回來了。',
            );
        }
        case 'secret':
            return localizeText(
                lang,
                'Replace the key on this task? Nothing is written until you confirm.',
                '把这项任务的密钥换掉？确认前我不会写入任何东西。',
                '把這項任務的密鑰換掉？確認前我不會寫入任何東西。',
            );
        case 'deploy':
            return localizeText(
                lang,
                'Deploy this task? I will not schedule the deployment until you confirm.',
                '部署这项任务？确认前我不会安排上线。',
                '部署這項任務？確認前我不會安排上線。',
            );
        case 'spend':
            return localizeText(
                lang,
                'Spend money on this task? I will not arrange it until you confirm.',
                '为这项任务花钱？确认前我不会安排。',
                '為這項任務花錢？確認前我不會安排。',
            );
        default:
            return '';
    }
}

/** A turn that waits for a confirmation keeps the host's own wording: the
 * operator has to read the question, and a key can travel in the words. A
 * status answer keeps it too: the sentence names a row and its real state,
 * and a rewording can only lose the status. */
export function stewardReplyIsComposable(plan: StewardPlan): boolean {
    // 管理类意图（状态/件数/清单/调度/删除/暂停/恢复/发命令/改进）的宿主答复
    // 均承载精确事实或安全状态（如「什么也没删」「没有可暂停的任务」），
    // 不允许润色模型改写，避免模型编造「正在删除/正在暂停」的假话。
    return !plan.needsConfirm
        && plan.kind !== 'status_query'
        && plan.kind !== 'status_census'
        && plan.kind !== 'status_list'
        && plan.kind !== 'dispatch'
        && plan.kind !== 'small_talk'
        && plan.kind !== 'delete'
        && plan.kind !== 'pause'
        && plan.kind !== 'resume'
        && plan.kind !== 'command'
        && plan.kind !== 'improve';
}

export function stewardFirstReply(
    kind: StewardKind,
    text: string,
    files: StewardFile[],
    lang?: string,
    opts: StewardReplyOptions = {},
): string {
    const names = joinNames(files.map((file) => file.name), lang);
    if (!text.trim() && files.length === 0) {
        return localizeText(
            lang,
            'Sure - tell me what to arrange and I will put it on a task.',
            '好 —— 跟我说要安排什么，我给它安排一个任务。',
            '好 —— 跟我說要安排什麼，我給它安排一個任務。',
        );
    }
    if (!text.trim() && files.length > 0) {
        return localizeText(
            lang,
            `I hand these over as reference: ${names}.`,
            `这几份材料交给任务当参考了：${names}。`,
            `這幾份材料交給任務當參考了：${names}。`,
        );
    }
    switch (kind) {
        case 'delete': {
            // 点名要删的那一件：用户得看得见自己点头删的是哪一件。
            const victim = (opts.victimName || '').trim();
            if (victim) {
                return localizeText(
                    lang,
                    `Deleting is not my call; say the word and I will delete "${victim}".`,
                    `删任务这种事我不自己拿主意 —— 你点一下确认，我就删「${victim}」。`,
                    `刪任務這種事我不自己拿主意 —— 你點一下確認，我就刪「${victim}」。`,
                );
            }
            return localizeText(
                lang,
                'Deleting a task is not my call; say the word and I will do it.',
                '删任务这种事我不自己拿主意 —— 你点一下确认，我就动手。',
                '刪任務這種事我不自己拿主意 —— 你點一下確認，我就動手。',
            );
        }
        case 'secret':
            return localizeText(
                lang,
                'I do not touch a key until you confirm; the task stays as it is for now.',
                '密钥我等你点头再动 —— 在那之前，这个任务不会改。',
                '密鑰我等你點頭再動 —— 在那之前，這個任務不會改。',
            );
        case 'deploy':
            return localizeText(
                lang,
                'A deploy needs your sign-off; confirm it and the task goes live.',
                '上线这种事我不自己拍板 —— 你确认了，任务才上去。',
                '上線這種事我不自己拍板 —— 你確認了，任務才上去。',
            );
        case 'spend':
            return localizeText(
                lang,
                'Spending is your call; confirm it and the task will pay.',
                '花钱我先问你一句 —— 你确认了，任务才去付。',
                '花錢我先問你一句 —— 你確認了，任務才去付。',
            );
        case 'pause': {
            const victim = (opts.victimName || '').trim();
            if (!victim) {
                return localizeText(
                    lang,
                    'I put that task on hold; say continue and it picks up where it stopped.',
                    '这项任务我先停下了 —— 你说了继续，它再接上。',
                    '這項任務我先停下了 —— 你說了繼續，它再接上。',
                );
            }
            return localizeText(
                lang,
                `I put "${victim}" on hold; say continue and it picks up where it stopped.`,
                `「${victim}」这个任务我先停下了 —— 你说了继续，它再接上。`,
                `「${victim}」這個任務我先停下了 —— 你說了繼續，它再接上。`,
            );
        }
        case 'schedule': {
            const at = scheduleCadenceText(opts.hour, opts.minute, opts.intervalMinutes, lang);
            if (!at) {
                return localizeText(
                    lang,
                    'A schedule needs a specific time; give me one, like 8:30 daily or every 30 minutes.',
                    '排期得有个具体时间 —— 你给我一个点子，比如每天 8:30，或者每 30 分钟一次。',
                    '排期得有個具體時間 —— 你給我一個點子，比如每天 8:30，或者每 30 分鐘一次。',
                );
            }
            // 点名那件事：同一句排期，说的是不同的活。间隔已经写在引用里
            // 就不再重复一遍（「每10分钟……」后面不必再来一句「每10分钟」）。
            const subject = stewardSubjectQuote(opts.subject || '');
            const named = subject.includes(at);
            if (opts.intervalMinutes && opts.intervalMinutes > 0) {
                if (subject) {
                    return localizeText(
                        lang,
                        named
                            ? `"${subject}" is on the schedule — it wakes up on its own and does it again.`
                            : `"${subject}" is on the schedule — it wakes up ${at} and does it again.`,
                        named
                            ? `「${subject}」排好了 —— 它自己起来做一遍。`
                            : `「${subject}」排好了 —— ${at}它自己起来做一遍。`,
                        named
                            ? `「${subject}」排好了 —— 它自己起來做一遍。`
                            : `「${subject}」排好了 —— ${at}它自己起來做一遍。`,
                    );
                }
                return localizeText(
                    lang,
                    `I scheduled the task to run ${at}; it wakes up on its own when the time comes.`,
                    `排好了 —— ${at}它自己起来做一遍。`,
                    `排好了 —— ${at}它自己起來做一遍。`,
                );
            }
            if (subject) {
                return localizeText(
                    lang,
                    named
                        ? `"${subject}" is scheduled — it wakes up on its own when the time comes.`
                        : `"${subject}" is scheduled for ${at} — it wakes up on its own when the time comes.`,
                    named
                        ? `「${subject}」排好了 —— 到点它自己起来做。`
                        : `「${subject}」排到 ${at} 了 —— 到点它自己起来做。`,
                    named
                        ? `「${subject}」排好了 —— 到點它自己起來做。`
                        : `「${subject}」排到 ${at} 了 —— 到點它自己起來做。`,
                );
            }
            return localizeText(
                lang,
                `I scheduled the task for ${at}; it wakes up on its own when the time comes.`,
                `排到 ${at} 了 —— 到点它自己起来做。`,
                `排到 ${at} 了 —— 到點它自己起來做。`,
            );
        }
        case 'manage_mbot':
            return localizeText(
                lang,
                'I put a task on it to look at MBot; it reports back when it knows something.',
                '我让任务去看看 MBot —— 有情况它回来说。',
                '我讓任務去看看 MBot —— 有情況它回來說。',
            );
        case 'manage_cloud':
            return localizeText(
                lang,
                'I put a task on it to mind the cloud agents; it keeps an eye on them.',
                '我让任务去管云端 Agent —— 它自己盯着。',
                '我讓任務去管雲端 Agent —— 它自己盯著。',
            );
        case 'manage_local':
            return localizeText(
                lang,
                'I put a task on it to mind the local assistant; it follows along.',
                '我让任务去照看本机助手 —— 它自己跟进。',
                '我讓任務去照看本機助手 —— 它自己跟進。',
            );
        case 'config':
            return localizeText(
                lang,
                'The task takes the settings; the panel shows the new ones afterwards.',
                '配置交给任务去调 —— 调完面板上就是新的。',
                '設定交給任務去調 —— 調完面板上就是新的。',
            );
        case 'command': {
            const victim = (opts.victimName || '').trim();
            if (!victim) {
                return localizeText(
                    lang,
                    'I sent the command; the task picks it up from there.',
                    '命令我送过去了 —— 它自己接着办。',
                    '命令我送過去了 —— 它自己接著辦。',
                );
            }
            return localizeText(
                lang,
                `I sent the command to "${victim}"; the task picks it up from there.`,
                `命令我送到「${victim}」这个任务上了 —— 它自己接着办。`,
                `命令我送到「${victim}」這個任務上了 —— 它自己接著辦。`,
            );
        }
        case 'improve':
            return localizeText(
                lang,
                'I will look at what the task produced, and have it try again if it falls short.',
                '我去看看这个任务做出来的东西，不够就让它自己再改一次。',
                '我去看看這個任務做出來的東西，不夠就讓它自己再改一次。',
            );
        case 'resume':
            return localizeText(
                lang,
                'I am picking up the tasks that are still open.',
                '我去把还没做完的任务挑出来，接着推。',
                '我去把還沒做完的任務挑出來，接著推。',
            );
        default:
            // 点名那件事：板面上那一行的名字。空壳（「这件事」）就是模板。
            return stewardCreateReply(
                stewardTopic(text),
                stewardSubjectQuote(opts.subject || taskNameFromGoal(text, lang)),
                names,
                lang,
            );
    }
}

/**
 * One turn, read from the operator's own words.
 *
 * forcedKind says what this turn IS, for the turns that already know: the
 * profile card carries its own instruction and must not be re-read as a
 * status question. Everything else is read from the words themselves.
 */
export function planStewardTurn(
    text: string,
    files: StewardFile[] = [],
    resumeTargets: ResumeTarget[] = [],
    lang?: string,
    forcedKind?: StewardKind,
): StewardPlan {
    const trimmed = text.trim();
    const attachmentOnly = !trimmed && files.length > 0;
    const rawKind: StewardKind = forcedKind ?? (attachmentOnly || !trimmed ? 'create_task' : classify(trimmed, tasks));
    // 带着附件发「你好呀」「好的」「收到」不能被当成闲聊吞掉，否则附件会被静默丢弃。
    const kind: StewardKind = !forcedKind && rawKind === 'small_talk' && files.length > 0 ? 'create_task' : rawKind;
    const needsConfirm = kind === 'delete' || kind === 'secret' || kind === 'deploy' || kind === 'spend';
    let goal = trimmed;
    if (kind === 'secret') goal = localizeText(lang, 'update the API key', '更新密钥', '更新密鑰');
    // A census is a question, not a handout: it has no goal to work towards.
    // A task list is the same kind of turn: the list IS the answer.
    // A dispatch turn keeps the operator's words: the judgment reads them.
    else if (kind === 'status_census' || kind === 'status_list') goal = '';
    else if (attachmentOnly) goal = localizeText(lang, 'process the attached files', '处理附上的文件', '處理附上的檔案');
    else if (!trimmed) goal = '';
    const parsedClock = kind === 'schedule' ? parseClock(trimmed) : {};
    const intervalMinutes = kind === 'schedule' ? parseIntervalMinutes(trimmed) : undefined;
    // 「每天给我汇总一次」是一件完整的交待：排期缺钟点时补上默认时段，
    // 而不是再问一遍几点（问一次是一趟往返，问完了活还没排上）。
    const digest = kind === 'schedule' && stewardDigestRequested(trimmed);
    const clock = digest && parsedClock.hour == null && !intervalMinutes && !mentionsClock(trimmed)
        ? { hour: STEWARD_DIGEST_DEFAULT_HOUR, minute: STEWARD_DIGEST_DEFAULT_MINUTE }
        : parsedClock;
    const continuing = kind === 'resume';
    // An interval (每10分钟) is a schedule in its own right: the repeat gap
    // needs no clock.
    const scheduleWithoutClock = kind === 'schedule' && clock.hour == null && !intervalMinutes;
    // A running row wins over a newer schedule that only waits.
    const pauseVictim = newestWithStatus('进行中') || newestWithStatus('待处理');
    const pauseWithoutVictim = kind === 'pause' && !pauseVictim;
    // A command addresses an existing task. With nobody to receive it, say so
    // before any board row could be invented.
    const commandVictim = latestStewardTaskWithPath();
    const commandWithoutTarget = kind === 'command' && !commandVictim;
    // 删除也有一件要对上：计划里挑好，答复、确认框和真删的是同一件。
    const deleteVictim = kind === 'delete' ? latestStewardTaskWithPath() : null;
    // The reply names the row it acts on instead of repeating the request.
    const victimName = kind === 'pause'
        ? (pauseVictim?.name || pauseVictim?.goal || '')
        : kind === 'command'
            ? (commandVictim?.name || commandVictim?.goal || '')
            : kind === 'delete'
                ? (deleteVictim?.name || deleteVictim?.goal || '')
                : '';
    const name = kind === 'status_census' || kind === 'status_list' || kind === 'dispatch' || kind === 'small_talk' ? '' : taskNameFromGoal(goal, lang);
    // A status turn's reply is the board's own answer, built below; the
    // create receipt would only be built to be thrown away.
    // A census turn counts the board and a list turn reads the task list:
    // both answers are read back, not written here. While they are on their
    // way the screen shows a working indicator, not a placeholder sentence —
    // "I will count what is on the board" is filler the user never asked for.
    let reply = kind === 'status_census' || kind === 'status_list' || kind === 'dispatch' || kind === 'small_talk'
        ? ''
        : kind === 'status_query' ? '' : stewardFirstReply(attachmentOnly ? 'create_task' : kind, trimmed, files, lang, {
        hour: clock.hour,
        minute: clock.minute,
        intervalMinutes,
        victimName,
        subject: name,
    });
    if (continuing) reply = resumeReply(resumeTargets, lang);
    else if (kind === 'status_query') reply = stewardStatusReply(trimmed, lang);
    else if (scheduleWithoutClock) reply = localizeText(
        lang,
        'A schedule needs a specific time; give me one, like 8:30 daily or every 30 minutes, and I will put the task on it.',
        '排期得有个具体时间 —— 你给我一个点子，比如每天 8:30，或者每 30 分钟一次，这项任务我就排上。',
        '排期得有個具體時間 —— 你給我一個點子，比如每天 8:30，或者每 30 分鐘一次，這項任務我就排上。',
    );
    else if (pauseWithoutVictim) reply = localizeText(
        lang,
        'There is no running or waiting task to pause right now.',
        '现在没有进行中或待处理的任务可以暂停 —— 先安排一个，我再帮你看。',
        '現在沒有進行中或待處理的任務可以暫停 —— 先安排一個，我再幫你看。',
    );
    else if (commandWithoutTarget) reply = localizeText(
        lang,
        'There is no task to receive the command; nothing was sent.',
        '现在没有可以发命令的任务 —— 你先安排一个，我再把命令送过去。',
        '現在沒有可以發命令的任務 —— 你先安排一個，我再把命令送過去。',
    );
    // The fact sheet is what the reply model is allowed to reword. Every
    // required string has to survive the composed reply: a reply that drops
    // a fact is worse than the host's own wording.
    const schedule = scheduleCadenceText(clock.hour, clock.minute, intervalMinutes, lang);
    const resumeLines = continuing ? resumeTargets.map((target) => resumeStandingLine(target, lang)) : [];
    const required: string[] = [];
    if (schedule) required.push(schedule);
    for (const line of resumeLines) required.push(line);
    for (const file of files) {
        const fileName = (file.name || '').trim();
        if (fileName) required.push(fileName);
    }
    if (victimName) required.push(victimName);
    return {
        kind,
        needsConfirm,
        goal,
        hostAuthored: false,
        reply,
        confirmQuestion: needsConfirm ? stewardConfirmQuestion(kind, lang, kind === 'delete' ? victimName : '') : '',
        facts: {
            intent: kind,
            task_name: name,
            goal: needsConfirm || kind === 'status_census' || kind === 'status_list' || kind === 'dispatch' || kind === 'small_talk' ? '' : trimmed,
            files: files.map((file) => file.name),
            schedule,
            resume: resumeLines,
            required,
            confirm: needsConfirm,
        },
        // 删除目标在计划里就定下来：答复、确认框和真删的是同一件。
        deleteTargetId: deleteVictim?.id,
        hour: clock.hour,
        minute: clock.minute,
        intervalMinutes,
        // The digest wording only matters when a slot really exists: a
        // schedule without a clock is still asking the operator for one.
        scheduleAction: digest && (clock.hour != null || (intervalMinutes ?? 0) > 0)
            ? stewardDigestAction(trimmed, lang)
            : undefined,
        mode: modeFor(kind, trimmed),
        location: '',
        place: 'local',
        name,
        resumeTargets: continuing ? resumeTargets : undefined,
    };
}

/** The turn kinds where the backend may choose a target. Pause/command/
 * resume/improve address work that already exists; delete/secret/deploy/
 * spend keep their own confirmation gate and must not be re-routed. */
export function stewardRouteIsEligible(plan: StewardPlan): boolean {
    return plan.kind === 'create_task'
        || plan.kind === 'manage_local'
        || plan.kind === 'manage_cloud'
        || plan.kind === 'manage_mbot';
}

function normalizeStewardPlace(raw?: string): StewardPlace | '' {
    switch ((raw || '').trim().toLowerCase()) {
        case 'cloud':
            return 'cloud';
        case 'remote':
        case 'remote_device':
            return 'remote';
        case 'mbot':
            return 'mbot';
        case 'local':
            return 'local';
        default:
            return '';
    }
}

/** Merge the backend route into the host plan. It never invents a fact: when
 * the route is missing or only carries a mode, the plan stays as it was. */
export function applyStewardRoute(
    plan: StewardPlan,
    route: StewardRoute | null | undefined,
    lang?: string,
    hasFiles = false,
): StewardPlan {
    if (!route) return plan;
    const next: StewardPlan = { ...plan };
    if (route.mode === 'coding') next.mode = 'coding_dev';
    else if (route.mode === 'chat') next.mode = 'chat';
    const place = normalizeStewardPlace(route.place);
    if (!place) return next;
    next.place = place;
    next.location = place === 'cloud' ? 'cloud' : place === 'remote' ? 'remote_device' : '';
    next.routeQuestion = (route.question || '').trim();
    next.remoteCandidates = route.remote_candidates || [];
    next.mbotCandidates = route.mbot_candidates || [];
    next.mbotTotal = route.mbot_total || 0;
    if (place === 'mbot') {
        const action: StewardMBotAction = route.mbot_action
            || (route.mbot_id || route.mbot_name ? 'reuse' : 'none');
        next.mbotAction = action;
        next.mbotId = (route.mbot_id || '').trim();
        next.mbotName = (route.mbot_name || '').trim();
        if (!next.mbotName && next.mbotId) {
            const hit = (route.mbot_candidates || []).find((bot) => bot.id === next.mbotId);
            if (hit) next.mbotName = (hit.name || '').trim();
        }
        if (action === 'create' && !next.mbotName) {
            // The confirmation and the dispatch must name the same bot.
            next.mbotName = plan.name
                || localizeText(lang, 'Bubao assistant', '布宝助手', '布寶助手');
        }
        if (action === 'create') {
            next.needsConfirm = true;
            next.confirmQuestion = stewardTargetConfirmQuestion(next, lang, hasFiles);
            next.reply = stewardMBotCreateReply(next, lang, hasFiles);
        } else if (action === 'reuse' && (next.mbotId || next.mbotName)) {
            next.needsConfirm = plan.needsConfirm;
            next.confirmQuestion = plan.confirmQuestion;
            next.reply = stewardMBotReuseReply(next, lang, hasFiles);
        } else if (action === 'ask' || action === 'reuse') {
            // A reuse without a target is a question too; never let it fall
            // through to a local task.
            next.reply = stewardMBotAskReply(next, lang);
            next.routeQuestion = next.routeQuestion || 'mbot_choose';
        } else {
            next.place = 'local';
            next.location = '';
            next.mbotAction = 'none';
        }
    } else if (place === 'cloud') {
        next.cloudAgentId = (route.cloud_agent_id || '').trim();
        // A name without an id is not a reuse target: the confirmation must
        // never name an agent the dispatch will not use (that is how the
        // 2026-12-07 「北京天气」 confirm ended up on a brand-new task).
        next.cloudAgentName = next.cloudAgentId ? (route.cloud_agent_name || '').trim() : '';
        if (next.routeQuestion) {
            // cloud_unavailable / cloud_list_failed: there is no target to
            // promise. Replace the host sentence so it cannot read as "I
            // already arranged it"; the question stops the turn.
            next.needsConfirm = plan.needsConfirm;
            next.reply = stewardCloudPendingReply(lang);
        } else {
            next.needsConfirm = true;
            next.confirmQuestion = stewardTargetConfirmQuestion(next, lang, hasFiles);
            next.reply = stewardCloudTargetReply(next, lang);
        }
    } else if (place === 'remote') {
        next.remoteGrantId = (route.remote_grant_id || '').trim();
        next.remoteMachine = (route.remote_machine || '').trim();
        if (!next.remoteGrantId) {
            next.routeQuestion = next.routeQuestion || 'remote_none';
            next.needsConfirm = plan.needsConfirm;
            next.reply = stewardRemotePendingReply(lang);
        } else {
            next.needsConfirm = true;
            next.confirmQuestion = stewardTargetConfirmQuestion(next, lang, hasFiles);
            next.reply = stewardRemoteTargetReply(next, lang);
        }
    } else {
        next.needsConfirm = plan.needsConfirm;
    }
    if (next.facts) {
        const target = stewardTargetName(next, lang);
        const required = [...next.facts.required];
        if (target && !required.includes(target)) required.push(target);
        const travelNote = next.place !== 'local'
            ? stewardAttachmentTravelNote(lang, hasFiles).trim()
            : '';
        if (travelNote && !required.includes(travelNote)) required.push(travelNote);
        next.facts = {
            ...next.facts,
            intent: next.kind,
            goal: next.needsConfirm ? '' : next.facts.goal,
            place: stewardPlaceLabel(next.place, lang),
            target,
            required,
            confirm: next.needsConfirm,
        };
    }
    return next;
}

/** The target the operator must see in the confirmation or reply. */
export function stewardTargetName(plan: StewardPlan, lang?: string): string {
    switch (plan.place) {
        case 'mbot':
            return (plan.mbotName || '').trim()
                || localizeText(lang, 'a new MBot', '新建的 MBot', '新建的 MBot');
        case 'cloud':
            return (plan.cloudAgentName || '').trim()
                || localizeText(lang, 'a new cloud agent', '新建的云端 Agent', '新建的雲端 Agent');
        case 'remote':
            return (plan.remoteMachine || '').trim();
        default:
            return '';
    }
}

function stewardPlaceLabel(place: StewardPlace, lang?: string): string {
    switch (place) {
        case 'cloud':
            return localizeText(lang, 'Cloud agent', '云端 Agent', '雲端 Agent');
        case 'remote':
            return localizeText(lang, 'Remote computer', '远控电脑', '遠控電腦');
        case 'mbot':
            return 'MBot';
        default:
            return localizeText(lang, 'This computer', '本机', '本機');
    }
}

/** The host sentence while the cloud target is still being resolved. */
function stewardCloudPendingReply(lang?: string): string {
    return localizeText(
        lang,
        'This one goes to a cloud agent; let me confirm the target first.',
        '这件事要交给云端 Agent —— 我先确认一下目标。',
        '這件事要交給雲端 Agent —— 我先確認一下目標。',
    );
}

/** The host sentence while the remote machine is still being chosen. */
function stewardRemotePendingReply(lang?: string): string {
    return localizeText(
        lang,
        'This one goes to a remote computer; let me confirm which one first.',
        '这件事要发到远控电脑上 —— 我先确认要发到哪一台。',
        '這件事要發到遠控電腦上 —— 我先確認要發到哪一台。',
    );
}

/** The note that the originals travel with the task too. */
function stewardAttachmentTravelNote(lang?: string, hasFiles = false): string {
    if (!hasFiles) return '';
    return localizeText(
        lang,
        ' The original files are uploaded to the target too; if that fails, I will tell you.',
        '原文件会一起上传到执行环境；上传失败我会告诉你。',
        '原檔案會一起上傳到執行環境；上傳失敗我會告訴你。',
    );
}

/** The host sentence while the operator still has to choose a bot. */
export function stewardMBotAskReply(_plan: StewardPlan, lang?: string): string {
    return localizeText(
        lang,
        'This one goes to an MBot; tell me which one first.',
        '这件事交给 MBot 做 —— 先告诉我要用哪一个。',
        '這件事交給 MBot 做 —— 先告訴我要用哪一個。',
    );
}

export function stewardMBotCreateReply(plan: StewardPlan, lang?: string, hasFiles = false): string {
    const name = plan.mbotName || localizeText(lang, 'a new MBot', '新建的 MBot', '新建的 MBot');
    return localizeText(
        lang,
        `I will create an MBot named "${name}" and hand this over; nothing starts until you confirm.`,
        `我会新建一个 MBot「${name}」，把这件事交给它 —— 确认后开始。`,
        `我會新建一個 MBot「${name}」，把這件事交給它 —— 確認後開始。`,
    ) + stewardAttachmentTravelNote(lang, hasFiles);
}

export function stewardMBotReuseReply(plan: StewardPlan, lang?: string, hasFiles = false): string {
    const name = plan.mbotName || 'MBot';
    return localizeText(
        lang,
        `I am handing it to MBot "${name}"; it will report back when the round ends.`,
        `我把这件事交给 MBot「${name}」去做 —— 它这一轮做完会回来说。`,
        `我把這件事交給 MBot「${name}」去做 —— 它這一輪做完會回來。`,
    ) + stewardAttachmentTravelNote(lang, hasFiles);
}

function stewardCloudTargetReply(plan: StewardPlan, lang?: string): string {
    if (plan.cloudAgentName) {
        // A cloud agent's name is the task that created it; "sending the task
        // to it" reads like the two tasks are the same one. The dispatch
        // actually creates a NEW task on that agent — say so.
        return localizeText(
            lang,
            `Cloud agent "${plan.cloudAgentName}" is already there; I will create a new task on it after you confirm.`,
            `云端已经有「${plan.cloudAgentName}」了，我会在它上面新建一个任务 —— 确认后开始。`,
            `雲端已經有「${plan.cloudAgentName}」了，我會在它上面新建一個任務 —— 確認後開始。`,
        );
    }
    return localizeText(
        lang,
        'I will create a new cloud agent and run the task there after you confirm.',
        '我会在云端新建一个 Agent 来做这件事 —— 确认后开始。',
        '我會在雲端新建一個 Agent 來做這件事 —— 確認後開始。',
    );
}

export function stewardRemoteTargetReply(plan: StewardPlan, lang?: string): string {
    const name = plan.remoteMachine || localizeText(lang, 'the remote computer', '远控电脑', '遠控電腦');
    return localizeText(
        lang,
        `I will send the task to "${name}" after you confirm.`,
        `我把任务发到「${name}」上 —— 确认后开始。`,
        `我把任務發到「${name}」上 —— 確認後開始。`,
    );
}

/** The confirmation question for a non-local target or a new MBot. */
export function stewardTargetConfirmQuestion(plan: StewardPlan, lang?: string, hasFiles = false): string {
    const note = stewardAttachmentTravelNote(lang, hasFiles);
    if (plan.place === 'mbot') {
        const name = plan.mbotName || localizeText(lang, 'a new MBot', '新建的 MBot', '新建的 MBot');
        return localizeText(
            lang,
            `This will create a new MBot "${name}" and hand the task to it. Confirm?`,
            `这会新建一个 MBot「${name}」并把任务交给它，确认吗？`,
            `這會新建一個 MBot「${name}」並把任務交給它，確認嗎？`,
        ) + note;
    }
    if (plan.place === 'cloud') {
        if (plan.cloudAgentName) {
            // A new task on the named agent, not "send it over": the agent's
            // name is its first task, and the operator must not read this as
            // appending to that task.
            return localizeText(
                lang,
                `This creates a new task on cloud agent "${plan.cloudAgentName}" and runs it there. Confirm?`,
                `要在云端 Agent「${plan.cloudAgentName}」上新建一个任务并执行吗？`,
                `要在雲端 Agent「${plan.cloudAgentName}」上新建一個任務並執行嗎？`,
            ) + note;
        }
        return localizeText(
            lang,
            'This creates a new cloud agent and runs the task there. Confirm?',
            '要在云端新建一个 Agent 并在上面执行吗？',
            '要在雲端新建一個 Agent 並在上面執行嗎？',
        ) + note;
    }
    if (plan.place === 'remote') {
        const name = plan.remoteMachine || localizeText(lang, 'the remote computer', '远控电脑', '遠控電腦');
        return localizeText(
            lang,
            `Send the task to "${name}"?`,
            `把任务发到「${name}」上执行？`,
            `把任務發到「${name}」上執行？`,
        ) + note;
    }
    return '';
}

/** True when the turn is waiting for the operator to name a bot or machine. */
export function stewardRouteNeedsAnswer(plan: StewardPlan): boolean {
    if (!plan.routeQuestion) return false;
    if (plan.place === "cloud") {
        // cloud_unavailable / cloud_list_failed: there is no target to
        // confirm, so the turn stops at the question.
        return true;
    }
    if (plan.place === "mbot") {
        return plan.mbotAction === 'ask' || (!plan.mbotId && !plan.mbotName);
    }
    if (plan.place === "remote") {
        return !plan.remoteGrantId;
    }
    return false;
}

/** The localized question for a route that needs an answer. */
export function stewardRouteQuestionText(plan: StewardPlan, lang?: string): string {
    const code = (plan.routeQuestion || '').trim();
    if (code === 'mbot_choose') {
        const names = (plan.mbotCandidates || []).map((bot) => `「${bot.name}」`);
        const more = (plan.mbotTotal || 0) > names.length
            ? localizeText(lang, ` and ${(plan.mbotTotal || 0) - names.length} more`, ` 等 ${plan.mbotTotal} 个`, ` 等 ${plan.mbotTotal} 個`)
            : '';
        const list = names.length > 0
            ? names.join(localizeText(lang, ', ', '、', '、')) + more
            : localizeText(lang, 'none yet', '还没有', '還沒有');
        return localizeText(
            lang,
            `Which MBot should take it? ${list}. Reply with its name, or say "new" to create one.`,
            `要交给哪个 MBot？${list}。回复它的名字，或者回复「新建」创建一个。`,
            `要交給哪個 MBot？${list}。回覆它的名字，或者回覆「新建」建立一個。`,
        );
    }
    if (code === 'mbot_none') {
        return localizeText(
            lang,
            'There is no MBot yet. Say "new" and I will create one for this task.',
            '现在还没有 MBot —— 你说「新建」，我就为这件事创建一个。',
            '現在還沒有 MBot —— 你說「新建」，我就為這件事建立一個。',
        );
    }
    if (code === 'remote_multiple') {
        const names = (plan.remoteCandidates || []).map((grant) => `「${grant.name}」`);
        return localizeText(
            lang,
            `Which computer should run it? ${names.join(localizeText(lang, ', ', '、', '、'))}. Reply with the machine name.`,
            `要用哪台电脑？${names.join('、')}。回复机器名字。`,
            `要用哪台電腦？${names.join('、')}。回覆機器名字。`,
        );
    }
    if (code === 'remote_list_failed') {
        return localizeText(
            lang,
            'I cannot read the remote-control list right now, so nothing was created. Try again shortly.',
            '暂时读不到远控列表，我没有创建任何东西 —— 稍后再试一次。',
            '暫時讀不到遠控列表，我沒有建立任何東西 —— 稍後再試一次。',
        );
    }
    if (code === 'remote_none') {
        return localizeText(
            lang,
            'There is no online remote-control grant. Make sure that computer is online and authorized in 远控, then tell me again.',
            '现在没有在线的远控授权 —— 先在「远控」里确认那台电脑在线并已授权，再跟我说一次。',
            '現在沒有在線的遠控授權 —— 先在「遠控」裡確認那台電腦在線並已授權，再跟我說一次。',
        );
    }
    if (code === 'cloud_unavailable') {
        return localizeText(
            lang,
            'Cloud agents are not enabled for this account. Tell me again after the cloud agent switch is on.',
            '这个账号的云端 Agent 还没有开通 —— 开通之后再跟我说一次。',
            '這個帳號的雲端 Agent 還沒有開通 —— 開通之後再跟我說一次。',
        );
    }
    if (code === 'cloud_list_failed') {
        return localizeText(
            lang,
            'I cannot read the cloud agent list right now, so nothing was created. Try again shortly.',
            '暂时读不到云端 Agent 列表，我没有创建任何东西 —— 稍后再试一次。',
            '暫時讀不到雲端 Agent 列表，我沒有建立任何東西 —— 稍後再試一次。',
        );
    }
    return '';
}

/** Choose an MBot from the operator's reply to the ask question. */
export function chooseStewardMBotReply(
    text: string,
    candidates: readonly StewardMBotCandidate[],
): { bot?: StewardMBotCandidate; create: boolean; name: string } | null {
    const lower = text.trim().toLowerCase();
    if (!lower) return null;
    for (const bot of candidates) {
        const name = (bot.name || '').trim();
        if (name && lower.includes(name.toLowerCase())) {
            return { bot, create: false, name };
        }
    }
    if (/新建|建立|create|new\b/.test(lower)) {
        return { create: true, name: namedBotFromText(text) };
    }
    return null;
}

function namedBotFromText(text: string): string {
    for (const marker of ['叫', '名字叫', '命名为', 'named ', 'called ']) {
        const at = text.toLowerCase().indexOf(marker);
        if (at < 0) continue;
        let rest = text.slice(at + marker.length).trim().replace(/^[「『"'“”\s]+/, '');
        if (!rest) continue;
        for (const stop of ['，', ',', '。', '.', '！', '!', '？', '?', '\n', ' ']) {
            const cut = rest.indexOf(stop);
            if (cut > 0) {
                rest = rest.slice(0, cut);
                break;
            }
        }
        if (rest.trim()) return clipRunes(rest.trim(), 40);
    }
    return '布宝助手';
}

/** Choose a remote machine from the operator's reply to the ask question. */
export function chooseStewardRemoteReply(
    text: string,
    candidates: readonly StewardRemoteCandidate[],
): StewardRemoteCandidate | null {
    const lower = text.trim().toLowerCase();
    if (!lower) return null;
    for (const grant of candidates) {
        const name = (grant.name || '').trim();
        if (name && lower.includes(name.toLowerCase())) return grant;
    }
    return null;
}

/** Remember which bot run a board row is waiting on. */
export function attachStewardMBotRun(id: string, botId: string, botName: string, requestId: string): void {
    const taskId = (id || '').trim();
    const request = (requestId || '').trim();
    if (!taskId || !request) return;
    replaceTasks(tasks.map((task) => (
        task.id === taskId
            ? { ...task, mbotBotId: botId, mbotBotName: botName, mbotRequestId: request }
            : task
    )));
}

/** The board row waiting on this bot run, if any. */
export function stewardTaskByMBotRequest(requestId: string): StewardTask | null {
    const request = (requestId || '').trim();
    if (!request) return null;
    return tasks.find((task) => (task.mbotRequestId || '') === request) || null;
}

function effectFor(kind: StewardKind): StewardEffect {
    switch (kind) {
        case 'delete':
            return 'delete';
        case 'secret':
        case 'config':
            return 'config';
        case 'deploy':
        case 'spend':
        case 'create_task':
            return 'create_task';
        case 'schedule':
            return 'schedule';
        case 'pause':
            return 'pause';
        case 'command':
            return 'command';
        case 'resume':
            return 'resume';
        case 'improve':
            return 'improve';
        case 'manage_local':
            return 'manage_local';
        case 'manage_cloud':
            return 'manage_cloud';
        case 'manage_mbot':
            return 'manage_mbot';
        default:
            return 'create_task';
    }
}

function statusFor(kind: StewardKind): string {
    if (kind === 'delete') return '已取消';
    if (kind === 'schedule') return '待处理';
    if (kind === 'pause') return '已暂停';
    return '进行中';
}

export function commitStewardPlan(
    plan: StewardPlan,
    opts: { confirmed: boolean; files?: StewardFile[] },
): { effects: StewardEffect[]; task: StewardTask | null; droppedRow?: StewardTask | null } {
    if (plan.needsConfirm && !opts.confirmed) {
        return { effects: [], task: null };
    }
    // A status question hands out nothing: the answer is the whole turn, and
    // no row is appended for it.
    // A census question is the same kind of turn: 布宝 counts the board and
    // answers. It never opens a task to ask — that is how a question about
    // the board used to leave a row named after the question on it.
    // A task list is the same: the list is the answer, and a row named
    // after the question is the junk this kind exists to stop.
    if (plan.kind === 'status_query' || plan.kind === 'status_census' || plan.kind === 'status_list' || plan.kind === 'small_talk') {
        return { effects: [], task: null };
    }
    // A dispatch turn hands out nothing here: it opens several tasks and
    // adjusts several others, and the workbench applies them one by one so
    // each one reports on its own.
    if (plan.kind === 'dispatch') {
        return { effects: [], task: null };
    }
    const effect = effectFor(plan.kind);
    if (plan.kind === 'pause') {
        const task = pauseExistingStewardTask();
        if (!task) return { effects: [], task: null };
        return { effects: [effect], task };
    }
    if (plan.kind === 'resume') {
        return { effects: [effect], task: null };
    }
    // A clock-less "每天" must not become a midnight job. An interval plan
    // (每10分钟) is different: the repeat gap is the whole schedule.
    if (plan.kind === 'schedule' && (plan.hour == null || plan.minute == null) && !(plan.intervalMinutes && plan.intervalMinutes > 0)) {
        return { effects: [], task: null };
    }
    // Do not append a row. A 进行中 command row has no project path, so the
    // next pause would treat it as the live task and leave the real one running.
    // A command and an improvement both address a task that is already there.
    // Neither appends a row: a row with no project path would be picked up by
    // the next pause and leave the real task running.
    if (plan.kind === 'command' || plan.kind === 'improve') {
        if (!latestStewardTaskWithPath()) return { effects: [], task: null };
        return { effects: [effect], task: null };
    }
    // A delete addresses an existing task. A second 已取消 row would sit
    // beside the one that was stopped. A 待处理 (or 需要处理) row never became
    // a real task, so deleting it just drops the row — no receipt beside it,
    // and nothing for the caller to stop. With nobody at all, the receipt row
    // below is the whole record.
    if (plan.kind === 'delete') {
        // 批量/按关键词删除历史任务记录：直接交由宿主调 DeleteTask，
        // 绝不落入下方分支把「删除所有XX任务」本身建成一条板面行。
        if (plan.deleteTargets !== undefined) {
            if (plan.deleteTargets.length === 0) return { effects: [], task: null };
            return { effects: [effect], task: null };
        }
        // 删除目标在计划里就定好了（plan.deleteTargetId）：答复、确认框和
        // 真删必须是同一件。目标自己没了（用户点头之前就收工了）就不删别的
        // —— 删另一件就是没经过用户点头。
        if (plan.deleteTargetId) {
            const target = tasks.find((task) => task.id === plan.deleteTargetId) || null;
            if (!target) return { effects: [], task: null };
            return { effects: [effect], task: target };
        }
        if (latestStewardTaskWithPath()) return { effects: [effect], task: null };
        const pendingVictim = newestWithStatus('待处理') || newestWithStatus('需要处理');
        if (pendingVictim) {
            removeStewardTask(pendingVictim.id);
            // The row may own a live scheduler entry; the caller deletes it
            // through DeleteScheduledTask so the schedule does not outlive
            // the row it came from.
            return { effects: [], task: null, droppedRow: pendingVictim };
        }
    }
    const task: StewardTask = {
        id: `bubao-${++seq}`,
        name: plan.name,
        goal: plan.goal,
        status: statusFor(plan.kind),
        recency: Date.now(),
        hostAuthored: false,
        referenceFiles: opts.files ? opts.files.slice() : [],
        projectPath: '',
        place: plan.place,
        hour: plan.hour,
        minute: plan.minute,
    };
    replaceTasks([...tasks, task]);
    return { effects: [effect], task };
}

export function stewardCommitIsManagementOnly(effects: readonly string[]): boolean {
    return effects.every((effect) => (EFFECT_ALLOW as readonly string[]).includes(effect));
}

function hubName(value: string | undefined): boolean {
    const name = (value || '').trim();
    if (!name) return false;
    if (HUB_NAME_ALIASES.includes(name)) return true;
    return name.toLowerCase() === 'hub-llm';
}

function providerIsHub(provider: BubaoProviderRef): boolean {
    return !!provider.is_hub_service || hubName(provider.name) || hubName(provider.id);
}

function findProvider(providers: BubaoProviderRef[], id: string): BubaoProviderRef | undefined {
    const want = id.trim();
    if (!want) return undefined;
    return providers.find((provider) => (provider.id || '').trim() === want || (provider.name || '').trim() === want);
}

function officialAuto(providers: BubaoProviderRef[], fellBack: boolean): BubaoModelChoice {
    const hub = providers.find((provider) => providerIsHub(provider));
    if (hub) {
        const name = (hub.name || '').trim() || 'MaClaw 官方';
        return {
            providerId: (hub.id || '').trim(),
            providerName: name,
            model: 'auto',
            official: true,
            fellBack,
        };
    }
    return { providerId: '', providerName: 'MaClaw 官方', model: 'auto', official: true, fellBack };
}

export function resolveBubaoModel(
    profile: BubaoProfileRef | null | undefined,
    providers: BubaoProviderRef[] = [],
    availability = '',
): BubaoModelChoice {
    const pid = (profile?.provider_id || '').trim();
    const model = (profile?.model || '').trim();
    if (!pid && (!model || model.toLowerCase() === 'auto')) {
        return officialAuto(providers, false);
    }
    const found = pid ? findProvider(providers, pid) : undefined;
    const hub = (found && providerIsHub(found)) || hubName(pid);
    if (hub) {
        const kept = model || 'auto';
        const hubProvider = found && providerIsHub(found) ? found : providers.find((provider) => providerIsHub(provider));
        return {
            providerId: (hubProvider?.id || pid).trim(),
            providerName: (hubProvider?.name || '').trim() || 'MaClaw 官方',
            model: kept,
            official: true,
            fellBack: false,
        };
    }
    const ready = availability === '' || availability === 'ready';
    if (ready && found && model) {
        return {
            providerId: (found.id || pid).trim(),
            providerName: (found.name || '').trim(),
            model,
            official: false,
            fellBack: false,
        };
    }
    return officialAuto(providers, true);
}

/** One provider a task may run on, with the models it offers. */
export interface BubaoTaskModelOption {
    /** The provider name the create call resolves against. */
    name: string;
    /** The models this provider offers. */
    models: string[];
    /** The official service: its models are the official bands. */
    official: boolean;
}

/** One provider row as the app hands it out. */
export interface BubaoTaskProviderWire {
    id?: string;
    name?: string;
    model?: string;
    models?: string[];
    connection_test_passed?: boolean;
    is_hub_service?: boolean;
}

/**
 * The providers a task may run on.
 *
 * Only a provider whose connection test passed is offered, plus the one the
 * app currently uses. That is the rule the task creator resolves against,
 * so the picker cannot offer something a create would reject. The official
 * service is always offered: it is this app's own service.
 */
export function bubaoTaskModelOptions(
    providers: readonly BubaoTaskProviderWire[] | undefined | null,
    current = '',
): BubaoTaskModelOption[] {
    const list = Array.isArray(providers) ? providers : [];
    const currentName = (current || '').trim();
    const out: BubaoTaskModelOption[] = [];
    for (const provider of list) {
        const name = String(provider?.name || '').trim();
        if (!name) continue;
        const official = provider?.is_hub_service === true;
        const tested = provider?.connection_test_passed === true;
        if (!official && !tested && name !== currentName) continue;
        const models = bubaoProviderModelList(provider, official);
        if (models.length === 0) continue;
        out.push({ name, models, official });
    }
    return out;
}

/**
 * The models one provider offers. The official service offers the bands
 * (auto / low / mid / high); every other provider offers what it listed.
 */
function bubaoProviderModelList(provider: BubaoTaskProviderWire, official: boolean): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    const add = (value: unknown) => {
        const model = String(value || '').trim();
        if (!model) return;
        const key = model.toLowerCase();
        if (seen.has(key)) return;
        seen.add(key);
        out.push(model);
    };
    if (official) hubOfficialModelAliases().forEach(add);
    add(provider?.model);
    (provider?.models || []).forEach(add);
    return out;
}

export interface DisplayPet {
    skin: string;
    enabled: boolean;
    persist: false;
}

export function displayPet(
    saved: { skin?: string; enabled?: boolean } | undefined,
    working: boolean,
): DisplayPet {
    if (working) return { skin: 'ragdoll', enabled: true, persist: false };
    if (!saved) return { skin: 'ragdoll', enabled: false, persist: false };
    const skin = (saved.skin || '').trim() || 'ragdoll';
    return { skin, enabled: !!saved.enabled, persist: false };
}


/* --- 连接器：布宝能拿什么去接这件事 --------------------------------- */

/** One connector 布宝 can hand a job to (this machine's MCP servers). */
export interface BubaoConnector {
    id: string;
    name: string;
    /** "local" (added here) or "market" (installed from the capability market). */
    source: string;
    endpoint?: string;
    /** healthy | slow | degraded | unavailable | unknown */
    health: string;
    tools?: number;
}

/** The wire shape BubaoConnectors returns (snake_case, omitempty). */
export interface BubaoConnectorWire {
    id?: string;
    name?: string;
    source?: string;
    endpoint?: string;
    health?: string;
    tools?: number;
}

/** The connectors as the workbench uses them. */
export function normalizeBubaoConnectors(raw: unknown): BubaoConnector[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: BubaoConnector[] = [];
    for (const item of list) {
        const wire = (item || {}) as BubaoConnectorWire;
        const name = String(wire.name || "").trim();
        if (!name) continue;
        const tools = Number(wire.tools);
        out.push({
            id: String(wire.id || name),
            name,
            source: String(wire.source || "local"),
            endpoint: String(wire.endpoint || "").trim() || undefined,
            health: String(wire.health || "unknown").trim() || "unknown",
            tools: Number.isFinite(tools) && tools > 0 ? tools : undefined,
        });
    }
    return out;
}

// The plumbing words in a connector name say nothing about which service it
// is: 「京东 MCP」 and 「京东连接器」 are the same connector.
const CONNECTOR_NOISE_WORDS = [
    "mcp", "server", "servers", "connector", "connectors", "tool", "tools",
    "plugin", "plugins", "插件", "连接器", "連接器", "服务", "服務", "工具",
];

/**
 * The words that identify one connector.
 *
 * The name is the operator's own word for it, so the part that says which
 * service it is has to survive and the plumbing words do not. A connector
 * that is called nothing but "MCP" has no word of its own — it never matches.
 */
export function bubaoConnectorKeywords(name: string): string[] {
    const text = String(name || "").trim();
    if (!text) return [];
    const parts = text.split(/[\s\-_/·、,，]+/).filter(Boolean);
    const out: string[] = [];
    for (const raw of parts) {
        let part = raw;
        for (const noise of CONNECTOR_NOISE_WORDS) {
            // Latin noise words only count as whole words: "MCPHub" must
            // not become "hub" (every GitHub request would match it).
            const pattern = /[\u4e00-\u9fff]/.test(noise)
                ? new RegExp(noise, "g")
                : new RegExp(`\\b${noise}\\b`, "gi");
            part = part.replace(pattern, "");
        }
        part = part.trim();
        if (!part) continue;
        if (/[\u4e00-\u9fff]/.test(part)) {
            // A Chinese run is the identity itself (「京东」).
            out.push(part);
            continue;
        }
        const lower = part.toLowerCase();
        // One or two latin letters hit too easily ("go", "ai").
        if (lower.length >= 3) out.push(lower);
    }
    return Array.from(new Set(out));
}

/**
 * The connectors this request could use.
 *
 * The match is on the operator's own words: a connector named 「京东 MCP」
 * matches 「查一下京东价格」, and a request that names no service matches
 * nothing — 布宝 does not offer a connector the operator did not ask about.
 */
export function bubaoConnectorMatches(text: string, connectors: readonly BubaoConnector[]): BubaoConnector[] {
    const haystack = String(text || "").toLowerCase();
    if (!haystack.trim()) return [];
    const out: BubaoConnector[] = [];
    for (const connector of connectors || []) {
        if (!connector || !connector.name) continue;
        const keywords = bubaoConnectorKeywords(connector.name);
        if (keywords.length === 0) continue;
        if (keywords.some((keyword) => haystack.includes(keyword))) {
            out.push(connector);
        }
    }
    return out;
}

/**
 * The sentence that names the connector for this job.
 *
 * It names the job too: 「I can use a connector」 is a template, 「京东价格这
 * 件事我能用「京东 MCP」接」 lands on the work.
 */
export function stewardConnectorHint(subject: string, matched: readonly BubaoConnector[], lang?: string): string {
    const names = (matched || []).map((connector) => String(connector?.name || "").trim()).filter(Boolean);
    if (names.length === 0) return "";
    const english = (lang || "").toLowerCase().startsWith("en");
    const quoted = names.map((name) => (english ? `"${name}"` : `「${name}」`)).join(english ? ", " : "、");
    const thing = String(subject || "").trim();
    return localizeText(
        lang,
        thing ? `For "${thing}" I can plug in ${quoted}.` : `I can plug in ${quoted}.`,
        thing ? `「${thing}」这件事我能用${quoted}接。` : `这件事我能用${quoted}接。`,
        thing ? `「${thing}」這件事我能用${quoted}接。` : `這件事我能用${quoted}接。`,
    );
}

/* --- 每日汇总：默认排期 + 说真实状态的交待 --------------------------- */

/** The default slot for a daily digest. */
export const STEWARD_DIGEST_DEFAULT_HOUR = 8;
export const STEWARD_DIGEST_DEFAULT_MINUTE = 30;

/**
 * Any time expression at all \u2014 including the Chinese numerals the clock
 * parser cannot read.
 *
 * The digest default must not overrule a time the operator did say:
 * 「每天早上九点汇总」 is nine o'clock, and quietly scheduling it for
 * 08:30 would be a lie about what they asked for.
 */
function mentionsClock(text: string): boolean {
    return /\d{1,2}\s*[:：]\s*\d{2}/.test(text)
        || /\d{1,2}\s*点/.test(text)
        || /[零一二三四五六七八九十两]{1,3}\s*点/.test(text)
        || /\b\d{1,2}\s*(am|pm)\b/i.test(text);
}

/**
 * Is this turn asking for a daily digest of the operator's own work?
 *
 * Both halves have to be there: 「每天」 is the cadence, 「汇总」 is the
 * work. 「每天整理周报」 is a writing job, not a digest of what the operator
 * handed out — so it keeps asking for a clock like any other schedule.
 */
export function stewardDigestRequested(text: string): boolean {
    const trimmed = String(text || "").trim();
    if (!trimmed) return false;
    const daily = /每天|每日|天天|每工作日|每個工作日|every day|daily/i.test(trimmed);
    const digest = /汇总|匯總|总结|總結|日报|日報|回顾|回顧|汇报|匯報|摘要|简报|簡報|digest|summar/i.test(trimmed);
    return daily && digest;
}

/**
 * What the digest has to do when it wakes up.
 *
 * It has to say what to summarize (the work the operator handed out) and
 * that the answer is the real state — a digest that reads like a template is
 * worse than no digest.
 */
export function stewardDigestAction(userText: string, lang?: string): string {
    const said = String(userText || "").trim();
    return localizeText(
        lang,
        `Summarize the work I handed out, as it really stands: what each job is, what step it is at, what it produced. If nothing is running, say so plainly — ${said}`,
        `把我交待过的活按真实状态汇总给我：每件活叫什么、现在到哪一步、产出了什么；没有在跑的活就直说没有，别套话。（${said}）`,
        `把我交待過的活按真實狀態匯總給我：每件活叫什麼、現在到哪一步、產出了什麼；沒有在跑的活就直說沒有，別套話。（${said}）`,
    );
}
