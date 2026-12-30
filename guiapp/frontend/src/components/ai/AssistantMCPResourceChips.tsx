import { memo, type CSSProperties } from "react";
import { localizeText } from "../../i18n";
import type { AIAssistantMCPResourceRef } from "../remote/MCPManagementTypes";
import type { Theme } from "./aiAssistantPanelTheme";

interface AssistantMCPResourceChipsProps {
    resources: AIAssistantMCPResourceRef[];
    lang: string;
    theme: Theme;
    disabled: boolean;
    onRemove?: (serverId: string, uri: string) => void;
    rowStyle: CSSProperties;
    removeBtnStyle: CSSProperties;
}

export const AssistantMCPResourceChips = memo(function AssistantMCPResourceChips({
    resources,
    lang,
    theme,
    disabled,
    onRemove,
    rowStyle,
    removeBtnStyle,
}: AssistantMCPResourceChipsProps) {
    if (resources.length === 0) return null;
    return (
        <>
            {resources.map((ref) => {
                const label = ref.name || ref.uri;
                const removeLabel = localizeText(lang, "Remove", "移除", "移除") + " " + label;
                return (
                    <div
                        key={`${ref.server_id}::${ref.uri}`}
                        className="ai-attachment-row"
                        role="listitem"
                        data-testid="mcp-resource-chip"
                        title={`${ref.server_name || ref.server_id} · ${ref.uri}`}
                        style={rowStyle}
                    >
                        <span
                            aria-hidden="true"
                            style={{
                                display: "inline-flex",
                                alignItems: "center",
                                justifyContent: "center",
                                width: "32px",
                                height: "32px",
                                flexShrink: 0,
                                borderRadius: "6px",
                                background: theme.codeBlockBorder,
                                color: theme.pathColor,
                                fontSize: "9px",
                                fontWeight: 800,
                                lineHeight: 1,
                            }}
                        >
                            MCP
                        </span>
                        <span className="ai-attachment-name" title={ref.uri} aria-label={label}>{label}</span>
                        <button
                            type="button"
                            className="ai-attachment-remove"
                            onClick={() => onRemove?.(ref.server_id, ref.uri)}
                            disabled={disabled}
                            style={removeBtnStyle}
                            title={removeLabel}
                            aria-label={removeLabel}
                        >
                            {"×"}
                        </button>
                    </div>
                );
            })}
        </>
    );
});
