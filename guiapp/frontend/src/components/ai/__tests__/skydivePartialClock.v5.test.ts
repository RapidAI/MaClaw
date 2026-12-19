import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const appMocks = vi.hoisted(() => ({
    TranscribeAudioBase64: vi.fn(),
    SkydiveHearPartial: vi.fn(),
    SkydiveFinishUtterance: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    TranscribeAudioBase64: appMocks.TranscribeAudioBase64,
    SkydiveHearPartial: appMocks.SkydiveHearPartial,
    SkydiveFinishUtterance: appMocks.SkydiveFinishUtterance,
}));

import { createSkydivePartialClock, skydiveEncodeWavB64, startSkydivePartialCapture } from '../skydivePartialClock';
import { openSkydiveMicrophone, SKYDIVE_MIC_ENDED_ERROR, SKYDIVE_MIC_TIMEOUT_ERROR } from '../skydiveMicrophone';

function setMediaDevices(getUserMedia: unknown) {
    Object.defineProperty(navigator, 'mediaDevices', {
        configurable: true,
        value: { getUserMedia },
    });
}

async function flushMicrotasks(times = 8) {
    for (let i = 0; i < times; i++) await Promise.resolve();
}

function fakeStream() {
    const listeners: Record<string, Array<() => void>> = {};
    const track = {
        stopped: false,
        onended: null as null | (() => void),
        stop() { this.stopped = true; },
        addEventListener(name: string, fn: () => void) {
            (listeners[name] ||= []).push(fn);
        },
    };
    const stream = {
        getTracks: () => [track],
        getAudioTracks: () => [track],
    };
    return { track, stream, listeners };
}

const originalAudioContext = (window as unknown as { AudioContext?: unknown }).AudioContext;
const processors: Array<{ onaudioprocess: null | ((event: unknown) => void) }> = [];

function installAudioContext(sampleRate: number) {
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

beforeEach(() => {
    processors.length = 0;
    appMocks.TranscribeAudioBase64.mockReset();
    appMocks.SkydiveHearPartial.mockReset();
    appMocks.SkydiveFinishUtterance.mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
    vi.useRealTimers();
    if (originalAudioContext === undefined) {
        Reflect.deleteProperty(window, 'AudioContext');
    } else {
        Object.defineProperty(window, 'AudioContext', { configurable: true, value: originalAudioContext });
    }
    Reflect.deleteProperty(navigator, 'mediaDevices');
});

describe('Skydive partial clock VAD and buffers', () => {
    it('cuts a sentence on silence, finishes it and clears the buffer', async () => {
        const transcribe = vi.fn()
            .mockResolvedValueOnce('第一句话')
            .mockResolvedValueOnce('第二句话');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, { sampleRate: 100, vadSilenceMs: 80, partialMinMs: 0 });
        clock.push(new Float32Array(10).fill(0.2));
        clock.push(new Float32Array(8));
        await clock.tick(1000);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(hear).not.toHaveBeenCalled();
        expect(finish).toHaveBeenCalledWith('第一句话');
        expect(atob(transcribe.mock.calls[0][0] as string).length).toBe(44 + 18 * 2);

        clock.push(new Float32Array(5).fill(0.2));
        await clock.tick(1250);
        expect(transcribe).toHaveBeenCalledTimes(2);
        expect(hear).toHaveBeenCalledWith('第二句话');
        expect(atob(transcribe.mock.calls[1][0] as string).length).toBe(44 + 5 * 2);
        expect(finish).toHaveBeenCalledTimes(1);
    });

    it('falls back to the last heard partial when the endpoint text is empty', async () => {
        const transcribe = vi.fn()
            .mockResolvedValueOnce('打开记事本')
            .mockResolvedValueOnce('');
        const hear = vi.fn().mockResolvedValue(undefined);
        const finish = vi.fn().mockResolvedValue(undefined);
        const clock = createSkydivePartialClock({ transcribe, hear, finish }, { sampleRate: 100, vadSilenceMs: 80, partialMinMs: 0 });
        clock.push(new Float32Array(5).fill(0.2));
        await clock.tick(250);
        expect(hear).toHaveBeenCalledWith('打开记事本');
        clock.push(new Float32Array(8));
        await clock.tick(1000);
        expect(finish).toHaveBeenCalledWith('打开记事本');
    });

    it('keeps at most 20 seconds of audio in the buffer', async () => {
        const transcribe = vi.fn().mockResolvedValue('');
        const clock = createSkydivePartialClock(
            { transcribe, hear: async () => {}, finish: async () => {} },
            { sampleRate: 100 },
        );
        clock.push(new Float32Array(2500).fill(0.2));
        await clock.tick(250);
        expect(transcribe).toHaveBeenCalledTimes(1);
        expect(atob(transcribe.mock.calls[0][0] as string).length).toBe(44 + 2000 * 2);
    });

    it('writes the actual sample rate into the wav header', async () => {
        const header = Uint8Array.from(atob(skydiveEncodeWavB64(new Float32Array([0, 1]), 48000)), (c) => c.charCodeAt(0));
        const view = new DataView(header.buffer);
        expect(view.getUint32(24, true)).toBe(48000);
        expect(view.getUint32(28, true)).toBe(96000);

        const transcribe = vi.fn().mockResolvedValue('');
        const clock = createSkydivePartialClock(
            { transcribe, hear: async () => {}, finish: async () => {} },
            { sampleRate: 44100, partialMinMs: 0 },
        );
        clock.push(new Float32Array([0.2, 0.2]));
        await clock.tick(250);
        const raw = Uint8Array.from(atob(transcribe.mock.calls[0][0] as string), (c) => c.charCodeAt(0));
        expect(new DataView(raw.buffer).getUint32(24, true)).toBe(44100);
    });

    it('catches transcribe and finish errors and cancel never calls finish', async () => {
        const onError = vi.fn();
        const transcribe = vi.fn().mockRejectedValue(new Error('asr failed'));
        const finish = vi.fn().mockRejectedValue(new Error('finish failed'));
        const clock = createSkydivePartialClock({ transcribe, hear: async () => {}, finish, onError }, { partialMinMs: 0 });
        clock.push(new Float32Array([0.2, 0.2]));
        await expect(clock.tick(250)).resolves.toBeUndefined();
        expect(onError).toHaveBeenCalledWith(expect.objectContaining({ message: 'asr failed' }));

        const cancelClock = createSkydivePartialClock({ transcribe, hear: async () => {}, finish, onError }, { partialMinMs: 0 });
        finish.mockClear();
        cancelClock.push(new Float32Array([0.2]));
        cancelClock.cancel();
        await cancelClock.tick(500);
        expect(finish).not.toHaveBeenCalled();

        await expect(clock.end('结束')).resolves.toBeUndefined();
        expect(onError).toHaveBeenCalledWith(expect.objectContaining({ message: 'finish failed' }));
    });
});

describe('Skydive microphone capture', () => {
    it('rejects a denied microphone and times out after 8s', async () => {
        setMediaDevices(vi.fn().mockRejectedValue(new Error('Permission denied')));
        await expect(openSkydiveMicrophone(50)).rejects.toThrow('Permission denied');

        vi.useFakeTimers();
        let resolveStream: (stream: unknown) => void = () => {};
        const getUserMedia = vi.fn(() => new Promise((resolve) => { resolveStream = resolve; }));
        setMediaDevices(getUserMedia);
        const pending = openSkydiveMicrophone(8000);
        const assertion = expect(pending).rejects.toThrow(SKYDIVE_MIC_TIMEOUT_ERROR);
        await vi.advanceTimersByTimeAsync(8000);
        await assertion;
        const stop = vi.fn();
        resolveStream({ getTracks: () => [{ stop }] });
        await flushMicrotasks();
        expect(stop).toHaveBeenCalled();
    });

    it('reports a denied microphone through onFatal', async () => {
        setMediaDevices(vi.fn().mockRejectedValue(new Error('Permission denied')));
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal });
        await flushMicrotasks();
        expect(onFatal).toHaveBeenCalledWith(expect.objectContaining({ message: 'Permission denied' }));
        cleanup();
    });

    it('times out the capture with the 8s microphone message', async () => {
        vi.useFakeTimers();
        setMediaDevices(vi.fn(() => new Promise(() => {})));
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal });
        await flushMicrotasks();
        await vi.advanceTimersByTimeAsync(7999);
        expect(onFatal).not.toHaveBeenCalled();
        await vi.advanceTimersByTimeAsync(1);
        expect(onFatal).toHaveBeenCalledWith(expect.objectContaining({ message: SKYDIVE_MIC_TIMEOUT_ERROR }));
        cleanup();
    });

    it('uses the audio context sample rate and stops on track end', async () => {
        vi.useFakeTimers();
        const { track, stream, listeners } = fakeStream();
        setMediaDevices(vi.fn().mockResolvedValue(stream));
        installAudioContext(48000);
        appMocks.TranscribeAudioBase64.mockResolvedValue('你好');
        appMocks.SkydiveHearPartial.mockResolvedValue(undefined);
        const onFatal = vi.fn();
        const onError = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal, onError, partialMinMs: 0 });
        await flushMicrotasks();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
        await vi.advanceTimersByTimeAsync(250);
        await flushMicrotasks();
        expect(appMocks.TranscribeAudioBase64).toHaveBeenCalledTimes(1);
        const raw = Uint8Array.from(
            atob(appMocks.TranscribeAudioBase64.mock.calls[0][0] as string),
            (c) => c.charCodeAt(0),
        );
        expect(new DataView(raw.buffer).getUint32(24, true)).toBe(48000);
        expect(appMocks.SkydiveHearPartial).toHaveBeenCalledWith('你好');

        expect(track.stopped).toBe(false);
        actTrackEnded(listeners, track);
        expect(onFatal).toHaveBeenCalledWith(expect.objectContaining({ message: SKYDIVE_MIC_ENDED_ERROR }));
        expect(track.stopped).toBe(true);
        cleanup();
    });

    it('does not report skydive is off while capturing, but reports other errors', async () => {
        vi.useFakeTimers();
        const { track, stream } = fakeStream();
        setMediaDevices(vi.fn().mockResolvedValue(stream));
        installAudioContext(16000);
        appMocks.TranscribeAudioBase64.mockResolvedValueOnce('测试').mockRejectedValueOnce(new Error('识别人声失败'));
        appMocks.SkydiveHearPartial.mockRejectedValueOnce(new Error('skydive is off'));
        const onError = vi.fn();
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onError, onFatal, partialMinMs: 0 });
        await flushMicrotasks();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
        await vi.advanceTimersByTimeAsync(250);
        await flushMicrotasks();
        expect(appMocks.SkydiveHearPartial).toHaveBeenCalled();
        expect(onError).not.toHaveBeenCalled();
        expect(onFatal).not.toHaveBeenCalled();

        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
        await vi.advanceTimersByTimeAsync(250);
        await flushMicrotasks();
        expect(onError).toHaveBeenCalledWith(expect.objectContaining({ message: '识别人声失败' }));
        expect(onFatal).not.toHaveBeenCalled();
        expect(track.stopped).toBe(false);
        cleanup();
        expect(track.stopped).toBe(true);
    });
});

function actTrackEnded(
    listeners: Record<string, Array<() => void>>,
    track: { onended: null | (() => void) },
) {
    const handler = track.onended || (listeners.ended && listeners.ended[0]);
    if (!handler) throw new Error('no ended handler registered');
    handler();
}
