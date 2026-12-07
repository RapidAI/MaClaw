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

const (
	// browserDownloadTimeout is the GET of the pinned APK.
	browserDownloadTimeout = 10 * time.Minute
	// browserInstallTimeout covers the download and the adb install. It is
	// kept off the caller's boot deadline so a slow fetch cannot fail the
	// desktop open that triggered it.
	browserInstallTimeout = 15 * time.Minute
	// browserCacheName is the file name inside the cache directory.
	browserCacheName = "browser.apk"
)

// browserCacheMu serializes cache replace so two opens cannot install a
// half-written file or delete each other's verified cache.
var browserCacheMu sync.Mutex

// browserDigestOK is the install gate. Production compares against the
// pinned official digest, which F-Droid's own signed index lists as well. A
// mismatch refuses install and never calls adb install.
var browserDigestOK = func(sum string) bool {
	return strings.EqualFold(sum, desktop.BrowserAPKSHA256)
}

// browserPin is the pinned browser build.
func browserPin() pinnedAPK {
	return pinnedAPK{
		url:       desktop.BrowserAPKURL,
		digestOK:  browserDigestOK,
		maxBytes:  desktop.BrowserMaxAPKBytes,
		cacheName: browserCacheName,
		label:     "browser",
		timeout:   browserDownloadTimeout,
	}
}

// ensureRedroidBrowser makes the browser present on one booted redroid
// device. A package at or above the pinned versionCode is left alone.
// Otherwise the pinned APK is taken from a cache that still matches the
// digest, or fetched through the egress proxy, verified, and installed with
// `adb install -r`.
//
// The cache is the production path: a mainland host reaches f-droid.org
// only through the egress proxy and slowly, so the verified APK is placed
// in the cache directory instead of being pulled on every open.
//
// A failed download, digest, or install is returned to the caller, which
// logs it and moves on: the Android desktop must still open. A digest
// mismatch never installs.
func (s *Service) ensureRedroidBrowser(ctx context.Context, adbPort int) error {
	if s == nil {
		return fmt.Errorf("%w: desktop service is nil", ErrInvalid)
	}
	serial := desktop.RedroidADBSerial(adbPort)
	installed, code, err := s.browserInstalledVersion(ctx, adbPort)
	if err != nil {
		if ctx.Err() != nil {
			// The open was cancelled during the probe. Do not start a
			// download on a deadline that has already fired.
			return nil
		}
		log.Printf("[desktopd] redroid browser: %s version query failed, will try install: %v", serial, err)
	} else if installed && code >= desktop.BrowserVersionCode {
		return nil
	}
	// The probe honored ctx. Fetch and install must not share that deadline.
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), browserInstallTimeout)
	defer cancel()

	browserCacheMu.Lock()
	defer browserCacheMu.Unlock()
	apk, err := s.browserVerifiedAPK(workCtx)
	if err != nil {
		return err
	}
	// Hash again under the same lock. A swap between download and install
	// must not get a free pass.
	if ok, matchErr := browserFileMatches(apk); matchErr != nil || !ok {
		_ = os.Remove(apk)
		if matchErr == nil {
			matchErr = fmt.Errorf("digest mismatch")
		}
		return fmt.Errorf("refusing install: %w", matchErr)
	}
	install, err := desktop.BrowserInstallADBArgs(adbPort, apk)
	if err != nil {
		return err
	}
	out, err := s.hostCommand(workCtx, install...)
	if err != nil || !apkInstallOK(out) {
		if err == nil {
			err = fmt.Errorf("adb install: %s", clipHostOutput(out))
		}
		return fmt.Errorf("install browser on %s: %w", serial, err)
	}
	return nil
}

// browserInstalledVersion reports whether the browser package is on the
// device and at which versionCode.
func (s *Service) browserInstalledVersion(ctx context.Context, adbPort int) (bool, int, error) {
	out, err := s.hostCommand(ctx, desktop.BrowserPackageListADBArgs(adbPort)...)
	if err != nil {
		return false, 0, err
	}
	if !desktop.ParseAPKPackageListed(out, desktop.BrowserPackage) {
		return false, 0, nil
	}
	dump, err := s.hostCommand(ctx, desktop.BrowserVersionCodeADBArgs(adbPort)...)
	if err != nil {
		return true, 0, err
	}
	code, ok := desktop.ParseFDroidVersionCode(dump)
	if !ok {
		return true, 0, fmt.Errorf("versionCode missing from dumpsys")
	}
	return true, code, nil
}

// browserVerifiedAPK returns a local path whose bytes match the pinned
// SHA256. A cache hit is hashed again; a mismatch deletes the cache and
// re-downloads. A download that does not match is deleted and never
// installed.
func (s *Service) browserVerifiedAPK(ctx context.Context) (string, error) {
	cache, err := s.browserCachePath()
	if err != nil {
		return "", err
	}
	return browserPin().verified(ctx, cache, s.browserGet)
}

// browserGet is the GET of the pinned APK. Tests replace it through the
// BrowserHTTP field. Production goes through the egress proxy: the APK is
// fetched from f-droid.org, which a mainland host cannot reach directly.
func (s *Service) browserGet(ctx context.Context, rawURL string) (*http.Response, error) {
	if s != nil && s.BrowserHTTP != nil {
		return s.BrowserHTTP(ctx, rawURL)
	}
	return s.apkHTTPGet(ctx, rawURL)
}

func (s *Service) browserCachePath() (string, error) {
	dir := "data"
	if s != nil && strings.TrimSpace(s.BrowserCacheDir) != "" {
		dir = strings.TrimSpace(s.BrowserCacheDir)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", fmt.Errorf("browser cache dir: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(absDir, browserCacheName))
	if err != nil {
		return "", err
	}
	return path, nil
}

func browserFileMatches(path string) (bool, error) {
	return browserPin().fileMatches(path)
}
