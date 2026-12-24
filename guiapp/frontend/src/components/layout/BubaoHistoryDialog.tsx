// 布宝工作台的「查看历史消息」对话框。
//
// 与 agent 面板的 useConversationViewArchive 同款结构：归档行分页渲染
// （每页 BUBAO_HISTORY_PAGE 条，IntersectionObserver 哨兵 + 显示更多按钮），
// 助手行走 MessageContentRenderer 的完整 Markdown 管线，用户行保持
// pre-wrap 纯文本。归档数据全在前端（bubaoChat.ts 的模块 store），
// 没有后端读取这一层，所以没有加载态。
//
// 打开/关闭由 BubaoWorkbench 管（它还要在 Escape 处理器里让位给本对话框）；
// 这里只负责对话框内部：焦点进出、Escape 关闭、分页。

import { memo, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { MessageContentRenderer } from "../ai/MessageContentRenderer";
import { useAssistantTheme } from "../ai/useAssistantTheme";
import type { Theme } from "../ai/aiAssistantPanelTheme";
import { localizeText } from "../../i18n";
import { getBubaoArchivedMessages, subscribeBubaoChat, type BubaoChatMessage } from "./bubaoChat";
import { getBubaoChatDigest, subscribeBubaoChatDigest } from "./bubaoChatDigest";
import { BubaoChatDigestView } from "./BubaoChatDigestView";

/** 每页渲染的归档行数。归档最多 200 条，一次全量渲染 Markdown 会卡对话框。 */
export const BUBAO_HISTORY_PAGE = 24;

const SENTINEL_STYLE = { height: 1 } as const;

const BubaoHistoryRow = memo(function BubaoHistoryRow({
    message,
    lang,
    theme: t,
}: {
    message: BubaoChatMessage;
    lang?: string;
    theme: Theme;
}) {
    const isUser = message.role === "user";
    const text = message.text;
    return (
        <div className="bubao-history__row" data-testid="bubao-history-row" data-role={message.role}>
            <div className="bubao-history__who">
                {isUser
                    ? localizeText(lang, "You", "你", "你")
                    : localizeText(lang, "Bubao", "布宝", "布寶")}
            </div>
            {text.trim() ? (
                isUser ? (
                    <div className="bubao-history__body" data-role="user">{text}</div>
                ) : (
                    <div className="bubao-history__body" data-role="assistant">
                        <MessageContentRenderer content={text} theme={t} messageId={`bubao-history-${message.id}`} />
                    </div>
                )
            ) : (
                <div className="bubao-history__empty">{localizeText(lang, "(no text)", "（无文本）", "（無文本）")}</div>
            )}
        </div>
    );
});

export const BubaoHistoryDialog = memo(function BubaoHistoryDialog({ lang, theme: themeProp, onClose }: { lang?: string; theme?: Theme; onClose: () => void }) {
    const archived = useSyncExternalStore(subscribeBubaoChat, getBubaoArchivedMessages, getBubaoArchivedMessages);
    const digest = useSyncExternalStore(subscribeBubaoChatDigest, getBubaoChatDigest, getBubaoChatDigest);
    const [mountedCount, setMountedCount] = useState(BUBAO_HISTORY_PAGE);
    // 与工作台同一套主题来源：跟随助手的明暗模式与配色方案，
    // Markdown 渲染的观感和 agent 的历史对话框一致。
    const storedTheme = useAssistantTheme();
    const theme = themeProp ?? storedTheme;
    const dialogRef = useRef<HTMLDivElement>(null);
    const scrollerRef = useRef<HTMLDivElement>(null);
    const sentinelRef = useRef<HTMLDivElement>(null);
    const returnFocusRef = useRef<HTMLElement | null>(null);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const archivedLengthRef = useRef(archived.length);
    archivedLengthRef.current = archived.length;
    const paging = useRef(false);
    const sentinelSeen = useRef(false);
    const lastFillHeight = useRef(0);

    useEffect(() => {
        const active = document.activeElement;
        const dialog = dialogRef.current;
        if (active instanceof HTMLElement && !dialog?.contains(active)) {
            returnFocusRef.current = active;
        }
        dialog?.focus({ preventScroll: true });
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key === "Escape") {
                event.preventDefault();
                event.stopPropagation();
                onCloseRef.current();
                return;
            }
            if (event.key !== "Tab" || !dialog) return;
            const focusables = Array.from(
                dialog.querySelectorAll<HTMLElement>(
                    'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
                ),
            ).filter((el) => el.offsetParent !== null || el === document.activeElement);
            if (focusables.length === 0) {
                event.preventDefault();
                dialog.focus();
                return;
            }
            const first = focusables[0];
            const last = focusables[focusables.length - 1];
            const current = document.activeElement as HTMLElement | null;
            if (event.shiftKey) {
                if (!current || current === first || !dialog.contains(current)) {
                    event.preventDefault();
                    last.focus();
                }
            } else if (!current || current === last || !dialog.contains(current)) {
                event.preventDefault();
                first.focus();
            }
        };
        window.addEventListener("keydown", onKey, true);
        return () => {
            window.removeEventListener("keydown", onKey, true);
            const back = returnFocusRef.current;
            returnFocusRef.current = null;
            if (back?.isConnected) back.focus();
        };
    }, []);

    useEffect(() => {
        sentinelSeen.current = false;
        lastFillHeight.current = 0;
    }, [archived]);

    const shownRows = useMemo(() => archived.slice(0, mountedCount), [archived, mountedCount]);
    const hasMoreRows = shownRows.length < archived.length;
    const showMore = useCallback(() => setMountedCount((count) => Math.min(archivedLengthRef.current, count + BUBAO_HISTORY_PAGE)), []);

    // 与 agent 对话框同款：哨兵进入视口就续一页；尚未布局（零高度宿主）
    // 或没有溢出时不走整份归档。
    useEffect(() => {
        if (!hasMoreRows) return;
        const node = sentinelRef.current;
        const root = scrollerRef.current;
        if (!node || !root || typeof IntersectionObserver === "undefined") return;
        paging.current = false;
        const observer = new IntersectionObserver((entries) => {
            const visible = entries.some((entry) => entry.isIntersecting);
            if (!visible) {
                sentinelSeen.current = false;
                return;
            }
            const scroller = scrollerRef.current;
            if (!scroller || scroller.clientHeight <= 0 || scroller.scrollHeight <= 0 || paging.current) return;
            const overflows = scroller.scrollHeight > scroller.clientHeight + 8;
            if (!overflows && lastFillHeight.current > 0 && scroller.scrollHeight <= lastFillHeight.current) return;
            if (overflows && sentinelSeen.current) return;
            if (!overflows) lastFillHeight.current = scroller.scrollHeight;
            sentinelSeen.current = true;
            paging.current = true;
            setMountedCount((count) => Math.min(archived.length, count + BUBAO_HISTORY_PAGE));
        }, { root });
        observer.observe(node);
        return () => observer.disconnect();
    }, [hasMoreRows, archived.length, mountedCount]);

    return (
        <div
            ref={dialogRef}
            className="bubao-history"
            role="dialog"
            aria-modal="true"
            tabIndex={-1}
            data-testid="bubao-history-dialog"
            aria-label={localizeText(lang, "Earlier messages", "查看历史消息", "查看歷史訊息")}
        >
            <div className="bubao-history__bar">
                <span>{localizeText(lang, "Earlier messages", "查看历史消息", "查看歷史訊息")}</span>
                <button
                    type="button"
                    className="bubao-history__close"
                    data-testid="bubao-history-close"
                    aria-label={localizeText(lang, "Close", "关闭", "關閉")}
                    title={localizeText(lang, "Close", "关闭", "關閉")}
                    onClick={onClose}
                >
                    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true" focusable="false"><path d="M6 6l12 12M18 6L6 18" /></svg>
                </button>
            </div>
            <div ref={scrollerRef} className="bubao-history__scroll" data-testid="bubao-history-scroll">
                {/* P1-3：当前摘要只读展示在历史顶部（较早记录的会话记忆）。 */}
                <BubaoChatDigestView digest={digest} lang={lang} testId="bubao-history-digest" />
                {archived.length === 0 ? (
                    <div className="bubao-history__empty">
                        {localizeText(lang, "No earlier messages", "没有更早的对话", "沒有更早的對話")}
                    </div>
                ) : (
                    <>
                        {shownRows.map((message) => (
                            <BubaoHistoryRow key={message.id} message={message} lang={lang} theme={theme} />
                        ))}
                        {hasMoreRows ? (
                            <>
                                <div ref={sentinelRef} data-testid="bubao-history-sentinel" style={SENTINEL_STYLE} />
                                <button
                                    type="button"
                                    className="bubao-history__more"
                                    data-testid="bubao-history-more"
                                    onClick={showMore}
                                >
                                    {localizeText(lang, "Show more", "显示更多", "顯示更多")}
                                </button>
                            </>
                        ) : null}
                    </>
                )}
            </div>
        </div>
    );
});
