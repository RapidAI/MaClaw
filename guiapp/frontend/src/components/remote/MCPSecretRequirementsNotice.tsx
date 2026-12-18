export interface HubMCPSecretRequirement {
    name: string;
    label?: string;
    scope?: string;
    storage_policy?: string;
    required?: boolean;
    help_url?: string;
}

type Props = {
    requirements: HubMCPSecretRequirement[];
    translate: (key: string) => string;
};

export function MCPSecretRequirementsNotice({ requirements, translate }: Props) {
    if (requirements.length === 0) return null;
    return (
        <div className="mcp-secret-notice">
            <div className="mcp-secret-notice__title">{translate("mcpMarketplaceSecrets")}</div>
            {requirements.map((req) => (
                <div key={req.name} className="mcp-secret-notice__row">
                    <span>{req.label || req.name}{req.required ? " *" : ""}</span>
                    <span className="mcp-env-chip">{req.storage_policy || "hub_or_local"}</span>
                </div>
            ))}
        </div>
    );
}
