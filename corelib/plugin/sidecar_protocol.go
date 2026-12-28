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

// HookEvent is the observer / lifecycle payload.
// Observer hook_event messages carry no argument text and no result body.
type HookEvent struct {
	Name      string `json:"name"`
	Phase     string `json:"phase"`
	Tool      string `json:"tool,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

// ToolInfo is one list_tools entry.
type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
	Required    []string       `json:"required,omitempty"`
}

// CommandInfo is one human slash command returned by list_commands.
type CommandInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"input_hint,omitempty"`
}

// DecideOutcome is the structured result of a tool.deny / pre-execute hook.
// Action is "allow", "deny", or "ask".
type DecideOutcome struct {
	Action string // "allow", "deny", "ask"
	Reason string
}

// RewriteResultOutcome is the structured result of a tool.rewrite_result hook.
type RewriteResultOutcome struct {
	Text              string
	AdditionalContext string
}

// SteerOutcome is the structured result of a turn.steer (turn_stopping) hook.
type SteerOutcome struct {
	Steer   bool
	Message string
}

// ProtocolMessage is one NDJSON frame on the bidirectional stdio pipe.
type ProtocolMessage struct {
	ID                string            `json:"id"`
	Method            string            `json:"method,omitempty"`
	Action            string            `json:"action,omitempty"`
	OK                bool              `json:"ok,omitempty"`
	Error             string            `json:"error,omitempty"`
	Name              string            `json:"name,omitempty"`
	CallID            string            `json:"call_id,omitempty"`
	SessionID         string            `json:"session_id,omitempty"`
	TurnID            string            `json:"turn_id,omitempty"`
	Workspace         string            `json:"workspace,omitempty"`
	Args              map[string]any    `json:"args,omitempty"`
	Event             *HookEvent        `json:"event,omitempty"`
	Text              string            `json:"text,omitempty"`
	AdditionalContext string            `json:"additional_context,omitempty"`
	Title             string            `json:"title,omitempty"`
	Level             string            `json:"level,omitempty"`
	Key               string            `json:"key,omitempty"`
	Prefix            string            `json:"prefix,omitempty"`
	Limit             int               `json:"limit,omitempty"`
	Found             bool              `json:"found,omitempty"`
	Items             []string          `json:"items,omitempty"`
	Data              map[string]any    `json:"data,omitempty"`
	Settings          map[string]string `json:"settings,omitempty"`
	Tools             []ToolInfo        `json:"tools,omitempty"`
	Commands          []CommandInfo     `json:"commands,omitempty"`
	Status            string            `json:"status,omitempty"`
	Decision          string            `json:"decision,omitempty"` // allow, deny, ask
	Reason            string            `json:"reason,omitempty"`
	Deny              *bool             `json:"deny,omitempty"`
	Steer             bool              `json:"steer,omitempty"`
	Cancel            bool              `json:"cancel,omitempty"`
	Result            any               `json:"result,omitempty"`
	Percent           int               `json:"percent,omitempty"`
	Port              int               `json:"port,omitempty"`
	URL               string            `json:"url,omitempty"`
	Addr              string            `json:"addr,omitempty"`
}

// ObserverMutated reports mutation fields on a hook_event response.
// Those fields are discarded. The call is not a rejection of the host tool.
func ObserverMutated(msg ProtocolMessage) bool {
	return msg.Deny != nil || msg.Decision != "" || msg.Args != nil || msg.Text != "" || msg.AdditionalContext != "" || msg.Cancel || msg.Result != nil || msg.Steer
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

func uiReadyRefuseReason(msg ProtocolMessage) string {
	if msg.URL != "" || msg.Addr != "" {
		return "ui_ready refused: url or addr"
	}
	return "ui_ready refused: port"
}

const uiReadyRefusedMalformed = "ui_ready refused: malformed"

func protocolMethod(line []byte) string {
	var probe struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		return ""
	}
	return probe.Method
}

// HostCallHandler handles one sidecar-initiated host_call RPC.
type HostCallHandler func(ctx context.Context, req ProtocolMessage) ProtocolMessage

// ProgressHandler receives live tool_progress notifications from a sidecar.
type ProgressHandler func(callID, text string, percent int)

// Session multiplexes one bidirectional stdio connection by message id.
type Session struct {
	w io.Writer

	mu         sync.Mutex
	pending    map[string]chan ProtocolMessage
	abandoned  map[string]struct{}
	closed     chan struct{}
	onKill     func(reason string)
	onUI       func(port int)
	onNote     func(reason string)
	onHostCall HostCallHandler
	onProgress ProgressHandler

	// writeSem serializes stdin writes without making a blocked writer hide
	// the caller's context deadline.
	writeSem chan struct{}
}

// NewSession starts reading r until EOF or a fatal protocol error.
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

// SetHostCallHandler installs the handler for reverse sidecar->host RPCs.
func (s *Session) SetHostCallHandler(fn HostCallHandler) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onHostCall = fn
	s.mu.Unlock()
}

// SetProgressHandler installs the callback for tool_progress notifications.
func (s *Session) SetProgressHandler(fn ProgressHandler) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onProgress = fn
	s.mu.Unlock()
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
		switch msg.Method {
		case "ui_ready":
			if UIReadyAccepted(msg) {
				if s.onUI != nil {
					s.onUI(msg.Port)
				}
			} else {
				s.noteOnce(noted, uiReadyRefuseReason(msg))
			}
			continue
		case "tool_progress":
			s.mu.Lock()
			cb := s.onProgress
			s.mu.Unlock()
			if cb != nil {
				go cb(msg.CallID, msg.Text, msg.Percent)
			}
			continue
		case "host_call":
			if msg.ID == "" {
				s.noteOnce(noted, "host_call missing id")
				continue
			}
			go s.dispatchHostCall(msg)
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

func (s *Session) dispatchHostCall(req ProtocolMessage) {
	s.mu.Lock()
	handler := s.onHostCall
	s.mu.Unlock()

	var resp ProtocolMessage
	if handler == nil {
		resp = ProtocolMessage{ID: req.ID, OK: false, Error: "host_call unavailable"}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-s.closed:
				cancel()
			case <-stopWatch:
			}
		}()
		resp = handler(ctx, req)
		close(stopWatch)
		cancel()
		resp.ID = req.ID
		resp.Method = ""
	}
	if s.Closed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.writePayload(ctx, resp)
}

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

func (s *Session) writePayload(ctx context.Context, msg ProtocolMessage) error {
	blob, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	payload := append(blob, '\n')
	select {
	case s.writeSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.closed:
		return fmt.Errorf("session closed")
	}
	writeDone := make(chan error, 1)
	go func() {
		_, err := s.w.Write(payload)
		<-s.writeSem
		writeDone <- err
	}()
	select {
	case werr := <-writeDone:
		return werr
	case <-ctx.Done():
		select {
		case werr := <-writeDone:
			return werr
		default:
			s.kill("stdin write timed out")
			return ctx.Err()
		}
	case <-s.closed:
		return fmt.Errorf("session closed")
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

	if err := s.writePayload(ctx, msg); err != nil {
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		return ProtocolMessage{}, err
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
		select {
		case resp, ok := <-ch:
			if ok {
				return resp, nil
			}
		default:
		}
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
