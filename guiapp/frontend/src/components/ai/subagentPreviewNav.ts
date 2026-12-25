/**
 * Navigation bus for the coding-subagent preview tabs. The chip's hover
 * popover and the catalog view live deep inside the code-preview panel, but
 * opening a tab is the AIAssistantPanel's job (it owns the code-preview
 * state). A module event keeps that wiring off the panel's prop drill — the
 * same pattern openBotCapabilityManager uses for nav intents.
 */
const OPEN_SUBAGENT_PREVIEW_EVENT = "maclaw:open-subagent-preview";

export type OpenSubagentPreviewDetail = {
    projectPath: string;
    /** Empty opens the subagent list catalog tab. */
    childTaskID?: string;
    /** Human-readable subagent task title shown on the preview tab. */
    title?: string;
};

export function openSubagentPreviewTab(detail: OpenSubagentPreviewDetail): void {
    if (typeof window === "undefined") return;
    window.dispatchEvent(new CustomEvent(OPEN_SUBAGENT_PREVIEW_EVENT, { detail }));
}

export function onOpenSubagentPreview(handler: (detail: OpenSubagentPreviewDetail) => void): () => void {
    if (typeof window === "undefined") return () => {};
    const listener = (event: Event) => {
        const detail = (event as CustomEvent<OpenSubagentPreviewDetail>).detail;
        if (detail && typeof detail === "object") handler(detail);
    };
    window.addEventListener(OPEN_SUBAGENT_PREVIEW_EVENT, listener);
    return () => window.removeEventListener(OPEN_SUBAGENT_PREVIEW_EVENT, listener);
}
