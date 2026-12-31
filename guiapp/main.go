package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/brand"
)

// version defaults to "dev"; cmd/maclaw-gui injects its ldflags-set value
// through Main at startup.
var version = "dev"

// Main is the entry point of the desktop application. The actual main
// package lives in cmd/maclaw-gui. If v is non-empty it overrides the
// package-level version (normally injected via -ldflags "-X main.version=..."
// on cmd/maclaw-gui).

// secondInstanceRequestsQuit reports whether a handoff launch asked the
// running instance to exit (`MaClaw.exe --quit`). This is the tray-independent
// quit path: the launch is delivered to the primary instance and it quits
// instead of activating its window.
func secondInstanceRequestsQuit(args []string) bool {
	for _, arg := range args {
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "quit", "--quit", "-quit":
			return true
		}
	}
	return false
}

func referralHandoffFromArgs(args []string) ReferralHandoffLaunch {
	for _, arg := range args {
		parsed, err := url.Parse(strings.TrimSpace(arg))
		if err != nil || !strings.EqualFold(parsed.Scheme, "maclaw") || !strings.EqualFold(parsed.Host, "onboarding") {
			continue
		}
		handoff := strings.TrimSpace(parsed.Query().Get("referral_handoff"))
		hubURL := ""
		if rawHandoff, rawHubURL, ok := strings.Cut(handoff, "?hub_url="); ok {
			handoff = strings.TrimSpace(rawHandoff)
			if decoded, decodeErr := url.QueryUnescape(rawHubURL); decodeErr == nil {
				hubURL = strings.TrimRight(strings.TrimSpace(decoded), "/")
			}
		}
		validHub := validReferralHandoffHubURL(hubURL)
		if len(handoff) >= 16 && len(handoff) <= 256 && !strings.ContainsAny(handoff, "\r\n\t ") && validHub {
			return ReferralHandoffLaunch{Handoff: handoff, HubURL: hubURL}
		}
	}
	return ReferralHandoffLaunch{}
}

// validReferralHandoffHubURL accepts only a clean HTTPS Hub origin. Plain
// HTTP remains useful for local development, but only on an explicit loopback
// host. Reject userinfo, a path, query or fragment so an opaque handoff can
// never turn into a request to an attacker-controlled derived URL.
func validReferralHandoffHubURL(raw string) bool {
	hub, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || hub == nil || hub.Host == "" || hub.User != nil || hub.RawQuery != "" || hub.Fragment != "" {
		return false
	}
	if hub.Path != "" && hub.Path != "/" {
		return false
	}
	if strings.EqualFold(hub.Scheme, "https") {
		return true
	}
	if !strings.EqualFold(hub.Scheme, "http") {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(hub.Hostname()))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// singleInstanceUniqueID isolates OEM brands so MaClaw / TigerClaw / MetaStaff
// can run side by side without one process swallowing the other.
func singleInstanceUniqueID() string {
	id := strings.TrimSpace(brand.Current().ID)
	if id == "" {
		id = "maclaw"
	}
	// Keep historical id for default brand so existing Mac installs continue to work.
	if id == "maclaw" {
		return "maclaw-lock"
	}
	return id + "-lock"
}

func defaultWebviewUserDataPath() string {
	if goruntime.GOOS != "windows" {
		return ""
	}
	configDir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(configDir) == "" {
		return ""
	}
	// Brand-isolated WebView2 profile. Sharing "MaClaw.exe" across OEM builds caused
	// "version is new but welcome/UI looks old" when a newer product's cache fingerprint
	// skipped clearing and WebView reused another brand's chunk cache.
	// Use stable ASCII folder names (not DisplayNameCN) so paths stay portable.
	return filepath.Join(configDir, webviewProfileFolder()+".exe")
}

// webviewProfileFolder returns the Windows WebView2 user-data folder basename.
func webviewProfileFolder() string {
	switch strings.TrimSpace(brand.Current().ID) {
	case "qianxin":
		return "TigerClaw"
	case "metastaff":
		return "MetaStaff"
	default:
		// Historical MaClaw path — keep for upgrade continuity.
		return "MaClaw"
	}
}

// noStoreAssetMiddleware sets cache headers for the embedded frontend.
//
// Vite emits content-hashed filenames under /assets/ (for example
// App-D0b2wISC.js), so those bodies can never change without their URL
// changing. Marking them immutable lets WebView2 keep the parsed JavaScript,
// CSS and fonts in its HTTP and code cache across launches.
//
// This matters most on low-end hardware: the entry bundle is ~1.9 MB of
// JavaScript plus ~860 KB of CSS, and re-downloading and re-parsing it on every
// launch is a large share of startup time on a slow CPU.
//
// Everything else stays no-store:
//   - index.html must be revalidated so an update is picked up immediately;
//   - /pdfjs/* and /wails/* have stable names whose content can change with the
//     app build, so they cannot be immutable-cached.
//
// Correctness on upgrade is preserved by clearWebviewAssetCacheIfNeeded, which
// clears the WebView caches whenever the embedded frontend fingerprint changes.
func noStoreAssetMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req != nil && req.URL != nil && isImmutableAssetPath(req.URL.Path) {
			rw.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			next.ServeHTTP(rw, req)
			return
		}
		rw.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		rw.Header().Set("Pragma", "no-cache")
		rw.Header().Set("Expires", "0")
		next.ServeHTTP(rw, req)
	})
}

// immutableAssetPathPrefix is where Vite writes content-hashed build output.
const immutableAssetPathPrefix = "/assets/"

// isImmutableAssetPath reports whether a request path addresses a
// content-hashed build artifact that can be cached forever.
func isImmutableAssetPath(path string) bool {
	if !strings.HasPrefix(path, immutableAssetPathPrefix) {
		return false
	}
	dot := strings.LastIndexByte(path, '.')
	if dot <= len(immutableAssetPathPrefix) || dot >= len(path)-1 {
		return false
	}
	switch path[dot+1:] {
	case "js", "mjs", "css", "woff", "woff2", "ttf", "otf", "eot", "svg",
		"png", "jpg", "jpeg", "gif", "webp", "avif", "ico", "map":
	default:
		return false
	}
	// Scan backwards from the extension dot over valid hash characters
	// ([A-Za-z0-9_-]) and check for a leading '-' with at least 8 hash chars.
	for i := dot - 1; i >= len(immutableAssetPathPrefix); i-- {
		c := path[i]
		if c == '-' && dot-i-1 >= 8 {
			return true
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return false
}

func clearWebviewAssetCacheIfNeeded(userDataPath string) {
	clearWebviewAssetCacheForFingerprint(userDataPath, embeddedFrontendFingerprint)
}

func clearWebviewAssetCacheForFingerprint(userDataPath string, fingerprintFunc func() (string, error)) {
	userDataPath = strings.TrimSpace(userDataPath)
	if userDataPath == "" {
		return
	}
	fingerprint, err := fingerprintFunc()
	if err != nil {
		// Fail-open: if we cannot identify the build, clear caches so a broken
		// fingerprint path never leaves users stuck on a stale WebView Code Cache.
		log.Printf("[webview-cache] frontend fingerprint unavailable (%v); clearing caches", err)
		clearWebviewAssetCacheDirs(userDataPath)
		return
	}
	markerPath := filepath.Join(userDataPath, ".maclaw-frontend-build.sha256")
	if existing, err := os.ReadFile(markerPath); err == nil && strings.TrimSpace(string(existing)) == fingerprint {
		return
	}

	clearWebviewAssetCacheDirs(userDataPath)
	if err := os.MkdirAll(userDataPath, 0o755); err != nil {
		log.Printf("[webview-cache] failed to create %s: %v", userDataPath, err)
		return
	}
	if err := os.WriteFile(markerPath, []byte(fingerprint), 0o644); err != nil {
		log.Printf("[webview-cache] failed to write marker %s: %v", markerPath, err)
	}
}

func clearWebviewAssetCacheDirs(userDataPath string) {
	for _, rel := range webviewAssetCacheDirs() {
		target := filepath.Join(userDataPath, rel)
		if err := os.RemoveAll(target); err != nil {
			log.Printf("[webview-cache] failed to remove %s: %v", target, err)
		}
	}
}

// embeddedFrontendFingerprint builds a cheap, reliable identity for the embedded
// frontend so WebView2 Code Cache is cleared when the UI actually changes.
//
// We intentionally avoid hashing every asset body (mermaid/katex can be multi-MB):
// Vite content-hashes chunk names, so those names appear in index.html / entry JS.
// Inventory of path+size catches missing/extra files; full body of index.html is
// enough to detect the cascade. Brand + binary version isolate OEM/rebuilds.
func embeddedFrontendFingerprint() (string, error) {
	h := sha256.New()
	indexPath := "frontend/dist/index.html"
	indexHTML, err := assets.ReadFile(indexPath)
	if err != nil {
		// Fallback for test assets stub that only has index.html at root.
		data, readErr := assets.ReadFile("index.html")
		if readErr != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:]), nil
	}
	_, _ = io.WriteString(h, indexPath)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(indexHTML)
	_, _ = h.Write([]byte{0})

	type inv struct {
		path string
		size int64
	}
	var items []inv
	walkErr := fs.WalkDir(assets, "frontend/dist", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || path == indexPath {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		items = append(items, inv{path: path, size: info.Size()})
		return nil
	})
	if walkErr != nil {
		return "", walkErr
	}
	sort.Slice(items, func(i, j int) bool { return items[i].path < items[j].path })
	for _, it := range items {
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", it.path, it.size)
	}
	_, _ = io.WriteString(h, "\nbrand=")
	_, _ = io.WriteString(h, brand.Current().ID)
	_, _ = io.WriteString(h, "\nversion=")
	_, _ = io.WriteString(h, version)
	_, _ = io.WriteString(h, "\nwebview-profile-reset=20260903b")
	return hex.EncodeToString(h.Sum(nil)), nil
}

func webviewAssetCacheDirs() []string {
	return []string{
		filepath.Join("EBWebView", "Default", "Cache"),
		filepath.Join("EBWebView", "Default", "Code Cache"),
		filepath.Join("EBWebView", "Default", "DawnGraphiteCache"),
		filepath.Join("EBWebView", "Default", "DawnWebGPUCache"),
		filepath.Join("EBWebView", "Default", "GPUCache"),
		filepath.Join("EBWebView", "Default", "Service Worker", "CacheStorage"),
		filepath.Join("EBWebView", "Default", "Service Worker", "ScriptCache"),
		filepath.Join("EBWebView", "Default", "ShaderCache"),
		filepath.Join("EBWebView", "GrShaderCache"),
		filepath.Join("EBWebView", "ShaderCache"),
	}
}

func isTUISubcommand(args []string) bool {
	if len(args) < 2 {
		return false
	}
	subcommand := strings.TrimSpace(strings.ToLower(args[1]))
	return subcommand == "tui" || subcommand == "ui"
}

// initLogFile sets up log output to <MaclawBaseDir>/logs/maclaw.log (with rotation)
// while keeping stderr as a fallback. Logs are rotated when the file exceeds
// 10 MB; the previous log is kept as maclaw.log.1.
//
// Registration/onboarding lines are always written (even when log_detail_enabled
// is false) and also teed to registration.log for support diagnosis.
func initLogFile() {
	openLogSinks(corelib.MaclawLogsDir(), true)
}

// logSinkMu serializes close/open/rebind. Recording start and a successful
// upload both clear diagnostics; without this they can swap each other's
// handles and leave the process writing to a closed or leaked file.
var logSinkMu sync.Mutex

// openLogSinkHandles holds the process-lifetime files so a later reopen can
// retire the previous ones instead of leaking them.
var openLogSinkHandles struct {
	file    *os.File
	regFile *os.File
}

// closeLogSinks releases every diagnostic handle and sends log output back to
// stderr. Used before emptying the log directory and by tests that redirected
// sinks into a temporary base dir so Windows can remove that directory.
func closeLogSinks() {
	logSinkMu.Lock()
	defer logSinkMu.Unlock()
	closeLogSinksLocked()
}

func closeLogSinksLocked() {
	programLogger.Close()
	closePetCompanionLog()
	file, regFile := openLogSinkHandles.file, openLogSinkHandles.regFile
	openLogSinkHandles.file, openLogSinkHandles.regFile = nil, nil
	log.SetOutput(os.Stderr)
	if file != nil {
		_ = file.Close()
	}
	if regFile != nil {
		_ = regFile.Close()
	}
}

func isSymlinkPath(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func usableLogDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("empty log directory")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("log directory is a symbolic link")
	}
	if !info.IsDir() {
		return fmt.Errorf("log path is not a directory")
	}
	return nil
}

func prepareLogDir(dir string) error {
	if err := usableLogDir(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return usableLogDir(dir)
}

func rejectSymlinkFile(path string) error {
	if isSymlinkPath(path) {
		return fmt.Errorf("log file is a symbolic link")
	}
	return nil
}

func openLogSinks(dir string, announce bool) bool {
	logSinkMu.Lock()
	defer logSinkMu.Unlock()
	return openLogSinksLocked(dir, announce)
}

func openLogSinksLocked(dir string, announce bool) bool {
	if err := prepareLogDir(dir); err != nil {
		fmt.Fprintf(os.Stderr, "[maclaw] refusing log dir %s: %v\n", dir, err)
		return false
	}
	logPath := filepath.Join(dir, "maclaw.log")
	regPath := filepath.Join(dir, "registration.log")
	if err := rejectSymlinkFile(logPath); err != nil {
		fmt.Fprintf(os.Stderr, "[maclaw] refusing %s: %v\n", logPath, err)
		return false
	}

	// Rotate if existing log exceeds 10 MB.
	rotateLogIfLarge(logPath)

	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[maclaw] cannot open %s: %v\n", logPath, err)
		return false
	}
	var regF *os.File
	adopted := false
	defer func() {
		if adopted {
			return
		}
		_ = f.Close()
		if regF != nil {
			_ = regF.Close()
		}
	}()
	// A leftover registration.log symlink must not take down maclaw.log.
	// That file is the HostReject reason sink.
	if err := rejectSymlinkFile(regPath); err != nil {
		fmt.Fprintf(os.Stderr, "[maclaw] refusing %s: %v\n", regPath, err)
	} else {
		rotateLogIfLarge(regPath)
		regF, err = os.OpenFile(regPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[maclaw] cannot open %s: %v\n", regPath, err)
			if regF != nil {
				_ = regF.Close()
			}
			regF = nil
		}
	}
	// Write to both file and stderr so console still works during development.
	mw := &detailAwareLogWriter{file: f, regFile: regF, stderr: os.Stderr}
	log.SetOutput(mw)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	previousFile, previousReg := openLogSinkHandles.file, openLogSinkHandles.regFile
	openLogSinkHandles.file, openLogSinkHandles.regFile = f, regF
	openPetCompanionLog(dir)
	if previousFile != nil {
		_ = previousFile.Close()
	}
	if previousReg != nil {
		_ = previousReg.Close()
	}
	adopted = true

	if announce {
		log.Printf("[maclaw] === started at %s ===", time.Now().Format(time.RFC3339))
		fmt.Fprintf(os.Stderr, "[maclaw] logging to %s (registration: %s)\n", logPath, regPath)
	}
	if regF != nil {
		log.Printf("[maclaw] registration logging path=%s", regPath)
	}
	return true
}

func rotateLogIfLarge(logPath string) {
	if isSymlinkPath(logPath) {
		return
	}
	if info, err := os.Stat(logPath); err == nil && info.Size() > 10*1024*1024 {
		prev := logPath + ".1"
		_ = os.Remove(prev)
		_ = os.Rename(logPath, prev)
	}
}

type detailAwareLogWriter struct {
	file    io.Writer // maclaw.log
	regFile io.Writer // registration.log (onboarding/registration only)
	stderr  io.Writer
}

func (w *detailAwareLogWriter) Write(p []byte) (int, error) {
	line := string(p)
	isReg := isRegistrationLogLine(line)
	// Registration diagnosis must always reach disk, even with log_detail off.
	if !corelib.IsLogDetailEnabled() && !isReg && !isImportantLogLine(line) {
		return len(p), nil
	}
	// Write sinks independently. io.MultiWriter fails the whole write when any
	// sink errors; with -H windowsgui, stderr is often broken and would drop
	// already-successful file writes from the caller's perspective (and can
	// interact badly with concurrent appenders).
	var firstErr error
	if w.file != nil {
		if _, err := w.file.Write(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if isReg && w.regFile != nil {
		if _, err := w.regFile.Write(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if w.stderr != nil {
		_, _ = w.stderr.Write(p) // best-effort; never fail the log line for console
	}
	if firstErr != nil {
		return 0, firstErr
	}
	return len(p), nil
}

func setLogFallback(desktop bool, stderr io.Writer) {
	if !desktop {
		log.SetOutput(io.Discard)
		return
	}
	if stderr == nil {
		log.SetOutput(io.Discard)
		return
	}
	log.SetOutput(stderr)
}

func isRegistrationLogLine(line string) bool {
	lower := strings.ToLower(line)
	// Match both "[onboarding]" and "[onboarding-sms]" / "[onboarding-email]" etc.
	if strings.Contains(lower, "[onboarding") || strings.Contains(lower, "[registration") {
		return true
	}
	// Frontend onboarding wizard diagnostics (LogFrontendDiagnostic with tag=onboarding).
	// JSON may be compact ("tag":"onboarding") or spaced ("tag": "onboarding").
	if strings.Contains(lower, "[frontend-diagnostic]") &&
		(strings.Contains(lower, `"tag":"onboarding"`) || strings.Contains(lower, `"tag": "onboarding"`)) {
		return true
	}
	return false
}

func isImportantLogLine(line string) bool {
	if isRegistrationLogLine(line) {
		return true
	}
	lower := strings.ToLower(line)
	// Keep download/workdir diagnostics visible even when log_detail_enabled is off:
	// agents land files under working_directory only when these paths are wired correctly.
	// A semantic HostReject is user-visible (semantic_capability_unmet) but its
	// only cause record is this log line. Dropping it leaves a rejected turn
	// with no on-disk explanation.
	keywords := []string{"error", "err=", "failed", "fatal", "panic", "warn", "warning",
		// Empty-response and nameless-tool exits are the only record of
		// BR-20261123-600B21AFE72D. log_detail off used to drop every
		// [agent-loop] line, so the user-facing "连续空响应" had no cause.
		"[agent-loop]",
		"[semantic-routing] plan rejected",
		"[bug-report]",
		"[skill-runner]", "[skill-scanner]", "[lansenger]",
		"[thirdparty-mgr]", "[tts-auto]",
		"-lifecycle]",
		"[download_file]", "download_file=builtin", "effective_wd=", "configured_wd=",
		"workdir ready", "inject workdir",
		"[startup] loadconfig", "[startup] begin", "[startup] complete", "[startup] workdir",
		// Startup performance marks, per-step init timing and WebView2 process
		// sampling must survive log_detail=off: a slow-machine report is only
		// actionable with this timeline, and the users reporting slowness are
		// exactly the ones running the default (non-verbose) configuration.
		"[perf] mark=", "[perf] summary", "[perf] sample",
		"[initcoreinfra] step=",
		// Classification heads must stay visible with log_detail off: a missing
		// intent/tool head silently falls back to the remote tree LLM.
		// [heads] is the restatement written after a diagnostic clear, once
		// the startup attach lines have been deleted.
		"[intent] local l3", "[tool] tool head", "[embedding] head asset",
		"[heads]",
		// Embedding GPU/CPU execution-path lines are low volume (first call per
		// init, <=1 summary per window while active, plus startup/restate lines)
		// and are the only direct record of whether inference ran on the GPU.
		"[qwen3-embed]", "[embedding-accel]", "qwen3: vulkan",
		// Proxy config/route/probe diagnostics stay visible with log_detail off
		// so operators can verify whether proxy settings actually took effect.
		"[proxy]"}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
