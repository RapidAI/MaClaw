import { useMemo, useRef } from "react";
import { parseRelaxedJson } from "./MCPJsonImportParser";
// Escape is handled by the owning panel (one subscriber per open modal).
import { makeBackdropProps } from "./MCPManagementTypes";

export type MCPJsonImportMode = "local" | "remote";

type Props = {
    mode: MCPJsonImportMode;
    jsonText: string;
    jsonError: string;
    busy: boolean;
    onChangeText: (value: string) => void;
    onClearError: () => void;
    onClose: () => void;
    onImport: () => void;
    translate: (key: string) => string;
};

const LOCAL_EXAMPLE = `{
  "mcpServers": {
    "server-name": {
      "command": "npx",
      "args": ["-y", "@scope/package"],
      "env": { "KEY": "value" }
    }
  }
}`;

const REMOTE_EXAMPLE = `{
  "mcpServers": {
    "server-name": {
      "type": "streamableHttp",
      "url": "https://api.example.com/mcp",
      "headers": {
        "Authorization": "Bearer sk-xxx"
      }
    }
  }
}`;

function detectServerNames(mode: MCPJsonImportMode, raw: string): { names: string[]; formatted?: string } | null {
    const trimmed = raw.trim();
    if (!trimmed) return null;
    try {
        const parsed = parseRelaxedJson(trimmed);
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
        const container = parsed.mcpServers || parsed.mcp || parsed;
        if (!container || typeof container !== "object" || Array.isArray(container)) return null;
        const names = Object.keys(container).filter((key) => {
            const entry = (container as Record<string, unknown>)[key];
            return Boolean(key) && Boolean(entry) && typeof entry === "object" && !Array.isArray(entry);
        });
        if (names.length === 0) return null;
        return { names, formatted: JSON.stringify(parsed, null, 2) };
    } catch {
        return null;
    }
}

export function MCPJsonImportModal({
    mode,
    jsonText,
    jsonError,
    busy,
    onChangeText,
    onClearError,
    onClose,
    onImport,
    translate,
}: Props) {
    const backdropRef = useRef(false);
    const example = mode === "local" ? LOCAL_EXAMPLE : REMOTE_EXAMPLE;
    const title = mode === "local" ? translate("mcpImportJsonTitle") : translate("mcpRemoteImportJsonTitle");
    const detected = useMemo(() => detectServerNames(mode, jsonText), [mode, jsonText]);

    const handleFormat = () => {
        if (!detected?.formatted) return;
        onChangeText(detected.formatted);
        onClearError();
    };

    return (
        <div
            className="modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label={title}
            {...makeBackdropProps(onClose, backdropRef)}
        >
            <div className="modal-content mcp-modal mcp-modal--wide" onClick={(e) => e.stopPropagation()}>
                <div className="modal-header">
                    <h3 className="mcp-modal__title">{title}</h3>
                    <button type="button" className="btn-close mcp-modal__close" onClick={onClose} aria-label={translate("close")}>
                        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                            <path d="M18 6 6 18" />
                            <path d="m6 6 12 12" />
                        </svg>
                    </button>
                </div>
                <div className="modal-body mcp-tab-section">
                    <div className="mcp-info-banner">
                        <div>{mode === "local" ? translate("mcpImportJsonDesc") : translate("mcpRemoteImportJsonDesc")}</div>
                        {mode === "local" && (
                            <div className="mcp-secret-editor__hint">{translate("mcpJsonImportHintLocal")}</div>
                        )}
                    </div>
                    <pre className="mcp-json-example">{example}</pre>
                    <div className="mcp-card__foot-left">
                        <button
                            type="button"
                            className="btn-secondary btn--xs"
                            onClick={() => { onChangeText(example); onClearError(); }}
                            disabled={busy}
                        >
                            {translate("mcpJsonFillExample")}
                        </button>
                        <button
                            type="button"
                            className="btn-secondary btn--xs"
                            onClick={handleFormat}
                            disabled={busy || !detected?.formatted}
                        >
                            {translate("mcpJsonFormat")}
                        </button>
                    </div>
                    <textarea
                        className="form-input mcp-json-textarea"
                        rows={9}
                        value={jsonText}
                        onChange={(e) => { onChangeText(e.target.value); if (jsonError) onClearError(); }}
                        placeholder={translate("mcpImportJsonPlaceholder")}
                        spellCheck={false}
                    />
                    {detected && !jsonError && (
                        <div className="mcp-json-preview" role="status">
                            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                <circle cx="12" cy="12" r="9" />
                                <path d="m8.5 12.5 2.3 2.3 4.7-5" />
                            </svg>
                            <span>
                                {translate("mcpJsonDetected")
                                    .replace("{n}", String(detected.names.length))
                                    .replace("{names}", detected.names.slice(0, 5).join(", ") + (detected.names.length > 5 ? "…" : ""))}
                            </span>
                        </div>
                    )}
                    {jsonError && <div className="mcp-alert">{jsonError}</div>}
                </div>
                <div className="modal-footer">
                    <button type="button" className="btn-secondary" onClick={onClose} disabled={busy}>{translate("cancel")}</button>
                    <button type="button" className="btn-primary" onClick={onImport} disabled={busy || !jsonText.trim()}>
                        {busy ? translate("mcpImporting") : translate("mcpImport")}
                    </button>
                </div>
            </div>
        </div>
    );
}
