import { describe, expect, it, vi } from 'vitest';
import { createSkydivePartialClock } from '../skydivePartialClock';

// A7: one aggregate voice metric per finalized sentence, carrying only
// counters, durations and the endpoint source.
function loud(samples: number): Float32Array {
    return new Float32Array(samples).fill(0.2);
}
function silent(samples: number): Float32Array {
    return new Float32Array(samples);
}

describe('Skydive partial clock voice metrics', () => {
    it('reports one aggregate metric per finalized sentence', async () => {
        const onVoiceMetric = vi.fn();
        const clock = createSkydivePartialClock(
            { transcribe: async () => '整句', hear: async () => {}, finish: async () => {}, onVoiceMetric },
            { sampleRate: 1000, partialMinMs: 0, earlyAsr: false, mergeMs: 0 },
        );
        clock.push(loud(500));
        clock.push(silent(800)); // endpoint, full-buffer transcribe at finalize
        await clock.tick(1000);
        expect(onVoiceMetric).toHaveBeenCalledTimes(1);
        const metric = onVoiceMetric.mock.calls[0][0];
        expect(metric.endpointSource).toBe('rms');
        expect(metric.decodeCount).toBe(1);
        expect(metric.decodeAudioSec).toBeCloseTo(1.3, 5);
        expect(metric.onsetAt).toBeGreaterThan(0);
        expect(metric.firstCaptionMs).toBe(0); // no partial caption fired
    });

    it('counts partial and early decodes, and a caption latency', async () => {
        const onVoiceMetric = vi.fn();
        const hear = vi.fn(async () => {});
        const clock = createSkydivePartialClock(
            {
                transcribe: async () => '整段转写',
                transcribePcm: async () => '部分',
                transcribeEarlyPcm: async () => '提前识别',
                hear,
                finish: async () => {},
                onVoiceMetric,
            },
            { sampleRate: 1000, partialMinMs: 0, windowSeconds: 1, earlyAsr: true, mergeMs: 0 },
        );
        clock.push(loud(500));
        await clock.tick(300); // partial decode fires hear
        expect(hear).toHaveBeenCalledWith('部分');
        clock.push(silent(550)); // early recognition fires
        await Promise.resolve();
        clock.push(silent(250)); // endpoint
        await clock.tick(1000);
        expect(onVoiceMetric).toHaveBeenCalledTimes(1);
        const metric = onVoiceMetric.mock.calls[0][0];
        expect(metric.decodeCount).toBe(2); // partial + early, endpoint reuses early
        expect(metric.firstCaptionMs).toBeGreaterThanOrEqual(0);
    });
});
