package rdpd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
	xdraw "golang.org/x/image/draw"
)

// mrdp3ABR tracks RTT and inflight frames from binary FrameAck messages and
// adjusts encoder target bitrate online without restarting the encoder.
type mrdp3ABR struct {
	mu            sync.Mutex
	sentAt        map[uint32]uint32 // seq -> relative tsMS when sent
	isRelay       bool
	minBPS        uint32
	maxBPS        uint32
	curBPS        uint32
	lastRTTMS     int64
	ewmaRTT       float64
	congestedHits int
	inflight      int
	lastAdjust    time.Time
	healthySinc   time.Time
}

func (a *mrdp3ABR) effectiveMinBPSLocked() uint32 {
	if a.isRelay || a.ewmaRTT >= 60 {
		// Over public WAN or Hub relay, allow ABR to adapt down to 600 kbps
		// so constrained 1-2 Mbps uplinks never suffer TCP bufferbloat.
		if a.maxBPS < 600_000 {
			return a.maxBPS
		}
		return 600_000
	}
	return a.minBPS
}

func abrFloorBPS(maxBPS uint32) uint32 {
	floor := maxBPS / 4
	if floor < 400_000 {
		floor = 400_000
	}
	if floor > maxBPS {
		floor = maxBPS
	}
	return floor
}

func newMRDP3ABR(initialBPS uint32) *mrdp3ABR {
	if initialBPS < 400_000 {
		initialBPS = 400_000
	}
	return &mrdp3ABR{
		sentAt:      make(map[uint32]uint32, 32),
		minBPS:      abrFloorBPS(initialBPS),
		maxBPS:      initialBPS,
		curBPS:      initialBPS,
		healthySinc: time.Now(),
	}
}

func (a *mrdp3ABR) setCap(maxBPS uint32) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if maxBPS < 400_000 {
		maxBPS = 400_000
	}
	a.maxBPS = maxBPS
	a.minBPS = abrFloorBPS(maxBPS)
	// A resolution switch starts a fresh encoder at maxBPS, so reset curBPS
	// to maxBPS instead of leaving 2K/4K throttled at the old lower-res cap.
	a.curBPS = maxBPS
	a.congestedHits = 0
	a.healthySinc = time.Now()
}

func (a *mrdp3ABR) onSend(seq, tsMS uint32) {
	a.mu.Lock()
	a.sentAt[seq] = tsMS
	if len(a.sentAt) > 64 {
		// Evict oldest entries so map stays bounded under severe packet loss.
		cutoff := seq - 48
		for k := range a.sentAt {
			if int32(cutoff-k) > 0 {
				delete(a.sentAt, k)
			}
		}
	}
	a.inflight = len(a.sentAt)
	a.mu.Unlock()
}

// onAck updates RTT/inflight and returns (newBPS, changed).
func (a *mrdp3ABR) onAck(seq, echoedTSMS, nowTSMS uint32, now time.Time) (uint32, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	sentTS, ok := a.sentAt[seq]
	if ok {
		delete(a.sentAt, seq)
	}
	// Clear any older frames implicitly acknowledged by monotonic seq
	// (using signed int32 diff to handle uint32 wraparound cleanly).
	for k := range a.sentAt {
		if int32(seq-k) > 0 {
			delete(a.sentAt, k)
		}
	}
	a.inflight = len(a.sentAt)
	if echoedTSMS > 0 && nowTSMS >= echoedTSMS {
		a.lastRTTMS = int64(nowTSMS - echoedTSMS)
	} else if ok && nowTSMS >= sentTS {
		a.lastRTTMS = int64(nowTSMS - sentTS)
	}
	if a.ewmaRTT == 0 {
		a.ewmaRTT = float64(a.lastRTTMS)
	} else {
		a.ewmaRTT = a.ewmaRTT*0.75 + float64(a.lastRTTMS)*0.25
	}

	// Only treat sustained RTT elevation (3+ consecutive acks >180ms EWMA) or
	// real queue buildup (inflight >= 3) as congestion. A single WiFi jitter
	// spike with inflight <= 1 must not ratchet 2K/4K bitrate down to <1 Mbps.
	highRTT := a.ewmaRTT > 180 && a.lastRTTMS > 180
	if highRTT {
		a.congestedHits++
	} else {
		a.congestedHits = 0
	}
	if a.inflight >= 3 || a.congestedHits >= 3 {
		a.healthySinc = now
		floorBPS := a.effectiveMinBPSLocked()
		if now.Sub(a.lastAdjust) >= 500*time.Millisecond && a.curBPS > floorBPS {
			next := uint32(float64(a.curBPS) * 0.75)
			if next < floorBPS {
				next = floorBPS
			}
			if next != a.curBPS {
				a.curBPS = next
				a.lastAdjust = now
				a.congestedHits = 0
				return next, true
			}
		}
		return a.curBPS, false
	}

	if a.inflight <= 1 && a.ewmaRTT < 100 {
		if now.Sub(a.healthySinc) >= 2*time.Second && a.curBPS < a.maxBPS && now.Sub(a.lastAdjust) >= time.Second {
			next := uint32(float64(a.curBPS) * 1.25)
			if next > a.maxBPS {
				next = a.maxBPS
			}
			if next != a.curBPS {
				a.curBPS = next
				a.lastAdjust = now
				a.healthySinc = now
				return next, true
			}
		}
	} else {
		a.healthySinc = now
	}
	return a.curBPS, false
}

func (a *mrdp3ABR) resetInflight() {
	a.mu.Lock()
	clear(a.sentAt)
	a.inflight = 0
	a.mu.Unlock()
}

// evictStale drops unacknowledged frames older than maxAgeMS so lossy UDP
// (WebRTC mrdp-video) packet drops can never deadlock inflight at cap forever.
func (a *mrdp3ABR) evictStale(nowTSMS, maxAgeMS uint32) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.sentAt) == 0 {
		return 0
	}
	evicted := 0
	for seq, sentTS := range a.sentAt {
		if nowTSMS >= sentTS && nowTSMS-sentTS >= maxAgeMS {
			delete(a.sentAt, seq)
			evicted++
		}
	}
	a.inflight = len(a.sentAt)
	return evicted
}

func maxInflightFor(fps int, rttMS int64) int {
	if fps <= 0 {
		fps = 30
	}
	if rttMS < 0 {
		rttMS = 0
	}
	n := int(math.Ceil(float64(fps)*float64(rttMS)/1000.0)) + 2
	if n < 4 {
		return 4
	}
	if n > 15 {
		return 15
	}
	return n
}

func (a *mrdp3ABR) snapshot() (bps uint32, rttMS int64, inflight int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.curBPS, a.lastRTTMS, a.inflight
}

func parseBitrateStringBPS(s string) uint32 {
	t := strings.TrimSpace(strings.ToUpper(s))
	if t == "" {
		return 2_500_000
	}
	mult := uint64(1)
	if strings.HasSuffix(t, "M") {
		mult = 1_000_000
		t = strings.TrimSuffix(t, "M")
	} else if strings.HasSuffix(t, "K") {
		mult = 1_000
		t = strings.TrimSuffix(t, "K")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
	if err != nil || v <= 0 {
		return 2_500_000
	}
	return uint32(v * float64(mult))
}

func vkToCode(vk int16) string {
	switch {
	case vk >= 'A' && vk <= 'Z':
		return fmt.Sprintf("Key%c", byte(vk))
	case vk >= '0' && vk <= '9':
		return fmt.Sprintf("Digit%c", byte(vk))
	}
	switch vk {
	case 0x0D:
		return "Enter"
	case 0x08:
		return "Backspace"
	case 0x09:
		return "Tab"
	case 0x1B:
		return "Escape"
	case 0x20:
		return "Space"
	case 0x2E:
		return "Delete"
	case 0x2D:
		return "Insert"
	case 0x24:
		return "Home"
	case 0x23:
		return "End"
	case 0x21:
		return "PageUp"
	case 0x22:
		return "PageDown"
	case 0x25:
		return "ArrowLeft"
	case 0x26:
		return "ArrowUp"
	case 0x27:
		return "ArrowRight"
	case 0x28:
		return "ArrowDown"
	case 0xA2, 0x11:
		return "ControlLeft"
	case 0xA3:
		return "ControlRight"
	case 0xA0, 0x10:
		return "ShiftLeft"
	case 0xA1:
		return "ShiftRight"
	case 0xA4, 0x12:
		return "AltLeft"
	case 0xA5:
		return "AltRight"
	case 0x5B:
		return "MetaLeft"
	case 0x5C:
		return "MetaRight"
	}
	if vk >= 0x70 && vk <= 0x7B {
		return fmt.Sprintf("F%d", vk-0x70+1)
	}
	return ""
}

// handleMRDP3WS serves the clean-slate binary MRDP/3 WebSocket endpoint
// (/v1/mrdp3/stream). It reuses the exact same 16-byte binary header and
// 12KB VideoChunk framing designed for WebRTC DataChannels, plus ABR from
// FrameAck, idle lossless PolishRect patches, remote CursorShape sync,
// 12-byte InputBatch with uint16 normalized coords, and UTF-8 TextCommit.
func (s *Server) handleMRDP3WS(w http.ResponseWriter, r *http.Request, authBearer func(*http.Request) bool) {
	q := r.URL.Query()
	displayID := strings.TrimSpace(q.Get("display_id"))
	if displayID == "" {
		displayID = "primary"
	}
	wantInput := q.Get("input") == "1"
	role := RoleObserver
	canInput := false
	sessionID := strings.TrimSpace(q.Get("session_id"))
	if sessionID == "" {
		sessionID = fmt.Sprintf("mrdp3-%d", time.Now().UnixNano())
	}

	// Authenticate via signed DataGrantTicket (?ticket=...) or Bearer token.
	if rawTicket := strings.TrimSpace(q.Get("ticket")); rawTicket != "" {
		s.mu.Lock()
		secret := s.ticketSecret
		s.mu.Unlock()
		if len(secret) == 0 {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized, Detail: "ticket verification not configured"})
			return
		}
		ticket, err := mrdp.VerifyTicket(secret, rawTicket, time.Now())
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized, Detail: err.Error()})
			return
		}
		if ticket.TicketID != "" {
			sessionID = ticket.TicketID
		}
		if ticket.DisplayID != "" {
			displayID = ticket.DisplayID
		}
		switch ticket.Role {
		case "human", string(RoleHumanTakeover):
			if wantInput {
				role = RoleHumanTakeover
				canInput = true
			}
		case "bot", string(RoleMBotAgent):
			if wantInput {
				role = RoleMBotAgent
				canInput = true
			}
		default:
			role = RoleObserver
			canInput = false
		}
	} else {
		ok := authBearer(r)
		if !ok {
			if tok := strings.TrimSpace(q.Get("token")); tok != "" && mrdp.EqualTokenDigest(tok, s.tokenDigest) {
				ok = true
			}
		}
		if !ok {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		if wantInput {
			role = RoleHumanTakeover
			canInput = true
		}
	}

	wk, err := s.worker(displayID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
		return
	}
	_, detectedCodec, probeErr := ProbeH264Encoder()
	if probeErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"code": "H264_ENCODER_UNAVAILABLE", "detail": probeErr.Error()})
		return
	}

	monitors := wk.capture.Monitors()
	activeMon, hasActiveMon := ResolveMonitor(monitors, displayID)
	type displaySwitcher interface {
		SetDisplayID(string)
	}
	if ds, ok := wk.capture.(displaySwitcher); ok {
		ds.SetDisplayID(displayID)
	}
	var activeDisplayMu sync.RWMutex
	activeDisplayID := displayID
	if hasActiveMon {
		activeDisplayID = activeMon.ID
	}
	srcW, srcH := 1280, 720
	if hasActiveMon && activeMon.Width > 0 && activeMon.Height > 0 {
		srcW, srcH = activeMon.Width, activeMon.Height
	} else if len(monitors) > 0 && monitors[0].Width > 0 && monitors[0].Height > 0 {
		srcW, srcH = monitors[0].Width, monitors[0].Height
	} else if snap := wk.capture.LatestFrame(); snap != nil && snap.Width > 0 && snap.Height > 0 {
		srcW, srcH = snap.Width, snap.Height
	}
	desiredW := srcW
	if rawW, err := strconv.Atoi(strings.TrimSpace(q.Get("w"))); err == nil && rawW >= 320 {
		desiredW = rawW
	}
	if desiredW > 3840 {
		desiredW = 3840
	}
	targetW := desiredW
	if targetW > srcW {
		targetW = srcW
	}
	targetH := srcH * targetW / srcW
	if targetH > 2160 {
		targetH = 2160
		targetW = srcW * targetH / srcH
	}
	if targetH < 240 {
		targetH = 240
	}
	targetW -= targetW % 2
	targetH -= targetH % 2

	fps := 30
	if rawFPS, err := strconv.Atoi(strings.TrimSpace(q.Get("fps"))); err == nil && rawFPS >= 5 && rawFPS <= 60 {
		fps = rawFPS
	}

	conn, err := h264WSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	// Bound incoming WS message size (1 MiB) so oversized frames cannot OOM the worker.
	conn.SetReadLimit(1 << 20)

	// Keep leaseID shared across multi-monitor streams of the same grant so
	// AcquireHumanTakeover ref-counts them together, while suffixing sessionID
	// for non-primary displays so WebRTC peers never collide across monitors.
	leaseID := sessionID
	if displayID != "" && !strings.EqualFold(displayID, "primary") && displayID != "0" {
		sessionID = sessionID + ":disp-" + displayID
	}

	if role == RoleHumanTakeover && canInput {
		authz := s.controlGate.AcquireHumanTakeover(leaseID, true)
		if !authz.Allowed {
			role = RoleObserver
			canInput = false
		} else {
			defer s.controlGate.ReleaseHumanTakeover(leaseID)
		}
	}

	sessionStart := time.Now()
	relMS := func() uint32 {
		return uint32(time.Since(sessionStart).Milliseconds())
	}

	var writeMu sync.Mutex
	var ctrlSeq atomic.Uint32
	var activePeer atomic.Pointer[MRDP3WebRTCPeer]
	writeWSBin := func(frame []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteMessage(websocket.BinaryMessage, frame)
	}
	writeBin := func(frame []byte) error {
		if p := activePeer.Load(); p != nil {
			if err := p.SendCtrl(frame); err == nil {
				return nil
			}
		}
		return writeWSBin(frame)
	}
	writeVideoBin := func(frame []byte) error {
		if p := activePeer.Load(); p != nil {
			if err := p.SendVideo(frame); err == nil {
				return nil
			}
		}
		return writeWSBin(frame)
	}
	writeCtrl := func(v any) error {
		raw, err := mrdp.EncodeMRDP3ControlJSON(ctrlSeq.Add(1), v)
		if err != nil {
			return err
		}
		return writeBin(raw)
	}

	isRelay := q.Get("relay") == "1"
	gopSec := 10
	if isRelay {
		gopSec = 15
	}
	bitrateForCodec := func(w int, codecID byte) string {
		base := h264BitrateForWidth(w)
		if isRelay {
			base = h264RelayBitrateForWidth(w)
		}
		bps := parseBitrateStringBPS(base)
		switch codecID {
		case mrdp.MRDP3CodecHEVC:
			bps = uint32(float64(bps) * 0.60) // ~40% bitrate savings at equal visual sharpness
		case mrdp.MRDP3CodecAV1:
			bps = uint32(float64(bps) * 0.50) // ~50% bitrate savings at equal visual sharpness
		}
		if bps < 400_000 {
			bps = 400_000
		}
		return fmt.Sprintf("%dk", bps/1000)
	}
	bitrateFor := func(w int) string {
		return bitrateForCodec(w, mrdp.MRDP3CodecH264)
	}
	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:      targetW,
		Height:     targetH,
		FPS:        fps,
		Bitrate:    bitrateFor(targetW),
		Codec:      detectedCodec,
		GOPSeconds: gopSec,
	})
	if err != nil {
		_ = writeCtrl(map[string]any{"type": "error", "code": "H264_START_FAILED", "message": err.Error()})
		return
	}

	abr := newMRDP3ABR(parseBitrateStringBPS(bitrateFor(targetW)))
	abr.isRelay = isRelay
	var activeEnc atomic.Pointer[H264Encoder]
	activeEnc.Store(enc)
	vddInstalled := IsParsecVDDInstalled()
	caps := []string{"h264", "abr", "polish_rect", "cursor_shape", "inband_resize", "text_commit", "webrtc_udp", "webrtc_inband"}
	_ = writeCtrl(map[string]any{
		"type":          "hello",
		"proto":         "mrdp/3",
		"session_id":    sessionID,
		"webrtc_signal": !isRelay,
		"webrtc_inband": true,
		"display_id":    activeDisplayID,
		"monitors":      monitors,
		"width":         targetW,
		"height":        targetH,
		"device_width":  srcW,
		"device_height": srcH,
		"device_name":   s.executorID,
		"role":          string(role),
		"input":         canInput,
		"codec":         detectedCodec,
		"hw":            enc.IsHardware(),
		"encoder":       enc.EncoderName(),
		"vdd_installed": vddInstalled,
		"caps":          caps,
	})
	if role == RoleHumanTakeover && canInput {
		_ = writeCtrl(map[string]any{"type": "lease", "holder": "you", "input": true})
	}
	log.Printf("[rdpd-mrdp3] ws open display=%s role=%s can_input=%v src=%dx%d target=%dx%d fps=%d hw=%v vdd=%v encoder=%q",
		displayID, role, canInput, srcW, srcH, targetW, targetH, fps, enc.IsHardware(), vddInstalled, enc.EncoderName())

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// If the host is on a headless local console (<=1024x768) and ParsecVDD is
	// installed, automatically attach a virtual display for this session so the
	// user gets a full widescreen DXGI desktop instead of 1024x768.
	var vddStopMu sync.Mutex
	vddStop, vddAttached := StartHeadlessVDDIfNeeded(ctx, srcW, srcH)
	defer func() {
		vddStopMu.Lock()
		fn := vddStop
		vddStopMu.Unlock()
		if fn != nil {
			fn()
		}
	}()

	var (
		gotFirstOutput  atomic.Bool
		lastInputNano   atomic.Int64
		hasCursorPos    atomic.Bool
		lastCursorXBits atomic.Uint64
		lastCursorYBits atomic.Uint64
		activeGen       atomic.Uint64
		videoSeq        atomic.Uint32
		lastVideoSeq    atomic.Uint32
		polishSeq       atomic.Uint32
		liveSrcW        atomic.Int64
		liveSrcH        atomic.Int64
		sentUnits       atomic.Int64
		sentBytes       atomic.Int64
		polishCount     atomic.Int64
		polishDrops     atomic.Int64
		keyReqCount     atomic.Int64
		inputCount      atomic.Int64
		staticSkips     atomic.Int64
		scaleCalls      atomic.Int64
		scaleTotalUS    atomic.Int64
		encCalls        atomic.Int64
		encTotalUS      atomic.Int64
	)
	activeGen.Store(1)
	liveSrcW.Store(int64(srcW))
	liveSrcH.Store(int64(srcH))

	var activeCodecID atomic.Uint32
	activeCodecID.Store(uint32(mrdp.MRDP3CodecH264))
	codecSwitchCh := make(chan byte, 1)

	pumpOutput := func(e *H264Encoder, gen uint64, codecID byte) {
		for {
			select {
			case <-ctx.Done():
				return
			case u, ok := <-e.Output():
				if !ok {
					return
				}
				if activeGen.Load() != gen {
					continue
				}
				gotFirstOutput.Store(true)
				seq := videoSeq.Add(1)
				ts := relMS()
				chunks := mrdp.SplitMRDP3VideoChunks(codecID, seq, ts, u.Key, u.Data, mrdp.MRDP3VideoChunkSize)
				if len(chunks) == 0 {
					continue
				}
				abr.onSend(seq, ts)
				for _, ch := range chunks {
					// Send IDR keyframes over the reliable channel (mrdp-ctrl / WS) so
					// multi-chunk 2K/4K keyframes never drop a packet over UDP; send
					// delta P-frames over unordered UDP (mrdp-video) for zero HOL blocking.
					var sendErr error
					if u.Key {
						sendErr = writeBin(ch)
					} else {
						sendErr = writeVideoBin(ch)
					}
					if sendErr != nil {
						cancel()
						return
					}
					sentBytes.Add(int64(len(ch)))
				}
				lastVideoSeq.Store(seq)
				sentUnits.Add(1)
			}
		}
	}
	go pumpOutput(enc, 1, mrdp.MRDP3CodecH264)

	// Optional 20ms real-time Opus audio push when the display's AudioBackend
	// implements OpusSubscriber (zero CPU overhead when no audio client exists).
	s.mu.Lock()
	audioBackend := s.audios[displayID]
	s.mu.Unlock()
	if opusSub, ok := audioBackend.(OpusSubscriber); ok {
		if ch, unsub := opusSub.SubscribeOpus(); ch != nil {
			go func() {
				defer unsub()
				for {
					select {
					case <-ctx.Done():
						return
					case pkt, ok := <-ch:
						if !ok {
							return
						}
						if err := writeBin(pkt); err != nil {
							cancel()
							return
						}
						sentBytes.Add(int64(len(pkt)))
					}
				}
			}()
		}
	}

	// Independent CursorShape push (even in operate mode -> 0ms native cursor with real shape)
	// and CursorPos push (observer mode only).
	go func() {
		ticker := time.NewTicker(33 * time.Millisecond)
		defer ticker.Stop()
		var lastShapeID uint32
		var lastNX, lastNY uint16
		var lastVis bool
		hasPos := false
		isOperate := role == RoleHumanTakeover && canInput
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if shape, vis := CurrentCursorShape(); vis && shape != nil && shape.ID != lastShapeID {
					lastShapeID = shape.ID
					pkt := mrdp.EncodeMRDP3CursorShape(ctrlSeq.Add(1), shape.ID, shape.HotX, shape.HotY, shape.PNG)
					if err := writeBin(pkt); err != nil {
						cancel()
						return
					}
				}
				if !isOperate {
					fx, fy, vis := CurrentCursorNormalized(int(liveSrcW.Load()), int(liveSrcH.Load()))
					nx, ny := mrdp.NormalizeCoordU16(fx), mrdp.NormalizeCoordU16(fy)
					if hasPos && vis == lastVis && (!vis || (nx == lastNX && ny == lastNY)) {
						continue
					}
					hasPos = true
					lastNX, lastNY, lastVis = nx, ny, vis
					if err := writeBin(mrdp.EncodeMRDP3CursorPos(ctrlSeq.Add(1), nx, ny, vis)); err != nil {
						cancel()
						return
					}
				}
			}
		}
	}()

	// Dedicated ordered input worker so slow SendInput / desktop-switch retries
	// never block the WS reader loop from processing FrameAck or keyframe requests.
	type inputTask struct {
		evs []mrdp.MRDP3InputEvent
		sw  int
		sh  int
	}
	inputCh := make(chan inputTask, 256)
	inputWakeCh := make(chan struct{}, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		prevDesk, hDesk := attachCurrentThreadToInputDesktop()
		defer detachCurrentThreadFromInputDesktop(prevDesk, hDesk)
		for {
			select {
			case <-ctx.Done():
				return
			case task := <-inputCh:
				woke := false
				activeDisplayMu.RLock()
				curDID := activeDisplayID
				activeDisplayMu.RUnlock()
				offX, offY := 0.0, 0.0
				if mon, ok := ResolveMonitor(wk.capture.Monitors(), curDID); ok {
					offX, offY = float64(mon.X), float64(mon.Y)
				}
				for _, ev := range task.evs {
					px := offX + mrdp.UnnormalizeCoordU16(ev.NX, task.sw)
					py := offY + mrdp.UnnormalizeCoordU16(ev.NY, task.sh)
					switch ev.EvType {
					case mrdp.MRDP3InputMove:
						_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{Kind: "move", X: px, Y: py}, nil)
					case mrdp.MRDP3InputDown:
						if err := wk.input.ExecuteAction(ctx, mrdp.BotAction{Kind: "down", X: px, Y: py, Button: int(ev.BtnOrMod)}, nil); err != nil {
							log.Printf("[rdpd-input] down failed at (%.0f,%.0f): %v", px, py, err)
						}
						woke = true
					case mrdp.MRDP3InputUp:
						if err := wk.input.ExecuteAction(ctx, mrdp.BotAction{Kind: "up", X: px, Y: py, Button: int(ev.BtnOrMod)}, nil); err != nil {
							log.Printf("[rdpd-input] up failed at (%.0f,%.0f): %v", px, py, err)
						}
						woke = true
					case mrdp.MRDP3InputWheel:
						_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{Kind: "wheel", X: px, Y: py, DeltaY: float64(ev.DYOrExtra)}, nil)
						woke = true
					case mrdp.MRDP3InputKey:
						if (ev.Flags & mrdp.MRDP3InputFlagKeyDown) == 0 {
							continue
						}
						if code := vkToCode(ev.DXOrVK); code != "" {
							_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{Kind: "key", Code: code}, nil)
							woke = true
						}
					}
					inputCount.Add(1)
				}
				if woke {
					select {
					case inputWakeCh <- struct{}{}:
					default:
					}
				}
			}
		}
	}()

	reconfigCh := make(chan int, 1)
	keyReqCh := make(chan struct{}, 1)

	// Capture -> Encode -> Idle Lossless PolishRect loop.
	go func() {
		defer func() {
			if cur := activeEnc.Load(); cur != nil {
				_ = cur.Close()
			}
		}()
		type frameNotifier interface {
			FrameNotify() <-chan struct{}
		}
		type captureStatsProvider interface {
			CaptureStats() (method string, capMS int64)
		}
		notifier, hasNotifier := wk.capture.(frameNotifier)
		statsProv, hasStatsProv := wk.capture.(captureStatsProvider)

		minInterval := time.Second / time.Duration(fps)
		ticker := time.NewTicker(minInterval)
		defer ticker.Stop()
		statsTicker := time.NewTicker(5 * time.Second)
		defer statsTicker.Stop()

		curTargetW, curTargetH := targetW, targetH
		lastVDDReqW := 0
		scaled := image.NewRGBA(image.Rect(0, 0, curTargetW, curTargetH))
		var gridHash tileGridHasher
		var pendingPolishDirty image.Rectangle
		var lastSnap *FrameSnapshot
		var lastSentAt time.Time
		var lastPolishedAt time.Time
		var lastPolishedSeq uint32
		var polishBackoffUntil time.Time
		hasFrame := false

		trySendPolish := func() {
			if !hasFrame || !gotFirstOutput.Load() || lastSnap == nil {
				return
			}
			now := time.Now()
			if !polishBackoffUntil.IsZero() && now.Before(polishBackoffUntil) {
				return
			}
			baseSeq := lastVideoSeq.Load()
			if baseSeq == 0 || baseSeq == lastPolishedSeq {
				return
			}
			// Rate-limit consecutive PolishRect sends (2.5s cooldown) so a 1Hz
			// blinking cursor or taskbar clock never spams 500KB PNGs every second.
			if !lastPolishedAt.IsZero() && now.Sub(lastPolishedAt) < 2500*time.Millisecond {
				return
			}
			_, rttMS, inflight := abr.snapshot()
			if inflight > 0 || rttMS > 200 {
				return
			}
			// Never stall click-to-display latency behind synchronous PNG encoding.
			if now.UnixNano()-lastInputNano.Load() < int64(500*time.Millisecond) {
				return
			}
			// Pick full frame for <=720p, or a bounded <=640x480 dirty/focus region
			// for 1080p/2K/4K so WAN/relay text snaps to lossless clarity in ~30-90KB.
			curNX := math.Float64frombits(lastCursorXBits.Load())
			curNY := math.Float64frombits(lastCursorYBits.Load())
			rect := choosePolishRect(curTargetW, curTargetH, pendingPolishDirty, hasCursorPos.Load(), curNX, curNY)
			if rect.Empty() {
				return
			}
			var fullImg *image.RGBA
			if lastSnap.Width == curTargetW && lastSnap.Height == curTargetH && len(lastSnap.RGBA) >= curTargetW*curTargetH*4 {
				fullImg = &image.RGBA{
					Pix:    lastSnap.RGBA[:curTargetW*curTargetH*4],
					Stride: curTargetW * 4,
					Rect:   image.Rect(0, 0, curTargetW, curTargetH),
				}
			} else if scaled.Bounds().Dx() == curTargetW && scaled.Bounds().Dy() == curTargetH {
				fullImg = scaled
			} else {
				return
			}
			imgToEncode := fullImg.SubImage(rect)
			var buf bytes.Buffer
			pngEnc := png.Encoder{CompressionLevel: png.BestSpeed}
			p0 := time.Now()
			if err := pngEnc.Encode(&buf, imgToEncode); err != nil {
				lastPolishedSeq = baseSeq
				return
			}
			pngMS := time.Since(p0).Milliseconds()
			if buf.Len() > mrdp.MRDP3MaxPolishRectBytes {
				lastPolishedSeq = baseSeq
				polishBackoffUntil = time.Now().Add(10 * time.Second)
				polishDrops.Add(1)
				log.Printf("[rdpd-mrdp3] polish drop seq=%d rect=%dx%d@%d,%d bytes=%d limit=%d png_ms=%d",
					baseSeq, rect.Dx(), rect.Dy(), rect.Min.X, rect.Min.Y, buf.Len(), mrdp.MRDP3MaxPolishRectBytes, pngMS)
				return
			}
			pkt, err := mrdp.EncodeMRDP3PolishRect(polishSeq.Add(1), baseSeq, uint16(rect.Min.X), uint16(rect.Min.Y), uint16(rect.Dx()), uint16(rect.Dy()), buf.Bytes())
			if err != nil {
				return
			}
			if err := writeBin(pkt); err == nil {
				lastPolishedAt = time.Now()
				lastPolishedSeq = baseSeq
				pendingPolishDirty = image.Rectangle{}
				polishCount.Add(1)
				sentBytes.Add(int64(len(pkt)))
				log.Printf("[rdpd-mrdp3] polish sent seq=%d rect=%dx%d@%d,%d bytes=%d png_ms=%d",
					baseSeq, rect.Dx(), rect.Dy(), rect.Min.X, rect.Min.Y, buf.Len(), pngMS)
			}
		}

		pushFrame := func(force bool) bool {
			snap := wk.capture.LatestFrame()
			if snap == nil || (len(snap.RGBA) == 0 && len(snap.PNG) == 0) {
				return true
			}
			now := time.Now()
			_, rttMS, inflight := abr.snapshot()
			if !force && inflight >= maxInflightFor(fps, rttMS) {
				// Evict stale unacked frames (e.g. lost over UDP WebRTC) so
				// inflight can never deadlock at 4/4 forever.
				staleMS := uint32(500)
				if rttMS > 100 {
					staleMS = uint32(rttMS * 4)
				}
				if abr.evictStale(relMS(), staleMS) > 0 {
					_, rttMS, inflight = abr.snapshot()
					// After UDP packet loss eviction, immediately request a reliable IDR
					// keyframe so the next frame recovers cleanly with zero visual artifacts.
					if activePeer.Load() != nil {
						if cur := activeEnc.Load(); cur != nil {
							cur.RequestKeyFrame()
						}
					}
				}
			}
			if !force && inflight >= maxInflightFor(fps, rttMS) {
				return true // BDP-scaled backpressure: pause until client catches up
			}
			sameContent := snap == lastSnap
			if !force && hasFrame && gotFirstOutput.Load() && sameContent {
				if now.Sub(lastSentAt) >= 500*time.Millisecond {
					trySendPolish()
				}
				return true
			}
			sinceInput := time.Duration(now.UnixNano() - lastInputNano.Load())
			pace, skipStatic := mrdp3FramePace(minInterval, isRelay, rttMS, sinceInput)
			if !force && hasFrame && gotFirstOutput.Load() && !sameContent && now.Sub(lastSentAt) < pace {
				return true
			}

			framePix := scaled.Pix
			if !sameContent || !hasFrame {
				prevSrcW, prevSrcH := int(liveSrcW.Load()), int(liveSrcH.Load())
				if snap.Width > 0 && snap.Height > 0 && len(snap.RGBA) >= snap.Width*snap.Height*4 {
					liveSrcW.Store(int64(snap.Width))
					liveSrcH.Store(int64(snap.Height))
					if prevSrcW > 0 && prevSrcH > 0 && (snap.Width != prevSrcW || snap.Height != prevSrcH) {
						// If the host just dropped to <=1024x768 mid-session (e.g. user
						// disconnected mstsc while MaClaw Remote Control was open), try
						// attaching ParsecVDD immediately so we recover a widescreen desktop.
						if snap.Width <= 1024 && snap.Height <= 768 {
							vddStopMu.Lock()
							if !vddAttached {
								if fn, ok := StartHeadlessVDDIfNeeded(ctx, snap.Width, snap.Height); ok {
									vddStop = fn
									vddAttached = true
								}
							}
							vddStopMu.Unlock()
						}
						// Host desktop resolution changed (e.g. PIN login unlocked from
						// 1024x768 lock screen to full 1080p/2K/4K, or Display Settings
						// changed): automatically reconfigure the encoder to match the
						// new aspect ratio and desired width without reconnecting.
						select {
						case <-reconfigCh:
						default:
						}
						reconfigCh <- desiredW
						nextW := desiredW
						if nextW > snap.Width {
							nextW = snap.Width
						}
						nextH := snap.Height * nextW / snap.Width
						if nextH < 240 {
							nextH = 240
						}
						nextW -= nextW % 2
						nextH -= nextH % 2
						if nextW != curTargetW || nextH != curTargetH {
							// Skip throwaway scaling/encoding on the transition frame;
							// reconfigCh will rebuild the encoder on the next select tick.
							return true
						}
					}
					rawPix := snap.RGBA[:snap.Width*snap.Height*4]
					// Run the 0.15ms tile-grid diff on rawPix BEFORE scaling so
					// idle static frames skip both 20-80ms CPU scaling and encoding.
					if !force && hasFrame && gotFirstOutput.Load() {
						changed, srcDirty := gridHash.Update(rawPix, snap.Width, snap.Height)
						if !srcDirty.Empty() {
							dstDirty := scaleDirtyRect(srcDirty, snap.Width, snap.Height, curTargetW, curTargetH)
							if !dstDirty.Empty() {
								if pendingPolishDirty.Empty() {
									pendingPolishDirty = dstDirty
								} else {
									pendingPolishDirty = pendingPolishDirty.Union(dstDirty)
								}
							}
						}
						if !changed && skipStatic {
							lastSnap = snap
							staticSkips.Add(1)
							if now.Sub(lastSentAt) >= 500*time.Millisecond {
								trySendPolish()
							}
							return true
						}
					} else {
						_, _ = gridHash.Update(rawPix, snap.Width, snap.Height)
					}
					if snap.Width == curTargetW && snap.Height == curTargetH {
						framePix = rawPix
					} else if snap.Width == curTargetW*2 && snap.Height == curTargetH*2 {
						if scaled.Bounds().Dx() != curTargetW || scaled.Bounds().Dy() != curTargetH {
							scaled = image.NewRGBA(image.Rect(0, 0, curTargetW, curTargetH))
							framePix = scaled.Pix
						}
						st0 := time.Now()
						downsample2xRGBA(rawPix, snap.Width, scaled.Pix, curTargetW, curTargetH)
						scaleCalls.Add(1)
						scaleTotalUS.Add(time.Since(st0).Microseconds())
					} else {
						if scaled.Bounds().Dx() != curTargetW || scaled.Bounds().Dy() != curTargetH {
							scaled = image.NewRGBA(image.Rect(0, 0, curTargetW, curTargetH))
							framePix = scaled.Pix
						}
						st0 := time.Now()
						src := &image.RGBA{Pix: rawPix, Stride: snap.Width * 4, Rect: image.Rect(0, 0, snap.Width, snap.Height)}
						scaleRGBAParallel(src, scaled)
						scaleCalls.Add(1)
						scaleTotalUS.Add(time.Since(st0).Microseconds())
					}
				} else {
					img, _, decErr := image.Decode(bytes.NewReader(snap.PNG))
					if decErr != nil {
						return true
					}
					b := img.Bounds()
					if b.Dx() > 0 && b.Dy() > 0 {
						liveSrcW.Store(int64(b.Dx()))
						liveSrcH.Store(int64(b.Dy()))
					}
					if scaled.Bounds().Dx() != curTargetW || scaled.Bounds().Dy() != curTargetH {
						scaled = image.NewRGBA(image.Rect(0, 0, curTargetW, curTargetH))
						framePix = scaled.Pix
					}
					if b.Dx() == curTargetW && b.Dy() == curTargetH {
						draw.Draw(scaled, scaled.Bounds(), img, b.Min, draw.Src)
					} else {
						xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), img, b, draw.Src, nil)
					}
				}
				lastSnap = snap
				hasFrame = true
			} else if snap.Width == curTargetW && snap.Height == curTargetH && len(snap.RGBA) >= curTargetW*curTargetH*4 {
				// Native-resolution frames skip copying into scaled.Pix; point directly
				// to snap.RGBA on forced keyframe re-encodes so we never emit a black frame.
				framePix = snap.RGBA[:curTargetW*curTargetH*4]
			}

			if len(framePix) < curTargetW*curTargetH*4 {
				return true
			}
			t0 := time.Now()
			if err := enc.WriteRGBA(framePix); err != nil {
				cancel()
				return false
			}
			encCalls.Add(1)
			encTotalUS.Add(time.Since(t0).Microseconds())
			lastSentAt = now
			return true
		}

		if !pushFrame(true) {
			return
		}
		for {
			var notifyCh <-chan struct{}
			if hasNotifier {
				notifyCh = notifier.FrameNotify()
			}
			select {
			case <-ctx.Done():
				return
			case <-keyReqCh:
				keyReqCount.Add(1)
				abr.resetInflight()
				if cur := activeEnc.Load(); cur != nil {
					cur.RequestKeyFrame()
				}
				if !pushFrame(true) {
					return
				}
			case <-inputWakeCh:
				if !pushFrame(false) {
					return
				}
			case nextCodecID := <-codecSwitchCh:
				if byte(activeCodecID.Load()) == nextCodecID {
					continue
				}
				targetCodecName := detectedCodec
				switch nextCodecID {
				case mrdp.MRDP3CodecHEVC:
					targetCodecName = "hevc_mf"
				case mrdp.MRDP3CodecAV1:
					targetCodecName = "av1_mf"
				default:
					nextCodecID = mrdp.MRDP3CodecH264
				}
				newBR := bitrateForCodec(curTargetW, nextCodecID)
				newEnc, startErr := StartH264Encoder(H264EncoderConfig{
					Width: curTargetW, Height: curTargetH, FPS: fps, Bitrate: newBR, Codec: targetCodecName, GOPSeconds: gopSec,
				})
				if startErr != nil {
					log.Printf("[rdpd-mrdp3] codec switch to %s failed (staying on current): %v", targetCodecName, startErr)
					continue
				}
				gen := activeGen.Add(1)
				activeCodecID.Store(uint32(nextCodecID))
				go pumpOutput(newEnc, gen, nextCodecID)
				oldEnc := enc
				enc = newEnc
				activeEnc.Store(newEnc)
				go oldEnc.Close()
				abr.setCap(parseBitrateStringBPS(newBR))
				abr.resetInflight()
				gridHash.Reset()
				pendingPolishDirty = image.Rectangle{}
				lastPolishedAt = time.Time{}
				lastPolishedSeq = 0
				polishBackoffUntil = time.Time{}
				log.Printf("[rdpd-mrdp3] codec switched to %s (%dx%d bitrate=%s hw=%v encoder=%q)",
					targetCodecName, curTargetW, curTargetH, newBR, enc.IsHardware(), enc.EncoderName())
				if !pushFrame(true) {
					return
				}
			case reqW := <-reconfigCh:
				if reqW >= 320 && reqW <= 3840 {
					desiredW = reqW
				}
				sw, sh := int(liveSrcW.Load()), int(liveSrcH.Load())
				if sw <= 0 || sh <= 0 {
					sw, sh = srcW, srcH
				}
				newW := reqW
				if newW < 320 {
					newW = 320
				}
				if newW > 3840 {
					newW = 3840
				}
				// When ParsecVDD virtual display is active and the user selects any
				// preset (720p/1080p/2K/4K) different from the current virtual display
				// width, switch the virtual monitor natively via ChangeDisplaySettingsExW.
				// Native Windows rendering at 1920x1080 / 2560x1440 eliminates software
				// downscale blur (scale_ms=0) and cuts DXGI capture time dramatically.
				if newW != sw && IsHeadlessVDDActive() {
					var wantW, wantH int
					switch {
					case newW >= 3840:
						wantW, wantH = 3840, 2160
					case newW >= 2560:
						wantW, wantH = 2560, 1440
					case newW >= 1920:
						wantW, wantH = 1920, 1080
					default:
						wantW, wantH = 1280, 720
					}
					if (wantW != sw || wantH != sh) && wantW != lastVDDReqW {
						lastVDDReqW = wantW
						if actW, actH, err := SetPrimaryDisplayResolution(wantW, wantH); err == nil {
							// If the driver picked a close native mode (e.g. 1366x768 or
							// 1600x900 for 1280x720, within 30% of requested width), align
							// desiredW to actW for razor-sharp 1:1 native text. If the
							// smallest mode is much wider (e.g. 1920x1080), still switch
							// the virtual monitor down to cut downscale ratio while keeping
							// desiredW=newW to honor the lower-bandwidth preset.
							if actW <= newW*13/10 {
								desiredW = actW
								newW = actW
							}
							if actW != sw || actH != sh {
								// Wait for capture to deliver real frames at (actW, actH);
								// pushFrame will detect snap.Width==actW and auto-reconfigure.
								continue
							}
						} else {
							log.Printf("[rdpd-mrdp3] virtual display resize to %dx%d skipped: %v", wantW, wantH, err)
						}
					}
				} else if newW == sw {
					lastVDDReqW = 0
				}
				if newW > sw {
					newW = sw
				}
				newH := sh * newW / sw
				if newH > 2160 {
					// Cap portrait 2K/4K heights (e.g. 1440x2560 -> 1214x2160) so
					// CMSH264EncoderMFT (max height ~2304) never fails to start.
					newH = 2160
					newW = sw * newH / sh
				}
				if newH < 240 {
					newH = 240
				}
				newW -= newW % 2
				newH -= newH % 2
				if newW == curTargetW && newH == curTargetH {
					continue
				}
				curCodecID := byte(activeCodecID.Load())
				curCodecName := detectedCodec
				if curCodecID == mrdp.MRDP3CodecHEVC {
					curCodecName = "hevc_mf"
				} else if curCodecID == mrdp.MRDP3CodecAV1 {
					curCodecName = "av1_mf"
				}
				newBR := bitrateForCodec(newW, curCodecID)
				newEnc, startErr := StartH264Encoder(H264EncoderConfig{
					Width: newW, Height: newH, FPS: fps, Bitrate: newBR, Codec: curCodecName, GOPSeconds: gopSec,
				})
				if startErr != nil {
					log.Printf("[rdpd-mrdp3] set_resolution %dx%d bitrate=%s failed: %v", newW, newH, newBR, startErr)
					continue
				}
				gen := activeGen.Add(1)
				go pumpOutput(newEnc, gen, curCodecID)
				oldEnc := enc
				enc = newEnc
				activeEnc.Store(newEnc)
				go oldEnc.Close()
				abr.setCap(parseBitrateStringBPS(newBR))
				abr.resetInflight()
				curTargetW, curTargetH = newW, newH
				log.Printf("[rdpd-mrdp3] set_resolution %dx%d bitrate=%s hw=%v encoder=%q",
					curTargetW, curTargetH, newBR, enc.IsHardware(), enc.EncoderName())
				scaled = &image.RGBA{}
				gridHash.Reset()
				pendingPolishDirty = image.Rectangle{}
				hasFrame = false
				lastSnap = nil
				lastPolishedAt = time.Time{}
				lastPolishedSeq = 0
				polishBackoffUntil = time.Time{}
				gotFirstOutput.Store(false)
				_ = writeCtrl(map[string]any{
					"type": "hello", "proto": "mrdp/3",
					"width": curTargetW, "height": curTargetH,
					"device_width": sw, "device_height": sh,
					"role": string(role), "input": canInput,
					"hw": enc.IsHardware(), "encoder": enc.EncoderName(),
				})
				if !pushFrame(true) {
					return
				}
			case <-statsTicker.C:
				units := sentUnits.Swap(0)
				nBytes := sentBytes.Swap(0)
				calls := encCalls.Swap(0)
				totUS := encTotalUS.Swap(0)
				pol := polishCount.Swap(0)
				polDrop := polishDrops.Swap(0)
				kReq := keyReqCount.Swap(0)
				inCnt := inputCount.Swap(0)
				sSkip := staticSkips.Swap(0)
				sCalls := scaleCalls.Swap(0)
				sTotUS := scaleTotalUS.Swap(0)
				avgScaleMS := 0.0
				if sCalls > 0 {
					avgScaleMS = float64(sTotUS) / float64(sCalls) / 1000.0
				}
				avgEncMS := 0.0
				if calls > 0 {
					avgEncMS = float64(totUS) / float64(calls) / 1000.0
				}
				capMethod := "unknown"
				var capMS int64
				if hasStatsProv {
					capMethod, capMS = statsProv.CaptureStats()
				}
				bps, rttMS, inflight := abr.snapshot()
				fpsX10 := int(float64(units)*10.0/5.0 + 0.5)
				bitrateKBPS := int(float64(nBytes) * 8.0 / 5000.0)
				transport := "lan_ws"
				if activePeer.Load() != nil {
					transport = "webrtc_udp"
				} else if isRelay {
					transport = "hub_relay"
				}
				log.Printf("[rdpd-mrdp3] stats target=%dx%d fps=%.1f cap_ms=%d scale_ms=%.1f enc_ms=%.1f rtt_ms=%d inflight=%d/%d abr_kbps=%d kb/s=%d polish=%d/%d key_req=%d inputs=%d skips=%d transport=%s method=%s hw=%v",
					curTargetW, curTargetH, float64(fpsX10)/10.0, capMS, avgScaleMS, avgEncMS, rttMS, inflight, maxInflightFor(fps, rttMS), bps/1000, bitrateKBPS, pol, polDrop, kReq, inCnt, sSkip, transport, capMethod, enc.IsHardware())
				s.mu.Lock()
				ms := s.metrics
				s.mu.Unlock()
				if ms != nil {
					codecTag := "h264"
					if byte(activeCodecID.Load()) == mrdp.MRDP3CodecHEVC {
						codecTag = "hevc"
					} else if byte(activeCodecID.Load()) == mrdp.MRDP3CodecAV1 {
						codecTag = "av1"
					}
					_ = ms.Record(StreamMetricRow{
						RecordedAtMS:   time.Now().UnixMilli(),
						SessionID:      sessionID,
						Transport:      transport,
						CaptureMethod:  capMethod,
						Codec:          codecTag,
						EncoderName:    enc.EncoderName(),
						HWEncode:       enc.IsHardware(),
						Width:          curTargetW,
						Height:         curTargetH,
						FPSx10:         fpsX10,
						BitrateKBPS:    bitrateKBPS,
						CapMS:          capMS,
						EncMSx10:       int(avgEncMS*10.0 + 0.5),
						NetRTTMS:       rttMS,
						InflightFrames: inflight,
						PolishFrames:   int(pol),
					})
				}
			case <-notifyCh:
				if !pushFrame(false) {
					return
				}
			case <-ticker.C:
				if !pushFrame(false) {
					return
				}
			}
		}
	}()

	// Shared binary MRDP/3 frame dispatcher used by BOTH the WebSocket reader
	// loop and the WebRTC mrdp-ctrl DataChannel when UDP P2P is active.
	var dispatchMRDP3Frame func(raw []byte)
	dispatchMRDP3Frame = func(raw []byte) {
		h, payload, err := mrdp.DecodeMRDP3Frame(raw)
		if err != nil {
			return
		}
		switch h.MsgType {
		case mrdp.MRDP3MsgFrameAck:
			if newBPS, changed := abr.onAck(h.Seq, h.Aux, relMS(), time.Now()); changed {
				if cur := activeEnc.Load(); cur != nil {
					cur.SetBitrate(newBPS)
				}
			}
		case mrdp.MRDP3MsgInputBatch:
			lastInputNano.Store(time.Now().UnixNano())
			authz := s.controlGate.AuthorizeInput(role, leaseID, canInput)
			if !authz.Allowed {
				_ = writeCtrl(map[string]any{"type": "error", "code": authz.Code, "message": authz.Message})
				return
			}
			evs, err := mrdp.DecodeMRDP3InputBatch(payload)
			if err != nil || wk.input == nil || len(evs) == 0 {
				return
			}
			sw, sh := int(liveSrcW.Load()), int(liveSrcH.Load())
			urgent := false
			for _, ev := range evs {
				if ev.EvType == mrdp.MRDP3InputMove || ev.EvType == mrdp.MRDP3InputDown || ev.EvType == mrdp.MRDP3InputUp || ev.EvType == mrdp.MRDP3InputWheel {
					lastCursorXBits.Store(math.Float64bits(float64(ev.NX) / 65535.0))
					lastCursorYBits.Store(math.Float64bits(float64(ev.NY) / 65535.0))
					hasCursorPos.Store(true)
				}
				if ev.EvType != mrdp.MRDP3InputMove {
					urgent = true
				}
			}
			task := inputTask{evs: evs, sw: sw, sh: sh}
			if urgent {
				select {
				case inputCh <- task:
				case <-time.After(20 * time.Millisecond):
				case <-ctx.Done():
					return
				}
			} else {
				select {
				case inputCh <- task:
				default:
					// Drop stale move bursts when input worker is saturated.
				}
			}
		case mrdp.MRDP3MsgTextCommit:
			lastInputNano.Store(time.Now().UnixNano())
			if authz := s.controlGate.AuthorizeInput(role, leaseID, canInput); authz.Allowed && wk.input != nil && len(payload) > 0 {
				_ = wk.input.TextCommit(ctx, mrdp.TextCommit{TextUTF8: string(payload)})
			}
		case mrdp.MRDP3MsgControlJSON:
			var ctrl struct {
				Type            string   `json:"type"`
				Width           int      `json:"width"`
				DisplayID       string   `json:"display_id"`
				Codecs          []string `json:"codecs"`
				PreferTrueColor bool     `json:"prefer_true_color"`
				ClientIsRDP     bool     `json:"client_is_rdp"`
				SDP             string   `json:"sdp"`
				Candidate       string   `json:"candidate"`
				SDPMid          string   `json:"sdp_mid"`
				SDPMLineIndex   *int     `json:"sdp_mline_index"`
			}
			if json.Unmarshal(payload, &ctrl) != nil {
				return
			}
			switch ctrl.Type {
			case "webrtc_offer":
				if strings.TrimSpace(ctrl.SDP) == "" || len(ctrl.SDP) > maxMRDP3SignalSDPLen {
					return
				}
				sdpOffer := ctrl.SDP
				go func() {
					if ctx.Err() != nil {
						return
					}
					var peer *MRDP3WebRTCPeer
					var pErr error
					peer, pErr = NewMRDP3WebRTCPeer(WebRTCPeerConfig{
						SessionID: sessionID,
						ICEServers: []webrtc.ICEServer{
							{URLs: []string{"stun:stun.miwifi.com:3478", "stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"}},
						},
						OnCtrlFrame: dispatchMRDP3Frame,
						OnCandidate: func(env mrdp.WebRTCSignalEnvelope) {
							if ctx.Err() != nil {
								return
							}
							if raw, err := mrdp.EncodeMRDP3ControlJSON(ctrlSeq.Add(1), map[string]any{
								"type":            "webrtc_ice_candidate",
								"session_id":      sessionID,
								"candidate":       env.Candidate,
								"sdp_mid":         env.SDPMid,
								"sdp_mline_index": env.SDPMLineIx,
							}); err == nil {
								_ = writeWSBin(raw)
							}
						},
						OnState: func(st webrtc.PeerConnectionState) {
							switch st {
							case webrtc.PeerConnectionStateConnected:
								activePeer.Store(peer)
								log.Printf("[rdpd-mrdp3] session=%s NAT hole-punch succeeded -> WebRTC UDP P2P active", sessionID)
								select {
								case keyReqCh <- struct{}{}:
								default:
								}
							case webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
								if activePeer.CompareAndSwap(peer, nil) {
									log.Printf("[rdpd-mrdp3] session=%s WebRTC UDP dropped (%s) -> seamless WS fallback", sessionID, st.String())
								}
								if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
									s.removeWebRTCPeerIfMatch(sessionID, peer)
								}
							}
						},
					})
					if pErr != nil {
						log.Printf("[rdpd-mrdp3] session=%s inband WebRTC init failed: %v", sessionID, pErr)
						return
					}
					s.mu.Lock()
					if s.webrtcPeers == nil {
						s.webrtcPeers = map[string]*MRDP3WebRTCPeer{}
					}
					_, exists := s.webrtcPeers[sessionID]
					if !exists && len(s.webrtcPeers) >= maxMRDP3WebRTCSessions {
						s.mu.Unlock()
						_ = peer.Close()
						return
					}
					old := s.webrtcPeers[sessionID]
					s.webrtcPeers[sessionID] = peer
					s.mu.Unlock()
					if old != nil {
						_ = old.Close()
					}
					ans, aErr := peer.AcceptOffer(sdpOffer)
					if aErr != nil {
						log.Printf("[rdpd-mrdp3] session=%s inband WebRTC AcceptOffer failed: %v", sessionID, aErr)
						s.removeWebRTCPeerIfMatch(sessionID, peer)
						return
					}
					if ctx.Err() != nil {
						s.removeWebRTCPeerIfMatch(sessionID, peer)
						return
					}
					if raw, err := mrdp.EncodeMRDP3ControlJSON(ctrlSeq.Add(1), map[string]any{
						"type":       "webrtc_answer",
						"session_id": sessionID,
						"sdp":        ans.SDP,
					}); err == nil {
						_ = writeWSBin(raw)
					}
				}()
			case "webrtc_ice_candidate":
				if len(ctrl.Candidate) == 0 || len(ctrl.Candidate) > maxMRDP3SignalCandLen {
					return
				}
				s.mu.Lock()
				peer := s.webrtcPeers[sessionID]
				s.mu.Unlock()
				if peer != nil {
					_ = peer.AddICECandidate(mrdp.WebRTCSignalEnvelope{
						Kind:       mrdp.WebRTCSignalCandidate,
						SessionID:  sessionID,
						Candidate:  ctrl.Candidate,
						SDPMid:     ctrl.SDPMid,
						SDPMLineIx: ctrl.SDPMLineIndex,
					})
				}
			case "webrtc_close":
				activePeer.Store(nil)
				s.removeWebRTCPeer(sessionID)
			case "client_hello":
				hostCodecs := []string{"h264"}
				hwEnc := false
				if cur := activeEnc.Load(); cur != nil && cur.IsHardware() {
					hostCodecs = append(hostCodecs, "h264_hw")
					hwEnc = true
				}
				for _, adv := range ProbeMFHardwareCodecs() {
					hostCodecs = append(hostCodecs, adv)
					hwEnc = true
				}
				pref := mrdp.NegotiateMRDP3Codec(ctrl.Codecs, hostCodecs, ctrl.PreferTrueColor, ctrl.ClientIsRDP)
				_ = writeCtrl(map[string]any{
					"type":            "codec_selected",
					"proto":           "mrdp/3",
					"codec_id":        pref.CodecID,
					"codec":           pref.Name,
					"web_codec":       pref.WebCodec,
					"true_color":      pref.TrueColor,
					"hardware_decode": pref.Hardware,
					"hardware_encode": hwEnc,
				})
				if pref.CodecID == mrdp.MRDP3CodecHEVC || pref.CodecID == mrdp.MRDP3CodecAV1 {
					select {
					case codecSwitchCh <- pref.CodecID:
					default:
					}
				}
			case "ping":
				_ = writeCtrl(map[string]any{"type": "pong"})
			case "request_keyframe":
				select {
				case keyReqCh <- struct{}{}:
				default:
				}
			case "set_display":
				nextID := strings.TrimSpace(ctrl.DisplayID)
				if nextID != "" {
					mons := wk.capture.Monitors()
					if mon, ok := ResolveMonitor(mons, nextID); ok {
						activeDisplayMu.Lock()
						activeDisplayID = mon.ID
						activeDisplayMu.Unlock()
						if ds, ok := wk.capture.(displaySwitcher); ok {
							ds.SetDisplayID(mon.ID)
						}
						_ = writeCtrl(map[string]any{
							"type":       "hello",
							"proto":      "mrdp/3",
							"display_id": mon.ID,
							"monitors":   mons,
						})
						select {
						case keyReqCh <- struct{}{}:
						default:
						}
					}
				}
			case "set_resolution":
				if ctrl.Width >= 320 {
					select {
					case <-reconfigCh:
					default:
					}
					reconfigCh <- ctrl.Width
				}
			}
		}
	}

	// Register this session so POST /v1/mrdp3/webrtc/signal with the same
	// session_id upgrades video + control to UDP P2P DataChannels seamlessly.
	s.mu.Lock()
	if s.mrdp3Sessions == nil {
		s.mrdp3Sessions = map[string]*mrdp3SessionBridge{}
	}
	s.mrdp3Sessions[sessionID] = &mrdp3SessionBridge{
		attachPeer: func(peer *MRDP3WebRTCPeer) {
			activePeer.Store(peer)
			if peer != nil {
				log.Printf("[rdpd-mrdp3] session=%s upgraded to WebRTC UDP P2P DataChannel", sessionID)
				select {
				case keyReqCh <- struct{}{}:
				default:
				}
			} else {
				log.Printf("[rdpd-mrdp3] session=%s fell back to WebSocket transport", sessionID)
			}
		},
		onCtrl: dispatchMRDP3Frame,
	}
	s.mu.Unlock()
	defer func() {
		activePeer.Store(nil)
		s.mu.Lock()
		delete(s.mrdp3Sessions, sessionID)
		s.mu.Unlock()
		s.removeWebRTCPeer(sessionID)
	}()

	// Reader loop: strictly binary MRDP/3 frames (zero JSON hot path).
	for {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			cancel()
			return
		}
		if msgType != websocket.BinaryMessage {
			continue
		}
		dispatchMRDP3Frame(raw)
	}
}
