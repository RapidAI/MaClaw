import { useEffect, useState } from "react";
import { tailText } from "../../i18n/mnTail";
import { startVisibleInterval } from "../../utils/visibleInterval";
import { assistantLiveActivityLabel, parseLiveActivityFromProgressText } from "./assistantLiveActivity";
import { stripLeadingEmojiCluster } from "./aiAssistantProgressUtils";

/**
 * A running chat task bumps updated_at_unix on every liveness heartbeat:
 * the agent loop sends one every 60s, the remote watch every 30s. Two missed
 * heartbeats (~150s) means the task stopped reporting; the card and tray then
 * say so instead of spinning forever with no explanation.
 */
export const CHAT_TASK_STALE_AFTER_SECONDS = 150;

export interface ParsedTaskProgress {
    label: string;
    tool: string;
    detail: string;
}

const IM_TOOL_LABEL_PREFIX = /^(?:工具\s*[·•]\s*|Tool\s*[·•]\s*)/i;
const TOOL_NAME_SUFFIX = /\s*\(([A-Za-z][A-Za-z0-9_-]*)\)\s*$/;

/** Progress line → friendly action label + tool chip + optional detail lines. */
export function parseTaskProgress(progress: string, lang: string): ParsedTaskProgress {
    const lines = String(progress || "").split(/\r?\n/);
    const first = stripLeadingEmojiCluster(lines[0] || "").trim();
    const detail = lines.slice(1).map(line => line.trim()).filter(Boolean).join("\n");
    if (!first || first === "__heartbeat__") return { label: "", tool: "", detail };
    const tool = first.match(TOOL_NAME_SUFFIX)?.[1] || "";
    const kind = parseLiveActivityFromProgressText(first);
    if (kind) {
        // The chip carries the tool id; keep the verb short so it never reads twice.
        return { label: assistantLiveActivityLabel(kind, lang), tool, detail };
    }
    const stripped = first.replace(IM_TOOL_LABEL_PREFIX, "").replace(TOOL_NAME_SUFFIX, "").trim();
    return { label: stripped || first, tool, detail };
}

function toUnixSeconds(value: number | undefined): number | null {
    if (!value || !Number.isFinite(value)) return null;
    return Math.round(value);
}

export function chatTaskElapsedSeconds(createdAtUnix: number | undefined, nowMs: number): number | null {
    const created = toUnixSeconds(createdAtUnix);
    if (created === null) return null;
    return Math.max(0, Math.floor(nowMs / 1000) - created);
}

export function chatTaskUpdateAgeSeconds(updatedAtUnix: number | undefined, nowMs: number): number | null {
    const updated = toUnixSeconds(updatedAtUnix);
    if (updated === null) return null;
    return Math.max(0, Math.floor(nowMs / 1000) - updated);
}

export function chatTaskIsStale(updatedAtUnix: number | undefined, nowMs: number): boolean {
    const age = chatTaskUpdateAgeSeconds(updatedAtUnix, nowMs);
    return age !== null && age >= CHAT_TASK_STALE_AFTER_SECONDS;
}

function formatChatTaskSpan(seconds: number, lang: string): string {
    const sec = Math.max(0, Math.floor(seconds));
    if (sec < 60) return tailText(lang, `${sec}s`, `${sec} 秒`, `${sec} 秒`);
    const minutes = Math.floor(sec / 60);
    if (minutes < 60) return tailText(lang, `${minutes}m`, `${minutes} 分钟`, `${minutes} 分鐘`);
    const hours = Math.floor(minutes / 60);
    const remMinutes = minutes % 60;
    if (remMinutes === 0) return tailText(lang, `${hours}h`, `${hours} 小时`, `${hours} 小時`);
    return tailText(
        lang,
        `${hours}h ${remMinutes}m`,
        `${hours} 小时 ${remMinutes} 分钟`,
        `${hours} 小時 ${remMinutes} 分鐘`,
    );
}

/** "已运行 3 小时 2 分钟" from created_at_unix. Empty when the snapshot has no start time. */
export function chatTaskElapsedLabel(createdAtUnix: number | undefined, nowMs: number, lang: string): string {
    const elapsed = chatTaskElapsedSeconds(createdAtUnix, nowMs);
    if (elapsed === null) return "";
    const span = formatChatTaskSpan(elapsed, lang);
    return tailText(lang, `Running for ${span}`, `已运行 ${span}`, `已執行 ${span}`);
}

/** "12 秒前更新" from updated_at_unix, which also moves on heartbeats. */
export function chatTaskUpdatedAgeLabel(updatedAtUnix: number | undefined, nowMs: number, lang: string): string {
    const age = chatTaskUpdateAgeSeconds(updatedAtUnix, nowMs);
    if (age === null) return "";
    if (age < 5) return tailText(lang, "Updated just now", "刚刚更新", "剛剛更新");
    const span = formatChatTaskSpan(age, lang);
    return tailText(lang, `Updated ${span} ago`, `${span}前更新`, `${span}前更新`);
}

/** Warning line once a running task has gone quiet for at least the stale window. */
export function chatTaskStaleLabel(updatedAtUnix: number | undefined, nowMs: number, lang: string): string {
    const age = chatTaskUpdateAgeSeconds(updatedAtUnix, nowMs);
    if (age === null || age < CHAT_TASK_STALE_AFTER_SECONDS) return "";
    const minutes = Math.max(1, Math.floor(age / 60));
    return tailText(
        lang,
        `No new activity for ${minutes} min`,
        `已 ${minutes} 分钟没有新动态`,
        `已 ${minutes} 分鐘沒有新動態`,
    );
}

/** Local wall-clock time; drops seconds and adds the date for earlier days. */
export function formatChatTaskClockTime(unixSeconds: number | undefined, nowMs: number): string {
    const unix = toUnixSeconds(unixSeconds);
    if (unix === null) return "";
    const date = new Date(unix * 1000);
    const now = new Date(nowMs);
    const pad = (value: number) => String(value).padStart(2, "0");
    const hourMin = `${pad(date.getHours())}:${pad(date.getMinutes())}`;
    const sameDay = date.getFullYear() === now.getFullYear() && date.getMonth() === now.getMonth() && date.getDate() === now.getDate();
    if (sameDay) return `${hourMin}:${pad(date.getSeconds())}`;
    return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${hourMin}`;
}

const OPEN_PROBLEMS_FILLER = new Set(["", "无", "無", "none"]);

/** The stored PROGRESS.md filler ("无") is not a real open issue. */
export function meaningfulChatTaskOpenProblems(value: string | undefined): string {
    const text = String(value || "").trim();
    if (OPEN_PROBLEMS_FILLER.has(text.toLowerCase())) return "";
    return text;
}

// One shared one-second timer for every live card/chip: the card and the tray
// then tick on the same timestamp and one task never mounts two intervals.
const chatTaskClockListeners = new Set<(nowMs: number) => void>();
let stopChatTaskClock: (() => void) | null = null;

function stopChatTaskClockIfIdle(): void {
    if (chatTaskClockListeners.size > 0 || stopChatTaskClock === null) return;
    stopChatTaskClock();
    stopChatTaskClock = null;
}

/** One-second clock for live cards/chips so "x 前更新" ages even when no event arrives. */
export function useChatTaskClock(enabled: boolean): number {
    const [nowMs, setNowMs] = useState(() => Date.now());
    useEffect(() => {
        if (!enabled) return;
        setNowMs(Date.now());
        const listener = (now: number) => setNowMs(now);
        chatTaskClockListeners.add(listener);
        if (stopChatTaskClock === null) {
            stopChatTaskClock = startVisibleInterval(() => {
                const now = Date.now();
                chatTaskClockListeners.forEach((notify) => notify(now));
            }, 1000);
        }
        return () => {
            chatTaskClockListeners.delete(listener);
            stopChatTaskClockIfIdle();
        };
    }, [enabled]);
    return nowMs;
}
