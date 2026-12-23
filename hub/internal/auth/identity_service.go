package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/mail"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

var (
	ErrInvalidEmail               = errors.New("invalid email")
	ErrEmailBlocked               = errors.New("email blocked")
	ErrInvalidPhoneNumber         = errors.New("invalid phone number")
	ErrInvalidUserCredentials     = errors.New("invalid user credentials")
	ErrMachineUnauthorized        = errors.New("machine unauthorized")
	ErrInvitationCodeRequired     = errors.New("invitation code is required")
	ErrInvalidInvitationCode      = errors.New("invalid or used invitation code")
	ErrInvitationExpired          = errors.New("invitation code has expired")
	ErrRegistrationDisabled       = errors.New("new user registration is disabled for this tenant")
	ErrEmailDomainNotAllowed      = errors.New("email domain is not allowed for this tenant")
	ErrTenantNotFound             = errors.New("tenant not found")
	ErrTenantInactive             = errors.New("tenant is inactive")
	ErrUserAlreadyRegistered      = errors.New("user is already registered")
	ErrReservedSystemAccount      = errors.New("sys_user is a reserved system account")
	ErrRoutedToAnotherHub         = errors.New("email is routed to another hub")
	identitySNCounter             atomic.Uint64
	tenantEmailDomainPattern      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	verifiedPhoneRouteRetryDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}
)

// InvitationCodeValidator abstracts the invitation code service to avoid circular imports.
type InvitationCodeValidator interface {
	IsRequired(ctx context.Context) (bool, error)
	IsRequiredForTenant(ctx context.Context, tenantID string) (bool, error)
	ValidateAndConsume(ctx context.Context, code string, email string) error
	ValidateAndConsumeForTenant(ctx context.Context, tenantID string, code string, email string) error
	CheckExpiry(ctx context.Context, email string) (bool, *time.Time, error)
	CheckExpiryForTenant(ctx context.Context, tenantID string, email string) (bool, *time.Time, error)
}

type invitationCodeGrantProvider interface {
	GetCodeByTenantEmail(ctx context.Context, tenantID, email string) (*store.InvitationCode, error)
}

// invitationEmailAdmission is optional. A validator that implements it lets a
// real invitation code skip the tenant email-domain allowlist. The check does
// not consume the code.
type invitationEmailAdmission interface {
	AdmitsEmailForTenant(ctx context.Context, tenantID, code, email string) (bool, error)
}

// invitationPlacement is optional. When a validator implements it, a code this
// hub can honor places the address on the code's own tenant. A stale or empty
// tenant hint must not hide the code. The check does not consume the code.
type invitationPlacement interface {
	PlacementForEmail(ctx context.Context, tenantID, code, email string) (placedTenant string, admitted bool, err error)
}

// LoginNotifier sends login confirmation links to bound IM channels.
type LoginNotifier interface {
	BroadcastLoginLink(ctx context.Context, email, confirmURL string) []string
	BroadcastLoginLinkForTenant(ctx context.Context, tenantID, email, confirmURL string) []string
}

// UserRouteSyncer pushes confirmed user-to-hub bindings to Hub Center when available.
type UserRouteSyncer interface {
	SyncUserRoute(ctx context.Context, email string, tenantIDOpt ...string) error
	// SyncUserRouteReplaceAll is like SyncUserRoute but removes ALL existing routes
	// for this email on HubCenter before creating the new one. Used after invitation-
	// code enrollment to fully migrate the user to the new Hub.
	SyncUserRouteReplaceAll(ctx context.Context, email string, tenantIDOpt ...string) error
}

type UserRouteValidator interface {
	AllowsUserRoute(ctx context.Context, email string, tenantIDOpt ...string) (bool, string, error)
}

// UserRouteTenantResolver asks the route plane WHERE an identity lives: which
// Hub owns it and which tenant on that Hub. The HubCenter client implements
// it; the mbot login layers it under the local scans so a contact never has
// to answer the workspace question.
type UserRouteTenantResolver interface {
	ResolveUserRouteTenant(ctx context.Context, contact string) (hubID string, tenantID string, err error)
}

type userIdentityReassigner interface {
	ReassignIdentity(ctx context.Context, tenantID, identityType, value, userID string, verified bool, verifiedAt time.Time) error
}

// referralUserRegistrationCreator is implemented by the SQLite user
// repository. Keeping it as an optional capability preserves the general
// UserRepository abstraction while allowing browser referral registration to
// make user creation and attribution one database transaction.
type referralUserRegistrationCreator interface {
	CreateReferralUserWithAttribution(ctx context.Context, user *store.User, extraIdentity *store.UserIdentity, referral *store.UserReferral) error
}

const (
	systemKeyEnrollmentMode      = "identity_enrollment_mode"
	systemKeyPublicBaseURL       = "server_public_base_url"
	systemKeyCenterRegistration  = "center_registration"
	defaultMobileOfficialLLMMode = "maclaw_official"
	loginTokenPurposeLogin       = "login"
	loginTokenPurposeVerifyEmail = "registration_email_verification"
)

type EnrollmentResult struct {
	Status       string `json:"status"`
	TenantID     string `json:"tenant_id,omitempty"`
	TenantName   string `json:"tenant_name,omitempty"`
	Message      string `json:"message,omitempty"`
	UserID       string `json:"user_id,omitempty"`
	Email        string `json:"email,omitempty"`
	PhoneNumber  string `json:"phone_number,omitempty"`
	SN           string `json:"sn,omitempty"`
	MachineID    string `json:"machine_id,omitempty"`
	MachineToken string `json:"machine_token,omitempty"`
	ViewerToken  string `json:"viewer_token,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
}

// EnrollOption allows passing optional parameters to StartEnrollment.
type EnrollOption func(*enrollOptions)

type enrollOptions struct {
	Language              string
	PhoneVerified         bool
	EmailVerified         bool
	SkipEmailVerification bool
}

// WithLanguage sets the UI language for registration emails.
func WithLanguage(lang string) EnrollOption {
	return func(o *enrollOptions) { o.Language = lang }
}

func WithPhoneVerifiedRegistration() EnrollOption {
	return func(o *enrollOptions) { o.PhoneVerified = true }
}

func WithEmailVerifiedRegistration() EnrollOption {
	return func(o *enrollOptions) { o.EmailVerified = true }
}

// WithEmailVerificationSkipped records that a separate enrollment policy has
// authorized registration without an email proof. It must not mark the email
// address verified or grant email-verification benefits.
func WithEmailVerificationSkipped() EnrollOption {
	return func(o *enrollOptions) { o.SkipEmailVerification = true }
}

// ValidateEmailEnrollment applies the same routing and tenant policy checks used
// by enrollment before an unauthenticated verification email is sent.
func (s *IdentityService) ValidateEmailEnrollment(ctx context.Context, email string) error {
	return s.ValidateEmailEnrollmentWithInvitation(ctx, email, "")
}

// ValidateEmailEnrollmentWithInvitation is ValidateEmailEnrollment for a client
// that already holds an invitation code. A code this hub can honor skips the
// tenant email-domain allowlist and any pre-existing email route: the code is
// an explicit placement onto the code's tenant. The code is not consumed here.
// A non-empty code this hub cannot honor is ErrInvalidInvitationCode for a new
// address. It is not reported as a domain rejection. Lookup runs after that
// placement, so an existing account on the code's tenant still receives a
// login code. A code that does not admit leaves the requested tenant in place
// so an account there can still sign in.
func (s *IdentityService) ValidateEmailEnrollmentWithInvitation(ctx context.Context, email, invitationCode string) error {
	email = normalizeEmail(email)
	if email == "" {
		return ErrInvalidEmail
	}
	tenantID := tenantIDFromContext(ctx)
	code := strings.TrimSpace(invitationCode)
	admitted := false
	if code != "" {
		placed, ok, err := s.invitationPlacement(ctx, tenantID, code, email)
		if err != nil {
			return err
		}
		admitted = ok
		if ok {
			placed = strings.TrimSpace(placed)
			if placed != "" && placed != tenantID {
				tenantID = placed
				ctx = WithTenant(ctx, placed)
			}
		}
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return err
	}
	if err := s.ensureEmailAllowed(ctx, email); err != nil {
		return err
	}
	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, email)
	if err != nil {
		return err
	}
	if user != nil {
		return nil
	}
	if code != "" {
		if !admitted {
			return ErrInvalidInvitationCode
		}
		return nil
	}
	if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, email); err != nil {
		return err
	}
	return s.ensureUserRouteAllowed(ctx, email)
}

// ResolveInvitationPlacement reports the tenant a non-empty invitation code
// places email on. admitted is false when the code is unknown or bound to
// another address. Callers keep their own tenant when admitted is false or
// the placed tenant is empty. The check does not consume the code.
func (s *IdentityService) ResolveInvitationPlacement(ctx context.Context, tenantID, code, email string) (string, bool, error) {
	return s.invitationPlacement(ctx, tenantID, code, normalizeEmail(email))
}

func (s *IdentityService) invitationPlacement(ctx context.Context, tenantID, code, email string) (string, bool, error) {
	if s == nil || s.invitationSvc == nil || strings.TrimSpace(code) == "" {
		return "", false, nil
	}
	if placer, ok := s.invitationSvc.(invitationPlacement); ok {
		return placer.PlacementForEmail(ctx, tenantID, code, email)
	}
	admitted, err := s.invitationAdmitsEmail(ctx, tenantID, code, email)
	if err != nil || !admitted {
		return "", false, err
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	return tenantID, true, nil
}

func (s *IdentityService) invitationAdmitsEmail(ctx context.Context, tenantID, code, email string) (bool, error) {
	if s == nil || s.invitationSvc == nil || strings.TrimSpace(code) == "" {
		return false, nil
	}
	admitter, ok := s.invitationSvc.(invitationEmailAdmission)
	if !ok {
		return false, nil
	}
	return admitter.AdmitsEmailForTenant(ctx, tenantID, code, email)
}

// placeInvitationTenant moves enrollment onto the code's tenant when this hub
// can honor the code. A code that does not admit leaves the request tenant in
// place so an existing account there can still sign in.
func (s *IdentityService) placeInvitationTenant(ctx context.Context, tenantID, code, email string) (context.Context, string, error) {
	placed, admitted, err := s.invitationPlacement(ctx, tenantID, code, email)
	if err != nil || !admitted {
		return ctx, tenantID, err
	}
	placed = strings.TrimSpace(placed)
	if placed == "" || placed == tenantID {
		return ctx, tenantID, nil
	}
	return WithTenant(ctx, placed), placed, nil
}

func (s *IdentityService) emailBoundToInvitation(ctx context.Context, tenantID, email string) (bool, error) {
	if s == nil || s.invitationSvc == nil {
		return false, nil
	}
	provider, ok := s.invitationSvc.(invitationCodeGrantProvider)
	if !ok {
		return false, nil
	}
	code, err := provider.GetCodeByTenantEmail(ctx, tenantID, email)
	if err != nil || code == nil {
		return false, err
	}
	return true, nil
}

// TenantAllowsNewUserRegistration exposes the tenant policy for public flows
// that need to decide whether showing a registration form is appropriate.
// Creation methods still enforce the same check, so this is not an authority
// boundary on its own.
func (s *IdentityService) TenantAllowsNewUserRegistration(ctx context.Context) (bool, error) {
	return s.tenantAllowsNewUserRegistration(ctx, tenantIDFromContext(ctx))
}

func (s *IdentityService) TenantDisplayName(ctx context.Context, tenantID string) string {
	tenantID = normalizeTenantIDValue(tenantID)
	if s == nil || s.tenants == nil {
		return tenantID
	}
	tenant, err := s.tenants.GetByID(ctx, tenantID)
	if err != nil || tenant == nil {
		return tenantID
	}
	if name := strings.TrimSpace(tenant.Name); name != "" {
		return name
	}
	if slug := strings.TrimSpace(tenant.Slug); slug != "" {
		return slug
	}
	return tenantID
}

type EmailLoginRequestResult struct {
	Status       string         `json:"status"`
	TenantID     string         `json:"tenant_id,omitempty"`
	Message      string         `json:"message,omitempty"`
	PollID       string         `json:"poll_id,omitempty"`
	SentTo       string         `json:"sent_to,omitempty"`
	HubURL       string         `json:"hub_url,omitempty"`
	HubID        string         `json:"hub_id,omitempty"`
	HubCenterURL string         `json:"hubcenter_url,omitempty"`
	Hub          *EmailLoginHub `json:"hub,omitempty"`
	LLM          *EmailLoginLLM `json:"llm,omitempty"`
}

type EmailPollResult struct {
	Status       string          `json:"status"`
	TenantID     string          `json:"tenant_id,omitempty"`
	AccessToken  string          `json:"access_token,omitempty"`
	ExpiresIn    int             `json:"expires_in,omitempty"`
	Email        string          `json:"email,omitempty"`
	PhoneNumber  string          `json:"phone_number,omitempty"`
	SN           string          `json:"sn,omitempty"`
	HubURL       string          `json:"hub_url,omitempty"`
	HubID        string          `json:"hub_id,omitempty"`
	HubCenterURL string          `json:"hubcenter_url,omitempty"`
	Hub          *EmailLoginHub  `json:"hub,omitempty"`
	User         *EmailLoginUser `json:"user,omitempty"`
	LLM          *EmailLoginLLM  `json:"llm,omitempty"`
}

type EmailLoginHub struct {
	ID      string `json:"id,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
	URL     string `json:"url,omitempty"`
}

type EmailLoginUser struct {
	TenantID    string `json:"tenant_id,omitempty"`
	Email       string `json:"email,omitempty"`
	PhoneNumber string `json:"phone_number,omitempty"`
	SN          string `json:"sn,omitempty"`
}

type EmailLoginLLM struct {
	Mode            string `json:"mode"`
	AuthorizationID string `json:"authorization_id,omitempty"`
}

type SystemSettingsRepository interface {
	Set(ctx context.Context, key, valueJSON string) error
	Get(ctx context.Context, key string) (string, error)
}

type tenantContextKey struct{}

func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantContextKey{}, normalizeTenantIDValue(tenantID))
}

func TenantIDFromContext(ctx context.Context) string {
	return tenantIDFromContext(ctx)
}

func tenantIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return store.DefaultTenantID
	}
	if tenantID, ok := ctx.Value(tenantContextKey{}).(string); ok {
		return normalizeTenantIDValue(tenantID)
	}
	return store.DefaultTenantID
}

func normalizeTenantIDValue(tenantID string) string {
	return store.NormalizeTenantID(tenantID)
}

type MachinePrincipal struct {
	TenantID         string
	UserID           string
	MachineID        string
	ClientInstanceID string
	// FencingToken is supplied only on cloud-workspace write requests. It is
	// intentionally not part of the machine credential: the Hub issues it
	// when a writer lease is acquired and validates it against that lease.
	FencingToken int64
}

type MachineMetadata struct {
	Name                 string
	Platform             string
	Hostname             string
	Arch                 string
	AppVersion           string
	HeartbeatIntervalSec int
}

const ViewerKindLLMEndpointAPIKey = "llm_endpoint_api_key"

type ViewerPrincipal struct {
	TenantID       string
	UserID         string
	Email          string
	Kind           string
	ServiceGroupID string
	APIKeyID       string
}

func (p *ViewerPrincipal) IsLLMEndpointAPIKey() bool {
	return p != nil && p.Kind == ViewerKindLLMEndpointAPIKey
}

type IdentityService struct {
	users                   store.UserRepository
	enrollments             store.EnrollmentRepository
	blocks                  store.EmailBlocklistRepository
	machines                store.MachineRepository
	viewerTok               store.ViewerTokenRepository
	loginTok                store.LoginTokenRepository
	tenants                 store.TenantRepository
	settings                SystemSettingsRepository
	invitationSvc           InvitationCodeValidator
	enrollmentMode          string
	allowSelfEnroll         bool
	mailer                  mail.Mailer
	publicBaseURL           string
	loginNotifier           LoginNotifier
	userRouteSyncer         UserRouteSyncer
	userRouteValidator      UserRouteValidator
	userRouteTenantResolver UserRouteTenantResolver
}

func (s *IdentityService) UsersRepo() store.UserRepository {
	if s == nil {
		return nil
	}
	return s.users
}

func (s *IdentityService) MachinesRepo() store.MachineRepository {
	if s == nil {
		return nil
	}
	return s.machines
}

func (s *IdentityService) EnrollmentsRepo() store.EnrollmentRepository {
	if s == nil {
		return nil
	}
	return s.enrollments
}

func (s *IdentityService) ViewerTokensRepo() store.ViewerTokenRepository {
	if s == nil {
		return nil
	}
	return s.viewerTok
}

func (s *IdentityService) UpdateMachineMetadata(ctx context.Context, machineID string, metadata MachineMetadata) error {
	if s == nil || s.machines == nil || strings.TrimSpace(machineID) == "" {
		return nil
	}
	return s.machines.UpdateMetadata(ctx, machineID, store.MachineMetadata{
		Name:                 strings.TrimSpace(metadata.Name),
		Platform:             strings.TrimSpace(metadata.Platform),
		Hostname:             strings.TrimSpace(metadata.Hostname),
		Arch:                 strings.TrimSpace(metadata.Arch),
		AppVersion:           strings.TrimSpace(metadata.AppVersion),
		HeartbeatIntervalSec: metadata.HeartbeatIntervalSec,
	})
}

func NewIdentityService(
	users store.UserRepository,
	enrollments store.EnrollmentRepository,
	blocks store.EmailBlocklistRepository,
	machines store.MachineRepository,
	viewerTok store.ViewerTokenRepository,
	loginTok store.LoginTokenRepository,
	settings SystemSettingsRepository,
	invitationSvc InvitationCodeValidator,
	enrollmentMode string,
	allowSelfEnroll bool,
	mailer mail.Mailer,
	publicBaseURL string,
) *IdentityService {
	return &IdentityService{
		users:           users,
		enrollments:     enrollments,
		blocks:          blocks,
		machines:        machines,
		viewerTok:       viewerTok,
		loginTok:        loginTok,
		settings:        settings,
		invitationSvc:   invitationSvc,
		enrollmentMode:  normalizeEnrollmentMode(enrollmentMode),
		allowSelfEnroll: allowSelfEnroll,
		mailer:          mailer,
		publicBaseURL:   strings.TrimRight(publicBaseURL, "/"),
	}
}

func (s *IdentityService) SetTenantRepository(tenants store.TenantRepository) {
	if s == nil {
		return
	}
	s.tenants = tenants
}

// SetLoginNotifier wires the cross-IM login link broadcaster.
// Called from bootstrap after the IM Adapter is fully assembled.
func (s *IdentityService) SetLoginNotifier(n LoginNotifier) {
	s.loginNotifier = n
}

func (s *IdentityService) SetUserRouteSyncer(syncer UserRouteSyncer) {
	s.userRouteSyncer = syncer
	s.userRouteValidator = nil
	s.userRouteTenantResolver = nil
	if validator, ok := syncer.(UserRouteValidator); ok {
		s.userRouteValidator = validator
	}
	if resolver, ok := syncer.(UserRouteTenantResolver); ok {
		s.userRouteTenantResolver = resolver
	}
}

// ResolveUserRouteTenant asks the route plane where this contact lives: the
// Hub that owns it and the tenant on that Hub. Returns ok=false when the
// route plane has no answer (no center, not registered, no route, center
// error) — callers fall back to their local scans. A route that points at
// ANOTHER hub is not an error here: the caller decides what a foreign hub
// means (the mbot login reports 409 EMAIL_ROUTED_TO_ANOTHER_HUB).
func (s *IdentityService) ResolveUserRouteTenant(ctx context.Context, contact string) (hubID string, tenantID string, ok bool, err error) {
	if s == nil || s.userRouteTenantResolver == nil {
		return "", "", false, nil
	}
	hub, tenant, err := s.userRouteTenantResolver.ResolveUserRouteTenant(ctx, contact)
	if err != nil {
		return "", "", false, err
	}
	return hub, tenant, true, nil
}

func (s *IdentityService) ensureUserRouteAllowed(ctx context.Context, email string) error {
	if s == nil || s.userRouteValidator == nil || strings.TrimSpace(email) == "" {
		return nil
	}
	allowed, targetHubID, err := s.userRouteValidator.AllowsUserRoute(ctx, email, tenantIDFromContext(ctx))
	if err != nil || allowed {
		return err
	}
	if strings.TrimSpace(targetHubID) != "" {
		return fmt.Errorf("%w: %s", ErrRoutedToAnotherHub, targetHubID)
	}
	return ErrRoutedToAnotherHub
}

func (s *IdentityService) CanRegisterUserRoute(ctx context.Context, email string) error {
	return s.ensureUserRouteAllowed(ctx, email)
}

func (s *IdentityService) syncUserRoute(ctx context.Context, email string) {
	if s == nil || s.userRouteSyncer == nil || strings.TrimSpace(email) == "" {
		return
	}
	if s.userRouteValidator != nil {
		allowed, _, err := s.userRouteValidator.AllowsUserRoute(ctx, email, tenantIDFromContext(ctx))
		if err != nil || !allowed {
			return
		}
	}
	_ = s.userRouteSyncer.SyncUserRoute(ctx, email, tenantIDFromContext(ctx))
}

// replaceUserRouteForInvitation moves the account onto this hub. An accepted
// invitation is an explicit placement, so it does not consult the ordinary
// route allow-check, which would keep a public mailbox on the official hub.
func (s *IdentityService) replaceUserRouteForInvitation(ctx context.Context, email string) {
	if s == nil || s.userRouteSyncer == nil || strings.TrimSpace(email) == "" {
		return
	}
	if err := s.userRouteSyncer.SyncUserRouteReplaceAll(ctx, email, tenantIDFromContext(ctx)); err != nil {
		log.Printf("[enrollment] SyncUserRouteReplaceAll failed for %s: %v (route may still point to old hub)", email, err)
	}
}

func (s *IdentityService) StartEnrollment(ctx context.Context, email, machineName, platform, clientID, invitationCode string, opts ...EnrollOption) (*EnrollmentResult, error) {
	email = normalizeEmail(email)
	tenantID := tenantIDFromContext(ctx)
	var eopts enrollOptions
	for _, opt := range opts {
		opt(&eopts)
	}
	if email == "" {
		return nil, ErrInvalidEmail
	}
	if err := rejectReservedSystemAccount(email); err != nil {
		return nil, err
	}
	if strings.TrimSpace(invitationCode) != "" {
		var placeErr error
		ctx, tenantID, placeErr = s.placeInvitationTenant(ctx, tenantID, invitationCode, email)
		if placeErr != nil {
			return nil, placeErr
		}
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return nil, err
	}
	if err := s.ensureEmailAllowed(ctx, email); err != nil {
		return nil, err
	}

	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, email)
	if err != nil {
		return nil, err
	}

	// Expiry check for existing users
	invitationRebind := false
	if user != nil && s.invitationSvc != nil {
		expired, expiresAt, _ := s.invitationSvc.CheckExpiryForTenant(ctx, tenantID, email)
		if expired {
			if strings.TrimSpace(invitationCode) != "" {
				// Expired user provided a new invitation code - rebind
				if err := s.invitationSvc.ValidateAndConsumeForTenant(ctx, tenantID, invitationCode, email); err != nil {
					return nil, ErrInvalidInvitationCode
				}
				if err := s.grantInvitationCodeLLMServiceForUser(ctx, tenantID, user.ID, email); err != nil {
					return nil, err
				}
				invitationRebind = true
				// Continue normal enrollment flow
			} else {
				// Expired and no new code provided
				result := &EnrollmentResult{
					Status:   "invitation_expired",
					TenantID: tenantID,
					Message:  "invitation code has expired",
					Email:    email,
				}
				if expiresAt != nil {
					result.ExpiresAt = expiresAt.Format(time.RFC3339)
				}
				return result, ErrInvitationExpired
			}
		}
	}

	// Invitation code validation - only required for new users. A code this hub
	// can honor is an explicit placement onto the hub, so the tenant email
	// domain allowlist and a pre-existing email route do not apply. The route
	// is rewritten after the account is created.
	invitationAccepted := false
	if user == nil && s.invitationSvc != nil {
		required, err := s.invitationSvc.IsRequiredForTenant(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		code := strings.TrimSpace(invitationCode)
		if code != "" {
			admitted, err := s.invitationAdmitsEmail(ctx, tenantID, code, email)
			if err != nil {
				return nil, err
			}
			if !admitted {
				return nil, ErrInvalidInvitationCode
			}
			if err := s.invitationSvc.ValidateAndConsumeForTenant(ctx, tenantID, code, email); err != nil {
				return nil, ErrInvalidInvitationCode
			}
			invitationAccepted = true
		} else if required {
			return nil, ErrInvitationCodeRequired
		}
	}
	if user == nil && !invitationAccepted {
		if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, email); err != nil {
			return nil, err
		}
	}

	if user == nil {
		if !invitationAccepted {
			if err := s.ensureUserRouteAllowed(ctx, email); err != nil {
				return nil, err
			}
			allowed, err := s.tenantAllowsNewUserRegistration(ctx, tenantID)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, ErrRegistrationDisabled
			}
		}
		mode, err := s.enrollmentModeValue(ctx)
		if err != nil {
			return nil, err
		}
		switch mode {
		case "manual":
			return &EnrollmentResult{
				Status:   "manual_binding_required",
				TenantID: tenantID,
				Message:  "This hub requires manual binding before a machine can be enrolled",
				Email:    email,
			}, nil
		case "approval":
			return s.ensurePendingApprovalForTenant(ctx, tenantID, email, "Awaiting administrator approval before machine enrollment")
		default:
			if !s.allowSelfEnroll {
				return &EnrollmentResult{
					Status:   "manual_binding_required",
					TenantID: tenantID,
					Message:  "Self enrollment is disabled. Ask an administrator to generate an SN binding first",
					Email:    email,
				}, nil
			}
			user, err = s.createApprovedUserForTenantWithOptions(ctx, tenantID, email, true, invitationAccepted)
			if err != nil {
				return nil, err
			}
			// Send dedicated registration verification email (explains 70% bonus).
			// If sending fails, grant the benefit directly — don't penalize the user
			// for server-side email delivery issues.
			if eopts.PhoneVerified {
				_ = s.grantPhoneVerifiedBenefitForUser(ctx, user.ID, email)
			} else if eopts.EmailVerified {
				_ = s.grantEmailConfirmedBenefitForUser(ctx, user.ID, email)
				_ = s.users.MarkEmailVerified(ctx, tenantID, email)
			} else if !eopts.SkipEmailVerification {
				if _, notifyErr := s.sendRegistrationVerification(ctx, email, eopts.Language); notifyErr != nil {
					_ = s.grantEmailConfirmedBenefitForUser(ctx, user.ID, email)
					_ = s.users.MarkEmailVerified(ctx, tenantID, email)
				}
			}
		}
	}

	if user != nil && eopts.EmailVerified && strings.EqualFold(user.Email, email) && !user.EmailVerified {
		_ = s.grantEmailConfirmedBenefitForUser(ctx, user.ID, email)
		_ = s.users.MarkEmailVerified(ctx, tenantID, email)
	}

	// When a user was enrolled via invitation code, replace all existing routes
	// on HubCenter to point to this Hub. This ensures re-invitation to a new Hub
	// correctly overrides stale routes from the old Hub.
	if invitationAccepted || invitationRebind {
		s.replaceUserRouteForInvitation(ctx, email)
	}

	result, err := s.issueMachineForUser(ctx, user, machineName, platform, clientID)
	if err != nil {
		return nil, err
	}
	if result != nil && !strings.EqualFold(user.Email, email) {
		result.Email = email
	}
	if result != nil {
		phoneNumber, err := s.boundPhoneNumberForUser(ctx, user)
		if err != nil {
			log.Printf("[enrollment] lookup bound phone failed for user=%s tenant=%s: %v", user.ID, user.TenantID, err)
		} else {
			result.PhoneNumber = phoneNumber
		}
	}
	return result, nil
}

func (s *IdentityService) RequestEmailLogin(ctx context.Context, email string) (*EmailLoginRequestResult, error) {
	email = normalizeEmail(email)
	tenantID := tenantIDFromContext(ctx)
	if email == "" {
		return nil, ErrInvalidEmail
	}
	if err := rejectReservedSystemAccount(email); err != nil {
		return nil, err
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return nil, err
	}
	if err := s.ensureEmailAllowed(ctx, email); err != nil {
		return nil, err
	}

	user, matchedPrimaryEmail, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, email); err != nil {
			return nil, err
		}
		if err := s.ensureUserRouteAllowed(ctx, email); err != nil {
			return nil, err
		}
		allowed, err := s.tenantAllowsNewUserRegistration(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, ErrRegistrationDisabled
		}
		mode, err := s.enrollmentModeValue(ctx)
		if err != nil {
			return nil, err
		}
		switch mode {
		case "manual":
			return &EmailLoginRequestResult{
				Status:   "manual_binding_required",
				TenantID: tenantID,
				Message:  "This hub requires manual binding before email sign-in can be used",
			}, nil
		case "approval":
			result, err := s.ensurePendingApprovalForTenant(ctx, tenantID, email, "Awaiting administrator approval before email sign-in")
			if err != nil {
				return nil, err
			}
			// Create a login token with a long expiry so the login client can poll for approval.
			// When the admin approves the enrollment, the token will be consumed
			// and the poll will return "confirmed".
			pollResult, err := s.createLoginTokenForPoll(ctx, email, 24*time.Hour)
			if err != nil {
				return nil, err
			}
			return s.withMobileLoginRequestContext(ctx, &EmailLoginRequestResult{
				Status:   result.Status,
				TenantID: tenantID,
				Message:  result.Message,
				PollID:   pollResult.PollID,
			}), nil
		default:
			if !s.allowSelfEnroll {
				return &EmailLoginRequestResult{
					Status:   "manual_binding_required",
					TenantID: tenantID,
					Message:  "Self enrollment is disabled. Ask an administrator to generate an SN binding first",
				}, nil
			}
			user, err = s.createApprovedUserForTenant(ctx, tenantID, email)
			if err != nil {
				return nil, err
			}
			if s.mailer != nil {
				result, err := s.sendRegistrationVerification(ctx, email, "")
				if err != nil {
					return nil, err
				}
				return s.withMobileLoginRequestContext(ctx, result), nil
			}
		}
	}

	if user != nil && matchedPrimaryEmail && s.mailer != nil && !user.EmailVerified {
		result, err := s.sendRegistrationVerification(ctx, email, "")
		if err != nil {
			return nil, err
		}
		return s.withMobileLoginRequestContext(ctx, result), nil
	}

	// User exists and is active. Try to send a login email, but if the mailer
	// fails (network issues, misconfiguration, etc.) fall back to creating a
	// pre-consumed poll token so the login client can still auto-login via polling.
	result, err := s.createLoginTokenAndNotify(ctx, email)
	if err != nil && user.Status == "active" {
		// Email delivery failed, but the user is already approved.
		// Create a poll token and immediately consume it so the login client
		// poll returns "confirmed" right away.
		pollResult, pollErr := s.createLoginTokenForPoll(ctx, email, 15*time.Minute)
		if pollErr != nil {
			return nil, err // return original mailer error
		}
		s.consumePendingLoginToken(ctx, email)
		return s.withMobileLoginRequestContext(ctx, &EmailLoginRequestResult{
			Status:   "pending_email_confirmation",
			TenantID: tenantID,
			Message:  "Email delivery failed, but your account is approved. Please wait a moment.",
			PollID:   pollResult.PollID,
		}), nil
	}
	if result != nil {
		result = s.withMobileLoginRequestContext(ctx, result)
	}
	return result, err
}

func (s *IdentityService) lookupUserByTenantEmailOrIdentity(ctx context.Context, tenantID, email string) (*store.User, bool, error) {
	user, err := s.users.GetByTenantIdentity(ctx, tenantID, "email", email)
	if err != nil || user != nil {
		return user, user != nil && strings.EqualFold(user.Email, email), err
	}
	return nil, false, nil
}

// createLoginTokenAndNotify creates (or refreshes) a login token for the given
// email, sends the confirmation email if a mailer is configured, and returns
// the result with a poll_id so the client can poll for confirmation.
func (s *IdentityService) createLoginTokenAndNotify(ctx context.Context, email string) (*EmailLoginRequestResult, error) {
	tenantID := tenantIDFromContext(ctx)
	rawToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	rawPollToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}

	// Reuse existing pending login token if one exists (avoid creating duplicates).
	existing, err := s.loginTok.GetPendingByTenantEmail(ctx, tenantID, email)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Purpose != "" && existing.Purpose != loginTokenPurposeLogin {
		existing = nil
	}
	if existing != nil {
		// Refresh the token hashes so we can send a new confirm URL and return a new poll_id.
		if err := s.loginTok.RefreshToken(ctx, existing.ID, hashToken(rawToken), hashToken(rawPollToken)); err != nil {
			return nil, err
		}
	} else {
		now := time.Now()
		if err := s.loginTok.Create(ctx, &store.LoginToken{
			ID:            newID("lt"),
			TenantID:      tenantID,
			Email:         email,
			TokenHash:     hashToken(rawToken),
			PollTokenHash: hashToken(rawPollToken),
			Purpose:       loginTokenPurposeLogin,
			ExpiresAt:     now.Add(15 * time.Minute),
			CreatedAt:     now,
		}); err != nil {
			return nil, err
		}
	}

	confirmURL := s.buildConfirmURL(rawToken)
	var channels []string
	var emailErr error

	// 1. Send via email (best-effort - don't block IM delivery on email failure)
	if s.mailer != nil {
		if err := s.mailer.SendLoginConfirmation(store.WithTenant(ctx, tenantID), email, confirmURL); err != nil {
			emailErr = err
		} else {
			channels = append(channels, "email")
		}
	}

	// 2. Send to bound IM channels
	if s.loginNotifier != nil {
		imChannels := s.loginNotifier.BroadcastLoginLinkForTenant(ctx, tenantID, email, confirmURL)
		channels = append(channels, imChannels...)
	}

	// If no channel succeeded, return the email error (or a generic one).
	if len(channels) == 0 {
		if emailErr != nil {
			return nil, emailErr
		}
		// No mailer and no IM channels - dev mode fallback
		return s.withMobileLoginRequestContext(ctx, &EmailLoginRequestResult{
			Status:   "pending_email_confirmation",
			TenantID: tenantID,
			Message:  fmt.Sprintf("Use this confirm URL for development: %s", confirmURL),
			PollID:   rawPollToken,
		}), nil
	}

	sentTo := channels[0]
	for _, ch := range channels[1:] {
		sentTo += " + " + ch
	}
	return s.withMobileLoginRequestContext(ctx, &EmailLoginRequestResult{
		Status:   "pending_email_confirmation",
		TenantID: tenantID,
		Message:  fmt.Sprintf("Verification link sent to: %s", sentTo),
		PollID:   rawPollToken,
		SentTo:   sentTo,
	}), nil
}

// sendRegistrationVerification creates a verification token and sends a dedicated
// registration verification email (with language-appropriate content explaining
// the 70% bonus credits). This is distinct from SendLoginConfirmation which is
// a generic "click to sign in" email.
func (s *IdentityService) sendRegistrationVerification(ctx context.Context, email, language string) (*EmailLoginRequestResult, error) {
	tenantID := tenantIDFromContext(ctx)
	if s.mailer == nil {
		return nil, fmt.Errorf("mail delivery is not configured")
	}
	rawToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	tokenID := newID("lt")
	if err := s.loginTok.Create(ctx, &store.LoginToken{
		ID:            tokenID,
		TenantID:      tenantID,
		Email:         email,
		TokenHash:     hashToken(rawToken),
		PollTokenHash: "",
		Purpose:       loginTokenPurposeVerifyEmail,
		ExpiresAt:     now.Add(72 * time.Hour), // 3 days for registration verification (vs 15min for login)
		CreatedAt:     now,
	}); err != nil {
		return nil, err
	}

	// Use a direct GET endpoint for email verification — user clicks the link
	// and gets a success page immediately, no client frontend required.
	confirmURL := s.buildVerifyEmailURL(rawToken)
	verificationCode := registrationVerificationCode(rawToken)

	if err := s.mailer.SendRegistrationVerification(store.WithTenant(ctx, tenantID), email, confirmURL, verificationCode, language); err != nil {
		_ = s.loginTok.Consume(ctx, tokenID, time.Now())
		return nil, err
	}
	if err := s.consumePendingRegistrationVerificationTokens(ctx, tenantID, email, tokenID); err != nil {
		_ = s.loginTok.Consume(ctx, tokenID, time.Now())
		return nil, err
	}

	return &EmailLoginRequestResult{
		Status:   "pending_email_confirmation",
		TenantID: tenantID,
		Message:  "Registration verification email sent. Please open the email to view your verification code.",
		SentTo:   "email",
	}, nil
}

func (s *IdentityService) consumePendingRegistrationVerificationTokens(ctx context.Context, tenantID, email, exceptID string) error {
	if s == nil || s.loginTok == nil {
		return nil
	}
	latest, err := s.loginTok.GetPendingByTenantEmail(ctx, tenantID, email)
	if err != nil {
		return err
	}
	if latest == nil || latest.Purpose != loginTokenPurposeVerifyEmail {
		return nil
	}
	tokens, err := s.loginTok.ListPendingByTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, token := range tokens {
		if token == nil || token.ID == exceptID || token.Purpose != loginTokenPurposeVerifyEmail {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(token.Email), strings.TrimSpace(email)) {
			continue
		}
		if err := s.loginTok.Consume(ctx, token.ID, now); err != nil {
			return err
		}
	}
	return nil
}

// createLoginTokenForPoll creates (or refreshes) a login token for the given
// email with a custom expiry, without sending a confirmation email. This is
// used for approval-mode enrollments where the login client needs to poll until the
// admin approves.
func (s *IdentityService) createLoginTokenForPoll(ctx context.Context, email string, expiry time.Duration) (*EmailLoginRequestResult, error) {
	tenantID := tenantIDFromContext(ctx)
	rawPollToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	rawToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}

	existing, err := s.loginTok.GetPendingByTenantEmail(ctx, tenantID, email)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Purpose != "" && existing.Purpose != loginTokenPurposeLogin {
		existing = nil
	}
	if existing != nil {
		if err := s.loginTok.RefreshToken(ctx, existing.ID, hashToken(rawToken), hashToken(rawPollToken)); err != nil {
			return nil, err
		}
	} else {
		now := time.Now()
		if err := s.loginTok.Create(ctx, &store.LoginToken{
			ID:            newID("lt"),
			TenantID:      tenantID,
			Email:         email,
			TokenHash:     hashToken(rawToken),
			PollTokenHash: hashToken(rawPollToken),
			Purpose:       loginTokenPurposeLogin,
			ExpiresAt:     now.Add(expiry),
			CreatedAt:     now,
		}); err != nil {
			return nil, err
		}
	}

	return s.withMobileLoginRequestContext(ctx, &EmailLoginRequestResult{
		Status:   "pending_approval",
		TenantID: tenantID,
		PollID:   rawPollToken,
	}), nil
}

func (s *IdentityService) ConfirmEmailLogin(ctx context.Context, rawToken string) (string, *store.User, error) {
	loginToken, err := s.loginTok.GetByTokenHash(ctx, hashToken(rawToken))
	if err != nil {
		return "", nil, err
	}
	if loginToken == nil || loginToken.ConsumedAt != nil || time.Now().After(loginToken.ExpiresAt) {
		return "", nil, ErrInvalidUserCredentials
	}
	if loginToken.Purpose != "" && loginToken.Purpose != loginTokenPurposeLogin {
		return "", nil, ErrInvalidUserCredentials
	}

	ctx = WithTenant(ctx, loginToken.TenantID)
	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, loginToken.TenantID, loginToken.Email)
	if err != nil {
		return "", nil, err
	}
	if user == nil || user.Status != "active" {
		return "", nil, ErrInvalidUserCredentials
	}

	rawViewerToken, err := randomToken(32)
	if err != nil {
		return "", nil, err
	}
	now := time.Now()
	if err := s.viewerTok.Create(ctx, &store.ViewerToken{
		ID:        newID("vt"),
		TenantID:  user.TenantID,
		UserID:    user.ID,
		TokenHash: hashToken(rawViewerToken),
		ExpiresAt: now.Add(30 * 24 * time.Hour),
		CreatedAt: now,
	}); err != nil {
		return "", nil, err
	}
	if err := s.loginTok.Consume(ctx, loginToken.ID, now); err != nil {
		return "", nil, err
	}
	if err := s.grantEmailConfirmedBenefitForUser(ctx, user.ID, loginToken.Email); err != nil {
		return "", nil, err
	}
	if strings.EqualFold(user.Email, loginToken.Email) {
		_ = s.users.MarkEmailVerified(ctx, user.TenantID, user.Email)
	}
	s.syncUserRoute(ctx, loginToken.Email)

	if !strings.EqualFold(user.Email, loginToken.Email) {
		copyUser := *user
		copyUser.Email = loginToken.Email
		user = &copyUser
	}
	return rawViewerToken, user, nil
}

func (s *IdentityService) ConfirmRegistrationVerification(ctx context.Context, rawToken string) (string, *store.User, error) {
	loginToken, err := s.loginTok.GetByTokenHash(ctx, hashToken(rawToken))
	if err != nil {
		return "", nil, err
	}
	if loginToken == nil || loginToken.ConsumedAt != nil || time.Now().After(loginToken.ExpiresAt) {
		return "", nil, ErrInvalidUserCredentials
	}
	if loginToken.Purpose != loginTokenPurposeVerifyEmail {
		return "", nil, ErrInvalidUserCredentials
	}

	ctx = WithTenant(ctx, loginToken.TenantID)
	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, loginToken.TenantID, loginToken.Email)
	if err != nil {
		return "", nil, err
	}
	if user == nil || user.Status != "active" {
		return "", nil, ErrInvalidUserCredentials
	}

	now := time.Now()
	if err := s.loginTok.Consume(ctx, loginToken.ID, now); err != nil {
		return "", nil, err
	}
	if err := s.consumePendingRegistrationVerificationTokens(ctx, loginToken.TenantID, loginToken.Email, loginToken.ID); err != nil {
		return "", nil, err
	}
	if err := s.grantEmailConfirmedBenefitForUser(ctx, user.ID, loginToken.Email); err != nil {
		return "", nil, err
	}
	if strings.EqualFold(user.Email, loginToken.Email) {
		_ = s.users.MarkEmailVerified(ctx, user.TenantID, user.Email)
	}

	return registrationVerificationCode(rawToken), user, nil
}

// PollEmailLogin checks if the login token identified by rawPollToken has been
// consumed (i.e. the user clicked the email confirmation link). If consumed,
// it creates a new viewer token and returns it so the original login tab can
// automatically sign in.
func (s *IdentityService) PollEmailLogin(ctx context.Context, rawPollToken string) (*EmailPollResult, error) {
	loginToken, err := s.loginTok.GetByPollTokenHash(ctx, hashToken(rawPollToken))
	if err != nil {
		return nil, err
	}
	if loginToken == nil {
		return &EmailPollResult{Status: "invalid"}, nil
	}
	if loginToken.Purpose != "" && loginToken.Purpose != loginTokenPurposeLogin {
		return &EmailPollResult{Status: "invalid"}, nil
	}
	if time.Now().After(loginToken.ExpiresAt) {
		return &EmailPollResult{Status: "expired"}, nil
	}
	if loginToken.ConsumedAt == nil {
		return &EmailPollResult{Status: "pending"}, nil
	}

	// Token was consumed - the user confirmed via email link.
	// Issue a viewer token for this polling client too.
	ctx = WithTenant(ctx, loginToken.TenantID)
	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, loginToken.TenantID, loginToken.Email)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return &EmailPollResult{Status: "confirmed_but_inactive"}, nil
	}

	rawViewerToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if err := s.viewerTok.Create(ctx, &store.ViewerToken{
		ID:        newID("vt"),
		TenantID:  user.TenantID,
		UserID:    user.ID,
		TokenHash: hashToken(rawViewerToken),
		ExpiresAt: now.Add(30 * 24 * time.Hour),
		CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	s.syncUserRoute(ctx, loginToken.Email)

	return s.withMobileLoginPollContext(ctx, user, &EmailPollResult{
		Status:      "confirmed",
		TenantID:    user.TenantID,
		AccessToken: rawViewerToken,
		ExpiresIn:   30 * 86400,
		Email:       loginToken.Email,
		SN:          user.SN,
	}), nil
}

func (s *IdentityService) ManualBind(ctx context.Context, email string) (*store.User, error) {
	return s.ManualBindForTenant(ctx, store.DefaultTenantID, email)
}

func (s *IdentityService) withMobileLoginRequestContext(ctx context.Context, result *EmailLoginRequestResult) *EmailLoginRequestResult {
	if result == nil {
		return nil
	}
	hub := s.currentLoginHubPayload()
	result.Hub = hub
	if hub != nil {
		result.HubURL = hub.BaseURL
		result.HubID = hub.ID
	}
	if result.LLM == nil {
		result.LLM = &EmailLoginLLM{Mode: defaultMobileOfficialLLMMode}
	}
	return result
}

func (s *IdentityService) withMobileLoginPollContext(ctx context.Context, user *store.User, result *EmailPollResult) *EmailPollResult {
	if result == nil {
		return nil
	}
	hub := s.currentLoginHubPayload()
	result.Hub = hub
	if hub != nil {
		result.HubURL = hub.BaseURL
		result.HubID = hub.ID
	}
	if user != nil {
		email := user.Email
		if result.Email != "" {
			email = result.Email
		}
		phoneNumber := result.PhoneNumber
		if phoneNumber == "" {
			phoneNumber, _ = s.boundPhoneNumberForUser(ctx, user)
			result.PhoneNumber = phoneNumber
		}
		result.User = &EmailLoginUser{
			TenantID:    user.TenantID,
			Email:       email,
			PhoneNumber: phoneNumber,
			SN:          user.SN,
		}
	}
	if result.LLM == nil {
		result.LLM = &EmailLoginLLM{Mode: defaultMobileOfficialLLMMode}
	}
	return result
}

func (s *IdentityService) boundPhoneNumberForUser(ctx context.Context, user *store.User) (string, error) {
	if s == nil || s.users == nil || user == nil {
		return "", nil
	}
	identities, err := s.users.ListIdentitiesByUser(ctx, user.TenantID, user.ID)
	if err != nil {
		return "", err
	}
	for _, identity := range identities {
		if identity == nil || !identity.Verified || !strings.EqualFold(strings.TrimSpace(identity.Type), "phone") {
			continue
		}
		if phone := normalizePhoneIdentityValue(identity.Value); phone != "" {
			return phone, nil
		}
	}
	return "", nil
}

func (s *IdentityService) BoundPhoneNumberForUser(ctx context.Context, user *store.User) (string, error) {
	return s.boundPhoneNumberForUser(ctx, user)
}

// ViewerContacts lists the addresses a signed-in reader can be invited or
// shared with: the account email, the user id, and every verified email and
// phone identity. An account registered by phone keeps a synthesized account
// email such as "phone:1709...", so the address someone invites or shares with
// is usually an identity, not the account email. Identities only count when
// verified: that is what proves the address belongs to this account.
func (s *IdentityService) ViewerContacts(ctx context.Context, principal *ViewerPrincipal) []string {
	if principal == nil {
		return nil
	}
	seen := map[string]struct{}{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		seen[value] = struct{}{}
		if lower := strings.ToLower(value); lower != value {
			seen[lower] = struct{}{}
		}
	}
	add(principal.Email)
	add(principal.UserID)
	if s != nil && s.users != nil && strings.TrimSpace(principal.UserID) != "" {
		user, err := s.users.GetByID(ctx, principal.UserID)
		if err == nil && user != nil {
			add(user.Email)
			// Every verified address belongs to this account, and the identity
			// rows are the only place a phone is stored, so one query covers
			// both kinds.
			if identities, idErr := s.users.ListIdentitiesByUser(ctx, user.TenantID, user.ID); idErr == nil {
				for _, identity := range identities {
					if identity == nil || !identity.Verified {
						continue
					}
					switch strings.ToLower(strings.TrimSpace(identity.Type)) {
					case "email":
						add(normalizeEmail(identity.Value))
					case "phone":
						add(normalizePhoneIdentityValue(identity.Value))
					}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for value := range seen {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func (s *IdentityService) currentLoginHubPayload() *EmailLoginHub {
	hubURL := strings.TrimRight(strings.TrimSpace(s.resolvePublicBaseURL()), "/")
	if hubURL == "" {
		hubURL = "http://127.0.0.1:9399"
	}
	return &EmailLoginHub{
		ID:      s.currentHubID(),
		BaseURL: hubURL,
		URL:     hubURL,
	}
}

// CurrentLoginHubPayload reports the Hub that served the request so clients can
// pin later traffic (gateway, session, media) to the same node. It is the
// exported form of currentLoginHubPayload for callers outside this package.
func (s *IdentityService) CurrentLoginHubPayload() *EmailLoginHub {
	return s.currentLoginHubPayload()
}

func (s *IdentityService) currentHubID() string {
	if s == nil || s.settings == nil {
		return ""
	}
	raw, err := s.settings.Get(context.Background(), systemKeyCenterRegistration)
	if err != nil || strings.TrimSpace(raw) == "" {
		return ""
	}
	var payload struct {
		HubID string `json:"hub_id"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.HubID)
}

func (s *IdentityService) tenantAllowsNewUserRegistration(ctx context.Context, tenantID string) (bool, error) {
	if s == nil || s.tenants == nil {
		return true, nil
	}
	tenant, err := s.tenants.GetByID(ctx, normalizeTenantIDValue(tenantID))
	if err != nil {
		return false, err
	}
	if tenant == nil {
		return true, nil
	}
	return tenantAllowsNewUserRegistration(tenant), nil
}

// ensureTenantActive rejects arbitrary tenant IDs supplied to public enrollment
// endpoints.  The default tenant is self-healed through EnsureDefault so older
// installations that have not materialized it yet keep their existing behavior.
func (s *IdentityService) ensureTenantActive(ctx context.Context, tenantID string) error {
	if s == nil || s.tenants == nil {
		return nil
	}
	tenantID = normalizeTenantIDValue(tenantID)
	tenant, err := s.tenants.GetByID(ctx, tenantID)
	if err != nil {
		return err
	}
	if tenant == nil && tenantID == store.DefaultTenantID {
		tenant, err = s.tenants.EnsureDefault(ctx)
		if err != nil {
			return err
		}
	}
	if tenant == nil {
		return ErrTenantNotFound
	}
	if tenant.DeletedAt != nil || !strings.EqualFold(strings.TrimSpace(tenant.Status), "active") {
		return ErrTenantInactive
	}
	return nil
}

func tenantAllowsNewUserRegistration(tenant *store.Tenant) bool {
	if tenant == nil || strings.TrimSpace(tenant.SettingsJSON) == "" {
		return true
	}
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(tenant.SettingsJSON)), &settings); err != nil {
		return true
	}
	for _, key := range []string{"allow_user_registration", "registration_enabled"} {
		if value, ok := settings[key].(bool); ok {
			return value
		}
	}
	return true
}

func (s *IdentityService) ensureTenantEmailDomainAllowed(ctx context.Context, tenantID, email string) error {
	if !strings.Contains(normalizeEmail(email), "@") {
		return nil
	}
	if s == nil || s.tenants == nil {
		return nil
	}
	tenant, err := s.tenants.GetByID(ctx, normalizeTenantIDValue(tenantID))
	if err != nil {
		return err
	}
	if tenant == nil {
		return nil
	}
	// A tenant's email domains are used for tenant routing and branding by
	// default.  They are not an implicit registration allow-list: a tenant can
	// legitimately support public email addresses while also having a corporate
	// domain.  Restricting registration to those domains must be an explicit
	// tenant policy, otherwise enabling email (or mixed) registration would
	// unexpectedly lock out normal users on a new device.
	if !tenantRestrictsEmailDomains(tenant) {
		return nil
	}
	allowedDomains := tenantConfiguredEmailDomains(tenant)
	if len(allowedDomains) == 0 {
		return nil
	}
	domain := emailDomain(email)
	if domain == "" {
		return ErrInvalidEmail
	}
	for _, allowed := range allowedDomains {
		if domain == allowed {
			return nil
		}
	}
	return ErrEmailDomainNotAllowed
}

func tenantRestrictsEmailDomains(tenant *store.Tenant) bool {
	if tenant == nil || strings.TrimSpace(tenant.SettingsJSON) == "" {
		return false
	}
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(tenant.SettingsJSON)), &settings); err != nil {
		return false
	}
	value, _ := settings["restrict_email_domains"].(bool)
	return value
}

func (s *IdentityService) ManualBindForTenant(ctx context.Context, tenantID, email string) (*store.User, error) {
	tenantID = normalizeTenantIDValue(tenantID)
	ctx = WithTenant(ctx, tenantID)
	email = normalizeEmail(email)
	if email == "" {
		return nil, ErrInvalidEmail
	}
	if err := s.ensureEmailAllowed(ctx, email); err != nil {
		return nil, err
	}
	user, err := s.users.GetByTenantIdentity(ctx, tenantID, "email", email)
	if err != nil {
		return nil, err
	}
	if user != nil {
		return user, nil
	}
	if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, email); err != nil {
		return nil, err
	}
	if err := s.ensureUserRouteAllowed(ctx, email); err != nil {
		return nil, err
	}
	return s.createApprovedUserForTenant(ctx, tenantID, email)
}

func (s *IdentityService) LookupUserByEmail(ctx context.Context, email string) (*store.User, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, ErrInvalidEmail
	}
	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantIDFromContext(ctx), email)
	return user, err
}

func (s *IdentityService) LookupUserByPhone(ctx context.Context, phoneNumber string) (*store.User, error) {
	phoneNumber = normalizePhoneIdentityValue(phoneNumber)
	if phoneNumber == "" {
		return nil, ErrInvalidEmail
	}
	if s == nil || s.users == nil {
		return nil, nil
	}
	return s.users.GetByTenantIdentity(ctx, tenantIDFromContext(ctx), "phone", phoneNumber)
}

func (s *IdentityService) BindVerifiedPhoneToUser(ctx context.Context, user *store.User, phoneNumber string) error {
	if s == nil || s.users == nil || user == nil {
		return nil
	}
	phoneNumber = normalizePhoneIdentityValue(phoneNumber)
	if phoneNumber == "" || len(phoneNumber) > 20 {
		return ErrInvalidEmail
	}
	now := time.Now().UTC()
	phoneIdentity := "phone:" + phoneNumber
	if existing, err := s.LookupUserByPhone(WithTenant(ctx, user.TenantID), phoneNumber); err != nil {
		return err
	} else if existing != nil && existing.ID != user.ID {
		claimable, err := s.canClaimVerifiedPhoneOwner(ctx, existing, user, phoneIdentity)
		if err != nil {
			return err
		}
		if !claimable {
			return fmt.Errorf("user identity phone:%s already belongs to another user", phoneNumber)
		}
		reassigner, ok := s.users.(userIdentityReassigner)
		if !ok {
			return fmt.Errorf("user identity phone:%s already belongs to another user", phoneNumber)
		}
		if err := reassigner.ReassignIdentity(WithTenant(ctx, user.TenantID), user.TenantID, "phone", phoneNumber, user.ID, true, now); err != nil {
			return err
		}
		s.syncVerifiedPhoneRoute(WithTenant(ctx, user.TenantID), phoneIdentity)
		if changed, err := llmservice.BackfillRegistryUserIDs(WithTenant(ctx, user.TenantID), s.settings, s.users, user.TenantID); err != nil {
			log.Printf("[identity] backfill LLM registry user IDs after phone bind failed for %s (%s): %v", user.Email, user.ID, err)
		} else if changed {
			log.Printf("[identity] backfilled LLM registry user IDs after phone bind for %s (%s)", user.Email, user.ID)
		}
		return nil
	}
	if err := s.users.UpsertIdentity(ctx, &store.UserIdentity{
		ID:         user.ID + "_phone",
		TenantID:   user.TenantID,
		UserID:     user.ID,
		Type:       "phone",
		Value:      phoneNumber,
		Verified:   true,
		VerifiedAt: &now,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		return err
	}
	s.syncVerifiedPhoneRoute(WithTenant(ctx, user.TenantID), phoneIdentity)
	if changed, err := llmservice.BackfillRegistryUserIDs(WithTenant(ctx, user.TenantID), s.settings, s.users, user.TenantID); err != nil {
		log.Printf("[identity] backfill LLM registry user IDs after phone bind failed for %s (%s): %v", user.Email, user.ID, err)
	} else if changed {
		log.Printf("[identity] backfilled LLM registry user IDs after phone bind for %s (%s)", user.Email, user.ID)
	}
	return nil
}

func (s *IdentityService) canClaimVerifiedPhoneOwner(ctx context.Context, existing, currentUser *store.User, phoneIdentity string) (bool, error) {
	if existing == nil {
		return false, nil
	}
	email := strings.TrimSpace(existing.Email)
	if strings.EqualFold(email, strings.TrimSpace(phoneIdentity)) {
		return true, nil
	}
	currentEmail := ""
	if currentUser != nil {
		currentEmail = normalizeEmail(currentUser.Email)
	}
	if strings.Contains(normalizeEmail(email), "@") {
		if currentEmail != "" && normalizeEmail(email) == currentEmail {
			return true, nil
		}
		return false, nil
	}
	if s == nil || s.users == nil {
		return true, nil
	}
	rows, err := s.users.ListIdentitiesByUser(ctx, existing.TenantID, existing.ID)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row == nil || !strings.EqualFold(strings.TrimSpace(row.Type), "email") {
			continue
		}
		rowEmail := normalizeEmail(row.Value)
		if strings.Contains(rowEmail, "@") {
			if currentEmail != "" && rowEmail == currentEmail {
				continue
			}
			return false, nil
		}
	}
	return true, nil
}

func (s *IdentityService) BindVerifiedEmailToUser(ctx context.Context, user *store.User, email string) error {
	if err := s.CanBindVerifiedEmailToUser(ctx, user, email); err != nil {
		return err
	}
	email = normalizeEmail(email)
	now := time.Now().UTC()
	if err := s.users.UpsertIdentity(ctx, &store.UserIdentity{
		ID:         user.ID + "_email",
		TenantID:   user.TenantID,
		UserID:     user.ID,
		Type:       "email",
		Value:      email,
		Verified:   true,
		VerifiedAt: &now,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		return err
	}
	s.syncUserRoute(WithTenant(ctx, user.TenantID), email)
	return nil
}

// CanProveVerifiedEmailForUser checks local uniqueness before a verification
// code is sent. Sending the code proves the caller controls the mailbox. It
// does not ask HubCenter which hub owns the address: that round trip is not
// required to deliver mail, and a HubCenter timeout must not be reported as a
// failure to send the code. Route ownership is enforced by CanBindVerifiedEmailToUser
// when the code is consumed.
func (s *IdentityService) CanProveVerifiedEmailForUser(ctx context.Context, user *store.User, email string) error {
	return s.canBindVerifiedEmail(ctx, user, email, false)
}

// CanBindVerifiedEmailToUser is the full bind policy: local uniqueness plus
// Hub route ownership. Call it before consuming a verification code or writing
// the identity.
func (s *IdentityService) CanBindVerifiedEmailToUser(ctx context.Context, user *store.User, email string) error {
	return s.canBindVerifiedEmail(ctx, user, email, true)
}

func (s *IdentityService) canBindVerifiedEmail(ctx context.Context, user *store.User, email string, checkRoute bool) error {
	if s == nil || s.users == nil || user == nil {
		return nil
	}
	email = normalizeEmail(email)
	if email == "" {
		return ErrInvalidEmail
	}
	existing, err := s.users.GetByTenantIdentity(ctx, user.TenantID, "email", email)
	if err != nil {
		return err
	}
	if existing != nil && existing.ID == user.ID {
		return nil
	}
	if existing != nil {
		hasEmailIdentity, err := s.userHasEmailIdentity(ctx, existing, email)
		if err != nil {
			return err
		}
		if hasEmailIdentity {
			return fmt.Errorf("user identity email:%s already belongs to another user", email)
		}
	}
	if !checkRoute {
		return nil
	}
	// Tenant email-domain rules govern creating a new account. A user that is
	// already authenticated in this tenant (for example through a verified
	// phone number) must be able to add a verified email login method even if
	// that address is outside the tenant's corporate domain. The verification,
	// uniqueness, and Hub route checks below still protect the new identity.
	if err := s.ensureUserRouteAllowed(WithTenant(ctx, user.TenantID), email); err != nil {
		return err
	}
	return nil
}

func (s *IdentityService) userHasEmailIdentity(ctx context.Context, user *store.User, email string) (bool, error) {
	if s == nil || s.users == nil || user == nil {
		return false, nil
	}
	identities, err := s.users.ListIdentitiesByUser(ctx, user.TenantID, user.ID)
	if err != nil {
		return false, err
	}
	for _, identity := range identities {
		if identity == nil || !strings.EqualFold(strings.TrimSpace(identity.Type), "email") {
			continue
		}
		if strings.EqualFold(normalizeEmail(identity.Value), email) {
			return true, nil
		}
	}
	return false, nil
}

func (s *IdentityService) syncVerifiedPhoneRoute(ctx context.Context, phoneIdentity string) {
	if s == nil || s.userRouteSyncer == nil || strings.TrimSpace(phoneIdentity) == "" {
		return
	}
	tenantID := tenantIDFromContext(ctx)
	if err := s.userRouteSyncer.SyncUserRouteReplaceAll(ctx, phoneIdentity, tenantID); err != nil {
		log.Printf("[identity] sync verified phone route failed for %s tenant=%s: %v", phoneIdentity, tenantID, err)
		s.retryVerifiedPhoneRouteSync(tenantID, phoneIdentity)
	}
}

func (s *IdentityService) retryVerifiedPhoneRouteSync(tenantID, phoneIdentity string) {
	if s == nil || s.userRouteSyncer == nil || strings.TrimSpace(phoneIdentity) == "" {
		return
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	go func() {
		delays := append([]time.Duration(nil), verifiedPhoneRouteRetryDelays...)
		for attempt, delay := range delays {
			timer := time.NewTimer(delay)
			<-timer.C
			ctx := WithTenant(context.Background(), tenantID)
			if err := s.userRouteSyncer.SyncUserRouteReplaceAll(ctx, phoneIdentity, tenantID); err != nil {
				log.Printf("[identity] retry verified phone route sync attempt %d/%d failed for %s tenant=%s: %v", attempt+1, len(delays), phoneIdentity, tenantID, err)
				continue
			}
			log.Printf("[identity] retry verified phone route sync succeeded for %s tenant=%s", phoneIdentity, tenantID)
			return
		}
	}()
}

func (s *IdentityService) SyncVerifiedPhoneRoutes(ctx context.Context) (int, error) {
	return s.syncVerifiedPhoneRoutes(ctx, "")
}

func (s *IdentityService) SyncVerifiedPhoneRoutesForTenant(ctx context.Context, tenantID string) (int, error) {
	return s.syncVerifiedPhoneRoutes(ctx, tenantID)
}

func (s *IdentityService) syncVerifiedPhoneRoutes(ctx context.Context, tenantIDFilter string) (int, error) {
	if s == nil || s.users == nil || s.userRouteSyncer == nil {
		return 0, nil
	}
	tenantIDFilter = strings.TrimSpace(tenantIDFilter)
	var (
		users []*store.User
		err   error
	)
	if tenantIDFilter != "" {
		users, err = s.users.ListByTenant(ctx, tenantIDFilter)
	} else {
		users, err = s.users.List(ctx)
	}
	if err != nil {
		return 0, err
	}
	seen := map[string]struct{}{}
	count := 0
	var joined error
	for _, user := range users {
		if user == nil || strings.TrimSpace(user.ID) == "" {
			continue
		}
		tenantID := strings.TrimSpace(user.TenantID)
		if tenantID == "" {
			tenantID = store.DefaultTenantID
		}
		identities, err := s.users.ListIdentitiesByUser(ctx, tenantID, user.ID)
		if err != nil {
			joined = errors.Join(joined, err)
			continue
		}
		for _, identity := range identities {
			if identity == nil || !identity.Verified || !strings.EqualFold(strings.TrimSpace(identity.Type), "phone") {
				continue
			}
			phoneNumber := normalizePhoneIdentityValue(identity.Value)
			if phoneNumber == "" {
				continue
			}
			key := tenantID + "\x00" + phoneNumber
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			phoneIdentity := "phone:" + phoneNumber
			if err := s.userRouteSyncer.SyncUserRouteReplaceAll(WithTenant(ctx, tenantID), phoneIdentity, tenantID); err != nil {
				joined = errors.Join(joined, fmt.Errorf("%s: %w", phoneIdentity, err))
				continue
			}
			count++
		}
	}
	return count, joined
}

func normalizePhoneIdentityValue(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	value = strings.TrimPrefix(value, "phone:")
	var b strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// tenantIDsByEmailLookup resolves every tenant that already owns an email
// with one indexed query. Registration auth for a mail-domain tenant calls
// this on every new signup. Listing every user and then every identity holds
// the database long enough for the desktop probe to time out; a later click
// succeeds only because the pages are warm.
type tenantIDsByEmailLookup interface {
	ListTenantIDsByEmail(ctx context.Context, email string) ([]string, error)
}

func (s *IdentityService) ResolveTenantByEmail(ctx context.Context, email string) (tenantID string, found bool, ambiguous bool, err error) {
	email = normalizeEmail(email)
	if email == "" {
		return "", false, false, ErrInvalidEmail
	}
	seen, err := s.tenantIDsForEmail(ctx, email)
	if err != nil {
		return "", false, false, err
	}
	if len(seen) == 0 {
		return s.resolveTenantByConfiguredDomain(ctx, email)
	}
	if len(seen) > 1 {
		if resolved, ok, err := s.resolveExistingTenantAmbiguityByDomain(ctx, email, seen); err != nil {
			return "", false, false, err
		} else if ok {
			return resolved, true, false, nil
		}
		return "", true, true, nil
	}
	for id := range seen {
		return id, true, false, nil
	}
	return "", false, false, nil
}

// tenantIDsByPhoneLookup resolves every tenant that already owns a phone
// identity with one indexed query, mirroring tenantIDsByEmailLookup.
type tenantIDsByPhoneLookup interface {
	ListTenantIDsByPhone(ctx context.Context, phone string) ([]string, error)
}

// ResolveTenantByPhone maps a phone number to the workspace that owns it, by
// scanning phone identities. There is no domain fallback: phone numbers do
// not carry one. Callers that need more signal (the HubCenter route plane)
// layer it on top.
func (s *IdentityService) ResolveTenantByPhone(ctx context.Context, phone string) (tenantID string, found bool, ambiguous bool, err error) {
	phone = normalizePhoneNumberIdentity(phone)
	if phone == "" {
		return "", false, false, ErrInvalidPhoneNumber
	}
	seen, err := s.tenantIDsForPhone(ctx, phone)
	if err != nil {
		return "", false, false, err
	}
	if len(seen) > 1 {
		return "", true, true, nil
	}
	for id := range seen {
		return id, true, false, nil
	}
	return "", false, false, nil
}

func (s *IdentityService) tenantIDsForPhone(ctx context.Context, phone string) (map[string]struct{}, error) {
	if s == nil || s.users == nil {
		return map[string]struct{}{}, nil
	}
	if lookup, ok := s.users.(tenantIDsByPhoneLookup); ok {
		ids, err := lookup.ListTenantIDsByPhone(ctx, phone)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			seen[normalizeTenantIDValue(id)] = struct{}{}
		}
		return seen, nil
	}
	return s.scanTenantIDsForPhone(ctx, phone)
}

// scanTenantIDsForPhone is the repo-fallback walk: every user, then every
// identity of type phone.
func (s *IdentityService) scanTenantIDsForPhone(ctx context.Context, phone string) (map[string]struct{}, error) {
	items, err := s.users.List(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	for _, user := range items {
		if user == nil {
			continue
		}
		identities, err := s.users.ListIdentitiesByUser(ctx, user.TenantID, user.ID)
		if err != nil {
			return nil, err
		}
		for _, identity := range identities {
			if identity == nil || !strings.EqualFold(strings.TrimSpace(identity.Type), "phone") {
				continue
			}
			if normalizePhoneNumberIdentity(identity.Value) == phone {
				seen[normalizeTenantIDValue(user.TenantID)] = struct{}{}
			}
		}
	}
	return seen, nil
}

// normalizePhoneNumberIdentity reduces a phone value to the digits-only shape
// the identity store uses, without the "phone:" prefix.
func normalizePhoneNumberIdentity(phone string) string {
	phone = strings.TrimSpace(strings.ToLower(phone))
	phone = strings.TrimPrefix(phone, "phone:")
	var b strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *IdentityService) tenantIDsForEmail(ctx context.Context, email string) (map[string]struct{}, error) {
	if s == nil || s.users == nil {
		return map[string]struct{}{}, nil
	}
	if lookup, ok := s.users.(tenantIDsByEmailLookup); ok {
		ids, err := lookup.ListTenantIDsByEmail(ctx, email)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			seen[normalizeTenantIDValue(id)] = struct{}{}
		}
		return seen, nil
	}
	return s.scanTenantIDsForEmail(ctx, email)
}

func (s *IdentityService) scanTenantIDsForEmail(ctx context.Context, email string) (map[string]struct{}, error) {
	items, err := s.users.List(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	for _, user := range items {
		if user == nil {
			continue
		}
		if strings.EqualFold(normalizeEmail(user.Email), email) {
			seen[normalizeTenantIDValue(user.TenantID)] = struct{}{}
			continue
		}
		identities, err := s.users.ListIdentitiesByUser(ctx, user.TenantID, user.ID)
		if err != nil {
			return nil, err
		}
		for _, identity := range identities {
			if identity == nil || !strings.EqualFold(strings.TrimSpace(identity.Type), "email") {
				continue
			}
			if strings.EqualFold(normalizeEmail(identity.Value), email) {
				seen[normalizeTenantIDValue(user.TenantID)] = struct{}{}
				break
			}
		}
	}
	return seen, nil
}

func (s *IdentityService) resolveExistingTenantAmbiguityByDomain(ctx context.Context, email string, tenantIDs map[string]struct{}) (string, bool, error) {
	if s == nil || s.tenants == nil || len(tenantIDs) == 0 {
		return "", false, nil
	}
	domain := emailDomain(email)
	if domain == "" {
		return "", false, nil
	}
	items, err := s.tenants.List(ctx)
	if err != nil {
		return "", false, err
	}
	tenantsByID := map[string]*store.Tenant{}
	inactiveTenantIDs := map[string]struct{}{}
	for _, tenant := range items {
		if tenant == nil {
			continue
		}
		id := normalizeTenantIDValue(tenant.ID)
		if tenant.DeletedAt != nil || !strings.EqualFold(strings.TrimSpace(tenant.Status), "active") {
			inactiveTenantIDs[id] = struct{}{}
			continue
		}
		tenantsByID[id] = tenant
	}
	exactMatches := []string{}
	unrestricted := []string{}
	for tenantID := range tenantIDs {
		normalizedTenantID := normalizeTenantIDValue(tenantID)
		if _, inactive := inactiveTenantIDs[normalizedTenantID]; inactive {
			continue
		}
		tenant := tenantsByID[normalizedTenantID]
		if tenant == nil {
			unrestricted = append(unrestricted, normalizedTenantID)
			continue
		}
		domains := tenantConfiguredEmailDomains(tenant)
		if len(domains) == 0 {
			unrestricted = append(unrestricted, normalizedTenantID)
			continue
		}
		for _, candidate := range domains {
			if strings.EqualFold(candidate, domain) {
				exactMatches = append(exactMatches, normalizedTenantID)
				break
			}
		}
	}
	if len(exactMatches) == 1 {
		return normalizeTenantIDValue(exactMatches[0]), true, nil
	}
	if len(exactMatches) > 1 {
		return "", false, nil
	}
	if len(unrestricted) == 1 {
		return normalizeTenantIDValue(unrestricted[0]), true, nil
	}
	return "", false, nil
}

func (s *IdentityService) resolveTenantByConfiguredDomain(ctx context.Context, email string) (tenantID string, found bool, ambiguous bool, err error) {
	if s == nil || s.tenants == nil {
		return "", false, false, nil
	}
	domain := emailDomain(email)
	if domain == "" {
		return "", false, false, nil
	}
	items, err := s.tenants.List(ctx)
	if err != nil {
		return "", false, false, err
	}
	seen := map[string]struct{}{}
	for _, tenant := range items {
		if tenant == nil || tenant.DeletedAt != nil || !strings.EqualFold(strings.TrimSpace(tenant.Status), "active") {
			continue
		}
		for _, candidate := range tenantConfiguredEmailDomains(tenant) {
			if strings.EqualFold(candidate, domain) {
				seen[normalizeTenantIDValue(tenant.ID)] = struct{}{}
			}
		}
	}
	if len(seen) == 0 {
		return "", false, false, nil
	}
	if len(seen) > 1 {
		return "", true, true, nil
	}
	for id := range seen {
		return id, true, false, nil
	}
	return "", false, false, nil
}

func tenantConfiguredEmailDomains(tenant *store.Tenant) []string {
	if tenant == nil {
		return nil
	}
	var raw []string
	if strings.TrimSpace(tenant.PrimaryDomain) != "" {
		raw = append(raw, tenant.PrimaryDomain)
	}
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(tenant.SettingsJSON)), &settings); err == nil {
		for _, key := range []string{"email_domains", "domains"} {
			if values, ok := settings[key].([]any); ok {
				for _, item := range values {
					if value, ok := item.(string); ok {
						raw = append(raw, value)
					}
				}
			}
		}
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(raw))
	for _, value := range raw {
		for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' ' }) {
			domain := strings.ToLower(strings.Trim(strings.TrimSpace(part), "."))
			if domain == "" || !tenantEmailDomainPattern.MatchString(domain) {
				continue
			}
			if _, ok := seen[domain]; ok {
				continue
			}
			seen[domain] = struct{}{}
			out = append(out, domain)
		}
	}
	return out
}

func emailDomain(email string) string {
	email = normalizeEmail(email)
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return strings.ToLower(strings.Trim(strings.TrimSpace(email[at+1:]), "."))
}

// LookupUserByMobile finds a user by mobile number. It first looks up the
// enrollment record to get the email, then resolves the user from the users table.
// It tries exact match first, then with +86 prefix for Chinese numbers.
func (s *IdentityService) LookupUserByMobile(ctx context.Context, mobile string) (*store.User, error) {
	mobile = strings.TrimSpace(mobile)
	mobile = strings.ReplaceAll(mobile, " ", "")
	mobile = strings.ReplaceAll(mobile, "-", "")
	if mobile == "" {
		return nil, fmt.Errorf("mobile is required")
	}
	if user, err := s.LookupUserByPhone(ctx, mobile); err != nil || user != nil {
		return user, err
	}

	variants := []string{mobile}
	if len(mobile) == 11 && mobile[0] == '1' {
		variants = append(variants, "+86"+mobile)
	}
	if strings.HasPrefix(mobile, "+86") && len(mobile) == 14 {
		variants = append(variants, mobile[3:])
	}

	items, err := s.enrollments.ListAllByTenant(ctx, tenantIDFromContext(ctx))
	if err != nil {
		return nil, err
	}
	var enrollment *store.UserEnrollment
	for _, item := range items {
		if item == nil {
			continue
		}
		itemMobile := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(item.Mobile), " ", ""), "-", "")
		for _, variant := range variants {
			if itemMobile == variant {
				enrollment = item
				break
			}
		}
		if enrollment != nil {
			break
		}
	}

	if enrollment == nil {
		return nil, nil
	}
	return s.users.GetByTenantEmail(ctx, enrollment.TenantID, enrollment.Email)
}

func (s *IdentityService) IsEmailBlocked(ctx context.Context, email string) (bool, error) {
	email = normalizeEmail(email)
	if email == "" {
		return false, ErrInvalidEmail
	}
	if s.blocks == nil {
		return false, nil
	}
	item, err := s.blocks.GetByTenantEmail(ctx, tenantIDFromContext(ctx), email)
	if err != nil {
		return false, err
	}
	return item != nil, nil
}

func (s *IdentityService) ListUsers(ctx context.Context) ([]*store.User, error) {
	return s.users.List(ctx)
}

func (s *IdentityService) ListUsersForTenant(ctx context.Context, tenantID string) ([]*store.User, error) {
	return s.users.ListByTenant(ctx, tenantID)
}

func (s *IdentityService) EnrollmentMode(ctx context.Context) (string, error) {
	return s.enrollmentModeValue(ctx)
}

func (s *IdentityService) SetEnrollmentMode(ctx context.Context, mode string) error {
	normalized := normalizeEnrollmentMode(mode)
	if s.settings == nil {
		s.enrollmentMode = normalized
		return nil
	}
	if err := s.settings.Set(ctx, systemKeyEnrollmentMode, settingsJSON(map[string]string{"value": normalized})); err != nil {
		return err
	}
	s.enrollmentMode = normalized
	return nil
}

func (s *IdentityService) AddBlockedEmail(ctx context.Context, email, reason string) error {
	email = normalizeEmail(email)
	if email == "" {
		return ErrInvalidEmail
	}
	if s.blocks == nil {
		return nil
	}
	now := time.Now()
	return s.blocks.Create(ctx, &store.EmailBlockItem{
		ID:        newID("blk"),
		TenantID:  tenantIDFromContext(ctx),
		Email:     email,
		Reason:    strings.TrimSpace(reason),
		CreatedAt: now,
		UpdatedAt: now,
	})
}

func (s *IdentityService) ListBlockedEmails(ctx context.Context) ([]*store.EmailBlockItem, error) {
	if s.blocks == nil {
		return []*store.EmailBlockItem{}, nil
	}
	return s.blocks.ListByTenant(ctx, tenantIDFromContext(ctx))
}

func (s *IdentityService) RemoveBlockedEmail(ctx context.Context, email string) error {
	email = normalizeEmail(email)
	if email == "" {
		return ErrInvalidEmail
	}
	if s.blocks == nil {
		return nil
	}
	return s.blocks.DeleteByTenantEmail(ctx, tenantIDFromContext(ctx), email)
}

func (s *IdentityService) AuthenticateMachine(ctx context.Context, machineID, rawToken string) (*MachinePrincipal, error) {
	if s == nil || s.machines == nil || s.users == nil || strings.TrimSpace(machineID) == "" || rawToken == "" {
		return nil, ErrMachineUnauthorized
	}
	machine, err := s.machines.GetByID(ctx, machineID)
	if err != nil {
		return nil, err
	}
	if machine == nil || machine.MachineTokenHash != hashToken(rawToken) {
		return nil, ErrMachineUnauthorized
	}
	switch strings.ToLower(strings.TrimSpace(machine.Status)) {
	case "disabled", "revoked", "deleted":
		return nil, ErrMachineUnauthorized
	}
	user, err := s.users.GetByID(ctx, machine.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return nil, ErrMachineUnauthorized
	}
	if err := s.ensureTenantActive(ctx, machine.TenantID); err != nil {
		return nil, err
	}
	return &MachinePrincipal{TenantID: machine.TenantID, UserID: machine.UserID, MachineID: machine.ID}, nil
}

// IssueViewerTokenForUser creates a new viewer token for the given user.
// This is called during WebSocket machine auth so that existing clients
// (which only have a machine_token) can obtain a viewer_token without
// re-enrolling.
func (s *IdentityService) IssueViewerTokenForUser(ctx context.Context, userID string) (string, error) {
	if s == nil || s.users == nil || s.viewerTok == nil {
		return "", ErrInvalidUserCredentials
	}
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return "", err
	}
	if user == nil || user.Status != "active" {
		return "", ErrInvalidUserCredentials
	}
	tenantID := strings.TrimSpace(tenantIDFromContext(ctx))
	if strings.TrimSpace(user.TenantID) != "" {
		tenantID = strings.TrimSpace(user.TenantID)
	}
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return "", err
	}
	raw, err := randomToken(32)
	if err != nil {
		return "", err
	}
	now := time.Now()
	if err := s.viewerTok.Create(ctx, &store.ViewerToken{
		ID:        newID("vt"),
		TenantID:  tenantID,
		UserID:    userID,
		TokenHash: hashToken(raw),
		ExpiresAt: now.Add(30 * 24 * time.Hour),
		CreatedAt: now,
	}); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *IdentityService) AuthenticateViewer(ctx context.Context, rawToken string) (*ViewerPrincipal, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, ErrInvalidUserCredentials
	}

	viewerToken, err := s.viewerTok.GetByTokenHash(ctx, hashToken(rawToken))
	if err != nil {
		return nil, err
	}
	if viewerToken == nil || viewerToken.RevokedAt != nil || time.Now().After(viewerToken.ExpiresAt) {
		return nil, ErrInvalidUserCredentials
	}

	user, err := s.users.GetByID(ctx, viewerToken.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return nil, ErrInvalidUserCredentials
	}

	tenantID := strings.TrimSpace(user.TenantID)
	if tenantID == "" {
		tenantID = strings.TrimSpace(viewerToken.TenantID)
	}
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return nil, err
	}

	// Sliding expiration: if less than half the lifetime remains, extend to 30 days from now.
	remaining := time.Until(viewerToken.ExpiresAt)
	if remaining < 15*24*time.Hour {
		_ = s.viewerTok.ExtendExpiry(ctx, viewerToken.ID, time.Now().Add(30*24*time.Hour))
	}
	return &ViewerPrincipal{TenantID: tenantID, UserID: user.ID, Email: user.Email}, nil
}

// RevokeViewerToken revokes a single browser/client viewer token by its raw
// secret without affecting other sessions belonging to the same user.
func (s *IdentityService) RevokeViewerToken(ctx context.Context, rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" || s == nil || s.viewerTok == nil {
		return nil
	}
	return s.viewerTok.RevokeByTokenHash(ctx, hashToken(rawToken), time.Now().UTC())
}

func (s *IdentityService) createApprovedUser(ctx context.Context, email string) (*store.User, error) {
	return s.createApprovedUserForTenant(ctx, tenantIDFromContext(ctx), email)
}

func (s *IdentityService) createApprovedUserForTenant(ctx context.Context, tenantID, email string) (*store.User, error) {
	return s.createApprovedUserForTenantWithOptions(ctx, tenantID, email, true, false)
}

func (s *IdentityService) createApprovedReferralUserForTenant(ctx context.Context, tenantID, email string) (*store.User, error) {
	return s.createApprovedUserForTenantWithOptions(ctx, tenantID, email, false, false)
}

func (s *IdentityService) createApprovedUserForTenantWithOptions(ctx context.Context, tenantID, email string, applyInvitationCodeGrant bool, skipEmailDomain bool) (*store.User, error) {
	if !skipEmailDomain {
		if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, email); err != nil {
			return nil, err
		}
	}
	now := time.Now()
	user := &store.User{
		ID:               newID("u"),
		TenantID:         tenantID,
		Email:            email,
		SN:               generateSN(),
		Status:           "active",
		EnrollmentStatus: "approved",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.users.Create(ctx, user); err != nil {
		return nil, err
	}
	ctx = WithTenant(ctx, tenantID)
	if err := s.ensureDefaultLLMServiceForUser(ctx, user.ID, email); err != nil {
		return nil, err
	}
	if applyInvitationCodeGrant {
		if err := s.grantInvitationCodeLLMServiceForUser(ctx, tenantID, user.ID, email); err != nil {
			return nil, err
		}
	}
	// An invitation placement rewrites the route itself. Consulting the
	// allow-check here would no-op the write for a public mailbox.
	if !skipEmailDomain {
		s.syncUserRoute(ctx, email)
	}
	return user, nil
}

func (s *IdentityService) ensureDefaultLLMServiceForUser(ctx context.Context, userID, email string) error {
	if s == nil || s.settings == nil {
		return nil
	}
	return llmservice.GrantDefaultServiceForNewUserID(ctx, s.settings, userID, email)
}

func (s *IdentityService) grantEmailConfirmedBenefitForUser(ctx context.Context, userID, email string) error {
	if s == nil || s.settings == nil {
		return nil
	}
	return llmservice.GrantEmailConfirmedBenefitForUserID(ctx, s.settings, userID, email)
}

func (s *IdentityService) grantPhoneVerifiedBenefitForUser(ctx context.Context, userID, email string) error {
	if s == nil || s.settings == nil {
		return nil
	}
	return llmservice.GrantPhoneVerifiedBenefitForUserID(ctx, s.settings, userID, email)
}

func (s *IdentityService) grantInvitationCodeLLMServiceForUser(ctx context.Context, tenantID, userID, email string) error {
	if s == nil || s.settings == nil || s.invitationSvc == nil {
		return nil
	}
	provider, ok := s.invitationSvc.(invitationCodeGrantProvider)
	if !ok {
		return nil
	}
	code, err := provider.GetCodeByTenantEmail(ctx, tenantID, email)
	if err != nil || code == nil {
		return err
	}
	return llmservice.GrantInvitationCodeBenefitForUserID(ctx, s.settings, userID, email, code.ID, code.LLMServiceGroupID, code.LLMGrantDurationDays, code.LLMGrantCredits)
}

// RegisterReferralUser completes a browser referral registration without
// pretending that the browser is a machine. It reuses the same tenant checks
// and identity creation path as onboarding, while intentionally issuing no
// machine or viewer token.
func (s *IdentityService) RegisterReferralUser(ctx context.Context, email string, phoneNumber string, phoneVerified bool) (*store.User, error) {
	tenantID := tenantIDFromContext(ctx)
	email = normalizeEmail(email)
	if err := rejectReservedSystemAccount(email); err != nil {
		return nil, err
	}
	phoneNumber = normalizePhoneIdentityValue(phoneNumber)
	if email == "" && phoneNumber == "" {
		return nil, ErrInvalidEmail
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return nil, err
	}
	account := email
	if account == "" {
		account = "phone:" + phoneNumber
	}
	if user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, account); err != nil {
		return nil, err
	} else if user != nil {
		return user, ErrUserAlreadyRegistered
	}
	if phoneNumber != "" {
		if user, err := s.LookupUserByPhone(WithTenant(ctx, tenantID), phoneNumber); err != nil {
			return nil, err
		} else if user != nil {
			return user, ErrUserAlreadyRegistered
		}
	}
	allowed, err := s.tenantAllowsNewUserRegistration(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrRegistrationDisabled
	}
	if err := s.ensureUserRouteAllowed(ctx, account); err != nil {
		return nil, err
	}
	if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, account); err != nil {
		return nil, err
	}
	if !s.allowSelfEnroll {
		return nil, ErrRegistrationDisabled
	}
	user, err := s.createApprovedReferralUserForTenant(ctx, tenantID, account)
	if err != nil || user == nil {
		return user, err
	}
	if phoneNumber != "" && phoneVerified {
		if err := s.BindVerifiedPhoneToUser(WithTenant(ctx, tenantID), user, phoneNumber); err != nil {
			return nil, err
		}
		_ = s.grantPhoneVerifiedBenefitForUser(WithTenant(ctx, tenantID), user.ID, user.Email)
	} else if email != "" {
		_ = s.users.MarkEmailVerified(ctx, tenantID, email)
		_ = s.grantEmailConfirmedBenefitForUser(WithTenant(ctx, tenantID), user.ID, user.Email)
	}
	return user, nil
}

// RegisterReferralUserWithAttribution is the referral-specific counterpart to
// RegisterReferralUser. It guarantees that a newly created user and the
// referral row are committed together; reward grants are intentionally handled
// afterward by the durable reward recovery state machine.
func (s *IdentityService) RegisterReferralUserWithAttribution(ctx context.Context, email string, phoneNumber string, phoneVerified bool, referral *store.UserReferral) (*store.User, error) {
	if referral == nil {
		return nil, errors.New("referral attribution is required")
	}
	tenantID := tenantIDFromContext(ctx)
	email = normalizeEmail(email)
	phoneNumber = normalizePhoneIdentityValue(phoneNumber)
	if email == "" && phoneNumber == "" {
		return nil, ErrInvalidEmail
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return nil, err
	}
	account := email
	if account == "" {
		account = "phone:" + phoneNumber
	}
	if user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, account); err != nil {
		return nil, err
	} else if user != nil {
		return user, ErrUserAlreadyRegistered
	}
	if phoneNumber != "" {
		if user, err := s.LookupUserByPhone(WithTenant(ctx, tenantID), phoneNumber); err != nil {
			return nil, err
		} else if user != nil {
			return user, ErrUserAlreadyRegistered
		}
	}
	allowed, err := s.tenantAllowsNewUserRegistration(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if !allowed || !s.allowSelfEnroll {
		return nil, ErrRegistrationDisabled
	}
	if err := s.ensureUserRouteAllowed(ctx, account); err != nil {
		return nil, err
	}
	if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, account); err != nil {
		return nil, err
	}
	creator, ok := s.users.(referralUserRegistrationCreator)
	if !ok {
		return nil, errors.New("atomic referral registration is unavailable")
	}
	now := time.Now().UTC()
	user := &store.User{ID: newID("u"), TenantID: tenantID, Email: account, SN: generateSN(), Status: "active", EnrollmentStatus: "approved", EmailVerified: email != "", CreatedAt: now, UpdatedAt: now}
	referral.TenantID = tenantID
	referral.InviteeUserID = user.ID
	var extraIdentity *store.UserIdentity
	if phoneNumber != "" && phoneVerified && email != "" {
		extraIdentity = &store.UserIdentity{ID: user.ID + "_phone", TenantID: tenantID, UserID: user.ID, Type: "phone", Value: phoneNumber, Verified: true, VerifiedAt: &now, CreatedAt: now, UpdatedAt: now}
	}
	if err := creator.CreateReferralUserWithAttribution(ctx, user, extraIdentity, referral); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "already belongs") || strings.Contains(strings.ToLower(err.Error()), "attribution already exists") {
			if existing, _, lookupErr := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, account); lookupErr == nil && existing != nil {
				return existing, ErrUserAlreadyRegistered
			}
		}
		return nil, err
	}
	ctx = WithTenant(ctx, tenantID)
	// The account and referral attribution have already committed atomically.
	// These legacy, additive benefits must not turn that durable registration
	// into a client-visible failure that encourages a duplicate retry.
	if err := s.ensureDefaultLLMServiceForUser(ctx, user.ID, user.Email); err != nil {
		log.Printf("[identity] referral registration default benefit for %s: %v", user.ID, err)
	}
	// User-referral registration has its own metered credit reward. Do not also
	// apply invitation-code LLM grants here: those can bind the invitee to a
	// free/unlimited group such as system-free.
	if phoneNumber != "" && phoneVerified {
		_ = s.grantPhoneVerifiedBenefitForUser(ctx, user.ID, user.Email)
	} else if email != "" {
		_ = s.grantEmailConfirmedBenefitForUser(ctx, user.ID, user.Email)
	}
	s.syncUserRoute(ctx, account)
	return user, nil
}

// StartReferralPhoneEnrollment issues a machine only for a phone identity
// that has already been created by the invitation registration flow. It does
// not re-run new-user or SMS checks, which keeps the one-time referral proof
// and machine enrollment as two distinct operations.
func (s *IdentityService) StartReferralPhoneEnrollment(ctx context.Context, phoneNumber, machineName, platform, clientID string) (*EnrollmentResult, error) {
	tenantID := tenantIDFromContext(ctx)
	phoneNumber = normalizePhoneIdentityValue(phoneNumber)
	if phoneNumber == "" {
		return nil, ErrInvalidEmail
	}
	if err := s.ensureTenantActive(ctx, tenantID); err != nil {
		return nil, err
	}
	user, err := s.LookupUserByPhone(WithTenant(ctx, tenantID), phoneNumber)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, ErrUserAlreadyRegistered
	}
	result, err := s.issueMachineForUser(ctx, user, machineName, platform, clientID)
	if result != nil {
		result.PhoneNumber = phoneNumber
	}
	return result, err
}

// ListPendingEnrollments returns all enrollment requests with status "pending".
func (s *IdentityService) ListPendingEnrollments(ctx context.Context) ([]*store.UserEnrollment, error) {
	return s.enrollments.ListPendingByTenant(ctx, tenantIDFromContext(ctx))
}

// ListAllEnrollments returns all enrollment requests regardless of status.
func (s *IdentityService) ListAllEnrollments(ctx context.Context) ([]*store.UserEnrollment, error) {
	return s.enrollments.ListAllByTenant(ctx, tenantIDFromContext(ctx))
}

// ApproveEnrollment approves a pending enrollment and creates an active user.
func (s *IdentityService) ApproveEnrollment(ctx context.Context, id string) (*store.User, *store.UserEnrollment, error) {
	// We need to find the enrollment to get the email - list all pending and find by ID
	tenantID := tenantIDFromContext(ctx)
	pending, err := s.enrollments.ListPendingByTenant(ctx, tenantID)
	if err != nil {
		return nil, nil, err
	}
	var target *store.UserEnrollment
	for _, p := range pending {
		if p.ID == id {
			target = p
			break
		}
	}
	if target == nil {
		return nil, nil, fmt.Errorf("enrollment not found or not pending: %s", id)
	}
	if strings.TrimSpace(target.TenantID) != "" {
		tenantID = target.TenantID
		ctx = WithTenant(ctx, tenantID)
	}
	invited, err := s.emailBoundToInvitation(ctx, tenantID, target.Email)
	if err != nil {
		return nil, nil, err
	}
	if !invited {
		if err := s.ensureUserRouteAllowed(ctx, target.Email); err != nil {
			return nil, nil, err
		}
	}
	if err := s.enrollments.Approve(ctx, id, time.Now()); err != nil {
		return nil, nil, err
	}
	// Check if user already exists (e.g. re-approval)
	existing, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, target.Email)
	if err != nil {
		return nil, nil, err
	}
	if existing != nil {
		existing.EnrollmentStatus = "approved"
		existing.Status = "active"
		if err := s.ensureDefaultLLMServiceForUser(ctx, existing.ID, target.Email); err != nil {
			return nil, nil, err
		}
		if err := s.grantInvitationCodeLLMServiceForUser(ctx, tenantID, existing.ID, target.Email); err != nil {
			return nil, nil, err
		}
		// Consume any pending login token so the login poll returns "confirmed".
		s.consumePendingLoginToken(ctx, target.Email)
		if invited {
			s.replaceUserRouteForInvitation(ctx, target.Email)
		} else {
			s.syncUserRoute(ctx, target.Email)
		}
		return existing, target, nil
	}
	if !invited {
		if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, target.Email); err != nil {
			return nil, nil, err
		}
	}
	user, err := s.createApprovedUserForTenantWithOptions(ctx, tenantID, target.Email, true, invited)
	if err != nil {
		return nil, nil, err
	}
	// Consume any pending login token so the login poll returns "confirmed".
	s.consumePendingLoginToken(ctx, target.Email)
	if invited {
		s.replaceUserRouteForInvitation(ctx, target.Email)
	} else {
		s.syncUserRoute(ctx, target.Email)
	}
	return user, target, nil
}

// RejectEnrollment rejects a pending enrollment request.
func (s *IdentityService) RejectEnrollment(ctx context.Context, id string) error {
	tenantID := tenantIDFromContext(ctx)
	pending, err := s.enrollments.ListPendingByTenant(ctx, tenantID)
	if err != nil {
		return err
	}
	found := false
	for _, item := range pending {
		if item != nil && item.ID == id {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("enrollment not found or not pending: %s", id)
	}
	return s.enrollments.Reject(ctx, id, time.Now())
}

// ListPendingLoginTokens returns all unconsumed, non-expired login tokens.
func (s *IdentityService) ListPendingLoginTokens(ctx context.Context) ([]*store.LoginToken, error) {
	return s.loginTok.ListPendingByTenant(ctx, tenantIDFromContext(ctx))
}

// AdminConfirmLoginByEmail consumes the pending login token for the given email
// so that the login poll will see it as confirmed. If the user does not exist yet,
// it creates an approved user first.
func (s *IdentityService) AdminConfirmLoginByEmail(ctx context.Context, email string) (*store.User, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, ErrInvalidEmail
	}
	if err := rejectReservedSystemAccount(email); err != nil {
		return nil, err
	}

	// Ensure the user exists (create if needed).
	tenantID := tenantIDFromContext(ctx)
	// An email can be a verified identity for a phone-first account, whose
	// primary account value is "phone:<number>". Resolve identities first so
	// this administrative flow does not attempt to create a duplicate account.
	user, _, err := s.lookupUserByTenantEmailOrIdentity(ctx, tenantID, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		if err := s.ensureTenantEmailDomainAllowed(ctx, tenantID, email); err != nil {
			return nil, err
		}
		user, err = s.createApprovedUser(ctx, email)
		if err != nil {
			return nil, err
		}
	}

	// Also approve any pending enrollment for this email.
	if pendingEnr, _ := s.enrollments.GetPendingByTenantEmail(ctx, tenantID, email); pendingEnr != nil {
		_ = s.enrollments.Approve(ctx, pendingEnr.ID, time.Now())
	}

	// Consume the pending login token so the login poll returns "confirmed".
	s.consumePendingLoginToken(ctx, email)
	s.syncUserRoute(ctx, email)

	return user, nil
}

// consumePendingLoginToken consumes the pending login token for the given email
// (best-effort, errors are ignored). This allows the login poll to see the token
// as consumed and return "confirmed" with an access token.
func (s *IdentityService) consumePendingLoginToken(ctx context.Context, email string) {
	pending, err := s.loginTok.GetPendingByTenantEmail(ctx, tenantIDFromContext(ctx), email)
	if err != nil || pending == nil {
		return
	}
	_ = s.loginTok.Consume(ctx, pending.ID, time.Now())
}

func (s *IdentityService) ensurePendingApproval(ctx context.Context, email, message string) (*EnrollmentResult, error) {
	return s.ensurePendingApprovalForTenant(ctx, tenantIDFromContext(ctx), email, message)
}

func (s *IdentityService) ensurePendingApprovalForTenant(ctx context.Context, tenantID, email, message string) (*EnrollmentResult, error) {
	pending, err := s.enrollments.GetPendingByTenantEmail(ctx, tenantID, email)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if pending == nil {
		if err := s.enrollments.Create(ctx, &store.UserEnrollment{
			ID:        newID("enr"),
			TenantID:  tenantID,
			Email:     email,
			Status:    "pending",
			Note:      message,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
	}
	return &EnrollmentResult{
		Status:   "pending_approval",
		TenantID: tenantID,
		Message:  message,
		Email:    email,
	}, nil
}

func (s *IdentityService) issueMachineForUser(ctx context.Context, user *store.User, machineName, platform, clientID string) (*EnrollmentResult, error) {
	// Derive a deterministic machine ID from user_id + client_id so the same
	// physical machine always maps to the same record regardless of re-enrollment.
	machineID := deriveMachineID(user.ID, clientID)

	rawToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}

	now := time.Now()

	existing, err := s.machines.GetByID(ctx, machineID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		// Reissue a new token for the existing machine
		if err := s.machines.UpdateTokenHash(ctx, machineID, hashToken(rawToken)); err != nil {
			return nil, err
		}
	} else {
		machine := &store.Machine{
			ID:               machineID,
			TenantID:         user.TenantID,
			UserID:           user.ID,
			ClientID:         clientID,
			Name:             defaultIfEmpty(machineName, "MaClaw Desktop"),
			Platform:         defaultIfEmpty(platform, "unknown"),
			MachineTokenHash: hashToken(rawToken),
			Status:           "offline",
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := s.machines.Create(ctx, machine); err != nil {
			return nil, err
		}
	}

	// Issue a viewer token after the machine operation succeeds, so we don't
	// leave orphan tokens in the DB if machine creation/update fails.
	rawViewerToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	if err := s.viewerTok.Create(ctx, &store.ViewerToken{
		ID:        newID("vt"),
		TenantID:  user.TenantID,
		UserID:    user.ID,
		TokenHash: hashToken(rawViewerToken),
		ExpiresAt: now.Add(30 * 24 * time.Hour),
		CreatedAt: now,
	}); err != nil {
		return nil, err
	}

	return &EnrollmentResult{
		Status:       "approved",
		TenantID:     user.TenantID,
		TenantName:   s.TenantDisplayName(ctx, user.TenantID),
		UserID:       user.ID,
		Email:        user.Email,
		SN:           user.SN,
		MachineID:    machineID,
		MachineToken: rawToken,
		ViewerToken:  rawViewerToken,
	}, nil
}

// deriveMachineID produces a stable, deterministic machine ID from user and client identifiers.
func deriveMachineID(userID, clientID string) string {
	h := sha256.New()
	h.Write([]byte(userID))
	h.Write([]byte(":"))
	h.Write([]byte(clientID))
	return "m_" + hex.EncodeToString(h.Sum(nil))[:16]
}

func (s *IdentityService) ensureEmailAllowed(ctx context.Context, email string) error {
	if s.blocks == nil {
		return nil
	}
	item, err := s.blocks.GetByTenantEmail(ctx, tenantIDFromContext(ctx), email)
	if err != nil {
		return err
	}
	if item != nil {
		return ErrEmailBlocked
	}
	return nil
}

func generateSN() string {
	return fmt.Sprintf("SN-%d-%d", time.Now().UnixNano(), identitySNCounter.Add(1))
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func rejectReservedSystemAccount(email string) error {
	if llmservice.IsSystemLLMUser("", email) {
		return ErrReservedSystemAccount
	}
	return nil
}

func defaultIfEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func normalizeEnrollmentMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "approval":
		return "approval"
	case "manual":
		return "manual"
	default:
		return "open"
	}
}

func (s *IdentityService) enrollmentModeValue(ctx context.Context) (string, error) {
	if s.settings == nil {
		return normalizeEnrollmentMode(s.enrollmentMode), nil
	}
	raw, err := s.settings.Get(ctx, systemKeyEnrollmentMode)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(raw) == "" {
		return normalizeEnrollmentMode(s.enrollmentMode), nil
	}
	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	return normalizeEnrollmentMode(payload.Value), nil
}

func settingsJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `{}`
	}
	return string(data)
}

func (s *IdentityService) buildConfirmURL(rawToken string) string {
	base := s.resolvePublicBaseURL()
	if base == "" {
		base = "http://127.0.0.1:9399"
	}
	return fmt.Sprintf("%s/app/auth/confirm?token=%s", base, url.QueryEscape(rawToken))
}

func (s *IdentityService) buildVerifyEmailURL(rawToken string) string {
	base := s.resolvePublicBaseURL()
	if base == "" {
		base = "http://127.0.0.1:9399"
	}
	return fmt.Sprintf("%s/api/auth/verify-email?token=%s", base, url.QueryEscape(rawToken))
}

func registrationVerificationCode(rawToken string) string {
	sum := sha256.Sum256([]byte("registration-email-verification:" + rawToken))
	n := (int(sum[0])<<16 | int(sum[1])<<8 | int(sum[2])) % 1000000
	return fmt.Sprintf("%06d", n)
}

// resolvePublicBaseURL reads the dynamic public base URL from settings,
// falling back to the static config value passed at construction time.
func (s *IdentityService) resolvePublicBaseURL() string {
	if s == nil || s.settings == nil {
		if s == nil {
			return ""
		}
		return s.publicBaseURL
	}
	raw, err := s.settings.Get(context.Background(), systemKeyPublicBaseURL)
	if err != nil || raw == "" {
		return s.publicBaseURL
	}
	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || payload.Value == "" {
		return s.publicBaseURL
	}
	return strings.TrimRight(payload.Value, "/")
}
