import { memo, useCallback, useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from "react";
import { Z } from "../ui/zIndex";
import { DeleteSession, GetSessionCount, GetSessionFullText, ListSessionHistory, SearchSessionHistory } from "../../../wailsjs/go/main/App";
import { formatMemoryDate } from "./memoryDate";
import { colors, radius } from "./styles";
import { useSafeBackdropDismiss } from "../../hooks/useSafeBackdropDismiss";

type Translate = (en: string, zhHans: string, zhHant?: string) => string;

interface SessionSummaryItem {
    session_id: string;
    timestamp: string;
    platform: string;
    topic: string;
    text_len: number;
}

interface SessionSearchHit {
    session_id: string;
    timestamp: string;
    platform: string;
    topic: string;
    snippet: string;
    rank: number;
}

type SessionListItem = SessionSummaryItem | SessionSearchHit;

type WailsNoDragStyle = CSSProperties & {
    WebkitAppRegion?: "no-drag";
    "--wails-draggable"?: "no-drag";
};

type SessionHistoryTabProps = {
    t: Translate;
    lang: string;
    onOpenTrace?: (focus: string) => void;
};

type ViewSession = { id: string; topic: string; platform: string; timestamp: string };

const EMPTY_SESSIONS: SessionSummaryItem[] = [];

function renderSnippet(snippet: string) {
    const parts = snippet.split(/(<b>[^<]*<\/b>)/g);
    return parts.filter(Boolean).map((part, i) => {
        const m = part.match(/^<b>([^<]*)<\/b>$/);
        if (m) return <strong key={i} style={snippetHighlightStyle}>{m[1]}</strong>;
        return <span key={i}>{part}</span>;
    });
}

const SessionHistoryRow = memo(function SessionHistoryRow({
    item,
    t,
    lang,
    onView,
    onRequestDelete,
}: {
    item: SessionListItem;
    t: Translate;
    lang: string;
    onView: (sessionId: string, topic: string, platform: string, timestamp: string) => void;
    onRequestDelete: (sessionId: string) => void;
}) {
    const sid = item.session_id;
    const ts = item.timestamp;
    const platform = item.platform || "";
    const topic = item.topic || "";
    const snippet = "snippet" in item ? item.snippet : undefined;
    const textLen = "text_len" in item ? item.text_len : 0;

    const handleOpen = useCallback(() => {
        onView(sid, topic, platform, ts);
    }, [onView, platform, sid, topic, ts]);

    const handleDeleteClick = useCallback(() => {
        onRequestDelete(sid);
    }, [onRequestDelete, sid]);

    return (
        <div style={rowCardStyle}>
            <div style={rowInnerStyle}>
                <div style={rowMainStyle} onClick={handleOpen}>
                    <div style={rowHeaderStyle}>
                        <span style={platformPrefixStyle}>{(platform || "doc").slice(0, 3).toUpperCase()}</span>
                        <span style={platformBadgeStyle}>{platform || "unknown"}</span>
                        {topic && <span style={topicTextStyle}>{topic}</span>}
                    </div>
                    {snippet ? <div style={snippetStyle}>{renderSnippet(snippet)}</div> : (!topic && <div style={noTopicStyle}>{t("(no topic)", "(\u65e0\u4e3b\u9898)")}</div>)}
                    <div style={rowMetaStyle}>
                        {formatMemoryDate(ts, lang)}
                        {textLen > 0 && <> {" \u00b7 "}{textLen > 1000 ? `${(textLen / 1000).toFixed(1)}K` : textLen} {t("chars", "\u5b57\u7b26")}</>}
                    </div>
                </div>
                <div style={rowActionsStyle}>
                    <button onClick={handleOpen} title={t("View", "\u67e5\u770b")} style={iconBtnStyle}>VIEW</button>
                    <button onClick={handleDeleteClick} title={t("Delete", "\u5220\u9664")} style={deleteIconBtnStyle}>DEL</button>
                </div>
            </div>
        </div>
    );
});

export const SessionHistoryTab = memo(function SessionHistoryTab({ t, lang, onOpenTrace }: SessionHistoryTabProps) {
    const [sessions, setSessions] = useState<SessionSummaryItem[]>(EMPTY_SESSIONS);
    const [searchResults, setSearchResults] = useState<SessionSearchHit[] | null>(null);
    const [listLoading, setListLoading] = useState(false);
    const [searchLoading, setSearchLoading] = useState(false);
    const [deleting, setDeleting] = useState(false);
    const [error, setError] = useState("");
    const [query, setQuery] = useState("");
    const [totalCount, setTotalCount] = useState(0);
    const [viewSession, setViewSession] = useState<ViewSession | null>(null);
    const [fullText, setFullText] = useState("");
    const [fullTextLoading, setFullTextLoading] = useState(false);
    const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
    const listRequestRef = useRef(0);
    const searchRequestRef = useRef(0);
    const fullTextRequestRef = useRef(0);

    const loadSessions = useCallback(async (limit = 100) => {
        const requestID = ++listRequestRef.current;
        setListLoading(true);
        setError("");
        try {
            const [list, count] = await Promise.all([ListSessionHistory(limit), GetSessionCount()]);
            if (requestID !== listRequestRef.current) return;
            const nextList = Array.isArray(list) ? list : EMPTY_SESSIONS;
            setSessions(prev => (nextList.length === 0 && prev.length === 0 ? prev : nextList));
            setTotalCount(count ?? 0);
        } catch (e) {
            if (requestID === listRequestRef.current) setError(String(e));
        } finally {
            if (requestID === listRequestRef.current) setListLoading(false);
        }
    }, []);

    useEffect(() => { loadSessions(); }, [loadSessions]);

    const handleSearch = useCallback(async () => {
        const q = query.trim();
        if (!q) {
            searchRequestRef.current++;
            setSearchLoading(false);
            setSearchResults(null);
            return;
        }
        const requestID = ++searchRequestRef.current;
        setSearchLoading(true);
        setError("");
        try {
            const results = await SearchSessionHistory(q, 30);
            if (requestID !== searchRequestRef.current) return;
            const hits = Array.isArray(results) ? results : [];
            setSearchResults(hits.filter((r: any) => r.session_id && r.snippet !== "no results found"));
        } catch (e) {
            if (requestID === searchRequestRef.current) setError(String(e));
        } finally {
            if (requestID === searchRequestRef.current) setSearchLoading(false);
        }
    }, [query]);

    const clearSearch = useCallback(() => {
        searchRequestRef.current++;
        setSearchLoading(false);
        setQuery("");
        setSearchResults(null);
    }, []);

    const handleKeyDown = useCallback((e: KeyboardEvent<HTMLInputElement>) => {
        if (e.key === "Enter") void handleSearch();
    }, [handleSearch]);

    const openSessionTrace = useCallback((sessionId: string) => {
        const focus = String(sessionId || "").trim();
        if (focus) onOpenTrace?.("session:" + focus);
    }, [onOpenTrace]);

    const handleView = useCallback(async (sessionId: string, topic: string, platform: string, timestamp: string) => {
        const requestID = ++fullTextRequestRef.current;
        setViewSession({ id: sessionId, topic, platform, timestamp });
        setFullText("");
        setFullTextLoading(true);
        try {
            const text = await GetSessionFullText(sessionId);
            if (requestID === fullTextRequestRef.current) setFullText(text || "");
        } catch (e) {
            if (requestID === fullTextRequestRef.current) setFullText(`Error: ${e}`);
        } finally {
            if (requestID === fullTextRequestRef.current) setFullTextLoading(false);
        }
    }, []);

    const closeViewer = useCallback(() => {
        fullTextRequestRef.current++;
        setFullTextLoading(false);
        setViewSession(null);
    }, []);

    const handleCloseDeleteModal = useCallback(() => {
        if (!deleting) setDeleteTarget(null);
    }, [deleting]);

    const handleDelete = async (sessionId: string) => {
        if (deleting) return;
        setDeleting(true);
        setError("");
        try {
            await DeleteSession(sessionId);
            listRequestRef.current++;
            searchRequestRef.current++;
            setListLoading(false);
            setSearchLoading(false);
            setDeleteTarget(null);
            setSessions(prev => prev.filter(s => s.session_id !== sessionId));
            setSearchResults(prev => prev ? prev.filter(s => s.session_id !== sessionId) : null);
            if (viewSession?.id === sessionId) closeViewer();
            setTotalCount(prev => Math.max(0, prev - 1));
        } catch (e) {
            setError(String(e));
        } finally {
            setDeleting(false);
        }
    };

    const displayList = searchResults !== null ? searchResults : sessions;
    const loading = listLoading || searchLoading;

    return (
        <div>
            <div style={searchBarStyle}>
                <input placeholder={t("Full-text search (Enter)", "\u5168\u6587\u68c0\u7d22\uff08\u56de\u8f66\u641c\u7d22\uff09")} value={query} onChange={e => setQuery(e.target.value)} onKeyDown={handleKeyDown} aria-label={t("Search sessions", "\u641c\u7d22\u4f1a\u8bdd")} style={searchInputStyle} />
                <button onClick={handleSearch} disabled={searchLoading} style={searchLoading ? primaryBtnLoadingStyle : primaryBtnStyle}>{t("Search", "\u641c\u7d22")}</button>
                {searchResults !== null && <button onClick={clearSearch} style={neutralBtnStyle}>{t("Clear", "\u6e05\u9664")}</button>}
            </div>
            <div style={countRowStyle}>
                <span style={countTextStyle}>
                    {searchResults !== null ? `${searchResults.length} ${t("results", "\u6761\u7ed3\u679c")}` : `${totalCount} ${t("sessions total", "\u6761\u4f1a\u8bdd\u8bb0\u5f55")}`}
                </span>
            </div>
            {error && <div role="alert" style={errorTextStyle}>{error}</div>}
            {loading && <div style={loadingTextStyle}>{t("Loading...", "\u52a0\u8f7d\u4e2d...")}</div>}
            <div style={listContainerStyle}>
                {displayList.length === 0 && !loading && (
                    <div style={emptyListStyle}>
                        {searchResults !== null ? t("No matching sessions", "\u672a\u627e\u5230\u5339\u914d\u7684\u4f1a\u8bdd") : t("No session history yet", "\u6682\u65e0\u4f1a\u8bdd\u5386\u53f2")}
                    </div>
                )}
                {displayList.map(item => (
                    <SessionHistoryRow
                        key={item.session_id}
                        item={item}
                        t={t}
                        lang={lang}
                        onView={handleView}
                        onRequestDelete={setDeleteTarget}
                    />
                ))}
            </div>
            {searchResults === null && sessions.length < totalCount && (
                <button type="button" className="memory-status-refresh-btn" disabled={listLoading} onClick={() => loadSessions(sessions.length + 100)}>
                    {listLoading ? t("Loading...", "\u52a0\u8f7d\u4e2d...") : t("Load more", "\u52a0\u8f7d\u66f4\u591a")}
                </button>
            )}
            {viewSession && <SessionViewerModal t={t} lang={lang} viewSession={viewSession} fullText={fullText} loading={fullTextLoading} onClose={closeViewer} onOpenTrace={onOpenTrace ? openSessionTrace : undefined} />}
            {deleteTarget && (
                <ModalOverlay onClose={handleCloseDeleteModal}>
                    <p style={deletePromptStyle}>{t("Delete this session? This cannot be undone.", "\u786e\u5b9a\u5220\u9664\u8fd9\u6761\u4f1a\u8bdd\u8bb0\u5f55\uff1f\u6b64\u64cd\u4f5c\u4e0d\u53ef\u64a4\u9500\u3002")}</p>
                    <div style={deleteActionsStyle}>
                        <button disabled={deleting} onClick={() => setDeleteTarget(null)} style={neutralBtnStyle}>{t("Cancel", "\u53d6\u6d88")}</button>
                        <button disabled={deleting} onClick={() => handleDelete(deleteTarget)} style={dangerBtnStyle}>{deleting ? t("Deleting...", "\u5220\u9664\u4e2d...") : t("Delete", "\u5220\u9664")}</button>
                    </div>
                </ModalOverlay>
            )}
        </div>
    );
});

const SessionViewerModal = memo(function SessionViewerModal({ t, lang, viewSession, fullText, loading, onClose, onOpenTrace }: { t: Translate; lang: string; viewSession: ViewSession; fullText: string; loading: boolean; onClose: () => void; onOpenTrace?: (sessionId: string) => void }) {
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);

    return (
        <div style={overlayStyle} {...backdropProps}>
            <div
                role="dialog"
                aria-modal="true"
                style={viewerStyle}
                {...dialogProps}
            >
                <div style={viewerHeaderStyle}>
                    <div style={viewerHeaderRowStyle}>
                        <div style={viewerHeaderTitleWrapStyle}>
                            <span style={platformPrefixStyle}>{(viewSession.platform || "doc").slice(0, 3).toUpperCase()}</span>
                            <span style={platformBadgeStyle}>{viewSession.platform || "unknown"}</span>
                            <span style={viewerTitleStyle}>{viewSession.topic || t("(no topic)", "(\u65e0\u4e3b\u9898)")}</span>
                        </div>
                        <div style={viewerHeaderActionsStyle}>
                            {onOpenTrace && <button onClick={() => onOpenTrace(viewSession.id)} style={traceBtnStyle}>{t("Experience", "\u7ecf\u9a8c", "\u7d93\u9a57")}</button>}
                            <button onClick={onClose} style={neutralBtnStyle}>X</button>
                        </div>
                    </div>
                    <div style={viewerMetaStyle}>{formatMemoryDate(viewSession.timestamp, lang)} {"\u00b7"} ID: {viewSession.id}</div>
                </div>
                <div style={viewerBodyStyle}>
                    {loading ? <div style={viewerLoadingStyle}>{t("Loading...", "\u52a0\u8f7d\u4e2d...")}</div> : <pre style={preStyle}>{fullText || t("(empty)", "(\u7a7a)")}</pre>}
                </div>
            </div>
        </div>
    );
});

const ModalOverlay = memo(function ModalOverlay({ onClose, children }: { onClose: () => void; children: ReactNode }) {
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);

    useEffect(() => {
        const onKey = (e: globalThis.KeyboardEvent) => { if (e.key === "Escape") onClose(); };
        document.addEventListener("keydown", onKey);
        return () => document.removeEventListener("keydown", onKey);
    }, [onClose]);
    return (
        <div style={overlayStyle} {...backdropProps}>
            <div
                role="dialog"
                aria-modal="true"
                style={dialogStyle}
                {...dialogProps}
            >
                {children}
            </div>
        </div>
    );
});

const inputStyle: CSSProperties = { width: "100%", padding: "6px 10px", fontSize: "0.78rem", border: `1px solid ${colors.border}`, borderRadius: radius.md, background: colors.surface, color: colors.text, boxSizing: "border-box" };
const searchInputStyle: CSSProperties = { ...inputStyle, flex: 1 };
const neutralBtnStyle: CSSProperties = { padding: "6px 10px", fontSize: "0.72rem", border: `1px solid ${colors.border}`, borderRadius: radius.md, background: colors.surface, cursor: "pointer", color: colors.textSecondary, whiteSpace: "nowrap" };
const primaryBtnStyle: CSSProperties = { ...neutralBtnStyle, padding: "6px 14px", fontWeight: 600, border: `1px solid ${colors.primary}`, background: colors.primaryLight, color: colors.primaryDark };
const primaryBtnLoadingStyle: CSSProperties = { ...primaryBtnStyle, cursor: "wait", opacity: 0.6 };
const traceBtnStyle: CSSProperties = { ...neutralBtnStyle, color: colors.primaryDark };
const dangerBtnStyle: CSSProperties = { ...neutralBtnStyle, fontWeight: 600, border: `1px solid ${colors.danger}`, background: colors.dangerBg, color: colors.danger };
const iconBtnStyle: CSSProperties = { padding: "3px 8px", fontSize: "0.68rem", cursor: "pointer", background: "none", border: `1px solid ${colors.border}`, borderRadius: radius.sm, color: colors.textSecondary };
const deleteIconBtnStyle: CSSProperties = { ...iconBtnStyle, color: colors.danger };
const platformBadgeStyle: CSSProperties = { fontSize: "0.62rem", fontWeight: 600, padding: "1px 6px", borderRadius: radius.sm, background: colors.bg, color: colors.textSecondary, border: `1px solid ${colors.border}` };
const platformPrefixStyle: CSSProperties = { fontSize: "0.64rem", fontWeight: 700, color: colors.textMuted };
const snippetStyle: CSSProperties = { fontSize: "0.74rem", color: colors.textSecondary, maxHeight: 48, overflowY: "hidden", textAlign: "left", lineHeight: 1.4 };
const snippetHighlightStyle: CSSProperties = { color: colors.primary };
const searchBarStyle: CSSProperties = { display: "flex", gap: 8, marginBottom: 10, alignItems: "center" };
const countRowStyle: CSSProperties = { display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 8 };
const countTextStyle: CSSProperties = { fontSize: "0.72rem", color: colors.textSecondary };
const errorTextStyle: CSSProperties = { color: colors.danger, fontSize: "0.76rem", marginBottom: 8 };
const loadingTextStyle: CSSProperties = { fontSize: "0.76rem", color: colors.textMuted };
const listContainerStyle: CSSProperties = { display: "flex", flexDirection: "column", gap: 6, maxHeight: "calc(100vh - 340px)", overflowY: "auto", border: `1px solid ${colors.border}`, borderRadius: radius.md, padding: 6 };
const emptyListStyle: CSSProperties = { fontSize: "0.78rem", color: colors.textMuted, textAlign: "center", padding: "20px 0" };
const rowCardStyle: CSSProperties = { border: `1px solid ${colors.border}`, borderRadius: radius.md, padding: "8px 10px", background: colors.surface };
const rowInnerStyle: CSSProperties = { display: "flex", justifyContent: "space-between", alignItems: "flex-start", gap: 8 };
const rowMainStyle: CSSProperties = { flex: 1, minWidth: 0, overflow: "hidden", cursor: "pointer" };
const rowHeaderStyle: CSSProperties = { display: "flex", alignItems: "center", gap: 6, marginBottom: 3 };
const topicTextStyle: CSSProperties = { fontSize: "0.76rem", color: colors.text, fontWeight: 500, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" };
const noTopicStyle: CSSProperties = { fontSize: "0.72rem", color: colors.textMuted, fontStyle: "italic" };
const rowMetaStyle: CSSProperties = { fontSize: "0.64rem", color: colors.textMuted, marginTop: 3, textAlign: "left" };
const rowActionsStyle: CSSProperties = { display: "flex", gap: 4, flexShrink: 0, alignSelf: "flex-start" };
const deletePromptStyle: CSSProperties = { fontSize: "0.82rem", marginBottom: 16 };
const deleteActionsStyle: CSSProperties = { display: "flex", justifyContent: "flex-end", gap: 8 };
const viewerHeaderStyle: CSSProperties = { padding: "14px 18px 10px", borderBottom: `1px solid ${colors.border}`, flexShrink: 0 };
const viewerHeaderRowStyle: CSSProperties = { display: "flex", justifyContent: "space-between", alignItems: "center" };
const viewerHeaderTitleWrapStyle: CSSProperties = { display: "flex", alignItems: "center", gap: 8, minWidth: 0, flex: 1 };
const viewerTitleStyle: CSSProperties = { fontSize: "0.82rem", fontWeight: 600, color: colors.text, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" };
const viewerHeaderActionsStyle: CSSProperties = { display: "flex", gap: 6, flexShrink: 0 };
const viewerMetaStyle: CSSProperties = { fontSize: "0.66rem", color: colors.textMuted, marginTop: 4 };
const viewerBodyStyle: CSSProperties = { flex: 1, overflowY: "auto", padding: "14px 18px" };
const viewerLoadingStyle: CSSProperties = { fontSize: "0.76rem", color: colors.textMuted, padding: "20px 0", textAlign: "center" };
const overlayStyle: WailsNoDragStyle = { position: "fixed", inset: 0, background: colors.overlay, display: "flex", alignItems: "center", justifyContent: "center", zIndex: Z.overlay, WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag" };
const viewerStyle: WailsNoDragStyle = { background: colors.surface, borderRadius: radius.lg, boxShadow: "var(--shadow-xl, 0 12px 40px -8px rgba(30,58,95,0.22))", width: "90vw", maxWidth: 700, maxHeight: "80vh", display: "flex", flexDirection: "column", overflow: "hidden", WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag" };
const dialogStyle: WailsNoDragStyle = { background: colors.surface, borderRadius: radius.lg, padding: "20px 24px", minWidth: 280, boxShadow: "var(--shadow-lg, 0 8px 28px -6px rgba(30,58,95,0.18))", WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag" };
const preStyle: CSSProperties = { fontSize: "0.74rem", color: colors.text, whiteSpace: "pre-wrap", wordBreak: "break-word", margin: 0, fontFamily: "inherit", lineHeight: 1.6, textAlign: "left" };
