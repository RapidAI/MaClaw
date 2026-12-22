package audioconv

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/unitedrhino/audio/aac"
)

func TestToWAVDecodesM4ARoundTrip(t *testing.T) {
	const (
		sampleRate = 48000
		channels   = 1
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
	asc := enc.AudioSpecificConfig()

	pcm := make([]int16, samples*channels)
	for i := 0; i < samples; i++ {
		tSec := float64(i) / float64(sampleRate)
		pcm[i] = int16(16000.0 * math.Sin(2*math.Pi*440.0*tSec))
	}

	var aus [][]byte
	emit := func(f aac.Frame) error {
		cp := make([]byte, len(f.Data))
		copy(cp, f.Data)
		aus = append(aus, cp)
		return nil
	}
	if err := enc.Encode(pcm, emit); err != nil {
		t.Fatalf("aac encode: %v", err)
	}
	if _, err := enc.Finish(emit); err != nil {
		t.Fatalf("aac finish: %v", err)
	}

	m4a := buildTestM4A(asc, aus)
	wav, err := ToWAV(m4a, FormatM4A)
	if err != nil {
		t.Fatalf("ToWAV(FormatM4A): %v", err)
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

func TestToWAVRejectsInvalidM4A(t *testing.T) {
	_, err := ToWAV([]byte("not-a-valid-m4a"), FormatM4A)
	if err == nil || !strings.Contains(err.Error(), "MP4") {
		t.Fatalf("invalid m4a err = %v", err)
	}
}

func makeMP4Box(typ string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], typ)
	copy(out[8:], payload)
	return out
}

func buildTestESDS(asc []byte) []byte {
	dsi := append([]byte{0x05, byte(len(asc))}, asc...)
	decCfgHeader := make([]byte, 13)
	decCfgHeader[0] = 0x40 // MPEG-4 Audio
	decCfgHeader[1] = 0x15 // audio stream
	decCfg := append([]byte{0x04, byte(len(decCfgHeader) + len(dsi))}, decCfgHeader...)
	decCfg = append(decCfg, dsi...)
	es := append([]byte{0x03, byte(3 + len(decCfg)), 0x00, 0x01, 0x00}, decCfg...)
	full := make([]byte, 4+len(es)) // version/flags = 0
	copy(full[4:], es)
	return makeMP4Box("esds", full)
}

func buildTestM4A(asc []byte, aus [][]byte) []byte {
	ftyp := makeMP4Box("ftyp", []byte("M4A \x00\x00\x00\x00M4A isom"))
	var mdatPayload []byte
	sizes := make([]byte, 12+len(aus)*4)
	for i, au := range aus {
		binary.BigEndian.PutUint32(sizes[12+i*4:16+i*4], uint32(len(au)))
		mdatPayload = append(mdatPayload, au...)
	}
	binary.BigEndian.PutUint32(sizes[8:12], uint32(len(aus)))

	chunkOffset := uint32(len(ftyp) + 8) // ftyp + mdat header
	stcoPayload := make([]byte, 12)
	binary.BigEndian.PutUint32(stcoPayload[4:8], 1)
	binary.BigEndian.PutUint32(stcoPayload[8:12], chunkOffset)

	stscPayload := make([]byte, 20)
	binary.BigEndian.PutUint32(stscPayload[4:8], 1)
	binary.BigEndian.PutUint32(stscPayload[8:12], 1)
	binary.BigEndian.PutUint32(stscPayload[12:16], uint32(len(aus)))
	binary.BigEndian.PutUint32(stscPayload[16:20], 1)

	mp4aPayload := make([]byte, 28)
	mp4aPayload = append(mp4aPayload, buildTestESDS(asc)...)
	mp4a := makeMP4Box("mp4a", mp4aPayload)

	stsdPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(stsdPayload[4:8], 1)
	stsdPayload = append(stsdPayload, mp4a...)

	var stblPayload []byte
	stblPayload = append(stblPayload, makeMP4Box("stsd", stsdPayload)...)
	stblPayload = append(stblPayload, makeMP4Box("stsz", sizes)...)
	stblPayload = append(stblPayload, makeMP4Box("stsc", stscPayload)...)
	stblPayload = append(stblPayload, makeMP4Box("stco", stcoPayload)...)

	minf := makeMP4Box("minf", makeMP4Box("stbl", stblPayload))
	hdlrPayload := make([]byte, 12)
	copy(hdlrPayload[8:12], "soun")
	var mdiaPayload []byte
	mdiaPayload = append(mdiaPayload, makeMP4Box("hdlr", hdlrPayload)...)
	mdiaPayload = append(mdiaPayload, minf...)
	trak := makeMP4Box("trak", makeMP4Box("mdia", mdiaPayload))
	moov := makeMP4Box("moov", trak)

	var out []byte
	out = append(out, ftyp...)
	out = append(out, makeMP4Box("mdat", mdatPayload)...)
	out = append(out, moov...)
	return out
}
