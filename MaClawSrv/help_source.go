package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/archiveutil"
)

// helpSourceEmployeeID is the digital employee whose source mirror this
// process fetches. The platform report returns that id before any later
// filter that keeps only registrar-backed runtime users.
const helpSourceEmployeeID = agentservice.OnlineHelpEmployeeID

const (
	helpScheduleFileName = "help-sync.json"
	helpTokenFileName    = "help-git-token"
	helpMirrorDirName    = agentservice.OnlineHelpMirrorDirName
	helpAskpassName      = "help-askpass"
	helpMinFreeBytes     = 2 << 30
)

// helpGitLookPath, helpDiskAvailable, and helpGitObserveArgs are test seams.
// Production leaves the observer nil.
var (
	helpGitLookPath    = exec.LookPath
	helpDiskAvailable  = archiveutil.AvailableBytes
	helpGitObserveArgs func([]string)

	errHelpScheduleNotFound = errors.New("schedule not found")
	errHelpScheduleNotArmed = errors.New("schedule is not armed")
	errHelpSyncNeverStarted = errors.New("sync never started")
	helpPutSyncWait         = 10 * time.Second
	// 60min has to fit a slow first clone plus its retries (300MB can take
	// tens of minutes on a thin link). The tenant lock is released while git
	// runs, so a long ceiling blocks nothing but the sync itself.
	helpSyncDetachTimeout = 60 * time.Minute
	// helpGitAttempts bounds a clone/fetch retried after a transient network
	// failure (the mirror of the product repository is a ~300MB download, and
	// "RPC failed; curl 18 ... early EOF" is a mid-transfer drop, not a bad
	// command).
	helpGitAttempts = 3
	// helpMirrorSparseExclude is left out of the mirror work tree. The product
	// repository commits every build output under build/ (~1.7GB of binaries);
	// a help mirror answers from source and never reads them, while a full
	// clone that size is what keeps dying mid-transfer on flaky links.
	helpMirrorSparseExclude = "build"
)

// helpGitRetryDelay is the pause before attempt N (1-based). A var so tests
// do not sleep through the backoff.
var helpGitRetryDelay = func(attempt int) time.Duration {
	if attempt <= 1 {
		return 2 * time.Second
	}
	return 5 * time.Second
}

// helpGitNetworkConfigs tunes the HTTP transport for large mirror transfers
// over unstable links. HTTP/1.1 sidesteps the HTTP/2 stream resets some
// proxies inject into GitHub transfers, and the low-speed abort turns a
// silently hung connection into a retryable failure instead of burning the
// whole sync ceiling. Non-HTTP transports ignore these keys. The returned
// slice is always fresh, so callers may append to it.
func helpGitNetworkConfigs() []string {
	return []string{
		"-c", "http.version=HTTP/1.1",
		"-c", "http.lowSpeedLimit=1024",
		"-c", "http.lowSpeedTime=60",
	}
}

type helpNeverStartedError struct{ msg string }

func (e *helpNeverStartedError) Error() string {
	if e == nil {
		return errHelpSyncNeverStarted.Error()
	}
	return e.msg
}

func (e *helpNeverStartedError) Unwrap() error { return errHelpSyncNeverStarted }

// helpScheduleFile is the on-disk timer for one Hub tenant. The git token
// is a sibling file, never a field here.
type helpScheduleFile struct {
	HubTenantID         string `json:"hub_tenant_id"`
	SrvTenantID         string `json:"srv_tenant_id,omitempty"`
	InstanceID          string `json:"instance_id"`
	GitURL              string `json:"git_url"`
	GitBranch           string `json:"git_branch"`
	IntervalSec         int    `json:"interval_sec,omitempty"`
	Armed               bool   `json:"armed"`
	GitTokenSet         bool   `json:"git_token_set"`
	OK                  bool   `json:"ok"`
	MirrorReady         bool   `json:"mirror_ready"`
	SyncPending         bool   `json:"sync_pending"`
	LastError           string `json:"last_error"`
	LastSuccessRevision string `json:"last_success_revision"`
	LastSyncAt          string `json:"last_sync_at"`
	KeptPreviousTree    bool   `json:"kept_previous_tree"`
}

type helpScheduleRequest struct {
	InstanceID string  `json:"instance_id"`
	GitURL     string  `json:"git_url"`
	GitBranch  string  `json:"git_branch"`
	Armed      *bool   `json:"armed"`
	GitToken   *string `json:"git_token"`
	// Sync false writes the remote and the token file and leaves the timer
	// alone. Omitted or true is the enable path: fetch now.
	Sync *bool `json:"sync"`
}

type helpTimerSlot struct {
	cancel context.CancelFunc
	next   time.Time
}

var helpScheduleState = struct {
	sync.Mutex
	timers map[string]*helpTimerSlot
}{timers: map[string]*helpTimerSlot{}}

var helpTenantMus sync.Map

func helpTenantLock(id string) *sync.Mutex {
	v, _ := helpTenantMus.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// helpGitArgs prefixes every srv git invocation so a hook in the mirror
// cannot run. The token is never one of these arguments.
func helpGitArgs(args ...string) []string {
	full := make([]string, 0, len(args)+8)
	full = append(full,
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "credential.helper=",
		"-c", "core.longpaths=true",
		"-c", "core.autocrlf=false",
	)
	full = append(full, args...)
	if helpGitObserveArgs != nil {
		helpGitObserveArgs(append([]string(nil), full...))
	}
	return full
}

// helpScheduleDelay is 24h plus 0–30 minutes hashed from the Hub tenant id.
func helpScheduleDelay(hubTenantID string) time.Duration {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.TrimSpace(hubTenantID)))
	jitter := time.Duration(h.Sum32()%31) * time.Minute
	return 24*time.Hour + jitter
}

// HelpScheduleTimerArmed reports whether this process will fire hubTenantID's mirror.
func HelpScheduleTimerArmed(hubTenantID string) bool {
	helpScheduleState.Lock()
	defer helpScheduleState.Unlock()
	slot := helpScheduleState.timers[strings.TrimSpace(hubTenantID)]
	return slot != nil && slot.cancel != nil
}

// HelpScheduleNextFire is the next in-process tick for hubTenantID.
func HelpScheduleNextFire(hubTenantID string) (time.Time, bool) {
	helpScheduleState.Lock()
	defer helpScheduleState.Unlock()
	slot := helpScheduleState.timers[strings.TrimSpace(hubTenantID)]
	if slot == nil || slot.cancel == nil {
		return time.Time{}, false
	}
	return slot.next, true
}

// ReloadHelpSchedules is what process start does. It does not call Hub.
// Files that are missing or not armed lose their timer; every other tenant keeps one.
func ReloadHelpSchedules(dataRoot string) {
	StopHelpSchedules()
	seen := map[string]struct{}{}
	for _, path := range helpSchedulePaths(dataRoot) {
		st, err := readHelpSchedule(path)
		if err != nil || st == nil || !st.Armed {
			continue
		}
		id := strings.TrimSpace(st.HubTenantID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		armHelpScheduleTimer(dataRoot, id)
	}
}

// StopHelpSchedules cancels every in-process mirror timer.
var helpSyncRoot = struct {
	sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
}{}

func helpSyncContext() (context.Context, context.CancelFunc) {
	helpSyncRoot.Lock()
	defer helpSyncRoot.Unlock()
	if helpSyncRoot.ctx == nil || helpSyncRoot.ctx.Err() != nil {
		helpSyncRoot.ctx, helpSyncRoot.cancel = context.WithCancel(context.Background())
	}
	return context.WithTimeout(helpSyncRoot.ctx, helpSyncDetachTimeout)
}

func StopHelpSchedules() {
	helpScheduleState.Lock()
	for id, slot := range helpScheduleState.timers {
		if slot != nil && slot.cancel != nil {
			slot.cancel()
		}
		delete(helpScheduleState.timers, id)
	}
	helpScheduleState.Unlock()
	helpSyncRoot.Lock()
	if helpSyncRoot.cancel != nil {
		helpSyncRoot.cancel()
		helpSyncRoot.ctx = nil
		helpSyncRoot.cancel = nil
	}
	helpSyncRoot.Unlock()
}

func armHelpScheduleTimer(dataRoot, hubTenantID string) {
	hubTenantID = strings.TrimSpace(hubTenantID)
	delay := helpScheduleDelay(hubTenantID)
	helpScheduleState.Lock()
	if prev := helpScheduleState.timers[hubTenantID]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	helpScheduleState.timers[hubTenantID] = &helpTimerSlot{cancel: cancel, next: time.Now().Add(delay)}
	helpScheduleState.Unlock()
	go helpScheduleLoop(ctx, dataRoot, hubTenantID, delay)
}

func cancelHelpTimer(hubTenantID string) {
	hubTenantID = strings.TrimSpace(hubTenantID)
	helpScheduleState.Lock()
	defer helpScheduleState.Unlock()
	if slot := helpScheduleState.timers[hubTenantID]; slot != nil && slot.cancel != nil {
		slot.cancel()
	}
	delete(helpScheduleState.timers, hubTenantID)
}

func helpScheduleLoop(ctx context.Context, dataRoot, hubTenantID string, firstDelay time.Duration) {
	delay := firstDelay
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		syncCtx, cancel := context.WithTimeout(ctx, helpSyncDetachTimeout)
		_, _ = RunHelpSync(syncCtx, dataRoot, hubTenantID)
		cancel()
		if ctx.Err() != nil {
			return
		}
		delay = helpScheduleDelay(hubTenantID)
		helpScheduleState.Lock()
		if slot := helpScheduleState.timers[hubTenantID]; slot != nil {
			slot.next = time.Now().Add(delay)
		}
		helpScheduleState.Unlock()
	}
}

// RunHelpSync fetches the armed schedule for one Hub tenant.
// A missing git binary or a new clone that does not have 2GB free returns
// errHelpSyncNeverStarted and leaves mirror_ready as it was.
// A failed fetch of an already published tree returns a nil error, keeps that
// tree, and leaves the schedule armed.
//
// The tenant lock covers the schedule file and the publish decision only.
// Clone and fetch run outside it, so DELETE can disarm and stop the timer
// while git is still running. Publish re-reads the file and drops a staged
// tree when the schedule is no longer armed.
func RunHelpSync(ctx context.Context, dataRoot, hubTenantID string) (st *helpScheduleFile, err error) {
	started := time.Now()
	hubTenantID = strings.TrimSpace(hubTenantID)
	defer func() {
		helpLogSync(hubTenantID, st, err, time.Since(started))
	}()
	mu := helpTenantLock(hubTenantID)
	mu.Lock()
	work, st, done, err := beginHelpSync(ctx, dataRoot, hubTenantID)
	if done {
		mu.Unlock()
		return st, err
	}
	mu.Unlock()

	gitResult := work.fetchOrStage(ctx)

	mu.Lock()
	defer mu.Unlock()
	return work.conclude(ctx, gitResult)
}

// helpSyncWork is the git input captured under the tenant lock. The schedule
// struct itself is not reused after the lock drops: a concurrent DELETE may
// rewrite the file, and conclude re-reads it.
type helpSyncWork struct {
	path        string
	hubTenantID string
	mirror      string
	tokenPath   string
	token       string
	askpass     string
	gitURL      string
	branch      string
	hasHead     bool
	head        string
}

// helpSyncGit is a clone or fetch that has not touched the published tree.
type helpSyncGit struct {
	err   error
	stage *helpCloneStage
}

func (g helpSyncGit) drop() {
	if g.stage != nil {
		g.stage.drop()
	}
}

func beginHelpSync(ctx context.Context, dataRoot, hubTenantID string) (*helpSyncWork, *helpScheduleFile, bool, error) {
	path, st, err := findHelpSchedule(dataRoot, hubTenantID)
	if err != nil {
		return nil, nil, true, err
	}
	if st == nil {
		return nil, nil, true, errHelpScheduleNotFound
	}
	if !st.Armed {
		return nil, st, true, errHelpScheduleNotArmed
	}
	runtimeDir := filepath.Dir(path)
	tokenPath := filepath.Join(runtimeDir, helpTokenFileName)
	token := helpToken(tokenPath, st.GitTokenSet)
	st.SyncPending = true
	st.OK = false
	_ = saveHelpSchedule(path, st)
	finishEarly := func(retErr error) (*helpSyncWork, *helpScheduleFile, bool, error) {
		persistHelpSync(path, st, token)
		return nil, st, true, retErr
	}

	if _, lookErr := helpGitLookPath("git"); lookErr != nil {
		st.LastError = "同步未能开始: git not found"
		return finishEarly(&helpNeverStartedError{msg: st.LastError})
	}
	mirror := filepath.Join(runtimeDir, helpMirrorDirName)
	head, hasHead := helpPublishedHEAD(ctx, mirror, tokenPath, token)
	if !hasHead {
		free, diskErr := helpDiskAvailable(runtimeDir)
		if diskErr != nil || free < helpMinFreeBytes {
			st.LastError = "同步未能开始: free disk is below 2GB"
			return finishEarly(&helpNeverStartedError{msg: st.LastError})
		}
	}
	if st.GitTokenSet && token == "" {
		st.LastError = "git token file is missing"
		if hasHead {
			st.KeptPreviousTree = true
			st.MirrorReady = true
		}
		return finishEarly(nil)
	}
	askpass := ""
	if token != "" {
		var askErr error
		askpass, askErr = prepareHelpAskpass(runtimeDir)
		if askErr != nil {
			st.LastError = "git askpass could not be written"
			if hasHead {
				st.KeptPreviousTree = true
				st.MirrorReady = true
			}
			return finishEarly(nil)
		}
	}
	work := &helpSyncWork{
		path:        path,
		hubTenantID: hubTenantID,
		mirror:      mirror,
		tokenPath:   tokenPath,
		token:       token,
		askpass:     askpass,
		gitURL:      st.GitURL,
		branch:      st.GitBranch,
		hasHead:     hasHead,
		head:        head,
	}
	return work, st, false, nil
}

func (w *helpSyncWork) fetchOrStage(ctx context.Context) helpSyncGit {
	if w.hasHead {
		err := helpFetch(ctx, w.mirror, w.tokenPath, w.gitURL, w.branch, w.token, w.askpass)
		return helpSyncGit{err: err}
	}
	stage, err := stageHelpClone(ctx, w.mirror, w.tokenPath, w.gitURL, w.branch, w.token, w.askpass)
	if err != nil {
		return helpSyncGit{err: err}
	}
	return helpSyncGit{stage: stage}
}

func (w *helpSyncWork) conclude(ctx context.Context, git helpSyncGit) (*helpScheduleFile, error) {
	fresh, readErr := readHelpSchedule(w.path)
	if readErr != nil || fresh == nil || !fresh.Armed {
		git.drop()
		if readErr != nil || fresh == nil {
			return nil, errHelpScheduleNotFound
		}
		return fresh, nil
	}
	if git.err != nil {
		return w.finishHelpSyncError(fresh, git.err)
	}
	var sha string
	var pubErr error
	if w.hasHead {
		sha, pubErr = helpResetPublish(ctx, w.mirror, w.tokenPath, w.branch, w.head, w.token, w.askpass)
	} else if git.stage != nil {
		sha, pubErr = git.stage.publish(ctx, w.tokenPath, w.token, w.askpass)
	} else {
		pubErr = errors.New("help clone produced no tree")
	}
	if pubErr != nil {
		return w.finishHelpSyncError(fresh, pubErr)
	}
	finishHelpSync(fresh, sha)
	persistHelpSync(w.path, fresh, w.token)
	return fresh, nil
}

func (w *helpSyncWork) finishHelpSyncError(st *helpScheduleFile, cause error) (*helpScheduleFile, error) {
	st.LastError = cause.Error()
	st.OK = false
	if w.hasHead {
		st.KeptPreviousTree = true
		st.MirrorReady = true
	} else {
		st.KeptPreviousTree = false
		st.MirrorReady = false
	}
	persistHelpSync(w.path, st, w.token)
	return st, nil
}

func persistHelpSync(path string, st *helpScheduleFile, token string) {
	if st == nil {
		return
	}
	st.SyncPending = false
	st.LastError = scrubHelpSecret(st.LastError, token)
	_ = saveHelpSchedule(path, st)
}

func helpLogSync(hubTenantID string, st *helpScheduleFile, err error, elapsed time.Duration) {
	action := "sync_fail"
	class := "network"
	revision := ""
	ready := false
	armed := false
	switch {
	case errors.Is(err, errHelpSyncNeverStarted):
		action = "sync_not_started"
		class = helpSyncClass(helpSyncLogText(st, err))
	case errors.Is(err, errHelpScheduleNotFound):
		class = "not_found"
	case errors.Is(err, errHelpScheduleNotArmed):
		class = "not_armed"
	case st != nil && !st.Armed:
		class = "not_armed"
	case st != nil && st.OK:
		action = "sync_ok"
		class = "ok"
	default:
		class = helpSyncClass(helpSyncLogText(st, nil))
	}
	if st != nil {
		ready = st.MirrorReady
		armed = st.Armed
		revision = strings.TrimSpace(st.LastSuccessRevision)
		if len(revision) > 12 {
			revision = revision[:12]
		}
	}
	srvTenantID := ""
	if st != nil {
		srvTenantID = strings.TrimSpace(st.SrvTenantID)
	}
	srvLog().Info("[online-help] sync",
		slog.String("action", action),
		slog.String("hub_tenant_id", hubTenantID),
		slog.String("srv_tenant_id", srvTenantID),
		slog.String("employee_id", "maclaw-help"),
		slog.String("class", class),
		slog.String("revision", revision),
		slog.Duration("elapsed", elapsed),
		slog.Bool("mirror_ready", ready),
		slog.Bool("armed", armed))
}

func helpSyncLogText(st *helpScheduleFile, err error) string {
	if st != nil && strings.TrimSpace(st.LastError) != "" {
		return st.LastError
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func helpSyncClass(lastError string) string {
	text := strings.ToLower(lastError)
	switch {
	case strings.Contains(text, "git not found"):
		return "no_git"
	case strings.Contains(text, "disk") || strings.Contains(text, "2gb"):
		return "disk"
	case strings.Contains(text, "connection") || strings.Contains(text, "unreachable") || strings.Contains(text, "refused") || strings.Contains(text, "timeout"):
		return "srv_unreachable"
	case strings.Contains(text, "token") || strings.Contains(text, "auth") || strings.Contains(text, "401") || strings.Contains(text, "403"):
		return "auth"
	case strings.Contains(text, "reset"):
		return "reset_rollback"
	case strings.TrimSpace(text) == "":
		return "ok"
	default:
		return "network"
	}
}

func finishHelpSync(st *helpScheduleFile, sha string) {
	st.MirrorReady = true
	st.OK = true
	st.LastError = ""
	st.LastSuccessRevision = sha
	st.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
	st.KeptPreviousTree = false
	st.Armed = true
}

// helpCloneStage is a clone that has not been swapped onto the published
// mirror. drop removes it when disable wins before publish.
type helpCloneStage struct {
	incoming string
	external string
	mirror   string
}

func stageHelpClone(ctx context.Context, mirror, tokenPath, gitURL, branch, token, askpass string) (*helpCloneStage, error) {
	// A partial, sparse clone keeps the ~1.7GB build/ binaries out of the
	// transfer. An old git (or a remote without filter support) rejects the
	// flags: fall back to a plain shallow clone and keep the old behaviour.
	// A failure later in the pipeline (e.g. the sparse expansion fetching
	// blobs) is an ordinary error and must retry the partial clone, not
	// trigger a multi-GB full one.
	partial := true
	var lastErr error
	for attempt := 0; attempt < helpGitAttempts; attempt++ {
		if attempt > 0 {
			if !helpWaitGitRetry(ctx, attempt) {
				return nil, lastErr
			}
		}
		stage, err := stageHelpCloneOnce(ctx, mirror, tokenPath, gitURL, branch, token, askpass, partial)
		if err == nil {
			return stage, nil
		}
		lastErr = err
		if partial && helpCloneNeedsFullFallback(err) {
			partial = false
			attempt--
			continue
		}
		if ctx.Err() != nil || !helpGitRetryable(err) {
			break
		}
	}
	return nil, lastErr
}

func stageHelpCloneOnce(ctx context.Context, mirror, tokenPath, gitURL, branch, token, askpass string, partial bool) (*helpCloneStage, error) {
	// Stage the clone in a short directory, then swap the work tree onto
	// help-source. Git for Windows rejects a GIT_DIR longer than PATH_MAX-40
	// (~220 bytes). A normal "<runtime>/help-source/.git" crosses that, so
	// the object database lives in a short directory and the work tree's
	// .git file points at it. The published files stay the runtime sibling
	// of workspace, never a directory inside it.
	incoming, err := os.MkdirTemp(os.TempDir(), "hci")
	if err != nil {
		return nil, err
	}
	stage := &helpCloneStage{incoming: incoming, mirror: mirror}
	// --no-tags keeps the shallow clone to the one branch.
	args := append(helpGitNetworkConfigs(), "clone", "--depth", "1", "--single-branch", "--branch", branch, "--no-tags")
	if partial {
		args = append(args, "--filter=blob:none", "--sparse")
	}
	if helpMirrorGitDirTooLong(mirror) {
		external, extErr := helpExternalGitDir(mirror)
		if extErr != nil {
			stage.drop()
			return nil, extErr
		}
		_ = os.RemoveAll(external)
		stage.external = external
		args = append(args, "--separate-git-dir", external)
	}
	args = append(args, gitURL, ".")
	if _, err := helpGit(ctx, incoming, tokenPath, token, askpass, args...); err != nil {
		stage.drop()
		return nil, err
	}
	if partial {
		if err := applyHelpMirrorSparse(ctx, incoming, tokenPath, token, askpass); err != nil {
			stage.drop()
			return nil, err
		}
	}
	return stage, nil
}

// applyHelpMirrorSparse expands the sparse checkout beyond the root-only
// default while keeping helpMirrorSparseExclude out of the work tree. The
// partial clone then fetches only the blobs those paths need. Config is
// flipped off cone mode before the patterns file is written: --sparse leaves
// cone=true behind, and cone mode owns (rewrites) that file.
func applyHelpMirrorSparse(ctx context.Context, dir, tokenPath, token, askpass string) error {
	gitDir, err := helpGitDir(dir)
	if err != nil {
		return err
	}
	if _, err := helpGit(ctx, dir, tokenPath, token, askpass, "config", "core.sparseCheckout", "true"); err != nil {
		return err
	}
	if _, err := helpGit(ctx, dir, tokenPath, token, askpass, "config", "core.sparseCheckoutCone", "false"); err != nil {
		return err
	}
	info := filepath.Join(gitDir, "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return err
	}
	patterns := "/*\n!/" + helpMirrorSparseExclude + "/\n"
	if err := os.WriteFile(filepath.Join(info, "sparse-checkout"), []byte(patterns), 0o644); err != nil {
		return err
	}
	_, err = helpGit(ctx, dir, tokenPath, token, askpass, "read-tree", "-mu", "HEAD")
	return err
}

// helpCloneNeedsFullFallback reports a clone that failed only because the
// remote or the local git cannot do partial clones. Capability rejections
// always name the offending flag; a network error never does.
func helpCloneNeedsFullFallback(err error) bool {
	text := strings.ToLower(err.Error())
	if !strings.Contains(text, "filter") && !strings.Contains(text, "sparse") {
		return false
	}
	for _, marker := range []string{"not supported", "unsupported", "unknown option", "not recognized", "invalid filter"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// helpGitRetryable rejects failures a retry cannot heal: missing repository,
// rejected credentials, or a branch that does not exist. HTTP status markers
// are anchored ("returned error: 403") so a port number like 4031 in a
// connect error never reads as a permanent rejection.
func helpGitRetryable(err error) bool {
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"repository not found", "not found", "could not read username", "authentication failed",
		"invalid username or password", "permission denied", "couldn't find remote ref",
		"terminal prompts disabled", "returned error: 401", "returned error: 403",
		"401 unauthorized", "403 forbidden", "does not appear to be a git repository",
	} {
		if strings.Contains(text, marker) {
			return false
		}
	}
	return true
}

func helpWaitGitRetry(ctx context.Context, attempt int) bool {
	delay := helpGitRetryDelay(attempt)
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *helpCloneStage) drop() {
	if s == nil {
		return
	}
	if s.incoming != "" {
		_ = os.RemoveAll(s.incoming)
		s.incoming = ""
	}
	if s.external != "" {
		_ = os.RemoveAll(s.external)
		s.external = ""
	}
}

func (s *helpCloneStage) publish(ctx context.Context, tokenPath, token, askpass string) (string, error) {
	if s == nil {
		return "", errors.New("help clone produced no tree")
	}
	if err := replaceHelpDir(s.incoming, s.mirror); err != nil {
		s.drop()
		return "", err
	}
	// incoming was renamed onto the mirror. A later drop must not delete it
	// or the external object database the published gitfile points at.
	s.incoming = ""
	s.external = ""
	return helpRevParse(ctx, s.mirror, tokenPath, token, askpass)
}

// helpMirrorGitDirTooLong reports whether "<mirror>/.git" would trip Git for
// Windows' strlen(GIT_DIR) > PATH_MAX-40 check. 180 leaves room for the
// extra bytes that check counts.
func helpMirrorGitDirTooLong(mirror string) bool {
	abs, err := filepath.Abs(filepath.Join(mirror, ".git"))
	if err != nil {
		abs = filepath.Join(mirror, ".git")
	}
	return len(abs) > 180
}

// helpExternalGitDir is a short, stable object-database path for one mirror.
// The work tree stays at the mirror; only this directory holds .git data.
func helpExternalGitDir(mirror string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cache) == "" {
		cache = os.TempDir()
	}
	sum := sha256.Sum256([]byte(filepath.Clean(mirror)))
	dir := filepath.Join(cache, "maclaw-help-git", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// helpGitDir resolves the object database for a published mirror. A normal
// clone stores it in "<mirror>/.git". A long Windows path stores a gitfile
// there whose "gitdir:" line points at helpExternalGitDir.
func helpGitDir(mirror string) (string, error) {
	p := filepath.Join(mirror, ".git")
	info, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return p, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
	const prefix = "gitdir:"
	if len(line) < len(prefix) || !strings.EqualFold(line[:len(prefix)], prefix) {
		return "", errors.New("help mirror gitdir is unreadable")
	}
	dir := strings.TrimSpace(line[len(prefix):])
	if dir == "" {
		return "", errors.New("help mirror gitdir is empty")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(mirror, filepath.FromSlash(dir))
	}
	return filepath.Clean(dir), nil
}

func helpFetch(ctx context.Context, mirror, tokenPath, gitURL, branch, token, askpass string) error {
	if _, err := helpGit(ctx, mirror, tokenPath, token, askpass, "remote", "set-url", "origin", gitURL); err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < helpGitAttempts; attempt++ {
		if attempt > 0 && !helpWaitGitRetry(ctx, attempt) {
			return lastErr
		}
		fetchArgs := append(helpGitNetworkConfigs(), "fetch", "--depth", "1", "--no-tags", "origin", branch)
		_, err := helpGit(ctx, mirror, tokenPath, token, askpass, fetchArgs...)
		if err == nil {
			return nil
		}
		lastErr = err
		if ctx.Err() != nil || !helpGitRetryable(err) {
			break
		}
	}
	return lastErr
}

func helpResetPublish(ctx context.Context, mirror, tokenPath, branch, prev, token, askpass string) (string, error) {
	if _, err := helpGit(ctx, mirror, tokenPath, token, askpass, "reset", "--hard", "origin/"+branch); err != nil {
		_, _ = helpGit(ctx, mirror, tokenPath, token, askpass, "reset", "--hard", prev)
		return prev, err
	}
	sha, err := helpRevParse(ctx, mirror, tokenPath, token, askpass)
	if err != nil {
		_, _ = helpGit(ctx, mirror, tokenPath, token, askpass, "reset", "--hard", prev)
		return prev, err
	}
	return sha, nil
}

func helpRevParse(ctx context.Context, dir, tokenPath, token, askpass string) (string, error) {
	out, err := helpGit(ctx, dir, tokenPath, token, askpass, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", errors.New("git rev-parse returned an empty HEAD")
	}
	return sha, nil
}

func helpPublishedHEAD(ctx context.Context, mirror, tokenPath, token string) (string, bool) {
	if _, err := helpGitDir(mirror); err != nil {
		return "", false
	}
	askpass := ""
	if token != "" {
		askpass, _ = prepareHelpAskpass(filepath.Dir(tokenPath))
	}
	sha, err := helpRevParse(ctx, mirror, tokenPath, token, askpass)
	if err != nil || sha == "" {
		return "", false
	}
	return sha, true
}

func helpGit(ctx context.Context, dir, tokenPath, token, askpass string, args ...string) (string, error) {
	bin, err := helpGitLookPath("git")
	if err != nil {
		return "", errors.New("git not found")
	}
	cmd := exec.CommandContext(ctx, bin, helpGitArgs(args...)...)
	cmd.Dir = dir
	cmd.Env = helpGitEnviron(askpass, tokenPath)
	hideHelpGitWindow(cmd)
	out, err := cmd.CombinedOutput()
	text := scrubHelpSecret(strings.TrimSpace(string(out)), token)
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, errors.New(text)
	}
	return text, nil
}

func helpGitEnviron(askpass, tokenPath string) []string {
	deny := map[string]struct{}{
		"GIT_DIR": {}, "GIT_WORK_TREE": {}, "GIT_ASKPASS": {}, "SSH_ASKPASS": {},
		"GIT_TERMINAL_PROMPT": {}, "GCM_INTERACTIVE": {}, "MACLAW_HELP_GIT_TOKEN_FILE": {},
	}
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if _, skip := deny[key]; skip {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	if askpass != "" {
		env = append(env,
			"GIT_ASKPASS="+askpass,
			"SSH_ASKPASS="+askpass,
			"MACLAW_HELP_GIT_TOKEN_FILE="+tokenPath,
		)
	}
	return env
}

func prepareHelpAskpass(runtimeDir string) (string, error) {
	path := filepath.Join(runtimeDir, helpAskpassName)
	const script = "#!/bin/sh\ncase \"$1\" in\n*[Uu]sername*) printf '%s\\n' 'x-access-token' ;;\n*) cat \"$MACLAW_HELP_GIT_TOKEN_FILE\" ;;\nesac\n"
	if err := writeHelpBytes(path, []byte(script), 0o700); err != nil {
		return "", err
	}
	return path, nil
}

func helpToken(tokenPath string, want bool) string {
	if !want {
		return ""
	}
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func scrubHelpSecret(text, token string) string {
	text = strings.TrimSpace(text)
	if token != "" {
		text = strings.ReplaceAll(text, token, "[redacted]")
	}
	if len(text) > 500 {
		text = text[:500]
	}
	return text
}

func replaceHelpDir(src, dst string) error {
	backup := dst + ".bak"
	_ = os.RemoveAll(backup)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, backup); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		// Temp and the data root can sit on different volumes. Copy the
		// work tree across, then drop the stage directory.
		if copyErr := copyHelpDir(src, dst); copyErr != nil {
			_ = os.RemoveAll(dst)
			_ = os.Rename(backup, dst)
			return err
		}
		_ = os.RemoveAll(src)
	}
	_ = os.RemoveAll(backup)
	return nil
}

func copyHelpDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}

func helpSchedulePaths(dataRoot string) []string {
	pattern := filepath.Join(dataRoot, "tenants", "*", "users", "*", "instances", "*", helpScheduleFileName)
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	return matches
}

func findHelpSchedule(dataRoot, hubTenantID string) (string, *helpScheduleFile, error) {
	hubTenantID = strings.TrimSpace(hubTenantID)
	if hubTenantID == "" {
		return "", nil, errHelpScheduleNotFound
	}
	for _, path := range helpSchedulePaths(dataRoot) {
		st, err := readHelpSchedule(path)
		if err != nil || st == nil {
			continue
		}
		if strings.TrimSpace(st.HubTenantID) == hubTenantID {
			return path, st, nil
		}
	}
	return "", nil, errHelpScheduleNotFound
}

func readHelpSchedule(path string) (*helpScheduleFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st helpScheduleFile
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func saveHelpSchedule(path string, st *helpScheduleFile) error {
	if st == nil {
		return errors.New("missing help schedule")
	}
	if st.IntervalSec <= 0 {
		st.IntervalSec = int(helpScheduleDelay(st.HubTenantID) / time.Second)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeHelpBytes(path, raw, 0o600)
}

func writeHelpBytes(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	_ = os.Remove(path)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func validateHelpGitRemote(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return errors.New("invalid git remote")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid git remote")
	}
	return nil
}

func validateHelpGitBranch(branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" || strings.Contains(branch, "..") || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return errors.New("invalid git branch")
	}
	if strings.ContainsAny(branch, " \t\r\n\\") {
		return errors.New("invalid git branch")
	}
	for _, r := range branch {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '/' || r == '-':
		default:
			return errors.New("invalid git branch")
		}
	}
	return nil
}

func helpPathInside(root, target string) bool {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func (s *HTTPServer) helpInstanceRuntimeDir(ctx context.Context, instanceID string) (string, string, error) {
	instanceID = strings.TrimSpace(instanceID)
	if s == nil || s.svc == nil || instanceID == "" {
		return "", "", agentservice.ErrInstanceNotFound
	}
	tenants, err := s.svc.ListTenants(ctx, agentservice.ListTenantsInput{})
	if err != nil {
		return "", "", err
	}
	for _, tenant := range tenants {
		users, err := s.svc.ListUsers(ctx, tenant.ID, agentservice.ListUsersAdminInput{})
		if err != nil {
			return "", "", err
		}
		for _, user := range users {
			instances, err := s.svc.ListInstances(ctx, agentservice.Principal{TenantID: tenant.ID, UserID: user.ID})
			if err != nil {
				return "", "", err
			}
			for _, inst := range instances {
				if inst.ID != instanceID {
					continue
				}
				dir := strings.TrimSpace(inst.RuntimeDir)
				if dir == "" || !helpPathInside(s.svc.DataRoot(), dir) {
					return "", "", fmt.Errorf("instance runtime dir is outside the data root")
				}
				return dir, tenant.ID, nil
			}
		}
	}
	return "", "", agentservice.ErrInstanceNotFound
}

func (s *HTTPServer) handleHelpSourceReady(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"tools_ready": agentservice.OnlineHelpToolProfileReady(),
		"worker":      true,
	})
}

func (s *HTTPServer) handleHelpScheduleGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("hubTenantID"))
	_, st, err := findHelpSchedule(s.svc.DataRoot(), id)
	if err != nil || st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "schedule not found"})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *HTTPServer) handleHelpScheduleDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("hubTenantID"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hub tenant id is required"})
		return
	}
	// Stop the timer before taking the tenant lock. Clone and fetch do not
	// hold that lock; a publish still inside it must not keep the timer
	// armed until git returns.
	cancelHelpTimer(id)
	mu := helpTenantLock(id)
	mu.Lock()
	defer mu.Unlock()
	path, st, err := findHelpSchedule(s.svc.DataRoot(), id)
	if err != nil || st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "schedule not found"})
		return
	}
	st.Armed = false
	st.SyncPending = false
	if err := saveHelpSchedule(path, st); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "schedule could not be saved"})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *HTTPServer) handleHelpSchedulePut(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("hubTenantID"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hub tenant id is required"})
		return
	}
	var body helpScheduleRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := validateHelpGitRemote(body.GitURL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := validateHelpGitBranch(body.GitBranch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(body.InstanceID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "instance_id is required"})
		return
	}
	runtimeDir, srvTenantID, err := s.helpInstanceRuntimeDir(r.Context(), body.InstanceID)
	if err != nil {
		if errors.Is(err, agentservice.ErrInstanceNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "instance lookup failed"})
		return
	}
	arm := true
	if body.Armed != nil {
		arm = *body.Armed
	}
	mu := helpTenantLock(id)
	mu.Lock()
	path := filepath.Join(runtimeDir, helpScheduleFileName)
	st := &helpScheduleFile{}
	if prevPath, prev, findErr := findHelpSchedule(s.svc.DataRoot(), id); findErr == nil && prev != nil {
		st = prev
		if filepath.Clean(prevPath) != filepath.Clean(path) {
			_ = os.Remove(prevPath)
		}
	}
	st.HubTenantID = id
	st.SrvTenantID = strings.TrimSpace(srvTenantID)
	st.InstanceID = strings.TrimSpace(body.InstanceID)
	st.GitURL = strings.TrimSpace(body.GitURL)
	st.GitBranch = strings.TrimSpace(body.GitBranch)
	st.Armed = arm
	tokenPath := filepath.Join(runtimeDir, helpTokenFileName)
	if body.GitToken != nil {
		token := strings.TrimSpace(*body.GitToken)
		if token == "" {
			_ = os.Remove(tokenPath)
			st.GitTokenSet = false
		} else if err := writeHelpBytes(tokenPath, []byte(token+"\n"), 0o600); err != nil {
			mu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "git token could not be saved"})
			return
		} else {
			st.GitTokenSet = true
		}
	}
	if !arm {
		st.SyncPending = false
		if err := saveHelpSchedule(path, st); err != nil {
			mu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "schedule could not be saved"})
			return
		}
		mu.Unlock()
		cancelHelpTimer(id)
		writeJSON(w, http.StatusOK, st)
		return
	}
	// Saving a new remote or token must not start a clone. The file is what
	// the next timer tick and the explicit sync read.
	if body.Sync != nil && !*body.Sync {
		st.SyncPending = false
		if err := saveHelpSchedule(path, st); err != nil {
			mu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "schedule could not be saved"})
			return
		}
		mu.Unlock()
		if !HelpScheduleTimerArmed(id) {
			armHelpScheduleTimer(s.svc.DataRoot(), id)
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	st.SyncPending = true
	st.OK = false
	if err := saveHelpSchedule(path, st); err != nil {
		mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "schedule could not be saved"})
		return
	}
	mu.Unlock()
	armHelpScheduleTimer(s.svc.DataRoot(), id)

	dataRoot := s.svc.DataRoot()
	done := make(chan struct{})
	go func() {
		defer close(done)
		syncCtx, cancel := helpSyncContext()
		defer cancel()
		_, _ = RunHelpSync(syncCtx, dataRoot, id)
	}()
	timer := time.NewTimer(helpPutSyncWait)
	select {
	case <-done:
		timer.Stop()
	case <-timer.C:
	case <-r.Context().Done():
		timer.Stop()
	}
	_, current, readErr := findHelpSchedule(dataRoot, id)
	if readErr != nil || current == nil {
		writeJSON(w, http.StatusOK, st)
		return
	}
	writeJSON(w, http.StatusOK, current)
}

// helpSyncOutcome carries the detached fetch result back to the sync handler.
type helpSyncOutcome struct {
	st  *helpScheduleFile
	err error
}

// writeHelpSyncOutcome answers with the finished sync under the same contract
// the synchronous handler used to have.
func writeHelpSyncOutcome(w http.ResponseWriter, out helpSyncOutcome) {
	st := out.st
	if errors.Is(out.err, errHelpScheduleNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "schedule not found"})
		return
	}
	if errors.Is(out.err, errHelpScheduleNotArmed) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "schedule is not armed"})
		return
	}
	if errors.Is(out.err, errHelpSyncNeverStarted) {
		msg := out.err.Error()
		ready := false
		rev := ""
		kept := false
		if st != nil {
			if strings.TrimSpace(st.LastError) != "" {
				msg = st.LastError
			}
			ready = st.MirrorReady
			rev = st.LastSuccessRevision
			kept = st.KeptPreviousTree
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":                    false,
			"code":                  "mirror_sync_failed",
			"error":                 msg,
			"last_error":            msg,
			"mirror_ready":          ready,
			"kept_previous_tree":    kept,
			"last_success_revision": rev,
		})
		return
	}
	if out.err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok":    false,
			"code":  "mirror_sync_failed",
			"error": scrubHelpSecret(out.err.Error(), ""),
		})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *HTTPServer) handleHelpScheduleSync(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("hubTenantID"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hub tenant id is required"})
		return
	}
	if !decodeEmptyObject(w, r) {
		return
	}
	dataRoot := s.svc.DataRoot()
	// A missing or disarmed schedule answers now: Hub rearms on the 404.
	path, snapshot, snapErr := findHelpSchedule(dataRoot, id)
	if snapErr != nil || snapshot == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "schedule not found"})
		return
	}
	if !snapshot.Armed {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "schedule is not armed"})
		return
	}
	// The fetch runs detached from this request: a first clone takes minutes,
	// and the Hub client used to cut off both the response and — through
	// r.Context() — the clone itself. helpPutSyncWait still answers fast syncs
	// with their final state; a slower one reports sync_pending and the Hub
	// polls the schedule GET (same shape as the PUT handler).
	snapshot.SyncPending = true
	snapshot.OK = false
	_ = saveHelpSchedule(path, snapshot)
	done := make(chan helpSyncOutcome, 1)
	go func() {
		syncCtx, cancel := helpSyncContext()
		defer cancel()
		st, err := RunHelpSync(syncCtx, dataRoot, id)
		done <- helpSyncOutcome{st: st, err: err}
	}()
	select {
	case out := <-done:
		writeHelpSyncOutcome(w, out)
	case <-time.After(helpPutSyncWait):
		_, current, readErr := findHelpSchedule(dataRoot, id)
		if readErr != nil || current == nil {
			writeJSON(w, http.StatusOK, snapshot)
			return
		}
		writeJSON(w, http.StatusOK, current)
	case <-r.Context().Done():
		// The caller gave up; the detached fetch keeps running. A last read
		// still serves whatever state the file holds.
		_, current, readErr := findHelpSchedule(dataRoot, id)
		if readErr != nil || current == nil {
			writeJSON(w, http.StatusOK, snapshot)
			return
		}
		writeJSON(w, http.StatusOK, current)
	}
}

func decodeEmptyObject(w http.ResponseWriter, r *http.Request) bool {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read request body"})
		return false
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return true
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var extra struct{}
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return false
	}
	return true
}
