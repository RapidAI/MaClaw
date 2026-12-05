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

	// redroidH264FPS is the frame rate the encoder is told the device
	// delivers. The device is slower than this, so ffmpeg waits for the
	// next frame instead of inventing one.
	redroidH264FPS = 5

	// redroidH264Width is the widest encoded picture. The phone is 1080
	// wide; the stream is scaled down before the encoder sees it, so a
	// slow link carries a fraction of the bytes.
	redroidH264Width = 540

	// redroidH264Bitrate is the target bitrate of one stream, in bits per
	// second.
	redroidH264Bitrate = 800000

	// redroidH264GOP is the number of frames between two key frames. At
	// five frames per second a viewer that lost its chain waits at most
	// two seconds for a new one.
	redroidH264GOP = 10

	// redroidH264MaxQueue is how many access units a slow viewer may
	// have waiting. Past that the deltas are dropped and the viewer asks
	// for a key frame.
	redroidH264MaxQueue = 6

	// redroidH264MaxGOP is how many frames of the current GOP are kept, so
	// a viewer that joins late still gets a whole chain.
	redroidH264MaxGOP = 30

	// redroidH264Linger is how long the encoder stays up after the last
	// viewer left. A reconnect inside that window reuses it.
	redroidH264Linger = 5 * time.Second

	// redroidH264CaptureRetry is the rest between two failed captures.
	redroidH264CaptureRetry = 500 * time.Millisecond

	// redroidH264WriteTimeout bounds one write to a viewer.
	redroidH264WriteTimeout = 10 * time.Second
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
// with a three or four byte start code. An access unit starts at every VCL
// NAL (type 1 or 5): the parameter sets and the SEI in front of a picture
// belong to that frame, not to the previous one.
type redroidH264Splitter struct {
	buf    []byte
	cur    []byte
	hasPic bool
	curKey bool
	curSPS bool
	sps    []byte
	pps    []byte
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
	if s.hasPic {
		// The previous unit holds a picture, so this NAL starts the next
		// one.
		units = append(units, s.flush())
	}
	switch kind {
	case 7:
		s.curSPS = true
	case 5:
		s.curKey = true
	}
	s.cur = append(s.cur, redroidH264StartCode...)
	s.cur = append(s.cur, nal...)
	if kind == 1 || kind == 5 {
		s.hasPic = true
	}
	return units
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
	return []string{
		"ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", width, height),
		"-r", strconv.Itoa(fps),
		"-i", "pipe:0",
		"-vf", fmt.Sprintf("scale=%d:%d,format=yuv420p", outWidth, outHeight),
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-profile:v", "baseline", "-level", "4.1",
		"-g", strconv.Itoa(redroidH264GOP), "-bf", "0",
		"-b:v", strconv.Itoa(redroidH264Bitrate),
		"-maxrate", strconv.Itoa(redroidH264Bitrate),
		"-bufsize", strconv.Itoa(redroidH264Bitrate/2),
		"-f", "h264", "pipe:1",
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

// redroidH264Capture reads one raw device picture and drops the header
// adb writes in front of it.
func (s *Service) redroidH264Capture(ctx context.Context, view redroidDisplay) ([]byte, error) {
	serial := strings.TrimSpace(view.Serial)
	if serial == "" {
		return nil, fmt.Errorf("%w: android adb serial is missing", ErrInvalid)
	}
	// One capture at a time per device. The frame poll and this stream
	// share the device, and two exec-outs on one adb device split the
	// picture.
	unlock, err := s.lockADBSerialAs(ctx, serial, true)
	if err != nil {
		return nil, err
	}
	defer unlock()
	raw, stderr, err := s.hostCommandBytes(ctx, desktop.RedroidScreencapRawArgs(view.ADBPort)...)
	if err != nil {
		return nil, err
	}
	if len(raw) <= redroidH264RawHeader {
		note := strings.TrimSpace(stderr)
		if len(note) > 180 {
			note = note[:180]
		}
		if note != "" {
			return nil, fmt.Errorf("%w: android raw screencap is empty: %s", ErrDocker, note)
		}
		return nil, fmt.Errorf("%w: android raw screencap is empty", ErrDocker)
	}
	return raw[redroidH264RawHeader:], nil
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
		enc = &redroidH264Encoder{svc: s, key: key, view: view, viewers: map[*redroidH264Viewer]struct{}{}}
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
	for _, frame := range e.gop {
		v.push(frame)
	}
	start := !e.running
	if start {
		e.running = true
	}
	e.mu.Unlock()
	if start {
		e.start()
	}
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
	e.mu.Unlock()
	if cancel != nil {
		cancel()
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

// run is the encoder process and the reader of its output.
func (e *redroidH264Encoder) run(ctx context.Context) {
	defer close(e.done)
	width, height := e.view.Width, e.view.Height
	if width <= 0 || height <= 0 {
		log.Printf("desktopd: h264 %s has no device size", e.key)
		return
	}
	outWidth, outHeight := redroidH264Scale(width, height, 0)
	stdin, stdout, err := e.svc.runHostStream(ctx, "ffmpeg", redroidH264FFmpegArgs(width, height, outWidth, outHeight, redroidH264FPS))
	if err != nil {
		log.Printf("desktopd: h264 %s could not start the encoder: %v", e.key, err)
		return
	}
	defer stdout.Close()
	go e.captureLoop(ctx, stdin)
	e.readLoop(ctx, stdout)
}

// captureLoop feeds the encoder with raw device pictures.
func (e *redroidH264Encoder) captureLoop(ctx context.Context, stdin io.Writer) {
	for {
		if ctx.Err() != nil {
			return
		}
		frame, err := e.svc.redroidH264Capture(ctx, e.view)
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
		if _, err := stdin.Write(frame); err != nil {
			return
		}
	}
}

// readLoop turns the encoder's bytes into access units.
func (e *redroidH264Encoder) readLoop(ctx context.Context, stdout io.Reader) {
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
			if ctx.Err() == nil {
				log.Printf("desktopd: h264 %s encoder stopped: %v", e.key, err)
			}
			return
		}
	}
}

// redroidH264Viewer is one /h264 WebSocket: the frames it gets and the
// control messages it sends.
type redroidH264Viewer struct {
	enc  *redroidH264Encoder
	conn redroidH264Conn

	mu     sync.Mutex
	cond   *sync.Cond
	queue  []redroidH264Frame
	closed bool
	needKey bool
	seq    uint64

	// pointer is the last position of a drag, in device pixels.
	pointer    [2]int
	pointerSet bool
}

// push queues one access unit for this viewer.
func (v *redroidH264Viewer) push(frame redroidH264Frame) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return
	}
	if len(v.queue) >= redroidH264MaxQueue {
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
	v.queue = append(v.queue, frame)
	v.cond.Signal()
}

// next waits for the next access unit.
func (v *redroidH264Viewer) next() (redroidH264Frame, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for len(v.queue) == 0 && !v.closed {
		v.cond.Wait()
	}
	if v.closed && len(v.queue) == 0 {
		return redroidH264Frame{}, false
	}
	frame := v.queue[0]
	v.queue = v.queue[1:]
	return frame, true
}

// close ends the viewer.
func (v *redroidH264Viewer) close() {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	v.mu.Unlock()
	v.cond.Broadcast()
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

// HostStreamRunner starts a host process that reads on stdin and writes
// on stdout. The H.264 encoder uses it: the device's raw frames go in and
// the encoded access units come out.
type HostStreamRunner func(ctx context.Context, name string, args []string) (io.WriteCloser, io.ReadCloser, error)

// runHostStream starts the encoder process.
func (s *Service) runHostStream(ctx context.Context, name string, args []string) (io.WriteCloser, io.ReadCloser, error) {
	if s != nil && s.RunHostStream != nil {
		return s.RunHostStream(ctx, name, args)
	}
	return defaultRunHostStream(ctx, name, args)
}

// defaultRunHostStream runs the real process. Closing the reader stops it.
func defaultRunHostStream(ctx context.Context, name string, args []string) (io.WriteCloser, io.ReadCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n\x00") {
		return nil, nil, fmt.Errorf("%w: host command is invalid", ErrInvalid)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return stdin, &redroidH264Process{ReadCloser: stdout, cmd: cmd}, nil
}

// redroidH264Process stops the encoder when its output is closed.
type redroidH264Process struct {
	io.ReadCloser
	cmd *exec.Cmd
}

func (p *redroidH264Process) Close() error {
	if p == nil {
		return nil
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	return p.ReadCloser.Close()
}

// redroidH264SpecOf is the desktop spec of one remembered display, so the
// input path can reuse the android input route.
func redroidH264SpecOf(tenantID, desktopUser string) Spec {
	owner, bot := desktop.SplitDesktopUser(desktopUser)
	return Spec{TenantID: tenantID, UserID: owner, BotID: bot}
}
