package guiapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// desktopEnvClaimState is the registration that waits for a verification
// code. The hub issues enrollment codes only after the named account is
// proven, so the claim waits for the code the user reads out of a mailbox
// or a phone.
type desktopEnvClaimState struct {
	Pending bool
	Account string
	Devices []string
	Hub     string
	Kind    string
	SentTo  string
}

// desktopEnvClaim is what the hub answers to a claim.
type desktopEnvClaim struct {
	OK       bool              `json:"ok"`
	Verified bool              `json:"verified"`
	Codes    map[string]string `json:"codes"`
	Account  string            `json:"account"`
	Kind     string            `json:"kind"`
	SentTo   string            `json:"sent_to"`
}

// The two answers that send a registration down another road instead of
// ending it.
var (
	// errDesktopEnvAccountRefused means the hub will not register this
	// computer for the named account without proof. The verification code
	// flow is the road that leads on.
	errDesktopEnvAccountRefused = errors.New("this account is not yours")
	// errDesktopEnvNoDirectRegister means the hub has no direct
	// registration endpoint. An older hub registers the computer the way
	// it always did.
	errDesktopEnvNoDirectRegister = errors.New("this hub has no direct registration")
)

// desktopEnvErrorCodeIs reports whether a hub failure carried a code.
func desktopEnvErrorCodeIs(err error, code string) bool {
	var coded *desktopCodedError
	if !errors.As(err, &coded) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(coded.Code), strings.TrimSpace(code))
}

// register registers this computer with a hub as a private computer of the
// named account, the way a private bot registers. The client registers
// itself: the hub issues the enrollment code and spends it, so nobody has
// to hand out a code for a computer the person owns.
//
// The account is named the way a person names somebody else: an email
// address or a phone number. A hub that will not register the computer for
// that account asks for a verification code instead, and the registration
// continues there.
func (s *desktopEnvService) register(ctx context.Context, hubURL, account string, devices []string) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	hub, err := s.registrationHub(hubURL)
	if err != nil {
		return err
	}
	kinds, err := s.registrationDevices(devices)
	if err != nil {
		return err
	}
	account = s.registrationAccount(account)
	if account == "" {
		return errors.New("this GUI is not signed in to a MaClaw account")
	}
	// The direct registration carries the account id of this GUI when the
	// named account is the one this GUI is signed in to: the hub compares
	// it with the caller, so the registration does not depend on the
	// account row of an address. A named account that is somebody else's
	// is refused by the hub, and the verification code flow takes over.
	direct := s.registrationOwnAccount(account)
	if direct == "" {
		direct = account
	}
	err = s.registerDirect(ctx, hub, direct, kinds)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errDesktopEnvAccountRefused) && !errors.Is(err, errDesktopEnvNoDirectRegister) {
		return desktopEnvClaimError(err)
	}
	return s.claimAndEnroll(ctx, hub, account, kinds)
}

// registerDirect registers every computer with the hub directly. The hub
// issues and spends the enrollment code itself, so the person never has to
// ask an administrator for one.
func (s *desktopEnvService) registerDirect(ctx context.Context, hub, account string, kinds []string) error {
	for _, kind := range kinds {
		if err := s.enrollDeviceDirect(ctx, hub, account, kind); err != nil {
			return err
		}
	}
	return nil
}

// registrationAccount is the account a registration names. The hub reads an
// email address or a phone number. The panel pre-fills the signed-in
// account, and that account is named by its own address when the account id
// is not one.
func (s *desktopEnvService) registrationAccount(typed string) string {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		typed = strings.TrimSpace(s.account())
	}
	if typed != "" && typed == strings.TrimSpace(s.account()) {
		if email := s.accountEmail(); email != "" {
			return email
		}
	}
	return typed
}

// registrationOwnAccount is the account id of this GUI when the named
// account is the one this GUI is signed in to, and empty when the named
// account is somebody else's. The id is what the hub compares with the
// caller, so a registration does not depend on the account row of an
// address.
func (s *desktopEnvService) registrationOwnAccount(typed string) string {
	typed = strings.TrimSpace(typed)
	own := strings.TrimSpace(s.account())
	if own == "" {
		return ""
	}
	if typed == "" || typed == own {
		return own
	}
	if email := strings.TrimSpace(s.accountEmail()); email != "" && strings.EqualFold(typed, email) {
		return own
	}
	return ""
}

// accountEmail is the address this GUI signed in with.
func (s *desktopEnvService) accountEmail() string {
	if s == nil || s.app == nil {
		return ""
	}
	cfg, err := s.app.LoadConfig()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cfg.RemoteEmail)
}

// registrationHub is the hub a registration goes to. Only the hub this GUI
// is registered with can issue a registration code, so another hub needs a
// pasted enrollment code.
func (s *desktopEnvService) registrationHub(hubURL string) (string, error) {
	hubURL = strings.TrimSpace(hubURL)
	if hubURL == "" {
		hubURL = s.defaultHub()
	}
	hub, err := edgelink.NormalizeHubURL(hubURL)
	if err != nil {
		return "", err
	}
	if !s.sameHub(hub) {
		return "", errors.New("this hub cannot issue a registration code; paste an enrollment code instead")
	}
	return hub, nil
}

// registrationDevices are the computers this registration covers. Every
// computer needs its own device to be ready.
func (s *desktopEnvService) registrationDevices(devices []string) ([]string, error) {
	out := []string{}
	for _, raw := range devices {
		kind := desktop.NormalizeDeviceKind(raw)
		if kind == "" {
			return nil, fmt.Errorf("unknown device kind %q", strings.TrimSpace(raw))
		}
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
		out = append(out, desktopEnvDeviceMacOS)
	}
	for _, kind := range out {
		if kind != iosSimTargetKind {
			continue
		}
		if !s.iosSim().Available {
			return nil, errors.New("this machine has no booted iOS Simulator")
		}
	}
	return out, nil
}

// claimAndEnroll asks the hub for enrollment codes and spends them. A hub
// that does not know the account answers with a verification request; the
// codes come after the verification code is answered.
func (s *desktopEnvService) claimAndEnroll(ctx context.Context, hub, account string, kinds []string) error {
	claim, err := s.requestClaim(ctx, account, kinds)
	if err != nil {
		return err
	}
	if !claim.Verified {
		s.mu.Lock()
		s.claim = desktopEnvClaimState{
			Pending: true,
			Account: firstNonEmpty(claim.Account, account),
			Devices: kinds,
			Hub:     hub,
			Kind:    claim.Kind,
			SentTo:  claim.SentTo,
		}
		s.errText = ""
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	// The registration is done: the account stays visible, the code
	// request does not.
	s.claim = desktopEnvClaimState{Account: firstNonEmpty(claim.Account, account)}
	s.mu.Unlock()
	return s.enrollDevices(ctx, hub, firstNonEmpty(claim.Account, account), claim.Codes, kinds)
}

// claim asks the hub to name the account and to issue one enrollment code
// per computer. The hub answers with the codes, or with a verification
// request when the account is not this GUI's own.
func (s *desktopEnvService) requestClaim(ctx context.Context, account string, kinds []string) (desktopEnvClaim, error) {
	out := desktopEnvClaim{}
	if s == nil || s.app == nil {
		return out, errors.New("this GUI is not signed in to a MaClaw account")
	}
	// The hub reads an empty device list as "this machine's own screen"
	// and issues that code under an empty key.
	body := map[string]any{"account": account, "devices": desktopEnvClaimDevices(s.hostPlatform(), kinds)}
	if err := s.app.desktopBotCall(ctx, http.MethodPost, "/api/v1/bots/desktop-env/claim", body, &out, 30*time.Second); err != nil {
		return out, desktopEnvClaimError(err)
	}
	return out, nil
}

// verifyRegistration finishes a claim the hub asked a verification code
// for.
func (s *desktopEnvService) verifyRegistration(ctx context.Context, code string) error {
	s.mu.Lock()
	pending := s.claim
	s.mu.Unlock()
	if !pending.Pending {
		return errors.New("there is no registration waiting for a verification code")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("the verification code is required")
	}
	claim, err := s.verifyClaim(ctx, pending.Account, code, pending.Devices)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.claim = desktopEnvClaimState{Account: firstNonEmpty(claim.Account, pending.Account)}
	s.mu.Unlock()
	return s.enrollDevices(ctx, pending.Hub, firstNonEmpty(claim.Account, pending.Account), claim.Codes, pending.Devices)
}

// verifyClaim answers the verification round trip and returns the
// enrollment codes.
func (s *desktopEnvService) verifyClaim(ctx context.Context, account, code string, kinds []string) (desktopEnvClaim, error) {
	out := desktopEnvClaim{}
	if s == nil || s.app == nil {
		return out, errors.New("this GUI is not signed in to a MaClaw account")
	}
	body := map[string]any{"account": account, "code": code, "devices": desktopEnvClaimDevices(s.hostPlatform(), kinds)}
	if err := s.app.desktopBotCall(ctx, http.MethodPost, "/api/v1/bots/desktop-env/claim/verify", body, &out, 30*time.Second); err != nil {
		return out, desktopEnvClaimError(err)
	}
	return out, nil
}

// enrollDevices spends one enrollment code per computer. Every computer
// uses the code the hub issued for its own device kind; a code is one-time
// and never serves another computer.
func (s *desktopEnvService) enrollDevices(ctx context.Context, hub, account string, codes map[string]string, kinds []string) error {
	for _, kind := range kinds {
		hubKind := s.hubDeviceKind(kind)
		code := strings.TrimSpace(codes[hubKind])
		if code == "" {
			return fmt.Errorf("the hub issued no enrollment code for %s", kind)
		}
		if err := s.enrollDevice(ctx, hub, account, code, kind); err != nil {
			return err
		}
	}
	return nil
}

// desktopEnvClaimError turns a hub claim failure into a fixed sentence the
// panel can translate.
func desktopEnvClaimError(err error) error {
	if err == nil {
		return nil
	}
	var coded *desktopCodedError
	if errors.As(err, &coded) {
		switch coded.Code {
		case "DESKTOP_ENV_ACCOUNT":
			return errors.New("this account is not on this hub")
		case "DESKTOP_ENV_VERIFY":
			return errors.New("this hub cannot send a verification code")
		case "DESKTOP_ENV_RATE_LIMITED":
			return errors.New("too many registration attempts; try again later")
		case "DESKTOP_ENV_CLAIM":
			if strings.TrimSpace(coded.Message) != "" {
				return fmt.Errorf("%s", coded.Message)
			}
			return errors.New("the hub refused this registration")
		case "DESKTOP_ENV_ENROLL":
			return errors.New("the hub refused this registration")
		case "EDGE_DISABLED":
			return errors.New("desktop registration is disabled on this hub")
		}
	}
	return err
}
