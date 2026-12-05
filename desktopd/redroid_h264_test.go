package desktopd

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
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
