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

// Session multiplexes one stdio connection by message id.
type Session struct {
	w io.Writer

	mu        sync.Mutex
	pending   map[string]chan ProtocolMessage
	abandoned map[string]struct{}
	closed    chan struct{}
	onKill    func(reason string)
	onUI      func(port int)

	writeMu sync.Mutex
}

// NewSession starts reading r until EOF or a protocol error.
func NewSession(r io.Reader, w io.Writer, onKill func(string), onUI func(int)) *Session {
	s := &Session{
		w:       w,
		pending:   map[string]chan ProtocolMessage{},
		abandoned: map[string]struct{}{},
		closed:    make(chan struct{}),
		onKill:  onKill,
		onUI:    onUI,
	}
	go s.readLoop(r)
	return s
}

func (s *Session) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, maxProtocolLine)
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
			s.kill("stdout JSON decode: " + err.Error())
			return
		}
		if msg.Method == "ui_ready" {
			if s.onUI != nil && UIReadyAccepted(msg) {
				s.onUI(msg.Port)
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
	s.kill("")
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
		return ProtocolMessage{}, err
	}
	s.writeMu.Lock()
	_, werr := s.w.Write(append(blob, '\n'))
	s.writeMu.Unlock()
	if werr != nil {
		return ProtocolMessage{}, werr
	}
	select {
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, msg.ID)
		if s.abandoned == nil {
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
