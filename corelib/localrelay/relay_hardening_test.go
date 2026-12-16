package localrelay

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func socks5RequestError(t *testing.T, host []byte) (string, error) {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	errc := make(chan struct {
		target string
		err    error
	}, 1)
	go func() {
		target, err := socks5Target(server)
		errc <- struct {
			target string
			err    error
		}{target, err}
	}()
	// Greeting: SOCKS5, one method, no authentication.
	if _, err := client.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = append(req, 0x00, 0x50)
	// The server may return before reading the port bytes when it rejects the
	// host, so the write must not block the test.
	go func() { _, _ = client.Write(req) }()
	select {
	case got := <-errc:
		return got.target, got.err
	case <-time.After(2 * time.Second):
		t.Fatal("socks5Target did not return")
		return "", nil
	}
}

// The SOCKS host is written into the upgrade request's X-Relay-Target
// header. A line break in a domain must not be able to add another header.
func TestSocks5TargetRejectsAHostThatWouldInjectAHeader(t *testing.T) {
	for _, host := range []string{"evil.com\r\nX-Relay-Size: 5", "evil.com\nX-Relay-Size: 5", "bad host", "a\x00b"} {
		if _, err := socks5RequestError(t, []byte(host)); err == nil {
			t.Fatalf("host %q was accepted", host)
		}
	}
	target, err := socks5RequestError(t, []byte("example.com"))
	if err != nil {
		t.Fatalf("a normal domain was refused: %v", err)
	}
	if target != "example.com:80" {
		t.Fatalf("target = %q", target)
	}
}

func TestConnDialerRejectsATargetOrTokenWithLineBreaks(t *testing.T) {
	d := &ConnDialer{HubURL: "http://127.0.0.1:1", Token: "tok"}
	for _, target := range []string{"example.com:80\r\nX-Relay-Size: 5", "example.com:80\nX: 1", "example.com", "bad host:22", "example.com:0"} {
		if _, err := d.open(context.Background(), "tok", target, -1); CodeOf(err) != CodeInvalid {
			t.Fatalf("target %q: code=%q err=%v", target, CodeOf(err), err)
		}
	}
	if _, err := d.open(context.Background(), "tok\r\nX-Relay-Size: 1", "example.com:22", -1); CodeOf(err) != CodeInvalid {
		t.Fatalf("token with a line break: code=%q err=%v", CodeOf(err), err)
	}
	if !validRelayTarget("example.com:443") || !validRelayTarget("[::1]:22") {
		t.Fatal("valid targets were refused")
	}
	if !validRelayHost(strings.Repeat("a", 4)) {
		t.Fatal("valid host was refused")
	}
}

// Closing is scoped to the caller's own bot: a bot of the account only lists
// its own grants and must not end another bot's or cloud agent's tunnel.
func TestRevokeForBotLeavesAnotherBotsGrantAlone(t *testing.T) {
	b := &Broker{}
	mine := b.Mint(Grant{Key: "k", BotID: "bot-a", Kind: KindForward, Host: "10.0.0.5", Port: 22})
	other := b.Mint(Grant{Key: "k", BotID: "bot-b", Kind: KindForward, Host: "10.0.0.5", Port: 22})
	if b.RevokeForBot("k", "bot-a", other.ID) {
		t.Fatal("bot-a closed bot-b's grant")
	}
	if len(b.List("k", "bot-b")) != 1 {
		t.Fatal("bot-b's grant disappeared")
	}
	if b.RevokeForBot("k", "", other.ID) {
		t.Fatal("an empty bot id closed a grant")
	}
	if !b.RevokeForBot("k", "bot-a", mine.ID) {
		t.Fatal("bot-a could not close its own grant")
	}
	if len(b.List("k", "bot-a")) != 0 {
		t.Fatal("bot-a's own grant is still listed")
	}
	// The owner's panel still closes any bot's grant by id.
	if !b.Revoke("k", other.ID) {
		t.Fatal("the owner close did not find the grant")
	}
}
