package guiapp

import (
	"encoding/base64"
	"fmt"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/vad"
)

const (
	skydiveVADRate         = 16000
	skydiveVADFrameSamples = 512 // 32ms at 16kHz; Silero's minimum window
	skydiveVADStartMs      = 90
	skydiveVADHangoverMs   = 400
	skydiveVADSpeechProb   = 0.5
)

// skydiveVADModel is the slice of corelib/vad needed by the streaming
// detector. Tests replace skydiveVADLoad with a deterministic model.
type skydiveVADModel interface {
	NewState() *vad.State
	Detect(pcm []float32, state *vad.State) (float32, error)
}

// skydiveVADLoad loads the embedded Silero model. Tests replace it.
var skydiveVADLoad = func() (skydiveVADModel, error) {
	m, err := vad.Load()
	if err != nil {
		return nil, err
	}
	return m, nil
}

// skydiveVADStream is a stateful speech endpoint detector fed 32ms frames. It
// reports speech start after 90ms of speech and an endpoint after 400ms of
// silence that follows speech. RMS in the frontend remains the fallback and
// the waveform source.
type skydiveVADStream struct {
	model     skydiveVADModel
	state     *vad.State
	rem       []float32
	active    bool
	speechMs  float64
	silenceMs float64
	frameMs   float64
}

func skydiveNewVADStream() (*skydiveVADStream, error) {
	m, err := skydiveVADLoad()
	if err != nil {
		return nil, err
	}
	return &skydiveVADStream{
		model:   m,
		state:   m.NewState(),
		frameMs: 1000 * float64(skydiveVADFrameSamples) / float64(skydiveVADRate),
	}, nil
}

func (s *skydiveVADStream) Feed(pcm []float32, sampleRate int) (active bool, ended bool, err error) {
	if s == nil || s.model == nil || s.state == nil {
		return false, false, fmt.Errorf("skydive: vad unavailable")
	}
	if len(pcm) == 0 {
		return s.active, false, nil
	}
	if sampleRate <= 0 {
		sampleRate = skydiveVADRate
	}
	if sampleRate != skydiveVADRate {
		pcm = skydiveResampleLinear(pcm, sampleRate, skydiveVADRate)
	}
	s.rem = append(s.rem, pcm...)
	for len(s.rem) >= skydiveVADFrameSamples {
		frame := s.rem[:skydiveVADFrameSamples]
		prob, derr := s.model.Detect(frame, s.state)
		if derr != nil {
			s.rem = nil
			return s.active, false, derr
		}
		s.rem = s.rem[skydiveVADFrameSamples:]
		speech := prob >= skydiveVADSpeechProb
		if !s.active {
			s.silenceMs = 0
			if speech {
				s.speechMs += s.frameMs
				if s.speechMs >= skydiveVADStartMs {
					s.active = true
					s.speechMs = 0
					s.silenceMs = 0
				}
			} else {
				s.speechMs = 0
			}
		} else if speech {
			s.silenceMs = 0
		} else {
			s.silenceMs += s.frameMs
			if s.silenceMs >= skydiveVADHangoverMs {
				s.active = false
				s.silenceMs = 0
				s.speechMs = 0
				ended = true
			}
		}
	}
	if len(s.rem) == 0 {
		s.rem = nil
	} else if cap(s.rem) > skydiveVADFrameSamples*4 {
		s.rem = append([]float32(nil), s.rem...)
	}
	return s.active, ended, nil
}

func skydiveResampleLinear(in []float32, srcRate, dstRate int) []float32 {
	if srcRate == dstRate || len(in) == 0 || srcRate <= 0 || dstRate <= 0 {
		return in
	}
	outLen := int(float64(len(in)) * float64(dstRate) / float64(srcRate))
	if outLen < 1 {
		outLen = 1
	}
	out := make([]float32, outLen)
	ratio := float64(srcRate) / float64(dstRate)
	for i := 0; i < outLen; i++ {
		pos := float64(i) * ratio
		i0 := int(pos)
		if i0 >= len(in) {
			i0 = len(in) - 1
		}
		i1 := i0 + 1
		if i1 >= len(in) {
			out[i] = in[i0]
			continue
		}
		frac := float32(pos - float64(i0))
		out[i] = in[i0]*(1-frac) + in[i1]*frac
	}
	return out
}

var (
	skydiveVADGuard   sync.Mutex
	skydiveVADCurrent *skydiveVADStream
)

func skydiveResetVADStream() {
	skydiveVADGuard.Lock()
	skydiveVADCurrent = nil
	skydiveVADGuard.Unlock()
}

// SkydiveVADFeed streams one PCM16LE chunk through Silero VAD and returns the
// endpoint state. reset starts a fresh utterance. The frontend treats an error
// as "VAD unavailable" and keeps its RMS endpoint fallback.
func (a *App) SkydiveVADFeed(pcmBase64 string, sampleRate int, reset bool) (map[string]any, error) {
	skydiveVADGuard.Lock()
	defer skydiveVADGuard.Unlock()
	if reset {
		// Drop the old stream before loading the model: a reset whose model
		// load fails must not leave the cancelled sentence's VAD state behind.
		skydiveVADCurrent = nil
	}
	if skydiveVADCurrent == nil {
		stream, err := skydiveNewVADStream()
		if err != nil {
			return nil, err
		}
		skydiveVADCurrent = stream
	}
	if strings.TrimSpace(pcmBase64) == "" {
		return map[string]any{"speech": skydiveVADCurrent.active, "ended": false}, nil
	}
	raw, err := base64.StdEncoding.DecodeString(pcmBase64)
	if err != nil {
		return nil, fmt.Errorf("decode pcm: %w", err)
	}
	pcm := skydivePCM16ToFloat(raw)
	active, ended, err := skydiveVADCurrent.Feed(pcm, sampleRate)
	if err != nil {
		return nil, err
	}
	return map[string]any{"speech": active, "ended": ended}, nil
}
