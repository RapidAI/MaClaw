import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { Z } from "../ui/zIndex";
import { SIDEBAR_NAV_RAIL_WIDTH } from './sidebarLayout';

export interface SystemMenuItem {
    id: string;
    icon: React.ReactNode;
    label: string;
    visible: boolean;
    badge?: number;
}

interface SystemPopupMenuProps {
    items: SystemMenuItem[];
    onSelect: (id: string) => void;
    onClose: () => void;
    returnFocus?: () => HTMLElement | null;
    ariaLabel?: string;
    /** When set, vertically center the menu at this offset (px) instead of the rail bottom. */
    anchorTop?: number;
    /** Extra CSS selector whose clicks must not count as outside clicks (the opening trigger). */
    excludeTriggerSelector?: string;
    menuId?: string;
    testIdPrefix?: string;
    /** Menu item that matches the page already open. */
    activeId?: string;
}

export const SystemPopupMenu = memo(function SystemPopupMenu({ items, onSelect, onClose, returnFocus, ariaLabel = 'System menu', anchorTop, excludeTriggerSelector, menuId = 'system-popup-menu', testIdPrefix = 'system-menu', activeId }: SystemPopupMenuProps) {
    const menuRef = useRef<HTMLDivElement>(null);
    const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const returnFocusRef = useRef(returnFocus);
    returnFocusRef.current = returnFocus;
    // Compact breakpoints shrink the rail below SIDEBAR_NAV_RAIL_WIDTH with
    // !important. A fixed 112px left then floats clear of the rail, and a
    // percentage left is the viewport because the menu is position:fixed.
    // Track the rail's laid-out right edge instead, the same viewport space
    // the vertical anchor already uses.
    const [railRight, setRailRight] = useState<number | null>(null);
    useLayoutEffect(() => {
        const rail = menuRef.current?.closest('.mc-nav-rail');
        if (!(rail instanceof HTMLElement)) return;
        const measure = () => {
            const right = rail.getBoundingClientRect().right;
            if (right <= 0) return;
            setRailRight(prev => (prev != null && Math.abs(prev - right) < 0.5 ? prev : right));
        };
        measure();
        if (typeof ResizeObserver === 'undefined') return;
        const observer = new ResizeObserver(measure);
        observer.observe(rail);
        return () => observer.disconnect();
    }, []);

    useEffect(() => {
        const triggerSelector = '[data-testid="system-menu-trigger"], .mc-legacy-rail-footer .left-nav-item[role="button"]'
            + (excludeTriggerSelector ? `, ${excludeTriggerSelector}` : '');
        const handleClickOutside = (e: MouseEvent) => {
            if (!menuRef.current || menuRef.current.contains(e.target as Node)) return;
            // The rail trigger owns the open/close toggle.  Treating its
            // mousedown as an outside click races the trigger's onClick:
            // onClose() runs first, then the trigger toggles the now-closed
            // state back open.  The static preview already excludes both
            // production trigger variants, so keep the event chain identical.
            const target = e.target as Element | null;
            if (target?.closest(triggerSelector)) return;
            onCloseRef.current();
        };
        const handleEscape = (e: KeyboardEvent) => {
            if (e.key === 'Escape') {
                e.preventDefault();
                e.stopImmediatePropagation();
                onCloseRef.current();
                const target = returnFocusRef.current?.();
                if (target) window.requestAnimationFrame(() => target.focus());
            }
        };
        // Delay click listener to avoid immediate close from the same click that opened the menu
        const timer = setTimeout(() => document.addEventListener('mousedown', handleClickOutside), 0);
        document.addEventListener('keydown', handleEscape);
        return () => {
            clearTimeout(timer);
            document.removeEventListener('mousedown', handleClickOutside);
            document.removeEventListener('keydown', handleEscape);
        };
    }, [excludeTriggerSelector]);

    const visibleItems = useMemo(() => items.filter(item => item.visible), [items]);
    itemRefs.current.length = visibleItems.length;
    const initialFocusIndex = useMemo(
        () => Math.max(0, visibleItems.findIndex(item => item.id === activeId)),
        [visibleItems, activeId],
    );
    const menuStyle = useMemo<CSSProperties>(() => ({
        // Fixed, not absolute: the menus must escape the nav rail's
        // scroll container. The rail's overflow-x hidden would clip an
        // absolutely positioned menu that starts at the rail's right
        // edge, and a scrolled rail would drag the menu with it.
        position: 'fixed',
        left: `${railRight ?? SIDEBAR_NAV_RAIL_WIDTH}px`,
        ...(anchorTop != null ? { top: `${anchorTop}px`, transform: 'translateY(-50%)' } : { bottom: '8px' }),
        zIndex: Z.overlay,
    }), [railRight, anchorTop]);

    return (
        <div
            ref={menuRef}
            id={menuId}
            className="spm-menu"
            data-testid={menuId}
            role="menu"
            aria-label={ariaLabel}
            aria-orientation="horizontal"
            style={menuStyle}
        >
            {visibleItems.map((item, index) => {
                const current = activeId === item.id;
                return (
                <button
                    key={item.id}
                    ref={node => { itemRefs.current[index] = node; }}
                    className="spm-item"
                    autoFocus={index === initialFocusIndex}
                    data-testid={`${testIdPrefix}-${item.id}`}
                    role="menuitem"
                    type="button"
                    aria-current={current ? 'page' : undefined}
                    onClick={() => { onSelect(item.id); onClose(); }}
                    onKeyDown={event => {
                        if (event.key === 'ArrowLeft' || event.key === 'ArrowRight' || event.key === 'Home' || event.key === 'End') {
                            event.preventDefault();
                            const currentIndex = itemRefs.current.indexOf(event.currentTarget);
                            if (currentIndex < 0 || itemRefs.current.length < 2) return;
                            const next = event.key === 'Home'
                                ? 0
                                : event.key === 'End'
                                    ? itemRefs.current.length - 1
                                    : (currentIndex + (event.key === 'ArrowRight' ? 1 : -1) + itemRefs.current.length) % itemRefs.current.length;
                            itemRefs.current[next]?.focus();
                            return;
                        }
                        if (event.key !== 'Enter' && event.key !== ' ') return;
                        event.preventDefault();
                        onSelect(item.id);
                        onClose();
                    }}
                >
                    <span className="spm-icon-wrap">
                        <span className="spm-icon">
                            {item.icon}
                        </span>
                        {item.badge != null && item.badge > 0 && (
                            <span className="spm-badge">
                                {item.badge > 99 ? '99+' : item.badge}
                            </span>
                        )}
                    </span>
                    <span className="spm-label">
                        {item.label}
                    </span>
                </button>
                );
            })}
        </div>
    );
});
