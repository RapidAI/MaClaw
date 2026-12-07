import { describe, expect, it } from 'vitest';
import {
    BUBAO_STROLL_PAUSE_AWAY,
    BUBAO_STROLL_PAUSE_HOME,
    BUBAO_STROLL_SPEED,
    BUBAO_STROLL_STRIDE,
    createStrollState,
    stepStroll,
    strollSpan,
    type StrollSample,
    type StrollState,
} from '../bubaoTitleStroll';

function tick(state: StrollState, dt: number, span: number) {
    return stepStroll(state, dt, span);
}

function drain(state: StrollState, ms: number, span: number) {
    let current = state;
    let sample: StrollSample = { x: current.x, frame: -1, facing: 'right', phase: 'pause' };
    let left = ms;
    while (left > 0) {
        const dt = Math.min(80, left);
        const out = tick(current, dt, span);
        current = out.state;
        sample = out.sample;
        left -= dt;
    }
    return { state: current, sample };
}

describe('bubao title stroll', () => {
    it('stops a gap before the first button and never starts behind the slot', () => {
        expect(strollSpan(24, 400, 40)).toBe(326);
        expect(strollSpan(24, 20, 40)).toBe(0);
        expect(strollSpan(Number.NaN, 400, 40)).toBe(0);
    });

    it('stands at home before the first step', () => {
        const state = createStrollState();
        const out = tick(state, 80, 200);
        expect(out.sample.x).toBe(0);
        expect(out.sample.frame).toBe(-1);
        expect(out.sample.facing).toBe('right');
        expect(out.sample.phase).toBe('pause');
        expect(out.state.pauseMs).toBe(state.pauseMs - 80);
    });

    it('walks right only after the opening pause, and a long tick cannot skip the bar', () => {
        const opened = drain(createStrollState(), 700, 240);
        expect(opened.state.x).toBe(0);
        expect(opened.state.pauseMs).toBe(0);
        expect(opened.sample.frame).toBe(-1);
        const step = tick(opened.state, 5000, 240);
        const hopped = (BUBAO_STROLL_SPEED * 80) / 1000;
        expect(step.sample.phase).toBe('walk');
        expect(step.sample.facing).toBe('right');
        expect(step.sample.x).toBeCloseTo(hopped, 5);
        expect(step.sample.x).toBeLessThanOrEqual(240);
        expect(step.sample.frame).toBe(Math.floor(hopped / BUBAO_STROLL_STRIDE) % 8);
    });

    it('arrives on the stand pose at the far end and walks back mirrored', () => {
        let state = drain(createStrollState(), 700, 200).state;
        let sample: StrollSample | undefined;
        for (let i = 0; i < 400; i++) {
            const out = tick(state, 80, 200);
            state = out.state;
            sample = out.sample;
            if (state.hold === 'away') break;
        }
        expect(state.hold).toBe('away');
        expect(state.x).toBeCloseTo(200, 5);
        expect(state.x).toBeLessThanOrEqual(200);
        expect(sample?.phase).toBe('pause');
        expect(sample?.frame).toBe(-1);
        expect(sample?.facing).toBe('right');

        const rested = drain(state, BUBAO_STROLL_PAUSE_AWAY, 200);
        expect(rested.state.x).toBeCloseTo(200, 5);
        expect(rested.sample.frame).toBe(-1);
        expect(rested.sample.facing).toBe('right');
        const back = tick(rested.state, 80, 200);
        expect(back.sample.phase).toBe('walk');
        expect(back.sample.facing).toBe('left');
        expect(back.sample.frame).toBeGreaterThanOrEqual(0);
        expect(back.sample.x).toBeLessThan(200);

        let home = back.state;
        for (let i = 0; i < 400 && home.hold !== 'home'; i++) {
            home = tick(home, 80, 200).state;
        }
        expect(home.hold).toBe('home');
        expect(home.x).toBe(0);
        expect(home.dir).toBe(-1);
        expect(home.pauseMs).toBe(BUBAO_STROLL_PAUSE_HOME);
        const homePose = tick(home, 0, 200).sample;
        expect(homePose.facing).toBe('left');
        expect(homePose.frame).toBe(-1);
    });

    it('marches in place when the bar cannot fit a stroll', () => {
        const out = tick(createStrollState(), 80, 40);
        expect(out.sample.phase).toBe('march');
        expect(out.sample.x).toBe(0);
        expect(out.sample.facing).toBe('right');
        expect(out.sample.frame).toBeGreaterThanOrEqual(0);
        expect(out.sample.frame).toBeLessThan(8);
    });

    it('finishes a long opening pause in place and does not step', () => {
        const out = tick(createStrollState(), 5000, 240);
        expect(out.state.x).toBe(0);
        expect(out.state.pauseMs).toBe(0);
        expect(out.state.hold).toBe('home');
        expect(out.sample.frame).toBe(-1);
        expect(out.sample.phase).toBe('pause');
        const step = tick(out.state, 80, 240);
        expect(step.sample.phase).toBe('walk');
        expect(step.sample.x).toBeGreaterThan(0);
    });

    it('a zero tick neither eats the opening pause nor starts a march', () => {
        const wide = tick(createStrollState(), 0, 240);
        expect(wide.state.pauseMs).toBe(700);
        expect(wide.state.x).toBe(0);
        expect(wide.sample.phase).toBe('pause');
        expect(wide.sample.frame).toBe(-1);
        const narrow = tick(createStrollState(), 0, 40);
        expect(narrow.state.pauseMs).toBe(700);
        expect(narrow.sample.phase).toBe('pause');
        expect(narrow.sample.frame).toBe(-1);
    });

    it('pulls a paused stroll back off the button without restarting the pause', () => {
        let state = drain(createStrollState(), 700, 200).state;
        for (let i = 0; i < 400 && state.hold !== 'away'; i++) {
            state = tick(state, 80, 200).state;
        }
        expect(state.x).toBeCloseTo(200, 5);
        const partial = tick(state, 100, 200);
        expect(partial.state.pauseMs).toBe(BUBAO_STROLL_PAUSE_AWAY - 100);
        const clamped = tick(partial.state, 0, 120);
        expect(clamped.state.x).toBeCloseTo(120, 5);
        expect(clamped.state.x).toBeLessThanOrEqual(120);
        expect(clamped.state.pauseMs).toBe(partial.state.pauseMs);
        expect(clamped.state.hold).toBe('away');
        expect(clamped.sample.frame).toBe(-1);
        expect(clamped.sample.phase).toBe('pause');
    });

    it('keeps walking when the default roll never asks her to stop', () => {
        let state = drain(createStrollState(), 700, 400).state;
        for (let i = 0; i < 80 && state.hold !== 'away'; i++) {
            const out = tick(state, 80, 400);
            state = out.state;
            expect(state.act).toBe('none');
            expect(out.sample.phase === 'walk' || out.sample.phase === 'pause').toBe(true);
        }
        expect(state.hold).toBe('away');
        expect(state.act).toBe('none');
    });

    it('stops to rest once she has walked a stretch, and a zero tick holds that pose', () => {
        let state = drain(createStrollState(), 700, 400).state;
        for (let i = 0; i < 17; i++) state = tick(state, 80, 400).state;
        const hop = (BUBAO_STROLL_SPEED * 80) / 1000;
        expect(state.sincePx).toBeCloseTo(hop * 17, 5);
        expect(state.sincePx).toBeLessThan(120);
        const rest = stepStroll(state, 80, 400, 8, () => 0);
        expect(rest.sample.phase).toBe('rest');
        expect(rest.sample.frame).toBe(0);
        expect(rest.state.act).toBe('rest');
        expect(rest.state.x).toBeCloseTo(hop * 18, 5);
        const held = stepStroll(rest.state, 100, 400, 8, () => 0);
        expect(held.state.x).toBeCloseTo(rest.state.x, 5);
        expect(held.sample.phase).toBe('rest');
        expect(held.sample.frame).toBe(0);
        expect(held.state.actMs).toBe(rest.state.actMs - 100);
        const frozen = stepStroll(held.state, 0, 400, 8, () => 0);
        expect(frozen.state.actMs).toBe(held.state.actMs);
        expect(frozen.sample.frame).toBe(0);
        expect(frozen.state.x).toBeCloseTo(held.state.x, 5);
    });

    it('turns around when the look finishes and walks the other way on the next tick', () => {
        let state = drain(createStrollState(), 700, 400).state;
        for (let i = 0; i < 17; i++) state = tick(state, 80, 400).state;
        const rolls = [0, 0.5];
        const turn = stepStroll(state, 80, 400, 8, () => rolls.shift() ?? 1);
        expect(turn.sample.phase).toBe('turn');
        expect(turn.sample.facing).toBe('right');
        expect(turn.state.dir).toBe(1);
        const done = stepStroll(turn.state, 5000, 400, 8, () => 1);
        expect(done.sample.phase).toBe('turn');
        expect(done.sample.frame).toBe(5);
        expect(done.sample.facing).toBe('right');
        expect(done.state.act).toBe('none');
        expect(done.state.dir).toBe(-1);
        expect(done.state.x).toBeCloseTo(turn.state.x, 5);
        const back = stepStroll(done.state, 80, 400, 8, () => 1);
        expect(back.sample.phase).toBe('walk');
        expect(back.sample.facing).toBe('left');
        expect(back.sample.x).toBeLessThan(done.state.x);
    });

    it('plays a rest at the far end before the stand pause when that roll hits', () => {
        let state = drain(createStrollState(), 700, 200).state;
        const rolls = [1, 0, 0];
        let sample: StrollSample | undefined;
        for (let i = 0; i < 80 && state.hold !== 'away'; i++) {
            const out = stepStroll(state, 80, 200, 8, () => rolls.shift() ?? 1);
            state = out.state;
            sample = out.sample;
        }
        expect(state.hold).toBe('away');
        expect(state.x).toBeCloseTo(200, 5);
        expect(state.act).toBe('rest');
        expect(state.pauseMs).toBe(BUBAO_STROLL_PAUSE_AWAY);
        expect(sample?.phase).toBe('rest');
        const finished = stepStroll(state, 5000, 200, 8, () => 1);
        expect(finished.sample.phase).toBe('rest');
        expect(finished.state.act).toBe('none');
        expect(finished.state.pauseMs).toBe(BUBAO_STROLL_PAUSE_AWAY);
        expect(finished.state.x).toBeCloseTo(200, 5);
        const stood = stepStroll(finished.state, 80, 200, 8, () => 1);
        expect(stood.sample.phase).toBe('pause');
        expect(stood.sample.frame).toBe(-1);
        expect(stood.state.pauseMs).toBe(BUBAO_STROLL_PAUSE_AWAY - 80);
    });

    it('rests in place on a narrow bar after marching a stretch', () => {
        let state = createStrollState();
        let sample: StrollSample | undefined;
        for (let i = 0; i < 40 && sample?.phase !== 'rest'; i++) {
            const out = stepStroll(state, 80, 40, 8, () => 0);
            state = out.state;
            sample = out.sample;
        }
        expect(sample?.phase).toBe('rest');
        expect(sample?.facing).toBe('right');
        expect(state.x).toBe(0);
        expect(state.dir).toBe(1);
    });
});
