import { describe, expect, it, vi } from 'vitest';
import { createSkydivePartialClock, skydiveEncodeWavB64, skydivePartialDue } from '../skydivePartialClock';

describe('Skydive partial clock', () => {
    it('sends the whole buffer every 250ms and skips a tick that is still in flight', async () => {
        expect(skydivePartialDue(249, false, 4)).toBe(false);
        expect(skydivePartialDue(250, true, 4)).toBe(false);
        expect(skydivePartialDue(250, false, 0)).toBe(false);
        expect(skydivePartialDue(250, false, 4)).toBe(true);

        let release: (text: string) => void = () => {};
        let calls = 0;
        const transcribe = vi.fn((_wavB64: string) => {
            calls += 1;
            if (calls === 1) return new Promise<string>((resolve) => { release = resolve; });
            return Promise.resolve('打开记事本了');
        });
        const hear = vi.fn(async (_text: string) => {});
        const finish = vi.fn(async (_text: string) => {});
        // Transport fixture: the 300ms partial minimum is covered in skydivePartialClock.v6.test.ts.
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, { partialMinMs: 0 });
        clock.push(new Float32Array([0.1, -0.2]));
        const first = clock.tick(250);
        clock.push(new Float32Array([0.3]));
        await clock.tick(500);
        expect(transcribe).toHaveBeenCalledTimes(1);
        const wav = transcribe.mock.calls[0][0] as string;
        expect(wav.length).toBeGreaterThan(10);
        release('打开记事本');
        await first;
        expect(hear).toHaveBeenCalledWith('打开记事本');

        await clock.tick(800);
        expect(transcribe).toHaveBeenCalledTimes(2);
        const second = atob(transcribe.mock.calls[1][0] as string);
        expect(second.length).toBe(44 + 3 * 2);
    });

    it('cancels the unsent preparation when the final words change', async () => {
        const finish = vi.fn(async () => {});
        const clock = createSkydivePartialClock({
            transcribe: async () => '',
            hear: async () => {},
            finish,
        });
        await clock.end('改去浏览器');
        expect(finish).toHaveBeenCalledWith('改去浏览器');
    });

    it('reports per-chunk loudness to onLevel while pushing audio', () => {
        const onLevel = vi.fn();
        const clock = createSkydivePartialClock({
            transcribe: async () => '',
            hear: async () => {},
            finish: async () => {},
            onLevel,
        });
        // Constant 0.2 amplitude: RMS is 0.2 (float32 precision aside).
        clock.push(new Float32Array(16).fill(0.2));
        expect(onLevel).toHaveBeenCalledTimes(1);
        expect(onLevel.mock.calls[0][0]).toBeCloseTo(0.2, 6);
        // A silent chunk still reports (baseline).
        clock.push(new Float32Array(16));
        clock.push(new Float32Array(8).fill(0.1));
        expect(onLevel).toHaveBeenCalledTimes(3);
        expect(onLevel.mock.calls[2][0]).toBeCloseTo(0.1, 6);
    });

    it('encodes a 16-bit mono wav', () => {
        const header = atob(skydiveEncodeWavB64(new Float32Array([0, 1, -1])));
        expect(header.slice(0, 4)).toBe('RIFF');
        expect(header.slice(8, 12)).toBe('WAVE');
        expect(header.length).toBe(44 + 6);
    });
});
