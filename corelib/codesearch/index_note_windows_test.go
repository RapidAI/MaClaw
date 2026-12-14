//go:build windows

package codesearch

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNoteChangedReadsDirectoriesInsteadOfEachFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	top := filepath.Join(root, "a.go")
	nested := filepath.Join(root, "sub", "b.go")
	if err := os.WriteFile(top, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &corpus{root: root, meta: map[string]fileSnap{
		"a.go":     snapOf(t, top),
		"sub/b.go": snapOf(t, nested),
	}}

	stats := 0
	orig := noteLstat
	noteLstat = func(string) (os.FileInfo, error) {
		stats++
		return nil, os.ErrInvalid
	}
	t.Cleanup(func() { noteLstat = orig })

	noteChanged(c)
	if stats != 0 {
		t.Fatalf("idle reconcile statted %d files", stats)
	}
	if noted(top) || noted(nested) {
		t.Fatal("an unchanged file was marked dirty")
	}

	if err := os.WriteFile(nested, []byte("package b\n\nfunc F() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noteChanged(c)
	if stats != 0 {
		t.Fatalf("a changed file was statted individually, stats=%d", stats)
	}
	if !noted(nested) || noted(top) {
		t.Fatalf("dirty top=%v nested=%v", noted(top), noted(nested))
	}

	if err := os.Remove(top); err != nil {
		t.Fatal(err)
	}
	noteChanged(c)
	if !noted(top) {
		t.Fatal("a deleted file was not marked dirty")
	}
}

func TestNoteChangedMatchesADifferentCaseWithoutStatting(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "MixCase.go")
	if err := os.WriteFile(path, []byte("package mix\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &corpus{root: root, meta: map[string]fileSnap{
		"mixcase.go": snapOf(t, path),
	}}

	stats := 0
	orig := noteLstat
	noteLstat = func(string) (os.FileInfo, error) {
		stats++
		return nil, os.ErrInvalid
	}
	t.Cleanup(func() { noteLstat = orig })

	noteChanged(c)
	if stats != 0 {
		t.Fatalf("case-different file was statted %d times", stats)
	}
	if noted(path) {
		t.Fatal("an unchanged case-different file was marked dirty")
	}

	if err := os.WriteFile(path, []byte("package mix\n\nfunc F() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noteChanged(c)
	if stats != 0 {
		t.Fatalf("changed case-different file was statted %d times", stats)
	}
	if !noted(path) {
		t.Fatal("a changed case-different file was not marked dirty")
	}
}

func TestNoteChangedFallsBackToLstatWhenTheListingFails(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &corpus{root: root, meta: map[string]fileSnap{"a.go": snapOf(t, path)}}

	origList := noteReadDir
	noteReadDir = func(string) ([]os.DirEntry, error) { return nil, os.ErrPermission }
	t.Cleanup(func() { noteReadDir = origList })

	stats := 0
	orig := noteLstat
	noteLstat = func(name string) (os.FileInfo, error) {
		stats++
		return os.Lstat(name)
	}
	t.Cleanup(func() { noteLstat = orig })

	noteChanged(c)
	if stats != 1 {
		t.Fatalf("fallback statted %d files, want 1", stats)
	}
	if noted(path) {
		t.Fatal("fallback marked an unchanged file dirty")
	}
}

func TestGitignoreReloadReusesTheStampListing(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("a.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &corpus{
		root:       root,
		dirs:       map[string]time.Time{"": dirInfo.ModTime()},
		gitignores: map[string]time.Time{"": {}},
		meta:       map[string]fileSnap{"a.go": snapOf(t, file)},
	}
	lists := 0
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			lists++
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })

	beginReconcileListings()
	syncCorpusTree(c)
	endReconcileListings()
	if lists != 1 {
		t.Fatalf("gitignore reload listed the directory %d times, want 1", lists)
	}
	if !noted(file) {
		t.Fatal("a file hidden by the reloaded gitignore was not noted")
	}
}

func TestRecoveredDirectoryListingReplacesTheFailedOne(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	gitignore := filepath.Join(root, ".gitignore")
	if err := os.WriteFile(gitignore, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	giInfo, err := os.Stat(gitignore)
	if err != nil {
		t.Fatal(err)
	}
	snap := snapOf(t, file)
	snap.size++
	c := &corpus{
		root:       root,
		dirs:       map[string]time.Time{"": dirInfo.ModTime().Add(-time.Hour)},
		gitignores: map[string]time.Time{"": giInfo.ModTime()},
		meta:       map[string]fileSnap{"a.go": snap},
	}
	calls := 0
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			calls++
			if calls == 1 {
				return nil, os.ErrPermission
			}
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })
	stats := 0
	origStat := noteLstat
	noteLstat = func(string) (os.FileInfo, error) {
		stats++
		return nil, os.ErrInvalid
	}
	t.Cleanup(func() { noteLstat = origStat })

	beginReconcileListings()
	syncCorpusTree(c)
	noteChanged(c)
	endReconcileListings()
	if calls != 2 {
		t.Fatalf("directory listings = %d, want 2", calls)
	}
	if stats != 0 {
		t.Fatalf("recovered listing still statted %d files", stats)
	}
	if !noted(file) {
		t.Fatal("file seen by the recovered listing was not noted")
	}
}

func TestChangedDirectoryReusesTheGitignoreListing(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &corpus{
		root:       root,
		dirs:       map[string]time.Time{"": dirInfo.ModTime().Add(-time.Hour)},
		gitignores: map[string]time.Time{"": dirInfo.ModTime()},
		meta:       map[string]fileSnap{},
	}
	lists := 0
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			lists++
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })

	beginReconcileListings()
	syncCorpusTree(c)
	noteChanged(c)
	endReconcileListings()
	if lists != 1 {
		t.Fatalf("changed directory listed %d times, want 1", lists)
	}
	if !noted(file) {
		t.Fatal("a new file in a changed directory was not noted")
	}
}

func TestChildDirectoryUsesTheParentListing(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "pkg")
	if err := os.Mkdir(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "b.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	pkgInfo, err := os.Stat(pkg)
	if err != nil {
		t.Fatal(err)
	}
	c := &corpus{
		root: root,
		dirs: map[string]time.Time{
			"":    rootInfo.ModTime(),
			"pkg": pkgInfo.ModTime(),
		},
		meta: map[string]fileSnap{"a.go": snapOf(t, filepath.Join(root, "a.go"))},
	}

	var stats atomic.Int32
	dirStatNote.Store(func(name string) {
		clean := filepath.Clean(name)
		if clean == filepath.Clean(root) || clean == filepath.Clean(pkg) {
			stats.Add(1)
		}
	})
	t.Cleanup(func() { dirStatNote.Store((func(string))(nil)) })

	beginReconcileListings()
	syncCorpusTree(c)
	endReconcileListings()
	if got := stats.Load(); got != 1 {
		t.Fatalf("idle reconcile statted %d directories, want 1", got)
	}
	c.mu.Lock()
	_, kept := c.dirs["pkg"]
	c.mu.Unlock()
	if !kept {
		t.Fatal("an unchanged child directory was dropped")
	}

	if err := os.RemoveAll(pkg); err != nil {
		t.Fatal(err)
	}
	beginReconcileListings()
	syncCorpusTree(c)
	endReconcileListings()
	c.mu.Lock()
	_, kept = c.dirs["pkg"]
	c.mu.Unlock()
	if kept {
		t.Fatal("a deleted child directory stayed in the tree")
	}
}

func TestIndexedDirRecoversAfterTheGitignoreListingFails(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	gitignore := filepath.Join(root, ".gitignore")
	if err := os.WriteFile(gitignore, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	giInfo, err := os.Stat(gitignore)
	if err != nil {
		t.Fatal(err)
	}
	snap := snapOf(t, file)
	snap.size++
	c := &corpus{
		root:       root,
		dirs:       map[string]time.Time{"": dirInfo.ModTime()},
		gitignores: map[string]time.Time{"": giInfo.ModTime()},
		meta:       map[string]fileSnap{"a.go": snap},
	}
	calls := 0
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			calls++
			if calls == 1 {
				return nil, os.ErrPermission
			}
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })
	stats := 0
	origStat := noteLstat
	noteLstat = func(string) (os.FileInfo, error) {
		stats++
		return nil, os.ErrInvalid
	}
	t.Cleanup(func() { noteLstat = origStat })

	beginReconcileListings()
	syncCorpusTree(c)
	noteChanged(c)
	endReconcileListings()
	if calls != 2 {
		t.Fatalf("directory listings = %d, want 2", calls)
	}
	if stats != 0 {
		t.Fatalf("recovered listing still statted %d files", stats)
	}
	if !noted(file) {
		t.Fatal("file seen by the recovered listing was not noted")
	}
}

func TestFilelessParentStillStatsItsChild(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "pkg")
	if err := os.Mkdir(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "b.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	pkgInfo, err := os.Stat(pkg)
	if err != nil {
		t.Fatal(err)
	}
	c := &corpus{root: root, dirs: map[string]time.Time{
		"":    rootInfo.ModTime(),
		"pkg": pkgInfo.ModTime(),
	}}
	lists := 0
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			lists++
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })
	var stats atomic.Int32
	dirStatNote.Store(func(name string) {
		clean := filepath.Clean(name)
		if clean == filepath.Clean(root) || clean == filepath.Clean(pkg) {
			stats.Add(1)
		}
	})
	t.Cleanup(func() { dirStatNote.Store((func(string))(nil)) })

	beginReconcileListings()
	syncCorpusTree(c)
	endReconcileListings()
	if lists != 0 {
		t.Fatalf("a parent with no indexed file was listed %d times", lists)
	}
	if got := stats.Load(); got != 2 {
		t.Fatalf("statted %d directories, want 2", got)
	}
	c.mu.Lock()
	_, kept := c.dirs["pkg"]
	c.mu.Unlock()
	if !kept {
		t.Fatal("an unchanged child directory was dropped")
	}
}

func TestReconcileListsADirectoryOnceForGitignoreAndFiles(t *testing.T) {
	root := t.TempDir()
	ignore := filepath.Join(root, ".gitignore")
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(ignore, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	giInfo, err := os.Stat(ignore)
	if err != nil {
		t.Fatal(err)
	}
	c := &corpus{
		root:       root,
		dirs:       map[string]time.Time{"": dirInfo.ModTime()},
		gitignores: map[string]time.Time{"": giInfo.ModTime()},
		meta:       map[string]fileSnap{"a.go": snapOf(t, file)},
	}

	lists := 0
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			lists++
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })

	beginReconcileListings()
	if syncCorpusTree(c) {
		t.Fatal("an unchanged tree asked for a rebuild")
	}
	noteChanged(c)
	endReconcileListings()
	if lists != 1 {
		t.Fatalf("directory listed %d times, want 1", lists)
	}
	if noted(file) {
		t.Fatal("an unchanged file was marked dirty")
	}

	if err := os.WriteFile(ignore, []byte("secret\n*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !gitignoreStampChanged(root, "", map[string]time.Time{"": giInfo.ModTime()}) {
		t.Fatal("a rewritten gitignore was treated as unchanged")
	}
}

func TestPanicDropsTheListingCache(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := noteReadDir
	noteReadDir = func(string) ([]os.DirEntry, error) {
		return []os.DirEntry{}, nil
	}
	t.Cleanup(func() { noteReadDir = orig })
	func() {
		defer func() { _ = recover() }()
		reconcileListingsPass(func() {
			_, _ = cachedNoteReadDir(root)
			panic("reconcile failed")
		})
	}()

	lists := 0
	noteReadDir = func(string) ([]os.DirEntry, error) {
		lists++
		return os.ReadDir(root)
	}
	entries, err := cachedNoteReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if lists != 1 {
		t.Fatalf("listing cache stayed on after the pass failed, lists=%d", lists)
	}
	found := false
	for _, entry := range entries {
		if entry.Name() == "a.go" {
			found = true
		}
	}
	if !found {
		t.Fatal("the next read did not see a.go")
	}
}

func TestIdleChildDirectoryIsNotWalkedAgain(t *testing.T) {
	root := t.TempDir()
	pkg := filepath.Join(root, "pkg")
	if err := os.Mkdir(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "b.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	pkgInfo, err := os.Stat(pkg)
	if err != nil {
		t.Fatal(err)
	}
	c := &corpus{
		root: root,
		dirs: map[string]time.Time{
			"":    rootInfo.ModTime(),
			"pkg": pkgInfo.ModTime(),
		},
		meta: map[string]fileSnap{"a.go": snapOf(t, filepath.Join(root, "a.go"))},
	}
	var pkgLists atomic.Int32
	orig := noteReadDir
	noteReadDir = func(name string) ([]os.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(pkg) {
			pkgLists.Add(1)
		}
		return os.ReadDir(name)
	}
	t.Cleanup(func() { noteReadDir = orig })

	reconcileListingsPass(func() { syncCorpusTree(c) })
	first := pkgLists.Load()
	reconcileListingsPass(func() { syncCorpusTree(c) })
	second := pkgLists.Load() - first
	if second != 0 {
		t.Fatalf("unchanged child directory was walked again, listings=%d", second)
	}
}

func TestStaleListingDoesNotEnterTheNextPass(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(file, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var closeRelease sync.Once
	finish := func() { closeRelease.Do(func() { close(release) }) }
	orig := noteReadDir
	noteReadDir = func(string) ([]os.DirEntry, error) {
		once.Do(func() { close(started) })
		<-release
		return []os.DirEntry{}, nil
	}
	t.Cleanup(func() {
		noteReadDir = orig
		finish()
	})

	beginReconcileListings()
	done := make(chan struct{})
	go func() {
		_, _ = cachedNoteReadDir(root)
		close(done)
	}()
	<-started
	endReconcileListings()
	beginReconcileListings()
	finish()
	<-done

	lists := 0
	noteReadDir = func(string) ([]os.DirEntry, error) {
		lists++
		return os.ReadDir(root)
	}
	entries, err := cachedNoteReadDir(root)
	endReconcileListings()
	if err != nil {
		t.Fatal(err)
	}
	if lists != 1 {
		t.Fatalf("next pass reused a stale listing, lists=%d", lists)
	}
	found := false
	for _, entry := range entries {
		if entry.Name() == "a.go" {
			found = true
		}
	}
	if !found {
		t.Fatal("next pass did not see a.go")
	}
}

func snapOf(t *testing.T, path string) fileSnap {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fileSnap{size: info.Size(), mod: info.ModTime()}
}

func noted(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	_, ok := dirtyNotes[noteKey(filepath.Clean(abs))]
	return ok
}
