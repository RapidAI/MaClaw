// corelib/audioconv/aac.go — ADTS AAC-LC to WAV converter (pure Go).
//
// Uses the pure Go AAC-LC decoder from github.com/unitedrhino/audio/aac.
// Handles ADTS-framed AAC-LC mono/stereo streams and normalizes the decoded
// PCM to 16kHz mono 16-bit WAV suitable for ASR.
package audioconv

import (
	"fmt"

	"github.com/unitedrhino/audio/aac"
)

const maxNativeAACDecodeSeconds = 10 * 60

var adtsSampleRates = [13]int{
	96000, 88200, 64000, 48000,
	44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000,
	7350,
}

type adtsFrameHeader struct {
	headerLen       int
	frameLen        int
	audioObjectType byte
	sampleRateIndex byte
	sampleRate      int
	channelConfig   byte
	rawDataBlocks   byte
}

func parseADTSHeader(data []byte) (adtsFrameHeader, error) {
	if len(data) < 7 {
		return adtsFrameHeader{}, fmt.Errorf("audioconv: truncated ADTS header")
	}
	if data[0] != 0xff || data[1]&0xf6 != 0xf0 {
		return adtsFrameHeader{}, fmt.Errorf("audioconv: invalid ADTS sync header")
	}
	protectionAbsent := data[1] & 0x01
	headerLen := 7
	if protectionAbsent == 0 {
		headerLen = 9
		if len(data) < headerLen {
			return adtsFrameHeader{}, fmt.Errorf("audioconv: truncated ADTS CRC header")
		}
	}

	profile := (data[2] >> 6) & 0x03
	srIdx := (data[2] >> 2) & 0x0f
	if int(srIdx) >= len(adtsSampleRates) {
		return adtsFrameHeader{}, fmt.Errorf("audioconv: unsupported ADTS sample rate index %d", srIdx)
	}
	chanCfg := ((data[2] & 0x01) << 2) | ((data[3] >> 6) & 0x03)
	frameLen := int(data[3]&0x03)<<11 | int(data[4])<<3 | int(data[5]>>5)
	if frameLen <= headerLen {
		return adtsFrameHeader{}, fmt.Errorf("audioconv: invalid ADTS frame length %d", frameLen)
	}
	if frameLen > len(data) {
		return adtsFrameHeader{}, fmt.Errorf("audioconv: truncated ADTS frame (need %d bytes, have %d)", frameLen, len(data))
	}

	return adtsFrameHeader{
		headerLen:       headerLen,
		frameLen:        frameLen,
		audioObjectType: profile + 1,
		sampleRateIndex: srIdx,
		sampleRate:      adtsSampleRates[srIdx],
		channelConfig:   chanCfg,
		rawDataBlocks:   data[6] & 0x03,
	}, nil
}

func buildADTSAudioSpecificConfig(h adtsFrameHeader) []byte {
	return []byte{
		(h.audioObjectType << 3) | (h.sampleRateIndex >> 1),
		((h.sampleRateIndex & 0x01) << 7) | (h.channelConfig << 3),
	}
}

// aacToWAV decodes ADTS AAC-LC audio data to 16kHz mono 16-bit WAV.
func aacToWAV(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("audioconv: empty aac data")
	}

	// Skip optional leading ID3v2 tag before the first ADTS frame.
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		if data[6]&0x80 == 0 && data[7]&0x80 == 0 && data[8]&0x80 == 0 && data[9]&0x80 == 0 {
			tagSize := int(data[6])<<21 | int(data[7])<<14 | int(data[8])<<7 | int(data[9])
			skip := 10 + tagSize
			if data[5]&0x10 != 0 { // ID3v2.4 footer flag
				skip += 10
			}
			if skip > 10 && skip < len(data) {
				data = data[skip:]
			}
		}
	}

	first, err := parseADTSHeader(data)
	if err != nil {
		return nil, err
	}
	if first.audioObjectType != 2 {
		return nil, fmt.Errorf("audioconv: unsupported AAC object type %d (only AAC-LC is supported)", first.audioObjectType)
	}
	if first.channelConfig != 1 && first.channelConfig != 2 {
		return nil, fmt.Errorf("audioconv: unsupported AAC channel configuration %d", first.channelConfig)
	}

	asc := buildADTSAudioSpecificConfig(first)
	dec, err := aac.NewDecoder(asc)
	if err != nil {
		return nil, fmt.Errorf("audioconv: aac decoder create failed: %w", err)
	}
	defer dec.Close()

	sampleRate := dec.SampleRate()
	channels := dec.Channels()
	frameBuf := make([]int16, dec.FrameSize()*channels)
	maxDecodedBytes := sampleRate * 2 * maxNativeAACDecodeSeconds

	var monoPCM []byte
	for offset := 0; offset < len(data); {
		h, err := parseADTSHeader(data[offset:])
		if err != nil {
			if offset == 0 {
				return nil, err
			}
			// Stop on trailing non-ADTS bytes / truncated tail after valid frames.
			break
		}
		if h.audioObjectType != first.audioObjectType || h.sampleRateIndex != first.sampleRateIndex || h.channelConfig != first.channelConfig {
			return nil, fmt.Errorf("audioconv: mid-stream ADTS configuration change is not supported")
		}
		if h.rawDataBlocks != 0 {
			return nil, fmt.Errorf("audioconv: multi-block ADTS frames are not supported")
		}

		au := data[offset+h.headerLen : offset+h.frameLen]
		offset += h.frameLen

		n, err := dec.Decode(au, frameBuf)
		if err != nil {
			return nil, fmt.Errorf("audioconv: aac decode failed: %w", err)
		}
		if n <= 0 {
			continue
		}

		monoPCM = appendMonoS16LE(monoPCM, frameBuf, n, channels)
		if len(monoPCM) > maxDecodedBytes {
			return nil, fmt.Errorf("audioconv: aac decoded PCM too large")
		}
	}

	if len(monoPCM) == 0 {
		return nil, fmt.Errorf("audioconv: aac decode produced empty PCM")
	}

	if sampleRate != TargetSampleRate {
		monoPCM = resampleS16(monoPCM, sampleRate, TargetSampleRate)
	}
	return pcmToWAV(monoPCM, TargetSampleRate, TargetChannels)
}
