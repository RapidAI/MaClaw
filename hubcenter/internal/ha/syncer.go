package ha

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/httpgzip"
	"github.com/RapidAI/CodeClaw/corelib/lograte"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// haSyncLogLimiter samples repeated pull/apply diagnostics (P3-6): a stuck
// peer retries every sync interval and would otherwise print the same gap or
// apply failure line forever.
var haSyncLogLimiter = lograte.NewLimiter()

const (
	pullOpsResponseBodyLimit = 128 << 20
	maxPullBatchSize         = 50000
	maxConcurrentPeerSyncs   = 16
	peerPullTimeout          = 120 * time.Second
	// idlePullBackoffAfter is the number of consecutive empty pull passes
	// before the syncer skips ticks for an idle peer. The first idle pass
	// keeps the base cadence so a peer that just became quiet is not slowed
	// down early; every further idle pass doubles the delay up to
	// maxIdlePullInterval. Any pulled op or error resets to the base interval.
	idlePullBackoffAfter = 2
	maxIdlePullInterval  = 60 * time.Second
)

// errPullResponseBodyTooLarge reports that the pull response body reached the
// client's read limit, so the JSON payload is truncated and undecodable. The
// caller treats it like a timeout: shrink the batch limit and retry. This is
// what used to deadlock hc-1 for ~25h (2026-09-25): a backlog of ~1MB
// llm_official_class_head ops pushed the response past the limit, the
// LimitReader cut it mid-JSON, the decoder returned "unexpected EOF", and the
// retry loop — which only downgraded on timeout errors — kept requesting the
// same oversized batch forever while the peer's prune window deleted the ops
// behind the stuck cursor.
var errPullResponseBodyTooLarge = errors.New("pull ops response body exceeded limit")

type PullOpsResponse struct {
	NodeID       string            `json:"node_id"`
	Ops          []*store.HASyncOp `json:"ops"`
	NextAfterSeq int64             `json:"next_after_seq"`
	HasMore      bool              `json:"has_more"`
	MaxSeq       int64             `json:"max_seq"`
	// MinSeq is the oldest seq still present in the peer's op log. A cursor
	// below it means some ops were pruned before this node pulled them, so
	// the syncer fills the gap from snapshot heads.
	MinSeq   int64 `json:"min_seq"`
	Protocol int   `json:"protocol,omitempty"`
	// MetaOnly is true when Ops carries only headers (without PayloadJSON).
	// The syncer filters out already-applied/obsolete ops locally and fetches
	// payloads only for the remaining seqs.
	MetaOnly bool `json:"meta_only,omitempty"`
}

type peerIdleState struct {
	streak int
	nextAt time.Time
}

type Syncer struct {
	svc       *Service
	client    *http.Client
	interval  time.Duration
	limit     int
	bodyLimit int64
	slots     chan struct{}
	mu        sync.Mutex
	running   map[string]bool

	stateMu  sync.Mutex
	peerIdle map[string]*peerIdleState
	nowFn    func() time.Time
}

// newHAHTTPClient builds an HTTP client that cannot wedge on a half-dead
// HTTP/2 connection. Over https the default Transport negotiates h2 via ALPN;
// when the underlying connection dies silently (peer reboot, NAT timeout,
// cross-border path blackholed) h2 streams block forever — the request's
// Client.Timeout cancel does not reliably interrupt a wedged h2 roundTrip or
// body Read. Verified live 2026-09-25 (run18): two hubcenter syncer goroutines
// stuck >8min on one h2 connection with 45KB un-ACKed in the socket Send-Q,
// zero packets on the wire, no error surfaced anywhere.
// HTTP/1.1 uses one connection per request, so ResponseHeaderTimeout and
// Client.Timeout both fire deterministically and a dead connection fails
// fast instead of hanging the syncer goroutine (beginPeerSync then blocks
// that peer silently until the goroutine returns).
type haTransportError struct{ err error }

func (e haTransportError) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, e.err
}

func newHAHTTPClient(timeout time.Duration) *http.Client {
	tlsConfig, err := remote.HubTLSConfig()
	if err != nil {
		return &http.Client{Timeout: timeout, Transport: haTransportError{err: err}}
	}
	tlsConfig.NextProtos = []string{"http/1.1"}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
		// Independent cap on waiting for response headers: covers the
		// "request sent, peer never answers" half-open case.
		ResponseHeaderTimeout: 60 * time.Second,
		TLSClientConfig:       tlsConfig,
		// Pin ALPN to http/1.1 to avoid the wedged-h2 failure mode above.
		ForceAttemptHTTP2: false,
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     remote.NewHubTransport(transport),
		CheckRedirect: remote.SameOriginRedirect,
	}
}

func NewSyncer(svc *Service, interval time.Duration, limit int) *Syncer {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > maxPullBatchSize {
		limit = maxPullBatchSize
	}
	syncer := &Syncer{
		svc:       svc,
		client:    newHAHTTPClient(peerPullTimeout),
		interval:  interval,
		limit:     limit,
		bodyLimit: pullOpsResponseBodyLimit,
		slots:     make(chan struct{}, maxConcurrentPeerSyncs),
		running:   make(map[string]bool),
		peerIdle:  make(map[string]*peerIdleState),
		nowFn:     time.Now,
	}
	if svc != nil {
		svc.SetPeerRecoveredHook(func(nodeID string) {
			syncer.notePeerSyncOutcome(nodeID, false)
		})
	}
	return syncer
}

func (s *Syncer) Run(ctx context.Context) {
	if s == nil || s.svc == nil || s.svc.cursors == nil || s.svc.ops == nil {
		return
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	s.syncAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.syncAll(ctx)
		}
	}
}

func (s *Syncer) syncAll(ctx context.Context) {
	now := s.nowTime()
	for _, peer := range s.svc.listPeerStates() {
		peer := peer
		if peer == nil || !s.peerSyncDue(peer.NodeID, now) {
			continue
		}
		if !s.acquireSyncSlot() {
			continue
		}
		if !s.beginPeerSync(peer.NodeID) {
			s.releaseSyncSlot()
			continue
		}
		go func() {
			defer s.releaseSyncSlot()
			s.syncPeer(ctx, peer)
		}()
	}
}

func (s *Syncer) acquireSyncSlot() bool {
	if s == nil || s.slots == nil {
		return true
	}
	select {
	case s.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Syncer) releaseSyncSlot() {
	if s == nil || s.slots == nil {
		return
	}
	select {
	case <-s.slots:
	default:
	}
}

func (s *Syncer) beginPeerSync(nodeID string) bool {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = make(map[string]bool)
	}
	if s.running[nodeID] {
		return false
	}
	s.running[nodeID] = true
	return true
}

func (s *Syncer) endPeerSync(nodeID string) {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, nodeID)
}

func (s *Syncer) nowTime() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// peerSyncDue reports whether the peer's adaptive pull schedule allows another
// pass at now. Idle peers back off to at most maxIdlePullInterval; any pulled
// op or error resets the schedule to the base interval.
func (s *Syncer) peerSyncDue(nodeID string, now time.Time) bool {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" {
		return false
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st := s.peerIdle[nodeID]
	if st == nil || st.nextAt.IsZero() {
		return true
	}
	return !now.Before(st.nextAt)
}

func (s *Syncer) notePeerSyncOutcome(nodeID string, idle bool) {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" {
		return
	}
	now := s.nowTime()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.peerIdle == nil {
		s.peerIdle = make(map[string]*peerIdleState)
	}
	st := s.peerIdle[nodeID]
	if st == nil {
		st = &peerIdleState{}
		s.peerIdle[nodeID] = st
	}
	if !idle {
		st.streak = 0
		st.nextAt = time.Time{}
		return
	}
	st.streak++
	if st.streak < idlePullBackoffAfter {
		st.nextAt = time.Time{}
		return
	}
	base := s.interval
	if base <= 0 {
		base = 3 * time.Second
	}
	delay := base
	for i := 0; i < st.streak-idlePullBackoffAfter+1 && delay < maxIdlePullInterval; i++ {
		delay *= 2
	}
	if delay > maxIdlePullInterval {
		delay = maxIdlePullInterval
	}
	if delay < base {
		delay = base
	}
	st.nextAt = now.Add(delay)
}

func (s *Syncer) syncPeer(ctx context.Context, peer *PeerRuntimeState) {
	var nodeID string
	if peer != nil {
		nodeID = strings.TrimSpace(peer.NodeID)
	}
	idle := false
	progressed := false
	defer func() {
		if nodeID != "" {
			s.endPeerSync(nodeID)
		}
		s.notePeerSyncOutcome(nodeID, idle)
	}()
	if peer == nil || nodeID == "" || peerTransportURL(peer) == "" {
		return
	}
	cursor, err := s.svc.cursors.Get(ctx, peer.NodeID)
	if err != nil {
		s.svc.markPeerError(peer.NodeID, err.Error())
		s.recordPeerCursorError(ctx, peer.NodeID, 0, nil, err.Error())
		return
	}
	afterSeq := int64(0)
	if cursor != nil {
		afterSeq = cursor.LastPulledSeq
	}
	prunedRetries := 0
	const maxPrunedRetries = 2
	for {
		resp, err := s.pullOps(ctx, peer, afterSeq)
		if err != nil {
			s.svc.markPeerError(peer.NodeID, err.Error())
			s.recordPeerCursorError(ctx, peer.NodeID, afterSeq, cursor, err.Error())
			return
		}
		now := time.Now().UTC()
		if afterSeq+1 < resp.MinSeq {
			if haSyncLogLimiter.Allow(fmt.Sprintf("gap:%s:%d:%d", peer.NodeID, afterSeq, resp.MinSeq), 5*time.Minute) {
				log.Printf("[hubcenter][ha] peer %s op log gap: after_seq=%d min_seq=%d; trying snapshot catch-up", peer.NodeID, afterSeq, resp.MinSeq)
			}
			next, err := s.catchUpFromSnapshot(ctx, peer, afterSeq)
			if err != nil {
				s.svc.markPeerError(peer.NodeID, err.Error())
				s.recordPeerCursorError(ctx, peer.NodeID, afterSeq, cursor, err.Error())
				if haSyncLogLimiter.Allow(fmt.Sprintf("snap-catchup:%s:%d", peer.NodeID, afterSeq), 5*time.Minute) {
					log.Printf("[hubcenter][ha] snapshot catch-up from %s after_seq=%d: %v", peer.NodeID, afterSeq, err)
				}
				return
			}
			if next > afterSeq {
				progressed = true
				prunedRetries = 0
				afterSeq = next
				cursor, _ = s.svc.cursors.Get(ctx, peer.NodeID)
				continue
			}
			if haSyncLogLimiter.Allow(fmt.Sprintf("no-heads:%s:%d:%d", peer.NodeID, afterSeq, resp.MinSeq), 5*time.Minute) {
				log.Printf("[hubcenter][ha] peer %s has no snapshot heads for gap after_seq=%d min_seq=%d (last-write-wins state still converges from retained newest ops; append-only ops inside the gap are not replayed)", peer.NodeID, afterSeq, resp.MinSeq)
			}
		}
		if len(resp.Ops) == 0 {
			nextSeq := resp.NextAfterSeq
			if nextSeq < afterSeq {
				nextSeq = afterSeq
			}
			if effectiveSeq, err := s.svc.advancePeerCursorMonotonic(ctx, peer.NodeID, nextSeq, now); err == nil && effectiveSeq > nextSeq {
				nextSeq = effectiveSeq
			}
			backlog := int64(0)
			if resp.MaxSeq > nextSeq {
				backlog = resp.MaxSeq - nextSeq
			}
			s.svc.updatePeerSync(peer.NodeID, backlog)
			if backlog == 0 {
				s.svc.notePeerDispatchSynced(peer.NodeID)
				idle = !progressed
			}
			return
		}
		lastSeq := resp.Ops[len(resp.Ops)-1].Seq
		if resp.NextAfterSeq > lastSeq {
			lastSeq = resp.NextAfterSeq
		}
		if resp.MetaOnly {
			neededSeqs, filterErr := s.svc.FilterNeededRemoteOps(ctx, resp.Ops)
			if filterErr != nil {
				s.svc.markPeerError(peer.NodeID, filterErr.Error())
				s.recordPeerCursorError(ctx, peer.NodeID, afterSeq, cursor, filterErr.Error())
				return
			}
			if len(neededSeqs) > 0 {
				appliedThrough, prunedGap, fetchErr := s.fetchAndApplyMissingSeqs(ctx, peer, neededSeqs, resp.MaxSeq)
				if fetchErr != nil {
					if appliedThrough > afterSeq {
						progressed = true
						afterSeq = appliedThrough
						cursor, _ = s.svc.cursors.Get(ctx, peer.NodeID)
					}
					s.svc.markPeerError(peer.NodeID, fetchErr.Error())
					s.recordPeerCursorError(ctx, peer.NodeID, afterSeq, cursor, fetchErr.Error())
					if haSyncLogLimiter.Allow("fetch:"+peer.NodeID, time.Minute) {
						log.Printf("[hubcenter][ha] fetch/apply missing ops from %s after_seq=%d needed=%d: %v", peer.NodeID, afterSeq, len(neededSeqs), fetchErr)
					}
					return
				}
				if prunedGap {
					// One or more requested seqs were pruned between meta and fetch.
					// Re-enter the outer loop so either a fresh meta scan or snapshot catch-up runs.
					if appliedThrough > afterSeq {
						progressed = true
						prunedRetries = 0
						afterSeq = appliedThrough
						cursor, _ = s.svc.cursors.Get(ctx, peer.NodeID)
						continue
					}
					prunedRetries++
					if prunedRetries <= maxPrunedRetries {
						continue
					}
					errMsg := fmt.Sprintf("peer %s pruned requested ops repeatedly after_seq=%d", peer.NodeID, afterSeq)
					s.svc.markPeerError(peer.NodeID, errMsg)
					s.recordPeerCursorError(ctx, peer.NodeID, afterSeq, cursor, errMsg)
					return
				}
			}
		} else {
			if err := s.svc.ApplyRemoteOps(ctx, resp.Ops); err != nil {
				// Persist and log: a failing apply aborts the whole batch and the
				// cursor stops advancing, so without this the peer silently falls
				// behind forever (hc-1 sat ~51k ops / ~10h behind for days).
				s.svc.markPeerError(peer.NodeID, err.Error())
				s.recordPeerCursorError(ctx, peer.NodeID, afterSeq, cursor, err.Error())
				if haSyncLogLimiter.Allow("apply:"+peer.NodeID, time.Minute) {
					log.Printf("[hubcenter][ha] apply pulled ops from %s after_seq=%d count=%d: %v", peer.NodeID, afterSeq, len(resp.Ops), err)
				}
				return
			}
		}
		progressed = true
		prunedRetries = 0
		effectiveSeq, err := s.svc.advancePeerCursorMonotonic(ctx, peer.NodeID, lastSeq, now)
		if err != nil {
			s.svc.markPeerError(peer.NodeID, err.Error())
			return
		}
		if effectiveSeq > lastSeq {
			lastSeq = effectiveSeq
		}
		cursor = &store.HAPeerCursor{PeerNodeID: peer.NodeID, LastPulledSeq: lastSeq, LastPulledAt: &now, LastSuccessAt: &now}
		backlog := int64(0)
		if resp.MaxSeq > lastSeq {
			backlog = resp.MaxSeq - lastSeq
		}
		s.svc.updatePeerSync(peer.NodeID, backlog)
		afterSeq = lastSeq
		if !resp.HasMore {
			if backlog == 0 {
				s.svc.notePeerDispatchSynced(peer.NodeID)
			}
			return
		}
	}
}

// fetchAndApplyMissingSeqs fetches payloads only for the seqs missing locally
// (identified during meta-first pull), applies them, and advances the cursor
// incrementally if a large response is split across byte-budgeted chunks.
func (s *Syncer) fetchAndApplyMissingSeqs(ctx context.Context, peer *PeerRuntimeState, neededSeqs []int64, peerMaxSeq int64) (appliedThrough int64, prunedGap bool, err error) {
	remaining := neededSeqs
	for len(remaining) > 0 {
		fetchResp, err := s.fetchOpsBySeqs(ctx, peer, remaining)
		if err != nil {
			return appliedThrough, false, err
		}
		firstWanted := remaining[0]
		if len(fetchResp.Ops) == 0 {
			// Wanted seqs disappeared between meta pull and fetch (either via
			// retention truncation or superseded LWW op pruning). Signal a
			// bounded re-scan in syncPeer instead of marking the peer errored.
			return appliedThrough, true, nil
		}
		if fetchResp.Ops[0].Seq > firstWanted {
			return appliedThrough, true, nil
		}
		if err := s.svc.ApplyRemoteOps(ctx, fetchResp.Ops); err != nil {
			return appliedThrough, false, err
		}
		lastFetched := fetchResp.Ops[len(fetchResp.Ops)-1].Seq
		// Check whether any wanted seq at or below lastFetched was pruned mid-flight.
		returned := make(map[int64]struct{}, len(fetchResp.Ops))
		for _, op := range fetchResp.Ops {
			if op != nil {
				returned[op.Seq] = struct{}{}
			}
		}
		for _, seq := range remaining {
			if seq > lastFetched {
				break
			}
			if _, ok := returned[seq]; !ok {
				return appliedThrough, true, nil
			}
		}
		now := time.Now().UTC()
		effectiveSeq, err := s.svc.advancePeerCursorMonotonic(ctx, peer.NodeID, lastFetched, now)
		if err != nil {
			return appliedThrough, false, err
		}
		if effectiveSeq > lastFetched {
			lastFetched = effectiveSeq
		}
		appliedThrough = lastFetched
		backlog := int64(0)
		maxSeq := fetchResp.MaxSeq
		if peerMaxSeq > maxSeq {
			maxSeq = peerMaxSeq
		}
		if maxSeq > lastFetched {
			backlog = maxSeq - lastFetched
		}
		s.svc.updatePeerSync(peer.NodeID, backlog)

		nextIdx := 0
		for nextIdx < len(remaining) && remaining[nextIdx] <= lastFetched {
			nextIdx++
		}
		remaining = remaining[nextIdx:]
	}
	return appliedThrough, false, nil
}

func (s *Syncer) fetchOpsBySeqs(ctx context.Context, peer *PeerRuntimeState, seqs []int64) (*PullOpsResponse, error) {
	chunk := len(seqs)
	for {
		out, err := s.fetchOpsBySeqsOnce(ctx, peer, seqs[:chunk])
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil || !isHAPullShrinkable(err) || chunk <= 1 {
			return nil, err
		}
		next := chunk / 4
		if next < 1 {
			next = 1
		}
		chunk = next
	}
}

func (s *Syncer) fetchOpsBySeqsOnce(ctx context.Context, peer *PeerRuntimeState, seqs []int64) (*PullOpsResponse, error) {
	base := peerTransportURL(peer)
	if base == "" {
		return nil, fmt.Errorf("no URL for hubcenter node %s", peer.NodeID)
	}
	body, err := json.Marshal(struct {
		Seqs []int64 `json:"seqs"`
	}{Seqs: seqs})
	if err != nil {
		return nil, err
	}
	wireBody := body
	compressed := false
	var gzBuf *bytes.Buffer
	if len(body) >= haPushGzipMinBytes {
		gzBuf = haMarshalBufferPool.Get().(*bytes.Buffer)
		gzBuf.Reset()
		zw := haPushGzipWriterPool.Get().(*gzip.Writer)
		zw.Reset(gzBuf)
		_, werr := zw.Write(body)
		cerr := zw.Close()
		zw.Reset(io.Discard)
		haPushGzipWriterPool.Put(zw)
		if werr == nil && cerr == nil && gzBuf.Len() > 0 && gzBuf.Len() < len(body) {
			wireBody = gzBuf.Bytes()
			compressed = true
		} else {
			putHAMarshalBuffer(gzBuf)
			gzBuf = nil
		}
	}
	if gzBuf != nil {
		defer putHAMarshalBuffer(gzBuf)
	}
	u := base + "/api/internal/ha/ops/fetch"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(wireBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", httpgzip.DefaultClientAcceptEncoding)
	req.Header.Set(ProtocolHeader, strconv.Itoa(ProtocolVersion))
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if secret := strings.TrimSpace(s.svc.ClusterSecret()); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if err := s.svc.SignPeerRequestWithBody(req, wireBody); err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch ops failed: %s", resp.Status)
	}
	return s.decodePullResponse(resp, len(seqs))
}

func (s *Syncer) recordPeerCursorError(ctx context.Context, nodeID string, lastSeq int64, cursor *store.HAPeerCursor, msg string) {
	if s == nil || s.svc == nil || s.svc.cursors == nil || strings.TrimSpace(nodeID) == "" {
		return
	}
	now := time.Now().UTC()
	s.svc.cursorMu.Lock()
	defer s.svc.cursorMu.Unlock()
	if current, err := s.svc.cursors.Get(ctx, nodeID); err == nil && current != nil {
		cursor = current
	}
	if cursor != nil {
		if cursor.LastPulledSeq > lastSeq {
			lastSeq = cursor.LastPulledSeq
		}
		_ = s.svc.cursors.Upsert(ctx, &store.HAPeerCursor{
			PeerNodeID:    nodeID,
			LastPulledSeq: lastSeq,
			LastPulledAt:  &now,
			LastSuccessAt: cursor.LastSuccessAt,
			LastError:     strings.TrimSpace(msg),
		})
		return
	}
	_ = s.svc.cursors.Upsert(ctx, &store.HAPeerCursor{
		PeerNodeID:    nodeID,
		LastPulledSeq: lastSeq,
		LastPulledAt:  &now,
		LastError:     strings.TrimSpace(msg),
	})
}

func (s *Syncer) pullOps(ctx context.Context, peer *PeerRuntimeState, afterSeq int64) (*PullOpsResponse, error) {
	limit := s.limit
	if limit <= 0 {
		limit = 200
	}
	for {
		out, err := s.pullOpsWithLimit(ctx, peer, afterSeq, limit)
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil || !isHAPullShrinkable(err) || limit <= 1 {
			return nil, err
		}
		next := limit / 4
		if next < 1 {
			next = 1
		}
		if errors.Is(err, errPullResponseBodyTooLarge) && haSyncLogLimiter.Allow(fmt.Sprintf("body-too-large:%s:%d", peer.NodeID, limit), 5*time.Minute) {
			log.Printf("[hubcenter][ha] pull from %s response body too large (batch limit=%d), shrinking to %d", peer.NodeID, limit, next)
		}
		limit = next
	}
}

func (s *Syncer) pullOpsWithLimit(ctx context.Context, peer *PeerRuntimeState, afterSeq int64, limit int) (*PullOpsResponse, error) {
	return s.pullPath(ctx, peer, "/api/internal/ha/ops", afterSeq, limit)
}

func (s *Syncer) pullSnapshot(ctx context.Context, peer *PeerRuntimeState, afterSeq int64, limit int) (*PullOpsResponse, error) {
	return s.pullPath(ctx, peer, "/api/internal/ha/snapshot", afterSeq, limit)
}

func (s *Syncer) pullPath(ctx context.Context, peer *PeerRuntimeState, path string, afterSeq int64, limit int) (*PullOpsResponse, error) {
	base := peerTransportURL(peer)
	if base == "" {
		return nil, fmt.Errorf("no URL for hubcenter node %s", peer.NodeID)
	}
	q := url.Values{}
	q.Set("after_seq", strconv.FormatInt(afterSeq, 10))
	q.Set("limit", strconv.Itoa(limit))
	q.Set("ack_seq", strconv.FormatInt(afterSeq, 10))
	if s != nil && s.svc != nil && strings.TrimSpace(s.svc.NodeID()) != "" {
		q.Set("node_id", s.svc.NodeID())
	}
	u := base + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", httpgzip.DefaultClientAcceptEncoding)
	req.Header.Set(ProtocolHeader, strconv.Itoa(ProtocolVersion))
	if secret := strings.TrimSpace(s.svc.ClusterSecret()); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if err := s.svc.SignPeerRequest(req); err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pull ops failed: %s", resp.Status)
	}
	return s.decodePullResponse(resp, limit)
}

func (s *Syncer) decodePullResponse(resp *http.Response, limit int) (*PullOpsResponse, error) {
	// Fast path: a declared Content-Length over the limit proves truncation
	// without reading anything. Our own server and nginx both set the header
	// for buffered responses, so the oversized-pull case (138MB observed via
	// nginx, 2026-09-25) fails here instead of after downloading 128MiB.
	// Chunked responses (-1) fall through to readBodyWithLimit below.
	if resp.ContentLength > s.pullBodyLimit() {
		return nil, fmt.Errorf("%w: content-length=%d limit=%d batch=%d", errPullResponseBodyTooLarge, resp.ContentLength, s.pullBodyLimit(), limit)
	}
	// Read the body with explicit truncation detection: if the response
	// reaches the byte limit there is more data behind it, so the JSON is
	// incomplete. Instead of letting the decoder fail with a bare
	// "unexpected EOF" (which the retry loop cannot distinguish from a
	// genuine protocol error), surface a typed error the loop can act on.
	body, truncated, err := readBodyWithLimit(resp.Body, s.pullBodyLimit())
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, fmt.Errorf("%w: limit=%d batch=%d", errPullResponseBodyTooLarge, s.pullBodyLimit(), limit)
	}
	var out PullOpsResponse
	if ce := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))); ce != "" && ce != "identity" {
		decoded, decErr := httpgzip.DecompressPayloadWithLimit(body, ce, s.pullBodyLimit())
		if decErr != nil {
			if errors.Is(decErr, httpgzip.ErrDecompressedTooLarge) {
				return nil, fmt.Errorf("%w: decompressed limit=%d batch=%d", errPullResponseBodyTooLarge, s.pullBodyLimit(), limit)
			}
			return nil, decErr
		}
		if err := json.Unmarshal(decoded, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// catchUpFromSnapshot applies compacted entity heads when the op log was
// truncated below this node's cursor.
func (s *Syncer) catchUpFromSnapshot(ctx context.Context, peer *PeerRuntimeState, afterSeq int64) (int64, error) {
	if s == nil || s.svc == nil || peer == nil {
		return afterSeq, nil
	}
	limit := s.limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	for pages := 0; pages < 10000; pages++ {
		snap, err := s.pullSnapshot(ctx, peer, afterSeq, limit)
		if err != nil {
			if isSnapshotMissing(err) {
				return afterSeq, nil
			}
			return afterSeq, err
		}
		if len(snap.Ops) == 0 {
			return afterSeq, nil
		}
		if err := s.svc.ApplyRemoteOps(ctx, snap.Ops); err != nil {
			return afterSeq, err
		}
		last := snap.Ops[len(snap.Ops)-1].Seq
		if last <= afterSeq {
			return afterSeq, nil
		}
		now := time.Now().UTC()
		effectiveSeq, err := s.svc.advancePeerCursorMonotonic(ctx, peer.NodeID, last, now)
		if err != nil {
			return afterSeq, err
		}
		if effectiveSeq > last {
			last = effectiveSeq
		}
		afterSeq = last
		if !snap.HasMore {
			return afterSeq, nil
		}
	}
	return afterSeq, fmt.Errorf("snapshot catch-up did not finish")
}

func isSnapshotMissing(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "404")
}

// readBodyWithLimit reads r fully but reports whether the limit cut the
// stream short. It reads up to limit+1 bytes so a body exactly at the limit
// is not misclassified as truncated.
func readBodyWithLimit(r io.Reader, limit int64) ([]byte, bool, error) {
	if limit <= 0 {
		limit = pullOpsResponseBodyLimit
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

func (s *Syncer) pullBodyLimit() int64 {
	if s == nil || s.bodyLimit <= 0 {
		return pullOpsResponseBodyLimit
	}
	return s.bodyLimit
}

// isHAPullShrinkable reports whether retrying the pull with a smaller batch
// could succeed. Timeouts and oversized responses both qualify: a smaller
// batch produces a smaller payload and a shorter transfer. Plain HTTP errors
// (401, 404) and refused connections do not — shrinking cannot fix those.
// "unexpected EOF" is kept as a belt-and-braces match for intermediaries
// (nginx, proxies) cutting the stream before our own limit triggers.
func isHAPullShrinkable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errPullResponseBodyTooLarge) || isHAPullTimeout(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unexpected eof")
}

func isHAPullTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded")
}
