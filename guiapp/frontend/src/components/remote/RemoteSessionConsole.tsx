import { useState, useRef, useCallback, useEffect, useMemo, type Dispatch, type SetStateAction, type ReactNode } from "react";
import { Z } from "../ui/zIndex";
import type { RemoteSessionView } from "./types";
import { SendRemoteSessionInput, SendRemoteSessionRawInput, SendRemoteSessionImage, CaptureRemoteScreenshot, CaptureRemoteWindowScreenshot, GetRemoteSession, InterruptRemoteSession, SetFullscreen } from "../../../wailsjs/go/main/App";
import { IconBolt, IconCheck, IconChevronRight, IconCross, IconFolder, IconKeyboard, IconMonitor, StatusGlyph } from "../ai/WorkbenchIcons";
import {
    CameraIcon,
    ClearScreenIcon,
    CompressIcon,
    ExpandIcon,
    ImageIcon,
    PowerIcon,
    PromptIcon,
    RawInputIcon,
    SendIcon,
    StopIcon,
} from "./consoleIcons";
import "./RemoteSessionConsole.css";
import {
    leadingIndentColumns,
    leadingIndentText,
    orderedListIndentPadding,
    orderedListMarkerLayoutStyle,
    parseOrderedListLine,
} from "../ai/orderedListMarkdown";
import {
    isPathLine,
    isUserPromptLine,
    legacyMarkVisual,
    parseLegacyStreamMark,
    SPECIAL_LINE_PREFIX,
    stripUserPromptPrefix,
    type StreamStatusKind,
} from "./remoteStreamMarks";
import { useDialog } from "../CustomDialog";

import { localizeText } from "../../i18n";

const getCurrentLang = () => document.documentElement.lang || navigator.language || "en";

type Props = {
    session: RemoteSessionView;
    remoteInputDrafts: Record<string, string>;
    setRemoteInputDrafts: Dispatch<SetStateAction<Record<string, string>>>;
    killRemoteSession: (sessionID: string) => Promise<void>;
    refreshSessionsOnly: () => Promise<void>;
    onClose: () => void;
    readOnly?: boolean;
};

const TERMINAL_STATUSES = new Set([
    "stopped", "finished", "failed", "killed", "exited",
    "closed", "done", "completed", "terminated", "error",
]);

/* ── Inline styles that CSS cannot express ──
   All chrome/layout styling lives in RemoteSessionConsole.css with --theme-*
   tokens so the console follows the app light/dark scheme. Inline here: the
   overlay stacking contract (Z ladder) and the Wails drag-region attributes. */

const overlayStyle: React.CSSProperties = {
    position: "fixed",
    inset: 0,
    zIndex: Z.stickyToast,
};

const titleBarDragProps = {
    // @ts-ignore — Wails custom CSS property for native window dragging
    "--wails-draggable": "drag",
} as React.CSSProperties;

const actionsNoDragProps = {
    // @ts-ignore — Wails custom CSS property; keeps the icon buttons clickable
    "--wails-draggable": "no-drag",
} as React.CSSProperties;

/** Duration (ms) before the send-status feedback auto-clears. */
const SEND_INFO_TIMEOUT = 3000;

const SUPPORTED_IMAGE_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"];
const MAX_IMAGE_SIZE = 5 * 1024 * 1024; // 5MB

// ── ANSI stripping (module-level for reuse) ──
const _ansiRe = /\x1b(?:\[[0-9;?]*[a-zA-Z~^$]|\].*?(?:\x07|\x1b\\)|[()#][A-Z0-9]?|[a-zA-Z])/g;
const _controlRe = /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g;
// Clean up U+FFFD replacement characters (and trailing ?) left by
// invalid UTF-8 from ConPTY on Windows (e.g. emoji bytes truncated
// by GBK code page).
const _replacementRe = /\uFFFD\??/g;
function stripAnsi(s: string): string { return s.replace(_ansiRe, "").replace(_controlRe, "").replace(_replacementRe, ""); }

function streamStatusRow(
    key: string | number,
    icon: ReactNode,
    body: ReactNode,
    style: React.CSSProperties,
): React.ReactNode {
    return (
        <div
            key={key}
            style={{
                display: "flex",
                alignItems: "flex-start",
                gap: 6,
                minHeight: "1.4em",
                ...style,
            }}
        >
            <span style={{ display: "inline-flex", marginTop: 2, flexShrink: 0 }} aria-hidden="true">{icon}</span>
            <span style={{ minWidth: 0 }}>{body}</span>
        </div>
    );
}

type StreamRowStyleKey = StreamStatusKind | "bolt" | "path";
const STREAM_STATUS_ROW_STYLE: Record<StreamRowStyleKey, React.CSSProperties> = {
    tool: { color: "var(--theme-primary, #2f5f98)", fontWeight: 700, marginTop: "0.3em" },
    pending: { color: "var(--theme-text-muted, #94a3b8)" },
    bolt: { color: "var(--theme-success, #11813a)", fontWeight: 700, marginTop: "0.4em" },
    ok: { color: "var(--theme-success, #11813a)" },
    warn: { color: "var(--theme-warning, #aa5d05)" },
    error: { color: "var(--theme-danger, #e07a72)" },
    path: { color: "var(--theme-primary, #2f5f98)" },
};

// ── Localized status labels for the title-bar pill (raw statuses are English
// words from the backend; the pill is user-facing chrome, so translate the
// known ones and pass unknowns through unchanged) ──
const STATUS_LABELS: Record<string, [string, string, string]> = {
    running: ["Running", "运行中", "執行中"],
    busy: ["Busy", "执行中", "執行中"],
    waiting_input: ["Waiting for input", "等待输入", "等待輸入"],
    stopped: ["Stopped", "已停止", "已停止"],
    finished: ["Finished", "已完成", "已完成"],
    done: ["Done", "已完成", "已完成"],
    completed: ["Completed", "已完成", "已完成"],
    failed: ["Failed", "失败", "失敗"],
    error: ["Error", "错误", "錯誤"],
    killed: ["Killed", "已终止", "已終止"],
    terminated: ["Terminated", "已终止", "已終止"],
    exited: ["Exited", "已退出", "已退出"],
    closed: ["Closed", "已关闭", "已關閉"],
};

function statusLabel(status: string, lang: string): string {
    const labels = STATUS_LABELS[status];
    return labels ? localizeText(lang, labels[0], labels[1], labels[2]) : status;
}

function renderLegacyStreamLine(key: string | number, mark: string, body: string): React.ReactNode | null {
    const visual = legacyMarkVisual(mark);
    if (!visual) return null;
    const content = renderInlineMarkdown(body);
    if (visual.kind === "bolt") {
        return streamStatusRow(
            key,
            <IconBolt size={13} color="var(--theme-success, #11813a)" />,
            content,
            STREAM_STATUS_ROW_STYLE.bolt,
        );
    }
    const rowStyle = STREAM_STATUS_ROW_STYLE[visual.status];
    // Prefer row-aligned colors on the dark console so glyphs match line tint.
    const glyphColor = typeof rowStyle.color === "string" ? rowStyle.color : undefined;
    return streamStatusRow(
        key,
        <StatusGlyph kind={visual.status} size={13} color={glyphColor} />,
        content,
        rowStyle,
    );
}

// ── Lightweight inline markdown → React elements ──
// Handles: **bold**, *italic*, `code`, [link](url)
// Also detects line-level patterns: ### heading, - list, > blockquote, ``` code block
// Legacy emoji stream prefixes are stripped and replaced with SVG icons.
function renderMarkdownLine(text: string, key: string | number): React.ReactNode {
    const trimmed = text.trimStart();

    // Heading: ### text
    const headingMatch = trimmed.match(/^(#{1,4})\s+(.+)$/);
    if (headingMatch) {
        const level = headingMatch[1].length;
        const sizes: Record<number, string> = { 1: "1.2em", 2: "1.1em", 3: "1.0em", 4: "0.95em" };
        return (
            <div key={key} style={{ fontSize: sizes[level] || "1em", fontWeight: 700, color: "var(--theme-primary, #2f5f98)", margin: "0.4em 0 0.2em" }}>
                {renderInlineMarkdown(headingMatch[2])}
            </div>
        );
    }

    // Blockquote: > text
    if (/^>\s/.test(trimmed)) {
        return (
            <div key={key} style={{ borderLeft: "1px solid var(--theme-border, #475569)", paddingLeft: "8px", color: "var(--theme-text-muted, #94a3b8)", fontStyle: "italic", minHeight: "1.4em" }}>
                {renderInlineMarkdown(trimmed.slice(2))}
            </div>
        );
    }

    const legacy = parseLegacyStreamMark(trimmed);
    if (legacy) {
        const node = renderLegacyStreamLine(key, legacy.mark, legacy.body);
        if (node) return node;
    }

    // Path line: C:\... or ~/... or /usr/...
    if (isPathLine(trimmed)) {
        return streamStatusRow(
            key,
            <IconFolder size={13} color="var(--theme-primary, #2f5f98)" />,
            trimmed,
            STREAM_STATUS_ROW_STYLE.path,
        );
    }

    // List item: - text or * text
    if (/^[-*]\s/.test(trimmed)) {
        const indentPad = orderedListIndentPadding(leadingIndentColumns(text));
        return (
            <div key={key} style={{
                paddingLeft: indentPad ? `calc(1em + ${indentPad})` : "1em",
                textIndent: "-0.7em",
                minHeight: "1.4em",
            }}>
                <span style={{ color: "var(--theme-text-muted, #94a3b8)" }}>-</span>{" "}
                {renderInlineMarkdown(trimmed.slice(2))}
            </div>
        );
    }

    // Numbered list: keep multi-digit markers on one line; preserve "." vs ")" + indent
    const ordered = parseOrderedListLine(text);
    if (ordered) {
        const indentPad = orderedListIndentPadding(ordered.indentCols);
        return (
            <div key={key} style={{ display: "flex", minHeight: "1.4em", minWidth: 0, paddingLeft: indentPad }}>
                <span style={{ color: "var(--theme-text-muted, #94a3b8)", ...orderedListMarkerLayoutStyle }}>{ordered.marker}</span>
                <span style={{ flex: 1, overflowWrap: "break-word", minWidth: 0 }}>{renderInlineMarkdown(ordered.body)}</span>
            </div>
        );
    }

    // Regular line with inline markdown
    return (
        <div key={key} style={{ minHeight: "1.4em" }}>
            {renderInlineMarkdown(text) || "\u00A0"}
        </div>
    );
}

// Parse inline markdown: **bold**, *italic*, `code`, [text](url)
function renderInlineMarkdown(text: string): React.ReactNode[] {
    if (!text) return ["\u00A0"];
    const parts: React.ReactNode[] = [];
    // Regex: code, bold, italic, link — order matters
    const re = /(`[^`]+`)|(\*\*[^*]+\*\*)|(\*[^\s*][^*]*?\*)|(\[[^\]]+\]\([^)]+\))/g;
    let lastIndex = 0;
    let match: RegExpExecArray | null;
    let idx = 0;
    while ((match = re.exec(text)) !== null) {
        if (match.index > lastIndex) {
            parts.push(text.slice(lastIndex, match.index));
        }
        const m = match[0];
        if (match[1]) {
            // `code`
            parts.push(<code key={idx++} style={{ background: "var(--theme-control-well, #1f2937)", color: "var(--theme-primary-strong, #9fb7d6)", padding: "1px 4px", borderRadius: "3px", fontSize: "0.92em" }}>{m.slice(1, -1)}</code>);
        } else if (match[2]) {
            // **bold**
            parts.push(<strong key={idx++} style={{ color: "var(--theme-text-primary, #e5edf6)", fontWeight: 700 }}>{m.slice(2, -2)}</strong>);
        } else if (match[3]) {
            // *italic*
            parts.push(<em key={idx++} style={{ color: "var(--theme-text-secondary, #c7d2df)" }}>{m.slice(1, -1)}</em>);
        } else if (match[4]) {
            // [text](url)
            const lm = m.match(/^\[([^\]]+)\]\(([^)]+)\)$/);
            if (lm) {
                const href = lm[2];
                // Only allow http/https links to prevent javascript: XSS
                if (/^https?:\/\//i.test(href)) {
                    parts.push(<a key={idx++} href={href} target="_blank" rel="noopener noreferrer" style={{ color: "var(--theme-primary, #2f5f98)", textDecoration: "underline" }}>{lm[1]}</a>);
                } else {
                    parts.push(<span key={idx++} style={{ color: "var(--theme-primary, #2f5f98)" }}>{lm[1]}</span>);
                }
            } else {
                parts.push(m);
            }
        }
        lastIndex = match.index + m.length;
    }
    if (lastIndex < text.length) {
        parts.push(text.slice(lastIndex));
    }
    return parts.length > 0 ? parts : ["\u00A0"];
}

// ── Static Q&A styles ──
const userDividerStyle: React.CSSProperties = {
    borderTop: "1px solid var(--theme-border-subtle, #263447)",
    margin: "8px 0 4px 0",
};
const promptStyleQA: React.CSSProperties = {
    color: "var(--theme-success, #11813a)", fontWeight: 600, padding: "3px 0",
    overflowWrap: "break-word",
};
const responseBlockStyle: React.CSSProperties = {
    padding: "4px 0 4px 8px",
    borderLeft: "1px solid var(--theme-border-subtle, #263447)",
    margin: "2px 0",
    color: "var(--theme-text-primary, #d4d4d4)",
};

export function RemoteSessionConsole(props: Props) {
    const {
        session: sessionProp,
        remoteInputDrafts,
        setRemoteInputDrafts,
        killRemoteSession,
        refreshSessionsOnly,
        onClose,
        readOnly = false,
    } = props;
    const { showPrompt } = useDialog();
    const [sessionDetail, setSessionDetail] = useState<RemoteSessionView | null>(null);
    const shouldLoadDetail = sessionProp.raw_output_lines === undefined;

    useEffect(() => {
        setSessionDetail(null);
    }, [sessionProp.id]);

    useEffect(() => {
        if (!shouldLoadDetail) return;
        let cancelled = false;
        GetRemoteSession(sessionProp.id).then((detail) => {
            if (!cancelled && detail?.id === sessionProp.id) setSessionDetail(detail);
        }).catch((err) => {
            console.error("Failed to load remote session output:", err);
        });
        return () => { cancelled = true; };
    }, [sessionProp.id, sessionProp.preview?.output_seq, sessionProp.preview?.updated_at, sessionProp.updated_at, shouldLoadDetail]);

    const session = sessionDetail?.id === sessionProp.id
        ? {
            ...sessionDetail,
            ...sessionProp,
            events: sessionDetail.events,
            raw_output_lines: sessionDetail.raw_output_lines,
            output_images: sessionDetail.output_images,
        }
        : sessionProp;

    const currentLang = getCurrentLang();
    const [sending, setSending] = useState(false);
    const [sendFeedback, setSendFeedback] = useState<{ ok: boolean; text: string } | null>(null);
    const [imageUploading, setImageUploading] = useState(false);
    const [isFullscreen, setIsFullscreen] = useState(false);
    const inputRef = useRef<HTMLInputElement | null>(null);
    const fileInputRef = useRef<HTMLInputElement | null>(null);
    const outputEndRef = useRef<HTMLDivElement | null>(null);
    const outputContainerRef = useRef<HTMLDivElement | null>(null);
    const didInitialScroll = useRef(false);
    const [composing, setComposing] = useState(false);
    const inputValueRef = useRef("");
    const prevRawCountRef = useRef(0);
    const prevLastLineRef = useRef("");
    const sendInfoTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const [clearOffset, setClearOffset] = useState(0);

    // Local line cache: accumulate lines so content never disappears even if
    // the backend returns fewer lines on a subsequent refresh (e.g. due to
    // screen-refresh detection in PTY mode replacing the buffer).
    const lineCacheRef = useRef<string[]>([]);
    const rawLinesCacheRef = useRef<{ source: string[]; clearOffset: number; lines: string[] } | null>(null);
    const sessionIdRef = useRef(session.id);

    const status = (session.summary?.status || session.status || "unknown").toLowerCase();
    const sessionClosed = TERMINAL_STATUSES.has(status);
    const disabled = sessionClosed || sending;
    const isSDK = session.execution_mode === "sdk";
    const isStructured = isSDK || session.execution_mode === "codex";
    const pendingQuestion = session.summary?.pending_question;

    // Merge incoming lines with the local cache — content grows up to a bounded
    // scrollback window so long PTY sessions cannot leak memory or stall DOM diffing.
    // Track absolute line count + windowStart separately so Clear and inline-image
    // offsets stay exact even after incomingLines exceeds MAX_CONSOLE_SCROLLBACK.
    const MAX_CONSOLE_SCROLLBACK = 3000;
    const totalIncomingLenRef = useRef(0);
    const windowStartRef = useRef(0);
    const incomingLines = session.raw_output_lines || session.preview?.preview_lines || [];
    const incomingWindowStart = incomingLines.length > MAX_CONSOLE_SCROLLBACK
        ? incomingLines.length - MAX_CONSOLE_SCROLLBACK
        : 0;
    const boundedIncoming = incomingWindowStart > 0
        ? incomingLines.slice(incomingWindowStart)
        : incomingLines;
    if (sessionIdRef.current !== session.id) {
        // Different session — reset
        sessionIdRef.current = session.id;
        lineCacheRef.current = boundedIncoming.slice();
        totalIncomingLenRef.current = incomingLines.length;
        windowStartRef.current = incomingWindowStart;
    } else if (incomingLines.length > totalIncomingLenRef.current) {
        // Backend has more lines — take the bounded tail snapshot
        lineCacheRef.current = boundedIncoming.slice();
        totalIncomingLenRef.current = incomingLines.length;
        windowStartRef.current = incomingWindowStart;
    } else if (
        incomingLines.length === totalIncomingLenRef.current &&
        boundedIncoming.length > 0 &&
        lineCacheRef.current.length > 0 &&
        boundedIncoming[boundedIncoming.length - 1] !== lineCacheRef.current[lineCacheRef.current.length - 1]
    ) {
        // Same count — replace the snapshot when the streaming last line changed.
        lineCacheRef.current = lineCacheRef.current.slice();
        lineCacheRef.current[lineCacheRef.current.length - 1] =
            boundedIncoming[boundedIncoming.length - 1];
    }
    // When incomingLines.length < totalIncomingLenRef.current, keep the cache as-is.
    // This is the key fix: prevents content from disappearing.

    const effectiveVisibleStart = Math.max(clearOffset, windowStartRef.current);
    const sliceOffset = Math.max(0, effectiveVisibleStart - windowStartRef.current);
    const cachedRawLines = rawLinesCacheRef.current;
    const rawLines = cachedRawLines?.source === lineCacheRef.current && cachedRawLines.clearOffset === sliceOffset
        ? cachedRawLines.lines
        : sliceOffset === 0 ? lineCacheRef.current : lineCacheRef.current.slice(sliceOffset);
    if (rawLines !== cachedRawLines?.lines) {
        rawLinesCacheRef.current = { source: lineCacheRef.current, clearOffset: sliceOffset, lines: rawLines };
    }

    // Helper: set status feedback with auto-clear (structured — no OK/ERR text markers)
    const showSendInfo = useCallback((ok: boolean, text: string) => {
        setSendFeedback({ ok, text });
        if (sendInfoTimerRef.current) clearTimeout(sendInfoTimerRef.current);
        sendInfoTimerRef.current = setTimeout(() => setSendFeedback(null), SEND_INFO_TIMEOUT);
    }, []);

    // Cleanup send-info timer on unmount
    useEffect(() => {
        return () => {
            if (sendInfoTimerRef.current) clearTimeout(sendInfoTimerRef.current);
        };
    }, []);

    // Auto-scroll to bottom when new output arrives, but only if the user
    // hasn't scrolled up to read history.
    useEffect(() => {
        const lastLine = rawLines.length > 0 ? rawLines[rawLines.length - 1] : "";
        if (rawLines.length !== prevRawCountRef.current || lastLine !== prevLastLineRef.current) {
            prevRawCountRef.current = rawLines.length;
            prevLastLineRef.current = lastLine;
            const container = outputContainerRef.current;
            // Auto-scroll when user is near the bottom (within ~2 lines)
            const threshold = 80;
            if (!container) {
                outputEndRef.current?.scrollIntoView({ behavior: "auto" });
            } else if (container.scrollHeight - container.scrollTop - container.clientHeight < threshold) {
                container.scrollTop = container.scrollHeight;
            }
        }
    }, [rawLines]);

    // Scroll to bottom on initial mount so the user sees the latest output.
    // Use multiple delayed attempts to handle cases where content loads
    // asynchronously or the DOM hasn't fully laid out yet.
    useEffect(() => {
        if (!didInitialScroll.current) {
            didInitialScroll.current = true;
            const scrollToEnd = () => {
                const container = outputContainerRef.current;
                if (container) {
                    container.scrollTop = container.scrollHeight;
                }
                outputEndRef.current?.scrollIntoView();
            };
            // Immediate attempt
            requestAnimationFrame(() => {
                setTimeout(scrollToEnd, 0);
            });
            // Delayed attempts for async content
            const t1 = setTimeout(scrollToEnd, 100);
            const t2 = setTimeout(scrollToEnd, 300);
            return () => { clearTimeout(t1); clearTimeout(t2); };
        }
    }, []); // eslint-disable-line react-hooks/exhaustive-deps

    // Focus input on open (with cleanup)
    useEffect(() => {
        const timer = setTimeout(() => inputRef.current?.focus(), 100);
        return () => clearTimeout(timer);
    }, []);

    const handleSend = useCallback(async () => {
        const text = inputValueRef.current.trim();
        if (!text || sending) return;
        setSending(true);
        setSendFeedback(null);
        try {
            await SendRemoteSessionInput(session.id, text + "\n");
            showSendInfo(true, `"${text}"`);
            inputValueRef.current = "";
            setRemoteInputDrafts((prev) => ({ ...prev, [session.id]: "" }));
            setTimeout(() => refreshSessionsOnly(), 200);
            setTimeout(() => refreshSessionsOnly(), 800);
            setTimeout(() => refreshSessionsOnly(), 2000);
            setTimeout(() => refreshSessionsOnly(), 5000);
        } catch (e) {
            showSendInfo(false, String(e));
        }
        setSending(false);
    }, [session.id, sending, setRemoteInputDrafts, refreshSessionsOnly, showSendInfo]);

    const handleSendRaw = useCallback(async () => {
        const text = inputValueRef.current;
        if (!text || sending) return;
        // For structured sessions (SDK, Codex), fall back to normal send
        // to avoid sending each character as a separate prompt.
        if (isStructured) {
            handleSend();
            return;
        }
        setSending(true);
        try {
            for (let i = 0; i < text.length; i++) {
                await SendRemoteSessionRawInput(session.id, text[i]);
                if (i < text.length - 1) await new Promise((r) => setTimeout(r, 30));
            }
            await SendRemoteSessionRawInput(session.id, "\r");
            showSendInfo(true, `raw: "${text}"`);
            inputValueRef.current = "";
            setRemoteInputDrafts((prev) => ({ ...prev, [session.id]: "" }));
            setTimeout(() => refreshSessionsOnly(), 200);
            setTimeout(() => refreshSessionsOnly(), 800);
            setTimeout(() => refreshSessionsOnly(), 2000);
        } catch (e) {
            showSendInfo(false, `raw: ${String(e)}`);
        }
        setSending(false);
    }, [session.id, sending, isStructured, handleSend, setRemoteInputDrafts, refreshSessionsOnly, showSendInfo]);

    const handleInputChange = (value: string) => {
        inputValueRef.current = value;
        setRemoteInputDrafts((prev) => ({ ...prev, [session.id]: value }));
    };

    const handleQuestionOption = useCallback((value: string) => {
        inputValueRef.current = value;
        setRemoteInputDrafts((prev) => ({ ...prev, [session.id]: value }));
    }, [session.id, setRemoteInputDrafts]);

    const handleCtrlC = useCallback(async () => {
        try {
            if (isStructured) {
                await InterruptRemoteSession(session.id);
                showSendInfo(true, "Interrupt");
            } else {
                await SendRemoteSessionRawInput(session.id, "\x03");
                showSendInfo(true, "Ctrl+C");
            }
            setTimeout(() => refreshSessionsOnly(), 300);
        } catch (e) {
            showSendInfo(false, `Ctrl+C: ${String(e)}`);
        }
    }, [session.id, isStructured, refreshSessionsOnly, showSendInfo]);

    const handleEsc = useCallback(async () => {
        try {
            await SendRemoteSessionRawInput(session.id, "\x1b");
            showSendInfo(true, "Esc");
            setTimeout(() => refreshSessionsOnly(), 300);
        } catch (e) {
            showSendInfo(false, `Esc: ${String(e)}`);
        }
    }, [session.id, refreshSessionsOnly, showSendInfo]);

    const handleKill = useCallback(async () => {
        try { await killRemoteSession(session.id); onClose(); } catch { /* already stopped */ }
    }, [session.id, killRemoteSession, onClose]);

    const handleToggleFullscreen = useCallback(() => {
        const next = !isFullscreen;
        setIsFullscreen(next);
        SetFullscreen(next).catch(() => {});
    }, [isFullscreen]);

    // When fullscreen, the close button should first restore the window,
    // then the user can close the terminal overlay normally.
    const handleCloseOrRestore = useCallback(() => {
        if (isFullscreen) {
            setIsFullscreen(false);
            SetFullscreen(false).catch(() => {});
        } else {
            onClose();
        }
    }, [isFullscreen, onClose]);

    // Close on Escape key — respects fullscreen state (restore first, then close).
    // IME composition cancel also fires a keydown with key "Escape"; closing the
    // console then would kill the turn view mid-sentence, so composing events
    // (keyCode 229 legacy path included) are ignored.
    useEffect(() => {
        const handler = (e: KeyboardEvent) => {
            if (e.isComposing || e.keyCode === 229) return;
            if (e.key === "Escape") handleCloseOrRestore();
        };
        window.addEventListener("keydown", handler);
        return () => window.removeEventListener("keydown", handler);
    }, [handleCloseOrRestore]);

    const handleClear = useCallback(() => {
        setClearOffset(totalIncomingLenRef.current);
    }, []);

    const handleImageFile = useCallback(async (file: File) => {
        if (!SUPPORTED_IMAGE_TYPES.includes(file.type)) {
            showSendInfo(false, localizeText(currentLang, "Unsupported image format. Only PNG/JPEG/GIF/WebP are allowed", "不支持的图片格式，仅支持 PNG/JPEG/GIF/WebP", "不支援的圖片格式，僅支援 PNG/JPEG/GIF/WebP"));
            return;
        }
        if (file.size > MAX_IMAGE_SIZE) {
            showSendInfo(false, localizeText(currentLang, "Image exceeds the 5MB limit", "图片超过 5MB 限制", "圖片超過 5MB 限制"));
            return;
        }
        setImageUploading(true);
        try {
            const base64 = await new Promise<string>((resolve, reject) => {
                const reader = new FileReader();
                reader.onload = () => {
                    const result = reader.result as string;
                    // Strip data URL prefix: "data:image/png;base64,..."
                    const idx = result.indexOf(",");
                    resolve(idx >= 0 ? result.slice(idx + 1) : result);
                };
                reader.onerror = () => reject(new Error(localizeText(currentLang, "Failed to read file", "读取文件失败", "讀取檔案失敗")));
                reader.readAsDataURL(file);
            });
            await SendRemoteSessionImage(session.id, file.type, base64);
            showSendInfo(true, `${localizeText(currentLang, "Image sent", "图片已发送", "圖片已發送")} (${(file.size / 1024).toFixed(0)}KB)`);
            setTimeout(() => refreshSessionsOnly(), 200);
            setTimeout(() => refreshSessionsOnly(), 800);
            setTimeout(() => refreshSessionsOnly(), 2000);
        } catch (e) {
            showSendInfo(false, `${localizeText(currentLang, "Failed to send image", "图片发送失败", "圖片發送失敗")}: ${String(e)}`);
        }
        setImageUploading(false);
    }, [session.id, refreshSessionsOnly, showSendInfo]);

    const handleFileInputChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
        const file = e.target.files?.[0];
        if (file) handleImageFile(file);
        // Reset so the same file can be selected again
        e.target.value = "";
    }, [handleImageFile]);

    const handlePaste = useCallback((e: ClipboardEvent) => {
        if (!isSDK || sessionClosed) return;
        const items = e.clipboardData?.items;
        if (!items) return;
        for (let i = 0; i < items.length; i++) {
            if (items[i].type.startsWith("image/")) {
                e.preventDefault();
                const file = items[i].getAsFile();
                if (file) handleImageFile(file);
                return;
            }
        }
    }, [isSDK, sessionClosed, handleImageFile]);

    // Listen for paste events on the overlay
    useEffect(() => {
        const handler = (e: Event) => handlePaste(e as ClipboardEvent);
        window.addEventListener("paste", handler);
        return () => window.removeEventListener("paste", handler);
    }, [handlePaste]);

    const handleScreenshot = useCallback(async () => {
        const title = await showPrompt(
            localizeText(currentLang, "Enter a window title (leave blank for fullscreen):", "输入窗口标题（留空截全屏）：", "輸入視窗標題（留空截全螢幕）："),
            localizeText(currentLang, "Capture screenshot", "截取屏幕截图", "擷取螢幕截圖"),
            { confirmText: localizeText(currentLang, "Capture", "截图", "截圖"), cancelText: localizeText(currentLang, "Cancel", "取消", "取消") },
        );
        if (title === null) return; // cancelled
        setImageUploading(true);
        try {
            if (title.trim()) {
                await CaptureRemoteWindowScreenshot(session.id, title.trim());
                showSendInfo(true, `${localizeText(currentLang, "Window screenshot sent", "窗口截图已发送", "視窗截圖已發送")}: ${title.trim()}`);
            } else {
                await CaptureRemoteScreenshot(session.id);
                showSendInfo(true, localizeText(currentLang, "Fullscreen screenshot sent", "全屏截图已发送", "全螢幕截圖已發送"));
            }
            setTimeout(() => refreshSessionsOnly(), 500);
        } catch (e) {
            showSendInfo(false, `${localizeText(currentLang, "Screenshot failed", "截图失败", "截圖失敗")}: ${String(e)}`);
        }
        setImageUploading(false);
    }, [session.id, refreshSessionsOnly, showSendInfo]);

    const statusColor = status === "running" || status === "busy" ? "var(--theme-success, #11813a)"
        : status === "waiting_input" ? "var(--theme-primary, #2f5f98)" : "var(--theme-text-muted, #a8b8c8)";
    const statusLive = status === "running" || status === "busy";

    // ── Build output elements ──
    const outputElements = useMemo((): React.ReactNode[] => {
        // Build a map: rawLineIndex → images to show after that line.
        // Images use after_line_idx relative to the full RawOutputLines;
        // adjust for clearOffset so they align with the visible rawLines.
        const imagesByLine = new Map<number, typeof session.output_images>();
        if (session.output_images) {
            for (const img of session.output_images) {
                const adjusted = img.after_line_idx - effectiveVisibleStart;
                if (adjusted < 0) continue; // image is before the visible area
                const list = imagesByLine.get(adjusted) || [];
                list.push(img);
                imagesByLine.set(adjusted, list);
            }
        }

        // Pre-process: merge lines that are SDK streaming fragments into the previous line.
        // 1. Lines starting with "/" that look like word fragments (e.g. "/ON/AC")
        // 2. Windows path continuations (e.g. "D:\" followed by "workprj\test")
        const merged: string[] = [];
        const mergedToRawIdx: number[] = []; // maps merged index → last raw line index consumed
        for (let i = 0; i < rawLines.length; i++) {
            const cleaned = stripAnsi(rawLines[i]);
            const prev = merged.length > 0 ? merged[merged.length - 1] : "";
            if (
                prev.length > 0 &&
                cleaned.length > 0 &&
                cleaned[0] === "/" &&
                cleaned.length <= 30 &&
                !/^\/[a-z][\w.\-]*\//.test(cleaned)
            ) {
                merged[merged.length - 1] += cleaned;
                mergedToRawIdx[merged.length - 1] = i;
            } else if (
                /[A-Z]:\\$/.test(prev) &&
                cleaned.length > 0 &&
                /^[\w.\-\\]/.test(cleaned)
            ) {
                merged[merged.length - 1] += cleaned;
                mergedToRawIdx[merged.length - 1] = i;
            } else {
                merged.push(cleaned);
                mergedToRawIdx.push(i);
            }
        }

        const elements: React.ReactNode[] = [];
        let responseLines: React.ReactNode[] = [];
        let inCodeBlock = false;
        let codeBlockLines: string[] = [];
        let codeBlockLang = "";
        let plainTextBuf: string[] = [];

        // Helper: render pending images for a given merged line index
        const renderImagesAfterMergedIdx = (mergedIdx: number) => {
            const rawIdx = mergedToRawIdx[mergedIdx];
            if (rawIdx === undefined) return;
            const imgs = imagesByLine.get(rawIdx);
            if (!imgs || imgs.length === 0) return;
            for (const img of imgs) {
                responseLines.push(
                    <div key={`img-${img.image_id}`} style={{ margin: "8px 0", textAlign: "left" }}>
                        <div className="rsc-image-caption">
                            {img.media_type}
                        </div>
                        <img
                            src={`data:${img.media_type};base64,${img.data}`}
                            alt="session output"
                            className="rsc-image-frame"
                        />
                    </div>
                );
            }
        };

        // Smart join: no space between CJK characters to avoid extra spaces in Chinese/Japanese text
        const smartJoinPlain = (arr: string[]): string => {
            if (arr.length === 0) return "";
            let out = arr[0];
            for (let j = 1; j < arr.length; j++) {
                const prev = out, cur = arr[j];
                if (prev.length === 0 || cur.length === 0) { out += cur; continue; }
                const lastCh = prev.charCodeAt(prev.length - 1);
                const firstCh = cur.charCodeAt(0);
                const lastCJK = (lastCh >= 0x2E80 && lastCh <= 0x9FFF) || (lastCh >= 0xF900 && lastCh <= 0xFAFF) || (lastCh >= 0xFF00 && lastCh <= 0xFFEF);
                const firstCJK = (firstCh >= 0x2E80 && firstCh <= 0x9FFF) || (firstCh >= 0xF900 && firstCh <= 0xFAFF) || (firstCh >= 0xFF00 && firstCh <= 0xFFEF);
                if (lastCJK || firstCJK) { out += cur; } else { out += " " + cur; }
            }
            return out;
        };

        const flushCodeBlock = () => {
            if (codeBlockLines.length > 0) {
                responseLines.push(
                    <pre key={`code-${responseLines.length}`} style={{
                        background: "var(--theme-control-well, #1a1a1a)",
                        border: "1px solid var(--theme-border-subtle, #263447)",
                        borderRadius: "var(--radius-sm)",
                        padding: "8px 10px",
                        margin: "4px 0",
                        fontSize: "0.9em",
                        overflowX: "auto",
                        color: "var(--theme-text-primary, #9fb7d6)",
                        lineHeight: 1.5,
                        wordBreak: "normal",
                    }}>
                        {codeBlockLang && <div style={{ color: "var(--theme-text-muted, #94a3b8)", fontSize: "0.85em", marginBottom: "4px" }}>{codeBlockLang}</div>}
                        <code>{codeBlockLines.join("\n")}</code>
                    </pre>
                );
            }
            codeBlockLines = [];
            codeBlockLang = "";
        };

        const flushResponse = () => {
            if (responseLines.length > 0) {
                elements.push(
                    <div key={`resp-${elements.length}`} style={responseBlockStyle}>
                        {responseLines}
                    </div>
                );
                responseLines = [];
            }
        };

        for (let i = 0; i < merged.length; i++) {
            const line = merged[i];
            const isUserInput = isUserPromptLine(line);

            if (isUserInput) {
                if (inCodeBlock) { flushCodeBlock(); inCodeBlock = false; }
                flushResponse();
                if (elements.length > 0) {
                    elements.push(<div key={`div-${i}`} style={userDividerStyle} />);
                }
                // Strip legacy prompt glyph; show SVG chevron instead.
                elements.push(
                    <div key={`line-${i}`} style={{ ...promptStyleQA, display: "flex", alignItems: "flex-start", gap: 4 }}>
                        <span style={{ display: "inline-flex", marginTop: 2, flexShrink: 0 }} aria-hidden="true">
                            <IconChevronRight size={12} color="currentColor" />
                        </span>
                        <span style={{ minWidth: 0 }}>{stripUserPromptPrefix(line)}</span>
                    </div>
                );
            } else {
                // Handle code fences
                if (/^```/.test(line.trimStart())) {
                    if (inCodeBlock) {
                        flushCodeBlock();
                        inCodeBlock = false;
                    } else {
                        inCodeBlock = true;
                        codeBlockLang = line.trimStart().slice(3).trim();
                    }
                    continue;
                }
                if (inCodeBlock) {
                    codeBlockLines.push(line);
                } else {
                    // Check if this is a "special" line (heading, list, blockquote, etc.)
                    const trimmed = line.trimStart();
                    const isSpecialLine = SPECIAL_LINE_PREFIX.test(trimmed);
                    if (isSpecialLine) {
                        // Flush any accumulated plain text first
                        if (plainTextBuf.length > 0) {
                            responseLines.push(
                                <div key={`plain-${i}`} style={{ minHeight: "1.4em" }}>
                                    {renderInlineMarkdown(smartJoinPlain(plainTextBuf))}
                                </div>
                            );
                            plainTextBuf = [];
                        }
                        // List items: buffer for continuation merging (SDK streaming
                        // may split "- Image analysis" into "- Image" + "analysis")
                        const listMatch = trimmed.match(/^[-*]\s(.*)$/);
                        // Parse from original `line` so nested indent is not dropped on merge.
                        const orderedParsed = !listMatch ? parseOrderedListLine(line) : null;
                        if (listMatch || orderedParsed) {
                            // Look ahead: merge subsequent plain-text continuation lines
                            let itemText = listMatch ? listMatch[1] : orderedParsed!.body;
                            while (i + 1 < merged.length) {
                                const nextLine = merged[i + 1];
                                const nextTrimmed = nextLine.trimStart();
                                if (nextTrimmed === "" || SPECIAL_LINE_PREFIX.test(nextTrimmed) || nextTrimmed.startsWith("```") || isUserPromptLine(nextLine)) break;
                                itemText += " " + nextTrimmed;
                                i++;
                            }
                            if (listMatch) {
                                const lead = leadingIndentText(line);
                                responseLines.push(renderMarkdownLine(`${lead}- ${itemText}`, `line-${i}`));
                            } else {
                                // Preserve indent + original "." / ")" (not rewritten to "10. item")
                                responseLines.push(renderMarkdownLine(
                                    `${orderedParsed!.indentText}${orderedParsed!.marker} ${itemText}`,
                                    `line-${i}`,
                                ));
                            }
                        } else {
                            responseLines.push(renderMarkdownLine(line, `line-${i}`));
                        }
                    } else if (trimmed === "") {
                        // Empty line — flush plain buffer as paragraph break
                        if (plainTextBuf.length > 0) {
                            responseLines.push(
                                <div key={`plain-${i}`} style={{ minHeight: "1.4em" }}>
                                    {renderInlineMarkdown(smartJoinPlain(plainTextBuf))}
                                </div>
                            );
                            plainTextBuf = [];
                        }
                        responseLines.push(<div key={`empty-${i}`} style={{ height: "0.5em" }} />);
                    } else {
                        // Regular text — accumulate for natural word-wrap
                        plainTextBuf.push(trimmed);
                    }
                }
            }
            // After processing each merged line, render any images anchored here
            renderImagesAfterMergedIdx(i);
        }
        // Flush remaining plain text
        if (plainTextBuf.length > 0) {
            responseLines.push(
                <div key="plain-final" style={{ minHeight: "1.4em" }}>
                    {renderInlineMarkdown(smartJoinPlain(plainTextBuf))}
                </div>
            );
            plainTextBuf = [];
        }
        if (inCodeBlock) { flushCodeBlock(); }
        flushResponse();

        return elements;
    }, [rawLines, session.output_images, clearOffset]);

    const rawOutputText = useMemo(() => {
        if (isStructured || rawLines.length === 0) return "";
        return rawLines.map(stripAnsi).join("\n");
    }, [isStructured, rawLines]);

    return (
        <div className="rsc-overlay" style={overlayStyle}>
            {/* ── Title bar ── */}
            <div className="rsc-titlebar" style={titleBarDragProps}>
                <span className="rsc-badge" aria-hidden="true">
                    <PromptIcon size={14} />
                </span>
                <span className="rsc-title">
                    {session.tool || "session"}{session.execution_mode && session.execution_mode !== "pty" ? ` (${session.execution_mode})` : ""}
                </span>
                <span className="rsc-status-pill" style={{ color: statusColor }}>
                    <span className={statusLive ? "rsc-status-dot rsc-status-dot--live" : "rsc-status-dot"} aria-hidden="true" />
                    {statusLabel(status, currentLang)}
                </span>

                <div className="rsc-actions" style={actionsNoDragProps}>
                    <button onClick={handleClear} className="rsc-iconbtn"
                        aria-label={localizeText(currentLang, "Clear screen", "清屏", "清屏")}
                        title={localizeText(currentLang, "Clear screen", "清屏", "清屏")}>
                        <ClearScreenIcon />
                    </button>
                    <button onClick={handleToggleFullscreen}
                        className={isFullscreen ? "rsc-iconbtn rsc-iconbtn--active" : "rsc-iconbtn"}
                        aria-label={localizeText(currentLang, "Toggle fullscreen", "切换全屏", "切換全螢幕")}
                        aria-pressed={isFullscreen}
                        title={localizeText(currentLang, "Toggle fullscreen", "切换全屏", "切換全螢幕")}>
                        {isFullscreen ? <CompressIcon /> : <ExpandIcon />}
                    </button>
                    {!readOnly && <span className="rsc-actions__divider" aria-hidden="true" />}
                    {!readOnly && !isStructured && (
                        <button onClick={handleEsc} disabled={sessionClosed} className="rsc-iconbtn"
                            aria-label="Escape" title="Escape">
                            <IconKeyboard size={15} />
                        </button>
                    )}
                    {!readOnly && (
                        <button onClick={handleCtrlC} disabled={sessionClosed} className="rsc-iconbtn"
                            aria-label={isStructured ? localizeText(currentLang, "Interrupt", "中断", "中斷") : "Ctrl+C"}
                            title={isStructured ? localizeText(currentLang, "Interrupt", "中断", "中斷") : "Ctrl+C"}>
                            <StopIcon />
                        </button>
                    )}
                    {!readOnly && (
                        <button onClick={handleKill} disabled={sessionClosed} className="rsc-iconbtn rsc-iconbtn--danger"
                            aria-label={localizeText(currentLang, "Terminate", "终止", "終止")}
                            title={localizeText(currentLang, "Terminate", "终止", "終止")}>
                            <PowerIcon />
                        </button>
                    )}
                    <span className="rsc-actions__divider" aria-hidden="true" />
                    <button onClick={handleCloseOrRestore} className="rsc-iconbtn"
                        aria-label={isFullscreen
                            ? localizeText(currentLang, "Restore window", "还原窗口", "還原視窗")
                            : localizeText(currentLang, "Close", "关闭", "關閉")}
                        title={isFullscreen
                            ? localizeText(currentLang, "Restore window", "还原窗口", "還原視窗")
                            : localizeText(currentLang, "Close", "关闭", "關閉")}>
                        <IconCross size={15} />
                    </button>
                </div>
            </div>

            {/* ── Output area ── */}
            <div
                ref={outputContainerRef}
                className={isStructured ? "rsc-output terminal-output" : "rsc-output rsc-output--raw"}
                style={isStructured ? { maxHeight: "none" } : undefined}
            >
                {rawLines.length === 0 ? (
                    <span className="rsc-empty">$ _</span>
                ) : isStructured ? (
                    outputElements
                ) : (
                    rawOutputText
                )}
                <div ref={outputEndRef} />
            </div>

            {/* ── Status feedback ── */}
            {pendingQuestion && (
                <div className="rsc-question">
                    {pendingQuestion.header && <div className="rsc-question__header">{pendingQuestion.header}</div>}
                    {pendingQuestion.question && <div>{pendingQuestion.question}</div>}
                    {pendingQuestion.hint && <div className="rsc-question__hint">Hint: {pendingQuestion.hint}</div>}
                    {pendingQuestion.options && pendingQuestion.options.length > 0 && (
                        <div className="rsc-question__options">
                            {pendingQuestion.options.map((option) => {
                                const label = option.label || option.description || "Option";
                                return (
                                    <button
                                        key={label}
                                        type="button"
                                        onClick={() => handleQuestionOption(label)}
                                        className="rsc-chip"
                                        title={option.description || label}
                                    >
                                        {label}
                                    </button>
                                );
                            })}
                        </div>
                    )}
                </div>
            )}

            {sendFeedback && (
                <div className={sendFeedback.ok ? "rsc-feedback rsc-feedback--ok" : "rsc-feedback rsc-feedback--err"} role="status">
                    {sendFeedback.ok
                        ? <IconCheck size={12} color="currentColor" />
                        : <IconCross size={12} color="currentColor" />}
                    <span>{sendFeedback.text}</span>
                </div>
            )}

            {/* ── Input bar ── */}
            {!readOnly && (
            <div className="rsc-composer">
                <div className="rsc-composer__field">
                    <IconChevronRight size={14} color="currentColor" />
                    <input
                        ref={inputRef}
                        type="text"
                        className="rsc-input"
                        value={remoteInputDrafts[session.id] || ""}
                        onChange={(e) => handleInputChange(e.target.value)}
                        onCompositionStart={() => setComposing(true)}
                        onCompositionEnd={() => setComposing(false)}
                        onKeyDown={(e) => {
                            if (e.key === "Enter" && !composing) {
                                e.preventDefault();
                                handleSend();
                            }
                        }}
                        placeholder={disabled ? (sessionClosed ? localizeText(currentLang, "Session ended", "会话已结束", "會話已結束") : localizeText(currentLang, "Sending...", "发送中...", "發送中...")) : (isStructured ? localizeText(currentLang, "Type a message...", "输入消息...", "輸入訊息..." ) : localizeText(currentLang, "Type a command...", "输入命令...", "輸入命令..."))}
                        disabled={disabled}
                        autoCapitalize="off"
                        autoCorrect="off"
                        spellCheck={false}
                    />
                </div>
                {!isStructured && (
                    <button onClick={handleSendRaw} disabled={disabled} className="rsc-iconbtn"
                        aria-label={localizeText(currentLang, "Send character by character (TUI)", "逐字符发送 (TUI)", "逐字元發送 (TUI)")}
                        title={localizeText(currentLang, "Send character by character (TUI)", "逐字符发送 (TUI)", "逐字元發送 (TUI)")}>
                        <RawInputIcon />
                    </button>
                )}
                {isSDK && (
                    <>
                        <input
                            ref={fileInputRef}
                            type="file"
                            accept="image/png,image/jpeg,image/gif,image/webp"
                            style={{ display: "none" }}
                            onChange={handleFileInputChange}
                        />
                        <button
                            onClick={() => fileInputRef.current?.click()}
                            disabled={disabled || imageUploading}
                            className="rsc-iconbtn"
                            aria-label={localizeText(currentLang, "Upload image (or paste)", "上传图片 (也可粘贴)", "上傳圖片 (也可貼上)")}
                            title={localizeText(currentLang, "Upload image (or paste)", "上传图片 (也可粘贴)", "上傳圖片 (也可貼上)")}
                        >
                            <ImageIcon />
                        </button>
                        <button
                            onClick={handleScreenshot}
                            disabled={disabled || imageUploading}
                            className="rsc-iconbtn"
                            aria-label={localizeText(currentLang, "Capture screenshot (fullscreen or window)", "截图 (全屏或指定窗口)", "截圖 (全螢幕或指定視窗)")}
                            title={localizeText(currentLang, "Capture screenshot (fullscreen or window)", "截图 (全屏或指定窗口)", "截圖 (全螢幕或指定視窗)")}
                        >
                            <CameraIcon />
                        </button>
                    </>
                )}
                <button onClick={handleSend} disabled={disabled} className="rsc-iconbtn rsc-iconbtn--primary"
                    aria-label={localizeText(currentLang, "Send", "发送", "發送")}
                    title={localizeText(currentLang, "Send", "发送", "發送")}>
                    <SendIcon />
                </button>
            </div>
            )}
            {readOnly && (
                <div className="rsc-statusbar">
                    <IconMonitor size={13} />
                    <span>{localizeText(currentLang, "AI process monitor mode - view only", "AI 进程监控模式 - 仅查看", "AI 進程監控模式 - 僅查看")}</span>
                </div>
            )}
        </div>
    );
}
