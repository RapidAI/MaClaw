import { memo, useEffect, useMemo, useRef, useState } from "react";
import {
    healthTone,
    type MCPSecretStatus,
    type MCPServerView,
    type MCPToolView,
} from "./MCPManagementTypes";

type Props = {
    server: MCPServerView;
    busy: boolean;
    expandedServerID: string | null;
    expandedTools: MCPToolView[];
    toolsLoading: boolean;
    healthDetailID: string | null;
    onEdit: () => void;
    onDelete: () => void;
    onToggleTools: () => void;
    onHealthCheck: () => void;
    onRuntimeRetry: () => void;
    onToggleHealthDetail: () => void;
    healthLabel: (s: string) => string;
    secretStatus?: MCPSecretStatus;
    translate: (key: string) => string;
};

function HealthGlyph({ status }: { status: string }) {
    if (status === "checking") {
        return <span className="mcp-dot mcp-dot--pulse" aria-hidden="true" />;
    }
    if (status === "healthy") {
        return (
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="9" />
                <path d="m8.5 12.5 2.3 2.3 4.7-5" />
            </svg>
        );
    }
    if (status === "unavailable") {
        return (
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <circle cx="12" cy="12" r="9" />
                <path d="m9 9 6 6" />
                <path d="m15 9-6 6" />
            </svg>
        );
    }
    if (status === "degraded" || status === "slow") {
        return (
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="m12 3.8 9 16.2H3l9-16.2Z" />
                <path d="M12 10v4" />
                <circle cx="12" cy="17" r="0.8" fill="currentColor" stroke="none" />
            </svg>
        );
    }
    return <span className="mcp-dot" aria-hidden="true" />;
}

const mcpCheckTimeFormatter = new Intl.DateTimeFormat(undefined, {
    year: "numeric",
    month: "numeric",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
});

function formatMCPCheckTime(raw: string): string {
    const d = new Date(raw);
    return Number.isNaN(d.getTime()) ? String(d) : mcpCheckTimeFormatter.format(d);
}

function sourceLabel(source: MCPServerView["source"], translate: (key: string) => string): string {
    switch (source) {
        case "marketplace": return translate("mcpTabMarketplace");
        case "mdns": return "mDNS";
        case "project": return "Project";
        default: return "";
    }
}

function MCPRemoteServerRowInner({
    server,
    busy,
    expandedServerID,
    expandedTools,
    toolsLoading,
    healthDetailID,
    onEdit,
    onDelete,
    onToggleTools,
    onHealthCheck,
    onRuntimeRetry,
    onToggleHealthDetail,
    healthLabel,
    secretStatus,
    translate,
}: Props) {
    const [copiedUrl, setCopiedUrl] = useState(false);
    const [toolQuery, setToolQuery] = useState("");
    const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const isExpanded = expandedServerID === server.id;
    const showHealthDetail = healthDetailID === server.id;

    useEffect(() => {
        return () => {
            if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
        };
    }, []);

    useEffect(() => {
        if (!isExpanded) setToolQuery("");
    }, [isExpanded, server.id]);

    const toolCount = server.tools ? server.tools.length : 0;
    const toolCountDisplay = server.health_status === "checking" ? "…" : String(toolCount);
    const tone = healthTone(server.health_status);
    const pillToneClass = tone === "neutral" ? "" : ` mcp-pill--${tone}`;
    const srcTag = sourceLabel(server.source, translate);

    const filteredTools = useMemo(() => {
        const q = toolQuery.trim().toLowerCase();
        if (!q) return expandedTools;
        return expandedTools.filter(
            (tool) =>
                (tool.name || "").toLowerCase().includes(q) ||
                (tool.description || "").toLowerCase().includes(q),
        );
    }, [expandedTools, toolQuery]);

    const handleCopyUrl = async () => {
        if (!server.endpoint_url) return;
        try {
            await navigator.clipboard?.writeText(server.endpoint_url);
            setCopiedUrl(true);
            if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
            copyTimerRef.current = setTimeout(() => setCopiedUrl(false), 1600);
        } catch {
            // Clipboard may be unavailable in headless/test contexts.
        }
    };

    return (
        <div className="mcp-card" data-testid={`mcp-remote-card-${server.id}`}>
            <div className="mcp-card__head">
                <div className="mcp-card__identity">
                    <div className="mcp-card__icon mcp-card__icon--remote" aria-hidden="true">
                        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
                            <circle cx="12" cy="12" r="9" />
                            <path d="M3.5 9h17" />
                            <path d="M3.5 15h17" />
                            <path d="M12 3a13.5 13.5 0 0 1 0 18" />
                            <path d="M12 3a13.5 13.5 0 0 0 0 18" />
                        </svg>
                    </div>
                    <div className="mcp-card__info">
                        <div className="mcp-card__title-row">
                            <span className="mcp-card__name">{server.name}</span>
                            {secretStatus === "needs_config" && (
                                <span className="mcp-pill mcp-pill--warning">{translate("mcpSecretNeedsConfig")}</span>
                            )}
                            {secretStatus === "configured" && (
                                <span className="mcp-pill mcp-pill--success">{translate("mcpSecretConfigured")}</span>
                            )}
                            {server.runtime_sync_status && (
                                <span className="mcp-pill mcp-pill--warning" title={server.runtime_sync_last_error || undefined}>
                                    {server.runtime_sync_status === "needs_review"
                                        ? translate("mcpRuntimeNeedsReview")
                                        : translate("mcpRuntimeSyncPending")}
                                </span>
                            )}
                            {server.managed && (
                                <span className="mcp-pill" title={translate("mcpCannotDeleteManaged")}>
                                    {translate("mcpManagedLabel")}
                                </span>
                            )}
                        </div>
                        {server.endpoint_url && (
                            <div className="mcp-card__endpoint" title={server.endpoint_url}>
                                <span className="mcp-card__endpoint-text">{server.endpoint_url}</span>
                                <button
                                    type="button"
                                    className="btn-secondary mcp-icon-btn"
                                    onClick={handleCopyUrl}
                                    title={copiedUrl ? translate("mcpCopied") : translate("mcpCopyUrl")}
                                    aria-label={copiedUrl ? translate("mcpCopied") : translate("mcpCopyUrl")}
                                >
                                    {copiedUrl ? (
                                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                            <path d="m5 12.5 4.2 4.2L19 7" />
                                        </svg>
                                    ) : (
                                        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                            <rect x="9" y="9" width="11" height="11" rx="2" />
                                            <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                                        </svg>
                                    )}
                                </button>
                            </div>
                        )}
                    </div>
                </div>
                <div className="mcp-card__right">
                    <button
                        type="button"
                        className={`mcp-pill${pillToneClass} mcp-pill--btn`}
                        data-active={showHealthDetail ? "true" : "false"}
                        aria-pressed={showHealthDetail}
                        onClick={onToggleHealthDetail}
                        title={translate("mcpHealthRecord")}
                    >
                        <HealthGlyph status={server.health_status} />
                        <span>{healthLabel(server.health_status)}</span>
                    </button>
                    <button
                        type="button"
                        className="mcp-pill mcp-pill--btn"
                        data-active={isExpanded ? "true" : "false"}
                        aria-pressed={isExpanded}
                        onClick={onToggleTools}
                        disabled={busy}
                    >
                        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M14.7 6.3a4.5 4.5 0 0 0-6 6l-5.4 5.4a1.8 1.8 0 1 0 2.5 2.5l5.4-5.4a4.5 4.5 0 0 0 6-6l-2.6 2.6-2.5-2.5 2.6-2.6Z" />
                        </svg>
                        <span>{translate("mcpToolCountLabel").replace("{n}", toolCountDisplay)}</span>
                    </button>
                </div>
            </div>

            <div className="mcp-card__foot">
                <div className="mcp-card__foot-left">
                    {srcTag && <span className="mcp-pill">{srcTag}</span>}
                    {server.auth_type && server.auth_type !== "none" && (
                        <span className="mcp-pill">
                            {translate("mcpAuthSummaryLabel")}: {server.auth_type === "bearer" ? "Bearer" : "API Key"}
                        </span>
                    )}
                    {server.last_check_at && (
                        <span className="mcp-secret-editor__hint">
                            {formatMCPCheckTime(server.last_check_at)}
                        </span>
                    )}
                </div>
                <div className="mcp-card__actions">
                    <button
                        type="button"
                        className="btn-secondary mcp-card-btn"
                        data-active={isExpanded ? "true" : "false"}
                        onClick={onToggleTools}
                        disabled={busy}
                    >
                        {isExpanded ? translate("mcpCollapse") : translate("mcpTools")}
                    </button>
                    {server.runtime_sync_status && server.source === "marketplace" && server.capability && (
                        <button type="button" className="btn-secondary mcp-card-btn" onClick={onRuntimeRetry} disabled={busy}>
                            {translate("mcpRuntimeRetry")}
                        </button>
                    )}
                    <button
                        type="button"
                        className={secretStatus === "needs_config" ? "btn-primary mcp-card-btn" : "btn-secondary mcp-card-btn"}
                        onClick={onEdit}
                        disabled={busy}
                    >
                        {secretStatus === "needs_config" ? translate("mcpConfigureSecret") : translate("mcpEdit")}
                    </button>
                    {!server.managed && (
                        <button
                            type="button"
                            className="btn-secondary mcp-icon-btn mcp-icon-btn--danger"
                            onClick={onDelete}
                            disabled={busy}
                            title={translate("mcpDelete")}
                            aria-label={translate("mcpDelete")}
                        >
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <polyline points="3 6 5 6 21 6" />
                                <path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
                            </svg>
                        </button>
                    )}
                </div>
            </div>

            {showHealthDetail && (
                <div className="mcp-detail-well">
                    <div className="mcp-health-strip">
                        <div className="mcp-health-strip__items">
                            <strong>{translate("mcpHealthRecord")}</strong>
                            <span className="mcp-health-strip__sep">|</span>
                            <span>
                                {translate("mcpHealthStatus")}:{" "}
                                <span className={`mcp-pill${pillToneClass}`}>{healthLabel(server.health_status)}</span>
                            </span>
                            <span className="mcp-health-strip__sep">|</span>
                            <span>{translate("mcpFailCount")}: {server.fail_count}</span>
                            <span className="mcp-health-strip__sep">|</span>
                            <span>{translate("mcpLastCheck")}: {server.last_check_at ? formatMCPCheckTime(server.last_check_at) : "-"}</span>
                        </div>
                        <button type="button" className="btn-secondary mcp-card-btn" onClick={onHealthCheck} disabled={busy}>
                            {translate("mcpCheckNow")}
                        </button>
                    </div>
                </div>
            )}

            {isExpanded && (
                <div className="mcp-detail-well">
                    {toolsLoading ? (
                        <div className="mcp-secret-editor__hint">{translate("mcpLoadingTools")}</div>
                    ) : expandedTools.length > 0 ? (
                        <>
                            <div className="mcp-tools-head">
                                <span className="mcp-tools-head__title">
                                    {translate("mcpToolList")} ({filteredTools.length}/{expandedTools.length})
                                </span>
                                {expandedTools.length > 6 && (
                                    <input
                                        className="form-input mcp-tools-search"
                                        value={toolQuery}
                                        onChange={(e) => setToolQuery(e.target.value)}
                                        placeholder={translate("mcpToolSearchPlaceholder")}
                                        spellCheck={false}
                                    />
                                )}
                            </div>
                            {filteredTools.length > 0 ? (
                                <div className="mcp-tools-grid">
                                    {filteredTools.map((tool) => (
                                        <div key={tool.name} className="mcp-tool-item">
                                            <div className="mcp-tool-item__name">{tool.name}</div>
                                            <div className="mcp-tool-item__desc">{tool.description || translate("mcpNoDescription")}</div>
                                        </div>
                                    ))}
                                </div>
                            ) : (
                                <div className="mcp-secret-editor__hint">{translate("mcpNoMatchingTools")}</div>
                            )}
                        </>
                    ) : (
                        <div className="mcp-secret-editor__hint">{translate("mcpNoTools")}</div>
                    )}
                </div>
            )}
        </div>
    );
}

export const MCPRemoteServerRow = memo(MCPRemoteServerRowInner);
