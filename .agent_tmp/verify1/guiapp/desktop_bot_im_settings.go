package guiapp

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// BotIMSettings reads the cloud MBot's redacted IM binding state. Secret
// values are write-only: the Hub response contains presence flags instead.
func (a *App) BotIMSettings() (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/im-settings", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

// SetBotIMSettings patches allowlisted cloud MBot IM settings. Empty secret
// strings are preserved server-side, matching local password-box semantics.
func (a *App) SetBotIMSettings(patch map[string]interface{}) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	body := map[string]interface{}{"patch": patch}
	if err := a.desktopBotCall(context.Background(), http.MethodPut, "/api/v1/bots/im-settings", body, &out, 35*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) StartBotIMWeixinQRLogin() (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/im-settings/weixin/qr/start", map[string]interface{}{}, &out, 25*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) PollBotIMWeixinQRLogin(qrToken string) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	body := map[string]interface{}{"qrcode_token": qrToken}
	return a.pollBotIMQRStatus("/api/v1/bots/im-settings/weixin/qr/poll", body)
}

func (a *App) StartBotIMQQBotQRLogin() (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	if err := a.desktopBotCall(context.Background(), http.MethodPost, "/api/v1/bots/im-settings/qqbot/qr/start", map[string]interface{}{}, &out, 25*time.Second); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *App) PollBotIMQQBotQRLogin(qrToken string) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	body := map[string]interface{}{"qrcode_token": qrToken}
	return a.pollBotIMQRStatus("/api/v1/bots/im-settings/qqbot/qr/poll", body)
}

// botIMQRPollAttempts is how many times one QR status poll is tried when
// the request never got a usable answer from Hub.
const botIMQRPollAttempts = 3

// botIMQRPollRetryWait is the gap before the next attempt of the same poll.
// It is a var so a test does not have to wait for it.
var botIMQRPollRetryWait = time.Second

// botIMQRPollAttemptTimeout bounds one attempt. The cloud service long-polls
// the WeChat upstream for five seconds and Hub gives up on that service after
// fifteen, so twenty seconds covers a slow but alive answer and gives up on
// a hung one.
const botIMQRPollAttemptTimeout = 20 * time.Second

// botIMQRPollTimeout bounds the whole poll, retries included. A Hub that
// hangs must not hold the panel for three timeouts in a row.
const botIMQRPollTimeout = 70 * time.Second

// botIMQRPollStatusUnreachable is the status a poll reports when Hub could
// not be reached. It is not an error: the QR code is still good and the
// person is still holding it, so the panel keeps watching instead of
// dropping the scan.
const botIMQRPollStatusUnreachable = "unreachable"

// pollBotIMQRStatus polls one QR code status through Hub.
//
// A phone scan is a one-shot event: the phone shows its confirmation once
// and the person watches the panel for the result. A poll that gives up on
// the first network error therefore loses that scan for good — the panel
// keeps a QR code that will never bind and its "bind by QR code" button
// stays greyed out, so the person has no way to start over.
//
// So a failure that never reached Hub (a name that did not resolve, a
// refused connection, Hub's own timeout) is tried again, and a Hub that
// stays unreachable is reported as a status instead of an error: the code
// is still good and the poll can continue.
//
// A failure Hub decided on its own — a rejected code, a rejected patch —
// is final and is returned as an error.
func (a *App) pollBotIMQRStatus(path string, body map[string]interface{}) (map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var out map[string]interface{}
	var err error
	status := 0
	// One budget for the whole poll, retries included. A Hub that hangs
	// must not hold the panel for three timeouts in a row.
	ctx, cancel := context.WithTimeout(context.Background(), botIMQRPollTimeout)
	defer cancel()
	for attempt := 1; attempt <= botIMQRPollAttempts; attempt++ {
		// Start from an empty result. A failed attempt decodes the error
		// body into the same map, and a later success merges into whatever
		// the error left behind.
		out = nil
		callStatus, callErr := a.desktopBotExchange(ctx, http.MethodPost, path, body, &out, botIMQRPollAttemptTimeout, nil)
		if callErr == nil {
			return out, nil
		}
		status, err = callStatus, callErr
		if !botIMQRPollRetryable(status, callErr) {
			return nil, err
		}
		if attempt == botIMQRPollAttempts {
			break
		}
		if !botIMQRPollWait(ctx) {
			break
		}
	}
	// Hub stayed unreachable. The QR code is still good, so the panel keeps
	// polling instead of dropping the scan the phone already made.
	unreachable := map[string]interface{}{
		"status":    botIMQRPollStatusUnreachable,
		"retryable": true,
	}
	// Hub answered, it just could not reach the service that holds the QR
	// code. Its own words say more than the generic notice, so they travel
	// with the status.
	if status != 0 && err != nil {
		if reason := strings.TrimSpace(err.Error()); reason != "" {
			unreachable["message"] = reason
		}
	}
	return unreachable, nil
}

// botIMQRPollWait pauses before the next attempt, unless the poll's own
// budget is spent first.
func botIMQRPollWait(ctx context.Context) bool {
	timer := time.NewTimer(botIMQRPollRetryWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// botIMQRPollRetryable reports whether a failed poll may be tried again.
//
// A status of 0 means the request never got an answer: the name did not
// resolve, the connection was refused, or the attempt ran out of time.
// Nothing was decided, so the code is still good and the same question can
// be asked again.
//
// A server-side failure is the same kind of answer. Hub could not reach the
// service that holds the QR code, and it reports that as 502 whether the
// service was down, was restarting, or had lost the pending code — the srv
// answers an unknown code with a 400 of its own, which Hub folds into the
// same 502. None of those is a decision about the code, and the phone may
// already have scanned it, so the poll is repeated.
//
// Every other answer is a decision. Hub rejected the request itself (a bad
// token, a missing bot, a disabled channel), so a repeated poll would get
// the same answer: the code really is finished, and the person has to start
// over.
func botIMQRPollRetryable(status int, err error) bool {
	if err == nil {
		return false
	}
	if status == 0 {
		return true
	}
	return status >= http.StatusInternalServerError
}
