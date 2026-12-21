import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import { AIAssistantAttachmentPreviewDataURL, ConversationViewArchiveCount, LoadAIAssistantUIArchive, LoadProjectTabConversationArchive } from "../../../wailsjs/go/main/App";
import type { ChatMessage } from "./useAIAssistant";
import type { Theme } from "./aiAssistantPanelTheme";
import { localizeText } from "./aiAssistantI18n";
import { messageIsLocalSession } from "./aiAssistantPanelSessionUtils";
import { splitConversationView } from "./conversationViewWindow";
import { MessageContentRenderer } from "./MessageContentRenderer";
import { reasoningTrailMarkdownOptions } from "./aiAssistantMarkdown";
import { isBrowserEchoFieldLabel } from "./rolePrefixDisplay";
import { locatorCssEscape, retainLocatorUserMessages, userTurnScrollTop } from "./chatSessionLocatorModel";
import { cssPerVisualPx } from "./conversationRenderWindow";
import { isImageAttachmentPath } from "./userTurnDisplay";
import { archiveMessageView } from "./assistantArchiveBody";
import { renderScreenshotPreview } from "./aiAssistantMarkdownMedia";
import { UserAttachmentChip } from "./UserAttachmentChip";

/** Rows mounted per page. The archive holds up to 800 messages; parsing every Markdown body on open freezes the dialog. */
export const CONVERSATION_ARCHIVE_RENDER_PAGE = 24;

interface ConversationViewArchiveOptions {
    messages: ChatMessage[];
    /** "desktop" or "tab:<tabId>". */
    scope: string;
    enabled: boolean;
    lang: string;
    theme: Theme;
}

function sameStrings(left: readonly string[] | undefined, right: readonly string[] | undefined): boolean {
    const a = left || [];
    const b = right || [];
    if (a.length !== b.length) return false;
    for (let index = 0; index < a.length; index += 1) {
        if (a[index] !== b[index]) return false;
    }
    return true;
}

function sameAttachmentNames(prev: ChatMessage, next: ChatMessage): boolean {
    const left = prev.attachments || [];
    const right = next.attachments || [];
    if (left.length !== right.length) return false;
    for (let index = 0; index < left.length; index += 1) {
        if (left[index].fileName !== right[index].fileName
            || left[index].filePath !== right[index].filePath
            || !!left[index].isImage !== !!right[index].isImage) return false;
    }
    return true;
}

function archiveRowUnchanged(prev: ChatMessage, next: ChatMessage): boolean {
    return prev.role === next.role
        && prev.content === next.content
        && prev.reasoning === next.reasoning
        && prev.resultText === next.resultText
        && prev.resultStatus === next.resultStatus
        && prev.localFilePath === next.localFilePath
        && sameStrings(prev.localFilePaths, next.localFilePaths)
        && (prev.toolCalls?.length || 0) === (next.toolCalls?.length || 0)
        && (prev.codingTimeline?.length || 0) === (next.codingTimeline?.length || 0)
        && prev.thumbnailBase64 === next.thumbnailBase64
        && prev.imageKey === next.imageKey
        && sameAttachmentNames(prev, next)
        && sameFields(prev, next);
}

function sameFields(prev: ChatMessage, next: ChatMessage): boolean {
    const left = prev.fields || [];
    const right = next.fields || [];
    if (left.length !== right.length) return false;
    for (let index = 0; index < left.length; index += 1) {
        if (left[index]?.label !== right[index]?.label || left[index]?.value !== right[index]?.value) return false;
    }
    return true;
}

/** Same rule as the live bubble: a capture with text is hidden unless a saved file owns it. */
function archiveScreenshot(message: ChatMessage): string {
    const data = message.thumbnailBase64 || message.imageKey || "";
    if (!data) return "";
    const hasSavedArtifact = assistantSavedPaths(message).length > 0;
    // Any field counts, including browser echo: the live bubble uses the same check.
    const hasText = !!(message.content?.trim() || message.reasoning?.trim() || message.fields?.length);
    return hasSavedArtifact || !hasText ? data : "";
}

/** Saved files for one reply. `localFilePath` stays even when the list omitted it. */
function assistantSavedPaths(message: ChatMessage): string[] {
    const paths: string[] = [];
    const seen = new Set<string>();
    const push = (path: string | undefined) => {
        const trimmed = path?.trim();
        if (!trimmed) return;
        const key = trimmed.toLowerCase();
        if (seen.has(key)) return;
        seen.add(key);
        paths.push(trimmed);
    };
    push(message.localFilePath);
    for (const path of message.localFilePaths || []) push(path);
    return paths;
}

/** Chips the live bubble actually draws. Browser echo and recorder metadata stay out. */
function visibleArchiveFields(message: ChatMessage): Array<{ label: string; value: string }> {
    const out: Array<{ label: string; value: string }> = [];
    for (const field of message.fields || []) {
        const label = String(field?.label || "").trim();
        const lower = label.toLowerCase();
        if (!label || lower === "recording_title" || lower === "recording_purpose" || isBrowserEchoFieldLabel(label)) continue;
        const value = String(field?.value || "").trim();
        if (!value) continue;
        out.push({ label, value });
    }
    return out;
}

function baseName(filePath: string): string {
    return filePath.split(/[\\/]/).filter(Boolean).pop() || filePath;
}

/** History stores no image bytes. Resolve the same preview the live chip uses, from the saved path. */
function ArchiveSavedScreenshot({ filePath, lang, theme: t }: { filePath: string; lang: string; theme: Theme }) {
    const [data, setData] = useState("");
    useEffect(() => {
        let active = true;
        setData("");
        void AIAssistantAttachmentPreviewDataURL(filePath)
            .then((url) => {
                if (!active) return;
                const text = String(url || "");
                const marker = "base64,";
                const at = text.indexOf(marker);
                setData(at >= 0 ? text.slice(at + marker.length) : text);
            })
            .catch(() => {
                if (active) setData("");
            });
        return () => { active = false; };
    }, [filePath]);
    if (!data) return null;
    return <>{renderScreenshotPreview(data, filePath, t, lang)}</>;
}

/** Keep object identity for unchanged rows so an archive reload does not reparse Markdown. */
export function reuseArchiveRows(prev: ChatMessage[], next: ChatMessage[]): ChatMessage[] {
    if (prev.length === 0 || next.length === 0) return next;
    const prevById = new Map(prev.map((message) => [message.id, message]));
    let reused = 0;
    const merged = next.map((message) => {
        const old = prevById.get(message.id);
        if (old && archiveRowUnchanged(old, message)) {
            reused += 1;
            return old;
        }
        return message;
    });
    if (reused === next.length && prev.length === next.length && merged.every((message, index) => message === prev[index])) return prev;
    return merged;
}

/**
 * The disk read is a snapshot. As the hot window advances, rows that were on
 * screen join `earlier` and leave the DOM. Append those, and drop rows that
 * have returned to the live window, without reading the archive again.
 * An empty snapshot stays empty so the first load is not skipped.
 */
export function foldWindowIntoArchiveRows(
    prev: readonly ChatMessage[],
    earlier: readonly ChatMessage[],
    liveIds: ReadonlySet<string>,
): ChatMessage[] {
    if (prev.length === 0) return prev as ChatMessage[];
    const kept = liveIds.size === 0 ? prev : prev.filter((message) => !message.id || !liveIds.has(message.id));
    const known = new Set<string>();
    for (const message of kept) {
        if (message.id) known.add(message.id);
    }
    const missing: ChatMessage[] = [];
    for (const message of earlier) {
        if (!message.id || known.has(message.id)) continue;
        known.add(message.id);
        missing.push(message);
    }
    if (missing.length === 0) return kept.length === prev.length ? (prev as ChatMessage[]) : (kept as ChatMessage[]);
    return [...kept, ...missing];
}

function dedupeMessages(messages: ChatMessage[]): ChatMessage[] {
    const seen = new Set<string>();
    const out: ChatMessage[] = [];
    for (const message of messages) {
        if (!message.id || seen.has(message.id)) continue;
        seen.add(message.id);
        out.push(message);
    }
    return out;
}

function asChatMessages(raw: unknown): ChatMessage[] {
    if (!Array.isArray(raw)) return [];
    return raw.filter((message) => {
        if (!message || typeof message !== "object") return false;
        const row = message as ChatMessage;
        return !!row.id && !!row.role;
    }) as ChatMessage[];
}

const archiveRowStyle: CSSProperties = {
    marginBottom: "12px",
    minWidth: 0,
};

/** Read-only row. Assistant text uses the same Markdown pipeline as the live transcript. User text stays pre-wrap. */
export const ArchiveMessageRow = memo(function ArchiveMessageRow({ message, lang, theme: t }: { message: ChatMessage; lang: string; theme: Theme }) {
    const view = useMemo(() => archiveMessageView(message), [message]);
    const screenshot = useMemo(() => archiveScreenshot(message), [message]);
    const savedPaths = useMemo(() => message.role === "assistant" ? assistantSavedPaths(message) : [], [message]);
    const fields = useMemo(() => message.role === "assistant" ? visibleArchiveFields(message) : [], [message]);
    // Inline bytes win. After a restart those bytes are gone and only the path remains.
    const imagePath = savedPaths.find((path) => isImageAttachmentPath(path)) || "";
    const restoredImagePath = screenshot ? "" : imagePath;
    const shotPath = message.localFilePath?.trim() || imagePath;
    const savedNames = savedPaths.map(baseName).filter(Boolean);
    const isUser = message.role === "user";
    const [reasoningOpen, setReasoningOpen] = useState(false);
    const hasPicture = !!screenshot || !!restoredImagePath;
    return (
        <div data-testid="conversation-archive-message" data-locator-turn={isUser ? message.id : undefined} style={archiveRowStyle}>
            <div style={{ fontSize: "11px", color: t.textMuted, marginBottom: "2px" }}>
                {isUser
                    ? localizeText(lang, "You", "你", "你")
                    : localizeText(lang, "Assistant", "助手", "助手")}
            </div>
            {screenshot ? renderScreenshotPreview(screenshot, shotPath || undefined, t, lang) : null}
            {restoredImagePath ? <ArchiveSavedScreenshot filePath={restoredImagePath} lang={lang} theme={t} /> : null}
            {view.body ? (
                <div style={{ fontSize: "13px", lineHeight: 1.55, minWidth: 0, overflowWrap: "break-word", whiteSpace: isUser ? "pre-wrap" : "normal" }}>
                    <MessageContentRenderer content={view.body} theme={t} isUser={isUser} messageId={message.id} />
                </div>
            ) : view.attachments.length === 0 && !hasPicture && savedNames.length === 0 && fields.length === 0 && !view.reasoning ? (
                <div style={{ fontSize: "13px", lineHeight: 1.55, color: t.textMuted }}>
                    {localizeText(lang, "(no text)", "（无文本）", "（無文本）")}
                </div>
            ) : null}
            {fields.length > 0 ? (
                <div data-testid="conversation-archive-fields" style={{ marginTop: view.body ? "6px" : 0, fontSize: "12px", lineHeight: 1.45 }}>
                    {fields.map((field) => (
                        <div key={`${field.label}:${field.value}`} style={{ overflowWrap: "break-word" }}>
                            <span style={{ color: t.textMuted }}>{field.label}: </span>
                            <span>{field.value}</span>
                        </div>
                    ))}
                </div>
            ) : null}
            {view.attachments.length > 0 ? (
                <div data-testid="conversation-archive-files" style={{ display: "flex", flexWrap: "wrap", gap: "6px", marginTop: view.body ? "6px" : 0 }}>
                    {view.attachments.map((attachment, index) => (
                        <UserAttachmentChip key={`${attachment.filePath}-${index}`} attachment={attachment} theme={t} lang={lang} />
                    ))}
                </div>
            ) : null}
            {savedNames.length > 0 ? (
                <div data-testid="conversation-archive-saved" style={{ marginTop: "4px", fontSize: "12px", color: t.textMuted, overflowWrap: "break-word" }}>
                    {savedNames.join("、")}
                </div>
            ) : null}
            {view.reasoning ? (
                <div style={{ marginTop: "6px" }}>
                    <button
                        type="button"
                        data-testid="conversation-archive-reasoning"
                        aria-expanded={reasoningOpen}
                        onClick={() => setReasoningOpen((open) => !open)}
                        style={{ background: "none", border: "none", padding: 0, color: t.textMuted, cursor: "pointer", fontSize: "12px" }}
                    >
                        {localizeText(lang, "Thinking process...", "思考过程...", "思考過程...")}
                    </button>
                    {reasoningOpen ? (
                        <div style={{ marginTop: "6px", minWidth: 0, overflowWrap: "break-word" }}>
                            <MessageContentRenderer content={view.reasoning} theme={t} messageId={`${message.id}:reasoning`} markdownOptions={reasoningTrailMarkdownOptions} />
                        </div>
                    ) : null}
                </div>
            ) : null}
        </div>
    );
});

export function useConversationViewArchive({ messages, scope, enabled, lang, theme: t }: ConversationViewArchiveOptions): {
    visibleMessages: ChatMessage[];
    /** User rows the rail indexes, oldest first. Identity stays put while a reply streams. */
    locatorMessages: ChatMessage[];
    /** Lazy getter for the full rows behind locatorMessages, oldest first, for per-turn hover details. */
    getLocatorSourceMessages: () => ChatMessage[];
    earlierCount: number;
    /** Load the disk archive without opening the viewer. No-op once loaded. */
    ensureArchiveRows: () => void;
    /** Open the earlier-messages viewer scrolled to this row. */
    revealArchiveMessage: (id: string) => void;
    banner: ReactNode;
    dialog: ReactNode;
} {
    const { visible, earlier } = useMemo(() => splitConversationView(messages), [messages]);
    const [serverCount, setServerCount] = useState(0);
    const [open, setOpen] = useState(false);
    const [loading, setLoading] = useState(false);
    const [rows, setRows] = useState<ChatMessage[]>([]);
    const [revealId, setRevealId] = useState("");
    const [mountedCount, setMountedCount] = useState(CONVERSATION_ARCHIVE_RENDER_PAGE);
    const loadGen = useRef(0);
    const messagesRef = useRef(messages);
    const earlierRef = useRef(earlier);
    const visibleRef = useRef(visible);
    const scopeRef = useRef(scope);
    messagesRef.current = messages;
    earlierRef.current = earlier;
    visibleRef.current = visible;
    scopeRef.current = scope;
    const dialogRef = useRef<HTMLDivElement>(null);
    const returnFocusRef = useRef<HTMLElement | null>(null);
    const scrollerRef = useRef<HTMLDivElement>(null);
    const sentinelRef = useRef<HTMLDivElement>(null);
    const paging = useRef(false);
    const sentinelSeen = useRef(false);
    const lastFillHeight = useRef(0);
    const rowsRef = useRef(rows);
    const openRef = useRef(open);
    const archiveLoadStartedRef = useRef(false);
    const archiveWarmPendingRef = useRef(false);
    // True after this scope has shown a transcript. Used to tell a clear from
    // the empty array the panel passes before history arrives.
    const transcriptNonEmptyRef = useRef(messages.length > 0);
    // Set when the transcript becomes empty on this scope. Holds until a message
    // returns, so a stale count cannot remount the rail and reload the snapshot.
    const suppressEmptyCountRef = useRef(false);
    const earlierCountRef = useRef(0);
    const locatorUsersRef = useRef<ChatMessage[]>([]);
    // Cache the latest archive count per scope + message count so switching
    // back and forth between idle tabs avoids redundant backend IPC calls.
    const countCacheRef = useRef<Map<string, { messageCount: number; count: number }>>(new Map());
    rowsRef.current = rows;
    openRef.current = open;

    useEffect(() => {
        if (!enabled || !scope) {
            setServerCount(0);
            return;
        }
        const cached = countCacheRef.current.get(scope);
        if (cached && cached.messageCount === messages.length) {
            setServerCount(prev => (prev === cached.count ? prev : cached.count));
            return;
        }
        let cancelled = false;
        const loadCount = typeof ConversationViewArchiveCount === "function"
            ? ConversationViewArchiveCount(scope)
            : Promise.resolve(0);
        void Promise.resolve(loadCount).then((count) => {
            if (cancelled) return;
            // A cleared transcript stays empty until the next message. A count
            // that raced the disk wipe still names the conversation just deleted.
            if (suppressEmptyCountRef.current && messagesRef.current.length === 0) {
                countCacheRef.current.delete(scope);
                setServerCount(0);
                return;
            }
            const nextCount = Math.max(0, Number(count) || 0);
            countCacheRef.current.delete(scope);
            countCacheRef.current.set(scope, { messageCount: messages.length, count: nextCount });
            while (countCacheRef.current.size > 50) {
                const oldest = countCacheRef.current.keys().next().value;
                if (oldest === undefined) break;
                countCacheRef.current.delete(oldest);
            }
            setServerCount(prev => (prev === nextCount ? prev : nextCount));
        }).catch(() => {
            if (!cancelled) setServerCount(0);
        });
        return () => {
            cancelled = true;
        };
    }, [enabled, scope, messages.length]);

    const seenScope = useRef(scope);
    useEffect(() => {
        if (seenScope.current === scope) return;
        seenScope.current = scope;
        // The new scope's first paint is not a clear of the scope we left.
        transcriptNonEmptyRef.current = messagesRef.current.length > 0;
        suppressEmptyCountRef.current = false;
        loadGen.current += 1;
        archiveLoadStartedRef.current = false;
        archiveWarmPendingRef.current = false;
        setRevealId("");
        setOpen(false);
        setRows([]);
        setMountedCount(CONVERSATION_ARCHIVE_RENDER_PAGE);
    }, [scope]);
    const transcriptEmpty = messages.length === 0;
    useEffect(() => {
        const has = !transcriptEmpty;
        const had = transcriptNonEmptyRef.current;
        transcriptNonEmptyRef.current = has;
        if (has) {
            suppressEmptyCountRef.current = false;
            return;
        }
        if (!had) return;
        // Same scope, transcript removed (开始新对话, /clear, new expert task).
        // The snapshot is the prefix of the conversation that just left the screen.
        suppressEmptyCountRef.current = true;
        countCacheRef.current.delete(scope);
        loadGen.current += 1;
        archiveLoadStartedRef.current = false;
        archiveWarmPendingRef.current = false;
        setRevealId("");
        setOpen(false);
        setRows([]);
        setServerCount(0);
        setLoading(false);
        setMountedCount(CONVERSATION_ARCHIVE_RENDER_PAGE);
    }, [transcriptEmpty]);

    useEffect(() => {
        if (!open) {
            const back = returnFocusRef.current;
            returnFocusRef.current = null;
            if (back?.isConnected) back.focus();
            return;
        }
        const active = document.activeElement;
        const dialog = dialogRef.current;
        if (active instanceof HTMLElement && !dialog?.contains(active)) {
            returnFocusRef.current = active;
        }
        dialog?.focus({ preventScroll: true });
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") setOpen(false);
        };
        // React's wheel and touch listeners are passive, so they cannot cancel
        // the live transcript scroller that this dialog is mounted inside.
        const stopFrameGesture = (event: Event) => {
            if (scrollerRef.current?.contains(event.target as Node)) return;
            event.preventDefault();
        };
        dialog?.addEventListener("wheel", stopFrameGesture, { passive: false });
        dialog?.addEventListener("touchmove", stopFrameGesture, { passive: false });
        window.addEventListener("keydown", onKey);
        return () => {
            dialog?.removeEventListener("wheel", stopFrameGesture);
            dialog?.removeEventListener("touchmove", stopFrameGesture);
            window.removeEventListener("keydown", onKey);
        };
    }, [open]);

    useEffect(() => {
        sentinelSeen.current = false;
        lastFillHeight.current = 0;
    }, [rows, open]);

    const earlierCount = Math.max(earlier.length, serverCount);
    earlierCountRef.current = earlierCount;
    const loadArchiveRows = useCallback(() => {
        const gen = ++loadGen.current;
        archiveLoadStartedRef.current = true;
        setLoading(true);
        const requestedScope = scopeRef.current;
        const load = requestedScope.startsWith("tab:")
            ? (typeof LoadProjectTabConversationArchive === "function"
                ? LoadProjectTabConversationArchive(requestedScope.slice(4))
                : Promise.resolve([]))
            : (typeof LoadAIAssistantUIArchive === "function"
                ? LoadAIAssistantUIArchive()
                : Promise.resolve([]));
        void Promise.resolve(load).then((remote) => {
            if (loadGen.current !== gen) return;
            const currentMessages = messagesRef.current;
            const currentEarlier = earlierRef.current;
            const currentScope = scopeRef.current;
            const known = new Set(currentMessages.map((message) => message.id));
            const older = asChatMessages(remote).filter((message) => {
                if (currentScope === "desktop" && !messageIsLocalSession(message)) return false;
                return !message.id || !known.has(message.id);
            });
            const next = dedupeMessages([...older, ...currentEarlier]);
            setRows((prev) => reuseArchiveRows(prev, next));
        }).catch(() => {
            if (loadGen.current !== gen) return;
            archiveLoadStartedRef.current = false;
            const next = dedupeMessages(earlierRef.current);
            setRows((prev) => reuseArchiveRows(prev, next));
        }).finally(() => {
            if (loadGen.current === gen) setLoading(false);
        });
    }, []);
    const openArchive = () => {
        if (!open) setMountedCount(CONVERSATION_ARCHIVE_RENDER_PAGE);
        setOpen(true);
        loadArchiveRows();
    };
    const ensureArchiveRows = useCallback(() => {
        if (suppressEmptyCountRef.current && messagesRef.current.length === 0) {
            archiveWarmPendingRef.current = false;
            return;
        }
        const currentScope = scopeRef.current;
        const supported = currentScope === "desktop" || currentScope.startsWith("tab:");
        if (!supported || archiveLoadStartedRef.current || rowsRef.current.length > 0) {
            archiveWarmPendingRef.current = false;
            return;
        }
        // The count request is still in flight. Remember the ask and load when it lands.
        if (earlierCountRef.current <= 0 && earlierRef.current.length === 0) {
            archiveWarmPendingRef.current = true;
            return;
        }
        archiveWarmPendingRef.current = false;
        loadArchiveRows();
    }, [loadArchiveRows]);
    useEffect(() => {
        if (!archiveWarmPendingRef.current) return;
        ensureArchiveRows();
    }, [earlierCount, earlier.length, ensureArchiveRows]);
    // Length and the two edges. A streaming reply keeps this key, so the fold
    // does not walk the archive on each token.
    const archiveWindowKey = `${earlier.length}\0${earlier[0]?.id || ""}\0${earlier[earlier.length - 1]?.id || ""}\0${visible.length}\0${visible[0]?.id || ""}`;
    useEffect(() => {
        if (!archiveLoadStartedRef.current) return;
        const liveIds = new Set(visibleRef.current.map((message) => message.id));
        setRows((prev) => foldWindowIntoArchiveRows(prev, earlierRef.current, liveIds));
    }, [archiveWindowKey]);
    const revealArchiveMessage = useCallback((id: string) => {
        const trimmed = id.trim();
        const currentScope = scopeRef.current;
        const supported = currentScope === "desktop" || currentScope.startsWith("tab:");
        if (!trimmed || !supported) return;
        if (!openRef.current) setMountedCount(CONVERSATION_ARCHIVE_RENDER_PAGE);
        setRevealId(trimmed);
        setOpen(true);
        if (rowsRef.current.length === 0 && !archiveLoadStartedRef.current) loadArchiveRows();
    }, [loadArchiveRows]);

    const shownRows = rows.slice(0, mountedCount);
    const hasMoreRows = shownRows.length < rows.length;
    const showMore = () => setMountedCount((count) => Math.min(rows.length, count + CONVERSATION_ARCHIVE_RENDER_PAGE));

    useEffect(() => {
        if (!open || !hasMoreRows) return;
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
            // No layout yet (or a zero-height host): do not walk the whole archive.
            if (!scroller || scroller.clientHeight <= 0 || scroller.scrollHeight <= 0 || paging.current) return;
            const overflows = scroller.scrollHeight > scroller.clientHeight + 8;
            if (!overflows && lastFillHeight.current > 0 && scroller.scrollHeight <= lastFillHeight.current) return;
            // The end staying on screen after a fill is not a new scroll.
            if (overflows && sentinelSeen.current) return;
            if (!overflows) lastFillHeight.current = scroller.scrollHeight;
            sentinelSeen.current = true;
            paging.current = true;
            setMountedCount((count) => Math.min(rows.length, count + CONVERSATION_ARCHIVE_RENDER_PAGE));
        }, { root });
        observer.observe(node);
        return () => observer.disconnect();
    }, [open, hasMoreRows, rows.length, mountedCount]);

    useEffect(() => {
        const id = revealId.trim();
        if (!open || !id || loading) return;
        const index = rows.findIndex((message) => message.id === id);
        if (index < 0) {
            setRevealId("");
            return;
        }
        if (mountedCount <= index) {
            setMountedCount(index + 1);
            return;
        }
        const scroller = scrollerRef.current;
        const node = scroller?.querySelector(`[data-locator-turn="${locatorCssEscape(id)}"]`);
        if (!(node instanceof HTMLElement) || !scroller) return;
        // Rects are visual. scrollTop is CSS. The dialog sits inside .app-scale-layer.
        const visualGap = node.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
        scroller.scrollTop = userTurnScrollTop(visualGap * cssPerVisualPx(scroller), 0, scroller.scrollTop);
        setRevealId("");
    }, [loading, mountedCount, open, revealId, rows]);

    // Stabilize each bucket's user rows independently so streaming flushes on
    // `visible` (~40 rows) never rescan up to 800 archived `rows`.
    const archiveLocatorUsersRef = useRef<ChatMessage[]>([]);
    const earlierLocatorUsersRef = useRef<ChatMessage[]>([]);
    const visibleLocatorUsersRef = useRef<ChatMessage[]>([]);
    const archiveLocatorUsers = useMemo(() => {
        const next = retainLocatorUserMessages(archiveLocatorUsersRef.current, [rows]);
        archiveLocatorUsersRef.current = next as ChatMessage[];
        return archiveLocatorUsersRef.current;
    }, [rows]);
    const earlierLocatorUsers = useMemo(() => {
        const next = retainLocatorUserMessages(earlierLocatorUsersRef.current, [earlier]);
        earlierLocatorUsersRef.current = next as ChatMessage[];
        return earlierLocatorUsersRef.current;
    }, [earlier]);
    const visibleLocatorUsers = useMemo(() => {
        const next = retainLocatorUserMessages(visibleLocatorUsersRef.current, [visible]);
        visibleLocatorUsersRef.current = next as ChatMessage[];
        return visibleLocatorUsersRef.current;
    }, [visible]);
    const locatorMessages = useMemo(() => {
        const next = retainLocatorUserMessages(locatorUsersRef.current, [archiveLocatorUsers, earlierLocatorUsers, visibleLocatorUsers]);
        locatorUsersRef.current = next as ChatMessage[];
        return locatorUsersRef.current;
    }, [archiveLocatorUsers, earlierLocatorUsers, visibleLocatorUsers]);
    /** Ordered [archive rows, in-memory earlier, live tail] — built lazily on
     *  hover instead of copying up to 840 references on every streaming flush. */
    const locatorSourcePartsRef = useRef({ rows, earlier, visible });
    locatorSourcePartsRef.current = { rows, earlier, visible };
    const locatorSourceJoinedRef = useRef<{
        rows: ChatMessage[];
        earlier: ChatMessage[];
        visible: ChatMessage[];
        joined: ChatMessage[];
    } | null>(null);
    const getLocatorSourceMessages = useCallback((): ChatMessage[] => {
        const { rows: curRows, earlier: curEarlier, visible: curVisible } = locatorSourcePartsRef.current;
        const cached = locatorSourceJoinedRef.current;
        if (cached && cached.rows === curRows && cached.earlier === curEarlier && cached.visible === curVisible) {
            return cached.joined;
        }
        const joined = [...curRows, ...curEarlier, ...curVisible];
        locatorSourceJoinedRef.current = { rows: curRows, earlier: curEarlier, visible: curVisible, joined };
        return joined;
    }, []);

    const banner = earlierCount > 0 ? (
        <button
            type="button"
            data-testid="conversation-archive-banner"
            onClick={openArchive}
            style={{
                display: "block",
                margin: "0 auto 12px",
                padding: "4px 12px",
                borderRadius: "999px",
                border: `1px solid ${t.titleBarBorder}`,
                background: t.fieldBg,
                color: t.textMuted,
                fontSize: "12px",
                lineHeight: 1.4,
                cursor: "pointer",
            }}
        >
            {localizeText(lang, `View ${earlierCount} earlier messages`, `查看更早的 ${earlierCount} 条对话`, `查看更早的 ${earlierCount} 條對話`)}
        </button>
    ) : null;

    const dialog = open ? (
        <div
            ref={dialogRef}
            role="dialog"
            aria-modal="true"
            tabIndex={-1}
            data-testid="conversation-archive-dialog"
            data-scroll-intent-boundary=""
            aria-label={localizeText(lang, "Earlier messages", "更早的对话", "更早的對話")}
            style={{
                position: "fixed",
                inset: "48px 24px",
                zIndex: 40,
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
            }}
        >
            <div style={{ display: "flex", alignItems: "center", gap: "8px", padding: "10px 14px", borderBottom: `1px solid ${t.titleBarBorder}` }}>
                <span style={{ flex: 1, fontSize: "13px", fontWeight: 600 }}>
                    {localizeText(lang, "Earlier messages", "更早的对话", "更早的對話")}
                </span>
                <button
                    type="button"
                    data-testid="conversation-archive-close"
                    onClick={() => setOpen(false)}
                    style={{ background: "none", border: "none", color: t.textMuted, cursor: "pointer", fontSize: "12px" }}
                >
                    {localizeText(lang, "Close", "关闭", "關閉")}
                </button>
            </div>
            <div ref={scrollerRef} data-testid="conversation-archive-scroller" style={{ flex: 1, minHeight: 0, minWidth: 0, overflowY: "auto", overscrollBehavior: "contain", padding: "12px 14px" }}>
                {loading && rows.length > 0 ? (
                    <div style={{ color: t.textMuted, fontSize: "12px", marginBottom: "8px" }}>{localizeText(lang, "Loading...", "加载中...", "載入中...")}</div>
                ) : null}
                {rows.length === 0 ? (
                    <div style={{ color: t.textMuted, fontSize: "12px" }}>{loading
                        ? localizeText(lang, "Loading...", "加载中...", "載入中...")
                        : localizeText(lang, "No earlier messages", "没有更早的对话", "沒有更早的對話")}</div>
                ) : (
                    <>
                        {shownRows.map((message) => (
                            <ArchiveMessageRow key={message.id} message={message} lang={lang} theme={t} />
                        ))}
                        {hasMoreRows ? (
                            <>
                                <div ref={sentinelRef} data-testid="conversation-archive-more-sentinel" style={{ height: 1 }} />
                                <button
                                    type="button"
                                    data-testid="conversation-archive-more"
                                    onClick={showMore}
                                    style={{
                                        display: "block",
                                        margin: "4px auto 8px",
                                        padding: "4px 12px",
                                        borderRadius: "999px",
                                        border: `1px solid ${t.titleBarBorder}`,
                                        background: t.fieldBg,
                                        color: t.textMuted,
                                        fontSize: "12px",
                                        cursor: "pointer",
                                    }}
                                >
                                    {localizeText(lang, "Show more", "显示更多", "顯示更多")}
                                </button>
                            </>
                        ) : null}
                    </>
                )}
            </div>
        </div>
    ) : null;

    return { visibleMessages: visible, locatorMessages, getLocatorSourceMessages, earlierCount, ensureArchiveRows, revealArchiveMessage, banner, dialog };
}
