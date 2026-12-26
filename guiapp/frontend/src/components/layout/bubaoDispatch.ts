// 布宝的跨任务调度：这一句是不是冲着家里已有的那几件来的。
//
// 识别靠两把**结构性**的尺子，不是词表：
//
//   - 话里点了名：某件活的名字、某件活所属项目的名字（项目名就是它实际
//     跑在的那个目录名 —— 和「范围」那条路同一把尺子，同一件事不许有两套
//     认法）。
//   - 话里说的是「那一堆」：指示/所属 + 任务/项目（我这几个项目、手上这些活）。
//     疑问量词不算（「有几个任务」问的是数，件数问句自己管）。
//
// 认出来了才问后端「这是不是调度回合」—— 问的是**模型**，不是词表。模型说
// 不是，这一轮就走原来那条路（开新活、问进度、拆解……）。布宝不抢活。

import { textHasSegment } from "./bubaoScope";

/** 一次最多拿多少行去问后端。 */
export const BUBBAO_DISPATCH_MAX_CANDIDATES = 24;

/** 板面上的一件事：行名、目录、状态、最后一次动静。 */
export interface BubaoDispatchRow {
    name: string;
    projectPath: string;
    /** 这件活实际跑在哪个目录 —— 它所属的项目就是那个目录的名字。 */
    workingDir?: string;
    status?: string;
    recency?: number;
}

/** 后端要的那一行（字段名跟后端的 JSON 对齐）。 */
export interface BubaoDispatchCandidate {
    name: string;
    project_path: string;
    /** 这件活跑在哪个目录。后端从它认项目名 —— 调用方说的项目名不算数。 */
    working_dir?: string;
    status?: string;
    recency?: number;
}

/**
 * 一次调查读到的一行活：状态、最后一段输出、报错、结束原因、用户当初的要求。
 *
 * 字段都在 —— 绑定那一层把它们标成可选，收口在这里做（缺的就当没有）。
 */
export interface BubaoSurveyRow {
    project_path: string;
    name: string;
    /** 这一行的唯一标识：同名的那几件带上项目名（模型按它指名要改哪一件）。 */
    label?: string;
    project: string;
    status: string;
    location: string;
    working_dir: string;
    mode: string;
    round: number;
    started_at: string;
    finished_at: string;
    output: string;
    error: string;
    end_reason: string;
    end_detail: string;
    goal: string;
    read_error: string;
}

/** 调查说明白的一条（整体或某一件）。 */
export interface BubaoDispatchFinding {
    scope: string;
    note: string;
}

/** 要新开的一件活。 */
export interface BubaoDispatchNewTask {
    name: string;
    goal: string;
    project: string;
    why: string;
}

/** 要调整的一件旧活。 */
export interface BubaoDispatchAdjustment {
    task: string;
    command: string;
    why: string;
    project_path: string;
    status: string;
}

/** 后端对「这是不是调度回合」的判读。 */
export interface BubaoDispatchTriggerResult {
    arrange: boolean;
    focus?: string[];
    reason?: string;
}

/** 后端给的方案：调查到的事实 + 据此的安排。 */
export interface BubaoDispatchPlanResult {
    survey?: BubaoSurveyRow[];
    findings?: BubaoDispatchFinding[];
    new_tasks?: BubaoDispatchNewTask[];
    adjustments?: BubaoDispatchAdjustment[];
    source?: string;
    reason?: string;
}

/**
 * 说话人指着「那一堆」，而不是某一件。
 *
 * 指示词/所属词 + 最多四个字 + 任务/项目。疑问量词（「有几个任务」）不算：
 * 那问的是数，件数问句自己管。
 */
const COLLECTIVE_RE =
    /(?:我|咱们|手上|手头|现有|各处|这些|那些|这批|那批|所有|全部|各个|这边|那边)[^，。！？!?；;\n]{0,4}?(?:任务|工作项|活儿|活|项目|工程|东西|事情)/u;

/** 去掉空白再比：行名里常有空格（「Q4 规划」），话里未必有。 */
function squash(text: string): string {
    return (text || '').replace(/\s+/g, '').toLowerCase();
}

/** 纯问候/客套短名不能靠裸子串或词边界误命中普通句子（例如历史任务「你好」「hi」
 * 误命中「你好呀，北京最近怎样？」），除非说话人同时明确提到了任务/项目/指代词。 */
const GREETING_TASK_NAME_RE = /^(?:(?:你|您)好(?:呀|啊|哇|哦|喔|呢|吗|嘛|哈|啦)?|嗨+|哈[喽啰咯]+|喂+|在吗|早(?:上好|安)?|上午好|中午好|下午好|晚上好|晚安|谢谢(?:你|您|啦|呀|啊)?|多谢|感谢|谢了|辛苦了|好的|好嘞|收到|明白|知道了|再见|拜拜|hi+|hello+|hey+|thanks|thankyou|ok|okay|bye+|goodbye)$/i;
const EXISTING_WORK_REF_RE = /任务|项目|工程|工作项|那件|那个|这件|这个|刚才|刚刚|上次|之前|task\b|project\b/i;

function isBareGreetingTaskName(name: string): boolean {
    const clean = (name || '').trim().replace(/[\s，,。\.！!？?～~、…—\-·•]+/gu, '');
    return clean.length > 0 && GREETING_TASK_NAME_RE.test(clean);
}

/**
 * 这一件活所属的项目。
 *
 * 项目是**它实际跑在的那个目录**：操作者叫项目就叫目录名（「QmStampRegV26」）。
 * 任务自己的目录不是项目 —— 它的末段是任务标题，拿它当项目名，用户说的
 * 项目名永远对不上。
 */
export function bubaoDispatchRowProject(row: BubaoDispatchRow): string {
    const dir = (row?.workingDir || '').trim().replace(/[\\/]+$/, '');
    if (!dir) return '';
    const parts = dir
        .split(/[\\/]+/)
        .map((part) => part.trim())
        .filter((part) => !!part);
    return parts.length ? parts[parts.length - 1] : '';
}

/** 这一行对不对得上话里点的那一个。 */
export function bubaoDispatchRowHit(row: BubaoDispatchRow, text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    const name = (row?.name || '').trim();
    if (name) {
        const allowBareName = !isBareGreetingTaskName(name) || EXISTING_WORK_REF_RE.test(trimmed);
        // 拉丁名按整词比（「AI」不算「AIData」），中文名按字面认（用户照着
        // 板面打字，板面上的空格未必照抄）。
        if (/^[a-z0-9_+.-]+$/i.test(name)) {
            if (allowBareName && textHasSegment(trimmed, name)) return true;
        } else {
            const sqName = squash(name);
            // 单字中文名不裸子串匹配；纯问候/客套短名仅在话里同时指代任务/项目时才匹配，
            // 避免旧任务「你好」把「你好呀，北京最近怎样？」拖进跨任务调度并阻断闲聊判定。
            if (Array.from(sqName).length >= 2 && allowBareName) {
                if (squash(trimmed).includes(sqName)) {
                    return true;
                }
            }
        }
    }
    // 项目名按目录名认，词边界跟范围那条路同一把尺子（「workprj」里没有「work」）。
    const project = bubaoDispatchRowProject(row);
    if (project && textHasSegment(trimmed, project)) return true;
    return false;
}

/** 话里点了名的那几件。 */
export function bubaoDispatchNamedRows(
    text: string,
    rows: readonly BubaoDispatchRow[],
): BubaoDispatchRow[] {
    const hit: BubaoDispatchRow[] = [];
    const seen = new Set<string>();
    for (const row of rows || []) {
        const name = (row?.name || '').trim();
        const path = (row?.projectPath || '').trim();
        if (!name && !path) continue;
        if (!bubaoDispatchRowHit(row, text)) continue;
        const key = (path || name).toLowerCase();
        if (seen.has(key)) continue;
        seen.add(key);
        hit.push({ ...row, name, projectPath: path });
    }
    return hit;
}

/** 这一句是不是冲着家里已有的那几件来的。 */
export function bubaoDispatchPointsAtExistingWork(
    text: string,
    rows: readonly BubaoDispatchRow[],
): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    if (bubaoDispatchNamedRows(trimmed, rows).length > 0) return true;
    return COLLECTIVE_RE.test(trimmed);
}

/**
 * 这一轮拿去问后端的是哪几件。
 *
 * 点了名就只给点的那几件 —— 模型看到的就是操作者说的那些。没点名（说的是
 * 「这些」「手上这些」）就给板上最近的那几件。
 */
export function bubaoDispatchCandidates(
    text: string,
    rows: readonly BubaoDispatchRow[],
): { candidates: BubaoDispatchCandidate[]; named: boolean } {
    const named = bubaoDispatchNamedRows(text, rows);
    const source = named.length > 0 ? named : [...(rows || [])];
    const candidates: BubaoDispatchCandidate[] = [];
    const seen = new Set<string>();
    for (const row of source) {
        const path = (row?.projectPath || '').trim();
        if (!path) continue;
        const key = path.toLowerCase();
        if (seen.has(key)) continue;
        seen.add(key);
        candidates.push({
            name: (row?.name || '').trim(),
            project_path: path,
            working_dir: (row?.workingDir || '').trim(),
            status: row?.status,
            recency: row?.recency,
        });
        if (candidates.length >= BUBBAO_DISPATCH_MAX_CANDIDATES) break;
    }
    return { candidates, named: named.length > 0 };
}
