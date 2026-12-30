package coord

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

var (
	// ErrQuorumNotReached is returned when fewer than floor(V/2)+1 voters grant a lease.
	ErrQuorumNotReached = errors.New("quorum not reached for lease")
	// ErrLeaseBusy is returned when another live node holds a valid unexpired lease.
	ErrLeaseBusy = errors.New("lease currently held by another node")
)

// VoterEndpoint identifies one voting participant (a shard replica or a 2-node Witness).
type VoterEndpoint struct {
	NodeID       string
	AdvertiseURL string
	VotePath     string // optional override; defaults to "/api/internal/cluster/lease/vote"
	AuthToken    string // optional Bearer / X-Hub-Secret credential for external HubCenter Witness
	IsWitness    bool
}

// LeaseVoteRequest is the synchronous RPC payload for /api/internal/cluster/lease/vote.
// (Temporary HTTP wire framing only — never persisted as JSON.)
type LeaseVoteRequest struct {
	ClusterID    string `json:"cluster_id"`
	LeaseKey     string `json:"lease_key"`
	CandidateID  string `json:"candidate_id"`
	FencingToken int64  `json:"fencing_token"`
	TTLMs        int64  `json:"ttl_ms"`
	Release      bool   `json:"release,omitempty"`
}

// LeaseVoteResponse is returned by each voter.
type LeaseVoteResponse struct {
	Granted      bool   `json:"granted"`
	OwnerNodeID  string `json:"owner_node_id,omitempty"`
	FencingToken int64  `json:"fencing_token"`
	RemainingMs  int64  `json:"remaining_ms,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// HeldLease describes a lease currently held by this local node.
type HeldLease struct {
	LeaseKey        string
	FencingToken    int64
	TTLMs           int64
	AcquiredMonoMs  int64
	SafeUntilMonoMs int64 // AcquiredMonoMs + TTLMs - GuardMs
}

// LeaseConfig configures Quorum Lease timing and voting topology.
type LeaseConfig struct {
	ClusterID       string
	SelfNodeID      string
	TTL             time.Duration // default 15s
	RenewInterval   time.Duration // default 5s
	GuardWindow     time.Duration // default 2s (stop service before TTL expires!)
	VoteTimeout     time.Duration // default 1.5s
	Clock           wire.Clock
	Transport       wire.Transport
	Voters          func() []VoterEndpoint
	Lifecycle       *LifecycleController
}

// LeaseManager implements split-brain-free synchronous Quorum Leases with monotonic
// clocks, fencing tokens, 2-node Witness support, and automatic drop on Isolated/Draining.
type LeaseManager struct {
	cfg           LeaseConfig
	writeDB       *sql.DB
	readDB        *sql.DB
	bootEpoch     int64
	bootMono      int64
	witnessClient *http.Client

	voteMu sync.Mutex // serializes local vote checks

	heldMu sync.RWMutex
	held   map[string]*HeldLease
	cancel map[string]context.CancelFunc

	tokenMu  sync.Mutex
	maxToken map[string]int64
}

// NewLeaseManager creates a LeaseManager backed by cluster_lease_votes.
func NewLeaseManager(writeDB, readDB *sql.DB, cfg LeaseConfig) *LeaseManager {
	if readDB == nil {
		readDB = writeDB
	}
	if cfg.Clock == nil {
		cfg.Clock = wire.NewRealClock()
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 15 * time.Second
	}
	if cfg.RenewInterval <= 0 {
		cfg.RenewInterval = cfg.TTL / 3
	}
	if cfg.GuardWindow <= 0 {
		guard := 2 * time.Second
		if sixth := cfg.TTL / 6; sixth > 0 && sixth < guard {
			guard = sixth
		}
		cfg.GuardWindow = guard
	}
	if cfg.VoteTimeout <= 0 {
		cfg.VoteTimeout = 1500 * time.Millisecond
	}
	lm := &LeaseManager{
		cfg:           cfg,
		writeDB:       writeDB,
		readDB:        readDB,
		bootEpoch:     cfg.Clock.NowMilli(),
		bootMono:      cfg.Clock.MonoMilli(),
		witnessClient: wire.NewHTTP11Client(cfg.VoteTimeout+time.Second, nil),
		held:          make(map[string]*HeldLease),
		cancel:        make(map[string]context.CancelFunc),
		maxToken:      make(map[string]int64),
	}
	// Preload highest known fencing tokens from cluster_lease_votes so a cold restart
	// never wastes an acquisition round with a stale token <= persisted fencing_token.
	if readDB != nil {
		if rows, err := readDB.Query(`SELECT lease_key, fencing_token FROM cluster_lease_votes`); err == nil {
			for rows.Next() {
				var k string
				var tok int64
				if rows.Scan(&k, &tok) == nil && tok > lm.maxToken[k] {
					lm.maxToken[k] = tok
				}
			}
			rows.Close()
		}
	}
	if cfg.Lifecycle != nil {
		cfg.Lifecycle.OnIsolated(func() {
			lm.DropAllLocalLeases()
		})
	}
	return lm
}

// HandleVote evaluates and persists a single voter's decision using local monotonic time.
// Safe across restarts: persisted votes from a previous boot_epoch are conservatively
// treated as unexpired until ttl_ms elapses after bootMono!
func (lm *LeaseManager) HandleVote(ctx context.Context, req LeaseVoteRequest) LeaseVoteResponse {
	req.ClusterID = strings.TrimSpace(req.ClusterID)
	req.LeaseKey = strings.TrimSpace(req.LeaseKey)
	req.CandidateID = strings.TrimSpace(req.CandidateID)
	if req.LeaseKey == "" || req.CandidateID == "" {
		return LeaseVoteResponse{Granted: false, Reason: "invalid request"}
	}
	lm.voteMu.Lock()
	defer lm.voteMu.Unlock()

	nowMono := lm.cfg.Clock.MonoMilli()
	nowWall := lm.cfg.Clock.NowMilli()

	var curOwner string
	var curToken, curTTL, curEpoch, curGrantedMono int64
	err := lm.readDB.QueryRowContext(ctx, `
		SELECT owner_node_id, fencing_token, ttl_ms, boot_epoch, granted_mono_ms
		FROM cluster_lease_votes WHERE lease_key = ?
	`, req.LeaseKey).Scan(&curOwner, &curToken, &curTTL, &curEpoch, &curGrantedMono)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LeaseVoteResponse{Granted: false, Reason: err.Error()}
	}
	hasExisting := err == nil

	var remainingMs int64
	if hasExisting && curTTL > 0 {
		var elapsed int64
		if curEpoch == lm.bootEpoch {
			elapsed = nowMono - curGrantedMono
		} else {
			// Previous boot: conservatively wait full TTL after current process boot.
			elapsed = nowMono - lm.bootMono
		}
		if elapsed < curTTL {
			remainingMs = curTTL - elapsed
		}
	}

	// Explicit release from current holder (used by Graceful Drain for <100ms handoff).
	// Keep the row with owner_node_id='' and ttl_ms=0 so fencing_token monotonicity is
	// strictly preserved on disk across restarts (never regresses back to token=1).
	if req.Release {
		if hasExisting && curOwner == req.CandidateID && req.FencingToken >= curToken {
			if _, updErr := lm.writeDB.ExecContext(ctx, `
				UPDATE cluster_lease_votes
				SET owner_node_id = '', fencing_token = MAX(fencing_token, ?), ttl_ms = 0
				WHERE lease_key = ?
			`, req.FencingToken, req.LeaseKey); updErr != nil {
				return LeaseVoteResponse{Granted: false, Reason: updErr.Error()}
			}
			lm.noteMaxToken(req.LeaseKey, req.FencingToken)
			return LeaseVoteResponse{Granted: true, FencingToken: req.FencingToken}
		}
		return LeaseVoteResponse{Granted: false, OwnerNodeID: curOwner, FencingToken: curToken, RemainingMs: remainingMs, Reason: "not current owner"}
	}

	if req.TTLMs <= 0 {
		req.TTLMs = lm.cfg.TTL.Milliseconds()
	}

	// Determine whether vote may be granted:
	// 1. No active vote, OR active vote expired AND token strictly greater than curToken
	// 2. Same owner renewing with fencing_token >= curToken
	canGrant := false
	if !hasExisting {
		canGrant = req.FencingToken > 0
	} else if curOwner == req.CandidateID && req.FencingToken >= curToken {
		canGrant = true
	} else if remainingMs <= 0 && req.FencingToken > curToken {
		canGrant = true
	}

	if !canGrant {
		return LeaseVoteResponse{
			Granted:      false,
			OwnerNodeID:  curOwner,
			FencingToken: curToken,
			RemainingMs:  remainingMs,
			Reason:       "held by active owner or stale token",
		}
	}

	_, execErr := lm.writeDB.ExecContext(ctx, `
		INSERT INTO cluster_lease_votes (lease_key, owner_node_id, fencing_token, ttl_ms, boot_epoch, granted_mono_ms, granted_wall_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(lease_key) DO UPDATE SET
			owner_node_id = excluded.owner_node_id,
			fencing_token = excluded.fencing_token,
			ttl_ms = excluded.ttl_ms,
			boot_epoch = excluded.boot_epoch,
			granted_mono_ms = excluded.granted_mono_ms,
			granted_wall_ms = excluded.granted_wall_ms
	`, req.LeaseKey, req.CandidateID, req.FencingToken, req.TTLMs, lm.bootEpoch, nowMono, nowWall)
	if execErr != nil {
		return LeaseVoteResponse{Granted: false, Reason: execErr.Error()}
	}

	lm.noteMaxToken(req.LeaseKey, req.FencingToken)
	return LeaseVoteResponse{
		Granted:      true,
		OwnerNodeID:  req.CandidateID,
		FencingToken: req.FencingToken,
		RemainingMs:  req.TTLMs,
	}
}

func (lm *LeaseManager) noteMaxToken(key string, tok int64) {
	lm.tokenMu.Lock()
	if tok > lm.maxToken[key] {
		lm.maxToken[key] = tok
	}
	lm.tokenMu.Unlock()
}

func (lm *LeaseManager) nextToken(key string) int64 {
	lm.tokenMu.Lock()
	defer lm.tokenMu.Unlock()
	lm.maxToken[key]++
	return lm.maxToken[key]
}

func (lm *LeaseManager) callVoter(ctx context.Context, v VoterEndpoint, reqBody []byte) (LeaseVoteResponse, error) {
	votePath := strings.TrimSpace(v.VotePath)
	if votePath == "" {
		votePath = "/api/internal/cluster/lease/vote"
	}
	// External Witness (e.g. HubCenter /api/hubs/{id}/cluster/witness/vote) authenticates
	// via Bearer / X-Hub-Secret rather than internal cluster peer Ed25519 keys.
	if v.IsWitness && strings.TrimSpace(v.AuthToken) != "" {
		fullURL := strings.TrimRight(v.AdvertiseURL, "/") + "/" + strings.TrimLeft(votePath, "/")
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(reqBody))
		if err != nil {
			return LeaseVoteResponse{}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+v.AuthToken)
		httpReq.Header.Set("X-Hub-Secret", v.AuthToken)
		resp, err := lm.witnessClient.Do(httpReq)
		if err != nil {
			return LeaseVoteResponse{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return LeaseVoteResponse{}, err
		}
		if resp.StatusCode != http.StatusOK {
			return LeaseVoteResponse{}, fmt.Errorf("witness %s status %d", v.NodeID, resp.StatusCode)
		}
		var vr LeaseVoteResponse
		if err := json.Unmarshal(body, &vr); err != nil {
			return LeaseVoteResponse{}, err
		}
		return vr, nil
	}
	if lm.cfg.Transport == nil || v.AdvertiseURL == "" {
		return LeaseVoteResponse{}, errors.New("no transport")
	}
	httpResp, err := lm.cfg.Transport.Do(ctx, v.NodeID, v.AdvertiseURL, http.MethodPost, votePath, reqBody, "application/json")
	if err != nil {
		return LeaseVoteResponse{}, err
	}
	if httpResp.StatusCode != http.StatusOK {
		return LeaseVoteResponse{}, fmt.Errorf("voter %s status %d", v.NodeID, httpResp.StatusCode)
	}
	var vr LeaseVoteResponse
	if err := json.Unmarshal(httpResp.Body, &vr); err != nil {
		return LeaseVoteResponse{}, err
	}
	return vr, nil
}

// AcquireOrRenew attempts to acquire or renew leaseKey by obtaining synchronous votes
// from a strict majority (floor(V/2)+1) of voters.
func (lm *LeaseManager) AcquireOrRenew(ctx context.Context, leaseKey string) (*HeldLease, error) {
	if lm.cfg.Lifecycle != nil && !lm.cfg.Lifecycle.CanAcceptSensitiveWrite() {
		return nil, fmt.Errorf("%w: node state=%s", ErrQuorumNotReached, lm.cfg.Lifecycle.State())
	}

	var rawVoters []VoterEndpoint
	if lm.cfg.Voters != nil {
		rawVoters = lm.cfg.Voters()
	} else if lm.cfg.SelfNodeID != "" {
		// Standalone single-node LeaseManager without an external Voters callback.
		rawVoters = []VoterEndpoint{{NodeID: lm.cfg.SelfNodeID}}
	}

	// Deduplicate voters by NodeID and split self vs remote voters so duplicate entries
	// or non-voter roles (gateway_edge / worker) can never distort quorum math.
	seen := make(map[string]struct{}, len(rawVoters))
	remoteVoters := make([]VoterEndpoint, 0, len(rawVoters))
	selfIsVoter := false
	for _, v := range rawVoters {
		if v.NodeID == "" {
			continue
		}
		if _, dup := seen[v.NodeID]; dup {
			continue
		}
		seen[v.NodeID] = struct{}{}
		if v.NodeID == lm.cfg.SelfNodeID {
			selfIsVoter = true
		} else {
			remoteVoters = append(remoteVoters, v)
		}
	}
	totalVoters := len(seen)
	if totalVoters == 0 {
		return nil, ErrQuorumNotReached
	}
	quorum := totalVoters/2 + 1

	// Reuse existing fencing token on active renewal; allocate a new monotonic token on
	// initial acquisition or after an expired prior lease.
	lm.heldMu.RLock()
	existing := lm.held[leaseKey]
	lm.heldMu.RUnlock()

	isRenewal := existing != nil && lm.cfg.Clock.MonoMilli() < existing.SafeUntilMonoMs
	ttlMs := lm.cfg.TTL.Milliseconds()

	for attempt := 0; attempt < 2; attempt++ {
		var token int64
		if isRenewal && attempt == 0 {
			token = existing.FencingToken
		} else {
			token = lm.nextToken(leaseKey)
		}

		startMono := lm.cfg.Clock.MonoMilli()
		req := LeaseVoteRequest{
			ClusterID:    lm.cfg.ClusterID,
			LeaseKey:     leaseKey,
			CandidateID:  lm.cfg.SelfNodeID,
			FencingToken: token,
			TTLMs:        ttlMs,
		}

		voteCtx, cancel := context.WithTimeout(ctx, lm.cfg.VoteTimeout)

		granted := 0
		busySeen := false
		staleTokenSeen := false
		localGranted := false

		// Cast local vote synchronously first (in-process SQLite, zero goroutine race with rollback).
		if selfIsVoter {
			localResp := lm.HandleVote(voteCtx, req)
			if localResp.FencingToken > 0 {
				lm.noteMaxToken(leaseKey, localResp.FencingToken)
			}
			if localResp.Granted {
				granted++
				localGranted = true
			} else if localResp.OwnerNodeID != "" && localResp.OwnerNodeID != lm.cfg.SelfNodeID && localResp.RemainingMs > 0 {
				busySeen = true
			} else if localResp.RemainingMs <= 0 && localResp.FencingToken >= token {
				staleTokenSeen = true
			}
		}

		// Query remote voters only if quorum is not already decided.
		if granted < quorum && granted+len(remoteVoters) >= quorum && len(remoteVoters) > 0 {
			type voteOutcome struct {
				resp LeaseVoteResponse
				err  error
			}
			ch := make(chan voteOutcome, len(remoteVoters))
			reqBody, _ := json.Marshal(req)

			for _, v := range remoteVoters {
				v := v
				go func() {
					vr, err := lm.callVoter(voteCtx, v, reqBody)
					if err != nil {
						ch <- voteOutcome{err: err}
						return
					}
					ch <- voteOutcome{resp: vr}
				}()
			}

			for i := 0; i < len(remoteVoters); i++ {
				out := <-ch
				if out.err == nil {
					if out.resp.FencingToken > 0 {
						lm.noteMaxToken(leaseKey, out.resp.FencingToken)
					}
					if out.resp.Granted {
						granted++
					} else if out.resp.OwnerNodeID != "" && out.resp.OwnerNodeID != lm.cfg.SelfNodeID && out.resp.RemainingMs > 0 {
						busySeen = true
					} else if out.resp.RemainingMs <= 0 && out.resp.FencingToken >= token {
						staleTokenSeen = true
					}
				}
				// Short-circuit as soon as quorum is achieved OR mathematically unreachable so
				// one dead/blackholed voter never stalls lease acquire/renew for VoteTimeout.
				if granted >= quorum {
					cancel()
					break
				}
				remaining := len(remoteVoters) - 1 - i
				if granted+remaining < quorum {
					cancel()
					break
				}
			}
		}
		cancel()

		if granted < quorum {
			// Release our local speculative vote if we voted locally for a newly allocated token
			// so a legitimate peer isn't blocked until TTL expires.
			if localGranted && !isRenewal {
				lm.HandleVote(context.Background(), LeaseVoteRequest{
					ClusterID: lm.cfg.ClusterID, LeaseKey: leaseKey, CandidateID: lm.cfg.SelfNodeID, FencingToken: token, Release: true,
				})
			}
			// If acquisition failed solely because a voter held a >= token from an EXPIRED lease
			// (e.g. candidate missed an earlier ballot due to restart, partition, or short-circuit),
			// retry once immediately with the higher fencing token just learned via noteMaxToken.
			if attempt == 0 && !isRenewal && staleTokenSeen && !busySeen && ctx.Err() == nil {
				continue
			}
			if busySeen {
				return nil, fmt.Errorf("%w (granted=%d/%d)", ErrLeaseBusy, granted, totalVoters)
			}
			return nil, fmt.Errorf("%w (granted=%d/%d)", ErrQuorumNotReached, granted, totalVoters)
		}

		// Safe deadline is anchored at startMono (BEFORE RPCs started) minus GuardWindow!
		// This guarantees mathematically that this holder stops BEFORE any voter's TTL can expire.
		safeUntil := startMono + ttlMs - lm.cfg.GuardWindow.Milliseconds()
		// Re-check lifecycle state right before recording ownership: if the node transitioned
		// to Isolated or Draining while remote vote RPCs were in flight, refuse ownership so
		// DropAllLocalLeases (which already ran) cannot be bypassed!
		if lm.cfg.Lifecycle != nil && !lm.cfg.Lifecycle.CanAcceptSensitiveWrite() {
			if localGranted && !isRenewal {
				lm.HandleVote(context.Background(), LeaseVoteRequest{
					ClusterID: lm.cfg.ClusterID, LeaseKey: leaseKey, CandidateID: lm.cfg.SelfNodeID, FencingToken: token, Release: true,
				})
			}
			return nil, fmt.Errorf("%w: node state=%s", ErrQuorumNotReached, lm.cfg.Lifecycle.State())
		}
		hl := &HeldLease{
			LeaseKey:        leaseKey,
			FencingToken:    token,
			TTLMs:           ttlMs,
			AcquiredMonoMs:  startMono,
			SafeUntilMonoMs: safeUntil,
		}
		lm.heldMu.Lock()
		lm.held[leaseKey] = hl
		lm.heldMu.Unlock()
		return hl, nil
	}
	return nil, ErrQuorumNotReached
}

// Release explicitly yields leaseKey across voters so another node can take over immediately.
func (lm *LeaseManager) Release(ctx context.Context, leaseKey string) {
	lm.heldMu.Lock()
	hl := lm.held[leaseKey]
	delete(lm.held, leaseKey)
	if cancelFn := lm.cancel[leaseKey]; cancelFn != nil {
		cancelFn()
		delete(lm.cancel, leaseKey)
	}
	lm.heldMu.Unlock()
	if hl == nil {
		return
	}

	req := LeaseVoteRequest{
		ClusterID:    lm.cfg.ClusterID,
		LeaseKey:     leaseKey,
		CandidateID:  lm.cfg.SelfNodeID,
		FencingToken: hl.FencingToken,
		Release:      true,
	}
	lm.HandleVote(ctx, req)
	if lm.cfg.Voters == nil {
		return
	}
	body, _ := json.Marshal(req)
	relCtx, cancel := context.WithTimeout(ctx, lm.cfg.VoteTimeout)
	defer cancel()
	var wg sync.WaitGroup
	seenVoters := make(map[string]struct{})
	for _, v := range lm.cfg.Voters() {
		if v.NodeID == "" || v.NodeID == lm.cfg.SelfNodeID || v.AdvertiseURL == "" {
			continue
		}
		if _, dup := seenVoters[v.NodeID]; dup {
			continue
		}
		seenVoters[v.NodeID] = struct{}{}
		v := v
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = lm.callVoter(relCtx, v, body)
		}()
	}
	wg.Wait()
}

// DropAllLocalLeases cancels all managed lease contexts immediately (called on Isolated/Draining/Stop)
// and releases held leases concurrently under a single bounded timeout so N leases never stall N*VoteTimeout.
func (lm *LeaseManager) DropAllLocalLeases() {
	lm.heldMu.Lock()
	heldCopy := make([]*HeldLease, 0, len(lm.held))
	for k, hl := range lm.held {
		if hl != nil {
			cp := *hl
			heldCopy = append(heldCopy, &cp)
		}
		delete(lm.held, k)
	}
	for k, fn := range lm.cancel {
		if fn != nil {
			fn()
		}
		delete(lm.cancel, k)
	}
	lm.heldMu.Unlock()

	if len(heldCopy) == 0 {
		return
	}

	skipRemote := lm.cfg.Lifecycle != nil && lm.cfg.Lifecycle.State() == StateIsolated
	var voters []VoterEndpoint
	if !skipRemote && lm.cfg.Voters != nil {
		seenVoters := make(map[string]struct{})
		for _, v := range lm.cfg.Voters() {
			if v.NodeID == "" || v.NodeID == lm.cfg.SelfNodeID || v.AdvertiseURL == "" {
				continue
			}
			if _, dup := seenVoters[v.NodeID]; dup {
				continue
			}
			seenVoters[v.NodeID] = struct{}{}
			voters = append(voters, v)
		}
	}

	relCtx, cancel := context.WithTimeout(context.Background(), lm.cfg.VoteTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for _, hl := range heldCopy {
		req := LeaseVoteRequest{
			ClusterID:    lm.cfg.ClusterID,
			LeaseKey:     hl.LeaseKey,
			CandidateID:  lm.cfg.SelfNodeID,
			FencingToken: hl.FencingToken,
			Release:      true,
		}
		lm.HandleVote(relCtx, req)
		if len(voters) == 0 {
			continue
		}
		body, _ := json.Marshal(req)
		for _, v := range voters {
			v := v
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = lm.callVoter(relCtx, v, body)
			}()
		}
	}
	wg.Wait()
}

// IsHeld reports whether this node currently holds a safe unexpired lease for leaseKey.
func (lm *LeaseManager) IsHeld(leaseKey string) (bool, int64) {
	lm.heldMu.RLock()
	hl := lm.held[leaseKey]
	lm.heldMu.RUnlock()
	if hl == nil {
		return false, 0
	}
	if lm.cfg.Clock.MonoMilli() >= hl.SafeUntilMonoMs {
		return false, 0
	}
	return true, hl.FencingToken
}

// SnapshotHeld returns a deterministic sorted copy of all leases currently held by this node.
func (lm *LeaseManager) SnapshotHeld() []HeldLease {
	now := lm.cfg.Clock.MonoMilli()
	lm.heldMu.RLock()
	out := make([]HeldLease, 0, len(lm.held))
	for _, hl := range lm.held {
		if now < hl.SafeUntilMonoMs {
			out = append(out, *hl)
		}
	}
	lm.heldMu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].LeaseKey < out[j].LeaseKey })
	return out
}

// RunManaged acquires leaseKey, runs fn(leaseCtx, fencingToken) while renewing, and
// immediately cancels leaseCtx before SafeUntilMonoMs if renewal fails or the node isolates.
func (lm *LeaseManager) RunManaged(ctx context.Context, leaseKey string, fn func(leaseCtx context.Context, fencingToken int64)) {
	ticker := time.NewTicker(lm.cfg.RenewInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			lm.Release(context.Background(), leaseKey)
			return
		default:
		}

		hl, err := lm.AcquireOrRenew(ctx, leaseKey)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				continue
			}
		}

		leaseCtx, leaseCancel := context.WithCancel(ctx)
		lm.heldMu.Lock()
		cur := lm.held[leaseKey]
		if cur == nil || cur.FencingToken != hl.FencingToken || lm.cfg.Clock.MonoMilli() >= cur.SafeUntilMonoMs {
			lm.heldMu.Unlock()
			leaseCancel()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				continue
			}
		}
		lm.cancel[leaseKey] = leaseCancel
		lm.heldMu.Unlock()

		doneCh := make(chan struct{})
		go func(tok int64) {
			defer close(doneCh)
			fn(leaseCtx, tok)
		}(hl.FencingToken)

		// Hard GuardWindow timer anchored to SafeUntilMonoMs guarantees fn stops
		// BEFORE any voter's TTL can expire even if renewal stalls or ticker drifts.
		safeRem := time.Duration(hl.SafeUntilMonoMs-lm.cfg.Clock.MonoMilli()) * time.Millisecond
		if safeRem < 0 {
			safeRem = 0
		}
		safeTimer := time.NewTimer(safeRem)

		// Renewal loop while fn is running.
		running := true
		for running {
			select {
			case <-ctx.Done():
				safeTimer.Stop()
				leaseCancel()
				<-doneCh
				lm.Release(context.Background(), leaseKey)
				return
			case <-doneCh:
				safeTimer.Stop()
				lm.Release(context.Background(), leaseKey)
				running = false
				// Back off one renewal tick before re-acquiring so a failing fn cannot busy-loop.
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			case <-safeTimer.C:
				leaseCancel()
				<-doneCh
				lm.Release(context.Background(), leaseKey)
				running = false
			case <-ticker.C:
				renewed, err := lm.AcquireOrRenew(ctx, leaseKey)
				// If renewal failed, or leaseCtx was concurrently canceled (e.g. DropAllLocalLeases),
				// or a new fencing token was minted (lease continuity broke), stop fn cleanly so it
				// never keeps running with a stale fencing token or an untracked cancel func.
				if err != nil || leaseCtx.Err() != nil || renewed.FencingToken != hl.FencingToken {
					safeTimer.Stop()
					leaseCancel()
					<-doneCh
					lm.Release(context.Background(), leaseKey)
					running = false
				} else {
					if !safeTimer.Stop() {
						select {
						case <-safeTimer.C:
						default:
						}
					}
					nextRem := time.Duration(renewed.SafeUntilMonoMs-lm.cfg.Clock.MonoMilli()) * time.Millisecond
					if nextRem < 0 {
						nextRem = 0
					}
					safeTimer.Reset(nextRem)
				}
			}
		}
		safeTimer.Stop()
		leaseCancel()
	}
}

// HandleHTTP serves POST /api/internal/cluster/lease/vote (peer auth handled by middleware).
func (lm *LeaseManager) HandleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req LeaseVoteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid lease vote request", http.StatusBadRequest)
		return
	}
	req.CandidateID = strings.TrimSpace(req.CandidateID)
	if authNode := strings.TrimSpace(r.Header.Get(wire.HeaderNodeID)); authNode != "" && authNode != req.CandidateID {
		http.Error(w, "candidate_id does not match authenticated sender", http.StatusForbidden)
		return
	}
	resp := lm.HandleVote(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}
