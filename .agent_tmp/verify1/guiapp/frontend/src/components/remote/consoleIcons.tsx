// Console-specific glyphs for RemoteSessionConsole. Kept as a local module
// (SidebarToggleIcons precedent) so the shared WorkbenchIcons set stays
// untouched; stroke style mirrors its baseSvg (24 viewBox, 1.65 stroke).
import type { CSSProperties, ReactNode } from "react";

type ConsoleIconProps = {
    size?: number;
    color?: string;
    style?: CSSProperties;
    className?: string;
};

function baseSvg({ size = 15, color = "currentColor", style, className, children }: ConsoleIconProps & { children: ReactNode }) {
    return (
        <svg
            width={size}
            height={size}
            viewBox="0 0 24 24"
            fill="none"
            stroke={color}
            strokeWidth={1.65}
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            focusable="false"
            className={className}
            style={{ display: "block", flexShrink: 0, ...style }}
        >
            {children}
        </svg>
    );
}

/** Terminal prompt glyph (`>_`) for the console badge. */
export function PromptIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="m5 7 5 4.5L5 16" />
                <path d="M12.5 16.5H19" />
            </>
        ),
    });
}

/** Eraser glyph for the clear-screen action. */
export function ClearScreenIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="m7.5 20.5-3.9-3.9a1.5 1.5 0 0 1 0-2.1l9.6-9.6a1.5 1.5 0 0 1 2.1 0l4.3 4.3a1.5 1.5 0 0 1 0 2.1l-8.7 8.7a1.5 1.5 0 0 1-1.06.44H7.5Z" />
                <path d="M9.5 7.5l6.5 6.5" />
                <path d="M4 20.5h16" />
            </>
        ),
    });
}

/** Expand arrows for entering fullscreen. */
export function ExpandIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="M14.5 3.5H20.5V9.5" />
                <path d="M20 4l-6.5 6.5" />
                <path d="M9.5 20.5H3.5V14.5" />
                <path d="M4 20l6.5-6.5" />
            </>
        ),
    });
}

/** Collapsing arrows for leaving fullscreen. */
export function CompressIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="M4 14h6v6" />
                <path d="M3.5 20.5 10 14" />
                <path d="M20 10h-6V4" />
                <path d="M20.5 3.5 14 10" />
            </>
        ),
    });
}

/** Stop square for the interrupt (Ctrl+C / INT) action. */
export function StopIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: <rect x="6" y="6" width="12" height="12" rx="1.8" />,
    });
}

/** Power glyph for terminating the session. */
export function PowerIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="M12 2.5v9" />
                <path d="M17.6 5.6a8 8 0 1 1-11.2 0" />
            </>
        ),
    });
}

/** Paper plane for the send action. */
export function SendIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="m21 3-9.5 18-3-7.5L1 10.5 21 3Z" />
                <path d="M21 3 8.5 13.5" />
            </>
        ),
    });
}

/** Photo glyph for the image-upload action. */
export function ImageIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <rect x="3" y="3.5" width="18" height="17" rx="2.2" />
                <circle cx="9" cy="9" r="1.9" />
                <path d="m21 15.5-4.3-4.3a1.8 1.8 0 0 0-2.55 0L6.5 19" />
            </>
        ),
    });
}

/** Camera glyph for the screenshot action. */
export function CameraIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="M14.2 4H9.8L8 6.5H4.8A1.8 1.8 0 0 0 3 8.3v9.4A1.8 1.8 0 0 0 4.8 19.5h14.4a1.8 1.8 0 0 0 1.8-1.8V8.3a1.8 1.8 0 0 0-1.8-1.8H16L14.2 4Z" />
                <circle cx="12" cy="12.6" r="3.1" />
            </>
        ),
    });
}

/** Terminal-prompt glyph for the character-by-character (TUI) send. */
export function RawInputIcon(props: ConsoleIconProps) {
    return baseSvg({
        ...props,
        children: (
            <>
                <path d="m5 8 4.5 4L5 16" />
                <path d="M12 17h7" />
            </>
        ),
    });
}
