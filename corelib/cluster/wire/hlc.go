package wire

import (
	"errors"
	"fmt"
	"math"
	"sync"
)

// ErrClockDriftExceeded is returned when a remote HLC wall timestamp is too far
// ahead of the local physical clock, protecting against a runaway remote clock.
var ErrClockDriftExceeded = errors.New("remote HLC wall clock exceeds max allowed drift")

// DefaultMaxHLCDriftMs bounds how far ahead a remote HLC can drag the local HLC.
const DefaultMaxHLCDriftMs int64 = 60_000 // 60 seconds

// HLC is a Hybrid Logical Clock timestamp with a deterministic total order:
// (WallMs, Logical, NodeID).
type HLC struct {
	WallMs  int64
	Logical int32
	NodeID  string
}

// IsZero reports whether the HLC is unset.
func (h HLC) IsZero() bool {
	return h.WallMs == 0 && h.Logical == 0 && h.NodeID == ""
}

// Compare defines a strict total order across all cluster nodes.
// Returns -1 if h < other, 0 if equal, +1 if h > other.
func (h HLC) Compare(other HLC) int {
	if h.WallMs < other.WallMs {
		return -1
	}
	if h.WallMs > other.WallMs {
		return 1
	}
	if h.Logical < other.Logical {
		return -1
	}
	if h.Logical > other.Logical {
		return 1
	}
	if h.NodeID < other.NodeID {
		return -1
	}
	if h.NodeID > other.NodeID {
		return 1
	}
	return 0
}

func (h HLC) String() string {
	return fmt.Sprintf("%d.%d@%s", h.WallMs, h.Logical, h.NodeID)
}

// HLCClock generates strictly monotonic Hybrid Logical Clocks for a local node.
type HLCClock struct {
	mu         sync.Mutex
	nodeID     string
	clock      Clock
	maxDriftMs int64
	lastWallMs int64
	lastLogic  int32
}

// NewHLCClock constructs an HLCClock seeded optionally from persisted state.
func NewHLCClock(nodeID string, clk Clock, initialWallMs int64, initialLogical int32) *HLCClock {
	if clk == nil {
		clk = NewRealClock()
	}
	if initialWallMs < 0 {
		initialWallMs = 0
	}
	if initialLogical < 0 {
		initialLogical = 0
	}
	return &HLCClock{
		nodeID:     nodeID,
		clock:      clk,
		maxDriftMs: DefaultMaxHLCDriftMs,
		lastWallMs: initialWallMs,
		lastLogic:  initialLogical,
	}
}

// SetMaxDriftMs overrides the max allowed forward drift from remote peers.
func (c *HLCClock) SetMaxDriftMs(ms int64) {
	c.mu.Lock()
	c.maxDriftMs = ms
	c.mu.Unlock()
}

// Next allocates a fresh strictly-greater HLC timestamp for a local event.
func (c *HLCClock) Next() HLC {
	c.mu.Lock()
	defer c.mu.Unlock()

	pt := c.clock.NowMilli()
	if pt > c.lastWallMs {
		c.lastWallMs = pt
		c.lastLogic = 0
	} else if c.lastLogic == math.MaxInt32 {
		c.lastWallMs++
		c.lastLogic = 0
	} else {
		c.lastLogic++
	}
	return HLC{
		WallMs:  c.lastWallMs,
		Logical: c.lastLogic,
		NodeID:  c.nodeID,
	}
}

// Observe advances the local HLC upon receiving a remote timestamp so future
// local events are causally ordered after remote.
func (c *HLCClock) Observe(remote HLC) (HLC, error) {
	if remote.WallMs < 0 || remote.Logical < 0 {
		return HLC{}, fmt.Errorf("invalid negative remote HLC: %s", remote.String())
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	pt := c.clock.NowMilli()
	if c.maxDriftMs > 0 && remote.WallMs > pt+c.maxDriftMs {
		return HLC{}, fmt.Errorf("%w: remote=%d local=%d max_drift=%dms",
			ErrClockDriftExceeded, remote.WallMs, pt, c.maxDriftMs)
	}

	prevWall := c.lastWallMs
	prevLogic := c.lastLogic

	maxWall := pt
	if prevWall > maxWall {
		maxWall = prevWall
	}
	if remote.WallMs > maxWall {
		maxWall = remote.WallMs
	}

	var nextLogic int32
	switch {
	case maxWall == prevWall && maxWall == remote.WallMs:
		base := prevLogic
		if remote.Logical > base {
			base = remote.Logical
		}
		if base == math.MaxInt32 {
			maxWall++
			nextLogic = 0
		} else {
			nextLogic = base + 1
		}
	case maxWall == prevWall:
		if prevLogic == math.MaxInt32 {
			maxWall++
			nextLogic = 0
		} else {
			nextLogic = prevLogic + 1
		}
	case maxWall == remote.WallMs:
		if remote.Logical == math.MaxInt32 {
			maxWall++
			nextLogic = 0
		} else {
			nextLogic = remote.Logical + 1
		}
	default:
		nextLogic = 0
	}

	if c.maxDriftMs > 0 && maxWall > pt+c.maxDriftMs {
		return HLC{}, fmt.Errorf("%w: computed=%d local=%d max_drift=%dms",
			ErrClockDriftExceeded, maxWall, pt, c.maxDriftMs)
	}

	c.lastWallMs = maxWall
	c.lastLogic = nextLogic
	return HLC{
		WallMs:  c.lastWallMs,
		Logical: c.lastLogic,
		NodeID:  c.nodeID,
	}, nil
}

// Current returns the last observed HLC without advancing it.
func (c *HLCClock) Current() HLC {
	c.mu.Lock()
	defer c.mu.Unlock()
	return HLC{
		WallMs:  c.lastWallMs,
		Logical: c.lastLogic,
		NodeID:  c.nodeID,
	}
}
