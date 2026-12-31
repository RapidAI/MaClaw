package hubbus

import (
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// HubAuthenticator verifies Hub callers using existing HubCenter hub_id/hub_secret auth.
type HubAuthenticator interface {
	VerifyHubSecret(ctx context.Context, hubID, rawSecret string) error
}

// Service coordinates cross-Hub message bus traffic in HubCenter.
type Service struct {
	store  *Store
	policy *cb.PolicyEngine
	auth   HubAuthenticator
	nowFn  func() time.Time

	mu       sync.Mutex
	wakeups  map[string]chan struct{}
	pending  map[string]chan cb.BusResponse // correlation/envelopeID -> sync RPC reply
	requests map[string][]cb.BusEnvelope    // dstHubID -> pending sync RPC requests for pull
	rates    map[string]*rateWindow
	spam     map[string]*rateWindow // srcHubID|srcUserID -> ScopeCreate anti-spam window
	streams  map[string]*dataStreamSession
	relaySem chan struct{}

	// Atomic metrics counters for /api/admin/hub-bus/metrics.
	mSentAccepted   int64
	mSentDenied     int64
	mPulled         int64
	mRateLimited    int64
	mSpamBlocked    int64
	mRelayOpened    int64
	mRelayRejected  int64
}

// BusMetrics exposes live operational counters for HubCenter HubBus.
type BusMetrics struct {
	SentAccepted   int64 `json:"sent_accepted"`
	SentDenied     int64 `json:"sent_denied"`
	Pulled         int64 `json:"pulled"`
	RateLimited    int64 `json:"rate_limited"`
	SpamBlocked    int64 `json:"scope_spam_blocked"`
	RelayOpened    int64 `json:"relay_opened"`
	RelayRejected  int64 `json:"relay_rejected"`
	PolicyVersion  int64 `json:"policy_version"`
	ScopeVersion   int64 `json:"scope_version"`
}

type rateWindow struct {
	start time.Time
	count int
}

type dataStreamSession struct {
	grantID         string
	streamSessionID string
	uploadToken     string
	srcHubID        string
	dstHubID        string
	rangeHeader     string
	expiresAt       time.Time
	used            bool
	pr              *io.PipeReader
	pw              *io.PipeWriter
	done            chan struct{}
	releaseOnce     sync.Once
}

// NewService constructs a HubCenter bus coordinator.
func NewService(store *Store, auth HubAuthenticator) *Service {
	s := &Service{
		store:    store,
		policy:   cb.NewPolicyEngine(cb.HubCenterID),
		auth:     auth,
		nowFn:    func() time.Time { return time.Now().UTC() },
		wakeups:  map[string]chan struct{}{},
		pending:  map[string]chan cb.BusResponse{},
		requests: map[string][]cb.BusEnvelope{},
		rates:    map[string]*rateWindow{},
		spam:     map[string]*rateWindow{},
		streams:  map[string]*dataStreamSession{},
		relaySem: make(chan struct{}, 32),
	}
	return s
}

// Metrics returns a snapshot of HubCenter bus counters.
func (s *Service) Metrics() BusMetrics {
	snap := s.policy.Snapshot()
	return BusMetrics{
		SentAccepted:  atomic.LoadInt64(&s.mSentAccepted),
		SentDenied:    atomic.LoadInt64(&s.mSentDenied),
		Pulled:        atomic.LoadInt64(&s.mPulled),
		RateLimited:   atomic.LoadInt64(&s.mRateLimited),
		SpamBlocked:   atomic.LoadInt64(&s.mSpamBlocked),
		RelayOpened:   atomic.LoadInt64(&s.mRelayOpened),
		RelayRejected: atomic.LoadInt64(&s.mRelayRejected),
		PolicyVersion: snap.PolicyVersion,
		ScopeVersion:  snap.ScopeVersion,
	}
}

// allowScopeCreate enforces stricter anti-spam limits on unsolicited invites (30/hr per user).
func (s *Service) allowScopeCreate(srcHubID, srcUserID string) bool {
	const maxInvitesPerHour = 30
	now := s.now()
	key := srcHubID + "|" + srcUserID
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.spam[key]
	if !ok || now.Sub(w.start) >= time.Hour {
		if len(s.spam) > 4096 {
			for k, ex := range s.spam {
				if now.Sub(ex.start) >= time.Hour {
					delete(s.spam, k)
				}
			}
		}
		s.spam[key] = &rateWindow{start: now, count: 1}
		return true
	}
	if w.count >= maxInvitesPerHour {
		return false
	}
	w.count++
	return true
}

func (s *Service) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now().UTC()
}

// Store returns the underlying bus SQLite store.
func (s *Service) Store() *Store { return s.store }

// PolicyEngine returns the RCU-backed PolicyEngine.
func (s *Service) PolicyEngine() *cb.PolicyEngine { return s.policy }

// ReloadSnapshot refreshes the immutable RCU policy/scope snapshot from SQLite.
func (s *Service) ReloadSnapshot(ctx context.Context) error {
	snap, err := s.store.LoadSnapshot(ctx)
	if err != nil {
		return err
	}
	s.policy.Swap(snap)
	return nil
}

// UpsertPolicy updates a policy rule in SQLite and immediately swaps the RCU snapshot.
func (s *Service) UpsertPolicy(ctx context.Context, rule cb.PolicyRule) error {
	if _, err := s.store.UpsertPolicy(ctx, rule, s.now()); err != nil {
		return err
	}
	return s.ReloadSnapshot(ctx)
}

// SeedDefaultPolicies idempotently ensures default (*, *, topic) allow rules exist
// for standard business topics and reloads the RCU snapshot when any rule is added.
func (s *Service) SeedDefaultPolicies(ctx context.Context) (int, error) {
	n, err := s.store.SeedDefaultPolicies(ctx, s.now())
	if err != nil {
		return 0, err
	}
	if n > 0 {
		if rerr := s.ReloadSnapshot(ctx); rerr != nil {
			return n, rerr
		}
	}
	return n, nil
}

// UpsertScope updates a scope and members in SQLite and immediately swaps the RCU snapshot.
func (s *Service) UpsertScope(ctx context.Context, sc cb.ScopeRecord, members []cb.ScopeMember) error {
	if _, err := s.store.UpsertScope(ctx, sc, members, s.now()); err != nil {
		return err
	}
	return s.ReloadSnapshot(ctx)
}

func (s *Service) wakeChanLocked(hubID string) chan struct{} {
	ch, ok := s.wakeups[hubID]
	if !ok {
		ch = make(chan struct{}, 1)
		s.wakeups[hubID] = ch
	}
	return ch
}

func (s *Service) notifyHub(hubID string) {
	s.mu.Lock()
	ch := s.wakeChanLocked(hubID)
	s.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Service) allowRate(srcHubID, topic string, limit int) bool {
	if limit <= 0 {
		limit = 120
	}
	now := s.now()
	key := srcHubID + "|" + topic
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.rates[key]
	if !ok || now.Sub(w.start) >= time.Minute {
		if len(s.rates) > 4096 {
			for k, existing := range s.rates {
				if now.Sub(existing.start) >= time.Minute {
					delete(s.rates, k)
				}
			}
		}
		s.rates[key] = &rateWindow{start: now, count: 1}
		return true
	}
	if w.count >= limit {
		return false
	}
	w.count++
	return true
}

// SendBatch validates each envelope independently (preventing poison-pill batch blocking),
// persists accepted envelopes in a single SQLite transaction, and wakes destination Hubs.
func (s *Service) SendBatch(ctx context.Context, authHubID string, envs []cb.BusEnvelope) ([]cb.EnvelopeResult, error) {
	if len(envs) > cb.MaxBatchSize {
		return nil, cb.NewBusError(cb.ErrCodeInvalidInput, "batch size exceeds limit")
	}
	now := s.now()
	results := make([]cb.EnvelopeResult, len(envs))
	dstWake := map[string]bool{}

	// Flush in sub-batches that end right after any UpdatesScope envelope so
	// subsequent envelopes in the same 10ms micro-batch (e.g. accept followed
	// immediately by models_sync, or request followed by revoke) see the
	// updated Scope state instead of getting falsely denied.
	var accepted []cb.BusEnvelope
	acceptedIdx := make([]int, 0, len(envs))
	flushAccepted := func() error {
		if len(accepted) == 0 {
			return nil
		}
		statuses, err := s.store.EnqueueBatch(ctx, accepted, now)
		if err != nil {
			return err
		}
		for j, env := range accepted {
			idx := acceptedIdx[j]
			st := statuses[env.EnvelopeID]
			if st == "" {
				st = "accepted"
			}
			results[idx] = cb.EnvelopeResult{EnvelopeID: env.EnvelopeID, Status: st}
			if st == "accepted" {
				atomic.AddInt64(&s.mSentAccepted, 1)
				dstWake[env.To.HubID] = true
				s.applyScopeLifecycle(ctx, env, now)
			}
		}
		accepted = accepted[:0]
		acceptedIdx = acceptedIdx[:0]
		return nil
	}

	for i, env := range envs {
		env.Normalize(now)
		// Force verified sender hub_id to prevent cross-Hub spoofing.
		env.From.HubID = authHubID
		if strings.TrimSpace(env.To.HubID) == "" {
			results[i] = cb.EnvelopeResult{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrCodeTargetUnknown, ErrorMsg: "destination hub_id is required"}
			continue
		}
		decision := s.policy.Check(env, now)
		if !decision.Allowed {
			atomic.AddInt64(&s.mSentDenied, 1)
			results[i] = cb.EnvelopeResult{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: decision.ErrorCode, ErrorMsg: decision.Reason}
			s.store.RecordAudit(ctx, env, "denied", decision.ErrorCode, now)
			continue
		}
		spec := s.policy.SpecFor(env.Kind)
		// Enforce stricter anti-spam limit on unsolicited ScopeCreate invites.
		if spec.ScopeReq == cb.ScopeCreate && !s.allowScopeCreate(env.From.HubID, env.From.UserID) {
			atomic.AddInt64(&s.mSpamBlocked, 1)
			atomic.AddInt64(&s.mSentDenied, 1)
			results[i] = cb.EnvelopeResult{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrCodeRateLimited, ErrorMsg: "invite rate limit exceeded"}
			s.store.RecordAudit(ctx, env, "denied", cb.ErrCodeRateLimited, now)
			continue
		}
		// Enforce rate limit and max TTL per policy.
		limit := 120
		if rule, ok := s.policy.Snapshot().MatchPolicy(env.From.HubID, env.To.HubID, string(env.Topic)); ok {
			if rule.RateLimitPerMin > 0 {
				limit = rule.RateLimitPerMin
			}
			if rule.MaxTTLSec > 0 && env.TTLSec > rule.MaxTTLSec {
				env.TTLSec = rule.MaxTTLSec
			}
		}
		if !s.allowRate(env.From.HubID, string(env.Topic), limit) {
			atomic.AddInt64(&s.mRateLimited, 1)
			atomic.AddInt64(&s.mSentDenied, 1)
			results[i] = cb.EnvelopeResult{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrCodeRateLimited, ErrorMsg: "rate limit exceeded"}
			s.store.RecordAudit(ctx, env, "denied", cb.ErrCodeRateLimited, now)
			continue
		}
		accepted = append(accepted, env)
		acceptedIdx = append(acceptedIdx, i)
		if spec.UpdatesScope {
			if err := flushAccepted(); err != nil {
				return nil, err
			}
		}
	}

	if err := flushAccepted(); err != nil {
		return nil, err
	}
	for hubID := range dstWake {
		s.notifyHub(hubID)
	}
	return results, nil
}

// applyScopeLifecycle updates the scope ledger on invite/respond/revoke events.
func (s *Service) applyScopeLifecycle(ctx context.Context, env cb.BusEnvelope, now time.Time) {
	spec := s.policy.SpecFor(env.Kind)
	if !spec.UpdatesScope || strings.TrimSpace(env.ScopeID) == "" {
		return
	}
	if env.Topic == cb.TopicCollab {
		existing, _ := s.store.ListScopeMembers(ctx, env.ScopeID)
		if sc, members, ok := cb.ApplyCollabScopeLifecycle(env, existing, now); ok {
			_ = s.UpsertScope(ctx, sc, members)
		}
		return
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	switch spec.ScopeReq {
	case cb.ScopeCreate:
		sc := cb.ScopeRecord{
			ScopeID:     env.ScopeID,
			Topic:       env.Topic,
			OwnerHubID:  env.From.HubID,
			OwnerUserID: env.From.UserID,
			Status:      cb.ScopeStatusPending,
			UpdatedAt:   stamp,
		}
		members := []cb.ScopeMember{
			{ScopeID: env.ScopeID, HubID: env.From.HubID, UserID: env.From.UserID, BotID: env.From.BotID, Role: "inviter", Permissions: "send,read,delegate,publish,provide,view,control", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: env.ScopeID, HubID: env.To.HubID, UserID: env.To.UserID, BotID: env.To.BotID, Role: "invitee", Permissions: "send,read,delegate,publish,provide,view,control", Status: cb.MemberActive, UpdatedAt: stamp},
		}
		_ = s.UpsertScope(ctx, sc, members)
	case cb.ScopePendingInvitee:
		status := cb.ScopeStatusAccepted
		if cp, ok := env.Payload.(cb.CollabMsgPayload); ok {
			d := strings.ToLower(strings.TrimSpace(cp.Decision))
			if d == "reject" || d == "rejected" || d == "ignore" || d == "ignored" {
				status = cb.ScopeStatusRevoked
			}
		}
		if ap, ok := env.Payload.(cb.AgentShareEventPayload); ok {
			d := strings.ToLower(strings.TrimSpace(ap.EventType))
			if d == "" {
				d = strings.ToLower(strings.TrimSpace(ap.Note))
			}
			if d == "reject" || d == "rejected" || d == "ignore" || d == "ignored" {
				status = cb.ScopeStatusRevoked
			}
		}
		if rp, ok := env.Payload.(cb.RemoteControlEventPayload); ok {
			d := strings.ToLower(strings.TrimSpace(rp.Action))
			if d == "decline" || d == "declined" || d == "reject" || d == "rejected" || d == "ignore" || d == "ignored" {
				status = cb.ScopeStatusRevoked
			}
		}
		sc := cb.ScopeRecord{ScopeID: env.ScopeID, Topic: env.Topic, Status: status, UpdatedAt: stamp}
		_ = s.UpsertScope(ctx, sc, nil)
	case cb.ScopeRevoke:
		if ap, ok := env.Payload.(cb.AgentShareEventPayload); ok && strings.EqualFold(strings.TrimSpace(ap.Note), "pause") {
			return
		}
		sc := cb.ScopeRecord{ScopeID: env.ScopeID, Topic: env.Topic, Status: cb.ScopeStatusRevoked, UpdatedAt: stamp}
		_ = s.UpsertScope(ctx, sc, nil)
	}
}

// Pull returns leased async envelopes and any pending sync RPC requests for dstHubID,
// waiting up to waitDur using exact channel wakeup (zero busy polling).
func (s *Service) Pull(ctx context.Context, dstHubID, nodeID string, limit int, waitDur time.Duration) ([]cb.BusEnvelope, []cb.BusEnvelope, error) {
	if waitDur <= 0 {
		waitDur = cb.DefaultPullWait
	}
	if waitDur > cb.DefaultPullWait {
		waitDur = cb.DefaultPullWait
	}
	leaseOwner := dstHubID
	if strings.TrimSpace(nodeID) != "" {
		leaseOwner = dstHubID + "#" + strings.TrimSpace(nodeID)
	}

	s.mu.Lock()
	ch := s.wakeChanLocked(dstHubID)
	s.mu.Unlock()

	deadline := time.NewTimer(waitDur)
	defer deadline.Stop()

	for {
		envs, err := s.store.PullBatch(ctx, dstHubID, leaseOwner, limit, cb.DefaultLeaseDuration, s.now())
		if err != nil {
			return nil, nil, err
		}
		reqs := s.takePendingRequests(dstHubID)
		if len(envs) > 0 || len(reqs) > 0 {
			atomic.AddInt64(&s.mPulled, int64(len(envs)))
			return envs, reqs, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-deadline.C:
			return nil, nil, nil
		case <-ch:
			continue
		}
	}
}

func (s *Service) takePendingRequests(dstHubID string) []cb.BusEnvelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.requests[dstHubID]
	if len(list) == 0 {
		return nil
	}
	delete(s.requests, dstHubID)
	return list
}

// AckBatch records consumer outcomes and emits bus.delivery_failed on terminal failures.
func (s *Service) AckBatch(ctx context.Context, dstHubID string, acks []cb.AckItem) error {
	now := s.now()
	terminal, err := s.store.AckBatch(ctx, dstHubID, acks, now)
	if err != nil {
		return err
	}
	if len(terminal) > 0 {
		var notices []cb.BusEnvelope
		wake := map[string]bool{}
		for _, fm := range terminal {
			n := cb.BusEnvelope{
				Topic:    cb.TopicBusSystem,
				Kind:     cb.KindDeliveryFailed,
				ScopeID:  fm.ScopeID,
				From:     cb.BusAddress{HubID: cb.HubCenterID},
				To:       cb.BusAddress{HubID: fm.SrcHubID, UserID: fm.SrcUserID},
				Priority: cb.PriorityControl,
				Payload: cb.DeliveryFailedPayload{
					FailedEnvelopeID: fm.EnvelopeID,
					FailedTopic:      fm.Topic,
					FailedKind:       fm.Kind,
					State:            fm.State,
					ErrorCode:        fm.ErrorCode,
					ErrorMsg:         fm.ErrorMsg,
				},
			}
			n.Normalize(now)
			notices = append(notices, n)
			wake[fm.SrcHubID] = true
		}
		_, _ = s.store.EnqueueBatch(ctx, notices, now)
		for h := range wake {
			s.notifyHub(h)
		}
	}
	return nil
}

// Request dispatches a short synchronous RPC (handling directory.resolve locally
// or bridging to dstHubID via the Pull/Reply channel).
func (s *Service) Request(ctx context.Context, authHubID string, env cb.BusEnvelope, timeout time.Duration) (cb.BusResponse, error) {
	now := s.now()
	env.Normalize(now)
	env.From.HubID = authHubID
	if env.Topic == cb.TopicDirectory && env.Kind == cb.KindDirectoryResolve {
		p, _ := env.Payload.(cb.DirectoryResolvePayload)
		cands, err := s.store.ResolveDirectory(ctx, p.Contact)
		if err != nil {
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeInvalidInput, ErrorMsg: err.Error()}, nil
		}
		return cb.BusResponse{OK: true, Payload: cb.DirectoryResolvePayload{Contact: p.Contact, Candidates: cands}}, nil
	}
	decision := s.policy.Check(env, now)
	if !decision.Allowed {
		s.store.RecordAudit(ctx, env, "denied", decision.ErrorCode, now)
		return cb.BusResponse{OK: false, ErrorCode: decision.ErrorCode, ErrorMsg: decision.Reason}, nil
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	replyCh := make(chan cb.BusResponse, 1)
	s.mu.Lock()
	s.pending[env.EnvelopeID] = replyCh
	s.requests[env.To.HubID] = append(s.requests[env.To.HubID], env)
	s.mu.Unlock()
	s.notifyHub(env.To.HubID)

	defer func() {
		s.mu.Lock()
		delete(s.pending, env.EnvelopeID)
		s.mu.Unlock()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-replyCh:
		return resp, nil
	case <-timer.C:
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeTargetOffline, ErrorMsg: "target hub did not reply in time"}, nil
	case <-ctx.Done():
		return cb.BusResponse{}, ctx.Err()
	}
}

// Reply delivers a synchronous RPC response back to the waiting caller.
func (s *Service) Reply(replyTo string, resp cb.BusResponse) bool {
	s.mu.Lock()
	ch, ok := s.pending[strings.TrimSpace(replyTo)]
	s.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- resp:
		return true
	default:
		return false
	}
}

// OpenRelayStream creates a single-use upload_token session for a NAT source Hub
// and pushes a high-priority data.stream_open instruction over the Pull channel.
// Bounded by relaySem so fallback data transfers never starve the control plane.
func (s *Service) OpenRelayStream(ctx context.Context, dstHubID, grantID, srcHubID, rangeHeader, uploadURL string) (*dataStreamSession, error) {
	select {
	case s.relaySem <- struct{}{}:
		atomic.AddInt64(&s.mRelayOpened, 1)
	default:
		atomic.AddInt64(&s.mRelayRejected, 1)
		return nil, cb.NewBusError(cb.ErrCodeRateLimited, "relay concurrency limit reached")
	}
	sessID := cb.NewID("str_")
	token := cb.NewID("up_")
	pr, pw := io.Pipe()
	sess := &dataStreamSession{
		grantID:         grantID,
		streamSessionID: sessID,
		uploadToken:     token,
		srcHubID:        srcHubID,
		dstHubID:        dstHubID,
		rangeHeader:     rangeHeader,
		expiresAt:       s.now().Add(cb.DefaultUploadTokenTTL),
		pr:              pr,
		pw:              pw,
		done:            make(chan struct{}),
	}
	s.mu.Lock()
	s.streams[sessID] = sess
	env := cb.BusEnvelope{
		Topic:    cb.TopicFile,
		Kind:     cb.KindDataStreamOpen,
		From:     cb.BusAddress{HubID: cb.HubCenterID},
		To:       cb.BusAddress{HubID: srcHubID},
		Priority: cb.PriorityControl,
		TTLSec:   30,
		Payload: cb.DataStreamOpenPayload{
			GrantID:         grantID,
			StreamSessionID: sessID,
			UploadToken:     token,
			Range:           rangeHeader,
			UploadURL:       uploadURL,
		},
	}
	env.Normalize(s.now())
	s.requests[srcHubID] = append(s.requests[srcHubID], env)
	s.mu.Unlock()
	s.notifyHub(srcHubID)
	return sess, nil
}

// ConsumeUploadStream validates the single-use upload_token and binds the reader to the waiting consumer.
func (s *Service) ConsumeUploadStream(sessID, grantID, srcHubID, token string) (*dataStreamSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.streams[sessID]
	if !ok {
		return nil, cb.NewBusError(cb.ErrCodeTargetUnknown, "stream session not found")
	}
	if sess.used || sess.grantID != grantID || sess.srcHubID != srcHubID || sess.uploadToken != token {
		return nil, cb.NewBusError(cb.ErrCodeAuthzDenied, "invalid or reused upload token")
	}
	if !sess.expiresAt.After(s.now()) {
		delete(s.streams, sessID)
		s.releaseRelaySlot(sess)
		_ = sess.pw.CloseWithError(cb.NewBusError(cb.ErrCodeTTLExpired, "upload token expired"))
		return nil, cb.NewBusError(cb.ErrCodeTTLExpired, "upload token expired")
	}
	sess.used = true
	return sess, nil
}

func (s *Service) releaseRelaySlot(sess *dataStreamSession) {
	sess.releaseOnce.Do(func() {
		select {
		case <-s.relaySem:
		default:
		}
	})
}

func (s *Service) closeRelayStream(sess *dataStreamSession) {
	if sess == nil {
		return
	}
	s.mu.Lock()
	delete(s.streams, sess.streamSessionID)
	s.mu.Unlock()
	s.releaseRelaySlot(sess)
	_ = sess.pr.Close()
	_ = sess.pw.Close()
}
