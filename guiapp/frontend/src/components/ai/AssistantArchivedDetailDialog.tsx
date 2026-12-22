import type { CSSProperties } from "react";
import { memo, useEffect, useRef } from "react";
import { ArchiveMessageRow } from "./useConversationViewArchive";
import type { ChatMessage } from "./useAIAssistant";
import type { Theme } from "./aiAssistantPanelTheme";
import { localizeText } from "./aiAssistantI18n";

export interface AssistantArchivedDetailState {
    id: string;
    status: "loading" | "ready" | "missing";
    message?: ChatMessage;
}

interface AssistantArchivedDetailDialogProps {
    state: AssistantArchivedDetailState | null;
    lang: string;
    theme: Theme;
    onClose: () => void;
}

const backdropStyle: CSSProperties = {
    position: "fixed",
    inset: 0,
    zIndex: 39,
    background: "rgba(0,0,0,0.32)",
};

const panelStyle = (t: Theme): CSSProperties => ({
    position: "fixed",
    zIndex: 40,
    left: "50%",
    top: "50%",
    transform: "translate(-50%, -50%)",
    width: "min(760px, calc(100vw - 64px))",
    maxHeight: "calc(100vh - 96px)",
    display: "flex",
    flexDirection: "column",
    minHeight: 0,
    overflow: "hidden",
    background: t.bg,
    color: t.text,
    border: `1px solid ${t.titleBarBorder}`,
    borderRadius: "12px",
    boxShadow: "0 16px 48px rgba(0,0,0,0.18)",
    outline: "none",
});

const titleStyle: CSSProperties = { flex: 1, fontSize: "13px", fontWeight: 600 };
const scrollerStyle: CSSProperties = { flex: 1, minHeight: 0, minWidth: 0, overflowY: "auto", overscrollBehavior: "contain", padding: "12px 14px" };

/**
 * One archived turn expanded to its full body. The hot transcript keeps the
 * compacted form (terminal answer only); this dialog shows the copy the
 * archive retained — same renderer as the earlier-messages viewer.
 */
export const AssistantArchivedDetailDialog = memo(function AssistantArchivedDetailDialog({ state, lang, theme: t, onClose }: AssistantArchivedDetailDialogProps) {
    const panelRef = useRef<HTMLDivElement>(null);
    const onCloseRef = useRef(onClose);
    onCloseRef.current = onClose;
    const isOpen = Boolean(state);

    useEffect(() => {
        if (!isOpen) return;
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.stopPropagation();
                onCloseRef.current();
            }
        };
        window.addEventListener("keydown", onKey, true);
        return () => window.removeEventListener("keydown", onKey, true);
    }, [isOpen]);

    useEffect(() => {
        if (isOpen) panelRef.current?.focus();
    }, [isOpen]);

    if (!state) return null;
    return (
        <>
            <div data-testid="archived-detail-backdrop" onClick={onClose} style={backdropStyle} />
            <div
                ref={panelRef}
                role="dialog"
                aria-modal="true"
                tabIndex={-1}
                data-testid="archived-detail-dialog"
                aria-label={localizeText(lang, "Archived process detail", "归档过程明细", "歸檔過程明細")}
                style={panelStyle(t)}
            >
                <div style={{ display: "flex", alignItems: "center", gap: "8px", padding: "10px 14px", borderBottom: `1px solid ${t.titleBarBorder}` }}>
                    <span style={titleStyle}>
                        {localizeText(lang, "Archived process detail", "归档过程明细", "歸檔過程明細")}
                    </span>
                    <button
                        type="button"
                        data-testid="archived-detail-close"
                        onClick={onClose}
                        style={{ background: "none", border: "none", color: t.textMuted, cursor: "pointer", fontSize: "12px" }}
                    >
                        {localizeText(lang, "Close", "关闭", "關閉")}
                    </button>
                </div>
                <div data-testid="archived-detail-scroller" style={scrollerStyle}>
                    {state.status === "loading" ? (
                        <div style={{ color: t.textMuted, fontSize: "12px" }}>{localizeText(lang, "Loading...", "加载中...", "載入中...")}</div>
                    ) : null}
                    {state.status === "missing" ? (
                        <div style={{ color: t.textMuted, fontSize: "12px" }}>
                            {localizeText(lang, "No archived detail was kept for this turn.", "归档中没有保留这一轮的完整明细。", "歸檔中沒有保留這一輪的完整明細。")}
                        </div>
                    ) : null}
                    {state.status === "ready" && state.message ? (
                        <ArchiveMessageRow message={state.message} lang={lang} theme={t} />
                    ) : null}
                </div>
            </div>
        </>
    );
});
