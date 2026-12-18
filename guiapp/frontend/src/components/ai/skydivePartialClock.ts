import { SkydiveFinishUtterance, SkydiveHearPartial, TranscribeAudioBase64 } from '../../../wailsjs/go/main/App';

export const SKYDIVE_PARTIAL_INTERVAL_MS = 250;

export function skydivePartialDue(elapsedMs: number, inflight: boolean, samples: number): boolean {
    return !inflight && samples > 0 && elapsedMs >= SKYDIVE_PARTIAL_INTERVAL_MS;
}

export function skydiveEncodeWavB64(samples: Float32Array, sampleRate = 16000): string {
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

export interface SkydivePartialClock {
    push(chunk: Float32Array): void;
    tick(now: number): Promise<void>;
    end(finalText: string): Promise<void>;
}

export function createSkydivePartialClock(handlers: {
    transcribe: (wavB64: string) => Promise<string>;
    hear: (text: string) => Promise<void>;
    finish: (text: string) => Promise<void>;
}): SkydivePartialClock {
    const samples: number[] = [];
    let inflight = false;
    let lastTick = 0;
    let stopped = false;
    return {
        push(chunk) {
            if (stopped) return;
            for (let i = 0; i < chunk.length; i++) samples.push(chunk[i]);
        },
        async tick(now) {
            if (!skydivePartialDue(now - lastTick, inflight, samples.length)) return;
            lastTick = now;
            inflight = true;
            const wav = skydiveEncodeWavB64(Float32Array.from(samples));
            try {
                const text = (await handlers.transcribe(wav)).trim();
                if (!stopped && text) await handlers.hear(text);
            } finally {
                inflight = false;
            }
        },
        async end(finalText) {
            stopped = true;
            await handlers.finish(finalText);
        },
    };
}

export function startSkydivePartialCapture(): () => void {
    const media = typeof navigator !== 'undefined' ? navigator.mediaDevices : undefined;
    if (!media || typeof media.getUserMedia !== 'function') return () => {};
    if (typeof TranscribeAudioBase64 !== 'function' || typeof SkydiveHearPartial !== 'function') return () => {};
    const clock = createSkydivePartialClock({
        transcribe: (wav) => TranscribeAudioBase64(wav),
        hear: (text) => SkydiveHearPartial(text),
        finish: (text) => (typeof SkydiveFinishUtterance === 'function' ? SkydiveFinishUtterance(text) : Promise.resolve()),
    });
    let closed = false;
    let stream: MediaStream | null = null;
    let audio: AudioContext | null = null;
    const timer = window.setInterval(() => { void clock.tick(Date.now()); }, SKYDIVE_PARTIAL_INTERVAL_MS);
    void media.getUserMedia({ audio: { channelCount: 1, echoCancellation: false, noiseSuppression: false } }).then((opened) => {
        if (closed) {
            opened.getTracks().forEach((track) => track.stop());
            return;
        }
        stream = opened;
        const Ctx = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
        if (!Ctx) return;
        audio = new Ctx({ sampleRate: 16000 });
        const source = audio.createMediaStreamSource(opened);
        const processor = audio.createScriptProcessor(4096, 1, 1);
        processor.onaudioprocess = (event) => {
            clock.push(event.inputBuffer.getChannelData(0));
        };
        source.connect(processor);
        processor.connect(audio.destination);
    }).catch(() => {});
    return () => {
        closed = true;
        window.clearInterval(timer);
        stream?.getTracks().forEach((track) => track.stop());
        void audio?.close();
        void clock.end('');
    };
}
