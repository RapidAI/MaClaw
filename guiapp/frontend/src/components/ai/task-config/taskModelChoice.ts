/**
 * Per-task provider and model. An empty pair follows 模型分配 live.
 * Picking that same pair again stays a follow, so a later assignment change
 * still reaches this task.
 */
import { capabilityBandName } from "../../../utils/capabilityModelLabel";
import { presetProviderDisplayName } from "../../remote/presetProviderLabel";
import type { TaskDraft, TaskType } from "./taskDraft";
import { taskCodingModelPinned, taskModelPinned, withTaskCodingModel } from "./taskDraft";

export interface TaskModelProvider {
    id: string;
    name: string;
    model?: string;
    models?: string[];
    isHubService?: boolean;
}

export interface TaskModelAssignment {
    providerId: string;
    providerName: string;
    model: string;
}

export interface TaskModelCatalog {
    providers: TaskModelProvider[];
    chat: TaskModelAssignment | null;
    /** Effective review pair for a coding task: 编码 unless 审查 is pinned. */
    coding: TaskModelAssignment | null;
    /** Effective 编码 pair: a pinned coding model, otherwise the chat agent.
        A task with a review pin runs that pin instead. */
    codingImplement?: TaskModelAssignment | null;
}

export function assignmentForTaskType(catalog: TaskModelCatalog | null | undefined, taskType: TaskType): TaskModelAssignment | null {
    if (!catalog) return null;
    return taskType === "coding" ? catalog.coding : catalog.chat;
}

/** Keep the current id visible. A capability band already in the list is not repeated. */
export function listedModelsWithCurrent(models: string[] | undefined, current: string | undefined): string[] {
    const out: string[] = [];
    const add = (raw: string) => {
        const model = String(raw || "").trim();
        if (!model || out.some((item) => taskModelPairEqual("_", item, "_", model))) return;
        out.push(model);
    };
    for (const item of models || []) add(item);
    const extra = String(current || "").trim();
    if (extra && !out.some((item) => taskModelPairEqual("_", item, "_", extra))) out.unshift(extra);
    return out;
}

export function taskModelPairEqual(
    providerId: string | undefined,
    model: string | undefined,
    otherProviderId: string | undefined,
    otherModel: string | undefined,
): boolean {
    if (String(providerId || "").trim() !== String(otherProviderId || "").trim()) return false;
    const left = String(model || "").trim();
    const right = String(otherModel || "").trim();
    if (!left || !right) return false;
    if (left === right) return true;
    const leftBand = capabilityBandName(left);
    const rightBand = capabilityBandName(right);
    return !!leftBand && leftBand === rightBand;
}

/**
 * taskModelPairIdentical is the EXACT pair check the advisor needs: the same
 * identity and the same model, compared case-insensitively.
 *
 * The backend compares the MATERIALIZED pair (endpoint + model) with
 * strings.EqualFold, so a pair that differs only in case is the same model
 * to the backend. The menu has to fold case as well, or it hides the
 * "the advisor cannot add a second view" warning exactly where the advisor
 * is a model talking to itself.
 *
 * The identity is whatever the caller compares on: the endpoint URL when
 * both profiles carry one (the backend's own key), otherwise the provider
 * profile id.
 *
 * Unlike taskModelPairEqual this applies NO capability-band tolerance: two
 * models of one band are two models, not one model.
 */
export function taskModelPairIdentical(
    identity: string | undefined,
    model: string | undefined,
    otherIdentity: string | undefined,
    otherModel: string | undefined,
): boolean {
    const leftIdentity = String(identity || "").trim().toLowerCase();
    const rightIdentity = String(otherIdentity || "").trim().toLowerCase();
    if (!leftIdentity || leftIdentity !== rightIdentity) return false;
    const left = String(model || "").trim().toLowerCase();
    const right = String(otherModel || "").trim().toLowerCase();
    if (!left || !right) return false;
    return left === right;
}

/**
 * taskModelSamePair answers whether the coding pair and the review pair are
 * the same model, the way the backend answers it.
 *
 * The backend compares the MATERIALIZED endpoint plus the model name. Two
 * DIFFERENT provider profiles can point at the same endpoint, and only the
 * endpoint tells the backend they are one model. So the endpoint is the
 * identity whenever both sides carry one; the provider profile id is the
 * fallback for a profile with no URL.
 */
export function taskModelSamePair(
    codingEndpoint: string | undefined,
    codingProviderId: string | undefined,
    codingModel: string | undefined,
    reviewEndpoint: string | undefined,
    reviewProviderId: string | undefined,
    reviewModel: string | undefined,
): boolean {
    const leftEndpoint = String(codingEndpoint || "").trim();
    const rightEndpoint = String(reviewEndpoint || "").trim();
    const byEndpoint = leftEndpoint !== "" && rightEndpoint !== "";
    const leftIdentity = byEndpoint ? leftEndpoint : String(codingProviderId || "").trim();
    const rightIdentity = byEndpoint ? rightEndpoint : String(reviewProviderId || "").trim();
    return taskModelPairIdentical(leftIdentity, codingModel, rightIdentity, reviewModel);
}

export function providerNameFor(providers: TaskModelProvider[] | undefined, providerId: string | undefined): string {
    const id = String(providerId || "").trim();
    if (!id) return "";
    const found = (providers || []).find((item) => item.id === id);
    return String(found?.name || "").trim();
}

/**
 * 「与审查相同」 is selected only while the coding pin is empty and clearing
 * it would still run the review pair. An explicit coding assignment that
 * differs from review stays the selected model row.
 */
export function codingMenuFollowsReview(
    draft: TaskDraft,
    catalog: TaskModelCatalog | null | undefined,
    review: TaskModelAssignment | null | undefined,
): boolean {
    if (taskCodingModelPinned(draft)) return false;
    const coding = effectiveCodingAssignment(draft, catalog);
    const reviewId = taskModelPinned(draft) ? draft.llmProviderId : review?.providerId;
    const reviewModel = taskModelPinned(draft) ? draft.llmModel : review?.model;
    return taskModelPairEqual(coding?.providerId, coding?.model, reviewId, reviewModel);
}

/**
 * 「与审查相同」 asks for the review pair. An empty coding pin is enough when
 * clearing it already lands on that pair. A different coding assignment needs
 * an explicit pin, or the click would leave the other model in place.
 */
export function withCodingSameAsReview(
    draft: TaskDraft,
    catalog: TaskModelCatalog | null | undefined,
    review: TaskModelAssignment | null | undefined,
): TaskDraft {
    const reviewId = String((taskModelPinned(draft) ? draft.llmProviderId : review?.providerId) || "").trim();
    const reviewModel = String((taskModelPinned(draft) ? draft.llmModel : review?.model) || "").trim();
    const cleared: TaskDraft = { ...draft, llmCodingProviderId: "", llmCodingModel: "" };
    const landed = effectiveCodingAssignment(cleared, catalog);
    if (!reviewId || !reviewModel || taskModelPairEqual(reviewId, reviewModel, landed?.providerId, landed?.model)) {
        return withTaskCodingModel(draft, "", "");
    }
    return withTaskCodingModel(draft, reviewId, reviewModel);
}

/**
 * The coding pair a new coding task would use if its coding pin were cleared.
 * A review pin on this draft wins over the assignment's coding model.
 */
export function effectiveCodingAssignment(
    draft: TaskDraft,
    catalog: TaskModelCatalog | null | undefined,
): TaskModelAssignment | null {
    if (taskModelPinned(draft)) {
        return {
            providerId: String(draft.llmProviderId || "").trim(),
            providerName: providerNameFor(catalog?.providers, draft.llmProviderId),
            model: String(draft.llmModel || "").trim(),
        };
    }
    const implement = catalog?.codingImplement;
    if (implement?.providerId && implement.model) return implement;
    return catalog?.coding ?? null;
}

function reviewChipText(
    draft: TaskDraft,
    providers: TaskModelProvider[] | undefined,
    assignment: TaskModelAssignment | null | undefined,
    lang?: string,
): string {
    if (taskModelPinned(draft)) {
        const name = presetProviderDisplayName(lang, providerNameFor(providers, draft.llmProviderId)) || String(draft.llmProviderId || "").trim();
        const model = String(draft.llmModel || "").trim();
        return [name, model].filter(Boolean).join(" · ");
    }
    const name = presetProviderDisplayName(lang, assignment?.providerName);
    const model = String(assignment?.model || "").trim();
    return [name, model].filter(Boolean).join(" · ");
}

/**
 * Coding half of one chip. The provider is named only when coding uses
 * a different service than review.
 */
export function codingChipSuffix(
    codingProviderId: string | undefined,
    codingProviderName: string | undefined,
    codingModel: string | undefined,
    reviewProviderId: string | undefined,
): string {
    const model = String(codingModel || "").trim();
    const id = String(codingProviderId || "").trim();
    const sameProvider = id === String(reviewProviderId || "").trim();
    const name = String(codingProviderName || "").trim();
    if (!model) return sameProvider ? "" : name;
    if (sameProvider) return model;
    const shown = name || id;
    return shown ? `${shown} · ${model}` : model;
}

/** Chip value while the new-task bar is expanded. Remote machines stay locked. */
export function newTaskModelChipValue(
    draft: TaskDraft,
    providers: TaskModelProvider[] | undefined,
    assignment: TaskModelAssignment | null | undefined,
    codingAssignment?: TaskModelAssignment | null,
    lang?: string,
): { text: string; pinned: boolean; remote: boolean } {
    if (draft.machine) return { text: "", pinned: false, remote: true };
    const base = reviewChipText(draft, providers, assignment, lang);
    if (draft.taskType === "coding") {
        const reviewId = taskModelPinned(draft) ? draft.llmProviderId : assignment?.providerId;
        const reviewModel = taskModelPinned(draft) ? draft.llmModel : assignment?.model;
        const codingPinned = taskCodingModelPinned(draft);
        const codingId = codingPinned ? draft.llmCodingProviderId : codingAssignment?.providerId;
        const codingModel = codingPinned ? draft.llmCodingModel : codingAssignment?.model;
        const codingName = codingPinned
            ? (presetProviderDisplayName(lang, providerNameFor(providers, codingId)) || String(codingId || "").trim())
            : (presetProviderDisplayName(lang, codingAssignment?.providerName) || providerNameFor(providers, codingId));
        const codingText = codingChipSuffix(codingId, codingName, codingModel, reviewId);
        const same = !codingText || taskModelPairEqual(codingId, codingModel, reviewId, reviewModel);
        const pinned = taskModelPinned(draft) || codingPinned;
        if (!same) return { text: [base, codingText].filter(Boolean).join(" · "), pinned, remote: false };
        if (pinned) return { text: base, pinned: true, remote: false };
    }
    if (taskModelPinned(draft)) {
        return { text: base, pinned: true, remote: false };
    }
    if (!base) return { text: "", pinned: false, remote: false };
    return { text: base, pinned: false, remote: false };
}

function textField(source: any, ...keys: string[]): string {
    if (!source || typeof source !== "object") return "";
    for (const key of keys) {
        const value = String(source[key] ?? "").trim();
        if (value) return value;
    }
    return "";
}

function assignmentFromSummary(source: any): TaskModelAssignment | null {
    const providerId = textField(source, "provider_id", "providerId", "ProviderID");
    const model = textField(source, "model", "Model");
    const providerName = textField(source, "provider_name", "providerName", "ProviderName");
    if (!providerId && !model && !providerName) return null;
    return { providerId, providerName, model };
}

function completeAssignment(source: any, providers: TaskModelProvider[]): TaskModelAssignment | null {
    const base = assignmentFromSummary(source);
    if (!base?.providerId || !base.model) return null;
    if (!base.providerName) base.providerName = providerNameFor(providers, base.providerId);
    return base;
}

export function taskModelCatalogFromPanel(state: any): TaskModelCatalog {
    const rows = Array.isArray(state?.providers) ? state.providers : Array.isArray(state?.Providers) ? state.Providers : [];
    const providers: TaskModelProvider[] = rows.map((provider: any) => ({
        id: textField(provider, "id", "ID"),
        name: textField(provider, "name", "Name"),
        model: textField(provider, "model", "Model") || undefined,
        models: Array.isArray(provider?.models ?? provider?.Models)
            ? (provider.models ?? provider.Models).map((item: any) => String(item || "").trim()).filter(Boolean)
            : [],
        isHubService: !!(provider?.is_hub_service ?? provider?.isHubService ?? provider?.IsHubService),
    })).filter((provider: TaskModelProvider) => !!provider.id && !!provider.name);
    const profiles = state?.profiles ?? state?.Profiles;
    const assistant = assignmentFromSummary(state?.assistant ?? state?.Assistant);
    // 编码 is the primary programming model: a pinned coding_implement wins,
    // an empty one follows the chat agent. 审查 follows 编码 unless the review
    // row is pinned separately (inherit_assistant absent/false).
    const codingImplement =
        completeAssignment(profiles?.coding_implement ?? profiles?.CodingImplement, providers)
        ?? completeAssignment(state?.coding ?? state?.Coding, providers)
        ?? assistant;
    const reviewRow = profiles?.coding ?? profiles?.Coding;
    const reviewPinned = !!reviewRow && (reviewRow.inherit_assistant ?? reviewRow.InheritAssistant) !== true;
    const coding = reviewPinned
        ? (completeAssignment(reviewRow, providers) ?? codingImplement)
        : codingImplement;
    return {
        providers,
        chat: assistant,
        coding,
        codingImplement,
    };
}
