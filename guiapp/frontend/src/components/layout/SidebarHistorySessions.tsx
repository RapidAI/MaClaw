import { memo, useCallback, useEffect, useRef, useState, type CSSProperties, type MouseEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { Z } from "../ui/zIndex";
import { GroupDiscussionListLocalHidden, GroupDiscussionListMinePage, GroupDiscussionSetLocalHidden } from '../../../wailsjs/go/main/App';
import { EventsOn } from '../../../wailsjs/runtime';
import { localizeText } from '../../i18n';
import { getHistoryDiscussionRelation, isHistoryDiscussionReadOnly } from '../ai/historyDiscussionUtils';
import { IconArrowDownLeft, IconArrowUpRight, IconCircleDot } from '../ai/WorkbenchIcons';

export type HistoryDiscussionSummary = {
    id?: string;
    topic?: string;
    question?: string;
    local_relation?: string;
    role?: string;
    readonly?: boolean;
    status?: string;
    participant_ids?: string[];
    created_at?: string;
    updated_at?: string;
};

type Props = {
    lang: string;
    enabled?: boolean;
    onOpenDiscussion?: (discussion: HistoryDiscussionSummary) => void;
};

type ContextMenuState = {
    x: number;
    y: number;
    item: HistoryDiscussionSummary;
};

const textForLang = localizeText;
const HISTORY_REFRESH_DELAY_MS = 150;
const HISTORY_PAGE_SIZE = 50;
const EMPTY_ITEMS: HistoryDiscussionSummary[] = [];

const toggleHiddenBtnStyle: CSSProperties = {
    border: '1px solid var(--theme-border)',
    background: 'transparent',
    color: 'var(--theme-text-secondary)',
    borderRadius: 5,
    padding: '2px 7px',
    cursor: 'pointer',
    fontSize: 11,
};

const itemBtnStyle: CSSProperties = {
    width: '100%',
    display: 'flex',
    alignItems: 'center',
    gap: 8,
    border: '1px solid var(--theme-border)',
    background: 'var(--theme-surface)',
    color: 'var(--theme-text-primary)',
    borderRadius: 6,
    padding: '8px',
    marginBottom: 6,
    cursor: 'pointer',
    textAlign: 'left',
};

const iconBoxInitiatedStyle: CSSProperties = {
    width: 22,
    height: 20,
    borderRadius: 4,
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    flexShrink: 0,
    background: 'var(--theme-info-bg)',
    color: 'var(--theme-primary)',
    fontSize: 14,
    fontWeight: 700,
    lineHeight: 1,
};

const iconBoxDefaultStyle: CSSProperties = {
    width: 22,
    height: 20,
    borderRadius: 4,
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    flexShrink: 0,
    background: 'var(--theme-surface-muted)',
    color: 'var(--theme-text-secondary)',
    fontSize: 14,
    fontWeight: 700,
    lineHeight: 1,
};

const contextMenuBaseStyle: CSSProperties = {
    position: 'fixed',
    zIndex: Z.panelTop,
    minWidth: 132,
    padding: '4px 0',
    border: '1px solid var(--theme-border)',
    borderRadius: 6,
    background: 'var(--theme-surface)',
    boxShadow: '0 6px 18px rgba(0,0,0,0.16)',
};

const menuItemStyle: CSSProperties = {
    width: '100%',
    border: 0,
    background: 'transparent',
    color: 'var(--theme-text-primary)',
    padding: '6px 12px',
    cursor: 'pointer',
    fontSize: 12,
    textAlign: 'left',
};

function safeEventsOn(eventName: string, callback: (...args: any[]) => void) {
    try {
        return EventsOn(eventName, callback);
    } catch {
        return undefined;
    }
}

const eventDiscussionKind = (event: any): string => {
    const payload = event?.payload || event || {};
    const message = payload?.message || payload?.Message || {};
    return String(message?.kind || message?.Kind || payload?.kind || payload?.Kind || event?.kind || event?.Kind || '').trim().toLowerCase();
};

const discussionRenameEventInfo = (event: any): { discussionId: string; topic: string } => {
    const outer = event?.payload || event?.Payload || event || {};
    const payload = outer?.payload || outer?.Payload || outer;
    const discussionId = String(payload?.discussion_id || payload?.discussionId || payload?.session_id || payload?.sessionId || event?.discussion_id || event?.session_id || '').trim();
    const topic = String(payload?.topic || payload?.title || payload?.Topic || payload?.Title || event?.topic || event?.title || '').trim();
    return { discussionId, topic };
};

const discussionSummaryEventInfo = (event: any) => {
    const outer = event?.payload || event?.Payload || event || {};
    const payload = outer?.payload || outer?.Payload || outer;
    const message = payload?.message || payload?.Message || {};
    const { discussionId, topic } = discussionRenameEventInfo(event);
    const status = String(payload?.status || payload?.Status || event?.status || '').trim();
    const updatedAt = String(message?.updated_at || message?.updatedAt || message?.created_at || message?.createdAt || payload?.updated_at || payload?.updatedAt || outer?.ts || event?.ts || '').trim();
    return { discussionId, topic, status, updatedAt };
};

const mergeHistoryItems = (current: HistoryDiscussionSummary[], incoming: HistoryDiscussionSummary[]) => {
    if (incoming.length === 0) return current;
    const seen = new Set(current.map(item => String(item.id || '').trim()));
    const added: HistoryDiscussionSummary[] = [];
    for (const item of incoming) {
        const id = String(item.id || '').trim();
        if (!id || seen.has(id)) continue;
        seen.add(id);
        added.push(item);
    }
    if (added.length === 0) return current;
    const merged = current.concat(added);
    return merged.sort((left, right) => {
        const leftTime = Date.parse(left.created_at || left.updated_at || '') || 0;
        const rightTime = Date.parse(right.created_at || right.updated_at || '') || 0;
        return leftTime - rightTime || String(left.id || '').localeCompare(String(right.id || ''));
    });
};

const relationMeta = (lang: string, relation: string): { icon: ReactNode; label: string } => {
    if (relation === 'initiated_by_me') {
        return {
            icon: <IconArrowUpRight size={13} color="currentColor" />,
            label: textForLang(lang, 'Started by me', '\u6211\u53d1\u8d77\u7684', '\u6211\u767c\u8d77\u7684'),
        };
    }
    if (relation === 'owned_ve_invited') {
        return {
            icon: <IconArrowDownLeft size={13} color="currentColor" />,
            label: textForLang(lang, 'My digital employee invited', '\u6211\u7684\u6570\u5b57\u5458\u5de5\u53d7\u9080', '\u6211\u7684\u6578\u5b57\u54e1\u5de5\u53d7\u9080'),
        };
    }
    return {
        icon: <IconCircleDot size={13} color="currentColor" />,
        label: textForLang(lang, 'History session', '\u5386\u53f2\u4f1a\u8bdd', '\u6b77\u53f2\u6703\u8a71'),
    };
};

type SidebarHistoryRowProps = {
    item: HistoryDiscussionSummary;
    lang: string;
    openTitle: string;
    readOnlyLabel: string;
    untitledLabel: string;
    onOpen: (item: HistoryDiscussionSummary) => void;
    onOpenContextMenu: (event: MouseEvent<HTMLButtonElement>, item: HistoryDiscussionSummary) => void;
};

const SidebarHistoryRow = memo(function SidebarHistoryRow({
    item,
    lang,
    openTitle,
    readOnlyLabel,
    untitledLabel,
    onOpen,
    onOpenContextMenu,
}: SidebarHistoryRowProps) {
    const relation = getHistoryDiscussionRelation(item);
    const readOnly = isHistoryDiscussionReadOnly(item);
    const title = item.topic || item.question || item.id || untitledLabel;
    const meta = relationMeta(lang, relation);
    const handleClick = useCallback(() => {
        onOpen(item);
    }, [item, onOpen]);
    const handleContextMenu = useCallback((event: MouseEvent<HTMLButtonElement>) => {
        onOpenContextMenu(event, item);
    }, [item, onOpenContextMenu]);
    return (
        <button
            type="button"
            onClick={handleClick}
            onContextMenu={handleContextMenu}
            title={openTitle}
            style={itemBtnStyle}
        >
            <span
                aria-hidden="true"
                title={meta.label}
                style={relation === 'initiated_by_me' ? iconBoxInitiatedStyle : iconBoxDefaultStyle}
            >
                {meta.icon}
            </span>
            <span className="shs-item-text">
                <span className="shs-item-title">{title}</span>
                <span className="shs-item-meta">{meta.label}</span>
            </span>
            {readOnly && <span className="shs-item-badge">{readOnlyLabel}</span>}
        </button>
    );
});

export const SidebarHistorySessions = memo(function SidebarHistorySessions({ lang, enabled = true, onOpenDiscussion }: Props) {
    const [items, setItems] = useState<HistoryDiscussionSummary[]>(EMPTY_ITEMS);
    const [loading, setLoading] = useState(false);
    const [loadingMore, setLoadingMore] = useState(false);
    const [hasMore, setHasMore] = useState(false);
    const [showHidden, setShowHidden] = useState(false);
    const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
    const loadSeqRef = useRef(0);
    const loadedLimitRef = useRef(HISTORY_PAGE_SIZE);
    const refreshTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const loadItems = useCallback(async (append = false) => {
        if (!enabled) return;
        const seq = loadSeqRef.current + 1;
        loadSeqRef.current = seq;
        const offset = append ? loadedLimitRef.current : 0;
        const limit = append ? HISTORY_PAGE_SIZE : Math.max(HISTORY_PAGE_SIZE, loadedLimitRef.current);
        setLoading(!append);
        setLoadingMore(append);
        try {
            const list = showHidden ? await GroupDiscussionListLocalHidden() : await GroupDiscussionListMinePage('all', limit, offset);
            const page = Array.isArray(list) ? list : EMPTY_ITEMS;
            if (loadSeqRef.current === seq) {
                loadedLimitRef.current = append ? offset + page.length : page.length;
                setHasMore(!showHidden && page.length === limit);
                setItems(prev => {
                    if (append) return mergeHistoryItems(prev, page);
                    if (page.length === 0) return prev.length === 0 ? prev : EMPTY_ITEMS;
                    return page;
                });
            }
        } catch {
            if (loadSeqRef.current === seq && !append) {
                setItems(prev => (prev.length === 0 ? prev : EMPTY_ITEMS));
                setHasMore(false);
            }
        } finally {
            if (loadSeqRef.current === seq) {
                setLoading(false);
                setLoadingMore(false);
            }
        }
    }, [enabled, showHidden]);

    useEffect(() => {
        loadedLimitRef.current = HISTORY_PAGE_SIZE;
        void loadItems();
    }, [loadItems]);

    const scheduleLoadItems = useCallback(() => {
        if (refreshTimerRef.current) clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = setTimeout(() => {
            refreshTimerRef.current = null;
            void loadItems();
        }, HISTORY_REFRESH_DELAY_MS);
    }, [loadItems]);

    useEffect(() => {
        if (!enabled) return;
        const applySummaryEvent = (event: any) => {
            const kind = eventDiscussionKind(event);
            if (kind === 'stream_chunk' || kind === 'stream_end' || kind === 'stream_status') return;
            const { discussionId, topic, status, updatedAt } = discussionSummaryEventInfo(event);
            if (!discussionId) return;
            setItems(prev => {
                let changed = false;
                const next = prev.map(item => {
                    if (String(item.id || '').trim() !== discussionId) return item;
                    const nextUpdatedAt = updatedAt || new Date().toISOString();
                    const nextTopic = topic || item.topic;
                    const nextStatus = status || item.status;
                    if (item.updated_at === nextUpdatedAt && item.topic === nextTopic && item.status === nextStatus) {
                        return item;
                    }
                    changed = true;
                    return {
                        ...item,
                        updated_at: nextUpdatedAt,
                        ...(topic ? { topic } : {}),
                        ...(status ? { status } : {}),
                    };
                });
                return changed ? next : prev;
            });
        };
        const applyRename = (event: any) => {
            const eventType = String(event?.type || event?.Type || '').trim();
            if (eventType && eventType !== 've:discussion_rename') return;
            const { discussionId, topic } = discussionRenameEventInfo(event);
            if (!discussionId || !topic) return;
            setItems(prev => {
                let changed = false;
                const next = prev.map(item => {
                    if (String(item.id || '').trim() !== discussionId || item.topic === topic) return item;
                    changed = true;
                    return { ...item, topic };
                });
                return changed ? next : prev;
            });
            scheduleLoadItems();
        };
        const offDiscussion = safeEventsOn('ve-event', applySummaryEvent);
        const offRename = safeEventsOn('ve:discussion_rename', applyRename);
        const offStreamEnd = safeEventsOn('ve:stream_end', scheduleLoadItems);
        return () => {
            if (refreshTimerRef.current) {
                clearTimeout(refreshTimerRef.current);
                refreshTimerRef.current = null;
            }
            if (typeof offDiscussion === 'function') offDiscussion();
            if (typeof offRename === 'function') offRename();
            if (typeof offStreamEnd === 'function') offStreamEnd();
        };
    }, [enabled, scheduleLoadItems]);

    useEffect(() => {
        if (!contextMenu) return;
        const close = () => setContextMenu(null);
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return;
            event.preventDefault();
            event.stopPropagation();
            close();
        };
        document.addEventListener('click', close);
        window.addEventListener('keydown', onKeyDown, true);
        window.addEventListener('scroll', close, true);
        window.addEventListener('resize', close);
        return () => {
            document.removeEventListener('click', close);
            window.removeEventListener('keydown', onKeyDown, true);
            window.removeEventListener('scroll', close, true);
            window.removeEventListener('resize', close);
        };
    }, [contextMenu]);

    const handleOpenItem = useCallback((item: HistoryDiscussionSummary) => {
        onOpenDiscussion?.(item);
    }, [onOpenDiscussion]);

    const handleOpenContextMenu = useCallback((event: MouseEvent<HTMLButtonElement>, item: HistoryDiscussionSummary) => {
        event.preventDefault();
        const vw = typeof window === 'undefined' ? 1280 : Math.max(0, window.innerWidth || 1280);
        const vh = typeof window === 'undefined' ? 720 : Math.max(0, window.innerHeight || 720);
        const x = Math.max(8, Math.min(Number(event.clientX) || 8, Math.max(8, vw - 148)));
        const y = Math.max(8, Math.min(Number(event.clientY) || 8, Math.max(8, vh - 80)));
        setContextMenu({ x, y, item });
    }, []);

    const handleToggleShowHidden = useCallback(() => {
        setShowHidden((v) => !v);
    }, []);

    const handleLoadMore = useCallback(() => {
        void loadItems(true);
    }, [loadItems]);

    const setHidden = async (item: HistoryDiscussionSummary, hidden: boolean) => {
        const id = String(item.id || '').trim();
        if (!id) return;
        await GroupDiscussionSetLocalHidden(id, hidden);
        setContextMenu(null);
        await loadItems();
    };

    if (!enabled) return null;
    const openTitle = textForLang(lang, 'Click, press Enter, or right-click to open session', '\u70b9\u51fb\u3001\u6309 Enter \u6216\u53f3\u952e\u6253\u5f00\u4f1a\u8bdd', '\u9ede\u64ca\u3001\u6309 Enter \u6216\u53f3\u9375\u6253\u958b\u6703\u8a71');
    const readOnlyLabel = textForLang(lang, 'Read-only', '\u53ea\u8bfb', '\u552f\u8b80');
    const untitledLabel = textForLang(lang, 'Untitled session', '\u672a\u547d\u540d\u4f1a\u8bdd', '\u672a\u547d\u540d\u6703\u8a71');
    return <div className="shs-root">
        <div className="shs-row">
            <span className="shs-title">{showHidden ? textForLang(lang, 'Hidden sessions', '\u5df2\u9690\u85cf\u4f1a\u8bdd', '\u5df2\u96b1\u85cf\u6703\u8a71') : textForLang(lang, 'History sessions', '\u5386\u53f2\u4f1a\u8bdd', '\u6b77\u53f2\u6703\u8a71')}</span>
            <button type="button" onClick={handleToggleShowHidden} style={toggleHiddenBtnStyle}>
                {showHidden ? textForLang(lang, 'Show visible', '\u770b\u53ef\u89c1', '\u770b\u53ef\u898b') : textForLang(lang, 'Hidden', '\u5df2\u9690\u85cf', '\u5df2\u96b1\u85cf')}
            </button>
        </div>
        {loading && <div className="shs-hint">{textForLang(lang, 'Loading...', '\u52a0\u8f7d\u4e2d...', '\u8f09\u5165\u4e2d...')}</div>}
        {!loading && items.length === 0 && <div className="shs-hint">{showHidden ? textForLang(lang, 'No hidden sessions', '\u6682\u65e0\u9690\u85cf\u4f1a\u8bdd', '\u66ab\u7121\u96b1\u85cf\u6703\u8a71') : textForLang(lang, 'No history sessions', '\u6682\u65e0\u5386\u53f2\u4f1a\u8bdd', '\u66ab\u7121\u6b77\u53f2\u6703\u8a71')}</div>}
        {items.map((item, index) => (
            <SidebarHistoryRow
                key={item.id || index}
                item={item}
                lang={lang}
                openTitle={openTitle}
                readOnlyLabel={readOnlyLabel}
                untitledLabel={untitledLabel}
                onOpen={handleOpenItem}
                onOpenContextMenu={handleOpenContextMenu}
            />
        ))}
        {!showHidden && hasMore && <button type="button" className="shs-load-more" disabled={loadingMore} onClick={handleLoadMore} style={menuItemStyle}>
            {loadingMore ? textForLang(lang, 'Loading...', '\u52a0\u8f7d\u4e2d...', '\u8f09\u5165\u4e2d...') : textForLang(lang, 'Load more', '\u52a0\u8f7d\u66f4\u591a', '\u8f09\u5165\u66f4\u591a')}
        </button>}
        {contextMenu && (() => {
            const menuNode = (
                <div role="menu" style={{ ...contextMenuBaseStyle, left: contextMenu.x, top: contextMenu.y }}>
                    <button type="button" role="menuitem" onClick={() => { onOpenDiscussion?.(contextMenu.item); setContextMenu(null); }} style={menuItemStyle}>{textForLang(lang, 'Open session', '\u6253\u5f00\u4f1a\u8bdd', '\u6253\u958b\u6703\u8a71')}</button>
                    <button type="button" role="menuitem" onClick={() => void setHidden(contextMenu.item, !showHidden)} style={menuItemStyle}>{showHidden ? textForLang(lang, 'Restore', '\u6062\u590d\u663e\u793a', '\u6062\u5fa9\u986f\u793a') : textForLang(lang, 'Hide locally', '\u672c\u5730\u9690\u85cf', '\u672c\u5730\u96b1\u85cf')}</button>
                </div>
            );
            const portalTarget = typeof document === 'undefined' ? null : (document.getElementById('App') || document.body);
            return portalTarget ? createPortal(menuNode, portalTarget) : menuNode;
        })()}
    </div>;
});
