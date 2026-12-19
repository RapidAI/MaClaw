package center

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

func TestHeartbeatOKLogDue(t *testing.T) {
	now := time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)
	cases := []struct {
		name         string
		lastSig, sig string
		lastAt       time.Time
		due          bool
	}{
		{name: "first call always logs", sig: "a", due: true},
		{name: "unchanged within interval is suppressed", lastSig: "a", sig: "a", lastAt: now.Add(-time.Minute), due: false},
		{name: "changed signature logs immediately", lastSig: "a", sig: "b", lastAt: now.Add(-time.Minute), due: true},
		{name: "unchanged after interval logs again", lastSig: "a", sig: "a", lastAt: now.Add(-heartbeatOKLogInterval), due: true},
		{name: "unchanged past interval logs again", lastSig: "a", sig: "a", lastAt: now.Add(-heartbeatOKLogInterval - time.Second), due: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := heartbeatOKLogDue(tc.lastSig, tc.sig, tc.lastAt, now); got != tc.due {
				t.Fatalf("heartbeatOKLogDue() = %v, want %v", got, tc.due)
			}
		})
	}
}

func TestLogHeartbeatOKThrottlesUnchangedResponse(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)

	s := &Service{}
	s.logHeartbeatOK("https://hc.example.com", "sig-a", []byte("body-a"))
	s.logHeartbeatOK("https://hc.example.com", "sig-a", []byte("body-a"))
	if got := strings.Count(buf.String(), "heartbeat OK"); got != 1 {
		t.Fatalf("unchanged heartbeat logged %d times, want 1", got)
	}
	s.logHeartbeatOK("https://hc.example.com", "sig-b", []byte("body-b"))
	if got := strings.Count(buf.String(), "heartbeat OK"); got != 2 {
		t.Fatalf("changed heartbeat logged %d times, want 2", got)
	}
	if !strings.Contains(buf.String(), "sig-b") {
		t.Fatal("changed heartbeat line does not carry the new signature")
	}

	// Simulate an elapsed periodic window without sleeping.
	s.heartbeatOKLogMu.Lock()
	s.heartbeatOKLogAt = time.Now().Add(-heartbeatOKLogInterval)
	s.heartbeatOKLogMu.Unlock()
	s.logHeartbeatOK("https://hc.example.com", "sig-b", []byte("body-b"))
	if got := strings.Count(buf.String(), "heartbeat OK"); got != 3 {
		t.Fatalf("periodic heartbeat logged %d times, want 3", got)
	}
}
