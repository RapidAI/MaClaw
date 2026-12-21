package database

import (
	"path/filepath"
	"strings"
	"sync"
)

const classifiedExportsMaxEntries = 2048

var (
	classifiedExportsMu    sync.RWMutex
	classifiedExports      = make(map[string]string)
	classifiedExportsOrder []string
)

// NoteClassifiedExport records that path was produced by export_excel from a
// classified profile. send_file / send_to_im consult this before shipping
// the file off-box.
func NoteClassifiedExport(path, class string) {
	path = strings.TrimSpace(path)
	class = strings.ToLower(strings.TrimSpace(class))
	if path == "" || class == "" {
		return
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	classifiedExportsMu.Lock()
	defer classifiedExportsMu.Unlock()
	if _, exists := classifiedExports[path]; !exists {
		classifiedExportsOrder = append(classifiedExportsOrder, path)
	}
	classifiedExports[path] = class
	for len(classifiedExports) > classifiedExportsMaxEntries && len(classifiedExportsOrder) > 0 {
		oldest := classifiedExportsOrder[0]
		classifiedExportsOrder[0] = ""
		classifiedExportsOrder = classifiedExportsOrder[1:]
		if oldest == path {
			continue
		}
		delete(classifiedExports, oldest)
	}
	if len(classifiedExportsOrder) > classifiedExportsMaxEntries*2 {
		compacted := make([]string, 0, len(classifiedExports))
		for _, k := range classifiedExportsOrder {
			if _, ok := classifiedExports[k]; ok {
				compacted = append(compacted, k)
			}
		}
		classifiedExportsOrder = compacted
	}
}

// ClassifiedExport returns the classification of a previously exported file.
func ClassifiedExport(path string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	classifiedExportsMu.RLock()
	class, ok := classifiedExports[path]
	classifiedExportsMu.RUnlock()
	if !ok {
		return "", false
	}
	return class, class != ""
}

// BlocksExternalDelivery reports whether a classified export may not be
// uploaded to IM or the public network.
func BlocksExternalDelivery(class string) bool {
	switch strings.ToLower(strings.TrimSpace(class)) {
	case "confidential", "restricted":
		return true
	default:
		return false
	}
}
