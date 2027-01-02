package mrdp

import (
	"bytes"
	"testing"
	"time"
)

func TestMRDP3HeaderAndInputBatchRoundTrip(t *testing.T) {
	evs := []MRDP3InputEvent{
		{EvType: MRDP3InputMove, NX: NormalizeCoordU16(0.5), NY: NormalizeCoordU16(0.25)},
		{EvType: MRDP3InputDown, BtnOrMod: 2, NX: NormalizeCoordU16(1.0), NY: 0, Flags: MRDP3InputFlagKeyDown},
		{EvType: MRDP3InputWheel, DYOrExtra: -120},
	}
	raw := EncodeMRDP3InputBatch(42, 12345, evs)
	h, payload, err := DecodeMRDP3Frame(raw)
	if err != nil {
		t.Fatalf("DecodeMRDP3Frame: %v", err)
	}
	if h.Version != MRDP3Version || h.MsgType != MRDP3MsgInputBatch || h.Seq != 42 || h.Aux != 12345 {
		t.Fatalf("unexpected header: %+v", h)
	}
	got, err := DecodeMRDP3InputBatch(payload)
	if err != nil {
		t.Fatalf("DecodeMRDP3InputBatch: %v", err)
	}
	if len(got) != 3 || got[1].BtnOrMod != 2 || got[2].DYOrExtra != -120 {
		t.Fatalf("unexpected events: %+v", got)
	}
	if px := UnnormalizeCoordU16(got[1].NX, 3840); px != 3839 {
		t.Fatalf("expected 3839 for max X, got %v", px)
	}
}

func TestMRDP3VideoChunkSplitAndReassembleOutOfOrder(t *testing.T) {
	src := bytes.Repeat([]byte{0x00, 0x00, 0x00, 0x01, 0x65, 0xAA, 0xBB, 0xCC}, 4000) // 32KB
	chunks := SplitMRDP3VideoChunks(MRDP3CodecH264, 7, 999, true, src, MRDP3VideoChunkSize)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks for 32KB frame, got %d", len(chunks))
	}
	r := NewMRDP3VideoReassembler(15 * time.Millisecond)
	now := time.Now()
	// Deliver chunks out of order: 2, 0, 1.
	for _, idx := range []int{2, 0} {
		h, p, err := DecodeMRDP3Frame(chunks[idx])
		if err != nil {
			t.Fatalf("decode chunk %d: %v", idx, err)
		}
		_, _, _, done, _ := r.Push(h, p, now)
		if done {
			t.Fatalf("should not complete before all chunks arrive")
		}
	}
	h, p, _ := DecodeMRDP3Frame(chunks[1])
	got, codec, key, done, needKey := r.Push(h, p, now)
	if !done || !key || codec != MRDP3CodecH264 || needKey || !bytes.Equal(got, src) {
		t.Fatalf("reassembly mismatch: done=%v key=%v codec=%d needKey=%v len=%d", done, key, codec, needKey, len(got))
	}
}

func TestMRDP3PolishRectAndTextCommit(t *testing.T) {
	img := []byte{0x89, 0x50, 0x4E, 0x47, 1, 2, 3, 4}
	raw, err := EncodeMRDP3PolishRect(10, 9, 100, 200, 320, 180, img)
	if err != nil {
		t.Fatalf("EncodeMRDP3PolishRect: %v", err)
	}
	h, payload, err := DecodeMRDP3Frame(raw)
	if err != nil {
		t.Fatalf("DecodeMRDP3Frame: %v", err)
	}
	if h.MsgType != MRDP3MsgPolishRect || h.Aux != 9 {
		t.Fatalf("unexpected polish header: %+v", h)
	}
	x, y, w, hh, gotImg, err := DecodeMRDP3PolishRect(payload)
	if err != nil || x != 100 || y != 200 || w != 320 || hh != 180 || !bytes.Equal(gotImg, img) {
		t.Fatalf("unexpected polish body: (%d,%d %dx%d) err=%v", x, y, w, hh, err)
	}

	txtRaw := EncodeMRDP3TextCommit(11, "中文测试 IME")
	th, tp, err := DecodeMRDP3Frame(txtRaw)
	if err != nil || th.MsgType != MRDP3MsgTextCommit || string(tp) != "中文测试 IME" {
		t.Fatalf("unexpected text commit: %+v %q err=%v", th, string(tp), err)
	}
}

func TestMRDP3FrameAck(t *testing.T) {
	raw := EncodeMRDP3FrameAck(55, 8888)
	if len(raw) != MRDP3HeaderSize {
		t.Fatalf("expected 16B FrameAck, got %d", len(raw))
	}
	h, p, err := DecodeMRDP3Frame(raw)
	if err != nil || h.MsgType != MRDP3MsgFrameAck || h.Seq != 55 || h.Aux != 8888 || len(p) != 0 {
		t.Fatalf("unexpected ack: %+v len=%d err=%v", h, len(p), err)
	}
}

func TestMRDP3VideoReassemblerDynamicModes(t *testing.T) {
	src := bytes.Repeat([]byte{0x01, 0x02, 0x03, 0x04}, 8000) // 32KB (3 chunks)
	chunks := SplitMRDP3VideoChunks(MRDP3CodecH264, 10, 100, true, src, MRDP3VideoChunkSize)
	now := time.Now()

	// Reliable mode (timeout < 0): 500ms gap between chunks must NOT drop frame.
	rel := NewMRDP3VideoReassembler(-1)
	h0, p0, _ := DecodeMRDP3Frame(chunks[0])
	h1, p1, _ := DecodeMRDP3Frame(chunks[1])
	h2, p2, _ := DecodeMRDP3Frame(chunks[2])
	rel.Push(h0, p0, now)
	rel.Push(h1, p1, now.Add(250*time.Millisecond))
	got, _, key, done, needKey := rel.Push(h2, p2, now.Add(500*time.Millisecond))
	if !done || !key || needKey || !bytes.Equal(got, src) {
		t.Fatalf("reliable mode failed: done=%v key=%v needKey=%v len=%d", done, key, needKey, len(got))
	}

	// PruneBefore clears older incomplete entries without touching newer ones.
	dChunks := SplitMRDP3VideoChunks(MRDP3CodecH264, 20, 200, false, src, MRDP3VideoChunkSize)
	dh0, dp0, _ := DecodeMRDP3Frame(dChunks[0])
	rel.Push(dh0, dp0, now)
	rel.PruneBefore(21)
	if len(rel.pending) != 0 {
		t.Fatalf("expected PruneBefore(21) to clear seq 20, got %d", len(rel.pending))
	}

	// Switching to UDP mode via SetTimeout(15ms): expired delta frame requests keyframe.
	rel.SetTimeout(15 * time.Millisecond)
	rel.Push(dh0, dp0, now)
	single := SplitMRDP3VideoChunks(MRDP3CodecH264, 22, 220, false, []byte{1, 2, 3}, MRDP3VideoChunkSize)
	sh0, sp0, _ := DecodeMRDP3Frame(single[0])
	_, _, _, _, needKey = rel.Push(sh0, sp0, now.Add(30*time.Millisecond))
	if !needKey {
		t.Fatalf("expected expired delta frame in UDP mode to set needKeyframe=true")
	}
}
