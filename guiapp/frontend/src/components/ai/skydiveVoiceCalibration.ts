import { openSkydiveMicrophone } from './skydiveMicrophone';
import { skydiveEncodePCM16B64 } from './skydivePartialClock';

export type SkydiveCaptureMode = 'continuous' | 'ptt';

const VOICE_THRESHOLD_KEY = 'maclaw.skydive.voiceThreshold';
const CAPTURE_MODE_KEY = 'maclaw.skydive.captureMode';

export function readSkydiveVoiceThreshold(): number {
    try {
        if (typeof localStorage === 'undefined') return 0;
        const raw = Number(localStorage.getItem(VOICE_THRESHOLD_KEY));
        if (Number.isFinite(raw) && raw >= 0.015 && raw <= 0.25) return raw;
    } catch { /* ignore */ }
    return 0;
}

export function writeSkydiveVoiceThreshold(threshold: number): void {
    try {
        if (typeof localStorage === 'undefined') return;
        if (threshold <= 0) {
            localStorage.removeItem(VOICE_THRESHOLD_KEY);
        } else {
            localStorage.setItem(VOICE_THRESHOLD_KEY, threshold.toFixed(4));
        }
    } catch { /* ignore */ }
}

export function readSkydiveCaptureMode(): SkydiveCaptureMode {
    try {
        if (typeof localStorage === 'undefined') return 'continuous';
        return localStorage.getItem(CAPTURE_MODE_KEY) === 'ptt' ? 'ptt' : 'continuous';
    } catch {
        return 'continuous';
    }
}

export function writeSkydiveCaptureMode(mode: SkydiveCaptureMode): void {
    try {
        if (typeof localStorage === 'undefined') return;
        localStorage.setItem(CAPTURE_MODE_KEY, mode);
    } catch { /* ignore */ }
}

function appBinding(name: string): ((...args: unknown[]) => unknown) | null {
    try {
        const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
        const fn = app ? app[name] : undefined;
        return typeof fn === 'function' ? (fn as (...args: unknown[]) => unknown).bind(app) : null;
    } catch {
        return null;
    }
}

function calcRms(samples: Float32Array): number {
    let sum = 0;
    for (let i = 0; i < samples.length; i++) sum += samples[i] * samples[i];
    return samples.length > 0 ? Math.sqrt(sum / samples.length) : 0;
}

export interface SkydiveCalibrationResult {
    ambientRms: number;
    speakerRms: number;
    threshold: number;
    voiceprintEnrolled: boolean;
    voiceprintError?: string;
}

/** Runs a ~3.5s guided near-field + CAM++ voiceprint calibration:
 *  1) 1.0s ambient silence measurement
 *  2) 2.5s operator normal-volume speech sample -> near-field threshold + CAM++ enroll. */
export async function runSkydiveVoiceCalibration(
    onStage?: (stage: 'ambient' | 'speak' | 'enrolling') => void,
): Promise<SkydiveCalibrationResult> {
    const mic = await openSkydiveMicrophone();
    if (!mic.stream) {
        throw new Error('当前环境无法打开麦克风');
    }
    const AudioCtx = (window as unknown as { AudioContext?: typeof AudioContext; webkitAudioContext?: typeof AudioContext }).AudioContext
        ?? (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AudioCtx) {
        mic.stop();
        throw new Error('当前环境不支持音频采集');
    }
    const ctx = new AudioCtx();
    let source: MediaStreamAudioSourceNode | null = null;
    let processor: ScriptProcessorNode | null = null;
    const ambientRmsSamples: number[] = [];
    const speechRmsSamples: number[] = [];
    const speechChunks: Float32Array[] = [];
    let phase: 'ambient' | 'speak' | 'done' = 'ambient';
    const sampleRate = ctx.sampleRate || 16000;

    try {
        if (ctx.state === 'suspended') {
            try { await ctx.resume(); } catch { /* ignore */ }
        }
        source = ctx.createMediaStreamSource(mic.stream);
        processor = ctx.createScriptProcessor(4096, 1, 1);
        processor.onaudioprocess = (ev: AudioProcessingEvent) => {
            const ch = ev.inputBuffer.getChannelData(0);
            if (!ch || ch.length === 0) return;
            const rms = calcRms(ch);
            if (phase === 'ambient') {
                ambientRmsSamples.push(rms);
            } else if (phase === 'speak') {
                speechRmsSamples.push(rms);
                speechChunks.push(new Float32Array(ch));
            }
        };
        source.connect(processor);
        processor.connect(ctx.destination);

        onStage?.('ambient');
        await new Promise((r) => window.setTimeout(r, 1000));
        phase = 'speak';
        onStage?.('speak');
        await new Promise((r) => window.setTimeout(r, 2500));
        phase = 'done';
    } finally {
        try { processor?.disconnect(); } catch { /* ignore */ }
        try { source?.disconnect(); } catch { /* ignore */ }
        try { await ctx.close(); } catch { /* ignore */ }
        mic.stop();
    }

    const avg = (arr: number[]) => (arr.length ? arr.reduce((a, b) => a + b, 0) / arr.length : 0);
    const topMean = (arr: number[]) => {
        if (!arr.length) return 0;
        const sorted = [...arr].sort((a, b) => b - a);
        const take = Math.max(1, Math.ceil(sorted.length * 0.4));
        return avg(sorted.slice(0, take));
    };
    const ambientRms = avg(ambientRmsSamples);
    const speakerRms = topMean(speechRmsSamples);
    if (speakerRms < 0.012 || speakerRms <= ambientRms * 1.15) {
        throw new Error('未检测到清晰的近场人声，请靠近麦克风正常音量重试');
    }
    const threshold = Math.min(0.12, Math.max(0.015, ambientRms + (speakerRms - ambientRms) * 0.42));
    writeSkydiveVoiceThreshold(threshold);

    // Merge recorded speech chunks for CAM++ voiceprint enrollment.
    let total = 0;
    for (const c of speechChunks) total += c.length;
    const merged = new Float32Array(total);
    let off = 0;
    for (const c of speechChunks) {
        merged.set(c, off);
        off += c.length;
    }

    let voiceprintEnrolled = false;
    let voiceprintError: string | undefined;
    const enroll = appBinding('SkydiveEnrollSpeakerVoiceprint');
    if (enroll && merged.length > 0) {
        onStage?.('enrolling');
        try {
            const b64 = skydiveEncodePCM16B64(merged);
            await Promise.resolve(enroll(b64, sampleRate));
            voiceprintEnrolled = true;
        } catch (err) {
            voiceprintError = err instanceof Error ? err.message : String(err || '声纹注册失败');
        }
    }

    return {
        ambientRms,
        speakerRms,
        threshold,
        voiceprintEnrolled,
        voiceprintError,
    };
}
