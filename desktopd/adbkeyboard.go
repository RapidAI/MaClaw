package desktopd

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// ADBKeyBoard is the input method that carries text `adb shell input text`
// cannot: CJK, and every character the device shell would refuse to parse.
// The APK is not baked into the redroid image. desktopd installs this pinned
// build over adb after boot and makes it the current input method, so a
// broadcast reaches it and the device's own on-screen keyboard stops
// covering the picture the desktop viewer is looking at.
const (
	// adbKeyboardDownloadTimeout is the GET of the pinned APK.
	adbKeyboardDownloadTimeout = 2 * time.Minute
	// adbKeyboardInstallTimeout covers the download and the adb install.
	// It is kept off the caller's boot deadline so a slow fetch cannot
	// fail the desktop open that triggered it.
	adbKeyboardInstallTimeout = 3 * time.Minute
	// adbKeyboardCacheName is the file name inside the cache directory.
	adbKeyboardCacheName = "ADBKeyboard.apk"
)

// adbKeyboardCacheMu serializes cache replace so two opens cannot install a
// half-written file or delete each other's verified cache.
var adbKeyboardCacheMu sync.Mutex

// adbKeyboardReadyTTL is how long the "the IME is the current input method"
// answer is trusted. A bot's adb port is derived from its key, so a
// recreated container comes up under the same port with a fresh system and
// no IME. The answer cannot be kept forever.
const adbKeyboardReadyTTL = time.Minute

// adbKeyboardAbsentTTL is how long the "the IME package is not on this
// device" answer is trusted. The install that follows runs in the
// background and takes minutes; re-probing the device on every keystroke
// would cost a round trip per character for an answer that cannot have
// changed. It is shorter than the install takes on purpose: a failed
// install must be retried soon, not in half an hour.
const adbKeyboardAbsentTTL = 2 * time.Minute

// adbKeyboardIMEAttempts is how many times the `ime enable` and `ime set`
// commands are tried. The package manager registers a freshly installed
// input method a moment after the install lands, and until the system
// rescanned its list the device answers "Unknown input method".
const adbKeyboardIMEAttempts = 6

// adbKeyboardIMERetryGap is the pause between those tries. It is a var so
// a test can shrink it.
var adbKeyboardIMERetryGap = 1500 * time.Millisecond

// adbKeyboardDigestOK is the install gate. Production compares against the
// pinned official digest, which F-Droid's own signed index lists as well. A
// mismatch refuses install and never calls adb install.
var adbKeyboardDigestOK = func(sum string) bool {
	return strings.EqualFold(sum, desktop.ADBKeyboardAPKSHA256)
}

// adbKeyboardPin is the pinned ADBKeyBoard IME.
func adbKeyboardPin() pinnedAPK {
	return pinnedAPK{
		url:       desktop.ADBKeyboardAPKURL,
		digestOK:  adbKeyboardDigestOK,
		maxBytes:  desktop.ADBKeyboardMaxAPKBytes,
		cacheName: adbKeyboardCacheName,
		label:     "ADBKeyBoard IME",
		timeout:   adbKeyboardDownloadTimeout,
	}
}

// ensureRedroidADBKeyboard makes ADBKeyBoard present and the current input
// method on one booted redroid device. An installed package is not
// downloaded again. Otherwise the pinned APK is fetched (or taken from a
// cache that still matches the digest), verified, and installed with
// `adb install -r`.
//
// The IME is then enabled and made current: the broadcast that carries text
// only reaches an input method that is the current one. The result is read
// back from the device's own setting, because a zero exit code alone does
// not prove the device switched.
//
// A failed download, digest, or install is returned to the caller, which logs
// it and moves on: the Android desktop must still open. A digest mismatch
// never installs.
func (s *Service) ensureRedroidADBKeyboard(ctx context.Context, adbPort int) error {
	if s == nil {
		return fmt.Errorf("%w: desktop service is nil", ErrInvalid)
	}
	serial := desktop.RedroidADBSerial(adbPort)
	installed, err := s.adbKeyboardInstalled(ctx, adbPort)
	if err != nil {
		if ctx.Err() != nil {
			// The open was cancelled during the probe. Do not start a
			// download on a deadline that has already fired.
			return nil
		}
		log.Printf("[desktopd] redroid adbkeyboard: %s package query failed, will try install: %v", serial, err)
	} else if installed {
		return s.adbKeyboardMakeCurrent(ctx, adbPort)
	}
	// The probe honored ctx. Fetch and install must not share that deadline:
	// a slow official APK fetch must not fail the desktop the caller already
	// returned.
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), adbKeyboardInstallTimeout)
	defer cancel()

	adbKeyboardCacheMu.Lock()
	defer adbKeyboardCacheMu.Unlock()
	apk, err := s.adbKeyboardVerifiedAPK(workCtx)
	if err != nil {
		return err
	}
	// Hash again under the same lock. A swap between download and install
	// must not get a free pass.
	if ok, matchErr := adbKeyboardFileMatches(apk); matchErr != nil || !ok {
		_ = os.Remove(apk)
		if matchErr == nil {
			matchErr = fmt.Errorf("digest mismatch")
		}
		return fmt.Errorf("refusing install: %w", matchErr)
	}
	install, err := desktop.ADBKeyboardInstallADBArgs(adbPort, apk)
	if err != nil {
		return err
	}
	out, err := s.hostCommand(workCtx, install...)
	if err != nil || !apkInstallOK(out) {
		if err == nil {
			err = fmt.Errorf("adb install: %s", clipHostOutput(out))
		}
		return fmt.Errorf("install ADBKeyBoard on %s: %w", serial, err)
	}
	return s.adbKeyboardMakeCurrent(workCtx, adbPort)
}

// adbKeyboardVerifiedAPK returns a local path whose bytes match the pinned
// SHA256. A cache hit is hashed again; a mismatch deletes the cache and
// re-downloads. A download that does not match is deleted and never
// installed.
func (s *Service) adbKeyboardVerifiedAPK(ctx context.Context) (string, error) {
	cache, err := s.adbKeyboardCachePath()
	if err != nil {
		return "", err
	}
	return adbKeyboardPin().verified(ctx, cache, s.adbKeyboardGet)
}

// adbKeyboardGet is the GET of the pinned APK. Tests replace it through the
// ADBKeyboardHTTP field. Production goes through the egress proxy: the APK
// is fetched from f-droid.org, which a mainland host cannot reach directly.
func (s *Service) adbKeyboardGet(ctx context.Context, rawURL string) (*http.Response, error) {
	if s != nil && s.ADBKeyboardHTTP != nil {
		return s.ADBKeyboardHTTP(ctx, rawURL)
	}
	return s.apkHTTPGet(ctx, rawURL)
}

func (s *Service) adbKeyboardCachePath() (string, error) {
	dir := "data"
	if s != nil && strings.TrimSpace(s.ADBKeyboardCacheDir) != "" {
		dir = strings.TrimSpace(s.ADBKeyboardCacheDir)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", fmt.Errorf("adbkeyboard cache dir: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(absDir, adbKeyboardCacheName))
	if err != nil {
		return "", err
	}
	return path, nil
}

func adbKeyboardFileMatches(path string) (bool, error) {
	return adbKeyboardPin().fileMatches(path)
}

// adbKeyboardInstalled reports whether the ADBKeyBoard package is present on
// the device.
//
// The probe is `pm list packages`, not `pm path`: `pm path` exits
// non-zero when the package is absent and the adb client reports that as a
// failed command, so the answer was "the device did not answer" instead of
// "the package is missing" — and the install that follows never started.
func (s *Service) adbKeyboardInstalled(ctx context.Context, adbPort int) (bool, error) {
	out, err := s.hostCommand(ctx, desktop.ADBKeyboardPackageListADBArgs(adbPort)...)
	if err != nil {
		return false, err
	}
	return desktop.ParseAPKPackageListed(out, desktop.ADBKeyboardPackage), nil
}

// adbKeyboardMakeCurrent enables ADBKeyBoard and makes it the current input
// method. The IME only receives a broadcast while it is current, so this is
// the gate of the whole text channel.
//
// The commands are retried: the package manager registers a freshly
// installed input method a moment after the install lands, and until the
// system rescanned its list `ime enable` answers "Unknown input method".
// The install path can afford to wait for that; the keystroke path cannot,
// so it asks for fewer attempts.
func (s *Service) adbKeyboardMakeCurrent(ctx context.Context, adbPort int) error {
	return s.adbKeyboardMakeCurrentWith(ctx, adbPort, adbKeyboardIMEAttempts)
}

// adbKeyboardMakeCurrentWith is adbKeyboardMakeCurrent with an attempt
// budget. One attempt is enough when the IME is installed and merely not
// current; the install path waits for the registration.
func (s *Service) adbKeyboardMakeCurrentWith(ctx context.Context, adbPort int, attempts int) error {
	if attempts < 1 {
		attempts = 1
	}
	if err := s.adbKeyboardIMECommand(ctx, adbPort, "enable", attempts, desktop.ADBKeyboardIMEEnableADBArgs); err != nil {
		return err
	}
	if err := s.adbKeyboardIMECommand(ctx, adbPort, "set", attempts, desktop.ADBKeyboardIMESetADBArgs); err != nil {
		return err
	}
	current, err := s.adbKeyboardIMECurrent(ctx, adbPort)
	if err != nil {
		return err
	}
	if !current {
		return fmt.Errorf("%w: adbkeyboard is not the current input method", ErrDocker)
	}
	s.markADBKeyboardReady(adbPort)
	return nil
}

// adbKeyboardIMECommand runs one `ime` command until it is accepted.
//
// Only the registration lag is worth another try: the package manager
// registers a freshly installed input method a moment after the install
// lands, and until the system rescanned its list the device answers
// "Unknown input method". A device that is offline, or a command the
// system refused for any other reason, is not going to change, so those
// fail at once instead of waiting out the whole budget.
func (s *Service) adbKeyboardIMECommand(ctx context.Context, adbPort int, action string, attempts int, args func(int) []string) error {
	var last error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(adbKeyboardIMERetryGap):
			}
		}
		out, err := s.hostCommand(ctx, args(adbPort)...)
		if err == nil && adbKeyboardIMEOutputOK(out) {
			return nil
		}
		if err != nil {
			last = err
		} else {
			last = fmt.Errorf("%w: %s", ErrDocker, clipHostOutput(out))
		}
		if !adbKeyboardIMERegistrationPending(out, last) {
			break
		}
	}
	return fmt.Errorf("%w: adbkeyboard ime %s: %w", ErrDocker, action, last)
}

// adbKeyboardIMERegistrationPending reports whether the device said it does
// not know the input method yet.
//
// The wording differs between Android builds ("Unknown input method",
// "cannot be enabled"), so the test looks for the input method and a
// refusal together. A transport failure never mentions the input method
// and is not retried: an offline device will not answer the next try.
func adbKeyboardIMERegistrationPending(out string, err error) bool {
	text := strings.ToLower(out)
	if err != nil {
		text += " " + strings.ToLower(err.Error())
	}
	if !strings.Contains(text, "input method") {
		return false
	}
	for _, marker := range []string{"unknown input method", "cannot be enabled", "not found", "does not exist"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// adbKeyboardIMECurrent reports whether ADBKeyBoard is the device's current
// input method.
func (s *Service) adbKeyboardIMECurrent(ctx context.Context, adbPort int) (bool, error) {
	out, err := s.hostCommand(ctx, desktop.ADBKeyboardCurrentIMEADBArgs(adbPort)...)
	if err != nil {
		return false, err
	}
	return strings.Contains(out, desktop.ADBKeyboardPackage), nil
}

// adbKeyboardIMEOutputOK rejects an `ime` command that printed a refusal.
// The command can exit zero and still have said no.
func adbKeyboardIMEOutputOK(out string) bool {
	lowered := strings.ToLower(out)
	return !strings.Contains(lowered, "error") &&
		!strings.Contains(lowered, "exception") &&
		!strings.Contains(lowered, "not installed") &&
		// The system does not know the method yet: the package manager
		// registers a freshly installed input method a moment after the
		// install lands. The wording differs between Android builds.
		!strings.Contains(lowered, "unknown input method") &&
		!strings.Contains(lowered, "cannot be enabled")
}

// adbKeyboardTextReady reports whether the IME channel can carry text right
// now. A port whose IME was confirmed current a moment ago is ready without
// another probe. An older answer is re-read with one cheap command, because
// a container can be recreated under the same adb port and the IME goes
// with it.
//
// A package that is not installed starts the background install and reports
// not ready, so a download never sits on the keystroke path. An installed
// package is enabled and made current right away.
func (s *Service) adbKeyboardTextReady(ctx context.Context, adbPort int) (bool, error) {
	if s.adbKeyboardIsReady(adbPort) {
		return true, nil
	}
	// The package is missing and the background install has not finished
	// yet. That answer is cached: the keystroke path must not probe the
	// device for every character while it waits for a download.
	if s.adbKeyboardIsAbsent(adbPort) {
		return false, nil
	}
	// One cheap read says whether the device still runs the IME.
	if current, err := s.adbKeyboardIMECurrent(ctx, adbPort); err == nil && current {
		s.markADBKeyboardReady(adbPort)
		return true, nil
	}
	installed, err := s.adbKeyboardInstalled(ctx, adbPort)
	if err != nil {
		return false, err
	}
	if !installed {
		s.markADBKeyboardAbsent(adbPort)
		s.scheduleRedroidADBKeyboard(adbPort)
		return false, nil
	}
	// The package is there but the device does not run it yet. One
	// attempt: the keystroke path must not wait for the system to
	// register a freshly installed input method.
	if err := s.adbKeyboardMakeCurrentWith(ctx, adbPort, 1); err != nil {
		return false, err
	}
	return true, nil
}

// adbKeyboardIsReady reports whether the IME was confirmed to be the current
// input method on this port recently enough to trust.
func (s *Service) adbKeyboardIsReady(adbPort int) bool {
	if s == nil {
		return false
	}
	s.adbKeyboardMu.Lock()
	defer s.adbKeyboardMu.Unlock()
	seen, ok := s.adbKeyboardReady[adbPort]
	return ok && time.Since(seen) < adbKeyboardReadyTTL
}

func (s *Service) markADBKeyboardReady(adbPort int) {
	if s == nil {
		return
	}
	s.adbKeyboardMu.Lock()
	if s.adbKeyboardReady == nil {
		s.adbKeyboardReady = map[int]time.Time{}
	}
	s.adbKeyboardReady[adbPort] = time.Now()
	// The IME is here now: the "missing" answer is stale.
	delete(s.adbKeyboardAbsent, adbPort)
	s.adbKeyboardMu.Unlock()
}

// adbKeyboardIsAbsent reports whether the IME package was recently found
// missing on this port.
func (s *Service) adbKeyboardIsAbsent(adbPort int) bool {
	if s == nil {
		return false
	}
	s.adbKeyboardMu.Lock()
	defer s.adbKeyboardMu.Unlock()
	seen, ok := s.adbKeyboardAbsent[adbPort]
	return ok && time.Since(seen) < adbKeyboardAbsentTTL
}

// markADBKeyboardAbsent records that the IME package is missing on this
// port, so the keystroke path stops probing for it.
func (s *Service) markADBKeyboardAbsent(adbPort int) {
	if s == nil {
		return
	}
	s.adbKeyboardMu.Lock()
	if s.adbKeyboardAbsent == nil {
		s.adbKeyboardAbsent = map[int]time.Time{}
	}
	s.adbKeyboardAbsent[adbPort] = time.Now()
	s.adbKeyboardMu.Unlock()
}
