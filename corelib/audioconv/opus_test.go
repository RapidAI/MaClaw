package audioconv

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/unitedrhino/audio/opus"
)

func TestToWAVDecodesOpusRoundTrip(t *testing.T) {
	const (
		sampleRate = 48000
		channels   = 1
		frameMs    = 20
		frames     = 25 // 0.5s
	)

	enc, err := opus.NewEncoder(opus.EncoderConfig{
		SampleRate:      sampleRate,
		Channels:        channels,
		Bitrate:         32000,
		FrameDurationMs: frameMs,
	})
	if err != nil {
		t.Fatalf("opus.NewEncoder: %v", err)
	}

	frameSamples := enc.SamplesPerFrame()
	pcm := make([]int16, frameSamples*channels)
	outBuf := make([]byte, 4000)

	var ogg bytes.Buffer
	ogg.Write(testOggPage(0, buildTestOpusHead(channels, sampleRate, enc.PreSkip())))
	ogg.Write(testOggPage(1, []byte("OpusTags\x00\x00\x00\x00\x00\x00\x00\x00")))

	seq := uint32(2)
	for f := 0; f < frames; f++ {
		for i := 0; i < frameSamples; i++ {
			sampleIdx := f*frameSamples + i
			tSec := float64(sampleIdx) / float64(sampleRate)
			pcm[i] = int16(16000.0 * math.Sin(2*math.Pi*440.0*tSec))
		}
		n, err := enc.Encode(pcm, outBuf)
		if err != nil {
			t.Fatalf("encode frame %d: %v", f, err)
		}
		pkt := make([]byte, n)
		copy(pkt, outBuf[:n])
		ogg.Write(testOggPage(seq, pkt))
		seq++
	}

	wav, err := ToWAV(ogg.Bytes(), FormatOGG)
	if err != nil {
		t.Fatalf("ToWAV(FormatOGG): %v", err)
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
	// Expect roughly 0.5s at 16kHz mono 16-bit = 16000 bytes.
	if len(decodedPCM) < 12000 {
		t.Fatalf("decoded PCM too short: %d bytes", len(decodedPCM))
	}
	// Confirm decoded signal is non-silent (RMS energy > 500).
	var sumSq float64
	samples := len(decodedPCM) / 2
	for i := 0; i < samples; i++ {
		s := float64(readS16LE(decodedPCM, i))
		sumSq += s * s
	}
	rms := math.Sqrt(sumSq / float64(samples))
	if rms < 500 {
		t.Fatalf("decoded PCM RMS too low (near silence): %.1f", rms)
	}
}

func buildTestOpusHead(ch, sr, preSkip int) []byte {
	var b bytes.Buffer
	b.WriteString("OpusHead")
	b.WriteByte(1)
	b.WriteByte(byte(ch))
	binary.Write(&b, binary.LittleEndian, uint16(preSkip))
	binary.Write(&b, binary.LittleEndian, uint32(sr))
	binary.Write(&b, binary.LittleEndian, int16(0))
	b.WriteByte(0)
	return b.Bytes()
}
