package mrdp

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	in := Frame{
		Header: Header{
			Channel:     ChanVideo,
			MsgType:     MsgVideoFrame,
			Flags:       FlagKeyframe | FlagUrgent,
			Seq:         42,
			TimestampUS: 123456,
		},
		Payload: []byte("annexb-nal-unit"),
	}
	raw, err := EncodeFrame(in)
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	if len(raw) != HeaderSize+len(in.Payload) {
		t.Fatalf("unexpected encoded len: %d", len(raw))
	}
	out, err := DecodeFrame(raw)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if out.Header.Version != Version || out.Header.Channel != ChanVideo || out.Header.MsgType != MsgVideoFrame ||
		out.Header.Flags != (FlagKeyframe|FlagUrgent) || out.Header.Seq != 42 || out.Header.TimestampUS != 123456 ||
		!bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("round-trip mismatch: %+v", out)
	}

	var buf bytes.Buffer
	if err := WriteFrame(&buf, in); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	out2, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !bytes.Equal(out2.Payload, in.Payload) || out2.Header.Seq != 42 {
		t.Fatalf("stream round-trip mismatch: %+v", out2)
	}
}

func TestDecodeHeaderRejectsBadVersion(t *testing.T) {
	var hdr [HeaderSize]byte
	hdr[0] = 0x01
	if _, err := DecodeHeader(hdr[:]); !errors.Is(err, ErrBadVersion) {
		t.Fatalf("expected ErrBadVersion, got %v", err)
	}
}

func TestLeaseMachineTransitions(t *testing.T) {
	lm := NewLeaseMachine("t1", "u1", "bot-a")
	ev, err := lm.ClaimBot("bot-a", time.Minute)
	if err != nil || ev.ToState != LeaseBotActive {
		t.Fatalf("ClaimBot failed: ev=%+v err=%v", ev, err)
	}
	ev, err = lm.TakeoverHuman("alice", time.Minute, "")
	if err != nil || ev.FromState != LeaseBotActive || ev.ToState != LeaseHumanTakeover {
		t.Fatalf("TakeoverHuman failed: ev=%+v err=%v", ev, err)
	}
	if _, err := lm.ClaimBot("bot-a", time.Minute); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict while human holds takeover, got %v", err)
	}
	ev, err = lm.HandbackToBot("alice", "bot-a", time.Minute)
	if err != nil || ev.ToState != LeaseBotActive {
		t.Fatalf("HandbackToBot failed: ev=%+v err=%v", ev, err)
	}
	epoch := lm.BumpDisplayEpoch()
	if epoch != 2 {
		t.Fatalf("expected epoch 2, got %d", epoch)
	}
	ev = lm.Release(RoleHuman, "alice", "display_stopped")
	if ev.ToState != LeaseIdle {
		t.Fatalf("Release failed: %+v", ev)
	}
}

func TestTicketSignAndVerify(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(1700000000, 0)
	tok, err := SignTicket(secret, DataGrantTicket{
		TicketID:  "tid-1",
		TenantID:  "t1",
		UserID:    "u1",
		DisplayID: ":11",
		BotKey:    "bot-a",
		Role:      RoleHuman,
		ExpUnixMS: now.Add(time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("SignTicket: %v", err)
	}
	got, err := VerifyTicket(secret, tok, now)
	if err != nil || got.DisplayID != ":11" || got.Role != RoleHuman {
		t.Fatalf("VerifyTicket failed: got=%+v err=%v", got, err)
	}
	if _, err := VerifyTicket(secret, tok, now.Add(2*time.Minute)); !errors.Is(err, ErrTicketExpiredErr) {
		t.Fatalf("expected expired error, got %v", err)
	}
	if _, err := VerifyTicket([]byte("wrong-secret"), tok, now); !errors.Is(err, ErrTicketBadSig) {
		t.Fatalf("expected bad sig, got %v", err)
	}
}

func TestSafetyHelpers(t *testing.T) {
	nodes := []UINode{
		{Handle: "1", Role: "textbox", InputType: "password", Value: "s3cr3t"},
		{Handle: "2", Role: "ROLE_PASSWORD_TEXT", Value: "hunter2"},
		{Handle: "3", Role: "textbox", InputType: "text", Value: "hello"},
	}
	redacted := RedactUINodes(nodes)
	if redacted[0].Value != "" || !redacted[0].Redacted || redacted[1].Value != "" || !redacted[1].Redacted {
		t.Fatalf("password fields were not redacted: %+v", redacted)
	}
	if redacted[2].Value != "hello" || redacted[2].Redacted {
		t.Fatalf("non-password field should remain intact: %+v", redacted[2])
	}

	sha := ContentSHA256([]byte("abc"))
	if !ShouldSkipClipboardEcho("s1", "", ClipboardMessage{OriginSessionID: "s1", ContentSHA256: "x"}) {
		t.Fatal("expected same-origin echo skip")
	}
	if !ShouldSkipClipboardEcho("s2", sha, ClipboardMessage{OriginSessionID: "s1", ContentSHA256: sha}) {
		t.Fatal("expected same-hash echo skip")
	}
	if ValidateClipboardSize("text/plain", MaxClipboardText+1) != ErrPayloadTooLarge {
		t.Fatal("expected text clipboard limit error")
	}
	if ValidateClipboardSize("image/png", MaxClipboardImage) != "" {
		t.Fatal("expected image clipboard at exact cap to pass")
	}
	if _, code := SanitizeDropFilename("../etc/passwd"); code != ErrFilePathInvalid {
		t.Fatalf("expected path invalid, got %s", code)
	}
	if name, code := SanitizeDropFilename("report.pdf"); code != "" || name != "report.pdf" {
		t.Fatalf("unexpected sanitize result: name=%q code=%q", name, code)
	}
	if w, h, ok := ClampResize(1281, 721); !ok || w != 1280 || h != 720 {
		t.Fatalf("unexpected ClampResize: %d %d %v", w, h, ok)
	}
}

func TestTokenDigestRejectsEmpty(t *testing.T) {
	if got := TokenDigest(""); got != "" {
		t.Fatalf("expected empty digest for empty token, got %q", got)
	}
	if got := TokenDigest("   "); got != "" {
		t.Fatalf("expected empty digest for whitespace token, got %q", got)
	}
	if EqualTokenDigest("", "") {
		t.Fatal("empty token must not match empty digest")
	}
	if EqualTokenDigest("", TokenDigest("real-token")) {
		t.Fatal("empty token must not match real digest")
	}
	validDigest := TokenDigest("real-token")
	if !EqualTokenDigest("real-token", validDigest) {
		t.Fatal("expected valid token to match its own digest")
	}
}
