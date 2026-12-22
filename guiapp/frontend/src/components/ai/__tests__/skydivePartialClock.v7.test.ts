import { afterEach, describe, expect, it, vi } from 'vitest';
import { startSkydivePartialCapture } from '../skydivePartialClock';

// Capture liveness (2026-12-20): the AudioWorklet path started shipping live
// in this build; a WebView2 where it attaches but never fires used to leave
// Skydive armed and deaf — no chunks, so no waveform and no recognition, with
// no error anywhere. These tests pin the ladder: loud no-op branches, the
// worklet handover to the assistant-proven ScriptProcessor graph, and the
// fatal no-data report when nothing delivers.

interface FakeProcessor {
    onaudioprocess: null | ((event: unknown) => void);
    connect(): void;
    disconnect(): void;
}

interface FakeStage {
    processors: FakeProcessor[];
    workletNodes: Array<{ port: { onmessage: null | ((event: unknown) => void); close(): void }; connect(): void; disconnect(): void }>;
}

function fakeStream(muted = false) {
    const track = {
        stopped: false,
        muted,
        readyState: 'live',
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

/** AudioContext stand-in with BOTH attach paths: audioWorklet.addModule resolves
 *  and AudioWorkletNode construction succeeds, so the capture takes the worklet
 *  branch that a real WebView2 takes. ScriptProcessor nodes are recorded so a
 *  test can drive (and count) the handover target. */
function installFakeAudio(sampleRate: number, stage: FakeStage, withWorklet: boolean) {
    class FakeAudioContext {
        sampleRate = sampleRate;
        destination = {};
        state = 'running';
        audioWorklet = withWorklet ? { addModule: () => Promise.resolve() } : undefined;
        resume() { return Promise.resolve(); }
        createMediaStreamSource() {
            return {
                connect() {},
                disconnect() {},
            };
        }
        createScriptProcessor() {
            const processor: FakeProcessor = {
                onaudioprocess: null,
                connect() {},
                disconnect() {},
            };
            stage.processors.push(processor);
            return processor;
        }
        close() { return Promise.resolve(); }
    }
    Object.defineProperty(window, 'AudioContext', { configurable: true, value: FakeAudioContext });
    if (withWorklet) {
        class FakeAudioWorkletNode {
            port = {
                onmessage: null as null | ((event: unknown) => void),
                close() {},
            };
            connect() {}
            disconnect() {}
            constructor(_ctx: unknown, _name: string) {
                stage.workletNodes.push(this);
            }
        }
        Object.defineProperty(window, 'AudioWorkletNode', { configurable: true, value: FakeAudioWorkletNode });
    }
}

function installBindings(extra: Record<string, unknown> = {}) {
    Object.defineProperty(window, 'go', {
        configurable: true,
        value: {
            main: {
                App: {
                    TranscribeAudioBase64: vi.fn().mockResolvedValue(''),
                    SkydiveHearPartial: vi.fn().mockResolvedValue(undefined),
                    SkydiveFinishUtterance: vi.fn().mockResolvedValue(undefined),
                    SkydiveDisarm: vi.fn().mockResolvedValue(undefined),
                    SkydiveCaptureStage: vi.fn().mockResolvedValue(undefined),
                    ...extra,
                },
            },
        },
    });
}

function stageRecords(): Array<[string, string]> {
    const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const captureStage = app?.SkydiveCaptureStage as unknown as { mock?: { calls: Array<[string, string]> } } | undefined;
    return captureStage?.mock?.calls ?? [];
}

async function settle(microtasks = 12) {
    for (let i = 0; i < microtasks; i++) await Promise.resolve();
}

describe('Skydive capture liveness ladder', () => {
    const processors: FakeProcessor[] = [];
    const workletNodes: FakeStage['workletNodes'] = [];
    const originalAudioContext = (window as unknown as { AudioContext?: unknown }).AudioContext;
    const originalWorklet = (window as unknown as { AudioWorkletNode?: unknown }).AudioWorkletNode;

    afterEach(() => {
        processors.length = 0;
        workletNodes.length = 0;
        vi.useRealTimers();
        if (originalAudioContext === undefined) {
            Reflect.deleteProperty(window, 'AudioContext');
        } else {
            Object.defineProperty(window, 'AudioContext', { configurable: true, value: originalAudioContext });
        }
        if (originalWorklet === undefined) {
            Reflect.deleteProperty(window, 'AudioWorkletNode');
        } else {
            Object.defineProperty(window, 'AudioWorkletNode', { configurable: true, value: originalWorklet });
        }
        Reflect.deleteProperty(navigator, 'mediaDevices');
        Reflect.deleteProperty(window, 'go');
    });

    it('reports a fatal error when the environment has no mediaDevices at all', () => {
        Reflect.deleteProperty(navigator, 'mediaDevices');
        const onFatal = vi.fn();
        startSkydivePartialCapture({ onFatal });
        expect(onFatal).toHaveBeenCalledTimes(1);
        expect(String(onFatal.mock.calls[0][0])).toContain('不能采集麦克风');
    });

    it('fires onReady once the audio graph and partial timer are live', async () => {
        vi.useFakeTimers();
        const stage: FakeStage = { processors, workletNodes };
        installFakeAudio(16000, stage, true);
        installBindings();
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const onReady = vi.fn();
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onReady, onFatal });
        expect(onReady).not.toHaveBeenCalled();
        await settle();
        expect(onFatal).not.toHaveBeenCalled();
        expect(workletNodes.length).toBe(1);
        expect(onReady).toHaveBeenCalledTimes(1);
        await vi.advanceTimersByTimeAsync(500);
        expect(onReady).toHaveBeenCalledTimes(1);
        cleanup();
    });

    it('hands the mic to the ScriptProcessor when a worklet attaches but never delivers', async () => {
        vi.useFakeTimers();
        const stage: FakeStage = { processors, workletNodes };
        installFakeAudio(16000, stage, true);
        const transcribeWav = vi.fn().mockResolvedValue('打开记事本');
        const hearPartial = vi.fn().mockResolvedValue(undefined);
        installBindings({
            TranscribeAudioBase64: transcribeWav,
            SkydiveHearPartial: hearPartial,
        });
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const onFatal = vi.fn();
        const onPartial = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal, onPartial, partialMinMs: 0 });
        await settle();
        // The worklet attached; nothing fell back yet.
        expect(workletNodes.length).toBe(1);
        expect(processors.length).toBe(0);
        // Two seconds of silence from a "live" worklet: the handover must run,
        // not leave a deaf session behind a 聆听中 chip.
        await vi.advanceTimersByTimeAsync(2000);
        await settle();
        expect(onFatal).not.toHaveBeenCalled();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
        await vi.advanceTimersByTimeAsync(250);
        await settle();
        expect(transcribeWav).toHaveBeenCalledTimes(1);
        expect(hearPartial).toHaveBeenCalledWith('打开记事本');
        const stages = stageRecords();
        expect(stages.some(([name]) => name === 'worklet')).toBe(true);
        expect(stages.some(([name]) => name === 'script-processor')).toBe(true);
        expect(stages.some(([name, detail]) => name === 'handover' && detail.includes('worklet-no-data'))).toBe(true);
        cleanup();
    });

    it('fails loudly when neither the worklet nor the ScriptProcessor ever delivers', async () => {
        vi.useFakeTimers();
        const stage: FakeStage = { processors, workletNodes };
        installFakeAudio(16000, stage, false);
        installBindings();
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal, partialMinMs: 0 });
        await settle();
        expect(processors.length).toBe(1);
        await vi.advanceTimersByTimeAsync(2000);
        await settle();
        expect(onFatal).toHaveBeenCalledTimes(1);
        expect(String(onFatal.mock.calls[0][0])).toContain('没有音频数据');
        // A failed capture releases the microphone.
        expect(stream.getTracks()[0].stopped).toBe(true);
        cleanup();
    });

    it('names a muted or privacy-blocked microphone in the fatal report', async () => {
        vi.useFakeTimers();
        const stage: FakeStage = { processors, workletNodes };
        installFakeAudio(16000, stage, false);
        installBindings();
        const { stream } = fakeStream(true);
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal, partialMinMs: 0 });
        await settle();
        await vi.advanceTimersByTimeAsync(2000);
        await settle();
        expect(onFatal).toHaveBeenCalledTimes(1);
        expect(String(onFatal.mock.calls[0][0])).toContain('静音');
        cleanup();
    });

    it('hands over when a worklet delivers and then stalls, and keeps transcribing', async () => {
        vi.useFakeTimers();
        const stage: FakeStage = { processors, workletNodes };
        installFakeAudio(16000, stage, true);
        const transcribeWav = vi.fn().mockResolvedValue('继续这句话');
        const hearPartial = vi.fn().mockResolvedValue(undefined);
        installBindings({
            TranscribeAudioBase64: transcribeWav,
            SkydiveHearPartial: hearPartial,
        });
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const cleanup = startSkydivePartialCapture({ onPartial: vi.fn(), partialMinMs: 0 });
        await settle();
        expect(workletNodes.length).toBe(1);
        // A healthy start: one chunk through the worklet, then the audio thread
        // goes silent (the WebView2 occlusion failure mode).
        const deliver = (node: { port: { onmessage: null | ((event: unknown) => void) } }) => {
            node.port.onmessage?.({ data: new Float32Array(4096).fill(0.1) });
        };
        deliver(workletNodes[0]);
        await vi.advanceTimersByTimeAsync(2500);
        await settle();
        expect(processors.length).toBe(0);
        // The stall watchdog fires at chunk+5s: the handover must switch paths.
        await vi.advanceTimersByTimeAsync(2500);
        await settle();
        expect(processors.length).toBe(1);
        processors[0].onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array([0.2, 0.2]) } });
        await vi.advanceTimersByTimeAsync(250);
        await settle();
        expect(hearPartial).toHaveBeenCalledWith('继续这句话');
        const stages = stageRecords();
        expect(stages.some(([name, detail]) => name === 'handover' && detail.includes('worklet-stalled'))).toBe(true);
        cleanup();
    });

    it('fails within the first-chunk bound when the handover target is dead too', async () => {
        vi.useFakeTimers();
        const stage: FakeStage = { processors, workletNodes };
        installFakeAudio(16000, stage, true);
        installBindings();
        const { stream } = fakeStream();
        Object.defineProperty(navigator, 'mediaDevices', {
            configurable: true,
            value: { getUserMedia: vi.fn().mockResolvedValue(stream) },
        });
        const onFatal = vi.fn();
        const cleanup = startSkydivePartialCapture({ onFatal, partialMinMs: 0 });
        await settle();
        expect(workletNodes.length).toBe(1);
        // Healthy start, then silence: stall handover at chunk+5s.
        workletNodes[0].port.onmessage?.({ data: new Float32Array(4096).fill(0.1) });
        await vi.advanceTimersByTimeAsync(5000);
        await settle();
        expect(processors.length).toBe(1);
        expect(onFatal).not.toHaveBeenCalled();
        // The handover reset the chunk count, so the re-armed first-chunk
        // watchdog owns the new path's liveness: 1ms short of the 2s bound
        // nothing is said yet...
        await vi.advanceTimersByTimeAsync(1999);
        await settle();
        expect(onFatal).not.toHaveBeenCalled();
        // ...and at the bound the dead second path fails loudly instead of
        // waiting for another stall tick.
        await vi.advanceTimersByTimeAsync(1);
        await settle();
        expect(onFatal).toHaveBeenCalledTimes(1);
        expect(String(onFatal.mock.calls[0][0])).toContain('没有音频数据');
        cleanup();
    });
});
