package guiapp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/diarization"
)

const (
	skydiveSpeakerDefaultThreshold = 0.55
	skydiveSpeakerMinVerifyMs      = 400
	skydiveSpeakerMinEnrollMs      = 800
	skydiveVoiceprintFilename      = "skydive_voiceprint.json"
)

type skydiveVoiceprintFile struct {
	Version   int       `json:"version"`
	Model     string    `json:"model"`
	Embedding []float32 `json:"embedding"`
}

var (
	skydiveSpeakerMu        sync.Mutex
	skydiveSpeakerLoaded    bool
	skydiveSpeakerEmbedding []float32
	// Test seams.
	skydiveSpeakerEmbedFn   func(a *App, pcm []float32) ([]float32, error)
	skydiveVoiceprintPathFn = skydiveVoiceprintPathDefault
)

func skydiveSpeakerThreshold() float64 {
	if raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_SPEAKER_THRESHOLD")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v > 0 && v < 1 {
			return v
		}
	}
	return skydiveSpeakerDefaultThreshold
}

func skydiveVoiceprintPathDefault(a *App) (string, error) {
	if a != nil {
		if dir := strings.TrimSpace(a.GetDataDir()); dir != "" {
			return filepath.Join(dir, skydiveVoiceprintFilename), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".maclaw", "data", skydiveVoiceprintFilename), nil
}

func skydiveLoadVoiceprintLocked(a *App) []float32 {
	if skydiveSpeakerLoaded {
		return skydiveSpeakerEmbedding
	}
	skydiveSpeakerLoaded = true
	path, err := skydiveVoiceprintPathFn(a)
	if err != nil || path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f skydiveVoiceprintFile
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Embedding) == 0 {
		return nil
	}
	skydiveSpeakerEmbedding = skydiveL2Normalize(f.Embedding)
	return skydiveSpeakerEmbedding
}

func skydiveL2Normalize(v []float32) []float32 {
	out := make([]float32, len(v))
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum <= 0 {
		return out
	}
	inv := float32(1.0 / math.Sqrt(sum))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

func skydiveCosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		na += fa * fa
		nb += fb * fb
	}
	if na <= 0 || nb <= 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func skydiveEmbedSpeakerPCM(a *App, pcm []float32, allowDownload bool) ([]float32, error) {
	if skydiveSpeakerEmbedFn != nil {
		return skydiveSpeakerEmbedFn(a, pcm)
	}
	if a == nil {
		return nil, fmt.Errorf("app unavailable")
	}
	model, release, err := a.acquireCAMPlusModel()
	if err != nil && allowDownload {
		if dlErr := a.DownloadDiarizationModel(); dlErr != nil {
			return nil, fmt.Errorf("声纹模型下载失败：%w", dlErr)
		}
		model, release, err = a.acquireCAMPlusModel()
	}
	if err != nil {
		return nil, err
	}
	defer release()
	emb, err := model.Embed(pcm)
	if err != nil {
		return nil, err
	}
	if len(emb) == 0 {
		return nil, fmt.Errorf("empty speaker embedding")
	}
	return skydiveL2Normalize(emb), nil
}

// skydiveTrimSilencePCM trims leading and trailing low-energy frames so room
// silence does not dilute the CAM++ speaker embedding. Falls back to the
// original slice when active speech is shorter than skydiveSpeakerMinVerifyMs.
func skydiveTrimSilencePCM(pcm []float32, sampleRate int) []float32 {
	if len(pcm) == 0 || sampleRate <= 0 {
		return pcm
	}
	frameLen := sampleRate / 50 // 20ms
	if frameLen <= 0 || len(pcm) <= frameLen*2 {
		return pcm
	}
	nFrames := len(pcm) / frameLen
	rms := make([]float64, nFrames)
	var peak float64
	for f := 0; f < nFrames; f++ {
		off := f * frameLen
		var sum float64
		for i := 0; i < frameLen; i++ {
			v := float64(pcm[off+i])
			sum += v * v
		}
		r := math.Sqrt(sum / float64(frameLen))
		rms[f] = r
		if r > peak {
			peak = r
		}
	}
	thresh := math.Max(0.01, peak*0.15)
	first, last := -1, -1
	for f, r := range rms {
		if r >= thresh {
			if first < 0 {
				first = f
			}
			last = f
		}
	}
	if first < 0 {
		return pcm
	}
	padFrames := 5 // 100ms padding on each side
	start := (first - padFrames) * frameLen
	if start < 0 {
		start = 0
	}
	end := (last + 1 + padFrames) * frameLen
	if end > len(pcm) {
		end = len(pcm)
	}
	trimmed := pcm[start:end]
	if len(trimmed)*1000/sampleRate < skydiveSpeakerMinVerifyMs {
		return pcm
	}
	return trimmed
}

func skydiveDecodePCM16To16k(pcmBase64 string, sampleRate int) ([]float32, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pcmBase64))
	if err != nil {
		return nil, fmt.Errorf("decode pcm: %w", err)
	}
	if len(raw) < 2 {
		return nil, fmt.Errorf("empty pcm audio")
	}
	pcm := skydivePCM16ToFloat(raw)
	if sampleRate <= 0 {
		sampleRate = diarization.SampleRate
	}
	if sampleRate != diarization.SampleRate {
		pcm = skydiveResampleLinear(pcm, sampleRate, diarization.SampleRate)
	}
	return pcm, nil
}

func skydiveSpeakerEnrolled(a *App) bool {
	skydiveSpeakerMu.Lock()
	emb := skydiveLoadVoiceprintLocked(a)
	enrolled := len(emb) > 0
	skydiveSpeakerMu.Unlock()
	return enrolled
}

// SkydiveSpeakerStatus reports whether a local operator voiceprint is enrolled
// and whether the CAM++ model is present on disk.
func (a *App) SkydiveSpeakerStatus() map[string]any {
	skydiveSpeakerMu.Lock()
	emb := skydiveLoadVoiceprintLocked(a)
	enrolled := len(emb) > 0
	skydiveSpeakerMu.Unlock()
	modelReady := false
	if a != nil {
		if st := a.CheckDiarizationModel(); st != nil {
			modelReady, _ = st["exists"].(bool)
		}
	}
	return map[string]any{
		"enrolled":    enrolled,
		"model_ready": modelReady,
		"threshold":   skydiveSpeakerThreshold(),
	}
}

// SkydiveEnrollSpeakerVoiceprint extracts a CAM++ embedding from the operator's
// calibration speech sample and persists it locally so Skydive can reject
// non-operator background speakers.
func (a *App) SkydiveEnrollSpeakerVoiceprint(pcmBase64 string, sampleRate int) (map[string]any, error) {
	pcm, err := skydiveDecodePCM16To16k(pcmBase64, sampleRate)
	if err != nil {
		return nil, err
	}
	durMs := len(pcm) * 1000 / diarization.SampleRate
	if durMs < skydiveSpeakerMinEnrollMs {
		return nil, fmt.Errorf("录音时间太短（%dms），请正常说完校准短语", durMs)
	}
	activePCM := skydiveTrimSilencePCM(pcm, diarization.SampleRate)
	emb, err := skydiveEmbedSpeakerPCM(a, activePCM, true)
	if err != nil {
		return nil, err
	}
	path, err := skydiveVoiceprintPathFn(a)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(skydiveVoiceprintFile{
		Version:   1,
		Model:     "cam++",
		Embedding: emb,
	})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		return nil, err
	}
	skydiveSpeakerMu.Lock()
	skydiveSpeakerLoaded = true
	skydiveSpeakerEmbedding = emb
	skydiveSpeakerMu.Unlock()
	log.Printf("[skydive] speaker_enroll ok dim=%d dur_ms=%d", len(emb), durMs)
	return map[string]any{
		"enrolled":  true,
		"dim":       len(emb),
		"dur_ms":    durMs,
		"threshold": skydiveSpeakerThreshold(),
	}, nil
}

// SkydiveClearSpeakerVoiceprint removes the enrolled voiceprint.
func (a *App) SkydiveClearSpeakerVoiceprint() error {
	skydiveSpeakerMu.Lock()
	skydiveSpeakerLoaded = true
	skydiveSpeakerEmbedding = nil
	skydiveSpeakerMu.Unlock()
	path, err := skydiveVoiceprintPathFn(a)
	if err != nil || path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	log.Printf("[skydive] speaker_clear ok")
	return nil
}

// SkydiveVerifySpeakerPCM verifies whether a completed utterance belongs to the
// enrolled operator. When no voiceprint is enrolled or the clip is too short
// for reliable embedding (<400ms, e.g. "停止"), it returns matched=true, skipped=true.
func (a *App) SkydiveVerifySpeakerPCM(pcmBase64 string, sampleRate int) (map[string]any, error) {
	skydiveSpeakerMu.Lock()
	enrolled := skydiveLoadVoiceprintLocked(a)
	skydiveSpeakerMu.Unlock()
	threshold := skydiveSpeakerThreshold()
	if len(enrolled) == 0 {
		return map[string]any{"matched": true, "skipped": true, "score": 1.0, "threshold": threshold}, nil
	}
	pcm, err := skydiveDecodePCM16To16k(pcmBase64, sampleRate)
	if err != nil {
		return map[string]any{"matched": true, "skipped": true, "score": 1.0, "threshold": threshold}, nil
	}
	durMs := len(pcm) * 1000 / diarization.SampleRate
	if durMs < skydiveSpeakerMinVerifyMs {
		return map[string]any{"matched": true, "skipped": true, "score": 1.0, "threshold": threshold, "dur_ms": durMs}, nil
	}
	activePCM := skydiveTrimSilencePCM(pcm, diarization.SampleRate)
	emb, err := skydiveEmbedSpeakerPCM(a, activePCM, false)
	if err != nil {
		log.Printf("[skydive] speaker_verify skip err=%v", err)
		return map[string]any{"matched": true, "skipped": true, "score": 1.0, "threshold": threshold}, nil
	}
	score := skydiveCosineSimilarity(emb, enrolled)
	matched := score >= threshold
	log.Printf("[skydive] speaker_verify score=%.3f threshold=%.2f matched=%t dur_ms=%d", score, threshold, matched, durMs)
	if !matched {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "skip", Source: skydiveSourceVoice, Reason: "speaker_mismatch"})
	}
	return map[string]any{
		"matched":   matched,
		"skipped":   false,
		"score":     score,
		"threshold": threshold,
		"dur_ms":    durMs,
	}, nil
}
