import { EventsOn } from '../../../wailsjs/runtime';
import { SkydiveFinishUtterance, SkydiveHearPartial, TranscribeAudioBase64 } from '../../../wailsjs/go/main/App';
import * as SkydiveAppBindings from '../../../wailsjs/go/main/App';
import { openSkydiveMicrophone, SKYDIVE_MIC_ENDED_ERROR, SKYDIVE_MIC_OPEN_TIMEOUT_MS } from './skydiveMicrophone';
import { readSkydiveCaptureMode, readSkydiveVoiceThreshold, type SkydiveCaptureMode } from './skydiveVoiceCalibration';

export const SKYDIVE_PARTIAL_INTERVAL_MS = 250;
export const SKYDIVE_PARTIAL_MIN_MS = 300;
export { SKYDIVE_MIC_OPEN_TIMEOUT_MS };
export const SKYDIVE_MAX_BUFFER_SECONDS = 20;
export const SKYDIVE_PARTIAL_WINDOW_SECONDS = 6;
export const SKYDIVE_VAD_RMS_THRESHOLD = 0.015;
export const SKYDIVE_VAD_SILENCE_MS = 800;
export const SKYDIVE_DEFAULT_SAMPLE_RATE = 16000;
/** How long a freshly attached worklet may deliver nothing before the capture
 *  hands the mic over to the ScriptProcessor path (2026-12-20: the worklet
 *  started shipping live in this build; a WebView2 where it attaches but
 *  never fires used to leave Skydive armed and deaf with no error). */
export const SKYDIVE_WORKLET_FIRST_CHUNK_TIMEOUT_MS = 2000;
/** Rolling silence window for a RUNNING graph: no chunk for this long means
 *  the active path stopped delivering; the ScriptProcessor handover runs if
 *  it has not yet, otherwise the capture fails loudly. */
export const SKYDIVE_CAPTURE_STALL_TIMEOUT_MS = 5000;
/** Bound for each setup stage after the mic opened: partial-config binding,
 *  worklet module load, audio-context resume. */
export const SKYDIVE_STAGE_TIMEOUT_MS = 3000;

type SkydiveBinding = (...args: unknown[]) => unknown;

function skydiveBinding(name: string): SkydiveBinding | null {
    try {
        const fn = (SkydiveAppBindings as unknown as Record<string, unknown>)[name];
        return typeof fn === 'function' ? (fn as SkydiveBinding) : null;
    } catch {
        return null;
    }
}

/** Resolves a binding through the window.go service proxy directly. Used for
 *  bindings added on the Go side without a regenerated wailsjs module (the
 *  generated wrappers only know the methods that existed when they were
 *  written); the production proxy accepts any App method name. */
function skydiveWindowBinding(name: string): SkydiveBinding | null {
    try {
        const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
        const fn = app ? app[name] : undefined;
        return typeof fn === 'function' ? (fn as SkydiveBinding) : null;
    } catch {
        return null;
    }
}

/** The 8s mic-open timeout only guards getUserMedia. Every await AFTER it
 *  (binding POSTs, worklet module load) runs with an open mic stream but no
 *  graph — and at first-arm time those requests are served on the main thread,
 *  which can be busy for seconds building the work-card window. A stage that
 *  never resolves must not leave that silent open-mic-dead-capture state
 *  behind a 聆听中 chip. */
function skydiveStageTimeout<T>(promise: Promise<T>, label: string): Promise<T> {
    return new Promise<T>((resolve, reject) => {
        const timer = window.setTimeout(() => reject(new Error(`${label} 没有在时限内完成`)), SKYDIVE_STAGE_TIMEOUT_MS);
        promise.then(
            (value) => {
                window.clearTimeout(timer);
                resolve(value);
            },
            (err) => {
                window.clearTimeout(timer);
                reject(err);
            },
        );
    });
}

/** Module-level monotonic sequence for finalized utterances so backend
 *  SkydiveFinishUtteranceWithSeq stays strictly increasing even if the mic
 *  capture restarts while Skydive remains armed. */
let skydiveGlobalFinishSeq = 0;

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
    'yeah', 'yes', 'ok', 'okay', 'yep', 'yup', 'right',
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
    /** Marks quiet speech detected by the backend VAD. */
    noteSpeechActive?(): void;
    /** Marks a speech endpoint discovered by the backend VAD. */
    noteSpeechEnd(): void;
    /** Updates Push-to-Talk active state when captureMode === 'ptt'. */
    setPTTActive?(active: boolean): void;
}

export interface SkydiveVoiceMetric {
    endpointSource: 'rms' | 'vad';
    decodeCount: number;
    decodeMs: number;
    decodeAudioSec: number;
    onsetAt: number;
    firstCaptionMs: number;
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
    /** Pre-endpoint early recognition (A3); off unless a transcribeEarlyPcm handler is wired. */
    earlyAsr?: boolean;
    /** Post-endpoint merge window in ms (A8); 0 disables it. */
    mergeMs?: number;
    /** Optional calibrated near-field RMS threshold (0 = disabled). */
    nearFieldThreshold?: number;
    /** Capture mode: 'continuous' (always listening) or 'ptt' (hold key to speak). */
    captureMode?: SkydiveCaptureMode;
}

export function createSkydivePartialClock(
    handlers: {
        transcribe: (wavB64: string) => Promise<string>;
        /** Optional windowed PCM partial path; the endpoint still uses the full WAV buffer. */
        transcribePcm?: (pcm: Float32Array, sampleRate: number) => Promise<string>;
        /** Optional pre-endpoint early recognition on its own request sequence (A3). */
        transcribeEarlyPcm?: (pcm: Float32Array, sampleRate: number) => Promise<string>;
        /** Optional local speaker verification gate on finalized audio; return false to drop non-operator speech. */
        verifySpeakerPcm?: (pcm: Float32Array, sampleRate: number) => Promise<boolean>;
        hear: (text: string) => Promise<void>;
        finish: (text: string) => Promise<void>;
        onError?: (err: unknown) => void;
        /** Per-chunk loudness (RMS) for the live waveform; sync, may throw. */
        onLevel?: (rms: number) => void;
        /** Fires once per finalized endpoint with the source that declared it. */
        onEndpoint?: (source: 'rms' | 'vad') => void;
        /** One aggregated voice metric entry per finalized sentence (A7). */
        onVoiceMetric?: (metric: SkydiveVoiceMetric) => void;
    },
    options: SkydivePartialClockOptions = {},
): SkydivePartialClock {
    const sampleRate = options.sampleRate && options.sampleRate > 0 ? options.sampleRate : SKYDIVE_DEFAULT_SAMPLE_RATE;
    const maxBufferSamples = Math.max(1, Math.round(sampleRate * (options.maxBufferSeconds ?? SKYDIVE_MAX_BUFFER_SECONDS)));
    const vadThreshold = options.vadRmsThreshold ?? SKYDIVE_VAD_RMS_THRESHOLD;
    const nearFieldThreshold = Math.max(0, options.nearFieldThreshold ?? 0);
    const captureMode: SkydiveCaptureMode = options.captureMode ?? 'continuous';
    const baseVadThreshold = Math.max(vadThreshold, nearFieldThreshold);
    const vadSilenceSamples = Math.max(1, Math.round(sampleRate * ((options.vadSilenceMs ?? SKYDIVE_VAD_SILENCE_MS) / 1000)));
    const partialMinMs = options.partialMinMs ?? SKYDIVE_PARTIAL_MIN_MS;
    const minPartialSamples = Math.max(0, Math.ceil((sampleRate * partialMinMs) / 1000));
    const windowSeconds = options.windowSeconds ?? SKYDIVE_PARTIAL_WINDOW_SECONDS;
    const earlyAsr = options.earlyAsr ?? true;
    const mergeMs = options.mergeMs ?? 0;
    const earlyLeadSamples = Math.max(1, Math.round(sampleRate * 0.25));
    let chunks: Float32Array[] = [];
    let totalSamples = 0;
    let inflight = false;
    let lastTick = 0;
    let lastPartialDecodeMs = 0;
    let lastDecodeCooldownUntil = 0;
    let stopped = false;
    let heardSpeech = false;
    let silenceSamples = 0;
    let sentencePeakRms = 0;
    let pttActive = false;
    // Adaptive ambient noise floor: tracks steady background RMS while idle
    // (capped so loud speech is never masked) so noisy offices do not keep
    // tripping heardSpeech on room hum or fan noise.
    let noiseFloor = 0;
    const effectiveVadThreshold = () => Math.min(0.12, Math.max(baseVadThreshold, noiseFloor * 2.5));
    let endpointPending = false;
    // A8: which detector declared the pending endpoint, and the merge-window
    // deadline (tick-stamped; 0 = not stamped yet). The window is a
    // revocable pending state, not an event: loud audio in push() revokes it.
    let endpointSource: 'rms' | 'vad' = 'rms';
    let mergeUntil = 0;
    // A7 per-sentence voice metrics: decode counts and wall-clock, decoded
    // audio seconds, sentence onset (Date.now) and first-caption latency.
    let metric = { decodeCount: 0, decodeMs: 0, decodeAudioSec: 0, onsetAt: 0, firstCaptionMs: 0 };
    const noteDecode = (ms: number, samples: number) => {
        metric.decodeCount += 1;
        metric.decodeMs += Math.max(0, Math.round(ms));
        metric.decodeAudioSec += samples / sampleRate;
    };
    // A3 early recognition: one pre-endpoint transcript of the buffer as
    // of the trigger, reused at the endpoint when little audio grew after it.
    let pendingEarly: { text: string; atSamples: number } | null = null;
    let earlyInflight = false;
    let earlyPromise: Promise<void> | null = null;
    let earlyFired = false;
    let lastHeardText = '';
    let lastPartialKey = '';
    let sentenceGen = 0;
    let lastFinishedGen = 0;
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
        sentencePeakRms = 0;
        endpointPending = false;
        endpointSource = 'rms';
        mergeUntil = 0;
        pendingEarly = null;
        earlyFired = false;
        lastHeardText = '';
        lastPartialKey = '';
    };
    const resetMetric = () => {
        metric.decodeCount = 0;
        metric.decodeMs = 0;
        metric.decodeAudioSec = 0;
        metric.onsetAt = 0;
        metric.firstCaptionMs = 0;
    };
    const resetSentence = () => {
        sentenceGen++;
        resetMetric();
        earlyPromise = null;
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
    const mergedSamples = (): Float32Array => {
        const merged = new Float32Array(totalSamples);
        let off = 0;
        for (const chunk of chunks) {
            merged.set(chunk, off);
            off += chunk.length;
        }
        return merged;
    };
    const finalizeEndpoint = async (now: number) => {
        inflight = true;
        lastTick = now;
        // Detach the finished sentence before transcribing: audio that arrives
        // while the endpoint transcribes belongs to the next sentence and must
        // survive, instead of being wiped when this call finishes.
        const pendingChunks = chunks;
        const pendingSamples = totalSamples;
        const pendingPeakRms = sentencePeakRms;
        const fallbackText = lastHeardText;
        const early = pendingEarly;
        const source = endpointSource;
        // Reference, not a copy: decode counting for the full-buffer
        // transcribe below still lands in this object before reporting.
        const sentMetric = metric;
        clearSentence();
        if (captureMode !== 'ptt' && nearFieldThreshold > 0 && pendingPeakRms < nearFieldThreshold) {
            inflight = false;
            return;
        }
        // Settle an in-flight early recognition before the generation
        // bump, so its accounting lands in this sentence's metric and
        // the reuse branch below can see its transcript.
        if (earlyPromise) {
            await earlyPromise;
            earlyPromise = null;
        }
        if (stopped) {
            inflight = false;
            return;
        }
        sentenceGen++;
        const gen = sentenceGen;
        try {
            let text = '';
            // A3: reuse the pre-endpoint recognition when the audio that
            // arrived after the trigger is small in absolute terms (<=400ms)
            // or relative terms (<=15% of what was recognised) — whichever
            // is wider, so short utterances are not forced back to a full
            // transcription. Anything else falls back to the whole buffer.
            const growth = pendingSamples - (early?.atSamples ?? 0);
            if (early && early.text && (growth <= sampleRate * 0.4 || growth <= 0.15 * early.atSamples)) {
                text = early.text;
            } else {
                const wav = encodeChunks(pendingChunks, pendingSamples);
                const decodeStarted = Date.now();
                try {
                    text = (await handlers.transcribe(wav)).trim();
                } catch (err) {
                    if (gen === sentenceGen) report(err);
                } finally {
                    const decodeMs = Math.max(0, Date.now() - decodeStarted);
                    lastPartialDecodeMs = decodeMs;
                    noteDecode(decodeMs, pendingSamples);
                }
            }
            const finalText = (text || fallbackText).trim();
            if (sentMetric.decodeCount > 0 || sentMetric.onsetAt > 0) {
                try {
                    handlers.onVoiceMetric?.({ ...sentMetric, endpointSource: source });
                } catch {
                    // A failed metric reporter must not lose the sentence.
                }
            }
            resetMetric();
            try {
                handlers.onEndpoint?.(source);
            } catch {
                // A failed endpoint reporter must not lose the sentence.
            }
            if (!stopped && gen === sentenceGen) {
                const isControlPhrase = skydiveStopPhrase(finalText) || skydiveCancelMarkPhrase(finalText);
                // In PTT mode the operator explicitly held the key to speak,
                // so skip speaker verification to avoid self-rejection.
                if (captureMode !== 'ptt' && !isControlPhrase && finalText && handlers.verifySpeakerPcm && pendingSamples > 0) {
                    const merged = new Float32Array(pendingSamples);
                    let off = 0;
                    for (const c of pendingChunks) {
                        merged.set(c, off);
                        off += c.length;
                    }
                    try {
                        const matched = await handlers.verifySpeakerPcm(merged, sampleRate);
                        if (!matched) return;
                    } catch {
                        // Verification error falls open so Skydive stays usable.
                    }
                }
                if (stopped || gen !== sentenceGen || gen <= lastFinishedGen) return;
                lastFinishedGen = gen;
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
            if (captureMode === 'ptt' && !pttActive) {
                try {
                    handlers.onLevel?.(0);
                } catch { /* ignore */ }
                return;
            }
            if (totalSamples === 0 && !heardSpeech && metric.onsetAt === 0) {
                metric.onsetAt = Date.now();
            }
            const rms = chunkRms(chunk);
            if (rms > sentencePeakRms) sentencePeakRms = rms;
            try {
                handlers.onLevel?.(rms);
            } catch {
                // A failed waveform reporter must not break the capture loop.
            }
            if (captureMode === 'ptt') {
                heardSpeech = true;
                silenceSamples = 0;
            } else {
                const threshold = effectiveVadThreshold();
                if (rms >= threshold) {
                    heardSpeech = true;
                    silenceSamples = 0;
                    // Speech resumed: any pre-endpoint recognition no longer
                    // describes the sentence, and the pending endpoint itself is
                    // revoked: the sentence continues in the same buffer.
                    pendingEarly = null;
                    endpointPending = false;
                    mergeUntil = 0;
                } else if (heardSpeech) {
                    silenceSamples += chunk.length;
                    // A3 early recognition: about 250ms before the RMS
                    // endpoint, transcribe the buffer once on its own request
                    // sequence so the endpoint can reuse it. The backend VAD
                    // path has no predictable lead and keeps the full buffer.
                    if (earlyAsr && handlers.transcribeEarlyPcm && !earlyFired && !earlyInflight &&
                        lastPartialDecodeMs < 1000 &&
                        totalSamples >= minPartialSamples && silenceSamples >= vadSilenceSamples - earlyLeadSamples &&
                        silenceSamples < vadSilenceSamples) {
                        earlyFired = true;
                        earlyInflight = true;
                        const gen = sentenceGen;
                        // The triggering chunk is part of the buffer being
                        // recognised (silenceSamples already counts it), so the
                        // snapshot and atSamples must include it; the chunk is
                        // only appended to chunks below.
                        const prior = mergedSamples();
                        const snapshot = new Float32Array(prior.length + chunk.length);
                        snapshot.set(prior, 0);
                        snapshot.set(chunk, prior.length);
                        const atSamples = totalSamples + chunk.length;
                        const earlyStarted = Date.now();
                        earlyPromise = Promise.resolve(handlers.transcribeEarlyPcm(snapshot, sampleRate)).then((text) => {
                            if (gen === sentenceGen && !pendingEarly && !stopped) {
                                const trimmed = String(text ?? '').trim();
                                if (trimmed) pendingEarly = { text: trimmed, atSamples };
                            }
                        }).catch(() => {
                            // Early recognition is an optimisation; the
                            // endpoint falls back to the whole buffer.
                        }).finally(() => {
                            // Only count accounting for the sentence that triggered
                            // it; a cancel bumped the generation already.
                            if (gen === sentenceGen) {
                                noteDecode(Date.now() - earlyStarted, snapshot.length);
                            }
                            earlyInflight = false;
                        });
                    }
                    if (silenceSamples >= vadSilenceSamples) {
                        endpointPending = true;
                        endpointSource = 'rms';
                    }
                } else {
                    // Idle ambient frame: slowly track the background noise floor.
                    noiseFloor = noiseFloor === 0 ? rms : noiseFloor * 0.85 + rms * 0.15;
                }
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
                // A8 merge window: hold the endpoint as a revocable pending
                // state until the deadline stamped on the first tick that sees
                // it. The 250ms tick is the only scheduling quantum, so the
                // effective delay lands in 0..250ms past the nominal window;
                // speech resumption revokes the state in push() before this
                // branch can fire.
                if (captureMode !== 'ptt' && mergeMs > 0) {
                    if (mergeUntil === 0) {
                        mergeUntil = now + mergeMs;
                        return;
                    }
                    if (now < mergeUntil) return;
                }
                await finalizeEndpoint(now);
                return;
            }
            if (inflight || totalSamples === 0 || now - lastTick < SKYDIVE_PARTIAL_INTERVAL_MS) return;
            // On low-spec CPUs where a single ASR decode takes >= 2s, periodic
            // mid-sentence partials compete for the single-threaded SenseVoice
            // lock and block finalizeEndpoint (gluing multiple sentences into
            // one giant buffer). Skip periodic partials until a faster final
            // decode proves the CPU has headroom again.
            if (lastPartialDecodeMs >= 2000) return;
            if (lastDecodeCooldownUntil > 0 && Date.now() < lastDecodeCooldownUntil) return;
            if (totalSamples < minPartialSamples) return;
            if (!heardSpeech) return;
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
                const decodeStarted = Date.now();
                let decodedSamples = totalSamples;
                let text: string;
                try {
                    if (usePcm) {
                        const tail = tailSamples(sampleRate * windowSeconds);
                        decodedSamples = tail.length;
                        text = (await handlers.transcribePcm!(tail, sampleRate)).trim();
                    } else {
                        text = (await handlers.transcribe(encodeCurrent())).trim();
                    }
                } finally {
                    const finishedAt = Date.now();
                    const decodeMs = Math.max(0, finishedAt - decodeStarted);
                    lastPartialDecodeMs = decodeMs;
                    lastDecodeCooldownUntil = decodeMs >= SKYDIVE_PARTIAL_INTERVAL_MS
                        ? finishedAt + Math.min(2000, decodeMs)
                        : 0;
                    noteDecode(decodeMs, decodedSamples);
                }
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
                            if (metric.firstCaptionMs === 0 && metric.onsetAt > 0) {
                                metric.firstCaptionMs = Date.now() - metric.onsetAt;
                            }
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
            sentenceGen++;
            lastFinishedGen = sentenceGen;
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
        noteSpeechActive() {
            // Backend Silero VAD detected quiet speech whose chunk RMS stayed
            // below the local threshold; allow regular partial ticks for it.
            // Ignore when no audio is buffered, in PTT mode, or when a
            // calibrated near-field threshold has not been reached.
            if (stopped || totalSamples === 0 || captureMode === 'ptt') return;
            if (nearFieldThreshold > 0 && sentencePeakRms < nearFieldThreshold) return;
            heardSpeech = true;
        },
        noteSpeechEnd() {
            // A backend VAD endpoint is authoritative: Silero can locate the end
            // of a quiet utterance whose chunk RMS never crossed our local
            // threshold. Ignore it when no audio is buffered, in PTT mode, or
            // when a calibrated near-field threshold was not met.
            if (stopped || totalSamples === 0 || captureMode === 'ptt') return;
            if (nearFieldThreshold > 0 && sentencePeakRms < nearFieldThreshold) return;
            heardSpeech = true;
            endpointPending = true;
            endpointSource = 'vad';
        },
        setPTTActive(active: boolean) {
            if (stopped || captureMode !== 'ptt') return;
            if (active === pttActive) return;
            pttActive = active;
            if (active) {
                clearSentence();
                heardSpeech = true;
            } else if (totalSamples > 0) {
                endpointPending = true;
                endpointSource = 'rms';
                mergeUntil = 0;
            }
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
    if (!media || typeof media.getUserMedia !== 'function') {
        // A capture that cannot even start must not sit silently beside a
        // 「聆听中」 chip (2026-12-20: exactly that shipped as a deaf session
        // with a flat card). Report through the fatal path so the rail disarms
        // and the reason reaches the operator.
        options.onFatal?.(new Error('当前环境不能采集麦克风（mediaDevices 不可用），Skydive 已关闭'));
        return () => {};
    }
    if (typeof TranscribeAudioBase64 !== 'function' || typeof SkydiveHearPartial !== 'function') {
        options.onFatal?.(new Error('语音识别绑定缺失，Skydive 已关闭'));
        return () => {};
    }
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
    let offPtt: (() => void) | undefined;
    // Capture-pipeline liveness: the worklet shipped live in this build and a
    // WebView2 where it attaches but never fires (or a graph that stalls
    // mid-session) must degrade to the ScriptProcessor path instead of leaving
    // Skydive armed and deaf. `receivedChunks`/`lastChunkAt` feed both the
    // first-chunk watchdog and the rolling stall watchdog; after a handover
    // the first-chunk watchdog guards the ScriptProcessor path instead.
    let receivedChunks = 0;
    let lastChunkAt = 0;
    let workletAttached = false;
    let scriptAttached = false;
    let handoverDone = false;
    let firstChunkWatchdog: number | null = null;
    let stallWatchdog: number | null = null;
    let pushChunkImpl: ((chunk: Float32Array) => void) | null = null;
    let sourceNode: MediaStreamAudioSourceNode | null = null;
    const pushChunk = (chunk: Float32Array) => {
        receivedChunks++;
        lastChunkAt = Date.now();
        if (receivedChunks === 1) noteStage('first-chunk', `${chunk.length} samples`);
        pushChunkImpl?.(chunk);
    };
    /** The assistant voice input's proven graph. Attached directly when the
     *  worklet cannot be created, and live as the handover target when a
     *  worklet that attached never delivers a chunk. */
    const attachScriptProcessor = () => {
        if (!audio || !sourceNode || scriptAttached) return;
        try {
            const proc = audio.createScriptProcessor(4096, 1, 1);
            proc.onaudioprocess = (event) => {
                pushChunk(event.inputBuffer.getChannelData(0));
            };
            sourceNode.connect(proc);
            proc.connect(audio.destination);
            processor = proc;
            scriptAttached = true;
            noteStage('script-processor', 'attached');
        } catch {
            scriptAttached = false;
            noteStage('script-processor', 'attach-failed');
        }
    };
    const stageBinding = skydiveWindowBinding('SkydiveCaptureStage') ?? skydiveBinding('SkydiveCaptureStage');
    const noteStage = (name: string, detail = '') => {
        if (!stageBinding) return;
        try {
            void Promise.resolve(stageBinding(name, detail)).catch(() => {});
        } catch {
            // Diagnostics only; a failed record must not touch the capture.
        }
    };
    const trackMuted = () => {
        const track = stream?.getAudioTracks?.()[0];
        return !!(track && (track as MediaStreamTrack).muted === true);
    };
    const armFirstChunkWatchdog = () => {
        if (firstChunkWatchdog !== null) window.clearTimeout(firstChunkWatchdog);
        firstChunkWatchdog = window.setTimeout(() => {
            firstChunkWatchdog = null;
            if (closed || failed || receivedChunks > 0) return;
            if (workletAttached && !handoverDone) {
                // The worklet attached but delivers nothing — hand the mic to
                // the ScriptProcessor path (the assistant voice input's proven
                // graph) instead of leaving a dead capture on screen.
                handoverToScriptProcessor('worklet-no-data');
                return;
            }
            failNoData();
        }, SKYDIVE_WORKLET_FIRST_CHUNK_TIMEOUT_MS);
    };
    const armStallWatchdog = () => {
        if (stallWatchdog !== null) return;
        stallWatchdog = window.setInterval(() => {
            if (closed || failed || receivedChunks === 0) return;
            if (Date.now() - lastChunkAt < SKYDIVE_CAPTURE_STALL_TIMEOUT_MS) return;
            if (workletAttached && !handoverDone) {
                handoverToScriptProcessor('worklet-stalled');
                return;
            }
            failNoData();
        }, SKYDIVE_CAPTURE_STALL_TIMEOUT_MS);
    };
    const disarmWatchdogs = () => {
        if (firstChunkWatchdog !== null) {
            window.clearTimeout(firstChunkWatchdog);
            firstChunkWatchdog = null;
        }
        if (stallWatchdog !== null) {
            window.clearInterval(stallWatchdog);
            stallWatchdog = null;
        }
    };
    const failNoData = () => {
        disarmWatchdogs();
        noteStage('no-data', `chunks=0 muted=${trackMuted()} script=${scriptAttached}`);
        fail(new Error(trackMuted()
            ? '麦克风被系统或隐私设置静音，没有音频数据，Skydive 已关闭'
            : '麦克风没有音频数据，请检查输入设备，Skydive 已关闭'));
    };
    const handoverToScriptProcessor = (reason: string) => {
        if (closed || failed || handoverDone || !audio || !sourceNode) return;
        handoverDone = true;
        noteStage('handover', reason);
        if (workletNode) {
            try {
                sourceNode.disconnect(workletNode);
            } catch {
                // Already disconnected.
            }
            try {
                workletNode.disconnect();
            } catch {
                // Already disconnected.
            }
            try {
                workletNode?.port?.close?.();
            } catch {
                // Already closed.
            }
            workletNode = null;
        }
        workletAttached = false;
        attachScriptProcessor();
        if (!scriptAttached) {
            failNoData();
            return;
        }
        // The new path must prove itself from zero: with the old chunk count
        // still on the books the re-armed first-chunk watchdog would no-op
        // (receivedChunks > 0) and a second dead path would only surface on
        // the next stall tick. Resetting also pauses the stall watchdog
        // (receivedChunks === 0 skips it) until the first new chunk.
        receivedChunks = 0;
        lastChunkAt = Date.now();
        armFirstChunkWatchdog();
    };
    const stopLocal = () => {
        disarmWatchdogs();
        if (timer !== null) {
            window.clearInterval(timer);
            timer = null;
        }
        stream?.getTracks().forEach((track) => track.stop());
        stream = null;
        try {
            sourceNode?.disconnect();
        } catch {
            // Already disconnected.
        }
        sourceNode = null;
        pushChunkImpl = null;
        workletAttached = false;
        scriptAttached = false;
        handoverDone = false;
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
        offPtt?.();
        offPtt = undefined;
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
        const seq = ++skydiveGlobalFinishSeq;
        const finishWithSeq =
            skydiveBinding('SkydiveFinishUtteranceWithSeq') ??
            skydiveWindowBinding('SkydiveFinishUtteranceWithSeq');
        if (finishWithSeq) {
            return finishWithSeq(text, seq) as Promise<void>;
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
        if (!stream) {
            fail(new Error('当前环境不能采集麦克风（没有可用的流），Skydive 已关闭'));
            return;
        }
        const micTracks = stream.getAudioTracks();
        noteStage('mic-open', `tracks=${micTracks.length}, muted=${micTracks[0]?.muted === true}, state=${micTracks[0]?.readyState ?? 'n/a'}`);
        const Ctx = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
        if (!Ctx) {
            fail(new Error('当前环境不能采集麦克风，Skydive 已关闭'));
            return;
        }
        try {
            audio = new Ctx();
            // A suspended context delivers no chunks at all: the graph exists,
            // the capture is dead, nothing throws. Resume once (the arm click's
            // transient activation may have expired across the binding awaits)
            // and refuse a context that still will not run.
            if (audio.state === 'suspended' && typeof audio.resume === 'function') {
                try {
                    await skydiveStageTimeout(Promise.resolve(audio.resume()), 'audio resume');
                } catch {
                    // Re-checked below.
                }
            }
            if (audio.state === 'suspended') {
                noteStage('audio-context', 'suspended');
                fail(new Error('音频设备没有启动，Skydive 已关闭'));
                return;
            }
            const sampleRate = audio.sampleRate > 0 ? audio.sampleRate : SKYDIVE_DEFAULT_SAMPLE_RATE;
            noteStage('audio-context', `state=${String(audio.state)}, rate=${sampleRate}`);
            let windowSeconds = 0;
            let transcribePcm: ((pcm: Float32Array, sampleRate: number) => Promise<string>) | undefined;
            let transcribeEarlyPcm: ((pcm: Float32Array, sampleRate: number) => Promise<string>) | undefined;
            let earlyAsr = true;
            let mergeMs = 0;
            const configBinding = skydiveBinding('SkydivePartialConfig');
            if (configBinding) {
                let cfg: { use_pcm?: unknown; window_seconds?: unknown; early_asr?: unknown; merge_ms?: unknown } | null = null;
                try {
                    cfg = (await skydiveStageTimeout(Promise.resolve(configBinding()), 'partial config')) as { use_pcm?: unknown; window_seconds?: unknown; early_asr?: unknown; merge_ms?: unknown } | null;
                } catch {
                    cfg = null;
                }
                if (closed) return;
                if (cfg && cfg.early_asr === false) earlyAsr = false;
                if (cfg && typeof cfg.merge_ms === 'number' && cfg.merge_ms >= 0) mergeMs = cfg.merge_ms;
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
                if (earlyAsr) {
                    const earlyBinding = skydiveWindowBinding('SkydiveTranscribePCMEarly') ?? skydiveBinding('SkydiveTranscribePCMEarly');
                    if (earlyBinding) {
                        transcribeEarlyPcm = createSkydivePCMTranscriber(
                            (pcmBase64, rate, reqId) => Promise.resolve(earlyBinding(pcmBase64, rate, reqId)).then((v) => String(v ?? '')),
                        );
                    }
                }
            }
            const captureMode = readSkydiveCaptureMode();
            const nearFieldThreshold = readSkydiveVoiceThreshold();
            const vadBinding = skydiveBinding('SkydiveVADFeed');
            let vadChain: Promise<void> = Promise.resolve();
            let vadPending = 0;
            pushChunkImpl = (chunk) => {
                clock?.push(chunk);
                // PTT mode uses explicit key press/release for framing — skip
                // Silero VAD IPC so background noise cannot cut off a held key
                // and idle PTT consumes zero VAD CPU. Also cap queued VAD IPCs
                // to 2 so slow CPUs never build an unbounded promise backlog.
                if (!vadBinding || captureMode === 'ptt' || vadPending >= 2) return;
                vadPending++;
                const b64 = skydiveEncodePCM16B64(chunk);
                vadChain = vadChain.then(async () => {
                    if (closed) return;
                    try {
                        const res = (await vadBinding(b64, sampleRate, false)) as { speech?: unknown; ended?: unknown } | null;
                        if (res && res.speech === true) clock?.noteSpeechActive?.();
                        if (res && res.ended === true) clock?.noteSpeechEnd();
                    } catch {
                        // VAD unavailable: the RMS endpoint remains the fallback.
                    }
                }).finally(() => {
                    vadPending = Math.max(0, vadPending - 1);
                });
            };
            resetVadStream = () => {
                if (!vadBinding || captureMode === 'ptt') return;
                vadChain = vadChain.then(async () => {
                    if (closed) return;
                    try {
                        await vadBinding('', sampleRate, true);
                    } catch {
                        // VAD unavailable: the RMS endpoint remains the fallback.
                    }
                });
            };
            const metricBinding = skydiveBinding('SkydiveReportVoiceMetric');
            const verifySpeakerBinding = skydiveWindowBinding('SkydiveVerifySpeakerPCM') ?? skydiveBinding('SkydiveVerifySpeakerPCM');
            if (captureMode === 'ptt' && typeof EventsOn === 'function') {
                const cancel = EventsOn('skydive:ptt', (payload: unknown) => {
                    if (!payload || typeof payload !== 'object') return;
                    const active = (payload as { active?: unknown }).active === true;
                    clock?.setPTTActive?.(active);
                });
                if (typeof cancel === 'function') offPtt = cancel;
            }
            clock = createSkydivePartialClock({
                transcribe: (wav) => TranscribeAudioBase64(wav),
                transcribePcm,
                transcribeEarlyPcm,
                verifySpeakerPcm: verifySpeakerBinding
                    ? async (pcm, rate) => {
                        const res = (await verifySpeakerBinding(skydiveEncodePCM16B64(pcm), rate)) as { matched?: unknown } | null;
                        return !res || res.matched !== false;
                    }
                    : undefined,
                onVoiceMetric: metricBinding
                    ? (metric) => {
                        void Promise.resolve(metricBinding(metric.endpointSource, metric.decodeCount, metric.decodeMs, metric.decodeAudioSec, metric.onsetAt, metric.firstCaptionMs)).catch(() => {
                            // Metric reporting is best-effort; the sentence already finalized.
                        });
                    }
                    : undefined,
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
            }, { sampleRate, partialMinMs: options.partialMinMs, windowSeconds, earlyAsr, mergeMs, nearFieldThreshold, captureMode });
            sourceNode = audio.createMediaStreamSource(stream);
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
                    // A bounded load: on timeout the catch below takes the
                    // ScriptProcessor path; a late resolution of the module
                    // load carries no further code with it.
                    await skydiveStageTimeout(audio.audioWorklet.addModule(url), 'worklet module');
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
                    sourceNode.connect(node);
                    node.connect(audio.destination);
                    workletNode = node;
                    workletAttached = true;
                    noteStage('worklet', 'attached');
                } catch {
                    // A worklet that cannot attach falls through to the
                    // ScriptProcessor below; the handover watchdog covers the
                    // one that attaches but never fires.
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
                attachScriptProcessor();
                if (!scriptAttached) {
                    fail(new Error('当前环境不能建立音频采集，Skydive 已关闭'));
                    return;
                }
            }
            const onEnded = () => fail(new Error(SKYDIVE_MIC_ENDED_ERROR));
            for (const track of stream.getTracks()) {
                track.onended = onEnded;
                if (typeof track.addEventListener === 'function') track.addEventListener('ended', onEnded);
            }
            timer = window.setInterval(() => { void clock?.tick(Date.now()); }, SKYDIVE_PARTIAL_INTERVAL_MS);
            lastChunkAt = Date.now();
            armStallWatchdog();
            armFirstChunkWatchdog();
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
