import { describe, expect, it } from 'vitest';
import {
    MRDP3_CODEC_H264,
    MRDP3_FLAG_KEYFRAME,
    MRDP3_HEADER_SIZE,
    MRDP3_INPUT_DOWN,
    MRDP3_INPUT_MOVE,
    MRDP3_MSG_FRAME_ACK,
    MRDP3_MSG_INPUT_BATCH,
    MRDP3_MSG_TEXT_COMMIT,
    MRDP3_MSG_VIDEO_CHUNK,
    MRDP3_VERSION,
    MRDP3ChunkReassembler,
    decodeMRDP3CursorPos,
    decodeMRDP3Frame,
    decodeMRDP3PolishRect,
    encodeMRDP3Frame,
    encodeMRDP3FrameAck,
    encodeMRDP3InputBatch,
    encodeMRDP3TextCommit,
    mapCodeToVK,
    shouldApplyPolishRect,
} from './mrdp3';

describe('MRDP/3 binary wire protocol', () => {
    it('encodes and decodes 16B FrameAck', () => {
        const buf = encodeMRDP3FrameAck(77, 1234);
        expect(buf.byteLength).toBe(MRDP3_HEADER_SIZE);
        const dec = decodeMRDP3Frame(buf);
        expect(dec?.header.version).toBe(MRDP3_VERSION);
        expect(dec?.header.msgType).toBe(MRDP3_MSG_FRAME_ACK);
        expect(dec?.header.seq).toBe(77);
        expect(dec?.header.aux).toBe(1234);
    });

    it('encodes InputBatch with uint16 normalized coords', () => {
        const buf = encodeMRDP3InputBatch(5, 99, [
            { evType: MRDP3_INPUT_MOVE, nx: 0.5, ny: 0.25 },
            { evType: MRDP3_INPUT_DOWN, btnOrMod: 2, nx: 1, ny: 0 },
        ]);
        const dec = decodeMRDP3Frame(buf)!;
        expect(dec.header.msgType).toBe(MRDP3_MSG_INPUT_BATCH);
        expect(dec.payload.byteLength).toBe(24);
        const dv = new DataView(dec.payload.buffer, dec.payload.byteOffset, dec.payload.byteLength);
        expect(dv.getUint8(12)).toBe(MRDP3_INPUT_DOWN);
        expect(dv.getUint8(13)).toBe(2);
        expect(dv.getUint16(14, false)).toBe(65535);
    });

    it('encodes UTF-8 TextCommit with zero JSON escaping', () => {
        const buf = encodeMRDP3TextCommit(9, '你好 MRDP/3');
        const dec = decodeMRDP3Frame(buf)!;
        expect(dec.header.msgType).toBe(MRDP3_MSG_TEXT_COMMIT);
        expect(new TextDecoder().decode(dec.payload)).toBe('你好 MRDP/3');
    });

    it('reassembles out-of-order VideoChunks and drops stale frames', () => {
        const reasm = new MRDP3ChunkReassembler(15);
        const mkChunk = (seq: number, idx: number, total: number, body: number[], key = true) => {
            const payload = new Uint8Array(4 + body.length);
            const dv = new DataView(payload.buffer);
            dv.setUint16(0, idx, false);
            dv.setUint16(2, total, false);
            payload.set(body, 4);
            return decodeMRDP3Frame(
                encodeMRDP3Frame(MRDP3_MSG_VIDEO_CHUNK, key ? MRDP3_FLAG_KEYFRAME : 0, MRDP3_CODEC_H264, seq, 500, payload),
            )!;
        };

        const c1 = mkChunk(10, 1, 2, [3, 4]);
        const c0 = mkChunk(10, 0, 2, [1, 2]);
        expect(reasm.push(c1.header, c1.payload, 100).complete).toBe(false);
        const done = reasm.push(c0.header, c0.payload, 105);
        expect(done.complete).toBe(true);
        expect(done.keyframe).toBe(true);
        expect(Array.from(done.data!)).toEqual([1, 2, 3, 4]);

        // Incomplete keyframe expires after >15ms and signals needKeyframe.
        const stale = mkChunk(11, 0, 2, [9], true);
        reasm.push(stale.header, stale.payload, 200);
        const next = mkChunk(12, 0, 1, [7], false);
        const res = reasm.push(next.header, next.payload, 230);
        expect(res.needKeyframe).toBe(true);
        expect(res.complete).toBe(true);

        // Incomplete delta frame expires after >15ms and also signals needKeyframe.
        const staleDelta = mkChunk(13, 0, 2, [9], false);
        reasm.push(staleDelta.header, staleDelta.payload, 300);
        const afterDelta = mkChunk(14, 0, 1, [8], false);
        expect(reasm.push(afterDelta.header, afterDelta.payload, 330).needKeyframe).toBe(true);

        // Overflowing >32 incomplete frames evicts oldest and signals needKeyframe.
        let overflowed = false;
        for (let s = 100; s < 140; s++) {
            const ch = mkChunk(s, 0, 2, [1], false);
            if (reasm.push(ch.header, ch.payload, 500).needKeyframe) overflowed = true;
        }
        expect(overflowed).toBe(true);

        // Reliable mode (timeoutMS=0): never drops an in-flight chunk by wall clock;
        // prunes only when pruneBefore() is called on a newer complete keyframe.
        const reliable = new MRDP3ChunkReassembler(0);
        const r0 = mkChunk(200, 0, 2, [1, 2], true);
        const r1 = mkChunk(200, 1, 2, [3, 4], true);
        expect(reliable.push(r0.header, r0.payload, 1000).complete).toBe(false);
        const rDone = reliable.push(r1.header, r1.payload, 1500);
        expect(rDone.complete).toBe(true);
        expect(rDone.needKeyframe).toBe(false);
        reliable.pruneBefore(201);
        reliable.setTimeoutMS(80);
    });

    it('guards PolishRect against stale overwrite and decodes CursorPos', () => {
        expect(shouldApplyPolishRect(10, 10)).toBe(true);
        expect(shouldApplyPolishRect(9, 10)).toBe(false);

        const p = new Uint8Array([0, 10, 0, 20, 0, 100, 0, 50, 0x89, 0x50]);
        const rect = decodeMRDP3PolishRect(p)!;
        expect(rect.x).toBe(10);
        expect(rect.y).toBe(20);
        expect(rect.w).toBe(100);
        expect(rect.h).toBe(50);
        expect(Array.from(rect.image)).toEqual([0x89, 0x50]);

        const cp = decodeMRDP3CursorPos(new Uint8Array([0x80, 0x00, 0x00, 0x00, 1]))!;
        expect(cp.visible).toBe(true);
        expect(cp.nx).toBeCloseTo(0.5, 2);

        expect(mapCodeToVK('KeyA')).toBe(65);
        expect(mapCodeToVK('Digit5')).toBe(53);
        expect(mapCodeToVK('Enter')).toBe(0x0d);
        expect(mapCodeToVK('F5')).toBe(0x74);
        expect(mapCodeToVK('Control_L')).toBe(0xa2);
    });
});
