package asr

import (
	"math"
	"sync"
	"testing"
)

// speakerFbankDenseRef is the original per-call implementation of SpeakerFbank:
// it rebuilds the Povey window and the dense 80×256 float64 mel filter table on
// every call and accumulates every bin (zero-weight bins included).
// SpeakerFbank must stay bit-identical to it for finite PCM.
func speakerFbankDenseRef(pcm []float32) []float32 {
	const (
		window = 400
		hop    = 160
		fft    = 512
		mels   = 80
	)
	if len(pcm) < window {
		return nil
	}
	svInitFbankTables()
	filters := speakerMelFilters()
	frames := (len(pcm)-window)/hop + 1
	out := make([]float32, frames*mels)
	timeBuf := make([]float32, fft)
	re := make([]float32, fft/2)
	im := make([]float32, fft/2)
	power := make([]float32, fft/2)
	for frame := 0; frame < frames; frame++ {
		off := frame * hop
		var mean float64
		for i := 0; i < window; i++ {
			mean += float64(pcm[off+i])
		}
		mean /= window
		previous := float64(pcm[off]) - mean
		timeBuf[0] = float32(previous * 0.03 * speakerPoveyWindow(0, window))
		for i := 1; i < window; i++ {
			current := float64(pcm[off+i]) - mean
			timeBuf[i] = float32((current - 0.97*previous) * speakerPoveyWindow(i, window))
			previous = current
		}
		for i := window; i < fft; i++ {
			timeBuf[i] = 0
		}
		rfftPower32(timeBuf, re, im, power)
		for mel := 0; mel < mels; mel++ {
			var energy float64
			for bin := 0; bin < fft/2; bin++ {
				energy += float64(power[bin]) * filters[mel*(fft/2)+bin]
			}
			if energy < 1e-10 {
				energy = 1e-10
			}
			out[frame*mels+mel] = float32(math.Log(energy))
		}
	}
	return out
}

func speakerFbankTestSignal(n int, amp, phase float64) []float32 {
	pcm := make([]float32, n)
	for i := range pcm {
		x := float64(i) / 16000
		pcm[i] = float32(amp * (0.6*math.Sin(2*math.Pi*220*x+phase) +
			0.25*math.Sin(2*math.Pi*880*x+0.5) +
			0.1*math.Sin(2*math.Pi*31*x)))
	}
	return pcm
}

func TestSpeakerFbankMatchesDenseReference(t *testing.T) {
	// Frequency sweep so every mel band sees energy.
	sweep := make([]float32, 16000)
	for i := range sweep {
		x := float64(i) / 16000
		freq := 40 + 7800*x*x
		sweep[i] = float32(0.5 * math.Sin(2*math.Pi*freq*x))
	}
	cases := []struct {
		name string
		pcm  []float32
	}{
		{"too-short", speakerFbankTestSignal(399, 0.3, 0)},
		{"single-frame-exact", speakerFbankTestSignal(400, 0.3, 0)},
		{"single-frame-trailing", speakerFbankTestSignal(559, 0.3, 0)},
		{"two-frames", speakerFbankTestSignal(560, 0.3, 0)},
		{"silence", make([]float32, 1600)},
		{"quiet", speakerFbankTestSignal(3200, 1e-4, 0.1)},
		{"loud", speakerFbankTestSignal(4000, 0.95, -0.3)},
		{"sweep", sweep},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SpeakerFbank(tc.pcm)
			want := speakerFbankDenseRef(tc.pcm)
			if len(got) != len(want) {
				t.Fatalf("len = %d, want %d", len(got), len(want))
			}
			for i := range got {
				if math.Float32bits(got[i]) != math.Float32bits(want[i]) {
					t.Fatalf("frame %d mel %d: got %v (%08x), want %v (%08x)",
						i/speakerFbankMels, i%speakerFbankMels,
						got[i], math.Float32bits(got[i]),
						want[i], math.Float32bits(want[i]))
				}
			}
		})
	}
	if got := SpeakerFbank(speakerFbankTestSignal(399, 0.3, 0)); got != nil {
		t.Fatalf("short input: got %v, want nil", got)
	}
}

// The cached window/mel tables are built once and the FFT scratch comes from a
// sync.Pool; concurrent calls must keep returning the same bits.
func TestSpeakerFbankStableAcrossConcurrentCalls(t *testing.T) {
	pcm := speakerFbankTestSignal(16000, 0.4, 0.2)
	want := SpeakerFbank(pcm)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				got := SpeakerFbank(pcm)
				if len(got) != len(want) {
					errs <- "len mismatch"
					return
				}
				for j := range got {
					if math.Float32bits(got[j]) != math.Float32bits(want[j]) {
						errs <- "bit mismatch"
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}
