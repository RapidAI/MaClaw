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
}

export interface SkydiveState {
    seq: number;
    phase: SkydivePhase;
    armed: boolean;
    reason: string;
    pendingWake: boolean;
    sessionKey: string;
}

export const SKYDIVE_INITIAL_STATE: SkydiveState = {
    seq: -1,
    phase: 'off',
    armed: false,
    reason: '',
    pendingWake: false,
    sessionKey: '',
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
    return {
        seq: hasSeq ? (status.seq as number) : prev.seq,
        phase: readSkydivePhase(status),
        armed,
        reason: typeof status.reason === 'string' ? status.reason : '',
        pendingWake: !!status.pending_wake,
        sessionKey: typeof status.session_key === 'string' ? status.session_key : prev.sessionKey,
    };
}
