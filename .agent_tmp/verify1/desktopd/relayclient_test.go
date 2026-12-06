package desktopd

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// fakeRelay is a Hub-like relay endpoint: it answers the upgrade request
// with 101 and then echoes the bytes it receives. A status other than 101
// answers with body instead, the way Hub refuses a grant.
func fakeRelay(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusSwitchingProtocols {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		if r.Header.Get("X-Relay-Token") != "relay-token" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"denied","error":"the token is not valid"}`)
			return
		}
		if r.Header.Get("X-Relay-Target") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":"invalid","error":"no target"}`)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "cannot upgrade", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		info := base64.StdEncoding.EncodeToString([]byte(`{"code":"ok"}`))
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: maclaw-relay\r\nConnection: Upgrade\r\nX-Relay-Info: " + info + "\r\n\r\n")
		_ = rw.Flush()
		// The relayed stream: everything that arrives is echoed back.
		_, _ = io.Copy(conn, rw)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// startForwardProxy starts a forward proxy on a random port and returns the
// address to dial.
func startForwardProxy(t *testing.T, p *ForwardProxy) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: p}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return ln.Addr().String()
}

// relayStore is a mode store whose only container is the loopback address:
// the test client connects from there.
func relayStore(t *testing.T, relayURL string) *ProxyModeStore {
	t.Helper()
	store := modeStoreWith(t, "", map[string]string{"127.0.0.1": containerName("t1", "alice")})
	route := NetworkRoute{Route: desktop.RouteRelay, RelayURL: relayURL, RelayToken: "relay-token"}
	if _, err := store.SetRoute(context.Background(), "t1", "alice", route); err != nil {
		t.Fatal(err)
	}
	return store
}

// TestRelayRouteCarriesBytesThroughHub checks that the relay route splices
// the client's bytes through the Hub relay.
func TestRelayRouteCarriesBytesThroughHub(t *testing.T) {
	relay := fakeRelay(t, http.StatusSwitchingProtocols, "")
	p := NewForwardProxy(ProxyConfig{Anonymous: true, Token: "k", Modes: relayStore(t, relay.URL)})
	addr := startForwardProxy(t, p)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT 93.184.216.34:443 HTTP/1.1\r\nHost: 93.184.216.34:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, "200") {
		t.Fatalf("CONNECT answer = %q", line)
	}
	for {
		head, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(head) == "" {
			break
		}
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(reader, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("relayed bytes = %q", buf)
	}
}

// TestRelayRouteRefusesNon101Answer checks that a relay which does not
// accept the upgrade fails the request with a clear error.
func TestRelayRouteRefusesNon101Answer(t *testing.T) {
	relay := fakeRelay(t, http.StatusForbidden, `{"code":"denied","error":"the person turned off network access"}`)
	p := NewForwardProxy(ProxyConfig{Anonymous: true, Token: "k", Modes: relayStore(t, relay.URL)})
	addr := startForwardProxy(t, p)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT 93.184.216.34:443 HTTP/1.1\r\nHost: 93.184.216.34:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "403") || !strings.Contains(string(body), "the person turned off network access") {
		t.Fatalf("body = %q", body)
	}
}

// TestDialRelayNeedsTheUpgradeAnswer checks the relay client on its own.
func TestDialRelayNeedsTheUpgradeAnswer(t *testing.T) {
	relay := fakeRelay(t, http.StatusForbidden, `{"code":"denied","error":"no grant"}`)
	_, err := dialRelay(context.Background(), "93.184.216.34:443", relay.URL, "relay-token")
	if err == nil {
		t.Fatal("a refused relay was accepted")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "no grant") {
		t.Fatalf("error = %v", err)
	}
	if _, err := dialRelay(context.Background(), "93.184.216.34:443", "", "relay-token"); err == nil {
		t.Fatal("a relay without a URL was accepted")
	}
	if _, err := dialRelay(context.Background(), "93.184.216.34:443", relay.URL, ""); err == nil {
		t.Fatal("a relay without a token was accepted")
	}
}

// TestDialRelayRetriesWithPost checks the method fallback: a Hub that routes
// the connect endpoint for POST alone answers the upgrade request with 405,
// and the client sends it again with the method the Hub accepts.
func TestDialRelayRetriesWithPost(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "cannot upgrade", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: maclaw-relay\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(conn, rw)
	}))
	defer srv.Close()
	conn, err := dialRelay(context.Background(), "93.184.216.34:443", srv.URL, "relay-token")
	if err != nil {
		t.Fatalf("dialRelay: %v", err)
	}
	defer conn.Close()
	if len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodPost {
		t.Fatalf("methods = %v", methods)
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("relayed bytes = %q", buf)
	}
}

// TestRelayTargetRefusesPrivateAddresses checks that the person's machine
// cannot be used as a gateway into its own LAN.
func TestRelayTargetRefusesPrivateAddresses(t *testing.T) {
	for _, target := range []string{"127.0.0.1:22", "10.0.0.5:443", "192.168.1.9:443", "169.254.169.254:80", "localhost:80", "172.16.0.1:443"} {
		if err := relayTargetAllowed(context.Background(), target); err == nil {
			t.Fatalf("relay target %s was allowed", target)
		}
	}
	if err := relayTargetAllowed(context.Background(), "93.184.216.34:443"); err != nil {
		t.Fatalf("a public target was refused: %v", err)
	}
}
