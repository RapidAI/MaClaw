// 布宝工作台输入框的 @ 任务选择浮层。
// 通过 portal 渲染到 body，避免被 .bubao-composer { overflow: hidden } 裁切。

import { memo, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { localizeText } from "../../i18n";
import { bubaoStatusLabel, bubaoStatusTone } from "./bubaoBoard";
import type { BubaoMentionCandidate } from "./bubaoMention";

interface BubaoMentionMenuProps {
    open: boolean;
    anchorEl: HTMLElement | null;
    candidates: readonly BubaoMentionCandidate[];
    activeIndex: number;
    query: string;
    lang?: string;
    onHoverIndex: (index: number) => void;
    onSelect: (candidate: BubaoMentionCandidate) => void;
}

interface MenuCoords {
    left: number;
    bottom: number;
    width: number;
    maxHeight: number;
}

export const BubaoMentionMenu = memo(function BubaoMentionMenu({
    open,
    anchorEl,
    candidates,
    activeIndex,
    query,
    lang,
    onHoverIndex,
    onSelect,
}: BubaoMentionMenuProps) {
    const [coords, setCoords] = useState<MenuCoords | null>(null);
    const listRef = useRef<HTMLDivElement | null>(null);

    useLayoutEffect(() => {
        if (!open || !anchorEl) {
            setCoords(null);
            return;
        }
        const update = () => {
            const rect = anchorEl.getBoundingClientRect();
            const width = Math.max(260, Math.min(rect.width, 560));
            const left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8));
            const bottom = Math.max(8, window.innerHeight - rect.top + 8);
            const maxHeight = Math.max(120, Math.min(296, rect.top - 16));
            setCoords({ left, bottom, width, maxHeight });
        };
        update();
        const ro = typeof ResizeObserver === "function" ? new ResizeObserver(update) : null;
        ro?.observe(anchorEl);
        window.addEventListener("resize", update);
        window.addEventListener("scroll", update, true);
        return () => {
            ro?.disconnect();
            window.removeEventListener("resize", update);
            window.removeEventListener("scroll", update, true);
        };
    }, [open, anchorEl]);

    useEffect(() => {
        if (!open || activeIndex < 0) return;
        const container = listRef.current;
        if (!container) return;
        const activeEl = container.querySelector<HTMLElement>(`[data-mention-index="${activeIndex}"]`);
        activeEl?.scrollIntoView?.({ block: "nearest" });
    }, [open, activeIndex, candidates.length]);

    if (!open || !coords) return null;

    const menu = (
        <div
            className="bubao-mention-menu"
            data-testid="bubao-mention-menu"
            role="listbox"
            aria-label={localizeText(lang, "Select a task", "选择要操作的任务", "選擇要操作的任務")}
            id="bubao-mention-listbox"
            style={{
                left: `${coords.left}px`,
                bottom: `${coords.bottom}px`,
                width: `${coords.width}px`,
                maxHeight: `${coords.maxHeight}px`,
            }}
        >
            <div className="bubao-mention-menu__header">
                <span className="bubao-mention-menu__title">
                    {query
                        ? localizeText(lang, `Tasks matching "${query}"`, `匹配「${query}」的任务`, `符合「${query}」的任務`)
                        : localizeText(lang, "Select a task to control", "选择要操作的任务", "選擇要操作的任務")}
                </span>
                <span className="bubao-mention-menu__hint">
                    {localizeText(lang, "↑↓ navigate · Enter select · Esc close", "↑↓ 切换 · Enter 确认 · Esc 关闭", "↑↓ 切換 · Enter 確認 · Esc 關閉")}
                </span>
            </div>
            <div className="bubao-mention-menu__list" ref={listRef}>
                {candidates.length === 0 ? (
                    <div className="bubao-mention-menu__empty" data-testid="bubao-mention-empty">
                        {query
                            ? localizeText(lang, `No tasks match "${query}"`, `没有匹配「${query}」的任务`, `沒有符合「${query}」的任務`)
                            : localizeText(lang, "No tasks available yet", "暂时还没有任务", "暫時還沒有任務")}
                    </div>
                ) : (
                    candidates.map((item, idx) => {
                        const isActive = idx === activeIndex;
                        const tone = bubaoStatusTone(item.status);
                        const statusText = item.status ? bubaoStatusLabel(item.status, lang) : "";
                        return (
                            <button
                                key={item.projectPath}
                                id={`bubao-mention-option-${idx}`}
                                type="button"
                                role="option"
                                aria-selected={isActive}
                                data-testid="bubao-mention-option"
                                data-mention-index={idx}
                                data-project-path={item.projectPath}
                                className={`bubao-mention-menu__item${isActive ? " is-active" : ""}`}
                                onMouseEnter={() => onHoverIndex(idx)}
                                onMouseDown={(event) => {
                                    // 防止点击选项时 textarea 失焦。
                                    event.preventDefault();
                                    onSelect(item);
                                }}
                            >
                                <span className="bubao-mention-menu__item-main">
                                    <span className="bubao-mention-menu__item-name">{item.name}</span>
                                    {item.projectLabel && item.projectLabel !== item.name && (
                                        <span className="bubao-mention-menu__item-project">{item.projectLabel}</span>
                                    )}
                                </span>
                                {statusText && (
                                    <span
                                        className="bubao-mention-menu__status bubao-task__status"
                                        data-tone={tone}
                                        data-status={item.status}
                                    >
                                        {statusText}
                                    </span>
                                )}
                            </button>
                        );
                    })
                )}
            </div>
        </div>
    );

    return createPortal(menu, document.body);
});
