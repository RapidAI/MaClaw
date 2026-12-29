package httpapi

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/httpgzip"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/ha"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

const (
	haOpsApplyJSONBodyLimit = 128 << 20
	haOpsPullMaxBatchSize   = 50000
	// haOpsPullResponseByteBudget caps the JSON payload of a pull response.
	// Clients read the body with a 128MiB limit; a batch of large ops
	// (llm_official_class_head records run ~1MB each) could exceed it, the
	// truncated payload failed to decode on the peer, and the peer's cursor
	// stopped advancing while pruning kept deleting the ops behind it
	// (hc-1 was deadlocked ~25h this way, 2026-09-25). Trimming the batch
	// here keeps every response under the client limit; has_more makes the
	// peer come back for the remainder.
	haOpsPullResponseByteBudget = 64 << 20
	// haGzipMinBytes keeps tiny HA responses (idle pull acks are a few
	// hundred bytes) off the gzip path: compressing them costs more CPU and
	// bytes than it saves. Payloads above haGzipTierLargeBytes use the
	// default compression level; medium payloads use BestSpeed.
	haGzipMinBytes       = 1024
	haGzipTierLargeBytes = 64 << 10
	// haPooledBufferMaxCap stops a one-off multi-megabyte response from being
	// pinned in the pool forever.
	haPooledBufferMaxCap = 1 << 20
)

var (
	haJSONBufferPool = sync.Pool{New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 8192))
	}}
	haJSONEncoderPool = sync.Pool{New: func() any {
		sink := &haJSONEncoderSink{}
		return &haPooledJSONEncoder{enc: json.NewEncoder(sink), sink: sink}
	}}
	haGzipFastWriterPool = sync.Pool{New: func() any {
		zw, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		if err != nil {
			return gzip.NewWriter(io.Discard)
		}
		return zw
	}}
	haGzipDefaultWriterPool = sync.Pool{New: func() any {
		return gzip.NewWriter(io.Discard)
	}}
)

func getHAJSONBuffer() *bytes.Buffer {
	buf := haJSONBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putHAJSONBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > haPooledBufferMaxCap {
		return
	}
	buf.Reset()
	haJSONBufferPool.Put(buf)
}

// haJSONEncoderSink lets a pooled encoding/json Encoder be reused: the
// stdlib Encoder has no Reset method, but it writes through the io.Writer it
// was created with, so redirecting that sink retargets the encoder without a
// fresh allocation. The encoder is only ever used by one goroutine at a time
// (sync.Pool Get/put bracket), so the mutable buf field is race-free.
type haJSONEncoderSink struct {
	w io.Writer
}

func (s *haJSONEncoderSink) Write(p []byte) (int, error) {
	if s.w == nil {
		return len(p), nil
	}
	return s.w.Write(p)
}

type haPooledJSONEncoder struct {
	enc  *json.Encoder
	sink *haJSONEncoderSink
}

func (e *haPooledJSONEncoder) Encode(v any) error {
	if e == nil || e.enc == nil {
		return errors.New("ha json encoder is nil")
	}
	return e.enc.Encode(v)
}

func getHAJSONEncoder(buf *bytes.Buffer) *haPooledJSONEncoder {
	return getHAJSONWriterEncoder(buf)
}

// getHAJSONWriterEncoder targets any io.Writer (a pooled bytes.Buffer for
// buffered writes, or the response/gzip stream for streaming responses).
func getHAJSONWriterEncoder(w io.Writer) *haPooledJSONEncoder {
	pe := haJSONEncoderPool.Get().(*haPooledJSONEncoder)
	pe.sink.w = w
	return pe
}

func putHAJSONEncoder(pe *haPooledJSONEncoder) {
	if pe == nil {
		return
	}
	pe.sink.w = nil
	haJSONEncoderPool.Put(pe)
}

type haSyncReader interface {
	NodeID() string
	ListOpsAfterSeq(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error)
	MaxOpSeq(ctx context.Context) (int64, error)
	MinOpSeq(ctx context.Context) (int64, error)
	AuthenticatePeerRequest(r *http.Request) error
}

type haSyncApplier interface {
	AuthenticatePeerRequest(r *http.Request) error
	ApplyRemoteOps(ctx context.Context, ops []*store.HASyncOp) error
}

type haPeerAckRecorder interface {
	RecordPeerPullAck(ctx context.Context, nodeID string, ackSeq int64, protocol int) error
}

type haSnapshotSource interface {
	AuthenticatePeerRequest(r *http.Request) error
	NodeID() string
	ListSnapshotHeads(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error)
}

func HAOpsPullHandler(svc haSyncReader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusNotImplemented, "HA_NOT_ENABLED", "HA sync is not enabled")
			return
		}
		if err := svc.AuthenticatePeerRequest(r); err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
			return
		}
		afterSeq := int64(0)
		if raw := r.URL.Query().Get("after_seq"); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 0 {
				writeError(w, http.StatusBadRequest, "INVALID_AFTER_SEQ", "after_seq must be a non-negative integer")
				return
			}
			afterSeq = v
		}
		limit := 200
		if raw := r.URL.Query().Get("limit"); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v <= 0 {
				writeError(w, http.StatusBadRequest, "INVALID_LIMIT", "limit must be a positive integer")
				return
			}
			if v > haOpsPullMaxBatchSize {
				v = haOpsPullMaxBatchSize
			}
			limit = v
		}
		ops, err := svc.ListOpsAfterSeq(r.Context(), afterSeq, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "HA_PULL_FAILED", err.Error())
			return
		}
		recordPeerPullAck(r, svc, afterSeq)
		// Collapse last-write-wins duplicates inside this page before the
		// byte budget. Append-only ops are kept. The highest seq stays, so
		// an old peer that advances its cursor to the last returned op does
		// not skip a newer state.
		ops, _ = ha.CoalesceOps(ops)
		// NOTE: the budget bounds the *response*, not the *fetch*. A request
		// with limit=50000 still materializes every op in memory before this
		// trim runs. In practice the only caller is the peer syncer whose
		// pull_batch_size is ~100, so the exposure is theoretical; if that
		// ever changes, move the budget into the store query itself.
		ops, opsEncodedBytes := trimOpsToByteBudgetWithSize(ops, haOpsPullResponseByteBudget)
		maxSeq, err := svc.MaxOpSeq(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "HA_PULL_FAILED", err.Error())
			return
		}
		minSeq, err := svc.MinOpSeq(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "HA_PULL_FAILED", err.Error())
			return
		}
		nextAfterSeq := afterSeq
		if len(ops) > 0 {
			nextAfterSeq = ops[len(ops)-1].Seq
		}
		// The envelope adds ~200 bytes around the ops array; keep the estimate
		// on the high side so the tier choice matches the buffered encoder.
		writeJSONStreamMaybeGzip(w, r, http.StatusOK, int(opsEncodedBytes)+256, map[string]any{
			"node_id":        svc.NodeID(),
			"ops":            ops,
			"next_after_seq": nextAfterSeq,
			"has_more":       maxSeq > nextAfterSeq,
			"max_seq":        maxSeq,
			"min_seq":        minSeq,
			"protocol":       ha.ProtocolVersion,
		})
	}
}

func HASnapshotPullHandler(svc haSnapshotSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusNotFound, "HA_SNAPSHOT_UNAVAILABLE", "HA snapshot catch-up is not enabled")
			return
		}
		if err := svc.AuthenticatePeerRequest(r); err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
			return
		}
		afterSeq := int64(0)
		if raw := r.URL.Query().Get("after_seq"); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v < 0 {
				writeError(w, http.StatusBadRequest, "INVALID_AFTER_SEQ", "after_seq must be a non-negative integer")
				return
			}
			afterSeq = v
		}
		limit := 200
		if raw := r.URL.Query().Get("limit"); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v <= 0 {
				writeError(w, http.StatusBadRequest, "INVALID_LIMIT", "limit must be a positive integer")
				return
			}
			if v > 2000 {
				v = 2000
			}
			limit = v
		}
		ops, err := svc.ListSnapshotHeads(r.Context(), afterSeq, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "HA_SNAPSHOT_FAILED", err.Error())
			return
		}
		if ops == nil {
			ops = []*store.HASyncOp{}
		}
		nextAfterSeq := afterSeq
		if len(ops) > 0 {
			nextAfterSeq = ops[len(ops)-1].Seq
		}
		// Snapshot catch-up can carry multi-megabyte snapshot heads; stream the
		// response instead of buffering it. The estimate is a cheap lower bound
		// (each op contributes its payload length plus envelope overhead).
		estimated := 256
		for _, op := range ops {
			estimated += len(op.PayloadJSON) + 512
		}
		writeJSONStreamMaybeGzip(w, r, http.StatusOK, estimated, map[string]any{
			"node_id":        svc.NodeID(),
			"ops":            ops,
			"next_after_seq": nextAfterSeq,
			"has_more":       len(ops) >= limit && limit > 0,
			"protocol":       ha.ProtocolVersion,
		})
	}
}

func recordPeerPullAck(r *http.Request, svc haSyncReader, afterSeq int64) {
	rec, ok := svc.(haPeerAckRecorder)
	if !ok || r == nil {
		return
	}
	raw := r.URL.Query().Get("ack_seq")
	if raw == "" {
		return
	}
	ack, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ack < 0 {
		return
	}
	nodeID := ha.RequestPeerNodeID(r)
	if nodeID == "" {
		nodeID = strings.TrimSpace(r.URL.Query().Get("node_id"))
	}
	if nodeID == "" {
		return
	}
	protocol := 1
	if p, err := strconv.Atoi(strings.TrimSpace(r.Header.Get(ha.ProtocolHeader))); err == nil && p > 0 {
		protocol = p
	}
	if err := rec.RecordPeerPullAck(r.Context(), nodeID, ack, protocol); err != nil {
		log.Printf("[hubcenter][ha] record peer ack %s seq=%d: %v", nodeID, ack, err)
	}
	_ = afterSeq
}

func shouldHandleHAGzipDirectly(r *http.Request) bool {
	if r == nil {
		return false
	}
	// Let the outer httpgzip.Middleware compress when the peer supports
	// higher-ratio codings (zstd/br); only engage the local pooled gzip path
	// for gzip-only peers or direct handler calls.
	return httpgzip.NegotiateRequestEncoding(r) == httpgzip.EncodingGzip
}

func writeJSONMaybeGzip(w http.ResponseWriter, r *http.Request, status int, data any) {
	buf := getHAJSONBuffer()
	enc := getHAJSONEncoder(buf)
	err := enc.Encode(data)
	putHAJSONEncoder(enc)
	if err != nil {
		putHAJSONBuffer(buf)
		writeError(w, http.StatusInternalServerError, "HA_ENCODE_FAILED", err.Error())
		return
	}
	payload := buf.Bytes()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Add("Vary", "Accept-Encoding")
	if !shouldHandleHAGzipDirectly(r) || len(payload) < haGzipMinBytes {
		w.WriteHeader(status)
		_, _ = w.Write(payload)
		putHAJSONBuffer(buf)
		return
	}
	pool := &haGzipFastWriterPool
	if len(payload) >= haGzipTierLargeBytes {
		pool = &haGzipDefaultWriterPool
	}
	zw := pool.Get().(*gzip.Writer)
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(status)
	zw.Reset(w)
	_, _ = zw.Write(payload)
	_ = zw.Close()
	putHAJSONBuffer(buf)
	zw.Reset(io.Discard)
	pool.Put(zw)
}

// writeJSONStreamMaybeGzip encodes payload directly into the response (or a
// gzip writer wrapping it) instead of materializing the whole JSON body in a
// buffer first. estimatedBytes only chooses the compression tier: it must be
// at least the real encoded size for the tier decision to match the buffered
// path; header/status are written before encoding, so an encode error mid-
// stream can only be logged (the payload types here are always encodable).
func writeJSONStreamMaybeGzip(w http.ResponseWriter, r *http.Request, status int, estimatedBytes int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Add("Vary", "Accept-Encoding")
	if !shouldHandleHAGzipDirectly(r) || estimatedBytes < haGzipMinBytes {
		w.WriteHeader(status)
		bw := bufio.NewWriterSize(w, 32<<10)
		enc := getHAJSONWriterEncoder(bw)
		err := enc.Encode(payload)
		putHAJSONEncoder(enc)
		_ = bw.Flush()
		if err != nil {
			log.Printf("[hubcenter][ha] stream JSON response: %v", err)
		}
		return
	}
	pool := &haGzipFastWriterPool
	if estimatedBytes >= haGzipTierLargeBytes {
		pool = &haGzipDefaultWriterPool
	}
	zw := pool.Get().(*gzip.Writer)
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(status)
	zw.Reset(w)
	bw := bufio.NewWriterSize(zw, 32<<10)
	enc := getHAJSONWriterEncoder(bw)
	err := enc.Encode(payload)
	putHAJSONEncoder(enc)
	if ferr := bw.Flush(); err == nil {
		err = ferr
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		log.Printf("[hubcenter][ha] stream gzip JSON response: %v", err)
	}
	zw.Reset(io.Discard)
	pool.Put(zw)
}

// jsonEncodedSizePooled returns the length json.Marshal would produce for v
// without allocating a fresh buffer per op. json.Encoder appends a trailing
// newline, which is removed here to keep the size identical to json.Marshal.
func jsonEncodedSizePooled(v any) (int, error) {
	buf := getHAJSONBuffer()
	enc := getHAJSONEncoder(buf)
	err := enc.Encode(v)
	size := buf.Len()
	if err == nil && size > 0 {
		size--
	}
	putHAJSONEncoder(enc)
	putHAJSONBuffer(buf)
	return size, err
}

// trimOpsToByteBudget shortens an op batch so its JSON encoding fits within
// budget bytes. Because ops are ordered by seq, dropping the tail keeps the
// batch contiguous; the next_after_seq / has_more computation that follows
// then makes the peer re-pull the remainder on its next pass.
// At least one op is always kept so a batch of pathologically large ops still
// makes forward progress instead of deadlocking the cursor at seq boundaries.
func trimOpsToByteBudget(ops []*store.HASyncOp, budget int64) []*store.HASyncOp {
	trimmed, _ := trimOpsToByteBudgetWithSize(ops, budget)
	return trimmed
}

// trimOpsToByteBudgetWithSize is trimOpsToByteBudget plus the summed encoded
// size of the kept ops, reused by the streaming response to pick the gzip
// compression tier without encoding every op a second time.
func trimOpsToByteBudgetWithSize(ops []*store.HASyncOp, budget int64) ([]*store.HASyncOp, int64) {
	if len(ops) == 0 || budget <= 0 {
		return ops, sumOpsEncodedSize(ops)
	}
	var total int64
	for i, op := range ops {
		encoded, err := jsonEncodedSizePooled(op)
		if err != nil {
			// Let the normal response write path surface the encoding error.
			return ops, 0
		}
		total += int64(encoded) + 1 // comma between array elements
		if total > budget {
			if i == 0 {
				return ops[:1], total
			}
			return ops[:i], total - (int64(encoded) + 1)
		}
	}
	return ops, total
}

func sumOpsEncodedSize(ops []*store.HASyncOp) int64 {
	var total int64
	for _, op := range ops {
		encoded, err := jsonEncodedSizePooled(op)
		if err != nil {
			return 0
		}
		total += int64(encoded) + 1
	}
	return total
}

func HAOpsApplyHandler(svc haSyncApplier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusNotImplemented, "HA_NOT_ENABLED", "HA sync is not enabled")
			return
		}
		if err := svc.AuthenticatePeerRequest(r); err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
			return
		}
		var req struct {
			Ops []*store.HASyncOp `json:"ops"`
		}
		if err := decodeLimitedJSON(w, r, &req, haOpsApplyJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_BODY", "invalid HA ops payload")
			return
		}
		if len(req.Ops) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"applied": 0})
			return
		}
		if len(req.Ops) > 2000 {
			writeError(w, http.StatusBadRequest, "TOO_MANY_OPS", "ops batch is too large")
			return
		}
		if err := svc.ApplyRemoteOps(r.Context(), req.Ops); err != nil {
			var invalidOp ha.InvalidRemoteOpError
			if errors.As(err, &invalidOp) {
				writeError(w, http.StatusBadRequest, "INVALID_HA_OP", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "HA_APPLY_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"applied": len(req.Ops)})
	}
}
