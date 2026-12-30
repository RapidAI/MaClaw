package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	wireMagic0 byte = 'M'
	wireMagic1 byte = 'C'
	// WireProtocolVersion is protocol v3 (column-named typed binary RowFrame).
	WireProtocolVersion byte = 3

	flagCompressedZstd byte = 1 << 0

	// MaxBatchDecodeBytes guards against memory exhaustion from hostile frames.
	MaxBatchDecodeBytes = 64 << 20
	// LargeColumnOffloadThreshold is the default threshold above which a TEXT/BLOB
	// column is offloaded into BlobStore and carried as a 32-byte TagBlobRef.
	LargeColumnOffloadThreshold = 64 << 10
)

// OpKind describes the row-level mutation kind carried by a RowFrame.
type OpKind uint8

const (
	OpUpsert OpKind = 1
	OpDelete OpKind = 2
	OpDelta  OpKind = 3
)

// ColTag identifies the exact SQLite storage class inside a RowFrame.
type ColTag uint8

const (
	TagNull    ColTag = 0
	TagInt64   ColTag = 1
	TagFloat64 ColTag = 2
	TagText    ColTag = 3
	TagBlob    ColTag = 4
	// TagBlobRef carries a 32-byte SHA-256 reference to an offloaded BlobStore
	// object along with a 1-byte original storage class (TagText or TagBlob).
	TagBlobRef ColTag = 5
)

// ColumnValue is a strongly-typed column entry inside a RowFrame.
type ColumnValue struct {
	Name        string
	Tag         ColTag
	Int64       int64
	Float64     float64
	Text        string
	Blob        []byte
	BlobRefOrig ColTag // TagText or TagBlob when Tag == TagBlobRef
}

// ColumnValueFromAny converts a database/sql scanned value into a typed ColumnValue.
func ColumnValueFromAny(name string, v any) (ColumnValue, error) {
	switch x := v.(type) {
	case nil:
		return ColumnValue{Name: name, Tag: TagNull}, nil
	case int:
		return ColumnValue{Name: name, Tag: TagInt64, Int64: int64(x)}, nil
	case int32:
		return ColumnValue{Name: name, Tag: TagInt64, Int64: int64(x)}, nil
	case int64:
		return ColumnValue{Name: name, Tag: TagInt64, Int64: x}, nil
	case float32:
		return ColumnValue{Name: name, Tag: TagFloat64, Float64: float64(x)}, nil
	case float64:
		return ColumnValue{Name: name, Tag: TagFloat64, Float64: x}, nil
	case bool:
		var iv int64
		if x {
			iv = 1
		}
		return ColumnValue{Name: name, Tag: TagInt64, Int64: iv}, nil
	case string:
		return ColumnValue{Name: name, Tag: TagText, Text: x}, nil
	case time.Time:
		return ColumnValue{Name: name, Tag: TagText, Text: x.UTC().Format(time.RFC3339Nano)}, nil
	case []byte:
		cp := make([]byte, len(x))
		copy(cp, x)
		return ColumnValue{Name: name, Tag: TagBlob, Blob: cp}, nil
	default:
		return ColumnValue{}, fmt.Errorf("unsupported column %q value type %T", name, v)
	}
}

// ToSQLArg returns a database/sql-compatible argument for this ColumnValue.
func (cv ColumnValue) ToSQLArg() any {
	switch cv.Tag {
	case TagNull:
		return nil
	case TagInt64:
		return cv.Int64
	case TagFloat64:
		return cv.Float64
	case TagText:
		return cv.Text
	case TagBlob:
		return cv.Blob
	default:
		return nil
	}
}

// RowFrame is one self-describing, column-named binary row mutation.
// Zero JSON is used in storage or wire framing.
type RowFrame struct {
	DBID        string
	Plane       string // "global" | "shard"
	ShardID     string
	Table       string
	SyncKey     string // SQLite quote()-encoded canonical key
	Op          OpKind
	OpUID       [16]byte // globally unique op id for Delta/AppendOnly/L3 idempotency
	TxGroupID   int64    // groups multi-table rows from one atomic business tx
	HLC         HLC
	Columns     []ColumnValue
	LocalSeq    int64 // optional source log seq for cursor advancement
}

// RowHash computes a deterministic 32-byte SHA-256 over the frame's op and columns
// (sorted by column name so column order differences don't perturb the digest).
func (f *RowFrame) RowHash() [32]byte {
	h := sha256.New()
	var buf [8]byte
	h.Write([]byte(f.DBID))
	h.Write([]byte{0})
	h.Write([]byte(f.Table))
	h.Write([]byte{0})
	h.Write([]byte(f.SyncKey))
	h.Write([]byte{0, byte(f.Op)})

	cols := make([]ColumnValue, len(f.Columns))
	copy(cols, f.Columns)
	sort.Slice(cols, func(i, j int) bool { return cols[i].Name < cols[j].Name })
	for _, c := range cols {
		h.Write([]byte(c.Name))
		h.Write([]byte{0, byte(c.Tag)})
		switch c.Tag {
		case TagInt64:
			binary.LittleEndian.PutUint64(buf[:], uint64(c.Int64))
			h.Write(buf[:])
		case TagFloat64:
			binary.LittleEndian.PutUint64(buf[:], math.Float64bits(c.Float64))
			h.Write(buf[:])
		case TagText:
			binary.LittleEndian.PutUint64(buf[:], uint64(len(c.Text)))
			h.Write(buf[:])
			h.Write([]byte(c.Text))
		case TagBlob:
			binary.LittleEndian.PutUint64(buf[:], uint64(len(c.Blob)))
			h.Write(buf[:])
			h.Write(c.Blob)
		case TagBlobRef:
			h.Write([]byte{byte(c.BlobRefOrig)})
			h.Write(c.Blob)
		}
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// BatchWireFrame carries a batch of RowFrames with an interned string dictionary
// for compact binary transmission and rolling-upgrade forward/backward safety.
type BatchWireFrame struct {
	SourceNodeID    string
	DBIncarnationID int64
	MaxSeq          int64
	MinSeq          int64
	HasMore         bool
	Frames          []RowFrame
}

var (
	zstdEncOnce sync.Once
	zstdEnc     *zstd.Encoder
	zstdDecOnce sync.Once
	zstdDec     *zstd.Decoder
)

func getZstdEncoder() *zstd.Encoder {
	zstdEncOnce.Do(func() {
		zstdEnc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	})
	return zstdEnc
}

func getZstdDecoder() *zstd.Decoder {
	zstdDecOnce.Do(func() {
		zstdDec, _ = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(MaxBatchDecodeBytes))
	})
	return zstdDec
}

// EncodeFrame encodes a single RowFrame into a compact binary BLOB (no compression header)
// suitable for SQLite BLOB storage (cluster_change_log / cluster_pending_fk_queue / cluster_apply_dlq).
func EncodeFrame(f *RowFrame) ([]byte, error) {
	if f == nil {
		return nil, errors.New("nil row frame")
	}
	return EncodeBatch(&BatchWireFrame{Frames: []RowFrame{*f}}, false)
}

// DecodeFrame decodes a single RowFrame stored via EncodeFrame.
func DecodeFrame(data []byte) (*RowFrame, error) {
	b, err := DecodeBatch(data)
	if err != nil {
		return nil, err
	}
	if len(b.Frames) != 1 {
		return nil, fmt.Errorf("expected 1 frame in blob, got %d", len(b.Frames))
	}
	return &b.Frames[0], nil
}

// EncodeBatch serializes a BatchWireFrame into binary wire format with optional zstd compression.
func EncodeBatch(batch *BatchWireFrame, compress bool) ([]byte, error) {
	if batch == nil {
		return nil, errors.New("nil batch")
	}
	// Build interned string dictionary for DBIDs, planes, shards, tables, nodeIDs, column names.
	dictIdx := make(map[string]uint32, 64)
	dictList := make([]string, 0, 64)
	intern := func(s string) uint32 {
		if id, ok := dictIdx[s]; ok {
			return id
		}
		id := uint32(len(dictList))
		dictIdx[s] = id
		dictList = append(dictList, s)
		return id
	}
	intern(batch.SourceNodeID)
	for i := range batch.Frames {
		fr := &batch.Frames[i]
		intern(fr.DBID)
		intern(fr.Plane)
		intern(fr.ShardID)
		intern(fr.Table)
		intern(fr.HLC.NodeID)
		for _, col := range fr.Columns {
			intern(col.Name)
		}
	}

	var payload bytes.Buffer
	writeUvarint(&payload, uint64(len(dictList)))
	for _, s := range dictList {
		writeString(&payload, s)
	}

	writeUvarint(&payload, uint64(intern(batch.SourceNodeID)))
	writeVarint(&payload, batch.DBIncarnationID)
	writeVarint(&payload, batch.MaxSeq)
	writeVarint(&payload, batch.MinSeq)
	if batch.HasMore {
		payload.WriteByte(1)
	} else {
		payload.WriteByte(0)
	}

	writeUvarint(&payload, uint64(len(batch.Frames)))
	for i := range batch.Frames {
		fr := &batch.Frames[i]
		writeUvarint(&payload, uint64(intern(fr.DBID)))
		writeUvarint(&payload, uint64(intern(fr.Plane)))
		writeUvarint(&payload, uint64(intern(fr.ShardID)))
		writeUvarint(&payload, uint64(intern(fr.Table)))
		writeString(&payload, fr.SyncKey)
		payload.WriteByte(byte(fr.Op))
		payload.Write(fr.OpUID[:])
		writeVarint(&payload, fr.TxGroupID)
		writeVarint(&payload, fr.HLC.WallMs)
		writeVarint(&payload, int64(fr.HLC.Logical))
		writeUvarint(&payload, uint64(intern(fr.HLC.NodeID)))
		writeVarint(&payload, fr.LocalSeq)

		writeUvarint(&payload, uint64(len(fr.Columns)))
		for _, col := range fr.Columns {
			writeUvarint(&payload, uint64(intern(col.Name)))
			payload.WriteByte(byte(col.Tag))
			switch col.Tag {
			case TagNull:
			case TagInt64:
				writeVarint(&payload, col.Int64)
			case TagFloat64:
				var fb [8]byte
				binary.LittleEndian.PutUint64(fb[:], math.Float64bits(col.Float64))
				payload.Write(fb[:])
			case TagText:
				writeString(&payload, col.Text)
			case TagBlob:
				writeBytes(&payload, col.Blob)
			case TagBlobRef:
				if len(col.Blob) != 32 {
					return nil, fmt.Errorf("blob ref for column %q must be 32 bytes, got %d", col.Name, len(col.Blob))
				}
				if col.BlobRefOrig != TagText && col.BlobRefOrig != TagBlob {
					return nil, fmt.Errorf("blob ref for column %q has invalid orig tag %d", col.Name, col.BlobRefOrig)
				}
				payload.WriteByte(byte(col.BlobRefOrig))
				payload.Write(col.Blob)
			default:
				return nil, fmt.Errorf("unknown column tag %d", col.Tag)
			}
		}
	}

	raw := payload.Bytes()
	var flags byte
	body := raw
	if compress && len(raw) >= 256 {
		if enc := getZstdEncoder(); enc != nil {
			compressed := enc.EncodeAll(raw, make([]byte, 0, len(raw)/2))
			if len(compressed) < len(raw) {
				flags |= flagCompressedZstd
				body = compressed
			}
		}
	}

	out := make([]byte, 4+len(body))
	out[0] = wireMagic0
	out[1] = wireMagic1
	out[2] = WireProtocolVersion
	out[3] = flags
	copy(out[4:], body)
	return out, nil
}

// DecodeBatch decodes a binary BatchWireFrame produced by EncodeBatch.
func DecodeBatch(data []byte) (*BatchWireFrame, error) {
	if len(data) < 4 {
		return nil, errors.New("wire batch too short")
	}
	if data[0] != wireMagic0 || data[1] != wireMagic1 {
		return nil, errors.New("invalid wire batch magic")
	}
	if data[2] != WireProtocolVersion {
		return nil, fmt.Errorf("unsupported wire protocol version %d", data[2])
	}
	flags := data[3]
	if flags&^flagCompressedZstd != 0 {
		return nil, fmt.Errorf("unsupported wire batch flags 0x%02x", flags)
	}
	body := data[4:]
	if flags&flagCompressedZstd != 0 {
		dec := getZstdDecoder()
		if dec == nil {
			return nil, errors.New("zstd decoder unavailable")
		}
		var err error
		body, err = dec.DecodeAll(body, nil)
		if err != nil {
			return nil, fmt.Errorf("zstd decompress batch: %w", err)
		}
	}
	if len(body) > MaxBatchDecodeBytes {
		return nil, fmt.Errorf("decoded batch exceeds %d bytes", MaxBatchDecodeBytes)
	}

	r := bytes.NewReader(body)
	dictCount, err := readUvarint(r)
	if err != nil {
		return nil, fmt.Errorf("read dict count: %w", err)
	}
	if dictCount > 1<<20 || dictCount > uint64(r.Len()) {
		return nil, fmt.Errorf("dict count %d exceeds remaining payload (%d bytes)", dictCount, r.Len())
	}
	dict := make([]string, dictCount)
	for i := uint64(0); i < dictCount; i++ {
		s, err := readString(r)
		if err != nil {
			return nil, fmt.Errorf("read dict[%d]: %w", i, err)
		}
		dict[i] = s
	}
	lookup := func(idx uint64) (string, error) {
		if idx >= uint64(len(dict)) {
			return "", fmt.Errorf("dict index %d out of range (%d)", idx, len(dict))
		}
		return dict[idx], nil
	}

	batch := &BatchWireFrame{}
	srcIdx, err := readUvarint(r)
	if err != nil {
		return nil, err
	}
	if batch.SourceNodeID, err = lookup(srcIdx); err != nil {
		return nil, err
	}
	if batch.DBIncarnationID, err = readVarint(r); err != nil {
		return nil, err
	}
	if batch.MaxSeq, err = readVarint(r); err != nil {
		return nil, err
	}
	if batch.MinSeq, err = readVarint(r); err != nil {
		return nil, err
	}
	hasMoreByte, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	batch.HasMore = hasMoreByte != 0

	frameCount, err := readUvarint(r)
	if err != nil {
		return nil, err
	}
	// Each RowFrame occupies at least 16 bytes (OpUID) on the wire.
	if frameCount > 1<<20 || frameCount > uint64(r.Len())/16 {
		return nil, fmt.Errorf("frame count %d exceeds remaining payload (%d bytes)", frameCount, r.Len())
	}
	batch.Frames = make([]RowFrame, frameCount)
	for i := uint64(0); i < frameCount; i++ {
		fr := &batch.Frames[i]
		var idx uint64
		if idx, err = readUvarint(r); err != nil {
			return nil, err
		}
		if fr.DBID, err = lookup(idx); err != nil {
			return nil, err
		}
		if idx, err = readUvarint(r); err != nil {
			return nil, err
		}
		if fr.Plane, err = lookup(idx); err != nil {
			return nil, err
		}
		if idx, err = readUvarint(r); err != nil {
			return nil, err
		}
		if fr.ShardID, err = lookup(idx); err != nil {
			return nil, err
		}
		if idx, err = readUvarint(r); err != nil {
			return nil, err
		}
		if fr.Table, err = lookup(idx); err != nil {
			return nil, err
		}
		if fr.SyncKey, err = readString(r); err != nil {
			return nil, err
		}
		opByte, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		fr.Op = OpKind(opByte)
		if fr.Op != OpUpsert && fr.Op != OpDelete && fr.Op != OpDelta {
			return nil, fmt.Errorf("invalid frame op kind %d", opByte)
		}
		if _, err := io.ReadFull(r, fr.OpUID[:]); err != nil {
			return nil, err
		}
		if fr.TxGroupID, err = readVarint(r); err != nil {
			return nil, err
		}
		if fr.HLC.WallMs, err = readVarint(r); err != nil {
			return nil, err
		}
		if fr.HLC.WallMs < 0 {
			return nil, fmt.Errorf("invalid negative HLC wall_ms %d", fr.HLC.WallMs)
		}
		logic64, err := readVarint(r)
		if err != nil {
			return nil, err
		}
		if logic64 < 0 || logic64 > math.MaxInt32 {
			return nil, fmt.Errorf("invalid HLC logical value %d", logic64)
		}
		fr.HLC.Logical = int32(logic64)
		if idx, err = readUvarint(r); err != nil {
			return nil, err
		}
		if fr.HLC.NodeID, err = lookup(idx); err != nil {
			return nil, err
		}
		if fr.LocalSeq, err = readVarint(r); err != nil {
			return nil, err
		}

		colCount, err := readUvarint(r)
		if err != nil {
			return nil, err
		}
		// Each column carries at least 2 bytes (dict index + tag).
		if colCount > 4096 || colCount > uint64(r.Len())/2 {
			return nil, fmt.Errorf("column count %d exceeds remaining payload (%d bytes)", colCount, r.Len())
		}
		fr.Columns = make([]ColumnValue, colCount)
		for j := uint64(0); j < colCount; j++ {
			col := &fr.Columns[j]
			if idx, err = readUvarint(r); err != nil {
				return nil, err
			}
			if col.Name, err = lookup(idx); err != nil {
				return nil, err
			}
			tagByte, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			col.Tag = ColTag(tagByte)
			switch col.Tag {
			case TagNull:
			case TagInt64:
				if col.Int64, err = readVarint(r); err != nil {
					return nil, err
				}
			case TagFloat64:
				var fb [8]byte
				if _, err := io.ReadFull(r, fb[:]); err != nil {
					return nil, err
				}
				col.Float64 = math.Float64frombits(binary.LittleEndian.Uint64(fb[:]))
			case TagText:
				if col.Text, err = readString(r); err != nil {
					return nil, err
				}
			case TagBlob:
				if col.Blob, err = readBytes(r); err != nil {
					return nil, err
				}
			case TagBlobRef:
				origByte, err := r.ReadByte()
				if err != nil {
					return nil, err
				}
				col.BlobRefOrig = ColTag(origByte)
				if col.BlobRefOrig != TagText && col.BlobRefOrig != TagBlob {
					return nil, fmt.Errorf("invalid blobref orig tag %d", origByte)
				}
				col.Blob = make([]byte, 32)
				if _, err := io.ReadFull(r, col.Blob); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("unknown column tag %d", col.Tag)
			}
		}
	}
	if r.Len() != 0 {
		return nil, fmt.Errorf("unexpected %d trailing bytes in wire batch", r.Len())
	}
	return batch, nil
}

func writeUvarint(b *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	b.Write(tmp[:n])
}

func writeVarint(b *bytes.Buffer, v int64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutVarint(tmp[:], v)
	b.Write(tmp[:n])
}

func writeString(b *bytes.Buffer, s string) {
	writeUvarint(b, uint64(len(s)))
	b.WriteString(s)
}

func writeBytes(b *bytes.Buffer, p []byte) {
	writeUvarint(b, uint64(len(p)))
	b.Write(p)
}

func readUvarint(r *bytes.Reader) (uint64, error) {
	return binary.ReadUvarint(r)
}

func readVarint(r *bytes.Reader) (int64, error) {
	return binary.ReadVarint(r)
}

func readString(r *bytes.Reader) (string, error) {
	n, err := readUvarint(r)
	if err != nil {
		return "", err
	}
	if n > MaxBatchDecodeBytes || n > uint64(r.Len()) {
		return "", fmt.Errorf("string length %d exceeds remaining payload (%d bytes)", n, r.Len())
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func readBytes(r *bytes.Reader) ([]byte, error) {
	n, err := readUvarint(r)
	if err != nil {
		return nil, err
	}
	if n > MaxBatchDecodeBytes || n > uint64(r.Len()) {
		return nil, fmt.Errorf("blob length %d exceeds remaining payload (%d bytes)", n, r.Len())
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
