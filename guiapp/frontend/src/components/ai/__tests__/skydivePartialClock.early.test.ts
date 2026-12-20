import { describe, expect, it, vi } from 'vitest';
import { createSkydivePartialClock } from '../skydivePartialClock';

// A3 early recognition: one pre-endpoint transcript, reused at the endpoint
// when little audio grew after the trigger, falling back to the whole
// buffer when it did not. Sample rate 1000 keeps the sample math readable.
function loud(samples: number): Float32Array {
    return new Float32Array(samples).fill(0.2);
}
function silent(samples: number): Float32Array {
    return new Float32Array(samples);
}

describe('Skydive partial clock early recognition', () => {
    it('reuses the early transcript at the endpoint when growth is small', async () => {
        const transcribe = vi.fn(async (_wav: string) => '整段转写');
        const transcribeEarlyPcm = vi.fn(async (_pcm: Float32Array, _rate: number) => '提前识别');
        const finish = vi.fn(async (_text: string) => {});
        const clock = createSkydivePartialClock(
            { transcribe, transcribeEarlyPcm, hear: async () => {}, finish },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: true },
        );
        clock.push(loud(500));
        // 550ms of silence: past the 250ms early lead (800-250), before the endpoint.
        clock.push(silent(550));
        expect(transcribeEarlyPcm).toHaveBeenCalledTimes(1);
        await Promise.resolve();
        clock.push(silent(250)); // endpoint
        await clock.tick(1000);
        expect(transcribe).not.toHaveBeenCalled();
        expect(finish).toHaveBeenCalledWith('提前识别');
    });

    it('falls back to the whole buffer when growth exceeds the reuse gate', async () => {
        const transcribe = vi.fn(async (_wav: string) => '整段转写');
        const transcribeEarlyPcm = vi.fn(async (_pcm: Float32Array, _rate: number) => '提前识别');
        const finish = vi.fn(async (_text: string) => {});
        const clock = createSkydivePartialClock(
            { transcribe, transcribeEarlyPcm, hear: async () => {}, finish },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: true },
        );
        clock.push(loud(200));
        clock.push(silent(550));
        await Promise.resolve();
        // Speech resumes and adds far more than 400ms / 15% before the endpoint.
        clock.push(loud(500));
        clock.push(silent(800));
        await clock.tick(1000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(finish).toHaveBeenCalledWith('整段转写');
    });

    it('does not fire early recognition when disabled', async () => {
        const transcribeEarlyPcm = vi.fn(async () => '提前识别');
        const clock = createSkydivePartialClock(
            { transcribe: async () => '', transcribeEarlyPcm, hear: async () => {}, finish: async () => {} },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: false },
        );
        clock.push(loud(500));
        clock.push(silent(600));
        expect(transcribeEarlyPcm).not.toHaveBeenCalled();
    });
});
