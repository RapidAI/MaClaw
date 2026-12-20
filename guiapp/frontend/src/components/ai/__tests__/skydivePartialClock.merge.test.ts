import { describe, expect, it, vi } from 'vitest';
import { createSkydivePartialClock } from '../skydivePartialClock';

// A8 merge window: an endpoint is a revocable pending state. The first
// tick that sees it stamps a deadline; loud audio revokes it; only a tick
// at or past the deadline finalizes. Sample rate 1000 keeps the math
// readable and the default VAD silence is 800 samples.
function loud(samples: number): Float32Array {
    return new Float32Array(samples).fill(0.2);
}
function silent(samples: number): Float32Array {
    return new Float32Array(samples);
}

describe('Skydive partial clock merge window', () => {
    it('holds the endpoint until the merge deadline passes', async () => {
        const finish = vi.fn(async (_text: string) => {});
        const onEndpoint = vi.fn();
        const clock = createSkydivePartialClock(
            { transcribe: async () => '整句', hear: async () => {}, finish, onEndpoint },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: false, mergeMs: 150 },
        );
        clock.push(loud(500));
        clock.push(silent(800)); // endpoint
        await clock.tick(1000); // first tick stamps mergeUntil = 1150
        expect(finish).not.toHaveBeenCalled();
        await clock.tick(1100);
        expect(finish).not.toHaveBeenCalled();
        await clock.tick(1150);
        expect(finish).toHaveBeenCalledTimes(1);
        expect(finish).toHaveBeenCalledWith('整句');
        expect(onEndpoint).toHaveBeenCalledWith('rms');
    });

    it('revokes the pending endpoint when speech resumes inside the window', async () => {
        const finish = vi.fn(async (_text: string) => {});
        const transcribe = vi.fn(async () => '');
        const clock = createSkydivePartialClock(
            { transcribe, hear: async () => {}, finish },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: false, mergeMs: 150 },
        );
        clock.push(loud(500));
        clock.push(silent(800));
        await clock.tick(1000); // stamped, deadline 1150
        clock.push(loud(100)); // speech resumes: endpoint revoked
        await clock.tick(2000); // well past the old deadline
        expect(finish).not.toHaveBeenCalled();
        clock.push(silent(800)); // new endpoint
        await clock.tick(2100); // stamps 2250
        expect(finish).not.toHaveBeenCalled();
        await clock.tick(2250);
        expect(finish).toHaveBeenCalledTimes(1);
    });

    it('finalizes immediately when the merge window is disabled', async () => {
        const finish = vi.fn(async (_text: string) => {});
        const clock = createSkydivePartialClock(
            { transcribe: async () => '整句', hear: async () => {}, finish },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: false, mergeMs: 0 },
        );
        clock.push(loud(500));
        clock.push(silent(800));
        await clock.tick(1000);
        expect(finish).toHaveBeenCalledTimes(1);
    });

    it('tags a VAD endpoint with the vad source', async () => {
        const onEndpoint = vi.fn();
        const finish = vi.fn(async (_text: string) => {});
        const clock = createSkydivePartialClock(
            { transcribe: async () => '整句', hear: async () => {}, finish, onEndpoint },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: false, mergeMs: 0 },
        );
        clock.push(loud(500));
        clock.noteSpeechEnd();
        await clock.tick(1000);
        expect(onEndpoint).toHaveBeenCalledWith('vad');
    });
});
