package agentservice

import (
	"context"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/database"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

type TenantStatus string

const (
	TenantStatusActive   TenantStatus = "active"
	TenantStatusDisabled TenantStatus = "disabled"
)

type UserStatus string

const (
	UserStatusActive   UserStatus = "active"
	UserStatusDisabled UserStatus = "disabled"
)

type CredentialStatus string

const (
	CredentialStatusActive    CredentialStatus = "active"
	CredentialStatusSuspended CredentialStatus = "suspended"
	CredentialStatusRevoked   CredentialStatus = "revoked"
)

type InstanceStatus string

const (
	InstanceStatusReady   InstanceStatus = "ready"
	InstanceStatusStopped InstanceStatus = "stopped"
)

type RunStatus string

const (
	RunStatusRunning   RunStatus = "running"
	RunStatusSucceeded RunStatus = "succeeded"
	// RunStatusPaused is a terminal run that stopped to wait for the person:
	// the task is not done, so it must not be read as succeeded. Statistics,
	// cleanup, long-job follow-up and clients all separate it from succeeded.
	RunStatusPaused      RunStatus = "paused"
	RunStatusFailed      RunStatus = "failed"
	RunStatusCancelled   RunStatus = "cancelled"
	RunStatusInterrupted RunStatus = "interrupted"
)

type MessageRole string

const (
	MessageRoleUser      MessageRole = "user"
	MessageRoleAssistant MessageRole = "assistant"
	MessageRoleSystem    MessageRole = "system"
)

type Principal struct {
	TenantID string   `json:"tenant_id"`
	UserID   string   `json:"user_id"`
	Roles    []string `json:"roles,omitempty"`
}

type TenantQuota struct {
	MaxInstances int `json:"max_instances,omitempty"`
	MaxSessions  int `json:"max_sessions,omitempty"`
	MaxMessages  int `json:"max_messages,omitempty"`
	MaxRuns      int `json:"max_runs,omitempty"`
}

type Tenant struct {
	ID                     string       `json:"id"`
	Name                   string       `json:"name"`
	Status                 TenantStatus `json:"status"`
	Quota                  TenantQuota  `json:"quota,omitempty"`
	DeleteProtected        bool         `json:"delete_protected,omitempty"`
	DeleteProtectionReason string       `json:"delete_protection_reason,omitempty"`
	CreatedAt              time.Time    `json:"created_at"`
	UpdatedAt              time.Time    `json:"updated_at"`
}

type User struct {
	ID                     string      `json:"id"`
	TenantID               string      `json:"tenant_id"`
	Name                   string      `json:"name"`
	Email                  string      `json:"email,omitempty"`
	Status                 UserStatus  `json:"status"`
	Quota                  TenantQuota `json:"quota,omitempty"`
	DeleteProtected        bool        `json:"delete_protected,omitempty"`
	DeleteProtectionReason string      `json:"delete_protection_reason,omitempty"`
	CreatedAt              time.Time   `json:"created_at"`
	UpdatedAt              time.Time   `json:"updated_at"`
}

type Credential struct {
	ID           string           `json:"id"`
	TenantID     string           `json:"tenant_id"`
	UserID       string           `json:"user_id"`
	Name         string           `json:"name"`
	APIKey       string           `json:"api_key,omitempty"`
	APISecret    string           `json:"api_secret,omitempty"`
	APIKeyPrefix string           `json:"api_key_prefix,omitempty"`
	APIKeyHash   string           `json:"api_key_hash,omitempty"`
	Status       CredentialStatus `json:"status"`
	ExpiresAt    *time.Time       `json:"expires_at,omitempty"`
	TokenVersion int              `json:"token_version,omitempty"`
	// SecretDigest is the scrypt digest of the API secret. The durable
	// backends rehydrate the state from the persisted snapshot before every
	// read, so the digest has to be part of that snapshot: dropping it turns
	// every /api/v1/auth/token exchange into a 401 once the state has been
	// reloaded. It is a salted scrypt hash, safe to store; sanitizeCredential
	// clears it on regular API responses and snapshot exports expose it only
	// with include_secrets.
	SecretDigest string    `json:"secret_digest,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type ParameterDefinition struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
	Secret      bool   `json:"secret,omitempty"`
	Type        string `json:"type"`
	Example     string `json:"example,omitempty"`
	// Runtime-neutral AppConfig metadata.  These fields let GUI and srv
	// consume the same ownership/visibility contract without maintaining
	// transport-local key lists.
	Scope           string `json:"scope,omitempty"`
	Mutable         bool   `json:"mutable,omitempty"`
	RestartRequired bool   `json:"restart_required,omitempty"`
	HeadlessSupport bool   `json:"headless_supported,omitempty"`
	UserWebVisible  bool   `json:"user_web_visible,omitempty"`
}

type UserConfig struct {
	TenantID  string            `json:"tenant_id"`
	UserID    string            `json:"user_id"`
	AppConfig corelib.AppConfig `json:"app_config"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type ConfigValidationIssue struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

type ConfigValidationResult struct {
	Valid  bool                    `json:"valid"`
	Issues []ConfigValidationIssue `json:"issues,omitempty"`
}

type ConfigTestResult struct {
	Success      bool                    `json:"success"`
	Message      string                  `json:"message,omitempty"`
	Error        string                  `json:"error,omitempty"`
	LatencyMs    int64                   `json:"latency_ms,omitempty"`
	Endpoint     string                  `json:"endpoint,omitempty"`
	ProviderName string                  `json:"provider_name,omitempty"`
	Model        string                  `json:"model,omitempty"`
	Protocol     string                  `json:"protocol,omitempty"`
	WireAPI      string                  `json:"wire_api,omitempty"`
	Validation   *ConfigValidationResult `json:"validation,omitempty"`
}

type InstanceReadiness struct {
	Ready        bool   `json:"ready"`
	Reason       string `json:"reason"`
	ConfigValid  bool   `json:"config_valid"`
	HasLLMConfig bool   `json:"has_llm_config"`
}

type Instance struct {
	ID               string                 `json:"id"`
	TenantID         string                 `json:"tenant_id"`
	UserID           string                 `json:"user_id"`
	Name             string                 `json:"name"`
	DataDir          string                 `json:"data_dir"`
	RuntimeDir       string                 `json:"runtime_dir"`
	Workspace        string                 `json:"workspace_dir"`
	Status           InstanceStatus         `json:"status"`
	Ready            bool                   `json:"ready"`
	ReadyReason      string                 `json:"ready_reason,omitempty"`
	Readiness        InstanceReadiness      `json:"readiness"`
	Description      string                 `json:"description,omitempty"`
	Metadata         map[string]string      `json:"metadata,omitempty"`
	ConfigValidation ConfigValidationResult `json:"config_validation"`
	CreatedAt        time.Time              `json:"created_at"`
	UpdatedAt        time.Time              `json:"updated_at"`
}

type InstanceBootstrap struct {
	InstanceID            string            `json:"instance_id"`
	TenantID              string            `json:"tenant_id"`
	UserID                string            `json:"user_id"`
	DataDir               string            `json:"data_dir"`
	RuntimeDir            string            `json:"runtime_dir"`
	WorkspaceDir          string            `json:"workspace_dir"`
	ConversationStorePath string            `json:"conversation_store_path"`
	ConfirmationStorePath string            `json:"confirmation_store_path"`
	Metadata              map[string]string `json:"metadata,omitempty"`
	GeneratedAt           time.Time         `json:"generated_at"`
}

type SessionPendingAsk struct {
	Question   string   `json:"question,omitempty"`
	InputType  string   `json:"input_type,omitempty"`
	SecretName string   `json:"secret_name,omitempty"`
	Options    []string `json:"options,omitempty"`
	// HandoffAnswers marks a handoff question whose answer set is known:
	// the person did the step on the computer, or the step is not theirs to
	// do. The task list turns it into two buttons.
	HandoffAnswers bool `json:"handoff_answers,omitempty"`
	// Requirement names how badly the bot needs this answer: required
	// (default), defaultable (a safe default exists and is applied after a
	// grace window), or optional (informational; the bot does not block).
	Requirement string `json:"requirement,omitempty"`
	// DefaultAnswer is the option the bot continues with when a defaultable
	// question is left unanswered. It is always one of Options.
	DefaultAnswer string `json:"default_answer,omitempty"`
	// AskedAt is when the question was put to the person.
	AskedAt time.Time `json:"asked_at,omitempty"`
	// DefaultApplyAt is when an unanswered defaultable question is applied.
	DefaultApplyAt time.Time `json:"default_apply_at,omitempty"`
}

type Session struct {
	ID             string             `json:"id"`
	TenantID       string             `json:"tenant_id"`
	UserID         string             `json:"user_id"`
	InstanceID     string             `json:"instance_id"`
	AgentID        string             `json:"agent_id"`
	Title          string             `json:"title,omitempty"`
	Metadata       map[string]string  `json:"metadata,omitempty"`
	Archived       bool               `json:"archived,omitempty"`
	ArchivedAt     *time.Time         `json:"archived_at,omitempty"`
	WaitingForUser bool               `json:"waiting_for_user,omitempty"`
	PendingAsk     *SessionPendingAsk `json:"pending_ask,omitempty"`
	LastMessageAt  *time.Time         `json:"last_message_at,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
}

type Message struct {
	ID          string                    `json:"id"`
	SessionID   string                    `json:"session_id"`
	TenantID    string                    `json:"tenant_id"`
	UserID      string                    `json:"user_id"`
	InstanceID  string                    `json:"instance_id"`
	Role        MessageRole               `json:"role"`
	InputType   string                    `json:"input_type,omitempty"`
	OutputType  string                    `json:"output_type,omitempty"`
	Content     string                    `json:"content"`
	Attachments []agent.MessageAttachment `json:"attachments,omitempty"`
	Metadata    map[string]string         `json:"metadata,omitempty"`
	CreatedAt   time.Time                 `json:"created_at"`
}

type Run struct {
	ID                 string            `json:"id"`
	TenantID           string            `json:"tenant_id"`
	UserID             string            `json:"user_id"`
	InstanceID         string            `json:"instance_id"`
	SessionID          string            `json:"session_id"`
	UserMessageID      string            `json:"user_message_id"`
	AssistantMessageID string            `json:"assistant_message_id,omitempty"`
	Status             RunStatus         `json:"status"`
	Error              string            `json:"error,omitempty"`
	ResponseSource     string            `json:"response_source,omitempty"`
	WaitingForUser     bool              `json:"waiting_for_user,omitempty"`
	Paused             bool              `json:"paused,omitempty"`
	DurationMs         int64             `json:"duration_ms,omitempty"`
	StartedAt          time.Time         `json:"started_at"`
	CompletedAt        *time.Time        `json:"completed_at,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
}

type AuditEvent struct {
	ID           string            `json:"id"`
	TenantID     string            `json:"tenant_id,omitempty"`
	UserID       string            `json:"user_id,omitempty"`
	ActorType    string            `json:"actor_type"`
	ActorTenant  string            `json:"actor_tenant_id,omitempty"`
	ActorUser    string            `json:"actor_user_id,omitempty"`
	Action       string            `json:"action"`
	ResourceType string            `json:"resource_type"`
	ResourceID   string            `json:"resource_id,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
}

type StructuredRecord struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenant_id"`
	UserID     string         `json:"user_id"`
	Collection string         `json:"collection"`
	Title      string         `json:"title,omitempty"`
	Tags       []string       `json:"tags,omitempty"`
	Data       map[string]any `json:"data"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

type ListStructuredRecordsInput struct {
	Collection string `json:"collection,omitempty"`
	Tag        string `json:"tag,omitempty"`
	Q          string `json:"q,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	Before     string `json:"before,omitempty"`
}

type CreateStructuredRecordInput struct {
	Collection string         `json:"collection,omitempty"`
	Title      string         `json:"title,omitempty"`
	Tags       []string       `json:"tags,omitempty"`
	Data       map[string]any `json:"data"`
}

type UpdateStructuredRecordInput struct {
	Title *string        `json:"title,omitempty"`
	Tags  []string       `json:"tags,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
}

type ListAuditEventsInput struct {
	TenantID     string     `json:"tenant_id,omitempty"`
	UserID       string     `json:"user_id,omitempty"`
	Action       string     `json:"action,omitempty"`
	ResourceType string     `json:"resource_type,omitempty"`
	ResourceID   string     `json:"resource_id,omitempty"`
	ActorType    string     `json:"actor_type,omitempty"`
	ActorTenant  string     `json:"actor_tenant_id,omitempty"`
	ActorUser    string     `json:"actor_user_id,omitempty"`
	Since        *time.Time `json:"since,omitempty"`
	Until        *time.Time `json:"until,omitempty"`
}

type ListSessionsInput struct {
	IncludeArchived bool `json:"include_archived,omitempty"`
}

type ListMessagesInput struct {
	Role  MessageRole `json:"role,omitempty"`
	Since *time.Time  `json:"since,omitempty"`
	Until *time.Time  `json:"until,omitempty"`
}

type IMAuditMessage struct {
	Message      Message           `json:"message"`
	SessionID    string            `json:"session_id"`
	SessionTitle string            `json:"session_title,omitempty"`
	InstanceID   string            `json:"instance_id"`
	InstanceName string            `json:"instance_name,omitempty"`
	Platform     string            `json:"platform,omitempty"`
	ContactID    string            `json:"contact_id,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
}

type IMAuditContact struct {
	Platform      string    `json:"platform"`
	ContactID     string    `json:"contact_id"`
	DisplayName   string    `json:"display_name,omitempty"`
	MessageCount  int       `json:"message_count"`
	LastMessageAt time.Time `json:"last_message_at"`
}

type IMAuditStats struct {
	Messages      int            `json:"messages"`
	Contacts      int            `json:"contacts"`
	Platforms     int            `json:"platforms"`
	ByPlatform    map[string]int `json:"by_platform"`
	LastMessageAt *time.Time     `json:"last_message_at,omitempty"`
}

type DeleteIMAuditMessagesOutput struct {
	Deleted int       `json:"deleted"`
	Before  time.Time `json:"before"`
}

type ListIMAuditMessagesInput struct {
	Platform string      `json:"platform,omitempty"`
	Contact  string      `json:"contact,omitempty"`
	Query    string      `json:"q,omitempty"`
	Role     MessageRole `json:"role,omitempty"`
	Since    *time.Time  `json:"since,omitempty"`
	Until    *time.Time  `json:"until,omitempty"`
}

type IMMessageMetadataInput struct {
	Platform  string            `json:"platform"`
	ContactID string            `json:"contact_id,omitempty"`
	MessageID string            `json:"message_id,omitempty"`
	UserName  string            `json:"user_name,omitempty"`
	Extra     map[string]string `json:"extra,omitempty"`
}

type ListRunsInput struct {
	Status         RunStatus `json:"status,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	ResponseSource string    `json:"response_source,omitempty"`
	WaitingForUser *bool     `json:"waiting_for_user,omitempty"`
}

type QuotaUsageItem struct {
	Limit     int  `json:"limit,omitempty"`
	Used      int  `json:"used"`
	Remaining *int `json:"remaining,omitempty"`
	Unlimited bool `json:"unlimited,omitempty"`
}

type QuotaUsageSnapshot struct {
	Instances QuotaUsageItem `json:"instances"`
	Sessions  QuotaUsageItem `json:"sessions"`
	Messages  QuotaUsageItem `json:"messages"`
	Runs      QuotaUsageItem `json:"runs"`
}

type UsageSummary struct {
	TenantID             string             `json:"tenant_id"`
	UserID               string             `json:"user_id"`
	DataDir              string             `json:"data_dir"`
	Quota                TenantQuota        `json:"quota,omitempty"`
	QuotaUsage           QuotaUsageSnapshot `json:"quota_usage"`
	Instances            int                `json:"instances"`
	ReadyInstances       int                `json:"ready_instances"`
	StoppedInstances     int                `json:"stopped_instances"`
	Sessions             int                `json:"sessions"`
	Messages             int                `json:"messages"`
	UserMessages         int                `json:"user_messages"`
	AssistantMessages    int                `json:"assistant_messages"`
	Runs                 int                `json:"runs"`
	RunsByStatus         map[RunStatus]int  `json:"runs_by_status"`
	Credentials          int                `json:"credentials"`
	ActiveCredentials    int                `json:"active_credentials"`
	SuspendedCredentials int                `json:"suspended_credentials"`
	RevokedCredentials   int                `json:"revoked_credentials"`
	ExpiredCredentials   int                `json:"expired_credentials"`
	ExpiringCredentials  int                `json:"expiring_credentials"`
	LastActivityAt       *time.Time         `json:"last_activity_at,omitempty"`
}

type TenantUserSummary struct {
	UserID               string             `json:"user_id"`
	Name                 string             `json:"name"`
	Email                string             `json:"email,omitempty"`
	Status               UserStatus         `json:"status"`
	DataDir              string             `json:"data_dir"`
	Quota                TenantQuota        `json:"quota,omitempty"`
	EffectiveQuota       TenantQuota        `json:"effective_quota,omitempty"`
	QuotaUsage           QuotaUsageSnapshot `json:"quota_usage"`
	Instances            int                `json:"instances"`
	ReadyInstances       int                `json:"ready_instances"`
	StoppedInstances     int                `json:"stopped_instances"`
	Sessions             int                `json:"sessions"`
	Messages             int                `json:"messages"`
	UserMessages         int                `json:"user_messages"`
	AssistantMessages    int                `json:"assistant_messages"`
	Runs                 int                `json:"runs"`
	RunsByStatus         map[RunStatus]int  `json:"runs_by_status"`
	Credentials          int                `json:"credentials"`
	ActiveCredentials    int                `json:"active_credentials"`
	SuspendedCredentials int                `json:"suspended_credentials"`
	RevokedCredentials   int                `json:"revoked_credentials"`
	ExpiredCredentials   int                `json:"expired_credentials"`
	ExpiringCredentials  int                `json:"expiring_credentials"`
	LastActivityAt       *time.Time         `json:"last_activity_at,omitempty"`
}

type TenantSummary struct {
	TenantID             string              `json:"tenant_id"`
	Name                 string              `json:"name"`
	Status               TenantStatus        `json:"status"`
	Quota                TenantQuota         `json:"quota,omitempty"`
	QuotaUsage           QuotaUsageSnapshot  `json:"quota_usage"`
	Users                int                 `json:"users"`
	ActiveUsers          int                 `json:"active_users"`
	DisabledUsers        int                 `json:"disabled_users"`
	Instances            int                 `json:"instances"`
	ReadyInstances       int                 `json:"ready_instances"`
	StoppedInstances     int                 `json:"stopped_instances"`
	Sessions             int                 `json:"sessions"`
	Messages             int                 `json:"messages"`
	UserMessages         int                 `json:"user_messages"`
	AssistantMessages    int                 `json:"assistant_messages"`
	Runs                 int                 `json:"runs"`
	RunsByStatus         map[RunStatus]int   `json:"runs_by_status"`
	Credentials          int                 `json:"credentials"`
	ActiveCredentials    int                 `json:"active_credentials"`
	SuspendedCredentials int                 `json:"suspended_credentials"`
	RevokedCredentials   int                 `json:"revoked_credentials"`
	ExpiredCredentials   int                 `json:"expired_credentials"`
	ExpiringCredentials  int                 `json:"expiring_credentials"`
	LastActivityAt       *time.Time          `json:"last_activity_at,omitempty"`
	UserSummaries        []TenantUserSummary `json:"user_summaries,omitempty"`
}

type AdminOverview struct {
	Tenants              int               `json:"tenants"`
	ActiveTenants        int               `json:"active_tenants"`
	DisabledTenants      int               `json:"disabled_tenants"`
	Users                int               `json:"users"`
	ActiveUsers          int               `json:"active_users"`
	DisabledUsers        int               `json:"disabled_users"`
	Credentials          int               `json:"credentials"`
	ActiveCredentials    int               `json:"active_credentials"`
	SuspendedCredentials int               `json:"suspended_credentials"`
	RevokedCredentials   int               `json:"revoked_credentials"`
	ExpiredCredentials   int               `json:"expired_credentials"`
	ExpiringCredentials  int               `json:"expiring_credentials"`
	Instances            int               `json:"instances"`
	ReadyInstances       int               `json:"ready_instances"`
	StoppedInstances     int               `json:"stopped_instances"`
	Sessions             int               `json:"sessions"`
	Messages             int               `json:"messages"`
	UserMessages         int               `json:"user_messages"`
	AssistantMessages    int               `json:"assistant_messages"`
	Runs                 int               `json:"runs"`
	RunsByStatus         map[RunStatus]int `json:"runs_by_status"`
	AuditEvents          int               `json:"audit_events"`
	Snapshots            int               `json:"snapshots"`
	SnapshotBytes        int64             `json:"snapshot_bytes"`
	LastActivityAt       *time.Time        `json:"last_activity_at,omitempty"`
	LastAuditAt          *time.Time        `json:"last_audit_at,omitempty"`
}

type AdminTrendPoint struct {
	BucketStart  time.Time         `json:"bucket_start"`
	Messages     int               `json:"messages"`
	Runs         int               `json:"runs"`
	RunsByStatus map[RunStatus]int `json:"runs_by_status,omitempty"`
	AuditEvents  int               `json:"audit_events"`
}

type AdminDashboard struct {
	Overview          AdminOverview     `json:"overview"`
	RecentAuditEvents []AuditEvent      `json:"recent_audit_events,omitempty"`
	Last24Hours       []AdminTrendPoint `json:"last_24_hours,omitempty"`
	Last7Days         []AdminTrendPoint `json:"last_7_days,omitempty"`
	GeneratedAt       time.Time         `json:"generated_at"`
}

type AdminInsightsInput struct {
	InactiveForDays int `json:"inactive_for_days,omitempty"`
	Limit           int `json:"limit,omitempty"`
}

type AdminTenantInsight struct {
	TenantID       string       `json:"tenant_id"`
	Name           string       `json:"name"`
	Status         TenantStatus `json:"status"`
	Users          int          `json:"users"`
	ActiveUsers    int          `json:"active_users"`
	Instances      int          `json:"instances"`
	Messages       int          `json:"messages"`
	Runs           int          `json:"runs"`
	ActivityScore  int          `json:"activity_score"`
	LastActivityAt *time.Time   `json:"last_activity_at,omitempty"`
}

type AdminInactiveUserInsight struct {
	TenantID       string     `json:"tenant_id"`
	UserID         string     `json:"user_id"`
	Name           string     `json:"name"`
	Email          string     `json:"email,omitempty"`
	Status         UserStatus `json:"status"`
	Instances      int        `json:"instances"`
	Messages       int        `json:"messages"`
	Runs           int        `json:"runs"`
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
	InactiveDays   int        `json:"inactive_days"`
	Reason         string     `json:"reason"`
}

type AdminQuotaPressureInsight struct {
	Scope          string     `json:"scope"`
	Metric         string     `json:"metric"`
	TenantID       string     `json:"tenant_id"`
	TenantName     string     `json:"tenant_name,omitempty"`
	UserID         string     `json:"user_id,omitempty"`
	UserName       string     `json:"user_name,omitempty"`
	Limit          int        `json:"limit"`
	Used           int        `json:"used"`
	Remaining      *int       `json:"remaining,omitempty"`
	PressureRatio  float64    `json:"pressure_ratio"`
	Status         string     `json:"status"`
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
}

type AdminInsights struct {
	GeneratedAt    time.Time                   `json:"generated_at"`
	InactiveCutoff time.Time                   `json:"inactive_cutoff"`
	TopTenants     []AdminTenantInsight        `json:"top_tenants,omitempty"`
	InactiveUsers  []AdminInactiveUserInsight  `json:"inactive_users,omitempty"`
	QuotaPressure  []AdminQuotaPressureInsight `json:"quota_pressure,omitempty"`
}

type DeleteBlocker struct {
	Kind       string `json:"kind"`
	TenantID   string `json:"tenant_id,omitempty"`
	UserID     string `json:"user_id,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	Reason     string `json:"reason"`
}

type TenantDeleteCheck struct {
	TenantID               string          `json:"tenant_id"`
	CanDelete              bool            `json:"can_delete"`
	DeleteProtected        bool            `json:"delete_protected,omitempty"`
	DeleteProtectionReason string          `json:"delete_protection_reason,omitempty"`
	Users                  int             `json:"users"`
	Credentials            int             `json:"credentials"`
	Instances              int             `json:"instances"`
	Sessions               int             `json:"sessions"`
	Messages               int             `json:"messages"`
	Runs                   int             `json:"runs"`
	Blockers               []DeleteBlocker `json:"blockers,omitempty"`
	GeneratedAt            time.Time       `json:"generated_at"`
}

type UserDeleteCheck struct {
	TenantID               string          `json:"tenant_id"`
	UserID                 string          `json:"user_id"`
	CanDelete              bool            `json:"can_delete"`
	DeleteProtected        bool            `json:"delete_protected,omitempty"`
	DeleteProtectionReason string          `json:"delete_protection_reason,omitempty"`
	Credentials            int             `json:"credentials"`
	Instances              int             `json:"instances"`
	Sessions               int             `json:"sessions"`
	Messages               int             `json:"messages"`
	Runs                   int             `json:"runs"`
	Blockers               []DeleteBlocker `json:"blockers,omitempty"`
	GeneratedAt            time.Time       `json:"generated_at"`
}

type TenantRetirePlan struct {
	DeleteCheck TenantDeleteCheck        `json:"delete_check"`
	Export      ExportServiceStateOutput `json:"export"`
	GeneratedAt time.Time                `json:"generated_at"`
}

type UserRetirePlan struct {
	DeleteCheck UserDeleteCheck          `json:"delete_check"`
	Export      ExportServiceStateOutput `json:"export"`
	GeneratedAt time.Time                `json:"generated_at"`
}

type AdminAlertItem struct {
	Kind            string     `json:"kind"`
	Severity        string     `json:"severity"`
	Title           string     `json:"title"`
	SuggestedAction string     `json:"suggested_action,omitempty"`
	TenantID        string     `json:"tenant_id,omitempty"`
	UserID          string     `json:"user_id,omitempty"`
	InstanceID      string     `json:"instance_id,omitempty"`
	SessionID       string     `json:"session_id,omitempty"`
	RunID           string     `json:"run_id,omitempty"`
	CredentialID    string     `json:"credential_id,omitempty"`
	OccurredAt      *time.Time `json:"occurred_at,omitempty"`
	Reason          string     `json:"reason,omitempty"`
}

type AdminAlertsInput struct {
	TenantID                   string     `json:"tenant_id,omitempty"`
	UserID                     string     `json:"user_id,omitempty"`
	Kind                       string     `json:"kind,omitempty"`
	Since                      *time.Time `json:"since,omitempty"`
	Limit                      int        `json:"limit,omitempty"`
	CredentialExpiryWindowDays int        `json:"credential_expiry_window_days,omitempty"`
}

type AdminAlerts struct {
	Items            []AdminAlertItem `json:"items,omitempty"`
	UnreadyInstances []Instance       `json:"unready_instances,omitempty"`
	WaitingRuns      []Run            `json:"waiting_runs,omitempty"`
	FailedRuns       []Run            `json:"failed_runs,omitempty"`
	CredentialAlerts []Credential     `json:"credential_alerts,omitempty"`
	GeneratedAt      time.Time        `json:"generated_at"`
}

type ExportServiceStateInput struct {
	TenantID        string `json:"tenant_id,omitempty"`
	UserID          string `json:"user_id,omitempty"`
	IncludeMessages bool   `json:"include_messages,omitempty"`
	IncludeRuns     bool   `json:"include_runs,omitempty"`
	IncludeAudit    bool   `json:"include_audit,omitempty"`
	IncludeSecrets  bool   `json:"include_secrets,omitempty"`
}

type ExportedCredential struct {
	ID           string           `json:"id"`
	TenantID     string           `json:"tenant_id"`
	UserID       string           `json:"user_id"`
	Name         string           `json:"name"`
	APIKey       string           `json:"api_key,omitempty"`
	APIKeyPrefix string           `json:"api_key_prefix,omitempty"`
	APIKeyHash   string           `json:"api_key_hash,omitempty"`
	Status       CredentialStatus `json:"status"`
	ExpiresAt    *time.Time       `json:"expires_at,omitempty"`
	TokenVersion int              `json:"token_version,omitempty"`
	SecretDigest string           `json:"secret_digest,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

type ExportedSession struct {
	Session  Session   `json:"session"`
	Messages []Message `json:"messages,omitempty"`
}

type ExportedInstance struct {
	Instance Instance          `json:"instance"`
	Sessions []ExportedSession `json:"sessions,omitempty"`
	Runs     []Run             `json:"runs,omitempty"`
}

type ExportedUser struct {
	User        User                 `json:"user"`
	Config      *UserConfig          `json:"config,omitempty"`
	Credentials []ExportedCredential `json:"credentials,omitempty"`
	Instances   []ExportedInstance   `json:"instances,omitempty"`
}

type ExportServiceStateOutput struct {
	Scope           string         `json:"scope"`
	TenantID        string         `json:"tenant_id,omitempty"`
	UserID          string         `json:"user_id,omitempty"`
	IncludeMessages bool           `json:"include_messages"`
	IncludeRuns     bool           `json:"include_runs"`
	IncludeAudit    bool           `json:"include_audit"`
	IncludeSecrets  bool           `json:"include_secrets"`
	Tenants         []Tenant       `json:"tenants,omitempty"`
	Users           []ExportedUser `json:"users,omitempty"`
	AuditEvents     []AuditEvent   `json:"audit_events,omitempty"`
	ExportedAt      time.Time      `json:"exported_at"`
}

type CreateServiceSnapshotInput struct {
	Name            string `json:"name,omitempty"`
	TenantID        string `json:"tenant_id,omitempty"`
	UserID          string `json:"user_id,omitempty"`
	IncludeMessages *bool  `json:"include_messages,omitempty"`
	IncludeRuns     *bool  `json:"include_runs,omitempty"`
	IncludeAudit    *bool  `json:"include_audit,omitempty"`
	IncludeSecrets  *bool  `json:"include_secrets,omitempty"`
}

type ListServiceSnapshotsInput struct {
	TenantID string     `json:"tenant_id,omitempty"`
	UserID   string     `json:"user_id,omitempty"`
	Scope    string     `json:"scope,omitempty"`
	Name     string     `json:"name,omitempty"`
	Since    *time.Time `json:"since,omitempty"`
	Until    *time.Time `json:"until,omitempty"`
}

type ServiceSnapshot struct {
	ID              string    `json:"id"`
	Name            string    `json:"name,omitempty"`
	Scope           string    `json:"scope"`
	TenantID        string    `json:"tenant_id,omitempty"`
	UserID          string    `json:"user_id,omitempty"`
	Path            string    `json:"path,omitempty"`
	SizeBytes       int64     `json:"size_bytes"`
	IncludeMessages bool      `json:"include_messages"`
	IncludeRuns     bool      `json:"include_runs"`
	IncludeAudit    bool      `json:"include_audit"`
	IncludeSecrets  bool      `json:"include_secrets"`
	CreatedAt       time.Time `json:"created_at"`
}

type ServiceSnapshotEnvelope struct {
	Snapshot ServiceSnapshot          `json:"snapshot"`
	Data     ExportServiceStateOutput `json:"data"`
}

type PruneServiceSnapshotsInput struct {
	TenantID   string     `json:"tenant_id,omitempty"`
	UserID     string     `json:"user_id,omitempty"`
	OlderThan  *time.Time `json:"older_than,omitempty"`
	KeepLatest int        `json:"keep_latest,omitempty"`
	DryRun     bool       `json:"dry_run,omitempty"`
}

type PruneServiceSnapshotsOutput struct {
	TenantID      string            `json:"tenant_id,omitempty"`
	UserID        string            `json:"user_id,omitempty"`
	OlderThan     *time.Time        `json:"older_than,omitempty"`
	KeepLatest    int               `json:"keep_latest,omitempty"`
	DryRun        bool              `json:"dry_run"`
	Matched       int               `json:"matched"`
	Deleted       int               `json:"deleted"`
	FreedBytes    int64             `json:"freed_bytes"`
	KeptSnapshots []ServiceSnapshot `json:"kept_snapshots,omitempty"`
	Snapshots     []ServiceSnapshot `json:"snapshots,omitempty"`
	GeneratedAt   time.Time         `json:"generated_at"`
}

type RestoreServiceSnapshotInput struct {
	Overwrite bool `json:"overwrite,omitempty"`
	DryRun    bool `json:"dry_run,omitempty"`
}

type RestoreServiceSnapshotOutput struct {
	Snapshot ServiceSnapshot          `json:"snapshot"`
	Import   ImportServiceStateOutput `json:"import"`
}

type ImportServiceStateRequest struct {
	Data      ExportServiceStateOutput `json:"data"`
	Overwrite bool                     `json:"overwrite,omitempty"`
	DryRun    bool                     `json:"dry_run,omitempty"`
}

type ImportPlanItem struct {
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	Action       string `json:"action"`
	Message      string `json:"message,omitempty"`
}

type ImportServiceStateOutput struct {
	Scope       string           `json:"scope"`
	TenantID    string           `json:"tenant_id,omitempty"`
	UserID      string           `json:"user_id,omitempty"`
	Overwrite   bool             `json:"overwrite"`
	DryRun      bool             `json:"dry_run"`
	Tenants     int              `json:"tenants"`
	Users       int              `json:"users"`
	Credentials int              `json:"credentials"`
	Instances   int              `json:"instances"`
	Sessions    int              `json:"sessions"`
	Messages    int              `json:"messages"`
	Runs        int              `json:"runs"`
	AuditEvents int              `json:"audit_events"`
	Conflicts   []string         `json:"conflicts,omitempty"`
	Warnings    []string         `json:"warnings,omitempty"`
	Plan        []ImportPlanItem `json:"plan,omitempty"`
	ImportedAt  time.Time        `json:"imported_at"`
}

type InstanceSummary struct {
	InstanceID        string            `json:"instance_id"`
	TenantID          string            `json:"tenant_id"`
	UserID            string            `json:"user_id"`
	Status            InstanceStatus    `json:"status"`
	Ready             bool              `json:"ready"`
	ReadyReason       string            `json:"ready_reason,omitempty"`
	Sessions          int               `json:"sessions"`
	ArchivedSessions  int               `json:"archived_sessions"`
	WaitingSessions   int               `json:"waiting_sessions"`
	Messages          int               `json:"messages"`
	UserMessages      int               `json:"user_messages"`
	AssistantMessages int               `json:"assistant_messages"`
	Runs              int               `json:"runs"`
	WaitingRuns       int               `json:"waiting_runs"`
	RunsByStatus      map[RunStatus]int `json:"runs_by_status"`
	// TotalDurationMs is the cumulative busy wall time of every run on this
	// instance; a still-running turn is charged its elapsed time. Deleting a
	// session deletes its runs, so the figure is "within observable history".
	TotalDurationMs int64      `json:"total_duration_ms"`
	LastActivityAt  *time.Time `json:"last_activity_at,omitempty"`
}

type CreateTenantInput struct {
	Name                   string `json:"name"`
	DeleteProtected        bool   `json:"delete_protected,omitempty"`
	DeleteProtectionReason string `json:"delete_protection_reason,omitempty"`
}

type ListTenantsInput struct {
	Status TenantStatus `json:"status,omitempty"`
	Name   string       `json:"name,omitempty"`
}

type ListUsersAdminInput struct {
	Status UserStatus `json:"status,omitempty"`
	Name   string     `json:"name,omitempty"`
	Email  string     `json:"email,omitempty"`
}

type ListAllUsersAdminInput struct {
	TenantID string     `json:"tenant_id,omitempty"`
	Status   UserStatus `json:"status,omitempty"`
	Name     string     `json:"name,omitempty"`
	Email    string     `json:"email,omitempty"`
}

type CreateUserInput struct {
	TenantID               string `json:"tenant_id"`
	Name                   string `json:"name"`
	Email                  string `json:"email,omitempty"`
	DeleteProtected        bool   `json:"delete_protected,omitempty"`
	DeleteProtectionReason string `json:"delete_protection_reason,omitempty"`
}

type UpdateTenantInput struct {
	Name                   *string       `json:"name,omitempty"`
	Status                 *TenantStatus `json:"status,omitempty"`
	DeleteProtected        *bool         `json:"delete_protected,omitempty"`
	DeleteProtectionReason *string       `json:"delete_protection_reason,omitempty"`
	MaxInstances           *int          `json:"max_instances,omitempty"`
	MaxSessions            *int          `json:"max_sessions,omitempty"`
	MaxMessages            *int          `json:"max_messages,omitempty"`
	MaxRuns                *int          `json:"max_runs,omitempty"`
}

type UpdateUserInput struct {
	Name                   *string     `json:"name,omitempty"`
	Email                  *string     `json:"email,omitempty"`
	Status                 *UserStatus `json:"status,omitempty"`
	DeleteProtected        *bool       `json:"delete_protected,omitempty"`
	DeleteProtectionReason *string     `json:"delete_protection_reason,omitempty"`
	MaxInstances           *int        `json:"max_instances,omitempty"`
	MaxSessions            *int        `json:"max_sessions,omitempty"`
	MaxMessages            *int        `json:"max_messages,omitempty"`
	MaxRuns                *int        `json:"max_runs,omitempty"`
}

type CreateCredentialInput struct {
	TenantID  string     `json:"tenant_id"`
	UserID    string     `json:"user_id"`
	Name      string     `json:"name"`
	APIKey    string     `json:"api_key,omitempty"`
	APISecret string     `json:"api_secret,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type UpdateCredentialInput struct {
	Name           *string           `json:"name,omitempty"`
	Status         *CredentialStatus `json:"status,omitempty"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
	ClearExpiresAt bool              `json:"clear_expires_at,omitempty"`
}

type RotateCredentialSecretInput struct {
	APISecret string `json:"api_secret,omitempty"`
}

type RotateCredentialKeyInput struct {
	APIKey string `json:"api_key,omitempty"`
}

type IssueTokenInput struct {
	APIKey    string `json:"api_key,omitempty"`
	APISecret string `json:"api_secret,omitempty"`
}

type IssueTokenOutput struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
	Principal   Principal `json:"principal"`
}

type CreateInstanceInput struct {
	Name               string            `json:"name"`
	Description        string            `json:"description,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	AllowInvalidConfig bool              `json:"allow_invalid_config,omitempty"`
}

type UpdateInstanceInput struct {
	Name        *string           `json:"name,omitempty"`
	Description *string           `json:"description,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

type CreateSessionInput struct {
	AgentID  string            `json:"agent_id"`
	Title    string            `json:"title,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

type UpdateSessionInput struct {
	Title    *string           `json:"title,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

type PostMessageInput struct {
	Content            string                    `json:"content"`
	InputType          string                    `json:"input_type,omitempty"`
	Attachments        []agent.MessageAttachment `json:"attachments,omitempty"`
	Metadata           map[string]string         `json:"metadata,omitempty"`
	ClientCapabilities *agent.ClientCapabilities `json:"client_capabilities,omitempty"`
	// ClientMessageID is the caller's per-turn idempotency key, accepted at
	// the same JSON position as SendMessageInput.ClientMessageID. Both message
	// endpoints must name this field identically: a caller that posts the key
	// top-level to this input used to have it dropped by the decoder, so a
	// retried turn started a second run while believing itself protected.
	// Service folds it into metadata["client_message_id"], which is the one
	// position the idempotency gate reads.
	ClientMessageID string `json:"client_message_id,omitempty"`
	// ContinuationHandle is an opaque server-issued task selector from a prior
	// response. It is not a RootTaskID and cannot select a task on its own:
	// Service consumes and validates it against the authenticated principal,
	// trusted session and current route lineage before building ExecuteRequest.
	ContinuationHandle string `json:"continuation_handle,omitempty"`
	// RefineTask is an explicit UI/API action paired with ContinuationHandle.
	// Service derives and issues the server-only amendment command from this
	// turn's text; callers never submit a command ID, digest, root, or revision.
	RefineTask bool `json:"refine_task,omitempty"`
	// OnToken, if set, receives streaming text deltas during execution (not serialized).
	OnToken func(string) `json:"-"`
	// OnReasoning receives private reasoning-lane deltas with the U+0001
	// marker already removed. It is not part of the visible answer.
	OnReasoning func(string) `json:"-"`
	// OnToolCall and OnToolResult report tool progress for live chat status.
	// They are host callbacks and are not serialized.
	OnToolCall   func(name string)         `json:"-"`
	OnToolResult func(name, result string) `json:"-"`
	// DatabaseApproval is injected by a trusted host after its approval flow;
	// HTTP/JSON clients and model output cannot populate this field. It is
	// copied into ExecuteRequest and then converted to a request context by the
	// shared CoreAgentExecutor.
	DatabaseApproval *database.ApprovalContext `json:"-"`
	// onRunCreated is an internal admission hook used by PostMessageAsync. It
	// is deliberately unexported so transport callers cannot inject lifecycle
	// callbacks through JSON or bypass Service-owned run creation.
	onRunCreated func(Run) `json:"-"`
	// asyncAdmission releases the client-message idempotency gate immediately
	// after the durable run is admitted. Synchronous callers retain the gate
	// through execution for historical behavior.
	asyncAdmission bool `json:"-"`
	// PrepareExecution and FinishExecution run on the detached execution
	// context, around PostMessage. JSON clients cannot set them. The desktop
	// message path uses them to hold the desktop and keep the screenshot for
	// the whole run, after the HTTP request that admitted it has returned.
	PrepareExecution func(context.Context) context.Context        `json:"-"`
	FinishExecution  func(context.Context, *Run, *Message, error) `json:"-"`
	// ExecutionOwner reports whether this call admitted the run. The caller
	// allocates the bool, still false, before PostMessage. It becomes true
	// only after durable admission. A nil pointer means the caller treats
	// this call as the owner. An idempotent replay leaves it false so that
	// call does not consume the desktop handoff or publish a result.
	ExecutionOwner *bool `json:"-"`
	// resumeRun continues this interrupted run instead of admitting another.
	// Startup resume sets it. Transport JSON cannot.
	resumeRun *Run `json:"-"`
}

type SendMessageInput struct {
	SessionID          string                    `json:"session_id,omitempty"`
	AgentID            string                    `json:"agent_id,omitempty"`
	Title              string                    `json:"title,omitempty"`
	Content            string                    `json:"content"`
	InputType          string                    `json:"input_type,omitempty"`
	Attachments        []agent.MessageAttachment `json:"attachments,omitempty"`
	Metadata           map[string]string         `json:"metadata,omitempty"`
	SessionMetadata    map[string]string         `json:"session_metadata,omitempty"`
	ClientSessionKey   string                    `json:"client_session_key,omitempty"`
	ClientMessageID    string                    `json:"client_message_id,omitempty"`
	ClientCapabilities *agent.ClientCapabilities `json:"client_capabilities,omitempty"`
	// ContinuationHandle is the opaque, server-issued selector for explicitly
	// continuing the current governed task in SessionID. SendMessage forwards it
	// unchanged to PostMessage; Service performs the authoritative consumption.
	ContinuationHandle string `json:"continuation_handle,omitempty"`
	RefineTask         bool   `json:"refine_task,omitempty"`
	// MoAPreset optionally selects a multi-model council preset for this message
	// (also accepted as metadata["moa_preset"]).
	MoAPreset string `json:"moa_preset,omitempty"`
	// OnToken, if set, receives streaming text deltas during execution (not serialized).
	OnToken func(string) `json:"-"`
	// OnReasoning receives private reasoning-lane deltas with the U+0001
	// marker already removed. It is not part of the visible answer.
	OnReasoning func(string) `json:"-"`
	// OnToolCall and OnToolResult report tool progress for live chat status.
	OnToolCall   func(name string)         `json:"-"`
	OnToolResult func(name, result string) `json:"-"`
	// DatabaseApproval is host-only and is forwarded to PostMessage. Wire
	// clients/model output cannot provide an approval token through this type.
	DatabaseApproval *database.ApprovalContext `json:"-"`
	// PrepareExecution and FinishExecution are forwarded to PostMessageAsync.
	// They run on the detached execution context. Wire clients cannot set them.
	PrepareExecution func(context.Context) context.Context        `json:"-"`
	FinishExecution  func(context.Context, *Run, *Message, error) `json:"-"`
	// ExecutionOwner is forwarded to PostMessage. See PostMessageInput.
	ExecutionOwner *bool `json:"-"`
}

type AgentToolCapability struct {
	Name           string                 `json:"name"`
	Description    string                 `json:"description,omitempty"`
	Enabled        bool                   `json:"enabled"`
	DisabledReason string                 `json:"disabled_reason,omitempty"`
	Parameters     map[string]interface{} `json:"parameters,omitempty"`
}

type AgentCapabilities struct {
	Executor          string                `json:"executor"`
	SupportsSessions  bool                  `json:"supports_sessions"`
	SupportsAskUser   bool                  `json:"supports_ask_user"`
	SupportsSSH       bool                  `json:"supports_ssh"`
	SupportsLocalBash bool                  `json:"supports_local_bash"`
	Tools             []AgentToolCapability `json:"tools,omitempty"`
	Metadata          map[string]string     `json:"metadata,omitempty"`
	// SurfaceDigest is carried on the legacy endpoint as an additive parity
	// signal. New clients should prefer CapabilitySnapshot directly, but older
	// GUI/TUI clients can still detect a shared Runtime surface change without
	// depending on the translated tool list ordering.
	SurfaceDigest string `json:"surface_digest,omitempty"`
}

// RuntimeToolInvoker is supplied only by the shared Runtime adapter. It is
// intentionally request-scoped so a module cannot retain tenant/session state
// across turns.
type RuntimeToolInvoker interface {
	InvokeRuntimeTool(context.Context, string, map[string]any) (string, bool, error)
}

type ExecuteRequest struct {
	Principal Principal
	Tenant    Tenant
	User      User
	Instance  Instance
	Session   Session
	Message   Message
	// RawUserContent is the exact user text admitted by the service before
	// host control-plane wrapping (for example a pending ask-user hint). It is
	// host-only: approval rails such as checkout confirmation must read the
	// person's words, never prompt text generated by the assistant.
	RawUserContent string `json:"-"`
	// ResolvedUserContent is the host-canonical form of the person's answer:
	// for a structured ask-user choice, a button token such as "1" or "A" is
	// resolved to the exact option label before control-plane rails read it.
	// It is still the person's admitted answer; the mapping comes only from
	// the pending ask stored by the host, never from model or page text.
	ResolvedUserContent string `json:"-"`
	History             []Message
	DataDir             string
	Config              corelib.AppConfig
	ClientCapabilities  *agent.ClientCapabilities
	// Host carries the transport-neutral GUI/headless capability surface. It is
	// intentionally excluded from JSON; only the authenticated composition root
	// may inject it.
	Host agentruntime.HostCapabilities `json:"-"`
	// RuntimePrompt and RuntimeTools are populated by the shared Runtime
	// module registry immediately before the legacy executor is invoked. They
	// keep module contributions transport-neutral while allowing the existing
	// CoreAgentExecutor to consume them during the migration.
	RuntimePrompt          string                        `json:"-"`
	RuntimeTools           []agentruntime.ToolDefinition `json:"-"`
	RuntimeExecutableTools []agentruntime.ToolDefinition `json:"-"`
	RuntimeToolInvoker     RuntimeToolInvoker            `json:"-"`

	// TaskRelation is a host-only continuation decision. It is deliberately
	// excluded from transport JSON: request text, a client tool, or a model must
	// not be able to select an existing RootTaskID. The authenticated service
	// ingress may attach a previously verified handle before Execute.
	TaskRelation *TaskRelationDecision `json:"-"`

	// RunID names the admitted run this turn belongs to. Like TaskRelation it is
	// excluded from transport JSON: request text, a client tool, or a model must
	// not be able to select another principal's run. Only the authenticated
	// service ingress sets it, from the run it created at admission.
	//
	// Hosts use it to scope per-run state (for example mid-run supplementary
	// instructions) to exactly one run. Nothing here is derived from the
	// session: a session may have several runs live at once, so guessing the
	// run from the session would deliver one turn's content into another run.
	RunID string `json:"-"`

	// DatabaseApproval is a host-only, request-scoped approval envelope. The
	// model and wire JSON can never provide this field; the executor copies it
	// into context immediately before invoking shared database tooling. The
	// opaque token must not be persisted, logged, or returned to the model.
	DatabaseApproval *database.ApprovalContext `json:"-"`

	// ToolPolicy optionally constrains tool exposure and execution for this
	// request. Empty means unrestricted beyond the executor's normal
	// deployment-level capability checks.
	ToolPolicy v2.ToolFilterPolicy

	// MutationScope optionally constrains what state this request may mutate.
	// When empty, legacy policy-only defaults are used.
	MutationScope v2.MutationScope

	// OpsApprovedCommands is the optional command manifest approved by an ops
	// risk-policy gate. When present in ops_controlled mode, bash/ssh execution
	// must match this manifest exactly.
	OpsApprovedCommands []v2.OpsApprovedCommand

	// OnToken, if set, is called with each streaming text delta during the agent
	// loop. Used by maclawsrv to send progressive stream_chunk messages via SSE.
	// This is per-request (not shared across concurrent requests).
	OnToken func(delta string) `json:"-"`

	// OnReasoning receives private reasoning-lane text with the U+0001 marker
	// already removed. Callers that show 思考过程 use it. It must not be folded
	// into the visible answer or counted as the first answer token.
	OnReasoning func(delta string) `json:"-"`

	// OnToolCall is invoked before a tool runs (optional UI/SSE progress).
	OnToolCall func(name string)
	// OnToolResult is invoked after a tool finishes (optional UI/SSE progress).
	// result may be truncated by the caller for display.
	OnToolResult func(name, result string)

	// MoAPreset optionally arms multi-model council for this request only
	// (Phase 6). Empty uses default_preset when metadata/session also empty and
	// allow_auto matches; explicit value selects a named AppConfig.moa preset.
	// Also accepted via Message.Metadata["moa_preset"].
	MoAPreset string
}

func cloneDatabaseApproval(in *database.ApprovalContext) *database.ApprovalContext {
	if in == nil {
		return nil
	}
	copy := *in
	return &copy
}

type ExecuteResult struct {
	Content    string            `json:"content"`
	OutputType string            `json:"output_type,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

type Executor interface {
	Execute(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error)
}

type CapabilityDescriber interface {
	DescribeCapabilities(ctx context.Context, req ExecuteRequest) (*AgentCapabilities, error)
}
