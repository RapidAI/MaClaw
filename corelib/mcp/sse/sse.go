// Package sse parses Server-Sent Events frames used by MCP Streamable HTTP.
//
// It is a leaf package (standard library only) so both the root corelib
// legacy wrappers (corelib/mcp_sse.go) and the shared transport
// (corelib/mcp/transport_http.go) call one parser without an import cycle:
// corelib/mcp already depends on corelib/websearch, which imports corelib.
package sse

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Event is one dispatched server-sent event frame.
type Event struct {
	// Event is the event type. A frame without an event: field is "message".
	Event string
	// Data is the frame's data: lines joined with "\n".
	Data string
	// ID is the last id: field seen in the frame, if any.
	ID string
}

// ParseEvents decodes raw into SSE frames.
//
// Unlike bufio.Scanner it has no 64 KiB line limit, so large tool results
// arrive intact. It accepts LF, CRLF and CR line endings, ignores comment
// lines, joins multiple data: lines with "\n", strips at most one leading
// space after the colon (per the SSE field grammar), and flushes a final
// frame that is not followed by a blank line. Frames without a data: line
// are dropped.
func ParseEvents(raw []byte) []Event {
	out := make([]Event, 0, 4)
	var eventName string
	var id string
	var data []string
	flush := func() {
		if len(data) > 0 {
			name := eventName
			if name == "" {
				name = "message"
			}
			out = append(out, Event{Event: name, Data: strings.Join(data, "\n"), ID: id})
		}
		eventName = ""
		id = ""
		data = data[:0]
	}
	forEachSSELine(raw, func(line string) {
		if line == "" {
			flush()
			return
		}
		if strings.HasPrefix(line, ":") {
			return
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			field, value = line, ""
		}
		if strings.HasPrefix(value, " ") {
			value = value[1:]
		}
		switch field {
		case "event":
			eventName = value
		case "data":
			data = append(data, value)
		case "id":
			id = value
		}
	})
	flush()
	return out
}

// forEachSSELine calls fn once per line without any length cap. Empty lines
// inside the stream are passed as "" (they delimit frames); a trailing line
// terminator does not produce an extra empty line.
func forEachSSELine(raw []byte, fn func(line string)) {
	start := 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '\n':
			fn(string(raw[start:i]))
			start = i + 1
		case '\r':
			fn(string(raw[start:i]))
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
			start = i + 1
		}
	}
	if start < len(raw) {
		fn(string(raw[start:]))
	}
}

// MessageData extracts the JSON-RPC payload from an SSE byte stream using the
// legacy preference order: the last message event when any exists, otherwise
// the last frame's data. The selected data must be valid JSON.
func MessageData(raw []byte) ([]byte, error) {
	events := ParseEvents(raw)
	if len(events) == 0 {
		return nil, fmt.Errorf("no data field found in SSE stream")
	}
	chosen := ""
	haveMessage := false
	last := ""
	for _, ev := range events {
		last = ev.Data
		if ev.Event == "message" || ev.Event == "" {
			chosen = ev.Data
			haveMessage = true
		}
	}
	if !haveMessage {
		chosen = last
	}
	if chosen == "" {
		return nil, fmt.Errorf("no data field found in SSE stream")
	}
	if !json.Valid([]byte(chosen)) {
		return nil, fmt.Errorf("SSE data is not valid JSON: %.200s", chosen)
	}
	return []byte(chosen), nil
}

// StreamEvent is one Server-Sent Event frame dispatched by ParseStream,
// together with the stream-level reconnection state accumulated up to it.
type StreamEvent struct {
	// Event is the event type. A frame without an event: field is "message".
	Event string
	// Data is the frame's data: lines joined with "\n".
	Data string
	// LastEventID is the most recent id: field seen on the stream (empty when
	// the server never sent one). Reconnect requests carry it as Last-Event-ID.
	LastEventID string
	// RetryMillis is the most recent retry: field in milliseconds; zero when
	// the server never sent one.
	RetryMillis int
}

// ParseStream reads Server-Sent Events frames from r incrementally and calls
// emit for every frame that carries data. It is the streaming counterpart of
// ParseEvents and uses the same field grammar (LF, CRLF and CR line endings,
// comments ignored, multiple data: lines joined with "\n", at most one leading
// space stripped after the colon).
//
// maxLineBytes bounds one input line and the accumulated data payload of one
// frame so an untrusted stream cannot grow memory without bound; a value <= 0
// disables the cap. Exceeding the cap returns an explicit error instead of
// truncating. A callback error stops reading immediately and is returned
// unchanged.
//
// id: and retry: values are stream state and persist across frames, so a
// frame that omits them reports the latest values seen on the stream. A
// trailing frame without a terminating blank line is dispatched at EOF.
func ParseStream(r io.Reader, maxLineBytes int, emit func(StreamEvent) error) error {
	if r == nil {
		return fmt.Errorf("sse: nil reader")
	}
	if emit == nil {
		return fmt.Errorf("sse: nil emit callback")
	}
	br := bufio.NewReader(r)
	var line []byte
	var eventName string
	var data []string
	dataBytes := 0
	lastEventID := ""
	retryMillis := 0

	dispatch := func() error {
		if len(data) == 0 {
			eventName = ""
			dataBytes = 0
			return nil
		}
		name := eventName
		if name == "" {
			name = "message"
		}
		ev := StreamEvent{
			Event:       name,
			Data:        strings.Join(data, "\n"),
			LastEventID: lastEventID,
			RetryMillis: retryMillis,
		}
		eventName = ""
		data = data[:0]
		dataBytes = 0
		return emit(ev)
	}

	processLine := func(raw string) error {
		if raw == "" {
			return dispatch()
		}
		if strings.HasPrefix(raw, ":") {
			return nil
		}
		field, value, found := strings.Cut(raw, ":")
		if !found {
			field, value = raw, ""
		}
		if strings.HasPrefix(value, " ") {
			value = value[1:]
		}
		switch field {
		case "event":
			eventName = value
		case "data":
			if maxLineBytes > 0 && dataBytes+len(value) > maxLineBytes {
				return fmt.Errorf("sse: event payload exceeds %d bytes", maxLineBytes)
			}
			data = append(data, value)
			dataBytes += len(value) + 1
		case "id":
			if !strings.ContainsRune(value, 0) {
				lastEventID = value
			}
		case "retry":
			if n, ok := parseRetryMillis(value); ok {
				retryMillis = n
			}
		}
		return nil
	}

	handleLine := func() error {
		raw := string(line)
		line = line[:0]
		return processLine(raw)
	}

	skipLF := false
	for {
		b, err := br.ReadByte()
		if err != nil {
			if err == io.EOF {
				if len(line) > 0 {
					if e := handleLine(); e != nil {
						return e
					}
				}
				return dispatch()
			}
			return err
		}
		if b == '\n' {
			if skipLF {
				skipLF = false
				continue
			}
			if e := handleLine(); e != nil {
				return e
			}
			continue
		}
		skipLF = false
		if b == '\r' {
			if e := handleLine(); e != nil {
				return e
			}
			skipLF = true
			continue
		}
		line = append(line, b)
		if maxLineBytes > 0 && len(line) > maxLineBytes {
			return fmt.Errorf("sse: line exceeds %d bytes", maxLineBytes)
		}
	}
}

// parseRetryMillis parses an SSE retry: field: ASCII digits only, in
// milliseconds. Any other value is ignored per the SSE grammar.
func parseRetryMillis(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
