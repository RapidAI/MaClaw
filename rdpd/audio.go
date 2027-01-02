package rdpd

import "encoding/binary"

// OpusSubscriber is optionally implemented by AudioBackend implementations
// that can stream real-time 20ms MRDP/3 AudioOpus frames directly without polling.
type OpusSubscriber interface {
	SubscribeOpus() (<-chan []byte, func())
}

// AudioChunk is an immutable captured PCM/WAV audio segment.
type AudioChunk struct {
	Seq        uint64
	SampleRate int
	Channels   int
	WAV        []byte
}

// AudioBackend supplies the latest captured audio chunk for a display.
type AudioBackend interface {
	LatestAudio() *AudioChunk
	Close() error
}

// EncodeWAVPCM16 wraps raw little-endian 16-bit PCM samples in a standard
// 44-byte RIFF/WAVE header so browsers can play chunks directly via <audio>
// or AudioContext.decodeAudioData with zero external codecs.
func EncodeWAVPCM16(pcm []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if channels <= 0 {
		channels = 1
	}
	bitsPerSample := 16
	byteRate := sampleRate * channels * (bitsPerSample / 8)
	blockAlign := channels * (bitsPerSample / 8)
	dataLen := len(pcm)

	buf := make([]byte, 44+dataLen)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataLen))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(buf[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(buf[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[34:36], uint16(bitsPerSample))
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataLen))
	copy(buf[44:], pcm)
	return buf
}
