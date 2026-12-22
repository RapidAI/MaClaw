import { memo, useState } from "react";
import type { CSSProperties } from "react";
import type { ChatTaskView } from "./chatTaskModel";
import { chatTaskDisplayTitle, chatTaskStatusTone, chatTaskTerminal, chatTaskToneColor, formatChatTaskFailure } from "./chatTaskModel";
import type { ChatTaskTone } from "./chatTaskModel";
import type { Theme } from "./aiAssistantPanelTheme";
import { AssistantInputIcon } from "./aiAssistantPanelTheme";
import type { AssistantInputIconName } from "./aiAssistantPanelTheme";
import { tailText } from "../../i18n/mnTail";
import {
    chatTaskElapsedLabel,
    chatTaskIsStale,
    chatTaskStaleLabel,
    chatTaskUpdatedAgeLabel,
    formatChatTaskClockTime,
    meaningfulChatTaskOpenProblems,
    parseTaskProgress,
    useChatTaskClock,
} from "./chatTaskStatus";

function emitChatTaskAction(action: "resume" | "cancel" | "steer" | "answer", taskId: string, text = "") {
    window.dispatchEvent(new CustomEvent("ai-chat-task-action", { detail: { action, taskId, text } }));
}

function statusLabel(status: string, lang: string): string {
    switch (status) {
        case "queued": return tailText(lang, "Queued", "排队");
        case "running": return tailText(lang, "Running", "进行中");
        case "needs_input": return tailText(lang, "Needs your answer", "等待你的回答");
        case "done": return tailText(lang, "Done", "完成");
        case "failed": return tailText(lang, "Failed", "失败");
        case "canceled": return tailText(lang, "Canceled", "已取消");
        case "interrupted": return tailText(lang, "Was running", "上次中断");
        default: return status;
    }
}

function statusIconName(status: string): AssistantInputIconName {
    switch (status) {
        case "queued": return "layers";
        case "running": return "play";
        case "needs_input": return "helpCircle";
        case "done": return "shieldCheck";
        case "failed": return "alertTriangle";
        case "canceled": return "stop";
        case "interrupted": return "pause";
        default: return "layers";
    }
}

const MONO_FONT = "Consolas, 'SFMono-Regular', Menlo, monospace";

function baseName(path: string): string {
    return path.split(/[\\/]/).pop() || path;
}

function ChevronIcon({ open }: { open: boolean }) {
    return (
        <svg
            width="12"
            height="12"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2.4"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            focusable="false"
            className="chat-task-chevron"
            data-open={open ? "true" : undefined}
        >
            <path d="m9 6 6 6-6 6" />
        </svg>
    );
}

const styles = {
    card(theme: Theme, tone: ChatTaskTone, stale: boolean): CSSProperties {
        const toneColor = chatTaskToneColor(theme, stale ? "attention" : tone);
        const border = stale || tone === "attention" || tone === "bad"
            ? "color-mix(in srgb, " + toneColor + " 32%, " + theme.inputBarBorder + ")"
            : theme.inputBarBorder;
        const tint = stale || tone === "attention" ? 6 : tone === "bad" ? 4 : 3;
        return {
            margin: "12px 0",
            maxWidth: 620,
            border: "1px solid " + border,
            borderRadius: 16,
            background: "linear-gradient(180deg, color-mix(in srgb, " + toneColor + " " + tint + "%, " + theme.fieldBg + ") 0px, " + theme.fieldBg + " 88px)",
            boxShadow: theme.isDark
                ? "inset 0 1px 0 rgba(255, 255, 255, 0.04)"
                : "0 1px 2px rgba(15, 23, 42, 0.04), 0 12px 28px -20px rgba(15, 23, 42, 0.32)",
            padding: "14px 16px",
            color: theme.text,
        };
    },
    headerRow: {
        display: "flex",
        justifyContent: "space-between",
        alignItems: "center",
        gap: 8,
    } satisfies CSSProperties,
    headGroup: {
        display: "inline-flex",
        alignItems: "center",
        gap: 9,
        minWidth: 0,
    } satisfies CSSProperties,
    iconBadge(theme: Theme, tone: ChatTaskTone, stale: boolean): CSSProperties {
        const color = chatTaskToneColor(theme, stale ? "attention" : tone);
        return {
            width: 26,
            height: 26,
            borderRadius: 8,
            display: "inline-flex",
            alignItems: "center",
            justifyContent: "center",
            flexShrink: 0,
            color,
            background: "color-mix(in srgb, " + color + " 11%, transparent)",
            boxShadow: "inset 0 0 0 1px color-mix(in srgb, " + color + " 22%, transparent)",
        };
    },
    kicker(theme: Theme): CSSProperties {
        return {
            fontSize: 11,
            fontWeight: 600,
            letterSpacing: "0.08em",
            textTransform: "uppercase",
            color: theme.textMuted,
        };
    },
    pill(theme: Theme, tone: ChatTaskTone, stale: boolean): CSSProperties {
        const color = chatTaskToneColor(theme, stale ? "attention" : tone);
        return {
            display: "inline-flex",
            alignItems: "center",
            gap: 6,
            borderRadius: 999,
            padding: "3px 10px",
            fontSize: 11.5,
            fontWeight: 600,
            lineHeight: 1.4,
            color,
            background: "color-mix(in srgb, " + color + " 11%, transparent)",
            boxShadow: "inset 0 0 0 1px color-mix(in srgb, " + color + " 20%, transparent)",
            whiteSpace: "nowrap",
            flexShrink: 0,
        };
    },
    dot(): CSSProperties {
        return {
            width: 6,
            height: 6,
            borderRadius: "50%",
            background: "currentColor",
            flexShrink: 0,
        };
    },
    title(theme: Theme): CSSProperties {
        return {
            marginTop: 10,
            fontSize: 14.5,
            fontWeight: 600,
            lineHeight: 1.5,
            color: theme.text,
            display: "-webkit-box",
            WebkitLineClamp: 2,
            WebkitBoxOrient: "vertical",
            overflow: "hidden",
            overflowWrap: "anywhere",
        };
    },
    spinner(color: string): CSSProperties {
        return {
            width: 13,
            height: 13,
            borderRadius: "50%",
            flexShrink: 0,
            border: "2px solid color-mix(in srgb, " + color + " 25%, transparent)",
            borderTopColor: color,
        };
    },
    statusPanel(theme: Theme, stale: boolean): CSSProperties {
        const warn = chatTaskToneColor(theme, "attention");
        return {
            marginTop: 10,
            padding: "10px 12px",
            borderRadius: 12,
            border: "1px solid " + (stale ? "color-mix(in srgb, " + warn + " 38%, transparent)" : (theme.divider || theme.inputBarBorder)),
            background: stale ? "color-mix(in srgb, " + warn + " 7%, " + theme.bg + ")" : theme.bg,
            display: "flex",
            flexDirection: "column",
            gap: 6,
            minWidth: 0,
        };
    },
    progressRow: {
        display: "flex",
        alignItems: "center",
        gap: 8,
        minWidth: 0,
    } satisfies CSSProperties,
    progressLabel(theme: Theme, stale: boolean): CSSProperties {
        return {
            flex: "1 1 auto",
            minWidth: 0,
            fontSize: 12.5,
            fontWeight: 600,
            lineHeight: 1.45,
            color: stale ? chatTaskToneColor(theme, "attention") : theme.text,
            overflow: "hidden",
            textOverflow: "ellipsis",
            whiteSpace: "nowrap",
        };
    },
    toolChip(theme: Theme): CSSProperties {
        return {
            flexShrink: 0,
            fontFamily: MONO_FONT,
            fontSize: 11,
            lineHeight: "18px",
            padding: "0 7px",
            borderRadius: 6,
            border: "1px solid " + theme.inputBarBorder,
            background: theme.codeBg || theme.fieldBg,
            color: theme.codeText || theme.text,
            whiteSpace: "nowrap",
        };
    },
    progressDetail(theme: Theme): CSSProperties {
        return {
            fontFamily: MONO_FONT,
            fontSize: 11,
            color: theme.textMuted,
            whiteSpace: "nowrap",
            overflow: "hidden",
            textOverflow: "ellipsis",
        };
    },
    livenessRow(theme: Theme, stale: boolean): CSSProperties {
        return {
            display: "flex",
            flexWrap: "wrap",
            alignItems: "center",
            gap: "4px 8px",
            fontSize: 11.5,
            lineHeight: 1.5,
            color: stale ? chatTaskToneColor(theme, "attention") : theme.textMuted,
        };
    },
    livenessItem: {
        display: "inline-flex",
        alignItems: "center",
        gap: 5,
        whiteSpace: "nowrap",
    } satisfies CSSProperties,
    metaDot: {
        opacity: 0.55,
    } satisfies CSSProperties,
    staleBadge(theme: Theme): CSSProperties {
        const warn = chatTaskToneColor(theme, "attention");
        return {
            display: "inline-flex",
            alignItems: "center",
            gap: 4,
            borderRadius: 6,
            padding: "1px 7px",
            fontSize: 11,
            fontWeight: 600,
            lineHeight: 1.55,
            color: warn,
            background: "color-mix(in srgb, " + warn + " 12%, transparent)",
            boxShadow: "inset 0 0 0 1px color-mix(in srgb, " + warn + " 26%, transparent)",
            whiteSpace: "nowrap",
        };
    },
    detailsToggle(theme: Theme): CSSProperties {
        return {
            marginTop: 8,
            marginLeft: -6,
            display: "inline-flex",
            alignItems: "center",
            gap: 4,
            border: "none",
            borderRadius: 8,
            color: theme.textMuted,
            padding: "4px 8px",
            fontSize: 12,
            fontWeight: 600,
            cursor: "pointer",
        };
    },
    detailPanel(theme: Theme): CSSProperties {
        return {
            marginTop: 6,
            padding: "10px 12px",
            borderRadius: 12,
            border: "1px solid " + theme.inputBarBorder,
            background: theme.bg,
            display: "flex",
            flexDirection: "column",
            gap: 8,
            fontSize: 12,
            lineHeight: 1.5,
        };
    },
    detailRow: {
        display: "flex",
        alignItems: "flex-start",
        gap: 10,
        minWidth: 0,
    } satisfies CSSProperties,
    detailLabel(theme: Theme): CSSProperties {
        return {
            flexShrink: 0,
            width: 56,
            paddingTop: 1,
            color: theme.textMuted,
            fontSize: 11.5,
            fontWeight: 500,
        };
    },
    detailValue(theme: Theme): CSSProperties {
        return {
            flex: 1,
            minWidth: 0,
            color: theme.text,
            fontSize: 12.5,
            whiteSpace: "pre-wrap",
            overflowWrap: "anywhere",
            display: "-webkit-box",
            WebkitLineClamp: 6,
            WebkitBoxOrient: "vertical",
            overflow: "hidden",
        };
    },
    detailMeta(theme: Theme): CSSProperties {
        return {
            display: "flex",
            flexWrap: "wrap",
            gap: "4px 14px",
            paddingTop: 8,
            borderTop: "1px solid " + (theme.divider || theme.inputBarBorder),
            color: theme.textMuted,
            fontSize: 11.5,
        };
    },
    detailPath(theme: Theme): CSSProperties {
        return {
            fontFamily: MONO_FONT,
            fontSize: 11,
            color: theme.textMuted,
            background: theme.fieldBg,
            borderRadius: 6,
            padding: "4px 8px",
            overflowWrap: "anywhere",
        };
    },
    question(theme: Theme, color: string): CSSProperties {
        return {
            marginTop: 10,
            padding: "9px 12px",
            borderRadius: 10,
            borderLeft: "3px solid " + color,
            background: "color-mix(in srgb, " + color + " 8%, " + theme.bg + ")",
            fontSize: 13,
            lineHeight: 1.55,
            whiteSpace: "pre-line",
        };
    },
    errorBlock(theme: Theme): CSSProperties {
        return {
            marginTop: 10,
            padding: "9px 12px",
            borderRadius: 10,
            background: theme.errorBg,
            color: theme.errorText,
            fontSize: 12.5,
            lineHeight: 1.55,
            whiteSpace: "pre-line",
        };
    },
    mutedNote(theme: Theme): CSSProperties {
        return {
            marginTop: 8,
            padding: "8px 10px",
            borderRadius: 10,
            border: "1px solid " + (theme.divider || theme.inputBarBorder),
            background: theme.bg,
            fontSize: 12,
            lineHeight: 1.5,
            color: theme.textMuted,
            display: "-webkit-box",
            WebkitLineClamp: 3,
            WebkitBoxOrient: "vertical",
            overflow: "hidden",
            overflowWrap: "anywhere",
        };
    },
    artifactRow: {
        marginTop: 10,
        display: "flex",
        flexWrap: "wrap",
        gap: 6,
    } satisfies CSSProperties,
    artifactChip(theme: Theme): CSSProperties {
        return {
            display: "inline-flex",
            alignItems: "center",
            gap: 5,
            maxWidth: "100%",
            borderRadius: 8,
            border: "1px solid " + theme.inputBarBorder,
            background: theme.bg,
            padding: "3px 9px",
            fontFamily: MONO_FONT,
            fontSize: 11,
            color: theme.text,
            whiteSpace: "nowrap",
            overflow: "hidden",
            textOverflow: "ellipsis",
        };
    },
    footer(theme: Theme): CSSProperties {
        return {
            marginTop: 12,
            paddingTop: 12,
            borderTop: "1px solid " + (theme.divider || theme.inputBarBorder),
            display: "flex",
            alignItems: "center",
            gap: 8,
        };
    },
    footerInput(theme: Theme, waiting: boolean, color: string): CSSProperties {
        return {
            flex: 1,
            minWidth: 0,
            height: 34,
            borderRadius: 10,
            border: "1px solid " + (waiting ? "color-mix(in srgb, " + color + " 45%, transparent)" : theme.inputBarBorder),
            background: theme.bg,
            color: theme.text,
            padding: "0 12px",
            fontSize: 12.5,
            boxSizing: "border-box",
        };
    },
    ghostBtn(theme: Theme): CSSProperties {
        return {
            flexShrink: 0,
            height: 34,
            borderRadius: 10,
            border: "1px solid " + theme.inputBarBorder,
            background: "transparent",
            color: theme.textMuted,
            padding: "0 12px",
            fontSize: 12.5,
            fontWeight: 600,
            cursor: "pointer",
        };
    },
    outlineBtn(theme: Theme): CSSProperties {
        const accent = theme.btnColor || "#2563eb";
        return {
            flexShrink: 0,
            height: 34,
            borderRadius: 10,
            border: "1px solid color-mix(in srgb, " + accent + " 38%, transparent)",
            background: "color-mix(in srgb, " + accent + " 10%, transparent)",
            color: accent,
            padding: "0 12px",
            fontSize: 12.5,
            fontWeight: 600,
            cursor: "pointer",
        };
    },
};

function TaskDetailRow({ label, value, theme }: { label: string; value: string; theme: Theme }) {
    return (
        <div style={styles.detailRow}>
            <span style={styles.detailLabel(theme)}>{label}</span>
            <span style={styles.detailValue(theme)} title={value}>{value}</span>
        </div>
    );
}

export const ChatTaskCard = memo(function ChatTaskCard({ task, theme, lang }: { task: ChatTaskView; theme: Theme; lang: string }) {
    const [draft, setDraft] = useState("");
    const [detailsOpen, setDetailsOpen] = useState(false);
    const interrupted = task.status === "interrupted";
    const open = !chatTaskTerminal(task.status) || interrupted;
    const waiting = task.status === "needs_input";
    const tone = chatTaskStatusTone(task.status);
    const color = chatTaskToneColor(theme, tone);
    const displayTitle = chatTaskDisplayTitle(task) || tailText(lang, "This work", "这项工作");
    const live = task.status === "running" || task.status === "queued";
    const running = task.status === "running";
    const nowMs = useChatTaskClock(running);
    const stale = running && chatTaskIsStale(task.updatedAtUnix, nowMs);
    const progressColor = stale ? chatTaskToneColor(theme, "attention") : color;
    const progress = live && task.progress ? parseTaskProgress(task.progress, lang) : null;
    const elapsedLabel = running ? chatTaskElapsedLabel(task.createdAtUnix, nowMs, lang) : "";
    const ageLabel = running ? chatTaskUpdatedAgeLabel(task.updatedAtUnix, nowMs, lang) : "";
    const staleLabel = stale ? chatTaskStaleLabel(task.updatedAtUnix, nowMs, lang) : "";
    const hasLiveness = running && !!(elapsedLabel || ageLabel || staleLabel);
    const hasStatusPanel = !!(hasLiveness || (progress && (progress.label || progress.detail)));
    const whereWeAre = String(task.whereWeAre || "").trim();
    const nextStep = String(task.nextStep || "").trim();
    const openProblems = meaningfulChatTaskOpenProblems(task.openProblems);
    const startedAt = formatChatTaskClockTime(task.createdAtUnix, nowMs);
    const updatedAt = formatChatTaskClockTime(task.updatedAtUnix, nowMs);
    const hasDetails = !!(whereWeAre || nextStep || openProblems || task.progressPath || startedAt || updatedAt);
    const detailsPanelId = "chat-task-details-panel-" + task.id;
    return (
        <div
            data-testid={"chat-task-card-" + task.id}
            data-status={task.status}
            data-stale={stale ? "true" : undefined}
            style={styles.card(theme, tone, stale)}
        >
            <div style={styles.headerRow}>
                <span style={styles.headGroup}>
                    <span style={styles.iconBadge(theme, tone, stale)}>
                        <AssistantInputIcon name={statusIconName(task.status)} size={14} />
                    </span>
                    <span style={styles.kicker(theme)}>{tailText(lang, "Background task", "后台任务")}</span>
                </span>
                <span style={styles.pill(theme, tone, stale)}>
                    <span className={live && !stale ? "chat-task-dot-live" : undefined} style={styles.dot()} />
                    {statusLabel(task.status, lang)}
                </span>
            </div>
            <div style={styles.title(theme)} title={task.title || displayTitle}>{displayTitle}</div>
            {task.status === "interrupted" && (
                <div style={styles.mutedNote(theme)}>
                    {task.progress || tailText(lang, "This was still running when the app stopped. It was not resumed.", "上次退出时这个任务还在跑，没有自动重开。")}
                </div>
            )}
            {waiting && task.question && <div style={styles.question(theme, color)}>{task.question}</div>}
            {hasStatusPanel && (
                <div style={styles.statusPanel(theme, stale)}>
                    {progress && progress.label && (
                        <div style={styles.progressRow}>
                            <span className={stale ? undefined : "chat-task-spin"} style={styles.spinner(progressColor)} />
                            <span style={styles.progressLabel(theme, stale)}>{progress.label}</span>
                            {progress.tool && <span style={styles.toolChip(theme)}>{progress.tool}</span>}
                        </div>
                    )}
                    {progress && progress.detail && <div style={styles.progressDetail(theme)} title={progress.detail}>{progress.detail}</div>}
                    {hasLiveness && (
                        <div
                            data-testid={"chat-task-liveness-" + task.id}
                            data-stale={stale ? "true" : undefined}
                            style={styles.livenessRow(theme, stale)}
                        >
                            {elapsedLabel && <span style={styles.livenessItem}>{elapsedLabel}</span>}
                            {stale && staleLabel ? (
                                <span style={styles.staleBadge(theme)}>
                                    <AssistantInputIcon name="alertTriangle" size={11} />
                                    {staleLabel}
                                </span>
                            ) : (
                                ageLabel && (
                                    <>
                                        {elapsedLabel && <span aria-hidden="true" style={styles.metaDot}>·</span>}
                                        <span style={styles.livenessItem}>{ageLabel}</span>
                                    </>
                                )
                            )}
                        </div>
                    )}
                </div>
            )}
            {open && hasDetails && (
                <button
                    type="button"
                    className="chat-task-ghost"
                    aria-expanded={detailsOpen}
                    aria-controls={detailsPanelId}
                    data-testid={"chat-task-details-toggle-" + task.id}
                    onClick={() => setDetailsOpen(value => !value)}
                    style={styles.detailsToggle(theme)}
                >
                    <ChevronIcon open={detailsOpen} />
                    {detailsOpen
                        ? tailText(lang, "Hide details", "收起详情", "收起詳情")
                        : tailText(lang, "Details", "查看详情", "查看詳情")}
                </button>
            )}
            {open && detailsOpen && hasDetails && (
                <div id={detailsPanelId} data-testid={"chat-task-details-" + task.id} style={styles.detailPanel(theme)}>
                    {whereWeAre && <TaskDetailRow label={tailText(lang, "Current step", "当前步骤", "目前步驟")} value={whereWeAre} theme={theme} />}
                    {nextStep && <TaskDetailRow label={tailText(lang, "Next step", "下一步", "下一步")} value={nextStep} theme={theme} />}
                    {openProblems && <TaskDetailRow label={tailText(lang, "Open issues", "待解决", "待解決")} value={openProblems} theme={theme} />}
                    {(startedAt || updatedAt) && (
                        <div style={styles.detailMeta(theme)}>
                            {startedAt && <span>{tailText(lang, "Started", "开始", "開始")} {startedAt}</span>}
                            {updatedAt && <span>{tailText(lang, "Last update", "最近更新", "最近更新")} {updatedAt}</span>}
                        </div>
                    )}
                    {task.progressPath && (
                        <div data-testid={"chat-task-progress-path-" + task.id} style={styles.detailPath(theme)} title={task.progressPath}>
                            {tailText(lang, "Progress file", "进度记录", "進度記錄")}：{task.progressPath}
                        </div>
                    )}
                </div>
            )}
            {task.error && task.status === "failed" && <div style={styles.errorBlock(theme)}>{formatChatTaskFailure(task.error, lang)}</div>}
            {!!task.artifactPaths?.length && (
                <div style={styles.artifactRow}>
                    {task.artifactPaths.map(path => (
                        <span key={path} style={styles.artifactChip(theme)} title={path}>{baseName(path)}</span>
                    ))}
                </div>
            )}
            {open && (
                <div style={styles.footer(theme)}>
                    <input
                        className="chat-task-input"
                        aria-label={waiting ? tailText(lang, "Answer", "回答") : tailText(lang, "Add a note", "补充")}
                        value={draft}
                        onChange={event => setDraft(event.target.value)}
                        onKeyDown={event => {
                            if (event.key !== "Enter" || event.shiftKey) return;
                            event.preventDefault();
                            const text = draft.trim();
                            if (!text) return;
                            emitChatTaskAction(waiting ? "answer" : interrupted ? "resume" : "steer", task.id, text);
                            setDraft("");
                        }}
                        placeholder={waiting ? tailText(lang, "Answer to continue", "回答后继续") : tailText(lang, "Add to this work", "补充后接着做")}
                        style={styles.footerInput(theme, waiting, color)}
                    />
                    {interrupted && (
                        <button
                            type="button"
                            className="chat-task-soft-primary"
                            onClick={() => {
                                emitChatTaskAction("resume", task.id, draft.trim());
                                setDraft("");
                            }}
                            style={styles.outlineBtn(theme)}
                        >
                            {tailText(lang, "Resume task", "继续任务")}
                        </button>
                    )}
                    <button
                        type="button"
                        className="chat-task-ghost"
                        onClick={() => emitChatTaskAction("cancel", task.id)}
                        style={styles.ghostBtn(theme)}
                    >
                        {tailText(lang, "Cancel", "取消")}
                    </button>
                </div>
            )}
        </div>
    );
});
