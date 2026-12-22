import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { SkydiveStatus } from '../../../wailsjs/go/main/App';
import {
    UI_APPEARANCE_EVENT,
    applyDocumentThemeAttributes,
    fetchUIAppearance,
    parseUIAppearance,
    writeLocalUIAppearance,
    type UIAppearanceChoice,
} from '../ai/uiAppearanceSync';
import {
    reduceSkydiveStatus,
    SKYDIVE_INITIAL_STATE,
    type SkydiveState,
    type SkydiveStatusPayload,
} from '../layout/skydiveStatus';
import { appendSkydiveWaveLevel, SkydiveWaveform } from '../layout/SkydiveWaveform';
import { SkydiveMark } from '../layout/SidebarNavIcons';
import { startSkydivePartialCapture } from '../ai/skydivePartialClock';

const WAVE_LEVEL_MIN_INTERVAL_MS = 80;

type SkydiveWorkMicBinding = (...args: unknown[]) => unknown;

/** Optional binding lookup through the wails3 window.go service proxy: older
 *  hosts or partial test mocks without the work-mic methods simply fall back
 *  to the rail's capture in the main window. */
function skydiveWorkMicBinding(name: string): SkydiveWorkMicBinding | null {
    try {
        const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
        const fn = app ? app[name] : undefined;
        return typeof fn === 'function' ? (fn as SkydiveWorkMicBinding).bind(app) : null;
    } catch {
        return null;
    }
}

function releaseSkydiveWorkMicToken(token: number) {
    if (token <= 0) return;
    const release = skydiveWorkMicBinding('SkydiveReleaseWorkCardMic');
    if (!release) return;
    try {
        void Promise.resolve(release(token)).catch(() => {});
    } catch { /* host unavailable */ }
}

function skydiveWorkMicErrorText(err: unknown): string {
    const text = err instanceof Error ? err.message : String(err || '');
    return text.trim() || '麦克风不可用，Skydive 已关闭';
}

/** The mini-bar's trace is a slimmer window of the same ring: 16 bars fill
 *  the 72px wave column without turning to mush at 2px per bar. */
const SKYDIVE_MINI_WAVE_BARS = 16;

/** Panel-internal copy, mirroring the rail panel's chip states. The work
 *  card has no idle/consent states: it exists only while Skydive works. */
function skydiveWorkCopy(phase: SkydiveState['phase']): { chip: string; desc: string } {
    switch (phase) {
        case 'arming':
            return { chip: '开启中…', desc: '正在准备语音识别和窗口观察，马上就好。' };
        case 'on':
            return { chip: '聆听中', desc: '试试说：「把这份表格另存到桌面」' };
        case 'acting':
            return { chip: '执行中', desc: '正在按你刚才说的指令操作前台窗口，完成后自动回到聆听。' };
        default:
            return { chip: '未开启', desc: '' };
    }
}

/** The always-on-top Skydive work card. It runs in its own frameless window
 *  (boot flag `__MACLAW_SKYDIVE_WORK__`) placed per the G3 mode while the main
 *  window is hidden for the work session, so
 *  the operator keeps the heard text and the action caption visible while
 *  Skydive operates ANOTHER app's window.
 *
 *  The card is a pure HUD: the window is WS_EX_TRANSPARENT click-through
 *  (the same contract as the skydive circle), so it never eats a click
 *  aimed at the app below it. It renders NO interactive controls; stopping
 *  lives in the voice stop phrase and the global stop chord. While shown, the
 *  card owns the microphone capture so the MaClaw main window can stay hidden
 *  for the whole work session without suspending a hidden WebView's audio or
 *  timers. Until the card claims and reports live audio, the rail captures. */
export default function SkydiveWorkWindow() {
    const [skydive, setSkydive] = useState<SkydiveState>(SKYDIVE_INITIAL_STATE);
    const [pendingConfirmTick, setPendingConfirmTick] = useState(0);
    const [partial, setPartial] = useState('');
    const [caption, setCaption] = useState('');
    const [levels, setLevels] = useState<number[]>([]);
    const [captureError, setCaptureError] = useState('');
    const lastLevelAtRef = useRef(0);
    const lastStatusSeqRef = useRef(-1);
    const lastUtteranceRef = useRef('');
    const phase = skydive.phase;
    const pressed = phase === 'on' || phase === 'acting';
    const captureActive = pressed && skydive.workCardShown;

    const applyStatus = useCallback((payload: unknown) => {
        if (!payload || typeof payload !== 'object') return;
        const status = payload as SkydiveStatusPayload;
        // The reducer already ignores an older seq for the phase state; the
        // transcript seeding below must obey the same order or the initial
        // `SkydiveStatus()` fetch (or a replayed event) could overwrite a
        // fresher `skydive:partial` with a stale sentence.
        const seq = typeof status.seq === 'number' && Number.isFinite(status.seq) ? status.seq : null;
        if (seq !== null && seq <= lastStatusSeqRef.current) return;
        if (seq !== null) lastStatusSeqRef.current = seq;
        setSkydive(prev => reduceSkydiveStatus(prev, status));
        // The freshest heard text from the status seeds the line — the
        // card mounts mid-listening and must not start blank. A listening
        // status that empties the utterance clears the transcript AND the
        // caption: cancel-mark / pause reset the sentence in the pipeline
        // and bump the status, and the merged interface keeps the old rail
        // panel's cancel-mark behaviour (was cleared there by
        // onPartial('')/onCancelMark). An off-status never seeds: it would
        // repaint a stale sentence from the previous session for one frame.
        if (status.phase === 'on' && typeof status.utterance === 'string') {
            const nextUtterance = status.utterance.trim();
            setPartial(nextUtterance);
            if (!nextUtterance && lastUtteranceRef.current) setCaption('');
            lastUtteranceRef.current = nextUtterance;
        }
    }, []);

    // The card window persists across sessions (HideOnClose, created once per
    // app run), so it must follow theme changes made in the main window
    // mid-session — the same live sync the file companion gets from
    // useCompanionAppearanceState, minus the theme objects this HUD does not
    // consume. The backend watches ui-appearance.json and emits
    // ui-appearance:changed to every window; the boot-time stamp in main.tsx
    // reads only localStorage, so one authoritative fetch on mount also
    // self-heals a mirror a crash could have left stale.
    useEffect(() => {
        let cancelled = false;
        let eventApplied = false;
        const commit = (next: UIAppearanceChoice) => {
            writeLocalUIAppearance(next);
            applyDocumentThemeAttributes(next);
        };
        let offAppearance: (() => void) | undefined;
        if (typeof EventsOn === 'function') {
            const cancel = EventsOn(UI_APPEARANCE_EVENT, (payload: unknown) => {
                const next = parseUIAppearance(payload);
                if (!next) return;
                eventApplied = true;
                commit(next);
            });
            if (typeof cancel === 'function') offAppearance = cancel;
        }
        void fetchUIAppearance().then((next) => {
            if (cancelled || eventApplied || !next) return;
            commit(next);
        });
        return () => {
            cancelled = true;
            offAppearance?.();
        };
    }, []);

    useEffect(() => {
        let offInitial: (() => void) | undefined;
        let offPartial: (() => void) | undefined;
        let offLevels: (() => void) | undefined;
        let offTokens: (() => void) | undefined;
        let stop = false;
        if (typeof EventsOn === 'function') {
            const offStatus = EventsOn('skydive:status', (payload: unknown) => applyStatus(payload));
            if (typeof offStatus === 'function') offInitial = offStatus;
            const cancelPartial = EventsOn('skydive:partial', (payload: unknown) => {
                if (!payload || typeof payload !== 'object') return;
                const text = (payload as { text?: unknown }).text;
                if (typeof text === 'string' && text.trim()) {
                    const next = text.trim();
                    setPartial(next);
                    lastUtteranceRef.current = next;
                }
            });
            if (typeof cancelPartial === 'function') offPartial = cancelPartial;
            const cancelLevels = EventsOn('skydive:levels', (rms: unknown) => {
                if (typeof rms !== 'number' || !Number.isFinite(rms)) return;
                const now = Date.now();
                if (now - lastLevelAtRef.current < WAVE_LEVEL_MIN_INTERVAL_MS) return;
                lastLevelAtRef.current = now;
                setLevels(prev => appendSkydiveWaveLevel(prev, rms));
            });
            if (typeof cancelLevels === 'function') offLevels = cancelLevels;
            // Action captions ride the skydive- request lane, exactly like
            // the rail panel's subtitle.
            const cancelTokens = EventsOn('ai-assistant-token', (payload: unknown) => {
                if (!payload || typeof payload !== 'object') return;
                const ev = payload as { request_id?: string; text?: string };
                if (typeof ev.request_id !== 'string' || !ev.request_id.startsWith('skydive-')) return;
                const text = typeof ev.text === 'string' ? ev.text.trim() : '';
                if (text) setCaption(text);
            });
            if (typeof cancelTokens === 'function') offTokens = cancelTokens;
        }
        if (typeof SkydiveStatus === 'function') {
            void Promise.resolve(SkydiveStatus()).then(status => {
                if (!stop) applyStatus(status);
            }).catch(() => {});
        }
        return () => {
            stop = true;
            offInitial?.();
            offPartial?.();
            offLevels?.();
            offTokens?.();
        };
    }, [applyStatus]);

    // The live transcript belongs to the listening phase only — the same
    // contract as the rail panel. The caption survives on→acting (the
    // decision runs while acting) and clears when Skydive stops.
    useEffect(() => {
        if (phase !== 'on') setPartial('');
        if (phase !== 'on' && phase !== 'acting') {
            setLevels([]);
            setCaption('');
        }
    }, [phase]);
    // Work-card microphone ownership. Claim FIRST (which stops the rail's
    // capture via mic_owner='work_card'), then open the card's own stream.
    // Only an onReady graph report tells the backend to hide the main window;
    // if the card fails to start, releasing the token hands capture back to
    // the rail and restores the main window.
    useEffect(() => {
        if (!captureActive) {
            setCaptureError('');
            return;
        }
        const claim = skydiveWorkMicBinding('SkydiveClaimWorkCardMic');
        if (!claim) return;
        let cancelled = false;
        let claimToken = 0;
        let cleanupCapture: (() => void) | undefined;
        let fatalReported = false;
        const reportFatal = (err: unknown) => {
            if (fatalReported) return;
            fatalReported = true;
            const msg = skydiveWorkMicErrorText(err);
            if (!cancelled) setCaptureError(msg);
            const fail = skydiveWorkMicBinding('SkydiveWorkCardMicFailed');
            if (fail) {
                try { void Promise.resolve(fail(msg)).catch(() => {}); } catch { /* host unavailable */ }
            } else {
                // Older host without the reason-preserving binding: still
                // disarm rather than leaving an armed session with no mic.
                const disarm = skydiveWorkMicBinding('SkydiveDisarm');
                if (disarm) {
                    try { void Promise.resolve(disarm()).catch(() => releaseSkydiveWorkMicToken(claimToken)); } catch { releaseSkydiveWorkMicToken(claimToken); }
                } else {
                    releaseSkydiveWorkMicToken(claimToken);
                }
            }
        };
        void Promise.resolve(claim()).then(rawToken => {
            const token = typeof rawToken === 'number' && Number.isFinite(rawToken)
                ? rawToken : Number(rawToken) || 0;
            if (cancelled) {
                releaseSkydiveWorkMicToken(token);
                return;
            }
            if (token <= 0) return;
            claimToken = token;
            try {
                cleanupCapture = startSkydivePartialCapture({
                    onLevel: (rms) => {
                        const now = Date.now();
                        if (now - lastLevelAtRef.current < WAVE_LEVEL_MIN_INTERVAL_MS) return;
                        lastLevelAtRef.current = now;
                        setLevels(prev => appendSkydiveWaveLevel(prev, rms));
                    },
                    onPartial: (text) => {
                        const next = text.trim();
                        if (!next) return;
                        setPartial(next);
                        lastUtteranceRef.current = next;
                        setCaptureError('');
                    },
                    onCancelMark: () => {
                        setPartial('');
                        setCaption('');
                        lastUtteranceRef.current = '';
                    },
                    onError: (err) => {
                        const msg = skydiveWorkMicErrorText(err);
                        if (/skydive is off/i.test(msg)) return;
                        setCaptureError(msg);
                    },
                    onFatal: reportFatal,
                    onReady: () => {
                        if (cancelled) return;
                        setCaptureError('');
                        const live = skydiveWorkMicBinding('SkydiveWorkCardMicLive');
                        if (live) {
                            try { void Promise.resolve(live(token)).catch(() => {}); } catch { /* host unavailable */ }
                        }
                    },
                });
            } catch (err) {
                reportFatal(err);
            }
        }).catch(() => {});
        return () => {
            cancelled = true;
            cleanupCapture?.();
            releaseSkydiveWorkMicToken(claimToken);
        };
    }, [captureActive]);

    // A pending-confirm row must never linger past the session: the status
    // bump on disarm clears pendingConfirm through the reducer, but guard
    // the local tick state too.
    useEffect(() => {
        if (!pressed) setPendingConfirmTick(0);
    }, [pressed]);

    const pendingConfirm = skydive.pendingConfirm;
    useEffect(() => {
        if (!pendingConfirm) return;
        const id = window.setInterval(() => setPendingConfirmTick(tick => tick + 1), 250);
        return () => window.clearInterval(id);
    }, [pendingConfirm]);
    void pendingConfirmTick;

    const copy = skydiveWorkCopy(phase);

    // G5 mini-bar: waveform + status rail + ONE live line, at 380x64. The
    // compact fold keeps the operator informed instead of blind: the live
    // line carries the heard sentence while listening, the streamed action
    // caption while acting, and the parked-confirm summary (amber, the full
    // card's needs-action lane) or the painting notice when either is live —
    // those two must not be invisible just because the card is small. The
    // line ellipsizes; the tail a cut would take (how to confirm) is last.
    if (skydive.workCardCompact && pressed) {
        const confirmSeconds = pendingConfirm?.expires_at
            ? Math.max(0, Math.ceil(pendingConfirm.expires_at * 1000 - Date.now()) / 1000).toFixed(0)
            : '';
        let miniText: string;
        let miniTone: 'normal' | 'confirm' | 'painting' = 'normal';
        if (captureError) {
            miniText = captureError;
            miniTone = 'confirm';
        } else if (pendingConfirm) {
            // The amber chip already says 待确认 + countdown; the live line
            // spends its ~20 visible runes on WHAT is parked and HOW to
            // answer, so an ellipsis never eats the response phrase.
            miniText = `${pendingConfirm.summary || pendingConfirm.tool || '这个操作'} · 说「确认」或「算了」取消`;
            miniTone = 'confirm';
        } else if (skydive.painting) {
            miniText = '绘画模式：已暂停派发，Esc 退出后恢复';
            miniTone = 'painting';
        } else if (phase === 'acting') {
            miniText = caption || copy.desc;
        } else {
            miniText = partial || '…';
        }
        const stopHint = skydive.stopShortcutAvailable
            ? `说「停止」 · ${skydive.stopShortcutChord || 'Ctrl+Shift+M'}`
            : '说「停止」或回侧栏关闭';
        return (
            <div className="skydive-work skydive-work--compact" data-state={phase}>
                <div className="skydive-panel skydive-work__card skydive-work__card--compact" data-testid="skydive-work-card-compact" tabIndex={-1}>
                    <div className="skydive-work__mini-wave" aria-hidden="true">
                        <SkydiveWaveform levels={levels} bars={SKYDIVE_MINI_WAVE_BARS} />
                    </div>
                    <div className="skydive-work__mini-body">
                        <div className="skydive-work__mini-rail">
                            <span className="skydive-panel__chip" data-state={phase} data-confirm={pendingConfirm ? 'true' : undefined}>
                                {pendingConfirm ? `待确认${confirmSeconds ? ` ${confirmSeconds}s` : ''}` : copy.chip}
                            </span>
                            <span className="skydive-work__compact-hint" data-testid="skydive-work-compact-hint">{stopHint}</span>
                        </div>
                        <p className="skydive-work__mini-text" data-testid="skydive-work-compact-text" data-tone={miniTone}>{miniText}</p>
                    </div>
                </div>
            </div>
        );
    }

    return (
        <div className="skydive-work" data-state={phase}>
            <div className="skydive-panel skydive-work__card" data-testid="skydive-work-card" tabIndex={-1}>
                <header className="skydive-panel__head">
                    <span className="skydive-panel__mark" aria-hidden="true"><SkydiveMark size={20} /></span>
                    <span className="skydive-panel__name">Skydive</span>
                    <span className="skydive-panel__chip" data-state={phase}>{copy.chip}</span>
                </header>
                <div className="skydive-panel__stage" data-state={phase}>
                    {pressed ? (
                        <>
                            <SkydiveWaveform levels={levels} />
                            <p className="skydive-panel__partial" data-testid="skydive-work-partial" data-state={phase}>
                                {phase === 'on' && <span className="skydive-panel__partial-label">你说的：</span>}
                                {phase === 'on' ? (partial || '…') : copy.desc}
                            </p>
                            {!skydive.stopShortcutAvailable && pressed && (
                                <p className="skydive-panel__confirm" data-testid="skydive-work-stop-shortcut-unavailable" role="status">
                                    停止快捷键 {skydive.stopShortcutChord || 'Ctrl+Shift+M'} 注册失败，可用语音「停止」或从托盘恢复主窗口关闭
                                </p>
                            )}
                            {captureError && (
                                <p className="skydive-panel__confirm skydive-work__capture-error" data-testid="skydive-work-capture-error" role="status">
                                    {captureError}
                                </p>
                            )}
                            {pendingConfirm && (
                                <p className="skydive-panel__confirm" data-testid="skydive-work-pending-confirm" role="status">
                                    等待确认：{pendingConfirm.summary || pendingConfirm.tool || '这个操作'}
                                    {pendingConfirm.expires_at ? <> · 还有 {Math.max(0, Math.ceil(pendingConfirm.expires_at * 1000 - Date.now()) / 1000).toFixed(0)} 秒过期，说「确认」放行或「算了」取消</> : ' · 说「确认」放行或「算了」取消'}
                                </p>
                            )}
                            {skydive.painting && (
                                <p className="skydive-panel__confirm" data-testid="skydive-work-painting" role="status">
                                    绘画模式：已暂停派发，Esc 退出后恢复
                                </p>
                            )}
                            {caption && (
                                <p className="skydive-panel__caption" data-testid="skydive-work-caption">
                                    {caption}
                                </p>
                            )}
                        </>
                    ) : (
                        <div className="skydive-panel__loading">
                            <span className="skydive-panel__spinner" aria-hidden="true" />
                            {copy.desc || 'Skydive 已停止，可以关闭这个窗口。'}
                        </div>
                    )}
                </div>
                {pressed && (
                    <p className="skydive-work__hint" data-testid="skydive-work-hint">
                        {skydive.stopShortcutAvailable
                            ? `说「停止」或按 ${skydive.stopShortcutChord || 'Ctrl+Shift+M'} 停止`
                            : '说「停止」即可停止 · 也可从托盘恢复主窗口关闭'}
                    </p>
                )}
            </div>
        </div>
    );
}
