// Package relayservice is the shared local-bridge service on maclawsrv.
//
// The bot's cloud desktop and the cloud agent both live in this process, and
// both reach the person's own computer through the same bridge. The control
// plane lives here — one Hub client, one grant-minting path, one tunnel
// state machine, one persistence file — so the two hosts cannot drift apart.
// Only the credential and the place the listener runs differ.
package relayservice

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// Client posts one relay op to Hub.
//
// It is the only seam between the tool surface and Hub: the desktop front
// end authenticates with the desktop API token, the cloud agent with the
// srv admin secret and its instance id. The body is the op plus whatever
// the op needs; the caller decides which fields exist, because the two
// entries do not trust the same body (Hub resolves the cloud agent's owner
// on the server and ignores what the body says).
type Client interface {
	Post(ctx context.Context, op string, body map[string]any) (localrelay.Reply, error)
}

// Tunnel states.
const (
	// TunnelGranted is a tunnel Hub has a grant for but nobody listens on
	// yet.
	TunnelGranted = "granted"
	// TunnelOpen is a tunnel with a live listener.
	TunnelOpen = "open"
	// TunnelClosed is a tunnel that was closed on purpose.
	TunnelClosed = "closed"
)

// Tunnel is one tunnel of the shared service. It is the unit of
// persistence: a restart rebuilds what was open.
type Tunnel struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	LocalPort int    `json:"local_port,omitempty"`
	Machine   string `json:"machine,omitempty"`
	GrantID   string `json:"grant_id,omitempty"`
	// Token is the relay grant token. It never leaves this process except
	// in the connect header, and it is never written to a log line.
	Token     string    `json:"token,omitempty"`
	Caller    string    `json:"caller,omitempty"`
	BotID     string    `json:"bot_id,omitempty"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Target is the host:port a tunnel points at.
func (t Tunnel) Target() string {
	if t.Port <= 0 {
		return strings.TrimSpace(t.Host)
	}
	return fmt.Sprintf("%s:%d", strings.TrimSpace(t.Host), t.Port)
}

// Starter opens the listener of one tunnel.
//
// The cloud agent starts a Go listener in this process. The desktop's
// helper starts its own inside the container, and the desktop front end
// reports the port back. Either way the service owns the state.
type Starter func(ctx context.Context, t *Tunnel) error

// Service is the shared control plane of the local bridge.
type Service struct {
	mu      sync.Mutex
	client  Client
	hubURL  string
	path    string
	tunnels map[string]*Tunnel
	now     func() time.Time
	// saveMu serializes the state file writes.
	saveMu sync.Mutex
}

// New opens the shared service. stateDir is where the tunnel state is
// kept; an empty stateDir keeps the state in memory only.
func New(client Client, hubURL, stateDir string) *Service {
	s := &Service{
		client:  client,
		hubURL:  strings.TrimRight(strings.TrimSpace(hubURL), "/"),
		tunnels: map[string]*Tunnel{},
		now:     time.Now,
	}
	if dir := strings.TrimSpace(stateDir); dir != "" {
		s.path = filepath.Join(dir, "relay-tunnels.json")
		s.load()
	}
	return s
}

// HubURL is Hub as this process reaches it. The tunnel client needs it to
// open the connect path.
func (s *Service) HubURL() string {
	if s == nil {
		return ""
	}
	return s.hubURL
}

// Client is the Hub client of this service.
func (s *Service) Client() Client {
	if s == nil {
		return nil
	}
	return s.client
}

// Post sends one relay op on behalf of one caller.
//
// The identity rides with the call so the person's computer knows who is
// asking, and a refusal comes back as a relay error the caller can read.
func (s *Service) Post(ctx context.Context, id localrelay.Identity, op string, extra map[string]any) (localrelay.Reply, error) {
	if s == nil || s.client == nil {
		return localrelay.Reply{}, fmt.Errorf("the local bridge is not available on this server")
	}
	body := map[string]any{"op": op}
	if id != nil {
		if v := strings.TrimSpace(id.BotID()); v != "" {
			body["bot_id"] = v
		}
		if v := strings.TrimSpace(id.BotName()); v != "" {
			body["bot_name"] = v
		}
	}
	for k, v := range extra {
		body[k] = v
	}
	reply, err := s.client.Post(ctx, op, body)
	if err != nil {
		return reply, err
	}
	if !reply.OK {
		msg := strings.TrimSpace(reply.Error)
		if msg == "" {
			msg = "the person's computer refused the request"
		}
		return reply, &localrelay.Err{Code: reply.Code, Message: msg}
	}
	return reply, nil
}

// GrantTunnel asks Hub for a tunnel grant.
//
// The grant names one host:port (a forward tunnel) or the whole network
// (a SOCKS proxy). The caller starts the listener: the listener's home
// differs between the two front ends, the grant does not.
func (s *Service) GrantTunnel(ctx context.Context, id localrelay.Identity, kind, host string, port int, machine string) (localrelay.Reply, error) {
	op := "grant_socks"
	extra := map[string]any{}
	if kind == localrelay.KindForward {
		host = strings.TrimSpace(host)
		if host == "" || port <= 0 || port > 65535 {
			return localrelay.Reply{}, fmt.Errorf("host and port are required")
		}
		op = "grant_forward"
		extra["host"], extra["port"] = host, port
	}
	if m := strings.TrimSpace(machine); m != "" {
		extra["machine"] = m
	}
	return s.Post(ctx, id, op, extra)
}

// Put records one tunnel and writes the state file.
func (s *Service) Put(t *Tunnel) {
	if s == nil || t == nil || strings.TrimSpace(t.ID) == "" {
		return
	}
	s.mu.Lock()
	// A copy, not the caller's pointer: the caller keeps its own lock for
	// the tunnel fields, and this service reads them under its own.
	cp := *t
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = s.now()
	}
	cp.UpdatedAt = s.now()
	s.tunnels[cp.ID] = &cp
	s.mu.Unlock()
	s.save()
}

// Get returns one tunnel.
func (s *Service) Get(id string) (Tunnel, bool) {
	if s == nil {
		return Tunnel{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tunnels[strings.TrimSpace(id)]
	if !ok {
		return Tunnel{}, false
	}
	return *t, true
}

// Drop forgets one tunnel.
func (s *Service) Drop(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.tunnels, strings.TrimSpace(id))
	s.mu.Unlock()
	s.save()
}

// List returns every tunnel, newest first.
func (s *Service) List() []Tunnel {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	out := make([]Tunnel, 0, len(s.tunnels))
	for _, t := range s.tunnels {
		out = append(out, *t)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Open marks one tunnel open and remembers its local port.
func (s *Service) Open(id string, localPort int) {
	t, ok := s.Get(id)
	if !ok {
		return
	}
	t.LocalPort = localPort
	t.State = TunnelOpen
	s.Put(&t)
}

// Close marks one tunnel closed.
func (s *Service) Close(id string) {
	t, ok := s.Get(id)
	if !ok {
		return
	}
	t.State = TunnelClosed
	t.UpdatedAt = s.now()
	s.Put(&t)
}

// Restore rebuilds the tunnels that were open when the process stopped.
//
// Hub keeps its grants in memory, so a restart of either side invalidates
// them. The tunnel is therefore re-minted and its listener started again:
// a tunnel that survived the restart keeps its id, its target and its
// local port.
//
// ident answers which identity a stored tunnel belongs to. It runs before
// the grant is re-minted, because the caller needs its own instance in the
// context to reach Hub at all: one service serves every instance of this
// server. A tunnel whose instance is gone is closed rather than left open
// in the state file.
func (s *Service) Restore(ctx context.Context, ident func(t *Tunnel) (localrelay.Identity, error), starter Starter) {
	if s == nil || starter == nil {
		return
	}
	for _, t := range s.List() {
		if t.State != TunnelOpen {
			continue
		}
		var id localrelay.Identity
		if ident != nil {
			resolved, err := ident(&t)
			if err != nil {
				s.Close(t.ID)
				continue
			}
			id = resolved
		}
		reply, err := s.GrantTunnel(ctx, id, t.Kind, t.Host, t.Port, t.Machine)
		if err != nil {
			continue
		}
		t.GrantID, t.Token = reply.ID, reply.Token
		if t.Machine == "" {
			t.Machine = reply.Machine
		}
		s.Put(&t)
		if err := starter(ctx, &t); err != nil {
			s.Close(t.ID)
		}
	}
}

// save writes the tunnel state. The file is written whole and replaced
// atomically: a half-written state file would lose every tunnel.
func (s *Service) save() {
	if s == nil || s.path == "" {
		return
	}
	// One writer at a time: two concurrent saves would write the same
	// temporary file and leave a broken state behind, and every tunnel
	// would be gone after the next restart.
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	tunnels := s.List()
	raw, err := json.MarshalIndent(tunnels, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	// A unique temporary name: the file must not be shared with another
	// writer even by accident.
	tmp, err := os.CreateTemp(dir, filepath.Base(s.path)+".*.tmp")
	if err != nil {
		return
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(name, s.path); err != nil {
		return
	}
}

// load reads the tunnel state written by an earlier run.
func (s *Service) load() {
	if s == nil || s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var tunnels []Tunnel
	if err := json.Unmarshal(raw, &tunnels); err != nil {
		return
	}
	s.mu.Lock()
	for i := range tunnels {
		t := tunnels[i]
		if strings.TrimSpace(t.ID) == "" {
			continue
		}
		s.tunnels[t.ID] = &t
	}
	s.mu.Unlock()
}

// CloseTunnel revokes one tunnel on Hub and forgets it.
func (s *Service) CloseTunnel(ctx context.Context, id localrelay.Identity, tunnelID string) (bool, error) {
	tunnelID = strings.TrimSpace(tunnelID)
	if tunnelID == "" {
		return false, fmt.Errorf("id is required")
	}
	reply, err := s.Post(ctx, id, "close", map[string]any{"id": tunnelID})
	if err != nil {
		return false, err
	}
	s.Close(tunnelID)
	return reply.Closed, nil
}
