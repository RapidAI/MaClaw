package mrdp

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// MRDP/3 binary wire protocol (clean-slate, zero-JSON hot path).
//
// All multi-byte integers are Big-Endian so Go servers, TypeScript DataView
// clients, and Flutter Dart ByteData clients stay byte-for-byte identical.
//
// Fixed 16-byte header:
//   [0]     Version      (0x03)
//   [1]     MsgType      (0x01..0x10)
//   [2]     Flags        (bit0=Keyframe, bit1=Urgent, bit2=Lossless)
//   [3]     CodecID      (0x00=none, 0x01=H264, 0x02=HEVC, 0x03=AV1, 0x04=H264_444)
//   [4..7]  Seq          (uint32 monotonic frame/message sequence)
//   [8..11] Aux          (TimestampMS relative to session start, OR BaseSeq for PolishRect)
//   [12..15] PayloadLen  (uint32 length of payload following this 16-byte header)
const (
	MRDP3Version    byte = 0x03
	MRDP3HeaderSize      = 16

	// MaxChunkPayload is kept at 12 KiB so every VideoChunk fits safely
	// inside the 16 KiB SCTP message limit of browser WebRTC DataChannels.
	MRDP3VideoChunkSize = 12 * 1024

	// MaxPolishRectBytes caps a single idle lossless polish patch to avoid
	// sudden bandwidth spikes on slow links while fitting dense 2K/4K UI tiles.
	MRDP3MaxPolishRectBytes = 900 * 1024

	// Default delta-frame reassembly drop timeout on lossy transports.
	MRDP3DefaultReassembleTimeout = 15 * time.Millisecond

	// InputEvent wire size in bytes.
	MRDP3InputEventSize = 12
)

// MRDP/3 Message Types.
const (
	MRDP3MsgVideoChunk  byte = 0x01
	MRDP3MsgPolishRect  byte = 0x02
	MRDP3MsgInputBatch  byte = 0x03
	MRDP3MsgFrameAck    byte = 0x04
	MRDP3MsgCursorShape byte = 0x05
	MRDP3MsgCursorPos   byte = 0x06
	MRDP3MsgAudioOpus   byte = 0x07
	MRDP3MsgTextCommit  byte = 0x08
	MRDP3MsgControlJSON byte = 0x10
)

// MRDP/3 Header Flags.
const (
	MRDP3FlagKeyframe byte = 1 << 0
	MRDP3FlagUrgent   byte = 1 << 1
	MRDP3FlagLossless byte = 1 << 2
)

// MRDP/3 Codec IDs.
const (
	MRDP3CodecNone    byte = 0x00
	MRDP3CodecH264    byte = 0x01
	MRDP3CodecHEVC    byte = 0x02
	MRDP3CodecAV1     byte = 0x03
	MRDP3CodecH264444 byte = 0x04
)

// MRDP/3 InputBatch event types.
const (
	MRDP3InputMove  byte = 0x01
	MRDP3InputDown  byte = 0x02
	MRDP3InputUp    byte = 0x03
	MRDP3InputWheel byte = 0x04
	MRDP3InputKey   byte = 0x05
)

// MRDP3Header is the decoded 16-byte fixed header.
type MRDP3Header struct {
	Version    byte
	MsgType    byte
	Flags      byte
	CodecID    byte
	Seq        uint32
	Aux        uint32 // TimestampMS (relative) or BaseSeq for PolishRect
	PayloadLen uint32
}

// MRDP3InputEvent is one fixed 12-byte input event using uint16 normalized
// coordinates (0..65535), making clicks resolution-independent across resizes.
//
// Wire layout (12 bytes):
//   [0]     EvType    (Move/Down/Up/Wheel/Key)
//   [1]     BtnOrMod  (mouse button 0=left,1=mid,2=right; or modifier bits)
//   [2..3]  NX        (uint16 normalized X 0..65535)
//   [4..5]  NY        (uint16 normalized Y 0..65535)
//   [6..7]  DXOrVK    (int16 wheel deltaX or Win32 VK code)
//   [8..9]  DYOrExtra (int16 wheel deltaY)
//   [10..11] Flags    (bit0=keyDown, bit1=extended)
type MRDP3InputEvent struct {
	EvType    byte
	BtnOrMod  byte
	NX        uint16
	NY        uint16
	DXOrVK    int16
	DYOrExtra int16
	Flags     uint16
}

// MRDP3InputFlags constants.
const (
	MRDP3InputFlagKeyDown  uint16 = 1 << 0
	MRDP3InputFlagExtended uint16 = 1 << 1
)

// NormalizeCoordU16 maps [0..1] float into uint16 [0..65535].
func NormalizeCoordU16(v float64) uint16 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 65535
	}
	return uint16(v*65535 + 0.5)
}

// UnnormalizeCoordU16 maps uint16 [0..65535] into screen pixel coordinate [0..size-1].
func UnnormalizeCoordU16(v uint16, size int) float64 {
	if size <= 1 {
		return 0
	}
	return float64(v) / 65535.0 * float64(size-1)
}

// EncodeMRDP3Frame packs a 16-byte header + payload into a single byte slice.
func EncodeMRDP3Frame(msgType, flags, codecID byte, seq, aux uint32, payload []byte) []byte {
	out := make([]byte, MRDP3HeaderSize+len(payload))
	out[0] = MRDP3Version
	out[1] = msgType
	out[2] = flags
	out[3] = codecID
	binary.BigEndian.PutUint32(out[4:8], seq)
	binary.BigEndian.PutUint32(out[8:12], aux)
	binary.BigEndian.PutUint32(out[12:16], uint32(len(payload)))
	copy(out[MRDP3HeaderSize:], payload)
	return out
}

// DecodeMRDP3Frame parses a 16-byte header and returns the payload slice without copying.
func DecodeMRDP3Frame(raw []byte) (MRDP3Header, []byte, error) {
	if len(raw) < MRDP3HeaderSize {
		return MRDP3Header{}, nil, fmt.Errorf("mrdp3: short frame (%d < %d)", len(raw), MRDP3HeaderSize)
	}
	h := MRDP3Header{
		Version:    raw[0],
		MsgType:    raw[1],
		Flags:      raw[2],
		CodecID:    raw[3],
		Seq:        binary.BigEndian.Uint32(raw[4:8]),
		Aux:        binary.BigEndian.Uint32(raw[8:12]),
		PayloadLen: binary.BigEndian.Uint32(raw[12:16]),
	}
	if h.Version != MRDP3Version {
		return MRDP3Header{}, nil, fmt.Errorf("mrdp3: unsupported version 0x%02x", h.Version)
	}
	if uint64(len(raw)-MRDP3HeaderSize) < uint64(h.PayloadLen) {
		return MRDP3Header{}, nil, fmt.Errorf("mrdp3: truncated payload (got %d, want %d)", len(raw)-MRDP3HeaderSize, h.PayloadLen)
	}
	return h, raw[MRDP3HeaderSize : MRDP3HeaderSize+int(h.PayloadLen)], nil
}

// EncodeMRDP3FrameAck creates a 16-byte header-only FrameAck echoing tsMS.
func EncodeMRDP3FrameAck(seq, tsMS uint32) []byte {
	return EncodeMRDP3Frame(MRDP3MsgFrameAck, MRDP3FlagUrgent, MRDP3CodecNone, seq, tsMS, nil)
}

// EncodeMRDP3ControlJSON encodes a low-frequency control message.
func EncodeMRDP3ControlJSON(seq uint32, v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return EncodeMRDP3Frame(MRDP3MsgControlJSON, 0, MRDP3CodecNone, seq, 0, raw), nil
}

// EncodeMRDP3TextCommit encodes raw UTF-8 IME/clipboard text with zero JSON escaping.
func EncodeMRDP3TextCommit(seq uint32, text string) []byte {
	return EncodeMRDP3Frame(MRDP3MsgTextCommit, MRDP3FlagUrgent, MRDP3CodecNone, seq, 0, []byte(text))
}

// EncodeMRDP3InputBatch encodes fixed 12-byte input events into one frame.
func EncodeMRDP3InputBatch(seq, tsMS uint32, events []MRDP3InputEvent) []byte {
	payload := make([]byte, len(events)*MRDP3InputEventSize)
	for i, ev := range events {
		off := i * MRDP3InputEventSize
		payload[off+0] = ev.EvType
		payload[off+1] = ev.BtnOrMod
		binary.BigEndian.PutUint16(payload[off+2:off+4], ev.NX)
		binary.BigEndian.PutUint16(payload[off+4:off+6], ev.NY)
		binary.BigEndian.PutUint16(payload[off+6:off+8], uint16(ev.DXOrVK))
		binary.BigEndian.PutUint16(payload[off+8:off+10], uint16(ev.DYOrExtra))
		binary.BigEndian.PutUint16(payload[off+10:off+12], ev.Flags)
	}
	return EncodeMRDP3Frame(MRDP3MsgInputBatch, MRDP3FlagUrgent, MRDP3CodecNone, seq, tsMS, payload)
}

// DecodeMRDP3InputBatch parses fixed 12-byte events from an InputBatch payload.
func DecodeMRDP3InputBatch(payload []byte) ([]MRDP3InputEvent, error) {
	if len(payload)%MRDP3InputEventSize != 0 {
		return nil, fmt.Errorf("mrdp3: invalid input batch len %d", len(payload))
	}
	n := len(payload) / MRDP3InputEventSize
	out := make([]MRDP3InputEvent, n)
	for i := 0; i < n; i++ {
		off := i * MRDP3InputEventSize
		out[i] = MRDP3InputEvent{
			EvType:    payload[off+0],
			BtnOrMod:  payload[off+1],
			NX:        binary.BigEndian.Uint16(payload[off+2 : off+4]),
			NY:        binary.BigEndian.Uint16(payload[off+4 : off+6]),
			DXOrVK:    int16(binary.BigEndian.Uint16(payload[off+6 : off+8])),
			DYOrExtra: int16(binary.BigEndian.Uint16(payload[off+8 : off+10])),
			Flags:     binary.BigEndian.Uint16(payload[off+10 : off+12]),
		}
	}
	return out, nil
}

// EncodeMRDP3PolishRect encodes a lossless idle text polish patch anchored to baseSeq.
// Payload layout: [x:u16][y:u16][w:u16][h:u16][imageBytes...]
func EncodeMRDP3PolishRect(seq, baseSeq uint32, x, y, w, h uint16, imgBytes []byte) ([]byte, error) {
	if len(imgBytes) == 0 {
		return nil, errors.New("mrdp3: empty polish rect image")
	}
	if len(imgBytes) > MRDP3MaxPolishRectBytes {
		return nil, fmt.Errorf("mrdp3: polish rect exceeds %d bytes (%d)", MRDP3MaxPolishRectBytes, len(imgBytes))
	}
	payloadLen := 8 + len(imgBytes)
	out := make([]byte, MRDP3HeaderSize+payloadLen)
	out[0] = MRDP3Version
	out[1] = MRDP3MsgPolishRect
	out[2] = MRDP3FlagLossless
	out[3] = MRDP3CodecNone
	binary.BigEndian.PutUint32(out[4:8], seq)
	binary.BigEndian.PutUint32(out[8:12], baseSeq)
	binary.BigEndian.PutUint32(out[12:16], uint32(payloadLen))
	binary.BigEndian.PutUint16(out[16:18], x)
	binary.BigEndian.PutUint16(out[18:20], y)
	binary.BigEndian.PutUint16(out[20:22], w)
	binary.BigEndian.PutUint16(out[22:24], h)
	copy(out[24:], imgBytes)
	return out, nil
}

// DecodeMRDP3PolishRect parses a PolishRect payload into target rectangle + image bytes.
func DecodeMRDP3PolishRect(payload []byte) (x, y, w, h uint16, imgBytes []byte, err error) {
	if len(payload) < 8 {
		return 0, 0, 0, 0, nil, errors.New("mrdp3: short polish rect payload")
	}
	x = binary.BigEndian.Uint16(payload[0:2])
	y = binary.BigEndian.Uint16(payload[2:4])
	w = binary.BigEndian.Uint16(payload[4:6])
	h = binary.BigEndian.Uint16(payload[6:8])
	return x, y, w, h, payload[8:], nil
}

// EncodeMRDP3CursorShape encodes a cached cursor bitmap with hotspot.
// Payload layout: [cursor_id:u32][hotX:u16][hotY:u16][pngBytes...]
func EncodeMRDP3CursorShape(seq, cursorID uint32, hotX, hotY uint16, pngBytes []byte) []byte {
	payload := make([]byte, 8+len(pngBytes))
	binary.BigEndian.PutUint32(payload[0:4], cursorID)
	binary.BigEndian.PutUint16(payload[4:6], hotX)
	binary.BigEndian.PutUint16(payload[6:8], hotY)
	copy(payload[8:], pngBytes)
	return EncodeMRDP3Frame(MRDP3MsgCursorShape, 0, MRDP3CodecNone, seq, 0, payload)
}

// EncodeMRDP3CursorPos encodes normalized observer-mode cursor coordinates.
// Payload layout: [nx:u16][ny:u16][visible:u8]
func EncodeMRDP3CursorPos(seq uint32, nx, ny uint16, visible bool) []byte {
	payload := make([]byte, 5)
	binary.BigEndian.PutUint16(payload[0:2], nx)
	binary.BigEndian.PutUint16(payload[2:4], ny)
	if visible {
		payload[4] = 1
	}
	return EncodeMRDP3Frame(MRDP3MsgCursorPos, 0, MRDP3CodecNone, seq, 0, payload)
}

// SplitMRDP3VideoChunks splits one encoded access unit into <= chunkSize MTU
// VideoChunk frames (each carrying a 4-byte [chunk_idx:u16][chunk_total:u16] prefix).
func SplitMRDP3VideoChunks(codecID byte, seq, tsMS uint32, keyframe bool, data []byte, chunkSize int) [][]byte {
	if chunkSize <= 0 {
		chunkSize = MRDP3VideoChunkSize
	}
	if len(data) == 0 {
		return nil
	}
	total := (len(data) + chunkSize - 1) / chunkSize
	if total > 65535 {
		return nil
	}
	var flags byte
	if keyframe {
		flags |= MRDP3FlagKeyframe
	}
	out := make([][]byte, total)
	for i := 0; i < total; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(data) {
			end = len(data)
		}
		payloadLen := 4 + (end - start)
		frame := make([]byte, MRDP3HeaderSize+payloadLen)
		frame[0] = MRDP3Version
		frame[1] = MRDP3MsgVideoChunk
		frame[2] = flags
		frame[3] = codecID
		binary.BigEndian.PutUint32(frame[4:8], seq)
		binary.BigEndian.PutUint32(frame[8:12], tsMS)
		binary.BigEndian.PutUint32(frame[12:16], uint32(payloadLen))
		binary.BigEndian.PutUint16(frame[16:18], uint16(i))
		binary.BigEndian.PutUint16(frame[18:20], uint16(total))
		copy(frame[20:], data[start:end])
		out[i] = frame
	}
	return out
}

type chunkAssembly struct {
	codecID   byte
	keyframe  bool
	tsMS      uint32
	total     int
	got       int
	parts     [][]byte
	startedAt time.Time
}

// MRDP3VideoReassembler reassembles chunked VideoChunk frames over unordered
// transports (e.g. WebRTC DataChannel) and drops stale incomplete delta frames.
type MRDP3VideoReassembler struct {
	mu      sync.Mutex
	pending map[uint32]*chunkAssembly
	timeout time.Duration
}

// NewMRDP3VideoReassembler constructs a reassembler with the given timeout.
// Passing timeout < 0 disables wall-clock expiration for reliable ordered
// transports (TCP WebSocket); passing 0 uses MRDP3DefaultReassembleTimeout.
func NewMRDP3VideoReassembler(timeout time.Duration) *MRDP3VideoReassembler {
	if timeout == 0 {
		timeout = MRDP3DefaultReassembleTimeout
	}
	return &MRDP3VideoReassembler{
		pending: make(map[uint32]*chunkAssembly),
		timeout: timeout,
	}
}

// SetTimeout updates the reassembly timeout dynamically (e.g. from measured SRTT
// on WebRTC DataChannels). A negative value disables wall-clock expiration.
func (r *MRDP3VideoReassembler) SetTimeout(d time.Duration) {
	r.mu.Lock()
	r.timeout = d
	r.mu.Unlock()
}

// PruneBefore discards incomplete assemblies strictly older than seq
// (wraparound-safe signed 32-bit comparison) once a newer keyframe completes.
func (r *MRDP3VideoReassembler) PruneBefore(seq uint32) {
	r.mu.Lock()
	for k := range r.pending {
		if int32(seq-k) > 0 {
			delete(r.pending, k)
		}
	}
	r.mu.Unlock()
}

// Push accepts one VideoChunk frame payload. When all chunks for a frame arrive,
// it returns the reassembled access unit and complete=true. If an incomplete
// keyframe expires, needKeyframe=true is returned so the caller can ask for a fresh IDR.
func (r *MRDP3VideoReassembler) Push(h MRDP3Header, payload []byte, now time.Time) (data []byte, codecID byte, keyframe bool, complete bool, needKeyframe bool) {
	if len(payload) < 4 {
		return nil, 0, false, false, false
	}
	idx := int(binary.BigEndian.Uint16(payload[0:2]))
	total := int(binary.BigEndian.Uint16(payload[2:4]))
	if total <= 0 || idx >= total {
		return nil, 0, false, false, false
	}
	body := payload[4:]

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.timeout > 0 {
		for seq, a := range r.pending {
			if now.Sub(a.startedAt) > r.timeout {
				// Any expired incomplete frame (key or delta) breaks the P-frame chain.
				needKeyframe = true
				delete(r.pending, seq)
			}
		}
	}

	if total == 1 {
		out := make([]byte, len(body))
		copy(out, body)
		return out, h.CodecID, (h.Flags & MRDP3FlagKeyframe) != 0, true, needKeyframe
	}

	a, ok := r.pending[h.Seq]
	if !ok {
		if len(r.pending) >= 32 {
			// Evict oldest pending assembly to bound memory under severe packet loss.
			var oldestSeq uint32
			var oldestAt time.Time
			for s, p := range r.pending {
				if oldestAt.IsZero() || p.startedAt.Before(oldestAt) {
					oldestSeq, oldestAt = s, p.startedAt
				}
			}
			if _, ex := r.pending[oldestSeq]; ex {
				needKeyframe = true
				delete(r.pending, oldestSeq)
			}
		}
		a = &chunkAssembly{
			codecID:   h.CodecID,
			keyframe:  (h.Flags & MRDP3FlagKeyframe) != 0,
			tsMS:      h.Aux,
			total:     total,
			parts:     make([][]byte, total),
			startedAt: now,
		}
		r.pending[h.Seq] = a
	}
	if a.total != total {
		return nil, 0, false, false, needKeyframe
	}
	if a.parts[idx] == nil {
		cp := make([]byte, len(body))
		copy(cp, body)
		a.parts[idx] = cp
		a.got++
	}
	if a.got < a.total {
		return nil, 0, false, false, needKeyframe
	}
	size := 0
	for _, p := range a.parts {
		size += len(p)
	}
	out := make([]byte, 0, size)
	for _, p := range a.parts {
		out = append(out, p...)
	}
	delete(r.pending, h.Seq)
	return out, a.codecID, a.keyframe, true, needKeyframe
}
