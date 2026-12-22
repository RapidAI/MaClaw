import { useEffect, useId, useMemo, useRef, useState, type CSSProperties, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { localizeText } from "./aiAssistantI18n";
import { resolvePrimaryFilledColors, type Theme } from "./aiAssistantPanelTheme";
import { isFormFieldTarget, isVisibleCodingConflictPanelPresent } from "./codingUiGuards";
import { windowNoDragRegionProps } from "../../utils/windowDrag";
import {
    codingStepIsActive,
    codingStepIsBlocked,
    codingStepIsDone,
    codingStepIsFailed,
    codingStepIsSkipped,
} from "./codingStepStatus";

export { isFormFieldTarget } from "./codingUiGuards";
// Step-state predicates live in their own leaf module so non-UI helpers
// (e.g. assistantTaskExecutionChrome) can share the vocabulary without
// importing this component. Re-exported to keep existing imports working.
export {
    codingChecklistAllDone,
    codingPlanAwaitingStart,
    codingStepAwaitsReview,
    codingStepDisplayStatus,
    codingStepsClockFrom,
    codingStepsClockIsCurrent,
    codingStepsSnapshotRegresses,
    codingWorkbenchStepsAreCurrent,
    codingSharedExecutionStatus,
    codingWorkbenchStepsFromPayload,
    codingWorkbenchStepsRevision,
    codingStepIsActive,
    codingStepIsBlocked,
    codingStepIsDone,
    codingStepIsFailed,
    codingStepIsSettled,
    codingStepIsSkipped,
    presentCodingAgentChecklist,
} from "./codingStepStatus";

/** Chrome tokens for coding workbench floating control (light/dark + remote/local). */
export type CodingBannerChrome = {
    accent: string;
    accentStrong: string;
    surface: string;
    border: string;
    chipActiveBg: string;
    chipIdleBg: string;
    chipIdleBorder: string;
    iconWellBg: string;
    insetBg: string;
    muted: string;
    /** Finished plan-step foreground — derived from the panel accent, never a
     *  standalone green (a green checklist clashed with the blue app shell). */
    stepDoneFg: string;
    /** Failed plan-step foreground — mirrors the theme danger token. */
    stepFailedFg: string;
    btnPrimaryBg: string;
    btnPrimaryFg: string;
};

/** Dark local accent — muted sage (not neon #4ade80 / #86efac). */
export const CODING_BANNER_LOCAL_DARK_ACCENT = "#5a9074";
export const CODING_BANNER_LOCAL_DARK_ACCENT_STRONG = "#9db8a8";

type BuildCodingBannerChromeOpts = {
    isDark: boolean;
    remote: boolean;
    theme: Pick<Theme, "btnColor" | "sendBtnBg" | "sendBtnColor" | "titleBarBg" | "bg" | "titleBarBorder" | "fieldBorder" | "fieldBg" | "textMuted" | "promptColor" | "fieldLabel" | "text"> & Partial<Pick<Theme, "inputBarBg" | "titleText">>;
};

/**
 * Build float-panel chrome for local/remote × light/dark.
 * Dark local deliberately avoids bright greens so the panel does not cast green over dark UI.
 *
 * Primary filled buttons MUST use sendBtnBg/sendBtnColor — dark `btnColor` is a light
 * accent (foreground), not a fill. White-on-btnColor fails WCAG badly on graphite/etc.
 */
export function buildCodingBannerChrome({ isDark, remote, theme: t }: BuildCodingBannerChromeOpts): CodingBannerChrome {
    const accentFallback = isDark ? "#5f89b8" : "#2e75cb";
    const productAccent = t.btnColor || accentFallback;
    // Remote uses the same product accent as the main shell. A separate sky-blue
    // palette made the float panel look like a different product.
    const accent = !remote && isDark ? CODING_BANNER_LOCAL_DARK_ACCENT : productAccent;
    const accentStrong = !remote && isDark
        ? CODING_BANNER_LOCAL_DARK_ACCENT_STRONG
        : (t.titleText || t.text || (isDark ? "#dbe7f5" : "#24364e"));
    const surface = isDark
        ? `color-mix(in srgb, ${accent} 6%, ${t.titleBarBg || t.bg})`
        : (t.bg || t.titleBarBg);
    const border = isDark
        ? `color-mix(in srgb, ${accent} 16%, ${t.titleBarBorder})`
        : (t.titleBarBorder || t.fieldBorder);
    const chipActiveBg = `color-mix(in srgb, ${accent} 14%, transparent)`;
    const chipIdleBg = isDark ? "transparent" : (t.bg || t.inputBarBg || "#ffffff");
    // Stronger idle border on dark so chip outlines remain visible
    const chipIdleBorder = t.fieldBorder || (isDark ? "rgba(180,190,205,0.42)" : t.titleBarBorder);
    const iconWellBg = `color-mix(in srgb, ${accent} 14%, transparent)`;
    const insetBg = isDark ? (t.fieldBg || "transparent") : (t.bg || "#ffffff");
    // Labels / secondary text: prefer fieldLabel, keep ≥ readable slate (not washed gray)
    const muted = t.fieldLabel || t.textMuted || t.promptColor || (isDark ? "#c4cdd8" : "#64748b");
    // Checklist step colors. Finished steps ride the panel accent — softened so a
    // long finished list recedes — instead of a standalone green that clashed with
    // the blue shell; failures mirror the theme danger token.
    const stepDoneFg = `color-mix(in srgb, ${accent} 85%, ${muted})`;
    // --theme-danger is the scheme's WCAG-AA-fixed danger token (light #dc1f25,
    // dark #f47067…). Theme.errorText is the undecorated brand red (#e5484d),
    // which is only 3.9:1 on white — do not use it for step text.
    const stepFailedFg = "var(--theme-danger, #dc2626)";
    // Filled CTA pair: sendBtn* with luminance-safe ink (graphite light fill → dark text)
    const filled = resolvePrimaryFilledColors(t);
    return {
        accent,
        accentStrong,
        surface,
        border,
        chipActiveBg,
        chipIdleBg,
        chipIdleBorder,
        iconWellBg,
        insetBg,
        muted,
        stepDoneFg,
        stepFailedFg,
        btnPrimaryBg: filled.bg,
        btnPrimaryFg: filled.fg,
    };
}

/** Codex-style checklist mark for a workbench / agent step.
 *  A stored running row is only the cursor. When the task itself is not
 *  live, the mark is a pause bar instead of an ellipsis. */
export function codingStepGlyph(status: string, live = true): string {
    if (codingStepIsDone(status)) return "☑";
    if (codingStepIsFailed(status)) return "✗";
    if (codingStepIsActive(status)) return live ? "…" : "‖";
    if (codingStepIsSkipped(status)) return "–";
    return "☐";
}

/** Codex-style checklist mark as a compact stroke icon; currentColor carries
 *  the row status color. Shared by the composer plan checklist and the
 *  workbench popover step card so both surfaces speak one status vocabulary.
 *  A stored running row is only the cursor: when the task itself is not live
 *  the mark is a pause pair, not the spinner. */
export function CodingStepMark({ status, live = true }: { status: string; live?: boolean }) {
    if (codingStepIsDone(status)) {
        return (
            <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
                <circle cx="8" cy="8" r="6.15" fill="none" stroke="currentColor" strokeWidth="1.3" opacity="0.5" />
                <path d="M5 8.35l2 2 4-4.2" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
        );
    }
    if (codingStepIsFailed(status)) {
        return (
            <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
                <circle cx="8" cy="8" r="6.15" fill="none" stroke="currentColor" strokeWidth="1.3" opacity="0.5" />
                <path d="M5.7 5.7l4.6 4.6M10.3 5.7l-4.6 4.6" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            </svg>
        );
    }
    if (codingStepIsSkipped(status)) {
        return (
            <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
                <circle cx="8" cy="8" r="6.15" fill="none" stroke="currentColor" strokeWidth="1.3" opacity="0.5" />
                <path d="M5.2 8h5.6" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            </svg>
        );
    }
    if (codingStepIsActive(status)) {
        if (!live) {
            return (
                <svg data-icon="hold" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
                    <circle cx="8" cy="8" r="6.15" fill="none" stroke="currentColor" strokeWidth="1.3" opacity="0.5" />
                    <path d="M6.35 5.35v5.3M9.65 5.35v5.3" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                </svg>
            );
        }
        return (
            <svg data-icon="spin" viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
                <g className="capc-spin">
                    <path d="M8 1.85A6.15 6.15 0 1 1 3.65 3.65" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                    <circle cx="8" cy="8" r="2.1" fill="currentColor" opacity="0.55" />
                </g>
            </svg>
        );
    }
    return (
        <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true">
            <circle cx="8" cy="8" r="6.15" fill="none" stroke="currentColor" strokeWidth="1.3" opacity="0.5" />
            <circle cx="8" cy="8" r="1.9" fill="currentColor" opacity="0.35" />
        </svg>
    );
}

/** Step row color for the control-panel checklist / plan panel.
 *  Finished → panel accent (no standalone green: it fought the blue shell);
 *  running → accentStrong; failed → theme danger.
 *  Review, confirmation, and retry wait each keep their own mix.
 *  Everything else → muted. */
export function codingStepStatusColor(
    status: string,
    chrome: Pick<CodingBannerChrome, "accentStrong" | "muted" | "stepDoneFg" | "stepFailedFg">,
): string {
    if (codingStepIsDone(status)) return chrome.stepDoneFg;
    if (codingStepIsFailed(status)) return chrome.stepFailedFg;
    if (codingStepIsActive(status)) return chrome.accentStrong;
    const s = (status || "").toLowerCase();
    if (s === "waiting_review") {
        return `color-mix(in srgb, ${chrome.stepFailedFg} 28%, ${chrome.stepDoneFg})`;
    }
    if (s === "needs_confirmation") {
        return `color-mix(in srgb, ${chrome.accentStrong} 70%, ${chrome.stepFailedFg})`;
    }
    if (s === "retry_wait") {
        return `color-mix(in srgb, ${chrome.stepFailedFg} 46%, ${chrome.accentStrong})`;
    }
    return chrome.muted;
}

/** Human-facing status text for the execution timeline. Keep transport/status
 * values in the data model while presenting the same localized labels used by
 * the task reference cards. */
export function codingStepStatusLabel(lang: string | undefined, status: string): string {
    const s = (status || "").toLowerCase();
    if (codingStepIsDone(s)) {
        return localizeText(lang, "Completed", "已完成", "已完成");
    }
    if (codingStepIsFailed(s)) {
        return localizeText(lang, "Failed", "失败", "失敗");
    }
    if (codingStepIsActive(s)) {
        return localizeText(lang, "In progress", "进行中", "進行中");
    }
    if (s === "waiting_review") {
        return localizeText(lang, "Waiting for review", "等待审阅", "等待審閱");
    }
    if (s === "needs_confirmation") {
        return localizeText(lang, "Needs confirmation", "需要确认", "需要確認");
    }
    if (s === "retry_wait") {
        return localizeText(lang, "Waiting to retry", "等待重试", "等待重試");
    }
    if (s === "interrupted") {
        return localizeText(lang, "Interrupted", "已中断", "已中斷");
    }
    if (s === "paused") {
        return localizeText(lang, "Paused", "已暂停", "已暫停");
    }
    if (codingStepIsBlocked(s)) {
        return localizeText(lang, "Blocked", "已阻塞", "已阻塞");
    }
    if (s === "pending" || s === "queued" || s === "waiting" || s === "needs_review") {
        return localizeText(lang, "Pending", "待确认", "待確認");
    }
    if (codingStepIsSkipped(s)) {
        return localizeText(lang, "Skipped", "已跳过", "已跳過");
    }
    return status || localizeText(lang, "Pending", "待确认", "待確認");
}

/** Status the user should read. A running cursor keeps "in progress" only
 *  while the task is live; otherwise it shows the task outcome (interrupted,
 *  paused, cancelled). A blank outcome falls back to stopped, not interrupted. */
export function codingStepPresentedLabel(
    lang: string | undefined,
    status: string,
    live = true,
    heldLabel = "",
): string {
    if (live || !codingStepIsActive(status)) return codingStepStatusLabel(lang, status);
    const held = heldLabel.trim();
    return held || localizeText(lang, "Stopped", "已停止", "已停止");
}

export type CodingStepStatus = {
    index: number;
    title?: string;
    status: string;
    /** One-line note for the checklist row (backend-projected); never the step's report body. */
    summary?: string;
    verify_cmd?: string;
    verify_ok?: boolean;
    blocked_by?: string[];
    block_reason?: string;
    child_task_id?: string;
};

export type CodingWorkbenchControlPanelProps = {
    lang?: string;
    theme: Theme;
    chrome: CodingBannerChrome;
    remote: boolean;
    /** The user-facing intent can differ from the remote execution engine. */
    intent?: "remote_maintenance";
    remoteHost?: string;
    preparing?: boolean;
    prepareMode?: string;
    stepStatuses: CodingStepStatus[];
    pendingApproval: boolean;
    conflictCount: number;
    /** When true, click-outside / Escape will not collapse (e.g. SSH reconnect). */
    lockExpanded?: boolean;
    expanded: boolean;
    onExpandedChange: (next: boolean) => void;
    /** Optional tooltip / title describing the full environment (long copy). */
    envDescription?: string;
    /** Resting top offset (px) within the relatively-positioned parent.
     * Pass the height of any header bar above the chat area so the chip
     * floats over the client area instead of overlapping header actions. */
    defaultTop?: number;
    /** False when the task header is not in progress. The running step stays
     *  the cursor, but the chip must not keep the in-progress ellipsis. */
    executionLive?: boolean;
    children: ReactNode;
};

/** Pure helper — exported for unit tests. */
export function deriveChipStatus(
    lang: string | undefined,
    steps: CodingStepStatus[],
    pendingApproval: boolean,
    preparing?: boolean,
    prepareMode?: string,
    needsAttention?: boolean,
    executionLive = true,
): string {
    if (preparing && prepareMode === "new-agent") {
        return localizeText(lang, "Starting…", "启动中…", "啟動中…");
    }
    const failed = steps.find((s) => codingStepIsFailed(s.status));
    if (failed) {
        return `T${failed.index} ✗`;
    }
    const running = steps.find((s) => codingStepIsActive(s.status));
    if (running) {
        return executionLive ? `T${running.index}…` : `T${running.index}`;
    }
    if (pendingApproval) {
        return localizeText(lang, "Pending", "待批", "待批");
    }
    if (needsAttention) {
        return localizeText(lang, "Attention", "需处理", "需處理");
    }
    // A finished checklist is step progress. "Done" on a multi-step chip reads
    // as the task outcome, which the header already owns.
    if (steps.length > 1 && steps.every((step) => codingStepIsDone(step.status))) {
        return `${steps.length}/${steps.length}`;
    }
    if (steps.length > 0) {
        const last = steps[steps.length - 1];
        if (codingStepIsDone(last.status)) {
            return localizeText(lang, "Done", "完成", "完成");
        }
        return `T${last.index}`;
    }
    return localizeText(lang, "Ready", "就绪", "就緒");
}

/** Visually hidden but announced — shared with the plan checklist so step rows
 *  expose their status to screen readers (color + glyph alone are not enough). */
export const srOnlyStyle: CSSProperties = {
    position: "absolute",
    width: 1,
    height: 1,
    padding: 0,
    margin: -1,
    overflow: "hidden",
    clipPath: "inset(50%)",
    whiteSpace: "nowrap",
    border: 0,
};

/**
 * Floating coding-workbench control: collapsed chip (zero document-flow cost)
 * + optional popover with full controls as children.
 *
 * Layout: the chip rests at the top-right of the client area (below the task
 * header) and can be dragged vertically/horizontally within the parent; the
 * popover drops below the chip.
 */

/** Pointer movement (px) before a chip press becomes a drag instead of a click. */
const CHIP_DRAG_THRESHOLD = 4;
/** Margin (px) kept between the dragged chip and the parent edges. */
const CHIP_DRAG_MARGIN = 4;
export function CodingWorkbenchControlPanel({
    lang,
    theme: t,
    chrome,
    remote,
    intent,
    remoteHost,
    preparing,
    prepareMode,
    stepStatuses,
    pendingApproval,
    conflictCount,
    lockExpanded = false,
    expanded,
    onExpandedChange,
    envDescription,
    defaultTop = 8,
    executionLive = true,
    children,
}: CodingWorkbenchControlPanelProps) {
    const rootRef = useRef<HTMLDivElement | null>(null);
    // Keep latest callback without re-binding document listeners every render.
    const onExpandedChangeRef = useRef(onExpandedChange);
    onExpandedChangeRef.current = onExpandedChange;
    const lockExpandedRef = useRef(lockExpanded);
    lockExpandedRef.current = lockExpanded;

    // Drag offset (px) applied to the resting top-right anchor.
    const [dragDelta, setDragDelta] = useState<{ x: number; y: number }>({ x: 0, y: 0 });
    const dragSessionRef = useRef<{
        pointerId: number;
        startX: number;
        startY: number;
        baseX: number;
        baseY: number;
        dragging: boolean;
    } | null>(null);
    // Swallow the click that follows a drag so the chip does not toggle open.
    // Time-windowed (not a one-shot flag): if the pointer ends outside the
    // float, no click fires and a one-shot flag would eat the NEXT real click.
    const suppressClickUntilRef = useRef(0);
    const dragDeltaRef = useRef(dragDelta);
    dragDeltaRef.current = dragDelta;
    // Removes the document-level drag listeners; nulled when the session ends.
    const dragCleanupRef = useRef<(() => void) | null>(null);
    useEffect(() => () => {
        dragCleanupRef.current?.();
        dragCleanupRef.current = null;
    }, []);

    const reactId = useId();
    const popoverId = `coding-control-popover-${reactId.replace(/:/g, "")}`;

    // Dismiss on Escape / outside click (unless locked for a blocking interrupt).
    useEffect(() => {
        if (!expanded) return;
        const onKey = (e: KeyboardEvent) => {
            if (e.key !== "Escape" || lockExpandedRef.current) return;
            // Let text fields own Escape (cancel edit / leave field) without discarding the panel.
            if (isFormFieldTarget(e.target)) return;
            // Visible CF tab owns Escape (hidden CF slot under SRC/WF must not block float Esc).
            if (isVisibleCodingConflictPanelPresent()) return;
            e.stopPropagation();
            onExpandedChangeRef.current(false);
        };
        const onPointer = (e: PointerEvent) => {
            if (lockExpandedRef.current) return;
            // Only primary button dismisses (ignore right-click / pen barrel).
            if (typeof e.button === "number" && e.button !== 0) return;
            const el = rootRef.current;
            if (!el) return;
            const target = e.target;
            // Sibling chrome (e.g. reconnect success toast) can opt out of outside-dismiss.
            if (target instanceof Element && target.closest("[data-coding-float-ignore-outside]")) return;
            if (target instanceof Node && !el.contains(target)) {
                onExpandedChangeRef.current(false);
            }
        };
        document.addEventListener("keydown", onKey, true);
        document.addEventListener("pointerdown", onPointer, true);
        return () => {
            document.removeEventListener("keydown", onKey, true);
            document.removeEventListener("pointerdown", onPointer, true);
        };
    }, [expanded]);

    const label = useMemo(() => (
        intent === "remote_maintenance"
            ? (remoteHost
                ? localizeText(lang, `Remote maintenance · ${remoteHost}`, `远程维护 · ${remoteHost}`, `遠端維護 · ${remoteHost}`)
                : localizeText(lang, "Remote maintenance", "远程维护", "遠端維護"))
            : remote
            ? (remoteHost
                ? localizeText(lang, `Remote · ${remoteHost}`, `远程 · ${remoteHost}`, `遠端 · ${remoteHost}`)
                : localizeText(lang, "Remote coding", "远程编程", "遠端程式"))
            : localizeText(lang, "Coding", "编程", "程式")
    ), [intent, lang, remote, remoteHost]);

    // Keep test-friendly long names available via title + sr-only text.
    const longTitle = useMemo(() => (
        intent === "remote_maintenance"
            ? (remoteHost
                ? localizeText(lang, `Remote maintenance task · ${remoteHost}`, `远程维护任务 · ${remoteHost}`, `遠端維護任務 · ${remoteHost}`)
                : localizeText(lang, "Remote maintenance task", "远程维护任务", "遠端維護任務"))
            : remote
            ? (remoteHost
                ? localizeText(lang, `Remote coding environment · ${remoteHost}`, `远程编程环境 · ${remoteHost}`, `遠端程式開發環境 · ${remoteHost}`)
                : localizeText(lang, "Remote coding environment", "远程编程环境", "遠端程式開發環境"))
            : localizeText(lang, "Coding environment", "编程环境", "程式環境")
    ), [intent, lang, remote, remoteHost]);

    // Prefer step progress on the chip; pending/conflict badges carry those states.
    const status = useMemo(
        () => deriveChipStatus(lang, stepStatuses, false, preparing, prepareMode, false, executionLive),
        [lang, stepStatuses, preparing, prepareMode, executionLive],
    );
    // Hide idle "Ready" to keep the chip compact when nothing is happening.
    const showStatusText = useMemo(() => {
        if (preparing && prepareMode === "new-agent") return true;
        if (stepStatuses.length > 0) return true;
        return false;
    }, [preparing, prepareMode, stepStatuses.length]);

    const bannerTestId = remote ? "remote-coding-env-banner" : "coding-env-banner";
    const chipTitle = useMemo(
        () => [longTitle, envDescription].filter(Boolean).join("\n\n"),
        [longTitle, envDescription],
    );
    const ariaLabel = useMemo(() => {
        const parts = [longTitle];
        if (showStatusText) parts.push(status);
        if (pendingApproval) parts.push(localizeText(lang, "plan pending approval", "计划待批准", "計畫待批准"));
        if (conflictCount > 0) {
            parts.push(localizeText(lang, `${conflictCount} conflicts`, `${conflictCount} 个冲突`, `${conflictCount} 個衝突`));
        }
        if (expanded) parts.push(localizeText(lang, "expanded", "已展开", "已展開"));
        else parts.push(localizeText(lang, "collapsed", "已收起", "已收起"));
        return parts.filter(Boolean).join(" · ");
    }, [longTitle, showStatusText, status, pendingApproval, conflictCount, expanded, lang]);

    const toggle = () => {
        if (Date.now() < suppressClickUntilRef.current) return;
        if (lockExpanded && expanded) return;
        onExpandedChange(!expanded);
    };

    // Clamp a candidate delta so the collapsed chip stays inside the parent box.
    const clampDragDelta = (x: number, y: number): { x: number; y: number } => {
        const root = rootRef.current;
        const parent = root?.parentElement;
        if (!root || !parent) return { x, y };
        const pr = parent.getBoundingClientRect();
        // Unmeasured layout (e.g. jsdom): skip clamping rather than pinning to 0.
        if (pr.width <= 0 || pr.height <= 0) return { x, y };
        const rr = root.getBoundingClientRect();
        // Chip rest position: right edge 10px from parent right, top at defaultTop.
        const restLeft = pr.right - 10 - rr.width;
        const minX = pr.left + CHIP_DRAG_MARGIN - restLeft;
        const maxX = 0;
        const minY = CHIP_DRAG_MARGIN - defaultTop;
        const maxY = pr.height - CHIP_DRAG_MARGIN - defaultTop - rr.height;
        return {
            x: Math.min(maxX, Math.max(minX, x)),
            y: Math.min(maxY, Math.max(minY, y)),
        };
    };

    /** Shared drag session for the collapsed chip AND the expanded panel
     *  header (GoalChecklistOverlay pattern): document-level listeners with
     *  cleanup, multi-pointer retirement, time-windowed click suppression. */
    const beginDrag = (e: ReactPointerEvent) => {
        if (e.button !== 0) return;
        // A second pointer can arrive mid-drag (multi-touch): retire the old
        // session's document listeners so they cannot outlive their pointer.
        dragCleanupRef.current?.();
        dragSessionRef.current = {
            pointerId: e.pointerId,
            startX: e.clientX,
            startY: e.clientY,
            baseX: dragDeltaRef.current.x,
            baseY: dragDeltaRef.current.y,
            dragging: false,
        };
        const onMove = (ev: PointerEvent) => {
            const session = dragSessionRef.current;
            if (!session || ev.pointerId !== session.pointerId) return;
            const dx = ev.clientX - session.startX;
            const dy = ev.clientY - session.startY;
            if (!session.dragging && Math.hypot(dx, dy) < CHIP_DRAG_THRESHOLD) return;
            session.dragging = true;
            setDragDelta(clampDragDelta(session.baseX + dx, session.baseY + dy));
        };
        const onUp = (ev: PointerEvent) => {
            const session = dragSessionRef.current;
            if (!session || ev.pointerId !== session.pointerId) return;
            if (session.dragging) suppressClickUntilRef.current = Date.now() + 300;
            dragSessionRef.current = null;
            cleanup();
        };
        const cleanup = () => {
            dragCleanupRef.current = null;
            document.removeEventListener("pointermove", onMove, true);
            document.removeEventListener("pointerup", onUp, true);
            document.removeEventListener("pointercancel", onUp, true);
        };
        document.addEventListener("pointermove", onMove, true);
        document.addEventListener("pointerup", onUp, true);
        document.addEventListener("pointercancel", onUp, true);
        dragCleanupRef.current = cleanup;
    };

    const onChipPointerDown = (e: React.PointerEvent<HTMLButtonElement>) => {
        // Drag the collapsed chip; the expanded panel drags from its header.
        if (expanded) return;
        beginDrag(e);
    };

    const onHeadPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
        // Controls inside the header (收起) must not start a drag.
        if (e.target instanceof Element && e.target.closest("button")) return;
        beginDrag(e);
    };

    const rootStyle = useMemo((): CSSProperties => ({
        position: "absolute",
        top: defaultTop,
        right: 10,
        // No bottom pin in either state: the expanded panel must be free to
        // drag vertically (GoalChecklistOverlay precedent). The column box
        // bounds it instead (percentages on an absolute element resolve
        // against the positioned ancestor) and the drag clamp keeps it inside.
        maxHeight: `min(566px, calc(100% - ${defaultTop + 12}px))`,
        ...(dragDelta.x !== 0 || dragDelta.y !== 0
            ? { transform: `translate(${dragDelta.x}px, ${dragDelta.y}px)` }
            : null),
        zIndex: 40,
        display: "flex",
        flexDirection: "column",
        alignItems: "flex-end",
        gap: 6,
        maxWidth: "min(420px, calc(100% - 16px))",
        // Let chat scroll/select under the empty area of this root.
        pointerEvents: "none",
    }), [defaultTop, dragDelta]);

    const chipStyle = useMemo((): CSSProperties => ({
        pointerEvents: "auto",
        position: "relative",
        display: "inline-flex",
        alignItems: "center",
        gap: 6,
        maxWidth: "min(320px, calc(100vw - 24px))",
        minHeight: 36,
        padding: "0 10px 0 6px",
        borderRadius: 10,
        border: `1px solid ${expanded ? chrome.accent : chrome.border}`,
        background: chrome.surface,
        color: t.text,
        boxShadow: t.isDark
            ? "0 4px 14px rgba(0,0,0,0.35)"
            : "0 4px 14px rgba(15,23,42,0.10)",
        cursor: lockExpanded && expanded ? "default" : "pointer",
        // Let pointermove drive chip dragging on touch instead of scrolling.
        touchAction: expanded ? "auto" : "none",
        fontSize: 11,
        lineHeight: 1,
        fontFamily: "inherit",
        flexShrink: 0,
    }), [expanded, chrome.accent, chrome.border, chrome.surface, t.text, t.isDark, lockExpanded]);

    const popoverStyle = useMemo((): CSSProperties => ({
        // Theme-derived chrome published as custom properties so the scoped
        // control styles (110-mc-app-shell.css) own hover/active/disabled
        // states — inline colors would lock them (the --capc-gate-* pattern).
        ...({
            "--cwcp-accent": chrome.accent,
            "--cwcp-accent-strong": chrome.accentStrong,
            "--cwcp-muted": chrome.muted,
            "--cwcp-line": chrome.border,
            "--cwcp-chip-active": chrome.chipActiveBg,
            "--cwcp-btn-bg": chrome.btnPrimaryBg,
            "--cwcp-btn-fg": chrome.btnPrimaryFg,
        } as CSSProperties),
        pointerEvents: "auto",
        width: "min(420px, calc(100vw - 32px))",
        maxWidth: "100%",
        // Shrink inside the height-bounded flex root and scroll; no own
        // max-height (percentages would resolve against this content-sized box).
        minHeight: 0,
        flex: "0 1 auto",
        overflow: "auto",
        overflowX: "hidden",
        overscrollBehavior: "contain",
        padding: "12px 14px",
        borderRadius: 14,
        border: `1px solid ${chrome.border}`,
        background: chrome.surface,
        color: t.text,
        boxShadow: t.isDark
            ? "0 16px 40px rgba(0,0,0,0.45), 0 0 0 1px rgba(148,163,184,0.12)"
            : "0 12px 30px rgba(27, 56, 93, 0.14)",
        fontSize: 12,
        lineHeight: 1.4,
    }), [chrome.accent, chrome.accentStrong, chrome.muted, chrome.border, chrome.chipActiveBg, chrome.btnPrimaryBg, chrome.btnPrimaryFg, chrome.surface, t.text, t.isDark]);

    // The header is an in-page drag handle, not a window-drag region: mark it
    // no-drag so the frameless shell never arms a native move from it.
    const headNoDrag = windowNoDragRegionProps();

    return (
        <div
            ref={rootRef}
            data-testid="coding-control-float-root"
            data-expanded={expanded ? "true" : "false"}
            style={rootStyle}
        >
            {/* Chip first so it stays pinned at the top-right while the popover drops below. */}
            <button
                type="button"
                data-testid={bannerTestId}
                aria-label={ariaLabel}
                aria-expanded={expanded}
                aria-haspopup="dialog"
                aria-controls={expanded ? popoverId : undefined}
                title={chipTitle}
                data-env-description={envDescription || ""}
                onClick={toggle}
                onPointerDown={onChipPointerDown}
                style={chipStyle}
            >
                <span
                    aria-hidden="true"
                    style={{
                        display: "inline-flex",
                        alignItems: "center",
                        justifyContent: "center",
                        width: 18,
                        height: 18,
                        borderRadius: 5,
                        flexShrink: 0,
                        background: chrome.iconWellBg,
                        color: chrome.accentStrong,
                        border: `1px solid ${chrome.border}`,
                        boxSizing: "border-box",
                    }}
                >
                    {remote ? (
                        <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
                            <rect x="2.5" y="4" width="11" height="8" rx="1.5" stroke="currentColor" strokeWidth="1.4" />
                            <path d="M5 7h3M5 9.5h5" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
                            <path d="m10.5 7 1.5 1.2L10.5 9.4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
                        </svg>
                    ) : (
                        <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
                            <path d="M5.5 4.5 2.5 8l3 3.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
                            <path d="m10.5 4.5 3 3.5-3 3.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
                            <path d="m9 3.5-2 9" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                        </svg>
                    )}
                </span>
                <span style={{ fontWeight: 700, color: chrome.accentStrong, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" }}>{label}</span>
                {showStatusText && (
                    <span
                        aria-live="polite"
                        style={{ color: chrome.muted, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis", maxWidth: 96 }}
                    >
                        {status}
                    </span>
                )}
                {pendingApproval && (
                    <span
                        data-testid="coding-control-chip-pending"
                        style={{
                            fontSize: 10,
                            fontWeight: 700,
                            color: chrome.accentStrong,
                            background: chrome.chipActiveBg,
                            borderRadius: 999,
                            padding: "2px 6px",
                            whiteSpace: "nowrap",
                        }}
                    >
                        {localizeText(lang, "Pending", "待批", "待批")}
                    </span>
                )}
                {conflictCount > 0 && (
                    <span
                        data-testid="coding-control-chip-conflicts"
                        className="cwcp-conflict-chip"
                    >
                        {localizeText(lang, `Conflict ${conflictCount}`, `冲突 ${conflictCount}`, `衝突 ${conflictCount}`)}
                    </span>
                )}
                <span
                    aria-hidden="true"
                    style={{
                        color: chrome.muted,
                        fontSize: 10,
                        transform: expanded ? "rotate(180deg)" : "none",
                        transition: "transform 0.12s ease",
                        flexShrink: 0,
                    }}
                >
                    ▾
                </span>
                {/* Hidden long title for legacy tests that scan textContent. */}
                <span style={srOnlyStyle}>{longTitle}</span>
            </button>

            {expanded && (
                <div
                    id={popoverId}
                    data-testid="coding-control-popover"
                    role="dialog"
                    aria-label={longTitle}
                    aria-modal="false"
                    style={popoverStyle}
                >
                    <div
                        data-testid="coding-control-popover-head"
                        data-window-no-drag={headNoDrag["data-window-no-drag"]}
                        onPointerDown={onHeadPointerDown}
                        style={{
                            ...headNoDrag.style,
                            display: "flex",
                            alignItems: "center",
                            gap: 8,
                            position: "sticky",
                            top: 0,
                            zIndex: 1,
                            // Bleed over the popover padding so the handle bar
                            // spans the full panel width (sticky at top: 0).
                            margin: "-12px -14px 0",
                            padding: "12px 14px 10px",
                            borderBottom: `1px solid ${chrome.border}`,
                            background: "var(--theme-surface)",
                            borderTopLeftRadius: 13,
                            borderTopRightRadius: 13,
                            cursor: "grab",
                            userSelect: "none",
                            touchAction: "none",
                        }}
                    >
                        <span
                            aria-hidden="true"
                            title={localizeText(lang, "Drag to move the panel", "拖动移动面板", "拖動移動面板")}
                            style={{
                                display: "inline-flex",
                                alignItems: "center",
                                color: chrome.muted,
                                opacity: 0.65,
                                flexShrink: 0,
                            }}
                        >
                            <svg width="8" height="12" viewBox="0 0 8 12" fill="currentColor">
                                <circle cx="2" cy="2" r="1.1" />
                                <circle cx="6" cy="2" r="1.1" />
                                <circle cx="2" cy="6" r="1.1" />
                                <circle cx="6" cy="6" r="1.1" />
                                <circle cx="2" cy="10" r="1.1" />
                                <circle cx="6" cy="10" r="1.1" />
                            </svg>
                        </span>
                        <strong
                            style={{
                                fontWeight: 600,
                                color: chrome.accentStrong,
                                fontSize: 12,
                                flex: 1,
                                minWidth: 0,
                                overflow: "hidden",
                                textOverflow: "ellipsis",
                                whiteSpace: "nowrap",
                            }}
                        >
                            {longTitle}
                        </strong>
                        {!lockExpanded && (
                            <button
                                type="button"
                                data-testid="coding-control-popover-close"
                                className="cwcp-head-close"
                                onClick={() => onExpandedChange(false)}
                            >
                                {localizeText(lang, "Close", "收起", "收起")}
                            </button>
                        )}
                    </div>
                    {children}
                </div>
            )}
        </div>
    );
}

/** Section header used inside the coding control popover. */
export function CodingControlSection({
    title,
    chrome,
    children,
    testId,
}: {
    title: string;
    chrome: CodingBannerChrome;
    children: ReactNode;
    testId?: string;
}) {
    return (
        <div data-testid={testId} className="cwcp-section">
            <div
                style={{
                    fontSize: 10,
                    fontWeight: 700,
                    letterSpacing: "0.05em",
                    color: chrome.muted,
                    marginBottom: 8,
                }}
            >
                {title}
            </div>
            {children}
        </div>
    );
}
