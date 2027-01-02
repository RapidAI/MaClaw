package rdprelay

import (
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// DefaultPairTimeout is how long a single peer waits for the other peer to join.
	DefaultPairTimeout = 30 * time.Second
	// DefaultPingInterval is the WebSocket keepalive ping interval.
	DefaultPingInterval = 15 * time.Second
	// DefaultPongTimeout is how long a peer may stay silent before forced disconnect.
	DefaultPongTimeout = 45 * time.Second
	// DefaultIdleTimeout closes inactive rooms with no forwarded traffic.
	DefaultIdleTimeout = 5 * time.Minute
)

// Config configures a shared Engine instance.
type Config struct {
	NodeID       string
	Version      string
	MaxRooms     int
	PairTimeout  time.Duration
	PingInterval time.Duration
	PongTimeout  time.Duration
	IdleTimeout  time.Duration
	// KeysProvider returns the current (ticketKey, passwordVersion) used to verify tickets.
	KeysProvider func() (ticketKey []byte, pwdVer int, err error)
}

// StatsSnapshot reports runtime metrics for /healthz and /api/v1/relay/stats.
type StatsSnapshot struct {
	NodeID        string `json:"relay_node_id"`
	Version       string `json:"version"`
	ActiveRooms   int    `json:"active_rooms"`
	MaxRooms      int    `json:"max_rooms"`
	TotalRooms    uint64 `json:"total_rooms"`
	BytesHostToV  uint64 `json:"bytes_host_to_viewer"`
	BytesVToHost  uint64 `json:"bytes_viewer_to_host"`
	DroppedFrames uint64 `json:"dropped_frames"`
	DroppedChunks uint64 `json:"dropped_chunks"`
	DroppedInputs uint64 `json:"dropped_observer_inputs"`
}

type peerConn struct {
	conn     *websocket.Conn
	role     string // host | viewer | observer
	queue    *MRDP3LaneQueue
	stopOnce sync.Once
	stopCh   chan struct{}
}

func newPeerConn(conn *websocket.Conn, role string) *peerConn {
	return &peerConn{
		conn:   conn,
		role:   role,
		queue:  NewMRDP3LaneQueue(DefaultControlQueueCap, DefaultVideoMaxBytes, DefaultVideoMaxChunks),
		stopCh: make(chan struct{}),
	}
}

func (p *peerConn) stop() {
	p.stopOnce.Do(func() {
		close(p.stopCh)
		p.queue.Close()
		_ = p.conn.Close()
	})
}

type room struct {
	id      string
	grantID string
	pwdVer  int
	tracker *ConnTracker
	release func()
	timer   *time.Timer

	mu         sync.Mutex
	host       *peerConn
	viewer     *peerConn
	paired     bool
	closed     bool
	lastActive atomic.Int64
	closeOnce  sync.Once
}

func (r *room) touch() {
	r.lastActive.Store(time.Now().UnixNano())
}

// Engine pairs MRDP/3 host and viewer WebSocket connections into isolated rooms
// and performs frame-unit congestion-aware bidirectional forwarding.
type Engine struct {
	cfg     Config
	limiter *Limiter

	mu    sync.Mutex
	rooms map[string]*room

	totalRooms    atomic.Uint64
	bytesHostToV  atomic.Uint64
	bytesVToHost  atomic.Uint64
	droppedFrames atomic.Uint64
	droppedChunks atomic.Uint64
	droppedInputs atomic.Uint64
}

// NewEngine creates a new shared MRDP/3 relay engine.
func NewEngine(cfg Config) *Engine {
	if cfg.MaxRooms <= 0 {
		cfg.MaxRooms = 32
	}
	if cfg.PairTimeout <= 0 {
		cfg.PairTimeout = DefaultPairTimeout
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	if cfg.PongTimeout <= 0 {
		cfg.PongTimeout = DefaultPongTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	return &Engine{
		cfg:     cfg,
		limiter: NewLimiter(cfg.MaxRooms),
		rooms:   make(map[string]*room),
	}
}

// NodeID returns the configured node identifier.
func (e *Engine) NodeID() string { return e.cfg.NodeID }

// Version returns the configured version string.
func (e *Engine) Version() string { return e.cfg.Version }

// MaxRooms returns the configured maximum room capacity.
func (e *Engine) MaxRooms() int { return e.cfg.MaxRooms }

// VerifyTicket validates a raw ticket using the engine's KeysProvider.
func (e *Engine) VerifyTicket(raw string) (RelayTicket, error) {
	if e.cfg.KeysProvider == nil {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	ticketKey, pwdVer, err := e.cfg.KeysProvider()
	if err != nil {
		return RelayTicket{}, err
	}
	return VerifyTicket(ticketKey, raw, pwdVer, time.Now())
}

// Stats returns a point-in-time snapshot of engine counters.
func (e *Engine) Stats() StatsSnapshot {
	e.mu.Lock()
	active := len(e.rooms)
	e.mu.Unlock()
	return StatsSnapshot{
		NodeID:        e.cfg.NodeID,
		Version:       e.cfg.Version,
		ActiveRooms:   active,
		MaxRooms:      e.cfg.MaxRooms,
		TotalRooms:    e.totalRooms.Load(),
		BytesHostToV:  e.bytesHostToV.Load(),
		BytesVToHost:  e.bytesVToHost.Load(),
		DroppedFrames: e.droppedFrames.Load(),
		DroppedChunks: e.droppedChunks.Load(),
		DroppedInputs: e.droppedInputs.Load(),
	}
}

// KickRoom immediately closes the room identified by roomID.
func (e *Engine) KickRoom(roomID string) bool {
	e.mu.Lock()
	rm := e.rooms[roomID]
	e.mu.Unlock()
	if rm == nil {
		return false
	}
	e.closeRoom(rm)
	return true
}

// KickGrant immediately closes all active rooms belonging to grantID.
func (e *Engine) KickGrant(grantID string) int {
	if grantID == "" {
		return 0
	}
	e.mu.Lock()
	var targets []*room
	for _, rm := range e.rooms {
		if rm.grantID == grantID {
			targets = append(targets, rm)
		}
	}
	e.mu.Unlock()
	for _, rm := range targets {
		e.closeRoom(rm)
	}
	return len(targets)
}

// KickBelowPasswordVersion immediately closes rooms whose ticket pwd_ver < minPwdVer.
func (e *Engine) KickBelowPasswordVersion(minPwdVer int) int {
	e.mu.Lock()
	var targets []*room
	for _, rm := range e.rooms {
		if rm.pwdVer < minPwdVer {
			targets = append(targets, rm)
		}
	}
	e.mu.Unlock()
	for _, rm := range targets {
		e.closeRoom(rm)
	}
	return len(targets)
}

// CloseAll closes every active room immediately (used on graceful shutdown).
func (e *Engine) CloseAll() {
	e.mu.Lock()
	targets := make([]*room, 0, len(e.rooms))
	for _, rm := range e.rooms {
		targets = append(targets, rm)
	}
	e.mu.Unlock()
	for _, rm := range targets {
		e.closeRoom(rm)
	}
}

func (e *Engine) closeRoom(rm *room) {
	rm.closeOnce.Do(func() {
		rm.mu.Lock()
		rm.closed = true
		if rm.timer != nil {
			rm.timer.Stop()
		}
		h := rm.host
		v := rm.viewer
		rm.host = nil
		rm.viewer = nil
		rm.mu.Unlock()

		e.mu.Lock()
		if e.rooms[rm.id] == rm {
			delete(e.rooms, rm.id)
		}
		e.mu.Unlock()

		rm.tracker.CloseAll()
		log.Printf("[rdprelay] room closed room=%s grant=%s", rm.id, rm.grantID)
		if h != nil {
			h.stop()
		}
		if v != nil {
			v.stop()
		}
		if rm.release != nil {
			rm.release()
		}
	})
}

// Join attaches an upgraded WebSocket connection to roomID as host or viewer/observer.
// It blocks until the room closes.
func (e *Engine) Join(conn *websocket.Conn, t RelayTicket) error {
	conn.SetReadLimit(MaxWSReadBytes)
	_ = conn.SetReadDeadline(time.Now().Add(e.cfg.PongTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(e.cfg.PongTimeout))
	})

	isHost := t.Role == RoleHost
	role := t.Role
	if !isHost && t.Permission != PermOperate {
		role = RoleObserver
	}

	peer := newPeerConn(conn, role)

	e.mu.Lock()
	rm, exists := e.rooms[t.RoomID]
	if !exists {
		release, err := e.limiter.Acquire()
		if err != nil {
			e.mu.Unlock()
			_ = conn.Close()
			return errors.New(ErrCodeCapacityFull)
		}
		rm = &room{
			id:      t.RoomID,
			grantID: t.GrantID,
			pwdVer:  t.PwdVer,
			tracker: NewConnTracker(),
			release: release,
		}
		rm.touch()
		rm.timer = time.AfterFunc(e.cfg.PairTimeout, func() {
			rm.mu.Lock()
			paired := rm.paired
			rm.mu.Unlock()
			if !paired {
				e.closeRoom(rm)
			}
		})
		e.rooms[t.RoomID] = rm
		e.totalRooms.Add(1)
	}
	e.mu.Unlock()

	rm.mu.Lock()
	if rm.closed {
		rm.mu.Unlock()
		peer.stop()
		return errors.New(ErrCodePairTimeout)
	}
	if isHost {
		if rm.host != nil {
			rm.mu.Unlock()
			peer.stop()
			return errors.New(ErrCodeRoomSlotTaken)
		}
		rm.host = peer
	} else {
		if rm.viewer != nil {
			rm.mu.Unlock()
			peer.stop()
			return errors.New(ErrCodeRoomSlotTaken)
		}
		rm.viewer = peer
	}
	untrack, ok := rm.tracker.Track(conn)
	if !ok {
		rm.mu.Unlock()
		peer.stop()
		return errors.New(ErrCodePairTimeout)
	}
	defer untrack()

	var hostPeer, viewerPeer *peerConn
	startPair := false
	if rm.host != nil && rm.viewer != nil && !rm.paired {
		rm.paired = true
		if rm.timer != nil {
			rm.timer.Stop()
		}
		hostPeer = rm.host
		viewerPeer = rm.viewer
		startPair = true
	}
	rm.mu.Unlock()

	if startPair {
		log.Printf("[rdprelay] room paired room=%s grant=%s viewer_role=%s", rm.id, rm.grantID, viewerPeer.role)
		go e.pump(rm, hostPeer, viewerPeer, true)
		go e.pump(rm, viewerPeer, hostPeer, false)
		go e.writeLoop(rm, hostPeer)
		go e.writeLoop(rm, viewerPeer)
	}

	// Ensure single-reader ownership on conn: never call ReadMessage concurrently.
	// Wait until paired (or room closed) before starting pump().
	if !startPair {
		for {
			rm.mu.Lock()
			paired := rm.paired
			closed := rm.closed
			rm.mu.Unlock()
			if paired || closed {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		_ = conn.SetReadDeadline(time.Now().Add(e.cfg.PongTimeout))
	}

	// Block until stopped.
	<-peer.stopCh
	return nil
}

func (e *Engine) pump(rm *room, src, dst *peerConn, fromHost bool) {
	defer e.closeRoom(rm)
	for {
		mt, data, err := src.conn.ReadMessage()
		if err != nil {
			return
		}
		if mt != websocket.BinaryMessage {
			continue
		}
		info, err := InspectMRDP3(data)
		if err != nil {
			log.Printf("[rdprelay] drop invalid mrdp3 frame room=%s from_host=%v err=%v", rm.id, fromHost, err)
			return
		}
		if !fromHost && ShouldDropForObserver(info, src.role) {
			e.droppedInputs.Add(1)
			continue
		}
		rm.touch()
		if fromHost {
			e.bytesHostToV.Add(uint64(len(data)))
		} else {
			e.bytesVToHost.Add(uint64(len(data)))
		}
		prevFrames, prevChunks := dst.queue.Stats()
		dst.queue.Push(info, data)
		newFrames, newChunks := dst.queue.Stats()
		if newFrames > prevFrames {
			e.droppedFrames.Add(newFrames - prevFrames)
		}
		if newChunks > prevChunks {
			e.droppedChunks.Add(newChunks - prevChunks)
		}
	}
}

func (e *Engine) writeLoop(rm *room, dst *peerConn) {
	defer e.closeRoom(rm)
	pingTicker := time.NewTicker(e.cfg.PingInterval)
	defer pingTicker.Stop()

	for {
		// Drain all queued frames before waiting.
		for {
			msg, ok := dst.queue.Pop()
			if !ok {
				break
			}
			_ = dst.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := dst.conn.WriteMessage(websocket.BinaryMessage, msg); err != nil {
				return
			}
		}

		select {
		case <-dst.stopCh:
			return
		case _, ok := <-dst.queue.Notify():
			if !ok {
				return
			}
		case <-pingTicker.C:
			last := time.Unix(0, rm.lastActive.Load())
			if time.Since(last) > e.cfg.IdleTimeout {
				return
			}
			_ = dst.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := dst.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
