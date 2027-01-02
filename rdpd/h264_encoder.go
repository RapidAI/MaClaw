package rdpd

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// H264FrameHeader mirrors guiapp/frontend/src/components/bots/desktopH264.ts H264VideoHeader.
type H264FrameHeader struct {
	Key   bool   `json:"key"`
	Codec string `json:"codec"`
	TS    int64  `json:"ts"`
	Seq   uint64 `json:"seq"`
}

// EncodeH264Envelope packs an Annex B H.264 access unit into the exact binary
// envelope expected by h264VideoMessage() in desktopH264.ts:
//
//	[4B BE headerLen][4B BE payloadLen][JSON H264FrameHeader][Annex B payload]
func EncodeH264Envelope(h H264FrameHeader, annexB []byte) ([]byte, error) {
	hdr, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 8+len(hdr)+len(annexB))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(hdr)))
	binary.BigEndian.PutUint32(out[4:8], uint32(len(annexB)))
	copy(out[8:8+len(hdr)], hdr)
	copy(out[8+len(hdr):], annexB)
	return out, nil
}

// H264NALUnit is a single Annex B NAL unit including its start code.
type H264NALUnit struct {
	Type uint8
	Data []byte // includes 3- or 4-byte Annex B start code
}

// SplitAnnexBNALs splits an Annex B byte stream into individual NAL units.
func SplitAnnexBNALs(buf []byte) []H264NALUnit {
	var starts []int
	for i := 0; i < len(buf)-3; i++ {
		if buf[i] == 0 && buf[i+1] == 0 {
			if buf[i+2] == 1 {
				starts = append(starts, i)
				i += 2
			} else if i+3 < len(buf) && buf[i+2] == 0 && buf[i+3] == 1 {
				starts = append(starts, i)
				i += 3
			}
		}
	}
	if len(starts) == 0 {
		return nil
	}
	out := make([]H264NALUnit, 0, len(starts))
	for i, s := range starts {
		end := len(buf)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		scLen := 3
		if s+3 < len(buf) && buf[s+2] == 0 && buf[s+3] == 1 {
			scLen = 4
		}
		if s+scLen >= end {
			continue
		}
		nalType := buf[s+scLen] & 0x1F
		cp := make([]byte, end-s)
		copy(cp, buf[s:end])
		out = append(out, H264NALUnit{Type: nalType, Data: cp})
	}
	return out
}

// H264AccessUnit represents a complete decodable frame (keyframe or P-frame).
type H264AccessUnit struct {
	Key   bool
	Codec string
	Data  []byte
}

// H264StreamAssembler buffers raw Annex B bytes from an encoder stdout pipe,
// caches the latest SPS/PPS, and emits complete keyframe/delta access units.
type H264StreamAssembler struct {
	buf   []byte
	sps   []byte
	pps   []byte
	codec string
}

// NewH264StreamAssembler creates a new assembler with baseline codec fallback.
func NewH264StreamAssembler() *H264StreamAssembler {
	return &H264StreamAssembler{codec: "avc1.42E029"}
}

// Push appends encoder output bytes and returns any completed access units.
func (a *H264StreamAssembler) Push(chunk []byte) []H264AccessUnit {
	if len(chunk) == 0 {
		return nil
	}
	a.buf = append(a.buf, chunk...)
	// Keep only up to the last start code boundary so partial NALs stay buffered.
	lastStart := findLastStartCode(a.buf)
	if lastStart <= 0 {
		return nil
	}
	complete := a.buf[:lastStart]
	rem := make([]byte, len(a.buf)-lastStart)
	copy(rem, a.buf[lastStart:])
	a.buf = rem

	nals := SplitAnnexBNALs(complete)
	var out []H264AccessUnit
	var frameBuf bytes.Buffer
	isKey := false

	flush := func() {
		if frameBuf.Len() == 0 {
			return
		}
		var payload []byte
		if isKey && len(a.sps) > 0 && len(a.pps) > 0 {
			payload = make([]byte, 0, len(a.sps)+len(a.pps)+frameBuf.Len())
			payload = append(payload, a.sps...)
			payload = append(payload, a.pps...)
			payload = append(payload, frameBuf.Bytes()...)
		} else {
			payload = append([]byte(nil), frameBuf.Bytes()...)
		}
		out = append(out, H264AccessUnit{
			Key:   isKey,
			Codec: a.codec,
			Data:  payload,
		})
		frameBuf.Reset()
		isKey = false
	}

	for _, nal := range nals {
		switch nal.Type {
		case 7: // SPS
			a.sps = append([]byte(nil), nal.Data...)
			if c := codecFromSPS(nal.Data); c != "" {
				a.codec = c
			}
		case 8: // PPS
			a.pps = append([]byte(nil), nal.Data...)
		case 5: // IDR slice (keyframe)
			isKey = true
			frameBuf.Write(nal.Data)
			flush()
		case 1: // Non-IDR slice (P-frame)
			frameBuf.Write(nal.Data)
			flush()
		default:
			// AUD/SEI/etc. attach to next slice
			frameBuf.Write(nal.Data)
		}
	}
	return out
}

func findLastStartCode(buf []byte) int {
	for i := len(buf) - 4; i >= 0; i-- {
		if buf[i] == 0 && buf[i+1] == 0 {
			if i+3 < len(buf) && buf[i+2] == 0 && buf[i+3] == 1 {
				return i
			}
			if buf[i+2] == 1 {
				// If preceded by another 0x00, this is the tail of a 4-byte start code.
				if i > 0 && buf[i-1] == 0 {
					return i - 1
				}
				return i
			}
		}
	}
	return -1
}

func codecFromSPS(spsWithSC []byte) string {
	scLen := 3
	if len(spsWithSC) > 3 && spsWithSC[2] == 0 && spsWithSC[3] == 1 {
		scLen = 4
	}
	nal := spsWithSC[scLen:]
	if len(nal) < 4 {
		return ""
	}
	return fmt.Sprintf("avc1.%02X%02X%02X", nal[1], nal[2], nal[3])
}

// H264EncoderConfig configures the H.264 Annex B encoder (Media Foundation or ffmpeg).
type H264EncoderConfig struct {
	Width      int
	Height     int
	FPS        int
	Bitrate    string // e.g. "4M"
	Codec      string // optional override: h264_nvenc | h264_qsv | h264_amf | libx264
	GOPSeconds int    // keyframe interval in seconds (default 10s on reliable TCP/WS)
}

// ErrH264EncoderUnavailable is returned when ffmpeg is not present on PATH.
var ErrH264EncoderUnavailable = errors.New("h264 encoder unavailable: ffmpeg not found")

// ProbeH264Encoder selects the best available H.264 encoder.
// On Windows, native Media Foundation (h264_mf) is preferred so no external
// ffmpeg binary is required; ffmpeg is used as fallback (or primary on Linux).
func ProbeH264Encoder() (ffmpegPath, codec string, err error) {
	if mfCodec, mfErr := probeMFH264Encoder(); mfErr == nil {
		return "media_foundation", mfCodec, nil
	}
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", "", ErrH264EncoderUnavailable
	}
	out, err := exec.Command(path, "-hide_banner", "-encoders").Output()
	if err != nil {
		return path, "libx264", nil
	}
	text := string(out)
	for _, candidate := range []string{"h264_nvenc", "h264_qsv", "h264_amf", "libx264"} {
		if strings.Contains(text, candidate) {
			return path, candidate, nil
		}
	}
	return path, "libx264", nil
}

// H264Encoder feeds raw RGBA frames into either Windows Media Foundation MFT
// or ffmpeg and streams Annex B H.264 access units.
type H264Encoder struct {
	cfg       H264EncoderConfig
	mf        *mfH264Backend
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	assembler *H264StreamAssembler
	outCh     chan H264AccessUnit
	mu        sync.Mutex
	closed    bool
	seq       uint64
}

// StartH264Encoder starts an H.264 encoder configured for ultra-low-latency Annex B output.
func StartH264Encoder(cfg H264EncoderConfig) (*H264Encoder, error) {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("invalid encoder dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	// H.264 yuv420p/NV12 requires even width and height.
	cfg.Width -= cfg.Width % 2
	cfg.Height -= cfg.Height % 2
	if cfg.FPS <= 0 {
		cfg.FPS = 30
	}
	if cfg.GOPSeconds <= 0 {
		cfg.GOPSeconds = 10
	}
	if strings.TrimSpace(cfg.Bitrate) == "" {
		cfg.Bitrate = "4M"
	}
	ffmpegPath, detected, err := ProbeH264Encoder()
	if err != nil {
		return nil, err
	}
	codec := strings.TrimSpace(cfg.Codec)
	if codec == "" {
		codec = detected
	}
	if codec == "h264_mf" || codec == "hevc_mf" || codec == "av1_mf" {
		mf, mfErr := startMFH264Encoder(cfg)
		if mfErr != nil {
			return nil, mfErr
		}
		return &H264Encoder{
			cfg:   cfg,
			mf:    mf,
			outCh: nil,
		}, nil
	}

	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", cfg.Width, cfg.Height),
		"-r", strconv.Itoa(cfg.FPS),
		"-i", "pipe:0",
		"-an",
		"-c:v", codec,
		"-pix_fmt", "yuv420p",
		"-b:v", cfg.Bitrate,
		"-g", strconv.Itoa(cfg.FPS*cfg.GOPSeconds),
		"-bf", "0",
	}
	switch codec {
	case "libx264":
		args = append(args, "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "baseline")
	case "h264_nvenc":
		args = append(args, "-preset", "p1", "-tune", "ull", "-zerolatency", "1")
	case "h264_qsv":
		args = append(args, "-preset", "veryfast", "-low_power", "1")
	}
	args = append(args, "-f", "h264", "pipe:1")

	cmd := exec.Command(ffmpegPath, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}

	e := &H264Encoder{
		cfg:       cfg,
		cmd:       cmd,
		stdin:     stdin,
		stdout:    stdout,
		assembler: NewH264StreamAssembler(),
		outCh:     make(chan H264AccessUnit, 16),
	}
	go e.readLoop()
	return e, nil
}

func (e *H264Encoder) readLoop() {
	defer close(e.outCh)
	tmp := make([]byte, 64*1024)
	for {
		n, err := e.stdout.Read(tmp)
		if n > 0 {
			units := e.assembler.Push(tmp[:n])
			for _, u := range units {
				select {
				case e.outCh <- u:
				default:
					// Drop oldest delta frame if consumer lags; keep keyframes.
					if u.Key {
						select {
						case <-e.outCh:
						default:
						}
						select {
						case e.outCh <- u:
						default:
						}
					}
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// Output returns the channel of encoded Annex B H.264 access units.
func (e *H264Encoder) Output() <-chan H264AccessUnit {
	if e.mf != nil {
		return e.mf.output()
	}
	return e.outCh
}

// IsHardware reports whether the active H.264 encoder is GPU hardware accelerated.
func (e *H264Encoder) IsHardware() bool {
	if e.mf != nil {
		return e.mf.isHardware()
	}
	return e.cfg.Codec != "" && e.cfg.Codec != "libx264"
}

// EncoderName returns the human-readable active encoder backend name.
func (e *H264Encoder) EncoderName() string {
	if e.mf != nil {
		return e.mf.name()
	}
	return e.cfg.Codec
}

// RequestKeyFrame asks the encoder to emit an IDR keyframe on the next frame.
func (e *H264Encoder) RequestKeyFrame() {
	if e.mf != nil {
		e.mf.requestKeyFrame()
	}
}

// SetBitrate requests an online ABR bitrate update (bits per second) without
// restarting the encoder or flashing a black frame.
func (e *H264Encoder) SetBitrate(bps uint32) {
	if e.mf != nil {
		e.mf.setBitrate(bps)
	}
}

// NextHeader builds the next monotonically numbered envelope header.
func (e *H264Encoder) NextHeader(u H264AccessUnit) H264FrameHeader {
	e.mu.Lock()
	e.seq++
	seq := e.seq
	e.mu.Unlock()
	codec := u.Codec
	if codec == "" {
		codec = "avc1.42E029"
	}
	return H264FrameHeader{
		Key:   u.Key,
		Codec: codec,
		TS:    time.Now().UnixMilli(),
		Seq:   seq,
	}
}

// WriteRGBA pushes one raw RGBA frame (must match cfg.Width x cfg.Height) into the encoder.
func (e *H264Encoder) WriteRGBA(pix []byte) error {
	expected := e.cfg.Width * e.cfg.Height * 4
	if len(pix) < expected {
		return fmt.Errorf("short RGBA frame: got %d, want %d", len(pix), expected)
	}
	if e.mf != nil {
		return e.mf.writeRGBA(pix[:expected])
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return io.ErrClosedPipe
	}
	_, err := e.stdin.Write(pix[:expected])
	return err
}

// Close terminates the encoder backend and releases resources.
func (e *H264Encoder) Close() error {
	if e.mf != nil {
		return e.mf.close()
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	e.mu.Unlock()
	_ = e.stdin.Close()
	_ = e.stdout.Close()
	if e.cmd.Process != nil {
		_ = e.cmd.Process.Kill()
	}
	_ = e.cmd.Wait()
	return nil
}
