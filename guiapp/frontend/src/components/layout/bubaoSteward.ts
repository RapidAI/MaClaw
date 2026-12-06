// 布宝 arranges work. The host sentence is synchronous. Domain work stays
// inside a task this module records; it never edits files, runs a shell, or
// deploys by itself.

import { localizeText } from "../../i18n";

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
    | 'resume';

export type StewardFileKind = 'image' | 'document';

export interface StewardFile {
    name: string;
    kind: StewardFileKind;
    /** Absolute path when the picker provided one. Empty means only the name is known. */
    path?: string;
}

export interface StewardPlan {
    kind: StewardKind;
    needsConfirm: boolean;
    goal: string;
    hostAuthored: false;
    reply: string;
    hour?: number;
    minute?: number;
    mode: 'coding_dev' | 'chat';
    location: '';
    name: string;
    resumeTargets?: ResumeTarget[];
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
    hour?: number;
    minute?: number;
    scheduleId?: string;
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
    'manage_local', 'manage_cloud', 'manage_mbot', 'command', 'resume',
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
/** Paths we just resumed while the catalog already looked finished.
 * That snapshot is the earlier run. It must not flip the row to 已完成
 * until this path is seen live again. */
const resumeFinishHold = new Set<string>();

function notify() {
    listeners.forEach((listener) => listener());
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
    resumeFinishHold.clear();
    notify();
}

export function applyStewardTaskStatus(id: string, status: string) {
    const current = tasks.find((task) => task.id === id);
    if (!current || current.status === status) return;
    replaceTasks(tasks.map((task) => (task.id === id ? { ...task, status } : task)));
}

export function attachStewardProjectPath(id: string, projectPath: string) {
    replaceTasks(tasks.map((task) => (task.id === id ? { ...task, projectPath } : task)));
}

/** Drop a board row outright. Only rows that never became a real task
 * (待处理 schedules, 需要处理 create failures) use this; a path row is
 * cancelled through BubaoStopTask instead. */
export function removeStewardTask(id: string) {
    replaceTasks(tasks.filter((task) => task.id !== id));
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
 * create call has no separate files field. */
export function stewardCreatePrompt(goal: string, files: StewardFile[], lang?: string): string {
    const body = goal.trim();
    const lines: string[] = [];
    for (const file of files) {
        const name = file.name.trim();
        const path = (file.path || '').trim();
        if (name) lines.push(name);
        if (path && path !== name) lines.push(path);
    }
    if (lines.length === 0) return body;
    const block = [
        localizeText(lang, 'Reference files:', '参考文件：', '參考檔案：'),
        ...lines.map((line) => `- ${line}`),
    ].join('\n');
    return body ? `${body}\n\n${block}` : block;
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
function catalogTaskLooksFailed(item: {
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
    'success', 'done', 'coding', 'chat', 'error', 'blocked',
]);

/** A catalog phase is a place-name only when a person could read it as one.
 * Machine ids and paths stay out of the reply. */
export function stewardStanding(phase?: string): string {
    const value = (phase || '').trim();
    if (!value || /[\\/]/.test(value)) return '';
    if (Array.from(value).length > 16) return '';
    if (!/[\u4e00-\u9fff]/.test(value)) return '';
    if (/^(进行中|已暂停|待处理|需要处理|已完成|已取消|暫停)$/.test(value)) return '';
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
            'Got it. There is no unfinished task to continue right now.',
            '我收到了。现在没有未完成的任务可以接着推进。',
            '我收到了。現在沒有未完成的任務可以接著推進。',
        );
    }
    const named = targets.map((target) => resumeStandingLine(target, lang)).join('\n');
    return localizeText(
        lang,
        `Got it. I found the unfinished tasks and arranged them to continue:\n${named}\nThe work itself stays inside those tasks.`,
        `我收到了。我找出还没完成的任务，安排它们接着做：\n${named}\n具体的事仍由这些任务自己做。`,
        `我收到了。我找出還沒完成的任務，安排它們接著做：\n${named}\n具體的事仍由這些任務自己做。`,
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

function isCommandUtterance(text: string): boolean {
    if (/发命令|发一条命令/.test(text)) return true;
    if (/^命令[:：\s]/.test(text)) return true;
    if (/\bsend command\b/i.test(text)) return true;
    return false;
}

function domainVerb(text: string): boolean {
    return /写代码|改文件|\bshell\b|\bssh\b|\bshop\b/i.test(text);
}

function classify(text: string): StewardKind {
    if (/删除|刪除|\bdelete\b|\bremove\b/i.test(text)) return 'delete';
    if (/密钥|密鑰|API key|api key|apikey|api_key|\btoken\b/i.test(text)) return 'secret';
    if (/部署|\bdeploy\b/i.test(text)) return 'deploy';
    if (/花钱|花錢|支付|购买|購買|付款|\bspend\b|\bpay\b/i.test(text)) return 'spend';
    if (/定时|定時|排期|每天|每晚|\bschedule\b|\bcron\b|\bdaily\b|\bweekly\b|\bevery day\b|\bremind me\b/i.test(text)) return 'schedule';
    if (/\bmbot\b/i.test(text)) return 'manage_mbot';
    if (/云端|雲端|\bcloud\b/i.test(text)) return 'manage_cloud';
    if (/本机|本地助手|本機|local agent/i.test(text)) return 'manage_local';
    if (/配置|设置|設定|\bsettings?\b|\bconfigure\b/i.test(text)) return 'config';
    if (/暂停|暫停|\bpause\b/i.test(text)) return 'pause';
    if (isCommandUtterance(text)) return 'command';
    if (resumeUtterance(text)) return 'resume';
    return 'create_task';
}

function modeFor(kind: StewardKind, text: string): 'coding_dev' | 'chat' {
    if (kind === 'deploy') return 'coding_dev';
    if (domainVerb(text) && (kind === 'create_task' || kind === 'spend')) return 'coding_dev';
    return 'chat';
}

function quoteOf(text: string): string {
    return clipRunes(text.trim(), 80);
}

export function stewardFirstReply(kind: StewardKind, text: string, files: StewardFile[], lang?: string): string {
    const quoted = quoteOf(text);
    const names = files.map((file) => file.name).join('、');
    if (!text.trim() && files.length === 0) {
        return localizeText(
            lang,
            'Got it. I will arrange that as you said; the work itself happens inside the task.',
            '我收到了。我按你刚才的话去安排，具体的事交给对应的任务。',
            '我收到了。我按你剛才的話去安排，具體的事交給對應的任務。',
        );
    }
    if (!text.trim() && files.length > 0) {
        return localizeText(
            lang,
            `Got it. These attachments go to the task as reference: ${names}.`,
            `我收到了。这些附件交给这项任务做参考：${names}。`,
            `我收到了。這些附件交給這項任務做參考：${names}。`,
        );
    }
    switch (kind) {
        case 'delete':
            return localizeText(
                lang,
                'Got it. Deleting this task needs your confirmation first. I will not cancel it until you confirm.',
                '我收到了。删除这项任务要先等你确认。确认前我不会取消它。',
                '我收到了。刪除這項任務要先等你確認。確認前我不會取消它。',
            );
        case 'secret':
            return localizeText(
                lang,
                'Got it. Changing the key needs your confirmation first. Nothing is written until you confirm.',
                '我收到了。改密钥要先等你确认。确认前我不会写入这项任务的密钥，现在还没改。',
                '我收到了。改密鑰要先等你確認。確認前我不會寫入這項任務的密鑰，現在還沒改。',
            );
        case 'deploy':
            return localizeText(
                lang,
                'Got it. Deploying needs your confirmation first. I will not schedule the deployment until you confirm.',
                '我收到了。部署要先等你确认。确认前我不会安排这项任务去部署。',
                '我收到了。部署要先等你確認。確認前我不會安排這項任務去部署。',
            );
        case 'spend':
            return localizeText(
                lang,
                'Got it. Spending needs your confirmation first. I will not arrange this task until you confirm.',
                '我收到了。花钱要先等你确认。确认前我不会安排这项任务。',
                '我收到了。花錢要先等你確認。確認前我不會安排這項任務。',
            );
        case 'pause':
            return localizeText(
                lang,
                `Got it. Pausing a task as you said: "${quoted}".`,
                `我收到了。我按你刚才的话暂停这项任务：「${quoted}」。`,
                `我收到了。我按你剛才的話暫停這項任務：「${quoted}」。`,
            );
        case 'schedule':
            return localizeText(
                lang,
                `Got it. Scheduling a task as you said: "${quoted}".`,
                `我收到了。我按你刚才的话排期这项任务：「${quoted}」。`,
                `我收到了。我按你剛才的話排期這項任務：「${quoted}」。`,
            );
        case 'manage_mbot':
            return localizeText(
                lang,
                `Got it. Arranging a task to check MBot as you said: "${quoted}".`,
                `我收到了。我按你刚才的话安排这项任务，去看 MBot：「${quoted}」。`,
                `我收到了。我按你剛才的話安排這項任務，去看 MBot：「${quoted}」。`,
            );
        case 'manage_cloud':
            return localizeText(
                lang,
                `Got it. Arranging a task to manage cloud agents as you said: "${quoted}".`,
                `我收到了。我按你刚才的话安排这项任务，去管云端 Agent：「${quoted}」。`,
                `我收到了。我按你剛才的話安排這項任務，去管雲端 Agent：「${quoted}」。`,
            );
        case 'manage_local':
            return localizeText(
                lang,
                `Got it. Arranging a task to manage the local assistant as you said: "${quoted}".`,
                `我收到了。我按你刚才的话安排这项任务，去管本机助手：「${quoted}」。`,
                `我收到了。我按你剛才的話安排這項任務，去管本機助手：「${quoted}」。`,
            );
        case 'config':
            return localizeText(
                lang,
                `Got it. Arranging this task's configuration as you said: "${quoted}".`,
                `我收到了。我按你刚才的话安排这项任务的配置：「${quoted}」。`,
                `我收到了。我按你剛才的話安排這項任務的配置：「${quoted}」。`,
            );
        case 'command':
            return localizeText(
                lang,
                `Got it. Sending your command to the task: "${quoted}".`,
                `我收到了。我按你刚才的话给这项任务发命令：「${quoted}」。`,
                `我收到了。我按你剛才的話給這項任務發命令：「${quoted}」。`,
            );
        case 'resume':
            return localizeText(
                lang,
                'Got it. I found the unfinished tasks and arranged them to continue. The work itself stays inside those tasks.',
                '我收到了。我找出还没完成的任务，安排它们接着做。具体的事仍由这些任务自己做。',
                '我收到了。我找出還沒完成的任務，安排它們接著做。具體的事仍由這些任務自己做。',
            );
        default:
            return localizeText(
                lang,
                `Got it. I arranged a task for what you said: "${quoted}". The work itself happens inside the task.`,
                `我收到了。我按你刚才的话安排一个任务：「${quoted}」。具体的事交给这个任务去做。`,
                `我收到了。我按你剛才的話安排一個任務：「${quoted}」。具體的事交給這個任務去做。`,
            );
    }
}

export function planStewardTurn(text: string, files: StewardFile[] = [], resumeTargets: ResumeTarget[] = [], lang?: string): StewardPlan {
    const trimmed = text.trim();
    const attachmentOnly = !trimmed && files.length > 0;
    const kind: StewardKind = attachmentOnly || !trimmed ? 'create_task' : classify(trimmed);
    const needsConfirm = kind === 'delete' || kind === 'secret' || kind === 'deploy' || kind === 'spend';
    let goal = trimmed;
    if (kind === 'secret') goal = localizeText(lang, 'update the API key', '更新密钥', '更新密鑰');
    else if (attachmentOnly) goal = localizeText(lang, 'process the attached files', '处理附上的文件', '處理附上的檔案');
    else if (!trimmed) goal = '';
    const clock = kind === 'schedule' ? parseClock(trimmed) : {};
    const continuing = kind === 'resume';
    const scheduleWithoutClock = kind === 'schedule' && clock.hour == null;
    const pauseWithoutVictim = kind === 'pause' && !newestWithStatus('进行中') && !newestWithStatus('待处理');
    // A command addresses an existing task. With nobody to receive it, say so
    // before any board row could be invented.
    const commandWithoutTarget = kind === 'command' && !latestStewardTaskWithPath();
    let reply = stewardFirstReply(attachmentOnly ? 'create_task' : kind, trimmed, files, lang);
    if (continuing) reply = resumeReply(resumeTargets, lang);
    else if (scheduleWithoutClock) reply = localizeText(
        lang,
        'Got it. Scheduling needs a specific time, like 8:30 daily. Nothing was scheduled yet.',
        '我收到了。排期要有具体时间，例如每天 8:30。我还没有排这项任务。',
        '我收到了。排期要有具體時間，例如每天 8:30。我還沒排這項任務。',
    );
    else if (pauseWithoutVictim) reply = localizeText(
        lang,
        'Got it. There is no running or waiting task to pause.',
        '我收到了。现在没有进行中或待处理的任务可以暂停。',
        '我收到了。現在沒有進行中或待處理的任務可以暫停。',
    );
    else if (commandWithoutTarget) reply = localizeText(
        lang,
        'Got it. There is no task to receive the command. Nothing was sent.',
        '我收到了。现在没有可以发命令的任务。我还没有发出这条命令。',
        '我收到了。現在沒有可以發命令的任務。我還沒發出這條命令。',
    );
    return {
        kind,
        needsConfirm,
        goal,
        hostAuthored: false,
        reply,
        hour: clock.hour,
        minute: clock.minute,
        mode: modeFor(kind, trimmed),
        location: '',
        name: taskNameFromGoal(goal, lang),
        resumeTargets: continuing ? resumeTargets : undefined,
    };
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
    const effect = effectFor(plan.kind);
    if (plan.kind === 'pause') {
        const task = pauseExistingStewardTask();
        if (!task) return { effects: [], task: null };
        return { effects: [effect], task };
    }
    if (plan.kind === 'resume') {
        return { effects: [effect], task: null };
    }
    // A clock-less "每天" must not become a midnight job.
    if (plan.kind === 'schedule' && (plan.hour == null || plan.minute == null)) {
        return { effects: [], task: null };
    }
    // Do not append a row. A 进行中 command row has no project path, so the
    // next pause would treat it as the live task and leave the real one running.
    if (plan.kind === 'command') {
        if (!latestStewardTaskWithPath()) return { effects: [], task: null };
        return { effects: [effect], task: null };
    }
    // A delete addresses an existing task. A second 已取消 row would sit
    // beside the one that was stopped. A 待处理 (or 需要处理) row never became
    // a real task, so deleting it just drops the row — no receipt beside it,
    // and nothing for the caller to stop. With nobody at all, the receipt row
    // below is the whole record.
    if (plan.kind === 'delete') {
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
