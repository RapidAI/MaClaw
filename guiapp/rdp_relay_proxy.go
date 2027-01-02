package guiapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/gorilla/websocket"
)

func relayDialerTLSConfig(pinnedSHA256 string) *tls.Config {
	pin := strings.ToLower(strings.TrimSpace(pinnedSHA256))
	if pin == "" {
		return &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // pinned manually below via SHA-256 certificate fingerprint
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("rdprelay: no peer certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) != pin {
				return errors.New("rdprelay: tls certificate fingerprint mismatch")
			}
			return nil
		},
	}
}

func relayWSURL(baseURL, rolePath, roomID, ticket string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return "", errors.New("invalid relay url")
	}
	if u.Scheme == "https" || u.Scheme == "wss" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + rolePath
	q := u.Query()
	q.Set("room", roomID)
	q.Set("ticket", ticket)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// --- Target-side per-grant relay dialer (op="desktop_relay_dial") ---

type relayDialSlot struct {
	epoch  int64
	cancel func()
}

var (
	targetRelayMu    sync.Mutex
	targetRelaySlots = make(map[string]*relayDialSlot) // grant_id -> active slot
)

// remoteControlDesktopRelayDial handles op="desktop_relay_dial" on the controlled machine.
// It checks local maclaw-rdpd availability in <50ms so the controller can short-circuit
// immediately when rdpd is absent instead of waiting for a pair timeout.
func (a *App) remoteControlDesktopRelayDial(body json.RawMessage) (any, error) {
	var req struct {
		GrantID       string `json:"grant_id"`
		Epoch         int64  `json:"epoch"`
		RelayURL      string `json:"relay_url"`
		TLSCertSHA256 string `json:"tls_cert_sha256"`
		RoomID        string `json:"room_id"`
		HostTicket    string `json:"host_ticket"`
		Permission    string `json:"permission"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return map[string]any{"ok": false, "reason": "invalid_request"}, nil
	}
	if !defaultRDPDBridge.isHealthy(time.Now()) {
		return map[string]any{"ok": false, "reason": "rdpd_unavailable"}, nil
	}
	if req.RelayURL == "" || req.RoomID == "" || req.HostTicket == "" {
		return map[string]any{"ok": false, "reason": "missing_params"}, nil
	}
	remoteWS, err := relayWSURL(req.RelayURL, "/host", req.RoomID, req.HostTicket)
	if err != nil {
		return map[string]any{"ok": false, "reason": "invalid_relay_url"}, nil
	}
	baseURL, token := defaultRDPDBridge.endpoint()
	wantInput := "0"
	if req.Permission == "operate" {
		wantInput = "1"
	}
	localWS := strings.Replace(strings.Replace(baseURL, "https://", "wss://", 1), "http://", "ws://", 1) +
		"/v1/mrdp3/stream?input=" + wantInput + "&relay=1&session_id=relay-" + url.QueryEscape(req.RoomID) +
		"&token=" + url.QueryEscape(token)

	grantKey := strings.TrimSpace(req.GrantID)
	if grantKey == "" {
		grantKey = req.RoomID
	}

	dialCtx, cancelDial := context.WithCancel(context.Background())
	var stopOnce sync.Once
	stopCh := make(chan struct{})
	cancel := func() {
		stopOnce.Do(func() {
			cancelDial()
			close(stopCh)
		})
	}

	// Per-grant preemption: only a higher epoch for the SAME grant_id cancels an older dial.
	targetRelayMu.Lock()
	if old := targetRelaySlots[grantKey]; old != nil {
		if req.Epoch > 0 && old.epoch > req.Epoch {
			targetRelayMu.Unlock()
			cancelDial()
			return map[string]any{"ok": false, "reason": "stale_epoch"}, nil
		}
		old.cancel()
	}
	targetRelaySlots[grantKey] = &relayDialSlot{epoch: req.Epoch, cancel: cancel}
	targetRelayMu.Unlock()

	go func() {
		defer cancelDial()
		defer func() {
			targetRelayMu.Lock()
			if cur := targetRelaySlots[grantKey]; cur != nil && cur.epoch == req.Epoch {
				delete(targetRelaySlots, grantKey)
			}
			targetRelayMu.Unlock()
		}()
		dialer := websocket.Dialer{
			HandshakeTimeout: 4 * time.Second,
			TLSClientConfig:  relayDialerTLSConfig(req.TLSCertSHA256),
		}
		rConn, _, err := dialer.DialContext(dialCtx, remoteWS, nil)
		if err != nil {
			log.Printf("[rdp-relay-host] dial remote failed room=%s err=%v", req.RoomID, err)
			return
		}
		defer rConn.Close()

		lConn, _, err := websocket.DefaultDialer.DialContext(dialCtx, localWS, nil)
		if err != nil {
			log.Printf("[rdp-relay-host] dial local rdpd failed room=%s err=%v", req.RoomID, err)
			return
		}
		defer lConn.Close()

		done := make(chan struct{}, 2)
		pump := func(src, dst *websocket.Conn) {
			defer func() { done <- struct{}{} }()
			for {
				mt, data, err := src.ReadMessage()
				if err != nil {
					return
				}
				if mt != websocket.BinaryMessage {
					continue
				}
				if err := dst.WriteMessage(websocket.BinaryMessage, data); err != nil {
					return
				}
			}
		}
		go pump(lConn, rConn)
		go pump(rConn, lConn)

		select {
		case <-stopCh:
		case <-done:
		}
	}()

	return map[string]any{"ok": true}, nil
}

// --- Controller-side local loopback TLS-pinning WS proxy ---

// LocalRelayProxy bridges WebView2 (which rejects self-signed IP-only wss:// certs)
// to a pinned remote rdprelay wss:// endpoint and keeps the single remote room
// connection alive across ?w= quality switches using MRDP/3 inband_resize.
type LocalRelayProxy struct {
	listener   net.Listener
	server     *http.Server
	localToken string
	remoteURL  string
	certPin    string
	upgrader   websocket.Upgrader

	mu            sync.Mutex
	remoteWriteMu sync.Mutex
	closed        bool
	remoteConn    *websocket.Conn
	clientConn    *websocket.Conn
	remoteStop    chan struct{}
	ctrlSeq       uint32
}

func (p *LocalRelayProxy) writeRemoteBinary(rc *websocket.Conn, data []byte) error {
	p.remoteWriteMu.Lock()
	defer p.remoteWriteMu.Unlock()
	_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return rc.WriteMessage(websocket.BinaryMessage, data)
}

// StartLocalRelayProxy opens a loopback WS proxy authenticated by a random 256-bit local_token.
func StartLocalRelayProxy(remoteBaseURL, certPinSHA256, roomID, viewerTicket string) (*LocalRelayProxy, string, error) {
	remoteWS, err := relayWSURL(remoteBaseURL, "/viewer", roomID, viewerTicket)
	if err != nil {
		return nil, "", err
	}
	var tokBytes [32]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return nil, "", err
	}
	tok := hex.EncodeToString(tokBytes[:])
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	p := &LocalRelayProxy{
		listener:   ln,
		localToken: tok,
		remoteURL:  remoteWS,
		certPin:    certPinSHA256,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return r.URL.Query().Get("local_token") == tok
			},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/mrdp3/stream", p.handleStream)
	p.server = &http.Server{Handler: mux}
	go func() {
		_ = p.server.Serve(ln)
	}()
	localURL := fmt.Sprintf("http://%s/v1/mrdp3/stream?proto=mrdp3&local_token=%s", ln.Addr().String(), tok)
	return p, localURL, nil
}

// Close shuts down the local loopback listener and remote relay connection immediately.
func (p *LocalRelayProxy) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	rc := p.remoteConn
	cc := p.clientConn
	p.remoteConn = nil
	p.clientConn = nil
	p.mu.Unlock()
	if cc != nil {
		_ = cc.Close()
	}
	if rc != nil {
		_ = rc.Close()
	}
	_ = p.listener.Close()
}

func (p *LocalRelayProxy) ensureRemoteConn() (*websocket.Conn, chan struct{}, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, errors.New("proxy closed")
	}
	if p.remoteConn != nil {
		rc, stop := p.remoteConn, p.remoteStop
		p.mu.Unlock()
		return rc, stop, nil
	}
	p.mu.Unlock()

	dialer := websocket.Dialer{
		HandshakeTimeout: 3 * time.Second,
		TLSClientConfig:  relayDialerTLSConfig(p.certPin),
	}
	rc, _, err := dialer.Dial(p.remoteURL, nil)
	if err != nil {
		return nil, nil, err
	}
	stop := make(chan struct{})

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = rc.Close()
		return nil, nil, errors.New("proxy closed")
	}
	if p.remoteConn != nil {
		existing, exStop := p.remoteConn, p.remoteStop
		p.mu.Unlock()
		_ = rc.Close()
		return existing, exStop, nil
	}
	p.remoteConn = rc
	p.remoteStop = stop
	p.mu.Unlock()

	// Single reader loop on remoteConn forwards binary MRDP/3 frames to whichever
	// local clientConn is currently attached (survives ?w= quality switches).
	go func() {
		defer func() {
			close(stop)
			p.mu.Lock()
			if p.remoteConn == rc {
				p.remoteConn = nil
				p.remoteStop = nil
			}
			cc := p.clientConn
			p.clientConn = nil
			p.mu.Unlock()
			_ = rc.Close()
			if cc != nil {
				_ = cc.Close()
			}
		}()
		for {
			mt, data, err := rc.ReadMessage()
			if err != nil {
				return
			}
			if mt != websocket.BinaryMessage {
				continue
			}
			p.mu.Lock()
			cc := p.clientConn
			p.mu.Unlock()
			if cc == nil {
				continue
			}
			_ = cc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = cc.WriteMessage(websocket.BinaryMessage, data)
		}
	}()

	return rc, stop, nil
}

func (p *LocalRelayProxy) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("local_token") != p.localToken {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	remoteConn, remoteStop, err := p.ensureRemoteConn()
	if err != nil {
		http.Error(w, "relay unreachable", http.StatusBadGateway)
		return
	}
	clientConn, err := p.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	p.mu.Lock()
	oldClient := p.clientConn
	p.clientConn = clientConn
	p.ctrlSeq++
	seq := p.ctrlSeq
	p.mu.Unlock()
	if oldClient != nil {
		_ = oldClient.Close()
	}
	defer func() {
		p.mu.Lock()
		if p.clientConn == clientConn {
			p.clientConn = nil
		}
		p.mu.Unlock()
		_ = clientConn.Close()
	}()

	// Send optional width via MRDP/3 inband_resize without tearing down the remote room.
	if rawW := strings.TrimSpace(r.URL.Query().Get("w")); rawW != "" {
		if frame, err := mrdp.EncodeMRDP3ControlJSON(seq, map[string]any{"type": "resize", "width": rawW}); err == nil {
			_ = p.writeRemoteBinary(remoteConn, frame)
		}
	}

	done := make(chan struct{}, 1)
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			mt, data, err := clientConn.ReadMessage()
			if err != nil {
				return
			}
			if mt != websocket.BinaryMessage {
				continue
			}
			if err := p.writeRemoteBinary(remoteConn, data); err != nil {
				return
			}
		}
	}()

	select {
	case <-done:
	case <-remoteStop:
	}
}
