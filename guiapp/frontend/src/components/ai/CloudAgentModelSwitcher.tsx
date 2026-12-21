/**
 * 云端任务输入区底栏的模型切换芯片（与本地 composer 芯片同一槽位）。
 * 一个实例一个选择：切换通过 SwitchCloudAgentModel 推到该实例的 srv
 * （下一轮对话生效），并把选择钉进 AppConfig.CloudAgentModelPins——钉选过
 * 的实例不再被「云端 Agent 默认」的扇出覆盖。编程实例的菜单分 编码/审查
 * 两级（编码 = coding_implement，审查 = 主轮模型），会话实例只有一级；
 * 两级共享的回退项是「官方模型」。
 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
    ClearCloudAgentCodingModel,
    FetchMaclawLLMProfileModels,
    GetCloudAgentModelChoice,
    GetMaclawLLMProfilePanelState,
    ResetCloudAgentModelChoice,
    SwitchCloudAgentModel,
} from "../../../wailsjs/go/main/App";
import { EventsOn } from "../../../wailsjs/runtime";
import { AssistantQuickModelSwitcher } from "./AssistantQuickModelSwitcher";
import { defaultModelForQuickProvider } from "./assistantQuickModelMenu";
import { localizeText } from "./aiAssistantI18n";
import type { Theme } from "./aiAssistantPanelTheme";
import type { SidebarLLMProviderSummary } from "../../types/appShell";
import { presetProviderDisplayName } from "../remote/presetProviderLabel";

type Provider = {
    id: string;
    name: string;
    model?: string;
    models?: string[];
    is_hub_service?: boolean;
    supports_vision?: boolean;
};

type CloudChoice = {
    kind: string;
    official: boolean;
    pinned: boolean;
    providerId: string;
    providerName: string;
    model: string;
    codingProviderId: string;
    codingProviderName: string;
    codingModel: string;
};

type Slot = "" | "review" | "implement";

/** Synthetic context-only provider row shown while the instance runs the Hub official model. */
const OFFICIAL_PROVIDER_ROW_ID = "__cloud_official__";

function choiceFromPayload(raw: any): CloudChoice {
    return {
        kind: String(raw?.kind ?? raw?.Kind ?? "").trim(),
        official: raw?.official === true || raw?.Official === true,
        pinned: raw?.pinned === true || raw?.Pinned === true,
        providerId: String(raw?.providerId ?? raw?.ProviderID ?? "").trim(),
        providerName: String(raw?.providerName ?? raw?.ProviderName ?? "").trim(),
        model: String(raw?.model ?? raw?.Model ?? "").trim(),
        codingProviderId: String(raw?.codingProviderId ?? raw?.CodingProviderID ?? "").trim(),
        codingProviderName: String(raw?.codingProviderName ?? raw?.CodingProviderName ?? "").trim(),
        codingModel: String(raw?.codingModel ?? raw?.CodingModel ?? "").trim(),
    };
}

function modelIdsFromCatalog(items: any): string[] {
    if (!Array.isArray(items)) return [];
    const seen = new Set<string>();
    const out: string[] = [];
    for (const item of items) {
        const id = String(item?.id ?? item?.ID ?? item?.name ?? item?.Name ?? "").trim();
        if (!id || seen.has(id)) continue;
        seen.add(id);
        out.push(id);
    }
    return out;
}

/** `cloud-agent:<id>` (the cloud chat's projectPath) to the instance id. */
export function cloudAgentInstanceIdFromPath(path: string): string {
    const raw = String(path || "").trim();
    const prefix = "cloud-agent:";
    if (!raw.startsWith(prefix)) return "";
    const rest = raw.slice(prefix.length);
    const split = rest.indexOf(":");
    return (split < 0 ? rest : rest.slice(0, split)).trim();
}

function sortProviderFirst(providers: SidebarLLMProviderSummary[], providerId: string): SidebarLLMProviderSummary[] {
    const id = String(providerId || "").trim();
    if (!id) return providers;
    const index = providers.findIndex((item) => item.id === id);
    if (index <= 0) return providers;
    const next = providers.slice();
    const [picked] = next.splice(index, 1);
    next.unshift(picked);
    return next;
}

function listedModelsWithCurrent(models: string[], current: string): string[] {
    const out: string[] = [];
    const seen = new Set<string>();
    const add = (raw: string | undefined | null) => {
        const m = String(raw || "").trim();
        if (!m || seen.has(m)) return;
        seen.add(m);
        out.push(m);
    };
    add(current);
    for (const m of models || []) add(m);
    return out;
}

function pairEqual(aId: string, aModel: string, bId: string, bModel: string): boolean {
    return String(aId || "").trim() === String(bId || "").trim()
        && String(aModel || "").trim() === String(bModel || "").trim();
}

export type CloudAgentModelSwitcherProps = {
    /** The cloud chat's projectPath (`cloud-agent:<id>`) or the bare id. */
    instanceId: string;
    /** "coding" | "session" | "" (unknown kinds render the single-slot menu). */
    cloudKind: string;
    lang: string;
    theme: Theme;
    /** False when the hosting panel is inactive: an open menu closes and drops a staged pick. */
    active?: boolean;
    showToast?: (message: string, tone?: "success" | "warning" | "error", durationMs?: number) => void;
};

export function CloudAgentModelSwitcher({ instanceId, cloudKind, lang, theme, active = true, showToast }: CloudAgentModelSwitcherProps) {
    const tr = useCallback(
        (en: string, zh: string, zhHant: string = zh) => localizeText(lang, en, zh, zhHant),
        [lang],
    );
    const [choice, setChoice] = useState<CloudChoice | null>(null);
    const [providers, setProviders] = useState<SidebarLLMProviderSummary[]>([]);
    // Staged pair per slot: a provider click shows the pick immediately and
    // resolves its first model before the push lands.
    const [reviewOverride, setReviewOverride] = useState<{ providerId: string; model: string } | null>(null);
    const [codingOverride, setCodingOverride] = useState<{ providerId: string; model: string } | null>(null);
    const [fetched, setFetched] = useState<Record<string, string[]>>({});
    const [loadingId, setLoadingId] = useState("");
    const [codingLoadingId, setCodingLoadingId] = useState("");
    const [savePending, setSavePending] = useState(false);
    const seqRef = useRef(0);
    const providersSeqRef = useRef(0);
    const reviewTokenRef = useRef(0);
    const codingTokenRef = useRef(0);
    const writeRef = useRef<{ slot: Slot; providerId: string; model: string } | null>(null);
    const writingRef = useRef(false);

    const isCoding = cloudKind === "coding";
    // The task-page chip receives the cloud chat's projectPath
    // (`cloud-agent:<id>` or `cloud-agent:<id>:<task>`), while every Go
    // binding takes the bare instance id. Resolve once so reads and writes
    // address the same instance.
    const resolvedInstanceId = useMemo(
        () => cloudAgentInstanceIdFromPath(instanceId) || String(instanceId || "").trim(),
        [instanceId],
    );

    const reload = useCallback(async (target: string): Promise<CloudChoice | null> => {
        if (!target || typeof GetCloudAgentModelChoice !== "function") return null;
        const token = ++seqRef.current;
        try {
            const raw = await GetCloudAgentModelChoice(target);
            if (token !== seqRef.current) return null;
            const next = choiceFromPayload(raw);
            setChoice(next);
            return next;
        } catch {
            // Keep what is on screen; a failed read must not clear the chip.
            return null;
        }
    }, []);

    const loadProviders = useCallback(async (): Promise<SidebarLLMProviderSummary[]> => {
        if (typeof GetMaclawLLMProfilePanelState !== "function") return [];
        // Only the newest load may publish: a mount load and an event load
        // racing would otherwise let the slower, older snapshot win.
        const token = ++providersSeqRef.current;
        try {
            const state = (await GetMaclawLLMProfilePanelState()) as unknown as { providers?: Provider[] };
            const list: SidebarLLMProviderSummary[] = [];
            for (const provider of state?.providers || []) {
                if (provider?.is_hub_service) continue; // 云端推送不走 hub 服务行
                const id = String(provider?.id || "").trim();
                if (!id) continue;
                list.push({
                    id,
                    name: String(provider?.name || "").trim(),
                    url: "",
                    isHubService: false,
                    model: String(provider?.model || "").trim(),
                    models: (provider?.models || []).map((m) => String(m || "").trim()).filter(Boolean),
                    supportsVision: provider?.supports_vision === true,
                });
            }
            if (token === providersSeqRef.current) setProviders(list);
            return list;
        } catch {
            return [];
        }
    }, []);

    useEffect(() => {
        const id = resolvedInstanceId;
        setChoice(null);
        setReviewOverride(null);
        setCodingOverride(null);
        if (!id) return;
        void loadProviders();
        void reload(id);
        let off: unknown;
        try {
            // A 大模型配置 save re-fans the cloud default onto unpinned
            // instances and may add/remove providers; refresh both the choice
            // and this chip's self-loaded catalog, like the local chips do.
            off = EventsOn("llm-profiles-changed", () => { void loadProviders(); void reload(id); });
        } catch {
            off = undefined;
        }
        return () => {
            if (typeof off === "function") (off as () => void)();
        };
    }, [resolvedInstanceId, loadProviders, reload]);

    const fetchModels = useCallback(async (nextProviderId: string, coding: boolean): Promise<string[]> => {
        const id = String(nextProviderId || "").trim();
        if (!id || typeof FetchMaclawLLMProfileModels !== "function") return [];
        const setter = coding ? setCodingLoadingId : setLoadingId;
        setter(id);
        try {
            const items = await FetchMaclawLLMProfileModels(id);
            const ids = modelIdsFromCatalog(items);
            if (ids.length > 0) {
                setFetched((previous) => ({ ...previous, [id]: ids }));
            }
            return ids;
        } catch {
            return [];
        } finally {
            setter((current: string) => (current === id ? "" : current));
        }
    }, []);

    // Serialized writes: the chip stages fast, the hub round-trips slowly.
    // A second pick during a push replaces the queued job instead of racing.
    const runWrite = useCallback(async (job: { slot: Slot; providerId: string; model: string }) => {
        writeRef.current = job;
        if (writingRef.current) return;
        writingRef.current = true;
        setSavePending(true);
        let failed: unknown = null;
        let wroteSlot: Slot = "";
        try {
            while (writeRef.current) {
                const current = writeRef.current;
                writeRef.current = null;
                wroteSlot = current.slot;
                failed = null;
                try {
                    if (current.slot === "implement") {
                        await SwitchCloudAgentModel(resolvedInstanceId, "implement", current.providerId, current.model);
                    } else if (isCoding) {
                        await SwitchCloudAgentModel(resolvedInstanceId, "review", current.providerId, current.model);
                    } else {
                        await SwitchCloudAgentModel(resolvedInstanceId, "", current.providerId, current.model);
                    }
                } catch (err) {
                    failed = err;
                    if (writeRef.current) { failed = null; continue; }
                    break;
                }
            }
            const saved = await reload(resolvedInstanceId);
            if (saved && !writeRef.current) {
                // The choice read-back now carries the written pair; the
                // staged overrides would only mask a later external change.
                setReviewOverride(null);
                setCodingOverride(null);
            }
            if (failed) {
                showToast?.(tr(`Could not switch the cloud model: ${failed}`, `没能切换云端模型：${failed}`, `沒能切換雲端模型：${failed}`), "error", 9000);
                return;
            }
            if (!saved) return;
            if (wroteSlot === "implement") {
                showToast?.(
                    tr("Saved the cloud coding model. The next turn uses it.", "已切换云端编码模型，下一轮对话生效。", "已切換雲端編碼模型，下一輪對話生效。"),
                    "success",
                );
                return;
            }
            showToast?.(
                saved.official
                    ? tr("Back on the official cloud model. The next turn uses it.", "已切回官方云端模型，下一轮对话生效。", "已切回官方雲端模型，下一輪對話生效。")
                    : tr("Saved the cloud model. The next turn uses it.", "已切换云端模型，下一轮对话生效。", "已切換雲端模型，下一輪對話生效。"),
                "success",
            );
        } finally {
            writingRef.current = false;
            setSavePending(false);
            const pending = writeRef.current;
            if (pending) void runWrite(pending);
        }
    }, [resolvedInstanceId, isCoding, reload, showToast, tr]);

    const push = useCallback((slot: Slot, providerId: string, model: string) => {
        const id = String(providerId || "").trim();
        const modelTrim = String(model || "").trim();
        if (!id || !modelTrim) return;
        if (slot === "implement") setCodingOverride({ providerId: id, model: modelTrim });
        else setReviewOverride({ providerId: id, model: modelTrim });
        void runWrite({ slot, providerId: id, model: modelTrim });
    }, [runWrite]);

    const onSwitchProvider = useCallback((nextProviderId: string) => {
        const provider = providers.find((item) => item.id === nextProviderId)
            ?? providers.find((item) => item.name === nextProviderId);
        if (!provider?.id) return;
        const slot: Slot = isCoding ? "review" : "";
        const nextModel = defaultModelForQuickProvider(provider);
        if (nextModel) {
            push(slot, provider.id, nextModel);
            return;
        }
        setReviewOverride({ providerId: provider.id, model: "" });
        const token = ++reviewTokenRef.current;
        const stagedId = provider.id;
        void fetchModels(stagedId, false).then((ids) => {
            if (reviewTokenRef.current !== token) return;
            const first = ids[0] || "";
            if (!first) {
                setReviewOverride(null);
                void reload(resolvedInstanceId);
                return;
            }
            push(slot, stagedId, first);
        });
    }, [fetchModels, resolvedInstanceId, isCoding, providers, push, reload]);

    const onSwitchModel = useCallback((modelId: string) => {
        const next = String(modelId || "").trim();
        const id = reviewOverride?.providerId || choice?.providerId || providers[0]?.id || "";
        if (!next || !id) return;
        push(isCoding ? "review" : "", id, next);
    }, [choice?.providerId, isCoding, providers, push, reviewOverride?.providerId]);

    const onFollowAssignment = useCallback(() => {
        if (typeof ResetCloudAgentModelChoice !== "function" || savePending) return;
        setReviewOverride(null);
        setCodingOverride(null);
        setSavePending(true);
        void (async () => {
            try {
                await ResetCloudAgentModelChoice(resolvedInstanceId);
                await reload(resolvedInstanceId);
                showToast?.(tr("Back on the official cloud model. The next turn uses it.", "已切回官方云端模型，下一轮对话生效。", "已切回官方雲端模型，下一輪對話生效。"), "success");
            } catch (err) {
                showToast?.(tr(`Could not switch the cloud model: ${err}`, `没能切换云端模型：${err}`, `沒能切換雲端模型：${err}`), "error", 9000);
            } finally {
                setSavePending(false);
            }
        })();
    }, [resolvedInstanceId, reload, savePending, showToast, tr]);

    const onCodingFollow = useCallback(() => {
        if (typeof ClearCloudAgentCodingModel !== "function" || savePending) return;
        setCodingOverride(null);
        setSavePending(true);
        void (async () => {
            try {
                await ClearCloudAgentCodingModel(resolvedInstanceId);
                await reload(resolvedInstanceId);
                showToast?.(tr("Coding now matches the review model. The next turn uses it.", "编码已改回与审查相同，下一轮对话生效。", "編碼已改回與審查相同，下一輪對話生效。"), "success");
            } catch (err) {
                showToast?.(tr(`Could not switch the cloud model: ${err}`, `没能切换云端模型：${err}`, `沒能切換雲端模型：${err}`), "error", 9000);
            } finally {
                setSavePending(false);
            }
        })();
    }, [resolvedInstanceId, reload, savePending, showToast, tr]);

    const onSwitchCodingProvider = useCallback((nextProviderId: string) => {
        const provider = providers.find((item) => item.id === nextProviderId)
            ?? providers.find((item) => item.name === nextProviderId);
        if (!provider?.id) return;
        const nextModel = defaultModelForQuickProvider(provider);
        if (nextModel) {
            push("implement", provider.id, nextModel);
            return;
        }
        setCodingOverride({ providerId: provider.id, model: "" });
        const token = ++codingTokenRef.current;
        const stagedId = provider.id;
        void fetchModels(stagedId, true).then((ids) => {
            if (codingTokenRef.current !== token) return;
            const first = ids[0] || "";
            if (!first) {
                setCodingOverride(null);
                void reload(resolvedInstanceId);
                return;
            }
            push("implement", stagedId, first);
        });
    }, [fetchModels, resolvedInstanceId, providers, push, reload]);

    const onSwitchCodingModel = useCallback((modelId: string) => {
        const next = String(modelId || "").trim();
        const id = codingOverride?.providerId || choice?.codingProviderId || choice?.providerId || providers[0]?.id || "";
        if (!next || !id) return;
        push("implement", id, next);
    }, [choice?.codingProviderId, choice?.providerId, codingOverride?.providerId, providers, push]);

    const reviewProviderId = reviewOverride?.providerId || choice?.providerId || "";
    const reviewModel = reviewOverride ? reviewOverride.model : (choice?.model || "");
    const official = reviewOverride ? false : !!choice?.official;
    const sorted = useMemo(() => sortProviderFirst(providers, reviewProviderId), [providers, reviewProviderId]);
    const reviewProvider = sorted.find((item) => item.id === reviewProviderId) || null;
    const modelOptions = useMemo(
        () => listedModelsWithCurrent(fetched[reviewProviderId] || reviewProvider?.models || [], reviewModel),
        [fetched, reviewModel, reviewProvider, reviewProviderId],
    );

    // On the official model there is no custom provider to mark as "current":
    // a synthetic first row carries the selection so every real provider stays
    // a selectable switch target (resolveQuickModelMenuSections treats row 0
    // as the context-only current provider).
    const menuProviders = useMemo(() => {
        if (!official) return sorted;
        return [
            {
                id: OFFICIAL_PROVIDER_ROW_ID,
                name: tr("Official model", "官方模型", "官方模型"),
                url: "",
                isHubService: false,
            },
            ...sorted.filter((item) => item.id !== OFFICIAL_PROVIDER_ROW_ID),
        ];
    }, [official, sorted, tr]);

    const codingProviderId = codingOverride?.providerId || choice?.codingProviderId || "";
    const codingModel = codingOverride ? codingOverride.model : (choice?.codingModel || "");
    const codingSorted = useMemo(
        () => sortProviderFirst(menuProviders, codingProviderId || reviewProviderId),
        [codingProviderId, reviewProviderId, menuProviders],
    );
    // When the coding slot follows the review pair there is no coding pair of
    // its own: the section still shows the effective (review) provider's
    // models so picking one pins the coding slot explicitly.
    const effectiveCodingProviderId = codingProviderId || reviewProviderId;
    const effectiveCodingModel = codingModel || reviewModel;
    const codingProvider = codingSorted.find((item) => item.id === effectiveCodingProviderId) || null;
    const codingModelOptions = useMemo(
        () => listedModelsWithCurrent(fetched[effectiveCodingProviderId] || codingProvider?.models || [], effectiveCodingModel),
        [effectiveCodingModel, codingProvider, effectiveCodingProviderId, fetched],
    );
    // 编码 follows 审查 when no explicit coding pair exists (single-set
    // instance); the menu then reads the section as 与审查相同.
    const codingFollows = !codingProviderId && !codingModel;
    const codingVisible = isCoding;
    const codingDiffers = !!codingModel && !pairEqual(codingProviderId, codingModel, reviewProviderId, reviewModel);

    const onOpenModelMenu = useCallback(() => {
        const id = reviewOverride?.providerId || choice?.providerId || "";
        if (id) void fetchModels(id, false);
        const codingId = codingOverride?.providerId || choice?.codingProviderId || "";
        if (codingId && codingId !== id) void fetchModels(codingId, true);
    }, [choice?.codingProviderId, choice?.providerId, codingOverride?.providerId, fetchModels, reviewOverride?.providerId]);

    const onDismissModelMenu = useCallback(() => {
        // A dismissed menu drops a provider click whose first-model fetch is
        // still in flight: bump the token so the late response cannot push
        // after the close, and let the chip read the settled choice again.
        const pendingReview = !!reviewOverride && !reviewOverride.model;
        const pendingCoding = !!codingOverride && !codingOverride.model;
        if (!pendingReview && !pendingCoding) return;
        if (pendingReview) {
            reviewTokenRef.current += 1;
            setReviewOverride(null);
        }
        if (pendingCoding) {
            codingTokenRef.current += 1;
            setCodingOverride(null);
        }
        void reload(resolvedInstanceId);
    }, [codingOverride, resolvedInstanceId, reload, reviewOverride]);

    if (!choice && providers.length === 0) return null;
    if (providers.length === 0 && !reviewModel) return null;

    const reviewName = presetProviderDisplayName(lang, reviewProvider?.name || choice?.providerName || "");
    const reviewPair = [reviewName, reviewModel].filter(Boolean).join(" · ");
    const codingSuffix = [
        presetProviderDisplayName(lang, codingProvider?.name || choice?.codingProviderName || ""),
        codingModel,
    ].filter(Boolean).join(" · ");
    const label = codingVisible && codingDiffers
        ? [codingSuffix, reviewPair].filter(Boolean).join(" · ")
        : (official || !reviewPair ? tr("Official model", "官方模型", "官方模型") : reviewPair);
    const title = [
        tr("Switch model or provider", "切换模型或服务商", "切換模型或服務商"),
        tr("Takes effect on the next conversation turn.", "下一轮对话生效。", "下一輪對話生效。"),
    ].join("\n");

    return (
        <AssistantQuickModelSwitcher
            // 每个实例一枚芯片：切换实例时整枚重挂。否则换会话只是外层状态
            // 重置，内层还挂在屏幕上——开着的菜单突然变成新会话的数据，且旧
            // 实例「菜单开着就丢弃 staged 选择」的卸载契约永远不触发。
            key={resolvedInstanceId}
            lang={lang}
            theme={theme}
            active={active}
            availableProviders={menuProviders}
            currentModel={reviewModel}
            modelOptions={modelOptions}
            modelsLoading={!!reviewProviderId && loadingId === reviewProviderId}
            onSwitchProvider={onSwitchProvider}
            onSwitchModel={onSwitchModel}
            onOpenModelMenu={onOpenModelMenu}
            onDismissModelMenu={onDismissModelMenu}
            providerSelectionPending={!!reviewOverride && !reviewOverride.model}
            profileSavePending={savePending}
            chipTestId="cloud-agent-model-chip"
            labelOverride={label}
            titleOverride={title}
            onFollowAssignment={onFollowAssignment}
            followsAssignment={official}
            followAssignmentLabel={tr("Official model", "官方模型", "官方模型")}
            codingFollowLabel={tr("Same as review", "与审查相同", "與審查相同")}
            codingSection={codingVisible ? {
                follows: codingFollows,
                sameAsReview: codingFollows || pairEqual(codingProviderId, codingModel, reviewProviderId, reviewModel),
                providerId: codingProviderId || reviewProviderId,
                providerName: presetProviderDisplayName(lang, codingProvider?.name || choice?.codingProviderName || reviewName),
                model: codingModel || reviewModel,
                modelOptions: codingModelOptions,
                // The effective provider's fetch may run on either side:
                // the review fetch when coding follows, the coding fetch
                // when it is staged or pinned separately.
                modelsLoading: !!effectiveCodingProviderId
                    && (codingLoadingId === effectiveCodingProviderId || loadingId === effectiveCodingProviderId),
                providers: codingSorted,
                onFollow: onCodingFollow,
                onSwitchProvider: onSwitchCodingProvider,
                onSwitchModel: onSwitchCodingModel,
            } : undefined}
        />
    );
}
