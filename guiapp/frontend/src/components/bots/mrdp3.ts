// Clean-slate MRDP/3 binary wire protocol (byte-for-byte mirror of corelib/mrdp/mrdp3.go).
// All multi-byte integers are Big-Endian.

export const MRDP3_VERSION = 0x03;
export const MRDP3_HEADER_SIZE = 16;
export const MRDP3_INPUT_EVENT_SIZE = 12;

export const MRDP3_MSG_VIDEO_CHUNK = 0x01;
export const MRDP3_MSG_POLISH_RECT = 0x02;
export const MRDP3_MSG_INPUT_BATCH = 0x03;
export const MRDP3_MSG_FRAME_ACK = 0x04;
export const MRDP3_MSG_CURSOR_SHAPE = 0x05;
export const MRDP3_MSG_CURSOR_POS = 0x06;
export const MRDP3_MSG_AUDIO_OPUS = 0x07;
export const MRDP3_MSG_TEXT_COMMIT = 0x08;
export const MRDP3_MSG_CONTROL_JSON = 0x10;

export const MRDP3_FLAG_KEYFRAME = 1 << 0;
export const MRDP3_FLAG_URGENT = 1 << 1;
export const MRDP3_FLAG_LOSSLESS = 1 << 2;

export const MRDP3_CODEC_NONE = 0x00;
export const MRDP3_CODEC_H264 = 0x01;
export const MRDP3_CODEC_HEVC = 0x02;
export const MRDP3_CODEC_AV1 = 0x03;
export const MRDP3_CODEC_H264_444 = 0x04;

export const MRDP3_INPUT_MOVE = 0x01;
export const MRDP3_INPUT_DOWN = 0x02;
export const MRDP3_INPUT_UP = 0x03;
export const MRDP3_INPUT_WHEEL = 0x04;
export const MRDP3_INPUT_KEY = 0x05;

export const MRDP3_INPUT_FLAG_KEYDOWN = 1 << 0;

export type MRDP3Header = {
    version: number;
    msgType: number;
    flags: number;
    codecID: number;
    seq: number;
    aux: number; // relative TimestampMS or BaseSeq for PolishRect
    payloadLen: number;
};

export type MRDP3InputEvent = {
    evType: number;
    btnOrMod?: number;
    nx?: number; // [0..1]
    ny?: number; // [0..1]
    dxOrVK?: number;
    dyOrExtra?: number;
    flags?: number;
};

export function normalizeCoordU16(v: number): number {
    if (!Number.isFinite(v) || v <= 0) return 0;
    if (v >= 1) return 65535;
    return Math.round(v * 65535);
}

// mapCodeToVK converts browser/X11 key codes (e.g. "KeyA", "Digit5", "Enter")
// into Win32 VK codes matching vkToCode() in rdpd/mrdp3_ws.go.
export function mapCodeToVK(code: string): number {
    const c = (code || '').trim();
    if (c.length === 4 && c.startsWith('Key')) {
        const ch = c.charCodeAt(3);
        if (ch >= 65 && ch <= 90) return ch;
    }
    if (c.length === 6 && c.startsWith('Digit')) {
        const ch = c.charCodeAt(5);
        if (ch >= 48 && ch <= 57) return ch;
    }
    if (c.length === 1) {
        const u = c.toUpperCase().charCodeAt(0);
        if ((u >= 65 && u <= 90) || (u >= 48 && u <= 57)) return u;
    }
    const fMatch = /^F([1-9]|1[0-2])$/i.exec(c);
    if (fMatch) return 0x6f + Number(fMatch[1]);
    switch (c) {
        case 'Enter': return 0x0d;
        case 'Backspace': return 0x08;
        case 'Tab': return 0x09;
        case 'Escape': return 0x1b;
        case 'Space':
        case ' ': return 0x20;
        case 'Delete': return 0x2e;
        case 'Insert': return 0x2d;
        case 'Home': return 0x24;
        case 'End': return 0x23;
        case 'PageUp': return 0x21;
        case 'PageDown': return 0x22;
        case 'ArrowLeft': return 0x25;
        case 'ArrowUp': return 0x26;
        case 'ArrowRight': return 0x27;
        case 'ArrowDown': return 0x28;
        case 'ControlLeft':
        case 'Control_L': return 0xa2;
        case 'ControlRight':
        case 'Control_R': return 0xa3;
        case 'ShiftLeft':
        case 'Shift_L': return 0xa0;
        case 'ShiftRight':
        case 'Shift_R': return 0xa1;
        case 'AltLeft':
        case 'Alt_L': return 0xa4;
        case 'AltRight':
        case 'Alt_R': return 0xa5;
        case 'MetaLeft':
        case 'Super_L': return 0x5b;
        case 'MetaRight':
        case 'Super_R': return 0x5c;
        default: return 0;
    }
}

export function encodeMRDP3Frame(
    msgType: number,
    flags: number,
    codecID: number,
    seq: number,
    aux: number,
    payload?: Uint8Array,
): ArrayBuffer {
    const bodyLen = payload ? payload.byteLength : 0;
    const buf = new ArrayBuffer(MRDP3_HEADER_SIZE + bodyLen);
    const dv = new DataView(buf);
    dv.setUint8(0, MRDP3_VERSION);
    dv.setUint8(1, msgType);
    dv.setUint8(2, flags);
    dv.setUint8(3, codecID);
    dv.setUint32(4, seq >>> 0, false);
    dv.setUint32(8, aux >>> 0, false);
    dv.setUint32(12, bodyLen >>> 0, false);
    if (payload && bodyLen > 0) {
        new Uint8Array(buf, MRDP3_HEADER_SIZE).set(payload);
    }
    return buf;
}

export function decodeMRDP3Frame(buf: ArrayBuffer): { header: MRDP3Header; payload: Uint8Array } | null {
    if (buf.byteLength < MRDP3_HEADER_SIZE) return null;
    const dv = new DataView(buf);
    const version = dv.getUint8(0);
    if (version !== MRDP3_VERSION) return null;
    const payloadLen = dv.getUint32(12, false);
    if (buf.byteLength - MRDP3_HEADER_SIZE < payloadLen) return null;
    return {
        header: {
            version,
            msgType: dv.getUint8(1),
            flags: dv.getUint8(2),
            codecID: dv.getUint8(3),
            seq: dv.getUint32(4, false),
            aux: dv.getUint32(8, false),
            payloadLen,
        },
        payload: new Uint8Array(buf, MRDP3_HEADER_SIZE, payloadLen),
    };
}

export function encodeMRDP3FrameAck(seq: number, echoedTsMS: number): ArrayBuffer {
    return encodeMRDP3Frame(MRDP3_MSG_FRAME_ACK, MRDP3_FLAG_URGENT, MRDP3_CODEC_NONE, seq, echoedTsMS);
}

export function encodeMRDP3InputBatch(seq: number, tsMS: number, events: MRDP3InputEvent[]): ArrayBuffer {
    const payload = new Uint8Array(events.length * MRDP3_INPUT_EVENT_SIZE);
    const dv = new DataView(payload.buffer);
    events.forEach((ev, i) => {
        const off = i * MRDP3_INPUT_EVENT_SIZE;
        dv.setUint8(off + 0, ev.evType & 0xff);
        dv.setUint8(off + 1, (ev.btnOrMod ?? 0) & 0xff);
        dv.setUint16(off + 2, normalizeCoordU16(ev.nx ?? 0), false);
        dv.setUint16(off + 4, normalizeCoordU16(ev.ny ?? 0), false);
        dv.setInt16(off + 6, ev.dxOrVK ?? 0, false);
        dv.setInt16(off + 8, ev.dyOrExtra ?? 0, false);
        dv.setUint16(off + 10, (ev.flags ?? 0) & 0xffff, false);
    });
    return encodeMRDP3Frame(MRDP3_MSG_INPUT_BATCH, MRDP3_FLAG_URGENT, MRDP3_CODEC_NONE, seq, tsMS, payload);
}

export function encodeMRDP3TextCommit(seq: number, text: string): ArrayBuffer {
    return encodeMRDP3Frame(
        MRDP3_MSG_TEXT_COMMIT,
        MRDP3_FLAG_URGENT,
        MRDP3_CODEC_NONE,
        seq,
        0,
        new TextEncoder().encode(text),
    );
}

export function encodeMRDP3ControlJSON(seq: number, obj: Record<string, unknown>): ArrayBuffer {
    return encodeMRDP3Frame(
        MRDP3_MSG_CONTROL_JSON,
        0,
        MRDP3_CODEC_NONE,
        seq,
        0,
        new TextEncoder().encode(JSON.stringify(obj)),
    );
}

export function decodeMRDP3PolishRect(payload: Uint8Array): {
    x: number; y: number; w: number; h: number; image: Uint8Array;
} | null {
    if (payload.byteLength < 8) return null;
    const dv = new DataView(payload.buffer, payload.byteOffset, payload.byteLength);
    return {
        x: dv.getUint16(0, false),
        y: dv.getUint16(2, false),
        w: dv.getUint16(4, false),
        h: dv.getUint16(6, false),
        image: payload.subarray(8),
    };
}

export function decodeMRDP3CursorShape(payload: Uint8Array): {
    cursorID: number; hotX: number; hotY: number; png: Uint8Array;
} | null {
    if (payload.byteLength < 8) return null;
    const dv = new DataView(payload.buffer, payload.byteOffset, payload.byteLength);
    return {
        cursorID: dv.getUint32(0, false),
        hotX: dv.getUint16(4, false),
        hotY: dv.getUint16(6, false),
        png: payload.subarray(8),
    };
}

export function decodeMRDP3CursorPos(payload: Uint8Array): {
    nx: number; ny: number; visible: boolean;
} | null {
    if (payload.byteLength < 5) return null;
    const dv = new DataView(payload.buffer, payload.byteOffset, payload.byteLength);
    return {
        nx: dv.getUint16(0, false) / 65535,
        ny: dv.getUint16(2, false) / 65535,
        visible: dv.getUint8(4) !== 0,
    };
}

export function shouldApplyPolishRect(baseSeq: number, lastPaintedVideoSeq: number): boolean {
    return baseSeq >= lastPaintedVideoSeq;
}

// probeMRDP3HardwareCodecs probes real WebCodecs decode support on the client
// in priority order: AV1 HW -> HEVC HW -> H.264 High 4:4:4 -> H.264 High HW.
export async function probeMRDP3HardwareCodecs(): Promise<string[]> {
    if (typeof VideoDecoder === 'undefined' || typeof VideoDecoder.isConfigSupported !== 'function') {
        return ['h264'];
    }
    const candidates: Array<{ id: string; codec: string }> = [
        { id: 'av1', codec: 'av01.0.08M.08' },
        { id: 'hevc', codec: 'hvc1.1.6.L123.B0' },
        { id: 'h264_444', codec: 'avc1.F4002A' },
        { id: 'h264_hw', codec: 'avc1.64002A' },
    ];
    const supported: string[] = [];
    for (const c of candidates) {
        try {
            const res = await VideoDecoder.isConfigSupported({
                codec: c.codec,
                hardwareAcceleration: 'prefer-hardware',
            });
            if (res.supported) supported.push(c.id);
        } catch {
            /* unsupported profile */
        }
    }
    if (!supported.includes('h264')) supported.push('h264');
    return supported;
}

type PendingFrame = {
    codecID: number;
    keyframe: boolean;
    tsMS: number;
    total: number;
    got: number;
    parts: (Uint8Array | null)[];
    startedAt: number;
};

export class MRDP3ChunkReassembler {
    private pending = new Map<number, PendingFrame>();
    // timeoutMS <= 0 disables wall-clock expiration for reliable ordered transports
    // (TCP WebSocket), avoiding artificial drops on multi-chunk IDR keyframes.
    // For unreliable UDP WebRTC, update timeoutMS dynamically from measured SRTT.
    constructor(private timeoutMS = 0) {}

    setTimeoutMS(ms: number): void {
        this.timeoutMS = ms > 0 ? ms : 0;
    }

    reset(): void {
        this.pending.clear();
    }

    pruneBefore(seq: number): void {
        for (const k of this.pending.keys()) {
            // Signed 32-bit difference handles uint32 sequence wraparound cleanly.
            if (((seq - k) | 0) > 0) {
                this.pending.delete(k);
            }
        }
    }

    push(header: MRDP3Header, payload: Uint8Array, nowMS = performance.now()): {
        complete: boolean;
        needKeyframe: boolean;
        codecID: number;
        keyframe: boolean;
        tsMS: number;
        data?: Uint8Array;
    } {
        let needKeyframe = false;
        if (this.timeoutMS > 0) {
            for (const [seq, f] of this.pending) {
                if (nowMS - f.startedAt > this.timeoutMS) {
                    needKeyframe = true;
                    this.pending.delete(seq);
                }
            }
        }
        if (payload.byteLength < 4) {
            return { complete: false, needKeyframe, codecID: 0, keyframe: false, tsMS: 0 };
        }
        const dv = new DataView(payload.buffer, payload.byteOffset, payload.byteLength);
        const idx = dv.getUint16(0, false);
        const total = dv.getUint16(2, false);
        if (total <= 0 || idx >= total) {
            return { complete: false, needKeyframe, codecID: 0, keyframe: false, tsMS: 0 };
        }
        const body = payload.subarray(4);
        const keyframe = (header.flags & MRDP3_FLAG_KEYFRAME) !== 0;

        if (total === 1) {
            const copy = new Uint8Array(body.byteLength);
            copy.set(body);
            return { complete: true, needKeyframe, codecID: header.codecID, keyframe, tsMS: header.aux, data: copy };
        }
        let entry = this.pending.get(header.seq);
        if (!entry) {
            while (this.pending.size >= 32) {
                const oldest = this.pending.keys().next().value;
                if (oldest === undefined) break;
                this.pending.delete(oldest);
                needKeyframe = true;
            }
            entry = {
                codecID: header.codecID,
                keyframe,
                tsMS: header.aux,
                total,
                got: 0,
                parts: new Array<Uint8Array | null>(total).fill(null),
                startedAt: nowMS,
            };
            this.pending.set(header.seq, entry);
        }
        if (entry.total !== total) {
            return { complete: false, needKeyframe, codecID: 0, keyframe: false, tsMS: 0 };
        }
        if (entry.parts[idx] === null) {
            const copy = new Uint8Array(body.byteLength);
            copy.set(body);
            entry.parts[idx] = copy;
            entry.got += 1;
        }
        if (entry.got < entry.total) {
            return { complete: false, needKeyframe, codecID: 0, keyframe: false, tsMS: 0 };
        }
        let size = 0;
        for (const p of entry.parts) size += p ? p.byteLength : 0;
        const out = new Uint8Array(size);
        let offset = 0;
        for (const p of entry.parts) {
            if (!p) continue;
            out.set(p, offset);
            offset += p.byteLength;
        }
        this.pending.delete(header.seq);
        return { complete: true, needKeyframe, codecID: entry.codecID, keyframe: entry.keyframe, tsMS: entry.tsMS, data: out };
    }
}
