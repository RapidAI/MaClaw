import { SkydiveFinishUtterance, SkydiveHearPartial, TranscribeAudioBase64 } from '../../../wailsjs/go/main/App';
import * as SkydiveAppBindings from '../../../wailsjs/go/main/App';
import { openSkydiveMicrophone, SKYDIVE_MIC_ENDED_ERROR, SKYDIVE_MIC_OPEN_TIMEOUT_MS } from './skydiveMicrophone';

export const SKYDIVE_PARTIAL_INTERVAL_MS = 250;
export const SKYDIVE_PARTIAL_MIN_MS = 300;
export { SKYDIVE_MIC_OPEN_TIMEOUT_MS };
export const SKYDIVE_MAX_BUFFER_SECONDS = 20;
export const SKYDIVE_PARTIAL_WINDOW_SECONDS = 6;
export const SKYDIVE_VAD_RMS_THRESHOLD = 0.015;
export const SKYDIVE_VAD_SILENCE_MS = 800;
export const SKYDIVE_DEFAULT_SAMPLE_RATE = 16000;

type SkydiveBinding = (...args: unknown[]) => unknown;

function skydiveBinding(name: string): SkydiveBinding | null {
    try {
        const fn = (SkydiveAppBindings as unknown as Record<string, unknown>)[name];
        return typeof fn === 'function' ? (fn as SkydiveBinding) : null;
    } catch {
        return null;
    }
}

export function skydivePartialDue(elapsedMs: number, inflight: boolean, samples: number): boolean {
    return !inflight && samples > 0 && elapsedMs >= SKYDIVE_PARTIAL_INTERVAL_MS;
}

const SKYDIVE_PARTIAL_TRAILING_PUNCT = /[。，、！？…,.!?;；:：\s]+$/;

/** Sentence identity used for partial dedup and the voice side: trim, lowercase, drop trailing punctuation. */
export function skydivePartialTextKey(text: string): string {
    const s = String(text ?? '').trim().toLowerCase().replace(SKYDIVE_PARTIAL_TRAILING_PUNCT, '');
    return s.trim();
}

const SKYDIVE_PARTIAL_FILLER_WORDS = new Set([
    '嗯', '啊', '哦', '呃', '额', '唔', '哎', '诶', '哈', '嗯嗯', '啊啊', '哦哦', '呃呃', '嗯哼',
    '那个', '那么', '然后', '就是', '这个',
    'uh', 'um', 'er', 'ah', 'eh', 'hm', 'hmm', 'oh',
]);

/** A filler, one-character or letter-less transcript never runs a model call. */
export function skydivePartialTextIsNoise(text: string): boolean {
    const key = skydivePartialTextKey(text);
    if (!key) return true;
    if (Array.from(key).length < 2) return true;
    if (SKYDIVE_PARTIAL_FILLER_WORDS.has(key)) return true;
    return !/\p{L}/u.test(key);
}

const SKYDIVE_STOP_PHRASES = new Set(['停', '停止', '别动了', '别动', '停下', '停一下', 'stop']);
const SKYDIVE_CANCEL_MARK_PHRASES = new Set(['取消', '清除标注', '取消标注', '清除标记']);

function skydivePhraseMatches(text: string, set: Set<string>): boolean {
    const key = skydivePartialTextKey(text).replace(/\s+/g, '');
    if (!key || Array.from(key).length > 6) return false;
    return set.has(key);
}

/** Whole-sentence stop phrase: disarm without a model call. */
export function skydiveStopPhrase(text: string): boolean {
    return skydivePhraseMatches(text, SKYDIVE_STOP_PHRASES);
}

/** Whole-sentence cancel-mark phrase: clear the mark without a model call. */
export function skydiveCancelMarkPhrase(text: string): boolean {
    return skydivePhraseMatches(text, SKYDIVE_CANCEL_MARK_PHRASES);
}

export function skydiveEncodePCM16B64(samples: Float32Array): string {
    const bytes = new Uint8Array(samples.length * 2);
    const view = new DataView(bytes.buffer);
    for (let i = 0; i < samples.length; i++) {
        const sample = Math.max(-1, Math.min(1, samples[i]));
        view.setInt16(i * 2, sample < 0 ? sample * 0x8000 : sample * 0x7fff, true);
    }
    let bin = '';
    for (let i = 0; i < bytes.length; i += 8192) {
        bin += String.fromCharCode(...bytes.subarray(i, i + 8192));
    }
    return btoa(bin);
}

/** Keeps only the newest request's text: a slower older result resolves "". */
export function createSkydivePCMTranscriber(
    transcribe: (pcmBase64: string, sampleRate: number, reqId: number) => Promise<string>,
): (pcm: Float32Array, sampleRate: number) => Promise<string> {
    let latest = 0;
    return async (pcm, sampleRate) => {
        const reqId = ++latest;
        let text = '';
        try {
            text = await transcribe(skydiveEncodePCM16B64(pcm), sampleRate, reqId);
        } catch (err) {
            if (reqId !== latest) return '';
            throw err;
        }
        return reqId === latest ? String(text ?? '') : '';
    };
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
    /** Drops the current sentence buffer without stopping capture. */
    discardSentence(): void;
    /** Marks a speech endpoint discovered by the backend VAD. */
    noteSpeechEnd(): void;
}

export interface SkydivePartialClockOptions {
    sampleRate?: number;
    maxBufferSeconds?: number;
    vadRmsThreshold?: number;
    vadSilenceMs?: number;
    /** Shortest audio before a regular tick may transcribe; the endpoint path is not gated. */
    partialMinMs?: number;
    /** Tail window (seconds) a partial PCM request carries; 0 or less keeps the whole buffer. */
    windowSeconds?: number;
}

export function createSkydivePartialClock(
    handlers: {
        transcribe: (wavB64: string) => Promise<string>;
        /** Optional windowed PCM partial path; the endpoint still uses the full WAV buffer. */
        transcribePcm?: (pcm: Float32Array, sampleRate: number) => Promise<string>;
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
    const partialMinMs = options.partialMinMs ?? SKYDIVE_PARTIAL_MIN_MS;
    const minPartialSamples = Math.max(0, Math.ceil((sampleRate * partialMinMs) / 1000));
    const windowSeconds = options.windowSeconds ?? SKYDIVE_PARTIAL_WINDOW_SECONDS;
    let chunks: Float32Array[] = [];
    let totalSamples = 0;
    let inflight = false;
    let lastTick = 0;
    let stopped = false;
    let heardSpeech = false;
    let silenceSamples = 0;
    let endpointPending = false;
    let lastHeardText = '';
    let lastPartialKey = '';
    let sentenceGen = 0;
    const report = (err: unknown) => {
        try {
            handlers.onError?.(err);
        } catch {
            // A failed reporter must not leave an unhandled rejection.
        }
    };
    const clearSentence = () => {
        chunks = [];
        totalSamples = 0;
        heardSpeech = false;
        silenceSamples = 0;
        endpointPending = false;
        lastHeardText = '';
        lastPartialKey = '';
    };
    const resetSentence = () => {
        sentenceGen++;
        clearSentence();
    };
    const encodeChunks = (list: Float32Array[], total: number) => {
        const merged = new Float32Array(total);
        let off = 0;
        for (const chunk of list) {
            merged.set(chunk, off);
            off += chunk.length;
        }
        return skydiveEncodeWavB64(merged, sampleRate);
    };
    const encodeCurrent = () => encodeChunks(chunks, totalSamples);
    const tailSamples = (count: number): Float32Array => {
        const n = Math.max(0, Math.min(totalSamples, Math.round(count)));
        const out = new Float32Array(n);
        let fill = n;
        for (let i = chunks.length - 1; i >= 0 && fill > 0; i--) {
            const chunk = chunks[i];
            const take = Math.min(chunk.length, fill);
            out.set(chunk.subarray(chunk.length - take), fill - take);
            fill -= take;
        }
        return out;
    };
    const finalizeEndpoint = async (now: number) => {
        inflight = true;
        lastTick = now;
        // Detach the finished sentence before transcribing: audio that arrives
        // while the endpoint transcribes belongs to the next sentence and must
        // survive, instead of being wiped when this call finishes.
        const pendingChunks = chunks;
        const pendingSamples = totalSamples;
        const fallbackText = lastHeardText;
        clearSentence();
        sentenceGen++;
        const gen = sentenceGen;
        try {
            const wav = encodeChunks(pendingChunks, pendingSamples);
            let text = '';
            try {
                text = (await handlers.transcribe(wav)).trim();
            } catch (err) {
                if (gen === sentenceGen) report(err);
            }
            const finalText = (text || fallbackText).trim();
            if (!stopped && gen === sentenceGen) {
                try {
                    await handlers.finish(finalText);
                } catch (err) {
                    report(err);
                }
            }
        } finally {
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
            if (totalSamples < minPartialSamples) return;
            lastTick = now;
            inflight = true;
            try {
                // B2 windowing only serves live partials: the request carries
                // the tail window and its transcript is displayed as-is. The
                // plan's prefix-merge fallback is the documented degradation
                // ("退化为只显示窗口文本"); the endpoint path below still
                // transcribes the whole buffer for finish.
                const usePcm = typeof handlers.transcribePcm === 'function' && windowSeconds > 0;
                const gen = sentenceGen;
                const text = usePcm
                    ? (await handlers.transcribePcm!(tailSamples(sampleRate * windowSeconds), sampleRate)).trim()
                    : (await handlers.transcribe(encodeCurrent())).trim();
                // A cancel-mark discard that landed while transcribing owns
                // the sentence now; this older transcript must be dropped.
                if (stopped || gen !== sentenceGen) return;
                if (text) lastHeardText = text;
                if (text) {
                    const shortcut = skydiveStopPhrase(text) || skydiveCancelMarkPhrase(text);
                    if (shortcut || !skydivePartialTextIsNoise(text)) {
                        const key = skydivePartialTextKey(text);
                        if (key !== lastPartialKey) {
                            lastPartialKey = key;
                            await handlers.hear(text);
                        }
                    }
                }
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
        discardSentence() {
            // Cancel-mark phrase: drop the cancelled sentence's audio without
            // stopping capture, so a later endpoint cannot replay it as a
            // finish (which would start a fresh voice decision for the
            // cancelled request).
            if (stopped) return;
            resetSentence();
        },
        noteSpeechEnd() {
            // A backend VAD endpoint is authoritative: Silero can locate the end
            // of a quiet utterance whose chunk RMS never crossed our local
            // threshold. Ignore it when no audio is buffered.
            if (stopped || totalSamples === 0) return;
            heardSpeech = true;
            endpointPending = true;
        },
    };
}

export interface SkydivePartialCaptureOptions {
    onError?: (err: unknown) => void;
    onFatal?: (err: unknown) => void;
    /** Live partial recognition text; fires alongside SkydiveHearPartial. */
    onPartial?: (text: string) => void;
    /** Whole-sentence cancel-mark phrase matched: clear any shown subtitle/caption. */
    onCancelMark?: () => void;
    /** Per-chunk microphone loudness (RMS) for the live waveform. */
    onLevel?: (rms: number) => void;
    /** Test seam mirroring SkydivePartialClockOptions.partialMinMs. */
    partialMinMs?: number;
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
    let workletNode: AudioWorkletNode | null = null;
    let timer: number | null = null;
    let clock: SkydivePartialClock | null = null;
    let stopMic: (() => void) | null = null;
    let resetVadStream: (() => void) | null = null;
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
        try {
            workletNode?.port?.close?.();
            workletNode?.disconnect();
        } catch {
            // Already disconnected.
        }
        workletNode = null;
        if (audio) {
            const closing = audio;
            audio = null;
            void Promise.resolve(closing.close()).catch(() => {});
        }
        stopMic?.();
        stopMic = null;
        resetVadStream = null;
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
    const clearPartialText = () => {
        try {
            options.onPartial?.('');
        } catch {
            // A failed panel reporter must not break the capture loop.
        }
    };
    const requestDisarm = () => {
        const disarm = skydiveBinding('SkydiveDisarm');
        if (!disarm) return;
        try {
            void Promise.resolve(disarm()).catch(() => {});
        } catch {
            // Disarm is best-effort here; the Go side also intercepts stop phrases.
        }
    };
    const notifyCancelMark = () => {
        try {
            options.onCancelMark?.();
        } catch {
            // A failed panel reporter must not break the capture loop.
        }
    };
    const handleHear = (text: string) => {
        if (skydiveStopPhrase(text)) {
            clearPartialText();
            clock?.cancel();
            requestDisarm();
            return Promise.resolve();
        }
        if (skydiveCancelMarkPhrase(text)) {
            clearPartialText();
            notifyCancelMark();
            clock?.discardSentence();
            resetVadStream?.();
            return SkydiveHearPartial(text);
        }
        try {
            options.onPartial?.(text);
        } catch {
            // A failed panel reporter must not break the capture loop.
        }
        return SkydiveHearPartial(text);
    };
    const handleFinish = (text: string) => {
        if (skydiveStopPhrase(text)) {
            clearPartialText();
            clock?.cancel();
            requestDisarm();
            return Promise.resolve();
        }
        if (skydiveCancelMarkPhrase(text)) {
            clearPartialText();
            notifyCancelMark();
            // finalizeEndpoint already detached the cancelled sentence (audio
            // for the next sentence may already be arriving), so only reset the
            // backend VAD stream like the partial-path cancel; discarding the
            // sentence again would drop the next sentence's opening audio.
            resetVadStream?.();
        }
        return typeof SkydiveFinishUtterance === 'function' ? SkydiveFinishUtterance(text) : Promise.resolve();
    };
    openSkydiveMicrophone(SKYDIVE_MIC_OPEN_TIMEOUT_MS).then(async (mic) => {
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
            let windowSeconds = 0;
            let transcribePcm: ((pcm: Float32Array, sampleRate: number) => Promise<string>) | undefined;
            const configBinding = skydiveBinding('SkydivePartialConfig');
            if (configBinding) {
                let cfg: { use_pcm?: unknown; window_seconds?: unknown } | null = null;
                try {
                    cfg = (await configBinding()) as { use_pcm?: unknown; window_seconds?: unknown } | null;
                } catch {
                    cfg = null;
                }
                if (closed) return;
                const pcmBinding = skydiveBinding('SkydiveTranscribePCM');
                if (cfg && cfg.use_pcm === true && pcmBinding) {
                    const ws = typeof cfg.window_seconds === 'number' ? cfg.window_seconds : SKYDIVE_PARTIAL_WINDOW_SECONDS;
                    if (ws > 0) {
                        windowSeconds = ws;
                        transcribePcm = createSkydivePCMTranscriber(
                            (pcmBase64, rate, reqId) => Promise.resolve(pcmBinding(pcmBase64, rate, reqId)).then((v) => String(v ?? '')),
                        );
                    }
                }
            }
            const vadBinding = skydiveBinding('SkydiveVADFeed');
            let vadChain: Promise<void> = Promise.resolve();
            const pushChunk = (chunk: Float32Array) => {
                clock?.push(chunk);
                if (!vadBinding) return;
                const b64 = skydiveEncodePCM16B64(chunk);
                vadChain = vadChain.then(async () => {
                    if (closed) return;
                    try {
                        const res = (await vadBinding(b64, sampleRate, false)) as { ended?: unknown } | null;
                        if (res && res.ended === true) clock?.noteSpeechEnd();
                    } catch {
                        // VAD unavailable: the RMS endpoint remains the fallback.
                    }
                });
            };
            resetVadStream = () => {
                if (!vadBinding) return;
                vadChain = vadChain.then(async () => {
                    if (closed) return;
                    try {
                        await vadBinding('', sampleRate, true);
                    } catch {
                        // VAD unavailable: the RMS endpoint remains the fallback.
                    }
                });
            };
            clock = createSkydivePartialClock({
                transcribe: (wav) => TranscribeAudioBase64(wav),
                transcribePcm,
                hear: handleHear,
                onLevel: (rms) => {
                    try {
                        options.onLevel?.(rms);
                    } catch {
                        // A failed waveform reporter must not break the capture loop.
                    }
                },
                finish: handleFinish,
                onError: reportError,
            }, { sampleRate, partialMinMs: options.partialMinMs, windowSeconds });
            const source = audio.createMediaStreamSource(stream);
            let workletAttached = false;
            const Ctor = (window as unknown as { AudioWorkletNode?: typeof AudioWorkletNode }).AudioWorkletNode;
            if (audio.audioWorklet && typeof audio.audioWorklet.addModule === 'function' && Ctor) {
                let url = '';
                try {
                    const code = [
                        'class SkydiveCaptureProcessor extends AudioWorkletProcessor {',
                        '  constructor() { super(); this.buf = new Float32Array(4096); this.len = 0; }',
                        '  process(inputs) {',
                        '    const input = inputs[0];',
                        '    if (!input || !input[0]) return true;',
                        '    const ch = input[0];',
                        '    for (let i = 0; i < ch.length; i++) {',
                        '      this.buf[this.len++] = ch[i];',
                        '      if (this.len >= this.buf.length) {',
                        '        const out = this.buf;',
                        '        this.port.postMessage(out, [out.buffer]);',
                        '        this.buf = new Float32Array(4096);',
                        '        this.len = 0;',
                        '      }',
                        '    }',
                        '    return true;',
                        '  }',
                        '}',
                        "registerProcessor('skydive-capture', SkydiveCaptureProcessor);",
                    ].join('\n');
                    url = URL.createObjectURL(new Blob([code], { type: 'application/javascript' }));
                    await audio.audioWorklet.addModule(url);
                    if (closed) return;
                    // AudioWorkletNode's constructor requires the owning context and the
                    // processor name; omitting the context throws and silently drops the
                    // capture path back to the deprecated ScriptProcessor.
                    const node = new Ctor(audio, 'skydive-capture');
                    node.port.onmessage = (event: MessageEvent) => {
                        const data = event.data;
                        if (data instanceof Float32Array) pushChunk(data);
                        else if (ArrayBuffer.isView(data)) {
                            const bytes = new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
                            const floats = new Float32Array(Math.floor(bytes.byteLength / 4));
                            new Uint8Array(floats.buffer).set(bytes.subarray(0, floats.byteLength));
                            pushChunk(floats);
                        } else if (data instanceof ArrayBuffer) pushChunk(new Float32Array(data));
                    };
                    source.connect(node);
                    node.connect(audio.destination);
                    workletNode = node;
                    workletAttached = true;
                } catch {
                    workletNode = null;
                } finally {
                    if (url) {
                        try {
                            URL.revokeObjectURL(url);
                        } catch {
                            // Ignore a revoked/blob URL already released.
                        }
                    }
                }
            }
            if (!workletAttached) {
                processor = audio.createScriptProcessor(4096, 1, 1);
                processor.onaudioprocess = (event) => {
                    pushChunk(event.inputBuffer.getChannelData(0));
                };
                source.connect(processor);
                processor.connect(audio.destination);
            }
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
