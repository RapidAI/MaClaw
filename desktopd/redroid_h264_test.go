package desktopd

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// testAnnexBStream is one encoder's output: a parameter set, a picture and
// a delta. The SPS says baseline, level 3.1, so the codec string is
// avc1.42C01F.
func testAnnexBStream() []byte {
	var out []byte
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1F, 0xAA)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x10)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x00, 0x20)
	return out
}

// The splitter must hand out whole access units: the parameter sets and
// the picture in front of them, and the delta on its own.
func TestRedroidH264SplitterSplitsAccessUnits(t *testing.T) {
	splitter := &redroidH264Splitter{}
	units := splitter.feed(testAnnexBStream())
	units = append(units, splitter.close()...)
	if len(units) != 2 {
		t.Fatalf("got %d units, want 2", len(units))
	}
	if !units[0].Key || units[1].Key {
		t.Fatalf("key flags %v %v", units[0].Key, units[1].Key)
	}
	if units[0].Codec != "avc1.42C01F" {
		t.Fatalf("codec %q", units[0].Codec)
	}
	first := units[0].Data
	if !bytes.Contains(first, []byte{0x67, 0x42, 0xC0, 0x1F}) {
		t.Fatalf("the key frame has no parameter set: %x", first)
	}
	if !bytes.Contains(first, []byte{0x65, 0x88, 0x84}) {
		t.Fatalf("the key frame has no picture: %x", first)
	}
	if bytes.Contains(units[1].Data, []byte{0x67}) {
		t.Fatalf("the delta carries a parameter set: %x", units[1].Data)
	}
	if !bytes.HasPrefix(units[1].Data, redroidH264StartCode) {
		t.Fatalf("the delta has no start code: %x", units[1].Data)
	}
}

// A frame that is split across two reads must come out once, whole.
func TestRedroidH264SplitterKeepsAFrameSplitAcrossReads(t *testing.T) {
	stream := testAnnexBStream()
	splitter := &redroidH264Splitter{}
	var units []redroidH264Unit
	for _, chunk := range [][]byte{stream[:7], stream[7:19], stream[19:]} {
		units = append(units, splitter.feed(chunk)...)
	}
	units = append(units, splitter.close()...)
	if len(units) != 2 {
		t.Fatalf("got %d units, want 2", len(units))
	}
	if !units[0].Key || !bytes.Contains(units[0].Data, []byte{0x65, 0x88, 0x84}) {
		t.Fatalf("the split key frame is broken: %x", units[0].Data)
	}
}

// An encoder that writes the parameter sets only once still leaves a
// playable stream: every key frame carries them.
func TestRedroidH264SplitterPutsTheParameterSetsInFrontOfEveryKeyFrame(t *testing.T) {
	stream := testAnnexBStream()
	// A second key frame without its own parameter sets.
	stream = append(stream, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x11)
	splitter := &redroidH264Splitter{}
	units := splitter.feed(stream)
	units = append(units, splitter.close()...)
	if len(units) != 3 {
		t.Fatalf("got %d units, want 3", len(units))
	}
	if !units[2].Key || !bytes.Contains(units[2].Data, []byte{0x67, 0x42, 0xC0, 0x1F}) {
		t.Fatalf("the second key frame has no parameter set: %x", units[2].Data)
	}
}

// A picture that the encoder wrote as several slices is one access unit.
// The viewer decodes a message as a whole picture: a message that holds
// only a slice shows the part of the screen that slice covers and leaves
// the rest of the picture stale.
func TestRedroidH264SplitterKeepsTheSlicesOfOnePictureTogether(t *testing.T) {
	var out []byte
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1F, 0xAA)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80)
	// The first slice of a picture starts at the first macroblock, so the
	// first bit of the slice header is 1.
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x10)
	// The slices that follow start at a macroblock of their own, so the
	// first bit of the slice header is 0.
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x00, 0x84, 0x00, 0x20)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x00, 0x84, 0x00, 0x30)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x00, 0x84, 0x00, 0x40)
	// A delta picture of two slices.
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x41, 0x88, 0x00, 0x50)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x41, 0x00, 0x00, 0x60)

	splitter := &redroidH264Splitter{}
	units := splitter.feed(out)
	units = append(units, splitter.close()...)
	if len(units) != 2 {
		t.Fatalf("got %d units, want 2", len(units))
	}
	if !units[0].Key || units[1].Key {
		t.Fatalf("key flags %v %v", units[0].Key, units[1].Key)
	}
	if !bytes.Contains(units[0].Data, []byte{0x67, 0x42, 0xC0, 0x1F}) {
		t.Fatalf("the key picture has no parameter set: %x", units[0].Data)
	}
	for _, slice := range [][]byte{
		{0x65, 0x88, 0x84, 0x00, 0x10},
		{0x65, 0x00, 0x84, 0x00, 0x20},
		{0x65, 0x00, 0x84, 0x00, 0x30},
		{0x65, 0x00, 0x84, 0x00, 0x40},
	} {
		if !bytes.Contains(units[0].Data, slice) {
			t.Fatalf("the key picture lost a slice %x: %x", slice, units[0].Data)
		}
	}
	if bytes.Contains(units[1].Data, []byte{0x67}) {
		t.Fatalf("the delta carries a parameter set: %x", units[1].Data)
	}
	if !bytes.Contains(units[1].Data, []byte{0x41, 0x88, 0x00, 0x50}) ||
		!bytes.Contains(units[1].Data, []byte{0x41, 0x00, 0x00, 0x60}) {
		t.Fatalf("the delta lost a slice: %x", units[1].Data)
	}
}

// A slice whose payload holds an emulation prevention byte stays a slice of
// the picture it belongs to: the byte stands in for a zero inside a pair of
// zeros, so it never comes first and never moves the picture boundary.
func TestRedroidH264SplitterReadsASliceWithAnEmulationPreventionByte(t *testing.T) {
	var out []byte
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x10)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x65, 0x00, 0x00, 0x03, 0x70)
	out = append(out, 0x00, 0x00, 0x00, 0x01, 0x41, 0x88, 0x00, 0x50)

	splitter := &redroidH264Splitter{}
	units := splitter.feed(out)
	units = append(units, splitter.close()...)
	if len(units) != 2 {
		t.Fatalf("got %d units, want 2", len(units))
	}
	if !bytes.Contains(units[0].Data, []byte{0x65, 0x00, 0x00, 0x03, 0x70}) {
		t.Fatalf("the key picture lost the slice: %x", units[0].Data)
	}
	if !units[0].Key || units[1].Key {
		t.Fatalf("key flags %v %v", units[0].Key, units[1].Key)
	}
}

// The binary envelope is the one the player reads: u32 header length, u32
// payload length, the JSON header, then the Annex B bytes.
func TestRedroidH264MessageLayout(t *testing.T) {
	payload := []byte{0, 0, 0, 1, 0x65, 0x11}
	msg, err := redroidH264Message(redroidH264Header{Seq: 7, Key: true, TS: 1234, Codec: "avc1.42C01F", W: 540, H: 1200}, payload)
	if err != nil {
		t.Fatal(err)
	}
	headerLen := binary.BigEndian.Uint32(msg[0:4])
	payloadLen := binary.BigEndian.Uint32(msg[4:8])
	if int(payloadLen) != len(payload) {
		t.Fatalf("payload length %d", payloadLen)
	}
	if int(headerLen)+8+len(payload) != len(msg) {
		t.Fatalf("message length %d", len(msg))
	}
	var head redroidH264Header
	if err := json.Unmarshal(msg[8:8+headerLen], &head); err != nil {
		t.Fatal(err)
	}
	if head.Seq != 7 || !head.Key || head.Codec != "avc1.42C01F" || head.W != 540 || head.H != 1200 {
		t.Fatalf("header %+v", head)
	}
	if !bytes.Equal(msg[8+headerLen:], payload) {
		t.Fatalf("payload %x", msg[8+headerLen:])
	}
}

// The encoder must read raw pixels and write Annex B, and the picture must
// be yuv420p: baseline has no 4:4:4.
func TestRedroidH264FFmpegArgs(t *testing.T) {
	args := redroidH264FFmpegArgs(1080, 2400, 540, 1200, redroidH264FPS)
	joined := strings.Join(args, " ")
	// The runner passes the program name. An extra one in the arguments
	// is read by ffmpeg as the name of the output file, and it stops
	// before it reads a frame.
	if args[0] == "ffmpeg" {
		t.Fatalf("the arguments carry the program name: %s", joined)
	}
	if !strings.HasPrefix(joined, "-hide_banner") {
		t.Fatalf("the arguments do not start with an option: %s", joined)
	}
	for _, want := range []string{
		"-f rawvideo", "-pix_fmt rgba", "-s 1080x2400", "-i pipe:0",
		"scale=540:1200,format=yuv420p", "-c:v libx264", "-profile:v baseline",
		"-f h264", "pipe:1",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args are missing %q: %s", want, joined)
		}
	}
	// The key frame interval is a time, not a frame count. A device that
	// captures slowly would otherwise write its next key frame many
	// seconds later, and a viewer that lost its chain would wait that
	// long for a picture it can decode.
	if !strings.Contains(joined, "-force_key_frames expr:gte(t,n_forced*2)") {
		t.Fatalf("the key frame interval is not a time: %s", joined)
	}
}

// A viewer that falls behind loses its deltas, and a delta whose key frame
// was dropped is never handed out: the decoder cannot use it, and the
// picture would freeze on the last frame it understood.
func TestRedroidH264ViewerWaitsForAKeyFrameAfterTheQueueOverflows(t *testing.T) {
	viewer := &redroidH264Viewer{}
	viewer.cond = sync.NewCond(&viewer.mu)
	viewer.push(redroidH264Frame{Data: []byte{0x65}, Key: true, Seq: 1})
	for i := 0; i < redroidH264MaxQueue+2; i++ {
		viewer.push(redroidH264Frame{Data: []byte{0x41}, Key: false, Seq: uint64(2 + i)})
	}
	// The key frame is still there: without a new one the chain is
	// useless.
	frame, ok := viewer.next()
	if !ok || !frame.Key {
		t.Fatalf("the key frame is gone: %+v %v", frame, ok)
	}
	// A delta that arrives now belongs to the broken chain, so it is not
	// queued at all.
	viewer.push(redroidH264Frame{Data: []byte{0x41}, Key: false, Seq: 99})
	viewer.mu.Lock()
	queued := len(viewer.queue)
	needKey := viewer.needKey
	viewer.mu.Unlock()
	if !needKey {
		t.Fatal("the viewer does not wait for a key frame")
	}
	if queued != 0 {
		t.Fatalf("%d deltas are still queued", queued)
	}
	// The next key frame ends the wait and clears the backlog.
	viewer.push(redroidH264Frame{Data: []byte{0x65}, Key: true, Seq: 100})
	frame, ok = viewer.next()
	if !ok || !frame.Key || frame.Seq != 100 {
		t.Fatalf("the key frame did not arrive: %+v %v", frame, ok)
	}
}

// A viewer that joins late gets the cached chain, so it has a picture at
// once instead of waiting for the next key frame the encoder writes.
func TestRedroidH264ViewerGetsTheCachedChainWhenItJoins(t *testing.T) {
	enc := &redroidH264Encoder{
		viewers: map[*redroidH264Viewer]struct{}{},
		width:   1080,
		height:  2400,
		running: true,
	}
	enc.gop = []redroidH264Frame{
		{Data: []byte{0x65}, Key: true, Seq: 1},
		{Data: []byte{0x41}, Key: false, Seq: 2},
		{Data: []byte{0x41}, Key: false, Seq: 3},
	}
	viewer := &redroidH264Viewer{enc: enc}
	viewer.cond = sync.NewCond(&viewer.mu)
	enc.subscribe(viewer)
	frame, ok := viewer.next()
	if !ok || !frame.Key {
		t.Fatalf("the chain does not start with a key frame: %+v %v", frame, ok)
	}
	if frame.Seq != 1 {
		t.Fatalf("the chain starts at %d", frame.Seq)
	}
	for _, want := range []uint64{2, 3} {
		frame, ok = viewer.next()
		if !ok || frame.Seq != want {
			t.Fatalf("the chain is broken at %d: %+v %v", want, frame, ok)
		}
	}
}

// The encoded picture keeps the device's aspect ratio.
func TestRedroidH264ScaleKeepsTheAspectRatio(t *testing.T) {
	w, h := redroidH264Scale(1080, 2400, 0)
	if w != 540 || h != 1200 {
		t.Fatalf("scale %dx%d", w, h)
	}
	w, h = redroidH264Scale(1080, 2400, 300)
	if w != 300 || h != 666 {
		t.Fatalf("scale %dx%d", w, h)
	}
}

// The stream credential is stable for one display and worthless on
// another.
func TestRedroidH264TokenIsStableAndScoped(t *testing.T) {
	svc := &Service{h264Key: "desktopd-key"}
	first := svc.redroidH264Token("0123456789abcdef")
	if first == "" {
		t.Fatal("no token")
	}
	if first != svc.redroidH264Token("0123456789abcdef") {
		t.Fatal("the token is not stable")
	}
	if first == svc.redroidH264Token("fedcba9876543210") {
		t.Fatal("the token is not scoped to a display")
	}
	if (&Service{}).redroidH264Token("0123456789abcdef") != "" {
		t.Fatal("a service without a key hands out a token")
	}
}

// nopWriteCloser is a stdin the fake encoder throws away.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// testRedroidH264Picture is a raw picture the way android's screencap
// writes one: the size and the format first, then the pixels.
func testRedroidH264Picture(width, height int) []byte {
	out := make([]byte, redroidH264RawHeader+width*height*4)
	binary.LittleEndian.PutUint32(out[0:4], uint32(width))
	binary.LittleEndian.PutUint32(out[4:8], uint32(height))
	binary.LittleEndian.PutUint32(out[8:12], uint32(redroidH264FormatRGBA))
	binary.LittleEndian.PutUint32(out[12:16], 1)
	return out
}

// newRedroidH264Service builds a service with one remembered phone and a
// stand-in device and encoder.
func newRedroidH264Service(t *testing.T) (*Service, string) {
	t.Helper()
	const tenantID = "t1"
	const desktopUser = "u1::desk::bot_b1"
	userKey, err := desktop.UserKey(tenantID, desktopUser)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		redroidDisplays: map[string]redroidDisplay{},
	}
	svc.redroidDisplays[redroidDisplayKey(tenantID, desktopUser)] = redroidDisplay{
		TenantID:    tenantID,
		DesktopUser: desktopUser,
		UserKey:     userKey,
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
		Width:       64,
		Height:      32,
		Serial:      desktop.RedroidADBSerial(43285),
		ADBPort:     43285,
		ADBReady:    true,
	}
	svc.RunHostBytes = func(ctx context.Context, args ...string) ([]byte, string, error) {
		time.Sleep(5 * time.Millisecond)
		return testRedroidH264Picture(64, 32), "", nil
	}
	svc.RunHostStream = func(ctx context.Context, name string, args []string) (*HostStream, error) {
		return &HostStream{
			Stdin:  nopWriteCloser{io.Discard},
			Stdout: io.NopCloser(bytes.NewReader(testAnnexBStream())),
			Stderr: strings.NewReader(""),
			Wait:   func() error { return nil },
		}, nil
	}
	return svc, userKey
}

// The stream route answers the player page and the video socket, and only
// for the display's own credential.
func TestRedroidH264StreamServesThePictureOverTheSocket(t *testing.T) {
	svc, userKey := newRedroidH264Service(t)
	srv := httptest.NewServer(Handler(svc, "desktopd-key", "", nil, nil))
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")

	// A wrong credential is refused before the upgrade.
	bad := http.Header{}
	bad.Set("Authorization", "Bearer wrong")
	if _, resp, err := websocket.DefaultDialer.Dial(base+"/v1/desktops/tunnel/"+userKey+"/h264/h264", bad); err == nil {
		t.Fatal("a wrong credential was accepted")
	} else if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}

	// The player page is a document.
	page, err := http.Get(srv.URL + "/v1/desktops/tunnel/" + userKey + "/h264/h264.html")
	if err != nil {
		t.Fatal(err)
	}
	page.Body.Close()
	if page.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the page without a credential answered %d", page.StatusCode)
	}

	header := http.Header{}
	header.Set("Authorization", "Bearer "+svc.redroidH264Token(userKey))
	conn, _, err := websocket.DefaultDialer.Dial(base+"/v1/desktops/tunnel/"+userKey+"/h264/h264", header)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	kind, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if kind != websocket.TextMessage {
		t.Fatalf("first message kind %d", kind)
	}
	var hello map[string]any
	if err := json.Unmarshal(data, &hello); err != nil {
		t.Fatal(err)
	}
	if hello["proto"] != "maclaw-h264/1" {
		t.Fatalf("hello %v", hello)
	}
	if hello["display_state"] != "running" {
		t.Fatalf("display state %v", hello["display_state"])
	}

	kind, data, err = conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if kind != websocket.BinaryMessage {
		t.Fatalf("frame kind %d", kind)
	}
	headerLen := binary.BigEndian.Uint32(data[0:4])
	payloadLen := binary.BigEndian.Uint32(data[4:8])
	var head redroidH264Header
	if err := json.Unmarshal(data[8:8+headerLen], &head); err != nil {
		t.Fatal(err)
	}
	if !head.Key || head.Codec != "avc1.42C01F" {
		t.Fatalf("frame header %+v", head)
	}
	if int(payloadLen) == 0 || !bytes.Contains(data[8+headerLen:], []byte{0x65}) {
		t.Fatalf("frame payload %x", data[8+headerLen:])
	}
}

// The encoder is started again when its process dies. A stream that
// goes quiet is the failure this guards: the viewer would wait for
// frames that never come.
func TestRedroidH264EncoderStartsAgainAfterTheProcessDies(t *testing.T) {
	svc, _ := newRedroidH264Service(t)
	var mu sync.Mutex
	starts := 0
	svc.RunHostStream = func(ctx context.Context, name string, args []string) (*HostStream, error) {
		mu.Lock()
		starts++
		mu.Unlock()
		return &HostStream{
			Stdin:  nopWriteCloser{io.Discard},
			Stdout: io.NopCloser(bytes.NewReader(testAnnexBStream())),
			Stderr: strings.NewReader("the encoder died"),
			Wait:   func() error { return errors.New("exit status 1") },
		}, nil
	}
	view := svc.redroidDisplays[redroidDisplayKey("t1", "u1::desk::bot_b1")]
	enc := svc.redroidH264EncoderFor(view, "restart")
	viewer := &redroidH264Viewer{enc: enc}
	viewer.cond = sync.NewCond(&viewer.mu)
	enc.subscribe(viewer)
	defer enc.unsubscribe(viewer)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := starts
		mu.Unlock()
		if n >= 2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	n := starts
	mu.Unlock()
	t.Fatalf("the encoder started %d times, it was not started again", n)
}

// The encoder gives up after a few quick deaths, and the viewer is closed
// with it: a socket that stays open with no frames is a screen that stays
// black.
func TestRedroidH264EncoderGivesUpAndClosesTheViewer(t *testing.T) {
	svc, _ := newRedroidH264Service(t)
	svc.RunHostStream = func(ctx context.Context, name string, args []string) (*HostStream, error) {
		return &HostStream{
			Stdin:  nopWriteCloser{io.Discard},
			Stdout: io.NopCloser(bytes.NewReader(nil)),
			Stderr: strings.NewReader("the encoder died"),
			Wait:   func() error { return errors.New("exit status 1") },
		}, nil
	}
	view := svc.redroidDisplays[redroidDisplayKey("t1", "u1::desk::bot_b1")]
	enc := svc.redroidH264EncoderFor(view, "giveup")
	viewer := &redroidH264Viewer{enc: enc}
	viewer.cond = sync.NewCond(&viewer.mu)
	enc.subscribe(viewer)
	defer enc.unsubscribe(viewer)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := viewer.next(); !ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the viewer was left waiting for a frame that never came")
}

// The published URL carries the tunnel shape the Hub handoff proxy
// expects, and the credential the proxy hands back.
func TestRedroidH264URLUsesTheTunnelShape(t *testing.T) {
	svc := &Service{h264Key: "desktopd-key"}
	svc.PublicURL = "https://desktop.example.com"
	userKey, err := desktop.UserKey("t1", "u1::desk::bot_b1")
	if err != nil {
		t.Fatal(err)
	}
	url, err := svc.redroidH264URL(userKey)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(url, "/v1/desktops/tunnel/"+userKey+"/h264/h264.html") {
		t.Fatalf("url %q", url)
	}
	if !strings.Contains(url, "desktop:"+svc.redroidH264Token(userKey)+"@") {
		t.Fatalf("url %q carries no credential", url)
	}
}

// A wheel is player notches, not device pixels. The finger moves against
// the wheel, from the coordinates on the event, and stays on the picture.
// No prior press is required, and a horizontal wheel is a horizontal swipe.
func TestRedroidH264WheelBecomesADeviceSwipe(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{{T: "wheel", X: ptr(0.5), Y: ptr(0.25), DY: 1}})

	got := injected()
	if len(got) != 1 {
		t.Fatalf("injections %d, want 1: %#v", len(got), got)
	}
	// 0.5*(1080-1) and 0.25*(2400-1), rounded. One notch is a fifth of the
	// edge. dy > 0 moves the finger up, so the content moves up and reveals
	// what is below.
	if got[0]["action"] != "swipe" || got[0]["duration_ms"] != float64(redroidH264WheelSwipeMS) ||
		got[0]["x1"] != float64(540) || got[0]["y1"] != float64(600) ||
		got[0]["x2"] != float64(540) || got[0]["y2"] != float64(600-480) {
		t.Fatalf("down wheel %#v", got[0])
	}

	viewer.handleInput([]redroidH264Pointer{{T: "wheel", X: ptr(0.5), Y: ptr(0.25), DX: -2}})
	got = injected()
	if len(got) != 2 {
		t.Fatalf("injections %d, want 2: %#v", len(got), got)
	}
	// A negative dx moves the finger right. Two notches of a 1080 edge.
	if got[1]["x1"] != float64(540) || got[1]["x2"] != float64(540+2*216) || got[1]["y1"] != float64(600) || got[1]["y2"] != float64(600) {
		t.Fatalf("left wheel %#v", got[1])
	}
}

// A wheel at the edge must not leave the picture, and a zero wheel is not
// a swipe. The last press is only the fallback when the event has no point.
func TestRedroidH264WheelClampsAndFallsBack(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.02), DY: -8},
		{T: "wheel"},
	})
	got := injected()
	if len(got) != 1 {
		t.Fatalf("zero wheel was injected: %#v", got)
	}
	// dy < 0 moves the finger down. Eight notches from y=48 run off the
	// picture, so the end stays on the last row.
	if got[0]["y2"] != float64(2399) || got[0]["y1"] != float64(48) {
		t.Fatalf("edge wheel left the picture: %#v", got[0])
	}

	viewer.pointer = [2]int{100, 200}
	viewer.pointerSet = true
	viewer.handleInput([]redroidH264Pointer{{T: "wheel", DY: 1}})
	got = injected()
	// The remembered press is above one notch, so the end stays on the
	// first row instead of leaving the picture.
	if len(got) != 2 || got[1]["x1"] != float64(100) || got[1]["y1"] != float64(200) || got[1]["y2"] != float64(0) {
		t.Fatalf("pointer fallback %#v", got)
	}
}

// A diagonal wheel moves both axes, a wheel with no coordinates and no
// prior press starts at the middle, and a wheel with no device size is
// still a swipe past the tap slop. A fractional notch is not a swipe.
func TestRedroidH264WheelCoversTheOtherStarts(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.25), DX: 1.9, DY: -0.4},
		{T: "wheel", DX: 1, DY: 1},
		{T: "wheel", DY: 0.9},
	})
	got := injected()
	if len(got) != 2 {
		t.Fatalf("injections %d, want 2: %#v", len(got), got)
	}
	// 1.9 truncates to one notch left (finger left). -0.4 is not a notch,
	// so the vertical end stays put.
	if got[0]["x1"] != float64(540) || got[0]["x2"] != float64(540-216) ||
		got[0]["y1"] != float64(600) || got[0]["y2"] != float64(600) {
		t.Fatalf("diagonal wheel %#v", got[0])
	}
	// No point and no press: the finger starts in the middle and moves
	// against both notches.
	if got[1]["x1"] != float64(540) || got[1]["y1"] != float64(1200) ||
		got[1]["x2"] != float64(540-216) || got[1]["y2"] != float64(1200-480) {
		t.Fatalf("center fallback %#v", got[1])
	}

	bare, bareGot := newWheelViewer(0, 0)
	bare.handleInput([]redroidH264Pointer{{T: "wheel", DY: 1}})
	got = bareGot()
	if len(got) != 1 || got[0]["action"] != "swipe" ||
		got[0]["x1"] != float64(0) || got[0]["y1"] != float64(0) ||
		got[0]["x2"] != float64(0) || got[0]["y2"] != float64(-(redroidH264TapSlop*4)) ||
		got[0]["duration_ms"] != float64(redroidH264WheelSwipeMS) {
		t.Fatalf("missing size %#v", got)
	}
}


func newWheelViewer(width, height int) (*redroidH264Viewer, func() []map[string]any) {
	var mu sync.Mutex
	var got []map[string]any
	viewer := &redroidH264Viewer{enc: &redroidH264Encoder{
		view: redroidDisplay{Width: width, Height: height, ADBPort: 5555, ADBReady: true},
		svc: &Service{RunHost: func(context.Context, ...string) (string, error) {
			return "", nil
		}},
	}}
	viewer.inject = func(request map[string]any) {
		mu.Lock()
		got = append(got, request)
		mu.Unlock()
	}
	return viewer, func() []map[string]any {
		awaitWheel(viewer)
		mu.Lock()
		defer mu.Unlock()
		out := append([]map[string]any(nil), got...)
		return out
	}
}

// awaitWheel waits until every swipe the reader accepted has finished.
// A zero-length gesture still counts: the goroutine ran it and moved on.
// A hang is left for the test timeout rather than a panic in the helper.
func awaitWheel(viewer *redroidH264Viewer) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		viewer.wheelMu.Lock()
		gen, done := viewer.wheelGen, viewer.wheelDoneN
		pending := viewer.wheelNext != nil
		viewer.wheelMu.Unlock()
		if gen == done && !pending {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func ptr(v float64) *float64 { return &v }

// JSON 0 is a real top-left coordinate. Omitting x and y is the missing
// case and still falls back. A lone x is not a pair, so it falls back too.
func TestRedroidH264WheelOriginIsNotMissing(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.pointer = [2]int{400, 800}
	viewer.pointerSet = true
	var events []redroidH264Pointer
	raw := `[
		{"t":"wheel","x":0,"y":0,"dy":-1},
		{"t":"wheel","dy":1},
		{"t":"wheel","x":0,"dy":1}
	]`
	if err := json.Unmarshal([]byte(raw), &events); err != nil {
		t.Fatal(err)
	}
	viewer.handleInput(events)
	got := injected()
	if len(got) != 3 {
		t.Fatalf("injections %d, want 3: %#v", len(got), got)
	}
	// Present (0, 0) maps to the first device pixel, not the last press.
	// dy < 0 moves the finger down; a positive dy here would clamp to a
	// zero-length swipe because the finger is already on the top edge.
	if got[0]["x1"] != float64(0) || got[0]["y1"] != float64(0) || got[0]["x2"] != float64(0) || got[0]["y2"] != float64(480) {
		t.Fatalf("origin wheel used a fallback: %#v", got[0])
	}
	// No x/y, and x without y, both keep the remembered press.
	if got[1]["x1"] != float64(400) || got[1]["y1"] != float64(800) || got[1]["y2"] != float64(800-480) {
		t.Fatalf("omitted point did not fall back: %#v", got[1])
	}
	if got[2]["x1"] != float64(400) || got[2]["y1"] != float64(800) || got[2]["y2"] != float64(800-480) {
		t.Fatalf("half pair did not fall back: %#v", got[2])
	}
}

// A non-finite or enormous notch count is not a swipe. The next finite
// notch still scrolls, so one bad event cannot stick the viewer.
func TestRedroidH264WheelDropsExtremeDeltas(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: math.NaN()},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DX: math.Inf(1)},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1e7},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
	})
	got := injected()
	if len(got) != 1 {
		t.Fatalf("extreme deltas were injected: %#v", got)
	}
	// The surviving notch is a downward wheel: the finger moves up.
	if got[0]["y1"] != float64(1200) || got[0]["y2"] != float64(1200-480) {
		t.Fatalf("finite notch after extremes %#v", got[0])
	}
	if wheelNotches(math.NaN()) != 0 || wheelNotches(math.Inf(-1)) != 0 || wheelNotches(1e7) != 0 {
		t.Fatal("wheelNotches kept a non-finite or enormous amount")
	}
	if wheelNotches(9) != 8 || wheelNotches(-9) != -8 || wheelNotches(0.9) != 0 {
		t.Fatal("wheelNotches cap or truncation changed")
	}

	// A finite notch count with a non-finite point is not a swipe either.
	// int(NaN) is the minimum int, so an unguarded map would leave the picture.
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(math.NaN()), Y: ptr(0.5), DY: 1},
		{T: "wheel", X: ptr(0.5), Y: ptr(math.Inf(1)), DY: 1},
	})
	if got = injected(); len(got) != 1 {
		t.Fatalf("non-finite point was injected: %#v", got)
	}
	if got := viewer.devicePoint(math.NaN(), 0.5); got != [2]int{} {
		t.Fatalf("devicePoint kept NaN: %#v", got)
	}
}

// A wheel swipe must not hold the socket read, and a second wheel that
// arrives while the finger is still travelling replaces the pending one
// instead of starting another adb process.
func TestRedroidH264WheelDoesNotBlockTheReadOrStackSwipes(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var got []map[string]any
	viewer.inject = func(request map[string]any) {
		mu.Lock()
		got = append(got, request)
		n := len(got)
		mu.Unlock()
		if n == 1 {
			close(started)
			<-release
		}
	}

	done := make(chan struct{})
	go func() {
		viewer.handleInput([]redroidH264Pointer{{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1}})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wheel held the caller while adb was still travelling")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("wheel swipe never started")
	}

	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 2},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 3},
	})
	viewer.wheelMu.Lock()
	pending := viewer.wheelNext
	if len(viewer.wheelRest) > 0 {
		pending = viewer.wheelRest[len(viewer.wheelRest)-1]
	}
	viewer.wheelMu.Unlock()
	if pending == nil || pending.dy != 5 {
		t.Fatalf("newest wheel was not the pending job: %#v", pending)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		viewer.wheelMu.Lock()
		still := viewer.wheelNext != nil
		viewer.wheelMu.Unlock()
		if n == 2 && !still {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stacked or dropped swipe: got %d pending %v", n, still)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if got[0]["duration_ms"] != float64(80) || got[1]["duration_ms"] != float64(80) {
		t.Fatalf("wheel duration %#v %#v", got[0], got[1])
	}
	// dy 2 and dy 3 fold into one pending job at the same point. Each
	// swipe starts at the event, so five notches from the middle stay
	// on the first row instead of stacking a second adb process.
	if got[1]["y1"] != float64(1200) || got[1]["y2"] != float64(0) {
		t.Fatalf("newest notch was not the second swipe: %#v", got[1])
	}
	if len(got) != 2 {
		t.Fatalf("swipes %d, want the in-flight one and the newest: %#v", len(got), got)
	}
}

// Two wheels at the same point that arrive before the finger starts are
// one swipe. A wheel at another point waits, then starts at its own
// event, so a burst does not walk the finger into the edge and stall.
func TestRedroidH264WheelFoldsSamePointAndKeepsTheNextStart(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.25), DY: 1},
	})
	got := injected()
	if len(got) != 2 {
		t.Fatalf("injections %d, want 2: %#v", len(got), got)
	}
	if got[0]["y1"] != float64(1200) || got[0]["y2"] != float64(1200-2*480) {
		t.Fatalf("same point was not one swipe: %#v", got[0])
	}
	if got[1]["y1"] != float64(600) || got[1]["y2"] != float64(600-480) {
		t.Fatalf("other point reused the previous finger: %#v", got[1])
	}
}

// Folding a burst at one point must not walk past the per-swipe cap.
// Each event is already at most eight notches; the sum is a new amount
// and has to go through the same cap, or one finger flings to the edge.
func TestRedroidH264WheelFoldStaysInsideTheNotchCap(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 8},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 8},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DX: -8},
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DX: -8},
	})
	got := injected()
	if len(got) != 1 {
		t.Fatalf("injections %d, want 1: %#v", len(got), got)
	}
	// Eight notches, not sixteen. From the middle that is 8*480 up and
	// 8*216 right, then clamped to the picture.
	if got[0]["y1"] != float64(1200) || got[0]["y2"] != float64(0) ||
		got[0]["x1"] != float64(540) || got[0]["x2"] != float64(1079) {
		t.Fatalf("folded burst left the cap: %#v", got[0])
	}
}

// A coast that changes point on every event must not grow the waiting
// queue without bound. Eight different points may wait behind the finger
// already in adb; the next one replaces the last, so the device is not
// still injecting a second after the finger stopped.
func TestRedroidH264WheelCoastDoesNotGrowTheQueue(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	started := make(chan struct{})
	release := make(chan struct{})
	viewer.inject = func(map[string]any) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}
	go viewer.handleInput([]redroidH264Pointer{{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1}})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("wheel swipe never started")
	}
	for i := 0; i < 40; i++ {
		viewer.handleInput([]redroidH264Pointer{{T: "wheel", X: ptr(0.1), Y: ptr(float64(i + 1)), DY: 1}})
	}
	viewer.wheelMu.Lock()
	n := len(viewer.wheelRest)
	var lastY float64
	if n > 0 && viewer.wheelRest[n-1].y != nil {
		lastY = *viewer.wheelRest[n-1].y
	}
	viewer.wheelMu.Unlock()
	if n != redroidH264WheelQueueCap {
		t.Fatalf("waiting swipes %d, want %d", n, redroidH264WheelQueueCap)
	}
	if lastY != 40 {
		t.Fatalf("newest coast point was dropped: %v", lastY)
	}
	close(release)
	viewer.stopWheel()
}

// An adb shell that ignores a cancelled context must not keep the wheel
// loop. The next notch starts when the wait ends, not when that shell
// finally returns.
func TestRedroidH264WheelStuckADBDoesNotBlockTheNextSwipe(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	viewer.enc.key = "bot"
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	viewer.enc.svc = &Service{RunHost: func(ctx context.Context, args ...string) (string, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "", errors.New("adb hung")
	}}
	viewer.inject = nil
	prev := redroidH264InputTimeout
	redroidH264InputTimeout = 40 * time.Millisecond
	t.Cleanup(func() {
		redroidH264InputTimeout = prev
		close(release)
		viewer.stopWheel()
	})

	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
	})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("stuck adb never started")
	}
	// The first finger is still inside adb. A second point must not wait
	// for that shell: the loop has already given the finger up.
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.2), Y: ptr(0.2), DY: 1},
	})
	deadline := time.Now().Add(time.Second)
	for {
		viewer.wheelMu.Lock()
		done := viewer.wheelDoneN
		viewer.wheelMu.Unlock()
		if done >= 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("finished swipes %d, want 2 while the first adb is still hung", done)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Closing the viewer drops a wheel that has not started. The finger already
// inside adb is left to finish; the one waiting behind it is not a swipe
// on a socket that is gone.
func TestRedroidH264WheelCloseDropsTheQueuedSwipe(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var got []map[string]any
	viewer.inject = func(request map[string]any) {
		mu.Lock()
		got = append(got, request)
		n := len(got)
		mu.Unlock()
		if n == 1 {
			close(started)
			<-release
		}
	}
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
		{T: "wheel", X: ptr(0.25), Y: ptr(0.25), DY: 1},
	})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("wheel swipe never started")
	}
	// stopWheel waits for the finger already inside adb. Release that
	// finger only after the queue has been dropped, or the test and the
	// closer wait on each other.
	stopped := make(chan struct{})
	go func() {
		viewer.stopWheel()
		close(stopped)
	}()
	deadline := time.Now().Add(time.Second)
	for {
		viewer.wheelMu.Lock()
		dropped := viewer.wheelClosed && viewer.wheelNext == nil && len(viewer.wheelRest) == 0
		viewer.wheelMu.Unlock()
		if dropped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("close did not drop the queued swipe")
		}
		time.Sleep(5 * time.Millisecond)
	}
	viewer.handleInput([]redroidH264Pointer{{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1}})
	close(release)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("wheel goroutine did not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("queued swipe ran after close: %#v", got)
	}
}

// A job the loop has already taken, but has not handed to adb, is the
// same class as one still sitting in the queue: the socket is gone, so
// the finger must not start. The hold pauses that window.
func TestRedroidH264WheelCloseDropsATakenSwipe(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	hold := make(chan struct{})
	viewer.wheelHold = hold
	var mu sync.Mutex
	var got []map[string]any
	viewer.inject = func(request map[string]any) {
		mu.Lock()
		got = append(got, request)
		mu.Unlock()
	}
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
	})
	deadline := time.Now().Add(time.Second)
	for {
		viewer.wheelMu.Lock()
		taken := viewer.wheelBusy && viewer.wheelNext != nil
		viewer.wheelMu.Unlock()
		if taken {
			break
		}
		if time.Now().After(deadline) {
			close(hold)
			t.Fatal("wheel loop never took the swipe")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stopped := make(chan struct{})
	go func() {
		viewer.stopWheel()
		close(stopped)
	}()
	// stopWheel waits for the loop. The loop is sitting on the hold, and
	// also wakes when the stop channel closes, so releasing the hold must
	// not be what unblocks the closer.
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		close(hold)
		t.Fatal("wheel goroutine did not stop while the taken swipe was held")
	}
	close(hold)
	select {
	case <-viewer.wheelDone:
	case <-time.After(2 * time.Second):
		t.Fatal("wheel goroutine did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 0 {
		t.Fatalf("taken swipe started after close: %#v", got)
	}
}

// A press and a release are the same injection path as a wheel. android
// input only accepts a JSON number, so an int coordinate is rejected
// before adb starts and the tap or drag never reaches the picture.
func TestRedroidH264PointerReleaseUsesJSONNumbers(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	viewer.handleInput([]redroidH264Pointer{
		{T: "down", X: ptr(0.5), Y: ptr(0.5)},
		{T: "up", X: ptr(0.5), Y: ptr(0.5)},
	})
	got := injected()
	if len(got) != 1 || got[0]["action"] != "tap" ||
		got[0]["x"] != float64(540) || got[0]["y"] != float64(1200) {
		t.Fatalf("tap %#v", got)
	}
	_, xOK := got[0]["x"].(float64)
	_, yOK := got[0]["y"].(float64)
	if !xOK || !yOK {
		t.Fatalf("tap coordinates are not JSON numbers: %#v", got[0])
	}

	viewer.handleInput([]redroidH264Pointer{
		{T: "down", X: ptr(0.1), Y: ptr(0.1)},
		{T: "up", X: ptr(0.9), Y: ptr(0.9)},
	})
	got = injected()
	if len(got) != 2 || got[1]["action"] != "swipe" ||
		got[1]["x1"] != float64(108) || got[1]["y1"] != float64(240) ||
		got[1]["x2"] != float64(971) || got[1]["y2"] != float64(2159) ||
		got[1]["duration_ms"] != float64(300) {
		t.Fatalf("drag %#v", got)
	}
	for _, key := range []string{"x1", "y1", "x2", "y2", "duration_ms"} {
		if _, ok := got[1][key].(float64); !ok {
			t.Fatalf("drag %s is not a JSON number: %#v", key, got[1])
		}
	}
}

// A failed or timed-out adb call is one finger, not the end of the wheel.
// The next notch still starts, and a burst of the same failure is one log
// line: a dead device must not fill the log once per event.
func TestRedroidH264WheelADBFailureDoesNotStallTheNextSwipe(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	viewer.enc.key = "bot"
	viewer.enc.svc = &Service{RunHost: func(context.Context, ...string) (string, error) {
		return "", errors.New("adb: device offline")
	}}
	viewer.inject = nil
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
		{T: "wheel", X: ptr(0.25), Y: ptr(0.25), DY: 1},
	})
	awaitWheel(viewer)
	viewer.wheelMu.Lock()
	done := viewer.wheelDoneN
	viewer.wheelMu.Unlock()
	if done != 2 {
		t.Fatalf("finished swipes %d, want 2 after an adb failure", done)
	}
	if n := strings.Count(logs.String(), "input failed"); n != 1 {
		t.Fatalf("adb failure lines %d, want 1: %s", n, logs.String())
	}

	// The timeout is checked before adb starts. A runner that would sit
	// forever must not be called, or the next finger waits with it.
	called := make(chan struct{}, 1)
	viewer.enc.svc = &Service{RunHost: func(ctx context.Context, args ...string) (string, error) {
		select {
		case called <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := viewer.enc.svc.redroidH264Inject(ctx, viewer.enc.view, map[string]any{
		"action": "swipe", "x1": 1, "y1": 1, "x2": 2, "y2": 2, "duration_ms": 80,
	}); err == nil {
		t.Fatal("a cancelled inject started adb")
	}
	select {
	case <-called:
		t.Fatal("a cancelled inject called adb")
	default:
	}
	viewer.stopWheel()
}

// A control message that is not JSON, and a frame that is not text, are
// dropped. The next real input still scrolls, and neither failure prints
// more than once.
func TestRedroidH264BadControlDoesNotStopTheRead(t *testing.T) {
	viewer, injected := newWheelViewer(1080, 2400)
	conn := &scriptH264Conn{reads: []scriptH264Read{
		{kind: websocket.TextMessage, data: []byte("{")},
		{kind: websocket.BinaryMessage, data: []byte{0x00}},
		{kind: websocket.TextMessage, data: []byte("not-json")},
		{kind: websocket.TextMessage, data: []byte(`{"type":"input","events":[{"t":"wheel","x":0.5,"y":0.5,"dy":1}]}`)},
	}}
	viewer.conn = conn
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	viewer.readLoop()
	got := injected()
	if len(got) != 1 || got[0]["action"] != "swipe" {
		t.Fatalf("good wheel after bad payloads: %#v", got)
	}
	text := logs.String()
	if strings.Count(text, "not JSON") != 1 || strings.Count(text, "not text") != 1 {
		t.Fatalf("control failure lines: %s", text)
	}
	viewer.stopWheel()
}

// scriptH264Read is one message a test socket returns.
type scriptH264Read struct {
	kind int
	data []byte
	err  error
}

// scriptH264Conn is a viewer socket with a fixed read script. The write
// side records the error the send loop should treat as a dead viewer.
type scriptH264Conn struct {
	reads []scriptH264Read
	at    int
	write error
}

func (c *scriptH264Conn) ReadMessage() (int, []byte, error) {
	if c.at >= len(c.reads) {
		return 0, nil, io.EOF
	}
	read := c.reads[c.at]
	c.at++
	return read.kind, read.data, read.err
}

func (c *scriptH264Conn) WriteMessage(int, []byte) error { return c.write }

func (c *scriptH264Conn) SetWriteDeadline(time.Time) error { return nil }

func (c *scriptH264Conn) Close() error { return nil }

// A write that fails ends the picture loop and is logged once. The next
// queued frame is not another attempt on a socket that already refused.
func TestRedroidH264WriteFailureEndsTheSend(t *testing.T) {
	viewer := &redroidH264Viewer{
		conn: &scriptH264Conn{write: errors.New("broken pipe")},
		enc:  &redroidH264Encoder{view: redroidDisplay{Width: 1080, Height: 2400}},
	}
	viewer.cond = sync.NewCond(&viewer.mu)
	viewer.push(redroidH264Frame{Seq: 1, Key: true, Data: []byte{0x00, 0x00, 0x00, 0x01, 0x65}})
	viewer.push(redroidH264Frame{Seq: 2, Data: []byte{0x00, 0x00, 0x00, 0x01, 0x41}})
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	done := make(chan struct{})
	go func() {
		viewer.sendLoop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("send loop stayed up after a write failure")
	}
	if n := strings.Count(logs.String(), "write failed"); n != 1 {
		t.Fatalf("write failure lines %d, want 1: %s", n, logs.String())
	}
}

// The socket loop and the encoder can both decide the picture is over.
// Both used to stop the wheel goroutine, and the second close of its stop
// channel panicked. One of them owns the wait; the other returns.
func TestRedroidH264WheelCloseFromBothSides(t *testing.T) {
	viewer, _ := newWheelViewer(1080, 2400)
	viewer.cond = sync.NewCond(&viewer.mu)
	viewer.handleInput([]redroidH264Pointer{
		{T: "wheel", X: ptr(0.5), Y: ptr(0.5), DY: 1},
	})
	deadline := time.Now().Add(time.Second)
	for {
		viewer.wheelMu.Lock()
		started := viewer.wheelStop != nil
		viewer.wheelMu.Unlock()
		if started {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("wheel loop never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				viewer.close()
			} else {
				viewer.encoderGone()
			}
		}(i)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("double close did not finish")
	}
	viewer.wheelMu.Lock()
	closed := viewer.wheelClosed
	viewer.wheelMu.Unlock()
	if !closed {
		t.Fatal("double close left the wheel loop running")
	}
}

// A swipe that ignores a cancelled context must not keep the device. The
// frame poll and the next finger share that serial. Waiting for the hung
// shell to notice the cancel is the stall this path exists to avoid.
func TestRedroidH264InjectTimeoutReleasesTheDevice(t *testing.T) {
	svc := &Service{RunHost: func(ctx context.Context, args ...string) (string, error) {
		<-ctx.Done()
		time.Sleep(time.Second)
		return "", ctx.Err()
	}}
	view := redroidDisplay{Width: 1080, Height: 2400, ADBPort: 5555, ADBReady: true, Serial: "127.0.0.1:5555"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := svc.redroidH264Inject(ctx, view, map[string]any{
		"action": "swipe", "x1": 1.0, "y1": 1.0, "x2": 2.0, "y2": 2.0, "duration_ms": 80.0,
	}); err == nil {
		t.Fatal("a timed-out inject returned success")
	}
	if waited := time.Since(started); waited > 400*time.Millisecond {
		t.Fatalf("timed-out inject held the device for %s", waited)
	}
	next, nextCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer nextCancel()
	got, err := svc.lockADBSerial(next, view.Serial)
	if err != nil {
		t.Fatalf("device stayed locked after the timed-out inject: %v", err)
	}
	got()
}
