import { useEffect } from "react";
import { useSafeBackdropDismiss } from "../../hooks/useSafeBackdropDismiss";
import { colors, radius } from "./styles";

/* Shared chrome for the memory management panel (edit / status / history /
   time machine tabs): row-action icons, the reusable modal overlay, and the
   dialog button styles. Kept in one module so the tab files stay under the
   main-ui line caps. */

export const buttonSpinnerStyle: React.CSSProperties = {
    width: 12,
    height: 12,
    borderRadius: "50%",
    border: "2px solid currentColor",
    borderRightColor: "transparent",
    display: "inline-block",
    animation: "spin 0.8s linear infinite",
    flexShrink: 0,
};

/* Row-action icons — same stroke vocabulary as the settings rail icons
   (16px viewBox, 1.4 stroke, round caps, currentColor). */
const iconProps = {
    width: 15,
    height: 15,
    viewBox: "0 0 16 16",
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 1.4,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    "aria-hidden": true,
};

export function EditIcon() {
    return (
        <svg {...iconProps}>
            <path d="M10.9 2.7a1.55 1.55 0 0 1 2.2 2.2l-7.5 7.5-3 .7.7-3 7.6-7.4Z" />
            <path d="M9.6 4l2.2 2.2" />
        </svg>
    );
}

export function TrashIcon() {
    return (
        <svg {...iconProps}>
            <path d="M2.75 4.25h10.5" />
            <path d="M5.75 4V3a1 1 0 0 1 1-1h2.5a1 1 0 0 1 1 1v1" />
            <path d="M4.25 4.25l.6 8.1a1 1 0 0 0 1 .95h4.3a1 1 0 0 0 1-.95l.6-8.1" />
            <path d="M6.6 7v3.75M9.4 7v3.75" />
        </svg>
    );
}

export function RestoreIcon() {
    return (
        <svg {...iconProps}>
            <path d="M3.2 8.3a4.8 4.8 0 1 1 1.4 3.4" />
            <path d="M2.75 8.55V5.6h2.95" />
            <path d="M8 5.9V8l1.7 1.3" />
        </svg>
    );
}

export function SearchIcon() {
    return (
        <svg {...iconProps}>
            <circle cx="7.2" cy="7.2" r="4.2" />
            <path d="M10.4 10.4l3 3" />
        </svg>
    );
}

export type WailsNoDragStyle = React.CSSProperties & {
    WebkitAppRegion?: "no-drag";
    "--wails-draggable"?: "no-drag";
};

/** Reusable modal overlay — handles backdrop click + Escape key. */
export function ModalOverlay({ onClose, children }: { onClose: () => void; children: React.ReactNode }) {
    const { backdropProps, dialogProps } = useSafeBackdropDismiss(onClose);

    useEffect(() => {
        const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
        document.addEventListener("keydown", onKey);
        return () => document.removeEventListener("keydown", onKey);
    }, [onClose]);
    return (
        <div style={overlayStyle} {...backdropProps}>
            <div
                role="dialog"
                aria-modal="true"
                style={dialogBaseStyle}
                {...dialogProps}
            >
                {children}
            </div>
        </div>
    );
}

const overlayStyle: WailsNoDragStyle = {
    position: "fixed", inset: 0, background: colors.overlay,
    display: "flex", alignItems: "center", justifyContent: "center", zIndex: 9999 /* --z-overlay rung, see components/ui/zIndex.ts */,
    WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag",
};
const dialogBaseStyle: WailsNoDragStyle = {
    background: colors.surface, borderRadius: radius.lg,
    padding: "20px 24px", minWidth: 280, boxShadow: "var(--shadow-lg, 0 8px 28px -6px rgba(30,58,95,0.18))",
    WebkitAppRegion: "no-drag", "--wails-draggable": "no-drag",
};
export const cancelBtnStyle: React.CSSProperties = {
    padding: "5px 14px", fontSize: "0.76rem",
    border: `1px solid ${colors.border}`, borderRadius: radius.md,
    background: colors.surface, color: colors.text, cursor: "pointer",
};
export const primaryBtnStyle: React.CSSProperties = {
    padding: "5px 14px", fontSize: "0.76rem", fontWeight: 600,
    border: `1px solid ${colors.primary}`, borderRadius: radius.md,
    background: colors.primaryLight, color: colors.primaryDark, cursor: "pointer",
};
export const dangerBtnStyle: React.CSSProperties = {
    padding: "5px 14px", fontSize: "0.76rem", fontWeight: 600,
    border: `1px solid ${colors.danger}`, borderRadius: radius.md,
    background: colors.dangerBg, color: colors.danger, cursor: "pointer",
};
