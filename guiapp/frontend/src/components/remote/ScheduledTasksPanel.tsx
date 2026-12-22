import { useState, useEffect, useCallback, useRef, type CSSProperties } from "react";
import {
    ListScheduledTasks,
    ListScheduledTaskRunStates,
    ListRunWindowTasks,
    CreateScheduledTask,
    UpdateScheduledTask,
    UpdateRunWindowTaskTimes,
    DeleteScheduledTask,
    DeleteRunWindowTask,
    PauseScheduledTask,
    ResumeScheduledTask,
    TriggerScheduledTask,
    ListLansengerGroups,
} from "../../../wailsjs/go/main/App";
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import { colors, radius, remoteActionButtonStyle, remoteDangerActionButtonStyle, remotePrimaryActionButtonStyle } from "./styles";
import { useSafeBackdropDismiss } from "../../hooks/useSafeBackdropDismiss";
import { formatRunWindowInstant, runWindowStatusLabel, toDatetimeLocalValue, type RunWindowTaskRecord } from "../ai/task-config/runWindow";
import { AssistantInputIcon, type AssistantInputIconName } from "../ai/aiAssistantPanelTheme";
import { intlLocale, localizeText, normalizeLang } from "../../i18n";
import { chromeText } from "../../i18n/chromeText";
import { tailText } from "../../i18n/mnTail";

interface DeliveryTarget {
    kind: "group" | "user";
    group_id?: string;
    group_name?: string;
    user_id?: string;
    mention_user_ids?: string[];
    mention_all?: boolean;
}

interface TaskDelivery {
    enabled: boolean;
    channel?: string;
    targets?: DeliveryTarget[];
    on?: string;
    prefix?: string;
    fail_on_error?: boolean;
}

type DeliveryChannel = "lansenger" | "weixin" | "telegram" | "qq";

interface ScheduledTask {
    id: string;
    name: string;
    action: string;
    hour: number;
    minute: number;
    day_of_week: number;
    day_of_month: number;
    interval_minutes: number;
    start_date: string;
    end_date: string;
    task_type: string;
    delivery?: TaskDelivery | null;
    status: string;
    created_at: string;
    last_run_at: string | null;
    next_run_at: string | null;
    run_count: number;
    last_result: string;
    last_error: string;
}

interface LansengerGroupRow {
    group_id: string;
    name: string;
}

function deliverySummary(d?: TaskDelivery | null): string {
    if (!d?.enabled || !d.targets?.length) return "";
    const ch = d.channel || "lansenger";
    const parts = d.targets.map((t) => {
        if (t.kind === "group") {
            const label = t.group_name || t.group_id || "?";
            const at = t.mention_all ? " @all" : (t.mention_user_ids?.length ? ` @${t.mention_user_ids.length}` : "");
            return `群:${label}${at}`;
        }
        const uid = t.user_id || "?";
        return uid === "self" || uid === "owner" || uid === "me" ? "私聊:自己" : `私聊:${uid}`;
    });
    const strict = d.fail_on_error ? " · 严格" : "";
    return `${ch} → ${parts.join(", ")}${strict}`;
}

/** Last-run push outcome for list badges (none | pending | ok | warn | fail). */
function deliveryRunStatus(task: ScheduledTask): "none" | "pending" | "ok" | "warn" | "fail" {
    if (!task.delivery?.enabled || !task.delivery.targets?.length) return "none";
    const result = String(task.last_result || "");
    if (result.includes("[投递警告]")) return "warn";
    const err = String(task.last_error || "");
    if (err && /delivery|投递|push fail|agent ok/i.test(err)) return "fail";
    // Agent may have failed for non-delivery reasons; push config is still considered healthy after any run.
    if (task.run_count > 0) return "ok";
    return "pending";
}

function deliveryStatusLabel(st: ReturnType<typeof deliveryRunStatus>, lang: string): string {
    switch (st) {
        case "ok": return tailText(lang, "Push OK", "投递正常");
        case "warn": return tailText(lang, "Push warn", "投递警告");
        case "fail": return tailText(lang, "Push fail", "投递失败");
        case "pending": return tailText(lang, "Push pending", "待投递");
        default: return "";
    }
}

function deliveryStatusColor(st: ReturnType<typeof deliveryRunStatus>): string {
    switch (st) {
        case "ok": return "var(--theme-success, #2a9d5c)";
        case "warn": return "var(--theme-warning, #c9a227)";
        case "fail": return colors.danger;
        case "pending": return colors.textMuted;
        default: return colors.border;
    }
}

function buildDeliveryForm(
    enabled: boolean,
    channel: DeliveryChannel,
    kind: "group" | "user",
    groupId: string,
    groupName: string,
    userId: string,
    mentionIds: string,
    mentionAll: boolean,
    failOnError: boolean,
): TaskDelivery | null {
    if (!enabled) return null;
    const ch = channel || "lansenger";
    if (ch === "weixin") {
        return {
            enabled: true,
            channel: "weixin",
            on: "success",
            fail_on_error: failOnError || undefined,
            targets: [{ kind: "user", user_id: "self" }],
        };
    }
    if (ch === "telegram" || ch === "qq") {
        const uid = (userId.trim() || "self");
        return {
            enabled: true,
            channel: ch,
            on: "success",
            fail_on_error: failOnError || undefined,
            targets: [{ kind: "user", user_id: uid }],
        };
    }
    const mentions = mentionIds.split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean);
    if (kind === "group") {
        if (!groupId.trim()) return null;
        return {
            enabled: true,
            channel: "lansenger",
            on: "success",
            fail_on_error: failOnError || undefined,
            targets: [{
                kind: "group",
                group_id: groupId.trim(),
                group_name: groupName.trim() || undefined,
                mention_user_ids: mentionAll ? undefined : (mentions.length ? mentions : undefined),
                mention_all: mentionAll || undefined,
            }],
        };
    }
    if (!userId.trim()) return null;
    return {
        enabled: true,
        channel: "lansenger",
        on: "success",
        fail_on_error: failOnError || undefined,
        targets: [{ kind: "user", user_id: userId.trim() }],
    };
}

const WEEKDAYS = {
    'zh-Hans': ["周日", "周一", "周二", "周三", "周四", "周五", "周六"],
    'zh-Hant': ["週日", "週一", "週二", "週三", "週四", "週五", "週六"],
    'en': ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"],
    'mn': ["Ня", "Да", "Мя", "Лх", "Пү", "Ба", "Бя"],
} as const;

const inputStyle: React.CSSProperties = {
    width: "100%", padding: "7px 10px", fontSize: "0.8rem",
    border: `1px solid ${colors.border}`, borderRadius: radius.md,
    background: colors.surface, color: colors.text, boxSizing: "border-box",
};
const labelStyle: React.CSSProperties = {
    fontSize: "0.76rem", color: colors.textSecondary, marginBottom: 4, display: "block",
};

type Props = { lang: string; refreshKey?: number };
type WailsNoDragStyle = React.CSSProperties & {
    WebkitAppRegion?: "no-drag";
    "--wails-draggable"?: "no-drag";
};

// Shared chrome for the fixed feature dialogs in this panel. One backdrop +
// one panel style instead of a copy per dialog; zIndex comes from the
// --z-overlay rung of the ladder in 00-tokens.css.
const remoteDialogBackdropStyle = {
    position: "fixed", inset: 0, background: colors.overlay, display: "flex", alignItems: "center", justifyContent: "center", zIndex: "var(--z-overlay)", WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag",
} as WailsNoDragStyle;

function remoteDialogPanelStyle(minWidth: number): WailsNoDragStyle {
    return {
        background: colors.surface, borderRadius: radius.lg, padding: "20px 24px", minWidth, boxShadow: "0 8px 30px rgba(0,0,0,0.12)", textAlign: "left", WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag",
    };
}

function getWeekdays(lang: string): readonly string[] {
    const key = normalizeLang(lang);
    if (key === 'zh-Hans' || key === 'zh-Hant' || key === 'mn') return WEEKDAYS[key];
    return WEEKDAYS.en;
}

function getDateTimeLocale(lang: string): string {
    return intlLocale(lang);
}

const SCHEDULED_DATE_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

function fmtDate(s: string | null, lang: string): string {
    if (!s) return "-";
    try {
        const parsed = new Date(s);
        if (!Number.isFinite(parsed.getTime())) return s;
        const locale = getDateTimeLocale(lang);
        let formatter = SCHEDULED_DATE_FORMATTERS.get(locale);
        if (!formatter) {
            formatter = new Intl.DateTimeFormat(locale, {
                year: "numeric",
                month: "numeric",
                day: "numeric",
                hour: "numeric",
                minute: "2-digit",
                second: "2-digit",
            });
            SCHEDULED_DATE_FORMATTERS.set(locale, formatter);
        }
        return formatter.format(parsed);
    } catch {
        return s;
    }
}

function formatInterval(minutes: number, lang: string): string {
    if (minutes <= 0) return "";
    if (minutes >= 1440) {
        const days = minutes / 1440;
        if (Number.isInteger(days)) {
            const en = days === 1 ? "{n} day" : "{n} days";
            return chromeText(lang, en, "{n}天").replace("{n}", String(days));
        }
        return chromeText(lang, "{n} days", "{n}天").replace("{n}", days.toFixed(1));
    }
    if (minutes >= 60) {
        const hours = minutes / 60;
        if (Number.isInteger(hours)) {
            const en = hours === 1 ? "{n} hour" : "{n} hours";
            return chromeText(lang, en, "{n}小时").replace("{n}", String(hours));
        }
        return chromeText(lang, "{n} hours", "{n}小时").replace("{n}", hours.toFixed(1));
    }
    return chromeText(lang, "{n} min", "{n}分钟").replace("{n}", String(minutes));
}

// A sub-day interval hides an anchor that hits the same instants as midnight.
// Hour 9 with a 60-minute interval is still every hour. A whole number of
// days keeps the clock, because every run is that time of day.
function intervalAnchorVisible(hour: number, minute: number, intervalMinutes: number): boolean {
    if (intervalMinutes <= 0) return false;
    if (intervalMinutes % 1440 === 0) return true;
    const minutes = hour * 60 + minute;
    if (minutes < 0) return true;
    return minutes % intervalMinutes !== 0;
}

function intervalScheduleText(intervalMinutes: number, hour: number, minute: number, lang: string): string {
    const interval = formatInterval(intervalMinutes, lang);
    if (!intervalAnchorVisible(hour, minute, intervalMinutes)) {
        return chromeText(lang, "Every {interval}", "每{interval}").replace("{interval}", interval);
    }
    const time = `${String(hour).padStart(2, "0")}:${String(minute).padStart(2, "0")}`;
    if (intervalMinutes % 1440 === 0) {
        return chromeText(lang, "Every {interval} at {time}", "每{interval} {time}").replace("{interval}", interval).replace("{time}", time);
    }
    return chromeText(lang, "Every {interval} (from {time})", "每{interval}（从 {time} 起）").replace("{interval}", interval).replace("{time}", time);
}

function scheduleDayText(t: ScheduledTask, lang: string): string {
    const parts: string[] = [];
    if (t.day_of_month > 0) {
        parts.push(chromeText(lang, "day {n}", "每月{n}号").replace("{n}", String(t.day_of_month)));
    }
    if (t.day_of_week >= 0 && t.day_of_week <= 6) {
        parts.push(getWeekdays(lang)[t.day_of_week]);
    }
    return parts.join(" ");
}

function scheduleDesc(t: ScheduledTask, lang: string): string {
    const weekdays = getWeekdays(lang);
    const time = `${String(t.hour).padStart(2, "0")}:${String(t.minute).padStart(2, "0")}`;

    // One-time task: start_date == end_date (both non-empty)
    const isOneTime = t.start_date && t.end_date && t.start_date === t.end_date;

    // Interval mode: repeat every N minutes
    if (t.interval_minutes > 0) {
        let desc = intervalScheduleText(t.interval_minutes, t.hour, t.minute, lang);
        const day = scheduleDayText(t, lang);
        if (day) desc += ` ${day}`;
        if (t.start_date || t.end_date) {
            desc += ` (${t.start_date || "..."} ~ ${t.end_date || "..."})`;
        }
        return desc;
    }

    let desc = "";
    if (isOneTime) {
        desc = chromeText(lang, "{date} {time} (once)", "{date} {time}（仅一次）", "{date} {time}（僅一次）").replace("{date}", t.start_date).replace("{time}", time);
    } else if (t.day_of_month > 0) {
        desc = chromeText(lang, "{day}th of month at {time}", "每月{day}号 {time}").replace("{day}", String(t.day_of_month)).replace("{time}", time);
    } else if (t.day_of_week >= 0 && t.day_of_week <= 6) {
        desc = chromeText(lang, "Every {weekday} at {time}", "每{weekday} {time}").replace("{weekday}", weekdays[t.day_of_week]).replace("{time}", time);
    } else {
        desc = chromeText(lang, "Daily at {time}", "每天 {time}").replace("{time}", time);
    }
    if (!isOneTime && (t.start_date || t.end_date)) {
        desc += ` (${t.start_date || "..."} ~ ${t.end_date || "..."})`;
    }
    return desc;
}

/**
 * Soft-tinted pill tones for a task's persisted status. Active is green,
 * paused is the accent (the resume action brings it back), anything else
 * (expired) falls back to muted.
 */
function scheduledStatusTone(status: string): { fg: string; bg: string } {
    switch (status) {
        case "active": return { fg: "var(--theme-success)", bg: "var(--theme-success-bg)" };
        case "paused": return { fg: colors.primaryDark, bg: colors.primaryLight };
        default: return { fg: colors.textMuted, bg: colors.surfaceMuted };
    }
}

function scheduledStatusLabel(status: string, t: (en: string, zhHans: string, zhHant?: string) => string): string {
    switch (status) {
        case "active": return t("Active", "启用", "啟用");
        case "paused": return t("Paused", "已暂停", "已暫停");
        case "expired": return t("Expired", "已过期", "已過期");
        default: return status;
    }
}

/** Run-window status pill tones (pending/running/completed/missed/failed/stopped). */
function runWindowStatusTone(status: string): { fg: string; bg: string } {
    switch (status) {
        case "completed": return { fg: "var(--theme-success)", bg: "var(--theme-success-bg)" };
        case "running": return { fg: colors.primaryDark, bg: colors.primaryLight };
        case "failed": return { fg: colors.danger, bg: colors.dangerBg };
        case "missed": return { fg: "var(--theme-warning)", bg: "var(--theme-warning-bg)" };
        default: return { fg: colors.textMuted, bg: colors.surfaceMuted };
    }
}

function statusPillStyle(tone: { fg: string; bg: string }): CSSProperties {
    return {
        color: tone.fg,
        background: tone.bg,
        border: `1px solid color-mix(in srgb, ${tone.fg} 32%, transparent)`,
    };
}

/**
 * Table-like meta block: fixed left label column + value column.
 * No border/grid lines. Shape comes from:
 *  - shared 8rem label column (fits EN "Last result" / "Schedule")
 *  - continuous label-column wash (vertical band)
 *  - zebra on value cells only (avoids muddy double-tint on labels)
 */
const taskMetaTableStyle: CSSProperties = {
    margin: 0,
    borderRadius: radius.sm,
    overflow: "hidden",
    background: colors.surfaceMuted,
    fontSize: "0.72rem",
    lineHeight: 1.45,
    textAlign: "left",
};

const taskMetaRowBaseStyle: CSSProperties = {
    display: "grid",
    // Fixed label width (each row is its own grid) so value columns line up.
    // 8rem fits EN "Last result" / "Schedule" and ZH labels.
    gridTemplateColumns: "8rem minmax(0, 1fr)",
    columnGap: 0,
    alignItems: "stretch",
    textAlign: "left",
};

const taskMetaLabelStyle: CSSProperties = {
    margin: 0,
    padding: "6px 10px",
    color: colors.textMuted,
    fontWeight: 600,
    whiteSpace: "nowrap",
    textAlign: "left",
    // Solid label column (all rows) — reads as a table header column without a vertical rule.
    background: "color-mix(in srgb, var(--theme-text-muted) 9%, var(--theme-surface-muted))",
    boxSizing: "border-box",
    display: "flex",
    alignItems: "flex-start",
};

const taskMetaValueStyleBase: CSSProperties = {
    margin: 0,
    padding: "6px 10px",
    minWidth: 0,
    color: colors.text,
    overflowWrap: "anywhere",
    wordBreak: "break-word",
    textAlign: "left",
    boxSizing: "border-box",
};

const taskMetaValueStyleEven: CSSProperties = {
    ...taskMetaValueStyleBase,
    background: "transparent",
};

const taskMetaValueStyleOdd: CSSProperties = {
    ...taskMetaValueStyleBase,
    background: "color-mix(in srgb, var(--theme-text-muted) 6%, transparent)",
};

const taskMetaValueStyleAt = (index: number): CSSProperties => (
    index % 2 === 0 ? taskMetaValueStyleEven : taskMetaValueStyleOdd
);

/** Soft-tinted badge shared by status/type/delivery/running pills. */
const taskBadgeBase: CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 4,
    fontSize: "0.64rem",
    fontWeight: 600,
    padding: "1px 8px",
    borderRadius: radius.pill,
    whiteSpace: "nowrap",
    lineHeight: 1.6,
};

const taskIconBtnBase: CSSProperties = {
    width: 28,
    height: 28,
    padding: 0,
    boxSizing: "border-box",
    display: "inline-flex",
    alignItems: "center",
    justifyContent: "center",
    cursor: "pointer",
    background: "none",
    border: `1px solid ${colors.border}`,
    borderRadius: radius.sm,
    flexShrink: 0,
    lineHeight: 1,
};

function taskIconLabel(action: string, name: string): string {
    const trimmed = name.replace(/[\r\n]+/g, " ").trim();
    if (!trimmed) return action;
    const sep = /[\u3400-\u9fff]/.test(action) ? "：" : ": ";
    return `${action}${sep}${trimmed}`;
}

/**
 * 28×28 icon button with a tooltip. `tone` picks the hover wash family:
 * default (neutral), primary (run/resume), danger (delete). Disabled keeps
 * the tooltip so an operator can see WHY the run button is unavailable.
 */
function TaskIconAction({ label, icon, tone = "default", disabled, onClick }: {
    label: string;
    icon: AssistantInputIconName;
    tone?: "default" | "primary" | "danger";
    disabled?: boolean;
    onClick: () => void;
}) {
    const [hot, setHot] = useState(false);
    const [focused, setFocused] = useState(false);
    const toneColor = tone === "danger" ? colors.danger : tone === "primary" ? colors.primaryDark : colors.textSecondary;
    const wash = tone === "danger" ? colors.dangerBg : tone === "primary" ? colors.primaryLight : colors.surfaceMuted;
    const engaged = (hot || focused) && !disabled;
    return (
        <button
            type="button"
            onClick={onClick}
            disabled={disabled}
            title={label}
            aria-label={label}
            onMouseEnter={() => setHot(true)}
            onMouseLeave={() => setHot(false)}
            onFocus={() => setFocused(true)}
            onBlur={() => setFocused(false)}
            style={{
                ...taskIconBtnBase,
                color: toneColor,
                background: engaged ? wash : "none",
                borderColor: engaged && tone !== "default" ? toneColor : colors.border,
                boxShadow: focused && !disabled ? `0 0 0 2px ${wash}` : undefined,
                opacity: disabled ? 0.45 : 1,
                cursor: disabled ? "default" : "pointer",
            }}
        >
            <AssistantInputIcon name={icon} size={14} />
        </button>
    );
}

/** Exported for unit tests — keeps list meta rows stable and left-aligned. */
export function buildTaskMetaRows(
    task: ScheduledTask,
    lang: string,
    t: (en: string, zhHans: string, zhHant?: string) => string,
    deliveryText?: string,
): Array<{ label: string; value: string }> {
    const rows: Array<{ label: string; value: string }> = [
        { label: t("Action", "执行"), value: task.action || "-" },
        { label: t("Schedule", "计划"), value: scheduleDesc(task, lang) },
    ];
    const push = deliveryText ?? deliverySummary(task.delivery);
    if (push) rows.push({ label: t("Push", "推送"), value: push });
    if (task.next_run_at) rows.push({ label: t("Next", "下次"), value: fmtDate(task.next_run_at, lang) });
    if (task.run_count > 0) rows.push({ label: t("Runs", "已执行"), value: String(task.run_count) });
    return rows;
}

export function ScheduledTasksPanel({ lang, refreshKey }: Props) {
    const t = useCallback((en: string, zhHans: string, zhHant: string = zhHans) =>
        localizeText(lang, en, zhHans, zhHant), [lang]);

    const [tasks, setTasks] = useState<ScheduledTask[]>([]);
    const [runWindows, setRunWindows] = useState<RunWindowTaskRecord[]>([]);
    // IDs with a live execution lease — exactly the set TriggerNow rejects.
    // RUN stays disabled for these rows.
    const [runningIds, setRunningIds] = useState<Set<string>>(new Set());
    const [windowEdit, setWindowEdit] = useState<RunWindowTaskRecord | null>(null);
    const [windowStart, setWindowStart] = useState("");
    const [windowEnd, setWindowEnd] = useState("");
    const [windowDelete, setWindowDelete] = useState<string | null>(null);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");
    const [dlgOpen, setDlgOpen] = useState(false);
    const [editTask, setEditTask] = useState<ScheduledTask | null>(null);
    const [deleteTarget, setDeleteTarget] = useState<string | null>(null);

    // Form state
    const [fName, setFName] = useState("");
    const [fAction, setFAction] = useState("");
    const [fHour, setFHour] = useState(9);
    const [fMinute, setFMinute] = useState(0);
    const [fDow, setFDow] = useState(-1);
    const [fDom, setFDom] = useState(-1);
    const [fIntervalMin, setFIntervalMin] = useState(0);
    const [fTaskType, setFTaskType] = useState("reminder");
    const [fStartDate, setFStartDate] = useState("");
    const [fEndDate, setFEndDate] = useState("");
    const [fScheduleMode, setFScheduleMode] = useState<"fixed" | "interval">("fixed");
    // Delivery (IM push) form
    const [fDeliveryOn, setFDeliveryOn] = useState(false);
    const [fDelChannel, setFDelChannel] = useState<DeliveryChannel>("lansenger");
    const [fDelKind, setFDelKind] = useState<"group" | "user">("group");
    const [fDelGroupId, setFDelGroupId] = useState("");
    const [fDelGroupName, setFDelGroupName] = useState("");
    const [fDelUserId, setFDelUserId] = useState("");
    const [fDelMentions, setFDelMentions] = useState("");
    const [fDelMentionAll, setFDelMentionAll] = useState(false);
    const [fDelFailOnError, setFDelFailOnError] = useState(false);
    const [lxGroups, setLxGroups] = useState<LansengerGroupRow[]>([]);
    const [lxGroupsLoading, setLxGroupsLoading] = useState(false);
    const [saving, setSaving] = useState(false);
    const [triggering, setTriggering] = useState<string | null>(null);
    const mountedRef = useRef(true);
    const loadRequestSeq = useRef(0);
    const triggerTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const { backdropProps: deleteBackdropProps, dialogProps: deleteDialogProps } = useSafeBackdropDismiss(() => setDeleteTarget(null));
    const { backdropProps: formBackdropProps, dialogProps: formDialogProps } = useSafeBackdropDismiss(() => setDlgOpen(false));
    const { backdropProps: windowEditBackdropProps, dialogProps: windowEditDialogProps } = useSafeBackdropDismiss(() => setWindowEdit(null));
    const { backdropProps: windowDeleteBackdropProps, dialogProps: windowDeleteDialogProps } = useSafeBackdropDismiss(() => setWindowDelete(null));

    useEffect(() => () => {
        mountedRef.current = false;
        if (triggerTimerRef.current !== null) {
            clearTimeout(triggerTimerRef.current);
            triggerTimerRef.current = null;
        }
    }, []);

    const loadTasks = useCallback(async () => {
        const requestSeq = ++loadRequestSeq.current;
        setLoading(true); setError("");
        try {
            // One round trip: task rows, run windows, and the run-state
            // snapshot arrive together so the panel paints in a single pass.
            const [list, windowList, running] = await Promise.all([
                ListScheduledTasks(),
                typeof ListRunWindowTasks === "function" ? ListRunWindowTasks() : Promise.resolve([]),
                typeof ListScheduledTaskRunStates === "function" ? ListScheduledTaskRunStates() : Promise.resolve([]),
            ]);
            // Go emits interval_minutes/start_date/end_date/... with omitempty;
            // the local interface treats them as always present.
            const all = (Array.isArray(list) ? list : []) as unknown as ScheduledTask[];
            const windows = (Array.isArray(windowList) ? windowList : []) as RunWindowTaskRecord[];
            // Filter out expired tasks — they are auto-deleted on the backend,
            // but hide them immediately on the frontend as well.
            if (mountedRef.current && requestSeq === loadRequestSeq.current) {
                setTasks(all.filter((t: ScheduledTask) => t.status !== "expired"));
                setRunWindows(windows);
                setRunningIds(new Set(Array.isArray(running) ? running.map(String) : []));
            }
        } catch (e) {
            if (mountedRef.current && requestSeq === loadRequestSeq.current) setError(String(e));
        } finally {
            if (mountedRef.current && requestSeq === loadRequestSeq.current) setLoading(false);
        }
    }, []);

    useEffect(() => { loadTasks(); }, [loadTasks, refreshKey]);

    // Refresh when tasks are changed from the agent chat side.
    useEffect(() => {
        EventsOn("scheduled-tasks-changed", loadTasks);
        return () => { EventsOff("scheduled-tasks-changed"); };
    }, [loadTasks]);

    const loadLxGroups = useCallback(async () => {
        setLxGroupsLoading(true);
        try {
            const res = await ListLansengerGroups();
            if (!mountedRef.current) return;
            const groups = Array.isArray(res?.groups) ? res.groups : [];
            setLxGroups(groups.map((g: any) => ({
                group_id: String(g.group_id || g.GroupID || "").trim(),
                name: String(g.name || g.Name || g.group_id || "").trim(),
            })).filter((g: LansengerGroupRow) => g.group_id));
        } catch {
            if (!mountedRef.current) return;
            setLxGroups([]);
        } finally {
            if (mountedRef.current) setLxGroupsLoading(false);
        }
    }, []);

    const resetDeliveryForm = () => {
        setFDeliveryOn(false);
        setFDelChannel("lansenger");
        setFDelKind("group");
        setFDelGroupId(""); setFDelGroupName(""); setFDelUserId("");
        setFDelMentions(""); setFDelMentionAll(false);
        setFDelFailOnError(false);
    };

    const openCreate = () => {
        setEditTask(null); setFName(""); setFAction(""); setFHour(9); setFMinute(0);
        setFDow(-1); setFDom(-1); setFIntervalMin(0); setFTaskType("reminder");
        setFStartDate(""); setFEndDate(""); setFScheduleMode("fixed");
        resetDeliveryForm(); setError(""); setDlgOpen(true);
        void loadLxGroups();
    };

    const openEdit = (task: ScheduledTask) => {
        setEditTask(task); setFName(task.name); setFAction(task.action);
        setFHour(task.hour); setFMinute(task.minute); setFDow(task.day_of_week);
        setFDom(task.day_of_month); setFIntervalMin(task.interval_minutes || 0);
        setFTaskType(task.task_type || "reminder");
        setFStartDate(task.start_date || ""); setFEndDate(task.end_date || "");
        setFScheduleMode(task.interval_minutes > 0 ? "interval" : "fixed");
        const d = task.delivery;
        if (d?.enabled && d.targets?.[0]) {
            const tg = d.targets[0];
            const chRaw = (d.channel || "lansenger").toLowerCase();
            const ch = (["weixin", "telegram", "qq"].includes(chRaw) ? chRaw : "lansenger") as DeliveryChannel;
            setFDeliveryOn(true);
            setFDelChannel(ch);
            setFDelFailOnError(!!d.fail_on_error);
            if (ch === "weixin") {
                setFDelKind("user");
                setFDelUserId("self");
                setFDelGroupId(""); setFDelGroupName(""); setFDelMentions(""); setFDelMentionAll(false);
            } else if (ch === "telegram" || ch === "qq") {
                setFDelKind("user");
                setFDelUserId(tg.user_id || "self");
                setFDelGroupId(""); setFDelGroupName(""); setFDelMentions(""); setFDelMentionAll(false);
            } else {
                setFDelKind(tg.kind === "user" ? "user" : "group");
                setFDelGroupId(tg.group_id || "");
                setFDelGroupName(tg.group_name || "");
                setFDelUserId(tg.user_id || "");
                setFDelMentions((tg.mention_user_ids || []).join(", "));
                setFDelMentionAll(!!tg.mention_all);
            }
        } else {
            resetDeliveryForm();
        }
        setError(""); setDlgOpen(true);
        void loadLxGroups();
    };

    const handleSave = async () => {
        if (!fName.trim() || !fAction.trim()) return;
        const hour = Math.max(0, Math.min(23, fHour));
        const minute = Math.max(0, Math.min(59, fMinute));
        const intervalMinutes = fScheduleMode === "interval" ? Math.max(0, fIntervalMin || 0) : 0;
        if (fScheduleMode === "interval" && intervalMinutes < 1) {
            setError(t("Interval must be at least 1 minute", "间隔至少为 1 分钟"));
            return;
        }
        if (fDeliveryOn && fDelChannel === "lansenger") {
            if (fDelKind === "group" && !fDelGroupId.trim()) {
                setError(t("Select a Lansenger group for delivery", "请选择要推送的蓝信群"));
                return;
            }
            if (fDelKind === "user" && !fDelUserId.trim()) {
                setError(t("Enter a Lansenger user id for delivery", "请填写要推送的蓝信用户 ID"));
                return;
            }
        }
        if (fDeliveryOn && (fDelChannel === "telegram" || fDelChannel === "qq") && !fDelUserId.trim()) {
            setFDelUserId("self");
        }
        const taskType = fTaskType || "reminder";
        const delivery = buildDeliveryForm(
            fDeliveryOn, fDelChannel, fDelKind, fDelGroupId, fDelGroupName, fDelUserId,
            fDelMentions, fDelMentionAll, fDelFailOnError,
        );
        setSaving(true); setError("");
        try {
            if (editTask) {
                await UpdateScheduledTask(editTask.id, {
                    name: fName.trim(), action: fAction.trim(),
                    hour, minute,
                    day_of_week: fScheduleMode === "fixed" ? fDow : -1,
                    day_of_month: fScheduleMode === "fixed" ? fDom : -1,
                    interval_minutes: intervalMinutes,
                    task_type: taskType,
                    start_date: fStartDate, end_date: fEndDate,
                    delivery: fDeliveryOn ? delivery : null,
                });
            } else {
                const id = await CreateScheduledTask(
                    fName.trim(), fAction.trim(), hour, minute,
                    fScheduleMode === "fixed" ? fDow : -1,
                    fScheduleMode === "fixed" ? fDom : -1,
                    intervalMinutes,
                    fStartDate, fEndDate, taskType,
                );
                if (fDeliveryOn && delivery && id) {
                    await UpdateScheduledTask(id, { delivery });
                }
            }
            if (!mountedRef.current) return;
            setDlgOpen(false);
            await loadTasks();
        } catch (e) {
            if (!mountedRef.current) return;
            setError(String(e));
        } finally {
            if (mountedRef.current) setSaving(false);
        }
    };

    const handleDelete = async (id: string) => {
        setError("");
        try {
            await DeleteScheduledTask(id);
            if (!mountedRef.current) return;
            setDeleteTarget(null);
            await loadTasks();
        } catch (e) {
            if (!mountedRef.current) return;
            setError(String(e));
        }
    };

    const handleTogglePause = async (task: ScheduledTask) => {
        setError("");
        try {
            if (task.status === "active") await PauseScheduledTask(task.id);
            else await ResumeScheduledTask(task.id);
            if (!mountedRef.current) return;
            await loadTasks();
        } catch (e) {
            if (!mountedRef.current) return;
            setError(String(e));
        }
    };

    const handleTrigger = async (id: string) => {
        setError("");
        setTriggering(id);
        try {
            await TriggerScheduledTask(id);
            // Brief visual feedback then refresh — execution continues in background.
            if (triggerTimerRef.current !== null) clearTimeout(triggerTimerRef.current);
            triggerTimerRef.current = setTimeout(() => {
                triggerTimerRef.current = null;
                if (!mountedRef.current) return;
                setTriggering(null);
                void loadTasks();
            }, 600);
        } catch (e) {
            if (!mountedRef.current) return;
            setError(String(e));
            setTriggering(null);
        }
    };

    const openWindowEdit = (task: RunWindowTaskRecord) => {
        setWindowEdit(task);
        setWindowStart(toDatetimeLocalValue(new Date(task.startAt)));
        setWindowEnd(task.endAt ? toDatetimeLocalValue(new Date(task.endAt)) : "");
        setError("");
    };

    const handleWindowSave = async () => {
        if (!windowEdit) return;
        if (!windowStart) {
            setError(t("Set a start time", "请设置开始时间"));
            return;
        }
        setSaving(true);
        setError("");
        try {
            await UpdateRunWindowTaskTimes(windowEdit.id, windowStart, windowEnd);
            if (!mountedRef.current) return;
            setWindowEdit(null);
            await loadTasks();
        } catch (e) {
            if (!mountedRef.current) return;
            setError(String(e));
        } finally {
            if (mountedRef.current) setSaving(false);
        }
    };

    const handleWindowDelete = async (id: string) => {
        setError("");
        try {
            await DeleteRunWindowTask(id);
            if (!mountedRef.current) return;
            setWindowDelete(null);
            await loadTasks();
        } catch (e) {
            if (!mountedRef.current) return;
            setError(String(e));
        }
    };

    const windowEditable = (status: string) => status === "pending" || status === "running" || status === "missed" || status === "failed";
    const isZhWindow = lang.startsWith("zh");

    return (
        <div style={{ padding: 0, textAlign: "left" }}>
            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", marginBottom: 10 }}>
                <span style={{ fontSize: "0.76rem", color: colors.textSecondary }}>
                    {tasks.length} {t("scheduled task(s)", "个定时任务")}
                </span>
                <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                    <button type="button" onClick={() => void loadTasks()} disabled={loading} style={{
                        ...remoteActionButtonStyle,
                        padding: "4px 12px", fontSize: "0.76rem",
                        opacity: loading ? 0.6 : 1,
                    }}>
                        {t("Refresh", "刷新")}
                    </button>
                    <button type="button" onClick={openCreate} style={{
                        ...remotePrimaryActionButtonStyle,
                        padding: "4px 14px", fontSize: "0.76rem",
                    }}>
                        + {t("New", "新建")}
                    </button>
                </div>
            </div>

            {error && <div role="alert" style={{ color: colors.danger, fontSize: "0.76rem", marginBottom: 8 }}>{error}</div>}
            {loading && <div style={{ fontSize: "0.76rem", color: colors.textMuted }}>{t("Loading…", "加载中…")}</div>}

            <div style={{ marginBottom: 14 }}>
                <div style={{ fontSize: "0.76rem", fontWeight: 600, color: colors.text, marginBottom: 8 }}>
                    {t("Run windows", "运行时段")}
                </div>
                {runWindows.length === 0 && !loading && (
                    <div style={{ fontSize: "0.76rem", color: colors.textMuted, padding: "4px 0 8px" }}>
                        {t("Tasks set to Scheduled on New task appear here.", "在新建任务里选「定时」后，会出现在这里。")}
                    </div>
                )}
                <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
                    {runWindows.map((task) => {
                        const endText = task.endAt ? formatRunWindowInstant(task.endAt) : t("Until the work finishes", "任务完成即结束");
                        const tone = runWindowStatusTone(task.status);
                        return (
                            <div key={task.id} data-status={task.status} style={{ border: `1px solid ${colors.border}`, borderRadius: radius.md, padding: "10px 14px", background: colors.surface }}>
                                <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start", gap: 10 }}>
                                    <div style={{ flex: 1, minWidth: 0 }}>
                                        <div style={{ display: "flex", alignItems: "center", flexWrap: "wrap", gap: 6, marginBottom: 4 }}>
                                            <span style={{ ...taskBadgeBase, ...statusPillStyle(tone) }}>
                                                {runWindowStatusLabel(task.status, isZhWindow)}
                                            </span>
                                        </div>
                                        <div style={{ fontSize: "0.82rem", fontWeight: 600, color: colors.text, lineHeight: 1.4, overflowWrap: "anywhere", marginBottom: 6 }}>
                                            {task.name}
                                        </div>
                                        <div style={{ fontSize: "0.72rem", color: colors.textSecondary, lineHeight: 1.5 }}>
                                            <div>{t("Start", "开始")} {formatRunWindowInstant(task.startAt)}</div>
                                            <div>{t("End", "结束")} {endText}</div>
                                            {task.lastError ? <div style={{ color: colors.danger }}>{task.lastError}</div> : null}
                                        </div>
                                    </div>
                                    <div style={{ display: "flex", gap: 4, flexShrink: 0, alignItems: "center" }}>
                                        {windowEditable(task.status) && (
                                            <TaskIconAction icon="edit" label={taskIconLabel(t("Edit start and end", "编辑开始和结束时间", "編輯開始和結束時間"), task.name)} onClick={() => openWindowEdit(task)} />
                                        )}
                                        <TaskIconAction icon="trash" tone="danger" label={taskIconLabel(t("Delete", "删除", "刪除"), task.name)} onClick={() => setWindowDelete(task.id)} />
                                    </div>
                                </div>
                            </div>
                        );
                    })}
                </div>
            </div>

            {/* Task list */}
            <div style={{ display: "flex", flexDirection: "column", gap: 8, maxHeight: "400px", overflowY: "auto" }}>
                {tasks.length === 0 && !loading && (
                    <div style={{ fontSize: "0.78rem", color: colors.textMuted, padding: "16px 0" }}>
                        {t("No scheduled tasks. Create one above, or tell MaClaw in chat.", "暂无定时任务。可通过上方按钮创建，或在聊天中告诉 MaClaw 每天9点做XX")}
                    </div>
                )}
                {tasks.map(task => {
                    const deliveryText = deliverySummary(task.delivery);
                    const metaRows = buildTaskMetaRows(task, lang, t, deliveryText);
                    const deliverySt = deliveryRunStatus(task);
                    const deliveryColor = deliverySt === "none" ? "" : deliveryStatusColor(deliverySt);
                    const lastResult = task.last_result ? String(task.last_result) : "";
                    const lastResultPreview = lastResult.length > 400 ? `${lastResult.slice(0, 400)}…` : lastResult;
                    // Live lease (backend) or the just-clicked window — either
                    // way a second run must be refused by the UI.
                    const taskRunning = runningIds.has(task.id);
                    const runBlocked = taskRunning || triggering === task.id;
                    const statusTone = scheduledStatusTone(task.status);

                    return (
                    <div key={task.id} data-status={task.status} style={{
                        border: `1px solid ${colors.border}`,
                        borderRadius: radius.md,
                        padding: "10px 14px",
                        background: colors.surface,
                    }}>
                        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "flex-start", gap: 10 }}>
                            <div style={{ flex: 1, minWidth: 0 }}>
                                <div style={{ display: "flex", alignItems: "center", flexWrap: "wrap", gap: 6, marginBottom: 5 }}>
                                    <span style={{ ...taskBadgeBase, ...statusPillStyle(statusTone) }}>
                                        {scheduledStatusLabel(task.status, t)}
                                    </span>
                                    {task.task_type === "process" && (
                                        <span style={{
                                            ...taskBadgeBase,
                                            color: colors.primaryDark,
                                            border: `1px solid color-mix(in srgb, ${colors.primary} 40%, transparent)`,
                                        }}>{t("process", "处理型")}</span>
                                    )}
                                    {deliverySt !== "none" && (
                                        <span title={deliveryText || undefined} style={{
                                            ...taskBadgeBase,
                                            color: deliveryColor,
                                            border: `1px solid color-mix(in srgb, ${deliveryColor} 40%, transparent)`,
                                        }}>{deliveryStatusLabel(deliverySt, lang)}</span>
                                    )}
                                    {taskRunning && (
                                        <span style={{
                                            ...taskBadgeBase,
                                            color: colors.primaryDark,
                                            background: colors.primaryLight,
                                            border: `1px solid color-mix(in srgb, ${colors.primary} 35%, transparent)`,
                                        }}>
                                            <span style={{
                                                width: 6, height: 6, borderRadius: "50%",
                                                background: colors.primary, flexShrink: 0,
                                            }} />
                                            {t("Running", "运行中", "執行中")}
                                        </span>
                                    )}
                                </div>
                                <div style={{
                                    fontSize: "0.82rem", fontWeight: 600, color: colors.text,
                                    lineHeight: 1.4, overflowWrap: "anywhere", marginBottom: 8,
                                }}>{task.name}</div>
                                <div
                                    role="table"
                                    aria-label={t("Task details", "任务详情")}
                                    style={taskMetaTableStyle}
                                >
                                    {metaRows.map((row, index) => (
                                        <div key={row.label} role="row" style={taskMetaRowBaseStyle}>
                                            <div role="rowheader" style={taskMetaLabelStyle}>{row.label}</div>
                                            <div role="cell" style={taskMetaValueStyleAt(index)}>
                                                {row.value}
                                            </div>
                                        </div>
                                    ))}
                                    {lastResult ? (
                                        <div role="row" style={taskMetaRowBaseStyle}>
                                            <div role="rowheader" style={taskMetaLabelStyle}>{t("Last result", "最近结果")}</div>
                                            <div
                                                role="cell"
                                                style={{
                                                    ...taskMetaValueStyleAt(metaRows.length),
                                                    maxHeight: 88,
                                                    overflowY: "auto",
                                                    whiteSpace: "pre-wrap",
                                                    fontSize: "0.66rem",
                                                    color: lastResult.includes("[投递警告]")
                                                        ? "var(--theme-warning, #c9a227)"
                                                        : colors.textSecondary,
                                                }}
                                            >
                                                {lastResultPreview}
                                            </div>
                                        </div>
                                    ) : null}
                                    {task.last_error ? (
                                        <div role="row" style={taskMetaRowBaseStyle}>
                                            <div role="rowheader" style={taskMetaLabelStyle}>{t("Error", "错误")}</div>
                                            <div
                                                role="cell"
                                                style={{
                                                    ...taskMetaValueStyleAt(metaRows.length + (lastResult ? 1 : 0)),
                                                    background: "color-mix(in srgb, var(--theme-danger) 8%, transparent)",
                                                    color: colors.danger,
                                                    whiteSpace: "pre-wrap",
                                                }}
                                            >
                                                {task.last_error}
                                            </div>
                                        </div>
                                    ) : null}
                                </div>
                            </div>
                            <div style={{ display: "flex", gap: 4, flexShrink: 0, alignItems: "center" }}>
                                {task.status === "active" && (
                                    <TaskIconAction
                                        icon="play"
                                        tone="primary"
                                        disabled={runBlocked}
                                        label={runBlocked
                                            ? taskIconLabel(t("Task is running — cannot start again", "正在运行中，不能重复运行", "正在執行中，不能重複執行"), task.name)
                                            : taskIconLabel(t("Run Now", "立即运行"), task.name)}
                                        onClick={() => void handleTrigger(task.id)}
                                    />
                                )}
                                {task.status !== "expired" && (
                                    <TaskIconAction
                                        icon={task.status === "active" ? "pause" : "play"}
                                        disabled={triggering === task.id}
                                        label={taskIconLabel(
                                            task.status === "active" ? t("Pause", "暂停") : t("Resume", "恢复"),
                                            task.name,
                                        )}
                                        onClick={() => void handleTogglePause(task)}
                                    />
                                )}
                                <TaskIconAction icon="edit" label={taskIconLabel(t("Edit", "编辑", "編輯"), task.name)} onClick={() => openEdit(task)} />
                                <TaskIconAction icon="trash" tone="danger" label={taskIconLabel(t("Delete", "删除", "刪除"), task.name)} onClick={() => setDeleteTarget(task.id)} />
                            </div>
                        </div>
                    </div>
                    );
                })}
            </div>

            {/* Delete confirmation */}
            {deleteTarget && (
                <div
                    style={remoteDialogBackdropStyle}
                    {...deleteBackdropProps}
                >
                    <div
                        role="dialog"
                        aria-modal="true"
                        style={remoteDialogPanelStyle(280)}
                        {...deleteDialogProps}
                    >
                        <p style={{ fontSize: "0.82rem", marginBottom: 16 }}>{t("Delete this scheduled task?", "确定删除这个定时任务？")}</p>
                        <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                            <button type="button" onClick={() => setDeleteTarget(null)} style={{ ...remoteActionButtonStyle, padding: "5px 14px", fontSize: "0.76rem" }}>{t("Cancel", "取消")}</button>
                            <button type="button" onClick={() => void handleDelete(deleteTarget)} style={{ ...remoteDangerActionButtonStyle, padding: "5px 14px", fontSize: "0.76rem" }}>{t("Delete", "删除")}</button>
                        </div>
                    </div>
                </div>
            )}

            {windowDelete && (
                <div
                    style={remoteDialogBackdropStyle}
                    {...windowDeleteBackdropProps}
                >
                    <div
                        role="dialog"
                        aria-modal="true"
                        style={remoteDialogPanelStyle(280)}
                        {...windowDeleteDialogProps}
                    >
                        <p style={{ fontSize: "0.82rem", marginBottom: 16 }}>{t("Delete this scheduled task? A running one will stop.", "确定删除这个计划任务？正在执行的会停止。")}</p>
                        <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                            <button type="button" onClick={() => setWindowDelete(null)} style={{ ...remoteActionButtonStyle, padding: "5px 14px", fontSize: "0.76rem" }}>{t("Cancel", "取消")}</button>
                            <button type="button" onClick={() => void handleWindowDelete(windowDelete)} style={{ ...remoteDangerActionButtonStyle, padding: "5px 14px", fontSize: "0.76rem" }}>{t("Delete", "删除")}</button>
                        </div>
                    </div>
                </div>
            )}

            {windowEdit && (
                <div
                    style={remoteDialogBackdropStyle}
                    {...windowEditBackdropProps}
                >
                    <div
                        role="dialog"
                        aria-modal="true"
                        aria-label={t("Edit run window", "编辑运行时段")}
                        style={remoteDialogPanelStyle(320)}
                        {...windowEditDialogProps}
                    >
                        <p style={{ fontSize: "0.86rem", fontWeight: 600, marginBottom: 12 }}>{t("Edit run window", "编辑运行时段")}</p>
                        <label style={{ display: "block", fontSize: "0.74rem", color: colors.textSecondary, marginBottom: 10 }}>
                            {t("Start", "开始")}
                            <input
                                type="datetime-local"
                                value={windowStart}
                                disabled={windowEdit.status === "running"}
                                onChange={(event) => setWindowStart(event.target.value)}
                                style={{ display: "block", width: "100%", marginTop: 4, boxSizing: "border-box" }}
                            />
                        </label>
                        <label style={{ display: "block", fontSize: "0.74rem", color: colors.textSecondary, marginBottom: 14 }}>
                            {t("End (optional)", "结束（可选，不填则任务完成即结束）")}
                            <input
                                type="datetime-local"
                                value={windowEnd}
                                onChange={(event) => setWindowEnd(event.target.value)}
                                style={{ display: "block", width: "100%", marginTop: 4, boxSizing: "border-box" }}
                            />
                        </label>
                        <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
                            <button type="button" onClick={() => setWindowEdit(null)} style={{ ...remoteActionButtonStyle, padding: "5px 14px", fontSize: "0.76rem" }}>{t("Cancel", "取消")}</button>
                            <button type="button" onClick={() => void handleWindowSave()} disabled={saving} style={{ ...remotePrimaryActionButtonStyle, padding: "5px 14px", fontSize: "0.76rem" }}>{t("Save", "保存")}</button>
                        </div>
                    </div>
                </div>
            )}

            {/* Create / Edit dialog */}
            {dlgOpen && (
                <div
                    style={remoteDialogBackdropStyle}
                    {...formBackdropProps}
                >
                    <div
                        role="dialog"
                        aria-modal="true"
                        style={{
                        background: colors.surface, borderRadius: radius.lg, width: 440, maxWidth: "90vw",
                        maxHeight: "85vh", boxShadow: "0 8px 30px rgba(0,0,0,0.12)",
                        display: "flex", flexDirection: "column", textAlign: "left",
                        WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag",
                    } as WailsNoDragStyle}
                        {...formDialogProps}
                    >
                        {/* Dialog header — fixed */}
                        <div style={{ padding: "14px 18px 8px", flexShrink: 0 }}>
                            <h4 style={{ fontSize: "0.8rem", margin: 0, color: colors.text }}>
                                {editTask ? t("Edit Scheduled Task", "编辑定时任务") : t("New Scheduled Task", "新建定时任务")}
                            </h4>
                        </div>

                        {/* Dialog body — scrollable */}
                        <div style={{ flex: 1, overflowY: "auto", padding: "0 18px", minHeight: 0 }}>
                            {error && <div role="alert" style={{ color: colors.danger, fontSize: "0.74rem", marginBottom: 6 }}>{error}</div>}

                            <div style={{ marginBottom: 6 }}>
                                <label style={labelStyle}>{t("Task Name", "任务名称")}</label>
                                <input value={fName} onChange={e => setFName(e.target.value)} placeholder={t("e.g. Daily code review", "如：每日代码审查")} style={inputStyle} />
                            </div>

                            <div style={{ marginBottom: 6 }}>
                                <label style={labelStyle}>{t("Action", "执行内容")}</label>
                                <textarea value={fAction} onChange={e => setFAction(e.target.value)} rows={2}
                                    placeholder={t("e.g. Run tests and report failures", "如：检查测试是否通过，失败则发送报告")}
                                    style={{ ...inputStyle, resize: "vertical", fontFamily: "inherit" }} />
                            </div>

                            {/* Schedule mode + Task type — same row */}
                            <div style={{ display: "flex", gap: 8, marginBottom: 6 }}>
                                <div style={{ flex: 1 }}>
                                    <label style={labelStyle}>{t("Mode", "模式")}</label>
                                    <div style={{ display: "flex", gap: 0, borderRadius: 4, overflow: "hidden", border: `1px solid ${colors.border}` }}>
                                        <button type="button" onClick={() => setFScheduleMode("fixed")} style={{
                                            flex: 1, padding: "5px 0", fontSize: "0.72rem", cursor: "pointer", border: "none",
                                            background: fScheduleMode === "fixed" ? colors.primaryLight : colors.surface,
                                            color: fScheduleMode === "fixed" ? colors.primaryDark : colors.text,
                                            fontWeight: fScheduleMode === "fixed" ? 600 : 400,
                                        }}>
                                            {t("Fixed", "固定")}
                                        </button>
                                        <button type="button" onClick={() => setFScheduleMode("interval")} style={{
                                            flex: 1, padding: "5px 0", fontSize: "0.72rem", cursor: "pointer", border: "none",
                                            borderLeft: `1px solid ${colors.border}`,
                                            background: fScheduleMode === "interval" ? colors.primaryLight : colors.surface,
                                            color: fScheduleMode === "interval" ? colors.primaryDark : colors.text,
                                            fontWeight: fScheduleMode === "interval" ? 600 : 400,
                                        }}>
                                            {t("Interval", "间隔")}
                                        </button>
                                    </div>
                                </div>
                                <div style={{ flex: 1 }}>
                                    <label style={labelStyle}>{t("Type", "类型")}</label>
                                    <select value={fTaskType} onChange={e => setFTaskType(e.target.value)} style={{ ...inputStyle, padding: "5px 8px" }}>
                                        <option value="reminder">{t("Reminder (skip)", "提醒（错过跳过）")}</option>
                                        <option value="process">{t("Process (catch up)", "处理（错过补做）")}</option>
                                    </select>
                                </div>
                            </div>

                            {fScheduleMode === "interval" ? (
                                <>
                                    <div style={{ display: "flex", gap: 8, marginBottom: 6 }}>
                                        <div style={{ flex: 2 }}>
                                            <label style={labelStyle}>{t("Every (min)", "间隔（分钟）")}</label>
                                            <input type="number" min={1} value={fIntervalMin || ""} onChange={e => setFIntervalMin(Number(e.target.value))}
                                                placeholder="60" style={inputStyle} />
                                        </div>
                                        <div style={{ flex: 1 }}>
                                            <label style={labelStyle}>{t("Hour", "时")}</label>
                                            <input type="number" min={0} max={23} value={fHour} onChange={e => setFHour(Number(e.target.value))} style={inputStyle} />
                                        </div>
                                        <div style={{ flex: 1 }}>
                                            <label style={labelStyle}>{t("Min", "分")}</label>
                                            <input type="number" min={0} max={59} value={fMinute} onChange={e => setFMinute(Number(e.target.value))} style={inputStyle} />
                                        </div>
                                    </div>
                                    {fIntervalMin > 0 && (
                                        <div style={{ fontSize: "0.68rem", color: colors.textMuted, marginTop: -4, marginBottom: 6 }}>
                                            ≈ {intervalScheduleText(fIntervalMin, fHour, fMinute, lang)}
                                        </div>
                                    )}
                                </>
                            ) : (
                                <div style={{ display: "flex", gap: 8, marginBottom: 6 }}>
                                    <div style={{ flex: 1 }}>
                                        <label style={labelStyle}>{t("Hour", "时")} (0-23)</label>
                                        <input type="number" min={0} max={23} value={fHour} onChange={e => setFHour(Number(e.target.value))} style={inputStyle} />
                                    </div>
                                    <div style={{ flex: 1 }}>
                                        <label style={labelStyle}>{t("Min", "分")} (0-59)</label>
                                        <input type="number" min={0} max={59} value={fMinute} onChange={e => setFMinute(Number(e.target.value))} style={inputStyle} />
                                    </div>
                                    <div style={{ flex: 1 }}>
                                        <label style={labelStyle}>{t("Weekday", "星期")}</label>
                                        <select value={fDow} onChange={e => setFDow(Number(e.target.value))} style={{ ...inputStyle }}>
                                            <option value={-1}>{t("All", "每天")}</option>
                                            {getWeekdays(lang).map((d, i) => (
                                                <option key={i} value={i}>{d}</option>
                                            ))}
                                        </select>
                                    </div>
                                    <div style={{ flex: 1 }}>
                                        <label style={labelStyle}>{t("Date", "几号")}</label>
                                        <select value={fDom} onChange={e => setFDom(Number(e.target.value))} style={{ ...inputStyle }}>
                                            <option value={-1}>{t("Any", "不限")}</option>
                                            {Array.from({ length: 31 }, (_, i) => i + 1).map(d => (
                                                <option key={d} value={d}>{d}</option>
                                            ))}
                                        </select>
                                    </div>
                                </div>
                            )}

                            {/* Start date + End date */}
                            <div style={{ display: "flex", gap: 8, marginBottom: 6 }}>
                                <div style={{ flex: 1 }}>
                                    <label style={labelStyle}>{t("Start", "开始日期")}</label>
                                    <input type="date" value={fStartDate} onChange={e => setFStartDate(e.target.value)} style={inputStyle} />
                                </div>
                                <div style={{ flex: 1 }}>
                                    <label style={labelStyle}>{t("End", "结束日期")}</label>
                                    <input type="date" value={fEndDate} onChange={e => setFEndDate(e.target.value)} style={inputStyle} />
                                </div>
                            </div>

                            {/* Result delivery */}
                            <div style={{ marginBottom: 8, paddingTop: 6, borderTop: `1px solid ${colors.border}` }}>
                                <label style={{ ...labelStyle, display: "flex", alignItems: "center", gap: 6, cursor: "pointer" }}>
                                    <input type="checkbox" checked={fDeliveryOn} onChange={e => setFDeliveryOn(e.target.checked)} />
                                    {t("Push result to IM", "结果推送到 IM")}
                                </label>
                                {fDeliveryOn && (
                                    <div style={{ marginTop: 6, display: "flex", flexDirection: "column", gap: 6 }}>
                                        <div style={{ display: "flex", gap: 8 }}>
                                            <div style={{ flex: 1 }}>
                                                <label style={labelStyle}>{t("Channel", "通道")}</label>
                                                <select
                                                    value={fDelChannel}
                                                    onChange={e => {
                                                        const ch = e.target.value as DeliveryChannel;
                                                        setFDelChannel(ch);
                                                        if (ch === "weixin" || ch === "telegram" || ch === "qq") {
                                                            setFDelKind("user");
                                                            if (!fDelUserId.trim() || ch === "weixin") setFDelUserId("self");
                                                        } else if (fDelUserId === "self") {
                                                            setFDelUserId("");
                                                            setFDelKind("group");
                                                        }
                                                    }}
                                                    style={{ ...inputStyle, padding: "5px 8px" }}
                                                >
                                                    <option value="lansenger">{t("Lansenger", "蓝信")}</option>
                                                    <option value="weixin">{t("WeChat (owner chat)", "微信（主人私聊）")}</option>
                                                    <option value="telegram">{t("Telegram", "Telegram")}</option>
                                                    <option value="qq">{t("QQ", "QQ")}</option>
                                                </select>
                                            </div>
                                            {fDelChannel === "lansenger" && (
                                                <div style={{ flex: 1 }}>
                                                    <label style={labelStyle}>{t("Target", "目标")}</label>
                                                    <select value={fDelKind} onChange={e => setFDelKind(e.target.value as "group" | "user")} style={{ ...inputStyle, padding: "5px 8px" }}>
                                                        <option value="group">{t("Group", "群")}</option>
                                                        <option value="user">{t("Private user", "私聊某人")}</option>
                                                    </select>
                                                </div>
                                            )}
                                        </div>
                                        {fDelChannel === "weixin" ? (
                                            <div style={{ fontSize: "0.68rem", color: colors.textMuted, lineHeight: 1.45 }}>
                                                {t(
                                                    "Pushes to your last active WeChat private chat with the bot. Chat with the bot once first.",
                                                    "推送到你与机器人最近一次微信私聊会话。首次需私聊一次；会话会记住，重启 Maclaw 后仍可用。",
                                                )}
                                            </div>
                                        ) : fDelChannel === "telegram" || fDelChannel === "qq" ? (
                                            <div>
                                                <label style={labelStyle}>
                                                    {fDelChannel === "telegram"
                                                        ? t("Chat ID (or self)", "Chat ID（或 self=最近会话）")
                                                        : t("OpenID (or self)", "OpenID（或 self=最近私聊）")}
                                                </label>
                                                <input value={fDelUserId} onChange={e => setFDelUserId(e.target.value)}
                                                    placeholder={fDelChannel === "telegram" ? "self or 123456789" : "self or openid"}
                                                    style={inputStyle} />
                                                <div style={{ fontSize: "0.66rem", color: colors.textMuted, marginTop: 2 }}>
                                                    {fDelChannel === "telegram"
                                                        ? t("self = last chat that messaged the bot. Or paste a numeric chat_id.", "self = 最近联系过机器人的会话；也可填数字 chat_id。")
                                                        : t("self = last QQ user who messaged the bot. Or paste openid.", "self = 最近私聊过机器人的用户；也可填 openid。")}
                                                </div>
                                            </div>
                                        ) : fDelKind === "group" ? (
                                            <>
                                                <div>
                                                    <label style={labelStyle}>
                                                        {t("Group", "蓝信群")}
                                                        {lxGroupsLoading ? ` (${t("loading…", "加载中…")})` : ""}
                                                    </label>
                                                    <select
                                                        value={fDelGroupId}
                                                        onChange={e => {
                                                            const id = e.target.value;
                                                            setFDelGroupId(id);
                                                            const g = lxGroups.find(x => x.group_id === id);
                                                            setFDelGroupName(g?.name || "");
                                                        }}
                                                        style={{ ...inputStyle, padding: "5px 8px" }}
                                                    >
                                                        <option value="">{t("Select group…", "选择群…")}</option>
                                                        {lxGroups.map(g => (
                                                            <option key={g.group_id} value={g.group_id}>{g.name || g.group_id}</option>
                                                        ))}
                                                    </select>
                                                    {!lxGroups.length && !lxGroupsLoading && (
                                                        <div style={{ fontSize: "0.66rem", color: colors.textMuted, marginTop: 2 }}>
                                                            {t("No groups found. Ensure Lansenger bot has joined groups.", "未拉到群列表。请确认蓝信机器人已入群且凭证有效。")}
                                                        </div>
                                                    )}
                                                </div>
                                                <div>
                                                    <label style={labelStyle}>{t("Mention user IDs (optional)", "@ 用户 ID（可选，逗号分隔）")}</label>
                                                    <input value={fDelMentions} onChange={e => setFDelMentions(e.target.value)}
                                                        disabled={fDelMentionAll}
                                                        placeholder="staffId1, staffId2" style={inputStyle} />
                                                </div>
                                                <label style={{ ...labelStyle, display: "flex", alignItems: "center", gap: 6, cursor: "pointer", marginBottom: 0 }}>
                                                    <input type="checkbox" checked={fDelMentionAll} onChange={e => setFDelMentionAll(e.target.checked)} />
                                                    {t("@all in group", "群内 @所有人")}
                                                </label>
                                            </>
                                        ) : (
                                            <div>
                                                <label style={labelStyle}>{t("User ID (staffId)", "用户 ID（staffId）")}</label>
                                                <input value={fDelUserId} onChange={e => setFDelUserId(e.target.value)}
                                                    placeholder="staffId" style={inputStyle} />
                                            </div>
                                        )}
                                        <label style={{ ...labelStyle, display: "flex", alignItems: "center", gap: 6, cursor: "pointer", marginBottom: 0 }}>
                                            <input type="checkbox" checked={fDelFailOnError} onChange={e => setFDelFailOnError(e.target.checked)} />
                                            {t("Fail task if push fails", "推送失败则任务记为失败")}
                                        </label>
                                        <div style={{ fontSize: "0.66rem", color: colors.textMuted }}>
                                            {t(
                                                "Agent runs the Action first, then the result is pushed. By default push errors only add a warning.",
                                                "到点先由 Agent 执行内容，再推送结果。默认推送失败只写警告，任务仍算成功。",
                                            )}
                                        </div>
                                    </div>
                                )}
                            </div>
                        </div>

                        {/* Dialog footer — fixed */}
                        <div style={{ padding: "10px 18px 14px", flexShrink: 0, display: "flex", justifyContent: "flex-end", gap: 8, borderTop: `1px solid ${colors.border}` }}>
                            <button type="button" onClick={() => setDlgOpen(false)} style={{ padding: "5px 14px", fontSize: "0.76rem", border: `1px solid ${colors.border}`, borderRadius: radius.md, background: colors.surface, color: colors.text, cursor: "pointer" }}>
                                {t("Cancel", "取消")}
                            </button>
                            <button type="button" onClick={() => void handleSave()} disabled={saving || !fName.trim() || !fAction.trim()} style={{
                                ...remotePrimaryActionButtonStyle,
                                padding: "5px 14px", fontSize: "0.76rem",
                                cursor: saving || !fName.trim() || !fAction.trim() ? "default" : "pointer",
                                opacity: saving || !fName.trim() || !fAction.trim() ? 0.5 : 1,
                            }}>
                                {saving ? t("Saving…", "保存中…") : t("Save", "保存")}
                            </button>
                        </div>
                    </div>
                </div>
            )}
        </div>
    );
}
