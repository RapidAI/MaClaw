package ha

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestSyncPeerClearsBacklogOnEmptySuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID:       "hc-2",
			Ops:          []*store.HASyncOp{},
			NextAfterSeq: 123,
			HasMore:      false,
			MaxSeq:       123,
		})
	}))
	defer server.Close()

	oldSuccess := time.Now().UTC().Add(-20 * time.Minute)
	peer := &PeerRuntimeState{
		NodeID:        "hc-2",
		NodeName:      "HubCenter 2",
		BaseURL:       server.URL,
		Reachable:     true,
		Backlog:       1713,
		LagSeconds:    1286,
		LastSuccessAt: &oldSuccess,
	}
	svc := &Service{
		nodeID:  "hc-1",
		peers:   map[string]*PeerRuntimeState{"hc-2": peer},
		cursors: &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{"hc-2": {PeerNodeID: "hc-2", LastPulledSeq: 123}}},
		ops:     &fakeHASyncOpRepo{},
	}
	syncer := NewSyncer(svc, time.Second, 200)

	syncer.syncPeer(context.Background(), peer)

	if peer.Backlog != 0 {
		t.Fatalf("peer.Backlog = %d, want 0", peer.Backlog)
	}
	if peer.LagSeconds != 0 {
		t.Fatalf("peer.LagSeconds = %d, want 0", peer.LagSeconds)
	}
	if peer.LastSuccessAt == nil || !peer.LastSuccessAt.After(oldSuccess) {
		t.Fatalf("peer.LastSuccessAt = %#v, want newer than %v", peer.LastSuccessAt, oldSuccess)
	}

	quality, err := svc.GetClientQuality(context.Background())
	if err != nil {
		t.Fatalf("GetClientQuality() error = %v", err)
	}
	if quality.Sync.Backlog != 0 {
		t.Fatalf("quality.Sync.Backlog = %d, want 0", quality.Sync.Backlog)
	}
}

func TestNewSyncerAllowsLargePullBatch(t *testing.T) {
	svc := &Service{}
	syncer := NewSyncer(svc, time.Second, 50000)
	if syncer.limit != 50000 {
		t.Fatalf("limit = %d, want 50000", syncer.limit)
	}
}

func TestPullOpsRetriesSmallerBatchOnTimeout(t *testing.T) {
	var mu sync.Mutex
	var limits []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		fmt.Sscanf(r.URL.Query().Get("limit"), "%d", &limit)
		mu.Lock()
		limits = append(limits, limit)
		mu.Unlock()
		if limit > 10 {
			time.Sleep(80 * time.Millisecond)
			return
		}
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID: "hc-1",
			Ops:    []*store.HASyncOp{{Seq: 9, EntityType: EntitySystemSetting, EntityID: "llm_service_registry"}},
		})
	}))
	t.Cleanup(server.Close)

	syncer := NewSyncer(&Service{}, time.Second, 40)
	syncer.client = &http.Client{Timeout: 30 * time.Millisecond}
	got, err := syncer.pullOps(context.Background(), &PeerRuntimeState{NodeID: "hc-1", BaseURL: server.URL}, 0)
	if err != nil {
		t.Fatalf("pullOps: %v limits=%v", err, limits)
	}
	if got == nil || len(got.Ops) != 1 || got.Ops[0].Seq != 9 {
		t.Fatalf("got %#v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(limits) < 2 || limits[0] != 40 || limits[len(limits)-1] > 10 {
		t.Fatalf("limits = %v, want shrink from 40 down to <=10", limits)
	}
}

func TestPullOpsUsesPublicURLWhenBaseEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{NodeID: "hc-1", NextAfterSeq: 1})
	}))
	t.Cleanup(server.Close)
	syncer := NewSyncer(&Service{}, time.Second, 10)
	got, err := syncer.pullOps(context.Background(), &PeerRuntimeState{NodeID: "hc-1", PublicURL: server.URL}, 0)
	if err != nil {
		t.Fatalf("pullOps: %v", err)
	}
	if got == nil || got.NodeID != "hc-1" {
		t.Fatalf("got %#v", got)
	}
}

func TestSyncPeerAdvancesCursorFromEmptyResponseNextSeq(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID:       "hc-2",
			Ops:          []*store.HASyncOp{},
			NextAfterSeq: 250,
			HasMore:      false,
			MaxSeq:       250,
		})
	}))
	defer server.Close()

	peer := &PeerRuntimeState{NodeID: "hc-2", NodeName: "HubCenter 2", BaseURL: server.URL, Backlog: 20}
	cursors := &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{"hc-2": {PeerNodeID: "hc-2", LastPulledSeq: 200}}}
	svc := &Service{
		nodeID:  "hc-1",
		peers:   map[string]*PeerRuntimeState{"hc-2": peer},
		cursors: cursors,
		ops:     &fakeHASyncOpRepo{},
	}
	syncer := NewSyncer(svc, time.Second, 200)

	syncer.syncPeer(context.Background(), peer)

	got, err := cursors.Get(context.Background(), "hc-2")
	if err != nil {
		t.Fatalf("cursor Get() error = %v", err)
	}
	if got == nil || got.LastPulledSeq != 250 {
		t.Fatalf("LastPulledSeq = %#v, want 250", got)
	}
	if peer.Backlog != 0 {
		t.Fatalf("peer.Backlog = %d, want 0", peer.Backlog)
	}
}

func TestSyncPeerRecordsPullErrorInCursor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid cluster secret", http.StatusUnauthorized)
	}))
	defer server.Close()

	oldSuccess := time.Now().UTC().Add(-time.Hour)
	peer := &PeerRuntimeState{NodeID: "hc-2", NodeName: "HubCenter 2", BaseURL: server.URL}
	cursors := &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{"hc-2": {
		PeerNodeID:    "hc-2",
		LastPulledSeq: 200,
		LastSuccessAt: &oldSuccess,
	}}}
	svc := &Service{
		nodeID:  "hc-1",
		peers:   map[string]*PeerRuntimeState{"hc-2": peer},
		cursors: cursors,
		ops:     &fakeHASyncOpRepo{},
	}
	syncer := NewSyncer(svc, time.Second, 200)

	syncer.syncPeer(context.Background(), peer)

	got, err := cursors.Get(context.Background(), "hc-2")
	if err != nil {
		t.Fatalf("cursor Get() error = %v", err)
	}
	if got == nil || got.LastPulledSeq != 200 {
		t.Fatalf("LastPulledSeq = %#v, want 200", got)
	}
	if got.LastPulledAt == nil {
		t.Fatalf("LastPulledAt = nil, want pull attempt timestamp")
	}
	if got.LastSuccessAt == nil || !got.LastSuccessAt.Equal(oldSuccess) {
		t.Fatalf("LastSuccessAt = %#v, want preserved %v", got.LastSuccessAt, oldSuccess)
	}
	if got.LastError != "pull ops failed: 401 Unauthorized" {
		t.Fatalf("LastError = %q", got.LastError)
	}
}

func TestSyncAllSkipsPeerAlreadyRunning(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		n := requests
		mu.Unlock()
		switch n {
		case 1:
			close(firstStarted)
			<-releaseFirst
		case 2:
			close(secondStarted)
		}
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID:       "hc-2",
			Ops:          []*store.HASyncOp{},
			NextAfterSeq: 0,
			HasMore:      false,
			MaxSeq:       0,
		})
	}))
	defer server.Close()

	peer := &PeerRuntimeState{NodeID: "hc-2", NodeName: "HubCenter 2", BaseURL: server.URL}
	svc := &Service{
		nodeID:  "hc-1",
		peers:   map[string]*PeerRuntimeState{"hc-2": peer},
		cursors: &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{}},
		ops:     &fakeHASyncOpRepo{},
	}
	syncer := NewSyncer(svc, time.Second, 200)

	syncer.syncAll(context.Background())
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("first sync did not start")
	}
	syncer.syncAll(context.Background())
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	gotDuringFirst := requests
	mu.Unlock()
	if gotDuringFirst != 1 {
		t.Fatalf("requests while first sync is running = %d, want 1", gotDuringFirst)
	}

	close(releaseFirst)
	deadline := time.After(time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		syncer.syncAll(context.Background())
		select {
		case <-secondStarted:
			return
		case <-ticker.C:
			continue
		case <-deadline:
			t.Fatal("second sync did not start after first completed")
		}
	}
}

func TestSyncAllCapsConcurrentPeerSyncs(t *testing.T) {
	var mu sync.Mutex
	active := 0
	maxActive := 0
	requests := 0
	started := make(chan struct{}, 5)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		active++
		requests++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		started <- struct{}{}
		<-release
		mu.Lock()
		active--
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID:       "hc-peer",
			Ops:          []*store.HASyncOp{},
			NextAfterSeq: 0,
			HasMore:      false,
			MaxSeq:       0,
		})
	}))
	defer server.Close()

	peers := make(map[string]*PeerRuntimeState)
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("hc-peer-%d", i)
		peers[id] = &PeerRuntimeState{NodeID: id, NodeName: id, BaseURL: server.URL}
	}
	svc := &Service{
		nodeID:  "hc-1",
		peers:   peers,
		cursors: &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{}},
		ops:     &fakeHASyncOpRepo{},
	}
	syncer := NewSyncer(svc, time.Second, 200)
	syncer.slots = make(chan struct{}, 2)

	syncer.syncAll(context.Background())
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("sync did not reach concurrency cap")
		}
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	gotRequests := requests
	gotMaxActive := maxActive
	mu.Unlock()
	if gotRequests != 2 {
		t.Fatalf("requests before releasing slots = %d, want 2", gotRequests)
	}
	if gotMaxActive > 2 {
		t.Fatalf("max active syncs = %d, want <= 2", gotMaxActive)
	}
	close(release)
}

func TestPullOpsRetriesSmallerBatchOnTruncatedResponse(t *testing.T) {
	var mu sync.Mutex
	var limits []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		fmt.Sscanf(r.URL.Query().Get("limit"), "%d", &limit)
		mu.Lock()
		limits = append(limits, limit)
		mu.Unlock()
		if limit > 10 {
			// Larger than the shrunken client body limit set below, so the
			// client must detect truncation and retry with a smaller batch
			// instead of failing with "unexpected EOF" forever. Declaring
			// Content-Length covers the header pre-check path (what our
			// server and nginx both do for buffered responses).
			big := &PullOpsResponse{
				NodeID: "hc-1",
				Ops:    []*store.HASyncOp{{Seq: 1, EntityType: EntitySystemSetting, EntityID: strings.Repeat("x", 4096)}},
			}
			raw, _ := json.Marshal(big)
			w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
			_, _ = w.Write(raw)
			return
		}
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID: "hc-1",
			Ops:    []*store.HASyncOp{{Seq: 9, EntityType: EntitySystemSetting, EntityID: "llm_service_registry"}},
		})
	}))
	t.Cleanup(server.Close)

	syncer := NewSyncer(&Service{}, time.Second, 40)
	syncer.bodyLimit = 1024
	got, err := syncer.pullOps(context.Background(), &PeerRuntimeState{NodeID: "hc-1", BaseURL: server.URL}, 0)
	if err != nil {
		t.Fatalf("pullOps: %v limits=%v", err, limits)
	}
	if got == nil || len(got.Ops) != 1 || got.Ops[0].Seq != 9 {
		t.Fatalf("got %#v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(limits) != 2 || limits[0] != 40 || limits[1] != 10 {
		t.Fatalf("limits = %v, want [40 10]", limits)
	}
}

// Same scenario without a declared Content-Length (chunked transfer): the
// client must detect truncation while reading and still shrink the batch.
func TestPullOpsRetriesSmallerBatchOnChunkedTruncatedResponse(t *testing.T) {
	var mu sync.Mutex
	var limits []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		fmt.Sscanf(r.URL.Query().Get("limit"), "%d", &limit)
		mu.Lock()
		limits = append(limits, limit)
		mu.Unlock()
		if limit > 10 {
			big := &PullOpsResponse{
				NodeID: "hc-1",
				Ops:    []*store.HASyncOp{{Seq: 1, EntityType: EntitySystemSetting, EntityID: strings.Repeat("x", 4096)}},
			}
			_ = json.NewEncoder(w).Encode(big)
			return
		}
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{
			NodeID: "hc-1",
			Ops:    []*store.HASyncOp{{Seq: 9, EntityType: EntitySystemSetting, EntityID: "llm_service_registry"}},
		})
	}))
	t.Cleanup(server.Close)

	syncer := NewSyncer(&Service{}, time.Second, 40)
	syncer.bodyLimit = 1024
	got, err := syncer.pullOps(context.Background(), &PeerRuntimeState{NodeID: "hc-1", BaseURL: server.URL}, 0)
	if err != nil {
		t.Fatalf("pullOps: %v limits=%v", err, limits)
	}
	if got == nil || len(got.Ops) != 1 || got.Ops[0].Seq != 9 {
		t.Fatalf("got %#v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(limits) != 2 || limits[0] != 40 || limits[1] != 10 {
		t.Fatalf("limits = %v, want [40 10]", limits)
	}
}

func TestReadBodyWithLimitDetectsTruncation(t *testing.T) {
	data, truncated, err := readBodyWithLimit(strings.NewReader("hello"), 10)
	if err != nil || truncated || string(data) != "hello" {
		t.Fatalf("short body: data=%q truncated=%v err=%v", data, truncated, err)
	}
	_, truncated, err = readBodyWithLimit(strings.NewReader(strings.Repeat("x", 11)), 10)
	if err != nil || !truncated {
		t.Fatalf("over-limit body: truncated=%v err=%v", truncated, err)
	}
	// Body exactly at the limit is complete, not truncated.
	data, truncated, err = readBodyWithLimit(strings.NewReader(strings.Repeat("x", 10)), 10)
	if err != nil || truncated || len(data) != 10 {
		t.Fatalf("exact-limit body: len=%d truncated=%v err=%v", len(data), truncated, err)
	}
}

// Regression guard for the run18 finding (2026-09-25): over https the default
// Transport upgrades to HTTP/2, and a half-dead h2 connection wedges syncer
// goroutines forever. The HA client must pin ALPN to http/1.1 and set an
// independent response-header timeout so dead peers fail fast.
func TestNewHAHTTPClientForcesHTTP1(t *testing.T) {
	client := newHAHTTPClient(peerPullTimeout)
	wrapper, ok := client.Transport.(interface{ Base() *http.Transport })
	if !ok {
		t.Fatalf("Transport = %T, want Hub transport wrapper", client.Transport)
	}
	tr := wrapper.Base()
	protos := tr.TLSClientConfig.NextProtos
	for _, p := range protos {
		if p == "h2" {
			t.Fatalf("NextProtos = %v, must not offer h2", protos)
		}
	}
	if tr.ResponseHeaderTimeout <= 0 {
		t.Fatalf("ResponseHeaderTimeout = %v, want > 0", tr.ResponseHeaderTimeout)
	}
	if client.Timeout != peerPullTimeout {
		t.Fatalf("client.Timeout = %v, want %v", client.Timeout, peerPullTimeout)
	}
}

func TestSyncPeerAdaptiveIdleBackoffAndReset(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	unauthorized := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		fail := unauthorized
		mu.Unlock()
		if fail {
			http.Error(w, "invalid cluster secret", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(&PullOpsResponse{NodeID: "hc-2", Ops: []*store.HASyncOp{}, NextAfterSeq: 10, HasMore: false, MaxSeq: 10})
	}))
	defer server.Close()

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	peer := &PeerRuntimeState{NodeID: "hc-2", NodeName: "hc-2", BaseURL: server.URL}
	svc := &Service{
		nodeID:  "hc-1",
		peers:   map[string]*PeerRuntimeState{"hc-2": peer},
		cursors: &fakeHAPeerCursorRepo{items: map[string]*store.HAPeerCursor{"hc-2": {PeerNodeID: "hc-2", LastPulledSeq: 10}}},
		ops:     &fakeHASyncOpRepo{},
	}
	syncer := NewSyncer(svc, 5*time.Second, 200)
	syncer.nowFn = func() time.Time { return now }

	syncer.syncPeer(context.Background(), peer)
	if !syncer.peerSyncDue("hc-2", now) {
		t.Fatal("peer should remain due after first idle pass")
	}
	syncer.syncPeer(context.Background(), peer)
	if syncer.peerSyncDue("hc-2", now) {
		t.Fatal("peer should be backed off after second idle pass")
	}
	if syncer.peerSyncDue("hc-2", now.Add(10*time.Second-time.Millisecond)) {
		t.Fatal("peer should not be due just before the backoff window ends")
	}
	now = now.Add(10 * time.Second)
	if !syncer.peerSyncDue("hc-2", now) {
		t.Fatal("peer should be due when the backoff window ends")
	}
	syncer.syncPeer(context.Background(), peer)
	if syncer.peerSyncDue("hc-2", now.Add(19*time.Second)) {
		t.Fatal("peer should back off exponentially (second window = 20s)")
	}
	if !syncer.peerSyncDue("hc-2", now.Add(20*time.Second)) {
		t.Fatal("peer should be due after 20s")
	}

	mu.Lock()
	before := requests
	mu.Unlock()
	syncer.syncAll(context.Background())
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	after := requests
	mu.Unlock()
	if after != before {
		t.Fatalf("syncAll sent %d requests while peer was backed off", after-before)
	}

	mu.Lock()
	unauthorized = true
	mu.Unlock()
	now = now.Add(20 * time.Second)
	syncer.syncPeer(context.Background(), peer)
	if !syncer.peerSyncDue("hc-2", now) {
		t.Fatal("error should reset the idle backoff to the base interval")
	}
}

func TestPullOpsDecompressesGzipAcrossPooledReaders(t *testing.T) {
	resp := PullOpsResponse{
		NodeID: "hc-1",
		Ops:    []*store.HASyncOp{{Seq: 9, EntityType: EntitySystemSetting, EntityID: "llm_service_registry", PayloadJSON: strings.Repeat("x", 4096)}},
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(gz.Bytes())
	}))
	defer server.Close()

	syncer := NewSyncer(&Service{}, time.Second, 10)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := syncer.pullOps(context.Background(), &PeerRuntimeState{NodeID: "hc-1", BaseURL: server.URL}, 0)
			if err != nil {
				errs <- err
				return
			}
			if got == nil || len(got.Ops) != 1 || got.Ops[0].Seq != 9 {
				errs <- fmt.Errorf("unexpected response: %#v", got)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
