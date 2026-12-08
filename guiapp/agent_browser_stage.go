package guiapp

import (
	"errors"
	"hash/fnv"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/browser"
)

const agentBrowserStageEvent = "agent-browser-stage"

// agentBrowserStageIdleTick is how long the stage pump waits before it looks
// again when no browser session is open. The stage stays installed for the
// life of the app, so an idle pump must not spin.
const agentBrowserStageIdleTick = 500 * time.Millisecond

// agentBrowserStageHoldProbe is the shortest gap between two wake-ups while a
// session is open. The hold state (is the person driving the browser right
// now?) is read on every wake, so this bounds how long a takeover waits
// before the frame rate rises. It matches the old fixed tick.
const agentBrowserStageHoldProbe = 200 * time.Millisecond

// AgentBrowserStageView is the live page painted in the assistant preview.
type AgentBrowserStageView struct {
	Open             bool   `json:"open"`
	SessionID        string `json:"sessionId"`
	URL              string `json:"url"`
	Title            string `json:"title"`
	Frame            string `json:"frame"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	UserHold         bool   `json:"userHold"`
	AskReason        string `json:"askReason"`
	Host             string `json:"host"`
	Attention        bool   `json:"attention"`
	ConfirmItem      string `json:"confirmItem"`
	ConfirmShop      string `json:"confirmShop"`
	ConfirmAddress   string `json:"confirmAddress"`
	ConfirmAmount    string `json:"confirmAmount"`
	ConfirmDetail    string `json:"confirmDetail"`
	SecretMethod     string `json:"secretMethod"`
	SecretDigits     int    `json:"secretDigits"`
	SecretSubmission string `json:"secretSubmission"`
	Seq              int64  `json:"seq"`
}

type agentBrowserStage struct {
	mu               sync.Mutex
	app              *App
	open             bool
	dismissed        bool
	sessionID        string
	url              string
	title            string
	frame            string
	width            int
	height           int
	askReason        string
	host             string
	attention        bool
	confirmItem      string
	confirmShop      string
	confirmAddress   string
	confirmAmount    string
	confirmDetail    string
	secretMethod     string
	secretDigits     int
	secretSubmission string
	frameHash        uint64
	seq              int64
	pumping          bool
	stop             chan struct{}
}

var liveAgentBrowser agentBrowserStage

func (a *App) installAgentBrowserStage() {
	if a == nil {
		return
	}
	// Tests construct App and call startup. They must keep the headed launch
	// the suite already expects, and must not start a frame pump.
	if testing.Testing() {
		return
	}
	liveAgentBrowser.mu.Lock()
	liveAgentBrowser.app = a
	liveAgentBrowser.mu.Unlock()
	// The preview mirrors a normal Chrome window. Headless is not used: page
	// scripts can tell that process from a user's browser.
	browser.EnableGUIEmbed(true)
	browser.SetBrowserStageNotifier(liveAgentBrowser.note)
	log.Printf("[browser] preview stage on; managed browser is a normal window mirrored in the assistant preview")
}

func (st *agentBrowserStage) note(n browser.BrowserStageNotice) {
	st.mu.Lock()
	if n.Kind == "confirm_clear" || n.Kind == "secret_clear" {
		if n.Kind == "confirm_clear" {
			if st.askReason == "confirm" {
				st.askReason = ""
			}
			st.clearConfirmLocked()
		} else {
			if st.askReason == "secret_card" {
				st.askReason = ""
			}
			st.clearSecretLocked()
		}
		st.mu.Unlock()
		st.emit(false)
		return
	}
	st.dismissed = false
	st.open = true
	if id := strings.TrimSpace(n.SessionID); id != "" {
		st.sessionID = id
	}
	if url := strings.TrimSpace(n.URL); url != "" {
		st.url = url
	}
	if title := strings.TrimSpace(n.Title); title != "" {
		st.title = title
	}
	if host := strings.TrimSpace(n.Host); host != "" {
		st.host = host
	}
	switch n.Kind {
	case "session":
		st.askReason = ""
		st.attention = false
		st.clearConfirmLocked()
		st.clearSecretLocked()
	case "confirm":
		st.askReason = "confirm"
		st.attention = false
		st.confirmItem = strings.TrimSpace(n.Item)
		st.confirmShop = strings.TrimSpace(n.Shop)
		st.confirmAddress = strings.TrimSpace(n.Address)
		st.confirmAmount = strings.TrimSpace(n.Amount)
		st.confirmDetail = strings.TrimSpace(n.Detail)
		st.clearSecretLocked()
	case "secret":
		st.askReason = "secret_card"
		st.attention = false
		st.secretMethod = strings.TrimSpace(n.SecretMethod)
		st.secretDigits = n.SecretDigits
		st.secretSubmission = strings.TrimSpace(n.SecretSubmission)
		st.clearConfirmLocked()
	default:
		if reason := strings.TrimSpace(n.Reason); reason != "" {
			st.askReason = reason
		}
		if n.Hold || n.Kind == "attention" {
			st.attention = true
			st.clearConfirmLocked()
			st.clearSecretLocked()
		}
	}
	st.mu.Unlock()
	st.ensurePump()
	st.emit(false)
}

func (st *agentBrowserStage) clearConfirmLocked() {
	st.confirmItem = ""
	st.confirmShop = ""
	st.confirmAddress = ""
	st.confirmAmount = ""
	st.confirmDetail = ""
}

func (st *agentBrowserStage) clearSecretLocked() {
	st.secretMethod = ""
	st.secretDigits = 0
	st.secretSubmission = ""
}

func (st *agentBrowserStage) setHold(hold bool) {
	st.mu.Lock()
	st.open = st.open || hold
	if !hold {
		st.askReason = ""
		st.attention = false
	}
	st.mu.Unlock()
}

func (st *agentBrowserStage) clearConfirm() {
	st.mu.Lock()
	if st.askReason == "confirm" {
		st.askReason = ""
	}
	st.clearConfirmLocked()
	st.mu.Unlock()
}

func (st *agentBrowserStage) dismiss() {
	st.mu.Lock()
	st.open = false
	st.dismissed = true
	st.attention = false
	st.clearConfirmLocked()
	st.clearSecretLocked()
	st.mu.Unlock()
	// Hiding a card cancels it. A plain takeover is handed back. A secret
	// still being typed, and any hold that starts while the cards close,
	// stay up.
	browser.DismissBrowserPreview()
	st.emit(false)
}

func (st *agentBrowserStage) snapshot(includeFrame bool) AgentBrowserStageView {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.seq++
	view := AgentBrowserStageView{
		Open:             st.open && !st.dismissed,
		SessionID:        st.sessionID,
		URL:              st.url,
		Title:            st.title,
		Width:            st.width,
		Height:           st.height,
		AskReason:        st.askReason,
		Host:             st.host,
		Attention:        st.attention,
		ConfirmItem:      st.confirmItem,
		ConfirmShop:      st.confirmShop,
		ConfirmAddress:   st.confirmAddress,
		ConfirmAmount:    st.confirmAmount,
		ConfirmDetail:    st.confirmDetail,
		SecretMethod:     st.secretMethod,
		SecretDigits:     st.secretDigits,
		SecretSubmission: st.secretSubmission,
		Seq:              st.seq,
	}
	held, _ := browser.UserHoldsBrowser()
	view.UserHold = held
	if includeFrame {
		view.Frame = st.frame
	}
	return view
}

func (st *agentBrowserStage) emit(includeFrame bool) {
	st.mu.Lock()
	app := st.app
	st.mu.Unlock()
	if app == nil {
		return
	}
	app.emitEvent(agentBrowserStageEvent, st.snapshot(includeFrame))
}

func (st *agentBrowserStage) ensurePump() {
	if testing.Testing() {
		return
	}
	st.mu.Lock()
	if st.pumping {
		st.mu.Unlock()
		return
	}
	st.pumping = true
	stop := make(chan struct{})
	st.stop = stop
	st.mu.Unlock()
	go st.loop(stop)
}

func (st *agentBrowserStage) loop(stop <-chan struct{}) {
	// The tick drives a JPEG grab, so it is the expensive part. A fixed
	// 200ms ticker woke the loop several times per useful frame — the emit
	// gate below allows one frame every 700ms (220ms while the user holds
	// the browser) — and every extra wake took the lock only to discover it
	// had nothing to do. The timer below is armed for the time the next
	// frame is actually due, so a wake always has work behind it.
	timer := time.NewTimer(0)
	defer timer.Stop()
	var lastEmit time.Time
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
			st.mu.Lock()
			if st.dismissed || !st.open || st.sessionID == "" {
				st.mu.Unlock()
				// Nothing to watch. Re-check later rather than spinning.
				timer.Reset(agentBrowserStageIdleTick)
				continue
			}
			sessionID := st.sessionID
			st.mu.Unlock()
			held, _ := browser.UserHoldsBrowser()
			interval := 700 * time.Millisecond
			if held {
				interval = 220 * time.Millisecond
			}
			if !lastEmit.IsZero() {
				// Arm for the next frame, but not past the point where a
				// change in who holds the browser could raise the frame
				// rate: the hold state is read on every wake, so a user
				// taking over must not wait out the whole idle interval.
				wait := interval - time.Since(lastEmit)
				if wait > agentBrowserStageHoldProbe {
					wait = agentBrowserStageHoldProbe
				}
				if wait > 0 {
					timer.Reset(wait)
					continue
				}
			}
			frame, w, h, url, title, err := grabAgentBrowserFrame(sessionID)
			if err != nil {
				timer.Reset(interval)
				continue
			}
			sum := hashFrame(frame)
			st.mu.Lock()
			if url != "" {
				st.url = url
			}
			if title != "" {
				st.title = title
			}
			changed := frame != "" && sum != st.frameHash
			if changed {
				st.frame = frame
				st.frameHash = sum
				if w > 0 {
					st.width = w
				}
				if h > 0 {
					st.height = h
				}
			}
			st.mu.Unlock()
			lastEmit = time.Now()
			st.emit(changed)
			// The next frame is due one interval from now.
			timer.Reset(interval)
		}
	}
}

func grabAgentBrowserFrame(sessionID string) (string, int, int, string, string, error) {
	sess, err := browser.GetAgentSession(sessionID)
	if err != nil {
		return "", 0, 0, "", "", err
	}
	state := sess.State()
	frame, w, h, err := sess.ViewportJPEG(55)
	if err != nil {
		return "", 0, 0, state.CurrentURL, state.CurrentTitle, err
	}
	return frame, w, h, state.CurrentURL, state.CurrentTitle, nil
}

func hashFrame(frame string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(frame))
	return h.Sum64()
}

// AgentBrowserState returns the current preview, including the latest frame.
func (a *App) AgentBrowserState() AgentBrowserStageView {
	return liveAgentBrowser.snapshot(true)
}

// AgentBrowserSetControl gives the preview to the person or hands it back.
// While they hold it, mutating browser actions wait.
func (a *App) AgentBrowserSetControl(hold bool) error {
	reason := ""
	if hold {
		reason = "preview"
	}
	browser.SetUserHoldsBrowser(hold, reason)
	liveAgentBrowser.setHold(hold)
	liveAgentBrowser.emit(false)
	return nil
}

// AgentBrowserConfirm records the payment card. True stores the amount the
// card showed. False cancels the purchase. Neither click pays.
func (a *App) AgentBrowserConfirm(approve bool) error {
	err := browser.ResolveCheckoutCard(approve)
	liveAgentBrowser.clearConfirm()
	liveAgentBrowser.emit(false)
	return err
}

// AgentBrowserSubmitSecret records the secret card. approve false cancels.
// An unacceptable value leaves the card open and does not keep the secret.
// A successful submit leaves the card up until the host finishes filling:
// the hold is still on, and clearing the card early would make the page
// interactive while the secret is being typed. The secret is not written
// to the preview state.
func (a *App) AgentBrowserSubmitSecret(secret string, approve bool) error {
	err := browser.ResolveSecretCard(secret, approve)
	if err != nil {
		return err
	}
	if approve {
		return nil
	}
	liveAgentBrowser.clearSecret()
	liveAgentBrowser.emit(false)
	return nil
}

func (st *agentBrowserStage) clearSecret() {
	st.mu.Lock()
	if st.askReason == "secret_card" {
		st.askReason = ""
	}
	st.clearSecretLocked()
	st.mu.Unlock()
}

// AgentBrowserFinish ends a takeover. Done means the person finished the
// step. False means they cancelled it.
func (a *App) AgentBrowserFinish(done bool) error {
	if done {
		browser.SetUserHoldsBrowser(false, "")
	} else {
		browser.CancelUserHold()
	}
	liveAgentBrowser.setHold(false)
	liveAgentBrowser.emit(false)
	return nil
}

// AgentBrowserInput applies one pointer or key event from the preview.
func (a *App) AgentBrowserInput(payload string) error {
	in, err := browser.ParseViewportInput(payload)
	if err != nil {
		return err
	}
	liveAgentBrowser.mu.Lock()
	sessionID := liveAgentBrowser.sessionID
	liveAgentBrowser.mu.Unlock()
	if strings.TrimSpace(sessionID) == "" {
		return errAgentBrowserNoSession
	}
	sess, err := browser.GetAgentSession(sessionID)
	if err != nil {
		return err
	}
	return sess.ApplyViewportInput(in)
}

// AgentBrowserClose hides the preview. The browser keeps running. The next
// session or a login/captcha notice opens it again. A hold is released so
// the agent is not left waiting.
func (a *App) AgentBrowserClose() {
	liveAgentBrowser.dismiss()
}

var errAgentBrowserNoSession = errors.New("browser preview has no session")
