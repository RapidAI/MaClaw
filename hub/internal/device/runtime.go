package device

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/ws"
)

var ErrMachineOffline = errors.New("machine is offline")
var ErrMachineSendBufferFull = errors.New("machine send buffer full")

type MachineRepository interface {
	Create(ctx context.Context, machine *store.Machine) error
	GetByID(ctx context.Context, id string) (*store.Machine, error)
	ListByUserID(ctx context.Context, userID string) ([]*store.Machine, error)
	ListByTenant(ctx context.Context, tenantID string) ([]*store.Machine, error)
	ListAll(ctx context.Context) ([]*store.Machine, error)
	Delete(ctx context.Context, machineID string) error
	DeleteByUserID(ctx context.Context, userID string) (int64, error)
	DeleteByTenantUserID(ctx context.Context, tenantID, userID string) (int64, error)
	ForceDeleteByUserID(ctx context.Context, userID string) (int64, error)
	ForceDeleteByTenantUserID(ctx context.Context, tenantID, userID string) (int64, error)
	DeleteOffline(ctx context.Context) (int64, error)
	DeleteOfflineByTenant(ctx context.Context, tenantID string) (int64, error)
	DeleteOfflineByUserID(ctx context.Context, userID string) (int64, error)
	UpdateMetadata(ctx context.Context, machineID string, metadata store.MachineMetadata) error
	UpdateStatus(ctx context.Context, machineID string, status string) error
	UpdateHeartbeat(ctx context.Context, machineID string, at time.Time) error
	UpdateAlias(ctx context.Context, machineID string, alias string) error
	// ResetAllOnline sets status='offline' for every machine whose status
	// is currently 'online'. Called once at Hub startup to clear stale
	// status left behind by a previous unclean shutdown.
	ResetAllOnline(ctx context.Context) (int64, error)
}

type Runtime struct {
	mu sync.RWMutex

	desktopsByMachine map[string]*ws.ConnContext
	metadataByMachine map[string]MachineRuntimeInfo
	lastHeartbeatAt   map[string]time.Time
	// lastMetadataWrite mirrors the metadata last persisted by the
	// heartbeat/online paths so unchanged heartbeats can skip the DB write.
	lastMetadataWrite map[string]store.MachineMetadata
	// lastTokenUsage mirrors the last LLM token usage snapshot persisted for
	// a machine, so repeated heartbeats carrying the same cumulative counters
	// skip the RecordUserTokenUsageSnapshot precheck query (DB-8).
	lastTokenUsage map[string]store.UserTokenUsage
	events         []MachineEvent
}

// ClusterHooks wires optional cluster-wide presence and cross-node WS relay
// without coupling device.Service to corelib/cluster directly.
type ClusterHooks struct {
	OnOnline       func(machineID string, connEpoch int64, llmConfigured bool)
	OnOffline      func(machineID string)
	IsRemoteOnline func(machineID string) (online bool, llmConfigured bool)
	SendRemote     func(ctx context.Context, machineID, requestID string, msg any) error
}

type Service struct {
	repo    MachineRepository
	runtime *Runtime

	// OnMultiDeviceOnline is called (in a goroutine) when a user's second
	// device comes online. The callback receives the userID and a list of
	// all online machine display names. Used to push IM usage guidance.
	OnMultiDeviceOnline func(tenantID, userID string, machineNames []string)

	// repoMaintPush delivers persisted GitHub repo-maint rows once this
	// machine is online. It must call SendToOnlineMachine, never SendToMachine,
	// so an offline desktop does not consume the short in-memory queue.
	repoMaintPush func(machineID string)

	clusterMu    sync.RWMutex
	clusterHooks ClusterHooks
}

// SetClusterHooks registers optional cluster presence and cross-node relay callbacks.
func (s *Service) SetClusterHooks(h ClusterHooks) {
	if s == nil {
		return
	}
	s.clusterMu.Lock()
	s.clusterHooks = h
	s.clusterMu.Unlock()
}

func (s *Service) getClusterHooks() ClusterHooks {
	if s == nil {
		return ClusterHooks{}
	}
	s.clusterMu.RLock()
	h := s.clusterHooks
	s.clusterMu.RUnlock()
	return h
}

func (s *Service) remoteOnlineState(machineID string) (bool, bool) {
	h := s.getClusterHooks()
	if h.IsRemoteOnline == nil {
		return false, false
	}
	return h.IsRemoteOnline(machineID)
}

func (s *Service) isRemoteOnline(machineID string) bool {
	online, _ := s.remoteOnlineState(machineID)
	return online
}

func (s *Service) notifyClusterOnline(machineID string, llmConfigured bool) {
	h := s.getClusterHooks()
	if h.OnOnline != nil && machineID != "" {
		h.OnOnline(machineID, time.Now().UnixNano(), llmConfigured)
	}
}

func (s *Service) notifyClusterOffline(machineID string) {
	h := s.getClusterHooks()
	if h.OnOffline != nil && machineID != "" {
		h.OnOffline(machineID)
	}
}

func extractRequestIDFromMsg(msg any) string {
	switch m := msg.(type) {
	case map[string]any:
		if v, ok := m["request_id"].(string); ok {
			return v
		}
	case map[string]string:
		return m["request_id"]
	}
	return ""
}

func (s *Service) trySendRemote(machineID string, msg any) (bool, error) {
	h := s.getClusterHooks()
	if h.SendRemote == nil {
		return false, nil
	}
	if h.IsRemoteOnline != nil {
		if online, _ := h.IsRemoteOnline(machineID); !online {
			return false, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.SendRemote(ctx, machineID, extractRequestIDFromMsg(msg), msg); err != nil {
		return false, err
	}
	return true, nil
}

// SetOnlineHook registers the repo-maint wakeup. MarkOnline calls it beside
// DrainPendingMessages, including when the machine repository is not wired.
func (s *Service) SetOnlineHook(fn func(machineID string)) {
	if s == nil {
		return
	}
	s.repoMaintPush = fn
}

func (s *Service) notifyRepoMaintOnline(machineID string) {
	if s == nil || s.repoMaintPush == nil {
		return
	}
	go s.repoMaintPush(machineID)
}

// TokenUsageSnapshotUnchanged reports whether the last snapshot persisted for
// this machine already equals usage. The WS heartbeat path uses it to skip the
// RecordUserTokenUsageSnapshot read-before-write check on idle heartbeats.
func (s *Service) TokenUsageSnapshotUnchanged(machineID string, usage store.UserTokenUsage) bool {
	if s == nil || s.runtime == nil || machineID == "" {
		return false
	}
	s.runtime.mu.RLock()
	last, ok := s.runtime.lastTokenUsage[machineID]
	s.runtime.mu.RUnlock()
	return ok && last == usage
}

// NoteTokenUsageSnapshot records the snapshot now known to be persisted.
func (s *Service) NoteTokenUsageSnapshot(machineID string, usage store.UserTokenUsage) {
	if s == nil || s.runtime == nil || machineID == "" {
		return
	}
	s.runtime.mu.Lock()
	s.runtime.lastTokenUsage[machineID] = usage
	s.runtime.mu.Unlock()
}

func (s *Service) IsMachineOnline(machineID string) bool {
	s.runtime.mu.RLock()
	conn := s.runtime.desktopsByMachine[machineID]
	local := conn != nil && conn.Conn != nil
	s.runtime.mu.RUnlock()
	if local {
		return true
	}
	return s.isRemoteOnline(machineID)
}

type MachineRuntimeInfo struct {
	MachineID            string     `json:"machine_id"`
	TenantID             string     `json:"tenant_id,omitempty"`
	UserID               string     `json:"user_id,omitempty"`
	Name                 string     `json:"name,omitempty"`
	Alias                string     `json:"alias,omitempty"`
	Platform             string     `json:"platform,omitempty"`
	Hostname             string     `json:"hostname,omitempty"`
	Arch                 string     `json:"arch,omitempty"`
	AppVersion           string     `json:"app_version,omitempty"`
	HeartbeatIntervalSec int        `json:"heartbeat_interval_sec,omitempty"`
	ActiveSessions       int        `json:"active_sessions,omitempty"`
	Status               string     `json:"status,omitempty"`
	LastSeenAt           *time.Time `json:"last_seen_at,omitempty"`
	Role                 string     `json:"role,omitempty"`
	Online               bool       `json:"online"`
	LLMConfigured        bool       `json:"llm_configured"`
	// AdaptivePrompt is the latest process-level adaptive prompt stats from heartbeat.
	AdaptivePrompt *corelib.AdaptivePromptStat `json:"adaptive_prompt,omitempty"`
	// CostOps is the latest cost-route + daily fleet snapshot from heartbeat.
	CostOps *corelib.CostOpsStat `json:"cost_ops,omitempty"`
}

type MachineEvent struct {
	Timestamp int64  `json:"timestamp"`
	TenantID  string `json:"tenant_id,omitempty"`
	MachineID string `json:"machine_id"`
	UserID    string `json:"user_id,omitempty"`
	Type      string `json:"type"`
	Message   string `json:"message,omitempty"`
}

func NewRuntime() *Runtime {
	return &Runtime{
		desktopsByMachine: map[string]*ws.ConnContext{},
		metadataByMachine: map[string]MachineRuntimeInfo{},
		lastHeartbeatAt:   map[string]time.Time{},
		lastMetadataWrite: map[string]store.MachineMetadata{},
		lastTokenUsage:    map[string]store.UserTokenUsage{},
		events:            make([]MachineEvent, 0, 128),
	}
}

// PendingMessages is the per-machine message queue used to buffer messages
// sent while a machine is temporarily offline (e.g., during Hub redeployment).
// Messages are drained and delivered when the machine reconnects via MarkOnline.
var PendingMessages = NewPendingMessageQueue()

func init() {
	// Background GC: clean up expired/empty entries for permanently offline
	// machines every 10 minutes. Prevents unbounded map growth.
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			PendingMessages.GC()
		}
	}()
}

func NewService(repo MachineRepository, runtime *Runtime) *Service {
	return &Service{repo: repo, runtime: runtime}
}

// ResetStaleOnlineStatus resets all DB machines with status='online' to
// 'offline'. Must be called once at Hub startup, before any WebSocket
// connections are accepted. At startup the runtime is empty (no machine
// is connected yet), so any 'online' status in the DB is stale — left
// behind by a previous unclean shutdown (crash, kill -9, power loss).
// Machines that are actually online will re-register via MarkOnline when
// their WebSocket reconnects.
func (s *Service) ResetStaleOnlineStatus(ctx context.Context) {
	if s.repo == nil {
		return
	}
	count, err := s.repo.ResetAllOnline(ctx)
	if err != nil {
		log.Printf("[device] ResetStaleOnlineStatus: failed: %v", err)
		return
	}
	if count > 0 {
		log.Printf("[device] ResetStaleOnlineStatus: reset %d stale 'online' machines to 'offline'", count)
	}
}

func (s *Service) BindDesktop(machineID string, ctx *ws.ConnContext) {
	log.Printf("[device] BindDesktop: machine_id=%s user_id=%s conn=%v", machineID, safeConnUserID(ctx), ctx.Conn != nil)
	s.runtime.mu.Lock()
	prev := s.runtime.desktopsByMachine[machineID]
	if prev != nil {
		log.Printf("[device] BindDesktop: replacing existing connection for machine_id=%s (prev_user=%s)", machineID, safeConnUserID(prev))
	}
	s.runtime.desktopsByMachine[machineID] = ctx
	log.Printf("[device] BindDesktop: runtime now has %d machines in desktopsByMachine", len(s.runtime.desktopsByMachine))
	s.appendEventLocked(MachineEvent{
		Timestamp: time.Now().Unix(),
		MachineID: machineID,
		UserID:    safeConnUserID(ctx),
		Type:      "bind",
		Message:   "machine websocket bound",
	})
	llmReady := s.runtime.metadataByMachine[machineID].LLMConfigured
	s.runtime.mu.Unlock()
	s.notifyClusterOnline(machineID, llmReady)
}

func (s *Service) UnbindDesktop(ctx context.Context, machineID string, conn *ws.ConnContext) error {
	log.Printf("[device] UnbindDesktop: machine_id=%s user_id=%s", machineID, safeConnUserID(conn))
	removed := false
	s.runtime.mu.Lock()
	current := s.runtime.desktopsByMachine[machineID]
	if current == conn || conn == nil {
		delete(s.runtime.desktopsByMachine, machineID)
		removed = true
		log.Printf("[device] UnbindDesktop: removed machine_id=%s from runtime (match=%v, conn_nil=%v)", machineID, current == conn, conn == nil)
		s.appendEventLocked(MachineEvent{
			Timestamp: time.Now().Unix(),
			MachineID: machineID,
			UserID:    safeConnUserID(current),
			Type:      "unbind",
			Message:   "machine websocket unbound",
		})
	} else {
		log.Printf("[device] UnbindDesktop: skipped removal for machine_id=%s (conn mismatch: current=%p, provided=%p)", machineID, current, conn)
	}
	log.Printf("[device] UnbindDesktop: runtime now has %d machines in desktopsByMachine", len(s.runtime.desktopsByMachine))
	s.runtime.mu.Unlock()

	if removed {
		s.notifyClusterOffline(machineID)
	}

	if s.repo == nil {
		return nil
	}
	if s.isRemoteOnline(machineID) {
		log.Printf("[device] UnbindDesktop: machine_id=%s is online on peer cluster node, skipping DB offline update", machineID)
		return nil
	}
	log.Printf("[device] UnbindDesktop: updating DB status to 'offline' for machine_id=%s", machineID)
	return s.repo.UpdateStatus(ctx, machineID, "offline")
}

func (s *Service) MarkOnline(ctx context.Context, machineID string, hello ws.MachineHelloPayload) error {
	log.Printf("[device] MarkOnline: machine_id=%s name=%s platform=%s hostname=%s arch=%s version=%s heartbeat=%d",
		machineID, hello.Name, hello.Platform, hello.Hostname, hello.Arch, hello.AppVersion, hello.HeartbeatIntervalSec)
	now := time.Now()
	s.runtime.mu.Lock()
	conn := s.runtime.desktopsByMachine[machineID]
	if conn == nil {
		log.Printf("[device] MarkOnline WARNING: no connection in desktopsByMachine for machine_id=%s", machineID)
	} else {
		log.Printf("[device] MarkOnline: connection found for machine_id=%s user_id=%s conn_valid=%v", machineID, safeConnUserID(conn), conn.Conn != nil)
	}
	info := s.runtime.metadataByMachine[machineID]
	info.MachineID = machineID
	info.Name = defaultMachineName(hello.Name)
	info.Platform = defaultMachinePlatform(hello.Platform)
	info.Hostname = strings.TrimSpace(hello.Hostname)
	info.Arch = strings.TrimSpace(hello.Arch)
	info.AppVersion = strings.TrimSpace(hello.AppVersion)
	info.HeartbeatIntervalSec = normalizeHeartbeatInterval(hello.HeartbeatIntervalSec)
	// Apply nickname from hello payload (persisted on client side).
	var assignedNickname string
	if nn := strings.TrimSpace(hello.Nickname); nn != "" {
		// Client reported a nickname 闂?check for Alias conflict with
		// same-user online machines before accepting it.
		aliasConflict := false
		if conn != nil {
			for otherID, otherConn := range s.runtime.desktopsByMachine {
				if otherID == machineID || otherConn == nil || otherConn.Conn == nil {
					continue
				}
				if otherConn.UserID != conn.UserID {
					continue
				}
				if otherMeta, ok := s.runtime.metadataByMachine[otherID]; ok {
					if strings.EqualFold(otherMeta.Alias, nn) {
						aliasConflict = true
						break
					}
				}
			}
		}
		if aliasConflict {
			// Nickname conflicts with another online device 闂?reassign.
			assignedNickname = s.pickNicknameLocked(machineID, conn)
			if assignedNickname != "" {
				info.Alias = assignedNickname
				log.Printf("[device] MarkOnline: nickname=%q conflicts, reassigned=%q for machine_id=%s", nn, assignedNickname, machineID)
			}
		} else {
			info.Alias = nn
			log.Printf("[device] MarkOnline: nickname=%q for machine_id=%s", nn, machineID)
		}
	} else if info.Alias == "" {
		// No nickname provided and none previously set 闂?auto-assign one
		// so the device has a stable identity in IM from the start.
		assignedNickname = s.pickNicknameLocked(machineID, conn)
		if assignedNickname != "" {
			info.Alias = assignedNickname
			log.Printf("[device] MarkOnline: auto-assigned nickname=%q for machine_id=%s", assignedNickname, machineID)
		}
	}
	info.Online = true
	info.Status = "online"
	info.LastSeenAt = &now
	// Extract LLM configuration status from capabilities.
	if caps, ok := hello.Capabilities["llm_configured"]; ok {
		if v, ok := caps.(bool); ok {
			info.LLMConfigured = v
		}
	}

	// Check for name conflict among same-user online machines.
	var conflictWith string
	if conn != nil && info.Name != "" && assignedNickname == "" {
		for otherID, otherConn := range s.runtime.desktopsByMachine {
			if otherID == machineID || otherConn == nil || otherConn.Conn == nil {
				continue
			}
			if otherConn.UserID != conn.UserID {
				continue
			}
			if otherMeta, ok := s.runtime.metadataByMachine[otherID]; ok {
				if strings.EqualFold(otherMeta.Name, info.Name) {
					conflictWith = otherMeta.Name
					break
				}
			}
		}
	}

	s.runtime.metadataByMachine[machineID] = info
	s.runtime.lastHeartbeatAt[machineID] = now
	s.appendEventLocked(MachineEvent{
		Timestamp: now.Unix(),
		MachineID: machineID,
		UserID:    safeConnUserID(conn),
		Type:      "online",
		Message:   "machine marked online",
	})

	// Count online machines for the same user (for multi-device guide).
	var onlineNames []string
	if conn != nil {
		for otherID, otherConn := range s.runtime.desktopsByMachine {
			if otherConn == nil || otherConn.Conn == nil || otherConn.UserID != conn.UserID {
				continue
			}
			if otherMeta, ok := s.runtime.metadataByMachine[otherID]; ok && otherMeta.Online {
				name := otherMeta.Alias
				if name == "" {
					name = otherMeta.Name
				}
				onlineNames = append(onlineNames, name)
			}
		}
	}

	s.runtime.mu.Unlock()
	s.notifyClusterOnline(machineID, info.LLMConfigured)

	// Notify the machine about its auto-assigned nickname so it can
	// remember it and report it on subsequent connections.
	if assignedNickname != "" {
		_ = s.SendToMachine(machineID, map[string]any{
			"type": "machine.nickname_assigned",
			"payload": map[string]any{
				"nickname": assignedNickname,
			},
		})
	}

	// Notify the machine about name conflict via WebSocket (non-blocking).
	if conflictWith != "" {
		log.Printf("[device] MarkOnline: name conflict for machine_id=%s name=%q (already used by another online machine)", machineID, conflictWith)
		_ = s.SendToMachine(machineID, map[string]any{
			"type": "machine.name_conflict",
			"payload": map[string]any{
				"name":    conflictWith,
				"message": fmt.Sprintf("Machine name %q is already used by another online device. Rename it so IM can tell them apart.", conflictWith),
			},
		})
	}

	// When the second device comes online, push a usage guide to the user's IM.
	if len(onlineNames) == 2 && s.OnMultiDeviceOnline != nil {
		userID := safeConnUserID(conn)
		tenantID := ""
		if conn != nil {
			tenantID = conn.TenantID
		}
		go s.OnMultiDeviceOnline(tenantID, userID, onlineNames)
	}

	if s.repo == nil {
		log.Printf("[device] MarkOnline: no repo, skipping DB update for machine_id=%s", machineID)
		s.notifyRepoMaintOnline(machineID)
		return nil
	}
	if err := s.repo.UpdateMetadata(ctx, machineID, store.MachineMetadata{
		Name:                 info.Name,
		Platform:             info.Platform,
		Hostname:             info.Hostname,
		Arch:                 info.Arch,
		AppVersion:           info.AppVersion,
		HeartbeatIntervalSec: info.HeartbeatIntervalSec,
	}); err != nil {
		log.Printf("[device] MarkOnline ERROR: UpdateMetadata failed for machine_id=%s: %v", machineID, err)
		return err
	}
	s.runtime.mu.Lock()
	s.runtime.lastMetadataWrite[machineID] = store.MachineMetadata{
		Name:                 info.Name,
		Platform:             info.Platform,
		Hostname:             info.Hostname,
		Arch:                 info.Arch,
		AppVersion:           info.AppVersion,
		HeartbeatIntervalSec: info.HeartbeatIntervalSec,
	}
	s.runtime.mu.Unlock()
	if err := s.repo.UpdateStatus(ctx, machineID, "online"); err != nil {
		log.Printf("[device] MarkOnline ERROR: UpdateStatus failed for machine_id=%s: %v", machineID, err)
		return err
	}
	// Persist Alias to DB when set (from hello payload or auto-assigned).
	if info.Alias != "" {
		if err := s.repo.UpdateAlias(ctx, machineID, info.Alias); err != nil {
			log.Printf("[device] MarkOnline WARNING: UpdateAlias failed for machine_id=%s: %v", machineID, err)
		}
	}
	log.Printf("[device] MarkOnline: DB status set to 'online' for machine_id=%s", machineID)
	if err := s.repo.UpdateHeartbeat(ctx, machineID, now); err != nil {
		return err
	}

	// Deliver any messages that were buffered while the machine was offline.
	// This covers Hub redeployment scenarios where users sent messages during
	// the brief disconnection window.
	go s.DrainPendingMessages(machineID)
	s.notifyRepoMaintOnline(machineID)

	return nil
}

func (s *Service) Heartbeat(ctx context.Context, machineID string, heartbeat ws.MachineHeartbeatPayload) error {
	now := time.Now()
	s.runtime.mu.Lock()
	conn := s.runtime.desktopsByMachine[machineID]
	info := s.runtime.metadataByMachine[machineID]
	info.MachineID = machineID
	info.ActiveSessions = heartbeat.ActiveSessions
	if strings.TrimSpace(heartbeat.AppVersion) != "" {
		info.AppVersion = strings.TrimSpace(heartbeat.AppVersion)
	}
	if heartbeat.HeartbeatIntervalSec > 0 {
		info.HeartbeatIntervalSec = normalizeHeartbeatInterval(heartbeat.HeartbeatIntervalSec)
	}
	info.Online = true
	info.Status = "online"
	if heartbeat.LLMConfigured != nil {
		info.LLMConfigured = *heartbeat.LLMConfigured
	}
	if heartbeat.AdaptivePrompt != nil && !heartbeat.AdaptivePrompt.Empty() {
		// Copy so callers cannot mutate runtime state via shared pointer.
		snap := *heartbeat.AdaptivePrompt
		info.AdaptivePrompt = &snap
	}
	if heartbeat.CostOps != nil && !heartbeat.CostOps.Empty() {
		snap := *heartbeat.CostOps
		info.CostOps = &snap
	}
	lastAccepted := s.runtime.lastHeartbeatAt[machineID]
	shouldAccept := lastAccepted.IsZero() || now.Sub(lastAccepted) >= 5*time.Second
	if shouldAccept {
		info.LastSeenAt = &now
		s.runtime.lastHeartbeatAt[machineID] = now
	}
	s.runtime.metadataByMachine[machineID] = info
	s.appendEventLocked(MachineEvent{
		Timestamp: now.Unix(),
		MachineID: machineID,
		UserID:    safeConnUserID(conn),
		Type:      heartbeatEventType(shouldAccept),
		Message:   heartbeatEventMessage(shouldAccept),
	})
	s.runtime.mu.Unlock()
	if conn != nil && conn.Conn != nil {
		s.notifyClusterOnline(machineID, info.LLMConfigured)
	}

	if s.repo == nil {
		return nil
	}
	meta := store.MachineMetadata{
		Name:                 defaultMachineName(info.Name),
		Platform:             defaultMachinePlatform(info.Platform),
		Hostname:             info.Hostname,
		Arch:                 info.Arch,
		AppVersion:           info.AppVersion,
		HeartbeatIntervalSec: info.HeartbeatIntervalSec,
	}
	s.runtime.mu.RLock()
	metadataUnchanged := s.runtime.lastMetadataWrite[machineID] == meta
	s.runtime.mu.RUnlock()
	if !metadataUnchanged {
		if err := s.repo.UpdateMetadata(ctx, machineID, meta); err != nil {
			return err
		}
		s.runtime.mu.Lock()
		s.runtime.lastMetadataWrite[machineID] = meta
		s.runtime.mu.Unlock()
	}
	if !shouldAccept {
		return nil
	}
	return s.repo.UpdateHeartbeat(ctx, machineID, now)
}

func (s *Service) SendToMachine(machineID string, msg any) error {
	s.runtime.mu.RLock()
	conn := s.runtime.desktopsByMachine[machineID]
	s.runtime.mu.RUnlock()
	if conn == nil || conn.Conn == nil {
		if delivered, err := s.trySendRemote(machineID, msg); delivered && err == nil {
			s.recordEvent(MachineEvent{
				Timestamp: time.Now().Unix(),
				MachineID: machineID,
				Type:      "send.remote",
				Message:   "command relayed to peer cluster node",
			})
			return nil
		}
		// Buffer the message for delivery when the machine reconnects.
		// This covers transient offline periods during Hub redeployment.
		PendingMessages.Enqueue(machineID, msg)
		s.recordEvent(MachineEvent{
			Timestamp: time.Now().Unix(),
			MachineID: machineID,
			Type:      "send.queued",
			Message:   "machine offline, message queued for reconnect delivery",
		})
		return ErrMachineOffline
	}
	log.Printf("[device] SendToMachine: machine_id=%s conn=%p sendCh_len=%d", machineID, conn, len(conn.SendChDiag()))
	s.recordEvent(MachineEvent{
		Timestamp: time.Now().Unix(),
		MachineID: machineID,
		UserID:    safeConnUserID(conn),
		Type:      "send",
		Message:   "command dispatched to machine",
	})
	if !conn.Send(msg) {
		log.Printf("[device] SendToMachine: Send returned false (buffer full) machine_id=%s", machineID)
		s.recordEvent(MachineEvent{
			Timestamp: time.Now().Unix(),
			MachineID: machineID,
			UserID:    safeConnUserID(conn),
			Type:      "send.failed",
			Message:   "machine send buffer full during command dispatch",
		})
		return fmt.Errorf("%w: %w", ErrMachineOffline, ErrMachineSendBufferFull)
	}
	log.Printf("[device] SendToMachine: Send OK machine_id=%s", machineID)
	return nil
}

// FanoutControlEvent delivers one control message to every live desktop in
// the tenant. MaClaw Help has no machine id, so a list update cannot go
// through SendToMachine(""). The connection ids are copied under the read
// lock and sent after it is released.
func (s *Service) FanoutControlEvent(tenantID string, msg any) error {
	if s == nil || s.runtime == nil {
		return nil
	}
	tenantID = store.NormalizeTenantID(tenantID)
	s.runtime.mu.RLock()
	ids := make([]string, 0)
	for id, conn := range s.runtime.desktopsByMachine {
		if conn == nil || conn.Conn == nil {
			continue
		}
		if store.NormalizeTenantID(conn.TenantID) != tenantID {
			continue
		}
		ids = append(ids, id)
	}
	s.runtime.mu.RUnlock()
	var first error
	for _, id := range ids {
		if err := s.SendToMachine(id, msg); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// DrainPendingMessages delivers all buffered messages for a machine that
// were queued while it was offline. Called after MarkOnline to ensure the
// machine receives messages sent during Hub redeployment.
func (s *Service) DrainPendingMessages(machineID string) {
	pending := PendingMessages.Drain(machineID)
	if len(pending) == 0 {
		return
	}
	log.Printf("[device] DrainPendingMessages: delivering %d buffered messages to machine_id=%s", len(pending), machineID)
	for i, msg := range pending {
		// Use sendDirect (no re-enqueue on failure) to avoid infinite
		// re-queue loops if the machine drops again during drain.
		if err := s.sendDirect(machineID, msg); err != nil {
			// Re-enqueue remaining undelivered messages for next reconnect.
			for _, rem := range pending[i:] {
				PendingMessages.Enqueue(machineID, rem)
			}
			log.Printf("[device] DrainPendingMessages: delivery failed for machine_id=%s, re-queued %d remaining: %v", machineID, len(pending)-i, err)
			break
		}
	}
}

// SendToOnlineMachine delivers a request that must not run later.
// SendToMachine queues the payload when the desktop is offline and
// replays it on reconnect. A remote-control call has already returned
// "offline" to the controller by then, so the queued command would
// create a task or send a message with nobody waiting for the result.
func (s *Service) SendToOnlineMachine(machineID string, msg any) error {
	if err := s.sendDirect(machineID, msg); err == nil {
		return nil
	} else if !errors.Is(err, ErrMachineOffline) {
		return err
	}
	if delivered, err := s.trySendRemote(machineID, msg); delivered && err == nil {
		return nil
	}
	return ErrMachineOffline
}

// SendLocalOnlineMachine delivers directly to a locally connected machine only
// (never relays back across the cluster), preventing relay routing loops.
func (s *Service) SendLocalOnlineMachine(machineID string, msg any) error {
	return s.sendDirect(machineID, msg)
}

// sendDirect sends a message to a machine without buffering to the pending
// queue on failure. Used by DrainPendingMessages to avoid re-enqueue loops.
func (s *Service) sendDirect(machineID string, msg any) error {
	s.runtime.mu.RLock()
	conn := s.runtime.desktopsByMachine[machineID]
	s.runtime.mu.RUnlock()
	if conn == nil || conn.Conn == nil {
		return ErrMachineOffline
	}
	if !conn.Send(msg) {
		return ErrMachineSendBufferFull
	}
	return nil
}

// BroadcastOnlineRaw fans out one pre-serialized JSON frame to all currently online
// machines in machineIDs using a single shared prepared WebSocket frame.
// Offline machines are skipped without enqueuing into PendingMessages (suited for
// push+pull subsystems such as notifications) and without per-machine logging or
// repeated lock acquisitions.
func (s *Service) BroadcastOnlineRaw(machineIDs []string, rawJSON []byte) int {
	if s == nil || s.runtime == nil || len(machineIDs) == 0 || len(rawJSON) == 0 {
		return 0
	}
	conns := make([]*ws.ConnContext, 0, len(machineIDs))
	seen := make(map[string]struct{}, len(machineIDs))
	s.runtime.mu.RLock()
	for _, id := range machineIDs {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if conn := s.runtime.desktopsByMachine[id]; conn != nil && conn.Conn != nil {
			conns = append(conns, conn)
		}
	}
	s.runtime.mu.RUnlock()
	if len(conns) == 0 {
		return 0
	}
	framed := ws.NewPreparedRawMessage(rawJSON)
	if framed == nil {
		return 0
	}

	delivered := 0
	for _, conn := range conns {
		if conn.Send(framed) {
			delivered++
		}
	}
	return delivered
}

// BroadcastAllOnlineRaw fans out one pre-serialized JSON frame to every currently
// connected desktop machine using a single shared prepared WebSocket frame.
func (s *Service) BroadcastAllOnlineRaw(rawJSON []byte) int {
	if s == nil || s.runtime == nil || len(rawJSON) == 0 {
		return 0
	}
	s.runtime.mu.RLock()
	conns := make([]*ws.ConnContext, 0, len(s.runtime.desktopsByMachine))
	for _, conn := range s.runtime.desktopsByMachine {
		if conn != nil && conn.Conn != nil {
			conns = append(conns, conn)
		}
	}
	s.runtime.mu.RUnlock()
	if len(conns) == 0 {
		return 0
	}
	framed := ws.NewPreparedRawMessage(rawJSON)
	if framed == nil {
		return 0
	}

	delivered := 0
	for _, conn := range conns {
		if conn.Send(framed) {
			delivered++
		}
	}
	return delivered
}

// GracefulCloseAll sends WebSocket close(1001, "server going away") to all
// connected machines, signaling a planned shutdown (e.g., Hub redeployment).
// Clients that receive close(1001) use fast reconnect (100ms backoff) instead
// of the normal exponential backoff (500ms → 30s), enabling sub-second
// reconnection to the new Hub instance.
//
// Must be called during Hub graceful shutdown, BEFORE the HTTP server stops
// accepting connections.
func (s *Service) GracefulCloseAll() {
	s.runtime.mu.RLock()
	conns := make([]*ws.ConnContext, 0, len(s.runtime.desktopsByMachine))
	machineIDs := make([]string, 0, len(s.runtime.desktopsByMachine))
	for machineID, conn := range s.runtime.desktopsByMachine {
		if conn != nil && conn.Conn != nil {
			conns = append(conns, conn)
			machineIDs = append(machineIDs, machineID)
		}
	}
	s.runtime.mu.RUnlock()

	if len(conns) == 0 {
		return
	}

	log.Printf("[device] GracefulCloseAll: sending close(1001) to %d connected machines", len(conns))
	closeMsg := websocket.FormatCloseMessage(websocket.CloseGoingAway, "server restarting")
	deadline := time.Now().Add(3 * time.Second)
	for i, conn := range conns {
		s.notifyClusterOffline(machineIDs[i])
		// WriteControl may race with concurrent writes from the send goroutine.
		// Recover from any panic rather than crashing the shutdown path.
		func(c *ws.ConnContext) {
			defer func() { _ = recover() }()
			_ = c.Conn.WriteControl(websocket.CloseMessage, closeMsg, deadline)
		}(conn)
	}
}

// CloseTenant closes every desktop connection in one tenant. Reauthentication
// is blocked separately by IdentityService.ensureTenantActive.
func (s *Service) CloseTenant(tenantID string) {
	tenantID = store.NormalizeTenantID(tenantID)
	s.runtime.mu.RLock()
	conns := make([]*ws.ConnContext, 0)
	for _, conn := range s.runtime.desktopsByMachine {
		if conn != nil && conn.Conn != nil && store.NormalizeTenantID(conn.TenantID) == tenantID {
			conns = append(conns, conn)
		}
	}
	s.runtime.mu.RUnlock()
	for _, conn := range conns {
		_ = conn.Conn.Close()
	}
}

// CloseUser closes every desktop connection owned by one user.
func (s *Service) CloseUser(tenantID, userID string) {
	tenantID = store.NormalizeTenantID(tenantID)
	userID = strings.TrimSpace(userID)
	s.runtime.mu.RLock()
	conns := make([]*ws.ConnContext, 0)
	for _, conn := range s.runtime.desktopsByMachine {
		if conn != nil && conn.Conn != nil && store.NormalizeTenantID(conn.TenantID) == tenantID && conn.UserID == userID {
			conns = append(conns, conn)
		}
	}
	s.runtime.mu.RUnlock()
	for _, conn := range conns {
		_ = conn.Conn.Close()
	}
}

// FindOnlineMachineByName returns the machine ID of an online device belonging
// to the given user whose Name matches (case-insensitive). Returns ("", false)
// if no match is found.
func (s *Service) FindOnlineMachineByName(userID, name string) (machineID string, found bool) {
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()
	// First pass: match Alias (priority).
	for mid, conn := range s.runtime.desktopsByMachine {
		if conn == nil || conn.Conn == nil || conn.UserID != userID {
			continue
		}
		if meta, ok := s.runtime.metadataByMachine[mid]; ok {
			if meta.Alias != "" && strings.EqualFold(meta.Alias, name) {
				return mid, true
			}
		}
	}
	// Second pass: match Name (fallback).
	for mid, conn := range s.runtime.desktopsByMachine {
		if conn == nil || conn.Conn == nil || conn.UserID != userID {
			continue
		}
		if meta, ok := s.runtime.metadataByMachine[mid]; ok {
			if strings.EqualFold(meta.Name, name) {
				return mid, true
			}
		}
	}
	return "", false
}

func (s *Service) ListOnlineMachines() []MachineRuntimeInfo {
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()

	log.Printf("[device] ListOnlineMachines: desktopsByMachine has %d entries", len(s.runtime.desktopsByMachine))
	out := make([]MachineRuntimeInfo, 0, len(s.runtime.desktopsByMachine))
	for machineID, conn := range s.runtime.desktopsByMachine {
		info := MachineRuntimeInfo{
			MachineID: machineID,
			Online:    true,
		}
		if meta, ok := s.runtime.metadataByMachine[machineID]; ok {
			info.Name = meta.Name
			info.Alias = meta.Alias
			info.Platform = meta.Platform
			info.Hostname = meta.Hostname
			info.Arch = meta.Arch
			info.AppVersion = meta.AppVersion
			info.HeartbeatIntervalSec = meta.HeartbeatIntervalSec
			info.ActiveSessions = meta.ActiveSessions
			info.LLMConfigured = meta.LLMConfigured
			info.LastSeenAt = meta.LastSeenAt
			info.Status = meta.Status
			if meta.AdaptivePrompt != nil {
				snap := *meta.AdaptivePrompt
				info.AdaptivePrompt = &snap
			}
			if meta.CostOps != nil {
				snap := *meta.CostOps
				info.CostOps = &snap
			}
			if info.TenantID == "" {
				info.TenantID = meta.TenantID
			}
		}
		if conn != nil {
			info.TenantID = conn.TenantID
			info.UserID = conn.UserID
			info.Role = conn.Role
		}
		out = append(out, info)
	}
	return out
}

func (s *Service) ListOnlineMachineIDs() []string {
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()

	ids := make([]string, 0, len(s.runtime.desktopsByMachine))
	for machineID, conn := range s.runtime.desktopsByMachine {
		if conn == nil || conn.Conn == nil {
			continue
		}
		ids = append(ids, machineID)
	}
	return ids
}

func (s *Service) ExportMachinesByUser(ctx context.Context, userID string) ([]*store.Machine, error) {
	if s == nil || s.repo == nil || strings.TrimSpace(userID) == "" {
		return nil, nil
	}
	return s.repo.ListByUserID(ctx, strings.TrimSpace(userID))
}

func (s *Service) ImportMachines(ctx context.Context, userID string, machines []*store.Machine) error {
	if s == nil || s.repo == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	for _, machine := range machines {
		if machine == nil || strings.TrimSpace(machine.ID) == "" {
			continue
		}
		copy := *machine
		copy.UserID = strings.TrimSpace(userID)
		existing, err := s.repo.GetByID(ctx, machine.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			if strings.TrimSpace(existing.UserID) == strings.TrimSpace(userID) {
				continue
			}
			copy.ID = fmt.Sprintf("%s_mig_%d", strings.TrimSpace(machine.ID), time.Now().UnixNano())
		}
		if strings.TrimSpace(copy.TenantID) == "" {
			copy.TenantID = store.DefaultTenantID
		}
		copy.Status = "offline"
		if copy.CreatedAt.IsZero() {
			copy.CreatedAt = time.Now()
		}
		copy.UpdatedAt = time.Now()
		if err := s.repo.Create(ctx, &copy); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) ListMachines(ctx context.Context, userID string) ([]MachineRuntimeInfo, error) {
	if s.repo == nil {
		return s.ListOnlineMachines(), nil
	}

	items, err := s.repo.ListByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}

	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()

	out := make([]MachineRuntimeInfo, 0, len(items)+len(s.runtime.desktopsByMachine))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		out = append(out, s.mergeMachineInfo(item))
		seen[item.ID] = struct{}{}
	}
	for machineID, conn := range s.runtime.desktopsByMachine {
		if _, ok := seen[machineID]; ok || conn == nil || conn.UserID != userID {
			continue
		}
		out = append(out, s.runtimeOnlyMachineInfo(machineID, conn))
	}
	return out, nil
}

func (s *Service) ListAllMachines(ctx context.Context) ([]MachineRuntimeInfo, error) {
	if s.repo == nil {
		return s.ListOnlineMachines(), nil
	}

	items, err := s.repo.ListAll(ctx)
	if err != nil {
		return nil, err
	}

	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()

	out := make([]MachineRuntimeInfo, 0, len(items)+len(s.runtime.desktopsByMachine))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		out = append(out, s.mergeMachineInfo(item))
		seen[item.ID] = struct{}{}
	}
	for machineID, conn := range s.runtime.desktopsByMachine {
		if _, ok := seen[machineID]; ok || conn == nil {
			continue
		}
		out = append(out, s.runtimeOnlyMachineInfo(machineID, conn))
	}
	return out, nil
}

func (s *Service) ListMachinesByTenant(ctx context.Context, tenantID string) ([]MachineRuntimeInfo, error) {
	if s.repo == nil {
		s.runtime.mu.RLock()
		defer s.runtime.mu.RUnlock()
		out := make([]MachineRuntimeInfo, 0, len(s.runtime.desktopsByMachine))
		for machineID, conn := range s.runtime.desktopsByMachine {
			if conn == nil || strings.TrimSpace(conn.TenantID) != tenantID {
				continue
			}
			out = append(out, s.runtimeOnlyMachineInfo(machineID, conn))
		}
		return out, nil
	}
	items, err := s.repo.ListByTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()
	out := make([]MachineRuntimeInfo, 0, len(items))
	for _, item := range items {
		out = append(out, s.mergeMachineInfo(item))
	}
	for machineID, conn := range s.runtime.desktopsByMachine {
		if conn == nil || strings.TrimSpace(conn.TenantID) != tenantID {
			continue
		}
		if _, exists := findMachineInfo(out, machineID); exists {
			continue
		}
		out = append(out, s.runtimeOnlyMachineInfo(machineID, conn))
	}
	return out, nil
}

func (s *Service) GetMachineOwner(ctx context.Context, machineID string) (string, string, error) {
	if s == nil || strings.TrimSpace(machineID) == "" {
		return "", "", nil
	}
	s.runtime.mu.RLock()
	conn := s.runtime.desktopsByMachine[machineID]
	if conn != nil {
		tenantID, userID := conn.TenantID, conn.UserID
		s.runtime.mu.RUnlock()
		return store.NormalizeTenantID(tenantID), userID, nil
	}
	s.runtime.mu.RUnlock()
	if s.repo == nil {
		return "", "", nil
	}
	machine, err := s.repo.GetByID(ctx, machineID)
	if err != nil || machine == nil {
		return "", "", err
	}
	return store.NormalizeTenantID(machine.TenantID), machine.UserID, nil
}
func (s *Service) GetMachineInfo(ctx context.Context, machineID string) (*MachineRuntimeInfo, error) {
	machineID = strings.TrimSpace(machineID)
	if machineID == "" {
		return nil, nil
	}
	if s.repo == nil {
		s.runtime.mu.RLock()
		defer s.runtime.mu.RUnlock()
		if conn := s.runtime.desktopsByMachine[machineID]; conn != nil {
			info := s.runtimeOnlyMachineInfo(machineID, conn)
			return &info, nil
		}
		return nil, nil
	}
	item, err := s.repo.GetByID(ctx, machineID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		s.runtime.mu.RLock()
		defer s.runtime.mu.RUnlock()
		if conn := s.runtime.desktopsByMachine[machineID]; conn != nil {
			info := s.runtimeOnlyMachineInfo(machineID, conn)
			return &info, nil
		}
		return nil, nil
	}
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()
	info := s.mergeMachineInfo(item)
	return &info, nil
}

func (s *Service) mergeMachineInfo(item *store.Machine) MachineRuntimeInfo {
	info := MachineRuntimeInfo{
		MachineID:            item.ID,
		TenantID:             item.TenantID,
		UserID:               item.UserID,
		Name:                 item.Name,
		Alias:                item.Alias,
		Platform:             item.Platform,
		Hostname:             item.Hostname,
		Arch:                 item.Arch,
		AppVersion:           item.AppVersion,
		HeartbeatIntervalSec: item.HeartbeatSec,
		Status:               item.Status,
		LastSeenAt:           item.LastSeenAt,
	}
	if meta, ok := s.runtime.metadataByMachine[item.ID]; ok {
		if info.Name == "" {
			info.Name = meta.Name
		}
		if meta.Alias != "" {
			info.Alias = meta.Alias
		}
		if info.Platform == "" {
			info.Platform = meta.Platform
		}
		if info.Hostname == "" {
			info.Hostname = meta.Hostname
		}
		if info.Arch == "" {
			info.Arch = meta.Arch
		}
		if info.AppVersion == "" {
			info.AppVersion = meta.AppVersion
		}
		if info.HeartbeatIntervalSec == 0 {
			info.HeartbeatIntervalSec = meta.HeartbeatIntervalSec
		}
		info.ActiveSessions = meta.ActiveSessions
		info.LLMConfigured = meta.LLMConfigured
		if meta.AdaptivePrompt != nil {
			snap := *meta.AdaptivePrompt
			info.AdaptivePrompt = &snap
		}
		if meta.CostOps != nil {
			snap := *meta.CostOps
			info.CostOps = &snap
		}
		if meta.LastSeenAt != nil {
			info.LastSeenAt = meta.LastSeenAt
		}
	}
	if conn, ok := s.runtime.desktopsByMachine[item.ID]; ok && conn != nil {
		info.Role = conn.Role
		info.Online = true
		if info.Status == "" || strings.EqualFold(info.Status, "offline") {
			info.Status = "online"
		}
	} else if remoteOnline, remoteLLM := s.remoteOnlineState(item.ID); remoteOnline {
		info.Online = true
		info.LLMConfigured = remoteLLM
		if info.Status == "" || strings.EqualFold(info.Status, "offline") {
			info.Status = "online"
		}
	} else {
		// No active WebSocket connection — machine is offline regardless
		// of what the DB status column says. This corrects "ghost online"
		// entries left behind when UnbindDesktop was not called (e.g.
		// process crash, network interruption without TCP close).
		info.Online = false
		if strings.EqualFold(info.Status, "online") {
			info.Status = "offline"
		}
	}
	return info
}

func findMachineInfo(items []MachineRuntimeInfo, machineID string) (MachineRuntimeInfo, bool) {
	for _, item := range items {
		if item.MachineID == machineID {
			return item, true
		}
	}
	return MachineRuntimeInfo{}, false
}

func (s *Service) runtimeOnlyMachineInfo(machineID string, conn *ws.ConnContext) MachineRuntimeInfo {
	info := MachineRuntimeInfo{
		MachineID: machineID,
		Online:    conn != nil,
		Status:    "online",
	}
	if conn != nil {
		info.TenantID = conn.TenantID
		info.UserID = conn.UserID
		info.Role = conn.Role
	}
	if meta, ok := s.runtime.metadataByMachine[machineID]; ok {
		info.Name = meta.Name
		info.Alias = meta.Alias
		info.Platform = meta.Platform
		info.Hostname = meta.Hostname
		info.Arch = meta.Arch
		info.AppVersion = meta.AppVersion
		info.HeartbeatIntervalSec = meta.HeartbeatIntervalSec
		info.ActiveSessions = meta.ActiveSessions
		info.LLMConfigured = meta.LLMConfigured
		if meta.AdaptivePrompt != nil {
			snap := *meta.AdaptivePrompt
			info.AdaptivePrompt = &snap
		}
		if meta.CostOps != nil {
			snap := *meta.CostOps
			info.CostOps = &snap
		}
		if meta.LastSeenAt != nil {
			info.LastSeenAt = meta.LastSeenAt
		}
		if strings.TrimSpace(meta.Status) != "" {
			info.Status = meta.Status
		}
	}
	if !info.Online && strings.TrimSpace(info.Status) == "" {
		info.Status = "offline"
	}
	return info
}

// SumOnlineAdaptivePrompt aggregates adaptive prompt counters from currently
// online machines (process-level snapshots; no user/session labels in totals).
// tenantID empty = all tenants (global admin); non-empty scopes to that tenant.
func (s *Service) SumOnlineAdaptivePrompt(tenantID string) (total corelib.AdaptivePromptStat, onlineWithStats, onlineTotal int) {
	if s == nil {
		return total, 0, 0
	}
	tenantID = strings.TrimSpace(tenantID)
	machines := s.ListOnlineMachines()
	onlineTotal = len(machines)
	for _, m := range machines {
		if tenantID != "" && store.NormalizeTenantID(m.TenantID) != store.NormalizeTenantID(tenantID) {
			continue
		}
		if m.AdaptivePrompt == nil || m.AdaptivePrompt.Empty() {
			continue
		}
		onlineWithStats++
		total.Add(*m.AdaptivePrompt)
	}
	return total, onlineWithStats, onlineTotal
}

// SumOnlineCostOps aggregates cost-route + daily fleet snapshots from online machines.
func (s *Service) SumOnlineCostOps(tenantID string) (total corelib.CostOpsStat, onlineWithStats, onlineTotal int) {
	if s == nil {
		return total, 0, 0
	}
	tenantID = strings.TrimSpace(tenantID)
	machines := s.ListOnlineMachines()
	onlineTotal = len(machines)
	for _, m := range machines {
		if tenantID != "" && store.NormalizeTenantID(m.TenantID) != store.NormalizeTenantID(tenantID) {
			continue
		}
		if m.CostOps == nil || m.CostOps.Empty() {
			continue
		}
		onlineWithStats++
		total.Add(*m.CostOps)
	}
	return total, onlineWithStats, onlineTotal
}

func (s *Service) DeleteMachine(ctx context.Context, machineID string) error {
	if s.repo == nil {
		return errors.New("no repository configured")
	}
	if s.IsMachineOnline(machineID) {
		return errors.New("cannot delete an online machine")
	}
	return s.repo.Delete(ctx, machineID)
}

func (s *Service) RenameMachine(ctx context.Context, machineID string, alias string) error {
	if s.repo == nil {
		return errors.New("no repository configured")
	}
	if err := s.repo.UpdateAlias(ctx, machineID, alias); err != nil {
		return err
	}
	// Keep runtime in sync so the change is visible immediately.
	s.setRuntimeAlias(machineID, alias)
	return nil
}

// SetAlias updates the machine Alias in both runtime memory and DB (best-effort).
// Unlike RenameMachine (which requires a repo and returns errors), this is
// designed for the WS nickname_update path where we always want the runtime
// update to succeed and treat DB persistence as non-blocking.
func (s *Service) SetAlias(ctx context.Context, machineID string, alias string) {
	s.setRuntimeAlias(machineID, alias)
	log.Printf("[device] SetAlias: machine_id=%s alias=%q", machineID, alias)

	// Best-effort DB persistence 闂?failure is logged but does not block the caller.
	if s.repo != nil {
		if err := s.repo.UpdateAlias(ctx, machineID, alias); err != nil {
			log.Printf("[device] SetAlias WARNING: DB persist failed for machine_id=%s: %v", machineID, err)
		}
	}
}

// setRuntimeAlias is the shared helper that updates the in-memory Alias.
func (s *Service) setRuntimeAlias(machineID string, alias string) {
	s.runtime.mu.Lock()
	info := s.runtime.metadataByMachine[machineID]
	info.Alias = alias
	s.runtime.metadataByMachine[machineID] = info
	s.runtime.mu.Unlock()
}

// CheckAliasConflict returns true if another online machine belonging to the
// same user already uses the given alias (case-insensitive).
func (s *Service) CheckAliasConflict(machineID, userID, alias string) bool {
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()
	for otherID, otherConn := range s.runtime.desktopsByMachine {
		if otherID == machineID || otherConn == nil || otherConn.Conn == nil {
			continue
		}
		if otherConn.UserID != userID {
			continue
		}
		if otherMeta, ok := s.runtime.metadataByMachine[otherID]; ok {
			if strings.EqualFold(otherMeta.Alias, alias) {
				return true
			}
		}
	}
	return false
}

func (s *Service) ClearOfflineMachines(ctx context.Context) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	return s.repo.DeleteOffline(ctx)
}

func (s *Service) ClearOfflineMachinesByTenant(ctx context.Context, tenantID string) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	return s.repo.DeleteOfflineByTenant(ctx, tenantID)
}

func (s *Service) ClearOfflineMachinesByUser(ctx context.Context, userID string) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	return s.repo.DeleteOfflineByUserID(ctx, userID)
}

func (s *Service) DeleteMachinesByUser(ctx context.Context, userID string) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	return s.repo.DeleteByUserID(ctx, userID)
}

func (s *Service) DeleteMachinesByTenantUser(ctx context.Context, tenantID, userID string) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	return s.repo.DeleteByTenantUserID(ctx, tenantID, userID)
}

func (s *Service) ForceDeleteMachinesByUser(ctx context.Context, userID string) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	count, err := s.repo.ForceDeleteByUserID(ctx, userID)
	if err != nil {
		return 0, err
	}
	s.closeRuntimeConnectionsForUser("", userID)
	return count, nil
}

func (s *Service) ForceDeleteMachinesByTenantUser(ctx context.Context, tenantID, userID string) (int64, error) {
	if s.repo == nil {
		return 0, errors.New("no repository configured")
	}
	count, err := s.repo.ForceDeleteByTenantUserID(ctx, tenantID, userID)
	if err != nil {
		return 0, err
	}
	s.closeRuntimeConnectionsForUser(store.NormalizeTenantID(tenantID), userID)
	return count, nil
}

func (s *Service) closeRuntimeConnectionsForUser(tenantID, userID string) {
	var connsToClose []*ws.ConnContext
	s.runtime.mu.Lock()
	for mid, conn := range s.runtime.desktopsByMachine {
		if conn == nil || conn.UserID != userID {
			continue
		}
		if tenantID != "" && store.NormalizeTenantID(conn.TenantID) != tenantID {
			continue
		}
		connsToClose = append(connsToClose, conn)
		delete(s.runtime.desktopsByMachine, mid)
		delete(s.runtime.metadataByMachine, mid)
		delete(s.runtime.lastHeartbeatAt, mid)
	}
	s.runtime.mu.Unlock()
	for _, conn := range connsToClose {
		if conn.Conn != nil {
			_ = conn.Conn.Close()
		}
	}
}

func (s *Service) ListEvents(limit int) []MachineEvent {
	return s.ListEventsByTenant("", limit)
}

func (s *Service) ListEventsByTenant(tenantID string, limit int) []MachineEvent {
	s.runtime.mu.RLock()
	defer s.runtime.mu.RUnlock()
	tenantID = strings.TrimSpace(tenantID)

	if limit <= 0 || limit > len(s.runtime.events) {
		limit = len(s.runtime.events)
	}
	out := make([]MachineEvent, 0, limit)
	for i := len(s.runtime.events) - 1; i >= 0 && len(out) < limit; i-- {
		if tenantID != "" && store.NormalizeTenantID(s.runtime.events[i].TenantID) != store.NormalizeTenantID(tenantID) {
			continue
		}
		out = append(out, s.runtime.events[i])
	}
	return out
}

func (s *Service) recordEvent(event MachineEvent) {
	s.runtime.mu.Lock()
	defer s.runtime.mu.Unlock()
	s.appendEventLocked(event)
}

func (s *Service) appendEventLocked(event MachineEvent) {
	if strings.TrimSpace(event.TenantID) == "" && strings.TrimSpace(event.MachineID) != "" {
		if info, ok := s.runtime.metadataByMachine[event.MachineID]; ok {
			event.TenantID = info.TenantID
		} else if conn, ok := s.runtime.desktopsByMachine[event.MachineID]; ok && conn != nil {
			event.TenantID = conn.TenantID
		}
	}
	if strings.TrimSpace(event.TenantID) != "" {
		event.TenantID = store.NormalizeTenantID(event.TenantID)
	}
	s.runtime.events = append(s.runtime.events, event)
	if len(s.runtime.events) > 200 {
		s.runtime.events = s.runtime.events[len(s.runtime.events)-200:]
	}
}

func safeConnUserID(ctx *ws.ConnContext) string {
	if ctx == nil {
		return ""
	}
	return ctx.UserID
}

func defaultMachineName(v string) string {
	if strings.TrimSpace(v) == "" {
		return "MaClaw Desktop"
	}
	return strings.TrimSpace(v)
}

func defaultMachinePlatform(v string) string {
	if strings.TrimSpace(v) == "" {
		return "unknown"
	}
	return strings.TrimSpace(v)
}

// defaultNicknames is the pool of friendly Chinese nicknames auto-assigned
// to machines that connect without a nickname.
var defaultNicknames = []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo"}

// pickNicknameLocked selects a nickname for the given machine from the pool,
// avoiding names already used by other online machines of the same user.
// Must be called with s.runtime.mu held.
func (s *Service) pickNicknameLocked(machineID string, conn *ws.ConnContext) string {
	if conn == nil {
		return ""
	}
	used := make(map[string]bool)
	for otherID, otherConn := range s.runtime.desktopsByMachine {
		if otherID == machineID || otherConn == nil || otherConn.Conn == nil {
			continue
		}
		if otherConn.UserID != conn.UserID {
			continue
		}
		if otherMeta, ok := s.runtime.metadataByMachine[otherID]; ok {
			if otherMeta.Alias != "" {
				used[otherMeta.Alias] = true
			}
		}
	}
	for _, n := range defaultNicknames {
		if !used[n] {
			return n
		}
	}
	// Fallback: 闂備礁鎲￠弻锟犲疾濠婂嫭娅犳繛?
	for i := len(defaultNicknames) + 1; ; i++ {
		n := fmt.Sprintf("Machine-%d", i)
		if !used[n] {
			return n
		}
	}
}

func normalizeHeartbeatInterval(v int) int {
	if v < 5 {
		return 5
	}
	return v
}

func heartbeatEventType(accepted bool) string {
	if accepted {
		return "heartbeat"
	}
	return "heartbeat.ignored"
}

func heartbeatEventMessage(accepted bool) string {
	if accepted {
		return "machine heartbeat received"
	}
	return "machine heartbeat ignored because it arrived too quickly"
}
