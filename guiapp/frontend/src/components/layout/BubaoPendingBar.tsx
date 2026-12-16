import { useMemo, useState } from "react";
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
export function BubaoPendingBar({ items, lang, now, onOpenTask, onSteer, onFocusOps }: Props) {
    const [expanded, setExpanded] = useState(false);
    const currentNow = typeof now === "number" ? now : Date.now();
    const visible = useMemo(
        () => (items || []).filter((item) => {
            const kind = (item.kind || "").trim();
            if (kind !== "task" && kind !== "ops") return false;
            if (!pendingItemTitle(item) && !pendingItemReason(item)) return false;
            return !pendingItemExpired(item, currentNow);
        }),
        [items, currentNow],
    );
    if (visible.length === 0) return null;
    const shown = expanded ? visible : visible.slice(0, PENDING_VISIBLE_LIMIT);
    return (
        <div className="bubao-pending-bar" data-testid="bubao-pending-bar" role="region"
            aria-label={localizeText(lang, "Waiting for you", "等你处理", "等你處理")}>
            <ul className="bubao-pending-bar__list">
                {shown.map((item, index) => {
                    const kind = item.kind === "ops" ? "ops" : "task";
                    const key = kind === "ops" ? `ops-${item.token || index}` : `task-${item.path || ''}-${index}`;
                    const title = pendingItemTitle(item);
                    const reason = pendingItemReason(item);
                    return (
                        <li key={key} className="bubao-pending-bar__item" data-testid="bubao-pending-item"
                            data-pending-kind={kind}>
                            {title && <span className="bubao-pending-bar__name">{title}</span>}
                            {reason && reason !== title && (
                                <span className="bubao-pending-bar__reason" title={reason}>{reason}</span>
                            )}
                            {kind === "task" ? (
                                <span className="bubao-pending-bar__actions">
                                    <button type="button" className="bubao-pending-bar__btn"
                                        data-testid="bubao-pending-open" onClick={() => onOpenTask?.(item)}>
                                        {localizeText(lang, "Open", "去处理", "去處理")}
                                    </button>
                                    {item.can_steer && (
                                        <button type="button" className="bubao-pending-bar__btn"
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
            {visible.length > PENDING_VISIBLE_LIMIT && (
                <button type="button" className="bubao-pending-bar__more" data-testid="bubao-pending-more"
                    onClick={() => setExpanded((value) => !value)}>
                    {expanded
                        ? localizeText(lang, "Collapse", "收起", "收起")
                        : localizeText(lang, `${visible.length - PENDING_VISIBLE_LIMIT} more waiting`, `还有 ${visible.length - PENDING_VISIBLE_LIMIT} 件待处理`, `還有 ${visible.length - PENDING_VISIBLE_LIMIT} 件待處理`)}
                </button>
            )}
        </div>
    );
}
