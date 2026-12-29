package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/ha"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

type fakeHASyncReader struct {
	nodeID     string
	maxSeq     int64
	ops        []*store.HASyncOp
	applied    []*store.HASyncOp
	gotAfter   int64
	gotLimit   int
	listCalled bool
	authFn     func(r *http.Request) error
	applyErr   error
}

func (f *fakeHASyncReader) NodeID() string { return f.nodeID }

func (f *fakeHASyncReader) AuthenticatePeerRequest(r *http.Request) error {
	if f.authFn == nil {
		return nil
	}
	return f.authFn(r)
}

func (f *fakeHASyncReader) ListOpsAfterSeq(_ context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	f.gotAfter = afterSeq
	f.gotLimit = limit
	f.listCalled = true
	return f.ops, nil
}

func (f *fakeHASyncReader) MaxOpSeq(_ context.Context) (int64, error) { return f.maxSeq, nil }

func (f *fakeHASyncReader) MinOpSeq(_ context.Context) (int64, error) { return 0, nil }

func (f *fakeHASyncReader) ApplyRemoteOps(_ context.Context, ops []*store.HASyncOp) error {
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = append(f.applied, ops...)
	return nil
}

func TestHAOpsPullCoalescesSameEntityAndSkipsGzipForSmallPayload(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeHASyncReader{
		nodeID: "hc-a",
		authFn: func(r *http.Request) error { return nil },
		maxSeq: 8,
		ops: []*store.HASyncOp{
			{Seq: 6, OpID: "op-6", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{"v":1}`, PayloadHash: "h1"},
			{Seq: 7, OpID: "op-7", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 2, OccurredAt: now, PayloadJSON: `{"v":2}`, PayloadHash: "h2"},
			{Seq: 8, OpID: "op-8", SourceNodeID: "hc-b", EntityType: "llm_usage_batch", EntityID: "b-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "h3"},
		},
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=5&limit=10", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	HAOpsPullHandler(svc).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("content-encoding = %q, want plain JSON for a tiny payload (< haGzipMinBytes)", got)
	}
	var payload struct {
		Ops          []*store.HASyncOp `json:"ops"`
		NextAfterSeq int64             `json:"next_after_seq"`
		Protocol     int               `json:"protocol"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Protocol != ha.ProtocolVersion || payload.NextAfterSeq != 8 || len(payload.Ops) != 2 {
		t.Fatalf("payload protocol=%d next=%d ops=%d", payload.Protocol, payload.NextAfterSeq, len(payload.Ops))
	}
	if payload.Ops[0].Seq != 7 || payload.Ops[1].EntityType != "llm_usage_batch" {
		t.Fatalf("ops = %+v", payload.Ops)
	}
}

func TestHAOpsPullGzipsLargePayloadBySizeTier(t *testing.T) {
	for _, tc := range []struct {
		name       string
		payloadLen int
	}{
		{name: "medium_best_speed", payloadLen: 2048},
		{name: "large_default_level", payloadLen: 80 << 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			svc := &fakeHASyncReader{
				nodeID: "hc-a",
				authFn: func(r *http.Request) error { return nil },
				maxSeq: 1,
				ops: []*store.HASyncOp{{
					Seq: 1, OpID: "op-1", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1",
					OpType: "upsert", EntityVersion: 1, OccurredAt: now,
					PayloadJSON: `{"body":"` + strings.Repeat("x", tc.payloadLen) + `"}`, PayloadHash: "h1",
				}},
			}
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=0&limit=10", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			HAOpsPullHandler(svc).ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
			}
			if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
				t.Fatalf("content-encoding = %q, want gzip for %d-byte payload", got, tc.payloadLen)
			}
			zr, err := gzip.NewReader(rr.Body)
			if err != nil {
				t.Fatalf("gzip: %v", err)
			}
			defer zr.Close()
			var payload struct {
				Ops []*store.HASyncOp `json:"ops"`
			}
			if err := json.NewDecoder(zr).Decode(&payload); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(payload.Ops) != 1 || len(payload.Ops[0].PayloadJSON) < tc.payloadLen {
				t.Fatalf("decoded ops = %d payload=%d", len(payload.Ops), len(payload.Ops[0].PayloadJSON))
			}
		})
	}
}

func TestHAOpsPullRequiresAuthentication(t *testing.T) {
	svc := &fakeHASyncReader{nodeID: "hc-a", authFn: func(r *http.Request) error { return context.Canceled }}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops", nil)

	HAOpsPullHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusUnauthorized)
	}
	if svc.listCalled {
		t.Fatalf("ListOpsAfterSeq() should not be called without valid auth")
	}
}

func TestHAOpsPullReturnsOpsWithValidAuth(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeHASyncReader{
		nodeID: "hc-a",
		authFn: func(r *http.Request) error { return nil },
		maxSeq: 9,
		ops: []*store.HASyncOp{
			{Seq: 6, OpID: "op-6", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "hash"},
			{Seq: 7, OpID: "op-7", SourceNodeID: "hc-b", EntityType: "hub_instance", EntityID: "h-1", OpType: "upsert", EntityVersion: 2, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "hash"},
		},
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=5&limit=2", nil)

	HAOpsPullHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if svc.gotAfter != 5 || svc.gotLimit != 2 {
		t.Fatalf("ListOpsAfterSeq(after=%d, limit=%d), want after=5 limit=2", svc.gotAfter, svc.gotLimit)
	}
	var payload struct {
		NodeID       string            `json:"node_id"`
		Ops          []*store.HASyncOp `json:"ops"`
		NextAfterSeq int64             `json:"next_after_seq"`
		HasMore      bool              `json:"has_more"`
		MaxSeq       int64             `json:"max_seq"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if payload.NodeID != "hc-a" || payload.NextAfterSeq != 7 || !payload.HasMore || payload.MaxSeq != 9 {
		t.Fatalf("unexpected payload: %#v", payload)
	}
	if len(payload.Ops) != 2 {
		t.Fatalf("ops len = %d, want 2", len(payload.Ops))
	}
}

func TestHAOpsPullCapsLimitAtLargeBatchSize(t *testing.T) {
	svc := &fakeHASyncReader{nodeID: "hc-a", authFn: func(r *http.Request) error { return nil }}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=5&limit=999999", nil)

	HAOpsPullHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if svc.gotLimit != 50000 {
		t.Fatalf("ListOpsAfterSeq limit = %d, want 50000", svc.gotLimit)
	}
}

func TestHAOpsPullHasMoreUsesMaxSeq(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeHASyncReader{
		nodeID: "hc-a",
		authFn: func(r *http.Request) error { return nil },
		maxSeq: 7,
		ops: []*store.HASyncOp{
			{Seq: 6, OpID: "op-6", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "hash"},
			{Seq: 7, OpID: "op-7", SourceNodeID: "hc-b", EntityType: "hub_instance", EntityID: "h-1", OpType: "upsert", EntityVersion: 2, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "hash"},
		},
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=5&limit=2", nil)

	HAOpsPullHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	var payload struct {
		HasMore bool `json:"has_more"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if payload.HasMore {
		t.Fatalf("has_more = true, want false when max_seq equals next_after_seq")
	}
}

func TestHAOpsPullRejectsInvalidQuery(t *testing.T) {
	svc := &fakeHASyncReader{nodeID: "hc-a", authFn: func(r *http.Request) error { return nil }}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=-1", nil)

	HAOpsPullHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusBadRequest)
	}
	if svc.listCalled {
		t.Fatalf("ListOpsAfterSeq() should not be called for invalid query params")
	}
}

func TestHAOpsPullAcceptsSignedRequest(t *testing.T) {
	receiver := ha.NewService("hc-recv", "receiver", "https://recv.example.com", "shared-secret", []ha.StaticPeer{{NodeID: "hc-send", NodeName: "sender", BaseURL: "https://send.example.com", PublicKeyPEM: "placeholder"}})
	senderKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	sender := ha.NewService("hc-send", "sender", "https://send.example.com", "shared-secret", nil)
	sender.SetNodeKeyMaterial(&ha.NodeKeyMaterial{PrivateKey: senderKey})
	receiver = ha.NewService("hc-recv", "receiver", "https://recv.example.com", "shared-secret", []ha.StaticPeer{{NodeID: "hc-send", NodeName: "sender", BaseURL: "https://send.example.com", PublicKeyPEM: sender.PublicKeyPEM()}})

	svc := &fakeHASyncReader{nodeID: "hc-recv", authFn: receiver.AuthenticatePeerRequest}
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=0&limit=1", nil)
	req.Header.Set("Authorization", "Bearer shared-secret")
	if err := sender.SignPeerRequest(req); err != nil {
		t.Fatalf("SignPeerRequest() error = %v", err)
	}
	rr := httptest.NewRecorder()

	HAOpsPullHandler(svc).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestHAOpsApplyAppliesOpsWithValidAuth(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeHASyncReader{nodeID: "hc-a", authFn: func(r *http.Request) error { return nil }}
	body, _ := json.Marshal(map[string]any{
		"ops": []*store.HASyncOp{
			{Seq: 6, OpID: "op-6", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "hash"},
		},
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/internal/ha/ops/apply", bytes.NewReader(body))

	HAOpsApplyHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if len(svc.applied) != 1 || svc.applied[0].OpID != "op-6" {
		t.Fatalf("applied = %#v", svc.applied)
	}
}

func TestHAOpsApplyRejectsInvalidRemoteOpAsBadRequest(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeHASyncReader{nodeID: "hc-a", authFn: func(r *http.Request) error { return nil }, applyErr: ha.InvalidRemoteOpError{Reason: "payload hash mismatch"}}
	body, _ := json.Marshal(map[string]any{
		"ops": []*store.HASyncOp{
			{Seq: 6, OpID: "op-6", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{}`, PayloadHash: "bad"},
		},
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/internal/ha/ops/apply", bytes.NewReader(body))

	HAOpsApplyHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusBadRequest, rr.Body.String())
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("INVALID_HA_OP")) {
		t.Fatalf("body = %s, want INVALID_HA_OP", rr.Body.String())
	}
}

func TestTrimOpsToByteBudget(t *testing.T) {
	mk := func(seq int64) *store.HASyncOp {
		return &store.HASyncOp{Seq: seq, EntityType: "llm_official_class_head", EntityID: "head_v1", PayloadJSON: strings.Repeat("x", 1000)}
	}
	ops := []*store.HASyncOp{mk(1), mk(2), mk(3), mk(4)}

	// Single op over budget: keep exactly one so the batch still progresses.
	if got := trimOpsToByteBudget(ops, 1); len(got) != 1 || got[0].Seq != 1 {
		t.Fatalf("single-op-over-budget trim = %d ops, want 1 (seq 1)", len(got))
	}
	// Budget fits a few ops: trimmed batch stays contiguous, under budget,
	// and strictly shorter than the input.
	got := trimOpsToByteBudget(ops, 3000)
	if len(got) == 0 || len(got) >= len(ops) {
		t.Fatalf("trimmed batch = %d ops, want between 1 and %d", len(got), len(ops)-1)
	}
	var encoded int64
	for _, op := range got {
		raw, err := json.Marshal(op)
		if err != nil {
			t.Fatalf("marshal op: %v", err)
		}
		encoded += int64(len(raw)) + 1
	}
	if encoded > 3000 {
		t.Fatalf("trimmed batch encodes to %d bytes, want <= 3000", encoded)
	}
	for i, op := range got {
		if op.Seq != int64(i+1) {
			t.Fatalf("trimmed batch not contiguous at %d: seq=%d", i, op.Seq)
		}
	}
	// Generous budget: no trim.
	if got := trimOpsToByteBudget(ops, 1<<20); len(got) != 4 {
		t.Fatalf("no-trim case = %d ops, want 4", len(got))
	}
	// Empty input and zero budget are safe no-ops / guarded.
	if got := trimOpsToByteBudget(nil, 1000); len(got) != 0 {
		t.Fatalf("empty input = %d ops, want 0", len(got))
	}
	if got := trimOpsToByteBudget(ops, 0); len(got) != 4 {
		t.Fatalf("zero budget = %d ops, want untrimmed 4", len(got))
	}
}

type fakeMetaFetchHASync struct {
	*fakeHASyncReader
	minSeq       int64
	boundsCalls  int
	boundsMaxSeq []int64
	metaCalled   bool
	fetchCalled  bool
	cursorOut    int64
}

func (f *fakeMetaFetchHASync) OpSeqBounds(_ context.Context) (int64, int64, error) {
	idx := f.boundsCalls
	f.boundsCalls++
	if len(f.boundsMaxSeq) > 0 {
		if idx >= len(f.boundsMaxSeq) {
			idx = len(f.boundsMaxSeq) - 1
		}
		return f.boundsMaxSeq[idx], f.minSeq, nil
	}
	return f.maxSeq, f.minSeq, nil
}

func (f *fakeMetaFetchHASync) ListMetaOpsAfterSeq(_ context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	f.metaCalled = true
	f.gotAfter = afterSeq
	f.gotLimit = limit
	out := make([]*store.HASyncOp, 0, len(f.ops))
	for _, op := range f.ops {
		if op.Seq > afterSeq {
			cp := *op
			cp.PayloadJSON = ""
			out = append(out, &cp)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeMetaFetchHASync) ListOpsBySeqs(_ context.Context, seqs []int64) ([]*store.HASyncOp, error) {
	f.fetchCalled = true
	want := make(map[int64]bool, len(seqs))
	for _, s := range seqs {
		want[s] = true
	}
	var out []*store.HASyncOp
	for _, op := range f.ops {
		if want[op.Seq] {
			cp := *op
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeMetaFetchHASync) AdvancePeerCursorOnContiguousPush(_ context.Context, _ string, _ []*store.HASyncOp) int64 {
	return f.cursorOut
}

func TestHAOpsPullIdleFastPathSkipsListOps(t *testing.T) {
	svc := &fakeMetaFetchHASync{
		fakeHASyncReader: &fakeHASyncReader{nodeID: "hc-a", maxSeq: 50},
		minSeq:           10,
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=50&limit=200", nil)
	HAOpsPullHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if svc.listCalled || svc.metaCalled {
		t.Fatalf("idle fast-path should skip ListOps/ListMetaOps, got list=%v meta=%v", svc.listCalled, svc.metaCalled)
	}
	if got := rr.Header().Get(ha.ProtocolHeader); got != "3" {
		t.Fatalf("X-HA-Protocol = %q, want 3", got)
	}
}

func TestHAOpsPullMetaModeAndFetchSelectiveSeqs(t *testing.T) {
	now := time.Now().UTC()
	bigPayload := `{"body":"` + strings.Repeat("payload-", 500) + `"}`
	svc := &fakeMetaFetchHASync{
		fakeHASyncReader: &fakeHASyncReader{
			nodeID: "hc-a",
			maxSeq: 2,
			ops: []*store.HASyncOp{
				{Seq: 1, OpID: "op-1", SourceNodeID: "hc-a", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: bigPayload, PayloadHash: "h1"},
				{Seq: 2, OpID: "op-2", SourceNodeID: "hc-a", EntityType: "news_article", EntityID: "n-2", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: bigPayload, PayloadHash: "h2"},
			},
		},
		minSeq: 1,
	}

	// Step 1: meta pull returns headers with empty PayloadJSON and meta_only=true.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=0&limit=10", nil)
	HAOpsPullHandler(svc).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("meta pull status = %d body=%s", rr.Code, rr.Body.String())
	}
	var metaResp struct {
		Ops      []*store.HASyncOp `json:"ops"`
		MetaOnly bool              `json:"meta_only"`
		Protocol int               `json:"protocol"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &metaResp); err != nil {
		t.Fatalf("decode metaResp: %v", err)
	}
	if !metaResp.MetaOnly || len(metaResp.Ops) != 2 || metaResp.Ops[0].PayloadJSON != "" || metaResp.Ops[1].PayloadJSON != "" {
		t.Fatalf("metaResp = %+v, want meta_only=true with 2 payload-free headers", metaResp)
	}

	// Step 2: fetch only seq 2 with gzip response.
	rrFetch := httptest.NewRecorder()
	reqFetch := httptest.NewRequest(http.MethodPost, "/api/internal/ha/ops/fetch", strings.NewReader(`{"seqs":[2]}`))
	reqFetch.Header.Set("Accept-Encoding", "gzip")
	HAOpsFetchHandler(svc).ServeHTTP(rrFetch, reqFetch)
	if rrFetch.Code != http.StatusOK {
		t.Fatalf("fetch status = %d body=%s", rrFetch.Code, rrFetch.Body.String())
	}
	if rrFetch.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("fetch Content-Encoding = %q, want gzip", rrFetch.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(rrFetch.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	var fetchResp struct {
		Ops []*store.HASyncOp `json:"ops"`
	}
	if err := json.NewDecoder(zr).Decode(&fetchResp); err != nil {
		t.Fatalf("decode fetchResp: %v", err)
	}
	if len(fetchResp.Ops) != 1 || fetchResp.Ops[0].Seq != 2 || fetchResp.Ops[0].PayloadJSON != bigPayload {
		t.Fatalf("fetchResp.Ops = %+v, want only seq 2 with full payload", fetchResp.Ops)
	}
}

func TestHAOpsPullRefreshesBoundsWhenWritesLandDuringFullPage(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeMetaFetchHASync{
		fakeHASyncReader: &fakeHASyncReader{
			nodeID: "hc-a",
			ops: []*store.HASyncOp{
				{Seq: 1, OpID: "op-1", SourceNodeID: "hc-a", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadHash: "h1"},
				{Seq: 2, OpID: "op-2", SourceNodeID: "hc-a", EntityType: "news_article", EntityID: "n-2", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadHash: "h2"},
			},
		},
		minSeq:       1,
		boundsMaxSeq: []int64{2, 5},
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/internal/ha/ops?after_seq=0&limit=2", nil)
	HAOpsPullHandler(svc).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp struct {
		HasMore bool  `json:"has_more"`
		MaxSeq  int64 `json:"max_seq"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	if !resp.HasMore || resp.MaxSeq != 5 || svc.boundsCalls != 2 {
		t.Fatalf("resp = %+v boundsCalls=%d, want has_more=true max_seq=5 boundsCalls=2", resp, svc.boundsCalls)
	}
}

func TestHAOpsApplyAcceptsGzipBodyAndReturnsCursorSeq(t *testing.T) {
	now := time.Now().UTC()
	svc := &fakeMetaFetchHASync{
		fakeHASyncReader: &fakeHASyncReader{nodeID: "hc-a"},
		cursorOut:        6,
	}
	rawBody, _ := json.Marshal(map[string]any{
		"ops": []*store.HASyncOp{
			{Seq: 6, OpID: "op-6", SourceNodeID: "hc-b", EntityType: "news_article", EntityID: "n-1", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{"id":"n-1"}`, PayloadHash: "hash"},
		},
	})
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(rawBody)
	_ = zw.Close()

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/internal/ha/ops/apply", bytes.NewReader(gz.Bytes()))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("X-HubCenter-Node", "hc-b")
	HAOpsApplyHandler(svc).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Applied   int   `json:"applied"`
		Protocol  int   `json:"protocol"`
		CursorSeq int64 `json:"cursor_seq"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode apply resp: %v", err)
	}
	if resp.Applied != 1 || resp.Protocol != ha.ProtocolVersion || resp.CursorSeq != 6 {
		t.Fatalf("apply resp = %+v, want applied=1 protocol=%d cursor_seq=6", resp, ha.ProtocolVersion)
	}
	if len(svc.applied) != 1 || svc.applied[0].OpID != "op-6" {
		t.Fatalf("svc.applied = %+v", svc.applied)
	}
}
