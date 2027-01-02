package guiapp

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/asr"
	"github.com/RapidAI/CodeClaw/corelib/modelmanager"
	"github.com/RapidAI/CodeClaw/corelib/vad"
)

// asrModelIdleUnloadDelay releases the SenseVoice weights after this much
// transcription idle time; the next call reloads them transparently.
// MACLAW_MODEL_IDLE_UNLOAD_SEC overrides it (0 disables idle unload).
const asrModelIdleUnloadDelay = 5 * time.Minute

var (
	// asrMMMu guards asrMM (a mutex, not sync.Once, so tests can swap in a
	// stub manager and the next access rebuilds the real one).
	asrMMMu sync.Mutex
	asrMM   *modelmanager.Manager[asr.ASRModel]
)

// asrModelManager owns the SenseVoice lifecycle: the model is NOT loaded at
// startup or on enable — first transcription acquires it, and the manager
// unloads it after asrModelIdleUnloadDelay of no use.
func asrModelManager() *modelmanager.Manager[asr.ASRModel] {
	asrMMMu.Lock()
	defer asrMMMu.Unlock()
	if asrMM == nil {
		asrMM = modelmanager.New(modelmanager.Config[asr.ASRModel]{
			Name: "asr",
			Load: func() (asr.ASRModel, error) {
				dir, err := embeddingModelsDir()
				if err != nil {
					return nil, fmt.Errorf("models dir: %w", err)
				}
				modelPath := filepath.Join(dir, asrModelFilename)
				m, err := asr.NewSenseVoice(modelPath)
				if err != nil {
					return nil, fmt.Errorf("load SenseVoice ASR model: %w", err)
				}
				return m, nil
			},
			Close:       func(m asr.ASRModel) { m.Close() },
			UnloadDelay: asrModelIdleUnloadDelay,
		})
	}
	return asrMM
}

// acquireASRModel returns the loaded ASR model plus a release function the
// caller MUST invoke when finished (it schedules the idle unload). The model
// stays guaranteed-valid between the call and done.
func (a *App) acquireASRModel() (asr.ASRModel, func(), error) {
	info := a.CheckASRModel()
	if !info["exists"].(bool) {
		return nil, nil, fmt.Errorf("ASR model not downloaded")
	}
	model, done, err := asrModelManager().Acquire()
	if err != nil {
		return nil, nil, err
	}
	return model, done, nil
}

// resetASRModel drops the in-memory model so the next transcription loads the
// weights file currently on disk (a download may have replaced it).
func resetASRModel() {
	asrModelManager().Unload()
}

const asrRawFallbackMinRMS = 0.0025
const asrPreferRawMaxSec = 15.0
const asrVadMinFilteredSec = 0.5
const asrVadMinSpeechRatio = 0.25
const asrVadMaxSpeechRatio = 0.98
const asrVadMinRMSRatio = 0.35

type wavHeaderInfo struct {
	Format        int
	Channels      int
	SampleRate    int
	BitsPerSample int
	DataBytes     int
	OK            bool
}

func inspectWAVHeader(data []byte) wavHeaderInfo {
	info := wavHeaderInfo{}
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return info
	}
	for i := 12; i+8 <= len(data); {
		id := string(data[i : i+4])
		sz := int(binary.LittleEndian.Uint32(data[i+4 : i+8]))
		if sz < 0 || i+8+sz > len(data)+1 {
			break
		}
		if id == "fmt " && sz >= 16 && i+8+16 <= len(data) {
			p := i + 8
			info.Format = int(binary.LittleEndian.Uint16(data[p : p+2]))
			info.Channels = int(binary.LittleEndian.Uint16(data[p+2 : p+4]))
			info.SampleRate = int(binary.LittleEndian.Uint32(data[p+4 : p+8]))
			info.BitsPerSample = int(binary.LittleEndian.Uint16(data[p+14 : p+16]))
		}
		if id == "data" {
			info.DataBytes = sz
		}
		if info.Format != 0 && info.DataBytes > 0 {
			info.OK = true
			return info
		}
		i += 8 + sz
		if sz%2 != 0 {
			i++
		}
	}
	return info
}

func pcmRMS(pcm []float32) float64 {
	if len(pcm) == 0 {
		return 0
	}
	var sum float64
	for _, sample := range pcm {
		s := float64(sample)
		sum += s * s
	}
	return math.Sqrt(sum / float64(len(pcm)))
}

func compactASRRunes(text string) []rune {
	out := make([]rune, 0, len(text))
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

func hasRepeatedPhrase(runes []rune) bool {
	if len(runes) < 12 {
		return false
	}
	maxSize := len(runes) / 2
	if maxSize > 32 {
		maxSize = 32
	}
	for size := 2; size <= maxSize; size++ {
		minRepeats := 4
		if size >= 5 {
			minRepeats = 3
		}
		for start := 0; start+size*minRepeats <= len(runes); start++ {
			phrase := string(runes[start : start+size])
			repeats := 1
			for pos := start + size; pos+size <= len(runes); pos += size {
				if string(runes[pos:pos+size]) != phrase {
					break
				}
				repeats++
			}
			if repeats >= minRepeats {
				covered := repeats * size
				if covered*100/len(runes) >= 50 || covered >= 18 {
					return true
				}
			}
		}
	}
	return false
}

func hasRepeatedTokenPhrase(tokens []string) bool {
	if len(tokens) < 4 {
		return false
	}
	maxSize := len(tokens) / 2
	if maxSize > 8 {
		maxSize = 8
	}
	for size := 1; size <= maxSize; size++ {
		minRepeats := 4
		if size >= 2 {
			minRepeats = 3
		}
		for start := 0; start+size*minRepeats <= len(tokens); start++ {
			repeats := 1
			for pos := start + size; pos+size <= len(tokens); pos += size {
				same := true
				for i := 0; i < size; i++ {
					if !strings.EqualFold(tokens[start+i], tokens[pos+i]) {
						same = false
						break
					}
				}
				if !same {
					break
				}
				repeats++
			}
			if repeats >= minRepeats {
				covered := repeats * size
				if covered*100/len(tokens) >= 50 || covered >= 8 {
					return true
				}
			}
		}
	}
	return false
}

func shouldDropASRText(text string, sampleCount int) (bool, string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true, "empty"
	}

	runes := []rune(trimmed)
	if !utf8.ValidString(trimmed) {
		return true, "invalid utf8"
	}

	badRunes := 0
	letterRunes := 0
	// Lazy-allocate: punctuation-only noise (common continuous-ASR false positives)
	// never needs the frequency map.
	var counts map[rune]int
	for _, r := range runes {
		if r == utf8.RuneError || r == '\ufffd' || unicode.IsControl(r) {
			badRunes++
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letterRunes++
			if counts == nil {
				counts = make(map[rune]int, 8)
			}
			counts[r]++
		}
	}
	// Breath/noise often becomes lone "。" / "." / "…" with no real content.
	// Drop before any agent / buffer-queue handoff.
	if letterRunes == 0 {
		return true, "punctuation-only"
	}
	if len(runes) >= 12 && badRunes*4 >= len(runes) {
		return true, "too many replacement/control chars"
	}

	maxCharCount := 0
	for _, n := range counts {
		if n > maxCharCount {
			maxCharCount = n
		}
	}
	if letterRunes >= 20 && maxCharCount*100/letterRunes >= 45 {
		return true, "single character repetition"
	}

	compact := compactASRRunes(trimmed)
	if hasRepeatedPhrase(compact) {
		return true, "phrase repetition"
	}

	durationSec := float64(sampleCount) / 16000.0
	prefixLen := len(compact)
	if prefixLen > 48 {
		prefixLen = 48
	}
	if durationSec > 0 && durationSec < 3.0 && len(compact) > 28 && hasRepeatedPhrase(compact[:prefixLen]) {
		return true, "short audio phrase loop"
	}

	tokens := strings.FieldsFunc(trimmed, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	if hasRepeatedTokenPhrase(tokens) {
		return true, "token phrase repetition"
	}
	if len(tokens) >= 8 {
		freq := make(map[string]int)
		maxTokenCount := 0
		for _, tok := range tokens {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			freq[tok]++
			if freq[tok] > maxTokenCount {
				maxTokenCount = freq[tok]
			}
		}
		if maxTokenCount*100/len(tokens) >= 55 {
			return true, "token repetition"
		}
	}

	return false, ""
}

// transcribeASR runs one SenseVoice pass inside an acquisition: the model is
// pinned for the duration of the call and the idle-unload timer is scheduled
// on return.
func (a *App) transcribeASR(pcm []float32) (string, error) {
	model, done, err := a.acquireASRModel()
	if err != nil {
		return "", err
	}
	defer done()
	return model.Transcribe(pcm)
}

// TranscribeAudioBase64 accepts base64-encoded WAV audio data and returns
// the transcribed text using the local SenseVoice ASR model.
func (a *App) TranscribeAudioBase64(wavBase64 string) (string, error) {
	if wavBase64 == "" {
		return "", fmt.Errorf("empty audio data")
	}
	wavData, err := base64.StdEncoding.DecodeString(wavBase64)
	if err != nil {
		return "", fmt.Errorf("decode base64: %w", err)
	}
	return a.TranscribeWAVBytes(wavData)
}

// asrTranscribeOpts controls optional behavior for TranscribeWAVBytes.
type asrTranscribeOpts struct {
	// MaxDurationSec caps audio length before inference (0 = no cap).
	// Used by IM to bound latency on long voice notes.
	MaxDurationSec float64
	// SkipVAD skips Silero VAD preprocessing (faster; IM uses this).
	SkipVAD bool
	// Quiet suppresses transcript text and absolute paths. Video notes set it.
	// Voice input leaves it false.
	Quiet bool
}

// asrTranscribeModelHook replaces SenseVoice inside transcribeWAVBytes.
// Production leaves it nil. Notes do not download a model when this is set.
var asrTranscribeModelHook func(pcm []float32) (string, error)

// TranscribeWAVBytes accepts raw WAV bytes and returns transcribed text using
// the local SenseVoice ASR model. Shared by desktop voice input and IM voice.
func (a *App) TranscribeWAVBytes(wavData []byte) (string, error) {
	return a.transcribeWAVBytes(wavData, asrTranscribeOpts{})
}

// transcribeWAVBytes is the shared ASR entry with optional IM-oriented tuning.
//
// The desktop frontend already records short, trimmed 16kHz mono speech segments.
// For those segments, fidelity matters more than aggressive cleanup: cutting only
// VAD-positive windows can remove weak Chinese syllable edges and corrupt ASR.
// Silero VAD is therefore used as a diagnostic and only as a conservative aid
// for long recordings when its output looks plausible.
func (a *App) transcribeWAVBytes(wavData []byte, opts asrTranscribeOpts) (string, error) {
	if a == nil {
		return "", fmt.Errorf("ASR app is nil")
	}
	if !a.GetASREnabled() {
		return "", fmt.Errorf("ASR is not enabled")
	}
	if len(wavData) < 44 {
		return "", fmt.Errorf("audio data too short")
	}

	// Debug: save received WAV to disk for quality comparison.
	// Quiet notes skip the dump even when MACLAW_ASR_DUMP=1, because that
	// path writes under a fixed home directory and logs an absolute path.
	if asrDumpEnabled() && !opts.Quiet {
		dumpASRWav(wavData)
	}
	header := inspectWAVHeader(wavData)
	sampleRate := 16000
	if header.OK {
		if header.SampleRate > 0 {
			sampleRate = header.SampleRate
		}
		log.Printf("[asr] WAV header: format=%d channels=%d sample_rate=%d bits=%d data_bytes=%d", header.Format, header.Channels, header.SampleRate, header.BitsPerSample, header.DataBytes)
	} else {
		log.Printf("[asr] WAV header: unavailable/invalid bytes=%d", len(wavData))
	}

	pcm, err := asr.WAVToFloat32(wavData)
	if err != nil {
		return "", fmt.Errorf("WAV to PCM: %w", err)
	}
	if len(pcm) == 0 {
		return "", nil
	}
	originalDurationSec := float64(len(pcm)) / float64(sampleRate)
	if opts.MaxDurationSec > 0 {
		maxSamples := int(opts.MaxDurationSec * float64(sampleRate))
		if maxSamples > 0 && len(pcm) > maxSamples {
			log.Printf("[asr] truncating audio for latency cap: %.2fs -> %.2fs", originalDurationSec, opts.MaxDurationSec)
			pcm = pcm[:maxSamples]
			originalDurationSec = opts.MaxDurationSec
		}
	}
	originalRMS := pcmRMS(pcm)
	log.Printf("[asr] decoded WAV: bytes=%d samples=%d duration=%.2fs rms=%.5f", len(wavData), len(pcm), originalDurationSec, originalRMS)
	if originalRMS < asrRawFallbackMinRMS {
		log.Printf("[asr] dropping low-energy raw PCM before ASR (duration=%.2fs rms=%.5f)", originalDurationSec, originalRMS)
		return "", nil
	}

	// VAD filtering uses the embedded model, but for normal voice-input segments
	// raw PCM is safer. VAD is allowed to replace raw PCM only for longer audio
	// when it keeps a plausible amount of speech with comparable energy.
	vadAllSilence := false
	if !opts.SkipVAD {
		if vadModel, err := vad.Load(); err == nil {
			originalPCM := pcm
			filteredPCM := vadModel.FilterSpeech(pcm)
			if len(filteredPCM) == 0 {
				vadAllSilence = true
				// #2: when VAD detects zero speech AND raw RMS is below the
				// quiet-background floor (< 0.015), return immediately instead
				// of amplifying noise 3x into SenseVoice to hallucinate "." / "The.".
				if originalRMS < 0.015 {
					return "", nil
				}
				log.Printf("[asr] VAD filtered all %d samples as silence; keeping raw PCM (duration=%.2fs rms=%.5f)", len(originalPCM), originalDurationSec, originalRMS)
			} else {
				filteredDurationSec := float64(len(filteredPCM)) / float64(sampleRate)
				filteredRMS := pcmRMS(filteredPCM)
				speechRatio := float64(len(filteredPCM)) / float64(len(originalPCM))
				useFiltered := originalDurationSec > asrPreferRawMaxSec &&
					filteredDurationSec >= asrVadMinFilteredSec &&
					speechRatio >= asrVadMinSpeechRatio &&
					speechRatio <= asrVadMaxSpeechRatio &&
					filteredRMS >= originalRMS*asrVadMinRMSRatio
				log.Printf("[asr] VAD: %d -> %d samples (%.0f%% speech, raw_rms=%.5f vad_rms=%.5f use_filtered=%t)",
					len(originalPCM), len(filteredPCM), speechRatio*100, originalRMS, filteredRMS, useFiltered)
				if useFiltered {
					pcm = filteredPCM
				}
			}
		}
	}

	// Gentle normalize: boost very quiet audio to a level the model handles well.
	// Only activates when RMS < 0.015 (clearly too quiet). Max gain 3x.
	pcm = gentleNormalizePCM(pcm)

	var text string
	if asrTranscribeModelHook != nil {
		text, err = asrTranscribeModelHook(pcm)
	} else {
		text, err = a.transcribeASR(pcm)
	}
	if err != nil {
		return "", fmt.Errorf("transcribe: %w", err)
	}

	if vadAllSilence && isASRSilenceHallucination(text) {
		if opts.Quiet {
			log.Printf("[asr] dropped silence-hallucination transcript")
		} else {
			log.Printf("[asr] dropped silence-hallucination transcript: %q", safeTaskForLog(text, 512))
		}
		return "", nil
	}

	if drop, reason := shouldDropASRText(text, len(pcm)); drop {
		if opts.Quiet {
			log.Printf("[asr] dropped suspicious transcript (%s)", reason)
		} else {
			log.Printf("[asr] dropped suspicious transcript (%s): %q", reason, safeTaskForLog(text, 512))
		}
		return "", nil
	}

	if opts.Quiet {
		log.Printf("[asr] transcribed %d samples", len(pcm))
	} else {
		log.Printf("[asr] transcribed %d samples -> %q", len(pcm), safeTaskForLog(text, 512))
	}
	return text, nil
}

// isASRSilenceHallucination detects short phantom transcripts (such as "The.",
// "Yeah.", "You.") that SenseVoice/Whisper commonly emit when VAD found 0%
// speech and raw ambient noise was passed through with gentle normalization.
// Real short commands (e.g. "fix", "git", "no", "确认") are preserved.
func isASRSilenceHallucination(text string) bool {
	key := strings.ToLower(strings.TrimSpace(text))
	key = strings.Trim(key, "。，、！？…,.!?;；:：'\"()（）[]【】 ")
	if key == "" {
		return true
	}
	if len([]rune(key)) <= 1 {
		return true
	}
	switch key {
	case "the", "an", "it", "is", "to", "of", "in", "on", "at",
		"you", "yeah", "oh", "uh", "um", "hm", "hmm", "ah", "eh",
		"嗯", "啊", "哦", "呃", "额", "唔", "哎", "诶", "哈":
		return true
	}
	return false
}

// IsASRReady returns true if ASR is enabled and the model file exists.
func (a *App) IsASRReady() bool {
	if a == nil || !a.GetASREnabled() {
		return false
	}
	info := a.CheckASRModel()
	exists, _ := info["exists"].(bool)
	return exists
}

// asrDumpEnabled returns true if ASR audio dump is enabled for debugging.
// Set environment variable MACLAW_ASR_DUMP=1 to enable.
func asrDumpEnabled() bool {
	return os.Getenv("MACLAW_ASR_DUMP") == "1"
}

var asrDumpCounter int64

// dumpASRWav saves the WAV data received by the backend to <MaclawBaseDir>/asr_dump/ for debugging.
func dumpASRWav(wavData []byte) {
	base := strings.TrimSpace(corelib.MaclawBaseDir())
	if base == "" {
		return
	}
	dir := filepath.Join(base, "asr_dump")
	_ = os.MkdirAll(dir, 0o755)

	asrDumpCounter++
	ts := fmt.Sprintf("%d", time.Now().UnixMilli())
	filename := fmt.Sprintf("asr_%s_%03d.wav", ts, asrDumpCounter%1000)
	path := filepath.Join(dir, filename)

	if err := os.WriteFile(path, wavData, 0644); err != nil {
		log.Printf("[asr-dump] write failed: %v", err)
		return
	}
	log.Printf("[asr-dump] saved %d bytes -> %s", len(wavData), path)
}

// gentleNormalizePCM boosts audio that is too quiet for optimal ASR performance.
// Only activates when RMS < 0.015. Targets RMS ~0.025, max gain 3x, never clips.
func gentleNormalizePCM(pcm []float32) []float32 {
	const minRMS = 0.015
	const targetRMS = 0.025
	const maxGain = 3.0

	rmsVal := pcmRMS(pcm)
	if rmsVal >= minRMS || rmsVal <= 0 {
		return pcm
	}

	// Calculate gain
	gain := targetRMS / rmsVal
	// Limit by peak headroom
	peakVal := 0.0
	for _, s := range pcm {
		if v := math.Abs(float64(s)); v > peakVal {
			peakVal = v
		}
	}
	if peakVal > 0 {
		peakGain := 0.95 / peakVal
		if peakGain < gain {
			gain = peakGain
		}
	}
	if gain > maxGain {
		gain = maxGain
	}
	if gain <= 1.1 {
		return pcm
	}

	log.Printf("[asr] gentle normalize: rms=%.5f -> gain=%.2fx", rmsVal, gain)
	out := make([]float32, len(pcm))
	g := float32(gain)
	for i, s := range pcm {
		v := s * g
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		out[i] = v
	}
	return out
}
