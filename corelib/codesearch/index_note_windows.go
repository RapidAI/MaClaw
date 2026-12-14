//go:build windows

package codesearch

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// noteReadDir lists one directory. Windows directory entries already include
// the size and mtime Lstat would return, so one listing covers every indexed
// file in that directory. A failed listing falls back to per-file Lstat.
var noteReadDir = os.ReadDir

// reconcileListings keeps directory listings for one reconcile pass. The
// gitignore check and the file-identity check otherwise each list the same
// directory. The cache is off outside that pass, so a test that changes a
// directory between two calls still sees the change.
var reconcileListings struct {
	mu   sync.Mutex
	on   bool
	gen  uint64
	dirs map[string][]os.DirEntry
	err  map[string]error
}

func beginReconcileListings() {
	reconcileListings.mu.Lock()
	reconcileListings.on = true
	reconcileListings.gen++
	reconcileListings.dirs = make(map[string][]os.DirEntry)
	reconcileListings.err = make(map[string]error)
	reconcileListings.mu.Unlock()
}

func endReconcileListings() {
	reconcileListings.mu.Lock()
	reconcileListings.on = false
	reconcileListings.gen++
	reconcileListings.dirs = nil
	reconcileListings.err = nil
	reconcileListings.mu.Unlock()
}

func cachedNoteReadDir(name string) ([]os.DirEntry, error) {
	key := filepath.Clean(name)
	reconcileListings.mu.Lock()
	on := reconcileListings.on
	gen := reconcileListings.gen
	if on {
		// A later successful listing replaces an earlier failure. The file
		// check must use that listing; the failure would stat every file.
		if entries, ok := reconcileListings.dirs[key]; ok {
			reconcileListings.mu.Unlock()
			return entries, nil
		}
		if err, ok := reconcileListings.err[key]; ok {
			reconcileListings.mu.Unlock()
			return nil, err
		}
	}
	reconcileListings.mu.Unlock()
	entries, err := noteReadDir(name)
	if !on {
		return entries, err
	}
	reconcileListings.mu.Lock()
	// A listing that outlives its pass must not be stored into the next one.
	if reconcileListings.on && reconcileListings.gen == gen {
		if err != nil {
			reconcileListings.err[key] = err
		} else {
			reconcileListings.dirs[key] = entries
			delete(reconcileListings.err, key)
		}
	}
	reconcileListings.mu.Unlock()
	return entries, err
}

// cacheIndexedDirListing lists a directory that already has indexed files,
// before its children are considered. The child mtime is in that listing.
// A directory with no indexed file is not listed here.
func cacheIndexedDirListing(abs string) {
	if dirStatIsHooked() || !reconcileListingsOn() {
		return
	}
	_, _ = readReconcileDir(abs)
}

func reconcileListingsOn() bool {
	reconcileListings.mu.Lock()
	on := reconcileListings.on
	reconcileListings.mu.Unlock()
	return on
}

// childDirFromListing reports a plain child directory from the parent
// listing this pass already took. A symlink or junction is left for statDir,
// which follows it. A missing name is os.ErrNotExist. ok is false when this
// pass has no listing, or a test replaced dirStat.
func childDirFromListing(abs string) (os.FileInfo, error, bool) {
	if dirStatIsHooked() {
		return nil, nil, false
	}
	parent := filepath.Dir(abs)
	name := filepath.Base(abs)
	entries, ok := cachedReconcileListing(parent)
	if !ok {
		return nil, nil, false
	}
	for _, entry := range entries {
		if entry.Name() != name && !strings.EqualFold(entry.Name(), name) {
			continue
		}
		info, err := entry.Info()
		if err != nil || info == nil || info.Mode()&os.ModeType != os.ModeDir {
			return nil, nil, false
		}
		return info, nil, true
	}
	return nil, os.ErrNotExist, true
}

func cachedReconcileListing(name string) ([]os.DirEntry, bool) {
	key := filepath.Clean(name)
	reconcileListings.mu.Lock()
	defer reconcileListings.mu.Unlock()
	if !reconcileListings.on || reconcileListings.dirs == nil {
		return nil, false
	}
	entries, ok := reconcileListings.dirs[key]
	return entries, ok
}

// readReconcileDir returns the listing this pass already took. A directory
// whose mtime changed is listed for .gitignore and then walked for new
// files; the second look is the same snapshot. A miss still lists, and a
// failed listing is not reused.
func readReconcileDir(name string) ([]os.DirEntry, error) {
	key := filepath.Clean(name)
	reconcileListings.mu.Lock()
	on := reconcileListings.on
	gen := reconcileListings.gen
	if on {
		if entries, ok := reconcileListings.dirs[key]; ok {
			reconcileListings.mu.Unlock()
			return entries, nil
		}
	}
	reconcileListings.mu.Unlock()
	entries, err := noteReadDir(name)
	if err != nil || !on {
		return entries, err
	}
	reconcileListings.mu.Lock()
	if reconcileListings.on && reconcileListings.gen == gen {
		if _, exists := reconcileListings.dirs[key]; !exists {
			reconcileListings.dirs[key] = entries
		}
		delete(reconcileListings.err, key)
	}
	reconcileListings.mu.Unlock()
	return entries, nil
}

func gitignoreFileInfo(dirAbs string) (os.FileInfo, error) {
	entries, err := cachedNoteReadDir(dirAbs)
	if err != nil {
		return os.Stat(filepath.Join(dirAbs, ".gitignore"))
	}
	for _, entry := range entries {
		if entry.Name() == ".gitignore" || strings.EqualFold(entry.Name(), ".gitignore") {
			return entry.Info()
		}
	}
	return nil, os.ErrNotExist
}

func noteChangedStats(root string, items []noteItem) []noteFileView {
	out := make([]noteFileView, len(items))
	groups := make(map[string][]int, len(items))
	for i, item := range items {
		abs := filepath.Join(root, filepath.FromSlash(item.rel))
		dir := filepath.Dir(abs)
		groups[dir] = append(groups[dir], i)
	}
	for dir, idxs := range groups {
		entries, err := cachedNoteReadDir(dir)
		if err != nil {
			for _, i := range idxs {
				abs := filepath.Join(root, filepath.FromSlash(items[i].rel))
				info, lerr := noteLstat(abs)
				out[i] = noteFileView{err: lerr, info: info}
			}
			continue
		}
		byName := make(map[string]os.DirEntry, len(entries))
		for _, entry := range entries {
			byName[entry.Name()] = entry
		}
		for _, i := range idxs {
			abs := filepath.Join(root, filepath.FromSlash(items[i].rel))
			name := filepath.Base(abs)
			entry, ok := byName[name]
			if !ok {
				for _, candidate := range entries {
					if strings.EqualFold(candidate.Name(), name) {
						entry = candidate
						ok = true
						break
					}
				}
			}
			if !ok {
				out[i] = noteFileView{err: os.ErrNotExist}
				continue
			}
			info, ierr := entry.Info()
			if ierr != nil {
				info, ierr = noteLstat(abs)
			}
			out[i] = noteFileView{err: ierr, info: info}
		}
	}
	return out
}
