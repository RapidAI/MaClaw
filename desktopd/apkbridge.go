package desktopd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// pinnedAPK is one APK this service may download and install on a bot's
// Android device. Two qualify today: the official F-Droid client and the
// ADBKeyBoard IME. Both are served by the same official host, so they share
// one download, one digest gate, and one cache.
//
// The digest is the gate. A body that does not match the pinned hash is
// deleted and never installed, and there is no fallback to another file.
type pinnedAPK struct {
	// url is the official download. Never substituted by another store.
	url string
	// digestOK reports whether a hex SHA256 is the pinned digest.
	digestOK func(sum string) bool
	// maxBytes rejects a truncated or swapped payload.
	maxBytes int64
	// cacheName is the file name inside the cache directory.
	cacheName string
	// label names the APK in log lines and error messages.
	label string
	// timeout bounds the download.
	timeout time.Duration
}

// fileMatches reports whether the file at path is exactly the pinned APK.
func (p pinnedAPK) fileMatches(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, p.maxBytes+1))
	if err != nil {
		return false, err
	}
	if n == 0 || n > p.maxBytes {
		return false, nil
	}
	return p.digestOK(hex.EncodeToString(h.Sum(nil))), nil
}

// download fetches the pinned APK into dest and returns dest. The body is
// written to a temporary file first and moved into place only after the
// digest matched, so a failed download never leaves a cache entry behind.
func (p pinnedAPK) download(ctx context.Context, dest string, get func(context.Context, string) (*http.Response, error)) (string, error) {
	dlCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	resp, err := get(dlCtx, p.url)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", p.label, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", p.label, resp.StatusCode)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+strings.TrimSuffix(p.cacheName, ".apk")+"-*.apk")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, p.maxBytes+1))
	closeErr := tmp.Close()
	if err != nil {
		return "", fmt.Errorf("download %s: %w", p.label, err)
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > p.maxBytes {
		return "", fmt.Errorf("download %s: larger than %d bytes", p.label, p.maxBytes)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if !p.digestOK(sum) {
		return "", fmt.Errorf("%s SHA256 mismatch: got %s", p.label, sum)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		// Cross-device rename is unlikely inside one cache dir, but copy if it fails.
		if copyErr := copyFile(tmpName, dest); copyErr != nil {
			return "", copyErr
		}
		_ = os.Remove(tmpName)
	}
	cleanup = false
	if ok, err := p.fileMatches(dest); err != nil || !ok {
		_ = os.Remove(dest)
		if err == nil {
			err = fmt.Errorf("cache digest mismatch after write")
		}
		return "", err
	}
	return dest, nil
}

// verified returns a local path whose bytes match the pinned digest. A cache
// hit is hashed again; a mismatch deletes the cache and re-downloads.
func (p pinnedAPK) verified(ctx context.Context, cachePath string, get func(context.Context, string) (*http.Response, error)) (string, error) {
	if ok, _ := p.fileMatches(cachePath); ok {
		return cachePath, nil
	}
	if err := os.Remove(cachePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[desktopd] %s: drop stale cache: %v", p.label, err)
	}
	return p.download(ctx, cachePath, get)
}

// apkInstallOK reads the result of `adb install`. The command prints
// "Success" or a failure line; a failure must not be read as an install.
func apkInstallOK(out string) bool {
	s := strings.ToLower(out)
	if strings.Contains(s, "failure") || strings.Contains(s, "error:") {
		return false
	}
	return strings.Contains(s, "success")
}

// clipHostOutput shortens a host command's output for an error message.
func clipHostOutput(out string) string {
	s := strings.TrimSpace(out)
	if len(s) > 180 {
		s = s[:180]
	}
	return s
}
