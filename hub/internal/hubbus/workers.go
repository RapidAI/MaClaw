package hubbus

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// WorkerConfig controls background Outbox, Pull, and Cleanup loops.
type WorkerConfig struct {
	FlushInterval   time.Duration
	PullWaitSec     int
	CleanupInterval time.Duration
	RetryBackoffMin time.Duration
	RetryBackoffMax time.Duration
}

func (c WorkerConfig) normalize() WorkerConfig {
	if c.FlushInterval <= 0 {
		c.FlushInterval = cb.DefaultFlushInterval
	}
	if c.PullWaitSec <= 0 {
		c.PullWaitSec = int(cb.DefaultPullWait / time.Second)
	}
	if c.CleanupInterval <= 0 {
		c.CleanupInterval = 5 * time.Minute
	}
	if c.RetryBackoffMin <= 0 {
		c.RetryBackoffMin = time.Second
	}
	if c.RetryBackoffMax <= 0 {
		c.RetryBackoffMax = 30 * time.Second
	}
	return c
}

// RunWorkers starts OutboxWorker, PullWorker, and CleanupWorker until ctx is cancelled.
// It blocks until all worker goroutines exit cleanly.
func RunWorkers(ctx context.Context, bus *LocalBus, t *HTTPTransport, cfg WorkerConfig) {
	if bus == nil || t == nil {
		return
	}
	cfg = cfg.normalize()
	var wg sync.WaitGroup
	wg.Add(3)

	// 1. OutboxWorker: 10ms micro-batch flush + immediate wake for PriorityControl.
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.FlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-bus.FlushSignal():
				if t.creds.ActiveCenterURL() == "" || t.creds.HubID() == "" || t.creds.HubSecret() == "" {
					continue
				}
				_ = FlushOutboxOnce(ctx, bus, t)
			case <-ticker.C:
				if t.creds.ActiveCenterURL() == "" || t.creds.HubID() == "" || t.creds.HubSecret() == "" {
					continue
				}
				_ = FlushOutboxOnce(ctx, bus, t)
			}
		}
	}()

	// 2. PullWorker: initial state sync, then long-poll with bounded exponential backoff on transient errors.
	go func() {
		defer wg.Done()
		backoff := cfg.RetryBackoffMin
		synced := false
		for {
			if ctx.Err() != nil {
				return
			}
			if t.creds.ActiveCenterURL() == "" || t.creds.HubID() == "" || t.creds.HubSecret() == "" {
				synced = false
				select {
				case <-ctx.Done():
					return
				case <-time.After(cfg.RetryBackoffMin):
				}
				continue
			}
			if !synced {
				if pv, sv, rules, scopes, members, serr := t.SyncState(ctx); serr == nil {
					if bus.store != nil {
						_ = bus.store.ReplaceSnapshot(ctx, pv, sv, rules, scopes, members, bus.now())
					}
					_ = bus.ReloadSnapshot(ctx)
					synced = true
				} else if ctx.Err() != nil {
					return
				} else {
					log.Printf("[hubbus] initial sync-state warning: %v", serr)
				}
			}
			if err := PullAndProcessOnce(ctx, bus, t, cfg.PullWaitSec); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("[hubbus] pull warning: %v", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				backoff *= 2
				if backoff > cfg.RetryBackoffMax {
					backoff = cfg.RetryBackoffMax
				}
				continue
			}
			backoff = cfg.RetryBackoffMin
		}
	}()

	// 3. CleanupWorker: small-batch retention sweep (<= 500 rows/batch).
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.CleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if bus.store != nil {
					_, _ = bus.store.CleanupExpiredBatch(ctx, bus.now())
				}
			}
		}
	}()

	wg.Wait()
}

// UserExistsFunc checks whether a user identity exists on this Hub.
type UserExistsFunc func(ctx context.Context, tenantID, email string) (bool, error)

// CenterControlCallbacks holds handlers for all HubCenter -> Hub control callbacks.
type CenterControlCallbacks struct {
	UserExists      UserExistsFunc
	SkillMarketAuth func(ctx context.Context, tenantID, machineID, token string) (bool, string, error)
	UserExport      func(ctx context.Context, tenantID, email string) (string, error)
	UserImport      func(ctx context.Context, tenantID, detail string) error
	UserDelete      func(ctx context.Context, tenantID, email string) error
}

// NewCenterControlExecutor mounts HubCenter -> Hub control callbacks (user_exists)
// so NAT-ed Hubs with no public inbound port remain fully reachable via the Pull/Reply channel.
func NewCenterControlExecutor(userExists UserExistsFunc) cb.Executor {
	return NewCenterControlExecutorAll(CenterControlCallbacks{UserExists: userExists})
}

// NewCenterControlExecutorAll mounts all 5 HubCenter -> Hub control callbacks.
func NewCenterControlExecutorAll(cbs CenterControlCallbacks) cb.Executor {
	return NewFuncExecutor(cb.TopicCenterControl, func(ctx context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
		payload, _ := env.Payload.(cb.CenterControlPayload)
		tenantID := strings.TrimSpace(payload.TenantID)
		switch env.Kind {
		case cb.KindCenterUserExists:
			if cbs.UserExists == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "user_exists handler unavailable"}, nil
			}
			email := strings.TrimSpace(strings.ToLower(payload.Email))
			if email == "" {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeInvalidInput, ErrorMsg: "email is required"}, nil
			}
			exists, err := cbs.UserExists(ctx, tenantID, email)
			if err != nil {
				return cb.BusResponse{OK: false, ErrorCode: "LOOKUP_FAILED", ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{
				OK: true,
				Payload: cb.CenterControlPayload{
					Email:    email,
					TenantID: tenantID,
					Exists:   exists,
					OK:       true,
				},
			}, nil
		case cb.KindCenterSkillMarketAuth:
			if cbs.SkillMarketAuth == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "skillmarket_auth handler unavailable"}, nil
			}
			ok, detail, err := cbs.SkillMarketAuth(ctx, tenantID, payload.MachineID, payload.Token)
			if err != nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeAuthzDenied, ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{
				OK:      ok,
				Payload: cb.CenterControlPayload{TenantID: tenantID, MachineID: payload.MachineID, OK: ok, Detail: detail},
			}, nil
		case cb.KindCenterUserExport:
			if cbs.UserExport == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "user_export handler unavailable"}, nil
			}
			detail, err := cbs.UserExport(ctx, tenantID, strings.TrimSpace(strings.ToLower(payload.Email)))
			if err != nil {
				return cb.BusResponse{OK: false, ErrorCode: "EXPORT_FAILED", ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{OK: true, Payload: cb.CenterControlPayload{TenantID: tenantID, Email: payload.Email, OK: true, Detail: detail}}, nil
		case cb.KindCenterUserImport:
			if cbs.UserImport == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "user_import handler unavailable"}, nil
			}
			if err := cbs.UserImport(ctx, tenantID, payload.Detail); err != nil {
				return cb.BusResponse{OK: false, ErrorCode: "IMPORT_FAILED", ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{OK: true, Payload: cb.CenterControlPayload{TenantID: tenantID, OK: true}}, nil
		case cb.KindCenterUserDelete:
			if cbs.UserDelete == nil {
				return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "user_delete handler unavailable"}, nil
			}
			if err := cbs.UserDelete(ctx, tenantID, strings.TrimSpace(strings.ToLower(payload.Email))); err != nil {
				return cb.BusResponse{OK: false, ErrorCode: "DELETE_FAILED", ErrorMsg: err.Error()}, nil
			}
			return cb.BusResponse{OK: true, Payload: cb.CenterControlPayload{TenantID: tenantID, Email: payload.Email, OK: true}}, nil
		default:
			return cb.BusResponse{OK: false, ErrorCode: cb.ErrCodeNoExecutor, ErrorMsg: "unsupported center_control kind"}, nil
		}
	})
}
