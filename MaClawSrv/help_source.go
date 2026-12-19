package main

import (
	"bytes"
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
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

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
	helpDocTokenFileName = "help-doc-git-token"
	helpMirrorDirName    = agentservice.OnlineHelpMirrorDirName
	helpDocsMirrorName   = agentservice.OnlineHelpDocsDirName
	helpAskpassName      = "help-askpass"
	helpMinFreeBytes     = 2 << 30
)

// helpDocsDefaultGitURL is the documentation repository cloned beside the
// source mirror when the schedule names no other remote. The Hub admin page
// stores a per-tenant remote; this default only covers a schedule that has
// none. An empty default disables the second mirror (tests use that so a
// suite never clones from the internet).
var (
	helpDocsDefaultGitURL    = "https://github.com/rapidai/maclaw-doc"
	helpDocsDefaultGitBranch = "main"
)

// helpDocsEffectiveGit resolves the documentation remote for one schedule.
// A per-tenant remote wins; an empty one uses the deployment default. An
// empty URL disables the documentation mirror.
func helpDocsEffectiveGit(st *helpScheduleFile) (string, string) {
	if st == nil {
		return "", ""
	}
	gitURL := strings.TrimSpace(st.DocGitURL)
	if gitURL == "" {
		gitURL = strings.TrimSpace(helpDocsDefaultGitURL)
	}
	branch := strings.TrimSpace(st.DocGitBranch)
	if branch == "" {
		branch = strings.TrimSpace(helpDocsDefaultGitBranch)
	}
	if branch == "" {
		branch = "main"
	}
	return gitURL, branch
}

// helpGitLookPath, helpDiskAvailable, and helpGitObserveArgs are test seams.
// Production leaves the observer nil. helpSyncPendingAfterRead runs after an
// explicit sync has the schedule in hand and before that sync writes it, so
// a test can prove the tenant lock covers both.
var (
	helpGitLookPath          = exec.LookPath
	helpDiskAvailable        = archiveutil.AvailableBytes
	helpGitObserveArgs       func([]string)
	helpSyncPendingAfterRead func()
	// helpDocsPendingBeforeHEAD runs after the docs sync has marked the
	// schedule pending and before the HEAD probe. The probe is git, and the
	// source sync has already cleared the flag; a reader in that gap would
	// treat a still-running sync as finished.
	helpDocsPendingBeforeHEAD func()
	// helpGitSupportsProtocolV2 is a seam too: the answer depends on the
	// git installed on the machine, so a test has to be able to pretend
	// the machine runs an older git.
	helpGitSupportsProtocolV2 = helpGitProbeProtocolV2

	errHelpScheduleNotFound = errors.New("schedule not found")
	errHelpScheduleNotArmed = errors.New("schedule is not armed")
	errHelpSyncNeverStarted = errors.New("sync never started")
	helpPutSyncWait         = 10 * time.Second
	// 60min has to fit a slow first clone plus its retries (source without
	// the build outputs can still take tens of minutes on a thin link). The
	// tenant lock is released while git runs, so a long ceiling blocks
	// nothing but the sync itself.
	helpSyncDetachTimeout = 60 * time.Minute
	// helpGitAttempts bounds one transfer retried after a transient network
	// failure. A truncated pack is not always retried at the same size: a
	// directory whose pack dies mid-transfer is split into its children.
	helpGitAttempts = 5
	// helpMirrorSplitDepth caps that split. Past it, a still-truncated
	// transfer is retried as-is (a single blob cannot be split).
	helpMirrorSplitDepth = 8
	// helpMirrorSparseExclude is left out of the mirror work tree. The product
	// repository commits every build output under build/ (~1.7GB of binaries);
	// a help mirror answers from source and never reads them, while one pack
	// that size is what dies mid-transfer with "curl 18 ... early EOF".
	helpMirrorSparseExclude = "build"
	// helpHTTPPostBuffer is the largest smart-HTTP *request* git will send
	// without Transfer-Encoding: chunked. Git's default is 1MiB. Clone and
	// fetch requests are a few kilobytes, so 8MiB keeps them unchunked
	// without the 500MiB buffer some git versions allocate for the whole
	// process. This does not bound the pack in the response. "curl 18 /
	// early EOF" is that response being closed, which is why blobs are
	// fetched one directory at a time.
	helpHTTPPostBuffer    = "8388608"
	helpHTTPLowSpeedLimit = "1000"
	helpHTTPLowSpeedTime  = "180"
)

// helpGitRetryDelay is the pause before attempt N (1-based). A var so tests
// do not sleep through the backoff.
var helpGitRetryDelay = func(attempt int) time.Duration {
	delays := []time.Duration{
		2 * time.Second,
		5 * time.Second,
		15 * time.Second,
		30 * time.Second,
		45 * time.Second,
	}
	if attempt <= 1 {
		return delays[0]
	}
	if attempt >= len(delays) {
		return delays[len(delays)-1]
	}
	return delays[attempt-1]
}

// helpGitNetworkConfigs tunes the HTTP transport for large mirror transfers
// over unstable links. HTTP/1.1 sidesteps the HTTP/2 stream resets some
// proxies inject into GitHub transfers, and the low-speed abort turns a
// silently hung connection into a retryable failure instead of burning the
// whole sync ceiling. The post buffer only decides whether the request is
// chunked; see helpHTTPPostBuffer. Non-HTTP transports ignore these keys.
// The returned slice is always fresh, so callers may append to it.
//
// These -c flags apply only to the git process we spawn. A later promisor
// fetch (missing blobs during checkout) is a nested git that reads the
// repository config, so persistHelpGitTransport writes the same keys there.
func helpGitNetworkConfigs() []string {
	configs := []string{
		"-c", "http.version=HTTP/1.1",
		"-c", "http.postBuffer=" + helpHTTPPostBuffer,
		"-c", "http.lowSpeedLimit=" + helpHTTPLowSpeedLimit,
		"-c", "http.lowSpeedTime=" + helpHTTPLowSpeedTime,
	}
	// protocol.version=2 needs git 2.18 or newer. An older git refuses the
	// value outright - "fatal: unknown value for config
	// 'protocol.version': 2" - and every fetch dies before it starts, so
	// the mirror never advances.
	if helpGitSupportsProtocolV2() {
		configs = append(configs, "-c", "protocol.version=2")
	}
	return configs
}

// helpGitProbeProtocolV2 asks the local git whether it understands
// protocol.version=2. The answer is read once per process: the version
// cannot change under a running service.
//
// The probe asks for the real git on purpose. helpGitLookPath is a test
// seam that points at the test binary, and asking that binary for its
// version would run the whole suite again.
var (
	helpGitProtocolV2Once sync.Once
	helpGitProtocolV2OK   bool
)

func helpGitProbeProtocolV2() bool {
	helpGitProtocolV2Once.Do(func() {
		bin, err := exec.LookPath("git")
		if err != nil {
			return
		}
		out, err := exec.Command(bin, "version").Output()
		if err != nil {
			return
		}
		helpGitProtocolV2OK = helpGitVersionSupportsProtocolV2(string(out))
	})
	return helpGitProtocolV2OK
}

// helpGitVersionSupportsProtocolV2 parses the output of "git version"
// ("git version 2.17.1", "git version 2.39.3 (Apple Git-145)"). Git
// learned protocol.version in 2.18, where v2 was still experimental; it
// became the default in 2.26. Ubuntu 18.04 ships git 2.17.1, which is
// exactly the version that rejects the value.
func helpGitVersionSupportsProtocolV2(out string) bool {
	for _, field := range strings.Fields(out) {
		if field == "" || field[0] < '0' || field[0] > '9' {
			continue
		}
		parts := strings.SplitN(field, ".", 3)
		if len(parts) < 2 {
			return false
		}
		major, err := strconv.Atoi(parts[0])
		if err != nil {
			return false
		}
		minor, err := strconv.Atoi(parts[1])
		if err != nil {
			return false
		}
		if major > 2 {
			return true
		}
		return major == 2 && minor >= 18
	}
	return false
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
	// The documentation mirror (help-docs) is a second read-only clone. Its
	// state is reported beside the source mirror so one bad repo cannot hide
	// the other: a finished source sync still publishes while docs retries.
	DocGitURL              string `json:"doc_git_url,omitempty"`
	DocGitBranch           string `json:"doc_git_branch,omitempty"`
	DocGitTokenSet         bool   `json:"doc_git_token_set,omitempty"`
	DocOK                  bool   `json:"doc_ok,omitempty"`
	DocMirrorReady         bool   `json:"doc_mirror_ready,omitempty"`
	DocKeptPreviousTree    bool   `json:"doc_kept_previous_tree,omitempty"`
	DocLastError           string `json:"doc_last_error,omitempty"`
	DocLastSuccessRevision string `json:"doc_last_success_revision,omitempty"`
	DocLastSyncAt          string `json:"doc_last_sync_at,omitempty"`
}

type helpScheduleRequest struct {
	InstanceID string  `json:"instance_id"`
	GitURL     string  `json:"git_url"`
	GitBranch  string  `json:"git_branch"`
	Armed      *bool   `json:"armed"`
	GitToken   *string `json:"git_token"`
	// The documentation mirror's own remote and token. An empty remote uses
	// the deployment default; an empty branch uses the default branch.
	DocGitURL    string  `json:"doc_git_url"`
	DocGitBranch string  `json:"doc_git_branch"`
	DocGitToken  *string `json:"doc_git_token"`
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

// helpTenantRunMus serializes whole sync runs per tenant. It is separate from
// helpTenantLock on purpose: the run lock spans git, while the schedule lock
// must stay free so DELETE can disarm a sync that is still cloning.
var helpTenantRunMus sync.Map

func helpTenantRunLock(id string) *sync.Mutex {
	v, _ := helpTenantRunMus.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// helpGitArgs prefixes every srv git invocation so a hook in the mirror
// cannot run. The token is never one of these arguments.
func helpGitArgs(args ...string) []string {
	full := make([]string, 0, len(args)+10)
	full = append(full,
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "credential.helper=",
		"-c", "core.longpaths=true",
		"-c", "core.autocrlf=false",
		"-c", "submodule.recurse=false",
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
	agentservice.SetOnlineHelpSharedRoot(dataRoot)
	migrateHelpSchedules(dataRoot)
	clearStaleHelpSyncPending(dataRoot)
	st, err := readHelpSchedule(helpSharedSchedulePath(dataRoot))
	if err != nil || st == nil || !st.Armed {
		return
	}
	armHelpScheduleTimer(dataRoot, helpSharedScheduleID)
}

// clearStaleHelpSyncPending drops a sync_pending flag left by a process that
// is no longer running. The admin page treats that flag as a live clone and
// disables Sync until the next timer tick, which is about a day away.
func clearStaleHelpSyncPending(dataRoot string) {
	mu := helpTenantLock(helpSharedScheduleID)
	mu.Lock()
	defer mu.Unlock()
	path := helpSharedSchedulePath(dataRoot)
	st, err := readHelpSchedule(path)
	if err != nil || st == nil || !st.SyncPending {
		return
	}
	st.SyncPending = false
	_ = saveHelpSchedule(path, st)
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
	// One clone at a time. A second timer tick or sync request returns the
	// in-flight pending state and does not start another clone when this one
	// ends. DELETE still takes the tenant lock below, so disarming is never
	// blocked by a running git.
	runMu := helpTenantRunLock(helpSharedScheduleID)
	if !runMu.TryLock() {
		st, readErr := readHelpSchedule(helpSharedSchedulePath(dataRoot))
		if readErr != nil || st == nil {
			return &helpScheduleFile{HubTenantID: helpSharedScheduleID, Armed: true, SyncPending: true}, nil
		}
		st.SyncPending = true
		return st, nil
	}
	defer runMu.Unlock()
	// A sync queued behind another one may belong to a shutdown or a request
	// that already gave up; do not start a fresh clone for a dead context.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	st, err = runHelpSourceSync(ctx, dataRoot, hubTenantID)
	if err != nil || st == nil || !st.Armed {
		return st, err
	}
	if gitURL, _ := helpDocsEffectiveGit(st); gitURL == "" {
		return st, err
	}
	// Source success clears sync_pending. The docs HEAD probe is the next
	// slow step, and the sync answer treats a clear flag as finished.
	// Keep the flag up without clearing the source result.
	if pending := keepHelpSyncPending(dataRoot); pending != nil {
		st = pending
	}
	// The documentation mirror is a second read-only tree beside the source.
	// Its failure never unpublishes the source tree: each repo keeps its own
	// published state, and the Hub reports both.
	if docSt := runHelpDocsSync(ctx, dataRoot, hubTenantID); docSt != nil {
		st = docSt
	}
	return st, nil
}

// runHelpSourceSync is the product repository fetch. The tenant lock covers
// the schedule file and the publish decision only; clone and fetch run
// outside it so DELETE can disarm and stop the timer while git still runs.
func runHelpSourceSync(ctx context.Context, dataRoot, hubTenantID string) (*helpScheduleFile, error) {
	mu := helpTenantLock(helpSharedScheduleID)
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

// helpDocsSyncWork captures the documentation mirror inputs under the tenant
// lock. The schedule struct is re-read before publish, exactly like the
// source mirror, so a concurrent DELETE drops the staged clone.
type helpDocsSyncWork struct {
	dataRoot  string
	path      string
	mirror    string
	tokenPath string
	token     string
	askpass   string
	gitURL    string
	branch    string
	hasHead   bool
	head      string
}

// sameHelpGitHost reports two remotes on one host. The docs mirror reuses
// the source token only there: sending a GitHub token to another host would
// leak it to a server that never needed it.
func sameHelpGitHost(a, b string) bool {
	ua, err := url.Parse(strings.TrimSpace(a))
	if err != nil {
		return false
	}
	ub, err := url.Parse(strings.TrimSpace(b))
	if err != nil {
		return false
	}
	return ua.Host != "" && strings.EqualFold(ua.Host, ub.Host)
}

func beginHelpDocsSync(ctx context.Context, dataRoot, hubTenantID string) (*helpDocsSyncWork, *helpScheduleFile, bool) {
	path, st, err := findHelpSchedule(dataRoot, hubTenantID)
	if err != nil || st == nil || !st.Armed {
		return nil, st, true
	}
	gitURL, branch := helpDocsEffectiveGit(st)
	if gitURL == "" {
		return nil, st, true
	}
	runtimeDir := helpSharedSecretsDir(dataRoot)
	tokenPath := filepath.Join(runtimeDir, helpTokenFileName)
	docTokenPath := filepath.Join(runtimeDir, helpDocTokenFileName)
	finishEarly := func(retErr string) (*helpDocsSyncWork, *helpScheduleFile, bool) {
		if retErr != "" {
			st.DocLastError = retErr
			st.DocOK = false
			if st.DocMirrorReady {
				st.DocKeptPreviousTree = true
			}
		}
		st.SyncPending = false
		_ = saveHelpSchedule(path, st)
		return nil, st, true
	}
	// A configured docs token wins. Otherwise a docs remote on the source
	// repository's host reuses the source token; a different host never sees
	// it.
	token := ""
	switch {
	case st.DocGitTokenSet:
		token = helpToken(docTokenPath, true)
		if token == "" {
			return finishEarly("doc git token file is missing")
		}
		tokenPath = docTokenPath
	case sameHelpGitHost(st.GitURL, gitURL):
		token = helpToken(tokenPath, st.GitTokenSet)
		if st.GitTokenSet && token == "" {
			return finishEarly("git token file is missing")
		}
	}
	askpass := ""
	if token != "" {
		var askErr error
		askpass, askErr = prepareHelpAskpass(runtimeDir)
		if askErr != nil {
			return finishEarly("git askpass could not be written")
		}
	}
	mirror := helpGitMirrorDir(dataRoot, "docs")
	// A different repository cannot be fetched into the old clone. Drop that
	// work mirror and the revision that names its commit before the probe,
	// so a failed clone is not reported as this remote already published.
	if retireHelpMirrorForNewRemote(ctx, mirror, tokenPath, token, gitURL, branch) {
		st.DocMirrorReady = false
		st.DocKeptPreviousTree = false
		st.DocLastSuccessRevision = ""
		st.DocLastError = ""
		st.DocLastSyncAt = ""
	}
	st.SyncPending = true
	_ = saveHelpSchedule(path, st)
	if helpDocsPendingBeforeHEAD != nil {
		helpDocsPendingBeforeHEAD()
	}
	head, hasHead := helpPublishedHEAD(ctx, mirror, tokenPath, token)
	return &helpDocsSyncWork{
		dataRoot:  dataRoot,
		path:      path,
		mirror:    mirror,
		tokenPath: tokenPath,
		token:     token,
		askpass:   askpass,
		gitURL:    gitURL,
		branch:    branch,
		hasHead:   hasHead,
		head:      head,
	}, st, false
}

func (w *helpDocsSyncWork) fetchOrStage(ctx context.Context) helpSyncGit {
	if w.hasHead {
		return helpSyncGit{err: helpFetch(ctx, w.mirror, w.tokenPath, w.gitURL, w.branch, w.token, w.askpass)}
	}
	// Documentation has no build outputs to exclude, so it keeps a plain
	// partial clone with an empty sparse list.
	stage, err := stageHelpClone(ctx, w.mirror, w.tokenPath, w.gitURL, w.branch, w.token, w.askpass, "")
	if err != nil {
		return helpSyncGit{err: err}
	}
	return helpSyncGit{stage: stage}
}

func (w *helpDocsSyncWork) conclude(ctx context.Context, git helpSyncGit) *helpScheduleFile {
	fresh, readErr := readHelpSchedule(w.path)
	if readErr != nil || fresh == nil || !fresh.Armed {
		git.drop()
		return fresh
	}
	if git.err != nil {
		return w.finishError(fresh, git.err)
	}
	var sha string
	var pubErr error
	if w.hasHead {
		sha, pubErr = helpResetPublish(ctx, w.mirror, w.tokenPath, w.branch, w.head, w.token, w.askpass, "")
	} else if git.stage != nil {
		sha, pubErr = git.stage.publish(ctx, w.tokenPath, w.token, w.askpass)
	} else {
		pubErr = errors.New("help docs clone produced no tree")
	}
	if pubErr != nil {
		return w.finishError(fresh, pubErr)
	}
	if err := publishHelpGeneration(w.dataRoot, helpDocsMirrorName, w.mirror, sha); err != nil {
		return w.finishError(fresh, err)
	}
	sweepInstanceHelpMirrors(w.dataRoot)
	fresh.DocOK = true
	fresh.DocMirrorReady = true
	fresh.DocKeptPreviousTree = false
	fresh.DocLastError = ""
	fresh.DocLastSuccessRevision = sha
	fresh.DocLastSyncAt = time.Now().UTC().Format(time.RFC3339)
	persistHelpSync(w.path, fresh, w.token)
	return fresh
}

func (w *helpDocsSyncWork) finishError(st *helpScheduleFile, cause error) *helpScheduleFile {
	st.DocLastError = cause.Error()
	st.DocOK = false
	if helpTreeStillPublished(w.hasHead, st.DocLastSuccessRevision) {
		st.DocKeptPreviousTree = true
		st.DocMirrorReady = true
	} else {
		st.DocKeptPreviousTree = false
		st.DocMirrorReady = false
	}
	persistHelpSync(w.path, st, w.token)
	return st
}

// runHelpDocsSync fetches the documentation mirror. The caller has already
// completed the source sync, so git exists and the disk has room.
func runHelpDocsSync(ctx context.Context, dataRoot, hubTenantID string) *helpScheduleFile {
	mu := helpTenantLock(helpSharedScheduleID)
	mu.Lock()
	work, st, done := beginHelpDocsSync(ctx, dataRoot, hubTenantID)
	mu.Unlock()
	if done || work == nil {
		return st
	}
	started := time.Now()
	gitResult := work.fetchOrStage(ctx)
	mu.Lock()
	final := work.conclude(ctx, gitResult)
	mu.Unlock()
	helpLogDocsSync(hubTenantID, final, time.Since(started))
	return final
}

func helpLogDocsSync(hubTenantID string, st *helpScheduleFile, elapsed time.Duration) {
	if st == nil {
		return
	}
	action := "docs_sync_fail"
	srvTenantID := strings.TrimSpace(st.SrvTenantID)
	if st.DocOK {
		action = "docs_sync_ok"
	}
	revision := strings.TrimSpace(st.DocLastSuccessRevision)
	if len(revision) > 12 {
		revision = revision[:12]
	}
	srvLog().Info("[online-help] docs sync",
		slog.String("action", action),
		slog.String("hub_tenant_id", strings.TrimSpace(hubTenantID)),
		slog.String("srv_tenant_id", srvTenantID),
		slog.String("employee_id", "maclaw-help"),
		slog.String("class", helpSyncClass(st.DocLastError)),
		slog.String("revision", revision),
		slog.Duration("elapsed", elapsed),
		slog.Bool("mirror_ready", st.DocMirrorReady),
		slog.Bool("armed", st.Armed))
}

// helpSyncWork is the git input captured under the tenant lock. The schedule
// struct itself is not reused after the lock drops: a concurrent DELETE may
// rewrite the file, and conclude re-reads it.
type helpSyncWork struct {
	dataRoot    string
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

// helpDiskAvailableForPath reports free bytes on the volume that holds path.
// The leaf is often a directory that does not exist yet (help-shared/secrets
// is only created when a git token or askpass file is written). unix statfs
// fails with ENOENT on a missing path, so walk up to the nearest existing
// ancestor instead of mistaking an uncreated directory for a full disk.
func helpDiskAvailableForPath(path string) (int64, error) {
	probe := filepath.Clean(path)
	for {
		free, err := helpDiskAvailable(probe)
		if err == nil {
			return free, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return 0, err
		}
		probe = parent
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
	runtimeDir := helpSharedSecretsDir(dataRoot)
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
	mirror := helpGitMirrorDir(dataRoot, "source")
	if retireHelpMirrorForNewRemote(ctx, mirror, tokenPath, token, st.GitURL, st.GitBranch) {
		st.MirrorReady = false
		st.KeptPreviousTree = false
		st.LastSuccessRevision = ""
		st.LastError = ""
		st.LastSyncAt = ""
		_ = saveHelpSchedule(path, st)
	}
	head, hasHead := helpPublishedHEAD(ctx, mirror, tokenPath, token)
	if !hasHead {
		// runtimeDir is help-shared/secrets, which a fresh tokenless
		// deployment never creates before the first clone. Probing the
		// volume through the nearest existing ancestor keeps a missing
		// leaf from being reported as a full disk.
		free, diskErr := helpDiskAvailableForPath(runtimeDir)
		if diskErr != nil {
			st.LastError = "同步未能开始: free disk check failed: " + diskErr.Error()
			return finishEarly(&helpNeverStartedError{msg: st.LastError})
		}
		if free < helpMinFreeBytes {
			st.LastError = "同步未能开始: free disk is below 2GB"
			return finishEarly(&helpNeverStartedError{msg: st.LastError})
		}
	}
	if st.GitTokenSet && token == "" {
		st.LastError = "git token file is missing"
		noteHelpPreviousTree(hasHead, st.LastSuccessRevision, &st.MirrorReady, &st.KeptPreviousTree)
		return finishEarly(nil)
	}
	askpass := ""
	if token != "" {
		var askErr error
		askpass, askErr = prepareHelpAskpass(runtimeDir)
		if askErr != nil {
			st.LastError = "git askpass could not be written"
			noteHelpPreviousTree(hasHead, st.LastSuccessRevision, &st.MirrorReady, &st.KeptPreviousTree)
			return finishEarly(nil)
		}
	}
	work := &helpSyncWork{
		dataRoot:    dataRoot,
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
	stage, err := stageHelpClone(ctx, w.mirror, w.tokenPath, w.gitURL, w.branch, w.token, w.askpass, helpMirrorSparseExclude)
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
		sha, pubErr = helpResetPublish(ctx, w.mirror, w.tokenPath, w.branch, w.head, w.token, w.askpass, helpMirrorSparseExclude)
	} else if git.stage != nil {
		sha, pubErr = git.stage.publish(ctx, w.tokenPath, w.token, w.askpass)
	} else {
		pubErr = errors.New("help clone produced no tree")
	}
	if pubErr != nil {
		return w.finishHelpSyncError(fresh, pubErr)
	}
	if err := publishHelpGeneration(w.dataRoot, helpMirrorDirName, w.mirror, sha); err != nil {
		return w.finishHelpSyncError(fresh, err)
	}
	sweepInstanceHelpMirrors(w.dataRoot)
	finishHelpSync(fresh, sha)
	persistHelpSync(w.path, fresh, w.token)
	return fresh, nil
}

func (w *helpSyncWork) finishHelpSyncError(st *helpScheduleFile, cause error) (*helpScheduleFile, error) {
	st.LastError = cause.Error()
	st.OK = false
	if helpTreeStillPublished(w.hasHead, st.LastSuccessRevision) {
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
	// Both error strings are what the admin UI shows and what the schedule
	// file stores. A git failure can echo the credential, and the docs mirror
	// reuses the source token when the two remotes share a host.
	st.LastError = scrubHelpSecret(st.LastError, token)
	st.DocLastError = scrubHelpSecret(st.DocLastError, token)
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

func stageHelpClone(ctx context.Context, mirror, tokenPath, gitURL, branch, token, askpass, sparseExclude string) (*helpCloneStage, error) {
	// A partial clone keeps the ~1.7GB build/ binaries out of the transfer.
	// An old git (or a remote without filter support) rejects the flag:
	// fall back to a plain shallow clone. A later blob-fetch failure is an
	// ordinary error and must not trigger that multi-GB full clone.
	partial := true
	var lastErr error
	for attempt := 0; attempt < helpGitAttempts; attempt++ {
		if attempt > 0 && !helpWaitGitRetry(ctx, attempt) {
			return nil, lastErr
		}
		stage, err := stageHelpCloneOnce(ctx, mirror, tokenPath, gitURL, branch, token, askpass, partial)
		if err != nil {
			lastErr = err
			if partial && helpCloneNeedsFullFallback(err) {
				partial = false
				attempt--
				continue
			}
			if ctx.Err() != nil || !helpGitRetryable(err) {
				return nil, err
			}
			continue
		}
		// The metadata clone is the small transfer. Blob downloads retry and
		// split inside finish; repeating the clone would throw that away.
		if err := finishHelpCloneTree(ctx, stage.incoming, tokenPath, token, askpass, partial, sparseExclude); err != nil {
			stage.drop()
			return nil, err
		}
		return stage, nil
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
	// --no-checkout keeps this transfer to the commit and trees. Checking
	// out here would ask for every source blob in the same pack, which is
	// the transfer that dies with curl 18. --no-tags keeps the shallow
	// clone to the one branch.
	args := append(helpGitNetworkConfigs(), "clone", "--depth", "1", "--single-branch", "--branch", branch, "--no-tags", "--no-checkout")
	if partial {
		args = append(args, "--filter=blob:none")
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
	return stage, nil
}

// finishHelpCloneTree turns a metadata-only clone into the work tree.
// Partials fetch blobs one top-level directory at a time and never request
// sparseExclude. A full fallback (no filter support) checks out everything
// the clone already downloaded.
func finishHelpCloneTree(ctx context.Context, dir, tokenPath, token, askpass string, partial bool, sparseExclude string) error {
	if err := persistHelpGitTransport(ctx, dir, tokenPath, token, askpass); err != nil {
		return err
	}
	if !partial {
		_, err := helpGit(ctx, dir, tokenPath, token, askpass, "checkout", "-f", "HEAD")
		return err
	}
	if err := materializeHelpWorktree(ctx, dir, "", "", "HEAD", tokenPath, token, askpass, sparseExclude); err != nil {
		return err
	}
	if sparseExclude != "" {
		if err := configureHelpMirrorSparse(ctx, dir, tokenPath, token, askpass, sparseExclude); err != nil {
			return err
		}
	}
	_, err := helpGit(ctx, dir, tokenPath, token, askpass, "read-tree", "-mu", "HEAD")
	return err
}

// configureHelpMirrorSparse keeps sparseExclude out of the work tree. Cone
// mode is turned off before the patterns file is written: a previous
// --sparse leaves cone=true behind, and cone mode owns (rewrites) that file.
// Patterns are written before any command that would otherwise materialize
// the excluded tree.
func configureHelpMirrorSparse(ctx context.Context, dir, tokenPath, token, askpass, sparseExclude string) error {
	sparseExclude = strings.Trim(strings.ReplaceAll(sparseExclude, "\\", "/"), "/")
	if sparseExclude == "" {
		return nil
	}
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
	patterns := "/*\n!/" + sparseExclude + "/\n"
	return os.WriteFile(filepath.Join(info, "sparse-checkout"), []byte(patterns), 0o644)
}

// persistHelpGitTransport copies the smart-HTTP workaround into the
// repository config. Checkout of a partial clone fetches missing blobs
// through a nested git that does not see the parent's -c flags.
func persistHelpGitTransport(ctx context.Context, dir, tokenPath, token, askpass string) error {
	pairs := [][2]string{
		{"http.version", "HTTP/1.1"},
		{"http.postBuffer", helpHTTPPostBuffer},
		{"http.lowSpeedLimit", helpHTTPLowSpeedLimit},
		{"http.lowSpeedTime", helpHTTPLowSpeedTime},
		{"credential.helper", ""},
		{"core.hooksPath", os.DevNull},
	}
	for _, kv := range pairs {
		if _, err := helpGit(ctx, dir, tokenPath, token, askpass, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	// protocol.version belongs in the repository config only where the
	// local git knows the value. An older git refuses it, and a mirror
	// whose config already carries it fails every later fetch: the nested
	// blob fetch reads this config, not the parent's -c flags. So drop the
	// key instead of writing it - that also repairs a mirror that an older
	// build already poisoned.
	if helpGitSupportsProtocolV2() {
		_, err := helpGit(ctx, dir, tokenPath, token, askpass, "config", "protocol.version", "2")
		return err
	}
	return helpGitUnsetConfig(ctx, dir, tokenPath, token, askpass, "protocol.version")
}

// helpGitUnsetConfig removes a config key and tolerates the key being
// absent: git exits 5 ("you try to unset an option which does not exist")
// and prints nothing. The exit status is read from the message git leaves
// behind, because the shared git helper reports stderr, not the code.
func helpGitUnsetConfig(ctx context.Context, dir, tokenPath, token, askpass, key string) error {
	_, err := helpGit(ctx, dir, tokenPath, token, askpass, "config", "--unset", key)
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "exit status 5") || strings.Contains(err.Error(), "exit status 1") {
		return nil
	}
	return err
}

// materializeHelpWorktree fetches the blobs for rev into dir's object
// database and writes them to the work tree. An empty workTree checks out
// into dir itself (the unpublished stage). A non-empty workTree is a
// throwaway directory so an update can fill the object database without
// touching the tree the help employee is already reading.
func materializeHelpWorktree(ctx context.Context, dir, workTree, indexFile, rev, tokenPath, token, askpass, sparseExclude string) error {
	list, fetch := helpMaterializers(ctx, dir, workTree, indexFile, tokenPath, token, askpass)
	return materializeHelpPaths(ctx, rev, sparseExclude, list, fetch)
}

// helpMaterializers lists trees and checks out one path. list reads git's
// stdout in full: a root listing is parsed, and trimming it the way an
// error string is trimmed drops every name past the first few hundred
// bytes, after which one read-tree would request the rest in a single pack.
// An empty workTree checks out into dir. A non-empty workTree is throwaway,
// so the published files stay untouched while the blobs land in dir's
// object database.
func helpMaterializers(ctx context.Context, dir, workTree, indexFile, tokenPath, token, askpass string) (func(string) ([]string, error), func(string, string) error) {
	list := func(spec string) ([]string, error) {
		out, err := helpGit(ctx, dir, tokenPath, token, askpass, "ls-tree", "--name-only", "-z", spec)
		if err != nil {
			return nil, err
		}
		return splitHelpNUL(out), nil
	}
	fetch := func(rev, path string) error {
		extra := []string(nil)
		if workTree != "" {
			gitDir, err := helpGitDir(dir)
			if err != nil {
				return err
			}
			extra = []string{
				"GIT_DIR=" + gitDir,
				"GIT_WORK_TREE=" + workTree,
				"GIT_INDEX_FILE=" + indexFile,
			}
		}
		_, err := helpGitWithEnv(ctx, dir, extra, tokenPath, token, askpass, "checkout", rev, "--", path)
		return err
	}
	return list, fetch
}

// prefetchHelpMirrorBlobs downloads the blobs an upcoming reset will need
// without writing the published work tree. The temporary checkout is deleted
// with the blobs left in the object database, so reset --hard stays local.
func prefetchHelpMirrorBlobs(ctx context.Context, mirror, rev, tokenPath, token, askpass, sparseExclude string) error {
	return prefetchHelpMirrorNames(ctx, mirror, rev, nil, tokenPath, token, askpass, sparseExclude)
}

// prefetchHelpMirrorChanges downloads only the blobs a promisor update is
// missing. An unchanged revision needs nothing: those blobs are already in
// the object database from the publish of that commit. A changed revision
// checks out the dirty top-level directories (deletions and sparseExclude
// have no blob to fetch). Anything else falls back to the full source tree.
func prefetchHelpMirrorChanges(ctx context.Context, mirror, rev, prev, tokenPath, token, askpass, sparseExclude string) error {
	if prev != "" {
		remote, err := helpRevParseSpec(ctx, mirror, rev, tokenPath, token, askpass)
		if err != nil {
			return err
		}
		if remote == prev {
			return nil
		}
		names, diffErr := helpChangedTopLevel(ctx, mirror, prev, remote, tokenPath, token, askpass, sparseExclude)
		if diffErr == nil {
			srvLog().Info("[online-help] mirror prefetch",
				slog.String("mode", "paths"),
				slog.Int("paths", len(names)))
			return prefetchHelpMirrorNames(ctx, mirror, remote, names, tokenPath, token, askpass, sparseExclude)
		}
	}
	srvLog().Info("[online-help] mirror prefetch", slog.String("mode", "full"))
	return prefetchHelpMirrorBlobs(ctx, mirror, rev, tokenPath, token, askpass, sparseExclude)
}

// helpChangedTopLevel lists the top-level paths whose blobs differ between
// two commits. diff-tree reads trees, which a blob:none clone already has,
// so this itself does not download anything. Deletions are omitted: reset
// removes those paths locally.
func helpChangedTopLevel(ctx context.Context, dir, from, to, tokenPath, token, askpass, sparseExclude string) ([]string, error) {
	if from == "" || to == "" {
		return nil, errors.New("help mirror diff is missing a revision")
	}
	out, err := helpGit(ctx, dir, tokenPath, token, askpass,
		"diff-tree", "--name-only", "-r", "-z", "--diff-filter=d", from, to)
	if err != nil {
		return nil, err
	}
	return helpTopLevelNames(splitHelpNUL(out), sparseExclude), nil
}

// helpTopLevelNames keeps the first path component of each changed file,
// once, skipping the excluded tree. Order follows the diff.
func helpTopLevelNames(paths []string, sparseExclude string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		path = strings.Trim(strings.ReplaceAll(path, "\\", "/"), "/")
		if path == "" || helpMirrorPathExcluded(path, sparseExclude) {
			continue
		}
		top, _, _ := strings.Cut(path, "/")
		if top == "" || helpMirrorPathExcluded(top, sparseExclude) {
			continue
		}
		if _, ok := seen[top]; ok {
			continue
		}
		seen[top] = struct{}{}
		out = append(out, top)
	}
	return out
}

// prefetchHelpMirrorNames checks names out into a throwaway work tree.
// A nil names slice checks out the whole source tree (still excluding
// sparseExclude). An empty slice checks out nothing.
func prefetchHelpMirrorNames(ctx context.Context, mirror, rev string, names []string, tokenPath, token, askpass, sparseExclude string) error {
	if names != nil && len(names) == 0 {
		return nil
	}
	tmp, err := os.MkdirTemp(os.TempDir(), "hpf")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "w")
	if err := os.Mkdir(work, 0o755); err != nil {
		return err
	}
	index := filepath.Join(tmp, "index")
	if names == nil {
		return materializeHelpWorktree(ctx, mirror, work, index, rev, tokenPath, token, askpass, sparseExclude)
	}
	list, fetch := helpMaterializers(ctx, mirror, work, index, tokenPath, token, askpass)
	for _, name := range names {
		if helpMirrorPathExcluded(name, sparseExclude) {
			continue
		}
		if err := materializeHelpOne(ctx, rev, name, 0, sparseExclude, list, fetch); err != nil {
			return err
		}
	}
	return nil
}

// materializeHelpPaths checks out rev one top-level entry at a time and
// never requests sparseExclude. fetch is invoked for a path; list returns the
// base names inside a tree-ish (rev, or rev:path).
func materializeHelpPaths(ctx context.Context, rev, sparseExclude string, list func(spec string) ([]string, error), fetch func(rev, path string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	children, err := list(rev)
	if err != nil {
		return err
	}
	for _, name := range children {
		if helpMirrorPathExcluded(name, sparseExclude) {
			continue
		}
		if err := materializeHelpOne(ctx, rev, name, 0, sparseExclude, list, fetch); err != nil {
			return err
		}
	}
	return nil
}

func materializeHelpOne(ctx context.Context, rev, path string, depth int, sparseExclude string, list func(spec string) ([]string, error), fetch func(rev, path string) error) error {
	var lastErr error
	immediate := false
	for attempt := 0; attempt < helpGitAttempts; attempt++ {
		if attempt > 0 && !immediate && !helpWaitGitRetry(ctx, attempt) {
			return lastErr
		}
		immediate = false
		if err := ctx.Err(); err != nil {
			return err
		}
		err := fetch(rev, path)
		if err == nil {
			return nil
		}
		lastErr = err
		if !helpGitRetryable(err) {
			return err
		}
		// A truncated pack did not finish. That wins over the local
		// "unable to read sha1 file" retry: a large directory prints one
		// of those lines per file, and curl 18 / early EOF sits after them.
		// Checking the same directory out again asks for the same pack.
		if helpGitTransferTruncated(err) && depth < helpMirrorSplitDepth {
			children, listErr := list(rev + ":" + path)
			if listErr == nil && len(children) >= 2 {
				srvLog().Info("[online-help] mirror transfer split",
					slog.String("path", path),
					slog.Int("parts", len(children)))
				for _, child := range children {
					full := path + "/" + child
					if helpMirrorPathExcluded(full, sparseExclude) {
						continue
					}
					if err := materializeHelpOne(ctx, rev, full, depth+1, sparseExclude, list, fetch); err != nil {
						return err
					}
				}
				return nil
			}
		}
		// The checkout's own lazy fetch has already stored the blob, then
		// this same process fails to read the pack it just wrote. The retry
		// is local, and only when the transfer itself completed. Waiting out
		// the network backoff would stall once per top-level directory.
		if helpGitBlobNotReady(err) && !helpGitTransferTruncated(err) {
			immediate = true
			continue
		}
	}
	return lastErr
}

func helpMirrorPathExcluded(path, sparseExclude string) bool {
	path = strings.Trim(strings.ReplaceAll(path, "\\", "/"), "/")
	sparseExclude = strings.Trim(strings.ReplaceAll(sparseExclude, "\\", "/"), "/")
	if path == "" || sparseExclude == "" {
		return false
	}
	return path == sparseExclude || strings.HasPrefix(path, sparseExclude+"/")
}

func splitHelpNUL(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\x00")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// helpGitTransferTruncated reports a pack the remote closed before index-pack
// finished. Retrying that same request just dies again; a directory can be
// fetched as smaller pieces instead.
// helpGitBlobNotReady reports the partial-clone checkout failure where git
// fetched the blob and still returned "unable to read sha1 file". The
// object is in the database; the next checkout of the same path writes it.
func helpGitBlobNotReady(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "unable to read sha1 file")
}

func helpGitTransferTruncated(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"curl 18", "early eof", "index-pack failed", "hung up unexpectedly", "transfer closed", "rpc failed",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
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

// helpTreeStillPublished is true when this schedule's last successful
// revision is still the commit checked out in the work mirror. A remote
// change clears that revision, and an old checkout must not be reported as
// the new repository.
func helpTreeStillPublished(hasHead bool, revision string) bool {
	return hasHead && strings.TrimSpace(revision) != ""
}

// noteHelpPreviousTree keeps a published tree only when the stored revision
// still names it. A checkout of a different repository leaves the schedule
// unpublished for the remote it now points at.
func noteHelpPreviousTree(hasHead bool, revision string, ready, kept *bool) {
	if helpTreeStillPublished(hasHead, revision) {
		*kept = true
		*ready = true
		return
	}
	if hasHead {
		*kept = false
		*ready = false
	}
}

// retireHelpMirrorForNewRemote deletes a work mirror whose origin is a
// different repository, or whose single-branch fetch refspec does not track
// the scheduled branch. Fetch cannot switch an unrelated history, and a
// shallow single-branch clone does not publish origin/<other>. The next sync
// clones that remote and branch. The published generation is a separate copy
// and stays until that clone publishes.
func retireHelpMirrorForNewRemote(ctx context.Context, mirror, tokenPath, token, gitURL, branch string) bool {
	gitURL = strings.TrimSpace(gitURL)
	if gitURL == "" {
		return false
	}
	if _, err := helpGitDir(mirror); err != nil {
		return false
	}
	// config --get is the stored URL. remote get-url expands insteadOf, so a
	// file rewrite would look like a different repository and the next sync
	// would delete a mirror that is already this remote.
	out, err := helpGit(ctx, mirror, tokenPath, token, "", "config", "--get", "remote.origin.url")
	if err != nil {
		return false
	}
	if helpRemoteURLSame(out, gitURL) {
		refspec, refErr := helpGit(ctx, mirror, tokenPath, token, "", "config", "--get-all", "remote.origin.fetch")
		if refErr != nil || helpFetchRefspecTracks(refspec, branch) {
			return false
		}
	}
	if err := os.RemoveAll(mirror); err != nil {
		return false
	}
	if _, statErr := os.Stat(mirror); statErr == nil {
		return false
	}
	return true
}

// helpFetchRefspecTracks reports whether a clone's fetch refspec already
// follows branch. A single-branch clone stores one heads ref; a wildcard
// follows every branch.
func helpFetchRefspecTracks(refspec, branch string) bool {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return true
	}
	want := "refs/heads/" + branch
	for _, line := range strings.FieldsFunc(refspec, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ' ' || r == '\t'
	}) {
		src, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "+"), ":")
		src = strings.TrimSpace(src)
		if src == want || src == branch || src == "refs/heads/*" {
			return true
		}
	}
	return false
}

func helpRemoteURLSame(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

func helpFetch(ctx context.Context, mirror, tokenPath, gitURL, branch, token, askpass string) error {
	if _, err := helpGit(ctx, mirror, tokenPath, token, askpass, "remote", "set-url", "origin", gitURL); err != nil {
		return err
	}
	// Best-effort: a mirror that cannot store config still fetches. The
	// nested blob fetch is the one that needs these keys, and a published
	// tree is kept when that later step fails.
	_ = persistHelpGitTransport(ctx, mirror, tokenPath, token, askpass)
	promisor := helpRemotePromisor(ctx, mirror, tokenPath, token, askpass)
	var lastErr error
	for attempt := 0; attempt < helpGitAttempts; attempt++ {
		if attempt > 0 && !helpWaitGitRetry(ctx, attempt) {
			return lastErr
		}
		fetchArgs := append(helpGitNetworkConfigs(), "fetch", "--depth", "1", "--no-tags")
		if promisor {
			// Keep an incremental fetch from widening into the excluded
			// build outputs. A non-promisor mirror (the full-clone fallback)
			// must not be switched onto a filter it was not created with.
			fetchArgs = append(fetchArgs, "--filter=blob:none")
		}
		fetchArgs = append(fetchArgs, "origin", branch)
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

func helpRemotePromisor(ctx context.Context, dir, tokenPath, token, askpass string) bool {
	out, err := helpGit(ctx, dir, tokenPath, token, askpass, "config", "--get", "remote.origin.promisor")
	return err == nil && strings.EqualFold(strings.TrimSpace(out), "true")
}

func helpResetPublish(ctx context.Context, mirror, tokenPath, branch, prev, token, askpass, sparseExclude string) (string, error) {
	if helpRemotePromisor(ctx, mirror, tokenPath, token, askpass) {
		// Download new blobs before reset touches the published files. One
		// reset --hard would otherwise request every missing blob in a
		// single pack.
		rev := "origin/" + branch
		if err := prefetchHelpMirrorChanges(ctx, mirror, rev, prev, tokenPath, token, askpass, sparseExclude); err != nil {
			return prev, err
		}
		if err := configureHelpMirrorSparse(ctx, mirror, tokenPath, token, askpass, sparseExclude); err != nil {
			return prev, err
		}
	}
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
	return helpRevParseSpec(ctx, dir, "HEAD", tokenPath, token, askpass)
}

func helpRevParseSpec(ctx context.Context, dir, spec, tokenPath, token, askpass string) (string, error) {
	out, err := helpGit(ctx, dir, tokenPath, token, askpass, "rev-parse", "--verify", spec)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", errors.New("git rev-parse returned an empty revision")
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
	return helpGitWithEnv(ctx, dir, nil, tokenPath, token, askpass, args...)
}

func helpGitWithEnv(ctx context.Context, dir string, extraEnv []string, tokenPath, token, askpass string, args ...string) (string, error) {
	bin, err := helpGitLookPath("git")
	if err != nil {
		return "", errors.New("git not found")
	}
	cmd := exec.CommandContext(ctx, bin, helpGitArgs(args...)...)
	cmd.Dir = dir
	cmd.Env = append(helpGitEnviron(askpass, tokenPath), extraEnv...)
	hideHelpGitWindow(cmd)
	// Stdout is parsed (ls-tree, diff-tree, rev-parse). It is redacted and
	// returned whole. Stderr stays out of a successful listing: a warning
	// would otherwise become a path name. A failure keeps the full redacted
	// text. The 500-byte cap belongs only on the stored LastError: a page of
	// "unable to read sha1 file" lines hides the curl 18 that follows, and
	// cutting there also leaves a token that sits past the cut.
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if runErr != nil {
		text := strings.TrimSpace(redactHelpSecret(stderr.String()+"\n"+stdout.String(), token))
		if text == "" {
			text = runErr.Error()
		}
		return text, errors.New(text)
	}
	return redactHelpSecret(stdout.String(), token), nil
}

func helpGitEnviron(askpass, tokenPath string) []string {
	deny := map[string]struct{}{
		"GIT_DIR": {}, "GIT_WORK_TREE": {}, "GIT_INDEX_FILE": {}, "GIT_ASKPASS": {}, "SSH_ASKPASS": {},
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

func redactHelpSecret(text, token string) string {
	if token == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, token, "[redacted]")
}

func scrubHelpSecret(text, token string) string {
	text = strings.TrimSpace(redactHelpSecret(text, token))
	const limit = 500
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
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

// markHelpScheduleSyncPending sets sync_pending on an armed schedule.
// The find and the save are one critical section of helpTenantLock, the
// same lock DELETE holds while it clears Armed. An explicit sync that
// wrote a copy read before taking that lock put Armed back, so a clone
// already in flight published after the operator had disarmed it.
// keepHelpSyncPending marks an armed schedule in progress without clearing
// a source result the docs sync has not replaced yet.
func keepHelpSyncPending(dataRoot string) *helpScheduleFile {
	mu := helpTenantLock(helpSharedScheduleID)
	mu.Lock()
	defer mu.Unlock()
	path, st, err := findHelpSchedule(dataRoot, helpSharedScheduleID)
	if err != nil || st == nil || !st.Armed {
		return st
	}
	st.SyncPending = true
	if err := saveHelpSchedule(path, st); err != nil {
		return st
	}
	return st
}

func markHelpScheduleSyncPending(dataRoot, hubTenantID string) (*helpScheduleFile, error) {
	mu := helpTenantLock(helpSharedScheduleID)
	mu.Lock()
	defer mu.Unlock()
	path, st, err := findHelpSchedule(dataRoot, helpSharedScheduleID)
	if err != nil || st == nil {
		if err == nil {
			err = errHelpScheduleNotFound
		}
		return nil, err
	}
	if !st.Armed {
		return st, errHelpScheduleNotArmed
	}
	if helpSyncPendingAfterRead != nil {
		helpSyncPendingAfterRead()
	}
	st.SyncPending = true
	st.OK = false
	if err := saveHelpSchedule(path, st); err != nil {
		return st, err
	}
	return st, nil
}

func findHelpSchedule(dataRoot, hubTenantID string) (string, *helpScheduleFile, error) {
	_ = hubTenantID
	path := helpSharedSchedulePath(dataRoot)
	st, err := readHelpSchedule(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, errHelpScheduleNotFound
		}
		return "", nil, err
	}
	if st == nil {
		return "", nil, errHelpScheduleNotFound
	}
	return path, st, nil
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
	// Replace in place. Deleting the published name first opens a window
	// where a status poll sees the schedule as missing. On Windows a reader
	// that still has the file open makes that replace return access denied;
	// the name stays, and the replace is retried once the reader lets go.
	if err := helpReplaceFile(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func helpReplaceFile(tmp, path string) error {
	var last error
	for attempt := 0; attempt < 40; attempt++ {
		err := os.Rename(tmp, path)
		if err == nil {
			return nil
		}
		last = err
		if !helpReplaceBusy(err) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
	return last
}

func helpReplaceBusy(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	// syscall.EACCES is an invented value on Windows, not ERROR_ACCESS_DENIED.
	// 5 is access denied, 32 is sharing violation: a status poll still has
	// the published file open, so the replace waits for that handle to close.
	return errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32))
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
	s.answerSharedHelpSchedule(w)
}

func (s *HTTPServer) handleHelpScheduleDelete(w http.ResponseWriter, r *http.Request) {
	// A tenant route must not disarm the shared mirror. Disabling one
	// tenant's employee is a Hub concern. The shared tree keeps syncing.
	if !s.requireAdminOwner(w, r) {
		return
	}
	s.answerSharedHelpSchedule(w)
}

// answerSharedHelpSchedule is the read-only answer for the old per-tenant
// schedule routes. They name a Hub tenant, but the mirror is one tree.
func (s *HTTPServer) answerSharedHelpSchedule(w http.ResponseWriter) {
	_, st, err := findHelpSchedule(s.svc.DataRoot(), helpSharedScheduleID)
	if err != nil || st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "schedule not found"})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *HTTPServer) handleHelpSharedDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminOwner(w, r) {
		return
	}
	cancelHelpTimer(helpSharedScheduleID)
	mu := helpTenantLock(helpSharedScheduleID)
	mu.Lock()
	defer mu.Unlock()
	path, st, err := findHelpSchedule(s.svc.DataRoot(), helpSharedScheduleID)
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

func (s *HTTPServer) handleHelpSharedPut(w http.ResponseWriter, r *http.Request) {
	r.SetPathValue("hubTenantID", helpSharedScheduleID)
	s.handleHelpSchedulePut(w, r)
}

func (s *HTTPServer) handleHelpSharedGet(w http.ResponseWriter, r *http.Request) {
	r.SetPathValue("hubTenantID", helpSharedScheduleID)
	s.handleHelpScheduleGet(w, r)
}

func (s *HTTPServer) handleHelpSharedSync(w http.ResponseWriter, r *http.Request) {
	r.SetPathValue("hubTenantID", helpSharedScheduleID)
	s.handleHelpScheduleSync(w, r)
}

func (s *HTTPServer) handleHelpSchedulePut(w http.ResponseWriter, r *http.Request) {
	// Pointing a tenant at a git remote (and storing its token) is an
	// owner-only change: an operator session may read the schedule but not
	// rewrite it. The Hub proxies this route with the root admin secret.
	if !s.requireAdminOwner(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("hubTenantID"))
	if id != helpSharedScheduleID {
		// The old per-tenant URL stays so an earlier Hub can still read.
		// It does not store a second remote or arm a second timer.
		s.answerSharedHelpSchedule(w)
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
	if docURL := strings.TrimSpace(body.DocGitURL); docURL != "" {
		if err := validateHelpGitRemote(docURL); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if docBranch := strings.TrimSpace(body.DocGitBranch); docBranch != "" {
		if err := validateHelpGitBranch(docBranch); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if instanceID := strings.TrimSpace(body.InstanceID); instanceID != "" {
		if _, _, err := s.helpInstanceRuntimeDir(r.Context(), instanceID); err != nil {
			if errors.Is(err, agentservice.ErrInstanceNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "instance lookup failed"})
			return
		}
	}
	arm := true
	if body.Armed != nil {
		arm = *body.Armed
	}
	dataRoot := s.svc.DataRoot()
	runtimeDir := helpSharedSecretsDir(dataRoot)
	mu := helpTenantLock(helpSharedScheduleID)
	mu.Lock()
	path := helpSharedSchedulePath(dataRoot)
	st := &helpScheduleFile{}
	if prevPath, prev, findErr := findHelpSchedule(s.svc.DataRoot(), id); findErr == nil && prev != nil {
		st = prev
		if filepath.Clean(prevPath) != filepath.Clean(path) {
			_ = os.Remove(prevPath)
		}
	}
	st.HubTenantID = helpSharedScheduleID
	st.InstanceID = strings.TrimSpace(body.InstanceID)
	nextURL := strings.TrimSpace(body.GitURL)
	nextBranch := strings.TrimSpace(body.GitBranch)
	nextDocURL := strings.TrimSpace(body.DocGitURL)
	nextDocBranch := strings.TrimSpace(body.DocGitBranch)
	// A new remote is not the tree the stored revision names. Leaving that
	// stamp up tells the admin the new repository is already published.
	sourceChanged := st.GitURL != nextURL || st.GitBranch != nextBranch
	// An empty docs remote means the deployment default. Writing that
	// default down explicitly is the same repository, so its revision stays.
	prevDocURL, prevDocBranch := helpDocsEffectiveGit(st)
	nextDocEffectiveURL, nextDocEffectiveBranch := helpDocsEffectiveGit(&helpScheduleFile{
		DocGitURL:    nextDocURL,
		DocGitBranch: nextDocBranch,
	})
	docsChanged := prevDocURL != nextDocEffectiveURL || prevDocBranch != nextDocEffectiveBranch
	st.GitURL = nextURL
	st.GitBranch = nextBranch
	st.DocGitURL = nextDocURL
	st.DocGitBranch = nextDocBranch
	if sourceChanged {
		st.OK = false
		st.MirrorReady = false
		st.KeptPreviousTree = false
		st.LastSuccessRevision = ""
		st.LastError = ""
		st.LastSyncAt = ""
	}
	if docsChanged {
		st.DocOK = false
		st.DocMirrorReady = false
		st.DocKeptPreviousTree = false
		st.DocLastSuccessRevision = ""
		st.DocLastError = ""
		st.DocLastSyncAt = ""
	}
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
	docTokenPath := filepath.Join(runtimeDir, helpDocTokenFileName)
	if body.DocGitToken != nil {
		token := strings.TrimSpace(*body.DocGitToken)
		if token == "" {
			_ = os.Remove(docTokenPath)
			st.DocGitTokenSet = false
		} else if err := writeHelpBytes(docTokenPath, []byte(token+"\n"), 0o600); err != nil {
			mu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "doc git token could not be saved"})
			return
		} else {
			st.DocGitTokenSet = true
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
		cancelHelpTimer(helpSharedScheduleID)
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
		if !HelpScheduleTimerArmed(helpSharedScheduleID) {
			armHelpScheduleTimer(dataRoot, helpSharedScheduleID)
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
	armHelpScheduleTimer(dataRoot, helpSharedScheduleID)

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
	// A manual sync runs a git fetch against the tenant remote: owner-only.
	if !s.requireAdminOwner(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("hubTenantID"))
	if id != helpSharedScheduleID {
		// A fetch from the old per-tenant URL would clone again. The
		// shared route is the one that starts it.
		s.answerSharedHelpSchedule(w)
		return
	}
	if !decodeEmptyObject(w, r) {
		return
	}
	dataRoot := s.svc.DataRoot()
	// Read and mark pending under the tenant lock. A snapshot taken before
	// that lock can outlive DELETE: the write would turn Armed back on, and
	// a publish that re-reads the file would then keep the tree DELETE asked
	// to drop. A missing schedule is 404 (Hub rearms); a disarmed one is 409.
	snapshot, markErr := markHelpScheduleSyncPending(dataRoot, id)
	if errors.Is(markErr, errHelpScheduleNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "schedule not found"})
		return
	}
	if errors.Is(markErr, errHelpScheduleNotArmed) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "schedule is not armed"})
		return
	}
	if markErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "schedule could not be saved"})
		return
	}
	// The fetch runs detached from this request: a first clone takes minutes,
	// and the Hub client used to cut off both the response and — through
	// r.Context() — the clone itself. helpPutSyncWait still answers fast syncs
	// with their final state; a slower one reports sync_pending and the Hub
	// polls the schedule GET (same shape as the PUT handler).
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
