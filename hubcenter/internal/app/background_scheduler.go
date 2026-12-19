package app

import (
	"context"
	"log"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/bgsched"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/config"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/ha"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

// buildHubcenterAppScheduler merges the app-level periodic loops into one
// scheduler goroutine. Before P3-3 each loop owned a goroutine and ticker
// firing at process-start offsets (all at :00 of the same minute), so
// maintenance, pruning and cleanup competed for SQLite at the same instant.
// The scheduler staggers their first runs and keeps the low-frequency ones
// (route reconciliation, HA history prune) away from startup.
func buildHubcenterAppScheduler(cfg *config.Config, provider *sqlite.Provider, haSvc *ha.Service, hubService *hubs.Service, expiredCleanup func(context.Context)) *bgsched.Scheduler {
	sched := bgsched.New("hubcenter")
	add := func(task bgsched.Task) {
		if err := sched.Add(task); err != nil {
			log.Printf("[hubcenter][bgsched] register task %s: %v", task.Name, err)
		}
	}
	if expiredCleanup != nil {
		add(bgsched.Task{
			Name:         "expired-cleanup",
			Interval:     5 * time.Minute,
			InitialDelay: 11 * time.Second,
			Jitter:       2 * time.Second,
			Run:          expiredCleanup,
		})
	}
	if runner := newDBMaintenanceRunner(cfg, provider, haSvc); runner != nil {
		add(bgsched.Task{
			Name:         "db-maintenance",
			Interval:     time.Minute,
			RunOnStart:   true,
			InitialDelay: 3 * time.Second,
			Jitter:       time.Second,
			Run:          runner,
		})
	}
	if hubService != nil {
		add(bgsched.Task{
			Name:         "route-reconciliation",
			Interval:     6 * time.Hour,
			RunOnStart:   true,
			InitialDelay: 2 * time.Minute,
			Run: func(ctx context.Context) {
				reconcileStaleUserRoutesOnce(ctx, hubService)
			},
		})
	}
	if haSvc != nil && cfg != nil {
		haCfg := cfg.HA
		add(bgsched.Task{
			Name:         "ha-history-prune",
			Interval:     haHistoryPruneInterval(haCfg.HistoryPruneIntervalMinutes),
			RunOnStart:   true,
			InitialDelay: 5 * time.Second,
			Jitter:       time.Second,
			Run: func(ctx context.Context) {
				pruneHAHistoryOnce(ctx, haSvc, haCfg.HistoryRetentionDays, haCfg.HistoryMaxRetainedOps, haCfg.HistoryPruneBatchSize)
			},
		})
	}
	return sched
}
