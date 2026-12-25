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
        clock.push(new Float32Array(4799).fill(0.2));
        await clock.tick(250);
        expect(transcribe).not.toHaveBeenCalled();
        await clock.tick(900);
        expect(transcribe).not.toHaveBeenCalled();
        clock.push(new Float32Array(1).fill(0.2));
        await clock.tick(1000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(hear).toHaveBeenCalledWith('打开记事本');
    });

    it('does not transcribe pure silence before speech is detected', async () => {
        const transcribe = vi.fn().mockResolvedValue('Yeah.');
        const hear = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish: async () => {} });
        // A stale backend VAD speech callback while nothing is buffered must not
        // unlock partial ticks for the next silent stretch.
        clock.noteSpeechActive?.();
        // 16kHz: 5000 silent samples is past the 300ms partial minimum, but no speech occurred.
        clock.push(new Float32Array(5000));
        await clock.tick(1000);
        expect(transcribe).not.toHaveBeenCalled();
        expect(hear).not.toHaveBeenCalled();
        // Backend VAD reporting quiet speech with buffered audio unlocks partial ticks.
        clock.noteSpeechActive?.();
        transcribe.mockResolvedValueOnce('打开记事本');
        await clock.tick(1500);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(hear).toHaveBeenCalledWith('打开记事本');
        // After sentence discard, subsequent silence must stay quiet again.
        clock.discardSentence();
        clock.push(new Float32Array(5000));
        await clock.tick(2000);
        expect(transcribe).toHaveBeenCalledTimes(1);
    });

    it('adapts to steady ambient noise floor without masking real speech', async () => {
        const transcribe = vi.fn().mockResolvedValue('打开Word');
        const hear = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish: async () => {} });
        // Warm up with steady low ambient hum (0.012 < 0.015), raising noiseFloor
        // so effective threshold climbs to ~0.030.
        for (let i = 0; i < 10; i++) {
            clock.push(new Float32Array(1000).fill(0.012));
        }
        // Slight fan/desk hum bump at 0.020 (above static 0.015, below adapted ~0.030)
        // must not trigger transcription.
        clock.push(new Float32Array(5000).fill(0.02));
        await clock.tick(1000);
        expect(transcribe).not.toHaveBeenCalled();
        // Genuine speech (0.12) still crosses the adapted threshold immediately.
        clock.push(new Float32Array(1000).fill(0.12));
        await clock.tick(1500);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(hear).toHaveBeenCalledWith('打开Word');
    });

    it('drops far-field speech below calibrated nearFieldThreshold', async () => {
        const transcribe = vi.fn().mockResolvedValue('同事聊天');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, {
            sampleRate: 100,
            partialMinMs: 0,
            nearFieldThreshold: 0.06,
        });
        clock.push(new Float32Array(100).fill(0.03));
        clock.noteSpeechActive?.();
        clock.noteSpeechEnd();
        await clock.tick(500);
        expect(transcribe).not.toHaveBeenCalled();
        expect(finish).not.toHaveBeenCalled();
    });

    it('supports Push-to-Talk mode: buffers only while held and finalizes on release', async () => {
        const transcribe = vi.fn().mockResolvedValue('打开计算器');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, {
            sampleRate: 100,
            partialMinMs: 1000,
            captureMode: 'ptt',
        });
        // Ignored while PTT is not held.
        clock.push(new Float32Array(200).fill(0.2));
        await clock.tick(500);
        expect(transcribe).not.toHaveBeenCalled();
        // Hold PTT, speak, release -> immediate finalize.
        clock.setPTTActive?.(true);
        clock.push(new Float32Array(50).fill(0.2));
        clock.setPTTActive?.(false);
        await clock.tick(600);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(finish).toHaveBeenCalledWith('打开计算器');
    });

    it('enforces verifySpeakerPcm gate while letting stop phrases bypass', async () => {
        const transcribe = vi.fn()
            .mockResolvedValueOnce('帮我删文件')
            .mockResolvedValueOnce('停止');
        const finish = vi.fn().mockResolvedValue(undefined);
        const verifySpeakerPcm = vi.fn().mockResolvedValue(false);
        const clock = createSkydivePartialClock({ transcribe, hear: async () => {}, finish, verifySpeakerPcm }, {
            sampleRate: 100,
            vadSilenceMs: 50,
            partialMinMs: 1000,
        });
        // Non-owner command rejected.
        clock.push(new Float32Array(20).fill(0.2));
        clock.push(new Float32Array(10));
        await clock.tick(500);
        expect(verifySpeakerPcm).toHaveBeenCalledTimes(1);
        expect(finish).not.toHaveBeenCalled();
        // Emergency stop phrase bypasses speaker gate.
        clock.push(new Float32Array(20).fill(0.2));
        clock.push(new Float32Array(10));
        await clock.tick(1000);
        expect(finish).toHaveBeenCalledWith('停止');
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

    it('honors a backend VAD endpoint even when local RMS never crossed the threshold', async () => {
        const transcribe = vi.fn().mockResolvedValue('轻声说话');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, {
            sampleRate: 100,
            partialMinMs: 1000,
            vadSilenceMs: 100000,
        });
        clock.noteSpeechEnd();
        await clock.tick(1000);
        expect(transcribe).not.toHaveBeenCalled();
        // Quiet audio (RMS 0.001 < 0.015): only the backend VAD endpoint arrives.
        clock.push(new Float32Array(50).fill(0.001));
        clock.noteSpeechEnd();
        await clock.tick(2000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(finish).toHaveBeenCalledWith('轻声说话');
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
        expect(skydivePartialTextIsNoise('Yeah.')).toBe(true);
        expect(skydivePartialTextIsNoise('Yes.')).toBe(true);
        expect(skydivePartialTextIsNoise('Okay.')).toBe(true);
        expect(skydivePartialTextIsNoise('Right.')).toBe(true);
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

    it('keeps the whole sentence for finish on a >10s sentence while partials stay windowed', async () => {
        const pcmLengths: number[] = [];
        const transcribePcm = vi.fn(async (pcm: Float32Array) => {
            pcmLengths.push(pcm.length);
            return '当前窗口文字';
        });
        const transcribe = vi.fn().mockResolvedValue('完整长句文本');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, transcribePcm, hear, finish }, {
            sampleRate: 100,
            windowSeconds: 6,
            partialMinMs: 0,
            vadSilenceMs: 100000,
        });
        // 12s of speech at 100Hz: longer than the 6s partial window but under the 20s buffer cap.
        for (let i = 0; i < 12; i++) {
            clock.push(new Float32Array(100).fill(0.2));
            await clock.tick(250 * (i + 1));
        }
        expect(transcribePcm).toHaveBeenCalled();
        expect(pcmLengths.every((n) => n <= 600)).toBe(true);
        expect(pcmLengths[pcmLengths.length - 1]).toBe(600);
        expect(transcribe).not.toHaveBeenCalled();
        // Documented B2 fallback: the live display shows the current window text as-is.
        expect(hear).toHaveBeenCalledWith('当前窗口文字');
        clock.noteSpeechEnd();
        await clock.tick(4000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(atob(transcribe.mock.calls[0][0] as string).length).toBe(44 + 1200 * 2);
        expect(finish).toHaveBeenCalledWith('完整长句文本');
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

describe('Skydive cancel phrase sentence discard', () => {
    it('drops the cancelled sentence buffer so its audio never becomes a finish', async () => {
        const heard: string[] = [];
        const transcribe = vi.fn().mockResolvedValue('取消');
        const finish = vi.fn().mockResolvedValue(undefined);
        let clock: ReturnType<typeof createSkydivePartialClock>;
        clock = createSkydivePartialClock({
            transcribe,
            hear: async (text: string) => {
                heard.push(text);
                clock.discardSentence();
            },
            finish,
        }, { sampleRate: 1000, vadSilenceMs: 100, partialMinMs: 0 });
        // 200ms of loud speech: the partial tick hears the cancel phrase and
        // discards the sentence buffer.
        clock.push(new Float32Array(200).fill(0.5));
        await clock.tick(300);
        expect(heard).toEqual(['取消']);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(finish).not.toHaveBeenCalled();
        // Silence after the cancel would have tripped the RMS endpoint (and
        // an empty endpoint transcript falls back to lastHeardText) if the
        // cancelled sentence were still buffered.
        transcribe.mockResolvedValue('');
        clock.push(new Float32Array(200));
        await clock.tick(600);
        await clock.tick(900);
        expect(finish).not.toHaveBeenCalled();
        expect(heard).toEqual(['取消']);
    });

    it('drops an in-flight partial transcript when the sentence is discarded', async () => {
        const heard: string[] = [];
        let release: (value: string) => void = () => {};
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({
            transcribe: () => new Promise<string>((resolve) => { release = resolve; }),
            hear: async (text: string) => { heard.push(text); },
            finish,
        }, { sampleRate: 1000, vadSilenceMs: 100, partialMinMs: 0 });
        clock.push(new Float32Array(50).fill(0.5));
        const pending = clock.tick(300);
        await Promise.resolve();
        clock.discardSentence();
        release('打开记事本');
        await pending;
        expect(heard).toEqual([]);
        expect(finish).not.toHaveBeenCalled();
    });
});

describe('Skydive endpoint sentence handoff', () => {
    it('keeps audio that arrived while the endpoint transcribes for the next sentence', async () => {
        let resolveFirst: (value: string) => void = () => {};
        const transcribe = vi.fn(() => new Promise<string>((resolve) => { resolveFirst = resolve; }));
        const heard: string[] = [];
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({
            transcribe,
            hear: async (text: string) => { heard.push(text); },
            finish,
        }, { sampleRate: 1000, vadSilenceMs: 100, partialMinMs: 0 });
        clock.push(new Float32Array(100).fill(0.5));
        clock.push(new Float32Array(150));
        const endpoint = clock.tick(300);
        await Promise.resolve();
        // The user starts the next sentence while the endpoint transcribes.
        clock.push(new Float32Array(80).fill(0.5));
        resolveFirst('第一句');
        await endpoint;
        expect(finish).toHaveBeenCalledWith('第一句');
        expect(transcribe).toHaveBeenCalledTimes(1);
        transcribe.mockImplementationOnce(() => Promise.resolve('第二句'));
        await clock.tick(700);
        expect(transcribe).toHaveBeenCalledTimes(2);
        expect(heard).toEqual(['第二句']);
    });
});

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

    it('discards the cancelled sentence and resets VAD so old audio never becomes a finish', async () => {
        vi.useFakeTimers();
        const hearPartial = vi.fn().mockResolvedValue(undefined);
        const finishUtterance = vi.fn().mockResolvedValue(undefined);
        const transcribeWav = vi.fn().mockResolvedValueOnce('取消').mockResolvedValue('');
        const vadFeed = vi.fn().mockResolvedValue({ ended: false, speech: true });
        const disarm = vi.fn().mockResolvedValue({ seq: 2, armed: false, phase: 'off' });
        Object.defineProperty(window, 'go', {
            configurable: true,
            value: {
                main: {
                    App: {
                        TranscribeAudioBase64: transcribeWav,
                        SkydiveHearPartial: hearPartial,
                        SkydiveFinishUtterance: finishUtterance,
                        SkydiveDisarm: disarm,
                        SkydiveVADFeed: vadFeed,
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
        const onCancelMark = vi.fn();
        const cleanup = startSkydivePartialCapture({ onPartial, onCancelMark, partialMinMs: 0 });
        for (let i = 0; i < 12; i++) await Promise.resolve();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(4096).fill(0.2) } });
        await vi.advanceTimersByTimeAsync(250);
        for (let i = 0; i < 30; i++) await Promise.resolve();
        expect(transcribeWav).toHaveBeenCalledTimes(1);
        expect(hearPartial).toHaveBeenCalledWith('取消');
        expect(onPartial).not.toHaveBeenCalledWith('取消');
        expect(onCancelMark).toHaveBeenCalledTimes(1);
        expect(disarm).not.toHaveBeenCalled();
        expect(vadFeed).toHaveBeenCalledWith('', 16000, true);
        // More than the 800ms RMS silence window: without the discard this
        // endpoint would fall back to the cancelled partial text and finish it.
        for (let i = 0; i < 4; i++) {
            processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(4096) } });
        }
        await vi.advanceTimersByTimeAsync(2000);
        for (let i = 0; i < 30; i++) await Promise.resolve();
        expect(finishUtterance).not.toHaveBeenCalled();
        expect(hearPartial).toHaveBeenCalledTimes(1);
        cleanup();
    });

    it('resets VAD when a cancel-mark phrase arrives at the sentence endpoint', async () => {
        vi.useFakeTimers();
        const finishUtterance = vi.fn().mockResolvedValue(undefined);
        const transcribeWav = vi.fn().mockResolvedValue('取消');
        const vadFeed = vi.fn().mockResolvedValue({ ended: false, speech: true });
        const disarm = vi.fn().mockResolvedValue({ seq: 2, armed: false, phase: 'off' });
        Object.defineProperty(window, 'go', {
            configurable: true,
            value: {
                main: {
                    App: {
                        TranscribeAudioBase64: transcribeWav,
                        SkydiveHearPartial: vi.fn().mockResolvedValue(undefined),
                        SkydiveFinishUtterance: finishUtterance,
                        SkydiveDisarm: disarm,
                        SkydiveVADFeed: vadFeed,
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
        const onCancelMark = vi.fn();
        // A high partial minimum keeps the regular tick path quiet so the
        // silence endpoint is the only transcribe call.
        const cleanup = startSkydivePartialCapture({ onPartial, onCancelMark, partialMinMs: 100000 });
        for (let i = 0; i < 12; i++) await Promise.resolve();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(4096).fill(0.2) } });
        for (let i = 0; i < 4; i++) {
            processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(4096) } });
        }
        await vi.advanceTimersByTimeAsync(250);
        for (let i = 0; i < 40; i++) await Promise.resolve();
        expect(transcribeWav).toHaveBeenCalledTimes(1);
        expect(finishUtterance).toHaveBeenCalledWith('取消');
        expect(onPartial).not.toHaveBeenCalledWith('取消');
        expect(onCancelMark).toHaveBeenCalledTimes(1);
        expect(vadFeed).toHaveBeenCalledWith('', 16000, true);
        expect(disarm).not.toHaveBeenCalled();
        cleanup();
    });

    it('disarms on a stop phrase at the sentence endpoint too', async () => {
        vi.useFakeTimers();
        const disarm = vi.fn().mockResolvedValue({ seq: 2, armed: false, phase: 'off' });
        const finishUtterance = vi.fn().mockResolvedValue(undefined);
        const transcribeWav = vi.fn().mockResolvedValue('停');
        Object.defineProperty(window, 'go', {
            configurable: true,
            value: {
                main: {
                    App: {
                        TranscribeAudioBase64: transcribeWav,
                        SkydiveHearPartial: vi.fn().mockResolvedValue(undefined),
                        SkydiveFinishUtterance: finishUtterance,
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
        // A high partial minimum keeps the regular tick path quiet so the
        // silence endpoint is the only transcribe call.
        const cleanup = startSkydivePartialCapture({ onPartial, partialMinMs: 100000 });
        for (let i = 0; i < 12; i++) await Promise.resolve();
        expect(processors.length).toBe(1);
        const speech = new Float32Array(4096).fill(0.2);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => speech } });
        for (let i = 0; i < 4; i++) {
            processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(4096) } });
        }
        await vi.advanceTimersByTimeAsync(250);
        for (let i = 0; i < 12; i++) await Promise.resolve();
        expect(transcribeWav).toHaveBeenCalledTimes(1);
        expect(finishUtterance).not.toHaveBeenCalled();
        expect(disarm).toHaveBeenCalledTimes(1);
        expect(onPartial).not.toHaveBeenCalledWith('停');
        cleanup();
    });

    it('constructs AudioWorkletNode with the audio context and uses worklet chunks', async () => {
        vi.useFakeTimers();
        const transcribeWav = vi.fn().mockResolvedValue('打开记事本');
        const hearPartial = vi.fn().mockResolvedValue(undefined);
        Object.defineProperty(window, 'go', {
            configurable: true,
            value: {
                main: {
                    App: {
                        TranscribeAudioBase64: transcribeWav,
                        SkydiveHearPartial: hearPartial,
                        SkydiveFinishUtterance: vi.fn().mockResolvedValue(undefined),
                        SkydiveDisarm: vi.fn().mockResolvedValue({ seq: 2, armed: false, phase: 'off' }),
                    },
                },
            },
        });
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const addModule = vi.fn().mockResolvedValue(undefined);
        let contextInstance: unknown = null;
        class WorkletFakeAudioContext {
            sampleRate = 16000;
            destination = {};
            audioWorklet = { addModule };
            constructor() { contextInstance = this; }
            createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
            createScriptProcessor() {
                const processor = { onaudioprocess: null as null | ((event: unknown) => void), connect() {}, disconnect() {} };
                processors.push(processor);
                return processor;
            }
            close() { return Promise.resolve(); }
        }
        const constructed: unknown[][] = [];
        const nodes: Array<{ port: { onmessage: null | ((event: unknown) => void); close(): void }; connect(): void; disconnect(): void }> = [];
        class FakeWorkletNode {
            port = { onmessage: null as null | ((event: unknown) => void), close() {} };
            constructor(...args: unknown[]) { constructed.push(args); nodes.push(this); }
            connect() {}
            disconnect() {}
        }
        const origCreate = URL.createObjectURL;
        const origRevoke = URL.revokeObjectURL;
        Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: vi.fn(() => 'blob:skydive') });
        Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() });
        Object.defineProperty(window, 'AudioContext', { configurable: true, value: WorkletFakeAudioContext });
        Object.defineProperty(window, 'AudioWorkletNode', { configurable: true, value: FakeWorkletNode });
        try {
            const cleanup = startSkydivePartialCapture({ partialMinMs: 0 });
            for (let i = 0; i < 24; i++) await Promise.resolve();
            expect(addModule).toHaveBeenCalledTimes(1);
            expect(constructed.length).toBe(1);
            expect(constructed[0][0]).toBe(contextInstance);
            expect(constructed[0][1]).toBe('skydive-capture');
            expect(processors.length).toBe(0);
            nodes[0].port.onmessage?.({ data: new Float32Array(4096).fill(0.2) });
            await vi.advanceTimersByTimeAsync(250);
            for (let i = 0; i < 12; i++) await Promise.resolve();
            expect(transcribeWav).toHaveBeenCalled();
            expect(hearPartial).toHaveBeenCalledWith('打开记事本');
            expect(processors.length).toBe(0);
            cleanup();
        } finally {
            if (origCreate === undefined) Reflect.deleteProperty(URL, 'createObjectURL');
            else Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: origCreate });
            if (origRevoke === undefined) Reflect.deleteProperty(URL, 'revokeObjectURL');
            else Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: origRevoke });
            Reflect.deleteProperty(window, 'AudioWorkletNode');
        }
    });

    it('falls back to ScriptProcessor when AudioWorklet setup fails', async () => {
        vi.useFakeTimers();
        const transcribeWav = vi.fn().mockResolvedValue('打开记事本');
        const hearPartial = vi.fn().mockResolvedValue(undefined);
        Object.defineProperty(window, 'go', {
            configurable: true,
            value: {
                main: {
                    App: {
                        TranscribeAudioBase64: transcribeWav,
                        SkydiveHearPartial: hearPartial,
                        SkydiveFinishUtterance: vi.fn().mockResolvedValue(undefined),
                        SkydiveDisarm: vi.fn().mockResolvedValue({ seq: 2, armed: false, phase: 'off' }),
                    },
                },
            },
        });
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const addModule = vi.fn().mockRejectedValue(new Error('worklet unavailable'));
        class WorkletFakeAudioContext {
            sampleRate = 16000;
            destination = {};
            audioWorklet = { addModule };
            createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
            createScriptProcessor() {
                const processor = { onaudioprocess: null as null | ((event: unknown) => void), connect() {}, disconnect() {} };
                processors.push(processor);
                return processor;
            }
            close() { return Promise.resolve(); }
        }
        class FakeWorkletNode {
            port = { onmessage: null as null | ((event: unknown) => void), close() {} };
            connect() {}
            disconnect() {}
        }
        const origCreate = URL.createObjectURL;
        const origRevoke = URL.revokeObjectURL;
        Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: vi.fn(() => 'blob:skydive') });
        Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() });
        Object.defineProperty(window, 'AudioContext', { configurable: true, value: WorkletFakeAudioContext });
        Object.defineProperty(window, 'AudioWorkletNode', { configurable: true, value: FakeWorkletNode });
        try {
            const cleanup = startSkydivePartialCapture({ partialMinMs: 0 });
            for (let i = 0; i < 24; i++) await Promise.resolve();
            expect(addModule).toHaveBeenCalledTimes(1);
            expect(processors.length).toBe(1);
            processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
            await vi.advanceTimersByTimeAsync(250);
            for (let i = 0; i < 12; i++) await Promise.resolve();
            expect(transcribeWav).toHaveBeenCalled();
            expect(hearPartial).toHaveBeenCalledWith('打开记事本');
            cleanup();
        } finally {
            if (origCreate === undefined) Reflect.deleteProperty(URL, 'createObjectURL');
            else Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: origCreate });
            if (origRevoke === undefined) Reflect.deleteProperty(URL, 'revokeObjectURL');
            else Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: origRevoke });
            Reflect.deleteProperty(window, 'AudioWorkletNode');
        }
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

