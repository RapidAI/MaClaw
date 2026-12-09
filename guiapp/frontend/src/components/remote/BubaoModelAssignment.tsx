import { useEffect, useRef, useState } from "react";
import { localizeText } from "../../i18n";
import { labelStyle, inputStyle } from "./LLMConfigPanelShared";
import { hubOfficialModelAliases } from "../../utils/capabilityModelLabel";
import type { BubaoProfileRef, BubaoProviderRef } from "../layout/bubaoSteward";

type Props = {
    lang?: string;
    providers: BubaoProviderRef[];
    profile?: BubaoProfileRef | null;
    disabled?: boolean;
    onChange: (next: BubaoProfileRef | null) => void;
};

const HUB_NAMES = [
    "MaClaw官方",
    "MaClaw Official",
    "MaClaw\u5b98\u65b9",
    "MaClaw\u7039\u6a3b\u67df",
    "MaClaw模型服务",
    "MaClaw\u6a21\u578b\u670d\u52a1",
];

function namedHub(value: string | undefined): boolean {
    const name = (value || "").trim();
    if (!name) return false;
    if (HUB_NAMES.includes(name)) return true;
    return name.toLowerCase() === "hub-llm";
}

function isHub(provider: BubaoProviderRef | undefined): boolean {
    if (!provider) return false;
    return !!provider.is_hub_service || namedHub(provider.name) || namedHub(provider.id);
}

function modelChoices(provider: BubaoProviderRef | undefined, hub: boolean): string[] {
    const listed = (provider?.models || []).map((item) => String(item || "").trim()).filter(Boolean);
    if (hub) {
        const bands = hubOfficialModelAliases();
        return [...bands, ...listed.filter((item) => !bands.some((band) => band.toLowerCase() === item.toLowerCase()))];
    }
    if (listed.length > 0) return listed;
    const single = (provider?.models && provider.models[0]) || "";
    return single ? [single] : [];
}

export function BubaoModelAssignment({ lang, providers, profile, disabled, onChange }: Props) {
    // The official service has ONE row in this picker. Its provider row in
    // `providers` (name "MaClaw官方") and the empty "no provider = official
    // auto" option are the same service, so listing both put two MaClaw
    // entries in the dropdown (2026-12-10 report). The empty option stands for
    // the service; picking a band other than auto saves that band on the hub
    // row, which is exactly what normalizeBubaoProfile keeps.
    const hubProvider = providers.find(isHub);
    const hubId = (hubProvider?.id || "").trim();
    const officialId = (id: string | undefined): boolean => {
        const value = (id || "").trim();
        return !value || (!!hubId && value === hubId);
    };

    const [providerId, setProviderId] = useState(officialId(profile?.provider_id) ? "" : (profile?.provider_id || ""));
    const [model, setModel] = useState(profile?.model || "auto");
    const skipSync = useRef(false);

    useEffect(() => {
        if (skipSync.current) {
            skipSync.current = false;
            return;
        }
        setProviderId(officialId(profile?.provider_id) ? "" : (profile?.provider_id || ""));
        setModel(profile?.model || "auto");
    }, [profile?.provider_id, profile?.model, hubId]);

    const selected = providers.find((provider) => (provider.id || "") === providerId);
    const official = !providerId;
    const models = official
        ? modelChoices(hubProvider, true)
        : modelChoices(selected, isHub(selected));
    const savedNil = !String(profile?.provider_id || "").trim() && !String(profile?.model || "").trim();
    const officialLabel = localizeText(lang, "MaClaw official", "MaClaw 官方", "MaClaw 官方");
    const providerName = official
        ? officialLabel
        : ((selected?.name || "").trim() || (profile?.provider_id || ""));
    const readout = savedNil
        ? localizeText(lang, "MaClaw official · auto", "MaClaw 官方 · auto", "MaClaw 官方 · auto")
        : `${providerName} · ${profile?.model || model}`;

    function emit(next: BubaoProfileRef | null) {
        if (next == null) skipSync.current = true;
        onChange(next);
    }

    function pickProvider(id: string) {
        setProviderId(id);
        if (!id) {
            setModel("auto");
            emit(null);
            return;
        }
        const provider = providers.find((item) => (item.id || "") === id);
        const providerHub = isHub(provider);
        const choices = modelChoices(provider, providerHub);
        const nextModel = providerHub
            ? (choices.some((item) => item.toLowerCase() === model.toLowerCase()) ? model : "auto")
            : (choices[0] || "");
        setModel(nextModel);
        if (providerHub && nextModel.toLowerCase() === "auto") {
            emit(null);
            return;
        }
        emit({ provider_id: id, model: nextModel, inherit_assistant: false });
    }

    function pickModel(next: string) {
        setModel(next);
        if (!providerId) {
            // Official auto stays the nil profile. A named band is an explicit
            // official choice and needs the hub row as its anchor.
            if (next.toLowerCase() === "auto" || !hubId) {
                emit(null);
                return;
            }
            emit({ provider_id: hubId, model: next, inherit_assistant: false });
            return;
        }
        const provider = providers.find((item) => (item.id || "") === providerId);
        if (isHub(provider) && next.toLowerCase() === "auto") {
            emit(null);
            return;
        }
        emit({ provider_id: providerId, model: next, inherit_assistant: false });
    }

    return (
        <section className="llm-profile-band" data-testid="bubao-model-assignment">
            <div className="llm-profile-band__copy">
                <strong className="llm-profile-band__title">{localizeText(lang, "Bubao assistant", "布宝助手", "布寶助手")}</strong>
                <p className="llm-profile-band__desc">
                    {localizeText(
                        lang,
                        "Bubao uses the MaClaw official auto model unless you pick another provider. If that model is rate-limited or unavailable, Bubao falls back to MaClaw official auto.",
                        "布宝助手默认使用 MaClaw 官方的 auto 档。如果选了其它服务商的模型，而那个模型被限流或不可用，会自动回到 MaClaw 官方的 auto 档。",
                        "布寶助手預設使用 MaClaw 官方的 auto 檔。如果選了其它服務商的模型，而那個模型被限流或不可用，會自動回到 MaClaw 官方的 auto 檔。",
                    )}
                </p>
            </div>
            <div className="llm-profile-band__body">
                <p data-testid="bubao-model-readout">{readout}</p>
                <div className="llm-profile-selectors" style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 180px), 1fr))", gap: 10, alignItems: "end" }}>
                    <div>
                        <label style={labelStyle}>
                            {localizeText(lang, "Provider", "服务商", "服務商")}
                        </label>
                        <select
                            aria-label={localizeText(lang, "Bubao assistant provider", "布宝助手服务商", "布寶助手服務商")}
                            value={providerId}
                            disabled={disabled}
                            style={{ ...inputStyle, cursor: "pointer" }}
                            onChange={(event) => pickProvider(event.target.value)}
                        >
                            <option value="">{officialLabel}</option>
                            {providers.filter((provider) => !isHub(provider)).map((provider) => (
                                <option key={provider.id || provider.name} value={provider.id || ""}>
                                    {provider.name || provider.id}
                                </option>
                            ))}
                        </select>
                    </div>
                    <div>
                        <label style={labelStyle}>
                            {localizeText(lang, "Model", "模型", "模型")}
                        </label>
                        <select
                            aria-label={localizeText(lang, "Bubao assistant model", "布宝助手模型", "布寶助手模型")}
                            value={models.includes(model) ? model : (models[0] || "auto")}
                            disabled={disabled}
                            style={{ ...inputStyle, cursor: "pointer" }}
                            onChange={(event) => pickModel(event.target.value)}
                        >
                            {models.map((item) => (
                                <option key={item} value={item}>{item}</option>
                            ))}
                        </select>
                    </div>
                </div>
            </div>
        </section>
    );
}
