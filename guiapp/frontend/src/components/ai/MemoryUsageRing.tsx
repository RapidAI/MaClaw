import { memo, useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { Theme } from "./aiAssistantPanelTheme";
import { intlLocale, localizeText } from "../../i18n";
import { Z } from "../ui/zIndex";
import { getWailsAppModule } from "../../utils/wailsAppModule";
import { startVisibleInterval } from "../../utils/visibleInterval";
import { EventsOn } from "../../../wailsjs/runtime";
import { tailText } from "../../i18n/mnTail"

interface MemoryUsageRingProps {
    theme: Theme;
    themeMode: "light" | "dark";
    lang: string;
    size?: number;
}

interface MemoryStatusCategory {
    category: string;
    count: number;
    percent: number;
}

interface MemoryStatus {
    total_entries: number;
    max_capacity: number;
    capacity_percent: number;
    recallable_entries?: number;
    task_management_entries?: number;
    dormant_entries?: number;
    superseded_entries?: number;
    invalid_entries?: number;
    archived_entries?: number;
    stale_entries?: number;
    pinned_entries?: number;
    embedder_active?: boolean;
    oldest_entry?: string;
    newest_entry?: string;
    categories?: MemoryStatusCategory[];
}

// Cached reference to the Wails binding — resolved once, reused thereafter.
let cachedGetMemoryStatus: (() => Promise<any>) | null = null;

async function resolveGetMemoryStatus(): Promise<(() => Promise<any>) | null> {
    if (cachedGetMemoryStatus) return cachedGetMemoryStatus;
    try {
        const mod = await getWailsAppModule();
        cachedGetMemoryStatus = mod.GetMemoryStatus;
        return cachedGetMemoryStatus;
    } catch {
        return null;
    }
}

const CARD_WIDTH = 320;
const CARD_CLOSE_GRACE_MS = 150;
/** Hover-open refreshes are throttled: the ring already polls every 60s, and a
 *  reader sweeping across the toolbar must not turn into a burst of backend
 *  health reports. */
const MEMORY_STATUS_MIN_REFRESH_MS = 3_000;

/** One row per backend category id: display labels plus the swatch that keeps
 *  a category's identity stable across renders and themes. Unknown ids fall
 *  back to the raw id (label) and the shared neutral (swatch). */
const MEMORY_CATEGORY_META: Record<string, { en: string; zhHans: string; zhHant: string; swatch: string }> = {
    self_identity: { en: "Self identity", zhHans: "自我认知", zhHant: "自我認知", swatch: "#2f5f98" },
    user_fact: { en: "User facts", zhHans: "用户事实", zhHant: "使用者事實", swatch: "#4f7f6f" },
    preference: { en: "Preferences", zhHans: "偏好设置", zhHant: "偏好設定", swatch: "#64748b" },
    project_knowledge: { en: "Project knowledge", zhHans: "项目知识", zhHant: "專案知識", swatch: "#183b63" },
    instruction: { en: "Instructions", zhHans: "指令", zhHant: "指令", swatch: "#5b7898" },
    conversation_summary: { en: "Conversation summaries", zhHans: "对话摘要", zhHant: "對話摘要", swatch: "#8aa4bf" },
    session_checkpoint: { en: "Session checkpoints", zhHans: "会话检查点", zhHant: "工作階段檢查點", swatch: "#526579" },
    task_artifact: { en: "Task artifacts", zhHans: "任务产出物", zhHant: "任務產出物", swatch: "#7f8da1" },
    profile: { en: "Profile", zhHans: "用户画像", zhHant: "使用者畫像", swatch: "#3f5872" },
    user: { en: "User info", zhHans: "用户信息", zhHant: "使用者資訊", swatch: "#6b8baa" },
    feedback: { en: "Feedback", zhHans: "反馈", zhHant: "回饋", swatch: "#789185" },
    project: { en: "Project", zhHans: "项目", zhHant: "專案", swatch: "#94a3b8" },
    reference: { en: "References", zhHans: "引用", zhHant: "引用", swatch: "#b7c5d4" },
};

function memoryCategoryLabel(category: string, lang: string): string {
    const key = String(category || "").trim();
    const known = MEMORY_CATEGORY_META[key];
    if (!known) return key || localizeText(lang, "Uncategorized", "未分类", "未分類");
    return localizeText(lang, known.en, known.zhHans, known.zhHant);
}

function categorySwatch(category: string, themeMode: "light" | "dark"): string {
    const known = MEMORY_CATEGORY_META[String(category || "").trim()];
    if (known) return known.swatch;
    return themeMode === "dark" ? "#94a3b8" : "#64748b";
}

/** Compact percentage for composition rows: one decimal under 10%, integers above. */
function formatSharePercent(value: number): string {
    if (!Number.isFinite(value) || value <= 0) return "0";
    if (value >= 10) return String(Math.round(value));
    const rounded = Math.round(value * 10) / 10;
    return rounded === 0 ? "<0.1" : String(rounded);
}

const MEMORY_RING_DATE_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

function formatMemoryDate(iso: string | undefined, lang: string): string {
    const value = String(iso || "").trim();
    if (!value) return "";
    try {
        const date = new Date(value);
        if (Number.isNaN(date.getTime())) return "";
        // Minute precision is all a composition card needs; seconds are noise.
        const locale = intlLocale(lang);
        let formatter = MEMORY_RING_DATE_FORMATTERS.get(locale);
        if (!formatter) {
            formatter = new Intl.DateTimeFormat(locale, {
                year: "numeric",
                month: "numeric",
                day: "numeric",
                hour: "2-digit",
                minute: "2-digit",
            });
            MEMORY_RING_DATE_FORMATTERS.set(locale, formatter);
        }
        return formatter.format(date);
    } catch {
        return "";
    }
}

interface CardPosition {
    right: number;
    bottom: number;
    maxHeight: number;
}

/** Theme attributes for the portal: the card lives outside #App, so it must
 *  carry the theme root's attributes itself (same fix as the OnboardingWizard
 *  portal) — otherwise a dark window paints a white card with light-theme
 *  fallbacks. */
interface ThemeScope {
    theme: string;
    darkScheme?: string;
    lightScheme?: string;
}

function readThemeScope(host: HTMLElement | null, themeMode: "light" | "dark"): ThemeScope {
    const root = host?.closest("[data-ai-theme]");
    return {
        theme: root?.getAttribute("data-ai-theme") || themeMode,
        darkScheme: root?.getAttribute("data-ai-dark-scheme") || undefined,
        lightScheme: root?.getAttribute("data-ai-light-scheme") || undefined,
    };
}

function categoriesEqual(a?: MemoryStatusCategory[], b?: MemoryStatusCategory[]): boolean {
    const la = a?.length ?? 0;
    const lb = b?.length ?? 0;
    if (la !== lb) return false;
    for (let i = 0; i < la; i++) {
        if (a![i].category !== b![i].category || a![i].count !== b![i].count) return false;
    }
    return true;
}

/**
 * A tiny SVG ring chart showing memory usage percentage.
 * Self-contained: fetches data from the Wails binding on mount and every 60s.
 * Hovering it opens a composition card (capacity, lifecycle states, categories);
 * the card is portaled to <body> because the composer clips overflow.
 */
export const MemoryUsageRing = memo(function MemoryUsageRing({ theme: t, themeMode, lang, size = 22 }: MemoryUsageRingProps) {
    const [status, setStatus] = useState<MemoryStatus | null>(null);
    const [cardOpen, setCardOpen] = useState(false);
    const [cardPos, setCardPos] = useState<CardPosition | null>(null);
    const hostRef = useRef<HTMLSpanElement>(null);
    const mountedRef = useRef(true);
    const closeTimerRef = useRef<number | null>(null);
    const lastFetchAtRef = useRef(0);

    const fetchStatus = useCallback(async (force = false) => {
        if (!force && Date.now() - lastFetchAtRef.current < MEMORY_STATUS_MIN_REFRESH_MS) return;
        lastFetchAtRef.current = Date.now();
        const fn = await resolveGetMemoryStatus();
        if (!fn || !mountedRef.current) return;
        try {
            const result = await fn();
            if (mountedRef.current && result && typeof result.capacity_percent === "number") {
                const next = result as MemoryStatus;
                setStatus((prev) => {
                    if (prev
                        && prev.capacity_percent === next.capacity_percent
                        && prev.total_entries === next.total_entries
                        && prev.max_capacity === next.max_capacity
                        && prev.recallable_entries === next.recallable_entries
                        && prev.task_management_entries === next.task_management_entries
                        && prev.dormant_entries === next.dormant_entries
                        && prev.archived_entries === next.archived_entries
                        && prev.stale_entries === next.stale_entries
                        && prev.pinned_entries === next.pinned_entries
                        && prev.embedder_active === next.embedder_active
                        && prev.newest_entry === next.newest_entry
                        && prev.oldest_entry === next.oldest_entry
                        && categoriesEqual(prev.categories, next.categories)) {
                        return prev;
                    }
                    return next;
                });
            }
        } catch {
            // Silently ignore — ring stays hidden or shows last known state
        }
    }, []);

    useEffect(() => {
        mountedRef.current = true;
        void fetchStatus(true);
        const stopPolling = startVisibleInterval(() => {
            void fetchStatus(true);
        }, 60_000);
        const onMemoryMutated = () => {
            if (mountedRef.current) void fetchStatus(true);
        };
        const unsubCompressed = EventsOn("memory:compressed", onMemoryMutated);
        const unsubPipeline = EventsOn("memory:pipeline_completed", onMemoryMutated);
        return () => {
            mountedRef.current = false;
            stopPolling();
            if (typeof unsubCompressed === "function") unsubCompressed();
            if (typeof unsubPipeline === "function") unsubPipeline();
        };
    }, [fetchStatus]);

    const cancelPendingClose = useCallback(() => {
        if (closeTimerRef.current !== null) {
            window.clearTimeout(closeTimerRef.current);
            closeTimerRef.current = null;
        }
    }, []);

    const scheduleClose = useCallback(() => {
        cancelPendingClose();
        closeTimerRef.current = window.setTimeout(() => {
            closeTimerRef.current = null;
            setCardOpen(false);
        }, CARD_CLOSE_GRACE_MS);
    }, [cancelPendingClose]);

    /** Recompute the fixed anchor from the ring. Returns false when the ring
     *  has no box (panel hidden), which the resize path treats as "dismiss";
     *  the open path still anchors so a zero-box environment (tests) renders. */
    const positionCard = useCallback(() => {
        const host = hostRef.current;
        if (!host || typeof window === "undefined") return false;
        const rect = host.getBoundingClientRect();
        const right = Math.max(8, window.innerWidth - rect.right);
        const bottom = Math.max(8, window.innerHeight - rect.top + 8);
        const maxHeight = Math.max(180, rect.top - 16);
        setCardPos((prev) => {
            if (
                prev
                && Math.abs(prev.right - right) < 0.5
                && Math.abs(prev.bottom - bottom) < 0.5
                && Math.abs(prev.maxHeight - maxHeight) < 0.5
            ) {
                return prev;
            }
            return { right, bottom, maxHeight };
        });
        return rect.width > 0 && rect.height > 0;
    }, []);

    const openCard = useCallback(() => {
        cancelPendingClose();
        positionCard();
        setCardOpen(true);
        // The card is about to be read; refresh instead of trusting a sample
        // that may be up to a minute old.
        void fetchStatus();
    }, [cancelPendingClose, fetchStatus, positionCard]);

    useEffect(() => () => {
        if (closeTimerRef.current !== null) window.clearTimeout(closeTimerRef.current);
    }, []);

    useEffect(() => {
        if (!cardOpen) return;
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                cancelPendingClose();
                setCardOpen(false);
            }
        };
        // Follow the ring on resize instead of dismissing a card the reader is
        // looking at; only a vanished anchor (hidden panel) closes it.
        const onResize = () => {
            if (positionCard()) return;
            cancelPendingClose();
            setCardOpen(false);
        };
        document.addEventListener("keydown", onKeyDown);
        window.addEventListener("resize", onResize);
        return () => {
            document.removeEventListener("keydown", onKeyDown);
            window.removeEventListener("resize", onResize);
        };
    }, [cardOpen, cancelPendingClose, positionCard]);

    if (!status) return null;

    const rawPercent = Number(status.capacity_percent);
    const percent = Number.isFinite(rawPercent) ? Math.min(100, Math.max(0, rawPercent)) : 0;
    const strokeWidth = 2.5;
    const radius = (size - strokeWidth) / 2;
    const circumference = 2 * Math.PI * radius;
    const dashOffset = circumference * (1 - percent / 100);

    // Color based on usage level
    const ringColor = percent >= 90
        ? (themeMode === "dark" ? "#e07a72" : "#c43d34")  // muted red — critical
        : percent >= 70
            ? (themeMode === "dark" ? "#c7d7e8" : "#64748b")  // neutral attention
            : (themeMode === "dark" ? "#7aa89a" : "#4f7f6f"); // muted green — healthy

    const trackColor = themeMode === "dark" ? "rgba(148, 163, 184, 0.18)" : "rgba(15, 23, 42, 0.08)";

    const tooltip = tailText(lang ?? "", `Memory ${status.total_entries}/${status.max_capacity} (${Math.round(percent)}%)`, `记忆 ${status.total_entries}/${status.max_capacity} (${Math.round(percent)}%)`);

    return (
        <span
            ref={hostRef}
            data-testid="memory-usage-ring"
            aria-label={tooltip}
            onMouseEnter={openCard}
            onMouseLeave={scheduleClose}
            style={{
                display: "inline-flex",
                alignItems: "center",
                justifyContent: "center",
                width: `${size}px`,
                height: `${size}px`,
                flexShrink: 0,
                cursor: "default",
                position: "relative",
            }}
        >
            <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} className="mur-ring">
                {/* Background track */}
                <circle
                    cx={size / 2}
                    cy={size / 2}
                    r={radius}
                    fill="none"
                    stroke={trackColor}
                    strokeWidth={strokeWidth}
                />
                {/* Usage arc */}
                <circle
                    cx={size / 2}
                    cy={size / 2}
                    r={radius}
                    fill="none"
                    stroke={ringColor}
                    strokeWidth={strokeWidth}
                    strokeDasharray={circumference}
                    strokeDashoffset={dashOffset}
                    strokeLinecap="round"
                />
            </svg>
            {/* Center percentage text */}
            <span style={{
                position: "absolute",
                fontSize: `${Math.max(7, size * 0.34)}px`,
                fontWeight: 600,
                color: t.textMuted,
                lineHeight: 1,
                userSelect: "none",
                pointerEvents: "none",
            }}>
                {Math.round(percent)}
            </span>
            {cardOpen && cardPos && typeof document !== "undefined" && document.body
                ? createPortal(
                    <MemoryCompositionCard
                        status={status}
                        percent={percent}
                        lang={lang}
                        themeMode={themeMode}
                        themeScope={readThemeScope(hostRef.current, themeMode)}
                        position={cardPos}
                        onEnter={cancelPendingClose}
                        onLeave={scheduleClose}
                    />,
                    document.body,
                )
                : null}
        </span>
    );
});

function MemoryCompositionCard({
    status,
    percent,
    lang,
    themeMode,
    themeScope,
    position,
    onEnter,
    onLeave,
}: {
    status: MemoryStatus;
    percent: number;
    lang: string;
    themeMode: "light" | "dark";
    themeScope: ThemeScope;
    position: CardPosition;
    onEnter: () => void;
    onLeave: () => void;
}) {
    const title = localizeText(lang, "Memory usage", "记忆占用", "記憶佔用");
    const statesLabel = localizeText(lang, "Composition", "状态构成", "狀態構成");
    const categoriesLabel = localizeText(lang, "Categories", "分类构成", "分類構成");
    const emptyLabel = localizeText(lang, "No memory entries yet.", "暂无记忆数据。", "暫無記憶資料。");
    const embedderLabel = localizeText(lang, "Embedding", "向量化", "向量化");
    const oldestLabel = localizeText(lang, "Oldest", "最早", "最早");
    const newestLabel = localizeText(lang, "Newest", "最新", "最新");
    const activeLabel = localizeText(lang, "Active", "已启用", "已啟用");
    const offLabel = localizeText(lang, "Off", "未启用", "未啟用");

    const total = Math.max(0, status.total_entries || 0);
    const maxCapacity = Math.max(1, status.max_capacity || 0);
    const pctLabel = String(Math.round(percent));
    const headerValue = localizeText(
        lang,
        `${total}/${maxCapacity} (${pctLabel}%)`,
        `${total}/${maxCapacity}（${pctLabel}%）`,
        `${total}/${maxCapacity}（${pctLabel}%）`,
    );

    const stateRows: Array<{ key: string; label: string; value: number | string }> = [];
    const pushState = (key: string, en: string, zhHans: string, zhHant: string, value: number | undefined | null) => {
        const count = Math.max(0, Number(value) || 0);
        if (count <= 0) return;
        stateRows.push({ key, label: localizeText(lang, en, zhHans, zhHant), value: count });
    };
    // 可召回 is the hot set; it is the row readers care about most, so keep it
    // even when the store is empty (its 0 is the whole story).
    if (total > 0) {
        stateRows.push({
            key: "recallable",
            label: localizeText(lang, "Recallable", "可召回", "可召回"),
            value: Math.max(0, Number(status.recallable_entries ?? total) || 0),
        });
    }
    // Task-management rows live in the same store for the sidebar task list,
    // but they are not memory knowledge; show them separately so they never
    // read as task_artifact composition.
    pushState("task_management", "Task records", "任务记录", "任務記錄", status.task_management_entries);
    pushState("dormant", "Dormant", "休眠", "休眠", status.dormant_entries);
    pushState("superseded", "Superseded", "已取代", "已取代", status.superseded_entries);
    pushState("invalid", "Expired", "已失效", "已失效", status.invalid_entries);
    pushState("archived", "Archived", "已归档", "已歸檔", status.archived_entries);
    pushState("stale", "Possibly stale", "可能过时", "可能過時", status.stale_entries);
    pushState("pinned", "Pinned", "固定", "固定", status.pinned_entries);

    const categories = (status.categories || [])
        .map(row => ({
            category: String(row.category || ""),
            count: Math.max(0, Number(row.count) || 0),
            percent: Number.isFinite(Number(row.percent)) ? Math.max(0, Number(row.percent)) : 0,
        }))
        .filter(row => row.count > 0)
        .sort((a, b) => b.count - a.count);
    // The card is a glance surface: too many category rows turn it into a
    // second memory-management panel.
    const MAX_CATEGORY_ROWS = 7;
    const visibleCategories = categories.slice(0, MAX_CATEGORY_ROWS);
    const hiddenCategories = categories.length - visibleCategories.length;

    const oldest = formatMemoryDate(status.oldest_entry, lang);
    const newest = formatMemoryDate(status.newest_entry, lang);

    const secondaryColor = "var(--theme-text-secondary, inherit)";
    const primaryColor = "var(--theme-text-primary, inherit)";
    const subtleBorder = "var(--theme-border-subtle, rgba(148, 163, 184, 0.2))";

    return (
        <div
            data-testid="memory-usage-card"
            data-ai-theme={themeScope.theme}
            data-ai-dark-scheme={themeScope.darkScheme}
            data-ai-light-scheme={themeScope.lightScheme}
            role="dialog"
            aria-label={title}
            onMouseEnter={onEnter}
            onMouseLeave={onLeave}
            style={{
                position: "fixed",
                right: position.right,
                bottom: position.bottom,
                width: `min(${CARD_WIDTH}px, calc(100vw - 24px))`,
                boxSizing: "border-box",
                maxHeight: position.maxHeight,
                overflowY: "auto",
                zIndex: Z.panelTop,
                background: "var(--theme-surface, #fff)",
                border: "1px solid var(--theme-border, rgba(148, 163, 184, 0.3))",
                borderRadius: 10,
                boxShadow: "0 12px 32px rgba(15, 23, 42, 0.35)",
                padding: "12px 14px 10px",
                textAlign: "left",
                whiteSpace: "normal",
                cursor: "default",
                color: primaryColor,
                fontSize: 12,
                lineHeight: 1.4,
                fontVariantNumeric: "tabular-nums",
            }}
        >
            <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 10, marginBottom: 9 }}>
                <span style={{ color: primaryColor, fontSize: 13, fontWeight: 700 }}>{title}</span>
                <span data-testid="memory-usage-card-header" style={{ color: secondaryColor, fontSize: 12 }}>
                    {headerValue}
                </span>
            </div>
            <div
                aria-hidden="true"
                style={{
                    height: 6,
                    borderRadius: 999,
                    overflow: "hidden",
                    background: "var(--theme-control-well, rgba(148, 163, 184, 0.16))",
                    marginBottom: 10,
                }}
            >
                <div
                    data-testid="memory-usage-card-fill"
                    style={{
                        width: `${Math.max(Math.round(percent) > 0 ? 1 : 0, Math.min(100, Math.round(percent)))}%`,
                        height: "100%",
                        borderRadius: "inherit",
                        background: percent >= 90
                            ? "var(--theme-danger, #c43d34)"
                            : percent >= 70
                                ? "var(--theme-warning, #b7791f)"
                                : "var(--theme-primary, #4f7f6f)",
                    }}
                />
            </div>

            <div style={{ color: secondaryColor, fontSize: 11, fontWeight: 600, marginBottom: 6 }}>{statesLabel}</div>
            <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", columnGap: 12, rowGap: 4, marginBottom: 2 }}>
                {stateRows.map(row => (
                    <div
                        key={row.key}
                        data-testid={`memory-usage-state-${row.key}`}
                        style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, color: secondaryColor }}
                    >
                        <span>{row.label}</span>
                        <span style={{ color: primaryColor, fontWeight: 600 }}>{row.value}</span>
                    </div>
                ))}
                <div data-testid="memory-usage-state-embedder" style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, color: secondaryColor }}>
                    <span>{embedderLabel}</span>
                    <span style={{ color: status.embedder_active ? "var(--theme-success, #11813a)" : "var(--theme-danger, #c43d34)", fontWeight: 600 }}>
                        {status.embedder_active ? activeLabel : offLabel}
                    </span>
                </div>
            </div>
            {total <= 0 && (
                <div data-testid="memory-usage-empty" style={{ color: secondaryColor, padding: "2px 0 4px" }}>{emptyLabel}</div>
            )}

            {visibleCategories.length > 0 && (
                <>
                    <div style={{ borderTop: `1px solid ${subtleBorder}`, margin: "9px 0 8px" }} />
                    <div style={{ color: secondaryColor, fontSize: 11, fontWeight: 600, marginBottom: 6 }}>{categoriesLabel}</div>
                    {visibleCategories.map(row => {
                        const categoryTotal = Math.max(0, Number(status.recallable_entries ?? total) || 0);
                        const share = row.percent > 0 ? row.percent : (categoryTotal > 0 ? (row.count / categoryTotal) * 100 : 0);
                        return (
                            <div
                                key={row.category}
                                data-testid={`memory-usage-category-${row.category}`}
                                style={{ display: "flex", alignItems: "center", gap: 8, padding: "3px 0", color: secondaryColor }}
                            >
                                <span aria-hidden="true" style={{ width: 7, height: 7, borderRadius: "50%", background: categorySwatch(row.category, themeMode), flexShrink: 0 }} />
                                <span style={{ flex: "1 1 auto", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{memoryCategoryLabel(row.category, lang)}</span>
                                <span style={{ color: secondaryColor }}>{row.count}</span>
                                <span style={{ color: primaryColor, fontWeight: 600, minWidth: 34, textAlign: "right" }}>{formatSharePercent(share)}%</span>
                            </div>
                        );
                    })}
                    {hiddenCategories > 0 && (
                        <div data-testid="memory-usage-category-more" style={{ color: secondaryColor, padding: "2px 0 0 15px" }}>
                            {localizeText(lang, `+${hiddenCategories} more`, `另有 ${hiddenCategories} 类`, `另有 ${hiddenCategories} 類`)}
                        </div>
                    )}
                </>
            )}

            {(oldest || newest) && (
                <>
                    <div style={{ borderTop: `1px solid ${subtleBorder}`, margin: "9px 0 7px" }} />
                    <div style={{ color: secondaryColor, fontSize: 11, display: "flex", flexDirection: "column", gap: 2 }}>
                        {oldest && <span>{oldestLabel} {oldest}</span>}
                        {newest && <span>{newestLabel} {newest}</span>}
                    </div>
                </>
            )}
        </div>
    );
}

