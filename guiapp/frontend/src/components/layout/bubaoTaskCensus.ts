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
import {
    getStewardTasks,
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
};

/** 板面自己的一行落在哪一面。板面的词就是布宝嘴里的词。 */
type CensusBucket = 'running' | 'waiting' | 'paused' | 'done' | 'flagged';

function boardBucket(status: string): CensusBucket {
    switch ((status || '').trim()) {
        case '进行中': return 'running';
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

/** 数板面。
 *
 * livePaths 是前端那份「真的在跑」的路径清单：一条任务的持久状态可能还
 * 写着上一次尝试的结果，在跑的那一条要按活的算。 */
export function bubaoTaskCensus(
    tasks: readonly BubaoCensusRow[] | null | undefined,
    livePaths?: readonly string[] | null,
    boardRows: readonly StewardTask[] | null = getStewardTasks(),
): StewardTaskCensus {
    const rows = visibleTaskRows([...(tasks || [])] as BubaoCensusRow[]);
    const live = new Set(
        (livePaths || [])
            .map((path) => normalizeProjectSessionPath(path))
            .filter(Boolean),
    );
    // path → 这一件事落在哪一面、叫什么。
    const counted = new Map<string, { bucket: CensusBucket; title: string }>();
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
    const names = emptyNames();
    let running = 0;
    let waiting = 0;
    let paused = 0;
    let done = 0;
    let flagged = 0;
    for (const key of order) {
        const entry = counted.get(key);
        if (!entry) continue;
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
    return { running, waiting, paused, done, flagged, total: order.length, names };
}

/** 现读一次任务清单，数出板面。
 *
 * 读不到就抛出去：布宝宁可说读不到，也不报一个假数。 */
export async function bubaoTaskCensusFromBackend(
    livePaths?: readonly string[] | null,
    snapshot?: readonly BubaoCensusRow[] | null,
): Promise<StewardTaskCensus> {
    const listed = await ListTasks(BUBBAO_CENSUS_TASK_LIMIT);
    const census = bubaoTaskCensus((listed || []) as unknown as BubaoCensusRow[], livePaths);
    // 后端这一份是空的，前端那份快照却有任务：这一次读没有读全（存储
    // 还在起，或者读失败了）。宁可说读不到，也不报一个假 0 —— 用户撞过
    // 的正是那一堵墙：明明有活在跑，答复却说 0。
    // 快照里被侧边栏藏起来的行不算数：那份清单本来就看不见它们。
    if (census.total === 0) {
        const visible = visibleTaskRows([...(snapshot || [])] as BubaoCensusRow[]).length;
        if (visible > 0) {
            throw new Error('task list read came back empty while the snapshot still holds tasks');
        }
    }
    return census;
}
