export type SkydivePhase = 'off' | 'arming' | 'on' | 'acting';

export interface SkydiveStatusPayload {
    seq?: number;
    armed?: boolean;
    phase?: string;
    reason?: string;
    pending_wake?: boolean;
    session_key?: string;
    /** Optional soft-pause deadline (Unix seconds, 0 or absent = not paused). */
    paused_until?: number;
    /** The freshest heard text (work-card seed; absent on older payloads). */
    utterance?: string;
    /** A voice action parked for confirmation (G1); absent/null when none. */
    pending_confirm?: SkydivePendingConfirmPayload | null;
    /** G2: stop chord (Ctrl+Shift+M) bound for this arm; absent on older payloads. */
    stop_shortcut_available?: boolean;
    /** G2: the chord attempted for this arm (display only). */
    stop_shortcut?: string;
    /** G5: mini-bar preference (arm-time L0 choice). */
    work_card_compact?: boolean;
    /** G6: painting annotation mode suppresses dispatch. */
    painting?: boolean;
    /** Microphone capture owner: 'rail' (main window) or 'work_card'. */
    mic_owner?: string;
    /** True once the native work-card window is on screen. */
    work_card_shown?: boolean;
    /** Fatal work-card microphone reason (shown in the restored rail panel). */
    mic_error?: string;
}

export interface SkydivePendingConfirmPayload {
    tool?: string;
    summary?: string;
    /** Unix seconds deadline; the work card counts down from this. */
    expires_at?: number;
}

export interface SkydiveState {
    seq: number;
    phase: SkydivePhase;
    armed: boolean;
    reason: string;
    pendingWake: boolean;
    sessionKey: string;
    pendingConfirm: SkydivePendingConfirmPayload | null;
    stopShortcutAvailable: boolean;
    stopShortcutChord: string;
    workCardCompact: boolean;
    painting: boolean;
    micOwner: string;
    workCardShown: boolean;
    micError: string;
}

export const SKYDIVE_INITIAL_STATE: SkydiveState = {
    seq: -1,
    phase: 'off',
    armed: false,
    reason: '',
    pendingWake: false,
    sessionKey: '',
    pendingConfirm: null,
    stopShortcutAvailable: true,
    stopShortcutChord: '',
    workCardCompact: false,
    painting: false,
    micOwner: 'rail',
    workCardShown: false,
    micError: '',
};

export function readSkydivePhase(status: SkydiveStatusPayload | null | undefined): SkydivePhase {
    if (!status || typeof status !== 'object') return 'off';
    if (!status.armed) return 'off';
    return status.phase === 'acting' ? 'acting' : 'on';
}

/** Applies one status payload. Only a strictly newer seq is accepted; a
 *  payload without seq (older mocks/bindings) still updates the fields. */
export function reduceSkydiveStatus(
    prev: SkydiveState,
    status: SkydiveStatusPayload | null | undefined,
): SkydiveState {
    if (!status || typeof status !== 'object') return prev;
    const hasSeq = typeof status.seq === 'number' && Number.isFinite(status.seq);
    if (hasSeq && (status.seq as number) <= prev.seq) return prev;
    const armed = !!status.armed;
    const rawPending = status.pending_confirm;
    const pendingConfirm = rawPending && typeof rawPending === 'object'
        ? {
            tool: typeof rawPending.tool === 'string' ? rawPending.tool : '',
            summary: typeof rawPending.summary === 'string' ? rawPending.summary : '',
            expires_at: typeof rawPending.expires_at === 'number' && Number.isFinite(rawPending.expires_at) ? rawPending.expires_at : 0,
        }
        : null;
    return {
        seq: hasSeq ? (status.seq as number) : prev.seq,
        phase: readSkydivePhase(status),
        armed,
        reason: typeof status.reason === 'string' ? status.reason : '',
        pendingWake: !!status.pending_wake,
        sessionKey: typeof status.session_key === 'string' ? status.session_key : prev.sessionKey,
        pendingConfirm,
        // Absent (older payload) reads as available so a stale binding
        // never raises a false failure toast.
        stopShortcutAvailable: typeof status.stop_shortcut_available === 'boolean'
            ? status.stop_shortcut_available
            : prev.stopShortcutAvailable,
        stopShortcutChord: typeof status.stop_shortcut === 'string' ? status.stop_shortcut : prev.stopShortcutChord,
        workCardCompact: typeof status.work_card_compact === 'boolean' ? status.work_card_compact : prev.workCardCompact,
        painting: typeof status.painting === 'boolean' ? status.painting : prev.painting,
        micOwner: status.mic_owner === 'work_card' || status.mic_owner === 'rail' ? status.mic_owner : prev.micOwner,
        workCardShown: typeof status.work_card_shown === 'boolean' ? status.work_card_shown : prev.workCardShown,
        micError: typeof status.mic_error === 'string' ? status.mic_error : prev.micError,
    };
}
