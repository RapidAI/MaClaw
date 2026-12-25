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
	// Real desktop-mic short utterances from the enrolled operator typically
	// score 0.44–0.75 on CAM++, while different speakers score <0.25.
	skydiveSpeakerDefaultThreshold = 0.38
	skydiveSpeakerMinVerifyMs      = 400
	skydiveSpeakerMinEnrollMs      = 800
	skydiveSpeakerWindowSamples    = diarization.SampleRate * 5 / 2 // 2.5s
	skydiveSpeakerHopSamples       = diarization.SampleRate * 3 / 2 // 1.5s
	skydiveSpeakerMaxWindows       = 4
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

// skydiveTrimSilencePCM extracts active speech frames (removing both outer and
// interior low-energy pauses) so long noisy buffers do not dilute the CAM++
// speaker embedding. Falls back to the original slice when active speech is
// shorter than skydiveSpeakerMinVerifyMs.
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
	keep := make([]bool, nFrames)
	padFrames := 3 // 60ms hangover around active speech
	for f, r := range rms {
		if r >= thresh {
			lo := f - padFrames
			if lo < 0 {
				lo = 0
			}
			hi := f + padFrames
			if hi >= nFrames {
				hi = nFrames - 1
			}
			for j := lo; j <= hi; j++ {
				keep[j] = true
			}
		}
	}
	out := make([]float32, 0, len(pcm))
	for f := 0; f < nFrames; f++ {
		if !keep[f] {
			continue
		}
		off := f * frameLen
		out = append(out, pcm[off:off+frameLen]...)
	}
	if len(out)*1000/sampleRate < skydiveSpeakerMinVerifyMs {
		return pcm
	}
	return out
}

// skydiveSpeakerWindows slices long active speech into up to
// skydiveSpeakerMaxWindows 2.5s windows (prioritizing the tail where the
// command landed) so a long buffer containing earlier background chatter
// cannot drag down the operator's CAM++ score.
func skydiveSpeakerWindows(pcm []float32) [][]float32 {
	if len(pcm) <= skydiveSpeakerWindowSamples {
		return [][]float32{pcm}
	}
	var all [][]float32
	for start := 0; start+skydiveSpeakerWindowSamples <= len(pcm); start += skydiveSpeakerHopSamples {
		all = append(all, pcm[start:start+skydiveSpeakerWindowSamples])
	}
	tailStart := len(pcm) - skydiveSpeakerWindowSamples
	if len(all) == 0 || tailStart > (len(all)-1)*skydiveSpeakerHopSamples {
		all = append(all, pcm[tailStart:])
	}
	if len(all) > skydiveSpeakerMaxWindows {
		all = all[len(all)-skydiveSpeakerMaxWindows:]
	}
	return all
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
	emb, err := skydiveEnrollEmbedding(a, activePCM)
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

func skydiveEnrollEmbedding(a *App, activePCM []float32) ([]float32, error) {
	base, err := skydiveEmbedSpeakerPCM(a, activePCM, true)
	if err != nil {
		return nil, err
	}
	// When the calibration clip has enough active speech (>=1.6s), average
	// two overlapping 65% sub-windows with the full clip to form a more
	// stable voiceprint centroid across different speaking cadences.
	if len(activePCM) < diarization.SampleRate*8/5 {
		return base, nil
	}
	subLen := len(activePCM) * 65 / 100
	sum := make([]float32, len(base))
	copy(sum, base)
	for _, sub := range [][]float32{activePCM[:subLen], activePCM[len(activePCM)-subLen:]} {
		if e, eErr := skydiveEmbedSpeakerPCM(a, sub, false); eErr == nil && len(e) == len(sum) {
			for i := range sum {
				sum[i] += e[i]
			}
		}
	}
	return skydiveL2Normalize(sum), nil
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
	windows := skydiveSpeakerWindows(activePCM)
	// Evaluate tail-first (where the command was just spoken) and early-exit
	// as soon as a window clears the threshold: cuts CAM++ CPU/latency by up
	// to 4x on low-spec CPUs without AVX-512.
	bestScore := -1.0
	embeddedAny := false
	checked := 0
	for i := len(windows) - 1; i >= 0; i-- {
		emb, err := skydiveEmbedSpeakerPCM(a, windows[i], false)
		if err != nil {
			continue
		}
		embeddedAny = true
		checked++
		if s := skydiveCosineSimilarity(emb, enrolled); s > bestScore {
			bestScore = s
		}
		if bestScore >= threshold {
			break
		}
	}
	if !embeddedAny {
		log.Printf("[skydive] speaker_verify skip err=embed_failed")
		return map[string]any{"matched": true, "skipped": true, "score": 1.0, "threshold": threshold}, nil
	}
	score := bestScore
	matched := score >= threshold
	log.Printf("[skydive] speaker_verify score=%.3f threshold=%.2f matched=%t dur_ms=%d windows=%d/%d", score, threshold, matched, durMs, checked, len(windows))
	if !matched {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "skip", Source: skydiveSourceVoice, Reason: "speaker_mismatch"})
		if a != nil {
			skydiveRT.mu.Lock()
			key := skydiveRT.sessionKey
			skydiveRT.mu.Unlock()
			if strings.TrimSpace(key) == "" {
				key = desktopUserID
			}
			a.emitAIAssistantStreamEvent("ai-assistant-token", AIAssistantStreamEvent{
				RequestID:  "skydive-speaker-skip",
				SessionKey: key,
				Text:       fmt.Sprintf("非机主声纹，已忽略（相似度 %.2f）", score),
			})
		}
	}
	return map[string]any{
		"matched":   matched,
		"skipped":   false,
		"score":     score,
		"threshold": threshold,
		"dur_ms":    durMs,
	}, nil
}
