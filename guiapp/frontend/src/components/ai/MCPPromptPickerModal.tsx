import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { GetMCPPrompt, ListAllMCPPrompts } from "../../../wailsjs/go/main/App";
import { localizeText } from "../../i18n";
import { Z } from "../ui/zIndex";
import type {
    AIAssistantMCPResourceRef,
    MCPPromptGetResult,
    MCPPromptView,
    MCPServerPromptEntry,
} from "../remote/MCPManagementTypes";
import type { Theme } from "./aiAssistantPanelTheme";

interface MCPPromptPickerModalProps {
    open: boolean;
    lang: string;
    theme: Theme;
    themeMode: "light" | "dark";
    onClose: () => void;
    onApplyPrompt: (expandedText: string, embeddedResources: AIAssistantMCPResourceRef[]) => void;
}

export function MCPPromptPickerModal({
    open,
    lang,
    theme: t,
    themeMode,
    onClose,
    onApplyPrompt,
}: MCPPromptPickerModalProps) {
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");
    const [entries, setEntries] = useState<MCPServerPromptEntry[]>([]);
    const [query, setQuery] = useState("");

    const [selected, setSelected] = useState<{ entry: MCPServerPromptEntry; prompt: MCPPromptView } | null>(null);
    const [args, setArgs] = useState<Record<string, string>>({});
    const [expanding, setExpanding] = useState(false);
    const [expandError, setExpandError] = useState("");
    const expandSeqRef = useRef(0);

    useEffect(() => {
        if (!open) {
            expandSeqRef.current += 1;
            setExpanding(false);
            return;
        }
        expandSeqRef.current += 1;
        setExpanding(false);
        let cancelled = false;
        setLoading(true);
        setError("");
        setSelected(null);
        setArgs({});
        setExpandError("");
        ListAllMCPPrompts()
            .then((res) => {
                if (cancelled) return;
                setEntries((res || []) as unknown as MCPServerPromptEntry[]);
            })
            .catch((err: unknown) => {
                if (cancelled) return;
                setError(String(err || "Failed to load MCP prompts"));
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
                const prompts = (entry.prompts || []).filter((p) => {
                    if (!q) return true;
                    return (
                        (p.name || "").toLowerCase().includes(q) ||
                        (p.description || "").toLowerCase().includes(q) ||
                        (entry.server_name || "").toLowerCase().includes(q)
                    );
                });
                return { ...entry, prompts };
            })
            .filter((entry) => entry.prompts.length > 0);
    }, [entries, query]);

    if (!open || typeof document === "undefined") return null;

    const dark = themeMode === "dark";
    const surfaceBg = dark ? t.inputBarBg : t.bg;
    const borderColor = t.inputBarBorder || t.fieldBorder;

    const handleExpandAndInsert = async (entry: MCPServerPromptEntry, prompt: MCPPromptView, argValues: Record<string, string>) => {
        const seq = ++expandSeqRef.current;
        setExpanding(true);
        setExpandError("");
        try {
            const cleanArgs: Record<string, string> = {};
            for (const [k, v] of Object.entries(argValues)) {
                if (v.trim() !== "") cleanArgs[k] = v;
            }
            const res = (await GetMCPPrompt(entry.server_id, prompt.name, cleanArgs)) as unknown as MCPPromptGetResult;
            if (expandSeqRef.current !== seq) return;
            const textParts: string[] = [];
            const embeddedResources: AIAssistantMCPResourceRef[] = [];
            for (const msg of res.messages || []) {
                if (msg.text && msg.text.trim()) {
                    textParts.push(msg.text.trim());
                }
                if (msg.embedded_resource?.uri) {
                    embeddedResources.push({
                        server_id: entry.server_id,
                        server_name: entry.server_name || entry.server_id,
                        uri: msg.embedded_resource.uri,
                        name: msg.embedded_resource.uri,
                        mime_type: msg.embedded_resource.mime_type,
                    });
                }
            }
            const expandedText = textParts.join("\n\n");
            onApplyPrompt(expandedText, embeddedResources);
            onClose();
        } catch (err: unknown) {
            if (expandSeqRef.current !== seq) return;
            setExpandError(String(err || "Failed to expand prompt"));
        } finally {
            if (expandSeqRef.current === seq) setExpanding(false);
        }
    };

    const handlePickPrompt = (entry: MCPServerPromptEntry, prompt: MCPPromptView) => {
        const promptArgs = prompt.arguments || [];
        if (promptArgs.length === 0) {
            void handleExpandAndInsert(entry, prompt, {});
            return;
        }
        setSelected({ entry, prompt });
        setArgs({});
        setExpandError("");
    };

    return createPortal(
        <div
            data-testid="mcp-prompt-picker-overlay"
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
                aria-label={localizeText(lang, "Use MCP Prompt", "使用 MCP 提示词模板")}
                data-testid="mcp-prompt-picker-dialog"
                style={{
                    width: "min(600px, 100%)",
                    maxHeight: "min(540px, 85vh)",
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
                        {selected
                            ? `${selected.entry.server_name || selected.entry.server_id}:${selected.prompt.name}`
                            : localizeText(lang, "Use MCP Prompt", "使用 MCP 提示词模板")}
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

                {!selected && (
                    <div style={{ padding: "10px 16px", borderBottom: `1px solid ${borderColor}` }}>
                        <input
                            type="search"
                            value={query}
                            onChange={(e) => setQuery(e.target.value)}
                            placeholder={localizeText(lang, "Search prompts or servers...", "搜索提示词模板或服务器...")}
                            autoFocus
                            data-testid="mcp-prompt-picker-search"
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
                )}

                <div style={{ flex: 1, overflowY: "auto", padding: "12px 16px", display: "flex", flexDirection: "column", gap: "12px" }}>
                    {loading && (
                        <div style={{ fontSize: "13px", color: t.textMuted, textAlign: "center", padding: "20px 0" }}>
                            {localizeText(lang, "Loading MCP prompts...", "正在加载 MCP 提示词...")}
                        </div>
                    )}
                    {!loading && error && (
                        <div style={{ fontSize: "12px", color: t.errorText, padding: "8px 10px", borderRadius: "8px", background: t.errorBg }}>
                            {error}
                        </div>
                    )}
                    {expandError && (
                        <div style={{ fontSize: "12px", color: t.errorText, padding: "8px 10px", borderRadius: "8px", background: t.errorBg }}>
                            {expandError}
                        </div>
                    )}

                    {!loading && !error && !selected && filteredEntries.length === 0 && (
                        <div style={{ fontSize: "13px", color: t.textMuted, textAlign: "center", padding: "24px 0" }}>
                            {entries.length === 0
                                ? localizeText(lang, "No MCP servers currently expose prompts.", "当前没有已连接的 MCP 服务器提供提示词模板。")
                                : localizeText(lang, "No matching prompts found.", "未找到匹配的 MCP 提示词。")}
                        </div>
                    )}

                    {!loading && !error && !selected && filteredEntries.map((entry) => (
                        <div key={entry.server_id} style={{ display: "flex", flexDirection: "column", gap: "6px" }}>
                            <div style={{ display: "flex", alignItems: "center", gap: "6px", fontSize: "12px", fontWeight: 600, color: t.textMuted }}>
                                <span>{entry.server_name || entry.server_id}</span>
                                <span style={{ fontSize: "10px", padding: "1px 6px", borderRadius: "999px", border: `1px solid ${borderColor}` }}>
                                    {entry.source === "local" ? "Local" : "Remote"}
                                </span>
                            </div>
                            {entry.prompts.map((prompt) => (
                                <button
                                    key={prompt.name}
                                    type="button"
                                    disabled={expanding}
                                    data-testid={`mcp-prompt-item-${prompt.name}`}
                                    onClick={() => handlePickPrompt(entry, prompt)}
                                    style={{
                                        display: "flex",
                                        flexDirection: "column",
                                        alignItems: "flex-start",
                                        gap: "3px",
                                        width: "100%",
                                        padding: "9px 11px",
                                        borderRadius: "8px",
                                        border: `1px solid ${borderColor}`,
                                        background: t.codeBlockBg,
                                        color: t.text,
                                        textAlign: "left",
                                        cursor: expanding ? "wait" : "pointer",
                                    }}
                                >
                                    <div style={{ display: "flex", alignItems: "center", gap: "6px", width: "100%" }}>
                                        <span style={{ fontWeight: 600, fontSize: "13px" }}>{prompt.name}</span>
                                        {(prompt.arguments || []).length > 0 && (
                                            <span style={{ fontSize: "11px", color: t.textMuted }}>
                                                ({(prompt.arguments || []).map((a) => `${a.name}${a.required ? "*" : ""}`).join(", ")})
                                            </span>
                                        )}
                                    </div>
                                    {prompt.description && (
                                        <div style={{ fontSize: "12px", color: t.textMuted }}>{prompt.description}</div>
                                    )}
                                </button>
                            ))}
                        </div>
                    ))}

                    {selected && (
                        <form
                            onSubmit={(e) => {
                                e.preventDefault();
                                void handleExpandAndInsert(selected.entry, selected.prompt, args);
                            }}
                            style={{ display: "flex", flexDirection: "column", gap: "10px" }}
                        >
                            {selected.prompt.description && (
                                <div style={{ fontSize: "12px", color: t.textMuted }}>{selected.prompt.description}</div>
                            )}
                            {(selected.prompt.arguments || []).map((arg) => (
                                <label key={arg.name} style={{ display: "flex", flexDirection: "column", gap: "4px", fontSize: "12px" }}>
                                    <span style={{ fontWeight: 600 }}>
                                        {arg.name}
                                        {arg.required && <span style={{ color: t.errorText }}> *</span>}
                                        {arg.description && <span style={{ fontWeight: 400, color: t.textMuted }}> — {arg.description}</span>}
                                    </span>
                                    <input
                                        type="text"
                                        required={arg.required}
                                        value={args[arg.name] || ""}
                                        onChange={(e) => setArgs((prev) => ({ ...prev, [arg.name]: e.target.value }))}
                                        data-testid={`mcp-prompt-arg-${arg.name}`}
                                        style={{
                                            padding: "7px 10px",
                                            borderRadius: "8px",
                                            border: `1px solid ${borderColor}`,
                                            background: t.fieldBg,
                                            color: t.text,
                                            fontSize: "13px",
                                        }}
                                    />
                                </label>
                            ))}
                            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", marginTop: "6px" }}>
                                <button
                                    type="button"
                                    onClick={() => {
                                        expandSeqRef.current += 1;
                                        setExpanding(false);
                                        setSelected(null);
                                        setExpandError("");
                                    }}
                                    style={{
                                        padding: "6px 12px",
                                        borderRadius: "7px",
                                        border: `1px solid ${borderColor}`,
                                        background: "transparent",
                                        color: t.text,
                                        fontSize: "12px",
                                        cursor: "pointer",
                                    }}
                                >
                                    {localizeText(lang, "Back", "返回")}
                                </button>
                                <button
                                    type="submit"
                                    disabled={expanding}
                                    data-testid="mcp-prompt-insert-submit"
                                    style={{
                                        padding: "6px 14px",
                                        borderRadius: "7px",
                                        border: "none",
                                        background: t.btnColor,
                                        color: "#fff",
                                        fontSize: "12px",
                                        fontWeight: 600,
                                        cursor: expanding ? "wait" : "pointer",
                                    }}
                                >
                                    {expanding
                                        ? localizeText(lang, "Expanding...", "正在展开...")
                                        : localizeText(lang, "Insert into input", "插入到输入框")}
                                </button>
                            </div>
                        </form>
                    )}
                </div>
            </div>
        </div>,
        document.body,
    );
}
