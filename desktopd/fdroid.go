package desktopd

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	fdroidDownloadTimeout = 2 * time.Minute
	// adb install of the ~12 MiB client. Kept off the caller's boot deadline
	// so a slow install cannot fail the desktop open that triggered it.
	fdroidInstallTimeout = 3 * time.Minute
	// Official APK is about 12 MiB. 32 MiB leaves headroom and still rejects
	// a truncated or swapped multi-hundred-megabyte payload.
	fdroidMaxAPKBytes = 32 << 20
	fdroidCacheName   = "F-Droid.apk"
)

// fdroidCacheMu serializes cache replace so two opens cannot install a
// half-written file or delete each other's verified cache.
var fdroidCacheMu sync.Mutex

// fdroidHTTP is the GET used to fetch the pinned APK. Tests replace it.
// Production uses http.DefaultClient with a per-call timeout.
var fdroidHTTPClient = &http.Client{CheckRedirect: officialHostCheckRedirect}

var fdroidHTTP = func(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return fdroidHTTPClient.Do(req)
}

// fdroidCheckRedirect keeps a compromised redirect from leaving the official
// host. The SHA256 gate still refuses a bad body; this only stops the GET.
func fdroidCheckRedirect(req *http.Request, via []*http.Request) error {
	return officialHostCheckRedirect(req, via)
}

// officialHostCheckRedirect keeps a compromised redirect from leaving the
// official host. Both pinned APKs — the F-Droid client and the ADBKeyBoard
// IME — are served by f-droid.org, so they share this one policy.
func officialHostCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if req.URL == nil || req.URL.Scheme != "https" {
		return errors.New("refusing non-https redirect")
	}
	host := strings.ToLower(req.URL.Hostname())
	// A bare suffix would accept evil-f-droid.org. Require the dot boundary.
	if host != "f-droid.org" && !strings.HasSuffix(host, ".f-droid.org") {
		return fmt.Errorf("refusing redirect host %s", host)
	}
	return nil
}

// ensureRedroidFDroid makes the official F-Droid client present on one booted
// redroid device. A package already at or above the pinned versionCode is
// left alone. Otherwise the pinned APK is downloaded (or taken from a cache
// that still matches the digest), verified, and installed with adb install -r.
//
// A failed download, digest, or install is logged and returned as a non-fatal
// error for the caller to ignore: the Android desktop must still open. A
// digest mismatch never installs. This function does not touch the image,
// volumes, or the Linux desktop path.
func (s *Service) ensureRedroidFDroid(ctx context.Context, adbPort int) error {
	if s == nil {
		return fmt.Errorf("%w: desktop service is nil", ErrInvalid)
	}
	serial := desktop.RedroidADBSerial(adbPort)
	installed, code, err := s.fdroidInstalledVersion(ctx, adbPort)
	if err != nil {
		if ctx.Err() != nil {
			// The open was cancelled during the probe. Do not start a
			// download on a deadline that has already fired.
			return nil
		}
		log.Printf("[desktopd] redroid fdroid: %s version query failed, will try install: %v", serial, err)
	} else if installed && code >= desktop.FDroidMinVersionCode {
		return nil
	}
	// The probe honored ctx. Fetch and install must not share that deadline:
	// a slow official APK fetch must not fail the desktop the caller already
	// returned, and a rotation that still calls this directly must not either.
	workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fdroidInstallTimeout)
	defer cancel()

	fdroidCacheMu.Lock()
	defer fdroidCacheMu.Unlock()
	apk, err := s.fdroidVerifiedAPK(workCtx)
	if err != nil {
		return err
	}
	// Hash again under the same lock. A swap between download and install
	// must not get a free pass, and adb must finish before another open
	// replaces the cache file.
	if ok, matchErr := fdroidFileMatches(apk); matchErr != nil || !ok {
		_ = os.Remove(apk)
		if matchErr == nil {
			matchErr = fmt.Errorf("digest mismatch")
		}
		return fmt.Errorf("refusing install: %w", matchErr)
	}
	install, err := desktop.FDroidInstallADBArgs(adbPort, apk)
	if err != nil {
		return err
	}
	out, err := s.hostCommand(workCtx, install...)
	if err != nil || !apkInstallOK(out) {
		if err == nil {
			err = fmt.Errorf("adb install: %s", clipHostOutput(out))
		}
		return fmt.Errorf("install official F-Droid on %s: %w", serial, err)
	}
	return nil
}

func (s *Service) fdroidInstalledVersion(ctx context.Context, adbPort int) (bool, int, error) {
	pathOut, err := s.hostCommand(ctx, desktop.FDroidPackagePathADBArgs(adbPort)...)
	if err != nil {
		return false, 0, err
	}
	if !fdroidPackagePresent(pathOut) {
		return false, 0, nil
	}
	dump, err := s.hostCommand(ctx, desktop.FDroidVersionCodeADBArgs(adbPort)...)
	if err != nil {
		return true, 0, err
	}
	code, ok := desktop.ParseFDroidVersionCode(dump)
	if !ok {
		return true, 0, fmt.Errorf("versionCode missing from dumpsys")
	}
	return true, code, nil
}

// fdroidVerifiedAPK returns a local path whose bytes match the pinned SHA256.
// A cache hit is hashed again; a mismatch deletes the cache and re-downloads.
// A download that does not match is deleted and never installed.
func (s *Service) fdroidVerifiedAPK(ctx context.Context) (string, error) {
	cache, err := s.fdroidCachePath()
	if err != nil {
		return "", err
	}
	return fdroidPin().verified(ctx, cache, s.fdroidGet)
}

// fdroidGet is the GET of the pinned APK. Tests replace it through the
// FDroidHTTP field.
func (s *Service) fdroidGet(ctx context.Context, rawURL string) (*http.Response, error) {
	get := fdroidHTTP
	if s != nil && s.FDroidHTTP != nil {
		get = s.FDroidHTTP
	}
	return get(ctx, rawURL)
}

// fdroidPin is the pinned official F-Droid client.
func fdroidPin() pinnedAPK {
	return pinnedAPK{
		url:       desktop.FDroidAPKURL,
		digestOK:  fdroidDigestOK,
		maxBytes:  fdroidMaxAPKBytes,
		cacheName: fdroidCacheName,
		label:     "official F-Droid",
		timeout:   fdroidDownloadTimeout,
	}
}

func (s *Service) fdroidCachePath() (string, error) {
	dir := "data"
	if s != nil && strings.TrimSpace(s.FDroidCacheDir) != "" {
		dir = strings.TrimSpace(s.FDroidCacheDir)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", fmt.Errorf("fdroid cache dir: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(absDir, fdroidCacheName))
	if err != nil {
		return "", err
	}
	return path, nil
}

func (s *Service) fdroidDownload(ctx context.Context, dest string) (string, error) {
	return fdroidPin().download(ctx, dest, s.fdroidGet)
}

func fdroidFileMatches(path string) (bool, error) {
	return fdroidPin().fileMatches(path)
}

// fdroidDigestOK is the install gate. Production compares against the pinned
// official digest. Tests may replace it only inside the test process; a
// mismatch still refuses install and never calls adb install.
var fdroidDigestOK = func(sum string) bool {
	return strings.EqualFold(sum, desktop.FDroidAPKSHA256)
}

func fdroidPackagePresent(pmPathOut string) bool {
	return desktop.ParseFDroidPackagePresent(pmPathOut)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}
