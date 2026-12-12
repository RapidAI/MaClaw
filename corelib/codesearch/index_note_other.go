//go:build !windows

package codesearch

import (
	"os"
	"path/filepath"
)

func beginReconcileListings() {}

func endReconcileListings() {}

func cachedReconcileListing(string) ([]os.DirEntry, bool) {
	return nil, false
}

func cacheIndexedDirListing(string) {}

func childDirFromListing(string) (os.FileInfo, error, bool) {
	return nil, nil, false
}

func readReconcileDir(name string) ([]os.DirEntry, error) {
	return os.ReadDir(name)
}

func gitignoreFileInfo(dirAbs string) (os.FileInfo, error) {
	return os.Stat(filepath.Join(dirAbs, ".gitignore"))
}

func noteChangedStats(root string, items []noteItem) []noteFileView {
	out := make([]noteFileView, len(items))
	for i, item := range items {
		abs := filepath.Join(root, filepath.FromSlash(item.rel))
		info, err := noteLstat(abs)
		out[i] = noteFileView{err: err, info: info}
	}
	return out
}
