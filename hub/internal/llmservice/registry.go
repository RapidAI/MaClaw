package llmservice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const RegistryKey = "llm_service_registry"

const (
	DefaultModelServiceGroupID   = "default"
	DefaultModelServiceGroupName = "Default (No Model Access)"
	// DefaultModelServiceGroupDesc is rewritten on every Normalize (the group
	// is read-only), so it is also the canonical stored value.
	// hub/web/admin/builtin-group-names.js localizes it at render time and its
	// sync test pins the spelling against this constant.
	DefaultModelServiceGroupDesc = "Built-in fallback group with no model permissions."
	DefaultTokensPerCredit       = 10000
	DefaultNewUserCredits        = 1000
	CardCodeLength               = 20

	// New-user benefits are intentionally mutually exclusive. Keep Credits as
	// the compatibility default so existing tenants retain their current
	// registration behaviour after upgrading.
	NewUserBenefitModeCredits   = "credits"
	NewUserBenefitModeLimitCard = "limit_card"

	AccessPolicyFree          = "free"
	AccessPolicyGrantRequired = "grant_required"
)

const cardCodeAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// The grants, the billing reservations and the settlement ledger are stored
// as rows, so their types live in the store package. The aliases keep every
// existing call site unchanged.
type (
	CreditPeriodLimits = store.CreditPeriodLimits
	CreditPeriodUsage  = store.CreditPeriodUsage
	CreditUsageEvent   = store.CreditUsageEvent
	GrantUsageWindow   = store.GrantUsageWindow
	Grant              = store.Grant
	BillingReservation = store.BillingReservation
	BillingLedgerEntry = store.BillingLedgerEntry
)

type SystemSettingsRepository interface {
	Set(ctx context.Context, key, valueJSON string) error
	Get(ctx context.Context, key string) (string, error)
}

type Registry struct {
	ModelServiceGroups    []ModelServiceGroup `json:"model_service_groups"`
	GlobalServiceGroupIDs []string            `json:"global_service_group_ids,omitempty"`
	GroupBindings         []GroupBinding      `json:"group_bindings,omitempty"`
	UserBindings          []UserBinding       `json:"user_bindings,omitempty"`
	Cards                 []RechargeCard      `json:"cards,omitempty"`
	Grants                []Grant             `json:"grants,omitempty"`
	// UserBillingTimezones is the authoritative, account-scoped IANA timezone
	// used for calendar quota windows. It is intentionally separate from grants:
	// a later top-up must inherit the same account policy rather than reset it.
	UserBillingTimezones        map[string]string `json:"user_billing_timezones,omitempty"`
	SystemDefaultServiceGroupID string            `json:"system_default_service_group_id,omitempty"`
	DefaultNewUserServiceGroups []string          `json:"default_new_user_service_groups,omitempty"`
	DefaultNewUserDurationDays  int               `json:"default_new_user_duration_days,omitempty"`
	DefaultNewUserCredits       float64           `json:"default_new_user_credits,omitempty"`
	DefaultNewUserBenefitMode   string            `json:"default_new_user_benefit_mode"`
	// DefaultNewUserLimitCard is a separate, unmetered entitlement for new
	// users. Unlike DefaultNewUserCredits, it grants access to a configured
	// model service group (free or grant-required) and constrains consumption
	// only through period limits.
	DefaultNewUserLimitCard NewUserLimitCard `json:"default_new_user_limit_card,omitempty"`
	ResetVouchers           []ResetVoucher   `json:"reset_vouchers,omitempty"`
	TokensPerCredit         int              `json:"tokens_per_credit,omitempty"`
	// BillingLedger is append-only request settlement evidence. Keeping it in
	// the same settings document as grants makes the debit and the idempotency
	// record durable in one write until the SQL ledger migration replaces it.
	BillingLedger []BillingLedgerEntry `json:"billing_ledger,omitempty"`
	// BillingReservations are short-lived, request-scoped holds. They live next
	// to grants so admission, settlement, and recovery use one durable balance
	// authority while the SQL ledger remains an audit mirror.
	BillingReservations []BillingReservation `json:"billing_reservations,omitempty"`
	// DefaultModelRoles is the tenant pin for the three desktop loop roles.
	// Empty fields are not pins: status resolution fills them from the single
	// configured model, or from auto when the catalog has more than one.
	DefaultModelRoles ModelRoles `json:"default_model_roles,omitempty"`

	// ledgerLookup resolves a settlement entry of the ledger that lives in
	// its own table.
	//
	// The registry keeps the ledger it was loaded with. A registry that was
	// loaded without the ledger (the read-only loader) carries this lookup
	// instead, so the idempotency check still sees the entries that are
	// already settled.
	ledgerLookup func(requestID string) (BillingLedgerEntry, bool)
}

// ResetVoucher is a one-time entitlement that clears the holder's current
// five-hour and daily limit-card usage. It is intentionally separate from
// credits and never contributes to billing balances.
type ResetVoucher struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id,omitempty"`
	Email      string     `json:"email"`
	IssuedAt   time.Time  `json:"issued_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RedeemedAt *time.Time `json:"redeemed_at,omitempty"`
}

const (
	// BillingReservationUsageUnresolved marks a settled-impossible reservation:
	// the request was sent upstream but no usage fact ever came back (design §8
	// requires keeping this state rather than guessing a cache-discounted
	// settlement).
	BillingReservationUsageUnresolved = "usage_unresolved"
	// SentLocalBillingReservationMaxAge bounds how long a sent non-official
	// reservation may hold Credits without a settlement. Official reservations
	// are excluded: they keep waiting for HubCenter's authenticated
	// reconciliation, which can still prove the real usage later.
	SentLocalBillingReservationMaxAge = 30 * time.Minute
	// BillingReservationTerminalRetention bounds how long a terminal
	// (usage_unresolved) reservation row is kept as audit evidence before
	// pruning drops it, keeping the registry JSON bounded.
	BillingReservationTerminalRetention = 30 * 24 * time.Hour
)

// NewUserLimitCard describes the rate-limited welcome entitlement. A zero
// DurationDays means the card never expires; zero period limits mean that
// particular window is not limited.
type NewUserLimitCard struct {
	ServiceGroupIDs []string           `json:"service_group_ids,omitempty"`
	DurationDays    int                `json:"duration_days,omitempty"`
	PeriodLimits    CreditPeriodLimits `json:"period_limits,omitempty"`
}

type ModelServiceGroup struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	AccessPolicy string `json:"access_policy,omitempty"`
	// BillingGroupMultiplier is the user-facing price multiplier for this
	// service group. It is deliberately distinct from provider/model dispatch
	// multipliers, which are only used for route selection.
	BillingGroupMultiplier float64                 `json:"billing_group_multiplier,omitempty"`
	Kind                   string                  `json:"kind,omitempty"`
	QualityFloor           string                  `json:"quality_floor,omitempty"`
	ExposedModels          []string                `json:"exposed_models,omitempty"`
	Routes                 []llmpool.WorkloadRoute `json:"routes,omitempty"`
	Models                 []ModelServiceModel     `json:"models,omitempty"`
}

type ModelServiceModel struct {
	Name              string                       `json:"name"`
	Description       string                       `json:"description,omitempty"`
	ProviderIDs       []string                     `json:"provider_ids,omitempty"`
	ProviderConfigs   []ModelServiceProviderConfig `json:"provider_configs,omitempty"`
	CapabilityTags    []string                     `json:"capability_tags,omitempty"`
	Priority          int                          `json:"priority,omitempty"`
	ResolutionTier    int                          `json:"resolution_tier,omitempty"`
	CreditMultiplier  float64                      `json:"credit_multiplier,omitempty"`
	BillingMultiplier float64                      `json:"billing_multiplier,omitempty"`
}

type ModelServiceProviderConfig struct {
	ProviderID           string               `json:"provider_id"`
	Model                string               `json:"model,omitempty"`
	BillingMode          string               `json:"billing_mode,omitempty"`
	CapabilityTags       []string             `json:"capability_tags,omitempty"`
	Priority             int                  `json:"priority,omitempty"`
	ResolutionTier       int                  `json:"resolution_tier,omitempty"`
	CreditMultiplier     float64              `json:"credit_multiplier,omitempty"`
	TokenPricingOverride bool                 `json:"token_pricing_override,omitempty"`
	TokenPricing         llmpool.TokenPricing `json:"token_pricing,omitempty"`
}

type GroupBinding struct {
	GroupID         string   `json:"group_id"`
	ServiceGroupIDs []string `json:"service_group_ids,omitempty"`
}

type UserBinding struct {
	UserID          string     `json:"user_id,omitempty"`
	Email           string     `json:"email"`
	ServiceGroupIDs []string   `json:"service_group_ids,omitempty"`
	ModelRoles      ModelRoles `json:"model_roles,omitempty"`
}

type RechargeCard struct {
	ID               string             `json:"id"`
	CodeHash         string             `json:"code_hash,omitempty"`
	EncryptedCode    string             `json:"encrypted_code,omitempty"`
	Label            string             `json:"label,omitempty"`
	ServiceGroupIDs  []string           `json:"service_group_ids,omitempty"`
	DurationDays     int                `json:"duration_days"`
	Credits          float64            `json:"credits,omitempty"`
	PeriodLimits     CreditPeriodLimits `json:"period_limits,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	RedeemedByUserID string             `json:"redeemed_by_user_id,omitempty"`
	RedeemedByEmail  string             `json:"redeemed_by_email,omitempty"`
	RedeemedAt       *time.Time         `json:"redeemed_at,omitempty"`
}

// PlainCode returns the decrypted card code, or empty string if unavailable
// (legacy cards created before encrypted storage was added).
func (c RechargeCard) PlainCode() string {
	return DecryptCardCode(c.EncryptedCode)
}

type AuthorizedModel struct {
	Name                          string                          `json:"name"`
	Kind                          string                          `json:"kind,omitempty"`
	HiddenFromCatalog             bool                            `json:"hidden_from_catalog,omitempty"`
	ChargedServiceGroupIDs        []string                        `json:"charged_service_group_ids,omitempty"`
	ProviderIDs                   []string                        `json:"provider_ids,omitempty"`
	ServiceGroupIDs               []string                        `json:"service_group_ids,omitempty"`
	CapabilityTags                []string                        `json:"capability_tags,omitempty"`
	Priority                      int                             `json:"priority,omitempty"`
	ResolutionTier                int                             `json:"resolution_tier,omitempty"`
	CreditMultiplier              float64                         `json:"credit_multiplier,omitempty"`
	BillingMultiplier             float64                         `json:"billing_multiplier,omitempty"`
	ProviderCapabilityTags        map[string][]string             `json:"provider_capability_tags,omitempty"`
	ProviderPriorities            map[string]int                  `json:"provider_priorities,omitempty"`
	ProviderResolutionTiers       map[string]int                  `json:"provider_resolution_tiers,omitempty"`
	ProviderServiceGroups         map[string][]string             `json:"provider_service_groups,omitempty"`
	ProviderCreditMultipliers     map[string]float64              `json:"provider_credit_multipliers,omitempty"`
	ProviderUpstreamModels        map[string]string               `json:"provider_upstream_models,omitempty"`
	ProviderUpstreamRouteModels   map[string]map[string]string    `json:"provider_upstream_route_models,omitempty"`
	ProviderServiceGroupUpstreams map[string]map[string]string    `json:"provider_service_group_upstreams,omitempty"`
	ProviderBillingModes          map[string]string               `json:"provider_billing_modes,omitempty"`
	ProviderTokenPricing          map[string]llmpool.TokenPricing `json:"provider_token_pricing,omitempty"`
	// ProviderRouteBilling keeps directional pricing tied to the concrete
	// upstream model. ProviderTokenPricing is retained as a compatibility
	// projection for callers that only know the provider ID.
	ProviderRouteBilling map[string]map[string]ProviderRouteBilling `json:"provider_route_billing,omitempty"`
	// AvailabilityFallbacks are same-group high/mid/low siblings to try when
	// this model's providers cannot serve the request. Not persisted.
	AvailabilityFallbacks []AuthorizedModel `json:"-"`
}

// ProviderRouteBilling is the provider-owned billing configuration for one
// logical-model / upstream-model route after group aggregation.
type ProviderRouteBilling struct {
	BillingMode          string               `json:"billing_mode,omitempty"`
	TokenPricingOverride bool                 `json:"token_pricing_override,omitempty"`
	TokenPricing         llmpool.TokenPricing `json:"token_pricing,omitempty"`
}

type ActiveGrant struct {
	ID               string    `json:"id,omitempty"`
	ServiceGroupID   string    `json:"service_group_id"`
	Source           string    `json:"source"`
	CardID           string    `json:"card_id,omitempty"`
	CardOrderID      string    `json:"card_order_id,omitempty"`
	StartsAt         time.Time `json:"starts_at"`
	ExpiresAt        time.Time `json:"expires_at"`
	Permanent        bool      `json:"permanent,omitempty"`
	RollingFiveHour  bool      `json:"rolling_five_hour,omitempty"`
	Active           bool      `json:"active"`
	Effective        bool      `json:"effective"`
	Status           string    `json:"status,omitempty"`
	StatusReason     string    `json:"status_reason,omitempty"`
	CreditsTotal     float64   `json:"credits_total,omitempty"`
	CreditsUsed      float64   `json:"credits_used,omitempty"`
	CreditsAvailable float64   `json:"credits_available,omitempty"`
	// HeldCredits is the owner-scoped share of this grant's service group that
	// is currently held by in-flight billing reservations. Admission subtracts
	// the same amount, so the UI can show why spendable credit is lower than
	// the raw period window remaining.
	HeldCredits       float64                 `json:"held_credits,omitempty"`
	RetryAfterSeconds int64                   `json:"retry_after_seconds,omitempty"`
	RetryAfterAt      string                  `json:"retry_after_at,omitempty"`
	CreditsRemaining  float64                 `json:"credits_remaining,omitempty"`
	PeriodLimits      *CreditPeriodLimits     `json:"period_limits,omitempty"`
	PeriodUsage       *ActiveGrantPeriodUsage `json:"period_usage,omitempty"`
}

// ActiveGrantPeriodUsage is the API-facing period usage summary (includes window_end).
// Separate from the storage-layer CreditPeriodUsage to avoid changing the persisted format.
type ActiveGrantPeriodUsage struct {
	FiveHour ActiveGrantUsageWindow `json:"five_hour,omitempty"`
	Daily    ActiveGrantUsageWindow `json:"daily,omitempty"`
	Weekly   ActiveGrantUsageWindow `json:"weekly,omitempty"`
	Monthly  ActiveGrantUsageWindow `json:"monthly,omitempty"`
}

type ActiveGrantUsageWindow struct {
	WindowStart time.Time `json:"window_start,omitempty"`
	WindowEnd   time.Time `json:"window_end,omitempty"`
	CreditsUsed float64   `json:"credits_used,omitempty"`
	Rolling     bool      `json:"rolling,omitempty"`
}

type ServiceStatus struct {
	Active             bool              `json:"active"`
	SkipLLMConfig      bool              `json:"skip_llm_config"`
	AuthMode           string            `json:"auth_mode"`
	ServiceGroupIDs    []string          `json:"service_group_ids,omitempty"`
	ServiceGroupNames  []string          `json:"service_group_names,omitempty"`
	AvailableModels    []string          `json:"available_models,omitempty"`
	AuthorizedModels   []AuthorizedModel `json:"authorized_models,omitempty"`
	ActiveGrants       []ActiveGrant     `json:"active_grants,omitempty"`
	CreditGrants       []ActiveGrant     `json:"credit_grants,omitempty"`
	InactiveReasons    []string          `json:"inactive_reasons,omitempty"`
	NearestExpiresAt   string            `json:"nearest_expires_at,omitempty"`
	EffectiveExpiresAt string            `json:"effective_expires_at,omitempty"`
	DefaultModel       string            `json:"default_model,omitempty"`
	// RoleModels is always filled. Empty tenant and user pins fall back to the
	// single configured model, or to auto when that would invent a pin.
	RoleModels       ModelRoles     `json:"role_models,omitempty"`
	HubLLMBaseURL    string         `json:"hub_llm_base_url,omitempty"`
	CreditsTotal     float64        `json:"credits_total"`
	CreditsUsed      float64        `json:"credits_used"`
	CreditsRemaining float64        `json:"credits_remaining"`
	CreditsAvailable float64        `json:"credits_available"`
	TokensPerCredit  int            `json:"tokens_per_credit,omitempty"`
	ResetVouchers    []ResetVoucher `json:"reset_vouchers,omitempty"`
}

func LoadRegistry(ctx context.Context, system SystemSettingsRepository) (*Registry, error) {
	if repo := registryRepositoryOf(system); repo != nil {
		return loadRegistryFromRepository(ctx, system, repo)
	}
	raw, err := system.Get(ctx, RegistryKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		reg := &Registry{}
		reg.Normalize()
		return reg, nil
	}
	return parseRegistryJSON(raw)
}

// registryRepositoryProvider hands out the service-registry repository.
//
// The settings repository is the only dependency the registry code receives,
// so the repository travels with it: the application wraps the root settings
// repository once and every tenant scope inherits the accessor.
type registryRepositoryProvider interface {
	LLMServiceRegistryRepository() store.LLMServiceRegistryRepository
}

// HasQueuedMeteredGrants reports whether the tenant may have a queued metered
// grant that PromoteQueuedMeteredGrants would rewrite (P3-1/CPU-1). supported
// is false when the settings scope stores the registry as a JSON document or
// its repository has no watermark probe; callers must then fall back to a full
// registry load. pending=true may be a false positive.
func HasQueuedMeteredGrants(ctx context.Context, system SystemSettingsRepository, now time.Time) (supported bool, pending bool, err error) {
	repo := registryRepositoryOf(system)
	if repo == nil {
		return false, true, nil
	}
	probe, ok := repo.(store.LLMServiceRegistryWatermarkRepository)
	if !ok {
		return false, true, nil
	}
	tenantID, settingsKey := registryScope(system)
	pending, err = probe.HasQueuedMeteredGrants(ctx, tenantID, settingsKey, now)
	return true, pending, err
}

// HasSentBillingReservations reports whether the tenant may have a sent
// billing reservation still awaiting settlement (P3-1/CPU-1). supported is
// false when the settings scope stores the registry as a JSON document or its
// repository has no watermark probe; callers must then fall back to a full
// registry load. pending=true may be a false positive.
func HasSentBillingReservations(ctx context.Context, system SystemSettingsRepository) (supported bool, pending bool, err error) {
	repo := registryRepositoryOf(system)
	if repo == nil {
		return false, true, nil
	}
	probe, ok := repo.(store.BillingReservationWatermarkRepository)
	if !ok {
		return false, true, nil
	}
	tenantID, settingsKey := registryScope(system)
	pending, err = probe.HasSentBillingReservations(ctx, tenantID, settingsKey)
	return true, pending, err
}

// registryRepositoryOf returns the service-registry repository of a settings
// scope, or nil when the scope still stores the registry as a JSON document.
func registryRepositoryOf(system SystemSettingsRepository) store.LLMServiceRegistryRepository {
	if system == nil {
		return nil
	}
	provider, ok := system.(registryRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMServiceRegistryRepository()
}

// registryScope resolves the tenant and the settings key of the registry.
//
// The default tenant keeps the unscoped settings key, exactly like the
// tenant wrapper does.
func registryScope(system SystemSettingsRepository) (string, string) {
	tenantID := ""
	if scoped, ok := system.(interface{ TenantID() string }); ok {
		tenantID = strings.TrimSpace(scoped.TenantID())
	}
	tenantID = store.NormalizeTenantID(tenantID)
	if tenantID == store.DefaultTenantID {
		return store.DefaultTenantID, RegistryKey
	}
	return tenantID, "tenant:" + tenantID + ":" + RegistryKey
}

// loadRegistryFromRepository loads the registry of one tenant from the
// registry tables.
//
// The document holds the configuration, the rows hold the grants, the
// reservations and the settlement ledger. The two are merged into one
// registry, so every caller keeps the same in-memory model it had when the
// registry was one JSON document.
func loadRegistryFromRepository(ctx context.Context, system SystemSettingsRepository, repo store.LLMServiceRegistryRepository) (*Registry, error) {
	tenantID, settingsKey := registryScope(system)
	state, err := repo.LoadLLMServiceRegistry(ctx, tenantID, settingsKey)
	if err != nil {
		return nil, err
	}
	reg := registryFromState(state)
	reg.ledgerLookup = newLedgerLookup(repo, tenantID)
	reg.Normalize()
	return reg, nil
}

// LoadServiceRegistry loads the registry of one tenant without the settlement
// ledger.
//
// The ledger is the biggest part of the registry and only the settlement
// path needs it. A caller that reads the configuration must not pay for
// loading it. The registry still resolves the settlement entries through its
// ledger lookup, so the idempotency check stays correct.
func LoadServiceRegistry(ctx context.Context, system SystemSettingsRepository) (*Registry, error) {
	repo := registryRepositoryOf(system)
	if repo == nil {
		// The legacy document always carries the ledger.
		return LoadRegistry(ctx, system)
	}
	tenantID, settingsKey := registryScope(system)
	state, err := repo.LoadLLMServiceRegistryConfig(ctx, tenantID, settingsKey)
	if err != nil {
		return nil, err
	}
	reg := registryFromState(state)
	reg.ledgerLookup = newLedgerLookup(repo, tenantID)
	reg.Normalize()
	return reg, nil
}

// registryFromState merges the stored document and rows into one registry.
func registryFromState(state *store.LLMServiceRegistryState) *Registry {
	reg := &Registry{}
	if state == nil {
		return reg
	}
	if strings.TrimSpace(state.Document) != "" {
		_ = json.Unmarshal([]byte(state.Document), reg)
	}
	reg.Grants = state.Grants
	reg.BillingReservations = state.Reservations
	reg.BillingLedger = state.Ledger
	return reg
}

// newLedgerLookup returns the resolver of the settlement entries of one
// tenant.
//
// The lookup runs outside the registry lock and outside a transaction, so it
// uses its own short-lived context.
func newLedgerLookup(repo store.LLMServiceRegistryRepository, tenantID string) func(string) (BillingLedgerEntry, bool) {
	return func(requestID string) (BillingLedgerEntry, bool) {
		requestID = strings.TrimSpace(requestID)
		if requestID == "" {
			return BillingLedgerEntry{}, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		entry, ok, err := repo.LoadLLMBillingLedgerEntry(ctx, tenantID, requestID)
		if err != nil {
			return BillingLedgerEntry{}, false
		}
		return entry, ok
	}
}

// EnsureServiceRegistryImported imports the legacy registry document of one
// tenant into the registry tables.
//
// The import rewrites the document without the rows, so it must run before
// the first request: a request that loaded the legacy shape first would
// write the rows back into the document.
func EnsureServiceRegistryImported(ctx context.Context, system SystemSettingsRepository) error {
	repo := registryRepositoryOf(system)
	if repo == nil {
		return nil
	}
	tenantID, settingsKey := registryScope(system)
	_, err := repo.LoadLLMServiceRegistry(ctx, tenantID, settingsKey)
	return err
}

// registryDocumentJSON renders the registry document without the rows that
// live in their own tables.
//
// The rows are left out of the marshal instead of being stripped afterwards,
// so a save never pays for encoding a multi-megabyte row set it does not
// store in the document.
func registryDocumentJSON(reg *Registry) (string, error) {
	document := *reg
	document.Grants = nil
	document.BillingReservations = nil
	document.BillingLedger = nil
	data, err := json.Marshal(&document)
	if err != nil {
		return "", err
	}
	return store.StripLLMServiceRegistryRows(string(data))
}

// parseRegistryJSON unmarshals a stored registry document and normalizes it.
func parseRegistryJSON(raw string) (*Registry, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		reg := &Registry{}
		reg.Normalize()
		return reg, nil
	}
	var reg Registry
	if err := json.Unmarshal([]byte(raw), &reg); err != nil {
		return nil, err
	}
	reg.Normalize()
	return &reg, nil
}

// serviceRegistryMu serializes read-modify-write of the service registry.
// Token-bank pulls and credit billing both store their result in this one JSON
// document. Without a shared lock, a billing flush that loaded a snapshot from
// before the pull saves over the new grant, and the HubCenter debit has no
// local quota left.
//
// Lock order is llmCreditChargeMu, then this mutex. IssueTokenBankGrant takes
// tokenBankGrantMu, then this mutex. Admission pulls take their account stripe
// before tokenBankGrantMu. Do not take any of those while holding this mutex,
// and do not call the public registry loader from a caller that already holds
// it: that loader locks this mutex inside singleflight.
var serviceRegistryMu sync.Mutex

// LockServiceRegistryMutation guards one registry read-modify-write. Callers
// that already hold it must use the locked loader rather than taking it again.
func LockServiceRegistryMutation() { serviceRegistryMu.Lock() }

// UnlockServiceRegistryMutation releases LockServiceRegistryMutation.
func UnlockServiceRegistryMutation() { serviceRegistryMu.Unlock() }

// WithServiceRegistryMutation runs fn while holding the registry write lock.
func WithServiceRegistryMutation(fn func() error) error {
	if fn == nil {
		return nil
	}
	serviceRegistryMu.Lock()
	defer serviceRegistryMu.Unlock()
	return fn()
}

var afterServiceRegistrySave func(SystemSettingsRepository)

// SetAfterServiceRegistrySave registers a hook invoked after every successful
// registry write. The hub uses it to drop the runtime cache; a stale cache is
// what the next flush would save back over a token-bank grant.
func SetAfterServiceRegistrySave(fn func(SystemSettingsRepository)) {
	afterServiceRegistrySave = fn
}

func notifyServiceRegistrySave(system SystemSettingsRepository) {
	if afterServiceRegistrySave != nil && system != nil {
		afterServiceRegistrySave(system)
	}
}

// SettingsRowMutator is implemented by a settings repository that can read
// a row and write it back inside one transaction. A read-modify-write of a
// settings row through two separate calls can lose an update: a writer
// outside this process can store its value between the read and the write,
// and the write then drops it. The mutation runs inside the transaction, so
// it must stay short and must not touch the database itself.
type SettingsRowMutator interface {
	MutateSetting(ctx context.Context, key string, mutate func(current string) (string, error)) (string, error)
}

func SaveRegistry(ctx context.Context, system SystemSettingsRepository, reg *Registry) error {
	if reg == nil {
		reg = &Registry{}
	}
	if repo := registryRepositoryOf(system); repo != nil {
		return saveRegistryToRepository(ctx, system, repo, reg)
	}
	if mutator, ok := system.(SettingsRowMutator); ok && mutator != nil {
		// The stored row is read, the token-bank grants it holds are merged
		// into the caller's registry, and the merged document is written, all
		// inside one transaction. A writer outside this process can no longer
		// slip between the read and the write and lose a grant.
		if _, err := mutator.MutateSetting(ctx, RegistryKey, func(current string) (string, error) {
			fresh, err := parseRegistryJSON(current)
			if err != nil {
				return "", err
			}
			if err := mergeStoredTokenBankGrantsInto(fresh, reg); err != nil {
				return "", err
			}
			reg.Normalize()
			data, err := json.Marshal(reg)
			if err != nil {
				return "", err
			}
			return string(data), nil
		}); err != nil {
			return err
		}
		notifyServiceRegistrySave(system)
		return nil
	}
	// A repository without the transactional path keeps the previous
	// read-then-write behavior.
	if err := mergeStoredTokenBankGrants(ctx, system, reg); err != nil {
		return err
	}
	reg.Normalize()
	data, err := json.Marshal(reg)
	if err != nil {
		return err
	}
	if err := system.Set(ctx, RegistryKey, string(data)); err != nil {
		return err
	}
	notifyServiceRegistrySave(system)
	return nil
}

// saveRegistryToRepository writes the registry of one tenant into the
// registry tables.
//
// The document, the grants, the reservations and the new ledger entries are
// written in one transaction, so the debit of a grant and the settlement
// entry that makes it idempotent always land together.
func saveRegistryToRepository(ctx context.Context, system SystemSettingsRepository, repo store.LLMServiceRegistryRepository, reg *Registry) error {
	tenantID, settingsKey := registryScope(system)
	err := repo.MutateLLMServiceRegistry(ctx, tenantID, settingsKey, func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		// The stored token-bank grants are merged into the registry of the
		// caller inside the transaction. A writer outside this process must
		// not be able to slip a grant between the read and the write and have
		// it dropped.
		mergeTokenBankGrants(state.Grants, reg)
		reg.Normalize()
		document, err := registryDocumentJSON(reg)
		if err != nil {
			return nil, err
		}
		return &store.LLMServiceRegistryUpdate{
			Document:     document,
			Grants:       reg.Grants,
			Reservations: reg.BillingReservations,
			Ledger:       reg.BillingLedger,
		}, nil
	})
	if err != nil {
		return err
	}
	notifyServiceRegistrySave(system)
	return nil
}

// mergeStoredTokenBankGrants keeps token-bank grants that the caller never
// loaded. A pull writes the grant into the store, then a saver holding an
// older snapshot would otherwise delete it. When both copies have the grant,
// the higher CreditsUsed wins so a debit that already landed is not refunded.
func mergeStoredTokenBankGrants(ctx context.Context, system SystemSettingsRepository, reg *Registry) error {
	if system == nil || reg == nil {
		return nil
	}
	fresh, err := LoadRegistry(ctx, system)
	if err != nil {
		return err
	}
	if fresh == nil {
		return nil
	}
	return mergeStoredTokenBankGrantsInto(fresh, reg)
}

// mergeStoredTokenBankGrantsInto merges the token-bank grants of an already
// loaded registry into the caller registry.
func mergeStoredTokenBankGrantsInto(fresh *Registry, reg *Registry) error {
	if fresh == nil {
		return nil
	}
	mergeTokenBankGrants(fresh.Grants, reg)
	return nil
}

// mergeTokenBankGrants merges the token-bank grants of the stored rows into
// the registry of the caller.
//
// A pull writes the grant into the store, then a saver holding an older
// snapshot would otherwise delete it. When both copies have the grant, the
// higher CreditsUsed wins so a debit that already landed is not refunded.
func mergeTokenBankGrants(stored []Grant, reg *Registry) error {
	if reg == nil {
		return nil
	}
	index := make(map[string]int)
	for i := range reg.Grants {
		if key, ok := tokenBankGrantMergeKey(reg.Grants[i]); ok {
			index[key] = i
		}
	}
	for _, grant := range stored {
		key, ok := tokenBankGrantMergeKey(grant)
		if !ok {
			continue
		}
		pos, found := index[key]
		if !found {
			reg.Grants = append(reg.Grants, grant)
			index[key] = len(reg.Grants) - 1
			continue
		}
		if grant.CreditsUsed > reg.Grants[pos].CreditsUsed {
			reg.Grants[pos].CreditsUsed = grant.CreditsUsed
		}
	}
	return nil
}

func tokenBankGrantMergeKey(grant Grant) (string, bool) {
	if strings.TrimSpace(grant.Source) != TokenBankGrantSource {
		return "", false
	}
	if card := strings.TrimSpace(grant.CardID); card != "" {
		return "card:" + card, true
	}
	if id := strings.TrimSpace(grant.ID); id != "" {
		return "id:" + id, true
	}
	return "", false
}

// BackfillRegistryUserIDs fills user_id on legacy LLM grants, bindings, and
// redeemed cards by matching their legacy email/account values to users.
func BackfillRegistryUserIDs(ctx context.Context, system SystemSettingsRepository, users store.UserRepository, tenantID string) (bool, error) {
	if system == nil || users == nil {
		return false, nil
	}
	reg, err := LoadRegistry(ctx, system)
	if err != nil {
		return false, err
	}
	tenantID = store.NormalizeTenantID(tenantID)
	cache := map[string]string{}
	lookup := func(account string) (string, error) {
		account = normalizeEmail(account)
		if account == "" {
			return "", nil
		}
		if cached, ok := cache[account]; ok {
			return cached, nil
		}
		var user *store.User
		var err error
		if strings.HasPrefix(account, "phone:") {
			user, err = users.GetByTenantIdentity(ctx, tenantID, "phone", strings.TrimPrefix(account, "phone:"))
		} else {
			user, err = users.GetByTenantEmail(ctx, tenantID, account)
		}
		if err != nil {
			return "", err
		}
		userID := ""
		if user != nil {
			userID = normalizeUserID(user.ID)
		}
		cache[account] = userID
		return userID, nil
	}
	changed := false
	for i := range reg.UserBindings {
		if normalizeUserID(reg.UserBindings[i].UserID) != "" {
			continue
		}
		userID, err := lookup(reg.UserBindings[i].Email)
		if err != nil {
			return false, err
		}
		if userID != "" {
			reg.UserBindings[i].UserID = userID
			changed = true
		}
	}
	for i := range reg.Grants {
		if normalizeUserID(reg.Grants[i].UserID) != "" {
			continue
		}
		userID, err := lookup(reg.Grants[i].Email)
		if err != nil {
			return false, err
		}
		if userID != "" {
			reg.Grants[i].UserID = userID
			changed = true
		}
	}
	for i := range reg.Cards {
		if normalizeUserID(reg.Cards[i].RedeemedByUserID) != "" {
			continue
		}
		userID, err := lookup(reg.Cards[i].RedeemedByEmail)
		if err != nil {
			return false, err
		}
		if userID != "" {
			reg.Cards[i].RedeemedByUserID = userID
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	return true, SaveRegistry(ctx, system, reg)
}

// PurgeUserFromRegistry removes all user-specific data (bindings, grants, redeemed cards)
// for the given email from the LLM service registry and persists the change.
func PurgeUserFromRegistry(ctx context.Context, system SystemSettingsRepository, email string) error {
	return PurgeUserFromRegistryForUser(ctx, system, "", email)
}

// PurgeUserFromRegistryForUser removes all user-specific data for the canonical
// user ID, while still matching legacy email/phone account values.
func PurgeUserFromRegistryForUser(ctx context.Context, system SystemSettingsRepository, userID, email string) error {
	return purgeUserFromRegistryForUser(ctx, system, userID, email, false)
}

// PurgeUserFromRegistryExceptReferralBenefitsForUser removes ordinary
// user-owned service state while retaining referral grants. Account-deletion
// flows use this after freezing the referral grants so the immutable referral
// ledger remains auditable and its unused balance cannot be spent. General
// callers should normally use PurgeUserFromRegistryForUser instead.
func PurgeUserFromRegistryExceptReferralBenefitsForUser(ctx context.Context, system SystemSettingsRepository, userID, email string) error {
	return purgeUserFromRegistryForUser(ctx, system, userID, email, true)
}

func purgeUserFromRegistryForUser(ctx context.Context, system SystemSettingsRepository, userID, email string, retainReferralBenefits bool) error {
	owner := newUserAccountRef(userID, email)
	if owner.empty() || system == nil {
		return nil
	}
	reg, err := LoadRegistry(ctx, system)
	if err != nil {
		return err
	}
	changed := false

	// Remove user bindings.
	filtered := reg.UserBindings[:0]
	for _, ub := range reg.UserBindings {
		if bindingMatchesUser(ub, owner) {
			changed = true
		} else {
			filtered = append(filtered, ub)
		}
	}
	reg.UserBindings = filtered

	// Remove grants.
	filteredGrants := reg.Grants[:0]
	for _, g := range reg.Grants {
		if grantMatchesUser(g, owner) && !(retainReferralBenefits && strings.EqualFold(strings.TrimSpace(g.Source), "user_referral")) {
			changed = true
		} else {
			filteredGrants = append(filteredGrants, g)
		}
	}
	reg.Grants = filteredGrants

	// Remove redeemed cards.
	filteredCards := reg.Cards[:0]
	for _, c := range reg.Cards {
		if cardRedeemedByUser(c, owner) {
			changed = true
		} else {
			filteredCards = append(filteredCards, c)
		}
	}
	reg.Cards = filteredCards

	// Reset vouchers are user-owned entitlements as well; remove them when the
	// account is purged so a later account cannot inherit stale vouchers.
	filteredVouchers := reg.ResetVouchers[:0]
	for _, voucher := range reg.ResetVouchers {
		if resetVoucherMatchesOwner(voucher, owner) {
			changed = true
		} else {
			filteredVouchers = append(filteredVouchers, voucher)
		}
	}
	reg.ResetVouchers = filteredVouchers

	if !changed {
		return nil
	}
	return SaveRegistry(ctx, system, reg)
}

func normalizeWorkloadRoutes(routes []llmpool.WorkloadRoute) []llmpool.WorkloadRoute {
	if len(routes) == 0 {
		return nil
	}
	out := make([]llmpool.WorkloadRoute, 0, len(routes))
	seen := map[string]struct{}{}
	for _, route := range routes {
		class := llmpool.NormalizeWorkloadClass(route.Class)
		model := strings.TrimSpace(route.Model)
		if class == "" || model == "" {
			continue
		}
		if _, ok := seen[class]; ok {
			continue
		}
		seen[class] = struct{}{}
		out = append(out, llmpool.WorkloadRoute{
			Class:   class,
			Model:   model,
			Quality: llmpool.NormalizeQuality(route.Quality),
		})
	}
	return out
}

// clampRegistryTime keeps a timestamp inside the range time.Time can
// encode in JSON (year 0 through 9999). The whole registry is one JSON
// document, so a single out-of-range timestamp would make every registry
// write fail and take the tenant's billing, grants, and cards down with it.
func clampRegistryTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	switch {
	case t.Year() > 9999:
		return time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
	case t.Year() < 0:
		return time.Date(0, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	return t
}

// clampRegistryTimeField clamps a timestamp in place but only writes when the
// value actually changes. Registry clones share the cached slice elements, so
// an unconditional assignment would race with another request normalizing the
// same entry.
func clampRegistryTimeField(t *time.Time) {
	if t == nil {
		return
	}
	clamped := clampRegistryTime(*t)
	if !clamped.Equal(*t) {
		*t = clamped
	}
}

func clampGrantUsageWindowTimes(usage CreditPeriodUsage) CreditPeriodUsage {
	usage.FiveHour.WindowStart = clampRegistryTime(usage.FiveHour.WindowStart)
	usage.Daily.WindowStart = clampRegistryTime(usage.Daily.WindowStart)
	usage.Weekly.WindowStart = clampRegistryTime(usage.Weekly.WindowStart)
	usage.Monthly.WindowStart = clampRegistryTime(usage.Monthly.WindowStart)
	return usage
}

func (r *Registry) Normalize() {
	if r == nil {
		return
	}
	if len(r.UserBillingTimezones) > 0 {
		normalized := make(map[string]string, len(r.UserBillingTimezones))
		for email, timezone := range r.UserBillingTimezones {
			email = normalizeEmail(email)
			timezone = normalizeBillingTimezone(timezone)
			if email != "" && timezone != "" {
				normalized[email] = timezone
			}
		}
		r.UserBillingTimezones = normalized
	}
	r.ensureBuiltinModelServiceGroups()
	r.ensureDefaultNewUserSettings()
	for i := range r.ModelServiceGroups {
		g := &r.ModelServiceGroups[i]
		g.ID = strings.TrimSpace(g.ID)
		g.Name = strings.TrimSpace(g.Name)
		g.Description = strings.TrimSpace(g.Description)
		g.AccessPolicy = NormalizeAccessPolicy(g.AccessPolicy)
		g.Kind = llmpool.NormalizeServiceGroupKind(g.Kind)
		if g.Kind == llmpool.ServiceGroupKindStatic {
			g.Kind = ""
		}
		g.QualityFloor = llmpool.NormalizeQuality(g.QualityFloor)
		g.ExposedModels = normalizeStringSlice(g.ExposedModels)
		g.Routes = normalizeWorkloadRoutes(g.Routes)
		for j := range g.Models {
			m := &g.Models[j]
			m.Name = strings.TrimSpace(m.Name)
			m.Description = strings.TrimSpace(m.Description)
			m.normalizeProviderConfigs()
		}
		g.mergeModelsByName()
	}
	r.GlobalServiceGroupIDs = normalizeStringSlice(r.GlobalServiceGroupIDs)
	for i := range r.GroupBindings {
		r.GroupBindings[i].GroupID = strings.TrimSpace(r.GroupBindings[i].GroupID)
		r.GroupBindings[i].ServiceGroupIDs = normalizeStringSlice(r.GroupBindings[i].ServiceGroupIDs)
	}
	r.GroupBindings = mergeGroupBindings(r.GroupBindings)
	r.DefaultModelRoles = r.DefaultModelRoles.normalized()
	for i := range r.UserBindings {
		r.UserBindings[i].UserID = normalizeUserID(r.UserBindings[i].UserID)
		r.UserBindings[i].Email = normalizeEmail(r.UserBindings[i].Email)
		r.UserBindings[i].ServiceGroupIDs = normalizeStringSlice(r.UserBindings[i].ServiceGroupIDs)
		r.UserBindings[i].ModelRoles = r.UserBindings[i].ModelRoles.normalized()
	}
	r.UserBindings = mergeUserBindings(r.UserBindings)
	for i := range r.Cards {
		r.Cards[i].CreatedAt = clampRegistryTime(r.Cards[i].CreatedAt)
		if r.Cards[i].RedeemedAt != nil {
			clamped := clampRegistryTime(*r.Cards[i].RedeemedAt)
			r.Cards[i].RedeemedAt = &clamped
		}
		r.Cards[i].ID = strings.TrimSpace(r.Cards[i].ID)
		r.Cards[i].CodeHash = strings.TrimSpace(r.Cards[i].CodeHash)
		r.Cards[i].EncryptedCode = strings.TrimSpace(r.Cards[i].EncryptedCode)
		r.Cards[i].Label = strings.TrimSpace(r.Cards[i].Label)
		r.Cards[i].ServiceGroupIDs = normalizeStringSlice(r.Cards[i].ServiceGroupIDs)
		r.Cards[i].RedeemedByUserID = normalizeUserID(r.Cards[i].RedeemedByUserID)
		r.Cards[i].RedeemedByEmail = normalizeEmail(r.Cards[i].RedeemedByEmail)
		if r.Cards[i].DurationDays < 0 {
			r.Cards[i].DurationDays = 0
		}
		if r.Cards[i].Credits < 0 {
			r.Cards[i].Credits = 0
		}
		r.Cards[i].PeriodLimits = normalizeCreditPeriodLimits(r.Cards[i].PeriodLimits)
	}
	for i := range r.Grants {
		r.Grants[i].ID = strings.TrimSpace(r.Grants[i].ID)
		r.Grants[i].UserID = normalizeUserID(r.Grants[i].UserID)
		r.Grants[i].Email = normalizeEmail(r.Grants[i].Email)
		r.Grants[i].ServiceGroupID = strings.TrimSpace(r.Grants[i].ServiceGroupID)
		r.Grants[i].Source = strings.TrimSpace(r.Grants[i].Source)
		r.Grants[i].CardID = strings.TrimSpace(r.Grants[i].CardID)
		if r.Grants[i].CreditsTotal < 0 {
			r.Grants[i].CreditsTotal = 0
		}
		if r.Grants[i].CreditsUsed < 0 {
			r.Grants[i].CreditsUsed = 0
		}
		if r.Grants[i].CreditsUsed > r.Grants[i].CreditsTotal && r.Grants[i].CreditsTotal > 0 {
			r.Grants[i].CreditsUsed = r.Grants[i].CreditsTotal
		}
		r.Grants[i].PeriodLimits = normalizeCreditPeriodLimits(r.Grants[i].PeriodLimits)
		r.Grants[i].PeriodUsage = normalizeCreditPeriodUsage(r.Grants[i].PeriodUsage)
		r.Grants[i].UsageEvents = normalizeCreditUsageEvents(r.Grants[i].UsageEvents)
		r.Grants[i].StartsAt = clampRegistryTime(r.Grants[i].StartsAt)
		r.Grants[i].ExpiresAt = clampRegistryTime(r.Grants[i].ExpiresAt)
		r.Grants[i].CreatedAt = clampRegistryTime(r.Grants[i].CreatedAt)
		for j := range r.Grants[i].UsageEvents {
			r.Grants[i].UsageEvents[j].OccurredAt = clampRegistryTime(r.Grants[i].UsageEvents[j].OccurredAt)
		}
		r.Grants[i].PeriodUsage = clampGrantUsageWindowTimes(r.Grants[i].PeriodUsage)
	}
	// The runtime cache hands every caller a registry clone, and the clone
	// shares these slice elements with the cached copy. Two requests can
	// therefore normalize the same entry at the same time, so a timestamp is
	// written back only when the clamp actually changed it: an unconditional
	// assignment would race on every concurrent request even though the
	// stored value never differs.
	for i := range r.ResetVouchers {
		clampRegistryTimeField(&r.ResetVouchers[i].IssuedAt)
		clampRegistryTimeField(&r.ResetVouchers[i].ExpiresAt)
		if r.ResetVouchers[i].RedeemedAt != nil {
			clamped := clampRegistryTime(*r.ResetVouchers[i].RedeemedAt)
			if !clamped.Equal(*r.ResetVouchers[i].RedeemedAt) {
				r.ResetVouchers[i].RedeemedAt = &clamped
			}
		}
	}
	for i := range r.BillingReservations {
		clampRegistryTimeField(&r.BillingReservations[i].SentAt)
		clampRegistryTimeField(&r.BillingReservations[i].ExpiresAt)
		clampRegistryTimeField(&r.BillingReservations[i].CreatedAt)
	}
	for i := range r.BillingLedger {
		clampRegistryTimeField(&r.BillingLedger[i].CreatedAt)
	}
	r.SystemDefaultServiceGroupID = strings.TrimSpace(r.SystemDefaultServiceGroupID)
	r.DefaultNewUserServiceGroups = normalizeStringSlice(r.DefaultNewUserServiceGroups)
	r.DefaultNewUserBenefitMode = normalizeNewUserBenefitMode(r.DefaultNewUserBenefitMode)
	if r.DefaultNewUserDurationDays < 0 {
		r.DefaultNewUserDurationDays = 0
	}
	if r.DefaultNewUserCredits < 0 {
		r.DefaultNewUserCredits = 0
	}
	r.DefaultNewUserLimitCard.ServiceGroupIDs = normalizeStringSlice(r.DefaultNewUserLimitCard.ServiceGroupIDs)
	if r.DefaultNewUserLimitCard.DurationDays < 0 {
		r.DefaultNewUserLimitCard.DurationDays = 0
	}
	r.DefaultNewUserLimitCard.PeriodLimits = normalizeCreditPeriodLimits(r.DefaultNewUserLimitCard.PeriodLimits)
	// The welcome limit card deliberately exposes only anchored five-hour and
	// daily caps. Do not retain hidden weekly/monthly values supplied through a
	// direct API payload: they would be enforced without being configurable or
	// visible in the tenant System Settings UI.
	r.DefaultNewUserLimitCard.PeriodLimits.Weekly = 0
	r.DefaultNewUserLimitCard.PeriodLimits.Monthly = 0
	// A new-user limit card is a qualification, not a policy snapshot. Its
	// effective limits and validity are projected at runtime from the tenant
	// settings; only the qualification identity, start time, and usage ledger
	// belong to a user grant. Clear legacy snapshots while normalizing so a
	// later settings change cannot leave two sources of truth in storage.
	for i := range r.Grants {
		if !isNewUserLimitCardSource(r.Grants[i].Source) {
			continue
		}
		r.Grants[i].ExpiresAt = time.Time{}
		r.Grants[i].Permanent = false
		r.Grants[i].PeriodLimits = CreditPeriodLimits{}
		r.Grants[i].RollingFiveHour = false
		r.Grants[i].AnchoredFiveHour = false
	}
	if r.TokensPerCredit <= 0 {
		r.TokensPerCredit = DefaultTokensPerCredit
	}
}

func mergeGroupBindings(items []GroupBinding) []GroupBinding {
	indexByGroup := map[string]int{}
	out := make([]GroupBinding, 0, len(items))
	for _, item := range items {
		groupID := strings.TrimSpace(item.GroupID)
		if groupID == "" {
			continue
		}
		ids := normalizeStringSlice(item.ServiceGroupIDs)
		if len(ids) == 0 {
			continue
		}
		key := strings.ToLower(groupID)
		if idx, ok := indexByGroup[key]; ok {
			out[idx].ServiceGroupIDs = normalizeStringSlice(append(out[idx].ServiceGroupIDs, ids...))
			continue
		}
		indexByGroup[key] = len(out)
		out = append(out, GroupBinding{GroupID: groupID, ServiceGroupIDs: ids})
	}
	return out
}

func mergeUserBindings(items []UserBinding) []UserBinding {
	indexByKey := map[string]int{}
	out := make([]UserBinding, 0, len(items))
	for _, item := range items {
		userID := normalizeUserID(item.UserID)
		email := normalizeEmail(item.Email)
		if userID == "" && email == "" {
			continue
		}
		ids := normalizeStringSlice(item.ServiceGroupIDs)
		roles := item.ModelRoles.normalized()
		// A binding may exist only to pin loop roles. Dropping it here used to
		// erase that pin on every registry normalize.
		if len(ids) == 0 && roles.empty() {
			continue
		}
		key := userID
		if key == "" {
			key = "email:" + email
		}
		if idx, ok := indexByKey[key]; ok {
			if len(ids) > 0 {
				out[idx].ServiceGroupIDs = normalizeStringSlice(append(out[idx].ServiceGroupIDs, ids...))
			}
			out[idx].ModelRoles = mergeModelRoles(out[idx].ModelRoles, roles)
			if out[idx].Email == "" {
				out[idx].Email = email
			}
			if out[idx].UserID == "" {
				out[idx].UserID = userID
			}
			continue
		}
		indexByKey[key] = len(out)
		out = append(out, UserBinding{UserID: userID, Email: email, ServiceGroupIDs: ids, ModelRoles: roles})
	}
	return out
}

func normalizeCreditPeriodLimits(limits CreditPeriodLimits) CreditPeriodLimits {
	if limits.FiveHour < 0 {
		limits.FiveHour = 0
	}
	if limits.Daily < 0 {
		limits.Daily = 0
	}
	if limits.Weekly < 0 {
		limits.Weekly = 0
	}
	if limits.Monthly < 0 {
		limits.Monthly = 0
	}
	return limits
}

func normalizeCreditPeriodUsage(usage CreditPeriodUsage) CreditPeriodUsage {
	usage.FiveHour.CreditsUsed = mathMaxZero(usage.FiveHour.CreditsUsed)
	usage.Daily.CreditsUsed = mathMaxZero(usage.Daily.CreditsUsed)
	usage.Weekly.CreditsUsed = mathMaxZero(usage.Weekly.CreditsUsed)
	usage.Monthly.CreditsUsed = mathMaxZero(usage.Monthly.CreditsUsed)
	return usage
}

func normalizeCreditUsageEvents(events []CreditUsageEvent) []CreditUsageEvent {
	if len(events) == 0 {
		return nil
	}
	items := make([]CreditUsageEvent, 0, len(events))
	for _, event := range events {
		if event.OccurredAt.IsZero() || event.CreditsUsed <= 0 {
			continue
		}
		event.OccurredAt = event.OccurredAt.UTC()
		items = append(items, event)
	}
	return items
}

func mathMaxZero(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

func (r *Registry) ensureDefaultNewUserSettings() {
	if r == nil {
		return
	}
	if len(r.DefaultNewUserServiceGroups) == 0 {
		r.DefaultNewUserServiceGroups = []string{DefaultModelServiceGroupID}
	}
	if r.DefaultNewUserDurationDays <= 0 {
		r.DefaultNewUserDurationDays = 30
	}
	if r.DefaultNewUserCredits == 0 {
		r.DefaultNewUserCredits = DefaultNewUserCredits
	}
	r.DefaultNewUserBenefitMode = normalizeNewUserBenefitMode(r.DefaultNewUserBenefitMode)
	if r.TokensPerCredit <= 0 {
		r.TokensPerCredit = DefaultTokensPerCredit
	}
}

// NewUserBenefitMode returns the one welcome-benefit programme that may be
// issued for a newly registered user.
func (r *Registry) NewUserBenefitMode() string {
	if r == nil {
		return NewUserBenefitModeCredits
	}
	return normalizeNewUserBenefitMode(r.DefaultNewUserBenefitMode)
}

func normalizeNewUserBenefitMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case NewUserBenefitModeLimitCard:
		return NewUserBenefitModeLimitCard
	default:
		return NewUserBenefitModeCredits
	}
}
func (m *ModelServiceModel) normalizeProviderConfigs() {
	if m == nil {
		return
	}
	legacyTags := normalizeStringSlice(m.CapabilityTags)
	legacyPriority := m.Priority
	legacyResolution := m.ResolutionTier
	if legacyResolution < 0 {
		legacyResolution = 0
	}
	legacyMultiplier := normalizeCreditMultiplier(m.CreditMultiplier)

	orderedProviderIDs := normalizeStringSlice(m.ProviderIDs)
	configByID := map[string]ModelServiceProviderConfig{}
	for _, cfg := range m.ProviderConfigs {
		cfg.ProviderID = strings.TrimSpace(cfg.ProviderID)
		cfg.Model = strings.TrimSpace(cfg.Model)
		if cfg.ProviderID == "" {
			continue
		}
		cfg.CapabilityTags = normalizeStringSlice(cfg.CapabilityTags)
		if cfg.ResolutionTier < 0 {
			cfg.ResolutionTier = 0
		}
		if cfg.CreditMultiplier <= 0 {
			cfg.CreditMultiplier = legacyMultiplier
		}
		configByID[strings.ToLower(cfg.ProviderID)] = cfg
		if !containsNormalizedString(orderedProviderIDs, cfg.ProviderID) {
			orderedProviderIDs = append(orderedProviderIDs, cfg.ProviderID)
		}
	}

	normalizedConfigs := make([]ModelServiceProviderConfig, 0, len(orderedProviderIDs))
	for _, providerID := range orderedProviderIDs {
		key := strings.ToLower(strings.TrimSpace(providerID))
		cfg, ok := configByID[key]
		if !ok {
			cfg = ModelServiceProviderConfig{ProviderID: providerID}
		}
		cfg.ProviderID = providerID
		if len(cfg.CapabilityTags) == 0 {
			cfg.CapabilityTags = append([]string(nil), legacyTags...)
		}
		if cfg.Priority == 0 {
			cfg.Priority = legacyPriority
		}
		if cfg.ResolutionTier == 0 {
			cfg.ResolutionTier = legacyResolution
		}
		if cfg.CreditMultiplier <= 0 {
			cfg.CreditMultiplier = legacyMultiplier
		}
		normalizedConfigs = append(normalizedConfigs, cfg)
	}

	m.ProviderIDs = orderedProviderIDs
	m.ProviderConfigs = normalizedConfigs
	m.CapabilityTags = nil
	m.Priority = 0
	m.ResolutionTier = 0
	m.CreditMultiplier = 1
	for _, cfg := range normalizedConfigs {
		m.CapabilityTags = mergeStrings(m.CapabilityTags, cfg.CapabilityTags)
		if cfg.Priority > m.Priority {
			m.Priority = cfg.Priority
		}
		if m.ResolutionTier == 0 || (cfg.ResolutionTier > 0 && cfg.ResolutionTier < m.ResolutionTier) {
			m.ResolutionTier = cfg.ResolutionTier
		}
		if candidate := normalizeCreditMultiplier(cfg.CreditMultiplier); m.CreditMultiplier == 0 || candidate < m.CreditMultiplier {
			m.CreditMultiplier = candidate
		}
	}
	if m.CreditMultiplier <= 0 {
		m.CreditMultiplier = 1
	}
}

func (m ModelServiceModel) providerConfigByID(providerID string) (ModelServiceProviderConfig, bool) {
	key := strings.ToLower(strings.TrimSpace(providerID))
	if key == "" {
		return ModelServiceProviderConfig{}, false
	}
	for _, cfg := range m.ProviderConfigs {
		if strings.ToLower(strings.TrimSpace(cfg.ProviderID)) == key {
			return cfg, true
		}
	}
	return ModelServiceProviderConfig{}, false
}

func (g *ModelServiceGroup) mergeModelsByName() {
	if g == nil || len(g.Models) <= 1 {
		return
	}
	merged := make([]ModelServiceModel, 0, len(g.Models))
	indexByName := map[string]int{}
	for _, model := range g.Models {
		key := strings.ToLower(strings.TrimSpace(model.Name))
		if key == "" {
			merged = append(merged, model)
			continue
		}
		idx, ok := indexByName[key]
		if !ok {
			merged = append(merged, model)
			indexByName[key] = len(merged) - 1
			continue
		}
		merged[idx] = mergeModelServiceModel(merged[idx], model)
	}
	for i := range merged {
		merged[i].normalizeProviderConfigs()
	}
	g.Models = merged
}

func mergeModelServiceModel(dst ModelServiceModel, src ModelServiceModel) ModelServiceModel {
	if strings.TrimSpace(dst.Name) == "" {
		dst.Name = strings.TrimSpace(src.Name)
	}
	if strings.TrimSpace(dst.Description) == "" {
		dst.Description = strings.TrimSpace(src.Description)
	}
	dst.ProviderIDs = mergeStrings(dst.ProviderIDs, src.ProviderIDs)
	configIndex := map[string]int{}
	for i, cfg := range dst.ProviderConfigs {
		key := strings.ToLower(strings.TrimSpace(cfg.ProviderID))
		if key == "" {
			continue
		}
		configIndex[key] = i
	}
	for _, cfg := range src.ProviderConfigs {
		key := strings.ToLower(strings.TrimSpace(cfg.ProviderID))
		if key == "" {
			continue
		}
		if idx, ok := configIndex[key]; ok {
			dst.ProviderConfigs[idx] = mergeModelServiceProviderConfig(dst.ProviderConfigs[idx], cfg)
			continue
		}
		dst.ProviderConfigs = append(dst.ProviderConfigs, cfg)
		configIndex[key] = len(dst.ProviderConfigs) - 1
	}
	dst.CapabilityTags = mergeStrings(dst.CapabilityTags, src.CapabilityTags)
	if src.Priority > dst.Priority {
		dst.Priority = src.Priority
	}
	if dst.ResolutionTier == 0 || (src.ResolutionTier > 0 && src.ResolutionTier < dst.ResolutionTier) {
		dst.ResolutionTier = src.ResolutionTier
	}
	if candidate := normalizeCreditMultiplier(src.CreditMultiplier); dst.CreditMultiplier == 0 || candidate < dst.CreditMultiplier {
		dst.CreditMultiplier = candidate
	}
	return dst
}

func mergeModelServiceProviderConfig(dst ModelServiceProviderConfig, src ModelServiceProviderConfig) ModelServiceProviderConfig {
	if strings.TrimSpace(dst.ProviderID) == "" {
		dst.ProviderID = strings.TrimSpace(src.ProviderID)
	}
	dst.CapabilityTags = mergeStrings(dst.CapabilityTags, src.CapabilityTags)
	if src.Priority > dst.Priority {
		dst.Priority = src.Priority
	}
	if dst.ResolutionTier == 0 || (src.ResolutionTier > 0 && src.ResolutionTier < dst.ResolutionTier) {
		dst.ResolutionTier = src.ResolutionTier
	}
	if candidate := normalizeCreditMultiplier(src.CreditMultiplier); dst.CreditMultiplier == 0 || candidate < dst.CreditMultiplier {
		dst.CreditMultiplier = candidate
	}
	// An explicit billing mode is authoritative for the merged route. In
	// particular, a later `free` configuration must not leave an earlier paid
	// price behind, otherwise the route's intended free policy can be lost
	// before request billing gets a chance to enforce it.
	if mode := llmpool.NormalizeBillingMode(src.BillingMode); mode != "" {
		dst.BillingMode = mode
		if mode == llmpool.BillingModeFree {
			dst.TokenPricing = src.TokenPricing
		}
	}
	if src.TokenPricing.HasCreditPricing() {
		dst.TokenPricing = src.TokenPricing
	}
	if src.TokenPricingOverride {
		dst.TokenPricingOverride = true
	}
	return dst
}
func containsNormalizedString(items []string, target string) bool {
	needle := strings.ToLower(strings.TrimSpace(target))
	if needle == "" {
		return false
	}
	for _, item := range items {
		if strings.ToLower(strings.TrimSpace(item)) == needle {
			return true
		}
	}
	return false
}

func (r *Registry) ensureBuiltinModelServiceGroups() {
	if r == nil {
		return
	}
	for i := range r.ModelServiceGroups {
		if strings.EqualFold(strings.TrimSpace(r.ModelServiceGroups[i].ID), DefaultModelServiceGroupID) {
			r.ModelServiceGroups[i].ID = DefaultModelServiceGroupID
			if strings.TrimSpace(r.ModelServiceGroups[i].Name) == "" {
				r.ModelServiceGroups[i].Name = DefaultModelServiceGroupName
			}
			r.ModelServiceGroups[i].Description = DefaultModelServiceGroupDesc
			r.ModelServiceGroups[i].Models = nil
			return
		}
	}
	r.ModelServiceGroups = append([]ModelServiceGroup{{
		ID:          DefaultModelServiceGroupID,
		Name:        DefaultModelServiceGroupName,
		Description: DefaultModelServiceGroupDesc,
		Models:      nil,
	}}, r.ModelServiceGroups...)
}

func IsBuiltinModelServiceGroupID(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), DefaultModelServiceGroupID)
}

// SystemDefaultServiceGroupIDOrFree returns the effective system default group
// id, always preferring the reserved system-free group when present.
func (r *Registry) SystemDefaultServiceGroupIDOrFree() string {
	if r == nil {
		return SystemFreeServiceGroupID
	}
	if r.FindModelServiceGroup(SystemFreeServiceGroupID) != nil {
		return SystemFreeServiceGroupID
	}
	id := strings.TrimSpace(r.SystemDefaultServiceGroupID)
	if id != "" && r.FindModelServiceGroup(id) != nil {
		return id
	}
	return SystemFreeServiceGroupID
}

func (r *Registry) FindModelServiceGroup(id string) *ModelServiceGroup {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	for i := range r.ModelServiceGroups {
		if strings.EqualFold(strings.TrimSpace(r.ModelServiceGroups[i].ID), id) {
			return &r.ModelServiceGroups[i]
		}
	}
	return nil
}

func (r *Registry) AccessPolicyForServiceGroup(id string) string {
	group := r.FindModelServiceGroup(id)
	if group == nil {
		return AccessPolicyFree
	}
	return NormalizeAccessPolicy(group.AccessPolicy)
}

// PurgeOrphanedServiceGroupReferences removes all references to service group IDs
// that no longer exist in ModelServiceGroups. This is called when a service group
// definition is deleted to ensure no orphaned references remain in bindings, grants, etc.
// Returns true if any references were removed.
func (r *Registry) PurgeOrphanedServiceGroupReferences() bool {
	if r == nil {
		return false
	}
	changed := false

	// filterIDs returns a new slice only if orphaned IDs are found; otherwise returns the original.
	filterIDs := func(ids []string) []string {
		for i, id := range ids {
			if r.FindModelServiceGroup(id) == nil {
				// Found first orphan — allocate output and copy valid prefix.
				out := make([]string, i, len(ids))
				copy(out, ids[:i])
				for _, remaining := range ids[i+1:] {
					if r.FindModelServiceGroup(remaining) != nil {
						out = append(out, remaining)
					}
				}
				changed = true
				return out
			}
		}
		return ids // no orphans
	}

	// Clean GlobalServiceGroupIDs.
	r.GlobalServiceGroupIDs = filterIDs(r.GlobalServiceGroupIDs)

	// Clean SystemDefaultServiceGroupID.
	if strings.TrimSpace(r.SystemDefaultServiceGroupID) != "" && r.FindModelServiceGroup(r.SystemDefaultServiceGroupID) == nil {
		r.SystemDefaultServiceGroupID = ""
		changed = true
	}

	// Clean DefaultNewUserServiceGroups.
	r.DefaultNewUserServiceGroups = filterIDs(r.DefaultNewUserServiceGroups)
	// Clean the new-user rate-limit card independently. Its groups are an
	// entitlement overlay, not ordinary default bindings, so keep this list
	// separate from DefaultNewUserServiceGroups.
	r.DefaultNewUserLimitCard.ServiceGroupIDs = filterIDs(r.DefaultNewUserLimitCard.ServiceGroupIDs)

	// Clean GroupBindings.
	n := 0
	for i := range r.GroupBindings {
		r.GroupBindings[i].ServiceGroupIDs = filterIDs(r.GroupBindings[i].ServiceGroupIDs)
		if len(r.GroupBindings[i].ServiceGroupIDs) > 0 {
			r.GroupBindings[n] = r.GroupBindings[i]
			n++
		} else {
			changed = true
		}
	}
	r.GroupBindings = r.GroupBindings[:n]

	// Clean UserBindings. A binding may exist only to pin loop roles, the same
	// case mergeUserBindings keeps. Dropping it when the last service group
	// disappears erases that pin on the next admin save.
	n = 0
	for i := range r.UserBindings {
		r.UserBindings[i].ServiceGroupIDs = filterIDs(r.UserBindings[i].ServiceGroupIDs)
		if len(r.UserBindings[i].ServiceGroupIDs) > 0 || r.UserBindings[i].KeepsRolePin() {
			r.UserBindings[n] = r.UserBindings[i]
			n++
			continue
		}
		changed = true
	}
	r.UserBindings = r.UserBindings[:n]

	// Clean Cards.
	for i := range r.Cards {
		r.Cards[i].ServiceGroupIDs = filterIDs(r.Cards[i].ServiceGroupIDs)
	}

	// Clean Grants — remove grants referencing non-existent service groups.
	n = 0
	for i := range r.Grants {
		if strings.TrimSpace(r.Grants[i].ServiceGroupID) == "" || r.FindModelServiceGroup(r.Grants[i].ServiceGroupID) != nil {
			r.Grants[n] = r.Grants[i]
			n++
		} else {
			changed = true
		}
	}
	r.Grants = r.Grants[:n]

	return changed
}

// PruneProviders removes the given provider IDs from every model service
// group: each model's ProviderIDs and ProviderConfigs entries that reference
// a removed provider are dropped, and the per-model derived fields are
// rebuilt from the surviving provider configs. Models left without any
// provider are kept (empty models are retained and groups are never
// deleted), matching the HubCenter-side convention. Returns true when any
// group configuration changed.
func (r *Registry) PruneProviders(providerIDs []string) bool {
	if r == nil || len(providerIDs) == 0 {
		return false
	}
	remove := make(map[string]struct{}, len(providerIDs))
	for _, id := range providerIDs {
		key := strings.ToLower(strings.TrimSpace(id))
		if key != "" {
			remove[key] = struct{}{}
		}
	}
	if len(remove) == 0 {
		return false
	}
	changed := false
	for i := range r.ModelServiceGroups {
		g := &r.ModelServiceGroups[i]
		for j := range g.Models {
			if g.Models[j].pruneProviders(remove) {
				changed = true
			}
		}
	}
	return changed
}

func (m *ModelServiceModel) pruneProviders(remove map[string]struct{}) bool {
	changed := false
	ids := make([]string, 0, len(m.ProviderIDs))
	for _, id := range m.ProviderIDs {
		if _, ok := remove[strings.ToLower(strings.TrimSpace(id))]; ok {
			changed = true
			continue
		}
		ids = append(ids, id)
	}
	configs := make([]ModelServiceProviderConfig, 0, len(m.ProviderConfigs))
	for _, cfg := range m.ProviderConfigs {
		if _, ok := remove[strings.ToLower(strings.TrimSpace(cfg.ProviderID))]; ok {
			changed = true
			continue
		}
		configs = append(configs, cfg)
	}
	if !changed {
		return false
	}
	m.ProviderIDs = ids
	m.ProviderConfigs = configs
	m.normalizeProviderConfigs()
	return true
}

// PruneProvidersFromGroups loads the LLM service registry, drops the given
// provider IDs from all model service groups, and persists the registry only
// when something changed. Callers pass a tenant-scoped settings repository so
// only that tenant's service groups are pruned.
func PruneProvidersFromGroups(ctx context.Context, system SystemSettingsRepository, providerIDs []string) (bool, error) {
	if system == nil || len(providerIDs) == 0 {
		return false, nil
	}
	reg, err := LoadRegistry(ctx, system)
	if err != nil {
		return false, err
	}
	if !reg.PruneProviders(providerIDs) {
		return false, nil
	}
	return true, SaveRegistry(ctx, system, reg)
}

func (r *Registry) FindCardByCode(code string) (*RechargeCard, int) {
	hash := HashCode(code)
	for i := range r.Cards {
		if r.Cards[i].CodeHash == hash {
			return &r.Cards[i], i
		}
	}
	return nil, -1
}

func (r *Registry) FindCardByID(id string) (*RechargeCard, int) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, -1
	}
	for i := range r.Cards {
		if strings.EqualFold(strings.TrimSpace(r.Cards[i].ID), id) {
			return &r.Cards[i], i
		}
	}
	return nil, -1
}

func NormalizeAccessPolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case AccessPolicyGrantRequired:
		return AccessPolicyGrantRequired
	default:
		return AccessPolicyFree
	}
}

func normalizeStringSlice(items []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func normalizeUserID(userID string) string {
	return strings.TrimSpace(userID)
}

func HashCode(code string) string {
	sum := sha256.Sum256([]byte(NormalizeCardCode(code)))
	return hex.EncodeToString(sum[:])
}

func NormalizeCardCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

func ValidateCardCode(code string) error {
	code = NormalizeCardCode(code)
	if len(code) != CardCodeLength {
		return fmt.Errorf("redeem code must be %d letters or digits", CardCodeLength)
	}
	for _, ch := range code {
		if (ch >= '0' && ch <= '9') || (ch >= 'A' && ch <= 'Z') {
			continue
		}
		return fmt.Errorf("redeem code must contain only letters or digits")
	}
	return nil
}

func GenerateCardCode() (string, error) {
	buf := make([]byte, CardCodeLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, CardCodeLength)
	for i, b := range buf {
		out[i] = cardCodeAlphabet[int(b)%len(cardCodeAlphabet)]
	}
	return string(out), nil
}

func NewID(prefix string) string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return prefix + "-fallback"
	}
	return prefix + "-" + strings.ToLower(hex.EncodeToString(buf))
}

var _ SystemSettingsRepository = (store.SystemSettingsRepository)(nil)
