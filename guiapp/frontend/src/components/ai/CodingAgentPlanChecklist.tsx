/**
 * Task-breakdown checklist (T1/T2/T3…) under the coding agent composer.
 * The bar itself is only the summary (count, current step). The full list
 * floats above that bar while the pointer or keyboard focus is on it, at
 * half the chat width. Start / skip / reject stay on the bar, so the start
 * decision is never hover-only.
 */
import { memo, useEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import { CodingAgentFileChanges, useCapcFloatingRoom } from "./CodingAgentFileChanges";
import type { CodingAgentFileChange } from "./CodingAgentProgressStatus";
import {
    CodingStepMark,
    codingPlanAwaitingStart,
    codingStepAwaitsReview,
    codingStepDisplayStatus,
    codingStepIsDone,
    codingStepIsActive,
    codingStepIsFailed,
    codingStepIsSkipped,
    codingStepPresentedLabel,
    codingStepStatusColor,
    srOnlyStyle,
    type CodingBannerChrome,
    type CodingStepStatus,
} from "./CodingWorkbenchControlPanel";

/** Gate CTAs hand their theme colors to CSS as custom properties so the
 *  stylesheet owns the cascade (hover states) without inline battles. */
type GateStyle = CSSProperties & { "--capc-gate-bg"?: string; "--capc-gate-fg"?: string; "--capc-gate-bd"?: string };

/** One requirement → step row of the cloud pre-approval coverage table. */
export type CodingPlanCoverageRow = { requirement?: string; step?: string; gap?: string };
/** Who ran the cloud coverage check and how it must be read. */
export type CodingPlanCoverageMeta = { model?: string; same_model?: boolean; rewritten?: boolean; unchecked?: boolean };

export type CodingAgentPlanChecklistProps = {
    lang?: string;
    theme: Theme;
    chrome: CodingBannerChrome;
    steps: CodingStepStatus[];
    fileChanges?: CodingAgentFileChange[];
    understanding?: string;
    /** Cloud pre-approval requirement coverage table (requirement → step). */
    planCoverage?: CodingPlanCoverageRow[];
    planCoverageMeta?: CodingPlanCoverageMeta;
    pendingApproval?: boolean;
    ready?: boolean;
    /**
     * The task header is actually in progress. A stored `running` step is only
     * the cursor: after an interrupt, pause, or cancel it must not keep spinning.
     * Omitted means live, so a checklist rendered on its own still shows motion.
     */
    executionLive?: boolean;
    /** Header status shown on the current step when the run is not live. */
    executionStatusLabel?: string;
    /** Clicking a changed-file row focuses it in the code preview. */
    onOpenFile?: (path: string) => void;
    /**
     * While a goal command owns the session the goal quick bar hosts the
     * changed-files chip in its right half; the checklist then skips its own
     * copy so the chip is not rendered twice.
     */
    hideFileChanges?: boolean;
    /**
     * Context-window usage next to the progress track: `used` is the last
     * request's input size, `max` is the resolved window cap. Both optional —
     * old payloads omit them, `used` is 0 until a prompt is recorded, and
     * `max` is 0 when the host cannot resolve a model cap. The session input
     * total is a lifetime sum and must not be shown as the fill.
     */
    contextUsedTokens?: number;
    contextMaxTokens?: number;
    onApprove?: () => void;
    onSkip?: () => void;
    onReject?: () => void;
    /** Seconds left before the host auto-approves the gate (local workbench
     *  only; the panel owns the timer and passes the ticking value). Null or
     *  omitted renders the plain "awaiting start" readout. */
    gateCountdownSecs?: number | null;
    /**
     * Extra chip rendered at the right end of `.capc-bar`, after the files
     * chip (the coding subagents chip). It owns its own hover popover and
     * renders nothing when its data is empty.
     */
    trailing?: ReactNode;
};

/** Token counts render compactly: raw under 1k, rounded k above. */
export function formatCodingContextTokens(n: number): string {
    const v = Math.max(0, Math.floor(Number(n) || 0));
    if (v < 1000) return String(v);
    return `${Math.round(v / 1000)}k`;
}

/** `实际/最大` for the plan track; null when there is nothing worth showing. */
export function codingContextUsageLabel(used: number, max: number): string | null {
    const u = Math.max(0, Math.floor(Number(used) || 0));
    const m = Math.max(0, Math.floor(Number(max) || 0));
    if (u <= 0 && m <= 0) return null;
    if (m <= 0) return formatCodingContextTokens(u);
    return `${formatCodingContextTokens(u)}/${formatCodingContextTokens(m)}`;
}

/** Done or skipped advances the counter; a failed step deliberately does not.
 *  `success`/`succeeded` count as finished alongside `passed`/`completed`. */
export function codingPlanDoneCount(steps: CodingStepStatus[]): number {
    return steps.reduce(
        (done, s) => (codingStepAwaitsReview(s) ? done : codingStepIsDone(s.status) || codingStepIsSkipped(s.status) ? done + 1 : done),
        0,
    );
}

export function codingPlanProgressLabel(steps: CodingStepStatus[]): string {
    return `${codingPlanDoneCount(steps)}/${steps.length}`;
}

const EMPTY_FILE_CHANGES: CodingAgentFileChange[] = [];
const EMPTY_PLAN_COVERAGE: CodingPlanCoverageRow[] = [];

export const CodingAgentPlanChecklist = memo(function CodingAgentPlanChecklist({
    lang,
    theme,
    chrome,
    steps,
    fileChanges = EMPTY_FILE_CHANGES,
    understanding = "",
    planCoverage = EMPTY_PLAN_COVERAGE,
    planCoverageMeta,
    pendingApproval = false,
    ready = true,
    executionLive = true,
    executionStatusLabel = "",
    onOpenFile,
    hideFileChanges = false,
    contextUsedTokens = 0,
    contextMaxTokens = 0,
    onApprove,
    onSkip,
    onReject,
    gateCountdownSecs = null,
    trailing = null,
}: CodingAgentPlanChecklistProps) {
    // Hover and keyboard focus are separate. A mouse leave must not close a
    // list the keyboard still has focused, and clicking the summary must not
    // take focus away from the composer.
    const [hovered, setHovered] = useState(false);
    const [focused, setFocused] = useState(false);
    const closeTimer = useRef<number | null>(null);
    const summaryRef = useRef<HTMLButtonElement>(null);
    const rootRef = useRef<HTMLElement>(null);
    const hoverRef = useRef<HTMLDivElement>(null);
    const popoverRef = useRef<HTMLDivElement>(null);
    // Last pointer x, so a resize can keep the list under the cursor.
    const anchorX = useRef<number | null>(null);
    const restatement = (understanding || "").trim();
    const hasList = steps.length > 0 || !!restatement;
    const hasFiles = fileChanges.length > 0;
    const coverageRows = planCoverage || [];
    const coverageUnchecked = !!planCoverageMeta?.unchecked;
    const showCoverage = coverageUnchecked || coverageRows.length > 0;
    const coverageMode = planCoverageMeta?.same_model
        ? localizeText(lang, "same model — lint only, not an independent review", "同款仅 lint，不计独立复核", "同款僅 lint，不計獨立複核")
        : localizeText(lang, "coding model checked the review-written plan", "编码模型核对 review 模型计划", "編碼模型核對 review 模型計畫");
    const coverageMetaText = [String(planCoverageMeta?.model || "").trim(), coverageMode].filter(Boolean).join(" · ");
    useEffect(() => () => {
        if (closeTimer.current != null) window.clearTimeout(closeTimer.current);
    }, []);
    useEffect(() => {
        if (hasList) return;
        if (closeTimer.current != null) {
            window.clearTimeout(closeTimer.current);
            closeTimer.current = null;
        }
        setHovered(false);
        setFocused(false);
        if (summaryRef.current && document.activeElement === summaryRef.current) {
            summaryRef.current.blur();
        }
    }, [hasList]);
    const showList = () => {
        if (!hasList) return;
        if (closeTimer.current != null) {
            window.clearTimeout(closeTimer.current);
            closeTimer.current = null;
        }
        setHovered(true);
    };
    const hideList = () => {
        if (closeTimer.current != null) window.clearTimeout(closeTimer.current);
        // The list can appear under a pointer that already left the summary,
        // so :hover stays true and mouseleave does not fire again. Keep
        // checking until the pointer is actually gone.
        const tick = () => {
            closeTimer.current = null;
            if (hoverRef.current?.matches(":hover")) {
                closeTimer.current = window.setTimeout(tick, 120);
                return;
            }
            setHovered(false);
        };
        closeTimer.current = window.setTimeout(tick, 120);
    };
    const open = hasList && (hovered || focused);
    // The list is the bar's full width (the bar itself is the middle 45% of
    // the column). Center it on the pointer, and keep it inside the bar.
    const placePopover = () => {
        const clientX = anchorX.current;
        const root = rootRef.current;
        const pop = popoverRef.current;
        if (clientX == null || !root || !pop) return;
        const width = pop.offsetWidth;
        const innerWidth = root.clientWidth;
        if (width <= 0 || innerWidth <= 0) return;
        const x = clientX - root.getBoundingClientRect().left - root.clientLeft;
        const left = Math.max(0, Math.min(x - width / 2, innerWidth - width));
        pop.style.left = `${Math.round(left)}px`;
    };
    const placePopoverRef = useRef(placePopover);
    placePopoverRef.current = placePopover;
    useEffect(() => {
        if (open) return;
        anchorX.current = null;
        if (popoverRef.current) popoverRef.current.style.left = "";
    }, [open]);
    useCapcFloatingRoom(open, () => rootRef.current, () => placePopoverRef.current());

    // While a goal command owns the session the goal quick bar hosts the
    // changed-files chip; this bar skips its own copy then.
    const showFilesChip = hasFiles && !hideFileChanges;
    if (!pendingApproval && !hasList && !showFilesChip) {
        return null;
    }
    // Same predicate the step rows use, so a backend `started` lights up the row
    // and the header badge together.
    const running = steps.find((s) => codingStepIsActive(s.status));
    const stepLabel = (status: string) => codingStepPresentedLabel(lang, status, executionLive, executionStatusLabel);
    // Confirmed plans keep the checklist. The start / skip / reject gate is
    // only for a plan that has not begun, even if the approval flag is stale.
    // A review wait is not that gate: the bar must not approve or resume it.
    const reviewWaiting = steps.some((step) => codingStepAwaitsReview(step));
    const showPlanGate = pendingApproval && codingPlanAwaitingStart(steps) && !reviewWaiting;
    // Disabled start means the clock is held. Keep the plain readout then:
    // "Ns 后自动开始" would describe a tick that is not running. The title is
    // the full sentence because this readout clips on the 45% bar, and the
    // toggle's own title is the step-list hint.
    const gateCountdownLabel = showPlanGate && ready && typeof gateCountdownSecs === "number"
        ? localizeText(lang, `Starts in ${gateCountdownSecs}s`, `待开始实施 · ${gateCountdownSecs}s 后自动开始`, `待開始實施 · ${gateCountdownSecs}s 後自動開始`)
        : "";
    const title = pendingApproval
        ? localizeText(lang, "Plan", "计划", "計畫")
        : localizeText(lang, "Steps", "步骤", "步驟");
    const progressPct = steps.length > 0
        ? Math.round(Math.min(100, Math.max(0, (codingPlanDoneCount(steps) / steps.length) * 100)))
        : 0;
    const contextLabel = codingContextUsageLabel(contextUsedTokens, contextMaxTokens);

    return (
        <section
            ref={rootRef}
            data-testid="coding-agent-plan-checklist"
            aria-label={title}
            className={"capc-checklist" + (open ? " capc-open" : "")}
            style={{
                // Width and centering come from the stylesheet: the bar keeps the
                // middle 45% of the column. An inline margin shorthand would
                // override that, so only the vertical margin lives here.
                marginBottom: 8,
                border: `1px solid ${chrome.border}`,
                background: chrome.surface,
                color: theme.text,
            }}
        >
            <div className="capc-bar">
            {hasList || pendingApproval ? (
            <div
                ref={hoverRef}
                className={"capc-hover" + (open ? " capc-open" : "")}
                data-testid="coding-agent-plan-hover"
                onMouseEnter={hasList ? showList : undefined}
                onMouseLeave={hasList ? hideList : undefined}
            >
            <button
                ref={summaryRef}
                type="button"
                data-testid="coding-agent-plan-toggle"
                className="capc-toggle"
                aria-expanded={hasList ? open : undefined}
                aria-controls={hasList ? "coding-agent-plan-body" : undefined}
                tabIndex={hasList ? 0 : -1}
                title={hasList
                    ? localizeText(lang, "Hover to see the step list", "悬停查看步骤列表", "懸停查看步驟列表")
                    : undefined}
                onMouseEnter={hasList ? (event) => {
                    anchorX.current = event.clientX;
                    placePopover();
                } : undefined}
                onMouseMove={hasList ? (event) => {
                    anchorX.current = event.clientX;
                    placePopover();
                } : undefined}
                onMouseDown={hasList ? (event) => {
                    // Keep the caret in the composer. Keyboard focus still opens the list.
                    event.preventDefault();
                } : undefined}
                onFocus={hasList ? () => setFocused(true) : undefined}
                onBlur={hasList ? () => setFocused(false) : undefined}
                onKeyDown={hasList ? (event) => {
                    if (event.key !== "Escape") return;
                    event.preventDefault();
                    setFocused(false);
                    event.currentTarget.blur();
                } : undefined}
            >
                <span className="capc-head">
                    <span className="capc-title" style={{ color: chrome.accentStrong }}>
                        <svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true">
                            <path d="M2.6 3.6h10.8M2.6 8h10.8M2.6 12.4h6.8" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                        </svg>
                        <span className="capc-title-label">{title}</span>
                        {steps.length > 0 ? (
                            <span data-testid="coding-agent-plan-progress" className="capc-progress">
                                {codingPlanProgressLabel(steps)}
                                <span className="capc-track" aria-hidden="true">
                                    <span className="capc-fill" style={{ width: `${progressPct}%`, background: chrome.accent }} />
                                </span>
                            </span>
                        ) : null}
                        {contextLabel ? (
                            <span
                                data-testid="coding-agent-plan-context"
                                className="capc-context"
                                title={localizeText(lang, "Context used / window", "上下文 已用/窗口", "上下文 已用/視窗")}
                            >
                                {contextLabel}
                            </span>
                        ) : null}
                    </span>
                    <span className="capc-head-end">
                        {running ? (
                            // span not div: the toggle is a <button>, which may
                            // only contain phrasing content.
                            <span data-testid="coding-agent-plan-current" className="capc-current" style={{ color: chrome.accentStrong }}>
                                {executionLive ? <span aria-hidden="true" className="capc-pulse-dot" /> : null}
                                {`T${running.index} ${stepLabel(running.status)}`}
                            </span>
                        ) : showPlanGate ? (
                            <span className="capc-current" style={{ color: chrome.accentStrong }} title={gateCountdownLabel || undefined}>
                                {gateCountdownLabel || localizeText(lang, "Awaiting start", "待开始实施", "待開始實施")}
                            </span>
                        ) : null}
                        {hasList ? (
                            <span aria-hidden="true" className="capc-chevron">
                                <svg viewBox="0 0 16 16" width="14" height="14">
                                    <path d="M4.6 6.4l3.4 3.4 3.4-3.4" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
                                </svg>
                            </span>
                        ) : null}
                    </span>
                </span>
            </button>
            {hasList ? (
                <div ref={popoverRef} className="capc-popover" aria-hidden={!open}>
                    <div
                        id="coding-agent-plan-body"
                        data-testid="coding-agent-plan-body"
                        className="capc-popover-card"
                        aria-hidden={!open}
                        style={{
                            border: `1px solid ${chrome.border}`,
                            background: chrome.surface,
                            color: theme.text,
                        }}
                    >
                        <div className="capc-body-flow">
                            {restatement ? (
                                <div
                                    data-testid="coding-agent-plan-understanding"
                                    className="capc-understanding"
                                    style={{ border: `1px solid ${chrome.border}`, background: chrome.insetBg }}
                                >
                                    <div className="capc-u-title" style={{ color: chrome.accentStrong }}>
                                        {localizeText(lang, "Understood", "需求理解", "需求理解")}
                                    </div>
                                    <div className="capc-u-text">{restatement}</div>
                                </div>
                            ) : null}
                            {steps.length > 0 ? (
                            <ol className="capc-steps">
                                {steps.map((st) => {
                                    const shown = codingStepDisplayStatus(st);
                                    const color = codingStepStatusColor(shown, chrome);
                                    const active = codingStepIsActive(st.status);
                                    const failed = codingStepIsFailed(st.status);
                                    // Bold and the accent pill mean "executing now". A stopped
                                    // cursor keeps its color and pause mark without that chrome.
                                    const moving = active && executionLive;
                                    const statusText = stepLabel(shown);
                                    return (
                                        <li
                                            key={st.index}
                                            data-testid={`coding-agent-plan-step-${st.index}`}
                                            data-status={st.status}
                                            aria-current={active ? "step" : undefined}
                                            className="capc-step"
                                            style={{
                                                color,
                                                fontWeight: moving || failed ? 600 : 400,
                                                // The current step gets a soft accent pill so the eye
                                                // lands on it without extra chrome.
                                                ...(moving ? { background: chrome.chipActiveBg } : null),
                                            }}
                                        >
                                            <span aria-hidden className="capc-glyph"><CodingStepMark status={shown} live={executionLive} /></span>
                                            <span className="capc-step-idx">T{st.index}</span>
                                            <span className="capc-step-main">
                                                <span className="capc-step-title">{st.title || statusText}</span>
                                                {(st.summary || "").trim() ? (
                                                    <span
                                                        data-testid={`coding-agent-plan-step-${st.index}-note`}
                                                        className="capc-step-note"
                                                        style={{
                                                            color: failed ? chrome.stepFailedFg : chrome.muted,
                                                            // Notes are single-line, but a long path or URL can
                                                            // still be one unbroken token; keep it inside the row.
                                                            overflowWrap: "anywhere",
                                                        }}
                                                    >
                                                        {st.summary}
                                                    </span>
                                                ) : null}
                                                {(st.block_reason || st.blocked_by?.length) ? (
                                                    <span
                                                        data-testid={`coding-agent-plan-step-${st.index}-block`}
                                                        className="capc-step-note"
                                                        style={{ color: chrome.muted, overflowWrap: "anywhere" }}
                                                    >
                                                        {[st.block_reason, st.blocked_by?.length ? `blocked_by ${st.blocked_by.join(", ")}` : ""].filter(Boolean).join(" · ")}
                                                    </span>
                                                ) : null}
                                            </span>
                                            {/* The glyph is aria-hidden and the color carries no
                                                meaning for screen readers, so state the status. */}
                                            <span data-testid={`coding-agent-plan-step-${st.index}-sr-status`} style={srOnlyStyle}>
                                                {`${localizeText(lang, "Status", "状态", "狀態")}：${statusText}`}
                                            </span>
                                        </li>
                                    );
                                })}
                            </ol>
                            ) : null}
                            {showCoverage ? (
                                <div
                                    data-testid="coding-agent-plan-coverage"
                                    className="capc-coverage"
                                    style={{ border: `1px solid ${chrome.border}`, background: chrome.insetBg }}
                                >
                                    <div className="capc-u-title" style={{ color: chrome.accentStrong }}>
                                        {localizeText(lang, "Requirement coverage", "需求覆盖核对", "需求覆蓋核對")}
                                        {coverageMetaText ? (
                                            <span data-testid="coding-agent-plan-coverage-meta" className="capc-coverage-meta" style={{ color: chrome.muted, fontWeight: 400 }}>
                                                {` · ${coverageMetaText}`}
                                            </span>
                                        ) : null}
                                    </div>
                                    {coverageUnchecked ? (
                                        <div data-testid="coding-agent-plan-coverage-unchecked" className="capc-coverage-row" style={{ color: chrome.muted }}>
                                            {localizeText(lang, "Not checked (coverage_unchecked) — does not block approval.", "未核对（coverage_unchecked），不阻塞确认。", "未核對（coverage_unchecked），不阻塞確認。")}
                                        </div>
                                    ) : (
                                        <ul className="capc-coverage-list">
                                            {coverageRows.map((row, index) => (
                                                <li key={index} data-testid={`coding-agent-plan-coverage-row-${index}`} className="capc-coverage-row">
                                                    <span className="capc-coverage-req">{row.requirement}</span>
                                                    <span aria-hidden="true" className="capc-coverage-arrow"> → </span>
                                                    {row.gap ? (
                                                        <span className="capc-coverage-gap" style={{ color: chrome.stepFailedFg }}>
                                                            {(row.step ? `${row.step} · ` : "") + localizeText(lang, "gap: ", "缺口：", "缺口：") + row.gap}
                                                        </span>
                                                    ) : (
                                                        <span className="capc-coverage-step">{row.step}</span>
                                                    )}
                                                </li>
                                            ))}
                                        </ul>
                                    )}
                                    {planCoverageMeta?.rewritten && !coverageUnchecked ? (
                                        <div data-testid="coding-agent-plan-coverage-rewritten" className="capc-coverage-note" style={{ color: chrome.muted }}>
                                            {localizeText(lang, "Gaps were closed by one plan rewrite.", "缺项已由计划模型重写 1 次。", "缺項已由計畫模型重寫 1 次。")}
                                        </div>
                                    ) : null}
                                </div>
                            ) : null}
                        </div>
                    </div>
                </div>
            ) : null}
            </div>
            ) : null}
            {showFilesChip ? (
                <CodingAgentFileChanges
                    lang={lang}
                    theme={theme}
                    chrome={chrome}
                    fileChanges={fileChanges}
                    onOpenFile={onOpenFile}
                />
            ) : null}
            {trailing}
            </div>
            {showPlanGate && (
                <div className="capc-actions">
                            <button
                                type="button"
                                data-testid="coding-agent-plan-approve"
                                className="capc-gate capc-gate--primary"
                                disabled={!ready}
                                onClick={onApprove}
                                style={{ "--capc-gate-bg": chrome.btnPrimaryBg, "--capc-gate-fg": chrome.btnPrimaryFg, "--capc-gate-bd": "transparent" } as GateStyle}
                            >
                                {localizeText(lang, "Start", "开始实施", "開始實施")}
                            </button>
                            <button
                                type="button"
                                data-testid="coding-agent-plan-skip"
                                className="capc-gate capc-gate--ghost"
                                disabled={!ready}
                                onClick={onSkip}
                                style={{ "--capc-gate-bg": chrome.chipIdleBg, "--capc-gate-fg": chrome.muted, "--capc-gate-bd": chrome.chipIdleBorder } as GateStyle}
                            >
                                {localizeText(lang, "Skip plan", "跳过规划", "跳過規劃")}
                            </button>
                            <button
                                type="button"
                                data-testid="coding-agent-plan-reject"
                                className="capc-gate capc-gate--ghost"
                                disabled={!ready}
                                onClick={onReject}
                                style={{
                                    "--capc-gate-bg": chrome.chipIdleBg,
                                    // --theme-danger (not theme.errorText): the latter is the
                                    // undecorated brand red and only reaches 3.9:1 on white.
                                    "--capc-gate-fg": "var(--theme-danger, #dc2626)",
                                    "--capc-gate-bd": chrome.chipIdleBorder,
                                } as GateStyle}
                            >
                                {localizeText(lang, "Reject", "拒绝", "拒絕")}
                            </button>
                        </div>
                    )}
        </section>
    );
});

