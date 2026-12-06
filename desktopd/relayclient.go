package desktopd

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// relayclient.go is the client side of the Hub local relay: the desktop
// asks Hub to open a byte stream to a target through the person's own
// MaClaw machine, so the traffic appears to come from that machine's
// network instead of from the desktop host.
//
// The protocol is the one the container helper already speaks (see
// corelib/localrelay/broker.go ServeConnect): the desktop sends an upgrade
// request carrying the grant token and the target, Hub answers 101 with the
// relay info and the same connection carries the raw bytes in both
// directions.

const (
	// relayHandshakeTimeout bounds the dial, the request and the answer of
	// the relay. It is not the lifetime of the relayed stream.
	relayHandshakeTimeout = 30 * time.Second
	// relayErrorBodyTimeout bounds the read of a failure body.
	relayErrorBodyTimeout = 5 * time.Second
	// relayErrorBodyLimit caps the failure body that is read.
	relayErrorBodyLimit = 8 << 10
)

// relayUnavailableError marks a failure of the relay route itself: the
// person's machine is not connected, the grant expired, Hub refused. The
// route cannot serve this connection, so the desktop may use the next route
// of the chain. A failure of the target itself (the site refused the
// connection) is not marked: it belongs to the connection, not to the route.
type relayUnavailableError struct {
	err error
}

func (e *relayUnavailableError) Error() string { return e.err.Error() }

func (e *relayUnavailableError) Unwrap() error { return e.err }

// relayUnavailable marks an error as a failure of the relay route.
func relayUnavailable(err error) error {
	if err == nil {
		return nil
	}
	return &relayUnavailableError{err: err}
}

// relayStatusUnavailable reports whether the relay's answer means the relay
// route itself cannot serve the connection. Hub answers 503 while the
// person's machine is not connected, 410 when the grant expired, 403 when
// the person turned the relay off, 404 for an unknown grant and 400 for a
// broken request: all of them name the relay, not the target. A 502 is the
// one status that names the transfer: the person's machine could not reach
// the target, and another route would not reach it either.
func relayStatusUnavailable(status int) bool {
	return status != http.StatusBadGateway
}

// dialRelay opens a byte stream to target through the Hub local relay: the
// person's own machine makes the connection. The returned connection carries
// raw bytes: what the relay writes is read from it, what is written to it
// reaches the relay.
func dialRelay(ctx context.Context, target, relayURL, token string) (net.Conn, error) {
	relayURL = strings.TrimSpace(relayURL)
	token = strings.TrimSpace(token)
	if relayURL == "" {
		return nil, relayUnavailable(fmt.Errorf("the relay route has no relay URL"))
	}
	if token == "" {
		return nil, relayUnavailable(fmt.Errorf("the relay route has no relay token"))
	}
	// The person's machine must not be turned into a gateway into its own
	// LAN: a private target is refused here, not on the other side. This
	// is the target's problem, not the route's: another route of the chain
	// would not make the target allowed.
	if err := relayTargetAllowed(ctx, target); err != nil {
		return nil, err
	}
	u, err := url.Parse(relayURL)
	if err != nil || u == nil || u.Host == "" {
		return nil, relayUnavailable(fmt.Errorf("the relay URL %q is not a URL", relayURL))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, relayUnavailable(fmt.Errorf("the relay URL must be http or https, not %q", u.Scheme))
	}
	host := u.Hostname()
	conn, reader, err := dialRelayConn(ctx, u, http.MethodGet, target, token)
	if err != nil {
		return nil, relayUnavailable(err)
	}
	status, header, err := readRelayHead(reader)
	if err != nil {
		_ = conn.Close()
		return nil, relayUnavailable(fmt.Errorf("relay %s: %w", host, err))
	}
	if status == http.StatusMethodNotAllowed {
		// The Hub routes the connect endpoint for one method only. The
		// upgrade request is a GET (the method the container helper
		// speaks); a Hub that routes it for POST answers 405, and the
		// request is sent again with the method it accepts. The refused
		// attempt never reached the broker, so no grant was used.
		_ = conn.Close()
		conn, reader, err = dialRelayConn(ctx, u, http.MethodPost, target, token)
		if err != nil {
			return nil, relayUnavailable(err)
		}
		status, header, err = readRelayHead(reader)
		if err != nil {
			_ = conn.Close()
			return nil, relayUnavailable(fmt.Errorf("relay %s: %w", host, err))
		}
	}
	if status != http.StatusSwitchingProtocols {
		_ = conn.SetDeadline(time.Now().Add(relayErrorBodyTimeout))
		body := readRelayBody(reader, header)
		_ = conn.Close()
		failure := fmt.Errorf("relay %s: %s", host, relayErrorMessage(status, body))
		if relayStatusUnavailable(status) {
			return nil, relayUnavailable(failure)
		}
		return nil, failure
	}
	// The handshake deadline must not survive into the relayed stream.
	_ = conn.SetDeadline(time.Time{})
	return &relayConn{Conn: conn, reader: reader}, nil
}

// dialRelayConn opens the relay connection and sends the upgrade request.
// The answer is read by the caller.
func dialRelayConn(ctx context.Context, u *url.URL, method, target, token string) (net.Conn, *bufio.Reader, error) {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, nil, fmt.Errorf("relay %s: %w", host, err)
	}
	if u.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("relay %s TLS: %w", host, err)
		}
		conn = tlsConn
	}
	request := method + " " + relayRequestPath(u) + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: maclaw-relay\r\n" +
		"X-Relay-Token: " + token + "\r\n" +
		"X-Relay-Target: " + target + "\r\n\r\n"
	deadline := time.Now().Add(relayHandshakeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, request); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("relay %s: %w", host, err)
	}
	return conn, bufio.NewReader(conn), nil
}

// relayRequestPath is the request target of the relay URL.
func relayRequestPath(u *url.URL) string {
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return path
}

// readRelayHead reads the status line and the headers of the relay answer.
// The answer is read by hand: a 101 carries no body in net/http, so the
// response reader would hide the stream that follows it.
func readRelayHead(reader *bufio.Reader) (int, map[string]string, error) {
	header := map[string]string{}
	line, err := reader.ReadString('\n')
	if err != nil {
		return 0, nil, fmt.Errorf("no answer: %w", err)
	}
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return 0, nil, fmt.Errorf("the relay answered %q", strings.TrimSpace(line))
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, nil, fmt.Errorf("the relay answered %q", strings.TrimSpace(line))
	}
	for {
		line, err = reader.ReadString('\n')
		if err != nil {
			return status, header, fmt.Errorf("the relay answer is truncated")
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		header[strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(value)
	}
	return status, header, nil
}

// readRelayBody reads the failure body of the relay answer.
func readRelayBody(reader *bufio.Reader, header map[string]string) string {
	if n, err := strconv.Atoi(header["content-length"]); err == nil && n > 0 {
		if n > relayErrorBodyLimit {
			n = relayErrorBodyLimit
		}
		buf := make([]byte, n)
		read, _ := io.ReadFull(reader, buf)
		return strings.TrimSpace(string(buf[:read]))
	}
	buf := make([]byte, relayErrorBodyLimit)
	read, _ := reader.Read(buf)
	return strings.TrimSpace(string(buf[:read]))
}

// relayErrorMessage turns the failure of the relay into a message. Hub
// answers {"code":...,"error":...}, so both are reported.
func relayErrorMessage(status int, body string) string {
	if body == "" {
		return fmt.Sprintf("HTTP %d", status)
	}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err == nil {
		switch {
		case payload.Error != "" && payload.Code != "":
			return fmt.Sprintf("HTTP %d: %s (%s)", status, payload.Error, payload.Code)
		case payload.Error != "":
			return fmt.Sprintf("HTTP %d: %s", status, payload.Error)
		case payload.Code != "":
			return fmt.Sprintf("HTTP %d: %s", status, payload.Code)
		}
	}
	return fmt.Sprintf("HTTP %d: %s", status, body)
}

// relayTargetAllowed refuses a relay target that belongs to the person's
// own network: the relay must not turn their machine into a gateway into
// its own LAN. The rules are the ones a direct dial uses.
func relayTargetAllowed(ctx context.Context, target string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(target))
	if err != nil {
		return fmt.Errorf("relay target %q is not host:port", target)
	}
	if _, err := parseProxyPort(port); err != nil {
		return err
	}
	host = strings.Trim(host, "[]")
	if !proxyTargetAllowed(target) {
		return fmt.Errorf("relay target %q is not allowed", target)
	}
	if ip := net.ParseIP(host); ip != nil {
		if websearch.IsBlockedPublicIP(ip) {
			return fmt.Errorf("relay target %q is not public", host)
		}
		return nil
	}
	// A name is resolved here, on the desktop host, and refused when any
	// resolved address is private: the relayed name must not point into
	// the person's LAN.
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("resolve %s: no addresses", host)
	}
	for _, addr := range ips {
		if websearch.IsBlockedPublicIP(addr.IP) {
			return fmt.Errorf("resolve %s: non-public address %s", host, addr.IP.String())
		}
	}
	return nil
}

// relayConn is the raw byte stream of an accepted relay. Reads come from
// the buffered reader, so bytes the relay sent right after its answer are
// not lost.
type relayConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *relayConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
