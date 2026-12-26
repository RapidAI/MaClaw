import React from "react";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import { IconCheck, IconClipboard } from "./WorkbenchIcons";

/** Copy plain text to the system clipboard (with execCommand fallback). */
export async function copyTextToClipboard(text: string): Promise<boolean> {
    const value = String(text ?? "");
    // Reject empty / whitespace-only so the control never pastes blank noise.
    if (!value.trim()) return false;
    try {
        if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
            await navigator.clipboard.writeText(value);
            return true;
        }
    } catch {
        // fall through to legacy path
    }
    try {
        if (typeof document === "undefined") return false;
        const ta = document.createElement("textarea");
        ta.value = value;
        ta.setAttribute("readonly", "");
        ta.style.position = "fixed";
        ta.style.left = "-9999px";
        ta.style.top = "0";
        document.body.appendChild(ta);
        ta.focus();
        ta.select();
        ta.setSelectionRange(0, value.length);
        const ok = document.execCommand("copy");
        document.body.removeChild(ta);
        return ok;
    } catch {
        return false;
    }
}

/**
 * Top-right control on AI reply bubbles: copy the full reply text.
 * Shown only when there is non-empty content (hidden while empty streaming placeholder).
 */
export const AssistantReplyCopyButton = React.memo(function AssistantReplyCopyButton({
    text,
    resolveText,
    theme: t,
    lang = "en",
    messageId,
    copyLabel,
    textLabel,
    testId,
}: {
    text: string;
    /** Click-time text. Streaming paint must not build this on every token. */
    resolveText?: () => string;
    theme: Theme;
    lang?: string;
    messageId?: string;
    /** Override idle accessible label / title. */
    copyLabel?: string;
    /** Optional short visible text beside the icon (e.g. "Copy" / "复制"). */
    textLabel?: string;
    /** Override data-testid. */
    testId?: string;
}) {
    const [state, setState] = React.useState<"idle" | "busy" | "ok" | "err">("idle");
    const [hovered, setHovered] = React.useState(false);
    const timerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null);
    const mountedRef = React.useRef(true);

    React.useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            if (timerRef.current) clearTimeout(timerRef.current);
        };
    }, []);

    // Hooks must run unconditionally; hide after hooks when there is nothing to copy.
    const body = String(text ?? "");
    const hasBody = body.trim().length > 0;
    if (!hasBody) return null;

    const copiedText = localizeText(lang, "Copied", "已复制", "已複製");
    const failedText = localizeText(lang, "Copy failed", "复制失败", "複製失敗");
    const title = state === "ok"
        ? copiedText
        : state === "err"
            ? failedText
            : (copyLabel || localizeText(lang, "Copy reply", "复制回复", "複製回覆"));
    const visibleLabel = textLabel
        ? (state === "ok" ? copiedText : state === "err" ? failedText : textLabel)
        : null;

    const emphasize = hovered || state === "ok" || state === "err";

    return (
        <button
            type="button"
            data-testid={testId || (messageId ? `assistant-chat-copy-${messageId}` : "assistant-chat-copy")}
            aria-label={title}
            title={title}
            disabled={state === "busy"}
            onMouseEnter={() => setHovered(true)}
            onMouseLeave={() => setHovered(false)}
            onFocus={() => setHovered(true)}
            onBlur={() => setHovered(false)}
            onClick={async (e) => {
                e.preventDefault();
                e.stopPropagation();
                if (state === "busy") return;
                setState("busy");
                const ok = await copyTextToClipboard(resolveText ? resolveText() : body);
                if (!mountedRef.current) return;
                setState(ok ? "ok" : "err");
                if (timerRef.current) clearTimeout(timerRef.current);
                timerRef.current = setTimeout(() => {
                    if (mountedRef.current) setState("idle");
                }, 1600);
            }}
            className={visibleLabel ? "mc-chat-copy-btn--labeled" : "mc-chat-copy-btn"}
            data-state={state}
            style={{
                position: "relative",
                display: "inline-flex",
                alignItems: "center",
                justifyContent: "center",
                ...(visibleLabel
                    ? null
                    : { width: 18, height: 18, minWidth: 18, minHeight: 18, padding: 0 }),
                borderRadius: 4,
                border: "0 solid transparent",
                borderWidth: 0,
                borderStyle: "none",
                outline: "none",
                background: state === "ok"
                    ? "color-mix(in srgb, var(--theme-success, #16a34a) 16%, transparent)"
                    : visibleLabel && hovered
                        ? "color-mix(in srgb, currentColor 8%, transparent)"
                        : "transparent",
                color: state === "ok"
                    ? "var(--theme-success, #16a34a)"
                    : state === "err"
                        ? "var(--theme-danger, #dc2626)"
                        : t.textMuted,
                cursor: state === "busy" ? "wait" : "pointer",
                opacity: state === "busy" ? 0.65 : emphasize ? 1 : visibleLabel ? 0.72 : 0.55,
                boxShadow: "none",
                transition: "color 120ms ease, opacity 120ms ease, background 120ms ease",
            }}
        >
            {/* Live region announces copy result without moving focus. */}
            <span
                aria-live="polite"
                className="arcb-a11y"
            >
                {state === "ok" || state === "err" ? title : ""}
            </span>
            {state === "ok"
                ? <IconCheck size={12} color="currentColor" />
                : <IconClipboard size={12} color="currentColor" />}
            {visibleLabel && <span>{visibleLabel}</span>}
        </button>
    );
});
