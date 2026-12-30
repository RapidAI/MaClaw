import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
    GetMCPPrompt,
    ListMCPPrompts,
    ListMCPResources,
    ListMCPTools,
    ReadMCPResource,
} from "../../../wailsjs/go/main/App";
import type {
    MCPPromptGetResult,
    MCPPromptView,
    MCPResourceReadResult,
    MCPResourceTemplateView,
    MCPResourceView,
    MCPToolView,
} from "./MCPManagementTypes";

export type CapabilitiesTab = "tools" | "resources" | "prompts";

/**
 * Extracts Level-1 RFC 6570 `{var}` variable names from a URI template in order.
 */
export function extractURITemplateVars(template: string): string[] {
    const vars: string[] = [];
    const seen = new Set<string>();
    const re = /\{([^{}]+)\}/g;
    let m: RegExpExecArray | null;
    while ((m = re.exec(template)) !== null) {
        const name = m[1].trim();
        if (name && !seen.has(name)) {
            seen.add(name);
            vars.push(name);
        }
    }
    return vars;
}

/**
 * Replaces `{var}` placeholders in a URI template with percent-encoded values.
 */
export function expandURITemplate(template: string, values: Record<string, string>): string {
    return template.replace(/\{([^{}]+)\}/g, (_match, rawName: string) => {
        const key = rawName.trim();
        return encodeURIComponent((values[key] ?? "").trim());
    });
}

type Props = {
    serverId: string;
    serverName: string;
    translate: (key: string) => string;
    preloadedTools?: MCPToolView[];
    preloadedResources?: MCPResourceView[];
    preloadedTemplates?: MCPResourceTemplateView[];
    preloadedPrompts?: MCPPromptView[];
    toolsLoading?: boolean;
};

function MCPServerCapabilitiesPanelInner({
    serverId,
    serverName,
    translate,
    preloadedTools,
    preloadedResources,
    preloadedTemplates,
    preloadedPrompts,
    toolsLoading = false,
}: Props) {
    const [tab, setTab] = useState<CapabilitiesTab>("tools");
    const [toolQuery, setToolQuery] = useState("");
    const [tools, setTools] = useState<MCPToolView[]>(preloadedTools ?? []);
    const [resources, setResources] = useState<MCPResourceView[]>(preloadedResources ?? []);
    const [templates, setTemplates] = useState<MCPResourceTemplateView[]>(preloadedTemplates ?? []);
    const [prompts, setPrompts] = useState<MCPPromptView[]>(preloadedPrompts ?? []);
    const [loadingExtra, setLoadingExtra] = useState(false);

    // Resource read preview state
    const [previewingURI, setPreviewingURI] = useState<string | null>(null);
    const [resourcePreview, setResourcePreview] = useState<MCPResourceReadResult | null>(null);
    const [resourceError, setResourceError] = useState("");
    const [templateTarget, setTemplateTarget] = useState<MCPResourceTemplateView | null>(null);
    const [templateVars, setTemplateVars] = useState<Record<string, string>>({});

    // Prompt expand preview state
    const [promptTarget, setPromptTarget] = useState<MCPPromptView | null>(null);
    const [promptArgs, setPromptArgs] = useState<Record<string, string>>({});
    const [expandingPrompt, setExpandingPrompt] = useState(false);
    const [promptPreview, setPromptPreview] = useState<MCPPromptGetResult | null>(null);
    const [promptError, setPromptError] = useState("");
    const readSeqRef = useRef(0);
    const promptSeqRef = useRef(0);

    useEffect(() => {
        readSeqRef.current += 1;
        promptSeqRef.current += 1;
        setPreviewingURI(null);
        setResourcePreview(null);
        setResourceError("");
        setTemplateTarget(null);
        setTemplateVars({});
        setPromptTarget(null);
        setPromptArgs({});
        setExpandingPrompt(false);
        setPromptPreview(null);
        setPromptError("");
        setToolQuery("");
    }, [serverId]);

    useEffect(() => {
        if (preloadedTools) setTools(preloadedTools);
    }, [preloadedTools]);

    useEffect(() => {
        if (preloadedResources) setResources(preloadedResources);
    }, [preloadedResources]);

    useEffect(() => {
        if (preloadedTemplates) setTemplates(preloadedTemplates);
    }, [preloadedTemplates]);

    useEffect(() => {
        if (preloadedPrompts) setPrompts(preloadedPrompts);
    }, [preloadedPrompts]);

    useEffect(() => {
        let cancelled = false;
        setLoadingExtra(true);
        const tasks: Promise<void>[] = [];
        if (!preloadedTools && typeof ListMCPTools === "function") {
            tasks.push(
                ListMCPTools(serverId)
                    .then((res) => { if (!cancelled && Array.isArray(res)) setTools(res); })
                    .catch(() => {}),
            );
        }
        if (!preloadedResources && !preloadedTemplates && typeof ListMCPResources === "function") {
            tasks.push(
                ListMCPResources(serverId)
                    .then((res) => {
                        if (cancelled || !res) return;
                        if (Array.isArray(res.resources)) setResources(res.resources);
                        if (Array.isArray(res.resource_templates)) setTemplates(res.resource_templates);
                    })
                    .catch(() => {}),
            );
        }
        if (!preloadedPrompts && typeof ListMCPPrompts === "function") {
            tasks.push(
                ListMCPPrompts(serverId)
                    .then((res) => { if (!cancelled && Array.isArray(res)) setPrompts(res); })
                    .catch(() => {}),
            );
        }
        void Promise.all(tasks).finally(() => {
            if (!cancelled) setLoadingExtra(false);
        });
        return () => { cancelled = true; };
    }, [serverId, preloadedTools, preloadedResources, preloadedTemplates, preloadedPrompts]);

    const filteredTools = useMemo(() => {
        const q = toolQuery.trim().toLowerCase();
        if (!q) return tools;
        return tools.filter(
            (t) => t.name.toLowerCase().includes(q) || (t.description || "").toLowerCase().includes(q),
        );
    }, [tools, toolQuery]);

    const handleReadResource = useCallback(async (uri: string) => {
        const seq = ++readSeqRef.current;
        setPreviewingURI(uri);
        setResourceError("");
        setResourcePreview(null);
        try {
            const res = await ReadMCPResource(serverId, uri);
            if (readSeqRef.current !== seq) return;
            setResourcePreview(res as MCPResourceReadResult);
        } catch (err) {
            if (readSeqRef.current !== seq) return;
            setResourceError(err instanceof Error ? err.message : String(err));
        } finally {
            if (readSeqRef.current === seq) setPreviewingURI(null);
        }
    }, [serverId]);

    const handleExpandPrompt = useCallback(async (prompt: MCPPromptView, args: Record<string, string>) => {
        const seq = ++promptSeqRef.current;
        setExpandingPrompt(true);
        setPromptError("");
        setPromptPreview(null);
        try {
            const res = await GetMCPPrompt(serverId, prompt.name, args);
            if (promptSeqRef.current !== seq) return;
            setPromptPreview(res as MCPPromptGetResult);
        } catch (err) {
            if (promptSeqRef.current !== seq) return;
            setPromptError(err instanceof Error ? err.message : String(err));
        } finally {
            if (promptSeqRef.current === seq) setExpandingPrompt(false);
        }
    }, [serverId]);

    const resourceCount = resources.length + templates.length;

    const fallbackLabel = (key: string, fallback: string) => {
        const val = translate(key);
        return !val || val === key ? fallback : val;
    };

    return (
        <div className="mcp-detail-well" data-testid={`mcp-cap-panel-${serverId}`}>
            <div className="mcp-cap-tabs" role="tablist" aria-label={serverName}>
                <button
                    type="button"
                    role="tab"
                    aria-selected={tab === "tools"}
                    className={`mcp-cap-tab${tab === "tools" ? " mcp-cap-tab--active" : ""}`}
                    onClick={() => setTab("tools")}
                >
                    {fallbackLabel("mcpTools", "Tools")} ({tools.length})
                </button>
                <button
                    type="button"
                    role="tab"
                    aria-selected={tab === "resources"}
                    className={`mcp-cap-tab${tab === "resources" ? " mcp-cap-tab--active" : ""}`}
                    onClick={() => setTab("resources")}
                >
                    {fallbackLabel("mcpResources", "Resources")} ({resourceCount})
                </button>
                <button
                    type="button"
                    role="tab"
                    aria-selected={tab === "prompts"}
                    className={`mcp-cap-tab${tab === "prompts" ? " mcp-cap-tab--active" : ""}`}
                    onClick={() => setTab("prompts")}
                >
                    {fallbackLabel("mcpPrompts", "Prompts")} ({prompts.length})
                </button>
            </div>

            {tab === "tools" && (
                toolsLoading || (loadingExtra && tools.length === 0) ? (
                    <div className="mcp-secret-editor__hint">{translate("mcpLoadingTools")}</div>
                ) : tools.length > 0 ? (
                    <>
                        <div className="mcp-tools-head">
                            <span className="mcp-tools-head__title">
                                {translate("mcpToolList")} ({filteredTools.length}/{tools.length})
                            </span>
                            {tools.length > 6 && (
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
                )
            )}

            {tab === "resources" && (
                <div className="mcp-cap-section">
                    {resources.length === 0 && templates.length === 0 ? (
                        <div className="mcp-secret-editor__hint">
                            {fallbackLabel("mcpNoResources", "No resources exposed by this server")}
                        </div>
                    ) : (
                        <>
                            {resources.length > 0 && (
                                <div className="mcp-tools-grid">
                                    {resources.map((r) => (
                                        <div key={r.uri} className="mcp-tool-item mcp-cap-item">
                                            <div className="mcp-cap-item__head">
                                                <div className="mcp-tool-item__name">{r.name || r.uri}</div>
                                                <button
                                                    type="button"
                                                    className="btn-secondary mcp-card-btn"
                                                    disabled={previewingURI === r.uri}
                                                    onClick={() => { void handleReadResource(r.uri); }}
                                                >
                                                    {previewingURI === r.uri ? "..." : fallbackLabel("mcpPreview", "Preview")}
                                                </button>
                                            </div>
                                            <div className="mcp-cap-item__uri">
                                                <code>{r.uri}</code>
                                                {r.mime_type && <span className="mcp-pill">{r.mime_type}</span>}
                                            </div>
                                            {r.description && <div className="mcp-tool-item__desc">{r.description}</div>}
                                        </div>
                                    ))}
                                </div>
                            )}

                            {templates.length > 0 && (
                                <div className="mcp-cap-subsection">
                                    <div className="mcp-tools-head__title">
                                        {fallbackLabel("mcpResourceTemplates", "URI Templates")} ({templates.length})
                                    </div>
                                    <div className="mcp-tools-grid">
                                        {templates.map((rt) => (
                                            <div key={rt.uri_template} className="mcp-tool-item mcp-cap-item">
                                                <div className="mcp-cap-item__head">
                                                    <div className="mcp-tool-item__name">{rt.name || rt.uri_template}</div>
                                                    <button
                                                        type="button"
                                                        className="btn-secondary mcp-card-btn"
                                                        onClick={() => {
                                                            setTemplateTarget(rt);
                                                            setTemplateVars({});
                                                            setResourceError("");
                                                        }}
                                                    >
                                                        {fallbackLabel("mcpTryRead", "Try read")}
                                                    </button>
                                                </div>
                                                <div className="mcp-cap-item__uri">
                                                    <code>{rt.uri_template}</code>
                                                    {rt.mime_type && <span className="mcp-pill">{rt.mime_type}</span>}
                                                </div>
                                                {rt.description && <div className="mcp-tool-item__desc">{rt.description}</div>}
                                            </div>
                                        ))}
                                    </div>
                                </div>
                            )}

                            {templateTarget && (
                                <div className="mcp-cap-preview-box">
                                    <div className="mcp-cap-item__head">
                                        <strong>{templateTarget.name || templateTarget.uri_template}</strong>
                                        <button type="button" className="btn-secondary mcp-card-btn" onClick={() => setTemplateTarget(null)}>
                                            {fallbackLabel("close", "Close")}
                                        </button>
                                    </div>
                                    <div className="mcp-cap-form">
                                        {extractURITemplateVars(templateTarget.uri_template).map((v) => (
                                            <label key={v} className="mcp-cap-field">
                                                <span>{v}</span>
                                                <input
                                                    className="form-input"
                                                    value={templateVars[v] ?? ""}
                                                    onChange={(e) => setTemplateVars((prev) => ({ ...prev, [v]: e.target.value }))}
                                                    placeholder={v}
                                                    spellCheck={false}
                                                />
                                            </label>
                                        ))}
                                        <button
                                            type="button"
                                            className="btn-primary mcp-card-btn"
                                            onClick={() => {
                                                const uri = expandURITemplate(templateTarget.uri_template, templateVars);
                                                void handleReadResource(uri);
                                            }}
                                        >
                                            {fallbackLabel("mcpReadResource", "Read")}
                                        </button>
                                    </div>
                                </div>
                            )}

                            {resourceError && <div className="mcp-cap-error">{resourceError}</div>}
                            {resourcePreview && (
                                <div className="mcp-cap-preview-box" data-testid="mcp-resource-preview">
                                    <div className="mcp-cap-item__head">
                                        <code>{resourcePreview.uri}</code>
                                        <button type="button" className="btn-secondary mcp-card-btn" onClick={() => setResourcePreview(null)}>
                                            {fallbackLabel("close", "Close")}
                                        </button>
                                    </div>
                                    <pre className="mcp-cap-pre">{resourcePreview.text || "(empty)"}</pre>
                                </div>
                            )}
                        </>
                    )}
                </div>
            )}

            {tab === "prompts" && (
                <div className="mcp-cap-section">
                    {prompts.length === 0 ? (
                        <div className="mcp-secret-editor__hint">
                            {fallbackLabel("mcpNoPrompts", "No prompt templates exposed by this server")}
                        </div>
                    ) : (
                        <>
                            <div className="mcp-tools-grid">
                                {prompts.map((p) => (
                                    <div key={p.name} className="mcp-tool-item mcp-cap-item">
                                        <div className="mcp-cap-item__head">
                                            <div className="mcp-tool-item__name">{p.name}</div>
                                            <button
                                                type="button"
                                                className="btn-secondary mcp-card-btn"
                                                onClick={() => {
                                                    setPromptTarget(p);
                                                    setPromptArgs({});
                                                    setPromptError("");
                                                    setPromptPreview(null);
                                                    if (!p.arguments || p.arguments.length === 0) {
                                                        void handleExpandPrompt(p, {});
                                                    }
                                                }}
                                            >
                                                {fallbackLabel("mcpTestPrompt", "Test")}
                                            </button>
                                        </div>
                                        {p.description && <div className="mcp-tool-item__desc">{p.description}</div>}
                                        {p.arguments && p.arguments.length > 0 && (
                                            <div className="mcp-cap-args">
                                                {p.arguments.map((a) => (
                                                    <span key={a.name} className="mcp-pill">
                                                        {a.name}{a.required ? "*" : ""}
                                                    </span>
                                                ))}
                                            </div>
                                        )}
                                    </div>
                                ))}
                            </div>

                            {promptTarget && promptTarget.arguments && promptTarget.arguments.length > 0 && (
                                <div className="mcp-cap-preview-box">
                                    <div className="mcp-cap-item__head">
                                        <strong>{promptTarget.name}</strong>
                                        <button type="button" className="btn-secondary mcp-card-btn" onClick={() => setPromptTarget(null)}>
                                            {fallbackLabel("close", "Close")}
                                        </button>
                                    </div>
                                    <div className="mcp-cap-form">
                                        {promptTarget.arguments.map((a) => (
                                            <label key={a.name} className="mcp-cap-field">
                                                <span>{a.name}{a.required ? " *" : ""}</span>
                                                <input
                                                    className="form-input"
                                                    value={promptArgs[a.name] ?? ""}
                                                    onChange={(e) => setPromptArgs((prev) => ({ ...prev, [a.name]: e.target.value }))}
                                                    placeholder={a.description || a.name}
                                                />
                                            </label>
                                        ))}
                                        <button
                                            type="button"
                                            className="btn-primary mcp-card-btn"
                                            disabled={expandingPrompt}
                                            onClick={() => { void handleExpandPrompt(promptTarget, promptArgs); }}
                                        >
                                            {expandingPrompt ? "..." : fallbackLabel("mcpExpandPrompt", "Expand")}
                                        </button>
                                    </div>
                                </div>
                            )}

                            {promptError && <div className="mcp-cap-error">{promptError}</div>}
                            {promptPreview && (
                                <div className="mcp-cap-preview-box" data-testid="mcp-prompt-preview">
                                    <div className="mcp-cap-item__head">
                                        <strong>{promptPreview.name}</strong>
                                        <button type="button" className="btn-secondary mcp-card-btn" onClick={() => setPromptPreview(null)}>
                                            {fallbackLabel("close", "Close")}
                                        </button>
                                    </div>
                                    <pre className="mcp-cap-pre">{promptPreview.text || "(empty)"}</pre>
                                </div>
                            )}
                        </>
                    )}
                </div>
            )}
        </div>
    );
}

export const MCPServerCapabilitiesPanel = memo(MCPServerCapabilitiesPanelInner);
