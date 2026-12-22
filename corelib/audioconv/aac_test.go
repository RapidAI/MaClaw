package audioconv

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/unitedrhino/audio/aac"
)

func TestToWAVDecodesADTSAACRoundTrip(t *testing.T) {
	const (
		sampleRate = 48000
		channels   = 1
		srIdx      = 3 // 48000 Hz in MPEG-4 Audio frequency table
		samples    = sampleRate / 2
	)

	enc, err := aac.NewEncoder(aac.EncoderConfig{
		SampleRate: sampleRate,
		Channels:   channels,
		Bitrate:    64000,
	})
	if err != nil {
		t.Fatalf("aac.NewEncoder: %v", err)
	}

	pcm := make([]int16, samples*channels)
	for i := 0; i < samples; i++ {
		tSec := float64(i) / float64(sampleRate)
		pcm[i] = int16(16000.0 * math.Sin(2*math.Pi*440.0*tSec))
	}

	var adts bytes.Buffer
	emit := func(f aac.Frame) error {
		adts.Write(wrapADTSFrame(f.Data, srIdx, channels))
		return nil
	}
	if err := enc.Encode(pcm, emit); err != nil {
		t.Fatalf("aac encode: %v", err)
	}
	if _, err := enc.Finish(emit); err != nil {
		t.Fatalf("aac finish: %v", err)
	}

	wav, err := ToWAV(adts.Bytes(), FormatAAC)
	if err != nil {
		t.Fatalf("ToWAV(FormatAAC): %v", err)
	}
	if !bytes.HasPrefix(wav, []byte("RIFF")) || string(wav[8:12]) != "WAVE" {
		t.Fatalf("not valid WAV output")
	}
	gotCh, gotSR, gotBits, err := parseFmtChunk(wav)
	if err != nil {
		t.Fatalf("parseFmtChunk: %v", err)
	}
	if gotCh != TargetChannels || gotSR != TargetSampleRate || gotBits != TargetBitsPerSamp {
		t.Fatalf("wav format = %dch/%dHz/%dbit, want %d/%d/%d", gotCh, gotSR, gotBits, TargetChannels, TargetSampleRate, TargetBitsPerSamp)
	}
	decodedPCM, err := extractWAVData(wav)
	if err != nil {
		t.Fatalf("extractWAVData: %v", err)
	}
	if len(decodedPCM) < 12000 {
		t.Fatalf("decoded PCM too short: %d bytes", len(decodedPCM))
	}
	var sumSq float64
	n := len(decodedPCM) / 2
	for i := 0; i < n; i++ {
		s := float64(readS16LE(decodedPCM, i))
		sumSq += s * s
	}
	rms := math.Sqrt(sumSq / float64(n))
	if rms < 500 {
		t.Fatalf("decoded PCM RMS too low (near silence): %.1f", rms)
	}
}

func TestToWAVRejectsInvalidADTSAAC(t *testing.T) {
	_, err := ToWAV([]byte("not-adts"), FormatAAC)
	if err == nil || !strings.Contains(err.Error(), "ADTS") {
		t.Fatalf("invalid aac err = %v", err)
	}
}

func wrapADTSFrame(au []byte, srIdx, channels byte) []byte {
	const profile = 1 // AAC-LC (audioObjectType - 1)
	frameLen := len(au) + 7
	hdr := [7]byte{
		0xff,
		0xf1, // MPEG-4, layer 0, protection_absent=1
		(profile << 6) | ((srIdx & 0x0f) << 2) | ((channels >> 2) & 0x01),
		((channels & 0x03) << 6) | byte((frameLen>>11)&0x03),
		byte((frameLen >> 3) & 0xff),
		byte(((frameLen & 0x07) << 5) | 0x1f),
		0xfc, // buffer fullness=0x7ff, 1 raw_data_block
	}
	out := make([]byte, frameLen)
	copy(out[:7], hdr[:])
	copy(out[7:], au)
	return out
}
