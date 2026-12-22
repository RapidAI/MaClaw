import { memo, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type CSSProperties, type ReactNode, type WheelEvent } from "react";
import type { Theme } from "./aiAssistantPanelTheme";
import { localizeText } from "./aiAssistantI18n";
import { locatorChipMaxWidth, locatorCssEscape, locatorInlineSegments, locatorTurnTimeText, locatorWheelTargetsTranscript, type ChatSessionLocatorTurn, type ChatSessionLocatorTurnDetails, type LocatorInlineSegment } from "./chatSessionLocatorModel";
import { codingAgentFileChangesLabel } from "./CodingAgentFileChanges";
import { IconBookmark, IconDocument, IconEdit } from "./WorkbenchIcons";
import { chatTurnBookmarksVersion, isChatTurnBookmarked, subscribeChatTurnBookmarks, toggleChatTurnBookmark } from "./chatTurnBookmarks";
import "./ChatSessionLocator.css";

/**
 * Layout Y of the topic line. offsetTop stays in the nav's own pixels, so a
 * transformed app-scale-layer does not push the line down the rail.
 */
function locatorCurrentTop(nav: HTMLElement, list: HTMLElement, row: HTMLElement): number {
    const parent = row.offsetParent;
    if (parent === nav || parent === list) {
        const origin = parent === nav ? 0 : list.offsetTop;
        return origin + row.offsetTop - list.scrollTop + row.offsetHeight / 2;
    }
    const navBox = nav.getBoundingClientRect();
    const rowBox = row.getBoundingClientRect();
    const scale = nav.offsetHeight > 0 ? navBox.height / nav.offsetHeight : 1;
    return (rowBox.top - navBox.top + rowBox.height / 2) / (scale || 1);
}

/** Layout X of the row's right edge, in the same pixels as locatorCurrentTop.
 *  The open list's scrollbar sits past this edge, so the topic line anchors
 *  here instead of at the nav's right edge. */
function locatorCurrentRight(nav: HTMLElement, list: HTMLElement, row: HTMLElement): number {
    const parent = row.offsetParent;
    if (parent === nav || parent === list) {
        const origin = parent === nav ? 0 : list.offsetLeft;
        return origin + row.offsetLeft + row.offsetWidth;
    }
    const navBox = nav.getBoundingClientRect();
    const rowBox = row.getBoundingClientRect();
    const scale = nav.offsetWidth > 0 ? navBox.width / nav.offsetWidth : 1;
    return (rowBox.right - navBox.left) / (scale || 1);
}

/** The tick window in the same layout pixels as locatorCurrentTop. */
function locatorTopicVisible(nav: HTMLElement, list: HTMLElement, center: number): boolean {
    if (list.offsetParent === nav) {
        return center >= list.offsetTop && center <= list.offsetTop + list.clientHeight;
    }
    const navBox = nav.getBoundingClientRect();
    const listBox = list.getBoundingClientRect();
    const scale = nav.offsetHeight > 0 ? navBox.height / nav.offsetHeight : 1;
    const top = (listBox.top - navBox.top) / (scale || 1);
    const height = listBox.height / (scale || 1);
    return center >= top && center <= top + height;
}

function pointerStillOnRail(nav: HTMLElement | null, list: HTMLElement | null, next: EventTarget | null): boolean {
    if (next instanceof Node && nav?.contains(next)) return true;
    // Focus on the list itself is only the Escape/tab anchor. It must not keep
    // the ticks highlighted after the pointer leaves. A focused turn does.
    const active = document.activeElement;
    return !!list && active instanceof HTMLElement && active !== list && list.contains(active);
}

function clearLocatorCurrent(nav: HTMLElement): void {
    nav.style.removeProperty("--csl-current-top");
    nav.style.removeProperty("--csl-current-left");
    nav.style.removeProperty("--csl-current-max");
    delete nav.dataset.currentVisible;
}

/** Inline markdown of the excerpt: bold/italic/code/labelled links only.
 *  The card is a preview — no math, images, or clickable paths (a click here
 *  means "jump to this turn"), but the reply must not show raw `**` marks. */
function renderLocatorExcerpt(segments: readonly LocatorInlineSegment[], theme: Theme, keyPrefix: string): ReactNode[] {
    return segments.map((segment, index) => {
        const key = `${keyPrefix}-${index}`;
        switch (segment.kind) {
            case "text":
                return segment.text;
            case "code":
                return <code key={key}>{segment.text}</code>;
            case "link":
                return <span key={key} style={{ color: theme.linkColor }} title={segment.url}>{segment.text}</span>;
            case "emphasis":
                return segment.variant === "bold"
                    ? <strong key={key} style={{ color: theme.boldColor, fontWeight: 700 }}>{renderLocatorExcerpt(segment.children, theme, key)}</strong>
                    : <em key={key} style={{ color: theme.italicColor }}>{renderLocatorExcerpt(segment.children, theme, key)}</em>;
        }
    });
}

/** Puts the single topic line on the tick the pointer or focus is on. */
function placeLocatorCurrent(nav: HTMLElement | null, list: HTMLElement | null, activeId: string | null): void {
    if (!nav) return;
    if (!activeId || !list) {
        clearLocatorCurrent(nav);
        return;
    }
    const row = list.querySelector(`[data-turn-id="${locatorCssEscape(activeId)}"]`);
    if (!(row instanceof HTMLElement)) {
        clearLocatorCurrent(nav);
        return;
    }
    const center = locatorCurrentTop(nav, list, row);
    nav.style.setProperty("--csl-current-top", `${Math.round(center)}px`);
    const right = locatorCurrentRight(nav, list, row);
    // A hidden transcript measures the row at 0. Keep the CSS fallback until
    // the rail has a real width, instead of pinning the line at -2px.
    if (right > 2) {
        const left = Math.round(right - 2);
        nav.style.setProperty("--csl-current-left", `${left}px`);
        const column = nav.parentElement?.clientWidth ?? 0;
        const origin = nav.offsetParent === nav.parentElement ? nav.offsetLeft : 8;
        nav.style.setProperty("--csl-current-max", `${locatorChipMaxWidth(column, origin, left, 320)}px`);
    } else {
        nav.style.removeProperty("--csl-current-left");
        nav.style.removeProperty("--csl-current-max");
    }
    nav.dataset.currentVisible = locatorTopicVisible(nav, list, center) ? "true" : "false";
}

/** Keeps the card inside the nav: re-anchors the measured top edge after the
 *  center placement, so a card anchored near the transcript's top or bottom
 *  edge never spills out of the column. */
function clampLocatorCardTop(nav: HTMLElement, card: HTMLElement, center: number): void {
    const navHeight = nav.offsetHeight;
    const cardHeight = card.offsetHeight;
    if (!(navHeight > 0) || !(cardHeight > 0)) return;
    const top = Math.min(Math.max(center - cardHeight / 2, 0), Math.max(0, navHeight - cardHeight));
    nav.style.setProperty("--csl-current-top", `${Math.round(top)}px`);
}

/**
 * Left-edge index of user commands. Ticks stay visible. Hovering one
 * brightens it, lengthens the two ticks on either side, and opens the
 * hover card to the right of the tick: the command, its clock line, the
 * settled reply excerpt, the turn's produced document and edited-file
 * count, and a local bookmark toggle. Leaving the rail restores the
 * ticks. Clicking the card or its tick jumps.
 */
export const ChatSessionLocator = memo(function ChatSessionLocator({
    turns,
    lang,
    theme,
    sessionKey,
    onDetails,
    onJump,
    onWarm,
    onTranscriptWheel,
}: {
    turns: readonly ChatSessionLocatorTurn[];
    lang: string;
    theme: Theme;
    /** Bookmarks are keyed per session so ids cannot collide across tabs. */
    sessionKey: string;
    /** Per-turn card material, computed on demand by the panel. Missing details degrade the card to title + clock. */
    onDetails?: (id: string) => ChatSessionLocatorTurnDetails | undefined;
    onJump: (id: string) => void;
    onWarm?: () => void;
    /** Wheel over the ticks, the card, or a list that is not scrolling itself. */
    onTranscriptWheel?: (deltaY: number) => void;
}) {
    const [open, setOpen] = useState(false);
    const [activeId, setActiveId] = useState<string | null>(null);
    const [details, setDetails] = useState<ChatSessionLocatorTurnDetails | undefined>(undefined);
    const closingRef = useRef(false);
    const navRef = useRef<HTMLElement>(null);
    const listRef = useRef<HTMLDivElement>(null);
    const cardRef = useRef<HTMLDivElement>(null);
    const openRef = useRef(false);
    const activeIdRef = useRef<string | null>(null);
    openRef.current = open;
    activeIdRef.current = activeId;
    const bookmarksVersion = useSyncExternalStore(subscribeChatTurnBookmarks, chatTurnBookmarksVersion);
    const bookmarked = !!activeId && isChatTurnBookmarked(sessionKey, activeId);
    // The card shows the hovered turn's stored state; a toggle bumps the
    // version and this read re-evaluates on the next render.
    void bookmarksVersion;
    const showTurn = (id: string) => {
        setActiveId(id);
        setDetails(onDetails?.(id));
    };
    // Closed ticks and a freshly opened rail show the latest command.
    // Scrolling up keeps that place when older rows arrive.
    const stickEndRef = useRef(true);
    const hasTurns = turns.length > 0;
    const syncRailLayout = () => {
        const list = listRef.current;
        if (!list) return;
        if (stickEndRef.current) list.scrollTop = list.scrollHeight;
        // Width and height changes move the active tick. Measure again.
        placeLocatorCurrent(navRef.current, list, openRef.current ? activeIdRef.current : null);
        // A fresh placement resets the top to the center; re-clamp so a
        // resize during hover cannot push the card out of the column.
        const nav = navRef.current;
        const card = cardRef.current;
        if (nav && card) {
            const center = parseFloat(nav.style.getPropertyValue("--csl-current-top")) || 0;
            clampLocatorCardTop(nav, card, center);
        }
    };
    // Keep ResizeObserver stable across hover toggles and turn updates.
    useLayoutEffect(() => {
        if (!hasTurns || typeof ResizeObserver !== "function") return;
        const list = listRef.current;
        if (!list) return;
        const observer = new ResizeObserver(syncRailLayout);
        observer.observe(list);
        // The tick column does not change width when the preview opens.
        // The topic line still has to shrink to the new column.
        const column = navRef.current?.parentElement;
        if (column) observer.observe(column);
        return () => observer.disconnect();
    }, [hasTurns]);
    useLayoutEffect(() => {
        if (!hasTurns) return;
        // The first measure can be 0 while the transcript is hidden (the new-task
        // wizard). Stick again when the rail actually gets a height.
        syncRailLayout();
    }, [hasTurns, open, turns]);
    // Ticks already on screen can wait for hover. An empty rail has nothing
    // to hover, so that is the only case that asks for older commands up front.
    useEffect(() => {
        if (turns.length > 0) return;
        onWarm?.();
    }, [onWarm, turns.length]);
    useLayoutEffect(() => {
        placeLocatorCurrent(navRef.current, listRef.current, open ? activeId : null);
    }, [open, activeId, turns]);
    // Archive rows can arrive while the pointer rests on a tick; refresh the
    // card so a details-less card fills in without a re-hover.
    useEffect(() => {
        if (!open || !activeIdRef.current) return;
        setDetails(onDetails?.(activeIdRef.current));
    }, [onDetails, open, turns]);
    // The card renders after the center placement; clamp its top edge once
    // its real height exists. Content changes (excerpt/details) re-measure.
    useLayoutEffect(() => {
        if (!open || !activeId) return;
        const nav = navRef.current;
        const card = cardRef.current;
        if (!nav || !card) return;
        const center = parseFloat(nav.style.getPropertyValue("--csl-current-top")) || 0;
        clampLocatorCardTop(nav, card, center);
    }, [details, open, activeId, turns]);
    if (turns.length === 0) return null;
    const activeIndex = activeId == null ? -1 : turns.findIndex((turn) => turn.id === activeId);
    const activeTurn = activeIndex >= 0 ? turns[activeIndex] : null;
    const cardTimeText = activeTurn ? locatorTurnTimeText(activeTurn.timestamp, lang) : "";
    const closeRail = () => {
        stickEndRef.current = true;
        setActiveId(null);
        setDetails(undefined);
        setOpen(false);
    };
    const style = {
        "--csl-bg": theme.fieldBg,
        "--csl-border": theme.titleBarBorder,
        "--csl-text": theme.text,
        "--csl-tick": theme.textMuted,
        "--csl-muted": theme.textMuted,
        "--csl-shadow": theme.isDark ? "0 8px 24px rgba(0,0,0,0.45)" : "0 8px 24px rgba(15,23,42,0.12)",
    } as CSSProperties;
    return (
        <nav
            ref={navRef}
            className={open ? "chat-session-locator is-open" : "chat-session-locator"}
            style={style}
            data-testid="chat-session-locator"
            aria-label={localizeText(lang, "Jump to a message", "会话定位", "會話定位")}
        >
            <div
                ref={listRef}
                className="chat-session-locator-list"
                tabIndex={0}
                aria-expanded={open}
                data-scroll-intent-boundary=""
                onMouseEnter={() => {
                    // Returning from the topic line must not snap a scrolled window.
                    if (!open) stickEndRef.current = true;
                    setOpen(true);
                    onWarm?.();
                }}
                onMouseLeave={(event) => {
                    if (pointerStillOnRail(navRef.current, event.currentTarget, event.relatedTarget)) return;
                    closeRail();
                }}
                onScroll={(event) => {
                    const list = event.currentTarget;
                    const atEnd = list.scrollHeight - list.scrollTop - list.clientHeight <= 8;
                    // Closed ticks are only a window onto the latest commands.
                    // The list is focusable, so arrow keys would otherwise slide
                    // that window with nothing on screen to show it moved.
                    if (!open) {
                        stickEndRef.current = true;
                        if (!atEnd) list.scrollTop = list.scrollHeight;
                    } else {
                        stickEndRef.current = atEnd;
                    }
                    placeLocatorCurrent(navRef.current, list, open ? activeId : null);
                }}
                onFocus={() => {
                    if (closingRef.current) return;
                    setOpen(true);
                    onWarm?.();
                }}
                onBlur={(event) => {
                    const next = event.relatedTarget;
                    if (next instanceof Node && event.currentTarget.contains(next)) return;
                    closeRail();
                }}
                onKeyDown={(event) => {
                    if (event.key !== "Escape") return;
                    event.preventDefault();
                    event.stopPropagation();
                    // focus() moves the caret back here and would reopen via onFocus.
                    closingRef.current = true;
                    closeRail();
                    event.currentTarget.focus();
                    closingRef.current = false;
                }}
                onWheel={(event: WheelEvent<HTMLDivElement>) => {
                    const list = event.currentTarget;
                    if (!locatorWheelTargetsTranscript(open, list.scrollHeight, list.clientHeight, list.scrollTop, event.deltaY)) return;
                    onTranscriptWheel?.(event.deltaY);
                }}
            >
                {turns.map((turn, index) => {
                    const distance = activeIndex < 0 ? -1 : Math.abs(index - activeIndex);
                    return (
                    <button
                        key={turn.id}
                        type="button"
                        className="chat-session-locator-turn"
                        data-testid="chat-session-locator-turn"
                        data-turn-id={turn.id}
                        data-near={distance >= 0 && distance <= 2 ? String(distance) : undefined}
                        tabIndex={open ? 0 : -1}
                        aria-label={turn.label}
                        aria-current={distance === 0 ? "true" : undefined}
                        onMouseEnter={() => showTurn(turn.id)}
                        onFocus={() => showTurn(turn.id)}
                        onMouseDown={(event) => {
                            // Pointer activation must not take focus. The earlier-messages
                            // dialog restores the focused node when it closes, and onFocus
                            // would open this rail again over the row just revealed.
                            if (event.button !== 0) return;
                            event.preventDefault();
                        }}
                        onClick={() => {
                            const active = document.activeElement;
                            const list = listRef.current;
                            if (list && active instanceof HTMLElement && list.contains(active)) active.blur();
                            onJump(turn.id);
                            closeRail();
                        }}
                    >
                        <span className="chat-session-locator-tick" aria-hidden="true" />
                        <span className="chat-session-locator-label" aria-hidden="true">{turn.label}</span>
                    </button>
                    );
                })}
            </div>
            {open && activeTurn ? (
                <div
                    ref={cardRef}
                    className="chat-session-locator-card"
                    data-testid="chat-session-locator-card"
                    title={activeTurn.label}
                    onMouseDown={(event) => {
                        if (event.button !== 0) return;
                        event.preventDefault();
                    }}
                    onMouseLeave={(event) => {
                        if (pointerStillOnRail(navRef.current, listRef.current, event.relatedTarget)) return;
                        closeRail();
                    }}
                    onClick={() => {
                        const active = document.activeElement;
                        const list = listRef.current;
                        if (list && active instanceof HTMLElement && list.contains(active)) active.blur();
                        onJump(activeTurn.id);
                        closeRail();
                    }}
                    onWheel={(event: WheelEvent<HTMLDivElement>) => {
                        // The card usually has no scroller of its own, so the
                        // wheel belongs to the transcript underneath. A card
                        // clamped by max-height CAN scroll though (very short
                        // windows); it consumes the wheel toward its ends
                        // first, the same rule the tick list follows.
                        if (!event.deltaY) return;
                        const card = event.currentTarget;
                        if (!locatorWheelTargetsTranscript(true, card.scrollHeight, card.clientHeight, card.scrollTop, event.deltaY)) return;
                        onTranscriptWheel?.(event.deltaY);
                    }}
                >
                    <div className="csl-card-head">
                        <span className="csl-card-title">{activeTurn.label}</span>
                        <button
                            type="button"
                            className="csl-card-bookmark"
                            data-testid="chat-session-locator-bookmark"
                            aria-pressed={bookmarked}
                            aria-label={localizeText(lang, "Bookmark this turn", "收藏该轮", "收藏該輪")}
                            title={localizeText(lang, "Bookmark this turn", "收藏该轮", "收藏該輪")}
                            onMouseDown={(event) => {
                                if (event.button !== 0) return;
                                event.preventDefault();
                                event.stopPropagation();
                            }}
                            onClick={(event) => {
                                event.stopPropagation();
                                toggleChatTurnBookmark(sessionKey, activeTurn.id);
                            }}
                        >
                            <IconBookmark size={15} filled={bookmarked} color={bookmarked ? theme.text : theme.textMuted} />
                        </button>
                    </div>
                    {cardTimeText ? <div className="csl-card-time">{cardTimeText}</div> : null}
                    {details?.excerpt ? <div className="csl-card-excerpt">{renderLocatorExcerpt(locatorInlineSegments(details.excerpt), theme, "csl-x")}</div> : null}
                    {details?.doc || details?.editedFiles ? (
                        <div className="csl-card-chips">
                            {details?.doc ? (
                                <span className="csl-card-chip" title={details.doc.path}>
                                    <IconDocument size={13} color={theme.textMuted} />
                                    <span className="csl-card-chip-text">{details.doc.name}</span>
                                </span>
                            ) : null}
                            {details?.editedFiles ? (
                                <span className="csl-card-chip" data-testid="chat-session-locator-edited-files">
                                    <IconEdit size={13} color={theme.textMuted} />
                                    {codingAgentFileChangesLabel(lang, details.editedFiles)}
                                </span>
                            ) : null}
                        </div>
                    ) : null}
                </div>
            ) : null}
        </nav>
    );
});
