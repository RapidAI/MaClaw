import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ListAllMCPResources, ReadMCPResource } from "../../../wailsjs/go/main/App";
import { localizeText } from "../../i18n";
import { Z } from "../ui/zIndex";
import type {
    AIAssistantMCPResourceRef,
    MCPResourceReadResult,
    MCPResourceTemplateView,
    MCPResourceView,
    MCPServerResourceEntry,
} from "../remote/MCPManagementTypes";
import { expandURITemplate, extractURITemplateVars } from "../remote/MCPServerCapabilitiesPanel";
import type { Theme } from "./aiAssistantPanelTheme";

interface MCPResourcePickerModalProps {
    open: boolean;
    lang: string;
    theme: Theme;
    themeMode: "light" | "dark";
    onClose: () => void;
    onSelect: (ref: AIAssistantMCPResourceRef) => void;
}

export function MCPResourcePickerModal({
    open,
    lang,
    theme: t,
    themeMode,
    onClose,
    onSelect,
}: MCPResourcePickerModalProps) {
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");
    const [entries, setEntries] = useState<MCPServerResourceEntry[]>([]);
    const [query, setQuery] = useState("");

    const [previewKey, setPreviewKey] = useState<string | null>(null);
    const [previewLoading, setPreviewLoading] = useState(false);
    const [previewResult, setPreviewResult] = useState<MCPResourceReadResult | null>(null);
    const [previewError, setPreviewError] = useState("");

    const [activeTemplateKey, setActiveTemplateKey] = useState<string | null>(null);
    const [templateArgs, setTemplateArgs] = useState<Record<string, string>>({});
    const previewSeqRef = useRef(0);

    useEffect(() => {
        if (!open) {
            previewSeqRef.current += 1;
            return;
        }
        previewSeqRef.current += 1;
        let cancelled = false;
        setLoading(true);
        setError("");
        setPreviewKey(null);
        setPreviewResult(null);
        setPreviewError("");
        setActiveTemplateKey(null);
        setTemplateArgs({});
        ListAllMCPResources()
            .then((res) => {
                if (cancelled) return;
                setEntries((res || []) as unknown as MCPServerResourceEntry[]);
            })
            .catch((err: unknown) => {
                if (cancelled) return;
                setError(String(err || "Failed to load MCP resources"));
            })
            .finally(() => {
                if (!cancelled) setLoading(false);
            });
        return () => {
            cancelled = true;
        };
    }, [open]);

    useEffect(() => {
        if (!open) return;
        const onKeyDown = (e: KeyboardEvent) => {
            if (e.key === "Escape") {
                e.preventDefault();
                onClose();
            }
        };
        window.addEventListener("keydown", onKeyDown);
        return () => window.removeEventListener("keydown", onKeyDown);
    }, [open, onClose]);

    const filteredEntries = useMemo(() => {
        const q = query.trim().toLowerCase();
        return entries
            .map((entry) => {
                const resources = (entry.resources || []).filter((r) => {
                    if (!q) return true;
                    return (
                        (r.name || "").toLowerCase().includes(q) ||
                        (r.uri || "").toLowerCase().includes(q) ||
                        (r.description || "").toLowerCase().includes(q) ||
                        (entry.server_name || "").toLowerCase().includes(q)
                    );
                });
                const templates = (entry.resource_templates || []).filter((tpl) => {
                    if (!q) return true;
                    return (
                        (tpl.name || "").toLowerCase().includes(q) ||
                        (tpl.uri_template || "").toLowerCase().includes(q) ||
                        (tpl.description || "").toLowerCase().includes(q) ||
                        (entry.server_name || "").toLowerCase().includes(q)
                    );
                });
                return { ...entry, resources, resource_templates: templates };
            })
            .filter((entry) => entry.resources.length > 0 || entry.resource_templates.length > 0);
    }, [entries, query]);

    if (!open || typeof document === "undefined") return null;

    const dark = themeMode === "dark";
    const surfaceBg = dark ? t.inputBarBg : t.bg;
    const borderColor = t.inputBarBorder || t.fieldBorder;

    const handlePreview = async (serverId: string, uri: string) => {
        const key = `${serverId}::${uri}`;
        if (previewKey === key) {
            previewSeqRef.current += 1;
            setPreviewKey(null);
            setPreviewLoading(false);
            setPreviewResult(null);
            setPreviewError("");
            return;
        }
        const seq = ++previewSeqRef.current;
        setPreviewKey(key);
        setPreviewLoading(true);
        setPreviewResult(null);
        setPreviewError("");
        try {
            const res = (await ReadMCPResource(serverId, uri)) as unknown as MCPResourceReadResult;
            if (previewSeqRef.current !== seq) return;
            setPreviewResult(res);
        } catch (err: unknown) {
            if (previewSeqRef.current !== seq) return;
            setPreviewError(String(err || "Failed to read resource"));
        } finally {
            if (previewSeqRef.current === seq) setPreviewLoading(false);
        }
    };

    const handleAttachResource = (entry: MCPServerResourceEntry, res: MCPResourceView) => {
        onSelect({
            server_id: entry.server_id,
            server_name: entry.server_name || entry.server_id,
            uri: res.uri,
            name: res.name || res.uri,
            mime_type: res.mime_type,
        });
        onClose();
    };

    const handleAttachTemplate = (entry: MCPServerResourceEntry, tpl: MCPResourceTemplateView) => {
        const expanded = expandURITemplate(tpl.uri_template, templateArgs);
        onSelect({
            server_id: entry.server_id,
            server_name: entry.server_name || entry.server_id,
            uri: expanded,
            name: tpl.name ? `${tpl.name} (${expanded})` : expanded,
            mime_type: tpl.mime_type,
        });
        onClose();
    };

    return createPortal(
        <div
            data-testid="mcp-resource-picker-overlay"
            onPointerDown={(e) => {
                if (e.target === e.currentTarget) onClose();
            }}
            style={{
                position: "fixed",
                inset: 0,
                background: "rgba(15, 23, 42, 0.45)",
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                padding: "16px",
                zIndex: Z.overlay,
            }}
        >
            <div
                role="dialog"
                aria-modal="true"
                aria-label={localizeText(lang, "Attach MCP Resource", "附加 MCP 资源")}
                data-testid="mcp-resource-picker-dialog"
                style={{
                    width: "min(620px, 100%)",
                    maxHeight: "min(560px, 85vh)",
                    display: "flex",
                    flexDirection: "column",
                    borderRadius: "12px",
                    background: surfaceBg,
                    border: `1px solid ${borderColor}`,
                    color: t.text,
                    boxShadow: dark ? "0 20px 50px rgba(0,0,0,0.6)" : "0 20px 44px rgba(15,23,42,0.22)",
                    overflow: "hidden",
                }}
            >
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", padding: "12px 16px", borderBottom: `1px solid ${borderColor}` }}>
                    <div style={{ fontWeight: 600, fontSize: "14px" }}>
                        {localizeText(lang, "Attach MCP Resource", "附加 MCP 资源")}
                    </div>
                    <button
                        type="button"
                        onClick={onClose}
                        aria-label={localizeText(lang, "Close", "关闭")}
                        style={{ border: "none", background: "transparent", color: t.textMuted, cursor: "pointer", fontSize: "18px", lineHeight: 1 }}
                    >
                        ×
                    </button>
                </div>

                <div style={{ padding: "10px 16px", borderBottom: `1px solid ${borderColor}` }}>
                    <input
                        type="search"
                        value={query}
                        onChange={(e) => setQuery(e.target.value)}
                        placeholder={localizeText(lang, "Search resources, URIs, or servers...", "搜索资源名称、URI 或服务器...")}
                        autoFocus
                        data-testid="mcp-resource-picker-search"
                        style={{
                            width: "100%",
                            boxSizing: "border-box",
                            padding: "7px 10px",
                            borderRadius: "8px",
                            border: `1px solid ${borderColor}`,
                            background: t.fieldBg,
                            color: t.text,
                            fontSize: "13px",
                            outline: "none",
                        }}
                    />
                </div>

                <div style={{ flex: 1, overflowY: "auto", padding: "12px 16px", display: "flex", flexDirection: "column", gap: "12px" }}>
                    {loading && (
                        <div style={{ fontSize: "13px", color: t.textMuted, textAlign: "center", padding: "20px 0" }}>
                            {localizeText(lang, "Loading MCP resources...", "正在加载 MCP 资源...")}
                        </div>
                    )}
                    {!loading && error && (
                        <div style={{ fontSize: "12px", color: t.errorText, padding: "8px 10px", borderRadius: "8px", background: t.errorBg }}>
                            {error}
                        </div>
                    )}
                    {!loading && !error && filteredEntries.length === 0 && (
                        <div style={{ fontSize: "13px", color: t.textMuted, textAlign: "center", padding: "24px 0" }}>
                            {entries.length === 0
                                ? localizeText(lang, "No MCP servers currently expose resources.", "当前没有已连接的 MCP 服务器提供资源。")
                                : localizeText(lang, "No matching resources found.", "未找到匹配的 MCP 资源。")}
                        </div>
                    )}

                    {!loading && !error && filteredEntries.map((entry) => (
                        <div key={entry.server_id} style={{ display: "flex", flexDirection: "column", gap: "6px" }}>
                            <div style={{ display: "flex", alignItems: "center", gap: "6px", fontSize: "12px", fontWeight: 600, color: t.textMuted }}>
                                <span>{entry.server_name || entry.server_id}</span>
                                <span style={{ fontSize: "10px", padding: "1px 6px", borderRadius: "999px", border: `1px solid ${borderColor}` }}>
                                    {entry.source === "local" ? "Local" : "Remote"}
                                </span>
                            </div>

                            {entry.resources.map((res) => {
                                const key = `${entry.server_id}::${res.uri}`;
                                const isPreviewing = previewKey === key;
                                return (
                                    <div
                                        key={res.uri}
                                        style={{
                                            display: "flex",
                                            flexDirection: "column",
                                            gap: "6px",
                                            padding: "8px 10px",
                                            borderRadius: "8px",
                                            border: `1px solid ${borderColor}`,
                                            background: t.codeBlockBg,
                                        }}
                                    >
                                        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: "8px" }}>
                                            <div style={{ minWidth: 0, flex: 1 }}>
                                                <div style={{ fontSize: "13px", fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                                                    {res.name || res.uri}
                                                </div>
                                                <div style={{ fontSize: "11px", fontFamily: "monospace", color: t.textMuted, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                                                    {res.uri}
                                                </div>
                                                {res.description && (
                                                    <div style={{ fontSize: "12px", color: t.textMuted, marginTop: "2px" }}>
                                                        {res.description}
                                                    </div>
                                                )}
                                            </div>
                                            <div style={{ display: "flex", alignItems: "center", gap: "6px", flexShrink: 0 }}>
                                                <button
                                                    type="button"
                                                    onClick={() => handlePreview(entry.server_id, res.uri)}
                                                    style={{
                                                        padding: "4px 8px",
                                                        borderRadius: "6px",
                                                        border: `1px solid ${borderColor}`,
                                                        background: "transparent",
                                                        color: t.text,
                                                        fontSize: "12px",
                                                        cursor: "pointer",
                                                    }}
                                                >
                                                    {isPreviewing ? localizeText(lang, "Hide", "收起") : localizeText(lang, "Preview", "预览")}
                                                </button>
                                                <button
                                                    type="button"
                                                    data-testid={`mcp-attach-resource-${res.uri}`}
                                                    onClick={() => handleAttachResource(entry, res)}
                                                    style={{
                                                        padding: "4px 10px",
                                                        borderRadius: "6px",
                                                        border: "none",
                                                        background: t.btnColor,
                                                        color: "#fff",
                                                        fontSize: "12px",
                                                        fontWeight: 500,
                                                        cursor: "pointer",
                                                    }}
                                                >
                                                    {localizeText(lang, "Attach", "附加")}
                                                </button>
                                            </div>
                                        </div>

                                        {isPreviewing && (
                                            <div style={{ paddingTop: "6px", borderTop: `1px solid ${borderColor}`, fontSize: "12px" }}>
                                                {previewLoading && <span style={{ color: t.textMuted }}>{localizeText(lang, "Reading...", "正在读取...")}</span>}
                                                {!previewLoading && previewError && <span style={{ color: t.errorText }}>{previewError}</span>}
                                                {!previewLoading && !previewError && previewResult && (
                                                    <pre style={{ margin: 0, maxHeight: "140px", overflow: "auto", whiteSpace: "pre-wrap", wordBreak: "break-word", fontSize: "11px" }}>
                                                        {(previewResult.contents || []).map((c) => c.text || c.blob_summary || "[empty]").join("\n---\n")}
                                                    </pre>
                                                )}
                                            </div>
                                        )}
                                    </div>
                                );
                            })}

                            {entry.resource_templates.map((tpl) => {
                                const tplKey = `${entry.server_id}::tpl::${tpl.uri_template}`;
                                const isEditing = activeTemplateKey === tplKey;
                                const vars = extractURITemplateVars(tpl.uri_template);
                                return (
                                    <div
                                        key={tpl.uri_template}
                                        style={{
                                            display: "flex",
                                            flexDirection: "column",
                                            gap: "6px",
                                            padding: "8px 10px",
                                            borderRadius: "8px",
                                            border: `1px dashed ${borderColor}`,
                                            background: t.codeBlockBg,
                                        }}
                                    >
                                        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: "8px" }}>
                                            <div style={{ minWidth: 0, flex: 1 }}>
                                                <div style={{ fontSize: "13px", fontWeight: 600 }}>
                                                    {tpl.name || tpl.uri_template}
                                                </div>
                                                <div style={{ fontSize: "11px", fontFamily: "monospace", color: t.textMuted }}>
                                                    {tpl.uri_template}
                                                </div>
                                                {tpl.description && (
                                                    <div style={{ fontSize: "12px", color: t.textMuted, marginTop: "2px" }}>
                                                        {tpl.description}
                                                    </div>
                                                )}
                                            </div>
                                            <button
                                                type="button"
                                                onClick={() => {
                                                    if (isEditing) {
                                                        setActiveTemplateKey(null);
                                                    } else {
                                                        setActiveTemplateKey(tplKey);
                                                        setTemplateArgs({});
                                                    }
                                                }}
                                                style={{
                                                    padding: "4px 10px",
                                                    borderRadius: "6px",
                                                    border: `1px solid ${borderColor}`,
                                                    background: "transparent",
                                                    color: t.text,
                                                    fontSize: "12px",
                                                    cursor: "pointer",
                                                    flexShrink: 0,
                                                }}
                                            >
                                                {isEditing ? localizeText(lang, "Cancel", "取消") : localizeText(lang, "Fill URI", "填写参数")}
                                            </button>
                                        </div>

                                        {isEditing && (
                                            <div style={{ display: "flex", flexDirection: "column", gap: "6px", paddingTop: "6px", borderTop: `1px solid ${borderColor}` }}>
                                                {vars.map((v) => (
                                                    <label key={v} style={{ display: "flex", alignItems: "center", gap: "8px", fontSize: "12px" }}>
                                                        <span style={{ minWidth: "90px", fontFamily: "monospace", color: t.textMuted }}>{v}</span>
                                                        <input
                                                            type="text"
                                                            value={templateArgs[v] || ""}
                                                            onChange={(e) => setTemplateArgs((prev) => ({ ...prev, [v]: e.target.value }))}
                                                            style={{
                                                                flex: 1,
                                                                padding: "4px 8px",
                                                                borderRadius: "6px",
                                                                border: `1px solid ${borderColor}`,
                                                                background: t.fieldBg,
                                                                color: t.text,
                                                                fontSize: "12px",
                                                            }}
                                                        />
                                                    </label>
                                                ))}
                                                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: "8px" }}>
                                                    <span style={{ fontSize: "11px", fontFamily: "monospace", color: t.textMuted, overflow: "hidden", textOverflow: "ellipsis" }}>
                                                        {expandURITemplate(tpl.uri_template, templateArgs)}
                                                    </span>
                                                    <button
                                                        type="button"
                                                        onClick={() => handleAttachTemplate(entry, tpl)}
                                                        style={{
                                                            padding: "4px 10px",
                                                            borderRadius: "6px",
                                                            border: "none",
                                                            background: t.btnColor,
                                                            color: "#fff",
                                                            fontSize: "12px",
                                                            fontWeight: 500,
                                                            cursor: "pointer",
                                                            flexShrink: 0,
                                                        }}
                                                    >
                                                        {localizeText(lang, "Attach", "附加")}
                                                    </button>
                                                </div>
                                            </div>
                                        )}
                                    </div>
                                );
                            })}
                        </div>
                    ))}
                </div>
            </div>
        </div>,
        document.body,
    );
}
