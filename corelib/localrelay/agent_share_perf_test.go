package localrelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestOpenOnWithPayloadPipeliningSmallAndLarge(t *testing.T) {
	cHub, cGUI := net.Pipe()
	defer cHub.Close()
	defer cGUI.Close()

	var loadCalls atomic.Int32
	agent := &Agent{
		Load: func() Settings {
			loadCalls.Add(1)
			return DefaultSettings(t.TempDir())
		},
		AgentShare: func(_ context.Context, req Request, stream net.Conn) error {
			got := make([]byte, req.Size)
			if _, err := io.ReadFull(stream, got); err != nil {
				return err
			}
			_, err := stream.Write(got)
			return err
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	broker := &Broker{OpenTimeout: 5 * time.Second}
	go func() { _ = broker.Attach(ctx, UserKey("t1", "u1"), "m1", cHub) }()
	go func() { _ = agent.ServeGUI(ctx, cGUI) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if online, _, _ := broker.Online(UserKey("t1", "u1")); online {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Small payload (<= 512 KiB): inline single-write 0-RTT pipelining.
	smallPayload := bytes.Repeat([]byte("hello-agent-share-"), 200)
	st1, resp1, err := broker.OpenOnWithPayload(ctx, UserKey("t1", "u1"), "m1", Request{
		Op:       OpAgentShareChat,
		ShareID:  "as_small",
		Size:     int64(len(smallPayload)),
		Encoding: "gzip",
	}, smallPayload)
	if err != nil || !resp1.OK {
		t.Fatalf("small OpenOnWithPayload failed: resp=%+v err=%v", resp1, err)
	}
	echo1, err := io.ReadAll(st1)
	_ = st1.Close()
	if err != nil || !bytes.Equal(echo1, smallPayload) {
		t.Fatalf("small echo mismatch: len=%d err=%v", len(echo1), err)
	}

	// Large payload (> 512 KiB): concurrent pipelined write without deadlock.
	largePayload := bytes.Repeat([]byte("0123456789abcdef"), 45*1024) // 720 KiB
	st2, resp2, err := broker.OpenOnWithPayload(ctx, UserKey("t1", "u1"), "m1", Request{
		Op:      OpAgentShareChat,
		ShareID: "as_large",
		Size:    int64(len(largePayload)),
	}, largePayload)
	if err != nil || !resp2.OK {
		t.Fatalf("large OpenOnWithPayload failed: resp=%+v err=%v", resp2, err)
	}
	echo2, err := io.ReadAll(st2)
	_ = st2.Close()
	if err != nil || !bytes.Equal(echo2, largePayload) {
		t.Fatalf("large echo mismatch: len=%d want=%d err=%v", len(echo2), len(largePayload), err)
	}

	// Fast-path guarantee: OpAgentShareChat must never invoke Agent.Load().
	if n := loadCalls.Load(); n != 0 {
		t.Fatalf("expected OpAgentShareChat to skip Agent.Load(), got %d calls", n)
	}
}

func TestOpenOnWithPayloadEarlyRejectionDoesNotDeadlock(t *testing.T) {
	cHub, cGUI := net.Pipe()
	defer cHub.Close()
	defer cGUI.Close()

	// AgentShare is nil -> Agent rejects OpAgentShareChat immediately with CodeDisabled.
	agent := &Agent{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	broker := &Broker{OpenTimeout: 3 * time.Second}
	go func() { _ = broker.Attach(ctx, UserKey("t1", "u2"), "m1", cHub) }()
	go func() { _ = agent.ServeGUI(ctx, cGUI) }()

	for {
		if online, _, _ := broker.Online(UserKey("t1", "u2")); online {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("broker never came online")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Send > 1 MiB (exceeds yamux stream window) to ensure concurrent writer unblocks cleanly on early rejection.
	hugePayload := bytes.Repeat([]byte("A"), 1500*1024)
	_, _, err := broker.OpenOnWithPayload(ctx, UserKey("t1", "u2"), "m1", Request{
		Op:      OpAgentShareChat,
		ShareID: "as_disabled",
		Size:    int64(len(hugePayload)),
	}, hugePayload)
	if err == nil || CodeOf(err) != CodeDisabled {
		t.Fatalf("expected CodeDisabled without deadlock, got err=%v", err)
	}
}

func TestWSConnCoalescesYamuxDataFrames(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	frameCountCh := make(chan int, 1)
	receivedCh := make(chan []byte, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		frames := 0
		var all []byte
		for {
			mt, msg, err := ws.ReadMessage()
			if err != nil {
				break
			}
			if mt == websocket.BinaryMessage {
				frames++
				all = append(all, msg...)
				if len(all) >= 12+100 {
					break
				}
			}
		}
		frameCountCh <- frames
		receivedCh <- all
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	conn := NewWSConn(ws)
	defer conn.Close()

	// Simulate yamux.Session.sendLoop writing 12-byte DATA header then 100-byte payload.
	var hdr [12]byte
	hdr[0] = 0 // version 0
	hdr[1] = 0 // typeData
	binary.BigEndian.PutUint16(hdr[2:4], 0)
	binary.BigEndian.PutUint32(hdr[4:8], 1)
	binary.BigEndian.PutUint32(hdr[8:12], 100)
	payload := bytes.Repeat([]byte("x"), 100)

	if n, err := conn.Write(hdr[:]); err != nil || n != 12 {
		t.Fatalf("write hdr: n=%d err=%v", n, err)
	}
	if n, err := conn.Write(payload); err != nil || n != 100 {
		t.Fatalf("write payload: n=%d err=%v", n, err)
	}

	frames := <-frameCountCh
	got := <-receivedCh
	if frames != 1 {
		t.Fatalf("expected 1 coalesced WebSocket binary frame, got %d", frames)
	}
	want := append(hdr[:], payload...)
	if !bytes.Equal(got, want) {
		t.Fatalf("coalesced frame payload mismatch: got %d bytes want %d", len(got), len(want))
	}

	// Non-DATA / invalid-streamID 12-byte write must flush immediately (never buffered).
	srv2Done := make(chan []byte, 1)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_, msg, err := ws.ReadMessage()
		if err == nil {
			srv2Done <- msg
		}
	}))
	defer srv2.Close()
	ws2, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv2.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial ws2: %v", err)
	}
	conn2 := NewWSConn(ws2)
	defer conn2.Close()
	var ctrl [12]byte
	ctrl[0] = 0
	ctrl[1] = 0
	binary.BigEndian.PutUint16(ctrl[2:4], 0)
	binary.BigEndian.PutUint32(ctrl[4:8], 0) // streamID=0 is not a yamux DATA stream
	binary.BigEndian.PutUint32(ctrl[8:12], 42)
	if n, err := conn2.Write(ctrl[:]); err != nil || n != 12 {
		t.Fatalf("write ctrl: n=%d err=%v", n, err)
	}
	select {
	case got2 := <-srv2Done:
		if !bytes.Equal(got2, ctrl[:]) {
			t.Fatalf("ctrl frame mismatch: got %x want %x", got2, ctrl[:])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("non-DATA 12-byte write was unexpectedly buffered instead of flushed immediately")
	}
}
