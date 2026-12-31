// Package mrdp implements the pure Go MRDP/2 (MaClaw Remote Desktop Protocol v2)
// wire framing, channel multiplexing definitions, lease state machine, ticket
// verification, and safety helpers shared by maclaw-rdpd, desktopd, MaClawSrv,
// and guiapp.
//
// This package must remain 100% pure Go with zero CGO dependencies so that it
// compiles and passes tests on Windows, macOS, Linux, and CGO_ENABLED=0 CI.
package mrdp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Protocol constants for MRDP/2.
const (
	Version byte = 0x02

	HeaderSize = 16

	// DefaultContainerPort is the internal bridge port maclaw-rdpd listens on
	// inside cloud desktop containers (kept separate from VNC websockify 6081+
	// and CDP/file proxy 19020+ ports).
	DefaultContainerPort = 19100

	// QueryParam enables MRDP/2 negotiation over existing /h264 WebSocket routes
	// without Sec-WebSocket-Protocol (avoids RFC 6455 browser handshake errors
	// against legacy servers).
	QueryParam = "proto"
	QueryValue = "mrdp2"

	// Payload limits enforced across all channels.
	MaxFramePayloadBytes = 8 << 20   // 8 MiB hard frame limit
	MaxClipboardText     = 1 << 20   // 1 MiB
	MaxClipboardImage    = 4 << 20   // 4 MiB
	MaxFileSizeBytes     = 100 << 20 // 100 MiB
	FileChunkSizeBytes   = 64 << 10  // 64 KiB
)

// Virtual Channel IDs (RDP DVC style).
const (
	ChanControl   byte = 0x01
	ChanInput     byte = 0x02
	ChanCursor    byte = 0x03
	ChanVideo     byte = 0x04
	ChanAudio     byte = 0x05
	ChanClipboard byte = 0x06
	ChanFile      byte = 0x07
	ChanBotRPC    byte = 0x08
)

// Header Flags bitmask.
const (
	FlagKeyframe    byte = 1 << 0
	FlagCompressed  byte = 1 << 1
	FlagEndOfStream byte = 1 << 2
	FlagUrgent      byte = 1 << 3
)

// Message types per channel (subset used in framing and routing).
const (
	// ch_control
	MsgHello          byte = 0x01
	MsgHelloAck       byte = 0x02
	MsgPing           byte = 0x03
	MsgPong           byte = 0x04
	MsgLeaseChanged   byte = 0x05
	MsgRevoke         byte = 0x06
	MsgDisplayState   byte = 0x07
	MsgResizeDisplay  byte = 0x08
	MsgDisplayResized byte = 0x09
	MsgSelectMonitor  byte = 0x0A
	MsgTelemetry      byte = 0x0B
	MsgError          byte = 0x0F

	// ch_input
	MsgInputBatch byte = 0x10
	MsgTextCommit byte = 0x11

	// ch_cursor
	MsgCursorShape byte = 0x20
	MsgCursorSet   byte = 0x21

	// ch_video
	MsgVideoFrame      byte = 0x30
	MsgRequestKeyframe byte = 0x31

	// ch_audio
	MsgAudioFrame byte = 0x40

	// ch_clipboard
	MsgClipboardOffer byte = 0x50
	MsgClipboardData  byte = 0x51

	// ch_file
	MsgFileBegin  byte = 0x60
	MsgFileChunk  byte = 0x61
	MsgFileCredit byte = 0x62
	MsgFileEnd    byte = 0x63
	MsgFileAbort  byte = 0x64

	// ch_bot_rpc
	MsgBotObserveReq     byte = 0x70
	MsgBotObserveResp    byte = 0x71
	MsgBotActReq         byte = 0x72
	MsgBotActResp        byte = 0x73
	MsgBotSubscribeReq   byte = 0x74
	MsgBotEvent          byte = 0x75
	MsgBotHandoffSummary byte = 0x76
)

// Structured machine-readable error codes (never match natural language text).
const (
	ErrUnauthorized         = "ERR_UNAUTHORIZED"
	ErrTicketExpired        = "ERR_TICKET_EXPIRED"
	ErrTicketRevoked        = "ERR_TICKET_REVOKED"
	ErrScopeDenied          = "ERR_SCOPE_DENIED"
	ErrLeaseHeldByHuman     = "ERR_LEASE_HELD_BY_HUMAN"
	ErrLeaseHeldByBot       = "ERR_LEASE_HELD_BY_BOT"
	ErrDisplayAsleep        = "ERR_DISPLAY_ASLEEP"
	ErrDisplayUnavailable   = "ERR_DISPLAY_UNAVAILABLE"
	ErrDisplayEpochMismatch = "ERR_DISPLAY_EPOCH_MISMATCH"
	ErrResizeRejected       = "ERR_RESIZE_REJECTED"
	ErrHandleStale          = "ERR_HANDLE_STALE"
	ErrPreconditionFailed   = "ERR_PRECONDITION_FAILED"
	ErrActionInFlight       = "ERR_ACTION_IN_FLIGHT"
	ErrSettleTimeout        = "ERR_SETTLE_TIMEOUT"
	ErrCodecUnsupported     = "ERR_CODEC_UNSUPPORTED"
	ErrRateLimited          = "ERR_RATE_LIMITED"
	ErrPayloadTooLarge      = "ERR_PAYLOAD_TOO_LARGE"
	ErrFilePathInvalid      = "ERR_FILE_PATH_INVALID"
)

// Client connection roles.
const (
	RoleHuman    = "human"
	RoleBot      = "bot"
	RoleObserver = "observer"
)

// Display lifecycle states.
const (
	DisplayRunning  = "running"
	DisplaySleeping = "sleeping"
	DisplayStarting = "starting"
)

// ActAndSettle completion reasons.
const (
	SettleQuiet           = "quiet"
	SettleCDPIdle         = "cdp_idle"
	SettleTimeoutAnimated = "timeout_animated"
	SettleNoChange        = "no_change"
)

// Sentinel errors for frame decoding.
var (
	ErrBadVersion     = errors.New("mrdp: unsupported protocol version")
	ErrPayloadTooBig  = errors.New("mrdp: frame payload exceeds limit")
	ErrTruncatedFrame = errors.New("mrdp: truncated frame header")
)

// Header is the fixed 16-byte big-endian MRDP/2 frame header.
type Header struct {
	Version       byte
	Channel       byte
	MsgType       byte
	Flags         byte
	Seq           uint32
	TimestampUS   uint32
	PayloadLength uint32
}

// Frame pairs a parsed MRDP/2 header with its raw payload bytes.
type Frame struct {
	Header  Header
	Payload []byte
}

// EncodeHeader writes h into dst (must be at least HeaderSize bytes).
func EncodeHeader(dst []byte, h Header) {
	if h.Version == 0 {
		h.Version = Version
	}
	dst[0] = h.Version
	dst[1] = h.Channel
	dst[2] = h.MsgType
	dst[3] = h.Flags
	binary.BigEndian.PutUint32(dst[4:8], h.Seq)
	binary.BigEndian.PutUint32(dst[8:12], h.TimestampUS)
	binary.BigEndian.PutUint32(dst[12:16], h.PayloadLength)
}

// DecodeHeader parses a 16-byte MRDP/2 header from src.
func DecodeHeader(src []byte) (Header, error) {
	if len(src) < HeaderSize {
		return Header{}, ErrTruncatedFrame
	}
	h := Header{
		Version:       src[0],
		Channel:       src[1],
		MsgType:       src[2],
		Flags:         src[3],
		Seq:           binary.BigEndian.Uint32(src[4:8]),
		TimestampUS:   binary.BigEndian.Uint32(src[8:12]),
		PayloadLength: binary.BigEndian.Uint32(src[12:16]),
	}
	if h.Version != Version {
		return Header{}, fmt.Errorf("%w: got 0x%02x", ErrBadVersion, h.Version)
	}
	if int(h.PayloadLength) > MaxFramePayloadBytes {
		return Header{}, fmt.Errorf("%w: %d bytes", ErrPayloadTooBig, h.PayloadLength)
	}
	return h, nil
}

// EncodeFrame serializes a full MRDP/2 frame into a contiguous byte slice.
func EncodeFrame(f Frame) ([]byte, error) {
	if len(f.Payload) > MaxFramePayloadBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrPayloadTooBig, len(f.Payload))
	}
	h := f.Header
	if h.Version == 0 {
		h.Version = Version
	}
	h.PayloadLength = uint32(len(f.Payload))
	out := make([]byte, HeaderSize+len(f.Payload))
	EncodeHeader(out[:HeaderSize], h)
	copy(out[HeaderSize:], f.Payload)
	return out, nil
}

// DecodeFrame parses a full MRDP/2 frame from a contiguous byte slice.
func DecodeFrame(src []byte) (Frame, error) {
	h, err := DecodeHeader(src)
	if err != nil {
		return Frame{}, err
	}
	end := HeaderSize + int(h.PayloadLength)
	if len(src) < end {
		return Frame{}, ErrTruncatedFrame
	}
	payload := make([]byte, h.PayloadLength)
	copy(payload, src[HeaderSize:end])
	return Frame{Header: h, Payload: payload}, nil
}

// WriteFrame writes a single MRDP/2 frame to w.
func WriteFrame(w io.Writer, f Frame) error {
	raw, err := EncodeFrame(f)
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// ReadFrame reads a single MRDP/2 frame from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	h, err := DecodeHeader(hdr[:])
	if err != nil {
		return Frame{}, err
	}
	var payload []byte
	if h.PayloadLength > 0 {
		payload = make([]byte, h.PayloadLength)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Header: h, Payload: payload}, nil
}

// Caps describes client or server protocol capabilities.
type Caps struct {
	Codecs         []string `json:"codecs,omitempty"`
	HWCursor       bool     `json:"hw_cursor,omitempty"`
	IMECommit      bool     `json:"ime_commit,omitempty"`
	DynamicResize  bool     `json:"dynamic_resize,omitempty"`
	SmoothWheel    bool     `json:"smooth_wheel,omitempty"`
	Touch          bool     `json:"touch,omitempty"`
	AudioOpus      bool     `json:"audio_opus,omitempty"`
	PreferSWCanvas bool     `json:"prefer_sw_canvas,omitempty"`
	WebRTC         bool     `json:"webrtc,omitempty"`
}

// Monitor describes a physical or virtual display output.
type Monitor struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	X           int     `json:"x"`
	Y           int     `json:"y"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	ScaleFactor float64 `json:"scale_factor"`
	Primary     bool    `json:"primary"`
}

// HelloRequest is sent by a client to negotiate an MRDP/2 session.
type HelloRequest struct {
	Role    string `json:"role"`
	Caps    Caps   `json:"caps"`
	Version string `json:"version,omitempty"`
}

// HelloAck is the server negotiation response.
type HelloAck struct {
	Proto        string    `json:"proto"`
	ExecutorID   string    `json:"executor_id"`
	DisplayEpoch uint64    `json:"display_epoch"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	DPI          int       `json:"dpi"`
	Monitors     []Monitor `json:"monitors,omitempty"`
	DisplayState string    `json:"display_state"`
	LeaseState   string    `json:"lease_state"`
	LeaseHolder  string    `json:"lease_holder,omitempty"`
	Caps         Caps      `json:"caps"`
	Version      string    `json:"version"`
}

// Rect is an axis-aligned rectangle in display pixels.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// InputEvent represents one input action in an InputBatch.
type InputEvent struct {
	Type   string  `json:"t"` // move|down|up|wheel_notch|wheel_smooth|touch|key_down|key_up|release_all
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	DX     float64 `json:"dx,omitempty"`
	DY     float64 `json:"dy,omitempty"`
	Button int     `json:"b,omitempty"`
	Code   string  `json:"code,omitempty"`
	TouchID int    `json:"touch_id,omitempty"`
	Phase  string  `json:"phase,omitempty"` // begin|move|end|cancel
}

// InputBatch groups input events stamped with a monotonic sequence and display epoch.
type InputBatch struct {
	Seq          uint32       `json:"seq"`
	DisplayEpoch uint64       `json:"display_epoch"`
	Events       []InputEvent `json:"events"`
}

// TextCommit delivers committed Unicode text from the host IME directly.
type TextCommit struct {
	TextUTF8   string `json:"text_utf8"`
	ReplaceLen int    `json:"replace_len,omitempty"`
}

// ResizeDisplay requests a dynamic resolution/DPI change.
type ResizeDisplay struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	DPI    int `json:"dpi"`
}

// ClampResize validates and enforces legal even-aligned resolution bounds.
func ClampResize(w, h int) (int, int, bool) {
	if w < 1024 || h < 640 || w > 2560 || h > 1440 {
		return 0, 0, false
	}
	w -= w % 2
	h -= h % 2
	return w, h, true
}

// WindowInfo describes a top-level desktop window.
type WindowInfo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	App    string `json:"app"`
	Active bool   `json:"active"`
	Bounds Rect   `json:"bounds"`
}

// UINode is one element in the fused AT-SPI2 / CDP accessibility tree.
type UINode struct {
	Handle     string  `json:"handle"`
	Role       string  `json:"role"`
	Name       string  `json:"name"`
	Value      string  `json:"value,omitempty"`
	Redacted   bool    `json:"redacted,omitempty"`
	InputType  string  `json:"input_type,omitempty"`
	Focused    bool    `json:"focused,omitempty"`
	Enabled    bool    `json:"enabled"`
	Bounds     Rect    `json:"bounds"`
	NormX      float64 `json:"norm_x"`
	NormY      float64 `json:"norm_y"`
	NormW      float64 `json:"norm_w"`
	NormH      float64 `json:"norm_h"`
	Source     string  `json:"source"` // "cdp" | "atspi" | "uia" | "ax"
}

// ObserveRequest asks maclaw-rdpd for a hybrid structured + pixel snapshot.
type ObserveRequest struct {
	IncludeWindows bool   `json:"include_windows"`
	IncludeA11y    bool   `json:"include_a11y"`
	IncludeCDP     bool   `json:"include_cdp"`
	ScreenshotMode string `json:"screenshot_mode"` // none|full|dirty_roi|custom_roi
	ROI            *Rect  `json:"roi,omitempty"`
	MaxDepth       int    `json:"max_depth,omitempty"`
}

// ObserveResponse returns a redacted hybrid desktop snapshot.
type ObserveResponse struct {
	ExecutorID   string       `json:"executor_id"`
	DisplayEpoch uint64       `json:"display_epoch"`
	Width        int          `json:"width"`
	Height       int          `json:"height"`
	ActiveWindow *WindowInfo  `json:"active_window,omitempty"`
	Windows      []WindowInfo `json:"windows,omitempty"`
	UINodes      []UINode     `json:"ui_nodes,omitempty"`
	ActiveURL    string       `json:"active_url,omitempty"`
	ImagePNG     []byte       `json:"image_png,omitempty"`
	DirtyRect    *Rect        `json:"dirty_rect,omitempty"`
}

// Precondition prevents blind Bot clicks after resize or focus drift.
type Precondition struct {
	DisplayEpoch   uint64 `json:"display_epoch,omitempty"`
	ActiveWindowID string `json:"active_window_id,omitempty"`
}

// SettlePolicy configures XDamage/CDP settle detection without blind sleeps.
type SettlePolicy struct {
	QuietMS             int     `json:"quiet_ms"`
	MaxWaitMS           int     `json:"max_wait_ms"`
	MinDirtyAreaRatio   float64 `json:"min_dirty_area_ratio"`
	WaitForFirstChangeMS int    `json:"wait_for_first_change_ms,omitempty"`
	WatchCDPNetworkIdle bool    `json:"watch_cdp_network_idle,omitempty"`
}

// BotAction is one atomic action inside ActAndSettle.
type BotAction struct {
	Kind     string  `json:"kind"` // click|double_click|move|drag|wheel|key|text_commit|focus_window
	Handle   string  `json:"handle,omitempty"`
	X        float64 `json:"x,omitempty"`
	Y        float64 `json:"y,omitempty"`
	DeltaY   float64 `json:"delta_y,omitempty"`
	Button   int     `json:"button,omitempty"`
	Code     string  `json:"code,omitempty"`
	Text     string  `json:"text,omitempty"`
	WindowID string  `json:"window_id,omitempty"`
}

// ActAndSettleRequest executes actions idempotently and waits for visual settle.
type ActAndSettleRequest struct {
	IdempotencyKey   string        `json:"idempotency_key"`
	Precondition     *Precondition `json:"precondition,omitempty"`
	Actions          []BotAction   `json:"actions"`
	SettlePolicy     SettlePolicy  `json:"settle_policy"`
	ReturnScreenshot bool          `json:"return_screenshot"`
}

// ActAndSettleResponse reports atomic execution and settle outcome.
type ActAndSettleResponse struct {
	ExecutorID     string `json:"executor_id"`
	DisplayEpoch   uint64 `json:"display_epoch"`
	ExecutedCount  int    `json:"executed_count"`
	Settled        bool   `json:"settled"`
	SettleReason   string `json:"settle_reason"`
	ElapsedMS      int64  `json:"elapsed_ms"`
	DirtyBBox      *Rect  `json:"dirty_bbox,omitempty"`
	WindowChanged  bool   `json:"window_changed"`
	URLChanged     bool   `json:"url_changed"`
	ActiveURL      string `json:"active_url,omitempty"`
	PostScreenshot []byte `json:"post_screenshot,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
	Replayed       bool   `json:"replayed,omitempty"`
}

// TakeoverHandoffSummary summarizes what changed while a human held takeover.
type TakeoverHandoffSummary struct {
	DisplayEpochStart uint64       `json:"display_epoch_start"`
	DisplayEpochEnd   uint64       `json:"display_epoch_end"`
	StartedAtMS       int64        `json:"started_at_ms"`
	EndedAtMS         int64        `json:"ended_at_ms"`
	ActiveWindow      *WindowInfo  `json:"active_window,omitempty"`
	ActiveURL         string       `json:"active_url,omitempty"`
	VisitedWindows    []string     `json:"visited_windows,omitempty"`
	UINodes           []UINode     `json:"ui_nodes,omitempty"`
	ScreenshotPNG     []byte       `json:"screenshot_png,omitempty"`
}

// ClipboardMessage carries clipboard metadata/data with echo prevention fields.
type ClipboardMessage struct {
	Serial          uint64   `json:"serial"`
	OriginSessionID string   `json:"origin_session_id"`
	ContentSHA256   string   `json:"content_sha256"`
	MimeTypes       []string `json:"mime_types,omitempty"`
	Mime            string   `json:"mime,omitempty"`
	Data            []byte   `json:"data,omitempty"`
}

// ErrorPayload is sent on ch_control with MsgError.
type ErrorPayload struct {
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	RetryMS int    `json:"retry_ms,omitempty"`
}
