package guiapp

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

// skydivePartialReqSeq remembers the newest partial transcription request id.
// A slower, older request must never overwrite the newer transcript.
var skydivePartialReqSeq atomic.Int64

// skydiveTranscribeWAVFn is the ASR seam behind SkydiveTranscribePCM. Tests
// replace it to observe the PCM->WAV conversion without loading a model.
var skydiveTranscribeWAVFn = func(a *App, wav []byte) (string, error) {
	return a.TranscribeWAVBytes(wav)
}

// skydivePrewarmASR is called after a successful arm so the first partial
// does not pay the SenseVoice load cost. Tests replace it with a no-op.
var skydivePrewarmASR = func(a *App) {
	if a == nil {
		return
	}
	go func() {
		if a == nil || !a.IsASRReady() {
			return
		}
		if _, done, err := a.acquireASRModel(); err == nil && done != nil {
			done()
		}
	}()
}

// skydivePCM16ToFloat decodes mono signed 16-bit little-endian PCM.
func skydivePCM16ToFloat(raw []byte) []float32 {
	n := len(raw) / 2
	if n <= 0 {
		return nil
	}
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(raw[i*2 : i*2+2]))
		out[i] = float32(s) / 32768.0
	}
	return out
}

// skydivePCM16ToWAV wraps raw mono PCM16LE bytes in a minimal RIFF/WAVE
// header. The Go ASR pipeline already parses and resamples WAV, so wrapping
// here keeps the PCM binding on the exact same path as the legacy WAV call
// while the frontend skips base64 WAV assembly and Float32 conversion.
func skydivePCM16ToWAV(pcm []byte, sampleRate int) ([]byte, error) {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if len(pcm) == 0 || len(pcm)%2 != 0 {
		return nil, fmt.Errorf("pcm must be non-empty 16-bit samples")
	}
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+len(pcm)))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(wav[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
	copy(wav[44:], pcm)
	return wav, nil
}

// SkydiveTranscribePCM transcribes mono 16-bit little-endian PCM without the
// frontend having to assemble a WAV header. reqId is the frontend's monotonic
// partial request id: an older request returns "" when a newer one superseded
// it before or during inference.
func (a *App) SkydiveTranscribePCM(pcmBase64 string, sampleRate int, reqId int64) (string, error) {
	if strings.TrimSpace(pcmBase64) == "" {
		return "", fmt.Errorf("empty audio data")
	}
	raw, err := base64.StdEncoding.DecodeString(pcmBase64)
	if err != nil {
		return "", fmt.Errorf("decode base64: %w", err)
	}
	if len(raw) < 2 {
		return "", fmt.Errorf("audio data too short")
	}
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	if reqId > 0 {
		for {
			cur := skydivePartialReqSeq.Load()
			if reqId <= cur {
				return "", nil
			}
			if skydivePartialReqSeq.CompareAndSwap(cur, reqId) {
				break
			}
		}
	}
	wav, err := skydivePCM16ToWAV(raw, sampleRate)
	if err != nil {
		return "", err
	}
	text, err := skydiveTranscribeWAVFn(a, wav)
	if err != nil {
		return "", err
	}
	if reqId > 0 && skydivePartialReqSeq.Load() > reqId {
		return "", nil
	}
	return text, nil
}

// SkydivePartialConfig tells the partial capture whether to use the windowed
// PCM path and how many seconds of audio a partial request carries.
// MACLAW_SKYDIVE_PARTIAL_FULL=1 rolls back to the legacy whole-buffer WAV path.
func (a *App) SkydivePartialConfig() map[string]any {
	full := strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_PARTIAL_FULL")), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_PARTIAL_FULL")), "true")
	if full {
		return map[string]any{"window_seconds": 0, "use_pcm": false, "partial_min_ms": 300}
	}
	return map[string]any{"window_seconds": 6, "use_pcm": true, "partial_min_ms": 300}
}
