import { SkydiveFinishUtterance, SkydiveHearPartial, TranscribeAudioBase64 } from '../../../wailsjs/go/main/App';
import { openSkydiveMicrophone, SKYDIVE_MIC_ENDED_ERROR, SKYDIVE_MIC_OPEN_TIMEOUT_MS } from './skydiveMicrophone';

export const SKYDIVE_PARTIAL_INTERVAL_MS = 250;
export { SKYDIVE_MIC_OPEN_TIMEOUT_MS };
export const SKYDIVE_MAX_BUFFER_SECONDS = 20;
export const SKYDIVE_VAD_RMS_THRESHOLD = 0.015;
export const SKYDIVE_VAD_SILENCE_MS = 800;
export const SKYDIVE_DEFAULT_SAMPLE_RATE = 16000;

export function skydivePartialDue(elapsedMs: number, inflight: boolean, samples: number): boolean {
    return !inflight && samples > 0 && elapsedMs >= SKYDIVE_PARTIAL_INTERVAL_MS;
}

export function skydiveEncodeWavB64(samples: Float32Array, sampleRate = SKYDIVE_DEFAULT_SAMPLE_RATE): string {
    const dataSize = samples.length * 2;
    const buffer = new ArrayBuffer(44 + dataSize);
    const view = new DataView(buffer);
    const write = (off: number, text: string) => {
        for (let i = 0; i < text.length; i++) view.setUint8(off + i, text.charCodeAt(i));
    };
    write(0, 'RIFF');
    view.setUint32(4, 36 + dataSize, true);
    write(8, 'WAVE');
    write(12, 'fmt ');
    view.setUint32(16, 16, true);
    view.setUint16(20, 1, true);
    view.setUint16(22, 1, true);
    view.setUint32(24, sampleRate, true);
    view.setUint32(28, sampleRate * 2, true);
    view.setUint16(32, 2, true);
    view.setUint16(34, 16, true);
    write(36, 'data');
    view.setUint32(40, dataSize, true);
    let off = 44;
    for (let i = 0; i < samples.length; i++) {
        const sample = Math.max(-1, Math.min(1, samples[i]));
        view.setInt16(off, sample < 0 ? sample * 0x8000 : sample * 0x7fff, true);
        off += 2;
    }
    const bytes = new Uint8Array(buffer);
    let bin = '';
    for (let i = 0; i < bytes.length; i += 8192) {
        bin += String.fromCharCode(...bytes.subarray(i, i + 8192));
    }
    return btoa(bin);
}

function chunkRms(chunk: Float32Array): number {
    if (chunk.length === 0) return 0;
    let sum = 0;
    for (let i = 0; i < chunk.length; i++) sum += chunk[i] * chunk[i];
    return Math.sqrt(sum / chunk.length);
}

export interface SkydivePartialClock {
    push(chunk: Float32Array): void;
    tick(now: number): Promise<void>;
    end(finalText: string): Promise<void>;
    cancel(): void;
}

export interface SkydivePartialClockOptions {
    sampleRate?: number;
    maxBufferSeconds?: number;
    vadRmsThreshold?: number;
    vadSilenceMs?: number;
}

export function createSkydivePartialClock(
    handlers: {
        transcribe: (wavB64: string) => Promise<string>;
        hear: (text: string) => Promise<void>;
        finish: (text: string) => Promise<void>;
        onError?: (err: unknown) => void;
        /** Per-chunk loudness (RMS) for the live waveform; sync, may throw. */
        onLevel?: (rms: number) => void;
    },
    options: SkydivePartialClockOptions = {},
): SkydivePartialClock {
    const sampleRate = options.sampleRate && options.sampleRate > 0 ? options.sampleRate : SKYDIVE_DEFAULT_SAMPLE_RATE;
    const maxBufferSamples = Math.max(1, Math.round(sampleRate * (options.maxBufferSeconds ?? SKYDIVE_MAX_BUFFER_SECONDS)));
    const vadThreshold = options.vadRmsThreshold ?? SKYDIVE_VAD_RMS_THRESHOLD;
    const vadSilenceSamples = Math.max(1, Math.round(sampleRate * ((options.vadSilenceMs ?? SKYDIVE_VAD_SILENCE_MS) / 1000)));
    let chunks: Float32Array[] = [];
    let totalSamples = 0;
    let inflight = false;
    let lastTick = 0;
    let stopped = false;
    let heardSpeech = false;
    let silenceSamples = 0;
    let endpointPending = false;
    let lastHeardText = '';
    const report = (err: unknown) => {
        try {
            handlers.onError?.(err);
        } catch {
            // A failed reporter must not leave an unhandled rejection.
        }
    };
    const resetSentence = () => {
        chunks = [];
        totalSamples = 0;
        heardSpeech = false;
        silenceSamples = 0;
        endpointPending = false;
        lastHeardText = '';
    };
    const encodeCurrent = () => {
        const merged = new Float32Array(totalSamples);
        let off = 0;
        for (const chunk of chunks) {
            merged.set(chunk, off);
            off += chunk.length;
        }
        return skydiveEncodeWavB64(merged, sampleRate);
    };
    const finalizeEndpoint = async (now: number) => {
        inflight = true;
        lastTick = now;
        try {
            const wav = encodeCurrent();
            let text = '';
            try {
                text = (await handlers.transcribe(wav)).trim();
            } catch (err) {
                report(err);
            }
            const finalText = (text || lastHeardText).trim();
            if (!stopped) {
                try {
                    await handlers.finish(finalText);
                } catch (err) {
                    report(err);
                }
            }
        } finally {
            resetSentence();
            inflight = false;
        }
    };
    return {
        push(chunk) {
            if (stopped || chunk.length === 0) return;
            const rms = chunkRms(chunk);
            try {
                handlers.onLevel?.(rms);
            } catch {
                // A failed waveform reporter must not break the capture loop.
            }
            if (rms >= vadThreshold) {
                heardSpeech = true;
                silenceSamples = 0;
            } else if (heardSpeech) {
                silenceSamples += chunk.length;
                if (silenceSamples >= vadSilenceSamples) endpointPending = true;
            }
            chunks.push(chunk.slice());
            totalSamples += chunk.length;
            let excess = totalSamples - maxBufferSamples;
            while (excess > 0 && chunks.length > 0) {
                const head = chunks[0];
                if (head.length <= excess) {
                    chunks.shift();
                    totalSamples -= head.length;
                    excess -= head.length;
                } else {
                    chunks[0] = head.subarray(excess);
                    totalSamples -= excess;
                    excess = 0;
                }
            }
        },
        async tick(now) {
            if (stopped) return;
            if (endpointPending) {
                if (inflight || totalSamples === 0) return;
                await finalizeEndpoint(now);
                return;
            }
            if (!skydivePartialDue(now - lastTick, inflight, totalSamples)) return;
            lastTick = now;
            inflight = true;
            try {
                const wav = encodeCurrent();
                const text = (await handlers.transcribe(wav)).trim();
                if (text) lastHeardText = text;
                if (!stopped && text) await handlers.hear(text);
            } catch (err) {
                report(err);
            } finally {
                inflight = false;
            }
        },
        async end(finalText) {
            stopped = true;
            resetSentence();
            try {
                await handlers.finish(finalText);
            } catch (err) {
                report(err);
            }
        },
        cancel() {
            stopped = true;
            resetSentence();
        },
    };
}

export interface SkydivePartialCaptureOptions {
    onError?: (err: unknown) => void;
    onFatal?: (err: unknown) => void;
    /** Live partial recognition text; fires alongside SkydiveHearPartial. */
    onPartial?: (text: string) => void;
    /** Per-chunk microphone loudness (RMS) for the live waveform. */
    onLevel?: (rms: number) => void;
}

function isSkydiveOffError(err: unknown): boolean {
    const text = err instanceof Error ? err.message : String(err || '');
    return /skydive is off/i.test(text);
}

function errorReason(err: unknown): string {
    const text = err instanceof Error ? err.message : String(err || '');
    return text.trim();
}

export function startSkydivePartialCapture(options: SkydivePartialCaptureOptions = {}): () => void {
    const media = typeof navigator !== 'undefined' ? navigator.mediaDevices : undefined;
    if (!media || typeof media.getUserMedia !== 'function') return () => {};
    if (typeof TranscribeAudioBase64 !== 'function' || typeof SkydiveHearPartial !== 'function') return () => {};
    let closed = false;
    let failed = false;
    let stream: MediaStream | null = null;
    let audio: AudioContext | null = null;
    let processor: ScriptProcessorNode | null = null;
    let timer: number | null = null;
    let clock: SkydivePartialClock | null = null;
    let stopMic: (() => void) | null = null;
    const stopLocal = () => {
        if (timer !== null) {
            window.clearInterval(timer);
            timer = null;
        }
        stream?.getTracks().forEach((track) => track.stop());
        stream = null;
        try {
            processor?.disconnect();
        } catch {
            // Already disconnected.
        }
        processor = null;
        if (audio) {
            const closing = audio;
            audio = null;
            void Promise.resolve(closing.close()).catch(() => {});
        }
        stopMic?.();
        stopMic = null;
        clock?.cancel();
        clock = null;
    };
    const fail = (err: unknown) => {
        if (closed || failed) return;
        failed = true;
        closed = true;
        stopLocal();
        try {
            options.onFatal?.(err);
        } catch {
            // The button owns the toast and disarm; a throw must not leak.
        }
    };
    const reportError = (err: unknown) => {
        if (isSkydiveOffError(err)) return;
        try {
            options.onError?.(err);
        } catch {
            // A failed reporter must not leave an unhandled rejection.
        }
    };
    openSkydiveMicrophone(SKYDIVE_MIC_OPEN_TIMEOUT_MS).then((mic) => {
        if (closed) {
            mic.stop();
            return;
        }
        stopMic = mic.stop;
        stream = mic.stream;
        if (!stream) return;
        const Ctx = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
        if (!Ctx) {
            fail(new Error('当前环境不能采集麦克风，Skydive 已关闭'));
            return;
        }
        try {
            audio = new Ctx();
            const sampleRate = audio.sampleRate > 0 ? audio.sampleRate : SKYDIVE_DEFAULT_SAMPLE_RATE;
            clock = createSkydivePartialClock({
                transcribe: (wav) => TranscribeAudioBase64(wav),
                hear: (text) => {
                    try {
                        options.onPartial?.(text);
                    } catch {
                        // A failed panel reporter must not break the capture loop.
                    }
                    return SkydiveHearPartial(text);
                },
                onLevel: (rms) => {
                    try {
                        options.onLevel?.(rms);
                    } catch {
                        // A failed waveform reporter must not break the capture loop.
                    }
                },
                finish: (text) => (typeof SkydiveFinishUtterance === 'function' ? SkydiveFinishUtterance(text) : Promise.resolve()),
                onError: reportError,
            }, { sampleRate });
            const source = audio.createMediaStreamSource(stream);
            processor = audio.createScriptProcessor(4096, 1, 1);
            processor.onaudioprocess = (event) => {
                clock?.push(event.inputBuffer.getChannelData(0));
            };
            source.connect(processor);
            processor.connect(audio.destination);
            const onEnded = () => fail(new Error(SKYDIVE_MIC_ENDED_ERROR));
            for (const track of stream.getTracks()) {
                track.onended = onEnded;
                if (typeof track.addEventListener === 'function') track.addEventListener('ended', onEnded);
            }
            timer = window.setInterval(() => { void clock?.tick(Date.now()); }, SKYDIVE_PARTIAL_INTERVAL_MS);
        } catch (err) {
            fail(new Error(errorReason(err) || '麦克风不可用，Skydive 已关闭'));
        }
    }).catch((err) => fail(err));
    return () => {
        if (closed) return;
        closed = true;
        stopLocal();
    };
}
