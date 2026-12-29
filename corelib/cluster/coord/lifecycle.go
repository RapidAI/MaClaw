package coord

import (
	"sync"
)

// NodeState is the explicit 6-state lifecycle of a cluster node.
type NodeState string

const (
	StateBootstrapping NodeState = "bootstrapping"
	StateJoining       NodeState = "joining"
	StateActive        NodeState = "active"
	StateDegraded      NodeState = "degraded"
	StateIsolated      NodeState = "isolated"
	StateDraining      NodeState = "draining"
)

// NodeRole defines a node's functional role in the Horizontal x Vertical matrix.
type NodeRole string

const (
	RoleActive      NodeRole = "active"       // data replica + voter + traffic
	RoleStandby     NodeRole = "standby"      // data replica + voter (lower traffic priority)
	RoleGatewayEdge NodeRole = "gateway_edge" // stateless WS/API/LLM edge scaler (non-voter)
	RoleWorker      NodeRole = "worker"       // compute/media/audit scaler (non-voter)
	RoleWitness     NodeRole = "witness"      // lightweight tie-breaker voter (no business traffic)
)

// IsVoter reports whether this role participates in Quorum Lease majority counts.
func (r NodeRole) IsVoter() bool {
	return r == RoleActive || r == RoleStandby || r == RoleWitness
}

// LifecycleController manages the node's 6-state machine, Isolated Safe-Mode
// detection, and explicit disaster single-survivor override.
type LifecycleController struct {
	mu                     sync.RWMutex
	state                  NodeState
	singleSurvivorOverride bool
	onIsolated             []func()
	onStateChange          []func(prev, next NodeState)
}

// NewLifecycleController initializes a node in StateBootstrapping.
func NewLifecycleController() *LifecycleController {
	return &LifecycleController{state: StateBootstrapping}
}

// State returns the current lifecycle state.
func (lc *LifecycleController) State() NodeState {
	lc.mu.RLock()
	s := lc.state
	lc.mu.RUnlock()
	return s
}

// OnIsolated registers a callback invoked immediately when the node loses quorum
// (used to drop all active Leases and stop IM bots / L3 writes immediately).
func (lc *LifecycleController) OnIsolated(fn func()) {
	if fn == nil {
		return
	}
	lc.mu.Lock()
	lc.onIsolated = append(lc.onIsolated, fn)
	lc.mu.Unlock()
}

// OnStateChange registers a state transition observer.
func (lc *LifecycleController) OnStateChange(fn func(prev, next NodeState)) {
	if fn == nil {
		return
	}
	lc.mu.Lock()
	lc.onStateChange = append(lc.onStateChange, fn)
	lc.mu.Unlock()
}

// SetState transitions to next and notifies observers.
func (lc *LifecycleController) SetState(next NodeState) {
	lc.mu.Lock()
	prev := lc.state
	if prev == next {
		lc.mu.Unlock()
		return
	}
	lc.state = next
	isoCallbacks := append([]func(){}, lc.onIsolated...)
	chgCallbacks := append([]func(NodeState, NodeState){}, lc.onStateChange...)
	lc.mu.Unlock()

	if next == StateIsolated || next == StateDraining {
		for _, fn := range isoCallbacks {
			fn()
		}
	}
	for _, fn := range chgCallbacks {
		fn(prev, next)
	}
}

// EvaluateQuorum updates Active / Degraded / Isolated based on reachable voting members
// (including self and optional Witness). Does not override Bootstrapping/Joining/Draining.
func (lc *LifecycleController) EvaluateQuorum(reachableVoters, totalVoters int) NodeState {
	lc.mu.RLock()
	cur := lc.state
	override := lc.singleSurvivorOverride
	lc.mu.RUnlock()

	if cur == StateBootstrapping || cur == StateJoining || cur == StateDraining {
		return cur
	}
	if totalVoters <= 1 || override {
		if totalVoters > 1 && reachableVoters < totalVoters {
			lc.SetState(StateDegraded)
			return StateDegraded
		}
		lc.SetState(StateActive)
		return StateActive
	}

	quorum := totalVoters/2 + 1
	switch {
	case reachableVoters < quorum:
		lc.SetState(StateIsolated)
		return StateIsolated
	case reachableVoters < totalVoters:
		lc.SetState(StateDegraded)
		return StateDegraded
	default:
		lc.SetState(StateActive)
		return StateActive
	}
}

// ForceSingleSurvivor is the explicit operator disaster-recovery escape hatch
// (e.g., 2 of 3 machines physically destroyed) allowing the sole survivor to resume writes.
func (lc *LifecycleController) ForceSingleSurvivor(enabled bool) {
	lc.mu.Lock()
	lc.singleSurvivorOverride = enabled
	cur := lc.state
	lc.mu.Unlock()
	if enabled && cur == StateIsolated {
		lc.SetState(StateDegraded)
	}
}

// CanAcceptSensitiveWrite reports whether the node is healthy enough for QuorumSync / L3 writes.
func (lc *LifecycleController) CanAcceptSensitiveWrite() bool {
	s := lc.State()
	return s == StateActive || s == StateDegraded
}

// IsRoutable reports whether clients should be routed to this node.
func (lc *LifecycleController) IsRoutable() bool {
	s := lc.State()
	return s == StateActive || s == StateDegraded
}
