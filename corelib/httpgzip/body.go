package httpgzip

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
	kgzip "github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// CompressPayloadIfWorthwhile compresses raw using encoding ("zstd", "br", or
// "gzip") when len(raw) >= minBytes and the compressed output is strictly
// smaller than raw. Otherwise it returns (raw, "").
func CompressPayloadIfWorthwhile(raw []byte, encoding string, minBytes int) ([]byte, string) {
	encoding = strings.ToLower(strings.TrimSpace(encoding))
	if minBytes <= 0 {
		minBytes = DefaultMinBytes
	}
	if len(raw) < minBytes {
		return raw, ""
	}
	var buf bytes.Buffer
	buf.Grow(min(len(raw)/2, DefaultLargeBytes))

	var cw compressingWriter
	switch encoding {
	case EncodingZstd:
		pool := &zstdFastWriterPool
		if len(raw) >= DefaultLargeBytes {
			pool = &zstdBetterWriterPool
		}
		if v := pool.Get(); v != nil {
			if zw, ok := v.(*zstd.Encoder); ok && zw != nil {
				cw = zw
				defer func() {
					cw.Reset(io.Discard)
					pool.Put(cw)
				}()
			}
		}
	case EncodingBr:
		pool := &brotliFastWriterPool
		if len(raw) >= DefaultLargeBytes {
			pool = &brotliBetterWriterPool
		}
		cw = pool.Get().(*brotli.Writer)
		defer func() {
			cw.Reset(io.Discard)
			pool.Put(cw)
		}()
	case EncodingGzip:
		cw = gzipWriterPool.Get().(*kgzip.Writer)
		defer func() {
			cw.Reset(io.Discard)
			gzipWriterPool.Put(cw)
		}()
	default:
		return raw, ""
	}
	if cw == nil {
		return raw, ""
	}
	cw.Reset(&buf)
	if _, err := cw.Write(raw); err != nil {
		return raw, ""
	}
	if err := cw.Close(); err != nil {
		return raw, ""
	}
	if buf.Len() >= len(raw) {
		return raw, ""
	}
	return buf.Bytes(), encoding
}

// DecompressPayloadWithLimit decodes wire bytes encoded with "zstd", "br", or
// "gzip", enforcing maxOutputBytes to guard against decompression bombs.
// Empty or "identity" encoding returns wire unchanged (still bounded by
// maxOutputBytes when > 0).
func DecompressPayloadWithLimit(wire []byte, encoding string, maxOutputBytes int64) ([]byte, error) {
	encoding = strings.ToLower(strings.TrimSpace(encoding))
	switch encoding {
	case "", "identity":
		if maxOutputBytes > 0 && int64(len(wire)) > maxOutputBytes {
			return nil, ErrDecompressedTooLarge
		}
		return wire, nil
	case EncodingZstd:
		dec := getZstdDecoder()
		if dec != nil {
			defer putZstdDecoder(dec)
			if err := dec.Reset(bytes.NewReader(wire)); err != nil {
				return nil, err
			}
			return readBounded(dec, maxOutputBytes)
		}
		dec, err := zstd.NewReader(bytes.NewReader(wire), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		defer dec.Close()
		return readBounded(dec, maxOutputBytes)
	case EncodingBr:
		return readBounded(brotli.NewReader(bytes.NewReader(wire)), maxOutputBytes)
	case EncodingGzip, "x-gzip":
		zr := gzipReaderPool.Get().(*kgzip.Reader)
		defer gzipReaderPool.Put(zr)
		if err := zr.Reset(bytes.NewReader(wire)); err != nil {
			return nil, err
		}
		defer func() { _ = zr.Close() }()
		return readBounded(zr, maxOutputBytes)
	default:
		return nil, fmt.Errorf("httpgzip: unsupported encoding %q", encoding)
	}
}

func readBounded(r io.Reader, maxOutputBytes int64) ([]byte, error) {
	if maxOutputBytes <= 0 {
		return io.ReadAll(r)
	}
	out, err := io.ReadAll(io.LimitReader(r, maxOutputBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > maxOutputBytes {
		return nil, ErrDecompressedTooLarge
	}
	return out, nil
}
