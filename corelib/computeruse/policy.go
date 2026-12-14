package computeruse

import (
	"fmt"
	"strings"
	"unicode"
)

// blockedWindowPhrases are OS security surfaces that must never be automated.
// App login dialogs ("登录 - 微信"), settings pages ("隐私设置"), and document
// titles are ordinary Computer Use targets and are intentionally not listed.
var blockedWindowPhrases = []string{
	"user account control",
	"用户账户控制",
	"用户帐户控制",
	"windows security",
	"windows 安全中心",
	"windows 安全",
	"security and maintenance",
	"安全和维护",
	"lock screen",
	"锁屏",
	"锁定屏幕",
	"凭据管理器",
	"credential manager",
	"windows 凭据",
	"screen recording",
}

// Policy gates computer actions.
type Policy struct {
	TargetApps      []string
	allowPixelClick bool
	Paused          bool
	Stopped         bool // hard stop; requires Reset/new session to continue
	MaxSteps        int
	stepCount       int
	// inputDenied is set when the desktop refused the input channel
	// (privilege isolation). It is not Stopped: the person did not press
	// stop. A later computer_done still has to pass the acceptance audit.
	// That completion does not clear the latch; the next task does.
	inputDenied bool
	// ApprovedApps is the per-app consent list. An app key (see
	// AppKeyFromTitle) is approved when it is listed here.
	ApprovedApps []string
	// RequireAppApproval turns the consent list into a gate: an action on
	// an app nobody approved is refused. The TargetApps allowlist counts as
	// an approval, because the person wrote that list down by hand.
	RequireAppApproval bool
}

// NewPolicy builds a policy from config.
func NewPolicy(cfg Config) *Policy {
	return &Policy{
		TargetApps:      append([]string(nil), cfg.TargetApps...),
		allowPixelClick: cfg.AllowPixelClick,
		MaxSteps:        cfg.MaxSteps,
	}
}

// Pause freezes further interact actions.
func (p *Policy) Pause() {
	if p != nil {
		p.Paused = true
	}
}

// Resume clears the pause flag (no-op if Stopped).
func (p *Policy) Resume() error {
	if p == nil {
		return nil
	}
	if p.Stopped {
		return fmt.Errorf("computer use session was stopped; start a new task to continue")
	}
	p.Paused = false
	return nil
}

// Stop permanently blocks interact until Reset.
func (p *Policy) Stop() {
	if p != nil {
		p.Stopped = true
		p.Paused = true
	}
}

// Reset clears pause/stop and the input-denial latch, and optionally the step counter.
func (p *Policy) Reset(resetSteps bool) {
	if p == nil {
		return
	}
	p.Paused = false
	p.Stopped = false
	p.inputDenied = false
	if resetSteps {
		p.stepCount = 0
	}
}

// NoteInputDenied latches a desktop that refused injection. Later tools
// stop without spending another step. Reset clears it.
func (p *Policy) NoteInputDenied() {
	if p != nil {
		p.inputDenied = true
	}
}

// ClearInputDenied drops the latch without touching pause, stop, or steps.
// A new task on the same session can inject again.
func (p *Policy) ClearInputDenied() {
	if p != nil {
		p.inputDenied = false
	}
}

// ResetSteps zeroes the step counter for a new attempt on a reused session.
// Pause, stop, and the input latch stay. Reset(true) would also unpause.
func (p *Policy) ResetSteps() {
	if p != nil {
		p.stepCount = 0
	}
}

// InputDenied reports the injection latch.
func (p *Policy) InputDenied() bool {
	return p != nil && p.inputDenied
}

// StepsExhausted reports that BeginStep already passed MaxSteps.
// It does not increment the counter.
func (p *Policy) StepsExhausted() (max int, exhausted bool) {
	if p == nil || p.MaxSteps <= 0 {
		return 0, false
	}
	return p.MaxSteps, p.stepCount > p.MaxSteps
}

// IsPaused reports soft pause.
func (p *Policy) IsPaused() bool {
	return p != nil && p.Paused && !p.Stopped
}

// IsStopped reports hard stop.
func (p *Policy) IsStopped() bool {
	return p != nil && p.Stopped
}

// BeginStep increments the step counter and enforces MaxSteps / pause / stop.
func (p *Policy) BeginStep() error {
	if p == nil {
		return nil
	}
	if p.Stopped {
		return fmt.Errorf("computer use session is stopped")
	}
	if p.Paused {
		return fmt.Errorf("computer use session is paused")
	}
	p.stepCount++
	if p.MaxSteps > 0 && p.stepCount > p.MaxSteps {
		return fmt.Errorf("computer use max steps exceeded (%d)", p.MaxSteps)
	}
	return nil
}

// StepCount returns actions counted so far.
func (p *Policy) StepCount() int {
	if p == nil {
		return 0
	}
	return p.stepCount
}

// AllowClickAt checks whether a click at (x,y) with optional window title is allowed.
// windowTitle may be empty when unknown.
func (p *Policy) AllowClickAt(x, y int, windowTitle string) error {
	if p == nil {
		return nil
	}
	if p.Stopped {
		return fmt.Errorf("computer use session is stopped")
	}
	if p.Paused {
		return fmt.Errorf("computer use session is paused")
	}
	if titleBlocked(windowTitle) {
		return fmt.Errorf("refusing to interact with system/security UI: %q", windowTitle)
	}
	if len(p.TargetApps) > 0 && windowTitle != "" && !titleMatchesAny(windowTitle, p.TargetApps) {
		return fmt.Errorf("window %q is outside approved target apps %v", windowTitle, p.TargetApps)
	}
	// Per-app consent. It is a gate of its own: the target-app allowlist
	// and the approval list both have to pass. An unknown window title
	// fails closed, because a window nobody can name is a window nobody
	// approved.
	if p.RequireAppApproval {
		if strings.TrimSpace(windowTitle) == "" {
			return fmt.Errorf("computer use needs an approved app, and this window has no readable title; approve the app in Settings → Computer Use")
		}
		if !p.appApprovedForWindow(windowTitle) {
			return fmt.Errorf("app %q is not approved for computer use; ask the person to approve it in Settings → Computer Use", AppKeyFromTitle(windowTitle))
		}
	}
	_ = x
	_ = y
	return nil
}

// SetApprovedApps sets the per-app consent list and whether it is required.
func (p *Policy) SetApprovedApps(apps []string, required bool) {
	if p == nil {
		return
	}
	p.ApprovedApps = append([]string(nil), apps...)
	p.RequireAppApproval = required
}

// AppApproved reports whether an app key is on the consent list.
func (p *Policy) AppApproved(key string) bool {
	if p == nil {
		return false
	}
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return false
	}
	for _, app := range p.ApprovedApps {
		if strings.ToLower(strings.TrimSpace(app)) == key {
			return true
		}
	}
	return false
}

// appApprovedForWindow reports whether any candidate key of the window
// title is approved. A title names the app on either side of the " - "
// separator, so one approval has to cover both readings.
func (p *Policy) appApprovedForWindow(title string) bool {
	for _, key := range AppKeysFromTitle(title) {
		if p.AppApproved(key) {
			return true
		}
	}
	return false
}

// TitleAllowed reports whether a window title passes the TargetApps
// allowlist. An empty allowlist allows every non-blocked title.
func (p *Policy) TitleAllowed(title string) bool {
	if p == nil || len(p.TargetApps) == 0 {
		return true
	}
	return titleMatchesAny(title, p.TargetApps)
}

// SetAllowPixelClick updates whether raw x,y clicks are permitted.
func (p *Policy) SetAllowPixelClick(allow bool) {
	if p != nil {
		p.allowPixelClick = allow
	}
}

// AllowPixelClick reports whether raw x,y clicks are permitted.
func (p *Policy) AllowPixelClick() bool {
	if p == nil {
		return false
	}
	return p.allowPixelClick
}

// TitleBlocked reports an OS security surface that must not be automated.
func TitleBlocked(title string) bool {
	return titleBlocked(title)
}

func titleBlocked(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" {
		return false
	}
	for _, h := range blockedWindowPhrases {
		if strings.Contains(t, h) {
			return true
		}
	}
	// "uac" as a raw substring also matches unrelated titles such as "guacamole".
	return hasASCIIToken(t, "uac")
}

func hasASCIIToken(text, token string) bool {
	for _, part := range strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if part == token {
			return true
		}
	}
	return false
}

func titleMatchesAny(title string, patterns []string) bool {
	t := strings.ToLower(title)
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(t, strings.ToLower(p)) {
			return true
		}
	}
	return false
}
