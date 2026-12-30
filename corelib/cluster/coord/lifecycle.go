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
	prev, isoCallbacks, chgCallbacks, changed := lc.transitionLocked(next)
	lc.mu.Unlock()
	if changed {
		fireStateCallbacks(prev, next, isoCallbacks, chgCallbacks)
	}
}

func (lc *LifecycleController) transitionLocked(next NodeState) (prev NodeState, iso []func(), chg []func(NodeState, NodeState), changed bool) {
	prev = lc.state
	if prev == next {
		return prev, nil, nil, false
	}
	lc.state = next
	if next == StateIsolated || next == StateDraining {
		iso = append([]func(){}, lc.onIsolated...)
	}
	chg = append([]func(NodeState, NodeState){}, lc.onStateChange...)
	return prev, iso, chg, true
}

func fireStateCallbacks(prev, next NodeState, iso []func(), chg []func(NodeState, NodeState)) {
	for _, fn := range iso {
		fn()
	}
	for _, fn := range chg {
		fn(prev, next)
	}
}

// EvaluateQuorum atomically updates Active / Degraded / Isolated based on reachable
// voting members (including self and optional Witness). Does not override
// Bootstrapping/Joining/Draining even under concurrent SetState(StateDraining).
func (lc *LifecycleController) EvaluateQuorum(reachableVoters, totalVoters int) NodeState {
	lc.mu.Lock()
	cur := lc.state
	if cur == StateBootstrapping || cur == StateJoining || cur == StateDraining {
		lc.mu.Unlock()
		return cur
	}
	var next NodeState
	if totalVoters <= 1 || lc.singleSurvivorOverride {
		if totalVoters > 1 && reachableVoters < totalVoters {
			next = StateDegraded
		} else {
			next = StateActive
		}
	} else {
		quorum := totalVoters/2 + 1
		switch {
		case reachableVoters < quorum:
			next = StateIsolated
		case reachableVoters < totalVoters:
			next = StateDegraded
		default:
			next = StateActive
		}
	}
	prev, isoCallbacks, chgCallbacks, changed := lc.transitionLocked(next)
	lc.mu.Unlock()
	if changed {
		fireStateCallbacks(prev, next, isoCallbacks, chgCallbacks)
	}
	return next
}

// ForceSingleSurvivor is the explicit operator disaster-recovery escape hatch
// (e.g., 2 of 3 machines physically destroyed) allowing the sole survivor to resume writes.
func (lc *LifecycleController) ForceSingleSurvivor(enabled bool) {
	lc.mu.Lock()
	lc.singleSurvivorOverride = enabled
	var prev NodeState
	var isoCallbacks []func()
	var chgCallbacks []func(NodeState, NodeState)
	var changed bool
	if enabled && lc.state == StateIsolated {
		prev, isoCallbacks, chgCallbacks, changed = lc.transitionLocked(StateDegraded)
	}
	lc.mu.Unlock()
	if changed {
		fireStateCallbacks(prev, StateDegraded, isoCallbacks, chgCallbacks)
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
