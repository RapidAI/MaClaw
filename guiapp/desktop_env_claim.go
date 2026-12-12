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
	Pending bool     `json:"pending,omitempty"`
	Account string   `json:"account,omitempty"`
	Devices []string `json:"devices,omitempty"`
	Hub     string   `json:"hub,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	SentTo  string   `json:"sent_to,omitempty"`
	// Requested is the account string this registration was started with.
	// The hub may answer with a different account id.
	Requested string `json:"requested,omitempty"`
	// Codes are enrollment codes the hub already issued. They stay here
	// until every computer is enrolled, so a failed enroll can be retried
	// without spending a second verification code. The state file keeps
	// them too: a restart used to forget the claim, and the next Register
	// click asked the hub for a second code.
	Codes map[string]string `json:"codes,omitempty"`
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
	// One read names the account and decides whether it is this sign-in.
	// Two reads could disagree if the signed-in address changed between them.
	signed := s.signedInAccount()
	account = signed.named(account)
	if account == "" {
		return errors.New("this GUI is not signed in to a MaClaw account")
	}
	// The direct registration carries the account id of this GUI when the
	// named account is the one this GUI is signed in to: the hub compares
	// it with the caller, so the registration does not depend on the
	// account row of an address. A named account that is somebody else's
	// is refused by the hub, and the verification code flow takes over.
	direct := signed.ownID(account)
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
// email address or a phone number. The panel pre-fills that address, and a
// registration that still names the internal account id is rewritten to it.
func (s *desktopEnvService) registrationAccount(typed string) string {
	return s.signedInAccount().named(typed)
}

// named is the email or phone a registration says. An empty field means
// this sign-in. The internal id is rewritten to the address the person
// knows when that address exists.
func (a signedInAccount) named(typed string) string {
	typed = strings.TrimSpace(desktopEnvFoldTyped(typed))
	if typed == "" {
		typed = a.id
	}
	if typed != "" && typed == a.id {
		if contact := a.contact(); contact != "" {
			return contact
		}
	}
	// The hub stores the digits of a phone. A leading 86 would miss the
	// number the person actually registered.
	if phone, ok := desktopEnvCanonicalPhone(typed); ok {
		return phone
	}
	return typed
}

// ownID is this sign-in's account id when typed names it, and empty when
// typed names somebody else. The id is what the hub compares with the
// caller, so a registration does not depend on the account row of an
// address.
func (a signedInAccount) ownID(typed string) string {
	typed = strings.TrimSpace(typed)
	if a.id == "" {
		return ""
	}
	if typed == "" || typed == a.id || a.owns(typed) {
		return a.id
	}
	return ""
}

// signedInAccount is the account this GUI is signed in to, read once.
type signedInAccount struct {
	id    string
	email string
	phone string
}

func (s *desktopEnvService) signedInAccount() signedInAccount {
	if s == nil || s.app == nil {
		return signedInAccount{}
	}
	cfg, err := s.app.LoadConfig()
	if err != nil {
		return signedInAccount{}
	}
	out := signedInAccount{
		id:    strings.TrimSpace(cfg.RemoteUserID),
		email: strings.TrimSpace(cfg.RemoteEmail),
		phone: normalizeRemoteRegistrationPhoneNumber(cfg.RemoteMobile),
	}
	if out.id == "" {
		out.id = out.email
	}
	return out
}

// contact is the email or phone a person can read. An email has to contain
// @, so an internal id left in that field is not shown. A phone-only
// sign-in uses the phone.
func (a signedInAccount) contact() string {
	if strings.Contains(a.email, "@") {
		return a.email
	}
	if national := desktopEnvCNMobile(a.phone); national != "" {
		return national
	}
	return a.phone
}

// owns reports whether the typed email or phone is this sign-in. Another
// person's address is not, and a sentence that merely contains the digits
// is not a phone number.
func (a signedInAccount) owns(typed string) bool {
	typed = strings.TrimSpace(desktopEnvFoldTyped(typed))
	if typed == "" {
		return false
	}
	if strings.Contains(a.email, "@") && strings.EqualFold(typed, a.email) {
		return true
	}
	return desktopEnvSamePhone(a.phone, typed)
}

// desktopEnvSamePhone reports whether typed is the stored mobile.
func desktopEnvSamePhone(stored, typed string) bool {
	left, okL := desktopEnvCanonicalPhone(stored)
	right, okR := desktopEnvCanonicalPhone(typed)
	return okL && okR && left == right
}

// desktopEnvCNMobile is the 11-digit mobile inside digits. One leading 86
// or 0086 is the country code, and one 0 after it is the trunk prefix.
// An 11-digit number that did not have that prefix is returned unchanged,
// so a short number cannot pick up a country code.
func desktopEnvCNMobile(digits string) string {
	rest := digits
	switch {
	case strings.HasPrefix(digits, "0086"):
		rest = digits[len("0086"):]
	case strings.HasPrefix(digits, "86") && len(digits) > len("86"):
		rest = digits[len("86"):]
	}
	if rest != digits {
		if strings.HasPrefix(rest, "0") {
			rest = rest[1:]
		}
		if len(rest) == 11 && strings.HasPrefix(rest, "1") {
			return rest
		}
	}
	if len(digits) == 11 {
		return digits
	}
	return ""
}

// desktopEnvCanonicalPhone is the phone the hub can look up. An 11-digit
// mobile is sent without a leading 86. Anything with a letter is not a phone.
func desktopEnvCanonicalPhone(typed string) (string, bool) {
	digits, ok := desktopEnvPhoneDigits(typed)
	if !ok {
		return "", false
	}
	if national := desktopEnvCNMobile(digits); national != "" {
		return national, true
	}
	return digits, true
}

// desktopEnvFoldTyped makes a fullwidth address comparable. A Chinese
// input method writes ＋, ＠, －, fullwidth digits, and an ideographic space.
func desktopEnvFoldTyped(typed string) string {
	var b strings.Builder
	b.Grow(len(typed))
	for _, r := range typed {
		switch {
		case r >= '０' && r <= '９':
			b.WriteByte(byte('0' + r - '０'))
		case r == '＋':
			b.WriteByte('+')
		case r == '－' || r == '−':
			b.WriteByte('-')
		case r == '＠':
			b.WriteByte('@')
		case r == '　' || r == '\u00a0':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// desktopEnvPhoneDigits is the digits of a phone-shaped token. Letters keep
// a note or an id from being read as the signed-in mobile.
func desktopEnvPhoneDigits(typed string) (string, bool) {
	typed = strings.TrimSpace(desktopEnvFoldTyped(typed))
	if typed == "" || strings.Contains(typed, "@") {
		return "", false
	}
	var b strings.Builder
	for _, r := range typed {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' || r == '-' || r == ' ' || r == '(' || r == ')' || r == '.':
		default:
			return "", false
		}
	}
	digits := b.String()
	if len(digits) < 6 || len(digits) > 20 {
		return "", false
	}
	return digits, true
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

// claimAndEnrollNew asks the hub for enrollment codes and spends them.
func (s *desktopEnvService) claimAndEnrollNew(ctx context.Context, hub, account string, kinds []string) error {
	claim, err := s.requestClaim(ctx, account, kinds)
	if err != nil {
		return err
	}
	if !claim.Verified {
		s.mu.Lock()
		s.claim = desktopEnvClaimState{
			Pending:   true,
			Account:   firstNonEmpty(claim.Account, account),
			Requested: account,
			Devices:   append([]string(nil), kinds...),
			Hub:       hub,
			Kind:      claim.Kind,
			SentTo:    claim.SentTo,
		}
		s.errText = ""
		s.mu.Unlock()
		// The hub has already sent the code. Remembering the claim is
		// what lets a restarted GUI keep that same code.
		s.persistClaim()
		return nil
	}
	enrollAccount := firstNonEmpty(claim.Account, account)
	codes := s.keepEnrollCodes(hub, enrollAccount, account, kinds, claim.Codes, false, claim.Kind, claim.SentTo)
	return s.enrollDevices(ctx, hub, enrollAccount, codes, kinds)
}

// claimAndEnroll asks the hub for enrollment codes and spends them. A hub
// that does not know the account answers with a verification request; the
// codes come after the verification code is answered. Codes already issued
// for this same registration are spent again instead of asking the hub for
// a second set.
func (s *desktopEnvService) claimAndEnroll(ctx context.Context, hub, account string, kinds []string) error {
	if pending, ok := s.reusableClaim(hub, account, kinds); ok {
		if pending.Pending && len(pending.Codes) == 0 && !s.enrollmentStarted(pending.Devices) {
			// The hub already asked for a verification code. Asking
			// again sends a second code and the one in the panel no
			// longer matches.
			return nil
		}
		return s.enrollDevices(ctx, hub, firstNonEmpty(pending.Account, account), pending.Codes, pending.Devices)
	}
	return s.claimAndEnrollNew(ctx, hub, account, kinds)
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
	if len(pending.Codes) > 0 || s.enrollmentStarted(pending.Devices) {
		// The hub already spent the verification code. Enroll again with
		// the codes it issued, or bring back a computer it already
		// accepted, instead of asking for another code.
		return s.enrollDevices(ctx, pending.Hub, firstNonEmpty(pending.Account, pending.Requested), pending.Codes, pending.Devices)
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("the verification code is required")
	}
	claim, err := s.verifyClaim(ctx, pending.Account, code, pending.Devices)
	if err != nil {
		return err
	}
	enrollAccount := firstNonEmpty(claim.Account, pending.Account)
	codes := s.keepEnrollCodes(pending.Hub, enrollAccount, pending.Requested, pending.Devices, claim.Codes, true, pending.Kind, pending.SentTo)
	return s.enrollDevices(ctx, pending.Hub, enrollAccount, codes, pending.Devices)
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
		s.mu.Lock()
		code := ""
		if codes != nil {
			code = strings.TrimSpace(codes[hubKind])
		}
		s.mu.Unlock()
		if code == "" {
			if !s.kindEnrolled(kind) {
				return fmt.Errorf("the hub issued no enrollment code for %s", kind)
			}
			// The hub already accepted this computer. A retry must store
			// it and open its tunnel again, not spend another code.
			if err := s.restoreEnrolledDevice(ctx, kind); err != nil {
				return err
			}
			continue
		}
		before := s.enrolledNodeID(kind)
		if err := s.enrollDevice(ctx, hub, account, code, kind); err != nil {
			// The node id changes only after the hub has spent the code
			// and this process has stored the computer. A later disk or
			// tunnel error must not send that code again.
			if after := s.enrolledNodeID(kind); after != "" && after != before {
				s.forgetClaimCode(codes, hubKind)
			}
			return err
		}
		s.forgetClaimCode(codes, hubKind)
	}
	s.finishClaim(account)
	return nil
}

// keepEnrollCodes remembers codes the hub already issued. pending stays
// true when the person is still on the verification step, so a failed
// enroll can be retried from that step.
func (s *desktopEnvService) keepEnrollCodes(hub, account, requested string, kinds []string, codes map[string]string, pending bool, kind, sentTo string) map[string]string {
	stored := map[string]string{}
	for key, value := range codes {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		stored[key] = value
	}
	s.mu.Lock()
	s.claim = desktopEnvClaimState{
		Pending:   pending,
		Account:   account,
		Requested: requested,
		Devices:   append([]string(nil), kinds...),
		Hub:       hub,
		Kind:      kind,
		SentTo:    sentTo,
		Codes:     stored,
	}
	s.mu.Unlock()
	s.persistClaim()
	return stored
}

// reusableClaim is a registration whose codes were issued but not all
// spent. The same hub, the same requested account and the same computers
// retry those codes.
func (s *desktopEnvService) reusableClaim(hub, account string, kinds []string) (desktopEnvClaimState, bool) {
	if s == nil {
		return desktopEnvClaimState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	claim := s.claim
	// A verification that has not been answered yet is the same
	// registration. Codes already issued, and a computer the hub already
	// accepted, are too.
	if claim.Hub != hub || (len(claim.Codes) == 0 && !claim.Pending && !s.kindAnyEnrolledLocked(claim.Devices)) {
		return desktopEnvClaimState{}, false
	}
	if claim.Requested != account && claim.Account != account {
		return desktopEnvClaimState{}, false
	}
	if len(claim.Devices) != len(kinds) {
		return desktopEnvClaimState{}, false
	}
	for i := range kinds {
		if claim.Devices[i] != kinds[i] {
			return desktopEnvClaimState{}, false
		}
	}
	return claim, true
}

func (s *desktopEnvService) forgetClaimCode(codes map[string]string, hubKind string) {
	if s == nil {
		delete(codes, hubKind)
		return
	}
	// codes is the map stored on the claim. Status reads that map under
	// s.mu, so the delete has to take the same lock.
	s.mu.Lock()
	delete(codes, hubKind)
	delete(s.claim.Codes, hubKind)
	s.mu.Unlock()
	s.persistClaim()
}

func (s *desktopEnvService) finishClaim(account string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if account == "" {
		account = s.claim.Account
	}
	s.claim = desktopEnvClaimState{Account: account}
	s.mu.Unlock()
	s.persistClaim()
}

// persistClaim writes the registration that is still in progress. A
// restart then shows the same verification and spends the same enrollment
// codes. A disk error does not hide a code the hub has already sent; the
// running process still has the claim.
func (s *desktopEnvService) persistClaim() {
	if s == nil {
		return
	}
	_ = s.writeState()
}

func (s *desktopEnvService) kindEnrolled(kind string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kindEnrolledLocked(kind)
}

func (s *desktopEnvService) kindEnrolledLocked(kind string) bool {
	if s == nil || s.devices == nil {
		return false
	}
	return s.devices[desktopEnvDeviceKind(kind)].enrolled()
}

func (s *desktopEnvService) kindAnyEnrolledLocked(kinds []string) bool {
	for _, kind := range kinds {
		if s.kindEnrolledLocked(kind) {
			return true
		}
	}
	return false
}

func (s *desktopEnvService) enrollmentStarted(kinds []string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kindAnyEnrolledLocked(kinds)
}

func (s *desktopEnvService) enrolledNodeID(kind string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dev := s.devices[desktopEnvDeviceKind(kind)]
	if dev == nil {
		return ""
	}
	return strings.TrimSpace(dev.state.Creds.NodeID)
}

// restoreEnrolledDevice writes a computer the hub already accepted and
// opens its tunnel. The enrollment code for it is gone.
func (s *desktopEnvService) restoreEnrolledDevice(ctx context.Context, kind string) error {
	if err := s.writeState(); err != nil {
		return err
	}
	return s.reconnectDevice(ctx, s.device(kind))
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
