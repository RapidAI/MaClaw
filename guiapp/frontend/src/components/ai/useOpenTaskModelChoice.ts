/**
 * The open-task composer chip. A pin is stored on that task only.
 * An empty path leaves the global 模型分配 chip alone.
 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { FetchMaclawLLMProfileModels, GetTaskLLMChoice, SetTaskCodingLLMChoice, SetTaskLLMChoice } from "../../../wailsjs/go/main/App";
import { EventsOn } from "../../../wailsjs/runtime";
import { hubOfficialModelAliases } from "../../utils/capabilityModelLabel";
import type { SidebarLLMProviderSummary } from "../../types/appShell";
import { localizeText } from "./aiAssistantI18n";
import { presetProviderDisplayName } from "../remote/presetProviderLabel";
import { normalizeProjectSessionPath } from "./assistantSessionPath";
import { defaultModelForQuickProvider } from "./assistantQuickModelMenu";
import { codingChipSuffix, listedModelsWithCurrent, taskModelPairEqual, taskModelSamePair } from "./task-config/taskModelChoice";

export interface OpenTaskModelBinding {
    providers: SidebarLLMProviderSummary[];
    currentModel: string;
    modelOptions: string[];
    modelsLoading: boolean;
    label: string;
    title: string;
    followsAssignment: boolean;
    /** Provider named by the pin, or by the assignment this task follows. */
    providerName: string;
    isHubService: boolean;
    /** False until the first read for this path finishes. */
    settled: boolean;
    savePending: boolean;
    /** Resolves once an in-flight pin is on disk. Undefined when nothing is writing. */
    whenSaved: () => Promise<void> | undefined;
    onSwitchProvider: (providerID: string) => void;
    onSwitchModel: (modelId: string) => void;
    onOpenModelMenu: () => void;
    onDismissModelMenu: () => void;
    onFollow: () => void;
    /** Coding tasks only. Chat leaves this unset, so the menu stays one model. */
    coding?: {
        follows: boolean;
        providerId: string;
        providerName: string;
        model: string;
        isHubService?: boolean;
        modelOptions: string[];
        modelsLoading?: boolean;
        providers: SidebarLLMProviderSummary[];
        onFollow: () => void;
        onSwitchProvider: (providerID: string) => void;
        onSwitchModel: (modelId: string) => void;
    };
}

interface Choice {
    providerId: string;
    providerName: string;
    model: string;
    follows: boolean;
    codingProviderId: string;
    codingProviderName: string;
    codingModel: string;
    codingFollows: boolean;
}

function choiceFromPayload(raw: any): Choice {
    return {
        providerId: String(raw?.providerId ?? raw?.ProviderID ?? "").trim(),
        providerName: String(raw?.providerName ?? raw?.ProviderName ?? "").trim(),
        model: String(raw?.model ?? raw?.Model ?? "").trim(),
        follows: raw?.followsAssignment !== false && raw?.FollowsAssignment !== false,
        codingProviderId: String(raw?.codingProviderId ?? raw?.CodingProviderID ?? "").trim(),
        codingProviderName: String(raw?.codingProviderName ?? raw?.CodingProviderName ?? "").trim(),
        codingModel: String(raw?.codingModel ?? raw?.CodingModel ?? "").trim(),
        codingFollows: raw?.codingFollows === true || raw?.CodingFollows === true,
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

export function useOpenTaskModelChoice(args: {
    projectPath?: string | null;
    providers: SidebarLLMProviderSummary[];
    lang: string;
    showToast?: (message: string) => void;
}): OpenTaskModelBinding | null {
    const path = normalizeProjectSessionPath(args.projectPath);
    const providers = args.providers;
    const lang = args.lang;
    const showToast = args.showToast;
    const [choice, setChoice] = useState<Choice | null>(null);
    const [settled, setSettled] = useState(false);
    const [override, setOverride] = useState<{ providerId: string; model: string } | null>(null);
    const [codingOverride, setCodingOverride] = useState<{ providerId: string; model: string } | null>(null);
    const [fetched, setFetched] = useState<Record<string, string[]>>({});
    const [loadingId, setLoadingId] = useState("");
    const [codingLoadingId, setCodingLoadingId] = useState("");
    const [savePending, setSavePending] = useState(false);
    const seqRef = useRef(0);
    const overrideStampRef = useRef(0);
    const codingStampRef = useRef(0);
    const pinTokenRef = useRef(0);
    const codingPinTokenRef = useRef(0);
    const pendingPinRef = useRef<{ providerId: string; token: number } | null>(null);
    const pendingCodingPinRef = useRef<{ providerId: string; token: number } | null>(null);
    const releaseIdleWaitersRef = useRef<() => void>(() => {});
    const pathRef = useRef(path);
    pathRef.current = path;
    // The path effect clears this after paint. Until then the previous task's
    // pin would still be settled, and the live line would keep that name.
    const seenPathRef = useRef(path);
    if (seenPathRef.current !== path) {
        seenPathRef.current = path;
        setChoice(null);
        setOverride(null);
        setCodingOverride(null);
        setSettled(false);
    }

    const pinOverride = useCallback((next: { providerId: string; model: string } | null) => {
        overrideStampRef.current += 1;
        setOverride(next);
    }, []);

    const pinCodingOverride = useCallback((next: { providerId: string; model: string } | null) => {
        codingStampRef.current += 1;
        setCodingOverride(next);
    }, []);

    const reload = useCallback(async (target: string): Promise<Choice | null> => {
        if (!target || typeof GetTaskLLMChoice !== "function") return null;
        const token = ++seqRef.current;
        const stamp = overrideStampRef.current;
        const codingStamp = codingStampRef.current;
        try {
            const raw = await GetTaskLLMChoice(target);
            if (token !== seqRef.current || pathRef.current !== target) return null;
            const next = choiceFromPayload(raw);
            if (stamp !== overrideStampRef.current) return null;
            setChoice(next);
            setOverride(null);
            if (codingStamp === codingStampRef.current) setCodingOverride(null);
            setSettled(true);
            return next;
        } catch {
            // Keep the pin already on screen. Clearing it shows 模型分配
            // while the stored choice is still the one this turn called.
            return null;
        }
    }, []);

    // The browse already moved the stamp, so the write's read-back does not
    // publish. Re-read after that browse is gone, or the chip stays on the
    // choice from before the write. Callers own the send gate: 使用模型分配
    // closes the menu and starts its write in the same turn.
    const rereadAfterCancelledBrowse = useCallback(() => {
        pinOverride(null);
        const target = pathRef.current;
        if (target) void reload(target);
    }, [pinOverride, reload]);

    useEffect(() => {
        let alive = true;
        overrideStampRef.current += 1;
        codingStampRef.current += 1;
        setChoice(null);
        setOverride(null);
        setCodingOverride(null);
        setSettled(false);
        pendingPinRef.current = null;
        pendingCodingPinRef.current = null;
        releaseIdleWaitersRef.current();
        if (!path) return;
        // A failed or discarded read stays unsettled. Settling it would name
        // 模型分配 for the rest of the turn while the pin is still on disk.
        void reload(path).then((published) => {
            if (alive && published) setSettled(true);
        });
        let off: unknown;
        try {
            off = EventsOn("llm-profiles-changed", () => { void reload(path); });
        } catch {
            off = undefined;
        }
        // An MCP create_task/send_command that pins this task's model lands
        // here: without the event an open composer chip keeps the old pair
        // until the next tab switch. The Go payload carries the Go-normalized
        // path (backslashes on Windows), so both sides go through this
        // module's normalizer before comparing — a raw string compare never
        // matches across the separator styles.
        let offTaskLLM: unknown;
        try {
            offTaskLLM = EventsOn("task-llm-changed", (payload?: { projectPath?: string } | string) => {
                const raw = typeof payload === "string"
                    ? payload
                    : String(payload?.projectPath ?? "");
                const changed = normalizeProjectSessionPath(raw);
                if (changed && changed !== pathRef.current) return;
                void reload(pathRef.current);
            });
        } catch {
            offTaskLLM = undefined;
        }
        return () => {
            alive = false;
            if (typeof off === "function") (off as () => void)();
            if (typeof offTaskLLM === "function") (offTaskLLM as () => void)();
        };
    }, [path, reload]);

    const providerId = override?.providerId || choice?.providerId || "";
    const model = override ? override.model : (choice?.model || "");
    const follows = override ? false : (choice ? choice.follows : true);
    const sorted = useMemo(() => sortProviderFirst(providers, providerId), [providers, providerId]);
    const currentProvider = sorted.find((item) => item.id === providerId) || null;

    const modelOptions = useMemo(() => {
        if (currentProvider?.isHubService) return listedModelsWithCurrent(hubOfficialModelAliases(), model);
        return listedModelsWithCurrent(fetched[providerId] || currentProvider?.models || [], model);
    }, [currentProvider, fetched, model, providerId]);

    const codingProviderId = codingOverride?.providerId || choice?.codingProviderId || "";
    const codingModel = codingOverride ? codingOverride.model : (choice?.codingModel || "");
    const codingFollows = codingOverride ? false : !!choice?.codingFollows;
    const codingSorted = useMemo(
        () => sortProviderFirst(providers, codingProviderId || providerId),
        [codingProviderId, providerId, providers],
    );
    const codingProvider = codingSorted.find((item) => item.id === codingProviderId) || null;
    const codingModelOptions = useMemo(() => {
        if (codingProvider?.isHubService) return listedModelsWithCurrent(hubOfficialModelAliases(), codingModel);
        return listedModelsWithCurrent(fetched[codingProviderId] || codingProvider?.models || [], codingModel);
    }, [codingModel, codingProvider, codingProviderId, fetched]);
    // A coding task reports codingFollows even with no coding pin (the empty
    // base), so this also covers a fresh coding task.
    const isCodingTask = !!choice
        && (choice.codingFollows || !!String(choice.codingProviderId || "").trim() || !!String(choice.codingModel || "").trim());

    const writeRef = useRef<{ path: string; providerId: string; model: string; role: "review" | "coding" } | null>(null);
    const writingRef = useRef(false);
    const writeWaitRef = useRef<{ promise: Promise<void>; resolve: () => void } | null>(null);
    const releaseWriteWaiters = useCallback(() => {
        // A provider click can still be resolving its first model. The chip
        // already shows that provider, so a send keeps waiting for the pin.
        if (writeRef.current || pendingPinRef.current || pendingCodingPinRef.current) return;
        const pending = writeWaitRef.current;
        writeWaitRef.current = null;
        pending?.resolve();
    }, []);
    releaseIdleWaitersRef.current = () => {
        if (writingRef.current || writeRef.current) return;
        releaseWriteWaiters();
    };
    const whenSaved = useCallback((): Promise<void> | undefined => {
        if (!writingRef.current && !writeRef.current && !pendingPinRef.current && !pendingCodingPinRef.current) return undefined;
        if (writeWaitRef.current) return writeWaitRef.current.promise;
        let resolve = () => {};
        const promise = new Promise<void>((done) => { resolve = done; });
        writeWaitRef.current = { promise, resolve };
        return promise;
    }, []);

    const remember = useCallback(async (target: string, nextProviderId: string, nextModel: string, role: "review" | "coding" = "review") => {
        const writer = role === "coding" ? SetTaskCodingLLMChoice : SetTaskLLMChoice;
        if (!target || typeof writer !== "function") return;
        writeRef.current = { path: target, providerId: nextProviderId, model: nextModel, role };
        if (writingRef.current) return;
        writingRef.current = true;
        setSavePending(true);
        try {
            let failed: unknown = null;
            let wrotePath = "";
            let wroteRole: "review" | "coding" = role;
            let wroteEmpty = false;
            while (writeRef.current) {
                const job = writeRef.current;
                writeRef.current = null;
                const jobWriter = job.role === "coding" ? SetTaskCodingLLMChoice : SetTaskLLMChoice;
                wroteRole = job.role;
                wroteEmpty = !String(job.providerId || "").trim() && !String(job.model || "").trim();
                if (typeof jobWriter !== "function") {
                    wrotePath = job.path;
                    failed = new Error("missing writer");
                    break;
                }
                try {
                    await jobWriter(job.path, job.providerId, job.model);
                    wrotePath = job.path;
                    failed = null;
                } catch (err) {
                    wrotePath = job.path;
                    failed = err;
                    if (writeRef.current) {
                        failed = null;
                        continue;
                    }
                    break;
                }
            }
            // The pin is on disk. A send that started after the chip changed
            // can read it now; the read-back and toast stay off that path.
            releaseWriteWaiters();
            const stamp = overrideStampRef.current;
            const codingStamp = codingStampRef.current;
            if (!pathRef.current || wrotePath !== pathRef.current) return;
            const saved = await reload(pathRef.current);
            if (wrotePath !== pathRef.current || writeRef.current || stamp !== overrideStampRef.current) return;
            if (wroteRole === "coding" && codingStamp !== codingStampRef.current) return;
            if (failed) {
                showToast?.(wroteRole === "coding"
                    ? localizeText(
                        lang,
                        `Could not save this task's coding model: ${failed}`,
                        `没能记住这个任务的编码模型：${failed}`,
                        `沒能記住這個任務的編碼模型：${failed}`,
                    )
                    : localizeText(
                        lang,
                        `Could not save this task's model: ${failed}`,
                        `没能记住这个任务的模型：${failed}`,
                        `沒能記住這個任務的模型：${failed}`,
                    ));
                return;
            }
            if (!saved) return;
            if (wroteRole === "coding") {
                // A cleared coding pin and an empty write mean the same thing:
                // the slot uses the 模型分配's coding model (the base).
                showToast?.(saved.codingFollows || wroteEmpty
                    ? localizeText(
                        lang,
                        "Coding follows the assigned coding model again. Takes effect from the next request.",
                        "编码已改回模型分配里的编码模型，将从下一个请求开始生效。",
                        "編碼已改回模型分配裡的編碼模型，將從下一個請求開始生效。",
                    )
                    : localizeText(
                        lang,
                        "Saved this task's coding model. Takes effect from the next request.",
                        "已记住这个任务的编码模型，将从下一个请求开始生效。",
                        "已記住這個任務的編碼模型，將從下一個請求開始生效。",
                    ));
                return;
            }
            showToast?.(saved.follows
                ? localizeText(
                    lang,
                    isCodingTask
                        ? "Review matches the coding model again. Takes effect from the next request."
                        : "This task follows model assignment again. Takes effect from the next request.",
                    isCodingTask
                        ? "审查已改回与编码相同，将从下一个请求开始生效。"
                        : "这个任务已改回跟随模型分配，将从下一个请求开始生效。",
                    isCodingTask
                        ? "審查已改回與編碼相同，將從下一個請求開始生效。"
                        : "這個任務已改回跟隨模型分配，將從下一個請求開始生效。",
                )
                : localizeText(
                    lang,
                    "Saved for this task. Takes effect from the next request.",
                    "已记住这个任务的模型，将从下一个请求开始生效。",
                    "已記住這個任務的模型，將從下一個請求開始生效。",
                ));
        } finally {
            writingRef.current = false;
            setSavePending(false);
            const pending = writeRef.current;
            if (pending) {
                void remember(pending.path, pending.providerId, pending.model, pending.role);
            }
            if (!writingRef.current && !writeRef.current) releaseWriteWaiters();
        }
    }, [isCodingTask, lang, releaseWriteWaiters, reload, showToast]);

    const fetchModels = useCallback(async (nextProviderId: string) => {
        const id = String(nextProviderId || "").trim();
        if (!id || typeof FetchMaclawLLMProfileModels !== "function") return [] as string[];
        const provider = providers.find((item) => item.id === id);
        if (provider?.isHubService) return hubOfficialModelAliases();
        setLoadingId(id);
        try {
            const items = await FetchMaclawLLMProfileModels(id);
            const ids = modelIdsFromCatalog(items);
            if (ids.length > 0) {
                setFetched((previous) => ({ ...previous, [id]: ids }));
            }
            return ids;
        } catch {
            return [] as string[];
        } finally {
            setLoadingId((current) => (current === id ? "" : current));
        }
    }, [providers]);

    const onSwitchProvider = useCallback((nextProviderId: string) => {
        if (!path) return;
        const provider = providers.find((item) => item.id === nextProviderId)
            ?? providers.find((item) => item.name === nextProviderId);
        if (!provider?.id) return;
        const providerId = provider.id;
        const nextModel = defaultModelForQuickProvider(provider);
        pinOverride({ providerId, model: nextModel });
        if (nextModel) {
            pendingPinRef.current = null;
            void remember(path, providerId, nextModel);
            return;
        }
        const token = ++pinTokenRef.current;
        pendingPinRef.current = { providerId, token };
        void fetchModels(providerId).then((ids) => {
            if (pendingPinRef.current?.token !== token) {
                if (!writingRef.current && !writeRef.current && !pendingPinRef.current) releaseWriteWaiters();
                return;
            }
            pendingPinRef.current = null;
            const first = ids[0] || "";
            if (!first) {
                rereadAfterCancelledBrowse();
                if (!writingRef.current && !writeRef.current) releaseWriteWaiters();
                return;
            }
            pinOverride({ providerId, model: first });
            void remember(path, providerId, first);
        });
    }, [fetchModels, path, pinOverride, providers, releaseWriteWaiters, remember, rereadAfterCancelledBrowse]);

    const onSwitchModel = useCallback((modelId: string) => {
        if (!path) return;
        const next = String(modelId || "").trim();
        const id = override?.providerId || choice?.providerId || sorted[0]?.id || "";
        if (!next || !id) return;
        pendingPinRef.current = null;
        pinOverride({ providerId: id, model: next });
        void remember(path, id, next);
    }, [choice?.providerId, override?.providerId, path, pinOverride, remember, sorted]);

    const onFollow = useCallback(() => {
        if (!path) return;
        pendingPinRef.current = null;
        pinOverride(null);
        void remember(path, "", "");
    }, [path, pinOverride, remember]);

    const fetchCodingModels = useCallback(async (nextProviderId: string) => {
        const id = String(nextProviderId || "").trim();
        if (!id || typeof FetchMaclawLLMProfileModels !== "function") return [] as string[];
        const provider = providers.find((item) => item.id === id);
        if (provider?.isHubService) return hubOfficialModelAliases();
        setCodingLoadingId(id);
        try {
            const items = await FetchMaclawLLMProfileModels(id);
            const ids = modelIdsFromCatalog(items);
            if (ids.length > 0) {
                setFetched((previous) => ({ ...previous, [id]: ids }));
            }
            return ids;
        } catch {
            return [] as string[];
        } finally {
            setCodingLoadingId((current) => (current === id ? "" : current));
        }
    }, [providers]);

    const clearCodingPin = useCallback(() => {
        if (!path) return;
        pendingCodingPinRef.current = null;
        pinCodingOverride(null);
        void remember(path, "", "", "coding");
    }, [path, pinCodingOverride, remember]);

    const onCodingFollow = useCallback(() => {
        if (!path) return;
        // The coding level's follow row is 使用模型分配: clear the coding pin
        // so the slot uses the 模型分配's coding model. Coding is the base —
        // there is no "same as review" pin to write anymore.
        clearCodingPin();
    }, [clearCodingPin]);

    const storeCoding = useCallback((nextProviderId: string, nextModel: string) => {
        if (!path) return;
        // Equality is the coding pair this task already runs, known only when
        // the read actually reported one. Falling back to the REVIEW pair here
        // (the old coding-follows-review direction) cleared a pick that should
        // have been stored, or stored a redundant pin (observed 2026-12-19).
        // With no reported coding pair the effective model is unknown — write
        // the explicit pin and let the backend normalize it against the
        // layers (SetTaskCodingLLMChoice does that authoritatively).
        const effectiveId = String(choice?.codingProviderId || "").trim();
        const effectiveModel = String(choice?.codingModel || "").trim();
        if (effectiveId && effectiveModel && taskModelPairEqual(nextProviderId, nextModel, effectiveId, effectiveModel)) {
            clearCodingPin();
            return;
        }
        pendingCodingPinRef.current = null;
        pinCodingOverride({ providerId: nextProviderId, model: nextModel });
        void remember(path, nextProviderId, nextModel, "coding");
    }, [choice?.codingModel, choice?.codingProviderId, clearCodingPin, path, pinCodingOverride, remember]);

    const onSwitchCodingProvider = useCallback((nextProviderId: string) => {
        if (!path) return;
        const provider = providers.find((item) => item.id === nextProviderId)
            ?? providers.find((item) => item.name === nextProviderId);
        if (!provider?.id) return;
        const nextId = provider.id;
        const nextModel = defaultModelForQuickProvider(provider);
        if (nextModel) {
            storeCoding(nextId, nextModel);
            return;
        }
        pinCodingOverride({ providerId: nextId, model: "" });
        const token = ++codingPinTokenRef.current;
        pendingCodingPinRef.current = { providerId: nextId, token };
        void fetchCodingModels(nextId).then((ids) => {
            if (pendingCodingPinRef.current?.token !== token) {
                if (!writingRef.current && !writeRef.current && !pendingPinRef.current && !pendingCodingPinRef.current) releaseWriteWaiters();
                return;
            }
            pendingCodingPinRef.current = null;
            const first = ids[0] || "";
            if (!first) {
                pinCodingOverride(null);
                const target = pathRef.current;
                if (target) void reload(target);
                if (!writingRef.current && !writeRef.current) releaseWriteWaiters();
                return;
            }
            storeCoding(nextId, first);
        });
    }, [fetchCodingModels, path, pinCodingOverride, providers, releaseWriteWaiters, reload, storeCoding]);

    const onSwitchCodingModel = useCallback((modelId: string) => {
        const next = String(modelId || "").trim();
        const id = codingOverride?.providerId || choice?.codingProviderId || providerId || "";
        if (!next || !id) return;
        storeCoding(id, next);
    }, [choice?.codingProviderId, codingOverride?.providerId, providerId, storeCoding]);

    const onOpenModelMenu = useCallback(() => {
        const id = override?.providerId || choice?.providerId || "";
        if (id) void fetchModels(id);
        const codingId = codingOverride?.providerId || choice?.codingProviderId || "";
        if (codingId && codingId !== id) void fetchCodingModels(codingId);
    }, [choice?.codingProviderId, choice?.providerId, codingOverride?.providerId, fetchCodingModels, fetchModels, override?.providerId]);

    const onDismissModelMenu = useCallback(() => {
        const reviewPending = pendingPinRef.current;
        const codingPending = pendingCodingPinRef.current;
        if (!reviewPending && !codingPending) return;
        pendingPinRef.current = null;
        pendingCodingPinRef.current = null;
        if (reviewPending) {
            rereadAfterCancelledBrowse();
            return;
        }
        pinCodingOverride(null);
        const target = pathRef.current;
        if (target) void reload(target);
    }, [pinCodingOverride, reload, rereadAfterCancelledBrowse]);

    if (!path) return null;

    const providerName = presetProviderDisplayName(lang, currentProvider?.name || choice?.providerName || "");
    const pair = [providerName, model].filter(Boolean).join(" · ");
    const assignmentText = localizeText(lang, "Model assignment", "模型分配", "模型分配");
    // The review pair with no status mark; 模型分配 stands in for an empty one.
    const reviewPairText = pair || assignmentText;
    const reviewLabel = follows
        ? reviewPairText
        : `${localizeText(lang, "This task", "本任务", "本任務")}${pair ? ` · ${pair}` : ""}`;
    const codingVisible = settled && (!!codingOverride || !!choice?.codingFollows || !!choice?.codingProviderId || !!choice?.codingModel);
    const codingDiffers = !!codingModel && !taskModelPairEqual(codingProviderId, codingModel, providerId, model);
    // The advisor runs on the review slot. A coding pair that equals the
    // review pair means the advisor answers with the very model this turn
    // already uses, so it cannot add an independent view.
    // The backend compares the MATERIALIZED endpoint plus the model name, so
    // the menu compares the endpoint too: two DIFFERENT provider profiles can
    // point at the same endpoint, and only the endpoint tells the backend
    // they are one model. The provider id is the fallback for a profile that
    // carries no URL.
    // taskModelPairIdentical folds case for the same reason the backend does
    // and applies NO capability-band tolerance: two models of one family are
    // two models, not one model.
    // codingFollows (empty coding pin) no longer implies sameness: under the
    // coding-as-base direction an empty coding pin uses the 模型分配's coding
    // model, which can differ from an upgraded review.
    const codingSameAsReview = taskModelSamePair(codingProvider?.url, codingProviderId, codingModel, currentProvider?.url, providerId, model);
    const codingSuffix = codingChipSuffix(
        codingProviderId,
        presetProviderDisplayName(lang, codingProvider?.name || choice?.codingProviderName || ""),
        codingModel,
        providerId,
    );
    // The coding slot leads the chip text and its tooltip: it is the model
    // the task's own turns run on, and the row users configure first
    // (2026-12-20 request). Review reads second; the 本任务 mark still opens
    // the string when the task holds a pin.
    const taskMark = follows ? "" : localizeText(lang, "This task", "本任务", "本任務");
    const label = codingVisible && codingDiffers
        ? [taskMark, codingSuffix, reviewPairText].filter(Boolean).join(" · ")
        : reviewLabel;
    const coding = codingVisible ? {
        follows: codingFollows,
        sameAsReview: codingSameAsReview,
        providerId: codingProviderId,
        providerName: presetProviderDisplayName(lang, codingProvider?.name || choice?.codingProviderName || ""),
        model: codingModel,
        isHubService: !!codingProvider?.isHubService,
        modelOptions: codingModelOptions,
        modelsLoading: !!codingProviderId && codingLoadingId === codingProviderId,
        providers: codingSorted,
        onFollow: onCodingFollow,
        onSwitchProvider: onSwitchCodingProvider,
        onSwitchModel: onSwitchCodingModel,
    } : undefined;

    return {
        providers: sorted,
        currentModel: model,
        modelOptions,
        modelsLoading: !!providerId && loadingId === providerId,
        label,
        title: [
            label,
            localizeText(
                lang,
                "Starts from model assignment. A change here affects only this task.",
                "默认来自模型分配。在这里改只影响这个任务。",
                "預設來自模型分配。在這裡改只影響這個任務。",
            ),
        ].filter(Boolean).join("\n"),
        followsAssignment: follows,
        providerName,
        isHubService: !!currentProvider?.isHubService,
        settled,
        savePending,
        whenSaved,
        onSwitchProvider,
        onSwitchModel,
        onOpenModelMenu,
        onDismissModelMenu,
        onFollow,
        coding,
    };
}
