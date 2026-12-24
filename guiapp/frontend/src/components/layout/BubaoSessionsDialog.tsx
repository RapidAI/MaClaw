// 布宝工作台的「上一场」历史场次对话框（P0-2）。
//
// 只读浏览历史场次；「接着这场聊」把该场复制为当前场次（id 从当前
// lastSeq 续增，旧场不可变），之后照常追加并落新存档。

import { memo, useCallback, useEffect, useRef, useState } from "react";
import { MessageContentRenderer } from "../ai/MessageContentRenderer";
import { BubaoChatDigestView } from "./BubaoChatDigestView";
import { useAssistantTheme } from "../ai/useAssistantTheme";
import type { Theme } from "../ai/aiAssistantPanelTheme";
import { localizeText } from "../../i18n";
import {
    getBubaoChatMessages,
    listBubaoChatSessions,
    loadBubaoChatSession,
    resumeBubaoChatSession,
    snapshotBubaoChatSession,
    type BubaoChatSessionMeta,
    type BubaoChatSessionView,
} from "./bubaoChat";

function sessionTimeLabel(meta: BubaoChatSessionMeta): string {
    const raw = (meta.ended_at || meta.started_at || "").trim();
    if (!raw) return "";
    const date = new Date(raw);
    if (Number.isNaN(date.getTime())) return raw;
    const pad = (n: number) => String(n).padStart(2, "0");
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

const EMPTY_SESSIONS: BubaoChatSessionMeta[] = [];
const CLOSE_ICON = (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true" focusable="false">
        <path d="M6 6l12 12M18 6L6 18" />
    </svg>
);

type BubaoSessionMessage = NonNullable<BubaoChatSessionView["messages"]>[number];

const BubaoSessionMessageRow = memo(function BubaoSessionMessageRow({ message, index, lang, theme }: {
    message: BubaoSessionMessage;
    index: number;
    lang?: string;
    theme: Theme;
}) {
    return (
        <div
            className="bubao-history__row"
            data-testid="bubao-session-message"
            data-role={message.role}
        >
            <div className="bubao-history__who">
                {message.role === "user"
                    ? localizeText(lang, "You", "你", "你")
                    : localizeText(lang, "Bubao", "布宝", "布寶")}
            </div>
            <div className="bubao-history__body" data-role={message.role}>
                {message.role === "assistant" && message.text?.trim() ? (
                    <MessageContentRenderer content={message.text} theme={theme} messageId={`bubao-session-${message.id}-${index}`} />
                ) : (
                    message.text || (message.report?.text || "")
                )}
            </div>
        </div>
    );
});

const BubaoSessionListRow = memo(function BubaoSessionListRow({ session, lang, onOpen }: {
    session: BubaoChatSessionMeta;
    lang?: string;
    onOpen: (sessionId: string) => void;
}) {
    const handleClick = useCallback(() => {
        onOpen(session.session_id);
    }, [onOpen, session.session_id]);
    return (
        <button
            type="button"
            className="bubao-history__row bubao-sessions__row"
            data-testid="bubao-session-row"
            data-session-id={session.session_id}
            onClick={handleClick}
        >
            <span className="bubao-history__who">{sessionTimeLabel(session)}</span>
            <span className="bubao-history__body">
                {session.summary
                    ? session.summary
                    : localizeText(
                        lang,
                        `${Number(session.message_count || 0)} messages`,
                        `${Number(session.message_count || 0)} 条对话`,
                        `${Number(session.message_count || 0)} 條對話`,
                    )}
            </span>
        </button>
    );
});

export const BubaoSessionsDialog = memo(function BubaoSessionsDialog({ lang, theme: themeProp, onClose, onResumed }: {
    lang?: string;
    theme?: Theme;
    onClose: () => void;
    onResumed?: () => void;
}) {
    const storedTheme = useAssistantTheme();
    const theme = themeProp ?? storedTheme;
    const [sessions, setSessions] = useState<BubaoChatSessionMeta[]>(EMPTY_SESSIONS);
    const [loading, setLoading] = useState(true);
    const [view, setView] = useState<BubaoChatSessionView | null>(null);
    const [viewLoading, setViewLoading] = useState(false);
    const [resuming, setResuming] = useState(false);
    const resumingRef = useRef(false);
    resumingRef.current = resuming;
    const dialogRef = useRef<HTMLDivElement>(null);
    const returnFocusRef = useRef<HTMLElement | null>(null);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const onResumedRef = useRef(onResumed);
    onResumedRef.current = onResumed;
    const mountedRef = useRef(true);
    const openReqIdRef = useRef(0);

    useEffect(() => {
        mountedRef.current = true;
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
                if (!resumingRef.current) onCloseRef.current();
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
            mountedRef.current = false;
            window.removeEventListener("keydown", onKey, true);
            const back = returnFocusRef.current;
            returnFocusRef.current = null;
            if (back?.isConnected) back.focus();
        };
    }, []);

    useEffect(() => {
        let cancelled = false;
        void (async () => {
            const rows = await listBubaoChatSessions();
            if (cancelled) return;
            setSessions(rows);
            setLoading(false);
        })();
        return () => { cancelled = true; };
    }, []);

    const handleClose = useCallback(() => {
        onCloseRef.current();
    }, []);

    const handleBack = useCallback(() => {
        openReqIdRef.current += 1;
        setViewLoading(false);
        setView(null);
    }, []);

    const openSession = useCallback(async (sessionId: string) => {
        const reqId = ++openReqIdRef.current;
        setViewLoading(true);
        const loaded = await loadBubaoChatSession(sessionId);
        if (!mountedRef.current || openReqIdRef.current !== reqId) return;
        setViewLoading(false);
        setView(loaded);
    }, []);

    const handleOpenSession = useCallback((sessionId: string) => {
        void openSession(sessionId);
    }, [openSession]);

    const resume = useCallback(async () => {
        if (!view || resuming) return;
        setResuming(true);
        try {
            // 当前场还有真实内容：先留档，再切过去，别把正在聊的这场弄丢。
            if (getBubaoChatMessages().length > 0) {
                await snapshotBubaoChatSession("new");
            }
            if (!mountedRef.current) return;
            resumeBubaoChatSession(view);
            onResumedRef.current?.();
            onCloseRef.current();
        } finally {
            if (mountedRef.current) setResuming(false);
        }
    }, [view, resuming]);

    const handleResume = useCallback(() => {
        void resume();
    }, [resume]);

    const title = localizeText(lang, "Previous sessions", "上一场", "上一場");
    return (
        <div
            ref={dialogRef}
            className="bubao-history bubao-sessions"
            role="dialog"
            aria-modal="true"
            tabIndex={-1}
            data-testid="bubao-sessions-dialog"
            aria-label={title}
        >
            <div className="bubao-history__bar">
                <span>{title}</span>
                <button
                    type="button"
                    className="bubao-history__close"
                    data-testid="bubao-sessions-close"
                    aria-label={localizeText(lang, "Close", "关闭", "關閉")}
                    title={localizeText(lang, "Close", "关闭", "關閉")}
                    onClick={handleClose}
                >
                    {CLOSE_ICON}
                </button>
            </div>
            <div className="bubao-history__scroll" data-testid="bubao-sessions-scroll">
                {loading ? (
                    <div className="bubao-history__empty" data-testid="bubao-sessions-loading">
                        {localizeText(lang, "Loading...", "加载中…", "載入中…")}
                    </div>
                ) : sessions.length === 0 ? (
                    <div className="bubao-history__empty" data-testid="bubao-sessions-empty">
                        {localizeText(lang, "No previous sessions", "还没有上一场", "還沒有上一場")}
                    </div>
                ) : viewLoading && !view ? (
                    <div className="bubao-history__empty" data-testid="bubao-session-loading">
                        {localizeText(lang, "Loading...", "加载中…", "載入中…")}
                    </div>
                ) : view ? (
                    <div className="bubao-sessions__view" data-testid="bubao-session-view">
                        <div className="bubao-sessions__viewbar">
                            <button
                                type="button"
                                className="bubao-history__more"
                                data-testid="bubao-session-back"
                                disabled={resuming}
                                onClick={handleBack}
                            >
                                {localizeText(lang, "Back", "返回列表", "返回列表")}
                            </button>
                            <button
                                type="button"
                                className="bubao-history__more bubao-sessions__resume"
                                data-testid="bubao-session-resume"
                                disabled={resuming}
                                onClick={handleResume}
                            >
                                {resuming
                                    ? localizeText(lang, "Continuing...", "切换中…", "切換中…")
                                    : localizeText(lang, "Continue this chat", "接着这场聊", "接著這場聊")}
                            </button>
                        </div>
                        {viewLoading ? (
                            <div className="bubao-history__empty">
                                {localizeText(lang, "Loading...", "加载中…", "載入中…")}
                            </div>
                        ) : (
                            <>
                            {/* P1-3：这一场随快照归档的摘要（只读）。 */}
                            <BubaoChatDigestView digest={view.digest} lang={lang} testId="bubao-session-digest" />
                            {(view.messages || []).map((message, index) => (
                                <BubaoSessionMessageRow
                                    key={`${message.id}-${index}`}
                                    message={message}
                                    index={index}
                                    lang={lang}
                                    theme={theme}
                                />
                            ))}
                            </>
                        )}
                    </div>
                ) : (
                    sessions.map((session) => (
                        <BubaoSessionListRow
                            key={session.session_id}
                            session={session}
                            lang={lang}
                            onOpen={handleOpenSession}
                        />
                    ))
                )}
            </div>
        </div>
    );
});
