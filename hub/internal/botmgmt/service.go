package botmgmt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/providerauth"
	"github.com/RapidAI/CodeClaw/hub/internal/botfiles"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

const SettingsKey = "bot_management"

var (
	ErrInvalidInput        = errors.New("invalid MBot settings")
	ErrSettingsUnavailable = errors.New("MBot settings store is unavailable")
	ErrSettingsCorrupt     = errors.New("MBot settings record is corrupt")
	// ErrMaterialTooLarge is a material file beyond the team limit without the
	// person's confirmation, or beyond the transport ceiling even with it.
	// It is separate from ErrInvalidInput so clients can show the real reason
	// (the GUI asks before sending; a phone gets this message).
	ErrMaterialTooLarge = errors.New("material file is too large")
	ErrNotConfigured    = errors.New("maclawsrv connection is not configured")
	ErrNotFound         = errors.New("MBot not found")
	ErrSrv              = errors.New("maclawsrv request failed")
	// ErrSrvNotFound is a 404 from MaClawSrv: the instance, or the endpoint
	// itself, is not there. It is not wrapped in ErrSrv, because callers such
	// as bot deletion treat a missing instance as success.
	ErrSrvNotFound = errors.New("maclawsrv instance not found")
	// ErrBotBusy is a bot that still has a running task after Hub asked
	// MaClawSrv to stop it. The GUI must show this reason; a generic 502
	// looks like the delete never happened.
	ErrBotBusy = errors.New("this MBot has a running task")
	// ErrCommitmentClosed means the target task already completed or closed,
	// so answering or mutating it is no longer valid.
	ErrCommitmentClosed = errors.New("这项任务已结束，无需再操作")
	ErrDisabled         = errors.New("MBot feature is disabled")
	// ErrDesktopBusy is one cloud desktop already running a command for this
	// user. A second execute is refused. The same client message is not a
	// second execute: MaClawSrv replays that key.
	ErrDesktopBusy = errors.New("这台云桌面还有一件在做。")
	// ErrDesktopNotRunning: the bot's own display is asleep, so a demo
	// recording would capture nothing.
	ErrDesktopNotRunning = errors.New("这个 MBot 的桌面现在没有运行，先打开它的桌面，再开始录制。")
	// ErrNoDesktop is a wake or watch of a bot that was created without a
	// cloud desktop. Callers must not start a container for it.
	ErrNoDesktop = errors.New("这个 MBot 没有电脑")
	// ErrNoDesktopTurn is a second message to a bot with no computer while
	// its previous answer is still running. It is not parked on the desktop
	// queue and it does not say the cloud desktop is busy.
	ErrNoDesktopTurn = errors.New("这个 MBot 还在回答上一条。")
	// ErrDesktopQuota is a desktop bot past the grant's desktop-bot limit.
	ErrDesktopQuota = errors.New("电脑额度已用完，请在新版客户端里创建无电脑 MBot")
	// ErrCloudDesktopUnassigned is a computer request from an account with
	// no assigned cloud desktop and no usable LAN node. Clients surface it so
	// the person picks a no-desktop bot or installs a LAN node.
	ErrCloudDesktopUnassigned = errors.New("你的账号还没有分配云端电脑，只能创建无电脑的 MBot")
	// ErrNodeDesktopUnavailable is a computer request explicitly pinned to a
	// node that carries srv but no registered desktopd. Such a node can host
	// cloud agents and no-computer bots; it cannot be a bot's computer.
	ErrNodeDesktopUnavailable = errors.New("这个节点没有装好桌面服务，不能创建需要电脑的 MBot")
	// ErrBotComputerUnavailable is an existing desktop bot whose node pin no
	// longer names a usable computer. Refusing the turn before it reaches the
	// model is cheaper and clearer than letting every desktop tool call fail.
	ErrBotComputerUnavailable = errors.New("这个 MBot 绑定的节点没有可用的电脑。请把它重新创建在有桌面服务的节点，或改用云端电脑。")
	// ErrNotPrimary is a bot other than this account's primary trying to
	// notify or hand work to another bot.
	ErrNotPrimary = errors.New("我不能去叫别的 MBot。你跟主 MBot 说，或者直接打开那个 MBot。")
	// ErrNoSuchBot is a cross-talk target that is not one of this user's bots.
	ErrNoSuchBot = errors.New("没有这个 MBot。")
	// ErrRateLimited is a bot sending more reports than the hourly cap.
	ErrRateLimited = errors.New("too many reports from this MBot; wait a little")
	// ErrHopLimit stops a chain of bot messages that went too deep.
	ErrHopLimit = errors.New("this conversation between MBots is too long; tell the person instead")
	// ErrDelegateCycle stops a worker from delegating back to a bot that is
	// already waiting on it in an open delegation chain.
	ErrDelegateCycle = errors.New("不能把任务转回正在等汇报的上级 MBot，请直接用 action=report 汇报结果或受阻原因")
	// ErrAdminSecretMissing is ErrNotConfigured for the MaClawSrv admin secret.
	// It is a separate sentinel so callers do not have to match on the message
	// text to explain what is missing.
	ErrAdminSecretMissing = fmt.Errorf("%w: maclawsrv admin secret missing", ErrNotConfigured)
)

// AdminSecretHint is the admin-facing line for ErrAdminSecretMissing.
// The field is on the system settings page.
const AdminSecretHint = "请先在系统设置里保存 MaClawSrv 管理密钥"

// turnBusy reports the retry-later kind of busy: one run holding a shared
// cloud desktop, or a computerless bot still answering its previous message.
// Dispatch and queue code treat the two the same; only the person-facing
// wording differs.
func turnBusy(err error) bool {
	return errors.Is(err, ErrDesktopBusy) || errors.Is(err, ErrNoDesktopTurn)
}

// SrvRejectionMessage turns a MaClawSrv failure into a message an admin can
// act on, instead of the generic "rejected the instance request".
func SrvRejectionMessage(err error) string {
	base := "MaClawSrv rejected the instance request"
	switch {
	case err == nil:
		return base
	case errors.Is(err, ErrSrvNotFound):
		return base + ": instance or endpoint not found, check the MaClawSrv URL"
	case errors.Is(err, ErrSrv) && err.Error() == ErrSrv.Error():
		return base
	}
	return upstream.Message(err, base)
}

// Bot is one Hub bot. It is one MaClawSrv agent instance of OwnerUserID.
type Bot struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InstanceID  string `json:"instance_id"`
	OwnerUserID string `json:"owner_user_id,omitempty"`
	CreatedAt   string `json:"created_at"`
	// DesktopMode is "isolated" when this bot drives its own virtual display
	// in the owner's desktop container; empty or "shared" is the owner's
	// desktop, as before. "none" is a bot with no desktop.
	DesktopMode string `json:"desktop_mode,omitempty"`
	// DesktopOver is set only on the admin list when this owner's desktop
	// bots already exceed the matching grant. It is not stored.
	DesktopOver bool `json:"desktop_over,omitempty"`
	// DesktopActiveSeconds is the bot's cumulative desktop-open time
	// (电脑使用时长) and BotActiveSeconds the agent's busy time (bot 使用时长,
	// summed run durations). Admin-list marks filled at view time from
	// desktopd and MaClawSrv; they are never stored.
	DesktopActiveSeconds int64 `json:"desktop_active_seconds,omitempty"`
	BotActiveSeconds     int64 `json:"bot_active_seconds,omitempty"`
	// NodeID is the Bot node whose srv owns this bot. Empty keeps the
	// tenant's public MaClawSrv connection.
	NodeID string `json:"node_id,omitempty"`
	// ComputerNodeID is the computer this bot drives when the person picked
	// one of their own machines. It is separate from NodeID: the agent runs
	// on the srv (NodeID), while the screen, clicks and typing land on this
	// computer. Empty keeps the old behaviour — the owner's pin or the
	// cloud computer decides.
	ComputerNodeID string `json:"computer_node_id,omitempty"`
	// DesktopType is the desktop kind this bot was created with: empty for
	// the Linux remote desktop, or android_tablet/android_phone for a redroid
	// container. It is fixed at create time. See desktop.NormalizeDesktopType.
	DesktopType string `json:"desktop_type,omitempty"`
	// Orientation is the last rotation this bot applied: portrait or
	// landscape. Empty is the device's natural orientation. A rotation
	// updates it so the next screen read and the next container open agree.
	Orientation string `json:"orientation,omitempty"`
	// Color and Shape are the bot's badge look chosen in the GUI, stored
	// here so it follows the account across computers. Empty is "not set";
	// the GUI then derives a default. See bot_appearance.go.
	Color string `json:"color,omitempty"`
	Shape string `json:"shape,omitempty"`
	// Network is this bot's own desktop route. Nil means the account route
	// applies, so one account default can serve every bot of that account
	// while one bot may still leave the group. See bot_network.go.
	Network *desktop.NetworkSetting `json:"network,omitempty"`
}

type record struct {
	// Version is the monotonic CAS version for this tenant's bot_management state.
	Version        int64                 `json:"version,omitempty"`
	BaseURL        string                `json:"base_url"`
	AccessToken    string                `json:"access_token,omitempty"`
	AdminSecret    string                `json:"admin_secret,omitempty"`
	MaClawTenantID string                `json:"maclaw_tenant_id,omitempty"`
	Connection     *connectionCredential `json:"connection,omitempty"`
	Principals     []ownerPrincipal      `json:"principals,omitempty"`
	Bots           []Bot                 `json:"bots"`
	// LocalBots are GUI-hosted bots on the owners' machines (bot_local.go).
	LocalBots []LocalBot `json:"local_bots,omitempty"`
	// Styles is each bot's owner-written character, memory and prompt
	// part overrides with their history, keyed by bot id (bot_style.go).
	Styles map[string]*botStyleRecord `json:"styles,omitempty"`
	// Rooms are group conversations between the person and their bots.
	Rooms map[string]*BotRoom `json:"rooms,omitempty"`
	// Collabs are 友好用户 collaboration invitations. A pending invite waits
	// for the invitee; an accepted invite lets the inviter's bots talk to the
	// invitee's selected bots, and those guest bots may only answer inside
	// that same collaboration.
	Collabs []*CollabInvite `json:"collabs,omitempty"`
	// CollabSeen is the last time each user opened the MBot collaboration
	// message bell, keyed by hub user id. Newer collaboration messages count
	// as unread until this stamp passes them.
	CollabSeen map[string]string `json:"collab_seen,omitempty"`
	// CollabThreadSeen is the last time each user read one collaboration
	// thread, keyed by userID|inviteID|botID. Opening a thread in the MaClaw
	// GUI clears only that thread's unseen count in the MBot bell.
	CollabThreadSeen map[string]string `json:"collab_thread_seen,omitempty"`
	// CollabSeqs are monotonic per-thread counters for collaboration message
	// sequence numbers, keyed by inviteID|guestBotID. Keeping the counter
	// outside the note list means trimming old notes never renumbers a thread.
	CollabSeqs map[string]int `json:"collab_seqs,omitempty"`
	Grants     []Grant        `json:"grants,omitempty"`
	// DefaultDesktopBotLimit is the tenant-wide fallback cap on desktop
	// bots per user, applied when no covering grant sets a limit. Nil is
	// unlimited, matching records saved before the field existed.
	DefaultDesktopBotLimit *int `json:"default_desktop_bot_limit,omitempty"`
	// DesktopKeepaliveMinutes is how long a pending handoff (takeover,
	// payment, captcha) keeps the cloud desktop awake before the reaper may
	// sleep it. Nil means MaClawSrv's compiled-in default; zero disables the
	// keepalive. Written to MaClawSrv on save — the runtime consumer is the
	// keepalive loop there, this record is the operator-visible truth.
	DesktopKeepaliveMinutes *int                `json:"desktop_keepalive_minutes,omitempty"`
	Desktop                 *desktopStateRecord `json:"desktop,omitempty"`
	LLM                     llmSettings         `json:"llm,omitempty"`
	// SystemFreeCreditsUsed is the credits each bot owner has spent on
	// system-free, keyed by hub user id. It is independent of new-user benefits.
	SystemFreeCreditsUsed map[string]float64 `json:"system_free_credits_used,omitempty"`
	// SystemFreeCreditDebits remembers request ids already added to
	// SystemFreeCreditsUsed so a billing retry does not charge twice.
	SystemFreeCreditDebits []systemFreeCreditDebit `json:"system_free_credit_debits,omitempty"`
	// OwnerLLMOverrides is the legacy single provider each bot owner picked,
	// keyed by hub user id. Reads migrate it into OwnerBotLLMs and then drop
	// it. New saves do not write it.
	OwnerLLMOverrides map[string]*ownerLLMOverride `json:"owner_llm_overrides,omitempty"`
	// OwnerBotLLMs is the one model choice for each owner's bots, keyed by
	// hub user id. Mode default leaves every role to the service. Mode custom
	// stores the four role rows. It lives on the record rather than on the
	// principal so the choice survives a principal that has not been
	// provisioned yet; it is applied on that owner's first bot open.
	OwnerBotLLMs map[string]*ownerBotLLM `json:"owner_bot_llms,omitempty"`
	// OwnerCapabilities is the MCP servers and skills every bot of that owner
	// may use, keyed by hub user id. Stdio env is not stored.
	OwnerCapabilities map[string]*botcapability.Document `json:"owner_capabilities,omitempty"`
	// OwnerCapabilityStamps is the hash last pushed into MaClawSrv. A mismatch
	// means the next bot open pushes again.
	OwnerCapabilityStamps map[string]string `json:"owner_capability_stamps,omitempty"`
	// OwnerDesktopModeDefaults is the desktop_mode a new bot of that owner
	// starts with, keyed by hub user id. Absent means isolated: each new bot
	// gets its own screen in the owner's container. An explicit "shared"
	// keeps new bots on the owner's one screen. It does not change existing
	// bots or other owners.
	OwnerDesktopModeDefaults map[string]string `json:"owner_desktop_mode_defaults,omitempty"`
	// OwnerControlMode is the team-wide permission gate of that owner's
	// whole MBot team, keyed by hub user id — one switch in the MBot
	// settings, not per bot (2026-12-05, user-decided). Empty or "ask"
	// means consequential delegates (payment, object-bearing deletion)
	// wait for the person's explicit approve; "full" (完全控制) means no
	// bot-to-bot delegate of this team is person-gated, payment class
	// included: the bots act inside their own cloud desktops, which is no
	// threat to the person.
	OwnerControlMode map[string]string `json:"owner_control_mode,omitempty"`
	// OwnerMaterialUploadMaxMB is the team-wide largest single material file
	// a person may attach to a bot message, keyed by hub user id. Absent
	// means desktop.UploadDefaultMB (1 GB); a stored value is clamped to
	// [desktop.UploadMinMB, desktop.UploadDefaultMB] on read.
	OwnerMaterialUploadMaxMB map[string]int64 `json:"owner_material_upload_max_mb,omitempty"`
	// OwnerWebSearchStrategy is the team-wide web search strategy of that
	// owner's MBot team, keyed by hub user id: the paid search-engine API
	// keys (Brave / Serper / TinyFish / Tavily / 元宝搜索) and the engine
	// order every bot of the team uses. It is one setting in the MBot
	// settings, not per bot (2026-12-05, user-decided). The API keys live
	// here; the API surface only reports whether a key is present.
	OwnerWebSearchStrategy map[string]corelib.WebSearchStrategy `json:"owner_web_search_strategy,omitempty"`
	// OwnerWebSearchPushed is the fingerprint of the strategy last pushed
	// into the bot runtime, keyed by hub user id. A mismatch means the
	// runtime still runs an older strategy, so the next bot turn pushes it
	// again.
	OwnerWebSearchPushed map[string]string `json:"owner_web_search_pushed,omitempty"`
	// OwnerMailboxGrants are the team-wide mailboxes that owner explicitly
	// allowed the MBot team to use, keyed by hub user id then mailbox id.
	// They are redacted metadata only. Passwords and OAuth tokens are relayed
	// to MaClawSrv during a grant/repair call and are never stored here.
	OwnerMailboxGrants map[string]map[string]botmailbox.Grant `json:"owner_mailbox_grants,omitempty"`
	// OwnerForgeGrants are the team-wide code-forge accounts that owner
	// explicitly allowed the MBot team to use, keyed by hub user id then
	// service id (github or gitlab). They are redacted metadata only. The
	// access token is relayed to MaClawSrv during a grant/repair call and
	// is never stored here.
	OwnerForgeGrants map[string]map[string]botforge.Grant `json:"owner_forge_grants,omitempty"`
	// PrimaryBot maps a hub user id to that account's one primary bot id.
	// Empty means the client-visible primary is the earliest CreatedAt.
	PrimaryBot map[string]string `json:"primary_bot,omitempty"`
	// CrossNotes are messages one bot left for another. They are not runs.
	CrossNotes []BotCrossNote `json:"cross_notes,omitempty"`
	// NodeLinks are extra MaClawSrv connections, one per Bot node. The
	// fields above stay the public connection, so a tenant with no node
	// reads and writes exactly as before.
	NodeLinks []nodeLink `json:"node_links,omitempty"`
	// OwnerNode pins a hub user to a node srv. Empty keeps that user on
	// the public connection. A bot stores the same choice on Bot.NodeID.
	OwnerNode map[string]string `json:"owner_node,omitempty"`
	// OwnerCloudNode pins a hub user's cloud agents to a node srv. It is
	// separate from OwnerNode: the desktop a user runs bots on and the srv
	// their cloud tasks use are two choices. Absent means the public
	// (system default) maclawsrv.
	OwnerCloudNode map[string]string `json:"owner_cloud_node,omitempty"`
	// SrvLinks are extra MaClawSrv connections the tenant admin registered
	// by address in settings. They dial directly, not through the edge
	// tunnel, so they share the pin id space with NodeLinks but are not
	// node links.
	SrvLinks []srvLink `json:"srv_links,omitempty"`
	// HubIdentities is the Hub address and desktop token each maclawsrv was
	// given, keyed by the srv target: "public", "node:<id>" or
	// "link:<id>". A node that enrolls with this Hub leaves its identity
	// here and the Hub hands it to the srv. The desktop token is a secret:
	// no view returns it, the admin sees only whether one is set.
	HubIdentities map[string]srvHubIdentity `json:"hub_identities,omitempty"`
	// DialNode is set on a record copied for one call into a node srv.
	// It is not stored. save folds such a copy back onto NodeLinks.
	DialNode string `json:"-"`
	// desktopDirty is set when a caller explicitly mutated rec.Desktop (for
	// example, bot deletion cleanup) so save also updates bot_management_desktop_state.
	desktopDirty bool `json:"-"`
}

// SettingsView is the admin payload. The access token is never returned.
type SettingsView struct {
	BaseURL                 string          `json:"base_url"`
	TokenSet                bool            `json:"token_set"`
	AdminSecretSet          bool            `json:"admin_secret_set"`
	Bots                    []Bot           `json:"bots"`
	Grants                  []Grant         `json:"grants"`
	DefaultDesktopBotLimit  *int            `json:"default_desktop_bot_limit,omitempty"`
	DesktopKeepaliveMinutes *int            `json:"desktop_keepalive_minutes,omitempty"`
	LLM                     LLMSettingsView `json:"llm"`
	// SrvLinks is the registered extra maclawsrv list for the settings
	// page. Secrets stay in the store; the view only reports they are set.
	SrvLinks []SrvLinkView `json:"srv_links"`
}

// Service stores the tenant MaClawSrv connection and the bots created there.
type Service struct {
	System store.SystemSettingsRepository
	// convJournal is the per-person conversation journal the GUIs sync by.
	convOnce    sync.Once
	convJournal *convHub
	Directory   Directory
	Desktop     DesktopControl
	// usageMu guards usageCache, the process TTL cache behind the admin-list
	// usage marks (MarkBotUsage). It is intentionally not persisted: a Hub
	// restart re-fetches on the next view.
	usageMu    sync.Mutex
	usageCache map[string]botUsageSnapshot
	// srvSummarySecondsFn overrides the MaClawSrv instance-summary fetch in
	// tests; nil uses the real owner-token call.
	srvSummarySecondsFn func(ctx context.Context, tenantID, userID, instanceID, nodeID string) (int64, error)
	// NodeTransport carries a handoff whose noVNC origin is a Bot node's
	// virtual host (desktopd.<id>.node.invalid). Nil leaves those pages
	// unavailable; every other origin keeps the default transport.
	NodeTransport func(host string) http.RoundTripper
	// NodeHTTP dials a node's srv. An empty DialNode keeps s.HTTP. A node
	// call does not use s.HTTP when this is missing or returns nil.
	NodeHTTP func(nodeID string) *http.Client
	// MaterialStageDir holds partial material uploads; empty is a temp dir.
	MaterialStageDir string
	// MailFileDir keeps small files shared in bot messages; empty is a temp dir.
	MailFileDir string
	// BotFiles is Hub's large-file store. Delegate delivery reads a bf_…
	// reference from here when it copies a file onto the receiver's desktop.
	BotFiles *botfiles.Store
	HTTP     *http.Client
	Now      func() time.Time
	// messageTimeout overrides the wait for one bot command. Tests use it.
	// A timed-out command must not stop the desktop: the instance may already
	// have handed that browser to the person.
	messageTimeout time.Duration
	// OwnerLLM mints the Hub viewer token used as this bot user's model key.
	// Nil keeps older tests on the MaClawSrv connection alone.
	OwnerLLM OwnerLLMIssuer
	// ProbeVision asks whether one provider model accepts an image.
	// Nil skips detection; MaClawSrv then probes on the first turn that needs it.
	ProbeVision func(ctx context.Context, cfg corelib.MaclawLLMConfig) (supported, known bool)
	// ProbeVisionWithClient is an optional variant of ProbeVision that accepts
	// a vendor-wrapped HTTP client for OAuth/special-transport providers
	// (WorkBuddy, Qoder, Trae, LobsterAI, Devin, Copilot, etc.).
	ProbeVisionWithClient func(ctx context.Context, cfg corelib.MaclawLLMConfig, client *http.Client) (supported, known bool)
	// CloudDesktopAssigned resolves the cloud computer a user's desktop bots
	// would land on: nil when a user, department, or global assignment names
	// a cloud server, the resolution error otherwise. A nil hook leaves
	// creation ungated. The departments slice is the caller-prefetched chain
	// so the check does not repeat a directory round trip under s.mu.
	CloudDesktopAssigned func(ctx context.Context, tenantID, userID string, departments []string) error
	// LanDesktopAvailable reports whether a node id is a registered edge node
	// of this tenant carrying both MaClawSrv and a registered desktopd — i.e.
	// a usable LAN computer. A nil hook reports no LAN desktop.
	LanDesktopAvailable func(ctx context.Context, tenantID, nodeID string) bool
	// NodeDisplayName names a node the way the admin knows it, so the
	// create-bot panel can say where a new bot will run. A nil hook leaves
	// the name empty.
	NodeDisplayName func(ctx context.Context, tenantID, nodeID string) string
	// LocalRelaySSHState projects live LAN relay grants into the owner-visible
	// SSH panel. They are not sshtool sessions, but for a person the important
	// fact is the same: this bot is reaching a host through a controlled path.
	// Nil means the Hub build has no local relay.
	LocalRelaySSHState func(tenantID, userID, botID string) []SSHSessionView
	// CloseLocalRelaySSH closes one synthetic relay:… row. Nil refuses it.
	CloseLocalRelaySSH func(tenantID, userID, botID, sessionID string) error
	// Tenants lists the tenants this Hub knows about, so the owner model
	// config reconcile reaches every tenant and not only the ones that
	// serve traffic today. Nil leaves the reconcile with the default
	// tenant and the tenants this Hub loaded a bot record for.
	Tenants func(ctx context.Context) ([]string, error)

	// tenantLocks shards read/write serialization per tenant (SYS-01/03) so
	// mutations in one tenant never block unrelated tenants. Lock order:
	// always acquire tenantLocks BEFORE mu.
	tenantLocks tenantLocker
	mu          sync.RWMutex

	oauthOnce      sync.Once
	oauthLogins    *providerauth.LoginManager
	oauthGuard     *providerauth.RefreshGuard
	oauthKeepAlive sync.Once
	bearerMu    sync.Mutex
	closeMu     sync.Mutex
	closeCh     chan struct{}
	// desktopMetaMu keeps two mode changes from writing instance metadata
	// out of order. The later change reloads the bot and writes last.
	desktopMetaMu sync.Mutex
	// ownerBearers keeps a MaClaw access token for an owner API key. Issuing
	// one verifies the API secret with scrypt and is rate-limited, so a bot
	// command reuses the token until shortly before it expires.
	ownerBearers map[string]cachedBearer
	// llmRepairTried records a viewer token whose rewrite still left the
	// instance unable to validate. The same token is not pushed again.
	llmRepairTried map[string]string
	// llmRepairEpoch advances when a command succeeds. A rewrite that
	// started before that success does not record a block afterwards.
	llmRepairEpoch map[string]uint64
	// ownerLLMReconcileOnce starts the reconcile loop that keeps an
	// owner's model config on the MaClawSrv in step with the Hub.
	ownerLLMReconcileOnce sync.Once
	// ownerLLMTenantMu guards ownerLLMTenants, which lists the tenants
	// this Hub loaded a bot record for.
	ownerLLMTenantMu sync.Mutex
	// ownerLLMTenants are the tenants a reconcile pass looks at.
	ownerLLMTenants map[string]bool
	handoff         map[string]handoffView
	// CollabDesktopRepo optionally overrides the SQLite CollabDesktopRepository
	// resolved from SystemSettingsRepository.
	CollabDesktopRepo store.CollabDesktopRepository
	// OnCollabDesktopEvent notifies the HTTP/notification layer when a
	// collaborator starts/ends takeover, gets preempted, or is disconnected.
	OnCollabDesktopEvent func(ctx context.Context, ev CollabDesktopEvent)
	collabTakeovers      map[string]*ActiveDesktopTakeover // key: tenant|botID
	collabDesktopSweep   sync.Once
	collabDesktopMemRepo *memCollabDesktopRepo
	desktopView          map[string]desktopWatch
	// desktopHeld maps a user to the bot that handed the desktop over.
	// A later failed message, or another bot finishing, must not stop it.
	desktopHeld map[string]string
	// desktopAttention is why that bot handed the screen over. It is not
	// persisted. Polls keep reporting it until that handoff is cleared.
	desktopAttention map[string]string
	// desktopAwaiting is true only while that person still has the keyboard.
	// The continuation takes the keyboard back as soon as it starts, but the
	// desktop stays up until that bot finishes.
	desktopAwaiting map[string]bool
	// desktopAwaitingSince is when the keyboard was last handed to the
	// person. A handoff is a quick human step; one left waiting past
	// desktopKeyboardHandoffMax is an abandoned task, not a live pause, and
	// must not hold the next independent message hostage.
	desktopAwaitingSince map[string]time.Time
	// desktopKeyboardTaken is the bot whose continuation just took the
	// keyboard. A failure gives it back only to that bot. A view-only
	// timeout pin is not a login, so a later failure must not hand the
	// keyboard over and let the person type on a page the agent still owns.
	desktopKeyboardTaken map[string]string
	// desktopHoldTurn / desktopKeyboardTurn name the turn (client message id,
	// or "run:"+run id) that owns the hold and the taken keyboard of a desktop.
	// With several runs of one bot going at once, only that turn may clear the
	// hold or hand the keyboard back; a sibling run settling leaves them. Not
	// persisted: after a restart they are empty and the old rules apply.
	desktopHoldTurn     map[string]string
	desktopKeyboardTurn map[string]string
	// desktopControl is the one machine allowed to type on a desktop screen.
	// Not persisted: a restart drops the hold, and a quiet holder expires.
	desktopControl map[string]desktopControlHold
	// desktopAskSession is, per bot, the conversation a later message may
	// continue: a question just asked, or a recently finished task thread.
	desktopAskSession map[string]desktopAskOwner
	// desktopQueues is the per-bot FIFO of messages waiting for a free slot
	// or for the person to return the keyboard. desktop queue keys are
	// tenant, user, bot.
	desktopQueues map[string][]*desktopQueueItem
	// desktopQueueEpoch advances when that bot is removed and is never
	// rewound. An item popped before the removal keeps the old epoch.
	// Creating the same id again leaves the counter where it is, so the
	// new queue's pops carry the new value and the old item stays stale.
	desktopQueueEpoch map[string]uint64
	// desktopQueueClosed is set when that bot's queue is removed. Enqueue
	// refuses a closed key. Creating the same id clears the mark.
	desktopQueueClosed map[string]struct{}
	// desktopStarting is the item a drain popped and is admitting now. Until
	// finishQueued records it again, a status poll for its turn key would
	// read "missing" even though the message is starting — not gone.
	desktopStarting map[string]*desktopQueueItem
	queueDraining   map[string]bool
	queueDrainOnce  sync.Once
	// queueDrainOff skips the background drain timer. Tests that park a
	// message and assert it was not posted set this.
	queueDrainOff bool
	// desktopAdminView is when an admin last opened this user's desktop in
	// the admin console. While that hold is fresh, a bot command finishing
	// must leave the desktop up, or the picture the admin is watching goes
	// black halfway through the check.
	desktopAdminView map[string]time.Time
	// desktopUserView is when this user last watched or took over a desktop
	// from the Bot page. The hold keeps that live picture up after a run
	// finishes; without it the VNC frame goes black mid-watch.
	desktopUserView map[string]time.Time
	// desktopRecoverAttempt is the last time a stopped login screen was
	// started again. It is not persisted: a restart may try once more.
	desktopRecoverAttempt map[string]time.Time
	// desktopWatchGen is the newest watch generation a poll has noted.
	// desktopWatchClosed is the newest generation whose panel has released.
	// A release only drops a view that is still that generation, so a page
	// that opened again is not stopped by the release of the page before it.
	// Both stay in memory; a restart just starts the next generation fresh.
	desktopWatchGen    map[string]int64
	desktopWatchClosed map[string]int64
	// desktopOpening counts bot commands that have this user's desktop open.
	// One command failing must not stop the desktop another command is using.
	desktopOpening map[string]int
	// desktopOpenInstance is the MaClaw instance that opened the desktop.
	// Another instance finishing must not stop the browser this command is using.
	desktopOpenInstance map[string]map[string]int
	// desktopGates serializes one user's desktop open and stop. The count is
	// raised before Open returns, and a stop checks it again under the same
	// gate, so a failure cannot shut a desktop the next command just opened.
	desktopGates sync.Map
	// desktopHydrated marks tenants whose persisted desktop pins/views have
	// been restored into the maps above after (re)construction.
	desktopHydrated map[string]bool
	// desktopStateVersion tracks the CAS version of bot_management_desktop_state
	// per tenant. Guarded by mu.
	desktopStateVersion map[string]int64
	// beforeDesktopStop is a test hook. It runs after a command drops its
	// count and before that stop takes the user's gate.
	beforeDesktopStop func()
	// BotParallelRuns caps how many runs one bot may have going at once
	// (0: MACLAW_BOT_PARALLEL_RUNS or the desktop-safe default; see botParallelRuns).
	BotParallelRuns int
	// admitPollInterval, admitReadyGrace, and admitReceiptGrace shorten the
	// background run follow-up in tests. Production waits one second between
	// reads, gives a finished run a few seconds to publish desktop_ready,
	// and waits longer while receipt_pending is still set.
	admitPollInterval time.Duration
	admitReadyGrace   time.Duration
	admitReceiptGrace time.Duration
	// desktopAdmits is the reply of a run that was accepted and is still
	// executing, or has finished, after the admitting call returned.
	desktopAdmits map[string]*desktopAdmitState
	// desktopServerRunClaims remembers the finished MaClawSrv runs this Hub
	// claimed without admitting them. The admit state of such a run is
	// deleted once it is acked, so this ledger is what keeps the same run
	// from being delivered twice. Guarded by mu.
	desktopServerRunClaims map[string]time.Time
	// desktopReadmitCounts counts how often one run was read back from
	// MaClawSrv with no ledger entry to answer from. A run that ended
	// without a result used to be read again and again — 123 times for
	// Bot 2's cancelled test run (2026-12-07) — so the count is capped.
	desktopReadmitCounts map[string]int
	// desktopReconcileMu guards desktopReconcileAt, the last time this Hub
	// probed MaClawSrv for finished runs it never admitted. The delivery
	// poll runs often; the probe must not follow every poll.
	desktopReconcileMu sync.Mutex
	desktopReconcileAt map[string]time.Time
	// desktopContinues is the turn key of the last login/captcha continuation
	// per tenant, user, bot. Guarded by mu (desktop_handoff_continue.go).
	desktopContinues map[string]desktopContinueMark
	// desktopHandoffSeq numbers the handoffs of one bot's display: bumped
	// when its pin opens or a takeover begins. Guarded by mu.
	desktopHandoffSeq map[string]uint64
	// BotDispatch lets Hub itself start delegated work and wake idle
	// server-side bots when mail arrives (bot_dispatch.go). Off in tests.
	BotDispatch bool
	dispatch    botDispatchState
	// dispatchAdmit replaces AdmitDesktopMessage in tests.
	dispatchAdmit func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error)
	// runPauses records runs this Hub paused on MaClawSrv (desktop_pause.go).
	runPauses sync.Map

	patrolOnce  sync.Once
	patrolMu    sync.Mutex
	patrolSight map[string]*patrolSight
	// scheduleSweep is the last time this user asked the host to drop timers
	// whose bot id is gone. Listing the panel does it, and not on every poll.
	scheduleSweepMu sync.Mutex
	scheduleSweep   map[string]time.Time
	routerOnce      sync.Once
	router          *routerInbox
}

// asyncPreferKey marks one MaClawSrv call as Prefer: respond-async.
type asyncPreferKey struct{}

func preferAsync(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, asyncPreferKey{}, true)
}

// knowledgeIdempotencyKey carries the Idempotency-Key header of one MaClawSrv
// call. The desktop's knowledge push reuses a stable key per batch, so a
// retried forward cannot admit the same package twice.
type knowledgeIdempotencyKey struct{}

func withKnowledgeIdempotencyKey(ctx context.Context, key string) context.Context {
	key = strings.TrimSpace(key)
	if key == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, knowledgeIdempotencyKey{}, key)
}

// desktopWatch is the noVNC page for a user's running desktop.
// The gated path stays the same while that desktop stays up, so the chat
// picture does not reconnect on every poll. A restarted container changes
// the gate bearer inside raw; the issued token is retargeted in place.
type desktopWatch struct {
	raw   string
	gated string
}

func NewService(system store.SystemSettingsRepository) *Service {
	return &Service{System: system, Now: time.Now}
}

func (s *Service) View(ctx context.Context, tenantID string) (SettingsView, error) {
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return SettingsView{}, err
	}
	return viewOf(rec), nil
}

func (s *Service) SaveConnection(ctx context.Context, tenantID, baseURL, token string, tokenProvided bool) (SettingsView, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL != "" {
		if err := validateBaseURL(baseURL); err != nil {
			return SettingsView{}, err
		}
		baseURL = strings.TrimRight(baseURL, "/")
	}
	rec, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		urlChanged := rec.BaseURL != baseURL
		rec.BaseURL = baseURL
		if tokenProvided {
			rec.AccessToken = strings.TrimSpace(token)
		}
		// A connection credential was minted for the previous URL's server and
		// the previous token's user, so a change to either retires it. Re-saving
		// the same token keeps it: there is nothing to re-provision. Retiring for
		// a changed principal orphans the credential on the MaClawSrv side — by
		// then it answers for an account this connection no longer uses, and
		// revoking it there is the other system's admin job.
		// The stored MaClawSrv tenant came from that same server. Leaving it set
		// makes the next provision skip tenant discovery and create the help
		// user on a tenant the new server does not have.
		if urlChanged || (tokenProvided && !connectionMatchesToken(*rec)) {
			rec.Connection = nil
		}
		if urlChanged {
			rec.MaClawTenantID = ""
		}
		return nil
	})
	if err != nil {
		return SettingsView{}, err
	}
	// With the admin secret on file this provisions the durable connection
	// credential, so the just-saved token never has to be re-pasted.
	s.bootstrapConnection(ctx, tenantID)
	return viewOf(rec), nil
}

// SaveAdminSecret stores the MaClawSrv admin secret used to create one
// MaClawSrv user per Hub user. The secret is never returned.
func (s *Service) SaveAdminSecret(ctx context.Context, tenantID, secret string) (SettingsView, error) {
	rec, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		rec.AdminSecret = strings.TrimSpace(secret)
		return nil
	})
	if err != nil {
		return SettingsView{}, err
	}
	// With an access token on file this provisions the durable connection
	// credential, so the expiring token stops being load-bearing.
	s.bootstrapConnection(ctx, tenantID)
	return viewOf(rec), nil
}

// SaveDefaultDesktopBotLimit stores the tenant-wide fallback cap used when
// no covering grant sets a desktop-bot limit. A nil limit clears it back
// to unlimited.
func (s *Service) SaveDefaultDesktopBotLimit(ctx context.Context, tenantID string, limit *int) (SettingsView, error) {
	if limit != nil && *limit < 0 {
		return SettingsView{}, ErrInvalidInput
	}
	rec, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		rec.DefaultDesktopBotLimit = limit
		return nil
	})
	if err != nil {
		return SettingsView{}, err
	}
	return viewOf(rec), nil
}

// SaveDesktopKeepaliveMinutes stores how long a pending handoff keeps the
// cloud desktop awake, and pushes the value to MaClawSrv whose keepalive
// loop consumes it. Nil clears back to the compiled-in default. Zero
// disables the keepalive. The push is best effort: the record is the truth
// the next save re-pushes, and MaClawSrv keeps the last value it received.
func (s *Service) SaveDesktopKeepaliveMinutes(ctx context.Context, tenantID string, minutes *int) (SettingsView, error) {
	if minutes != nil && *minutes != 0 && (*minutes < 10 || *minutes > 7*24*60) {
		return SettingsView{}, fmt.Errorf("%w: desktop_keepalive_minutes must be 0 (disabled) or 10..10080", ErrInvalidInput)
	}
	rec, err := s.mutateTenant(ctx, tenantID, func(rec *record) error {
		rec.DesktopKeepaliveMinutes = minutes
		return nil
	})
	if err != nil {
		return SettingsView{}, err
	}
	// Push outside the lock. A nil record means "back to the compiled-in
	// default", which is 120 minutes on MaClawSrv's side.
	push := 120
	if minutes != nil {
		push = *minutes
	}
	_ = s.doAdmin(ctx, rec, "PUT", "/api/v1/admin/desktop/keepalive", map[string]any{"minutes": push}, nil)
	return viewOf(rec), nil
}

func (s *Service) TestConnection(ctx context.Context, tenantID string) (int, error) {
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if err := configured(rec); err != nil {
		return 0, err
	}
	bearer := s.sharedBearer(ctx, rec)
	if strings.TrimSpace(bearer) == "" {
		// Admin-secret-only setup: there is no bearer to probe with, so skip
		// the pointless unauthenticated request and provision the credential
		// right away.
		cred, err := s.provisionConnectionCredential(ctx, tenantID)
		if err != nil {
			return 0, err
		}
		if bearer, _, err = s.exchangeToken(ctx, rec, cred.APIKey, cred.APISecret, cred.UserID); err != nil {
			return 0, err
		}
	}
	count, err := s.countInstances(ctx, rec, bearer)
	if err == nil {
		s.probeStoredProviders(ctx, tenantID)
		return count, nil
	}
	if !upstreamUnauthorized(err) {
		return 0, err
	}
	// MaClawSrv access tokens expire with the server-side TTL, so a stored
	// connection eventually 401s. With the admin secret the hub re-issues
	// the connection credential and retries once; without it the honest 401
	// is all there is. A renewal failure only replaces the 401 when
	// MaClawSrv named a concrete problem (say, a revoked connection user) —
	// anything else, like an undecodable token, is less actionable than the
	// token-rejected message the admin already sees.
	cred, renewErr := s.provisionConnectionCredential(ctx, tenantID)
	if renewErr != nil {
		var statusErr *upstream.StatusError
		if !errors.Is(renewErr, ErrAdminSecretMissing) && errors.As(renewErr, &statusErr) {
			return 0, renewErr
		}
		return 0, err
	}
	bearer, _, err = s.exchangeToken(ctx, rec, cred.APIKey, cred.APISecret, cred.UserID)
	if err != nil {
		return 0, err
	}
	count, err = s.countInstances(ctx, rec, bearer)
	if err == nil {
		s.probeStoredProviders(ctx, tenantID)
	}
	return count, err
}

// instancePage is the paged shape the instance list returns; only the item
// count matters here.
type instancePage struct {
	Items []json.RawMessage `json:"items"`
}

func (s *Service) countInstances(ctx context.Context, rec record, bearer string) (int, error) {
	var page instancePage
	if err := s.call(ctx, rec, bearer, "", http.MethodGet, "/api/v1/instances", nil, &page); err != nil {
		return 0, err
	}
	return len(page.Items), nil
}

func (s *Service) CreateBot(ctx context.Context, tenantID, name, description string) (Bot, error) {
	return s.createBot(ctx, tenantID, "", name, description, false, nil, nil, "", nil)
}

func (s *Service) UpdateBot(ctx context.Context, tenantID, botID, name, description string) (Bot, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" || len([]rune(name)) > 80 {
		return Bot{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	// The new name is part of the roster every instance carries. The refresh
	// runs after the lock is released, so it is registered first.
	var teamOwner string
	defer func() {
		if teamOwner != "" {
			s.refreshBotTeamMetadataNow(tenantID, teamOwner)
		}
	}()
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return Bot{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		s.mu.Unlock()
		return Bot{}, ErrNotFound
	}
	bot := rec.Bots[index]
	callRec, err := callTarget(rec, bot.NodeID)
	if err != nil {
		s.mu.Unlock()
		return Bot{}, err
	}
	if err := botNameConflict(rec, bot.OwnerUserID, name, bot.ID); err != nil {
		s.mu.Unlock()
		return Bot{}, err
	}
	var token string
	if strings.TrimSpace(bot.NodeID) != "" {
		token, err = s.ensureNodeOwnerToken(ctx, tenantID, &rec, bot.OwnerUserID, bot.NodeID)
	} else {
		// Empty NodeID is the cloud computer, even when this owner is pinned
		// to a local node. ensureOwnerToken would follow that pin.
		token, err = s.ensurePublicOwnerToken(ctx, tenantID, &rec, bot.OwnerUserID)
	}
	if err != nil {
		s.mu.Unlock()
		return Bot{}, err
	}
	if strings.TrimSpace(bot.NodeID) != "" {
		view, ok := nodeView(rec, bot.NodeID)
		if !ok {
			s.mu.Unlock()
			return Bot{}, fmt.Errorf("%w: 这个节点还没有 srv", ErrSrv)
		}
		callRec = view
	}
	// Perform the remote MaClawSrv PATCH outside s.mu so slow network I/O
	// never stalls other tenants or users on the global lock.
	s.mu.Unlock()
	body := map[string]any{"name": name, "description": description}
	if err := s.doAuth(ctx, callRec, token, http.MethodPatch, "/api/v1/instances/"+url.PathEscape(bot.InstanceID), body, nil); err != nil {
		return Bot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err = s.load(ctx, tenantID)
	if err != nil {
		return Bot{}, err
	}
	index = indexOf(rec.Bots, botID)
	if index < 0 {
		return Bot{}, ErrNotFound
	}
	bot = rec.Bots[index]
	if err := botNameConflict(rec, bot.OwnerUserID, name, bot.ID); err != nil {
		return Bot{}, err
	}
	bot.Name = name
	bot.Description = description
	rec.Bots[index] = bot
	if err := s.save(ctx, tenantID, rec); err != nil {
		return Bot{}, err
	}
	teamOwner = bot.OwnerUserID
	return bot, nil
}

// ForceDeleteResult is the outcome of an admin force-delete. The Hub row is
// gone either way. InstanceRemoved is false when the bot still named a
// MaClawSrv instance and Hub could not delete it.
type ForceDeleteResult struct {
	InstanceRemoved bool
}

func (s *Service) DeleteBot(ctx context.Context, tenantID, botID string) error {
	_, err := s.removeBot(ctx, tenantID, botID, false)
	return err
}

// ForceDeleteBot removes the Hub row even when MaClawSrv cannot stop the
// instance, then drops this bot's hub-side notes, journal, and desktop state.
func (s *Service) ForceDeleteBot(ctx context.Context, tenantID, botID string) (ForceDeleteResult, error) {
	return s.removeBot(ctx, tenantID, botID, true)
}

func (s *Service) removeBot(ctx context.Context, tenantID, botID string, force bool) (ForceDeleteResult, error) {
	// The removed bot is still in the roster every instance carries. The
	// refresh runs after the lock is released, so it is registered first.
	var teamOwner string
	defer func() {
		if teamOwner != "" {
			s.ClearCollabDesktopGrantsForBot(ctx, tenantID, botID, "bot_deleted")
			s.refreshBotTeamMetadataNow(tenantID, teamOwner)
		}
	}()
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return ForceDeleteResult{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		s.mu.Unlock()
		return ForceDeleteResult{}, ErrNotFound
	}
	bot := rec.Bots[index]
	instanceRemoved := strings.TrimSpace(bot.InstanceID) == ""
	callRec, token, skipSrv, err := s.botDeleteTarget(ctx, tenantID, &rec, &bot, &index, force)
	if err != nil {
		s.mu.Unlock()
		return ForceDeleteResult{}, err
	}
	// Release s.mu before remote MaClawSrv schedule cancellation, instance
	// deletion, and deletion probes (which may take up to 20s).
	s.mu.Unlock()
	if !skipSrv {
		// The clock is the host's. Drop this id's timers before the instance so
		// a recreated bot that reuses the display name does not keep firing them.
		if err := s.cancelBotSchedules(ctx, callRec, token, bot); err != nil {
			log.Printf("[botmgmt] cancel schedules bot=%s: %v", bot.ID, err)
		}
		err := s.deleteInstanceAfterStoppingRuns(ctx, callRec, token, bot.InstanceID)
		switch {
		case err == nil || errors.Is(err, ErrSrvNotFound):
			instanceRemoved = true
		case force:
			log.Printf("[botmgmt] force delete instance bot=%s instance=%s: %v", bot.ID, bot.InstanceID, err)
		default:
			// The delete may have reached MaClawSrv and finished there after
			// the hub stopped waiting for the answer. A bot whose instance is
			// gone but whose row stayed behind is a zombie: every command to
			// it answers 404 and every roster refresh logs the same error, so
			// the bot can never run again (2026-12-08, Bot 5). A MaClawSrv
			// that answered with a decision (the bot still has a running
			// task) decided against the delete, so that row stays.
			gone, probeErr := s.instanceDeleted(ctx, callRec, token, bot.InstanceID, err)
			if probeErr != nil || !gone {
				return ForceDeleteResult{}, err
			}
			log.Printf("[botmgmt] delete bot=%s instance=%s: the instance is gone although the delete failed: %v", bot.ID, bot.InstanceID, err)
			instanceRemoved = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Use a detached context after remote instance removal so an expired
	// caller context cannot abort the Hub roster cleanup and leave a zombie bot.
	reloadCtx, cancelReload := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	rec, err = s.load(reloadCtx, tenantID)
	cancelReload()
	if err != nil {
		return ForceDeleteResult{}, err
	}
	index = indexOf(rec.Bots, botID)
	if index < 0 {
		return ForceDeleteResult{InstanceRemoved: instanceRemoved}, nil
	}
	bot = rec.Bots[index]
	owner := bot.OwnerUserID
	rec.Bots = append(rec.Bots[:index], rec.Bots[index+1:]...)
	delete(rec.Styles, bot.ID)
	// A normal delete leaves a delegate the surviving bot may still answer.
	// Force-delete drops every note this bot sent or received, including
	// reports and room lines, and remembers file hashes to unlink afterwards.
	var mailSHAs []string
	if force {
		rec.CrossNotes, mailSHAs = dropNotesOfBot(rec.CrossNotes, owner, bot.ID)
	}
	rec.CrossNotes = dropOrphanSays(rec.CrossNotes, rec, owner)
	dropBotFromRooms(&rec, owner, bot.ID)
	dropBotFromCollabs(&rec, bot.ID)
	// The slot is cleared in this same save. The next earliest remaining bot
	// becomes primary by the read rule. The next id is not written here.
	if rec.PrimaryBot != nil && strings.TrimSpace(rec.PrimaryBot[owner]) == bot.ID {
		delete(rec.PrimaryBot, owner)
	}
	// The desktop user is the owner for a shared bot and owner+bot for an
	// isolated one. The hold, the pin, and Stop all name that user. A
	// sibling on the same computer shares the owner's desktop only.
	s.ensureDesktopHydrated(tenantID)
	holdKey := desktopViewKey(tenantID, desktopUserForBot(owner, bot))
	stopHeld := false
	if holder, ok := s.desktopHeld[holdKey]; ok && holder == bot.ID {
		stopHeld = true
	}
	// One save carries the bot removal and the desktop snapshot. Memory is
	// dropped only after that save lands. Forgetting the queue first would
	// leave it gone when the bot save fails, and a separate persist would
	// write a record that still contains the bot.
	if s.desktopHydrated != nil && s.desktopHydrated[tenantID] {
		rec.Desktop = s.desktopStateSnapshot(tenantID)
	}
	dropPersistedBotDesktop(&rec, tenantID, owner, bot.ID)
	if stopHeld {
		dropPersistedDesktopHold(&rec, holdKey)
	} else {
		clearPersistedKeyboardBy(&rec, holdKey, bot.ID)
	}
	// The container belongs to the user on that computer. Another bot of the
	// same user on the same computer may still be logged in there. An
	// isolated display is this bot's own screen.
	sameComputer := false
	effective := s.desktopComputerFor(ctx, tenantID, owner, bot)
	for _, item := range rec.Bots {
		if item.OwnerUserID == owner && s.desktopComputerFor(ctx, tenantID, owner, item) == effective {
			sameComputer = true
			break
		}
	}
	// The roster write has to land even when the person who asked for the
	// delete is gone: the instance is already gone on the server, and a row
	// that stays behind is the zombie this whole path exists to prevent
	// (2026-12-08, Bot 5). The delete waits for MaClawSrv for up to
	// instanceDeleteTimeout, so the request context can be spent by then.
	saveCtx, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	err = s.save(saveCtx, tenantID, rec)
	cancelSave()
	if err != nil {
		return ForceDeleteResult{}, err
	}
	teamOwner = owner
	if stopHeld {
		delete(s.desktopHeld, holdKey)
		delete(s.desktopAwaiting, holdKey)
		delete(s.desktopAwaitingSince, holdKey)
		delete(s.desktopView, holdKey)
		delete(s.desktopHoldTurn, holdKey)
		delete(s.desktopControl, holdKey)
	}
	// The bot that took the keyboard may not be the one holding the screen.
	// Dropping that name leaves the other bot's hold in place.
	if stopHeld || strings.TrimSpace(s.desktopKeyboardTaken[holdKey]) == strings.TrimSpace(bot.ID) {
		delete(s.desktopKeyboardTaken, holdKey)
		delete(s.desktopKeyboardTurn, holdKey)
	}
	s.forgetBotRuntimeLocked(tenantID, owner, bot)
	if stopHeld && s.Desktop != nil && (botIsolated(bot) || !sameComputer) {
		_ = s.Desktop.Stop(desktoppool.WithComputer(ctx, s.desktopComputerFor(ctx, tenantID, owner, bot)), tenantID, desktopUserForBot(owner, bot))
	}
	var keep []string
	for _, item := range rec.Bots {
		if item.OwnerUserID == owner && strings.TrimSpace(item.ID) != "" {
			keep = append(keep, item.ID)
		}
	}
	s.releaseBotDesktopLater(tenantID, owner, bot.ID, s.desktopComputerFor(ctx, tenantID, owner, bot), keep)
	s.forgetDesktopRunMedia(tenantID, owner, bot.ID)
	if force {
		s.forgetUnreferencedMailFiles(tenantID, mailSHAs, rec.CrossNotes)
		if err := s.purgeBotConversation(ctx, tenantID, owner, bot.ID); err != nil {
			log.Printf("[botmgmt] force delete conversation bot=%s: %v", bot.ID, err)
		}
	}
	return ForceDeleteResult{InstanceRemoved: instanceRemoved}, nil
}

// botDeleteTarget resolves the MaClawSrv call for a delete. Force-delete logs
// a dial or token failure and continues; a normal delete returns it. Callers
// hold s.mu. skipSrv means the instance was not asked to go away.
func (s *Service) botDeleteTarget(ctx context.Context, tenantID string, rec *record, bot *Bot, index *int, force bool) (record, string, bool, error) {
	fail := func(err error) (record, string, bool, error) {
		if !force {
			return record{}, "", false, err
		}
		log.Printf("[botmgmt] force delete skip srv bot=%s: %v", bot.ID, err)
		*index = indexOf(rec.Bots, bot.ID)
		if *index < 0 {
			return record{}, "", false, ErrNotFound
		}
		*bot = rec.Bots[*index]
		return record{}, "", true, nil
	}
	callRec, err := callTarget(*rec, bot.NodeID)
	if err != nil {
		return fail(err)
	}
	var token string
	if strings.TrimSpace(bot.NodeID) != "" {
		token, err = s.ensureNodeOwnerToken(ctx, tenantID, rec, bot.OwnerUserID, bot.NodeID)
	} else {
		// Empty NodeID is the cloud computer, even when this owner is pinned
		// to a local node. ensureOwnerToken would follow that pin and send
		// the node's bearer to the public srv.
		token, err = s.ensurePublicOwnerToken(ctx, tenantID, rec, bot.OwnerUserID)
	}
	if err != nil {
		return fail(err)
	}
	if strings.TrimSpace(bot.NodeID) != "" {
		view, ok := nodeView(*rec, bot.NodeID)
		if !ok {
			return fail(fmt.Errorf("%w: 这个节点还没有 srv", ErrSrv))
		}
		callRec = view
		*index = indexOf(rec.Bots, bot.ID)
		if *index < 0 {
			return record{}, "", false, ErrNotFound
		}
		*bot = rec.Bots[*index]
	}
	return callRec, token, false, nil
}

// DesktopBotReleaser gives a deleted bot's display number back on the
// desktop service (botmgmt's DesktopControl may implement it).
type DesktopBotReleaser interface {
	ReleaseBotDesktop(ctx context.Context, tenantID, ownerUserID, botID string) error
	PruneBotDesktops(ctx context.Context, tenantID, ownerUserID string, keep []string) error
}

// releaseBotDesktopLater frees a deleted bot's display number now, and the
// numbers of any other bot of this owner that no longer exists (a bot
// re-created under a new id). Before this, the numbers stayed taken until
// the 30-number pool ran out (papers 2026-11-11). It runs off the request;
// a failure only leaves the supervisor's reclaim-on-exhaustion fallback.
func (s *Service) releaseBotDesktopLater(tenantID, ownerUserID, botID, nodeID string, keep []string) {
	rel, ok := s.Desktop.(DesktopBotReleaser)
	if !ok || rel == nil || strings.TrimSpace(ownerUserID) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// The bot is already gone, so the release names its computer directly.
		// An empty node is the cloud computer.
		err := rel.ReleaseBotDesktop(desktoppool.WithComputer(ctx, nodeID), tenantID, ownerUserID, botID)
		traceBot(botID, "desktop_release", err)
		err = rel.PruneBotDesktops(ctx, tenantID, ownerUserID, keep)
		traceBot(botID, "desktop_prune", err, "keep", strconv.Itoa(len(keep)))
	}()
}

func (s *Service) load(ctx context.Context, tenantID string) (record, error) {
	out := record{Bots: []Bot{}, Grants: []Grant{}}
	if s == nil || s.System == nil {
		return out, ErrSettingsUnavailable
	}
	if repo := s.botMgmtRepo(); repo != nil {
		st, found, err := repo.Load(ctx, tenantID)
		if err != nil {
			return out, fmt.Errorf("load bot_management(%s): %w", tenantID, err)
		}
		if found {
			rec, err := domainStateToRecord(st)
			if err != nil {
				return record{Bots: []Bot{}, Grants: []Grant{}}, err
			}
			if len(rec.Principals) > 0 || len(rec.NodeLinks) > 0 {
				s.noteOwnerLLMTenant(tenantID)
			}
			return rec, nil
		}
		// Lazy one-time migration from legacy system_settings JSON blob.
		key := storageKey(tenantID)
		raw, err := s.System.Get(ctx, key)
		if err != nil {
			return out, fmt.Errorf("load %s: %w", key, err)
		}
		if strings.TrimSpace(raw) == "" {
			return out, nil
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return record{Bots: []Bot{}, Grants: []Grant{}}, fmt.Errorf("%w: %s: %v", ErrSettingsCorrupt, key, err)
		}
		if out.Bots == nil {
			out.Bots = []Bot{}
		}
		if out.Grants == nil {
			out.Grants = []Grant{}
		}
		domainSt, err := recordToDomainState(tenantID, out, out.Desktop != nil)
		if err != nil {
			return record{Bots: []Bot{}, Grants: []Grant{}}, err
		}
		ver, err := repo.ImportFromLegacy(ctx, tenantID, key, domainSt)
		if err != nil {
			return record{Bots: []Bot{}, Grants: []Grant{}}, fmt.Errorf("import legacy %s: %w", key, err)
		}
		if ver > 1 {
			// Another writer already migrated and updated this tenant; reload fresh state.
			if st2, ok2, err2 := repo.Load(ctx, tenantID); err2 == nil && ok2 {
				if rec2, err2 := domainStateToRecord(st2); err2 == nil {
					if len(rec2.Principals) > 0 || len(rec2.NodeLinks) > 0 {
						s.noteOwnerLLMTenant(tenantID)
					}
					return rec2, nil
				}
			}
		}
		out.Version = ver
		if len(out.Principals) > 0 || len(out.NodeLinks) > 0 {
			s.noteOwnerLLMTenant(tenantID)
		}
		return out, nil
	}
	key := storageKey(tenantID)
	raw, err := s.System.Get(ctx, key)
	if err != nil {
		return out, fmt.Errorf("load %s: %w", key, err)
	}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return record{Bots: []Bot{}, Grants: []Grant{}}, fmt.Errorf("%w: %s: %v", ErrSettingsCorrupt, key, err)
	}
	if out.Bots == nil {
		out.Bots = []Bot{}
	}
	if out.Grants == nil {
		out.Grants = []Grant{}
	}
	// A tenant that holds owner rows is a tenant a reconcile pass has to
	// look at: its owners may run bots that never pass through the Hub.
	if len(out.Principals) > 0 || len(out.NodeLinks) > 0 {
		s.noteOwnerLLMTenant(tenantID)
	}
	return out, nil
}

func (s *Service) save(ctx context.Context, tenantID string, rec record) error {
	_, err := s.saveVersion(ctx, tenantID, rec)
	return err
}

func (s *Service) saveVersion(ctx context.Context, tenantID string, rec record) (int64, error) {
	if s == nil || s.System == nil {
		return 0, ErrSettingsUnavailable
	}
	if strings.TrimSpace(rec.DialNode) != "" {
		stored, err := s.load(ctx, tenantID)
		if err != nil {
			return 0, err
		}
		rec = foldNodeView(stored, rec)
		rec.Version = stored.Version
	}
	if rec.Bots == nil {
		rec.Bots = []Bot{}
	}
	if rec.Grants == nil {
		rec.Grants = []Grant{}
	}
	// desktop_over is an admin-list mark. Drop it before the record is
	// stored; the usage marks (电脑使用 / bot 使用时长) are the same kind of
	// view-only field.
	for i := range rec.Bots {
		rec.Bots[i].DesktopOver = false
		rec.Bots[i].DesktopActiveSeconds = 0
		rec.Bots[i].BotActiveSeconds = 0
	}
	if repo := s.botMgmtRepo(); repo != nil {
		domainSt, err := recordToDomainState(tenantID, rec, rec.desktopDirty)
		if err != nil {
			return 0, err
		}
		return repo.SaveCAS(ctx, tenantID, rec.Version, domainSt)
	}
	// In-memory / non-SQLite fallback with optimistic version CAS.
	key := storageKey(tenantID)
	curRaw, err := s.System.Get(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("load %s for cas: %w", key, err)
	}
	var currentVersion int64
	if strings.TrimSpace(curRaw) != "" {
		var curMeta struct {
			Version int64 `json:"version,omitempty"`
		}
		if json.Unmarshal([]byte(curRaw), &curMeta) == nil {
			currentVersion = curMeta.Version
		}
	}
	if currentVersion > 0 && rec.Version != currentVersion {
		return currentVersion, fmt.Errorf("%w: tenant=%s expected=%d actual=%d", ErrVersionConflict, tenantID, rec.Version, currentVersion)
	}
	rec.Version = currentVersion + 1
	raw, err := json.Marshal(rec)
	if err != nil {
		return 0, err
	}
	if err := s.System.Set(ctx, key, string(raw)); err != nil {
		return 0, err
	}
	return rec.Version, nil
}

func (s *Service) do(ctx context.Context, rec record, method, path string, body any, dest any) error {
	return s.call(ctx, rec, s.sharedBearer(ctx, rec), "", method, path, body, dest)
}

// instanceHasRunningRuns reports a 409 from MaClawSrv whose body says the
// instance still has a running run. Bot deletion can resolve that by
// cancelling those runs and trying again.
func instanceHasRunningRuns(err error) bool {
	var statusErr *upstream.StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusConflict {
		return false
	}
	text := strings.ToLower(statusErr.Detail + " " + statusErr.Error())
	return strings.Contains(text, "running run") || strings.Contains(text, "instance_busy") || strings.Contains(text, "instance has running")
}

func runAlreadyStopped(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, ErrSrvNotFound) {
		return true
	}
	var statusErr *upstream.StatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	if statusErr.Status != http.StatusConflict && statusErr.Status != http.StatusNotFound {
		return false
	}
	text := strings.ToLower(statusErr.Detail + " " + statusErr.Error())
	return strings.Contains(text, "not running") || strings.Contains(text, "not_found") || strings.Contains(text, "not found")
}

// deleteInstanceAfterStoppingRuns removes the MaClawSrv instance for a
// deleted bot. If MaClawSrv refuses because a run is still going, the runs
// are cancelled and the delete is tried once more. A 404 is success: the
// instance is already gone.
func (s *Service) deleteInstanceAfterStoppingRuns(ctx context.Context, rec record, token, instanceID string) error {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return nil
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID)
	err := s.doAuth(ctx, rec, token, http.MethodDelete, path, nil, nil)
	if err == nil || errors.Is(err, ErrSrvNotFound) || !instanceHasRunningRuns(err) {
		return err
	}
	if stopErr := s.stopInstanceRuns(ctx, rec, token, instanceID); stopErr != nil {
		return fmt.Errorf("%w: %s", ErrBotBusy, stopErr.Error())
	}
	err = s.doAuth(ctx, rec, token, http.MethodDelete, path, nil, nil)
	if instanceHasRunningRuns(err) {
		return ErrBotBusy
	}
	return err
}

// instanceDeleteProbeWindow is how long the hub keeps asking whether the
// instance is gone after a delete that got no answer, and
// instanceDeleteProbeWait is the gap between two questions. They are vars so
// a test can shrink them.
var (
	instanceDeleteProbeWindow = 20 * time.Second
	instanceDeleteProbeWait   = 2 * time.Second
)

// instanceDeleteProbeAttempt bounds one question.
const instanceDeleteProbeAttempt = 10 * time.Second

// instanceDeleted asks MaClawSrv whether the instance is still there. A 404
// means it is gone: the delete reached the server and finished there after
// the hub stopped waiting for the answer. The question is only asked when
// the delete got no answer at all; a MaClawSrv that refused the delete
// decided against it, and the instance is still there.
//
// The server removes the instance only after it stopped the running turns,
// so the instance is often still there right after the hub gave up: the
// delete is on its way out. One question right after the timeout therefore
// proves nothing, and the question is asked again until the window is over.
// The row is only kept when the instance is still there at the end of it.
func (s *Service) instanceDeleted(ctx context.Context, rec record, token, instanceID string, deleteErr error) (bool, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return true, nil
	}
	if errors.Is(deleteErr, ErrSrvNotFound) {
		return true, nil
	}
	if !deleteWithoutAnswer(deleteErr) {
		return false, nil
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID)
	// The delete failed without an answer, so the context of the person who
	// asked for it may be spent already. The question is about the server.
	deadline := time.Now().Add(instanceDeleteProbeWindow)
	for {
		probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), instanceDeleteProbeAttempt)
		err := s.doAuth(probeCtx, rec, token, http.MethodGet, path, nil, nil)
		cancel()
		switch {
		case err == nil:
			// The instance is still there. The delete may still be running
			// on the server, so ask again while the window lasts.
		case errors.Is(err, ErrSrvNotFound):
			return true, nil
		default:
			var statusErr *upstream.StatusError
			if errors.As(err, &statusErr) && statusErr.Status == http.StatusNotFound {
				return true, nil
			}
			return false, err
		}
		if !time.Now().Add(instanceDeleteProbeWait).Before(deadline) {
			return false, nil
		}
		time.Sleep(instanceDeleteProbeWait)
	}
}

// deleteWithoutAnswer reports that MaClawSrv never answered the delete: a
// transport error, or a 5xx from a proxy in front of it. A 4xx is a decision
// (the instance still has a running task, the request was refused), so the
// delete did not happen and the instance is still there.
func deleteWithoutAnswer(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrBotBusy) {
		return false
	}
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.Status >= 500
	}
	return true
}

func (s *Service) stopInstanceRuns(ctx context.Context, rec record, token, instanceID string) error {
	var out struct {
		Items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	listPath := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs?status=running"
	if err := s.doAuth(ctx, rec, token, http.MethodGet, listPath, nil, &out); err != nil {
		return err
	}
	var first error
	for _, run := range out.Items {
		runID := strings.TrimSpace(run.ID)
		if runID == "" {
			continue
		}
		cancelPath := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs/" + url.PathEscape(runID) + "/cancel"
		// The instance is going away, so the run stops with it. The reason
		// goes with the stop: "run cancelled" alone says nothing about why
		// the work ended (2026-12-07, Bot 2).
		cancelBody := map[string]string{"reason": "机器人实例已删除，这轮任务随之结束"}
		if err := s.doAuth(ctx, rec, token, http.MethodPost, cancelPath, cancelBody, nil); err != nil && !runAlreadyStopped(err) {
			if first == nil {
				first = err
			}
		}
	}
	return first
}

func (s *Service) doAuth(ctx context.Context, rec record, bearer, method, path string, body any, dest any) error {
	err := s.call(ctx, rec, bearer, "", method, path, body, dest)
	// The cached owner bearer is no longer accepted. The next command
	// exchanges a new one instead of repeating this rejection.
	if upstreamUnauthorized(err) {
		s.dropOwnerBearer(bearer)
	}
	return err
}

// authAsOwner sends one request as the bot owner. MaClaw checks the bearer
// before the handler runs, so a 401 did not start the command. Drop the
// cached bearer and try one freshly exchanged token before surfacing it.
func (s *Service) authAsOwner(ctx context.Context, tenantID, owner string, rec *record, token *string, method, path string, body, dest any) error {
	if s == nil || rec == nil || token == nil {
		return fmt.Errorf("%w: owner auth is unavailable", ErrSrv)
	}
	err := s.doAuth(ctx, *rec, *token, method, path, body, dest)
	if !upstreamUnauthorized(err) {
		return err
	}
	// Renew on the srv this call already chose. ownerToken follows the
	// owner's pin, which would move a cloud bot onto a local node.
	var fresh record
	var next string
	var tokenErr error
	if nodeID := strings.TrimSpace(rec.DialNode); nodeID != "" {
		fresh, next, tokenErr = s.finishNodeOwnerToken(ctx, tenantID, owner, nodeID)
	} else {
		fresh, next, tokenErr = s.ownerTokenPublic(ctx, tenantID, owner)
	}
	if tokenErr != nil {
		return err
	}
	*rec = fresh
	*token = next
	return s.doAuth(ctx, *rec, *token, method, path, body, dest)
}

func (s *Service) doAdmin(ctx context.Context, rec record, method, path string, body any, dest any) error {
	return s.call(ctx, rec, "", rec.AdminSecret, method, path, body, dest)
}

// responseBodyLimit is how much of a MaClawSrv response this client reads.
// A message reply carries one desktop screenshot. MaClawSrv caps that
// screenshot at 1_200_000 base64 characters, and the extra mebibyte is the
// session, the run, and the text. A shorter read cuts the JSON in half, so
// the chat loses both the words and the picture. Other responses stay at
// one mebibyte.
func responseBodyLimit(path string) int64 {
	// A finished desktop run is read back from /runs and carries the same
	// screenshot the synchronous /messages body used to carry.
	if strings.Contains(path, "/messages") || strings.Contains(path, "/runs/") {
		return 1<<20 + 1_200_000
	}
	// The knowledge cloud relay lists whole libraries: MaClawSrv caps one
	// scope at 5000 sanitized sources, and a several-megabyte list truncated
	// at 1 MiB would fail JSON decoding on every reconcile.
	if strings.Contains(path, "/knowledge/") {
		return 24 << 20
	}
	return 1 << 20
}

// botmgmtIdempotentAttempts is how many times one read-only call to
// MaClawSrv is tried. The admit pipeline reads the instance and mints a
// bearer before it sends anything; a proxy blink on one of those reads used
// to fail a command that had not been sent yet.
const botmgmtIdempotentAttempts = 3

// botmgmtIdempotentRetryWait is the gap before the next try of a read-only
// call. Short, because the caller is a person waiting for a desktop.
const botmgmtIdempotentRetryWait = 200 * time.Millisecond

// botmgmtCallWorthRetry reports whether one MaClawSrv call failed without
// MaClawSrv deciding anything: a transport error, or a 5xx from a proxy in
// front of it. Both leave the requested state unchanged, which is what makes
// another try safe for a read. A tunnel that is already offline, or a node
// that has no link at all, will not answer a second time, so that failure
// is returned at once. A missing link stays out of the offline queue.
func botmgmtCallWorthRetry(err error) bool {
	if err == nil || nodeLinkOffline(err) || nodeLinkMissingError(err) {
		return false
	}
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.Status >= 500
	}
	return true
}

// botmgmtCallIsIdempotent reports whether one call may be repeated without
// changing what MaClawSrv does. Reads always may. The one POST that may is
// the token exchange: it mints a bearer and has no other effect, so a second
// exchange after a lost answer costs one unused token.
func botmgmtCallIsIdempotent(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		return strings.TrimSpace(path) == "/api/v1/auth/token"
	default:
		return false
	}
}

func (s *Service) call(ctx context.Context, rec record, bearer, adminSecret, method, path string, body any, dest any) error {
	if body == nil {
		return s.callReader(ctx, rec, bearer, adminSecret, method, path, nil, 0, "", dest)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return s.callReader(ctx, rec, bearer, adminSecret, method, path, bytes.NewReader(encoded), int64(len(encoded)), "application/json", dest)
}

// callReader sends one already-encoded body. call uses it for JSON. The help
// knowledge upload uses it for multipart so the body is not JSON-marshaled.
// A nil reader is an empty body. The bytes are buffered so a retried read can
// start again.
func (s *Service) callReader(ctx context.Context, rec record, bearer, adminSecret, method, path string, body io.Reader, size int64, contentType string, dest any) error {
	var raw []byte
	if body != nil {
		limited := body
		if size > 0 {
			limited = io.LimitReader(body, size)
		}
		encoded, err := io.ReadAll(limited)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrSrv, err.Error())
		}
		raw = encoded
	}
	attempts := 1
	if botmgmtCallIsIdempotent(method, path) {
		attempts = botmgmtIdempotentAttempts
	}
	var err error
	for attempt := 1; attempt <= attempts; attempt++ {
		var reader io.Reader
		if raw != nil {
			reader = bytes.NewReader(raw)
		}
		req, reqErr := http.NewRequestWithContext(ctx, method, rec.BaseURL+path, reader)
		if reqErr != nil {
			return fmt.Errorf("%w: %s", ErrSrv, reqErr.Error())
		}
		if strings.TrimSpace(bearer) != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if strings.TrimSpace(adminSecret) != "" {
			req.Header.Set("X-MaClaw-Admin-Secret", adminSecret)
		}
		if ctx != nil {
			if key, _ := ctx.Value(knowledgeIdempotencyKey{}).(string); key != "" {
				req.Header.Set("Idempotency-Key", key)
			}
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if ctx != nil {
			if prefer, _ := ctx.Value(asyncPreferKey{}).(bool); prefer {
				req.Header.Set("Prefer", "respond-async")
			}
		}
		var resp *http.Response
		resp, err = s.httpClientFor(rec, path, method).Do(req)
		if err != nil {
			err = fmt.Errorf("%w: %s", ErrSrv, err.Error())
		} else {
			payload, _ := io.ReadAll(io.LimitReader(resp.Body, responseBodyLimit(path)))
			resp.Body.Close()
			switch {
			case resp.StatusCode == http.StatusNotFound:
				// Wrap rather than assign the bare sentinel: errors.Is still
				// matches ErrSrvNotFound for every existing caller, but the
				// upstream detail (whose 404 this is — a missing instance, a
				// missing SSH session, an outdated route) survives for the
				// surfaces that can show it. As a side effect the retry
				// classifier no longer retries a deterministic 404.
				err = upstream.NewStatusError(ErrSrvNotFound, resp.StatusCode, payload)
			case resp.StatusCode < 200 || resp.StatusCode >= 300:
				err = upstream.NewStatusError(ErrSrv, resp.StatusCode, payload)
			case dest == nil || len(bytes.TrimSpace(payload)) == 0:
				err = nil
			default:
				err = json.Unmarshal(payload, dest)
				if err != nil {
					err = fmt.Errorf("%w: %s", ErrSrv, err.Error())
				}
			}
		}
		if err == nil || !botmgmtCallWorthRetry(err) || attempt == attempts {
			return err
		}
		wait := time.NewTimer(botmgmtIdempotentRetryWait * time.Duration(attempt))
		select {
		case <-ctx.Done():
			wait.Stop()
			return err
		case <-wait.C:
		}
	}
	return err
}

func (s *Service) client() *http.Client {
	if s != nil && s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second, CheckRedirect: refuseCrossHostRedirect}
}

// demoSkillCallTimeout bounds one demo-skill distill or redistill call.
const demoSkillCallTimeout = 5 * time.Minute

// instanceDeleteTimeout bounds the wait for MaClawSrv to remove an
// instance. The delete stops the running turns first, and that takes longer
// than the default client waits: on 2026-12-08 (Bot 5) the hub gave up at
// 15 s while the server was still stopping the turn, heard no answer at all
// and kept a row that pointed at an instance which was already gone.
var instanceDeleteTimeout = 2 * time.Minute

func (s *Service) httpClient(path string) *http.Client {
	return s.httpClientFor(record{}, path, "")
}

// instancePathOnly reports whether the path addresses one instance and
// nothing below it. The long delete timeout belongs to that one call: the
// schedules under an instance are removed with a plain call.
func instancePathOnly(path string) bool {
	rest := strings.TrimPrefix(path, "/api/v1/instances/")
	return rest != path && rest != "" && !strings.Contains(rest, "/")
}

// httpClientFor picks the client for one call. The method matters for the
// delete of an instance: MaClawSrv stops the running turns before it removes
// the instance, and that takes longer than the default client waits. A hub
// that gives up at 15 s hears no answer at all and keeps a row that points
// at an instance which is already gone (2026-12-08, Bot 5).
func (s *Service) httpClientFor(rec record, path, method string) *http.Client {
	base := s.client()
	if node := strings.TrimSpace(rec.DialNode); node != "" {
		var nodeClient *http.Client
		if s != nil && s.NodeHTTP != nil {
			nodeClient = s.NodeHTTP(node)
		}
		if nodeClient == nil {
			base = &http.Client{Timeout: base.Timeout, CheckRedirect: base.CheckRedirect, Transport: nodeLinkMissing{}}
		} else {
			base = nodeClient
		}
	}
	if strings.Contains(path, "/skills/demo/") {
		// Distill captions every screenshot and then writes the skill with
		// the model: tens of seconds. The 15s client cut it off and the
		// person saw "bot service is unavailable" (papers 2026-10-30).
		return &http.Client{Timeout: demoSkillCallTimeout, Transport: base.Transport, CheckRedirect: base.CheckRedirect}
	}
	if method == http.MethodPost && (strings.Contains(path, "/knowledge/import/file") || strings.Contains(path, "/knowledge/import/image")) {
		// A document can be 50MB, and an image import waits on OCR. The
		// default 15s client would report a failure for an upload that is
		// still arriving.
		return &http.Client{Timeout: 3 * time.Minute, Transport: base.Transport, CheckRedirect: base.CheckRedirect}
	}
	if method == http.MethodDelete && instancePathOnly(path) {
		return &http.Client{Timeout: instanceDeleteTimeout, Transport: base.Transport, CheckRedirect: base.CheckRedirect}
	}
	if method == http.MethodPost && strings.Contains(path, "/bot-intake") {
		// Let fetchDesktopIntake's context deadline (desktopIntakeBudget)
		// govern the call instead of cutting it off early at the 15s default.
		timeout := desktopIntakeBudget + 5*time.Second
		if timeout < 25*time.Second {
			timeout = 25 * time.Second
		}
		if base.Timeout > timeout {
			timeout = base.Timeout
		}
		return &http.Client{Timeout: timeout, Transport: base.Transport, CheckRedirect: base.CheckRedirect}
	}
	if !strings.Contains(path, "/messages") {
		return base
	}
	// One desktop-bot command can drive the browser for a long time.
	// maclawsrv's message write deadline and the maclawsrv proxy use the
	// same 30 minutes, so this client is not a shorter cliff.
	timeout := 30 * time.Minute
	if s != nil && s.messageTimeout > 0 {
		timeout = s.messageTimeout
	}
	return &http.Client{Timeout: timeout, Transport: base.Transport, CheckRedirect: base.CheckRedirect}
}

func desktopCallTimedOut(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "timeout") || strings.Contains(text, "deadline exceeded")
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func configured(rec record) error {
	if strings.TrimSpace(rec.DialNode) != "" {
		if strings.TrimSpace(rec.BaseURL) == "" {
			return ErrNotConfigured
		}
		return nil
	}
	if strings.TrimSpace(rec.BaseURL) == "" {
		return ErrNotConfigured
	}
	// The admin secret alone completes the setup: it provisions the shared
	// connection credential itself, so pasting an access token is no longer
	// required.
	if strings.TrimSpace(rec.AccessToken) == "" &&
		strings.TrimSpace(rec.AdminSecret) == "" &&
		!connectionReady(rec.Connection) {
		return ErrNotConfigured
	}
	return nil
}

func viewOf(rec record) SettingsView {
	bots := rec.Bots
	if bots == nil {
		bots = []Bot{}
	}
	grants := rec.Grants
	if grants == nil {
		grants = []Grant{}
	}
	return SettingsView{
		BaseURL:                 rec.BaseURL,
		TokenSet:                strings.TrimSpace(rec.AccessToken) != "",
		AdminSecretSet:          strings.TrimSpace(rec.AdminSecret) != "",
		Bots:                    bots,
		Grants:                  grants,
		DefaultDesktopBotLimit:  rec.DefaultDesktopBotLimit,
		DesktopKeepaliveMinutes: rec.DesktopKeepaliveMinutes,
		LLM:                     llmView(rec.LLM),
		SrvLinks:                srvLinkViews(rec.SrvLinks),
	}
}

func srvLinkViews(links []srvLink) []SrvLinkView {
	out := make([]SrvLinkView, 0, len(links))
	for _, link := range links {
		out = append(out, srvLinkViewOf(link))
	}
	return out
}

func storageKey(tenantID string) string {
	tenantID = store.NormalizeTenantID(tenantID)
	if tenantID == "" || tenantID == store.DefaultTenantID {
		return SettingsKey
	}
	return "tenant:" + tenantID + ":" + SettingsKey
}

func validateBaseURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("%w: base_url is invalid", ErrInvalidInput)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%w: base_url must be http or https", ErrInvalidInput)
	}
	host := strings.Trim(strings.ToLower(parsed.Hostname()), ".")
	if host == "node.invalid" || strings.HasSuffix(host, ".node.invalid") {
		return fmt.Errorf("%w: base_url is invalid", ErrInvalidInput)
	}
	return nil
}

func indexOf(bots []Bot, id string) int {
	id = strings.TrimSpace(id)
	for i := range bots {
		if bots[i].ID == id {
			return i
		}
	}
	return -1
}

func newBotID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "bot_" + hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return "bot_" + hex.EncodeToString(buf[:])
}

func refuseCrossHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 0 {
		first := via[0]
		if req.URL.Host != first.URL.Host {
			return http.ErrUseLastResponse
		}
		// 301/302/303 make net/http rewrite the method to GET and drop the
		// body. Following that would silently turn an admin write into a read
		// of the same path: a base URL saved as http:// behind a server that
		// redirects to https:// made the credential POST land on its GET list
		// endpoint, which answered 200 and then read as "credential missing"
		// — and TestConnection surfaced that as a bogus 401 from the expired
		// token. Stop at the redirect so the caller reports the 3xx and the
		// admin can save the final address. 307/308 keep method and body, so
		// those still follow.
		if first.Method != http.MethodGet && first.Method != http.MethodHead && req.Method != first.Method {
			return http.ErrUseLastResponse
		}
	}
	if len(via) >= 3 {
		return http.ErrUseLastResponse
	}
	return nil
}
