package guiapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

var errEnvDownloadIncomplete = errors.New("download incomplete")

// beginEnvCheck serializes concurrent CheckEnvironment calls.
//
// When a check is already running:
//   - non-forced calls return (false, nil) and let the active run emit env-check-done;
//   - forced calls wait for the active run to finish, then start a fresh forced run.
//
// When a non-forced startup check has already completed (for example when the
// frontend mounts after the backend's startStartupEnvironmentCheck has finished),
// it replays env-check-done immediately without re-running detection.
func (a *App) beginEnvCheck(force bool) (shouldRun bool, release func()) {
	if a == nil {
		return false, nil
	}
	for {
		a.envCheckMu.Lock()
		if a.envCheckRunning {
			waitCh := a.envCheckDoneCh
			a.envCheckMu.Unlock()
			if !force {
				return false, nil
			}
			if waitCh != nil {
				<-waitCh
			}
			continue
		}
		if !force && !a.IsInitMode && a.frontendEnvCheckDone.Load() {
			a.envCheckMu.Unlock()
			a.emitEvent("env-check-done")
			return false, nil
		}
		doneCh := make(chan struct{})
		a.envCheckRunning = true
		a.envCheckDoneCh = doneCh
		a.envCheckMu.Unlock()

		var released bool
		return true, func() {
			a.envCheckMu.Lock()
			if !released {
				released = true
				a.envCheckRunning = false
				close(doneCh)
				if a.envCheckDoneCh == doneCh {
					a.envCheckDoneCh = nil
				}
			}
			a.envCheckMu.Unlock()
		}
	}
}

// markEnvCheckComplete records successful environment verification so subsequent
// startups take the fast path and scheduled periodic checks have a timestamp.
func (a *App) markEnvCheckComplete() {
	_, _ = a.PatchConfigFields(map[string]interface{}{
		"env_check_done":      true,
		"pause_env_check":     true,
		"last_env_check_time": time.Now().Format(time.RFC3339),
	})
}

// verifyBinaryVersion runs "<binPath> <arg>" with a short timeout and hidden
// console window to verify the binary is actually executable (not a corrupt or
// half-written file). Uses Start+Wait so timeout cancellation is race-free and
// reaps the child process without leaking goroutines.
func verifyBinaryVersion(binPath, arg string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := createHiddenCmd(binPath, arg)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(stdout.String()), nil
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return "", ctx.Err()
	}
}

// nodeDownloadURLs returns prioritized download URLs and archive/installer
// filename for Node.js across platforms.
func nodeDownloadURLs(goos, arch string, isChinese bool) (urls []string, fileName string) {
	nodeVersion := corelib.RequiredNodeVersion
	switch goos {
	case "windows":
		fileName = fmt.Sprintf("node-v%s-%s.msi", nodeVersion, arch)
	case "darwin":
		fileName = fmt.Sprintf("node-v%s-darwin-%s.tar.gz", nodeVersion, arch)
	default:
		fileName = fmt.Sprintf("node-v%s-linux-%s.tar.gz", nodeVersion, arch)
	}

	officialURL := fmt.Sprintf("https://nodejs.org/dist/v%s/%s", nodeVersion, fileName)
	tunaURL := fmt.Sprintf("https://mirrors.tuna.tsinghua.edu.cn/nodejs-release/v%s/%s", nodeVersion, fileName)
	npmmirrorURL := fmt.Sprintf("https://cdn.npmmirror.com/binaries/node/v%s/%s", nodeVersion, fileName)

	if isChinese {
		return []string{tunaURL, npmmirrorURL, officialURL}, fileName
	}
	return []string{officialURL, npmmirrorURL}, fileName
}

func (a *App) downloadFile(destPath string, url string) error {
	return a.downloadFileWithRetry(destPath, []string{url})
}

// downloadFileWithRetry downloads from multiple URLs with retry, multi-source
// fallback, Content-Length verification, and atomic rename into destPath.
func (a *App) downloadFileWithRetry(destPath string, urls []string) error {
	if len(urls) == 0 {
		return fmt.Errorf("no download URLs provided")
	}

	var lastErr error
	for i, url := range urls {
		const maxRetries = 2
		for attempt := 0; attempt <= maxRetries; attempt++ {
			if attempt > 0 {
				backoff := time.Duration(3*(1<<(attempt-1))) * time.Second
				a.log(a.tr("Download failed, retrying in %ds (%d/%d)...", int(backoff.Seconds()), attempt, maxRetries))
				time.Sleep(backoff)
			}

			err := a.downloadFileSingle(destPath, url)
			if err == nil {
				return nil
			}
			lastErr = err

			if (a.isDownloadUnrecoverable(err) || errors.Is(err, errEnvDownloadIncomplete)) && i < len(urls)-1 {
				a.log(a.tr("Source %d unavailable, trying next source...", i+1))
				break
			}
		}
	}
	return lastErr
}

// isDownloadUnrecoverable checks if a download error should trigger immediate fallback.
func (a *App) isDownloadUnrecoverable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	patterns := []string{
		"connection refused", "connection reset", "no such host",
		"network is unreachable", "tls handshake timeout",
		"connectex:", "wsarecv:", "certificate",
		"host unreachable", "no route to host",
		"status: 403", "status: 404", "status: 401",
	}
	for _, pat := range patterns {
		if strings.Contains(msg, pat) {
			return true
		}
	}
	return false
}

// downloadFileSingle performs a single HTTP download attempt into a temporary
// file, validates Content-Length when known, and atomically renames to destPath.
func (a *App) downloadFileSingle(destPath string, url string) error {
	a.log(fmt.Sprintf("Downloading: %s", url))

	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return fmt.Errorf("failed to create download directory: %w", err)
	}

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create download request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; MaClaw/1.0)")

	transport := &http.Transport{
		Proxy:                 serverOrEnvProxy,
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   15 * time.Minute,
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("network error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status: %s", resp.Status)
	}

	tmpPath := destPath + ".download"
	_ = os.Remove(tmpPath)
	out, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("failed to create local file: %w", err)
	}

	size := resp.ContentLength
	var downloaded int64
	buffer := make([]byte, 64*1024)
	lastReport := time.Now()

	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			if _, wErr := out.Write(buffer[:n]); wErr != nil {
				out.Close()
				_ = os.Remove(tmpPath)
				return fmt.Errorf("write failed: %w", wErr)
			}
			downloaded += int64(n)
			if size > 0 && time.Since(lastReport) > 2*time.Second {
				percent := float64(downloaded) / float64(size) * 100
				a.log(a.tr("Downloading... %.1f%% (%.1f MB)", percent, float64(downloaded)/(1024*1024)))
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			out.Close()
			_ = os.Remove(tmpPath)
			return fmt.Errorf("download interrupted: %v", readErr)
		}
	}

	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("sync failed: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close failed: %w", err)
	}
	if size > 0 && downloaded != size {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: downloaded %d bytes, expected %d bytes", errEnvDownloadIncomplete, downloaded, size)
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(destPath)
		if err2 := os.Rename(tmpPath, destPath); err2 != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("rename failed: %w", err2)
		}
	}
	return nil
}
