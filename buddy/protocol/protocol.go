// Package protocol defines the MaClaw Buddy host <-> device wire protocol.
//
// The device is an ESP32-S3 companion display reached over USB-Serial/JTAG.
// Frames are single-line UTF-8 JSON terminated by '\n'. The constants and
// limits in this file are mirrored by protocol/spec.json; protocol_test.go
// fails when the two drift apart.
package protocol

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	// Version is the wire protocol version exchanged in hello messages.
	Version = 2
	// MaxLineBytes is the maximum encoded frame size including the newline.
	MaxLineBytes = 1024
	// MaxCurrent is the maximum number of in-progress tasks in one state frame.
	MaxCurrent = 5
	// MaxTitleBytes is the maximum UTF-8 byte length of a task title.
	MaxTitleBytes = 64
	// MaxPhaseBytes is the maximum UTF-8 byte length of a phase label.
	MaxPhaseBytes = 48
	// MaxElapsedBytes is the maximum UTF-8 byte length of an age label.
	MaxElapsedBytes = 16
	// MaxNoticeBodyBytes is the maximum UTF-8 byte length of a notice body.
	// The notice page draws it as at most two 24px lines.
	MaxNoticeBodyBytes = 96
	// MaxNoticeTTL is the longest a notice may stay on the glass, in seconds.
	// A notice is an interruption, not a page: it must expire on its own even
	// if the host that sent it never comes back.
	MaxNoticeTTL = 600

	// HeartbeatInterval is how often the host sends heartbeat frames.
	HeartbeatInterval = 3
	// OfflineAfter is how long the device waits without any host frame before
	// it treats the host as offline.
	OfflineAfter = 10
	// StaleAfter is how old a state snapshot may be before the host marks it
	// stale for the device UI.
	StaleAfter = 60
)

// MessageType classifies a protocol frame.
type MessageType string

const (
	TypeHello      MessageType = "hello"
	TypeState      MessageType = "state"
	TypeAmbient    MessageType = "ambient"
	TypePet        MessageType = "pet"
	TypeHeartbeat  MessageType = "heartbeat"
	TypeAssetChunk MessageType = "asset_chunk"
	TypeClock      MessageType = "clock"
	TypeCelebrate  MessageType = "celebrate"
	TypeSound      MessageType = "sound"
	TypeNotice     MessageType = "notice"
	TypeSilence    MessageType = "silence"
	TypeStateAck   MessageType = "state_ack"
	TypeLog        MessageType = "log"
	TypeAssetAck   MessageType = "asset_ack"
	TypeInput      MessageType = "input"
)

// AssetAck reports how many bytes of one pet-asset frame the device has
// committed. USB CDC offers no application backpressure, so the host sends
// the next chunk only after this ack arrives.
type AssetAck struct {
	Frame int  `json:"frame"`
	Bytes int  `json:"bytes"`
	Ready bool `json:"ready,omitempty"`
}

// SoundEffectCount is the number of clips embedded in the firmware.
const SoundEffectCount = 5

var (
	// ErrNotJSON reports a line that does not start with a JSON object. The
	// device console is expected to be silent, but boot ROM chatter and a
	// misconfigured build must never break the host parser.
	ErrNotJSON = errors.New("buddy: line is not a JSON object")
	// ErrLineTooLong reports an over-long frame. It is recoverable: the
	// reader discards the remainder of the line.
	ErrLineTooLong = errors.New("buddy: line exceeds limit")
)

// Counts is the task census shown on the device. Every bucket is computed by
// the GUI so the device never re-derives status from its own vocabulary.
type Counts struct {
	Total      int `json:"total"`
	InProgress int `json:"in_progress"`
	Pending    int `json:"pending"`
	Paused     int `json:"paused"`
	Done       int `json:"done"`
	Failed     int `json:"failed"`
}

// Sum returns the total implied by the buckets.
func (c Counts) Sum() int {
	return c.InProgress + c.Pending + c.Paused + c.Done + c.Failed
}

// Validate enforces the protocol invariant total == sum of buckets.
func (c Counts) Validate() error {
	for name, v := range map[string]int{
		"total":       c.Total,
		"in_progress": c.InProgress,
		"pending":     c.Pending,
		"paused":      c.Paused,
		"done":        c.Done,
		"failed":      c.Failed,
	} {
		if v < 0 {
			return fmt.Errorf("buddy: counts.%s must be >= 0 (got %d)", name, v)
		}
	}
	if got := c.Sum(); got != c.Total {
		return fmt.Errorf("buddy: counts invariant broken: total=%d sum=%d", c.Total, got)
	}
	return nil
}

// TaskItem is one in-progress task row.
type TaskItem struct {
	ID       string  `json:"id,omitempty"`
	Title    string  `json:"title"`
	Progress float64 `json:"progress,omitempty"`
	// Phase is the catalog display name. Empty when the phase is unknown.
	Phase string `json:"phase,omitempty"`
	// Elapsed is a host-formatted age such as "12 分钟". Empty when unknown.
	Elapsed string `json:"elapsed,omitempty"`
}

// Attention is the single row the person needs to look at. Kind is pending,
// failed, or paused, in that priority. The device shows its title; a double
// tap still confirms only a pending row.
type Attention struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
}

// Weather mirrors guiapp.deviceAmbientWeather exactly.
type Weather struct {
	Summary      string `json:"summary"`
	TemperatureC int    `json:"temperatureC"`
	Location     string `json:"location"`
}

// Display describes the glass in the device hello frame. Width and height are
// the panel, not the 360 compose buffer. Panel is a stable id such as
// "st77916-360"; Font is the packed glyph-table revision.
type Display struct {
	Width  int    `json:"w"`
	Height int    `json:"h"`
	Round  bool   `json:"round,omitempty"`
	Panel  string `json:"panel,omitempty"`
	Font   string `json:"font,omitempty"`
}

// Input is a glass gesture. Gesture is "tap", "hold", or "confirm".
// "confirm" is a double tap and does not advance the carousel. Swipes stay
// on the device. Index is the in-progress task now on screen, or -1 when
// the page has no carousel entry. The host decides what to focus.
type Input struct {
	Gesture string `json:"gesture"`
	Page    string `json:"page,omitempty"`
	Index   *int   `json:"index,omitempty"`
}

// Pet asset transfer limits. The host sends 128x128 RGB565+A8 frames as
// base64 chunks; the device reassembles them in PSRAM.
const (
	AssetMaxFrames  = 8
	AssetWidth      = 128
	AssetHeight     = 128
	AssetFrameBytes = AssetWidth * AssetHeight * 3
)

// AssetChunk is one slice of one pet frame. CRC32 (IEEE) covers the whole
// frame and is repeated on every chunk so the device can verify on completion.
type AssetChunk struct {
	Frame   int    `json:"frame"`
	Frames  int    `json:"frames"`
	Width   int    `json:"w"`
	Height  int    `json:"h"`
	Offset  int    `json:"offset"`
	Total   int    `json:"total"`
	CRC32   uint32 `json:"crc32"`
	FrameMS int    `json:"frame_ms,omitempty"`
	Data    string `json:"data"`
}

// Pet carries an optional emotion hint.
type Pet struct {
	State string `json:"state"`
}

// Message is the union of every protocol frame. Only the fields relevant to
// Type are populated; unknown fields from future peers are ignored by encoding/json.
type Message struct {
	Type      MessageType  `json:"type"`
	Proto     int          `json:"proto,omitempty"`
	Ts        int64        `json:"ts,omitempty"`
	TsMS      int64        `json:"ts_ms,omitempty"`
	Seq       uint64       `json:"seq,omitempty"`
	Stale     bool         `json:"stale,omitempty"`
	Counts    *Counts      `json:"counts,omitempty"`
	Current   []TaskItem   `json:"current,omitempty"`
	Attention *Attention   `json:"attention,omitempty"`
	Weather   *Weather     `json:"weather,omitempty"`
	Pet       *Pet         `json:"pet,omitempty"`
	Clock     *Clock       `json:"clock,omitempty"`
	Celebrate *Celebrate   `json:"celebrate,omitempty"`
	Sound     *SoundConfig `json:"sound,omitempty"`
	Notice    *Notice      `json:"notice,omitempty"`
	Silence   *Silence     `json:"silence,omitempty"`
	Input     *Input       `json:"input,omitempty"`
	Asset     *AssetChunk  `json:"asset,omitempty"`
	AssetAck  *AssetAck    `json:"asset_ack,omitempty"`

	// hello
	FullResend bool     `json:"full_resend,omitempty"`
	Host       string   `json:"host,omitempty"`
	Ver        string   `json:"ver,omitempty"`
	FW         string   `json:"fw,omitempty"`
	Board      string   `json:"board,omitempty"`
	Display    *Display `json:"disp,omitempty"`

	// state_ack
	Applied       bool   `json:"applied,omitempty"`
	Page          string `json:"page,omitempty"`
	MissingGlyphs int    `json:"missing_glyphs,omitempty"`

	// log
	Level string `json:"level,omitempty"`
	Msg   string `json:"msg,omitempty"`

	// device heartbeat
	UptimeS uint32 `json:"uptime_s,omitempty"`
	HeapMin uint32 `json:"heap_min,omitempty"`

	// device hello: touch controller present (best-effort probe)
	Touch bool `json:"touch,omitempty"`
	// device hello: square module front key is being read
	Key bool `json:"key,omitempty"`
	// device hello: ES8311/I2S path initialized
	SoundAvailable bool `json:"sound_available,omitempty"`
	// device hello: "bpt1" selects raw pet frames; empty keeps base64 JSON.
	AssetMode string `json:"asset_mode,omitempty"`
}

// Clock carries a pre-formatted local date so the device needs no timezone or
// calendar logic. The host refreshes it on every tick.
type Clock struct {
	Date    string `json:"date"`
	Weekday string `json:"weekday"`
}

// Celebrate asks the device to play the task-completed celebration page.
type Celebrate struct {
	Title   string `json:"title"`
	Seconds int    `json:"seconds,omitempty"`
}

// NoticeKind classifies a proactive notice. The device colours the label by
// kind and nothing else depends on it.
type NoticeKind string

const (
	NoticeInfo   NoticeKind = "info"
	NoticeWarn   NoticeKind = "warn"
	NoticeAction NoticeKind = "action"
)

// Notice is a proactive message the host pushes onto the glass: the heartbeat
// engine's alerts, a finished background job, a reminder. It is deliberately
// not part of Snapshot — a notice must survive a state frame, and it expires on
// its own after TTL instead of waiting for a clear.
//
// The chime is deduped on title+body, exactly like the attention row: a host
// retry of the same alert must not ring twice. ID is informational and the
// device ignores it. TTL is clamped to MaxNoticeTTL.
type Notice struct {
	ID     string     `json:"id,omitempty"`
	Kind   NoticeKind `json:"kind,omitempty"`
	Title  string     `json:"title"`
	Body   string     `json:"body,omitempty"`
	TTLSec int        `json:"ttl_s,omitempty"`
}

// Silence is do-not-disturb. ForMS is how long the silence still has to run,
// not an absolute deadline: the device has no RTC, so the host converts its own
// deadline into a remaining duration and the glass counts down locally. A
// disconnect therefore ends the silence naturally. DimOnly keeps the glass
// readable while every sound stays muted.
type Silence struct {
	ForMS   int64 `json:"for_ms,omitempty"`
	DimOnly bool  `json:"dim_only,omitempty"`
}

// Sanitize applies the notice wire limits in place: an unknown kind becomes
// info, both strings are truncated on rune boundaries, and the TTL is clamped
// into 1..MaxNoticeTTL so a notice always expires.
func (n *Notice) Sanitize() {
	if n == nil {
		return
	}
	switch n.Kind {
	case NoticeInfo, NoticeWarn, NoticeAction:
	default:
		n.Kind = NoticeInfo
	}
	n.Title = TruncateTitle(n.Title, MaxTitleBytes)
	n.Body = TruncateTitle(n.Body, MaxNoticeBodyBytes)
	if n.TTLSec <= 0 {
		n.TTLSec = 30
	}
	if n.TTLSec > MaxNoticeTTL {
		n.TTLSec = MaxNoticeTTL
	}
}

// SoundEventConfig is one event's switch and clip choice.
type SoundEventConfig struct {
	Enabled bool `json:"enabled"`
	Effect  int  `json:"effect"`
}

// SoundConfig selects the notification sounds. Master=false silences every
// event regardless of the per-event switches. Attention is nil when an older
// peer did not send the field; the host keeps its previous choice then.
type SoundConfig struct {
	Master    bool              `json:"master"`
	Running   SoundEventConfig  `json:"running"`
	Complete  SoundEventConfig  `json:"complete"`
	Standby   SoundEventConfig  `json:"standby"`
	Attention *SoundEventConfig `json:"attention,omitempty"`
}

// DefaultSoundConfig matches the firmware defaults: master on, every event on,
// first effect selected.
func DefaultSoundConfig() SoundConfig {
	on := SoundEventConfig{Enabled: true, Effect: 0}
	att := on
	return SoundConfig{Master: true, Running: on, Complete: on, Standby: on, Attention: &att}
}

// EnsureAttention fills a missing attention event with the firmware default
// (on, first clip). An explicit disabled event is left alone.
func (c *SoundConfig) EnsureAttention() {
	if c == nil || c.Attention != nil {
		return
	}
	on := SoundEventConfig{Enabled: true, Effect: 0}
	c.Attention = &on
}

// Sanitize clamps every effect index into the embedded clip range.
func (c *SoundConfig) Sanitize() {
	events := []*SoundEventConfig{&c.Running, &c.Complete, &c.Standby}
	if c.Attention != nil {
		events = append(events, c.Attention)
	}
	for _, event := range events {
		if event.Effect < 0 || event.Effect >= SoundEffectCount {
			event.Effect = 0
		}
	}
}

// Validate reports an effect index outside the embedded clip range.
func (c SoundConfig) Validate() error {
	events := map[string]SoundEventConfig{
		"running": c.Running, "complete": c.Complete, "standby": c.Standby,
	}
	if c.Attention != nil {
		events["attention"] = *c.Attention
	}
	for name, event := range events {
		if event.Effect < 0 || event.Effect >= SoundEffectCount {
			return fmt.Errorf("buddy: sound.%s.effect %d outside 0..%d", name, event.Effect, SoundEffectCount-1)
		}
	}
	return nil
}

// Snapshot is the payload the GUI pushes into the in-process buddy service.
// It is separate from Message: it is an internal hand-off, not a wire frame.
type Snapshot struct {
	Counts    Counts     `json:"counts"`
	Current   []TaskItem `json:"current"`
	Attention *Attention `json:"attention,omitempty"`
	UpdatedAt int64      `json:"updated_at"`
}

// Sanitize applies wire limits in place: titles are truncated on rune
// boundaries, the current list is capped, and progress is clamped.
func (m *Message) Sanitize() {
	if m.Counts != nil && m.Counts.Total < 0 {
		m.Counts.Total = 0
	}
	if len(m.Current) > MaxCurrent {
		m.Current = m.Current[:MaxCurrent]
	}
	for i := range m.Current {
		m.Current[i].Title = TruncateTitle(m.Current[i].Title, MaxTitleBytes)
		m.Current[i].Phase = TruncateTitle(m.Current[i].Phase, MaxPhaseBytes)
		m.Current[i].Elapsed = TruncateTitle(m.Current[i].Elapsed, MaxElapsedBytes)
		if m.Current[i].Progress < -1 {
			m.Current[i].Progress = -1
		}
		if m.Current[i].Progress > 1 {
			m.Current[i].Progress = 1
		}
	}
	if m.Attention != nil {
		switch m.Attention.Kind {
		case "pending", "failed", "paused":
			m.Attention.Title = TruncateTitle(m.Attention.Title, MaxTitleBytes)
			if strings.TrimSpace(m.Attention.Title) == "" {
				m.Attention = nil
			}
		default:
			m.Attention = nil
		}
	}
	if m.Weather != nil {
		m.Weather.Summary = TruncateTitle(m.Weather.Summary, 32)
		m.Weather.Location = TruncateTitle(m.Weather.Location, 32)
	}
	if m.Celebrate != nil {
		m.Celebrate.Title = TruncateTitle(m.Celebrate.Title, MaxTitleBytes)
	}
	if m.Sound != nil {
		m.Sound.Sanitize()
	}
	if m.Notice != nil {
		m.Notice.Sanitize()
	}
}

// TruncateTitle caps s at maxBytes without splitting a UTF-8 rune.
func TruncateTitle(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Encode serialises one frame including the trailing newline and enforces the
// line limit.
func Encode(m *Message) ([]byte, error) {
	if m == nil {
		return nil, errors.New("buddy: nil message")
	}
	if m.Type == "" {
		return nil, errors.New("buddy: message type is required")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(b)+1 > MaxLineBytes {
		return nil, fmt.Errorf("buddy: encoded frame %d bytes exceeds %d", len(b)+1, MaxLineBytes)
	}
	return append(b, '\n'), nil
}

// DecodeLine parses one frame without its terminator.
func DecodeLine(line []byte) (*Message, error) {
	line = trimEOL(line)
	if len(line) > MaxLineBytes {
		return nil, ErrLineTooLong
	}
	if len(line) == 0 || line[0] != '{' {
		return nil, ErrNotJSON
	}
	var m Message
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, fmt.Errorf("buddy: decode frame: %w", err)
	}
	if m.Type == "" {
		return nil, errors.New("buddy: frame has no type")
	}
	return &m, nil
}

// LineReader reads newline-delimited frames with a hard size limit. Oversized
// lines are discarded after their newline so one bad producer cannot wedge the
// stream.
type LineReader struct {
	br       *bufio.Reader
	Max      int
	Overflow int
	NonJSON  int
}

// NewLineReader wraps r. max <= 0 falls back to MaxLineBytes.
func NewLineReader(r io.Reader, max int) *LineReader {
	if max <= 0 {
		max = MaxLineBytes
	}
	return &LineReader{br: bufio.NewReaderSize(r, max+2), Max: max}
}

// Next returns the next line without its terminator. It returns io.EOF when
// the stream ends cleanly.
func (lr *LineReader) Next() ([]byte, error) {
	for {
		line, err := lr.br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(line) > lr.Max {
				if err := lr.discardLine(); err != nil && !errors.Is(err, io.EOF) {
					return nil, err
				}
				lr.Overflow++
				return nil, ErrLineTooLong
			}
			// The buffer is sized max+2, so a non-newline overflow means the
			// line is longer than the limit: drop the remainder.
			if err := lr.discardLine(); err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			lr.Overflow++
			return nil, ErrLineTooLong
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		line = trimEOL(line)
		if len(line) > lr.Max {
			lr.Overflow++
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			continue
		}
		if len(line) == 0 {
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			continue
		}
		if line[0] != '{' {
			lr.NonJSON++
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			continue
		}
		return line, nil
	}
}

func (lr *LineReader) discardLine() error {
	for {
		_, err := lr.br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return err
	}
}

func trimEOL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// SeqGate drops duplicate or out-of-order state frames. A device restarts with
// seq 0, so callers must gate reset to 0 explicitly.
type SeqGate struct {
	last uint64
	seen bool
}

// Accept reports whether seq should be applied.
func (g *SeqGate) Accept(seq uint64) bool {
	if !g.seen {
		g.seen = true
		g.last = seq
		return true
	}
	if seq <= g.last {
		return false
	}
	g.last = seq
	return true
}

// Reset clears the gate so the next frame is accepted regardless of seq.
func (g *SeqGate) Reset() {
	g.seen = false
	g.last = 0
}

// Validate checks the fields required by the message type.
func (m *Message) Validate() error {
	switch m.Type {
	case TypeState:
		if m.Counts == nil {
			return errors.New("buddy: state requires counts")
		}
		if err := m.Counts.Validate(); err != nil {
			return err
		}
		if len(m.Current) > MaxCurrent {
			return fmt.Errorf("buddy: state has %d current tasks, max %d", len(m.Current), MaxCurrent)
		}
		for i, t := range m.Current {
			if strings.TrimSpace(t.Title) == "" {
				return fmt.Errorf("buddy: state.current[%d] has empty title", i)
			}
			if len(t.Title) > MaxTitleBytes {
				return fmt.Errorf("buddy: state.current[%d] title %d bytes exceeds %d", i, len(t.Title), MaxTitleBytes)
			}
			if len(t.Phase) > MaxPhaseBytes {
				return fmt.Errorf("buddy: state.current[%d] phase %d bytes exceeds %d", i, len(t.Phase), MaxPhaseBytes)
			}
			if len(t.Elapsed) > MaxElapsedBytes {
				return fmt.Errorf("buddy: state.current[%d] elapsed %d bytes exceeds %d", i, len(t.Elapsed), MaxElapsedBytes)
			}
		}
		if m.Attention != nil {
			switch m.Attention.Kind {
			case "pending", "failed", "paused":
			default:
				return fmt.Errorf("buddy: attention kind %q", m.Attention.Kind)
			}
			if strings.TrimSpace(m.Attention.Title) == "" {
				return errors.New("buddy: attention requires title")
			}
			if len(m.Attention.Title) > MaxTitleBytes {
				return fmt.Errorf("buddy: attention title %d bytes exceeds %d", len(m.Attention.Title), MaxTitleBytes)
			}
		}
	case TypeAmbient:
		if m.Weather == nil {
			return errors.New("buddy: ambient requires weather")
		}
		if strings.TrimSpace(m.Weather.Summary) == "" {
			return errors.New("buddy: ambient.weather.summary is required")
		}
	case TypeClock:
		if m.Clock == nil || strings.TrimSpace(m.Clock.Date) == "" {
			return errors.New("buddy: clock requires date")
		}
	case TypeCelebrate:
		if m.Celebrate == nil || strings.TrimSpace(m.Celebrate.Title) == "" {
			return errors.New("buddy: celebrate requires title")
		}
		if len(m.Celebrate.Title) > MaxTitleBytes {
			return fmt.Errorf("buddy: celebrate title %d bytes exceeds %d", len(m.Celebrate.Title), MaxTitleBytes)
		}
	case TypeSound:
		if m.Sound == nil {
			return errors.New("buddy: sound requires config")
		}
		if err := m.Sound.Validate(); err != nil {
			return err
		}
	case TypeNotice:
		if m.Notice == nil {
			return errors.New("buddy: notice requires payload")
		}
		switch m.Notice.Kind {
		case "", NoticeInfo, NoticeWarn, NoticeAction:
		default:
			return fmt.Errorf("buddy: notice kind %q", m.Notice.Kind)
		}
		if strings.TrimSpace(m.Notice.Title) == "" {
			return errors.New("buddy: notice requires title")
		}
		if len(m.Notice.Title) > MaxTitleBytes {
			return fmt.Errorf("buddy: notice title %d bytes exceeds %d", len(m.Notice.Title), MaxTitleBytes)
		}
		if len(m.Notice.Body) > MaxNoticeBodyBytes {
			return fmt.Errorf("buddy: notice body %d bytes exceeds %d", len(m.Notice.Body), MaxNoticeBodyBytes)
		}
		if m.Notice.TTLSec < 0 || m.Notice.TTLSec > MaxNoticeTTL {
			return fmt.Errorf("buddy: notice ttl_s %d outside 0..%d", m.Notice.TTLSec, MaxNoticeTTL)
		}
	case TypeSilence:
		if m.Silence == nil {
			return errors.New("buddy: silence requires payload")
		}
		if m.Silence.ForMS < 0 {
			return fmt.Errorf("buddy: silence for_ms %d", m.Silence.ForMS)
		}
	case TypeInput:
		if m.Input == nil {
			return errors.New("buddy: input requires input")
		}
		switch m.Input.Gesture {
		case "tap", "hold", "confirm":
		default:
			return fmt.Errorf("buddy: input gesture %q", m.Input.Gesture)
		}
		if m.Input.Index != nil && (*m.Input.Index < -1 || *m.Input.Index >= MaxCurrent) {
			return fmt.Errorf("buddy: input index %d", *m.Input.Index)
		}
	case TypeAssetChunk:
		if m.Asset == nil {
			return errors.New("buddy: asset_chunk requires asset")
		}
		a := m.Asset
		if a.Frames < 1 || a.Frames > AssetMaxFrames {
			return fmt.Errorf("buddy: asset frames %d outside 1..%d", a.Frames, AssetMaxFrames)
		}
		if a.Frame < 0 || a.Frame >= a.Frames {
			return fmt.Errorf("buddy: asset frame %d outside 0..%d", a.Frame, a.Frames-1)
		}
		if a.Width != AssetWidth || a.Height != AssetHeight {
			return fmt.Errorf("buddy: asset size %dx%d, want %dx%d", a.Width, a.Height, AssetWidth, AssetHeight)
		}
		if a.Total != AssetFrameBytes {
			return fmt.Errorf("buddy: asset frame bytes %d, want %d", a.Total, AssetFrameBytes)
		}
		if a.Offset < 0 || a.Offset >= a.Total {
			return fmt.Errorf("buddy: asset offset %d outside 0..%d", a.Offset, a.Total-1)
		}
		if a.Data == "" {
			return errors.New("buddy: asset chunk has no data")
		}
	case TypeAssetAck:
		if m.AssetAck == nil {
			return errors.New("buddy: asset_ack requires asset_ack")
		}
		a := m.AssetAck
		if a.Frame < 0 || a.Frame >= AssetMaxFrames {
			return fmt.Errorf("buddy: asset_ack frame %d outside 0..%d", a.Frame, AssetMaxFrames-1)
		}
		if a.Bytes < 0 || a.Bytes > AssetFrameBytes {
			return fmt.Errorf("buddy: asset_ack bytes %d outside 0..%d", a.Bytes, AssetFrameBytes)
		}
	case TypeHello:
		if m.Proto == 0 {
			return errors.New("buddy: hello requires proto")
		}
	case TypeHeartbeat, TypePet, TypeStateAck, TypeLog:
		// No mandatory payload fields.
	default:
		return fmt.Errorf("buddy: unknown message type %q", m.Type)
	}
	return nil
}
