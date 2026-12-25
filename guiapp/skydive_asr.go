package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// skydivePartialReqSeq remembers the newest partial transcription request id.
// A slower, older request must never overwrite the newer transcript.
var skydivePartialReqSeq atomic.Int64

// skydiveEarlyReqSeq is the independent sequence for A3 early recognition.
// It must not share skydivePartialReqSeq: an early request superseding a
// periodic partial (or vice versa) would discard the other path's result.
var skydiveEarlyReqSeq atomic.Int64

// skydiveTranscribeWAVFn is the ASR seam behind SkydiveTranscribePCM. Tests
// replace it to observe the PCM->WAV conversion without loading a model.
var skydiveTranscribeWAVFn = func(a *App, wav []byte) (string, error) {
	return a.TranscribeWAVBytes(wav)
}

var (
	skydiveASRWarmMu       sync.Mutex
	skydiveASRWarmModelKey string
)

// skydiveWarmASRModelFn synchronously loads the SenseVoice model into memory
// AND runs one tiny 0.2s silent warmup inference per loaded model instance
// during arming (while the UI shows "正在准备语音识别和窗口观察"). Low-spec
// PCs otherwise pay both a 10-15s model load AND a 10-15s cold first-inference
// page-fault/graph warmup AFTER "聆听中" appears, causing the first spoken
// command to hang for 30s. Skipped under testing.Testing().
var skydiveWarmASRModelFn = func(a *App) {
	if testing.Testing() || a == nil || !a.IsASRReady() {
		return
	}
	model, done, err := a.acquireASRModel()
	if err != nil || model == nil {
		return
	}
	defer func() {
		if done != nil {
			done()
		}
	}()
	key := fmt.Sprintf("%T:%p", model, model)
	skydiveASRWarmMu.Lock()
	alreadyWarmed := skydiveASRWarmModelKey == key
	skydiveASRWarmMu.Unlock()
	if alreadyWarmed {
		return
	}
	if _, err := model.Transcribe(make([]float32, 3200)); err == nil {
		skydiveASRWarmMu.Lock()
		skydiveASRWarmModelKey = key
		skydiveASRWarmMu.Unlock()
	}
}

// skydivePrewarmASR is called after a successful arm as a safety net when
// skydivePreflightFn was stubbed. Tests replace it with a no-op.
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

// skydiveASRProvisionWait bounds how long arming waits for a missing ASR
// model file to land. The startup preload loop and the download pipeline
// keep retrying in the background; the deadline only stops the arm from
// hanging when provisioning is genuinely stuck — the operator re-arms and
// the download continues in the background.
var skydiveASRProvisionWait = 10 * time.Minute

// skydiveDownloadASRModelFn provisions a missing ASR model through the usual
// pipeline (GitHub first, Hub fallback, asr-download-progress events). The
// ctx cancels the in-flight attempt and the retry loop when the arm's
// provisioning deadline passes. Tests replace it: an arm must never touch
// the network.
var skydiveDownloadASRModelFn = func(a *App, ctx context.Context) error {
	return a.downloadASRModelContext(ctx, true)
}

// ensureSkydiveASR brings the ASR prerequisite to a transcribable state
// before Skydive arms. Skydive is voice-driven, so arming it is the
// operator's newest and most specific word about ASR: the arm path OWNS the
// prerequisite instead of refusing on a dead-end "还没准备好" — it turns the
// global ASR switch back on (persisted, like every other feature enable)
// and provisions a missing model file through the usual download pipeline.
// A download that genuinely fails surfaces its actionable reason instead of
// the generic readiness message.
func (a *App) ensureSkydiveASR() error {
	if a == nil {
		return errors.New("应用尚未就绪")
	}
	if a.IsASRReady() {
		skydiveWarmASRModelFn(a)
		return nil
	}
	if _, err := a.PatchConfigFields(map[string]interface{}{"asr_enabled": true}); err != nil {
		return fmt.Errorf("无法开启语音识别：%v", err)
	}
	deadline := skydiveNowFn().Add(skydiveASRProvisionWait)
	// The deadline is a REAL context, not just a loop condition: one full
	// download attempt (GitHub x3 retries plus the Hub fallback) would
	// otherwise block for up to ~2h inside its own 30-minute HTTP caps and
	// the loop would never reach the deadline check.
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	for {
		if modelStatusExists(a.CheckASRModel()) {
			skydiveWarmASRModelFn(a)
			return nil
		}
		// downloadASRModel takes asrDownloadMu with TryLock and returns nil
		// when a concurrent download holds it, so a nil result without the
		// model on disk means "someone else is fetching it — keep waiting".
		// A cancelled ctx aborts the attempt mid-flight; that reads as
		// "still downloading", not as a failure of the sources.
		if err := skydiveDownloadASRModelFn(a, ctx); err != nil {
			if ctx.Err() != nil {
				break
			}
			return fmt.Errorf("语音识别模型下载失败：%v", err)
		}
		if !skydiveNowFn().Before(deadline) {
			break
		}
		skydiveSleepFn(2 * time.Second)
	}
	return errors.New("语音识别模型还在下载，稍等下载完成后再开启 Skydive")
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
	return skydiveTranscribePCMWithSeq(a, pcmBase64, sampleRate, reqId, &skydivePartialReqSeq)
}

// SkydiveTranscribePCMEarly is the A3 early-recognition entry point: one
// transcription of the buffer as of the early trigger, on its own request
// sequence so it never supersedes a periodic partial and is never
// superseded by one.
func (a *App) SkydiveTranscribePCMEarly(pcmBase64 string, sampleRate int, reqId int64) (string, error) {
	return skydiveTranscribePCMWithSeq(a, pcmBase64, sampleRate, reqId, &skydiveEarlyReqSeq)
}

func skydiveTranscribePCMWithSeq(a *App, pcmBase64 string, sampleRate int, reqId int64, seq *atomic.Int64) (string, error) {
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
			cur := seq.Load()
			if reqId <= cur {
				return "", nil
			}
			if seq.CompareAndSwap(cur, reqId) {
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
	if reqId > 0 && seq.Load() > reqId {
		return "", nil
	}
	return text, nil
}

// SkydiveCaptureStage records one frontend capture-pipeline stage into the
// diagnostic ring: mic open, audio-context state, worklet attach or the
// ScriptProcessor handover, first chunk, and the no-data failures. Stage
// names and short machine details only — never audio bytes or transcript
// content. Fire-and-forget from the capture path; a missing binding or a
// full ring degrades to nothing.
func (a *App) SkydiveCaptureStage(stage string, detail string) {
	stage = strings.TrimSpace(stage)
	if stage == "" {
		return
	}
	detail = strings.TrimSpace(detail)
	// Cut on a rune boundary: details can carry non-ASCII text and the diag
	// ring stores JSON — a mid-rune byte cut would write invalid UTF-8.
	if runes := []rune(detail); len(runes) > 200 {
		detail = string(runes[:200])
	}
	skydiveDiagRecord(skydiveDiagEntry{Phase: "capture", Source: stage, Reason: detail})
}

// SkydivePartialConfig tells the partial capture whether to use the windowed
// PCM path and how many seconds of audio a partial request carries.
// MACLAW_SKYDIVE_PARTIAL_FULL=1 rolls back to the legacy whole-buffer WAV path.
//
// The window, early recognition and merge window are read here, on the Go
// side, and handed down through this map: the front end runs in a browser
// sandbox and cannot read process environment variables. The window
// defaults to 2s (A3); MACLAW_SKYDIVE_PARTIAL_WINDOW=6 rolls back to the
// old behaviour. MACLAW_SKYDIVE_EARLY_ASR=off disables the pre-endpoint
// recognition; MACLAW_SKYDIVE_MERGE sets the A8 merge window in
// milliseconds (0 disables it).
func (a *App) SkydivePartialConfig() map[string]any {
	full := strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_PARTIAL_FULL")), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_PARTIAL_FULL")), "true")
	windowSeconds := skydivePartialWindowSeconds()
	mergeMs := skydivePartialMergeMs()
	if full {
		return map[string]any{"window_seconds": 0, "use_pcm": false, "partial_min_ms": 300, "early_asr": false, "merge_ms": mergeMs}
	}
	return map[string]any{
		"window_seconds": windowSeconds,
		"use_pcm":        true,
		"partial_min_ms": 300,
		"early_asr":      skydiveEarlyASREnabled(),
		"merge_ms":       mergeMs,
	}
}

func skydivePartialWindowSeconds() int {
	if raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_PARTIAL_WINDOW")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 2
}

func skydiveEarlyASREnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_EARLY_ASR"))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

func skydivePartialMergeMs() int {
	if raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_MERGE")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return n
		}
	}
	return 150
}
