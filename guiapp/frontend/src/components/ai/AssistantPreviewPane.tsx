import React, { lazy, memo, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createCodePreviewTheme, LIGHT_EDITOR_CHROME_BORDER, maximumContrastInkOnFill, type CodePreviewTheme } from "./codePreviewTheme";
import { CodingPlanPreviewApprovalBar } from "./CodingPlanPreviewApprovalBar";
import { WorkflowDocPreview } from "./WorkflowDocPreview";

const CodePreviewPanel = lazy(() =>
    import("./CodePreviewPanel").then((m) => ({ default: m.CodePreviewPanel }))
);
import { contrastingInkOnFill, type Theme } from "./aiAssistantPanelTheme";
import { mermaidAccentHex } from "./mermaidDiagramStyle";
import { markdownPreviewIsDark } from "./markdownPreviewInk";
import { AgentTaskPanel } from "./AgentTaskPanel";
import { AgentBrowserStage, type AgentBrowserStageState } from "./AgentBrowserStage";
import { useSafeBackdropDismiss } from "../../hooks/useSafeBackdropDismiss";
import { usePreviewSlideLifecycle } from "./previewSlide";
import type { AgentView } from "./agentViewTypes";
import type { CodePreviewUIState } from "./useCodePreviewState";
import type { CodeFile } from "./useCodePreviewState";
import type { WorkflowUIState } from "./useWorkflowState";
import { chromeText } from "../../i18n/chromeText";
import { OPEN_PLUGIN_PREVIEW_EVENT, PLUGIN_DRAFT_PROMPT_EVENT, parsePluginBridgeMessage, pluginPreviewURL, type PluginPreviewPage } from "../plugins/pluginPreview";


export type CodingPlanPreviewApproval = {
    ready: boolean;
    countdownSecs?: number | null;
    onApprove: () => void;
    onCancel: () => void;
};

interface AssistantPreviewPaneProps {
    agentView?: AgentView | null;
    codePreviewState: CodePreviewUIState;
    closeCodePreview: () => void;
    closeCodeFile?: (filePath: string) => void;
    closeOtherCodeFiles?: (keepPath: string) => void;
    closeCodeFilesToTheRight?: (fromPath: string) => void;
    closeAllCodeFiles?: () => void;
    moveCodeFile?: (fromPath: string, toIndex: number) => void;
    toggleCodeFilePinned?: (filePath: string) => void;
    closeDocPreview: () => void;
    dismissAgentView?: (viewId: string | undefined, data?: Record<string, unknown>, options?: { force?: boolean }) => void | Promise<void>;
    lang: string;
    selectCodeFile: (filePath: string) => void;
    projectPath?: string;
    /** LaTeX paper workspace: list the task directory and offer a submission zip. */
    paperWorkspace?: boolean;
    workspaceRefreshToken?: number;
    workspaceResetOnRefresh?: boolean;
    openWorkspaceFile?: (file: CodeFile) => void;
    replaceWorkspaceFileContent?: (filePath: string, content: string) => void;
    submitAgentView?: (viewId: string | undefined, data: Record<string, unknown>) => void | Promise<void>;
    showCodePreview: boolean;
    showAgentView: boolean;
    showWorkflowPreview: boolean;
    /** Isolation conflict side panel (tabs with source when both active). */
    showConflict?: boolean;
    /** Live browser page inside this preview. The agent does not open a separate window. */
    showBrowserPreview?: boolean;
    browserStage?: AgentBrowserStageState | null;
    onBrowserSetHold?: (hold: boolean) => void;
    onBrowserInput?: (payload: string) => void;
    onBrowserConfirm?: (approve: boolean) => void;
    onBrowserSecret?: (secret: string, approve: boolean) => void | Promise<unknown>;
    onBrowserFinish?: (done: boolean) => void;
    onCloseBrowser?: () => void;
    conflictContent?: React.ReactNode;
    /** Remaining conflict count — shown as CF tab badge. */
    conflictCount?: number;
    onCloseConflict?: () => void;
    splitRatio: number;
    startPreviewResize: (startEvent?: MouseEvent | PointerEvent | number) => void;
    onToggleMaximize?: () => void;
    theme: Theme;
    workflowState: WorkflowUIState;
    cloudMode?: boolean;
    /** Bumped when the user previews a task result, so the file replaces the tree. */
    fileFocusNonce?: number;
    /** Bumped when the user asks for the directory tree. A newer value wins. */
    treeFocusNonce?: number;
    /** Explicit Repo Wiki navigation wins over agent/browser preview modes. */
    repoWikiFocusNonce?: number;
    onOpenRepoWikiPage?: (pagePath: string, anchor: string) => void;
    cloudWorkspaceName?: string;
    /** Task title used as the default name of a whole-workspace .tar.gz download. */
    cloudDownloadName?: string;
    /** Welcome/cover is up. The overlay sits above the body, so hide it without unmounting. */
    concealed?: boolean;
    /** Loopback pages of trusted running plugins that declared a UI. */
    pluginPages?: PluginPreviewPage[];
    /** Pending coding plan: renders approve/cancel above the plan markdown tab. */
    planApproval?: CodingPlanPreviewApproval | null;
}

type PreviewPaneMode = "workflow" | "code" | "agent" | "conflict" | "browser" | "plugin";

function PreviewCloseIcon() {
    return (
        <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="M4.25 4.25L11.75 11.75M11.75 4.25L4.25 11.75" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
        </svg>
    );
}

function PreviewModeIcon({ mode }: { mode: PreviewPaneMode }) {
    switch (mode) {
        case "workflow":
            return (
                <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <rect x="2.2" y="2.2" width="4.4" height="4.4" rx="1.1" stroke="currentColor" strokeWidth="1.35" />
                    <rect x="9.4" y="9.4" width="4.4" height="4.4" rx="1.1" stroke="currentColor" strokeWidth="1.35" />
                    <path d="M6.6 4.4H9.6C10.7 4.4 11.6 5.3 11.6 6.4V9.4" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" />
                </svg>
            );
        case "browser":
            return (
                <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <circle cx="8" cy="8" r="5.75" stroke="currentColor" strokeWidth="1.35" />
                    <ellipse cx="8" cy="8" rx="2.6" ry="5.75" stroke="currentColor" strokeWidth="1.2" />
                    <path d="M2.5 8H13.5" stroke="currentColor" strokeWidth="1.2" />
                </svg>
            );
        case "agent":
            return (
                <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <rect x="2.5" y="4" width="11" height="8.5" rx="2.2" stroke="currentColor" strokeWidth="1.35" />
                    <circle cx="6.2" cy="8.2" r="1" fill="currentColor" />
                    <circle cx="9.8" cy="8.2" r="1" fill="currentColor" />
                    <path d="M8 2V4" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" />
                </svg>
            );
        case "conflict":
            return (
                <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <path d="M8 2.4L13.8 12.6H2.2L8 2.4Z" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
                    <path d="M8 6.4V9.2" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
                    <circle cx="8" cy="11.1" r="0.75" fill="currentColor" />
                </svg>
            );
        case "plugin":
            return (
                <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <path d="M6.2 2.5H9.8V4.6H12.4C13 4.6 13.5 5.1 13.5 5.7V8.2H11.6C10.9 8.2 10.4 8.7 10.4 9.4C10.4 10.1 10.9 10.6 11.6 10.6H13.5V12.4C13.5 13 13 13.5 12.4 13.5H3.6C3 13.5 2.5 13 2.5 12.4V5.7C2.5 5.1 3 4.6 3.6 4.6H6.2V2.5Z" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
                </svg>
            );
        case "code":
        default:
            return (
                <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <path d="M5.6 4.6L2.4 8L5.6 11.4M10.4 4.6L13.6 8L10.4 11.4M8.9 3.4L7.1 12.6" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
                </svg>
            );
    }
}

function previewTabTooltip(mode: PreviewPaneMode, lang: string, cloudMode = false): string {
    if (mode === "workflow") {
        return (chromeText(lang, "Progress", "\u6d41\u7a0b/\u8fdb\u5ea6"));
    }
    if (mode === "browser") {
        return (chromeText(lang, "Browser", "\u6d4f\u89c8\u5668"));
    }
    if (mode === "agent") {
        return (chromeText(lang, "Agent Task", "\u667a\u80fd\u4f53\u4efb\u52a1"));
    }
    if (mode === "conflict") {
        return (chromeText(lang, "Conflicts", "\u51b2\u7a81"));
    }
    if (mode === "plugin") {
        return (chromeText(lang, "Plugin", "\u63d2\u4ef6"));
    }
    return cloudMode
        ? ((chromeText(lang, "Cloud files", "\u4e91\u7aef\u6587\u4ef6")))
        : ((chromeText(lang, "Source", "\u6e90\u7801\u67e5\u770b")));
}

/** Neutral preview chrome. Keep these out of the assistant scheme's blue-tinted divider. */
export const PREVIEW_SURFACE_FRAME = {
    lightBorder: LIGHT_EDITOR_CHROME_BORDER,
    darkBorder: "rgba(255, 255, 255, 0.11)",
    lightBorderActive: "#cbd5e1",
    darkBorderActive: "rgba(255, 255, 255, 0.24)",
} as const;

function previewChromeIsDark(theme: Theme): boolean {
    return markdownPreviewIsDark(theme.bg, theme.isDark);
}

function previewSurfaceVars(theme: Theme, codeTheme: CodePreviewTheme): React.CSSProperties {
    const dark = previewChromeIsDark(theme);
    return {
        "--mc-preview-pane-bg": codeTheme.tabBg,
        "--mc-preview-surface-bg": codeTheme.bg,
        "--mc-preview-surface-border": dark ? PREVIEW_SURFACE_FRAME.darkBorder : PREVIEW_SURFACE_FRAME.lightBorder,
        "--mc-preview-surface-border-active": dark
            ? PREVIEW_SURFACE_FRAME.darkBorderActive
            : PREVIEW_SURFACE_FRAME.lightBorderActive,
        "--mc-preview-surface-shadow": dark
            ? "0 2px 6px rgba(0, 0, 0, 0.36), 0 16px 36px -12px rgba(0, 0, 0, 0.52)"
            : "0 1px 3px rgba(15, 23, 42, 0.05), 0 14px 32px -12px rgba(15, 23, 42, 0.12)",
    } as React.CSSProperties;
}

/** Flush-right overlay surface: rounded corners only on the exposed left edge. */
const overlaySurfaceStyle: React.CSSProperties = {
    borderRadius: "12px 0 0 12px",
    borderRight: "none",
};

function previewRailStyle(theme: Theme): React.CSSProperties {
    const dark = previewChromeIsDark(theme);
    return {
        display: "flex",
        flexDirection: "column",
        alignItems: "center",
        padding: "7px 4px",
        borderLeft: `1px solid ${dark ? PREVIEW_SURFACE_FRAME.darkBorder : PREVIEW_SURFACE_FRAME.lightBorder}`,
        background: "var(--mc-preview-pane-bg, #f7f8fa)",
        flexShrink: 0,
        width: "36px",
        ["--cpp-hover-bg" as string]: dark ? "rgba(255, 255, 255, 0.08)" : "rgba(15, 23, 42, 0.06)",
    };
}

function previewCloseButtonStyle(theme: Theme, extra?: React.CSSProperties): React.CSSProperties {
    return {
        width: "28px",
        height: "28px",
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        border: "none",
        cursor: "pointer",
        fontSize: "14px",
        padding: 0,
        borderRadius: "7px",
        color: theme.textMuted,
        lineHeight: 1,
        transition: "background 120ms ease, color 120ms ease",
        ...extra,
    };
}

/**
 * Vertical tab rail on the right edge of the preview pane.
 * Contains mode tabs + close button.
 */
function PreviewTabRail({
    activeMode,
    availableModes,
    lang,
    onClose,
    onSelectMode,
    theme,
    conflictCount = 0,
    cloudMode = false,
}: {
    activeMode: PreviewPaneMode;
    availableModes: PreviewPaneMode[];
    lang: string;
    onClose: () => void;
    onSelectMode: (mode: PreviewPaneMode) => void;
    theme: Theme;
    conflictCount?: number;
    cloudMode?: boolean;
}) {
    const tabRefs = useRef<Partial<Record<PreviewPaneMode, HTMLButtonElement>>>({});
    const selectMode = (mode: PreviewPaneMode, focusTab = false) => {
        onSelectMode(mode);
        if (focusTab) {
            requestAnimationFrame(() => tabRefs.current[mode]?.focus());
        }
    };
    const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
        if (event.key === "Home") {
            event.preventDefault();
            selectMode(availableModes[0], true);
            return;
        }
        if (event.key === "End") {
            event.preventDefault();
            selectMode(availableModes[availableModes.length - 1], true);
            return;
        }
        if (event.key === "ArrowUp" || event.key === "ArrowDown" || event.key === "ArrowLeft" || event.key === "ArrowRight") {
            event.preventDefault();
            const currentIndex = availableModes.indexOf(activeMode);
            const offset = event.key === "ArrowDown" || event.key === "ArrowRight" ? 1 : -1;
            const nextMode = availableModes[(currentIndex + offset + availableModes.length) % availableModes.length];
            selectMode(nextMode, true);
        }
    };
    return (
        <div
            className="mc-assistant-preview-mode-tabs"
            data-testid="assistant-preview-mode-tabs"
            style={{ ...previewRailStyle(theme), gap: "6px" }}
        >
            <button
                type="button"
                className="cpp-icon-btn"
                onClick={onClose}
                style={previewCloseButtonStyle(theme, { marginBottom: "2px" })}
                title={(chromeText(lang, "Close preview", "\u5173\u95ed\u9884\u89c8"))}
                aria-label={(chromeText(lang, "Close preview", "\u5173\u95ed\u9884\u89c8"))}
            >
                <PreviewCloseIcon />
            </button>
            <div
                aria-hidden="true"
                style={{
                    width: "18px",
                    height: "1px",
                    background: "var(--mc-preview-surface-border, #e6e8ec)",
                    marginBottom: "2px",
                    flexShrink: 0,
                }}
            />
            <div
                role="tablist"
                aria-orientation="vertical"
                aria-label={(chromeText(lang, "Preview mode", "\u9884\u89c8\u6a21\u5f0f"))}
                onKeyDown={handleKeyDown}
                className="appn-mode-tabs"
            >
            {availableModes.map((mode) => {
                const active = activeMode === mode;
                const badge = mode === "conflict" && conflictCount > 0 ? (conflictCount > 9 ? "9+" : String(conflictCount)) : "";
                const label = badge
                    ? `${previewTabTooltip(mode, lang, cloudMode)} (${conflictCount})`
                    : previewTabTooltip(mode, lang, cloudMode);
                return (
                    <button
                        key={mode}
                        type="button"
                        role="tab"
                        className="cpp-icon-btn"
                        id={`assistant-preview-tab-${mode}`}
                        data-testid={mode === "conflict" ? "assistant-preview-tab-conflict" : mode === "plugin" ? "assistant-preview-tab-plugin" : undefined}
                        ref={(node) => {
                            if (node) tabRefs.current[mode] = node;
                            else delete tabRefs.current[mode];
                        }}
                        aria-selected={active}
                        aria-controls={`assistant-preview-panel-${mode}`}
                        tabIndex={active ? 0 : -1}
                        onClick={() => selectMode(mode)}
                        style={{
                            position: "relative",
                            width: "28px",
                            height: "28px",
                            display: "flex",
                            alignItems: "center",
                            justifyContent: "center",
                            border: `1px solid ${active ? (mode === "conflict" ? theme.errorBorder : "var(--mc-preview-surface-border, #e6e8ec)") : "transparent"}`,
                            background: active
                                ? (mode === "conflict"
                                    ? theme.errorBg
                                    : "var(--mc-preview-surface-bg, #fff)")
                                : undefined,
                            color: active ? (mode === "conflict" ? theme.errorText : theme.btnColor) : theme.textMuted,
                            borderRadius: "7px",
                            boxShadow: active ? "0 1px 2px rgba(15, 23, 42, 0.06)" : undefined,
                            cursor: "pointer",
                            fontSize: "9px",
                            fontWeight: 700,
                            letterSpacing: "0.02em",
                            lineHeight: 1,
                            padding: 0,
                            transition: "background 120ms ease, color 120ms ease, border-color 120ms ease, box-shadow 120ms ease",
                        }}
                        title={label}
                        aria-label={label}
                    >
                        <PreviewModeIcon mode={mode} />
                        {badge ? (
                            <span
                                data-testid="assistant-preview-conflict-badge"
                                style={{
                                    position: "absolute",
                                    top: -3,
                                    right: -3,
                                    minWidth: 12,
                                    height: 12,
                                    padding: "0 3px",
                                    borderRadius: 999,
                                    background: theme.errorText,
                                    color: maximumContrastInkOnFill(theme.errorText),
                                    fontSize: 8,
                                    lineHeight: "12px",
                                    textAlign: "center",
                                    fontWeight: 700,
                                }}
                            >
                                {badge}
                            </span>
                        ) : null}
                    </button>
                );
            })}
            </div>
        </div>
    );
}

function AssistantPreviewPaneImpl({
    agentView,
    codePreviewState,
    closeCodePreview,
    closeCodeFile,
    closeOtherCodeFiles,
    closeCodeFilesToTheRight,
    closeAllCodeFiles,
    moveCodeFile,
    toggleCodeFilePinned,
    closeDocPreview,
    dismissAgentView,
    lang,
    selectCodeFile,
    projectPath,
    paperWorkspace = false,
    workspaceRefreshToken,
    workspaceResetOnRefresh = false,
    openWorkspaceFile,
    replaceWorkspaceFileContent,
    submitAgentView,
    showCodePreview,
    showAgentView,
    showWorkflowPreview,
    showConflict = false,
    showBrowserPreview = false,
    browserStage = null,
    onBrowserSetHold,
    onBrowserInput,
    onBrowserConfirm,
    onBrowserSecret,
    onBrowserFinish,
    onCloseBrowser,
    conflictContent = null,
    conflictCount = 0,
    onCloseConflict,
    splitRatio,
    startPreviewResize,
    onToggleMaximize,
    theme,
    workflowState,
    cloudMode = false,
    fileFocusNonce = 0,
    treeFocusNonce = 0,
    repoWikiFocusNonce = 0,
    onOpenRepoWikiPage,
    cloudWorkspaceName,
    cloudDownloadName = '',
    concealed = false,
    pluginPages = [],
    planApproval = null,
}: AssistantPreviewPaneProps) {
    const [activeMode, setActiveMode] = useState<PreviewPaneMode>("workflow");
    const [pluginHidden, setPluginHidden] = useState(false);
    const [pluginName, setPluginName] = useState("");
    useEffect(() => {
        const onOpen = (event: Event) => {
            const name = String((event as CustomEvent<string>).detail || "");
            setPluginHidden(false);
            if (name) setPluginName(name);
            setActiveMode("plugin");
        };
        window.addEventListener(OPEN_PLUGIN_PREVIEW_EVENT, onOpen);
        return () => window.removeEventListener(OPEN_PLUGIN_PREVIEW_EVENT, onOpen);
    }, []);
    const visiblePluginPages = cloudMode || pluginHidden ? [] : pluginPages;
    const previousShowCodeRef = useRef(showCodePreview);
    const previousShowWorkflowRef = useRef(showWorkflowPreview);
    const previousShowAgentRef = useRef(showAgentView);
    const previousShowConflictRef = useRef(showConflict);
    const previousShowBrowserRef = useRef(showBrowserPreview);
    const previousFileFocusRef = useRef(0);
    const previousRepoWikiFocusRef = useRef(0);

    useEffect(() => {
        const codeOpened = showCodePreview && !previousShowCodeRef.current;
        const workflowOpened = showWorkflowPreview && !previousShowWorkflowRef.current;
        const agentOpened = showAgentView && !previousShowAgentRef.current;
        const conflictOpened = showConflict && !previousShowConflictRef.current;
        const browserOpened = showBrowserPreview && !previousShowBrowserRef.current;
        previousShowCodeRef.current = showCodePreview;
        previousShowWorkflowRef.current = showWorkflowPreview;
        previousShowAgentRef.current = showAgentView;
        previousShowConflictRef.current = showConflict;
        previousShowBrowserRef.current = showBrowserPreview;

        // Prefer newly opened conflict tab so three-way is immediately visible.
        if (conflictOpened) {
            setActiveMode("conflict");
            return;
        }
        // A browser session, login, or captcha needs the page in front.
        if (browserOpened) {
            setActiveMode("browser");
            return;
        }
        // Prefer a newly opened agent form over code/workflow: forms need user input
        // and were previously skipped whenever source/workflow tabs were already active
        // (common on coding workflows where source preview is allowed).
        if (agentOpened) {
            setActiveMode("agent");
            return;
        }
        if (!showWorkflowPreview && !showAgentView && !showConflict && !showBrowserPreview && showCodePreview) {
            setActiveMode("code");
            return;
        }
        if (showWorkflowPreview && !showCodePreview && !showAgentView && !showConflict && !showBrowserPreview) {
            setActiveMode("workflow");
            return;
        }
        if (showAgentView && !showWorkflowPreview && !showCodePreview && !showConflict && !showBrowserPreview) {
            setActiveMode("agent");
            return;
        }
        if (showConflict && !showWorkflowPreview && !showCodePreview && !showAgentView && !showBrowserPreview) {
            setActiveMode("conflict");
            return;
        }
        if (showBrowserPreview && !showWorkflowPreview && !showCodePreview && !showAgentView && !showConflict) {
            setActiveMode("browser");
            return;
        }
        // Keep an open agent form in front while source files stream in; user can
        // still switch to SRC manually. Without this, codeOpened steals focus mid-form.
        if (codeOpened && !showAgentView && !showBrowserPreview) {
            setActiveMode("code");
            return;
        }
        if (workflowOpened && !showAgentView && !showBrowserPreview) {
            setActiveMode("workflow");
            return;
        }
    }, [showAgentView, showCodePreview, showWorkflowPreview, showConflict, showBrowserPreview]);

    useEffect(() => {
        if (repoWikiFocusNonce > previousRepoWikiFocusRef.current) {
            previousRepoWikiFocusRef.current = repoWikiFocusNonce;
            if (showCodePreview) setActiveMode("code");
        }
    }, [repoWikiFocusNonce, showCodePreview]);

    // A file the agent just created or modified must land on the file body,
    // even when the workflow progress tab was already in front.
    useEffect(() => {
        const fileFocused = fileFocusNonce > previousFileFocusRef.current;
        previousFileFocusRef.current = fileFocusNonce;
        if (!fileFocused || !showCodePreview || showAgentView || showConflict || showBrowserPreview) return;
        setActiveMode("code");
    }, [fileFocusNonce, showAgentView, showCodePreview, showConflict, showBrowserPreview]);

    const docPreviewTheme = useMemo(() => ({
        isDark: theme.isDark === true,
        bg: theme.bg,
        text: theme.text,
        textMuted: theme.textMuted,
        border: theme.divider,
        headerBg: theme.titleBarBg,
        accentColor: theme.btnColor,
        // The prose below is recoloured to greyscale; a diagram is an app
        // artefact, so it keeps the accent of the panel it lives in.
        diagramAccent: mermaidAccentHex(theme),
        accentBg: `color-mix(in srgb, ${theme.btnColor} ${theme.isDark ? 12 : 8}%, ${theme.fieldBg})`,
        accentText: contrastingInkOnFill(theme.btnColor),
        successColor: theme.isDark ? "#7aa89a" : "#3f685b",
        successBg: `color-mix(in srgb, ${theme.isDark ? "#7aa89a" : "#3f685b"} ${theme.isDark ? 18 : 12}%, ${theme.fieldBg})`,
        successText: maximumContrastInkOnFill(theme.isDark ? "#7aa89a" : "#3f685b"),
        dangerColor: theme.errorText,
        dangerBg: theme.errorBg,
        dangerText: maximumContrastInkOnFill(theme.errorText),
        codeBg: theme.codeBg,
        codeText: theme.codeText,
        codeBlockBg: theme.codeBlockBg,
        codeBlockBorder: theme.codeBlockBorder,
        headingColor: theme.headingColor,
        linkColor: theme.linkColor,
        quoteBorder: theme.quoteBorder,
        quoteText: theme.quoteText,
        quoteBg: `color-mix(in srgb, ${theme.quoteBorder} ${theme.isDark ? 14 : 10}%, ${theme.fieldBg})`,
    }), [theme]);

    const codeTheme = useMemo(() => createCodePreviewTheme(theme), [theme]);
    const activeCodeFile = codePreviewState.files.get(codePreviewState.activeFilePath);
    const planApprovalBar = planApproval && activeCodeFile?.planDocument ? (
        <CodingPlanPreviewApprovalBar
            lang={lang}
            theme={theme}
            codeTheme={codeTheme}
            ready={planApproval.ready}
            countdownSecs={planApproval.countdownSecs ?? null}
            onApprove={planApproval.onApprove}
            onCancel={planApproval.onCancel}
        />
    ) : null;

    // AgentTaskPanel is now integrated into the tab system (no longer exclusive)
    // Determine which modes are available
    const availableModes: PreviewPaneMode[] = [];
    if (showConflict && conflictContent) availableModes.push("conflict");
    if (showBrowserPreview && browserStage) availableModes.push("browser");
    if (showAgentView && agentView) availableModes.push("agent");
    if (showWorkflowPreview) availableModes.push("workflow");
    if (showCodePreview) availableModes.push("code");
    if (visiblePluginPages.length > 0) availableModes.push("plugin");
    const anyOpen = availableModes.length > 0;

    // Ensure activeMode is valid
    const effectiveMode = anyOpen
        ? (availableModes.includes(activeMode) ? activeMode : availableModes[0])
        : activeMode;

    // Overlay lifecycle: the parent keeps us mounted after the first open, so a
    // close only flips the show flags — we keep the last content on screen while
    // the panel slides back out, then drop the DOM.
    const { present, entered, closing, settled, slideMs } = usePreviewSlideLifecycle(anyOpen);
    const lastOpenRef = useRef<{ body: React.ReactNode; mode: PreviewPaneMode; widthFraction: number } | null>(null);
    // Expanded = pane covers the full window width; resets whenever the last
    // preview surface closes so the next open starts at the split width.
    const [previewExpanded, setPreviewExpanded] = useState(false);
    useEffect(() => {
        if (!anyOpen) setPreviewExpanded(false);
    }, [anyOpen]);

    const handleBackdropClose = useCallback(() => {
        // Agent forms keep their own dismiss flow; a misclick must not drop one.
        if (showCodePreview) closeCodePreview();
        if (showWorkflowPreview) closeDocPreview();
        if (showConflict) onCloseConflict?.();
        if (showBrowserPreview) onCloseBrowser?.();
    }, [showCodePreview, showWorkflowPreview, showConflict, showBrowserPreview, closeCodePreview, closeDocPreview, onCloseConflict, onCloseBrowser]);
    const { backdropProps } = useSafeBackdropDismiss(handleBackdropClose);

    // Freeze the width during slide-out: the parent resets splitRatio to 1 as
    // soon as the last surface closes, which would visibly shrink the panel
    // mid-animation.
    const liveFraction = previewExpanded ? 1 : Math.max(0.2, 1 - splitRatio);
    const widthFraction = anyOpen ? liveFraction : (lastOpenRef.current?.widthFraction ?? liveFraction);

    const paneStyle: React.CSSProperties = {
        position: "absolute",
        top: 0,
        right: 0,
        bottom: 0,
        width: `${Math.round(widthFraction * 100)}%`,
        maxWidth: "100%",
        height: "100%",
        display: "flex",
        flexDirection: "row",
        padding: 0,
        background: "transparent",
        zIndex: 40,
        transform: settled ? "none" : (entered && !closing ? "translateX(0)" : "translateX(105%)"),
        transition: settled ? "none" : `transform ${slideMs}ms ease`,
    };

    const handleClose = () => {
        // Close the active tab's surface first when multiple modes are open.
        if (effectiveMode === "conflict") {
            onCloseConflict?.();
            return;
        }
        if (effectiveMode === "browser") {
            onCloseBrowser?.();
            return;
        }
        if (effectiveMode === "plugin") {
            setPluginHidden(true);
            return;
        }
        if (effectiveMode === "code") {
            closeCodePreview();
            return;
        }
        if (effectiveMode === "workflow") {
            closeDocPreview();
            return;
        }
        // Close all non-agent preview modes. Agent is closed via its own dismiss.
        if (showWorkflowPreview) closeDocPreview();
        if (showCodePreview) closeCodePreview();
        if (showConflict) onCloseConflict?.();
    };

    // Agent-only: no tab rail needed, render standalone
    let openBody: React.ReactNode = null;
    if (anyOpen && availableModes.length === 1 && availableModes[0] === "agent") {
        openBody = (
            <div className="mc-assistant-preview-surface mc-assistant-preview-surface--agent" style={overlaySurfaceStyle}>
                <AgentTaskPanel
                    view={agentView!}
                    onDismiss={dismissAgentView}
                    onResizeStart={startPreviewResize}
                    splitRatio={splitRatio}
                    onToggleMaximize={onToggleMaximize}
                    onSubmit={submitAgentView}
                    theme={theme}
                    lang={lang}
                />
            </div>
        );
    } else if (anyOpen) {
        openBody = (
            <div className="mc-assistant-preview-surface" style={overlaySurfaceStyle}>
            {/* ── Drag handle for resizing (hidden while expanded to full width) ── */}
            {!previewExpanded && (
            <div
                className="mc-assistant-preview-resize-handle"
                data-testid="assistant-preview-resize-handle"
                role="separator"
                aria-orientation="vertical"
                aria-label={(chromeText(lang, "Resize preview panel", "调整预览面板宽度"))}
                aria-valuemin={20}
                aria-valuemax={80}
                aria-valuenow={Math.round(splitRatio * 100)}
                tabIndex={0}
                onPointerDown={(e) => {
                    e.preventDefault();
                    // Pointer dragging cancels the browser's default focus step;
                    // keep the handle focused so Arrow/Home/End resizing remains
                    // available immediately after a mouse or touch drag starts.
                    e.currentTarget.focus({ preventScroll: true });
                    e.currentTarget.setPointerCapture?.(e.pointerId);
                    startPreviewResize(e.nativeEvent);
                }}
                onPointerUp={(e) => {
                    if (e.currentTarget.hasPointerCapture?.(e.pointerId)) e.currentTarget.releasePointerCapture?.(e.pointerId);
                }}
                onKeyDown={(e) => {
                    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight" && e.key !== "Home" && e.key !== "End") return;
                    e.preventDefault();
                    const delta = e.key === "ArrowLeft" ? -0.02 : e.key === "ArrowRight" ? 0.02 : 0;
                    const nextRatio = e.key === "Home" ? 0.2 : e.key === "End" ? 0.8 : Math.max(0.2, Math.min(0.8, splitRatio + delta));
                    startPreviewResize(nextRatio);
                }}
                style={{
                    position: "absolute",
                    // Keep most of the hit target inside the rounded preview
                    // surface. The surface clips overflow, so a -10px offset
                    // would leave only half of the drag zone reachable.
                    left: "-4px",
                    top: 0,
                    bottom: 0,
                    width: "24px",
                    cursor: "col-resize",
                    background: "transparent",
                    zIndex: 20,
                    touchAction: "none",
                    userSelect: "none",
                    WebkitAppRegion: "no-drag",
                    "--wails-draggable": "no-drag",
                    pointerEvents: "auto",
                } as any}
            />
            )}
            {/* ── Content area ──
                Conflict panel stays mounted (hidden) when switching to SRC so scroll / draft state
                and Esc-focus scoping survive tab switches. */}
            <div
                className="mc-assistant-preview-content appn-content"
                id={`assistant-preview-panel-${effectiveMode}`}
                role="tabpanel"
                aria-labelledby={`assistant-preview-tab-${effectiveMode}`}
            >
                {showConflict && conflictContent ? (
                    <div
                        data-testid="assistant-preview-conflict-slot"
                        style={{
                            display: effectiveMode === "conflict" ? "flex" : "none",
                            flexDirection: "column",
                            height: "100%",
                            minHeight: 0,
                        }}
                        // Keep mounted for scroll/draft; hide from a11y + Esc ownership when not active.
                        aria-hidden={effectiveMode === "conflict" ? undefined : true}
                    >
                        {conflictContent}
                    </div>
                ) : null}
                {effectiveMode === "plugin" && visiblePluginPages.length > 0 ? (
                    <PluginPreviewBody pages={visiblePluginPages} activeName={pluginName} onSelect={setPluginName} themeMode={markdownPreviewIsDark(theme.bg, theme.isDark) ? "dark" : "light"} />
                ) : effectiveMode === "browser" && browserStage ? (
                    <AgentBrowserStage
                        state={browserStage}
                        lang={lang}
                        onSetHold={onBrowserSetHold}
                        onInput={onBrowserInput}
                        onConfirm={onBrowserConfirm}
                        onSecret={onBrowserSecret}
                        onFinish={onBrowserFinish}
                    />
                ) : effectiveMode === "agent" && agentView ? (
                    <AgentTaskPanel
                        view={agentView}
                        onDismiss={dismissAgentView}
                        onResizeStart={startPreviewResize}
                        onToggleMaximize={onToggleMaximize}
                        onSubmit={submitAgentView}
                        splitRatio={splitRatio}
                        theme={theme}
                        lang={lang}
                    />
                ) : effectiveMode === "workflow" ? (
                    <WorkflowDocPreview
                        phaseDocuments={workflowState.phaseDocuments}
                        currentPhaseID={workflowState.currentPhaseID}
                        latestDocumentPhaseID={workflowState.latestDocumentPhaseID}
                        phases={workflowState.phases}
                        workflowType={workflowState.workflowType}
                        gateResults={workflowState.gateResults}
                        lang={lang}
                        theme={docPreviewTheme}
                    />
                ) : effectiveMode === "code" || (effectiveMode !== "conflict" && showCodePreview) ? (
                    <Suspense fallback={null}>
                    <CodePreviewPanel
                        files={codePreviewState.files}
                        activeFilePath={codePreviewState.activeFilePath}
                        pinnedPaths={codePreviewState.pinnedPaths}
                        mruOrder={codePreviewState.mruOrder}
                        onSelectFile={selectCodeFile}
                        projectPath={projectPath}
                        paperWorkspace={paperWorkspace}
                        workspaceRefreshToken={workspaceRefreshToken}
                        workspaceResetOnRefresh={workspaceResetOnRefresh}
                        onOpenWorkspaceFile={openWorkspaceFile}
                        onReplaceWorkspaceFileContent={replaceWorkspaceFileContent}
                        onCloseFile={closeCodeFile}
                        onCloseOtherFiles={closeOtherCodeFiles}
                        onCloseFilesToTheRight={closeCodeFilesToTheRight}
                        onCloseAllFiles={closeAllCodeFiles}
                        onMoveFile={moveCodeFile}
                        onTogglePinFile={toggleCodeFilePinned}
                        onClose={closeCodePreview}
                        onToggleMaximize={onToggleMaximize}
                        cloudMode={cloudMode}
                        cloudWorkspaceName={cloudWorkspaceName}
                        cloudDownloadName={cloudDownloadName}
                        fileFocusNonce={fileFocusNonce}
                        treeFocusNonce={treeFocusNonce}
                        onOpenRepoWikiPage={onOpenRepoWikiPage}
                        planApprovalBar={planApprovalBar}
                        hideHeaderClose={availableModes.length > 1}
                        previewExpanded={previewExpanded}
                        onTogglePreviewExpand={() => setPreviewExpanded(v => !v)}
                        theme={codeTheme}
                        lang={lang}
                    />
                    </Suspense>
                ) : null}
            </div>
            {/* ── Vertical tab rail on right edge ── */}
            {availableModes.length > 1 && (
                <PreviewTabRail
                    activeMode={effectiveMode}
                    availableModes={availableModes}
                    lang={lang}
                    onClose={handleClose}
                    onSelectMode={setActiveMode}
                    theme={theme}
                    conflictCount={conflictCount}
                    cloudMode={cloudMode}
                />
            )}
            {/* ── Close button when only one mode (non-code modes that lack a header close) ── */}
            {availableModes.length === 1 && effectiveMode !== "code" && (
                <div className="mc-assistant-preview-mode-tabs mc-assistant-preview-mode-tabs--single" style={previewRailStyle(theme)}>
                    <button
                        type="button"
                        className="cpp-icon-btn"
                        onClick={handleClose}
                        style={previewCloseButtonStyle(theme)}
                        title={(chromeText(lang, "Close preview", "\u5173\u95ed\u9884\u89c8"))}
                        aria-label={(chromeText(lang, "Close preview", "\u5173\u95ed\u9884\u89c8"))}
                    >
                        <PreviewCloseIcon />
                    </button>
                </div>
            )}
            </div>
        );
    }
    // Cache the last open content in an effect (not during render — ref writes
    // during render can tear under concurrent rendering). The exit animation
    // replays the cached content after the show flags flip off.
    useEffect(() => {
        if (!anyOpen) return;
        lastOpenRef.current = { body: openBody, mode: effectiveMode, widthFraction: liveFraction };
    });
    const cached = lastOpenRef.current;
    if (!present || (!anyOpen && !cached)) return null;
    const renderedMode = anyOpen ? effectiveMode : cached!.mode;
    const renderedBody = anyOpen ? openBody : cached!.body;

    return (
        <>
            <div
                role="presentation"
                data-testid="assistant-preview-backdrop"
                style={{
                    position: "absolute",
                    inset: 0,
                    zIndex: 39,
                    background: "rgba(0, 0, 0, 0.45)",
                    opacity: entered && !closing ? 1 : 0,
                    transition: `opacity ${slideMs}ms ease`,
                    // Already invisible while sliding out — let clicks fall
                    // through to the chat instead of swallowing them.
                    pointerEvents: concealed || !(entered && !closing) ? "none" : "auto",
                    ...(concealed ? { display: "none" } : {}),
                }}
                {...backdropProps}
            />
            <div
                className="mc-assistant-preview-pane"
                data-preview-mode={renderedMode}
                style={{ ...paneStyle, ...previewSurfaceVars(theme, codeTheme), ...(concealed ? { display: "none" } : {}) }}
            >
                {renderedBody}
            </div>
        </>
    );
}

function PluginPreviewBody({
    pages,
    activeName,
    onSelect,
    themeMode,
}: {
    pages: PluginPreviewPage[];
    activeName: string;
    onSelect: (name: string) => void;
    themeMode?: "dark" | "light";
}) {
    const page = pages.find(item => item.name === activeName) || pages[0];
    const frameRef = useRef<HTMLIFrameElement | null>(null);
    const mode = themeMode || "light";

    const sendTheme = useCallback(() => {
        const win = frameRef.current?.contentWindow;
        if (!win || !page) return;
        try {
            // Sandboxed iframes without allow-same-origin have an opaque ("null") origin,
            // so targeting the exact loopback origin silently drops theme sync messages.
            win.postMessage({ type: "maclaw:theme", theme: mode }, "*");
        } catch {
            // ignore cross-origin race before iframe navigation settles
        }
    }, [mode, page]);

    useEffect(() => {
        sendTheme();
    }, [sendTheme]);

    useEffect(() => {
        if (!page) return;
        const onMessage = (event: MessageEvent) => {
            if (event.source !== frameRef.current?.contentWindow) return;
            const action = parsePluginBridgeMessage(event.origin, page.port, event.data);
            if (!action) return;
            if (action.type === "maclaw:copy") {
                void navigator.clipboard?.writeText?.(action.text)?.catch(() => {
                    // ignore clipboard permission errors in sandboxed webviews
                });
                return;
            }
            if (action.type === "maclaw:draft") {
                window.dispatchEvent(new CustomEvent(PLUGIN_DRAFT_PROMPT_EVENT, {
                    detail: { plugin: page.name, text: action.text },
                }));
            }
        };
        window.addEventListener("message", onMessage);
        return () => window.removeEventListener("message", onMessage);
    }, [page]);

    return (
        <div data-testid="plugin-preview" style={{ display: "flex", flexDirection: "column", height: "100%", minHeight: 0 }}>
            <div data-testid="plugin-preview-titles" style={{ display: "flex", gap: 6, padding: "6px 8px", flexShrink: 0 }}>
                {pages.map(item => (
                    <button
                        key={item.name}
                        type="button"
                        aria-pressed={item.name === page.name}
                        onClick={() => onSelect(item.name)}
                    >
                        {item.title}
                    </button>
                ))}
            </div>
            <iframe
                ref={frameRef}
                key={`${page.name}:${page.pid ?? 0}:${page.port}`}
                title={page.title}
                data-testid="plugin-preview-frame"
                src={pluginPreviewURL(page.port)}
                sandbox="allow-scripts allow-forms"
                referrerPolicy="no-referrer"
                onLoad={sendTheme}
                style={{ flex: 1, width: "100%", border: 0 }}
            />
        </div>
    );
}

export const AssistantPreviewPane = memo(AssistantPreviewPaneImpl);
