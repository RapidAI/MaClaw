import React from "react";

/**
 * Kind of one coding-process row. `other` is a tool the verb table does not name.
 * `find` is a file lookup (glob / list), distinct from content `search`.
 * `todo` is a checklist write. `agent` is a delegated child agent.
 * `model` is the round contacting its LLM. `web` is a page or browser action.
 */
export type CodingAgentProcessKind = "think" | "brain" | "search" | "find" | "read" | "run" | "edit" | "write" | "explore" | "todo" | "agent" | "advisor" | "model" | "web" | "other";

const svgProps = {
    width: 16,
    height: 16,
    viewBox: "0 0 16 16",
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 1.5,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    "aria-hidden": true as const,
    focusable: false as const,
};

/** 16px stroke icon for a coding-process row. Color comes from `currentColor`. */
export function CodingAgentProcessIcon({
    kind,
    className,
}: {
    kind: CodingAgentProcessKind;
    className?: string;
}): React.ReactElement {
    return (
        <svg {...svgProps} className={className} data-process-icon={kind}>
            {iconPaths(kind)}
        </svg>
    );
}

function iconPaths(kind: CodingAgentProcessKind): React.ReactNode {
    switch (kind) {
        case "brain":
            // Two hemispheres with a center split: the mark MiniMax Code puts
            // in front of a thinking title.
            return (
                <>
                    <path d="M8 2.1a2.3 2.3 0 0 0-2.15 2.95 2 2 0 0 0-1.1 3.45 2.05 2.05 0 0 0 1.4 3.4A1.75 1.75 0 0 0 8 13.85a1.75 1.75 0 0 0 1.85-1.95 2.05 2.05 0 0 0 1.4-3.4 2 2 0 0 0-1.1-3.45A2.3 2.3 0 0 0 8 2.1z" />
                    <path d="M8 2.1v11.75" />
                    <path d="M6.15 5.75h.7M6.15 8.35h.7M9.15 5.75h.7M9.15 8.35h.7" />
                </>
            );
        case "think":
            return (
                <>
                    <path d="M8 1.75a3.15 3.15 0 0 0-1.7 5.8c.28.22.45.52.5.86h2.4c.05-.34.22-.64.5-.86A3.15 3.15 0 0 0 8 1.75z" />
                    <path d="M6.55 10.15h2.9M6.9 11.55h2.2M7.35 12.9h1.3" />
                </>
            );
        case "search":
            return (
                <>
                    <circle cx="7" cy="7" r="3.15" />
                    <path d="M9.4 9.4 L13.1 13.1" />
                </>
            );
        case "find":
            return (
                <>
                    <path d="M2.35 2.15h4.2l2.05 2.05V13.7H2.35z" />
                    <path d="M6.55 2.15v2.05h2.05" />
                    <circle cx="10.45" cy="11.2" r="2.15" />
                    <path d="M11.95 12.7 L14.15 14.4" />
                </>
            );
        case "read":
            return (
                <>
                    <path d="M3.75 2.25h5.1L12.25 5.7V13.75H3.75z" />
                    <path d="M8.85 2.25V5.85h3.4" />
                </>
            );
        case "run":
            return (
                <>
                    <rect x="2.35" y="3.15" width="11.3" height="9.7" rx="1.5" />
                    <path d="M4.7 6.55 L7.15 8.15 L4.7 9.75" />
                    <path d="M8.35 10.15 H11.15" />
                </>
            );
        case "edit":
            return (
                <>
                    <path d="M9.7 2.55l3.75 3.75L6.15 13.6H2.4V9.85z" />
                    <path d="M8.35 3.9l3.75 3.75" />
                </>
            );
        case "write":
            return (
                <>
                    <path d="M3.5 2.25h5.2L12.5 6.05V13.75H3.5z" />
                    <path d="M8.7 2.25V6.15h3.8" />
                    <path d="M5.7 9.4h4.6M5.7 11.35h3.1" />
                </>
            );
        case "explore":
            return (
                <>
                    <circle cx="3.8" cy="8" r="1.45" />
                    <circle cx="12.15" cy="4.15" r="1.45" />
                    <circle cx="12.15" cy="11.85" r="1.45" />
                    <path d="M5.2 7.35 L10.7 4.7M5.25 8.65 L10.7 11.3" />
                </>
            );
        case "todo":
            return (
                <>
                    <path d="M3.1 4.15h9.8" />
                    <path d="M3.1 8h9.8" />
                    <path d="M3.1 11.85h6.4" />
                </>
            );
        case "agent":
            return (
                <>
                    <circle cx="8" cy="8" r="1.55" />
                    <circle cx="3.35" cy="3.7" r="1.15" />
                    <circle cx="12.65" cy="3.7" r="1.15" />
                    <circle cx="8" cy="12.85" r="1.15" />
                    <path d="M4.35 4.45 L6.7 6.75" />
                    <path d="M11.65 4.45 L9.3 6.75" />
                    <path d="M8 9.55 V11.7" />
                </>
            );
        case "advisor":
            // A radio tower with two arcs per side: the mark the reference
            // style puts in front of "已咨询顾问 · M4".
            return (
                <>
                    <circle cx="8" cy="8" r="1.35" />
                    <path d="M6.25 9.75 A2.4 2.4 0 0 1 6.25 6.25" />
                    <path d="M9.75 6.25 A2.4 2.4 0 0 1 9.75 9.75" />
                    <path d="M4.7 11.3 A4.7 4.7 0 0 1 4.7 4.7" />
                    <path d="M11.3 4.7 A4.7 4.7 0 0 1 11.3 11.3" />
                </>
            );
        case "model":
            // A chip with three pins per side: the mark for the round
            // contacting its model (正在访问模型 …).
            return (
                <>
                    <rect x="4.2" y="4.2" width="7.6" height="7.6" rx="1.2" />
                    <path d="M5.9 2.3v1.9M8 2.3v1.9M10.1 2.3v1.9" />
                    <path d="M5.9 11.8v1.9M8 11.8v1.9M10.1 11.8v1.9" />
                    <path d="M2.3 5.9h1.9M2.3 8h1.9M2.3 10.1h1.9" />
                    <path d="M11.8 5.9h1.9M11.8 8h1.9M11.8 10.1h1.9" />
                </>
            );
        case "web":
            // A globe with equator and one meridian: a page fetch or a
            // browser action (正在提取网页 / 正在操作浏览器).
            return (
                <>
                    <circle cx="8" cy="8" r="5.4" />
                    <path d="M2.6 8h10.8" />
                    <path d="M8 2.6 A2.4 5.4 0 0 1 8 13.4 A2.4 5.4 0 0 1 8 2.6" />
                </>
            );
        default:
            // A wrench: the generic tool mark. The verb table does not name
            // this call, but it is still a tool the round picked up.
            return (
                <path d="M9.8 4.2a2.67 2.67 0 0 0-3.67 3.67L2.67 11.33l2 2 3.47-3.47a2.67 2.67 0 0 0 3.67-3.67l-1.67 1.67-2-2 1.67-1.67z" />
            );
    }
}

/** Disclosure chevron. Points right; the summary rotates it when the list is open. */
export function CodingAgentProcessChevron({ className }: { className?: string }): React.ReactElement {
    return (
        <svg {...svgProps} className={className}>
            <path d="M6 3.75 L10.25 8 L6 12.25" />
        </svg>
    );
}

/** Two overlapping squares, used to copy a running command. */
export function CodingAgentProcessCopyIcon({ className }: { className?: string }): React.ReactElement {
    return (
        <svg {...svgProps} className={className}>
            <rect x="5.6" y="5.6" width="7" height="7" rx="1.1" />
            <path d="M4.6 10.2H3.9A1.1 1.1 0 0 1 2.8 9.1V3.9A1.1 1.1 0 0 1 3.9 2.8H9.1A1.1 1.1 0 0 1 10.2 3.9V4.6" />
        </svg>
    );
}
