package localrelay

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

// LinkPath is the GUI's WebSocket on Hub.
const LinkPath = "/api/v1/bots/relay/link"

// yamuxHeaderSize is the fixed 12-byte yamux v0 frame header length.
const yamuxHeaderSize = 12

// wsCoalesceBufLimit caps the reusable single-frame scratch buffer used to
// merge a yamux DATA header with its body into one WebSocket binary message.
// Larger payloads still merge into one binary message via ws.NextWriter.
const wsCoalesceBufLimit = 64 << 10

// WSConn adapts a WebSocket to a byte stream (binary messages) for yamux.
//
// yamux.Session.sendLoop writes each DATA frame as two separate conn.Write
// calls: first the 12-byte yamux header (version=0, type=0, length>0), then
// the payload bytes. Coalescing that 12-byte header with its immediately
// following payload into a single WebSocket binary message cuts WS frames,
// TLS records, and write syscalls in half while staying 100% wire-compatible
// with peers whose WSConn reads a continuous byte stream across messages.
type WSConn struct {
	ws   *websocket.Conn
	rmu  sync.Mutex
	wmu  sync.Mutex
	cur  io.Reader
	once sync.Once

	hasPendingHdr bool
	pendingHdr    [yamuxHeaderSize]byte
	pendingLen    uint32
	writeBuf      []byte
}

// NewWSConn wraps ws and disables Nagle's algorithm on the underlying TCP
// socket when reachable so small streaming tokens are not delayed.
func NewWSConn(ws *websocket.Conn) *WSConn {
	enableTCPNoDelay(ws.UnderlyingConn())
	return &WSConn{ws: ws}
}

func enableTCPNoDelay(conn net.Conn) {
	for conn != nil {
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			return
		}
		type netConner interface{ NetConn() net.Conn }
		if nc, ok := conn.(netConner); ok {
			next := nc.NetConn()
			if next == conn {
				return
			}
			conn = next
			continue
		}
		return
	}
}

func (c *WSConn) Read(b []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	for {
		if c.cur == nil {
			kind, r, err := c.ws.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				continue
			}
			c.cur = r
		}
		n, err := c.cur.Read(b)
		if errors.Is(err, io.EOF) {
			c.cur = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (c *WSConn) Write(b []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.hasPendingHdr {
		c.hasPendingHdr = false
		if uint32(len(b)) == c.pendingLen {
			total := yamuxHeaderSize + len(b)
			if total <= wsCoalesceBufLimit {
				if cap(c.writeBuf) < total {
					c.writeBuf = make([]byte, total)
				}
				buf := c.writeBuf[:total]
				copy(buf[:yamuxHeaderSize], c.pendingHdr[:])
				copy(buf[yamuxHeaderSize:], b)
				if err := c.ws.WriteMessage(websocket.BinaryMessage, buf); err != nil {
					return 0, err
				}
				return len(b), nil
			}
			w, err := c.ws.NextWriter(websocket.BinaryMessage)
			if err != nil {
				return 0, err
			}
			if _, err := w.Write(c.pendingHdr[:]); err != nil {
				_ = w.Close()
				return 0, err
			}
			if _, err := w.Write(b); err != nil {
				_ = w.Close()
				return 0, err
			}
			if err := w.Close(); err != nil {
				return 0, err
			}
			return len(b), nil
		}
		// Defensive fallback: flush the buffered header separately before b.
		if err := c.ws.WriteMessage(websocket.BinaryMessage, c.pendingHdr[:]); err != nil {
			return 0, err
		}
	}
	// Detect yamux v0 DATA frame header (version=0, type=0, flags<=0x0f, streamID>0, length>0)
	// so it coalesces with the payload write that yamux emits immediately after.
	if len(b) == yamuxHeaderSize && b[0] == 0 && b[1] == 0 {
		flags := binary.BigEndian.Uint16(b[2:4])
		streamID := binary.BigEndian.Uint32(b[4:8])
		dataLen := binary.BigEndian.Uint32(b[8:12])
		if flags <= 0x0f && streamID > 0 && dataLen > 0 {
			copy(c.pendingHdr[:], b)
			c.pendingLen = dataLen
			c.hasPendingHdr = true
			return yamuxHeaderSize, nil
		}
	}
	if err := c.ws.WriteMessage(websocket.BinaryMessage, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *WSConn) Close() error {
	var err error
	c.once.Do(func() {
		c.wmu.Lock()
		c.hasPendingHdr = false
		_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		c.wmu.Unlock()
		err = c.ws.Close()
	})
	return err
}

func (c *WSConn) LocalAddr() net.Addr  { return c.ws.LocalAddr() }
func (c *WSConn) RemoteAddr() net.Addr { return c.ws.RemoteAddr() }
func (c *WSConn) SetDeadline(t time.Time) error {
	_ = c.ws.SetReadDeadline(t)
	return c.ws.SetWriteDeadline(t)
}
func (c *WSConn) SetReadDeadline(t time.Time) error  { return c.ws.SetReadDeadline(t) }
func (c *WSConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }

// YamuxConfig is shared by both ends. Keepalives every 20 s keep proxies in
// front of Hub from closing an idle link and notice a dead one in ~1 min.
func YamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.KeepAliveInterval = 20 * time.Second
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.StreamOpenTimeout = 30 * time.Second
	cfg.MaxStreamWindowSize = 1 << 20
	cfg.LogOutput = nil
	cfg.Logger = log.New(io.Discard, "", 0)
	return cfg
}

// ServeGUI runs the person's side of one link until it ends: Hub opens
// streams, the Agent answers each one.
func (a *Agent) ServeGUI(ctx context.Context, conn net.Conn) error {
	cfg := YamuxConfig()
	sess, err := yamux.Server(conn, cfg)
	if err != nil {
		return err
	}
	defer sess.Close()
	go func() {
		select {
		case <-ctx.Done():
			sess.Close()
		case <-sess.CloseChan():
		}
	}()
	for {
		st, err := sess.AcceptStream()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		go a.ServeStream(ctx, st)
	}
}
