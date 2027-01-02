package rdprelay

import (
	"errors"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

const (
	// DefaultControlQueueCap bounds queued high-priority control/input/audio messages.
	DefaultControlQueueCap = 64
	// DefaultVideoMaxBytes bounds buffered VideoChunk bytes per room (2 MiB fits a full 4K keyframe).
	DefaultVideoMaxBytes = 2 << 20
	// DefaultVideoMaxChunks bounds buffered VideoChunk messages per room.
	DefaultVideoMaxChunks = 64
	// MaxWSReadBytes caps a single WebSocket binary frame (1 MiB > 600 KiB PolishRect).
	MaxWSReadBytes = 1 << 20
)

// ErrUnsupportedProtocol is returned when a non-MRDP/3 frame is received.
var ErrUnsupportedProtocol = errors.New(ErrCodeUnsupportedProto)

// InspectResult summarizes a parsed MRDP/3 frame for forwarding decisions.
type InspectResult struct {
	Version byte
	MsgType byte
	Flags   byte
	Seq     uint32
	IsVideo bool
	IsKey   bool
	IsInput bool
}

// InspectMRDP3 validates the fixed 16-byte big-endian MRDP/3 header.
// Any frame whose version byte is not 0x03 is rejected outright.
func InspectMRDP3(raw []byte) (InspectResult, error) {
	if len(raw) < mrdp.MRDP3HeaderSize {
		return InspectResult{}, ErrUnsupportedProtocol
	}
	if raw[0] != mrdp.MRDP3Version {
		return InspectResult{}, ErrUnsupportedProtocol
	}
	h, _, err := mrdp.DecodeMRDP3Frame(raw)
	if err != nil {
		return InspectResult{}, err
	}
	return InspectResult{
		Version: h.Version,
		MsgType: h.MsgType,
		Flags:   h.Flags,
		Seq:     h.Seq,
		IsVideo: h.MsgType == mrdp.MRDP3MsgVideoChunk,
		IsKey:   (h.Flags & mrdp.MRDP3FlagKeyframe) != 0,
		IsInput: h.MsgType == mrdp.MRDP3MsgInputBatch || h.MsgType == mrdp.MRDP3MsgTextCommit,
	}, nil
}

// ShouldDropForObserver reports whether a frame sent by a view-only observer
// must be dropped at the relay layer.
func ShouldDropForObserver(info InspectResult, role string) bool {
	return role == RoleObserver && info.IsInput
}

type queuedVideoChunk struct {
	seq   uint32
	isKey bool
	data  []byte
}

// MRDP3LaneQueue is a frame-unit, congestion-aware outbound queue for one peer.
// Control/input/cursor/polish/audio frames go through a reliable high-priority
// lane. VideoChunk frames are scheduled atomically by frame Seq so a partial
// delta or keyframe never reaches the decoder.
type MRDP3LaneQueue struct {
	ctrlCh    chan []byte
	notifyCh  chan struct{}
	closeOnce sync.Once
	closed    bool

	mu              sync.Mutex
	videoQueue      []queuedVideoChunk
	videoBytes      int
	maxVideoBytes   int
	maxVideoChunks  int
	droppedVideoSeq map[uint32]struct{}
	droppedChunks   uint64
	droppedFrames   uint64
	lastDroppedSeq  uint32
	hasDroppedSeq   bool
}

// NewMRDP3LaneQueue constructs a bounded MRDP/3 forwarding queue.
func NewMRDP3LaneQueue(ctrlCap, maxVideoBytes, maxVideoChunks int) *MRDP3LaneQueue {
	if ctrlCap <= 0 {
		ctrlCap = DefaultControlQueueCap
	}
	if maxVideoBytes <= 0 {
		maxVideoBytes = DefaultVideoMaxBytes
	}
	if maxVideoChunks <= 0 {
		maxVideoChunks = DefaultVideoMaxChunks
	}
	return &MRDP3LaneQueue{
		ctrlCh:          make(chan []byte, ctrlCap),
		notifyCh:        make(chan struct{}, 1),
		maxVideoBytes:   maxVideoBytes,
		maxVideoChunks:  maxVideoChunks,
		droppedVideoSeq: make(map[uint32]struct{}),
	}
}

func (q *MRDP3LaneQueue) signal() {
	select {
	case q.notifyCh <- struct{}{}:
	default:
	}
}

// Push enqueues a raw MRDP/3 frame into either the control lane or the
// frame-unit video lane. Returns false if dropped.
func (q *MRDP3LaneQueue) Push(info InspectResult, raw []byte) bool {
	if !info.IsVideo {
		select {
		case q.ctrlCh <- raw:
			q.signal()
			return true
		default:
			return false
		}
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	// If this Seq was already marked dropped, drop all remaining chunks of that frame.
	if _, dead := q.droppedVideoSeq[info.Seq]; dead {
		q.droppedChunks++
		return false
	}

	needBytes := len(raw)
	fits := func() bool {
		return q.videoBytes+needBytes <= q.maxVideoBytes && len(q.videoQueue)+1 <= q.maxVideoChunks
	}

	if !fits() {
		if !info.IsKey {
			// Drop entire delta frame atomically.
			q.markDroppedSeqLocked(info.Seq)
			q.droppedChunks++
			q.droppedFrames++
			return false
		}
		// Keyframe arriving under pressure: evict older non-key frames by whole Seq.
		q.evictNonKeyFramesLocked(info.Seq)
		if !fits() {
			// Still full (e.g., older keyframe still queued): evict oldest whole Seq.
			q.evictOldestSeqLocked(info.Seq)
		}
		if !fits() {
			q.markDroppedSeqLocked(info.Seq)
			q.droppedChunks++
			q.droppedFrames++
			return false
		}
	}

	q.videoQueue = append(q.videoQueue, queuedVideoChunk{
		seq:   info.Seq,
		isKey: info.IsKey,
		data:  raw,
	})
	q.videoBytes += needBytes
	q.signal()
	return true
}

func (q *MRDP3LaneQueue) markDroppedSeqLocked(seq uint32) {
	if len(q.droppedVideoSeq) > 64 {
		q.droppedVideoSeq = make(map[uint32]struct{})
	}
	q.droppedVideoSeq[seq] = struct{}{}
	q.lastDroppedSeq = seq
	q.hasDroppedSeq = true
}

func (q *MRDP3LaneQueue) evictNonKeyFramesLocked(keepSeq uint32) {
	dst := q.videoQueue[:0]
	var evictedSeqs map[uint32]struct{}
	bytes := 0
	for _, c := range q.videoQueue {
		if !c.isKey && c.seq != keepSeq {
			if evictedSeqs == nil {
				evictedSeqs = make(map[uint32]struct{})
			}
			if _, seen := evictedSeqs[c.seq]; !seen {
				evictedSeqs[c.seq] = struct{}{}
				q.markDroppedSeqLocked(c.seq)
				q.droppedFrames++
			}
			q.droppedChunks++
			continue
		}
		dst = append(dst, c)
		bytes += len(c.data)
	}
	q.videoQueue = dst
	q.videoBytes = bytes
}

func (q *MRDP3LaneQueue) evictOldestSeqLocked(keepSeq uint32) {
	if len(q.videoQueue) == 0 {
		return
	}
	targetSeq := q.videoQueue[0].seq
	if targetSeq == keepSeq {
		return
	}
	dst := q.videoQueue[:0]
	bytes := 0
	removed := false
	for _, c := range q.videoQueue {
		if c.seq == targetSeq {
			q.droppedChunks++
			removed = true
			continue
		}
		dst = append(dst, c)
		bytes += len(c.data)
	}
	if removed {
		q.markDroppedSeqLocked(targetSeq)
		q.droppedFrames++
	}
	q.videoQueue = dst
	q.videoBytes = bytes
}

// Pop returns the next outbound frame, always preferring the control lane.
func (q *MRDP3LaneQueue) Pop() ([]byte, bool) {
	select {
	case msg := <-q.ctrlCh:
		return msg, true
	default:
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.videoQueue) == 0 {
		return nil, false
	}
	c := q.videoQueue[0]
	copy(q.videoQueue, q.videoQueue[1:])
	q.videoQueue = q.videoQueue[:len(q.videoQueue)-1]
	q.videoBytes -= len(c.data)
	return c.data, true
}

// Notify returns a channel signaled whenever a frame is enqueued.
func (q *MRDP3LaneQueue) Notify() <-chan struct{} { return q.notifyCh }

// Stats returns (droppedFrames, droppedChunks).
func (q *MRDP3LaneQueue) Stats() (uint64, uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.droppedFrames, q.droppedChunks
}

// Close closes the queue cleanly.
func (q *MRDP3LaneQueue) Close() {
	q.closeOnce.Do(func() {
		q.mu.Lock()
		q.closed = true
		q.videoQueue = nil
		q.videoBytes = 0
		q.mu.Unlock()
		close(q.notifyCh)
	})
}
