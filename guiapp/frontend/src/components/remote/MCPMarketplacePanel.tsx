import { useCallback, useEffect, useMemo, useState } from "react";
import {
    SyncHubManagedCapabilities,
    GetHubRecommendedCapabilities,
    GetHubCapability,
    ListHubCapabilities,
    InstallHubCapability,
    RequestHubCapabilityInstallIntent,
    LoadConfig,
} from "../../../wailsjs/go/main/App";

interface HubCapabilityRecommendation {
    id: string;
    capability_ref: string;
    capability_version_key?: string;
    recommendation_reason?: string;
}

interface HubCapabilitySummary {
    external?: boolean;
    id: string;
    capability_type?: string;
    capability_id?: string;
    display_name?: string;
    description?: string;
    source?: string;
    status?: string;
    global_key?: string;
    current_version_key?: string;
    metadata_json?: string;
}

type RecommendationView = HubCapabilityRecommendation & {
    capability?: HubCapabilitySummary;
};

type CapabilityMarketPolicyView = {
    enterprise_only_search?: boolean;
    enterprise_only_install?: boolean;
    view_mode?: string;
};

type Props = {
    translate: (key: string) => string;
    onChanged: (status?: any) => Promise<void> | void;
    installedCapabilities?: string[];
};

const INITIAL_VISIBLE_COUNT = 8;

export function MCPMarketplacePanel({ translate, onChanged, installedCapabilities = [] }: Props) {
    const [recommendations, setRecommendations] = useState<RecommendationView[]>([]);
    const [catalog, setCatalog] = useState<HubCapabilitySummary[]>([]);
    const [query, setQuery] = useState("");
    const [lastSearchedQuery, setLastSearchedQuery] = useState("");
    const [busy, setBusy] = useState(false);
    const [searching, setSearching] = useState(false);
    const [error, setError] = useState("");
    const [message, setMessage] = useState("");
    const [policy, setPolicy] = useState<CapabilityMarketPolicyView | null>(null);
    const [showAll, setShowAll] = useState(false);
    const installedSet = useMemo(() => new Set(installedCapabilities.filter(Boolean)), [installedCapabilities]);

    const loadPolicy = useCallback(async () => {
        try {
            const cfg = await LoadConfig();
            const raw = cfg as any;
            const next = raw?.capability_market_policy || raw?.CapabilityMarketPolicy || null;
            setPolicy(next && typeof next === "object" ? next : null);
        } catch {
            setPolicy(null);
        }
    }, []);

    const loadRecommendations = useCallback(async () => {
        try {
            const items = await GetHubRecommendedCapabilities();
            if (!Array.isArray(items) || items.length === 0) {
                setRecommendations([]);
                return;
            }
            const enriched: RecommendationView[] = await Promise.all(items.map(async (item: HubCapabilityRecommendation): Promise<RecommendationView> => {
                try {
                    const capability = await GetHubCapability(item.capability_ref);
                    return { ...item, capability };
                } catch {
                    return item;
                }
            }));
            setRecommendations(enriched.filter((item) => (item.capability?.capability_type || "mcp") === "mcp"));
        } catch {
            setRecommendations([]);
        }
    }, []);

    const searchCatalog = useCallback(async (keyword: string) => {
        setSearching(true);
        setError("");
        try {
            const items = await ListHubCapabilities("mcp", keyword);
            setCatalog(Array.isArray(items) ? items : []);
            setLastSearchedQuery(keyword);
            setShowAll(false);
        } catch (err) {
            setCatalog([]);
            setError(String(err));
        } finally {
            setSearching(false);
        }
    }, []);

    useEffect(() => {
        loadPolicy();
        loadRecommendations();
        searchCatalog("");
    }, [loadPolicy, loadRecommendations, searchCatalog]);

    const syncRequired = async () => {
        setBusy(true);
        setError("");
        setMessage("");
        try {
            const status = await SyncHubManagedCapabilities();
            setMessage(syncStatusText(status, translate));
            await onChanged(status);
            await loadPolicy();
            await loadRecommendations();
            await searchCatalog(query);
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const installCapability = async (capabilityRef: string, capability?: HubCapabilitySummary) => {
        setBusy(true);
        setError("");
        setMessage("");
        try {
            if (capability?.external) {
                const intent = await RequestHubCapabilityInstallIntent({
                    capability_id: capability.capability_id || capability.id || capabilityRef,
                    capability_type: capability.capability_type || "mcp",
                    version: capability.current_version_key || "",
                    source: capability.source || "hubcenter",
                    pricing: capabilityPricing(capability),
                    price: capabilityPrice(capability),
                    license: capabilityLicense(capability),
                    user_reason: "maclaw_mcp_marketplace_install",
                });
                if (intent?.capability?.id) {
                    const status = await InstallHubCapability(intent.capability.id);
                    setMessage(syncStatusText(status, translate));
                    await onChanged(status);
                } else {
                    setMessage(installIntentText(intent, translate));
                    await onChanged(intent);
                }
            } else {
                const status = await InstallHubCapability(capabilityRef);
                setMessage(syncStatusText(status, translate));
                await onChanged(status);
            }
            await loadPolicy();
            await loadRecommendations();
            await searchCatalog(query);
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const visibleCatalog = showAll ? catalog : catalog.slice(0, INITIAL_VISIBLE_COUNT);
    const remainingCount = Math.max(0, catalog.length - visibleCatalog.length);

    return (
        <div className="mcp-market-shell">
            <div className="mcp-market-head">
                <div className="mcp-market-head__left">
                    <span className="mcp-market-head__title">{translate("mcpMarketplace")}</span>
                    <div className="mcp-policy-row">
                        <span className="mcp-policy-badge">
                            {translate(effectiveEnterpriseOnlySearch(policy) ? "mcpMarketplaceSearchHubOnly" : "mcpMarketplaceSearchMerged")}
                        </span>
                        <span className="mcp-policy-badge">
                            {translate(effectiveEnterpriseOnlyInstall(policy) ? "mcpMarketplaceInstallHubOnly" : "mcpMarketplaceInstallExternalAllowed")}
                        </span>
                    </div>
                </div>
                <button
                    type="button"
                    className="btn-secondary mcp-action-btn"
                    onClick={syncRequired}
                    disabled={busy || searching}
                >
                    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
                        <path d="M3 3v5h5" />
                        <path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16" />
                        <path d="M16 16h5v5" />
                    </svg>
                    <span>{busy ? translate("mcpMarketplaceSyncing") : translate("mcpMarketplaceSync")}</span>
                </button>
            </div>

            <div className="mcp-market-search">
                <div className="mcp-market-search__field">
                    <span className="mcp-market-search__icon" aria-hidden="true">
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
                            <circle cx="11" cy="11" r="7" />
                            <path d="m20 20-3.5-3.5" />
                        </svg>
                    </span>
                    <input
                        className="form-input mcp-market-search__input"
                        value={query}
                        onChange={(e) => {
                            const next = e.target.value;
                            setQuery(next);
                            if (!next && lastSearchedQuery) {
                                void searchCatalog("");
                            }
                        }}
                        onKeyDown={(e) => {
                            if (e.key === "Enter" && !busy && !searching) searchCatalog(query);
                        }}
                        placeholder={translate("mcpMarketplaceSearchPlaceholder")}
                        spellCheck={false}
                    />
                    {query && (
                        <button
                            type="button"
                            className="mcp-search-wrap__clear"
                            onClick={() => { setQuery(""); searchCatalog(""); }}
                            aria-label={translate("cancel")}
                        >
                            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <path d="M18 6 6 18" />
                                <path d="m6 6 12 12" />
                            </svg>
                        </button>
                    )}
                </div>
                <button
                    type="button"
                    className="btn-secondary mcp-action-btn"
                    onClick={() => searchCatalog(query)}
                    disabled={busy || searching}
                >
                    {searching ? translate("mcpMarketplaceSearching") : translate("mcpMarketplaceSearch")}
                </button>
            </div>

            {error && <div className="mcp-alert">{error}</div>}
            {message && <div className="mcp-info-banner">{message}</div>}

            {recommendations.length > 0 && (
                <div className="mcp-market-section">
                    <div className="mcp-market-section__head">
                        <span className="mcp-market-section__title">{translate("mcpMarketplaceRecommendedSection")}</span>
                        <span className="mcp-market-section__count">{recommendations.slice(0, 3).length}</span>
                    </div>
                    <div className="mcp-market-grid">
                        {recommendations.slice(0, 3).map((item) => {
                            const ref = item.capability_ref;
                            const installed = isCapabilityInstalled(installedSet, item.capability, ref);
                            return (
                                <CapabilityCard
                                    key={item.id}
                                    capability={item.capability}
                                    fallbackId={ref}
                                    reason={item.recommendation_reason}
                                    installed={installed}
                                    busy={busy}
                                    translate={translate}
                                    onInstall={() => installCapability(ref, item.capability)}
                                />
                            );
                        })}
                    </div>
                </div>
            )}

            <div className="mcp-market-section">
                <div className="mcp-market-section__head">
                    <span className="mcp-market-section__title">{translate("mcpMarketplaceCatalog")}</span>
                    {!searching && catalog.length > 0 && (
                        <span className="mcp-market-section__count">
                            {translate("mcpMarketplaceTotalCount").replace("{n}", String(catalog.length))}
                        </span>
                    )}
                </div>
                {visibleCatalog.length > 0 ? (
                    <>
                        <div className="mcp-market-grid">
                            {visibleCatalog.map((item) => {
                                const installed = isCapabilityInstalled(installedSet, item, item.id);
                                return (
                                    <CapabilityCard
                                        key={item.id}
                                        capability={item}
                                        fallbackId={item.id}
                                        installed={installed}
                                        busy={busy}
                                        translate={translate}
                                        onInstall={() => installCapability(item.id, item)}
                                    />
                                );
                            })}
                        </div>
                        {catalog.length > INITIAL_VISIBLE_COUNT && (
                            <div className="mcp-card__foot-left">
                                <button
                                    type="button"
                                    className="btn-secondary mcp-card-btn"
                                    onClick={() => setShowAll((v) => !v)}
                                >
                                    {showAll
                                        ? translate("mcpMarketplaceShowLess")
                                        : translate("mcpMarketplaceShowMore").replace("{n}", String(remainingCount))}
                                </button>
                            </div>
                        )}
                    </>
                ) : (
                    !searching && (
                        <div className="mcp-empty">
                            <div className="mcp-empty__icon" aria-hidden="true">
                                <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
                                    <rect x="3" y="3" width="7" height="7" rx="1.5" />
                                    <rect x="14" y="3" width="7" height="7" rx="1.5" />
                                    <rect x="3" y="14" width="7" height="7" rx="1.5" />
                                    <path d="M17.5 14v7" />
                                    <path d="M14 17.5h7" />
                                </svg>
                            </div>
                            <div className="mcp-empty__title">{translate("mcpMarketplaceNoResults")}</div>
                        </div>
                    )
                )}
            </div>
        </div>
    );
}

function CapabilityCard({
    capability,
    fallbackId,
    reason,
    installed,
    busy,
    translate,
    onInstall,
}: {
    capability?: HubCapabilitySummary;
    fallbackId: string;
    reason?: string;
    installed: boolean;
    busy: boolean;
    translate: (key: string) => string;
    onInstall: () => void;
}) {
    const title = capabilityTitle(capability, fallbackId);
    const desc = capability?.description || "";
    const source = capability?.source || "hub";
    const version = capability?.current_version_key || "";
    const pricing = capabilityPricing(capability);
    const showPricing = pricing && pricing !== "free";

    return (
        <div className="mcp-market-card">
            <div className="mcp-market-card__top">
                <div className="mcp-market-card__name">{title}</div>
            </div>
            <div className="mcp-market-card__badges">
                <span className="mcp-pill">{source}</span>
                {version && <span className="mcp-pill">v{version}</span>}
                {showPricing && <span className="mcp-pill mcp-pill--info">{pricing}</span>}
            </div>
            {desc && (
                <div className="mcp-market-card__desc" title={desc}>
                    {desc}
                </div>
            )}
            <div className="mcp-market-card__foot">
                <span className="mcp-market-card__reason" title={reason || undefined}>
                    {reason || ""}
                </span>
                {installed ? (
                    <span className="mcp-pill mcp-pill--success">{translate("mcpMarketplaceInstalledState")}</span>
                ) : (
                    <button type="button" className="btn-primary mcp-card-btn" onClick={onInstall} disabled={busy}>
                        {translate("mcpInstallRecommended")}
                    </button>
                )}
            </div>
        </div>
    );
}

function isCapabilityInstalled(installedSet: Set<string>, item: HubCapabilitySummary | undefined, fallback = ""): boolean {
    const keys = [
        fallback,
        item?.id,
        item?.capability_id,
        item?.global_key,
    ];
    return keys.some((key) => !!key && installedSet.has(key));
}

function effectiveEnterpriseOnlySearch(policy: CapabilityMarketPolicyView | null): boolean {
    return policy?.enterprise_only_search === true;
}

function effectiveEnterpriseOnlyInstall(policy: CapabilityMarketPolicyView | null): boolean {
    return policy?.enterprise_only_install === true;
}

function capabilityTitle(item: HubCapabilitySummary | undefined, fallback: string): string {
    return item?.display_name || item?.capability_id || fallback;
}

function capabilityMetadata(item: HubCapabilitySummary | undefined): Record<string, any> {
    if (!item?.metadata_json) return {};
    try {
        const parsed = JSON.parse(item.metadata_json);
        return parsed && typeof parsed === "object" ? parsed : {};
    } catch {
        return {};
    }
}

function capabilityPricing(item: HubCapabilitySummary | undefined): string {
    const meta = capabilityMetadata(item);
    const pricing = meta.pricing;
    if (typeof pricing === "string") return pricing;
    if (pricing && typeof pricing === "object" && typeof pricing.mode === "string") return pricing.mode;
    if (typeof meta.pricing_type === "string") return meta.pricing_type;
    return "free";
}

function capabilityPrice(item: HubCapabilitySummary | undefined): Record<string, any> | undefined {
    const pricing = capabilityMetadata(item).pricing;
    return pricing && typeof pricing === "object" ? pricing : undefined;
}

function capabilityLicense(item: HubCapabilitySummary | undefined): Record<string, any> | undefined {
    const license = capabilityMetadata(item).license;
    return license && typeof license === "object" ? license : undefined;
}

function installIntentText(intent: any, translate: (key: string) => string): string {
    if (!intent || typeof intent !== "object") return translate("mcpMarketplaceRequestSubmitted");
    if (intent.action === "install_external_direct") {
        if (intent.capability?.id) return translate("mcpMarketplaceReadyToInstall");
        return `${translate("mcpMarketplaceNeedsAttention")}: ${intent.reason || "missing_capability"}`;
    }
    if (intent.action === "create_purchase_request") return `${translate("mcpMarketplacePurchaseRequested")}${intent.request_id ? `: ${intent.request_id}` : ""}`;
    if (intent.action === "create_import_request") return `${translate("mcpMarketplaceImportRequested")}${intent.request_id ? `: ${intent.request_id}` : ""}`;
    if (intent.action === "blocked") return `${translate("mcpMarketplaceNeedsAttention")}: ${intent.reason || "blocked"}`;
    return `${translate("mcpMarketplaceRequestSubmitted")}${intent.request_id ? `: ${intent.request_id}` : ""}`;
}

function syncStatusText(status: any, translate: (key: string) => string): string {
    if (!status || typeof status !== "object") {
        return translate("mcpMarketplaceDone");
    }
    const installed = Number(status.managed_installed || 0);
    const updated = Number(status.updated || 0);
    const needsConfig = Array.isArray(status.needs_user_config) ? status.needs_user_config.length : 0;
    const errors = Array.isArray(status.errors) ? status.errors.length : 0;
    if (errors > 0) {
        return `${translate("mcpMarketplaceNeedsAttention")}: ${status.errors.join("; ")}`;
    }
    return `${translate("mcpMarketplaceDone")}: ${translate("mcpMarketplaceInstalled")} ${installed}, ${translate("mcpMarketplaceUpdated")} ${updated}, ${translate("mcpMarketplaceNeedsConfig")} ${needsConfig}`;
}
