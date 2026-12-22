import { memo, type MouseEvent } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { BrowserOpenURL } from "../../../wailsjs/runtime";

/** A clamped or ellipsized line is a fraction taller than its box. */
const OVERFLOW_SLACK_PX = 1;
const PREVIEW_GAP_PX = 8;
const PREVIEW_MARGIN_PX = 12;
const PREVIEW_MAX_H = 440;
/**
 * Padding 12+12, a 1px border on each edge, and one 14px line. A shorter
 * card paints chrome and no readable text, so the banner keeps the clamp.
 */
export const PREVIEW_READABLE_MIN_PX = 48;

export interface PinnedPreviewRect {
    top: number;
}

export interface PinnedPreviewPlacement {
    side: "above";
    maxHeight: number;
}

/**
 * True when the element paints less text than it contains. Line-clamp reports
 * the extra height; a single-line ellipsis reports the extra width.
 */
export function textOverflows(el: HTMLElement | null): boolean {
    if (!el) return false;
    return el.scrollHeight > el.clientHeight + OVERFLOW_SLACK_PX
        || el.scrollWidth > el.clientWidth + OVERFLOW_SLACK_PX;
}

/**
 * Visual-pixel floor for the reading panel. The sidebar drag strip sits on
 * top of the shell and grows with --ui-scale; a flat 12px screen margin
 * slides a tall panel under that strip and under the shell's clip. The edge
 * farther down the screen wins, so the panel starts below both. Missing
 * nodes keep the 12px margin.
 */
export function readingPanelTopInset(root: ParentNode = document): number {
    const stripBottom = root.querySelector(".mc-sidebar-drag-strip")?.getBoundingClientRect().bottom ?? 0;
    const shellTop = root.querySelector(".mc-sidebar-shell")?.getBoundingClientRect().top ?? 0;
    const obstacle = Math.max(stripBottom, shellTop, 0);
    return Math.max(PREVIEW_MARGIN_PX, Number.isFinite(obstacle) ? obstacle : PREVIEW_MARGIN_PX);
}

/**
 * The reading panel grows upward inside the sidebar shell. A panel past the
 * shell's right edge is clipped, so it never steps sideways. topInset is the
 * visual-pixel floor from readingPanelTopInset. uiScale converts the rect
 * back to CSS pixels. The gap is CSS because it is padding on the panel. The
 * banner does not open a strip shorter than one line (PREVIEW_READABLE_MIN_PX).
 */
export function pinnedPreviewPlacement(
    rect: PinnedPreviewRect,
    uiScale = 1,
    topInset = PREVIEW_MARGIN_PX,
): PinnedPreviewPlacement {
    const scale = uiScale > 0 && Number.isFinite(uiScale) ? uiScale : 1;
    const inset = Number.isFinite(topInset) ? Math.max(0, topInset) : PREVIEW_MARGIN_PX;
    const roomAbove = Math.max(0, (rect.top - inset) / scale - PREVIEW_GAP_PX);
    return {
        side: "above",
        maxHeight: Math.min(PREVIEW_MAX_H, roomAbove),
    };
}

/** --ui-scale on the transformed shell. Missing or unreadable means 1. */
export function readUiScale(root: Element | null = typeof document === "undefined" ? null : document.querySelector(".app-scale-layer")): number {
    if (!root || typeof getComputedStyle !== "function") return 1;
    const raw = getComputedStyle(root).getPropertyValue("--ui-scale").trim();
    const scale = Number.parseFloat(raw);
    return Number.isFinite(scale) && scale > 0 ? scale : 1;
}

const SAFE_HREF_RE = /^(https?:\/\/|mailto:)/i;
const REMARK_PLUGINS = [remarkGfm];

function safeMarkdownHref(href: string | undefined): string {
    return typeof href === "string" && SAFE_HREF_RE.test(href) ? href : "";
}

const markdownComponents: Components = {
    a: ({ href, children }) => {
        const safeHref = safeMarkdownHref(href);
        if (!safeHref) return <span>{children}</span>;
        return (
            <a
                href={safeHref}
                className="ndet-link"
                onClick={(event) => {
                    event.preventDefault();
                    event.stopPropagation();
                    BrowserOpenURL(safeHref);
                }}
            >
                {children}
            </a>
        );
    },
    img: ({ alt }) => (alt ? <span className="ndet-img-alt">[{alt}]</span> : null),
    code: ({ inline, className, children }) => (
        <code className={`${inline ? "ndet-code" : "ndet-codeblock"}${className ? ` ${className}` : ""}`}>
            {children}
        </code>
    ),
    pre: ({ children }) => <pre className="mc-pinned-banner__preview-pre">{children}</pre>,
    blockquote: ({ children }) => <blockquote className="ndet-quote">{children}</blockquote>,
    h1: ({ children }) => <h1 className="ndet-h1">{children}</h1>,
    h2: ({ children }) => <h2 className="ndet-h2">{children}</h2>,
    h3: ({ children }) => <h3 className="ndet-h3">{children}</h3>,
    p: ({ children }) => <p className="ndet-p">{children}</p>,
    ul: ({ children }) => <ul className="ndet-list">{children}</ul>,
    ol: ({ children }) => <ol className="ndet-list">{children}</ol>,
    li: ({ children }) => <li className="ndet-li">{children}</li>,
    table: ({ children }) => (
        <div className="ndet-table-scroll">
            <table className="ndet-table">{children}</table>
        </div>
    ),
    th: ({ children }) => <th className="ndet-th">{children}</th>,
    td: ({ children }) => <td className="ndet-td">{children}</td>,
    hr: () => <hr className="ndet-hr" />,
};

/**
 * Full notice for a banner whose title or body does not fit. The body is
 * Markdown (GFM). Raw HTML is not rendered, remote images are not fetched,
 * and only http(s) or mailto links leave the app.
 */
export const PinnedMessagePreview = memo(function PinnedMessagePreview({
    title,
    content,
    placement,
    label,
    onMouseEnter,
    onMouseLeave,
}: {
    title: string;
    content: string;
    placement: PinnedPreviewPlacement;
    label: string;
    onMouseEnter?: () => void;
    onMouseLeave?: (event: MouseEvent<HTMLDivElement>) => void;
}) {
    const heading = title.trim();
    const body = content.trim();
    const showHeading = heading !== "" && heading !== body;
    return (
        <div
            id="pinned-message-preview"
            className="mc-pinned-banner__preview"
            data-testid="pinned-message-preview"
            data-side={placement.side}
            role="region"
            tabIndex={0}
            aria-label={label}
            onMouseEnter={onMouseEnter}
            onMouseLeave={onMouseLeave}
        >
            <div className="mc-pinned-banner__preview-card" style={{ maxHeight: placement.maxHeight }}>
                {showHeading ? <div className="mc-pinned-banner__preview-title">{heading}</div> : null}
                {body ? (
                    <div className="notification-markdown-content">
                        <ReactMarkdown remarkPlugins={REMARK_PLUGINS} components={markdownComponents}>
                            {body}
                        </ReactMarkdown>
                    </div>
                ) : null}
            </div>
        </div>
    );
});
