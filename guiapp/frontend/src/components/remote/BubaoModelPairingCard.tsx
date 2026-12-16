import { useEffect, useState } from "react";
import { PatchConfigFields, ResolveBubaoModelPairing } from "../../../wailsjs/go/main/App";
import { localizeText } from "../../i18n";
import { hubOfficialModelAliases } from "../../utils/capabilityModelLabel";
import type { BubaoProviderRef } from "../layout/bubaoSteward";

type PairingProvider = BubaoProviderRef & { connection_test_passed?: boolean };

type Props = {
    lang?: string;
    providers: PairingProvider[];
    disabled?: boolean;
    onSaved?: () => void;
};

type PairingEntry = { provider?: string; model?: string };
type Pairing = { preset?: string; assistant?: PairingEntry; task?: PairingEntry };

type PresetView = {
    preset?: string;
    assistant?: PairingEntry;
    task?: PairingEntry;
    available?: boolean;
    assistant_resolved?: { provider_name?: string; model?: string; fell_back?: boolean };
    task_resolved?: { provider?: string; model?: string; fell_back?: boolean };
};

type PairingView = {
    saved?: boolean;
    available?: boolean;
    pairing?: Pairing;
    assistant?: { provider_name?: string; model?: string; official?: boolean; fell_back?: boolean };
    task?: {
        provider?: string;
        model?: string;
        fell_back?: boolean;
        model_fell_back_reason?: string;
        available?: boolean;
    };
    presets?: PresetView[];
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

function providerModels(provider: BubaoProviderRef | undefined): string[] {
    const listed = (provider?.models || []).map((item) => String(item || "").trim()).filter(Boolean);
    const hub = isHub(provider);
    const bands = hub ? hubOfficialModelAliases() : [];
    const out: string[] = [];
    const seen = new Set<string>();
    const add = (value: string) => {
        const model = String(value || "").trim();
        if (!model) return;
        const key = model.toLowerCase();
        if (seen.has(key)) return;
        seen.add(key);
        out.push(model);
    };
    bands.forEach(add);
    listed.forEach(add);
    return out;
}

function providerLabel(providers: BubaoProviderRef[], value: string | undefined): string {
    const name = (value || "").trim();
    if (!name) return "";
    const found = providers.find((provider) =>
        (provider.name || "").trim() === name || (provider.id || "").trim() === name);
    return (found?.name || "").trim() || name;
}

function AssistantOf(providers: BubaoProviderRef[], lang: string | undefined, provider: string | undefined, model: string | undefined): string {
    const providerText = providerLabel(providers, provider);
    if (!providerText) {
        return localizeText(lang, "MaClaw official · auto", "MaClaw 官方 · auto", "MaClaw 官方 · auto");
    }
    const modelText = (model || "").trim() || "auto";
    return `${providerText} · ${modelText}`;
}

function TaskOf(providers: BubaoProviderRef[], lang: string | undefined, provider: string | undefined, model: string | undefined): string {
    const providerText = providerLabel(providers, provider);
    if (!providerText) return localizeText(lang, "Current default", "当前默认", "當前預設");
    const modelText = (model || "").trim();
    return modelText ? `${providerText} · ${modelText}` : providerText;
}

const PRESET_LABEL: Record<string, { en: string; zh: string; zhHant: string; descEn: string; descZh: string; descZhHant: string }> = {
    quick: {
        en: "Quick", zh: "快速", zhHant: "快速",
        descEn: "Fast and cheap for simple errands", descZh: "轻快便宜，适合简单小活", descZhHant: "輕快便宜，適合簡單小活",
    },
    balanced: {
        en: "Balanced", zh: "均衡", zhHant: "均衡",
        descEn: "Everyday work, cost and quality in the middle", descZh: "日常干活，成本和质量兼顾", descZhHant: "日常幹活，成本和品質兼顧",
    },
    max: {
        en: "Max", zh: "极致", zhHant: "極致",
        descEn: "Strongest model for hard work", descZh: "复杂难活，用更强的模型", descZhHant: "複雜難活，用更強的模型",
    },
    custom: {
        en: "Custom", zh: "自定义", zhHant: "自訂義",
        descEn: "Pick the assistant and task models yourself", descZh: "自己挑助手模型和任务模型", descZhHant: "自己挑助手模型和任務模型",
    },
};

function presetLabel(preset: string, lang: string | undefined): string {
    const label = PRESET_LABEL[preset] || PRESET_LABEL.custom;
    return localizeText(lang, label.en, label.zh, label.zhHant);
}

function presetDesc(preset: string, lang: string | undefined): string {
    const label = PRESET_LABEL[preset] || PRESET_LABEL.custom;
    return localizeText(lang, label.descEn, label.descZh, label.descZhHant);
}

/**
 * 布宝「模型搭配」区（P1-1）。
 *
 * 三档预设卡 + 自定义：每张卡显示实际解析到的 provider / model；选预设时
 * 一次保存助手与任务两半（一个 PatchConfigFields 原子生效）。改搭配只影响
 * 之后新派发的任务与之后的主对话，运行中的任务沿用派发时钉住的模型。
 */
export function BubaoModelPairingCard({ lang, providers, disabled, onSaved }: Props) {
    const [view, setView] = useState<PairingView>({});
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState("");
    const [customOpen, setCustomOpen] = useState(false);
    const [customAssistantProvider, setCustomAssistantProvider] = useState("");
    const [customAssistantModel, setCustomAssistantModel] = useState("auto");
    const [customTaskProvider, setCustomTaskProvider] = useState("");
    const [customTaskModel, setCustomTaskModel] = useState("");

    const hubProvider = providers.find(isHub);
    const savedPreset = String(view.pairing?.preset || "").trim();
    const saved = view.saved === true;

    useEffect(() => {
        let cancelled = false;
        void (async () => {
            try {
                const next = await ResolveBubaoModelPairing() as PairingView | null;
                if (cancelled) return;
                setView((next || {}) as PairingView);
            } catch {
                if (!cancelled) setView({});
            } finally {
                if (!cancelled) setLoading(false);
            }
        })();
        return () => { cancelled = true; };
    }, []);

    const storedAssistant = view.pairing?.assistant || {};
    const storedTask = view.pairing?.task || {};

    useEffect(() => {
        if (customOpen) return;
        const aProvider = String(storedAssistant.provider || "").trim();
        const aModel = String(storedAssistant.model || "").trim() || "auto";
        const tProvider = String(storedTask.provider || "").trim();
        const tModel = String(storedTask.model || "").trim();
        setCustomAssistantProvider((prev) => prev && savedPreset === "custom" ? prev : aProvider);
        setCustomAssistantModel((prev) => prev && savedPreset === "custom" ? prev : aModel);
        setCustomTaskProvider((prev) => prev && savedPreset === "custom" ? prev : tProvider);
        setCustomTaskModel((prev) => prev && savedPreset === "custom" ? prev : tModel);
    }, [storedAssistant.provider, storedAssistant.model, storedTask.provider, storedTask.model, savedPreset, customOpen]);

    async function savePairing(next: Pairing) {
        if (saving) return;
        setSaving(true);
        setError("");
        try {
            await PatchConfigFields({ bubao_model_pairing: next });
            const refreshed = await ResolveBubaoModelPairing() as PairingView | null;
            setView((refreshed || {}) as PairingView);
            onSaved?.();
        } catch (err) {
            setError(String((err as Error)?.message || err || ""));
        } finally {
            setSaving(false);
        }
    }

    function pickPreset(preset: PresetView) {
        if (disabled || saving) return;
        const name = String(preset.preset || "").trim();
        if (!name) return;
        setCustomOpen(false);
        void savePairing({
            preset: name,
            assistant: { provider: preset.assistant?.provider || "", model: preset.assistant?.model || "" },
            task: { provider: preset.task?.provider || "", model: preset.task?.model || "" },
        });
    }

    function pickCustom() {
        if (disabled || saving) return;
        setCustomOpen(true);
        const fallbackTask = view.presets?.[0]?.task || {};
        setCustomAssistantProvider((prev) => prev || String(storedAssistant.provider || "").trim());
        setCustomAssistantModel((prev) => prev || String(storedAssistant.model || "").trim() || "auto");
        setCustomTaskProvider((prev) => prev || String(storedTask.provider || "").trim() || String(fallbackTask.provider || "").trim());
        setCustomTaskModel((prev) => prev || String(storedTask.model || "").trim() || String(fallbackTask.model || "").trim());
    }

    const customAssistantModelText = (customAssistantModel || "").trim() || "auto";
    // 官方档位（low/mid/high）需要挂在官方服务商名下才解析得动；
    // 只有 auto 才允许空服务商（官方 auto）。
    const customAssistantProviderForSave = customAssistantProvider.trim()
        || (customAssistantModelText.toLowerCase() === "auto" ? "" : (hubProvider?.name || "").trim());
    const customAssistantReady = customAssistantModelText.toLowerCase() === "auto" || !!customAssistantProviderForSave;
    const customCanSave = !!customTaskProvider.trim() && customAssistantReady;

    function saveCustom() {
        if (disabled || saving) return;
        if (!customCanSave) return;
        const assistantModel = customAssistantModelText;
        const assistantProvider = customAssistantProviderForSave;
        setCustomOpen(false);
        void savePairing({
            preset: "custom",
            assistant: { provider: assistantProvider, model: assistantModel },
            task: { provider: customTaskProvider.trim(), model: (customTaskModel || "").trim() },
        });
    }

    function customModelOptions(providerName: string, kind: "assistant" | "task"): string[] {
        const found = providers.find((item) => (item.name || "").trim() === providerName.trim());
        if (found) return providerModels(found);
        if (kind === "assistant" && !providerName.trim()) return hubOfficialModelAliases();
        return [];
    }

    const customAssistantModels = customModelOptions(customAssistantProvider, "assistant");
    const customTaskModels = customModelOptions(customTaskProvider, "task");
    const taskProviderChoices = providers.filter((provider) =>
        isHub(provider) || provider.connection_test_passed !== false);
    const assistantProviderChoices = hubProvider
        ? [hubProvider, ...providers.filter((provider) => provider !== hubProvider)]
        : providers;

    function handleCustomAssistantProvider(next: string) {
        setCustomAssistantProvider(next);
        const models = customModelOptions(next, "assistant");
        setCustomAssistantModel(isHub(providers.find((p) => (p.name || "").trim() === next)) ? "auto" : (models[0] || ""));
    }

    function handleCustomTaskProvider(next: string) {
        setCustomTaskProvider(next);
        const models = customModelOptions(next, "task");
        setCustomTaskModel(models[0] || "");
    }

    const activeInvalid = saved && (view.assistant?.fell_back === true || view.task?.fell_back === true || view.available === false);
    const activeAssistantText = AssistantOf(providers, lang, view.assistant?.provider_name, view.assistant?.model);
    const activeTaskText = TaskOf(providers, lang, view.task?.provider, view.task?.model);
    const fallbackReason = String(view.task?.model_fell_back_reason || "").trim();

    const presets = (view.presets && view.presets.length > 0) ? view.presets : [
        { preset: "quick", assistant: {}, task: {} },
        { preset: "balanced", assistant: {}, task: {} },
        { preset: "max", assistant: {}, task: {} },
    ];

    return (
        <section className="llm-profile-band" data-testid="bubao-model-pairing">
            <div className="llm-profile-band__copy">
                <strong className="llm-profile-band__title">
                    {localizeText(lang, "Bubao model pairing", "布宝模型搭配", "布寶模型搭配")}
                </strong>
                <p className="llm-profile-band__desc" data-testid="bubao-model-pairing-desc">
                    {localizeText(
                        lang,
                        "The assistant model writes Bubao's replies; the task model does the work. Most consumption is on the task model. Saving a pairing only affects later main-chat calls and newly dispatched tasks; running tasks keep the model pinned at dispatch, and the global default model is untouched.",
                        "助手模型负责布宝回话，任务模型负责干活；消耗主要花在任务模型上。改搭配只影响之后的主对话和之后新派发的任务，运行中的任务沿用派发时钉住的模型，不改全局默认模型。",
                        "助手模型負責布寶回話，任務模型負責幹活；消耗主要花在任務模型上。改搭配只影響之後的主對話和之後新派發的任務，執行中的任務沿用派發時釘住的模型，不改全域預設模型。",
                    )}
                </p>
            </div>
            <div className="llm-profile-band__body">
                {loading && (
                    <p className="llm-profile-note">{localizeText(lang, "Loading…", "正在读取…", "正在讀取…")}</p>
                )}
                {error && (
                    <p className="llm-profile-note" role="alert" data-testid="bubao-model-pairing-error">{error}</p>
                )}
                <div className="bubao-pairing-grid" role="group" aria-label={localizeText(lang, "Model pairing presets", "模型搭配预设", "模型搭配預設")}>
                    {presets.map((preset) => {
                        const name = String(preset.preset || "").trim();
                        const active = saved && savedPreset === name;
                        const assistantText = active && saved
                            ? activeAssistantText
                            : AssistantOf(providers, lang, preset.assistant_resolved?.provider_name || preset.assistant?.provider, preset.assistant_resolved?.model || preset.assistant?.model);
                        const taskText = active && saved
                            ? activeTaskText
                            : TaskOf(providers, lang, preset.task_resolved?.provider || preset.task?.provider, preset.task_resolved?.model || preset.task?.model);
                        const unavailable = active ? activeInvalid : preset.available === false;
                        return (
                            <button
                                key={name}
                                type="button"
                                className={`bubao-pairing-card${active ? " bubao-pairing-card--active" : ""}${unavailable ? " bubao-pairing-card--invalid" : ""}`}
                                data-testid={`bubao-pairing-preset-${name}`}
                                data-active={active ? "true" : "false"}
                                data-invalid={unavailable ? "true" : "false"}
                                aria-pressed={active}
                                disabled={disabled || saving}
                                onClick={() => pickPreset(preset)}
                            >
                                <span className="bubao-pairing-card__head">
                                    <strong className="bubao-pairing-card__name">{presetLabel(name, lang)}</strong>
                                    {active && (
                                        <span className="bubao-pairing-card__badge" data-testid={`bubao-pairing-active-${name}`}>
                                            {unavailable
                                                ? localizeText(lang, "Unavailable", "已失效", "已失效")
                                                : localizeText(lang, "Active", "生效中", "生效中")}
                                        </span>
                                    )}
                                </span>
                                <span className="bubao-pairing-card__desc">{presetDesc(name, lang)}</span>
                                <span className="bubao-pairing-card__row">
                                    <span className="bubao-pairing-card__tag">{localizeText(lang, "Assistant", "助手", "助手")}</span>
                                    <span className="bubao-pairing-card__value" data-testid={`bubao-pairing-assistant-${name}`}>{assistantText}</span>
                                </span>
                                <span className="bubao-pairing-card__row">
                                    <span className="bubao-pairing-card__tag">{localizeText(lang, "Task", "任务", "任務")}</span>
                                    <span className="bubao-pairing-card__value" data-testid={`bubao-pairing-task-${name}`}>{taskText}</span>
                                </span>
                            </button>
                        );
                    })}
                    <button
                        type="button"
                        className={`bubao-pairing-card${saved && savedPreset === "custom" ? " bubao-pairing-card--active" : ""}${saved && savedPreset === "custom" && activeInvalid ? " bubao-pairing-card--invalid" : ""}`}
                        data-testid="bubao-pairing-preset-custom"
                        data-active={saved && savedPreset === "custom" ? "true" : "false"}
                        data-invalid={saved && savedPreset === "custom" && activeInvalid ? "true" : "false"}
                        aria-pressed={saved && savedPreset === "custom"}
                        disabled={disabled || saving}
                        onClick={pickCustom}
                    >
                        <span className="bubao-pairing-card__head">
                            <strong className="bubao-pairing-card__name">{presetLabel("custom", lang)}</strong>
                            {saved && savedPreset === "custom" && (
                                <span className="bubao-pairing-card__badge" data-testid="bubao-pairing-active-custom">
                                    {activeInvalid
                                        ? localizeText(lang, "Unavailable", "已失效", "已失效")
                                        : localizeText(lang, "Active", "生效中", "生效中")}
                                </span>
                            )}
                        </span>
                        <span className="bubao-pairing-card__desc">{presetDesc("custom", lang)}</span>
                        <span className="bubao-pairing-card__row">
                            <span className="bubao-pairing-card__tag">{localizeText(lang, "Assistant", "助手", "助手")}</span>
                            <span className="bubao-pairing-card__value" data-testid="bubao-pairing-assistant-custom">
                                {saved && savedPreset === "custom"
                                    ? activeAssistantText
                                    : AssistantOf(providers, lang, customAssistantProvider, customAssistantModel)}
                            </span>
                        </span>
                        <span className="bubao-pairing-card__row">
                            <span className="bubao-pairing-card__tag">{localizeText(lang, "Task", "任务", "任務")}</span>
                            <span className="bubao-pairing-card__value" data-testid="bubao-pairing-task-custom">
                                {saved && savedPreset === "custom"
                                    ? activeTaskText
                                    : TaskOf(providers, lang, customTaskProvider, customTaskModel)}
                            </span>
                        </span>
                    </button>
                </div>
                {activeInvalid && (
                    <p className="llm-profile-note" data-testid="bubao-model-pairing-invalid">
                        {localizeText(
                            lang,
                            fallbackReason
                                ? `The active pairing is unavailable right now (fallback: ${fallbackReason}). New tasks fall back and are marked as fallen back.`
                                : "The active pairing is unavailable right now. New tasks fall back and are marked as fallen back.",
                            fallbackReason
                                ? `当前生效的搭配暂时用不了（已回落：${fallbackReason}），新任务会回落并标「已回落」。`
                                : "当前生效的搭配暂时用不了，新任务会回落并标「已回落」。",
                            fallbackReason
                                ? `目前生效的搭配暫時用不了（已回落：${fallbackReason}），新任務會回落並標「已回落」。`
                                : "目前生效的搭配暫時用不了，新任務會回落並標「已回落」。",
                        )}
                    </p>
                )}
                {customOpen && (
                    <div className="bubao-pairing-custom" data-testid="bubao-pairing-custom-editor">
                        <div className="llm-profile-selectors" style={{ display: "grid", gridTemplateColumns: "repeat(2, minmax(0, 1fr))", gap: 10 }}>
                            <div>
                                <label className="llm-profile-note" htmlFor="bubao-pairing-custom-assistant-provider">
                                    {localizeText(lang, "Assistant provider", "助手服务商", "助手服務商")}
                                </label>
                                <select
                                    id="bubao-pairing-custom-assistant-provider"
                                    data-testid="bubao-pairing-custom-assistant-provider"
                                    value={customAssistantProvider}
                                    disabled={disabled || saving}
                                    style={{ cursor: "pointer", width: "100%" }}
                                    onChange={(event) => handleCustomAssistantProvider(event.target.value)}
                                >
                                    <option value="">{localizeText(lang, "MaClaw official", "MaClaw 官方", "MaClaw 官方")}</option>
                                    {assistantProviderChoices.filter((provider) => !isHub(provider)).map((provider) => (
                                        <option key={provider.id || provider.name} value={(provider.name || "").trim()}>
                                            {(provider.name || provider.id || "").trim()}
                                        </option>
                                    ))}
                                </select>
                            </div>
                            <div>
                                <label className="llm-profile-note" htmlFor="bubao-pairing-custom-assistant-model">
                                    {localizeText(lang, "Assistant model", "助手模型", "助手模型")}
                                </label>
                                <select
                                    id="bubao-pairing-custom-assistant-model"
                                    data-testid="bubao-pairing-custom-assistant-model"
                                    value={customAssistantModels.includes(customAssistantModel) ? customAssistantModel : (customAssistantModels[0] || "auto")}
                                    disabled={disabled || saving}
                                    style={{ cursor: "pointer", width: "100%" }}
                                    onChange={(event) => setCustomAssistantModel(event.target.value)}
                                >
                                    {(customAssistantModels.length > 0 ? customAssistantModels : ["auto"]).map((item) => (
                                        <option key={item} value={item}>{item}</option>
                                    ))}
                                </select>
                            </div>
                            <div>
                                <label className="llm-profile-note" htmlFor="bubao-pairing-custom-task-provider">
                                    {localizeText(lang, "Task provider", "任务服务商", "任務服務商")}
                                </label>
                                <select
                                    id="bubao-pairing-custom-task-provider"
                                    data-testid="bubao-pairing-custom-task-provider"
                                    value={customTaskProvider}
                                    disabled={disabled || saving}
                                    style={{ cursor: "pointer", width: "100%" }}
                                    onChange={(event) => handleCustomTaskProvider(event.target.value)}
                                >
                                    <option value="">{localizeText(lang, "Pick a provider", "请选择服务商", "請選擇服務商")}</option>
                                    {taskProviderChoices.map((provider) => (
                                        <option key={provider.id || provider.name} value={(provider.name || "").trim()}>
                                            {(provider.name || provider.id || "").trim()}
                                        </option>
                                    ))}
                                </select>
                            </div>
                            <div>
                                <label className="llm-profile-note" htmlFor="bubao-pairing-custom-task-model">
                                    {localizeText(lang, "Task model", "任务模型", "任務模型")}
                                </label>
                                <select
                                    id="bubao-pairing-custom-task-model"
                                    data-testid="bubao-pairing-custom-task-model"
                                    value={customTaskModels.includes(customTaskModel) ? customTaskModel : (customTaskModels[0] || "")}
                                    disabled={disabled || saving || !customTaskProvider}
                                    style={{ cursor: "pointer", width: "100%" }}
                                    onChange={(event) => setCustomTaskModel(event.target.value)}
                                >
                                    {customTaskModels.length === 0 && (
                                        <option value="">{localizeText(lang, "Pick a provider first", "先选服务商", "先選服務商")}</option>
                                    )}
                                    {customTaskModels.map((item) => (
                                        <option key={item} value={item}>{item}</option>
                                    ))}
                                </select>
                            </div>
                        </div>
                        <button
                            type="button"
                            className="bubao-pairing-save"
                            data-testid="bubao-pairing-custom-save"
                            disabled={disabled || saving || !customCanSave}
                            onClick={saveCustom}
                        >
                            {localizeText(lang, "Save pairing", "保存搭配", "儲存搭配")}
                        </button>
                    </div>
                )}
            </div>
        </section>
    );
}
