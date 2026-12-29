package ha

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/cardstore"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/diagnostics"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/notification"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

const (
	EntityBlockedEmail          = "blocked_email"
	EntityBlockedIP             = "blocked_ip"
	EntityNewsArticle           = "news_article"
	EntityHubInstance           = "hub_instance"
	EntityHubDomainRoute        = "hub_domain_route"
	EntityHubUserLink           = "hub_user_link"
	EntityInvitationCodeRoute   = "invitation_code_route"
	EntitySystemSetting         = "system_setting"
	EntityGossipSnapshot        = "gossip_snapshot"
	EntitySkillHubSnapshot      = "skillhub_snapshot"
	EntityLatexTemplateSnapshot = "latex_template_snapshot"
	EntitySkillMarketSnapshot   = "skillmarket_snapshot"
	EntityPetStoreSnapshot      = "pet_store_snapshot"
	EntityPetStoreMetrics       = "pet_store_metrics"
	EntityExpertMarketSnapshot  = "expert_market_snapshot"
	EntityExpertMarketMetrics   = "expert_market_metrics"
	// EntityExpertMarketCategories replicates the AI Expert Market category
	// taxonomy as one full-list upsert keyed "categories". A full list keeps
	// deletes and reorders convergent; the payload is tiny and deduplicated.
	EntityExpertMarketCategories = "expert_market_categories"
	EntityLLMCardType            = "llm_card_type"
	EntityLLMTenantAuth          = "llm_tenant_authorization"
	EntityLLMCardOrder           = "llm_card_order"
	EntityLLMNodeBinding         = "llm_node_binding"
	EntityLLMUsageBatch          = "llm_usage_batch"
	EntityTokenBankLedgerBatch   = "token_bank_ledger_batch"
	// EntityTokenBankPriceBook replicates the price rules an admin edits.
	//
	// Unlike the ledger, this table is read on the hot path: every proxied
	// request resolves its unit prices through it. A node holding a stale copy
	// charges — and credits — a different amount for the same model, which is
	// not a rounding difference but a per-node price list. It is small and
	// written only by an admin, so replicating it costs nothing and removes a
	// class of "why did this call earn less than that one" that no log can
	// explain.
	EntityTokenBankPriceBook = "token_bank_price_book"
	EntityNotification       = "notification"

	OpUpsert = "upsert"
	OpDelete = "delete"

	maxPendingPushOpsPerPeer = 4000
	maxPushBatchOps          = 2000
	haOpsFallbackPageSize    = 1000

	// maxPendingPushBytesPerPeer caps the *retained bytes* of the per-peer push
	// queue. The op-count cap above is not enough on its own: a single
	// system_setting snapshot (llm_official_class_head_v1 keeps its training
	// samples in one setting) can be ~1MB, so 4000 queued ops is up to ~4GB of
	// resident memory per peer and OOM-killed hc-3 (15.5GB RSS) on 2026-09-16.
	// Two signed-body budgets (64MB each) leave room for a full batch plus the
	// next one already queued.
	maxPendingPushBytesPerPeer = 2 * haMaxPushBodyBudget

	// pendingPushOpFramingBytes approximates the per-op JSON overhead that
	// json.Marshal adds around the payload (keys, quotes, escaping, separators).
	pendingPushOpFramingBytes = 256

	// haPushGzipMinBytes skips gzip on tiny push bodies where headers/CPU
	// outweigh bandwidth savings.
	haPushGzipMinBytes = 1024

	// haPushBackoffBase and haPushBackoffMax bound per-peer retry backoff after
	// a failed push so a dead peer does not trigger repeated marshaling, RSA
	// signing, and 10s timeouts on every local write.
	haPushBackoffBase = 5 * time.Second
	haPushBackoffMax  = 60 * time.Second
)

var (
	opIDCounter          uint64
	fallbackHAHTTPClient = newHAHTTPClient(8 * time.Second)
)

type InvalidRemoteOpError struct {
	Reason string
}

func (e InvalidRemoteOpError) Error() string {
	if strings.TrimSpace(e.Reason) == "" {
		return "invalid remote op"
	}
	return e.Reason
}

type Service struct {
	nodeID        string
	nodeName      string
	advertiseURL  string
	publicURL     string
	clusterSecret string
	privateKey    *rsa.PrivateKey
	publicKeyPEM  string

	// local sync record counts are stable over seconds; admin status polling
	// reuses this short cache instead of re-running 20+ COUNT(*) queries
	// per request (DB-10).
	countsCacheMu sync.Mutex
	countsCache   map[string]int64
	countsCacheAt time.Time

	ops                           store.HASyncOpRepository
	cursors                       store.HAPeerCursorRepository
	versions                      store.HAEntityVersionRepository
	blockedEmails                 store.BlockedEmailRepository
	blockedIPs                    store.BlockedIPRepository
	news                          store.NewsRepository
	hubs                          store.HubRepository
	routes                        store.HubDomainRouteRepository
	links                         store.HubUserLinkRepository
	invitationRoutes              store.InvitationCodeRouteRepository
	settings                      store.SystemSettingsRepository
	gossip                        store.GossipRepository
	skillStore                    *skill.SkillStore
	skillMarket                   *skillmarket.Store
	latexTemplateSnapshotApplier  func(context.Context, json.RawMessage) error
	latexTemplateSnapshotDumper   func(context.Context) (any, int, error)
	latexTemplateRecordCounter    func(context.Context) (int64, error)
	petStoreSnapshotApplier       func(context.Context, json.RawMessage) error
	petStoreMetricsApplier        func(context.Context, json.RawMessage) error
	expertMarketSnapshotApplier   func(context.Context, string, json.RawMessage) error
	expertMarketMetricsApplier    func(context.Context, json.RawMessage) error
	expertMarketCategoriesApplier func(context.Context, string, json.RawMessage) error
	llmRegistryCacheInvalidator   func()
	hubAuthCacheInvalidator       func(string)
	officialClassHeadAck          func(string)
	cardTypes                     cardstore.CardTypeRepository
	cardOrders                    cardstore.PurchaseOrderRepository
	llmAuthorizations             llmservice.TenantAuthorizationRepository
	llmBindings                   store.LLMNodeBindingRepository
	llmUsage                      llmservice.UsageBatchRepository
	tokenBankLedger               TokenBankLedgerRepository
	tokenBankPriceBook            TokenBankPriceBookRepository
	notifications                 notification.Store
	heartbeatSync                 store.HAHeartbeatSyncStateRepository
	heartbeatSyncMinInterval      time.Duration
	peerLagGrace                  time.Duration
	peerProbeInterval             time.Duration
	heartbeatLastSynced           sync.Map

	mu             sync.RWMutex
	opMu           sync.Mutex
	cursorMu       sync.Mutex
	peers          map[string]*PeerRuntimeState
	peerPublicKeys map[string]*rsa.PublicKey
	client         *http.Client
	pushSem        chan struct{}
	pushMu         sync.Mutex
	pushPending    map[string][]*store.HASyncOp
	pushRunning    map[string]bool
	pushFailStreak map[string]int
	pushRetryAfter map[string]time.Time
	pushWake       map[string]chan struct{}
	pushDebounce   time.Duration
	snapshotMu     sync.Mutex
	snapshotHashes map[string]string
	refresher      interface{ Rebuild(context.Context) error }
	recorder       *diagnostics.FailureEventRecorder
	nowFn          func() time.Time

	// onPeerRecovered notifies the syncer when a peer transitions from
	// unreachable to reachable so idle backoff resets immediately.
	onPeerRecovered func(nodeID string)

	// bindingInvalidate evicts the local binding manager's cached state for a
	// (hub, tenant) key after a replicated binding op is applied, so a
	// tombstone written by another node's release is visible to TryBind
	// immediately instead of after the cached lease wall-clock expires.
	bindingInvalidate func(hubID, tenantID string)
}

func (s *Service) SetFailureEventRecorder(recorder *diagnostics.FailureEventRecorder) {
	s.recorder = recorder
}

func (s *Service) recordFailure(ctx context.Context, category, eventCode, message, entityID string, details map[string]any) {
	if s == nil || s.recorder == nil {
		return
	}
	tenantID := ""
	if raw, ok := details["tenant_id"]; ok {
		tenantID = strings.TrimSpace(fmt.Sprint(raw))
	}
	s.recorder.Record(ctx, diagnostics.FailureEventInput{
		TenantID:  tenantID,
		Category:  category,
		EventCode: eventCode,
		Message:   message,
		EntityID:  entityID,
		Details:   details,
	})
}

type localOpAppender interface {
	AppendLocalWithVersion(ctx context.Context, op *store.HASyncOp) (int64, error)
}

// localOpForceAppender always writes a new local op even when payload is unchanged.
type localOpForceAppender interface {
	AppendLocalWithVersionForced(ctx context.Context, op *store.HASyncOp) (int64, error)
}

type remoteOpRecorder interface {
	AppendRemoteIfMissing(ctx context.Context, op *store.HASyncOp) error
}

// remoteOpBatchStore is the optional batch capability ApplyRemoteOps uses
// (DB-9): bulk applied/version lookups plus one metadata write transaction per
// pulled batch. Repositories without it keep the per-op path.
type remoteOpBatchStore interface {
	AppliedOpIDs(ctx context.Context, opIDs []string) (map[string]bool, error)
	EntityVersions(ctx context.Context, refs []store.HAEntityKey) (map[store.HAEntityKey]*store.HAEntityVersion, error)
	RecordRemoteBookkeeping(ctx context.Context, ops []*store.HASyncOp, versions []*store.HAEntityVersion, applied []*store.HAAppliedOp) error
}

type metaOpLister interface {
	ListMetaAfterSeq(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error)
}

type seqOpLister interface {
	ListBySeqs(ctx context.Context, seqs []int64) ([]*store.HASyncOp, error)
}

type seqBoundsReader interface {
	GetSeqBounds(ctx context.Context) (maxSeq int64, minSeq int64, err error)
}

type hubInstanceConflictReplacer interface {
	ReplaceConflictingHubInstance(ctx context.Context, hub *store.HubInstance) error
}

type historyPruner interface {
	PruneHistory(ctx context.Context, cutoff time.Time, maxRetainedOps, batchSize int64) (*store.HAPruneResult, error)
}

type ackHistoryPruner interface {
	PruneHistoryWithAck(ctx context.Context, cutoff time.Time, maxRetainedOps, batchSize int64, floor store.HAPeerAckFloor) (*store.HAPruneResult, error)
}

type peerAckReader interface {
	MinPeerAck(ctx context.Context, peerIDs []string, lagGrace time.Duration) (store.HAPeerAckFloor, error)
}

type peerAckRecorder interface {
	RecordPeerAck(ctx context.Context, peerNodeID string, ackSeq int64, protocol int) error
}

type snapshotHeadReader interface {
	ListSnapshotHeads(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error)
}

// ErrReplicaNotReady means an HA operation reached this node before the
// corresponding local repository was attached.  Returning an error is
// intentional: the sync cursor must not advance or mark the operation applied,
// otherwise the replicated data would be silently lost on this node.
var ErrReplicaNotReady = errors.New("ha replica repository not ready")

func NewService(nodeID, nodeName, advertiseURL, clusterSecret string, peers []StaticPeer) *Service {
	nodeID = strings.TrimSpace(nodeID)
	peerMap := make(map[string]*PeerRuntimeState, len(peers))
	peerKeys := make(map[string]*rsa.PublicKey, len(peers))
	for _, peer := range peers {
		id := strings.TrimSpace(peer.NodeID)
		if id == "" || id == nodeID {
			continue
		}
		peerMap[id] = &PeerRuntimeState{
			NodeID:        id,
			NodeName:      strings.TrimSpace(peer.NodeName),
			BaseURL:       strings.TrimRight(strings.TrimSpace(peer.BaseURL), "/"),
			PublicURL:     strings.TrimRight(strings.TrimSpace(peer.PublicURL), "/"),
			PublicKeyPEM:  strings.TrimSpace(peer.PublicKeyPEM),
			ServiceStatus: "unknown",
			ClusterStatus: "unknown",
		}
		if pub, err := parseRSAPublicKeyPEM(peer.PublicKeyPEM); err == nil && pub != nil {
			peerKeys[id] = pub
		}
	}

	return &Service{
		nodeID:                   nodeID,
		nodeName:                 strings.TrimSpace(nodeName),
		advertiseURL:             strings.TrimRight(strings.TrimSpace(advertiseURL), "/"),
		clusterSecret:            strings.TrimSpace(clusterSecret),
		peers:                    peerMap,
		peerPublicKeys:           peerKeys,
		client:                   newHAHTTPClient(8 * time.Second),
		pushSem:                  make(chan struct{}, 16),
		pushPending:              make(map[string][]*store.HASyncOp),
		pushRunning:              make(map[string]bool),
		pushFailStreak:           make(map[string]int),
		pushRetryAfter:           make(map[string]time.Time),
		pushWake:                 make(map[string]chan struct{}),
		pushDebounce:             50 * time.Millisecond,
		snapshotHashes:           make(map[string]string),
		heartbeatSyncMinInterval: 10 * time.Second,
	}
}

func (s *Service) SetPublicURL(publicURL string) {
	if s == nil {
		return
	}
	s.publicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
}

// PublicURL returns the node-local client-facing URL configured for HA.
func (s *Service) PublicURL() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicURL
}

// OwnsPublicOrigin reports whether originURL belongs to this node.  The value
// is deliberately sourced from this process's HA configuration, not from a
// HA-replicated system setting: attachment files are never replicated.
func (s *Service) OwnsPublicOrigin(originURL string) bool {
	if s == nil {
		return false
	}
	originURL = strings.TrimRight(strings.TrimSpace(originURL), "/")
	publicURL := strings.TrimRight(strings.TrimSpace(s.PublicURL()), "/")
	return originURL != "" && publicURL != "" && strings.EqualFold(originURL, publicURL)
}

// InternalURLForPublicOrigin resolves a report's client-facing origin URL to
// the peer's HA transport URL.  Administrative peer calls must not depend on
// the public reverse proxy: that proxy may be unhealthy while the HA service
// itself remains reachable on its advertised address.
func (s *Service) InternalURLForPublicOrigin(originURL string) string {
	if s == nil {
		return ""
	}
	originURL = strings.TrimRight(strings.TrimSpace(originURL), "/")
	if originURL == "" {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, peer := range s.peers {
		if peer == nil || !strings.EqualFold(strings.TrimRight(peer.PublicURL, "/"), originURL) {
			continue
		}
		return peerTransportURL(peer)
	}
	return ""
}

// clientFacingURL returns the URL that should be exposed to external clients.
// Prefers publicURL over advertiseURL.
func (s *Service) clientFacingURL() string {
	if s.publicURL != "" {
		return s.publicURL
	}
	return s.advertiseURL
}

func (s *Service) SetPushDebounceInterval(d time.Duration) {
	if s == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.pushMu.Lock()
	s.pushDebounce = d
	s.pushMu.Unlock()
}

func (s *Service) AttachStore(st *store.Store) {
	if s == nil || st == nil {
		return
	}
	s.ops = st.HASyncOps
	s.cursors = st.HAPeerCursors
	s.versions = st.HAEntityVersions
	s.blockedEmails = st.BlockedEmails
	s.blockedIPs = st.BlockedIPs
	s.news = st.News
	s.hubs = st.Hubs
	s.routes = st.HubDomainRoutes
	s.links = st.HubUserLinks
	s.invitationRoutes = st.InvitationCodeRoutes
	s.settings = st.System
	s.gossip = st.Gossip
	s.heartbeatSync = st.HAHeartbeatSync
}

func (s *Service) AttachSkillStore(ss *skill.SkillStore) {
	if s == nil {
		return
	}
	s.skillStore = ss
}

func (s *Service) AttachSkillMarket(sm *skillmarket.Store) {
	if s == nil {
		return
	}
	s.skillMarket = sm
}

// SetPetStoreSnapshotApplier connects the HTTP-owned Pet Store storage to HA
// without coupling the HA package to the HTTP API package.
// SetLatexTemplateSnapshotApplier connects the HTTP-owned LaTeX catalogue to
// HA without coupling the HA package to the HTTP API package. Application
// replaces the peer catalogue, including package bytes, the same way a skill
// snapshot replaces the peer skill library.
func (s *Service) SetLatexTemplateSnapshotApplier(fn func(context.Context, json.RawMessage) error) {
	if s == nil {
		return
	}
	s.latexTemplateSnapshotApplier = fn
}

func (s *Service) SetLatexTemplateSnapshotDumper(fn func(context.Context) (any, int, error)) {
	if s == nil {
		return
	}
	s.latexTemplateSnapshotDumper = fn
}

func (s *Service) SetLatexTemplateRecordCounter(fn func(context.Context) (int64, error)) {
	if s == nil {
		return
	}
	s.latexTemplateRecordCounter = fn
}

func (s *Service) SetPetStoreSnapshotApplier(fn func(context.Context, json.RawMessage) error) {
	if s == nil {
		return
	}
	s.petStoreSnapshotApplier = fn
}

func (s *Service) SetPetStoreMetricsApplier(fn func(context.Context, json.RawMessage) error) {
	if s == nil {
		return
	}
	s.petStoreMetricsApplier = fn
}

func (s *Service) SetExpertMarketSnapshotApplier(fn func(context.Context, string, json.RawMessage) error) {
	if s == nil {
		return
	}
	s.expertMarketSnapshotApplier = fn
}

func (s *Service) SetExpertMarketMetricsApplier(fn func(context.Context, json.RawMessage) error) {
	if s == nil {
		return
	}
	s.expertMarketMetricsApplier = fn
}

func (s *Service) SetExpertMarketCategoriesApplier(fn func(context.Context, string, json.RawMessage) error) {
	if s == nil {
		return
	}
	s.expertMarketCategoriesApplier = fn
}

// SetLLMRegistryCacheInvalidator drops the HubCenter LLM registry memory cache
// after a replica applies llm_service_registry so pause/resume is not delayed
// by the 30s LoadRegistry TTL.
func (s *Service) SetLLMRegistryCacheInvalidator(fn func()) {
	if s == nil {
		return
	}
	s.llmRegistryCacheInvalidator = fn
}

// SetHubAuthCacheInvalidator drops a hub credential cached by hubs.Service
// after a replica applies a hub upsert/delete, so a disabled hub or rotated
// secret takes effect on this node immediately rather than after the 30s TTL.
func (s *Service) SetHubAuthCacheInvalidator(fn func(string)) {
	if s == nil {
		return
	}
	s.hubAuthCacheInvalidator = fn
}

func (s *Service) invalidateHubAuth(hubID string) {
	if s == nil || s.hubAuthCacheInvalidator == nil || strings.TrimSpace(hubID) == "" {
		return
	}
	s.hubAuthCacheInvalidator(hubID)
}

func (s *Service) SetOfficialClassHeadRemoteAck(fn func(string)) {
	if s == nil {
		return
	}
	s.officialClassHeadAck = fn
}

func (s *Service) AttachCardTypes(repo cardstore.CardTypeRepository) {
	if s == nil {
		return
	}
	s.cardTypes = repo
}

func (s *Service) AttachCardOrders(repo cardstore.PurchaseOrderRepository) {
	if s == nil {
		return
	}
	s.cardOrders = repo
}

func (s *Service) AttachNotificationStore(repo notification.Store) {
	if s == nil {
		return
	}
	s.notifications = repo
}

func (s *Service) AttachLLMAuthorizations(repo llmservice.TenantAuthorizationRepository) {
	if s == nil {
		return
	}
	s.llmAuthorizations = repo
}

func (s *Service) AttachLLMBindings(repo store.LLMNodeBindingRepository) {
	if s == nil {
		return
	}
	s.llmBindings = repo
}

// SetBindingInvalidator registers a callback that evicts the local binding
// manager's cached state for a key whenever a replicated binding op lands.
func (s *Service) SetBindingInvalidator(fn func(hubID, tenantID string)) {
	if s == nil {
		return
	}
	s.bindingInvalidate = fn
}

func (s *Service) SetRouteSnapshotRefresher(refresher interface{ Rebuild(context.Context) error }) {
	if s == nil {
		return
	}
	s.refresher = refresher
}
func (s *Service) NodeID() string {
	if s == nil {
		return ""
	}
	return s.nodeID
}

// LookupNodeURL returns the client-facing base URL for a cluster node ID.
// Hub uses this on LLM 409 redirects so it can jump to the tenant owner.
func (s *Service) LookupNodeURL(nodeID string) string {
	if s == nil {
		return ""
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return ""
	}
	s.mu.RLock()
	selfID := s.nodeID
	selfURL := strings.TrimRight(strings.TrimSpace(s.clientFacingURL()), "/")
	s.mu.RUnlock()
	if strings.EqualFold(nodeID, selfID) {
		return selfURL
	}
	for _, peer := range s.listPeerStates() {
		if peer == nil || !strings.EqualFold(strings.TrimSpace(peer.NodeID), nodeID) {
			continue
		}
		if u := strings.TrimRight(strings.TrimSpace(peer.PublicURL), "/"); u != "" {
			return u
		}
		return strings.TrimRight(strings.TrimSpace(peer.BaseURL), "/")
	}
	return ""
}

// LookupInternalURL returns the HA transport base URL for a cluster node ID.
// Peer calls must use advertise/base URLs, not the public reverse proxy.
func (s *Service) LookupInternalURL(nodeID string) string {
	url, _, _ := s.AccessPeer(nodeID)
	return url
}

// AccessPeer returns the HA transport URL, reachability, and last RTT for nodeID.
func (s *Service) AccessPeer(nodeID string) (internalURL string, reachable bool, rttMs int64) {
	if s == nil {
		return "", false, 0
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return "", false, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if strings.EqualFold(nodeID, s.nodeID) {
		return strings.TrimRight(strings.TrimSpace(s.advertiseURL), "/"), true, 0
	}
	peer := s.peers[nodeID]
	if peer == nil {
		for id, item := range s.peers {
			if item != nil && strings.EqualFold(id, nodeID) {
				peer = item
				break
			}
		}
	}
	if peer == nil {
		return "", false, 0
	}
	return peerTransportURL(peer), peer.Reachable, peer.RTTMs
}

func peerTransportURL(peer *PeerRuntimeState) string {
	if peer == nil {
		return ""
	}
	url := strings.TrimRight(strings.TrimSpace(peer.BaseURL), "/")
	if url == "" {
		url = strings.TrimRight(strings.TrimSpace(peer.PublicURL), "/")
	}
	return url
}

func (s *Service) NodeName() string {
	if s == nil {
		return ""
	}
	return s.nodeName
}

// ListAccessNodes returns this node plus configured HA peers for provider
// access-scope pickers. Self is always listed first and treated as reachable.
func (s *Service) ListAccessNodes() []AccessNode {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	selfID := strings.TrimSpace(s.nodeID)
	selfName := strings.TrimSpace(s.nodeName)
	selfHost := accessNodeHost(s.publicURL)
	if selfHost == "" {
		selfHost = accessNodeHost(s.advertiseURL)
	}
	s.mu.RUnlock()
	if selfName == "" {
		selfName = selfID
	}
	out := []AccessNode{{
		NodeID:    selfID,
		Name:      selfName,
		Host:      selfHost,
		Reachable: true,
		Self:      true,
	}}
	for _, peer := range s.listPeerStates() {
		if peer == nil {
			continue
		}
		id := strings.TrimSpace(peer.NodeID)
		if id == "" || strings.EqualFold(id, selfID) {
			continue
		}
		name := strings.TrimSpace(peer.NodeName)
		if name == "" {
			name = id
		}
		host := accessNodeHost(peer.PublicURL)
		if host == "" {
			host = accessNodeHost(peer.BaseURL)
		}
		out = append(out, AccessNode{
			NodeID:    id,
			Name:      name,
			Host:      host,
			Reachable: peer.Reachable,
		})
	}
	return out
}

func accessNodeHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Host)
}

// OwnsScheduledDispatch reports whether this node may release due drafts.
// The owner is the lexicographically smallest node id among this process
// and peers that are still candidates. A peer that has not been unreachable
// for a full probe interval plus one cascade attempt stays a candidate. One
// failed probe, or a deferred push, is not long enough for another node to
// send the same draft.
//
// A higher peer this process has not yet observed may be mid-send from
// while this node was down, so dispatch waits for that first pull or probe.
// Once the attempt has failed, that higher peer no longer blocks: a down
// peer with a greater id is not the sender, and the grace decides when it
// is out. A lower peer stays the owner until it has been unreachable
// through the grace, so a missing pull does not add another wait. A single
// failed probe does not clear a pull that already succeeded.
func (s *Service) OwnsScheduledDispatch() bool {
	if s == nil {
		return true
	}
	self := strings.TrimSpace(s.nodeID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if self == "" {
		return len(s.peers) == 0
	}
	now := time.Now().UTC()
	grace := s.scheduledDispatchGraceLocked()
	best := self
	for _, peer := range s.peers {
		if peer == nil {
			continue
		}
		id := strings.TrimSpace(peer.NodeID)
		if id == "" || id == self {
			continue
		}
		if peerScheduledDispatchDown(peer, now, grace) {
			continue
		}
		if !peer.dispatchSynced && id > self && peer.unreachableSince == nil {
			return false
		}
		if id < best {
			best = id
		}
	}
	return best == self
}

// DispatchIdentity is the node id written on a scheduled-send lease.
func (s *Service) DispatchIdentity() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.nodeID)
}

// DispatchLease is how long peers must honor a send this process started.
// It is one probe interval plus one cascade attempt, which is longer than
// the time the next log pull needs to observe the published row.
func (s *Service) DispatchLease() time.Duration {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scheduledDispatchGraceLocked()
}

// SetPeerProbeInterval is the HA probe period. Dispatch takeover waits one
// period plus a cascade attempt, so a missed probe can still succeed before
// another node releases the draft.
func (s *Service) SetPeerProbeInterval(d time.Duration) {
	if s == nil {
		return
	}
	if d <= 0 {
		d = 180 * time.Second
	}
	s.mu.Lock()
	s.peerProbeInterval = d
	s.mu.Unlock()
}

func (s *Service) scheduledDispatchGraceLocked() time.Duration {
	interval := s.peerProbeInterval
	if interval <= 0 {
		interval = 180 * time.Second
	}
	return interval + notification.CascadeAttemptBudget
}

func peerScheduledDispatchDown(peer *PeerRuntimeState, now time.Time, grace time.Duration) bool {
	if peer == nil || peer.unreachableSince == nil || grace <= 0 {
		return false
	}
	return !now.Before(peer.unreachableSince.Add(grace))
}

func (s *Service) PeerNodeIDs() []string {
	if s == nil {
		return nil
	}
	states := s.listPeerStates()
	out := make([]string, 0, len(states))
	for _, peer := range states {
		if peer == nil {
			continue
		}
		id := strings.TrimSpace(peer.NodeID)
		if id == "" {
			continue
		}
		out = append(out, id)
	}
	return out
}

func (s *Service) SetHeartbeatSyncMinInterval(d time.Duration) {
	if s == nil {
		return
	}
	if d <= 0 {
		d = 10 * time.Second
	}
	s.heartbeatSyncMinInterval = d
}

// SetPeerLagGrace is how long a protocol-2 peer may go without pulling
// before its ack stops pinning op-log truncation. Zero keeps the default
// used by MinPeerAck (6h).
func (s *Service) SetPeerLagGrace(d time.Duration) {
	if s == nil {
		return
	}
	s.peerLagGrace = d
}

func (s *Service) ClusterSecret() string {
	if s == nil {
		return ""
	}
	return s.clusterSecret
}

func (s *Service) SetNodeKeyMaterial(material *NodeKeyMaterial) {
	if s == nil || material == nil {
		return
	}
	s.privateKey = material.PrivateKey
	s.publicKeyPEM = strings.TrimSpace(material.PublicKeyPEM)
	if s.publicKeyPEM == "" && material.PrivateKey != nil {
		s.publicKeyPEM = encodeRSAPublicKeyPEM(&material.PrivateKey.PublicKey)
	}
}

func (s *Service) PublicKeyPEM() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.publicKeyPEM)
}

func (s *Service) SignPeerRequest(req *http.Request) error {
	if s == nil || req == nil || s.privateKey == nil {
		return nil
	}
	bodyHash, err := requestBodySHA256Hex(req)
	if err != nil {
		return err
	}
	return s.signPeerRequestWithBodyHash(req, bodyHash)
}

// SignPeerRequestWithBody signs req using the already-buffered body bytes,
// avoiding an extra io.ReadAll allocation and memcpy on multi-MB push/fetch
// payloads.
func (s *Service) SignPeerRequestWithBody(req *http.Request, body []byte) error {
	if s == nil || req == nil || s.privateKey == nil {
		return nil
	}
	return s.signPeerRequestWithBodyHash(req, sha256Hex(body))
}

func (s *Service) signPeerRequestWithBodyHash(req *http.Request, bodyHash string) error {
	timestamp := time.Now().UTC().Format(time.RFC3339)
	v2Signature, err := signHACanonicalRequest(s.privateKey, requestCanonicalPayloadV2(req, s.nodeID, timestamp, bodyHash))
	if err != nil {
		return err
	}
	req.Header.Set(haHeaderNodeID, s.nodeID)
	req.Header.Set(haHeaderTimestamp, timestamp)
	req.Header.Set(haHeaderBodyHash, bodyHash)
	req.Header.Set(haHeaderSignatureV2, v2Signature)
	return nil
}

func (s *Service) AuthenticatePeerRequest(r *http.Request) error {
	if s == nil {
		return nil
	}
	secret := strings.TrimSpace(s.clusterSecret)
	hasPeers := len(s.peerPublicKeys) > 0
	// P0 (2026-09-09 review): with neither a cluster secret nor any peer
	// public key configured, every branch below used to `return nil`, so
	// GET/POST /api/internal/ha/ops was open to anyone — unauthenticated
	// reads of the full HA operation log and unauthenticated op injection.
	// Absent trust material must deny, not allow.
	if secret == "" && !hasPeers {
		return fmt.Errorf("ha peer authentication is not configured")
	}
	if secret != "" {
		if got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")); got != secret {
			return fmt.Errorf("invalid cluster secret")
		}
		// Shared-secret mode: a cluster secret with no peer keys is a
		// complete authentication on its own.
		if !hasPeers {
			return nil
		}
	}
	nodeID := strings.TrimSpace(r.Header.Get(haHeaderNodeID))
	timestamp := strings.TrimSpace(r.Header.Get(haHeaderTimestamp))
	v2 := strings.TrimSpace(r.Header.Get(haHeaderSignatureV2))
	if nodeID == "" || timestamp == "" || v2 == "" {
		return fmt.Errorf("missing ha signature headers")
	}
	if err := timestampWithinHABounds(timestamp, time.Now().UTC(), 5*time.Minute); err != nil {
		return err
	}
	pub := s.peerPublicKeys[nodeID]
	if pub == nil {
		return fmt.Errorf("unknown peer public key for node %s", nodeID)
	}
	// The body hash is recomputed from the actual body (never trusted from
	// the header), so verification fails if the body was altered in transit.
	bodyHash, err := requestBodySHA256Hex(r)
	if err != nil {
		return err
	}
	return verifyHACanonicalRequest(pub, requestCanonicalPayloadV2(r, nodeID, timestamp, bodyHash), v2)
}

func (s *Service) listPeerStates() []*PeerRuntimeState {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*PeerRuntimeState, 0, len(s.peers))
	for _, peer := range s.peers {
		if peer == nil {
			continue
		}
		cp := *peer
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

func (s *Service) markPeerError(nodeID, msg string) {
	if s == nil {
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	peer := s.peers[nodeID]
	if peer == nil {
		return
	}
	peer.Reachable = false
	peer.LastCheckedAt = &now
	peer.LastError = msg
	if peer.unreachableSince == nil {
		since := now
		peer.unreachableSince = &since
	}
	peer.ServiceStatus = "isolated"
	peer.ClusterStatus = "isolated"
	peer.QualityScore = 0
}

func (s *Service) nowTime() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// SetPeerRecoveredHook registers a callback invoked whenever a peer
// transitions from unreachable back to reachable (e.g., to wake up Syncer
// immediately instead of waiting for idle backoff to expire).
func (s *Service) SetPeerRecoveredHook(fn func(nodeID string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onPeerRecovered = fn
	s.mu.Unlock()
}

func (s *Service) updatePeerFromQuality(nodeID string, rttMs int64, q *ClientQualityView) {
	if s == nil || q == nil {
		return
	}
	now := time.Now().UTC()
	var recovered bool
	var hook func(string)
	s.mu.Lock()
	peer := s.peers[nodeID]
	if peer == nil {
		s.mu.Unlock()
		return
	}
	recovered = !peer.Reachable && peer.unreachableSince != nil
	peer.Reachable = true
	peer.RTTMs = rttMs
	peer.QualityScore = q.QualityScore
	peer.ServiceStatus = q.ServiceStatus
	peer.ClusterStatus = q.Cluster.Status
	peer.LagSeconds = q.Sync.LagSeconds
	peer.Backlog = q.Sync.Backlog
	peer.LastCheckedAt = &now
	peer.LastSuccessAt = &now
	peer.LastError = ""
	s.endPeerUnreachableLocked(peer, now)
	hook = s.onPeerRecovered
	s.mu.Unlock()
	s.resetPeerPushBackoff(nodeID)
	if recovered && hook != nil {
		hook(nodeID)
	}
}

// endPeerUnreachableLocked clears the outage clock. The caller holds s.mu.
// An outage that already lasted through the dispatch grace may hide a send
// lease, so that peer stays out of the candidate set until the next log pull.
// A shorter blip keeps the pull that already succeeded.
func (s *Service) endPeerUnreachableLocked(peer *PeerRuntimeState, now time.Time) {
	if s == nil || peer == nil || peer.unreachableSince == nil {
		return
	}
	if !now.Before(peer.unreachableSince.Add(s.scheduledDispatchGraceLocked())) {
		peer.dispatchSynced = false
	}
	peer.unreachableSince = nil
}

// notePeerDispatchSynced marks that this process has pulled node's log
// through its current tail. Scheduled dispatch waits for that on every
// candidate peer.
func (s *Service) notePeerDispatchSynced(nodeID string) {
	if s == nil {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	peer := s.peers[nodeID]
	if peer == nil {
		return
	}
	peer.dispatchSynced = true
}

func (s *Service) AppendHubHeartbeat(ctx context.Context, hubID string) {
	if s == nil || s.hubs == nil || s.heartbeatSync == nil || strings.TrimSpace(hubID) == "" {
		return
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil || hub == nil || hub.LastSeenAt == nil {
		return
	}
	s.SyncHubHeartbeat(ctx, hub)
}
func (s *Service) updatePeerSync(nodeID string, backlog int64) {
	if s == nil {
		return
	}
	now := time.Now().UTC()
	var recovered bool
	var hook func(string)
	s.mu.Lock()
	peer := s.peers[nodeID]
	if peer == nil {
		s.mu.Unlock()
		return
	}
	recovered = !peer.Reachable && peer.unreachableSince != nil
	peer.Reachable = true
	peer.Backlog = backlog
	peer.LagSeconds = 0
	peer.LastCheckedAt = &now
	peer.LastSuccessAt = &now
	peer.LastError = ""
	s.endPeerUnreachableLocked(peer, now)
	hook = s.onPeerRecovered
	s.mu.Unlock()
	s.resetPeerPushBackoff(nodeID)
	if recovered && hook != nil {
		hook(nodeID)
	}
}

func (s *Service) GetClientQuality(ctx context.Context) (*ClientQualityView, error) {
	_ = ctx
	peers := s.listPeerStates()
	totalNodes := 1 + len(peers)
	reachablePeers := 0
	var maxLag int64
	var maxBacklog int64
	var lastSuccess *time.Time
	recentSyncError := false
	for _, peer := range peers {
		if peer.Reachable {
			reachablePeers++
		}
		lag := peer.LagSeconds
		if peer.LastSuccessAt != nil {
			elapsed := int64(time.Since(*peer.LastSuccessAt).Seconds())
			if elapsed > lag {
				lag = elapsed
			}
		}
		if lag > maxLag {
			maxLag = lag
		}
		if peer.Backlog > maxBacklog {
			maxBacklog = peer.Backlog
		}
		if peer.LastSuccessAt != nil && (lastSuccess == nil || peer.LastSuccessAt.After(*lastSuccess)) {
			t := *peer.LastSuccessAt
			lastSuccess = &t
		}
		if strings.TrimSpace(peer.LastError) != "" {
			recentSyncError = true
		}
	}
	score, status, routable := computeQuality(totalNodes, reachablePeers, maxLag, maxBacklog, recentSyncError)
	view := &ClientQualityView{OK: true, NodeID: s.nodeID, NodeName: s.nodeName, ServiceStatus: status, QualityScore: score, Routable: routable, ServerTime: time.Now().UTC(), TTLSeconds: 15}
	view.Cluster.ReachableNodes = 1 + reachablePeers
	view.Cluster.TotalNodes = totalNodes
	view.Cluster.Status = status
	view.Sync.Enabled = len(peers) > 0
	view.Sync.LagSeconds = maxLag
	view.Sync.Backlog = maxBacklog
	view.Sync.LastSuccessAt = lastSuccess
	view.Features.CanRegister = true
	view.Features.CanHeartbeat = true
	view.Features.CanResolve = true
	return view, nil
}

func (s *Service) ListClientEndpoints(ctx context.Context) (*EndpointsView, error) {
	self, err := s.GetClientQuality(ctx)
	if err != nil {
		return nil, err
	}
	nodes := []EndpointView{{NodeID: s.nodeID, NodeName: s.nodeName, BaseURL: s.clientFacingURL(), ServiceStatus: self.ServiceStatus, QualityScore: self.QualityScore, Routable: self.Routable}}
	for _, peer := range s.listPeerStates() {
		nodes = append(nodes, EndpointView{NodeID: peer.NodeID, NodeName: peer.NodeName, BaseURL: peer.BaseURL, ServiceStatus: peer.ServiceStatus, QualityScore: peer.QualityScore, Routable: peer.Reachable && peer.QualityScore >= 50})
	}
	return &EndpointsView{OK: true, Nodes: nodes, TTLSeconds: 60, ServerTime: time.Now().UTC()}, nil
}

type adminSyncCategorySpec struct {
	Key         string
	Label       string
	EntityTypes map[string]struct{}
}

type adminSyncCategoryState struct {
	Spec      adminSyncCategorySpec
	LastOpSeq int64
	LastOpAt  *time.Time
}

type latestEntityTypeOpsLister interface {
	ListLatestByEntityTypes(ctx context.Context, entityTypes []string) ([]*store.HASyncOp, error)
}

// latestEntityTypeMetaLister is the payload-free variant of
// latestEntityTypeOpsLister (DB-10). The admin status only reads Seq,
// EntityType and OccurredAt.
type latestEntityTypeMetaLister interface {
	ListLatestMetaByEntityTypes(ctx context.Context, entityTypes []string) ([]*store.HASyncOp, error)
}

type entityTypeOpsChecker interface {
	HasEntityTypeOps(ctx context.Context, entityTypes []string) (bool, error)
}

type localRecordCounter interface {
	Count(ctx context.Context) (int64, error)
}

type skillMarketRecordCounter interface {
	CountSnapshotRecords(ctx context.Context) (int64, error)
}

type skillHubRecordCounter interface {
	CountSnapshotRecords() int64
}

type gossipRecordCounter interface {
	CountSnapshotRecords(ctx context.Context) (int64, error)
}

func adminSyncCategorySpecs() []adminSyncCategorySpec {
	return []adminSyncCategorySpec{
		{Key: "routing", Label: "Hub Routing", EntityTypes: map[string]struct{}{EntityHubDomainRoute: {}, EntityHubInstance: {}, EntityHubUserLink: {}, EntityInvitationCodeRoute: {}}},
		{Key: "system", Label: "System Settings", EntityTypes: map[string]struct{}{EntitySystemSetting: {}, EntityBlockedEmail: {}, EntityBlockedIP: {}}},
		{Key: "gossip", Label: "Gossip Wall", EntityTypes: map[string]struct{}{EntityGossipSnapshot: {}}},
		{Key: "skillhub", Label: "Skill Library", EntityTypes: map[string]struct{}{EntitySkillHubSnapshot: {}}},
		{Key: "latex_templates", Label: "LaTeX Templates", EntityTypes: map[string]struct{}{EntityLatexTemplateSnapshot: {}}},
		{Key: "skillmarket", Label: "Skill Market", EntityTypes: map[string]struct{}{EntitySkillMarketSnapshot: {}, EntityPetStoreSnapshot: {}, EntityPetStoreMetrics: {}, EntityExpertMarketSnapshot: {}, EntityExpertMarketMetrics: {}, EntityExpertMarketCategories: {}}},
		{Key: "compute_market", Label: "Compute Market", EntityTypes: map[string]struct{}{EntityLLMCardType: {}, EntityLLMTenantAuth: {}, EntityLLMCardOrder: {}, EntityLLMNodeBinding: {}}},
		{Key: "token_bank", Label: "Token Bank Ledger", EntityTypes: map[string]struct{}{EntityTokenBankLedgerBatch: {}, EntityTokenBankPriceBook: {}}},
		{Key: "news", Label: "News", EntityTypes: map[string]struct{}{EntityNewsArticle: {}}},
		{Key: "notifications", Label: "Notifications", EntityTypes: map[string]struct{}{EntityNotification: {}}},
	}
}

func countSkillMarketSnapshotRecords(snap *skillmarket.Snapshot) int64 {
	if snap == nil {
		return 0
	}
	return int64(len(snap.Users) + len(snap.Transactions) + len(snap.Submissions) + len(snap.Purchases) + len(snap.Ratings) + len(snap.Configs) + len(snap.Tiers) + len(snap.AuthTokens) + len(snap.Sessions) + len(snap.SessionRevocations) + len(snap.APIKeys) + len(snap.PendingKeyOrders) + len(snap.NotificationSequences))
}

const localSyncCountsCacheTTL = 30 * time.Second

func (s *Service) localSyncRecordCounts(ctx context.Context) map[string]int64 {
	if s == nil {
		return map[string]int64{}
	}
	s.countsCacheMu.Lock()
	if s.countsCache != nil && time.Since(s.countsCacheAt) < localSyncCountsCacheTTL {
		cached := make(map[string]int64, len(s.countsCache))
		for key, value := range s.countsCache {
			cached[key] = value
		}
		s.countsCacheMu.Unlock()
		return cached
	}
	s.countsCacheMu.Unlock()
	counts := map[string]int64{}
	if s.hubs != nil {
		if counter, ok := s.hubs.(localRecordCounter); ok {
			if count, err := counter.Count(ctx); err == nil {
				counts["routing"] += count
			}
		} else if items, err := s.hubs.ListAll(ctx); err == nil {
			counts["routing"] += int64(len(items))
		}
	}
	if s.routes != nil {
		if counter, ok := s.routes.(localRecordCounter); ok {
			if count, err := counter.Count(ctx); err == nil {
				counts["routing"] += count
			}
		} else if items, err := s.routes.ListAll(ctx); err == nil {
			counts["routing"] += int64(len(items))
		}
	}
	if s.links != nil {
		if counter, ok := s.links.(localRecordCounter); ok {
			if count, err := counter.Count(ctx); err == nil {
				counts["routing"] += count
			}
		} else if items, err := s.links.ListAll(ctx); err == nil {
			counts["routing"] += int64(len(items))
		}
	}
	if s.blockedEmails != nil {
		if counter, ok := s.blockedEmails.(localRecordCounter); ok {
			if count, err := counter.Count(ctx); err == nil {
				counts["system"] += count
			}
		} else if items, err := s.blockedEmails.List(ctx); err == nil {
			counts["system"] += int64(len(items))
		}
	}
	if s.blockedIPs != nil {
		if counter, ok := s.blockedIPs.(localRecordCounter); ok {
			if count, err := counter.Count(ctx); err == nil {
				counts["system"] += count
			}
		} else if items, err := s.blockedIPs.List(ctx); err == nil {
			counts["system"] += int64(len(items))
		}
	}
	if s.settings != nil {
		if counter, ok := s.settings.(localRecordCounter); ok {
			if count, err := counter.Count(ctx); err == nil {
				counts["system"] += count
			}
		} else if items, err := s.settings.List(ctx); err == nil {
			counts["system"] += int64(len(items))
		}
	}
	if s.gossip != nil {
		if counter, ok := s.gossip.(gossipRecordCounter); ok {
			if count, err := counter.CountSnapshotRecords(ctx); err == nil {
				counts["gossip"] += count
			}
		} else if posts, total, err := s.gossip.ListAllPosts(ctx, 0, 1); err == nil {
			if total > 0 {
				counts["gossip"] += int64(total)
			} else {
				counts["gossip"] += int64(len(posts))
			}
		}
	}
	if s.skillStore != nil {
		if counter, ok := any(s.skillStore).(skillHubRecordCounter); ok {
			counts["skillhub"] += counter.CountSnapshotRecords()
		} else if snap, err := s.skillStore.DumpSnapshot(); err == nil {
			counts["skillhub"] += int64(len(snap.Skills))
		}
	}
	if s.latexTemplateRecordCounter != nil {
		if count, err := s.latexTemplateRecordCounter(ctx); err == nil {
			counts["latex_templates"] += count
		}
	}
	if s.skillMarket != nil {
		if counter, ok := any(s.skillMarket).(skillMarketRecordCounter); ok {
			if count, err := counter.CountSnapshotRecords(ctx); err == nil {
				counts["skillmarket"] += count
			}
		} else if snap, err := s.skillMarket.DumpSnapshot(ctx); err == nil {
			counts["skillmarket"] += countSkillMarketSnapshotRecords(snap)
		}
	}
	if s.cardTypes != nil {
		if items, err := s.cardTypes.ListAll(ctx); err == nil {
			counts["compute_market"] += int64(len(items))
		}
	}
	if s.cardOrders != nil {
		if _, total, err := s.cardOrders.List(ctx, cardstore.OrderFilter{IncludeArchived: true, Limit: 1}); err == nil {
			counts["compute_market"] += int64(total)
		}
	}
	if s.llmAuthorizations != nil {
		if items, err := s.llmAuthorizations.ListAll(ctx); err == nil {
			counts["compute_market"] += int64(len(items))
		}
	}
	if s.news != nil {
		if _, total, err := s.news.List(ctx, 0, 1); err == nil {
			counts["news"] += int64(total)
		}
	}
	if s.notifications != nil {
		if _, total, err := s.notifications.List(ctx, notification.ListFilter{Limit: 1}); err == nil {
			counts["notifications"] += int64(total)
		}
	}
	s.countsCacheMu.Lock()
	cached := make(map[string]int64, len(counts))
	for key, value := range counts {
		cached[key] = value
	}
	s.countsCache = cached
	s.countsCacheAt = time.Now()
	s.countsCacheMu.Unlock()
	return counts
}

func buildAdminSyncDetails(ops []*store.HASyncOp, peers []AdminPeerView, localCounts map[string]int64) []AdminSyncCategoryView {
	states := make([]adminSyncCategoryState, 0, len(adminSyncCategorySpecs()))
	for _, spec := range adminSyncCategorySpecs() {
		states = append(states, adminSyncCategoryState{Spec: spec})
	}
	for _, op := range ops {
		if op == nil {
			continue
		}
		for i := range states {
			if _, ok := states[i].Spec.EntityTypes[op.EntityType]; !ok {
				continue
			}
			if op.Seq > states[i].LastOpSeq {
				states[i].LastOpSeq = op.Seq
				t := op.OccurredAt
				states[i].LastOpAt = &t
			}
		}
	}

	views := make([]AdminSyncCategoryView, 0, len(states))
	for _, state := range states {
		item := AdminSyncCategoryView{
			Key:          state.Spec.Key,
			Label:        state.Spec.Label,
			Status:       "idle",
			LocalRecords: localCounts[state.Spec.Key],
			LastOpSeq:    state.LastOpSeq,
			LastOpAt:     state.LastOpAt,
			Peers:        make([]AdminSyncCategoryPeerView, 0, len(peers)),
		}
		for _, peer := range peers {
			status := "synced"
			if state.LastOpSeq == 0 {
				if item.LocalRecords > 0 {
					status = "needs_seed"
				} else {
					status = "idle"
				}
			} else if strings.TrimSpace(peer.LastError) != "" {
				status = "error"
				item.ErrorPeers++
			}
			item.Peers = append(item.Peers, AdminSyncCategoryPeerView{
				NodeID:              peer.NodeID,
				NodeName:            peer.NodeName,
				Status:              status,
				PendingOps:          0,
				CursorLastPulledSeq: peer.CursorLastPulledSeq,
				CursorLastSuccessAt: peer.CursorLastSuccessAt,
				LastError:           peer.LastError,
			})
		}
		switch {
		case state.LastOpSeq == 0 && item.LocalRecords > 0:
			item.Status = "needs_seed"
		case state.LastOpSeq == 0:
			item.Status = "idle"
		case item.ErrorPeers > 0:
			item.Status = "error"
		case item.PendingPeers > 0:
			item.Status = "syncing"
		default:
			item.Status = "healthy"
		}
		views = append(views, item)
	}
	return views
}

func adminSyncDetailEntityTypes() []string {
	seen := map[string]struct{}{}
	var out []string
	for _, spec := range adminSyncCategorySpecs() {
		for entityType := range spec.EntityTypes {
			if _, ok := seen[entityType]; ok {
				continue
			}
			seen[entityType] = struct{}{}
			out = append(out, entityType)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Service) listAdminSyncDetailOps(ctx context.Context) ([]*store.HASyncOp, error) {
	if s == nil || s.ops == nil {
		return nil, nil
	}
	if lister, ok := s.ops.(latestEntityTypeMetaLister); ok {
		return lister.ListLatestMetaByEntityTypes(ctx, adminSyncDetailEntityTypes())
	}
	if lister, ok := s.ops.(latestEntityTypeOpsLister); ok {
		return lister.ListLatestByEntityTypes(ctx, adminSyncDetailEntityTypes())
	}
	return s.listLatestAdminSyncDetailOpsFallback(ctx)
}

func (s *Service) listLatestAdminSyncDetailOpsFallback(ctx context.Context) ([]*store.HASyncOp, error) {
	want := map[string]struct{}{}
	for _, entityType := range adminSyncDetailEntityTypes() {
		want[entityType] = struct{}{}
	}
	latest := map[string]*store.HASyncOp{}
	afterSeq := int64(0)
	for {
		ops, err := s.ops.ListAfterSeq(ctx, afterSeq, haOpsFallbackPageSize)
		if err != nil {
			return nil, err
		}
		if len(ops) == 0 {
			break
		}
		maxSeq := afterSeq
		for _, op := range ops {
			if op == nil {
				continue
			}
			if op.Seq > maxSeq {
				maxSeq = op.Seq
			}
			if _, ok := want[op.EntityType]; !ok {
				continue
			}
			current := latest[op.EntityType]
			if current == nil || op.Seq > current.Seq || (op.Seq == current.Seq && op.OccurredAt.After(current.OccurredAt)) {
				cp := *op
				latest[op.EntityType] = &cp
			}
		}
		if len(ops) < haOpsFallbackPageSize || maxSeq <= afterSeq {
			break
		}
		afterSeq = maxSeq
	}
	out := make([]*store.HASyncOp, 0, len(latest))
	for _, op := range latest {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

func (s *Service) GetAdminStatus(ctx context.Context) (*AdminStatusView, error) {
	if s == nil {
		return &AdminStatusView{Enabled: false, GeneratedAt: time.Now().UTC()}, nil
	}

	quality, err := s.GetClientQuality(ctx)
	if err != nil {
		return nil, err
	}

	maxSeq := int64(0)
	var ops []*store.HASyncOp
	if s.ops != nil {
		maxSeq, err = s.ops.GetMaxSeq(ctx)
		if err != nil {
			return nil, err
		}
		ops, err = s.listAdminSyncDetailOps(ctx)
		if err != nil {
			return nil, err
		}
	}

	peers := s.listPeerStates()
	view := &AdminStatusView{
		Enabled:       true,
		NodeID:        s.nodeID,
		NodeName:      s.nodeName,
		AdvertiseURL:  s.advertiseURL,
		ServiceStatus: quality.ServiceStatus,
		QualityScore:  quality.QualityScore,
		Routable:      quality.Routable,
		Peers:         make([]AdminPeerView, 0, len(peers)),
		GeneratedAt:   time.Now().UTC(),
	}
	view.Cluster = AdminClusterView{
		ReachableNodes: quality.Cluster.ReachableNodes,
		TotalNodes:     quality.Cluster.TotalNodes,
		QuorumSize:     (quality.Cluster.TotalNodes / 2) + 1,
		Status:         quality.Cluster.Status,
	}
	view.Sync = AdminSyncView{
		Enabled:                         len(peers) > 0,
		MaxOpSeq:                        maxSeq,
		PushDebounceSeconds:             int64(s.currentPushDebounce().Seconds()),
		HeartbeatSyncMinIntervalSeconds: int64(s.heartbeatSyncMinInterval.Seconds()),
		LastSuccessAt:                   quality.Sync.LastSuccessAt,
	}

	for _, peer := range peers {
		item := AdminPeerView{
			NodeID:        peer.NodeID,
			NodeName:      peer.NodeName,
			BaseURL:       peer.BaseURL,
			Reachable:     peer.Reachable,
			RTTMs:         peer.RTTMs,
			QualityScore:  peer.QualityScore,
			ServiceStatus: peer.ServiceStatus,
			ClusterStatus: peer.ClusterStatus,
			LagSeconds:    peer.LagSeconds,
			Backlog:       peer.Backlog,
			LastCheckedAt: peer.LastCheckedAt,
			LastSuccessAt: peer.LastSuccessAt,
			LastError:     peer.LastError,
		}
		if s.cursors != nil {
			cursor, err := s.cursors.Get(ctx, peer.NodeID)
			if err != nil {
				return nil, err
			}
			if cursor != nil {
				item.CursorLastPulledSeq = cursor.LastPulledSeq
				item.CursorLastPulledAt = cursor.LastPulledAt
				item.CursorLastSuccessAt = cursor.LastSuccessAt
				if item.LastSuccessAt == nil {
					item.LastSuccessAt = cursor.LastSuccessAt
				}
				if strings.TrimSpace(item.LastError) == "" {
					item.LastError = cursor.LastError
				}
			}
		}
		view.Peers = append(view.Peers, item)
	}
	view.Sync.Details = buildAdminSyncDetails(ops, view.Peers, s.localSyncRecordCounts(ctx))

	return view, nil
}

func (s *Service) ListOpsAfterSeq(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	if s == nil || s.ops == nil {
		return nil, errors.New("ha sync store not configured")
	}
	return s.ops.ListAfterSeq(ctx, afterSeq, limit)
}

// ListMetaOpsAfterSeq returns op headers after afterSeq without loading
// payload_json from SQLite. Falls back to ListOpsAfterSeq if unsupported.
func (s *Service) ListMetaOpsAfterSeq(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	if s == nil || s.ops == nil {
		return nil, errors.New("ha sync store not configured")
	}
	if lister, ok := s.ops.(metaOpLister); ok {
		return lister.ListMetaAfterSeq(ctx, afterSeq, limit)
	}
	return s.ops.ListAfterSeq(ctx, afterSeq, limit)
}

// ListOpsBySeqs loads full ops (with payload_json) only for the specified seqs.
func (s *Service) ListOpsBySeqs(ctx context.Context, seqs []int64) ([]*store.HASyncOp, error) {
	if s == nil || s.ops == nil {
		return nil, errors.New("ha sync store not configured")
	}
	if lister, ok := s.ops.(seqOpLister); ok {
		return lister.ListBySeqs(ctx, seqs)
	}
	return nil, errors.New("ha sync store does not support selective seq fetch")
}

// OpSeqBounds returns (maxSeq, minSeq) in one query when supported.
func (s *Service) OpSeqBounds(ctx context.Context) (int64, int64, error) {
	if s == nil || s.ops == nil {
		return 0, 0, errors.New("ha sync store not configured")
	}
	if reader, ok := s.ops.(seqBoundsReader); ok {
		return reader.GetSeqBounds(ctx)
	}
	maxSeq, err := s.MaxOpSeq(ctx)
	if err != nil {
		return 0, 0, err
	}
	minSeq, err := s.MinOpSeq(ctx)
	if err != nil {
		return 0, 0, err
	}
	return maxSeq, minSeq, nil
}

// FilterNeededRemoteOps inspects payload-free op headers and returns only the
// seqs that are neither already applied locally nor superseded by a newer or
// equal local entity version. This eliminates payload transfer for self-echoed
// ops, cross-peer relay duplicates, and ops already delivered by push.
func (s *Service) FilterNeededRemoteOps(ctx context.Context, metaOps []*store.HASyncOp) ([]int64, error) {
	if s == nil || len(metaOps) == 0 {
		return nil, nil
	}
	if s.ops == nil || s.versions == nil {
		seqs := make([]int64, 0, len(metaOps))
		for _, op := range metaOps {
			if op != nil && op.Seq > 0 {
				seqs = append(seqs, op.Seq)
			}
		}
		return seqs, nil
	}

	// Keep the latest op per LWW entity inside metaOps first so duplicate LWW
	// ops in the same page never trigger redundant SQLite lookups or fetches.
	coalesced, _ := CoalesceOps(metaOps)
	var appliedSet map[string]bool
	var versions map[store.HAEntityKey]*store.HAEntityVersion

	if batch, ok := s.ops.(remoteOpBatchStore); ok {
		opIDs := make([]string, 0, len(coalesced))
		for _, op := range coalesced {
			if op != nil && op.Seq > 0 {
				opIDs = append(opIDs, op.OpID)
			}
		}
		if len(opIDs) == 0 {
			return nil, nil
		}
		var err error
		appliedSet, err = batch.AppliedOpIDs(ctx, opIDs)
		if err != nil {
			return nil, err
		}
		refs := make([]store.HAEntityKey, 0, len(coalesced))
		for _, op := range coalesced {
			if op == nil || op.Seq <= 0 || appliedSet[op.OpID] {
				continue
			}
			refs = append(refs, store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID})
		}
		if len(refs) == 0 {
			return nil, nil
		}
		versions, err = batch.EntityVersions(ctx, refs)
		if err != nil {
			return nil, err
		}
	} else {
		appliedSet = make(map[string]bool, len(coalesced))
		versions = make(map[store.HAEntityKey]*store.HAEntityVersion, len(coalesced))
		for _, op := range coalesced {
			if op == nil || op.Seq <= 0 {
				continue
			}
			if op.OpID != "" {
				if applied, err := s.ops.HasApplied(ctx, op.OpID); err == nil && applied {
					appliedSet[op.OpID] = true
					continue
				}
			}
			key := store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID}
			if _, seen := versions[key]; !seen {
				if ver, err := s.versions.Get(ctx, op.EntityType, op.EntityID); err == nil && ver != nil {
					versions[key] = ver
				}
			}
		}
	}

	seenOp := make(map[string]bool, len(coalesced))
	needed := make([]int64, 0, len(coalesced))
	for _, op := range coalesced {
		if op == nil || op.Seq <= 0 {
			continue
		}
		if seenOp[op.OpID] || appliedSet[op.OpID] {
			continue
		}
		key := store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID}
		if current := versions[key]; current != nil && !shouldApplyRemoteVersion(current, op) {
			continue
		}
		seenOp[op.OpID] = true
		versions[key] = &store.HAEntityVersion{
			EntityType:      op.EntityType,
			EntityID:        op.EntityID,
			Version:         op.EntityVersion,
			UpdatedAt:       op.OccurredAt,
			UpdatedByNodeID: op.SourceNodeID,
		}
		needed = append(needed, op.Seq)
	}
	return needed, nil
}

// advancePeerCursorMonotonic advances peerNodeID's persisted pull cursor to
// targetSeq without ever regressing past a higher cursor written concurrently
// (for example by a contiguous push). When the cursor is already at targetSeq
// with no error, the redundant SQLite write is skipped.
func (s *Service) advancePeerCursorMonotonic(ctx context.Context, peerNodeID string, targetSeq int64, now time.Time) (int64, error) {
	if s == nil || s.cursors == nil {
		return targetSeq, nil
	}
	peerNodeID = strings.TrimSpace(peerNodeID)
	if peerNodeID == "" {
		return targetSeq, nil
	}
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	current, err := s.cursors.Get(ctx, peerNodeID)
	if err != nil {
		return 0, err
	}
	if current != nil {
		if current.LastPulledSeq > targetSeq {
			return current.LastPulledSeq, nil
		}
		if current.LastPulledSeq == targetSeq && strings.TrimSpace(current.LastError) == "" {
			return current.LastPulledSeq, nil
		}
	}
	if err := s.cursors.Upsert(ctx, &store.HAPeerCursor{
		PeerNodeID:    peerNodeID,
		LastPulledSeq: targetSeq,
		LastPulledAt:  &now,
		LastSuccessAt: &now,
		LastError:     "",
	}); err != nil {
		return 0, err
	}
	return targetSeq, nil
}

// AdvancePeerCursorOnContiguousPush advances the local pull cursor for
// peerNodeID when a freshly applied pushed batch starts exactly at
// LastPulledSeq+1 and forms a strictly contiguous seq run originating from
// peerNodeID. This avoids a redundant pull of the exact same ops while
// preserving safety whenever an interleaved remote op or gap exists.
func (s *Service) AdvancePeerCursorOnContiguousPush(ctx context.Context, peerNodeID string, ops []*store.HASyncOp) int64 {
	if s == nil || s.cursors == nil || len(ops) == 0 {
		return 0
	}
	peerNodeID = strings.TrimSpace(peerNodeID)
	if peerNodeID == "" {
		return 0
	}
	if ops[0] == nil || ops[0].Seq <= 0 {
		return 0
	}
	firstSeq := ops[0].Seq
	for i, op := range ops {
		if op == nil || op.Seq <= 0 {
			return 0
		}
		if !strings.EqualFold(strings.TrimSpace(op.SourceNodeID), peerNodeID) {
			return 0
		}
		if i > 0 && op.Seq != ops[i-1].Seq+1 {
			return 0
		}
	}
	lastSeq := ops[len(ops)-1].Seq
	s.cursorMu.Lock()
	cursor, err := s.cursors.Get(ctx, peerNodeID)
	if err != nil {
		s.cursorMu.Unlock()
		return 0
	}
	expectedFirst := int64(1)
	if cursor != nil {
		if cursor.LastPulledSeq >= lastSeq {
			already := cursor.LastPulledSeq
			s.cursorMu.Unlock()
			return already
		}
		expectedFirst = cursor.LastPulledSeq + 1
	}
	if firstSeq != expectedFirst {
		s.cursorMu.Unlock()
		if firstSeq > expectedFirst {
			s.mu.RLock()
			hook := s.onPeerRecovered
			s.mu.RUnlock()
			if hook != nil {
				hook(peerNodeID)
			}
		}
		return 0
	}
	now := time.Now().UTC()
	err = s.cursors.Upsert(ctx, &store.HAPeerCursor{
		PeerNodeID:    peerNodeID,
		LastPulledSeq: lastSeq,
		LastPulledAt:  &now,
		LastSuccessAt: &now,
		LastError:     "",
	})
	s.cursorMu.Unlock()
	if err != nil {
		return 0
	}
	s.updatePeerPushSuccess(peerNodeID)
	return lastSeq
}

func (s *Service) MaxOpSeq(ctx context.Context) (int64, error) {
	if s == nil || s.ops == nil {
		return 0, errors.New("ha sync store not configured")
	}
	return s.ops.GetMaxSeq(ctx)
}

// MinOpSeq returns the oldest seq still present in the local op log, or 0 when
// the store cannot report it. Pull responses expose it so peers can detect
// that their cursor has fallen below the pruned window.
func (s *Service) MinOpSeq(ctx context.Context) (int64, error) {
	if s == nil || s.ops == nil {
		return 0, errors.New("ha sync store not configured")
	}
	repo, ok := s.ops.(interface {
		GetMinSeq(context.Context) (int64, error)
	})
	if !ok {
		return 0, nil
	}
	return repo.GetMinSeq(ctx)
}

func (s *Service) HasEntityVersion(ctx context.Context, entityType, entityID string) (bool, error) {
	if s == nil || s.versions == nil {
		return false, nil
	}
	item, err := s.versions.Get(ctx, entityType, entityID)
	if err != nil {
		return false, err
	}
	return item != nil, nil
}

func (s *Service) HasEntityTypeOps(ctx context.Context, entityTypes ...string) (bool, error) {
	if s == nil || s.ops == nil {
		return false, nil
	}
	if len(entityTypes) == 0 {
		return false, nil
	}
	want := make(map[string]struct{}, len(entityTypes))
	for _, entityType := range entityTypes {
		entityType = strings.TrimSpace(entityType)
		if entityType == "" {
			continue
		}
		want[entityType] = struct{}{}
	}
	if len(want) == 0 {
		return false, nil
	}
	cleaned := make([]string, 0, len(want))
	for entityType := range want {
		cleaned = append(cleaned, entityType)
	}
	sort.Strings(cleaned)
	if checker, ok := s.ops.(entityTypeOpsChecker); ok {
		return checker.HasEntityTypeOps(ctx, cleaned)
	}
	afterSeq := int64(0)
	for {
		ops, err := s.ops.ListAfterSeq(ctx, afterSeq, haOpsFallbackPageSize)
		if err != nil {
			return false, err
		}
		if len(ops) == 0 {
			return false, nil
		}
		maxSeq := afterSeq
		for _, op := range ops {
			if op == nil {
				continue
			}
			if op.Seq > maxSeq {
				maxSeq = op.Seq
			}
			if _, ok := want[op.EntityType]; ok {
				return true, nil
			}
		}
		if len(ops) < haOpsFallbackPageSize || maxSeq <= afterSeq {
			return false, nil
		}
		afterSeq = maxSeq
	}
}

func (s *Service) PruneHistory(ctx context.Context, retention time.Duration, maxRetainedOps, batchSize int64) (*store.HAPruneResult, error) {
	if s == nil || s.ops == nil {
		return &store.HAPruneResult{}, nil
	}
	var cutoff time.Time
	if retention > 0 {
		cutoff = time.Now().UTC().Add(-retention)
	}
	var floor store.HAPeerAckFloor
	if reader, ok := s.ops.(peerAckReader); ok {
		var err error
		floor, err = reader.MinPeerAck(ctx, s.PeerNodeIDs(), s.peerLagGrace)
		if err != nil {
			return nil, err
		}
	}
	if pruner, ok := s.ops.(ackHistoryPruner); ok {
		return pruner.PruneHistoryWithAck(ctx, cutoff, maxRetainedOps, batchSize, floor)
	}
	pruner, ok := s.ops.(historyPruner)
	if !ok {
		return &store.HAPruneResult{}, nil
	}
	return pruner.PruneHistory(ctx, cutoff, maxRetainedOps, batchSize)
}

// RecordPeerPullAck notes that nodeID has applied this node's log through
// ackSeq, clears push backoff, and evicts any already-acknowledged ops from
// its pending push queue.
func (s *Service) RecordPeerPullAck(ctx context.Context, nodeID string, ackSeq int64, protocol int) error {
	if s == nil {
		return nil
	}
	if protocol <= 0 {
		protocol = ProtocolVersion
	}
	if ackSeq > 0 {
		s.evictAckedPendingPushOps(nodeID, ackSeq)
	}
	s.resetPeerPushBackoff(nodeID)
	if s.ops == nil {
		return nil
	}
	rec, ok := s.ops.(peerAckRecorder)
	if !ok {
		return nil
	}
	return rec.RecordPeerAck(ctx, nodeID, ackSeq, protocol)
}

// ListSnapshotHeads returns compacted last-write-wins heads with seq > afterSeq.
func (s *Service) ListSnapshotHeads(ctx context.Context, afterSeq int64, limit int) ([]*store.HASyncOp, error) {
	if s == nil || s.ops == nil {
		return nil, nil
	}
	src, ok := s.ops.(snapshotHeadReader)
	if !ok {
		return nil, nil
	}
	return src.ListSnapshotHeads(ctx, afterSeq, limit)
}

func (s *Service) AppendUpsert(ctx context.Context, entityType, entityID string, payload any, updatedAt time.Time) error {
	return s.appendOp(ctx, entityType, entityID, OpUpsert, payload, updatedAt, false)
}

// AppendUpsertForced always creates a new HA op even if payload is unchanged.
func (s *Service) AppendUpsertForced(ctx context.Context, entityType, entityID string, payload any, updatedAt time.Time) error {
	return s.appendOp(ctx, entityType, entityID, OpUpsert, payload, updatedAt, true)
}

func (s *Service) AppendDelete(ctx context.Context, entityType, entityID string, payload any, updatedAt time.Time) error {
	return s.appendOp(ctx, entityType, entityID, OpDelete, payload, updatedAt, false)
}

func (s *Service) appendOp(ctx context.Context, entityType, entityID, opType string, payload any, updatedAt time.Time, force bool) error {
	if s == nil {
		return fmt.Errorf("ha service is nil")
	}
	if s.ops == nil || s.versions == nil {
		// Normal mutate paths may call Append* before HA repos are wired; force
		// broadcasts must fail loudly so ops do not think catch-up succeeded.
		if force {
			return fmt.Errorf("ha sync store not configured")
		}
		return nil
	}
	if strings.TrimSpace(entityType) == "" || strings.TrimSpace(entityID) == "" {
		return fmt.Errorf("entity type and entity id are required")
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	payloadJSON, payloadHash, err := marshalPayload(payload)
	if err != nil {
		return err
	}
	return s.appendOpPrepared(ctx, entityType, entityID, opType, payloadJSON, payloadHash, updatedAt, force)
}

// appendOpPrepared is appendOp for callers that already serialized and hashed
// the payload (snapshot paths), so the bytes are not marshaled a second time.
func (s *Service) appendOpPrepared(ctx context.Context, entityType, entityID, opType, payloadJSON, payloadHash string, updatedAt time.Time, force bool) error {
	if s == nil {
		return fmt.Errorf("ha service is nil")
	}
	if s.ops == nil || s.versions == nil {
		if force {
			return fmt.Errorf("ha sync store not configured")
		}
		return nil
	}
	if strings.TrimSpace(entityType) == "" || strings.TrimSpace(entityID) == "" {
		return fmt.Errorf("entity type and entity id are required")
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	op := &store.HASyncOp{OpID: newOpID(s.nodeID, entityType, entityID, updatedAt), SourceNodeID: s.nodeID, EntityType: entityType, EntityID: entityID, OpType: opType, OccurredAt: updatedAt, PayloadJSON: payloadJSON, PayloadHash: payloadHash}
	if err := validateLocalOp(op); err != nil {
		return err
	}
	if appender, ok := s.ops.(localOpAppender); ok {
		var version int64
		var appendErr error
		if force {
			if forcer, ok := s.ops.(localOpForceAppender); ok {
				version, appendErr = forcer.AppendLocalWithVersionForced(ctx, op)
			} else {
				// Backends without force support fall through to non-deduping Append path.
				return s.appendOpViaPlainAppend(ctx, op, entityType, entityID, updatedAt)
			}
		} else {
			version, appendErr = appender.AppendLocalWithVersion(ctx, op)
		}
		if appendErr == nil {
			if version > 0 {
				s.broadcastLocalOp(op)
			} else if force {
				return fmt.Errorf("forced ha append produced no op for %s/%s", entityType, entityID)
			}
		}
		return appendErr
	}

	return s.appendOpViaPlainAppend(ctx, op, entityType, entityID, updatedAt)
}

// appendOpViaPlainAppend is the non-deduping path used by tests and force
// broadcasts when AppendLocalWithVersionForced is unavailable.
func (s *Service) appendOpViaPlainAppend(ctx context.Context, op *store.HASyncOp, entityType, entityID string, updatedAt time.Time) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	version, err := s.nextEntityVersion(ctx, entityType, entityID, updatedAt)
	if err != nil {
		return err
	}
	op.EntityVersion = version
	if err := s.ops.Append(ctx, op); err != nil {
		return err
	}
	s.broadcastLocalOp(op)
	return nil
}

func (s *Service) broadcastLocalOp(op *store.HASyncOp) {
	if s == nil || op == nil {
		return
	}
	peers := s.listPeerStates()
	if len(peers) == 0 {
		return
	}
	for _, peer := range peers {
		peer := peer
		if peer == nil || strings.TrimSpace(peer.BaseURL) == "" {
			continue
		}
		opCopy := *op
		s.enqueuePushOp(peer, &opCopy)
	}
}

var haPushGzipWriterPool = sync.Pool{New: func() any {
	zw, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	if err != nil {
		return gzip.NewWriter(io.Discard)
	}
	return zw
}}

func (s *Service) enqueuePushOp(peer *PeerRuntimeState, op *store.HASyncOp) {
	if s == nil || peer == nil || op == nil {
		return
	}
	nodeID := strings.TrimSpace(peer.NodeID)
	if nodeID == "" {
		return
	}
	now := s.nowTime()
	s.pushMu.Lock()
	if s.pushPending == nil {
		s.pushPending = make(map[string][]*store.HASyncOp)
	}
	if s.pushRunning == nil {
		s.pushRunning = make(map[string]bool)
	}
	if !s.replacePendingPushOpLocked(nodeID, op) {
		s.pushPending[nodeID] = append(s.pushPending[nodeID], op)
	}
	trimmed, deferred := trimPendingPushLocked(s.pushPending[nodeID], maxPendingPushOpsPerPeer, maxPendingPushBytesPerPeer)
	if trimmed != nil {
		s.pushPending[nodeID] = trimmed
	}
	if s.pushRunning[nodeID] {
		s.pushMu.Unlock()
		if deferred {
			s.markPeerPushDeferred(nodeID, "push queue trimmed; waiting for pull sync")
		}
		return
	}
	delay := s.pushDebounce
	var wakeCh chan struct{}
	if s.pushRetryAfter != nil {
		if retryAt := s.pushRetryAfter[nodeID]; !retryAt.IsZero() && retryAt.After(now) {
			if rem := retryAt.Sub(now); rem > delay {
				delay = rem
				if s.pushWake == nil {
					s.pushWake = make(map[string]chan struct{})
				}
				wakeCh = make(chan struct{})
				s.pushWake[nodeID] = wakeCh
			}
		}
	}
	s.pushRunning[nodeID] = true
	s.pushMu.Unlock()
	if deferred {
		s.markPeerPushDeferred(nodeID, "push queue trimmed; waiting for pull sync")
	}
	go s.runPeerPushQueueWithDelay(*peer, delay, wakeCh)
}

func (s *Service) evictAckedPendingPushOps(nodeID string, ackSeq int64) {
	if s == nil || ackSeq <= 0 {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return
	}
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	pending := s.pushPending[nodeID]
	if len(pending) == 0 {
		return
	}
	kept := pending[:0]
	for _, op := range pending {
		if op == nil {
			continue
		}
		if op.Seq > 0 && op.Seq <= ackSeq {
			continue
		}
		kept = append(kept, op)
	}
	if len(kept) == 0 {
		clear(pending)
		delete(s.pushPending, nodeID)
	} else {
		clear(pending[len(kept):])
		s.pushPending[nodeID] = kept
	}
}

func (s *Service) recordPeerPushFailure(nodeID string) time.Duration {
	if s == nil {
		return 0
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return 0
	}
	now := s.nowTime()
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	if s.pushFailStreak == nil {
		s.pushFailStreak = make(map[string]int)
	}
	if s.pushRetryAfter == nil {
		s.pushRetryAfter = make(map[string]time.Time)
	}
	streak := s.pushFailStreak[nodeID] + 1
	s.pushFailStreak[nodeID] = streak
	delay := haPushBackoffBase
	for i := 1; i < streak && delay < haPushBackoffMax; i++ {
		delay *= 2
	}
	if delay > haPushBackoffMax {
		delay = haPushBackoffMax
	}
	s.pushRetryAfter[nodeID] = now.Add(delay)
	return delay
}

func (s *Service) resetPeerPushBackoff(nodeID string) {
	if s == nil {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return
	}
	s.pushMu.Lock()
	hadBackoff := false
	if s.pushFailStreak != nil {
		if _, ok := s.pushFailStreak[nodeID]; ok {
			delete(s.pushFailStreak, nodeID)
			hadBackoff = true
		}
	}
	if s.pushRetryAfter != nil {
		if _, ok := s.pushRetryAfter[nodeID]; ok {
			delete(s.pushRetryAfter, nodeID)
			hadBackoff = true
		}
	}
	var wake chan struct{}
	if hadBackoff && s.pushWake != nil {
		wake = s.pushWake[nodeID]
		delete(s.pushWake, nodeID)
	}
	s.pushMu.Unlock()
	if wake != nil {
		close(wake)
	}
}

// pendingPushOpBytes approximates how many bytes a queued op retains. Payloads
// dominate the marshalled size and a single one can reach several MB, so
// len(PayloadJSON) is a cheap and safe proxy that avoids a json.Marshal on
// every enqueue.
func pendingPushOpBytes(op *store.HASyncOp) int {
	if op == nil {
		return 0
	}
	return len(op.PayloadJSON) + pendingPushOpFramingBytes
}

func pendingPushOpsBytes(ops []*store.HASyncOp) int {
	total := 0
	for _, op := range ops {
		total += pendingPushOpBytes(op)
	}
	return total
}

// opJSONSizeUpperBound returns a guaranteed O(1) upper bound on the JSON
// encoded byte length of op. In encoding/json, every byte inside a string
// expands to at most 6 bytes (\u00xx), so multiplying string lengths by 6 plus
// fixed framing overhead never underestimates. When the sum across a batch is
// below the budget (the 99.9% case for a 64 MiB budget), callers skip a full
// redundant json.Marshal sizing pass.
func opJSONSizeUpperBound(op *store.HASyncOp) int64 {
	if op == nil {
		return 4
	}
	return int64(len(op.PayloadJSON))*6 +
		int64(len(op.OpID)+len(op.SourceNodeID)+len(op.EntityType)+len(op.EntityID)+len(op.OpType)+len(op.PayloadHash))*6 +
		512
}

// trimPendingPushLocked enforces both the op-count and the retained-bytes budget
// of a per-peer push queue. It keeps the NEWEST ops and drops the oldest
// overflow, matching the op-count behaviour this function replaced.
// Dropping from the queue never loses data: the queue is only a latency
// accelerator, and the authoritative path is the peer's cursor-based pull, which
// reads the ops straight out of ha_sync_ops.
// It always keeps at least the newest op even when that single op exceeds the
// byte budget on its own: pushOpsToPeer has an explicit signed-body guard that
// drops such an op and requeues the rest, so the queue can still make progress.
// A nil result means "nothing to change"; otherwise the returned slice is a
// fresh copy.
func trimPendingPushLocked(pending []*store.HASyncOp, maxOps, maxBytes int) ([]*store.HASyncOp, bool) {
	if len(pending) == 0 || (maxOps <= 0 && maxBytes <= 0) {
		return nil, false
	}
	start := 0
	if maxOps > 0 && len(pending) > maxOps {
		start = len(pending) - maxOps
	}
	if maxBytes > 0 {
		used := 0
		cut := start
		for i := len(pending) - 1; i >= start; i-- {
			used += pendingPushOpBytes(pending[i])
			cut = i
			if used > maxBytes && i < len(pending)-1 {
				cut = i + 1
				break
			}
		}
		if cut > start {
			start = cut
		}
	}
	if start == 0 {
		return nil, false
	}
	return append([]*store.HASyncOp(nil), pending[start:]...), true
}

func (s *Service) replacePendingPushOpLocked(nodeID string, op *store.HASyncOp) bool {
	if s == nil || op == nil || strings.TrimSpace(op.EntityType) == "" || strings.TrimSpace(op.EntityID) == "" || IsAppendOnlyEntity(op.EntityType) {
		return false
	}
	pending := s.pushPending[nodeID]
	for i, existing := range pending {
		if existing == nil || existing.EntityType != op.EntityType || existing.EntityID != op.EntityID {
			continue
		}
		if shouldReplaceQueuedPushOp(existing, op) {
			// Move the newer op to the tail so the queue stays ordered by Seq
			// for contiguous push cursor fast-forwarding.
			copy(pending[i:], pending[i+1:])
			pending[len(pending)-1] = op
			s.pushPending[nodeID] = pending
		}
		return true
	}
	return false
}

func shouldReplaceQueuedPushOp(existing, incoming *store.HASyncOp) bool {
	if existing == nil {
		return true
	}
	if incoming == nil {
		return false
	}
	if incoming.EntityVersion != existing.EntityVersion {
		return incoming.EntityVersion > existing.EntityVersion
	}
	if !incoming.OccurredAt.Equal(existing.OccurredAt) {
		return incoming.OccurredAt.After(existing.OccurredAt)
	}
	return strings.TrimSpace(incoming.OpID) > strings.TrimSpace(existing.OpID)
}

func (s *Service) runPeerPushQueue(peer PeerRuntimeState) {
	s.runPeerPushQueueWithDelay(peer, s.currentPushDebounce(), nil)
}

func (s *Service) runPeerPushQueueWithDelay(peer PeerRuntimeState, delay time.Duration, wakeCh chan struct{}) {
	if delay > 0 {
		timer := time.NewTimer(delay)
		if wakeCh != nil {
			select {
			case <-timer.C:
			case <-wakeCh:
			}
		} else {
			<-timer.C
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
	if wakeCh != nil {
		s.pushMu.Lock()
		if s.pushWake != nil && s.pushWake[peer.NodeID] == wakeCh {
			delete(s.pushWake, peer.NodeID)
		}
		s.pushMu.Unlock()
	}
	for {
		ops, ok := s.takePeerPushBatchBySize(peer.NodeID, haMaxPushBodyBudget)
		if !ok || len(ops) == 0 {
			return
		}
		if !s.pushOpsToPeer(&peer, ops) {
			s.recordPeerPushFailure(peer.NodeID)
			s.deferPeerPushBatch(peer.NodeID, ops, "push failed; waiting for pull sync")
			return
		}
	}
}

func (s *Service) currentPushDebounce() time.Duration {
	if s == nil {
		return 0
	}
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	return s.pushDebounce
}

func (s *Service) takePeerPushBatch(nodeID string, limit int) []*store.HASyncOp {
	if s == nil {
		return nil
	}
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	pending := s.pushPending[nodeID]
	if len(pending) == 0 {
		if s.pushRunning != nil {
			delete(s.pushRunning, nodeID)
		}
		return nil
	}
	if limit <= 0 || limit > len(pending) {
		limit = len(pending)
	}
	out := append([]*store.HASyncOp(nil), pending[:limit]...)
	if limit == len(pending) {
		delete(s.pushPending, nodeID)
	} else {
		remaining := append([]*store.HASyncOp(nil), pending[limit:]...)
		s.pushPending[nodeID] = remaining
	}
	return out
}

func (s *Service) takePeerPushBatchBySize(nodeID string, maxBytes int) ([]*store.HASyncOp, bool) {
	if s == nil {
		return nil, false
	}
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	pending := s.pushPending[nodeID]
	if len(pending) == 0 {
		if s.pushRunning != nil {
			delete(s.pushRunning, nodeID)
		}
		return nil, false
	}
	if maxBytes <= 0 {
		maxBytes = haMaxPushBodyBudget
	}
	// Never exceed HAOpsApplyHandler's per-request op-count ceiling (2000),
	// otherwise a burst of >2000 small ops would fail with 400 TOO_MANY_OPS.
	candidate := pending
	if len(candidate) > maxPushBatchOps {
		candidate = pending[:maxPushBatchOps]
	}
	// Fast path: if a safe O(N) upper bound for the candidate batch fits within
	// maxBytes, skip jsonEncodedSizePooled completely and take it at once
	// without encoding every op twice.
	var upper int64
	fitsFast := true
	for _, op := range candidate {
		upper += opJSONSizeUpperBound(op)
		if upper > int64(maxBytes) {
			fitsFast = false
			break
		}
	}
	if fitsFast {
		out := append([]*store.HASyncOp(nil), candidate...)
		if len(candidate) == len(pending) {
			delete(s.pushPending, nodeID)
		} else {
			s.pushPending[nodeID] = append([]*store.HASyncOp(nil), pending[len(candidate):]...)
		}
		return out, true
	}

	out := make([]*store.HASyncOp, 0, len(candidate))
	used := 0
	for i, op := range candidate {
		// Exact marshalled size, matching the original json.Marshal sizing.
		// A len(PayloadJSON) proxy underestimates because the nested JSON
		// string is escaped again, which let batches exceed the signed body
		// budget and made pushOpsToPeer drop the oldest op. The encoder and
		// buffer come from sync.Pool so sizing no longer allocates per op.
		size := jsonEncodedSizePooled(op)
		if i > 0 && used+size > maxBytes {
			break
		}
		out = append(out, op)
		used += size
	}
	taken := len(out)
	if taken == len(pending) {
		delete(s.pushPending, nodeID)
	} else {
		s.pushPending[nodeID] = append([]*store.HASyncOp(nil), pending[taken:]...)
	}
	return out, true
}

func (s *Service) pushOpsToPeer(peer *PeerRuntimeState, ops []*store.HASyncOp) bool {
	if s == nil || peer == nil || len(ops) == 0 {
		return false
	}
	if s.pushSem != nil {
		select {
		case s.pushSem <- struct{}{}:
			defer func() { <-s.pushSem }()
		default:
			return false
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if coalesced, _ := CoalesceOps(ops); len(coalesced) > 0 {
		ops = coalesced
	}
	// Serialize through the pooled buffer/encoder instead of allocating a
	// map plus a full payload copy for every push batch (P3-5). The struct
	// encoder produces the same {"ops":[...]} bytes as the old map literal.
	buf := haMarshalBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	enc := getHAPooledMarshalEncoder(buf)
	err := enc.Encode(struct {
		Ops []*store.HASyncOp `json:"ops"`
	}{Ops: ops})
	putHAPooledMarshalEncoder(enc)
	if err != nil {
		putHAMarshalBuffer(buf)
		return false
	}
	payload := buf.Bytes()
	if n := len(payload); n > 0 && payload[n-1] == '\n' {
		payload = payload[:n-1]
	}
	defer putHAMarshalBuffer(buf)
	if int64(len(payload)) > haMaxSignedBodyBytes {
		// A batch over the signed-body ceiling would be rejected on every
		// retry and loop forever; the byte-budgeted take normally prevents
		// this, so a breach means a single poison op. Drop the oldest op and
		// requeue the rest; returning true keeps the caller from requeueing
		// the poison op again.
		log.Printf("[hubcenter][ha] push batch to %s exceeds signed body limit (%d > %d bytes); dropping oldest op %q", peer.NodeID, len(payload), int64(haMaxSignedBodyBytes), strings.TrimSpace(ops[0].OpID))
		s.deferPeerPushBatch(peer.NodeID, ops[1:], "dropped oversized op from push batch")
		return true
	}

	wireBody := payload
	compressed := false
	var gzBuf *bytes.Buffer
	if len(payload) >= haPushGzipMinBytes {
		gzBuf = haMarshalBufferPool.Get().(*bytes.Buffer)
		gzBuf.Reset()
		zw := haPushGzipWriterPool.Get().(*gzip.Writer)
		zw.Reset(gzBuf)
		_, werr := zw.Write(payload)
		cerr := zw.Close()
		zw.Reset(io.Discard)
		haPushGzipWriterPool.Put(zw)
		if werr == nil && cerr == nil && gzBuf.Len() > 0 && gzBuf.Len() < len(payload) {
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

	url := strings.TrimRight(peer.BaseURL, "/") + "/api/internal/ha/ops/apply"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(wireBody))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ProtocolHeader, strconv.Itoa(ProtocolVersion))
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if secret := strings.TrimSpace(s.ClusterSecret()); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if err := s.SignPeerRequestWithBody(req, wireBody); err != nil {
		log.Printf("[hubcenter][ha] sign push ops to %s: %v", peer.NodeID, err)
		return false
	}
	client := s.client
	if client == nil {
		client = fallbackHAHTTPClient
	}
	resp, err := client.Do(req)
	if err != nil {
		s.markPeerError(peer.NodeID, err.Error())
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		s.markPeerError(peer.NodeID, fmt.Sprintf("push ops failed: %s", resp.Status))
		return false
	}
	var applyResp struct {
		CursorSeq int64 `json:"cursor_seq"`
	}
	if rawResp, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096)); readErr == nil && len(rawResp) > 0 {
		_ = json.Unmarshal(rawResp, &applyResp)
	}
	if applyResp.CursorSeq > 0 {
		_ = s.RecordPeerPullAck(ctx, peer.NodeID, applyResp.CursorSeq, ProtocolVersion)
	}
	s.updatePeerPushSuccess(peer.NodeID)
	return true
}

func (s *Service) deferPeerPushBatch(nodeID string, ops []*store.HASyncOp, msg string) {
	if s == nil || strings.TrimSpace(nodeID) == "" || len(ops) == 0 {
		return
	}
	s.pushMu.Lock()
	if s.pushPending == nil {
		s.pushPending = make(map[string][]*store.HASyncOp)
	}
	combined := append([]*store.HASyncOp(nil), ops...)
	combined = append(combined, s.pushPending[nodeID]...)
	// Same trim as the enqueue path. Dropped ops are not lost: the peer recovers
	// them through its cursor-based pull, which is why the caller also raises
	// "push failed; waiting for pull sync".
	if trimmed, _ := trimPendingPushLocked(combined, maxPendingPushOpsPerPeer, maxPendingPushBytesPerPeer); trimmed != nil {
		combined = trimmed
	}
	s.pushPending[nodeID] = combined
	if s.pushRunning != nil {
		delete(s.pushRunning, nodeID)
	}
	s.pushMu.Unlock()
	s.markPeerPushDeferred(nodeID, msg)
}

func (s *Service) markPeerPushDeferred(nodeID, msg string) {
	if s == nil {
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	peer := s.peers[nodeID]
	if peer == nil {
		return
	}
	peer.LastCheckedAt = &now
	peer.LastError = msg
	if peer.Backlog < 1 {
		peer.Backlog = 1
	}
}

func (s *Service) updatePeerPushSuccess(nodeID string) {
	if s == nil {
		return
	}
	now := time.Now().UTC()
	var recovered bool
	var hook func(string)
	s.mu.Lock()
	peer := s.peers[nodeID]
	if peer == nil {
		s.mu.Unlock()
		return
	}
	recovered = !peer.Reachable && peer.unreachableSince != nil
	peer.Reachable = true
	peer.LagSeconds = 0
	peer.LastCheckedAt = &now
	peer.LastSuccessAt = &now
	s.endPeerUnreachableLocked(peer, now)
	if peer.Backlog == 0 {
		peer.LastError = ""
	}
	hook = s.onPeerRecovered
	s.mu.Unlock()
	s.resetPeerPushBackoff(nodeID)
	if recovered && hook != nil {
		hook(nodeID)
	}
}

func (s *Service) nextEntityVersion(ctx context.Context, entityType, entityID string, updatedAt time.Time) (int64, error) {
	current, err := s.versions.Get(ctx, entityType, entityID)
	if err != nil {
		return 0, err
	}
	next := int64(1)
	if current != nil {
		next = current.Version + 1
	}
	if err := s.versions.Upsert(ctx, &store.HAEntityVersion{EntityType: entityType, EntityID: entityID, Version: next, UpdatedAt: updatedAt, UpdatedByNodeID: s.nodeID}); err != nil {
		return 0, err
	}
	return next, nil
}

func (s *Service) ApplyRemoteOps(ctx context.Context, ops []*store.HASyncOp) error {
	for _, op := range ops {
		if err := validateRemoteOp(op); err != nil {
			return err
		}
	}
	if len(ops) == 0 {
		return nil
	}
	if s != nil && s.ops != nil && s.versions != nil {
		if batch, ok := s.ops.(remoteOpBatchStore); ok {
			needsRouteRebuild, handled, err := s.applyRemoteOpsBatch(ctx, batch, ops)
			if handled {
				if err != nil {
					return err
				}
				if needsRouteRebuild && s.refresher != nil {
					_ = s.refresher.Rebuild(ctx)
				}
				return nil
			}
		}
	}
	needsRouteRebuild := false
	for _, op := range ops {
		applied, err := s.applyRemoteOp(ctx, op, false)
		if err != nil {
			return err
		}
		needsRouteRebuild = needsRouteRebuild || (applied && entityAffectsRouteSnapshot(op.EntityType))
	}
	if needsRouteRebuild && s.refresher != nil {
		_ = s.refresher.Rebuild(ctx)
	}
	return nil
}

// applyRemoteOpsBatch applies one pulled batch with bulk applied/version
// lookups and one metadata write transaction (DB-9). It returns handled=false
// when the bulk lookups fail, so the caller can fall back to the original
// per-op path. Entity writes still go through applyEntityOp so each entity
// type keeps its existing mutation semantics.
func (s *Service) applyRemoteOpsBatch(ctx context.Context, batch remoteOpBatchStore, ops []*store.HASyncOp) (needsRouteRebuild bool, handled bool, err error) {
	opIDs := make([]string, 0, len(ops))
	for _, op := range ops {
		opIDs = append(opIDs, op.OpID)
	}
	appliedSet, lookupErr := batch.AppliedOpIDs(ctx, opIDs)
	if lookupErr != nil {
		return false, false, nil
	}
	refs := make([]store.HAEntityKey, 0, len(ops))
	for _, op := range ops {
		if appliedSet[op.OpID] {
			continue
		}
		refs = append(refs, store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID})
	}
	if len(refs) == 0 {
		return false, true, nil
	}
	versions, lookupErr := batch.EntityVersions(ctx, refs)
	if lookupErr != nil {
		return false, false, nil
	}
	appliedLocal := make(map[string]bool, len(ops))
	var (
		opRows      []*store.HASyncOp
		verRows     []*store.HAEntityVersion
		appliedRows []*store.HAAppliedOp
	)
	flush := func() error {
		if len(opRows) == 0 && len(verRows) == 0 && len(appliedRows) == 0 {
			return nil
		}
		if batchErr := batch.RecordRemoteBookkeeping(ctx, opRows, verRows, appliedRows); batchErr == nil {
			opRows, verRows, appliedRows = nil, nil, nil
			return nil
		}
		// The batch transaction failed: persist the same bookkeeping with the
		// per-op write methods so entity mutations that already landed are not
		// reported as unapplied (doc risk mitigation for DB-9).
		if recorder, ok := s.ops.(remoteOpRecorder); ok {
			for _, op := range opRows {
				if err := recorder.AppendRemoteIfMissing(ctx, op); err != nil {
					return err
				}
			}
		}
		for _, item := range verRows {
			if err := s.versions.Upsert(ctx, item); err != nil {
				return err
			}
		}
		for _, item := range appliedRows {
			if err := s.ops.MarkApplied(ctx, item); err != nil {
				return err
			}
		}
		opRows, verRows, appliedRows = nil, nil, nil
		return nil
	}
	for _, op := range ops {
		if appliedLocal[op.OpID] || appliedSet[op.OpID] {
			continue
		}
		key := store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID}
		if current := versions[key]; current != nil && !shouldApplyRemoteVersion(current, op) {
			// Obsolete or duplicate: record the applied marker only, never the
			// op log row (same contract as applyRemoteOp).
			appliedLocal[op.OpID] = true
			appliedRows = append(appliedRows, &store.HAAppliedOp{OpID: op.OpID, SourceNodeID: op.SourceNodeID, EntityType: op.EntityType, EntityID: op.EntityID, AppliedAt: time.Now().UTC()})
			continue
		}
		if err := s.applyEntityOp(ctx, op); err != nil {
			if flushErr := flush(); flushErr != nil {
				return false, true, flushErr
			}
			return false, true, err
		}
		appliedLocal[op.OpID] = true
		version := &store.HAEntityVersion{EntityType: op.EntityType, EntityID: op.EntityID, Version: op.EntityVersion, UpdatedAt: op.OccurredAt, UpdatedByNodeID: op.SourceNodeID}
		versions[key] = version
		opRows = append(opRows, op)
		verRows = append(verRows, version)
		appliedRows = append(appliedRows, &store.HAAppliedOp{OpID: op.OpID, SourceNodeID: op.SourceNodeID, EntityType: op.EntityType, EntityID: op.EntityID, AppliedAt: time.Now().UTC()})
		needsRouteRebuild = needsRouteRebuild || entityAffectsRouteSnapshot(op.EntityType)
	}
	if err := flush(); err != nil {
		return false, true, err
	}
	return needsRouteRebuild, true, nil
}

func (s *Service) ApplyRemoteOp(ctx context.Context, op *store.HASyncOp) error {
	_, err := s.applyRemoteOp(ctx, op, true)
	return err
}

func (s *Service) applyRemoteOp(ctx context.Context, op *store.HASyncOp, rebuildRouteSnapshot bool) (bool, error) {
	if s == nil || op == nil || s.ops == nil || s.versions == nil {
		return false, nil
	}
	if err := validateRemoteOp(op); err != nil {
		return false, err
	}
	applied, err := s.ops.HasApplied(ctx, op.OpID)
	if err != nil {
		return false, err
	}
	if applied {
		return false, nil
	}
	current, err := s.versions.Get(ctx, op.EntityType, op.EntityID)
	if err != nil {
		return false, err
	}
	if current != nil && !shouldApplyRemoteVersion(current, op) {
		// Obsolete or duplicate: a newer (or deterministically winning) state
		// for this entity is already local. Do NOT record the op in the local
		// op log. Older code inserted it here, which let pruned history
		// re-enter the log forever: after the log and applied-marker prunes
		// dropped the op, peers holding old history re-sent it, it was
		// re-inserted at the current tail seq, and the time prune could never
		// catch up (multi-GB ha_sync_ops). Pruning always retains the newest
		// op per entity, so the local log still serves the latest state of
		// every entity to pullers; skipping the insert only stops the obsolete
		// copy from bloating the tail of the log.
		return false, s.markApplied(ctx, op)
	}
	if recorder, ok := s.ops.(remoteOpRecorder); ok {
		if err := recorder.AppendRemoteIfMissing(ctx, op); err != nil {
			return false, err
		}
	}
	if err := s.applyEntityOp(ctx, op); err != nil {
		return false, err
	}
	if rebuildRouteSnapshot && entityAffectsRouteSnapshot(op.EntityType) && s.refresher != nil {
		_ = s.refresher.Rebuild(ctx)
	}
	if err := s.versions.Upsert(ctx, &store.HAEntityVersion{EntityType: op.EntityType, EntityID: op.EntityID, Version: op.EntityVersion, UpdatedAt: op.OccurredAt, UpdatedByNodeID: op.SourceNodeID}); err != nil {
		return false, err
	}
	return true, s.markApplied(ctx, op)
}

func entityAffectsRouteSnapshot(entityType string) bool {
	switch entityType {
	case EntityBlockedEmail, EntityBlockedIP, EntityHubInstance, EntityHubDomainRoute, EntityHubUserLink, EntityInvitationCodeRoute:
		return true
	default:
		return false
	}
}

func validateRemoteOp(op *store.HASyncOp) error {
	if op == nil {
		return InvalidRemoteOpError{Reason: "missing op"}
	}
	if strings.TrimSpace(op.OpID) == "" {
		return InvalidRemoteOpError{Reason: "missing op id"}
	}
	if strings.TrimSpace(op.SourceNodeID) == "" {
		return InvalidRemoteOpError{Reason: "missing source node id"}
	}
	if strings.TrimSpace(op.EntityType) == "" || strings.TrimSpace(op.EntityID) == "" {
		return InvalidRemoteOpError{Reason: "missing entity identity"}
	}
	if !isSupportedEntityType(op.EntityType) {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("unsupported entity type: %s", op.EntityType)}
	}
	if op.OpType != OpUpsert && op.OpType != OpDelete {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("unsupported op type: %s", op.OpType)}
	}
	if !isSupportedEntityOpType(op.EntityType, op.OpType) {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("unsupported %s op for entity type: %s", op.OpType, op.EntityType)}
	}
	if op.EntityVersion <= 0 {
		return InvalidRemoteOpError{Reason: "invalid entity version"}
	}
	if op.OccurredAt.IsZero() {
		return InvalidRemoteOpError{Reason: "missing occurred_at"}
	}
	sum := sha256.Sum256([]byte(op.PayloadJSON))
	if !strings.EqualFold(strings.TrimSpace(op.PayloadHash), hex.EncodeToString(sum[:])) {
		return InvalidRemoteOpError{Reason: "payload hash mismatch"}
	}
	if err := validateRemoteOpPayloadIdentity(op); err != nil {
		return err
	}
	return nil
}

func isSupportedEntityType(entityType string) bool {
	switch entityType {
	case EntityBlockedEmail, EntityBlockedIP, EntityNewsArticle, EntityHubInstance, EntityHubDomainRoute, EntityHubUserLink, EntityInvitationCodeRoute, EntitySystemSetting, EntityGossipSnapshot, EntitySkillHubSnapshot, EntityLatexTemplateSnapshot, EntitySkillMarketSnapshot, EntityPetStoreSnapshot, EntityPetStoreMetrics, EntityExpertMarketSnapshot, EntityExpertMarketMetrics, EntityExpertMarketCategories, EntityLLMCardType, EntityLLMTenantAuth, EntityLLMCardOrder, EntityLLMNodeBinding, EntityLLMUsageBatch, EntityTokenBankLedgerBatch, EntityTokenBankPriceBook, EntityNotification:
		return true
	default:
		return false
	}
}

func isSupportedEntityOpType(entityType, opType string) bool {
	if opType == OpUpsert {
		return true
	}
	switch entityType {
	case EntityBlockedEmail, EntityBlockedIP, EntityNewsArticle, EntityHubInstance, EntityHubDomainRoute, EntityHubUserLink, EntityInvitationCodeRoute, EntityLLMCardType, EntityLLMCardOrder, EntityNotification, EntityExpertMarketSnapshot:
		return opType == OpDelete
	default:
		return false
	}
}

func validateLocalOp(op *store.HASyncOp) error {
	if op == nil {
		return InvalidRemoteOpError{Reason: "missing op"}
	}
	if !isSupportedEntityType(op.EntityType) {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("unsupported entity type: %s", op.EntityType)}
	}
	if op.OpType != OpUpsert && op.OpType != OpDelete {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("unsupported op type: %s", op.OpType)}
	}
	if !isSupportedEntityOpType(op.EntityType, op.OpType) {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("unsupported %s op for entity type: %s", op.OpType, op.EntityType)}
	}
	return validateRemoteOpPayloadIdentity(op)
}

func validateRemoteOpPayloadIdentity(op *store.HASyncOp) error {
	if op == nil {
		return nil
	}
	entityID := strings.TrimSpace(op.EntityID)
	switch op.OpType {
	case OpUpsert:
		return validateUpsertPayloadIdentity(op, entityID)
	case OpDelete:
		return validateDeletePayloadIdentity(op, entityID)
	}
	return nil
}

func validateUpsertPayloadIdentity(op *store.HASyncOp, entityID string) error {
	field, value, err := remoteOpPayloadIdentity(op)
	if err != nil || field == "" {
		return err
	}
	if strings.TrimSpace(value) == "" {
		if op.EntityType == EntityHubInstance {
			return nil
		}
		return InvalidRemoteOpError{Reason: fmt.Sprintf("%s payload %s is missing", op.EntityType, field)}
	}
	if !remotePayloadIdentityEqual(op.EntityType, value, entityID) {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("%s payload %s does not match op entity id", op.EntityType, field)}
	}
	return nil
}

func validateDeletePayloadIdentity(op *store.HASyncOp, entityID string) error {
	field, value, err := remoteOpDeletePayloadIdentity(op)
	if err != nil || field == "" {
		return err
	}
	if strings.TrimSpace(value) == "" {
		if op.EntityType == EntityHubInstance {
			return nil
		}
		return InvalidRemoteOpError{Reason: fmt.Sprintf("%s delete payload %s is missing", op.EntityType, field)}
	}
	if !remotePayloadIdentityEqual(op.EntityType, value, entityID) {
		return InvalidRemoteOpError{Reason: fmt.Sprintf("%s delete payload %s does not match op entity id", op.EntityType, field)}
	}
	return nil
}

func remoteOpPayloadIdentity(op *store.HASyncOp) (string, string, error) {
	switch op.EntityType {
	case EntityBlockedEmail:
		var payload struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "email", payload.Email, nil
	case EntityBlockedIP:
		var payload struct {
			IP string `json:"ip"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "ip", payload.IP, nil
	case EntityNewsArticle, EntityHubInstance, EntityHubDomainRoute, EntityHubUserLink, EntityLLMCardType, EntityLLMTenantAuth, EntityNotification:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "id", payload.ID, nil
	case EntityInvitationCodeRoute:
		var payload struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "code", strings.ToUpper(strings.TrimSpace(payload.Code)), nil
	case EntityLLMNodeBinding:
		var payload store.LLMNodeBinding
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "binding", llmBindingEntityID(&payload), nil
	case EntityLLMCardOrder:
		var payload struct {
			OrderNo string `json:"order_no"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "order_no", payload.OrderNo, nil
	case EntitySystemSetting:
		var payload struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "key", payload.Key, nil
	case EntityPetStoreSnapshot:
		var payload struct {
			Packs []struct {
				ID string `json:"id"`
			} `json:"packs"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		if len(payload.Packs) != 1 {
			return "packs[0].id", "", nil
		}
		return "packs[0].id", payload.Packs[0].ID, nil
	case EntityPetStoreMetrics, EntityExpertMarketMetrics, EntityExpertMarketCategories:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "id", payload.ID, nil
	case EntityExpertMarketSnapshot:
		var payload struct {
			Listings []struct {
				ID string `json:"id"`
			} `json:"listings"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		if len(payload.Listings) != 1 {
			return "listings[0].id", "", nil
		}
		return "listings[0].id", payload.Listings[0].ID, nil
	default:
		return "", "", nil
	}
}

func remoteOpDeletePayloadIdentity(op *store.HASyncOp) (string, string, error) {
	switch op.EntityType {
	case EntityBlockedEmail:
		var payload struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "email", payload.Email, nil
	case EntityBlockedIP:
		var payload struct {
			IP string `json:"ip"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "ip", payload.IP, nil
	case EntityNewsArticle, EntityHubInstance, EntityHubDomainRoute, EntityHubUserLink, EntityLLMCardType, EntityNotification, EntityTokenBankPriceBook, EntityExpertMarketSnapshot:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "id", payload.ID, nil
	case EntityInvitationCodeRoute:
		var payload struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "code", strings.ToUpper(strings.TrimSpace(payload.Code)), nil
	case EntityLLMCardOrder:
		var payload struct {
			OrderNo string `json:"order_no"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return "", "", err
		}
		return "order_no", payload.OrderNo, nil
	default:
		return "", "", nil
	}
}

func remotePayloadIdentityEqual(entityType, payloadID, entityID string) bool {
	payloadID = strings.TrimSpace(payloadID)
	entityID = strings.TrimSpace(entityID)
	switch entityType {
	case EntityBlockedEmail:
		return strings.EqualFold(payloadID, entityID)
	default:
		return payloadID == entityID
	}
}

func shouldApplyRemoteVersion(current *store.HAEntityVersion, op *store.HASyncOp) bool {
	if op == nil {
		return false
	}
	if current == nil {
		return true
	}
	if op.EntityVersion != current.Version {
		return op.EntityVersion > current.Version
	}
	if !op.OccurredAt.Equal(current.UpdatedAt) {
		return op.OccurredAt.After(current.UpdatedAt)
	}
	return strings.TrimSpace(op.SourceNodeID) > strings.TrimSpace(current.UpdatedByNodeID)
}

func (s *Service) applyEntityOp(ctx context.Context, op *store.HASyncOp) error {
	switch op.EntityType {
	case EntityBlockedEmail:
		return s.applyBlockedEmailOp(ctx, op)
	case EntityBlockedIP:
		return s.applyBlockedIPOp(ctx, op)
	case EntityNewsArticle:
		return s.applyNewsArticleOp(ctx, op)
	case EntityHubInstance:
		return s.applyHubInstanceOp(ctx, op)
	case EntityHubDomainRoute:
		return s.applyHubDomainRouteOp(ctx, op)
	case EntityHubUserLink:
		return s.applyHubUserLinkOp(ctx, op)
	case EntityInvitationCodeRoute:
		return s.applyInvitationCodeRouteOp(ctx, op)
	case EntitySystemSetting:
		return s.applySystemSettingOp(ctx, op)
	case EntityGossipSnapshot:
		return s.applyGossipSnapshotOp(ctx, op)
	case EntitySkillHubSnapshot:
		return s.applySkillHubSnapshotOp(ctx, op)
	case EntityLatexTemplateSnapshot:
		return s.applyLatexTemplateSnapshotOp(ctx, op)
	case EntitySkillMarketSnapshot:
		return s.applySkillMarketSnapshotOp(ctx, op)
	case EntityPetStoreSnapshot:
		return s.applyPetStoreSnapshotOp(ctx, op)
	case EntityPetStoreMetrics:
		return s.applyPetStoreMetricsOp(ctx, op)
	case EntityExpertMarketSnapshot:
		return s.applyExpertMarketSnapshotOp(ctx, op)
	case EntityExpertMarketMetrics:
		return s.applyExpertMarketMetricsOp(ctx, op)
	case EntityExpertMarketCategories:
		return s.applyExpertMarketCategoriesOp(ctx, op)
	case EntityLLMCardType:
		return s.applyLLMCardTypeOp(ctx, op)
	case EntityLLMTenantAuth:
		return s.applyLLMTenantAuthOp(ctx, op)
	case EntityLLMCardOrder:
		return s.applyLLMCardOrderOp(ctx, op)
	case EntityLLMNodeBinding:
		return s.applyLLMNodeBindingOp(ctx, op)
	case EntityLLMUsageBatch:
		return s.applyLLMUsageBatchOp(ctx, op)
	case EntityTokenBankLedgerBatch:
		return s.applyTokenBankLedgerBatchOp(ctx, op)
	case EntityTokenBankPriceBook:
		return s.applyTokenBankPriceBookOp(ctx, op)
	case EntityNotification:
		return s.applyNotificationOp(ctx, op)
	default:
		return fmt.Errorf("unsupported entity type: %s", op.EntityType)
	}
}

func (s *Service) applyBlockedEmailOp(ctx context.Context, op *store.HASyncOp) error {
	if s.blockedEmails == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.BlockedEmail
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.blockedEmails.GetByEmail(ctx, item.Email)
		if err != nil {
			return err
		}
		if existing != nil {
			if err := s.blockedEmails.DeleteByEmail(ctx, item.Email); err != nil {
				return err
			}
		}
		return s.blockedEmails.Create(ctx, &item)
	case OpDelete:
		var payload struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.blockedEmails.DeleteByEmail(ctx, payload.Email)
	default:
		return fmt.Errorf("unsupported blocked email op: %s", op.OpType)
	}
}

func (s *Service) applyBlockedIPOp(ctx context.Context, op *store.HASyncOp) error {
	if s.blockedIPs == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.BlockedIP
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.blockedIPs.GetByIP(ctx, item.IP)
		if err != nil {
			return err
		}
		if existing != nil {
			if err := s.blockedIPs.DeleteByIP(ctx, item.IP); err != nil {
				return err
			}
		}
		return s.blockedIPs.Create(ctx, &item)
	case OpDelete:
		var payload struct {
			IP string `json:"ip"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.blockedIPs.DeleteByIP(ctx, payload.IP)
	default:
		return fmt.Errorf("unsupported blocked ip op: %s", op.OpType)
	}
}

func (s *Service) applyNewsArticleOp(ctx context.Context, op *store.HASyncOp) error {
	if s.news == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.NewsArticle
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.news.GetByID(ctx, item.ID)
		if err != nil {
			return err
		}
		if existing == nil {
			return s.news.Create(ctx, &item)
		}
		return s.news.Update(ctx, &item)
	case OpDelete:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.news.Delete(ctx, payload.ID)
	default:
		return fmt.Errorf("unsupported news op: %s", op.OpType)
	}
}

func (s *Service) applyHubInstanceOp(ctx context.Context, op *store.HASyncOp) error {
	if s.hubs == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.HubInstance
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		if err := normalizeHubPayloadID(&item, op.EntityID); err != nil {
			return err
		}
		if replacer, ok := s.hubs.(hubInstanceConflictReplacer); ok {
			if err := replacer.ReplaceConflictingHubInstance(ctx, &item); err != nil {
				return err
			}
			s.invalidateHubAuth(item.ID)
			return nil
		}
		var existing *store.HubInstance
		var err error
		if strings.TrimSpace(item.InstallationID) != "" {
			existing, err = s.hubs.GetByInstallationID(ctx, item.InstallationID)
			if err != nil {
				return err
			}
		}
		if existing == nil {
			existing, err = s.hubs.GetByID(ctx, item.ID)
			if err != nil {
				return err
			}
		}
		if existing == nil {
			existing, err = s.hubs.GetByEndpoint(ctx, item.Host, item.Port, item.BaseURL)
			if err != nil {
				return err
			}
		}
		if existing == nil {
			if err := s.hubs.Create(ctx, &item); err != nil {
				return err
			}
			s.invalidateHubAuth(item.ID)
			return nil
		}
		item.ID = existing.ID
		if err := s.hubs.UpdateRegistration(ctx, &item); err != nil {
			return err
		}
		s.invalidateHubAuth(item.ID)
		return nil
	case OpDelete:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		if strings.TrimSpace(payload.ID) == "" {
			payload.ID = op.EntityID
		} else if strings.TrimSpace(payload.ID) != strings.TrimSpace(op.EntityID) {
			return InvalidRemoteOpError{Reason: "hub payload id does not match op entity id"}
		}
		if err := s.hubs.DeleteByID(ctx, payload.ID); err != nil {
			return err
		}
		s.invalidateHubAuth(payload.ID)
		return nil
	default:
		return fmt.Errorf("unsupported hub instance op: %s", op.OpType)
	}
}

func normalizeHubPayloadID(item *store.HubInstance, entityID string) error {
	if item == nil {
		return InvalidRemoteOpError{Reason: "missing hub payload"}
	}
	item.ID = strings.TrimSpace(item.ID)
	entityID = strings.TrimSpace(entityID)
	if item.ID == "" {
		item.ID = entityID
		return nil
	}
	if item.ID != entityID {
		return InvalidRemoteOpError{Reason: "hub payload id does not match op entity id"}
	}
	return nil
}

func (s *Service) applyHubUserLinkOp(ctx context.Context, op *store.HASyncOp) error {
	if s.links == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.HubUserLink
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		normalizeRoutingTenantIDs(&item)
		return s.links.Upsert(ctx, &item)
	case OpDelete:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.links.DeleteByID(ctx, payload.ID)
	default:
		return fmt.Errorf("unsupported hub user link op: %s", op.OpType)
	}
}

func (s *Service) applyHubDomainRouteOp(ctx context.Context, op *store.HASyncOp) error {
	if s.routes == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.HubDomainRoute
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		normalizeRoutingTenantIDs(&item)
		return s.routes.Upsert(ctx, &item)
	case OpDelete:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.routes.DeleteByID(ctx, payload.ID)
	default:
		return fmt.Errorf("unsupported hub domain route op: %s", op.OpType)
	}
}

type systemSettingPayload struct {
	Key       string `json:"key"`
	ValueJSON string `json:"value_json"`
}

type GossipSnapshot struct {
	Posts    []*store.GossipPost    `json:"posts"`
	Comments []*store.GossipComment `json:"comments"`
}

func (s *Service) applySystemSettingOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || op == nil || s.settings == nil || op.OpType != OpUpsert {
		return nil
	}
	var payload systemSettingPayload
	if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
		return err
	}
	if strings.TrimSpace(payload.Key) == LLMProviderMonitorLeaseKey {
		if localRaw, err := s.settings.Get(ctx, LLMProviderMonitorLeaseKey); err == nil && llmProviderMonitorLeaseFence(localRaw, payload.ValueJSON) {
			// A lagging replicated lease write must not demote a fresher
			// local lease (split-brain fencing for the monitor election).
			return nil
		}
	}
	if officialClassHeadSettingKey(payload.Key) {
		if localRaw, err := s.settings.Get(ctx, payload.Key); err == nil && officialClassHeadFence(localRaw, payload.ValueJSON) {
			// The classifier training store is rewritten on every training
			// sample, so a burst of replicas can arrive out of order and
			// overwrite a peer's fresher store with an older one. Keep the
			// local copy when the incoming store is not newer.
			return nil
		}
	}
	if strings.HasPrefix(strings.TrimSpace(payload.Key), llmservice.MemberHealthSettingPrefix) {
		if localRaw, err := s.settings.Get(ctx, payload.Key); err == nil && !llmservice.MemberHealthIncomingNewer(localRaw, payload.ValueJSON) {
			// Each node appends its own health snapshot. A delayed replica of
			// an older revision must not wipe a newer day of counts.
			return nil
		}
	}
	if strings.TrimSpace(payload.Key) == llmservice.RegistrySettingKey {
		if localRaw, err := s.settings.Get(ctx, payload.Key); err == nil && llmRegistryFence(localRaw, payload.ValueJSON) {
			// The registry is one blob rewritten whole by every mutation
			// (admin CRUD, token-bank publish, autopause). A lagging replica
			// of an older snapshot must not roll a fresher local registry
			// backwards and silently drop its changes (R2-d). Skipping keeps
			// the pull cursor moving; no cache invalidation is needed since
			// nothing changed locally.
			return nil
		}
	}
	if err := s.settings.Set(ctx, payload.Key, payload.ValueJSON); err != nil {
		return err
	}
	if strings.TrimSpace(payload.Key) == llmservice.RegistrySettingKey && s.llmRegistryCacheInvalidator != nil {
		s.llmRegistryCacheInvalidator()
	}
	if strings.TrimSpace(payload.Key) == llmservice.OfficialClassHeadKey && s.officialClassHeadAck != nil {
		s.officialClassHeadAck(payload.Key)
	}
	return nil
}

func (s *Service) applyGossipSnapshotOp(ctx context.Context, op *store.HASyncOp) error {
	if s.gossip == nil || op.OpType != OpUpsert {
		return nil
	}
	var snap GossipSnapshot
	if err := json.Unmarshal([]byte(op.PayloadJSON), &snap); err != nil {
		return err
	}
	return s.gossip.ReplaceAll(ctx, snap.Posts, snap.Comments)
}

func (s *Service) applySkillHubSnapshotOp(ctx context.Context, op *store.HASyncOp) error {
	if s.skillStore == nil || op.OpType != OpUpsert {
		return nil
	}
	var snap skill.Snapshot
	if err := json.Unmarshal([]byte(op.PayloadJSON), &snap); err != nil {
		return err
	}
	return s.skillStore.LoadSnapshot(&snap)
}

func (s *Service) applyLatexTemplateSnapshotOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.latexTemplateSnapshotApplier == nil || op.OpType != OpUpsert {
		return nil
	}
	return s.latexTemplateSnapshotApplier(ctx, json.RawMessage(op.PayloadJSON))
}

func (s *Service) applySkillMarketSnapshotOp(ctx context.Context, op *store.HASyncOp) error {
	if s.skillMarket == nil || op.OpType != OpUpsert {
		return nil
	}
	var snap skillmarket.Snapshot
	if err := json.Unmarshal([]byte(op.PayloadJSON), &snap); err != nil {
		return err
	}
	return s.skillMarket.LoadSnapshot(ctx, &snap)
}

func (s *Service) applyPetStoreSnapshotOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.petStoreSnapshotApplier == nil || op.OpType != OpUpsert {
		return nil
	}
	return s.petStoreSnapshotApplier(ctx, json.RawMessage(op.PayloadJSON))
}

func (s *Service) applyPetStoreMetricsOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.petStoreMetricsApplier == nil || op.OpType != OpUpsert {
		return nil
	}
	return s.petStoreMetricsApplier(ctx, json.RawMessage(op.PayloadJSON))
}

func (s *Service) applyExpertMarketSnapshotOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.expertMarketSnapshotApplier == nil || op == nil {
		return nil
	}
	if op.OpType != OpUpsert && op.OpType != OpDelete {
		return nil
	}
	return s.expertMarketSnapshotApplier(ctx, op.OpType, json.RawMessage(op.PayloadJSON))
}

func (s *Service) applyExpertMarketMetricsOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.expertMarketMetricsApplier == nil || op.OpType != OpUpsert {
		return nil
	}
	return s.expertMarketMetricsApplier(ctx, json.RawMessage(op.PayloadJSON))
}

func (s *Service) applyExpertMarketCategoriesOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.expertMarketCategoriesApplier == nil {
		return nil
	}
	return s.expertMarketCategoriesApplier(ctx, op.OpType, json.RawMessage(op.PayloadJSON))
}

func (s *Service) applyLLMCardTypeOp(ctx context.Context, op *store.HASyncOp) error {
	if s.cardTypes == nil {
		return fmt.Errorf("%w: llm card types", ErrReplicaNotReady)
	}
	switch op.OpType {
	case OpUpsert:
		var item cardstore.CardType
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.cardTypes.GetByID(ctx, item.ID)
		if err != nil {
			return err
		}
		if existing == nil {
			return s.cardTypes.Create(ctx, &item)
		}
		return s.cardTypes.Update(ctx, &item)
	case OpDelete:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.cardTypes.Delete(ctx, payload.ID)
	default:
		return fmt.Errorf("unsupported llm card type op: %s", op.OpType)
	}
}

func (s *Service) applyLLMTenantAuthOp(ctx context.Context, op *store.HASyncOp) error {
	if s.llmAuthorizations == nil {
		return fmt.Errorf("%w: llm tenant authorizations", ErrReplicaNotReady)
	}
	switch op.OpType {
	case OpUpsert:
		var item llmservice.TenantAuthorization
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.llmAuthorizations.GetByID(ctx, item.ID)
		if err != nil {
			return err
		}
		if existing == nil {
			return s.llmAuthorizations.Create(ctx, &item)
		}
		return s.llmAuthorizations.Update(ctx, &item)
	default:
		return fmt.Errorf("unsupported llm tenant authorization op: %s", op.OpType)
	}
}

func (s *Service) applyLLMCardOrderOp(ctx context.Context, op *store.HASyncOp) error {
	if s.cardOrders == nil {
		return fmt.Errorf("%w: llm card orders", ErrReplicaNotReady)
	}
	switch op.OpType {
	case OpUpsert:
		var item cardstore.PurchaseOrder
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.cardOrders.GetByOrderNo(ctx, item.OrderNo)
		if err != nil {
			return err
		}
		if existing == nil {
			return s.cardOrders.Create(ctx, &item)
		}
		return s.cardOrders.Update(ctx, &item)
	case OpDelete:
		var payload struct {
			OrderNo string `json:"order_no"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.cardOrders.Delete(ctx, payload.OrderNo)
	default:
		return fmt.Errorf("unsupported llm card order op: %s", op.OpType)
	}
}

func llmBindingEntityID(item *store.LLMNodeBinding) string {
	if item == nil {
		return ""
	}
	return item.HubID + "\x00" + item.TenantID
}

func (s *Service) applyLLMNodeBindingOp(ctx context.Context, op *store.HASyncOp) error {
	if s.llmBindings == nil {
		return fmt.Errorf("%w: llm node bindings", ErrReplicaNotReady)
	}
	if op.OpType != OpUpsert {
		return fmt.Errorf("unsupported llm node binding op: %s", op.OpType)
	}
	var item store.LLMNodeBinding
	if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
		return err
	}
	if llmBindingEntityID(&item) != op.EntityID {
		return fmt.Errorf("llm node binding identity mismatch")
	}
	if err := s.llmBindings.Upsert(ctx, &item); err != nil {
		return err
	}
	if s.bindingInvalidate != nil {
		s.bindingInvalidate(item.HubID, item.TenantID)
	}
	return nil
}

func (s *Service) applyNotificationOp(ctx context.Context, op *store.HASyncOp) error {
	if s.notifications == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item notification.Notification
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		existing, err := s.notifications.GetByID(ctx, item.ID)
		if err != nil {
			return err
		}
		// A delayed lease is a draft upsert. Version order can still deliver
		// it after this node has published or revoked the notice.
		if existing != nil && !notification.StatusMayApply(existing.Status, item.Status) {
			return nil
		}
		// A replica that predates the schedule fields omits them. Applying
		// that JSON must not wipe a once/day already stored on this node.
		// An explicit once or many still replaces both fields.
		if notification.KeepStoredPinnedSchedule(item.DisplayRepeat, item.Pinned || item.PinnedForever, existing != nil) {
			item.DisplayRepeat = existing.DisplayRepeat
			item.DisplayCycle = existing.DisplayCycle
			item.DisplayLimit = existing.DisplayLimit
		}
		return s.notifications.Upsert(ctx, &item)
	case OpDelete:
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		if err := s.notifications.Delete(ctx, payload.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unsupported notification op: %s", op.OpType)
	}
}

func (s *Service) markApplied(ctx context.Context, op *store.HASyncOp) error {
	return s.ops.MarkApplied(ctx, &store.HAAppliedOp{OpID: op.OpID, SourceNodeID: op.SourceNodeID, EntityType: op.EntityType, EntityID: op.EntityID, AppliedAt: time.Now().UTC()})
}

func (s *Service) AppendBlockedEmail(ctx context.Context, item *store.BlockedEmail) {
	if item == nil {
		return
	}
	if err := s.AppendUpsert(ctx, EntityBlockedEmail, item.Email, item, item.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append blocked email: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_blocked_email_failed", err.Error(), item.Email, nil)
	}
}

func (s *Service) DeleteBlockedEmail(ctx context.Context, email string) {
	if err := s.AppendDelete(ctx, EntityBlockedEmail, email, map[string]string{"email": email}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete blocked email: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_blocked_email_failed", err.Error(), email, nil)
	}
}

func (s *Service) AppendBlockedIP(ctx context.Context, item *store.BlockedIP) {
	if item == nil {
		return
	}
	if err := s.AppendUpsert(ctx, EntityBlockedIP, item.IP, item, item.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append blocked ip: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_blocked_ip_failed", err.Error(), item.IP, nil)
	}
}

func (s *Service) DeleteBlockedIP(ctx context.Context, ip string) {
	if err := s.AppendDelete(ctx, EntityBlockedIP, ip, map[string]string{"ip": ip}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete blocked ip: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_blocked_ip_failed", err.Error(), ip, nil)
	}
}

func (s *Service) AppendNewsArticle(ctx context.Context, item *store.NewsArticle) {
	if item == nil {
		return
	}
	if err := s.AppendUpsert(ctx, EntityNewsArticle, item.ID, item, item.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append news: %v", err)
	}
}

func (s *Service) DeleteNewsArticle(ctx context.Context, id string) {
	if err := s.AppendDelete(ctx, EntityNewsArticle, id, map[string]string{"id": id}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete news: %v", err)
	}
}

func (s *Service) AppendLLMCardType(ctx context.Context, item *cardstore.CardType) {
	if item == nil {
		return
	}
	if err := s.AppendUpsert(ctx, EntityLLMCardType, item.ID, item, item.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append llm card type: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_llm_card_type_failed", err.Error(), item.ID, nil)
	}
}

func (s *Service) AppendLLMAuthorization(ctx context.Context, item *llmservice.TenantAuthorization) {
	if item == nil {
		return
	}
	updatedAt := item.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	if err := s.AppendUpsert(ctx, EntityLLMTenantAuth, item.ID, item, updatedAt); err != nil {
		log.Printf("[hubcenter][ha] append llm tenant authorization: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_llm_tenant_authorization_failed", err.Error(), item.ID, map[string]any{"tenant_id": item.TenantID, "hub_id": item.HubID})
	}
}

func (s *Service) AppendLLMCardOrder(ctx context.Context, item *cardstore.PurchaseOrder) {
	if item == nil {
		return
	}
	updatedAt := item.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	payload := llmCardOrderSyncPayload(item)
	if err := s.AppendUpsert(ctx, EntityLLMCardOrder, item.OrderNo, payload, updatedAt); err != nil {
		log.Printf("[hubcenter][ha] append llm card order: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_llm_card_order_failed", err.Error(), item.OrderNo, map[string]any{"tenant_id": item.TenantID, "hub_id": item.HubID})
	}
}

// AppendLLMNodeBinding replicates the short-lived owner lease so every HA node
// makes the same routing decision after a restart or failover.
func (s *Service) AppendLLMNodeBinding(ctx context.Context, item *store.LLMNodeBinding) {
	if item == nil || item.HubID == "" || item.TenantID == "" || item.NodeID == "" {
		return
	}
	if err := s.AppendUpsertForced(ctx, EntityLLMNodeBinding, llmBindingEntityID(item), item, item.LastActive); err != nil {
		log.Printf("[hubcenter][ha] append llm node binding: %v", err)
	}
}

func llmCardOrderSyncPayload(item *cardstore.PurchaseOrder) *cardstore.PurchaseOrder {
	if item == nil {
		return nil
	}
	payload := *item
	payload.AuthorizationID = ""
	payload.AuthorizationStatus = ""
	payload.AuthorizationStartsAt = nil
	payload.AuthorizationExpiresAt = nil
	payload.CreditsUsed = nil
	payload.CreditsRemaining = nil
	return &payload
}

func (s *Service) DeleteLLMCardOrder(ctx context.Context, orderNo string) {
	if err := s.AppendDelete(ctx, EntityLLMCardOrder, orderNo, map[string]string{"order_no": orderNo}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete llm card order: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_llm_card_order_failed", err.Error(), orderNo, nil)
	}
}

func (s *Service) DeleteLLMCardType(ctx context.Context, id string) {
	if err := s.AppendDelete(ctx, EntityLLMCardType, id, map[string]string{"id": id}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete llm card type: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_llm_card_type_failed", err.Error(), id, nil)
	}
}

func (s *Service) AppendNotification(ctx context.Context, item *notification.Notification) {
	if item == nil {
		return
	}
	if err := s.AppendUpsert(ctx, EntityNotification, item.ID, item, item.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append notification: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_notification_failed", err.Error(), item.ID, nil)
	}
}

func (s *Service) DeleteNotification(ctx context.Context, id string) {
	if err := s.AppendDelete(ctx, EntityNotification, id, map[string]string{"id": id}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete notification: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_notification_failed", err.Error(), id, nil)
	}
}

func (s *Service) AppendHubInstance(ctx context.Context, item *store.HubInstance) {
	_ = s.AppendHubInstanceError(ctx, item)
}

// AppendHubInstanceError is AppendHubInstance for callers that only suppress
// a repeated op after a successful append, so a failed append must be visible
// to them.
func (s *Service) AppendHubInstanceError(ctx context.Context, item *store.HubInstance) error {
	if item == nil {
		return nil
	}
	if err := s.AppendUpsert(ctx, EntityHubInstance, item.ID, item, item.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append hub instance: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_hub_instance_failed", err.Error(), item.ID, nil)
		return err
	}
	return nil
}

func (s *Service) DeleteHubInstance(ctx context.Context, hubID string) {
	if err := s.AppendDelete(ctx, EntityHubInstance, hubID, map[string]string{"id": hubID}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete hub instance: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_hub_instance_failed", err.Error(), hubID, nil)
	}
}

func (s *Service) AppendHubUserLink(ctx context.Context, item *store.HubUserLink) {
	if item == nil {
		return
	}
	link := *item
	normalizeRoutingTenantIDs(&link)
	if err := s.AppendUpsert(ctx, EntityHubUserLink, link.ID, &link, link.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append hub user link: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_hub_user_link_failed", err.Error(), link.ID, nil)
	}
}

func (s *Service) DeleteHubUserLink(ctx context.Context, linkID string) {
	if err := s.AppendDelete(ctx, EntityHubUserLink, linkID, map[string]string{"id": linkID}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete hub user link: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_hub_user_link_failed", err.Error(), linkID, nil)
	}
}

func (s *Service) AppendHubDomainRoute(ctx context.Context, item *store.HubDomainRoute) {
	if item == nil {
		return
	}
	route := *item
	normalizeRoutingTenantIDs(&route)
	if err := s.AppendUpsert(ctx, EntityHubDomainRoute, route.ID, &route, route.UpdatedAt); err != nil {
		log.Printf("[hubcenter][ha] append hub domain route: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_hub_domain_route_failed", err.Error(), route.ID, nil)
	}
}

func normalizeRoutingTenantIDs(item any) {
	switch v := item.(type) {
	case *store.HubUserLink:
		if v != nil {
			v.TenantID = normalizeRoutingTenantID(v.TenantID)
		}
	case *store.HubDomainRoute:
		if v != nil {
			v.TenantID = normalizeRoutingTenantID(v.TenantID)
		}
	case *store.InvitationCodeRoute:
		if v != nil {
			v.Code = strings.ToUpper(strings.TrimSpace(v.Code))
			v.TenantID = normalizeRoutingTenantID(v.TenantID)
			v.UsedByEmail = strings.TrimSpace(strings.ToLower(v.UsedByEmail))
		}
	}
}

func normalizeRoutingTenantID(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "tenant_default" {
		return ""
	}
	return tenantID
}

func (s *Service) AppendInvitationCodeRoute(ctx context.Context, item *store.InvitationCodeRoute) {
	if s == nil || item == nil {
		return
	}
	route := *item
	normalizeRoutingTenantIDs(&route)
	if route.Code == "" {
		return
	}
	// Version the op at append time. Reusing the route's created_at would make
	// a later "mark used" update look older than the original insert.
	if err := s.AppendUpsert(ctx, EntityInvitationCodeRoute, route.Code, &route, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] append invitation code route: %v", err)
		s.recordFailure(ctx, "ha_sync", "append_invitation_code_route_failed", err.Error(), route.Code, map[string]any{"tenant_id": route.TenantID})
	}
}

func (s *Service) DeleteInvitationCodeRoute(ctx context.Context, code string) {
	if s == nil {
		return
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return
	}
	if err := s.AppendDelete(ctx, EntityInvitationCodeRoute, code, map[string]string{"code": code}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete invitation code route: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_invitation_code_route_failed", err.Error(), code, nil)
	}
}

func (s *Service) applyInvitationCodeRouteOp(ctx context.Context, op *store.HASyncOp) error {
	if s == nil || s.invitationRoutes == nil || op == nil {
		return nil
	}
	switch op.OpType {
	case OpUpsert:
		var item store.InvitationCodeRoute
		if err := json.Unmarshal([]byte(op.PayloadJSON), &item); err != nil {
			return err
		}
		normalizeRoutingTenantIDs(&item)
		if item.UsedByEmail == "" {
			existing, err := s.invitationRoutes.GetByCode(ctx, item.Code)
			if err != nil {
				return err
			}
			// A stale unused upsert must not reopen a consumed route or move it
			// to another hub/tenant. The local sync path drops these entirely.
			if existing != nil && strings.TrimSpace(existing.UsedByEmail) != "" {
				return nil
			}
		}
		return s.invitationRoutes.Save(ctx, &item)
	case OpDelete:
		var payload struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(op.PayloadJSON), &payload); err != nil {
			return err
		}
		return s.invitationRoutes.DeleteByCode(ctx, payload.Code)
	default:
		return fmt.Errorf("unsupported invitation code route op: %s", op.OpType)
	}
}

func (s *Service) DeleteHubDomainRoute(ctx context.Context, routeID string) {
	if err := s.AppendDelete(ctx, EntityHubDomainRoute, routeID, map[string]string{"id": routeID}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete hub domain route: %v", err)
		s.recordFailure(ctx, "ha_sync", "delete_hub_domain_route_failed", err.Error(), routeID, nil)
	}
}

func (s *Service) AppendSystemSetting(ctx context.Context, key, valueJSON string) {
	if strings.TrimSpace(key) == "" {
		return
	}
	if err := s.AppendUpsert(ctx, EntitySystemSetting, key, systemSettingPayload{Key: key, ValueJSON: valueJSON}, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] append system setting: %v", err)
	}
}

func (s *Service) appendSnapshotUpsertIfChanged(ctx context.Context, entityType, entityID string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	key := entityType + ":" + entityID
	s.snapshotMu.Lock()
	if s.snapshotHashes == nil {
		s.snapshotHashes = make(map[string]string)
	}
	if s.snapshotHashes[key] == hash {
		s.snapshotMu.Unlock()
		return nil
	}
	s.snapshotHashes[key] = hash
	s.snapshotMu.Unlock()
	if err := s.appendOpPrepared(ctx, entityType, entityID, OpUpsert, string(data), hash, time.Now().UTC(), false); err != nil {
		s.snapshotMu.Lock()
		if s.snapshotHashes[key] == hash {
			delete(s.snapshotHashes, key)
		}
		s.snapshotMu.Unlock()
		return err
	}
	return nil
}

func (s *Service) AppendGossipSnapshot(ctx context.Context, snap *GossipSnapshot) {
	if snap == nil {
		return
	}
	if err := s.appendSnapshotUpsertIfChanged(ctx, EntityGossipSnapshot, "gossip", snap); err != nil {
		log.Printf("[hubcenter][ha] append gossip snapshot: %v", err)
	}
}

func (s *Service) AppendSkillHubSnapshot(ctx context.Context, snap *skill.Snapshot) {
	if snap == nil {
		return
	}
	if err := s.appendSnapshotUpsertIfChanged(ctx, EntitySkillHubSnapshot, "skillhub", snap); err != nil {
		log.Printf("[hubcenter][ha] append skillhub snapshot: %v", err)
	}
}

// ForceBroadcastSkillHubSnapshot re-appends the current SkillHub snapshot even when
// the payload hash is unchanged. This creates a new HA op so lagging peers (cursor
// past pruned history, or offline longer than history_retention) can pull skills
// again without requiring a full cluster reseed.
func (s *Service) ForceBroadcastSkillHubSnapshot(ctx context.Context) (skillCount int, err error) {
	if s == nil || s.skillStore == nil {
		return 0, fmt.Errorf("skill store not attached")
	}
	if s.ops == nil || s.versions == nil {
		return 0, fmt.Errorf("ha sync store not configured")
	}
	snap, err := s.skillStore.DumpSnapshot()
	if err != nil {
		return 0, err
	}
	if snap == nil {
		snap = &skill.Snapshot{}
	}
	// LoadSnapshot on peers replaces the entire skill directory. Never push an empty
	// catch-up snapshot from a cold/broken node or the cluster catalog is wiped.
	if len(snap.Skills) == 0 {
		return 0, fmt.Errorf("refusing empty skillhub force broadcast (would wipe peer skill catalogs)")
	}
	// Bypass both in-process snapshot hash dedup and SQLite payload-equivalent skip.
	s.clearSnapshotHash(EntitySkillHubSnapshot, "skillhub")
	if err := s.AppendUpsertForced(ctx, EntitySkillHubSnapshot, "skillhub", snap, time.Now().UTC()); err != nil {
		return 0, err
	}
	// Re-arm normal-path hash so subsequent unchanged emitSync stays quiet.
	s.rememberSnapshotHash(EntitySkillHubSnapshot, "skillhub", snap)
	return len(snap.Skills), nil
}

func (s *Service) AppendLatexTemplateSnapshot(ctx context.Context, snap any) {
	if s == nil || snap == nil {
		return
	}
	if err := s.appendSnapshotUpsertIfChanged(ctx, EntityLatexTemplateSnapshot, "latex_templates", snap); err != nil {
		log.Printf("[hubcenter][ha] append latex template snapshot: %v", err)
	}
}

// ForceBroadcastLatexTemplateSnapshot re-appends the current catalogue even when
// the payload hash is unchanged, so a peer that pruned history can catch up.
// A catalogue with no packages, deletes, or customised categories is refused.
func (s *Service) ForceBroadcastLatexTemplateSnapshot(ctx context.Context) (int, error) {
	if s == nil || s.latexTemplateSnapshotDumper == nil {
		return 0, fmt.Errorf("latex template catalog not attached")
	}
	if s.ops == nil || s.versions == nil {
		return 0, fmt.Errorf("ha sync store not configured")
	}
	snap, count, err := s.latexTemplateSnapshotDumper(ctx)
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, fmt.Errorf("refusing empty latex template force broadcast")
	}
	s.clearSnapshotHash(EntityLatexTemplateSnapshot, "latex_templates")
	if err := s.AppendUpsertForced(ctx, EntityLatexTemplateSnapshot, "latex_templates", snap, time.Now().UTC()); err != nil {
		return 0, err
	}
	s.rememberSnapshotHash(EntityLatexTemplateSnapshot, "latex_templates", snap)
	return count, nil
}

func (s *Service) AppendSkillMarketSnapshot(ctx context.Context, snap *skillmarket.Snapshot) {
	if err := s.AppendSkillMarketSnapshotError(ctx, snap); err != nil {
		log.Printf("[hubcenter][ha] append skillmarket snapshot: %v", err)
	}
}

// AppendSkillMarketSnapshotError is AppendSkillMarketSnapshot with an error
// result, used by the SkillMarket delta emitter so journal rows are only
// discarded after the op was persisted (HA-1).
func (s *Service) AppendSkillMarketSnapshotError(ctx context.Context, snap *skillmarket.Snapshot) error {
	if snap == nil {
		return nil
	}
	return s.appendSnapshotUpsertIfChanged(ctx, EntitySkillMarketSnapshot, "skillmarket", snap)
}

// AppendPetStoreSnapshot sends listing metadata, lifetime entitlements, and
// archive bytes together. Peers therefore never advertise a purchase whose
// package cannot be downloaded after failover.
func (s *Service) AppendPetStorePackSnapshot(ctx context.Context, packID string, snap any) {
	if s == nil || snap == nil {
		return
	}
	packID = strings.TrimSpace(packID)
	if packID == "" {
		return
	}
	if err := s.appendSnapshotUpsertIfChanged(ctx, EntityPetStoreSnapshot, packID, snap); err != nil {
		log.Printf("[hubcenter][ha] append pet store pack snapshot: %v", err)
	}
}

func (s *Service) AppendExpertMarketListingSnapshot(ctx context.Context, listingID string, snap any) {
	if s == nil || snap == nil {
		return
	}
	listingID = strings.TrimSpace(listingID)
	if listingID == "" {
		return
	}
	if err := s.appendSnapshotUpsertIfChanged(ctx, EntityExpertMarketSnapshot, listingID, snap); err != nil {
		log.Printf("[hubcenter][ha] append expert market listing snapshot: %v", err)
	}
}

func (s *Service) DeleteExpertMarketListingSnapshot(ctx context.Context, listingID string) {
	listingID = strings.TrimSpace(listingID)
	if s == nil || listingID == "" {
		return
	}
	payload := struct {
		ID string `json:"id"`
	}{ID: listingID}
	if err := s.AppendDelete(ctx, EntityExpertMarketSnapshot, listingID, payload, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] delete expert market listing snapshot: %v", err)
	}
}

func (s *Service) AppendExpertMarketMetrics(ctx context.Context, listingID string, downloads int64) {
	listingID = strings.TrimSpace(listingID)
	if listingID == "" || downloads < 0 {
		return
	}
	payload := struct {
		ID        string `json:"id"`
		Downloads int64  `json:"downloads"`
	}{ID: listingID, Downloads: downloads}
	if err := s.AppendUpsert(ctx, EntityExpertMarketMetrics, listingID, payload, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] append expert market metrics: %v", err)
	}
}

// AppendExpertMarketCategoriesSnapshot replicates the whole AI Expert Market
// category taxonomy under the fixed key "categories". Unchanged payloads are
// deduplicated by the op log, so repeated emits after unrelated mutations stay
// quiet.
func (s *Service) AppendExpertMarketCategoriesSnapshot(ctx context.Context, snap any) {
	if s == nil || snap == nil {
		return
	}
	if err := s.appendSnapshotUpsertIfChanged(ctx, EntityExpertMarketCategories, "categories", snap); err != nil {
		log.Printf("[hubcenter][ha] append expert market categories snapshot: %v", err)
	}
}

// AppendPetStoreMetrics replicates a download counter and, when present, the
// single delivery event that produced it. The archive stays in the pack
// snapshot. MAX-based counts and insert-ignore events make delayed or
// repeated operations safe.
func (s *Service) AppendPetStoreMetrics(ctx context.Context, packID string, downloads int64, eventID, downloaderID, createdAt string) {
	packID = strings.TrimSpace(packID)
	if packID == "" || downloads < 0 {
		return
	}
	payload := struct {
		ID        string `json:"id"`
		Downloads int64  `json:"downloads"`
		Event     any    `json:"event,omitempty"`
	}{ID: packID, Downloads: downloads}
	if strings.TrimSpace(eventID) != "" {
		payload.Event = struct {
			ID               string `json:"id"`
			PackID           string `json:"pack_id"`
			DownloaderUserID string `json:"downloader_user_id"`
			CreatedAt        string `json:"created_at"`
		}{ID: eventID, PackID: packID, DownloaderUserID: downloaderID, CreatedAt: createdAt}
	}
	if err := s.AppendUpsert(ctx, EntityPetStoreMetrics, packID, payload, time.Now().UTC()); err != nil {
		log.Printf("[hubcenter][ha] append pet store metrics: %v", err)
	}
}

// ForceBroadcastSkillMarketSnapshot is the Skill Market counterpart of
// ForceBroadcastSkillHubSnapshot for HA catch-up after history prune/offline gaps.
func (s *Service) ForceBroadcastSkillMarketSnapshot(ctx context.Context) error {
	if s == nil || s.skillMarket == nil {
		return fmt.Errorf("skill market store not attached")
	}
	if s.ops == nil || s.versions == nil {
		return fmt.Errorf("ha sync store not configured")
	}
	snap, err := s.skillMarket.DumpSnapshot(ctx)
	if err != nil {
		return err
	}
	if snap == nil {
		snap = &skillmarket.Snapshot{}
	}
	// Skill market LoadSnapshot also replaces local market state; refuse empty push.
	if countSkillMarketSnapshotRecords(snap) == 0 {
		return fmt.Errorf("refusing empty skillmarket force broadcast (would wipe peer market state)")
	}
	s.clearSnapshotHash(EntitySkillMarketSnapshot, "skillmarket")
	if err := s.AppendUpsertForced(ctx, EntitySkillMarketSnapshot, "skillmarket", snap, time.Now().UTC()); err != nil {
		return err
	}
	s.rememberSnapshotHash(EntitySkillMarketSnapshot, "skillmarket", snap)
	return nil
}

func (s *Service) clearSnapshotHash(entityType, entityID string) {
	if s == nil {
		return
	}
	key := entityType + ":" + entityID
	s.snapshotMu.Lock()
	if s.snapshotHashes != nil {
		delete(s.snapshotHashes, key)
	}
	s.snapshotMu.Unlock()
}

func (s *Service) rememberSnapshotHash(entityType, entityID string, payload any) {
	if s == nil || payload == nil {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	key := entityType + ":" + entityID
	s.snapshotMu.Lock()
	if s.snapshotHashes == nil {
		s.snapshotHashes = make(map[string]string)
	}
	s.snapshotHashes[key] = hash
	s.snapshotMu.Unlock()
}

// SyncHubHeartbeat replicates a hub heartbeat to peers when the hub's
// last_seen_at advanced past the sync interval since the last synced value.
// The last-synced watermark is cached in memory; the durable store is read
// only on cache miss (process start) and written on every actual sync.
func (s *Service) SyncHubHeartbeat(ctx context.Context, hub *store.HubInstance) {
	if s == nil || s.hubs == nil || s.heartbeatSync == nil || hub == nil || strings.TrimSpace(hub.ID) == "" {
		return
	}
	hubID := strings.TrimSpace(hub.ID)
	if hub.LastSeenAt == nil {
		return
	}
	if last, ok := s.heartbeatLastSynced.Load(hubID); ok {
		if !hub.LastSeenAt.After(last.(time.Time).Add(s.heartbeatSyncMinInterval)) {
			return
		}
	} else {
		state, err := s.heartbeatSync.Get(ctx, hubID)
		if err != nil {
			return
		}
		if state != nil && state.LastSyncedSeenAt != nil {
			s.heartbeatLastSynced.Store(hubID, *state.LastSyncedSeenAt)
			if !hub.LastSeenAt.After(state.LastSyncedSeenAt.Add(s.heartbeatSyncMinInterval)) {
				return
			}
		}
	}
	s.AppendHubInstance(ctx, hub)
	if err := s.heartbeatSync.Upsert(ctx, &store.HAHeartbeatSyncState{HubID: hubID, LastSyncedSeenAt: hub.LastSeenAt}); err == nil {
		s.heartbeatLastSynced.Store(hubID, *hub.LastSeenAt)
	}
}
func computeQuality(totalNodes int, reachablePeers int, maxLagSeconds int64, maxBacklog int64, recentSyncError bool) (int, string, bool) {
	score := 100
	expectedPeers := totalNodes - 1
	missingPeers := expectedPeers - reachablePeers
	if missingPeers == 1 {
		score -= 15
	}
	if missingPeers >= 2 {
		score -= 50
	}

	// In hot-standby mode, short-lived sync lag without backlog is common and should
	// not immediately downgrade a fully reachable cluster. Keep lag penalties light
	// until the delay is sustained for several minutes.
	if maxLagSeconds > 60 {
		score -= 5
	}
	if maxLagSeconds > 180 {
		score -= 10
	}
	if maxLagSeconds > 600 {
		score -= 15
	}
	if maxBacklog > 100 {
		score -= 10
	}
	if maxBacklog > 1000 {
		score -= 10
	}
	if recentSyncError {
		score -= 10
	}
	if score < 0 {
		score = 0
	}
	switch {
	case score >= 80:
		return score, "healthy", true
	case score >= 50:
		return score, "degraded", true
	default:
		return score, "isolated", false
	}
}

const haMarshalBufferMaxPoolCap = 1 << 20

var (
	haMarshalBufferPool = sync.Pool{New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 4096))
	}}
	haMarshalEncoderPool = sync.Pool{New: func() any {
		sink := &haMarshalEncoderSink{}
		return &haPooledMarshalEncoder{enc: json.NewEncoder(sink), sink: sink}
	}}
)

// haMarshalEncoderSink retargets a pooled encoding/json Encoder (which has no
// Reset method) at whatever buffer the caller is currently using.
type haMarshalEncoderSink struct {
	buf *bytes.Buffer
}

func (s *haMarshalEncoderSink) Write(p []byte) (int, error) {
	if s.buf == nil {
		return len(p), nil
	}
	return s.buf.Write(p)
}

type haPooledMarshalEncoder struct {
	enc  *json.Encoder
	sink *haMarshalEncoderSink
}

func (e *haPooledMarshalEncoder) Encode(v any) error {
	if e == nil || e.enc == nil {
		return fmt.Errorf("ha marshal encoder is nil")
	}
	return e.enc.Encode(v)
}

func getHAPooledMarshalEncoder(buf *bytes.Buffer) *haPooledMarshalEncoder {
	pe := haMarshalEncoderPool.Get().(*haPooledMarshalEncoder)
	pe.sink.buf = buf
	return pe
}

func putHAPooledMarshalEncoder(pe *haPooledMarshalEncoder) {
	if pe == nil {
		return
	}
	pe.sink.buf = nil
	haMarshalEncoderPool.Put(pe)
}

func putHAMarshalBuffer(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > haMarshalBufferMaxPoolCap {
		return
	}
	buf.Reset()
	haMarshalBufferPool.Put(buf)
}

// jsonEncodedSizePooled returns the exact length json.Marshal would produce
// for v without the per-call allocation. json.Encoder appends a trailing
// newline, which is removed to match json.Marshal's byte count.
func jsonEncodedSizePooled(v any) int {
	buf := haMarshalBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	enc := getHAPooledMarshalEncoder(buf)
	err := enc.Encode(v)
	putHAPooledMarshalEncoder(enc)
	size := buf.Len()
	if err == nil && size > 0 {
		size--
	}
	putHAMarshalBuffer(buf)
	if err != nil {
		return 0
	}
	return size
}

func marshalPayload(payload any) (string, string, error) {
	buf := haMarshalBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	enc := getHAPooledMarshalEncoder(buf)
	err := enc.Encode(payload)
	putHAPooledMarshalEncoder(enc)
	if err != nil {
		putHAMarshalBuffer(buf)
		return "", "", err
	}
	data := buf.Bytes()
	if n := len(data); n > 0 && data[n-1] == '\n' {
		data = data[:n-1]
	}
	sum := sha256.Sum256(data)
	payloadJSON := string(data)
	putHAMarshalBuffer(buf)
	return payloadJSON, hex.EncodeToString(sum[:]), nil
}

func newOpID(nodeID, entityType, entityID string, occurredAt time.Time) string {
	seq := atomic.AddUint64(&opIDCounter, 1)
	now := time.Now().UTC().UnixNano()
	entitySum := sha256.Sum256([]byte(entityType + "\x00" + entityID))
	return fmt.Sprintf("op_%s_%d_%d_%d_%x", nodeID, occurredAt.UTC().UnixNano(), now, seq, entitySum[:4])
}
