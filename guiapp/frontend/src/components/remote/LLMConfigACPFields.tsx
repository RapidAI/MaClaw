import { useCallback, useEffect, useState } from "react";
import { DiscoverLocalACPProviders, FetchProviderModels } from "../../../wailsjs/go/main/App";
import { colors } from "./styles";
import { inputStyle, isACPProvider, labelStyle, type LLMProvider } from "./LLMConfigPanelShared";

type Translate = (en: string, zhHans: string, zhHant?: string) => string;

export interface ACPProviderCandidate {
    id: string;
    name: string;
    url: string;
    kind?: string; // "acp" or "cli"
    command: string;
    args?: string[];
    cwd?: string;
    source?: string;
    available: boolean;
    detail?: string;
}

function uniqueProviderName(base: string, existing: LLMProvider[]): string {
    const clean = base.trim() || "ACP";
    const used = new Set(existing.map(p => (p.name || "").trim().toLowerCase()));
    if (!used.has(clean.toLowerCase())) return clean;
    for (let n = 2; n < 1000; n++) {
        const candidate = `${clean} ${n}`;
        if (!used.has(candidate.toLowerCase())) return candidate;
    }
    return `${clean} ${Date.now()}`;
}

function uniqueACPURL(baseURL: string, baseID: string, existing: LLMProvider[]): string {
    const raw = (baseURL || `acp://${baseID || "acp"}`).trim();
    const used = new Set(existing.filter(isACPProvider).map(p => (p.url || "").trim().toLowerCase()));
    if (!used.has(raw.toLowerCase())) return raw;
    for (let n = 2; n < 1000; n++) {
        const candidate = `${raw}-${n}`;
        if (!used.has(candidate.toLowerCase())) return candidate;
    }
    return `${raw}-${Date.now()}`;
}

export function buildACPProviderFromCandidate(
    candidate: ACPProviderCandidate,
    existing: LLMProvider[],
): LLMProvider {
    const id = String(candidate.id || "acp").trim().toLowerCase() || "acp";
    const name = uniqueProviderName(candidate.name || id, existing);
    const url = uniqueACPURL(candidate.url || `acp://${id}`, id, existing);
    return {
        name,
        url,
        key: "",
        model: "acp",
        protocol: "acp",
        is_custom: true,
        connection_test_passed: false,
        acp_command: String(candidate.command || "").trim(),
        acp_args: Array.isArray(candidate.args) ? candidate.args.map(s => String(s)) : [],
        acp_cwd: String(candidate.cwd || "").trim() || undefined,
    };
}

export function ACPProviderDiscoveryPicker({
    existingProviders,
    onAdd,
    t,
}: {
    existingProviders: LLMProvider[];
    onAdd: (provider: LLMProvider) => void;
    t: Translate;
}) {
    const [open, setOpen] = useState(false);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const [candidates, setCandidates] = useState<ACPProviderCandidate[]>([]);

    const scan = useCallback(async () => {
        setLoading(true);
        setError(null);
        try {
            const res = await DiscoverLocalACPProviders() as { ok?: boolean; candidates?: ACPProviderCandidate[]; error?: string } | null;
            if (!res || res.ok === false) {
                setError(String(res?.error || t("Failed to discover local ACP interfaces.", "发现本机 ACP 接口失败。", "發現本機 ACP 介面失敗。")));
                setCandidates([]);
                return;
            }
            setCandidates(Array.isArray(res.candidates) ? res.candidates : []);
        } catch (err) {
            setError(String((err as { message?: string })?.message || err || ""));
            setCandidates([]);
        } finally {
            setLoading(false);
        }
    }, [t]);

    const toggle = useCallback(() => {
        if (open) {
            setOpen(false);
            return;
        }
        setOpen(true);
        void scan();
    }, [open, scan]);

    const isAlreadyAdded = (candidate: ACPProviderCandidate) => {
        const targetURL = (candidate.url || `acp://${candidate.id}`).trim().toLowerCase();
        return existingProviders.some(p =>
            isACPProvider(p) && (p.url || "").trim().toLowerCase() === targetURL,
        );
    };

    const addCustomBlank = () => {
        onAdd(buildACPProviderFromCandidate({
            id: "custom-acp",
            name: t("Local ACP", "本机 ACP", "本機 ACP"),
            url: "acp://custom-acp",
            command: "",
            args: [],
            available: false,
        }, existingProviders));
        setOpen(false);
    };

    return (
        <>
            <button
                type="button"
                className="llm-config-provider-chip llm-config-provider-chip--add-acp"
                data-testid="add-local-acp-provider-btn"
                onClick={toggle}
            >
                {t("+ Local ACP", "+ 本机 ACP", "+ 本機 ACP")}
            </button>
            {open && (
                <div
                    data-testid="local-acp-discovery-panel"
                    style={{
                        gridColumn: "1 / -1",
                        flexBasis: "100%",
                        marginTop: 6,
                        padding: "10px 12px",
                        border: `1px solid ${colors.border}`,
                        borderRadius: "var(--radius-md, 8px)",
                        background: colors.surface,
                        width: "100%",
                        boxSizing: "border-box",
                    }}
                >
                    <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 8, gap: 8 }}>
                        <span style={{ fontSize: "0.76rem", fontWeight: 600, color: colors.text }}>
                            {t("Discovered local ACP / CLI agents", "已发现的本机 ACP / CLI Agent", "已發現的本機 ACP / CLI Agent")}
                        </span>
                        <div style={{ display: "flex", gap: 6 }}>
                            <button
                                type="button"
                                className="llm-config-option-btn"
                                onClick={() => { void scan(); }}
                                disabled={loading}
                            >
                                {loading ? t("Scanning...", "扫描中...", "掃描中...") : t("Rescan", "重新扫描", "重新掃描")}
                            </button>
                            <button
                                type="button"
                                className="llm-config-option-btn"
                                onClick={addCustomBlank}
                            >
                                {t("Manual ACP", "手动添加", "手動新增")}
                            </button>
                            <button
                                type="button"
                                className="llm-config-option-btn"
                                onClick={() => setOpen(false)}
                            >
                                {t("Close", "关闭", "關閉")}
                            </button>
                        </div>
                    </div>

                    {error && (
                        <div role="alert" style={{ fontSize: "0.72rem", color: "#dc2626", marginBottom: 6 }}>
                            {error}
                        </div>
                    )}

                    {!loading && !error && candidates.length === 0 && (
                        <div style={{ fontSize: "0.72rem", color: colors.textMuted, lineHeight: 1.5 }}>
                            {t(
                                "No local ACP executables were found on PATH or in the local ACP registry. You can click \"Manual ACP\" to enter a command path.",
                                "未在 PATH 或本地 ACP 注册表中检测到可用的 ACP 接口。可点击「手动添加」填写启动命令。",
                                "未在 PATH 或本機 ACP 註冊表中偵測到可用的 ACP 介面。可點擊「手動新增」填寫啟動命令。",
                            )}
                        </div>
                    )}

                    {candidates.length > 0 && (
                        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
                            {candidates.map(c => {
                                const added = isAlreadyAdded(c);
                                return (
                                    <div
                                        key={`${c.source || "acp"}-${c.id}`}
                                        data-testid={`local-acp-candidate-${c.id}`}
                                        style={{
                                            display: "flex",
                                            justifyContent: "space-between",
                                            alignItems: "center",
                                            gap: 10,
                                            padding: "6px 8px",
                                            border: `1px solid ${colors.border}`,
                                            borderRadius: 6,
                                        }}
                                    >
                                        <div style={{ minWidth: 0, flex: 1 }}>
                                            <div style={{ fontSize: "0.76rem", fontWeight: 500, color: colors.text, display: "flex", alignItems: "center", gap: 6 }}>
                                                <span>{c.name}</span>
                                                <span style={{ fontSize: "0.62rem", padding: "1px 5px", borderRadius: 4, border: `1px solid ${colors.border}`, color: colors.textSecondary, textTransform: "uppercase" }}>
                                                    {c.kind === "cli" ? "CLI" : "ACP"}
                                                </span>
                                                <span style={{ fontSize: "0.66rem", color: colors.textMuted }}>
                                                    {c.url}
                                                </span>
                                                {added && (
                                                    <span style={{ fontSize: "0.66rem", color: colors.textSecondary }}>
                                                        {t("(added)", "（已添加）", "（已新增）")}
                                                    </span>
                                                )}
                                            </div>
                                            <div style={{ fontSize: "0.68rem", color: colors.textMuted, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                                                {c.command}{c.args && c.args.length > 0 ? ` ${c.args.join(" ")}` : ""}
                                            </div>
                                        </div>
                                        <button
                                            type="button"
                                            className="llm-config-option-btn"
                                            data-testid={`local-acp-add-${c.id}`}
                                            onClick={() => {
                                                onAdd(buildACPProviderFromCandidate(c, existingProviders));
                                                setOpen(false);
                                            }}
                                        >
                                            {added ? t("Add another", "再添加一个", "再新增一個") : t("Add", "添加", "新增")}
                                        </button>
                                    </div>
                                );
                            })}
                        </div>
                    )}
                </div>
            )}
        </>
    );
}

export function LLMConfigACPFields({
    provider,
    onChange,
    onRemove,
    t,
}: {
    provider: LLMProvider;
    onChange: (patch: Partial<LLMProvider>) => void;
    onRemove: () => void;
    t: Translate;
}) {
    const serializedArgs = (provider.acp_args || []).join("\n");
    const [argsDraft, setArgsDraft] = useState(serializedArgs);
    const [fetchingModels, setFetchingModels] = useState(false);
    const [fetchModelsError, setFetchModelsError] = useState<string | null>(null);
    const savedModels = Array.isArray(provider.models) ? provider.models.filter(Boolean) : [];
    useEffect(() => {
        setArgsDraft(prev => {
            const prevNorm = prev.split(/\r?\n/).map(s => s.trim()).filter(Boolean).join("\n");
            return prevNorm === serializedArgs ? prev : serializedArgs;
        });
    }, [provider.url, provider.name, serializedArgs]);
    const handleFetchModels = useCallback(async () => {
        setFetchingModels(true);
        setFetchModelsError(null);
        try {
            const items = await FetchProviderModels(provider.url || "acp://pi", "", "acp", "", provider.name || "");
            const ids = Array.isArray(items)
                ? items.map(item => String(item?.id || "").trim()).filter(Boolean)
                : [];
            if (ids.length === 0) {
                setFetchModelsError(t("No models returned by this ACP/CLI provider.", "未获取到可用模型列表。", "未取得可用模型清單。"));
                return;
            }
            const nextModel = (!provider.model || provider.model === "acp" || !ids.includes(provider.model))
                ? ids[0]
                : provider.model;
            onChange({ models: ids, model: nextModel });
        } catch (err) {
            setFetchModelsError(String((err as { message?: string })?.message || err || ""));
        } finally {
            setFetchingModels(false);
        }
    }, [onChange, provider.model, provider.name, provider.url, t]);
    return (
        <div data-testid="llm-config-acp-fields" className="llm-config-form-columns">
            <div className="llm-config-form-section">
                <div className="llm-config-form-section__head">
                    <div className="llm-config-form-section__title">
                        {t("Local ACP Connection", "本机 ACP 连接", "本機 ACP 連接")}
                    </div>
                    <button
                        type="button"
                        className="llm-config-option-btn"
                        data-testid="llm-config-acp-remove-btn"
                        onClick={onRemove}
                        style={{ color: "#dc2626" }}
                    >
                        {t("Remove", "删除", "刪除")}
                    </button>
                </div>

                <div className="llm-config-form-row">
                    <div style={{ marginBottom: 10 }}>
                        <label style={labelStyle}>{t("Provider Name", "服务商名称", "服務商名稱")}</label>
                        <input
                            style={inputStyle}
                            value={provider.name}
                            onChange={e => onChange({ name: e.target.value })}
                            placeholder={t("e.g. Antigravity ACP", "例如 Antigravity ACP")}
                            autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off"
                        />
                    </div>
                    <div style={{ marginBottom: 10 }}>
                        <label style={labelStyle}>{t("ACP Identifier (URL)", "ACP 标识 (URL)", "ACP 標識 (URL)")}</label>
                        <input
                            style={inputStyle}
                            value={provider.url}
                            onChange={e => onChange({ url: e.target.value })}
                            placeholder="acp://antigravity"
                            autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off"
                        />
                    </div>
                </div>

                <div style={{ marginBottom: 10 }}>
                    <label style={labelStyle}>{t("Executable Command (absolute path)", "启动命令（绝对路径）", "啟動命令（絕對路徑）")}</label>
                    <input
                        style={inputStyle}
                        value={provider.acp_command || ""}
                        onChange={e => onChange({ acp_command: e.target.value })}
                        placeholder="C:\\Users\\...\\agy.exe"
                        autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off"
                    />
                </div>
            </div>

            <div className="llm-config-form-section">
                <div className="llm-config-form-section__title">
                    {t("Launch Options", "启动参数", "啟動參數")}
                </div>

                <div style={{ marginBottom: 10 }}>
                    <label style={labelStyle}>{t("Arguments (one per line)", "参数（每行一个）", "參數（每行一個）")}</label>
                    <textarea
                        style={{ ...inputStyle, minHeight: 54, resize: "vertical" }}
                        value={argsDraft}
                        onChange={e => {
                            const raw = e.target.value;
                            setArgsDraft(raw);
                            const args = raw
                                .split(/\r?\n/)
                                .map(s => s.trim())
                                .filter(Boolean);
                            onChange({ acp_args: args });
                        }}
                        placeholder="acp"
                        autoCapitalize="off" autoCorrect="off" spellCheck={false}
                    />
                </div>

                <div style={{ marginBottom: 10 }}>
                    <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 4 }}>
                        <label style={{ ...labelStyle, marginBottom: 0 }}>
                            {t("Model (optional, used by CLI agents like Pi)", "模型（可选，供 Pi 等 CLI Agent 使用）", "模型（可選，供 Pi 等 CLI Agent 使用）")}
                        </label>
                        <button
                            type="button"
                            className="llm-config-option-btn"
                            data-testid="llm-config-acp-fetch-models-btn"
                            disabled={fetchingModels}
                            onClick={() => { void handleFetchModels(); }}
                        >
                            {fetchingModels ? t("Fetching...", "获取中...", "取得中...") : t("Fetch models", "获取模型", "取得模型")}
                        </button>
                    </div>
                    {savedModels.length > 0 ? (
                        <select
                            data-testid="llm-config-acp-model-select"
                            style={{ ...inputStyle, marginBottom: 6 }}
                            value={savedModels.includes(provider.model || "") ? (provider.model || "") : ""}
                            onChange={e => { if (e.target.value) onChange({ model: e.target.value }); }}
                        >
                            <option value="">{t("Select a model...", "请选择模型...", "請選擇模型...")}</option>
                            {savedModels.map(id => (
                                <option key={id} value={id}>{id}</option>
                            ))}
                        </select>
                    ) : null}
                    <input
                        style={inputStyle}
                        value={provider.model || ""}
                        onChange={e => onChange({ model: e.target.value })}
                        placeholder="acp"
                        autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off"
                    />
                    {fetchModelsError && (
                        <div role="alert" style={{ fontSize: "0.68rem", color: "#dc2626", marginTop: 4 }}>
                            {fetchModelsError}
                        </div>
                    )}
                </div>

                <div style={{ marginBottom: 10 }}>
                    <label style={labelStyle}>{t("Working Directory (optional)", "工作目录（可选）", "工作目錄（可選）")}</label>
                    <input
                        style={inputStyle}
                        value={provider.acp_cwd || ""}
                        onChange={e => onChange({ acp_cwd: e.target.value })}
                        placeholder={t("Leave empty to use default", "留空使用默认目录", "留空使用預設目錄")}
                        autoCapitalize="off" autoCorrect="off" spellCheck={false} autoComplete="off"
                    />
                </div>

                <p style={{ fontSize: "0.68rem", color: colors.textMuted, margin: "4px 0 0 0", lineHeight: 1.4 }}>
                    {t(
                        "Reuses the agent's already-logged-in local identity over ACP/CLI without copying API keys. Multiple ACP/CLI providers can be added and tested independently.",
                        "通过本机 ACP/CLI 复用对应 Agent 已登录的身份，无需复制 API Key。支持同时添加多个并分别验证。",
                        "透過本機 ACP/CLI 複用對應 Agent 已登入的身分，無需複製 API Key。支援同時新增多個並分別驗證。",
                    )}
                </p>
            </div>
        </div>
    );
}
