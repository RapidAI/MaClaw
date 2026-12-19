import { useCallback, useEffect, useState } from "react";
import {
    ListInstalledNotReviewedMCPProviders,
    ListLocalMCPServers,
    ListMCPServers,
    GetLocalMCPServerStatuses,
} from "../../../wailsjs/go/main/App";
import { MCPMarketplacePanel } from "./MCPMarketplacePanel";
import { MCPLocalPanel } from "./MCPLocalPanel";
import { MCPRemotePanel } from "./MCPRemotePanel";
import type {
    MCPTab,
    MCPManagementPanelProps,
    MCPServerView,
    UnreviewedMCPProvider,
} from "./MCPManagementTypes";

export function MCPManagementPanel({ translate }: MCPManagementPanelProps) {
    const [activeTab, setActiveTab] = useState<MCPTab>("remote");
    const [installedCapabilityIDs, setInstalledCapabilityIDs] = useState<string[]>([]);
    const [unreviewedProviders, setUnreviewedProviders] = useState<UnreviewedMCPProvider[]>([]);
    const [localCount, setLocalCount] = useState(0);
    const [localRunning, setLocalRunning] = useState(0);
    const [localAttention, setLocalAttention] = useState(0);
    const [remoteCount, setRemoteCount] = useState(0);
    const [remoteHealthy, setRemoteHealthy] = useState(0);
    const [remoteAttention, setRemoteAttention] = useState(0);

    const refreshOverviewCounts = useCallback(async () => {
        try {
            const [remoteServers, localServers, localStatuses] = await Promise.all([
                ListMCPServers().catch(() => []),
                ListLocalMCPServers().catch(() => []),
                GetLocalMCPServerStatuses().catch(() => []),
            ]);
            const ids: string[] = [];
            const rList = Array.isArray(remoteServers) ? (remoteServers as unknown as MCPServerView[]) : [];
            const lList = Array.isArray(localServers) ? (localServers as any[]) : [];
            for (const s of rList) {
                if (s.capability?.capability_id) ids.push(s.capability.capability_id);
                if (s.capability?.global_key) ids.push(s.capability.global_key);
                if (s.id) ids.push(s.id);
            }
            for (const s of lList) {
                if (s.capability?.capability_id) ids.push(s.capability.capability_id);
                if (s.capability?.global_key) ids.push(s.capability.global_key);
                if (s.id) ids.push(s.id);
            }
            setInstalledCapabilityIDs(ids.filter(Boolean));
            setLocalCount(lList.length);
            if (Array.isArray(localStatuses)) {
                const runningIds = new Set<string>();
                for (const st of localStatuses as Array<{ id: string; running: boolean }>) {
                    if (st?.running && st.id) runningIds.add(st.id);
                }
                setLocalRunning(lList.filter((s) => !s.disabled && runningIds.has(s.id)).length);
                setLocalAttention(lList.filter((s) => !!s.runtime_sync_status || (!s.disabled && !runningIds.has(s.id))).length);
            }
            setRemoteCount(rList.length);
            setRemoteHealthy(rList.filter((s) => s.health_status === "healthy").length);
            setRemoteAttention(rList.filter((s) => s.health_status === "unavailable" || s.health_status === "degraded" || !!s.runtime_sync_status).length);
        } catch {
            // Ignore overview load failures
        }
    }, []);

    const refreshUnreviewedProviders = useCallback(async () => {
        try {
            const view = await ListInstalledNotReviewedMCPProviders();
            const providers = Array.isArray(view?.providers) ? view.providers : [];
            setUnreviewedProviders(providers.filter((p) => p && p.server_id));
        } catch {
            setUnreviewedProviders([]);
        }
    }, []);

    useEffect(() => {
        void refreshUnreviewedProviders();
        void refreshOverviewCounts();
    }, [refreshUnreviewedProviders, refreshOverviewCounts]);

    const handleMarketplaceChanged = useCallback(async () => {
        await refreshOverviewCounts();
        await refreshUnreviewedProviders();
    }, [refreshOverviewCounts, refreshUnreviewedProviders]);

    const handleLocalSummary = useCallback((s: { localCount: number; localRunning: number; localAttention: number }) => {
        setLocalCount(s.localCount);
        setLocalRunning(s.localRunning);
        setLocalAttention(s.localAttention);
    }, []);

    const handleRemoteSummary = useCallback((s: { remoteCount: number; remoteHealthy: number; remoteAttention: number }) => {
        setRemoteCount(s.remoteCount);
        setRemoteHealthy(s.remoteHealthy);
        setRemoteAttention(s.remoteAttention);
    }, []);

    const totalAttention = localAttention + remoteAttention;
    const totalConfigured = localCount + remoteCount;
    const totalReady = activeTab === "local"
        ? localRunning
        : activeTab === "remote"
            ? remoteHealthy
            : localRunning + remoteHealthy;

    return (
        <div className="mcp-panel">
            <div className="mcp-header">
                <div className="mcp-header__lead">
                    <div className="mcp-header__icon" aria-hidden="true">
                        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                            <path d="M12 22v-5" />
                            <path d="M9 8V2" />
                            <path d="M15 8V2" />
                            <path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z" />
                        </svg>
                    </div>
                    <div className="mcp-header__text">
                        <div className="mcp-header__title-row">
                            <h2 className="mcp-header__title">{translate("mcpPageTitle")}</h2>
                            <div className="mcp-summary-pills">
                                {totalConfigured > 0 && (
                                    <span className="mcp-summary-pill mcp-summary-pill--ok">
                                        <span className="mcp-summary-pill__dot" />
                                        {translate("mcpSummaryReady")} {totalReady}/{activeTab === "local" ? localCount : activeTab === "remote" ? remoteCount : totalConfigured}
                                    </span>
                                )}
                                {totalAttention > 0 && (
                                    <button
                                        type="button"
                                        className="mcp-summary-pill mcp-summary-pill--warn mcp-summary-pill--btn"
                                        onClick={() => setActiveTab(remoteAttention > 0 ? "remote" : "local")}
                                        title={translate("mcpFilterAttention")}
                                    >
                                        <span className="mcp-summary-pill__dot" />
                                        {translate("mcpSummaryAttention")} {totalAttention}
                                    </button>
                                )}
                            </div>
                        </div>
                        <p className="mcp-header__desc">{translate("mcpPageSubtitle")}</p>
                    </div>
                </div>
            </div>

            <div className="mcp-nav-row">
                <div className="mcp-seg-tabs" role="tablist" aria-label={translate("mcpPageTitle")}>
                    <button
                        type="button"
                        role="tab"
                        aria-selected={activeTab === "remote"}
                        data-active={activeTab === "remote" ? "true" : "false"}
                        className="mcp-seg-tab"
                        onClick={() => setActiveTab("remote")}
                    >
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <circle cx="12" cy="12" r="9" />
                            <path d="M3.5 9h17" />
                            <path d="M3.5 15h17" />
                            <path d="M12 3a13.5 13.5 0 0 1 0 18" />
                            <path d="M12 3a13.5 13.5 0 0 0 0 18" />
                        </svg>
                        <span>{translate("mcpTabRemote")}</span>{" "}
                        <span className="mcp-seg-tab__count">{remoteCount}</span>
                    </button>
                    <button
                        type="button"
                        role="tab"
                        aria-selected={activeTab === "local"}
                        data-active={activeTab === "local" ? "true" : "false"}
                        className="mcp-seg-tab"
                        onClick={() => setActiveTab("local")}
                    >
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <polyline points="4 17 10 11 4 5" />
                            <line x1="12" y1="19" x2="20" y2="19" />
                        </svg>
                        <span>{translate("mcpTabLocal")}</span>{" "}
                        <span className="mcp-seg-tab__count">{localCount}</span>
                    </button>
                    <button
                        type="button"
                        role="tab"
                        aria-selected={activeTab === "marketplace"}
                        data-active={activeTab === "marketplace" ? "true" : "false"}
                        className="mcp-seg-tab"
                        onClick={() => setActiveTab("marketplace")}
                    >
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <rect x="3" y="3" width="7" height="7" rx="1.5" />
                            <rect x="14" y="3" width="7" height="7" rx="1.5" />
                            <rect x="3" y="14" width="7" height="7" rx="1.5" />
                            <rect x="14" y="14" width="7" height="7" rx="1.5" />
                        </svg>
                        <span>{translate("mcpTabMarketplace")}</span>
                    </button>
                </div>
            </div>

            {unreviewedProviders.length > 0 && (
                <div className="mcp-governance-notice">
                    <span className="mcp-governance-notice__icon" aria-hidden="true">
                        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                            <path d="m12 3.8 9 16.2H3l9-16.2Z" />
                            <path d="M12 10v4" />
                            <circle cx="12" cy="17" r="0.8" fill="currentColor" stroke="none" />
                        </svg>
                    </span>
                    <div className="mcp-governance-notice__body">
                        <div className="mcp-governance-notice__title">
                            {translate("mcpUnreviewedTitle").replace("{n}", String(unreviewedProviders.length))}
                        </div>
                        <div className="mcp-governance-notice__providers">
                            {unreviewedProviders.map((p) => (
                                <span key={p.server_id} className="mcp-governance-provider">
                                    <span className="mcp-governance-provider__name">{p.server_name || p.server_id}</span>
                                    <span className="mcp-governance-provider__meta">
                                        {translate("mcpUnreviewedBadge")}
                                        {Array.isArray(p.declared_capabilities) && p.declared_capabilities.length > 0
                                            ? ` · ${p.declared_capabilities.length} ${translate("mcpUnreviewedTools")}`
                                            : ""}
                                    </span>
                                </span>
                            ))}
                        </div>
                        <div className="mcp-governance-notice__hint">{translate("mcpUnreviewedHint")}</div>
                    </div>
                </div>
            )}

            <div className="mcp-tab-body">
                {activeTab === "remote" && (
                    <MCPRemotePanel
                        translate={translate}
                        onSummaryChange={handleRemoteSummary}
                        onMutated={refreshOverviewCounts}
                    />
                )}
                {activeTab === "local" && (
                    <MCPLocalPanel
                        translate={translate}
                        onSummaryChange={handleLocalSummary}
                        onMutated={refreshOverviewCounts}
                    />
                )}
                {activeTab === "marketplace" && (
                    <MCPMarketplacePanel
                        translate={translate}
                        onChanged={handleMarketplaceChanged}
                        installedCapabilities={installedCapabilityIDs}
                    />
                )}
            </div>
        </div>
    );
}
