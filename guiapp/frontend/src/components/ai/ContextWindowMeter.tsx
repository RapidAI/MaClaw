import React, { memo, useCallback, useEffect, useRef, useState } from "react";
import { localizeText } from "../../i18n";
import { Z } from "../ui/zIndex";
import type { ContextWindowBreakdown } from "./useContextWindowUsage";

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

function ContextWindowMeterImpl({
    lang,
    usedTokens,
    maxTokens,
    mutedColor,
    estimated = false,
    breakdown,
    cacheHitRate = 0,
}: {
    lang: string;
    usedTokens: number;
    maxTokens: number;
    mutedColor: string;
    estimated?: boolean;
    breakdown?: ContextWindowBreakdown;
    cacheHitRate?: number;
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

    if (!(maxTokens > 0)) return null;
    const used = Math.max(0, usedTokens || 0);
    const pct = Math.max(0, Math.round((used / maxTokens) * 100));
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
    const hasDetails = !!breakdown || cacheHitRate > 0;

    if (!hasDetails) {
        return (
            <div
                data-testid="context-window-meter"
                role="status"
                aria-label={`${label} ${used} / ${maxTokens}`}
                title={title}
                style={{
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "flex-end",
                    gap: 7,
                    margin: "0 16px 5px",
                    color: mutedColor,
                    fontSize: 11,
                    lineHeight: 1.4,
                    fontVariantNumeric: "tabular-nums",
                    whiteSpace: "nowrap",
                }}
            >
                <span>{label}</span>
                <span data-testid="context-window-meter-value">
                    {estimated ? "≈" : ""}{formatContextWindowTokens(used)} / {formatContextWindowTokens(maxTokens)} · {pctLabel}%
                </span>
                <MeterBar fillPct={fillPct} high={pct >= 85} />
            </div>
        );
    }

    const cardTitle = localizeText(lang, "Context capacity", "上下文容量", "上下文容量");
    const cacheLabel = localizeText(lang, "Avg. cache hit rate", "平均缓存命中率", "平均快取命中率");

    const buckets: CapacityBucket[] = breakdown ? [
        { key: "messages", label: localizeText(lang, "Messages", "消息", "訊息"), tokens: breakdown.messages, color: CAPACITY_BUCKET_COLORS.messages },
        { key: "toolsBuiltin", label: localizeText(lang, "Built-in tools", "系统工具", "系統工具"), tokens: breakdown.toolsBuiltin, color: CAPACITY_BUCKET_COLORS.toolsBuiltin },
        { key: "other", label: localizeText(lang, "Other", "其他", "其他"), tokens: Math.max(0, used - breakdownTotal(breakdown)), color: CAPACITY_BUCKET_COLORS.other },
        { key: "toolsMCP", label: localizeText(lang, "MCP tools", "MCP 工具", "MCP 工具"), tokens: breakdown.toolsMCP, color: CAPACITY_BUCKET_COLORS.toolsMCP },
        { key: "toolsSkill", label: localizeText(lang, "Skills", "技能", "技能"), tokens: breakdown.toolsSkill, color: CAPACITY_BUCKET_COLORS.toolsSkill },
        { key: "systemPrompt", label: localizeText(lang, "System prompt", "系统提示词", "系統提示詞"), tokens: breakdown.systemPrompt, color: CAPACITY_BUCKET_COLORS.systemPrompt },
    ].filter(bucket => bucket.tokens > 0) : [];

    // Reference-card order: share descending, so the eye reads the dominant
    // class first. 其他 lands wherever its share puts it.
    buckets.sort((a, b) => b.tokens - a.tokens);

    // The card header carries the meter's ≈ marker too: a pre-request
    // estimate must not read as a provider-confirmed number in either place.
    const headerValue = localizeText(
        lang,
        `${estimated ? "≈" : ""}${formatContextWindowTokens(used)}/${formatContextWindowTokens(maxTokens)} (${pctLabel}%)`,
        `${estimated ? "≈" : ""}${formatContextWindowTokens(used)}/${formatContextWindowTokens(maxTokens)}（${pctLabel}%）`,
        `${estimated ? "≈" : ""}${formatContextWindowTokens(used)}/${formatContextWindowTokens(maxTokens)}（${pctLabel}%）`,
    );

    return (
        <div
            data-testid="context-window-meter"
            role="status"
            aria-label={`${label} ${used} / ${maxTokens}`}
            style={{
                position: "relative",
                display: "flex",
                alignItems: "center",
                justifyContent: "flex-end",
                margin: "0 16px 5px",
                color: mutedColor,
                fontSize: 11,
                lineHeight: 1.4,
                fontVariantNumeric: "tabular-nums",
                whiteSpace: "nowrap",
            }}
        >
            {/* The hover hotzone is the visible meter content, not the whole
                row: the card replaces the native tooltip here, and hovering
                the row's empty left span must not open it. The 150ms leave
                grace also covers the hop across the card's 8px gap. */}
            <span
                data-testid="context-window-meter-hotzone"
                onMouseEnter={openCard}
                onMouseLeave={scheduleClose}
                style={{ display: "inline-flex", alignItems: "center", gap: 7, cursor: "default" }}
            >
                <span>{label}</span>
                <span data-testid="context-window-meter-value">
                    {estimated ? "≈" : ""}{formatContextWindowTokens(used)} / {formatContextWindowTokens(maxTokens)} · {pctLabel}%
                </span>
                <MeterBar fillPct={fillPct} high={pct >= 85} />
            </span>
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
                                background: pct >= 85 ? "var(--theme-warning, #b7791f)" : "var(--theme-primary, #4f9cf9)",
                            }}
                        />
                    </div>
                    {buckets.map(bucket => (
                        <div
                            key={bucket.key}
                            data-testid={`context-capacity-bucket-${bucket.key}`}
                            style={{ display: "flex", alignItems: "center", gap: 8, padding: "3px 0", fontSize: 12, color: "var(--theme-text-secondary, inherit)" }}
                        >
                            <span aria-hidden="true" style={{ width: 7, height: 7, borderRadius: "50%", background: bucket.color, flexShrink: 0 }} />
                            <span style={{ flex: "1 1 auto" }}>{bucket.label}</span>
                            <span>{formatCapacityBucketPercent(bucket.tokens, used)}%</span>
                        </div>
                    ))}
                    {cacheHitRate > 0 && (
                        <>
                            <div style={{ borderTop: "1px solid var(--theme-border-subtle, rgba(148, 163, 184, 0.2))", margin: "8px 0 7px" }} />
                            <div
                                data-testid="context-capacity-cache-rate"
                                style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10, fontSize: 12 }}
                            >
                                <span style={{ color: "var(--theme-text-secondary, inherit)" }}>{cacheLabel}</span>
                                <span data-testid="context-capacity-cache-rate-value" style={{ color: "var(--theme-text-primary, inherit)", fontWeight: 600 }}>{(Math.round(cacheHitRate * 1000) / 10).toFixed(1)}%</span>
                            </div>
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
                width: 52,
                height: 3,
                overflow: "hidden",
                borderRadius: 999,
                background: "color-mix(in srgb, currentColor 16%, transparent)",
            }}
        >
            <span
                data-testid="context-window-meter-fill"
                style={{
                    display: "block",
                    width: `${fillPct}%`,
                    height: "100%",
                    borderRadius: "inherit",
                    background: high ? "var(--theme-warning, #b7791f)" : "currentColor",
                }}
            />
        </span>
    );
}

export const ContextWindowMeter = memo(ContextWindowMeterImpl);
