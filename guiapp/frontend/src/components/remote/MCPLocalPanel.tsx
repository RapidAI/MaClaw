import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
    GetLocalMCPServerStatuses,
    ListLocalMCPServers,
    RegisterLocalMCPServer,
    RetryMCPRuntimeSync,
    SetLocalMCPAutoStart,
    UnregisterLocalMCPServer,
    UpdateLocalMCPServer,
} from "../../../wailsjs/go/main/App";
import { corelib } from "../../../wailsjs/go/models";
import { parseRelaxedJson } from "./MCPJsonImportParser";
import { MCPJsonImportModal } from "./MCPJsonImportModal";
import {
    emptyLocalServer,
    makeBackdropProps,
    type LocalMCPServer,
} from "./MCPManagementTypes";
import { MCPServerCapabilitiesPanel } from "./MCPServerCapabilitiesPanel";
import { useModalEscapeClose } from "./useModalEscapeClose";

type StatusFilter = "all" | "running" | "stopped" | "disabled";

type Props = {
    translate: (key: string) => string;
    onSummaryChange?: (summary: {
        localCount: number;
        localRunning: number;
        localAttention: number;
    }) => void;
    onMutated?: () => void;
};

export function MCPLocalPanel({ translate, onSummaryChange, onMutated }: Props) {
    const [servers, setServers] = useState<LocalMCPServer[]>([]);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");
    const [busy, setBusy] = useState(false);
    const [statusMap, setStatusMap] = useState<Record<string, boolean>>({});
    const [capCountMap, setCapCountMap] = useState<Record<string, { tools?: number; resources?: number; prompts?: number }>>({});
    const [expandedServerId, setExpandedServerId] = useState<string | null>(null);
    const [searchQuery, setSearchQuery] = useState("");
    const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
    const [copiedId, setCopiedId] = useState<string | null>(null);
    const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const syncTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const [showForm, setShowForm] = useState(false);
    const [editingServer, setEditingServer] = useState<LocalMCPServer | null>(null);
    const [formData, setFormData] = useState<LocalMCPServer>({ ...emptyLocalServer });
    const [formError, setFormError] = useState("");
    const [argsText, setArgsText] = useState("");
    const [envPairs, setEnvPairs] = useState<{ key: string; value: string }[]>([]);
    const [deleteTarget, setDeleteTarget] = useState<LocalMCPServer | null>(null);
    const [showJsonImport, setShowJsonImport] = useState(false);
    const [jsonText, setJsonText] = useState("");
    const [jsonError, setJsonError] = useState("");
    const backdropRef = useRef(false);

    const serversRef = useRef<LocalMCPServer[]>([]);
    const statusMapRef = useRef<Record<string, boolean>>({});
    const onSummaryChangeRef = useRef(onSummaryChange);
    onSummaryChangeRef.current = onSummaryChange;
    const onMutatedRef = useRef(onMutated);
    onMutatedRef.current = onMutated;

    const emitLocalSummary = useCallback((list: LocalMCPServer[], map: Record<string, boolean>) => {
        const cb = onSummaryChangeRef.current;
        if (!cb) return;
        const running = list.filter((s) => !s.disabled && map[s.id]).length;
        const attention = list.filter(
            (s) => !!s.runtime_sync_status || (!s.disabled && !map[s.id]),
        ).length;
        cb({ localCount: list.length, localRunning: running, localAttention: attention });
    }, []);

    const fetchStatuses = useCallback(async (targetList?: LocalMCPServer[]) => {
        try {
            const statuses = await GetLocalMCPServerStatuses();
            const map: Record<string, boolean> = {};
            const counts: Record<string, { tools?: number; resources?: number; prompts?: number }> = {};
            if (Array.isArray(statuses)) {
                for (const s of statuses as Array<{ id: string; running: boolean; tool_count?: number; resource_count?: number; prompt_count?: number }>) {
                    map[s.id] = s.running;
                    counts[s.id] = {
                        tools: s.tool_count,
                        resources: s.resource_count,
                        prompts: s.prompt_count,
                    };
                }
            }
            statusMapRef.current = map;
            setStatusMap(map);
            setCapCountMap(counts);
            emitLocalSummary(targetList ?? serversRef.current, map);
        } catch {
            // Ignore status polling failures in headless or offline contexts.
        }
    }, [emitLocalSummary]);

    const loadData = useCallback(async () => {
        setLoading(true);
        setError("");
        try {
            const list = await ListLocalMCPServers();
            const normalized = Array.isArray(list)
                ? (list as unknown as LocalMCPServer[]).map((s) => ({
                    ...s,
                    args: s.args ?? [],
                    env: s.env ?? {},
                    disabled: s.disabled ?? false,
                    source: s.source as LocalMCPServer["source"],
                    runtime_sync_status: s.runtime_sync_status === "pending" || s.runtime_sync_status === "needs_review"
                        ? s.runtime_sync_status
                        : undefined,
                }))
                : [];
            serversRef.current = normalized;
            setServers(normalized);
            emitLocalSummary(normalized, statusMapRef.current);
            await fetchStatuses(normalized);
        } catch (err) {
            setError(String(err));
        } finally {
            setLoading(false);
        }
    }, [fetchStatuses, emitLocalSummary]);

    const reloadLocalState = useCallback(async () => {
        setError("");
        // Persist/CRUD actions reconcile only the operated server on the
        // backend; they must not run a full local sync here, because a generic
        // sync starts every enabled local server and an import/edit/delete of
        // one entry would launch unrelated servers.
        await loadData();
        onMutatedRef.current?.();
        if (syncTimerRef.current) clearTimeout(syncTimerRef.current);
        syncTimerRef.current = setTimeout(() => { void fetchStatuses(); }, 1500);
    }, [loadData, fetchStatuses]);

    useEffect(() => {
        void loadData();
        if (syncTimerRef.current) clearTimeout(syncTimerRef.current);
        syncTimerRef.current = setTimeout(() => { void fetchStatuses(); }, 1500);
    }, [loadData, fetchStatuses]);

    useEffect(() => {
        return () => {
            if (syncTimerRef.current) clearTimeout(syncTimerRef.current);
            if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
        };
    }, []);

    const counts = useMemo(() => {
        let running = 0;
        let stopped = 0;
        let disabled = 0;
        for (const s of servers) {
            if (s.disabled) disabled++;
            else if (statusMap[s.id]) running++;
            else stopped++;
        }
        return { all: servers.length, running, stopped, disabled };
    }, [servers, statusMap]);

    const filteredServers = useMemo(() => {
        const q = searchQuery.trim().toLowerCase();
        return servers.filter((s) => {
            if (statusFilter === "disabled" && !s.disabled) return false;
            if (statusFilter === "running" && (s.disabled || !statusMap[s.id])) return false;
            if (statusFilter === "stopped" && (s.disabled || statusMap[s.id])) return false;
            if (!q) return true;
            const hay = [s.name, s.command, ...(s.args || []), ...Object.keys(s.env || {})].join(" ").toLowerCase();
            return hay.includes(q);
        });
    }, [servers, statusMap, statusFilter, searchQuery]);

    const openCreateForm = () => {
        setEditingServer(null);
        setFormData({ ...emptyLocalServer });
        setArgsText("");
        setEnvPairs([]);
        setFormError("");
        setShowForm(true);
    };

    const openEditForm = (server: LocalMCPServer) => {
        setEditingServer(server);
        setFormData({ ...server });
        setArgsText((server.args || []).join("\n"));
        setEnvPairs(Object.entries(server.env || {}).map(([key, value]) => ({ key, value })));
        setFormError("");
        setShowForm(true);
    };

    const closeForm = () => {
        setShowForm(false);
        setEditingServer(null);
        setFormError("");
    };

    useModalEscapeClose(showJsonImport, () => setShowJsonImport(false), busy);
    useModalEscapeClose(Boolean(deleteTarget), () => setDeleteTarget(null), busy);
    useModalEscapeClose(showForm, closeForm, busy);

    const handleSubmit = async () => {
        if (!formData.name.trim()) { setFormError(translate("mcpNameRequired")); return; }
        if (!formData.command.trim()) { setFormError(translate("mcpCommandRequired")); return; }
        const args = argsText.split("\n").map((s) => s.trim()).filter(Boolean);
        const env: Record<string, string> = {};
        for (const p of envPairs) {
            if (p.key.trim()) env[p.key.trim()] = p.value;
        }
        const entry: LocalMCPServer = { ...formData, args, env };
        setBusy(true);
        setFormError("");
        try {
            if (editingServer) {
                await UpdateLocalMCPServer(entry as unknown as corelib.LocalMCPServerEntry);
            } else {
                await RegisterLocalMCPServer(entry as unknown as corelib.LocalMCPServerEntry);
            }
            closeForm();
            await reloadLocalState();
        } catch (err) {
            setFormError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleDelete = async (server: LocalMCPServer) => {
        setBusy(true);
        try {
            await UnregisterLocalMCPServer(server.id);
            setDeleteTarget(null);
            await reloadLocalState();
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleToggleDisabled = async (server: LocalMCPServer) => {
        setBusy(true);
        try {
            await UpdateLocalMCPServer({ ...server, disabled: !server.disabled } as unknown as corelib.LocalMCPServerEntry);
            await reloadLocalState();
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleToggleAutoStart = async (server: LocalMCPServer) => {
        setBusy(true);
        try {
            await SetLocalMCPAutoStart(server.id, !server.auto_start);
            await reloadLocalState();
        } catch (err) {
            setError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleRuntimeRetry = async (server: LocalMCPServer) => {
        if (!window.confirm(translate("mcpRuntimeRetryConfirm"))) return;
        setBusy(true);
        setError("");
        try {
            await RetryMCPRuntimeSync(server.id, true);
            await reloadLocalState();
        } catch (err) {
            setError(String(err));
            await loadData();
        } finally {
            setBusy(false);
        }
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
        // Accept both standard "mcpServers" wrapper and Kiro/kitesurf-style "mcp" wrapper.
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
            setJsonError(translate("mcpJsonStructureError"));
            return;
        }
        const mcpServers = parsed.mcpServers || parsed.mcp || parsed;
        if (!mcpServers || typeof mcpServers !== "object" || Array.isArray(mcpServers)) {
            setJsonError(translate("mcpJsonStructureError"));
            return;
        }
        const entries = Object.entries(mcpServers) as [string, any][];
        if (entries.length === 0) {
            setJsonError(translate("mcpJsonStructureError"));
            return;
        }
        setBusy(true);
        try {
            for (const [name, cfg] of entries) {
                if (!cfg || typeof cfg !== "object" || Array.isArray(cfg)) {
                    throw new Error(translate("mcpJsonStructureError"));
                }
                let command = "";
                let args: string[] = [];
                if (Array.isArray(cfg.command)) {
                    const parts = cfg.command.map((p: any) => String(p));
                    command = parts[0] || "";
                    args = parts.slice(1);
                } else if (typeof cfg.command === "string") {
                    command = cfg.command;
                    args = Array.isArray(cfg.args) ? cfg.args.map((a: any) => String(a)) : [];
                }
                if (!command) {
                    throw new Error(translate("mcpJsonStructureError"));
                }
                const entry: LocalMCPServer = {
                    ...emptyLocalServer,
                    name,
                    command,
                    args,
                    env: typeof cfg.env === "object" && cfg.env ? cfg.env : {},
                    disabled: cfg.disabled === true || cfg.enabled === false,
                    // Import never auto-starts a local server: the operator
                    // starts it explicitly after reviewing the imported entry.
                    auto_start: false,
                };
                await RegisterLocalMCPServer(entry as unknown as corelib.LocalMCPServerEntry);
            }
            setShowJsonImport(false);
            setJsonText("");
            await reloadLocalState();
        } catch (err) {
            setJsonError(String(err));
        } finally {
            setBusy(false);
        }
    };

    const handleCopyCommand = async (server: LocalMCPServer) => {
        const cmd = [server.command, ...(server.args || [])].filter(Boolean).join(" ");
        try {
            await navigator.clipboard?.writeText(cmd);
            setCopiedId(server.id);
            if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
            copyTimerRef.current = setTimeout(() => setCopiedId((curr) => (curr === server.id ? null : curr)), 1600);
        } catch {
            // Clipboard unavailable
        }
    };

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
                            placeholder={translate("mcpSearchLocalPlaceholder")}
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
                        <div className="mcp-filter-group" role="group" aria-label={translate("mcpTabLocal")}>
                            {([
                                ["all", translate("mcpFilterAll"), counts.all],
                                ["running", translate("mcpFilterRunning"), counts.running],
                                ["stopped", translate("mcpFilterStopped"), counts.stopped],
                                ["disabled", translate("mcpFilterDisabled"), counts.disabled],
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
                        {translate("mcpAdd")}
                    </button>
                </div>
            </div>

            {loading && servers.length === 0 && (
                <div className="mcp-info-banner">{translate("mcpLoading")}</div>
            )}
            {error && <div className="mcp-alert">{error}</div>}

            {!loading && filteredServers.length > 0 && (
                <div className="mcp-list">
                    {filteredServers.map((s) => {
                        const isRunning = !s.disabled && !!statusMap[s.id];
                        const commandLine = [s.command, ...(s.args || [])].filter(Boolean).join(" ");
                        const envKeys = Object.keys(s.env || {});
                        return (
                            <div
                                key={s.id}
                                className={`mcp-card${s.disabled ? " mcp-card--muted" : ""}`}
                                data-testid={`mcp-local-card-${s.id}`}
                            >
                                <div className="mcp-card__head">
                                    <div className="mcp-card__identity">
                                        <div className={`mcp-card__icon${isRunning ? " mcp-card__icon--running" : ""}`} aria-hidden="true">
                                            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                                                <polyline points="4 17 10 11 4 5" />
                                                <line x1="12" y1="19" x2="20" y2="19" />
                                            </svg>
                                        </div>
                                        <div className="mcp-card__info">
                                            <div className="mcp-card__title-row">
                                                <span className="mcp-card__name">{s.name}</span>
                                                {s.disabled ? (
                                                    <span className="mcp-pill">{translate("mcpDisabled")}</span>
                                                ) : isRunning ? (
                                                    <span className="mcp-pill mcp-pill--success">
                                                        <span className="mcp-dot" aria-hidden="true" />
                                                        {translate("mcpRunning")}
                                                    </span>
                                                ) : (
                                                    <span className="mcp-pill mcp-pill--warning">
                                                        <span className="mcp-dot" aria-hidden="true" />
                                                        {translate("mcpNotRunning")}
                                                    </span>
                                                )}
                                                {s.runtime_sync_status && (
                                                    <span className="mcp-pill mcp-pill--warning" title={s.runtime_sync_last_error || undefined}>
                                                        {s.runtime_sync_status === "needs_review"
                                                            ? translate("mcpRuntimeNeedsReview")
                                                            : translate("mcpRuntimeSyncPending")}
                                                    </span>
                                                )}
                                                {s.managed && (
                                                    <span className="mcp-pill" title={translate("mcpCannotDeleteManaged")}>
                                                        {translate("mcpManagedLabel")}
                                                    </span>
                                                )}
                                            </div>
                                        </div>
                                    </div>
                                    <div className="mcp-card__right">
                                        <label className={`mcp-switch${busy ? " mcp-switch--disabled" : ""}`}>
                                            <input
                                                type="checkbox"
                                                role="switch"
                                                className="mcp-switch__input"
                                                checked={!s.disabled}
                                                disabled={busy}
                                                onChange={() => { void handleToggleDisabled(s); }}
                                                aria-label={translate("mcpToggleAriaLabel").replace("{name}", s.name)}
                                            />
                                            <span className="mcp-switch__track">
                                                <span className="mcp-switch__thumb" />
                                            </span>
                                            <span>{s.disabled ? translate("mcpEnable") : translate("mcpDisable")}</span>
                                        </label>
                                    </div>
                                </div>

                                <div className="mcp-cmd-well">
                                    <code className="mcp-cmd-well__code">{commandLine}</code>
                                    <button
                                        type="button"
                                        className="btn-secondary mcp-icon-btn"
                                        onClick={() => { void handleCopyCommand(s); }}
                                        title={copiedId === s.id ? translate("mcpCopied") : translate("mcpCopyCommand")}
                                        aria-label={copiedId === s.id ? translate("mcpCopied") : translate("mcpCopyCommand")}
                                    >
                                        {copiedId === s.id ? (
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

                                <div className="mcp-card__foot">
                                    <div className="mcp-card__foot-left">
                                        <label
                                            className={`mcp-switch${busy || s.disabled ? " mcp-switch--disabled" : ""}`}
                                            title={s.disabled ? translate("mcpAutoStartDisabledHint") : undefined}
                                        >
                                            <input
                                                type="checkbox"
                                                role="switch"
                                                className="mcp-switch__input"
                                                checked={!!s.auto_start}
                                                disabled={busy || s.disabled}
                                                onChange={() => { void handleToggleAutoStart(s); }}
                                                aria-label={`${s.name} ${translate("mcpAutoStartOn")}`}
                                            />
                                            <span className="mcp-switch__track">
                                                <span className="mcp-switch__thumb" />
                                            </span>
                                            <span>{translate("mcpAutoStartOn")}</span>
                                        </label>
                                        {envKeys.length > 0 && (
                                            <div className="mcp-env-keys" title={`${translate("mcpEnvVars")}: ${envKeys.join(", ")}`}>
                                                {envKeys.slice(0, 4).map((key) => (
                                                    <span key={key} className="mcp-env-chip">{key}</span>
                                                ))}
                                                {envKeys.length > 4 && (
                                                    <span className="mcp-env-chip">+{envKeys.length - 4}</span>
                                                )}
                                            </div>
                                        )}
                                    </div>
                                    <div className="mcp-card__actions">
                                        {!s.disabled && statusMap[s.id] && (
                                            <button
                                                type="button"
                                                className="btn-secondary mcp-card-btn"
                                                data-active={expandedServerId === s.id ? "true" : "false"}
                                                onClick={() => setExpandedServerId((prev) => (prev === s.id ? null : s.id))}
                                                disabled={busy}
                                            >
                                                {expandedServerId === s.id
                                                    ? translate("mcpCollapse")
                                                    : `${translate("mcpTools")}${capCountMap[s.id]?.resources || capCountMap[s.id]?.prompts ? ` · R:${capCountMap[s.id]?.resources ?? 0} · P:${capCountMap[s.id]?.prompts ?? 0}` : ""}`}
                                            </button>
                                        )}
                                        {s.runtime_sync_status && s.source === "marketplace" && s.capability && (
                                            <button type="button" className="btn-secondary mcp-card-btn" onClick={() => { void handleRuntimeRetry(s); }} disabled={busy}>
                                                {translate("mcpRuntimeRetry")}
                                            </button>
                                        )}
                                        <button type="button" className="btn-secondary mcp-card-btn" onClick={() => openEditForm(s)} disabled={busy}>
                                            {translate("mcpEdit")}
                                        </button>
                                        {!s.managed && (
                                            <button
                                                type="button"
                                                className="btn-secondary mcp-icon-btn mcp-icon-btn--danger"
                                                onClick={() => setDeleteTarget(s)}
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
                                {expandedServerId === s.id && (
                                    <MCPServerCapabilitiesPanel
                                        serverId={s.id}
                                        serverName={s.name}
                                        translate={translate}
                                    />
                                )}
                            </div>
                        );
                    })}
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
                            <polyline points="4 17 10 11 4 5" />
                            <line x1="12" y1="19" x2="20" y2="19" />
                        </svg>
                    </div>
                    <div className="mcp-empty__title">{translate("mcpNoLocalServers")}</div>
                    <div className="mcp-empty__hint">{translate("mcpEmptyLocalHint")}</div>
                    <div className="mcp-empty__actions">
                        <button type="button" className="btn-secondary mcp-action-btn" onClick={() => { setShowJsonImport(true); setJsonText(""); setJsonError(""); }} disabled={busy}>
                            {translate("mcpImportJson")}
                        </button>
                        <button type="button" className="btn-primary mcp-action-btn" onClick={openCreateForm} disabled={busy}>
                            {translate("mcpAdd")}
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
                                {translate("mcpConfirmDeleteLocal").replace("{name}", deleteTarget.name)}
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

            {showJsonImport && (
                <MCPJsonImportModal
                    mode="local"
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

            {showForm && (
                <div
                    className="modal-backdrop"
                    role="dialog"
                    aria-modal="true"
                    aria-label={editingServer ? translate("mcpEditLocalServer") : translate("mcpAddLocalServer")}
                    {...makeBackdropProps(closeForm, backdropRef)}
                >
                    <div className="modal-content mcp-modal" onClick={(e) => e.stopPropagation()}>
                        <div className="modal-header">
                            <h3 className="mcp-modal__title">{editingServer ? translate("mcpEditLocalServer") : translate("mcpAddLocalServer")}</h3>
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
                                <input className="form-input" value={formData.name} onChange={(e) => setFormData({ ...formData, name: e.target.value })} placeholder="brave-search" spellCheck={false} />
                            </div>
                            <div className="form-group mcp-form-group">
                                <label className="form-label">{translate("mcpCommandLabel")}</label>
                                <input className="form-input mcp-kv-input" value={formData.command} onChange={(e) => setFormData({ ...formData, command: e.target.value })} placeholder="npx" spellCheck={false} />
                            </div>
                            <div className="form-group mcp-form-group">
                                <label className="form-label">{translate("mcpArgsLabel")}</label>
                                <textarea
                                    className="form-input mcp-kv-input"
                                    rows={3}
                                    value={argsText}
                                    onChange={(e) => setArgsText(e.target.value)}
                                    placeholder={"-y\n@modelcontextprotocol/server-brave-search"}
                                    spellCheck={false}
                                />
                            </div>
                            <div className="form-group mcp-form-group">
                                <label className="form-label">{translate("mcpEnvLabel")}</label>
                                {envPairs.length > 0 && (
                                    <div className="mcp-kv-list">
                                        {envPairs.map((pair, idx) => (
                                            <div key={idx} className="mcp-kv-row">
                                                <input
                                                    className="form-input mcp-kv-input mcp-kv-key"
                                                    value={pair.key}
                                                    onChange={(e) => {
                                                        const next = [...envPairs];
                                                        next[idx] = { ...next[idx], key: e.target.value };
                                                        setEnvPairs(next);
                                                    }}
                                                    placeholder="KEY"
                                                    spellCheck={false}
                                                />
                                                <span className="mcp-kv-eq">=</span>
                                                <input
                                                    className="form-input mcp-kv-input mcp-kv-val"
                                                    value={pair.value}
                                                    onChange={(e) => {
                                                        const next = [...envPairs];
                                                        next[idx] = { ...next[idx], value: e.target.value };
                                                        setEnvPairs(next);
                                                    }}
                                                    placeholder="value"
                                                    spellCheck={false}
                                                />
                                                <button
                                                    type="button"
                                                    className="btn-secondary mcp-icon-btn mcp-icon-btn--danger"
                                                    onClick={() => setEnvPairs(envPairs.filter((_, i) => i !== idx))}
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
                                )}
                                <div>
                                    <button type="button" className="btn-secondary btn--xs" onClick={() => setEnvPairs([...envPairs, { key: "", value: "" }])}>
                                        + {translate("mcpAddEnvVar")}
                                    </button>
                                </div>
                            </div>
                            {editingServer && (
                                <label className="mcp-switch">
                                    <input
                                        type="checkbox"
                                        className="mcp-switch__input"
                                        checked={!!formData.auto_start}
                                        onChange={(e) => setFormData({ ...formData, auto_start: e.target.checked })}
                                    />
                                    <span className="mcp-switch__track">
                                        <span className="mcp-switch__thumb" />
                                    </span>
                                    <span>{translate("mcpAutoStartCheckbox")}</span>
                                </label>
                            )}
                            {formError && <div className="mcp-alert">{formError}</div>}
                        </div>
                        <div className="modal-footer">
                            <button type="button" className="btn-secondary" onClick={closeForm} disabled={busy}>{translate("cancel")}</button>
                            <button type="button" className="btn-primary" onClick={() => { void handleSubmit(); }} disabled={busy}>
                                {busy ? translate("mcpSubmitting") : editingServer ? translate("mcpSave") : translate("mcpAdd")}
                            </button>
                        </div>
                    </div>
                </div>
            )}
        </div>
    );
}
