package app

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/bgsched"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/center"
	"github.com/RapidAI/CodeClaw/hub/internal/chat"
	"github.com/RapidAI/CodeClaw/hub/internal/clusterbridge"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
	"github.com/RapidAI/CodeClaw/hub/internal/device"
	"github.com/RapidAI/CodeClaw/hub/internal/diagnostics"
	"github.com/RapidAI/CodeClaw/hub/internal/dingtalk"
	"github.com/RapidAI/CodeClaw/hub/internal/feishu"
	"github.com/RapidAI/CodeClaw/hub/internal/httpapi"
	"github.com/RapidAI/CodeClaw/hub/internal/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/mail"
	"github.com/RapidAI/CodeClaw/hub/internal/qqbot"
	"github.com/RapidAI/CodeClaw/hub/internal/session"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
	"github.com/RapidAI/CodeClaw/hub/internal/wecom"
	"github.com/RapidAI/CodeClaw/hub/internal/ws"
)

type App struct {
	Config          *config.Config
	ConfigPath      string // path to YAML config file (for runtime updates)
	Provider        *sqlite.Provider
	ClusterBridge   *clusterbridge.Bridge
	AdminService    *auth.AdminService
	IdentityService *auth.IdentityService
	CenterService   *center.Service
	DeviceService   *device.Service
	SessionService  *session.Service
	Mailer          mail.Mailer
	WSGateway       *ws.Gateway
	HTTPHandler     http.Handler
	KnowledgeShares store.KnowledgeShareRepository
	LLMBilling      store.LLMBillingLedgerRepository

	// FailureRecorder buffers diagnostic failure events; Close flushes it
	// during graceful shutdown.
	FailureRecorder *diagnostics.FailureEventRecorder

	// IM modules (Agent Passthrough)
	MessageRouter  *im.MessageRouter
	IMAdapter      *im.Adapter
	FeishuPlugin   *feishu.FeishuPlugin
	QQBotPlugin    *qqbot.Plugin
	WecomPlugin    *wecom.Plugin
	DingTalkPlugin *dingtalk.Plugin
	QQRemotePlugin *im.RemoteGatewayPlugin
	TelegramPlugin *im.RemoteGatewayPlugin

	// Chat module
	ChatNotifier *chat.Notifier

	// Cross-Hub Unified Message Bus (HubBus)
	HubBus          *hubbus.LocalBus
	HubBusTransport *hubbus.HTTPTransport
	HubBusData      *hubbus.DataClient
	hubBusCancel    context.CancelFunc

	tenantAdminRouteReconciliationOnce sync.Once
}

func (a *App) StartBackgroundTasks() {
	if a.ClusterBridge != nil {
		a.ClusterBridge.Start(context.Background())
	}
	if a.CenterService != nil {
		a.CenterService.StartBackgroundSync()
	}
	// Keep a hub from staying in the "missing" model-runtime state forever
	// after a binary-only upgrade or an interrupted earlier prefetch.
	go httpapi.EnsureModelDownload(a.Config, a.ConfigPath)
	a.tenantAdminRouteReconciliationOnce.Do(func() {
		startTenantAdminRouteReconciliationLoop(a.AdminService, a.CenterService)
	})
	// Merge the low-frequency retention/cleanup sweeps into one scheduler so
	// they do not each own a goroutine+ticker and do not collide at startup.
	sched := bgsched.New("hub")
	if a.KnowledgeShares != nil {
		if err := sched.Add(bgsched.Task{
			Name:       "knowledge-share-expiry",
			Interval:   time.Hour,
			RunOnStart: true,
			Run: func(ctx context.Context) {
				a.cleanupKnowledgeShareExpiry(ctx)
			},
		}); err != nil {
			log.Printf("[bgsched] register knowledge-share-expiry: %v", err)
		}
	}
	if a.LLMBilling != nil {
		if err := sched.Add(bgsched.Task{
			Name:         "billing-outbox-retention",
			Interval:     24 * time.Hour,
			RunOnStart:   true,
			InitialDelay: 2 * time.Minute,
			Jitter:       5 * time.Minute,
			Run: func(ctx context.Context) {
				a.pruneBillingOutbox(ctx)
			},
		}); err != nil {
			log.Printf("[bgsched] register billing-outbox-retention: %v", err)
		}
	}
	go sched.Run(context.Background())
}

func (a *App) cleanupKnowledgeShareExpiry(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	deleted, err := a.KnowledgeShares.DeleteExpired(ctx, time.Now().UTC())
	if err != nil {
		log.Printf("[knowledge-shares] expiry cleanup failed: %v", err)
		return
	}
	if deleted > 0 {
		log.Printf("[knowledge-shares] expired shares deleted: %d", deleted)
	}
}

// pruneBillingOutbox keeps the transactional billing outbox bounded: no
// consumer is attached yet, and 30 days of retained events is far beyond any
// lag one could have when it lands.
func (a *App) pruneBillingOutbox(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	deleted, err := a.LLMBilling.PruneOutbox(ctx, time.Now().UTC().Add(-30*24*time.Hour))
	if err != nil {
		log.Printf("[billing-outbox] retention prune failed: %v", err)
		return
	}
	if deleted > 0 {
		log.Printf("[billing-outbox] stale events pruned: %d", deleted)
	}
}

// Close stops cluster workers and flushes buffered diagnostic records before exit.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	if a.hubBusCancel != nil {
		a.hubBusCancel()
	}
	if a.ClusterBridge != nil {
		a.ClusterBridge.Stop()
	}
	if a.FailureRecorder == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.FailureRecorder.Close(ctx)
}
