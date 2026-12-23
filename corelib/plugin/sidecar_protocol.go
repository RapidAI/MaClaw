package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const maxProtocolLine = 1 << 20

// HookEvent is the observer payload. It carries no argument text and no result body.
type HookEvent struct {
	Name    string `json:"name"`
	Phase   string `json:"phase"`
	Tool    string `json:"tool"`
	Outcome string `json:"outcome,omitempty"`
}

// ToolInfo is one list_tools entry.
type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
	Required    []string       `json:"required,omitempty"`
}

// ProtocolMessage is one NDJSON object, used for both requests and responses.
type ProtocolMessage struct {
	ID     string         `json:"id"`
	Method string         `json:"method,omitempty"`
	OK     bool           `json:"ok,omitempty"`
	Error  string         `json:"error,omitempty"`
	Name   string         `json:"name,omitempty"`
	Args   map[string]any `json:"args,omitempty"`
	Event  *HookEvent     `json:"event,omitempty"`
	Text   string         `json:"text,omitempty"`
	Tools  []ToolInfo     `json:"tools,omitempty"`
	Status string         `json:"status,omitempty"`
	Deny   *bool          `json:"deny,omitempty"`
	Cancel bool           `json:"cancel,omitempty"`
	Result any            `json:"result,omitempty"`
	Port   int            `json:"port,omitempty"`
	URL    string         `json:"url,omitempty"`
	Addr   string         `json:"addr,omitempty"`
}

// ObserverMutated reports mutation fields on a hook_event response.
// Those fields are discarded. The call is not a rejection of the host tool.
func ObserverMutated(msg ProtocolMessage) bool {
	return msg.Deny != nil || msg.Args != nil || msg.Text != "" || msg.Cancel || msg.Result != nil
}

// UIReadyAccepted reports whether a sidecar-initiated ui_ready may be mounted.
// A non-loopback URL or an out-of-range port is refused. The process stays up.
func UIReadyAccepted(msg ProtocolMessage) bool {
	if msg.Method != "ui_ready" {
		return false
	}
	if msg.URL != "" || msg.Addr != "" {
		return false
	}
	if msg.Port < 1 || msg.Port > 65535 {
		return false
	}
	return true
}

// uiReadyRefuseReason is the protocol-error text for a ui_ready that must
// not be mounted. It does not echo the URL or address.
func uiReadyRefuseReason(msg ProtocolMessage) string {
	if msg.URL != "" || msg.Addr != "" {
		return "ui_ready refused: url or addr"
	}
	return "ui_ready refused: port"
}

const uiReadyRefusedMalformed = "ui_ready refused: malformed"

// protocolMethod reads only the method field. A ui_ready whose other fields
// do not fit ProtocolMessage still has to be refused without killing the process.
func protocolMethod(line []byte) string {
	var probe struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		return ""
	}
	return probe.Method
}

// Session multiplexes one stdio connection by message id.
type Session struct {
	w io.Writer

	mu        sync.Mutex
	pending   map[string]chan ProtocolMessage
	abandoned map[string]struct{}
	closed    chan struct{}
	onKill    func(reason string)
	onUI      func(port int)
	onNote    func(reason string)

	// writeSem serializes stdin writes without making a blocked writer hide
	// the caller's context deadline.
	writeSem chan struct{}
}

// NewSession starts reading r until EOF or a fatal protocol error.
// The optional onNote records a non-fatal protocol error and must not stop
// the session or call Request. Only the first callback is used. A refused
// ui_ready, including one that does not decode, uses it and keeps reading.
// The same reason is recorded once per session.
func NewSession(r io.Reader, w io.Writer, onKill func(string), onUI func(int), onNote ...func(string)) *Session {
	var note func(string)
	if len(onNote) > 0 {
		note = onNote[0]
	}
	s := &Session{
		w:         w,
		pending:   map[string]chan ProtocolMessage{},
		abandoned: map[string]struct{}{},
		closed:    make(chan struct{}),
		onKill:    onKill,
		onUI:      onUI,
		onNote:    note,
		writeSem:  make(chan struct{}, 1),
	}
	go s.readLoop(r)
	return s
}

func (s *Session) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, maxProtocolLine)
	noted := make(map[string]struct{}, 3)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) || line[0] != '{' {
			s.kill("stdout line is not JSON")
			return
		}
		var msg ProtocolMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			if protocolMethod(line) == "ui_ready" {
				s.noteOnce(noted, uiReadyRefusedMalformed)
				continue
			}
			s.kill("stdout JSON decode: " + err.Error())
			return
		}
		if msg.Method == "ui_ready" {
			if UIReadyAccepted(msg) {
				if s.onUI != nil {
					s.onUI(msg.Port)
				}
			} else {
				s.noteOnce(noted, uiReadyRefuseReason(msg))
			}
			continue
		}
		s.mu.Lock()
		ch := s.pending[msg.ID]
		if ch != nil {
			delete(s.pending, msg.ID)
		}
		_, dropped := s.abandoned[msg.ID]
		if dropped {
			delete(s.abandoned, msg.ID)
		}
		s.mu.Unlock()
		if ch == nil {
			if dropped {
				continue
			}
			s.kill("response id does not match an open request")
			return
		}
		ch <- msg
	}
	if err := sc.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		s.kill(err.Error())
		return
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		s.kill("stdout line exceeds 1MiB")
		return
	}
	// EOF is the process exiting. An empty reason does not run onKill, so
	// the supervisor can restart a crash without also restarting a protocol kill.
	s.kill("")
}

// noteOnce records one non-fatal protocol error. noted is owned by readLoop.
// Repeating the same refusal must not stall that loop on another log write.
func (s *Session) noteOnce(noted map[string]struct{}, reason string) {
	if s.onNote == nil || reason == "" {
		return
	}
	if _, seen := noted[reason]; seen {
		return
	}
	noted[reason] = struct{}{}
	s.onNote(reason)
}

func (s *Session) kill(reason string) {
	s.mu.Lock()
	select {
	case <-s.closed:
		s.mu.Unlock()
		return
	default:
		close(s.closed)
	}
	pending := s.pending
	s.pending = map[string]chan ProtocolMessage{}
	s.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
	if reason != "" && s.onKill != nil {
		s.onKill(reason)
	}
}

// Closed reports whether the session has stopped reading.
func (s *Session) Closed() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// Request writes one message and waits for the matching id.
func (s *Session) Request(ctx context.Context, msg ProtocolMessage) (ProtocolMessage, error) {
	if msg.ID == "" {
		return ProtocolMessage{}, fmt.Errorf("missing id")
	}
	ch := make(chan ProtocolMessage, 1)
	s.mu.Lock()
	select {
	case <-s.closed:
		s.mu.Unlock()
		return ProtocolMessage{}, fmt.Errorf("session closed")
	default:
	}
	if _, exists := s.pending[msg.ID]; exists {
		s.mu.Unlock()
		s.kill("duplicate request id")
		return ProtocolMessage{}, fmt.Errorf("duplicate request id")
	}
	s.pending[msg.ID] = ch
	s.mu.Unlock()
	blob, err := json.Marshal(msg)
	if err != nil {
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		return ProtocolMessage{}, err
	}
	payload := append(blob, '\n')
	// Acquire the writer slot within the caller's budget. A sidecar that
	// stops draining stdin must not block before the timeout select below.
	select {
	case s.writeSem <- struct{}{}:
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		return ProtocolMessage{}, ctx.Err()
	case <-s.closed:
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		return ProtocolMessage{}, fmt.Errorf("session closed")
	}
	writeDone := make(chan error, 1)
	go func() {
		_, err := s.w.Write(payload)
		<-s.writeSem
		writeDone <- err
	}()
	var werr error
	select {
	case werr = <-writeDone:
	case <-ctx.Done():
		select {
		case werr = <-writeDone:
		default:
			// The child is not draining its stdin pipe. Closing the session
			// (and thereby stopping the process) releases the blocked writer.
			s.mu.Lock()
			delete(s.pending, msg.ID)
			s.mu.Unlock()
			s.kill("stdin write timed out")
			return ProtocolMessage{}, ctx.Err()
		}
	case <-s.closed:
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		return ProtocolMessage{}, fmt.Errorf("session closed")
	}
	if werr != nil {
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		return ProtocolMessage{}, werr
	}
	select {
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, msg.ID)
		if s.abandoned == nil || len(s.abandoned) >= 1024 {
			s.abandoned = map[string]struct{}{}
		}
		s.abandoned[msg.ID] = struct{}{}
		s.mu.Unlock()
		return ProtocolMessage{}, ctx.Err()
	case <-s.closed:
		return ProtocolMessage{}, fmt.Errorf("session closed")
	case resp, ok := <-ch:
		if !ok {
			return ProtocolMessage{}, fmt.Errorf("session closed")
		}
		return resp, nil
	}
}

// CallToolTimeout is the manifest timeout clamped to 30s default and 120s max.
func CallToolTimeout(sec int) time.Duration {
	if sec <= 0 {
		sec = 30
	}
	if sec > 120 {
		sec = 120
	}
	return time.Duration(sec) * time.Second
}
