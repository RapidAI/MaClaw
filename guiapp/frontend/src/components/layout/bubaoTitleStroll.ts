/** Title-bar stroll. The rig frames are an in-place march; this moves her. */

export const BUBAO_STROLL_SPEED = 88;
export const BUBAO_STROLL_STRIDE = 7;
export const BUBAO_STROLL_PAUSE_HOME = 1400;
export const BUBAO_STROLL_PAUSE_AWAY = 800;
export const BUBAO_STROLL_DEPART_PAUSE = 700;
export const BUBAO_STROLL_MIN_SPAN = 80;
export const BUBAO_STROLL_GAP = 10;
export const BUBAO_STROLL_MAX_DT = 80;

/** She looks for a place to stop after this much walking, clear of both ends. */
export const BUBAO_STROLL_ACT_GAP = 120;
export const BUBAO_STROLL_ACT_EDGE = 36;
export const BUBAO_STROLL_ACT_CHANCE = 0.58;
export const BUBAO_STROLL_END_CHANCE = 0.72;

/** First right-side control, then bug report and voice if an earlier control is absent. */
export const BUBAO_STROLL_STOP_SELECTORS = ['.bubao-chat__bell', '.bubao-chat__bug', '.bubao-chat__voice'] as const;

/** Hold of each act frame, in ms. Lengths match the baked reels. */
export const BUBAO_STROLL_ACT_HOLDS = {
    rest: [180, 180, 160, 240, 480, 420, 200, 300],
    turn: [200, 210, 220, 520, 200, 240],
    bend: [200, 280, 280, 420, 220, 280],
    jump: [140, 160, 220, 340, 180, 220],
} as const;

export type StrollHold = 'none' | 'home' | 'away';
export type StrollAct = 'none' | 'rest' | 'turn' | 'bend' | 'jump';
export type StrollFacing = 'left' | 'right';
export type StrollPhase = 'pause' | 'walk' | 'march' | 'rest' | 'turn' | 'bend' | 'jump';
export type StrollRng = () => number;

export interface StrollState {
    x: number;
    dir: 1 | -1;
    pauseMs: number;
    walkedPx: number;
    hold: StrollHold;
    act: StrollAct;
    actFrame: number;
    /** Remaining hold of the current act frame. */
    actMs: number;
    /** Distance walked since the last stop, or since a declined stop. */
    sincePx: number;
}

export interface StrollSample {
    x: number;
    /** -1 is the stand pose. Otherwise an index into the phase's reel. */
    frame: number;
    facing: StrollFacing;
    phase: StrollPhase;
}

type PlayingAct = Exclude<StrollAct, 'none'>;

function neverAct(): number {
    return 1;
}

export function createStrollState(): StrollState {
    return {
        x: 0,
        dir: 1,
        pauseMs: BUBAO_STROLL_DEPART_PAUSE,
        walkedPx: 0,
        hold: 'home',
        act: 'none',
        actFrame: 0,
        actMs: 0,
        sincePx: 0,
    };
}

/** Travel room from the home slot to `gap` px before the stop control. */
export function strollSpan(startX: number, stopLeft: number, width: number, gap = BUBAO_STROLL_GAP): number {
    if (!Number.isFinite(startX) || !Number.isFinite(stopLeft) || !Number.isFinite(width)) return 0;
    return Math.max(0, stopLeft - width - gap - startX);
}

function walkFrame(walkedPx: number, frameCount: number): number {
    const count = frameCount > 0 ? frameCount : 1;
    const n = Math.floor(walkedPx / BUBAO_STROLL_STRIDE);
    return ((n % count) + count) % count;
}

function facingOf(state: StrollState): StrollFacing {
    if (state.hold === 'away') return 'right';
    if (state.dir > 0) return 'right';
    return 'left';
}

function pausedSample(state: StrollState): StrollSample {
    return { x: state.x, frame: -1, facing: facingOf(state), phase: 'pause' };
}

function actSample(state: StrollState, facing: StrollFacing): StrollSample {
    const phase: StrollPhase = state.act === 'none' ? 'pause' : state.act;
    return { x: state.x, frame: state.actFrame, facing, phase };
}

function sampleNow(state: StrollState, frameCount: number, room: number): StrollSample {
    if (state.act !== 'none') return actSample(state, facingOf(state));
    if (room < BUBAO_STROLL_MIN_SPAN && state.hold === 'none' && state.pauseMs <= 0) {
        return { x: 0, frame: walkFrame(state.walkedPx, frameCount), facing: 'right', phase: 'march' };
    }
    if (state.pauseMs > 0 || state.hold !== 'none') return pausedSample(state);
    return {
        x: state.x,
        frame: walkFrame(state.walkedPx, frameCount),
        facing: facingOf(state),
        phase: 'walk',
    };
}

function pickAct(rng: StrollRng, allowTurn: boolean): PlayingAct {
    const roll = rng();
    if (allowTurn) {
        if (roll < 0.36) return 'rest';
        if (roll < 0.64) return 'turn';
        if (roll < 0.82) return 'bend';
        return 'jump';
    }
    if (roll < 0.42) return 'rest';
    if (roll < 0.7) return 'bend';
    return 'jump';
}

function beginAct(state: StrollState, act: PlayingAct): StrollState {
    return { ...state, act, actFrame: 0, actMs: BUBAO_STROLL_ACT_HOLDS[act][0], sincePx: 0 };
}

/**
 * Play the current act. A zero tick holds the frame. A tick that finishes
 * the clip shows its last frame and does not also walk; a turn flips
 * direction for the following tick. Leftover time is dropped.
 */
function advanceAct(state: StrollState, raw: number): { state: StrollState; sample: StrollSample } {
    const act = state.act;
    if (act === 'none') return { state, sample: pausedSample(state) };
    const facing = facingOf(state);
    if (raw === 0) return { state, sample: actSample(state, facing) };
    const holds = BUBAO_STROLL_ACT_HOLDS[act];
    let frame = state.actFrame;
    let remain = state.actMs;
    let left = raw;
    while (left > 0 && frame < holds.length) {
        if (remain > left) {
            remain -= left;
            left = 0;
        } else {
            left -= remain;
            frame += 1;
            remain = frame < holds.length ? holds[frame] : 0;
        }
    }
    if (frame < holds.length) {
        const next: StrollState = { ...state, actFrame: frame, actMs: remain };
        return { state: next, sample: actSample(next, facing) };
    }
    const dir: 1 | -1 = act === 'turn' ? (state.dir === 1 ? -1 : 1) : state.dir;
    const next: StrollState = { ...state, dir, act: 'none', actFrame: 0, actMs: 0, sincePx: 0 };
    return { state: next, sample: { x: state.x, frame: holds.length - 1, facing, phase: act } };
}

function maybeStop(state: StrollState, rng: StrollRng, allowTurn: boolean, room: number): StrollState | null {
    const clear = state.x > BUBAO_STROLL_ACT_EDGE && room - state.x > BUBAO_STROLL_ACT_EDGE;
    if (!clear || state.sincePx < BUBAO_STROLL_ACT_GAP) return null;
    if (rng() >= BUBAO_STROLL_ACT_CHANCE) return { ...state, sincePx: 0 };
    return beginAct(state, pickAct(rng, allowTurn));
}

/**
 * Advance one tick. Pause time uses the real elapsed dt, so one sleep can
 * finish a pause; the leftover of that tick is dropped and the next call is
 * the one that turns and steps. Walking still clamps dt, so a long tick
 * cannot cross the bar. A zero-length tick only pulls her back inside the
 * room: it does not eat the opening pause, turn her around, or start a march.
 * A bar narrower than the minimum span marches in place.
 *
 * After a stretch of walking she may stop and play an act. `rng` decides;
 * the default never stops, so a caller that omits it keeps the plain stroll.
 * Pass Math.random from the player. An act in progress is advanced before a
 * stand pause, and the tick that finishes it does not also step.
 */
export function stepStroll(
    state: StrollState,
    dtMs: number,
    span: number,
    frameCount = 8,
    rng: StrollRng = neverAct,
): { state: StrollState; sample: StrollSample } {
    const raw = Number.isFinite(dtMs) ? Math.max(0, dtMs) : 0;
    const room = Number.isFinite(span) ? Math.max(0, span) : 0;
    if (raw === 0) {
        if (room >= BUBAO_STROLL_MIN_SPAN && state.x > room) {
            const next: StrollState = { ...state, x: room };
            return { state: next, sample: sampleNow(next, frameCount, room) };
        }
        return { state, sample: sampleNow(state, frameCount, room) };
    }
    if (room < BUBAO_STROLL_MIN_SPAN) {
        if (state.act !== 'none') return advanceAct({ ...state, x: 0 }, raw);
        const step = (BUBAO_STROLL_SPEED * Math.min(raw, BUBAO_STROLL_MAX_DT)) / 1000;
        const walkedPx = state.walkedPx + step;
        let next: StrollState = {
            ...state,
            x: 0,
            dir: 1,
            pauseMs: 0,
            walkedPx,
            hold: 'none',
            act: 'none',
            actFrame: 0,
            actMs: 0,
            sincePx: state.sincePx + step,
        };
        if (next.sincePx >= BUBAO_STROLL_ACT_GAP) {
            if (rng() < BUBAO_STROLL_ACT_CHANCE) next = beginAct(next, pickAct(rng, false));
            else next = { ...next, sincePx: 0 };
        }
        if (next.act !== 'none') return { state: next, sample: actSample(next, 'right') };
        return {
            state: next,
            sample: { x: 0, frame: walkFrame(walkedPx, frameCount), facing: 'right', phase: 'march' },
        };
    }
    const fitted = state.x > room ? { ...state, x: room } : state;
    if (fitted.act !== 'none') return advanceAct(fitted, raw);
    if (fitted.pauseMs > 0) {
        const left = fitted.pauseMs - raw;
        const next: StrollState = { ...fitted, pauseMs: left > 0 ? left : 0 };
        return { state: next, sample: pausedSample(next) };
    }
    const dt = Math.min(raw, BUBAO_STROLL_MAX_DT);
    let dir = fitted.dir;
    let hold: StrollHold = fitted.hold;
    if (hold === 'away') {
        dir = -1;
        hold = 'none';
    } else if (hold === 'home') {
        dir = 1;
        hold = 'none';
    }
    const distance = (BUBAO_STROLL_SPEED * dt) / 1000;
    let x = fitted.x + dir * distance;
    let walkedPx = fitted.walkedPx;
    let pauseMs = 0;
    let arrived = false;
    let traveled = distance;
    if (dir > 0 && x >= room) {
        traveled = Math.max(0, room - fitted.x);
        walkedPx += traveled;
        x = room;
        pauseMs = BUBAO_STROLL_PAUSE_AWAY;
        hold = 'away';
        arrived = true;
    } else if (dir < 0 && x <= 0) {
        traveled = Math.max(0, fitted.x);
        walkedPx += traveled;
        x = 0;
        pauseMs = BUBAO_STROLL_PAUSE_HOME;
        hold = 'home';
        arrived = true;
    } else {
        if (x > room) x = room;
        walkedPx += distance;
    }
    let next: StrollState = {
        ...fitted,
        x,
        dir,
        pauseMs,
        walkedPx,
        hold,
        sincePx: fitted.sincePx + traveled,
        act: 'none',
        actFrame: 0,
        actMs: 0,
    };
    if (arrived) {
        if (rng() < BUBAO_STROLL_END_CHANCE) {
            next = beginAct(next, pickAct(rng, false));
            return { state: next, sample: actSample(next, facingOf(next)) };
        }
        return { state: next, sample: pausedSample(next) };
    }
    const stopped = maybeStop(next, rng, true, room);
    if (stopped) {
        if (stopped.act !== 'none') return { state: stopped, sample: actSample(stopped, facingOf(stopped)) };
        next = stopped;
    }
    return {
        state: next,
        sample: { x, frame: walkFrame(walkedPx, frameCount), facing: facingOf(next), phase: 'walk' },
    };
}
