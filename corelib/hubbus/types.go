package hubbus

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// HubCenterID is the reserved logical hub identifier for Hub Center itself.
const HubCenterID = "hubcenter"

// Control-plane limits enforced across Hub and HubCenter.
const (
	MaxEnvelopePayloadBytes = 64 << 10 // 64 KiB
	MaxBatchRequestBytes    = 2 << 20  // 2 MiB
	MaxBatchSize            = 128
	DefaultBatchSize        = 64
	DefaultFlushInterval    = 10 * time.Millisecond
	DefaultPullWait         = 20 * time.Second
	DefaultLeaseDuration    = 30 * time.Second
	DefaultMaxAttempts      = 10
	DefaultDataGrantTTL     = 5 * time.Minute
	DefaultUploadTokenTTL   = 30 * time.Second
	DefaultDirectTimeout    = 3 * time.Second
	DefaultDirectCooldown   = 60 * time.Second
	MaxCleanupBatchRows     = 500
	DeliveredRetention      = 7 * 24 * time.Hour
	TerminalRetention       = 30 * 24 * time.Hour
	SchemaVersionV1         = 1
)

// Priority levels for bus scheduling.
const (
	PriorityNormal      = 0 // Notifications, background sync
	PriorityInteractive = 1 // Collab messages, invites, doc group updates
	PriorityControl     = 2 // Revokes, token invalidation, data.stream_open, center control
)

// Topic identifies a business domain mounted on the bus.
type Topic string

const (
	TopicCollab        Topic = "collab"
	TopicDocGroup      Topic = "doc_group"
	TopicRemoteControl Topic = "remote_control"
	TopicAgentShare    Topic = "agent_share"
	TopicAssetShare    Topic = "asset_share"
	TopicCenterControl Topic = "center_control"
	TopicAuthz         Topic = "authz"
	TopicFeature       Topic = "feature"
	TopicNotify        Topic = "notify"
	TopicFile          Topic = "file"
	TopicDirectory     Topic = "directory"
	TopicBusSystem     Topic = "bus"
)

// Queue states for durable store-and-forward delivery.
const (
	StatePending    = "pending"
	StateInflight   = "inflight"
	StateDelivered  = "delivered"
	StateFailed     = "failed"
	StateExpired    = "expired"
	StateDeadLetter = "dead_letter"
)

// Scope lifecycle statuses.
const (
	ScopeStatusPending  = "pending"
	ScopeStatusAccepted = "accepted"
	ScopeStatusRevoked  = "revoked"
	ScopeStatusExpired  = "expired"
)

// Scope member statuses.
const (
	MemberActive  = "active"
	MemberRevoked = "revoked"
)

// Structured error codes returned across bus boundaries.
const (
	ErrCodeUnauthorized    = "HUB_UNAUTHORIZED"
	ErrCodeAuthzDenied     = "BUS_AUTHZ_DENIED"
	ErrCodePolicyDenied    = "BUS_POLICY_DENIED"
	ErrCodeScopeDenied     = "BUS_SCOPE_DENIED"
	ErrCodeScopeRevoked    = "BUS_SCOPE_REVOKED"
	ErrCodeRateLimited     = "BUS_RATE_LIMITED"
	ErrCodeTargetUnknown   = "BUS_TARGET_UNKNOWN"
	ErrCodeTargetOffline   = "BUS_TARGET_OFFLINE"
	ErrCodeTTLExpired      = "BUS_TTL_EXPIRED"
	ErrCodePayloadTooLarge = "BUS_PAYLOAD_TOO_LARGE"
	ErrCodeInvalidInput    = "BUS_INVALID_INPUT"
	ErrCodeNoExecutor      = "BUS_NO_EXECUTOR"
)

// BusError carries a structured protocol error code and message.
type BusError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *BusError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// NewBusError constructs a structured BusError.
func NewBusError(code, msg string) *BusError {
	return &BusError{Code: strings.TrimSpace(code), Message: strings.TrimSpace(msg)}
}

// ErrorCodeOf extracts the structured BusError code from err if present.
func ErrorCodeOf(err error) string {
	if err == nil {
		return ""
	}
	var be *BusError
	if errors.As(err, &be) {
		return be.Code
	}
	return ""
}

// HTTPStatusForCode maps a bus error code to its standard HTTP status.
func HTTPStatusForCode(code string) int {
	switch code {
	case ErrCodeUnauthorized:
		return 401
	case ErrCodeAuthzDenied, ErrCodePolicyDenied, ErrCodeScopeDenied, ErrCodeScopeRevoked:
		return 403
	case ErrCodeTargetUnknown, ErrCodeNoExecutor:
		return 404
	case ErrCodeTTLExpired:
		return 410
	case ErrCodePayloadTooLarge:
		return 413
	case ErrCodeRateLimited:
		return 429
	case ErrCodeTargetOffline:
		return 503
	case ErrCodeInvalidInput:
		return 400
	default:
		return 500
	}
}

// BusAddress is the unified logical address for all entities on the bus.
type BusAddress struct {
	HubID     string `json:"hub_id,omitempty"`
	TenantID  string `json:"tenant_id,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
}

// IsLocal reports whether addr refers to selfHubID (or empty HubID).
func (a BusAddress) IsLocal(selfHubID string) bool {
	h := strings.TrimSpace(a.HubID)
	return h == "" || (selfHubID != "" && h == strings.TrimSpace(selfHubID))
}

// ScopeRequirement defines the 5-state scope lifecycle admission mode.
type ScopeRequirement string

const (
	ScopeNone           ScopeRequirement = "none"
	ScopeCreate         ScopeRequirement = "create"
	ScopePendingInvitee ScopeRequirement = "pending_invitee"
	ScopeAcceptedMember ScopeRequirement = "accepted_member"
	ScopeRevoke         ScopeRequirement = "revoke"
)

// AuthzSpec declares the structured authorization rules for one event kind.
type AuthzSpec struct {
	ScopeReq           ScopeRequirement
	RequireHubPolicy   bool
	AllowedFromRoles   []string
	AllowedToRoles     []string
	RequiredPermission string
	TargetPermission   string
	UpdatesScope       bool
}

// AuthzContext is minted by PolicyEngine after authorization passes and
// injected into Executor.Execute.
type AuthzContext struct {
	VerifiedActor BusAddress `json:"verified_actor"`
	Target        BusAddress `json:"target"`
	ScopeID       string     `json:"scope_id,omitempty"`
	GrantRole     string     `json:"grant_role,omitempty"`
	Permissions   []string   `json:"permissions,omitempty"`
}

// AuthzDecision is the structured outcome of a PolicyEngine check.
type AuthzDecision struct {
	Allowed   bool
	ErrorCode string
	Reason    string
	AuthzCtx  AuthzContext
}

// BusEnvelope is the unified transport envelope for both intra-Hub and cross-Hub events.
type BusEnvelope struct {
	EnvelopeID    string     `json:"envelope_id"`
	CorrelationID string     `json:"correlation_id,omitempty"`
	Topic         Topic      `json:"topic"`
	Kind          string     `json:"kind"`
	ScopeID       string     `json:"scope_id,omitempty"`
	OrderingKey   string     `json:"ordering_key,omitempty"`
	From          BusAddress `json:"from"`
	To            BusAddress `json:"to"`
	ReplyTo       string     `json:"reply_to,omitempty"`
	Seq           int64      `json:"seq,omitempty"`
	TTLSec        int        `json:"ttl_sec,omitempty"`
	Priority      int        `json:"priority,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	SchemaVersion int        `json:"schema_version,omitempty"`
	Payload       Payload    `json:"-"`
}

// Normalize fills default ID, timestamp, ordering key, TTL, and schema version.
func (e *BusEnvelope) Normalize(now time.Time) {
	if strings.TrimSpace(e.EnvelopeID) == "" {
		e.EnvelopeID = NewID("env_")
	}
	if strings.TrimSpace(e.CorrelationID) == "" {
		e.CorrelationID = e.EnvelopeID
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now.UTC()
	}
	if e.TTLSec <= 0 {
		e.TTLSec = DefaultTTLForKind(e.Topic, e.Kind)
	}
	if e.SchemaVersion <= 0 {
		e.SchemaVersion = SchemaVersionV1
	}
	if strings.TrimSpace(e.OrderingKey) == "" && strings.TrimSpace(e.ScopeID) != "" {
		e.OrderingKey = strings.TrimSpace(e.ScopeID)
	}
}

// DefaultTTLForKind returns the design-specified TTL in seconds.
func DefaultTTLForKind(topic Topic, kind string) int {
	switch topic {
	case TopicDirectory:
		return 5
	case TopicAuthz:
		if kind == KindAuthzCheck {
			return 5
		}
		return 86400
	case TopicFeature:
		if kind == KindFeatureProbe {
			return 5
		}
		return 86400
	case TopicFile:
		return 3600
	case TopicAgentShare, TopicAssetShare, TopicNotify:
		return 7 * 86400
	case TopicCollab, TopicDocGroup:
		if kind == KindCollabInvite || kind == KindCollabInviteRespond || kind == KindCollabRevoke ||
			kind == KindDocGroupInvite || kind == KindDocGroupDecision || kind == KindDocGroupRevoke {
			return 7 * 86400
		}
		return 86400
	default:
		return 86400
	}
}

// ExpiresAt returns the UTC expiration instant for the envelope.
func (e BusEnvelope) ExpiresAt() time.Time {
	ttl := e.TTLSec
	if ttl <= 0 {
		ttl = DefaultTTLForKind(e.Topic, e.Kind)
	}
	created := e.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	return created.UTC().Add(time.Duration(ttl) * time.Second)
}

// DeliveryAck is returned when an envelope is accepted or delivered.
type DeliveryAck struct {
	EnvelopeID string `json:"envelope_id"`
	Status     string `json:"status"` // accepted | duplicate | delivered | denied
	ErrorCode  string `json:"error_code,omitempty"`
	ErrorMsg   string `json:"error_msg,omitempty"`
}

// EnvelopeResult is the per-envelope outcome in a batch /send response.
type EnvelopeResult struct {
	EnvelopeID string `json:"envelope_id"`
	Status     string `json:"status"` // accepted | duplicate | denied
	ErrorCode  string `json:"error_code,omitempty"`
	ErrorMsg   string `json:"error_msg,omitempty"`
}

// BusResponse is returned by Executor.Execute and Bus.Request.
type BusResponse struct {
	OK        bool    `json:"ok"`
	ErrorCode string  `json:"error_code,omitempty"`
	ErrorMsg  string  `json:"error_msg,omitempty"`
	Payload   Payload `json:"-"`
}

// AckItem reports the consumer outcome of a pulled async envelope.
type AckItem struct {
	EnvelopeID string `json:"envelope_id"`
	Status     string `json:"status"` // delivered | retryable | rejected
	ErrorCode  string `json:"error_code,omitempty"`
	ErrorMsg   string `json:"error_msg,omitempty"`
}

// DataGrantTicket authorizes a direct-first (with HubCenter fallback) data-plane fetch.
type DataGrantTicket struct {
	GrantID     string   `json:"grant_id"`
	TicketToken string   `json:"ticket_token"`
	SrcHubID    string   `json:"src_hub_id"`
	DstHubID    string   `json:"dst_hub_id"`
	DstUserID   string   `json:"dst_user_id"`
	ScopeID     string   `json:"scope_id"`
	AssetKind   string   `json:"asset_kind"` // knowledge | collab_file | doc_group_file | digital_asset | rc_stream
	AssetID     string   `json:"asset_id"`
	Name        string   `json:"name,omitempty"`
	MIME        string   `json:"mime,omitempty"`
	SHA256      string   `json:"sha256,omitempty"`
	SizeBytes   int64    `json:"size_bytes,omitempty"`
	ExpiresAt   string   `json:"expires_at"`
	DirectURLs  []string `json:"direct_urls,omitempty"`
	RelayURL    string   `json:"relay_url,omitempty"`
}

// Executor is mounted on the bus and executes authorized events location-transparently.
type Executor interface {
	Topic() Topic
	AuthzSpec(kind string) AuthzSpec
	Execute(ctx context.Context, authz AuthzContext, env BusEnvelope) (BusResponse, error)
}

// OutboundMessageValidator is optionally implemented by executors that need
// domain-specific outbound content checks (e.g. asset ownership or permission=view).
type OutboundMessageValidator interface {
	ValidateOutbound(ctx context.Context, authz AuthzContext, env BusEnvelope) error
}

// TxEmitter emits events within a managed SQLite transaction via Bus.WithTx.
type TxEmitter interface {
	Emit(ctx context.Context, env BusEnvelope) (DeliveryAck, error)
}

// Bus is the unified communication interface shared by Hub modules.
type Bus interface {
	Mount(exec Executor) error
	Emit(ctx context.Context, env BusEnvelope) (DeliveryAck, error)
	WithTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx, emit TxEmitter) error) error
	EmitToScope(ctx context.Context, scopeID string, env BusEnvelope) ([]DeliveryAck, error)
	Request(ctx context.Context, env BusEnvelope, timeout time.Duration) (BusResponse, error)
}

// NewID generates a random hex identifier with the given prefix.
func NewID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(b[:])
}

// RetryBackoff returns the exponential backoff duration for the given attempt (1-indexed).
// Schedule: 5s -> 15s -> 45s -> 2m -> 5m -> 15m -> 30m (cap 30m).
func RetryBackoff(attempt int) time.Duration {
	schedule := []time.Duration{
		5 * time.Second,
		15 * time.Second,
		45 * time.Second,
		2 * time.Minute,
		5 * time.Minute,
		15 * time.Minute,
		30 * time.Minute,
	}
	if attempt <= 1 {
		return schedule[0]
	}
	idx := attempt - 1
	if idx >= len(schedule) {
		return schedule[len(schedule)-1]
	}
	return schedule[idx]
}
