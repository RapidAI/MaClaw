import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    createSkydivePCMTranscriber,
    createSkydivePartialClock,
    SKYDIVE_PARTIAL_MIN_MS,
    skydiveCancelMarkPhrase,
    skydivePartialTextIsNoise,
    skydivePartialTextKey,
    skydiveStopPhrase,
    startSkydivePartialCapture,
} from '../skydivePartialClock';

describe('Skydive partial clock A2 filters', () => {
    it('waits for the 300ms partial minimum before a regular tick transcribes', async () => {
        expect(SKYDIVE_PARTIAL_MIN_MS).toBe(300);
        const transcribe = vi.fn().mockResolvedValue('打开记事本');
        const hear = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish: async () => {} });
        // 16kHz: 4799 samples is just under 300ms.
        clock.push(new Float32Array(4799));
        await clock.tick(250);
        expect(transcribe).not.toHaveBeenCalled();
        await clock.tick(900);
        expect(transcribe).not.toHaveBeenCalled();
        clock.push(new Float32Array(1));
        await clock.tick(1000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(hear).toHaveBeenCalledWith('打开记事本');
    });

    it('does not gate the silence endpoint path on the partial minimum', async () => {
        const transcribe = vi.fn().mockResolvedValue('第一句话');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, { sampleRate: 100, vadSilenceMs: 80 });
        // 100Hz: 18 samples is 180ms, under the 300ms minimum, but the endpoint still transcribes.
        clock.push(new Float32Array(10).fill(0.2));
        clock.push(new Float32Array(8));
        await clock.tick(1000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(finish).toHaveBeenCalledWith('第一句话');
    });

    it('does not hear the same normalised sentence twice', async () => {
        const transcribe = vi.fn()
            .mockResolvedValueOnce('打开记事本')
            .mockResolvedValueOnce('打开记事本。')
            .mockResolvedValueOnce('打开记事本');
        const hear = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish: async () => {} }, { partialMinMs: 0 });
        clock.push(new Float32Array([0.2, 0.2]));
        await clock.tick(250);
        await clock.tick(500);
        await clock.tick(750);
        expect(transcribe).toHaveBeenCalledTimes(3);
        expect(hear).toHaveBeenCalledTimes(1);
        expect(hear).toHaveBeenCalledWith('打开记事本');
    });

    it('still hears an ASR correction of the same or shorter length', async () => {
        const transcribe = vi.fn()
            .mockResolvedValueOnce('打开设计')
            .mockResolvedValueOnce('打开设置')
            .mockResolvedValueOnce('打开设计');
        const hear = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish: async () => {} }, { partialMinMs: 0 });
        clock.push(new Float32Array([0.2, 0.2]));
        await clock.tick(250);
        await clock.tick(500);
        await clock.tick(750);
        expect(hear.mock.calls.map((c) => c[0])).toEqual(['打开设计', '打开设置', '打开设计']);
    });

    it('drops fillers, one-character and letter-less transcripts', async () => {
        const transcribe = vi.fn()
            .mockResolvedValueOnce('嗯')
            .mockResolvedValueOnce('啊？')
            .mockResolvedValueOnce('123')
            .mockResolvedValueOnce('打开记事本');
        const hear = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish: async () => {} }, { partialMinMs: 0 });
        clock.push(new Float32Array([0.2, 0.2]));
        await clock.tick(250);
        await clock.tick(500);
        await clock.tick(750);
        await clock.tick(1000);
        expect(hear).toHaveBeenCalledTimes(1);
        expect(hear).toHaveBeenCalledWith('打开记事本');
        expect(skydivePartialTextIsNoise('嗯')).toBe(true);
        expect(skydivePartialTextIsNoise('嗯嗯')).toBe(true);
        expect(skydivePartialTextIsNoise('那个')).toBe(true);
        expect(skydivePartialTextIsNoise('你好')).toBe(false);
        expect(skydivePartialTextKey(' 打开记事本。 ')).toBe('打开记事本');
    });
});

describe('Skydive partial clock B2 windowing and request ids', () => {
    it('sends the tail window for a partial and the whole buffer at the endpoint', async () => {
        const pcmCalls: Float32Array[] = [];
        const transcribePcm = vi.fn(async (pcm: Float32Array) => {
            pcmCalls.push(pcm);
            return '长句';
        });
        const transcribe = vi.fn().mockResolvedValue('长句完整');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, transcribePcm, hear, finish }, {
            sampleRate: 100,
            windowSeconds: 2,
            partialMinMs: 0,
            vadSilenceMs: 50,
        });
        const samples = new Float32Array(300);
        for (let i = 0; i < samples.length; i++) samples[i] = 0.2 + (i / 300) * 0.5;
        clock.push(samples);
        await clock.tick(250);
        expect(transcribePcm).toHaveBeenCalledTimes(1);
        expect(pcmCalls[0].length).toBe(200);
        expect(pcmCalls[0][0]).toBeCloseTo(samples[100]);
        expect(pcmCalls[0][199]).toBeCloseTo(samples[299]);
        expect(transcribe).not.toHaveBeenCalled();

        clock.push(new Float32Array(10));
        await clock.tick(1000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(atob(transcribe.mock.calls[0][0] as string).length).toBe(44 + 310 * 2);
        expect(finish).toHaveBeenCalledWith('长句完整');
    });

    it('keeps a short sentence identical to the full buffer', async () => {
        const pcmCalls: Float32Array[] = [];
        const transcribePcm = vi.fn(async (pcm: Float32Array) => {
            pcmCalls.push(pcm);
            return '短句';
        });
        const clock = createSkydivePartialClock({
            transcribe: vi.fn().mockResolvedValue('短句'),
            transcribePcm,
            hear: vi.fn().mockResolvedValue(undefined),
            finish: vi.fn().mockResolvedValue(undefined),
        }, { sampleRate: 100, windowSeconds: 6, partialMinMs: 0 });
        const samples = new Float32Array([0.2, 0.3, 0.4]);
        clock.push(samples);
        await clock.tick(250);
        expect(pcmCalls[0].length).toBe(3);
        expect(Array.from(pcmCalls[0])).toEqual([0.2, 0.3, 0.4].map((v) => Math.fround(v)));
    });

    it('discards a stale partial result by request id', async () => {
        const resolvers: Record<number, (value: string) => void> = {};
        const ids: number[] = [];
        const transcriber = createSkydivePCMTranscriber((_b64, _rate, reqId) => {
            ids.push(reqId);
            return new Promise<string>((resolve) => {
                resolvers[reqId] = resolve;
            });
        });
        const first = transcriber(new Float32Array([0.2]), 16000);
        const second = transcriber(new Float32Array([0.3]), 16000);
        resolveWith(resolvers, 2, '新结果');
        await expect(second).resolves.toBe('新结果');
        resolveWith(resolvers, 1, '旧结果');
        await expect(first).resolves.toBe('');
        expect(ids).toEqual([1, 2]);
    });
});

function resolveWith(resolvers: Record<number, (value: string) => void>, id: number, value: string) {
    const resolve = resolvers[id];
    if (resolve) resolve(value);
    else throw new Error('missing resolver ' + String(id));
}

describe('Skydive zero-model phrase shortcuts', () => {
    it('matches whole-sentence stop and cancel phrases only', () => {
        expect(skydiveStopPhrase('停')).toBe(true);
        expect(skydiveStopPhrase('停止。')).toBe(true);
        expect(skydiveStopPhrase('Stop')).toBe(true);
        expect(skydiveStopPhrase('别动了')).toBe(true);
        expect(skydiveStopPhrase('停止滚动')).toBe(false);
        expect(skydiveStopPhrase('你好')).toBe(false);
        expect(skydiveCancelMarkPhrase('取消')).toBe(true);
        expect(skydiveCancelMarkPhrase('清除标注。')).toBe(true);
        expect(skydiveCancelMarkPhrase('取消勾选')).toBe(false);
    });
});

describe('Skydive capture stop phrase shortcut', () => {
    const processors: Array<{ onaudioprocess: null | ((event: unknown) => void); connect(): void; disconnect(): void }> = [];
    const originalAudioContext = (window as unknown as { AudioContext?: unknown }).AudioContext;

    function installFakeAudio(sampleRate: number) {
        class FakeAudioContext {
            sampleRate = sampleRate;
            destination = {};
            createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
            createScriptProcessor() {
                const processor = { onaudioprocess: null as null | ((event: unknown) => void), connect() {}, disconnect() {} };
                processors.push(processor);
                return processor;
            }
            close() { return Promise.resolve(); }
        }
        Object.defineProperty(window, 'AudioContext', { configurable: true, value: FakeAudioContext });
    }

    afterEach(() => {
        processors.length = 0;
        vi.useRealTimers();
        if (originalAudioContext === undefined) {
            Reflect.deleteProperty(window, 'AudioContext');
        } else {
            Object.defineProperty(window, 'AudioContext', { configurable: true, value: originalAudioContext });
        }
        Reflect.deleteProperty(navigator, 'mediaDevices');
        Reflect.deleteProperty(window, 'go');
    });

    it('disarms on a stop phrase without calling hear or showing the phrase', async () => {
        vi.useFakeTimers();
        const disarm = vi.fn().mockResolvedValue({ seq: 2, armed: false, phase: 'off' });
        const hearPartial = vi.fn().mockResolvedValue(undefined);
        const transcribeWav = vi.fn().mockResolvedValue('停');
        Object.defineProperty(window, 'go', {
            configurable: true,
            value: {
                main: {
                    App: {
                        TranscribeAudioBase64: transcribeWav,
                        SkydiveHearPartial: hearPartial,
                        SkydiveFinishUtterance: vi.fn().mockResolvedValue(undefined),
                        SkydiveDisarm: disarm,
                    },
                },
            },
        });
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        installFakeAudio(16000);
        const onPartial = vi.fn();
        const cleanup = startSkydivePartialCapture({ onPartial, partialMinMs: 0 });
        for (let i = 0; i < 12; i++) await Promise.resolve();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
        await vi.advanceTimersByTimeAsync(250);
        for (let i = 0; i < 12; i++) await Promise.resolve();
        expect(transcribeWav).toHaveBeenCalledTimes(1);
        expect(hearPartial).not.toHaveBeenCalled();
        expect(disarm).toHaveBeenCalledTimes(1);
        expect(onPartial).not.toHaveBeenCalledWith('停');
        cleanup();
    });
});

function fakeStream() {
    const track = {
        stopped: false,
        onended: null as null | (() => void),
        stop() { this.stopped = true; },
        addEventListener() {},
    };
    const stream = {
        getTracks: () => [track],
        getAudioTracks: () => [track],
    };
    return { track, stream };
}

