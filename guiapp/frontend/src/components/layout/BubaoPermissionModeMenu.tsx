import { memo, useCallback, useEffect, useId, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { localizeText } from "../../i18n";
import { Z } from "../ui/zIndex";
import { AssistantInputIcon, type AssistantInputIconName, type Theme } from "../ai/aiAssistantPanelTheme";
import { FullControlConfirmDialog } from "../ai/AssistantPermissionModeMenu";
import type { BubaoPermissionChoice } from "./bubaoPermission";

interface BubaoPermissionModeMenuProps {
    /** Whether the workbench is visible in the app shell. */
    active?: boolean;
    lang?: string;
    choice: BubaoPermissionChoice;
    onChange: (choice: BubaoPermissionChoice) => void;
    theme: Theme;
    themeMode: "light" | "dark";
    /** Lets the workbench cover yield Escape to the open menu. */
    onOpenChange?: (open: boolean) => void;
}

interface BubaoPermissionOption {
    value: BubaoPermissionChoice;
    icon: AssistantInputIconName;
    label: string;
    hint: string;
}

const MENU_ITEM_BASE_STYLE: CSSProperties = {
    width: "100%",
    minHeight: "28px",
    display: "flex",
    flexDirection: "column",
    alignItems: "flex-start",
    justifyContent: "center",
    gap: "2px",
    padding: "6px 8px",
    border: "none",
    borderRadius: 7,
    fontSize: "12px",
    textAlign: "left",
    cursor: "pointer",
};

const CHEVRON_ICON = (
    <svg
        className="bubao-permission-chip__chevron"
        width="7"
        height="7"
        viewBox="0 0 8 8"
        aria-hidden="true"
        focusable="false"
    >
        <path d="M1 3l3 3 3-3" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
);

/**
 * 布宝工作台的授权选择框（对标 agent 输入区的授权选择框）。
 *
 * 四档：跟随全局 / 主动询问 / 智能授权 / 始终授权。切到「始终授权」前先过
 * 风险确认框（复用 agent 的 FullControlConfirmDialog，文案改为工作台会话级、
 * 重启复位）；选择存在模块内存里，重启应用复位到「跟随全局」。
 */
export const BubaoPermissionModeMenu = memo(function BubaoPermissionModeMenu({
    active: panelActive = true,
    lang,
    choice,
    onChange,
    theme,
    themeMode,
    onOpenChange,
}: BubaoPermissionModeMenuProps) {
    const [open, setOpen] = useState(false);
    const [confirmFullOpen, setConfirmFullOpen] = useState(false);
    const [menuPosition, setMenuPosition] = useState<{ left: number; top: number; openUp: boolean; maxHeight: number } | null>(null);
    const rootRef = useRef<HTMLDivElement | null>(null);
    const menuRef = useRef<HTMLDivElement | null>(null);
    const triggerRef = useRef<HTMLButtonElement | null>(null);
    const menuId = useId();
    const dark = themeMode === "dark";
    const onOpenChangeRef = useRef(onOpenChange);
    onOpenChangeRef.current = onOpenChange;

    const updateMenuPosition = useCallback(() => {
        const trigger = triggerRef.current;
        if (!trigger || typeof window === "undefined") return;
        const rect = trigger.getBoundingClientRect();
        const menuWidth = 214;
        const viewportPadding = 8;
        const menuGap = 6;
        const spaceAbove = Math.max(0, rect.top - menuGap - viewportPadding);
        const spaceBelow = Math.max(0, window.innerHeight - rect.bottom - menuGap - viewportPadding);
        const openUp = spaceAbove >= spaceBelow;
        const availableHeight = openUp ? spaceAbove : spaceBelow;
        const left = Math.min(
            Math.max(viewportPadding, rect.right - menuWidth),
            Math.max(viewportPadding, window.innerWidth - menuWidth - viewportPadding),
        );
        const top = openUp ? rect.top - menuGap : rect.bottom + menuGap;
        const maxHeight = Math.min(280, availableHeight);
        setMenuPosition((prev) => {
            if (
                prev
                && Math.abs(prev.left - left) < 0.5
                && Math.abs(prev.top - top) < 0.5
                && prev.openUp === openUp
                && Math.abs(prev.maxHeight - maxHeight) < 0.5
            ) {
                return prev;
            }
            return { left, top, openUp, maxHeight };
        });
    }, []);

    const setMenuOpen = useCallback((next: boolean) => {
        if (next) updateMenuPosition();
        // Synchronous: the cover's Escape listener reads its ref before this
        // menu's document listener gets to close the menu.
        onOpenChangeRef.current?.(next);
        setOpen(next);
    }, [updateMenuPosition]);

    useEffect(() => {
        if (!panelActive) {
            setMenuOpen(false);
            setConfirmFullOpen(false);
        }
    }, [panelActive, setMenuOpen]);

    useEffect(() => {
        if (!open) return;
        const handlePointerDown = (event: globalThis.PointerEvent) => {
            const target = event.target as Node;
            if (!rootRef.current?.contains(target) && !menuRef.current?.contains(target)) setMenuOpen(false);
        };
        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.preventDefault();
                event.stopPropagation();
                setMenuOpen(false);
                triggerRef.current?.focus();
            }
        };
        const handleReposition = () => updateMenuPosition();
        document.addEventListener("pointerdown", handlePointerDown);
        document.addEventListener("keydown", handleKeyDown, true);
        window.addEventListener("resize", handleReposition);
        window.addEventListener("scroll", handleReposition, true);
        return () => {
            document.removeEventListener("pointerdown", handlePointerDown);
            document.removeEventListener("keydown", handleKeyDown, true);
            window.removeEventListener("resize", handleReposition);
            window.removeEventListener("scroll", handleReposition, true);
        };
    }, [open, setMenuOpen, updateMenuPosition]);

    useEffect(() => {
        if (!open) return;
        const selected = menuRef.current?.querySelector<HTMLButtonElement>('[role="menuitemradio"][aria-checked="true"]');
        selected?.focus();
    }, [open]);

    const options = useMemo<BubaoPermissionOption[]>(() => [
        {
            value: "global",
            icon: "layers",
            label: localizeText(lang, "Follow global", "跟随全局", "跟隨全域"),
            hint: localizeText(lang, "Use the AI assistant permission setting", "与 AI 助手当前的权限设置一致", "與 AI 助手目前的權限設定一致"),
        },
        {
            value: "request",
            icon: "shieldCheck",
            label: localizeText(lang, "Ask each time", "主动询问", "主動詢問"),
            hint: localizeText(lang, "Confirm routine tool calls each time", "常规工具调用逐次确认", "常規工具呼叫逐次確認"),
        },
        {
            value: "workspace",
            icon: "folder",
            label: localizeText(lang, "Smart access", "智能授权", "智慧授權"),
            hint: localizeText(lang, "Trust routine calls in the working directory; ask outside it", "工作目录内免确认，目录外仍询问", "工作目錄內免確認，目錄外仍詢問"),
        },
        {
            value: "full",
            icon: "alertTriangle",
            label: localizeText(lang, "Always allow", "始终授权", "始終授權"),
            hint: localizeText(lang, "Skip routine tool-call prompts; resets after restart", "常规工具调用免确认，重启复位", "常規工具呼叫免確認，重啟復位"),
        },
    ], [lang]);
    const activeOption = options.find((option) => option.value === choice) || options[0];
    const isFull = choice === "full";

    const handleToggleMenu = useCallback(() => {
        setMenuOpen(!open);
    }, [open, setMenuOpen]);

    const handleTriggerKeyDown = useCallback((event: ReactKeyboardEvent<HTMLButtonElement>) => {
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            setMenuOpen(true);
        }
    }, [setMenuOpen]);

    const handleMenuItemKeyDown = useCallback((event: ReactKeyboardEvent<HTMLButtonElement>) => {
        const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]') || []);
        const index = items.indexOf(event.currentTarget);
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            items[(index + (event.key === "ArrowDown" ? 1 : items.length - 1)) % items.length]?.focus();
        } else if (event.key === "Home") {
            event.preventDefault();
            items[0]?.focus();
        } else if (event.key === "End") {
            event.preventDefault();
            items.at(-1)?.focus();
        }
    }, []);

    const handleCancelFull = useCallback(() => {
        setConfirmFullOpen(false);
        triggerRef.current?.focus();
    }, []);

    const handleConfirmFull = useCallback(() => {
        setConfirmFullOpen(false);
        onChange("full");
        triggerRef.current?.focus();
    }, [onChange]);

    return (
        <div className="bubao-permission-anchor" ref={rootRef}>
            <button
                ref={triggerRef}
                type="button"
                className="bubao-permission-chip"
                data-testid="bubao-permission-mode"
                data-permission-mode={choice}
                aria-label={localizeText(lang, "Permission mode", "权限模式", "權限模式")}
                aria-controls={open ? menuId : undefined}
                aria-expanded={open}
                aria-haspopup="menu"
                title={`${activeOption.label} · ${activeOption.hint}`}
                onClick={handleToggleMenu}
                onKeyDown={handleTriggerKeyDown}
                style={isFull ? { color: theme.errorText || "#c43d34" } : undefined}
            >
                <AssistantInputIcon name={activeOption.icon} size={13} />
                <span className="bubao-permission-chip__value">{activeOption.label}</span>
                {CHEVRON_ICON}
            </button>
            {open && menuPosition && typeof document !== "undefined" && createPortal(
                <div
                    ref={menuRef}
                    id={menuId}
                    role="menu"
                    aria-label={localizeText(lang, "Permission mode", "权限模式", "權限模式")}
                    data-testid="bubao-permission-menu"
                    style={{
                        position: "fixed",
                        left: menuPosition.left,
                        top: menuPosition.top,
                        transform: menuPosition.openUp ? "translateY(-100%)" : undefined,
                        zIndex: Z.panelTop,
                        width: "214px",
                        maxHeight: `${menuPosition.maxHeight}px`,
                        overflowY: "auto",
                        padding: "5px",
                        border: `1px solid ${theme.fieldBorder}`,
                        borderRadius: 10,
                        background: theme.bg,
                        boxShadow: dark ? "0 12px 32px rgba(0, 0, 0, 0.48)" : "0 8px 24px rgba(15, 23, 42, 0.14)",
                    }}
                >
                    {options.map((option) => {
                        const dangerous = option.value === "full";
                        const workspace = option.value === "workspace";
                        const selectedBg = choice === option.value
                            ? (dangerous
                                ? (theme.errorBg || "#fbf1f0")
                                : workspace
                                    ? (dark ? "rgba(74, 222, 128, 0.12)" : "rgba(22, 163, 74, 0.1)")
                                    : `color-mix(in srgb, ${theme.btnColor} 10%, transparent)`)
                            : "transparent";
                        const selectedColor = dangerous
                            ? (theme.errorText || "#c43d34")
                            : workspace
                                ? (theme.headingColor || theme.btnColor || theme.text)
                                : theme.text;
                        return (
                            <button
                                key={option.value}
                                className="ai-permission-mode-item"
                                type="button"
                                role="menuitemradio"
                                aria-checked={choice === option.value}
                                data-testid={`bubao-permission-option-${option.value}`}
                                title={option.hint}
                                onClick={() => {
                                    if (option.value === "full" && choice !== "full") {
                                        // 始终授权会跳过常规确认：先过风险确认框。
                                        setConfirmFullOpen(true);
                                    } else {
                                        onChange(option.value);
                                    }
                                    setMenuOpen(false);
                                    triggerRef.current?.focus();
                                }}
                                onKeyDown={handleMenuItemKeyDown}
                                style={{
                                    ...MENU_ITEM_BASE_STYLE,
                                    background: selectedBg,
                                    color: selectedColor,
                                }}
                            >
                                <span className="apmm-item-label">
                                    <AssistantInputIcon name={option.icon} size={14} />
                                    <span>{option.label}</span>
                                </span>
                                <span className="apmm-item-hint">{option.hint}</span>
                            </button>
                        );
                    })}
                </div>,
                document.body,
            )}
            {confirmFullOpen && typeof document !== "undefined" && (
                <FullControlConfirmDialog
                    lang={lang ?? ""}
                    theme={theme}
                    themeMode={themeMode}
                    showWorkspaceOption
                    persistenceNote={localizeText(
                        lang,
                        "This applies only in the Bubao workbench to tasks dispatched afterwards; it resets to Follow global after restart. Routine tool calls skip prompts; deleting, publishing, messaging others, and secrets still ask, and account sign-in or payment stays with you.",
                        "只在布宝工作台生效，且只作用于之后派发的新任务；重启应用后恢复为「跟随全局」。常规工具调用免确认；删除、对外发布/发送、密钥等仍需确认，登录账号与付款始终由你本人操作。",
                        "只在布寶工作台生效，且只作用於之後派發的新任務；重啟應用後恢復為「跟隨全域」。常規工具呼叫免確認；刪除、對外發布/傳送、密鑰等仍需確認，登入帳號與付款始終由你本人操作。",
                    )}
                    onCancel={handleCancelFull}
                    onConfirm={handleConfirmFull}
                />
            )}
        </div>
    );
});
