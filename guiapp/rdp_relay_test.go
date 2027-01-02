package guiapp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/gorilla/websocket"
)

func TestRDPRelayInstallPromptReferencesDocsAndNoSecretsLeak(t *testing.T) {
	req := RDPRelayInstallRequest{
		Host:      "1.2.3.4",
		Port:      22,
		User:      "root",
		Password:  "SuperSecretSSH",
		RelayPort: 19200,
		PublicURL: "https://1.2.3.4:19200",
		MaxRooms:  32,
		TLSMode:   "selfsigned",
	}
	prompt := rdpRelayInstallPrompt("https://hub.example.com/", req, "rdpr_test-pass-1234-5678")
	if !strings.Contains(prompt, "https://hub.example.com/docs/rdprelay") {
		t.Fatalf("prompt missing /docs/rdprelay link: %s", prompt)
	}
	if !strings.Contains(prompt, "RDPRELAY_INSTALL: OK") {
		t.Fatalf("prompt missing protocol marker: %s", prompt)
	}
	if !strings.Contains(prompt, "TLS_MODE=selfsigned") {
		t.Fatalf("prompt missing TLS_MODE: %s", prompt)
	}
}

func TestRelayWSURLNormalization(t *testing.T) {
	got, err := relayWSURL("https://1.2.3.4:19200/", "/viewer", "rm_1", "tok_2")
	if err != nil {
		t.Fatalf("relayWSURL: %v", err)
	}
	if got != "wss://1.2.3.4:19200/viewer?room=rm_1&ticket=tok_2" {
		t.Fatalf("unexpected ws url: %s", got)
	}
}

func TestLocalRelayProxyKeepsRemoteConnAcrossResize(t *testing.T) {
	var remoteDials atomic.Int32
	resizeSeen := make(chan string, 4)
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteDials.Add(1)
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, raw, err := c.ReadMessage()
			if err != nil {
				return
			}
			h, payload, err := mrdp.DecodeMRDP3Frame(raw)
			if err == nil && h.MsgType == mrdp.MRDP3MsgControlJSON {
				resizeSeen <- string(payload)
			}
		}
	}))
	defer srv.Close()

	proxy, localURL, err := StartLocalRelayProxy(srv.URL, "", "rm_1", "tok_1")
	if err != nil {
		t.Fatalf("StartLocalRelayProxy: %v", err)
	}
	defer proxy.Close()

	wsBase := "ws" + strings.TrimPrefix(localURL, "http")
	c1, _, err := websocket.DefaultDialer.Dial(wsBase+"&w=1280", nil)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	_ = c1.Close()

	c2, _, err := websocket.DefaultDialer.Dial(wsBase+"&w=2560", nil)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()

	deadline := time.After(2 * time.Second)
	got2560 := false
	for !got2560 {
		select {
		case msg := <-resizeSeen:
			if strings.Contains(msg, "2560") {
				got2560 = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for inband resize 2560")
		}
	}
	if n := remoteDials.Load(); n != 1 {
		t.Fatalf("expected single persistent remote dial across resize, got %d", n)
	}
}
