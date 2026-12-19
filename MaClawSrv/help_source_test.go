package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

const helpSourceTestToken = "help-token-do-not-leak"

const (
	helpGitBlockHelperEnv  = "MACLAW_HELP_GIT_BLOCK_HELPER"
	helpGitBlockReleaseEnv = "MACLAW_HELP_GIT_RELEASE"
	helpGitBlockStartedEnv = "MACLAW_HELP_GIT_BLOCKED"
	helpGitBlockTreeEnv    = "MACLAW_HELP_GIT_TREE"
	helpGitBlockLogEnv     = "MACLAW_HELP_GIT_LOG"
	helpGitBlockHEAD       = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	helpGitFakeHelperEnv   = "MACLAW_HELP_GIT_FAKE"
	helpGitFakeModeEnv     = "MACLAW_HELP_GIT_FAKE_MODE"
	helpGitFakeFileEnv     = "MACLAW_HELP_GIT_FAKE_FILE"
	helpGitFakeLogEnv      = "MACLAW_HELP_GIT_FAKE_LOG"
	helpGitFakeSHAEnv      = "MACLAW_HELP_GIT_FAKE_SHA"
)

func restoreHelpSeams(t *testing.T) {
	t.Helper()
	look := helpGitLookPath
	disk := helpDiskAvailable
	observe := helpGitObserveArgs
	afterRead := helpSyncPendingAfterRead
	beforeHEAD := helpDocsPendingBeforeHEAD
	delay := helpGitRetryDelay
	docsDefault := helpDocsDefaultGitURL
	protocolV2 := helpGitSupportsProtocolV2
	helpGitRetryDelay = func(int) time.Duration { return 0 }
	// A test that does not stage a local documentation origin must never
	// reach the internet; the dedicated docs tests configure their own remote
	// on the schedule instead.
	helpDocsDefaultGitURL = ""
	StopHelpSchedules()
	t.Cleanup(func() {
		helpGitLookPath = look
		helpDiskAvailable = disk
		helpGitObserveArgs = observe
		helpSyncPendingAfterRead = afterRead
		helpDocsPendingBeforeHEAD = beforeHEAD
		helpGitRetryDelay = delay
		helpDocsDefaultGitURL = docsDefault
		helpGitSupportsProtocolV2 = protocolV2
		StopHelpSchedules()
	})
}

func TestHelpPublishRepointsWhenTheBranchMovesBack(t *testing.T) {
	root := t.TempDir()
	mirror := filepath.Join(root, "mirror")
	if err := os.MkdirAll(mirror, 0o755); err != nil {
		t.Fatal(err)
	}
	hello := filepath.Join(mirror, "hello.txt")
	if err := os.WriteFile(hello, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := publishHelpGeneration(root, helpMirrorDirName, mirror, "sha-a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hello, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := publishHelpGeneration(root, helpMirrorDirName, mirror, "sha-b"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hello, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := publishHelpGeneration(root, helpMirrorDirName, mirror, "sha-a"); err != nil {
		t.Fatal(err)
	}
	cur, err := agentservice.ReadOnlineHelpCurrent(helpSharedRoot(root))
	if err != nil {
		t.Fatal(err)
	}
	if cur.SourceGeneration != "sha-a" || cur.PreviousSourceGeneration != "sha-b" {
		t.Fatalf("pointer = %+v", cur)
	}
	published := filepath.Join(agentservice.OnlineHelpGenerationDir(helpSharedRoot(root), "sha-a"), helpMirrorDirName, "hello.txt")
	body, err := os.ReadFile(published)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "one\n" {
		t.Fatalf("republished tree = %q", body)
	}
}

func TestHelpPublishRebuildsAMissingDocsIndex(t *testing.T) {
	root := t.TempDir()
	mirror := filepath.Join(root, "docs")
	if err := os.MkdirAll(mirror, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mirror, "a.md"), []byte("# 声音\n开机声音在设置里关闭。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := publishHelpGeneration(root, helpDocsMirrorName, mirror, "sha-docs"); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(agentservice.OnlineHelpGenerationDir(helpSharedRoot(root), "sha-docs"), agentservice.OnlineHelpDocsIndexName)
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := publishHelpGeneration(root, helpDocsMirrorName, mirror, "sha-docs"); err != nil {
		t.Fatal(err)
	}
	hits, err := agentservice.SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("rebuilt docs index hits = %+v", hits)
	}
}

func TestHelpGitRetryClassification(t *testing.T) {
	transient := []string{
		"error: RPC failed; curl 18 transfer closed with outstanding read data remaining\nfatal: early EOF\nfatal: index-pack failed",
		"fatal: the remote end hung up unexpectedly",
		"fatal: unable to access 'https://github.com/x/y.git/': Could not resolve host: github.com",
		// A port number must not read as an HTTP status rejection.
		"fatal: unable to access 'https://gitea.internal:4031/x/y.git/': Failed to connect to 10.0.0.1 port 4031: Connection refused",
	}
	for _, text := range transient {
		if !helpGitRetryable(errors.New(text)) {
			t.Fatalf("transient failure would not be retried: %q", text)
		}
	}
	for _, text := range []string{
		"remote: Repository not found.\nfatal: repository 'https://github.com/x/y.git/' not found",
		"fatal: Authentication failed for 'https://github.com/x/y.git/'",
		"fatal: couldn't find remote ref main",
	} {
		if helpGitRetryable(errors.New(text)) {
			t.Fatalf("permanent failure would be retried: %q", text)
		}
	}
	if !helpCloneNeedsFullFallback(errors.New("error: unknown option `filter=blob:none'")) {
		t.Fatal("unsupported filter flag did not ask for a full clone")
	}
	if helpCloneNeedsFullFallback(errors.New("fatal: early EOF")) {
		t.Fatal("a network drop was mistaken for an unsupported filter")
	}
	// The sparse expansion fetches blobs over the network; its failures are
	// transient and must retry the partial clone instead of paying for a
	// multi-GB full one.
	if helpCloneNeedsFullFallback(errors.New("fatal: invalid sparse-checkout settings\nerror: could not fetch blob 0123abcd")) {
		t.Fatal("a sparse-expansion network drop asked for a full clone")
	}
	truncated := errors.New("error: RPC failed; curl 18 transfer closed with outstanding read data remaining\nfatal: the remote end hung up unexpectedly\nfatal: early EOF\nfatal: index-pack failed")
	if !helpGitTransferTruncated(truncated) {
		t.Fatal("curl 18 was not treated as a truncated pack")
	}
	if helpGitTransferTruncated(errors.New("fatal: Authentication failed for 'https://github.com/x/y.git/'")) {
		t.Fatal("an authentication failure was treated as a truncated pack")
	}
	if !helpMirrorPathExcluded("build", helpMirrorSparseExclude) || !helpMirrorPathExcluded("build/app.bin", helpMirrorSparseExclude) || helpMirrorPathExcluded("src", helpMirrorSparseExclude) || helpMirrorPathExcluded("src/build", helpMirrorSparseExclude) {
		t.Fatal("build exclusion matched the wrong paths")
	}
	if helpMirrorPathExcluded("build/", "") {
		t.Fatal("an empty sparse exclude must keep the whole tree")
	}
	if !helpGitBlobNotReady(errors.New("error: unable to read sha1 file of src/main.go (06ab7d)")) {
		t.Fatal("a promisor checkout that already fetched the blob would not be retried")
	}
	if !helpGitRetryable(errors.New("error: unable to read sha1 file of src/main.go (06ab7d)")) {
		t.Fatal("unreadable fetched blob was classified as permanent")
	}
	long := strings.Repeat("x", 600)
	if got := scrubHelpSecret("secret"+long, "secret"); len(got) != 500 || strings.Contains(got, "secret") || !strings.HasPrefix(got, "[redacted]") {
		t.Fatalf("error scrub = %q", got)
	}
	// A stored error is still capped, but the cut must not split a rune.
	// Classification uses the uncapped git error, not this stored form.
	mid := strings.Repeat("a", 499) + "中"
	if got := scrubHelpSecret(mid, ""); !utf8.ValidString(got) || strings.Contains(got, "中") || len(got) != 499 {
		t.Fatalf("scrub split a rune: %q", got)
	}
	if got := redactHelpSecret(long+"secret", "secret"); len(got) != len(long)+len("[redacted]") || strings.Contains(got, "secret") {
		t.Fatalf("success redact len = %d", len(got))
	}
	tops := helpTopLevelNames([]string{"src/a.go", "src/b.go", "build/app.bin", "hello.txt", "docs/n.txt", ""}, helpMirrorSparseExclude)
	if strings.Join(tops, ",") != "src,hello.txt,docs" {
		t.Fatalf("top-level names = %v", tops)
	}
}

func TestHelpMaterializePathsSkipsBuildAndSplits(t *testing.T) {
	restoreHelpSeams(t)
	var got []string
	err := materializeHelpPaths(context.Background(), "HEAD", helpMirrorSparseExclude,
		func(spec string) ([]string, error) {
			switch spec {
			case "HEAD":
				return []string{"hello.txt", "src", "build", "big"}, nil
			case "HEAD:big":
				return []string{"a", "b"}, nil
			default:
				return nil, errors.New("not a tree")
			}
		},
		func(rev, path string) error {
			got = append(got, path)
			if path == "big" {
				return errors.New("error: RPC failed; curl 18 transfer closed with outstanding read data remaining\nfatal: early EOF\nfatal: index-pack failed")
			}
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "hello.txt,src,big,big/a,big/b" {
		t.Fatalf("fetches = %v", got)
	}
}

func TestHelpMaterializeFileRetriesTruncation(t *testing.T) {
	restoreHelpSeams(t)
	n := 0
	err := materializeHelpPaths(context.Background(), "HEAD", helpMirrorSparseExclude,
		func(spec string) ([]string, error) {
			if spec == "HEAD" {
				return []string{"hello.txt"}, nil
			}
			return nil, errors.New("not a tree")
		},
		func(rev, path string) error {
			n++
			if n < 3 {
				return errors.New("fatal: early EOF")
			}
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("tries = %d", n)
	}
}

func TestHelpMaterializePermanentErrorDoesNotSplit(t *testing.T) {
	restoreHelpSeams(t)
	n := 0
	err := materializeHelpPaths(context.Background(), "HEAD", helpMirrorSparseExclude,
		func(spec string) ([]string, error) {
			if spec == "HEAD" {
				return []string{"src"}, nil
			}
			return []string{"a", "b"}, nil
		},
		func(rev, path string) error {
			n++
			return errors.New("fatal: Authentication failed for 'https://github.com/x/y.git/'")
		},
	)
	if err == nil || n != 1 {
		t.Fatalf("err=%v tries=%d", err, n)
	}
}

func TestHelpMaterializeSplitStopsAtDepth(t *testing.T) {
	restoreHelpSeams(t)
	calls := 0
	err := materializeHelpPaths(context.Background(), "HEAD", helpMirrorSparseExclude,
		func(spec string) ([]string, error) {
			return []string{"a", "b"}, nil
		},
		func(rev, path string) error {
			calls++
			if calls > 10000 {
				t.Fatal("runaway split")
			}
			return errors.New("fatal: early EOF")
		},
	)
	if err == nil {
		t.Fatal("expected the depth cap to stop the split")
	}
	if calls > 5000 {
		t.Fatalf("too many fetches: %d", calls)
	}
}

func TestHelpMaterializeBlobNotReadyDoesNotWait(t *testing.T) {
	restoreHelpSeams(t)
	helpGitRetryDelay = func(int) time.Duration { return time.Hour }
	n := 0
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := materializeHelpPaths(ctx, "HEAD", helpMirrorSparseExclude,
		func(spec string) ([]string, error) {
			if spec == "HEAD" {
				return []string{"hello.txt"}, nil
			}
			return nil, errors.New("not a tree")
		},
		func(rev, path string) error {
			n++
			if n == 1 {
				return errors.New("error: unable to read sha1 file of hello.txt (abc)")
			}
			return nil
		},
	)
	if err != nil || n != 2 {
		t.Fatalf("err=%v tries=%d", err, n)
	}
}

func TestHelpMaterializeTruncationSplitsBeforeBlobRetry(t *testing.T) {
	restoreHelpSeams(t)
	helpGitRetryDelay = func(int) time.Duration { return time.Hour }
	var got []string
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := materializeHelpPaths(ctx, "HEAD", helpMirrorSparseExclude,
		func(spec string) ([]string, error) {
			switch spec {
			case "HEAD":
				return []string{"hello.txt", "big"}, nil
			case "HEAD:big":
				return []string{"a", "b"}, nil
			default:
				return nil, errors.New("not a tree")
			}
		},
		func(rev, path string) error {
			got = append(got, path)
			if path == "big" {
				return errors.New("error: unable to read sha1 file of big/a (abc)\nerror: unable to read sha1 file of big/b (def)\nfatal: early EOF\nerror: RPC failed; curl 18 transfer closed with outstanding read data remaining\nfatal: index-pack failed")
			}
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "hello.txt,big,big/a,big/b" {
		t.Fatalf("fetches = %v", got)
	}
}

func TestHelpGitErrorKeepsTruncationMarker(t *testing.T) {
	restoreHelpSeams(t)
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }
	t.Setenv(helpGitFakeHelperEnv, "1")
	t.Setenv(helpGitFakeModeEnv, "longerr")
	_, err := helpGit(context.Background(), t.TempDir(), "", "secret-token", "", "status")
	if err == nil {
		t.Fatal("expected git to fail")
	}
	if !helpGitTransferTruncated(err) {
		t.Fatalf("truncation marker was cut off: %s", err.Error())
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatal("git error kept the token")
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("git error did not redact the token: %s", err.Error())
	}
	if len(err.Error()) <= 500 {
		t.Fatalf("classification error was capped: len=%d", len(err.Error()))
	}
}

func TestHelpMaterializeKeepsLongListing(t *testing.T) {
	restoreHelpSeams(t)
	dir := t.TempDir()
	namesPath := filepath.Join(dir, "names.txt")
	logPath := filepath.Join(dir, "checkout.log")
	var b strings.Builder
	var want []string
	for i := 0; i < 80; i++ {
		name := "entry-" + pad3(i)
		want = append(want, name)
		b.WriteString(name)
		b.WriteByte('\n')
	}
	b.WriteString("build\nsrc\n")
	want = append(want, "src")
	if b.Len() <= 500 {
		t.Fatal("listing is too short to catch the output cap")
	}
	if err := os.WriteFile(namesPath, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }
	t.Setenv(helpGitFakeHelperEnv, "1")
	t.Setenv(helpGitFakeModeEnv, "listing")
	t.Setenv(helpGitFakeFileEnv, namesPath)
	t.Setenv(helpGitFakeLogEnv, logPath)
	if err := materializeHelpWorktree(context.Background(), dir, "", "", "HEAD", "", "secret-token", "", helpMirrorSparseExclude); err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(mustRead(t, logPath))), "\n")
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("checkouts = %v", got)
	}
}

func TestHelpPrefetchSkipsUnchangedRevision(t *testing.T) {
	restoreHelpSeams(t)
	dir := t.TempDir()
	logPath := filepath.Join(dir, "git.log")
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }
	t.Setenv(helpGitFakeHelperEnv, "1")
	t.Setenv(helpGitFakeModeEnv, "same")
	t.Setenv(helpGitFakeSHAEnv, sha)
	t.Setenv(helpGitFakeLogEnv, logPath)
	if err := prefetchHelpMirrorChanges(context.Background(), dir, "origin/main", sha, "", "", "", helpMirrorSparseExclude); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unchanged revision still ran git work: %s", mustRead(t, logPath))
	}
}

func TestHelpPrefetchChecksOutChangedTopLevelOnly(t *testing.T) {
	restoreHelpSeams(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "git.log")
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }
	t.Setenv(helpGitFakeHelperEnv, "1")
	t.Setenv(helpGitFakeModeEnv, "diff")
	t.Setenv(helpGitFakeSHAEnv, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	t.Setenv(helpGitFakeLogEnv, logPath)
	err := prefetchHelpMirrorChanges(context.Background(), dir, "origin/main", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "", "", "", helpMirrorSparseExclude)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(mustRead(t, logPath))); got != "src\nhello.txt\ndocs" {
		t.Fatalf("prefetch checkouts = %q", got)
	}
}

func TestHelpPrefetchFallsBackWhenDiffFails(t *testing.T) {
	restoreHelpSeams(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "git.log")
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }
	t.Setenv(helpGitFakeHelperEnv, "1")
	t.Setenv(helpGitFakeModeEnv, "difffail")
	t.Setenv(helpGitFakeSHAEnv, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	t.Setenv(helpGitFakeLogEnv, logPath)
	err := prefetchHelpMirrorChanges(context.Background(), dir, "origin/main", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "", "", "", helpMirrorSparseExclude)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(mustRead(t, logPath))); got != "hello.txt" {
		t.Fatalf("fallback checkouts = %q", got)
	}
}

func pad3(n int) string {
	s := itoaSmall(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}

func itoaSmall(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [8]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func TestHelpPersistScrubsBothErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, helpScheduleFileName)
	st := &helpScheduleFile{
		LastError:    "secret blew up",
		DocLastError: "docs secret blew up " + strings.Repeat("y", 600),
	}
	persistHelpSync(path, st, "secret")
	raw := string(mustRead(t, path))
	if strings.Contains(raw, "secret") {
		t.Fatalf("schedule file kept the token: %s", raw)
	}
	if !strings.Contains(raw, "[redacted]") || len(st.DocLastError) != 500 {
		t.Fatalf("doc error = %q", st.DocLastError)
	}
}

func TestHelpScheduleSaveKeepsTheFileVisible(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, helpScheduleFileName)
	st := &helpScheduleFile{
		HubTenantID: "tenant-a",
		GitURL:      "https://help-mirror.invalid/maclaw.git",
		GitBranch:   "main",
		Armed:       true,
		IntervalSec: 60,
	}
	if err := saveHelpSchedule(path, st); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var missing atomic.Int32
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.Stat(path); err != nil {
				missing.Add(1)
			}
		}
	}()
	for i := 0; i < 200; i++ {
		st.LastError = strings.Repeat("e", i%40)
		if err := saveHelpSchedule(path, st); err != nil {
			close(stop)
			wg.Wait()
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if n := missing.Load(); n != 0 {
		t.Fatalf("schedule file disappeared during save %d times", n)
	}
	got := readHelpScheduleAt(t, path)
	if got.HubTenantID != "tenant-a" || got.LastError != strings.Repeat("e", 199%40) {
		t.Fatalf("schedule after save = %+v", got)
	}
}

func TestHelpSyncClassPrefersConnectionReset(t *testing.T) {
	if got := helpSyncClass("read tcp: connection reset by peer"); got != "srv_unreachable" {
		t.Fatalf("connection reset class = %s", got)
	}
	if got := helpSyncClass("fatal: Could not reset index file to revision 'origin/main'"); got != "reset_rollback" {
		t.Fatalf("git reset class = %s", got)
	}
	if got := helpSyncClass("同步未能开始: free disk is below 2GB"); got != "disk" {
		t.Fatalf("disk class = %s", got)
	}
}

// A fresh deployment without a git token never creates help-shared/secrets
// before the first clone. The free-disk preflight must still measure the
// volume through the parent that exists instead of reporting low disk.
func TestHelpDiskCheckProbesExistingAncestorWhenSecretsDirIsMissing(t *testing.T) {
	restoreHelpSeams(t)
	_, svc, inst := newHelpSourceServer(t)
	dataRoot := svc.DataRoot()
	if err := saveHelpSchedule(helpSharedSchedulePath(dataRoot), &helpScheduleFile{
		HubTenantID: helpSharedScheduleID,
		InstanceID:  inst.ID,
		GitURL:      "https://help-mirror.invalid/maclaw.git",
		GitBranch:   "main",
		Armed:       true,
	}); err != nil {
		t.Fatal(err)
	}
	runtimeDir := helpSharedSecretsDir(dataRoot)
	if _, err := os.Stat(runtimeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("secrets dir already exists before a token was saved: %v", err)
	}
	var probes []string
	helpDiskAvailable = func(path string) (int64, error) {
		probes = append(probes, path)
		if filepath.Clean(path) == filepath.Clean(runtimeDir) {
			return 0, os.ErrNotExist
		}
		return 4 << 30, nil
	}
	work, st, done, err := beginHelpSync(context.Background(), dataRoot, helpSharedScheduleID)
	if err != nil || done || work == nil {
		t.Fatalf("beginHelpSync with missing secrets dir: work=%v st=%+v done=%v err=%v", work, st, done, err)
	}
	if len(probes) < 2 || filepath.Clean(probes[1]) != filepath.Clean(helpSharedRoot(dataRoot)) {
		t.Fatalf("disk probes = %v, want fallback to %s", probes, helpSharedRoot(dataRoot))
	}
	if st.LastError != "" {
		t.Fatalf("preflight left an error: %q", st.LastError)
	}
}

func TestHelpDiskAvailableForPathStopsAtVolumeRoot(t *testing.T) {
	restoreHelpSeams(t)
	probes := 0
	helpDiskAvailable = func(string) (int64, error) {
		probes++
		return 0, os.ErrNotExist
	}
	start := filepath.Join(t.TempDir(), "a", "b", "c")
	_, err := helpDiskAvailableForPath(start)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want ErrNotExist", err)
	}
	if probes < 2 || probes > 64 {
		t.Fatalf("probed %d paths, want a bounded walk up to the volume root", probes)
	}
}

func TestHelpDiskCheckFailureIsNotReportedAsLowDisk(t *testing.T) {
	restoreHelpSeams(t)
	_, svc, inst := newHelpSourceServer(t)
	dataRoot := svc.DataRoot()
	if err := saveHelpSchedule(helpSharedSchedulePath(dataRoot), &helpScheduleFile{
		HubTenantID: helpSharedScheduleID,
		InstanceID:  inst.ID,
		GitURL:      "https://help-mirror.invalid/maclaw.git",
		GitBranch:   "main",
		Armed:       true,
	}); err != nil {
		t.Fatal(err)
	}
	helpDiskAvailable = func(string) (int64, error) { return 0, errors.New("permission denied") }
	_, st, done, err := beginHelpSync(context.Background(), dataRoot, helpSharedScheduleID)
	if err == nil || !done || st == nil {
		t.Fatalf("beginHelpSync = st:%+v done:%v err:%v", st, done, err)
	}
	if strings.Contains(st.LastError, "2GB") || !strings.Contains(st.LastError, "free disk check failed") {
		t.Fatalf("disk probe failure was misreported: %q", st.LastError)
	}
	if got := helpSyncClass(st.LastError); got != "disk" {
		t.Fatalf("disk probe failure class = %s", got)
	}
}

func TestHelpDocsTokenFollowsTheHost(t *testing.T) {
	// The docs mirror reuses the source token only on the same host; a token
	// must never travel to a different server.
	if !sameHelpGitHost("https://GitHub.com/RapidAI/MaClaw.git", "https://github.com/rapidai/maclaw-doc") {
		t.Fatal("the same host with different case was not matched")
	}
	if sameHelpGitHost("https://github.com/RapidAI/MaClaw.git", "https://gitee.com/rapidai/maclaw-doc") {
		t.Fatal("a different host would receive the source token")
	}
	if sameHelpGitHost("/srv/git/maclaw.git", "/srv/git/maclaw-doc.git") {
		t.Fatal("local paths have no host to share")
	}
}

func TestHelpSourceGitArgsDisableHooks(t *testing.T) {
	args := helpGitArgs("status")
	if len(args) < 5 || args[0] != "-c" || args[1] != "core.hooksPath="+os.DevNull {
		t.Fatalf("git args = %#v", args)
	}
	if args[2] != "-c" || args[3] != "credential.helper=" || args[4] != "-c" || args[5] != "core.longpaths=true" || args[6] != "-c" || args[7] != "core.autocrlf=false" || args[8] != "-c" || args[9] != "submodule.recurse=false" || args[10] != "status" {
		t.Fatalf("git args = %#v", args)
	}
}

func TestHelpSourceReportIncludesHelpEmployee(t *testing.T) {
	help := agentservice.Instance{Metadata: map[string]string{
		"ve_employee_id":   helpSourceEmployeeID,
		"ve_hub_tenant_id": "tenant-a",
	}}
	if !platformRuntimeReportIncludesInstance(help, "tenant-a") {
		t.Fatal("matching hub tenant excluded maclaw-help")
	}
	if platformRuntimeReportIncludesInstance(help, "tenant-b") {
		t.Fatal("other hub tenant included maclaw-help")
	}
	if !platformRuntimeReportIncludesInstance(help, "") {
		t.Fatal("unscoped report excluded maclaw-help")
	}
	if !platformRuntimeReportIncludesInstance(help, "TENANT-A") {
		t.Fatal("tenant match is case-sensitive")
	}
	other := agentservice.Instance{Metadata: map[string]string{
		"ve_employee_id":   "someone-else",
		"ve_hub_tenant_id": "tenant-a",
	}}
	if !platformRuntimeReportIncludesInstance(other, "tenant-a") {
		t.Fatal("other employee excluded from its tenant")
	}
	if platformRuntimeReportIncludesInstance(other, "tenant-b") {
		t.Fatal("other employee included in the wrong tenant")
	}
}

func TestHelpSourceReloadArmsWithoutHub(t *testing.T) {
	restoreHelpSeams(t)
	dataRoot := t.TempDir()
	svc, err := agentservice.NewService(agentservice.Config{
		DataRoot:    dataRoot,
		TokenSecret: "test-token-secret-0123456789012345",
	}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	if server == nil {
		t.Fatal("nil HTTP server")
	}
	writeHelpScheduleFixture(t, dataRoot, "alpha", "tenant-a", true)
	writeHelpScheduleFixture(t, dataRoot, "beta", "tenant-b", true)
	writeHelpScheduleFixture(t, dataRoot, "gamma", "tenant-c", false)

	ReloadHelpSchedules(dataRoot)
	assertHelpTimer(t, helpSharedScheduleID, true)
	if HelpScheduleTimerArmed("tenant-a") || HelpScheduleTimerArmed("tenant-b") || HelpScheduleTimerArmed("tenant-c") {
		t.Fatal("reload armed a per-tenant timer")
	}
	if st := readHelpScheduleFixture(t, dataRoot, "alpha"); st.Armed {
		t.Fatal("migrated instance schedule stayed armed")
	}
	if st := readHelpScheduleFixture(t, dataRoot, "beta"); st.Armed {
		t.Fatal("the second instance schedule stayed armed")
	}
	shared := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
	if !shared.Armed || shared.HubTenantID != helpSharedScheduleID {
		t.Fatalf("shared schedule = %+v", shared)
	}

	rec := helpAdminDo(t, server, http.MethodDelete, "/api/v1/admin/help-source/schedules/tenant-a", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body = %s", rec.Code, rec.Body.String())
	}
	assertHelpTimer(t, helpSharedScheduleID, true)
	if st := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot)); !st.Armed {
		t.Fatal("a tenant delete disarmed the shared schedule")
	}

	sharedDelete := helpAdminDo(t, server, http.MethodDelete, "/api/v1/admin/help-source/shared", nil)
	if sharedDelete.Code != http.StatusOK {
		t.Fatalf("shared delete status = %d body = %s", sharedDelete.Code, sharedDelete.Body.String())
	}
	if HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("shared delete left the timer armed")
	}
	if st := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot)); st.Armed {
		t.Fatal("shared delete left the file armed")
	}

	ReloadHelpSchedules(dataRoot)
	if HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("reload armed a schedule that the shared delete had stopped")
	}

	if err := os.Remove(helpSharedSchedulePath(dataRoot)); err != nil {
		t.Fatal(err)
	}
	ReloadHelpSchedules(dataRoot)
	if HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("reload kept a timer whose shared file was gone")
	}
}

func TestRetireHelpMirrorDropsAnUntrackedBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is not installed")
	}
	if helpFetchRefspecTracks("+refs/heads/*:refs/remotes/origin/*", "release") != true {
		t.Fatal("wildcard refspec should follow every branch")
	}
	if helpFetchRefspecTracks("+refs/heads/main:refs/remotes/origin/main", "release") {
		t.Fatal("main refspec should not follow release")
	}
	mirror := t.TempDir()
	init := exec.Command("git", "init", "-b", "main", mirror)
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	cfg := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", mirror}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	const remote = "https://example.com/help.git"
	cfg("config", "remote.origin.url", remote)
	cfg("config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	ctx := context.Background()
	if retireHelpMirrorForNewRemote(ctx, mirror, "", "", remote, "main") {
		t.Fatal("the tracked branch was dropped")
	}
	cfg("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	if retireHelpMirrorForNewRemote(ctx, mirror, "", "", remote, "release") {
		t.Fatal("a wildcard refspec was treated as a different branch")
	}
	cfg("config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	if !retireHelpMirrorForNewRemote(ctx, mirror, "", "", remote, "release") {
		t.Fatal("single-branch clone was kept for another branch")
	}
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("work mirror still present: %v", err)
	}
}

func TestHelpReloadClearsAStaleSyncPending(t *testing.T) {
	restoreHelpSeams(t)
	dataRoot := t.TempDir()
	if err := saveHelpSchedule(helpSharedSchedulePath(dataRoot), &helpScheduleFile{
		HubTenantID:         helpSharedScheduleID,
		GitURL:              "https://example.com/help.git",
		GitBranch:           "main",
		Armed:               true,
		OK:                  true,
		MirrorReady:         true,
		SyncPending:         true,
		LastSuccessRevision: "abc",
	}); err != nil {
		t.Fatal(err)
	}
	ReloadHelpSchedules(dataRoot)
	st := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
	if st.SyncPending || !st.Armed || !st.MirrorReady || !st.OK || st.LastSuccessRevision != "abc" {
		t.Fatalf("reload changed more than the stale flag: %+v", st)
	}
	if !HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("reload did not arm the shared timer")
	}
}

func TestHelpScheduleRemoteChangeDropsTheOldRevision(t *testing.T) {
	restoreHelpSeams(t)
	server, _, inst := newHelpSourceServer(t)
	dataRoot := helpDataRootOf(inst)
	const (
		source    = "https://example.com/old.git"
		docs      = "https://example.com/old-docs.git"
		newSource = "https://example.com/new.git"
	)
	if err := saveHelpSchedule(helpSharedSchedulePath(dataRoot), &helpScheduleFile{
		HubTenantID:            helpSharedScheduleID,
		GitURL:                 source,
		GitBranch:              "main",
		DocGitURL:              docs,
		DocGitBranch:           "main",
		Armed:                  true,
		OK:                     true,
		MirrorReady:            true,
		LastSuccessRevision:    "source-old",
		DocOK:                  true,
		DocMirrorReady:         true,
		DocLastSuccessRevision: "docs-old",
	}); err != nil {
		t.Fatal(err)
	}
	same := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"git_url":        source,
		"git_branch":     "main",
		"doc_git_url":    docs,
		"doc_git_branch": "main",
		"sync":           false,
	})
	if same.Code != http.StatusOK {
		t.Fatalf("same remote: %d %s", same.Code, same.Body.String())
	}
	kept := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
	if !kept.MirrorReady || kept.LastSuccessRevision != "source-old" || !kept.DocMirrorReady || kept.DocLastSuccessRevision != "docs-old" {
		t.Fatalf("same remote cleared the published revision: %+v", kept)
	}
	changed := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"git_url":        newSource,
		"git_branch":     "main",
		"doc_git_url":    docs,
		"doc_git_branch": "main",
		"sync":           false,
	})
	if changed.Code != http.StatusOK {
		t.Fatalf("new remote: %d %s", changed.Code, changed.Body.String())
	}
	got := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
	if got.GitURL != newSource || got.MirrorReady || got.OK || got.LastSuccessRevision != "" {
		t.Fatalf("new source remote kept the old revision: %+v", got)
	}
	if !got.DocMirrorReady || got.DocLastSuccessRevision != "docs-old" {
		t.Fatalf("docs revision was cleared with the source remote: %+v", got)
	}
}

func TestDocsSyncStaysPendingWhileTheHEADProbeRuns(t *testing.T) {
	restoreHelpSeams(t)
	root := t.TempDir()
	if err := saveHelpSchedule(helpSharedSchedulePath(root), &helpScheduleFile{
		HubTenantID:  helpSharedScheduleID,
		GitURL:       "https://example.com/help.git",
		GitBranch:    "main",
		DocGitURL:    "https://example.com/docs.git",
		DocGitBranch: "main",
		Armed:        true,
		OK:           true,
		MirrorReady:  true,
	}); err != nil {
		t.Fatal(err)
	}
	var saw, pending, ok bool
	helpDocsPendingBeforeHEAD = func() {
		st, err := readHelpSchedule(helpSharedSchedulePath(root))
		if err != nil || st == nil {
			t.Errorf("schedule during docs probe: %v", err)
			return
		}
		saw = true
		pending = st.SyncPending
		ok = st.OK
	}
	_, st, done := beginHelpDocsSync(context.Background(), root, "tenant-a")
	if done {
		t.Fatalf("docs sync stopped before the probe: %+v", st)
	}
	if !saw || !pending || !ok {
		t.Fatalf("docs probe saw pending=%v ok=%v recorded=%v", pending, ok, saw)
	}
}

func TestSweepInstanceHelpMirrorsWaitsForAReadableGeneration(t *testing.T) {
	dataRoot := t.TempDir()
	writeHelpScheduleFixture(t, dataRoot, "alpha", "tenant-a", true)
	instDir := filepath.Dir(helpScheduleFixturePath(dataRoot, "alpha"))
	for _, name := range []string{helpMirrorDirName, helpDocsMirrorName} {
		if err := os.MkdirAll(filepath.Join(instDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(instDir, name, "kept.txt"), []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sweepInstanceHelpMirrors(dataRoot)
	if _, err := os.Stat(filepath.Join(instDir, helpMirrorDirName, "kept.txt")); err != nil {
		t.Fatalf("unpublished sweep removed the instance source tree: %v", err)
	}
	if st := readHelpScheduleFixture(t, dataRoot, "alpha"); !st.Armed {
		t.Fatal("unpublished sweep disarmed the instance schedule")
	}
	const sourceGen = "abc123"
	if err := agentservice.WriteOnlineHelpCurrent(helpSharedRoot(dataRoot), agentservice.OnlineHelpCurrent{
		SourceGeneration: sourceGen,
	}); err != nil {
		t.Fatal(err)
	}
	sweepInstanceHelpMirrors(dataRoot)
	if _, err := os.Stat(filepath.Join(instDir, helpMirrorDirName, "kept.txt")); err != nil {
		t.Fatalf("a generation name without a tree removed the instance source: %v", err)
	}
	sourceTree := filepath.Join(agentservice.OnlineHelpGenerationDir(helpSharedRoot(dataRoot), sourceGen), helpMirrorDirName)
	if err := os.MkdirAll(sourceTree, 0o755); err != nil {
		t.Fatal(err)
	}
	sweepInstanceHelpMirrors(dataRoot)
	if _, err := os.Stat(filepath.Join(instDir, helpMirrorDirName)); !os.IsNotExist(err) {
		t.Fatalf("published source sweep left the instance source tree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(instDir, helpDocsMirrorName, "kept.txt")); err != nil {
		t.Fatalf("source publish removed the instance docs tree: %v", err)
	}
	if st := readHelpScheduleFixture(t, dataRoot, "alpha"); st.Armed || st.SyncPending {
		t.Fatalf("published sweep left the instance schedule armed: %+v", st)
	}
	const docsGen = "def456"
	cur, err := agentservice.ReadOnlineHelpCurrent(helpSharedRoot(dataRoot))
	if err != nil {
		t.Fatal(err)
	}
	cur.DocsGeneration = docsGen
	if err := agentservice.WriteOnlineHelpCurrent(helpSharedRoot(dataRoot), cur); err != nil {
		t.Fatal(err)
	}
	docsTree := filepath.Join(agentservice.OnlineHelpGenerationDir(helpSharedRoot(dataRoot), docsGen), helpDocsMirrorName)
	if err := os.MkdirAll(docsTree, 0o755); err != nil {
		t.Fatal(err)
	}
	sweepInstanceHelpMirrors(dataRoot)
	if _, err := os.Stat(filepath.Join(instDir, helpDocsMirrorName)); !os.IsNotExist(err) {
		t.Fatalf("published docs sweep left the instance docs tree: %v", err)
	}
}

func TestLegacyHelpScheduleRoutesStayReadOnly(t *testing.T) {
	restoreHelpSeams(t)
	server, _, inst := newHelpSourceServer(t)
	const remote = "https://example.com/help.git"
	put := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     remote,
		"git_branch":  "main",
		"sync":        false,
	})
	if put.Code != http.StatusOK {
		t.Fatalf("shared put = %d %s", put.Code, put.Body.String())
	}
	var gitCalls int
	helpGitObserveArgs = func(args []string) {
		gitCalls++
	}
	legacy := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/schedules/tenant-a", map[string]any{
		"instance_id": inst.ID,
		"git_url":     "https://example.com/other.git",
		"git_branch":  "other",
		"sync":        false,
	})
	if legacy.Code != http.StatusOK || !strings.Contains(legacy.Body.String(), remote) || strings.Contains(legacy.Body.String(), "other.git") {
		t.Fatalf("legacy put = %d %s", legacy.Code, legacy.Body.String())
	}
	sync := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/schedules/tenant-a/sync", map[string]any{})
	if sync.Code != http.StatusOK || !strings.Contains(sync.Body.String(), remote) {
		t.Fatalf("legacy sync = %d %s", sync.Code, sync.Body.String())
	}
	got := helpAdminDo(t, server, http.MethodGet, "/api/v1/admin/help-source/schedules/tenant-b", nil)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), remote) {
		t.Fatalf("legacy get = %d %s", got.Code, got.Body.String())
	}
	dataRoot := helpDataRootOf(inst)
	saved := readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
	if saved.GitURL != remote || saved.GitBranch != "main" || !saved.Armed || saved.SyncPending {
		t.Fatalf("legacy routes rewrote the shared schedule: %+v", saved)
	}
	if gitCalls != 0 {
		t.Fatalf("legacy sync started git %d times", gitCalls)
	}
	assertHelpTimer(t, helpSharedScheduleID, true)
}

func TestHelpScheduleApplySkipsFetch(t *testing.T) {
	restoreHelpSeams(t)
	server, _, inst := newHelpSourceServer(t)
	var observed [][]string
	helpGitObserveArgs = func(args []string) {
		observed = append(observed, append([]string(nil), args...))
	}
	const remote = "https://example.com/help.git"
	rec := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     remote,
		"git_branch":  "main",
		"git_token":   helpSourceTestToken,
		"sync":        false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), helpSourceTestToken) {
		t.Fatal("put response contained the git token")
	}
	var state helpScheduleFile
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode put: %v body = %s", err, rec.Body.String())
	}
	if state.GitURL != remote || state.GitBranch != "main" || !state.Armed || !state.GitTokenSet || state.MirrorReady || state.SyncPending || state.OK {
		t.Fatalf("put state = %+v", state)
	}
	if state.IntervalSec < 86400 || state.IntervalSec > 88200 {
		t.Fatalf("interval = %d", state.IntervalSec)
	}
	if len(observed) != 0 {
		t.Fatalf("skip-sync invoked git: %#v", observed)
	}
	dataRoot := helpDataRootOf(inst)
	mirror := helpGitMirrorDir(dataRoot, "source")
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("skip-sync published a mirror: %v", err)
	}
	schedPath := helpSharedSchedulePath(dataRoot)
	saved := readHelpScheduleAt(t, schedPath)
	if saved.GitURL != remote || saved.IntervalSec < 86400 || saved.IntervalSec > 88200 || !saved.Armed || saved.SyncPending {
		t.Fatalf("saved schedule = %+v", saved)
	}
	if strings.Contains(string(mustRead(t, schedPath)), helpSourceTestToken) {
		t.Fatal("schedule file contained the git token")
	}
	tokenPath := filepath.Join(helpSharedSecretsDir(dataRoot), helpTokenFileName)
	tokenRaw := mustRead(t, tokenPath)
	if strings.TrimSpace(string(tokenRaw)) != helpSourceTestToken {
		t.Fatalf("token file = %q", tokenRaw)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(tokenPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("token mode = %o", info.Mode().Perm())
		}
	}
	assertHelpTimer(t, helpSharedScheduleID, true)
	nextFire, ok := HelpScheduleNextFire(helpSharedScheduleID)
	if !ok {
		t.Fatal("timer has no next fire")
	}
	cleared := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     remote,
		"git_branch":  "main",
		"git_token":   "",
		"sync":        false,
	})
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear status = %d body = %s", cleared.Code, cleared.Body.String())
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Fatalf("empty token left the file: %v", err)
	}
	clearedState := readHelpScheduleAt(t, schedPath)
	if clearedState.GitTokenSet || clearedState.GitURL != remote || clearedState.SyncPending || !clearedState.Armed {
		t.Fatalf("schedule after clear = %+v", clearedState)
	}
	again, ok := HelpScheduleNextFire(helpSharedScheduleID)
	if !ok || !again.Equal(nextFire) {
		t.Fatalf("skip-sync reset the timer %s -> %s", nextFire, again)
	}
	if len(observed) != 0 {
		t.Fatalf("clear invoked git: %#v", observed)
	}
}

func TestHelpSourceFetchKeepsLastTree(t *testing.T) {
	restoreHelpSeams(t)
	remote, _ := seedHelpOrigin(t)
	server, svc, inst := newHelpSourceServer(t)
	var observed [][]string
	helpGitObserveArgs = func(args []string) {
		observed = append(observed, append([]string(nil), args...))
	}
	rec := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     remote,
		"git_branch":  "main",
		"armed":       true,
		"git_token":   helpSourceTestToken,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", rec.Code, rec.Body.String())
	}
	var state helpScheduleFile
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode put: %v body = %s", err, rec.Body.String())
	}
	if !state.OK || !state.MirrorReady || state.SyncPending || state.LastError != "" || !state.Armed {
		t.Fatalf("put state = %+v", state)
	}
	if strings.Contains(rec.Body.String(), helpSourceTestToken) {
		t.Fatal("put response contained the git token")
	}
	dataRoot := svc.DataRoot()
	mirror := helpGitMirrorDir(dataRoot, "source")
	published := helpTestPublishedDir(t, dataRoot, helpMirrorDirName)
	workspace := filepath.Join(inst.RuntimeDir, "workspace")
	if filepath.Clean(inst.Workspace) != filepath.Clean(workspace) {
		t.Fatalf("workspace = %s, runtime workspace = %s", inst.Workspace, workspace)
	}
	rel, err := filepath.Rel(workspace, published)
	if err != nil || !strings.HasPrefix(rel, "..") {
		t.Fatalf("mirror %s is inside workspace %s (%s)", published, workspace, rel)
	}
	got, err := os.ReadFile(filepath.Join(published, "hello.txt"))
	if err != nil {
		t.Fatalf("read published tree: %v", err)
	}
	if string(got) != "two\n" {
		t.Fatalf("published hello.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, "hello.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("workspace contains the mirror file: %v", err)
	}
	if count := helpMirrorGit(t, mirror, "rev-list", "--count", "HEAD"); count != "1" {
		t.Fatalf("shallow commit count = %q", count)
	}
	// The partial+sparse clone keeps source directories and drops the committed
	// build outputs. A git without partial-clone support falls back to a full
	// clone, so the exclusion assertion only applies when the filter stuck.
	if _, err := os.Stat(filepath.Join(mirror, "src", "main.go")); err != nil {
		t.Fatalf("sparse mirror lost a source directory: %v", err)
	}
	filterCmd := exec.Command("git", "-c", "core.longpaths=true", "-C", mirror, "config", "--get", "remote.origin.partialclonefilter")
	filterOut, _ := filterCmd.Output()
	if strings.TrimSpace(string(filterOut)) == "blob:none" {
		if _, err := os.Stat(filepath.Join(mirror, helpMirrorSparseExclude, "app.bin")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("mirror kept the excluded build output: %v", err)
		}
		// The fixture advertises uploadpack.allowFilter. A server that
		// honors it must not have the build blob in the object database;
		// sparse checkout hiding the file is not enough, because read-tree
		// would still have downloaded the ~1.7GB pack.
		if !helpBlobMissing(t, mirror, "HEAD:"+helpMirrorSparseExclude+"/app.bin") {
			t.Fatal("partial clone downloaded the excluded build blob")
		}
	}
	assertHelpGitObserved(t, observed, helpSourceTestToken)
	assertHelpTokenHidden(t, dataRoot, mirror)
	publishedSHA := helpMirrorGit(t, mirror, "rev-parse", "HEAD")
	if publishedSHA != state.LastSuccessRevision {
		t.Fatalf("revision file %s != response %s", publishedSHA, state.LastSuccessRevision)
	}

	origDisk := helpDiskAvailable
	helpDiskAvailable = func(string) (int64, error) { return 1, nil }
	low := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	helpDiskAvailable = origDisk
	if low.Code != http.StatusOK {
		t.Fatalf("low-disk fetch of a published tree status = %d body = %s", low.Code, low.Body.String())
	}
	var lowState helpScheduleFile
	if err := json.Unmarshal(low.Body.Bytes(), &lowState); err != nil {
		t.Fatal(err)
	}
	if !lowState.OK || !lowState.MirrorReady || !lowState.Armed {
		t.Fatalf("published tree was blocked by low disk: %+v", lowState)
	}

	schedPath := helpSharedSchedulePath(dataRoot)
	st := readHelpScheduleAt(t, schedPath)
	st.GitURL = "http://127.0.0.1:1/missing.git"
	if err := saveHelpSchedule(schedPath, st); err != nil {
		t.Fatal(err)
	}
	failed, err := RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
	if err != nil {
		t.Fatalf("failed fetch returned %v", err)
	}
	// The missing URL is a different repository. The old clone is dropped and
	// the old revision is not reported as this URL's publish. The generation
	// already on disk stays until a later clone publishes.
	if failed == nil || failed.OK || failed.KeptPreviousTree || failed.MirrorReady || !failed.Armed {
		t.Fatalf("failed fetch state = %+v", failed)
	}
	if failed.LastSuccessRevision != "" {
		t.Fatalf("old revision kept for the new remote: %s", failed.LastSuccessRevision)
	}
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("old work mirror still present: %v", err)
	}
	if failed.LastError == "" {
		t.Fatal("failed fetch cleared last_error")
	}
	again, err := os.ReadFile(filepath.Join(published, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != "two\n" {
		t.Fatalf("published tree changed to %q", again)
	}
	if !HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("failed fetch disarmed the tenant")
	}

	post := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	if post.Code != http.StatusOK {
		t.Fatalf("post sync status = %d body = %s", post.Code, post.Body.String())
	}
	var postState helpScheduleFile
	if err := json.Unmarshal(post.Body.Bytes(), &postState); err != nil {
		t.Fatal(err)
	}
	if postState.OK || postState.KeptPreviousTree || postState.MirrorReady || !postState.Armed {
		t.Fatalf("post sync state = %+v", postState)
	}
	final, err := os.ReadFile(filepath.Join(published, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(final) != "two\n" {
		t.Fatalf("post sync changed the tree to %q", final)
	}
	// The sync request returns while a slow clone is still running. Wait
	// until that run releases the schedule before pointing it at a new remote.
	deadline := time.Now().Add(30 * time.Second)
	for readHelpScheduleAt(t, schedPath).SyncPending {
		if time.Now().After(deadline) {
			t.Fatal("post sync stayed pending")
		}
		time.Sleep(50 * time.Millisecond)
	}

	other := filepath.Join(t.TempDir(), "other-repo")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = other
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Seed",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	gitIn("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(other, "hello.txt"), []byte("other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn("add", "hello.txt")
	gitIn("commit", "-m", "other")
	switched := readHelpScheduleAt(t, schedPath)
	switched.GitURL = other
	if err := saveHelpSchedule(schedPath, switched); err != nil {
		t.Fatal(err)
	}
	var moved *helpScheduleFile
	for attempt := 0; attempt < 3; attempt++ {
		moved, err = RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
		if err != nil {
			t.Fatalf("reclone returned %v", err)
		}
		if moved != nil && !moved.SyncPending {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if moved == nil || !moved.OK || !moved.MirrorReady || moved.LastSuccessRevision == "" || moved.LastSuccessRevision == publishedSHA {
		t.Fatalf("reclone state = %+v", moved)
	}
	movedFile := filepath.Join(helpTestPublishedDir(t, dataRoot, helpMirrorDirName), "hello.txt")
	movedBody, err := os.ReadFile(movedFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(movedBody) != "other\n" {
		t.Fatalf("recloned hello.txt = %q", movedBody)
	}
}

// TestHelpDocsMirrorSyncsBesideSource pins the second read-only clone: the
// documentation repository lands in <runtime>/help-docs on every sync, its
// state travels beside the source mirror, and a docs failure keeps the
// previously published docs tree.
func TestHelpDocsMirrorSyncsBesideSource(t *testing.T) {
	restoreHelpSeams(t)
	remote, _ := seedHelpOrigin(t)
	docsRemote, docsWork := seedHelpDocsOrigin(t)
	server, svc, inst := newHelpSourceServer(t)

	rec := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id":    inst.ID,
		"git_url":        remote,
		"git_branch":     "main",
		"armed":          true,
		"doc_git_url":    docsRemote,
		"doc_git_branch": "main",
		"doc_git_token":  helpSourceTestToken,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), helpSourceTestToken) {
		t.Fatal("put response contained the docs token")
	}
	var state helpScheduleFile
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode put: %v body = %s", err, rec.Body.String())
	}
	dataRoot := svc.DataRoot()
	if state.SyncPending {
		deadline := time.Now().Add(90 * time.Second)
		for state.SyncPending {
			if time.Now().After(deadline) {
				t.Fatalf("docs publish stayed pending: %+v", state)
			}
			time.Sleep(50 * time.Millisecond)
			state = *readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
		}
	}
	if !state.OK || !state.MirrorReady || !state.DocOK || !state.DocMirrorReady || state.DocLastError != "" || state.SyncPending {
		t.Fatalf("put state = %+v", state)
	}
	if state.DocGitURL != docsRemote || state.DocGitBranch != "main" || !state.DocGitTokenSet {
		t.Fatalf("stored docs remote = %+v", state)
	}
	schedRaw, err := os.ReadFile(helpSharedSchedulePath(dataRoot))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(schedRaw), helpSourceTestToken) {
		t.Fatal("schedule file contained the docs token")
	}
	docTokenRaw := mustRead(t, filepath.Join(helpSharedSecretsDir(dataRoot), helpDocTokenFileName))
	if strings.TrimSpace(string(docTokenRaw)) != helpSourceTestToken {
		t.Fatalf("docs token file = %q", docTokenRaw)
	}
	docsGit := helpGitMirrorDir(dataRoot, "docs")
	docsMirror := helpTestPublishedDir(t, dataRoot, helpDocsMirrorName)
	docsFile := filepath.Join(docsMirror, "faq.md")
	got, err := os.ReadFile(docsFile)
	if err != nil {
		t.Fatalf("read published docs tree: %v", err)
	}
	if string(got) != "faq one\n" {
		t.Fatalf("published faq.md = %q", got)
	}
	publishedDocs := helpMirrorGit(t, docsGit, "rev-parse", "HEAD")
	if publishedDocs != state.DocLastSuccessRevision || publishedDocs == "" {
		t.Fatalf("docs revision file %s != response %s", publishedDocs, state.DocLastSuccessRevision)
	}
	// The docs mirror keeps its whole tree; only the source repo drops build/.
	if _, err := os.Stat(filepath.Join(docsMirror, "guide", "usage.md")); err != nil {
		t.Fatalf("docs mirror lost a nested directory: %v", err)
	}
	if count := helpMirrorGit(t, docsGit, "rev-list", "--count", "HEAD"); count != "1" {
		t.Fatalf("docs shallow commit count = %q", count)
	}

	// A docs update reaches the second mirror without touching the source.
	writeHelpDocsFixture(t, docsWork, "faq.md", "faq two\n")
	syncRec := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	if syncRec.Code != http.StatusOK {
		t.Fatalf("sync status = %d body = %s", syncRec.Code, syncRec.Body.String())
	}
	var synced helpScheduleFile
	if err := json.Unmarshal(syncRec.Body.Bytes(), &synced); err != nil {
		t.Fatal(err)
	}
	if synced.SyncPending {
		deadline := time.Now().Add(90 * time.Second)
		for synced.SyncPending {
			if time.Now().After(deadline) {
				t.Fatalf("docs update stayed pending: %+v", synced)
			}
			time.Sleep(50 * time.Millisecond)
			synced = *readHelpScheduleAt(t, helpSharedSchedulePath(dataRoot))
		}
	}
	if !synced.DocOK || !synced.DocMirrorReady || synced.DocLastError != "" {
		t.Fatalf("synced state = %+v", synced)
	}
	docsFile = filepath.Join(helpTestPublishedDir(t, dataRoot, helpDocsMirrorName), "faq.md")
	got, err = os.ReadFile(docsFile)
	if err != nil || string(got) != "faq two\n" {
		t.Fatalf("updated faq.md = %q err = %v", got, err)
	}

	// A different docs remote that cannot be cloned leaves the published
	// docs files in place and does not mark that remote ready. The source
	// mirror stays published. The next successful sync of the old remote
	// clones it again.
	schedPath := helpSharedSchedulePath(dataRoot)
	broken := readHelpScheduleAt(t, schedPath)
	broken.DocGitURL = filepath.Join(t.TempDir(), "missing.git")
	if err := saveHelpSchedule(schedPath, broken); err != nil {
		t.Fatal(err)
	}
	failed, err := RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
	if err != nil {
		t.Fatalf("failed docs sync returned %v", err)
	}
	if failed == nil || !failed.OK || !failed.MirrorReady || failed.DocKeptPreviousTree || failed.DocMirrorReady || failed.DocLastError == "" || failed.DocLastSuccessRevision != "" {
		t.Fatalf("failed docs state = %+v", failed)
	}
	kept, err := os.ReadFile(filepath.Join(helpTestPublishedDir(t, dataRoot, helpDocsMirrorName), "faq.md"))
	if err != nil || string(kept) != "faq two\n" {
		t.Fatalf("failed docs sync changed the tree: %q err = %v", kept, err)
	}
	recovered := readHelpScheduleAt(t, schedPath)
	recovered.DocGitURL = docsRemote
	if err := saveHelpSchedule(schedPath, recovered); err != nil {
		t.Fatal(err)
	}
	back, err := RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
	if err != nil {
		t.Fatalf("recovered docs sync returned %v", err)
	}
	if back == nil || !back.DocOK || !back.DocMirrorReady || back.DocLastError != "" {
		t.Fatalf("recovered docs state = %+v", back)
	}
}

func TestHelpSourceIncrementalFetch(t *testing.T) {
	restoreHelpSeams(t)
	remote, work := seedHelpOrigin(t)
	server, svc, inst := newHelpSourceServer(t)
	var observed [][]string
	helpGitObserveArgs = func(args []string) {
		observed = append(observed, append([]string(nil), args...))
	}
	rec := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     remote,
		"git_branch":  "main",
		"armed":       true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", rec.Code, rec.Body.String())
	}
	dataRoot := svc.DataRoot()
	mirror := helpGitMirrorDir(dataRoot, "source")
	if !helpBlobMissing(t, mirror, "HEAD:"+helpMirrorSparseExclude+"/app.bin") {
		t.Fatal("first publish downloaded the excluded build blob")
	}
	mark := len(observed)
	same, err := RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
	if err != nil || same == nil || !same.OK || same.LastError != "" {
		t.Fatalf("unchanged sync = %+v err=%v", same, err)
	}
	if paths := helpObservedCheckouts(observed[mark:]); len(paths) != 0 {
		t.Fatalf("unchanged sync checked out %v", paths)
	}
	advanceHelpOrigin(t, work)
	mark = len(observed)
	updated, err := RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
	if err != nil || updated == nil || !updated.OK || updated.LastError != "" {
		t.Fatalf("incremental sync = %+v err=%v", updated, err)
	}
	hello, err := os.ReadFile(filepath.Join(helpTestPublishedDir(t, dataRoot, helpMirrorDirName), "hello.txt"))
	if err != nil || string(hello) != "three\n" {
		t.Fatalf("hello.txt = %q err=%v", hello, err)
	}
	if _, err := os.Stat(filepath.Join(mirror, "src", "main.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mirror, helpMirrorSparseExclude, "app.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incremental sync published build: %v", err)
	}
	if !helpBlobMissing(t, mirror, "HEAD:"+helpMirrorSparseExclude+"/app.bin") {
		t.Fatal("incremental sync downloaded the new build blob")
	}
	paths := helpObservedCheckouts(observed[mark:])
	sawHello := false
	for _, path := range paths {
		if path == "hello.txt" {
			sawHello = true
		}
		if path == "src" || path == "src/main.go" || path == "build" || path == "build/app.bin" {
			t.Fatalf("incremental sync checked out %s in %v", path, paths)
		}
	}
	if !sawHello {
		t.Fatalf("incremental sync did not fetch the changed file: %v", paths)
	}
}

func TestHelpSyncAlreadyRunningDoesNotStartAnother(t *testing.T) {
	restoreHelpSeams(t)
	_, svc, _ := newHelpSourceServer(t)
	mu := helpTenantRunLock(helpSharedScheduleID)
	mu.Lock()
	defer mu.Unlock()
	helpGitLookPath = func(string) (string, error) {
		t.Error("a sync that is already running started another clone")
		return "", errors.New("git should not run")
	}
	start := time.Now()
	st, err := RunHelpSync(context.Background(), svc.DataRoot(), "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if st == nil || !st.SyncPending {
		t.Fatalf("state = %+v", st)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("second sync waited %s", time.Since(start))
	}
}

func TestHelpSourceNeverStartedKeepsArmed(t *testing.T) {
	restoreHelpSeams(t)
	server, svc, inst := newHelpSourceServer(t)
	readyReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/help-source/ready", nil)
	readyRec := httptest.NewRecorder()
	server.Handler().ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusUnauthorized {
		t.Fatalf("ready without secret = %d", readyRec.Code)
	}
	ready := helpAdminDo(t, server, http.MethodGet, "/api/v1/admin/help-source/ready", nil)
	if ready.Code != http.StatusOK || !strings.Contains(ready.Body.String(), `"tools_ready":true`) || !strings.Contains(ready.Body.String(), `"worker":true`) {
		t.Fatalf("ready = %d %s", ready.Code, ready.Body.String())
	}

	schedPath := helpSharedSchedulePath(svc.DataRoot())
	if err := saveHelpSchedule(schedPath, &helpScheduleFile{
		HubTenantID: helpSharedScheduleID,
		InstanceID:  inst.ID,
		GitURL:      "https://help-mirror.invalid/maclaw.git",
		GitBranch:   "main",
		Armed:       true,
		MirrorReady: true,
	}); err != nil {
		t.Fatal(err)
	}
	armHelpScheduleTimer(svc.DataRoot(), helpSharedScheduleID)

	helpGitLookPath = func(string) (string, error) { return "", errors.New("missing") }
	missing := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	if missing.Code != http.StatusBadGateway {
		t.Fatalf("git missing status = %d body = %s", missing.Code, missing.Body.String())
	}
	if !strings.Contains(missing.Body.String(), "git not found") || !strings.Contains(missing.Body.String(), "同步未能开始") || !strings.Contains(missing.Body.String(), "mirror_sync_failed") {
		t.Fatalf("git missing body = %s", missing.Body.String())
	}
	if strings.Contains(missing.Body.String(), `"mirror_ready":false`) {
		t.Fatalf("git missing cleared mirror_ready: %s", missing.Body.String())
	}
	if st := readHelpScheduleAt(t, schedPath); !st.MirrorReady || !st.Armed {
		t.Fatalf("git missing file = %+v", st)
	}

	helpGitLookPath = exec.LookPath
	helpDiskAvailable = func(string) (int64, error) { return 1 << 30, nil }
	low := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	if low.Code != http.StatusBadGateway || !strings.Contains(low.Body.String(), "2GB") {
		t.Fatalf("low disk status = %d body = %s", low.Code, low.Body.String())
	}
	if st := readHelpScheduleAt(t, schedPath); !st.MirrorReady || !st.Armed || !strings.Contains(st.LastError, "2GB") {
		t.Fatalf("low disk file = %+v", st)
	}

	put := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     "https://user:secret@help-mirror.invalid/maclaw.git",
		"git_branch":  "main",
		"armed":       true,
	})
	if put.Code != http.StatusBadRequest {
		t.Fatalf("userinfo remote status = %d body = %s", put.Code, put.Body.String())
	}
	if st := readHelpScheduleAt(t, schedPath); st.GitURL != "https://help-mirror.invalid/maclaw.git" {
		t.Fatalf("invalid remote was stored: %+v", st)
	}
	badDocs := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id":    inst.ID,
		"git_url":        "https://help-mirror.invalid/maclaw.git",
		"git_branch":     "main",
		"armed":          true,
		"doc_git_url":    "https://user:secret@help-mirror.invalid/docs.git",
		"doc_git_branch": "main",
	})
	if badDocs.Code != http.StatusBadRequest {
		t.Fatalf("docs userinfo remote status = %d body = %s", badDocs.Code, badDocs.Body.String())
	}
	if st := readHelpScheduleAt(t, schedPath); st.DocGitURL != "" {
		t.Fatalf("invalid docs remote was stored: %+v", st)
	}

	put = helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     "https://help-mirror.invalid/maclaw.git",
		"git_branch":  "main",
		"armed":       true,
		"git_token":   helpSourceTestToken,
	})
	if put.Code != http.StatusOK {
		t.Fatalf("put during low disk status = %d body = %s", put.Code, put.Body.String())
	}
	if strings.Contains(put.Body.String(), helpSourceTestToken) || !strings.Contains(put.Body.String(), "2GB") {
		t.Fatalf("put body = %s", put.Body.String())
	}
	st := readHelpScheduleAt(t, schedPath)
	if !st.Armed || !st.MirrorReady || !strings.Contains(st.LastError, "2GB") {
		t.Fatalf("put file = %+v", st)
	}
	if strings.Contains(string(mustRead(t, schedPath)), helpSourceTestToken) {
		t.Fatal("schedule file contained the git token")
	}
	if !HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("low disk put disarmed the tenant")
	}
}

// TestHelpScheduleSyncAnswersPendingThenFetchCompletes pins the detached
// sync POST: the handler answers while a first clone is still running
// (sync_pending) instead of holding the Hub client past its timeout, and the
// detached fetch still publishes the tree and settles the schedule file.
func TestHelpScheduleSyncAnswersPendingThenFetchCompletes(t *testing.T) {
	restoreHelpSeams(t)
	remote, _ := seedHelpOrigin(t)
	server, _, inst := newHelpSourceServer(t)
	prevWait := helpPutSyncWait
	helpPutSyncWait = 10 * time.Millisecond
	t.Cleanup(func() { helpPutSyncWait = prevWait })

	rec := helpAdminDo(t, server, http.MethodPut, "/api/v1/admin/help-source/shared", map[string]any{
		"instance_id": inst.ID,
		"git_url":     remote,
		"git_branch":  "main",
		"armed":       true,
		"sync":        false,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body = %s", rec.Code, rec.Body.String())
	}

	post := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	if post.Code != http.StatusOK {
		t.Fatalf("sync status = %d body = %s", post.Code, post.Body.String())
	}
	var postState helpScheduleFile
	if err := json.Unmarshal(post.Body.Bytes(), &postState); err != nil {
		t.Fatalf("decode sync: %v body = %s", err, post.Body.String())
	}
	if !postState.SyncPending || postState.OK {
		t.Fatalf("slow sync did not report pending: %+v", postState)
	}

	schedPath := helpSharedSchedulePath(helpDataRootOf(inst))
	mirror := helpGitMirrorDir(helpDataRootOf(inst), "source")
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := readHelpScheduleAt(t, schedPath)
		if !st.SyncPending {
			if !st.OK || !st.MirrorReady || st.LastError != "" {
				t.Fatalf("detached fetch settled wrong: %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("detached fetch never settled: %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if count := helpMirrorGit(t, mirror, "rev-list", "--count", "HEAD"); count != "1" {
		t.Fatalf("detached clone published count = %q", count)
	}
	// A second POST on a settled mirror answers with the finished fast path
	// (no pending flag): the fetch is incremental and completes inside the
	// normal wait.
	helpPutSyncWait = prevWait
	again := helpAdminDo(t, server, http.MethodPost, "/api/v1/admin/help-source/shared/sync", map[string]any{})
	if again.Code != http.StatusOK {
		t.Fatalf("second sync status = %d body = %s", again.Code, again.Body.String())
	}
	var againState helpScheduleFile
	if err := json.Unmarshal(again.Body.Bytes(), &againState); err != nil {
		t.Fatal(err)
	}
	if !againState.OK || !againState.MirrorReady || againState.SyncPending {
		t.Fatalf("settled second sync = %+v", againState)
	}
}

func TestHelpSyncPendingMarkDoesNotRearmAfterDisarm(t *testing.T) {
	restoreHelpSeams(t)
	_, svc, inst := newHelpSourceServer(t)
	const id = helpSharedScheduleID
	schedPath := helpSharedSchedulePath(svc.DataRoot())
	if err := saveHelpSchedule(schedPath, &helpScheduleFile{
		HubTenantID:         id,
		InstanceID:          inst.ID,
		GitURL:              "https://help-mirror.invalid/maclaw.git",
		GitBranch:           "main",
		Armed:               true,
		OK:                  true,
		MirrorReady:         true,
		LastSuccessRevision: "abc123",
	}); err != nil {
		t.Fatal(err)
	}

	// DELETE takes helpTenantLock and clears Armed. If the pending mark
	// reads the file and only then takes the lock, this hook lands in
	// that gap and the following save writes the armed copy back.
	disarmedInWindow := false
	helpSyncPendingAfterRead = func() {
		mu := helpTenantLock(id)
		if !mu.TryLock() {
			return
		}
		defer mu.Unlock()
		st := readHelpScheduleAt(t, schedPath)
		st.Armed = false
		st.SyncPending = false
		if err := saveHelpSchedule(schedPath, st); err != nil {
			t.Fatal(err)
		}
		disarmedInWindow = true
	}

	st, err := markHelpScheduleSyncPending(svc.DataRoot(), id)
	saved := readHelpScheduleAt(t, schedPath)
	if disarmedInWindow {
		if err == nil || saved.Armed || saved.SyncPending {
			t.Fatalf("pending mark re-armed a disarmed schedule: err=%v saved=%+v", err, saved)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if st == nil || !st.Armed || !st.SyncPending || st.OK || !st.MirrorReady {
		t.Fatalf("pending mark = %+v", st)
	}
	if !saved.Armed || !saved.SyncPending || saved.OK || !saved.MirrorReady || saved.LastSuccessRevision != "abc123" {
		t.Fatalf("schedule after pending mark = %+v", saved)
	}

	mu := helpTenantLock(id)
	mu.Lock()
	saved.Armed = false
	saved.SyncPending = false
	if err := saveHelpSchedule(schedPath, saved); err != nil {
		mu.Unlock()
		t.Fatal(err)
	}
	mu.Unlock()
	if _, err := markHelpScheduleSyncPending(svc.DataRoot(), id); !errors.Is(err, errHelpScheduleNotArmed) {
		t.Fatalf("mark after disarm = %v", err)
	}
	final := readHelpScheduleAt(t, schedPath)
	if final.Armed || final.SyncPending || !final.MirrorReady || final.LastSuccessRevision != "abc123" {
		t.Fatalf("disarm did not stick: %+v", final)
	}
}

func TestHelpSourceDeleteDuringGitDropsPublish(t *testing.T) {
	restoreHelpSeams(t)
	server, svc, inst := newHelpSourceServer(t)
	dataRoot := svc.DataRoot()
	mirror := helpGitMirrorDir(dataRoot, "source")
	if err := os.MkdirAll(filepath.Join(mirror, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	const previousTree = "keep-me\n"
	hello := filepath.Join(mirror, "hello.txt")
	if err := os.WriteFile(hello, []byte(previousTree), 0o644); err != nil {
		t.Fatal(err)
	}
	const previousRev = "previous-rev"
	schedPath := helpSharedSchedulePath(dataRoot)
	if err := saveHelpSchedule(schedPath, &helpScheduleFile{
		HubTenantID:         helpSharedScheduleID,
		InstanceID:          inst.ID,
		GitURL:              "https://help-mirror.invalid/maclaw.git",
		GitBranch:           "main",
		Armed:               true,
		MirrorReady:         true,
		OK:                  true,
		LastSuccessRevision: previousRev,
	}); err != nil {
		t.Fatal(err)
	}
	armHelpScheduleTimer(dataRoot, helpSharedScheduleID)
	if !HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("timer was not armed")
	}

	blockDir := t.TempDir()
	release := filepath.Join(blockDir, "release")
	blocked := filepath.Join(blockDir, "blocked")
	logPath := filepath.Join(blockDir, "git.log")
	t.Setenv(helpGitBlockHelperEnv, "1")
	t.Setenv(helpGitBlockReleaseEnv, release)
	t.Setenv(helpGitBlockStartedEnv, blocked)
	t.Setenv(helpGitBlockTreeEnv, hello)
	t.Setenv(helpGitBlockLogEnv, logPath)
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }

	syncDone := make(chan struct{})
	var syncSt *helpScheduleFile
	var syncErr error
	started := false
	t.Cleanup(func() {
		_ = os.WriteFile(release, []byte("1"), 0o644)
		if !started {
			return
		}
		select {
		case <-syncDone:
		case <-time.After(30 * time.Second):
		}
	})
	started = true
	go func() {
		defer close(syncDone)
		syncSt, syncErr = RunHelpSync(context.Background(), svc.DataRoot(), "tenant-block")
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(blocked); err == nil {
			break
		}
		select {
		case <-syncDone:
			t.Fatalf("sync finished before git blocked: %v %+v", syncErr, syncSt)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("git did not block")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("timer dropped before delete")
	}

	type deleteResult struct {
		rec     *httptest.ResponseRecorder
		elapsed time.Duration
	}
	delDone := make(chan deleteResult, 1)
	go func() {
		start := time.Now()
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/help-source/shared", nil)
		req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		delDone <- deleteResult{rec, time.Since(start)}
	}()
	var deleted deleteResult
	select {
	case deleted = <-delDone:
	case <-time.After(3 * time.Second):
		t.Fatal("DELETE waited on git")
	}
	if deleted.elapsed > 3*time.Second {
		t.Fatalf("DELETE waited %s on git", deleted.elapsed)
	}
	if deleted.rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body = %s", deleted.rec.Code, deleted.rec.Body.String())
	}
	var deleteState helpScheduleFile
	if err := json.Unmarshal(deleted.rec.Body.Bytes(), &deleteState); err != nil {
		t.Fatalf("decode delete: %v body = %s", err, deleted.rec.Body.String())
	}
	if deleteState.Armed || deleteState.SyncPending {
		t.Fatalf("delete response = %+v", deleteState)
	}
	if HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("timer still armed while git is blocked")
	}
	during, err := os.ReadFile(hello)
	if err != nil {
		t.Fatal(err)
	}
	if string(during) != previousTree {
		t.Fatalf("tree changed while git was blocked: %q", during)
	}

	if err := os.WriteFile(release, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-syncDone:
	case <-time.After(20 * time.Second):
		t.Fatal("sync did not finish after git was released")
	}
	if syncErr != nil {
		t.Fatalf("sync after delete: %v", syncErr)
	}
	if syncSt == nil || syncSt.Armed || syncSt.LastSuccessRevision != previousRev {
		t.Fatalf("sync state = %+v", syncSt)
	}
	final, err := os.ReadFile(hello)
	if err != nil {
		t.Fatal(err)
	}
	if string(final) != previousTree {
		t.Fatalf("published tree changed to %q", final)
	}
	saved := readHelpScheduleAt(t, schedPath)
	if saved.Armed || saved.SyncPending || !saved.MirrorReady || saved.LastSuccessRevision != previousRev {
		t.Fatalf("schedule after delete = %+v", saved)
	}
	if HelpScheduleTimerArmed(helpSharedScheduleID) {
		t.Fatal("finished sync rearmed the timer")
	}
	logText := string(mustRead(t, logPath))
	if !strings.Contains(logText, "fetch\n") || strings.Contains(logText, "reset\n") || strings.Contains(logText, "clone\n") {
		t.Fatalf("git log = %q", logText)
	}
}

func newHelpSourceServer(t *testing.T) (*HTTPServer, *agentservice.Service, agentservice.Instance) {
	t.Helper()
	root, err := os.MkdirTemp(os.TempDir(), "hs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	svc, err := agentservice.NewService(agentservice.Config{
		DataRoot:    root,
		TokenSecret: "test-token-secret-0123456789012345",
	}, agentservice.NewMemoryStore(), agentservice.EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, agentservice.CreateTenantInput{Name: "help"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, agentservice.CreateUserInput{TenantID: tenant.ID, Name: "MaClaw Help", Email: "maclaw-help+tenant-a@help.invalid"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, agentservice.Principal{TenantID: tenant.ID, UserID: user.ID}, agentservice.CreateInstanceInput{
		Name:               "maclaw-help",
		Description:        "MaClaw Help read-only source mirror",
		AllowInvalidConfig: true,
	})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	server := NewHTTPServer(svc, "admin-secret", nil)
	if server == nil {
		t.Fatal("nil HTTP server")
	}
	return server, svc, *inst
}

func helpAdminDo(t *testing.T, server *HTTPServer, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("X-MaClaw-Admin-Secret", "admin-secret")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	return rec
}

func seedHelpOrigin(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is not installed")
	}
	bare := filepath.Join(t.TempDir(), "origin.git")
	work := filepath.Join(t.TempDir(), "seed")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		if dir != "" {
			cmd.Dir = dir
		}
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Seed",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	run("", "init", "--bare", bare)
	run("", "init", "-b", "main", work)
	// A nested source directory must survive the sparse checkout, while the
	// committed build output (the product repository keeps ~1.7GB of binaries
	// there) must stay out of the mirror.
	if err := os.MkdirAll(filepath.Join(work, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "build", "app.bin"), []byte("binary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "hello.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "-A")
	run(work, "commit", "-m", "one")
	if err := os.WriteFile(filepath.Join(work, "hello.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "hello.txt")
	run(work, "commit", "-m", "two")
	run(work, "remote", "add", "origin", bare)
	run(work, "push", "-u", "origin", "main")
	run("", "--git-dir", bare, "symbolic-ref", "HEAD", "refs/heads/main")
	// Without these, file:// upload-pack ignores --filter and the test
	// never exercises a real partial clone.
	run("", "--git-dir", bare, "config", "uploadpack.allowFilter", "true")
	run("", "--git-dir", bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	remoteURL := "https://help-mirror.invalid/maclaw.git"
	slash := filepath.ToSlash(bare)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+slash+".insteadof")
	t.Setenv("GIT_CONFIG_VALUE_0", remoteURL)
	return remoteURL, work
}

func seedHelpDocsOrigin(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is not installed")
	}
	bare := filepath.Join(t.TempDir(), "docs-origin.git")
	work := filepath.Join(t.TempDir(), "docs")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		if dir != "" {
			cmd.Dir = dir
		}
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Seed",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	run("", "init", "--bare", bare)
	run("", "init", "-b", "main", work)
	if err := os.MkdirAll(filepath.Join(work, "guide"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"faq.md":           "faq one\n",
		"UserManual_CN.md": "manual one\n",
		"guide/usage.md":   "usage one\n",
	} {
		if err := os.WriteFile(filepath.Join(work, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(work, "add", "-A")
	run(work, "commit", "-m", "docs one")
	run(work, "remote", "add", "origin", bare)
	run(work, "push", "-u", "origin", "main")
	run("", "--git-dir", bare, "symbolic-ref", "HEAD", "refs/heads/main")
	run("", "--git-dir", bare, "config", "uploadpack.allowFilter", "true")
	run("", "--git-dir", bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	// The schedule PUT only accepts http(s) remotes, so the fixture advertises
	// a fake docs URL and maps it onto the local bare repository. The source
	// fixture may already have installed one url.insteadOf mapping, so append a
	// second config entry instead of replacing GIT_CONFIG_COUNT.
	remoteURL := "https://docs-mirror.invalid/maclaw-doc.git"
	slash := filepath.ToSlash(bare)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	index := 0
	if raw := strings.TrimSpace(os.Getenv("GIT_CONFIG_COUNT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			index = n
		}
	}
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(index+1))
	t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", index), "url.file://"+slash+".insteadof")
	t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", index), remoteURL)
	return remoteURL, work
}

func writeHelpDocsFixture(t *testing.T, work, name, body string) {
	t.Helper()
	path := filepath.Join(work, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", work}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Seed",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	run("add", name)
	run("commit", "-m", "update "+name)
	run("push", "origin", "main")
}

func advanceHelpOrigin(t *testing.T, work string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(work, "hello.txt"), []byte("three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "build", "app.bin"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", work, "-c", "core.autocrlf=false"}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Seed",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	run("add", "hello.txt", "build/app.bin")
	run("commit", "-m", "three")
	run("push", "origin", "main")
}

func helpObservedCheckouts(observed [][]string) []string {
	var paths []string
	for _, args := range observed {
		if helpGitSubcommand(args) != "checkout" || len(args) == 0 {
			continue
		}
		paths = append(paths, args[len(args)-1])
	}
	return paths
}

func helpBlobMissing(t *testing.T, mirror, spec string) bool {
	t.Helper()
	oid := helpMirrorGit(t, mirror, "rev-parse", spec)
	out := helpMirrorGit(t, mirror, "rev-list", "--objects", "--missing=print", "HEAD")
	return strings.Contains(out, "?"+oid)
}

func helpMirrorGit(t *testing.T, mirror string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.longpaths=true", "-C", mirror}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func assertHelpGitObserved(t *testing.T, observed [][]string, token string) {
	t.Helper()
	if len(observed) == 0 {
		t.Fatal("git was not invoked")
	}
	sawClone := false
	sawFilter := false
	for _, args := range observed {
		if len(args) < 2 || args[0] != "-c" || args[1] != "core.hooksPath="+os.DevNull {
			t.Fatalf("git invocation missing hooks prefix: %#v", args)
		}
		joined := strings.Join(args, "\x00")
		if strings.Contains(joined, token) {
			t.Fatalf("git argv contained the token: %#v", args)
		}
		for _, arg := range args {
			if arg == "commit" || arg == "push" {
				t.Fatalf("git argv used %s: %#v", arg, args)
			}
		}
		if helpGitSubcommand(args) == "clone" {
			sawClone = true
			if !containsArg(args, "--depth") || !containsArg(args, "1") || !containsArg(args, "--no-checkout") {
				t.Fatalf("clone was not a metadata-only shallow clone: %#v", args)
			}
			if containsArg(args, "--filter=blob:none") {
				sawFilter = true
			}
			if !containsArg(args, "http.postBuffer="+helpHTTPPostBuffer) {
				t.Fatalf("clone missing postBuffer: %#v", args)
			}
		}
		if helpGitSubcommand(args) == "checkout" {
			for _, arg := range args {
				if arg == "build" || arg == "build/app.bin" {
					t.Fatalf("checkout requested the excluded build output: %#v", args)
				}
			}
		}
	}
	if !sawClone {
		t.Fatalf("no clone invocation: %#v", observed)
	}
	if !sawFilter {
		t.Fatalf("no clone requested a partial clone: %#v", observed)
	}
}

func helpGitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		return args[i]
	}
	return ""
}

func helpDataRootOf(inst agentservice.Instance) string {
	marker := string(os.PathSeparator) + "tenants" + string(os.PathSeparator)
	i := strings.Index(inst.RuntimeDir, marker)
	if i < 0 {
		return ""
	}
	return inst.RuntimeDir[:i]
}

func helpTestPublishedDir(t *testing.T, dataRoot, dirName string) string {
	t.Helper()
	cur, err := agentservice.ReadOnlineHelpCurrent(helpSharedRoot(dataRoot))
	if err != nil {
		t.Fatalf("current.json: %v", err)
	}
	gen := cur.SourceGeneration
	if dirName == helpDocsMirrorName {
		gen = cur.DocsGeneration
	}
	if gen == "" {
		t.Fatalf("no published %s generation", dirName)
	}
	return filepath.Join(agentservice.OnlineHelpGenerationDir(helpSharedRoot(dataRoot), gen), dirName)
}

func assertHelpTokenHidden(t *testing.T, dataRoot, mirror string) {
	t.Helper()
	gitDir, err := helpGitDir(mirror)
	if err != nil {
		t.Fatalf("git dir: %v", err)
	}
	secrets := helpSharedSecretsDir(dataRoot)
	paths := []string{
		helpSharedSchedulePath(dataRoot),
		filepath.Join(gitDir, "config"),
		filepath.Join(secrets, helpAskpassName),
	}
	if info, statErr := os.Lstat(filepath.Join(mirror, ".git")); statErr == nil && !info.IsDir() {
		paths = append(paths, filepath.Join(mirror, ".git"))
	}
	for _, path := range paths {
		raw := mustRead(t, path)
		if strings.Contains(string(raw), helpSourceTestToken) {
			t.Fatalf("%s contained the git token", path)
		}
	}
	tokenRaw := mustRead(t, filepath.Join(secrets, helpTokenFileName))
	if strings.TrimSpace(string(tokenRaw)) != helpSourceTestToken {
		t.Fatalf("token file = %q", tokenRaw)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return raw
}

func assertHelpTimer(t *testing.T, id string, armed bool) {
	t.Helper()
	if HelpScheduleTimerArmed(id) != armed {
		t.Fatalf("timer %s armed = %v", id, !armed)
	}
	if !armed {
		return
	}
	next, ok := HelpScheduleNextFire(id)
	if !ok {
		t.Fatalf("timer %s has no next fire", id)
	}
	delay := time.Until(next)
	if delay < 24*time.Hour-time.Second || delay > 24*time.Hour+30*time.Minute+time.Second {
		t.Fatalf("timer %s delay = %s", id, delay)
	}
}

func helpScheduleFixturePath(dataRoot, name string) string {
	return filepath.Join(dataRoot, "tenants", name, "users", "u", "instances", "i", helpScheduleFileName)
}

func writeHelpScheduleFixture(t *testing.T, dataRoot, name, hubTenantID string, armed bool) {
	t.Helper()
	if err := saveHelpSchedule(helpScheduleFixturePath(dataRoot, name), &helpScheduleFile{
		HubTenantID: hubTenantID,
		InstanceID:  "inst-" + name,
		GitURL:      "https://help-mirror.invalid/maclaw.git",
		GitBranch:   "main",
		Armed:       armed,
	}); err != nil {
		t.Fatal(err)
	}
}

func readHelpScheduleFixture(t *testing.T, dataRoot, name string) *helpScheduleFile {
	t.Helper()
	return readHelpScheduleAt(t, helpScheduleFixturePath(dataRoot, name))
}

func readHelpScheduleAt(t *testing.T, path string) *helpScheduleFile {
	t.Helper()
	st, err := readHelpSchedule(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func runHelpGitFake() int {
	switch os.Getenv(helpGitFakeModeEnv) {
	case "listing":
		return helpGitFakeListing()
	case "same":
		return helpGitFakeSame()
	case "diff":
		return helpGitFakeDiff()
	case "difffail":
		return helpGitFakeDiffFail()
	case "longerr":
		return helpGitFakeLongErr()
	default:
		_, _ = os.Stderr.WriteString("unknown help git fake mode\n")
		return 2
	}
}

func helpGitFakeListing() int {
	if helpGitSubcommand(os.Args[1:]) != "ls-tree" {
		if helpGitSubcommand(os.Args[1:]) == "checkout" {
			helpGitFakeLog(os.Args[len(os.Args)-1])
			return 0
		}
		return 0
	}
	spec := os.Args[len(os.Args)-1]
	if strings.Contains(spec, ":") {
		_, _ = os.Stderr.WriteString("not a tree\n")
		return 1
	}
	raw, err := os.ReadFile(os.Getenv(helpGitFakeFileEnv))
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		return 1
	}
	for _, name := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if name == "" {
			continue
		}
		_, _ = os.Stdout.WriteString(name)
		_, _ = os.Stdout.Write([]byte{0})
	}
	_, _ = os.Stderr.WriteString("warning: not a filename\n")
	return 0
}

func helpGitFakeSame() int {
	if helpGitSubcommand(os.Args[1:]) == "rev-parse" {
		_, _ = os.Stdout.WriteString(os.Getenv(helpGitFakeSHAEnv) + "\n")
		return 0
	}
	helpGitFakeLog("bad " + helpGitSubcommand(os.Args[1:]))
	return 2
}

func helpGitFakeDiff() int {
	switch helpGitSubcommand(os.Args[1:]) {
	case "rev-parse":
		_, _ = os.Stdout.WriteString(os.Getenv(helpGitFakeSHAEnv) + "\n")
		return 0
	case "diff-tree":
		_, _ = os.Stdout.Write([]byte("src/a.go\x00build/app.bin\x00hello.txt\x00docs/n.txt\x00"))
		return 0
	case "checkout":
		helpGitFakeLog(os.Args[len(os.Args)-1])
		return 0
	default:
		helpGitFakeLog("bad " + helpGitSubcommand(os.Args[1:]))
		return 2
	}
}

func helpGitFakeDiffFail() int {
	switch helpGitSubcommand(os.Args[1:]) {
	case "rev-parse":
		_, _ = os.Stdout.WriteString(os.Getenv(helpGitFakeSHAEnv) + "\n")
		return 0
	case "diff-tree":
		_, _ = os.Stderr.WriteString("fatal: bad object\n")
		return 1
	case "ls-tree":
		_, _ = os.Stdout.Write([]byte("hello.txt\x00build\x00"))
		return 0
	case "checkout":
		helpGitFakeLog(os.Args[len(os.Args)-1])
		return 0
	default:
		return 0
	}
}

func helpGitFakeLongErr() int {
	var buf bytes.Buffer
	buf.WriteString(strings.Repeat("x", 600))
	buf.WriteString("\nfatal: early EOF\nsecret-token\n")
	_, _ = os.Stderr.Write(buf.Bytes())
	return 1
}

func helpGitFakeLog(line string) {
	path := os.Getenv(helpGitFakeLogEnv)
	if path == "" || line == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

func runHelpGitBlockHelper() int {
	sub := helpGitSubcommand(os.Args[1:])
	helpGitBlockNote(sub)
	switch sub {
	case "rev-parse":
		_, _ = os.Stdout.WriteString(helpGitBlockHEAD + "\n")
		return 0
	case "fetch", "clone":
		if blocked := os.Getenv(helpGitBlockStartedEnv); blocked != "" {
			_ = os.WriteFile(blocked, []byte(sub), 0o644)
		}
		release := os.Getenv(helpGitBlockReleaseEnv)
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			if release != "" {
				if _, err := os.Stat(release); err == nil {
					return 0
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		_, _ = os.Stderr.WriteString("help git block timed out\n")
		return 2
	case "reset":
		if tree := os.Getenv(helpGitBlockTreeEnv); tree != "" {
			_ = os.WriteFile(tree, []byte("published-over\n"), 0o644)
		}
		return 0
	case "config":
		// The fixture mirror has no config. Real git exits 1 for a missing
		// key; exiting 0 with empty output makes the mirror look like a
		// different remote and gets it retired before the fetch blocks.
		return 1
	default:
		return 0
	}
}

// TestHelpGitVersionSupportsProtocolV2 pins the version gate. Protocol v2
// needs git 2.18 (experimental there, the default from 2.26). Ubuntu 18.04
// ships git 2.17.1, which refuses the value outright.
func TestHelpGitVersionSupportsProtocolV2(t *testing.T) {
	cases := []struct {
		out  string
		want bool
	}{
		{out: "git version 2.17.1", want: false},
		{out: "git version 1.9.5", want: false},
		{out: "git version 2.18.0", want: true},
		{out: "git version 2.26.2", want: true},
		{out: "git version 3.0.1", want: true},
		{out: "git version 2.39.3 (Apple Git-145)", want: true},
		{out: "git version", want: false},
		{out: "", want: false},
	}
	for _, tc := range cases {
		if got := helpGitVersionSupportsProtocolV2(tc.out); got != tc.want {
			t.Fatalf("helpGitVersionSupportsProtocolV2(%q) = %v, want %v", tc.out, got, tc.want)
		}
	}
}

// TestHelpGitNetworkConfigsSkipsProtocolV2OnOldGit pins the gate on the
// flags. An old git must never be handed protocol.version=2: it dies with
// "fatal: unknown value for config 'protocol.version': 2" before the fetch
// starts, so the mirror never advances.
func TestHelpGitNetworkConfigsSkipsProtocolV2OnOldGit(t *testing.T) {
	restoreHelpSeams(t)
	helpGitSupportsProtocolV2 = func() bool { return false }
	for _, arg := range helpGitNetworkConfigs() {
		if strings.Contains(arg, "protocol.version") {
			t.Fatalf("an old git must not be told protocol.version: %v", helpGitNetworkConfigs())
		}
	}
	helpGitSupportsProtocolV2 = func() bool { return true }
	found := false
	for _, arg := range helpGitNetworkConfigs() {
		if arg == "protocol.version=2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a new git must keep protocol.version=2: %v", helpGitNetworkConfigs())
	}
}

// TestPersistHelpGitTransportDropsProtocolVersionOnOldGit pins the repair. A
// mirror whose repository config already carries protocol.version=2 (an
// older build wrote it there) fails every later fetch, because the nested
// blob fetch reads that config and not the parent's -c flags. An old git
// must have the key removed instead.
func TestPersistHelpGitTransportDropsProtocolVersionOnOldGit(t *testing.T) {
	restoreHelpSeams(t)
	helpGitLookPath = func(string) (string, error) { return os.Args[0], nil }
	t.Setenv(helpGitFakeHelperEnv, "1")
	t.Setenv(helpGitFakeModeEnv, "listing")
	var observed [][]string
	helpGitObserveArgs = func(args []string) {
		observed = append(observed, append([]string(nil), args...))
	}
	dir := t.TempDir()

	helpGitSupportsProtocolV2 = func() bool { return false }
	if err := persistHelpGitTransport(context.Background(), dir, "", "", ""); err != nil {
		t.Fatalf("persistHelpGitTransport: %v", err)
	}
	unset := 0
	wrote := 0
	for _, args := range observed {
		if len(args) < 3 {
			continue
		}
		tail := args[len(args)-3:]
		if tail[0] != "config" {
			continue
		}
		switch {
		case len(tail) == 3 && tail[1] == "--unset" && tail[2] == "protocol.version":
			unset++
		case len(tail) == 3 && tail[1] == "protocol.version" && tail[2] == "2":
			wrote++
		}
	}
	if unset != 1 {
		t.Fatalf("an old git must remove protocol.version once: %d (%#v)", unset, observed)
	}
	if wrote != 0 {
		t.Fatalf("an old git must not write protocol.version: %d (%#v)", wrote, observed)
	}

	observed = nil
	helpGitSupportsProtocolV2 = func() bool { return true }
	if err := persistHelpGitTransport(context.Background(), dir, "", "", ""); err != nil {
		t.Fatalf("persistHelpGitTransport: %v", err)
	}
	unset, wrote = 0, 0
	for _, args := range observed {
		if len(args) < 3 {
			continue
		}
		tail := args[len(args)-3:]
		if tail[0] != "config" {
			continue
		}
		switch {
		case len(tail) == 3 && tail[1] == "--unset" && tail[2] == "protocol.version":
			unset++
		case len(tail) == 3 && tail[1] == "protocol.version" && tail[2] == "2":
			wrote++
		}
	}
	if wrote != 1 {
		t.Fatalf("a new git must write protocol.version=2 once: %d (%#v)", wrote, observed)
	}
	if unset != 0 {
		t.Fatalf("a new git must not remove protocol.version: %d (%#v)", unset, observed)
	}
}

func helpGitBlockNote(sub string) {
	logPath := os.Getenv(helpGitBlockLogEnv)
	if logPath == "" || sub == "" {
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(sub + "\n")
	_ = f.Close()
}
