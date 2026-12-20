package guiapp

import (
	"os"
	"strings"
)

// SkydiveReportVoiceMetric receives ONE aggregated voice metric entry per
// finalized sentence from the partial clock (A7/A3): decode counts, decode
// wall-clock, decoded audio seconds, endpoint source and caption latency.
// One sentence must produce at most one entry, or a long utterance would
// flush the 64-entry diagnostic ring. Only counters, durations and closed
// vocabularies cross the process boundary: no transcript, no audio, no
// screen text. MACLAW_SKYDIVE_METRICS=off drops every report.
func (a *App) SkydiveReportVoiceMetric(endpointSource string, decodeCount int, decodeMs int64, decodeAudioSec float64, onsetAt int64, firstCaptionMs int64) {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_METRICS")), "off") {
		return
	}
	if decodeCount <= 0 && onsetAt <= 0 {
		return
	}
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:          "metric",
		Source:         "frontend",
		Reason:         "voice_metric",
		EndpointSource: strings.TrimSpace(endpointSource),
		DecodeCount:    decodeCount,
		DecodeMs:       decodeMs,
		DecodeAudioSec: decodeAudioSec,
		OnsetAt:        onsetAt,
		FirstCaptionMs: firstCaptionMs,
	})
}
