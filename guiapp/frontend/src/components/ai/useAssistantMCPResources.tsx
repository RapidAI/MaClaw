import { useCallback, useState } from "react";
import type { AIAssistantMCPResourceRef } from "../remote/MCPManagementTypes";
import { MCPResourcePickerModal } from "./MCPResourcePickerModal";
import { MCPPromptPickerModal } from "./MCPPromptPickerModal";
import type { Theme } from "./aiAssistantPanelTheme";

export const EMPTY_PENDING_MCP_RESOURCES: AIAssistantMCPResourceRef[] = [];

interface UseAssistantMCPResourcesOptions {
    activeTabKey: string;
    onInsertExpandedPrompt: (expandedText: string) => void;
}

export function useAssistantMCPResources({
    activeTabKey,
    onInsertExpandedPrompt,
}: UseAssistantMCPResourcesOptions) {
    const [pendingMCPResourcesByTab, setPendingMCPResourcesByTab] = useState<Record<string, AIAssistantMCPResourceRef[]>>({});
    const [resourcePickerOpen, setResourcePickerOpen] = useState(false);
    const [promptPickerOpen, setPromptPickerOpen] = useState(false);

    const activeMCPResources = pendingMCPResourcesByTab[activeTabKey] || EMPTY_PENDING_MCP_RESOURCES;

    const addPendingMCPResource = useCallback((ref: AIAssistantMCPResourceRef) => {
        if (!ref.server_id || !ref.uri) return;
        setPendingMCPResourcesByTab(prev => {
            const list = prev[activeTabKey] || [];
            if (list.some(item => item.server_id === ref.server_id && item.uri === ref.uri)) return prev;
            return { ...prev, [activeTabKey]: [...list, ref] };
        });
    }, [activeTabKey]);

    const removePendingMCPResource = useCallback((serverId: string, uri: string) => {
        setPendingMCPResourcesByTab(prev => {
            const list = prev[activeTabKey] || [];
            const next = list.filter(item => !(item.server_id === serverId && item.uri === uri));
            if (next.length === list.length) return prev;
            return { ...prev, [activeTabKey]: next };
        });
    }, [activeTabKey]);

    const clearPendingMCPResources = useCallback(() => {
        setPendingMCPResourcesByTab(prev => {
            if (!(prev[activeTabKey]?.length)) return prev;
            const next = { ...prev };
            delete next[activeTabKey];
            return next;
        });
    }, [activeTabKey]);

    const handleApplyMCPPrompt = useCallback((expandedText: string, embeddedResources: AIAssistantMCPResourceRef[]) => {
        for (const res of embeddedResources) {
            addPendingMCPResource(res);
        }
        if (expandedText) {
            onInsertExpandedPrompt(expandedText);
        }
    }, [addPendingMCPResource, onInsertExpandedPrompt]);

    return {
        activeMCPResources,
        addPendingMCPResource,
        removePendingMCPResource,
        clearPendingMCPResources,
        resourcePickerOpen,
        promptPickerOpen,
        openResourcePicker: useCallback(() => setResourcePickerOpen(true), []),
        closeResourcePicker: useCallback(() => setResourcePickerOpen(false), []),
        openPromptPicker: useCallback(() => setPromptPickerOpen(true), []),
        closePromptPicker: useCallback(() => setPromptPickerOpen(false), []),
        handleApplyMCPPrompt,
    };
}

interface AssistantMCPPickersProps {
    active: boolean;
    lang: string;
    theme: Theme;
    themeMode: "light" | "dark";
    resourcePickerOpen: boolean;
    promptPickerOpen: boolean;
    onCloseResourcePicker: () => void;
    onClosePromptPicker: () => void;
    onSelectResource: (ref: AIAssistantMCPResourceRef) => void;
    onApplyPrompt: (expandedText: string, embeddedResources: AIAssistantMCPResourceRef[]) => void;
}

export function AssistantMCPPickers({
    active,
    lang,
    theme,
    themeMode,
    resourcePickerOpen,
    promptPickerOpen,
    onCloseResourcePicker,
    onClosePromptPicker,
    onSelectResource,
    onApplyPrompt,
}: AssistantMCPPickersProps) {
    if (!active) return null;
    return (
        <>
            <MCPResourcePickerModal
                open={resourcePickerOpen}
                lang={lang}
                theme={theme}
                themeMode={themeMode}
                onClose={onCloseResourcePicker}
                onSelect={onSelectResource}
            />
            <MCPPromptPickerModal
                open={promptPickerOpen}
                lang={lang}
                theme={theme}
                themeMode={themeMode}
                onClose={onClosePromptPicker}
                onApplyPrompt={onApplyPrompt}
            />
        </>
    );
}
