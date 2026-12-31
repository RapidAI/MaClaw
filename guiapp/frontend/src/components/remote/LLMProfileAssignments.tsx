import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type KeyboardEvent, type ReactNode, type Ref } from "react";
import { FetchMaclawLLMProfileModels, GetMaclawLLMProfilePanelState, SaveMaclawLLMProfiles, TestMaclawLLMProfile } from "../../../wailsjs/go/main/App";
import { EventsOff, EventsOn } from "../../../wailsjs/runtime";
import { inputStyle, labelStyle, profileSelectorsGridStyle, redactProviderTestError } from "./LLMConfigPanelShared";
import { SuggestCombobox } from "../ui/SuggestCombobox";
import { capabilityBandName, hubOfficialModelAliases, officialModelAlias } from "../../utils/capabilityModelLabel";
import { panelText } from "../../i18n/mnPanel";
import { presetProviderDisplayName } from "./presetProviderLabel";
import { taskModelSamePair } from "../ai/task-config/taskModelChoice";
import { isQoderProvider } from "./providerLogos";
import type { AgentProviderSwitchTarget } from "./agentProviderSwitchOffer";
import { BubaoModelAssignment } from "./BubaoModelAssignment";
import { BubaoModelPairingCard } from "./BubaoModelPairingCard";

type Profile = { provider_id?: string; model?: string; inherit_assistant?: boolean };
type RoleAssignment = { provider_id?: string; model?: string; inherit_hub?: boolean };
type RoleKey = "foreground" | "background" | "computer_use" | "grounder";
type Provider = { id: string; name: string; model?: string; models?: string[]; connection_test_passed?: boolean; is_hub_service?: boolean; supports_vision?: boolean; vision_models?: string[]; vision_tested_models?: string[] };
type Summary = { provider_id?: string; provider_name?: string; model?: string; inherit_assistant?: boolean; health?: string };
type RoleSummary = { model?: string; inherit_hub?: boolean; provider_id?: string; provider_name?: string; configured?: boolean };
// One live-catalog read's outcome, shared by the automatic hydration and the
// manual refresh button. "superseded" means a newer read took the per-provider
// slot; its result owns the catalog now.
type CatalogFetchOutcome = { status: "applied" | "empty" | "error" | "superseded"; error?: string };

type ProbeResult = {
    profile: "assistant" | "coding" | "caption";
    health?: string;
    Health?: string;
    reason_code?: string;
    provider_id?: string;
    ProviderID?: string;
    model?: string;
    Model?: string;
    supports_vision?: boolean;
    SupportsVision?: boolean;
    vision_probe_status?: string;
    VisionProbeStatus?: string;
    vision_persist_failed?: boolean;
    VisionPersistFailed?: boolean;
};
type PanelState = {
    providers: Provider[];
    profiles: {
        version: number;
        assistant: Profile;
        coding: Profile;
        // Empty means the coding model follows the chat agent live (primary
        // 编码 pick). A saved pair is a pin. Review (coding) follows this row
        // unless it is pinned separately.
        coding_implement?: Profile;
        caption?: Profile;
        // 云端 Agent default model. Absent (never configured) means the cloud
        // default follows the assistant — the row must render the checkbox as
        // checked without materializing a row on save.
        cloud?: Profile | null;
        // Per-kind cloud rows after the 会话/编程 split. Absent means the row
        // follows its parent chain (chat → assistant; implement → chat;
        // review → implement) without materializing on save.
        cloud_chat?: Profile | null;
        cloud_coding_review?: Profile | null;
        cloud_coding_implement?: Profile | null;
        // Nil means MaClaw official auto. A custom pin is kept, and runtime
        // fallback to official auto does not write this row.
        bubao?: Profile | null;
        // Skydive (voice-control actor). Nil/inherit follows the chat agent
        // live; a saved non-inherit pair is a pin. The Go save collapses any
        // unassigned row back to nil — this row has no official pin.
        skydive?: Profile | null;
        // MBot default model prefill. Nil/inherit follows the local chat agent
        // live; a saved non-inherit pair overrides only the default prefill in
        // MBot settings without affecting a separate setting saved there.
        mbot?: Profile | null;
        foreground?: RoleAssignment;
        background?: RoleAssignment;
        computer_use?: RoleAssignment;
        // Optional grounding model for Computer Use: turns a target described
        // in words into a click point. Unset (inherit_hub) means not used.
        grounder?: RoleAssignment;
        horizon?: unknown;
    };
    hub_role_models?: { foreground?: string; background?: string; computer_use?: string };
    assistant: Summary;
    coding: Summary;
    caption?: Summary;
    skydive?: Summary;
    mbot?: Summary;
    // Resolved 云端 Agent defaults (follow shows the parent chain's live pick;
    // an unusable row degrades to the official display). Informational lines
    // for the 云端 Agent settings card; the assignment rows below edit the
    // underlying profiles directly.
    cloud?: Summary;
    cloud_chat?: Summary;
    cloud_coding?: Summary;
    cloud_coding_implement?: Summary;
    foreground?: RoleSummary;
    background?: RoleSummary;
    computer_use?: RoleSummary;
    grounder?: RoleSummary;
    revision: string;
};

export type LLMProfileAssignmentSection = "profiles" | "roles";

export type LLMProfileAssignmentsHandle = {
    readonly dirty: boolean;
    save: () => Promise<boolean>;
};

type AssignmentTabKey = "core" | "extensions" | "bubao" | "cloud";
type Props = {
    lang?: string;
    onSaved?: () => void;
    // "profiles" is Settings → LLM Config (assistant / coding / caption).
    // "roles" is the shared Bot settings 模型配置 section (foreground / background / computer use / grounder).
    section?: LLMProfileAssignmentSection;
    assignmentsRef?: Ref<LLMProfileAssignmentsHandle>;
    disabled?: boolean;
    // Provider management owns the connection-test workflow. This revision is
    // bumped by the parent after a successful Test & Save so this independent
    // assignment read model refreshes even if a Wails event was missed while
    // the provider dialog was open.
    providerListRevision?: number;
    // Set after the user agrees to point the agent at a provider that was just
    // tested and saved. Applied as an unsaved assistant draft; the model field
    // takes focus so the user can choose a model and save.
    agentProviderSwitch?: AgentProviderSwitchTarget | null;
    // Optional control rendered immediately after the assignment help text.
    // The parent uses this for "Import other agents" so the action stays
    // available while this panel is still loading or failed to load.
    descriptionAction?: ReactNode;
    // 云端 Agent row (default model for cloud instances). Gated by the Hub
    // tenant switch upstream (SettingsActiveContent → LLMConfigPanel); hidden
    // tenants must not see the row, and saving profiles must not touch a
    // cloud pick they cannot manage.
    showCloudAgent?: boolean;
    // MBot default-prefill row. Shown only when MBot is enabled.
    showMBot?: boolean;
};

// Draft edits persist themselves after this idle gap instead of waiting for a
// save button. Short enough to feel immediate, long enough to coalesce a
// burst of combobox keystrokes into one write.
export const ASSIGNMENT_AUTO_SAVE_DELAY_MS = 400;

function normalizeCodingImplement(profile?: Profile): Profile | undefined {
    const provider = String(profile?.provider_id || "").trim();
    const model = String(profile?.model || "").trim();
    if (!provider && !model) return undefined;
    return { provider_id: provider, model, inherit_assistant: false };
}

function codingImplementIsSet(profile?: Profile): boolean {
    return !!String(profile?.provider_id || "").trim() && !!String(profile?.model || "").trim();
}

const cloneProfiles = (profiles: PanelState["profiles"]): PanelState["profiles"] => ({
    ...profiles,
    version: profiles.version,
    assistant: { ...profiles.assistant },
    coding: { ...profiles.coding },
    coding_implement: normalizeCodingImplement(profiles.coding_implement),
    caption: { ...(profiles.caption || {}) },
    // cloud keeps its null-ness: an untouched row must not materialize as an
    // explicit non-inherit (MaClaw official) pin on the next save. The
    // per-kind rows follow the same rule.
    cloud: profiles.cloud ? { ...profiles.cloud } : undefined,
    cloud_chat: profiles.cloud_chat ? { ...profiles.cloud_chat } : undefined,
    cloud_coding_review: profiles.cloud_coding_review ? { ...profiles.cloud_coding_review } : undefined,
    cloud_coding_implement: profiles.cloud_coding_implement ? { ...profiles.cloud_coding_implement } : undefined,
    bubao: profiles.bubao ? { ...profiles.bubao } : undefined,
    skydive: profiles.skydive ? { ...profiles.skydive } : undefined,
    mbot: profiles.mbot ? { ...profiles.mbot } : undefined,
    foreground: { ...(profiles.foreground || {}) },
    background: { ...(profiles.background || {}) },
    computer_use: { ...(profiles.computer_use || {}) },
    grounder: { ...(profiles.grounder || {}) },
});

export function captionModelMissingVision(provider?: Provider, model?: string): boolean {
    if (!String(model || "").trim()) return false;
    return modelVisionStatus(provider, model) !== "supported";
}

export function modelVisionStatus(provider?: Provider, model?: string): "supported" | "unsupported" | "untested" {
    if (!provider) return "untested";
    const selected = String(model || "").trim();
    if (!selected) return "untested";
    const want = selected.toLowerCase();
    const visionModels = (provider.vision_models || []).map(value => String(value || "").trim()).filter(Boolean);
    if (visionModels.some(value => value.toLowerCase() === want)) return "supported";
    if (visionModels.length === 0 && provider.supports_vision === true) {
        const fallback = String(provider.model || "").trim();
        if (fallback && fallback.toLowerCase() === want) return "supported";
    }
    if (provider.is_hub_service) return "untested";
    const tested = (provider.vision_tested_models || []).map(value => String(value || "").trim()).filter(Boolean);
    if (tested.some(value => value.toLowerCase() === want)) return "unsupported";
    if (provider.connection_test_passed && String(provider.model || "").trim().toLowerCase() === want) {
        return "unsupported";
    }
    return "untested";
}

function probeHealth(result: ProbeResult): string {
    return result.health || result.Health || "";
}

// Optional parameter, matching probeVisionPersistFailed below: callers hold a
// possibly-absent probe, and the non-null `probe || {}` fallback they used to
// need here did not satisfy ProbeResult.
function probeVisionStatus(result?: ProbeResult): string | undefined {
    return result?.vision_probe_status || result?.VisionProbeStatus;
}

function probeVisionPersistFailed(result?: ProbeResult): boolean {
    return !!(result?.vision_persist_failed || result?.VisionPersistFailed);
}

function shownVisionStatus(stored: "supported" | "unsupported" | "untested", probe?: ProbeResult): string {
    if (stored === "supported" || stored === "unsupported") return stored;
    if (probeVisionPersistFailed(probe)) return "inconclusive";
    return probeVisionStatus(probe) || stored;
}

function providerLookupKey(id?: string): string {
    return String(id || "").trim().toLowerCase();
}

function applyVisionProbeToProvider(provider: Provider, model: string, status?: string): Provider {
    if (status !== "supported" && status !== "unsupported") return provider;
    const selected = String(model || "").trim();
    if (!selected) return provider;
    const want = selected.toLowerCase();
    const keep = (values: string[] | undefined) => (values || []).map(value => String(value || "").trim()).filter(Boolean);
    const replaceFold = (values: string[], value: string) => [...values.filter(item => item.toLowerCase() !== want), value];
    const tested = replaceFold(keep(provider.vision_tested_models), selected);
    const others = keep(provider.vision_models).filter(value => value.toLowerCase() !== want);
    const supported = status === "supported";
    const fallback = String(provider.model || "").trim();
    return {
        ...provider,
        vision_tested_models: tested,
        vision_models: supported ? [...others, selected] : others,
        supports_vision: fallback.toLowerCase() === want ? supported : provider.supports_vision,
    };
}

export function LLMProfileAssignments({ lang, onSaved, providerListRevision = 0, agentProviderSwitch = null, descriptionAction, section = "profiles", assignmentsRef, disabled = false, showCloudAgent = false, showMBot = false }: Props) {
    const t = useCallback((en: string, zhHans: string, zhHant = zhHans) =>
        panelText(lang ?? "", en, zhHans, zhHant), [lang]);
    const [state, setState] = useState<PanelState | null>(null);
    const [draft, setDraft] = useState<PanelState["profiles"] | null>(null);
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState("");
    // The quiet footer status: "已保存" feedback after the first successful
    // auto-save. Empty while the panel has not saved anything yet.
    const [hasSaved, setHasSaved] = useState(false);
    const [testingProfile, setTestingProfile] = useState<"assistant" | "coding" | "caption" | null>(null);
    const [probeResults, setProbeResults] = useState<Partial<Record<"assistant" | "coding" | "caption", ProbeResult>>>({});
    const [catalogByProvider, setCatalogByProvider] = useState<Record<string, string[]>>({});
    // Manual refresh feedback, keyed by provider id: busy while the live fetch
    // is in flight, then a one-line outcome under the model field. The
    // automatic catalog hydration stays quiet — only the button reports.
    const [catalogRefreshStatus, setCatalogRefreshStatus] = useState<Record<string, { busy?: boolean; error?: string; empty?: boolean }>>({});
    const [codingImplementOpen, setCodingImplementOpen] = useState(false);
    const [activeTab, setActiveTab] = useState<AssignmentTabKey>("core");
    const catalogFetchSeqRef = useRef<Record<string, number>>({});
    const catalogRefreshBusyRef = useRef<Record<string, boolean>>({});
    const dirtyRef = useRef(false);
    // Auto-save bookkeeping. `savingRef` guards re-entry between a click and
    // the render that flips `saving`; `autoSaveArmedRef` is cleared when a
    // save fails so the panel never retries in a tight loop behind the
    // user's back — the next draft edit re-arms it (updateDraft).
    const savingRef = useRef(false);
    const autoSaveTimerRef = useRef<number | null>(null);
    const autoSaveArmedRef = useRef(true);
    // Bumped synchronously by updateDraft (and by draft adoption on load), so
    // save() can detect edits that landed mid-request even when their render
    // has not committed yet — draftRef alone would still show the old draft.
    const draftVersionRef = useRef(0);
    // The debounced save must read the newest draft/snapshot, not the render
    // the timer was scheduled from.
    const draftRef = useRef(draft);
    draftRef.current = draft;
    const stateRef = useRef(state);
    stateRef.current = state;
    const appliedSwitchTokenRef = useRef(0);
    const switchFocusTimersRef = useRef<Array<number>>([]);
    // StrictMode clears the focus timer before it fires. A later directory
    // refresh must not use that same replay to pull the caret back.
    const switchFocusReplayRef = useRef(false);
    const switchFocusLandedTokenRef = useRef(0);
    // Set synchronously when a handoff changes the draft, before React renders
    // the dirty flag. An in-flight eligibility refresh must not put the old
    // assignment back over that draft.
    const preserveDraftForSwitchRef = useRef(false);
    const [assistantSwitchHint, setAssistantSwitchHint] = useState<{ providerID: string; name: string; model?: string } | null>(null);
    const loadGenerationRef = useRef(0);
    // Eligibility refresh shares loadGenerationRef so a late snapshot cannot
    // overwrite a newer read. It must not also cancel the spinner: the panel
    // read itself emits a provider refresh, and that used to leave
    // "正在加载模型分配…" up after the data had already arrived.
    const loadingGenerationRef = useRef(0);
    const eligibilityRefreshQueuedRef = useRef(false);
    const eligibilityRefreshRunningRef = useRef(false);
    const eligibilityRefreshRerunRef = useRef(false);
    const eligibilityRefreshCancelledRef = useRef(false);
    // A probe is asynchronous while its draft remains editable. Bump the
    // generation whenever a selection changes so a late response cannot label
    // a newer provider/model as connected (or unavailable).
    const probeGenerationRef = useRef<Record<"assistant" | "coding" | "caption", number>>({ assistant: 0, coding: 0, caption: 0 });
    const invalidateProbeResults = (...profiles: Array<"assistant" | "coding" | "caption">) => {
        for (const profile of profiles) probeGenerationRef.current[profile] += 1;
        setProbeResults(prev => {
            const next = { ...prev };
            for (const profile of profiles) delete next[profile];
            return next;
        });
    };

    const load = useCallback(async (opts?: { force?: boolean; preserveDraft?: boolean }) => {
        const force = opts?.force === true;
        // Post-save refresh while the user kept editing: adopt the new
        // revision/provider list but keep the dirty draft, so the trailing
        // auto-save sends it against a fresh revision instead of failing.
        const preserveDraft = opts?.preserveDraft === true;
        // A handoff sets the flag before the next render. Save and discard pass
        // force so they still replace the draft after clearing that flag.
        // `preserveDraft` deliberately does NOT skip the read: it only keeps
        // the dirty draft over the freshly loaded profiles below.
        if (!force && preserveDraftForSwitchRef.current) return;
        const generation = ++loadGenerationRef.current;
        const loadingGeneration = ++loadingGenerationRef.current;
        setLoading(true);
        setError("");
        try {
            const next = await GetMaclawLLMProfilePanelState() as unknown as PanelState;
            if (generation !== loadGenerationRef.current) return;
            // dirtyRef is still false while the handoff render is pending, and
            // it stays true after the preserve flag is cleared. An in-flight
            // reload must not put the saved assignment back over either one.
            if (!force && (preserveDraft || preserveDraftForSwitchRef.current || dirtyRef.current)) {
                setState(previous => previous ? { ...next, profiles: previous.profiles } : next);
                return;
            }
            setState(next);
            draftVersionRef.current += 1;
            setDraft(cloneProfiles(next.profiles));
            setCatalogByProvider({});
            invalidateProbeResults("assistant", "coding", "caption");
        } catch (err) {
            if (generation !== loadGenerationRef.current) return;
            setError(String(err));
        } finally {
            if (loadingGeneration === loadingGenerationRef.current) setLoading(false);
        }
    }, []);

    useEffect(() => { void load(); }, [load]);

    const refreshEligibleProviders = useCallback(async (): Promise<void> => {
        const generation = ++loadGenerationRef.current;
        try {
            const next = await GetMaclawLLMProfilePanelState() as unknown as PanelState;
            if (generation !== loadGenerationRef.current) return;

            if (dirtyRef.current || preserveDraftForSwitchRef.current) {
                // A successful Provider management test changes eligibility,
                // not the user's assignment. Replace only the directory and
                // revision so the new provider is selectable without losing a
                // draft that is already being edited, including the unsaved
                // switch onto a provider that was just saved.
                setState(previous => previous ? { ...next, profiles: previous.profiles } : next);
                return;
            }
            setState(next);
            draftVersionRef.current += 1;
            setDraft(cloneProfiles(next.profiles));
            setCatalogByProvider({});
            invalidateProbeResults("assistant", "coding", "caption");
        } catch {
            // The existing state remains usable. A later profile-change event
            // or an explicit refresh will retry the read.
        }
    }, []);

    const scheduleEligibleProviderRefresh = useCallback(() => {
        // Test & Save invokes both the direct parent callback and the backend
        // event. Coalesce same-turn signals, but remember a distinct update
        // that arrives while a read is already in flight; otherwise it could
        // be lost if the backend snapshot was taken before that later save.
        if (eligibilityRefreshRunningRef.current) {
            eligibilityRefreshRerunRef.current = true;
            return;
        }
        if (eligibilityRefreshQueuedRef.current) return;
        eligibilityRefreshQueuedRef.current = true;
        queueMicrotask(() => {
            eligibilityRefreshQueuedRef.current = false;
            if (eligibilityRefreshCancelledRef.current) {
                eligibilityRefreshCancelledRef.current = false;
                return;
            }
            eligibilityRefreshRunningRef.current = true;
            void refreshEligibleProviders().finally(() => {
                eligibilityRefreshRunningRef.current = false;
                if (eligibilityRefreshRerunRef.current) {
                    eligibilityRefreshRerunRef.current = false;
                    scheduleEligibleProviderRefresh();
                }
            });
        });
    }, [refreshEligibleProviders]);

    useEffect(() => {
        // The initial load above already covers revision zero. Subsequent
        // revisions are authoritative post-save signals from Provider
        // management, not merely optimistic UI edits.
        if (providerListRevision > 0) scheduleEligibleProviderRefresh();
    }, [providerListRevision, scheduleEligibleProviderRefresh]);

    const refreshProvidersPreservingDraft = useCallback(() => {
        scheduleEligibleProviderRefresh();
    }, [scheduleEligibleProviderRefresh]);

    const providers = state?.providers || [];
    const providerByID = useMemo(() => {
        const map = new Map<string, Provider>();
        for (const provider of providers) {
            const key = providerLookupKey(provider.id);
            if (key) map.set(key, provider);
        }
        return map;
    }, [providers]);
    const assistant = draft?.assistant;
    const coding = draft?.coding;
    const caption = draft?.caption;
    // The per-kind cloud rows. A never-configured row (absent) IS the follow
    // state: the backend resolves it as follow-parent at use time.
    const cloudChat = draft?.cloud_chat;
    const cloudReview = draft?.cloud_coding_review;
    const cloudImplement = draft?.cloud_coding_implement;
    const cloudChatFollows = cloudChat ? cloudChat.inherit_assistant === true : true;
    const cloudReviewFollows = cloudReview ? cloudReview.inherit_assistant === true : true;
    const cloudImplementFollows = cloudImplement ? cloudImplement.inherit_assistant === true : true;
    // Coding-first chain (v2): 编码 is the primary programming pick and
    // follows the chat agent when empty; 审查 follows 编码 unless the operator
    // pinned a separate review model.
    const codingFollows = coding?.inherit_assistant === true;
    const storedImplement = normalizeCodingImplement(draft?.coding_implement);
    const implementSet = codingImplementIsSet(storedImplement);
    const implementFollows = !implementSet && !codingImplementOpen;
    const codingProviderId = implementSet ? storedImplement?.provider_id : assistant?.provider_id;
    const codingModelText = implementSet ? storedImplement?.model : assistant?.model;
    const reviewProviderId = codingFollows ? codingProviderId : coding?.provider_id;
    const reviewModel = codingFollows ? codingModelText : coding?.model;
    // Effective pair per cloud kind, resolved through the unsaved draft chain
    // the same way the runtime does: chat falls to the assistant, implement
    // (编码) to chat, review (审查) to implement.
    const cloudPairText = (providerID?: string, model?: string): string => {
        const provider = providerByID.get(providerLookupKey(providerID));
        const name = provider?.name ? presetProviderDisplayName(lang, provider.name) : t("No provider", "未配置服务商");
        const modelLabel = (provider?.is_hub_service
            ? officialModelAlias(model || "")
            : String(model || "").trim()) || t("No model", "未配置模型");
        return `${name} · ${modelLabel}`;
    };
    const cloudChatEffectiveProviderId = cloudChatFollows ? assistant?.provider_id : cloudChat?.provider_id;
    const cloudChatEffectiveModel = cloudChatFollows ? assistant?.model : cloudChat?.model;
    const cloudChatEffectiveText = cloudPairText(cloudChatEffectiveProviderId, cloudChatEffectiveModel);
    const cloudImplementEffectiveProviderId = cloudImplementFollows ? cloudChatEffectiveProviderId : cloudImplement?.provider_id;
    const cloudImplementEffectiveModel = cloudImplementFollows ? cloudChatEffectiveModel : cloudImplement?.model;
    const cloudImplementEffectiveText = cloudPairText(cloudImplementEffectiveProviderId, cloudImplementEffectiveModel);
    const cloudReviewEffectiveProviderId = cloudReviewFollows ? cloudImplementEffectiveProviderId : cloudReview?.provider_id;
    const cloudReviewEffectiveModel = cloudReviewFollows ? cloudImplementEffectiveModel : cloudReview?.model;
    const cloudReviewEffectiveText = cloudPairText(cloudReviewEffectiveProviderId, cloudReviewEffectiveModel);
    // Skydive follows the assistant until a pair is pinned; the effective text
    // resolves the unsaved draft the same way the runtime does.
    const skydive = draft?.skydive;
    const skydiveFollows = skydive ? skydive.inherit_assistant === true : true;
    const skydiveEffectiveProviderId = skydiveFollows ? assistant?.provider_id : skydive?.provider_id;
    const skydiveEffectiveModel = skydiveFollows ? assistant?.model : skydive?.model;
    const skydiveEffectiveText = cloudPairText(skydiveEffectiveProviderId, skydiveEffectiveModel);
    // MBot follows the local assistant until a pair is pinned.
    const mbot = draft?.mbot;
    const mbotFollows = mbot ? mbot.inherit_assistant === true : true;
    const mbotEffectiveProviderId = mbotFollows ? assistant?.provider_id : mbot?.provider_id;
    const mbotEffectiveModel = mbotFollows ? assistant?.model : mbot?.model;
    const mbotEffectiveText = cloudPairText(mbotEffectiveProviderId, mbotEffectiveModel);
    // Cloud review vs coding same-model check (§11.3 order 1). Like the local
    // advisor hint it compares the materialized identity and folds case, with
    // no capability-band tolerance; cloud profiles carry no endpoint URL here,
    // so the provider id is the identity fallback taskModelSamePair uses.
    const cloudCodingSameModel = taskModelSamePair(
        "", cloudImplementEffectiveProviderId, cloudImplementEffectiveModel,
        "", cloudReviewEffectiveProviderId, cloudReviewEffectiveModel,
    );
    // Pending compares the draft's effective pair with the saved snapshot's,
    // so a follow row shows 保存后生效 only when the chain's resolution would
    // actually change after save.
    const saved = state?.profiles;
    const savedCloudFollows = (row?: Profile | null) => row ? row.inherit_assistant === true : true;
    const savedCloudChatProviderId = savedCloudFollows(saved?.cloud_chat) ? saved?.assistant?.provider_id : saved?.cloud_chat?.provider_id;
    const savedCloudChatModel = savedCloudFollows(saved?.cloud_chat) ? saved?.assistant?.model : saved?.cloud_chat?.model;
    const savedCloudImplementProviderId = savedCloudFollows(saved?.cloud_coding_implement)
        ? savedCloudChatProviderId
        : saved?.cloud_coding_implement?.provider_id;
    const savedCloudImplementModel = savedCloudFollows(saved?.cloud_coding_implement)
        ? savedCloudChatModel
        : saved?.cloud_coding_implement?.model;
    const savedCloudReviewProviderId = savedCloudFollows(saved?.cloud_coding_review)
        ? savedCloudImplementProviderId
        : saved?.cloud_coding_review?.provider_id;
    const savedCloudReviewModel = savedCloudFollows(saved?.cloud_coding_review)
        ? savedCloudImplementModel
        : saved?.cloud_coding_review?.model;
    const savedChatEffectiveText = cloudPairText(savedCloudChatProviderId, savedCloudChatModel);
    const savedImplementEffectiveText = cloudPairText(savedCloudImplementProviderId, savedCloudImplementModel);
    const savedReviewEffectiveText = cloudPairText(savedCloudReviewProviderId, savedCloudReviewModel);
    const cloudChatPreviewPending = cloudChatEffectiveText !== savedChatEffectiveText;
    const cloudReviewPreviewPending = cloudReviewEffectiveText !== savedReviewEffectiveText;
    const cloudImplementPreviewPending = cloudImplementEffectiveText !== savedImplementEffectiveText;
    // Skydive pending uses the same saved-vs-draft comparison; a nil saved row
    // (the Go-normalized follow form) follows the saved assistant pair.
    const savedSkydiveFollows = savedCloudFollows(saved?.skydive);
    const savedSkydiveProviderId = savedSkydiveFollows ? saved?.assistant?.provider_id : saved?.skydive?.provider_id;
    const savedSkydiveModel = savedSkydiveFollows ? saved?.assistant?.model : saved?.skydive?.model;
    const savedSkydiveEffectiveText = cloudPairText(savedSkydiveProviderId, savedSkydiveModel);
    const skydivePreviewPending = skydiveEffectiveText !== savedSkydiveEffectiveText;
    const savedMBotFollows = savedCloudFollows(saved?.mbot);
    const savedMBotProviderId = savedMBotFollows ? saved?.assistant?.provider_id : saved?.mbot?.provider_id;
    const savedMBotModel = savedMBotFollows ? saved?.assistant?.model : saved?.mbot?.model;
    const savedMBotEffectiveText = cloudPairText(savedMBotProviderId, savedMBotModel);
    const mbotPreviewPending = mbotEffectiveText !== savedMBotEffectiveText;
    // While editing, a follow row must reflect the unsaved parent draft, not
    // the last persisted snapshot: 编码 follows the assistant draft and 审查
    // follows the coding draft, so a parent edit shows up in the child row
    // before Save.
    const codingShownProvider = providerByID.get(providerLookupKey(codingProviderId));
    const codingShownProviderName = codingShownProvider?.name
        ? presetProviderDisplayName(lang, codingShownProvider.name)
        : t("No provider", "未配置服务商");
    const codingShownModelLabel = (codingShownProvider?.is_hub_service
        ? officialModelAlias(codingModelText || "")
        : String(codingModelText || "").trim()) || t("No model", "未配置模型");
    const reviewShownProvider = providerByID.get(providerLookupKey(reviewProviderId));
    const reviewShownProviderName = reviewShownProvider?.name
        ? presetProviderDisplayName(lang, reviewShownProvider.name)
        : t("No provider", "未配置服务商");
    const reviewShownModelLabel = (reviewShownProvider?.is_hub_service
        ? officialModelAlias(reviewModel || "")
        : String(reviewModel || "").trim()) || t("No model", "未配置模型");
    const savedLocalImplementProviderId = codingImplementIsSet(saved?.coding_implement) ? saved?.coding_implement?.provider_id : saved?.assistant?.provider_id;
    const savedLocalImplementModel = codingImplementIsSet(saved?.coding_implement) ? saved?.coding_implement?.model : saved?.assistant?.model;
    const savedLocalReviewProviderId = saved?.coding?.inherit_assistant === true ? savedLocalImplementProviderId : saved?.coding?.provider_id;
    const savedLocalReviewModel = saved?.coding?.inherit_assistant === true ? savedLocalImplementModel : saved?.coding?.model;
    const followingPreviewPending = codingFollows && !!state && (
        String(savedLocalReviewProviderId || "") !== String(reviewProviderId || "") ||
        String(savedLocalReviewModel || "") !== String(reviewModel || "")
    );
    const implementPreviewPending = implementFollows && !!state && (
        String(savedLocalImplementProviderId || "") !== String(codingProviderId || "") ||
        String(savedLocalImplementModel || "") !== String(codingModelText || "")
    );
    // The handoff hint describes the assistant draft only. Other unsaved rows
    // must not keep it on screen after the assistant matches the saved assignment.
    const assistantSelectionPending = !!state && !!assistant && (
        String(state.profiles.assistant?.provider_id || "") !== String(assistant.provider_id || "")
        || String(state.profiles.assistant?.model || "") !== String(assistant.model || "")
    );
    const dirty = !!state && !!draft && JSON.stringify(cloneProfiles(state.profiles)) !== JSON.stringify(draft);
    dirtyRef.current = dirty;
    useEffect(() => {
        setCodingImplementOpen(false);
    }, [state?.revision]);
    const controlsLocked = disabled || saving;

    // Every draft mutation funnels through here so a change after a failed
    // save re-arms auto-save instead of stranding the edit behind the error.
    const updateDraft = useCallback((update: (prev: PanelState["profiles"] | null) => PanelState["profiles"] | null) => {
        autoSaveArmedRef.current = true;
        draftVersionRef.current += 1;
        setDraft(update);
    }, []);

    useEffect(() => {
        const onProfilesChanged = (payload?: { changed?: string }) => {
            if (payload?.changed === "providers" || payload?.changed === "hub-provider") {
                refreshProvidersPreservingDraft();
                return;
            }
            // A real assignment change supersedes a queued provider-only
            // refresh from the same event turn. Without this cancellation the
            // delayed directory read could invalidate the newer assignment
            // read before it applies.
            eligibilityRefreshCancelledRef.current = true;
            // Do not overwrite an unsaved assignment draft from the bottom
            // picker or another settings window. Instead make the conflict
            // explicit and let the user refresh intentionally.
            if (dirtyRef.current) {
                // A pending auto-save would fire against the stale revision and
                // fail behind the user's back; stop it and let the retry or
                // refresh button in the error strip drive the next attempt.
                if (autoSaveTimerRef.current !== null) {
                    window.clearTimeout(autoSaveTimerRef.current);
                    autoSaveTimerRef.current = null;
                }
                autoSaveArmedRef.current = false;
                setError(t("Model assignments changed elsewhere. Refresh before saving.", "模型分配已在其他位置更新，请刷新后再保存。"));
                return;
            }
            // The handoff has not rendered yet, so dirtyRef is still false.
            // Skip the reload instead of reporting a conflict for our own draft.
            if (preserveDraftForSwitchRef.current) return;
            void load();
        };
        const cleanup = EventsOn("llm-profiles-changed", onProfilesChanged);
        return () => { if (typeof cleanup === "function") cleanup(); else EventsOff("llm-profiles-changed"); };
    }, [load, refreshProvidersPreservingDraft, t]);

    useEffect(() => () => {
        loadGenerationRef.current += 1;
        switchFocusTimersRef.current.forEach(timer => window.clearTimeout(timer));
        switchFocusTimersRef.current = [];
        catalogFetchSeqRef.current = {};
        catalogRefreshBusyRef.current = {};
        eligibilityRefreshQueuedRef.current = false;
        eligibilityRefreshRunningRef.current = false;
        eligibilityRefreshRerunRef.current = false;
        eligibilityRefreshCancelledRef.current = true;
    }, []);

    useEffect(() => {
        const onBeforeUnload = (event: BeforeUnloadEvent) => {
            if (!dirtyRef.current) return;
            event.preventDefault();
            event.returnValue = "";
        };
        window.addEventListener("beforeunload", onBeforeUnload);
        return () => window.removeEventListener("beforeunload", onBeforeUnload);
    }, []);

    // The shared live-catalog read for one provider: the automatic row
    // hydration and the manual refresh button both land here, so the
    // per-provider sequence guard keeps the newest read authoritative.
    // "superseded" means a newer read took the slot and owns the catalog now.
    const fetchProviderCatalogLive = useCallback(async (providerID: string): Promise<CatalogFetchOutcome> => {
        const id = String(providerID || "").trim();
        if (!id) return { status: "empty" };
        const generation = (catalogFetchSeqRef.current[id] || 0) + 1;
        catalogFetchSeqRef.current[id] = generation;
        try {
            const items = await FetchMaclawLLMProfileModels(id) as Array<{ id?: string; ID?: string; name?: string; Name?: string }>;
            if (catalogFetchSeqRef.current[id] !== generation) return { status: "superseded" };
            const ids = (Array.isArray(items) ? items : [])
                .map(item => String(item?.id ?? item?.ID ?? "").trim())
                .filter(Boolean);
            if (ids.length > 0) setCatalogByProvider(prev => ({ ...prev, [id]: ids }));
            return { status: ids.length > 0 ? "applied" : "empty" };
        } catch (err) {
            // The persisted provider.models catalog remains the assignment list.
            // The message can carry server-body text, so redact secret-shaped
            // fragments before it reaches any UI surface.
            return { status: catalogFetchSeqRef.current[id] === generation ? "error" : "superseded", error: redactProviderTestError(String(err)) };
        }
    }, []);

    const refreshProviderCatalog = useCallback(async (providerID: string) => {
        // Quiet path: a failed hydration keeps the persisted provider.models
        // catalog as the assignment list and says nothing.
        await fetchProviderCatalogLive(providerID);
    }, [fetchProviderCatalogLive]);

    // Manual refresh: same read, with operator-visible feedback. The outcome
    // is keyed by provider, so every row bound to that provider shows it
    // until the next refresh supersedes it.
    const refreshProviderCatalogNow = useCallback(async (providerID: string) => {
        const id = String(providerID || "").trim();
        if (!id || catalogRefreshBusyRef.current[id]) return;
        catalogRefreshBusyRef.current[id] = true;
        setCatalogRefreshStatus(prev => ({ ...prev, [id]: { busy: true } }));
        try {
            const result = await fetchProviderCatalogLive(id);
            setCatalogRefreshStatus(prev => {
                const next = { ...prev };
                if (result.status === "empty") next[id] = { empty: true };
                else if (result.status === "error") next[id] = { error: result.error || "" };
                else delete next[id];
                return next;
            });
        } finally {
            delete catalogRefreshBusyRef.current[id];
        }
    }, [fetchProviderCatalogLive]);

    useEffect(() => {
        const ids = [
            assistant?.provider_id,
            codingFollows ? "" : coding?.provider_id,
            implementFollows ? "" : storedImplement?.provider_id,
            caption?.provider_id,
            skydiveFollows ? "" : skydive?.provider_id,
            showMBot && !mbotFollows ? mbot?.provider_id : "",
            cloudChatFollows ? "" : cloudChat?.provider_id,
            cloudReviewFollows ? "" : cloudReview?.provider_id,
            cloudImplementFollows ? "" : cloudImplement?.provider_id,
            draft?.foreground?.provider_id,
            draft?.background?.provider_id,
            draft?.computer_use?.provider_id,
            draft?.grounder?.provider_id,
        ].map(value => String(value || "").trim()).filter(Boolean);
        for (const id of Array.from(new Set(ids))) {
            void refreshProviderCatalog(id);
        }
    }, [assistant?.provider_id, caption?.provider_id, coding?.provider_id, codingFollows, implementFollows, storedImplement?.provider_id, skydiveFollows, skydive?.provider_id, showMBot, mbotFollows, mbot?.provider_id, cloudChatFollows, cloudChat?.provider_id, cloudReviewFollows, cloudReview?.provider_id, cloudImplementFollows, cloudImplement?.provider_id, draft?.foreground?.provider_id, draft?.background?.provider_id, draft?.computer_use?.provider_id, draft?.grounder?.provider_id, refreshProviderCatalog]);

    const providerModels = (providerID?: string) => {
        const id = String(providerID || "").trim();
        const provider = providerByID.get(providerLookupKey(id));
        if (!provider) return [];
        // MaClaw Official's model names are the four billing aliases. The live
        // /models catalog is an upstream id list and must not replace them.
        if (provider.is_hub_service) return hubOfficialModelAliases();
        const live = catalogByProvider[id] || [];
        if (isQoderProvider(provider.name) && live.length > 0) {
            return Array.from(new Set(live.map(value => String(value || "").trim()).filter(Boolean)));
        }
        const options = [
            ...(catalogByProvider[id] || []),
            provider.model,
            ...(provider.models || []),
        ].map(value => String(value || "").trim()).filter(Boolean);
        return Array.from(new Set(options));
    };
    const modelFieldValue = (providerID: string | undefined, model: string | undefined) => {
        const raw = String(model || "");
        const provider = providerByID.get(providerLookupKey(providerID));
        return provider?.is_hub_service ? officialModelAlias(raw) : raw;
    };
    type AssignmentRowKey = "assistant" | "coding" | "caption" | "skydive" | "mbot" | "cloud_chat" | "cloud_coding_review" | "cloud_coding_implement";
    const cloudRowKeys: AssignmentRowKey[] = ["cloud_chat", "cloud_coding_review", "cloud_coding_implement"];
    const setProvider = (profile: AssignmentRowKey, providerID: string, modelOverride?: string) => {
        const models = providerModels(providerID);
        const provider = providerByID.get(providerLookupKey(providerID));
        const preferredRaw = String(provider?.model || "").trim();
        const preferred = provider?.is_hub_service
            ? (capabilityBandName(preferredRaw) || hubOfficialModelAliases()[0])
            : preferredRaw;
        const preferredMatch = preferred
            ? models.find(model => model.toLowerCase() === preferred.toLowerCase())
            : "";
        const override = String(modelOverride || "").trim();
        // The live catalog is prepended and starts with aliases such as
        // default-model. Keep the provider's saved model instead of that alias.
        // A handoff passes the model that just passed Test & Save so a stale
        // directory record cannot replace it.
        const nextModel = providerID ? (override || preferredMatch || models[0] || "") : "";
        updateDraft(prev => prev ? ({
            ...prev,
            [profile]: { ...prev[profile], provider_id: providerID, model: nextModel },
        }) : prev);
        if (profile !== "skydive" && profile !== "mbot" && !cloudRowKeys.includes(profile)) {
            invalidateProbeResults(profile as "assistant" | "coding" | "caption", ...(profile === "assistant" && codingFollows ? ["coding" as const] : []));
        }
    };
    const setProviderRef = useRef(setProvider);
    setProviderRef.current = setProvider;
    useEffect(() => {
        const request = agentProviderSwitch;
        if (!request || !state) return;
        const provider = (state.providers || []).find(item => providerLookupKey(item.name) === providerLookupKey(request.providerName));
        if (!provider?.id) return;
        const testedModel = String(request.model || "").trim();
        const applying = appliedSwitchTokenRef.current !== request.token;
        if (!applying && !switchFocusReplayRef.current) return;
        if (applying) {
            appliedSwitchTokenRef.current = request.token;
            preserveDraftForSwitchRef.current = true;
            setProviderRef.current("assistant", provider.id, testedModel);
            setAssistantSwitchHint({ providerID: provider.id, name: provider.name, model: testedModel });
        }
        setActiveTab("core");
        switchFocusReplayRef.current = false;
        const localTimers: Array<number> = [];
        const remember = (timer: number) => {
            localTimers.push(timer);
            switchFocusTimersRef.current.push(timer);
        };
        remember(window.setTimeout(() => {
            const focusModel = () => {
                const input = document.querySelector<HTMLInputElement>('[data-field="assistant-model"]');
                // The column also holds the hint and its save button. Centering
                // that block puts the model field toward the edge. Center the
                // field. If it is not mounted yet, bring the column to the top
                // and let the retry center the field.
                if (input) input.scrollIntoView?.({ block: "center" });
                else document.getElementById("llm-assistant-provider-switch")?.scrollIntoView?.({ block: "start" });
                input?.focus();
                input?.select();
                const landed = !!input && document.activeElement === input;
                if (landed) switchFocusLandedTokenRef.current = request.token;
                return landed;
            };
            if (!focusModel()) remember(window.setTimeout(focusModel, 50));
        }, 0));
        return () => {
            localTimers.forEach(timer => window.clearTimeout(timer));
            switchFocusTimersRef.current = switchFocusTimersRef.current.filter(timer => !localTimers.includes(timer));
            // The timer has not landed yet. StrictMode's cleanup is that case.
            // A refresh that arrives after the caret is in the field is not.
            switchFocusReplayRef.current = switchFocusLandedTokenRef.current !== request.token;
        };
    }, [agentProviderSwitch, state]);
    useEffect(() => {
        // dirtyRef is updated during render. Once the hint has rendered, that
        // flag is enough to protect a real draft, and leaving this set would
        // freeze later directory refreshes after the user reverts the form.
        if (!assistantSwitchHint) return;
        preserveDraftForSwitchRef.current = false;
    }, [assistantSwitchHint]);
    const setModel = (profile: AssignmentRowKey, model: string) => {
        updateDraft(prev => prev ? ({ ...prev, [profile]: { ...prev[profile], model } }) : prev);
        if (profile !== "skydive" && profile !== "mbot" && !cloudRowKeys.includes(profile)) {
            invalidateProbeResults(profile as "assistant" | "coding" | "caption", ...(profile === "assistant" && codingFollows ? ["coding" as const] : []));
        }
    };
    const setSkydiveFollows = (inherit: boolean) => {
        updateDraft(prev => {
            if (!prev) return prev;
            if (inherit) {
                // Skydive has no official pin: the follow form is an inherit
                // row (the Go save collapses it to nil, the canonical form).
                return { ...prev, skydive: { inherit_assistant: true } };
            }
            // Unchecking starts from the pair that was in effect — the
            // assistant, since the row was following it.
            return { ...prev, skydive: { provider_id: prev.assistant?.provider_id, model: prev.assistant?.model, inherit_assistant: false } };
        });
    };
    const setMBotFollows = (inherit: boolean) => {
        updateDraft(prev => {
            if (!prev) return prev;
            if (inherit) {
                return { ...prev, mbot: { inherit_assistant: true } };
            }
            return { ...prev, mbot: { provider_id: prev.assistant?.provider_id, model: prev.assistant?.model, inherit_assistant: false } };
        });
    };
    const setCodingFollows = (inherit: boolean) => {
        updateDraft(prev => {
            if (!prev) return prev;
            const current = { ...prev.coding, inherit_assistant: inherit };
            if (!inherit && (!current.provider_id || !current.model)) {
                // 审查 follows 编码 by default; unchecking starts from the
                // coding pair that was already in effect.
                const impl = codingImplementIsSet(prev.coding_implement) ? prev.coding_implement : prev.assistant;
                current.provider_id = impl?.provider_id;
                current.model = impl?.model;
            }
            return { ...prev, coding: current };
        });
        invalidateProbeResults("coding");
    };
    const writeCodingImplement = (providerID: string, model: string) => {
        const provider = String(providerID || "").trim();
        const nextModel = String(model || "").trim();
        const assistantModelText = String(assistant?.model || "").trim();
        const assistantBand = capabilityBandName(assistantModelText);
        const nextBand = capabilityBandName(nextModel);
        const sameModel = nextModel === assistantModelText || (!!assistantBand && assistantBand === nextBand);
        const sameAsAssistant = !!provider && !!nextModel
            && provider === String(assistant?.provider_id || "").trim()
            && sameModel;
        setCodingImplementOpen(!sameAsAssistant && !!provider);
        updateDraft(prev => {
            if (!prev) return prev;
            if (!provider || sameAsAssistant) {
                const next = { ...prev };
                delete next.coding_implement;
                return next;
            }
            return { ...prev, coding_implement: { provider_id: provider, model: nextModel, inherit_assistant: false } };
        });
    };
    const setCodingImplementProvider = (providerID: string) => {
        const models = providerModels(providerID);
        const provider = providerByID.get(providerLookupKey(providerID));
        const preferredRaw = String(provider?.model || "").trim();
        const preferred = provider?.is_hub_service
            ? (capabilityBandName(preferredRaw) || hubOfficialModelAliases()[0])
            : preferredRaw;
        const preferredMatch = preferred
            ? models.find(model => model.toLowerCase() === preferred.toLowerCase())
            : "";
        writeCodingImplement(providerID, providerID ? (preferredMatch || models[0] || "") : "");
    };
    const setCodingImplementFollows = (follow: boolean) => {
        setCodingImplementOpen(!follow);
        if (follow) {
            updateDraft(prev => {
                if (!prev) return prev;
                const next = { ...prev };
                delete next.coding_implement;
                return next;
            });
        }
    };
    // setCloudRowFollows flips one per-kind cloud row. Unchecking seeds the
    // draft from the row's parent pair (chat ← assistant draft; review ←
    // chat's effective pair; implement ← review's), so the revealed selectors
    // start from a working pick; checking keeps any stored pick hidden rather
    // than erased. A hub-service seed cannot serve a cloud endpoint — the
    // cloud provider select filters those rows out — so it is skipped and the
    // official pin stands.
    const setCloudRowFollows = (key: "cloud_chat" | "cloud_coding_review" | "cloud_coding_implement", inherit: boolean, seed?: { providerId?: string; model?: string }) => {
        updateDraft(prev => {
            if (!prev) return prev;
            const current = { ...(prev[key] || {}), inherit_assistant: inherit };
            if (!inherit && (!current.provider_id || !current.model)) {
                const seedProvider = providerByID.get(providerLookupKey(seed?.providerId));
                if (!seedProvider?.is_hub_service) {
                    current.provider_id = seedProvider ? seed?.providerId : "";
                    current.model = seedProvider ? (seed?.model || "") : "";
                }
            }
            return { ...prev, [key]: current };
        });
    };
    // One-click "switch to a different model" for the cloud same-model hint:
    // prefer another listed model of the coding provider, then any other
    // non-Hub provider with a listed model, and fall back to revealing the
    // review selectors so the operator can type a model.
    const switchCloudReviewToDifferentModel = () => {
        const implProviderId = String(cloudImplementEffectiveProviderId || "").trim();
        const implModel = String(cloudImplementEffectiveModel || "").trim();
        const implProvider = providerByID.get(providerLookupKey(implProviderId));
        const differsFromImplement = (providerId: string, model: string) =>
            !taskModelSamePair("", implProviderId, implModel, "", providerId, model);
        let nextProviderId = "";
        let nextModel = "";
        if (implProvider && !implProvider.is_hub_service) {
            nextModel = providerModels(implProviderId).find(model => differsFromImplement(implProviderId, model)) || "";
            if (nextModel) nextProviderId = implProviderId;
        }
        if (!nextModel) {
            for (const provider of providers) {
                if (provider.is_hub_service) continue;
                const candidate = providerModels(provider.id).find(model => differsFromImplement(provider.id, model));
                if (candidate) {
                    nextProviderId = provider.id;
                    nextModel = candidate;
                    break;
                }
            }
        }
        updateDraft(prev => {
            if (!prev) return prev;
            if (nextProviderId && nextModel) {
                return { ...prev, cloud_coding_review: { provider_id: nextProviderId, model: nextModel, inherit_assistant: false } };
            }
            return { ...prev, cloud_coding_review: { ...(prev.cloud_coding_review || {}), inherit_assistant: false } };
        });
    };
    const save = async (): Promise<boolean> => {
        const snapshot = stateRef.current;
        const draftSnapshot = draftRef.current;
        if (!snapshot || !draftSnapshot || savingRef.current || disabled) return false;
        savingRef.current = true;
        setSaving(true);
        setError("");
        const draftVersionAtStart = draftVersionRef.current;
        try {
            await SaveMaclawLLMProfiles(draftSnapshot as any, snapshot.revision);
            preserveDraftForSwitchRef.current = false;
            setAssistantSwitchHint(null);
            setHasSaved(true);
            // The user may have edited while the request was in flight.
            // Adopting the full snapshot then would put the just-saved
            // assignment back over those edits; refresh the revision only and
            // let the auto-save loop persist the newer draft. The version
            // counter bumps synchronously in updateDraft, so an edit that
            // landed between the request and this check counts even if its
            // render has not committed yet.
            const draftMoved = draftVersionRef.current !== draftVersionAtStart;
            await load(draftMoved ? { preserveDraft: true } : { force: true });
            onSaved?.();
            return true;
        } catch (err) {
            // A failed save disarms auto-save: no silent retry loop while the
            // backend is unreachable. The error strip offers 重试保存, and the
            // next draft edit re-arms.
            autoSaveArmedRef.current = false;
            setError(String(err));
            return false;
        } finally {
            savingRef.current = false;
            setSaving(false);
        }
    };
    const saveRef = useRef(save);
    saveRef.current = save;
    useImperativeHandle(assignmentsRef, () => ({
        get dirty() { return dirtyRef.current; },
        save: () => saveRef.current(),
    }));
    const refreshDraft = () => {
        if (saving) return;
        preserveDraftForSwitchRef.current = false;
        setAssistantSwitchHint(null);
        void load({ force: true });
    };
    // Auto-save: a dirty draft schedules its own save once the edits settle.
    // The timer resets on every draft change (draft is a dep), so a burst of
    // combobox keystrokes writes once; while a save is in flight the lock
    // suppresses scheduling, and the post-save state change re-schedules a
    // trailing run if the draft is still dirty.
    useEffect(() => {
        if (!dirty || controlsLocked) return;
        if (!autoSaveArmedRef.current) return;
        const timer = window.setTimeout(() => {
            autoSaveTimerRef.current = null;
            if (dirtyRef.current) void saveRef.current();
        }, ASSIGNMENT_AUTO_SAVE_DELAY_MS);
        autoSaveTimerRef.current = timer;
        return () => {
            if (autoSaveTimerRef.current === timer) {
                window.clearTimeout(timer);
                autoSaveTimerRef.current = null;
            }
        };
    }, [dirty, draft, controlsLocked]);
    const probeLabel = (result?: ProbeResult) => {
        if (!result) return "";
        const health = probeHealth(result);
        if (health === "configured") return t("Connected", "已连接");
        if (health === "unavailable") return t("Unavailable", "不可用");
        if (health === "invalid") return t("Invalid configuration", "配置无效");
        return t("Unverified — try again", "未验证，请重试");
    };
    const testProfile = async (profile: "assistant" | "coding" | "caption") => {
        if (!draft || testingProfile) return;
        const value = profile === "assistant" ? draft.assistant : profile === "caption" ? (draft.caption || {}) : draft.coding;
        // Following coding is a display alias: test assistant once instead of
        // silently probing a stale independent recovery draft.
        const effectiveProfile = profile === "coding" && codingFollows ? "assistant" : profile;
        const effectiveValue = effectiveProfile === "assistant" ? draft.assistant : value;
        const generation = probeGenerationRef.current[profile];
        setTestingProfile(profile);
        setError("");
        try {
            const result = await TestMaclawLLMProfile(effectiveProfile, effectiveValue.provider_id || "", effectiveValue.model || "") as unknown as ProbeResult;
            if (probeGenerationRef.current[profile] === generation) {
                const health = probeHealth(result);
                const visionStatus = probeVisionStatus(result);
                const persistFailed = probeVisionPersistFailed(result);
                setProbeResults(prev => ({ ...prev, [profile]: { ...result, profile, health, vision_probe_status: visionStatus, vision_persist_failed: persistFailed } }));
                const providerID = String(result.provider_id || result.ProviderID || effectiveValue.provider_id || "").trim();
                const model = String(result.model || result.Model || effectiveValue.model || "").trim();
                if (persistFailed) {
                    setError(t("The image-support result could not be saved. Test it again.", "图片能力检测结果未能保存。请再测一次。"));
                } else if (health === "configured" && providerID && model) {
                    const providerKey = providerLookupKey(providerID);
                    const previousModel = String(effectiveValue.model || "").trim();
                    setState(prev => prev ? {
                        ...prev,
                        providers: prev.providers.map(provider => providerLookupKey(provider.id) === providerKey
                            ? applyVisionProbeToProvider(provider, model, visionStatus)
                            : provider),
                    } : prev);
                    if (previousModel && previousModel.toLowerCase() !== model.toLowerCase()) {
                        updateDraft(prev => {
                            if (!prev) return prev;
                            const next = cloneProfiles(prev);
                            const previousKey = previousModel.toLowerCase();
                            (["assistant", "coding", "caption"] as const).forEach(key => {
                                const row = next[key];
                                if (!row) return;
                                if (providerLookupKey(row.provider_id) === providerKey &&
                                    String(row.model || "").trim().toLowerCase() === previousKey) {
                                    next[key] = { ...row, model };
                                }
                            });
                            return next;
                        });
                    }
                }
            }
        } catch {
            if (probeGenerationRef.current[profile] === generation) {
                setProbeResults(prev => ({ ...prev, [profile]: { profile, health: "unverified", reason_code: "probe_retryable" } }));
            }
        } finally {
            setTestingProfile(null);
        }
    };

    const modelOptionsFor = (profile: AssignmentRowKey, providerID?: string) => {
        const options = providerModels(providerID);
        const hinted = profile === "assistant" ? String(assistantSwitchHint?.model || "").trim() : "";
        if (!hinted || providerLookupKey(providerID) !== providerLookupKey(assistantSwitchHint?.providerID)) return options;
        if (options.some(item => item.toLowerCase() === hinted.toLowerCase())) return options;
        return [hinted, ...options];
    };
    const selectorAria = (profile: AssignmentRowKey, kind: "provider" | "model") => {
        if (profile === "assistant") return kind === "provider" ? t("Chat provider", "会话 Agent 服务商") : t("Chat model", "会话 Agent 模型");
        if (profile === "caption") return kind === "provider" ? t("Caption provider", "Caption 服务商") : t("Caption model", "Caption 模型");
        if (profile === "cloud_chat") return kind === "provider" ? t("Cloud chat provider", "云端会话服务商") : t("Cloud chat model", "云端会话模型");
        if (profile === "cloud_coding_review") return kind === "provider" ? t("Cloud coding review provider", "云端编程审查服务商") : t("Cloud coding review model", "云端编程审查模型");
        if (profile === "cloud_coding_implement") return kind === "provider" ? t("Cloud coding provider", "云端编码服务商") : t("Cloud coding model", "云端编码模型");
        if (profile === "skydive") return kind === "provider" ? t("Skydive provider", "Skydive 服务商") : t("Skydive model", "Skydive 模型");
        if (profile === "mbot") return kind === "provider" ? t("MBot provider", "MBot 服务商") : t("MBot model", "MBot 模型");
        return kind === "provider" ? t("Review provider", "审查服务商") : t("Review model", "审查模型");
    };
    const cloudRowProfile = (profile: AssignmentRowKey): boolean => profile === "cloud_chat" || profile === "cloud_coding_review" || profile === "cloud_coding_implement";
    // The live-catalog refresh only makes sense for providers whose model list
    // is actually fetched from an endpoint. MaClaw Official's aliases are
    // fixed by the hub billing model, and an unset provider has nothing to
    // fetch.
    const catalogRefreshAvailable = (providerID?: string) => {
        const provider = providerByID.get(providerLookupKey(providerID));
        return !!provider && !provider.is_hub_service;
    };
    const renderCatalogRefresh = (providerID: string | undefined) => {
        const id = String(providerID || "").trim();
        if (!catalogRefreshAvailable(id)) return null;
        const busy = !!catalogRefreshStatus[id]?.busy;
        return (
            <button
                type="button"
                className="llm-profile-catalog-btn"
                aria-label={t("Refresh model list", "刷新模型列表", "重新整理模型列表")}
                title={t("Refresh model list", "刷新模型列表", "重新整理模型列表")}
                aria-busy={busy || undefined}
                disabled={busy}
                onClick={() => void refreshProviderCatalogNow(id)}
            >
                <span aria-hidden="true">↻</span>
            </button>
        );
    };
    const renderCatalogRefreshStatus = (providerID: string | undefined) => {
        const id = String(providerID || "").trim();
        if (!catalogRefreshAvailable(id)) return null;
        const status = catalogRefreshStatus[id];
        if (!status?.error && !status?.empty) return null;
        if (status.error !== undefined) {
            return (
                <span role="alert" className="llm-profile-catalog-status llm-profile-catalog-status--error">
                    {status.error
                        ? `${t("Refresh failed: ", "刷新失败：", "重新整理失敗：")}${status.error}`
                        : t("Could not refresh the model list.", "无法刷新模型列表。", "無法重新整理模型列表。")}
                </span>
            );
        }
        return (
            <span role="status" className="llm-profile-catalog-status">
                {t("The provider returned no models; the list is unchanged.", "服务商没有返回模型，列表未更改。", "服務商沒有回傳模型，列表未更改。")}
            </span>
        );
    };
    const renderSelectors = (profile: AssignmentRowKey, value: Profile) => (
        <div className="llm-profile-selectors" style={profileSelectorsGridStyle}>
            <div>
                <label style={labelStyle}>{t("Provider", "服务商")}</label>
                <select aria-label={selectorAria(profile, "provider")}
                    value={value.provider_id || ""} onChange={e => setProvider(profile, e.target.value)} style={{ ...inputStyle, cursor: "pointer" }}>
                    <option value="">{
                        profile === "caption" ? t("Not used", "不使用")
                            : cloudRowProfile(profile) ? t("MaClaw official", "MaClaw 官方")
                                : t("Select provider", "选择服务商")
                    }</option>
                    {(cloudRowProfile(profile) ? providers.filter(provider => !provider.is_hub_service) : providers).map(provider => <option key={provider.id} value={provider.id}>{presetProviderDisplayName(lang, provider.name)}</option>)}
                    {cloudRowProfile(profile) && value.provider_id && !providers.some(provider => !provider.is_hub_service && providerLookupKey(provider.id) === providerLookupKey(value.provider_id)) && (
                        <option value={value.provider_id}>{t("Removed provider", "已删除的服务商")}</option>
                    )}
                </select>
            </div>
            <div>
                <label style={labelStyle}>{t("Model", "模型")}</label>
                <div className="llm-profile-model-row">
                    <SuggestCombobox
                        listboxId={`${profile}-profile-models`}
                        ariaLabel={selectorAria(profile, "model")}
                        value={modelFieldValue(value.provider_id, value.model)}
                        options={modelOptionsFor(profile, value.provider_id)}
                        onChange={model => setModel(profile, model)}
                        placeholder={t("Select or enter model ID", "选择或输入模型 ID")}
                        disabled={(profile === "caption" || cloudRowProfile(profile)) && !value.provider_id}
                        inputProps={profile === "assistant" ? { "data-field": "assistant-model" } : undefined}
                        openOnEnter
                        toggleLabel={t("Show model list", "显示模型列表", "顯示模型列表")}
                        emptyText={t("No matching models", "没有匹配的模型", "沒有匹配的模型")}
                        inputStyle={{ ...inputStyle, opacity: (profile === "caption" || cloudRowProfile(profile)) && !value.provider_id ? 0.6 : 1 }}
                        shellStyle={{ flex: 1, minWidth: 0 }}
                    />
                    {renderCatalogRefresh(value.provider_id)}
                </div>
                {renderCatalogRefreshStatus(value.provider_id)}
            </div>
        </div>
    );
    const visionSelection = (profile: "assistant" | "coding" | "caption") => {
        const value = profile === "assistant" ? assistant
            : profile === "caption" ? caption
            : (codingFollows ? { provider_id: codingProviderId, model: codingModelText } : coding);
        const provider = providerByID.get(providerLookupKey(value?.provider_id));
        return { provider, model: String(value?.model || "").trim(), status: modelVisionStatus(provider, value?.model) };
    };
    const visionStatusLabel = (status: string, hub?: boolean) => {
        if (status === "supported") return t("Vision support: enabled", "图片理解：支持");
        if (status === "unsupported") return t("Vision support: disabled", "图片理解：不支持");
        if (hub) return t("Vision support: not verified locally", "图片理解：未在本地验证");
        if (status === "inconclusive") return t("Vision support: not confirmed; please retry", "图片理解：未确认，请重试");
        return t("Vision support: not tested", "图片理解：未测试");
    };
    const renderProbeAction = (profile: "assistant" | "coding" | "caption") => {
        if (profile === "coding" && codingFollows) return null;
        const { provider, model, status } = visionSelection(profile);
        const probe = probeResults[profile];
        const health = probe ? probeHealth(probe) : "";
        const shownVision = shownVisionStatus(status, probe);
        const canProbeVision = !!provider && !!model && !provider.is_hub_service && shownVision !== "supported" && shownVision !== "unsupported";
        const captionWarningVisible = profile === "caption" && !!caption?.provider_id && captionModelMissingVision(provider, model);
        const hideDuplicateVisionLine = captionWarningVisible && shownVision !== "inconclusive";
        const testDisabled = testingProfile !== null || (profile === "caption" && !(caption?.provider_id && caption?.model));
        return (
            <div className="llm-profile-probe">
                {/* One row keeps the compact band tight: button, connection
                    result and the vision line share it and wrap when narrow. */}
                <div className="llm-profile-probe__row">
                    <button type="button" onClick={() => void testProfile(profile)} disabled={testDisabled}
                        className="llm-profile-probe-btn" aria-busy={testingProfile === profile || undefined}>
                        {testingProfile === profile ? t("Checking…", "正在检查…") : canProbeVision
                            ? t("Test connection and image support", "测试连接与图片能力")
                            : t("Test connection", "测试连接")}
                    </button>
                    {probe && <span role="status" className={"llm-profile-probe-status" + (health === "configured" ? " is-ok" : (health === "unavailable" || health === "invalid") ? " is-bad" : "")}>{probeLabel(probe)}</span>}
                    {provider && model && !hideDuplicateVisionLine ? <span role="status" className={"llm-profile-probe-status" + (shownVision === "supported" ? " is-ok" : "")}>{visionStatusLabel(shownVision, provider.is_hub_service)}</span> : null}
                </div>
            </div>
        );
    };

    const header = (
        <div className="llm-profile-assignments__head">
            <h3 id="llm-profile-assignments-title" className="llm-profile-assignments__title">{t("Model assignments", "模型分配")}</h3>
            <div className="llm-profile-assignments__lede">
                <span>{t("Providers that passed a connection test, plus the provider currently in use. Connections and credentials are managed separately.", "此处显示已通过连接测试的服务商，以及当前正在使用的服务商；连接与凭据在服务商管理中维护。")}</span>
                {descriptionAction ? <span className="llm-profile-assignments__lede-action">{descriptionAction}</span> : null}
            </div>
        </div>
    );
    const wrapSection = (body: ReactNode) => (
        <div className="llm-config-card llm-profile-assignments" role="region" aria-labelledby="llm-profile-assignments-title">
            {header}
            {body}
        </div>
    );

    if (loading) return wrapSection(<div role="status" className="llm-profile-assignments__state">{t("Loading model assignments…", "正在加载模型分配…")}</div>);
    if (!state || !draft) return wrapSection(<div role="alert" className="llm-profile-assignments__state llm-profile-assignments__state--error">{error || t("Could not load model assignments.", "无法加载模型分配。")}</div>);

    const captionVision = visionSelection("caption");
    const assistantSwitchModelLabel = modelFieldValue(assistant?.provider_id, assistant?.model).trim();
    const assistantSwitchName = presetProviderDisplayName(lang, assistantSwitchHint?.name);
    // No save button: edits persist themselves. The strip is quiet chrome —
    // it states where the draft stands and stays out of the way otherwise.
    const footer = (
        <div className="llm-profile-footer">
            <span role="status" className="llm-profile-footer__status">
                {saving
                    ? t("Saving…", "正在保存…")
                    : dirty
                        ? t("Changes save automatically", "更改将自动保存")
                        : hasSaved ? t("Saved", "已保存") : ""}
            </span>
        </div>
    );

    const assignmentTabs: Array<{ key: AssignmentTabKey; label: string }> = [
        { key: "core", label: t("Core", "基础", "基礎") },
        { key: "extensions", label: t("Extensions", "扩展", "擴展") },
        ...(section !== "roles" ? [{ key: "bubao" as const, label: t("Bubao", "布宝", "布寶") }] : []),
        ...(showCloudAgent ? [{ key: "cloud" as const, label: t("Cloud", "云端", "雲端") }] : []),
    ];
    const resolvedActiveTab: AssignmentTabKey = assignmentTabs.some(tab => tab.key === activeTab) ? activeTab : "core";
    const handleTabKeyDown = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
        let nextIndex = -1;
        if (event.key === "ArrowRight") nextIndex = (index + 1) % assignmentTabs.length;
        else if (event.key === "ArrowLeft") nextIndex = (index - 1 + assignmentTabs.length) % assignmentTabs.length;
        else if (event.key === "Home") nextIndex = 0;
        else if (event.key === "End") nextIndex = assignmentTabs.length - 1;
        if (nextIndex < 0) return;
        event.preventDefault();
        const next = assignmentTabs[nextIndex];
        setActiveTab(next.key);
        document.getElementById(`llm-profile-tab-${next.key}`)?.focus();
    };

    return wrapSection(<>
        {providers.length === 0 && <div role="status" className="llm-profile-assignments__state llm-profile-assignments__state--soft">
            {t("No eligible providers yet. Test and save a provider in Provider management, or keep using the current chat provider.", "暂无可用服务商。请先在服务商管理中检测并保存，或继续使用当前会话服务商。")}
        </div>}

        <div className="llm-profile-tablist" role="tablist" aria-label={t("Model assignment groups", "模型分配分组", "模型分配分組")}>
            {assignmentTabs.map((tab, index) => {
                const selected = resolvedActiveTab === tab.key;
                return (
                    <button
                        key={tab.key}
                        id={`llm-profile-tab-${tab.key}`}
                        type="button"
                        role="tab"
                        aria-selected={selected}
                        aria-controls={`llm-profile-tabpanel-${tab.key}`}
                        tabIndex={selected ? 0 : -1}
                        className={`llm-profile-tab${selected ? " is-active" : ""}`}
                        onClick={() => setActiveTab(tab.key)}
                        onKeyDown={event => handleTabKeyDown(event, index)}
                    >
                        {tab.label}
                    </button>
                );
            })}
        </div>

        <div
            role="tabpanel"
            id="llm-profile-tabpanel-core"
            aria-labelledby="llm-profile-tab-core"
            hidden={resolvedActiveTab !== "core"}
            className="llm-profile-bands"
        >
            <section className="llm-profile-band">
                <div className="llm-profile-band__copy">
                    <strong className="llm-profile-band__title">{t("Chat Agent", "会话 Agent")}</strong>
                    <p className="llm-profile-band__desc">{t("Chat, IM, and workflows", "聊天、IM 与工作流")}</p>
                </div>
                <div className="llm-profile-band__body" id="llm-assistant-provider-switch">
                    {assistantSelectionPending && assistantSwitchHint && providerLookupKey(assistant?.provider_id) === providerLookupKey(assistantSwitchHint.providerID) && (
                        <div data-testid="assistant-provider-switch-hint" className="llm-config-alert llm-config-alert--info">
                            {/* The visible sentence follows the draft model. A live region that includes it would re-announce on every keystroke. */}
                            <div role="status" className="sr-only">
                                {t(
                                    `“${assistantSwitchName}” is selected and will apply automatically.`,
                                    `已选中「${assistantSwitchName}」，将自动保存生效。`,
                                    `已選中「${assistantSwitchName}」，將自動儲存生效。`,
                                )}
                            </div>
                            <div>
                                {assistantSwitchModelLabel
                                    ? t(
                                        `“${assistantSwitchName}” is selected with model “${assistantSwitchModelLabel}” and will apply automatically. Pick a different model below if needed.`,
                                        `已选中「${assistantSwitchName}」，模型为「${assistantSwitchModelLabel}」，将自动保存生效；如需更换，直接修改模型即可。`,
                                        `已選中「${assistantSwitchName}」，模型為「${assistantSwitchModelLabel}」，將自動儲存生效；如需更換，直接修改模型即可。`,
                                    )
                                    : t(
                                        `“${assistantSwitchName}” is selected as the chat provider and will apply automatically. Confirm the model below.`,
                                        `已选中「${assistantSwitchName}」作为会话服务商，将自动保存生效；请确认下方模型。`,
                                        `已選中「${assistantSwitchName}」作為會話服務商，將自動儲存生效；請確認下方模型。`,
                                    )}
                            </div>
                        </div>
                    )}
                    {renderSelectors("assistant", assistant || {})}
                    {renderProbeAction("assistant")}
                </div>
            </section>

            <section className="llm-profile-band">
                <div className="llm-profile-band__copy">
                    <strong className="llm-profile-band__title">{t("Coding Agent", "编程 Agent")}</strong>
                    <p className="llm-profile-band__desc">{t("Coding workbench and coding tasks", "编程工作台与编程任务")}</p>
                </div>
                <div className="llm-profile-band__body">
                    {/* Coding-first chain (2026-12-08): 编码 is the primary pick and
                        follows the chat agent by default; 审查 follows 编码 unless a
                        separate review model is pinned. Both rows render in that
                        order, so each toggle names the row above it. */}
                    <div className="llm-profile-role">
                        <div className="llm-profile-role__head">
                            <span className="llm-profile-role__tag">{t("Coding", "编码")}</span>
                            <label className="llm-profile-follow">
                                <input type="checkbox" checked={implementFollows} disabled={controlsLocked} onChange={e => setCodingImplementFollows(e.target.checked)} />
                                <span className="llm-profile-follow-track" aria-hidden="true" />
                                <span className="llm-profile-follow-text">{t("Follow Chat Agent", "跟随会话 Agent")}</span>
                            </label>
                        </div>
                        {implementFollows ? (
                            <div className="llm-profile-effective" aria-live="polite">
                                <span className="llm-profile-effective__text">{implementPreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{codingShownProviderName} · {codingShownModelLabel}</span>
                            </div>
                        ) : (
                            <div className="llm-profile-selectors" style={profileSelectorsGridStyle}>
                                <div>
                                    <label style={labelStyle}>{t("Provider", "服务商")}</label>
                                    <select aria-label={t("Coding provider", "编码服务商")}
                                        value={codingProviderId || ""} onChange={e => setCodingImplementProvider(e.target.value)} style={{ ...inputStyle, cursor: "pointer" }}>
                                        <option value="">{t("Select provider", "选择服务商")}</option>
                                        {providers.map(provider => <option key={provider.id} value={provider.id}>{presetProviderDisplayName(lang, provider.name)}</option>)}
                                    </select>
                                </div>
                                <div>
                                    <label style={labelStyle}>{t("Model", "模型")}</label>
                                    <div className="llm-profile-model-row">
                                        <SuggestCombobox
                                            listboxId="coding-implement-profile-models"
                                            ariaLabel={t("Coding model", "编码模型")}
                                            value={modelFieldValue(codingProviderId, codingModelText)}
                                            options={modelOptionsFor("coding", codingProviderId)}
                                            onChange={model => writeCodingImplement(String(codingProviderId || ""), model)}
                                            placeholder={t("Select or enter model ID", "选择或输入模型 ID")}
                                            openOnEnter
                                            toggleLabel={t("Show model list", "显示模型列表", "顯示模型列表")}
                                            emptyText={t("No matching models", "没有匹配的模型", "沒有匹配的模型")}
                                            inputStyle={inputStyle}
                                            shellStyle={{ flex: 1, minWidth: 0 }}
                                        />
                                        {renderCatalogRefresh(codingProviderId)}
                                    </div>
                                    {renderCatalogRefreshStatus(codingProviderId)}
                                </div>
                            </div>
                        )}
                    </div>
                    <div className="llm-profile-role">
                        <div className="llm-profile-role__head">
                            <span className="llm-profile-role__tag">{t("Review", "审查")}</span>
                            <label className="llm-profile-follow">
                                <input type="checkbox" checked={codingFollows} disabled={controlsLocked} onChange={e => setCodingFollows(e.target.checked)} />
                                <span className="llm-profile-follow-track" aria-hidden="true" />
                                <span className="llm-profile-follow-text">{t("Same as coding", "与编码相同")}</span>
                            </label>
                        </div>
                        {codingFollows ? (
                            <div className="llm-profile-effective" aria-live="polite">
                                <span className="llm-profile-effective__text">{followingPreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{reviewShownProviderName} · {reviewShownModelLabel}</span>
                            </div>
                        ) : renderSelectors("coding", coding || {})}
                        {renderProbeAction("coding")}
                    </div>
                </div>
            </section>
        </div>

        <div
            role="tabpanel"
            id="llm-profile-tabpanel-extensions"
            aria-labelledby="llm-profile-tab-extensions"
            hidden={resolvedActiveTab !== "extensions"}
            className="llm-profile-bands"
        >
            <section className="llm-profile-band">
                <div className="llm-profile-band__copy">
                    <strong className="llm-profile-band__title">{t("Caption model", "Caption 模型")}</strong>
                    <p className="llm-profile-band__desc">{t("Used only when the chat model cannot see images. Labels unlabeled Computer Use boxes after OCR and accessibility. Leave empty to skip.", "仅在聊天模型不支持视觉、又需要给未标注控件补标签时使用。OCR / 无障碍已有文字时不会调用。留空则跳过。")}</p>
                </div>
                <div className="llm-profile-band__body">
                    {renderSelectors("caption", caption || {})}
                    {caption?.provider_id && captionModelMissingVision(captionVision.provider, caption?.model) && (
                        <p className="llm-profile-note">
                            {captionVision.provider?.is_hub_service
                                ? t("Hub models are not image-tested here. Captioning unlabeled boxes needs a vision model.", "Hub 模型不会在此检测图片能力。给未标注控件补标签需要视觉模型。")
                                : captionVision.status === "untested"
                                    ? t("This model's image support has not been tested. Captioning unlabeled boxes needs a vision model.", "该模型尚未测试图片能力。给未标注控件补标签需要视觉模型。")
                                    : t("This model was not marked vision-capable. Captioning unlabeled boxes needs a vision model.", "该模型未标记为支持视觉。给未标注控件补标签需要视觉模型。")}
                        </p>
                    )}
                    {renderProbeAction("caption")}
                </div>
            </section>

            <section className="llm-profile-band" data-testid="skydive-model-assignment">
                <div className="llm-profile-band__copy">
                    <strong className="llm-profile-band__title">{t("Skydive model", "Skydive 模型")}</strong>
                    <p className="llm-profile-band__desc">{t("Model for the Skydive voice control: it watches the foreground window and acts on spoken commands. Defaults to the Chat Agent model.", "Skydive 语音控制使用的模型：注视前台窗口并按语音指令操作。默认跟随会话 Agent 的模型。")}</p>
                </div>
                <div className="llm-profile-band__body">
                    <label className="llm-profile-follow">
                        <input type="checkbox" checked={skydiveFollows} disabled={controlsLocked} onChange={e => setSkydiveFollows(e.target.checked)} />
                        <span className="llm-profile-follow-track" aria-hidden="true" />
                        {/* Distinct from the coding band's "Follow Chat Agent": a
                            second identical label text would break every existing
                            role-name query for that checkbox. */}
                        <span className="llm-profile-follow-text">{t("Same as Chat Agent", "与会话 Agent 相同")}</span>
                    </label>
                    {skydiveFollows
                        ? <div className="llm-profile-effective" aria-live="polite"><span className="llm-profile-effective__text">{skydivePreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{skydiveEffectiveText}</span></div>
                        : renderSelectors("skydive", skydive || {})}
                </div>
            </section>

            {showMBot && section !== "roles" && (
                <section className="llm-profile-band" data-testid="mbot-model-assignment">
                    <div className="llm-profile-band__copy">
                        <strong className="llm-profile-band__title">{t("MBot model", "MBot 模型")}</strong>
                        <p className="llm-profile-band__desc">{t("Default model prefill for MBot settings. Separate settings saved inside MBot take priority. Defaults to the local Chat Agent.", "作为 MBot 设置中的默认模型预填。MBot 设置里的单独修改优先生效。默认跟随会话 Agent（本机）。")}</p>
                    </div>
                    <div className="llm-profile-band__body">
                        <label className="llm-profile-follow">
                            <input type="checkbox" checked={mbotFollows} disabled={controlsLocked} onChange={e => setMBotFollows(e.target.checked)} />
                            <span className="llm-profile-follow-track" aria-hidden="true" />
                            <span className="llm-profile-follow-text">{t("Follow Chat Agent (local)", "跟随会话 Agent（本机）")}</span>
                        </label>
                        {mbotFollows
                            ? <div className="llm-profile-effective" aria-live="polite"><span className="llm-profile-effective__text">{mbotPreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{mbotEffectiveText}</span></div>
                            : renderSelectors("mbot", mbot || {})}
                    </div>
                </section>
            )}
        </div>

            {section !== "roles" && (
                <div
                    role="tabpanel"
                    id="llm-profile-tabpanel-bubao"
                    aria-labelledby="llm-profile-tab-bubao"
                    hidden={resolvedActiveTab !== "bubao"}
                    className="llm-profile-bands"
                >
                    <BubaoModelAssignment
                        lang={lang}
                        providers={providers}
                        profile={draft.bubao}
                        disabled={controlsLocked}
                        onChange={(next) => updateDraft(prev => prev ? { ...prev, bubao: next ?? undefined } : prev)}
                    />
                    <BubaoModelPairingCard
                        lang={lang}
                        providers={providers}
                        disabled={controlsLocked}
                    />
                </div>
            )}

            {showCloudAgent && (
                <div
                    role="tabpanel"
                    id="llm-profile-tabpanel-cloud"
                    aria-labelledby="llm-profile-tab-cloud"
                    hidden={resolvedActiveTab !== "cloud"}
                    className="llm-profile-bands"
                >
                <section className="llm-profile-band">
                    <div className="llm-profile-band__copy">
                        <strong className="llm-profile-band__title">{t("Cloud chat", "云端会话")}</strong>
                        <p className="llm-profile-band__desc">{t("Model for cloud chat tasks. Saving applies it to every existing cloud instance; new instances pick it up automatically.", "云端会话任务使用的模型。保存后应用到全部云端实例，新建实例自动使用。")}</p>
                    </div>
                    <div className="llm-profile-band__body">
                        <label className="llm-profile-follow">
                            <input type="checkbox" checked={cloudChatFollows} disabled={controlsLocked} onChange={e => setCloudRowFollows("cloud_chat", e.target.checked, { providerId: assistant?.provider_id, model: assistant?.model })} />
                            <span className="llm-profile-follow-track" aria-hidden="true" />
                            <span className="llm-profile-follow-text">{t("Follow Chat Agent", "跟随会话 Agent")}</span>
                        </label>
                        {cloudChatFollows
                            ? <div className="llm-profile-effective" aria-live="polite"><span className="llm-profile-effective__text">{cloudChatPreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{cloudChatEffectiveText}</span></div>
                            : renderSelectors("cloud_chat", cloudChat || {})}
                    </div>
                </section>
                <section className="llm-profile-band">
                    <div className="llm-profile-band__copy">
                        <strong className="llm-profile-band__title">{t("Cloud coding", "云端编程")}</strong>
                        <p className="llm-profile-band__desc">{t("Model for cloud coding tasks. Review plans the turn; coding edits the files.", "云端编程任务使用的模型。审查负责规划本轮，编码负责修改文件。")}</p>
                    </div>
                    <div className="llm-profile-band__body">
                        {/* Same coding-first chain as the local band: 编码 follows
                            云端会话 by default, 审查 follows 编码. */}
                        <div className="llm-profile-role">
                            <div className="llm-profile-role__head">
                                <span className="llm-profile-role__tag">{t("Coding", "编码")}</span>
                                <label className="llm-profile-follow">
                                    <input type="checkbox" checked={cloudImplementFollows} disabled={controlsLocked} onChange={e => setCloudRowFollows("cloud_coding_implement", e.target.checked, { providerId: cloudChatEffectiveProviderId, model: cloudChatEffectiveModel })} />
                                    <span className="llm-profile-follow-track" aria-hidden="true" />
                                    <span className="llm-profile-follow-text">{t("Same as cloud chat", "与云端会话相同")}</span>
                                </label>
                            </div>
                            {cloudImplementFollows
                                ? <div className="llm-profile-effective" aria-live="polite"><span className="llm-profile-effective__text">{cloudImplementPreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{cloudImplementEffectiveText}</span></div>
                                : renderSelectors("cloud_coding_implement", cloudImplement || {})}
                        </div>
                        <div className="llm-profile-role">
                            <div className="llm-profile-role__head">
                                <span className="llm-profile-role__tag">{t("Review", "审查")}</span>
                                <label className="llm-profile-follow">
                                    <input type="checkbox" checked={cloudReviewFollows} disabled={controlsLocked} onChange={e => setCloudRowFollows("cloud_coding_review", e.target.checked, { providerId: cloudImplementEffectiveProviderId, model: cloudImplementEffectiveModel })} />
                                    <span className="llm-profile-follow-track" aria-hidden="true" />
                                    <span className="llm-profile-follow-text">{t("Same as coding", "与编码相同")}</span>
                                </label>
                            </div>
                            {cloudReviewFollows
                                ? <div className="llm-profile-effective" aria-live="polite"><span className="llm-profile-effective__text">{cloudReviewPreviewPending ? t("Effective after save: ", "保存后生效：") : t("Effective now: ", "当前生效：")}{cloudReviewEffectiveText}</span></div>
                                : renderSelectors("cloud_coding_review", cloudReview || {})}
                        </div>
                        {cloudCodingSameModel && (
                            <div className="llm-profile-note llm-profile-same-model" role="note">
                                <span>{t(
                                    "Cloud review and coding use the same model: review cannot add an independent view.",
                                    "云端审查与编码同款：云端复核无法提供独立视角。",
                                    "雲端審查與編碼同款：雲端複核無法提供獨立視角。",
                                )}</span>
                                <button type="button" className="llm-profile-same-model__switch" disabled={controlsLocked} onClick={switchCloudReviewToDifferentModel}>
                                    {t("Switch review model", "换一个审查模型", "換一個審查模型")}
                                </button>
                            </div>
                        )}
                    </div>
                </section>
                </div>
            )}
        {error && (
            <div role="alert" className="llm-profile-error">
                <span>{error}</span>
                {dirty && <button type="button" className="llm-profile-error__btn" disabled={controlsLocked} onClick={() => void saveRef.current()}>{saving ? t("Saving…", "正在保存…") : t("Retry save", "重试保存")}</button>}
                {dirty && <button type="button" className="llm-profile-error__btn" disabled={controlsLocked} onClick={refreshDraft}>{t("Refresh draft", "刷新草稿")}</button>}
            </div>
        )}
        {(saving || dirty || hasSaved) && footer}
    </>);

}
