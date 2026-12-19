package sse

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParseEventsFramesAndLineEndings(t *testing.T) {
	raw := ": keepalive\r\nevent: message\r\ndata: line1\r\ndata:  line2\r\nid: 7\r\n\r\ndata: tail"
	events := ParseEvents([]byte(raw))
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].Event != "message" || events[0].Data != "line1\n line2" || events[0].ID != "7" {
		t.Fatalf("event[0] = %#v", events[0])
	}
	if events[1].Event != "message" || events[1].Data != "tail" {
		t.Fatalf("event[1] = %#v", events[1])
	}
}

func TestParseEventsLargeDataLine(t *testing.T) {
	large := strings.Repeat("a", 200*1024)
	raw := "event: message\ndata: {\"value\":\"" + large + "\"}\n\n"
	events := ParseEvents([]byte(raw))
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if len(events[0].Data) <= 200*1024 {
		t.Fatalf("data truncated: len=%d", len(events[0].Data))
	}
	if !json.Valid([]byte(events[0].Data)) {
		t.Fatal("large event data is not valid JSON")
	}
}

func TestMessageDataPrefersMessageEvent(t *testing.T) {
	raw := "event: ping\ndata: {\"type\":\"ping\"}\n\nevent: message\ndata: {\"ok\":true}\n\n"
	got, err := MessageData([]byte(raw))
	if err != nil {
		t.Fatalf("MessageData: %v", err)
	}
	if string(got) != `{"ok":true}` {
		t.Fatalf("got %s", got)
	}
}

type oneByteReader struct {
	data []byte
	pos  int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func TestParseStreamFramesStateAndChunkedLineEndings(t *testing.T) {
	large := strings.Repeat("x", 70*1024)
	raw := ": comment\r\n" +
		"event: message\r\n" +
		"id: 7\r\n" +
		"retry: 1500\r\n" +
		"retry: nope\r\n" +
		"data: first\r\n" +
		"data: second\r\n" +
		"\r\n" +
		"\r" +
		"event: message\rdata: cr-line\rid: 8\r\r" +
		"data: inherits\r\n\r\n" +
		"event: message\ndata: " + large + "\n\n" +
		"data: default-name\n\n" +
		"event: message\ndata: tail"
	var events []StreamEvent
	err := ParseStream(&oneByteReader{data: []byte(raw)}, 0, func(ev StreamEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("ParseStream: %v", err)
	}
	if len(events) != 6 {
		t.Fatalf("events = %d (%+v), want 6", len(events), events)
	}
	if events[0].Event != "message" || events[0].Data != "first\nsecond" || events[0].LastEventID != "7" || events[0].RetryMillis != 1500 {
		t.Fatalf("event[0] = %+v", events[0])
	}
	if events[1].Event != "message" || events[1].Data != "cr-line" || events[1].LastEventID != "8" || events[1].RetryMillis != 1500 {
		t.Fatalf("event[1] = %+v", events[1])
	}
	if events[2].Data != "inherits" || events[2].LastEventID != "8" || events[2].RetryMillis != 1500 {
		t.Fatalf("event[2] = %+v", events[2])
	}
	if events[3].Event != "message" || len(events[3].Data) != len(large) || events[3].LastEventID != "8" || events[3].RetryMillis != 1500 {
		t.Fatalf("event[3] large frame len=%d lastID=%q retry=%d", len(events[3].Data), events[3].LastEventID, events[3].RetryMillis)
	}
	if events[4].Event != "message" || events[4].Data != "default-name" || events[4].LastEventID != "8" {
		t.Fatalf("event[4] = %+v", events[4])
	}
	if events[5].Event != "message" || events[5].Data != "tail" || events[5].LastEventID != "8" {
		t.Fatalf("event[5] = %+v", events[5])
	}
}

func TestParseStreamEnforcesMaxLineBytes(t *testing.T) {
	err := ParseStream(strings.NewReader("data: "+strings.Repeat("a", 32)+"\n\n"), 16, func(StreamEvent) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "line exceeds") {
		t.Fatalf("long line err = %v, want line exceeds", err)
	}
	raw := "data: 12345678\ndata: 12345678\ndata: 12345678\n\n"
	err = ParseStream(strings.NewReader(raw), 16, func(StreamEvent) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "payload exceeds") {
		t.Fatalf("payload err = %v, want payload exceeds", err)
	}
	got := 0
	if err := ParseStream(strings.NewReader(raw), 64, func(StreamEvent) error { got++; return nil }); err != nil {
		t.Fatalf("within limit ParseStream: %v", err)
	}
	if got != 1 {
		t.Fatalf("events = %d, want 1", got)
	}
}

func TestParseStreamStopsOnCallbackErrorAndRejectsNil(t *testing.T) {
	stop := errors.New("stop")
	calls := 0
	err := ParseStream(strings.NewReader("data: one\n\ndata: two\n\ndata: three\n\n"), 0, func(ev StreamEvent) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("err=%v calls=%d, want stop after 1 call", err, calls)
	}
	if err := ParseStream(nil, 0, func(StreamEvent) error { return nil }); err == nil {
		t.Fatal("nil reader should fail")
	}
	if err := ParseStream(strings.NewReader(""), 0, nil); err == nil {
		t.Fatal("nil emit should fail")
	}
}
