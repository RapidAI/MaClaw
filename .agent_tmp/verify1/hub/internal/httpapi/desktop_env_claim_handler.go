package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// Desktop environment claim.
//
// A desktop environment registers itself as a private computer of one MaClaw
// account. The account is named the way a user names somebody else in the
// share dialogs: an email address or a phone number.
//
// Naming your own account needs no proof, because the caller already holds a
// credential for that account. Naming another account needs a verification
// code that Hub sends to that account's own mailbox or phone, so a machine
// can never take over an account it cannot prove.
//
// The claim hands out the one-time enrollment code. That code is bound to
// the account it was issued for, so it cannot be spent on another account.

// desktopEnvMailer delivers a verification code. It is an interface so the
// claim path can be tested without an SMTP server.
type desktopEnvMailer interface {
	Send(ctx context.Context, to []string, subject string, body string) error
}

// desktopEnvAccounts is what a claim needs from the identity service: the
// caller's identity, the accounts of this tenant, and the phone number an
// account bound. It is an interface so the handlers can be tested without a
// full identity service.
type desktopEnvAccounts interface {
	botAuthenticator
	UsersRepo() store.UserRepository
	BoundPhoneNumberForUser(ctx context.Context, user *store.User) (string, error)
}

// desktopEnvClaimRate keeps one signed-in account from mailing or texting
// every other account of the tenant. The per-account cooldown inside the
// verification store does not help here: the accounts are different.
const (
	desktopEnvClaimRateWindow = 10 * time.Minute
	desktopEnvClaimRateMax    = 5
)

var desktopEnvClaimRateState = struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}{hits: map[string][]time.Time{}}

// desktopEnvClaimRateAllow records one verification request and reports
// whether it fits in the window.
func desktopEnvClaimRateAllow(tenantID, requester string) bool {
	key := strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(requester)
	now := time.Now()
	desktopEnvClaimRateState.mu.Lock()
	defer desktopEnvClaimRateState.mu.Unlock()
	hits := desktopEnvClaimRateState.hits[key]
	kept := hits[:0]
	for _, at := range hits {
		if now.Sub(at) < desktopEnvClaimRateWindow {
			kept = append(kept, at)
		}
	}
	if len(kept) >= desktopEnvClaimRateMax {
		desktopEnvClaimRateState.hits[key] = kept
		return false
	}
	desktopEnvClaimRateState.hits[key] = append(kept, now)
	return true
}

// desktopEnvClaimAccount is the account a claim names, resolved from what
// the user typed. The Hub never trusts the typed string: it looks the
// account up, so a typo cannot invent one.
type desktopEnvClaimAccount struct {
	UserID string // the account that will own the computer
	Kind   string // "email" or "phone"
	Email  string
	Phone  string
}

// PostDesktopEnvClaimHandler POST /api/v1/bots/desktop-env/claim
// Body: {"account": "user@example.com" or "17000000000"}
//
// The caller's own account gets an enrollment code right away. Any other
// account gets a verification code first and no code yet.
func PostDesktopEnvClaimHandler(identity desktopEnvAccounts, reg *edgenode.Registry, mailer desktopEnvMailer, system store.SystemSettingsRepository, smsFactory registrationSMSProviderFactory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		var in struct {
			Account string   `json:"account"`
			Devices []string `json:"devices"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", "invalid claim")
			return
		}
		devices, deviceErr := desktopEnvClaimDevices(in.Devices)
		if deviceErr != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", deviceErr.Error())
			return
		}
		account, err := resolveDesktopEnvClaimAccount(r.Context(), identity, principal.TenantID, in.Account)
		if err != nil {
			writeDesktopEnvClaimError(w, err)
			return
		}
		// The caller's own account: the credential it already holds is the
		// proof, so no verification round trip is needed.
		if strings.EqualFold(account.UserID, principal.UserID) {
			codes, issueErr := issueDesktopEnvClaimCodes(principal.TenantID, account.UserID, principal.UserID, devices)
			if issueErr != nil {
				writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", issueErr.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":       true,
				"verified": true,
				"codes":    codes,
				"account":  account.UserID,
			})
			return
		}
		// Another account: prove it before anything is issued.
		if !desktopEnvClaimRateAllow(principal.TenantID, principal.UserID) {
			writeError(w, http.StatusTooManyRequests, "DESKTOP_ENV_RATE_LIMITED", "too many verification codes requested, please wait a few minutes")
			return
		}
		sentTo, sendErr := sendDesktopEnvClaimVerification(r, mailer, system, smsFactory, principal.TenantID, account)
		if sendErr != nil {
			writeDesktopEnvClaimError(w, sendErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"verified": false,
			"account":  account.UserID,
			"kind":     account.Kind,
			"sent_to":  sentTo,
		})
	}
}

// PostDesktopEnvClaimVerifyHandler POST /api/v1/bots/desktop-env/claim/verify
// Body: {"account": "...", "code": "123456"}
//
// The verification code proves the requester may name that account. The
// enrollment code it returns is bound to the same account.
func PostDesktopEnvClaimVerifyHandler(identity desktopEnvAccounts, reg *edgenode.Registry, system store.SystemSettingsRepository, smsFactory registrationSMSProviderFactory) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		var in struct {
			Account string   `json:"account"`
			Code    string   `json:"code"`
			Devices []string `json:"devices"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", "invalid claim")
			return
		}
		devices, deviceErr := desktopEnvClaimDevices(in.Devices)
		if deviceErr != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", deviceErr.Error())
			return
		}
		account, err := resolveDesktopEnvClaimAccount(r.Context(), identity, principal.TenantID, in.Account)
		if err != nil {
			writeDesktopEnvClaimError(w, err)
			return
		}
		verifyCode := strings.TrimSpace(in.Code)
		if verifyCode == "" {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", "verification code is required")
			return
		}
		verified, verifyErr := consumeDesktopEnvClaimVerification(r, system, smsFactory, principal.TenantID, account, verifyCode)
		if verifyErr != nil {
			writeDesktopEnvClaimError(w, verifyErr)
			return
		}
		if !verified {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_VERIFY", "verification code is invalid or expired")
			return
		}
		codes, issueErr := issueDesktopEnvClaimCodes(principal.TenantID, account.UserID, principal.UserID, devices)
		if issueErr != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", issueErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"verified": true,
			"codes":    codes,
			"account":  account.UserID,
		})
	}
}

// desktopEnvClaimDevices are the computers one claim covers. One code is
// issued per computer: a code is spent on the first enroll, so a machine
// that drives a Mac and an iOS simulator needs a code for each.
func desktopEnvClaimDevices(devices []string) ([]string, error) {
	out := make([]string, 0, len(devices))
	for _, raw := range devices {
		if !desktop.ValidDeviceKind(raw) {
			return nil, errors.New("unknown device kind")
		}
		kind := desktop.NormalizeDeviceKind(raw)
		seen := false
		for _, item := range out {
			if item == kind {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, kind)
		}
	}
	if len(out) == 0 {
		// The plain screen of the machine that registers.
		out = append(out, "")
	}
	return out, nil
}

// issueDesktopEnvClaimCodes issues one enrollment code per computer. Every
// code is bound to the account that will own the computer, and records who
// asked for it.
func issueDesktopEnvClaimCodes(tenantID, account, requester string, devices []string) (map[string]string, error) {
	codes := map[string]string{}
	for _, device := range devices {
		code, err := desktopEnvBook(tenantID).IssueForDevice(account, requester, device)
		if err != nil {
			return nil, err
		}
		codes[device] = code.Code
	}
	return codes, nil
}

// resolveDesktopEnvClaimAccount turns what the user typed into the account
// that will own the computer.
func resolveDesktopEnvClaimAccount(ctx context.Context, identity desktopEnvAccounts, tenantID, typed string) (desktopEnvClaimAccount, error) {
	out := desktopEnvClaimAccount{}
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return out, errors.New("account is required")
	}
	if identity == nil || identity.UsersRepo() == nil {
		return out, errors.New("account lookup is unavailable")
	}
	kind, value := desktopEnvClaimIdentityKind(typed)
	if value == "" {
		return out, errors.New("account must be an email address or a phone number")
	}
	ctx = auth.WithTenant(ctx, tenantID)
	var (
		user *store.User
		err  error
	)
	if kind == "phone" {
		user, err = identity.UsersRepo().GetByTenantIdentity(ctx, tenantID, "phone", value)
	} else {
		user, err = identity.UsersRepo().GetByTenantEmail(ctx, tenantID, value)
	}
	if err != nil {
		return out, err
	}
	if user == nil || strings.TrimSpace(user.ID) == "" {
		return out, errors.New("this account does not exist on this hub")
	}
	out.UserID = user.ID
	out.Kind = kind
	if kind == "phone" {
		phone, phoneErr := identity.BoundPhoneNumberForUser(ctx, user)
		if phoneErr != nil {
			return out, phoneErr
		}
		if strings.TrimSpace(phone) == "" {
			return out, errors.New("this account has no verified phone number")
		}
		out.Phone = phone
		return out, nil
	}
	out.Email = value
	return out, nil
}

// desktopEnvClaimIdentityKind decides how the typed account is read and
// returns its canonical form.
func desktopEnvClaimIdentityKind(typed string) (string, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return "", ""
	}
	if strings.Contains(typed, "@") {
		email := strings.ToLower(typed)
		if !looksLikeRegistrationContactEmail(email) {
			return "", ""
		}
		return "email", email
	}
	phone := normalizePhoneNumber(typed)
	if !validRegistrationPhoneNumber(phone) {
		return "", ""
	}
	return "phone", phone
}

// desktopEnvClaimVerifyKey is where the verification code of one account
// waits. The kind is part of the key so a code sent to the mailbox and a
// code sent to the phone never overwrite each other.
func desktopEnvClaimVerifyKey(account desktopEnvClaimAccount) string {
	return "desktopenv:" + account.Kind + ":" + account.UserID
}

// sendDesktopEnvClaimVerification sends the verification code to the
// account's own address and returns a masked form of it for the UI.
func sendDesktopEnvClaimVerification(r *http.Request, mailer desktopEnvMailer, system store.SystemSettingsRepository, smsFactory registrationSMSProviderFactory, tenantID string, account desktopEnvClaimAccount) (string, error) {
	switch account.Kind {
	case "email":
		if mailer == nil {
			return "", errors.New("mail delivery is not configured on this hub")
		}
		code, err := generateVerifyCode()
		if err != nil {
			return "", err
		}
		key := desktopEnvClaimVerifyKey(account)
		previous := snapshotVerifyCode(tenantID, key)
		if !storeVerifyCode(tenantID, key, code) {
			return "", errors.New("please wait a minute before requesting another verification code")
		}
		body := fmt.Sprintf("您的桌面环境注册验证码是: %s\r\n\r\n验证码 %d 分钟内有效。如非本人操作，请忽略此消息。", code, int(verifyCodeTTL.Minutes()))
		if err := mailer.Send(auth.WithTenant(r.Context(), tenantID), []string{account.Email}, "MaClaw 桌面环境注册验证码", body); err != nil {
			if !rollbackVerifyCode(tenantID, key, code, previous) {
				log.Printf("[desktop-env] claim code rollback skipped tenant_id=%s reason=code_replaced", tenantID)
			}
			return "", errors.New("verification code could not be delivered")
		}
		return maskDesktopEnvClaimEmail(account.Email), nil
	case "phone":
		cfg, err := loadRegistrationAuthConfigForTenant(r, system, tenantID)
		if err != nil {
			return "", err
		}
		cfg, ok := registrationSMSEffectiveAuthConfig(cfg, true)
		if !ok {
			return "", errors.New("phone verification is not configured on this hub")
		}
		if smsFactory == nil {
			smsFactory = aliyunDypnsProviderForRegistration
		}
		sendReq, err := buildAliyunSMSVerifyCodeSendRequest(cfg, registrationSMSBusinessVerifyBoundPhone, account.Phone)
		if err != nil {
			return "", err
		}
		if err := smsFactory(cfg).SendVerifyCode(r.Context(), sendReq); err != nil {
			return "", errors.New("verification code could not be delivered")
		}
		return maskDesktopEnvClaimPhone(account.Phone), nil
	default:
		return "", errors.New("account must be an email address or a phone number")
	}
}

// consumeDesktopEnvClaimVerification checks the verification code of one
// account. Email codes are checked against Hub's own code store; phone codes
// are checked by the provider that sent them.
func consumeDesktopEnvClaimVerification(r *http.Request, system store.SystemSettingsRepository, smsFactory registrationSMSProviderFactory, tenantID string, account desktopEnvClaimAccount, code string) (bool, error) {
	switch account.Kind {
	case "email":
		ok, locked := consumeVerifyCode(tenantID, desktopEnvClaimVerifyKey(account), code)
		if locked {
			return false, errors.New("too many wrong attempts, please request a new verification code")
		}
		return ok, nil
	case "phone":
		cfg, err := loadRegistrationAuthConfigForTenant(r, system, tenantID)
		if err != nil {
			return false, err
		}
		cfg, ok := registrationSMSEffectiveAuthConfig(cfg, true)
		if !ok {
			return false, errors.New("phone verification is not configured on this hub")
		}
		if smsFactory == nil {
			smsFactory = aliyunDypnsProviderForRegistration
		}
		checkReq, err := buildAliyunSMSVerifyCodeCheckRequest(account.Phone, code, cfg.CodeLength)
		if err != nil {
			return false, nil
		}
		valid, err := smsFactory(cfg).CheckVerifyCode(r.Context(), checkReq)
		if err != nil {
			return false, nil
		}
		return valid, nil
	default:
		return false, errors.New("account must be an email address or a phone number")
	}
}

// maskDesktopEnvClaimEmail hides all but the first character of the local
// part, so the requester learns where the code went without learning the
// whole address.
func maskDesktopEnvClaimEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return "***"
	}
	local := email[:at]
	domain := email[at:]
	head := string([]rune(local)[:1])
	return head + "***" + domain
}

// maskDesktopEnvClaimPhone keeps the last four digits.
func maskDesktopEnvClaimPhone(phone string) string {
	digits := normalizePhoneNumber(phone)
	if len(digits) <= 4 {
		return "***"
	}
	return "****" + digits[len(digits)-4:]
}

// writeDesktopEnvClaimError maps a claim failure to a status the client can
// act on.
func writeDesktopEnvClaimError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "does not exist on this hub"):
		writeError(w, http.StatusNotFound, "DESKTOP_ENV_ACCOUNT", message)
	case strings.Contains(message, "not configured on this hub"), strings.Contains(message, "could not be delivered"):
		writeError(w, http.StatusServiceUnavailable, "DESKTOP_ENV_VERIFY", message)
	case strings.Contains(message, "please wait a minute"):
		writeError(w, http.StatusTooManyRequests, "DESKTOP_ENV_RATE_LIMITED", message)
	case strings.Contains(message, "too many wrong attempts"):
		writeError(w, http.StatusTooManyRequests, "DESKTOP_ENV_VERIFY", message)
	default:
		writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CLAIM", message)
	}
}
