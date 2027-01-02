package remotecontrol

import "github.com/RapidAI/CodeClaw/corelib/rdprelay"

// ErrH264RelayBusy is returned when the Hub's bounded H.264 relay capacity is full.
var ErrH264RelayBusy = rdprelay.ErrCapacityFull

// H264RelayLimiter bounds concurrent Hub H.264 relay streams so fallback relays
// cannot exhaust Hub bandwidth or memory.
type H264RelayLimiter = rdprelay.Limiter

// NewH264RelayLimiter creates a limiter allowing up to maxConcurrent relays.
func NewH264RelayLimiter(maxConcurrent int) *H264RelayLimiter {
	return rdprelay.NewLimiter(maxConcurrent)
}

// H264RelayFrame holds a single encoded binary frame for congestion-aware forwarding.
type H264RelayFrame = rdprelay.RelayFrame

// H264RelayQueue is a bounded, low-latency relay queue that drops stale delta
// frames when congested while preserving keyframes so latency never builds up.
type H264RelayQueue = rdprelay.FrameQueue

// NewH264RelayQueue creates a queue with the given slot capacity (default 8).
func NewH264RelayQueue(capacity int) *H264RelayQueue {
	return rdprelay.NewFrameQueue(capacity)
}

// RecommendedH264Bitrate returns the conservative target bitrate for direct or
// Hub-relayed desktop streaming at the requested frame width.
func RecommendedH264Bitrate(width int, relayed bool) string {
	return rdprelay.RecommendedBitrate(width, relayed)
}
