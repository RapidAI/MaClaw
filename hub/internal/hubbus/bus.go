package hubbus

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// RemoteTransport sends outbound cross-Hub envelopes and short RPCs via HubCenter.
type RemoteTransport interface {
	SendBatch(ctx context.Context, envs []cb.BusEnvelope) ([]cb.EnvelopeResult, error)
	Request(ctx context.Context, env cb.BusEnvelope, timeout time.Duration) (cb.BusResponse, error)
}

// LocalBus is the Hub-side implementation of corelib/hubbus.Bus.
// Intra-Hub events take a zero-copy in-memory fast path; cross-Hub events go
// through the durable SQLite outbox and HubCenter.
type LocalBus struct {
	selfHubID string
	store     *Store
	policy    *cb.PolicyEngine
	transport RemoteTransport
	nowFn     func() time.Time

	mu        sync.RWMutex
	executors map[cb.Topic]cb.Executor
	flushCh   chan struct{}
}

// NewLocalBus constructs a LocalBus for selfHubID.
func NewLocalBus(selfHubID string, store *Store, transport RemoteTransport) *LocalBus {
	return &LocalBus{
		selfHubID: strings.TrimSpace(selfHubID),
		store:     store,
		policy:    cb.NewPolicyEngine(selfHubID),
		transport: transport,
		nowFn:     func() time.Time { return time.Now().UTC() },
		executors: map[cb.Topic]cb.Executor{},
		flushCh:   make(chan struct{}, 1),
	}
}

func (b *LocalBus) now() time.Time {
	if b.nowFn != nil {
		return b.nowFn()
	}
	return time.Now().UTC()
}

// SelfHubID returns this Hub's logical identifier.
func (b *LocalBus) SelfHubID() string { return b.selfHubID }

// Store returns the local bus SQLite store.
func (b *LocalBus) Store() *Store { return b.store }

// PolicyEngine returns the local RCU PolicyEngine.
func (b *LocalBus) PolicyEngine() *cb.PolicyEngine { return b.policy }

// FlushSignal returns the channel signaled when cross-Hub outbox needs immediate flushing.
func (b *LocalBus) FlushSignal() <-chan struct{} { return b.flushCh }

func (b *LocalBus) signalFlush() {
	select {
	case b.flushCh <- struct{}{}:
	default:
	}
}

// Mount attaches an Executor to the bus and registers its AuthzSpecs.
func (b *LocalBus) Mount(exec cb.Executor) error {
	if exec == nil {
		return cb.NewBusError(cb.ErrCodeInvalidInput, "executor is nil")
	}
	topic := exec.Topic()
	if topic == "" {
		return cb.NewBusError(cb.ErrCodeInvalidInput, "executor topic is empty")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.executors[topic] = exec
	return nil
}

// ReloadSnapshot refreshes the local RCU PolicyEngine snapshot from SQLite.
func (b *LocalBus) ReloadSnapshot(ctx context.Context) error {
	if b.store == nil {
		return nil
	}
	snap, err := b.store.LoadSnapshot(ctx)
	if err != nil {
		return err
	}
	b.policy.Swap(snap)
	return nil
}

// UpsertScope writes a scope locally and immediately refreshes the RCU snapshot.
func (b *LocalBus) UpsertScope(ctx context.Context, sc cb.ScopeRecord, members []cb.ScopeMember) error {
	if b.store != nil {
		if err := b.store.UpsertScope(ctx, sc, members, b.now()); err != nil {
			return err
		}
		return b.ReloadSnapshot(ctx)
	}
	return nil
}

func (b *LocalBus) getExecutor(topic cb.Topic) (cb.Executor, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	exec, ok := b.executors[topic]
	return exec, ok
}

func (b *LocalBus) resolveSpec(exec cb.Executor, kind string) cb.AuthzSpec {
	if exec != nil {
		spec := exec.AuthzSpec(kind)
		if spec.ScopeReq != "" {
			return spec
		}
	}
	return b.policy.SpecFor(kind)
}

func (b *LocalBus) authorizeOutbound(ctx context.Context, env *cb.BusEnvelope, exec cb.Executor) (cb.AuthzContext, error) {
	now := b.now()
	env.Normalize(now)
	if strings.TrimSpace(env.From.HubID) == "" {
		env.From.HubID = b.selfHubID
	}
	if strings.TrimSpace(env.To.HubID) == "" {
		env.To.HubID = b.selfHubID
	}
	decision := b.policy.Check(*env, now)
	if !decision.Allowed {
		return cb.AuthzContext{}, cb.NewBusError(decision.ErrorCode, decision.Reason)
	}
	if v, ok := exec.(cb.OutboundMessageValidator); ok {
		if err := v.ValidateOutbound(ctx, decision.AuthzCtx, *env); err != nil {
			if cb.ErrorCodeOf(err) != "" {
				return cb.AuthzContext{}, err
			}
			return cb.AuthzContext{}, cb.NewBusError(cb.ErrCodeAuthzDenied, err.Error())
		}
	}
	return decision.AuthzCtx, nil
}

// Emit validates the outbound message, then routes intra-Hub via zero-copy fast path
// or persists cross-Hub messages into hub_bus_outbox.
func (b *LocalBus) Emit(ctx context.Context, env cb.BusEnvelope) (cb.DeliveryAck, error) {
	exec, _ := b.getExecutor(env.Topic)
	authz, err := b.authorizeOutbound(ctx, &env, exec)
	if err != nil {
		return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()}, err
	}
	if env.To.IsLocal(b.selfHubID) {
		if exec == nil {
			return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrCodeNoExecutor}, cb.NewBusError(cb.ErrCodeNoExecutor, fmt.Sprintf("no executor for topic %q", env.Topic))
		}
		if _, err := exec.Execute(ctx, authz, env); err != nil {
			return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()}, err
		}
		b.applyScopeLifecycleLocal(ctx, env)
		return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: "delivered"}, nil
	}
	if b.store == nil {
		return cb.DeliveryAck{}, cb.NewBusError(cb.ErrCodeTargetOffline, "local outbox store unavailable")
	}
	inserted, err := b.store.EnqueueOutbox(ctx, env, b.now())
	if err != nil {
		return cb.DeliveryAck{}, err
	}
	b.applyScopeLifecycleLocal(ctx, env)
	if env.Priority >= cb.PriorityControl {
		b.signalFlush()
	}
	st := "accepted"
	if !inserted {
		st = "duplicate"
	}
	return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: st}, nil
}

// WithTx runs fn inside a managed SQLite transaction. Cross-Hub events are written
// atomically into hub_bus_outbox inside tx; intra-Hub events are deferred until
// after tx.Commit() succeeds to prevent SQLite nested write deadlocks.
func (b *LocalBus) WithTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx, emit cb.TxEmitter) error) error {
	if db == nil {
		return cb.NewBusError(cb.ErrCodeInvalidInput, "db is nil")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type deferred struct {
		env   cb.BusEnvelope
		authz cb.AuthzContext
		exec  cb.Executor
	}
	var postCommit []deferred
	var crossHubEnvs []cb.BusEnvelope

	emitter := txEmitterFunc(func(ectx context.Context, env cb.BusEnvelope) (cb.DeliveryAck, error) {
		exec, _ := b.getExecutor(env.Topic)
		authz, err := b.authorizeOutbound(ectx, &env, exec)
		if err != nil {
			return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: "denied", ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()}, err
		}
		if env.To.IsLocal(b.selfHubID) {
			if exec == nil {
				return cb.DeliveryAck{}, cb.NewBusError(cb.ErrCodeNoExecutor, fmt.Sprintf("no executor for topic %q", env.Topic))
			}
			postCommit = append(postCommit, deferred{env: env, authz: authz, exec: exec})
			return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: "accepted"}, nil
		}
		if b.store == nil {
			return cb.DeliveryAck{}, cb.NewBusError(cb.ErrCodeTargetOffline, "local outbox store unavailable")
		}
		inserted, err := b.store.WriteOutboxTx(ectx, tx, env, b.now())
		if err != nil {
			return cb.DeliveryAck{}, err
		}
		crossHubEnvs = append(crossHubEnvs, env)
		st := "accepted"
		if !inserted {
			st = "duplicate"
		}
		return cb.DeliveryAck{EnvelopeID: env.EnvelopeID, Status: st}, nil
	})

	if err := fn(tx, emitter); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	// Post-commit dispatch for intra-Hub fast path (zero SQLite deadlock risk).
	for _, d := range postCommit {
		_, _ = d.exec.Execute(ctx, d.authz, d.env)
		b.applyScopeLifecycleLocal(ctx, d.env)
	}
	flushNow := false
	for _, env := range crossHubEnvs {
		b.applyScopeLifecycleLocal(ctx, env)
		if env.Priority >= cb.PriorityControl {
			flushNow = true
		}
	}
	if flushNow {
		b.signalFlush()
	}
	return nil
}

type txEmitterFunc func(ctx context.Context, env cb.BusEnvelope) (cb.DeliveryAck, error)

func (f txEmitterFunc) Emit(ctx context.Context, env cb.BusEnvelope) (cb.DeliveryAck, error) {
	return f(ctx, env)
}

// EmitToScope fans out an envelope to every active member of scopeID except the sender.
func (b *LocalBus) EmitToScope(ctx context.Context, scopeID string, env cb.BusEnvelope) ([]cb.DeliveryAck, error) {
	members := b.policy.ScopeMembersForFanOut(scopeID, env.From)
	if len(members) == 0 {
		return nil, nil
	}
	acks := make([]cb.DeliveryAck, 0, len(members))
	for _, m := range members {
		copyEnv := env
		copyEnv.EnvelopeID = "" // distinct envelope_id per recipient
		copyEnv.ScopeID = scopeID
		copyEnv.To = cb.BusAddress{HubID: m.HubID, UserID: m.UserID, BotID: m.BotID}
		ack, err := b.Emit(ctx, copyEnv)
		if err != nil {
			acks = append(acks, cb.DeliveryAck{EnvelopeID: copyEnv.EnvelopeID, Status: "denied", ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()})
			continue
		}
		acks = append(acks, ack)
	}
	return acks, nil
}

// Request dispatches a short synchronous RPC locally or through HubCenter.
func (b *LocalBus) Request(ctx context.Context, env cb.BusEnvelope, timeout time.Duration) (cb.BusResponse, error) {
	exec, _ := b.getExecutor(env.Topic)
	authz, err := b.authorizeOutbound(ctx, &env, exec)
	if err != nil {
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrorCodeOf(err), ErrorMsg: err.Error()}, err
	}
	if env.To.IsLocal(b.selfHubID) && env.To.HubID != cb.HubCenterID {
		if exec == nil {
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor}, cb.NewBusError(cb.ErrCodeNoExecutor, fmt.Sprintf("no executor for topic %q", env.Topic))
		}
		return exec.Execute(ctx, authz, env)
	}
	if b.transport == nil {
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeTargetOffline}, cb.NewBusError(cb.ErrCodeTargetOffline, "remote transport unavailable")
	}
	return b.transport.Request(ctx, env, timeout)
}

// DispatchInbound executes an envelope pulled from HubCenter after dedup and scope re-verification.
func (b *LocalBus) DispatchInbound(ctx context.Context, env cb.BusEnvelope) cb.AckItem {
	now := b.now()
	if b.store != nil {
		dup, err := b.store.CheckAndMarkDedup(ctx, env.EnvelopeID, env.Topic, "received", now)
		if err == nil && dup {
			return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "delivered"}
		}
	}
	exec, ok := b.getExecutor(env.Topic)
	if !ok {
		return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "rejected", ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "no executor mounted"}
	}
	// Lightweight revocation re-check to close the in-flight race window.
	// HubCenter advances the synced scope on enqueue (to "accepted" on accept,
	// or to "revoked" on reject/decline/revoke). If the recipient Hub pulls the
	// updated scope snapshot before pulling the corresponding decision/revoke
	// envelope, allow that envelope through so local state and streams converge
	// instead of silently dropping the notification.
	decision := b.policy.Check(env, now)
	if !decision.Allowed {
		spec := b.policy.SpecFor(env.Kind)
		snap := b.policy.Snapshot()
		if sc, ok := snap.MatchScope(env.ScopeID); ok {
			allowPendingDecision := spec.ScopeReq == cb.ScopePendingInvitee &&
				(decision.ErrorCode == cb.ErrCodeScopeDenied || decision.ErrorCode == cb.ErrCodeScopeRevoked) &&
				(sc.Status == cb.ScopeStatusAccepted || sc.Status == cb.ScopeStatusRevoked)
			allowRevokeDelivery := spec.ScopeReq == cb.ScopeRevoke &&
				decision.ErrorCode == cb.ErrCodeScopeRevoked &&
				sc.Status == cb.ScopeStatusRevoked
			if allowPendingDecision || allowRevokeDelivery {
				fromHub := strings.TrimSpace(env.From.HubID)
				if fromHub == "" {
					fromHub = b.selfHubID
				}
				isMember := sc.OwnerHubID == fromHub && sc.OwnerUserID == env.From.UserID
				if !isMember {
					for _, m := range b.policy.ScopeMembersForFanOut(env.ScopeID, env.To) {
						mHub := strings.TrimSpace(m.HubID)
						if mHub == "" {
							mHub = b.selfHubID
						}
						if mHub == fromHub && (m.UserID == "" || m.UserID == env.From.UserID) {
							isMember = true
							break
						}
					}
				}
				if isMember {
					role := "member"
					if spec.ScopeReq == cb.ScopePendingInvitee {
						role = "invitee"
					}
					decision = cb.AuthzDecision{
						Allowed: true,
						AuthzCtx: cb.AuthzContext{
							VerifiedActor: env.From,
							Target:        env.To,
							ScopeID:       env.ScopeID,
							GrantRole:     role,
						},
					}
				}
			}
		}
	}
	if !decision.Allowed {
		return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "rejected", ErrorCode: decision.ErrorCode, ErrorMsg: decision.Reason}
	}
	resp, err := exec.Execute(ctx, decision.AuthzCtx, env)
	if err != nil {
		code := cb.ErrorCodeOf(err)
		if code == cb.ErrCodeScopeRevoked || code == cb.ErrCodeAuthzDenied || code == cb.ErrCodeScopeDenied {
			return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "rejected", ErrorCode: code, ErrorMsg: err.Error()}
		}
		if b.store != nil {
			_ = b.store.DeleteDedup(ctx, env.EnvelopeID)
		}
		return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "retryable", ErrorCode: code, ErrorMsg: err.Error()}
	}
	if !resp.OK && resp.ErrorCode != "" {
		return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "rejected", ErrorCode: resp.ErrorCode, ErrorMsg: resp.ErrorMsg}
	}
	b.applyScopeLifecycleLocal(ctx, env)
	return cb.AckItem{EnvelopeID: env.EnvelopeID, Status: "delivered"}
}

// DispatchInboundRequest executes a synchronous RPC pulled from HubCenter.
func (b *LocalBus) DispatchInboundRequest(ctx context.Context, env cb.BusEnvelope) cb.BusResponse {
	exec, ok := b.getExecutor(env.Topic)
	if !ok {
		return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "no executor mounted"}
	}
	decision := b.policy.Check(env, b.now())
	if !decision.Allowed {
		return cb.BusResponse{OK: false, ErrorCode: decision.ErrorCode, ErrorMsg: decision.Reason}
	}
	resp, err := exec.Execute(ctx, decision.AuthzCtx, env)
	if err != nil {
		code := cb.ErrorCodeOf(err)
		if code == "" {
			code = "INTERNAL"
		}
		return cb.BusResponse{OK: false, ErrorCode: code, ErrorMsg: err.Error()}
	}
	return resp
}

func (b *LocalBus) applyScopeLifecycleLocal(ctx context.Context, env cb.BusEnvelope) {
	spec := b.policy.SpecFor(env.Kind)
	if !spec.UpdatesScope || strings.TrimSpace(env.ScopeID) == "" || b.store == nil {
		return
	}
	now := b.now()
	if env.Topic == cb.TopicCollab {
		existing, _ := b.store.ListScopeMembers(ctx, env.ScopeID)
		if sc, members, ok := cb.ApplyCollabScopeLifecycle(env, existing, now); ok {
			_ = b.UpsertScope(ctx, sc, members)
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
		_ = b.UpsertScope(ctx, sc, members)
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
		_ = b.UpsertScope(ctx, cb.ScopeRecord{ScopeID: env.ScopeID, Topic: env.Topic, Status: status, UpdatedAt: stamp}, nil)
	case cb.ScopeRevoke:
		if ap, ok := env.Payload.(cb.AgentShareEventPayload); ok && strings.EqualFold(strings.TrimSpace(ap.Note), "pause") {
			return
		}
		_ = b.UpsertScope(ctx, cb.ScopeRecord{ScopeID: env.ScopeID, Topic: env.Topic, Status: cb.ScopeStatusRevoked, UpdatedAt: stamp}, nil)
	}
}
