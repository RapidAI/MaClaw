import React, { memo, useCallback, useEffect, useRef, useState } from "react";
import { localizeText } from "../../i18n";
import { Z } from "../ui/zIndex";
import type { ContextWindowBreakdown } from "./useContextWindowUsage";
import type { LastTurnUsage } from "./useLastTurnUsage";

export function formatContextWindowTokens(value: number): string {
    const n = Math.max(0, Number.isFinite(value) ? value : 0);
    if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(n >= 10_000_000 ? 0 : 1)}M`;
    if (n >= 1000) return `${(n / 1000).toFixed(n >= 100_000 ? 0 : 1)}k`;
    return String(Math.round(n));
}

export function formatContextWindowPercent(used: number, max: number): string {
    if (!(max > 0) || !(used > 0)) return "0";
    const pct = Math.max(0, Math.round((used / max) * 100));
    // A non-zero fill must never read as 0%: that looks like the meter is
    // broken and hides a tiny but real request (e.g. 192 / 102k).
    return pct === 0 ? "<1" : String(pct);
}

// formatCapacityBucketPercent mirrors the reference card: one decimal below
// 10%, integers above, and a sub-rounding share stays honest (<0.1).
export function formatCapacityBucketPercent(value: number, total: number): string {
    if (!(total > 0) || !(value > 0)) return "0";
    const pct = (value / total) * 100;
    if (pct >= 10) return String(Math.round(pct));
    const rounded = Math.round(pct * 10) / 10;
    return rounded === 0 ? "<0.1" : String(rounded);
}

// formatTokensPerSecond keeps the quiet readout readable: integers once the
// speed is meaningful, one decimal for slow models where that decimal is the
// signal (2.5 vs 3.5 tok/s).
export function formatTokensPerSecond(value: number): string {
    const n = Math.max(0, Number.isFinite(value) ? value : 0);
    if (n >= 10) return String(Math.round(n));
    const rounded = Math.round(n * 10) / 10;
    return rounded === 0 ? "0" : String(rounded);
}

// formatTurnDuration keeps the finished-turn readout compact: sub-second
// turns read in ms, minute-scale turns round to whole seconds, longer runs
// roll up to minutes/hours. Values that would round up to 60.0s promote to
// the next unit instead of printing "60.0s".
export function formatTurnDuration(value: number): string {
    const n = Math.max(0, Number.isFinite(value) ? value : 0);
    if (n < 995) return `${Math.round(n)}ms`;
    if (n < 59_950) return `${(n / 1000).toFixed(1)}s`;
    const totalSeconds = Math.round(n / 1000);
    const minutes = Math.floor(totalSeconds / 60);
    const seconds = totalSeconds % 60;
    if (minutes < 60) return seconds === 0 ? `${minutes}m` : `${minutes}m ${seconds}s`;
    const hours = Math.floor(minutes / 60);
    const restMinutes = minutes % 60;
    return restMinutes === 0 ? `${hours}h` : `${hours}h ${restMinutes}m`;
}

function exactTokenCount(value: number): string {
    const n = Math.max(0, Math.round(Number.isFinite(value) ? value : 0));
    return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

type CapacityBucket = {
    key: string;
    label: string;
    tokens: number;
    color: string;
};

// Bucket palette: one hue per content class. --theme-* tokens rebind per
// scheme; these are explicit hues so a row's identity never flips with the
// theme. Messages carries the primary blue so the dominant class reads first.
const CAPACITY_BUCKET_COLORS = {
    messages: "#4f9cf9",
    toolsBuiltin: "#7fc4f5",
    other: "rgba(148, 163, 184, 0.85)",
    toolsMCP: "#8b8ff0",
    toolsSkill: "#5fb8a0",
    systemPrompt: "#d9a35f",
};

const CAPACITY_CARD_WIDTH = 344;

// ---------------------------------------------------------------------------
// Meter chrome. Static styles live as module constants so the row stays one
// quiet status strip; every color rides a --theme-* token (or a currentColor
// mix) so light and dark schemes rebind without a second copy. The only
// inline computations left are the ones that actually vary: the row's muted
// ink, the fill width, and the high-usage tint.
// ---------------------------------------------------------------------------

const meterRowBase: React.CSSProperties = {
    position: "relative",
    display: "flex",
    flexWrap: "wrap",
    alignItems: "center",
    justifyContent: "flex-end",
    columnGap: 8,
    // A narrow panel wraps the last-turn figures onto their own line instead
    // of clipping them past the left edge of the nowrap row.
    rowGap: 2,
    margin: "0 16px 5px",
    fontSize: 11,
    lineHeight: 1.4,
    fontVariantNumeric: "tabular-nums",
    whiteSpace: "nowrap",
};

const meterHotzoneStyle: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 8,
    cursor: "default",
};

const meterUsedValueStyle: React.CSSProperties = {
    fontWeight: 600,
};

const meterPercentBadgeStyle: React.CSSProperties = {
    flexShrink: 0,
    padding: "1px 7px",
    borderRadius: 999,
    border: "1px solid color-mix(in srgb, currentColor 20%, transparent)",
    background: "color-mix(in srgb, currentColor 6%, transparent)",
    fontSize: 10.5,
    fontWeight: 600,
    lineHeight: 1.5,
};

const meterPercentBadgeHighStyle: React.CSSProperties = {
    ...meterPercentBadgeStyle,
    color: "var(--theme-warning, #b7791f)",
    borderColor: "color-mix(in srgb, var(--theme-warning, #b7791f) 35%, transparent)",
    background: "color-mix(in srgb, var(--theme-warning, #b7791f) 12%, transparent)",
};

/** Figures of the just-completed turn, read before the context cluster. */
const meterLastTurnStyle: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    flexWrap: "wrap",
    columnGap: 5,
    rowGap: 2,
    maxWidth: "100%",
    fontWeight: 500,
    color: "color-mix(in srgb, currentColor 82%, transparent)",
};

const meterLastTurnValueStyle: React.CSSProperties = {
    fontWeight: 600,
};

const meterLastTurnDotStyle: React.CSSProperties = {
    opacity: 0.55,
};

/** Hairline between the context cluster and the live TPS readout. */
const meterClusterDividerStyle: React.CSSProperties = {
    width: 1,
    height: 10,
    background: "color-mix(in srgb, currentColor 22%, transparent)",
    flexShrink: 0,
};

const meterTpsChipStyle: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 5,
    fontWeight: 600,
};

const meterLiveDotStyle: React.CSSProperties = {
    width: 5,
    height: 5,
    borderRadius: "50%",
    background: "var(--theme-primary, #4f9cf9)",
    flexShrink: 0,
};

const meterHeldDotStyle: React.CSSProperties = {
    ...meterLiveDotStyle,
    background: "color-mix(in srgb, currentColor 55%, transparent)",
};

// Capacity-card rows share one style so buckets, cache rate, and the live
// speed line read as one table.
const cardRowStyle: React.CSSProperties = {
    display: "flex",
    alignItems: "center",
    gap: 8,
    padding: "3px 0",
    fontSize: 12,
    color: "var(--theme-text-secondary, inherit)",
};

const cardRowLabelStyle: React.CSSProperties = {
    flex: "1 1 auto",
};

const cardRowStrongStyle: React.CSSProperties = {
    fontWeight: 600,
    color: "var(--theme-text-primary, inherit)",
};

const cardDividerStyle: React.CSSProperties = {
    borderTop: "1px solid var(--theme-border-subtle, rgba(148, 163, 184, 0.2))",
    margin: "8px 0 7px",
};

function ContextWindowMeterImpl({
    lang,
    usedTokens,
    maxTokens,
    mutedColor,
    estimated = false,
    breakdown,
    cacheHitRate = 0,
    tokensPerSecond = 0,
    tpsLive = true,
    lastTurnUsage,
}: {
    lang: string;
    usedTokens: number;
    maxTokens: number;
    mutedColor: string;
    estimated?: boolean;
    breakdown?: ContextWindowBreakdown;
    cacheHitRate?: number;
    /** Live model-output speed for this session; 0 renders no speed segment. */
    tokensPerSecond?: number;
    /** False while the rate is held between model rounds — the chip dims and the dot stops pulsing. */
    tpsLive?: boolean;
    /** Figures of the session's just-completed turn; absent renders no segment. */
    lastTurnUsage?: LastTurnUsage;
}): React.ReactElement | null {
    // Hooks first: the meter flips between maxTokens>0 and 0 across session
    // switches, and a conditional early return above these would change the
    // hook count between renders.
    const [cardOpen, setCardOpen] = useState(false);
    const closeTimerRef = useRef<number | null>(null);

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
        }, 150);
    }, [cancelPendingClose]);

    const openCard = useCallback(() => {
        cancelPendingClose();
        setCardOpen(true);
    }, [cancelPendingClose]);

    useEffect(() => () => {
        if (closeTimerRef.current !== null) window.clearTimeout(closeTimerRef.current);
    }, []);

    const showMeter = maxTokens > 0;
    // A session without a resolved model window keeps only the last-turn
    // figures; with neither there is no row to paint.
    if (!showMeter && !lastTurnUsage) return null;
    const used = showMeter ? Math.max(0, usedTokens || 0) : 0;
    const pct = showMeter ? Math.max(0, Math.round((used / maxTokens) * 100)) : 0;
    const high = pct >= 85;
    const pctLabel = formatContextWindowPercent(used, maxTokens);
    const fillPct = used > 0 ? Math.max(1, Math.min(100, pct)) : 0;
    const label = localizeText(lang, "Context", "上下文", "上下文");
    const title = estimated
        ? localizeText(lang, "Current outbound request estimate / usable context window", "当前待发送请求估算 / 可用上下文窗口", "目前待發送請求估算 / 可用上下文視窗")
        : localizeText(
            lang,
            "Latest model request input / usable context window (output space reserved)",
            "最近一次模型请求输入 / 可用上下文窗口（已预留输出空间）",
            "最近一次模型請求輸入 / 可用上下文視窗（已預留輸出空間）",
        );

    // The capacity card needs at least one detail source. Without either the
    // meter keeps its plain title tooltip — inventing all-zero rows would be
    // noise, and the cache line alone still deserves the card.
    const hasDetails = showMeter && (!!breakdown || cacheHitRate > 0);

    // Last completed turn: duration + whole-turn input/output/total tokens.
    // It reads FIRST in the row, left of the context cluster. Both branches
    // share this local so the segment order cannot drift.
    const lastTurnParts: Array<{ key: string; label: string; value: string }> = [];
    const lastTurnTitleParts: string[] = [];
    let lastTurnTitle = "";
    if (lastTurnUsage) {
        const addPart = (key: string, label: string, value: string, titleText: string) => {
            lastTurnParts.push({ key, label, value });
            lastTurnTitleParts.push(titleText);
        };
        if (lastTurnUsage.durationMs > 0) {
            const durationText = formatTurnDuration(lastTurnUsage.durationMs);
            addPart("duration", localizeText(lang, "Duration", "耗时", "耗時"), durationText, `${localizeText(lang, "Duration", "耗时", "耗時")} ${durationText}`);
        }
        // A total-only reply (no split reported) gets no zero input/output
        // segments: they would read as measured zeros instead of "unreported".
        if (lastTurnUsage.inputTokens > 0 || lastTurnUsage.outputTokens > 0) {
            const inputLabel = localizeText(lang, "Input", "输入", "輸入");
            const outputLabel = localizeText(lang, "Output", "输出", "輸出");
            const inputCount = exactTokenCount(lastTurnUsage.inputTokens);
            const outputCount = exactTokenCount(lastTurnUsage.outputTokens);
            addPart("input", inputLabel, formatContextWindowTokens(lastTurnUsage.inputTokens), `${inputLabel} ${inputCount} tokens`);
            addPart("output", outputLabel, formatContextWindowTokens(lastTurnUsage.outputTokens), `${outputLabel} ${outputCount} tokens`);
        }
        const totalLabel = localizeText(lang, "Total", "总计", "總計");
        addPart(
            "total",
            localizeText(lang, "Total tokens", "总 token", "總 token"),
            formatContextWindowTokens(lastTurnUsage.totalTokens),
            `${totalLabel} ${exactTokenCount(lastTurnUsage.totalTokens)} tokens`,
        );
        lastTurnTitle = `${localizeText(lang, "Last completed turn", "刚完成的命令", "剛完成的命令")} · ${lastTurnTitleParts.join(" · ")}`;
    }
    // The row is a live status region: aria-label replaces the visible text
    // for assistive tech, so it must name both the last-turn figures and the
    // context cluster.
    const contextAria = showMeter ? `${label} ${used} / ${maxTokens}` : "";
    const rowAriaLabel = [lastTurnTitle, contextAria].filter(Boolean).join(" · ");
    const lastTurnSegment = lastTurnUsage ? (
        <>
            <span data-testid="last-turn-stats" title={lastTurnTitle} style={meterLastTurnStyle}>
                {lastTurnParts.map((part, index) => (
                    <React.Fragment key={part.key}>
                        {index > 0 ? <span aria-hidden="true" style={meterLastTurnDotStyle}>·</span> : null}
                        <span data-testid={`last-turn-${part.key}`}>
                            {part.label} <span style={meterLastTurnValueStyle}>{part.value}</span>
                        </span>
                    </React.Fragment>
                ))}
            </span>
            {showMeter ? <span aria-hidden="true" style={meterClusterDividerStyle} /> : null}
        </>
    ) : null;

    // Live generation speed: a pulse dot carries the "currently streaming"
    // state; the hairline divider separates it from the static context
    // figures so the eye reads capacity first, speed second. A held rate
    // (model inside a tool call) dims and keeps the last figure on screen —
    // hiding it outright made the readout invisible on tool-heavy turns.
    const tpsUnit = showMeter && tokensPerSecond > 0 ? localizeText(lang, "token/s", "token/秒", "token/秒") : "";
    const tpsSegment = showMeter && tokensPerSecond > 0 ? (
        <>
            <span aria-hidden="true" style={meterClusterDividerStyle} />
            <span
                data-testid="context-window-meter-tps"
                title={tpsLive
                    ? localizeText(
                        lang,
                        "Estimated live generation speed (reference only)",
                        "模型生成速度（估算值，仅供参考）",
                        "模型生成速度（估算值，僅供參考）",
                    )
                    : localizeText(
                        lang,
                        "Last measured speed — the model is executing a tool right now",
                        "模型最近一次生成速度（当前正在执行工具）",
                        "模型最近一次生成速度（目前正在執行工具）",
                    )}
                style={{ ...meterTpsChipStyle, opacity: tpsLive ? 1 : 0.62 }}
            >
                <span
                    aria-hidden="true"
                    className={tpsLive ? "context-meter-live-dot" : undefined}
                    style={tpsLive ? meterLiveDotStyle : meterHeldDotStyle}
                />
                <span>{formatTokensPerSecond(tokensPerSecond)} {tpsUnit}</span>
            </span>
        </>
    ) : null;

    const labelSegment = <span>{label}</span>;
    const valueSegment = (
        <span data-testid="context-window-meter-value">
            <span style={meterUsedValueStyle}>{estimated ? "≈" : ""}{formatContextWindowTokens(used)}</span>
            <span>{` / ${formatContextWindowTokens(maxTokens)}`}</span>
        </span>
    );
    const percentSegment = (
        <span data-testid="context-window-meter-percent" style={high ? meterPercentBadgeHighStyle : meterPercentBadgeStyle}>
            {pctLabel}%
        </span>
    );

    // One shared meter core so the plain and details branches cannot drift
    // apart: label → value → percent badge → bar.
    const meterCore = showMeter ? (
        <>
            {labelSegment}
            {valueSegment}
            {percentSegment}
            <MeterBar fillPct={fillPct} high={high} />
        </>
    ) : null;

    if (!hasDetails) {
        return (
            <div
                data-testid="context-window-meter"
                role="status"
                aria-label={rowAriaLabel}
                title={showMeter ? title : undefined}
                style={{ ...meterRowBase, color: mutedColor }}
            >
                {lastTurnSegment}
                {meterCore}
                {tpsSegment}
            </div>
        );
    }

    let cardTitle = "";
    let cacheLabel = "";
    let speedLabel = "";
    let buckets: CapacityBucket[] = [];
    let headerValue = "";
    let showLiveMetrics = false;
    if (cardOpen) {
        cardTitle = localizeText(lang, "Context capacity", "上下文容量", "上下文容量");
        cacheLabel = localizeText(lang, "Avg. cache hit rate", "平均缓存命中率", "平均快取命中率");
        speedLabel = localizeText(lang, "Generation speed", "生成速度", "生成速度");
        if (breakdown) {
            buckets = [
                { key: "messages", label: localizeText(lang, "Messages", "消息", "訊息"), tokens: breakdown.messages, color: CAPACITY_BUCKET_COLORS.messages },
                { key: "toolsBuiltin", label: localizeText(lang, "Built-in tools", "系统工具", "系統工具"), tokens: breakdown.toolsBuiltin, color: CAPACITY_BUCKET_COLORS.toolsBuiltin },
                { key: "other", label: localizeText(lang, "Other", "其他", "其他"), tokens: Math.max(0, used - breakdownTotal(breakdown)), color: CAPACITY_BUCKET_COLORS.other },
                { key: "toolsMCP", label: localizeText(lang, "MCP tools", "MCP 工具", "MCP 工具"), tokens: breakdown.toolsMCP, color: CAPACITY_BUCKET_COLORS.toolsMCP },
                { key: "toolsSkill", label: localizeText(lang, "Skills", "技能", "技能"), tokens: breakdown.toolsSkill, color: CAPACITY_BUCKET_COLORS.toolsSkill },
                { key: "systemPrompt", label: localizeText(lang, "System prompt", "系统提示词", "系統提示詞"), tokens: breakdown.systemPrompt, color: CAPACITY_BUCKET_COLORS.systemPrompt },
            ].filter(bucket => bucket.tokens > 0);
            // Reference-card order: share descending, so the eye reads the dominant
            // class first. 其他 lands wherever its share puts it.
            buckets.sort((a, b) => b.tokens - a.tokens);
        }
        // The card header carries the meter's ≈ marker too: a pre-request
        // estimate must not read as a provider-confirmed number in either place.
        const usedLabel = formatContextWindowTokens(used);
        const maxLabel = formatContextWindowTokens(maxTokens);
        const prefix = estimated ? "≈" : "";
        headerValue = localizeText(
            lang,
            `${prefix}${usedLabel}/${maxLabel} (${pctLabel}%)`,
            `${prefix}${usedLabel}/${maxLabel}（${pctLabel}%）`,
            `${prefix}${usedLabel}/${maxLabel}（${pctLabel}%）`,
        );
        // The footer groups the live metrics under one divider: current speed
        // first, then the running cache-hit mean.
        showLiveMetrics = tokensPerSecond > 0 || cacheHitRate > 0;
    }

    return (
        <div
            data-testid="context-window-meter"
            role="status"
            aria-label={rowAriaLabel}
            style={{ ...meterRowBase, color: mutedColor }}
        >
            {lastTurnSegment}
            {/* The hover hotzone is the visible meter content, not the whole
                row: the card replaces the native tooltip here, and hovering
                the row's empty left span must not open it. The 150ms leave
                grace also covers the hop across the card's 8px gap. */}
            <span
                data-testid="context-window-meter-hotzone"
                onMouseEnter={openCard}
                onMouseLeave={scheduleClose}
                style={meterHotzoneStyle}
            >
                {meterCore}
            </span>
            {tpsSegment}
            {cardOpen && (
                <div
                    data-testid="context-capacity-card"
                    role="dialog"
                    aria-label={cardTitle}
                    onMouseEnter={cancelPendingClose}
                    onMouseLeave={scheduleClose}
                    style={{
                        position: "absolute",
                        bottom: "calc(100% + 8px)",
                        right: 0,
                        // Narrow panels must not push the card past the left
                        // edge: clamp to the viewport with the row's margins.
                        width: `min(${CAPACITY_CARD_WIDTH}px, calc(100vw - 48px))`,
                        zIndex: Z.surfacePopover,
                        background: "var(--theme-surface, #fff)",
                        border: "1px solid var(--theme-border, rgba(148, 163, 184, 0.3))",
                        borderRadius: 10,
                        boxShadow: "0 12px 32px rgba(15, 23, 42, 0.35)",
                        padding: "12px 14px 10px",
                        textAlign: "left",
                        whiteSpace: "normal",
                        cursor: "default",
                    }}
                >
                    <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 10, marginBottom: 9 }}>
                        <span style={{ color: "var(--theme-text-primary, inherit)", fontSize: 13, fontWeight: 700 }}>{cardTitle}</span>
                        <span data-testid="context-capacity-card-header" style={{ color: "var(--theme-text-secondary, inherit)", fontSize: 12 }}>{headerValue}</span>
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
                            data-testid="context-capacity-card-fill"
                            style={{
                                width: `${fillPct}%`,
                                height: "100%",
                                borderRadius: "inherit",
                                background: high ? "var(--theme-warning, #b7791f)" : "var(--theme-primary, #4f9cf9)",
                                transition: "width 200ms ease-out",
                            }}
                        />
                    </div>
                    {buckets.map(bucket => (
                        <div
                            key={bucket.key}
                            data-testid={`context-capacity-bucket-${bucket.key}`}
                            style={cardRowStyle}
                        >
                            <span aria-hidden="true" style={{ width: 7, height: 7, borderRadius: "50%", background: bucket.color, flexShrink: 0 }} />
                            <span style={cardRowLabelStyle}>{bucket.label}</span>
                            <span>{formatCapacityBucketPercent(bucket.tokens, used)}%</span>
                        </div>
                    ))}
                    {showLiveMetrics && (
                        <>
                            <div aria-hidden="true" style={cardDividerStyle} />
                            {tokensPerSecond > 0 && (
                                <div
                                    data-testid="context-capacity-card-tps"
                                    style={{ ...cardRowStyle, opacity: tpsLive ? 1 : 0.62 }}
                                >
                                    <span
                                        aria-hidden="true"
                                        className={tpsLive ? "context-meter-live-dot" : undefined}
                                        style={tpsLive ? meterLiveDotStyle : meterHeldDotStyle}
                                    />
                                    <span style={cardRowLabelStyle}>{speedLabel}</span>
                                    <span style={cardRowStrongStyle}>{formatTokensPerSecond(tokensPerSecond)} {tpsUnit}</span>
                                </div>
                            )}
                            {cacheHitRate > 0 && (
                                <div
                                    data-testid="context-capacity-cache-rate"
                                    style={cardRowStyle}
                                >
                                    <span style={cardRowLabelStyle}>{cacheLabel}</span>
                                    <span data-testid="context-capacity-cache-rate-value" style={cardRowStrongStyle}>{(Math.round(cacheHitRate * 1000) / 10).toFixed(1)}%</span>
                                </div>
                            )}
                        </>
                    )}
                </div>
            )}
        </div>
    );
}

function breakdownTotal(breakdown: ContextWindowBreakdown): number {
    return breakdown.systemPrompt + breakdown.messages + breakdown.toolsBuiltin + breakdown.toolsMCP + breakdown.toolsSkill;
}

function MeterBar({ fillPct, high }: { fillPct: number; high: boolean }): React.ReactElement {
    return (
        <span
            aria-hidden="true"
            style={{
                width: 64,
                height: 4,
                overflow: "hidden",
                borderRadius: 999,
                flexShrink: 0,
                background: "var(--theme-control-well, rgba(148, 163, 184, 0.16))",
            }}
        >
            <span
                data-testid="context-window-meter-fill"
                style={{
                    display: "block",
                    width: `${fillPct}%`,
                    height: "100%",
                    borderRadius: "inherit",
                    background: high ? "var(--theme-warning, #b7791f)" : "var(--theme-primary, currentColor)",
                    transition: "width 200ms ease-out",
                }}
            />
        </span>
    );
}

export const ContextWindowMeter = memo(ContextWindowMeterImpl);
