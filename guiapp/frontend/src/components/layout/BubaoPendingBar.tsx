import { memo, useCallback, useMemo, useState, type ReactNode } from "react";
import { localizeText } from "../../i18n";

/** 后端 BubaoPendingActions 返回的一项：任务类（kind=task）或运维类（kind=ops）。 */
export interface BubaoPendingItem {
    kind?: string;
    path?: string;
    run_id?: string;
    name?: string;
    confirmation_kind?: string;
    confirmation_id?: string;
    version?: number;
    reason_text?: string;
    can_steer?: boolean;
    updated_at?: string;
    token?: string;
    title?: string;
    actions?: Array<Record<string, unknown>>;
    reply?: string;
    expires_at?: string;
    created_at?: string;
}

interface Props {
    items: readonly BubaoPendingItem[];
    lang?: string;
    /** 测试可以固定当前时刻；不传用 Date.now()。 */
    now?: number;
    onOpenTask?: (item: BubaoPendingItem) => void;
    onSteer?: (item: BubaoPendingItem) => void;
    onFocusOps?: (item: BubaoPendingItem) => void;
}

const PENDING_VISIBLE_LIMIT = 3;
const EMPTY_VISIBLE: BubaoPendingItem[] = [];

/** 卡内小图标：口径与画像卡一致（24 视窗、stroke 2、currentColor）。 */
function PendingGlyph({ children, size = 14 }: { children: ReactNode; size?: number }) {
    return (
        <svg
            width={size}
            height={size}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            focusable="false"
        >
            {children}
        </svg>
    );
}

const pendingBellIcon = (
    <>
        <path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9" />
        <path d="M10.3 21a1.94 1.94 0 0 0 3.4 0" />
    </>
);
const pendingTaskIcon = (
    <>
        <rect width="8" height="4" x="8" y="2" rx="1" ry="1" />
        <path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2" />
        <path d="m9 14 2 2 4-4" />
    </>
);
const pendingKeyIcon = (
    <>
        <path d="m21 2-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0 3 3L22 7l-3-3m-3.5 3.5L19 4" />
    </>
);

function pendingItemExpired(item: BubaoPendingItem, now: number): boolean {
    if ((item.kind || "") !== "ops") return false;
    const raw = (item.expires_at || "").trim();
    if (!raw) return false;
    const at = Date.parse(raw);
    if (Number.isNaN(at)) return false;
    return at <= now;
}

function pendingItemTitle(item: BubaoPendingItem): string {
    if (item.kind === "ops") {
        return (item.title || "").trim() || (item.reply || "").trim() || "";
    }
    return (item.name || "").trim() || (item.path || "").trim();
}

function pendingItemReason(item: BubaoPendingItem): string {
    if (item.kind === "ops") {
        return (item.reply || "").trim();
    }
    return (item.reason_text || "").trim();
}

/**
 * 输入区上方「待处理」状态条（P0-1）。
 *
 * 只展示宿主聚合接口给的事实：任务停在确认/审阅、运维提案等你点头。
 * 状态条本身不替用户确认，只把人带到处理位置；空态不占位。
 */
export const BubaoPendingBar = memo(function BubaoPendingBar({ items, lang, now, onOpenTask, onSteer, onFocusOps }: Props) {
    const [expanded, setExpanded] = useState(false);
    const [collapsed, setCollapsed] = useState(false);
    const visible = useMemo(() => {
        if (!items || items.length === 0) return EMPTY_VISIBLE;
        let currentNow = typeof now === "number" ? now : -1;
        const filtered = items.filter((item) => {
            const kind = (item.kind || "").trim();
            if (kind !== "task" && kind !== "ops") return false;
            if (!pendingItemTitle(item) && !pendingItemReason(item)) return false;
            if (kind === "ops" && (item.expires_at || "").trim()) {
                if (currentNow < 0) currentNow = Date.now();
                if (pendingItemExpired(item, currentNow)) return false;
            }
            return true;
        });
        return filtered.length === 0 ? EMPTY_VISIBLE : filtered;
    }, [items, now]);
    const shown = useMemo(
        () => (expanded ? visible : visible.slice(0, PENDING_VISIBLE_LIMIT)),
        [expanded, visible],
    );
    const toggleExpanded = useCallback(() => setExpanded((value) => !value), []);
    const toggleCollapsed = useCallback(() => setCollapsed((value) => !value), []);
    if (visible.length === 0) return null;
    const heading = localizeText(lang, "Waiting for you", "等你处理", "等你處理");
    const hasMore = visible.length > PENDING_VISIBLE_LIMIT;
    return (
        <div
            className={`bubao-pending-bar${collapsed ? " bubao-pending-bar--collapsed" : ""}`}
            data-testid="bubao-pending-bar"
            role="region"
            aria-label={heading}
        >
            <div className="bubao-pending-bar__head">
                <button
                    type="button"
                    className="bubao-pending-bar__toggle"
                    data-testid="bubao-pending-toggle"
                    aria-expanded={!collapsed}
                    onClick={toggleCollapsed}
                >
                    <span className="bubao-pending-bar__badge" aria-hidden="true">
                        <PendingGlyph size={12}>{pendingBellIcon}</PendingGlyph>
                    </span>
                    <span className="bubao-pending-bar__title">{heading}</span>
                    <span className="bubao-pending-bar__count">{visible.length}</span>
                    <span className="bubao-pending-bar__chevron" aria-hidden="true">
                        <PendingGlyph size={13}>
                            <polyline points={collapsed ? "6 9 12 15 18 9" : "18 15 12 9 6 15"} />
                        </PendingGlyph>
                    </span>
                </button>
                {!collapsed && hasMore && (
                    <button type="button" className="bubao-pending-bar__more" data-testid="bubao-pending-more"
                        onClick={toggleExpanded}>
                        {expanded
                            ? localizeText(lang, "Collapse", "收起", "收起")
                            : localizeText(lang, `${visible.length - PENDING_VISIBLE_LIMIT} more waiting`, `还有 ${visible.length - PENDING_VISIBLE_LIMIT} 件待处理`, `還有 ${visible.length - PENDING_VISIBLE_LIMIT} 件待處理`)}
                    </button>
                )}
            </div>
            {!collapsed && (
                <ul className="bubao-pending-bar__list">
                    {shown.map((item, index) => {
                        const kind = item.kind === "ops" ? "ops" : "task";
                        const key = kind === "ops" ? `ops-${item.token || index}` : `task-${item.path || ''}-${index}`;
                        const title = pendingItemTitle(item);
                        const reason = pendingItemReason(item);
                        return (
                            <li key={key} className="bubao-pending-bar__item" data-testid="bubao-pending-item"
                                data-pending-kind={kind}>
                                <span className="bubao-pending-bar__kind" aria-hidden="true">
                                    <PendingGlyph size={12}>{kind === "ops" ? pendingKeyIcon : pendingTaskIcon}</PendingGlyph>
                                </span>
                                <span className="bubao-pending-bar__text">
                                    {title && <span className="bubao-pending-bar__name" title={title}>{title}</span>}
                                    {reason && reason !== title && (
                                        <span className="bubao-pending-bar__reason" title={reason}>{reason}</span>
                                    )}
                                </span>
                                {kind === "task" ? (
                                    <span className="bubao-pending-bar__actions">
                                        <button type="button" className="bubao-pending-bar__btn"
                                            data-testid="bubao-pending-open" onClick={() => onOpenTask?.(item)}>
                                            {localizeText(lang, "Open", "去处理", "去處理")}
                                        </button>
                                        {item.can_steer && (
                                            <button type="button" className="bubao-pending-bar__btn bubao-pending-bar__btn--ghost"
                                                data-testid="bubao-pending-steer" onClick={() => onSteer?.(item)}>
                                                {localizeText(lang, "Add requirement", "补充需求", "補充需求")}
                                            </button>
                                        )}
                                    </span>
                                ) : (
                                    <span className="bubao-pending-bar__actions">
                                        <button type="button" className="bubao-pending-bar__btn"
                                            data-testid="bubao-pending-focus-ops" onClick={() => onFocusOps?.(item)}>
                                            {localizeText(lang, "Confirm", "去确认", "去確認")}
                                        </button>
                                    </span>
                                )}
                            </li>
                        );
                    })}
                </ul>
            )}
        </div>
    );
});
