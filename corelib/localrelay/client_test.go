package localrelay

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRelayHub answers the relay upgrade by hand. The relay link is an
// upgrade, so the answer is written on the hijacked connection instead of
// through the response writer.
func fakeRelayHub(t *testing.T, answer func(attempt int) (status, body string, upgrade bool)) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tokens = append(tokens, r.Header.Get("X-Relay-Token"))
		attempt := len(tokens)
		mu.Unlock()
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("the test server cannot hijack the connection")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		status, body, upgrade := answer(attempt)
		if upgrade {
			_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: maclaw-relay\r\nConnection: Upgrade\r\n\r\n")
			_ = buf.Flush()
			// The tunnel carries raw bytes from here on.
			_, _ = buf.WriteString(body)
			_ = buf.Flush()
			time.Sleep(300 * time.Millisecond)
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 " + status + "\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body)
		_ = buf.Flush()
	}))
	return srv, &tokens
}

// Hub keeps grants in memory, so a Hub restart invalidates every one of
// them. The dialer must notice that the grant is gone, mint a new one and
// connect again: the caller's work must not fail because Hub restarted.
func TestConnDialerRemintsAnExpiredGrantAndConnectsAgain(t *testing.T) {
	gone := `{"code":"expired","error":"the relay grant is gone"}`
	srv, tokens := fakeRelayHub(t, func(attempt int) (string, string, bool) {
		if attempt == 1 {
			// The same answer Hub gives after a restart: the grant is gone.
			return "410 Gone", gone, false
		}
		return "", "hello", true
	})
	defer srv.Close()

	minted := 0
	d := &ConnDialer{
		HubURL: srv.URL,
		Token:  "old-token",
		Grant: func(ctx context.Context) (Grant, error) {
			minted++
			return Grant{Token: "new-token"}, nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := d.Dial(ctx)
	if err != nil {
		t.Fatalf("dial after the grant expired: %v", err)
	}
	defer conn.Close()
	buf := make([]byte, len("hello"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read through the tunnel: %v", err)
	}
	if string(buf) != "hello" {
		t.Fatalf("the tunnel carried %q", string(buf))
	}
	if minted != 1 {
		t.Fatalf("the grant was minted %d times, want 1", minted)
	}
	if len(*tokens) != 2 || (*tokens)[0] != "old-token" || (*tokens)[1] != "new-token" {
		t.Fatalf("the dialer used %v, want the old token and then the new one", *tokens)
	}
}

// Without a way to mint a new grant the expired grant is the answer: the
// caller has to know that the bridge is not usable right now.
func TestConnDialerReportsAnExpiredGrantItCannotReplace(t *testing.T) {
	gone := `{"code":"expired","error":"the relay grant is gone"}`
	srv, tokens := fakeRelayHub(t, func(attempt int) (string, string, bool) {
		return "410 Gone", gone, false
	})
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := &ConnDialer{HubURL: srv.URL, Token: "old-token"}
	if _, err := d.Dial(ctx); !IsExpired(err) {
		t.Fatalf("the expired grant was not reported: %v", err)
	}
	if len(*tokens) != 1 {
		t.Fatalf("the dialer tried %d times, want 1", len(*tokens))
	}

	// A grant callback that fails says why the bridge cannot be used.
	srv2, _ := fakeRelayHub(t, func(attempt int) (string, string, bool) {
		return "410 Gone", gone, false
	})
	defer srv2.Close()
	d2 := &ConnDialer{
		HubURL: srv2.URL,
		Token:  "old-token",
		Grant: func(ctx context.Context) (Grant, error) {
			return Grant{}, &Err{Code: CodeFailed, Message: "the hub does not answer"}
		},
	}
	_, err := d2.Dial(ctx)
	if err == nil {
		t.Fatalf("the dialer pretended the tunnel worked")
	}
	if !strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("the failure does not say why the bridge cannot be used: %v", err)
	}
}

// The proxy heals the same way a per-host connection does: Hub forgets
// the grant on a restart, and the SOCKS listener has to come back on
// its own instead of failing every connection from then on.
func TestTheProxyRemintsAnExpiredGrant(t *testing.T) {
	gone := `{"code":"expired","error":"the relay grant is gone"}`
	srv, tokens := fakeRelayHub(t, func(attempt int) (string, string, bool) {
		if attempt == 1 {
			return "410 Gone", gone, false
		}
		return "", "hello", true
	})
	defer srv.Close()

	minted := 0
	d := &ConnDialer{
		HubURL: srv.URL,
		Token:  "old-token",
		Grant: func(context.Context) (Grant, error) {
			minted++
			return Grant{Token: "new-token"}, nil
		},
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() { _ = d.ListenSocks(ctx, ln) }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	// SOCKS5 greeting, then a connect request for one target.
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	greeting := make([]byte, 2)
	if _, err := io.ReadFull(conn, greeting); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 10, 1, 2, 3, 0x00, 0x16}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("the proxy did not answer: %v", err)
	}
	if reply[1] != 0x00 {
		t.Fatalf("the proxy refused the connection: %v", reply)
	}
	buf := make([]byte, len("hello"))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("the tunnel carried nothing: %v", err)
	}
	if string(buf) != "hello" {
		t.Fatalf("the tunnel carried %q", string(buf))
	}
	if minted != 1 {
		t.Fatalf("the grant was minted %d times, want 1", minted)
	}
	mu := sync.Mutex{}
	mu.Lock()
	used := append([]string{}, (*tokens)...)
	mu.Unlock()
	if len(used) != 2 || used[0] != "old-token" || used[1] != "new-token" {
		t.Fatalf("the proxy used %v, want the old token and then the new one", used)
	}
}
