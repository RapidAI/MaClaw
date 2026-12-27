import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { EventsOn, EventsEmit } from '../../../wailsjs/runtime';
import { LoadConfigForUI, PatchConfigFields, SkydiveArm, SkydiveDisarm, SkydiveMicFailed, SkydivePrewarmWorkWindow, SkydiveResetMemory, SkydiveSetWorkCardCompact, SkydiveSetWorkCardPositionMode, SkydiveStatus } from '../../../wailsjs/go/main/App';
import { getActiveSessionKey } from '../ai/useAIAssistant';
import { startSkydivePartialCapture } from '../ai/skydivePartialClock';
import {
    readSkydiveCaptureMode,
    readSkydiveVoiceThreshold,
    runSkydiveVoiceCalibration,
    writeSkydiveCaptureMode,
    writeSkydiveVoiceThreshold,
    type SkydiveCaptureMode,
} from '../ai/skydiveVoiceCalibration';
import { setSkydiveHoldsMicrophone, voiceInputBusy } from '../ai/useVoiceInput';
import { SkydiveMark } from './SidebarNavIcons';
import { SkydiveDiagnosticsPanel } from '../skydive/SkydiveDiagnosticsPanel';
import { Z } from '../ui/zIndex';
import { SIDEBAR_NAV_RAIL_WIDTH } from './sidebarLayout';
import {
    reduceSkydiveStatus,
    SKYDIVE_INITIAL_STATE,
    type SkydiveState,
    type SkydiveStatusPayload,
} from './skydiveStatus';

const CONSENT_KEY = 'maclaw:skydive-consent';
// G3: where the work card sits while Skydive works. Chosen before
// arming; the native side reads it once at show time, so changing it
// mid-session takes effect on the next arm.
const WORK_POSITION_KEY = 'maclaw:skydive-work-position';
const WORK_COMPACT_KEY = 'maclaw:skydive-work-compact';
const WORK_DEFAULT_MIGRATED_KEY = 'maclaw:skydive-work-default-v2';
type SkydiveWorkPosition = 'top_right' | 'bottom_right' | 'follow' | 'center';
const WORK_POSITIONS: Array<{ id: SkydiveWorkPosition; label: string }> = [
    { id: 'top_right', label: '屏幕右上角' },
    { id: 'bottom_right', label: '屏幕右下角' },
    { id: 'follow', label: '跟随前台窗口' },
    { id: 'center', label: '居中主窗口' },
];
function migrateLegacyWorkCardDefaultsOnce(): void {
    try {
        if (typeof localStorage === 'undefined') return;
        if (localStorage.getItem(WORK_DEFAULT_MIGRATED_KEY) === '1') return;
        // Older builds persisted the old defaults ('center' / 'no') on mount;
        // migrate untouched legacy defaults to the new top-right mini-bar.
        if (localStorage.getItem(WORK_POSITION_KEY) === 'center') {
            localStorage.setItem(WORK_POSITION_KEY, 'top_right');
        }
        if (localStorage.getItem(WORK_COMPACT_KEY) === 'no') {
            localStorage.setItem(WORK_COMPACT_KEY, 'yes');
        }
        localStorage.setItem(WORK_DEFAULT_MIGRATED_KEY, '1');
    } catch { /* blocked store */ }
}
function readStoredWorkPosition(): SkydiveWorkPosition {
    try {
        migrateLegacyWorkCardDefaultsOnce();
        const stored = typeof localStorage !== 'undefined' ? localStorage.getItem(WORK_POSITION_KEY) : null;
        return stored === 'center' || stored === 'follow' || stored === 'top_right' || stored === 'bottom_right'
            ? stored
            : 'top_right';
    } catch {
        return 'top_right';
    }
}
function readStoredWorkCompact(): boolean {
    try {
        migrateLegacyWorkCardDefaultsOnce();
        if (typeof localStorage === 'undefined') return true;
        return localStorage.getItem(WORK_COMPACT_KEY) !== 'no';
    } catch {
        return true;
    }
}

// G7: L0 settings. Model/mouse speed and custom instructions live
// in config keys (PatchConfigFields), not localStorage: they govern
// model behaviour, and an empty value resets to the default.
type SkydiveModelSpeed = 'slow' | 'balanced' | 'fast';
type SkydiveMouseSpeed = 'slow' | 'normal' | 'fast';
const MODEL_SPEEDS: Array<{ id: SkydiveModelSpeed; label: string }> = [
    { id: 'slow', label: '慢（更耐心等模型）' },
    { id: 'balanced', label: '均衡' },
    { id: 'fast', label: '快（更快超时换下一个）' },
];
const MOUSE_SPEEDS: Array<{ id: SkydiveMouseSpeed; label: string }> = [
    { id: 'slow', label: '慢' },
    { id: 'normal', label: '正常' },
    { id: 'fast', label: '快' },
];
function isModelSpeed(value: unknown): value is SkydiveModelSpeed {
    return value === 'slow' || value === 'balanced' || value === 'fast';
}
function isMouseSpeed(value: unknown): value is SkydiveMouseSpeed {
    return value === 'slow' || value === 'normal' || value === 'fast';
}
const CONSENT_COPY = '开启后会使用麦克风；你说话或前台窗口变化时，Skydive 会读取当前前台画面和窗口文本并发送给你配置的模型服务，然后操作这个窗口。密码和付款不会代填。再按一次 Skydive 即停止。';

const PANEL_WIDTH = 344;
const TOAST_AUTO_DISMISS_MS = 8000;
/** React state updates for the waveform are throttled so a faster device
 *  cannot flood the panel. The standard audio callback (4096 frames at
 *  48 kHz) ticks every ~85 ms, which must stay ABOVE this gate — at 90 ms
 *  every other chunk was dropped and the trace ran at half rate. The bar
 *  transition smooths the remaining steps. */
const WAVE_LEVEL_MIN_INTERVAL_MS = 80;

function errorText(err: unknown, fallback: string): string {
    const text = err instanceof Error ? err.message : String(err || '');
    return text.trim() || fallback;
}

function readStoredConsent(): boolean {
    try {
        return typeof localStorage !== 'undefined' && localStorage.getItem(CONSENT_KEY) === 'yes';
    } catch {
        return false;
    }
}

/** State chip line shown in the panel header and the primary action label. */
function skydivePanelCopy(phase: SkydiveState['phase']): { chip: string; desc: string } {
    switch (phase) {
        case 'arming':
            return { chip: '开启中…', desc: '正在准备语音识别和窗口观察，马上就好。' };
        case 'on':
            return { chip: '聆听中', desc: '试试说：「把这份表格另存到桌面」' };
        case 'acting':
            return { chip: '执行中', desc: '正在按你刚才说的指令操作前台窗口，完成后自动回到聆听。' };
        default:
            return { chip: '未开启', desc: '说出指令，Skydive 替你操作当前窗口' };
    }
}

/** Panel-internal glyphs: same line-drawn idiom as the rail icons
 *  (stroke currentColor), sized for the feature list rows. */
const PanelMicIcon = () => (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="9" y="3" width="6" height="11" rx="3" />
        <path d="M5.5 11a6.5 6.5 0 0 0 13 0" />
        <path d="M12 17.5V21" />
    </svg>
);

const PanelWindowIcon = () => (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="3.5" y="4.5" width="17" height="13" rx="2.4" />
        <path d="M3.5 8.6h17" />
        <path d="M8 21h8" />
    </svg>
);

const PanelShieldIcon = () => (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M12 3.2 5 6v5.4c0 4.4 3 7.6 7 9.4 4-1.8 7-5 7-9.4V6z" />
        <path d="m9.2 12 2 2 3.6-3.8" />
    </svg>
);

const PanelLockIcon = () => (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="5" y="10.5" width="14" height="9.5" rx="2.2" />
        <path d="M8.2 10.5V7.8a3.8 3.8 0 0 1 7.6 0v2.7" />
        <circle cx="12" cy="15.2" r="1.2" fill="currentColor" stroke="none" />
    </svg>
);

export function SkydiveRailButton() {
    const [skydive, setSkydive] = useState<SkydiveState>(SKYDIVE_INITIAL_STATE);
    const [panelOpen, setPanelOpen] = useState(false);
    const [panelPos, setPanelPos] = useState<{ left: number; top: number } | null>(null);
    const [toastPos, setToastPos] = useState<{ left: number; top: number } | null>(null);
    const [consentGiven, setConsentGiven] = useState(readStoredConsent);
    const [workPosition, setWorkPosition] = useState<SkydiveWorkPosition>(readStoredWorkPosition);
    const [workCompact, setWorkCompact] = useState<boolean>(readStoredWorkCompact);
    const [captureMode, setCaptureMode] = useState<SkydiveCaptureMode>(readSkydiveCaptureMode);
    const [voiceThreshold, setVoiceThreshold] = useState<number>(readSkydiveVoiceThreshold);
    const [voiceprintEnrolled, setVoiceprintEnrolled] = useState<boolean>(false);
    const [calibratingStage, setCalibratingStage] = useState<'' | 'ambient' | 'speak' | 'enrolling'>('');
    const [calibrationNote, setCalibrationNote] = useState<string>('');
    const [toast, setToast] = useState('');
    // G7 L0 settings, hydrated from config on mount and patched back
    // through PatchConfigFields; the committed config wins on return.
    const [modelSpeed, setModelSpeed] = useState<SkydiveModelSpeed>('balanced');
    const [mouseSpeed, setMouseSpeed] = useState<SkydiveMouseSpeed>('normal');
    const [customInstructions, setCustomInstructions] = useState('');
    const [customInstructionsCommitted, setCustomInstructionsCommitted] = useState('');
    // The last fatal capture/arm failure, kept while Skydive is off. During
    // work the main window is hidden behind the work card, so a fatal stop
    // reason must survive on this strip when the main window is restored.
    const [lastError, setLastError] = useState('');
    const [pending, setPending] = useState<'' | 'arm' | 'disarm'>('');
    const lastLevelAtRef = useRef(0);
    const phase = skydive.phase;
    const pressed = phase === 'on' || phase === 'acting';
    const active = pressed;
    const pressedRef = useRef(false);
    pressedRef.current = pressed;
    const buttonRef = useRef<HTMLButtonElement | null>(null);
    const panelRef = useRef<HTMLDivElement | null>(null);

    const applyStatus = useCallback((payload: unknown) => {
        if (!payload || typeof payload !== 'object') return;
        const status = payload as SkydiveStatusPayload;
        setSkydive(prev => reduceSkydiveStatus(prev, status));
    }, []);

    useEffect(() => {
        setSkydiveHoldsMicrophone(pressed);
    }, [pressed]);

    // Push the G3 placement preference to the native side (and persist
    // it) whenever it changes, including the initial value on mount.
    useEffect(() => {
        try { localStorage.setItem(WORK_POSITION_KEY, workPosition); } catch { /* blocked store: session-only */ }
        if (typeof SkydiveSetWorkCardPositionMode === 'function') {
            try { void Promise.resolve(SkydiveSetWorkCardPositionMode(workPosition)).catch(() => {}); } catch { /* older binding */ }
        }
    }, [workPosition]);

    // Push the G5 mini-bar preference the same way as the position.
    useEffect(() => {
        try { localStorage.setItem(WORK_COMPACT_KEY, workCompact ? 'yes' : 'no'); } catch { /* blocked store: session-only */ }
        if (typeof SkydiveSetWorkCardCompact === 'function') {
            try { void Promise.resolve(SkydiveSetWorkCardCompact(workCompact)).catch(() => {}); } catch { /* older binding */ }
        }
    }, [workCompact]);

    // Load the G7 settings once; an empty stored value keeps the
    // default the native side falls back to.
    useEffect(() => {
        Promise.resolve()
            .then(() => LoadConfigForUI())
            .then((cfg) => {
                if (!cfg) return;
                if (isModelSpeed(cfg.skydive_model_speed)) setModelSpeed(cfg.skydive_model_speed);
                if (isMouseSpeed(cfg.skydive_mouse_speed)) setMouseSpeed(cfg.skydive_mouse_speed);
                if (typeof cfg.skydive_custom_instructions === 'string') {
                    setCustomInstructions(cfg.skydive_custom_instructions);
                    setCustomInstructionsCommitted(cfg.skydive_custom_instructions);
                }
            })
            .catch(() => { /* settings stay at defaults */ });
    }, []);

    // Trust the committed config over the optimistic value.
    const applyPatchedConfig = useCallback((cfg: Awaited<ReturnType<typeof PatchConfigFields>> | undefined) => {
        if (!cfg) return;
        if (isModelSpeed(cfg.skydive_model_speed)) setModelSpeed(cfg.skydive_model_speed);
        if (isMouseSpeed(cfg.skydive_mouse_speed)) setMouseSpeed(cfg.skydive_mouse_speed);
        if (typeof cfg.skydive_custom_instructions === 'string') {
            setCustomInstructions(cfg.skydive_custom_instructions);
            setCustomInstructionsCommitted(cfg.skydive_custom_instructions);
        }
    }, []);

    const resetSkydiveMemory = useCallback(() => {
        Promise.resolve()
            .then(() => SkydiveResetMemory())
            .then(() => setToast('已重置 Skydive 的记忆'))
            .catch(() => setToast('重置记忆失败'));
    }, []);

    useEffect(() => {
        let off: (() => void) | undefined;
        if (typeof EventsOn === 'function') {
            const cancel = EventsOn('skydive:status', (payload: unknown) => {
                applyStatus(payload);
            });
            if (typeof cancel === 'function') off = cancel;
        }
        let stop = false;
        if (typeof SkydiveStatus === 'function') {
            void Promise.resolve(SkydiveStatus()).then(status => {
                if (!stop) applyStatus(status);
            }).catch(() => {});
        }
        return () => {
            stop = true;
            off?.();
        };
    }, [applyStatus]);

    // The pending direction clears the moment a real status lands. The
    // working-state visuals (waveform, transcript, caption, stop hint) live
    // solely in the work-card window — the rail panel closes the moment the
    // session starts working (see the effect below) and owns only the
    // idle / consent / arming / error surfaces.
    useEffect(() => {
        if (phase !== 'arming') setPending('');
    }, [phase]);

    useEffect(() => {
        writeSkydiveCaptureMode(captureMode);
        try {
            const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
            const fn = app ? app.SkydiveSetCaptureMode : undefined;
            if (typeof fn === 'function') {
                void Promise.resolve((fn as (m: string) => unknown).call(app, captureMode)).catch(() => {});
            }
        } catch { /* ignore */ }
    }, [captureMode]);

    useEffect(() => {
        if (!panelOpen) return;
        try {
            const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
            const fn = app ? app.SkydiveSpeakerStatus : undefined;
            if (typeof fn === 'function') {
                void Promise.resolve((fn as () => unknown).call(app)).then((st) => {
                    if (st && typeof st === 'object') {
                        setVoiceprintEnrolled((st as { enrolled?: unknown }).enrolled === true);
                    }
                }).catch(() => {});
            }
        } catch { /* ignore */ }
    }, [panelOpen]);

    const handleCalibrateVoice = async () => {
        if (calibratingStage || pressed) return;
        if (typeof voiceInputBusy === 'function' && voiceInputBusy()) {
            setCalibrationNote('麦克风正被语音输入占用，请稍后再试');
            return;
        }
        setCalibrationNote('');
        setCalibratingStage('ambient');
        setSkydiveHoldsMicrophone(true);
        try {
            const res = await runSkydiveVoiceCalibration((stage) => setCalibratingStage(stage));
            setVoiceThreshold(res.threshold);
            setVoiceprintEnrolled(res.voiceprintEnrolled);
            if (res.voiceprintEnrolled) {
                setCalibrationNote(`校准完成（门限 ${res.threshold.toFixed(3)} · 本地声纹已启用）`);
            } else if (res.voiceprintError) {
                setCalibrationNote(`近场门限已校准（${res.threshold.toFixed(3)}）；声纹未启用：${res.voiceprintError}`);
            } else {
                setCalibrationNote(`近场门限已校准（${res.threshold.toFixed(3)}）`);
            }
        } catch (err) {
            setCalibrationNote(errorText(err, '声音校准失败'));
        } finally {
            setSkydiveHoldsMicrophone(false);
            setCalibratingStage('');
        }
    };

    const handleClearCalibration = () => {
        writeSkydiveVoiceThreshold(0);
        setVoiceThreshold(0);
        setVoiceprintEnrolled(false);
        setCalibrationNote('已清除声音与声纹校准');
        try {
            const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
            const fn = app ? app.SkydiveClearSpeakerVoiceprint : undefined;
            if (typeof fn === 'function') {
                void Promise.resolve((fn as () => unknown).call(app)).catch(() => {});
            }
        } catch { /* ignore */ }
    };

    const handleLevel = useCallback((rms: number) => {
        const now = Date.now();
        if (now - lastLevelAtRef.current < WAVE_LEVEL_MIN_INTERVAL_MS) return;
        lastLevelAtRef.current = now;
        // The rail owns the mic for the whole session — the main window hides
        // via HideKeepRendering (controller stays visible, timers unthrottled),
        // and the work card draws its trace from these forwarded levels.
        if (typeof EventsEmit === 'function') {
            try { EventsEmit('skydive:levels', rms); } catch { /* event bus unavailable */ }
        }
    }, []);

    // Rail errors surface once: the toast auto-clears so a stale failure does
    // not sit next to the button forever.
    useEffect(() => {
        if (!toast) return;
        const timer = window.setTimeout(() => setToast(''), TOAST_AUTO_DISMISS_MS);
        return () => window.clearTimeout(timer);
    }, [toast]);

    // G2: the global stop chord failed to register (usually another app
    // owns Ctrl+Shift+M). The arm still went through, so surface the
    // loss of the third stop insurance once per arm instead of silently.
    const stopShortcutToastRef = useRef(false);
    useEffect(() => {
        if (!active) {
            stopShortcutToastRef.current = false;
            return;
        }
        if (!skydive.stopShortcutAvailable && !stopShortcutToastRef.current) {
            stopShortcutToastRef.current = true;
            setToast(`停止快捷键 ${skydive.stopShortcutChord || 'Ctrl+Shift+M'} 注册失败，可用语音「停止」或再次点击侧栏按钮停止`);
        }
    }, [active, skydive.stopShortcutAvailable]);

    // Capture stays in the main window's rail component for the entire session:
    // no cross-window mic handoff, one stream and one partial clock. Hiding the
    // main window uses HideKeepRendering so WebView timers/audio never suspend.
    useEffect(() => {
        if (!active) return;
        return startSkydivePartialCapture({
            onLevel: handleLevel,
            onError: (err) => {
                const msg = errorText(err, 'Skydive 没能识别这句话');
                if (/skydive is off/i.test(msg)) return;
                setToast(msg);
            },
            onFatal: (err) => {
                setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
                setSkydiveHoldsMicrophone(false);
                const msg = errorText(err, '麦克风不可用，Skydive 已关闭');
                setToast(msg);
                setLastError(msg);
                // The panel auto-closed when the session started working; an
                // unexpected stop must bring the reason back into the main
                // window (the persistent strip lives in the panel, and the
                // beside-the-rail toast is transient).
                setPanelOpen(true);
                const report = typeof SkydiveMicFailed === 'function'
                    ? SkydiveMicFailed
                    : (typeof SkydiveDisarm === 'function' ? SkydiveDisarm : null);
                if (report) {
                    void Promise.resolve(report()).then(result => {
                        if (result && typeof result === 'object') applyStatus(result);
                    }).catch(() => {});
                }
            },
        });
    }, [active, applyStatus]);

    // The floating work card is the single working interface: it stays
    // frontmost over the target app's window, so the rail panel — which
    // shows the same waveform, transcript and caption — hands the screen
    // over and closes the moment Skydive starts working. The rail button
    // itself stays as the one-click stop; errors still surface via the
    // beside-the-rail toast while the panel is closed. The capture above
    // is keyed on `active`, not on the panel, so closing it never stops
    // the microphone.
    useEffect(() => {
        if (pressed) setPanelOpen(false);
    }, [pressed]);

    useEffect(() => {
        return () => {
            if (!pressedRef.current) return;
            setSkydiveHoldsMicrophone(false);
            if (typeof SkydiveDisarm === 'function') {
                // A failed disarm here leaves the backend armed with the mic
                // already torn down — that mismatch must be visible somewhere.
                void Promise.resolve(SkydiveDisarm()).catch((err) => {
                    console.warn('[skydive] disarm on unmount failed:', err);
                });
            }
        };
    }, []);

    // The panel is position:fixed and must escape the rail's scroll container
    // (same reasoning as SystemPopupMenu): anchor its left edge to the rail's
    // laid-out right edge, center it vertically on the button, and clamp both
    // ends to the viewport. Re-measure while open — the rail resizes on the
    // compact breakpoints and the card's height follows its content.
    useLayoutEffect(() => {
        if (!panelOpen) {
            setPanelPos(null);
            return;
        }
        const rail = buttonRef.current?.closest('.mc-nav-rail');
        const measure = () => {
            const btn = buttonRef.current;
            const panel = panelRef.current;
            if (!btn) return;
            const btnRect = btn.getBoundingClientRect();
            const railRect = rail instanceof HTMLElement ? rail.getBoundingClientRect() : null;
            const left = railRect && railRect.right > 0 ? railRect.right : SIDEBAR_NAV_RAIL_WIDTH;
            const half = (panel?.offsetHeight ?? 0) / 2;
            const minTop = half + 8;
            const maxTop = Math.max(minTop, window.innerHeight - half - 8);
            const top = Math.min(Math.max(btnRect.top + btnRect.height / 2, minTop), maxTop);
            setPanelPos(prev => (prev && Math.abs(prev.left - left) < 0.5 && Math.abs(prev.top - top) < 0.5 ? prev : { left, top }));
        };
        measure();
        window.addEventListener('resize', measure);
        if (typeof ResizeObserver === 'undefined') {
            return () => window.removeEventListener('resize', measure);
        }
        const observer = new ResizeObserver(measure);
        if (rail instanceof HTMLElement) observer.observe(rail);
        if (panelRef.current) observer.observe(panelRef.current);
        return () => {
            observer.disconnect();
            window.removeEventListener('resize', measure);
        };
    }, [panelOpen]);

    // Rail-side errors (panel closed) toast beside the rail next to the
    // button, at measured geometry like the panel — a CSS-fixed offset would
    // detach on the compact rail widths.
    useLayoutEffect(() => {
        if (!toast || panelOpen) {
            setToastPos(null);
            return;
        }
        const measure = () => {
            const btn = buttonRef.current;
            if (!btn) return;
            const btnRect = btn.getBoundingClientRect();
            const rail = btn.closest('.mc-nav-rail');
            const railRect = rail instanceof HTMLElement ? rail.getBoundingClientRect() : null;
            const left = railRect && railRect.right > 0 ? railRect.right + 6 : SIDEBAR_NAV_RAIL_WIDTH + 6;
            const top = Math.min(Math.max(btnRect.bottom + 8, 8), Math.max(8, window.innerHeight - 72));
            setToastPos(prev => (prev && Math.abs(prev.left - left) < 0.5 && Math.abs(prev.top - top) < 0.5 ? prev : { left, top }));
        };
        measure();
        window.addEventListener('resize', measure);
        return () => window.removeEventListener('resize', measure);
    }, [toast, panelOpen]);

    // Rail scroll detaches a fixed card from its anchor — the same reason the
    // nav closes its popup menus on scroll. The panel's own inner scroll does
    // not bubble to the rail, so reading a long transcript never closes it.
    useEffect(() => {
        if (!panelOpen) return;
        const scroller = buttonRef.current?.closest('.mc-nav-rail__scroll')
            ?? buttonRef.current?.closest('.mc-nav-rail');
        if (!(scroller instanceof HTMLElement)) return;
        const closeOnScroll = () => setPanelOpen(false);
        scroller.addEventListener('scroll', closeOnScroll, { passive: true });
        return () => scroller.removeEventListener('scroll', closeOnScroll);
    }, [panelOpen]);

    // Keep keyboard focus inside the card while it is open — on open, and
    // after state swaps (consent → arming → listening) that replace the
    // focused button and would otherwise drop focus back to <body>.
    useEffect(() => {
        if (!panelOpen) return;
        const panel = panelRef.current;
        if (!panel) return;
        if (!panel.contains(document.activeElement)) panel.focus();
    }, [panelOpen, phase]);

    // Outside mousedown and Escape dismiss the panel (Escape returns focus
    // to the rail button).
    useEffect(() => {
        if (!panelOpen) return;
        const handleOutside = (e: MouseEvent) => {
            const target = e.target as Node | null;
            if (panelRef.current?.contains(target)) return;
            if (buttonRef.current?.contains(target)) return;
            setPanelOpen(false);
        };
        const handleKey = (e: KeyboardEvent) => {
            if (e.key !== 'Escape') return;
            e.preventDefault();
            e.stopImmediatePropagation();
            setPanelOpen(false);
            buttonRef.current?.focus();
        };
        const timer = window.setTimeout(() => document.addEventListener('mousedown', handleOutside), 0);
        document.addEventListener('keydown', handleKey);
        return () => {
            window.clearTimeout(timer);
            document.removeEventListener('mousedown', handleOutside);
            document.removeEventListener('keydown', handleKey);
        };
    }, [panelOpen]);

    const title = pressed
        ? '正在听，并看着前台窗口。再按一次 Skydive 停止。'
        : '点击打开 Skydive 面板；开启后，边说边操作当前窗口。';

    const fail = (err: unknown) => {
        setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
        setSkydiveHoldsMicrophone(false);
        const msg = errorText(err, '没能开启 Skydive');
        setToast(msg);
        setLastError(msg);
    };

    const arm = async () => {
        if (typeof SkydiveArm !== 'function') {
            fail('没能开启 Skydive');
            return;
        }
        setToast('');
        setLastError('');
        setPending('arm');
        setSkydive(prev => ({ ...prev, phase: 'arming', armed: false }));
        // The backend arm owns the ASR prerequisite: it re-enables the ASR
        // switch and provisions a missing model before the session starts,
        // so there is no frontend readiness pre-check here — one would
        // dead-end the arm with「语音识别还没准备好」while the backend could
        // have made it ready. The arming state above covers the wait and a
        // real failure carries its actionable reason.
        try {
            // Sync capture mode before arming so backend PTT polling and
            // frontend capture never desync after an app restart.
            try {
                const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
                const setMode = app ? app.SkydiveSetCaptureMode : undefined;
                if (typeof setMode === 'function') {
                    await Promise.resolve((setMode as (m: string) => unknown).call(app, captureMode));
                }
            } catch { /* best-effort */ }
            const key = (typeof getActiveSessionKey === 'function' ? getActiveSessionKey() : '') || 'desktop-user';
            const busy = typeof voiceInputBusy === 'function' ? voiceInputBusy() : false;
            const result = await SkydiveArm(key, busy);
            if (result && typeof result === 'object') {
                applyStatus(result);
            } else {
                setSkydive(prev => ({ ...prev, phase: 'on', armed: true }));
            }
        } catch (err) {
            fail(err);
        }
    };

    const disarm = async () => {
        setSkydiveHoldsMicrophone(false);
        if (typeof SkydiveDisarm !== 'function') {
            setSkydive(prev => ({ ...prev, phase: 'off', armed: false }));
            return;
        }
        setPending('disarm');
        setSkydive(prev => ({ ...prev, phase: 'arming', armed: false }));
        let timeoutId: number | undefined;
        try {
            const timeoutPromise = new Promise<'timeout'>((resolve) => {
                timeoutId = window.setTimeout(() => resolve('timeout'), 2500);
            });
            const result = await Promise.race([Promise.resolve(SkydiveDisarm()), timeoutPromise]);
            if (result !== 'timeout' && result && typeof result === 'object') {
                applyStatus(result);
            }
            // Guarantee the rail button settles to off even if applyStatus
            // skipped a duplicate/older seq payload or the backend call stalled.
            setSkydive(prev => (prev.phase === 'arming' ? { ...prev, phase: 'off', armed: false } : prev));
        } catch {
            setSkydive(prev => ({ ...prev, phase: 'on', armed: true }));
        } finally {
            if (timeoutId !== undefined) window.clearTimeout(timeoutId);
            setPending('');
        }
    };

    const grantConsentAndArm = () => {
        try {
            localStorage.setItem(CONSENT_KEY, 'yes');
        } catch {
            // A blocked store must not block the feature; the panel just asks
            // again next time.
        }
        setConsentGiven(true);
        void arm();
    };

    // Opening the panel starts warming the hidden work-card window, so the
    // arm click does not pay Wails window creation + the card bundle boot
    // (seconds of blank wait after the panel closes). Best-effort: a missing
    // binding (older bundle) or a failed prewarm still lets arm create it on
    // demand.
    const prewarmWorkWindow = () => {
        if (typeof SkydivePrewarmWorkWindow !== 'function') return;
        try {
            void Promise.resolve(SkydivePrewarmWorkWindow()).catch(() => {});
        } catch {
            // Prewarm is an optimization only; arming still owns creation.
        }
    };

    const onClick = () => {
        if (phase === 'arming') return;
        // One-click stop stays: an armed Skydive stops on the next press and
        // the panel opens on top to show the settled state.
        if (pressed) {
            setPanelOpen(true);
            void disarm();
            return;
        }
        if (!panelOpen) prewarmWorkWindow();
        setPanelOpen(open => !open);
    };

    const copy = skydivePanelCopy(phase);
    if (phase === 'arming' && pending === 'disarm') {
        copy.chip = '停止中…';
        copy.desc = '正在停止 Skydive…';
    }
    const primaryBusy = phase === 'arming';
    const showConsentCard = !consentGiven;

    // Panel-closed errors toast beside the rail (rendered below); while the
    // panel is open the error strip lives inside the card. A fatal failure is
    // the strip's job (it persists), so the transient strip steps aside when
    // both carry the same message.
    const renderError = () => {
        if (!toast) return null;
        if (lastError && toast === lastError && !pressed && phase !== 'arming') return null;
        const isSuccess = toast.startsWith('已');
        return (
            <div role={isSuccess ? 'status' : 'alert'} className={isSuccess ? 'skydive-panel__notice' : 'skydive-panel__error'}>
                {toast}
            </div>
        );
    };

    return (
        <>
            <button
                ref={buttonRef}
                type="button"
                className={'sidebar-item left-nav-item left-nav-item--skydive' + (pressed ? ' active' : '')}
                data-testid="sidebar-skydive-nav"
                data-state={phase}
                aria-label="Skydive"
                aria-pressed={pressed}
                aria-expanded={panelOpen && !pressed}
                aria-controls="skydive-rail-panel"
                aria-busy={phase === 'arming' || undefined}
                title={title}
                onClick={onClick}
            >
                <span className="sidebar-icon"><span className="bot-nav-icon-badge"><SkydiveMark /></span></span>
                <span className="bot-nav-label">Skydive</span>
            </button>
            {panelOpen && !pressed && (
                <div
                    ref={panelRef}
                    id="skydive-rail-panel"
                    role="dialog"
                    aria-label={showConsentCard ? '开启 Skydive' : 'Skydive'}
                    data-testid="skydive-rail-panel"
                    data-state={phase}
                    className="skydive-panel"
                    tabIndex={-1}
                    style={{
                        position: 'fixed',
                        left: `${panelPos?.left ?? SIDEBAR_NAV_RAIL_WIDTH}px`,
                        top: `${panelPos?.top ?? 0}px`,
                        transform: 'translateY(-50%)',
                        width: `${PANEL_WIDTH}px`,
                        visibility: panelPos ? 'visible' : 'hidden',
                        zIndex: Z.overlay,
                    }}
                >
                    <header className="skydive-panel__head skydive-panel__head--config">
                        <span className="skydive-panel__mark" aria-hidden="true"><SkydiveMark size={18} /></span>
                        <div className="skydive-panel__head-text">
                            <span className="skydive-panel__name">Skydive</span>
                            <span className="skydive-panel__sub">语音操控当前窗口</span>
                        </div>
                        <span className="skydive-panel__chip" data-state={phase}>{copy.chip}</span>
                    </header>
                    {showConsentCard ? (
                        <div className="skydive-panel__consent">
                            <div className="skydive-panel__consent-head">
                                <span className="skydive-panel__consent-icon" aria-hidden="true"><PanelLockIcon /></span>
                                开启前，先说清楚 Skydive 会做什么
                            </div>
                            <p>{CONSENT_COPY}</p>
                            <div className="skydive-panel__actions skydive-panel__actions--split">
                                <button type="button" className="skydive-panel__btn skydive-panel__btn--ghost" onClick={() => setPanelOpen(false)}>取消</button>
                                <button type="button" className="skydive-panel__btn skydive-panel__btn--cta" disabled={primaryBusy} onClick={grantConsentAndArm}>
                                    {primaryBusy ? '开启中…' : '同意并开启'}
                                </button>
                            </div>
                        </div>
                    ) : (
                        <>
                            {phase === 'arming' ? (
                                <div className="skydive-panel__arming" data-state={phase}>
                                    <span className="skydive-panel__spinner" aria-hidden="true" />
                                    <span>{copy.desc}</span>
                                </div>
                            ) : (
                                <ul className="skydive-panel__caps" aria-label="功能说明">
                                    <li><span className="skydive-panel__cap-icon" aria-hidden="true"><PanelMicIcon /></span>语音指令</li>
                                    <li><span className="skydive-panel__cap-icon" aria-hidden="true"><PanelWindowIcon /></span>感知前台窗口</li>
                                    <li><span className="skydive-panel__cap-icon" aria-hidden="true"><PanelShieldIcon /></span>不代填密码付款</li>
                                </ul>
                            )}

                            <div className="skydive-panel__body">
                                <section className="skydive-panel__group" aria-label="悬浮工作卡">
                                    <div className="skydive-panel__group-head">
                                        <span className="skydive-panel__group-title">悬浮工作卡</span>
                                    </div>
                                    <div className="skydive-panel__field" data-testid="skydive-work-position">
                                        <div className="skydive-panel__pos-grid" role="radiogroup" aria-label="工作卡位置">
                                            {WORK_POSITIONS.map(option => (
                                                <button
                                                    key={option.id}
                                                    type="button"
                                                    role="radio"
                                                    aria-checked={workPosition === option.id}
                                                    className={'skydive-panel__pos-btn' + (workPosition === option.id ? ' is-active' : '')}
                                                    onClick={() => setWorkPosition(option.id)}
                                                >
                                                    {option.label}
                                                </button>
                                            ))}
                                        </div>
                                    </div>
                                    <label className="skydive-panel__switch-row" data-testid="skydive-work-compact">
                                        <span className="skydive-panel__switch-text">迷你条（波形、状态与实时回显）</span>
                                        <input
                                            type="checkbox"
                                            className="skydive-panel__switch"
                                            checked={workCompact}
                                            onChange={event => setWorkCompact(event.target.checked)}
                                        />
                                    </label>
                                </section>

                                <section className="skydive-panel__group" aria-label="语音与收声">
                                    <div className="skydive-panel__group-head">
                                        <span className="skydive-panel__group-title">语音与收声</span>
                                    </div>
                                    <div className="skydive-panel__field" data-testid="skydive-capture-mode">
                                        <div className="skydive-panel__segmented" role="radiogroup" aria-label="收声模式">
                                            <button
                                                type="button"
                                                role="radio"
                                                aria-checked={captureMode === 'continuous'}
                                                className={'skydive-panel__seg-btn' + (captureMode === 'continuous' ? ' is-active' : '')}
                                                onClick={() => setCaptureMode('continuous')}
                                            >
                                                一直收声
                                            </button>
                                            <button
                                                type="button"
                                                role="radio"
                                                aria-checked={captureMode === 'ptt'}
                                                className={'skydive-panel__seg-btn' + (captureMode === 'ptt' ? ' is-active' : '')}
                                                onClick={() => setCaptureMode('ptt')}
                                            >
                                                按住说话 (右 Alt)
                                            </button>
                                        </div>
                                    </div>
                                    <div className="skydive-panel__calib" data-testid="skydive-voice-calibration">
                                        <div className="skydive-panel__calib-row">
                                            <div className="skydive-panel__calib-meta">
                                                <span className="skydive-panel__calib-label">声音与声纹</span>
                                                <span className={'skydive-panel__calib-badge' + (calibratingStage ? ' is-busy' : (voiceThreshold > 0 || voiceprintEnrolled ? ' is-ready' : ''))}>
                                                    {calibratingStage ? '校准中' : (voiceThreshold > 0 || voiceprintEnrolled ? '已校准' : '未校准')}
                                                </span>
                                            </div>
                                            <div className="skydive-panel__calib-actions">
                                                <button
                                                    type="button"
                                                    className="skydive-panel__btn skydive-panel__btn--sm"
                                                    disabled={!!calibratingStage}
                                                    onClick={() => void handleCalibrateVoice()}
                                                >
                                                    {calibratingStage
                                                        ? '校准中…'
                                                        : (voiceThreshold > 0 || voiceprintEnrolled ? '重新校准' : '开始校准')}
                                                </button>
                                                {!calibratingStage && (voiceThreshold > 0 || voiceprintEnrolled) && (
                                                    <button
                                                        type="button"
                                                        className="skydive-panel__btn skydive-panel__btn--sm skydive-panel__btn--ghost"
                                                        onClick={handleClearCalibration}
                                                    >
                                                        清除
                                                    </button>
                                                )}
                                            </div>
                                        </div>
                                        {calibratingStage ? (
                                            <p className="skydive-panel__calib-note is-active" aria-live="polite">
                                                {calibratingStage === 'ambient'
                                                    ? '正在采集环境底噪，请保持安静 1 秒…'
                                                    : calibratingStage === 'speak'
                                                        ? '请正常语速说：「打开计算器」…'
                                                        : '正在提取本地声纹特征…'}
                                            </p>
                                        ) : (calibrationNote || voiceThreshold > 0 || voiceprintEnrolled) ? (
                                            <p className="skydive-panel__calib-note">
                                                {calibrationNote || `已启用：${voiceThreshold > 0 ? `近场门限 ${voiceThreshold.toFixed(3)}` : ''}${voiceThreshold > 0 && voiceprintEnrolled ? ' · ' : ''}${voiceprintEnrolled ? '本地声纹验证' : ''}`}
                                            </p>
                                        ) : null}
                                    </div>
                                </section>

                                <section className="skydive-panel__group" data-testid="skydive-settings" aria-label="执行偏好">
                                    <div className="skydive-panel__group-head">
                                        <span className="skydive-panel__group-title">执行偏好</span>
                                        <button
                                            type="button"
                                            className="skydive-panel__text-btn"
                                            title="清除 Skydive 记住的操作习惯与上下文记忆"
                                            disabled={primaryBusy}
                                            onClick={resetSkydiveMemory}
                                        >
                                            重置记忆
                                        </button>
                                    </div>
                                    <div className="skydive-panel__grid-2">
                                        <div className="skydive-panel__setting-col">
                                            <label htmlFor="skydive-model-speed">模型速度</label>
                                            <select
                                                id="skydive-model-speed"
                                                value={modelSpeed}
                                                onChange={event => { const next = event.target.value as SkydiveModelSpeed; setModelSpeed(next); Promise.resolve().then(() => PatchConfigFields({ skydive_model_speed: next })).then(applyPatchedConfig).catch(() => { /* keep the optimistic value; the next load reconciles */ }); }}
                                            >
                                                {MODEL_SPEEDS.map(option => (
                                                    <option key={option.id} value={option.id}>{option.label}</option>
                                                ))}
                                            </select>
                                        </div>
                                        <div className="skydive-panel__setting-col">
                                            <label htmlFor="skydive-mouse-speed">鼠标速度</label>
                                            <select
                                                id="skydive-mouse-speed"
                                                value={mouseSpeed}
                                                onChange={event => { const next = event.target.value as SkydiveMouseSpeed; setMouseSpeed(next); Promise.resolve().then(() => PatchConfigFields({ skydive_mouse_speed: next })).then(applyPatchedConfig).catch(() => { /* keep the optimistic value; the next load reconciles */ }); }}
                                            >
                                                {MOUSE_SPEEDS.map(option => (
                                                    <option key={option.id} value={option.id}>{option.label}</option>
                                                ))}
                                            </select>
                                        </div>
                                    </div>
                                    <div className="skydive-panel__setting-col">
                                        <label htmlFor="skydive-custom-instructions">自定义指令</label>
                                        <textarea
                                            id="skydive-custom-instructions"
                                            rows={2}
                                            value={customInstructions}
                                            onChange={event => setCustomInstructions(event.target.value)}
                                            onBlur={() => {
                                                if (customInstructions !== customInstructionsCommitted) Promise.resolve().then(() => PatchConfigFields({ skydive_custom_instructions: customInstructions })).then(applyPatchedConfig).catch(() => { /* keep the optimistic value; the next load reconciles */ });
                                            }}
                                            placeholder="例如：优先用菜单，不要用快捷键"
                                        />
                                    </div>
                                </section>
                            </div>

                            <div className="skydive-panel__footer">
                                <button type="button" className="skydive-panel__btn skydive-panel__btn--cta skydive-panel__btn--block" disabled={primaryBusy || !!calibratingStage} onClick={() => void arm()}>
                                    {primaryBusy ? (pending === 'disarm' ? '停止中…' : '开启中…') : '开启 Skydive'}
                                </button>
                                <p className="skydive-panel__foot">
                                    <span className="skydive-panel__foot-icon" aria-hidden="true"><PanelLockIcon /></span>
                                    画面与窗口文本只发给你配置的模型服务
                                </p>
                            </div>
                            <SkydiveDiagnosticsPanel />
                        </>
                    )}
                    {renderError()}
                    {phase !== 'arming' && lastError && (
                        <div role="alert" className="skydive-panel__error" data-testid="skydive-panel-last-error">
                            {lastError}
                        </div>
                    )}
                </div>
            )}
            {!panelOpen && toast && (
                <div
                    role="alert"
                    className="skydive-rail-toast"
                    style={{
                        position: 'fixed',
                        left: `${toastPos?.left ?? SIDEBAR_NAV_RAIL_WIDTH + 6}px`,
                        top: `${toastPos?.top ?? 0}px`,
                        visibility: toastPos ? 'visible' : 'hidden',
                        zIndex: Z.overlay,
                    }}
                >
                    {toast}
                </div>
            )}
        </>
    );
}
