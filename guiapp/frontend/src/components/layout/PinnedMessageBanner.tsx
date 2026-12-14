import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { BrowserOpenURL } from "../../../wailsjs/runtime";
import { windowNoDragRegionProps } from "../../utils/windowDrag";
import { localizeText } from "../../i18n";
import { pickNotificationText } from "../../i18n/notificationLocale";
import { EVENT_OPEN_CREATE_TASK_LINK } from "../../constants/events";
import { parseCreateTaskLink } from "../../utils/createTaskLink";
import { isExternalBannerLink, openGuiNav, parseGuiNavLink } from "../../utils/guiNavLink";
import { bannerClickLimit } from "../ai/pinnedBannerSchedule";
import type { PinnedMessage } from "../ai/usePinnedNotifications";
import { PinnedMessagePreview, PREVIEW_READABLE_MIN_PX, pinnedPreviewPlacement, readUiScale, readingPanelTopInset, textOverflows } from "./PinnedMessagePreview";

/** How long one pinned slide stays up before the next one to its right. */
export const PINNED_BANNER_SLIDE_MS = 10_000;

/**
 * PinnedMessageBanner — the 置顶消息 floating card above the sidebar status
 * row (the account / bell line). Shows up to four slides: the permanent pin
 * leftmost, then the latest three regular pinned messages. With more than one
 * slide the card advances left to right every 10 seconds and wraps. The clock
 * follows the message id, recorded on the same render that shows the slide,
 * so a pin inserted ahead of it does not replace the one on screen. A list
 * refresh that keeps the same ids does not restart the remaining time. The
 * clock runs only while the card is on screen: hovering it, keyboard-focusing
 * a control on it, or opening the account popover (which hides this card)
 * holds the current slide. A pointer click does not. Leaving the card, or
 * the pointer leaving the window, starts a fresh 10 seconds. The dots still
 * jump by hand. The close button appears on hover and hides every visible
 * message for the current session only — the next app launch shows the
 * banner again. The action button of a once-banner records the press on
 * this computer. A many-banner stays up after the press. When the title or
 * the two-line body is cut off, hovering the card (or keyboard focus on it)
 * opens the full notice above the card, with the body rendered as Markdown.
 * Escape hides that notice for the slide on screen. The key is read on the
 * document, because the pointer can be over the card while focus stays in
 * the composer. A dialog that already owns Escape is left alone. The panel
 * grows upward only: a panel beside the card leaves the sidebar shell and
 * is clipped. A strip shorter than one line is not opened. A font that finishes
 * loading remeasures the clamp, because the clamped box itself does not resize.
 *
 * Fixed positioning is required because the sidebar scroll wrapper clips
 * absolute overlays (same reason the status and devices popovers are fixed).
 * The card anchors to the status row: its edges align with the row and it
 * floats 8px above it. The row's rect is visual pixels inside the scaled
 * layer, so left, width, and that gap are converted back through --ui-scale.
 */
export function PinnedMessageBanner({
    messages,
    lang,
    anchorRef,
    onDismiss,
    onAcknowledge,
}: {
    messages: PinnedMessage[];
    lang: string;
    /** The sidebar status row (.mc-workbench-status-row) the card floats above. */
    anchorRef: React.RefObject<HTMLDivElement | null>;
    /** Hides every visible message until the app restarts. */
    onDismiss: () => void;
    /** Stores the action-button press of a once-banner. A rejection leaves the card up. */
    onAcknowledge?: (id: string) => Promise<void> | void;
}) {
    const [activeId, setActiveId] = useState<string | null>(null);
    const [hovered, setHovered] = useState(false);
    const [focused, setFocused] = useState(false);
    // The account popover hides this card with visibility. Time spent hidden
    // is not part of the 10 seconds the reader actually sees.
    const [covered, setCovered] = useState(false);
    const [pos, setPos] = useState<{ left: number; bottom: number; width: number } | null>(null);
    const rafRef = useRef<number | null>(null);
    const cardRef = useRef<HTMLDivElement | null>(null);
    const titleRef = useRef<HTMLSpanElement | null>(null);
    const contentRef = useRef<HTMLDivElement | null>(null);
    const [overflows, setOverflows] = useState(false);
    // Escape hides the reading panel for the slide on screen. Hover and focus
    // still hold the rotation clock; the panel returns on the next entry.
    const [noticeDismissedFor, setNoticeDismissedFor] = useState<string | null>(null);
    // The open flag is decided while rendering (it reads layout). The Escape
    // listener lives in an effect, so it reads the flag from this ref.
    const fullNoticeOpenRef = useRef(false);
    // A click focuses a dot or the button. That pointer focus must not keep
    // the clock stopped after the pointer leaves; keyboard focus still does.
    const pointerFocusRef = useRef(false);
    // The clock reads the latest list without treating a new array of the
    // same ids as a reason to restart the remaining 10 seconds.
    const messagesRef = useRef(messages);
    messagesRef.current = messages;

    // An unrecorded slide is index 0. A pin published ahead of it would then
    // replace the message on screen. Adopt that id during this render, before
    // the clock effect, and adopt the first slide again when the current id
    // has left the list.
    const recorded = activeId != null && messages.some((message) => message.id === activeId);
    const shownId = recorded ? activeId : (messages[0]?.id ?? null);
    if (shownId !== activeId) setActiveId(shownId);

    const matched = shownId == null ? -1 : messages.findIndex((message) => message.id === shownId);
    const safeIndex = matched >= 0 ? matched : 0;
    const current = messages[safeIndex];
    const text = current ? pickNotificationText(lang, current) : { title: "", content: "", button_text: "" };
    const rotationHeld = hovered || focused || covered;
    const messageIds = messages.map((message) => message.id).join('\0');

    const measureOverflow = useCallback(() => {
        const next = textOverflows(titleRef.current) || textOverflows(contentRef.current);
        setOverflows((prev) => (prev === next ? prev : next));
    }, []);

    useLayoutEffect(() => {
        measureOverflow();
    }, [measureOverflow, current?.id, text.title, text.content, pos?.width]);

    // Line-clamp and the title ellipsis change scroll size, not the border box,
    // so a ResizeObserver on those nodes never sees a late font. loadingdone is
    // the signal that glyph metrics have changed.
    useEffect(() => {
        if (!hovered && !focused) setNoticeDismissedFor(null);
    }, [hovered, focused]);

    const noticeId = current?.id ?? null;
    useEffect(() => {
        if (!noticeId) return;
        const onKey = (event: KeyboardEvent) => {
            if (!fullNoticeOpenRef.current) return;
            if (event.key !== "Escape" || event.isComposing || event.defaultPrevented) return;
            // Capture-phase dialogs stop the event before it arrives here.
            // A dialog that lets it through still owns the key.
            const target = event.target;
            if (target instanceof Element && target.closest("[role='dialog'], [role='alertdialog'], [aria-modal='true']")) return;
            event.preventDefault();
            event.stopPropagation();
            const card = cardRef.current;
            const active = document.activeElement;
            const preview = card?.querySelector("#pinned-message-preview");
            // Focus was inside the panel. Move it to a control that stays,
            // so unmounting the panel does not drop focus and release the clock.
            // The card itself is not focusable: a click must not steal the composer.
            if (card && preview && active instanceof Node && preview.contains(active)) {
                // querySelector follows document order. The close button is
                // first in the card and is hidden until hover, so it is last.
                const hold = card.querySelector<HTMLElement>(".mc-pinned-banner__cta")
                    ?? card.querySelector<HTMLElement>(".mc-pinned-banner__dot.is-active")
                    ?? card.querySelector<HTMLElement>(".mc-pinned-banner__close");
                hold?.focus();
            }
            setNoticeDismissedFor(noticeId);
        };
        document.addEventListener("keydown", onKey);
        return () => document.removeEventListener("keydown", onKey);
    }, [noticeId]);

    useEffect(() => {
        const fonts = document.fonts;
        if (!fonts) return;
        let alive = true;
        const remeasure = () => {
            if (alive) measureOverflow();
        };
        fonts.addEventListener?.("loadingdone", remeasure);
        if (typeof fonts.ready?.then === "function") void fonts.ready.then(remeasure);
        return () => {
            alive = false;
            fonts.removeEventListener?.("loadingdone", remeasure);
        };
    }, [measureOverflow]);

    useEffect(() => {
        const list = messagesRef.current;
        if (list.length <= 1 || rotationHeld) return;
        const from = list.findIndex((message) => message.id === activeId);
        const start = from >= 0 ? from : 0;
        const next = list[(start + 1) % list.length];
        if (!next) return;
        const timer = window.setTimeout(() => setActiveId(next.id), PINNED_BANNER_SLIDE_MS);
        return () => window.clearTimeout(timer);
    }, [rotationHeld, activeId, messageIds]);

    useEffect(() => {
        const el = cardRef.current;
        if (!el) return;
        const scope = el.closest('.sidebar-system-status');
        if (!scope) return;
        const sync = () => {
            // The status popover is portaled out of the sidebar (it has to
            // escape the sidebar's stacking context to paint above the
            // workbench cover), so the scope cannot find it in the DOM any
            // more. The row mirrors the popover's open state instead.
            const open = scope.getAttribute('data-status-popover-open') === 'true';
            setCovered(open);
            // The card can reappear under a pointer that never re-entered it
            // (the popover took pointer-events away). :hover still matches.
            if (!open && el.matches(':hover')) setHovered(true);
        };
        sync();
        const obs = new MutationObserver(sync);
        obs.observe(scope, { attributes: true, attributeFilter: ['data-status-popover-open'] });
        return () => obs.disconnect();
    }, [messages.length]);

    useEffect(() => {
        const clearPointerFocus = () => { pointerFocusRef.current = false; };
        window.addEventListener('pointerup', clearPointerFocus);
        window.addEventListener('pointercancel', clearPointerFocus);
        return () => {
            window.removeEventListener('pointerup', clearPointerFocus);
            window.removeEventListener('pointercancel', clearPointerFocus);
        };
    }, []);

    useEffect(() => {
        // mouseleave on the card can miss a pointer that exits the window.
        // Listening on the document for a bubbling mouseout is wrong too: that
        // event can report no relatedTarget while the pointer is still inside
        // the card. The listener stays up for the life of the card so a window
        // exit in the same turn as entering is not missed.
        const onLeaveWindow = () => setHovered(false);
        document.documentElement.addEventListener('mouseleave', onLeaveWindow);
        return () => document.documentElement.removeEventListener('mouseleave', onLeaveWindow);
    }, []);

    const updatePosition = useCallback(() => {
        const anchor = anchorRef.current;
        if (!anchor) {
            setPos(null);
            return;
        }
        const rect = anchor.getBoundingClientRect();
        // A display:none anchor (the ≤900px bucket keeps the pane mounted but
        // CSS-hides it) reports an all-zero rect: park the card instead of
        // pinning a degenerate or stale position.
        if (rect.width === 0 && rect.height === 0) {
            setPos((prev) => (prev === null ? prev : null));
            return;
        }
        // The rect and the window size share viewport pixels, after the
        // scale layer's transform. Fixed offsets inside that layer are CSS
        // pixels, so a zoom other than 1 has to be divided out. The 8px gap
        // and the 160px floor stay CSS pixels, like the row's own margin.
        const scale = readUiScale();
        const toCss = (visual: number) => visual / scale;
        const width = Math.max(160, Math.round(toCss(rect.width)));
        const left = Math.min(
            Math.max(Math.round(toCss(rect.left)), 8),
            Math.max(8, Math.round(toCss(window.innerWidth) - width - 8)),
        );
        const bottom = Math.round(toCss(window.innerHeight - rect.top) + 8);
        const next = { left, bottom, width };
        setPos((prev) => (prev && prev.left === next.left && prev.bottom === next.bottom && prev.width === next.width ? prev : next));
    }, [anchorRef]);

    const scheduleReposition = useCallback(() => {
        if (rafRef.current != null) return;
        rafRef.current = requestAnimationFrame(() => {
            rafRef.current = null;
            updatePosition();
        });
    }, [updatePosition]);

    useLayoutEffect(() => {
        updatePosition();
    }, [updatePosition]);

    useEffect(() => {
        if (messages.length === 0) return;
        window.addEventListener('resize', scheduleReposition);
        window.addEventListener('scroll', scheduleReposition, true);
        // Sidebar layout changes — collapsing/expanding the nav rail, dragging
        // the pane divider — move the status row without firing any window
        // resize or scroll, which used to leave this fixed card at a stale
        // left/width overhanging into the workspace. The row's own box covers
        // pane-width changes; the .sidebar shell covers rail toggles (the row
        // translates without resizing).
        let anchorObserver: ResizeObserver | null = null;
        const anchor = anchorRef.current;
        if (anchor && typeof ResizeObserver !== 'undefined') {
            anchorObserver = new ResizeObserver(() => {
                scheduleReposition();
                measureOverflow();
            });
            anchorObserver.observe(anchor);
            const shell = anchor.closest('.sidebar');
            if (shell && shell !== anchor) anchorObserver.observe(shell);
        }
        return () => {
            window.removeEventListener('resize', scheduleReposition);
            window.removeEventListener('scroll', scheduleReposition, true);
            anchorObserver?.disconnect();
            anchorObserver = null;
            if (rafRef.current != null) {
                cancelAnimationFrame(rafRef.current);
                rafRef.current = null;
            }
        };
    }, [messages.length, scheduleReposition, anchorRef, measureOverflow]);

    const openLink = useCallback((): Promise<boolean> => {
        const url = String(current?.link_url || "").trim();
        if (!url) return Promise.resolve(true);
        const task = parseCreateTaskLink(url);
        if (task) {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_CREATE_TASK_LINK, { detail: task }));
            return Promise.resolve(true);
        }
        const feature = parseGuiNavLink(url);
        if (feature) return openGuiNav(feature);
        // Only an http(s) URL with a host leaves the app. A stored
        // javascript: link, or a bare "https://", must not reach the browser.
        if (!isExternalBannerLink(url)) return Promise.resolve(true);
        try {
            BrowserOpenURL(url);
        } catch {
            window.open(url, '_blank', 'noopener,noreferrer');
        }
        return Promise.resolve(true);
    }, [current]);

    const activatingId = useRef("");
    const activate = useCallback(() => {
        const message = current;
        if (!message || activatingId.current === message.id) return;
        const limit = bannerClickLimit(message);
        const feature = parseGuiNavLink(String(message.link_url || ""));
        // Check-in has no other entry. Count the press only after Hub accepts
        // it, so a failure leaves this card up. Other links still open after
        // the press is stored, including when that store fails.
        if (feature === "checkin" && limit > 0 && onAcknowledge) {
            activatingId.current = message.id;
            void openLink()
                .then((ok) => {
                    if (ok) return onAcknowledge(message.id);
                })
                .catch(() => undefined)
                .finally(() => {
                    if (activatingId.current === message.id) activatingId.current = "";
                });
            return;
        }
        const open = () => { void openLink(); };
        if (limit <= 0 || !onAcknowledge) {
            open();
            return;
        }
        activatingId.current = message.id;
        void Promise.resolve()
            .then(() => onAcknowledge(message.id))
            .then(open, open)
            .finally(() => {
                if (activatingId.current === message.id) activatingId.current = "";
            });
    }, [current, onAcknowledge, openLink]);

    fullNoticeOpenRef.current = false;
    if (!current || messages.length === 0) return null;

    const posStyle: React.CSSProperties = pos ? {
        position: 'fixed',
        left: pos.left,
        bottom: pos.bottom,
        width: pos.width,
    } : {
        position: 'fixed',
        left: 0,
        top: 0,
        visibility: 'hidden',
        pointerEvents: 'none',
    };

    const closeLabel = localizeText(lang, 'Close pinned messages (shown again next launch)', '关闭置顶消息（下次启动仍会显示）', '關閉置頂消息（下次啟動仍會顯示）');
    const buttonLabel = text.button_text || localizeText(lang, 'View details', '查看详情', '查看詳情');
    const linkOpenable = !!parseCreateTaskLink(current.link_url) || !!parseGuiNavLink(current.link_url) || isExternalBannerLink(current.link_url);
    // A once-banner needs the button even with no link, so the press can retire it.
    const showAction = linkOpenable || bannerClickLimit(current) > 0;
    const showFullNotice = overflows && (hovered || focused) && !covered && !!pos
        && noticeDismissedFor !== current.id;
    const fullNoticeLabel = localizeText(lang, 'Full notification', '完整通知', '完整通知');
    let fullNotice = null;
    if (showFullNotice && cardRef.current) {
        const rect = cardRef.current.getBoundingClientRect();
        if (rect.width > 0 || rect.height > 0) {
            const placement = pinnedPreviewPlacement(rect, readUiScale(), readingPanelTopInset());
            // Chrome shorter than one line would hide the text it exists to
            // show. The clamped card stays as it is.
            const hasRoom = placement.maxHeight >= PREVIEW_READABLE_MIN_PX;
            if (hasRoom) {
                fullNotice = (
                    <PinnedMessagePreview
                        key={current.id}
                        title={text.title}
                        content={text.content}
                        placement={placement}
                        label={fullNoticeLabel}
                        onMouseEnter={() => setHovered(true)}
                        onMouseLeave={(event) => {
                            const next = event.relatedTarget;
                            if (next instanceof Node && cardRef.current?.contains(next)) return;
                            setHovered(false);
                        }}
                    />
                );
            }
        }
    }
    fullNoticeOpenRef.current = fullNotice != null;

    return (
        <div
            ref={cardRef}
            className="mc-pinned-banner"
            data-testid="pinned-message-banner"
            data-open={pos ? 'true' : 'false'}
            data-truncated={overflows ? 'true' : 'false'}
            // The positioning style rides inside windowNoDragRegionProps so the
            // card is never a window-drag region (and styles stay merged).
            {...windowNoDragRegionProps(posStyle)}
            onMouseEnter={() => {
                measureOverflow();
                setHovered(true);
            }}
            onMouseLeave={(event) => {
                const next = event.relatedTarget;
                if (next instanceof Node && event.currentTarget.contains(next)) return;
                setHovered(false);
            }}
            onPointerDown={() => { pointerFocusRef.current = true; }}
            onFocus={() => {
                if (pointerFocusRef.current) {
                    pointerFocusRef.current = false;
                    setFocused(false);
                    return;
                }
                measureOverflow();
                setFocused(true);
            }}
            onBlur={(event) => {
                const next = event.relatedTarget;
                if (next instanceof Node && event.currentTarget.contains(next)) return;
                setFocused(false);
            }}
        >
            <button
                type="button"
                className="mc-pinned-banner__close"
                aria-label={closeLabel}
                title={closeLabel}
                onClick={onDismiss}
            >
                <svg width="11" height="11" viewBox="0 0 14 14" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" aria-hidden="true">
                    <path d="M3 3l8 8M11 3l-8 8" />
                </svg>
            </button>
            <div
                className="mc-pinned-banner__body"
                aria-describedby={fullNotice ? 'pinned-message-preview' : undefined}
            >
                <div className="mc-pinned-banner__title">
                    {current.pinned_forever ? <span className="mc-pinned-banner__forever" aria-hidden="true" /> : null}
                    <span ref={titleRef} className="mc-pinned-banner__title-text">{text.title}</span>
                </div>
                {text.content ? (
                    <div ref={contentRef} className="mc-pinned-banner__content">{text.content}</div>
                ) : null}
            </div>
            <div className="mc-pinned-banner__footer">
                <div className="mc-pinned-banner__dots" role="tablist" aria-label={localizeText(lang, 'Pinned messages', '置顶消息', '置頂消息')}>
                    {messages.map((message, i) => (
                        <button
                            key={message.id}
                            type="button"
                            role="tab"
                            aria-selected={i === safeIndex}
                            aria-label={pickNotificationText(lang, message).title || String(i + 1)}
                            className={`mc-pinned-banner__dot${i === safeIndex ? ' is-active' : ''}`}
                            onClick={() => setActiveId(message.id)}
                        />
                    ))}
                </div>
                <div className="mc-pinned-banner__nav">
                    {showAction ? (
                        <button type="button" className="mc-pinned-banner__cta" onClick={activate}>
                            {buttonLabel}
                        </button>
                    ) : null}
                </div>
            </div>
            {/* After the controls, so Tab from the focused button enters the links. */}
            {fullNotice}
        </div>
    );
}
