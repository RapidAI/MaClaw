package hubbus

import (
	"bytes"
	"io"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const zstdCompressThreshold = 1024 // bytes

var (
	zstdEncOnce sync.Once
	zstdEnc     *zstd.Encoder
)

func getZstdEncoder() *zstd.Encoder {
	zstdEncOnce.Do(func() {
		zstdEnc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	})
	return zstdEnc
}

// MaybeCompressZstd compresses data when it exceeds 1 KiB and compression saves bytes.
func MaybeCompressZstd(data []byte) ([]byte, bool) {
	if len(data) < zstdCompressThreshold {
		return data, false
	}
	enc := getZstdEncoder()
	if enc == nil {
		return data, false
	}
	compressed := enc.EncodeAll(data, make([]byte, 0, len(data)/2))
	if len(compressed) >= len(data) {
		return data, false
	}
	return compressed, true
}

// DecompressZstdReader wraps r in a bounded zstd decoder reader.
func DecompressZstdReader(r io.Reader) (io.Reader, error) {
	zr, err := zstd.NewReader(r, zstd.WithDecoderMaxMemory(MaxBatchRequestBytes*2))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, MaxBatchRequestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(out) > MaxBatchRequestBytes {
		return nil, NewBusError(ErrCodePayloadTooLarge, "decompressed zstd payload exceeds batch limit")
	}
	return bytes.NewReader(out), nil
}
