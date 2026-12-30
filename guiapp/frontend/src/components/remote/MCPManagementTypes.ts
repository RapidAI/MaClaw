import type { MouseEvent as ReactMouseEvent, MutableRefObject } from "react";

export interface MCPToolView {
    name: string;
    description: string;
    input_schema: Record<string, any>;
}

export interface MCPServerCapabilitiesView {
    tools: boolean;
    resources: boolean;
    resources_subscribe?: boolean;
    prompts: boolean;
    tools_list_changed?: boolean;
    resources_list_changed?: boolean;
    prompts_list_changed?: boolean;
}

export interface MCPResourceView {
    uri: string;
    name: string;
    description?: string;
    mime_type?: string;
    size?: number;
}

export interface MCPResourceTemplateView {
    uri_template: string;
    name: string;
    description?: string;
    mime_type?: string;
}

export interface MCPResourceContentView {
    uri: string;
    mime_type?: string;
    text?: string;
    blob_summary?: string;
    truncated?: boolean;
}

export interface MCPResourceReadResult {
    server_id: string;
    uri: string;
    contents: MCPResourceContentView[];
    text: string;
    truncated?: boolean;
}

export interface MCPPromptArgumentView {
    name: string;
    description?: string;
    required?: boolean;
}

export interface MCPPromptView {
    name: string;
    description?: string;
    arguments?: MCPPromptArgumentView[];
}

export interface MCPPromptEmbeddedResourceView {
    uri: string;
    mime_type?: string;
    text?: string;
    blob_summary?: string;
    truncated?: boolean;
}

export interface MCPPromptMessageView {
    role: string;
    text?: string;
    embedded_resource?: MCPPromptEmbeddedResourceView;
    truncated?: boolean;
}

export interface MCPPromptGetResult {
    server_id: string;
    name: string;
    description?: string;
    messages: MCPPromptMessageView[];
    text: string;
    truncated?: boolean;
}

export interface MCPServerResourcesPayload {
    server_id: string;
    resources?: MCPResourceView[];
    resource_templates?: MCPResourceTemplateView[];
}

export interface MCPServerResourceEntry {
    server_id: string;
    server_name: string;
    source: "local" | "remote";
    resources?: MCPResourceView[];
    resource_templates?: MCPResourceTemplateView[];
}

export interface MCPServerPromptEntry {
    server_id: string;
    server_name: string;
    source: "local" | "remote";
    prompts: MCPPromptView[];
}

export interface AIAssistantMCPResourceRef {
    server_id: string;
    server_name?: string;
    uri: string;
    name?: string;
    mime_type?: string;
}

export interface MCPServerCapabilityRef {
    capability_id: string;
    version_key?: string;
    source?: string;
    global_key?: string;
}

export interface MCPServerView {
    id: string;
    name: string;
    endpoint_url: string;
    auth_type: "none" | "api_key" | "bearer";
    auth_secret: string;
    headers?: Record<string, string>;
    capability?: MCPServerCapabilityRef;
    tools: MCPToolView[];
    capabilities?: MCPServerCapabilitiesView;
    resources?: MCPResourceView[];
    resource_templates?: MCPResourceTemplateView[];
    prompts?: MCPPromptView[];
    source?: "manual" | "mdns" | "project" | "marketplace";
    managed?: boolean;
    health_status: "healthy" | "slow" | "degraded" | "unavailable" | "unknown" | "checking";
    fail_count: number;
    last_check_at: string;
    created_at: string;
    runtime_sync_status?: "pending" | "needs_review";
    runtime_sync_attempts?: number;
    runtime_sync_last_error?: string;
    runtime_sync_next_retry_at?: string;
}

export interface LocalMCPServer {
    id: string;
    name: string;
    command: string;
    args: string[];
    env: Record<string, string>;
    disabled: boolean;
    auto_start?: boolean;
    created_at: string;
    source?: "manual" | "marketplace";
    capability?: MCPServerCapabilityRef;
    managed?: boolean;
    runtime_sync_status?: "pending" | "needs_review";
    runtime_sync_attempts?: number;
    runtime_sync_last_error?: string;
    runtime_sync_next_retry_at?: string;
}

export interface UnreviewedMCPProvider {
    server_id: string;
    server_name?: string;
    declared_capabilities: string[];
    namespace: string;
    ceiling_reviewed: boolean;
}

export type MCPManagementPanelProps = {
    translate: (key: string) => string;
};

export type MCPTab = "local" | "remote" | "marketplace";
export type MCPSecretStatus = "configured" | "needs_config" | "optional";

export interface MCPOverviewSummary {
    localCount: number;
    localRunning: number;
    localAttention: number;
    remoteCount: number;
    remoteHealthy: number;
    remoteAttention: number;
}

export const emptyServer: MCPServerView = {
    id: "",
    name: "",
    endpoint_url: "",
    auth_type: "none",
    auth_secret: "",
    tools: [],
    health_status: "healthy",
    fail_count: 0,
    last_check_at: "",
    created_at: "",
};

export const emptyLocalServer: LocalMCPServer = {
    id: "",
    name: "",
    command: "npx",
    args: [],
    env: {},
    disabled: false,
    auto_start: false,
    created_at: "",
};

/**
 * Returns onMouseDown + onClick props for a modal backdrop.
 * Only fires `onClose` when the mousedown started on the backdrop itself,
 * preventing Ctrl+A (select-all) or drag-selections from dismissing the dialog.
 */
export function makeBackdropProps(onClose: () => void, ref: MutableRefObject<boolean>) {
    return {
        onMouseDown: (e: ReactMouseEvent<HTMLDivElement>) => {
            ref.current = e.target === e.currentTarget;
        },
        onClick: (e: ReactMouseEvent<HTMLDivElement>) => {
            if (e.target === e.currentTarget && ref.current) {
                onClose();
            }
            ref.current = false;
        },
    };
}

export function normalizeSecretStorage(storage: "hub" | "local", policy?: string): "hub" | "local" {
    if (policy === "local") return "local";
    if (policy === "hub") return "hub";
    return storage;
}

export function secretStorageAllowed(storage: "hub" | "local", policy?: string): boolean {
    return normalizeSecretStorage(storage, policy) === storage;
}

export function healthTone(status: string): "success" | "info" | "warning" | "danger" | "neutral" {
    switch (status) {
        case "healthy": return "success";
        case "slow": return "info";
        case "degraded": return "warning";
        case "unavailable": return "danger";
        default: return "neutral";
    }
}

export function healthLabel(status: string, translate: (key: string) => string): string {
    switch (status) {
        case "healthy": return translate("mcpHealthy");
        case "slow": return translate("mcpSlow");
        case "degraded": return translate("mcpDegraded");
        case "unavailable": return translate("mcpUnavailable");
        case "checking": return translate("mcpChecking");
        default: return translate("mcpNotChecked");
    }
}
