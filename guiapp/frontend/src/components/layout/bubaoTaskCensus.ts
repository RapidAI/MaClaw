// 布宝数板面时读的那几份真相。
//
// 数字必须和界面同源：侧边栏、任务栏角标、USB 设备都用
// taskStatusBucketFor / visibleTaskRows 判定「进行中」，这里用同一套，
// 免得布宝报一个数、界面显示另一个数。
//
// 两份清单一起数：
//   - 任务清单（现读）：侧边栏看到的那几行。清单是现读现数的 —— 刚派
//     出去的那一件已经在后端的清单里了，只是前端那份快照还没刷新。
//   - 板面（进程内）：布宝自己交待出去的行。任务清单里那一行的状态快照
//     还没落下时，板面知道它在跑。
//
// 同一件事在两边都有时按路径去重，只数一次。

import { ListTasks } from "../../../wailsjs/go/main/App";
import { visibleTaskRows } from "../ai/codingTaskMode";
import { listedTaskTitle } from "../ai/describeTaskTitle";
import { normalizeProjectSessionPath } from "../ai/aiAssistantPanelSessionUtils";
import { taskStatusBucketFor } from "./SidebarTaskManagement";
import { normalizeTaskPathKey } from "./bubaoTaskActions";
import {
    catalogTaskLooksCancelled,
    catalogTaskLooksFailed,
    catalogTaskLooksFinished,
    getStewardTasks,
    stewardCensusRowHit,
    stewardListHit,
    stewardTopicIsFragment,
    type StewardCensusNames,
    type StewardTask,
    type StewardTaskCensus,
} from "./bubaoSteward";

/** 一次普查读多少条任务。跑着的活总是最近的那几条。 */
const BUBBAO_CENSUS_TASK_LIMIT = 500;

/** 一面最多记几个名字。答复最多念三个，其余的不必留在内存里。 */
const BUBBAO_CENSUS_MAX_NAMES = 5;

/** 普查读到的一行任务。侧边栏那一行的形状，窄一点也够用。 */
export type BubaoCensusRow = {
    id?: string;
    name?: string;
    project_path?: string;
    working_dir?: string;
    has_output?: boolean;
    tags?: string[];
    active_workflow?: { status?: string; phase?: string; pending_review?: boolean } | null;
    last_activity?: string;
};

/** 板面自己的一行落在哪一面。板面的词就是布宝嘴里的词。 */
export type CensusBucket = 'running' | 'waiting' | 'paused' | 'done' | 'flagged';

function boardBucket(status: string): CensusBucket {
    switch ((status || '').trim()) {
        case '进行中': return 'running';
        // 排队中的任务归在还没跑起来的那一面；状态词本身仍是「排队中」。
        case '排队中': return 'waiting';
        case '待处理': return 'waiting';
        case '已暂停': return 'paused';
        case '已完成': return 'done';
        default: return 'flagged';
    }
}

/** 任务清单那一行落在哪一面。侧边栏的判定口径，一处都不改。 */
function catalogBucket(row: BubaoCensusRow): CensusBucket {
    const bucket = taskStatusBucketFor({
        active_workflow: row.active_workflow ?? undefined,
        has_output: row.has_output,
    });
    switch (bucket) {
        case 'running': return 'running';
        case 'pending': return 'waiting';
        case 'paused': return 'paused';
        case 'completed': return 'done';
        // 侧边栏的兜底格：失败、取消、阻塞，还有还没开始的那几件。设备
        // 那边叫它「异常」—— 它不声称每一件都失败了。
        default: return 'flagged';
    }
}

function emptyNames(): StewardCensusNames {
    return { running: [], waiting: [], paused: [], done: [], flagged: [] };
}

function pushName(names: string[], name: string): void {
    if (names.length >= BUBBAO_CENSUS_MAX_NAMES) return;
    names.push(name);
}

/** 普查读到的一行：这一件事落在哪一面、叫什么。 */
export type CensusEntry = { bucket: CensusBucket; title: string };

/**
 * 把任务清单和板面合成一行一行的事。
 *
 * 两份清单一起数：清单里现读的那几行，加上板面自己交待出去的行。同一件
 * 事在两边都有时按路径去重，只数一次；清单对某一行只有一个笼统的判断
 * （既没输出也没状态）时以板面为准 —— 板面知道自己交待出去的活还在跑。
 */
function censusEntries(
    tasks: readonly BubaoCensusRow[] | null | undefined,
    livePaths?: readonly string[] | null,
    boardRows?: readonly StewardTask[] | null,
): CensusEntry[] {
    const rows = visibleTaskRows([...(tasks || [])] as BubaoCensusRow[]);
    const live = new Set(
        (livePaths || [])
            .map((path) => normalizeProjectSessionPath(path))
            .filter(Boolean),
    );
    // path → 这一件事落在哪一面、叫什么。
    const counted = new Map<string, CensusEntry>();
    const order: string[] = [];
    for (const row of rows) {
        const path = normalizeProjectSessionPath(row.project_path || "");
        const key = path || `catalog:${counted.size}`;
        if (counted.has(key)) continue;
        const bucket: CensusBucket = live.has(path) ? 'running' : catalogBucket(row);
        counted.set(key, { bucket, title: listedTaskTitle(row) || String(row.name || "").trim() });
        order.push(key);
    }
    // 板面的行补上任务清单还不知道的那几件：布宝刚交待出去的活、排期
    // 还在等的那一行。
    for (const row of boardRows || []) {
        const path = normalizeProjectSessionPath(row.projectPath || "");
        const bucket = boardBucket(row.status);
        const title = String(row.name || "").trim();
        if (path && counted.has(path)) {
            // 任务清单对这一行只有一个笼统的判断（它既没输出也没状态），
            // 板面对自己交待出去的活知道得更准：以板面为准。
            const known = counted.get(path);
            if (known && known.bucket === 'flagged' && bucket !== 'flagged') {
                known.bucket = bucket;
            }
            continue;
        }
        const key = path || `board:${order.length}`;
        if (counted.has(key)) continue;
        counted.set(key, { bucket, title });
        order.push(key);
    }
    return order
        .map((key) => counted.get(key))
        .filter((entry): entry is CensusEntry => !!entry);
}

/**
 * 话题取哪一个：模型的还是宿主的？
 *
 * 模型读的是整句话，它读出的那一类更准。但模型也会读错：它读出的那一
 * 类认不出一件活，而宿主剥出来的那一类认得出 —— 那多半是模型读错了这
 * 一类，退回宿主那一类（宿主那一份是用户自己那句话里的词）。
 *
 * 两边都认不出一件活：留模型的（那是用户自己说的那一类），说「一件都
 * 没有对得上的」是实话。模型没读出话题时，留宿主的话题 —— 话题是收窄的
 * 方向，丢了就退回板面总数。
 *
 * 两边用同一把尺子比：**按字面**各认各的（认领口径跟计数同一套）。拿
 * 模型挑的那几件去比是不成的 —— 两边认的不是同一类，比出来的「宽了」
 * 是假象：模型多认出两件活被当成放宽，那两件就被扔了。
 *
 * 模型看得见板面，它挑出来的那几件是**证据**：它读出的那一类按字面一
 * 件都对不上（名字里没有「编程」的「开发一个贪吃蛇游戏」），但它确实
 * 从板面上挑出了活 —— 以模型为准。前提是它挑的那几件跟宿主按字面认
 * 到的那几件有交集：两类是同一类，模型说了算；没有交集就是模型读成了
 * 另一件事，留宿主那一类（用户自己那句话里的词更实在）。
 *
 * count 认领一遍这一类有几件（件数问句数板面，清单问句数清单）。
 */
export function bubaoPickTopic(
    modelTopic: string,
    hostTopic: string,
    /** 这一类认领到哪几件（认领口径跟计数同一套）。 */
    matched: (topic: string) => readonly string[],
    /** 模型看着板面挑出来的那几件。模型挑的是「这一类有哪些活」，
     * 比按字面认领准 ——「编程」认「开发一个贪吃蛇游戏，c++」。
     *
     * 给了就说明模型这一类有证据：它认不出的字面命中也算数。 */
    modelRows?: readonly string[],
): string {
    const model = (modelTopic || '').trim();
    const host = (hostTopic || '').trim();
    if (!model) return host;
    if (model === host) return model;
    // 空话题不是一类事：它认领不到任何一行。
    // （认领函数对空话题返回「全部」—— 那是计数那边的口径，用在这儿会
    // 让「模型读出的那一类一件都没有」被当成板面总数。）
    const modelHits = model ? new Set(matched(model)) : new Set<string>();
    const hostHits = host ? new Set(matched(host)) : new Set<string>();
    // 模型把范围放宽了（它认领的那几件里，有宿主的这一类之外的东西）：留宿
    // 主的那一类 —— 只许收窄，不许放宽。宿主那一类本身是碎片（剥剩的）就另
    // 说：碎片认不出活，模型的判读才作数。
    const widened = hostHits.size > 0
        && modelHits.size > hostHits.size
        && [...hostHits].every((hit) => modelHits.has(hit));
    if (widened && !stewardTopicIsFragment(host)) return host;
    if (modelHits.size > 0) return model;
    // 模型看着板面挑出了活：哪怕这一类按字面一件都对不上，它也有证据。
    const picked = (modelRows || [])
        .map((name) => (name || '').trim())
        .filter((name) => !!name);
    if (picked.length > 0) {
        // 宿主那一类一件都认不出：模型说了算。
        if (hostHits.size === 0) return model;
        // 两类不是一回事（模型读成了另一件事）：留用户自己说的那一类。
        if (!picked.some((name) => hostHits.has(name))) return host;
        return model;
    }
    if (hostHits.size > 0) return host;
    return model;
}

/**
 * 数哪几件：模型挑的那几件，还是宿主按字面认到的那几件？
 *
 * 模型只许**加**，不许减：它挑出来的那几件补进来，宿主按字面认到的那
 * 几件照旧算数 —— **同一类里，数字不许比模型不参与时更小**（模型漏看一
 * 件，板上明摆着的一件就不该少报；用户宁可多看一件自己认得的活，也不要
 * 布宝少报一件）。
 *
 * 「同一类」是这么认的：模型挑的那几件跟宿主按字面认到的那几件有交集 ——
 * 两类讲的是同一件事，宿主认出的那几件也属于这一类，模型不能把同一类的事
 * 说少了。没有交集就是模型读成了另一件事（那时候话题取舍已经留了宿主那一
 * 类，模型挑的不算数）。
 *
 * 模型把范围放宽的时候（话题取舍里留了宿主那一类），它挑的那几件不算
 * 数 —— 那几件不属于用户问的那一类。
 *
 * 模型挑的那几件排在前面：答复点名时先念模型认出来的那些。
 */
export function bubaoPickRows(
    /** 按字面认到的那几件（获胜话题的那一类）。 */
    literal: readonly string[],
    /** 宿主自己那一类按字面认到的那几件（用户自己那句话里的词）。 */
    hostLiteral: readonly string[],
    /** 模型看着板面挑出来的那几件。 */
    modelRows: readonly string[],
    /** 模型读出的那一类赢了话题取舍。 */
    modelWon: boolean,
): string[] {
    const out: string[] = [];
    const seen = new Set<string>();
    const push = (name: string) => {
        const trimmed = (name || '').trim();
        if (!trimmed || seen.has(trimmed)) return;
        seen.add(trimmed);
        out.push(trimmed);
    };
    if (modelWon) {
        for (const name of modelRows || []) push(name);
        // 两类是同一类：宿主按字面认到的那几件也属于这一类，照旧算数。
        const host = new Set(
            (hostLiteral || []).map((name) => (name || '').trim()).filter((name) => !!name),
        );
        const sameClass = (modelRows || []).some((name) => host.has((name || '').trim()));
        if (sameClass) {
            for (const name of hostLiteral || []) push(name);
        }
    }
    for (const name of literal || []) push(name);
    return out;
}

/**
 * 话题取哪一个：模型的还是宿主的？
 *
 * 模型读的是整句话，它读出的那一类更准。但模型也会读错：它读出的那一
 * 类认不出一件活，而宿主剥出来的那一类认得出 —— 那多半是模型读错了这
 * 一类，退回宿主的那一类（宿主那一份是用户自己那句话里的词）。
 *
 * 两边都认不出一件活：留模型的（那是用户自己说的那一类），说「一件都
 * 没有对得上的」是实话。模型没读出话题时，留宿主的话题 —— 话题是收窄的
 * 方向，丢了就退回板面总数。
 */
export function bubaoCensusTopic(
    entries: readonly CensusEntry[],
    modelTopic: string,
    hostTopic: string,
    /** 模型看着板面挑出来的那几件（它有证据的那一批）。 */
    modelRows?: readonly string[],
): string {
    return bubaoPickTopic(
        modelTopic,
        hostTopic,
        (topic) => bubaoCensusMatches(entries, topic),
        modelRows,
    );
}

/** 这一类认领到哪几件（认领口径跟计数同一套）。 */
export function bubaoCensusMatches(entries: readonly CensusEntry[], topic: string): string[] {
    if (!topic) return entries.map((entry) => entry.title);
    return entries
        .filter((entry) => stewardCensusRowHit(topic, entry.title))
        .map((entry) => entry.title);
}

/**
 * 清单问句的话题取舍：同一把尺子，认领的是清单里的哪几行。 */
export function bubaoListTopic(
    records: readonly BubaoTaskRecord[],
    modelTopic: string,
    hostTopic: string,
    /** 模型看着板面挑出来的那几件（它有证据的那一批）。 */
    modelRows?: readonly string[],
): string {
    return bubaoPickTopic(
        modelTopic,
        hostTopic,
        (topic) => bubaoListMatches(records, topic).map((record) => record.name),
        modelRows,
    );
}

/**
 * 数一遍行：每一面几个，名字是哪几个。
 *
 * 带话题的数法：只数跟那一类对得上的（「有几个开发任务？」问的是开发那一
 * 类，不是板面整体）。认领的口径跟清单问句同一套（stewardListHit：话题的
 * 头一个两字组）。
 */
export function bubaoCensusCount(
    entries: readonly CensusEntry[],
    topic?: string,
    /** 认领到的那几件（模型看着板面挑的）。给了就按它数，不再按话题的字面认。 */
    picked?: readonly string[],
): StewardTaskCensus {
    // 行集里的名字按去空白的写法比：模型回抄的名字、宿主认出的名字都走
    // 这一把尺子，行名逐字对得上（行名在源头已经收口过，这里再收一次是
    // 为了不让一个空格把一行悄悄漏掉）。
    const wantedRows = new Set(
        (picked || []).map((name) => (name || '').trim()).filter((name) => !!name),
    );
    const scoped = picked && picked.length
        ? entries.filter((entry) => wantedRows.has(entry.title.trim()))
        : topic
            ? entries.filter((entry) => stewardCensusRowHit(topic, entry.title))
            : entries;
    const names = emptyNames();
    // 这一类的事的名字：答复里要点名（「有几个天气相关的任务」答的是哪几件）。
    const titles: string[] = [];
    let running = 0;
    let waiting = 0;
    let paused = 0;
    let done = 0;
    let flagged = 0;
    for (const entry of scoped) {
        if (titles.length < BUBBAO_CENSUS_MAX_NAMES) titles.push(entry.title);
        switch (entry.bucket) {
            case 'running':
                running += 1;
                pushName(names.running, entry.title);
                break;
            case 'waiting':
                waiting += 1;
                pushName(names.waiting, entry.title);
                break;
            case 'paused':
                paused += 1;
                pushName(names.paused, entry.title);
                break;
            case 'done':
                done += 1;
                pushName(names.done, entry.title);
                break;
            default:
                flagged += 1;
                pushName(names.flagged, entry.title);
                break;
        }
    }
    return { running, waiting, paused, done, flagged, total: scoped.length, names, titles };
}

/**
 * 数板面。
 *
 * livePaths 是前端那份「真的在跑」的路径清单：一条任务的持久状态可能还
 * 写着上一次尝试的结果，在跑的那一条要按活的算。
 */
export function bubaoTaskCensus(
    tasks: readonly BubaoCensusRow[] | null | undefined,
    livePaths?: readonly string[] | null,
    boardRows: readonly StewardTask[] | null = getStewardTasks(),
    /** 只数跟这一类对得上的（「有几个开发任务？」）。空 = 全部。 */
    topic?: string,
): StewardTaskCensus {
    return bubaoCensusCount(censusEntries(tasks, livePaths, boardRows), topic);
}

/** 现读一次任务清单，数出板面。
 *
 * 读不到就抛出去：布宝宁可说读不到，也不报一个假数。 */
export async function bubaoTaskCensusFromBackend(
    livePaths?: readonly string[] | null,
    snapshot?: readonly BubaoCensusRow[] | null,
    /** 只数跟这一类对得上的（「有几个开发任务？」）。空 = 全部。 */
    topic?: string,
): Promise<StewardTaskCensus> {
    const entries = await bubaoTaskEntriesFromBackend(livePaths, snapshot);
    return bubaoCensusCount(entries, topic);
}

/**
 * 现读一次任务清单，摊成一行一行的事。
 *
 * 读一次、数一次：守卫和答案出自同一份快照，两个数不可能打架。模型判
 * 读意图时也要用这份行 —— 换个话题再数一遍，数的是同一份快照。
 */
export async function bubaoTaskEntriesFromBackend(
    livePaths?: readonly string[] | null,
    snapshot?: readonly BubaoCensusRow[] | null,
): Promise<CensusEntry[]> {
    const listed = await ListTasks(BUBBAO_CENSUS_TASK_LIMIT);
    const entries = censusEntries(
        (listed || []) as unknown as BubaoCensusRow[],
        livePaths,
        getStewardTasks(),
    );
    const all = bubaoCensusCount(entries);
    // 后端这一份是空的，前端那份快照却有任务：这一次读没有读全（存储
    // 还在起，或者读失败了）。宁可说读不到，也不报一个假 0 —— 用户撞过
    // 的正是那一堵墙：明明有活在跑，答复却说 0。
    // 快照里被侧边栏藏起来的行不算数：那份清单本来就看不见它们。
    if (all.total === 0) {
        const visible = visibleTaskRows([...(snapshot || [])] as BubaoCensusRow[]).length;
        if (visible > 0) {
            throw new Error('task list read came back empty while the snapshot still holds tasks');
        }
    }
    return entries;
}

/** 任务记录里的一件事：名字、状态、目录、最后一次动静。
 *
 * 这是布宝手上「完整的任务记录」：清单里的每一件事，不是只有布宝自己交待
 * 出去的那几件。用户要问「我有哪些任务」，答的就是这份记录。 */
export interface BubaoTaskRecord {
    name: string;
    /** 板面的状态词（进行中/待处理/…）。 */
    status: string;
    projectPath: string;
    /** 最后一次动静，epoch 毫秒；读不到就是 0。 */
    recency: number;
    /** 这件活实际跑在哪个目录 —— 它所属的项目就是那个目录的名字。 */
    workingDir: string;
    /** 清单这一行的标签：认得出远端任务（删法不一样）。 */
    tags: string[];
}

/** A task row without a name still points at a directory: name it after
 * that directory, not with an empty row. */
function pathTailName(path: string): string {
    const trimmed = (path || '').trim().replace(/[\\/]+$/, '');
    if (!trimmed) return '';
    const slash = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
    return slash >= 0 ? trimmed.slice(slash + 1) : trimmed;
}

/**
 * 任务记录里的状态词。
 *
 * 口径跟侧边栏的任务列表同一套（taskStatusBucketFor）：布宝报一个状态、
 * 界面显示另一个状态，用户会先信界面那一个。只有布宝自己的板面词汇
 * （进行中/待处理/已暂停/已完成/已取消/需要处理）在这里落地。 */
export function bubaoCatalogStatus(
    item: {
        project_path?: string;
        status?: string;
        has_output?: boolean;
        active_workflow?: { status?: string; phase?: string; pending_review?: boolean } | null;
    },
    livePaths: readonly string[] = [],
): string {
    const path = normalizeProjectSessionPath(item.project_path || '');
    if (path && livePaths.some((live) => normalizeProjectSessionPath(live) === path)) return '进行中';
    if (catalogTaskLooksCancelled(item)) return '已取消';
    if (catalogTaskLooksFailed(item)) return '需要处理';
    if (catalogTaskLooksFinished(item)) return '已完成';
    switch (taskStatusBucketFor({
        active_workflow: item.active_workflow ?? undefined,
        has_output: item.has_output,
    })) {
        case 'running': return '进行中';
        case 'paused': return '已暂停';
        case 'pending': return '待处理';
        case 'completed': return '已完成';
        // 还没开始的那几件也在这儿：它们在等，不是在跑。
        default: return '待处理';
    }
}

/**
 * 任务记录：清单里的每一件事，最近动过的排在前面。
 *
 * 隐藏掉的任务不算数 —— 侧边栏看不见它们，板面也不该假装看得见。 */
export function bubaoTaskRecords(
    tasks: readonly BubaoCensusRow[] | null | undefined,
    livePaths?: readonly string[] | null,
): BubaoTaskRecord[] {
    const rows = visibleTaskRows([...(tasks || [])] as BubaoCensusRow[]);
    const records = rows
        .map((row) => {
            // The path stays raw: it is the task's own directory, and the
            // task list opens tasks by that exact path. Normalizing it here
            // (backslashes become slashes) would hand the opener a path the
            // task list never knew. Normalized copies are for comparing.
            const projectPath = String(row.project_path || '').trim();
            return {
                name: listedTaskTitle(row) || String(row.name || '').trim() || pathTailName(projectPath),
                status: bubaoCatalogStatus(row, livePaths || []),
                projectPath,
                recency: Date.parse(row.last_activity || '') || 0,
                workingDir: String(row.working_dir || '').trim(),
                tags: Array.isArray(row.tags) ? row.tags.map((tag) => String(tag || '')) : [],
            };
        })
        .filter((record) => record.name || record.projectPath);
    records.sort((a, b) => b.recency - a.recency);
    // 同一个目录就是同一件事：清单里偶尔有两行指着同一个任务目录，
    // 板面只列一行（最近动过的那一行），免得两行抢同一个动作。
    // 路径的比较键和删除范围那套是同一个（normalizeTaskPathKey）：两边
    // 认的不是同一个目录，就会既漏翻又翻错。
    const seen = new Set<string>();
    return records.filter((record) => {
        const key = normalizeTaskPathKey(record.projectPath);
        if (!key) return true;
        if (seen.has(key)) return false;
        seen.add(key);
        return true;
    });
}

/**
 * 现读一次任务清单，拿到完整记录。
 *
 * 读不到就抛出去：布宝宁可说读不到，也不报一份假清单。 */
export async function bubaoTaskRecordsFromBackend(
    livePaths?: readonly string[] | null,
    snapshot?: readonly BubaoCensusRow[] | null,
): Promise<BubaoTaskRecord[]> {
    const listed = await ListTasks(BUBBAO_CENSUS_TASK_LIMIT);
    const records = bubaoTaskRecords(listed as unknown as BubaoCensusRow[], livePaths);
    if (records.length === 0) {
        const visible = visibleTaskRows([...(snapshot || [])] as BubaoCensusRow[]).length;
        if (visible > 0) {
            throw new Error('task list read came back empty while the snapshot still holds tasks');
        }
    }
    return records;
}

/**
 * 清单问句认领哪几件：话题对得上的那些。
 *
 * 没有话题（「有哪些任务？」）就是全部 —— 问句没指名一类事。 */
export function bubaoListMatches(
    records: readonly BubaoTaskRecord[],
    topic: string,
    /** 认领到的那几件（模型看着板面挑的）。给了就按它数，不再按话题的字面认。 */
    names?: readonly string[],
): BubaoTaskRecord[] {
    if (names && names.length) {
        const wanted = new Set(names.map((name) => (name || '').trim()).filter((name) => !!name));
        return records.filter((record) => wanted.has((record.name || '').trim()));
    }
    const trimmed = (topic || '').trim();
    if (!trimmed) return [...records];
    return records.filter((record) => stewardListHit(trimmed, record.name));
}

/**
 * 把任务记录按状态面数一遍，供带状态面的清单问句回答
 * （例如「有没有出异常的任务？」「有哪些任务在运行？」）。
 */
export function bubaoRecordsCensus(records: readonly BubaoTaskRecord[]): StewardTaskCensus {
    const entries: CensusEntry[] = records.map((record) => ({
        bucket: boardBucket(record.status),
        title: record.name,
    }));
    return bubaoCensusCount(entries);
}
