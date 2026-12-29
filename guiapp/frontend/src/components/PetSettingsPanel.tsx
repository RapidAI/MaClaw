import { type FormEvent, type KeyboardEvent as ReactKeyEvent, useCallback, useEffect, useRef, useState } from 'react';
import { BrowserOpenURL, EventsOn } from '../../wailsjs/runtime';
import { corelib, main } from '../../wailsjs/go/models';
import {
    ListPetPacks,
    InstallPetPackZip,
    ImportDSHPetFolder,
    SelectPetPackZip,
    UninstallPetPack,
    GetPetPackPreviewDataURL,
    GetPetPackPreviewReel,
    GetPetPackStateFrameDataURL,
    GetPetPackRuntimeInfo,
    OpenPetPacksDir,
    GetPetPacksDir,
    ExportPetPackZip,
    GetPetStoreAccount,
    CanPublishPetStorePack,
	SubmitPetStorePack,
	WithdrawPetStorePack,
} from '../../wailsjs/go/main/App';
import { buildHubPetPackHelpURL } from '../utils/hubCredits';
import { petMotionAllowed } from './petMotion';
import { PetPreviewFilm } from './PetPreviewFilm';
import {
    defaultPetSize,
    defaultPetSkinId,
    getPetSkinOption,
    packInfoToSkinOption,
    petSkinOptions,
    type PetSkinOption,
} from './petSkins';
import { motionSoundPresetOptionIds, normalizeMotionSoundPreset, type MotionSoundPreset } from './petMotionSounds';
import { useDialog } from './CustomDialog';
import { PetStoreDialog } from './PetStoreDialog';
import { PetCompanionNurtureCard } from './PetCompanionNurtureCard';
import { useProviderDialogDeepLink } from './remote/useProviderDialogDeepLink';
import { normalizeLang } from '../i18n/langSelect';
import { petMn } from '../i18n/mnPet';

type Lang = 'en' | 'zh-Hans' | 'zh-Hant' | string;
type PetStoreListing = { id: string; status: string; name: string; version: string; price: number };

function compareDottedPackVersions(a: string, b: string): number {
    const pa = a.split('.').map(Number);
    const pb = b.split('.').map(Number);
    const len = Math.max(pa.length, pb.length);
    for (let i = 0; i < len; i++) {
        const diff = (pa[i] || 0) - (pb[i] || 0);
        if (diff !== 0) return diff;
    }
    return 0;
}

function orderPackOptions(packs: unknown[], lang: Lang): PetSkinOption[] {
    const options = packs.map((p) => packInfoToSkinOption(p as Record<string, unknown>, lang));
    const byId = new Map(options.map((o) => [o.id, o]));
    const ordered: PetSkinOption[] = [];
    for (const b of petSkinOptions) {
        ordered.push(byId.get(b.id) || b);
        byId.delete(b.id);
    }
    const rest = Array.from(byId.values()).sort((a, b) => a.id.localeCompare(b.id));
    ordered.push(...rest);
    return ordered;
}

function openExternalURL(url: string): void {
    try {
        BrowserOpenURL(url);
    } catch {
        window.open(url, '_blank', 'noopener,noreferrer');
    }
}

function formatUnknownError(err: unknown): string {
    if (err instanceof Error && err.message) return err.message;
    if (typeof err === 'string' && err.trim()) return err.trim();
    if (err && typeof err === 'object' && 'message' in err) {
        const msg = String((err as { message?: unknown }).message || '').trim();
        if (msg) return msg;
    }
    return String(err ?? 'unknown error');
}
type PetPreviewState = 'idle' | 'listening' | 'thinking' | 'speaking' | 'done' | 'alert';
type DebouncedFieldKey = 'pet-size';
type SaveState = 'idle' | 'pending' | 'saving' | 'saved' | 'error';
type PetToggleKey =
    | 'pet_motion_enabled'
    | 'pet_motion_sound_enabled'
    | 'pet_voice_input_enabled'
    | 'pet_voice_readback_enabled'
    | 'pet_quiet_mode'
    | 'pet_reduced_motion';

interface PetSettingsPanelProps {
	config: corelib.AppConfig;
    lang: Lang;
    setConfig: (config: corelib.AppConfig) => void;
    patchConfig: (patch: Record<string, unknown>) => Promise<corelib.AppConfig | void>;
    /** Increments when a feature link asks for the Pet Store. 0 means none. */
    autoOpenPetStoreSeq?: number;
}

const modeOptionIds = ['quiet', 'balanced', 'active'] as const;
const conversationModeOptionIds = ['text-first', 'voice-turn', 'continuous'] as const;
const readbackModeOptionIds = ['off', 'summary', 'full', 'done-only'] as const;
// Six semantic states with official pack frames (idle…alert); quiet is interaction-mode, not staged here.
const previewStateOptionIds: PetPreviewState[] = ['idle', 'listening', 'thinking', 'speaking', 'done', 'alert'];
const defaultEnabledToggleKeys = new Set<PetToggleKey>(['pet_motion_enabled', 'pet_motion_sound_enabled']);

function text(lang: Lang, zhHans: string, zhHant: string, en: string): string {
    if (lang === 'zh-Hans') return zhHans;
    if (lang === 'zh-Hant') return zhHant;
    if (normalizeLang(lang) === 'mn') return petMn(lang, en);
    return en;
}

function interactionModeLabel(lang: Lang, id: string): string {
    switch (id) {
        case 'quiet':
            return text(lang, '安静', '安靜', 'Quiet');
        case 'active':
            return text(lang, '活跃', '活躍', 'Active');
        case 'balanced':
        default:
            return text(lang, '平衡', '平衡', 'Balanced');
    }
}

function conversationModeLabel(lang: Lang, id: string): string {
    switch (id) {
        case 'voice-turn':
            return text(lang, '说一句就停', '說一句就停', 'One line, then stop');
        case 'continuous':
            return text(lang, '接着聊', '接著聊', 'Keep talking');
        case 'text-first':
        default:
            return text(lang, '不说话', '不說話', "Don't talk");
    }
}

function readbackModeLabel(lang: Lang, id: string): string {
    switch (id) {
        case 'summary':
            return text(lang, '摘要', '摘要', 'Summary');
        case 'full':
            return text(lang, '全文', '全文', 'Full');
        case 'done-only':
            return text(lang, '仅完成时', '僅完成時', 'Done Only');
        case 'off':
        default:
            return text(lang, '关闭', '關閉', 'Off');
    }
}

function motionSoundPresetLabel(lang: Lang, id: string): string {
    switch (id) {
        case 'bubble':
            return text(lang, '气泡', '氣泡', 'Bubble');
        case 'chime':
            return text(lang, '铃音', '鈴音', 'Chime');
        case 'synth':
            return text(lang, '合成器', '合成器', 'Synth');
        case 'soft':
            return text(lang, '柔和', '柔和', 'Soft');
        case 'classic':
        default:
            return text(lang, '经典', '經典', 'Classic');
    }
}

function motionSoundPresetDescription(lang: Lang, id: string): string {
    switch (id) {
        case 'bubble':
            return text(lang, '短促、圆润，适合 mini 形象。', '短促、圓潤，適合 mini 形象。', 'Short, rounded, and good for small sizes.');
        case 'chime':
            return text(lang, '清晰、有轻尾音，适合提醒。', '清晰、有輕尾音，適合提醒。', 'Clear with a light notification tail.');
        case 'synth':
            return text(lang, '干净电子质感，适合开发者风格。', '乾淨電子質感，適合開發者風格。', 'Clean electronic texture for the developer skin.');
        case 'soft':
            return text(lang, '更低音量和更长淡出，适合专注。', '更低音量和更長淡出，適合專注。', 'Lower gain with a longer fade for focus.');
        case 'classic':
        default:
            return text(lang, '克制的默认动作提示音。', '克制的預設動作提示音。', 'A restrained default motion cue.');
    }
}

function optionAriaLabel(label: string, description: string): string {
    return `${label}: ${description}`;
}

let activeMotionSoundPresetPreview: (() => void) | undefined;

function stopActiveMotionSoundPresetPreview(): void {
    const stop = activeMotionSoundPresetPreview;
    activeMotionSoundPresetPreview = undefined;
    stop?.();
}

function playMotionSoundPresetPreview(preset: MotionSoundPreset): void {
    // A new preset selection is a replacement, not a layer: overlapping Web
    // Audio previews can add back the harshness this control is meant to avoid.
    stopActiveMotionSoundPresetPreview();
    try {
        const AudioContextCtor = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
        if (!AudioContextCtor) return;
        const ctx = new AudioContextCtor();
        // Chromium can create a suspended context even from a settings interaction.
        // Resume explicitly so a selected preview is audible instead of silently
        // leaving an allocated graph behind.
        void ctx.resume?.().catch(() => undefined);
        const now = ctx.currentTime;
        const compressor = ctx.createDynamicsCompressor();
        compressor.threshold.setValueAtTime(-26, now);
        compressor.knee.setValueAtTime(18, now);
        compressor.ratio.setValueAtTime(5, now);
        compressor.attack.setValueAtTime(0.003, now);
        compressor.release.setValueAtTime(0.12, now);
        compressor.connect(ctx.destination);

        const filter = ctx.createBiquadFilter();
        filter.type = 'bandpass';
        filter.frequency.setValueAtTime(preset === 'chime' ? 2400 : preset === 'synth' ? 2200 : preset === 'soft' ? 1700 : 2000, now);
        filter.Q.setValueAtTime(preset === 'bubble' ? 0.45 : 0.72, now);
        filter.frequency.exponentialRampToValueAtTime(preset === 'chime' ? 1700 : preset === 'soft' ? 1300 : 1500, now + 0.18);
        filter.connect(compressor);

        const output = ctx.createGain();
        output.gain.setValueAtTime(0.0001, now);
        output.gain.exponentialRampToValueAtTime(preset === 'soft' ? 0.008 : preset === 'chime' ? 0.011 : 0.01, now + 0.018);
        output.gain.exponentialRampToValueAtTime(0.0001, now + (preset === 'soft' || preset === 'chime' ? 0.22 : 0.16));
        output.connect(filter);

        const delay = ctx.createDelay(0.12);
        const delayGain = ctx.createGain();
        delay.delayTime.setValueAtTime(preset === 'chime' ? 0.052 : preset === 'soft' ? 0.044 : 0.03, now);
        delayGain.gain.setValueAtTime(preset === 'chime' ? 0.07 : preset === 'soft' ? 0.035 : 0.025, now);
        output.connect(delay);
        delay.connect(delayGain);
        delayGain.connect(filter);

        let closed = false;
        const close = () => {
            if (closed) return;
            closed = true;
            if (activeMotionSoundPresetPreview === close) {
                activeMotionSoundPresetPreview = undefined;
            }
            output.disconnect();
            delay.disconnect();
            delayGain.disconnect();
            filter.disconnect();
            compressor.disconnect();
            void ctx.close().catch(() => undefined);
        };
        activeMotionSoundPresetPreview = close;

        const tones: Array<[number, number, OscillatorType]> = preset === 'bubble'
            ? [[1319, 0, 'sine'], [1568, 0.036, 'sine'], [1760, 0.072, 'sine']]
            : preset === 'chime'
                ? [[1568, 0, 'sine'], [1865, 0.052, 'sine']]
                : preset === 'synth'
                    ? [[1397, 0, 'triangle'], [1661, 0.036, 'triangle'], [1976, 0.072, 'sine']]
                    : preset === 'soft'
                        ? [[1047, 0, 'sine'], [1319, 0.052, 'sine']]
                        : [[1175, 0, 'sine'], [1397, 0.04, 'sine']];

        tones.forEach(([hz, delay, type]) => {
            const osc = ctx.createOscillator();
            osc.type = type;
            osc.frequency.setValueAtTime(hz, now + delay);
            osc.connect(output);
            osc.start(now + delay);
            osc.stop(now + delay + (preset === 'chime' || preset === 'soft' ? 0.17 : 0.11));
        });

        window.setTimeout(close, 320);
    } catch {
        stopActiveMotionSoundPresetPreview();
        // Preview sound is best-effort and should not block saving settings.
    }
}

function previewStateLabel(lang: Lang, id: PetPreviewState): string {
    switch (id) {
        case 'listening':
            return text(lang, '聆听', '聆聽', 'Listen');
        case 'thinking':
            return text(lang, '思考', '思考', 'Think');
        case 'speaking':
            return text(lang, '说话', '說話', 'Speak');
        case 'done':
            return text(lang, '完成', '完成', 'Done');
        case 'alert':
            return text(lang, '提醒', '提醒', 'Alert');
        case 'idle':
        default:
            return text(lang, '待机', '待機', 'Idle');
    }
}

function skinToneLabel(lang: Lang, tone: string): string {
    switch (tone) {
        case 'Compact':
            return text(lang, '紧凑', '緊湊', 'Compact');
        case 'Developer':
            return text(lang, '开发者', '開發者', 'Developer');
        case 'Focus':
            return text(lang, '专注', '專注', 'Focus');
        case 'Balanced':
        default:
            return text(lang, '平衡', '平衡', 'Balanced');
    }
}

function skinDescription(lang: Lang, id: string): string {
    switch (id) {
        case 'ragdoll':
        default:
            return text(lang, '会走动、奔跑、跳跃、弯腰和唱歌的布偶猫', '會走動、奔跑、跳躍、彎腰和唱歌的布偶貓', 'A ragdoll cat-girl who walks, runs, jumps, bows, and sings');
    }
}

function skinPreviewLine(lang: Lang, id: string): string {
    switch (id) {
        case 'ragdoll':
        default:
            return text(lang, '在桌面上走来走去，高兴时会跳起来唱歌。', '在桌面上走來走去，高興時會跳起來唱歌。', 'Walks the desktop, and jumps or sings when she is pleased.');
    }
}

function capabilityLabel(lang: Lang, name: string, ready: boolean): string {
    if (ready) return text(lang, `${name} 已就绪`, `${name} 已就緒`, `${name} ready`);
    return text(lang, `${name} 未启用`, `${name} 未啟用`, `${name} not enabled`);
}

function rendererCapabilityLabel(lang: Lang, renderer: string): string {
    switch (renderer) {
        case 'native-character':
            return text(lang, '角色表演', '角色表演', 'Character performance');
        case 'native-skeleton':
            return text(lang, '骨骼动作', '骨骼動作', 'Skeleton motion');
        case 'native-raster':
            return text(lang, '序列帧动画', '序列幀動畫', 'Raster frame animation');
        default:
            return renderer || text(lang, '未知', '未知', 'Unknown');
    }
}

function clampPetSize(value: number): number {
    if (!Number.isFinite(value)) return defaultPetSize;
    return Math.min(240, Math.max(56, Math.round(value)));
}

function cloneAppConfig(config: corelib.AppConfig, patch: Record<string, unknown> = {}): corelib.AppConfig {
    return new corelib.AppConfig({ ...config, ...patch });
}

export function PetSettingsPanel({ config, lang, setConfig, patchConfig, autoOpenPetStoreSeq = 0 }: PetSettingsPanelProps) {
    const { showAlert, showConfirm } = useDialog();
    // Pet motion/sound runtime is native on Windows only; macOS/Linux builds
    // ship stubs, so motion- and interaction-related controls stay hidden
    // there. Same navigator.platform probe idiom as App.tsx.
    const isWindowsHost = /win/i.test(navigator.platform || '');
    const [previewState, setPreviewState] = useState<PetPreviewState>('idle');
    const [petContextMenu, setPetContextMenu] = useState<{ x: number; y: number; pack: PetSkinOption } | null>(null);
    const [saveState, setSaveState] = useState<SaveState>('idle');
    const [packOptions, setPackOptions] = useState<PetSkinOption[]>(petSkinOptions);
    const [installBusy, setInstallBusy] = useState(false);
    const [installError, setInstallError] = useState('');
	const [installNotice, setInstallNotice] = useState('');
    const [stageImage, setStageImage] = useState('');
    const [stageReel, setStageReel] = useState<{ frame_ms: number; frames: string[] } | null>(null);
    const [packRuntimeInfo, setPackRuntimeInfo] = useState<main.PetPackRuntimeInfo | null>(null);
    const [packsDirLabel, setPacksDirLabel] = useState('');
    const [petStoreOpen, setPetStoreOpen] = useState(false);
    const [petStoreListings, setPetStoreListings] = useState<Record<string, PetStoreListing>>({});
    const [shareSetupPack, setShareSetupPack] = useState<PetSkinOption | null>(null);
    const [sharePrice, setSharePrice] = useState('0');
    const [shareName, setShareName] = useState('');
    const [shareVersion, setShareVersion] = useState('1.0.0');
    const [shareSubmitting, setShareSubmitting] = useState(false);
    const [shareError, setShareError] = useState('');
    const [shareSuccess, setShareSuccess] = useState('');
    const shareSubmittingRef = useRef(false);
    const shareSetupInvokerRef = useRef<HTMLElement | null>(null);
    const shareSetupRef = useRef<HTMLFormElement>(null);
    const shareSetupCloseRef = useRef<HTMLButtonElement>(null);
    const latestConfigRef = useRef<corelib.AppConfig>(config);
    const saveTimersRef = useRef<Partial<Record<DebouncedFieldKey, number>>>({});
    const savedTimerRef = useRef<number | undefined>(undefined);
    const installNoticeTimerRef = useRef<number | undefined>(undefined);
    const mountedRef = useRef(true);
    const saveSeqRef = useRef(0);
    const pendingPatchRef = useRef<Record<string, unknown>>({});
    const petSize = clampPetSize(config.pet_size || defaultPetSize);
    const selectedSkin = config.pet_skin || defaultPetSkinId;
    // The live preview uses the configured variant. Legacy 'classic' has no
    // raster frames (see GetPetPackStateFrameDataURL), so it resolves to the
    // default variant, which every pack ships.
    const previewVariant = !config.pet_variant || config.pet_variant === 'classic' ? 'default' : config.pet_variant;
    const interactionMode = config.pet_interaction_mode || 'balanced';
    const motionSoundPreset = normalizeMotionSoundPreset(config.pet_motion_sound_preset);
    const conversationMode = config.pet_conversation_mode || 'text-first';
    const readbackMode = config.pet_readback_mode || (config.pet_voice_readback_enabled ? 'summary' : 'off');
    const asrReady = !!config.asr_enabled;
    const ttsReady = !!config.tts_enabled;
    const petEnabled = !!config.pet_enabled;
	const quietMode = !!config.pet_quiet_mode;
    const voiceReady = asrReady && ttsReady;
    const selectedSkinOption = getPetSkinOption(selectedSkin, packOptions);
    // Any locally installed Zip can be the user's custom pack. The native
    // bridge and HubCenter use its stable manifest ID to reject packs already
    // claimed by another creator; market installs stay blocked locally.
    const isShareableLocalPack = (pack: PetSkinOption) => pack.scope === 'user' && pack.source !== 'market';
    const storeListing = (pack: PetSkinOption) => petStoreListings[pack.id];
    const activeStoreListing = (pack: PetSkinOption) => storeListing(pack)?.status === 'active' ? storeListing(pack) : undefined;
    const pausedStoreListing = (pack: PetSkinOption) => storeListing(pack)?.status === 'paused' ? storeListing(pack) : undefined;
    const motionSoundPreviewEnabled = config.pet_motion_sound_enabled !== false && !config.pet_quiet_mode;
    const allToggleOptions: ReadonlyArray<readonly [PetToggleKey, string]> = [
        ['pet_motion_enabled', text(lang, '\u52a8\u4f5c\u52a8\u753b', '\u52d5\u4f5c\u52d5\u756b', 'Motion')],
        ['pet_motion_sound_enabled', text(lang, '\u52a8\u4f5c\u97f3\u6548', '\u52d5\u4f5c\u97f3\u6548', 'Motion SFX')],
        ['pet_voice_input_enabled', text(lang, '\u8bed\u97f3\u8f93\u5165', '\u8a9e\u97f3\u8f38\u5165', 'Voice Input')],
        ['pet_voice_readback_enabled', text(lang, '\u8bed\u97f3\u64ad\u62a5', '\u8a9e\u97f3\u64ad\u5831', 'Voice Readback')],
        ['pet_quiet_mode', text(lang, '\u52ff\u6270\u6a21\u5f0f', '\u52ff\u64fe\u6a21\u5f0f', 'Do Not Disturb')],
        ['pet_reduced_motion', text(lang, '\u51cf\u5c11\u52a8\u6548', '\u6e1b\u5c11\u52d5\u6548', 'Reduced Motion')],
    ];
    // Motion toggles drive the Windows-only native runtime; hide them elsewhere.
    const toggleOptions = isWindowsHost
        ? allToggleOptions
        : allToggleOptions.filter(([key]) => key !== 'pet_motion_enabled' && key !== 'pet_motion_sound_enabled');
    const isToggleChecked = (key: PetToggleKey) => {
        const value = config[key];
        return defaultEnabledToggleKeys.has(key) ? value !== false : !!value;
    };
    const saveStateLabel = saveState === 'pending'
        ? text(lang, '\u5f85\u4fdd\u5b58', '\u5f85\u5132\u5b58', 'Pending')
        : saveState === 'saving'
            ? text(lang, '\u4fdd\u5b58\u4e2d', '\u5132\u5b58\u4e2d', 'Saving')
            : saveState === 'saved'
                ? text(lang, '\u5df2\u4fdd\u5b58', '\u5df2\u5132\u5b58', 'Saved')
                : saveState === 'error'
                    ? text(lang, '\u4fdd\u5b58\u5931\u8d25', '\u5132\u5b58\u5931\u6557', 'Save failed')
                    : '';

    useEffect(() => {
        latestConfigRef.current = config;
    }, [config]);

    useEffect(() => () => {
        stopActiveMotionSoundPresetPreview();
    }, []);

    const enrichPreviews = useCallback(async (options: PetSkinOption[]): Promise<PetSkinOption[]> => {
        return Promise.all(
            options.map(async (opt) => {
                // Always try pack raster preview (official + user). Builtin SVG is fallback only.
                try {
                    const dataURL = await GetPetPackPreviewDataURL(opt.id);
                    if (dataURL && dataURL.startsWith('data:image/')) {
                        return { ...opt, image: dataURL, hasPreview: true };
                    }
                } catch {
                    // keep fallback image
                }
                return opt;
            }),
        );
    }, []);

    const applyPackList = useCallback(async (packs: unknown[], isCancelled?: () => boolean) => {
        if (!Array.isArray(packs) || packs.length === 0) return;
        const ordered = orderPackOptions(packs, lang);
        if (isCancelled?.()) return;
        setPackOptions(ordered);
        // Async thumb enrich (native frames / user previews)
        const enriched = await enrichPreviews(ordered);
        if (isCancelled?.()) return;
        setPackOptions(enriched);
    }, [lang, enrichPreviews]);

    const refreshPackOptions = useCallback(async () => {
        try {
            const packs = await ListPetPacks();
            await applyPackList(packs);
        } catch {
            // Fallback to built-in catalog when Go binding unavailable.
        }
    }, [applyPackList]);

    useEffect(() => {
        let cancelled = false;
        void ListPetPacks()
            .then(async (packs) => {
                await applyPackList(packs, () => cancelled);
            })
            .catch(() => {
                // Fallback to built-in catalog when Go binding unavailable.
            });
        return () => {
            cancelled = true;
        };
    }, [applyPackList]);

    useEffect(() => {
        let off: (() => void) | undefined;
        let debounceTimer: number | undefined;
        try {
            // Debounce: install/uninstall also call refresh locally; event is for external drops.
            const unsub = EventsOn('pet:packs-changed', () => {
                if (debounceTimer) window.clearTimeout(debounceTimer);
                debounceTimer = window.setTimeout(() => {
                    debounceTimer = undefined;
                    void refreshPackOptions();
                }, 120);
            });
            off = typeof unsub === 'function' ? unsub : undefined;
        } catch {
            // runtime events optional in browser-only tests
        }
        return () => {
            if (debounceTimer) window.clearTimeout(debounceTimer);
            off?.();
        };
    }, [refreshPackOptions]);

    // Declared vs effective animation capability for the selected pack.
    // Refreshed on mount, pack/variant switches, and after each successful save.
    const refreshPackRuntimeInfo = useCallback(async () => {
        try {
            const next = await GetPetPackRuntimeInfo();
            // A save rarely changes renderer capability; skip the setState when
            // every surfaced field matches so the panel avoids a re-render on
            // each successful save.
            setPackRuntimeInfo((current) => (
                current
                && next
                && current.pack_id === next.pack_id
                && current.variant === next.variant
                && current.declared_renderer === next.declared_renderer
                && current.effective_renderer === next.effective_renderer
                && current.degradation_reason === next.degradation_reason
                    ? current
                    : next
            ));
        } catch {
            setPackRuntimeInfo(null);
        }
    }, []);

    useEffect(() => { void refreshPackRuntimeInfo(); }, [refreshPackRuntimeInfo, selectedSkin, previewVariant]);
    useEffect(() => {
        if (saveState === 'saved') void refreshPackRuntimeInfo();
    }, [refreshPackRuntimeInfo, saveState]);

    // Live preview loads frames from the selected pack. It intentionally does NOT depend on packOptions
    // so thumb enrich does not re-fetch every pack's state frame via IPC.
    useEffect(() => {
        let cancelled = false;
        const skin = selectedSkin;
        const variant = previewVariant;
        const state = previewState;
        const fallback = getPetSkinOption(skin, packOptions).image;

        const showStill = (url: string) => {
            if (cancelled) return;
            setStageReel(null);
            setStageImage(url);
        };
        void GetPetPackPreviewReel(skin, state, variant)
            .then((reel) => {
                if (cancelled) return null;
                const frames = (reel?.frames || []).filter((frame) => frame.startsWith('data:image/'));
                if (frames.length > 1) {
                    setStageReel({ frame_ms: reel.frame_ms > 0 ? reel.frame_ms : 50, frames });
                    setStageImage(frames[0]);
                    return null;
                }
                return GetPetPackStateFrameDataURL(skin, state, variant);
            })
            .then((url) => {
                if (cancelled || url == null) return;
                if (url && url.startsWith('data:image/')) {
                    showStill(url);
                    return;
                }
                // Variants without raster frames (e.g. classic) return empty:
                // fall back to the pack's static preview, then the builtin image.
                return GetPetPackPreviewDataURL(skin).then((preview) => {
                    if (cancelled) return;
                    showStill(preview && preview.startsWith('data:image/') ? preview : fallback);
                });
            })
            .catch(() => {
                if (!cancelled) showStill(fallback);
            });

        return () => {
            cancelled = true;
        };
        // packOptions omitted on purpose (see comment above); skin/variant/state are the load keys.
        // eslint-disable-next-line react-hooks/exhaustive-deps -- fallback image is best-effort only
    }, [selectedSkin, previewVariant, previewState]);

    useEffect(() => {
        void GetPetPacksDir()
            .then((dir) => {
                if (dir) setPacksDirLabel(dir);
            })
            .catch(() => {
                /* optional */
            });
    }, []);

    const openPetPacksFolder = useCallback(async () => {
        try {
            await OpenPetPacksDir();
        } catch (err) {
            setInstallError(formatUnknownError(err));
        }
    }, []);

    const openPetPackHelp = useCallback(() => {
        const hubURL = String(config.remote_hub_url || '').trim();
        const url = buildHubPetPackHelpURL(hubURL, lang);
        if (!url) {
            void showAlert(
                text(
                    lang,
                    '未配置 Hub 地址，无法打开宠物包创建指南。请先连接 Hub，或在浏览器访问 Hub 的 /pet-pack-help。',
                    '未設定 Hub 位址，無法開啟寵物包建立指南。請先連線 Hub，或在瀏覽器造訪 Hub 的 /pet-pack-help。',
                    'No Hub URL configured. Connect to a Hub, or open /pet-pack-help on your Hub in a browser.'
                )
            );
            return;
        }
        openExternalURL(url);
    }, [config.remote_hub_url, lang]);

    const openPetStore = useCallback(() => {
        // The market is rendered in this desktop process. HubCenter credentials
        // stay in the Go bridge and are sent only as an Authorization header,
        // never via URL query/hash parameters or the WebView.
        setPetStoreOpen(true);
    }, []);
    useProviderDialogDeepLink(autoOpenPetStoreSeq, true, openPetStore, "pet-store");

    const refreshPetStoreListings = useCallback(async () => {
        try {
            const account = await GetPetStoreAccount();
            const uploads = Array.isArray(account?.uploads) ? account.uploads : [];
            const next: Record<string, PetStoreListing> = {};
            uploads.forEach((entry: Record<string, unknown>) => {
                const sourcePackID = String(entry.source_pack_id || '');
                // The uploads list is sorted newest-first and can contain both
                // a withdrawn listing and its re-published replacement for the
                // same source ID. Keep the newest row so a live listing is
                // never masked by its older withdrawn predecessor.
                if (sourcePackID && !next[sourcePackID]) next[sourcePackID] = { id: String(entry.id || ''), status: String(entry.status || ''), name: String(entry.name || ''), version: String(entry.version || ''), price: Number(entry.price) || 0 };
            });
            setPetStoreListings(next);
        } catch {
            // Listing management stays optional when the current desktop is not
            // connected to HubCenter; sharing remains available to creators.
        }
    }, []);

    useEffect(() => { void refreshPetStoreListings(); }, [refreshPetStoreListings]);

    const openShareSetup = useCallback((packToShare: PetSkinOption = selectedSkinOption) => {
        if (!isShareableLocalPack(packToShare)) return;
        shareSetupInvokerRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        setShareError('');
        setShareSuccess('');
        // Updating a listed pack keeps the listing's own fields as defaults so
        // a version bump cannot silently reset its market name, price, or version.
        const listing = activeStoreListing(packToShare);
        setSharePrice(listing ? String(Math.max(0, Math.trunc(listing.price))) : '0');
        setShareName(listing?.name || packToShare.label);
        setShareVersion(listing?.version || packToShare.version || '1.0.0');
        setShareSetupPack(packToShare);
    }, [selectedSkinOption, petStoreListings]);

    const dismissShareSetup = useCallback((restoreFocus = true) => {
        if (shareSubmittingRef.current) return;
        const invoker = shareSetupInvokerRef.current;
        setShareSetupPack(null);
        setShareError('');
        setShareSuccess('');
        if (restoreFocus && invoker?.isConnected) window.setTimeout(() => invoker.focus(), 0);
    }, []);

    useEffect(() => {
        if (shareSetupPack) shareSetupCloseRef.current?.focus();
    }, [shareSetupPack]);

    const onShareSetupKeyDown = useCallback((event: ReactKeyEvent<HTMLElement>) => {
        if (event.key === 'Escape') {
            event.preventDefault();
            event.stopPropagation();
            dismissShareSetup();
            return;
        }
        if (event.key !== 'Tab') return;
        const focusable = shareSetupRef.current?.querySelectorAll<HTMLElement>(
            'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [href]',
        );
        if (!focusable?.length) return;
        const items = Array.from(focusable);
        const currentIndex = items.indexOf(document.activeElement as HTMLElement);
        const nextIndex = event.shiftKey
            ? (currentIndex <= 0 ? items.length - 1 : currentIndex - 1)
            : (currentIndex === items.length - 1 ? 0 : currentIndex + 1);
        event.preventDefault();
        items[nextIndex].focus();
    }, [dismissShareSetup]);

    const shareSelectedPetPack = useCallback(async (packToShare: PetSkinOption, name: string, description: string, version: string, price: number) => {
        setShareError('');
        setShareSuccess('');
        try {
            const canPublish = await CanPublishPetStorePack(packToShare.id);
            if (!canPublish) {
                setShareError(text(
                    lang,
                    '该宠物包 ID 已由其他制作者在市场发布，不能再次上传。请修改 pet-pack.yaml 中的 id 后重试。',
                    '該寵物包 ID 已由其他製作者在市場發布，不能再次上傳。請修改 pet-pack.yaml 中的 id 後重試。',
                    'This pet-pack ID is already published by another creator. Change the id in pet-pack.yaml and try again.'
                ));
                return false;
            }
            const zipPath = await ExportPetPackZip(packToShare.id);
            if (!zipPath) {
                setShareError(text(
                    lang,
                    '导出宠物包失败，请检查宠物包文件是否完整后重试。',
                    '匯出寵物包失敗，請檢查寵物包檔案是否完整後重試。',
                    'Failed to export the pet pack. Check that the pack files are intact, then try again.'
                ));
                return false;
            }
            const result = await SubmitPetStorePack(zipPath, name.trim(), description.trim(), version.trim(), price, packToShare.id);
            setShareSuccess(result && result.updated === true
                ? text(
                    lang,
                    '宠物包已更新为新版本。市场发布保持不变，已获取用户仍可下载。',
                    '寵物包已更新為新版本。市場發佈保持不變，已取得使用者仍可下載。',
                    'Pet pack updated. The existing market listing now serves the new version.'
                )
                : text(
                    lang,
                    '宠物包已发布到市场。你可以在“我的上传”中管理它。',
                    '寵物包已發佈到市場。你可以在「我的上傳」中管理它。',
                    'Pet pack published. Manage it in My Uploads.'
                ));
            await refreshPetStoreListings();
            return true;
        } catch (err) {
            const message = formatUnknownError(err);
            const normalized = message.toLowerCase();
            if (normalized.includes('already listed') || normalized.includes('listed or paused')) {
                setShareError(text(
                    lang,
                    '该宠物包已有上架或暂停的发布记录。请先在“我的上传”中下架或恢复该记录。',
                    '該寵物包已有上架或暫停的發佈記錄。請先在「我的上傳」中下架或恢復該記錄。',
                    'This pet pack already has an active or paused listing. Manage that listing in My Uploads first.'
                ));
            } else if (normalized.includes('version is required')) {
                setShareError(text(
                    lang,
                    '请填写版本号，例如 1.0.0。',
                    '請填寫版本號，例如 1.0.0。',
                    'Enter a version number, for example 1.0.0.'
                ));
            } else if (normalized.includes('version is older than the published version')) {
                setShareError(text(
                    lang,
                    '版本号不能低于已发布的版本。',
                    '版本號不能低於已發佈的版本。',
                    'The version cannot be older than the published version.'
                ));
            } else if (normalized.includes('does not match pet-pack.yaml') && normalized.includes('version')) {
                setShareError(text(
                    lang,
                    '版本号必须与 pet-pack.yaml 里的 version 一致。',
                    '版本號必須與 pet-pack.yaml 裡的 version 一致。',
                    'The version must match version in pet-pack.yaml.'
                ));
            } else if (normalized.includes('already published by another creator') || normalized.includes('source pack id claimed')) {
                setShareError(text(
                    lang,
                    '该宠物包 ID 已由其他制作者在市场发布，不能再次上传。请修改 pet-pack.yaml 中的 id 后重试。',
                    '該寵物包 ID 已由其他製作者在市場發布，不能再次上傳。請修改 pet-pack.yaml 中的 id 後重試。',
                    'This pet-pack ID is already published by another creator. Change the id in pet-pack.yaml and try again.'
                ));
            } else {
                setShareError(message);
            }
            return false;
        }
    }, [lang, refreshPetStoreListings]);

    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            let hadPendingSave = false;
            Object.values(saveTimersRef.current).forEach((timer) => {
                if (timer) {
                    hadPendingSave = true;
                    window.clearTimeout(timer);
                }
            });
            if (savedTimerRef.current) window.clearTimeout(savedTimerRef.current);
            if (installNoticeTimerRef.current) {
                window.clearTimeout(installNoticeTimerRef.current);
                installNoticeTimerRef.current = undefined;
            }
            if (hadPendingSave && Object.keys(pendingPatchRef.current).length > 0) {
                void patchConfig(pendingPatchRef.current);
                pendingPatchRef.current = {};
            }
        };
    }, [patchConfig]);

    const persistPetConfig = useCallback(async (patch: Record<string, unknown>, next: corelib.AppConfig): Promise<boolean> => {
        if (savedTimerRef.current) window.clearTimeout(savedTimerRef.current);
        const saveSeq = ++saveSeqRef.current;
        setSaveState('saving');
        try {
            const saved = await patchConfig(patch);
            if (!mountedRef.current || saveSeq !== saveSeqRef.current) return false;
            if (saved) {
                const confirmed = cloneAppConfig(saved);
                latestConfigRef.current = confirmed;
                setConfig(confirmed);
            } else {
                latestConfigRef.current = next;
            }
            pendingPatchRef.current = {};
            setSaveState('saved');
            savedTimerRef.current = window.setTimeout(() => {
                if (mountedRef.current && saveSeq === saveSeqRef.current) setSaveState('idle');
            }, 1400);
            return true;
        } catch (err) {
            console.error('[PetSettingsPanel] PatchConfigFields failed:', err);
            if (mountedRef.current && saveSeq === saveSeqRef.current) setSaveState('error');
            return false;
        }
    }, [patchConfig, setConfig]);

    const clearPendingSaveTimers = useCallback(() => {
        Object.entries(saveTimersRef.current).forEach(([key, timer]) => {
            if (timer) {
                window.clearTimeout(timer);
                saveTimersRef.current[key as DebouncedFieldKey] = undefined;
            }
        });
    }, []);

	const updatePetConfig = useCallback((patch: Record<string, unknown>, debounceKey?: DebouncedFieldKey) => {
        const next = cloneAppConfig(latestConfigRef.current, patch);
        latestConfigRef.current = next;
        setConfig(next);
        pendingPatchRef.current = { ...pendingPatchRef.current, ...patch };
        if (debounceKey) {
            clearPendingSaveTimers();
            setSaveState('pending');
            saveTimersRef.current[debounceKey] = window.setTimeout(() => {
                saveTimersRef.current[debounceKey] = undefined;
                persistPetConfig({ ...pendingPatchRef.current }, latestConfigRef.current);
            }, 350);
            return;
        }
        clearPendingSaveTimers();
        persistPetConfig({ ...pendingPatchRef.current }, next);
	}, [setConfig, clearPendingSaveTimers, persistPetConfig]);

    const sharePetPack = useCallback((pack: PetSkinOption) => {
        if (pack.id !== selectedSkin) {
            updatePetConfig({ pet_skin: pack.id, pet_variant: 'default' });
        }
        openShareSetup(pack);
    }, [openShareSetup, selectedSkin, updatePetConfig]);

    const confirmShareSetup = useCallback(() => {
        if (!shareSetupPack || shareSubmittingRef.current || shareSuccess) return;
        const price = Number(sharePrice.trim());
        if (!shareName.trim()) {
            setShareError(text(lang, '请填写宠物包名称。', '請填寫寵物包名稱。', 'Enter a pet-pack name.'));
            return;
        }
        const version = shareVersion.trim().replace(/^v/i, '');
        if (!/^\d{1,9}(?:\.\d{1,9}){0,3}$/.test(version)) {
            setShareError(text(lang, '请填写版本号，例如 1.0.0。', '請填寫版本號，例如 1.0.0。', 'Enter a version number, for example 1.0.0.'));
            return;
        }
        const published = String(activeStoreListing(shareSetupPack)?.version || '').trim().replace(/^v/i, '');
        if (/^\d{1,9}(?:\.\d{1,9}){0,3}$/.test(published) && compareDottedPackVersions(version, published) < 0) {
            setShareError(text(lang, '版本号不能低于已发布的版本。', '版本號不能低於已發佈的版本。', 'The version cannot be older than the published version.'));
            return;
        }
        if (!Number.isInteger(price) || price < 0 || price > 999999) {
            setShareError(text(lang, '价格必须是 0 到 999999 之间的整数 Credits。', '價格必須是 0 到 999999 之間的整數 Credits。', 'Price must be a whole number from 0 to 999999 Credits.'));
            return;
        }
        const pack = shareSetupPack;
        shareSubmittingRef.current = true;
        setShareSubmitting(true);
        // The card may show a localized description, but a listing must retain
        // the package author's manifest description rather than a UI-language
        // projection of it.
        void shareSelectedPetPack(pack, shareName, pack.manifestDescription || pack.desc, version, price)
            .finally(() => {
                shareSubmittingRef.current = false;
                setShareSubmitting(false);
            });
    }, [lang, petStoreListings, shareName, sharePrice, shareSelectedPetPack, shareSetupPack, shareSuccess, shareVersion]);

    const submitShareSetup = useCallback((event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        confirmShareSetup();
    }, [confirmShareSetup]);

    const withdrawSharedPetPack = useCallback(async (pack: PetSkinOption) => {
        const listing = activeStoreListing(pack);
        if (!listing?.id) return;
        const ok = await showConfirm(
            text(lang, `下架「${pack.label}」后不会再被新用户获取；已购买用户仍可下载。`, `下架「${pack.label}」後不會再被新使用者取得；已購買使用者仍可下載。`, `Unlist “${pack.label}”? Existing buyers keep lifetime downloads.`),
            text(lang, '下架宠物包', '下架寵物包', 'Unlist pet pack'),
            { confirmText: text(lang, '下架', '下架', 'Unlist'), cancelText: text(lang, '取消', '取消', 'Cancel'), confirmVariant: 'danger' },
        );
        if (!ok) return;
        try {
            await WithdrawPetStorePack(listing.id);
            setPetStoreListings(current => ({ ...current, [pack.id]: { ...listing, status: 'withdrawn' } }));
            setInstallNotice(text(lang, '宠物包已下架。', '寵物包已下架。', 'Pet pack unlisted.'));
            void refreshPetStoreListings();
        } catch (err) {
            setInstallError(formatUnknownError(err));
        }
    }, [lang, petStoreListings, refreshPetStoreListings, showConfirm]);

    const installBusyRef = useRef(false);

    const uninstallPetPack = useCallback(async (packToUninstall: PetSkinOption = selectedSkinOption) => {
        const skin = packToUninstall.id;
        const opt = packOptions.find((p) => p.id === skin);
        if (!opt?.canUninstall) {
            setInstallError(text(lang, '官方内置包不能卸载', '官方內建包不能卸載', 'Official bundled packs cannot be uninstalled'));
            return;
        }
        const ok = await showConfirm(
            text(
                lang,
                `确定卸载宠物包「${opt.label}」(${skin})？`,
                `確定卸載寵物包「${opt.label}」(${skin})？`,
                `Uninstall pet pack "${opt.label}" (${skin})?`
            ),
            text(lang, '卸载宠物包', '卸載寵物包', 'Uninstall pet pack'),
            { confirmText: text(lang, '卸载', '卸載', 'Uninstall'), cancelText: text(lang, '取消', '取消', 'Cancel'), confirmVariant: 'danger' },
        );
        if (!ok) return;
        setInstallError('');
        setInstallNotice('');
        setInstallBusy(true);
        installBusyRef.current = true;
        try {
            await UninstallPetPack(skin);
            await refreshPackOptions();
            // Backend UninstallPetPack already patches config when this skin was active.
            // Mirror locally without a second PatchConfigFields round-trip, and drop any
            // pending debounced patch that still references the removed skin.
            if (latestConfigRef.current.pet_skin === skin) {
                const next = cloneAppConfig(latestConfigRef.current, {
                    pet_skin: defaultPetSkinId,
                    pet_variant: 'default',
                });
                latestConfigRef.current = next;
                setConfig(next);
            }
            if (pendingPatchRef.current.pet_skin === skin) {
                pendingPatchRef.current = {
                    ...pendingPatchRef.current,
                    pet_skin: defaultPetSkinId,
                    pet_variant: 'default',
                };
            }
            setInstallNotice(text(lang, `已卸载：${skin}`, `已卸載：${skin}`, `Uninstalled: ${skin}`));
            if (installNoticeTimerRef.current) window.clearTimeout(installNoticeTimerRef.current);
            installNoticeTimerRef.current = window.setTimeout(() => {
                if (mountedRef.current) setInstallNotice('');
                installNoticeTimerRef.current = undefined;
            }, 2400);
        } catch (err) {
            setInstallError(formatUnknownError(err));
        } finally {
            installBusyRef.current = false;
            setInstallBusy(false);
        }
    }, [selectedSkinOption, packOptions, lang, refreshPackOptions, setConfig, showConfirm]);

    useEffect(() => {
        if (!petContextMenu) return;
        const dismissMenu = (event: PointerEvent) => {
            // A menu item receives pointerdown before its click handler. Treat
            // interactions within the menu as internal; otherwise the global
            // listener unmounts the item before its share/uninstall click can
            // run.
            if (event.target instanceof Element && event.target.closest('.pet-pack-context-menu')) return;
            setPetContextMenu(null);
        };
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape') return;
            // The contextual menu has priority over the surrounding settings
            // surface, so Escape only dismisses this transient menu.
            event.preventDefault();
            event.stopPropagation();
            setPetContextMenu(null);
        };
        window.addEventListener('pointerdown', dismissMenu);
        window.addEventListener('keydown', onKeyDown, true);
        return () => {
            window.removeEventListener('pointerdown', dismissMenu);
            window.removeEventListener('keydown', onKeyDown, true);
        };
    }, [petContextMenu]);

    const installPetPackFromDialog = useCallback(async () => {
        if (installBusyRef.current) return;
        installBusyRef.current = true;
        setInstallError('');
        setInstallNotice('');
        if (installNoticeTimerRef.current) {
            window.clearTimeout(installNoticeTimerRef.current);
            installNoticeTimerRef.current = undefined;
        }
        setInstallBusy(true);
        try {
            const path = await SelectPetPackZip();
            if (!path) {
                return; // cancelled
            }
            const installedId = await InstallPetPackZip(path);
            await refreshPackOptions();
            if (installedId) {
                updatePetConfig({
                    pet_skin: installedId,
                    pet_variant: 'default',
                });
                setInstallNotice(
                    text(lang, `已安装并选用：${installedId}`, `已安裝並選用：${installedId}`, `Installed and selected: ${installedId}`)
                );
                installNoticeTimerRef.current = window.setTimeout(() => {
                    if (mountedRef.current) setInstallNotice('');
                    installNoticeTimerRef.current = undefined;
                }, 2400);
            }
        } catch (err) {
            const message = formatUnknownError(err);
            console.error('[PetSettingsPanel] InstallPetPackZip failed:', err);
            setInstallError(message);
        } finally {
            installBusyRef.current = false;
            setInstallBusy(false);
        }
    }, [refreshPackOptions, lang, updatePetConfig]);

    const importDSHPetFromDialog = useCallback(async () => {
        if (installBusyRef.current) return;
        installBusyRef.current = true;
        setInstallError('');
        setInstallNotice('');
        if (installNoticeTimerRef.current) {
            window.clearTimeout(installNoticeTimerRef.current);
            installNoticeTimerRef.current = undefined;
        }
        setInstallBusy(true);
        try {
            const imported = await ImportDSHPetFolder('');
            if (!imported?.id) {
                return;
            }
            await refreshPackOptions();
            updatePetConfig({
                pet_skin: imported.id,
                pet_variant: 'default',
            });
            const warnings = (imported.warnings ?? []).join(' ');
            const dropped = imported.dropped ?? 0;
            const detail = warnings ? ` ${warnings}` : '';
            setInstallNotice(
                text(
                    lang,
                    `已导入并选用：${imported.id}，丢掉 ${dropped} 帧。${detail}`,
                    `已匯入並選用：${imported.id}，丟掉 ${dropped} 幀。${detail}`,
                    `Imported and selected: ${imported.id}. Dropped ${dropped} frames.${detail}`,
                )
            );
            installNoticeTimerRef.current = window.setTimeout(() => {
                if (mountedRef.current) setInstallNotice('');
                installNoticeTimerRef.current = undefined;
            }, 4000);
        } catch (err) {
            const message = formatUnknownError(err);
            console.error('[PetSettingsPanel] ImportDSHPetFolder failed:', err);
            setInstallError(message);
        } finally {
            installBusyRef.current = false;
            setInstallBusy(false);
        }
    }, [refreshPackOptions, lang, updatePetConfig]);

    return (
        <div className="pet-settings-panel">
            {petStoreOpen ? <PetStoreDialog lang={lang} onClose={() => { setPetStoreOpen(false); void refreshPetStoreListings(); }} /> : null}
            {shareSetupPack ? (
                <div className="pet-share-setup-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) dismissShareSetup(); }}>
                    <form ref={shareSetupRef} className="pet-share-setup" role="dialog" aria-modal="true" aria-labelledby="pet-share-setup-title" onKeyDown={onShareSetupKeyDown} onSubmit={submitShareSetup}>
                        <header>
                            <div>
                                <h4 id="pet-share-setup-title">{activeStoreListing(shareSetupPack) ? text(lang, '更新宠物包发布', '更新寵物包發佈', 'Update pet pack listing') : text(lang, '分享宠物包', '分享寵物包', 'Share pet pack')}</h4>
                                <p>{activeStoreListing(shareSetupPack)
                                    ? text(lang, '该宠物包已在市场上架；本次发布会将在线分享包更新为新版本，发布 ID、下载和购买记录保持不变。', '該寵物包已在市場上架；本次發佈會將線上分享包更新為新版本，發佈 ID、下載和購買記錄保持不變。', 'This pack is already listed; publishing updates the online package to the new version while keeping its listing ID, downloads, and purchases.')
                                    : text(lang, '选择免费发布，或设置一次性买断的 Credits 价格。不会创建订阅或自动续费。', '選擇免費發佈，或設定一次性買斷的 Credits 價格。不會建立訂閱或自動續費。', 'Choose free publishing or set a one-time Credits price. No subscription or renewal is created.')}</p>
                            </div>
                            <button ref={shareSetupCloseRef} type="button" className="pet-share-setup-close" disabled={shareSubmitting} onClick={() => dismissShareSetup()} aria-label={text(lang, '关闭对话框', '關閉對話框', 'Close dialog')}>×</button>
                        </header>
                        <div className="pet-share-setup-pack"><strong>{shareSetupPack.label}</strong><span>{shareSetupPack.id}</span></div>
                        <label className="pet-share-setup-field">{text(lang, '名称', '名稱', 'Name')}<input value={shareName} maxLength={60} disabled={shareSubmitting || !!shareSuccess} onChange={(event) => { setShareName(event.target.value); setShareError(''); }} /></label>
                        <div className="pet-share-setup-description"><span>{text(lang, '说明', '說明', 'Description')}</span><p>{shareSetupPack.desc || text(lang, '该宠物包未提供说明。', '該寵物包未提供說明。', 'This pet pack has no description.')}</p></div>
                        <label className="pet-share-setup-field">{text(lang, '版本', '版本', 'Version')}<input value={shareVersion} maxLength={40} inputMode="decimal" disabled={shareSubmitting || !!shareSuccess} onChange={(event) => { setShareVersion(event.target.value); setShareError(''); }} /></label>
                        <fieldset>
                            <legend>{text(lang, '发布方式', '發佈方式', 'Listing type')}</legend>
                            <label><input type="radio" name="pet-share-price" checked={sharePrice === '0'} disabled={shareSubmitting || !!shareSuccess} onChange={() => { setSharePrice('0'); setShareError(''); }} /> {text(lang, '免费', '免費', 'Free')}</label>
                            <label><input type="radio" name="pet-share-price" checked={sharePrice !== '0'} disabled={shareSubmitting || !!shareSuccess} onChange={() => { setSharePrice(current => current === '0' ? '1' : current); setShareError(''); }} /> {text(lang, '买断（Credits）', '買斷（Credits）', 'Lifetime price (Credits)')}</label>
                        </fieldset>
                        {sharePrice !== '0' ? <label className="pet-share-setup-price">{text(lang, '价格（Credits）', '價格（Credits）', 'Price (Credits)')}<input autoFocus inputMode="numeric" disabled={shareSubmitting || !!shareSuccess} value={sharePrice} onChange={(event) => { setSharePrice(event.target.value); setShareError(''); }} /></label> : null}
                        {shareError ? <p className="pet-share-setup-feedback" data-tone="error" role="alert">{shareError}</p> : null}
                        {shareSuccess ? <p className="pet-share-setup-feedback" data-tone="success" role="status">{shareSuccess}</p> : null}
                        <footer><button type="button" className="btn-secondary" disabled={shareSubmitting} onClick={() => dismissShareSetup()}>{shareSuccess ? text(lang, '关闭', '關閉', 'Close') : text(lang, '取消', '取消', 'Cancel')}</button>{!shareSuccess ? <button type="submit" className="btn-primary" disabled={shareSubmitting}>{shareSubmitting ? text(lang, '发布中…', '發佈中…', 'Publishing…') : activeStoreListing(shareSetupPack) ? text(lang, '更新发布', '更新發佈', 'Update listing') : text(lang, '发布宠物包', '發佈寵物包', 'Publish pet pack')}</button> : null}</footer>
                    </form>
                </div>
            ) : null}
            <div className="settings-panel-header pet-settings-header">
                <div>
                    <h3 className="settings-panel-title">
                        {text(lang, '\u684c\u9762\u5ba0\u7269', '\u684c\u9762\u5bf5\u7269', 'Desktop Pet')}
                    </h3>
                    <p className="settings-panel-desc">
                        {text(
                            lang,
                            '先设置形象、尺寸、动作和音效；语音与高级能力可按需展开。',
                            '先設定形象、尺寸、動作和音效；語音與進階能力可按需展開。',
                            'Start with look, size, motion, and sound. Voice and advanced abilities stay tucked away until needed.'
                        )}
                    </p>
                </div>
                <div className="pet-header-actions">
                    {saveStateLabel && (
                        <span className="pet-save-state" data-state={saveState} role="status" aria-live="polite">{saveStateLabel}</span>
                    )}
                    <button
                        type="button"
                        className="pet-help-button"
                        title={text(lang, '宠物包创建指南', '寵物包建立指南', 'Pet pack creation guide')}
                        aria-label={text(lang, '帮助：宠物包创建指南', '幫助：寵物包建立指南', 'Help: pet pack creation guide')}
                        onClick={openPetPackHelp}
                    >
                        {text(lang, '帮助', '幫助', 'Help')}
                    </button>
                    <div className="pet-header-control-row">
                        <button
                            type="button"
                            className="pet-store-button pet-store-button--header"
                            onClick={() => openPetStore()}
                            title={text(lang, '浏览宠物包市场', '瀏覽寵物包市場', 'Browse Pet Store')}
                            aria-label={text(lang, '打开宠物市场', '開啟寵物市場', 'Open Pet Store')}
                            aria-haspopup="dialog"
                            aria-expanded={petStoreOpen}
                        >
                            <svg className="pet-store-button__icon" viewBox="0 0 24 24" aria-hidden="true">
                                <path d="M4 10.5V20h16v-9.5M3 7l1.5-4h15L21 7v2.5a2.5 2.5 0 0 1-4.5 1.5 2.5 2.5 0 0 1-4.5 0 2.5 2.5 0 0 1-4.5 0A2.5 2.5 0 0 1 3 9.5V7Z" />
                                <path d="M9 20v-5h6v5" />
                                <path d="M12 7.9c.55-.78 2.25-2.14 2.72-.72.37 1.1-1.25 1.78-2.72 2.86-1.47-1.08-3.09-1.76-2.72-2.86.47-1.42 2.17-.06 2.72.72Z" />
                            </svg>
                            <span>{text(lang, '宠物市场', '寵物市場', 'Pet Store')}</span>
                        </button>
                        <label className="pet-switch-row" data-enabled={petEnabled ? 'true' : 'false'}>
                            <input
                                type="checkbox"
                                checked={petEnabled}
                                onChange={(event) => updatePetConfig({ pet_enabled: event.target.checked })}
                            />
                            <span className="pet-switch-track" aria-hidden="true"><span /></span>
                            <span>{text(lang, '\u542f\u7528\u684c\u9762\u5ba0\u7269', '\u555f\u7528\u684c\u9762\u5bf5\u7269', 'Enable Desktop Pet')}</span>
                        </label>
                    </div>
                </div>
            </div>

            <div className="pet-status-strip" role="status" aria-live="polite" aria-label={text(lang, '宠物设置状态', '寵物設定狀態', 'Pet settings status')}>
                <div className="pet-status-chip" data-tone={petEnabled ? 'ready' : 'muted'}>
                    <span className="pet-status-dot" aria-hidden="true" />
                    <div>
                        <strong>{text(lang, '桌面入口', '桌面入口', 'Desktop Entry')}</strong>
                        <span>{petEnabled ? text(lang, '已显示，可点击唤起主窗口', '已顯示，可點擊喚起主視窗', 'Visible and opens the main window') : text(lang, '已关闭，不占用桌面空间', '已關閉，不佔用桌面空間', 'Hidden and out of the way')}</span>
                    </div>
                </div>
                <div className="pet-status-chip" data-tone={voiceReady ? 'ready' : 'warn'}>
                    <span className="pet-status-dot" aria-hidden="true" />
                    <div>
                        <strong>{text(lang, '语音能力', '語音能力', 'Voice Stack')}</strong>
                        <span>{voiceReady ? text(lang, 'ASR/TTS 已就绪', 'ASR/TTS 已就緒', 'ASR/TTS ready') : text(lang, '需要在语音设置中启用 ASR/TTS', '需要在語音設定中啟用 ASR/TTS', 'Enable ASR/TTS in voice settings')}</span>
                    </div>
                </div>
                <div className="pet-status-chip" data-tone={quietMode ? 'quiet' : 'ready'}>
                    <span className="pet-status-dot" aria-hidden="true" />
                    <div>
                        <strong>{text(lang, '打扰级别', '打擾級別', 'Interruption')}</strong>
                        <span>{quietMode ? text(lang, '勿扰中，动作音效会降低存在感', '勿擾中，動作音效會降低存在感', 'Quiet mode reduces motion sound') : text(lang, '按当前交互风格响应', '按目前互動風格回應', 'Responds by the selected style')}</span>
                    </div>
                </div>
            </div>

            <div className="pet-settings-grid">
                <section className="pet-preview-card" aria-label={text(lang, 'MaClaw 宠物预览', 'MaClaw 寵物預覽', 'MaClaw pet preview')}>
                    <div className="pet-section-heading">
                        <strong>{text(lang, '实时预览', '即時預覽', 'Live Preview')}</strong>
                        <span>{text(lang, '检查形象、动作节奏与桌面尺寸。', '檢查形象、動作節奏與桌面尺寸。', 'Check character, motion rhythm, and desktop size.')}</span>
                    </div>
                    <div
                        className="pet-preview-stage"
                        data-pet-skin={selectedSkinOption.id}
                        data-pet-state={previewState}
                        data-interaction-mode={interactionMode}
                        data-motion={petMotionAllowed(config) ? 'on' : 'off'}
                        data-reel={stageReel ? 'live' : 'still'}
                    >
                        <div
                            className="pet-preview-avatar"
                            style={{ width: petSize * 1.45, height: petSize * 1.45 }}
                            data-pet-variant={previewVariant}
                        >
                            {stageReel ? (
                                <PetPreviewFilm
                                    frames={stageReel.frames}
                                    frameMS={stageReel.frame_ms}
                                    play={petMotionAllowed(config)}
                                    alt={selectedSkinOption.label}
                                />
                            ) : (
                                <img
                                    src={stageImage || selectedSkinOption.image}
                                    alt={selectedSkinOption.label}
                                    className="pet-preview-image"
                                />
                            )}
                            {/* Only a still that asks for it gets the CSS face.
                                A live reel already draws her eyes and mouth. */}
                            {!stageReel && selectedSkinOption.faceOverlay && (
                                <>
                                    <span className="pet-preview-face pet-preview-face--eye-left" aria-hidden="true" />
                                    <span className="pet-preview-face pet-preview-face--eye-right" aria-hidden="true" />
                                    <span className="pet-preview-face pet-preview-face--mouth" aria-hidden="true" />
                                </>
                            )}
                            <span className="pet-preview-motion-mark pet-preview-motion-mark--a" aria-hidden="true" />
                            <span className="pet-preview-motion-mark pet-preview-motion-mark--b" aria-hidden="true" />
                        </div>
                    </div>
                    <div className="pet-preview-state-row" role="group" aria-label={text(lang, '宠物动画预览状态', '寵物動畫預覽狀態', 'Pet animation preview state')}>
                        {previewStateOptionIds.map((state) => (
                            <button
                                key={state}
                                type="button"
                                className={previewState === state ? 'active' : ''}
                                aria-pressed={previewState === state}
                                onClick={() => setPreviewState(state)}
                            >
                                {previewStateLabel(lang, state)}
                            </button>
                        ))}
                    </div>
                    <div className="pet-preview-meta">
                        <strong>{selectedSkinOption.label}</strong>
                        <span>
                            {selectedSkinOption.desc || skinPreviewLine(lang, selectedSkinOption.id)}
                            {selectedSkinOption.canUninstall
                                ? text(lang, ' · 用户安装', ' · 使用者安裝', ' · User install')
                                : text(lang, ' · 官方', ' · 官方', ' · Official')}
                            {selectedSkinOption.renderer === 'native-skeleton'
                                ? text(lang, ' · 连续骨骼动作打样', ' · 連續骨骼動作打樣', ' · Continuous skeleton-motion reference')
                                : text(lang, ' · 宠物包动作预览', ' · 寵物包動作預覽', ' · Pet pack motion preview')}
                        </span>
                        {packRuntimeInfo && packRuntimeInfo.effective_renderer ? (
                            <span className="pet-preview-runtime">
                                {text(lang, '动画：', '動畫：', 'Animation: ')}
                                {rendererCapabilityLabel(lang, packRuntimeInfo.effective_renderer)}
                                {`（${packRuntimeInfo.effective_renderer}）`}
                                {packRuntimeInfo.degradation_reason
                                    ? text(lang, ` · 已降级：${packRuntimeInfo.degradation_reason}`, ` · 已降級：${packRuntimeInfo.degradation_reason}`, ` · Degraded: ${packRuntimeInfo.degradation_reason}`)
                                    : ''}
                            </span>
                        ) : null}
                    </div>
                    <PetCompanionNurtureCard packId={selectedSkinOption.id} lang={lang} />
                </section>

				<section className="pet-config-card">
					<div className="pet-form-section">
                        <div className="pet-section-heading">
                            <strong>{text(lang, '\u5f62\u8c61', '\u5f62\u8c61', 'Skin')}</strong>
                            <span>{text(lang, '默认是会走、跑、跳、弯腰和唱歌的布偶猫；其他形象由你安装或创建的宠物包提供。', '預設是會走、跑、跳、彎腰和唱歌的布偶貓；其他形象由你安裝或建立的寵物包提供。', 'The default is a ragdoll cat-girl who walks, runs, jumps, bows, and sings; add other characters through installed or created packs.')}</span>
                        </div>
                        <div className="pet-skin-grid">
                            {packOptions.map((skin) => {
                                const isInvalid = skin.status === 'invalid';
                                return (
                                <button
                                    key={skin.id}
                                    type="button"
                                    className={`pet-skin-option ${selectedSkin === skin.id ? 'active' : ''}${isInvalid ? ' pet-skin-option--invalid' : ''}`}
                                    aria-pressed={selectedSkin === skin.id}
                                    title={isInvalid ? (skin.desc || text(lang, '包无效，可卸载后重装', '包無效，可卸載後重裝', 'Invalid pack — uninstall and reinstall')) : undefined}
                                    onContextMenu={(event) => {
                                        if (!skin.canUninstall) return;
                                        event.preventDefault();
                                        if (skin.id !== selectedSkin) {
                                            updatePetConfig({ pet_skin: skin.id, pet_variant: 'default' });
                                        }
                                        setPetContextMenu({ x: event.clientX, y: event.clientY, pack: skin });
                                    }}
                                    onClick={() => updatePetConfig({
                                        pet_skin: skin.id,
                                        pet_variant: 'default',
                                    })}
                                >
                                    <img src={skin.image} alt="" className="pet-skin-thumb" aria-hidden="true" />
                                    <span className="pet-skin-title-row">
                                        <span>{skin.label}</span>
                                        <em>{skinToneLabel(lang, skin.tone)}</em>
                                    </span>
                                    <span className="pet-skin-badges">
                                        <span className={`pet-skin-badge ${skin.canUninstall ? 'pet-skin-badge--user' : 'pet-skin-badge--official'}`}>
                                            {skin.canUninstall
                                                ? text(lang, '用户', '使用者', 'User')
                                                : text(lang, '官方', '官方', 'Official')}
                                        </span>
                                        {isInvalid ? (
                                            <span className="pet-skin-badge pet-skin-badge--invalid">
                                                {text(lang, '无效', '無效', 'Invalid')}
                                            </span>
                                        ) : null}
                                        {skin.version ? <span className="pet-skin-badge pet-skin-badge--ver">v{skin.version}</span> : null}
                                    </span>
                                    <small>{skin.desc || skinDescription(lang, skin.id)}</small>
                                </button>
                                );
                            })}
                        </div>
                        {petContextMenu ? (
                            <div className="pet-pack-context-menu" style={{ left: petContextMenu.x, top: petContextMenu.y }} role="menu" aria-label={text(lang, '宠物包菜单', '寵物包選單', 'Pet pack menu')}>
                                {isShareableLocalPack(petContextMenu.pack) ? (activeStoreListing(petContextMenu.pack) ? (
                                    <>
                                        <button type="button" role="menuitem" onClick={() => { const pack = petContextMenu.pack; setPetContextMenu(null); sharePetPack(pack); }}>
                                            {text(lang, '更新分享…', '更新分享…', 'Update listing…')}
                                        </button>
                                        <button type="button" role="menuitem" onClick={() => { const pack = petContextMenu.pack; setPetContextMenu(null); void withdrawSharedPetPack(pack); }}>
                                            {text(lang, '下架', '下架', 'Unlist')}
                                        </button>
                                    </>
                                ) : pausedStoreListing(petContextMenu.pack) ? (
                                    <button type="button" role="menuitem" disabled title={text(lang, '该宠物包已被管理员暂停发布，恢复发布前不能修改或重新上传。', '該寵物包已被管理員暫停發布，恢復發布前不能修改或重新上傳。', 'This pet pack is paused by an administrator and cannot be changed or re-uploaded until it is restored.')}>
                                        {text(lang, '已暂停发布', '已暫停發布', 'Publishing paused')}
                                    </button>
                                ) : (
                                    <button type="button" role="menuitem" onClick={() => { const pack = petContextMenu.pack; setPetContextMenu(null); sharePetPack(pack); }}>
                                        {text(lang, '分享…', '分享…', 'Share…')}
                                    </button>
                                )) : null}
                                <button type="button" role="menuitem" className="pet-pack-context-menu__danger" onClick={() => { const pack = petContextMenu.pack; setPetContextMenu(null); void uninstallPetPack(pack); }}>
                                    {text(lang, '卸载', '卸載', 'Uninstall')}
                                </button>
                            </div>
                        ) : null}
                        <div className="pet-section-heading pet-section-heading--inline pet-section-spacer">
                            <label className="form-label">{text(lang, '安装宠物包', '安裝寵物包', 'Install pack')}</label>
                            <span>{text(lang, '选择本地 pet pack zip（声明式资源，无 JS）。', '選擇本地 pet pack zip（聲明式資源，無 JS）。', 'Pick a local declarative pet pack zip (no JS).')}</span>
                        </div>
                        <div className="pet-pack-install-row" role="group" aria-label={text(lang, '安装宠物包', '安裝寵物包', 'Install pack')}>
                            <button
                                type="button"
                                className="pet-install-button"
                                disabled={installBusy}
                                aria-busy={installBusy}
                                onClick={() => { void installPetPackFromDialog(); }}
                            >
                                {installBusy
                                    ? text(lang, '安装中…', '安裝中…', 'Installing…')
                                    : text(lang, '选择 Zip 安装', '選擇 Zip 安裝', 'Install Zip')}
                            </button>
                            <button
                                type="button"
                                className="pet-install-button"
                                disabled={installBusy}
                                onClick={() => { void importDSHPetFromDialog(); }}
                            >
                                {text(lang, '导入 DeepSeek 精灵图', '匯入 DeepSeek 精靈圖', 'Import DeepSeek sprite folder')}
                            </button>
                            <button
                                type="button"
                                className="pet-help-button pet-help-button--inline"
                                onClick={() => { void openPetPacksFolder(); }}
                                title={packsDirLabel || text(lang, '打开用户宠物包目录', '開啟使用者寵物包目錄', 'Open user pet packs folder')}
                                aria-label={text(lang, '浏览用户宠物包目录', '瀏覽使用者寵物包目錄', 'Browse user pet packs folder')}
                            >
                                {text(lang, '浏览', '瀏覽', 'Browse')}
                            </button>
                            <button
                                type="button"
                                className="pet-help-button pet-help-button--inline"
                                title={text(lang, '打开宠物包创建指南', '開啟寵物包建立指南', 'Open pet pack creation guide')}
                                aria-label={text(lang, '创建指南：宠物包说明', '建立指南：寵物包說明', 'Guide: pet pack docs')}
                                onClick={openPetPackHelp}
                            >
                                {text(lang, '创建指南', '建立指南', 'Guide')}
                            </button>
                        </div>
                        {selectedSkinOption.canUninstall ? (
                            <div className="pet-pack-context-row" role="group" aria-label={text(lang, '当前宠物包操作', '目前寵物包操作', 'Current pet pack actions')}>
                                {isShareableLocalPack(selectedSkinOption) ? (activeStoreListing(selectedSkinOption) ? (
                                    <>
                                        <button type="button" className="pet-context-button" onClick={() => openShareSetup()}>
                                            {text(lang, '更新分享…', '更新分享…', 'Update listing…')}
                                        </button>
                                        <button type="button" className="pet-context-button" onClick={() => void withdrawSharedPetPack(selectedSkinOption)}>
                                            {text(lang, '下架', '下架', 'Unlist')}
                                        </button>
                                    </>
                                ) : pausedStoreListing(selectedSkinOption) ? (
                                    <button type="button" className="pet-context-button" disabled title={text(lang, '该宠物包已被管理员暂停发布，恢复发布前不能修改或重新上传。', '該寵物包已被管理員暫停發布，恢復發布前不能修改或重新上傳。', 'This pet pack is paused by an administrator and cannot be changed or re-uploaded until it is restored.')}>
                                        {text(lang, '已暂停发布', '已暫停發布', 'Publishing paused')}
                                    </button>
                                ) : (
                                    <button type="button" className="pet-context-button" onClick={() => openShareSetup()}>
                                        {text(lang, '分享…', '分享…', 'Share…')}
                                    </button>
                                )) : null}
                                <button type="button" className="pet-uninstall-button" disabled={installBusy} onClick={() => { void uninstallPetPack(); }}>
                                    {text(lang, '卸载', '卸載', 'Uninstall')}
                                </button>
                            </div>
                        ) : null}
                        {packsDirLabel ? (
                            <p className="pet-packs-dir-hint" title={packsDirLabel}>
                                {text(lang, '用户包目录：', '使用者包目錄：', 'User packs: ')}
                                <code>{packsDirLabel}</code>
                            </p>
                        ) : null}
                        {installNotice && (
                            <p className="pet-install-notice" role="status">
                                {installNotice}
                            </p>
                        )}
                        {installError && (
                            <p className="pet-install-error" role="alert">
                                {text(lang, '安装失败：', '安裝失敗：', 'Install failed: ')}{installError}
                            </p>
                        )}
                    </div>
                </section>
            </div>

            <div className="pet-settings-controls">
                    <div className="pet-form-pair">
                    <div className="pet-form-section">
                        <div className="pet-section-heading pet-section-heading--inline">
                            <label className="form-label" htmlFor="pet-size-range">{text(lang, '\u5c3a\u5bf8', '\u5c3a\u5bf8', 'Size')}</label>
                            <span>{text(lang, '建议 200-240px，站着的人才看得清。', '建議 200-240px，站著的人才看得清。', '200-240px is enough to see her as a person.')}</span>
                        </div>
                        <div className="pet-range-row">
                            <input
                                id="pet-size-range"
                                type="range"
                                min={56}
                                max={240}
                                step={4}
                                value={petSize}
                                aria-valuetext={`${petSize}px`}
                                onChange={(event) => updatePetConfig({ pet_size: clampPetSize(Number(event.target.value)) }, 'pet-size')}
                            />
                            <span>{petSize}px</span>
                        </div>
                    </div>

                    {isWindowsHost ? (
                    <div className="pet-form-section">
                        <div className="pet-section-heading pet-section-heading--inline">
                            <label className="form-label" id="pet-interaction-style-label">{text(lang, '\u4ea4\u4e92\u98ce\u683c', '\u4e92\u52d5\u98a8\u683c', 'Interaction Style')}</label>
                            <span>{text(lang, '控制动作频率与提示积极性。', '控制動作頻率與提示積極性。', 'Controls motion pace and promptiveness.')}</span>
                        </div>
                        <div className="pet-segmented-control" role="group" aria-labelledby="pet-interaction-style-label">
                            {modeOptionIds.map((mode) => (
                                <button
                                    key={mode}
                                    type="button"
                                    className={interactionMode === mode ? 'active' : ''}
                                    aria-pressed={interactionMode === mode}
                                    onClick={() => updatePetConfig({ pet_interaction_mode: mode })}
                                >
                                    {interactionModeLabel(lang, mode)}
                                </button>
                            ))}
                        </div>
                    </div>
                    ) : null}
                    </div>

                    {isWindowsHost ? (
                    <div className="pet-form-section">
                        <div className="pet-section-heading pet-section-heading--inline">
                            <label className="form-label">{text(lang, '动作音效', '動作音效', 'Motion Sound')}</label>
                            <span>{motionSoundPreviewEnabled ? text(lang, '点击即可试听并保存。', '點擊即可試聽並儲存。', 'Click to preview and save.') : text(lang, '勿扰或音效关闭时仅保存选择。', '勿擾或音效關閉時僅儲存選擇。', 'Quiet or SFX off saves without preview.')}</span>
                        </div>
                        <div className={`pet-sound-grid ${motionSoundPreviewEnabled ? '' : 'pet-sound-grid--muted'}`}>
                            {motionSoundPresetOptionIds.map((preset) => (
                                <button
                                    key={preset}
                                    type="button"
                                    className={`pet-sound-option ${motionSoundPreset === preset ? 'active' : ''}`}
                                    aria-label={optionAriaLabel(motionSoundPresetLabel(lang, preset), motionSoundPresetDescription(lang, preset))}
                                    onClick={() => {
                                        updatePetConfig({ pet_motion_sound_preset: preset });
                                        if (motionSoundPreviewEnabled) {
                                            playMotionSoundPresetPreview(preset);
                                        } else {
                                            stopActiveMotionSoundPresetPreview();
                                        }
                                    }}
                                    aria-pressed={motionSoundPreset === preset}
                                >
                                    <strong>{motionSoundPresetLabel(lang, preset)}</strong>
                                    <span>{motionSoundPresetDescription(lang, preset)}</span>
                                </button>
                            ))}
                        </div>
                    </div>
                    ) : null}

                    <details className="pet-advanced-card">
                        <summary>
                            <span>
                                <strong>{text(lang, '高级交互', '進階互動', 'Advanced Interaction')}</strong>
                                <small>{text(lang, '语音模式、播报策略和能力开关', '語音模式、播報策略和能力開關', 'Voice modes, readback, and capability toggles')}</small>
                            </span>
                        </summary>

                    <div className="pet-voice-card">
                        <div className="pet-voice-card-header">
                            <div>
                                <strong>{text(lang, '\u8bed\u97f3\u5bf9\u8bdd', '\u8a9e\u97f3\u5c0d\u8a71', 'Voice Conversation')}</strong>
                                <span>{text(lang, '\u590d\u7528\u5f53\u524d ASR/TTS \u80fd\u529b\uff0c\u8ba9\u5ba0\u7269\u80fd\u542c\u3001\u80fd\u8bf4\u3001\u80fd\u7ee7\u7eed\u8ffd\u95ee\u3002', '\u8907\u7528\u76ee\u524d ASR/TTS \u80fd\u529b\uff0c\u8b93\u5bf5\u7269\u80fd\u807d\u3001\u80fd\u8aaa\u3001\u80fd\u7e7c\u7e8c\u8ffd\u554f\u3002', 'Uses existing ASR/TTS so the pet can listen, speak, and continue a turn.')}</span>
                            </div>
                            <div className="pet-capability-badges">
                                <span className={asrReady ? 'ready' : ''} role="img" aria-label={capabilityLabel(lang, 'ASR', asrReady)} title={capabilityLabel(lang, 'ASR', asrReady)}>ASR</span>
                                <span className={ttsReady ? 'ready' : ''} role="img" aria-label={capabilityLabel(lang, 'TTS', ttsReady)} title={capabilityLabel(lang, 'TTS', ttsReady)}>TTS</span>
                            </div>
                        </div>

                        <div className="pet-form-section">
                            <label className="form-label" id="pet-conversation-mode-label">{text(lang, '\u5bf9\u8bdd\u6a21\u5f0f', '\u5c0d\u8a71\u6a21\u5f0f', 'Conversation Mode')}</label>
                            <div className="pet-segmented-control" role="group" aria-labelledby="pet-conversation-mode-label">
                                {conversationModeOptionIds.map((mode) => (
                                    <button
                                        key={mode}
                                        type="button"
                                        className={conversationMode === mode ? 'active' : ''}
                                        aria-pressed={conversationMode === mode}
                                        onClick={() => updatePetConfig({ pet_conversation_mode: mode })}
                                    >
                                        {conversationModeLabel(lang, mode)}
                                    </button>
                                ))}
                            </div>
                        </div>

                        <div className="pet-form-section">
                            <label className="form-label" id="pet-readback-mode-label">{text(lang, '\u64ad\u62a5\u7b56\u7565', '\u64ad\u5831\u7b56\u7565', 'Readback')}</label>
                            <div className="pet-segmented-control pet-segmented-control--readback" role="group" aria-labelledby="pet-readback-mode-label">
                                {readbackModeOptionIds.map((mode) => (
                                    <button
                                        key={mode}
                                        type="button"
                                        className={readbackMode === mode ? 'active' : ''}
                                        aria-pressed={readbackMode === mode}
                                        onClick={() => updatePetConfig({
                                            pet_readback_mode: mode,
                                            pet_voice_readback_enabled: mode !== 'off',
                                        })}
                                    >
                                        {readbackModeLabel(lang, mode)}
                                    </button>
                                ))}
                            </div>
                        </div>
                        <label className="pet-toggle-item">
                            <input
                                type="checkbox"
                                checked={!!config.pet_auto_retry_on_no_hear}
                                onChange={(event) => updatePetConfig({ pet_auto_retry_on_no_hear: event.target.checked })}
                            />
                            <span>{text(lang, '\u6ca1\u542c\u6e05\u65f6\u81ea\u52a8\u8ffd\u95ee', '\u6c92\u807d\u6e05\u6642\u81ea\u52d5\u8ffd\u554f', 'Ask again when speech is unclear')}</span>
                        </label>
                    </div>

                    <div className="pet-toggle-grid">
                        {toggleOptions.map(([key, label]) => (
                            <label key={key} className="pet-toggle-item">
                                <input
                                    type="checkbox"
                                    checked={isToggleChecked(key)}
                                    onChange={(event) => {
                                        if (key === 'pet_voice_readback_enabled') {
                                            updatePetConfig({
                                                pet_voice_readback_enabled: event.target.checked,
                                                pet_readback_mode: event.target.checked ? 'summary' : 'off',
                                            });
                                            return;
                                        }
                                        updatePetConfig({ [key]: event.target.checked });
                                    }}
                                />
                                <span>{label}</span>
                            </label>
                        ))}
                    </div>
                    </details>
            </div>
        </div>
    );
}

export default PetSettingsPanel;
