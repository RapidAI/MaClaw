package rdpd

import (
	"errors"
	"fmt"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/darui3018823/opus"
)

// MRDP3OpusEncoder encodes 20ms PCM16 frames into Opus packets using pure-Go
// github.com/darui3018823/opus (zero CGO) and wraps them in MRDP/3 binary frames.
type MRDP3OpusEncoder struct {
	mu         sync.Mutex
	enc        *opus.Encoder
	sampleRate int
	channels   int
	frameSize  int
}

// NewMRDP3OpusEncoder initializes a low-delay Opus encoder (48kHz/2ch default,
// 64kbps target bitrate, 20ms frame duration).
func NewMRDP3OpusEncoder(sampleRate, channels, bitrateBPS int) (*MRDP3OpusEncoder, error) {
	if sampleRate <= 0 {
		sampleRate = mrdp.OpusSampleRateHz
	}
	if channels != 1 && channels != 2 {
		channels = 2
	}
	if bitrateBPS <= 0 {
		bitrateBPS = 64_000
	}
	enc, err := opus.NewEncoder(sampleRate, channels, opus.ApplicationRestrictedLowDelay)
	if err != nil {
		return nil, fmt.Errorf("rdpd-opus: NewEncoder: %w", err)
	}
	_ = enc.SetBitrate(bitrateBPS)
	_ = enc.SetComplexity(5)
	enc.SetDTX(true)
	return &MRDP3OpusEncoder{
		enc:        enc,
		sampleRate: sampleRate,
		channels:   channels,
		frameSize:  (sampleRate * mrdp.OpusFrameDurationMS) / 1000,
	}, nil
}

// FrameSamples returns the number of samples per channel expected per 20ms frame.
func (e *MRDP3OpusEncoder) FrameSamples() int {
	if e == nil {
		return mrdp.OpusFrameSamples20ms
	}
	return e.frameSize
}

// SampleRate returns the encoder sample rate in Hz.
func (e *MRDP3OpusEncoder) SampleRate() int {
	if e == nil {
		return mrdp.OpusSampleRateHz
	}
	return e.sampleRate
}

// Channels returns the encoder channel count (1 or 2).
func (e *MRDP3OpusEncoder) Channels() int {
	if e == nil {
		return 2
	}
	return e.channels
}

// SetBitrate updates the Opus target bitrate online for adaptive congestion control.
func (e *MRDP3OpusEncoder) SetBitrate(bitrateBPS int) error {
	if e == nil || e.enc == nil {
		return errors.New("rdpd-opus: encoder not initialized")
	}
	if bitrateBPS < 16_000 {
		bitrateBPS = 16_000
	}
	if bitrateBPS > 256_000 {
		bitrateBPS = 256_000
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.enc.SetBitrate(bitrateBPS)
}

// Reset clears internal Opus encoder state after audio discontinuity or device switch.
func (e *MRDP3OpusEncoder) Reset() error {
	if e == nil || e.enc == nil {
		return errors.New("rdpd-opus: encoder not initialized")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.enc.Reset()
}

// EncodePCM16Frame encodes one interleaved 20ms PCM16 frame and returns both
// the framed MRDP/3 AudioOpus packet and the raw Opus payload.
func (e *MRDP3OpusEncoder) EncodePCM16Frame(pcm []int16, seq, tsMS uint32) (mrdpFrame, rawOpus []byte, err error) {
	if e == nil || e.enc == nil {
		return nil, nil, errors.New("rdpd-opus: encoder not initialized")
	}
	need := e.frameSize * e.channels
	if len(pcm) < need {
		return nil, nil, fmt.Errorf("rdpd-opus: short pcm frame %d < %d", len(pcm), need)
	}
	e.mu.Lock()
	pkt, err := e.enc.Encode(pcm[:need], e.frameSize)
	e.mu.Unlock()
	if err != nil {
		return nil, nil, fmt.Errorf("rdpd-opus: Encode: %w", err)
	}
	return mrdp.EncodeMRDP3AudioOpus(seq, tsMS, pkt), pkt, nil
}
