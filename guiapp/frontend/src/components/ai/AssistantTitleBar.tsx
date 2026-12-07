import { useSyncExternalStore, type MouseEvent } from "react";
import { ChooseFileCompanionFiles, LaunchFileCompanion, LoadConfig } from "../../../wailsjs/go/main/App";
import { BrowserOpenURL } from "../../../wailsjs/runtime";
import { buildHubCardStoreURL } from "../../utils/hubCredits";
import { windowDragHandleProps, type WindowDragStyle } from "../../utils/windowDrag";
import { chromeText } from "../../i18n/chromeText";
import { dotBase, getTitleBarToolButtonStyle, type Theme } from "./aiAssistantPanelTheme";
import { getWindowControlButtonStyle, hideWindowFromControlEvent, stopWindowControlEvent, toggleWindowOnce, windowHideLabel, windowMaximizeLabel } from "./aiAssistantControls";
import { VEAuthorizationRequestCenter } from "./VEAuthorizationDialog";
import { WindowCloseIcon, WindowMaximizeIcon, WindowRestoreIcon } from "../layout/WindowControlIcons";
import { SidebarToggleCluster, type SidebarTogglesState } from "../layout/SidebarToggleCluster";
import { AssistantUpdateNotice, type AssistantUpdatePayload } from "./AssistantUpdateNotice";
import { AssistantMobileDocsControl } from "./AssistantMobileDocsControl";
import { AssistantTitleBarNotifications } from "./AssistantTitleBarNotifications";
import { TitleBarToolIcon } from "./AssistantTitleBarIcons";
import { EVENT_OPEN_BUBAO_WORKBENCH, EVENT_OPEN_PROBLEM_REPORT } from "../../constants/events";
import { getPetSkinOption } from "../petSkins";
import { getBubaoUnreadCount, subscribeBubaoUnread } from "../layout/bubaoUnread";
import { NewTaskWizardRunningBanner } from "./NewTaskWizardRunningBanner";

type WailsDragStyle = WindowDragStyle;

type CardStoreConfig = {
    remote_email?: string;
    remote_hub_id?: string;
    remote_hub_url?: string;
    remote_hubcenter_url?: string;
    remote_mobile?: string;
    remote_tenant_id?: string;
    remote_tenant_name?: string;
    remote_user_id?: string;
    remote_viewer_token?: string;
};

export async function openCurrentTenantCardStore(loadConfig: () => Promise<CardStoreConfig> = LoadConfig, openURL: (url: string) => void = BrowserOpenURL) {
    try {
        const config = await loadConfig();
        const storeURL = buildHubCardStoreURL(config?.remote_hub_url, config?.remote_tenant_id, config?.remote_email, config?.remote_viewer_token, config?.remote_hubcenter_url, config?.remote_hub_id, undefined, config?.remote_tenant_name, config?.remote_user_id, config?.remote_mobile);
        if (storeURL) openURL(storeURL);
    } catch (error) {
        console.warn("[AIAssistantPanel] Failed to open card store", error);
    }
}

interface AssistantTitleBarProps {
    /** Whether this title bar belongs to the visible assistant surface. */
    active?: boolean;
    clearHistory: () => void;
    /** When true, the "New conversation" button is disabled to prevent clearing an in-progress session. */
    clearHistoryDisabled?: boolean;
    /** Suppress the notification bell — used on the execution view, which hosts its own bell in the task header. */
    hideNotifications?: boolean;
    /** Hide the bell button but keep the notification host mounted (the sidebar status row owns the visible bell). */
    bellHidden?: boolean;
    inline: boolean;
    lang: string;
    maximized: boolean;
    onClose: () => void;
    onHideWindow?: () => void;
    onDismissAppUpdate?: (latestVersion: string) => void;
    onOpenKnowledge?: () => void;
    onOpenAppReleaseNotes?: () => void;
    onOpenAppUpdate?: () => void;
    onOpenTutorial?: () => void;
    onToggleMaximize?: () => void;
    refreshNews: () => void;
    showMaximizeToggle: boolean;
    theme: Theme;
    themeMode: "light" | "dark";
    title: string;
    trialReflectEnabled: boolean;
    updateAvailable?: AssistantUpdatePayload | null;
    workflowActive?: boolean;
    /** Whether the right-side preview/code panel is currently open. */
    previewPanelOpen?: boolean;
    /** Keep the Preview toggle visible even when the panel is closed (cloud workspace). */
    previewAvailable?: boolean;
    /** Toggle the right-side preview panel open/closed during an active workflow. */
    onTogglePreviewPanel?: () => void;
    onSaveCurrentTask?: () => void;
    /** Shown only on expert conversation tabs: distill the session into an optimized expert. */
    onOptimizeExpert?: () => void;
    /** When true, the optimize button is disabled and shows an in-progress label. */
    optimizeExpertBusy?: boolean;
    /** Cover over a live conversation. Renders 返回当前对话 in the header, not on the home canvas. */
    onReturnToCoveredConversation?: () => void;
    /** Collapse/expand pair for the nav rail + task pane, rendered at the leading edge (inline only). */
    sidebarToggles?: SidebarTogglesState;
}
const stopMouse = (handler: () => void) => (e: MouseEvent) => {
    e.preventDefault();
    e.stopPropagation();
    handler();
};

async function chooseAndOpenFileCompanion() {
    try {
        const paths = await ChooseFileCompanionFiles();
        if (paths?.length) await LaunchFileCompanion(paths);
    } catch (error) {
        console.warn("[AIAssistantPanel] Failed to open file companion", error);
    }
}

export function AssistantTitleBar({ active = true, clearHistory, clearHistoryDisabled, hideNotifications, bellHidden, inline, lang, maximized, onClose, onDismissAppUpdate, onHideWindow, onOpenAppReleaseNotes, onOpenAppUpdate, onOpenKnowledge, onOpenTutorial, onOptimizeExpert, onReturnToCoveredConversation, onSaveCurrentTask, onToggleMaximize, onTogglePreviewPanel, optimizeExpertBusy, previewPanelOpen, previewAvailable, refreshNews, showMaximizeToggle, sidebarToggles, theme: t, themeMode, title, trialReflectEnabled, updateAvailable, workflowActive }: AssistantTitleBarProps) {
    // Keep title-bar state controls on the active shell palette in both schemes.
    const themeSuccess = "var(--theme-success, #11813a)";
    // 找布宝：任何任务界面的顶上都能把布宝叫过来。未读有几条，
    // 角标说几条 —— 用户不用先猜布宝有没有话说。
    const bubaoUnread = useSyncExternalStore(subscribeBubaoUnread, getBubaoUnreadCount, getBubaoUnreadCount);
    const bubaoLabel = bubaoUnread > 0
        ? chromeText(lang, "Bubao, " + bubaoUnread + " unread", "布宝，" + bubaoUnread + " 条未读", "布寶，" + bubaoUnread + " 條未讀")
        : chromeText(lang, "Bubao", "布宝", "布寶");
    const openBubao = () => { window.dispatchEvent(new CustomEvent(EVENT_OPEN_BUBAO_WORKBENCH)); };
    const rootStyle: WailsDragStyle = {
        display: "flex",
        alignItems: "center",
        justifyContent: "space-between",
        padding: inline ? "0 18px 0 24px" : "0 12px 0 10px",
        height: inline ? "72px" : "38px",
        background: t.titleBarBg,
        borderBottom: `1px solid ${t.titleBarBorder}`,
        flexShrink: 0,
        minWidth: 0,
        boxSizing: "border-box",
        gap: inline ? "14px" : "8px",
        position: "relative",
        zIndex: 30000,
        overflow: "visible",
        ...(inline ? { userSelect: "none" } : {}),
    };
    return (
        <>
        <div className="mc-ai-titlebar" data-testid="ai-title-bar" {...windowDragHandleProps(inline, rootStyle)} onDoubleClick={() => { if (inline) onToggleMaximize?.(); }}>
            <div data-testid="ai-titlebar-leading" style={{ display: "flex", alignItems: "center", gap: inline ? "12px" : "10px", minWidth: 0, flex: "1 1 auto" }}>
                {/* Restore-only: the collapse pair lives in the task pane's search
                    row; the header shows it just while the pane is collapsed. */}
                {inline && sidebarToggles?.paneCollapsed && <SidebarToggleCluster {...sidebarToggles} lang={lang} />}
                {inline && <>
                    <span className="mc-header-brand" data-testid="ai-titlebar-brand" aria-label="MaClaw">
                        <span className="mc-header-brand-mark" aria-hidden="true">
                            <svg viewBox="0 0 80 80" focusable="false">
                                <path d="M14 58V22l26 25 26-25v36" fill="none" stroke="currentColor" strokeWidth="10.5" strokeLinecap="round" strokeLinejoin="round" />
                            </svg>
                        </span>
                        <span>MaClaw</span>
                    </span>
                    <span className="mc-header-ready" data-testid="ai-titlebar-ready"><i aria-hidden="true" />{(chromeText(lang, "Ready", "准备就绪"))}</span>
                </>}
                {!inline && <div className="atb-win-controls"><span style={{ ...dotBase, background: t.closeBtnColor }} onClick={onClose} title={(chromeText(lang, "Close", "\u5173\u95ed"))} /></div>}
                <span data-testid="ai-titlebar-title" style={{ color: t.titleText, fontSize: "11px", fontWeight: 600, letterSpacing: "0.02em", fontFamily: "'Segoe UI', 'SF Pro Text', system-ui, sans-serif", flex: "0 1 auto", minWidth: 0, maxWidth: "240px", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", transform: "translateY(-0.5px)", ...(inline ? { display: "none" } : {}) }}>{title}</span>
                {trialReflectEnabled && <span style={{ fontSize: "10px", lineHeight: 1, padding: "3px 6px", borderRadius: "999px", background: t.fieldBg, color: t.promptColor, border: `1px solid ${t.titleBarBorder}`, flexShrink: 0 }}>{(chromeText(lang, "Trial+Reflect", "\u8bd5\u9519\u53cd\u601d"))}</span>}
                <div data-testid="ai-titlebar-primary-actions" className="atb-primary-actions">
                    {onSaveCurrentTask && <button className="ai-titlebar-tool save-task-btn" data-testid="save-current-task-btn" aria-label={chromeText(lang, "Save current conversation as task", "保存当前对话为任务", "保存目前對話為任務")} {...(inline ? { onMouseDown: stopMouse(onSaveCurrentTask) } : { onClick: onSaveCurrentTask })} style={{ display: "inline-flex", alignItems: "center", gap: "3px", padding: "2px 8px", borderRadius: "999px", fontSize: "10px", fontWeight: 600, lineHeight: 1, cursor: "pointer", userSelect: "none", border: `1px solid ${t.titleBarBorder}`, background: t.fieldBg, color: t.promptColor, transition: "all 150ms ease", flexShrink: 0, height: "20px", ["--ai-titlebar-tool-hover-bg" as any]: "rgba(148, 163, 184, 0.15)", ...(inline ? { "--wails-draggable": "no-drag" } as WailsDragStyle : {}) }} title={chromeText(lang, "Save current conversation as task", "保存当前对话为任务", "保存目前對話為任務")}><svg width="10" height="10" viewBox="0 0 24 24" aria-hidden="true" focusable="false" className="atb-btn-icon"><path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M6 4h10l2 2v14H6z" /><path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M9 4v6h6V4" /><path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M9 16h6" /></svg>{chromeText(lang, "Save as Task", "保存为任务", "保存為任務")}</button>}
                    {onOptimizeExpert && <button className="ai-titlebar-tool optimize-expert-btn" data-testid="optimize-expert-btn" disabled={!!optimizeExpertBusy} aria-label={chromeText(lang, "Distill this conversation into an optimized expert", "从当前对话提炼优化专家", "從目前對話提煉優化專家")} {...(inline ? { onMouseDown: optimizeExpertBusy ? undefined : stopMouse(onOptimizeExpert) } : { onClick: optimizeExpertBusy ? undefined : onOptimizeExpert })} style={{ display: "inline-flex", alignItems: "center", gap: "3px", padding: "2px 8px", borderRadius: "999px", fontSize: "10px", fontWeight: 600, lineHeight: 1, cursor: optimizeExpertBusy ? "wait" : "pointer", userSelect: "none", border: `1px solid ${t.titleBarBorder}`, background: t.fieldBg, color: t.promptColor, opacity: optimizeExpertBusy ? 0.6 : 1, transition: "all 150ms ease", flexShrink: 0, height: "20px", ["--ai-titlebar-tool-hover-bg" as any]: "rgba(148, 163, 184, 0.15)", ...(inline ? { "--wails-draggable": "no-drag" } as WailsDragStyle : {}) }} title={chromeText(lang, "Distill this conversation into an optimized expert", "从当前对话提炼优化专家", "從目前對話提煉優化專家")}><svg width="10" height="10" viewBox="0 0 24 24" aria-hidden="true" focusable="false" className="atb-btn-icon"><path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M12 3l1.9 4.8L18.5 9.5l-4.6 1.7L12 16l-1.9-4.8L5.5 9.5l4.6-1.7z" /><path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M18.5 15.5l.9 2.1 2.1.9-2.1.9-.9 2.1-.9-2.1-2.1-.9 2.1-.9z" /></svg>{optimizeExpertBusy ? chromeText(lang, "Optimizing…", "优化中…", "優化中…") : chromeText(lang, "Optimize Expert", "专家优化", "專家優化")}</button>}
                    {(workflowActive || previewPanelOpen || previewAvailable) && onTogglePreviewPanel && <button className="ai-titlebar-tool workflow-preview-toggle-btn" data-testid="workflow-preview-toggle-btn" role="switch" aria-checked={!!previewPanelOpen} aria-label={chromeText(lang, previewPanelOpen ? "Hide preview panel" : "Show preview panel", previewPanelOpen ? "隐藏预览面板" : "显示预览面板", previewPanelOpen ? "隱藏預覽面板" : "顯示預覽面板")} {...(inline ? { onMouseDown: stopMouse(onTogglePreviewPanel) } : { onClick: onTogglePreviewPanel })} style={{ display: "inline-flex", alignItems: "center", gap: "4px", padding: "2px 8px", borderRadius: "999px", fontSize: "10px", fontWeight: 600, lineHeight: 1, cursor: "pointer", userSelect: "none", border: previewPanelOpen ? `1px solid color-mix(in srgb, ${themeSuccess} 36%, transparent)` : `1px solid ${t.titleBarBorder}`, background: previewPanelOpen ? `color-mix(in srgb, ${themeSuccess} 12%, transparent)` : t.fieldBg, color: previewPanelOpen ? themeSuccess : t.promptColor, transition: "all 150ms ease", flexShrink: 0, height: "20px", ["--ai-titlebar-tool-hover-bg" as any]: previewPanelOpen ? `color-mix(in srgb, ${themeSuccess} 20%, transparent)` : "rgba(148, 163, 184, 0.15)", ...(inline ? { "--wails-draggable": "no-drag" } as WailsDragStyle : {}) }} title={chromeText(lang, previewPanelOpen ? "Hide preview panel" : "Show preview panel", previewPanelOpen ? "隐藏预览面板" : "显示预览面板", previewPanelOpen ? "隱藏預覽面板" : "顯示預覽面板")}><span aria-hidden="true" style={{ display: "inline-block", width: "6px", height: "6px", borderRadius: "50%", background: themeSuccess, opacity: previewPanelOpen ? 1 : 0.4, transition: "all 150ms ease" }} />{chromeText(lang, "Preview", "预览", "預覽")}</button>}
                </div>
            </div>
            {/* flexShrink:0: prefer ellipsizing the title over crushing window controls.
                Do not overflow:hidden tools — NotificationPanel / update menu are absolute. */}
            <div style={{ display: "flex", alignItems: "center", flexShrink: 0, paddingRight: inline ? 0 : 2, ...(inline ? { "--wails-draggable": "no-drag", position: "relative", zIndex: 30010 } satisfies WailsDragStyle : {}) }}>
                <div data-testid="ai-titlebar-tools-group" className="atb-tools-group">
                    <AssistantUpdateNotice variant="floating" inline={inline} lang={lang} onDismissAppUpdate={onDismissAppUpdate} onOpenAppReleaseNotes={onOpenAppReleaseNotes} onOpenAppUpdate={onOpenAppUpdate} theme={t} themeMode={themeMode} updateAvailable={updateAvailable} />
                    {hideNotifications ? null : <AssistantTitleBarNotifications active={active} inline={inline} bellHidden={bellHidden} lang={lang} theme={t} />}
                    <AssistantMobileDocsControl lang={lang} theme={t} inline={inline} />
                    <button className="ai-titlebar-tool" {...(inline ? { onMouseDown: stopMouse(() => { void openCurrentTenantCardStore(); }) } : { onClick: () => { void openCurrentTenantCardStore(); } })} style={getTitleBarToolButtonStyle(t)} title={chromeText(lang, "Buy service redemption cards", "\u8d2d\u4e70\u670d\u52a1\u5151\u6362\u5361")}><TitleBarToolIcon name="cart" /></button>
                    <VEAuthorizationRequestCenter theme={t} lang={lang} inline={inline} />
                    {onOpenKnowledge && <button className="ai-titlebar-tool" {...(inline ? { onMouseDown: stopMouse(onOpenKnowledge) } : { onClick: onOpenKnowledge })} style={getTitleBarToolButtonStyle(t)} title={(chromeText(lang, "Knowledge Base", "\u77e5\u8bc6\u5e93"))}><TitleBarToolIcon name="book" /></button>}
                    {onReturnToCoveredConversation ? <NewTaskWizardRunningBanner inline={inline} lang={lang} theme={t} onBack={onReturnToCoveredConversation} /> : null}
                    <button className="ai-titlebar-tool" data-testid="open-problem-report" aria-label={chromeText(lang, "Feature request or bug report", "新功能请求或Bug报告", "新功能請求或Bug報告")} {...(inline ? { onMouseDown: stopMouse(() => { window.dispatchEvent(new Event(EVENT_OPEN_PROBLEM_REPORT)); }) } : { onClick: () => { window.dispatchEvent(new Event(EVENT_OPEN_PROBLEM_REPORT)); } })} style={getTitleBarToolButtonStyle(t)} title={chromeText(lang, "Feature request or bug report", "新功能请求或Bug报告", "新功能請求或Bug報告")}><TitleBarToolIcon name="bug" /></button>
                    <button className="ai-titlebar-tool" data-testid="open-file-companion" aria-label={(chromeText(lang, "Open with companion", "用伴读打开"))} {...(inline ? { onMouseDown: stopMouse(() => { void chooseAndOpenFileCompanion(); }) } : { onClick: () => { void chooseAndOpenFileCompanion(); } })} style={{ ...getTitleBarToolButtonStyle(t), width: "auto", padding: "0 10px", gap: 6 }} title={(chromeText(lang, "Open with companion", "用伴读打开"))}><TitleBarToolIcon name="guide" /><span>{(chromeText(lang, "Open with companion", "用伴读打开"))}</span></button>
                    {onOpenTutorial && <button className="ai-titlebar-tool" {...(inline ? { onMouseDown: onOpenTutorial } : { onClick: onOpenTutorial })} style={getTitleBarToolButtonStyle(t)} title={(chromeText(lang, "Tutorial", "\u6559\u7a0b"))}><TitleBarToolIcon name="guide" /></button>}
                    <button className="ai-titlebar-tool" {...(inline ? { onMouseDown: refreshNews } : { onClick: refreshNews })} style={getTitleBarToolButtonStyle(t)} title={(chromeText(lang, "Refresh news", "\u5237\u65b0\u6d88\u606f"))}><TitleBarToolIcon name="refresh" /></button>
                    <button className="ai-titlebar-tool" disabled={!!clearHistoryDisabled} {...(inline ? { onMouseDown: clearHistoryDisabled ? undefined : clearHistory } : { onClick: clearHistoryDisabled ? undefined : clearHistory })} style={{ ...getTitleBarToolButtonStyle(t), ...(clearHistoryDisabled ? { opacity: 0.4, cursor: "not-allowed" } : {}) }} title={clearHistoryDisabled ? ((chromeText(lang, "Please wait for the current task to finish", "\u8bf7\u7b49\u5f85\u5f53\u524d\u4efb\u52a1\u5b8c\u6210"))) : ((chromeText(lang, "New conversation", "\u5f00\u59cb\u65b0\u5bf9\u8bdd")))}><TitleBarToolIcon name="eraser" /></button>
                    {/* 找布宝：带布宝彩色图标，和新建任务右侧那个是同一张。 */}
                    <button
                        className="ai-titlebar-tool"
                        data-testid="ai-titlebar-bubao"
                        data-unread={bubaoUnread > 0 ? "true" : "false"}
                        aria-label={bubaoLabel}
                        {...(inline ? { onMouseDown: stopMouse(openBubao) } : { onClick: openBubao })}
                        style={{ ...getTitleBarToolButtonStyle(t), position: "relative", padding: 0 }}
                        title={bubaoLabel}
                    >
                        <img
                            src={getPetSkinOption("ragdoll").image}
                            alt=""
                            style={{ display: "block", width: 20, height: 20, objectFit: "contain", pointerEvents: "none" }}
                        />
                        {bubaoUnread > 0 ? (
                            <span
                                aria-hidden="true"
                                style={{
                                    position: "absolute",
                                    top: -3,
                                    right: -3,
                                    minWidth: 14,
                                    height: 14,
                                    padding: "0 3px",
                                    borderRadius: 8,
                                    boxSizing: "border-box",
                                    background: "var(--theme-danger, #b74a4a)",
                                    color: "#fff",
                                    fontSize: 9,
                                    fontWeight: 600,
                                    lineHeight: "14px",
                                    textAlign: "center",
                                    pointerEvents: "none",
                                }}
                            >
                                {bubaoUnread > 9 ? "9+" : bubaoUnread}
                            </span>
                        ) : null}
                    </button>
                </div>
                <div data-testid="ai-titlebar-window-group" style={{ display: "flex", gap: "2px", alignItems: "center", flexShrink: 0, boxSizing: "border-box", marginLeft: inline ? "16px" : "12px", paddingLeft: inline ? "14px" : "12px", paddingTop: 1, borderLeft: `1px solid ${t.titleBarBorder}` }}>
                    {inline && onHideWindow && <button type="button" className="ai-window-control" onMouseDown={(event) => hideWindowFromControlEvent(event, onHideWindow)} onClick={(event) => hideWindowFromControlEvent(event, onHideWindow)} data-testid="ai-hide-toggle" aria-label={windowHideLabel(lang)} style={getWindowControlButtonStyle(t, "hide")} title={windowHideLabel(lang)}><WindowCloseIcon /></button>}
                    {showMaximizeToggle && <button type="button" className="ai-window-control" onClick={(e) => toggleWindowOnce(e, onToggleMaximize)} onDoubleClick={stopWindowControlEvent} data-testid="ai-maximize-toggle" aria-label={windowMaximizeLabel(lang, maximized)} style={getWindowControlButtonStyle(t, "fullscreen", maximized)} title={windowMaximizeLabel(lang, maximized)}>{maximized ? <WindowRestoreIcon /> : <WindowMaximizeIcon />}</button>}
                    {!inline && <button type="button" className="ai-window-control" onClick={onClose} style={{ ...getWindowControlButtonStyle(t, "hide"), color: t.closeBtnColor }} title={(chromeText(lang, "Close", "\u5173\u95ed"))}><WindowCloseIcon /></button>}
                </div>
            </div>
        </div>
        </>
    );
}
