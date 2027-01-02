import { useCallback, useEffect, useRef, useState } from 'react';
import { EventsOn } from '../../../wailsjs/runtime';
import { SkydiveDisarm, SkydiveStatus } from '../../../wailsjs/go/main/App';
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

const WAVE_LEVEL_MIN_INTERVAL_MS = 80;

/** Esc stops the session only when this card window itself has keyboard focus
 *  (the card is normally click-through/NOACTIVATE, so the always-available
 *  gesture is the global stop chord printed on the card). Never bind Esc
 *  globally: the operated app needs Esc for its own menus and dialogs. */
function moveSkydiveWorkCardBy(dx: number, dy: number) {
    if (dx === 0 && dy === 0) return;
    try {
        const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
        const move = app ? app.SkydiveMoveWorkCard : undefined;
        if (typeof move === 'function') {
            void Promise.resolve((move as (x: number, y: number) => unknown).call(app, dx, dy)).catch(() => {});
        }
    } catch { /* host unavailable */ }
}

const SKYDIVE_DISARM_TIMEOUT_MS = 2500;

function stopSkydiveFromWorkCard(
    chordHint: string,
    onError: (short: string, detail: string) => void,
) {
    let settled = false;
    const timer = window.setTimeout(() => {
        if (settled) return;
        settled = true;
        console.error(`[skydive-work] SkydiveDisarm timed out after ${SKYDIVE_DISARM_TIMEOUT_MS}ms`);
        onError('停止失败', `停止响应超时（${chordHint}）`);
    }, SKYDIVE_DISARM_TIMEOUT_MS);
    const finish = () => {
        settled = true;
        window.clearTimeout(timer);
    };
    try {
        const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
        const winDisarm = app ? app.SkydiveDisarm : undefined;
        const disarm = typeof winDisarm === 'function'
            ? () => (winDisarm as (...args: unknown[]) => unknown).call(app)
            : (typeof SkydiveDisarm === 'function' ? () => SkydiveDisarm() : null);
        if (!disarm) {
            finish();
            console.error('[skydive-work] SkydiveDisarm binding unavailable');
            onError('停止失败', `停止接口不可用，${chordHint}`);
            return;
        }
        void Promise.resolve(disarm()).then(
            () => finish(),
            (err: unknown) => {
                if (settled) return;
                finish();
                const msg = err instanceof Error ? err.message : String(err ?? '');
                console.error('[skydive-work] SkydiveDisarm failed:', err);
                onError('停止失败', msg ? `${msg}（${chordHint}）` : chordHint);
            },
        );
    } catch (err: unknown) {
        if (settled) return;
        finish();
        const msg = err instanceof Error ? err.message : String(err ?? '');
        console.error('[skydive-work] SkydiveDisarm threw:', err);
        onError('停止失败', msg ? `${msg}（${chordHint}）` : chordHint);
    }
    return () => finish();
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
 *  the operator keeps the heard text, action caption, and system errors visible
 *  while Skydive operates ANOTHER app's window.
 *
 *  The card is WS_EX_NOACTIVATE (never steals keyboard focus from the operated
 *  app) and supports both pointer drag-to-move and a mouse-clickable Stop
 *  button alongside the voice stop phrase, the global stop chord, and local
 *  Esc when focused. The microphone stays with the rail in the main window:
 *  HideKeepRendering hides the main window's top-level HWND without hiding its
 *  WebView controller, so capture timers/audio are never throttled. Levels
 *  arrive on `skydive:levels` and heard text on `skydive:partial`. */
export default function SkydiveWorkWindow() {
    const [skydive, setSkydive] = useState<SkydiveState>(SKYDIVE_INITIAL_STATE);
    const [pendingConfirmTick, setPendingConfirmTick] = useState(0);
    const [partial, setPartial] = useState('');
    const [caption, setCaption] = useState('');
    const [levels, setLevels] = useState<number[]>([]);
    const [pttActive, setPttActive] = useState(false);
    const [stopError, setStopError] = useState<{ short: string; detail: string } | null>(null);
    const lastLevelAtRef = useRef(0);
    const lastStatusSeqRef = useRef(-1);
    const lastUtteranceRef = useRef('');
    const dragRef = useRef<{ pointerId: number; lastX: number; lastY: number; pendingDx: number; pendingDy: number; rafId: number } | null>(null);
    const [dragging, setDragging] = useState(false);

    const flushPendingDrag = useCallback(() => {
        const state = dragRef.current;
        if (!state) return;
        state.rafId = 0;
        const dx = Math.round(state.pendingDx);
        const dy = Math.round(state.pendingDy);
        state.pendingDx = 0;
        state.pendingDy = 0;
        if (dx !== 0 || dy !== 0) {
            moveSkydiveWorkCardBy(dx, dy);
        }
    }, []);

    const onCardPointerDown = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
        if (e.button !== 0) return;
        dragRef.current = { pointerId: e.pointerId, lastX: e.screenX, lastY: e.screenY, pendingDx: 0, pendingDy: 0, rafId: 0 };
        setDragging(true);
        try {
            e.currentTarget.setPointerCapture(e.pointerId);
        } catch { /* jsdom or unsupported */ }
    }, []);

    const onCardPointerMove = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
        const state = dragRef.current;
        if (!state || state.pointerId !== e.pointerId) return;
        // SkydiveMoveWorkCard multiplies DIPs by the monitor scale on Go side.
        const dx = e.screenX - state.lastX;
        const dy = e.screenY - state.lastY;
        if (dx === 0 && dy === 0) return;
        state.lastX = e.screenX;
        state.lastY = e.screenY;
        state.pendingDx += dx;
        state.pendingDy += dy;
        if (state.rafId === 0) {
            if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
                state.rafId = window.requestAnimationFrame(flushPendingDrag);
            } else {
                flushPendingDrag();
            }
        }
    }, [flushPendingDrag]);

    const endCardDrag = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
        const state = dragRef.current;
        if (!state || state.pointerId !== e.pointerId) return;
        if (state.rafId !== 0 && typeof window !== 'undefined' && typeof window.cancelAnimationFrame === 'function') {
            window.cancelAnimationFrame(state.rafId);
        }
        flushPendingDrag();
        dragRef.current = null;
        setDragging(false);
        try {
            if (e.currentTarget.hasPointerCapture?.(e.pointerId)) {
                e.currentTarget.releasePointerCapture(e.pointerId);
            }
        } catch { /* ignore */ }
    }, [flushPendingDrag]);

    useEffect(() => () => {
        const state = dragRef.current;
        if (state && state.rafId !== 0 && typeof window !== 'undefined' && typeof window.cancelAnimationFrame === 'function') {
            window.cancelAnimationFrame(state.rafId);
            state.rafId = 0;
        }
        dragRef.current = null;
    }, []);
    const phase = skydive.phase;
    const pressed = phase === 'on' || phase === 'acting';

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
            // Keep the completion summary caption visible when a round finishes
            // ("done"), only clearing it on cancel-mark / pause resets.
            if (!nextUtterance && lastUtteranceRef.current && status.reason !== 'done') setCaption('');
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
        let offPtt: (() => void) | undefined;
        let stop = false;
        if (typeof EventsOn === 'function') {
            const offStatus = EventsOn('skydive:status', (payload: unknown) => applyStatus(payload));
            if (typeof offStatus === 'function') offInitial = offStatus;
            const cancelPtt = EventsOn('skydive:ptt', (payload: unknown) => {
                if (!payload || typeof payload !== 'object') return;
                setPttActive((payload as { active?: unknown }).active === true);
            });
            if (typeof cancelPtt === 'function') offPtt = cancelPtt;
            const cancelPartial = EventsOn('skydive:partial', (payload: unknown) => {
                if (!payload || typeof payload !== 'object') return;
                const text = (payload as { text?: unknown }).text;
                if (typeof text === 'string' && text.trim()) {
                    const next = text.trim();
                    if (next !== lastUtteranceRef.current) {
                        setCaption('');
                    }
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
            offPtt?.();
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

    const stopTimeoutCleanupRef = useRef<(() => void) | null>(null);
    useEffect(() => () => {
        stopTimeoutCleanupRef.current?.();
        stopTimeoutCleanupRef.current = null;
    }, []);
    const stopChordHint = skydive.stopShortcutAvailable
        ? `请按 ${skydive.stopShortcutChord || 'Ctrl+Shift+M'} 或从托盘退出`
        : '请说「停止」或从托盘退出';
    const handleStopClick = useCallback(() => {
        setStopError(null);
        stopTimeoutCleanupRef.current?.();
        stopTimeoutCleanupRef.current = stopSkydiveFromWorkCard(
            stopChordHint,
            (short, detail) => setStopError({ short, detail }),
        ) ?? null;
    }, [stopChordHint]);

    // Local Esc works whenever the card window has focus; the global stop
    // chord printed on the card covers the normal click-through/no-focus state.
    useEffect(() => {
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || event.repeat) return;
            event.preventDefault();
            handleStopClick();
        };
        window.addEventListener('keydown', onKeyDown);
        return () => window.removeEventListener('keydown', onKeyDown);
    }, [handleStopClick]);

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

    useEffect(() => {
        if (!pressed && stopError) setStopError(null);
    }, [pressed, stopError]);
    const effectiveError = stopError?.short || skydive.lastError;
    const effectiveErrorDetail = stopError ? stopError.detail : skydive.lastErrorDetail;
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
        let miniTone: 'normal' | 'confirm' | 'painting' | 'error' = 'normal';
        if (pendingConfirm) {
            // The amber chip already says 待确认 + countdown; the live line
            // spends its ~20 visible runes on WHAT is parked and HOW to
            // answer, so an ellipsis never eats the response phrase.
            miniText = `${pendingConfirm.summary || pendingConfirm.tool || '这个操作'} · 说「确认」或「算了」取消`;
            miniTone = 'confirm';
        } else if (effectiveError) {
            miniText = effectiveError;
            miniTone = 'error';
        } else if (skydive.painting) {
            miniText = '绘画模式：已暂停派发，Esc 退出后恢复';
            miniTone = 'painting';
        } else if (phase === 'acting') {
            miniText = caption || copy.desc;
        } else {
            miniText = caption || partial || '…';
        }
        const stopHint = skydive.stopShortcutAvailable
            ? `说「停止」 · ${skydive.stopShortcutChord || 'Ctrl+Shift+M'}`
            : '说「停止」或托盘恢复关闭';
        const showErrorChip = !pendingConfirm && Boolean(effectiveError);
        return (
            <div className="skydive-work skydive-work--compact" data-state={phase}>
                <div
                    className="skydive-panel skydive-work__card skydive-work__card--compact"
                    data-testid="skydive-work-card-compact"
                    tabIndex={-1}
                    style={{ cursor: dragging ? 'grabbing' : 'grab', userSelect: 'none' }}
                    onPointerDown={onCardPointerDown}
                    onPointerMove={onCardPointerMove}
                    onPointerUp={endCardDrag}
                    onPointerCancel={endCardDrag}
                >
                    <div className="skydive-work__mini-wave" aria-hidden="true">
                        <SkydiveWaveform levels={levels} bars={SKYDIVE_MINI_WAVE_BARS} />
                    </div>
                    <div className="skydive-work__mini-body">
                        <div className="skydive-work__mini-rail">
                            <span
                                className="skydive-panel__chip"
                                data-state={phase}
                                data-confirm={pendingConfirm ? 'true' : undefined}
                                data-error={showErrorChip ? 'true' : undefined}
                            >
                                {pendingConfirm
                                    ? `待确认${confirmSeconds ? ` ${confirmSeconds}s` : ''}`
                                    : (showErrorChip ? '异常' : copy.chip)}
                            </span>
                            <span className="skydive-work__compact-hint" data-testid="skydive-work-compact-hint">{stopHint}</span>
                        </div>
                        <p
                            className="skydive-work__mini-text"
                            data-testid="skydive-work-compact-text"
                            data-tone={miniTone}
                            role={miniTone === 'error' ? 'alert' : undefined}
                            title={miniTone === 'error' ? (effectiveErrorDetail || effectiveError) : undefined}
                        >
                            {miniText}
                        </p>
                    </div>
                    <button
                        type="button"
                        className="skydive-work__stop-btn skydive-work__stop-btn--compact"
                        data-testid="skydive-work-stop-btn"
                        aria-label="停止 Skydive"
                        title="停止 Skydive"
                        onPointerDown={(e) => e.stopPropagation()}
                        onClick={(e) => {
                            e.stopPropagation();
                            handleStopClick();
                        }}
                    >
                        <span className="skydive-work__stop-icon" aria-hidden="true" />
                        <span>停止</span>
                    </button>
                </div>
            </div>
        );
    }

    return (
        <div className="skydive-work" data-state={phase}>
            <div
                className="skydive-panel skydive-work__card"
                data-testid="skydive-work-card"
                tabIndex={-1}
                style={{ cursor: dragging ? 'grabbing' : 'grab', userSelect: 'none' }}
                onPointerDown={onCardPointerDown}
                onPointerMove={onCardPointerMove}
                onPointerUp={endCardDrag}
                onPointerCancel={endCardDrag}
            >
                <header className="skydive-panel__head">
                    <span className="skydive-panel__mark" aria-hidden="true"><SkydiveMark size={20} /></span>
                    <span className="skydive-panel__name">Skydive</span>
                    <span
                        className="skydive-panel__chip"
                        data-state={phase}
                        data-error={pressed && effectiveError ? 'true' : undefined}
                    >
                        {pressed && effectiveError ? '异常' : copy.chip}
                    </span>
                    {pressed && (
                        <button
                            type="button"
                            className="skydive-work__stop-btn"
                            data-testid="skydive-work-stop-btn"
                            aria-label="停止 Skydive"
                            title="停止 Skydive"
                            onPointerDown={(e) => e.stopPropagation()}
                            onClick={(e) => {
                                e.stopPropagation();
                                handleStopClick();
                            }}
                        >
                            <span className="skydive-work__stop-icon" aria-hidden="true" />
                            <span>停止</span>
                        </button>
                    )}
                </header>
                <div className="skydive-panel__stage" data-state={phase}>
                    {pressed ? (
                        <>
                            <SkydiveWaveform levels={levels} />
                            <p className="skydive-panel__partial" data-testid="skydive-work-partial" data-state={phase}>
                                {phase === 'on' && <span className="skydive-panel__partial-label">你说的：</span>}
                                {phase === 'on'
                                    ? (partial || (skydive.captureMode === 'ptt' ? (pttActive ? '正在收声…松开右 Alt 执行' : '按住右 Alt 说话，松开执行') : '…'))
                                    : copy.desc}
                            </p>
                            {effectiveError && (
                                <p className="skydive-panel__error" data-testid="skydive-work-error" role="alert">
                                    <strong className="skydive-panel__error-title">{effectiveError}</strong>
                                    {effectiveErrorDetail && effectiveErrorDetail !== effectiveError && (
                                        <span className="skydive-panel__error-detail">：{effectiveErrorDetail}</span>
                                    )}
                                </p>
                            )}
                            {!skydive.stopShortcutAvailable && pressed && (
                                <p className="skydive-panel__confirm" data-testid="skydive-work-stop-shortcut-unavailable" role="status">
                                    停止快捷键 {skydive.stopShortcutChord || 'Ctrl+Shift+M'} 注册失败，可用语音「停止」或点击右上角停止按钮关闭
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
                            ? `点击「停止」、说「停止」或按 ${skydive.stopShortcutChord || 'Ctrl+Shift+M'} 停止`
                            : '点击「停止」或说「停止」即可停止 · 也可从托盘恢复主窗口关闭'}
                    </p>
                )}
            </div>
        </div>
    );
}
