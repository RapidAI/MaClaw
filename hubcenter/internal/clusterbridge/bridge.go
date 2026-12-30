package clusterbridge

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/corelib/cluster/cdc"
)

// CacheHooks wires post-apply cache invalidation callbacks into Hub Center's
// unified CDC engine so remote replicated writes immediately refresh in-memory
// route snapshots, hub auth caches, and LLM registry caches.
type CacheHooks struct {
	OnRouteChanged       func(ctx context.Context)
	OnHubAuthChanged     func(hubID string)
	OnLLMRegistryChanged func()
}

// Bridge adapts the unified corelib/cluster.Engine to Hub Center without
// modifying upper business repositories.
type Bridge struct {
	engine     *cluster.Engine
	stopCancel context.CancelFunc
}

// NewBridge initializes the Hub Center unified cluster Engine, ensures sync_uid
// columns on AUTOINCREMENT tables, registers Hub Center's main SQLite database
// with the Strict Coverage Gate, and attaches post-apply cache invalidation hooks.
// When cfg.Enabled is false, returns (nil, nil) with zero overhead.
func NewBridge(ctx context.Context, writeDB, readDB *sql.DB, cfg cluster.Config, opts cluster.EngineOptions, hooks CacheHooks) (*Bridge, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	eng, err := cluster.NewEngine(ctx, writeDB, readDB, cfg, opts)
	if err != nil {
		return nil, err
	}
	if err := cdc.InitClusterSchema(ctx, writeDB); err != nil {
		eng.Stop()
		return nil, fmt.Errorf("init hubcenter cdc schema: %w", err)
	}
	if err := EnsureHubCenterSyncUIDColumns(ctx, writeDB); err != nil {
		eng.Stop()
		return nil, err
	}
	policies, err := filterExistingPolicies(ctx, writeDB, HubCenterMainDBPolicies())
	if err != nil {
		eng.Stop()
		return nil, fmt.Errorf("inspect hubcenter tables: %w", err)
	}
	dom, err := eng.RegisterDatabase(ctx, "main", writeDB, readDB, policies, true)
	if err != nil {
		eng.Stop()
		return nil, fmt.Errorf("register hubcenter main cdc domain: %w", err)
	}
	stopCtx, stopCancel := context.WithCancel(context.Background())
	routeTrigger := newCoalescedTrigger(func() {
		if stopCtx.Err() != nil || hooks.OnRouteChanged == nil {
			return
		}
		rCtx, cancel := context.WithTimeout(stopCtx, 15*time.Second)
		defer cancel()
		hooks.OnRouteChanged(rCtx)
	})
	llmTrigger := newCoalescedTrigger(func() {
		if stopCtx.Err() != nil || hooks.OnLLMRegistryChanged == nil {
			return
		}
		hooks.OnLLMRegistryChanged()
	})

	routeTableSet := map[string]bool{
		"hub_instances": true, "hub_domain_routes": true, "hub_user_links": true,
		"invitation_code_routes": true, "hub_cluster_endpoints": true, "hub_cluster_domains": true,
		"blocked_emails": true, "blocked_ips": true, "system_settings": true,
	}
	dom.OnBatchApplied(func(events []cdc.AppliedEvent) {
		var needRoute, needLLM bool
		var seenHubAuth map[string]bool
		for _, ev := range events {
			if ev.Table == "hub_instances" && hooks.OnHubAuthChanged != nil {
				hubID := unquoteSyncKey(ev.SyncKey)
				if hubID != "" {
					if seenHubAuth == nil {
						seenHubAuth = make(map[string]bool)
					}
					if !seenHubAuth[hubID] {
						seenHubAuth[hubID] = true
						hooks.OnHubAuthChanged(hubID)
					}
				}
			}
			if routeTableSet[ev.Table] {
				needRoute = true
			}
			if strings.HasPrefix(ev.Table, "llm_") || strings.HasPrefix(ev.Table, "token_bank_") {
				needLLM = true
			}
		}
		if needRoute && hooks.OnRouteChanged != nil {
			routeTrigger.Fire()
		}
		if needLLM && hooks.OnLLMRegistryChanged != nil {
			llmTrigger.Fire()
		}
	})
	return &Bridge{engine: eng, stopCancel: stopCancel}, nil
}

// Engine returns the underlying unified cluster.Engine.
func (b *Bridge) Engine() *cluster.Engine {
	if b == nil {
		return nil
	}
	return b.engine
}

// Start launches background CDC sync, peer gossip, and async Seed-Join retry if SeedURLs are configured.
func (b *Bridge) Start(ctx context.Context) {
	if b == nil || b.engine == nil {
		return
	}
	b.engine.Start(ctx)
}

// Stop shuts down the background cluster loops cleanly.
func (b *Bridge) Stop() {
	if b == nil {
		return
	}
	if b.stopCancel != nil {
		b.stopCancel()
	}
	if b.engine != nil {
		b.engine.Stop()
	}
}

// RegisterHTTPRoutes mounts /api/internal/cluster/*, /api/client/{quality,endpoints}, and /api/admin/cluster/*.
func (b *Bridge) RegisterHTTPRoutes(mux *http.ServeMux, adminAuth func(http.Handler) http.Handler) {
	if b == nil || b.engine == nil || mux == nil {
		return
	}
	b.engine.RegisterRoutes(mux, adminAuth, nil)
}

func filterExistingPolicies(ctx context.Context, db *sql.DB, all []cdc.TableSyncPolicy) ([]cdc.TableSyncPolicy, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	existing := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]cdc.TableSyncPolicy, 0, len(all))
	for _, p := range all {
		if existing[p.Table] {
			out = append(out, p)
		}
	}
	return out, nil
}

func unquoteSyncKey(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

// coalescedTrigger coalesces burst post-apply notifications (e.g. a 200-row CDC batch)
// into a single immediate run plus at most one trailing re-run if another event arrives mid-run.
type coalescedTrigger struct {
	fn      func()
	mu      sync.Mutex
	running bool
	dirty   bool
}

func newCoalescedTrigger(fn func()) *coalescedTrigger {
	return &coalescedTrigger{fn: fn}
}

func (c *coalescedTrigger) Fire() {
	if c == nil || c.fn == nil {
		return
	}
	c.mu.Lock()
	if c.running {
		c.dirty = true
		c.mu.Unlock()
		return
	}
	c.running = true
	c.dirty = false
	c.mu.Unlock()

	completed := false
	defer func() {
		if !completed {
			c.mu.Lock()
			c.running = false
			c.dirty = false
			c.mu.Unlock()
		}
	}()

	for {
		c.fn()
		c.mu.Lock()
		if !c.dirty {
			c.running = false
			completed = true
			c.mu.Unlock()
			return
		}
		c.dirty = false
		c.mu.Unlock()
	}
}

var _ cdc.ApplyHook
