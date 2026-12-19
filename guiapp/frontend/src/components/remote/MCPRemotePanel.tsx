import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
    CheckMCPServerHealth,
    GetHubMCPHubSecrets,
    GetHubMCPSecretBindings,
    GetHubMCPSecretRequirements,
    GetMCPServerTools,
    ListMCPServers,
    RegisterMCPServer,
    RetryMCPRuntimeSync,
    SaveHubMCPHubSecret,
    SaveHubMCPSecretBinding,
    UnregisterMCPServer,
    UpdateMCPServer,
} from "../../../wailsjs/go/main/App";
import { corelib } from "../../../wailsjs/go/models";
import { parseRelaxedJson } from "./MCPJsonImportParser";
import { MCPJsonImportModal } from "./MCPJsonImportModal";
import { MCPRemoteServerRow } from "./MCPRemoteServerRow";
import { HubMCPSecretRequirement, MCPSecretRequirementsNotice } from "./MCPSecretRequirementsNotice";
import { MCPSecretConfigurationEditor } from "./MCPSecretConfigurationEditor";
import {
    emptyServer,
    healthLabel,
    makeBackdropProps,
    normalizeSecretStorage,
    secretStorageAllowed,
    type MCPSecretStatus,
    type MCPServerView,
    type MCPToolView,
} from "./MCPManagementTypes";
import { useModalEscapeClose } from "./useModalEscapeClose";

type StatusFilter = "all" | "healthy" | "unhealthy" | "needs_secret";

type Props = {
    translate: (key: string) => string;
    onSummaryChange?: (summary: {
        remoteCount: number;
        remoteHealthy: number;
        remoteAttention: number;
        remoteServers: MCPServerView[];
    }) => void;
    onMutated?: () => void;
};

export function MCPRemotePanel({ translate, onSummaryChange, onMutated }: Props) {
    const [servers, setServers] = useState<MCPServerView[]>([]);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");
    const [busy, setBusy] = useState(false);
    const [searchQuery, setSearchQuery] = useState("");
    const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
    const [showForm, setShowForm] = useState(false);
    const [editingServer, setEditingServer] = useState<MCPServerView | null>(null);
    const [formData, setFormData] = useState<MCPServerView>({ ...emptyServer });
    const [formError, setFormError] = useState("");
    const [headerPairs, setHeaderPairs] = useState<{ key: string; value: string }[]>([]);
    const [secretRequirements, setSecretRequirements] = useState<HubMCPSecretRequirement[]>([]);
    const [secretInputs, setSecretInputs] = useState<Record<string, { storage: "hub" | "local"; value: string; configured?: boolean }>>({});
    const [secretStatusMap, setSecretStatusMap] = useState<Record<string, MCPSecretStatus>>({});
    const [deleteTarget, setDeleteTarget] = useState<MCPServerView | null>(null);
    const [expandedServerID, setExpandedServerID] = useState<string | null>(null);
    const [expandedTools, setExpandedTools] = useState<MCPToolView[]>([]);
    const [toolsLoading, setToolsLoading] = useState(false);
    const [healthDetailID, setHealthDetailID] = useState<string | null>(null);
    const [showJsonImport, setShowJsonImport] = useState(false);
    const [jsonText, setJsonText] = useState("");
    const [jsonError, setJsonError] = useState("");
    const backdropRef = useRef(false);
    const onSummaryChangeRef = useRef(onSummaryChange);
    onSummaryChangeRef.current = onSummaryChange;
    const onMutatedRef = useRef(onMutated);
    onMutatedRef.current = onMutated;

    const emitSummary = useCallback((list: MCPServerView[], secrets: Record<string, MCPSecretStatus>) => {
        const cb = onSummaryChangeRef.current;
        if (!cb) return;
        const healthy = list.filter((s) => s.health_status === "healthy").length;
        const attention = list.filter(
            (s) =>
                secrets[s.id] === "needs_config" ||
                !!s.runtime_sync_status ||
                s.health_status === "unavailable" ||
                s.health_status === "degraded",
        ).length;
        cb({
            remoteCount: list.length,
            remoteHealthy: healthy,
            remoteAttention: attention,
            remoteServers: list,
        });
    }, []);

    const refreshSecretStatuses = useCallback(async (list: MCPServerView[]) => {
        const marketServers = list.filter((s) => s.capability?.capability_id);
        if (marketServers.length === 0) {
            setSecretStatusMap({});
            emitSummary(list, {});
            return;
        }
        const pairs = await Promise.all(marketServers.map(async (server): Promise<[string, MCPSecretStatus | undefined]> => {
            try {
                const requirements = await GetHubMCPSecretRequirements(server.capability!.capability_id, server.capability!.version_key || "");
                const required = Array.isArray(requirements) ? requirements.filter((req: HubMCPSecretRequirement) => req.required) : [];
                if (required.length === 0) return [server.id, "optional"];
                const [hubSecrets, bindings] = await Promise.all([
                    GetHubMCPHubSecrets(server.id).catch(() => []),
                    GetHubMCPSecretBindings(server.id).catch(() => []),
                ]);
                const configured = new Set<string>();
                if (Array.isArray(hubSecrets)) {
                    for (const item of hubSecrets as any[]) {
                        if (item.requirement_name && item.secret_digest) {
                            const req = required.find((candidate) => candidate.name === item.requirement_name);
                            if (secretStorageAllowed("hub", req?.storage_policy)) configured.add(item.requirement_name);
                        }
                    }
                }
                if (Array.isArray(bindings)) {
                    for (const binding of bindings as any[]) {
                        if (!binding.requirement_name) continue;
                        const req = required.find((candidate) => candidate.name === binding.requirement_name);
                        const storage = binding.storage === "local" ? "local" : "hub";
                        if (storage === "local" && secretStorageAllowed("local", req?.storage_policy) && binding.local_secret_ref && server.auth_secret) {
                            configured.add(binding.requirement_name);
                        }
                    }
                }
                return [server.id, required.every((req) => configured.has(req.name)) ? "configured" : "needs_config"];
            } catch {
                return [server.id, undefined];
            }
        }));
        const next: Record<string, MCPSecretStatus> = {};
        for (const [id, status] of pairs) {
            if (status) next[id] = status;
        }
        setSecretStatusMap(next);
        emitSummary(list, next);
    }, [emitSummary]);

    const loadServerList = useCallback(async (): Promise<MCPServerView[]> => {
        const list = await ListMCPServers();
        const normalized = (Array.isArray(list) ? list : []) as unknown as MCPServerView[];
        setServers(normalized);
        void refreshSecretStatuses(normalized);
        return normalized;
    }, [refreshSecretStatuses]);

    const loadData = useCallback(async () => {
        setLoading(true);
        setError("");
        try {
            await loadServerList();
        } catch (err) {
            setError(String(err));
        } finally {
            setLoading(false);
        }
    }, [loadServerList]);

    // On mount: load servers, then auto-probe any with "unknown" status.
    useEffect(() => {
        let cancelled = false;
        (async () => {
            let list: MCPServerView[] = [];
            try {
                const raw = await ListMCPServers();
                list = (Array.isArray(raw) ? raw : []) as unknown as MCPServerView[];
            } catch (err) {
                if (!cancelled) setError(String(err));
                return;
            }
            if (cancelled) return;
            setServers(list);
            void refreshSecretStatuses(list);
            setLoading(false);
            const unknowns = list.filter((s) => !s.health_status || s.health_status === "unknown");
            if (unknowns.length === 0) return;
            setServers((prev) =>
                prev.map((s) =>
                    !s.health_status || s.health_status === "unknown"
                        ? { ...s, health_status: "checking" as MCPServerView["health_status"] }
                        : s,
                ),
            );
            for (const s of unknowns) {
                if (cancelled) return;
                try {
                    await CheckMCPServerHealth(s.id);
                } catch {
                    // Backend records the failure; picked up on reload below.
                }
            }
            if (cancelled) return;
            try {
                const updated = await ListMCPServers();
                if (!cancelled) {
                    const normalized = (Array.isArray(updated) ? updated : []) as unknown as MCPServerView[];
                    setServers(normalized);
                    void refreshSecretStatuses(normalized);
                }
            } catch {
                // Ignore reload error
            }
        })();
        return () => { cancelled = true; };
    }, [refreshSecretStatuses]);

    const counts = useMemo(() => {
        let healthy = 0;
        let unhealthy = 0;
        let needsSecret = 0;
        for (const s of servers) {
            if (s.health_status === "healthy") healthy++;
            if (s.health_status === "unavailable" || s.health_status === "degraded") unhealthy++;
            if (secretStatusMap[s.id] === "needs_config") needsSecret++;
        }
        return { all: servers.length, healthy, unhealthy, needsSecret };
    }, [servers, secretStatusMap]);

    const filteredServers = useMemo(() => {
        const q = searchQuery.trim().toLowerCase();
        return servers.filter((s) => {
            if (statusFilter === "healthy" && s.health_status !== "healthy") return false;
            if (statusFilter === "unhealthy" && s.health_status !== "unavailable" && s.health_status !== "degraded") return false;
            if (statusFilter === "needs_secret" && secretStatusMap[s.id] !== "needs_config") return false;
            if (!q) return true;
            const toolMatch = (s.tools || []).some(
                (tool) => (tool.name || "").toLowerCase().includes(q) || (tool.description || "").toLowerCase().includes(q),
            );
            return (
                (s.name || "").toLowerCase().includes(q) ||
                (s.endpoint_url || "").toLowerCase().includes(q) ||
                toolMatch
            );
        });
    }, [servers, secretStatusMap, statusFilter, searchQuery]);

    const openCreateForm = () => {
        setEditingServer(null);
        setFormData({ ...emptyServer });
        setHeaderPairs([]);
        setSecretRequirements([]);
        setSecretInputs({});
        setFormError("");
        setShowForm(true);
    };

    const openEditForm = (server: MCPServerView) => {
        setEditingServer(server);
        setFormData({ ...server });
        setHeaderPairs(Object.entries(server.headers || {}).map(([key, value]) => ({ key, value })));
        setSecretRequirements([]);
        setFormError("");
        setShowForm(true);
        if (server.capability?.capability_id) {
            GetHubMCPSecretRequirements(server.capability.capability_id, server.capability.version_key || "")
                .then(async (items) => {
                    const requirements = Array.isArray(items) ? items : [];
                    setSecretRequirements(requirements);
                    const next: Record<string, { storage: "hub" | "local"; value: string; configured?: boolean }> = {};
                    for (const req of requirements) {
                        const policy = req.storage_policy || "hub_or_local";
                        next[req.name] = { storage: policy === "local" ? "local" : "hub", value: "" };
                    }
                    try {
                        const existing = await GetHubMCPHubSecrets(server.id);
                        if (Array.isArray(existing)) {
                            for (const item of existing as any[]) {
                                if (item.requirement_name && item.secret_digest && next[item.requirement_name]) {
                                    const req = requirements.find((candidate) => candidate.name === item.requirement_name);
                                    if (secretStorageAllowed("hub", req?.storage_policy)) {
                                        next[item.requirement_name] = { ...next[item.requirement_name], storage: "hub", configured: true };
                                    }
                                }
                            }
                        }
                    } catch {
                        // Ignore missing hub secrets
                    }
                    try {
                        const bindings = await GetHubMCPSecretBindings(server.id);
                        if (Array.isArray(bindings)) {
                            for (const binding of bindings as any[]) {
                                if (binding.requirement_name && next[binding.requirement_name]) {
                                    const req = requirements.find((candidate) => candidate.name === binding.requirement_name);
                                    const bindingStorage = binding.storage === "local" ? "local" : "hub";
                                    const storage = normalizeSecretStorage(bindingStorage, req?.storage_policy);
                                    const configured = storage === "local" ? bindingStorage === "local" && !!server.auth_secret : false;
                                    next[binding.requirement_name] = { ...next[binding.requirement_name], storage, configured };
                                }
                            }
                        }
                    } catch {
                        // Ignore missing bindings
                    }
                    setSecretInputs(next);
                })
                .catch(() => { setSecretRequirements([]); setSecretInputs({}); });
        }
    };

    const closeForm = () => {
        setShowForm(false);
        setEditingServer(null);
        setFormError("");
    };

    const validateMarketplaceSecrets = (): string => {
        if (!editingServer?.capability || secretRequirements.length === 0) return "";
        for (const req of secretRequirements) {
            if (!req.required) continue;
            const input = secretInputs[req.name];
            const policy = req.storage_policy || "hub_or_local";
            const hasNewValue = !!input?.value.trim();
            const alreadyConfigured = !!input?.configured;
            const hasLocalAuthSecret = secretStorageAllowed("local", policy) && !!formData.auth_secret.trim();
            if (!hasNewValue && !alreadyConfigured && !hasLocalAuthSecret) {
                return `${translate("mcpSecretRequired")}: ${req.label || req.name}`;
            }
        }
        return "";
    };

    const applyLocalMarketplaceSecretsToServer = (server: MCPServerView): MCPServerView => {
        if (!editingServer?.capability || secretRequirements.length === 0) return server;
        const next = { ...server };
        for (const req of secretRequirements) {
            const input = secretInputs[req.name];
            if (!input || input.storage !== "local" || !input.value.trim()) continue;
            if (!next.auth_secret.trim()) {
                next.auth_secret = input.value.trim();
                if (next.auth_type === "none") {
                    const name = `${req.name} ${req.label || ""}`.toLowerCase();
                    next.auth_type = name.includes("bearer") || name.includes("token") ? "bearer" : "api_key";
                }
            }
            break;
        }
        return next;
    };

    const saveMarketplaceSecrets = async (serverID: string) => {
        if (!editingServer?.capability || secretRequirements.length === 0) return;
        for (const req of secretRequirements) {
            const input = secretInputs[req.name];
            if (!input) continue;
            if (input.storage === "hub") {
                if (input.value.trim()) {
                    await SaveHubMCPHubSecret({
                        mcp_server_id: serverID,
                        requirement_name: req.name,
                        secret_value: input.value,
                        metadata: { capability_id: editingServer.capability.capability_id, version_key: editingServer.capability.version_key || "" },
                    });
                    continue;
                }
                if (!secretStorageAllowed("local", req.storage_policy) || !formData.auth_secret.trim()) continue;
                await SaveHubMCPSecretBinding({
                    mcp_server_id: serverID,
                    requirement_name: req.name,
                    storage: "local",
                    local_secret_ref: `mcp:${serverID}:${req.name}`,
                    status: "configured",
                });
            } else {
                const hasLocalSecret = !!input.value.trim() || !!formData.auth_secret.trim() || !!input.configured;
                if (!hasLocalSecret && !req.required) continue;
                await SaveHubMCPSecretBinding({
                    mcp_server_id: serverID,
                    requirement_name: req.name,
                    storage: "local",
                    local_secret_ref: `mcp:${serverID}:${req.name}`,
                    status: hasLocalSecret ? "configured" : "needs_config",
                });
            }
        }
    };

    const handleSubmit = async () => {
        if (!formData.name.trim()) { setFormError(translate("mcpNameRequired")); return; }
        if (!formData.endpoint_url.trim()) { setFormError(translate("mcpEndpointRequired")); return; }
        const secretError = validateMarketplaceSecrets();
        if (secretError) { setFormError(secretError); return; }
        setBusy(true);
        setFormError("");
        const headers: Record<string, string> = {};
        for (const p of headerPairs) {
            if (p.key.trim()) headers[p.key.trim()] = p.value;
        }
        const cleanedData = applyLocalMarketplaceSecretsToServer({ ...formData, headers: Object.keys(headers).length > 0 ? headers : undefined });
        try {
            if (editingServer) {
                await UpdateMCPServer(cleanedData as unknown as corelib.MCPServerEntry);
                await saveMarketplaceSecrets(cleanedData.id);
            } else {
                const payload = { ...cleanedData };
                if (!payload.id) {
                    const slug = cleanedData.name.trim().toLowerCase().replace(/[^a-z0-9\u4e00-\u9fff]+/g, "-").replace(/^-|-$/g, "");
                    const suffix = Date.now().toString(36);
                    payload.id = slug ? `${slug}-${suffix}` : `mcp-${suffix}`;
                }
                await RegisterMCPServer(payload as unknown as corelib.MCPServerEntry);
            }
            closeForm();
            await loadData();
            onMutatedRef.current?.();
        } catch (err) {
            setFormError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleDelete = async (server: MCPServerView) => {
        setBusy(true);
        try {
            await UnregisterMCPServer(server.id);
            setDeleteTarget(null);
            await loadData();
            onMutatedRef.current?.();
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const toggleTools = async (serverID: string) => {
        if (expandedServerID === serverID) {
            setExpandedServerID(null);
            setExpandedTools([]);
            return;
        }
        setExpandedServerID(serverID);
        const cached = servers.find((s) => s.id === serverID);
        if (cached?.tools && cached.tools.length > 0) {
            setExpandedTools(cached.tools);
            return;
        }
        setToolsLoading(true);
        try {
            const tools = await GetMCPServerTools(serverID);
            setExpandedTools(Array.isArray(tools) ? tools : []);
        } catch (err) {
            setExpandedTools([]);
            setError(String(err));
        } finally {
            setToolsLoading(false);
        }
    };

    const handleHealthCheck = async (serverID: string) => {
        setBusy(true);
        try {
            await CheckMCPServerHealth(serverID);
            await loadData();
            if (expandedServerID === serverID) {
                const tools = await GetMCPServerTools(serverID);
                setExpandedTools(Array.isArray(tools) ? tools : []);
            }
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleRuntimeRetry = async (server: MCPServerView) => {
        if (!window.confirm(translate("mcpRuntimeRetryConfirm"))) return;
        setBusy(true);
        setError("");
        try {
            await RetryMCPRuntimeSync(server.id, true);
            await loadData();
            if (expandedServerID === server.id) {
                const tools = await GetMCPServerTools(server.id);
                setExpandedTools(Array.isArray(tools) ? tools : []);
            }
        } catch (err) {
            setError(String(err));
            await loadData();
        } finally {
            setBusy(false);
        }
    };

    const toggleHealthDetail = (serverID: string) => {
        setHealthDetailID((curr) => (curr === serverID ? null : serverID));
    };

    const handleJsonImport = async () => {
        setJsonError("");
        let parsed: any;
        try {
            parsed = parseRelaxedJson(jsonText);
        } catch (e: any) {
            const detail = e?.message ? `: ${e.message}` : "";
            setJsonError(translate("mcpJsonFormatError") + detail);
            return;
        }
        const mcpServers = parsed.mcpServers || parsed;
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)
            || !mcpServers || typeof mcpServers !== "object" || Array.isArray(mcpServers)) {
            setJsonError(translate("mcpRemoteJsonStructureError"));
            return;
        }
        const entries = Object.entries(mcpServers) as [string, any][];
        if (entries.length === 0) {
            setJsonError(translate("mcpRemoteJsonStructureError"));
            return;
        }
        setBusy(true);
        try {
            const baseTime = Date.now().toString(36);
            for (let i = 0; i < entries.length; i++) {
                const [name, cfg] = entries[i];
                if (!cfg || typeof cfg !== "object" || Array.isArray(cfg)) {
                    throw new Error(translate("mcpRemoteJsonStructureError"));
                }
                let authType: MCPServerView["auth_type"] = "none";
                let authSecret = "";
                const headers = typeof cfg.headers === "object" && cfg.headers ? cfg.headers : {};
                const authHeader: string = headers["Authorization"] || headers["authorization"] || "";
                if (cfg.auth_type && cfg.auth_secret) {
                    authType = cfg.auth_type;
                    authSecret = cfg.auth_secret;
                } else if (authHeader) {
                    if (authHeader.toLowerCase().startsWith("bearer ")) {
                        authType = "bearer";
                        authSecret = authHeader.slice(7).trim();
                    } else {
                        authType = "api_key";
                        authSecret = authHeader;
                    }
                }
                const endpointUrl = cfg.endpoint_url || cfg.url || "";
                if (!endpointUrl) {
                    throw new Error(translate("mcpRemoteJsonMissingUrl").replace("{name}", name));
                }
                const customHeaders: Record<string, string> = {};
                for (const [hk, hv] of Object.entries(headers)) {
                    if (typeof hv === "string" && hv) {
                        if (hk.toLowerCase() === "authorization" && authSecret) continue;
                        customHeaders[hk] = hv;
                    }
                }
                const slug = name.trim().toLowerCase().replace(/[^a-z0-9\u4e00-\u9fff]+/g, "-").replace(/^-|-$/g, "");
                const suffix = i === 0 ? baseTime : `${baseTime}${i}`;
                const payload: MCPServerView = {
                    ...emptyServer,
                    id: slug ? `${slug}-${suffix}` : `mcp-${suffix}`,
                    name,
                    endpoint_url: endpointUrl,
                    auth_type: authType,
                    auth_secret: authSecret,
                    ...(Object.keys(customHeaders).length > 0 ? { headers: customHeaders } : {}),
                };
                await RegisterMCPServer(payload as unknown as corelib.MCPServerEntry);
            }
            setShowJsonImport(false);
            setJsonText("");
            await loadData();
            onMutatedRef.current?.();
        } catch (err) {
            setJsonError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const resolveHealthLabel = useCallback((status: string) => healthLabel(status, translate), [translate]);

    useModalEscapeClose(showJsonImport, () => setShowJsonImport(false), busy);
    useModalEscapeClose(Boolean(deleteTarget), () => setDeleteTarget(null), busy);
    useModalEscapeClose(showForm, closeForm, busy);

    return (
        <div className="mcp-tab-section">
            <div className="mcp-toolbar">
                <div className="mcp-toolbar__filters">
                    <div className="mcp-search-wrap">
                        <span className="mcp-search-wrap__icon" aria-hidden="true">
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
                                <circle cx="11" cy="11" r="7" />
                                <path d="m20 20-3.5-3.5" />
                            </svg>
                        </span>
                        <input
                            className="form-input mcp-search-wrap__input"
                            value={searchQuery}
                            onChange={(e) => setSearchQuery(e.target.value)}
                            placeholder={translate("mcpSearchRemotePlaceholder")}
                            spellCheck={false}
                        />
                        {searchQuery && (
                            <button
                                type="button"
                                className="mcp-search-wrap__clear"
                                onClick={() => setSearchQuery("")}
                                aria-label={translate("mcpClearSearch")}
                            >
                                <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M18 6 6 18" />
                                    <path d="m6 6 12 12" />
                                </svg>
                            </button>
                        )}
                    </div>
                    {servers.length > 0 && (
                        <div className="mcp-filter-group" role="group" aria-label={translate("mcpTabRemote")}>
                            {([
                                ["all", translate("mcpFilterAll"), counts.all],
                                ["healthy", translate("mcpFilterHealthy"), counts.healthy],
                                ["unhealthy", translate("mcpFilterUnhealthy"), counts.unhealthy],
                                ...(counts.needsSecret > 0
                                    ? [["needs_secret", translate("mcpFilterNeedsSecret"), counts.needsSecret] as [StatusFilter, string, number]]
                                    : []),
                            ] as [StatusFilter, string, number][]).map(([id, label, count]) => (
                                <button
                                    key={id}
                                    type="button"
                                    className="mcp-filter-pill"
                                    data-active={statusFilter === id ? "true" : "false"}
                                    onClick={() => setStatusFilter(id)}
                                >
                                    <span>{label}</span>{" "}
                                    <span className="mcp-seg-tab__count">{count}</span>
                                </button>
                            ))}
                        </div>
                    )}
                </div>
                <div className="mcp-toolbar__actions">
                    <button type="button" className="btn-secondary mcp-action-btn" onClick={() => { void loadData(); }} disabled={loading || busy}>
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
                            <path d="M3 3v5h5" />
                            <path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16" />
                            <path d="M16 16h5v5" />
                        </svg>
                        <span>{translate("mcpRefreshStatus")}</span>
                    </button>
                    <button type="button" className="btn-secondary mcp-action-btn" onClick={() => { setShowJsonImport(true); setJsonText(""); setJsonError(""); }} disabled={busy}>
                        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M12 3v12" />
                            <path d="m7 10 5 5 5-5" />
                            <path d="M4 19h16" />
                        </svg>
                        <span>{translate("mcpImportJson")}</span>
                    </button>
                    <button type="button" className="btn-primary mcp-action-btn" onClick={openCreateForm} disabled={busy}>
                        {translate("mcpRegisterServer")}
                    </button>
                </div>
            </div>

            {loading && servers.length === 0 && (
                <div className="mcp-info-banner">{translate("mcpLoading")}</div>
            )}
            {error && <div className="mcp-alert">{error}</div>}

            {!loading && filteredServers.length > 0 && (
                <div className="mcp-list">
                    {filteredServers.map((s) => (
                        <MCPRemoteServerRow
                            key={s.id}
                            server={s}
                            busy={busy}
                            expandedServerID={expandedServerID}
                            expandedTools={expandedTools}
                            toolsLoading={toolsLoading}
                            healthDetailID={healthDetailID}
                            onEdit={() => openEditForm(s)}
                            onDelete={() => setDeleteTarget(s)}
                            onToggleTools={() => { void toggleTools(s.id); }}
                            onHealthCheck={() => { void handleHealthCheck(s.id); }}
                            onRuntimeRetry={() => { void handleRuntimeRetry(s); }}
                            onToggleHealthDetail={() => toggleHealthDetail(s.id)}
                            healthLabel={resolveHealthLabel}
                            secretStatus={secretStatusMap[s.id]}
                            translate={translate}
                        />
                    ))}
                </div>
            )}

            {!loading && servers.length > 0 && filteredServers.length === 0 && !error && (
                <div className="mcp-empty">
                    <div className="mcp-empty__title">{translate("mcpNoMatchingServers")}</div>
                    {(searchQuery.trim() || statusFilter !== "all") && (
                        <button
                            type="button"
                            className="btn-secondary mcp-action-btn"
                            onClick={() => { setSearchQuery(""); setStatusFilter("all"); }}
                        >
                            {translate("mcpResetFilters")}
                        </button>
                    )}
                </div>
            )}

            {!loading && servers.length === 0 && !error && (
                <div className="mcp-empty">
                    <div className="mcp-empty__icon" aria-hidden="true">
                        <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
                            <circle cx="12" cy="12" r="9" />
                            <path d="M3.5 9h17" />
                            <path d="M3.5 15h17" />
                            <path d="M12 3a13.5 13.5 0 0 1 0 18" />
                            <path d="M12 3a13.5 13.5 0 0 0 0 18" />
                        </svg>
                    </div>
                    <div className="mcp-empty__title">{translate("mcpNoRemoteServers")}</div>
                    <div className="mcp-empty__hint">{translate("mcpEmptyRemoteHint")}</div>
                    <div className="mcp-empty__actions">
                        <button type="button" className="btn-secondary mcp-action-btn" onClick={() => { setShowJsonImport(true); setJsonText(""); setJsonError(""); }} disabled={busy}>
                            {translate("mcpImportJson")}
                        </button>
                        <button type="button" className="btn-primary mcp-action-btn" onClick={openCreateForm} disabled={busy}>
                            {translate("mcpRegisterServer")}
                        </button>
                    </div>
                </div>
            )}

            {deleteTarget && (
                <div
                    className="modal-backdrop"
                    role="dialog"
                    aria-modal="true"
                    aria-label={translate("mcpConfirmDelete")}
                    {...makeBackdropProps(() => setDeleteTarget(null), backdropRef)}
                >
                    <div className="modal-content mcp-modal mcp-modal--sm" onClick={(e) => e.stopPropagation()}>
                        <div className="modal-header">
                            <h3 className="mcp-modal__title">{translate("mcpConfirmDelete")}</h3>
                            <button type="button" className="btn-close mcp-modal__close" onClick={() => setDeleteTarget(null)} aria-label={translate("close")}>
                                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M18 6 6 18" />
                                    <path d="m6 6 12 12" />
                                </svg>
                            </button>
                        </div>
                        <div className="modal-body">
                            <p className="mcp-secret-editor__hint">
                                {translate("mcpConfirmDeleteRemote").replace("{name}", deleteTarget.name)}
                            </p>
                        </div>
                        <div className="modal-footer">
                            <button type="button" className="btn-secondary" onClick={() => setDeleteTarget(null)} disabled={busy}>{translate("cancel")}</button>
                            <button type="button" className="btn-secondary btn-danger" onClick={() => { void handleDelete(deleteTarget); }} disabled={busy}>
                                {busy ? translate("mcpDeleting") : translate("mcpDelete")}
                            </button>
                        </div>
                    </div>
                </div>
            )}

            {showForm && (
                <div
                    className="modal-backdrop"
                    role="dialog"
                    aria-modal="true"
                    aria-label={editingServer ? translate("mcpEditServer") : translate("mcpRegisterServerTitle")}
                    {...makeBackdropProps(closeForm, backdropRef)}
                >
                    <div className="modal-content mcp-modal" onClick={(e) => e.stopPropagation()}>
                        <div className="modal-header">
                            <h3 className="mcp-modal__title">{editingServer ? translate("mcpEditServer") : translate("mcpRegisterServerTitle")}</h3>
                            <button type="button" className="btn-close mcp-modal__close" onClick={closeForm} aria-label={translate("close")}>
                                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M18 6 6 18" />
                                    <path d="m6 6 12 12" />
                                </svg>
                            </button>
                        </div>
                        <div className="modal-body mcp-tab-section">
                            <div className="form-group mcp-form-group">
                                <label className="form-label">{translate("mcpNameLabel")}</label>
                                <input className="form-input" value={formData.name} onChange={(e) => setFormData({ ...formData, name: e.target.value })} placeholder="my-mcp-server" spellCheck={false} />
                            </div>
                            <div className="form-group mcp-form-group">
                                <label className="form-label">{translate("mcpEndpointLabel")}</label>
                                <input className="form-input mcp-kv-input" value={formData.endpoint_url} onChange={(e) => setFormData({ ...formData, endpoint_url: e.target.value })} placeholder="https://mcp.example.com/v1" spellCheck={false} />
                            </div>
                            <div className="form-group mcp-form-group">
                                <label className="form-label">{translate("mcpAuthType")}</label>
                                <select className="form-input" value={formData.auth_type} onChange={(e) => setFormData({ ...formData, auth_type: e.target.value as MCPServerView["auth_type"] })}>
                                    <option value="none">{translate("mcpAuthNone")}</option>
                                    <option value="api_key">{translate("mcpAuthApiKey")}</option>
                                    <option value="bearer">{translate("mcpAuthBearer")}</option>
                                </select>
                            </div>
                            {editingServer?.capability && <MCPSecretRequirementsNotice requirements={secretRequirements} translate={translate} />}
                            {editingServer?.capability && (
                                <MCPSecretConfigurationEditor requirements={secretRequirements} inputs={secretInputs} onChange={setSecretInputs} translate={translate} />
                            )}
                            {formData.auth_type !== "none" && (
                                <div className="form-group mcp-form-group">
                                    <label className="form-label">{formData.auth_type === "api_key" ? translate("mcpAuthApiKey") : translate("mcpAuthBearer")}</label>
                                    <input className="form-input" type="password" value={formData.auth_secret} onChange={(e) => setFormData({ ...formData, auth_secret: e.target.value })} placeholder={formData.auth_type === "api_key" ? translate("mcpEnterApiKey") : translate("mcpEnterBearer")} spellCheck={false} />
                                </div>
                            )}
                            <div className="form-group mcp-form-group">
                                <div className="mcp-tools-head">
                                    <label className="form-label">{translate("mcpCustomHeaders")}</label>
                                    <button
                                        type="button"
                                        className="btn-secondary btn--xs"
                                        onClick={() => setHeaderPairs([...headerPairs, { key: "", value: "" }])}
                                    >
                                        + {translate("mcpAddHeader")}
                                    </button>
                                </div>
                                {headerPairs.length > 0 ? (
                                    <div className="mcp-kv-list">
                                        {headerPairs.map((pair, idx) => (
                                            <div key={idx} className="mcp-kv-row">
                                                <input
                                                    className="form-input mcp-kv-input mcp-kv-key"
                                                    value={pair.key}
                                                    onChange={(e) => {
                                                        const next = [...headerPairs];
                                                        next[idx] = { ...next[idx], key: e.target.value };
                                                        setHeaderPairs(next);
                                                    }}
                                                    placeholder="Header-Name"
                                                    spellCheck={false}
                                                />
                                                <input
                                                    className="form-input mcp-kv-input mcp-kv-val"
                                                    value={pair.value}
                                                    onChange={(e) => {
                                                        const next = [...headerPairs];
                                                        next[idx] = { ...next[idx], value: e.target.value };
                                                        setHeaderPairs(next);
                                                    }}
                                                    placeholder="value"
                                                    spellCheck={false}
                                                />
                                                <button
                                                    type="button"
                                                    className="btn-secondary mcp-icon-btn mcp-icon-btn--danger"
                                                    onClick={() => setHeaderPairs(headerPairs.filter((_, i) => i !== idx))}
                                                    title={translate("mcpRemoveRow")}
                                                    aria-label={translate("mcpRemoveRow")}
                                                >
                                                    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                                        <path d="M18 6 6 18" />
                                                        <path d="m6 6 12 12" />
                                                    </svg>
                                                </button>
                                            </div>
                                        ))}
                                    </div>
                                ) : (
                                    <div className="mcp-secret-editor__hint">{translate("mcpNoCustomHeaders")}</div>
                                )}
                            </div>
                            {formError && <div className="mcp-alert">{formError}</div>}
                        </div>
                        <div className="modal-footer">
                            <button type="button" className="btn-secondary" onClick={closeForm} disabled={busy}>{translate("cancel")}</button>
                            <button type="button" className="btn-primary" onClick={() => { void handleSubmit(); }} disabled={busy}>
                                {busy ? translate("mcpSubmitting") : editingServer ? translate("mcpSave") : translate("mcpRegister")}
                            </button>
                        </div>
                    </div>
                </div>
            )}

            {showJsonImport && (
                <MCPJsonImportModal
                    mode="remote"
                    jsonText={jsonText}
                    jsonError={jsonError}
                    busy={busy}
                    onChangeText={setJsonText}
                    onClearError={() => setJsonError("")}
                    onClose={() => setShowJsonImport(false)}
                    onImport={() => { void handleJsonImport(); }}
                    translate={translate}
                />
            )}
        </div>
    );
}
