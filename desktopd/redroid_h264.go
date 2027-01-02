package desktopd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The H.264 stream of a phone or tablet bot.
//
// A redroid container has no browser page and no X display, so the frame
// route answers a polled screencap: one PNG per poll, base64 in the body.
// That path costs a full device capture per picture and reaches about half
// a frame per second on a busy phone.
//
// This is the same picture as a video. The device cannot encode H.264
// itself (the redroid image ships no AVC encoder, so `screenrecord` fails
// with "unable to create video/avc codec instance"), so the host does it:
// adb reads the device's raw framebuffer, the host's ffmpeg encodes it, and
// desktopd serves the access units over the same maclaw-h264/1 wire the
// Linux desktop player already speaks.
//
// The wire is the one in docs/desktop-h264-takeover.md: a JSON hello, then
// binary frames of "u32 header length, u32 payload length, JSON header,
// Annex B access unit".

const (
	// redroidH264Kind is the tunnel kind of the redroid stream. It sits
	// beside "vnc" so the Hub handoff proxy carries it with the path
	// shape it already uses for the Linux desktop.
	redroidH264Kind = "h264"

	// redroidH264RawHeader is the header adb's raw screencap writes in
	// front of the pixels. It is per frame: a continuous pipe would hand
	// the encoder a stray header between every picture.
	redroidH264RawHeader = 16

	// redroidH264FPS is the target frame rate for the encoder. With
	// wallclock timestamps + vfr, ffmpeg encodes every captured frame
	// immediately without pacing stalls or invented frames.
	redroidH264FPS = 15

	// redroidH264Width is the widest encoded picture. The phone is 1080
	// wide; the stream is scaled down before the encoder sees it, so a
	// slow link carries a fraction of the bytes.
	redroidH264Width = 540

	// redroidH264Bitrate is the target bitrate of one stream, in bits per
	// second.
	redroidH264Bitrate = 1200000

	// redroidH264GOP is the maximum number of frames between two key frames.
	redroidH264GOP = 30

	// redroidH264KeySeconds is the time between two key frames. The
	// frame count above is only a cap: a device that captures slowly
	// would write its next key frame many seconds later, and a viewer
	// that needs one would wait that long. The reference implementation
	// uses the same two seconds (H264_GOP_SECONDS).
	redroidH264KeySeconds = 2

	// redroidH264MaxQueue is how many access units a slow viewer may
	// have waiting. Past that the deltas are dropped and the viewer asks
	// for a key frame.
	redroidH264MaxQueue = 8

	// redroidH264MaxGOP is how many frames of the current GOP are kept, so
	// a viewer that joins late still gets a whole chain.
	redroidH264MaxGOP = 45

	// redroidH264Linger is how long the encoder stays up after the last
	// viewer left. A reconnect inside that window reuses it.
	redroidH264Linger = 5 * time.Second

	// redroidH264CaptureRetry is the rest between two failed captures.
	redroidH264CaptureRetry = 500 * time.Millisecond

	// redroidH264WriteTimeout bounds one write to a viewer.
	redroidH264WriteTimeout = 10 * time.Second

	// redroidH264MaxRestarts is how often the encoder is started again
	// after it died. Three quick deaths in a row give up: a device that
	// cannot be captured is not fixed by retrying.
	redroidH264MaxRestarts = 3

	// redroidH264RestartDelay is the pause between two encoder starts.
	redroidH264RestartDelay = 500 * time.Millisecond

	// redroidH264FormatRGBA is the pixel format android's screencap
	// writes for a raw picture.
	redroidH264FormatRGBA = 1
)

// redroidH264StartCode is the four byte Annex B start code every NAL of
// the stream is written with.
var redroidH264StartCode = []byte{0x00, 0x00, 0x00, 0x01}

// redroidH264Unit is one access unit: the parameter sets and the picture
// NALs of one frame, in stream order.
type redroidH264Unit struct {
	Data  []byte
	Key   bool
	Codec string
}

// redroidH264Splitter turns the encoder's Annex B bytes into whole access
// units.
//
// A NAL is one header byte plus its payload, and the stream separates them
// with a three or four byte start code. One picture is not always one NAL:
// x264 writes a picture as several slices when it encodes with slice
// threading, and every slice is a NAL of its own. A viewer needs a whole
// picture, so the slices of one picture are put back together here.
//
// The parameter sets and the SEI in front of a picture belong to that
// picture, not to the previous one, so they wait in pending until the
// picture they belong to starts.
type redroidH264Splitter struct {
	buf    []byte
	cur    []byte
	hasPic bool
	curKey bool
	curSPS bool
	sps    []byte
	pps    []byte
	// pending holds the parameter sets and the SEI that arrived in front
	// of a picture. They belong to the picture that follows.
	pending    []byte
	pendingSPS bool
}

// feed appends encoder bytes and returns the access units that are now
// complete. A frame split across two reads comes out once, whole.
func (s *redroidH264Splitter) feed(data []byte) []redroidH264Unit {
	s.buf = append(s.buf, data...)
	var units []redroidH264Unit
	for {
		nals, rest := scanH264NALs(s.buf)
		if len(nals) == 0 {
			break
		}
		s.buf = rest
		for _, nal := range nals {
			units = append(units, s.absorb(nal)...)
		}
	}
	return units
}

// absorb takes one NAL and returns the access units it completed.
func (s *redroidH264Splitter) absorb(nal []byte) []redroidH264Unit {
	if len(nal) == 0 {
		return nil
	}
	var units []redroidH264Unit
	kind := nal[0] & 0x1f
	switch kind {
	case 7: // SPS
		s.sps = append([]byte(nil), nal...)
	case 8: // PPS
		s.pps = append([]byte(nil), nal...)
	}
	if kind != 1 && kind != 5 {
		// A parameter set or an SEI belongs to the picture that follows,
		// so it waits for it.
		if kind == 7 {
			s.pendingSPS = true
		}
		s.pending = append(s.pending, redroidH264StartCode...)
		s.pending = append(s.pending, nal...)
		return nil
	}
	if !s.hasPic || redroidH264SliceStartsPicture(nal) {
		// The slice begins a picture, so the picture before it is
		// complete.
		if s.hasPic {
			units = append(units, s.flush())
		}
		s.cur = append([]byte(nil), s.pending...)
		s.pending = nil
		s.curSPS = s.pendingSPS
		s.pendingSPS = false
		s.curKey = kind == 5
		s.hasPic = true
	}
	s.cur = append(s.cur, redroidH264StartCode...)
	s.cur = append(s.cur, nal...)
	return units
}

// redroidH264SliceStartsPicture says whether a slice NAL is the first slice
// of its picture.
//
// The slice header starts with first_mb_in_slice, the macroblock the slice
// begins at, and it is the first ue(v) of the header. A ue(v) of zero is
// the single bit 1, and every other value starts with a zero bit. The
// first bit of the slice header therefore tells a picture apart from a
// slice that only continues one.
//
// The slice header starts right after the NAL header byte, and that byte
// is never an emulation prevention byte: those stand in for a zero inside
// a pair of zeros, so they cannot come first. Reading the bit needs no
// unescaping.
func redroidH264SliceStartsPicture(nal []byte) bool {
	if len(nal) < 2 {
		return true
	}
	return nal[1]&0x80 != 0
}

// flush ends the current access unit.
func (s *redroidH264Splitter) flush() redroidH264Unit {
	cur, key, hasSPS := s.cur, s.curKey, s.curSPS
	s.cur = nil
	s.curKey = false
	s.curSPS = false
	s.hasPic = false
	unit := redroidH264Unit{Data: cur, Key: key, Codec: s.codec()}
	if key && !hasSPS && len(s.sps) > 0 {
		// A key frame without its parameter sets cannot be decoded. The
		// encoder repeats them in front of every IDR, but a stream that
		// does not must still be playable.
		prefix := make([]byte, 0, len(s.sps)+len(s.pps)+2*len(redroidH264StartCode))
		prefix = append(prefix, redroidH264StartCode...)
		prefix = append(prefix, s.sps...)
		prefix = append(prefix, redroidH264StartCode...)
		prefix = append(prefix, s.pps...)
		unit.Data = append(prefix, cur...)
	}
	return unit
}

// close ends the last access unit of a stream that has ended.
//
// The bytes after the last start code are the last NAL, even though no
// terminator followed it: a stream that ends with a picture must not lose
// that picture.
func (s *redroidH264Splitter) close() []redroidH264Unit {
	var units []redroidH264Unit
	if at, size := findH264StartCode(s.buf); at >= 0 {
		if body := s.buf[at+size:]; len(body) > 0 {
			units = append(units, s.absorb(body)...)
		}
		s.buf = nil
	}
	if s.hasPic && len(s.cur) > 0 {
		units = append(units, s.flush())
	}
	return units
}

// codec is the avc1 string of the stream, taken from the parameter set:
// profile, constraint flags and level.
func (s *redroidH264Splitter) codec() string {
	if len(s.sps) < 4 {
		return ""
	}
	return fmt.Sprintf("avc1.%02X%02X%02X", s.sps[1], s.sps[2], s.sps[3])
}

// scanH264NALs returns the complete NAL units in buf and the bytes of a
// trailing NAL that is not complete yet. A start code that straddles two
// reads stays in the remainder.
func scanH264NALs(buf []byte) (nals [][]byte, rest []byte) {
	for {
		at, size := findH264StartCode(buf)
		if at < 0 {
			// No start code yet. Keep the last three bytes: a start code
			// may straddle this read and the next one.
			if len(buf) > 3 {
				return nals, buf[len(buf)-3:]
			}
			return nals, buf
		}
		buf = buf[at:]
		body := buf[size:]
		next, _ := findH264StartCode(body)
		if next < 0 {
			// The last NAL has no end yet.
			return nals, buf
		}
		nals = append(nals, body[:next])
		buf = body[next:]
	}
}

// findH264StartCode returns the index and the length of the first Annex B
// start code in buf, or -1 when there is none. The four byte code is
// checked first: it also contains the three byte one.
func findH264StartCode(buf []byte) (int, int) {
	for i := 0; i+3 < len(buf); i++ {
		if buf[i] == 0 && buf[i+1] == 0 && buf[i+2] == 0 && buf[i+3] == 1 {
			return i, 4
		}
		if buf[i] == 0 && buf[i+1] == 0 && buf[i+2] == 1 {
			return i, 3
		}
	}
	return -1, 0
}

// redroidH264FFmpegArgs is the encoder command. The device's raw pixels
// arrive on stdin and the Annex B access units leave on stdout.
//
// The input rate is the rate the device is asked for, not the rate it
// delivers. A device that is slower makes ffmpeg wait for the next frame,
// which keeps the timestamps honest; a device that is faster would have
// frames dropped.
func redroidH264FFmpegArgs(width, height, outWidth, outHeight, fps int) []string {
	if outWidth <= 0 || outWidth > width {
		outWidth = width
	}
	if outHeight <= 0 || outHeight > height {
		outHeight = height
	}
	// The program name is not part of the arguments: the runner puts it
	// there. An extra "ffmpeg" in the arguments is read by ffmpeg as the
	// name of the output file, and it stops with "Unable to find a
	// suitable output format for 'ffmpeg'" before it reads a frame.
	return []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-use_wallclock_as_timestamps", "1",
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", width, height),
		"-r", strconv.Itoa(fps),
		"-i", "pipe:0",
		"-vf", fmt.Sprintf("scale=%d:%d,format=yuv420p", outWidth, outHeight),
		"-fps_mode", "vfr",
		"-sws_flags", "fast_bilinear",
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-profile:v", "baseline", "-level", "4.1",
		"-g", strconv.Itoa(redroidH264GOP), "-bf", "0",
		// The key frame interval is a time, not a frame count. A device
		// that captures slowly would write its next key frame many
		// seconds later, and a viewer that lost its chain would wait
		// that long for a picture it can decode.
		"-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", redroidH264KeySeconds),
		"-b:v", strconv.Itoa(redroidH264Bitrate),
		"-maxrate", strconv.Itoa(redroidH264Bitrate),
		"-bufsize", strconv.Itoa(redroidH264Bitrate / 2),
		// Without the flush flag the muxer holds the encoded bytes
		// until its own buffer is full, and the viewer gets the
		// pictures in bursts instead of one by one. The option belongs
		// to the output, so it comes before the output URL.
		"-f", "h264", "-flush_packets", "1", "pipe:1",
	}
}

// redroidH264Scale is the encoded size of one device picture. The device
// keeps its own resolution; the stream is scaled to the width the viewer
// asked for, or to the default, and its height follows the aspect ratio.
func redroidH264Scale(width, height, want int) (int, int) {
	if width <= 0 || height <= 0 {
		return 0, 0
	}
	if want <= 0 {
		want = redroidH264Width
	}
	if want > width {
		want = width
	}
	want -= want % 2
	if want < 2 {
		want = 2
	}
	outHeight := height * want / width
	outHeight -= outHeight % 2
	if outHeight < 2 {
		outHeight = 2
	}
	return want, outHeight
}

// redroidH264Picture is one raw device picture: the pixels and the
// size the device reported in the header adb writes in front of them.
type redroidH264Picture struct {
	Pixels []byte
	Width  int
	Height int
}

// redroidH264Capture reads one raw device picture and drops the header
// adb writes in front of it. The header says how big the picture is, so
// a device that was resized is noticed instead of feeding the encoder a
// frame of the wrong length.
func (s *Service) redroidH264Capture(ctx context.Context, view redroidDisplay) (redroidH264Picture, error) {
	serial := strings.TrimSpace(view.Serial)
	if serial == "" {
		return redroidH264Picture{}, fmt.Errorf("%w: android adb serial is missing", ErrInvalid)
	}
	// One capture at a time per device. The frame poll and this stream
	// share the device, and two exec-outs on one adb device split the
	// picture.
	unlock, err := s.lockADBSerialAs(ctx, serial, true)
	if err != nil {
		return redroidH264Picture{}, err
	}
	defer unlock()
	raw, stderr, err := s.hostCommandBytes(ctx, desktop.RedroidScreencapRawArgs(view.ADBPort)...)
	if err != nil {
		return redroidH264Picture{}, err
	}
	if len(raw) <= redroidH264RawHeader {
		note := strings.TrimSpace(stderr)
		if len(note) > 180 {
			note = note[:180]
		}
		if note != "" {
			return redroidH264Picture{}, fmt.Errorf("%w: android raw screencap is empty: %s", ErrDocker, note)
		}
		return redroidH264Picture{}, fmt.Errorf("%w: android raw screencap is empty", ErrDocker)
	}
	width, height, format := redroidH264HeaderSize(raw[:redroidH264RawHeader])
	if format != redroidH264FormatRGBA {
		return redroidH264Picture{}, fmt.Errorf("%w: android raw screencap format %d is not rgba", ErrDocker, format)
	}
	pixels := raw[redroidH264RawHeader:]
	if width <= 0 || height <= 0 || len(pixels) != width*height*4 {
		return redroidH264Picture{}, fmt.Errorf("%w: android raw screencap is %d bytes for %dx%d", ErrDocker, len(pixels), width, height)
	}
	return redroidH264Picture{Pixels: pixels, Width: width, Height: height}, nil
}

// redroidH264HeaderSize reads the size and the pixel format out of the
// header android's screencap writes in front of a raw picture: the width
// and the height as little endian uint32, then the format and the colour
// space. Format 1 is RGBA.
func redroidH264HeaderSize(header []byte) (int, int, int) {
	if len(header) < 12 {
		return 0, 0, 0
	}
	read := func(at int) int {
		return int(binary.LittleEndian.Uint32(header[at : at+4]))
	}
	return read(0), read(4), read(8)
}

// redroidH264Frame is one access unit on its way to a viewer.
type redroidH264Frame struct {
	Data  []byte
	Key   bool
	Seq   uint64
	TS    int64
	Codec string
}

// redroidH264Encoder is one device's live stream: the capture loop, the
// encoder process, and the viewers that share them.
type redroidH264Encoder struct {
	svc  *Service
	key  string
	view redroidDisplay

	mu       sync.Mutex
	viewers  map[*redroidH264Viewer]struct{}
	gop      []redroidH264Frame
	seq      uint64
	codec    string
	running  bool
	cancel   context.CancelFunc
	done     chan struct{}
	lastSeen time.Time
	// dead is set when the encoder gave up. A viewer that joins later
	// starts a fresh encoder instead of waiting for frames that will
	// never come.
	dead bool
	// width and height are the device size the encoder was told. A
	// device that was resized changes them, and the encoder restarts
	// with the new size.
	width  int
	height int
	// rateAt and rateCount measure what the encoder really produced.
	rateAt    time.Time
	rateCount int
	// gen counts the viewers that joined. The linger uses it to tell a
	// reconnect from a viewer that never came back.
	gen uint64
}

// redroidH264EncoderFor returns the encoder of one display, starting it
// when the first viewer arrives.
func (s *Service) redroidH264EncoderFor(view redroidDisplay, key string) *redroidH264Encoder {
	s.redroidH264Mu.Lock()
	defer s.redroidH264Mu.Unlock()
	if s.redroidH264 == nil {
		s.redroidH264 = map[string]*redroidH264Encoder{}
	}
	enc := s.redroidH264[key]
	if enc == nil {
		enc = &redroidH264Encoder{svc: s, key: key, view: view, viewers: map[*redroidH264Viewer]struct{}{}, width: view.Width, height: view.Height}
		s.redroidH264[key] = enc
	}
	return enc
}

// redroidH264EncoderDrop removes an encoder that no viewer uses any more.
func (s *Service) redroidH264EncoderDrop(key string, enc *redroidH264Encoder) {
	s.redroidH264Mu.Lock()
	defer s.redroidH264Mu.Unlock()
	if s.redroidH264 != nil && s.redroidH264[key] == enc {
		delete(s.redroidH264, key)
	}
}

// subscribe adds a viewer. A viewer that joins late still needs a whole
// chain, so it gets the cached GOP first.
func (e *redroidH264Encoder) subscribe(v *redroidH264Viewer) {
	e.mu.Lock()
	e.viewers[v] = struct{}{}
	e.lastSeen = time.Now()
	e.gen++
	gop := e.lastGOPLocked()
	start := !e.running || e.dead
	if start {
		e.running = true
		e.dead = false
	}
	e.mu.Unlock()
	// The cached chain goes to this viewer alone, ahead of the live
	// pictures: it has a picture at once instead of waiting for the next
	// key frame the encoder writes.
	v.replay(gop)
	if start {
		e.start()
	}
}

// lastGOPLocked is the cached chain that starts at the last key frame. A
// viewer that joins late needs a whole chain: a delta without the key
// frame it belongs to cannot be decoded.
func (e *redroidH264Encoder) lastGOPLocked() []redroidH264Frame {
	for i := len(e.gop) - 1; i >= 0; i-- {
		if e.gop[i].Key {
			out := make([]redroidH264Frame, len(e.gop)-i)
			copy(out, e.gop[i:])
			return out
		}
	}
	return nil
}

// unsubscribe drops a viewer. The encoder lingers: a reconnect inside the
// window reuses it instead of paying for a new capture loop.
func (e *redroidH264Encoder) unsubscribe(v *redroidH264Viewer) {
	e.mu.Lock()
	delete(e.viewers, v)
	e.lastSeen = time.Now()
	gen := e.gen
	e.mu.Unlock()
	go e.lingerStop(gen)
}

// lingerStop stops an encoder nobody watches any more, unless a viewer
// came back while it waited.
func (e *redroidH264Encoder) lingerStop(gen uint64) {
	deadline := time.Now().Add(redroidH264Linger)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		viewers, current := len(e.viewers), e.gen
		e.mu.Unlock()
		if viewers > 0 || current != gen {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	e.mu.Lock()
	if len(e.viewers) > 0 || e.gen != gen {
		e.mu.Unlock()
		return
	}
	e.running = false
	cancel := e.cancel
	e.cancel = nil
	serial := strings.TrimSpace(e.view.Serial)
	if serial == "" && e.view.ADBPort > 0 {
		serial = desktop.RedroidADBSerial(e.view.ADBPort)
	}
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if serial != "" {
		closeRedroidShell(serial)
	}
}

// publish hands one access unit to every viewer.
func (e *redroidH264Encoder) publish(unit redroidH264Unit) {
	e.mu.Lock()
	e.seq++
	frame := redroidH264Frame{
		Data:  unit.Data,
		Key:   unit.Key,
		Seq:   e.seq,
		TS:    time.Now().UnixMicro(),
		Codec: unit.Codec,
	}
	if frame.Codec != "" {
		e.codec = frame.Codec
	} else {
		frame.Codec = e.codec
	}
	if frame.Key {
		e.gop = nil
	}
	e.gop = append(e.gop, frame)
	if len(e.gop) > redroidH264MaxGOP {
		e.gop = e.gop[len(e.gop)-redroidH264MaxGOP:]
	}
	viewers := make([]*redroidH264Viewer, 0, len(e.viewers))
	for v := range e.viewers {
		viewers = append(viewers, v)
	}
	e.rateCount++
	now := time.Now()
	if e.rateAt.IsZero() {
		e.rateAt = now
	} else if now.Sub(e.rateAt) >= 5*time.Second {
		log.Printf("desktopd: h264 %s produced %d pictures in %s (%.1f/s), %d viewers",
			e.key, e.rateCount, now.Sub(e.rateAt).Round(time.Millisecond),
			float64(e.rateCount)/now.Sub(e.rateAt).Seconds(), len(viewers))
		e.rateAt = now
		e.rateCount = 0
	}
	e.mu.Unlock()
	for _, v := range viewers {
		v.push(frame)
	}
}

// start launches the encoder process and its capture loop. The encoder's
// own lock is released first: the process start must not block a viewer.
func (e *redroidH264Encoder) start() {
	ctx, cancel := context.WithCancel(context.Background())
	e.mu.Lock()
	e.cancel = cancel
	e.done = make(chan struct{})
	e.mu.Unlock()
	go e.run(ctx)
}

// run keeps the encoder alive. The encoder is a child process, and a
// child process dies: the device may be gone, the host may be busy, the
// encoder may have hit a frame it could not read. None of those is a
// reason to leave the viewer with a silent stream, so the encoder is
// started again. Three quick deaths in a row give up.
func (e *redroidH264Encoder) run(ctx context.Context) {
	defer close(e.done)
	failures := 0
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := e.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("desktopd: h264 %s encoder stopped: %v", e.key, err)
		}
		// An encoder that ran for a while was healthy, so its death does
		// not count as a failure. One that died right away does.
		if time.Since(started) > 5*time.Second {
			failures = 1
		} else {
			failures++
		}
		if failures >= redroidH264MaxRestarts {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(redroidH264RestartDelay):
		}
	}
	e.markDead()
}

// runOnce is one encoder process: the capture loop that feeds it and the
// reader that turns its bytes into access units.
func (e *redroidH264Encoder) runOnce(ctx context.Context) error {
	width, height := e.size()
	if width <= 0 || height <= 0 {
		return fmt.Errorf("the device size is unknown")
	}
	outWidth, outHeight := redroidH264Scale(width, height, 0)
	args := redroidH264FFmpegArgs(width, height, outWidth, outHeight, redroidH264FPS)
	log.Printf("desktopd: h264 %s encoder start: device=%dx%d encoded=%dx%d args=%v", e.key, width, height, outWidth, outHeight, args)
	stream, err := e.svc.runHostStream(ctx, "ffmpeg", args)
	if err != nil {
		return fmt.Errorf("the encoder did not start: %w", err)
	}
	go e.captureLoop(ctx, stream.Stdin)
	readErr := e.readLoop(ctx, stream.Stdout)
	// The capture loop may still be writing: close the encoder's input
	// so it stops on its own instead of waiting for a frame that is not
	// coming.
	if closer, ok := stream.Stdin.(io.Closer); ok {
		_ = closer.Close()
	}
	waitErr := error(nil)
	if stream.Wait != nil {
		waitErr = stream.Wait()
	}
	return e.describeEnd(readErr, waitErr, stream.Stderr)
}

// describeEnd says why the encoder stopped. The encoder's own error text
// is the answer to every question about a stream that went quiet.
func (e *redroidH264Encoder) describeEnd(readErr, waitErr error, stderr io.Reader) error {
	parts := make([]string, 0, 3)
	if readErr != nil {
		parts = append(parts, readErr.Error())
	}
	if waitErr != nil {
		parts = append(parts, waitErr.Error())
	}
	if tail, ok := stderr.(interface{ String() string }); ok {
		if text := tail.String(); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(parts, "; "))
}

// size is the device size the encoder is told about.
func (e *redroidH264Encoder) size() (int, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.width, e.height
}

// setSize records a new device size. The encoder that was told the old
// size cannot read the new frames, so it is restarted with them.
func (e *redroidH264Encoder) setSize(width, height int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.width, e.height = width, height
}

// markDead gives up on the encoder and tells the viewers, so a viewer
// stops waiting for frames that will not come.
func (e *redroidH264Encoder) markDead() {
	e.mu.Lock()
	e.running = false
	e.dead = true
	viewers := make([]*redroidH264Viewer, 0, len(e.viewers))
	for v := range e.viewers {
		viewers = append(viewers, v)
	}
	e.mu.Unlock()
	for _, v := range viewers {
		v.encoderGone()
	}
}

// captureLoop feeds the encoder with raw device pictures.
func (e *redroidH264Encoder) captureLoop(ctx context.Context, stdin io.Writer) {
	for {
		if ctx.Err() != nil {
			return
		}
		picture, err := e.svc.redroidH264Capture(ctx, e.view)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("desktopd: h264 %s capture failed: %v", e.key, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(redroidH264CaptureRetry):
			}
			continue
		}
		width, height := e.size()
		if picture.Width != width || picture.Height != height {
			// The device was resized. The encoder was told the old size,
			// so it is restarted with the new one.
			e.setSize(picture.Width, picture.Height)
			log.Printf("desktopd: h264 %s device size is now %dx%d, restarting the encoder", e.key, picture.Width, picture.Height)
			return
		}
		if _, err := stdin.Write(picture.Pixels); err != nil {
			return
		}
	}
}

// readLoop turns the encoder's bytes into access units.
func (e *redroidH264Encoder) readLoop(ctx context.Context, stdout io.Reader) error {
	splitter := &redroidH264Splitter{}
	buf := make([]byte, 64*1024)
	for {
		n, err := stdout.Read(buf)
		if n > 0 {
			for _, unit := range splitter.feed(buf[:n]) {
				e.publish(unit)
			}
		}
		if err != nil {
			for _, unit := range splitter.close() {
				e.publish(unit)
			}
			return err
		}
	}
}

// redroidH264Viewer is one /h264 WebSocket: the frames it gets and the
// control messages it sends.
type redroidH264Viewer struct {
	enc  *redroidH264Encoder
	conn redroidH264Conn

	mu       sync.Mutex
	cond     *sync.Cond
	queue    []redroidH264Frame
	closed   bool
	needKey  bool
	viewOnly bool
	seq      uint64

	// pointer is the last position of a drag, in device pixels.
	pointer       [2]int
	pointerSet    bool
	pointerDownAt time.Time

	// inject sends one android input. Tests replace it; the method is the
	// default.
	inject func(map[string]any)

	// wheelMu keeps one wheel swipe in flight. A trackpad burst must not
	// stack adb shell input swipe on the device, and must not block the
	// socket read that feeds the picture. wheelNext is the job in flight
	// or the next one to start. wheelRest holds later gestures that asked
	// for a different point, so they are not folded into this finger.
	// wheelClosed drops both queues: a finger already inside adb finishes,
	// and a job that has not started does not.
	wheelMu     sync.Mutex
	wheelNext   *wheelJob
	wheelRest   []*wheelJob
	wheelBusy   bool
	wheelClosed bool
	wheelKick   chan struct{}
	wheelStop   chan struct{}
	wheelDone   chan struct{}

	// wheelGen counts accepted swipes. wheelDoneN counts finished ones.
	// Tests wait on the pair; production only uses it as a quiet counter.
	wheelGen   int
	wheelDoneN int

	// wheelHold is nil in production. A test closes it to pause the loop
	// after a job has been taken and before adb starts, which is the only
	// window where stopWheel can drop a finger the loop already holds.
	wheelHold chan struct{}

	// noted keeps one log line per failure class. A dead adb or a client
	// that keeps sending garbage must not print once per event.
	notedMu sync.Mutex
	noted   map[string]struct{}
}

// push queues one access unit for this viewer.
//
// The queue is the viewer's backlog. A viewer that cannot keep up loses
// the deltas, not the key frame: without a new one the chain it has is
// useless. A delta whose reference was dropped cannot be decoded, so it
// is not queued at all until the next key frame arrives.
func (v *redroidH264Viewer) push(frame redroidH264Frame) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	if len(v.queue) >= redroidH264MaxQueue && !frame.Key {
		// A viewer that cannot keep up loses the deltas, not the key
		// frame: without a new one the chain it has is useless.
		kept := v.queue[:0]
		for _, f := range v.queue {
			if f.Key {
				kept = append(kept, f)
			}
		}
		v.queue = kept
		v.needKey = true
	}
	if v.needKey && !frame.Key {
		// The chain is broken: a delta without its key frame is noise to
		// the decoder. The viewer waits for the next key frame.
		return
	}
	if frame.Key {
		// Everything queued before a key frame belongs to the chain it
		// replaces.
		v.queue = nil
		v.needKey = false
	}
	v.queue = append(v.queue, frame)
	v.cond.Signal()
}

// replay queues a cached chain for this viewer alone. The chain starts at
// a key frame, so a viewer that joins late has a picture at once instead
// of waiting for the next key frame the encoder writes.
func (v *redroidH264Viewer) replay(gop []redroidH264Frame) {
	if len(gop) == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	v.queue = append(v.queue[:0], gop...)
	v.needKey = false
	v.cond.Signal()
}

// next waits for the next access unit.
//
// A delta is never handed out while the viewer waits for a key frame: the
// decoder would refuse it and the picture would freeze on the last frame
// it understood.
func (v *redroidH264Viewer) next() (redroidH264Frame, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for {
		for len(v.queue) > 0 && v.needKey && !v.queue[0].Key {
			v.queue = v.queue[1:]
		}
		if len(v.queue) > 0 || v.closed {
			break
		}
		v.cond.Wait()
	}
	if v.closed && len(v.queue) == 0 {
		return redroidH264Frame{}, false
	}
	frame := v.queue[0]
	v.queue = v.queue[1:]
	return frame, true
}

// noteOnce prints one line for a failure class. The wheel loop, the
// socket write and the control reader can all fail on every event; the
// first line says what broke, and the rest stay quiet.
func (v *redroidH264Viewer) noteOnce(kind, format string, args ...any) {
	if v == nil || kind == "" {
		return
	}
	v.notedMu.Lock()
	if v.noted == nil {
		v.noted = map[string]struct{}{}
	}
	if _, seen := v.noted[kind]; seen {
		v.notedMu.Unlock()
		return
	}
	v.noted[kind] = struct{}{}
	v.notedMu.Unlock()
	log.Printf(format, args...)
}

// close ends the viewer.
func (v *redroidH264Viewer) close() {
	v.end()
}

// encoderGone ends the viewer because the encoder gave up. The socket is
// closed with it, so the player falls back to the frame route instead of
// waiting for a frame that will never come.
func (v *redroidH264Viewer) encoderGone() {
	v.end()
}

// end is the one closer. The socket loop and the encoder can both decide
// the picture is over in the same moment. Two of them used to call
// stopWheel after dropping the picture lock, so both waited on the wheel
// goroutine and the second close of its stop channel panicked. The first
// caller owns the wait; a later caller only sees that the picture is
// already over.
func (v *redroidH264Viewer) end() {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	v.mu.Unlock()
	v.cond.Broadcast()
	v.stopWheel()
}

// redroidH264EncoderKey names one encoder in the log. The key is
// printable, so the log stays a text file that grep can read.
func redroidH264EncoderKey(tenantID, desktopUser string) string {
	return strings.TrimSpace(tenantID) + "/" + strings.TrimSpace(desktopUser)
}

// redroidH264Header is the JSON header of one binary video message.
type redroidH264Header struct {
	Seq   uint64 `json:"seq"`
	Key   bool   `json:"key"`
	TS    int64  `json:"ts"`
	Codec string `json:"codec"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

// redroidH264Message frames one access unit: u32 header length, u32
// payload length, the JSON header, then the Annex B bytes.
func redroidH264Message(header redroidH264Header, payload []byte) ([]byte, error) {
	head, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 8+len(head)+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(head)))
	binary.BigEndian.PutUint32(out[4:8], uint32(len(payload)))
	copy(out[8:], head)
	copy(out[8+len(head):], payload)
	return out, nil
}

// redroidH264Token is the credential of one display's stream. It is
// derived from the desktopd key, so it is stable across restarts and
// worthless on any other display. It travels as the gate token in the
// published URL, like the container gate token of a Linux desktop.
func (s *Service) redroidH264Token(userKey string) string {
	if s == nil || s.h264Key == "" || strings.TrimSpace(userKey) == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(s.h264Key))
	mac.Write([]byte("maclaw-h264:" + userKey))
	return hex.EncodeToString(mac.Sum(nil))
}

// redroidH264URL is the published address of one display's stream. It
// carries the same shape as a noVNC tunnel, so the Hub handoff proxy can
// carry it without knowing what a redroid is.
func (s *Service) redroidH264URL(userKey string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("%w: desktop service is missing", ErrInvalid)
	}
	base, err := s.publicBase()
	if err != nil {
		return "", err
	}
	return tunnelEndpoint(base, userKey, redroidH264Kind, s.redroidH264Token(userKey), "h264.html", "")
}

// HostStream is a host process the encoder drives: the device's raw
// frames go in on Stdin, the encoded access units come out on Stdout.
// Stderr carries the encoder's own error text and Wait reports how the
// process ended. Both are what a silent stream has to be explained
// with.
type HostStream struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.Reader
	Wait   func() error
}

// HostStreamRunner starts a host process that reads on stdin and writes
// on stdout. The H.264 encoder uses it: the device's raw frames go in and
// the encoded access units come out.
type HostStreamRunner func(ctx context.Context, name string, args []string) (*HostStream, error)

// runHostStream starts the encoder process.
func (s *Service) runHostStream(ctx context.Context, name string, args []string) (*HostStream, error) {
	if s != nil && s.RunHostStream != nil {
		return s.RunHostStream(ctx, name, args)
	}
	return defaultRunHostStream(ctx, name, args)
}

// defaultRunHostStream runs the real process. The encoder's error text
// is kept and the child is reaped, so a stream that goes quiet says why
// and leaves no zombie behind.
func defaultRunHostStream(ctx context.Context, name string, args []string) (*HostStream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n\x00") {
		return nil, fmt.Errorf("%w: host command is invalid", ErrInvalid)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	tail := &redroidH264Tail{max: 8 * 1024}
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &HostStream{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: tail,
		Wait:   cmd.Wait,
	}, nil
}

// redroidH264Tail keeps the last bytes a process wrote to stderr. The
// encoder's error text is short, and the tail is enough to say why the
// encoder stopped.
type redroidH264Tail struct {
	mu  sync.Mutex
	buf []byte
	max int
}

// Write keeps the tail of the stream.
func (t *redroidH264Tail) Write(p []byte) (int, error) {
	if t == nil {
		return len(p), nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if t.max > 0 && len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

// Read serves the tail as a reader, so the tail can stand in for the
// encoder's error stream. It does not consume the tail: the text is
// still there for the log.
func (t *redroidH264Tail) Read(p []byte) (int, error) {
	text := t.String()
	if text == "" {
		return 0, io.EOF
	}
	return copy(p, text), nil
}

// String is the tail of the stream as text.
func (t *redroidH264Tail) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// redroidH264Inject sends one android input for a live stream. It uses the
// display the encoder already holds, so a dead adb fails this one finger
// and returns. The shared input route would reconnect first, and that
// reconnect can sit for the whole boot wait; the wheel loop cannot wait
// with it or every later notch stays queued behind a finger that will
// never land.
func (s *Service) redroidH264Inject(ctx context.Context, view redroidDisplay, request map[string]any) (map[string]any, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: desktop service is missing", ErrInvalid)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !view.ADBReady || view.ADBPort <= 0 {
		return nil, fmt.Errorf("%w: android adb is not ready", ErrInvalid)
	}
	action, _ := request["action"].(string)
	var adbArgs []string
	switch strings.TrimSpace(action) {
	case "tap":
		x, err1 := androidInputCoord(request["x"])
		y, err2 := androidInputCoord(request["y"])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("%w: tap needs integer x and y", ErrInvalid)
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "tap",
			strconv.Itoa(x), strconv.Itoa(y))
	case "swipe":
		x1, err1 := androidInputCoord(request["x1"])
		y1, err2 := androidInputCoord(request["y1"])
		x2, err3 := androidInputCoord(request["x2"])
		y2, err4 := androidInputCoord(request["y2"])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return nil, fmt.Errorf("%w: swipe needs integer x1 y1 x2 y2", ErrInvalid)
		}
		duration := 300
		if d, ok := request["duration_ms"].(float64); ok && d >= 0 && d <= 10000 {
			duration = int(d)
		} else if d, ok := request["duration_ms"].(int); ok && d >= 0 && d <= 10000 {
			duration = d
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "swipe",
			strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(duration))
	case "text":
		text, _ := request["text"].(string)
		if err := validateAndroidInputText(text); err != nil {
			return nil, err
		}
		escaped := strings.ReplaceAll(text, " ", "%s")
		if len(escaped) > androidInputTextFastMaxBytes || !androidInputTextRE.MatchString(escaped) {
			return nil, fmt.Errorf("%w: android text input needs the ADBKeyBoard IME", ErrInvalid)
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "text", escaped)
	case "key":
		code, err := androidInputCoord(request["code"])
		if err != nil || code > androidInputKeyMax {
			return nil, fmt.Errorf("%w: key needs a keyevent code in [0, %d]", ErrInvalid, androidInputKeyMax)
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "keyevent",
			strconv.Itoa(code))
	default:
		return nil, fmt.Errorf("%w: android input action must be tap, swipe, text or key", ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		// The wheel loop already gave up on this finger. Starting adb
		// now would only hold the next notch behind a swipe that cannot
		// land.
		return nil, err
	}
	// A timed-out swipe must leave the device. hostCommand waits for a
	// stub that ignores cancel, and a real adb shell on Windows survives
	// the parent. Either one keeps the serial, so the next notch and the
	// frame poll sit behind a finger the loop has already dropped.
	// The serial is the same one the frame poll locks. A missing serial
	// still has to take a gate, or two fingers on a half-open display
	// share the device.
	serial := strings.TrimSpace(view.Serial)
	if serial == "" {
		serial = desktop.RedroidADBSerial(view.ADBPort)
	}
	if s.RunHost == nil {
		// Fast path: write directly to the persistent `adb -s <serial> shell`
		// pipe without waiting for an in-flight screencap holding lockADBSerial.
		// adb multiplexes independent shell and exec-out streams over one TCP
		// connection, so taps/swipes stay responsive during frame capture.
		if line, ok := redroidShellInputLine(adbArgs); ok {
			if err := redroidShellFor(serial).write(ctx, serial, line); err == nil {
				return map[string]any{"ok": true, "action": strings.TrimSpace(action)}, nil
			} else if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
		}
	}
	unlock, err := s.lockADBSerial(ctx, serial)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := s.hostCommandInterruptible(ctx, adbArgs...); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "action": strings.TrimSpace(action)}, nil
}

// redroidH264SpecOf is the desktop spec of one remembered display, so the
// input path can reuse the android input route.
func redroidH264SpecOf(tenantID, desktopUser string) Spec {
	owner, bot := desktop.SplitDesktopUser(desktopUser)
	return Spec{TenantID: tenantID, UserID: owner, BotID: bot}
}
