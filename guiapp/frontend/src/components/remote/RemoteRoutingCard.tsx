import { corelib } from "../../../wailsjs/go/models";
import type { RemoteSuggestedAction, RemoteToolMetadataView, RemoteToolName } from "./types";
import { colors, radius, remoteCardStyle, remoteLabelStyle, remoteMetaLabelStyle, remoteMutedCardStyle, remoteSectionTitleStyle } from "./styles";

type Props = {
    config: corelib.AppConfig | null;
    remoteBusy: string;
    selectedRemoteTool: RemoteToolName;
    visibleRemoteTools: RemoteToolMetadataView[];
    selectedRemoteToolInfo?: RemoteToolMetadataView;
    selectedRemoteToolCanStart: boolean;
    selectedRemoteToolUnavailableReason: string;
    selectedRemoteToolBadges: string[];
    remoteSuggestedAction: RemoteSuggestedAction | null;
    getRemoteToolLabel: (tool: string) => string;
    saveRemoteConfigField: (patch: Partial<corelib.AppConfig>) => void;
    setSelectedRemoteTool: (tool: RemoteToolName) => void;
    activateRemoteWithEmail: () => void;
    startRemoteSession: () => void;
    installSelectedRemoteTool: () => void;
    reconnectRemote: () => void;
    clearRemoteActivationState: () => void;
    refreshRemoteReadiness: () => void;
    switchTool: (tool: string) => void;
    onDemandInstallingTool: string;
    translate: (key: string) => string;
    formatText: (key: string, values?: Record<string, string>) => string;
    providers: Array<{name: string; model_id: string; is_default: boolean}>;
    selectedProvider: string;
    setSelectedProvider: (provider: string) => void;
};

export function RemoteRoutingCard(props: Props) {
    const {
        config,
        remoteBusy,
        selectedRemoteTool,
        visibleRemoteTools,
        selectedRemoteToolInfo,
        selectedRemoteToolCanStart,
        selectedRemoteToolUnavailableReason,
        selectedRemoteToolBadges,
        remoteSuggestedAction,
        getRemoteToolLabel,
        saveRemoteConfigField,
        setSelectedRemoteTool,
        activateRemoteWithEmail,
        startRemoteSession,
        installSelectedRemoteTool,
        reconnectRemote,
        clearRemoteActivationState,
        refreshRemoteReadiness,
        switchTool,
        onDemandInstallingTool,
        translate,
        formatText,
        providers,
        selectedProvider,
        setSelectedProvider,
    } = props;

    return (
        <div style={remoteCardStyle}>
            <div style={remoteSectionTitleStyle}>{translate("remoteRouting")}</div>

            <label style={{ display: "flex", alignItems: "center", gap: "6px", marginBottom: "8px", cursor: "pointer", padding: "6px 10px", borderRadius: radius.md, background: colors.bg, border: `1px solid ${colors.border}` }}>
                <input
                    type="checkbox"
                    checked={!!config?.remote_enabled}
                    onChange={(e) => saveRemoteConfigField({ remote_enabled: e.target.checked })}
                />
                <span style={{ fontSize: "0.74rem", color: colors.textSecondary, fontWeight: 600 }}>{translate("remoteEnableLaunchPath")}</span>
            </label>

            <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))", gap: "8px" }}>
                <div>
                    <div style={remoteLabelStyle}>{translate("remoteHubUrl")}</div>
                    <input className="form-input" value={config?.remote_hub_url || ""} onChange={(e) => saveRemoteConfigField({ remote_hub_url: e.target.value })} onBlur={(e) => saveRemoteConfigField({ remote_hub_url: e.target.value.trim() })} placeholder="https://hub.example.com" />
                </div>
                <div>
                    <div style={remoteLabelStyle}>{translate("remoteHubCenterUrl")}</div>
                    <input className="form-input" value={config?.remote_hubcenter_url || ""} onChange={(e) => saveRemoteConfigField({ remote_hubcenter_url: e.target.value })} onBlur={(e) => saveRemoteConfigField({ remote_hubcenter_url: e.target.value.trim() })} placeholder="https://hubs.mypapers.top" />
                </div>
                <div style={{ gridColumn: "1 / -1" }}>
                    <div style={remoteLabelStyle}>{translate("remoteEmail")}</div>
                    <input className="form-input" value={config?.remote_email || ""} onChange={(e) => saveRemoteConfigField({ remote_email: e.target.value })} onBlur={(e) => saveRemoteConfigField({ remote_email: e.target.value.trim() })} placeholder="name@example.com" />
                </div>
            </div>

            <div style={{ display: "grid", gridTemplateColumns: "minmax(160px, 200px) minmax(120px, 160px) 1fr", gap: "8px", marginTop: "8px", alignItems: "start" }}>
                <div>
                    <div style={remoteLabelStyle}>{translate("remoteTool")}</div>
                    <select className="form-input" value={selectedRemoteTool} onChange={(e) => setSelectedRemoteTool(e.target.value as RemoteToolName)} disabled={!!remoteBusy}>
                        {visibleRemoteTools.map((tool) => (
                            <option key={tool.name} value={tool.name}>
                                {tool.display_name}{tool.installed === false ? ` (${translate("remoteNotInstalled")})` : ""}
                            </option>
                        ))}
                    </select>
                </div>
                <div>
                    <div style={remoteLabelStyle}>{translate("remoteProviderLabel")}</div>
                    <select className="form-input" value={selectedProvider} onChange={(e) => setSelectedProvider(e.target.value)} disabled={!!remoteBusy || providers.length === 0}>
                        {providers.map((p) => (
                            <option key={p.name} value={p.name}>
                                {p.name}{p.is_default ? ` (${translate("remoteProviderDefault")})` : ""}
                            </option>
                        ))}
                    </select>
                </div>
                <div style={{ display: "flex", gap: "6px", flexWrap: "wrap" }}>
                    <button className="btn-primary" disabled={!!remoteBusy} onClick={activateRemoteWithEmail}>
                        {remoteBusy === "activate" ? translate("remoteActivating") : translate("remoteActivate")}
                    </button>
                    <button className="btn-primary" disabled={!!remoteBusy || !selectedRemoteToolCanStart} onClick={startRemoteSession}>
                        {remoteBusy === "start-session"
                            ? translate("remoteStarting")
                            : (selectedRemoteToolCanStart
                                ? (selectedRemoteTool === "browser"
                                    ? translate("remoteStartBrowser")
                                    : formatText("remoteStartTool", { tool: getRemoteToolLabel(selectedRemoteTool) }))
                                : translate("remoteUnavailableShort"))}
                    </button>
                    {!selectedRemoteToolInfo?.installed && selectedRemoteToolCanStart && (
                        <button className="btn-secondary" disabled={!!remoteBusy || onDemandInstallingTool === selectedRemoteTool} onClick={installSelectedRemoteTool}>
                            {remoteBusy === "install-remote-tool"
                                ? formatText("remoteInstallingTool", { tool: getRemoteToolLabel(selectedRemoteTool) })
                                : formatText("remoteInstallTool", { tool: getRemoteToolLabel(selectedRemoteTool) })}
                        </button>
                    )}
                    <button className="btn-secondary" disabled={!!remoteBusy} onClick={reconnectRemote}>
                        {remoteBusy === "reconnect" ? translate("remoteReconnecting") : translate("remoteReconnectHub")}
                    </button>
                    <button className="btn-secondary" disabled={!!remoteBusy} onClick={clearRemoteActivationState}>
                        {remoteBusy === "clear" ? translate("remoteClearing") : translate("remoteClearActivation")}
                    </button>
                </div>
            </div>

            <div style={{ marginTop: "8px", display: "flex", flexDirection: "column", gap: "5px" }}>
                <div style={{ display: "flex", gap: "4px", flexWrap: "wrap" }}>
                    {selectedRemoteToolBadges.map((badge) => (
                        <span key={badge} style={{ fontSize: "0.64rem", fontWeight: 600, padding: "2px 6px", borderRadius: radius.pill, background: colors.bg, color: colors.primaryDark, border: `1px solid ${colors.border}` }}>{badge}</span>
                    ))}
                </div>
                <div style={{ fontSize: "0.7rem", color: colors.textSecondary, wordBreak: "break-word" }}>
                    {translate("remoteToolPath")}: <span style={{ color: colors.text, fontWeight: 600 }}>{selectedRemoteToolInfo?.tool_path || translate("remoteNotInstalled")}</span>
                </div>
                {!selectedRemoteToolCanStart && <div style={{ fontSize: "0.7rem", color: colors.danger }}>{formatText("remoteUnavailable", { reason: selectedRemoteToolUnavailableReason })}</div>}
                {remoteSuggestedAction && (
                    <div style={{ ...remoteMutedCardStyle, display: "flex", alignItems: "center", justifyContent: "space-between", gap: "8px", flexWrap: "wrap" }}>
                        <div style={{ minWidth: 0 }}>
                            <div style={{ ...remoteMetaLabelStyle, marginBottom: "2px" }}>{translate("remoteNextStep")}</div>
                            <div style={{ fontSize: "0.74rem", fontWeight: 600, color: colors.text, marginBottom: "1px" }}>{remoteSuggestedAction.label}</div>
                            <div style={{ fontSize: "0.7rem", color: colors.textSecondary, wordBreak: "break-word" }}>{remoteSuggestedAction.description}</div>
                        </div>
                        <button
                            className="btn-primary"
                            disabled={!!remoteBusy}
                            onClick={() => {
                                if (remoteSuggestedAction.action === "install") installSelectedRemoteTool();
                                if (remoteSuggestedAction.action === "activate") activateRemoteWithEmail();
                                if (remoteSuggestedAction.action === "configure") switchTool(selectedRemoteTool);
                                if (remoteSuggestedAction.action === "reconnect") reconnectRemote();
                                if (remoteSuggestedAction.action === "readiness") refreshRemoteReadiness();
                                if (remoteSuggestedAction.action === "start") startRemoteSession();
                            }}
                        >
                            {remoteSuggestedAction.label}
                        </button>
                    </div>
                )}
            </div>
        </div>
    );
}
