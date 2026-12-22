package tts

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/unitedrhino/audio/opus"
)

// EncodeWAVToOpus converts WAV audio data to OGG Opus format using the
// pure Go Opus encoder from github.com/unitedrhino/audio/opus.
// Zero external dependencies — no ffmpeg, no CGo, no libopus C library.
//
// The output is suitable for:
//   - Feishu: file_type=opus upload + msg_type=audio
//   - DingTalk: sampleAudio (ogg format)
//   - Telegram: sendVoice (OGG Opus)
func EncodeWAVToOpus(wavData []byte) ([]byte, error) {
	pcm, sampleRate, channels, err := parseWAVForOpus(wavData)
	if err != nil {
		return nil, fmt.Errorf("parse WAV: %w", err)
	}
	if channels != 1 && channels != 2 {
		return nil, fmt.Errorf("unsupported channel count for opus: %d", channels)
	}

	// unitedrhino/audio/opus encodes at 48kHz (CELT-only path); resample all
	// other input rates (including TTS 22050Hz / 24000Hz / 16000Hz) to 48kHz.
	if sampleRate != 48000 {
		pcm = resampleInt16Interleaved(pcm, channels, sampleRate, 48000)
		sampleRate = 48000
	}

	enc, err := opus.NewEncoder(opus.EncoderConfig{
		SampleRate:      sampleRate,
		Channels:        channels,
		Bitrate:         32000,
		FrameDurationMs: 20,
	})
	if err != nil {
		return nil, fmt.Errorf("opus encoder create failed: %w", err)
	}

	frameSamples := enc.SamplesPerFrame() // 960 at 48kHz
	frameLen := frameSamples * channels
	const maxPacketSize = 4000

	var opusPackets [][]byte
	var granulePos uint64
	outBuf := make([]byte, maxPacketSize) // reuse across frames

	for offset := 0; offset+frameLen <= len(pcm); offset += frameLen {
		n, err := enc.Encode(pcm[offset:offset+frameLen], outBuf)
		if err != nil {
			return nil, fmt.Errorf("opus encode failed at offset %d: %w", offset, err)
		}
		pkt := make([]byte, n)
		copy(pkt, outBuf[:n])
		opusPackets = append(opusPackets, pkt)
		granulePos += uint64(frameSamples)
	}

	if len(opusPackets) == 0 {
		return nil, fmt.Errorf("no audio frames to encode (input too short)")
	}

	return muxOggOpus(opusPackets, sampleRate, channels, enc.PreSkip(), granulePos)
}

// HasOpusEncoder always returns true — built-in pure Go encoder.
func HasOpusEncoder() bool { return true }

// ---------------------------------------------------------------------------
// WAV parsing
// ---------------------------------------------------------------------------

func parseWAVForOpus(data []byte) ([]int16, int, int, error) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, 0, 0, fmt.Errorf("not a valid WAV file")
	}
	pos := 12
	var audioFormat, sampleRate, channels, bitsPerSample int
	for pos+8 < len(data) {
		id := string(data[pos : pos+4])
		sz := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		if id == "fmt " && sz >= 16 && pos+24 <= len(data) {
			audioFormat = int(binary.LittleEndian.Uint16(data[pos+8 : pos+10]))
			channels = int(binary.LittleEndian.Uint16(data[pos+10 : pos+12]))
			sampleRate = int(binary.LittleEndian.Uint32(data[pos+12 : pos+16]))
			bitsPerSample = int(binary.LittleEndian.Uint16(data[pos+22 : pos+24]))
			pos += 8 + sz
			if sz%2 != 0 {
				pos++
			}
			continue
		}
		if id == "data" {
			if sampleRate <= 0 || channels <= 0 || bitsPerSample <= 0 {
				return nil, 0, 0, fmt.Errorf("WAV data chunk found before fmt chunk")
			}
			raw := data[pos+8:]
			if pos+8+sz <= len(data) {
				raw = data[pos+8 : pos+8+sz]
			}
			var pcm []int16
			switch bitsPerSample {
			case 16:
				if audioFormat != 1 {
					return nil, 0, 0, fmt.Errorf("unsupported 16-bit WAV format: %d", audioFormat)
				}
				n := len(raw) / 2
				pcm = make([]int16, n)
				for i := 0; i < n; i++ {
					pcm[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
				}
			case 32:
				n := len(raw) / 4
				pcm = make([]int16, n)
				switch audioFormat {
				case 1: // 32-bit integer PCM
					for i := 0; i < n; i++ {
						pcm[i] = int16(int32(binary.LittleEndian.Uint32(raw[i*4:])) >> 16)
					}
				case 3: // 32-bit IEEE float PCM
					for i := 0; i < n; i++ {
						f := math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
						v := int(math.Round(float64(f) * 32768.0))
						if v > 32767 {
							v = 32767
						} else if v < -32768 {
							v = -32768
						}
						pcm[i] = int16(v)
					}
				default:
					return nil, 0, 0, fmt.Errorf("unsupported 32-bit WAV format: %d", audioFormat)
				}
			default:
				return nil, 0, 0, fmt.Errorf("unsupported bits per sample: %d", bitsPerSample)
			}
			return pcm, sampleRate, channels, nil
		}
		pos += 8 + sz
		if sz%2 != 0 {
			pos++
		}
	}
	return nil, 0, 0, fmt.Errorf("WAV data chunk not found")
}

func resampleInt16Interleaved(in []int16, channels, srcRate, dstRate int) []int16 {
	if srcRate == dstRate || channels <= 0 || len(in) == 0 {
		return in
	}
	inFrames := len(in) / channels
	ratio := float64(srcRate) / float64(dstRate)
	outFrames := int(float64(inFrames) / ratio)
	out := make([]int16, outFrames*channels)
	for i := 0; i < outFrames; i++ {
		srcPos := float64(i) * ratio
		idx := int(srcPos)
		frac := srcPos - float64(idx)
		for ch := 0; ch < channels; ch++ {
			var v float64
			if idx+1 < inFrames {
				s0 := float64(in[idx*channels+ch])
				s1 := float64(in[(idx+1)*channels+ch])
				v = s0*(1-frac) + s1*frac
			} else if idx < inFrames {
				v = float64(in[idx*channels+ch])
			}
			out[i*channels+ch] = int16(math.Round(v))
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// OGG container muxer (RFC 3533 + RFC 7845)
// ---------------------------------------------------------------------------

func muxOggOpus(packets [][]byte, sampleRate, channels, preSkip int, totalGranule uint64) ([]byte, error) {
	var buf bytes.Buffer
	serialNo := uint32(0x4F505553)
	var pageSeq uint32

	writeOggPage(&buf, serialNo, pageSeq, 0, 0x02, [][]byte{buildOpusHead(channels, sampleRate, preSkip)})
	pageSeq++
	writeOggPage(&buf, serialNo, pageSeq, 0, 0x00, [][]byte{buildOpusTags()})
	pageSeq++

	var pagePkts [][]byte
	var pageSize int
	var granule uint64
	frameSamples := uint64(sampleRate * 20 / 1000)

	for i, pkt := range packets {
		granule += frameSamples
		pagePkts = append(pagePkts, pkt)
		pageSize += len(pkt)
		isLast := i == len(packets)-1
		if pageSize >= 3000 || isLast {
			flags := byte(0x00)
			if isLast {
				flags = 0x04
				granule = totalGranule
			}
			writeOggPage(&buf, serialNo, pageSeq, granule, flags, pagePkts)
			pageSeq++
			pagePkts = nil
			pageSize = 0
		}
	}
	return buf.Bytes(), nil
}

func buildOpusHead(ch, sr, preSkip int) []byte {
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

func buildOpusTags() []byte {
	var b bytes.Buffer
	b.WriteString("OpusTags")
	v := "MacLaw TTS"
	binary.Write(&b, binary.LittleEndian, uint32(len(v)))
	b.WriteString(v)
	binary.Write(&b, binary.LittleEndian, uint32(0))
	return b.Bytes()
}

func writeOggPage(buf *bytes.Buffer, serial, seq uint32, granule uint64, flags byte, segs [][]byte) {
	var segTable []byte
	for _, s := range segs {
		r := len(s)
		for r >= 255 { segTable = append(segTable, 255); r -= 255 }
		segTable = append(segTable, byte(r))
	}
	var hdr bytes.Buffer
	hdr.WriteString("OggS")
	hdr.WriteByte(0)
	hdr.WriteByte(flags)
	binary.Write(&hdr, binary.LittleEndian, granule)
	binary.Write(&hdr, binary.LittleEndian, serial)
	binary.Write(&hdr, binary.LittleEndian, seq)
	binary.Write(&hdr, binary.LittleEndian, uint32(0))
	hdr.WriteByte(byte(len(segTable)))
	hdr.Write(segTable)
	var payload bytes.Buffer
	for _, s := range segs { payload.Write(s) }
	page := append(hdr.Bytes(), payload.Bytes()...)
	binary.LittleEndian.PutUint32(page[22:26], crc32OGG(page))
	buf.Write(page)
}

func crc32OGG(data []byte) uint32 {
	var crc uint32
	for _, b := range data { crc = (crc << 8) ^ oggCRCTable[(crc>>24)^uint32(b)] }
	return crc
}

var oggCRCTable [256]uint32

func init() {
	for i := 0; i < 256; i++ {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if r&0x80000000 != 0 { r = (r << 1) ^ 0x04C11DB7 } else { r <<= 1 }
		}
		oggCRCTable[i] = r
	}
}
