import type { HubMCPSecretRequirement } from "./MCPSecretRequirementsNotice";

export type MCPSecretInputState = { storage: "hub" | "local"; value: string; configured?: boolean };

type Props = {
    requirements: HubMCPSecretRequirement[];
    inputs: Record<string, MCPSecretInputState>;
    onChange: (next: Record<string, MCPSecretInputState>) => void;
    translate: (key: string) => string;
};

export function MCPSecretConfigurationEditor({ requirements, inputs, onChange, translate }: Props) {
    if (requirements.length === 0) return null;
    const updateInput = (name: string, input: MCPSecretInputState) => {
        onChange({ ...inputs, [name]: input });
    };
    return (
        <div className="mcp-secret-editor">
            {requirements.map((req) => {
                const policy = req.storage_policy || "hub_or_local";
                const rawInput = inputs[req.name] || { storage: "hub" as const, value: "" };
                const normalizedStorage = policy === "local" ? "local" : policy === "hub" ? "hub" : rawInput.storage;
                const input = normalizedStorage === rawInput.storage ? rawInput : { ...rawInput, storage: normalizedStorage, configured: false };
                const canUseHub = policy !== "local";
                const canUseLocal = policy !== "hub";
                return (
                    <div key={req.name} className="mcp-secret-editor__row">
                        <div className="mcp-secret-editor__meta">
                            <span className="mcp-secret-editor__label">{req.label || req.name}{req.required ? " *" : ""}</span>
                            <span className="mcp-secret-editor__hint">
                                {input.configured && !input.value
                                    ? translate(input.storage === "local" ? "mcpSecretConfiguredLocal" : "mcpSecretConfiguredHub")
                                    : policy}
                            </span>
                        </div>
                        <div className="mcp-secret-editor__controls">
                            <select
                                className="form-input mcp-secret-editor__select"
                                value={input.storage}
                                onChange={(e) => {
                                    const storage = e.target.value as "hub" | "local";
                                    updateInput(req.name, {
                                        ...input,
                                        storage,
                                        configured: input.configured && storage !== input.storage ? false : input.configured,
                                    });
                                }}
                            >
                                {canUseHub && <option value="hub">Hub</option>}
                                {canUseLocal && <option value="local">Local</option>}
                            </select>
                            <input
                                className="form-input mcp-secret-editor__input"
                                type="password"
                                value={input.value}
                                onChange={(e) => updateInput(req.name, { ...input, value: e.target.value })}
                                placeholder={input.storage === "hub" ? translate("mcpSecretSaveHub") : translate("mcpSecretSaveLocal")}
                                spellCheck={false}
                            />
                        </div>
                    </div>
                );
            })}
        </div>
    );
}
