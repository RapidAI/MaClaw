package httpgzip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// zstdDictMagic is the little-endian magic number of a trained Zstd dictionary
// (RFC 8878 §5). Inputs without this magic are treated as raw content dicts.
const zstdDictMagic uint32 = 0xEC30A437

// ErrDecompressedTooLarge is returned when a decompressed payload exceeds the
// caller-supplied safety ceiling.
var ErrDecompressedTooLarge = errors.New("httpgzip: decompressed payload exceeds limit")

// DictCodec compresses and decompresses repetitive small payloads (such as
// JSON API envelopes, HA ops, or task lists) using a shared Zstd dictionary.
// It accepts both trained Zstd dictionaries (RFC 8878) and raw content dicts.
// Encoders and decoders are pooled safely for concurrent use.
type DictCodec struct {
	dict    []byte
	raw     bool
	dictID  uint32
	level   zstd.EncoderLevel
	encPool sync.Pool
	decPool sync.Pool
}

func (c *DictCodec) newEncoder() (*zstd.Encoder, error) {
	var opt zstd.EOption
	if c.raw {
		opt = zstd.WithEncoderDictRaw(c.dictID, c.dict)
	} else {
		opt = zstd.WithEncoderDict(c.dict)
	}
	return zstd.NewWriter(nil,
		opt,
		zstd.WithEncoderLevel(c.level),
		zstd.WithEncoderConcurrency(1),
	)
}

func (c *DictCodec) newDecoder() (*zstd.Decoder, error) {
	var opt zstd.DOption
	if c.raw {
		opt = zstd.WithDecoderDictRaw(c.dictID, c.dict)
	} else {
		opt = zstd.WithDecoderDicts(c.dict)
	}
	return zstd.NewReader(nil,
		opt,
		zstd.WithDecoderConcurrency(1),
	)
}

// NewDictCodec builds a pooled Zstd dictionary codec at the given encoder level
// (defaults to zstd.SpeedBetterCompression when level is zero).
func NewDictCodec(dict []byte, level zstd.EncoderLevel) (*DictCodec, error) {
	if len(dict) == 0 {
		return nil, errors.New("httpgzip: dictionary must not be empty")
	}
	if level == 0 {
		level = zstd.SpeedBetterCompression
	}
	dictCopy := append([]byte(nil), dict...)
	isTrained := len(dictCopy) >= 4 && binary.LittleEndian.Uint32(dictCopy[:4]) == zstdDictMagic
	c := &DictCodec{
		dict:   dictCopy,
		raw:    !isTrained,
		dictID: 1,
		level:  level,
	}
	c.encPool = sync.Pool{
		New: func() any {
			enc, err := c.newEncoder()
			if err != nil {
				return nil
			}
			return enc
		},
	}
	c.decPool = sync.Pool{
		New: func() any {
			dec, err := c.newDecoder()
			if err != nil {
				return nil
			}
			return dec
		},
	}
	// Fail fast if the dictionary or level is invalid.
	enc, err := c.newEncoder()
	if err != nil {
		return nil, fmt.Errorf("httpgzip: create zstd dict encoder: %w", err)
	}
	c.encPool.Put(enc)
	dec, err := c.newDecoder()
	if err != nil {
		return nil, fmt.Errorf("httpgzip: create zstd dict decoder: %w", err)
	}
	c.decPool.Put(dec)
	return c, nil
}

// Encode compresses src using the shared dictionary.
func (c *DictCodec) Encode(src []byte) ([]byte, error) {
	if c == nil {
		return nil, errors.New("httpgzip: nil DictCodec")
	}
	v := c.encPool.Get()
	enc, ok := v.(*zstd.Encoder)
	if !ok || enc == nil {
		var err error
		enc, err = c.newEncoder()
		if err != nil {
			return nil, err
		}
	}
	defer c.encPool.Put(enc)
	return enc.EncodeAll(src, make([]byte, 0, min(len(src)/2+16, DefaultLargeBytes))), nil
}

// Decode decompresses src using the shared dictionary, rejecting outputs larger
// than maxOutputBytes when maxOutputBytes > 0.
func (c *DictCodec) Decode(src []byte, maxOutputBytes int64) ([]byte, error) {
	if c == nil {
		return nil, errors.New("httpgzip: nil DictCodec")
	}
	v := c.decPool.Get()
	dec, ok := v.(*zstd.Decoder)
	if !ok || dec == nil {
		var err error
		dec, err = c.newDecoder()
		if err != nil {
			return nil, err
		}
	}
	defer func() {
		_ = dec.Reset(nil)
		c.decPool.Put(dec)
	}()

	if err := dec.Reset(bytes.NewReader(src)); err != nil {
		return nil, err
	}
	return readBounded(dec, maxOutputBytes)
}
