package localrelay

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ConnDialer opens connections that leave the person's computer through
// the local relay.
//
// It is the maclawsrv-side half of the bridge. The bot's cloud desktop
// does the same job with a helper script, because its tools run inside a
// container whose loopback is its own. A Go dialer can live in the server
// process instead: no helper process, no container network bridge, and
// the tunnel state can be kept in one place.
type ConnDialer struct {
	// HubURL is Hub's base address, e.g. http://127.0.0.1:9399.
	HubURL string
	// Token is the relay grant token.
	Token string
	// Grant mints a fresh grant when the current one expired: Hub keeps
	// grants in memory, so a Hub restart invalidates them. It may be nil,
	// and an expired grant is then an error the caller has to answer.
	Grant func(ctx context.Context) (Grant, error)
	// Dialer dials Hub. nil uses a plain dialer.
	Dialer *net.Dialer
	// Timeout bounds the upgrade handshake. nil uses 30 seconds.
	Timeout time.Duration
}

// IsExpired reports whether an error means the grant is gone. Hub keeps
// grants in memory, so a Hub restart invalidates every one of them.
func IsExpired(err error) bool {
	return CodeOf(err) == CodeExpired
}

// Dial opens one connection to the target the grant names (a per-host
// grant). The bytes that follow travel straight through.
func (d *ConnDialer) Dial(ctx context.Context) (net.Conn, error) {
	return d.openForTarget(ctx, "")
}

// openForTarget opens a connection for one target. A grant Hub forgot is
// minted again and the connection is tried once more, so a Hub restart does
// not end the caller's work.
func (d *ConnDialer) openForTarget(ctx context.Context, target string) (net.Conn, error) {
	conn, err := d.open(ctx, d.Token, target, -1)
	if err == nil {
		return conn, nil
	}
	if d.Grant == nil || !IsExpired(err) {
		return nil, err
	}
	grant, merr := d.Grant(ctx)
	if merr != nil {
		return nil, fmt.Errorf("the relay grant expired and a new one could not be minted: %w", merr)
	}
	return d.open(ctx, grant.Token, target, -1)
}

// Get opens a file the person's computer sends. The grant names one file
// and the bytes follow the upgrade; the caller reads exactly as many
// bytes as the grant's size.
func (d *ConnDialer) Get(ctx context.Context) (net.Conn, error) {
	return d.open(ctx, d.Token, "", -1)
}

// Put opens a file the person's computer receives. size is the number of
// bytes the caller writes: the computer stops at that many and answers
// with one line saying where the file landed.
func (d *ConnDialer) Put(ctx context.Context, size int64) (net.Conn, error) {
	if size < 0 {
		return nil, &Err{Code: CodeInvalid, Message: "the file size is not known"}
	}
	return d.open(ctx, d.Token, "", size)
}

// ListenSocks accepts SOCKS5 connections on ln and sends each one through
// the relay.
//
// The grant names the caller; the target of every connection travels in
// the upgrade request, and the person's computer checks each target on
// its own. One grant therefore serves many targets without widening what
// the person agreed to.
func (d *ConnDialer) ListenSocks(ctx context.Context, ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		go d.serveSocks(ctx, conn)
	}
}

// serveSocks answers one SOCKS5 client.
func (d *ConnDialer) serveSocks(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	target, err := socks5Target(conn)
	if err != nil {
		return
	}
	// The same self-healing path as a per-host connection: Hub forgets
	// the grant on a restart, and the proxy has to come back on its own.
	up, err := d.openForTarget(ctx, target)
	if err != nil {
		// The person's computer refused the target, or it is offline.
		// The client is told the request failed instead of being left
		// with a connection that carries nothing.
		_, _ = conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	_ = conn.SetDeadline(time.Time{})
	if _, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	Pipe(conn, up)
}

// open performs the upgrade handshake and returns the connection that
// carries the raw bytes.
func (d *ConnDialer) open(ctx context.Context, token, target string, size int64) (net.Conn, error) {
	if strings.TrimSpace(token) == "" {
		return nil, &Err{Code: CodeExpired, Message: "the relay grant is missing"}
	}
	// Token and target are written into the upgrade request as header lines.
	// A line break in either would inject another header into the request Hub
	// parses, and the target comes from the SOCKS client.
	if strings.ContainsAny(token, "\r\n") {
		return nil, &Err{Code: CodeInvalid, Message: "the relay token is not valid"}
	}
	if target != "" && !validRelayTarget(target) {
		return nil, &Err{Code: CodeInvalid, Message: "the relay target is not a host:port"}
	}
	addr, host, secure, err := d.hubAddr()
	if err != nil {
		return nil, err
	}
	dialer := d.Dialer
	if dialer == nil {
		dialer = &net.Dialer{}
	}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, &Err{Code: CodeFailed, Message: "the relay link to the person's computer could not be opened: " + err.Error()}
	}
	if secure {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, &Err{Code: CodeFailed, Message: "the relay link to the person's computer could not be secured: " + err.Error()}
		}
		conn = tlsConn
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	var req strings.Builder
	req.WriteString("GET " + ConnectPath + " HTTP/1.1\r\n")
	req.WriteString("Host: " + host + "\r\n")
	req.WriteString("X-Relay-Token: " + token + "\r\n")
	if target != "" {
		req.WriteString("X-Relay-Target: " + target + "\r\n")
	}
	if size >= 0 {
		req.WriteString("X-Relay-Size: " + strconv.FormatInt(size, 10) + "\r\n")
	}
	req.WriteString("Connection: Upgrade\r\nUpgrade: maclaw-relay\r\n\r\n")
	if _, err := io.WriteString(conn, req.String()); err != nil {
		conn.Close()
		return nil, &Err{Code: CodeFailed, Message: "the relay link to the person's computer broke: " + err.Error()}
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, &Err{Code: CodeFailed, Message: "the relay link to the person's computer broke before it answered: " + err.Error()}
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		conn.Close()
		return nil, relayHTTPError(resp.StatusCode, payload)
	}
	_ = conn.SetDeadline(time.Time{})
	return &relayConn{Conn: conn, r: br}, nil
}

// hubAddr splits Hub's base address into the dial address, the Host
// header and whether the link is TLS.
func (d *ConnDialer) hubAddr() (addr, host string, secure bool, err error) {
	raw := strings.TrimSpace(d.HubURL)
	if raw == "" {
		return "", "", false, &Err{Code: CodeFailed, Message: "the relay has no Hub address"}
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, perr := url.Parse(raw)
	if perr != nil || u.Host == "" {
		return "", "", false, &Err{Code: CodeFailed, Message: "the relay Hub address is not usable: " + raw}
	}
	host = u.Host
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), host, u.Scheme == "https", nil
}

// relayHTTPError turns Hub's refusal into a relay error the caller can
// read: the code says whether the grant expired, the person refused, or
// the computer is offline.
func relayHTTPError(status int, payload []byte) error {
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(payload, &body)
	code := strings.TrimSpace(body.Code)
	if code == "" {
		switch status {
		case http.StatusGone:
			code = CodeExpired
		case http.StatusForbidden:
			code = CodeDenied
		case http.StatusServiceUnavailable:
			code = CodeOffline
		case http.StatusGatewayTimeout:
			code = CodeTimeout
		case http.StatusNotFound:
			code = CodeNotFound
		case http.StatusBadRequest:
			code = CodeInvalid
		default:
			code = CodeFailed
		}
	}
	msg := strings.TrimSpace(body.Error)
	if msg == "" {
		msg = fmt.Sprintf("the relay link failed with HTTP %d", status)
	}
	return &Err{Code: code, Message: msg}
}

// relayConn is the upgraded connection. The buffered reader must not lose
// the bytes that arrived together with the response headers.
type relayConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *relayConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// validRelayHost reports whether host can be written into the upgrade
// request's X-Relay-Target header. The host comes from the SOCKS client, so
// control characters or spaces would let it inject another header line into
// the request Hub parses.
func validRelayHost(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// validRelayTarget reports whether target is one host:port pair that can be
// put in the X-Relay-Target header.
func validRelayTarget(target string) bool {
	host, portText, err := net.SplitHostPort(target)
	if err != nil || !validRelayHost(host) {
		return false
	}
	port, err := strconv.Atoi(portText)
	return err == nil && port > 0 && port <= 65535
}

// socks5Target reads the SOCKS5 greeting and request and returns
// "host:port". Only "no authentication" and "connect" are answered.
func socks5Target(conn net.Conn) (string, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return "", err
	}
	if head[0] != 0x05 {
		return "", fmt.Errorf("not a SOCKS5 client")
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return "", err
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return "", err
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(conn, req); err != nil {
		return "", err
	}
	if req[0] != 0x05 || req[1] != 0x01 {
		return "", fmt.Errorf("only a SOCKS5 connect is supported")
	}
	var host string
	switch req[3] {
	case 0x01:
		raw := make([]byte, 4)
		if _, err := io.ReadFull(conn, raw); err != nil {
			return "", err
		}
		host = net.IP(raw).String()
	case 0x03:
		n := make([]byte, 1)
		if _, err := io.ReadFull(conn, n); err != nil {
			return "", err
		}
		raw := make([]byte, int(n[0]))
		if _, err := io.ReadFull(conn, raw); err != nil {
			return "", err
		}
		host = string(raw)
	case 0x04:
		raw := make([]byte, 16)
		if _, err := io.ReadFull(conn, raw); err != nil {
			return "", err
		}
		host = net.IP(raw).String()
	default:
		return "", fmt.Errorf("unknown SOCKS5 address type")
	}
	if !validRelayHost(host) {
		return "", fmt.Errorf("invalid SOCKS5 host name")
	}
	portRaw := make([]byte, 2)
	if _, err := io.ReadFull(conn, portRaw); err != nil {
		return "", err
	}
	port := int(binary.BigEndian.Uint16(portRaw))
	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("bad SOCKS5 port")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
