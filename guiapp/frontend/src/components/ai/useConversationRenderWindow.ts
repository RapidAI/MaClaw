import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { isAwayFromBottom } from "./assistantOutputScrollLogic";
import {
    CONVERSATION_RENDER_BLANK_PX,
    CONVERSATION_RENDER_PRELOAD_SCREENS,
    TRANSCRIPT_WINDOW_ADJUSTING_ATTR,
    cssPerVisualPx,
    conversationRenderCanWindow,
    conversationRenderLoadStart,
    conversationRenderTrimCeilingPx,
    conversationRenderTrimStart,
    conversationRenderTurnStart,
    type ConversationRenderWindowMessage,
} from "./conversationRenderWindow";

/**
 * Keeps only the last screens of the live transcript in the DOM.
 *
 * The message array is untouched — the caller passes the whole hot window and
 * renders `messages.slice(windowStart)`. Everything above is replaced by one
 * spacer of exactly the removed height, so scrollbar geometry, the scroll
 * position and the session locator keep working.
 *
 * A trim measures the prefix that is about to unmount and grows the spacer in
 * the same commit, so scrollHeight never collapses for a frame. Anchor restore
 * reads that collapse as drift and parks the reader in the hole (white screen
 * on scroll-up). The measure is the direct children of those rows, in CSS
 * pixels. offsetTop is already CSS; rects are converted with
 * offsetHeight / visual height because `.app-scale-layer` scales them. The
 * scroll-up offset uses that same ratio: the blank threshold and the viewport
 * are CSS pixels. The margin that collapses
 * out of that border-box span is included, because unmounting the prefix
 * removes it. The scrollHeight-delta path remains only when a prefix row has
 * no geometry (jsdom, a row that is not in the DOM). While that path is in
 * flight the scroller carries TRANSCRIPT_WINDOW_ADJUSTING_ATTR and anchor
 * restore stands down.
 *
 * A load correction can still under-subtract the spacer when the newly mounted
 * rows have not taken their real height yet. The blank-area branch and the
 * nothing-unmounted invariant clear that leftover.
 *
 * The mounted range is a function of the scrollport's position: pinned at the
 * tail keeps the viewport plus two screens, and scrolling up extends the
 * window as the viewport approaches the spacer. Scroll offset changes without
 * a React commit (an idle transcript does not re-render), so the scrollport's
 * own scroll events record whether the reader is away from the tail. The
 * follow latch is not an input. Another listener publishes it, and a
 * programmatic return to the bottom does not clear it, so a trim that waited
 * on the latch would keep the whole prefix mounted after the reader was
 * already back on the tail. The mark starts clear: the first layout is the
 * pinned transcript, before scrollTop has been written. A scroll that leaves
 * the tail sets the mark before any early return, and the mark stays through
 * the layout React flushes after the listener, so that correction does not
 * trim the rows just mounted. While a spacer correction is in flight the
 * document is collapsed, so every position looks pinned. That reading does
 * not clear an away mark and does not record scrollTop; only a move that is
 * actually away is recorded. The follow latch uses that same split: a pinned
 * reading while the adjusting attribute is set must not clear it, or the
 * next token pins the reader and the trim parks the viewport in the spacer.
 * The attribute stays up through the commit that actually changes the
 * spacer. Clearing it when the shrink is only scheduled lets that commit's
 * clamp drop the latch. An away reading during the correction latches a
 * follower even without a wheel, because the window keeps the rows they
 * entered. The return to the tail is decided once the rows and the spacer agree. A
 * later scroll back on the tail, with geometry consistent, clears the mark
 * and trims in that same event. A decision taken
 * only on commits leaves the reader inside the spacer — the blank page —
 * until some unrelated render happens to look.
 *
 * The listener attaches after paint, and assigning scrollTop does not always
 * deliver scroll. Once this scrollport has been on the tail (a scroll that
 * was not away, or the trim that pins scrollTop to scrollHeight), a commit
 * whose scrollTop moved up trusts the live 80px position. Before that
 * observation, scrollTop 0 is the unread first layout and still trims. An
 * unchanged scrollTop keeps the mark: tail growth looks away until the
 * follow pin runs, and the reader did not move. A larger scrollTop that is
 * still away keeps the mark too. The follow pin advances scrollTop, and the
 * next commit's growth sits below that pin, so the distance looks away while
 * the reader stayed. Landing on the tail clears the mark.
 *
 * A scroll, and a later commit at that same scrollTop, still more than one
 * viewport below the body skips layout. The body's top edge is cached from
 * the same CSS offset the blank check uses (scrollTop + offset, 0 = unknown).
 * A stable pinned layout remembers it once when the cache is empty; a layout
 * that actually measures refreshes it. A window or spacer mutation drops it.
 * The scroll handler records every scrollTop, including the follow pin, so
 * the following token commit — same position, same message count, still a
 * full viewport below that edge — returns before scrollHeight and
 * getBoundingClientRect.
 * Tail growth does not move the body's content-Y. The crossing itself still
 * decides synchronously. A frame delay would paint the spacer first.
 *
 * evaluate does not run while a window or spacer update is scheduled and the
 * DOM has not caught up. Rows and the spacer disagree in that gap, and a
 * scroll re-entered from the geometry read (or from the trim pin writing
 * scrollTop) would mount the whole prefix off the hole.
 */
interface ConversationRenderWindowOptions<T extends ConversationRenderWindowMessage> {
    containerRef: { readonly current: HTMLDivElement | null };
    messages: T[];
    /** Reset identity: a different conversation never reuses the old window. */
    conversationKey: string;
    /** Same cover flag the scroll hook uses: a covered transcript is not measured. */
    suspendedRef?: { readonly current: boolean };
    enabled: boolean;
    /** Wrapper holding the message rows; defaults to the shared transcript body class. */
    bodySelector?: string;
}

/**
 * One window change is followed by a second commit that reconciles the spacer
 * with the measured scrollHeight delta, then (for trims) re-pins the bottom.
 */
type SpacerCorrection =
    | { kind: "trim"; contentPx: number; previousStartId: string | null }
    | { kind: "load"; contentPx: number; mountedIds: string[] }
    | { kind: "trim-pin" };

export interface ConversationRenderWindow<T extends ConversationRenderWindowMessage> {
    /** First message index that owns DOM nodes; always 0 or a user turn start. */
    windowStart: number;
    /** Pixels of unmounted transcript above the window. Rendered as one spacer div. */
    spacerPx: number;
    spacerRef: React.MutableRefObject<HTMLDivElement | null>;
    /**
     * Expand the window so `id` is mounted. Returns false when the row is
     * already mounted (or unknown), so the caller can fall back to the archive.
     */
    revealMessage: (id: string) => boolean;
}

function indexOfRow<T extends { id: string }>(messages: T[], id: string | null): number {
    if (!id) return 0;
    return messages.findIndex((message) => message.id === id);
}

/** Longest message id for which `testId` is one of that row's test ids. */
function longestOwnedId(testId: string, ids: readonly string[]): string {
    let best = "";
    for (let i = 0; i < ids.length; i += 1) {
        const id = ids[i];
        if (id.length <= best.length) continue;
        if (testId.endsWith(`-${id}`)) best = id;
    }
    return best;
}

function stylePx(style: CSSStyleDeclaration, edge: "marginTop" | "marginBottom"): number {
    const value = parseFloat(style[edge]);
    return Number.isFinite(value) ? value : 0;
}

/**
 * Margin that disappears with the prefix. Margins between the measured rows are
 * already inside the border-box span; the leading margin is not, and the
 * trailing margin only disappears by the part that exceeds the next sibling's
 * margin (the two collapse).
 */
function outsideMarginPx(first: HTMLElement, last: HTMLElement): number {
    const firstStyle = getComputedStyle(first);
    const lastStyle = first === last ? firstStyle : getComputedStyle(last);
    const leadMargin = stylePx(firstStyle, "marginTop");
    const tailMargin = stylePx(lastStyle, "marginBottom");
    const previous = first.previousElementSibling;
    let lead = leadMargin;
    if (previous instanceof HTMLElement) {
        const previousMargin = stylePx(getComputedStyle(previous), "marginBottom");
        lead = Math.max(previousMargin, leadMargin) - previousMargin;
    }
    const next = last.nextElementSibling;
    let tail = tailMargin;
    if (next instanceof HTMLElement) {
        const nextMargin = stylePx(getComputedStyle(next), "marginTop");
        tail = Math.max(tailMargin, nextMargin) - nextMargin;
    }
    return lead + tail;
}

/**
 * Border-box span of the prefix in CSS pixels. offsetTop is already CSS and
 * ignores the scale transform; rects are the fallback when the rows have no
 * layout parent (jsdom).
 */
function borderSpanCssPx(first: HTMLElement, last: HTMLElement): number {
    const sameParent = first.offsetParent !== null && first.offsetParent === last.offsetParent;
    if (sameParent && first.offsetHeight > 0 && last.offsetHeight > 0 && (first === last || last.offsetTop > first.offsetTop)) {
        const span = last.offsetTop + last.offsetHeight - first.offsetTop;
        if (span > 0) return span;
    }
    const visual = last.getBoundingClientRect().bottom - first.getBoundingClientRect().top;
    if (!(visual > 0)) return 0;
    return visual * cssPerVisualPx(first);
}

export interface PrefixMeasure {
    /** Total CSS-pixel height the unmounted prefix owned. */
    totalPx: number;
    /**
     * Per-row shares, keyed by message id. The shares always sum to totalPx:
     * rows are settled when they unmount (images decoded, diagrams rendered),
     * so these are the FINAL heights the rows grow back to when remounted.
     * The spacer shrink on load is therefore exact instead of a measurement
     * taken before async content has re-laid out — the open-loop error that
     * left a phantom blank band in the spacer (white screen on scroll-up).
     */
    rowPx: Map<string, number>;
}

/**
 * CSS-pixel height of the prefix a trim is about to unmount, or null when a
 * row has no layout. null sends the caller down the scrollHeight-delta path.
 * Per-row shares use consecutive offsetTop deltas, which price collapsed
 * margins exactly; without layout the total is split proportionally so the
 * shares still sum to the total.
 */
function measurePrefixRows(body: Element, messages: ConversationRenderWindowMessage[], from: number, to: number): PrefixMeasure | null {
    if (to <= from) return null;
    const ids: string[] = [];
    for (let i = from; i < to; i += 1) {
        const id = messages[i]?.id;
        if (!id) return null;
        ids.push(id);
    }
    const childOf = new Map<string, HTMLElement>();
    for (const child of body.children) {
        if (!(child instanceof HTMLElement)) continue;
        let owner = longestOwnedId(child.getAttribute("data-testid") || "", ids);
        // A child that already has its own testid is the row (or a sibling such
        // as the coding timeline). Only a testid-less wrap hides the row id on
        // a descendant, and only that wrap is worth walking.
        if (!owner && !child.hasAttribute("data-testid")) {
            const nodes = child.querySelectorAll("[data-testid]");
            for (const node of nodes) {
                const id = longestOwnedId(node.getAttribute("data-testid") || "", ids);
                if (id.length > owner.length) owner = id;
            }
        }
        if (owner && !childOf.has(owner)) childOf.set(owner, child);
    }
    const rows: HTMLElement[] = [];
    const measuredIds: string[] = [];
    const hiddenZeroIds: string[] = [];
    const seen = new Set<HTMLElement>();
    for (let i = 0; i < ids.length; i += 1) {
        const id = ids[i];
        const row = childOf.get(id);
        if (!row) {
            // While GoalChecklistOverlay owns the card, transcript rendering
            // returns null for goalChecklist rows. Treat those as 0px instead
            // of forcing every trim during /goal onto the scrollHeight-delta
            // fallback path (which bypasses measured guards and drops the ledger).
            if (messages[from + i]?.kind === "goalChecklist") {
                hiddenZeroIds.push(id);
                continue;
            }
            return null;
        }
        // Two ids climbing to one element would skip height.
        if (seen.has(row)) return null;
        if (!(row.offsetHeight > 0)) {
            const rect = row.getBoundingClientRect();
            if (!(rect.bottom > rect.top)) return null;
        }
        seen.add(row);
        rows.push(row);
        measuredIds.push(id);
    }
    if (rows.length === 0) return null;
    let first = rows[0];
    let last = rows[0];
    for (let i = 1; i < rows.length; i += 1) {
        const row = rows[i];
        if (first.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_PRECEDING) first = row;
        if (last.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING) last = row;
    }
    const span = borderSpanCssPx(first, last);
    if (!(span > 0)) return null;
    const cssPx = span + outsideMarginPx(first, last);
    const totalPx = cssPx > 0 ? Math.round(cssPx) : 0;
    if (!(totalPx > 0)) return null;
    // Per-row shares. The document-order walk pairs each row with the next
    // row's top; that delta prices the row's box plus the collapsed margin
    // below it exactly, so boundaries that split a batch stay consistent.
    const ordered = rows
        .map((row, index) => ({ row, id: measuredIds[index] }))
        .sort((a, b) => {
            const position = a.row.compareDocumentPosition(b.row);
            if (position & Node.DOCUMENT_POSITION_PRECEDING) return 1;
            if (position & Node.DOCUMENT_POSITION_FOLLOWING) return -1;
            return 0;
        });
    const canUseTops = ordered.length > 1 && ordered.every((entry) => entry.row.offsetParent !== null);
    const raw: number[] = ordered.map((entry, i) => {
        if (canUseTops && i < ordered.length - 1) {
            const delta = ordered[i + 1].row.offsetTop - entry.row.offsetTop;
            if (delta > 0) return delta;
        }
        return Math.max(1, entry.row.offsetHeight || 0);
    });
    const rawTotal = raw.reduce((sum, value) => sum + value, 0);
    // Scale the shares onto the measured total and let the last row absorb
    // rounding, so the entries always sum to exactly totalPx.
    const shares = new Map<string, number>();
    for (const id of hiddenZeroIds) shares.set(id, 0);
    let assigned = 0;
    for (let i = 0; i < ordered.length; i += 1) {
        const share = i === ordered.length - 1
            ? totalPx - assigned
            : Math.max(0, Math.round((raw[i] / rawTotal) * totalPx));
        shares.set(ordered[i].id, share);
        assigned += share;
    }
    return { totalPx, rowPx: shares };
}

interface CachedConversationWindow {
    startId: string;
    spacerPx: number;
    firstId: string;
    startIdx: number;
    compactedPrefixCount: number;
    ledger: Map<string, number>;
}

function resolveCachedWindow<T extends ConversationRenderWindowMessage>(
    cache: Map<string, CachedConversationWindow>,
    conversationKey: string,
    messages: T[],
): { startId: string; spacerPx: number; startIdx: number; ledger: Map<string, number> } | null {
    const cached = cache.get(conversationKey);
    if (!cached || messages.length === 0 || (messages[0]?.id || "") !== cached.firstId) {
        return null;
    }
    const curStartIdx = indexOfRow(messages, cached.startId);
    if (curStartIdx !== cached.startIdx) return null;
    let compactedPrefixCount = 0;
    for (let i = 0; i < curStartIdx; i += 1) {
        if ((messages[i] as { compactedToolTurn?: boolean })?.compactedToolTurn) compactedPrefixCount += 1;
    }
    if (compactedPrefixCount !== cached.compactedPrefixCount) return null;
    return { startId: cached.startId, spacerPx: cached.spacerPx, startIdx: curStartIdx, ledger: cached.ledger };
}

export function useConversationRenderWindow<T extends ConversationRenderWindowMessage>({
    containerRef,
    messages,
    conversationKey,
    suspendedRef,
    enabled,
    bodySelector,
}: ConversationRenderWindowOptions<T>): ConversationRenderWindow<T> {
    const spacerRef = useRef<HTMLDivElement | null>(null);
    const [startId, setStartId] = useState<string | null>(null);
    const [spacerPx, setSpacerPx] = useState(0);
    const pendingRef = useRef<SpacerCorrection | null>(null);
    // True from scheduling a window or spacer update until the layout that
    // sees the matching DOM. See the file comment.
    const deferEvaluateRef = useRef(false);
    // True when a conversation switch just queued a setStartId/setSpacerPx
    // update so the trailing layout pass skips measuring the outgoing DOM.
    const switchSyncPendingRef = useRef(false);
    // CSS content-Y of the body's top edge (the spacer's bottom, plus any
    // banner). 0 is unknown, never "the spacer ends at the origin".
    const spacerBottomRef = useRef(0);
    // The latest scroll was away from the tail. Trim reads this, not the
    // follow latch: that latch is another listener and stays set when a
    // programmatic pin returns the reader to the bottom. Updated on every
    // scroll whose rows and spacer agree, before any early return, so the
    // layout after this listener sees the position. While a correction is in
    // flight only an away reading is stored: a pinned reading is the collapsed
    // document, and clearing the mark there keeps a trim the reader already
    // left. Starts clear so the first layout trims before scrollTop exists.
    const readerAwayRef = useRef(false);
    // True once this scrollport has sat on the tail. Before that, scrollTop 0
    // is the first layout and must still trim. After that, a commit whose
    // scrollTop moved up trusts the live 80px position. A larger scrollTop
    // that is still away keeps the mark: that is the follow pin, not a gesture.
    const pinnedOnceRef = useRef(false);
    // scrollTop and message count of the last decision. Equal inputs, with the
    // reader still a full viewport below the cached body edge, have nothing
    // new to measure.
    const observedScrollTopRef = useRef(0);
    const observedMessageCountRef = useRef(-1);
    const prevConversationKeyRef = useRef(conversationKey);
    const prevMessagesRef = useRef(messages);
    if (prevConversationKeyRef.current === conversationKey) {
        prevMessagesRef.current = messages;
    }
    const messagesRef = useRef(messages);
    messagesRef.current = messages;
    const startIdRef = useRef<string | null>(startId);
    startIdRef.current = startId;
    const spacerPxRef = useRef(spacerPx);
    spacerPxRef.current = spacerPx;
    const enabledRef = useRef(enabled);
    enabledRef.current = enabled;
    const bodyCacheRef = useRef<{ container: HTMLElement; body: Element } | null>(null);
    // A locator jump reveals a row that then waits one effect pass before the
    // scroller parks on it. Trimming in that gap would unmount it again.
    const trimHoldUntilRef = useRef(0);
    // A trim whose measured prefix is corrupt geometry. Holding stops the
    // layout effect from scheduling the same trim again on the revert render.
    const geometryHoldRef = useRef(false);
    // Per-row heights measured when rows unmount. Rows are settled then, so
    // these are the final heights they grow back to on remount; the load
    // correction shrinks the spacer by these exact amounts instead of a
    // mount-time measurement taken before images and diagrams have re-laid
    // out. The mount-time delta under-measures systematically, and each
    // batch left the shortfall in the spacer as a phantom blank band — the
    // white screen scroll-up walked into.
    const ledgerRef = useRef(new Map<string, number>());
    // Scroll compensation for window mutations while the reader is away.
    // Rows insert above the viewport across two correction commits (mount,
    // then spacer shrink); the spacer is never exact in flight, so the
    // content the reader is looking at would jump by each commit's height
    // delta. Every change is above the viewport, so the scrollHeight delta
    // of a correction commit IS the displacement of the kept rows: adding it
    // back to scrollTop in the same layout pass keeps the viewport exactly
    // stable, independent of measurement exactness or native anchoring.
    const compBaseRef = useRef<{ scrollHeight: number; active: boolean }>({ scrollHeight: 0, active: false });
    // Per-conversation snapshot of the settled window so switching back to a
    // long task keeps its trimmed DOM window instead of mounting the full hot
    // transcript and immediately re-trimming it on the next commit. Tracks the
    // prefix shape (firstId, index, compacted count) so a compacted prefix
    // never restores a stale spacer height.
    const windowCacheRef = useRef<Map<string, CachedConversationWindow>>(new Map());

    // Read-only lookup for the first render after a conversation switch: React
    // state still holds the outgoing conversation's window until useLayoutEffect
    // commits, which would otherwise drop windowStart to 0 (mounting the entire
    // transcript only to unmount it one commit later) and flash a stale spacer.
    const isSwitchingConversation = prevConversationKeyRef.current !== conversationKey;
    const switchTargetWindow = isSwitchingConversation
        ? resolveCachedWindow(windowCacheRef.current, conversationKey, messages)
        : null;
    const effectiveStartId = isSwitchingConversation ? (switchTargetWindow?.startId ?? null) : startId;
    const effectiveSpacerPx = isSwitchingConversation ? (switchTargetWindow?.spacerPx ?? 0) : spacerPx;

    // Before paint: restore the target conversation's last window if known
    // and its unmounted prefix is unchanged; otherwise clear so a switched
    // conversation never inherits a stale spacer height for a frame.
    useLayoutEffect(() => {
        const prevKey = prevConversationKeyRef.current;
        const prevMsgs = prevMessagesRef.current;
        if (prevKey !== conversationKey) {
            const prevStartId = startIdRef.current;
            const prevSpacerPx = spacerPxRef.current;
            const prevStartIdx = prevStartId ? indexOfRow(prevMsgs, prevStartId) : -1;
            if (prevStartId && prevSpacerPx > 0 && prevStartIdx > 0) {
                let compactedPrefixCount = 0;
                for (let i = 0; i < prevStartIdx; i += 1) {
                    if ((prevMsgs[i] as { compactedToolTurn?: boolean })?.compactedToolTurn) compactedPrefixCount += 1;
                }
                windowCacheRef.current.delete(prevKey);
                windowCacheRef.current.set(prevKey, {
                    startId: prevStartId,
                    spacerPx: prevSpacerPx,
                    firstId: prevMsgs[0]?.id || "",
                    startIdx: prevStartIdx,
                    compactedPrefixCount,
                    ledger: new Map(ledgerRef.current),
                });
                while (windowCacheRef.current.size > 20) {
                    const oldest = windowCacheRef.current.keys().next().value;
                    if (oldest === undefined) break;
                    windowCacheRef.current.delete(oldest);
                }
            } else {
                windowCacheRef.current.delete(prevKey);
            }
            prevConversationKeyRef.current = conversationKey;
        }
        prevMessagesRef.current = messagesRef.current;
        pendingRef.current = null;
        deferEvaluateRef.current = false;
        spacerBottomRef.current = 0;
        readerAwayRef.current = false;
        pinnedOnceRef.current = false;
        observedScrollTopRef.current = 0;
        observedMessageCountRef.current = -1;
        geometryHoldRef.current = false;
        ledgerRef.current.clear();
        compBaseRef.current = { scrollHeight: 0, active: false };
        containerRef.current?.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
        const cachedWindow = resolveCachedWindow(windowCacheRef.current, conversationKey, messagesRef.current);
        if (cachedWindow) {
            // Restore the per-row height ledger together with the cached
            // spacer so scrolling up after switching back to a long task
            // shrinks the spacer by the settled trim-time heights instead of
            // falling back to mount-time deltas that leave a blank band.
            ledgerRef.current = new Map(cachedWindow.ledger);
            if (startIdRef.current !== cachedWindow.startId || spacerPxRef.current !== cachedWindow.spacerPx) {
                switchSyncPendingRef.current = true;
                setStartId(cachedWindow.startId);
                setSpacerPx(cachedWindow.spacerPx);
            }
            return;
        }
        if (startIdRef.current !== null || spacerPxRef.current !== 0) {
            switchSyncPendingRef.current = true;
            setStartId(null);
            setSpacerPx(0);
        }
    }, [containerRef, conversationKey]);

    const switchStartIdx = switchTargetWindow ? switchTargetWindow.startIdx : 0;

    const windowStart = useMemo(() => {
        if (isSwitchingConversation) return switchStartIdx;
        const index = indexOfRow(messages, effectiveStartId);
        return index < 0 ? 0 : index;
    }, [messages, effectiveStartId, isSwitchingConversation, switchStartIdx]);

    // A fold into the archive can drop the window's first row. Fall back to the
    // start of what is left rather than slicing an index that moved.
    useLayoutEffect(() => {
        if (!startId) return;
        if (indexOfRow(messages, startId) >= 0) return;
        pendingRef.current = null;
        deferEvaluateRef.current = false;
        spacerBottomRef.current = 0;
        ledgerRef.current.clear();
        compBaseRef.current = { scrollHeight: 0, active: false };
        containerRef.current?.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
        setStartId(null);
        setSpacerPx(0);
    }, [containerRef, messages, startId]);

    const bodyOf = useCallback((container: HTMLElement): Element | null => {
        const cached = bodyCacheRef.current;
        if (cached && cached.container === container && cached.body.isConnected) return cached.body;
        const body = container.querySelector(bodySelector || ".mc-conversation-body");
        bodyCacheRef.current = body ? { container, body } : null;
        return body;
    }, [bodySelector]);

    const evaluate = useCallback(() => {
        // Rows and spacer disagree until the correction commit. A scroll in
        // that gap must not decide off the hole; the layout effect evaluates
        // again once they agree.
        if (pendingRef.current || deferEvaluateRef.current) return;
        if (!enabledRef.current || suspendedRef?.current) return;
        const container = containerRef.current;
        if (!container || !spacerRef.current) return;
        const viewportPx = container.clientHeight;
        if (!conversationRenderCanWindow(viewportPx)) return;
        const body = bodyOf(container);
        if (!body) return;
        const list = messagesRef.current;
        const currentStart = indexOfRow(list, startIdRef.current);
        if (currentStart < 0) return;
        const holdWindow = () => {
            deferEvaluateRef.current = true;
            spacerBottomRef.current = 0;
        };
        if (currentStart === 0 && spacerPxRef.current > 0) {
            // Invariant: nothing unmounted means no spacer. A load correction
            // can under-subtract when the new rows have not taken their height
            // yet; left alone that remainder is a blank band at the top.
            // The shrink commits on the next frame. Keep the adjusting
            // attribute until that layout, or the clamp looks like a return
            // to the tail and the follow latch drops.
            holdWindow();
            ledgerRef.current.clear();
            container.setAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR, "");
            // The leftover vanishes in one commit above the reader — every
            // mounted row shifts up by that much. Arm the same compensation
            // the load corrections use, or the backstop visibly jumps the
            // transcript it is cleaning up.
            compBaseRef.current = { scrollHeight: container.scrollHeight, active: true };
            setSpacerPx(0);
            return;
        }
        const scrollTop = container.scrollTop;
        const edge = spacerBottomRef.current;
        const previousScrollTop = observedScrollTopRef.current;
        const scrollMoved = scrollTop !== previousScrollTop;
        const preloadMarginPx = viewportPx * CONVERSATION_RENDER_PRELOAD_SCREENS;
        // Same inputs as the decision that cached this edge. Tail growth does
        // not move the body's content-Y, so a token commit here would only
        // repeat that layout.
        if (
            !scrollMoved
            && currentStart > 0
            && readerAwayRef.current
            && pinnedOnceRef.current
            && spacerPxRef.current > 0
            && edge > 0
            && viewportPx > 0
            && list.length === observedMessageCountRef.current
            && scrollTop >= edge + preloadMarginPx
        ) {
            return;
        }
        // A moved scrollTop is the position itself, once we have seen the tail.
        // Moving up is the reader. A larger scrollTop that is still away is
        // the follow pin plus growth that has not been pinned: the reader did
        // not leave, so the mark stands. Landing on the tail clears it.
        // An unmoved scrollTop keeps the mark, and scrollTop 0 on the first
        // layout is not a gesture. Learning the first pin still reads the
        // live position. If a cached trimmed window is already mounted with a
        // non-zero scrollTop away from the tail, treat the reader as away so
        // they cannot get stranded in the spacer before a tail pin arrives.
        if (!pinnedOnceRef.current || scrollMoved) {
            const awayNow = isAwayFromBottom(container);
            if (pinnedOnceRef.current && scrollMoved && (scrollTop < previousScrollTop || !awayNow)) {
                readerAwayRef.current = awayNow;
            } else if (!pinnedOnceRef.current && awayNow && currentStart > 0 && spacerPxRef.current > 0 && scrollTop > 0) {
                readerAwayRef.current = true;
            }
            if (!awayNow) pinnedOnceRef.current = true;
        }
        observedScrollTopRef.current = scrollTop;
        observedMessageCountRef.current = list.length;
        const scrollHeight = container.scrollHeight;
        const contentPx = Math.max(0, scrollHeight - spacerPxRef.current);
        const ceiling = conversationRenderTrimCeilingPx(viewportPx, list.length);

        // Rects are visual pixels under the app scale; the viewport and the
        // blank threshold are CSS pixels. Mixing them mounts the whole prefix
        // early, or skips a batch, whenever --ui-scale is not 1.
        const measureOffset = () => (body.getBoundingClientRect().top - container.getBoundingClientRect().top) * cssPerVisualPx(container);
        const rememberSpacerBottom = (offset: number) => {
            const edge = container.scrollTop + offset;
            spacerBottomRef.current = edge > 0 ? edge : 0;
        };
        const loadOlderBatch = (loaded: number) => {
            // When mounting all the way to the head, or when the ledger already
            // holds the settled height of every row being remounted, shrink
            // the spacer in the SAME commit as mounting the rows. This halves
            // React re-renders during scroll-up, eliminates the intermediate
            // frame where scrollHeight balloons with both the old spacer and
            // the newly mounted rows, and lets the next scroll batch chain
            // immediately without ignoring scroll events in a two-commit gap.
            // compBaseRef still compensates any delta between the ledger height
            // and the newly mounted rows' initial layout.
            if (loaded === 0) {
                holdWindow();
                ledgerRef.current.clear();
                container.setAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR, "");
                compBaseRef.current = { scrollHeight, active: true };
                setSpacerPx(0);
                setStartId(null);
                return;
            }
            const mountedIds = list.slice(loaded, currentStart).map((message) => message.id);
            let ledgerShrink = 0;
            let exact = mountedIds.length > 0;
            if (exact) {
                for (const id of mountedIds) {
                    const px = ledgerRef.current.get(id);
                    if (px === undefined) {
                        exact = false;
                        break;
                    }
                    ledgerShrink += px;
                }
            }
            holdWindow();
            container.setAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR, "");
            compBaseRef.current = { scrollHeight, active: true };
            if (exact) {
                for (const id of mountedIds) ledgerRef.current.delete(id);
                setSpacerPx(Math.max(0, spacerPxRef.current - ledgerShrink));
                setStartId(list[loaded].id);
                return;
            }
            pendingRef.current = { kind: "load", contentPx: scrollHeight, mountedIds };
            setStartId(list[loaded].id);
        };
        const extendWindow = (offset: number) => {
            // Blank means the viewport sits inside the spacer itself, so the
            // spacer must be positive: padding plus the archive banner can push
            // the body top past the threshold at scrollTop 0 without any blank.
            if (offset > CONVERSATION_RENDER_BLANK_PX && spacerPxRef.current > 0) {
                // The reader dragged past everything that is mounted. Batches
                // would leave them staring at the spacer, so put the rest back
                // and zero the spacer in the same commit.
                loadOlderBatch(0);
                return;
            }
            if (offset <= -preloadMarginPx) {
                rememberSpacerBottom(offset);
                return;
            }
            const loaded = conversationRenderLoadStart({ messages: list, windowStart: currentStart, viewportPx, contentPx });
            if (loaded === null) {
                rememberSpacerBottom(offset);
                return;
            }
            loadOlderBatch(loaded);
        };

        if (!readerAwayRef.current) {
            // A pinned transcript whose mounted rows are shorter than the
            // viewport (for example after a long turn collapsed or a cached
            // window was restored) exposes the empty spacer above the tail.
            // Backfill one batch so the viewport is filled with real rows.
            if (currentStart > 0 && spacerPxRef.current > 0 && contentPx < viewportPx) {
                const loaded = conversationRenderLoadStart({ messages: list, windowStart: currentStart, viewportPx, contentPx });
                if (loaded !== null) {
                    loadOlderBatch(loaded);
                    return;
                }
            }
            if (Date.now() < trimHoldUntilRef.current) return;
            if (geometryHoldRef.current) {
                if (contentPx <= ceiling) geometryHoldRef.current = false;
                else return;
            }
            let next = conversationRenderTrimStart({ messages: list, windowStart: currentStart, viewportPx, contentPx });
            if (next === null) {
                // One measurement after a trim. Later pinned commits keep the
                // edge, so tail scrolls can skip layout. A trim clears it.
                if (spacerPxRef.current > 0 && spacerBottomRef.current === 0) rememberSpacerBottom(measureOffset());
                return;
            }
            let measured = measurePrefixRows(body, list, currentStart, next);
            if (measured && measured.totalPx > ceiling) {
                geometryHoldRef.current = true;
                return;
            }
            // Never trim down to less than a full viewport of actual DOM rows.
            // A long coding turn followed by a short new user message skews the
            // average row height in conversationRenderTrimStart, so the initial
            // candidate can land on the new user message itself and leave only
            // ~150px mounted below a tall blank spacer — showing a white screen
            // right above the command the user just sent.
            if (measured) {
                while (contentPx - measured.totalPx < viewportPx) {
                    const earlier = conversationRenderTurnStart(list, next - 1);
                    if (earlier <= currentStart || earlier >= next) {
                        measured = null;
                        next = null;
                        break;
                    }
                    const retry = measurePrefixRows(body, list, currentStart, earlier);
                    if (!retry) {
                        measured = null;
                        next = null;
                        break;
                    }
                    if (retry.totalPx > ceiling) {
                        geometryHoldRef.current = true;
                        return;
                    }
                    next = earlier;
                    measured = retry;
                }
                if (next === null) {
                    if (spacerPxRef.current > 0 && spacerBottomRef.current === 0) rememberSpacerBottom(measureOffset());
                    return;
                }
            }
            holdWindow();
            if (measured) {
                // The spacer grows in the same commit as the unmount, so
                // scrollHeight should not collapse. The attribute still covers
                // that commit: a clamp before the next layout looks pinned and
                // would clear the follow latch. The layout that sees the new
                // spacer clears the attribute.
                for (const [id, px] of measured.rowPx) ledgerRef.current.set(id, px);
                container.setAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR, "");
                setSpacerPx((prev) => prev + measured.totalPx);
                setStartId(list[next].id);
                return;
            }
            container.setAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR, "");
            pendingRef.current = { kind: "trim", contentPx: scrollHeight, previousStartId: startIdRef.current };
            setStartId(list[next].id);
            return;
        }

        if (currentStart <= 0) return;
        extendWindow(measureOffset());
    }, [bodyOf, containerRef, suspendedRef]);

    const evaluateRef = useRef(evaluate);
    evaluateRef.current = evaluate;

    // Runs on every commit: apply the pending spacer correction first (the
    // window change from the previous commit), then decide whether the window
    // still fits the budget. Both branches only read geometry.
    useLayoutEffect(() => {
        if (switchSyncPendingRef.current) {
            // A conversation switch just scheduled a window restore/reset;
            // wait for that commit before measuring the scrollport (even if
            // container is temporarily unmounted).
            switchSyncPendingRef.current = false;
            return;
        }
        const container = containerRef.current;
        if (!container) return;
        // Scroll compensation for in-flight load corrections. Rows mount
        // above the viewport in one commit and the spacer shrinks in the
        // next; both mutations displace every kept row by exactly the
        // commit's scrollHeight delta. Native anchoring is suppressed by the
        // adjusting attribute, and the spacer swap is never exact in flight
        // (async images/diagrams re-lay out after the measurement), so
        // without this write each batch visibly jumps the transcript — and a
        // jump big enough parks the reader inside the spacer, the white
        // screen. The write is the exact displacement itself, so it stays
        // correct no matter how wrong the in-flight measurements are.
        const comp = compBaseRef.current;
        // The guard matters when a cover opens mid-correction or the pane is
        // hidden: scrollHeight collapses there, and compensating off the
        // collapse would yank the reader's scrollTop.
        if (comp.active && enabledRef.current && !suspendedRef?.current) {
            const nowPx = container.scrollHeight;
            const delta = nowPx - comp.scrollHeight;
            comp.scrollHeight = nowPx;
            // The delta is exact for the window mutations, which are all
            // above the viewport. A streaming token landing mid-sequence adds
            // its tail growth to one commit — a small downward drift the
            // scroll hook's anchor restore takes back out on the next commit.
            if (delta !== 0 && readerAwayRef.current) {
                container.scrollTop += delta;
                observedScrollTopRef.current = container.scrollTop;
            }
        } else if (comp.active) {
            comp.scrollHeight = container.scrollHeight;
        }
        const pending = pendingRef.current;
        if (pending) {
            pendingRef.current = null;
            // Hold before the geometry read. Changing the rows can adjust
            // scrollTop, and that scroll re-enters evaluate on the hole
            // (new rows, previous spacer) if the guard is still down.
            deferEvaluateRef.current = true;
            const contentPx = container.scrollHeight;
            if (pending.kind === "trim") {
                if (readerAwayRef.current) {
                    // The reader left the tail while the trim was committing.
                    // Keep the rows they are scrolling into.
                    container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
                    deferEvaluateRef.current = false;
                    setStartId(pending.previousStartId);
                    return;
                }
                const removed = pending.contentPx - contentPx;
                const ceiling = conversationRenderTrimCeilingPx(container.clientHeight, messagesRef.current.length);
                if (removed > ceiling) {
                    geometryHoldRef.current = true;
                    container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
                    deferEvaluateRef.current = false;
                    setStartId(pending.previousStartId);
                    return;
                }
                // Same viewport-fill invariant as the measured path: when
                // measurePrefixRows returned null (for example because a
                // floating goalChecklist row has no DOM node), the fallback
                // scrollHeight-delta path must still never leave less than a
                // full viewport of real DOM rows mounted below the spacer.
                const remainingPx = contentPx - spacerPxRef.current;
                if (container.clientHeight > 0 && remainingPx < container.clientHeight) {
                    trimHoldUntilRef.current = Date.now() + 1500;
                    container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
                    deferEvaluateRef.current = false;
                    setStartId(pending.previousStartId);
                    return;
                }
                if (removed > 0) {
                    setSpacerPx((prev) => prev + removed);
                    // The spacer setter re-commits; pin there so the bottom does not
                    // drift while the height is restored. The attribute stays until
                    // that pin, so anchor restore does not see the collapsed frame.
                    pendingRef.current = { kind: "trim-pin" };
                    return;
                }
                // The unmount removed no height, so there is no spacer commit and
                // no later layout to release the guard. Leaving it held would
                // ignore every scroll until some unrelated render.
                container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
                deferEvaluateRef.current = false;
                return;
            }
            if (pending.kind === "trim-pin") {
                container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
                if (!readerAwayRef.current) {
                    // This write fires scroll before the layout effect returns.
                    // The reader is on the tail now, even when that scroll is
                    // not delivered: later commits follow a scrollTop that moves.
                    container.scrollTop = container.scrollHeight;
                    pinnedOnceRef.current = true;
                    observedScrollTopRef.current = container.scrollTop;
                    observedMessageCountRef.current = messagesRef.current.length;
                    deferEvaluateRef.current = false;
                    return;
                }
                // A scroll during this pin left the tail. Decide from that position.
                deferEvaluateRef.current = false;
                evaluateRef.current();
                return;
            }
            // The mounted rows leave the ledger: they own real height again.
            // The spacer shrinks by their ledger sum — the heights measured
            // when they unmounted, settled — not by what they measure right
            // now, before images and diagrams have re-laid out. The rows
            // regrow into exactly the height the spacer released, so no
            // phantom blank band survives in the spacer. Rows without a
            // ledger entry (a trim that fell back to the scrollHeight delta)
            // keep the measured-shrink behavior.
            const ledger = ledgerRef.current;
            let shrink = 0;
            let exact = pending.mountedIds.length > 0;
            for (const id of pending.mountedIds) {
                const px = ledger.get(id);
                if (px === undefined) {
                    exact = false;
                    break;
                }
                shrink += px;
            }
            if (!exact) shrink = contentPx - pending.contentPx;
            for (const id of pending.mountedIds) ledger.delete(id);
            if (indexOfRow(messagesRef.current, startIdRef.current) <= 0) ledger.clear();
            if (shrink > 0) {
                const nextPx = Math.max(0, spacerPxRef.current - shrink);
                if (nextPx !== spacerPxRef.current) {
                    // The shrink commits next. Leave the adjusting attribute
                    // up so a clamp on that commit cannot clear the follow latch.
                    setSpacerPx(nextPx);
                    return;
                }
            }
            // The new rows added no height, or the spacer was already caught
            // up. A no-op setter would not commit, and leaving the guard up
            // would ignore every scroll until some unrelated render. Decide
            // from this layout.
            compBaseRef.current = { scrollHeight: 0, active: false };
            container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
            deferEvaluateRef.current = false;
        } else if (deferEvaluateRef.current) {
            // The spacer update scheduled last layout has committed.
            deferEvaluateRef.current = false;
            compBaseRef.current = { scrollHeight: 0, active: false };
            container.removeAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR);
        }
        evaluateRef.current();
    });

    useEffect(() => {
        if (!enabled) return;
        if (typeof requestAnimationFrame !== "function") return;
        const id = requestAnimationFrame(() => evaluateRef.current());
        return () => cancelAnimationFrame(id);
    }, [enabled, conversationKey, messages.length]);

    // Scroll offset is an input. A scroll already on the tail does not
    // evaluate: the pinned budget does not depend on scrollTop. Coming back
    // does, because the follow latch will not. While a spacer correction is
    // in flight the document is collapsed, so every position looks pinned.
    // That reading must not clear an away mark; only a move that is actually
    // away is recorded, and the return to the tail is decided once the rows
    // and the spacer agree. The trim pin writes scrollTop while the guard is
    // still up and records the tail itself. A cached body edge skips layout
    // while an away viewport is still a full screen below the body. The
    // handler records that scrollTop so the next commit skips the same layout.
    useEffect(() => {
        if (!enabled) return;
        const container = containerRef.current;
        if (!container) return;
        const onScroll = () => {
            const away = isAwayFromBottom(container);
            const wasAway = readerAwayRef.current;
            // Rows and the spacer disagree until the correction commits.
            // isAway is then the distance to the collapsed bottom: the
            // browser clamp, and the trim pin's own write, both look pinned.
            // Clearing the mark there keeps a trim the reader already left.
            if (pendingRef.current || deferEvaluateRef.current) {
                if (away) readerAwayRef.current = true;
                return;
            }
            readerAwayRef.current = away;
            if (!away) pinnedOnceRef.current = true;
            // Record the position before any early return. The follow pin
            // writes scrollTop after the layout that last stored it; the next
            // commit then compares against this value and keeps the mark.
            observedScrollTopRef.current = container.scrollTop;
            observedMessageCountRef.current = messagesRef.current.length;
            if (!away) {
                if (wasAway) evaluateRef.current();
                return;
            }
            const viewport = container.clientHeight;
            const edge = spacerBottomRef.current;
            // Known edge, still more than the preload runway below the body. A
            // stale-high edge evaluates early. Unknown (0) falls through and
            // measures.
            if (spacerPxRef.current > 0 && edge > 0 && viewport > 0 && container.scrollTop >= edge + viewport * CONVERSATION_RENDER_PRELOAD_SCREENS) return;
            evaluateRef.current();
        };
        container.addEventListener("scroll", onScroll, { passive: true });
        return () => container.removeEventListener("scroll", onScroll);
    }, [containerRef, enabled, conversationKey]);

    useEffect(() => {
        if (!enabled || typeof ResizeObserver !== "function") return;
        const container = containerRef.current;
        if (!container) return;
        let frame = 0;
        const observer = new ResizeObserver(() => {
            if (frame !== 0 || typeof requestAnimationFrame !== "function") return;
            frame = requestAnimationFrame(() => {
                frame = 0;
                evaluateRef.current();
            });
        });
        observer.observe(container);
        return () => {
            observer.disconnect();
            if (frame !== 0 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(frame);
        };
    }, [containerRef, enabled, conversationKey]);

    const revealMessage = useCallback((id: string) => {
        const trimmed = id.trim();
        const list = messagesRef.current;
        if (!trimmed || list.length === 0) return false;
        const target = list.findIndex((message) => message.id === trimmed);
        if (target < 0) return false;
        const currentStart = indexOfRow(list, startIdRef.current);
        if (target >= currentStart) return false;
        const turnStart = conversationRenderTurnStart(list, target);
        pendingRef.current = null;
        deferEvaluateRef.current = true;
        spacerBottomRef.current = 0;
        // The reveal changes which rows are mounted and how tall the spacer
        // is. Cover that commit; the layout that sees it clears the attribute.
        containerRef.current?.setAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR, "");
        trimHoldUntilRef.current = Date.now() + 1500;
        // The rows above the revealed turn stay unmounted. Their spacer is
        // the exact ledger sum when every row was measured on unmount; the
        // proportional row share is the fallback for rows that went through
        // the scrollHeight-delta trim.
        let keptPx = 0;
        let exact = turnStart > 0;
        if (exact) {
            for (let i = 0; i < turnStart; i += 1) {
                const px = ledgerRef.current.get(list[i]?.id || "");
                if (px === undefined) {
                    exact = false;
                    break;
                }
                keptPx += px;
            }
        }
        if (!exact) {
            keptPx = currentStart > 0
                ? Math.round(spacerPxRef.current * (turnStart / currentStart))
                : 0;
        }
        for (let i = turnStart; i < currentStart; i += 1) ledgerRef.current.delete(list[i]?.id || "");
        setStartId(turnStart === 0 ? null : list[turnStart].id);
        setSpacerPx(Math.max(0, keptPx));
        return true;
    }, [containerRef]);

    return { windowStart, spacerPx: effectiveSpacerPx, spacerRef, revealMessage };
}
