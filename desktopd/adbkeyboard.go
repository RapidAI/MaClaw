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

// adbKeyboardHTTPClient fetches the pinned APK. It refuses a redirect off
// the official host: ADBKeyBoard is served by F-Droid, like the client.
var adbKeyboardHTTPClient = &http.Client{CheckRedirect: officialHostCheckRedirect}

// adbKeyboardHTTP is the GET used to fetch the pinned APK. Tests replace it.
var adbKeyboardHTTP = func(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return adbKeyboardHTTPClient.Do(req)
}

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
// ADBKeyboardHTTP field.
func (s *Service) adbKeyboardGet(ctx context.Context, rawURL string) (*http.Response, error) {
	get := adbKeyboardHTTP
	if s != nil && s.ADBKeyboardHTTP != nil {
		get = s.ADBKeyboardHTTP
	}
	return get(ctx, rawURL)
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
func (s *Service) adbKeyboardInstalled(ctx context.Context, adbPort int) (bool, error) {
	out, err := s.hostCommand(ctx, desktop.ADBKeyboardPackagePathADBArgs(adbPort)...)
	if err != nil {
		return false, err
	}
	return desktop.ParseAPKPackagePresent(out), nil
}

// adbKeyboardMakeCurrent enables ADBKeyBoard and makes it the current input
// method. The IME only receives a broadcast while it is current, so this is
// the gate of the whole text channel.
func (s *Service) adbKeyboardMakeCurrent(ctx context.Context, adbPort int) error {
	enabled, err := s.hostCommand(ctx, desktop.ADBKeyboardIMEEnableADBArgs(adbPort)...)
	if err != nil {
		return fmt.Errorf("%w: adbkeyboard ime enable: %w", ErrDocker, err)
	}
	if !adbKeyboardIMEOutputOK(enabled) {
		return fmt.Errorf("%w: adbkeyboard ime enable: %s", ErrDocker, clipHostOutput(enabled))
	}
	set, err := s.hostCommand(ctx, desktop.ADBKeyboardIMESetADBArgs(adbPort)...)
	if err != nil {
		return fmt.Errorf("%w: adbkeyboard ime set: %w", ErrDocker, err)
	}
	if !adbKeyboardIMEOutputOK(set) {
		return fmt.Errorf("%w: adbkeyboard ime set: %s", ErrDocker, clipHostOutput(set))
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
		!strings.Contains(lowered, "not installed")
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
		s.scheduleRedroidADBKeyboard(adbPort)
		return false, nil
	}
	if err := s.adbKeyboardMakeCurrent(ctx, adbPort); err != nil {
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
	s.adbKeyboardMu.Unlock()
}
