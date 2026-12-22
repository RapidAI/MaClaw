import { memo, useMemo, type CSSProperties } from "react";
import type { ChatTaskView } from "./chatTaskModel";
import { chatTaskDisplayTitle, chatTaskStatusTone, chatTaskTerminal, chatTaskToneColor } from "./chatTaskModel";
import type { Theme } from "./aiAssistantPanelTheme";
import { tailText } from "../../i18n/mnTail";
import {
    chatTaskIsStale,
    chatTaskStaleLabel,
    chatTaskUpdatedAgeLabel,
    parseTaskProgress,
    useChatTaskClock,
} from "./chatTaskStatus";

const styles = {
    tray(theme: Theme): CSSProperties {
        return {
            flexShrink: 0,
            display: "flex",
            flexDirection: "column",
            gap: 6,
            padding: "8px 10px 0",
            background: theme.bg,
            borderTop: `1px solid ${theme.divider}`,
        };
    },
    topRow: {
        display: "flex",
        justifyContent: "space-between",
        alignItems: "center",
        gap: 8,
    } satisfies CSSProperties,
    countLabel(theme: Theme): CSSProperties {
        return {
            display: "inline-flex",
            alignItems: "center",
            gap: 7,
            fontSize: 12,
            fontWeight: 600,
            color: theme.textMuted,
        };
    },
    countDot(theme: Theme, stale = false): CSSProperties {
        return {
            width: 7,
            height: 7,
            borderRadius: "50%",
            background: chatTaskToneColor(theme, stale ? "attention" : "accent"),
            flexShrink: 0,
        };
    },
    chipRow: {
        display: "flex",
        flexWrap: "wrap",
        gap: 6,
    } satisfies CSSProperties,
    chip(theme: Theme, stale = false): CSSProperties {
        const staleColor = chatTaskToneColor(theme, "attention");
        return {
            display: "inline-flex",
            alignItems: "center",
            gap: 6,
            borderRadius: 999,
            border: `1px solid ${stale ? `color-mix(in srgb, ${staleColor} 45%, transparent)` : theme.inputBarBorder}`,
            background: theme.fieldBg,
            padding: "3px 5px 3px 9px",
            fontSize: 12,
            color: theme.text,
        };
    },
    chipDot(theme: Theme, status: string, stale = false): CSSProperties {
        return {
            width: 6,
            height: 6,
            borderRadius: "50%",
            background: chatTaskToneColor(theme, stale ? "attention" : chatTaskStatusTone(status)),
            flexShrink: 0,
        };
    },
    chipTitle: {
        maxWidth: 240,
        whiteSpace: "nowrap",
        overflow: "hidden",
        textOverflow: "ellipsis",
    } satisfies CSSProperties,
    chipAge(theme: Theme, stale: boolean): CSSProperties {
        return {
            fontSize: 11,
            fontWeight: stale ? 600 : 500,
            color: stale ? chatTaskToneColor(theme, "attention") : theme.textMuted,
            whiteSpace: "nowrap",
            flexShrink: 0,
        };
    },
    chipCancel(): CSSProperties {
        return {
            width: 18,
            height: 18,
            borderRadius: "50%",
            border: "none",
            fontSize: 13,
            lineHeight: 1,
            display: "inline-flex",
            alignItems: "center",
            justifyContent: "center",
            cursor: "pointer",
            flexShrink: 0,
        };
    },
    keepGoing(theme: Theme): CSSProperties {
        return {
            borderRadius: 999,
            color: theme.btnColor || "var(--theme-primary)",
            padding: "4px 12px",
            fontSize: 12,
            fontWeight: 600,
        };
    },
};

function chipToneClass(status: string, stale: boolean): string | undefined {
    return status === "running" && !stale ? "chat-task-dot-live" : undefined;
}

export const ChatTaskTray = memo(function ChatTaskTray({
    tasks,
    canDispatch,
    lang,
    theme,
    onRunInBackground,
    onCancel,
}: {
    tasks: ChatTaskView[];
    canDispatch: boolean;
    lang: string;
    theme: Theme;
    onRunInBackground: () => void;
    onCancel: (taskID: string) => void;
}) {
    const { open, runningTasks } = useMemo(() => {
        const openList: ChatTaskView[] = [];
        const runningList: ChatTaskView[] = [];
        for (const task of tasks) {
            if (!chatTaskTerminal(task.status)) {
                openList.push(task);
                if (task.status === "running") runningList.push(task);
            }
        }
        return { open: openList, runningTasks: runningList };
    }, [tasks]);
    const nowMs = useChatTaskClock(runningTasks.length > 0);
    const allRunningStale = runningTasks.length > 0 && runningTasks.every(task => chatTaskIsStale(task.updatedAtUnix, nowMs));
    if (!canDispatch && open.length === 0) return null;
    return (
        <div data-testid="chat-task-tray" data-stale={allRunningStale ? "true" : undefined} style={styles.tray(theme)}>
            <div style={styles.topRow}>
                <span style={styles.countLabel(theme)}>
                    {open.length > 0 && (
                        <span
                            className={allRunningStale ? undefined : "chat-task-dot-live"}
                            style={styles.countDot(theme, allRunningStale)}
                        />
                    )}
                    {open.length > 0
                        ? tailText(lang, `${open.length} still going`, `${open.length} 项还在做`)
                        : tailText(lang, "Longer work can keep going. You can keep chatting.", "比较长的事先做着，这里可以继续聊")}
                </span>
                <button
                    type="button"
                    data-testid="run-in-background"
                    className="chat-task-primary"
                    disabled={!canDispatch}
                    onClick={onRunInBackground}
                    style={styles.keepGoing(theme)}
                >
                    {tailText(lang, "Keep this going", "先做着")}
                </button>
            </div>
            {open.length > 0 && (
                <div style={styles.chipRow}>
                    {open.map(task => {
                        const title = chatTaskDisplayTitle(task) || tailText(lang, "This work", "这项工作");
                        const running = task.status === "running";
                        const stale = running && chatTaskIsStale(task.updatedAtUnix, nowMs);
                        const ageLabel = running ? chatTaskUpdatedAgeLabel(task.updatedAtUnix, nowMs, lang) : "";
                        const staleLabel = stale ? chatTaskStaleLabel(task.updatedAtUnix, nowMs, lang) : "";
                        const statusText = stale ? staleLabel : ageLabel;
                        const progressLabel = running && task.progress ? parseTaskProgress(task.progress, lang).label : "";
                        const tooltip = [task.title || title, progressLabel, statusText].filter(Boolean).join(" · ");
                        return (
                            <span
                                key={task.id}
                                data-testid={`chat-task-tray-${task.id}`}
                                data-stale={stale ? "true" : undefined}
                                style={styles.chip(theme, stale)}
                                title={tooltip}
                            >
                                <span className={chipToneClass(task.status, stale)} style={styles.chipDot(theme, task.status, stale)} />
                                <span style={styles.chipTitle}>{title}</span>
                                {statusText && <span style={styles.chipAge(theme, stale)}>{statusText}</span>}
                                <button
                                    type="button"
                                    className="chat-task-chip-x"
                                    aria-label={tailText(lang, "Cancel", "取消")}
                                    title={tailText(lang, "Cancel", "取消")}
                                    onClick={() => onCancel(task.id)}
                                    style={styles.chipCancel()}
                                >
                                    ×
                                </button>
                            </span>
                        );
                    })}
                </div>
            )}
        </div>
    );
});
