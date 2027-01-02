package rdprelay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/gorilla/websocket"
)

func TestDeriveAndTicketRoundTrip(t *testing.T) {
	pwd, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword: %v", err)
	}
	if err := ValidatePassword(pwd); err != nil {
		t.Fatalf("ValidatePassword failed for generated pwd: %v", err)
	}
	if err := ValidatePassword("short"); err == nil {
		t.Fatal("expected weak password rejection")
	}
	salt, err := GenerateSalt()
	if err != nil {
		t.Fatalf("GenerateSalt: %v", err)
	}
	keys, err := DeriveAllKeys(pwd, salt)
	if err != nil {
		t.Fatalf("DeriveAllKeys: %v", err)
	}
	now := time.Now()
	tok, err := SignTicket(keys.Ticket, RelayTicket{
		RoomID:     "room-1",
		GrantID:    "grant-1",
		Role:       RoleViewer,
		Permission: PermOperate,
		PwdVer:     2,
		ExpUnixMS:  now.Add(5 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("SignTicket: %v", err)
	}
	got, err := VerifyTicket(keys.Ticket, tok, 2, now)
	if err != nil {
		t.Fatalf("VerifyTicket: %v", err)
	}
	if got.RoomID != "room-1" || got.PwdVer != 2 {
		t.Fatalf("unexpected ticket: %+v", got)
	}
	if _, err := VerifyTicket(keys.Ticket, tok, 3, now); err == nil {
		t.Fatal("expected old pwd_ver ticket to be rejected")
	}
	if _, err := VerifyTicket(keys.Ticket, tok, 2, now.Add(6*time.Minute)); err == nil {
		t.Fatal("expected expired ticket to be rejected")
	}
}

func TestMRDP3LaneQueueFrameUnitEviction(t *testing.T) {
	q := NewMRDP3LaneQueue(8, 120, 10)
	// Frame seq=1 (delta): 2 chunks of 30 bytes = 60 bytes
	f1c1 := mrdp.EncodeMRDP3Frame(mrdp.MRDP3MsgVideoChunk, 0, mrdp.MRDP3CodecH264, 1, 0, make([]byte, 14))
	f1c2 := mrdp.EncodeMRDP3Frame(mrdp.MRDP3MsgVideoChunk, 0, mrdp.MRDP3CodecH264, 1, 0, make([]byte, 14))
	info1, err := InspectMRDP3(f1c1)
	if err != nil {
		t.Fatalf("InspectMRDP3: %v", err)
	}
	if !q.Push(info1, f1c1) || !q.Push(info1, f1c2) {
		t.Fatal("expected frame 1 chunks to enqueue")
	}
	// Frame seq=2 (delta): 3 chunks of 30 bytes -> 3rd overflows 120B, dropping seq=2 atomically
	f2 := mrdp.EncodeMRDP3Frame(mrdp.MRDP3MsgVideoChunk, 0, mrdp.MRDP3CodecH264, 2, 0, make([]byte, 14))
	info2, _ := InspectMRDP3(f2)
	if !q.Push(info2, f2) || !q.Push(info2, f2) {
		t.Fatal("expected first two chunks of seq=2 to enqueue (total 120B)")
	}
	if q.Push(info2, f2) {
		t.Fatal("expected 3rd chunk of seq=2 to drop")
	}
	// Keyframe seq=3 should evict non-key frames and enqueue cleanly.
	f3 := mrdp.EncodeMRDP3Frame(mrdp.MRDP3MsgVideoChunk, mrdp.MRDP3FlagKeyframe, mrdp.MRDP3CodecH264, 3, 0, make([]byte, 14))
	info3, _ := InspectMRDP3(f3)
	if !q.Push(info3, f3) {
		t.Fatal("expected keyframe seq=3 to evict delta frames and enqueue")
	}
	// Control message must preempt video in Pop().
	ctrl := mrdp.EncodeMRDP3FrameAck(9, 100)
	ctrlInfo, _ := InspectMRDP3(ctrl)
	if !q.Push(ctrlInfo, ctrl) {
		t.Fatal("expected ctrl frame to enqueue")
	}
	first, ok := q.Pop()
	if !ok {
		t.Fatal("expected ctrl frame")
	}
	h, _, _ := mrdp.DecodeMRDP3Frame(first)
	if h.MsgType != mrdp.MRDP3MsgFrameAck {
		t.Fatalf("expected FrameAck first, got 0x%02x", h.MsgType)
	}
	second, ok := q.Pop()
	if !ok {
		t.Fatal("expected keyframe second")
	}
	h2, _, _ := mrdp.DecodeMRDP3Frame(second)
	if h2.Seq != 3 {
		t.Fatalf("expected keyframe seq=3, got seq=%d", h2.Seq)
	}
}

func TestInspectRejectsNonMRDP3(t *testing.T) {
	bad := make([]byte, 16)
	bad[0] = 0x02 // deprecated MRDP/2
	if _, err := InspectMRDP3(bad); err == nil {
		t.Fatal("expected MRDP/2 frame to be rejected")
	}
}

func TestEngineEndToEndAndObserverBlock(t *testing.T) {
	salt, _ := GenerateSalt()
	keys, _ := DeriveAllKeys("TestRelayPwd123!", salt)

	eng := NewEngine(Config{
		NodeID:      "node-test",
		Version:     "1.0.0",
		MaxRooms:    4,
		PairTimeout: 5 * time.Second,
		KeysProvider: func() ([]byte, int, error) {
			return keys.Ticket, 1, nil
		},
	})
	defer eng.CloseAll()

	mux := http.NewServeMux()
	eng.RegisterDataRoutes(mux, "/v1/relay")
	mux.HandleFunc("GET /healthz", eng.HealthHandler(func() (string, string) { return salt, "deadbeef" }))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")
	now := time.Now()
	hostTok, _ := SignTicket(keys.Ticket, RelayTicket{
		RoomID: "rm-1", GrantID: "g-1", Role: RoleHost, Permission: PermOperate, PwdVer: 1, ExpUnixMS: now.Add(time.Minute).UnixMilli(),
	})
	viewTok, _ := SignTicket(keys.Ticket, RelayTicket{
		RoomID: "rm-1", GrantID: "g-1", Role: RoleObserver, Permission: PermView, PwdVer: 1, ExpUnixMS: now.Add(time.Minute).UnixMilli(),
	})

	hostConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/v1/relay/host?ticket="+hostTok, nil)
	if err != nil {
		t.Fatalf("host dial: %v", err)
	}
	defer hostConn.Close()

	viewConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/v1/relay/viewer?ticket="+viewTok, nil)
	if err != nil {
		t.Fatalf("viewer dial: %v", err)
	}
	defer viewConn.Close()

	// Wait briefly for pairing goroutines to start.
	time.Sleep(50 * time.Millisecond)

	// Observer tries to inject InputBatch -> must be dropped at relay.
	inputFrame := mrdp.EncodeMRDP3InputBatch(1, 10, []mrdp.MRDP3InputEvent{{EvType: mrdp.MRDP3InputMove, NX: 100, NY: 200}})
	if err := viewConn.WriteMessage(websocket.BinaryMessage, inputFrame); err != nil {
		t.Fatalf("viewer write input: %v", err)
	}
	// Observer sends FrameAck -> must be forwarded.
	ackFrame := mrdp.EncodeMRDP3FrameAck(1, 10)
	if err := viewConn.WriteMessage(websocket.BinaryMessage, ackFrame); err != nil {
		t.Fatalf("viewer write ack: %v", err)
	}

	_ = hostConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, got, err := hostConn.ReadMessage()
	if err != nil {
		t.Fatalf("host read: %v", err)
	}
	h, _, err := mrdp.DecodeMRDP3Frame(got)
	if err != nil {
		t.Fatalf("host decode: %v", err)
	}
	if h.MsgType != mrdp.MRDP3MsgFrameAck {
		t.Fatalf("expected observer input to be dropped and FrameAck forwarded, got 0x%02x", h.MsgType)
	}

	// Host sends video keyframe -> viewer receives it.
	vid := mrdp.EncodeMRDP3Frame(mrdp.MRDP3MsgVideoChunk, mrdp.MRDP3FlagKeyframe, mrdp.MRDP3CodecH264, 42, 100, []byte("hello-video"))
	if err := hostConn.WriteMessage(websocket.BinaryMessage, vid); err != nil {
		t.Fatalf("host write video: %v", err)
	}
	_ = viewConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, vgot, err := viewConn.ReadMessage()
	if err != nil {
		t.Fatalf("viewer read: %v", err)
	}
	vh, payload, err := mrdp.DecodeMRDP3Frame(vgot)
	if err != nil || vh.Seq != 42 || string(payload) != "hello-video" {
		t.Fatalf("unexpected video frame: hdr=%+v payload=%q err=%v", vh, string(payload), err)
	}

	if stats := eng.Stats(); stats.DroppedInputs != 1 {
		t.Fatalf("expected 1 dropped observer input, got %d", stats.DroppedInputs)
	}
	if kicked := eng.KickGrant("g-1"); kicked != 1 {
		t.Fatalf("expected KickGrant to close 1 room, got %d", kicked)
	}
}

func TestNonceGuardAntiReplay(t *testing.T) {
	g := NewNonceGuard(60 * time.Second)
	now := time.Now()
	ts := time.Unix(now.Unix(), 0).Format("2006")
	_ = ts
	nowStr := now.Unix()
	if !g.Accept(strconvInt(nowStr), "nonce-12345678", now) {
		t.Fatal("first nonce should pass")
	}
	if g.Accept(strconvInt(nowStr), "nonce-12345678", now) {
		t.Fatal("replayed nonce must be rejected")
	}
	if g.Accept(strconvInt(nowStr-120), "nonce-87654321", now) {
		t.Fatal("stale timestamp must be rejected")
	}
}

func strconvInt(v int64) string {
	const digits = "0123456789"
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = digits[v%10]
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
