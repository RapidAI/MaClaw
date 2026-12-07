// 布宝的定时任务：这台电脑调度器（scheduled_tasks.db）里的本地排期，
// 板面右侧「定时任务」段的数据源。它是调度器的只读视图 —— 增删改发生在
// 工作台、设置面板和段内按钮上，行数据只在 ListScheduledTasks 的快照里
// 更新。
//
// 事件口径：Manager.Add 不广播 scheduled-tasks-changed（Delete/Pause/
// Resume 广播），所以创建之后必须显式 refresh 一次；其余变化靠事件刷新。
// 订阅方退订要用 EventsOn 返回的定向退订函数 —— EventsOff(事件名) 会把
// App 角标等别的订阅者一起摘掉。

import { DeleteScheduledTask, ListScheduledTasks, PauseScheduledTask, ResumeScheduledTask } from "../../../wailsjs/go/main/App";
import { localizeText } from "../../i18n";
import { stewardIntervalText } from "./bubaoSteward";

/** One local scheduler row as the board's schedule section shows it. */
export interface BubaoScheduleRow {
    id: string;
    name: string;
    action: string;
    hour: number;
    minute: number;
    dayOfWeek: number;
    dayOfMonth: number;
    intervalMinutes: number;
    startDate: string;
    endDate: string;
    taskType: string;
    /** active | paused（expired rows never reach the list） */
    status: string;
    nextRunAt: string | null;
    lastRunAt: string | null;
    runCount: number;
}

type Listener = () => void;

/** The wire shape ListScheduledTasks returns (snake_case, omitempty). */
interface WireScheduledTask {
    id?: string;
    name?: string;
    action?: string;
    hour?: number;
    minute?: number;
    day_of_week?: number;
    day_of_month?: number;
    interval_minutes?: number;
    start_date?: string;
    end_date?: string;
    task_type?: string;
    status?: string;
    next_run_at?: string | null;
    last_run_at?: string | null;
    run_count?: number;
}

let rows: BubaoScheduleRow[] = [];
let refreshSeq = 0;
const listeners = new Set<Listener>();

function normalizeRow(raw: WireScheduledTask): BubaoScheduleRow {
    const number = (value: unknown): number => (typeof value === "number" && Number.isFinite(value) ? value : 0);
    return {
        id: String(raw.id || "").trim(),
        name: String(raw.name || "").trim(),
        action: String(raw.action || "").trim(),
        hour: number(raw.hour),
        minute: number(raw.minute),
        dayOfWeek: number(raw.day_of_week),
        dayOfMonth: number(raw.day_of_month),
        intervalMinutes: number(raw.interval_minutes),
        startDate: String(raw.start_date || ""),
        endDate: String(raw.end_date || ""),
        taskType: String(raw.task_type || ""),
        status: String(raw.status || "active"),
        nextRunAt: typeof raw.next_run_at === "string" && raw.next_run_at ? raw.next_run_at : null,
        lastRunAt: typeof raw.last_run_at === "string" && raw.last_run_at ? raw.last_run_at : null,
        runCount: number(raw.run_count),
    };
}

export function getBubaoSchedules(): BubaoScheduleRow[] {
    return rows;
}

export function subscribeBubaoSchedules(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

export async function refreshBubaoSchedules(): Promise<void> {
    const seq = ++refreshSeq;
    let next: BubaoScheduleRow[] = rows;
    try {
        const list = await ListScheduledTasks();
        // A newer refresh owns the store; a stale answer never lands.
        if (seq !== refreshSeq) return;
        next = (Array.isArray(list) ? (list as unknown as WireScheduledTask[]) : [])
            .filter((task) => {
                if (!task || task.status === "expired") return false;
                // The desktop-bot patrol row is the bot workspace's business.
                if (String(task.name || "").startsWith("watch-job:")) return false;
                return true;
            })
            .map(normalizeRow);
    } catch {
        // The read failed; the previous snapshot stays. Blank-listing a
        // working schedule because of one failed call would be a lie.
    }
    rows = next;
    for (const listener of [...listeners]) listener();
}

// Every action refreshes on its own: mutations may or may not broadcast
// scheduled-tasks-changed, and the row must not wait for the next event.

export async function pauseBubaoSchedule(id: string): Promise<void> {
    await PauseScheduledTask(id);
    await refreshBubaoSchedules();
}

export async function resumeBubaoSchedule(id: string): Promise<void> {
    await ResumeScheduledTask(id);
    await refreshBubaoSchedules();
}

export async function deleteBubaoSchedule(id: string): Promise<void> {
    await DeleteScheduledTask(id);
    await refreshBubaoSchedules();
}

/** The board status word this schedule reads as: active waits to fire,
 * paused sits held. The board's own tone/label tables know both words. */
export function bubaoScheduleStatus(row: BubaoScheduleRow): string {
    return row.status === "paused" ? "已暂停" : "待处理";
}

const WEEKDAYS: Record<string, readonly string[]> = {
    en: ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"],
    hans: ["周日", "周一", "周二", "周三", "周四", "周五", "周六"],
    hant: ["週日", "週一", "週二", "週三", "週四", "週五", "週六"],
};

function weekdayName(day: number, lang?: string): string {
    const table = /hant/i.test(lang || "") ? WEEKDAYS.hant : /zh/i.test(lang || "") ? WEEKDAYS.hans : WEEKDAYS.en;
    return table[day] || "";
}

/** 间隔行的星期/几号限定（Go FormatSchedule 的 day 段）。间隔 cadence 已经
 * 说了「每」，这里的星期名不再加「每」。 */
function bubaoScheduleDayText(row: BubaoScheduleRow, lang?: string): string {
    const parts: string[] = [];
    if (row.dayOfMonth > 0) {
        parts.push(localizeText(lang, `day ${row.dayOfMonth}`, `每月${row.dayOfMonth}号`, `每月${row.dayOfMonth}號`));
    }
    if (row.dayOfWeek >= 0 && row.dayOfWeek <= 6) {
        const name = weekdayName(row.dayOfWeek, lang);
        if (name) parts.push(name);
    }
    return parts.join(" ");
}

/** What the schedule repeats as: 每10分钟 / 每天 08:30 / 每周一 08:30. The
 * same shapes the schedule panel and the Go FormatSchedule print. */
export function bubaoScheduleWhen(row: BubaoScheduleRow, lang?: string): string {
    const time = `${String(row.hour).padStart(2, "0")}:${String(row.minute).padStart(2, "0")}`;
    if (row.intervalMinutes > 0) {
        const base = stewardIntervalText(row.intervalMinutes, lang);
        // An anchor that lands on the interval grid is the same instants as
        // the bare cadence; naming it adds nothing (matches the Go rule).
        const onGrid = row.intervalMinutes % 1440 === 0 || (row.hour * 60 + row.minute) % row.intervalMinutes === 0;
        let text = base;
        if (!onGrid) {
            text = localizeText(
                lang,
                `${base} (from ${time})`,
                `${base}（从 ${time} 起）`,
                `${base}（從 ${time} 起）`,
            );
        }
        // Go 的 FormatSchedule 把星期/几号附在 cadence 之后；间隔 cadence 已经
        // 说了「每」，这里的星期名不再加「每」。day 本身已按语言渲染，直接拼接。
        const day = bubaoScheduleDayText(row, lang);
        if (day) text = `${text} ${day}`;
        return text;
    }
    const oneTime = !!row.startDate && !!row.endDate && row.startDate === row.endDate;
    if (oneTime) {
        return localizeText(
            lang,
            `${row.startDate} ${time} (once)`,
            `${row.startDate} ${time}（仅一次）`,
            `${row.startDate} ${time}（僅一次）`,
        );
    }
    if (row.dayOfMonth > 0) {
        return localizeText(
            lang,
            `day ${row.dayOfMonth} at ${time}`,
            `每月${row.dayOfMonth}号 ${time}`,
            `每月${row.dayOfMonth}號 ${time}`,
        );
    }
    if (row.dayOfWeek >= 0 && row.dayOfWeek <= 6) {
        const name = weekdayName(row.dayOfWeek, lang);
        if (name) return localizeText(lang, `${name} at ${time}`, `每${name} ${time}`, `每${name} ${time}`);
    }
    return localizeText(lang, `daily at ${time}`, `每天 ${time}`, `每天 ${time}`);
}

/** 下次 MM-DD HH:MM in local time, empty when the row has no next run
 * (a paused row keeps NextRunAt nil on the scheduler side). */
export function bubaoScheduleNext(row: BubaoScheduleRow, lang?: string): string {
    if (!row.nextRunAt) return "";
    const when = new Date(row.nextRunAt);
    if (!Number.isFinite(when.getTime())) return "";
    const pad = (value: number) => String(value).padStart(2, "0");
    const text = `${pad(when.getMonth() + 1)}-${pad(when.getDate())} ${pad(when.getHours())}:${pad(when.getMinutes())}`;
    return localizeText(lang, `next ${text}`, `下次 ${text}`, `下次 ${text}`);
}

export function resetBubaoSchedulesForTests(): void {
    refreshSeq += 1;
    rows = [];
}
